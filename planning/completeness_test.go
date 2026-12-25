package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
)

func newCompletenessTestHousehold(t *testing.T) *Household {
	t.Helper()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func newCompletenessSQLiteHousehold(t *testing.T) *Household {
	t.Helper()
	h, err := Open(t.Context(), filepath.Join(t.TempDir(), "completeness.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func findCompletenessItem(t *testing.T, report FinancialCompletenessReport, domain string, ref SourceTargetRef) TargetCompletenessItem {
	t.Helper()
	for _, item := range report.Items {
		if item.Domain == domain && item.TargetRef == ref {
			return item
		}
	}
	t.Fatalf("item (%s, %q) not found in report items: %+v", domain, ref, report.Items)
	return TargetCompletenessItem{}
}

func findCompletenessDomain(t *testing.T, report FinancialCompletenessReport, domain string) DomainCompletenessSummary {
	t.Helper()
	for _, d := range report.Domains {
		if d.Domain == domain {
			return d
		}
	}
	t.Fatalf("domain %q not found in report domains: %+v", domain, report.Domains)
	return DomainCompletenessSummary{}
}

func saveTestSourceBinding(
	t *testing.T,
	ctx context.Context,
	h *Household,
	sourceID string,
	effectiveAt string,
	paused bool,
	bindings []AccountSourceBinding,
	domainPolicies map[DataSourceDomain]DomainFreshnessPolicy,
) {
	t.Helper()
	domSet := make(map[DataSourceDomain]struct{})
	for _, b := range bindings {
		for _, d := range b.SupportedDomains {
			domSet[d] = struct{}{}
		}
	}
	var supported []DataSourceDomain
	for d := range domSet {
		supported = append(supported, d)
	}
	slices.Sort(supported)
	if len(supported) == 0 {
		supported = []DataSourceDomain{DataSourceDomainBalances}
	}
	var expectedRev Revision
	if cur, err := h.GetDataSource(ctx, GetDataSourceRequest{ID: sourceID}); err == nil {
		expectedRev = cur.Revision
	}
	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		ExpectedRevision: expectedRev,
		EffectiveAt:      effectiveAt,
		Payload: DataSource{
			ID:               sourceID,
			Name:             "Source " + sourceID,
			Kind:             DataSourceKindAggregator,
			ProviderLabel:    sourceID + "-provider",
			SupportedDomains: supported,
			ValuationPolicy:  ValuationPolicyObserved,
			Paused:           paused,
			Bindings:         bindings,
			DomainPolicies:   domainPolicies,
		},
	}); err != nil {
		t.Fatalf("SaveDataSource(%s): %v", sourceID, err)
	}
}

func recordTestCoverage(
	t *testing.T,
	ctx context.Context,
	h *Household,
	sourceID string,
	domain DataSourceDomain,
	targetRef SourceTargetRef,
	status SyncCoverageStatus,
	coveredFrom, coveredThrough string,
	lastSyncedAt string,
	effectiveAt string,
) {
	t.Helper()
	req := RecordSyncCoverageRequest{
		SourceID:       sourceID,
		Domain:         domain,
		TargetRef:      targetRef,
		Status:         status,
		CoveredFrom:    coveredFrom,
		CoveredThrough: coveredThrough,
		LastSyncedAt:   lastSyncedAt,
		EffectiveAt:    effectiveAt,
	}
	if _, err := h.RecordSyncCoverage(ctx, req); err != nil {
		t.Fatalf("RecordSyncCoverage(%s, %s, %s): %v", sourceID, domain, targetRef, err)
	}
}

type case1FixtureOptions struct {
	omitVanguardBinding        bool
	checkingMaxStale           *int
	omitLoan                   bool
	skipBudgetReconcile        bool
	omitBankReconcile          bool
	missingDepositCents        int64
	checkingObservedCloseCents int64
}

// seedCase1WholeHousehold populates an exact 8-domain synthetic household for
// period 2026-06-01..2026-06-30 matching Financial Case 1 in #929.
func seedCase1WholeHousehold(t *testing.T, ctx context.Context, h *Household, opts case1FixtureOptions) {
	t.Helper()

	// 1. Household entity for payroll.
	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2026-01-01",
		Payload: HouseholdEntity{
			ID:          "alex",
			DisplayName: "Alex Rivera",
			Kind:        HouseholdEntityPerson,
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}

	// 2. Budget opening cash $10,000.00 on 2026-05-31, May reconciled, June reconciled at $11,517.65.
	if _, err := h.SetOpeningCash(ctx, "2026-05-31", USDFromCents(1000000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(1000000), ""); err != nil {
		t.Fatal(err)
	}

	// 3. Checking postings:
	//    2026-06-05: +$3,215.48 payroll (or reduced by missingDepositCents for Case 5)
	//    2026-06-10: -$247.83 groceries
	//    2026-06-15: -$1,000.00 brokerage contribution
	//    2026-06-20: -$450.00 visa payment
	//    Opening $10,000.00 -> Expected closing $11,517.65 (when missingDepositCents == 0).
	payrollCents := int64(321548) - opts.missingDepositCents
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "CHK-PAY-1",
		Date:        "2026-06-05",
		Name:        "ACME CORP DIRECT DEP",
		Cents:       payrollCents,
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
		Destination: "checking",
		FITID:       "CHK-BROK-1",
		Date:        "2026-06-15",
		Name:        "Vanguard Contribution",
		Cents:       -100000,
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "CHK-CARD-1",
		Date:        "2026-06-20",
		Name:        "Visa Payment",
		Cents:       -45000,
	})
	// Save bank ledger balances on 2026-05-31 ($10,000.00) and 2026-06-30.
	observedCloseCents := int64(1151765)
	if opts.checkingObservedCloseCents != 0 {
		observedCloseCents = opts.checkingObservedCloseCents
	}
	if err := h.db.Update(ctx, func(tx household.Writer) error {
		if err := budget.SaveBankLedgerBalance(ctx, tx, budget.BankLedgerBalance{
			Destination: "checking",
			Date:        "2026-05-31",
			Cents:       1000000,
		}); err != nil {
			return err
		}
		return budget.SaveBankLedgerBalance(ctx, tx, budget.BankLedgerBalance{
			Destination: "checking",
			Date:        "2026-06-30",
			Cents:       observedCloseCents,
		})
	}); err != nil {
		t.Fatal(err)
	}
	if !opts.omitBankReconcile && opts.missingDepositCents == 0 {
		bankClose := USDFromCents(1151765)
		if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
			Destination: "checking",
			Date:        "2026-06-30",
			Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
			BankClose:   &bankClose,
		}); err != nil {
			t.Fatalf("FinishBankReconciliation(checking): %v", err)
		}
	}

	// 4. Credit card register (bank:visa): opening -$450.00, payment +$450.00 -> closing $0.00.
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "visa",
		FITID:       "VISA-PMT-1",
		Date:        "2026-06-21",
		Name:        "Payment Received",
		Cents:       45000,
		CreditCard:  true,
	})
	visaClose := USDFromCents(0)
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "visa",
		Date:        "2026-06-30",
		Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(-45000)},
		BankClose:   &visaClose,
	}); err != nil {
		t.Fatalf("FinishBankReconciliation(visa): %v", err)
	}

	// 5. Investment accounts:
	//    - vanguard-taxable (brokerage): opening $20,000, closing $21,000 reconciled holdings (VTI) + fresh quote
	//    - 401k (retirement): opening $50,000, closing $50,400
	//    - hsa (hsa): opening $4,000, closing $4,100
	vtiSaved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "vanguard-taxable",
			Name:        "Vanguard Taxable",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-05-31",
			Balance:     KnownBalance(USDFromCents(2000000)),
			Holdings: []InvestmentHolding{{
				Name:       "Vanguard Total Stock Market ETF",
				Symbol:     "VTI",
				Value:      USDFromCents(2000000),
				AssetClass: RebalancingHoldingsAssetClassKindUsEquity,
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Revision: vtiSaved.Revision,
		Account: InvestmentAccount{
			ID:          "vanguard-taxable",
			Name:        "Vanguard Taxable",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-30",
			Balance:     KnownBalance(USDFromCents(2100000)),
			Holdings: []InvestmentHolding{{
				Name:       "Vanguard Total Stock Market ETF",
				Symbol:     "VTI",
				Value:      USDFromCents(2100000),
				AssetClass: RebalancingHoldingsAssetClassKindUsEquity,
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	saveTestQuote(t, h, "VTI", "280.00", "2026-06-30T20:00:00Z")

	for _, spec := range []struct {
		id, name, inst, kind string
		openCents, closeCts  int64
	}{
		{"401k", "Employer 401k", "Fidelity", "401k", 5000000, 5040000},
		{"hsa", "Health Savings Account", "Optum", "hsa", 400000, 410000},
	} {
		saved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          spec.id,
				Name:        spec.name,
				Owners:      []string{"Alex"},
				Institution: spec.inst,
				Kind:        spec.kind,
				AsOf:        "2026-05-31",
				Balance:     KnownBalance(USDFromCents(spec.openCents)),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Revision: saved.Revision,
			Account: InvestmentAccount{
				ID:          spec.id,
				Name:        spec.name,
				Owners:      []string{"Alex"},
				Institution: spec.inst,
				Kind:        spec.kind,
				AsOf:        "2026-06-30",
				Balance:     KnownBalance(USDFromCents(spec.closeCts)),
			},
		}); err != nil {
			t.Fatal(err)
		}
	}

	for _, flow := range []InvestmentFlow{
		{ID: "flow-brok-jun", Date: "2026-06-16", ToAccount: "vanguard-taxable", Amount: USDFromCents(100000)},
		{ID: "flow-401k-jun", Date: "2026-06-08", ToAccount: "401k", Amount: USDFromCents(40000)},
		{ID: "flow-hsa-jun", Date: "2026-06-08", ToAccount: "hsa", Amount: USDFromCents(10000)},
	} {
		if _, err := h.SaveInvestmentFlow(ctx, flow); err != nil {
			t.Fatal(err)
		}
	}

	// 6. Lender loan (loan:mortgage) opening $250,000.00 on 2026-05-01.
	if !opts.omitLoan {
		if _, err := h.SaveLenderLoan(ctx, LenderLoan{
			ID:            "mortgage",
			Date:          "2026-05-01",
			Principal:     USDFromCents(25000000),
			OpeningEscrow: crossAccountUSDPtr(100000),
		}); err != nil {
			t.Fatalf("SaveLenderLoan: %v", err)
		}
	}

	// 7. A1 DataSources & SyncCoverages (effectiveAt 2026-06-01 / synced through 2026-06-30).
	bankBindings := []AccountSourceBinding{
		{
			TargetRef:         "bank:checking",
			ExternalAccountID: "ext-chk",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10, DataSourceDomainBalances: 10},
			MaxStaleDays:      opts.checkingMaxStale,
		},
		{
			TargetRef:         "bank:visa",
			ExternalAccountID: "ext-visa",
			BankAccountKind:   BankAccountKindCreditCard,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10, DataSourceDomainBalances: 10},
		},
	}
	saveTestSourceBinding(t, ctx, h, "agg-banks", "2026-06-01", false, bankBindings, nil)
	for _, ref := range []SourceTargetRef{"bank:checking", "bank:visa"} {
		for _, dom := range []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances} {
			recordTestCoverage(t, ctx, h, "agg-banks", dom, ref, SyncCoverageStatusComplete, "2026-06-01", "2026-06-30", "2026-06-30T23:00:00Z", "2026-06-30")
		}
	}

	invBindings := []AccountSourceBinding{
		{
			TargetRef:         "account:401k",
			ExternalAccountID: "ext-401k",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainHoldings, DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainHoldings: 10, DataSourceDomainBalances: 10},
		},
		{
			TargetRef:         "account:hsa",
			ExternalAccountID: "ext-hsa",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
		},
	}
	if !opts.omitVanguardBinding {
		invBindings = append(invBindings, AccountSourceBinding{
			TargetRef:         "account:vanguard-taxable",
			ExternalAccountID: "ext-vg",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainHoldings, DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainHoldings: 10, DataSourceDomainBalances: 10},
		})
	}
	saveTestSourceBinding(t, ctx, h, "agg-invest", "2026-06-01", false, invBindings, nil)
	for _, b := range invBindings {
		for _, dom := range b.SupportedDomains {
			recordTestCoverage(t, ctx, h, "agg-invest", dom, b.TargetRef, SyncCoverageStatusComplete, "2026-06-01", "2026-06-30", "2026-06-30T23:00:00Z", "2026-06-30")
		}
	}

	if !opts.omitLoan {
		saveTestSourceBinding(t, ctx, h, "agg-loans", "2026-06-01", false, []AccountSourceBinding{{
			TargetRef:         "loan:mortgage",
			ExternalAccountID: "ext-mtg",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainLiabilities},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainLiabilities: 10},
		}}, nil)
		if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
			SourceID: "agg-loans",
			LiabilityBalances: []NormalizedLiabilityBalance{{
				ExternalRecordID: "mtg-2026-06-30",
				TargetRef:        "loan:mortgage",
				EffectiveDate:    "2026-06-30",
				ObservedAt:       "2026-06-30T22:00:00Z",
				RemainingBalance: USDFromCents(25000000),
				EscrowBalance:    crossAccountUSDPtr(100000),
			}},
		}); err != nil {
			t.Fatalf("IngestNormalizedBatch(liability): %v", err)
		}
		recordTestCoverage(t, ctx, h, "agg-loans", DataSourceDomainLiabilities, "loan:mortgage", SyncCoverageStatusComplete, "2026-06-01", "2026-06-30", "2026-06-30T23:00:00Z", "2026-06-30")
	}

	// 8. Payroll source, observation, and sync coverage.
	seedPayrollSourceAndIngest(t, ctx, h, "payroll-gusto", 10, "alex", NormalizedPayrollObservation{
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
	recordTestCoverage(t, ctx, h, "payroll-gusto", DataSourceDomainPayroll, "entity:alex", SyncCoverageStatusComplete, "2026-06-01", "2026-06-30", "2026-06-30T23:00:00Z", "2026-06-30")

	// 9. Reconcile June budget month.
	if !opts.skipBudgetReconcile {
		if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(1151765), ""); err != nil {
			t.Fatalf("ReconcileMonth(2026-06): %v", err)
		}
	}
}

func TestAssessFinancialCompletenessRequestValidation(t *testing.T) {
	t.Run("strict JSON validation and RFC 6901 pointers", func(t *testing.T) {
		cases := []struct {
			name        string
			raw         string
			wantPointer string
		}{
			{
				name:        "missing period",
				raw:         `{"asOf":"2026-07-02"}`,
				wantPointer: "/period",
			},
			{
				name:        "period from after through",
				raw:         `{"period":{"from":"2026-06-30","through":"2026-06-01"},"asOf":"2026-07-02"}`,
				wantPointer: "/period/through",
			},
			{
				name:        "invalid asOf",
				raw:         `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-02-30"}`,
				wantPointer: "/asOf",
			},
			{
				name:        "unknown field rejected",
				raw:         `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","extra":true}`,
				wantPointer: "/extra",
			},
			{
				name:        "null optional field rejected",
				raw:         `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","domains":null}`,
				wantPointer: "/domains",
			},
			{
				name:        "invalid domain",
				raw:         `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","domains":["crypto"]}`,
				wantPointer: "/domains/0",
			},
			{
				name:        "invalid target ref",
				raw:         `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","targets":["not-a-ref"]}`,
				wantPointer: "/targets/0",
			},
			{
				name:        "invalid excludedDomain",
				raw:         `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","excludedDomains":["unknown"]}`,
				wantPointer: "/excludedDomains/0",
			},
			{
				name:        "invalid excludedTarget",
				raw:         `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","excludedTargets":["bad"]}`,
				wantPointer: "/excludedTargets/0",
			},
			{
				name:        "maxTransferDayDelta negative",
				raw:         `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","maxTransferDayDelta":-1}`,
				wantPointer: "/maxTransferDayDelta",
			},
			{
				name:        "maxTransferDayDelta over 30",
				raw:         `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","maxTransferDayDelta":31}`,
				wantPointer: "/maxTransferDayDelta",
			},
			{
				name:        "maxPayrollContributionDays over 30",
				raw:         `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","maxPayrollContributionDays":31}`,
				wantPointer: "/maxPayrollContributionDays",
			},
			{
				name:        "maxTransferFee negative",
				raw:         `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","maxTransferFee":"-0.01"}`,
				wantPointer: "/maxTransferFee",
			},
			{
				name:        "quoteMaxAgeDays negative",
				raw:         `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","quoteMaxAgeDays":-1}`,
				wantPointer: "/quoteMaxAgeDays",
			},
			{
				name:        "quoteMaxAgeDays over 90",
				raw:         `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","quoteMaxAgeDays":91}`,
				wantPointer: "/quoteMaxAgeDays",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var req FinancialCompletenessRequest
				err := json.Unmarshal([]byte(tc.raw), &req)
				if err == nil {
					t.Fatalf("expected error for %s, got nil", tc.raw)
				}
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("expected ErrInvalidInput, got %v", err)
				}
				if ptr, ok := InputPointer(err); !ok || ptr != tc.wantPointer {
					t.Fatalf("pointer = (%q, %v), want (%q, true); err=%v", ptr, ok, tc.wantPointer, err)
				}
			})
		}
	})

	t.Run("defaults and canonical sorting/deduplication", func(t *testing.T) {
		raw := `{
			"period": {"from": "2026-06-01", "through": "2026-06-30"},
			"asOf": "2026-07-02",
			"domains": ["budget", "checking_savings", "budget"],
			"targets": ["bank:checking", "account:401k", "bank:checking"],
			"excludedDomains": ["loans", "hsa", "loans"],
			"excludedTargets": ["loan:m1", "bank:eu", "loan:m1"]
		}`
		var req FinancialCompletenessRequest
		if err := json.Unmarshal([]byte(raw), &req); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.EffectiveMaxTransferDayDelta() != 5 {
			t.Fatalf("default maxTransferDayDelta = %d, want 5", req.EffectiveMaxTransferDayDelta())
		}
		if req.EffectiveMaxPayrollContributionDays() != 7 {
			t.Fatalf("default maxPayrollContributionDays = %d, want 7", req.EffectiveMaxPayrollContributionDays())
		}
		if req.EffectiveMaxTransferFee().Cents() != 0 {
			t.Fatalf("default maxTransferFee = %s, want $0.00", req.EffectiveMaxTransferFee())
		}
		if req.EffectiveQuoteMaxAgeDays() != 7 {
			t.Fatalf("default quoteMaxAgeDays = %d, want 7", req.EffectiveQuoteMaxAgeDays())
		}
		if !slices.Equal(req.Domains, []string{CompletenessDomainCheckingSavings, CompletenessDomainBudget}) {
			t.Fatalf("canonical domains = %v", req.Domains)
		}
		if !slices.Equal(req.Targets, []SourceTargetRef{"account:401k", "bank:checking"}) {
			t.Fatalf("canonical targets = %v", req.Targets)
		}
		if !slices.Equal(req.ExcludedDomains, []string{CompletenessDomainHSA, CompletenessDomainLoans}) {
			t.Fatalf("canonical excludedDomains = %v", req.ExcludedDomains)
		}
		if !slices.Equal(req.ExcludedTargets, []SourceTargetRef{"bank:eu", "loan:m1"}) {
			t.Fatalf("canonical excludedTargets = %v", req.ExcludedTargets)
		}
	})
}

func TestAssessFinancialCompletenessPrecedenceOrderings(t *testing.T) {
	perTargetOrder := []string{
		CompletenessStatusPolicyExcluded,
		CompletenessStatusUnsupported,
		CompletenessStatusMissingCoverage,
		CompletenessStatusStale,
		CompletenessStatusAwaitingSync,
		CompletenessStatusAwaitingSettlement,
		CompletenessStatusAmbiguous,
		CompletenessStatusUnreconciled,
		CompletenessStatusCompleteWithAuthorizedExceptions,
		CompletenessStatusCompleteReconciled,
	}
	for i := 0; i < len(perTargetOrder)-1; i++ {
		hi, lo := perTargetOrder[i], perTargetOrder[i+1]
		if !IsValidCompletenessStatus(hi) || !IsValidCompletenessStatus(lo) {
			t.Fatalf("invalid status %q or %q", hi, lo)
		}
		if got := higherPerTargetStatus(hi, lo); got != hi {
			t.Fatalf("higherPerTargetStatus(%q, %q) = %q, want %q", hi, lo, got, hi)
		}
		if got := higherPerTargetStatus(lo, hi); got != hi {
			t.Fatalf("higherPerTargetStatus(%q, %q) = %q, want %q", lo, hi, got, hi)
		}
	}

	rollupOrder := []string{
		CompletenessStatusUnreconciled,
		CompletenessStatusAmbiguous,
		CompletenessStatusMissingCoverage,
		CompletenessStatusStale,
		CompletenessStatusAwaitingSync,
		CompletenessStatusAwaitingSettlement,
		CompletenessStatusUnsupported,
		CompletenessStatusCompleteWithAuthorizedExceptions,
		CompletenessStatusCompleteReconciled,
		CompletenessStatusPolicyExcluded,
	}
	for i := 0; i < len(rollupOrder)-1; i++ {
		hi, lo := rollupOrder[i], rollupOrder[i+1]
		if got := worseRollupStatus(hi, lo); got != hi {
			t.Fatalf("worseRollupStatus(%q, %q) = %q, want %q", hi, lo, got, hi)
		}
		if got := worseRollupStatus(lo, hi); got != hi {
			t.Fatalf("worseRollupStatus(%q, %q) = %q, want %q", lo, hi, got, hi)
		}
	}
}

func TestAssessFinancialCompletenessCase1_AllEightDomainsCompleteReconciledAndReadOnly(t *testing.T) {
	ctx := t.Context()
	req := FinancialCompletenessRequest{
		Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
		AsOf:   "2026-07-02",
	}

	runAgainst := func(t *testing.T, h *Household) []byte {
		t.Helper()
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{})

		beforeState, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}

		report, err := h.AssessFinancialCompleteness(ctx, req)
		if err != nil {
			t.Fatalf("AssessFinancialCompleteness: %v", err)
		}

		// Verify strictly read-only (zero writes).
		afterState, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if beforeState.Digest != afterState.Digest {
			t.Fatalf("AssessFinancialCompleteness mutated household state: %s -> %s", beforeState.Digest, afterState.Digest)
		}

		if report.Status != CompletenessStatusCompleteReconciled {
			t.Fatalf("overall status = %q, want %q; findings=%+v; items=%+v", report.Status, CompletenessStatusCompleteReconciled, report.Findings, report.Items)
		}
		if !report.CloseReady || !report.StrictReconciled {
			t.Fatalf("CloseReady=%v StrictReconciled=%v, want true/true", report.CloseReady, report.StrictReconciled)
		}
		if report.OpenBlockingCount != 0 || report.AuthorizedCount != 0 || report.PendingSettlements != 0 || len(report.MissingCoverageRefs) != 0 || len(report.Findings) != 0 {
			t.Fatalf("expected zero issues, got open=%d auth=%d pending=%d missing=%v findings=%+v",
				report.OpenBlockingCount, report.AuthorizedCount, report.PendingSettlements, report.MissingCoverageRefs, report.Findings)
		}

		// All 8 canonical domains present in exact fixed order, each complete_reconciled.
		if len(report.Domains) != 8 {
			t.Fatalf("domain count = %d, want 8", len(report.Domains))
		}
		for i, wantDom := range canonicalCompletenessDomains {
			ds := report.Domains[i]
			if ds.Domain != wantDom {
				t.Fatalf("domain[%d] = %q, want %q", i, ds.Domain, wantDom)
			}
			if ds.Status != CompletenessStatusCompleteReconciled || ds.TargetCount != 1 || ds.ReadyCount != 1 || ds.BlockedCount != 0 {
				t.Fatalf("domain %s summary = %+v", wantDom, ds)
			}
		}

		// Verify exact-cent ReconciliationEvidence on bank:checking.
		chk := findCompletenessItem(t, report, CompletenessDomainCheckingSavings, "bank:checking")
		if v, ok := chk.Evidence.Opening.Value(); !ok || v.Cents() != 1000000 {
			t.Fatalf("checking opening = (%s, %v), want $10,000.00", v, ok)
		}
		if v, ok := chk.Evidence.Activity.Value(); !ok || v.Cents() != 151765 {
			t.Fatalf("checking activity = (%s, %v), want $1,517.65", v, ok)
		}
		if v, ok := chk.Evidence.ExpectedClosing.Value(); !ok || v.Cents() != 1151765 {
			t.Fatalf("checking expectedClosing = (%s, %v), want $11,517.65", v, ok)
		}
		if v, ok := chk.Evidence.ObservedClosing.Value(); !ok || v.Cents() != 1151765 {
			t.Fatalf("checking observedClosing = (%s, %v), want $11,517.65", v, ok)
		}
		if v, ok := chk.Evidence.UnexplainedDifference.Value(); !ok || v.Cents() != 0 {
			t.Fatalf("checking unexplainedDifference = (%s, %v), want $0.00", v, ok)
		}
		if chk.Evidence.SyncCoverageStatus != EffectiveCoverageComplete || chk.Evidence.CoveredThrough != "2026-06-30" {
			t.Fatalf("checking coverage evidence = %+v", chk.Evidence)
		}
		if chk.Evidence.StalenessDays == nil || *chk.Evidence.StalenessDays != 2 {
			t.Fatalf("checking stalenessDays = %v, want 2", chk.Evidence.StalenessDays)
		}

		// Verify brokerage, retirement, hsa, payroll, loans, budget exact-cent evidence.
		vg := findCompletenessItem(t, report, CompletenessDomainBrokerage, "account:vanguard-taxable")
		if v, ok := vg.Evidence.UnexplainedDifference.Value(); !ok || v.Cents() != 0 {
			t.Fatalf("vanguard unexplainedDifference = (%s, %v), want $0.00", v, ok)
		}
		k401 := findCompletenessItem(t, report, CompletenessDomainRetirement, "account:401k")
		if v, ok := k401.Evidence.Activity.Value(); !ok || v.Cents() != 40000 {
			t.Fatalf("401k activity = (%s, %v), want $400.00", v, ok)
		}
		hsa := findCompletenessItem(t, report, CompletenessDomainHSA, "account:hsa")
		if v, ok := hsa.Evidence.ObservedClosing.Value(); !ok || v.Cents() != 410000 {
			t.Fatalf("hsa observedClosing = (%s, %v), want $4,100.00", v, ok)
		}
		pay := findCompletenessItem(t, report, CompletenessDomainPayroll, "entity:alex")
		if v, ok := pay.Evidence.ExpectedClosing.Value(); !ok || v.Cents() != 371548 {
			t.Fatalf("payroll expected = (%s, %v), want $3,715.48", v, ok)
		}
		if v, ok := pay.Evidence.UnexplainedDifference.Value(); !ok || v.Cents() != 0 {
			t.Fatalf("payroll unexplainedDifference = (%s, %v), want $0.00", v, ok)
		}
		loan := findCompletenessItem(t, report, CompletenessDomainLoans, "loan:mortgage")
		if v, ok := loan.Evidence.ObservedClosing.Value(); !ok || v.Cents() != 25000000 {
			t.Fatalf("loan observedClosing = (%s, %v), want $250,000.00", v, ok)
		}
		if v, ok := loan.Evidence.UnexplainedDifference.Value(); !ok || v.Cents() != 0 {
			t.Fatalf("loan unexplainedDifference = (%s, %v), want $0.00", v, ok)
		}
		bud := findCompletenessItem(t, report, CompletenessDomainBudget, "")
		if v, ok := bud.Evidence.ObservedClosing.Value(); !ok || v.Cents() != 1151765 {
			t.Fatalf("budget observedClosing = (%s, %v), want $11,517.65", v, ok)
		}
		if v, ok := bud.Evidence.UnexplainedDifference.Value(); !ok || v.Cents() != 0 {
			t.Fatalf("budget unexplainedDifference = (%s, %v), want $0.00", v, ok)
		}

		raw, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	memJSON := runAgainst(t, newCompletenessTestHousehold(t))
	sqlJSON := runAgainst(t, newCompletenessSQLiteHousehold(t))
	if !bytes.Equal(memJSON, sqlJSON) {
		t.Fatalf("memory and SQLite completeness JSON diverged:\nmem=%s\nsql=%s", memJSON, sqlJSON)
	}
}

func TestAssessFinancialCompletenessCase2A_UnboundPausedAndInternalGapMissingCoverage(t *testing.T) {
	ctx := t.Context()

	t.Run("Case 2A unbound target", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{omitVanguardBinding: true})

		report, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-07-02",
		})
		if err != nil {
			t.Fatal(err)
		}
		vg := findCompletenessItem(t, report, CompletenessDomainBrokerage, "account:vanguard-taxable")
		if vg.Status != CompletenessStatusMissingCoverage || vg.CloseReady {
			t.Fatalf("vanguard status=%q closeReady=%v, want missing_coverage/false", vg.Status, vg.CloseReady)
		}
		if report.Status != CompletenessStatusMissingCoverage || report.CloseReady || report.StrictReconciled {
			t.Fatalf("overall status=%q closeReady=%v strict=%v", report.Status, report.CloseReady, report.StrictReconciled)
		}
		if !slices.Equal(report.MissingCoverageRefs, []SourceTargetRef{"account:vanguard-taxable"}) {
			t.Fatalf("missingCoverageRefs = %v, want [account:vanguard-taxable]", report.MissingCoverageRefs)
		}
	})

	t.Run("paused source without policy exclusion yields missing_coverage", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{})
		saveTestSourceBinding(t, ctx, h, "agg-loans", "2026-06-15", true, []AccountSourceBinding{{
			TargetRef:         "loan:mortgage",
			ExternalAccountID: "ext-mtg",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainLiabilities},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainLiabilities: 10},
		}}, nil)

		report, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-07-02",
		})
		if err != nil {
			t.Fatal(err)
		}
		loan := findCompletenessItem(t, report, CompletenessDomainLoans, "loan:mortgage")
		if loan.Status != CompletenessStatusMissingCoverage || loan.CloseReady {
			t.Fatalf("paused loan status=%q closeReady=%v, want missing_coverage/false", loan.Status, loan.CloseReady)
		}
	})

	t.Run("internal coverage gap inside period yields missing_coverage", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{omitLoan: true})
		// Create a second loan with an internal gap (2026-06-01..2026-06-10 and 2026-06-20..2026-06-30).
		if _, err := h.SaveLenderLoan(ctx, LenderLoan{
			ID:        "auto",
			Date:      "2026-05-01",
			Principal: USDFromCents(1500000),
		}); err != nil {
			t.Fatal(err)
		}
		saveTestSourceBinding(t, ctx, h, "agg-auto", "2026-06-01", false, []AccountSourceBinding{{
			TargetRef:         "loan:auto",
			ExternalAccountID: "ext-auto",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainLiabilities},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainLiabilities: 10},
		}}, nil)
		recordTestCoverage(t, ctx, h, "agg-auto", DataSourceDomainLiabilities, "loan:auto", SyncCoverageStatusComplete, "2026-06-01", "2026-06-10", "2026-06-10T20:00:00Z", "2026-06-10")
		recordTestCoverage(t, ctx, h, "agg-auto", DataSourceDomainLiabilities, "loan:auto", SyncCoverageStatusComplete, "2026-06-20", "2026-06-30", "2026-06-30T20:00:00Z", "2026-06-30")

		report, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-07-02",
		})
		if err != nil {
			t.Fatal(err)
		}
		auto := findCompletenessItem(t, report, CompletenessDomainLoans, "loan:auto")
		if auto.Status != CompletenessStatusMissingCoverage || len(auto.Evidence.CoverageGaps) == 0 {
			t.Fatalf("auto loan status=%q gaps=%+v, want missing_coverage with gap", auto.Status, auto.Evidence.CoverageGaps)
		}
	})
}

func TestAssessFinancialCompletenessCase2B_ExactStaleCutoff(t *testing.T) {
	ctx := t.Context()
	h := newCompletenessTestHousehold(t)
	maxStale := 3
	seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{checkingMaxStale: &maxStale})

	// Day 3 (stalenessDays == maxStaleDays == 3): strictly fresh -> complete_reconciled.
	freshRep, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
		Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
		AsOf:   "2026-07-03",
	})
	if err != nil {
		t.Fatal(err)
	}
	chkFresh := findCompletenessItem(t, freshRep, CompletenessDomainCheckingSavings, "bank:checking")
	if chkFresh.Status != CompletenessStatusCompleteReconciled || !freshRep.CloseReady {
		t.Fatalf("asOf=2026-07-03 status=%q overall=%q closeReady=%v, want complete_reconciled", chkFresh.Status, freshRep.Status, freshRep.CloseReady)
	}
	if chkFresh.Evidence.StalenessDays == nil || *chkFresh.Evidence.StalenessDays != 3 {
		t.Fatalf("stalenessDays = %v, want 3", chkFresh.Evidence.StalenessDays)
	}

	// Day 4 (stalenessDays == 4 > maxStaleDays == 3): exact 1-day flip -> stale.
	staleRep, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
		Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
		AsOf:   "2026-07-04",
	})
	if err != nil {
		t.Fatal(err)
	}
	chkStale := findCompletenessItem(t, staleRep, CompletenessDomainCheckingSavings, "bank:checking")
	if chkStale.Status != CompletenessStatusStale || chkStale.CloseReady {
		t.Fatalf("asOf=2026-07-04 checking status=%q closeReady=%v, want stale/false", chkStale.Status, chkStale.CloseReady)
	}
	if staleRep.Status != CompletenessStatusStale || staleRep.CloseReady {
		t.Fatalf("asOf=2026-07-04 overall status=%q closeReady=%v, want stale/false", staleRep.Status, staleRep.CloseReady)
	}
	if chkStale.Evidence.StalenessDays == nil || *chkStale.Evidence.StalenessDays != 4 {
		t.Fatalf("stalenessDays = %v, want 4", chkStale.Evidence.StalenessDays)
	}
}

func TestAssessFinancialCompletenessCase2C_PendingSettlementPreservesSettledClosing(t *testing.T) {
	ctx := t.Context()
	h := newCompletenessTestHousehold(t)
	seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{})

	// Ingest 1 pending A1 bank transaction -$61.25 on 2026-06-30.
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-banks",
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "pending-coffee-6125",
			TargetRef:        "bank:checking",
			Status:           SourceRecordStatePending,
			EffectiveDate:    "2026-06-30",
			ObservedAt:       "2026-06-30T18:00:00Z",
			Amount:           USDFromCents(-6125),
			Payee:            "Pending Restaurant Hold",
		}},
	}); err != nil {
		t.Fatalf("IngestNormalizedBatch(pending): %v", err)
	}

	report, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
		Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
		AsOf:   "2026-07-02",
	})
	if err != nil {
		t.Fatal(err)
	}
	chk := findCompletenessItem(t, report, CompletenessDomainCheckingSavings, "bank:checking")
	if chk.Status != CompletenessStatusAwaitingSettlement || chk.CloseReady {
		t.Fatalf("checking status=%q closeReady=%v, want awaiting_settlement/false", chk.Status, chk.CloseReady)
	}
	// Fixed quantity invariant: settled closing remains $11,517.65.
	if v, ok := chk.Evidence.ObservedClosing.Value(); !ok || v.Cents() != 1151765 {
		t.Fatalf("settled observedClosing = (%s, %v), want $11,517.65", v, ok)
	}
	if chk.Evidence.PendingCount != 1 {
		t.Fatalf("pendingCount = %d, want 1", chk.Evidence.PendingCount)
	}
	if chk.Evidence.PendingNetAmount == nil || chk.Evidence.PendingNetAmount.Cents() != -6125 {
		t.Fatalf("pendingNetAmount = %v, want -$61.25", chk.Evidence.PendingNetAmount)
	}
	if report.Status != CompletenessStatusAwaitingSettlement || report.CloseReady || report.PendingSettlements != 1 {
		t.Fatalf("overall status=%q closeReady=%v pendingSettlements=%d", report.Status, report.CloseReady, report.PendingSettlements)
	}
}

func TestAssessFinancialCompletenessCase2D_TransferSettlementWindowBoundary(t *testing.T) {
	ctx := t.Context()
	h := newCompletenessTestHousehold(t)
	seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{omitBankReconcile: true, checkingObservedCloseCents: 1071765})

	// Add an unmatched -$800.00 XFER debit on 2026-06-29 and reconcile checking at $10,717.65.
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "CHK-XFER-800",
		Date:        "2026-06-29",
		Name:        "Vanguard Transfer Out",
		BankKind:    "XFER",
		Cents:       -80000,
	})
	closeAmt := USDFromCents(1071765)
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking",
		Date:        "2026-06-30",
		Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
		BankClose:   &closeAmt,
	}); err != nil {
		t.Fatal(err)
	}

	// Day 5 (2026-07-04 <= 2026-06-29 + 5d): awaiting_settlement.
	inWindowRep, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
		Period:              DateRange{From: "2026-06-01", Through: "2026-06-30"},
		AsOf:                "2026-07-04",
		MaxTransferDayDelta: crossAccountIntPtr(5),
	})
	if err != nil {
		t.Fatal(err)
	}
	chkIn := findCompletenessItem(t, inWindowRep, CompletenessDomainCheckingSavings, "bank:checking")
	if chkIn.Status != CompletenessStatusAwaitingSettlement {
		t.Fatalf("asOf=2026-07-04 status=%q, want awaiting_settlement; findings=%+v", chkIn.Status, chkIn.Findings)
	}
	if inWindowRep.PendingSettlements != 1 {
		t.Fatalf("asOf=2026-07-04 pendingSettlements=%d, want 1", inWindowRep.PendingSettlements)
	}

	// Day 6 (2026-07-05 > 2026-06-29 + 5d): unreconciled (unmatched_transfer_leg, $800.00).
	overdueRep, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
		Period:              DateRange{From: "2026-06-01", Through: "2026-06-30"},
		AsOf:                "2026-07-05",
		MaxTransferDayDelta: crossAccountIntPtr(5),
	})
	if err != nil {
		t.Fatal(err)
	}
	chkOver := findCompletenessItem(t, overdueRep, CompletenessDomainCheckingSavings, "bank:checking")
	if chkOver.Status != CompletenessStatusUnreconciled {
		t.Fatalf("asOf=2026-07-05 status=%q, want unreconciled; findings=%+v", chkOver.Status, chkOver.Findings)
	}
	foundUnmatched := false
	for _, f := range chkOver.Findings {
		if f.Category == FinancialExceptionCategoryUnmatchedTransferLeg {
			foundUnmatched = true
			if f.FinancialImpact == nil || f.FinancialImpact.Cents() != 80000 {
				t.Fatalf("unmatched_transfer_leg financialImpact=%v, want $800.00", f.FinancialImpact)
			}
		}
	}
	if !foundUnmatched {
		t.Fatalf("expected unmatched_transfer_leg finding, got %+v", chkOver.Findings)
	}
}

func TestAssessFinancialCompletenessAwaitingSyncStates(t *testing.T) {
	ctx := t.Context()

	t.Run("never_synced bound source yields awaiting_sync", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		saveTestSourceBinding(t, ctx, h, "agg-new", "2026-06-01", false, []AccountSourceBinding{{
			TargetRef:         "bank:savings",
			ExternalAccountID: "ext-sav",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
		}}, nil)

		report, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-07-02",
		})
		if err != nil {
			t.Fatal(err)
		}
		sav := findCompletenessItem(t, report, CompletenessDomainCheckingSavings, "bank:savings")
		if sav.Status != CompletenessStatusAwaitingSync || sav.CloseReady {
			t.Fatalf("never_synced status=%q closeReady=%v, want awaiting_sync/false", sav.Status, sav.CloseReady)
		}
	})

	t.Run("asOf before period.through yields awaiting_sync", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{})

		report, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-06-20",
		})
		if err != nil {
			t.Fatal(err)
		}
		if report.Status != CompletenessStatusAwaitingSync || report.CloseReady {
			t.Fatalf("mid-period status=%q closeReady=%v, want awaiting_sync/false; items=%+v", report.Status, report.CloseReady, report.Items)
		}
	})

	t.Run("trailing gap within grace window yields awaiting_sync and past grace window yields missing_coverage", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		maxStale := 5
		saveTestSourceBinding(t, ctx, h, "agg-tail", "2026-06-01", false, []AccountSourceBinding{{
			TargetRef:         "bank:tail",
			ExternalAccountID: "ext-tail",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
			MaxStaleDays:      &maxStale,
		}}, nil)
		recordTestCoverage(t, ctx, h, "agg-tail", DataSourceDomainBalances, "bank:tail", SyncCoverageStatusComplete, "2026-06-01", "2026-06-28", "2026-06-28T20:00:00Z", "2026-06-28")

		// 2026-07-02: 4d since 2026-06-28 (<=5d), 2d past period.through (<=5d) -> awaiting_sync.
		repWait, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-07-02",
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := findCompletenessItem(t, repWait, CompletenessDomainCheckingSavings, "bank:tail").Status; got != CompletenessStatusAwaitingSync {
			t.Fatalf("in-grace status=%q, want awaiting_sync", got)
		}

		// 2026-07-06: 6d past period.through (>5d) -> missing_coverage.
		repPast, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-07-06",
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := findCompletenessItem(t, repPast, CompletenessDomainCheckingSavings, "bank:tail").Status; got != CompletenessStatusMissingCoverage {
			t.Fatalf("past-grace status=%q, want missing_coverage", got)
		}
	})
}

func TestAssessFinancialCompletenessCase4A_4B_AmbiguousTransfersAndMerchantRuleConflict(t *testing.T) {
	ctx := t.Context()

	t.Run("Case 4A transfer ambiguity", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{omitBankReconcile: true})

		// Add Roth IRA + 1 flow (+$500) and 2 identical checking debits (-$500 each).
		rothSaved, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "roth-ira",
				Name:        "Roth IRA",
				Owners:      []string{"Alex"},
				Institution: "Fidelity",
				Kind:        "roth-ira",
				AsOf:        "2026-05-31",
				Balance:     KnownBalance(USDFromCents(1000000)),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Revision: rothSaved.Revision,
			Account: InvestmentAccount{
				ID:          "roth-ira",
				Name:        "Roth IRA",
				Owners:      []string{"Alex"},
				Institution: "Fidelity",
				Kind:        "roth-ira",
				AsOf:        "2026-06-30",
				Balance:     KnownBalance(USDFromCents(1050000)),
			},
		}); err != nil {
			t.Fatal(err)
		}
		saveTestSourceBinding(t, ctx, h, "agg-roth", "2026-06-01", false, []AccountSourceBinding{{
			TargetRef:         "account:roth-ira",
			ExternalAccountID: "ext-roth",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
		}}, nil)
		recordTestCoverage(t, ctx, h, "agg-roth", DataSourceDomainBalances, "account:roth-ira", SyncCoverageStatusComplete, "2026-06-01", "2026-06-30", "2026-06-30T23:00:00Z", "2026-06-30")

		if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
			ID:        "flow-roth-500",
			Date:      "2026-06-16",
			ToAccount: "roth-ira",
			Amount:    USDFromCents(50000),
		}); err != nil {
			t.Fatal(err)
		}

		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking",
			FITID:       "CHK-ROTH-D1",
			Date:        "2026-06-15",
			Name:        "Fidelity Roth Transfer",
			Cents:       -50000,
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking",
			FITID:       "CHK-ROTH-D2",
			Date:        "2026-06-15",
			Name:        "Fidelity Roth Transfer",
			Cents:       -50000,
		})
		if err := h.db.Update(ctx, func(tx household.Writer) error {
			return budget.SaveBankLedgerBalance(ctx, tx, budget.BankLedgerBalance{
				Destination: "checking",
				Date:        "2026-06-30",
				Cents:       1051765,
			})
		}); err != nil {
			t.Fatal(err)
		}
		closeAmt := USDFromCents(1051765)
		if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
			Destination: "checking",
			Date:        "2026-06-30",
			Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
			BankClose:   &closeAmt,
		}); err != nil {
			t.Fatal(err)
		}

		report, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-07-02",
		})
		if err != nil {
			t.Fatal(err)
		}
		if report.Status != CompletenessStatusAmbiguous || report.CloseReady {
			t.Fatalf("overall status=%q closeReady=%v, want ambiguous/false; findings=%+v", report.Status, report.CloseReady, report.Findings)
		}
		if got := findCompletenessItem(t, report, CompletenessDomainCheckingSavings, "bank:checking").Status; got != CompletenessStatusAmbiguous {
			t.Fatalf("checking status=%q, want ambiguous", got)
		}
		if got := findCompletenessItem(t, report, CompletenessDomainRetirement, "account:roth-ira").Status; got != CompletenessStatusAmbiguous {
			t.Fatalf("roth-ira status=%q, want ambiguous", got)
		}
		if len(report.Findings) != 1 {
			t.Fatalf("expected 1 deduplicated ambiguous_transfer finding, got %+v", report.Findings)
		}
		f := report.Findings[0]
		if f.Category != FinancialExceptionCategoryAmbiguousTransfer || f.FinancialImpact == nil || f.FinancialImpact.Cents() != 50000 {
			t.Fatalf("unexpected finding: %+v", f)
		}
		if !slices.Equal(f.AffectedTargets, []SourceTargetRef{"account:roth-ira", "bank:checking"}) {
			t.Fatalf("affectedTargets = %v, want [account:roth-ira bank:checking]", f.AffectedTargets)
		}
	})

	t.Run("Case 4B merchant rule conflict", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{omitBankReconcile: true})

		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking",
			FITID:       "CHK-CONFLICT-4219",
			Date:        "2026-06-18",
			Name:        "Corner Market Coffee",
			Cents:       -4219,
		})
		if err := h.db.Update(ctx, func(tx household.Writer) error {
			return budget.SaveBankLedgerBalance(ctx, tx, budget.BankLedgerBalance{
				Destination: "checking",
				Date:        "2026-06-30",
				Cents:       1147546,
			})
		}); err != nil {
			t.Fatal(err)
		}
		closeAmt := USDFromCents(1147546)
		if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
			Destination: "checking",
			Date:        "2026-06-30",
			Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
			BankClose:   &closeAmt,
		}); err != nil {
			t.Fatal(err)
		}

		for _, rule := range []MerchantRule{
			{ID: "rule-market", PayeeContains: "Market", Category: "groceries"},
			{ID: "rule-coffee", PayeeContains: "Coffee", Category: "dining"},
		} {
			if _, err := h.SaveMerchantRule(ctx, rule); err != nil {
				t.Fatalf("SaveMerchantRule(%s): %v", rule.ID, err)
			}
		}

		report, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-07-02",
		})
		if err != nil {
			t.Fatal(err)
		}
		if report.Status != CompletenessStatusAmbiguous || report.CloseReady {
			t.Fatalf("overall status=%q closeReady=%v, want ambiguous/false", report.Status, report.CloseReady)
		}
		if len(report.Findings) != 1 {
			t.Fatalf("expected 1 merchant_rule_conflict finding, got %+v", report.Findings)
		}
		f := report.Findings[0]
		if f.Category != FinancialExceptionCategoryMerchantRuleConflict || f.FinancialImpact == nil || f.FinancialImpact.Cents() != 4219 {
			t.Fatalf("unexpected conflict finding: %+v", f)
		}
	})
}

func TestAssessFinancialCompletenessCase5_AuthorizedExceptionsAndSnoozeBoundary(t *testing.T) {
	ctx := t.Context()
	h := newCompletenessTestHousehold(t)
	// Observed bank closing $11,643.08 vs expected $11,517.65 -> exact +$125.43 unexplained difference.
	seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{
		omitBankReconcile:          true,
		checkingObservedCloseCents: 1164308,
	})

	period := DateRange{From: "2026-06-01", Through: "2026-06-30"}

	// Step 1: Unreconciled with exact $125.43 financialImpact.
	repOpen, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
		Period: period,
		AsOf:   "2026-07-02",
	})
	if err != nil {
		t.Fatal(err)
	}
	if repOpen.Status != CompletenessStatusUnreconciled || repOpen.CloseReady || repOpen.OpenBlockingCount != 1 {
		t.Fatalf("repOpen status=%q closeReady=%v open=%d findings=%+v", repOpen.Status, repOpen.CloseReady, repOpen.OpenBlockingCount, repOpen.Findings)
	}
	fp := repOpen.Findings[0].Fingerprint
	if repOpen.Findings[0].FinancialImpact == nil || repOpen.Findings[0].FinancialImpact.Cents() != 12543 {
		t.Fatalf("financialImpact = %v, want $125.43", repOpen.Findings[0].FinancialImpact)
	}

	// Step 2: Snooze until 2026-07-10.
	savedSnooze, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
		EffectiveAt: "2026-07-02",
		Payload: ExceptionState{
			Fingerprint:  fp,
			Status:       ExceptionStatusSnoozed,
			SnoozedUntil: "2026-07-10",
			Note:         "Awaiting bank research credit",
		},
	})
	if err != nil {
		t.Fatalf("SaveExceptionState(snoozed): %v", err)
	}

	// Extend coverage so asOf=2026-07-09 / 2026-07-10 doesn't turn stale on other accounts.
	for _, tup := range []struct {
		src string
		dom DataSourceDomain
		ref SourceTargetRef
	}{
		{"agg-banks", DataSourceDomainTransactions, "bank:checking"},
		{"agg-banks", DataSourceDomainBalances, "bank:checking"},
		{"agg-banks", DataSourceDomainTransactions, "bank:visa"},
		{"agg-banks", DataSourceDomainBalances, "bank:visa"},
		{"agg-invest", DataSourceDomainHoldings, "account:401k"},
		{"agg-invest", DataSourceDomainBalances, "account:401k"},
		{"agg-invest", DataSourceDomainBalances, "account:hsa"},
		{"agg-invest", DataSourceDomainHoldings, "account:vanguard-taxable"},
		{"agg-invest", DataSourceDomainBalances, "account:vanguard-taxable"},
		{"agg-loans", DataSourceDomainLiabilities, "loan:mortgage"},
		{"payroll-gusto", DataSourceDomainPayroll, "entity:alex"},
	} {
		recordTestCoverage(t, ctx, h, tup.src, tup.dom, tup.ref, SyncCoverageStatusComplete, "2026-06-01", "2026-07-10", "2026-07-10T10:00:00Z", "2026-07-05")
	}

	// asOf = 2026-07-05 (< 2026-07-10) -> complete_with_authorized_exceptions, closeReady=true, strictReconciled=false!
	repAuth, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
		Period: period,
		AsOf:   "2026-07-05",
	})
	if err != nil {
		t.Fatal(err)
	}
	if repAuth.Status != CompletenessStatusCompleteWithAuthorizedExceptions || !repAuth.CloseReady || repAuth.StrictReconciled {
		t.Fatalf("asOf=2026-07-05 status=%q closeReady=%v strict=%v", repAuth.Status, repAuth.CloseReady, repAuth.StrictReconciled)
	}
	if repAuth.OpenBlockingCount != 0 || repAuth.AuthorizedCount != 1 {
		t.Fatalf("open=%d auth=%d, want 0/1", repAuth.OpenBlockingCount, repAuth.AuthorizedCount)
	}
	chkAuth := findCompletenessItem(t, repAuth, CompletenessDomainCheckingSavings, "bank:checking")
	if !slices.Equal(chkAuth.AuthorizedException, []string{fp}) || !chkAuth.Findings[0].Authorized || chkAuth.Findings[0].ExceptionStatus != ExceptionStatusSnoozed {
		t.Fatalf("unexpected authorized checking item: %+v", chkAuth)
	}

	// asOf = 2026-07-09 (< 2026-07-10, day before expiry) -> still authorized.
	repDayBefore, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
		Period: period,
		AsOf:   "2026-07-09",
	})
	if err != nil {
		t.Fatal(err)
	}
	if repDayBefore.Status != CompletenessStatusCompleteWithAuthorizedExceptions || !repDayBefore.CloseReady {
		t.Fatalf("asOf=2026-07-09 status=%q closeReady=%v, want complete_with_authorized_exceptions/true", repDayBefore.Status, repDayBefore.CloseReady)
	}

	// asOf = 2026-07-10 (== snoozedUntil, strictly expired!) -> immediately reverts to unreconciled!
	repExpired, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
		Period: period,
		AsOf:   "2026-07-10",
	})
	if err != nil {
		t.Fatal(err)
	}
	if repExpired.Status != CompletenessStatusUnreconciled || repExpired.CloseReady || repExpired.OpenBlockingCount != 1 || repExpired.AuthorizedCount != 0 {
		t.Fatalf("asOf=2026-07-10 (expired snooze) status=%q closeReady=%v open=%d auth=%d, want unreconciled/false/1/0",
			repExpired.Status, repExpired.CloseReady, repExpired.OpenBlockingCount, repExpired.AuthorizedCount)
	}

	// Acknowledged authorizes indefinitely (effective 2026-07-10).
	if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
		ExpectedRevision: savedSnooze.Revision,
		EffectiveAt:      "2026-07-10",
		Payload: ExceptionState{
			Fingerprint: fp,
			Status:      ExceptionStatusAcknowledged,
			Note:        "Accepted timing difference",
		},
	}); err != nil {
		t.Fatal(err)
	}
	repAck, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
		Period: period,
		AsOf:   "2026-07-10",
	})
	if err != nil {
		t.Fatal(err)
	}
	if repAck.Status != CompletenessStatusCompleteWithAuthorizedExceptions || !repAck.CloseReady || repAck.StrictReconciled {
		t.Fatalf("acknowledged status=%q closeReady=%v strict=%v, want complete_with_authorized_exceptions/true/false",
			repAck.Status, repAck.CloseReady, repAck.StrictReconciled)
	}

	// Partial authorization: add a second unauthorized blocking issue (pending A1 record) on bank:checking;
	// target must NOT stay complete_with_authorized_exceptions when an unauthorized finding exists!
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-banks",
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "pending-second-issue",
			TargetRef:        "bank:checking",
			Status:           SourceRecordStatePending,
			EffectiveDate:    "2026-06-30",
			ObservedAt:       "2026-06-30T21:00:00Z",
			Amount:           USDFromCents(-1500),
			Payee:            "Pending Coffee",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	repPartial, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
		Period: period,
		AsOf:   "2026-07-10",
	})
	if err != nil {
		t.Fatal(err)
	}
	chkPartial := findCompletenessItem(t, repPartial, CompletenessDomainCheckingSavings, "bank:checking")
	if chkPartial.Status != CompletenessStatusAwaitingSettlement || chkPartial.CloseReady {
		t.Fatalf("partial auth checking status=%q closeReady=%v, want awaiting_settlement/false", chkPartial.Status, chkPartial.CloseReady)
	}
	if repPartial.OpenBlockingCount != 1 || repPartial.AuthorizedCount != 1 || repPartial.CloseReady {
		t.Fatalf("partial auth report open=%d auth=%d closeReady=%v, want 1/1/false", repPartial.OpenBlockingCount, repPartial.AuthorizedCount, repPartial.CloseReady)
	}
}

func TestAssessFinancialCompletenessUnsupportedAndPolicyExcluded(t *testing.T) {
	ctx := t.Context()

	t.Run("empty household is policy_excluded", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		rep, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-07-02",
		})
		if err != nil {
			t.Fatal(err)
		}
		if rep.Status != CompletenessStatusPolicyExcluded || !rep.CloseReady || rep.StrictReconciled || len(rep.Items) != 0 {
			t.Fatalf("empty household report = %+v", rep)
		}
	})

	t.Run("non-USD bank register is unsupported and can be policy_excluded", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{})
		if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{
			Accounts: []CurrencyAccount{{
				ID:      "eu-cash",
				Date:    "2026-01-01",
				Opening: CurrencyAmount{Currency: "EUR", Amount: "500.00"},
			}},
		}); err != nil {
			t.Fatalf("SaveCurrencyBudgetRecords: %v", err)
		}

		// Without exclusion -> unsupported, closeReady=false.
		repUnsup, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-07-02",
		})
		if err != nil {
			t.Fatal(err)
		}
		eu := findCompletenessItem(t, repUnsup, CompletenessDomainCheckingSavings, "bank:eu-cash")
		if eu.Status != CompletenessStatusUnsupported || eu.CloseReady {
			t.Fatalf("eu-cash status=%q closeReady=%v, want unsupported/false", eu.Status, eu.CloseReady)
		}
		if repUnsup.Status != CompletenessStatusUnsupported || repUnsup.CloseReady {
			t.Fatalf("overall status=%q closeReady=%v, want unsupported/false", repUnsup.Status, repUnsup.CloseReady)
		}

		// With excludedTargets -> bank:eu-cash becomes policy_excluded and overall becomes complete_reconciled!
		repExcl, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period:          DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:            "2026-07-02",
			ExcludedTargets: []SourceTargetRef{"bank:eu-cash"},
		})
		if err != nil {
			t.Fatal(err)
		}
		euExcl := findCompletenessItem(t, repExcl, CompletenessDomainCheckingSavings, "bank:eu-cash")
		if euExcl.Status != CompletenessStatusPolicyExcluded || !euExcl.CloseReady {
			t.Fatalf("excluded eu-cash status=%q closeReady=%v, want policy_excluded/true", euExcl.Status, euExcl.CloseReady)
		}
		if repExcl.Status != CompletenessStatusCompleteReconciled || !repExcl.CloseReady || !repExcl.StrictReconciled {
			t.Fatalf("overall after excluding eu-cash: status=%q closeReady=%v strict=%v", repExcl.Status, repExcl.CloseReady, repExcl.StrictReconciled)
		}

		// With excludedDomains -> loans domain becomes policy_excluded.
		repDomExcl, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period:          DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:            "2026-07-02",
			ExcludedTargets: []SourceTargetRef{"bank:eu-cash"},
			ExcludedDomains: []string{CompletenessDomainLoans},
		})
		if err != nil {
			t.Fatal(err)
		}
		loanDom := findCompletenessDomain(t, repDomExcl, CompletenessDomainLoans)
		if loanDom.Status != CompletenessStatusPolicyExcluded || loanDom.TargetCount != 1 || loanDom.ReadyCount != 1 || loanDom.BlockedCount != 0 {
			t.Fatalf("excluded loans domain summary = %+v", loanDom)
		}
	})
}

func TestAssessFinancialCompletenessDomainDiscrepancies(t *testing.T) {
	ctx := t.Context()

	t.Run("brokerage partial holdings and stale quote", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{})

		// Replace vanguard-taxable closing valuation with partial holdings ($20,500 itemized vs $21,000 balance).
		cur, err := h.InvestmentAccount(ctx, "vanguard-taxable")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Revision: cur.Revision,
			Account: InvestmentAccount{
				ID:          "vanguard-taxable",
				Name:        "Vanguard Taxable",
				Owners:      []string{"Alex"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-30",
				Balance:     KnownBalance(USDFromCents(2100000)),
				Holdings: []InvestmentHolding{{
					Name:       "Vanguard Total Stock Market ETF",
					Symbol:     "VTI",
					Value:      USDFromCents(2050000),
					AssetClass: RebalancingHoldingsAssetClassKindUsEquity,
				}},
			},
		}); err != nil {
			t.Fatal(err)
		}

		rep, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-07-02",
		})
		if err != nil {
			t.Fatal(err)
		}
		vg := findCompletenessItem(t, rep, CompletenessDomainBrokerage, "account:vanguard-taxable")
		if vg.Status != CompletenessStatusUnreconciled {
			t.Fatalf("vanguard partial holdings status=%q, want unreconciled", vg.Status)
		}
		if v, ok := vg.Evidence.UnexplainedDifference.Value(); !ok || v.Cents() != 50000 {
			t.Fatalf("vanguard unexplainedDifference=(%s, %v), want $500.00", v, ok)
		}
		if len(vg.Findings) != 1 || vg.Findings[0].Category != FinancialExceptionCategoryPositionMismatch || vg.Findings[0].FinancialImpact.Cents() != 50000 {
			t.Fatalf("unexpected vanguard findings: %+v", vg.Findings)
		}
	})

	t.Run("brokerage stale quote exceeds quoteMaxAgeDays", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{})
		// Add a holding with a symbol whose quote is 10 days old (2026-06-20 vs periodThrough 2026-06-30).
		saveTestQuote(t, h, "VXUS", "62.50", "2026-06-20T20:00:00Z")
		cur, err := h.InvestmentAccount(ctx, "vanguard-taxable")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Revision: cur.Revision,
			Account: InvestmentAccount{
				ID:          "vanguard-taxable",
				Name:        "Vanguard Taxable",
				Owners:      []string{"Alex"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-30",
				Balance:     KnownBalance(USDFromCents(2100000)),
				Holdings: []InvestmentHolding{
					{
						Name:       "Vanguard Total Stock Market ETF",
						Symbol:     "VTI",
						Value:      USDFromCents(1500000),
						AssetClass: RebalancingHoldingsAssetClassKindUsEquity,
					},
					{
						Name:       "Vanguard Total International ETF",
						Symbol:     "VXUS",
						Value:      USDFromCents(600000),
						AssetClass: RebalancingHoldingsAssetClassKindIntlEquity,
					},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}

		// With default quoteMaxAgeDays=7: VXUS (10d) fails -> unreconciled.
		repStale, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-07-02",
		})
		if err != nil {
			t.Fatal(err)
		}
		vgStale := findCompletenessItem(t, repStale, CompletenessDomainBrokerage, "account:vanguard-taxable")
		if vgStale.Status != CompletenessStatusUnreconciled {
			t.Fatalf("stale quote status=%q, want unreconciled", vgStale.Status)
		}

		// With quoteMaxAgeDays=10: VXUS (10d <= 10d) passes -> complete_reconciled.
		repFresh, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period:          DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:            "2026-07-02",
			QuoteMaxAgeDays: crossAccountIntPtr(10),
		})
		if err != nil {
			t.Fatal(err)
		}
		if repFresh.Status != CompletenessStatusCompleteReconciled {
			t.Fatalf("quoteMaxAgeDays=10 status=%q, want complete_reconciled; findings=%+v", repFresh.Status, repFresh.Findings)
		}
	})

	t.Run("unreconciled budget month", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{skipBudgetReconcile: true})

		rep, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:   "2026-07-02",
		})
		if err != nil {
			t.Fatal(err)
		}
		bud := findCompletenessItem(t, rep, CompletenessDomainBudget, "")
		if bud.Status != CompletenessStatusUnreconciled || len(bud.Findings) != 1 || bud.Findings[0].Category != FinancialExceptionCategoryBudgetUnreconciled {
			t.Fatalf("budget item = %+v", bud)
		}
	})

	t.Run("loan discrepancy against A1 liability record", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{})
		// Record a principal payment on 2026-06-15 so canonical lender register drops to $249,000.00,
		// while the already-ingested A1 liability SourceRecord on 2026-06-30 still reports $250,000.00.
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking",
			FITID:       "CHK-MTG-1",
			Date:        "2026-06-15",
			Name:        "Mortgage Payment",
			Cents:       -100000,
			LoanPayment: &budget.LoanPayment{LoanID: "mortgage", Principal: 100000},
		})

		rep, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period:  DateRange{From: "2026-06-01", Through: "2026-06-30"},
			AsOf:    "2026-07-02",
			Domains: []string{CompletenessDomainLoans},
		})
		if err != nil {
			t.Fatal(err)
		}
		loan := findCompletenessItem(t, rep, CompletenessDomainLoans, "loan:mortgage")
		if loan.Status != CompletenessStatusUnreconciled {
			t.Fatalf("loan status=%q, want unreconciled", loan.Status)
		}
		if v, ok := loan.Evidence.UnexplainedDifference.Value(); !ok || v.Cents() != 100000 {
			t.Fatalf("loan unexplainedDifference=(%s, %v), want $1,000.00", v, ok)
		}
		if len(loan.Findings) != 1 || loan.Findings[0].Category != FinancialExceptionCategoryLoanPaymentDiscrepancy || loan.Findings[0].FinancialImpact.Cents() != 100000 {
			t.Fatalf("unexpected loan findings: %+v", loan.Findings)
		}
	})
}

func TestAssessFinancialCompletenessCase6A_BiTemporalHistoricalReproducibility(t *testing.T) {
	ctx := t.Context()
	h := newCompletenessSQLiteHousehold(t)
	seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{omitBankReconcile: true})

	// Seed an initial C6 ExceptionState effective 2026-07-01 so we can also test
	// later ExceptionState edits effective 2026-07-15!
	period := DateRange{From: "2026-06-01", Through: "2026-06-30"}
	req := FinancialCompletenessRequest{
		Period: period,
		AsOf:   "2026-07-02",
	}

	initialRep, err := h.AssessFinancialCompleteness(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(initialRep.Findings) != 1 {
		t.Fatalf("expected 1 finding (unreconciled checking), got %+v", initialRep.Findings)
	}
	fp := initialRep.Findings[0].Fingerprint
	savedEx, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
		EffectiveAt: "2026-07-01",
		Payload: ExceptionState{
			Fingerprint:  fp,
			Status:       ExceptionStatusSnoozed,
			SnoozedUntil: "2026-07-10",
			Note:         "Initial July 1 snooze",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Snapshot BEFORE 2026-07-15 mutations.
	beforeRep, err := h.AssessFinancialCompleteness(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if beforeRep.Status != CompletenessStatusCompleteWithAuthorizedExceptions {
		t.Fatalf("beforeRep status = %q, want complete_with_authorized_exceptions", beforeRep.Status)
	}
	beforeJSON, err := json.Marshal(beforeRep)
	if err != nil {
		t.Fatal(err)
	}

	// Apply 2026-07-15 mutations across postings, valuations, new accounts, quotes,
	// sync coverage updates, pending source records, and ExceptionState edits!
	// 1. Later-dated bank posting (2026-07-15).
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "CHK-JUL-15",
		Date:        "2026-07-15",
		Name:        "July Rent",
		Cents:       -220000,
	})
	// 2. Later-dated investment valuation (2026-07-15) + brand-new account dated 2026-07-15.
	vgCur, err := h.InvestmentAccount(ctx, "vanguard-taxable")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Revision: vgCur.Revision,
		Account: InvestmentAccount{
			ID:          "vanguard-taxable",
			Name:        "Vanguard Taxable",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-07-15",
			Balance:     KnownBalance(USDFromCents(2250000)),
			Holdings: []InvestmentHolding{{
				Name:       "Vanguard Total Stock Market ETF",
				Symbol:     "VTI",
				Value:      USDFromCents(2250000),
				AssetClass: RebalancingHoldingsAssetClassKindUsEquity,
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "future-brokerage",
			Name:        "Future Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Schwab",
			Kind:        "brokerage",
			AsOf:        "2026-07-15",
			Balance:     KnownBalance(USDFromCents(500000)),
		},
	}); err != nil {
		t.Fatal(err)
	}
	// 3. Later-dated quote (2026-07-15).
	saveTestQuote(t, h, "VTI", "295.00", "2026-07-15T20:00:00Z")
	// 4. Later-dated SyncCoverage update (2026-07-15).
	recordTestCoverage(t, ctx, h, "agg-banks", DataSourceDomainTransactions, "bank:checking", SyncCoverageStatusComplete, "2026-07-01", "2026-07-15", "2026-07-15T12:00:00Z", "2026-07-15")
	// 5. Later-dated pending SourceRecord (2026-07-15).
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-banks",
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "jul-15-pending",
			TargetRef:        "bank:checking",
			Status:           SourceRecordStatePending,
			EffectiveDate:    "2026-07-15",
			ObservedAt:       "2026-07-15T12:00:00Z",
			Amount:           USDFromCents(-9900),
			Payee:            "July Pending",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	// 6. Later-dated ExceptionState edit (2026-07-15 -> resolved).
	if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
		ExpectedRevision: savedEx.Revision,
		EffectiveAt:      "2026-07-15",
		Payload: ExceptionState{
			Fingerprint: fp,
			Status:      ExceptionStatusResolved,
			Note:        "Resolved on July 15",
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Snapshot AFTER 2026-07-15 mutations MUST be byte-identical to BEFORE!
	afterRep, err := h.AssessFinancialCompleteness(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	afterJSON, err := json.Marshal(afterRep)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeJSON, afterJSON) {
		t.Fatalf("Case 6A bi-temporal reproducibility violated!\nbefore=%s\nafter =%s", beforeJSON, afterJSON)
	}
}

func TestAssessFinancialCompletenessEdgeCases_UnsupportedAuthA1FailuresAndSavedCard(t *testing.T) {
	ctx := t.Context()
	period := DateRange{From: "2026-06-01", Through: "2026-06-30"}

	t.Run("acknowledged exception cannot authorize unsupported target", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{})
		if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{
			Accounts: []CurrencyAccount{{
				ID:      "eu-cash",
				Date:    "2026-01-01",
				Opening: CurrencyAmount{Currency: "EUR", Amount: "500.00"},
			}},
		}); err != nil {
			t.Fatal(err)
		}

		rep1, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period:  period,
			AsOf:    "2026-07-02",
			Targets: []SourceTargetRef{"bank:eu-cash"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if rep1.Status != CompletenessStatusUnsupported || len(rep1.Findings) != 1 {
			t.Fatalf("rep1 = %+v", rep1)
		}
		if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
			EffectiveAt: "2026-07-02",
			Payload: ExceptionState{
				Fingerprint: rep1.Findings[0].Fingerprint,
				Status:      ExceptionStatusAcknowledged,
				Note:        "Attempt to acknowledge unsupported target",
			},
		}); err != nil {
			t.Fatal(err)
		}

		rep2, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period:  period,
			AsOf:    "2026-07-02",
			Targets: []SourceTargetRef{"bank:eu-cash"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if rep2.Status != CompletenessStatusUnsupported || rep2.CloseReady {
			t.Fatalf("unsupported must remain unsupported/false, got %q/%v", rep2.Status, rep2.CloseReady)
		}
		if rep2.AuthorizedCount != 0 || rep2.OpenBlockingCount != 1 || rep2.Findings[0].Authorized {
			t.Fatalf("unsupported finding must not be authorized: open=%d auth=%d finding=%+v",
				rep2.OpenBlockingCount, rep2.AuthorizedCount, rep2.Findings[0])
		}
	})

	t.Run("A1 partial_failure and unavailable yield missing_coverage and A1 unsupported yields unsupported", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		saveTestSourceBinding(t, ctx, h, "agg-fail", "2026-06-01", false, []AccountSourceBinding{
			{
				TargetRef:         "bank:pf",
				ExternalAccountID: "ext-pf",
				BankAccountKind:   BankAccountKindDeposit,
				SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
			},
			{
				TargetRef:         "bank:unavail",
				ExternalAccountID: "ext-unavail",
				BankAccountKind:   BankAccountKindDeposit,
				SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
			},
			{
				TargetRef:         "bank:unsup",
				ExternalAccountID: "ext-unsup",
				BankAccountKind:   BankAccountKindDeposit,
				SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
			},
		}, nil)

		if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
			SourceID:       "agg-fail",
			Domain:         DataSourceDomainBalances,
			TargetRef:      "bank:pf",
			Status:         SyncCoverageStatusPartialFailure,
			CoveredFrom:    "2026-06-01",
			CoveredThrough: "2026-06-30",
			LastSyncedAt:   "2026-06-30T20:00:00Z",
			ErrorCode:      "rate_limit",
			ErrorMessage:   "transient sync failure",
			EffectiveAt:    "2026-06-30",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
			SourceID:     "agg-fail",
			Domain:       DataSourceDomainBalances,
			TargetRef:    "bank:unavail",
			Status:       SyncCoverageStatusUnavailable,
			LastSyncedAt: "2026-06-30T20:00:00Z",
			ErrorCode:    "auth_expired",
			ErrorMessage: "reauth required",
			EffectiveAt:  "2026-06-30",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
			SourceID:     "agg-fail",
			Domain:       DataSourceDomainBalances,
			TargetRef:    "bank:unsup",
			Status:       SyncCoverageStatusUnsupported,
			LastSyncedAt: "2026-06-30T20:00:00Z",
			EffectiveAt:  "2026-06-30",
		}); err != nil {
			t.Fatal(err)
		}

		rep, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period: period,
			AsOf:   "2026-07-02",
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := findCompletenessItem(t, rep, CompletenessDomainCheckingSavings, "bank:pf").Status; got != CompletenessStatusMissingCoverage {
			t.Fatalf("partial_failure status=%q, want missing_coverage", got)
		}
		if got := findCompletenessItem(t, rep, CompletenessDomainCheckingSavings, "bank:unavail").Status; got != CompletenessStatusMissingCoverage {
			t.Fatalf("unavailable status=%q, want missing_coverage", got)
		}
		if got := findCompletenessItem(t, rep, CompletenessDomainCheckingSavings, "bank:unsup").Status; got != CompletenessStatusUnsupported {
			t.Fatalf("unsupported status=%q, want unsupported", got)
		}
	})

	t.Run("saved card unentered statement yields unreconciled", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		if _, err := h.SaveCard(ctx, SaveCardRequest{
			ID:         "sapphire",
			Name:       "Sapphire Preferred",
			ClosingDay: 15,
			PaymentDay: 10,
		}); err != nil {
			t.Fatalf("SaveCard: %v", err)
		}
		saveTestSourceBinding(t, ctx, h, "agg-card", "2026-06-01", false, []AccountSourceBinding{{
			TargetRef:         "card:sapphire",
			ExternalAccountID: "ext-sapphire",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainStatements},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainStatements: 10},
		}}, nil)
		recordTestCoverage(t, ctx, h, "agg-card", DataSourceDomainStatements, "card:sapphire", SyncCoverageStatusComplete, "2026-06-01", "2026-06-30", "2026-06-30T20:00:00Z", "2026-06-30")

		rep, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
			Period:  period,
			AsOf:    "2026-07-02",
			Domains: []string{CompletenessDomainCreditCards},
		})
		if err != nil {
			t.Fatal(err)
		}
		card := findCompletenessItem(t, rep, CompletenessDomainCreditCards, "card:sapphire")
		if card.Status != CompletenessStatusUnreconciled || card.CloseReady {
			t.Fatalf("unentered card statement status=%q closeReady=%v, want unreconciled/false", card.Status, card.CloseReady)
		}
	})
}
