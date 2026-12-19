package planning

import (
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const testDecisionSnapshotDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

const (
	testDecisionSecretPEM   = "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQ\n-----END PRIVATE KEY-----"
	testDecisionSecretXprv  = "xprv9s21ZrQH143K3QTDL4LXw2F7HEK3wJUD2nW2nRk4stbPy6cq3jPPqjiChkVvvNKmPGJxWUtg6LnF5kejMRNNU3TGtRBeJgk33yuGBxrMPHi"
	testDecisionSecretHex64 = "deadbeef0123456789abcdef0123456789abcdef0123456789abcdef01234567"
	testDecisionSecretBIP39 = "abandon ability able about above absent absorb abstract absurd abuse access accident"
	testDecisionSecretLabel = "recovery phrase: stored in bank vault"
)

func assertDecisionInvalidPointer(t *testing.T, err error, wantPointer string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ErrInvalidInput at %q, got nil", wantPointer)
	}
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %T: %v", err, err)
	}
	ptr, ok := InputPointer(err)
	if !ok || ptr != wantPointer {
		t.Fatalf("expected pointer %q (ok=true), got %q (ok=%v); err=%v", wantPointer, ptr, ok, err)
	}
}

func sampleApprovedDecisionRecord() DecisionRecord {
	return DecisionRecord{
		ID:             "dec-2026-07-auto-invest",
		Title:          "Automate $2,500 monthly taxable index transfer",
		Status:         DecisionStatusApproved,
		Category:       DecisionCategoryInvesting,
		SnapshotDigest: testDecisionSnapshotDigest,
		ReceiptID:      "sha256:" + testDecisionSnapshotDigest,
		Summary:        "Transfer $2,500.00 monthly from joint checking to taxable brokerage.",
		Rationale:      "Cash reserve exceeds 6-month target floor; deploying surplus maintains target equity band.",
		Alternatives: []DecisionAlternative{
			{
				Title:          "Hold extra cash in HYSA",
				Summary:        "Leave monthly surplus in savings at 4.0% APY.",
				RejectedReason: "Exceeds household cashReserveTarget and drifts underweight equities.",
			},
		},
		ApprovedBy: []string{"person-sam", "person-alex"},
		DecidedAt:  "2026-07-01",
		VerificationRule: &DecisionVerificationRule{
			Kind:           DecisionVerificationRuleBankPosting,
			WindowStart:    "2026-07-01",
			WindowEnd:      "2026-07-31",
			ExpectedAmount: USDFromCents(250000),
			Tolerance:      USDFromCents(1000),
			Direction:      DecisionVerificationDirectionOutflow,
			Destination:    "joint-checking",
			PayeeContains:  "Vanguard",
			Category:       "investing",
		},
	}
}

func sampleExceptionStateSnoozed() ExceptionState {
	return ExceptionState{
		Fingerprint:  "bill_variance:missing:rent:2026-07-01",
		Status:       ExceptionStatusSnoozed,
		SnoozedUntil: "2026-07-15",
		Note:         "Landlord deposits check mid-month while traveling",
		UpdatedBy:    "person-alex",
	}
}

func TestDecisionRecordTypes(t *testing.T) {
	t.Parallel()

	t.Run("exported constants, collection names, and enum validators", func(t *testing.T) {
		if DecisionRecordSchemaVersion != 1 {
			t.Fatalf("DecisionRecordSchemaVersion = %d, want 1", DecisionRecordSchemaVersion)
		}
		if decisionRecordCollection != "decisionrecord" ||
			decisionRecordCurrentCollection != "v1/decisionrecord" ||
			decisionRecordRevisionCollection != "v1/decisionrecordrev" {
			t.Fatalf("unexpected collection constants: %q / %q / %q",
				decisionRecordCollection, decisionRecordCurrentCollection, decisionRecordRevisionCollection)
		}

		statuses := []DecisionStatus{
			DecisionStatusProposed,
			DecisionStatusApproved,
			DecisionStatusDeferred,
			DecisionStatusRejected,
			DecisionStatusExecuted,
			DecisionStatusVerified,
		}
		for _, st := range statuses {
			if !st.IsValid() || st.String() == "" {
				t.Fatalf("expected DecisionStatus %q to be valid", st)
			}
		}
		for _, bad := range []DecisionStatus{"", "pending", "APPROVED", "archived"} {
			if bad.IsValid() {
				t.Fatalf("expected DecisionStatus %q to be invalid", bad)
			}
		}

		categories := []DecisionCategory{
			DecisionCategoryCashReserve,
			DecisionCategoryInvesting,
			DecisionCategoryRebalancing,
			DecisionCategoryTax,
			DecisionCategoryRetirement,
			DecisionCategoryDebt,
			DecisionCategoryRealEstate,
			DecisionCategoryInsurance,
			DecisionCategoryEstate,
			DecisionCategoryEducation,
			DecisionCategoryHealthcare,
			DecisionCategoryBudget,
			DecisionCategoryOther,
		}
		if len(categories) != 13 {
			t.Fatalf("expected 13 canonical categories, got %d", len(categories))
		}
		for _, cat := range categories {
			if !cat.IsValid() || cat.String() == "" {
				t.Fatalf("expected DecisionCategory %q to be valid", cat)
			}
		}
		for _, bad := range []DecisionCategory{"", "crypto", "TAX", "cash-reserve"} {
			if bad.IsValid() {
				t.Fatalf("expected DecisionCategory %q to be invalid", bad)
			}
		}

		verStatuses := []DecisionVerificationStatus{
			DecisionVerificationVerified,
			DecisionVerificationPartial,
			DecisionVerificationVarianceExceeded,
			DecisionVerificationPending,
			DecisionVerificationOverdue,
			DecisionVerificationInsufficientInput,
			DecisionVerificationNotApplicable,
		}
		for _, vs := range verStatuses {
			if !vs.IsValid() || vs.String() == "" {
				t.Fatalf("expected DecisionVerificationStatus %q to be valid", vs)
			}
		}
		for _, bad := range []DecisionVerificationStatus{"", "approved", "failed"} {
			if bad.IsValid() {
				t.Fatalf("expected DecisionVerificationStatus %q to be invalid", bad)
			}
		}
	})

	t.Run("canonicalization sorts approvedBy, emits non-nil empty arrays, and clones inputs", func(t *testing.T) {
		rec := sampleApprovedDecisionRecord()
		rec.Title = "  " + rec.Title + "  "
		rec.Summary = " " + rec.Summary + " "
		rec.Rationale = " " + rec.Rationale + " "
		rec.Alternatives[0].Title = "  Hold extra cash in HYSA  "
		rec.Alternatives[0].Summary = "  Leave monthly surplus in savings at 4.0% APY.  "
		rec.Alternatives[0].RejectedReason = "  Drifts underweight equities.  "

		canon, err := rec.Canonical()
		if err != nil {
			t.Fatalf("Canonical failed: %v", err)
		}
		if !slices.Equal(canon.ApprovedBy, []string{"person-alex", "person-sam"}) {
			t.Fatalf("ApprovedBy not sorted ascending: %v", canon.ApprovedBy)
		}
		// Original caller slice must remain untouched.
		if !slices.Equal(rec.ApprovedBy, []string{"person-sam", "person-alex"}) {
			t.Fatalf("Canonical mutated caller ApprovedBy slice: %v", rec.ApprovedBy)
		}
		if canon.VerificationRule.MatchMode != DecisionVerificationMatchSingle {
			t.Fatalf("expected default matchMode single, got %q", canon.VerificationRule.MatchMode)
		}
		if rec.VerificationRule.MatchMode != "" {
			t.Fatalf("Canonical mutated caller VerificationRule")
		}

		// Proposed record with nil slices must canonicalize to non-nil [] in JSON.
		proposed := DecisionRecord{
			ID:             "dec-proposed-1",
			Title:          "Review umbrella coverage",
			Status:         DecisionStatusProposed,
			Category:       DecisionCategoryInsurance,
			SnapshotDigest: testDecisionSnapshotDigest,
			Summary:        "Consider increasing umbrella policy from $1M to $2M.",
			Rationale:      "Household net worth grew above current umbrella coverage.",
			Alternatives:   nil,
			ApprovedBy:     nil,
		}
		canonProp, err := proposed.Canonical()
		if err != nil {
			t.Fatalf("proposed Canonical failed: %v", err)
		}
		if canonProp.Alternatives == nil || canonProp.ApprovedBy == nil {
			t.Fatalf("expected non-nil empty slices, got alternatives=%v approvedBy=%v", canonProp.Alternatives, canonProp.ApprovedBy)
		}
		raw, err := json.Marshal(canonProp)
		if err != nil {
			t.Fatalf("Marshal failed: %v", err)
		}
		if strings.Contains(string(raw), `"alternatives":null`) || strings.Contains(string(raw), `"approvedBy":null`) {
			t.Fatalf("expected [] instead of null in JSON: %s", string(raw))
		}
		var roundTrip DecisionRecord
		if err := json.Unmarshal(raw, &roundTrip); err != nil {
			t.Fatalf("Unmarshal round-trip failed: %v", err)
		}
		if err := roundTrip.Validate(); err != nil {
			t.Fatalf("roundTrip.Validate failed: %v", err)
		}
	})

	t.Run("JSON round-trips for CRUD requests and VerifyDecisionExecution contracts", func(t *testing.T) {
		saveReq := SaveDecisionRecordRequest{
			Payload:          sampleApprovedDecisionRecord(),
			EffectiveAt:      "2026-07-01",
			ExpectedRevision: Revision("1"),
			ActorEntityID:    "person-alex",
			SourceDocID:      "doc-minutes-2026-q3",
			ProposalID:       "prop-001",
		}
		canonSave, err := saveReq.Canonical()
		if err != nil {
			t.Fatalf("SaveDecisionRecordRequest.Canonical failed: %v", err)
		}
		rawSave, err := json.Marshal(canonSave)
		if err != nil {
			t.Fatalf("marshal saveReq: %v", err)
		}
		var decodedSave SaveDecisionRecordRequest
		if err := json.Unmarshal(rawSave, &decodedSave); err != nil {
			t.Fatalf("unmarshal saveReq: %v", err)
		}
		if err := decodedSave.Validate(); err != nil {
			t.Fatalf("decodedSave.Validate: %v", err)
		}

		getReq := GetDecisionRecordRequest{ID: "dec-2026-07-auto-invest", AsOf: "2026-07-15"}
		rawGet, _ := json.Marshal(getReq)
		var decodedGet GetDecisionRecordRequest
		if err := json.Unmarshal(rawGet, &decodedGet); err != nil || decodedGet.Validate() != nil {
			t.Fatalf("GetDecisionRecordRequest round-trip failed: err=%v validate=%v", err, decodedGet.Validate())
		}

		listReq := ListDecisionRecordsRequest{Status: DecisionStatusApproved, Category: DecisionCategoryInvesting, AsOf: "2026-07-15"}
		rawList, _ := json.Marshal(listReq)
		var decodedList ListDecisionRecordsRequest
		if err := json.Unmarshal(rawList, &decodedList); err != nil || decodedList.Validate() != nil {
			t.Fatalf("ListDecisionRecordsRequest round-trip failed: err=%v validate=%v", err, decodedList.Validate())
		}

		archReq := ArchiveDecisionRecordRequest{
			ID:               "dec-2026-07-auto-invest",
			EffectiveAt:      "2026-08-01",
			ExpectedRevision: Revision("2"),
			ActorEntityID:    "person-alex",
		}
		rawArch, _ := json.Marshal(archReq)
		var decodedArch ArchiveDecisionRecordRequest
		if err := json.Unmarshal(rawArch, &decodedArch); err != nil || decodedArch.Validate() != nil {
			t.Fatalf("ArchiveDecisionRecordRequest round-trip failed: err=%v validate=%v", err, decodedArch.Validate())
		}

		verifyReq := VerifyDecisionExecutionRequest{
			AsOf:       "2026-07-31",
			DecisionID: "dec-2026-07-auto-invest",
			PaycheckObservations: []PaycheckVerificationObservation{
				{
					EarnerID:     "person-alex",
					ObservedDate: "2026-07-15",
					Metric:       DecisionVerificationMetricFederalWithholdingPerPaycheck,
					Amount:       USDFromCents(95000),
				},
			},
		}
		if !slices.Equal(verifyReq.EffectiveStatuses(), []DecisionStatus{DecisionStatusApproved, DecisionStatusExecuted}) {
			t.Fatalf("unexpected default EffectiveStatuses: %v", verifyReq.EffectiveStatuses())
		}
		rawVerify, err := json.Marshal(verifyReq)
		if err != nil {
			t.Fatalf("marshal verifyReq: %v", err)
		}
		var decodedVerify VerifyDecisionExecutionRequest
		if err := json.Unmarshal(rawVerify, &decodedVerify); err != nil {
			t.Fatalf("unmarshal verifyReq: %v", err)
		}
		if err := decodedVerify.Validate(); err != nil {
			t.Fatalf("decodedVerify.Validate: %v", err)
		}

		verifyRes := VerifyDecisionExecutionResult{
			AsOf:           "2026-07-31",
			SnapshotDigest: testDecisionSnapshotDigest,
			Items: []DecisionVerificationItem{
				{
					DecisionID:     "dec-2026-07-auto-invest",
					Title:          "Automate $2,500 monthly taxable index transfer",
					DecisionStatus: DecisionStatusApproved,
					Status:         DecisionVerificationVerified,
					RuleKind:       DecisionVerificationRuleBankPosting,
					MatchMode:      DecisionVerificationMatchSingle,
					WindowStart:    "2026-07-01",
					WindowEnd:      "2026-07-31",
					ExpectedAmount: KnownBalance(USDFromCents(250000)),
					ObservedAmount: KnownBalance(USDFromCents(250000)),
					Variance:       KnownBalance(USDFromCents(0)),
					Evidence: []DecisionVerificationEvidence{
						{
							RecordID:    "post-2026-07-05-001",
							Date:        "2026-07-05",
							Amount:      USDFromCents(250000),
							Description: "Vanguard ACH transfer",
						},
					},
					Message: "Matched single bank posting within exact-cent tolerance.",
				},
				{
					DecisionID:     "dec-2026-07-paycheck",
					Title:          "Increase federal withholding to $950/paycheck",
					DecisionStatus: DecisionStatusApproved,
					Status:         DecisionVerificationInsufficientInput,
					RuleKind:       DecisionVerificationRulePaycheckActuals,
					MatchMode:      DecisionVerificationMatchSingle,
					WindowStart:    "2026-07-01",
					WindowEnd:      "2026-07-31",
					ExpectedAmount: KnownBalance(USDFromCents(95000)),
					ObservedAmount: Balance{},
					Variance:       Balance{},
					Evidence:       []DecisionVerificationEvidence{},
					DiagnosticCode: DecisionVerificationDiagMissingPaycheckObservation,
					Message:        "No paycheck observation supplied for person-alex in window.",
				},
			},
			Summary: DecisionVerificationSummary{
				Total:             2,
				Verified:          1,
				InsufficientInput: 1,
			},
		}
		rawRes, err := json.Marshal(verifyRes)
		if err != nil {
			t.Fatalf("marshal verifyRes: %v", err)
		}
		var decodedRes VerifyDecisionExecutionResult
		if err := json.Unmarshal(rawRes, &decodedRes); err != nil {
			t.Fatalf("unmarshal verifyRes: %v", err)
		}
		if err := decodedRes.Validate(); err != nil {
			t.Fatalf("decodedRes.Validate: %v", err)
		}
	})

	t.Run("no float64 fields and zero os/net imports in contract files", func(t *testing.T) {
		typesToCheck := []reflect.Type{
			reflect.TypeOf(DecisionAlternative{}),
			reflect.TypeOf(DecisionVerificationRule{}),
			reflect.TypeOf(DecisionRecord{}),
			reflect.TypeOf(SaveDecisionRecordRequest{}),
			reflect.TypeOf(GetDecisionRecordRequest{}),
			reflect.TypeOf(ListDecisionRecordsRequest{}),
			reflect.TypeOf(ArchiveDecisionRecordRequest{}),
			reflect.TypeOf(PaycheckVerificationObservation{}),
			reflect.TypeOf(VerifyDecisionExecutionRequest{}),
			reflect.TypeOf(DecisionVerificationEvidence{}),
			reflect.TypeOf(DecisionVerificationItem{}),
			reflect.TypeOf(DecisionVerificationSummary{}),
			reflect.TypeOf(VerifyDecisionExecutionResult{}),
			reflect.TypeOf(ExceptionState{}),
			reflect.TypeOf(SaveExceptionStateRequest{}),
			reflect.TypeOf(GetExceptionStateRequest{}),
			reflect.TypeOf(ListExceptionStatesRequest{}),
			reflect.TypeOf(ArchiveExceptionStateRequest{}),
		}
		var checkNoFloat func(reflect.Type, string)
		checkNoFloat = func(rt reflect.Type, path string) {
			for rt.Kind() == reflect.Pointer || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Array {
				rt = rt.Elem()
			}
			if rt.Kind() == reflect.Float32 || rt.Kind() == reflect.Float64 {
				t.Fatalf("forbidden floating-point field at %s (%v)", path, rt)
			}
			if rt.Kind() == reflect.Struct {
				for i := 0; i < rt.NumField(); i++ {
					f := rt.Field(i)
					if f.IsExported() {
						checkNoFloat(f.Type, path+"."+f.Name)
					}
				}
			}
		}
		for _, rt := range typesToCheck {
			checkNoFloat(rt, rt.Name())
		}

		for _, fileName := range []string{"decision_record_types.go", "exception_state_types.go"} {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, fileName, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse %s imports: %v", fileName, err)
			}
			for _, imp := range file.Imports {
				p := strings.Trim(imp.Path.Value, `"`)
				if p == "os" || p == "net" || strings.HasPrefix(p, "net/") || p == "path/filepath" || p == "io/fs" {
					t.Fatalf("%s must remain 100%% offline; found forbidden import %q", fileName, p)
				}
			}
		}
	})
}

func TestDecisionRecordValidation(t *testing.T) {
	t.Parallel()

	t.Run("lifecycle status rules across all 6 statuses", func(t *testing.T) {
		base := func() DecisionRecord {
			return DecisionRecord{
				ID:             "dec-lifecycle-1",
				Title:          "Rebalance taxable brokerage",
				Status:         DecisionStatusProposed,
				Category:       DecisionCategoryRebalancing,
				SnapshotDigest: testDecisionSnapshotDigest,
				Summary:        "Trim overweight US equity position back to target band.",
				Rationale:      "Single asset class drifted more than 500 bps above policy band.",
				Alternatives:   []DecisionAlternative{},
				ApprovedBy:     []string{},
			}
		}

		// proposed: valid without decidedAt or approvedBy; valid with decidedAt; rejects verifiedAt.
		if err := base().Validate(); err != nil {
			t.Fatalf("proposed without decidedAt/approvedBy should pass: %v", err)
		}
		pWithDate := base()
		pWithDate.DecidedAt = "2026-07-01"
		if err := pWithDate.Validate(); err != nil {
			t.Fatalf("proposed with valid decidedAt should pass: %v", err)
		}
		pWithVerified := base()
		pWithVerified.VerifiedAt = "2026-07-02"
		assertDecisionInvalidPointer(t, pWithVerified.Validate(), "/verifiedAt")

		// deferred & rejected: require decidedAt, allow empty approvedBy, forbid verifiedAt.
		for _, st := range []DecisionStatus{DecisionStatusDeferred, DecisionStatusRejected} {
			rec := base()
			rec.Status = st
			assertDecisionInvalidPointer(t, rec.Validate(), "/decidedAt")

			rec.DecidedAt = "2026-07-01"
			if err := rec.Validate(); err != nil {
				t.Fatalf("%s with decidedAt and empty approvedBy should pass: %v", st, err)
			}

			rec.VerifiedAt = "2026-07-05"
			assertDecisionInvalidPointer(t, rec.Validate(), "/verifiedAt")
		}

		// approved & executed: require approvedBy >= 1 and decidedAt, forbid verifiedAt.
		for _, st := range []DecisionStatus{DecisionStatusApproved, DecisionStatusExecuted} {
			rec := base()
			rec.Status = st
			rec.DecidedAt = "2026-07-01"
			assertDecisionInvalidPointer(t, rec.Validate(), "/approvedBy")

			rec.ApprovedBy = []string{"person-alex"}
			rec.DecidedAt = ""
			assertDecisionInvalidPointer(t, rec.Validate(), "/decidedAt")

			rec.DecidedAt = "2026-07-01"
			if err := rec.Validate(); err != nil {
				t.Fatalf("%s with approvedBy and decidedAt should pass: %v", st, err)
			}

			rec.VerifiedAt = "2026-07-05"
			assertDecisionInvalidPointer(t, rec.Validate(), "/verifiedAt")
		}

		// verified: require approvedBy >= 1, decidedAt, and verifiedAt >= decidedAt.
		v := base()
		v.Status = DecisionStatusVerified
		v.ApprovedBy = []string{"person-alex"}
		v.DecidedAt = "2026-07-10"
		assertDecisionInvalidPointer(t, v.Validate(), "/verifiedAt")

		v.VerifiedAt = "2026-07-09"
		assertDecisionInvalidPointer(t, v.Validate(), "/verifiedAt")

		v.VerifiedAt = "2026-07-10"
		if err := v.Validate(); err != nil {
			t.Fatalf("verified with verifiedAt == decidedAt should pass: %v", err)
		}

		v.VerifiedAt = "2026-07-20"
		if err := v.Validate(); err != nil {
			t.Fatalf("verified with verifiedAt > decidedAt should pass: %v", err)
		}
	})

	t.Run("id, snapshotDigest, receiptId, alternatives, and approvedBy bounds", func(t *testing.T) {
		valid64ID := strings.Repeat("a", DecisionRecordMaxIDBytes)
		rec := sampleApprovedDecisionRecord()
		rec.ID = valid64ID
		if err := rec.Validate(); err != nil {
			t.Fatalf("64-byte id should pass: %v", err)
		}

		for _, badID := range []string{"", "-leading-dash", ".dot", ":colon", "has space", "has/slash", strings.Repeat("a", DecisionRecordMaxIDBytes+1), "café"} {
			r := sampleApprovedDecisionRecord()
			r.ID = badID
			assertDecisionInvalidPointer(t, r.Validate(), "/id")
		}

		for _, badDigest := range []string{
			"",
			strings.Repeat("a", 63),
			strings.Repeat("a", 65),
			strings.ToUpper(testDecisionSnapshotDigest),
			"sha256:" + testDecisionSnapshotDigest,
			strings.Repeat("g", 64),
		} {
			r := sampleApprovedDecisionRecord()
			r.SnapshotDigest = badDigest
			assertDecisionInvalidPointer(t, r.Validate(), "/snapshotDigest")
		}

		// Valid receiptIds: canonical sha256:<64hex> and stable IDs up to 128 bytes.
		for _, goodReceipt := range []string{
			"",
			"sha256:" + testDecisionSnapshotDigest,
			"forecast-receipt-2026-q3",
			strings.Repeat("r", DecisionRecordMaxReceiptIDBytes),
		} {
			r := sampleApprovedDecisionRecord()
			r.ReceiptID = goodReceipt
			if err := r.Validate(); err != nil {
				t.Fatalf("receiptId %q should pass: %v", goodReceipt, err)
			}
		}

		for _, badReceipt := range []string{
			" leading-space",
			"trailing-space ",
			"bad\nreceipt",
			strings.Repeat("r", DecisionRecordMaxReceiptIDBytes+1),
			testDecisionSecretHex64,
			"0x" + testDecisionSecretHex64,
			"sha256:" + testDecisionSnapshotDigest + " extra",
			testDecisionSecretXprv,
		} {
			r := sampleApprovedDecisionRecord()
			r.ReceiptID = badReceipt
			assertDecisionInvalidPointer(t, r.Validate(), "/receiptId")
		}

		// Alternatives max 10
		r10 := sampleApprovedDecisionRecord()
		r10.Alternatives = make([]DecisionAlternative, DecisionRecordMaxAlternatives)
		for i := range r10.Alternatives {
			r10.Alternatives[i] = DecisionAlternative{Title: "Alt", Summary: "Considered option"}
		}
		if err := r10.Validate(); err != nil {
			t.Fatalf("10 alternatives should pass: %v", err)
		}
		r11 := r10
		r11.Alternatives = append(slices.Clone(r10.Alternatives), DecisionAlternative{Title: "Alt 11", Summary: "Too many"})
		assertDecisionInvalidPointer(t, r11.Validate(), "/alternatives")

		// ApprovedBy max 10 and uniqueness
		a10 := sampleApprovedDecisionRecord()
		a10.ApprovedBy = []string{"e1", "e2", "e3", "e4", "e5", "e6", "e7", "e8", "e9", "e10"}
		if err := a10.Validate(); err != nil {
			t.Fatalf("10 approvedBy should pass: %v", err)
		}
		a11 := a10
		a11.ApprovedBy = append(slices.Clone(a10.ApprovedBy), "e11")
		assertDecisionInvalidPointer(t, a11.Validate(), "/approvedBy")

		dupApproved := sampleApprovedDecisionRecord()
		dupApproved.ApprovedBy = []string{"person-alex", "person-alex"}
		assertDecisionInvalidPointer(t, dupApproved.Validate(), "/approvedBy/1")
	})

	t.Run("offline secret rejection across text fields without echoing secret", func(t *testing.T) {
		secrets := []string{
			testDecisionSecretPEM,
			testDecisionSecretXprv,
			testDecisionSecretHex64,
			testDecisionSecretBIP39,
			testDecisionSecretLabel,
		}
		for _, secret := range secrets {
			cases := []struct {
				name   string
				mutate func(*DecisionRecord)
				ptr    string
			}{
				{"title", func(r *DecisionRecord) { r.Title = "Decision " + secret }, "/title"},
				{"summary", func(r *DecisionRecord) { r.Summary = "Summary " + secret }, "/summary"},
				{"rationale", func(r *DecisionRecord) { r.Rationale = "Rationale " + secret }, "/rationale"},
				{"alternative title", func(r *DecisionRecord) { r.Alternatives[0].Title = secret }, "/alternatives/0/title"},
				{"alternative summary", func(r *DecisionRecord) { r.Alternatives[0].Summary = secret }, "/alternatives/0/summary"},
				{"alternative rejectedReason", func(r *DecisionRecord) { r.Alternatives[0].RejectedReason = secret }, "/alternatives/0/rejectedReason"},
			}
			for _, tc := range cases {
				rec := sampleApprovedDecisionRecord()
				tc.mutate(&rec)
				err := rec.Validate()
				assertDecisionInvalidPointer(t, err, tc.ptr)
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("secret leaked in error message for %s: %v", tc.name, err)
				}
			}
		}
	})

	t.Run("strict contractjson decoding rejects unknown fields, duplicate keys, nulls, and blank optionals", func(t *testing.T) {
		cases := []struct {
			name string
			json string
			ptr  string
		}{
			{
				name: "unknown field",
				json: `{"id":"dec-1","title":"T","status":"proposed","category":"budget","snapshotDigest":"` + testDecisionSnapshotDigest + `","summary":"S","rationale":"R","alternatives":[],"approvedBy":[],"extra":1}`,
				ptr:  "/extra",
			},
			{
				name: "duplicate key",
				json: `{"id":"dec-1","id":"dec-2","title":"T","status":"proposed","category":"budget","snapshotDigest":"` + testDecisionSnapshotDigest + `","summary":"S","rationale":"R","alternatives":[],"approvedBy":[]}`,
				ptr:  "/id",
			},
			{
				name: "null alternatives",
				json: `{"id":"dec-1","title":"T","status":"proposed","category":"budget","snapshotDigest":"` + testDecisionSnapshotDigest + `","summary":"S","rationale":"R","alternatives":null,"approvedBy":[]}`,
				ptr:  "/alternatives",
			},
			{
				name: "null alternative element",
				json: `{"id":"dec-1","title":"T","status":"proposed","category":"budget","snapshotDigest":"` + testDecisionSnapshotDigest + `","summary":"S","rationale":"R","alternatives":[null],"approvedBy":[]}`,
				ptr:  "/alternatives/0",
			},
			{
				name: "null approvedBy element",
				json: `{"id":"dec-1","title":"T","status":"proposed","category":"budget","snapshotDigest":"` + testDecisionSnapshotDigest + `","summary":"S","rationale":"R","alternatives":[],"approvedBy":[null]}`,
				ptr:  "/approvedBy/0",
			},
			{
				name: "explicit blank receiptId",
				json: `{"id":"dec-1","title":"T","status":"proposed","category":"budget","snapshotDigest":"` + testDecisionSnapshotDigest + `","receiptId":"  ","summary":"S","rationale":"R","alternatives":[],"approvedBy":[]}`,
				ptr:  "/receiptId",
			},
			{
				name: "explicit blank decidedAt",
				json: `{"id":"dec-1","title":"T","status":"proposed","category":"budget","snapshotDigest":"` + testDecisionSnapshotDigest + `","summary":"S","rationale":"R","alternatives":[],"approvedBy":[],"decidedAt":""}`,
				ptr:  "/decidedAt",
			},
			{
				name: "explicit blank verifiedAt",
				json: `{"id":"dec-1","title":"T","status":"proposed","category":"budget","snapshotDigest":"` + testDecisionSnapshotDigest + `","summary":"S","rationale":"R","alternatives":[],"approvedBy":[],"verifiedAt":""}`,
				ptr:  "/verifiedAt",
			},
			{
				name: "missing required snapshotDigest",
				json: `{"id":"dec-1","title":"T","status":"proposed","category":"budget","summary":"S","rationale":"R","alternatives":[],"approvedBy":[]}`,
				ptr:  "/snapshotDigest",
			},
		}
		for _, tc := range cases {
			var rec DecisionRecord
			err := json.Unmarshal([]byte(tc.json), &rec)
			assertDecisionInvalidPointer(t, err, tc.ptr)
		}

		// VerifyDecisionExecutionRequest empty explicit statuses and duplicate statuses.
		var vr VerifyDecisionExecutionRequest
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"asOf":"2026-07-31","statuses":[]}`), &vr), "/statuses")
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"asOf":"2026-07-31","statuses":[null]}`), &vr), "/statuses/0")
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"asOf":"2026-07-31","paycheckObservations":[null]}`), &vr), "/paycheckObservations/0")

		dupReq := VerifyDecisionExecutionRequest{
			AsOf:     "2026-07-31",
			Statuses: []DecisionStatus{DecisionStatusApproved, DecisionStatusApproved},
		}
		assertDecisionInvalidPointer(t, dupReq.Validate(), "/statuses/1")

		badObsReq := VerifyDecisionExecutionRequest{
			AsOf: "2026-07-31",
			PaycheckObservations: []PaycheckVerificationObservation{
				{
					EarnerID:     "person-alex",
					ObservedDate: "2026-07-15",
					Metric:       DecisionVerificationMetricFederalWithholdingPerPaycheck,
					Amount:       USDFromCents(-1),
				},
			},
		}
		assertDecisionInvalidPointer(t, badObsReq.Validate(), "/paycheckObservations/0/amount")

		// VerifyDecisionExecutionResult mismatched summary counts.
		badRes := VerifyDecisionExecutionResult{
			AsOf:           "2026-07-31",
			SnapshotDigest: testDecisionSnapshotDigest,
			Items:          []DecisionVerificationItem{},
			Summary:        DecisionVerificationSummary{Total: 1, Verified: 1},
		}
		assertDecisionInvalidPointer(t, badRes.Validate(), "/summary")
	})

	t.Run("CRUD request pointer propagation", func(t *testing.T) {
		badSave := SaveDecisionRecordRequest{
			Payload:     sampleApprovedDecisionRecord(),
			EffectiveAt: "2026-02-30",
		}
		assertDecisionInvalidPointer(t, badSave.Validate(), "/effectiveAt")

		badSavePayload := SaveDecisionRecordRequest{
			Payload:     sampleApprovedDecisionRecord(),
			EffectiveAt: "2026-07-01",
		}
		badSavePayload.Payload.SnapshotDigest = "not-a-digest"
		assertDecisionInvalidPointer(t, badSavePayload.Validate(), "/payload/snapshotDigest")

		badArch := ArchiveDecisionRecordRequest{
			ID:               "dec-1",
			EffectiveAt:      "2026-07-01",
			ExpectedRevision: Revision("0"),
		}
		assertDecisionInvalidPointer(t, badArch.Validate(), "/expectedRevision")

		badList := ListDecisionRecordsRequest{Category: DecisionCategory("invalid")}
		assertDecisionInvalidPointer(t, badList.Validate(), "/category")

		badGet := GetDecisionRecordRequest{ID: "dec-1", AsOf: "2026-02-29"}
		assertDecisionInvalidPointer(t, badGet.Validate(), "/asOf")
	})
}

func TestDecisionVerificationRuleTypes(t *testing.T) {
	t.Parallel()

	rules := []struct {
		name      string
		rule      DecisionVerificationRule
		wantMode  DecisionVerificationMatchMode
		wantSym   string
		wantPayee string
	}{
		{
			name: "bank_posting single default",
			rule: DecisionVerificationRule{
				Kind:           DecisionVerificationRuleBankPosting,
				WindowStart:    "2026-07-01",
				WindowEnd:      "2026-07-31",
				ExpectedAmount: USDFromCents(250000),
				Tolerance:      USDFromCents(1000),
				Direction:      DecisionVerificationDirectionOutflow,
				Destination:    "joint-checking",
				PayeeContains:  "  Vanguard  ",
				Category:       "investing",
			},
			wantMode:  DecisionVerificationMatchSingle,
			wantPayee: "Vanguard",
		},
		{
			name: "brokerage_flow aggregate allowExceed",
			rule: DecisionVerificationRule{
				Kind:           DecisionVerificationRuleBrokerageFlow,
				WindowStart:    "2026-07-01",
				WindowEnd:      "2026-07-31",
				ExpectedAmount: USDFromCents(500000),
				Tolerance:      USDFromCents(0),
				MatchMode:      DecisionVerificationMatchAggregate,
				AllowExceed:    true,
				FromAccount:    "checking-1",
				ToAccount:      "taxable-1",
			},
			wantMode: DecisionVerificationMatchAggregate,
		},
		{
			name: "brokerage_trade normalizes symbol uppercase",
			rule: DecisionVerificationRule{
				Kind:           DecisionVerificationRuleBrokerageTrade,
				WindowStart:    "2026-07-01",
				WindowEnd:      "2026-07-01",
				ExpectedAmount: USDFromCents(100000),
				Tolerance:      USDFromCents(99999),
				AccountID:      "taxable-1",
				Side:           DecisionVerificationTradeSideBuy,
				Symbol:         "brk.b",
			},
			wantMode: DecisionVerificationMatchSingle,
			wantSym:  "BRK.B",
		},
		{
			name: "paycheck_actuals allows zero expectedAmount",
			rule: DecisionVerificationRule{
				Kind:           DecisionVerificationRulePaycheckActuals,
				WindowStart:    "2026-07-01",
				WindowEnd:      "2026-07-31",
				ExpectedAmount: USDFromCents(0),
				Tolerance:      USDFromCents(0),
				EarnerID:       "person-alex",
				Metric:         DecisionVerificationMetricFederalWithholdingPerPaycheck,
			},
			wantMode: DecisionVerificationMatchSingle,
		},
	}

	for _, tc := range rules {
		t.Run(tc.name, func(t *testing.T) {
			canon, err := tc.rule.Canonical()
			if err != nil {
				t.Fatalf("Canonical failed: %v", err)
			}
			if canon.MatchMode != tc.wantMode {
				t.Fatalf("MatchMode = %q, want %q", canon.MatchMode, tc.wantMode)
			}
			if tc.wantSym != "" && canon.Symbol != tc.wantSym {
				t.Fatalf("Symbol = %q, want %q", canon.Symbol, tc.wantSym)
			}
			if tc.wantPayee != "" && canon.PayeeContains != tc.wantPayee {
				t.Fatalf("PayeeContains = %q, want %q", canon.PayeeContains, tc.wantPayee)
			}
			raw, err := json.Marshal(canon)
			if err != nil {
				t.Fatalf("Marshal failed: %v", err)
			}
			var decoded DecisionVerificationRule
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("Unmarshal failed: %v", err)
			}
			if err := decoded.Validate(); err != nil {
				t.Fatalf("decoded.Validate failed: %v", err)
			}
		})
	}
}

func TestDecisionVerificationRuleValidation(t *testing.T) {
	t.Parallel()

	t.Run("exact-cent expectedAmount and tolerance bounds", func(t *testing.T) {
		// expectedAmount == $0.00 rejected on bank_posting, brokerage_flow, brokerage_trade.
		for _, rule := range []DecisionVerificationRule{
			{
				Kind: DecisionVerificationRuleBankPosting, WindowStart: "2026-07-01", WindowEnd: "2026-07-31",
				ExpectedAmount: USDFromCents(0), Direction: DecisionVerificationDirectionOutflow,
			},
			{
				Kind: DecisionVerificationRuleBrokerageFlow, WindowStart: "2026-07-01", WindowEnd: "2026-07-31",
				ExpectedAmount: USDFromCents(0), ToAccount: "taxable-1",
			},
			{
				Kind: DecisionVerificationRuleBrokerageTrade, WindowStart: "2026-07-01", WindowEnd: "2026-07-31",
				ExpectedAmount: USDFromCents(0), AccountID: "taxable-1", Side: DecisionVerificationTradeSideBuy, Symbol: "VTI",
			},
			{
				Kind: DecisionVerificationRulePaycheckActuals, WindowStart: "2026-07-01", WindowEnd: "2026-07-31",
				ExpectedAmount: USDFromCents(-1), EarnerID: "person-alex", Metric: DecisionVerificationMetricYTDK401Employee,
			},
		} {
			assertDecisionInvalidPointer(t, rule.Validate(), "/expectedAmount")
		}

		// Tolerance bounds: < 0, == expectedAmount, > expectedAmount, int64 overflow.
		for _, tc := range []struct {
			name string
			exp  int64
			tol  int64
		}{
			{"negative tolerance", 250000, -1},
			{"tolerance equals expectedAmount", 250000, 250000},
			{"tolerance exceeds expectedAmount", 250000, 250001},
			{"expectedAmount plus tolerance int64 overflow", math.MaxInt64 - 10, 20},
		} {
			rule := DecisionVerificationRule{
				Kind:           DecisionVerificationRuleBankPosting,
				WindowStart:    "2026-07-01",
				WindowEnd:      "2026-07-31",
				ExpectedAmount: USDFromCents(tc.exp),
				Tolerance:      USDFromCents(tc.tol),
				Direction:      DecisionVerificationDirectionOutflow,
			}
			assertDecisionInvalidPointer(t, rule.Validate(), "/tolerance")
		}

		// Exact-cent boundary: tolerance == expectedAmount - $0.01 succeeds.
		edge := DecisionVerificationRule{
			Kind:           DecisionVerificationRuleBankPosting,
			WindowStart:    "2026-07-01",
			WindowEnd:      "2026-07-31",
			ExpectedAmount: USDFromCents(250000),
			Tolerance:      USDFromCents(249999),
			Direction:      DecisionVerificationDirectionOutflow,
		}
		if err := edge.Validate(); err != nil {
			t.Fatalf("tolerance == expectedAmount - 1 cent should pass: %v", err)
		}
	})

	t.Run("window date bounds and matchMode constraints", func(t *testing.T) {
		badWindow := DecisionVerificationRule{
			Kind:           DecisionVerificationRuleBankPosting,
			WindowStart:    "2026-07-31",
			WindowEnd:      "2026-07-01",
			ExpectedAmount: USDFromCents(10000),
			Direction:      DecisionVerificationDirectionOutflow,
		}
		assertDecisionInvalidPointer(t, badWindow.Validate(), "/windowEnd")

		badStart := badWindow
		badStart.WindowStart = "2026-02-29"
		badStart.WindowEnd = "2026-07-31"
		assertDecisionInvalidPointer(t, badStart.Validate(), "/windowStart")

		paycheckAgg := DecisionVerificationRule{
			Kind:           DecisionVerificationRulePaycheckActuals,
			WindowStart:    "2026-07-01",
			WindowEnd:      "2026-07-31",
			ExpectedAmount: USDFromCents(95000),
			MatchMode:      DecisionVerificationMatchAggregate,
			EarnerID:       "person-alex",
			Metric:         DecisionVerificationMetricFederalWithholdingPerPaycheck,
		}
		assertDecisionInvalidPointer(t, paycheckAgg.Validate(), "/matchMode")

		badMode := DecisionVerificationRule{
			Kind:           DecisionVerificationRuleBankPosting,
			WindowStart:    "2026-07-01",
			WindowEnd:      "2026-07-31",
			ExpectedAmount: USDFromCents(10000),
			MatchMode:      DecisionVerificationMatchMode("first"),
			Direction:      DecisionVerificationDirectionAny,
		}
		assertDecisionInvalidPointer(t, badMode.Validate(), "/matchMode")
	})

	t.Run("cross-kind forbidden fields and required selectors with RFC 6901 pointers", func(t *testing.T) {
		baseBank := func() DecisionVerificationRule {
			return DecisionVerificationRule{
				Kind:           DecisionVerificationRuleBankPosting,
				WindowStart:    "2026-07-01",
				WindowEnd:      "2026-07-31",
				ExpectedAmount: USDFromCents(10000),
				Direction:      DecisionVerificationDirectionOutflow,
			}
		}
		for _, tc := range []struct {
			field  string
			mutate func(*DecisionVerificationRule)
		}{
			{"fromAccount", func(r *DecisionVerificationRule) { r.FromAccount = "checking-1" }},
			{"toAccount", func(r *DecisionVerificationRule) { r.ToAccount = "taxable-1" }},
			{"accountId", func(r *DecisionVerificationRule) { r.AccountID = "taxable-1" }},
			{"side", func(r *DecisionVerificationRule) { r.Side = DecisionVerificationTradeSideBuy }},
			{"symbol", func(r *DecisionVerificationRule) { r.Symbol = "VTI" }},
			{"earnerId", func(r *DecisionVerificationRule) { r.EarnerID = "person-alex" }},
			{"metric", func(r *DecisionVerificationRule) { r.Metric = DecisionVerificationMetricYTDHSAEmployee }},
		} {
			r := baseBank()
			tc.mutate(&r)
			assertDecisionInvalidPointer(t, r.Validate(), "/"+tc.field)

			// Verify nested pointer when attached to a DecisionRecord.
			rec := sampleApprovedDecisionRecord()
			rec.VerificationRule = &r
			assertDecisionInvalidPointer(t, rec.Validate(), "/verificationRule/"+tc.field)
		}

		// brokerage_flow requires at least one of fromAccount or toAccount and forbids other kinds' fields.
		baseFlow := func() DecisionVerificationRule {
			return DecisionVerificationRule{
				Kind:           DecisionVerificationRuleBrokerageFlow,
				WindowStart:    "2026-07-01",
				WindowEnd:      "2026-07-31",
				ExpectedAmount: USDFromCents(10000),
				ToAccount:      "taxable-1",
			}
		}
		noAccounts := baseFlow()
		noAccounts.ToAccount = ""
		assertDecisionInvalidPointer(t, noAccounts.Validate(), "/fromAccount")
		for _, tc := range []struct {
			field  string
			mutate func(*DecisionVerificationRule)
		}{
			{"direction", func(r *DecisionVerificationRule) { r.Direction = DecisionVerificationDirectionInflow }},
			{"destination", func(r *DecisionVerificationRule) { r.Destination = "checking" }},
			{"payeeContains", func(r *DecisionVerificationRule) { r.PayeeContains = "Vanguard" }},
			{"category", func(r *DecisionVerificationRule) { r.Category = "investing" }},
			{"accountId", func(r *DecisionVerificationRule) { r.AccountID = "taxable-1" }},
			{"side", func(r *DecisionVerificationRule) { r.Side = DecisionVerificationTradeSideBuy }},
			{"symbol", func(r *DecisionVerificationRule) { r.Symbol = "VTI" }},
			{"earnerId", func(r *DecisionVerificationRule) { r.EarnerID = "person-alex" }},
			{"metric", func(r *DecisionVerificationRule) { r.Metric = DecisionVerificationMetricYTDK401Employee }},
		} {
			r := baseFlow()
			tc.mutate(&r)
			assertDecisionInvalidPointer(t, r.Validate(), "/"+tc.field)
		}

		// brokerage_trade requires accountId, side, symbol and forbids other kinds' fields.
		baseTrade := func() DecisionVerificationRule {
			return DecisionVerificationRule{
				Kind:           DecisionVerificationRuleBrokerageTrade,
				WindowStart:    "2026-07-01",
				WindowEnd:      "2026-07-31",
				ExpectedAmount: USDFromCents(10000),
				AccountID:      "taxable-1",
				Side:           DecisionVerificationTradeSideBuy,
				Symbol:         "VTI",
			}
		}
		missingAcct := baseTrade()
		missingAcct.AccountID = ""
		assertDecisionInvalidPointer(t, missingAcct.Validate(), "/accountId")

		badSide := baseTrade()
		badSide.Side = "short"
		assertDecisionInvalidPointer(t, badSide.Validate(), "/side")

		badSym := baseTrade()
		badSym.Symbol = "NOT A TICKER!"
		assertDecisionInvalidPointer(t, badSym.Validate(), "/symbol")

		for _, tc := range []struct {
			field  string
			mutate func(*DecisionVerificationRule)
		}{
			{"direction", func(r *DecisionVerificationRule) { r.Direction = DecisionVerificationDirectionOutflow }},
			{"destination", func(r *DecisionVerificationRule) { r.Destination = "checking" }},
			{"payeeContains", func(r *DecisionVerificationRule) { r.PayeeContains = "Vanguard" }},
			{"category", func(r *DecisionVerificationRule) { r.Category = "investing" }},
			{"fromAccount", func(r *DecisionVerificationRule) { r.FromAccount = "checking" }},
			{"toAccount", func(r *DecisionVerificationRule) { r.ToAccount = "taxable-1" }},
			{"earnerId", func(r *DecisionVerificationRule) { r.EarnerID = "person-alex" }},
			{"metric", func(r *DecisionVerificationRule) { r.Metric = DecisionVerificationMetricYTDK401Employee }},
		} {
			r := baseTrade()
			tc.mutate(&r)
			assertDecisionInvalidPointer(t, r.Validate(), "/"+tc.field)
		}

		// paycheck_actuals requires earnerId and valid metric, forbids other kinds' fields.
		basePaycheck := func() DecisionVerificationRule {
			return DecisionVerificationRule{
				Kind:           DecisionVerificationRulePaycheckActuals,
				WindowStart:    "2026-07-01",
				WindowEnd:      "2026-07-31",
				ExpectedAmount: USDFromCents(95000),
				EarnerID:       "person-alex",
				Metric:         DecisionVerificationMetricFederalWithholdingPerPaycheck,
			}
		}
		for _, m := range []string{
			DecisionVerificationMetricFederalWithholdingPerPaycheck,
			DecisionVerificationMetricK401EmployeePerPaycheck,
			DecisionVerificationMetricHSAEmployeePerPaycheck,
			DecisionVerificationMetricYTDFederalWithholding,
			DecisionVerificationMetricYTDK401Employee,
			DecisionVerificationMetricYTDHSAEmployee,
		} {
			r := basePaycheck()
			r.Metric = m
			if err := r.Validate(); err != nil {
				t.Fatalf("metric %q should pass: %v", m, err)
			}
		}
		missingEarner := basePaycheck()
		missingEarner.EarnerID = ""
		assertDecisionInvalidPointer(t, missingEarner.Validate(), "/earnerId")

		badMetric := basePaycheck()
		badMetric.Metric = "net_pay"
		assertDecisionInvalidPointer(t, badMetric.Validate(), "/metric")

		for _, tc := range []struct {
			field  string
			mutate func(*DecisionVerificationRule)
		}{
			{"direction", func(r *DecisionVerificationRule) { r.Direction = DecisionVerificationDirectionInflow }},
			{"destination", func(r *DecisionVerificationRule) { r.Destination = "checking" }},
			{"payeeContains", func(r *DecisionVerificationRule) { r.PayeeContains = "Employer" }},
			{"category", func(r *DecisionVerificationRule) { r.Category = "income" }},
			{"fromAccount", func(r *DecisionVerificationRule) { r.FromAccount = "checking" }},
			{"toAccount", func(r *DecisionVerificationRule) { r.ToAccount = "taxable-1" }},
			{"accountId", func(r *DecisionVerificationRule) { r.AccountID = "taxable-1" }},
			{"side", func(r *DecisionVerificationRule) { r.Side = DecisionVerificationTradeSideBuy }},
			{"symbol", func(r *DecisionVerificationRule) { r.Symbol = "VTI" }},
		} {
			r := basePaycheck()
			tc.mutate(&r)
			assertDecisionInvalidPointer(t, r.Validate(), "/"+tc.field)
		}
	})

	t.Run("strict JSON decoding rejects non-cent precision, unknown fields, and blank optional selectors", func(t *testing.T) {
		var rule DecisionVerificationRule
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"kind":"bank_posting","windowStart":"2026-07-01","windowEnd":"2026-07-31","expectedAmount":{"currency":"USD","amount":"100.001"},"direction":"outflow"}`), &rule), "/expectedAmount/amount")
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"kind":"bank_posting","windowStart":"2026-07-01","windowEnd":"2026-07-31","expectedAmount":{"currency":"USD","amount":"100.00"},"direction":"outflow","unknown":true}`), &rule), "/unknown")
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"kind":"bank_posting","windowStart":"2026-07-01","windowEnd":"2026-07-31","expectedAmount":{"currency":"USD","amount":"100.00"},"direction":"outflow","destination":"  "}`), &rule), "/destination")
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"kind":"bank_posting","windowStart":"2026-07-01","windowEnd":"2026-07-31","expectedAmount":{"currency":"USD","amount":"100.00"},"direction":"outflow","matchMode":""}`), &rule), "/matchMode")
	})
}

func TestExceptionStateTypes(t *testing.T) {
	t.Parallel()

	t.Run("exported constants, collection names, and status enum", func(t *testing.T) {
		if ExceptionStateSchemaVersion != 1 {
			t.Fatalf("ExceptionStateSchemaVersion = %d, want 1", ExceptionStateSchemaVersion)
		}
		if exceptionStateCollection != "exceptionstate" ||
			exceptionStateCurrentCollection != "v1/exceptionstate" ||
			exceptionStateRevisionCollection != "v1/exceptionstaterev" {
			t.Fatalf("unexpected collection constants: %q / %q / %q",
				exceptionStateCollection, exceptionStateCurrentCollection, exceptionStateRevisionCollection)
		}

		for _, st := range []ExceptionStatus{
			ExceptionStatusOpen,
			ExceptionStatusAcknowledged,
			ExceptionStatusSnoozed,
			ExceptionStatusResolved,
		} {
			if !st.IsValid() || st.String() == "" {
				t.Fatalf("expected ExceptionStatus %q to be valid", st)
			}
		}
		for _, bad := range []ExceptionStatus{"", "dismissed", "SNOOZED", "closed"} {
			if bad.IsValid() {
				t.Fatalf("expected ExceptionStatus %q to be invalid", bad)
			}
		}
	})

	t.Run("JSON round-trips for ExceptionState and all 4 CRUD requests", func(t *testing.T) {
		ex := sampleExceptionStateSnoozed()
		ex.Note = "  " + ex.Note + "  "
		canon, err := ex.Canonical()
		if err != nil {
			t.Fatalf("Canonical failed: %v", err)
		}
		if canon.Note != "Landlord deposits check mid-month while traveling" {
			t.Fatalf("expected trimmed note, got %q", canon.Note)
		}
		raw, err := json.Marshal(canon)
		if err != nil {
			t.Fatalf("marshal ExceptionState: %v", err)
		}
		var decoded ExceptionState
		if err := json.Unmarshal(raw, &decoded); err != nil || decoded.Validate() != nil {
			t.Fatalf("ExceptionState round-trip failed: err=%v validate=%v", err, decoded.Validate())
		}

		saveReq := SaveExceptionStateRequest{
			Payload:          canon,
			EffectiveAt:      "2026-07-02",
			ExpectedRevision: Revision("1"),
			ActorEntityID:    "person-alex",
			SourceDocID:      "doc-note-1",
			ProposalID:       "prop-100",
		}
		rawSave, _ := json.Marshal(saveReq)
		var decSave SaveExceptionStateRequest
		if err := json.Unmarshal(rawSave, &decSave); err != nil || decSave.Validate() != nil {
			t.Fatalf("SaveExceptionStateRequest round-trip failed: err=%v validate=%v", err, decSave.Validate())
		}

		getReq := GetExceptionStateRequest{Fingerprint: canon.Fingerprint, AsOf: "2026-07-10"}
		rawGet, _ := json.Marshal(getReq)
		var decGet GetExceptionStateRequest
		if err := json.Unmarshal(rawGet, &decGet); err != nil || decGet.Validate() != nil {
			t.Fatalf("GetExceptionStateRequest round-trip failed: err=%v validate=%v", err, decGet.Validate())
		}

		listReq := ListExceptionStatesRequest{Status: ExceptionStatusSnoozed, Prefix: "bill_variance:", AsOf: "2026-07-10"}
		rawList, _ := json.Marshal(listReq)
		var decList ListExceptionStatesRequest
		if err := json.Unmarshal(rawList, &decList); err != nil || decList.Validate() != nil {
			t.Fatalf("ListExceptionStatesRequest round-trip failed: err=%v validate=%v", err, decList.Validate())
		}

		archReq := ArchiveExceptionStateRequest{
			Fingerprint:      canon.Fingerprint,
			EffectiveAt:      "2026-07-20",
			ExpectedRevision: Revision("2"),
			ActorEntityID:    "person-alex",
		}
		rawArch, _ := json.Marshal(archReq)
		var decArch ArchiveExceptionStateRequest
		if err := json.Unmarshal(rawArch, &decArch); err != nil || decArch.Validate() != nil {
			t.Fatalf("ArchiveExceptionStateRequest round-trip failed: err=%v validate=%v", err, decArch.Validate())
		}
	})
}

func TestExceptionStateValidation(t *testing.T) {
	t.Parallel()

	t.Run("accepts every canonical OpportunityItem.ID fingerprint and rejects malformed fingerprints", func(t *testing.T) {
		validFingerprints := []string{
			"cash_calendar:breach:2026-07-15",
			"bill_variance:missing:rent:2026-07-01",
			"bill_variance:changed:rent:2026-07-01",
			"tax_loss_harvesting:lot:taxable-1:lot-a",
			"roth_conversion:headroom:2026:ira-1:roth-1",
			"debt_payoff:avalanche",
			"mortgage_refinance:home-loan",
			"rmd_qcd:rmd:2026:ira-1",
			"social_security:optimal_claiming",
			"education_529:roth_rollover",
			"hsa_strategy:invest_and_defer",
			"healthcare_bridge:cash_shortfall:cobra",
			"healthcare_bridge:savings:aca_silver",
			"healthcare_bridge:fpl_cliff_400",
			"household_risk:emergency_runway_shortfall",
			"household_risk:term_life_expiring:pol-term-1",
			"household_risk:life_coverage_gap",
			"household_risk:umbrella_liability_gap",
			"household_risk:equity_concentration:ACME",
			"household_risk:equity_concentration:employer_equity",
			"custom/review:2026.Q3-item_1",
			"a",
			strings.Repeat("x", ExceptionStateMaxFingerprintBytes),
		}
		for _, fp := range validFingerprints {
			ex := ExceptionState{
				Fingerprint: fp,
				Status:      ExceptionStatusAcknowledged,
			}
			if err := ex.Validate(); err != nil {
				t.Fatalf("fingerprint %q should be accepted: %v", fp, err)
			}
		}

		invalidFingerprints := []string{
			"",
			":leading-colon",
			"-leading-dash",
			"_leading-underscore",
			".leading-dot",
			"/leading-slash",
			"has space",
			"has\nnewline",
			"has?query",
			"has#fragment",
			"non-ascii-é",
			strings.Repeat("x", ExceptionStateMaxFingerprintBytes+1),
		}
		for _, fp := range invalidFingerprints {
			ex := ExceptionState{
				Fingerprint: fp,
				Status:      ExceptionStatusOpen,
			}
			assertDecisionInvalidPointer(t, ex.Validate(), "/fingerprint")
		}
	})

	t.Run("snoozedUntil required iff status == snoozed and forbidden otherwise", func(t *testing.T) {
		snoozedMissing := ExceptionState{
			Fingerprint: "cash_calendar:breach:2026-07-15",
			Status:      ExceptionStatusSnoozed,
		}
		assertDecisionInvalidPointer(t, snoozedMissing.Validate(), "/snoozedUntil")

		snoozedBadDate := ExceptionState{
			Fingerprint:  "cash_calendar:breach:2026-07-15",
			Status:       ExceptionStatusSnoozed,
			SnoozedUntil: "2026-02-29",
		}
		assertDecisionInvalidPointer(t, snoozedBadDate.Validate(), "/snoozedUntil")

		snoozedValid := ExceptionState{
			Fingerprint:  "cash_calendar:breach:2026-07-15",
			Status:       ExceptionStatusSnoozed,
			SnoozedUntil: "2026-08-01",
		}
		if err := snoozedValid.Validate(); err != nil {
			t.Fatalf("valid snoozed ExceptionState failed: %v", err)
		}

		for _, nonSnoozed := range []ExceptionStatus{
			ExceptionStatusOpen,
			ExceptionStatusAcknowledged,
			ExceptionStatusResolved,
		} {
			ok := ExceptionState{
				Fingerprint: "cash_calendar:breach:2026-07-15",
				Status:      nonSnoozed,
			}
			if err := ok.Validate(); err != nil {
				t.Fatalf("%s without snoozedUntil should pass: %v", nonSnoozed, err)
			}

			bad := ok
			bad.SnoozedUntil = "2026-08-01"
			assertDecisionInvalidPointer(t, bad.Validate(), "/snoozedUntil")
		}
	})

	t.Run("note and updatedBy bounds and offline secret rejection without echo", func(t *testing.T) {
		okMaxNote := ExceptionState{
			Fingerprint: "debt_payoff:avalanche",
			Status:      ExceptionStatusAcknowledged,
			Note:        strings.Repeat("n", ExceptionStateMaxNoteBytes),
			UpdatedBy:   strings.Repeat("u", ExceptionStateMaxUpdatedByBytes),
		}
		if err := okMaxNote.Validate(); err != nil {
			t.Fatalf("max-length note and updatedBy should pass: %v", err)
		}

		overNote := okMaxNote
		overNote.Note = strings.Repeat("n", ExceptionStateMaxNoteBytes+1)
		assertDecisionInvalidPointer(t, overNote.Validate(), "/note")

		ctrlNote := okMaxNote
		ctrlNote.Note = "line1\nline2"
		assertDecisionInvalidPointer(t, ctrlNote.Validate(), "/note")

		overUpdatedBy := okMaxNote
		overUpdatedBy.UpdatedBy = strings.Repeat("u", ExceptionStateMaxUpdatedByBytes+1)
		assertDecisionInvalidPointer(t, overUpdatedBy.Validate(), "/updatedBy")

		spaceUpdatedBy := okMaxNote
		spaceUpdatedBy.UpdatedBy = " person-alex "
		assertDecisionInvalidPointer(t, spaceUpdatedBy.Validate(), "/updatedBy")

		for _, secret := range []string{
			testDecisionSecretPEM,
			testDecisionSecretXprv,
			testDecisionSecretHex64,
			testDecisionSecretBIP39,
			testDecisionSecretLabel,
		} {
			badNote := ExceptionState{
				Fingerprint: "household_risk:umbrella_liability_gap",
				Status:      ExceptionStatusAcknowledged,
				Note:        "Note " + secret,
			}
			err := badNote.Validate()
			assertDecisionInvalidPointer(t, err, "/note")
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("secret leaked in note error: %v", err)
			}

			badUpdatedBy := ExceptionState{
				Fingerprint: "household_risk:umbrella_liability_gap",
				Status:      ExceptionStatusAcknowledged,
				UpdatedBy:   secret,
			}
			if !strings.Contains(secret, "\n") && len(secret) <= ExceptionStateMaxUpdatedByBytes {
				err = badUpdatedBy.Validate()
				assertDecisionInvalidPointer(t, err, "/updatedBy")
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("secret leaked in updatedBy error: %v", err)
				}
			}
		}
	})

	t.Run("strict contractjson decoding and CRUD request validation", func(t *testing.T) {
		var ex ExceptionState
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"fingerprint":"debt_payoff:avalanche","status":"open","extra":1}`), &ex), "/extra")
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"fingerprint":"debt_payoff:avalanche","status":"open","status":"resolved"}`), &ex), "/status")
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"fingerprint":"debt_payoff:avalanche","status":"open","note":null}`), &ex), "/note")
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"fingerprint":"debt_payoff:avalanche","status":"open","note":"   "}`), &ex), "/note")
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"fingerprint":"debt_payoff:avalanche","status":"open","snoozedUntil":""}`), &ex), "/snoozedUntil")
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"fingerprint":"debt_payoff:avalanche","status":"open","updatedBy":""}`), &ex), "/updatedBy")

		var listReq ListExceptionStatesRequest
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"prefix":""}`), &listReq), "/prefix")
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"status":""}`), &listReq), "/status")
		assertDecisionInvalidPointer(t, json.Unmarshal([]byte(`{"asOf":""}`), &listReq), "/asOf")

		badList := ListExceptionStatesRequest{Prefix: ":bad-prefix"}
		assertDecisionInvalidPointer(t, badList.Validate(), "/prefix")

		badSave := SaveExceptionStateRequest{
			Payload: ExceptionState{
				Fingerprint: "cash_calendar:breach:2026-07-15",
				Status:      ExceptionStatusSnoozed,
			},
			EffectiveAt: "2026-07-01",
		}
		assertDecisionInvalidPointer(t, badSave.Validate(), "/payload/snoozedUntil")

		badArch := ArchiveExceptionStateRequest{
			Fingerprint:      "cash_calendar:breach:2026-07-15",
			EffectiveAt:      "2026-07-01",
			ExpectedRevision: Revision("bad"),
		}
		assertDecisionInvalidPointer(t, badArch.Validate(), "/expectedRevision")
	})
}
