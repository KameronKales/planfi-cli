package planning

import (
	"math"
	"math/big"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
)

func TestStandingAuthMaterialityGrossBalanceSheetDelta(t *testing.T) {
	mkBS := func(accts ...MonthlyCloseBalanceSheetAccount) MonthlyCloseBalanceSheet {
		return MonthlyCloseBalanceSheet{
			AsOf:     "2026-06-05",
			Currency: "USD",
			Accounts: accts,
		}
	}

	t.Run("identical accounts including unchanged unknown yields zero", func(t *testing.T) {
		accts := []MonthlyCloseBalanceSheetAccount{
			{Sleeve: "cash", Source: "bank", ID: "checking", Value: KnownBalance(USDFromCents(12345_67))},
			{Sleeve: "realEstate", Source: "property", ID: "home-1", Value: Balance{}, MissingReason: "no appraisal"},
		}
		got := computeGrossBalanceSheetDelta(mkBS(accts...), mkBS(accts...))
		v, ok := got.Value()
		if !ok || v.Cents() != 0 {
			t.Fatalf("computeGrossBalanceSheetDelta identical = (%v, %t), want ($0.00, true)", v, ok)
		}
	})

	t.Run("Case F3 cross-account offset sums unsigned gross magnitude", func(t *testing.T) {
		pre := mkBS(
			MonthlyCloseBalanceSheetAccount{Sleeve: "cash", Source: "bank", ID: "checking", Value: KnownBalance(USDFromCents(10000_00))},
			MonthlyCloseBalanceSheetAccount{Sleeve: "investments", Source: "brokerage", ID: "taxable", Value: KnownBalance(USDFromCents(50000_00))},
		)
		// Checking +$200.00, Brokerage -$195.00 => net +$5.00, gross $395.00!
		post := mkBS(
			MonthlyCloseBalanceSheetAccount{Sleeve: "cash", Source: "bank", ID: "checking", Value: KnownBalance(USDFromCents(10200_00))},
			MonthlyCloseBalanceSheetAccount{Sleeve: "investments", Source: "brokerage", ID: "taxable", Value: KnownBalance(USDFromCents(49805_00))},
		)
		got := computeGrossBalanceSheetDelta(pre, post)
		v, ok := got.Value()
		if !ok || v.Cents() != 395_00 {
			t.Fatalf("computeGrossBalanceSheetDelta offset = (%v, %t), want ($395.00, true)", v, ok)
		}
	})

	t.Run("added and removed known accounts sum unsigned magnitudes", func(t *testing.T) {
		pre := mkBS(
			MonthlyCloseBalanceSheetAccount{Sleeve: "cash", Source: "bank", ID: "old-acct", Value: KnownBalance(USDFromCents(-125_50))},
		)
		post := mkBS(
			MonthlyCloseBalanceSheetAccount{Sleeve: "cash", Source: "bank", ID: "new-acct", Value: KnownBalance(USDFromCents(310_25))},
		)
		got := computeGrossBalanceSheetDelta(pre, post)
		v, ok := got.Value()
		if !ok || v.Cents() != 435_75 {
			t.Fatalf("computeGrossBalanceSheetDelta add/remove = (%v, %t), want ($435.75, true)", v, ok)
		}
	})

	t.Run("unknown on changed added or removed account fails closed to unknown never zero", func(t *testing.T) {
		cases := []struct {
			name string
			pre  MonthlyCloseBalanceSheet
			post MonthlyCloseBalanceSheet
		}{
			{
				name: "pre unknown post known",
				pre:  mkBS(MonthlyCloseBalanceSheetAccount{Sleeve: "investments", Source: "brokerage", ID: "brok-1", Value: Balance{}, MissingReason: "missing fx"}),
				post: mkBS(MonthlyCloseBalanceSheetAccount{Sleeve: "investments", Source: "brokerage", ID: "brok-1", Value: KnownBalance(USDFromCents(1000_00))}),
			},
			{
				name: "pre known post unknown",
				pre:  mkBS(MonthlyCloseBalanceSheetAccount{Sleeve: "investments", Source: "brokerage", ID: "brok-1", Value: KnownBalance(USDFromCents(1000_00))}),
				post: mkBS(MonthlyCloseBalanceSheetAccount{Sleeve: "investments", Source: "brokerage", ID: "brok-1", Value: Balance{}, MissingReason: "stale quote"}),
			},
			{
				name: "added unknown account",
				pre:  mkBS(),
				post: mkBS(MonthlyCloseBalanceSheetAccount{Sleeve: "cash", Source: "bank", ID: "eur-1", Value: Balance{}, MissingReason: "missing EUR/USD rate"}),
			},
			{
				name: "removed unknown account",
				pre:  mkBS(MonthlyCloseBalanceSheetAccount{Sleeve: "cash", Source: "bank", ID: "eur-1", Value: Balance{}, MissingReason: "missing EUR/USD rate"}),
				post: mkBS(),
			},
			{
				name: "both unknown but modified date",
				pre:  mkBS(MonthlyCloseBalanceSheetAccount{Sleeve: "cash", Source: "bank", ID: "eur-1", Date: "2026-05-01", Value: Balance{}, MissingReason: "missing fx"}),
				post: mkBS(MonthlyCloseBalanceSheetAccount{Sleeve: "cash", Source: "bank", ID: "eur-1", Date: "2026-06-01", Value: Balance{}, MissingReason: "missing fx"}),
			},
			{
				name: "int64 overflow fails closed to unknown",
				pre:  mkBS(MonthlyCloseBalanceSheetAccount{Sleeve: "cash", Source: "bank", ID: "a", Value: KnownBalance(USDFromCents(-math.MaxInt64))}),
				post: mkBS(MonthlyCloseBalanceSheetAccount{Sleeve: "cash", Source: "bank", ID: "a", Value: KnownBalance(USDFromCents(math.MaxInt64))}),
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := computeGrossBalanceSheetDelta(tc.pre, tc.post)
				if v, ok := got.Value(); ok {
					t.Fatalf("%s: got known %v, want unknown (never $0.00)", tc.name, v)
				}
			})
		}
	})
}

func mustParseUnitPrice(t *testing.T, s string) UnitPrice {
	t.Helper()
	p, err := ParseUnitPrice(s)
	if err != nil {
		t.Fatalf("ParseUnitPrice(%q): %v", s, err)
	}
	return p
}

func TestStandingAuthMaterialityHeldPositionQuoteDelta(t *testing.T) {
	ctx := t.Context()

	t.Run("Case F6 exact-cent held positions unheld zero and missing prior unknown", func(t *testing.T) {
		held := heldPositionQuoteState{
			sharesBySymbol: map[string]*big.Rat{
				"VTI":  big.NewRat(100, 1),
				"VXUS": big.NewRat(50, 1),
			},
			unquantified: map[string]bool{},
		}
		prior := map[string]UnitPrice{
			"VTI": mustParseUnitPrice(t, "250.00"),
		}
		now := time.Date(2026, 6, 5, 20, 0, 0, 0, time.UTC)

		// 100 VTI @ $250 -> $350 => $10,000.00
		gotBig := computeHeldPositionQuoteDelta(held, prior, []QuoteObservation{
			{Symbol: "VTI", Price: mustParseUnitPrice(t, "350.00"), AsOf: now, Source: "test"},
		})
		if v, ok := gotBig.Value(); !ok || v.Cents() != 10000_00 {
			t.Fatalf("VTI 250->350 = (%v, %t), want ($10000.00, true)", v, ok)
		}

		// 100 VTI @ $250 -> $250.30 => $30.00
		gotSmall := computeHeldPositionQuoteDelta(held, prior, []QuoteObservation{
			{Symbol: "VTI", Price: mustParseUnitPrice(t, "250.30"), AsOf: now, Source: "test"},
		})
		if v, ok := gotSmall.Value(); !ok || v.Cents() != 30_00 {
			t.Fatalf("VTI 250->250.30 = (%v, %t), want ($30.00, true)", v, ok)
		}

		// First quote on held VXUS (no prior quote) => unknown (never $0.00)
		gotMissingPrior := computeHeldPositionQuoteDelta(held, prior, []QuoteObservation{
			{Symbol: "VXUS", Price: mustParseUnitPrice(t, "60.00"), AsOf: now, Source: "test"},
		})
		if v, ok := gotMissingPrior.Value(); ok {
			t.Fatalf("held VXUS without prior quote = known %v, want unknown", v)
		}

		// Unheld BND (Q == 0) with no prior quote => $0.00
		gotUnheld := computeHeldPositionQuoteDelta(held, prior, []QuoteObservation{
			{Symbol: "BND", Price: mustParseUnitPrice(t, "72.50"), AsOf: now, Source: "test"},
		})
		if v, ok := gotUnheld.Value(); !ok || v.Cents() != 0 {
			t.Fatalf("unheld BND = (%v, %t), want ($0.00, true)", v, ok)
		}
	})

	t.Run("math/big.Rat fractional shares half-even rounding", func(t *testing.T) {
		now := time.Date(2026, 6, 5, 20, 0, 0, 0, time.UTC)
		// 0.5 shares @ $10.01 = $5.005 -> half-even rounds to $5.00 (500 cents).
		// 0.5 shares @ $10.03 = $5.015 -> half-even rounds to $5.02 (502 cents).
		// Delta = |502 - 500| = 2 cents ($0.02).
		held := heldPositionQuoteState{
			sharesBySymbol: map[string]*big.Rat{
				"HALF": big.NewRat(1, 2),
			},
			unquantified: map[string]bool{},
		}
		prior := map[string]UnitPrice{
			"HALF": mustParseUnitPrice(t, "10.01"),
		}
		got := computeHeldPositionQuoteDelta(held, prior, []QuoteObservation{
			{Symbol: "HALF", Price: mustParseUnitPrice(t, "10.03"), AsOf: now, Source: "test"},
		})
		if v, ok := got.Value(); !ok || v.Cents() != 2 {
			t.Fatalf("half-even tie delta = (%v, %t), want ($0.02, true)", v, ok)
		}

		// 1.5 shares @ $10.01 = $15.015 -> half-even rounds to $15.02 (1502 cents).
		// 1.5 shares @ $10.02 = $15.030 -> 1503 cents. Delta = $0.01.
		held2 := heldPositionQuoteState{
			sharesBySymbol: map[string]*big.Rat{
				"ONEHALF": big.NewRat(3, 2),
			},
			unquantified: map[string]bool{},
		}
		prior2 := map[string]UnitPrice{
			"ONEHALF": mustParseUnitPrice(t, "10.01"),
		}
		got2 := computeHeldPositionQuoteDelta(held2, prior2, []QuoteObservation{
			{Symbol: "ONEHALF", Price: mustParseUnitPrice(t, "10.02"), AsOf: now, Source: "test"},
		})
		if v, ok := got2.Value(); !ok || v.Cents() != 1 {
			t.Fatalf("1.5-share half-even delta = (%v, %t), want ($0.01, true)", v, ok)
		}
	})

	t.Run("end-to-end DB non-archived lots archived exclusion and unquantified fail-closed", func(t *testing.T) {
		h, _ := openStandingAuthTestHousehold(t, "memory")

		// Active brokerage account holding 100 VTI lot + 50 VXUS lot.
		_, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "taxable-main",
				Name:        "Taxable Main",
				Owners:      []string{"Alex"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-01",
				Balance:     KnownBalance(USDFromCents(28000_00)),
				Holdings: []InvestmentHolding{
					{
						Name:       "VTI",
						Symbol:     "VTI",
						Value:      USDFromCents(25000_00),
						AssetClass: RebalancingHoldingsAssetClassKindUsEquity,
						CostBasis:  saUSDPtr(20000_00),
						Lot:        &BrokerageLot{ID: "lot-vti-1", Acquired: "2025-01-10", Shares: 100},
					},
					{
						Name:       "VXUS",
						Symbol:     "VXUS",
						Value:      USDFromCents(3000_00),
						AssetClass: RebalancingHoldingsAssetClassKindUsEquity,
						CostBasis:  saUSDPtr(2800_00),
						Lot:        &BrokerageLot{ID: "lot-vxus-1", Acquired: "2025-01-10", Shares: 50},
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("SaveInvestmentAccount active: %v", err)
		}

		// Archived account holding QQQ must be ignored (Q == 0 for non-archived).
		arch, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "old-brok",
				Name:        "Old Brokerage",
				Owners:      []string{"Alex"},
				Institution: "Old",
				Kind:        "brokerage",
				AsOf:        "2026-01-01",
				Balance:     KnownBalance(USDFromCents(5000_00)),
				Holdings: []InvestmentHolding{
					{
						Name:       "QQQ",
						Symbol:     "QQQ",
						Value:      USDFromCents(5000_00),
						AssetClass: RebalancingHoldingsAssetClassKindUsEquity,
						CostBasis:  saUSDPtr(4000_00),
						Lot:        &BrokerageLot{ID: "lot-qqq-1", Acquired: "2024-01-10", Shares: 10},
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("SaveInvestmentAccount old: %v", err)
		}
		if _, err := h.ArchiveInvestmentAccount(ctx, "old-brok", arch.Revision); err != nil {
			t.Fatalf("ArchiveInvestmentAccount: %v", err)
		}

		// Statement-only holding without share lot (SPY) must fail closed to unknown.
		_, err = h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "ira-stmt",
				Name:        "IRA Statement",
				Owners:      []string{"Alex"},
				Institution: "Fidelity",
				Kind:        "traditional-ira",
				AsOf:        "2026-06-01",
				Balance:     KnownBalance(USDFromCents(10000_00)),
				Holdings: []InvestmentHolding{
					{
						Name:       "SPY",
						Symbol:     "SPY",
						Value:      USDFromCents(10000_00),
						AssetClass: RebalancingHoldingsAssetClassKindUsEquity,
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("SaveInvestmentAccount stmt: %v", err)
		}

		// Save prior quote for VTI and SPY only (NOT VXUS, NOT QQQ).
		priorAt := time.Date(2026, 6, 1, 20, 0, 0, 0, time.UTC)
		if _, err := h.SaveQuotes(ctx, []QuoteObservation{
			{Symbol: "VTI", Price: mustParseUnitPrice(t, "250.00"), AsOf: priorAt, Source: "test"},
			{Symbol: "SPY", Price: mustParseUnitPrice(t, "500.00"), AsOf: priorAt, Source: "test"},
		}); err != nil {
			t.Fatalf("SaveQuotes prior: %v", err)
		}

		nextAt := time.Date(2026, 6, 5, 20, 0, 0, 0, time.UTC)
		err = h.db.View(ctx, func(tx household.Reader) error {
			// VTI 250.00 -> 250.30 across 100 shares = $30.00
			vtiDelta, err := computeQuoteUpdateMaterialityTx(tx, []QuoteObservation{
				{Symbol: "VTI", Price: mustParseUnitPrice(t, "250.30"), AsOf: nextAt, Source: "test"},
			})
			if err != nil {
				return err
			}
			if v, ok := vtiDelta.Value(); !ok || v.Cents() != 30_00 {
				t.Fatalf("VTI db delta = (%v, %t), want ($30.00, true)", v, ok)
			}

			// QQQ only held in archived account -> $0.00
			qqqDelta, err := computeQuoteUpdateMaterialityTx(tx, []QuoteObservation{
				{Symbol: "QQQ", Price: mustParseUnitPrice(t, "480.00"), AsOf: nextAt, Source: "test"},
			})
			if err != nil {
				return err
			}
			if v, ok := qqqDelta.Value(); !ok || v.Cents() != 0 {
				t.Fatalf("archived QQQ delta = (%v, %t), want ($0.00, true)", v, ok)
			}

			// Held VXUS without prior quote -> unknown
			vxusDelta, err := computeQuoteUpdateMaterialityTx(tx, []QuoteObservation{
				{Symbol: "VXUS", Price: mustParseUnitPrice(t, "62.00"), AsOf: nextAt, Source: "test"},
			})
			if err != nil {
				return err
			}
			if v, ok := vxusDelta.Value(); ok {
				t.Fatalf("held VXUS without prior = known %v, want unknown", v)
			}

			// Held SPY without share lot -> unknown (fail closed)
			spyDelta, err := computeQuoteUpdateMaterialityTx(tx, []QuoteObservation{
				{Symbol: "SPY", Price: mustParseUnitPrice(t, "510.00"), AsOf: nextAt, Source: "test"},
			})
			if err != nil {
				return err
			}
			if v, ok := spyDelta.Value(); ok {
				t.Fatalf("unquantified SPY = known %v, want unknown", v)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}

func TestStandingAuthMaterialityCumulativeUsageCarryover(t *testing.T) {
	ctx := t.Context()
	h, _ := openStandingAuthTestHousehold(t, "memory")
	seedStandingAuthEntities(t, h)

	grantPayload := sampleStandingAuthPayload("auth-carry")
	grantPayload.SnapshotDigest = ""
	grantPayload.Limits = map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
		StandingAuthClassImmaterialRestatement: {Single: saUSDPtr(50_00), Cumulative: saUSDPtr(75_00)},
		StandingAuthClassStatementIngestion:    {Single: saUSDPtr(15000_00), Cumulative: saUSDPtr(50000_00)},
	}
	rev1, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-01-01",
		Payload:     grantPayload,
	})
	if err != nil {
		t.Fatalf("SaveStandingAuthorization rev1: %v", err)
	}

	// Narrow to rev 2 (cumulative 75 -> 45).
	narrowed := cloneStandingAuthorization(rev1.Payload)
	narrowed.Limits[StandingAuthClassImmaterialRestatement] = StandingAuthorizationClassLimit{
		Single:     saUSDPtr(45_00),
		Cumulative: saUSDPtr(45_00),
	}
	rev2, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt:      "2026-06-02",
		ExpectedRevision: rev1.Revision,
		Payload:          narrowed,
	})
	if err != nil {
		t.Fatalf("SaveStandingAuthorization rev2: %v", err)
	}

	evDigest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
	err = h.db.Update(ctx, func(tx household.Writer) error {
		// Usage under rev 1 in immaterial_restatement 2026-06: $30.00
		if _, err := recordStandingAuthorizationUsageTx(tx, now, StandingAuthorizationUsage{
			GrantID:        "auth-carry",
			GrantRevision:  rev1.Revision,
			PeriodKey:      "2026-06",
			ActorID:        "agent:closer",
			OperationClass: StandingAuthClassImmaterialRestatement,
			OperationName:  "restate-month",
			IdempotencyKey: "op-1",
			AbsImpact:      USDFromCents(30_00),
			EvidenceDigest: evDigest,
			RecordedAsOf:   "2026-06-01",
		}, "", "", ""); err != nil {
			return err
		}
		// Usage under rev 2 in immaterial_restatement 2026-06: $10.00
		if _, err := recordStandingAuthorizationUsageTx(tx, now, StandingAuthorizationUsage{
			GrantID:        "auth-carry",
			GrantRevision:  rev2.Revision,
			PeriodKey:      "2026-06",
			ActorID:        "agent:closer",
			OperationClass: StandingAuthClassImmaterialRestatement,
			OperationName:  "restate-month",
			IdempotencyKey: "op-2",
			AbsImpact:      USDFromCents(10_00),
			EvidenceDigest: evDigest,
			RecordedAsOf:   "2026-06-05",
		}, "", "", ""); err != nil {
			return err
		}
		// Usage in DIFFERENT class statement_ingestion 2026-06: $12,000.00 (must stay isolated!)
		if _, err := recordStandingAuthorizationUsageTx(tx, now, StandingAuthorizationUsage{
			GrantID:        "auth-carry",
			GrantRevision:  rev2.Revision,
			PeriodKey:      "2026-06",
			ActorID:        "agent:bookkeeper",
			OperationClass: StandingAuthClassStatementIngestion,
			OperationName:  "import-bank-statement",
			IdempotencyKey: "stmt-1",
			AbsImpact:      USDFromCents(12000_00),
			EvidenceDigest: evDigest,
			RecordedAsOf:   "2026-06-05",
		}, "", "", ""); err != nil {
			return err
		}
		// Usage in DIFFERENT period 2026-07: $25.00 (must stay isolated!)
		if _, err := recordStandingAuthorizationUsageTx(tx, now, StandingAuthorizationUsage{
			GrantID:        "auth-carry",
			GrantRevision:  rev2.Revision,
			PeriodKey:      "2026-07",
			ActorID:        "agent:closer",
			OperationClass: StandingAuthClassImmaterialRestatement,
			OperationName:  "restate-month",
			IdempotencyKey: "op-july",
			AbsImpact:      USDFromCents(25_00),
			EvidenceDigest: evDigest,
			RecordedAsOf:   "2026-07-02",
		}, "", "", ""); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("record usages: %v", err)
	}

	err = h.db.View(ctx, func(tx household.Reader) error {
		// Sum across rev 1 + rev 2 for (auth-carry, immaterial_restatement, 2026-06) = $40.00
		sumAll, err := sumStandingAuthCumulativeUsageTx(tx, "auth-carry", StandingAuthClassImmaterialRestatement, "2026-06", "")
		if err != nil {
			return err
		}
		if sumAll.Cmp(big.NewInt(40_00)) != 0 {
			t.Fatalf("sumAll = %s, want 4000", sumAll.String())
		}

		// Excluding current idempotencyKey "op-1" on retry => $10.00
		sumRetry, err := sumStandingAuthCumulativeUsageTx(tx, "auth-carry", StandingAuthClassImmaterialRestatement, "2026-06", "op-1")
		if err != nil {
			return err
		}
		if sumRetry.Cmp(big.NewInt(10_00)) != 0 {
			t.Fatalf("sumRetry = %s, want 1000", sumRetry.String())
		}

		// Isolated statement_ingestion bucket = $12,000.00
		sumStmt, err := sumStandingAuthCumulativeUsageTx(tx, "auth-carry", StandingAuthClassStatementIngestion, "2026-06", "")
		if err != nil {
			return err
		}
		if sumStmt.Cmp(big.NewInt(12000_00)) != 0 {
			t.Fatalf("sumStmt = %s, want 1200000", sumStmt.String())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
