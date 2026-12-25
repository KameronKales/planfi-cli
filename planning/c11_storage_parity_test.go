package planning

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// TestC11StorageNativeCurrencyPrecisionParity enforces 1:1 parity between
// planning.nativeCurrencyPrecision and storage.C11NativeCurrencyPrecision across
// all 17,576 three-letter uppercase ISO codes plus malformed inputs.
func TestC11StorageNativeCurrencyPrecisionParity(t *testing.T) {
	var buf [3]byte
	for a := byte('A'); a <= 'Z'; a++ {
		buf[0] = a
		for b := byte('A'); b <= 'Z'; b++ {
			buf[1] = b
			for c := byte('A'); c <= 'Z'; c++ {
				buf[2] = c
				code := string(buf[:])
				wantPrec, wantOK := nativeCurrencyPrecision(code)
				gotPrec, gotOK := storage.C11NativeCurrencyPrecision(code)
				if gotPrec != wantPrec || gotOK != wantOK {
					t.Fatalf("currency %q: storage=(%d, %v), planning=(%d, %v)", code, gotPrec, gotOK, wantPrec, wantOK)
				}
			}
		}
	}
	for _, bad := range []string{"", "US", "USDD", "usd", "EUR ", "123"} {
		wantPrec, wantOK := nativeCurrencyPrecision(bad)
		gotPrec, gotOK := storage.C11NativeCurrencyPrecision(bad)
		if gotPrec != wantPrec || gotOK != wantOK {
			t.Fatalf("invalid currency %q: storage=(%d, %v), planning=(%d, %v)", bad, gotPrec, gotOK, wantPrec, wantOK)
		}
	}
}

// TestC11StorageCredentialHygieneParity enforces 1:1 parity between
// planning.ValidateNoCredentialMaterial and storage.DetectStoredCredentialMaterial.
func TestC11StorageCredentialHygieneParity(t *testing.T) {
	cases := []struct {
		name string
		text string
	}{
		{"empty", ""},
		{"benign_note", "Verified against signed 2026 declarations page."},
		{"benign_bearer_bond", "Bearer bond certificate held in safety deposit box"},
		{"benign_basic_checking", "Basic checking account statement"},
		{"benign_basic_title_case", "Basic Checking balance reconciled"},
		{"benign_https_url", "https://docs.example.test/statements/2026"},
		{"pem_private_key", "-----BEGIN RSA PRIVATE KEY-----\nMIIE..."},
		{"hd_xprv", "xprv9s21ZrQH143K3QTDL4LXw2F7HEK3wJUD2nW2nRk4stbPy6cq3jPPqjiChkVvvNKmPGJxWUtg6LnF5kejMRNNU3TGtRBeJgk33yuGBxrMPHi"},
		{"wif_key", "5HueCGU8rMjxEXxiPuD5BDku4MkFqeZyd4dZ1jvhTVqvbTLvyTJ"},
		{"nostr_nsec", "nsec1vl029mgpspedva04g90vltkh6fvh240zqtv9k0t9af8935ke9laqsnlfe5"},
		{"age_secret", "AGE-SECRET-KEY-1QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ"},
		{"hex_256bit_key", "0x0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
		{"bip39_phrase", "abandon ability able about above absent absorb abstract absurd abuse access accident"},
		{"explicit_mnemonic_label", "mnemonic: word1 word2"},
		{"credential_url", "https://user:secretpass@bridge.simplefin.org/simplefin"},
		{"query_access_token", "https://api.example.test/v1?access_token=abc12345"},
		{"query_api_key", "https://api.example.test/v1?api_key=xyz98765"},
		{"auth_header_bearer", "Authorization: Bearer abcdef1234567890"},
		{"standalone_bearer_token", "Bearer tok_1234567890abcdef"},
		{"standalone_bearer_mixed", "Bearer aBcDeFgHiJ"},
		{"standalone_basic_base64", "Basic dXNlcjpwYXNz"},
		{"standalone_basic_padded", "Basic YWJjZGVmZ2g="},
		{"jwt_token", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"},
		{"plaid_production", "access-production-1234abcd-5678"},
		{"plaid_sandbox", "access-sandbox-1234abcd-5678"},
		{"stripe_sk_live", "sk_live_51TestSecretKey12345"},
		{"stripe_pk_live", "pk_live_51TestPublicKey12345"},
		{"stripe_rk_live", "rk_live_51TestRestricted12345"},
		{"explicit_password_label", "password: my-secret-value"},
		{"explicit_bridge_url_label", "bridge_url=https://example.test"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantReject := ValidateNoCredentialMaterial("notes", tc.text) != nil
			_, gotReject := storage.DetectStoredCredentialMaterial(tc.text)
			if gotReject != wantReject {
				t.Fatalf("%s (%q): storage reject=%v, planning reject=%v", tc.name, tc.text, gotReject, wantReject)
			}
		})
	}
}

// TestC11PlanningContractsRoundTripThroughStorageVerify ensures every canonical
// EvidenceRef/v1 and ExtractionIntake/v1 produced by planning/evidence_types.go
// passes internal/storage VerifyReader with zero issues.
func TestC11PlanningContractsRoundTripThroughStorageVerify(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 30, 14, 0, 0, 0, time.UTC)
	shaDoc := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	shaContent := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	usdAmt := USDFromCents(150000000)
	bpsVal := 675
	intVal := int64(250000)
	boolVal := true
	strVal := "Bearer bond certificate"
	rank10 := 10
	conf99 := 9900
	p1 := 1
	p2 := 2

	evs := []EvidenceRef{
		{
			ID:                 "ev-p-usd",
			TargetRef:          EvidenceTargetRef("policy:term-20y"),
			FieldPath:          "/coverageAmount",
			Value:              EvidenceValue{Kind: EvidenceValueUSD, USD: &usdAmt},
			DocumentRefID:      "doc-pol-1",
			DocumentSHA256:     shaDoc,
			Locator:            &EvidenceLocator{PageStart: &p1, PageEnd: &p2, Section: "Declarations", LineOrBox: "Box 4", CharacterSpan: "10:42"},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T14:00:00Z",
			ExtractionMethod:   EvidenceMethodOCRExtraction,
			QualityState:       EvidenceQualityUnverifiedExtraction,
			VerificationStatus: EvidenceVerificationUnverified,
			AuthorityRank:      &rank10,
			ModelConfidenceBps: &conf99,
			ExtractionAgent:    "local-ocr-v1",
			IntakeID:           "intake-p-1",
		},
		{
			ID:                 "ev-p-eur",
			TargetRef:          EvidenceTargetRef("account:ubs-zurich"),
			FieldPath:          "/balance",
			Value:              EvidenceValue{Kind: EvidenceValueCurrencyAmount, CurrencyAmount: &CurrencyAmount{Currency: "EUR", Amount: "4250.75"}},
			DataSourceID:       "src-ubs",
			DataSourceDomain:   DataSourceDomainBalances,
			SourceRecordID:     "ubs-bal-2026-06",
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T14:00:00Z",
			ExtractionMethod:   EvidenceMethodAuthoritativeFeed,
			QualityState:       EvidenceQualityAuthoritativeObserved,
			VerificationStatus: EvidenceVerificationVerified,
		},
		{
			ID:                 "ev-p-bps",
			TargetRef:          EvidenceTargetRef("loan:mortgage-1"),
			FieldPath:          "/rateBps",
			Value:              EvidenceValue{Kind: EvidenceValueBps, Bps: &bpsVal},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T14:00:00Z",
			ExtractionMethod:   EvidenceMethodManualEntry,
			QualityState:       EvidenceQualityManualAttested,
			VerificationStatus: EvidenceVerificationVerified,
			VerifiedAt:         "2026-06-30T14:05:00Z",
			VerifiedByEntityID: "entity-alex",
		},
		{
			ID:                 "ev-p-date",
			TargetRef:          EvidenceTargetRef("instrument:trust-1"),
			FieldPath:          "/effectiveDate",
			Value:              EvidenceValue{Kind: EvidenceValueDate, Date: "2024-03-15"},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T14:00:00Z",
			ExtractionMethod:   EvidenceMethodDerivedCalculation,
			QualityState:       EvidenceQualityInferred,
			VerificationStatus: EvidenceVerificationUnverified,
		},
		{
			ID:                 "ev-p-int",
			TargetRef:          EvidenceTargetRef("tax:2026%2Fentity-alex"),
			FieldPath:          "/dependents",
			Value:              EvidenceValue{Kind: EvidenceValueInteger, Integer: &intVal},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T14:00:00Z",
			ExtractionMethod:   EvidenceMethodManualEntry,
			QualityState:       EvidenceQualityEstimated,
			VerificationStatus: EvidenceVerificationUnverified,
		},
		{
			ID:                 "ev-p-bool",
			TargetRef:          EvidenceTargetRef("ownership:account%3Avanguard"),
			FieldPath:          "/revocable",
			Value:              EvidenceValue{Kind: EvidenceValueBoolean, Boolean: &boolVal},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T14:00:00Z",
			ExtractionMethod:   EvidenceMethodManualEntry,
			QualityState:       EvidenceQualityManualAttested,
			VerificationStatus: EvidenceVerificationVerified,
			VerifiedAt:         "2026-06-30T14:05:00Z",
			VerifiedByEntityID: "entity-alex",
			RelatedRevisions: []EvidenceRelatedRevision{
				{TargetRef: AuditLogTargetRef{Domain: "ownership-edge", KeyParts: []string{"account:vanguard"}}, Revision: RevisionFromInt64(1)},
			},
		},
		{
			ID:                 "ev-p-str",
			TargetRef:          EvidenceTargetRef("doc:doc-pol-1"),
			FieldPath:          "/instrumentNote",
			Value:              EvidenceValue{Kind: EvidenceValueString, String: &strVal},
			EffectiveDate:      "2026-06-30",
			ObservedAt:         "2026-06-30T14:00:00Z",
			ExtractionMethod:   EvidenceMethodManualEntry,
			QualityState:       EvidenceQualityEstimated,
			VerificationStatus: EvidenceVerificationUnverified,
		},
	}

	intake, err := (ExtractionIntake{
		ID:                   "intake-p-1",
		DocumentRefID:        "doc-pol-1",
		DocumentSHA256:       shaDoc,
		DocumentProfile:      ExtractionProfileInsurancePolicy,
		ExtractionMethod:     EvidenceMethodOCRExtraction,
		ExtractionAgent:      "local-ocr-v1",
		Completeness:         IntakeCompletenessPartial,
		ContentDigest:        shaContent,
		ExtractedEvidenceIDs: []string{"ev-p-usd", "ev-p-eur"},
		UnextractedFields:    []string{"/rider/waiver"},
		StagedProposalID:     "prop-pol-1",
		ConflictCount:        0,
		Warnings:             []string{"Page 2 faint scan"},
		ObservedAt:           "2026-06-30T14:00:00Z",
		Notes:                "Parity test intake.",
	}).Canonical()
	if err != nil {
		t.Fatalf("ExtractionIntake.Canonical: %v", err)
	}

	st := memory.New()
	defer st.Close()

	writeDualC11 := func(w household.Writer, curCol, revCol, id, eff string, payload []byte) error {
		envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: 1,
			Revision:      "1",
			Status:        storage.EnvelopeStatusActive,
			EffectiveAt:   eff,
			RecordedAt:    t1.Format(time.RFC3339),
			Payload:       json.RawMessage(payload),
		})
		if err != nil {
			return err
		}
		curBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: string(envBytes)})
		if err != nil {
			return err
		}
		return storage.WriteDual(w, storage.DualWriteRequest{
			CurrentCollection:  curCol,
			RevisionCollection: revCol,
			EntityParts:        []string{id},
			CurrentValue:       curBytes,
			SchemaVersion:      1,
			Revision:           1,
			EffectiveAt:        eff,
			RecordedAt:         t1,
			Payload:            json.RawMessage(payload),
		})
	}

	if err := st.Update(ctx, func(w household.Writer) error {
		for _, rawEv := range evs {
			ev, err := rawEv.Canonical()
			if err != nil {
				return err
			}
			if err := ev.ValidateStored(); err != nil {
				return err
			}
			payload, err := json.Marshal(ev)
			if err != nil {
				return err
			}
			if err := writeDualC11(w, EvidenceRefCollection, EvidenceRefRevisionCollection, ev.ID, ev.EffectiveDate, payload); err != nil {
				return err
			}
		}
		inPayload, err := json.Marshal(intake)
		if err != nil {
			return err
		}
		return writeDualC11(w, ExtractionIntakeCollection, ExtractionIntakeRevisionCollection, intake.ID, "2026-06-30", inPayload)
	}); err != nil {
		t.Fatalf("seed canonical C11 planning records: %v", err)
	}

	if err := st.View(ctx, func(r household.Reader) error {
		records, issues, err := storage.VerifyReader(r, storage.Version)
		if err != nil {
			return err
		}
		if len(issues) != 0 {
			t.Fatalf("VerifyReader reported issues for canonical planning C11 payloads: %+v", issues)
		}
		if records["evidence_ref"] != int64(len(evs)) || records["extraction_intake"] != 1 {
			t.Fatalf("unexpected C11 record counts: %+v", records)
		}
		return nil
	}); err != nil {
		t.Fatalf("View VerifyReader: %v", err)
	}
}
