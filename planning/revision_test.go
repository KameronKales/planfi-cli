package planning

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
)

func TestRevisionHelpers(t *testing.T) {
	cases := []struct {
		in    int64
		want  Revision
		empty bool
	}{
		{math.MinInt64, "", true},
		{-1, "", true},
		{0, "", true},
		{1, "1", false},
		{42, "42", false},
		{math.MaxInt64, Revision(strconv.FormatInt(math.MaxInt64, 10)), false},
	}
	for _, tc := range cases {
		got := RevisionFromInt64(tc.in)
		if got != tc.want {
			t.Errorf("RevisionFromInt64(%d) = %q, want %q", tc.in, got, tc.want)
		}
		if got.IsEmpty() != tc.empty {
			t.Errorf("RevisionFromInt64(%d).IsEmpty() = %v, want %v", tc.in, got.IsEmpty(), tc.empty)
		}
		if got.String() != string(tc.want) {
			t.Errorf("RevisionFromInt64(%d).String() = %q, want %q", tc.in, got.String(), string(tc.want))
		}
	}
}

func TestRevisionMarshalJSON(t *testing.T) {
	cases := []struct {
		in   Revision
		want string
	}{
		{"", `""`},
		{"0", `"0"`},
		{"1", `"1"`},
		{RevisionFromInt64(0), `""`},
		{RevisionFromInt64(1), `"1"`},
		{RevisionFromInt64(math.MaxInt64), `"9223372036854775807"`},
		{"fca3718d0123456789abcdef01234567", `"fca3718d0123456789abcdef01234567"`},
		{"sha256:abcdef012345", `"sha256:abcdef012345"`},
		{`quote"and\slash`, `"quote\"and\\slash"`},
	}
	for _, tc := range cases {
		raw, err := json.Marshal(tc.in)
		if err != nil {
			t.Fatalf("json.Marshal(%q) error: %v", tc.in, err)
		}
		if string(raw) != tc.want {
			t.Errorf("json.Marshal(%q) = %s, want %s", tc.in, raw, tc.want)
		}
	}

	type envelope struct {
		Revision Revision            `json:"revision,omitempty"`
		Map      map[string]Revision `json:"map,omitempty"`
	}
	emptyRaw, err := json.Marshal(envelope{})
	if err != nil {
		t.Fatal(err)
	}
	if string(emptyRaw) != `{}` {
		t.Errorf("empty omitempty struct marshaled as %s, want {}", emptyRaw)
	}
	popRaw, err := json.Marshal(envelope{
		Revision: RevisionFromInt64(3),
		Map:      map[string]Revision{"broker": RevisionFromInt64(2)},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantPop := `{"revision":"3","map":{"broker":"2"}}`
	if string(popRaw) != wantPop {
		t.Errorf("populated struct marshaled as %s, want %s", popRaw, wantPop)
	}
}

func TestRevisionUnmarshalJSON(t *testing.T) {
	valid := []struct {
		name string
		raw  string
		want Revision
	}{
		{"empty_string", `""`, ""},
		{"string_zero", `"0"`, "0"},
		{"string_one", `"1"`, "1"},
		{"hex_token", `"fca3718d0123456789abcdef01234567"`, "fca3718d0123456789abcdef01234567"},
		{"sha256_digest", `"sha256:deadbeef"`, "sha256:deadbeef"},
		{"escaped_string", `"a\"b\\c"`, `a"b\c`},
		{"padded_string", `  "42"  `, "42"},
		{"legacy_int_zero", `0`, ""},
		{"legacy_int_one", `1`, "1"},
		{"legacy_int_42", `42`, "42"},
		{"legacy_int_max_int64", `9223372036854775807`, "9223372036854775807"},
		{"padded_legacy_int", "\t\n 17 \r\n", "17"},
	}
	for _, tc := range valid {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			var got Revision
			if err := json.Unmarshal([]byte(tc.raw), &got); err != nil {
				t.Fatalf("json.Unmarshal(%s) failed: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Errorf("json.Unmarshal(%s) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}

	invalid := []struct {
		name   string
		raw    string
		direct bool
	}{
		{"negative_one", `-1`, false},
		{"negative_zero", `-0`, false},
		{"negative_min_int64", `-9223372036854775808`, false},
		{"fractional_1_5", `1.5`, false},
		{"fractional_1_0", `1.0`, false},
		{"fractional_0_0", `0.0`, false},
		{"exponent_1e0", `1e0`, false},
		{"exponent_1e2", `1e2`, false},
		{"exponent_1E5", `1E5`, false},
		{"overflow_max_int64_plus_1", `9223372036854775808`, false},
		{"overflow_uint64_max", `18446744073709551615`, false},
		{"overflow_huge", `99999999999999999999999999999`, false},
		{"bool_true", `true`, false},
		{"bool_false", `false`, false},
		{"null_non_pointer", `null`, false},
		{"array_empty", `[]`, false},
		{"array_int", `[1]`, false},
		{"object_empty", `{}`, false},
		{"object_nested", `{"revision":"1"}`, false},
		{"leading_zero_direct", `01`, true},
		{"empty_bytes_direct", ``, true},
		{"whitespace_only_direct", `   `, true},
	}
	for _, tc := range invalid {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			got := Revision("preserved")
			var err error
			if tc.direct {
				err = got.UnmarshalJSON([]byte(tc.raw))
			} else {
				err = json.Unmarshal([]byte(tc.raw), &got)
			}
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("Unmarshal(%s) error = %v, want ErrInvalidInput", tc.raw, err)
			}
			if got != "preserved" {
				t.Errorf("Unmarshal(%s) mutated receiver to %q on error", tc.raw, got)
			}
		})
	}

	// Non-pointer field rejects null, whereas pointer field decodes JSON null as nil.
	type nonPtr struct {
		Revision Revision `json:"revision"`
	}
	var np nonPtr
	if err := json.Unmarshal([]byte(`{"revision":null}`), &np); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("non-pointer null revision error = %v, want ErrInvalidInput", err)
	}
	type ptrStruct struct {
		Revision *Revision `json:"revision,omitempty"`
	}
	initial := Revision("1")
	p := ptrStruct{Revision: &initial}
	if err := json.Unmarshal([]byte(`{"revision":null}`), &p); err != nil {
		t.Fatalf("pointer null revision failed: %v", err)
	}
	if p.Revision != nil {
		t.Errorf("pointer null revision = %v, want nil", *p.Revision)
	}

	// Map of revisions decodes mixed strings and legacy integers, and rejects invalid entries.
	var revMap map[string]Revision
	if err := json.Unmarshal([]byte(`{"a":"1","b":2,"c":0,"d":"deadbeef"}`), &revMap); err != nil {
		t.Fatalf("map unmarshal failed: %v", err)
	}
	if revMap["a"] != "1" || revMap["b"] != "2" || revMap["c"] != "" || revMap["d"] != "deadbeef" {
		t.Errorf("unexpected decoded revision map: %+v", revMap)
	}
	if err := json.Unmarshal([]byte(`{"a":1.0}`), &revMap); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("map fractional entry error = %v, want ErrInvalidInput", err)
	}
}

func TestCounterRevisionHelpers(t *testing.T) {
	t.Run("create_or_edit", func(t *testing.T) {
		// Create when current == 0: empty "" (from omitted, "", or legacy 0) succeeds.
		next, err := checkCreateOrEditCounterRevision("revision", "", 0)
		if err != nil || next != 1 {
			t.Fatalf("create with empty revision = (%d, %v), want (1, nil)", next, err)
		}
		// Legacy JSON 0 decodes to "" and succeeds on create.
		var legacyZero Revision
		if err := json.Unmarshal([]byte(`0`), &legacyZero); err != nil {
			t.Fatal(err)
		}
		next, err = checkCreateOrEditCounterRevision("revision", legacyZero, 0)
		if err != nil || next != 1 {
			t.Fatalf("create with legacy 0 = (%d, %v), want (1, nil)", next, err)
		}
		// Literal string "0" fails with ErrInvalidInput at /revision.
		if _, err := checkCreateOrEditCounterRevision("revision", "0", 0); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("create with literal \"0\" = %v, want ErrInvalidInput", err)
		} else if ptr, ok := InputPointer(err); !ok || ptr != "/revision" {
			t.Fatalf("create with literal \"0\" pointer = (%q, %v), want (/revision, true)", ptr, ok)
		}
		// Non-empty token when record does not exist fails with ErrRevisionConflict.
		for _, tok := range []Revision{"1", "wrong"} {
			if _, err := checkCreateOrEditCounterRevision("revision", tok, 0); !errors.Is(err, ErrRevisionConflict) || errors.Is(err, ErrInvalidInput) {
				t.Fatalf("create with %q = %v, want ErrRevisionConflict only", tok, err)
			}
		}

		// Duplicate create when current > 0 fails with ErrRevisionConflict.
		if _, err := checkCreateOrEditCounterRevision("revision", "", 1); !errors.Is(err, ErrRevisionConflict) || errors.Is(err, ErrInvalidInput) {
			t.Fatalf("duplicate create = %v, want ErrRevisionConflict only", err)
		}
		// Matching edit succeeds and increments counter.
		next, err = checkCreateOrEditCounterRevision("revision", "2", 2)
		if err != nil || next != 3 {
			t.Fatalf("matching edit = (%d, %v), want (3, nil)", next, err)
		}
		// Stale or arbitrary non-matching token fails with ErrRevisionConflict.
		for _, tok := range []Revision{"1", "3", "wrong"} {
			if _, err := checkCreateOrEditCounterRevision("revision", tok, 2); !errors.Is(err, ErrRevisionConflict) || errors.Is(err, ErrInvalidInput) {
				t.Fatalf("mismatch edit with %q = %v, want ErrRevisionConflict only", tok, err)
			}
		}
		// Literal "0" on existing record fails with ErrInvalidInput at /revision.
		if _, err := checkCreateOrEditCounterRevision("revision", "0", 2); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("edit with literal \"0\" = %v, want ErrInvalidInput", err)
		}
		// Counter overflow fails closed with ErrInvalidInput.
		if _, err := checkCreateOrEditCounterRevision("revision", RevisionFromInt64(math.MaxInt64), math.MaxInt64); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("overflow edit = %v, want ErrInvalidInput", err)
		}
		// Corrupted negative stored counter fails closed.
		if _, err := checkCreateOrEditCounterRevision("revision", "", -1); err == nil || errors.Is(err, ErrRevisionConflict) {
			t.Fatalf("negative stored counter = %v, want non-conflict error", err)
		}
	})

	t.Run("required_existing", func(t *testing.T) {
		for _, tc := range []struct {
			field string
			rev   Revision
			want  string
		}{
			{"revision", "", "/revision"},
			{"fromRevision", "0", "/fromRevision"},
			{"toRevision", "", "/toRevision"},
		} {
			if _, err := checkRequiredCounterRevision(tc.field, tc.rev, 1); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("required %s=%q error = %v, want ErrInvalidInput", tc.field, tc.rev, err)
			} else if ptr, ok := InputPointer(err); !ok || ptr != tc.want {
				t.Fatalf("required %s=%q pointer = (%q, %v), want (%q, true)", tc.field, tc.rev, ptr, ok, tc.want)
			}
		}
		next, err := checkRequiredCounterRevision("revision", "4", 4)
		if err != nil || next != 5 {
			t.Fatalf("required match = (%d, %v), want (5, nil)", next, err)
		}
		for _, tok := range []Revision{"3", "wrong"} {
			if _, err := checkRequiredCounterRevision("revision", tok, 4); !errors.Is(err, ErrRevisionConflict) || errors.Is(err, ErrInvalidInput) {
				t.Fatalf("required mismatch %q = %v, want ErrRevisionConflict only", tok, err)
			}
		}
		if _, err := checkRequiredCounterRevision("revision", RevisionFromInt64(math.MaxInt64), math.MaxInt64); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("required overflow = %v, want ErrInvalidInput", err)
		}
		if _, err := checkRequiredCounterRevision("revision", "1", 0); err == nil || errors.Is(err, ErrRevisionConflict) {
			t.Fatalf("required non-positive stored counter = %v, want non-conflict error", err)
		}
	})

	t.Run("empty_only", func(t *testing.T) {
		if err := validateEmptyRevision("revision", ""); err != nil {
			t.Fatalf("empty revision error = %v, want nil", err)
		}
		for _, tok := range []Revision{"0", "1", "abc"} {
			if err := validateEmptyRevision("revision", tok); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("non-empty %q error = %v, want ErrInvalidInput", tok, err)
			} else if ptr, ok := InputPointer(err); !ok || ptr != "/revision" {
				t.Fatalf("non-empty %q pointer = (%q, %v), want (/revision, true)", tok, ptr, ok)
			}
		}
	})

	t.Run("expected_revisions_map", func(t *testing.T) {
		if err := validateExpectedRevisions("expectedRevisions", nil); err != nil {
			t.Fatalf("nil map error = %v", err)
		}
		if err := validateExpectedRevisions("expectedRevisions", map[string]Revision{"broker": "2", "ira": "1"}); err != nil {
			t.Fatalf("valid map error = %v", err)
		}
		// Deterministic sorted-key error pointer for invalid entries.
		err := validateExpectedRevisions("expectedRevisions", map[string]Revision{"z-acct": "0", "a-acct": ""})
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid map error = %v, want ErrInvalidInput", err)
		}
		if ptr, ok := InputPointer(err); !ok || ptr != "/expectedRevisions/a-acct" {
			t.Fatalf("invalid map pointer = (%q, %v), want (/expectedRevisions/a-acct, true)", ptr, ok)
		}

		// checkExpectedRevision: absent key -> nil; match -> nil; "" / "0" -> ErrInvalidInput; mismatch -> ErrRevisionConflict.
		if err := checkExpectedRevision("expectedRevisions", "broker", map[string]Revision{"ira": "1"}, 2); err != nil {
			t.Fatalf("absent key error = %v", err)
		}
		if err := checkExpectedRevision("expectedRevisions", "broker", map[string]Revision{"broker": "2"}, 2); err != nil {
			t.Fatalf("matching key error = %v", err)
		}
		for _, bad := range []Revision{"", "0"} {
			err := checkExpectedRevision("expectedRevisions", "broker", map[string]Revision{"broker": bad}, 2)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("bad expected %q error = %v, want ErrInvalidInput", bad, err)
			}
			if ptr, ok := InputPointer(err); !ok || ptr != "/expectedRevisions/broker" {
				t.Fatalf("bad expected %q pointer = (%q, %v), want (/expectedRevisions/broker, true)", bad, ptr, ok)
			}
		}
		for _, stale := range []Revision{"1", "wrong"} {
			err := checkExpectedRevision("expectedRevisions", "broker", map[string]Revision{"broker": stale}, 2)
			if !errors.Is(err, ErrRevisionConflict) || errors.Is(err, ErrInvalidInput) {
				t.Fatalf("stale expected %q error = %v, want ErrRevisionConflict only", stale, err)
			}
			if ptr, ok := InputPointer(err); !ok || ptr != "/expectedRevisions/broker" {
				t.Fatalf("stale expected %q pointer = (%q, %v), want (/expectedRevisions/broker, true)", stale, ptr, ok)
			}
		}
	})
}

func TestRevisionStringDomainsJSONRoundTrip(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// 1. Budget: OpeningCash, Scheduled Entry, BillOverride, ReconcileMonth, BudgetRecords JSON round-trip.
	cashRev, err := h.SetOpeningCash(ctx, "2026-01-01", USDFromCents(110007), "")
	if err != nil || cashRev.IsEmpty() {
		t.Fatalf("SetOpeningCash create = (%q, %v)", cashRev, err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", USDFromCents(120000), "stale"); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("SetOpeningCash stale = %v, want ErrRevisionConflict", err)
	}
	entryRev, err := h.SaveEntry(ctx, Entry{
		ID: "electric", Name: "Electric", Kind: Expense, Frequency: Monthly,
		StartDate: "2026-01-10", Amount: USDFromCents(12550),
	}, "")
	if err != nil || entryRev.IsEmpty() {
		t.Fatalf("SaveEntry create = (%q, %v)", entryRev, err)
	}
	overrideReqRaw := `{"id":"electric","month":"2026-01","amount":{"currency":"USD","amount":"140.25"},"revision":"` + entryRev.String() + `"}`
	var overrideReq BillOverrideRequest
	if err := json.Unmarshal([]byte(overrideReqRaw), &overrideReq); err != nil {
		t.Fatalf("BillOverrideRequest unmarshal: %v", err)
	}
	entryRev, err = h.SetBillOverride(ctx, overrideReq)
	if err != nil || entryRev.IsEmpty() {
		t.Fatalf("SetBillOverride = (%q, %v)", entryRev, err)
	}
	// Invalid revision JSON on BillOverrideRequest fails with ErrInvalidInput.
	var badOverride BillOverrideRequest
	if err := json.Unmarshal([]byte(`{"id":"electric","month":"2026-01","clear":true,"revision":-1}`), &badOverride); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("BillOverrideRequest negative revision = %v, want ErrInvalidInput", err)
	}

	records, err := h.BudgetRecords(ctx)
	if err != nil {
		t.Fatal(err)
	}
	recordsJSON, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	var decodedRecords BudgetRecords
	if err := json.Unmarshal(recordsJSON, &decodedRecords); err != nil {
		t.Fatalf("BudgetRecords round-trip unmarshal: %v", err)
	}
	opening, ok := decodedRecords.OpeningCash.Value()
	if !ok || opening.Revision != cashRev || len(decodedRecords.Entries) != 1 || decodedRecords.Entries[0].Revision != entryRev {
		t.Fatalf("BudgetRecords round-trip mismatch: %+v", decodedRecords)
	}
	reconciled, err := h.ReconcileMonth(ctx, "2026-01", USDFromCents(95982), "")
	if err != nil || reconciled.Reconciliation == nil || reconciled.Reconciliation.Revision.IsEmpty() {
		t.Fatalf("ReconcileMonth = (%+v, %v)", reconciled, err)
	}
	reconciledJSON, err := json.Marshal(reconciled)
	if err != nil {
		t.Fatal(err)
	}
	var decodedMonth BudgetMonth
	if err := json.Unmarshal(reconciledJSON, &decodedMonth); err != nil {
		t.Fatalf("BudgetMonth round-trip unmarshal: %v", err)
	}
	if decodedMonth.Reconciliation == nil || decodedMonth.Reconciliation.Revision != reconciled.Reconciliation.Revision {
		t.Fatalf("BudgetMonth reconciliation revision mismatch: %+v", decodedMonth.Reconciliation)
	}
	if err := h.DeleteEntry(ctx, "electric", entryRev); err != nil {
		t.Fatalf("DeleteEntry: %v", err)
	}

	// 2. Bank & Merchant Rules: legacy integer 0 create, round-trip, ManualPosting, AttributeBankPosting, Void, Delete.
	var ruleReq MerchantRule
	if err := json.Unmarshal([]byte(`{"id":"coffee","payeeContains":"Bean","category":"dining","revision":0}`), &ruleReq); err != nil {
		t.Fatalf("MerchantRule legacy 0 unmarshal: %v", err)
	}
	if !ruleReq.Revision.IsEmpty() {
		t.Fatalf("MerchantRule legacy 0 decoded as %q, want empty", ruleReq.Revision)
	}
	savedRule, err := h.SaveMerchantRule(ctx, ruleReq)
	if err != nil || savedRule.Revision.IsEmpty() {
		t.Fatalf("SaveMerchantRule = (%+v, %v)", savedRule, err)
	}
	ruleJSON, err := json.Marshal(savedRule)
	if err != nil {
		t.Fatal(err)
	}
	var decodedRule MerchantRule
	if err := json.Unmarshal(ruleJSON, &decodedRule); err != nil || decodedRule.Revision != savedRule.Revision {
		t.Fatalf("MerchantRule round-trip = (%+v, %v)", decodedRule, err)
	}
	if _, err := h.DeleteMerchantRule(ctx, savedRule.ID, savedRule.Revision); err != nil {
		t.Fatalf("DeleteMerchantRule: %v", err)
	}

	var manualReq ManualPostingRequest
	if err := json.Unmarshal([]byte(`{"id":"groceries-1","destination":"checking","date":"2026-01-12","payee":"Market","amount":{"currency":"USD","amount":"-45.10"},"category":"groceries","revision":0}`), &manualReq); err != nil {
		t.Fatalf("ManualPostingRequest legacy 0 unmarshal: %v", err)
	}
	posted, err := h.SaveManualPosting(ctx, manualReq)
	if err != nil || posted.Revision.IsEmpty() {
		t.Fatalf("SaveManualPosting = (%+v, %v)", posted, err)
	}
	postedJSON, err := json.Marshal(posted)
	if err != nil {
		t.Fatal(err)
	}
	var decodedPosted AttributedBankPosting
	if err := json.Unmarshal(postedJSON, &decodedPosted); err != nil || decodedPosted.Revision != posted.Revision {
		t.Fatalf("AttributedBankPosting round-trip = (%+v, %v)", decodedPosted, err)
	}
	var attrReq AttributeBankPostingRequest
	if err := json.Unmarshal([]byte(`{"destination":"checking","fitId":"groceries-1","revision":"`+posted.Revision.String()+`","allocations":[{"category":"dining","amount":{"currency":"USD","amount":"45.10"}}]}`), &attrReq); err != nil {
		t.Fatalf("AttributeBankPostingRequest unmarshal: %v", err)
	}
	attributed, err := h.AttributeBankPosting(ctx, attrReq)
	if err != nil || attributed.Revision.IsEmpty() {
		t.Fatalf("AttributeBankPosting = (%+v, %v)", attributed, err)
	}
	var voidReq VoidManualPostingRequest
	if err := json.Unmarshal([]byte(`{"id":"groceries-1","destination":"checking","revision":"`+attributed.Revision.String()+`"}`), &voidReq); err != nil {
		t.Fatalf("VoidManualPostingRequest unmarshal: %v", err)
	}
	if _, err := h.VoidManualPosting(ctx, voidReq); err != nil {
		t.Fatalf("VoidManualPosting: %v", err)
	}

	// 3. Envelopes: SaveCategorySpendingTarget & DeleteCategorySpendingTarget JSON round-trip.
	var saveTargetReq SaveCategorySpendingTargetRequest
	if err := json.Unmarshal([]byte(`{"month":"2026-01","category":"groceries","target":{"currency":"USD","amount":"300.00"},"revision":0}`), &saveTargetReq); err != nil {
		t.Fatalf("SaveCategorySpendingTargetRequest legacy 0 unmarshal: %v", err)
	}
	targetReport, err := h.SaveCategorySpendingTarget(ctx, saveTargetReq)
	if err != nil || targetReport.Revision.IsEmpty() {
		t.Fatalf("SaveCategorySpendingTarget = (%+v, %v)", targetReport, err)
	}
	targetJSON, err := json.Marshal(targetReport)
	if err != nil {
		t.Fatal(err)
	}
	var decodedTarget CategorySpendingPlanReport
	if err := json.Unmarshal(targetJSON, &decodedTarget); err != nil || decodedTarget.Revision != targetReport.Revision {
		t.Fatalf("CategorySpendingPlanReport round-trip = (%+v, %v)", decodedTarget, err)
	}
	var badDelTarget DeleteCategorySpendingTargetRequest
	if err := json.Unmarshal([]byte(`{"month":"2026-01","category":"groceries","revision":true}`), &badDelTarget); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteCategorySpendingTargetRequest bool revision = %v, want ErrInvalidInput", err)
	}
	var delTargetReq DeleteCategorySpendingTargetRequest
	if err := json.Unmarshal([]byte(`{"month":"2026-01","category":"groceries","revision":"`+targetReport.Revision.String()+`"}`), &delTargetReq); err != nil {
		t.Fatalf("DeleteCategorySpendingTargetRequest unmarshal: %v", err)
	}
	if _, err := h.DeleteCategorySpendingTarget(ctx, delTargetReq); err != nil {
		t.Fatalf("DeleteCategorySpendingTarget: %v", err)
	}

	// 4. Lender Loans & Mortgage Escrow: SaveLenderLoan (custom UnmarshalJSON), RecordEscrowDisbursement, ArchiveLenderLoan.
	var badLoan LenderLoan
	if err := json.Unmarshal([]byte(`{"id":"mortgage","date":"2026-01-01","principal":{"currency":"USD","amount":"250000.00"},"revision":1.5}`), &badLoan); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("LenderLoan fractional revision = %v, want ErrInvalidInput", err)
	}
	var loanReq LenderLoan
	if err := json.Unmarshal([]byte(`{"id":"mortgage","date":"2026-01-01","principal":{"currency":"USD","amount":"250000.00"},"openingEscrow":{"currency":"USD","amount":"2500.00"},"revision":0}`), &loanReq); err != nil {
		t.Fatalf("LenderLoan legacy 0 unmarshal: %v", err)
	}
	savedLoan, err := h.SaveLenderLoan(ctx, loanReq)
	if err != nil || savedLoan.Revision.IsEmpty() {
		t.Fatalf("SaveLenderLoan = (%+v, %v)", savedLoan, err)
	}
	loanJSON, err := json.Marshal(savedLoan)
	if err != nil {
		t.Fatal(err)
	}
	var decodedLoan LenderLoan
	if err := json.Unmarshal(loanJSON, &decodedLoan); err != nil || decodedLoan.Revision != savedLoan.Revision {
		t.Fatalf("LenderLoan round-trip = (%+v, %v)", decodedLoan, err)
	}
	var escrowReq EscrowDisbursement
	if err := json.Unmarshal([]byte(`{"loanId":"mortgage","id":"tax-q1","date":"2026-01-15","category":"property-tax","amount":{"currency":"USD","amount":"600.00"},"revision":0}`), &escrowReq); err != nil {
		t.Fatalf("EscrowDisbursement legacy 0 unmarshal: %v", err)
	}
	savedEscrow, err := h.RecordEscrowDisbursement(ctx, escrowReq)
	if err != nil || savedEscrow.Revision.IsEmpty() {
		t.Fatalf("RecordEscrowDisbursement = (%+v, %v)", savedEscrow, err)
	}
	escrowJSON, err := json.Marshal(savedEscrow)
	if err != nil {
		t.Fatal(err)
	}
	var decodedEscrow EscrowDisbursement
	if err := json.Unmarshal(escrowJSON, &decodedEscrow); err != nil || decodedEscrow.Revision != savedEscrow.Revision {
		t.Fatalf("EscrowDisbursement round-trip = (%+v, %v)", decodedEscrow, err)
	}
	if _, err := h.ArchiveLenderLoan(ctx, savedLoan.ID, "stale"); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("ArchiveLenderLoan stale = %v, want ErrRevisionConflict", err)
	}
	archivedLoan, err := h.ArchiveLenderLoan(ctx, savedLoan.ID, savedLoan.Revision)
	if err != nil || !archivedLoan.Archived || archivedLoan.Revision.IsEmpty() {
		t.Fatalf("ArchiveLenderLoan = (%+v, %v)", archivedLoan, err)
	}
}

func TestParseCanonicalCounterRevisionAndBridge(t *testing.T) {
	for _, tc := range []struct {
		in   Revision
		want int64
	}{
		{"", 0},
		{"0", 0},
		{"01", 0},
		{"+1", 0},
		{"-1", 0},
		{"bogus", 0},
		{"9223372036854775808", 0},
		{"1", 1},
		{"42", 42},
		{Revision(strconv.FormatInt(math.MaxInt64, 10)), math.MaxInt64},
	} {
		if got := parseCanonicalCounterRevision(tc.in); got != tc.want {
			t.Errorf("parseCanonicalCounterRevision(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}

	if got, err := expectedRevisionsToInt64(nil); err != nil || got != nil {
		t.Fatalf("expectedRevisionsToInt64(nil) = (%v, %v), want (nil, nil)", got, err)
	}
	got, err := expectedRevisionsToInt64(map[string]Revision{
		"canonical": "3",
		"opaque":    "bogus",
		"leading0":  "01",
	})
	if err != nil {
		t.Fatalf("expectedRevisionsToInt64 valid+opaque: %v", err)
	}
	if got["canonical"] != 3 || got["opaque"] != math.MaxInt64 || got["leading0"] != math.MaxInt64 {
		t.Fatalf("expectedRevisionsToInt64 = %+v, want canonical=3 and opaque/leading0=MaxInt64", got)
	}
	if _, err := expectedRevisionsToInt64(map[string]Revision{"z": "0", "a": ""}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expectedRevisionsToInt64 invalid = %v, want ErrInvalidInput", err)
	} else if ptr, ok := InputPointer(err); !ok || ptr != "/expectedRevisions/a" {
		t.Fatalf("expectedRevisionsToInt64 invalid pointer = (%q, %v), want (/expectedRevisions/a, true)", ptr, ok)
	}
}
