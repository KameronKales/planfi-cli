package planning_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func cpaUSD(t *testing.T, raw string) planning.USD {
	t.Helper()
	u, err := planning.ParseUSD(raw)
	if err != nil {
		t.Fatalf("ParseUSD(%q): %v", raw, err)
	}
	return u
}

func cpaUSDPtr(t *testing.T, raw string) *planning.USD {
	t.Helper()
	u := cpaUSD(t, raw)
	return &u
}

func cpaUnitPrice(t *testing.T, raw string) *planning.UnitPrice {
	t.Helper()
	p, err := planning.ParseUnitPrice(raw)
	if err != nil {
		t.Fatalf("ParseUnitPrice(%q): %v", raw, err)
	}
	return &p
}

func cpaNewHousehold(t *testing.T) *planning.Household {
	t.Helper()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	return h
}

func seedWorkedCase1Household(t *testing.T, h *planning.Household) {
	t.Helper()
	ctx := context.Background()

	// Seed taxable brokerage with 5 lots:
	// - lot-prior: acquired 2024-01-10, sold 2025-12-31 (+$1,000.00, excluded from 2026)
	// - lot-vti:   acquired 2025-01-10, 100 sh VTI, basis $25,000.00 -> sold 2026-06-15 @ $280.00, $10.00 comm (LT +$2,990.00)
	// - lot-vxus:  acquired 2026-02-01, 50 sh VXUS, basis $3,100.00 -> sold 2026-06-15 @ $58.00, $0.00 comm (ST -$200.00)
	// - lot-bnd:   acquired 2026-03-01, inherited, 100 sh BND, basis $10,000.00 -> sold 2026-06-15 @ $105.00, $0.00 comm (IRC 1223(9) LT +$500.00)
	// - lot-next:  acquired 2025-05-01, 10 sh IVV, basis $4,000.00 -> sold 2026-06-16 @ $477.70, $0.00 comm (+$777.00, excluded asOf 2026-06-15, included asOf 2026-06-16)
	lotPrior := &planning.BrokerageLot{ID: "lot-prior", Acquired: "2024-01-10", AcquisitionType: planning.BrokeragePurchase, Shares: 10}
	lotPrior.SetQuantity(planning.WholeShares(10))
	lotNext := &planning.BrokerageLot{ID: "lot-next", Acquired: "2025-05-01", AcquisitionType: planning.BrokeragePurchase, Shares: 10}
	lotNext.SetQuantity(planning.WholeShares(10))
	lotVTI := &planning.BrokerageLot{ID: "lot-vti", Acquired: "2025-01-10", AcquisitionType: planning.BrokeragePurchase, Shares: 100}
	lotVTI.SetQuantity(planning.WholeShares(100))

	acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-taxable",
			Name:        "Joint Taxable Brokerage",
			Owners:      []string{"Alice", "Bob"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2025-12-30",
			Balance:     planning.KnownBalance(cpaUSD(t, "35000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: cpaUSD(t, "4000.00")},
				{Name: "VOO", Symbol: "VOO", AssetClass: "us_equity", Value: cpaUSD(t, "2000.00"), CostBasis: cpaUSDPtr(t, "2000.00"), Lot: lotPrior},
				{Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: cpaUSD(t, "25000.00"), CostBasis: cpaUSDPtr(t, "25000.00"), Lot: lotVTI},
				{Name: "IVV", Symbol: "IVV", AssetClass: "us_equity", Value: cpaUSD(t, "4000.00"), CostBasis: cpaUSDPtr(t, "4000.00"), Lot: lotNext},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-taxable): %v", err)
	}

	// Out-of-window prior-year sale on 2025-12-31 (+$1,000.00 gain).
	sellPrior := planning.BrokerageTrade{
		ID:     "sell-2025-12-31",
		Date:   "2025-12-31",
		Side:   "sell",
		Symbol: "VOO",
		LotID:  "lot-prior",
		Price:  cpaUSD(t, "300.00"),
	}
	sellPrior.SetQuantity(planning.WholeShares(10))
	acct, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Trade:    sellPrior,
	})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(sell-2025-12-31): %v", err)
	}

	// Prior-year dividend on 2025-12-31 (must be excluded from 2026).
	acct, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Dividend: planning.BrokerageDividend{
			ID:           "div-2025-12-31",
			Date:         "2025-12-31",
			Symbol:       "VTI",
			Amount:       cpaUSD(t, "150.00"),
			TaxCharacter: "qualified",
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageDividend(2025-12-31): %v", err)
	}

	// Buy Lot B (VXUS, 50 sh @ $62.00 = $3,100.00 basis) on 2026-02-01.
	buyVXUS := planning.BrokerageTrade{
		ID:     "lot-vxus",
		Date:   "2026-02-01",
		Side:   "buy",
		Symbol: "VXUS",
		Price:  cpaUSD(t, "62.00"),
	}
	buyVXUS.SetQuantity(planning.WholeShares(50))
	acct, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Trade:    buyVXUS,
	})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(lot-vxus): %v", err)
	}

	// Add Lot C (inherited BND, 100 sh, acquired 2026-03-01, §1014 basis $10,000.00)
	// in a separate inherited brokerage statement account so trade history stays clean.
	lotBND := &planning.BrokerageLot{
		ID:              "lot-bnd",
		Acquired:        "2026-03-01",
		AcquisitionType: planning.BrokerageInherited,
		Shares:          100,
	}
	lotBND.SetQuantity(planning.WholeShares(100))
	inhAcct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-inherited",
			Name:        "Inherited Taxable Brokerage",
			Owners:      []string{"Alice"},
			Institution: "Fidelity",
			Kind:        "brokerage",
			AsOf:        "2026-03-01",
			Balance:     planning.KnownBalance(cpaUSD(t, "10000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: cpaUSD(t, "0.00")},
				{Name: "BND", Symbol: "BND", AssetClass: "us_equity", Value: cpaUSD(t, "10000.00"), CostBasis: cpaUSDPtr(t, "10000.00"), Lot: lotBND},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-inherited): %v", err)
	}

	// Dividends on 2026-03-20: $412.55 qualified + $87.45 ordinary = $500.00.
	acct, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Dividend: planning.BrokerageDividend{
			ID:           "div-2026-qual",
			Date:         "2026-03-20",
			Symbol:       "VTI",
			Amount:       cpaUSD(t, "412.55"),
			TaxCharacter: "qualified",
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageDividend(qual): %v", err)
	}
	acct, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Dividend: planning.BrokerageDividend{
			ID:           "div-2026-ord",
			Date:         "2026-03-20",
			Symbol:       "VXUS",
			Amount:       cpaUSD(t, "87.45"),
			TaxCharacter: "ordinary",
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageDividend(ord): %v", err)
	}

	// Interest credit on 2026-05-01: $123.45.
	acct, err = h.PostBrokerageInterest(ctx, planning.PostBrokerageInterestRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Interest: planning.BrokerageInterest{
			ID:     "int-2026-05",
			Date:   "2026-05-01",
			Amount: cpaUSD(t, "123.45"),
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageInterest: %v", err)
	}

	// Sell Lot A (VTI, 100 sh @ $280.00, $10.00 commission) on 2026-06-15.
	sellVTI := planning.BrokerageTrade{
		ID:         "sell-vti-2026-06-15",
		Date:       "2026-06-15",
		Side:       "sell",
		Symbol:     "VTI",
		LotID:      "lot-vti",
		Price:      cpaUSD(t, "280.00"),
		Commission: cpaUSD(t, "10.00"),
	}
	sellVTI.SetQuantity(planning.WholeShares(100))
	acct, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Trade:    sellVTI,
	})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(sell-vti): %v", err)
	}

	// Sell Lot B (VXUS, 50 sh @ $58.00, $0.00 commission) on 2026-06-15.
	sellVXUS := planning.BrokerageTrade{
		ID:     "sell-vxus-2026-06-15",
		Date:   "2026-06-15",
		Side:   "sell",
		Symbol: "VXUS",
		LotID:  "lot-vxus",
		Price:  cpaUSD(t, "58.00"),
	}
	sellVXUS.SetQuantity(planning.WholeShares(50))
	acct, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Trade:    sellVXUS,
	})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(sell-vxus): %v", err)
	}

	// Sell Lot C (inherited BND, 100 sh @ $105.00, $0.00 commission) on 2026-06-15.
	sellBND := planning.BrokerageTrade{
		ID:     "sell-bnd-2026-06-15",
		Date:   "2026-06-15",
		Side:   "sell",
		Symbol: "BND",
		LotID:  "lot-bnd",
		Price:  cpaUSD(t, "105.00"),
	}
	sellBND.SetQuantity(planning.WholeShares(100))
	if _, err := h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  inhAcct.Account.ID,
		Revision: inhAcct.Revision,
		Trade:    sellBND,
	}); err != nil {
		t.Fatalf("PostBrokerageTrade(sell-bnd): %v", err)
	}

	// Adjacent-boundary sale on 2026-06-16 (+$777.00 gain: 10 sh @ $477.70, basis $4,000.00).
	sellNext := planning.BrokerageTrade{
		ID:     "sell-ivv-2026-06-16",
		Date:   "2026-06-16",
		Side:   "sell",
		Symbol: "IVV",
		LotID:  "lot-next",
		Price:  cpaUSD(t, "477.70"),
	}
	sellNext.SetQuantity(planning.WholeShares(10))
	if _, err := h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Trade:    sellNext,
	}); err != nil {
		t.Fatalf("PostBrokerageTrade(sell-ivv-2026-06-16): %v", err)
	}

	// HSA account & QME receipts (Worked Case 1).
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-hsa",
			Name:        "Family HSA",
			Owners:      []string{"Alice"},
			Institution: "Fidelity",
			Kind:        "hsa",
			OpenedOn:    "2020-01-01",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(cpaUSD(t, "18500.00")),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-hsa): %v", err)
	}

	for _, rec := range []planning.HSAReceipt{
		{
			ID:               "hsa-1",
			HSAAccountID:     "acct-hsa",
			ServiceDate:      "2024-05-01",
			Provider:         "Cascade Dental",
			Description:      "Crown replacement",
			Amount:           cpaUSD(t, "1200.00"),
			ReimbursedAmount: cpaUSD(t, "400.00"),
			ReimbursedOn:     "2026-03-01",
		},
		{
			ID:           "hsa-2",
			HSAAccountID: "acct-hsa",
			ServiceDate:  "2026-04-10",
			Provider:     "Pacific Vision",
			Description:  "Prescription lenses",
			Amount:       cpaUSD(t, "850.25"),
		},
		{
			ID:           "hsa-future",
			HSAAccountID: "acct-hsa",
			ServiceDate:  "2026-06-20",
			Provider:     "Future Clinic",
			Description:  "Post-cutoff visit",
			Amount:       cpaUSD(t, "300.00"),
		},
	} {
		if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{Receipt: rec}); err != nil {
			t.Fatalf("SaveHSAReceipt(%s): %v", rec.ID, err)
		}
	}
}

func TestCPAPacketRequestValidation(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantPtr string
	}{
		{name: "missing asOf", raw: `{}`, wantPtr: "/asOf"},
		{name: "invalid asOf", raw: `{"asOf":"2026-02-30"}`, wantPtr: "/asOf"},
		{name: "zero taxYear", raw: `{"asOf":"2026-06-15","taxYear":0}`, wantPtr: "/taxYear"},
		{name: "null taxYear", raw: `{"asOf":"2026-06-15","taxYear":null}`, wantPtr: "/taxYear"},
		{name: "future taxYear", raw: `{"asOf":"2026-06-15","taxYear":2027}`, wantPtr: "/taxYear"},
		{name: "early taxYear", raw: `{"asOf":"2026-06-15","taxYear":1899}`, wantPtr: "/taxYear"},
		{name: "blank viewScope", raw: `{"asOf":"2026-06-15","viewScope":""}`, wantPtr: "/viewScope"},
		{name: "null viewScope", raw: `{"asOf":"2026-06-15","viewScope":null}`, wantPtr: "/viewScope"},
		{name: "unknown viewScope", raw: `{"asOf":"2026-06-15","viewScope":"admin"}`, wantPtr: "/viewScope"},
		{name: "uppercase viewScope", raw: `{"asOf":"2026-06-15","viewScope":"CPA"}`, wantPtr: "/viewScope"},
		{name: "unknown field", raw: `{"asOf":"2026-06-15","extra":true}`, wantPtr: "/extra"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var req planning.CPAPacketRequest
			err := json.Unmarshal([]byte(tc.raw), &req)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.raw)
			}
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			ptr, ok := planning.InputPointer(err)
			if !ok || ptr != tc.wantPtr {
				t.Fatalf("pointer = (%q, %v), want (%q, true); err=%v", ptr, ok, tc.wantPtr, err)
			}
		})
	}

	var valid planning.CPAPacketRequest
	if err := json.Unmarshal([]byte(`{"asOf":"2027-03-15","taxYear":2026}`), &valid); err != nil {
		t.Fatalf("unexpected error for valid prior-year request: %v", err)
	}
	if valid.EffectiveViewScope() != planning.ViewScopeCPA {
		t.Fatalf("EffectiveViewScope = %q, want cpa", valid.EffectiveViewScope())
	}
	yr, err := valid.EffectiveTaxYear()
	if err != nil || yr != 2026 {
		t.Fatalf("EffectiveTaxYear = (%d, %v), want (2026, nil)", yr, err)
	}
}

func TestCPAPacketWorkedCase1ExactCentAndAdjacentBoundary(t *testing.T) {
	ctx := context.Background()
	h := cpaNewHousehold(t)
	seedWorkedCase1Household(t, h)

	pkt, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:    "2026-06-15",
		TaxYear: 2026,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(2026-06-15): %v", err)
	}

	if pkt.SchemaVersion != planning.CPAPacketSchemaVersion {
		t.Fatalf("SchemaVersion = %d, want %d", pkt.SchemaVersion, planning.CPAPacketSchemaVersion)
	}
	if pkt.TaxYear != 2026 || pkt.WindowStart != "2026-01-01" || pkt.WindowEnd != "2026-06-15" {
		t.Fatalf("unexpected tax window: year=%d [%s..%s]", pkt.TaxYear, pkt.WindowStart, pkt.WindowEnd)
	}
	if pkt.ScopeMeta.ViewScope != planning.ViewScopeCPA {
		t.Fatalf("default ViewScope = %q, want cpa", pkt.ScopeMeta.ViewScope)
	}
	if err := pkt.ScopeMeta.Validate(); err != nil {
		t.Fatalf("ScopeMeta.Validate: %v", err)
	}

	// Realized brokerage lots: exact-cent Worked Case 1 parity.
	rl := pkt.RealizedLots
	if rl.Annotation != planning.CPARealizedLotsAnnotation {
		t.Fatalf("Annotation = %q, want %q", rl.Annotation, planning.CPARealizedLotsAnnotation)
	}
	if len(rl.Lots) != 3 {
		t.Fatalf("len(Lots) = %d, want 3 (got %+v)", len(rl.Lots), rl.Lots)
	}
	if rl.TotalNetProceeds != cpaUSD(t, "41390.00") {
		t.Fatalf("TotalNetProceeds = %s, want 41390.00", rl.TotalNetProceeds)
	}
	if rl.TotalAllocatedBasis != cpaUSD(t, "38100.00") {
		t.Fatalf("TotalAllocatedBasis = %s, want 38100.00", rl.TotalAllocatedBasis)
	}
	if rl.ShortTermNetGain != cpaUSD(t, "-200.00") {
		t.Fatalf("ShortTermNetGain = %s, want -200.00", rl.ShortTermNetGain)
	}
	if rl.LongTermNetGain != cpaUSD(t, "3490.00") {
		t.Fatalf("LongTermNetGain = %s, want 3490.00", rl.LongTermNetGain)
	}
	if rl.TotalNetRealizedGain != cpaUSD(t, "3290.00") {
		t.Fatalf("TotalNetRealizedGain = %s, want 3290.00", rl.TotalNetRealizedGain)
	}
	if rl.TotalNetProceeds.Cents()-rl.TotalAllocatedBasis.Cents() != rl.TotalNetRealizedGain.Cents() {
		t.Fatalf("proceeds - basis identity violated")
	}

	// Verify inherited BND lot retains IRC §1223(9) long term.
	var foundBND bool
	for _, lot := range rl.Lots {
		if lot.Annotation != planning.CPARealizedLotsAnnotation {
			t.Fatalf("lot %s missing annotation", lot.LotID)
		}
		if lot.Symbol == "BND" {
			foundBND = true
			if lot.AcquisitionType != planning.BrokerageInherited || lot.Term != "long" {
				t.Fatalf("inherited BND lot got acquisitionType=%q term=%q, want inherited/long", lot.AcquisitionType, lot.Term)
			}
			if lot.RealizedGain != cpaUSD(t, "500.00") {
				t.Fatalf("BND gain = %s, want 500.00", lot.RealizedGain)
			}
		}
	}
	if !foundBND {
		t.Fatalf("missing inherited BND lot in RealizedLots")
	}

	// Dividends & interest exact-cent parity.
	di := pkt.DividendsAndInterest
	if di.QualifiedDividends != cpaUSD(t, "412.55") ||
		di.OrdinaryDividends != cpaUSD(t, "87.45") ||
		di.UnknownDividends != cpaUSD(t, "0.00") ||
		di.TotalDividends != cpaUSD(t, "500.00") {
		t.Fatalf("unexpected dividends: %+v", di)
	}
	if di.TotalInterest != cpaUSD(t, "123.45") {
		t.Fatalf("TotalInterest = %s, want 123.45", di.TotalInterest)
	}

	// HSA shoebox exact-cent parity.
	hsa := pkt.HSAShoebox
	if hsa.TaxYearReimbursed != cpaUSD(t, "400.00") {
		t.Fatalf("TaxYearReimbursed = %s, want 400.00", hsa.TaxYearReimbursed)
	}
	if hsa.TaxYearIncurred != cpaUSD(t, "850.25") {
		t.Fatalf("TaxYearIncurred = %s, want 850.25", hsa.TaxYearIncurred)
	}
	if hsa.CumulativeUnreimbursedAsOf != cpaUSD(t, "1650.25") {
		t.Fatalf("CumulativeUnreimbursedAsOf = %s, want 1650.25", hsa.CumulativeUnreimbursedAsOf)
	}
	if len(hsa.Receipts) != 2 {
		t.Fatalf("expected 2 HSA receipts (excluding hsa-future), got %d", len(hsa.Receipts))
	}

	// Missing W-2 and 1040 documents must populate MissingInputs explicitly.
	if pkt.Complete {
		t.Fatalf("expected Complete=false when W-2 and 1040 documents are absent")
	}
	wantMissing := []string{"document:1040", "document:w2"}
	if strings.Join(pkt.MissingInputs, ",") != strings.Join(wantMissing, ",") {
		t.Fatalf("MissingInputs = %v, want %v", pkt.MissingInputs, wantMissing)
	}

	// Adjacent boundary test: asOf = 2026-06-16 includes +$777.00 IVV trade while
	// 2025-12-31 stays excluded and HSA totals stay invariant.
	pktNext, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:    "2026-06-16",
		TaxYear: 2026,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(2026-06-16): %v", err)
	}
	if pktNext.WindowEnd != "2026-06-16" {
		t.Fatalf("WindowEnd = %q, want 2026-06-16", pktNext.WindowEnd)
	}
	if len(pktNext.RealizedLots.Lots) != 4 {
		t.Fatalf("len(Lots) on 2026-06-16 = %d, want 4", len(pktNext.RealizedLots.Lots))
	}
	if pktNext.RealizedLots.TotalNetRealizedGain != cpaUSD(t, "4067.00") {
		t.Fatalf("TotalNetRealizedGain on 2026-06-16 = %s, want 4067.00", pktNext.RealizedLots.TotalNetRealizedGain)
	}
	if pktNext.RealizedLots.LongTermNetGain != cpaUSD(t, "4267.00") {
		t.Fatalf("LongTermNetGain on 2026-06-16 = %s, want 4267.00", pktNext.RealizedLots.LongTermNetGain)
	}
	if pktNext.HSAShoebox.TaxYearReimbursed != cpaUSD(t, "400.00") ||
		pktNext.HSAShoebox.TaxYearIncurred != cpaUSD(t, "850.25") ||
		pktNext.HSAShoebox.CumulativeUnreimbursedAsOf != cpaUSD(t, "1650.25") {
		t.Fatalf("HSA totals drifted across 2026-06-16 boundary: %+v", pktNext.HSAShoebox)
	}

	// Prior-year window capping: asOf = 2027-03-15 with taxYear = 2025 caps windowEnd at 2025-12-31.
	pkt2025, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:    "2027-03-15",
		TaxYear: 2025,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(2027-03-15, 2025): %v", err)
	}
	if pkt2025.WindowStart != "2025-01-01" || pkt2025.WindowEnd != "2025-12-31" {
		t.Fatalf("2025 window = [%s..%s], want [2025-01-01..2025-12-31]", pkt2025.WindowStart, pkt2025.WindowEnd)
	}
	if len(pkt2025.RealizedLots.Lots) != 1 || pkt2025.RealizedLots.TotalNetRealizedGain != cpaUSD(t, "1000.00") {
		t.Fatalf("unexpected 2025 realized lots: %+v", pkt2025.RealizedLots)
	}
	if pkt2025.DividendsAndInterest.TotalDividends != cpaUSD(t, "150.00") {
		t.Fatalf("unexpected 2025 dividends: %+v", pkt2025.DividendsAndInterest)
	}
}

func TestCPAPacketAllSectionsAndNonFabrication(t *testing.T) {
	ctx := context.Background()
	h := cpaNewHousehold(t)

	// Empty household must explicitly report missing W-2, 1040, and realized trades.
	emptyPkt, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("BuildCPAPacket(empty): %v", err)
	}
	if emptyPkt.Complete {
		t.Fatalf("empty household must not be Complete")
	}
	wantEmptyMissing := []string{"brokerage:realized_trades", "document:1040", "document:w2"}
	if strings.Join(emptyPkt.MissingInputs, ",") != strings.Join(wantEmptyMissing, ",") {
		t.Fatalf("empty MissingInputs = %v, want %v", emptyPkt.MissingInputs, wantEmptyMissing)
	}
	if emptyPkt.NonFabricationNotice == "" {
		t.Fatalf("expected non-empty NonFabricationNotice")
	}

	// Populate Worked Case 1 plus all remaining CPA sections (c, e, f, g).
	seedWorkedCase1Household(t, h)

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Rivera"},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(alice): %v", err)
	}

	// (c) Traditional IRA -> Roth IRA conversion, 529 account + deposit, 401(k) designated Roth.
	for _, acct := range []planning.InvestmentAccount{
		{
			ID:          "acct-trad-ira",
			Name:        "Alice Traditional IRA",
			Owners:      []string{"Alice"},
			Institution: "Vanguard",
			Kind:        "traditional-ira",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(cpaUSD(t, "90000.00")),
		},
		{
			ID:          "acct-roth-ira",
			Name:        "Alice Roth IRA",
			Owners:      []string{"Alice"},
			Institution: "Vanguard",
			Kind:        "roth-ira",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(cpaUSD(t, "65000.00")),
		},
		{
			ID:                "acct-529",
			Name:              "College 529",
			Owners:            []string{"Alice"},
			Institution:       "Fidelity",
			Kind:              "529",
			OpenedOn:          "2018-09-01",
			Beneficiary:       "Sam Rivera",
			AsOf:              "2026-06-15",
			Balance:           planning.KnownBalance(cpaUSD(t, "42000.00")),
			ContributionBasis: cpaUSDPtr(t, "30000.00"),
		},
		{
			ID:                    "acct-401k",
			Name:                  "Acme 401(k)",
			Owners:                []string{"Alice"},
			Institution:           "Fidelity",
			Employer:              "Acme Corp",
			Kind:                  "401k",
			AsOf:                  "2026-06-15",
			Balance:               planning.KnownBalance(cpaUSD(t, "250000.00")),
			DesignatedRothBalance: cpaUSDPtr(t, "45000.00"),
			DesignatedRothBasis:   cpaUSDPtr(t, "32000.00"),
		},
	} {
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct}); err != nil {
			t.Fatalf("SaveInvestmentAccount(%s): %v", acct.ID, err)
		}
	}

	if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
		ID:          "flow-roth-conv-2026",
		Date:        "2026-05-15",
		FromAccount: "acct-trad-ira",
		ToAccount:   "acct-roth-ira",
		Amount:      cpaUSD(t, "15000.00"),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow(roth-conv): %v", err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
		ID:        "flow-529-dep-2026",
		Date:      "2026-04-01",
		ToAccount: "acct-529",
		Amount:    cpaUSD(t, "6000.00"),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow(529-dep): %v", err)
	}

	// (e) Equity comp: RSU vesting tranche in 2026 (plus out-of-window 2027) and ESPP purchase in 2026.
	if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID:          "rsu-2024",
			Kind:        "rsu",
			Symbol:      "ACME",
			Owner:       "Alice",
			Employer:    "Acme Corp",
			GrantDate:   "2024-03-01",
			TotalShares: planning.WholeShares(400),
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "t-2026", VestDate: "2026-03-01", Shares: planning.WholeShares(100)},
				{ID: "t-2027", VestDate: "2027-03-01", Shares: planning.WholeShares(100)},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(rsu-2024): %v", err)
	}
	disc := 1500
	lb := true
	if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID:            "espp-2026-h1",
			Kind:          "espp",
			Symbol:        "ACME",
			Owner:         "Alice",
			Employer:      "Acme Corp",
			GrantDate:     "2026-01-01",
			TotalShares:   planning.WholeShares(50),
			PurchaseDate:  "2026-05-31",
			OfferingFMV:   cpaUnitPrice(t, "100.00"),
			PurchaseFMV:   cpaUnitPrice(t, "120.00"),
			PurchasePrice: cpaUnitPrice(t, "85.00"),
			DiscountBps:   &disc,
			Lookback:      &lb,
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(espp-2026-h1): %v", err)
	}

	// (f) Real estate property + linked mortgage + YTD property-tax escrow.
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:               "mtg-main",
		Date:             "2022-06-01",
		Principal:        cpaUSD(t, "400000.00"),
		OpeningEscrow:    cpaUSDPtr(t, "10000.00"),
		MonthlyPI:        cpaUSDPtr(t, "2398.20"),
		AutopayAccountID: "joint-checking",
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "main-home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2022-06-01",
			PrimaryResidenceStartDate: "2022-06-01",
			PrimaryResidenceEndDate:   "2032-06-01",
			PurchasePrice:             cpaUSD(t, "500000.00"),
			ClosingCosts:              cpaUSD(t, "12000.00"),
			CapitalImprovements:       cpaUSD(t, "25000.00"),
			CostBasisAdjustmentUSD:    cpaUSDPtr(t, "3000.00"),
			LenderLoanID:              "mtg-main",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	if _, err := h.RecordEscrowDisbursement(ctx, planning.EscrowDisbursement{
		ID:       "esc-ptax-2026-h1",
		LoanID:   "mtg-main",
		Date:     "2026-04-15",
		Category: "property-tax",
		Amount:   cpaUSD(t, "3250.50"),
	}); err != nil {
		t.Fatalf("RecordEscrowDisbursement(property-tax): %v", err)
	}
	if _, err := h.RecordEscrowDisbursement(ctx, planning.EscrowDisbursement{
		ID:       "esc-ins-2026",
		LoanID:   "mtg-main",
		Date:     "2026-05-01",
		Category: "home-insurance",
		Amount:   cpaUSD(t, "1400.00"),
	}); err != nil {
		t.Fatalf("RecordEscrowDisbursement(home-insurance): %v", err)
	}
	if _, err := h.RecordEscrowDisbursement(ctx, planning.EscrowDisbursement{
		ID:       "esc-ptax-future",
		LoanID:   "mtg-main",
		Date:     "2026-10-15",
		Category: "property-tax",
		Amount:   cpaUSD(t, "3250.50"),
	}); err != nil {
		t.Fatalf("RecordEscrowDisbursement(future): %v", err)
	}

	// (c-evidence) & (g) Tax/retirement DecisionRecords (verified Roth/QCD evidence + paycheck_actuals).
	snapDigest := strings.Repeat("a", 64)
	if _, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
		EffectiveAt: "2026-05-15",
		Payload: planning.DecisionRecord{
			ID:             "dec-roth-2026",
			Title:          "2026 Roth Conversion Execution",
			Status:         planning.DecisionStatusVerified,
			Category:       planning.DecisionCategoryTax,
			SnapshotDigest: snapDigest,
			ReceiptID:      "rcpt-1099r-2026",
			Summary:        "Converted $15,000.00 from Traditional IRA to Roth IRA to fill 24% bracket.",
			Rationale:      "PRIVATE_RATIONALE_OMITTED_FOR_CPA",
			Alternatives:   []planning.DecisionAlternative{},
			ApprovedBy:     []string{"alice"},
			DecidedAt:      "2026-05-15",
			VerifiedAt:     "2026-05-16",
		},
	}); err != nil {
		t.Fatalf("SaveDecisionRecord(dec-roth-2026): %v", err)
	}
	if _, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.DecisionRecord{
			ID:             "dec-paycheck-2026",
			Title:          "Q2 Federal Withholding Check",
			Status:         planning.DecisionStatusExecuted,
			Category:       planning.DecisionCategoryTax,
			SnapshotDigest: snapDigest,
			ReceiptID:      "rcpt-paystub-2026-06",
			Summary:        "Verify YTD federal withholding target for Alice.",
			Rationale:      "PRIVATE_PAYCHECK_RATIONALE",
			Alternatives:   []planning.DecisionAlternative{},
			ApprovedBy:     []string{"alice"},
			DecidedAt:      "2026-06-01",
			VerificationRule: &planning.DecisionVerificationRule{
				Kind:           planning.DecisionVerificationRulePaycheckActuals,
				MatchMode:      planning.DecisionVerificationMatchSingle,
				WindowStart:    "2026-01-01",
				WindowEnd:      "2026-06-15",
				ExpectedAmount: cpaUSD(t, "18500.00"),
				EarnerID:       "alice",
				Metric:         planning.DecisionVerificationMetricYTDFederalWithholding,
			},
		},
	}); err != nil {
		t.Fatalf("SaveDecisionRecord(dec-paycheck-2026): %v", err)
	}

	// (g) Documents: W-2, 1040, capital_improvement (verified), plus excluded will & policy_dec.
	sha := strings.Repeat("b", 64)
	for _, doc := range []planning.DocumentRef{
		{
			ID:            "doc-w2-2026",
			Kind:          planning.DocumentKindW2,
			Title:         "2026 Acme Corp W-2",
			URI:           "file:///vault/2026/w2.pdf",
			SHA256:        sha,
			EffectiveDate: "2026-06-01",
			VerifiedAt:    "2026-06-02T00:00:00Z",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		{
			ID:            "doc-1040-2026",
			Kind:          planning.DocumentKind1040,
			Title:         "2026 Estimated Tax / 1040 Workpaper",
			URI:           "file:///vault/2026/1040.pdf",
			SHA256:        sha,
			EffectiveDate: "2026-06-01",
			VerifiedAt:    "2026-06-02T00:00:00Z",
			TaxYear:       2026,
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		{
			ID:            "doc-roof-2025",
			Kind:          planning.DocumentKindCapitalImprovement,
			Title:         "Primary Residence Roof Replacement",
			URI:           "file:///vault/home/roof.pdf",
			SHA256:        sha,
			EffectiveDate: "2025-07-01",
			VerifiedAt:    "2025-07-05T00:00:00Z",
			LinkedRefs:    []planning.AssetRef{"property:main-home"},
		},
		{
			ID:            "doc-will-excluded",
			Kind:          planning.DocumentKindWill,
			Title:         "Excluded Last Will",
			URI:           "file:///vault/estate/will.pdf",
			SHA256:        sha,
			EffectiveDate: "2024-01-01",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
	} {
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			EffectiveAt: doc.EffectiveDate,
			Payload:     doc,
		}); err != nil {
			t.Fatalf("SaveDocumentRef(%s): %v", doc.ID, err)
		}
	}

	pkt, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:    "2026-06-15",
		TaxYear: 2026,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(full sections): %v", err)
	}

	if !pkt.Complete || len(pkt.MissingInputs) != 0 {
		t.Fatalf("expected Complete=true with 0 missingInputs, got complete=%v missing=%v", pkt.Complete, pkt.MissingInputs)
	}

	// Verify (c) TaxAdvantagedFlows.
	if len(pkt.TaxAdvantagedFlows.RothConversions) != 1 || pkt.TaxAdvantagedFlows.TotalRothConversions != cpaUSD(t, "15000.00") {
		t.Fatalf("unexpected RothConversions: %+v", pkt.TaxAdvantagedFlows.RothConversions)
	}
	if len(pkt.TaxAdvantagedFlows.Plan529Accounts) != 1 ||
		pkt.TaxAdvantagedFlows.Plan529Accounts[0].OpenedOn != "2018-09-01" ||
		*pkt.TaxAdvantagedFlows.Plan529Accounts[0].ContributionBasis != cpaUSD(t, "30000.00") {
		t.Fatalf("unexpected Plan529Accounts: %+v", pkt.TaxAdvantagedFlows.Plan529Accounts)
	}
	if len(pkt.TaxAdvantagedFlows.Plan529Deposits) != 1 || pkt.TaxAdvantagedFlows.Total529Deposits != cpaUSD(t, "6000.00") {
		t.Fatalf("unexpected Plan529Deposits: %+v", pkt.TaxAdvantagedFlows.Plan529Deposits)
	}
	if len(pkt.TaxAdvantagedFlows.Plan401kRothAccounts) != 1 ||
		*pkt.TaxAdvantagedFlows.Plan401kRothAccounts[0].DesignatedRothBalance != cpaUSD(t, "45000.00") ||
		*pkt.TaxAdvantagedFlows.Plan401kRothAccounts[0].DesignatedRothBasis != cpaUSD(t, "32000.00") {
		t.Fatalf("unexpected Plan401kRothAccounts: %+v", pkt.TaxAdvantagedFlows.Plan401kRothAccounts)
	}
	if len(pkt.TaxAdvantagedFlows.EvidenceRecords) != 1 || pkt.TaxAdvantagedFlows.EvidenceRecords[0].ReceiptID != "rcpt-1099r-2026" {
		t.Fatalf("unexpected EvidenceRecords: %+v", pkt.TaxAdvantagedFlows.EvidenceRecords)
	}
	if pkt.TaxAdvantagedFlows.EvidenceRecords[0].Rationale != "" {
		t.Fatalf("CPA scope leaked DecisionRecord.Rationale: %q", pkt.TaxAdvantagedFlows.EvidenceRecords[0].Rationale)
	}

	// Verify (e) EquityComp.
	if len(pkt.EquityComp.VestingTranches) != 1 || pkt.EquityComp.VestingTranches[0].TrancheID != "t-2026" {
		t.Fatalf("unexpected VestingTranches: %+v", pkt.EquityComp.VestingTranches)
	}
	if len(pkt.EquityComp.ESPPPurchases) != 1 || pkt.EquityComp.ESPPPurchases[0].GrantID != "espp-2026-h1" {
		t.Fatalf("unexpected ESPPPurchases: %+v", pkt.EquityComp.ESPPPurchases)
	}

	// Verify (f) RealEstate IRC §121/§1016 cost basis & YTD property-tax escrow.
	if len(pkt.RealEstate.Properties) != 1 {
		t.Fatalf("expected 1 property, got %d", len(pkt.RealEstate.Properties))
	}
	prop := pkt.RealEstate.Properties[0]
	if prop.AdjustedBasisUSD != cpaUSD(t, "540000.00") {
		t.Fatalf("AdjustedBasisUSD = %s, want 540000.00", prop.AdjustedBasisUSD)
	}
	if prop.BasisAuditStatus != planning.PropertyBasisAuditDocumented {
		t.Fatalf("BasisAuditStatus = %q, want documented", prop.BasisAuditStatus)
	}
	if prop.PropertyTaxEscrowYTD != cpaUSD(t, "3250.50") || prop.PropertyTaxEscrowCount != 1 {
		t.Fatalf("PropertyTaxEscrowYTD = (%s, %d), want (3250.50, 1)", prop.PropertyTaxEscrowYTD, prop.PropertyTaxEscrowCount)
	}
	if pkt.RealEstate.TotalPropertyTaxEscrowYTD != cpaUSD(t, "3250.50") {
		t.Fatalf("TotalPropertyTaxEscrowYTD = %s, want 3250.50", pkt.RealEstate.TotalPropertyTaxEscrowYTD)
	}

	// Verify (g) PaycheckActuals & Documents (URI stripped under cpa, will excluded).
	if len(pkt.PaycheckAndTax.PaycheckActuals) != 1 || pkt.PaycheckAndTax.PaycheckActuals[0].ExpectedAmount != cpaUSD(t, "18500.00") {
		t.Fatalf("unexpected PaycheckActuals: %+v", pkt.PaycheckAndTax.PaycheckActuals)
	}
	if pkt.PaycheckAndTax.PaycheckActuals[0].Rationale != "" {
		t.Fatalf("CPA scope leaked paycheck decision rationale")
	}
	if len(pkt.Documents) != 3 {
		t.Fatalf("expected 3 CPA-allowed docs (w2, 1040, capital_improvement), got %d (%+v)", len(pkt.Documents), pkt.Documents)
	}
	for _, d := range pkt.Documents {
		if d.URI != "" {
			t.Fatalf("CPA scope leaked DocumentRef.URI on %s: %q", d.ID, d.URI)
		}
		if d.Kind == planning.DocumentKindWill {
			t.Fatalf("CPA scope leaked excluded will document")
		}
	}

	// Under ViewScopeFull, URI and Rationale are preserved.
	fullPkt, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:      "2026-06-15",
		TaxYear:   2026,
		ViewScope: planning.ViewScopeFull,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(full): %v", err)
	}
	if fullPkt.TaxAdvantagedFlows.EvidenceRecords[0].Rationale != "PRIVATE_RATIONALE_OMITTED_FOR_CPA" {
		t.Fatalf("expected Rationale preserved under full scope")
	}
	var sawURI bool
	for _, d := range fullPkt.Documents {
		if d.URI != "" {
			sawURI = true
		}
	}
	if !sawURI {
		t.Fatalf("expected DocumentRef.URI preserved under full scope")
	}
}

func TestCPAPacketWorkedCase3ZeroLeakageAndZeroExistenceOracle(t *testing.T) {
	ctx := context.Background()
	h := cpaNewHousehold(t)
	seedWorkedCase1Household(t, h)

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Rivera"},
		EffectiveAt: "2024-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(alice): %v", err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "bob", Kind: planning.HouseholdEntityPerson, DisplayName: "Bob Rivera"},
		EffectiveAt: "2024-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(bob): %v", err)
	}

	// Canary 1: Medical POA instrument + medical POA document + local URI.
	if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.EstateInstrument{
			ID:          "med-poa-canary",
			Kind:        planning.EstateInstrumentMedPOA,
			SubjectRefs: []planning.AssetRef{"entity:alice"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleAgent, EntityRef: "entity:bob", Priority: 1},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEstateInstrument(med-poa-canary): %v", err)
	}

	sha := strings.Repeat("c", 64)
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.DocumentRef{
			ID:            "doc-med-poa-canary",
			Kind:          planning.DocumentKindPOA,
			POAType:       planning.POATypeMedical,
			Title:         "CANARY_MED_POA_DIRECTIVE",
			URI:           "file:///Users/alice/vault/CANARY_LOCAL_URI.pdf",
			SHA256:        sha,
			EffectiveDate: "2025-01-01",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(doc-med-poa-canary): %v", err)
	}

	// Canary 2: Bank/card posting with payee, FITID, and raw Account.
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "canary-fitid-999",
		Destination: "canary-acct-8842",
		Date:        "2026-04-12",
		Payee:       "CANARY_CARD_SWIPE_PHARMACY",
		Amount:      cpaUSD(t, "-42.50"),
	}); err != nil {
		t.Fatalf("SaveManualPosting: %v", err)
	}

	// Canary 3: Property utility bill with accountNumberLast4, portalUrl, notes.
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "canary-home",
			Name:                      "Main Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             cpaUSD(t, "400000.00"),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	auto := true
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "util-elec",
		Kind:      planning.Expense,
		Name:      "City Electric",
		Frequency: planning.Monthly,
		Amount:    cpaUSD(t, "150.00"),
		StartDate: "2025-01-01",
		ObligationMeta: &planning.RecurringObligationMeta{
			LinkedPropertyID:   "canary-home",
			Provider:           "City Electric Co",
			AccountNumberLast4: "7391",
			Autopay:            &auto,
			PaymentMethodRef:   "account:canary-acct-8842",
			PortalURL:          "https://CANARY-UTIL.example/pay",
			Notes:              "CANARY_BILL_NOTE",
		},
	}, ""); err != nil {
		t.Fatalf("SaveEntry(util-elec): %v", err)
	}

	// Canary 4: Insurance policy with policyNumber.
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.InsurancePolicy{
			ID:              "pol-canary",
			Kind:            planning.InsurancePolicyTermLife,
			Carrier:         "Beacon Life",
			PolicyNumber:    "CANARY_POL_44210",
			InsuredEntityID: "alice",
			OwnerEntityID:   "alice",
			CoverageAmount:  cpaUSD(t, "1000000.00"),
			Deductible:      cpaUSD(t, "0.00"),
			AnnualPremium:   cpaUSD(t, "1200.00"),
			RenewalDate:     "2027-01-01",
			TermEndDate:     "2040-01-01",
		},
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}

	// Allowed W-2 document carrying a local URI AND a LinkedRef to hidden policy:pol-canary.
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2026-02-01",
		Payload: planning.DocumentRef{
			ID:            "doc-w2-canary-uri",
			Kind:          planning.DocumentKindW2,
			Title:         "2026 W-2",
			URI:           "file:///Users/alice/vault/CANARY_LOCAL_URI_W2.pdf",
			SHA256:        sha,
			EffectiveDate: "2026-02-01",
			LinkedRefs:    []planning.AssetRef{"entity:alice", "policy:pol-canary"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(doc-w2-canary-uri): %v", err)
	}

	// Canary 5: Advisor contact with private notes.
	if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.AdvisorContact{
			ID:         "cpa-contact-1",
			Role:       planning.AdvisorRoleCPA,
			Name:       "Pat CPA",
			Firm:       "Rivera Tax LLP",
			Email:      "pat@example.com",
			Notes:      "CANARY_ADVISOR_PRIVATE_NOTE",
			LinkedRefs: []planning.AssetRef{"entity:alice"},
		},
	}); err != nil {
		t.Fatalf("SaveAdvisorContact: %v", err)
	}

	// Canary 6: OtherAsset with custodyNote.
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.OtherAsset{
			ID:           "gold-coins",
			Name:         "Gold Coins",
			Kind:         planning.OtherAssetCollectible,
			ValuationUSD: cpaUSDPtr(t, "5000.00"),
			ValuedAsOf:   "2026-01-01",
			CustodyNote:  "CANARY_CUSTODY_SAFE_LOCATION",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}

	pktBefore, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:      "2026-06-15",
		TaxYear:   2026,
		ViewScope: planning.ViewScopeCPA,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(before): %v", err)
	}
	rawBefore, err := json.Marshal(pktBefore)
	if err != nil {
		t.Fatalf("Marshal(before): %v", err)
	}

	canaries := []string{
		"CANARY_MED_POA",
		"med-poa-canary",
		"CANARY_LOCAL_URI",
		"CANARY_CARD_SWIPE",
		"canary-fitid",
		"canary-acct-8842",
		"7391",
		"CANARY-UTIL",
		"CANARY_BILL_NOTE",
		"CANARY_POL_44210",
		"pol-canary",
		"CANARY_ADVISOR_PRIVATE_NOTE",
		"CANARY_CUSTODY",
	}
	for _, canary := range canaries {
		if bytes.Contains(rawBefore, []byte(canary)) {
			t.Fatalf("CPA packet JSON leaked canary %q:\n%s", canary, string(rawBefore))
		}
	}

	// Zero-existence-oracle invariant: adding 2 extra med_poa instruments and
	// 2 extra medical POA docs MUST yield byte-identical JSON and PacketDigest.
	for _, suffix := range []string{"extra-1", "extra-2"} {
		if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
			EffectiveAt: "2025-02-01",
			Payload: planning.EstateInstrument{
				ID:          "med-poa-" + suffix,
				Kind:        planning.EstateInstrumentMedPOA,
				SubjectRefs: []planning.AssetRef{"entity:bob"},
				Appointments: []planning.EstateAppointment{
					{Role: planning.EstateRoleAgent, EntityRef: "entity:alice", Priority: 1},
				},
			},
		}); err != nil {
			t.Fatalf("SaveEstateInstrument(%s): %v", suffix, err)
		}
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			EffectiveAt: "2025-02-01",
			Payload: planning.DocumentRef{
				ID:            "doc-med-poa-" + suffix,
				Kind:          planning.DocumentKindPOA,
				POAType:       planning.POATypeMedical,
				Title:         "Extra Medical POA " + suffix,
				URI:           "file:///Users/alice/vault/extra-" + suffix + ".pdf",
				SHA256:        sha,
				EffectiveDate: "2025-02-01",
				LinkedRefs:    []planning.AssetRef{"entity:bob"},
			},
		}); err != nil {
			t.Fatalf("SaveDocumentRef(%s): %v", suffix, err)
		}
	}

	pktAfter, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:      "2026-06-15",
		TaxYear:   2026,
		ViewScope: planning.ViewScopeCPA,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(after): %v", err)
	}
	rawAfter, err := json.Marshal(pktAfter)
	if err != nil {
		t.Fatalf("Marshal(after): %v", err)
	}
	if !bytes.Equal(rawBefore, rawAfter) {
		t.Fatalf("zero-existence-oracle violated: CPA packet JSON changed after adding excluded med_poa records")
	}
	if pktBefore.PacketDigest != pktAfter.PacketDigest {
		t.Fatalf("zero-existence-oracle violated: PacketDigest changed (%s vs %s)", pktBefore.PacketDigest, pktAfter.PacketDigest)
	}
}

func TestCPAPacketSingleReadOnlySnapshot(t *testing.T) {
	ctx := context.Background()
	mem := memory.New()
	rw, err := planning.WithStore(mem)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	seedWorkedCase1Household(t, rw)

	counter := &countingReadOnlyStore{inner: mem}
	ro, err := planning.WithReadOnlyStore(counter)
	if err != nil {
		t.Fatalf("WithReadOnlyStore: %v", err)
	}

	for _, scope := range planning.AllViewScopes() {
		counter.viewCalls = 0
		counter.updateCalls = 0
		pkt, err := ro.BuildCPAPacket(ctx, planning.CPAPacketRequest{
			AsOf:      "2026-06-15",
			TaxYear:   2026,
			ViewScope: scope,
		})
		if err != nil {
			t.Fatalf("BuildCPAPacket(%q): %v", scope, err)
		}
		if pkt.ScopeMeta.ViewScope != scope {
			t.Fatalf("ScopeMeta.ViewScope = %q, want %q", pkt.ScopeMeta.ViewScope, scope)
		}
		if counter.viewCalls != 1 {
			t.Fatalf("scope %q opened %d View transactions, want strictly 1", scope, counter.viewCalls)
		}
		if counter.updateCalls != 0 {
			t.Fatalf("scope %q attempted %d Update transactions, want 0", scope, counter.updateCalls)
		}
	}
}

func TestCPAPacketFilingSeasonDocsRoundTripAndRestrictedScopes(t *testing.T) {
	ctx := context.Background()
	h := cpaNewHousehold(t)
	seedWorkedCase1Household(t, h)

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Rivera"},
		EffectiveAt: "2024-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(alice): %v", err)
	}

	sha := strings.Repeat("e", 64)
	for _, doc := range []planning.DocumentRef{
		{
			ID:            "doc-w2-2026",
			Kind:          planning.DocumentKindW2,
			Title:         "2026 Acme Corp W-2",
			URI:           "file:///vault/2026/w2.pdf",
			SHA256:        sha,
			EffectiveDate: "2026-12-31",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		{
			ID:            "doc-1040-2026-filed-2027",
			Kind:          planning.DocumentKind1040,
			Title:         "2026 Form 1040 Filed Mar 2027",
			URI:           "file:///vault/2026/1040-mar-2027.pdf",
			SHA256:        sha,
			EffectiveDate: "2027-03-01",
			TaxYear:       2026,
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		{
			ID:            "doc-1040-2027-excluded",
			Kind:          planning.DocumentKind1040,
			Title:         "2027 Estimated 1040 Workpaper",
			URI:           "file:///vault/2027/1040.pdf",
			SHA256:        sha,
			EffectiveDate: "2027-03-05",
			TaxYear:       2027,
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
	} {
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			EffectiveAt: doc.EffectiveDate,
			Payload:     doc,
		}); err != nil {
			t.Fatalf("SaveDocumentRef(%s): %v", doc.ID, err)
		}
	}

	// Filing-season query (asOf 2027-03-15 for taxYear 2026) must include the
	// 2026 Form 1040 filed in March 2027 while excluding the 2027 Form 1040
	// and keeping brokerage/HSA strictly capped at 2026-12-31.
	pkt, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:    "2027-03-15",
		TaxYear: 2026,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(2027-03-15, 2026): %v", err)
	}
	pktExplicitScope, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:      "2027-03-15",
		TaxYear:   2026,
		ViewScope: planning.ViewScopeCPA,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(explicit cpa): %v", err)
	}
	if pkt.PacketDigest != pktExplicitScope.PacketDigest {
		t.Fatalf("omitted vs explicit ViewScopeCPA digest mismatch: %q vs %q", pkt.PacketDigest, pktExplicitScope.PacketDigest)
	}
	if pkt.WindowStart != "2026-01-01" || pkt.WindowEnd != "2026-12-31" {
		t.Fatalf("window = [%s..%s], want [2026-01-01..2026-12-31]", pkt.WindowStart, pkt.WindowEnd)
	}
	if !pkt.Complete || len(pkt.MissingInputs) != 0 {
		t.Fatalf("expected Complete=true with filing-season 1040 & W-2, got complete=%v missing=%v", pkt.Complete, pkt.MissingInputs)
	}
	if len(pkt.Documents) != 2 {
		t.Fatalf("expected 2 docs for taxYear 2026, got %d (%+v)", len(pkt.Documents), pkt.Documents)
	}
	for _, d := range pkt.Documents {
		if d.ID == "doc-1040-2027-excluded" {
			t.Fatalf("unexpected 2027 Form 1040 included in 2026 organizer")
		}
		if d.URI != "" {
			t.Fatalf("CPA scope leaked URI on %s", d.ID)
		}
	}

	// Strict JSON round-trip and unknown-field rejection on CPAPacket.
	raw, err := json.Marshal(pkt)
	if err != nil {
		t.Fatalf("Marshal(pkt): %v", err)
	}
	var decoded planning.CPAPacket
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal(pkt): %v", err)
	}
	if decoded.PacketDigest != pkt.PacketDigest {
		t.Fatalf("round-trip PacketDigest = %q, want %q", decoded.PacketDigest, pkt.PacketDigest)
	}
	var bad planning.CPAPacket
	if err := json.Unmarshal([]byte(`{"unknownField":1}`), &bad); err == nil {
		t.Fatalf("expected strict UnmarshalJSON error for unknown field on CPAPacket")
	}

	// Non-CPA restricted scope (insurance_broker) must omit brokerage, HSA, equity comp, and property cost basis.
	brokerPkt, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:      "2026-06-15",
		TaxYear:   2026,
		ViewScope: planning.ViewScopeInsuranceBroker,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(insurance_broker): %v", err)
	}
	if len(brokerPkt.RealizedLots.Lots) != 0 ||
		len(brokerPkt.DividendsAndInterest.Dividends) != 0 ||
		len(brokerPkt.HSAShoebox.Receipts) != 0 ||
		len(brokerPkt.RealEstate.Properties) != 0 ||
		len(brokerPkt.Documents) != 0 {
		t.Fatalf("insurance_broker scope leaked tax/brokerage/HSA/cost-basis data: %+v", brokerPkt)
	}

	// Document verified after asOf must not leak its future verifiedAt timestamp.
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2026-02-01",
		Payload: planning.DocumentRef{
			ID:            "doc-w2-future-verify",
			Kind:          planning.DocumentKindW2,
			Title:         "2026 W-2 Verified Later",
			URI:           "file:///vault/2026/w2-later.pdf",
			SHA256:        sha,
			EffectiveDate: "2026-02-01",
			VerifiedAt:    "2026-07-01T12:00:00Z",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(doc-w2-future-verify): %v", err)
	}
	pktEarlier, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:    "2026-06-15",
		TaxYear: 2026,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(earlier): %v", err)
	}
	var sawLaterDoc bool
	for _, d := range pktEarlier.Documents {
		if d.ID == "doc-w2-future-verify" {
			sawLaterDoc = true
			if d.VerifiedAt != "" {
				t.Fatalf("future VerifiedAt leaked asOf 2026-06-15: %q", d.VerifiedAt)
			}
		}
	}
	if !sawLaterDoc {
		t.Fatalf("expected doc-w2-future-verify in 2026-06-15 packet")
	}
}

func TestCPAPacketTaxYearPositionEmbeddingAndScopeRedaction(t *testing.T) {
	ctx := context.Background()
	h := cpaNewHousehold(t)

	// Without TaxYearPosition or OtherAssetPrivateBusiness, TaxYearPosition is omitted (nil).
	emptyPkt, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:    "2026-06-20",
		TaxYear: 2026,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(empty): %v", err)
	}
	if emptyPkt.TaxYearPosition != nil {
		t.Fatalf("expected nil TaxYearPosition when unused, got %+v", emptyPkt.TaxYearPosition)
	}

	// Seed entity, hidden policy, private business, K-1, tax-year docs (with local URI & hidden policy ref),
	// and a 2026 TaxYearPosition.
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2024-01-01",
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Rivera"},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.InsurancePolicy{
			ID:              "pol-hidden",
			Kind:            planning.InsurancePolicyTermLife,
			Carrier:         "Beacon Life",
			PolicyNumber:    "POL-HIDDEN-999",
			InsuredEntityID: "alice",
			OwnerEntityID:   "alice",
			CoverageAmount:  cpaUSD(t, "1000000.00"),
			Deductible:      cpaUSD(t, "0.00"),
			AnnualPremium:   cpaUSD(t, "1200.00"),
			RenewalDate:     "2027-01-01",
			TermEndDate:     "2040-01-01",
		},
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}
	val := cpaUSD(t, "250000.00")
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.OtherAsset{
			ID:           "cedar-lp",
			Name:         "Cedar Partners LP",
			Kind:         planning.OtherAssetPrivateBusiness,
			ValuationUSD: &val,
			ValuedAsOf:   "2026-01-01",
			CustodyNote:  "CANARY_TAX_CUSTODY_NOTE",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}
	sha := strings.Repeat("d", 64)
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2026-04-15",
		Payload: planning.DocumentRef{
			ID:            "doc-k1-2026",
			Kind:          planning.DocumentKindK1,
			Title:         "2026 Cedar LP K-1",
			URI:           "file:///Users/alice/vault/CANARY_K1_URI.pdf",
			SHA256:        sha,
			EffectiveDate: "2026-04-15",
			TaxYear:       2026,
			LinkedRefs:    []planning.AssetRef{"other:cedar-lp", "policy:pol-hidden"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(k1): %v", err)
	}
	if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt: "2026-04-15",
		Payload: planning.PrivateBusinessK1{
			ID:           "k1-cedar-2026",
			AssetID:      "cedar-lp",
			TaxYear:      2026,
			EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
			Status:       planning.PrivateBusinessK1StatusFinal,
			ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			Items: planning.PrivateBusinessK1Items{
				OrdinaryBusinessIncome: cpaUSD(t, "48250.50"),
				Distributions:          cpaUSD(t, "15000.00"),
			},
			DocumentRefIDs: []string{"doc-k1-2026"},
		},
	}); err != nil {
		t.Fatalf("SavePrivateBusinessK1: %v", err)
	}
	zero := cpaUSD(t, "0.00")
	if _, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2026-01-15",
		Payload: planning.TaxYearPosition{
			TaxYear:      2026,
			FilingStatus: planning.TaxYearFilingStatusSingle,
			PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
				ReturnFiled: true,
				AGI:         cpaUSD(t, "120000.00"),
				TotalTax:    cpaUSD(t, "20000.00"),
			},
			Carryforwards: &planning.TaxYearCarryforwards{
				ShortTermCapitalLoss: &zero,
				LongTermCapitalLoss:  &zero,
			},
			EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
				{
					ID:           "fed-q1",
					Jurisdiction: planning.TaxJurisdictionFederal,
					Quarter:      1,
					PaymentDate:  "2026-04-14",
					Amount:       cpaUSD(t, "5000.00"),
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveTaxYearPosition: %v", err)
	}

	cpaPkt, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:      "2026-06-20",
		TaxYear:   2026,
		ViewScope: planning.ViewScopeCPA,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(cpa): %v", err)
	}
	if cpaPkt.TaxYearPosition == nil {
		t.Fatalf("expected embedded TaxYearPosition in CPA packet")
	}
	if cpaPkt.TaxYearPosition.Payments.FederalEstimatedTotal != cpaUSD(t, "5000.00") {
		t.Fatalf("TaxYearPosition.Payments.FederalEstimatedTotal = %s, want 5000.00", cpaPkt.TaxYearPosition.Payments.FederalEstimatedTotal)
	}
	if len(cpaPkt.TaxYearPosition.PrivateBusinesses.Assets) != 1 ||
		cpaPkt.TaxYearPosition.PrivateBusinesses.Totals.OrdinaryBusinessIncome != cpaUSD(t, "48250.50") {
		t.Fatalf("unexpected PrivateBusinesses in CPA packet: %+v", cpaPkt.TaxYearPosition.PrivateBusinesses)
	}
	rawCPA, err := json.Marshal(cpaPkt)
	if err != nil {
		t.Fatalf("Marshal(cpaPkt): %v", err)
	}
	for _, secret := range []string{"CANARY_K1_URI", "pol-hidden", "POL-HIDDEN-999", "CANARY_TAX_CUSTODY_NOTE"} {
		if bytes.Contains(rawCPA, []byte(secret)) {
			t.Fatalf("CPA packet leaked redacted value %q: %s", secret, string(rawCPA))
		}
	}
	// Verify K-1 doc retained allowed other:cedar-lp ref while stripping hidden policy:pol-hidden ref.
	if len(cpaPkt.TaxYearPosition.Documents) != 1 || len(cpaPkt.TaxYearPosition.Documents[0].LinkedRefs) != 1 ||
		cpaPkt.TaxYearPosition.Documents[0].LinkedRefs[0] != "other:cedar-lp" {
		t.Fatalf("unexpected redacted TaxYearPosition.Documents: %+v", cpaPkt.TaxYearPosition.Documents)
	}

	// Restricted scopes where tax-year-position & private-business-k1 are policy-omitted must
	// omit TaxYearPosition completely (zero-existence-oracle).
	for _, scope := range []planning.ViewScope{planning.ViewScopeInsuranceBroker, planning.ViewScopeEstateAttorney, planning.ViewScopeExecutor} {
		rpkt, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
			AsOf:      "2026-06-20",
			TaxYear:   2026,
			ViewScope: scope,
		})
		if err != nil {
			t.Fatalf("BuildCPAPacket(%s): %v", scope, err)
		}
		if rpkt.TaxYearPosition != nil {
			t.Fatalf("scope %q leaked TaxYearPosition: %+v", scope, rpkt.TaxYearPosition)
		}
	}
}
