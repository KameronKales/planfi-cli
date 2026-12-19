package planning

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func saveTestDecision(t *testing.T, h *Household, dec DecisionRecord) {
	t.Helper()
	if dec.SnapshotDigest == "" {
		dec.SnapshotDigest = testDecisionSnapshotDigest
	}
	if dec.Category == "" {
		dec.Category = DecisionCategoryInvesting
	}
	if dec.Summary == "" {
		dec.Summary = "Synthetic decision summary."
	}
	if dec.Rationale == "" {
		dec.Rationale = "Synthetic decision rationale."
	}
	if dec.ApprovedBy == nil {
		dec.ApprovedBy = []string{"person-alex"}
	}
	if dec.DecidedAt == "" && dec.Status != DecisionStatusProposed {
		dec.DecidedAt = "2026-06-15"
	}
	if _, err := h.SaveDecisionRecord(t.Context(), SaveDecisionRecordRequest{
		Payload:     dec,
		EffectiveAt: "2026-06-15",
	}); err != nil {
		t.Fatalf("SaveDecisionRecord(%s): %v", dec.ID, err)
	}
}

func saveTestBankPosting(t *testing.T, h *Household, p budget.BankPosting) {
	t.Helper()
	if p.Key == "" {
		p.Key = p.Destination + ":" + p.FITID
	}
	if p.Bank == "" {
		p.Bank = "test-bank"
	}
	if p.Account == "" {
		p.Account = p.Destination
	}
	err := h.db.Update(t.Context(), func(tx household.Writer) error {
		return budget.SaveBankPosting(t.Context(), tx, p)
	})
	if err != nil {
		t.Fatalf("SaveBankPosting(%s): %v", p.FITID, err)
	}
}

func assertValidVerificationResult(t *testing.T, res VerifyDecisionExecutionResult) {
	t.Helper()
	if err := res.Validate(); err != nil {
		t.Fatalf("VerifyDecisionExecutionResult.Validate() = %v; res=%+v", err, res)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal(VerifyDecisionExecutionResult): %v", err)
	}
	var decoded VerifyDecisionExecutionResult
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal(VerifyDecisionExecutionResult): %v\nraw=%s", err, raw)
	}
	if err := decoded.Validate(); err != nil {
		t.Fatalf("decoded.Validate() = %v", err)
	}
	if !reflect.DeepEqual(res, decoded) {
		t.Fatalf("JSON round-trip mismatch:\ngot:  %+v\nwant: %+v", decoded, res)
	}
}

func assertVerifyKnownUSD(t *testing.T, field string, bal Balance, wantCents int64) {
	t.Helper()
	v, ok := bal.Value()
	if !ok {
		t.Fatalf("%s: got unknown Balance{}, want known %s", field, USDFromCents(wantCents))
	}
	if v.Cents() != wantCents {
		t.Fatalf("%s = %s (%d cents), want %s (%d cents)", field, v, v.Cents(), USDFromCents(wantCents), wantCents)
	}
}

func assertVerifyUnknownBalance(t *testing.T, field string, bal Balance) {
	t.Helper()
	if v, ok := bal.Value(); ok {
		t.Fatalf("%s = known %s, want unknown Balance{}", field, v)
	}
}

func TestVerifyDecisionExecutionWorkedCaseF2BankPosting(t *testing.T) {
	t.Parallel()

	type f2Case struct {
		name         string
		amountCents  int64
		asOf         string
		allowExceed  bool
		wantStatus   DecisionVerificationStatus
		wantObserved int64
		wantVariance int64
		wantEvCount  int
	}

	cases := []f2Case{
		{
			name:         "before windowStart is pending",
			amountCents:  -250000,
			asOf:         "2026-06-14",
			wantStatus:   DecisionVerificationPending,
			wantObserved: 0,
			wantVariance: -250000,
			wantEvCount:  0,
		},
		{
			name:         "F-2(a) $2489.99 inside window is partial",
			amountCents:  -248999,
			asOf:         "2026-07-01",
			wantStatus:   DecisionVerificationPartial,
			wantObserved: 248999,
			wantVariance: -1001,
			wantEvCount:  1,
		},
		{
			name:         "F-2(a) adjacent flip on windowEnd+1 is overdue preserving observedAmount and shortfall",
			amountCents:  -248999,
			asOf:         "2026-07-16",
			wantStatus:   DecisionVerificationOverdue,
			wantObserved: 248999,
			wantVariance: -1001,
			wantEvCount:  1,
		},
		{
			name:         "F-2(b) $2490.00 exact lower tolerance bound is verified",
			amountCents:  -249000,
			asOf:         "2026-07-01",
			wantStatus:   DecisionVerificationVerified,
			wantObserved: 249000,
			wantVariance: -1000,
			wantEvCount:  1,
		},
		{
			name:         "F-2(c) $2510.00 exact upper tolerance bound is verified",
			amountCents:  -251000,
			asOf:         "2026-07-01",
			wantStatus:   DecisionVerificationVerified,
			wantObserved: 251000,
			wantVariance: 1000,
			wantEvCount:  1,
		},
		{
			name:         "F-2(d) $2510.01 exceeds upper tolerance bound when allowExceed=false",
			amountCents:  -251001,
			asOf:         "2026-07-01",
			allowExceed:  false,
			wantStatus:   DecisionVerificationVarianceExceeded,
			wantObserved: 251001,
			wantVariance: 1001,
			wantEvCount:  1,
		},
		{
			name:         "F-2(d) adjacent flip $2510.01 with allowExceed=true is verified",
			amountCents:  -251001,
			asOf:         "2026-07-01",
			allowExceed:  true,
			wantStatus:   DecisionVerificationVerified,
			wantObserved: 251001,
			wantVariance: 1001,
			wantEvCount:  1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			h := openDecisionRecordTestHousehold(t, "memory")
			seedDecisionTestEntities(t, h, "person-alex")

			saveTestDecision(t, h, DecisionRecord{
				ID:     "dec-sweep-1",
				Title:  "Sweep $2,500 to taxable brokerage",
				Status: DecisionStatusApproved,
				VerificationRule: &DecisionVerificationRule{
					Kind:           DecisionVerificationRuleBankPosting,
					WindowStart:    "2026-06-15",
					WindowEnd:      "2026-07-15",
					ExpectedAmount: USDFromCents(250000),
					Tolerance:      USDFromCents(1000),
					MatchMode:      DecisionVerificationMatchSingle,
					AllowExceed:    tc.allowExceed,
					Direction:      DecisionVerificationDirectionOutflow,
					Destination:    "checking",
				},
			})

			saveTestBankPosting(t, h, budget.BankPosting{
				Destination: "checking",
				FITID:       "fit-sweep-20260620",
				Date:        "2026-06-20",
				Name:        "Vanguard Brokerage Sweep",
				Cents:       tc.amountCents,
			})

			res, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{
				AsOf: tc.asOf,
			})
			if err != nil {
				t.Fatalf("VerifyDecisionExecution: %v", err)
			}
			assertValidVerificationResult(t, res)

			if len(res.Items) != 1 {
				t.Fatalf("len(Items) = %d, want 1", len(res.Items))
			}
			item := res.Items[0]
			if item.Status != tc.wantStatus {
				t.Fatalf("status = %q, want %q (msg=%q)", item.Status, tc.wantStatus, item.Message)
			}
			assertVerifyKnownUSD(t, "expectedAmount", item.ExpectedAmount, 250000)
			assertVerifyKnownUSD(t, "observedAmount", item.ObservedAmount, tc.wantObserved)
			assertVerifyKnownUSD(t, "variance", item.Variance, tc.wantVariance)
			if len(item.Evidence) != tc.wantEvCount {
				t.Fatalf("len(evidence) = %d, want %d", len(item.Evidence), tc.wantEvCount)
			}
			if tc.wantEvCount == 1 {
				ev := item.Evidence[0]
				if ev.RecordID != "fit-sweep-20260620" || ev.Date != "2026-06-20" || ev.Amount.Cents() != tc.wantObserved {
					t.Fatalf("unexpected evidence: %+v", ev)
				}
			}
			if tc.wantStatus == DecisionVerificationOverdue && !strings.Contains(item.Message, "10.01") {
				t.Fatalf("expected overdue partial message to include shortfall $10.01, got %q", item.Message)
			}
		})
	}
}

func TestVerifyDecisionExecutionWorkedCaseF3PaycheckActuals(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := openDecisionRecordTestHousehold(t, "memory")
	seedDecisionTestEntities(t, h, "person-alex")

	saveTestDecision(t, h, DecisionRecord{
		ID:     "dec-401k-pace",
		Title:  "Increase 401(k) employee deferral to $950/paycheck",
		Status: DecisionStatusApproved,
		VerificationRule: &DecisionVerificationRule{
			Kind:           DecisionVerificationRulePaycheckActuals,
			WindowStart:    "2026-07-01",
			WindowEnd:      "2026-07-31",
			ExpectedAmount: USDFromCents(95000),
			Tolerance:      USDFromCents(0),
			EarnerID:       "alex",
			Metric:         DecisionVerificationMetricK401EmployeePerPaycheck,
		},
	})

	stateBefore, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}

	// Before windowStart -> pending with known $0.00 observed.
	resBefore, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-06-30"})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(before window): %v", err)
	}
	assertValidVerificationResult(t, resBefore)
	if resBefore.Items[0].Status != DecisionVerificationPending {
		t.Fatalf("before window status = %q, want pending", resBefore.Items[0].Status)
	}
	assertVerifyKnownUSD(t, "observedAmount", resBefore.Items[0].ObservedAmount, 0)
	assertVerifyKnownUSD(t, "variance", resBefore.Items[0].Variance, -95000)

	// F-3(a): Missing observation inside window (and ignoring unrelated earner/metric/date).
	resMissing, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{
		AsOf: "2026-07-15",
		PaycheckObservations: []PaycheckVerificationObservation{
			{EarnerID: "sam", ObservedDate: "2026-07-10", Metric: DecisionVerificationMetricK401EmployeePerPaycheck, Amount: USDFromCents(95000)},
			{EarnerID: "alex", ObservedDate: "2026-07-10", Metric: DecisionVerificationMetricHSAEmployeePerPaycheck, Amount: USDFromCents(95000)},
			{EarnerID: "alex", ObservedDate: "2026-07-20", Metric: DecisionVerificationMetricK401EmployeePerPaycheck, Amount: USDFromCents(95000)}, // > asOf
			{EarnerID: "alex", ObservedDate: "2026-06-30", Metric: DecisionVerificationMetricK401EmployeePerPaycheck, Amount: USDFromCents(95000)}, // < windowStart
		},
	})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(missing): %v", err)
	}
	assertValidVerificationResult(t, resMissing)
	item := resMissing.Items[0]
	if item.Status != DecisionVerificationInsufficientInput {
		t.Fatalf("missing observation status = %q, want insufficient_input", item.Status)
	}
	if item.DiagnosticCode != DecisionVerificationDiagMissingPaycheckObservation {
		t.Fatalf("diagnosticCode = %q, want %q", item.DiagnosticCode, DecisionVerificationDiagMissingPaycheckObservation)
	}
	assertVerifyKnownUSD(t, "expectedAmount", item.ExpectedAmount, 95000)
	assertVerifyUnknownBalance(t, "observedAmount", item.ObservedAmount)
	assertVerifyUnknownBalance(t, "variance", item.Variance)
	if len(item.Evidence) != 0 {
		t.Fatalf("expected empty evidence, got %+v", item.Evidence)
	}

	// Missing observation AFTER windowEnd MUST remain insufficient_input (never false overdue).
	resMissingAfter, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-08-05"})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(missing after): %v", err)
	}
	assertValidVerificationResult(t, resMissingAfter)
	if resMissingAfter.Items[0].Status != DecisionVerificationInsufficientInput {
		t.Fatalf("missing after window status = %q, want insufficient_input", resMissingAfter.Items[0].Status)
	}
	assertVerifyUnknownBalance(t, "observedAmount", resMissingAfter.Items[0].ObservedAmount)

	// F-3(b): Exact match $950.00 on 2026-07-10 -> verified.
	resVerified, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{
		AsOf: "2026-07-15",
		PaycheckObservations: []PaycheckVerificationObservation{
			{EarnerID: "alex", ObservedDate: "2026-07-10", Metric: DecisionVerificationMetricK401EmployeePerPaycheck, Amount: USDFromCents(95000)},
		},
	})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(verified): %v", err)
	}
	assertValidVerificationResult(t, resVerified)
	item = resVerified.Items[0]
	if item.Status != DecisionVerificationVerified {
		t.Fatalf("verified status = %q, want verified", item.Status)
	}
	assertVerifyKnownUSD(t, "observedAmount", item.ObservedAmount, 95000)
	assertVerifyKnownUSD(t, "variance", item.Variance, 0)
	if len(item.Evidence) != 1 || item.Evidence[0].Date != "2026-07-10" || item.Evidence[0].Amount.Cents() != 95000 {
		t.Fatalf("unexpected paycheck evidence: %+v", item.Evidence)
	}

	// F-3 adjacent boundary: $949.99 -> partial (inside window) and overdue (after windowEnd).
	resPartial, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{
		AsOf: "2026-07-15",
		PaycheckObservations: []PaycheckVerificationObservation{
			{EarnerID: "alex", ObservedDate: "2026-07-10", Metric: DecisionVerificationMetricK401EmployeePerPaycheck, Amount: USDFromCents(94999)},
		},
	})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(partial): %v", err)
	}
	assertValidVerificationResult(t, resPartial)
	if resPartial.Items[0].Status != DecisionVerificationPartial {
		t.Fatalf("partial status = %q, want partial", resPartial.Items[0].Status)
	}
	assertVerifyKnownUSD(t, "observedAmount", resPartial.Items[0].ObservedAmount, 94999)
	assertVerifyKnownUSD(t, "variance", resPartial.Items[0].Variance, -1)

	resOverdue, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{
		AsOf: "2026-08-01",
		PaycheckObservations: []PaycheckVerificationObservation{
			{EarnerID: "alex", ObservedDate: "2026-07-10", Metric: DecisionVerificationMetricK401EmployeePerPaycheck, Amount: USDFromCents(94999)},
		},
	})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(overdue): %v", err)
	}
	assertValidVerificationResult(t, resOverdue)
	if resOverdue.Items[0].Status != DecisionVerificationOverdue {
		t.Fatalf("overdue status = %q, want overdue", resOverdue.Items[0].Status)
	}
	assertVerifyKnownUSD(t, "observedAmount", resOverdue.Items[0].ObservedAmount, 94999)
	assertVerifyKnownUSD(t, "variance", resOverdue.Items[0].Variance, -1)

	// $950.01 -> variance_exceeded.
	resExceed, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{
		AsOf: "2026-07-15",
		PaycheckObservations: []PaycheckVerificationObservation{
			{EarnerID: "alex", ObservedDate: "2026-07-10", Metric: DecisionVerificationMetricK401EmployeePerPaycheck, Amount: USDFromCents(95001)},
		},
	})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(exceed): %v", err)
	}
	assertValidVerificationResult(t, resExceed)
	if resExceed.Items[0].Status != DecisionVerificationVarianceExceeded {
		t.Fatalf("exceed status = %q, want variance_exceeded", resExceed.Items[0].Status)
	}
	assertVerifyKnownUSD(t, "observedAmount", resExceed.Items[0].ObservedAmount, 95001)
	assertVerifyKnownUSD(t, "variance", resExceed.Items[0].Variance, 1)

	// Expected $0.00 paycheck_actuals decision: $0.00 observation verifies; $1.00 exceeds.
	saveTestDecision(t, h, DecisionRecord{
		ID:     "dec-pause-hsa",
		Title:  "Pause HSA paycheck deduction to $0.00",
		Status: DecisionStatusApproved,
		VerificationRule: &DecisionVerificationRule{
			Kind:           DecisionVerificationRulePaycheckActuals,
			WindowStart:    "2026-07-01",
			WindowEnd:      "2026-07-31",
			ExpectedAmount: USDFromCents(0),
			Tolerance:      USDFromCents(0),
			EarnerID:       "alex",
			Metric:         DecisionVerificationMetricHSAEmployeePerPaycheck,
		},
	})
	resZero, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{
		AsOf:       "2026-07-15",
		DecisionID: "dec-pause-hsa",
		PaycheckObservations: []PaycheckVerificationObservation{
			{EarnerID: "alex", ObservedDate: "2026-07-10", Metric: DecisionVerificationMetricHSAEmployeePerPaycheck, Amount: USDFromCents(0)},
		},
	})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(zero expected): %v", err)
	}
	assertValidVerificationResult(t, resZero)
	if resZero.Items[0].Status != DecisionVerificationVerified {
		t.Fatalf("zero expected status = %q, want verified", resZero.Items[0].Status)
	}
	assertVerifyKnownUSD(t, "observedAmount", resZero.Items[0].ObservedAmount, 0)
	assertVerifyKnownUSD(t, "variance", resZero.Items[0].Variance, 0)

	// Snapshot digest stays unchanged across read-only calls for dec-401k-pace.
	if resMissing.SnapshotDigest != stateBefore.Digest || resVerified.SnapshotDigest != stateBefore.Digest {
		t.Fatalf("snapshotDigest drifted: before=%s missing=%s verified=%s", stateBefore.Digest, resMissing.SnapshotDigest, resVerified.SnapshotDigest)
	}
}

func TestVerifyDecisionExecutionBankPostingSelectorsAndTieBreaks(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := openDecisionRecordTestHousehold(t, "memory")
	seedDecisionTestEntities(t, h, "person-alex")

	// Deleted posting, wrong direction, wrong destination, wrong payee, wrong category, out-of-window postings.
	saveTestBankPosting(t, h, budget.BankPosting{
		Destination: "checking", FITID: "fit-deleted", Date: "2026-06-20", Name: "Vanguard Sweep", Cents: -250000, Deleted: true,
		Allocations: []budget.PostingAllocation{{Category: "investing", Cents: 250000}},
	})
	saveTestBankPosting(t, h, budget.BankPosting{
		Destination: "checking", FITID: "fit-inflow", Date: "2026-06-20", Name: "Vanguard Dividend", Cents: 250000,
		Allocations: []budget.PostingAllocation{{Category: "investing", Cents: 250000}},
	})
	saveTestBankPosting(t, h, budget.BankPosting{
		Destination: "savings", FITID: "fit-wrong-dest", Date: "2026-06-20", Name: "Vanguard Sweep", Cents: -250000,
		Allocations: []budget.PostingAllocation{{Category: "investing", Cents: 250000}},
	})
	saveTestBankPosting(t, h, budget.BankPosting{
		Destination: "checking", FITID: "fit-wrong-payee", Date: "2026-06-20", Name: "Fidelity Transfer", Cents: -250000,
		Allocations: []budget.PostingAllocation{{Category: "investing", Cents: 250000}},
	})
	saveTestBankPosting(t, h, budget.BankPosting{
		Destination: "checking", FITID: "fit-wrong-cat", Date: "2026-06-20", Name: "Vanguard Sweep", Cents: -250000,
		Allocations: []budget.PostingAllocation{{Category: "groceries", Cents: 250000}},
	})
	saveTestBankPosting(t, h, budget.BankPosting{
		Destination: "checking", FITID: "fit-split-partial", Date: "2026-06-21", Counterparty: "vAnGuArD brokerage", Cents: -250000,
		Allocations: []budget.PostingAllocation{
			{Category: "investing", Cents: 150000},
			{Category: "groceries", Cents: 100000},
		},
	})
	// 64-char hex FITID (must not trip secret scanner in Message).
	hexFITID := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	saveTestBankPosting(t, h, budget.BankPosting{
		Destination: "checking", FITID: hexFITID, Date: "2026-06-25", Counterparty: "VANGUARD ACH", Cents: -250000,
		Allocations: []budget.PostingAllocation{{Category: "investing", Cents: 250000}},
	})

	saveTestDecision(t, h, DecisionRecord{
		ID:     "dec-selectors",
		Title:  "Verify filtered bank posting",
		Status: DecisionStatusApproved,
		VerificationRule: &DecisionVerificationRule{
			Kind:           DecisionVerificationRuleBankPosting,
			WindowStart:    "2026-06-15",
			WindowEnd:      "2026-07-15",
			ExpectedAmount: USDFromCents(250000),
			Tolerance:      USDFromCents(1000),
			Direction:      DecisionVerificationDirectionOutflow,
			Destination:    "checking",
			PayeeContains:  "vanguard",
			Category:       "investing",
		},
	})

	// On 2026-06-22: only the split posting matches ($1,500.00 allocated to "investing" via Counterparty case-insensitive match).
	resSplit, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-06-22", DecisionID: "dec-selectors"})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(split): %v", err)
	}
	assertValidVerificationResult(t, resSplit)
	if resSplit.Items[0].Status != DecisionVerificationPartial {
		t.Fatalf("split status = %q, want partial", resSplit.Items[0].Status)
	}
	assertVerifyKnownUSD(t, "observedAmount", resSplit.Items[0].ObservedAmount, 150000)
	assertVerifyKnownUSD(t, "variance", resSplit.Items[0].Variance, -100000)

	// On 2026-06-25: 64-char hex FITID matches and verifies cleanly without failing secret validation!
	resHex, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-06-25", DecisionID: "dec-selectors"})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(hex): %v", err)
	}
	assertValidVerificationResult(t, resHex)
	if resHex.Items[0].Status != DecisionVerificationVerified || resHex.Items[0].Evidence[0].RecordID != hexFITID {
		t.Fatalf("hex FITID result = %+v", resHex.Items[0])
	}

	// Single-mode tie-breaking: earliest date -> smallest abs(cents-E) -> lex recordId.
	saveTestDecision(t, h, DecisionRecord{
		ID:     "dec-tiebreak",
		Title:  "Tie-break verification",
		Status: DecisionStatusApproved,
		VerificationRule: &DecisionVerificationRule{
			Kind:           DecisionVerificationRuleBankPosting,
			WindowStart:    "2026-08-01",
			WindowEnd:      "2026-08-31",
			ExpectedAmount: USDFromCents(100000),
			Tolerance:      USDFromCents(1000),
			Direction:      DecisionVerificationDirectionAny,
			Destination:    "tie-acct",
		},
	})
	// Later date with exact match loses to earlier date within tolerance.
	saveTestBankPosting(t, h, budget.BankPosting{Destination: "tie-acct", FITID: "fit-late-exact", Date: "2026-08-05", Name: "Late", Cents: -100000})
	// Earliest date 2026-08-02: three matches; -99500 (diff 500) beats -100800 (diff 800); between fit-b and fit-a at diff 500, fit-a wins!
	saveTestBankPosting(t, h, budget.BankPosting{Destination: "tie-acct", FITID: "fit-z-far", Date: "2026-08-02", Name: "Far", Cents: -100800})
	saveTestBankPosting(t, h, budget.BankPosting{Destination: "tie-acct", FITID: "fit-b-close", Date: "2026-08-02", Name: "CloseB", Cents: 100500})
	saveTestBankPosting(t, h, budget.BankPosting{Destination: "tie-acct", FITID: "fit-a-close", Date: "2026-08-02", Name: "CloseA", Cents: -99500})

	resTie, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-08-31", DecisionID: "dec-tiebreak"})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(tiebreak): %v", err)
	}
	assertValidVerificationResult(t, resTie)
	if resTie.Items[0].Status != DecisionVerificationVerified || resTie.Items[0].Evidence[0].RecordID != "fit-a-close" {
		t.Fatalf("tie-break winner = %+v, want fit-a-close", resTie.Items[0].Evidence)
	}

	// Direction inflow matches positive postings only.
	saveTestDecision(t, h, DecisionRecord{
		ID:     "dec-inflow",
		Title:  "Verify inflow",
		Status: DecisionStatusExecuted,
		VerificationRule: &DecisionVerificationRule{
			Kind:           DecisionVerificationRuleBankPosting,
			WindowStart:    "2026-06-15",
			WindowEnd:      "2026-07-15",
			ExpectedAmount: USDFromCents(250000),
			Direction:      DecisionVerificationDirectionInflow,
			Destination:    "checking",
		},
	})
	resInflow, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-07-01", DecisionID: "dec-inflow"})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(inflow): %v", err)
	}
	assertValidVerificationResult(t, resInflow)
	if resInflow.Items[0].Status != DecisionVerificationVerified || resInflow.Items[0].Evidence[0].RecordID != "fit-inflow" {
		t.Fatalf("inflow result = %+v, want fit-inflow verified", resInflow.Items[0])
	}

	// Mixed partial + exceed in single mode: record below L prevents variance_exceeded and reports partial/overdue.
	saveTestDecision(t, h, DecisionRecord{
		ID:     "dec-mixed-single",
		Title:  "Mixed partial and exceed single mode",
		Status: DecisionStatusApproved,
		VerificationRule: &DecisionVerificationRule{
			Kind:           DecisionVerificationRuleBankPosting,
			WindowStart:    "2026-09-01",
			WindowEnd:      "2026-09-30",
			ExpectedAmount: USDFromCents(250000),
			Tolerance:      USDFromCents(1000),
			MatchMode:      DecisionVerificationMatchSingle,
			Direction:      DecisionVerificationDirectionOutflow,
			Destination:    "mixed-acct",
		},
	})
	saveTestBankPosting(t, h, budget.BankPosting{Destination: "mixed-acct", FITID: "fit-under", Date: "2026-09-05", Name: "Under", Cents: -100000})
	saveTestBankPosting(t, h, budget.BankPosting{Destination: "mixed-acct", FITID: "fit-over", Date: "2026-09-10", Name: "Over", Cents: -300000})
	resMixed, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-09-15", DecisionID: "dec-mixed-single"})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(mixed): %v", err)
	}
	assertValidVerificationResult(t, resMixed)
	if resMixed.Items[0].Status != DecisionVerificationPartial || resMixed.Items[0].Evidence[0].RecordID != "fit-under" {
		t.Fatalf("mixed single-mode result = %+v, want partial with fit-under", resMixed.Items[0])
	}
}

func TestVerifyDecisionExecutionAggregateMode(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	makeRule := func(allowExceed bool) *DecisionVerificationRule {
		return &DecisionVerificationRule{
			Kind:           DecisionVerificationRuleBankPosting,
			WindowStart:    "2026-06-15",
			WindowEnd:      "2026-07-15",
			ExpectedAmount: USDFromCents(250000),
			Tolerance:      USDFromCents(1000),
			MatchMode:      DecisionVerificationMatchAggregate,
			AllowExceed:    allowExceed,
			Direction:      DecisionVerificationDirectionOutflow,
			Destination:    "checking",
		}
	}

	t.Run("zero matches pending then overdue", func(t *testing.T) {
		t.Parallel()
		h := openDecisionRecordTestHousehold(t, "memory")
		seedDecisionTestEntities(t, h, "person-alex")
		saveTestDecision(t, h, DecisionRecord{ID: "dec-agg", Title: "Aggregate sweep", Status: DecisionStatusApproved, VerificationRule: makeRule(false)})

		resPending, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-07-15"})
		if err != nil {
			t.Fatalf("VerifyDecisionExecution(pending): %v", err)
		}
		assertValidVerificationResult(t, resPending)
		if resPending.Items[0].Status != DecisionVerificationPending {
			t.Fatalf("status = %q, want pending", resPending.Items[0].Status)
		}

		resOverdue, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-07-16"})
		if err != nil {
			t.Fatalf("VerifyDecisionExecution(overdue): %v", err)
		}
		assertValidVerificationResult(t, resOverdue)
		if resOverdue.Items[0].Status != DecisionVerificationOverdue {
			t.Fatalf("status = %q, want overdue", resOverdue.Items[0].Status)
		}
	})

	t.Run("partial to verified to variance_exceeded and allowExceed", func(t *testing.T) {
		t.Parallel()
		h := openDecisionRecordTestHousehold(t, "memory")
		seedDecisionTestEntities(t, h, "person-alex")
		saveTestDecision(t, h, DecisionRecord{ID: "dec-agg", Title: "Aggregate sweep", Status: DecisionStatusApproved, VerificationRule: makeRule(false)})
		saveTestDecision(t, h, DecisionRecord{ID: "dec-agg-exceed-ok", Title: "Aggregate sweep allowExceed", Status: DecisionStatusApproved, VerificationRule: makeRule(true)})

		// Leg 1: $1,200.00 on 2026-06-18
		saveTestBankPosting(t, h, budget.BankPosting{Destination: "checking", FITID: "leg-1", Date: "2026-06-18", Name: "Leg 1", Cents: -120000})
		// Leg 2: $1,289.99 on 2026-06-25 -> sum = $2,489.99 (< L = $2,490.00)
		saveTestBankPosting(t, h, budget.BankPosting{Destination: "checking", FITID: "leg-2", Date: "2026-06-25", Name: "Leg 2", Cents: -128999})
		// Leg 3: $20.01 on 2026-07-05 -> sum = $2,510.00 (== U)
		saveTestBankPosting(t, h, budget.BankPosting{Destination: "checking", FITID: "leg-3", Date: "2026-07-05", Name: "Leg 3", Cents: -2001})
		// Leg 4: $0.01 on 2026-07-10 -> sum = $2,510.01 (> U)
		saveTestBankPosting(t, h, budget.BankPosting{Destination: "checking", FITID: "leg-4", Date: "2026-07-10", Name: "Leg 4", Cents: -1})

		// AsOf 2026-06-30: $2,489.99 -> partial
		res1, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-06-30", DecisionID: "dec-agg"})
		if err != nil {
			t.Fatalf("VerifyDecisionExecution(2026-06-30): %v", err)
		}
		assertValidVerificationResult(t, res1)
		if res1.Items[0].Status != DecisionVerificationPartial || len(res1.Items[0].Evidence) != 2 {
			t.Fatalf("2026-06-30 item = %+v, want partial with 2 evidence items", res1.Items[0])
		}
		assertVerifyKnownUSD(t, "observedAmount", res1.Items[0].ObservedAmount, 248999)
		assertVerifyKnownUSD(t, "variance", res1.Items[0].Variance, -1001)

		// AsOf 2026-07-05: $2,510.00 -> verified
		res2, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-07-05", DecisionID: "dec-agg"})
		if err != nil {
			t.Fatalf("VerifyDecisionExecution(2026-07-05): %v", err)
		}
		assertValidVerificationResult(t, res2)
		if res2.Items[0].Status != DecisionVerificationVerified || len(res2.Items[0].Evidence) != 3 {
			t.Fatalf("2026-07-05 item = %+v, want verified with 3 evidence items", res2.Items[0])
		}
		assertVerifyKnownUSD(t, "observedAmount", res2.Items[0].ObservedAmount, 251000)
		assertVerifyKnownUSD(t, "variance", res2.Items[0].Variance, 1000)

		// AsOf 2026-07-10: $2,510.01 -> variance_exceeded for dec-agg, verified for dec-agg-exceed-ok
		res3, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-07-10"})
		if err != nil {
			t.Fatalf("VerifyDecisionExecution(2026-07-10): %v", err)
		}
		assertValidVerificationResult(t, res3)
		if len(res3.Items) != 2 {
			t.Fatalf("len(Items) = %d, want 2", len(res3.Items))
		}
		if res3.Items[0].DecisionID != "dec-agg" || res3.Items[0].Status != DecisionVerificationVarianceExceeded {
			t.Fatalf("dec-agg item = %+v, want variance_exceeded", res3.Items[0])
		}
		assertVerifyKnownUSD(t, "observedAmount", res3.Items[0].ObservedAmount, 251001)
		assertVerifyKnownUSD(t, "variance", res3.Items[0].Variance, 1001)
		if res3.Items[1].DecisionID != "dec-agg-exceed-ok" || res3.Items[1].Status != DecisionVerificationVerified {
			t.Fatalf("dec-agg-exceed-ok item = %+v, want verified", res3.Items[1])
		}
	})
}

func TestVerifyDecisionExecutionBrokerageFlowAndTrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := openDecisionRecordTestHousehold(t, "memory")
	seedDecisionTestEntities(t, h, "person-alex")

	// Seed two taxable brokerage accounts.
	taxableRev1, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "taxable-1",
			Name:        "Joint Taxable",
			Institution: "Vanguard",
			Kind:        "brokerage",
			Owners:      []string{"Alex"},
			AsOf:        "2026-06-01",
			Balance:     KnownBalance(USDFromCents(1000000)),
			Holdings: []InvestmentHolding{
				{Name: "Settlement Cash", AssetClass: "cash", Value: USDFromCents(1000000)},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(taxable-1): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "ira-1",
			Name:        "Roth IRA",
			Institution: "Vanguard",
			Kind:        "roth-ira",
			Owners:      []string{"Alex"},
			AsOf:        "2026-06-01",
			Balance:     KnownBalance(USDFromCents(500000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(ira-1): %v", err)
	}

	// Seed investment flows: deposit into taxable-1 and transfer taxable-1 -> ira-1.
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID: "flow-dep-1", Date: "2026-06-18", ToAccount: "taxable-1", Amount: USDFromCents(150000),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow(flow-dep-1): %v", err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID: "flow-dep-2", Date: "2026-06-25", ToAccount: "taxable-1", Amount: USDFromCents(100000),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow(flow-dep-2): %v", err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID: "flow-xfer-1", Date: "2026-06-22", FromAccount: "taxable-1", ToAccount: "ira-1", Amount: USDFromCents(70000),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow(flow-xfer-1): %v", err)
	}

	// Post brokerage trades on taxable-1:
	// Buy 1: 10 shares VTI @ $249.50 + $5.00 commission => CashChange = -$2,500.00 (250000 cents).
	taxableRev2, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account:  "taxable-1",
		Revision: taxableRev1.Revision,
		Trade: BrokerageTrade{
			ID:         "buy-vti-1",
			Date:       "2026-06-20",
			Side:       "buy",
			Symbol:     "VTI",
			Shares:     10,
			Price:      USDFromCents(24950),
			Commission: USDFromCents(500),
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(buy-vti-1): %v", err)
	}
	// Sell 1: 4 shares VTI @ $260.00 - $2.00 commission => CashChange = +$1,038.00 (103800 cents).
	if _, err := h.PostBrokerageTrade(ctx, PostBrokerageTradeRequest{
		Account:  "taxable-1",
		Revision: taxableRev2.Revision,
		Trade: BrokerageTrade{
			ID:         "sell-vti-1",
			Date:       "2026-06-28",
			Side:       "sell",
			Symbol:     "VTI",
			LotID:      "buy-vti-1",
			Shares:     4,
			Price:      USDFromCents(26000),
			Commission: USDFromCents(200),
		},
	}); err != nil {
		t.Fatalf("PostBrokerageTrade(sell-vti-1): %v", err)
	}

	// Decisions for brokerage_flow (aggregate deposit + single transfer) and brokerage_trade (buy, sell, missing account).
	saveTestDecision(t, h, DecisionRecord{
		ID:     "dec-flow-agg",
		Title:  "Deposit $2,500 into taxable-1",
		Status: DecisionStatusApproved,
		VerificationRule: &DecisionVerificationRule{
			Kind:           DecisionVerificationRuleBrokerageFlow,
			WindowStart:    "2026-06-15",
			WindowEnd:      "2026-07-15",
			ExpectedAmount: USDFromCents(250000),
			MatchMode:      DecisionVerificationMatchAggregate,
			ToAccount:      "taxable-1",
		},
	})
	saveTestDecision(t, h, DecisionRecord{
		ID:     "dec-flow-xfer",
		Title:  "Transfer $700 from taxable-1 to ira-1",
		Status: DecisionStatusApproved,
		VerificationRule: &DecisionVerificationRule{
			Kind:           DecisionVerificationRuleBrokerageFlow,
			WindowStart:    "2026-06-15",
			WindowEnd:      "2026-07-15",
			ExpectedAmount: USDFromCents(70000),
			FromAccount:    "taxable-1",
			ToAccount:      "ira-1",
		},
	})
	saveTestDecision(t, h, DecisionRecord{
		ID:     "dec-trade-buy",
		Title:  "Buy $2,500 VTI in taxable-1",
		Status: DecisionStatusApproved,
		VerificationRule: &DecisionVerificationRule{
			Kind:           DecisionVerificationRuleBrokerageTrade,
			WindowStart:    "2026-06-15",
			WindowEnd:      "2026-07-15",
			ExpectedAmount: USDFromCents(250000),
			AccountID:      "taxable-1",
			Side:           DecisionVerificationTradeSideBuy,
			Symbol:         "vti", // lowercase input canonicalizes to VTI
		},
	})
	saveTestDecision(t, h, DecisionRecord{
		ID:     "dec-trade-sell",
		Title:  "Sell $1,038 VTI in taxable-1",
		Status: DecisionStatusApproved,
		VerificationRule: &DecisionVerificationRule{
			Kind:           DecisionVerificationRuleBrokerageTrade,
			WindowStart:    "2026-06-15",
			WindowEnd:      "2026-07-15",
			ExpectedAmount: USDFromCents(103800),
			AccountID:      "taxable-1",
			Side:           DecisionVerificationTradeSideSell,
			Symbol:         "VTI",
		},
	})
	saveTestDecision(t, h, DecisionRecord{
		ID:     "dec-trade-missing-acct",
		Title:  "Buy VTI in nonexistent account",
		Status: DecisionStatusApproved,
		VerificationRule: &DecisionVerificationRule{
			Kind:           DecisionVerificationRuleBrokerageTrade,
			WindowStart:    "2026-06-15",
			WindowEnd:      "2026-07-15",
			ExpectedAmount: USDFromCents(100000),
			AccountID:      "ghost-account",
			Side:           DecisionVerificationTradeSideBuy,
			Symbol:         "VTI",
		},
	})

	// Even BEFORE windowStart, missing investment account reports insufficient_input!
	resEarly, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{
		AsOf:       "2026-06-01",
		DecisionID: "dec-trade-missing-acct",
	})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(early missing acct): %v", err)
	}
	assertValidVerificationResult(t, resEarly)
	if resEarly.Items[0].Status != DecisionVerificationInsufficientInput ||
		resEarly.Items[0].DiagnosticCode != DecisionVerificationDiagMissingInvestmentAccount {
		t.Fatalf("early missing acct item = %+v, want insufficient_input / missing_investment_account", resEarly.Items[0])
	}
	assertVerifyUnknownBalance(t, "observedAmount", resEarly.Items[0].ObservedAmount)
	assertVerifyUnknownBalance(t, "variance", resEarly.Items[0].Variance)

	// AsOf 2026-07-01: verify all 5 brokerage decisions in deterministic ID order.
	res, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-07-01"})
	if err != nil {
		t.Fatalf("VerifyDecisionExecution(brokerage): %v", err)
	}
	assertValidVerificationResult(t, res)

	wantOrder := []string{"dec-flow-agg", "dec-flow-xfer", "dec-trade-buy", "dec-trade-missing-acct", "dec-trade-sell"}
	if len(res.Items) != len(wantOrder) {
		t.Fatalf("len(Items) = %d, want %d", len(res.Items), len(wantOrder))
	}
	for i, id := range wantOrder {
		if res.Items[i].DecisionID != id {
			t.Fatalf("Items[%d].DecisionID = %q, want %q", i, res.Items[i].DecisionID, id)
		}
	}

	// dec-flow-agg: $1,500 + $1,000 = $2,500 -> verified (2 evidence items).
	if res.Items[0].Status != DecisionVerificationVerified || len(res.Items[0].Evidence) != 2 {
		t.Fatalf("dec-flow-agg = %+v", res.Items[0])
	}
	assertVerifyKnownUSD(t, "dec-flow-agg.observedAmount", res.Items[0].ObservedAmount, 250000)

	// dec-flow-xfer: $700 -> verified.
	if res.Items[1].Status != DecisionVerificationVerified || res.Items[1].Evidence[0].RecordID != "flow-xfer-1" {
		t.Fatalf("dec-flow-xfer = %+v", res.Items[1])
	}
	assertVerifyKnownUSD(t, "dec-flow-xfer.observedAmount", res.Items[1].ObservedAmount, 70000)

	// dec-trade-buy: abs(-$2,500.00) -> verified.
	if res.Items[2].Status != DecisionVerificationVerified || res.Items[2].Evidence[0].RecordID != "buy-vti-1" {
		t.Fatalf("dec-trade-buy = %+v", res.Items[2])
	}
	assertVerifyKnownUSD(t, "dec-trade-buy.observedAmount", res.Items[2].ObservedAmount, 250000)

	// dec-trade-missing-acct: insufficient_input with unknown observedAmount.
	if res.Items[3].Status != DecisionVerificationInsufficientInput ||
		res.Items[3].DiagnosticCode != DecisionVerificationDiagMissingInvestmentAccount {
		t.Fatalf("dec-trade-missing-acct = %+v", res.Items[3])
	}
	assertVerifyUnknownBalance(t, "dec-trade-missing-acct.observedAmount", res.Items[3].ObservedAmount)

	// dec-trade-sell: abs(+$1,038.00) -> verified.
	if res.Items[4].Status != DecisionVerificationVerified || res.Items[4].Evidence[0].RecordID != "sell-vti-1" {
		t.Fatalf("dec-trade-sell = %+v", res.Items[4])
	}
	assertVerifyKnownUSD(t, "dec-trade-sell.observedAmount", res.Items[4].ObservedAmount, 103800)

	if res.Summary.Total != 5 || res.Summary.Verified != 4 || res.Summary.InsufficientInput != 1 {
		t.Fatalf("unexpected summary: %+v", res.Summary)
	}
}

func TestVerifyDecisionExecutionFilteringSortingNotApplicableAndReadOnlyInvariant(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openDecisionRecordTestHousehold(t, backend)
			seedDecisionTestEntities(t, h, "person-alex")

			// Save decisions out of alphabetical order across multiple statuses, including one without verificationRule and one archived.
			saveTestDecision(t, h, DecisionRecord{
				ID:     "dec-z-no-rule",
				Title:  "Qualitative estate review decision",
				Status: DecisionStatusApproved,
			})
			saveTestDecision(t, h, DecisionRecord{
				ID:     "dec-a-executed",
				Title:  "Executed bank sweep",
				Status: DecisionStatusExecuted,
				VerificationRule: &DecisionVerificationRule{
					Kind:           DecisionVerificationRuleBankPosting,
					WindowStart:    "2026-06-15",
					WindowEnd:      "2026-07-15",
					ExpectedAmount: USDFromCents(50000),
					Direction:      DecisionVerificationDirectionOutflow,
				},
			})
			saveTestDecision(t, h, DecisionRecord{
				ID:         "dec-m-proposed",
				Title:      "Proposed decision excluded by default",
				Status:     DecisionStatusProposed,
				ApprovedBy: []string{},
			})
			saveTestDecision(t, h, DecisionRecord{
				ID:         "dec-v-verified",
				Title:      "Already verified decision excluded by default",
				Status:     DecisionStatusVerified,
				VerifiedAt: "2026-06-20",
			})
			saveTestDecision(t, h, DecisionRecord{
				ID:     "dec-archived",
				Title:  "Archived decision excluded always",
				Status: DecisionStatusApproved,
			})
			if _, err := h.ArchiveDecisionRecord(ctx, ArchiveDecisionRecordRequest{
				ID:               "dec-archived",
				EffectiveAt:      "2026-06-16",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatalf("ArchiveDecisionRecord: %v", err)
			}

			stateBefore, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(before): %v", err)
			}

			// Default statuses = [approved, executed]: returns dec-a-executed (pending) and dec-z-no-rule (not_applicable) in sorted ID order.
			res, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-07-01"})
			if err != nil {
				t.Fatalf("VerifyDecisionExecution: %v", err)
			}
			assertValidVerificationResult(t, res)
			if res.SnapshotDigest != stateBefore.Digest {
				t.Fatalf("SnapshotDigest = %q, want %q", res.SnapshotDigest, stateBefore.Digest)
			}
			if len(res.Items) != 2 || res.Items[0].DecisionID != "dec-a-executed" || res.Items[1].DecisionID != "dec-z-no-rule" {
				t.Fatalf("unexpected items order/content: %+v", res.Items)
			}
			if res.Items[0].Status != DecisionVerificationPending {
				t.Fatalf("dec-a-executed status = %q, want pending", res.Items[0].Status)
			}
			if res.Items[1].Status != DecisionVerificationNotApplicable {
				t.Fatalf("dec-z-no-rule status = %q, want not_applicable", res.Items[1].Status)
			}
			assertVerifyUnknownBalance(t, "not_applicable.expectedAmount", res.Items[1].ExpectedAmount)
			assertVerifyUnknownBalance(t, "not_applicable.observedAmount", res.Items[1].ObservedAmount)
			assertVerifyUnknownBalance(t, "not_applicable.variance", res.Items[1].Variance)
			if res.Summary.Total != 2 || res.Summary.Pending != 1 || res.Summary.NotApplicable != 1 {
				t.Fatalf("unexpected summary: %+v", res.Summary)
			}

			// Explicit statuses=[proposed, verified] selects those two only.
			resFiltered, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{
				AsOf:     "2026-07-01",
				Statuses: []DecisionStatus{DecisionStatusVerified, DecisionStatusProposed},
			})
			if err != nil {
				t.Fatalf("VerifyDecisionExecution(filtered statuses): %v", err)
			}
			assertValidVerificationResult(t, resFiltered)
			if len(resFiltered.Items) != 2 || resFiltered.Items[0].DecisionID != "dec-m-proposed" || resFiltered.Items[1].DecisionID != "dec-v-verified" {
				t.Fatalf("unexpected filtered items: %+v", resFiltered.Items)
			}

			// Non-matching decisionId returns empty non-nil Items slice with zero summary.
			resEmpty, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{
				AsOf:       "2026-07-01",
				DecisionID: "dec-does-not-exist",
			})
			if err != nil {
				t.Fatalf("VerifyDecisionExecution(empty): %v", err)
			}
			assertValidVerificationResult(t, resEmpty)
			if resEmpty.Items == nil || len(resEmpty.Items) != 0 || resEmpty.Summary.Total != 0 {
				t.Fatalf("expected empty non-nil Items, got %+v", resEmpty)
			}

			// Zero-mutation invariant: HouseholdState before and after are bit-identical.
			stateAfter, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(after): %v", err)
			}
			if !reflect.DeepEqual(stateBefore, stateAfter) {
				t.Fatalf("VerifyDecisionExecution mutated household state!\nbefore=%+v\nafter=%+v", stateBefore, stateAfter)
			}
		})
	}

	// Enforce hard storage.ReadOnlyStore guard: VerifyDecisionExecution succeeds without ever calling Update.
	t.Run("executes cleanly on ReadOnlyStore wrapper", func(t *testing.T) {
		ctx := t.Context()
		rawStore := memory.New()
		rw, err := WithStore(rawStore)
		if err != nil {
			t.Fatalf("WithStore(rw): %v", err)
		}
		seedDecisionTestEntities(t, rw, "person-alex")
		saveTestDecision(t, rw, DecisionRecord{
			ID:     "dec-ro",
			Title:  "Read-only store check",
			Status: DecisionStatusApproved,
		})

		ro, err := WithStore(storage.ReadOnlyStore(rawStore))
		if err != nil {
			t.Fatalf("WithStore(ro): %v", err)
		}
		res, err := ro.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-07-01"})
		if err != nil {
			t.Fatalf("VerifyDecisionExecution on ReadOnlyStore: %v", err)
		}
		assertValidVerificationResult(t, res)
		if len(res.Items) != 1 || res.Items[0].Status != DecisionVerificationNotApplicable {
			t.Fatalf("unexpected ReadOnlyStore result: %+v", res)
		}
	})
}

func TestVerifyDecisionExecutionInvalidRequestsAndStaticPurity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := openDecisionRecordTestHousehold(t, "memory")

	// Invalid request fails closed with RFC 6901 pointer.
	_, err := h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "not-a-date"})
	assertDecisionInvalidPointer(t, err, "/asOf")

	_, err = h.VerifyDecisionExecution(ctx, VerifyDecisionExecutionRequest{AsOf: "2026-07-01", DecisionID: "bad id"})
	assertDecisionInvalidPointer(t, err, "/decisionId")

	// Static AST check: zero float64/float32 types or literals and zero os/net imports in planning/decision_verification.go.
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "decision_verification.go", nil, 0)
	if err != nil {
		t.Fatalf("parse decision_verification.go: %v", err)
	}
	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if path == "os" || path == "net" || strings.HasPrefix(path, "net/") || strings.HasPrefix(path, "os/") {
			t.Fatalf("forbidden import %q in decision_verification.go", path)
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Ident:
			if x.Name == "float64" || x.Name == "float32" {
				t.Fatalf("forbidden floating-point identifier %q in decision_verification.go", x.Name)
			}
		case *ast.BasicLit:
			if x.Kind == token.FLOAT {
				t.Fatalf("forbidden floating-point literal %q in decision_verification.go", x.Value)
			}
		}
		return true
	})
}
