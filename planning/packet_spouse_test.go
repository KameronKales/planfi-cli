package planning

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
)

func TestSpousePacketRequestValidation(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantPtr string
	}{
		{
			name:    "missing asOf",
			raw:     `{}`,
			wantPtr: "/asOf",
		},
		{
			name:    "invalid asOf date",
			raw:     `{"asOf":"2026-02-30"}`,
			wantPtr: "/asOf",
		},
		{
			name:    "unknown field",
			raw:     `{"asOf":"2026-06-15","extra":true}`,
			wantPtr: "/extra",
		},
		{
			name:    "blank viewScope",
			raw:     `{"asOf":"2026-06-15","viewScope":""}`,
			wantPtr: "/viewScope",
		},
		{
			name:    "uppercase viewScope",
			raw:     `{"asOf":"2026-06-15","viewScope":"SPOUSE"}`,
			wantPtr: "/viewScope",
		},
		{
			name:    "null viewScope",
			raw:     `{"asOf":"2026-06-15","viewScope":null}`,
			wantPtr: "/viewScope",
		},
		{
			name:    "unknown viewScope",
			raw:     `{"asOf":"2026-06-15","viewScope":"admin"}`,
			wantPtr: "/viewScope",
		},
		{
			name:    "blank scenario",
			raw:     `{"asOf":"2026-06-15","scenario":""}`,
			wantPtr: "/scenario",
		},
		{
			name:    "fromDate equal to asOf",
			raw:     `{"asOf":"2026-06-15","fromDate":"2026-06-15"}`,
			wantPtr: "/fromDate",
		},
		{
			name:    "fromDate after asOf",
			raw:     `{"asOf":"2026-06-15","fromDate":"2026-06-20"}`,
			wantPtr: "/fromDate",
		},
		{
			name:    "blank fromDate",
			raw:     `{"asOf":"2026-06-15","fromDate":""}`,
			wantPtr: "/fromDate",
		},
		{
			name:    "null realEstateMarketValues",
			raw:     `{"asOf":"2026-06-15","realEstateMarketValues":null}`,
			wantPtr: "/realEstateMarketValues",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var req SpousePacketRequest
			err := json.Unmarshal([]byte(tc.raw), &req)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.raw)
			}
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if ptr, ok := InputPointer(err); !ok || ptr != tc.wantPtr {
				t.Fatalf("expected pointer %q, got %q (ok=%v, err=%v)", tc.wantPtr, ptr, ok, err)
			}
		})
	}

	var valid SpousePacketRequest
	if err := json.Unmarshal([]byte(`{"asOf":"2026-06-15"}`), &valid); err != nil {
		t.Fatalf("valid request failed: %v", err)
	}
	if valid.EffectiveViewScope() != ViewScopeSpouse {
		t.Fatalf("EffectiveViewScope = %q, want %q", valid.EffectiveViewScope(), ViewScopeSpouse)
	}
}

func seedSpouseWorkedCase2Household(t *testing.T) *Household {
	t.Helper()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	ctx := context.Background()

	// Checking: $12,500.00
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(1_250_000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}

	// Brokerage: $100,000.00 (valued on 2026-05-01 and 2026-06-15)
	savedInv, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "acct-brokerage",
			Name:        "Joint Taxable Brokerage",
			Owners:      []string{"Alice", "Bob"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-05-01",
			Balance:     KnownBalance(USDFromCents(10_000_000)),
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(May): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "acct-brokerage",
			Name:        "Joint Taxable Brokerage",
			Owners:      []string{"Alice", "Bob"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     KnownBalance(USDFromCents(10_000_000)),
		},
		Revision: savedInv.Revision,
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(June): %v", err)
	}

	// Mortgage: -$200,000.00 remaining debt
	apr := 0.06
	term := 360
	pi := USDFromCents(119_910)
	if _, err := h.SaveLenderLoan(ctx, LenderLoan{
		ID:                 "home-mortgage",
		Date:               "2020-05-01",
		Principal:          USDFromCents(20_000_000),
		DefaultAPR:         &apr,
		OriginalTermMonths: &term,
		MonthlyPI:          &pi,
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}

	// Primary residence: purchasePrice $400,000.00 (NEVER substituted for market value)
	if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
		Property: RealEstateProperty{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             USDFromCents(40_000_000),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}

	// Vehicle OtherAsset explicitly valued at $0.00
	usdZero := USDFromCents(0)
	if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
		Payload: OtherAsset{
			ID:           "car",
			Kind:         OtherAssetVehicle,
			Name:         "Family Sedan",
			ValuationUSD: &usdZero,
			ValuedAsOf:   "2026-05-01",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}

	return h
}

func TestSpousePacket_WorkedCase2A_And_2B_KnownZeroVsUnvaluedAndBridgeParity(t *testing.T) {
	h := seedSpouseWorkedCase2Household(t)
	ctx := context.Background()

	// === Worked Case 2A: unvalued primary residence ===
	pkt2A, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf: "2026-06-15",
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(2A): %v", err)
	}

	if pkt2A.SchemaVersion != SpousePacketSchemaVersion {
		t.Fatalf("SchemaVersion = %d, want %d", pkt2A.SchemaVersion, SpousePacketSchemaVersion)
	}
	if pkt2A.ScopeMeta.ViewScope != ViewScopeSpouse {
		t.Fatalf("ViewScope = %q, want %q", pkt2A.ScopeMeta.ViewScope, ViewScopeSpouse)
	}
	if err := pkt2A.ScopeMeta.Validate(); err != nil {
		t.Fatalf("ScopeMeta.Validate: %v", err)
	}

	if pkt2A.Completeness.Complete {
		t.Fatalf("Case 2A: completeness.complete = true, want false")
	}
	if !slices.Contains(pkt2A.Completeness.MissingInputs, "property:home") {
		t.Fatalf("Case 2A: missingInputs = %v, want property:home", pkt2A.Completeness.MissingInputs)
	}

	// Total Net Worth and RealEstate sleeve MUST be Unavailable (Known=false)
	if _, known := pkt2A.BalanceSheet.NetWorth.Value(); known {
		t.Fatalf("Case 2A: NetWorth should be Unavailable, got known=%v", pkt2A.BalanceSheet.NetWorth)
	}
	if _, known := pkt2A.BalanceSheet.RealEstate.Total.Value(); known {
		t.Fatalf("Case 2A: RealEstate sleeve should be Unavailable, got known=%v", pkt2A.BalanceSheet.RealEstate.Total)
	}
	// KnownNetWorth excludes unvalued home: $12,500 + $100,000 - $200,000 + $0 = -$87,500.00
	if pkt2A.BalanceSheet.KnownNetWorth.Cents() != -8_750_000 {
		t.Fatalf("Case 2A: KnownNetWorth = %s, want -$87,500.00 (never purchase price)", pkt2A.BalanceSheet.KnownNetWorth)
	}

	// OtherAssets sleeve and vehicle item MUST be Known=true with literal $0.00
	otherTotal, otherKnown := pkt2A.BalanceSheet.OtherAssets.Total.Value()
	if !otherKnown || otherTotal.Cents() != 0 {
		t.Fatalf("Case 2A: OtherAssets total = (%v, %t), want ($0.00, true)", otherTotal, otherKnown)
	}

	var foundHome, foundCar bool
	for _, it := range pkt2A.BalanceSheet.Items {
		switch {
		case it.Source == "real-estate" && it.ID == "home":
			foundHome = true
			if _, known := it.Value.Value(); known {
				t.Fatalf("Case 2A: home must be Known=false (Unavailable), got %v", it.Value)
			}
			if it.Label != "Primary Residence" {
				t.Fatalf("Case 2A: home label = %q, want Primary Residence", it.Label)
			}
		case it.Source == "other-asset" && it.ID == "car":
			foundCar = true
			v, known := it.Value.Value()
			if !known || v.Cents() != 0 {
				t.Fatalf("Case 2A: car must be Known=true / $0.00, got (%v, %t)", v, known)
			}
		}
	}
	if !foundHome || !foundCar {
		t.Fatalf("Case 2A: expected home (%t) and car (%t) in balance sheet items", foundHome, foundCar)
	}
	if !pkt2A.NetWorthBridge.ReconciledToCent {
		t.Fatalf("Case 2A: NetWorthBridge must reconcile to the cent")
	}

	// JSON round-trip check
	raw2A, err := json.Marshal(pkt2A)
	if err != nil {
		t.Fatalf("json.Marshal(2A): %v", err)
	}
	var roundTrip2A SpousePacket
	if err := json.Unmarshal(raw2A, &roundTrip2A); err != nil {
		t.Fatalf("json.Unmarshal(2A): %v", err)
	}

	// === Worked Case 2B: supply realEstateMarketValues={"home":"450000.00"} ===
	marketVals := map[string]USD{"home": USDFromCents(45_000_000)}
	pkt2B, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		RealEstateMarketValues: marketVals,
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(2B): %v", err)
	}

	if !pkt2B.Completeness.Complete {
		t.Fatalf("Case 2B: completeness.complete = false (missing=%v), want true", pkt2B.Completeness.MissingInputs)
	}
	if len(pkt2B.Completeness.MissingInputs) != 0 {
		t.Fatalf("Case 2B: missingInputs = %v, want empty", pkt2B.Completeness.MissingInputs)
	}

	// Independent derivation: $12,500 + $100,000 - $200,000 + $450,000 + $0.00 = $362,500.00
	const wantNetWorthCents = int64(36_250_000)
	nw2B, nwKnown := pkt2B.BalanceSheet.NetWorth.Value()
	if !nwKnown || nw2B.Cents() != wantNetWorthCents {
		t.Fatalf("Case 2B: BalanceSheet.NetWorth = (%s, %t), want ($362,500.00, true)", nw2B, nwKnown)
	}

	// Verify exact-cent parity against canonical householdBalanceSheetAsOfTx directly
	canonicalBS, err := transaction(ctx, h.db.View, func(tx household.Reader) (MonthlyCloseBalanceSheet, error) {
		return householdBalanceSheetAsOfTx(ctx, tx, "2026-06-15", marketVals)
	})
	if err != nil {
		t.Fatalf("householdBalanceSheetAsOfTx: %v", err)
	}
	canonNW, canonKnown := canonicalBS.NetWorth.Value()
	if !canonKnown || canonNW.Cents() != nw2B.Cents() {
		t.Fatalf("Case 2B: parity mismatch vs householdBalanceSheetAsOfTx: packet=%s canonical=%s", nw2B, canonNW)
	}

	// Verify exact-cent parity with NetWorthBridge closing net worth
	if !pkt2B.NetWorthBridge.ReconciledToCent {
		t.Fatalf("Case 2B: NetWorthBridge.ReconciledToCent = false, want true")
	}
	bridgeClose, bridgeCloseKnown := pkt2B.NetWorthBridge.ClosingNetWorth.Value()
	if !bridgeCloseKnown || bridgeClose.Cents() != wantNetWorthCents {
		t.Fatalf("Case 2B: NetWorthBridge.ClosingNetWorth = (%s, %t), want ($362,500.00, true)", bridgeClose, bridgeCloseKnown)
	}
	if pkt2B.NetWorthBridge.KnownClosingNetWorth.Cents() != wantNetWorthCents {
		t.Fatalf("Case 2B: NetWorthBridge.KnownClosingNetWorth = %s, want $362,500.00", pkt2B.NetWorthBridge.KnownClosingNetWorth)
	}

	// Vehicle MUST stay fixed at Known=true / $0.00
	other2B, other2BKnown := pkt2B.BalanceSheet.OtherAssets.Total.Value()
	if !other2BKnown || other2B.Cents() != 0 {
		t.Fatalf("Case 2B: vehicle sleeve drifted: (%s, %t), want ($0.00, true)", other2B, other2BKnown)
	}
}

func TestSpousePacket_EmptyAndUnconfiguredMandate(t *testing.T) {
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	pkt, err := h.BuildSpousePacket(context.Background(), SpousePacketRequest{
		AsOf: "2026-06-15",
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(empty): %v", err)
	}
	if pkt.Mandate.Configured {
		t.Fatalf("empty household: Mandate.Configured = true, want false")
	}
	if pkt.Mandate.Status != SpouseMandateStatusNotConfigured {
		t.Fatalf("empty household: Mandate.Status = %q, want %q", pkt.Mandate.Status, SpouseMandateStatusNotConfigured)
	}
	if pkt.Mandate.Rules == nil || len(pkt.Mandate.Rules) != 0 {
		t.Fatalf("empty household: Mandate.Rules = %v, want non-nil empty slice", pkt.Mandate.Rules)
	}
	if _, known := pkt.BalanceSheet.NetWorth.Value(); known {
		t.Fatalf("empty household: NetWorth should be Unavailable")
	}
	if pkt.Completeness.Complete {
		t.Fatalf("empty household: Completeness.Complete = true, want false")
	}
	if !pkt.NetWorthBridge.ReconciledToCent {
		t.Fatalf("empty household: NetWorthBridge.ReconciledToCent = false, want true")
	}
	if pkt.PriorityDecisions == nil {
		t.Fatalf("empty household: PriorityDecisions should be non-nil")
	}
	if pkt.Deadlines.Highlights == nil {
		t.Fatalf("empty household: Deadlines.Highlights should be non-nil")
	}
}

func TestSpousePacket_MandateDecisionsDeadlinesAndSavedCloses(t *testing.T) {
	h := seedSpouseWorkedCase2Household(t)
	ctx := context.Background()

	// Save active HouseholdMandate
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		EffectiveAt: "2026-01-01",
		Payload: HouseholdMandate{
			CashReserveFloor:    USDFromCents(1_000_000),
			CashReserveTarget:   USDFromCents(2_000_000),
			MonthlyInvestTarget: USDFromCents(500_000),
			AllocationTargets: []MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
			},
			MaxSingleStockBps:           1500,
			MinUmbrellaCoverageRatioBps: 0,
			AlertMaterialityUSD:         USDFromCents(50_000),
			TaxPriorityOrder:            []string{"401k_match", "hsa", "roth_ira"},
			FamilyPriorities:            []string{"Maintain 6-month cash cushion", "Keep estate documents current"},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}

	// Save approving entity alice
	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2025-01-01",
		Payload:     HouseholdEntity{ID: "alice", Kind: HouseholdEntityPerson, DisplayName: "Alice Example"},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}

	// Create 2 open DecisionRecords (1 proposed, 1 approved) + 1 executed (must be excluded)
	state, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	for _, dr := range []DecisionRecord{
		{
			ID:             "dec-proposed-1",
			Title:          "Increase cash reserve to $20k target",
			Status:         DecisionStatusProposed,
			Category:       DecisionCategoryCashReserve,
			SnapshotDigest: state.Digest,
			Summary:        "Move $7,500 from brokerage to high-yield savings.",
			Rationale:      "Brings cash cushion from $12,500 to $20,000 target.",
			Alternatives:   []DecisionAlternative{},
			ApprovedBy:     []string{},
		},
		{
			ID:             "dec-approved-1",
			Title:          "Rebalance taxable equities",
			Status:         DecisionStatusApproved,
			Category:       DecisionCategoryRebalancing,
			SnapshotDigest: state.Digest,
			Summary:        "Trim domestic equity overweight back to 70/30.",
			Rationale:      "Matches household mandate allocation target.",
			Alternatives:   []DecisionAlternative{},
			ApprovedBy:     []string{"alice"},
			DecidedAt:      "2026-06-01",
		},
		{
			ID:             "dec-executed-1",
			Title:          "Already executed decision",
			Status:         DecisionStatusExecuted,
			Category:       DecisionCategoryBudget,
			SnapshotDigest: state.Digest,
			Summary:        "Should not appear in open priority decisions.",
			Rationale:      "Already completed.",
			Alternatives:   []DecisionAlternative{},
			ApprovedBy:     []string{"alice"},
			DecidedAt:      "2026-06-01",
		},
	} {
		if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
			EffectiveAt: "2026-06-01",
			Payload:     dr,
		}); err != nil {
			t.Fatalf("SaveDecisionRecord(%s): %v", dr.ID, err)
		}
	}

	// Add a large upcoming budget bill in June 2026 to trigger both a 30-day deadline
	// and a cash-calendar OpportunityBrief item so Decisions supplements up to 3.
	if _, err := h.SaveEntry(ctx, Entry{
		ID:        "big-tuition",
		Name:      "Summer Tuition Payment",
		Kind:      Expense,
		Frequency: Monthly,
		StartDate: "2026-06-25",
		Category:  "education",
		Amount:    USDFromCents(2_500_000), // $25,000 > $12,500 cash -> cash_calendar alert
	}, ""); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}

	// Persist two MonthlyClose snapshots (2026-04 and 2026-05)
	bsApr := MonthlyCloseBalanceSheet{
		AsOf:             "2026-04-30",
		Currency:         "USD",
		Complete:         true,
		KnownAssets:      USDFromCents(55_000_000),
		KnownLiabilities: USDFromCents(20_000_000),
		KnownNetWorth:    USDFromCents(35_000_000),
		NetWorth:         KnownBalance(USDFromCents(35_000_000)),
		Cash:             MonthlyCloseBalanceSheetSleeve{KnownTotal: USDFromCents(1_000_000), Total: KnownBalance(USDFromCents(1_000_000)), AccountCount: 1, Complete: true},
		Investments:      MonthlyCloseBalanceSheetSleeve{KnownTotal: USDFromCents(10_000_000), Total: KnownBalance(USDFromCents(10_000_000)), AccountCount: 1, Complete: true},
		Debt:             MonthlyCloseBalanceSheetSleeve{KnownTotal: USDFromCents(20_000_000), Total: KnownBalance(USDFromCents(20_000_000)), AccountCount: 1, Complete: true},
		RealEstate:       MonthlyCloseBalanceSheetSleeve{KnownTotal: USDFromCents(44_000_000), Total: KnownBalance(USDFromCents(44_000_000)), AccountCount: 1, Complete: true},
		OtherAssets:      MonthlyCloseBalanceSheetSleeve{KnownTotal: USDFromCents(0), Total: KnownBalance(USDFromCents(0)), AccountCount: 1, Complete: true},
		Accounts: []MonthlyCloseBalanceSheetAccount{
			{Sleeve: BalanceSheetSleeveCash, Source: "budget-opening", ID: "household-cash", Date: "2026-04-30", Value: KnownBalance(USDFromCents(1_000_000))},
		},
		MissingValuationRefs: []string{},
	}
	bsMay := bsApr
	bsMay.AsOf = "2026-05-31"
	bsMay.KnownAssets = USDFromCents(56_250_000)
	bsMay.KnownNetWorth = USDFromCents(36_250_000)
	bsMay.NetWorth = KnownBalance(USDFromCents(36_250_000))
	bsMay.Cash = MonthlyCloseBalanceSheetSleeve{KnownTotal: USDFromCents(1_250_000), Total: KnownBalance(USDFromCents(1_250_000)), AccountCount: 1, Complete: true}
	bsMay.RealEstate = MonthlyCloseBalanceSheetSleeve{KnownTotal: USDFromCents(45_000_000), Total: KnownBalance(USDFromCents(45_000_000)), AccountCount: 1, Complete: true}
	bsMay.Accounts = []MonthlyCloseBalanceSheetAccount{
		{Sleeve: BalanceSheetSleeveCash, Source: "budget-opening", ID: "household-cash", Date: "2026-05-31", Value: KnownBalance(USDFromCents(1_250_000))},
	}
	seedPersistedMonthlyClose(t, h, "2026-04", bsApr, MonthlyCloseSchemaVersion)
	seedPersistedMonthlyClose(t, h, "2026-05", bsMay, MonthlyCloseSchemaVersion)

	pkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		RealEstateMarketValues: map[string]USD{"home": USDFromCents(45_000_000)},
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket: %v", err)
	}

	// Mandate configured with all 5 canonical rules
	if !pkt.Mandate.Configured {
		t.Fatalf("Mandate.Configured = false, want true")
	}
	if len(pkt.Mandate.Rules) != MandateRuleCount {
		t.Fatalf("len(Mandate.Rules) = %d, want %d", len(pkt.Mandate.Rules), MandateRuleCount)
	}

	// NetWorthBridge used latest two persisted MonthlyClose records (2026-04 -> 2026-05)
	if pkt.NetWorthBridge.FromCloseMonth != "2026-04" || pkt.NetWorthBridge.ToCloseMonth != "2026-05" {
		t.Fatalf("Bridge closes = (%q -> %q), want (2026-04 -> 2026-05)", pkt.NetWorthBridge.FromCloseMonth, pkt.NetWorthBridge.ToCloseMonth)
	}
	if !pkt.NetWorthBridge.ReconciledToCent {
		t.Fatalf("NetWorthBridge must reconcile to the cent")
	}

	// Priority decisions: 2 open DecisionRecords (proposed, approved) + 1 OpportunityBrief supplement = 3
	if len(pkt.PriorityDecisions) != 3 {
		t.Fatalf("len(PriorityDecisions) = %d, want 3 (got %+v)", len(pkt.PriorityDecisions), pkt.PriorityDecisions)
	}
	if pkt.PriorityDecisions[0].Source != SpouseDecisionSourceRecord || pkt.PriorityDecisions[0].ID != "dec-proposed-1" {
		t.Fatalf("PriorityDecisions[0] = %+v, want dec-proposed-1", pkt.PriorityDecisions[0])
	}
	if pkt.PriorityDecisions[1].Source != SpouseDecisionSourceRecord || pkt.PriorityDecisions[1].ID != "dec-approved-1" {
		t.Fatalf("PriorityDecisions[1] = %+v, want dec-approved-1", pkt.PriorityDecisions[1])
	}
	if pkt.PriorityDecisions[2].Source != SpouseDecisionSourceOpportunity {
		t.Fatalf("PriorityDecisions[2].Source = %q, want %q", pkt.PriorityDecisions[2].Source, SpouseDecisionSourceOpportunity)
	}
	for _, d := range pkt.PriorityDecisions {
		if d.ID == "dec-executed-1" {
			t.Fatalf("executed decision must not be included in PriorityDecisions")
		}
	}

	// 30-day Deadlines window [2026-06-15, 2026-07-15] includes big-tuition on 2026-06-25
	if pkt.Deadlines.From != "2026-06-15" || pkt.Deadlines.Through != "2026-07-15" {
		t.Fatalf("Deadlines window = [%s, %s], want [2026-06-15, 2026-07-15]", pkt.Deadlines.From, pkt.Deadlines.Through)
	}
	if pkt.Deadlines.Count < 1 {
		t.Fatalf("Deadlines.Count = %d, want >= 1", pkt.Deadlines.Count)
	}
	foundTuition := false
	for _, dl := range pkt.Deadlines.Highlights {
		if strings.Contains(dl.Title, "Summer Tuition Payment") {
			foundTuition = true
		}
	}
	if !foundTuition {
		t.Fatalf("expected Summer Tuition Payment in 30-day deadline highlights: %+v", pkt.Deadlines.Highlights)
	}

	// Explicit FromDate overrides saved-close mode
	pktExplicitFrom, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		FromDate:               "2026-05-15",
		RealEstateMarketValues: map[string]USD{"home": USDFromCents(45_000_000)},
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(explicit fromDate): %v", err)
	}
	if pktExplicitFrom.NetWorthBridge.FromCloseMonth != "" || pktExplicitFrom.NetWorthBridge.FromDate != "2026-05-15" {
		t.Fatalf("explicit fromDate bridge = (%q, %q -> %q), want date mode 2026-05-15 -> 2026-06-15",
			pktExplicitFrom.NetWorthBridge.FromCloseMonth, pktExplicitFrom.NetWorthBridge.FromDate, pktExplicitFrom.NetWorthBridge.ToDate)
	}
}

func TestSpousePacket_WorkedCase3_SpouseRedactionZeroLeakage(t *testing.T) {
	h := seedSpouseWorkedCase2Household(t)
	ctx := context.Background()
	boolTrue := true

	// Seed Worked Case 3 canary sentinels
	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2025-01-01",
		Payload:     HouseholdEntity{ID: "alice", Kind: HouseholdEntityPerson, DisplayName: "Alice Example"},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	// DocumentRef expiring inside the 30-day window with a local vault URI canary
	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		EffectiveAt: "2025-01-01",
		Payload: DocumentRef{
			ID:            "doc-med-poa",
			Kind:          DocumentKindPOA,
			POAType:       POATypeMedical,
			Title:         "Alice Healthcare Directive",
			URI:           "file:///Users/alice/vault/CANARY_LOCAL_URI.pdf",
			SHA256:        strings.Repeat("a", 64),
			EffectiveDate: "2025-01-01",
			ExpiresOn:     "2026-06-30",
			LinkedRefs:    []AssetRef{"entity:alice"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef: %v", err)
	}
	// Daily bank/card posting with FITID, destination, and swipe payee canaries
	if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
		ID:          "canary-fitid-999",
		Destination: "canary-acct-8842",
		Date:        "2026-06-10",
		Payee:       "CANARY_CARD_SWIPE_PHARMACY",
		Amount:      USDFromCents(-4250),
	}); err != nil {
		t.Fatalf("SaveManualPosting: %v", err)
	}
	// Property utility bill with last4, portalUrl, notes canaries
	if _, err := h.SaveEntry(ctx, Entry{
		ID:        "util-elec",
		Name:      "Home Electric Utility",
		Kind:      Expense,
		Frequency: Monthly,
		StartDate: "2024-01-01",
		Category:  "utilities",
		Amount:    USDFromCents(18_500),
		ObligationMeta: &RecurringObligationMeta{
			LinkedPropertyID:   "home",
			Provider:           "Metro Electric",
			AccountNumberLast4: "7391",
			Autopay:            &boolTrue,
			PaymentMethodRef:   "account:acct-checking",
			PortalURL:          "https://CANARY-UTIL.example/pay",
			Notes:              "CANARY_BILL_NOTE",
		},
	}, ""); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}
	// Insurance policy with policyNumber canary
	if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
		EffectiveAt: "2025-01-01",
		Payload: InsurancePolicy{
			ID:              "pol-life",
			Kind:            InsurancePolicyTermLife,
			Carrier:         "Acme Life",
			PolicyNumber:    "CANARY_POL_44210",
			InsuredEntityID: "alice",
			OwnerEntityID:   "alice",
			CoverageAmount:  USDFromCents(100_000_000),
			Deductible:      USDFromCents(0),
			AnnualPremium:   USDFromCents(120_000),
			RenewalDate:     "2026-07-01",
			TermEndDate:     "2035-07-01",
			Beneficiaries:   &PolicyBeneficiaries{Primary: []PolicyBeneficiaryShare{{EntityID: "alice", Bps: 10000}}},
		},
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}
	// Advisor contact with private notes canary
	if _, err := h.SaveAdvisorContact(ctx, SaveAdvisorContactRequest{
		EffectiveAt: "2025-01-01",
		Payload: AdvisorContact{
			ID:         "adv-cpa",
			Role:       AdvisorRoleCPA,
			Name:       "Pat CPA",
			Firm:       "Pat Tax LLP",
			Email:      "pat@example.test",
			Notes:      "CANARY_ADVISOR_PRIVATE_NOTE",
			LinkedRefs: []AssetRef{"entity:alice"},
		},
	}); err != nil {
		t.Fatalf("SaveAdvisorContact: %v", err)
	}
	// OtherAsset with custodyNote canary
	usdZero := USDFromCents(0)
	if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
		EffectiveAt: "2025-01-01",
		Payload: OtherAsset{
			ID:           "safe-box",
			Kind:         OtherAssetCollectible,
			Name:         "Family Keepsakes",
			ValuationUSD: &usdZero,
			ValuedAsOf:   "2026-05-01",
			CustodyNote:  "CANARY_CUSTODY_SAFE_LOCATION",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}

	pkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		RealEstateMarketValues: map[string]USD{"home": USDFromCents(45_000_000)},
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(redaction): %v", err)
	}

	raw, err := json.Marshal(pkt)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	payload := string(raw)

	forbidden := []string{
		"CANARY_LOCAL_URI",
		"file:///Users/",
		"canary-fitid-999",
		"CANARY_FITID_999",
		"canary-acct-8842",
		"CANARY_ACCT_8842",
		"CANARY_CARD_SWIPE_PHARMACY",
		"CANARY-UTIL",
		"CANARY_BILL_NOTE",
		"7391",
		"CANARY_POL_44210",
		"CANARY_ADVISOR_PRIVATE_NOTE",
		"CANARY_CUSTODY_SAFE_LOCATION",
	}
	for _, needle := range forbidden {
		if strings.Contains(payload, needle) {
			t.Errorf("SpousePacket JSON leaked forbidden canary %q", needle)
		}
	}

	if pkt.ScopeMeta.ViewScope != ViewScopeSpouse {
		t.Fatalf("ScopeMeta.ViewScope = %q, want %q", pkt.ScopeMeta.ViewScope, ViewScopeSpouse)
	}
	if !slices.Contains(pkt.ScopeMeta.PolicyOmittedDomains, "bank-register") || !slices.Contains(pkt.ScopeMeta.PolicyOmittedDomains, "document-uri") {
		t.Fatalf("PolicyOmittedDomains = %v, want bank-register and document-uri", pkt.ScopeMeta.PolicyOmittedDomains)
	}

	// Negative control without opening cash: raw bank-register destination ID must still never leak.
	hNoOpening, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore(no-opening): %v", err)
	}
	if _, err := hNoOpening.SaveManualPosting(ctx, ManualPostingRequest{
		ID:          "canary-fitid-999",
		Destination: "canary-acct-8842",
		Date:        "2026-06-10",
		Payee:       "CANARY_CARD_SWIPE_PHARMACY",
		Amount:      USDFromCents(-4250),
	}); err != nil {
		t.Fatalf("SaveManualPosting(no-opening): %v", err)
	}
	pktNoOpening, err := hNoOpening.BuildSpousePacket(ctx, SpousePacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildSpousePacket(no-opening): %v", err)
	}
	rawNoOpening, err := json.Marshal(pktNoOpening)
	if err != nil {
		t.Fatalf("json.Marshal(no-opening): %v", err)
	}
	for _, needle := range []string{"canary-acct-8842", "canary-fitid-999", "CANARY_CARD_SWIPE_PHARMACY"} {
		if strings.Contains(string(rawNoOpening), needle) {
			t.Errorf("SpousePacket(no-opening) leaked raw bank-register canary %q", needle)
		}
	}
}

func TestSpousePacket_AllSixScopesAndZeroExistenceOracle(t *testing.T) {
	h := seedSpouseWorkedCase2Household(t)
	ctx := context.Background()

	// Seed entity, non-insurable OtherAsset, expiring estate trust doc, and expiring 1040 tax doc.
	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2025-01-01",
		Payload:     HouseholdEntity{ID: "alice", Kind: HouseholdEntityPerson, DisplayName: "Alice Example"},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	privateVal := USDFromCents(5_000_000)
	if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
		EffectiveAt: "2025-01-01",
		Payload: OtherAsset{
			ID:           "private-llc-equity",
			Kind:         OtherAssetPrivateBusiness,
			Name:         "CANARY_PRIVATE_EQUITY_STAKE",
			ValuationUSD: &privateVal,
			ValuedAsOf:   "2026-05-01",
			CustodyNote:  "CANARY_CUSTODY_VAULT",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset(private equity): %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		EffectiveAt: "2025-01-01",
		Payload: DocumentRef{
			ID:            "doc-trust-expiring",
			Kind:          DocumentKindTrust,
			Title:         "Alice Trust Restatement",
			URI:           "file:///Users/alice/vault/CANARY_TRUST_URI.pdf",
			SHA256:        strings.Repeat("c", 64),
			EffectiveDate: "2025-01-01",
			ExpiresOn:     "2026-06-28",
			LinkedRefs:    []AssetRef{"entity:alice"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(trust): %v", err)
	}

	// Capture estate_attorney baseline BEFORE adding a 1040 tax return expiring inside 30 days.
	eaBefore, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              ViewScopeEstateAttorney,
		RealEstateMarketValues: map[string]USD{"home": USDFromCents(45_000_000)},
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(estate_attorney before): %v", err)
	}
	rawEABefore, err := json.Marshal(eaBefore)
	if err != nil {
		t.Fatalf("json.Marshal(eaBefore): %v", err)
	}

	// Add an expiring 1040 tax document (forbidden under estate_attorney) + persisted closes.
	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		EffectiveAt: "2025-01-01",
		Payload: DocumentRef{
			ID:            "doc-1040-canary",
			Kind:          DocumentKind1040,
			Title:         "CANARY_1040_TAX_RETURN",
			URI:           "file:///Users/alice/vault/CANARY_1040_URI.pdf",
			SHA256:        strings.Repeat("d", 64),
			EffectiveDate: "2025-01-01",
			ExpiresOn:     "2026-06-29",
			TaxYear:       2025,
			LinkedRefs:    []AssetRef{"entity:alice"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(1040): %v", err)
	}

	eaAfter, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              ViewScopeEstateAttorney,
		RealEstateMarketValues: map[string]USD{"home": USDFromCents(45_000_000)},
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(estate_attorney after): %v", err)
	}
	rawEAAfter, err := json.Marshal(eaAfter)
	if err != nil {
		t.Fatalf("json.Marshal(eaAfter): %v", err)
	}
	if string(rawEABefore) != string(rawEAAfter) {
		t.Fatalf("estate_attorney zero-existence-oracle violated after adding forbidden 1040 doc")
	}
	if strings.Contains(string(rawEAAfter), "CANARY_1040_TAX_RETURN") || strings.Contains(string(rawEAAfter), "CANARY_TRUST_URI") {
		t.Fatalf("estate_attorney leaked forbidden 1040 doc or local URI")
	}
	if !strings.Contains(string(rawEAAfter), "Alice Trust Restatement") {
		t.Fatalf("estate_attorney should retain allowed expiring trust document")
	}

	// Insurance broker scope must omit investment accounts, lender loans, non-insurable other assets,
	// and never fabricate $0.00 NetWorth or Complete=true.
	ibPkt, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              ViewScopeInsuranceBroker,
		RealEstateMarketValues: map[string]USD{"home": USDFromCents(45_000_000)},
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(insurance_broker): %v", err)
	}
	if ibPkt.Completeness.Complete || ibPkt.BalanceSheet.Complete {
		t.Fatalf("insurance_broker must not mark redacted aggregate balance sheet complete=true")
	}
	if _, known := ibPkt.BalanceSheet.NetWorth.Value(); known {
		t.Fatalf("insurance_broker NetWorth must be Unavailable, got %v", ibPkt.BalanceSheet.NetWorth)
	}
	if _, known := ibPkt.BalanceSheet.Investments.Total.Value(); known {
		t.Fatalf("insurance_broker omitted Investments sleeve must be Unavailable, not $0.00")
	}
	if _, known := ibPkt.BalanceSheet.Debt.Total.Value(); known {
		t.Fatalf("insurance_broker omitted Debt sleeve must be Unavailable, not $0.00")
	}
	if !ibPkt.NetWorthBridge.ReconciledToCent {
		t.Fatalf("insurance_broker bridge must preserve ReconciledToCent=true")
	}
	rawIB, err := json.Marshal(ibPkt)
	if err != nil {
		t.Fatalf("json.Marshal(ibPkt): %v", err)
	}
	for _, needle := range []string{"acct-brokerage", "Joint Taxable Brokerage", "home-mortgage", "CANARY_PRIVATE_EQUITY_STAKE", "CANARY_1040_TAX_RETURN", "CANARY_CUSTODY_VAULT"} {
		if strings.Contains(string(rawIB), needle) {
			t.Errorf("insurance_broker SpousePacket leaked forbidden sentinel %q", needle)
		}
	}
	if !strings.Contains(string(rawIB), "Primary Residence") || !strings.Contains(string(rawIB), "Family Sedan") {
		t.Errorf("insurance_broker SpousePacket should retain insurable property and vehicle")
	}
}
