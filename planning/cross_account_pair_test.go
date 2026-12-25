package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
)

func newCrossAccountTestHousehold(t *testing.T) *Household {
	t.Helper()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func crossAccountIntPtr(v int) *int { return &v }

func crossAccountUSDPtr(cents int64) *USD {
	u := USDFromCents(cents)
	return &u
}

func seedCrossAccountBankPosting(t *testing.T, ctx context.Context, h *Household, p budget.BankPosting) {
	t.Helper()
	if p.Bank == "" {
		p.Bank = "bank-" + p.Destination
	}
	if p.Account == "" {
		p.Account = "acct-" + p.Destination
	}
	if p.Key == "" {
		p.Key = p.Destination + "/" + p.FITID
	}
	if err := h.db.Update(ctx, func(tx household.Writer) error {
		return budget.SaveBankPosting(ctx, tx, p)
	}); err != nil {
		t.Fatalf("seed bank posting (%s/%s): %v", p.Destination, p.FITID, err)
	}
}

func seedPayrollSourceAndIngest(
	t *testing.T,
	ctx context.Context,
	h *Household,
	sourceID string,
	authorityRank int,
	entityID string,
	obs NormalizedPayrollObservation,
) string {
	t.Helper()
	// Ensure household entity exists.
	if _, err := h.GetHouseholdEntity(ctx, entityID); err != nil {
		if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-01",
			Payload: HouseholdEntity{
				ID:          entityID,
				DisplayName: strings.ToUpper(entityID[:1]) + entityID[1:],
				Kind:        HouseholdEntityPerson,
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity(%s): %v", entityID, err)
		}
	}
	targetRef, err := FormatSourceTargetRef(SourceTargetEntity, entityID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: sourceID}); err != nil {
		if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
			EffectiveAt: "2026-01-01",
			Payload: DataSource{
				ID:               sourceID,
				Name:             "Payroll " + sourceID,
				Kind:             DataSourceKindManual,
				ProviderLabel:    sourceID + "-adapter",
				SupportedDomains: []DataSourceDomain{DataSourceDomainPayroll},
				ValuationPolicy:  ValuationPolicyObserved,
				Bindings: []AccountSourceBinding{{
					TargetRef:         targetRef,
					ExternalAccountID: "emp-" + entityID,
					SupportedDomains:  []DataSourceDomain{DataSourceDomainPayroll},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainPayroll: authorityRank},
				}},
			},
		}); err != nil {
			t.Fatalf("SaveDataSource(%s): %v", sourceID, err)
		}
	}
	obs.TargetRef = targetRef
	res, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:            sourceID,
		PayrollObservations: []NormalizedPayrollObservation{obs},
	})
	if err != nil {
		t.Fatalf("IngestNormalizedBatch(payroll %s): %v", obs.ExternalRecordID, err)
	}
	if len(res.Items) != 1 || (res.Items[0].Status != IngestItemStatusApplied && res.Items[0].Status != IngestItemStatusCorroborated) {
		t.Fatalf("unexpected payroll ingest outcome: %+v", res.Items)
	}
	return res.Items[0].SourceRecordID
}

func evalCrossAccount(t *testing.T, ctx context.Context, h *Household, opts crossAccountMatchOptions) crossAccountMatchEvaluation {
	t.Helper()
	var eval crossAccountMatchEvaluation
	if err := h.db.View(ctx, func(tx household.Reader) error {
		var err error
		eval, err = evaluateCrossAccountMatchesTx(ctx, tx, opts)
		return err
	}); err != nil {
		t.Fatalf("evaluateCrossAccountMatchesTx: %v", err)
	}
	return eval
}

func applyCrossAccount(t *testing.T, ctx context.Context, h *Household, opts crossAccountMatchOptions, applyOpts crossAccountApplyOptions) crossAccountApplyResult {
	t.Helper()
	var res crossAccountApplyResult
	if err := h.db.Update(ctx, func(tx household.Writer) error {
		var err error
		res, err = applyCrossAccountMatchesTx(ctx, tx, opts, applyOpts)
		return err
	}); err != nil {
		t.Fatalf("applyCrossAccountMatchesTx: %v", err)
	}
	return res
}

func TestCrossAccountCase1_WholeHouseholdExactPairingAndIdempotency(t *testing.T) {
	ctx := t.Context()
	h := newCrossAccountTestHousehold(t)

	// Opening cash $10,000.00 on 2026-05-31.
	if _, err := h.SetOpeningCash(ctx, "2026-05-31", USDFromCents(1000000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(1000000), ""); err != nil {
		t.Fatal(err)
	}

	// Investment accounts: May 31 opening and June 30 closing valuations.
	for _, spec := range []struct {
		id, name, inst, kind string
		openCents, closeCts  int64
	}{
		{"vanguard-taxable", "Vanguard Taxable", "Vanguard", "brokerage", 2000000, 2100000},
		{"401k", "Employer 401k", "Fidelity", "401k", 5000000, 5040000},
		{"hsa", "Health Savings Account", "Optum", "hsa", 400000, 410000},
	} {
		saved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          spec.id,
				Name:        spec.name,
				Owners:      []string{"alex"},
				Institution: spec.inst,
				Kind:        spec.kind,
				AsOf:        "2026-05-31",
				Balance:     KnownBalance(USDFromCents(spec.openCents)),
			},
		})
		if err != nil {
			t.Fatalf("SaveInvestmentAccount(%s May): %v", spec.id, err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Revision: saved.Revision,
			Account: InvestmentAccount{
				ID:          spec.id,
				Name:        spec.name,
				Owners:      []string{"alex"},
				Institution: spec.inst,
				Kind:        spec.kind,
				AsOf:        "2026-06-30",
				Balance:     KnownBalance(USDFromCents(spec.closeCts)),
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount(%s June): %v", spec.id, err)
		}
	}

	// Investment flows: brokerage contribution + direct-from-payroll 401(k) & HSA.
	for _, flow := range []InvestmentFlow{
		{ID: "flow-brok-jun", Date: "2026-06-16", ToAccount: "vanguard-taxable", Amount: USDFromCents(100000)},
		{ID: "flow-401k-jun", Date: "2026-06-08", ToAccount: "401k", Amount: USDFromCents(40000)},
		{ID: "flow-hsa-jun", Date: "2026-06-08", ToAccount: "hsa", Amount: USDFromCents(10000)},
	} {
		if _, err := h.SaveInvestmentFlow(ctx, flow); err != nil {
			t.Fatalf("SaveInvestmentFlow(%s): %v", flow.ID, err)
		}
	}

	// A1 payroll observation for entity:alex ($5,000 gross -> $3,215.48 net, $400 401k, $100 HSA).
	payrollRecID := seedPayrollSourceAndIngest(t, ctx, h, "payroll-gusto", 10, "alex", NormalizedPayrollObservation{
		ExternalRecordID:   "pay-2026-06-05",
		EffectiveDate:      "2026-06-05",
		ObservedAt:         "2026-06-05T14:00:00Z",
		Employer:           "Acme Corp",
		GrossPay:           USDFromCents(500000),
		NetPay:             USDFromCents(321548),
		FederalTaxWithheld: crossAccountUSDPtr(55000),
		StateTaxWithheld:   crossAccountUSDPtr(20000),
		SocialSecurityTax:  crossAccountUSDPtr(31000),
		MedicareTax:        crossAccountUSDPtr(7250),
		PreTaxRetirement:   crossAccountUSDPtr(40000),
		HSAContribution:    crossAccountUSDPtr(10000),
		HealthInsurance:    crossAccountUSDPtr(15202),
	})

	// Checking & Visa postings. Give brokerage debit a merchant rule auto-attribution
	// to verify linking clears rule attribution cleanly.
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "CHK-PAY-1",
		Date:        "2026-06-05",
		Name:        "ACME CORP DIRECT DEP",
		Cents:       321548,
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "CHK-GROC-1",
		Date:        "2026-06-10",
		Name:        "Whole Foods Market",
		Cents:       -24783,
		Allocations: []budget.PostingAllocation{{Category: "groceries", Cents: 24783}},
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination:          "checking",
		FITID:                "CHK-BROK-1",
		Date:                 "2026-06-15",
		Name:                 "ACH Investment Transfer",
		Cents:                -100000,
		MerchantRuleID:       "rule-stale-misc",
		MerchantRuleRevision: "r1",
		Allocations:          []budget.PostingAllocation{{Category: "misc", Cents: 100000}},
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "CHK-CARD-1",
		Date:        "2026-06-20",
		Name:        "Visa Payment",
		Cents:       -45000,
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "visa",
		FITID:       "VISA-MAY-PUR",
		Date:        "2026-05-20",
		Name:        "May Travel",
		Cents:       -45000,
		CreditCard:  true,
		Allocations: []budget.PostingAllocation{{Category: "travel", Cents: 45000}},
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "visa",
		FITID:       "VISA-PAY-1",
		Date:        "2026-06-21",
		Name:        "Online Payment Thank You",
		Cents:       45000,
		CreditCard:  true,
	})
	if err := h.db.Update(ctx, func(tx household.Writer) error {
		batch := budget.NewBankBatch(tx)
		if err := batch.SaveLedgerBalance(ctx, budget.BankLedgerBalance{
			Destination: "visa", Date: "2026-05-31", Cents: -45000,
		}); err != nil {
			return err
		}
		return batch.SaveLedgerBalance(ctx, budget.BankLedgerBalance{
			Destination: "visa", Date: "2026-06-30", Cents: 0,
		})
	}); err != nil {
		t.Fatal(err)
	}

	opts := crossAccountMatchOptions{
		Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
		AsOf:   "2026-07-02",
	}

	eval := evalCrossAccount(t, ctx, h, opts)
	if eval.UnambiguousCount != 5 || eval.AmbiguousCount != 0 || len(eval.Candidates) != 5 {
		t.Fatalf("unexpected Case 1 evaluation counts: unambiguous=%d ambiguous=%d candidates=%+v", eval.UnambiguousCount, eval.AmbiguousCount, eval.Candidates)
	}
	if len(eval.Diagnostics) != 0 {
		t.Fatalf("expected 0 diagnostics in Case 1, got %+v", eval.Diagnostics)
	}

	byKind := make(map[string]CrossAccountMatchCandidate, len(eval.Candidates))
	for _, c := range eval.Candidates {
		if c.Status != CrossAccountMatchStatusUnambiguous {
			t.Fatalf("expected unambiguous candidate, got %+v", c)
		}
		if c.CrossPeriod {
			t.Fatalf("expected in-period candidate, got crossPeriod=true: %+v", c)
		}
		byKind[c.Kind] = c
	}
	if got := byKind[CrossAccountMatchKindPayrollNetDeposit]; got.SourceRecordID != payrollRecID || got.Principal.Cents() != 321548 || got.TargetRef != "entity:alex" || got.DayDelta != 0 {
		t.Fatalf("unexpected payroll_net_deposit candidate: %+v", got)
	}
	if got := byKind[CrossAccountMatchKindPayrollRetirementContribution]; got.InvestmentFlowID != "flow-401k-jun" || got.TargetRef != "account:401k" || got.Principal.Cents() != 40000 || got.DayDelta != 3 || len(got.BankLegs) != 0 {
		t.Fatalf("unexpected payroll_retirement_contribution candidate: %+v", got)
	}
	if got := byKind[CrossAccountMatchKindPayrollHSAContribution]; got.InvestmentFlowID != "flow-hsa-jun" || got.TargetRef != "account:hsa" || got.Principal.Cents() != 10000 || got.DayDelta != 3 || len(got.BankLegs) != 0 {
		t.Fatalf("unexpected payroll_hsa_contribution candidate: %+v", got)
	}
	if got := byKind[CrossAccountMatchKindInvestmentContribution]; got.InvestmentFlowID != "flow-brok-jun" || got.TargetRef != "account:vanguard-taxable" || got.Principal.Cents() != 100000 || got.Fee.Cents() != 0 || got.DayDelta != 1 {
		t.Fatalf("unexpected investment_contribution candidate: %+v", got)
	}
	if got := byKind[CrossAccountMatchKindCardPayment]; got.Principal.Cents() != 45000 || got.DayDelta != 1 || len(got.BankLegs) != 2 {
		t.Fatalf("unexpected card_payment candidate: %+v", got)
	}

	// Apply unambiguous matches atomically.
	applied := applyCrossAccount(t, ctx, h, opts, crossAccountApplyOptions{})
	if len(applied.BankTransfersPaired) != 1 || applied.CrossAccountLinkedCount != 2 || applied.BankPostingsLinkedCount != 2 || applied.AmbiguousMatchCount != 0 || applied.AppliedCount != 3 {
		t.Fatalf("unexpected apply result: %+v", applied)
	}

	// Verify merchant-rule auto-attribution was cleared on the linked brokerage debit.
	var plan budget.Plan
	if err := h.db.View(ctx, func(tx household.Reader) error {
		var err error
		plan, err = budget.Records(ctx, tx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, p := range plan.BankPostings {
		if p.FITID == "CHK-BROK-1" {
			if p.CrossAccountLink == nil || p.CrossAccountLink.Kind != budget.CrossAccountLinkInvestmentContribution || p.CrossAccountLink.InvestmentFlowID != "flow-brok-jun" {
				t.Fatalf("expected investment_contribution link on CHK-BROK-1, got %+v", p.CrossAccountLink)
			}
			if p.MerchantRuleID != "" || len(p.Allocations) != 0 {
				t.Fatalf("expected merchant rule auto-attribution cleared on CHK-BROK-1, got rule=%q allocs=%+v", p.MerchantRuleID, p.Allocations)
			}
		}
	}

	// Verify Budget exact-cent conservation (zero double-counting).
	month, err := h.MonthlyBudget(ctx, "2026-06")
	if err != nil {
		t.Fatal(err)
	}
	if month.Income.Cents() != 321548 || month.Expenses.Cents() != 24783 || month.Transfers.Cents() != -145000 || month.NetChange.Cents() != 151765 {
		t.Fatalf("Budget 2026-06 = (income=%s expenses=%s transfers=%s net=%s), want ($3,215.48, $247.83, -$1,450.00, $1,517.65)",
			month.Income, month.Expenses, month.Transfers, month.NetChange)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(1151765), ""); err != nil {
		t.Fatal(err)
	}

	// Verify ExportBankJournal balances and splits brokerage contribution to Equity:Clearing:Transfers.
	journal, err := h.ExportBankJournal(ctx, BankJournalRequest{
		Destination: "checking",
		Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
		Through:     "2026-06-30",
		BankClose:   crossAccountUSDPtr(1151765),
	})
	if err != nil {
		t.Fatalf("ExportBankJournal: %v", err)
	}
	if journal.Closing.Cents() != 1151765 || !strings.Contains(journal.Journal, "Equity:Clearing:Transfers") {
		t.Fatalf("unexpected journal: closing=%s\n%s", journal.Closing, journal.Journal)
	}

	// Verify NetWorthBridge exact conservation (unexplainedResidual == $0.00).
	nwb, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromDate: "2026-05-31",
		ToDate:   "2026-06-30",
	})
	if err != nil {
		t.Fatalf("NetWorthBridge: %v", err)
	}
	if !nwb.ReconciledToCent || nwb.UnexplainedResidual.Cents() != 0 {
		t.Fatalf("NetWorthBridge residual=%s reconciled=%v", nwb.UnexplainedResidual, nwb.ReconciledToCent)
	}

	// Verify PreviewBankTransferMatches does not surface already-linked or paired postings.
	previewAfter, err := h.PreviewBankTransferMatches(ctx, BankTransferMatchPreviewRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(previewAfter.Candidates) != 0 {
		t.Fatalf("expected 0 PreviewBankTransferMatches candidates after apply, got %+v", previewAfter)
	}

	// Strict idempotency: immediate 2nd apply performs 0 writes and preserves Digest.
	stateBefore, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	applied2 := applyCrossAccount(t, ctx, h, opts, crossAccountApplyOptions{})
	if applied2.AppliedCount != 0 || applied2.CrossAccountLinkedCount != 0 || len(applied2.BankTransfersPaired) != 0 || applied2.AmbiguousMatchCount != 0 {
		t.Fatalf("expected zero mutations on 2nd apply, got %+v", applied2)
	}
	if len(applied2.Evaluation.Diagnostics) != 0 {
		t.Fatalf("expected 0 diagnostics after apply, got %+v", applied2.Evaluation.Diagnostics)
	}
	stateAfter, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stateBefore.Digest != stateAfter.Digest {
		t.Fatalf("Digest changed on idempotent 2nd run: before=%s after=%s", stateBefore.Digest, stateAfter.Digest)
	}
}

func TestCrossAccountCase3_FeeAdjustedWiresAndNegativeControl(t *testing.T) {
	ctx := t.Context()

	buildCase3 := func(t *testing.T, outboundPayee, outboundCounterparty string) *Household {
		t.Helper()
		h := newCrossAccountTestHousehold(t)
		if _, err := h.SetOpeningCash(ctx, "2026-05-31", USDFromCents(2000000), ""); err != nil {
			t.Fatal(err)
		}
		if _, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(2000000), ""); err != nil {
			t.Fatal(err)
		}
		saved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "vanguard-taxable",
				Name:        "Vanguard Taxable",
				Owners:      []string{"household"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-05-31",
				Balance:     KnownBalance(USDFromCents(3000000)),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Revision: saved.Revision,
			Account: InvestmentAccount{
				ID:          "vanguard-taxable",
				Name:        "Vanguard Taxable",
				Owners:      []string{"household"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-30",
				Balance:     KnownBalance(USDFromCents(3300000)),
			},
		}); err != nil {
			t.Fatal(err)
		}
		for _, flow := range []InvestmentFlow{
			{ID: "flow-wire-out", Date: "2026-06-13", ToAccount: "vanguard-taxable", Amount: USDFromCents(500000)},
			{ID: "flow-wire-in", Date: "2026-06-20", FromAccount: "vanguard-taxable", Amount: USDFromCents(200000)},
		} {
			if _, err := h.SaveInvestmentFlow(ctx, flow); err != nil {
				t.Fatal(err)
			}
		}
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination:  "checking",
			FITID:        "WIRE-OUT",
			Date:         "2026-06-12",
			Name:         outboundPayee,
			Counterparty: outboundCounterparty,
			Cents:        -502500,
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking",
			FITID:       "WIRE-IN",
			Date:        "2026-06-22",
			Name:        "Vanguard Wire",
			Cents:       198000,
		})
		return h
	}

	period := DateRange{From: "2026-06-01", Through: "2026-06-30"}

	t.Run("positive-corroborated-wires-and-exact-conservation", func(t *testing.T) {
		h := buildCase3(t, "Vanguard Wire", "")

		// Default maxTransferFee = $0.00 rejects both fee-adjusted wires.
		zeroFeeEval := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{
			Period: period,
			AsOf:   "2026-06-30",
		})
		if len(zeroFeeEval.Candidates) != 0 {
			t.Fatalf("expected 0 candidates at default $0 maxTransferFee, got %+v", zeroFeeEval.Candidates)
		}

		// Boundary: maxTransferFee = $20.00 matches only the $20.00 withdrawal wire.
		twentyFeeEval := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{
			Period:         period,
			AsOf:           "2026-06-30",
			MaxTransferFee: crossAccountUSDPtr(2000),
		})
		if len(twentyFeeEval.Candidates) != 1 || twentyFeeEval.Candidates[0].Kind != CrossAccountMatchKindInvestmentWithdrawal || twentyFeeEval.Candidates[0].Fee.Cents() != 2000 {
			t.Fatalf("expected only $20 withdrawal candidate at maxTransferFee=$20, got %+v", twentyFeeEval.Candidates)
		}

		// maxTransferFee = $50.00 matches both outbound ($25 fee) and inbound ($20 fee) wires.
		opts := crossAccountMatchOptions{
			Period:         period,
			AsOf:           "2026-06-30",
			MaxTransferFee: crossAccountUSDPtr(5000),
		}
		applied := applyCrossAccount(t, ctx, h, opts, crossAccountApplyOptions{})
		if applied.CrossAccountLinkedCount != 2 || applied.AmbiguousMatchCount != 0 || len(applied.Evaluation.Diagnostics) != 0 {
			t.Fatalf("unexpected Case 3 apply result: %+v", applied)
		}

		month, err := h.MonthlyBudget(ctx, "2026-06")
		if err != nil {
			t.Fatal(err)
		}
		if month.Income.Cents() != 0 || month.Expenses.Cents() != 4500 || month.Transfers.Cents() != -300000 || month.NetChange.Cents() != -304500 {
			t.Fatalf("Budget 2026-06 = (inc=%s exp=%s xfer=%s net=%s), want ($0.00, $45.00, -$3,000.00, -$3,045.00)",
				month.Income, month.Expenses, month.Transfers, month.NetChange)
		}
		if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(1695500), ""); err != nil {
			t.Fatal(err)
		}

		nwb, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
			FromDate: "2026-05-31",
			ToDate:   "2026-06-30",
		})
		if err != nil {
			t.Fatal(err)
		}
		if !nwb.ReconciledToCent || nwb.UnexplainedResidual.Cents() != 0 || nwb.NetCashSavings.Cents() != 0 || nwb.TaxesAndFees.Cents() != 4500 {
			t.Fatalf("unexpected NetWorthBridge: residual=%s netCashSavings=%s taxesAndFees=%s", nwb.UnexplainedResidual, nwb.NetCashSavings, nwb.TaxesAndFees)
		}

		journal, err := h.ExportBankJournal(ctx, BankJournalRequest{
			Destination: "checking",
			Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(2000000)},
			Through:     "2026-06-30",
			BankClose:   crossAccountUSDPtr(1695500),
		})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(journal.Journal, "Expenses:Fees") != 2 {
			t.Fatalf("expected 2 Expenses:Fees lines in BankJournal:\n%s", journal.Journal)
		}
	})

	t.Run("negative-control-local-hardware-store-rejected", func(t *testing.T) {
		h := buildCase3(t, "Local Hardware Store", "")
		eval := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{
			Period:         period,
			AsOf:           "2026-06-30",
			MaxTransferFee: crossAccountUSDPtr(5000),
		})
		// Only the corroborated Vanguard inbound wire matches; "Local Hardware Store" MUST NOT match.
		if len(eval.Candidates) != 1 || eval.Candidates[0].InvestmentFlowID != "flow-wire-in" {
			t.Fatalf("expected only flow-wire-in to match (Local Hardware Store must be rejected), got %+v", eval.Candidates)
		}
		// Unmatched $5,000.00 brokerage flow surfaces as overdue unmatched_transfer_leg (2026-06-13 + 5d = 06-18 < 06-30).
		if len(eval.Diagnostics) != 1 || eval.Diagnostics[0].InvestmentFlowID != "flow-wire-out" || eval.Diagnostics[0].Category != FinancialExceptionCategoryUnmatchedTransferLeg || eval.Diagnostics[0].FinancialImpact.Cents() != 500000 {
			t.Fatalf("expected single overdue diagnostic for flow-wire-out, got %+v", eval.Diagnostics)
		}
	})

	t.Run("negative-control-generic-wire-words-rejected", func(t *testing.T) {
		h := buildCase3(t, "Outbound Wire Transfer Account", "")
		eval := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{
			Period:         period,
			AsOf:           "2026-06-30",
			MaxTransferFee: crossAccountUSDPtr(5000),
		})
		if len(eval.Candidates) != 1 || eval.Candidates[0].InvestmentFlowID != "flow-wire-in" {
			t.Fatalf("expected generic stop-word payee to be rejected, got %+v", eval.Candidates)
		}
	})

	t.Run("counterparty-token-corroboration-accepted", func(t *testing.T) {
		h := buildCase3(t, "Outbound Wire", "Vanguard")
		eval := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{
			Period:         period,
			AsOf:           "2026-06-30",
			MaxTransferFee: crossAccountUSDPtr(5000),
		})
		if len(eval.Candidates) != 2 || eval.UnambiguousCount != 2 {
			t.Fatalf("expected counterparty corroboration to match both wires, got %+v", eval.Candidates)
		}
	})
}

func TestCrossAccountCase4A_CompetingCandidatesFailClosedAmbiguous(t *testing.T) {
	ctx := t.Context()

	t.Run("identical-competing-debits-against-single-roth-flow", func(t *testing.T) {
		h := newCrossAccountTestHousehold(t)
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "roth-ira",
				Name:        "Roth IRA",
				Owners:      []string{"alex"},
				Institution: "Fidelity",
				Kind:        "roth-ira",
				AsOf:        "2026-06-30",
				Balance:     KnownBalance(USDFromCents(1050000)),
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
			ID:        "roth-flow-1",
			Date:      "2026-06-16",
			ToAccount: "roth-ira",
			Amount:    USDFromCents(50000),
		}); err != nil {
			t.Fatal(err)
		}
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking", FITID: "d1", Date: "2026-06-15", Name: "Roth IRA Contribution", Cents: -50000,
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking", FITID: "d2", Date: "2026-06-15", Name: "Roth IRA Contribution", Cents: -50000,
		})

		opts := crossAccountMatchOptions{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-06-30",
		}
		eval := evalCrossAccount(t, ctx, h, opts)
		if eval.UnambiguousCount != 0 || eval.AmbiguousCount != 2 || len(eval.Candidates) != 2 {
			t.Fatalf("expected 2 ambiguous candidates, got %+v", eval)
		}
		for _, c := range eval.Candidates {
			if c.Status != CrossAccountMatchStatusAmbiguous || !strings.Contains(c.AmbiguityReason, "roth-flow-1") {
				t.Fatalf("expected ambiguous candidate naming roth-flow-1, got %+v", c)
			}
		}

		stateBefore, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		applied := applyCrossAccount(t, ctx, h, opts, crossAccountApplyOptions{})
		if applied.CrossAccountLinkedCount != 0 || applied.AppliedCount != 0 || applied.AmbiguousMatchCount != 2 {
			t.Fatalf("expected zero mutations on ambiguous candidates, got %+v", applied)
		}
		stateAfter, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if stateBefore.Digest != stateAfter.Digest {
			t.Fatalf("ambiguous apply mutated household digest: %s != %s", stateBefore.Digest, stateAfter.Digest)
		}
	})

	t.Run("cross-kind-multipartite-bank-transfer-vs-investment-ambiguity", func(t *testing.T) {
		h := newCrossAccountTestHousehold(t)
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "roth-ira",
				Name:        "Roth IRA",
				Owners:      []string{"alex"},
				Institution: "Fidelity",
				Kind:        "roth-ira",
				AsOf:        "2026-06-30",
				Balance:     KnownBalance(USDFromCents(50000)),
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
			ID:        "roth-flow-compete",
			Date:      "2026-06-16",
			ToAccount: "roth-ira",
			Amount:    USDFromCents(50000),
		}); err != nil {
			t.Fatal(err)
		}
		// One checking debit matches BOTH a savings credit AND a Roth IRA flow.
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking", FITID: "d-shared", Date: "2026-06-15", Name: "Transfer", Cents: -50000,
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "savings", FITID: "c-sav", Date: "2026-06-16", Name: "Transfer", Cents: 50000,
		})

		opts := crossAccountMatchOptions{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-06-30",
		}
		applied := applyCrossAccount(t, ctx, h, opts, crossAccountApplyOptions{})
		if applied.AmbiguousMatchCount != 2 || applied.AppliedCount != 0 || len(applied.BankTransfersPaired) != 0 || applied.CrossAccountLinkedCount != 0 {
			t.Fatalf("expected both bank_transfer and investment_contribution to fail closed as ambiguous, got %+v", applied)
		}
		for _, c := range applied.CrossAccountMatches {
			if c.Status != CrossAccountMatchStatusAmbiguous || !strings.Contains(c.AmbiguityReason, "checking/d-shared") {
				t.Fatalf("expected shared bank posting ambiguity reason, got %+v", c)
			}
		}
	})

	t.Run("cross-period-competing-leg-outside-period-marks-in-period-candidate-ambiguous", func(t *testing.T) {
		h := newCrossAccountTestHousehold(t)
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking", FITID: "d-jun", Date: "2026-06-29", Name: "Transfer", Cents: -50000,
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "savings", FITID: "c-jul", Date: "2026-07-01", Name: "Transfer", Cents: 50000,
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking", FITID: "d-jul", Date: "2026-07-02", Name: "Transfer", Cents: -50000,
		})

		eval := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-07-05",
		})
		// Only (d-jun, c-jul) touches June, and it MUST be marked ambiguous because c-jul also matches d-jul.
		if len(eval.Candidates) != 1 || eval.Candidates[0].Status != CrossAccountMatchStatusAmbiguous || !eval.Candidates[0].CrossPeriod {
			t.Fatalf("expected 1 cross-period ambiguous candidate, got %+v", eval.Candidates)
		}
	})
}

func TestCrossAccountCase2D_TransitWindowDiagnostics(t *testing.T) {
	ctx := t.Context()
	period := DateRange{From: "2026-06-01", Through: "2026-06-30"}

	t.Run("unmatched-brokerage-transfer-bank-leg-window-boundary", func(t *testing.T) {
		h := newCrossAccountTestHousehold(t)
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "vanguard-taxable",
				Name:        "Vanguard Taxable",
				Owners:      []string{"household"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-30",
				Balance:     KnownBalance(USDFromCents(2000000)),
			},
		}); err != nil {
			t.Fatal(err)
		}
		// 2026-06-29 debit -$800.00 to Vanguard, counterpart brokerage deposit not yet arrived.
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking",
			FITID:       "CHK-VAN-800",
			Date:        "2026-06-29",
			Name:        "Vanguard Brokerage Transfer",
			Cents:       -80000,
		})

		// asOf = 2026-07-04 (5d <= 5d): awaiting_settlement.
		inWindow := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{
			Period: period,
			AsOf:   "2026-07-04",
		})
		if len(inWindow.Diagnostics) != 1 {
			t.Fatalf("expected 1 in-window diagnostic, got %+v", inWindow.Diagnostics)
		}
		d := inWindow.Diagnostics[0]
		if d.Status != crossAccountDiagnosticStatusAwaitingSettlement || d.Category != FinancialExceptionCategoryAwaitingSettlement || d.DaysElapsed != 5 || d.SettlementDeadline != "2026-07-04" || d.FinancialImpact.Cents() != 80000 || d.TargetRef != "bank:checking" {
			t.Fatalf("unexpected in-window diagnostic: %+v", d)
		}

		// asOf = 2026-07-05 (6d > 5d): overdue unmatched_transfer_leg ($800.00).
		overdue := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{
			Period: period,
			AsOf:   "2026-07-05",
		})
		if len(overdue.Diagnostics) != 1 {
			t.Fatalf("expected 1 overdue diagnostic, got %+v", overdue.Diagnostics)
		}
		od := overdue.Diagnostics[0]
		if od.Status != crossAccountDiagnosticStatusOverdue || od.Category != FinancialExceptionCategoryUnmatchedTransferLeg || od.DaysElapsed != 6 || od.FinancialImpact.Cents() != 80000 {
			t.Fatalf("unexpected overdue diagnostic: %+v", od)
		}
	})

	t.Run("unmatched-xfer-pending-transfer-flow-and-payroll-windows", func(t *testing.T) {
		h := newCrossAccountTestHousehold(t)
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "brok-1",
				Name:        "Taxable Brokerage",
				Owners:      []string{"alex"},
				Institution: "Schwab",
				Kind:        "brokerage",
				AsOf:        "2026-06-30",
				Balance:     KnownBalance(USDFromCents(1000000)),
			},
		}); err != nil {
			t.Fatal(err)
		}
		// 1) Explicit pending intra-bank transfer leg on 2026-06-29.
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination:  "checking",
			FITID:        "PEND-1",
			Date:         "2026-06-29",
			Name:         "Transfer to Savings",
			Cents:        -30000,
			TransferID:   "xfer-pend-1",
			Counterparty: "savings",
		})
		// 2) Unclassified XFER bank leg on 2026-06-29.
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking",
			FITID:       "XFER-1",
			Date:        "2026-06-29",
			Name:        "External Transfer",
			BankKind:    "XFER",
			Cents:       -25000,
		})
		// 3) Unmatched InvestmentFlow on 2026-06-29.
		if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
			ID:        "flow-unmatched-1",
			Date:      "2026-06-29",
			ToAccount: "brok-1",
			Amount:    USDFromCents(90000),
		}); err != nil {
			t.Fatal(err)
		}
		// 4) Unmatched payroll on 2026-06-29 (netPay deadline 5d = 07-04, 401k deadline 7d = 07-06).
		seedPayrollSourceAndIngest(t, ctx, h, "payroll-gusto", 10, "alex", NormalizedPayrollObservation{
			ExternalRecordID: "pay-unmatched",
			EffectiveDate:    "2026-06-29",
			ObservedAt:       "2026-06-29T12:00:00Z",
			Employer:         "Acme",
			GrossPay:         USDFromCents(400000),
			NetPay:           USDFromCents(300000),
			PreTaxRetirement: crossAccountUSDPtr(40000),
			OtherDeductions:  crossAccountUSDPtr(60000),
		})

		// At asOf = 2026-07-04 (5d): all 5 diagnostics are awaiting_settlement.
		d0704 := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{Period: period, AsOf: "2026-07-04"})
		if len(d0704.Diagnostics) != 5 {
			t.Fatalf("expected 5 diagnostics at 2026-07-04, got %d: %+v", len(d0704.Diagnostics), d0704.Diagnostics)
		}
		for _, d := range d0704.Diagnostics {
			if d.Status != crossAccountDiagnosticStatusAwaitingSettlement || d.Category != FinancialExceptionCategoryAwaitingSettlement {
				t.Fatalf("expected awaiting_settlement at 2026-07-04, got %+v", d)
			}
		}

		// At asOf = 2026-07-05 (6d): 5d transfer/netPay legs overdue, 7d 401(k) still awaiting_settlement!
		d0705 := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{Period: period, AsOf: "2026-07-05"})
		overdueCount := 0
		awaitingCount := 0
		for _, d := range d0705.Diagnostics {
			switch d.Kind {
			case CrossAccountMatchKindPayrollRetirementContribution:
				if d.Status != crossAccountDiagnosticStatusAwaitingSettlement || d.SettlementDeadline != "2026-07-06" {
					t.Fatalf("expected 401k payroll contribution still awaiting_settlement at 2026-07-05, got %+v", d)
				}
				awaitingCount++
			case CrossAccountMatchKindPayrollNetDeposit:
				if d.Status != crossAccountDiagnosticStatusOverdue || d.Category != FinancialExceptionCategoryPayrollMismatch {
					t.Fatalf("expected overdue payroll_mismatch for net deposit at 2026-07-05, got %+v", d)
				}
				overdueCount++
			default:
				if d.Status != crossAccountDiagnosticStatusOverdue || d.Category != FinancialExceptionCategoryUnmatchedTransferLeg {
					t.Fatalf("expected overdue unmatched_transfer_leg at 2026-07-05, got %+v", d)
				}
				overdueCount++
			}
		}
		if overdueCount != 4 || awaitingCount != 1 {
			t.Fatalf("expected 4 overdue and 1 awaiting at 2026-07-05, got overdue=%d awaiting=%d", overdueCount, awaitingCount)
		}

		// At asOf = 2026-07-07 (8d > 7d): 401(k) payroll contribution also flips to payroll_mismatch.
		d0707 := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{Period: period, AsOf: "2026-07-07"})
		for _, d := range d0707.Diagnostics {
			if d.Status != crossAccountDiagnosticStatusOverdue {
				t.Fatalf("expected all diagnostics overdue at 2026-07-07, got %+v", d)
			}
		}

		// Zero-day window observability: maxTransferDayDelta=0, maxPayrollContributionDays=0.
		dZero := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{
			Period:                     period,
			AsOf:                       "2026-06-30",
			MaxTransferDayDelta:        crossAccountIntPtr(0),
			MaxPayrollContributionDays: crossAccountIntPtr(0),
		})
		for _, d := range dZero.Diagnostics {
			if d.Status != crossAccountDiagnosticStatusOverdue || d.SettlementDeadline != "2026-06-29" {
				t.Fatalf("expected 0-day window to be overdue on 2026-06-30, got %+v", d)
			}
		}
	})
}

func TestCrossAccountCrossPeriodTransfersAndBiTemporalAsOf(t *testing.T) {
	ctx := t.Context()
	h := newCrossAccountTestHousehold(t)

	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "vanguard-taxable",
			Name:        "Vanguard Taxable",
			Owners:      []string{"household"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-30",
			Balance:     KnownBalance(USDFromCents(1000000)),
		},
	}); err != nil {
		t.Fatal(err)
	}

	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "CHK-CP-1",
		Date:        "2026-06-29",
		Name:        "Vanguard Transfer",
		Cents:       -75000,
	})
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID:        "flow-cp-jul2",
		Date:      "2026-07-02",
		ToAccount: "vanguard-taxable",
		Amount:    USDFromCents(75000),
	}); err != nil {
		t.Fatal(err)
	}

	june := DateRange{From: "2026-06-01", Through: "2026-06-30"}

	// At asOf = 2026-07-01 (before flow date 2026-07-02): flow is unseen -> awaiting_settlement.
	beforeArrival := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{Period: june, AsOf: "2026-07-01"})
	if len(beforeArrival.Candidates) != 0 || len(beforeArrival.Diagnostics) != 1 || beforeArrival.Diagnostics[0].Status != crossAccountDiagnosticStatusAwaitingSettlement {
		t.Fatalf("expected awaiting_settlement before flow arrival, got candidates=%+v diags=%+v", beforeArrival.Candidates, beforeArrival.Diagnostics)
	}

	// At asOf = 2026-07-02: cross-period match resolves cleanly with CrossPeriod=true, DayDelta=3.
	atArrival := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{Period: june, AsOf: "2026-07-02"})
	if len(atArrival.Candidates) != 1 || !atArrival.Candidates[0].CrossPeriod || atArrival.Candidates[0].DayDelta != 3 || atArrival.Candidates[0].Status != CrossAccountMatchStatusUnambiguous {
		t.Fatalf("expected 1 cross-period unambiguous candidate at 2026-07-02, got %+v", atArrival.Candidates)
	}
	snapBefore, err := json.Marshal(atArrival)
	if err != nil {
		t.Fatal(err)
	}

	// Ingest later-dated July 15 data: bi-temporal evaluation as of 2026-07-02 must remain byte-identical.
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "CHK-JUL-15",
		Date:        "2026-07-15",
		Name:        "Vanguard Transfer",
		Cents:       -75000,
	})
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID:        "flow-jul-15",
		Date:      "2026-07-15",
		ToAccount: "vanguard-taxable",
		Amount:    USDFromCents(75000),
	}); err != nil {
		t.Fatal(err)
	}
	atArrivalAfterFuture := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{Period: june, AsOf: "2026-07-02"})
	snapAfter, err := json.Marshal(atArrivalAfterFuture)
	if err != nil {
		t.Fatal(err)
	}
	if string(snapBefore) != string(snapAfter) {
		t.Fatalf("bi-temporal snapshot drifted after future 2026-07-15 data:\nbefore: %s\nafter:  %s", snapBefore, snapAfter)
	}

	// Apply the cross-period link in June, then verify July does NOT re-match or flag flow-cp-jul2.
	applied := applyCrossAccount(t, ctx, h, crossAccountMatchOptions{Period: june, AsOf: "2026-07-02"}, crossAccountApplyOptions{})
	if applied.CrossAccountLinkedCount != 1 {
		t.Fatalf("expected 1 cross-period link applied, got %+v", applied)
	}
	julyEval := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{
		Period: DateRange{From: "2026-07-01", Through: "2026-07-31"},
		AsOf:   "2026-07-31",
	})
	for _, c := range julyEval.Candidates {
		if c.InvestmentFlowID == "flow-cp-jul2" {
			t.Fatalf("already-linked cross-period flow-cp-jul2 re-matched in July: %+v", c)
		}
	}
	for _, d := range julyEval.Diagnostics {
		if d.InvestmentFlowID == "flow-cp-jul2" {
			t.Fatalf("already-linked cross-period flow-cp-jul2 flagged in July diagnostics: %+v", d)
		}
	}
}

func TestPayrollReconciliation_SplitDepositsRothAndCorroboration(t *testing.T) {
	ctx := t.Context()
	period := DateRange{From: "2026-06-01", Through: "2026-06-30"}

	t.Run("unique-split-payroll-deposit-persists-all-legs-with-exact-conservation", func(t *testing.T) {
		h := newCrossAccountTestHousehold(t)
		if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(100000), ""); err != nil {
			t.Fatal(err)
		}
		payrollRecID := seedPayrollSourceAndIngest(t, ctx, h, "payroll-gusto", 10, "alex", NormalizedPayrollObservation{
			ExternalRecordID: "pay-split-1",
			EffectiveDate:    "2026-06-05",
			ObservedAt:       "2026-06-05T14:00:00Z",
			Employer:         "Acme Corp",
			GrossPay:         USDFromCents(450000),
			NetPay:           USDFromCents(321548),
			OtherDeductions:  crossAccountUSDPtr(128452),
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking", FITID: "SPLIT-CHK", Date: "2026-06-05", Name: "ACME PAYROLL", Cents: 221548,
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "savings", FITID: "SPLIT-SAV", Date: "2026-06-06", Name: "ACME PAYROLL", Cents: 100000,
		})

		opts := crossAccountMatchOptions{Period: period, AsOf: "2026-06-30"}
		eval := evalCrossAccount(t, ctx, h, opts)
		if eval.UnambiguousCount != 1 || eval.AmbiguousCount != 0 || len(eval.Candidates) != 1 {
			t.Fatalf("expected 1 unambiguous split payroll candidate, got %+v", eval)
		}
		cand := eval.Candidates[0]
		if cand.Kind != CrossAccountMatchKindPayrollNetDeposit || cand.SourceRecordID != payrollRecID || cand.Principal.Cents() != 321548 || cand.DayDelta != 1 || len(cand.BankLegs) != 2 {
			t.Fatalf("unexpected split payroll candidate: %+v", cand)
		}

		applied := applyCrossAccount(t, ctx, h, opts, crossAccountApplyOptions{})
		if applied.CrossAccountLinkedCount != 1 || applied.BankPostingsLinkedCount != 2 {
			t.Fatalf("expected 1 split candidate / 2 bank postings linked, got %+v", applied)
		}

		month, err := h.MonthlyBudget(ctx, "2026-06")
		if err != nil {
			t.Fatal(err)
		}
		if month.Income.Cents() != 321548 {
			t.Fatalf("expected Budget income $3,215.48 across split deposit, got %s", month.Income)
		}

		// Second apply is strictly idempotent.
		applied2 := applyCrossAccount(t, ctx, h, opts, crossAccountApplyOptions{})
		if applied2.AppliedCount != 0 || len(applied2.Evaluation.Diagnostics) != 0 {
			t.Fatalf("expected 0 writes and 0 diagnostics on 2nd split apply, got %+v", applied2)
		}
	})

	t.Run("ambiguous-split-payroll-deposits-fail-closed", func(t *testing.T) {
		h := newCrossAccountTestHousehold(t)
		seedPayrollSourceAndIngest(t, ctx, h, "payroll-gusto", 10, "alex", NormalizedPayrollObservation{
			ExternalRecordID: "pay-split-amb",
			EffectiveDate:    "2026-06-05",
			ObservedAt:       "2026-06-05T14:00:00Z",
			Employer:         "Acme Corp",
			GrossPay:         USDFromCents(450000),
			NetPay:           USDFromCents(321548),
			OtherDeductions:  crossAccountUSDPtr(128452),
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking", FITID: "SPLIT-CHK", Date: "2026-06-05", Name: "ACME PAYROLL", Cents: 221548,
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "savings", FITID: "SPLIT-SAV", Date: "2026-06-05", Name: "ACME PAYROLL", Cents: 100000,
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "moneymarket", FITID: "SPLIT-MM", Date: "2026-06-06", Name: "ACME PAYROLL", Cents: 100000,
		})

		opts := crossAccountMatchOptions{Period: period, AsOf: "2026-06-30"}
		applied := applyCrossAccount(t, ctx, h, opts, crossAccountApplyOptions{})
		if applied.AmbiguousMatchCount != 2 || applied.CrossAccountLinkedCount != 0 || applied.AppliedCount != 0 {
			t.Fatalf("expected 2 ambiguous split candidates and 0 mutations, got %+v", applied)
		}
		for _, c := range applied.CrossAccountMatches {
			if c.Status != CrossAccountMatchStatusAmbiguous || len(c.BankLegs) != 2 {
				t.Fatalf("expected ambiguous 2-leg candidate, got %+v", c)
			}
		}
	})

	t.Run("single-vs-split-payroll-conflict-fails-closed", func(t *testing.T) {
		h := newCrossAccountTestHousehold(t)
		seedPayrollSourceAndIngest(t, ctx, h, "payroll-gusto", 10, "alex", NormalizedPayrollObservation{
			ExternalRecordID: "pay-single-vs-split",
			EffectiveDate:    "2026-06-05",
			ObservedAt:       "2026-06-05T14:00:00Z",
			Employer:         "Acme Corp",
			GrossPay:         USDFromCents(400000),
			NetPay:           USDFromCents(300000),
			OtherDeductions:  crossAccountUSDPtr(100000),
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking", FITID: "SINGLE-3000", Date: "2026-06-05", Name: "Deposit", Cents: 300000,
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "savings", FITID: "PART-2000", Date: "2026-06-05", Name: "Deposit", Cents: 200000,
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "moneymarket", FITID: "PART-1000", Date: "2026-06-05", Name: "Deposit", Cents: 100000,
		})

		applied := applyCrossAccount(t, ctx, h, crossAccountMatchOptions{Period: period, AsOf: "2026-06-30"}, crossAccountApplyOptions{})
		if applied.AmbiguousMatchCount != 2 || applied.AppliedCount != 0 {
			t.Fatalf("expected single vs split conflict to fail closed as 2 ambiguous candidates, got %+v", applied)
		}
	})

	t.Run("direct-pretax-roth-hsa-kind-routing-and-multi-source-corroboration", func(t *testing.T) {
		h := newCrossAccountTestHousehold(t)
		for _, acct := range []InvestmentAccount{
			{ID: "plan-401k", Name: "401k", Owners: []string{"alex"}, Institution: "Fidelity", Kind: "401k", AsOf: "2026-06-30", Balance: KnownBalance(USDFromCents(5000000))},
			{ID: "roth-ira", Name: "Roth IRA", Owners: []string{"alex"}, Institution: "Vanguard", Kind: "roth-ira", AsOf: "2026-06-30", Balance: KnownBalance(USDFromCents(1000000))},
			{ID: "trad-ira", Name: "Trad IRA", Owners: []string{"alex"}, Institution: "Vanguard", Kind: "traditional-ira", AsOf: "2026-06-30", Balance: KnownBalance(USDFromCents(1000000))},
			{ID: "my-hsa", Name: "HSA", Owners: []string{"alex"}, Institution: "Optum", Kind: "hsa", AsOf: "2026-06-30", Balance: KnownBalance(USDFromCents(400000))},
			{ID: "brok", Name: "Brokerage", Owners: []string{"alex"}, Institution: "Vanguard", Kind: "brokerage", AsOf: "2026-06-30", Balance: KnownBalance(USDFromCents(2000000))},
		} {
			if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: acct}); err != nil {
				t.Fatal(err)
			}
		}

		// Two A1 payroll sources reporting the exact same paycheck (corroborated).
		obs := NormalizedPayrollObservation{
			ExternalRecordID: "pay-jun-05",
			EffectiveDate:    "2026-06-05",
			ObservedAt:       "2026-06-05T14:00:00Z",
			Employer:         "Acme Corp",
			GrossPay:         USDFromCents(500000),
			NetPay:           USDFromCents(325000),
			PreTaxRetirement: crossAccountUSDPtr(40000),
			RothRetirement:   crossAccountUSDPtr(25000),
			HSAContribution:  crossAccountUSDPtr(10000),
			OtherDeductions:  crossAccountUSDPtr(100000),
		}
		seedPayrollSourceAndIngest(t, ctx, h, "payroll-primary", 10, "alex", obs)
		obs2 := obs
		obs2.ExternalRecordID = "pay-jun-05-secondary"
		seedPayrollSourceAndIngest(t, ctx, h, "payroll-secondary", 20, "alex", obs2)

		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking", FITID: "CHK-NET", Date: "2026-06-05", Name: "Acme Payroll", Cents: 325000,
		})
		// Valid direct payroll flows:
		// - $400 -> 401k (preTax)
		// - $250 -> roth-ira (roth)
		// - $100 -> my-hsa (HSA)
		// Decoy brokerage flow of $400 MUST NOT match preTaxRetirement (wrong account kind),
		// and decoy traditional-ira flow of $250 MUST NOT match rothRetirement!
		for _, flow := range []InvestmentFlow{
			{ID: "flow-pretax", Date: "2026-06-08", ToAccount: "plan-401k", Amount: USDFromCents(40000)},
			{ID: "flow-roth", Date: "2026-06-09", ToAccount: "roth-ira", Amount: USDFromCents(25000)},
			{ID: "flow-hsa", Date: "2026-06-10", ToAccount: "my-hsa", Amount: USDFromCents(10000)},
			{ID: "flow-decoy-brok", Date: "2026-06-08", ToAccount: "brok", Amount: USDFromCents(40000)},
			{ID: "flow-decoy-trad", Date: "2026-06-09", ToAccount: "trad-ira", Amount: USDFromCents(25000)},
		} {
			if _, err := h.SaveInvestmentFlow(ctx, flow); err != nil {
				t.Fatal(err)
			}
		}

		eval := evalCrossAccount(t, ctx, h, crossAccountMatchOptions{Period: period, AsOf: "2026-06-30"})
		if eval.UnambiguousCount != 4 || eval.AmbiguousCount != 0 || len(eval.Candidates) != 4 {
			t.Fatalf("expected 4 unambiguous matches (net + preTax + roth + hsa) despite corroborated source & decoys, got %+v", eval)
		}
		matchedFlows := make(map[string]string)
		for _, c := range eval.Candidates {
			if c.InvestmentFlowID != "" {
				matchedFlows[c.InvestmentFlowID] = c.Kind
			}
		}
		wantFlows := map[string]string{
			"flow-pretax": CrossAccountMatchKindPayrollRetirementContribution,
			"flow-roth":   CrossAccountMatchKindPayrollRetirementContribution,
			"flow-hsa":    CrossAccountMatchKindPayrollHSAContribution,
		}
		if !reflect.DeepEqual(matchedFlows, wantFlows) {
			t.Fatalf("matched payroll flows = %+v, want %+v", matchedFlows, wantFlows)
		}
	})
}

func TestCrossAccountClosedMonthProtectionAndValidation(t *testing.T) {
	ctx := t.Context()
	h := newCrossAccountTestHousehold(t)

	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "vanguard-taxable",
			Name:        "Vanguard Taxable",
			Owners:      []string{"household"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-30",
			Balance:     KnownBalance(USDFromCents(1000000)),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID: "flow-may", Date: "2026-05-20", ToAccount: "vanguard-taxable", Amount: USDFromCents(100000),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID: "flow-jun", Date: "2026-06-15", ToAccount: "vanguard-taxable", Amount: USDFromCents(200000),
	}); err != nil {
		t.Fatal(err)
	}
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking", FITID: "CHK-MAY", Date: "2026-05-20", Name: "Vanguard", Cents: -100000,
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking", FITID: "CHK-JUN", Date: "2026-06-15", Name: "Vanguard", Cents: -200000,
	})

	// Protect 2026-05; only 2026-06 should be mutated.
	res := applyCrossAccount(t, ctx, h, crossAccountMatchOptions{
		Period: DateRange{From: "2026-05-01", Through: "2026-06-30"},
		AsOf:   "2026-06-30",
	}, crossAccountApplyOptions{
		ClosedMonths: map[string]bool{"2026-05": true},
	})
	if res.CrossAccountLinkedCount != 1 || !reflect.DeepEqual(res.SkippedClosedMonths, []string{"2026-05"}) {
		t.Fatalf("unexpected closed-month protection result: %+v", res)
	}

	var plan budget.Plan
	if err := h.db.View(ctx, func(tx household.Reader) error {
		var err error
		plan, err = budget.Records(ctx, tx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, p := range plan.BankPostings {
		if p.FITID == "CHK-MAY" && p.CrossAccountLink != nil {
			t.Fatalf("closed-month posting CHK-MAY was mutated: %+v", p.CrossAccountLink)
		}
		if p.FITID == "CHK-JUN" && p.CrossAccountLink == nil {
			t.Fatalf("open-month posting CHK-JUN was not linked")
		}
	}

	// Verify RFC 6901 pointer validation on invalid crossAccountMatchOptions.
	for _, tc := range []struct {
		name    string
		opts    crossAccountMatchOptions
		wantPtr string
	}{
		{
			name:    "reversed-period",
			opts:    crossAccountMatchOptions{Period: DateRange{From: "2026-06-30", Through: "2026-06-01"}, AsOf: "2026-06-30"},
			wantPtr: "/period/through",
		},
		{
			name:    "invalid-asOf",
			opts:    crossAccountMatchOptions{Period: DateRange{From: "2026-06-01", Through: "2026-06-30"}, AsOf: "not-a-date"},
			wantPtr: "/asOf",
		},
		{
			name:    "negative-maxTransferDayDelta",
			opts:    crossAccountMatchOptions{Period: DateRange{From: "2026-06-01", Through: "2026-06-30"}, AsOf: "2026-06-30", MaxTransferDayDelta: crossAccountIntPtr(-1)},
			wantPtr: "/maxTransferDayDelta",
		},
		{
			name:    "excessive-maxTransferDayDelta",
			opts:    crossAccountMatchOptions{Period: DateRange{From: "2026-06-01", Through: "2026-06-30"}, AsOf: "2026-06-30", MaxTransferDayDelta: crossAccountIntPtr(31)},
			wantPtr: "/maxTransferDayDelta",
		},
		{
			name:    "excessive-maxPayrollContributionDays",
			opts:    crossAccountMatchOptions{Period: DateRange{From: "2026-06-01", Through: "2026-06-30"}, AsOf: "2026-06-30", MaxPayrollContributionDays: crossAccountIntPtr(31)},
			wantPtr: "/maxPayrollContributionDays",
		},
		{
			name:    "negative-maxTransferFee",
			opts:    crossAccountMatchOptions{Period: DateRange{From: "2026-06-01", Through: "2026-06-30"}, AsOf: "2026-06-30", MaxTransferFee: crossAccountUSDPtr(-100)},
			wantPtr: "/maxTransferFee",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := h.db.View(ctx, func(tx household.Reader) error {
				_, err := evaluateCrossAccountMatchesTx(ctx, tx, tc.opts)
				return err
			})
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("%s: expected ErrInvalidInput, got %v", tc.name, err)
			}
			if ptr, ok := InputPointer(err); !ok || ptr != tc.wantPtr {
				t.Fatalf("%s: InputPointer = (%q, %v), want %q (err=%v)", tc.name, ptr, ok, tc.wantPtr, err)
			}
		})
	}

	// Verify CrossAccountMatchKind and Status validators.
	for _, kind := range []string{
		CrossAccountMatchKindBankTransfer,
		CrossAccountMatchKindCardPayment,
		CrossAccountMatchKindInvestmentContribution,
		CrossAccountMatchKindInvestmentWithdrawal,
		CrossAccountMatchKindPayrollNetDeposit,
		CrossAccountMatchKindPayrollRetirementContribution,
		CrossAccountMatchKindPayrollHSAContribution,
	} {
		if !IsValidCrossAccountMatchKind(kind) {
			t.Fatalf("expected valid kind %q", kind)
		}
	}
	if IsValidCrossAccountMatchKind("unknown") {
		t.Fatal("expected unknown kind to be invalid")
	}
	if !IsValidCrossAccountMatchStatus(CrossAccountMatchStatusUnambiguous) || !IsValidCrossAccountMatchStatus(CrossAccountMatchStatusAmbiguous) || IsValidCrossAccountMatchStatus("other") {
		t.Fatal("unexpected status validation result")
	}
}

func TestCrossAccountLinkCompatibilityWithPairBankTransfers(t *testing.T) {
	ctx := t.Context()
	h := newCrossAccountTestHousehold(t)

	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "vanguard-taxable",
			Name:        "Vanguard Taxable",
			Owners:      []string{"household"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-30",
			Balance:     KnownBalance(USDFromCents(1000000)),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID: "flow-compat", Date: "2026-06-15", ToAccount: "vanguard-taxable", Amount: USDFromCents(50000),
	}); err != nil {
		t.Fatal(err)
	}
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking", FITID: "CHK-500", Date: "2026-06-15", Name: "Vanguard", Cents: -50000,
	})
	// Link checking <-> vanguard first.
	applied := applyCrossAccount(t, ctx, h, crossAccountMatchOptions{
		Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
		AsOf:   "2026-06-30",
	}, crossAccountApplyOptions{})
	if applied.CrossAccountLinkedCount != 1 {
		t.Fatalf("expected 1 cross-account link, got %+v", applied)
	}

	// Now import a same-amount savings credit on the same day.
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "savings", FITID: "SAV-500", Date: "2026-06-15", Name: "Deposit", Cents: 50000,
	})

	// PreviewBankTransferMatches MUST NOT offer the already cross-account-linked checking debit.
	prev, err := h.PreviewBankTransferMatches(ctx, BankTransferMatchPreviewRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(prev.Candidates) != 0 {
		t.Fatalf("expected 0 intra-bank candidates for cross-account-linked posting, got %+v", prev)
	}

	// Direct PairBankTransfers referencing the linked posting MUST fail with ErrInvalidInput.
	var chkRev, savRev Revision
	if err := h.db.View(ctx, func(tx household.Reader) error {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return err
		}
		for _, p := range plan.BankPostings {
			if p.FITID == "CHK-500" {
				chkRev = Revision(p.Revision)
			}
			if p.FITID == "SAV-500" {
				savRev = Revision(p.Revision)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err = h.PairBankTransfers(ctx, PairBankTransfersRequest{
		Pairs: []BankTransferPairInstruction{{
			TransferID: fmt.Sprintf("pair-compat-%s", "1"),
			Debit:      BankTransferPairLegRef{Destination: "checking", FITID: "CHK-500", Revision: chkRev},
			Credit:     BankTransferPairLegRef{Destination: "savings", FITID: "SAV-500", Revision: savRev},
		}},
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput when pairing a cross-account-linked posting, got %v", err)
	}
}
