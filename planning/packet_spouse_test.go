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

func assertSpousePacketRoundTrip(t *testing.T, label string, pkt SpousePacket) []byte {
	t.Helper()
	raw, err := json.Marshal(pkt)
	if err != nil {
		t.Fatalf("%s: json.Marshal: %v", label, err)
	}
	var decoded SpousePacket
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("%s: json.Unmarshal round-trip failed: %v\npayload=%s", label, err, string(raw))
	}
	raw2, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("%s: json.Marshal(decoded): %v", label, err)
	}
	if string(raw) != string(raw2) {
		t.Fatalf("%s: JSON round-trip drifted:\nbefore=%s\nafter =%s", label, string(raw), string(raw2))
	}
	return raw
}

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
	return seedSpouseWorkedCase2HouseholdWithMortgage(t, 20_000_000, nil)
}

func seedSpouseWorkedCase2HouseholdWithMortgage(t *testing.T, mortgagePrincipalCents int64, openingEscrow *USD) *Household {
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

	// Mortgage: secured by primary residence "home"
	apr := 0.06
	term := 360
	pi := USDFromCents(119_910)
	if _, err := h.SaveLenderLoan(ctx, LenderLoan{
		ID:                 "home-mortgage",
		Date:               "2020-05-01",
		Principal:          USDFromCents(mortgagePrincipalCents),
		OpeningEscrow:      openingEscrow,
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
			LenderLoanID:              "home-mortgage",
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
	knw2A, knw2AKnown := pkt2A.BalanceSheet.KnownNetWorth.Value()
	if !knw2AKnown || knw2A.Cents() != -8_750_000 {
		t.Fatalf("Case 2A: KnownNetWorth = (%s, %t), want (-$87,500.00, true)", knw2A, knw2AKnown)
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
	if !pkt2A.NetWorthBridge.Available || pkt2A.NetWorthBridge.Result == nil || !pkt2A.NetWorthBridge.Result.ReconciledToCent {
		t.Fatalf("Case 2A: NetWorthBridge must be available and reconcile to the cent")
	}
	assertSpousePacketRoundTrip(t, "Case 2A", pkt2A)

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

	// Verify exact-cent parity with canonical NetWorthBridge without backdating
	// the June 15 real-estate valuation onto May 31:
	// - OpeningNetWorth MUST remain Unknown (no May 31 home mark exists).
	// - MissingInputs MUST carry canonical "missing-real-estate-valuation:property:home".
	// - ClosingNetWorth MUST remain Known $362,500.00.
	canonicalBridge, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromDate:                 "2026-05-31",
		ToDate:                   "2026-06-15",
		ToRealEstateMarketValues: marketVals,
	})
	if err != nil {
		t.Fatalf("canonical NetWorthBridge: %v", err)
	}
	if !pkt2B.NetWorthBridge.Available || pkt2B.NetWorthBridge.Result == nil {
		t.Fatalf("Case 2B: NetWorthBridge must be available")
	}
	br2B := pkt2B.NetWorthBridge.Result
	if !br2B.ReconciledToCent {
		t.Fatalf("Case 2B: NetWorthBridge.ReconciledToCent = false, want true")
	}
	if _, openKnown := br2B.OpeningNetWorth.Value(); openKnown {
		t.Fatalf("Case 2B: NetWorthBridge.OpeningNetWorth must stay Unavailable without an opening home mark, got %v", br2B.OpeningNetWorth)
	}
	if br2B.KnownOpeningNetWorth.Cents() != canonicalBridge.KnownOpeningNetWorth.Cents() {
		t.Fatalf("Case 2B: KnownOpeningNetWorth = %s, want canonical %s", br2B.KnownOpeningNetWorth, canonicalBridge.KnownOpeningNetWorth)
	}
	if !slices.Contains(br2B.MissingInputs, "missing-real-estate-valuation:property:home") {
		t.Fatalf("Case 2B: NetWorthBridge.MissingInputs = %v, want canonical missing-real-estate-valuation:property:home", br2B.MissingInputs)
	}
	if !slices.Equal(br2B.MissingInputs, canonicalBridge.MissingInputs) {
		t.Fatalf("Case 2B: bridge MissingInputs = %v, want canonical %v", br2B.MissingInputs, canonicalBridge.MissingInputs)
	}
	bridgeClose, bridgeCloseKnown := br2B.ClosingNetWorth.Value()
	if !bridgeCloseKnown || bridgeClose.Cents() != wantNetWorthCents {
		t.Fatalf("Case 2B: NetWorthBridge.ClosingNetWorth = (%s, %t), want ($362,500.00, true)", bridgeClose, bridgeCloseKnown)
	}
	if br2B.KnownClosingNetWorth.Cents() != wantNetWorthCents {
		t.Fatalf("Case 2B: NetWorthBridge.KnownClosingNetWorth = %s, want $362,500.00", br2B.KnownClosingNetWorth)
	}

	// Vehicle MUST stay fixed at Known=true / $0.00
	other2B, other2BKnown := pkt2B.BalanceSheet.OtherAssets.Total.Value()
	if !other2BKnown || other2B.Cents() != 0 {
		t.Fatalf("Case 2B: vehicle sleeve drifted: (%s, %t), want ($0.00, true)", other2B, other2BKnown)
	}
	assertSpousePacketRoundTrip(t, "Case 2B", pkt2B)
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
	if !pkt.NetWorthBridge.Available || pkt.NetWorthBridge.Result == nil || !pkt.NetWorthBridge.Result.ReconciledToCent {
		t.Fatalf("empty household: NetWorthBridge must be available and reconcile to the cent")
	}
	if pkt.PriorityDecisions == nil {
		t.Fatalf("empty household: PriorityDecisions should be non-nil")
	}
	if pkt.Deadlines.Highlights == nil {
		t.Fatalf("empty household: Deadlines.Highlights should be non-nil")
	}
	assertSpousePacketRoundTrip(t, "empty", pkt)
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
	if !pkt.NetWorthBridge.Available || pkt.NetWorthBridge.Result == nil {
		t.Fatalf("NetWorthBridge must be available")
	}
	if pkt.NetWorthBridge.Result.FromCloseMonth != "2026-04" || pkt.NetWorthBridge.Result.ToCloseMonth != "2026-05" {
		t.Fatalf("Bridge closes = (%q -> %q), want (2026-04 -> 2026-05)", pkt.NetWorthBridge.Result.FromCloseMonth, pkt.NetWorthBridge.Result.ToCloseMonth)
	}
	if !pkt.NetWorthBridge.Result.ReconciledToCent {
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
	assertSpousePacketRoundTrip(t, "saved-closes", pkt)

	// Explicit FromDate overrides saved-close mode
	pktExplicitFrom, err := h.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		FromDate:               "2026-05-15",
		RealEstateMarketValues: map[string]USD{"home": USDFromCents(45_000_000)},
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(explicit fromDate): %v", err)
	}
	if !pktExplicitFrom.NetWorthBridge.Available || pktExplicitFrom.NetWorthBridge.Result == nil {
		t.Fatalf("explicit fromDate bridge must be available")
	}
	if pktExplicitFrom.NetWorthBridge.Result.FromCloseMonth != "" || pktExplicitFrom.NetWorthBridge.Result.FromDate != "2026-05-15" {
		t.Fatalf("explicit fromDate bridge = (%q, %q -> %q), want date mode 2026-05-15 -> 2026-06-15",
			pktExplicitFrom.NetWorthBridge.Result.FromCloseMonth, pktExplicitFrom.NetWorthBridge.Result.FromDate, pktExplicitFrom.NetWorthBridge.Result.ToDate)
	}
	if _, openKnown := pktExplicitFrom.NetWorthBridge.Result.OpeningNetWorth.Value(); openKnown {
		t.Fatalf("explicit fromDate bridge must not backdate June 15 home valuation onto 2026-05-15")
	}
	assertSpousePacketRoundTrip(t, "explicit-fromDate", pktExplicitFrom)
}

func TestSpousePacket_HistoricalAccountRenameUsesAsOfName(t *testing.T) {
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	ctx := context.Background()

	savedJune, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "acct-renamed",
			Name:        "June Original Brokerage",
			Owners:      []string{"Alice"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     KnownBalance(USDFromCents(10_000_000)),
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(June): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "acct-renamed",
			Name:        "July Future Renamed Brokerage",
			Owners:      []string{"Alice"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-07-01",
			Balance:     KnownBalance(USDFromCents(12_500_000)),
		},
		Revision: savedJune.Revision,
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(July): %v", err)
	}

	pktJune, err := h.BuildSpousePacket(ctx, SpousePacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildSpousePacket(June): %v", err)
	}
	rawJune := assertSpousePacketRoundTrip(t, "historical-june", pktJune)
	if strings.Contains(string(rawJune), "July Future Renamed Brokerage") {
		t.Fatalf("June 15 historical packet leaked future July 1 account rename")
	}
	foundJune := false
	for _, it := range pktJune.BalanceSheet.Items {
		if it.Source == "invest" && it.ID == "acct-renamed" {
			foundJune = true
			if it.Label != "June Original Brokerage" {
				t.Fatalf("June 15 account label = %q, want %q", it.Label, "June Original Brokerage")
			}
			v, ok := it.Value.Value()
			if !ok || v.Cents() != 10_000_000 {
				t.Fatalf("June 15 account balance = (%s, %t), want ($100,000.00, true)", v, ok)
			}
		}
	}
	if !foundJune {
		t.Fatalf("expected acct-renamed in June 15 balance sheet items")
	}

	pktJuly, err := h.BuildSpousePacket(ctx, SpousePacketRequest{AsOf: "2026-07-15"})
	if err != nil {
		t.Fatalf("BuildSpousePacket(July): %v", err)
	}
	foundJuly := false
	for _, it := range pktJuly.BalanceSheet.Items {
		if it.Source == "invest" && it.ID == "acct-renamed" {
			foundJuly = true
			if it.Label != "July Future Renamed Brokerage" {
				t.Fatalf("July 15 account label = %q, want %q", it.Label, "July Future Renamed Brokerage")
			}
		}
	}
	if !foundJuly {
		t.Fatalf("expected acct-renamed in July 15 balance sheet items")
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

	raw := assertSpousePacketRoundTrip(t, "Case 3 spouse", pkt)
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

	// Negative control without opening cash AND with a configured HouseholdMandate
	// (including non-zero umbrella ratio so both cash_reserve and umbrella_coverage
	// evaluate against the unvalued deposit register): raw bank-register destination ID
	// must NEVER leak in balance sheet, bridge, or mandate rule messages/diagnostics.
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
	if _, err := hNoOpening.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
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
			MinUmbrellaCoverageRatioBps: 10000,
			AlertMaterialityUSD:         USDFromCents(50_000),
			TaxPriorityOrder:            []string{"401k_match"},
			FamilyPriorities:            []string{"Protect liquidity"},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate(no-opening): %v", err)
	}

	pktNoOpening, err := hNoOpening.BuildSpousePacket(ctx, SpousePacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildSpousePacket(no-opening): %v", err)
	}
	if !pktNoOpening.Mandate.Configured {
		t.Fatalf("expected configured mandate in no-opening negative control")
	}
	var sawCashRule, sawUmbrellaRule bool
	for _, rule := range pktNoOpening.Mandate.Rules {
		if rule.RuleID == MandateRuleCashReserve {
			sawCashRule = true
			if rule.Status != MandateStatusIncomplete {
				t.Fatalf("cash_reserve status = %q, want incomplete", rule.Status)
			}
			if !strings.Contains(rule.Message, "deposit cash valuation unavailable") {
				t.Fatalf("cash_reserve message = %q, want scope-safe missing-cash reason", rule.Message)
			}
		}
		if rule.RuleID == MandateRuleUmbrellaCoverage {
			sawUmbrellaRule = true
			if rule.Status != MandateStatusIncomplete {
				t.Fatalf("umbrella_coverage status = %q, want incomplete", rule.Status)
			}
		}
	}
	if !sawCashRule || !sawUmbrellaRule {
		t.Fatalf("expected cash_reserve (%t) and umbrella_coverage (%t) rules", sawCashRule, sawUmbrellaRule)
	}
	rawNoOpening := assertSpousePacketRoundTrip(t, "no-opening-mandate-spouse", pktNoOpening)
	for _, needle := range []string{"canary-acct-8842", "canary-fitid-999", "CANARY_CARD_SWIPE_PHARMACY"} {
		if strings.Contains(string(rawNoOpening), needle) {
			t.Errorf("SpousePacket(no-opening+mandate) leaked raw bank-register canary %q in %s", needle, string(rawNoOpening))
		}
	}
}

func seedFullSixScopeMatrixHousehold(t *testing.T, mortgagePrincipalCents int64, openingEscrow *USD, includeExtraTaxDoc bool) *Household {
	t.Helper()
	h := seedSpouseWorkedCase2HouseholdWithMortgage(t, mortgagePrincipalCents, openingEscrow)
	ctx := context.Background()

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
	if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
		EffectiveAt: "2025-01-01",
		Payload: InsurancePolicy{
			ID:              "pol-home",
			Kind:            InsurancePolicyTermLife,
			Carrier:         "SafeHome Insurance",
			PolicyNumber:    "CANARY_POL_NUM_99",
			InsuredEntityID: "alice",
			OwnerEntityID:   "alice",
			LinkedAssetRef:  "property:home",
			CoverageAmount:  USDFromCents(50_000_000),
			Deductible:      USDFromCents(250_000),
			AnnualPremium:   USDFromCents(240_000),
			RenewalDate:     "2026-07-02",
			TermEndDate:     "2035-07-02",
			Beneficiaries:   &PolicyBeneficiaries{Primary: []PolicyBeneficiaryShare{{EntityID: "alice", Bps: 10000}}},
		},
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}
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
			TaxPriorityOrder:            []string{"401k_match", "hsa"},
			FamilyPriorities:            []string{"Keep estate documents current"},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}
	state, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	for _, dr := range []DecisionRecord{
		{
			ID:             "dec-estate",
			Title:          "Update trust funding schedule",
			Status:         DecisionStatusProposed,
			Category:       DecisionCategoryEstate,
			SnapshotDigest: state.Digest,
			Summary:        "Retitle brokerage into revocable trust.",
			Rationale:      "CANARY_DECISION_RATIONALE_ESTATE",
			Alternatives:   []DecisionAlternative{},
			ApprovedBy:     []string{},
		},
		{
			ID:             "dec-tax",
			Title:          "Review Q2 estimated tax payment",
			Status:         DecisionStatusProposed,
			Category:       DecisionCategoryTax,
			SnapshotDigest: state.Digest,
			Summary:        "Verify safe-harbor withholding.",
			Rationale:      "CANARY_DECISION_RATIONALE_TAX",
			Alternatives:   []DecisionAlternative{},
			ApprovedBy:     []string{},
		},
		{
			ID:             "dec-ins",
			Title:          "Increase homeowners coverage",
			Status:         DecisionStatusProposed,
			Category:       DecisionCategoryInsurance,
			SnapshotDigest: state.Digest,
			Summary:        "Adjust replacement cost endorsement.",
			Rationale:      "CANARY_DECISION_RATIONALE_INS",
			Alternatives:   []DecisionAlternative{},
			ApprovedBy:     []string{},
		},
	} {
		if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
			EffectiveAt: "2026-06-01",
			Payload:     dr,
		}); err != nil {
			t.Fatalf("SaveDecisionRecord(%s): %v", dr.ID, err)
		}
	}

	if includeExtraTaxDoc {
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
	}

	return h
}

func TestSpousePacket_AllSixScopesAndZeroExistenceOracle(t *testing.T) {
	ctx := context.Background()
	marketVals := map[string]USD{"home": USDFromCents(45_000_000)}

	// 1. Exercise ALL SIX canonical scopes in the public round-trip and projection matrix.
	hMatrix := seedFullSixScopeMatrixHousehold(t, 20_000_000, nil, true)
	for _, scope := range AllViewScopes() {
		t.Run("scope="+string(scope), func(t *testing.T) {
			pkt, err := hMatrix.BuildSpousePacket(ctx, SpousePacketRequest{
				AsOf:                   "2026-06-15",
				ViewScope:              scope,
				RealEstateMarketValues: marketVals,
			})
			if err != nil {
				t.Fatalf("BuildSpousePacket(%s): %v", scope, err)
			}
			if pkt.ScopeMeta.ViewScope != scope {
				t.Fatalf("ScopeMeta.ViewScope = %q, want %q", pkt.ScopeMeta.ViewScope, scope)
			}
			if err := pkt.ScopeMeta.Validate(); err != nil {
				t.Fatalf("ScopeMeta.Validate(%s): %v", scope, err)
			}
			raw := assertSpousePacketRoundTrip(t, string(scope), pkt)
			payload := string(raw)

			// Local URIs and private notes/policy numbers never appear in SpousePacket.
			for _, alwaysForbidden := range []string{"CANARY_TRUST_URI", "CANARY_1040_URI", "CANARY_POL_NUM_99", "CANARY_CUSTODY_VAULT"} {
				if strings.Contains(payload, alwaysForbidden) {
					t.Errorf("scope %s leaked %q", scope, alwaysForbidden)
				}
			}

			switch scope {
			case ViewScopeFull, ViewScopeSpouse:
				if !pkt.Completeness.Complete || !pkt.BalanceSheet.Complete {
					t.Fatalf("scope %s expected complete balance sheet", scope)
				}
				if !pkt.NetWorthBridge.Available || pkt.NetWorthBridge.Result == nil || !pkt.NetWorthBridge.Result.ReconciledToCent {
					t.Fatalf("scope %s expected available reconciled bridge", scope)
				}
				if !pkt.Mandate.Configured || len(pkt.Mandate.Rules) != MandateRuleCount {
					t.Fatalf("scope %s expected configured 5-rule mandate", scope)
				}
			case ViewScopeExecutor:
				if !pkt.BalanceSheet.Complete {
					t.Fatalf("executor expected complete balance sheet")
				}
				if !pkt.NetWorthBridge.Available || pkt.NetWorthBridge.Result == nil || pkt.NetWorthBridge.Result.FromCloseMonth != "" {
					t.Fatalf("executor expected date-mode reconciled bridge")
				}
				if !pkt.Mandate.PolicyOmitted || pkt.Mandate.Status != SpouseMandateStatusPolicyOmitted {
					t.Fatalf("executor expected policy-omitted mandate, got %+v", pkt.Mandate)
				}
				if strings.Contains(payload, "dec-tax") {
					t.Fatalf("executor must not surface tax decision record")
				}
			case ViewScopeCPA:
				if !pkt.BalanceSheet.Complete {
					t.Fatalf("cpa expected complete balance sheet")
				}
				if !pkt.NetWorthBridge.Available || pkt.NetWorthBridge.Result == nil || !pkt.NetWorthBridge.Result.ReconciledToCent {
					t.Fatalf("cpa expected available reconciled bridge")
				}
				if !pkt.Mandate.PolicyOmitted || pkt.Mandate.Status != SpouseMandateStatusPolicyOmitted {
					t.Fatalf("cpa expected policy-omitted mandate")
				}
				if strings.Contains(payload, "CANARY_DECISION_RATIONALE") || strings.Contains(payload, "dec-estate") || strings.Contains(payload, "dec-ins") {
					t.Fatalf("cpa leaked decision rationale or non-tax decision")
				}
			case ViewScopeEstateAttorney:
				if pkt.Completeness.Complete || pkt.BalanceSheet.Complete {
					t.Fatalf("estate_attorney must not mark aggregate balance sheet complete=true")
				}
				if !pkt.BalanceSheet.Cash.PolicyOmitted || !pkt.BalanceSheet.Debt.PolicyOmitted {
					t.Fatalf("estate_attorney must mark Cash and Debt sleeves policyOmitted=true")
				}
				if _, ok := pkt.BalanceSheet.NetWorth.Value(); ok {
					t.Fatalf("estate_attorney NetWorth must be Unavailable")
				}
				if _, ok := pkt.BalanceSheet.KnownLiabilities.Value(); ok {
					t.Fatalf("estate_attorney KnownLiabilities must be Unavailable")
				}
				if pkt.NetWorthBridge.Available || !pkt.NetWorthBridge.PolicyOmitted || pkt.NetWorthBridge.Result != nil {
					t.Fatalf("estate_attorney bridge must be policy-omitted with nil Result, got %+v", pkt.NetWorthBridge)
				}
				if !pkt.Mandate.PolicyOmitted {
					t.Fatalf("estate_attorney mandate must be policy-omitted")
				}
				// Verify mortgage identity & secured property ONLY (zero principal/native amount).
				var foundLoan bool
				for _, it := range pkt.BalanceSheet.Items {
					if it.Source == "lender-loan" && it.ID == "home-mortgage" {
						foundLoan = true
						if it.SecuredPropertyID != "home" {
							t.Fatalf("estate_attorney home-mortgage SecuredPropertyID = %q, want home", it.SecuredPropertyID)
						}
						if it.Native != nil {
							t.Fatalf("estate_attorney home-mortgage Native must be nil, got %+v", it.Native)
						}
						if _, ok := it.Value.Value(); ok {
							t.Fatalf("estate_attorney home-mortgage Value must be Unavailable, got %v", it.Value)
						}
						if it.MissingReason != spousePolicyOmittedReason {
							t.Fatalf("estate_attorney home-mortgage MissingReason = %q, want %q", it.MissingReason, spousePolicyOmittedReason)
						}
					}
				}
				if !foundLoan {
					t.Fatalf("estate_attorney expected home-mortgage identity row")
				}
				for _, needle := range []string{"200000.00", "CANARY_1040_TAX_RETURN", "CANARY_DECISION_RATIONALE", "dec-tax", "dec-ins"} {
					if strings.Contains(payload, needle) {
						t.Errorf("estate_attorney leaked forbidden token %q", needle)
					}
				}
				if !strings.Contains(payload, "Alice Trust Restatement") {
					t.Errorf("estate_attorney should retain allowed expiring trust document")
				}
			case ViewScopeInsuranceBroker:
				if pkt.Completeness.Complete || pkt.BalanceSheet.Complete {
					t.Fatalf("insurance_broker must not mark aggregate balance sheet complete=true")
				}
				if !pkt.BalanceSheet.Cash.PolicyOmitted || !pkt.BalanceSheet.Investments.PolicyOmitted || !pkt.BalanceSheet.Debt.PolicyOmitted {
					t.Fatalf("insurance_broker must mark Cash, Investments, Debt sleeves policyOmitted=true")
				}
				if _, ok := pkt.BalanceSheet.NetWorth.Value(); ok {
					t.Fatalf("insurance_broker NetWorth must be Unavailable")
				}
				if _, ok := pkt.BalanceSheet.KnownAssets.Value(); ok {
					t.Fatalf("insurance_broker KnownAssets must be Unavailable")
				}
				if _, ok := pkt.BalanceSheet.KnownLiabilities.Value(); ok {
					t.Fatalf("insurance_broker KnownLiabilities must be Unavailable")
				}
				if pkt.NetWorthBridge.Available || !pkt.NetWorthBridge.PolicyOmitted || pkt.NetWorthBridge.Result != nil {
					t.Fatalf("insurance_broker bridge must be policy-omitted with nil Result, got %+v", pkt.NetWorthBridge)
				}
				if !pkt.Mandate.PolicyOmitted {
					t.Fatalf("insurance_broker mandate must be policy-omitted")
				}
				for _, needle := range []string{
					"acct-brokerage",
					"Joint Taxable Brokerage",
					"home-mortgage",
					"200000.00",
					"CANARY_PRIVATE_EQUITY_STAKE",
					"CANARY_1040_TAX_RETURN",
					"CANARY_DECISION_RATIONALE",
					"dec-estate",
					"dec-tax",
				} {
					if strings.Contains(payload, needle) {
						t.Errorf("insurance_broker leaked forbidden sentinel %q", needle)
					}
				}
				if !strings.Contains(payload, "Primary Residence") || !strings.Contains(payload, "Family Sedan") {
					t.Errorf("insurance_broker should retain insurable property and vehicle")
				}
			}
		})
	}

	// 2. Estate-attorney mortgage principal & escrow invariance:
	// Changing mortgage principal from $200,000.00 to $750,000.00 AND adding
	// opening escrow + a loan payment bank posting MUST produce byte-identical
	// estate_attorney JSON so restricted principal cannot be recovered from any row,
	// total, or bridge.
	hEstateA := seedFullSixScopeMatrixHousehold(t, 20_000_000, nil, false)
	escrowAmt := USDFromCents(450_000)
	hEstateB := seedFullSixScopeMatrixHousehold(t, 75_000_000, &escrowAmt, false)
	postedLoanPay, err := hEstateB.SaveManualPosting(ctx, ManualPostingRequest{
		ID:          "loan-pay-fitid-1",
		Destination: "checking-canary",
		Date:        "2026-06-05",
		Payee:       "Mortgage Servicer",
		Amount:      USDFromCents(-275_000),
	})
	if err != nil {
		t.Fatalf("SaveManualPosting(loan payment): %v", err)
	}
	escrowPay := USDFromCents(25_000)
	if _, err := hEstateB.RecordLoanPayment(ctx, RecordLoanPaymentRequest{
		LoanID:      "home-mortgage",
		Destination: "checking-canary",
		FITID:       postedLoanPay.FITID,
		Revision:    postedLoanPay.Revision,
		Principal:   USDFromCents(150_000),
		Interest:    USDFromCents(100_000),
		Escrow:      &escrowPay,
	}); err != nil {
		t.Fatalf("RecordLoanPayment: %v", err)
	}
	eaA, err := hEstateA.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              ViewScopeEstateAttorney,
		RealEstateMarketValues: marketVals,
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(estate A): %v", err)
	}
	eaB, err := hEstateB.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              ViewScopeEstateAttorney,
		RealEstateMarketValues: marketVals,
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(estate B): %v", err)
	}
	rawEstateA := assertSpousePacketRoundTrip(t, "estate-principal-A", eaA)
	rawEstateB := assertSpousePacketRoundTrip(t, "estate-principal-B", eaB)
	if string(rawEstateA) != string(rawEstateB) {
		t.Fatalf("estate_attorney packet changed when mortgage principal/escrow/payment changed:\nA=%s\nB=%s", string(rawEstateA), string(rawEstateB))
	}

	// 3. Estate-attorney zero-existence-oracle when adding a forbidden 1040 tax doc.
	hEstateWith1040 := seedFullSixScopeMatrixHousehold(t, 20_000_000, nil, true)
	eaWith1040, err := hEstateWith1040.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              ViewScopeEstateAttorney,
		RealEstateMarketValues: marketVals,
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(estate with 1040): %v", err)
	}
	rawEstateWith1040 := assertSpousePacketRoundTrip(t, "estate-with-1040", eaWith1040)
	if string(rawEstateA) != string(rawEstateWith1040) {
		t.Fatalf("estate_attorney zero-existence-oracle violated after adding forbidden 1040 doc")
	}

	// 4. Insurance-broker zero-existence-oracle equality:
	// An empty household and a household containing ONLY broker-excluded records
	// (investment account, mortgage, cash, bank posting, private business, mandate,
	// 1040 doc, estate decision) MUST produce byte-identical serialized JSON
	// packets (both emitting no-observed-accounts).
	hEmpty, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore(empty): %v", err)
	}
	hExcludedOnly, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore(excluded-only): %v", err)
	}
	if _, err := hExcludedOnly.SetOpeningCash(ctx, "2026-05-01", USDFromCents(5_000_000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := hExcludedOnly.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "acct-secret-brokerage",
			Name:        "Secret Brokerage",
			Owners:      []string{"Alice"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     KnownBalance(USDFromCents(50_000_000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	if _, err := hExcludedOnly.SaveLenderLoan(ctx, LenderLoan{
		ID:        "secret-loan",
		Date:      "2025-01-01",
		Principal: USDFromCents(10_000_000),
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	privVal := USDFromCents(7_500_000)
	if _, err := hExcludedOnly.SaveOtherAsset(ctx, SaveOtherAssetRequest{
		EffectiveAt: "2025-01-01",
		Payload: OtherAsset{
			ID:           "secret-llc",
			Kind:         OtherAssetPrivateBusiness,
			Name:         "Secret LLC Equity",
			ValuationUSD: &privVal,
			ValuedAsOf:   "2026-05-01",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}

	ibEmpty, err := hEmpty.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:      "2026-06-15",
		ViewScope: ViewScopeInsuranceBroker,
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(ibEmpty): %v", err)
	}
	ibExcluded, err := hExcludedOnly.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:      "2026-06-15",
		ViewScope: ViewScopeInsuranceBroker,
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(ibExcluded): %v", err)
	}
	rawIBEmpty := assertSpousePacketRoundTrip(t, "ib-empty", ibEmpty)
	rawIBExcluded := assertSpousePacketRoundTrip(t, "ib-excluded-only", ibExcluded)
	if !slices.Contains(ibEmpty.Completeness.MissingInputs, "no-observed-accounts") {
		t.Fatalf("ibEmpty MissingInputs = %v, want no-observed-accounts", ibEmpty.Completeness.MissingInputs)
	}
	if string(rawIBEmpty) != string(rawIBExcluded) {
		t.Fatalf("insurance_broker zero-existence-oracle violated between empty and excluded-only households:\nempty   =%s\nexcluded=%s", string(rawIBEmpty), string(rawIBExcluded))
	}

	// 5. Insurance-broker unvalued insurable vehicle emits canonical "other:boat-1" missing ref.
	hUnvaluedBoat, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore(boat): %v", err)
	}
	if _, err := hUnvaluedBoat.SaveOtherAsset(ctx, SaveOtherAssetRequest{
		EffectiveAt: "2025-01-01",
		Payload: OtherAsset{
			ID:   "boat-1",
			Kind: OtherAssetBoat,
			Name: "Family Sailboat",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset(boat): %v", err)
	}
	ibBoat, err := hUnvaluedBoat.BuildSpousePacket(ctx, SpousePacketRequest{
		AsOf:      "2026-06-15",
		ViewScope: ViewScopeInsuranceBroker,
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket(ibBoat): %v", err)
	}
	assertSpousePacketRoundTrip(t, "ib-unvalued-boat", ibBoat)
	if !slices.Contains(ibBoat.Completeness.MissingInputs, "other:boat-1") {
		t.Fatalf("ibBoat MissingInputs = %v, want other:boat-1", ibBoat.Completeness.MissingInputs)
	}
}
