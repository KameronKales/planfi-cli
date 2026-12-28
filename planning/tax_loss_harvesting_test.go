package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func mustUnitPrice(t *testing.T, s string) planning.UnitPrice {
	t.Helper()
	p, err := planning.ParseUnitPrice(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func mustShares(t *testing.T, s string) planning.ShareQuantity {
	t.Helper()
	q, err := planning.ParseShareQuantity(s)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func hasDiagnostic(issues []planning.TaxLossHarvestingDiagnostic, scope, code, accountID, lotID, symbol string) bool {
	return slices.ContainsFunc(issues, func(d planning.TaxLossHarvestingDiagnostic) bool {
		return d.Scope == scope && d.Code == code && d.AccountID == accountID && d.LotID == lotID && d.Symbol == symbol
	})
}

func TestScreenTaxLossHarvestingBaselineA1(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	usd := planning.USDFromCents
	price80 := mustUnitPrice(t, "80.00")

	// Open taxable brokerage with $1,000.00 cash on 2025-06-01, buy 10 DEMO @ $100,
	// then reinvest an $85 DRIP into 1 DEMO @ $85 on 2026-11-20.
	taxable, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "taxable-main",
			Name:        "Taxable Main",
			Owners:      []string{"Alex"},
			Institution: "Example Brokerage",
			Kind:        "brokerage",
			AsOf:        "2025-06-01",
			Balance:     planning.KnownBalance(usd(100000)),
			Holdings: []planning.InvestmentHolding{
				{Name: "Settled USD cash", AssetClass: "cash", Value: usd(100000)},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	taxable, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  "taxable-main",
		Revision: taxable.Revision,
		Trade: planning.BrokerageTrade{
			ID:     "buy-1",
			Date:   "2025-06-01",
			Side:   "buy",
			Symbol: "DEMO",
			Shares: 10,
			Price:  usd(10000),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	taxable, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  "taxable-main",
		Revision: taxable.Revision,
		Dividend: planning.BrokerageDividend{
			ID:     "div-1",
			Date:   "2026-11-20",
			Symbol: "DEMO",
			Amount: usd(8500),
			Reinvestment: &planning.BrokerageReinvestment{
				Shares: 1,
				Price:  usd(8500),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Roth IRA statement on 2026-11-20 reporting a DEMO purchase on 2026-11-18.
	roth, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "roth-main",
			Name:        "Roth Main",
			Owners:      []string{"Alex"},
			Institution: "Example IRA",
			Kind:        "roth-ira",
			AsOf:        "2026-11-20",
			Balance:     planning.KnownBalance(usd(8500)),
			Holdings: []planning.InvestmentHolding{
				{
					Name:                "DEMO",
					Symbol:              "DEMO",
					AssetClass:          "us_equity",
					Value:               usd(8500),
					RecentPurchaseDates: []string{"2026-11-18"},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	quoteTime := time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC)
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "DEMO", Price: price80, AsOf: quoteTime, Source: "example-feed"},
	}); err != nil {
		t.Fatal(err)
	}

	// First screen on Dec 1: older Nov 20 brokerage statement makes grossLoss unknown.
	initial, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
	if err != nil {
		t.Fatal(err)
	}
	if initial.AsOf != "2026-12-01" || initial.LookbackFrom != "2026-11-01" || initial.ForwardWindowThrough != "2026-12-31" {
		t.Fatalf("unexpected window: %+v", initial)
	}
	if initial.ValuationStatus != "incomplete" || initial.PurchaseCoverage != "saved_same_symbol_only" {
		t.Fatalf("unexpected status/coverage: %+v", initial)
	}
	if _, known := initial.GrossLoss.Value(); known {
		t.Fatalf("expected unknown grossLoss with older brokerage statement, got %+v", initial.GrossLoss)
	}
	if !hasDiagnostic(initial.Issues, "valuation", "older_statement", "taxable-main", "", "") ||
		!hasDiagnostic(initial.Issues, "purchases", "older_statement", "roth-main", "", "") {
		t.Fatalf("expected older_statement diagnostics, got %+v", initial.Issues)
	}
	if len(initial.Candidates) != 2 {
		t.Fatalf("expected 2 candidates, got %d: %+v", len(initial.Candidates), initial.Candidates)
	}
	oldLot := initial.Candidates[0]
	if oldLot.AccountID != "taxable-main" || oldLot.LotID != "buy-1" || oldLot.StatementAsOf != "2026-11-20" ||
		oldLot.Term != "long" || oldLot.MarketValue.Cents() != 80000 || oldLot.CostBasis.Cents() != 100000 ||
		oldLot.UnrealizedGainLoss.Cents() != -20000 || oldLot.LookbackClearsOn != "2026-12-21" {
		t.Fatalf("unexpected oldLot: %+v", oldLot)
	}
	if len(oldLot.Conflicts) != 2 ||
		oldLot.Conflicts[0].Date != "2026-11-18" || oldLot.Conflicts[0].AccountID != "roth-main" ||
		oldLot.Conflicts[0].AccountKind != "roth-ira" || oldLot.Conflicts[0].Source != "reported_date" ||
		oldLot.Conflicts[0].PotentialTreatment != "ira_permanent_disallowance" ||
		oldLot.Conflicts[1].Date != "2026-11-20" || oldLot.Conflicts[1].AccountID != "taxable-main" ||
		oldLot.Conflicts[1].AccountKind != "brokerage" || oldLot.Conflicts[1].Source != "drip" ||
		oldLot.Conflicts[1].EventID != "div-1" || oldLot.Conflicts[1].PotentialTreatment != "taxable_deferral" {
		t.Fatalf("unexpected oldLot conflicts: %+v", oldLot.Conflicts)
	}
	dripLot := initial.Candidates[1]
	if dripLot.LotID != "div-1" || dripLot.Term != "short" || dripLot.MarketValue.Cents() != 8000 ||
		dripLot.CostBasis.Cents() != 8500 || dripLot.UnrealizedGainLoss.Cents() != -500 ||
		dripLot.LookbackClearsOn != "2026-12-19" {
		t.Fatalf("unexpected dripLot: %+v", dripLot)
	}
	if len(dripLot.Conflicts) != 1 || dripLot.Conflicts[0].AccountID != "roth-main" ||
		dripLot.Conflicts[0].PotentialTreatment != "ira_permanent_disallowance" {
		t.Fatalf("unexpected dripLot conflicts: %+v", dripLot.Conflicts)
	}

	// Save reconciled Dec 1 closing statements for both accounts.
	decTaxable := taxable.Account
	decTaxable.AsOf = "2026-12-01"
	decTaxable.Balance = planning.KnownBalance(usd(88000))
	for i := range decTaxable.Holdings {
		if decTaxable.Holdings[i].Lot != nil {
			if decTaxable.Holdings[i].Lot.ID == "buy-1" {
				decTaxable.Holdings[i].Value = usd(80000)
			} else if decTaxable.Holdings[i].Lot.ID == "div-1" {
				decTaxable.Holdings[i].Value = usd(8000)
			}
		}
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account:         decTaxable,
		Revision:        taxable.Revision,
		ReconcileTrades: true,
	}); err != nil {
		t.Fatal(err)
	}
	decRoth := roth.Account
	decRoth.AsOf = "2026-12-01"
	decRoth.Balance = planning.KnownBalance(usd(8000))
	decRoth.Holdings[0].Value = usd(8000)
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account:  decRoth,
		Revision: roth.Revision,
	}); err != nil {
		t.Fatal(err)
	}

	// Repeat screen on Dec 1: complete valuation with known $205.00 grossLoss.
	complete, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
	if err != nil {
		t.Fatal(err)
	}
	if complete.ValuationStatus != "complete" || len(complete.Issues) != 0 {
		t.Fatalf("expected complete with no issues, got status=%s issues=%+v", complete.ValuationStatus, complete.Issues)
	}
	gotLoss, known := complete.GrossLoss.Value()
	if !known || gotLoss.Cents() != 20500 {
		t.Fatalf("expected known $205.00 grossLoss, got %+v", complete.GrossLoss)
	}
}

func TestScreenTaxLossHarvestingWindowBoundariesA2(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	quoteTime := time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name          string
		buyDate       string
		wantConflicts int
		wantClearsOn  string
	}{
		{"oct31_outside", "2026-10-31", 0, ""},
		{"nov01_inside", "2026-11-01", 1, "2026-12-02"},
		{"dec01_inside", "2026-12-01", 1, "2027-01-01"},
		{"dec02_future_unseen", "2026-12-02", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, err := planning.WithStore(memory.New())
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// Primary taxable account with old lot at $200 loss, plus a future Dec 5 revision as control.
			basis := usd(100000)
			main, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "taxable-main",
					Name:        "Taxable Main",
					Owners:      []string{"Alex"},
					Institution: "Example",
					Kind:        "brokerage",
					AsOf:        "2026-12-01",
					Balance:     planning.KnownBalance(usd(80000)),
					Holdings: []planning.InvestmentHolding{
						{Name: "Settled cash", AssetClass: "cash", Value: usd(0)},
						{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(80000), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "old-lot", Acquired: "2025-01-10", Shares: 10}},
					},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			// Future revision on Dec 5 removes old-lot (must not affect Dec 1 screen).
			futureMain := main.Account
			futureMain.AsOf = "2026-12-05"
			futureMain.Balance = planning.KnownBalance(usd(0))
			futureMain.Holdings = []planning.InvestmentHolding{{Name: "Settled cash", AssetClass: "cash", Value: usd(0)}}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: futureMain, Revision: main.Revision}); err != nil {
				t.Fatal(err)
			}

			// Second brokerage account with the boundary purchase (and an unrelated symbol purchase).
			other, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "taxable-second",
					Name:        "Taxable Second",
					Owners:      []string{"Alex"},
					Institution: "Example 2",
					Kind:        "brokerage",
					AsOf:        "2026-10-01",
					Balance:     planning.KnownBalance(usd(20000)),
					Holdings:    []planning.InvestmentHolding{{Name: "Settled cash", AssetClass: "cash", Value: usd(20000)}},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			// Control purchase of different symbol OTHER on Nov 15.
			if tc.buyDate >= "2026-11-15" {
				other, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
					Account: "taxable-second", Revision: other.Revision,
					Trade: planning.BrokerageTrade{ID: "ctrl-other", Date: "2026-11-15", Side: "buy", Symbol: "OTHER", Shares: 1, Price: usd(5000)},
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			other, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
				Account: "taxable-second", Revision: other.Revision,
				Trade: planning.BrokerageTrade{ID: "second-buy", Date: tc.buyDate, Side: "buy", Symbol: "DEMO", Shares: 1, Price: usd(8000)},
			})
			if err != nil {
				t.Fatal(err)
			}
			// Ensure taxable-second has a Dec 1 statement if buyDate < Dec 1 so valuation is complete.
			if tc.buyDate < "2026-12-01" {
				decSecond := other.Account
				decSecond.AsOf = "2026-12-01"
				if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: decSecond, Revision: other.Revision, ReconcileTrades: true}); err != nil {
					t.Fatal(err)
				}
			}

			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
				{Symbol: "DEMO", Price: mustUnitPrice(t, "80.00"), AsOf: quoteTime, Source: "feed"},
				{Symbol: "OTHER", Price: mustUnitPrice(t, "50.00"), AsOf: quoteTime, Source: "feed"},
			}); err != nil {
				t.Fatal(err)
			}

			res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Candidates) != 1 || res.Candidates[0].LotID != "old-lot" || res.Candidates[0].UnrealizedGainLoss.Cents() != -20000 {
				t.Fatalf("unexpected candidates: %+v", res.Candidates)
			}
			c := res.Candidates[0]
			if len(c.Conflicts) != tc.wantConflicts || c.LookbackClearsOn != tc.wantClearsOn {
				t.Fatalf("got %d conflicts (clears=%q), want %d (clears=%q): %+v", len(c.Conflicts), c.LookbackClearsOn, tc.wantConflicts, tc.wantClearsOn, c.Conflicts)
			}
		})
	}

	// Verify earlier statement-only evidence within window AND same-day correction replacement.
	t.Run("earlier_statement_and_correction", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		basis := usd(10000)
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "taxable", Name: "Taxable", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
				Balance: planning.KnownBalance(usd(8000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(8000), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "lot-1", Acquired: "2025-01-01", Shares: 1}},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		// Rev 1 on Nov 15 reports purchase on Nov 05; Rev 2 correction on Nov 15 replaces it with Nov 10;
		// Rev 3 on Dec 01 has no DEMO holding (sold out). Nov 10 must survive, Nov 05 must NOT.
		r1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "ira", Name: "IRA", Owners: []string{"Alex"}, Institution: "Ex", Kind: "roth-ira", AsOf: "2026-11-15",
				Balance: planning.KnownBalance(usd(8000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(8000), RecentPurchaseDates: []string{"2026-11-05"}},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		r2, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Revision: r1.Revision,
			Account: planning.InvestmentAccount{
				ID: "ira", Name: "IRA", Owners: []string{"Alex"}, Institution: "Ex", Kind: "roth-ira", AsOf: "2026-11-15",
				Balance: planning.KnownBalance(usd(8000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(8000), RecentPurchaseDates: []string{"2026-11-10"}},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Revision: r2.Revision,
			Account: planning.InvestmentAccount{
				ID: "ira", Name: "IRA", Owners: []string{"Alex"}, Institution: "Ex", Kind: "roth-ira", AsOf: "2026-12-01",
				Balance:  planning.KnownBalance(usd(8000)),
				Holdings: []planning.InvestmentHolding{{Name: "Cash", AssetClass: "cash", Value: usd(8000)}},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "DEMO", Price: mustUnitPrice(t, "80.00"), AsOf: quoteTime, Source: "feed"},
		}); err != nil {
			t.Fatal(err)
		}
		res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Candidates) != 1 || len(res.Candidates[0].Conflicts) != 1 || res.Candidates[0].Conflicts[0].Date != "2026-11-10" {
			t.Fatalf("expected single corrected Nov 10 conflict, got %+v", res.Candidates)
		}
	})
}

func TestScreenTaxLossHarvestingSelfExclusionAndEventsA3(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	quoteTime := time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC)

	setupBase := func(t *testing.T, cashCents int64) (*planning.Household, planning.InvestmentAccountDetail) {
		t.Helper()
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close() })
		acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "broker-a", Name: "Broker A", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-11-21",
				Balance:  planning.KnownBalance(usd(cashCents)),
				Holdings: []planning.InvestmentHolding{{Name: "Settled cash", AssetClass: "cash", Value: usd(cashCents)}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		acct, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
			Account: "broker-a", Revision: acct.Revision,
			Trade: planning.BrokerageTrade{ID: "buy-1", Date: "2026-11-21", Side: "buy", Symbol: "DEMO", Shares: 1, Price: usd(10000)},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "DEMO", Price: mustUnitPrice(t, "80.00"), AsOf: quoteTime, Source: "feed"},
		}); err != nil {
			t.Fatal(err)
		}
		return h, acct
	}

	t.Run("self_lot_only", func(t *testing.T) {
		h, _ := setupBase(t, 10000)
		res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Candidates) != 1 {
			t.Fatalf("expected 1 candidate, got %+v", res.Candidates)
		}
		c := res.Candidates[0]
		if c.UnrealizedGainLoss.Cents() != -2000 || c.Term != "short" || len(c.Conflicts) != 0 || c.LookbackClearsOn != "" {
			t.Fatalf("unexpected self-only candidate: %+v", c)
		}
	})

	t.Run("distinct_same_day_buy", func(t *testing.T) {
		h, acct := setupBase(t, 20000)
		if _, err := h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
			Account: "broker-a", Revision: acct.Revision,
			Trade: planning.BrokerageTrade{ID: "buy-2", Date: "2026-11-21", Side: "buy", Symbol: "DEMO", Shares: 1, Price: usd(10000)},
		}); err != nil {
			t.Fatal(err)
		}
		res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Candidates) != 2 {
			t.Fatalf("expected 2 candidates, got %+v", res.Candidates)
		}
		if len(res.Candidates[0].Conflicts) != 1 || res.Candidates[0].Conflicts[0].EventID != "buy-2" ||
			len(res.Candidates[1].Conflicts) != 1 || res.Candidates[1].Conflicts[0].EventID != "buy-1" {
			t.Fatalf("distinct same-day buys must flag each other: %+v", res.Candidates)
		}
	})

	t.Run("closed_drip_cash_div_and_split", func(t *testing.T) {
		h, acct := setupBase(t, 10000)
		// Cash-only dividend on Nov 22 (must NOT create a purchase).
		acct, err := h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
			Account: "broker-a", Revision: acct.Revision,
			Dividend: planning.BrokerageDividend{ID: "cash-div", Date: "2026-11-22", Symbol: "DEMO", Amount: usd(500)},
		})
		if err != nil {
			t.Fatal(err)
		}
		// 2-for-1 split on Nov 23 (must NOT create a purchase; buy-1 now has 2 shares, basis still $100).
		acct, err = h.PostBrokerageSplit(ctx, planning.PostBrokerageSplitRequest{
			Account: "broker-a", Revision: acct.Revision,
			Split: planning.BrokerageSplit{ID: "split-1", Date: "2026-11-23", Symbol: "DEMO", NewShares: 2, OldShares: 1},
		})
		if err != nil {
			t.Fatal(err)
		}
		// Quote adjusted to $40 so 2 shares = $80 vs $100 basis = -$20 loss.
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "DEMO", Price: mustUnitPrice(t, "40.00"), AsOf: quoteTime.Add(time.Second), Source: "feed"},
		}); err != nil {
			t.Fatal(err)
		}
		// Verify cash dividend and split create zero conflicts.
		clean, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if len(clean.Candidates) != 1 || len(clean.Candidates[0].Conflicts) != 0 {
			t.Fatalf("cash dividend and split must create zero conflicts: %+v", clean.Candidates)
		}

		// DRIP on Nov 24, then sold on Nov 26 (closed DRIP receipt must still be visible ONCE to buy-1).
		acct, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
			Account: "broker-a", Revision: acct.Revision,
			Dividend: planning.BrokerageDividend{
				ID: "drip-closed", Date: "2026-11-24", Symbol: "DEMO", Amount: usd(4500),
				Reinvestment: &planning.BrokerageReinvestment{Shares: 1, Price: usd(4500)},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
			Account: "broker-a", Revision: acct.Revision,
			Trade: planning.BrokerageTrade{ID: "sell-drip", Date: "2026-11-26", Side: "sell", Symbol: "DEMO", LotID: "drip-closed", Shares: 1, Price: usd(4200)},
		})
		if err != nil {
			t.Fatal(err)
		}
		after, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if len(after.Candidates) != 1 || len(after.Candidates[0].Conflicts) != 1 ||
			after.Candidates[0].Conflicts[0].Source != "drip" || after.Candidates[0].Conflicts[0].EventID != "drip-closed" {
			t.Fatalf("expected closed DRIP visible once, got %+v", after.Candidates)
		}
	})

	t.Run("full_in_kind_transfer_excludes_origin", func(t *testing.T) {
		h, acctA := setupBase(t, 10000)
		acctB, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "broker-b", Name: "Broker B", Owners: []string{"Alex"}, Institution: "Ex 2", Kind: "brokerage", AsOf: "2026-11-21",
				Balance: planning.KnownBalance(usd(0)),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.TransferBrokerageLot(ctx, planning.BrokerageLotTransferRequest{
			ID: "xfer-full", Date: "2026-11-25",
			FromAccount: "broker-a", ToAccount: "broker-b",
			FromRevision: acctA.Revision, ToRevision: acctB.Revision,
			LotID: "buy-1", Shares: planning.WholeShares(1), Price: usd(9000),
		}); err != nil {
			t.Fatal(err)
		}
		res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Candidates) != 1 || res.Candidates[0].AccountID != "broker-b" || res.Candidates[0].LotID != "xfer-full" {
			t.Fatalf("expected moved lot in broker-b, got %+v", res.Candidates)
		}
		if len(res.Candidates[0].Conflicts) != 0 {
			t.Fatalf("wholly moved lot must not flag its own original buy: %+v", res.Candidates[0].Conflicts)
		}
		if hasDiagnostic(res.Issues, "purchases", "ambiguous_acquisition", "broker-b", "xfer-full", "DEMO") {
			t.Fatalf("full transfer must not emit ambiguous_acquisition: %+v", res.Issues)
		}
	})

	t.Run("partial_in_kind_transfer_ambiguity", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		acctA, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "broker-a", Name: "Broker A", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-11-21",
				Balance:  planning.KnownBalance(usd(20000)),
				Holdings: []planning.InvestmentHolding{{Name: "Settled cash", AssetClass: "cash", Value: usd(20000)}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		acctA, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
			Account: "broker-a", Revision: acctA.Revision,
			Trade: planning.BrokerageTrade{ID: "buy-2sh", Date: "2026-11-21", Side: "buy", Symbol: "DEMO", Shares: 2, Price: usd(10000)},
		})
		if err != nil {
			t.Fatal(err)
		}
		acctB, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "broker-b", Name: "Broker B", Owners: []string{"Alex"}, Institution: "Ex 2", Kind: "brokerage", AsOf: "2026-11-21",
				Balance: planning.KnownBalance(usd(0)),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		// Partial transfer of 1 of 2 shares.
		if _, err := h.TransferBrokerageLot(ctx, planning.BrokerageLotTransferRequest{
			ID: "xfer-part", Date: "2026-11-25",
			FromAccount: "broker-a", ToAccount: "broker-b",
			FromRevision: acctA.Revision, ToRevision: acctB.Revision,
			LotID: "buy-2sh", Shares: planning.WholeShares(1), Price: usd(9000),
		}); err != nil {
			t.Fatal(err)
		}
		// Identifiable other purchase in Roth IRA must still be retained.
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "roth-main", Name: "Roth", Owners: []string{"Alex"}, Institution: "Ex IRA", Kind: "roth-ira", AsOf: "2026-12-01",
				Balance: planning.KnownBalance(usd(8000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(8000), RecentPurchaseDates: []string{"2026-11-18"}},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "DEMO", Price: mustUnitPrice(t, "80.00"), AsOf: quoteTime, Source: "feed"},
		}); err != nil {
			t.Fatal(err)
		}
		res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if !hasDiagnostic(res.Issues, "purchases", "ambiguous_acquisition", "broker-b", "xfer-part", "DEMO") ||
			!hasDiagnostic(res.Issues, "purchases", "ambiguous_acquisition", "broker-a", "buy-2sh", "DEMO") {
			t.Fatalf("expected ambiguous_acquisition diagnostics on partial transfer lots, got %+v", res.Issues)
		}
		if len(res.Candidates) != 2 {
			t.Fatalf("expected 2 candidates, got %+v", res.Candidates)
		}
		// Both lots retain the identifiable Roth purchase.
		for _, c := range res.Candidates {
			if !slices.ContainsFunc(c.Conflicts, func(f planning.TaxLossHarvestingConflict) bool {
				return f.AccountID == "roth-main" && f.PotentialTreatment == "ira_permanent_disallowance"
			}) {
				t.Fatalf("candidate %s/%s lost identifiable Roth conflict: %+v", c.AccountID, c.LotID, c.Conflicts)
			}
		}
		// Partially moved destination lot marks ambiguous origin as review_required.
		moved := res.Candidates[1]
		if !slices.ContainsFunc(moved.Conflicts, func(f planning.TaxLossHarvestingConflict) bool {
			return f.AccountID == "broker-a" && f.EventID == "buy-2sh" && f.PotentialTreatment == "review_required"
		}) {
			t.Fatalf("expected review_required origin conflict on partially moved lot: %+v", moved.Conflicts)
		}
	})

	t.Run("date_only_ambiguity_and_archived_account_receipt", func(t *testing.T) {
		h, acct := setupBase(t, 10000)
		// Add a separate statement-only DEMO holding with the same purchase date in broker-a.
		a := acct.Account
		a.AsOf = "2026-12-01"
		a.Balance = planning.KnownBalance(usd(16000))
		a.Holdings[1].Value = usd(8000)
		a.Holdings = append(a.Holdings, planning.InvestmentHolding{
			Name: "DEMO statement line", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(8000),
			RecentPurchaseDates: []string{"2026-11-21"},
		})
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: a, Revision: acct.Revision}); err != nil {
			t.Fatal(err)
		}
		// Also create a second brokerage with a buy on Nov 19, then archive it before Dec 1.
		arch, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "broker-old", Name: "Broker Old", Owners: []string{"Alex"}, Institution: "Ex Old", Kind: "brokerage", AsOf: "2026-11-19",
				Balance:  planning.KnownBalance(usd(10000)),
				Holdings: []planning.InvestmentHolding{{Name: "Settled cash", AssetClass: "cash", Value: usd(10000)}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		arch, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
			Account: "broker-old", Revision: arch.Revision,
			Trade: planning.BrokerageTrade{ID: "arch-buy", Date: "2026-11-19", Side: "buy", Symbol: "DEMO", Shares: 1, Price: usd(9000)},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.ArchiveInvestmentAccount(ctx, "broker-old", arch.Revision); err != nil {
			t.Fatal(err)
		}

		res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		// broker-old is archived so only broker-a/buy-1 is a candidate.
		if len(res.Candidates) != 1 || res.Candidates[0].AccountID != "broker-a" {
			t.Fatalf("unexpected candidates: %+v", res.Candidates)
		}
		if !hasDiagnostic(res.Issues, "purchases", "ambiguous_acquisition", "broker-a", "buy-1", "DEMO") {
			t.Fatalf("expected ambiguous_acquisition for same-account/symbol/day date-only mention: %+v", res.Issues)
		}
		// Archived account buy receipt must still flag, and ambiguous date-only mention must be review_required.
		c := res.Candidates[0]
		if len(c.Conflicts) != 2 ||
			c.Conflicts[0].AccountID != "broker-old" || c.Conflicts[0].EventID != "arch-buy" || c.Conflicts[0].PotentialTreatment != "taxable_deferral" ||
			c.Conflicts[1].AccountID != "broker-a" || c.Conflicts[1].Source != "reported_date" || c.Conflicts[1].PotentialTreatment != "review_required" {
			t.Fatalf("unexpected conflicts: %+v", c.Conflicts)
		}
	})
}

func TestScreenTaxLossHarvestingTermAndOwnershipA4(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents

	// Ordinary holding term: anniversary = short, anniversary + 1 day = long; inherited = long immediately.
	t.Run("holding_terms", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		basis := usd(10000)
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "taxable", Name: "Taxable", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-11-30",
				Balance: planning.KnownBalance(usd(16000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(8000), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "ord-lot", Acquired: "2025-12-01", Shares: 1}},
					{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(8000), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "inh-lot", Acquired: "2026-11-11", AcquisitionType: planning.BrokerageInherited, Shares: 1}},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		// On exact 1-year anniversary 2026-12-01: ord-lot is short, inh-lot (20 days) is long, and inh-lot does NOT create a wash conflict for ord-lot!
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "DEMO", Price: mustUnitPrice(t, "80.00"), AsOf: time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC), Source: "feed"},
		}); err != nil {
			t.Fatal(err)
		}
		anniv, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if len(anniv.Candidates) != 2 ||
			anniv.Candidates[0].LotID != "inh-lot" || anniv.Candidates[0].Term != "long" || len(anniv.Candidates[0].Conflicts) != 0 ||
			anniv.Candidates[1].LotID != "ord-lot" || anniv.Candidates[1].Term != "short" || len(anniv.Candidates[1].Conflicts) != 0 {
			t.Fatalf("unexpected anniversary result: %+v", anniv.Candidates)
		}
		// One calendar day later (2026-12-02): ord-lot flips short -> long.
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "DEMO", Price: mustUnitPrice(t, "80.00"), AsOf: time.Date(2026, 12, 2, 21, 0, 0, 0, time.UTC), Source: "feed"},
		}); err != nil {
			t.Fatal(err)
		}
		nextDay, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-02"})
		if err != nil {
			t.Fatal(err)
		}
		if len(nextDay.Candidates) != 2 || nextDay.Candidates[1].Term != "long" {
			t.Fatalf("expected ord-lot long on anniversary+1, got %+v", nextDay.Candidates)
		}
	})

	// Ownership and account kind classification matrix.
	for _, tc := range []struct {
		name          string
		candOwners    []string
		otherKind     string
		otherOwners   []string
		wantTreatment string
	}{
		{"same_owner_roth_case_insensitive", []string{"Alex"}, "roth-ira", []string{"alex"}, "ira_permanent_disallowance"},
		{"same_owner_traditional_ira", []string{"Alex"}, "traditional-ira", []string{"Alex"}, "ira_permanent_disallowance"},
		{"same_owner_401k", []string{"Alex"}, "401k", []string{"Alex"}, "review_required"},
		{"different_owner_roth", []string{"Alex"}, "roth-ira", []string{"Jordan"}, "review_required"},
		{"joint_brokerage_vs_single_roth", []string{"Alex", "Jordan"}, "roth-ira", []string{"Alex"}, "review_required"},
		{"same_owner_other_brokerage", []string{"Alex"}, "brokerage", []string{"Alex"}, "taxable_deferral"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, err := planning.WithStore(memory.New())
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			basis := usd(10000)
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "taxable-1", Name: "Taxable 1", Owners: tc.candOwners, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
					Balance: planning.KnownBalance(usd(8000)),
					Holdings: []planning.InvestmentHolding{
						{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(8000), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "lot-1", Acquired: "2025-01-01", Shares: 1}},
					},
				},
			}); err != nil {
				t.Fatal(err)
			}
			otherHoldings := []planning.InvestmentHolding{
				{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(8000), RecentPurchaseDates: []string{"2026-11-20"}},
			}
			if tc.otherKind == "brokerage" {
				otherBasis := usd(8000)
				otherHoldings = []planning.InvestmentHolding{
					{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(8000), CostBasis: &otherBasis, Lot: &planning.BrokerageLot{ID: "other-buy", Acquired: "2026-11-20", Shares: 1}},
				}
			}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "other-acct", Name: "Other", Owners: tc.otherOwners, Institution: "Ex 2", Kind: tc.otherKind, AsOf: "2026-12-01",
					Balance:  planning.KnownBalance(usd(8000)),
					Holdings: otherHoldings,
				},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
				{Symbol: "DEMO", Price: mustUnitPrice(t, "80.00"), AsOf: time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC), Source: "feed"},
			}); err != nil {
				t.Fatal(err)
			}
			res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Candidates) != 1 || res.Candidates[0].UnrealizedGainLoss.Cents() != -2000 {
				t.Fatalf("classification must never change gross position loss: %+v", res.Candidates)
			}
			if len(res.Candidates[0].Conflicts) != 1 || res.Candidates[0].Conflicts[0].PotentialTreatment != tc.wantTreatment {
				t.Fatalf("got conflicts %+v, want treatment %q", res.Candidates[0].Conflicts, tc.wantTreatment)
			}
			gross, ok := res.GrossLoss.Value()
			if !ok || gross.Cents() != 2000 {
				t.Fatalf("expected known $20.00 grossLoss, got %+v", res.GrossLoss)
			}
		})
	}
}

func TestScreenTaxLossHarvestingRoundingAndZeroBasisA5(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	quoteTime := time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC)

	// Two half-share lots with $10.07 basis at $20.13 quote -> $10.065 rounds half-up to $10.07 each -> no rows, known $0.00.
	t.Run("half_cent_rounding_per_lot", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		half := mustShares(t, "0.5")
		lotA := &planning.BrokerageLot{ID: "half-1", Acquired: "2025-01-01"}
		lotA.SetQuantity(half)
		lotB := &planning.BrokerageLot{ID: "half-2", Acquired: "2025-02-01"}
		lotB.SetQuantity(half)
		basis1007 := usd(1007)
		basisZero := usd(0)
		basisGain := usd(500)
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "taxable", Name: "Taxable", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
				Balance: planning.KnownBalance(usd(6040)),
				Holdings: []planning.InvestmentHolding{
					{Name: "HALF", Symbol: "HALF", AssetClass: "us_equity", Value: usd(1007), CostBasis: &basis1007, Lot: lotA},
					{Name: "HALF", Symbol: "HALF", AssetClass: "us_equity", Value: usd(1007), CostBasis: &basis1007, Lot: lotB},
					{Name: "HALF", Symbol: "HALF", AssetClass: "us_equity", Value: usd(2013), CostBasis: &basisZero, Lot: &planning.BrokerageLot{ID: "zero-basis", Acquired: "2025-03-01", Shares: 1}},
					{Name: "HALF", Symbol: "HALF", AssetClass: "us_equity", Value: usd(2013), CostBasis: &basisGain, Lot: &planning.BrokerageLot{ID: "gain-lot", Acquired: "2025-04-01", Shares: 1}},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "HALF", Price: mustUnitPrice(t, "20.13"), AsOf: quoteTime, Source: "feed"},
		}); err != nil {
			t.Fatal(err)
		}
		res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if res.ValuationStatus != "complete" || len(res.Candidates) != 0 || len(res.Issues) != 0 {
			t.Fatalf("expected 0 candidates and complete valuation, got %+v", res)
		}
		gross, ok := res.GrossLoss.Value()
		if !ok || gross.Cents() != 0 {
			t.Fatalf("expected known $0.00 grossLoss, got %+v", res.GrossLoss)
		}
	})

	// Single share at subcent $10.065 with $10.08 basis -> $10.07 mark and -$0.01 unrealizedGainLoss, known $0.01 grossLoss.
	t.Run("subcent_unit_price", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		basis1008 := usd(1008)
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "taxable", Name: "Taxable", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
				Balance: planning.KnownBalance(usd(1007)),
				Holdings: []planning.InvestmentHolding{
					{Name: "SUB", Symbol: "SUB", AssetClass: "us_equity", Value: usd(1007), CostBasis: &basis1008, Lot: &planning.BrokerageLot{ID: "lot-sub", Acquired: "2025-01-01", Shares: 1}},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "SUB", Price: mustUnitPrice(t, "10.065"), AsOf: quoteTime, Source: "feed"},
		}); err != nil {
			t.Fatal(err)
		}
		res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if res.ValuationStatus != "complete" || len(res.Candidates) != 1 {
			t.Fatalf("unexpected result: %+v", res)
		}
		c := res.Candidates[0]
		if c.MarketValue.Cents() != 1007 || c.UnrealizedGainLoss.Cents() != -1 || c.Quote.Price.String() != "10.065" {
			t.Fatalf("unexpected subcent candidate: %+v", c)
		}
		gross, ok := res.GrossLoss.Value()
		if !ok || gross.Cents() != 1 {
			t.Fatalf("expected known $0.01 grossLoss, got %+v", res.GrossLoss)
		}
	})
}

func TestScreenTaxLossHarvestingCompletenessAndQuotesA6(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	dec1 := time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC)

	seedEvaluable := func(t *testing.T, store household.Store) *planning.Household {
		t.Helper()
		h, err := planning.WithStore(store)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close() })
		basis := usd(10000)
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "good-acct", Name: "Good", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
				Balance: planning.KnownBalance(usd(8000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "GOOD", Symbol: "GOOD", AssetClass: "us_equity", Value: usd(8000), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "good-lot", Acquired: "2025-01-01", Shares: 1}},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "GOOD", Price: mustUnitPrice(t, "80.00"), AsOf: dec1, Source: "feed"},
		}); err != nil {
			t.Fatal(err)
		}
		return h
	}

	t.Run("missing_undated_stale_and_future_quotes", func(t *testing.T) {
		store := memory.New()
		h := seedEvaluable(t, store)

		basis := usd(10000)
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "sib-acct", Name: "Sibling", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
				Balance: planning.KnownBalance(usd(32000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "MISS", Symbol: "MISS", AssetClass: "us_equity", Value: usd(8000), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "lot-miss", Acquired: "2025-01-01", Shares: 1}},
					{Name: "LEGACY", Symbol: "LEGACY", AssetClass: "us_equity", Value: usd(8000), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "lot-legacy", Acquired: "2025-01-01", Shares: 1}},
					{Name: "STALE", Symbol: "STALE", AssetClass: "us_equity", Value: usd(8000), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "lot-stale", Acquired: "2025-01-01", Shares: 1}},
					{Name: "FUTURE", Symbol: "FUTURE", AssetClass: "us_equity", Value: usd(8000), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "lot-future", Acquired: "2025-01-01", Shares: 1}},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		// Write an undated legacy quote directly to storage for LEGACY.
		if err := store.Update(ctx, func(tx household.Writer) error {
			return storage.Put(tx, storage.K("quote", "LEGACY"), storage.Quote{Price: 80.0, AsOf: nil, Source: "legacy"})
		}); err != nil {
			t.Fatal(err)
		}
		staleTime := time.Date(2026, 11, 30, 21, 0, 0, 0, time.UTC)
		futureTime := time.Date(2026, 12, 2, 21, 0, 0, 0, time.UTC)
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "STALE", Price: mustUnitPrice(t, "80.00"), AsOf: staleTime, Source: "feed"},
			{Symbol: "FUTURE", Price: mustUnitPrice(t, "80.00"), AsOf: futureTime, Source: "feed"},
		}); err != nil {
			t.Fatal(err)
		}
		res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if res.ValuationStatus != "incomplete" || len(res.Candidates) != 1 || res.Candidates[0].LotID != "good-lot" {
			t.Fatalf("expected evaluable good-lot preserved with incomplete status, got %+v", res)
		}
		if _, known := res.GrossLoss.Value(); known {
			t.Fatalf("expected unknown grossLoss, got %+v", res.GrossLoss)
		}
		if !hasDiagnostic(res.Issues, "valuation", "missing_quote", "sib-acct", "lot-miss", "MISS") ||
			!hasDiagnostic(res.Issues, "valuation", "missing_quote", "sib-acct", "lot-legacy", "LEGACY") ||
			!hasDiagnostic(res.Issues, "valuation", "stale_quote", "sib-acct", "lot-stale", "STALE") ||
			!hasDiagnostic(res.Issues, "valuation", "future_quote", "sib-acct", "lot-future", "FUTURE") {
			t.Fatalf("missing expected quote diagnostics: %+v", res.Issues)
		}
		for _, d := range res.Issues {
			if d.Code == "stale_quote" && (d.QuoteAsOf == nil || !d.QuoteAsOf.Equal(staleTime)) {
				t.Fatalf("stale_quote missing observed timestamp: %+v", d)
			}
			if d.Code == "future_quote" && (d.QuoteAsOf == nil || !d.QuoteAsOf.Equal(futureTime)) {
				t.Fatalf("future_quote missing observed timestamp: %+v", d)
			}
		}

		// Overwrite GOOD's Dec 1 quote with a Dec 2 observation, then screen Dec 1 -> future_quote (no older quote recovered).
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "GOOD", Price: mustUnitPrice(t, "79.00"), AsOf: futureTime, Source: "feed"},
		}); err != nil {
			t.Fatal(err)
		}
		overwritten, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if len(overwritten.Candidates) != 0 || !hasDiagnostic(overwritten.Issues, "valuation", "future_quote", "good-acct", "good-lot", "GOOD") {
			t.Fatalf("expected future_quote after quote overwrite, got %+v", overwritten)
		}
	})

	t.Run("untracked_missing_basis_partial_and_undated", func(t *testing.T) {
		h := seedEvaluable(t, memory.New())
		// Statement-only US equity missing basis, partially itemized balance, and undated brokerage.
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "stmt-only", Name: "Stmt", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
				Balance: planning.KnownBalance(usd(10000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "SIB", Symbol: "SIB", AssetClass: "us_equity", Value: usd(5000)},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "undated-broker", Name: "Undated", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage",
			},
		}); err != nil {
			t.Fatal(err)
		}
		// Solely future-dated account must supply zero diagnostics.
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "future-broker", Name: "Future", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-10",
				Balance: planning.KnownBalance(usd(5000)),
			},
		}); err != nil {
			t.Fatal(err)
		}
		res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if res.ValuationStatus != "incomplete" || len(res.Candidates) != 1 || res.Candidates[0].LotID != "good-lot" {
			t.Fatalf("unexpected result: %+v", res)
		}
		if !hasDiagnostic(res.Issues, "valuation", "untracked_holding", "stmt-only", "", "SIB") ||
			!hasDiagnostic(res.Issues, "valuation", "missing_basis", "stmt-only", "", "SIB") ||
			!hasDiagnostic(res.Issues, "valuation", "unitemized_balance", "stmt-only", "", "") ||
			!hasDiagnostic(res.Issues, "valuation", "undated_account", "undated-broker", "", "") {
			t.Fatalf("missing expected valuation diagnostics: %+v", res.Issues)
		}
		if slices.ContainsFunc(res.Issues, func(d planning.TaxLossHarvestingDiagnostic) bool { return d.AccountID == "future-broker" }) {
			t.Fatalf("solely future-dated account must not emit diagnostics: %+v", res.Issues)
		}
	})

	t.Run("known_empty_and_purchase_only_gaps", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		// Confirmed zero brokerage (no holdings) + reconciled cash & bonds brokerage -> complete known $0.00.
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "zero-acct", Name: "Zero", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
				Balance: planning.KnownBalance(usd(0)),
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "cash-bonds", Name: "Cash Bonds", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
				Balance: planning.KnownBalance(usd(15000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "Settled cash", AssetClass: "cash", Value: usd(5000)},
					{Name: "Bond fund", Symbol: "BND", AssetClass: "bonds", Value: usd(10000)},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		emptyRes, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if emptyRes.ValuationStatus != "complete" || len(emptyRes.Candidates) != 0 || len(emptyRes.Issues) != 0 {
			t.Fatalf("expected clean empty complete result, got %+v", emptyRes)
		}
		if gross, ok := emptyRes.GrossLoss.Value(); !ok || gross.Cents() != 0 {
			t.Fatalf("expected known $0.00, got %+v", emptyRes.GrossLoss)
		}

		// Add solely purchase-side gaps on a non-taxable account (older statement, unitemized, missing_symbol).
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "ira-gap", Name: "IRA Gap", Owners: []string{"Alex"}, Institution: "Ex", Kind: "roth-ira", AsOf: "2026-11-20",
				Balance: planning.KnownBalance(usd(10000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "Unlabeled Index", AssetClass: "us_equity", Value: usd(5000), RecentPurchaseDates: []string{"2026-11-18"}},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		withPurchaseGap, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if withPurchaseGap.ValuationStatus != "complete" {
			t.Fatalf("solely purchase-side gap must leave valuationStatus complete: %+v", withPurchaseGap)
		}
		if gross, ok := withPurchaseGap.GrossLoss.Value(); !ok || gross.Cents() != 0 {
			t.Fatalf("solely purchase-side gap must preserve known grossLoss: %+v", withPurchaseGap.GrossLoss)
		}
		if !hasDiagnostic(withPurchaseGap.Issues, "purchases", "older_statement", "ira-gap", "", "") ||
			!hasDiagnostic(withPurchaseGap.Issues, "purchases", "unitemized_balance", "ira-gap", "", "") ||
			!hasDiagnostic(withPurchaseGap.Issues, "purchases", "missing_symbol", "ira-gap", "", "") {
			t.Fatalf("missing expected purchases diagnostics: %+v", withPurchaseGap.Issues)
		}
	})
}

func TestScreenTaxLossHarvestingControlsA7(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	dec1 := time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC)

	t.Run("invalid_and_boundary_dates", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		for _, bad := range []string{"", "2026-02-30", "2026-12-1", "0001-01-30", "9999-12-01", "not-a-date"} {
			_, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: bad})
			if err == nil {
				t.Fatalf("accepted invalid date %q", bad)
			}
			ptr, ok := planning.InputPointer(err)
			if !ok || ptr != "/asOf" {
				t.Fatalf("date %q: expected pointer /asOf, got (%q, %v): %v", bad, ptr, ok, err)
			}
		}
		for _, good := range []string{"0001-01-31", "9999-11-30"} {
			res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: good})
			if err != nil {
				t.Fatalf("rejected valid boundary date %q: %v", good, err)
			}
			if res.AsOf != good {
				t.Fatalf("unexpected asOf: %+v", res)
			}
		}
		for _, raw := range []string{`{}`, `{"asOf":null}`, `{"asOf":"2026-12-01","extra":1}`} {
			var q planning.ScreenTaxLossHarvestingRequest
			if err := json.Unmarshal([]byte(raw), &q); err == nil {
				t.Fatalf("accepted invalid JSON %s", raw)
			}
		}
	})

	t.Run("legacy_snapshot_and_same_day_revision_tie", func(t *testing.T) {
		store := memory.New()
		// Write a legacy account record directly to inventory/legacy-acct with NO valuation rows.
		basis := usd(10000)
		legacyAcct := planning.InvestmentAccount{
			ID: "legacy-acct", Name: "Legacy", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
			Balance: planning.KnownBalance(usd(8000)),
			Holdings: []planning.InvestmentHolding{
				{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(8000), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "leg-lot", Acquired: "2025-01-01", Shares: 1}},
			},
		}
		doc, err := json.Marshal(legacyAcct)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Update(ctx, func(tx household.Writer) error {
			return storage.Put(tx, storage.K("inventory", "legacy-acct"), map[string]any{
				"revision":     int64(1),
				"account_json": string(doc),
			})
		}); err != nil {
			t.Fatal(err)
		}
		h, err := planning.WithStore(store)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		// Same-day revision tie: rev 1 has basis $90 (loss $10), rev 2 on same date has basis $120 (loss $40).
		b90, b120 := usd(9000), usd(12000)
		r1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "tie-acct", Name: "Tie", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
				Balance: planning.KnownBalance(usd(8000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(8000), CostBasis: &b90, Lot: &planning.BrokerageLot{ID: "tie-lot", Acquired: "2025-01-01", Shares: 1}},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Revision: r1.Revision,
			Account: planning.InvestmentAccount{
				ID: "tie-acct", Name: "Tie", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
				Balance: planning.KnownBalance(usd(8000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(8000), CostBasis: &b120, Lot: &planning.BrokerageLot{ID: "tie-lot", Acquired: "2025-01-01", Shares: 1}},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "DEMO", Price: mustUnitPrice(t, "80.00"), AsOf: dec1, Source: "feed"},
		}); err != nil {
			t.Fatal(err)
		}
		res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Candidates) != 2 ||
			res.Candidates[0].AccountID != "legacy-acct" || res.Candidates[0].UnrealizedGainLoss.Cents() != -2000 ||
			res.Candidates[1].AccountID != "tie-acct" || res.Candidates[1].UnrealizedGainLoss.Cents() != -4000 {
			t.Fatalf("unexpected legacy/tie candidates: %+v", res.Candidates)
		}
		gross, ok := res.GrossLoss.Value()
		if !ok || gross.Cents() != 6000 {
			t.Fatalf("expected known $60.00 grossLoss, got %+v", res.GrossLoss)
		}
	})

	t.Run("canceled_context", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		cctx, cancel := context.WithCancel(ctx)
		cancel()
		res, err := h.ScreenTaxLossHarvesting(cctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if res.AsOf != "" || len(res.Candidates) != 0 {
			t.Fatalf("expected empty result on error, got %+v", res)
		}
	})

	t.Run("overflow", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		// Two huge lots whose combined loss exceeds MaxInt64 cents.
		hugeBasis := usd(math.MaxInt64 - 100)
		for _, id := range []string{"huge-1", "huge-2"} {
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: id, Name: id, Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
					Balance: planning.KnownBalance(usd(100)),
					Holdings: []planning.InvestmentHolding{
						{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(100), CostBasis: &hugeBasis, Lot: &planning.BrokerageLot{ID: "lot-1", Acquired: "2025-01-01", Shares: 1}},
					},
				},
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "DEMO", Price: mustUnitPrice(t, "1.00"), AsOf: dec1, Source: "feed"},
		}); err != nil {
			t.Fatal(err)
		}
		res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
		if err == nil {
			t.Fatalf("expected overflow error, got result %+v", res)
		}
		if res.AsOf != "" || len(res.Candidates) != 0 {
			t.Fatalf("expected empty result on overflow, got %+v", res)
		}
	})
}

func TestScreenTaxLossHarvestingExternalPurchases(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	dec1 := time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC)

	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	basis := usd(250000)
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "taxable-alex", Name: "Taxable Alex", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
			Balance: planning.KnownBalance(usd(230000)),
			Holdings: []planning.InvestmentHolding{
				{Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: usd(230000), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "lot-vti", Acquired: "2025-06-01", Shares: 10}},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "VTI", Price: mustUnitPrice(t, "230.00"), AsOf: dec1, Source: "feed"},
	}); err != nil {
		t.Fatal(err)
	}

	// Backward-compatible parity: omitting both optional fields and passing empty slices produce byte-identical JSON.
	v1Res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
	if err != nil {
		t.Fatal(err)
	}
	emptyRes, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{
		AsOf:                   "2026-12-01",
		ExternalPurchases:      []planning.TaxLossHarvestingExternalPurchase{},
		EquivalentSymbolGroups: [][]string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	v1Raw, _ := json.Marshal(v1Res)
	emptyRaw, _ := json.Marshal(emptyRes)
	if string(v1Raw) != string(emptyRaw) {
		t.Fatalf("empty slices differed from omitted fields:\nomitted: %s\nempty:   %s", v1Raw, emptyRaw)
	}
	if v1Res.PurchaseCoverage != "saved_same_symbol_only" || len(v1Res.Candidates) != 1 || len(v1Res.Candidates[0].Conflicts) != 0 {
		t.Fatalf("unexpected v1 baseline: %+v", v1Res)
	}

	// External same-owner IRA (case-insensitive owner), same-owner brokerage, same-owner 401k,
	// spouse IRA/brokerage, joint brokerage, plus window boundary controls (-31d, -30d, 0d, +1d).
	res, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{
		AsOf: "2026-12-01",
		ExternalPurchases: []planning.TaxLossHarvestingExternalPurchase{
			{AccountID: "out-before", AccountKind: "roth-ira", Owners: []string{"Alex"}, Symbol: "VTI", Date: "2026-10-31"},
			{AccountID: "ext-trad-ira", AccountKind: "traditional-ira", Owners: []string{"alex"}, Symbol: "vti", Date: "2026-11-01", EventID: "ira-1"},
			{AccountID: "ext-roth-ira", AccountKind: "roth-ira", Owners: []string{"Alex"}, Symbol: "VTI", Date: "2026-11-15"},
			{AccountID: "ext-broker", AccountKind: "brokerage", Owners: []string{"Alex"}, Symbol: "VTI", Date: "2026-11-18"},
			{AccountID: "ext-401k", AccountKind: "401k", Owners: []string{"Alex"}, Symbol: "VTI", Date: "2026-11-19"},
			{AccountID: "spouse-roth", AccountKind: "roth-ira", Owners: []string{"Jordan"}, Symbol: "VTI", Date: "2026-11-22"},
			{AccountID: "joint-ext", AccountKind: "brokerage", Owners: []string{"Alex", "Jordan"}, Symbol: "VTI", Date: "2026-12-01"},
			{AccountID: "out-after", AccountKind: "roth-ira", Owners: []string{"Alex"}, Symbol: "VTI", Date: "2026-12-02"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.PurchaseCoverage != "saved_and_external_same_symbol" {
		t.Fatalf("expected purchaseCoverage saved_and_external_same_symbol, got %q", res.PurchaseCoverage)
	}
	if len(res.Candidates) != 1 {
		t.Fatalf("expected 1 candidate, got %d", len(res.Candidates))
	}
	got := res.Candidates[0]
	if got.LookbackClearsOn != "2027-01-01" {
		t.Fatalf("expected lookbackClearsOn 2027-01-01, got %q", got.LookbackClearsOn)
	}
	want := []planning.TaxLossHarvestingConflict{
		{AccountID: "ext-trad-ira", AccountKind: "traditional-ira", Date: "2026-11-01", Source: "external", PotentialTreatment: "ira_permanent_disallowance", EventID: "ira-1"},
		{AccountID: "ext-roth-ira", AccountKind: "roth-ira", Date: "2026-11-15", Source: "external", PotentialTreatment: "ira_permanent_disallowance"},
		{AccountID: "ext-broker", AccountKind: "brokerage", Date: "2026-11-18", Source: "external", PotentialTreatment: "taxable_deferral"},
		{AccountID: "ext-401k", AccountKind: "401k", Date: "2026-11-19", Source: "external", PotentialTreatment: "review_required"},
		{AccountID: "spouse-roth", AccountKind: "roth-ira", Date: "2026-11-22", Source: "external", PotentialTreatment: "review_required"},
		{AccountID: "joint-ext", AccountKind: "brokerage", Date: "2026-12-01", Source: "external", PotentialTreatment: "review_required"},
	}
	if !slices.Equal(got.Conflicts, want) {
		t.Fatalf("conflicts mismatch:\ngot:  %+v\nwant: %+v", got.Conflicts, want)
	}
}

func TestScreenTaxLossHarvestingEquivalentSymbolGroups(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	dec1 := time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC)

	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Taxable brokerage holds VTI bought within the 30-day lookback window (2026-11-20)
	// plus an unrelated QQQ loss lot.
	vtiBasis := usd(250000)
	qqqBasis := usd(50000)
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "taxable-alex", Name: "Taxable Alex", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
			Balance: planning.KnownBalance(usd(270000)),
			Holdings: []planning.InvestmentHolding{
				{Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: usd(230000), CostBasis: &vtiBasis, RecentPurchaseDates: []string{"2026-11-20"}, Lot: &planning.BrokerageLot{ID: "lot-vti", Acquired: "2026-11-20", Shares: 10}},
				{Name: "QQQ", Symbol: "QQQ", AssetClass: "us_equity", Value: usd(40000), CostBasis: &qqqBasis, Lot: &planning.BrokerageLot{ID: "lot-qqq", Acquired: "2025-01-10", Shares: 1}},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Saved Roth IRA bought VTSAX on 2026-11-18.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "roth-alex", Name: "Roth Alex", Owners: []string{"Alex"}, Institution: "Ex IRA", Kind: "roth-ira", AsOf: "2026-12-01",
			Balance: planning.KnownBalance(usd(100000)),
			Holdings: []planning.InvestmentHolding{
				{Name: "VTSAX", Symbol: "VTSAX", AssetClass: "us_equity", Value: usd(100000), RecentPurchaseDates: []string{"2026-11-18"}},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "VTI", Price: mustUnitPrice(t, "230.00"), AsOf: dec1, Source: "feed"},
		{Symbol: "QQQ", Price: mustUnitPrice(t, "400.00"), AsOf: dec1, Source: "feed"},
	}); err != nil {
		t.Fatal(err)
	}

	// Without equivalentSymbolGroups: lot-vti self-excludes its own Nov 20 VTI acquisition
	// and does not match VTSAX.
	baseRes, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
	if err != nil {
		t.Fatal(err)
	}
	if baseRes.PurchaseCoverage != "saved_same_symbol_only" || len(baseRes.Candidates) != 2 {
		t.Fatalf("unexpected base result: %+v", baseRes)
	}
	for _, c := range baseRes.Candidates {
		if len(c.Conflicts) != 0 {
			t.Fatalf("expected 0 conflicts without equivalent groups for %s, got %+v", c.LotID, c.Conflicts)
		}
	}

	// With equivalentSymbolGroups [["vti", "vtsax"]] (case-insensitive):
	// lot-vti flags saved VTSAX IRA purchase while preserving self-lot exclusion for VTI; QQQ stays clean.
	eqRes, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{
		AsOf:                   "2026-12-01",
		EquivalentSymbolGroups: [][]string{{"vti", "vtsax"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if eqRes.PurchaseCoverage != "saved_with_equivalent_groups" {
		t.Fatalf("expected saved_with_equivalent_groups, got %q", eqRes.PurchaseCoverage)
	}
	var lotQQQ, lotVTI planning.TaxLossHarvestingCandidate
	for _, c := range eqRes.Candidates {
		switch c.LotID {
		case "lot-qqq":
			lotQQQ = c
		case "lot-vti":
			lotVTI = c
		}
	}
	if len(lotQQQ.Conflicts) != 0 {
		t.Fatalf("unrelated QQQ should have no conflicts, got %+v", lotQQQ.Conflicts)
	}
	wantVTI := []planning.TaxLossHarvestingConflict{
		{AccountID: "roth-alex", AccountKind: "roth-ira", Date: "2026-11-18", Source: "reported_date", PotentialTreatment: "ira_permanent_disallowance", Symbol: "VTSAX"},
	}
	if !slices.Equal(lotVTI.Conflicts, wantVTI) || lotVTI.LookbackClearsOn != "2026-12-19" {
		t.Fatalf("unexpected VTI conflicts=%+v clears=%q", lotVTI.Conflicts, lotVTI.LookbackClearsOn)
	}

	// Combine equivalentSymbolGroups with externalPurchases (same-owner IRA + spouse brokerage buying VTSAX on same day 2026-11-20).
	comboRes, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{
		AsOf:                   "2026-12-01",
		EquivalentSymbolGroups: [][]string{{"VTI", "VTSAX"}},
		ExternalPurchases: []planning.TaxLossHarvestingExternalPurchase{
			{AccountID: "ext-spouse-broker", AccountKind: "brokerage", Owners: []string{"Jordan"}, Symbol: "VTSAX", Date: "2026-11-20"},
			{AccountID: "ext-alex-ira", AccountKind: "traditional-ira", Owners: []string{"Alex"}, Symbol: "VTSAX", Date: "2026-11-25", EventID: "ext-vtsax"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if comboRes.PurchaseCoverage != "saved_and_external_with_equivalent_groups" {
		t.Fatalf("expected saved_and_external_with_equivalent_groups, got %q", comboRes.PurchaseCoverage)
	}
	for _, c := range comboRes.Candidates {
		if c.LotID != "lot-vti" {
			continue
		}
		wantCombo := []planning.TaxLossHarvestingConflict{
			{AccountID: "roth-alex", AccountKind: "roth-ira", Date: "2026-11-18", Source: "reported_date", PotentialTreatment: "ira_permanent_disallowance", Symbol: "VTSAX"},
			{AccountID: "ext-spouse-broker", AccountKind: "brokerage", Date: "2026-11-20", Source: "external", PotentialTreatment: "review_required", Symbol: "VTSAX"},
			{AccountID: "ext-alex-ira", AccountKind: "traditional-ira", Date: "2026-11-25", Source: "external", PotentialTreatment: "ira_permanent_disallowance", EventID: "ext-vtsax", Symbol: "VTSAX"},
		}
		if !slices.Equal(c.Conflicts, wantCombo) || c.LookbackClearsOn != "2026-12-26" {
			t.Fatalf("unexpected combined conflicts=%+v clears=%q", c.Conflicts, c.LookbackClearsOn)
		}
	}

	// Self-lot exclusion control: a standalone household with only a recent VTI lot and
	// equivalentSymbolGroups [["VTI", "VTSAX"]] has zero conflicts and no ambiguous_acquisition.
	h2, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()
	if _, err := h2.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "taxable-only", Name: "Taxable Only", Owners: []string{"Alex"}, Institution: "Ex", Kind: "brokerage", AsOf: "2026-12-01",
			Balance: planning.KnownBalance(usd(230000)),
			Holdings: []planning.InvestmentHolding{
				{Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: usd(230000), CostBasis: &vtiBasis, RecentPurchaseDates: []string{"2026-11-20"}, Lot: &planning.BrokerageLot{ID: "lot-vti", Acquired: "2026-11-20", Shares: 10}},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h2.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "VTI", Price: mustUnitPrice(t, "230.00"), AsOf: dec1, Source: "feed"},
	}); err != nil {
		t.Fatal(err)
	}
	cleanRes, err := h2.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{
		AsOf:                   "2026-12-01",
		EquivalentSymbolGroups: [][]string{{"VTI", "VTSAX"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(cleanRes.Candidates) != 1 || len(cleanRes.Candidates[0].Conflicts) != 0 || len(cleanRes.Issues) != 0 {
		t.Fatalf("expected clean self-excluded VTI lot, got %+v", cleanRes)
	}
}

func TestScreenTaxLossHarvestingExternalAndEquivalentValidation(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	validExt := planning.TaxLossHarvestingExternalPurchase{
		AccountID: "ext-ira", AccountKind: "roth-ira", Owners: []string{"Alex"}, Symbol: "VTI", Date: "2026-11-15",
	}

	reqCases := []struct {
		name    string
		req     planning.ScreenTaxLossHarvestingRequest
		pointer string
	}{
		{
			name:    "blank_account_id",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", ExternalPurchases: []planning.TaxLossHarvestingExternalPurchase{{AccountID: "", AccountKind: "roth-ira", Owners: []string{"Alex"}, Symbol: "VTI", Date: "2026-11-15"}}},
			pointer: "/externalPurchases/0/accountId",
		},
		{
			name:    "padded_account_id",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", ExternalPurchases: []planning.TaxLossHarvestingExternalPurchase{{AccountID: " ext-ira ", AccountKind: "roth-ira", Owners: []string{"Alex"}, Symbol: "VTI", Date: "2026-11-15"}}},
			pointer: "/externalPurchases/0/accountId",
		},
		{
			name:    "invalid_account_kind",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", ExternalPurchases: []planning.TaxLossHarvestingExternalPurchase{{AccountID: "ext-ira", AccountKind: "ira", Owners: []string{"Alex"}, Symbol: "VTI", Date: "2026-11-15"}}},
			pointer: "/externalPurchases/0/accountKind",
		},
		{
			name:    "empty_owners",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", ExternalPurchases: []planning.TaxLossHarvestingExternalPurchase{{AccountID: "ext-ira", AccountKind: "roth-ira", Owners: []string{}, Symbol: "VTI", Date: "2026-11-15"}}},
			pointer: "/externalPurchases/0/owners",
		},
		{
			name:    "joint_owners_on_ira",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", ExternalPurchases: []planning.TaxLossHarvestingExternalPurchase{{AccountID: "ext-ira", AccountKind: "roth-ira", Owners: []string{"Alex", "Jordan"}, Symbol: "VTI", Date: "2026-11-15"}}},
			pointer: "/externalPurchases/0/owners",
		},
		{
			name:    "blank_owner_name",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", ExternalPurchases: []planning.TaxLossHarvestingExternalPurchase{{AccountID: "ext-broker", AccountKind: "brokerage", Owners: []string{"Alex", " "}, Symbol: "VTI", Date: "2026-11-15"}}},
			pointer: "/externalPurchases/0/owners/1",
		},
		{
			name:    "duplicate_owner_name",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", ExternalPurchases: []planning.TaxLossHarvestingExternalPurchase{{AccountID: "ext-broker", AccountKind: "brokerage", Owners: []string{"Alex", "alex"}, Symbol: "VTI", Date: "2026-11-15"}}},
			pointer: "/externalPurchases/0/owners/1",
		},
		{
			name:    "invalid_symbol",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", ExternalPurchases: []planning.TaxLossHarvestingExternalPurchase{validExt, {AccountID: "ext-2", AccountKind: "brokerage", Owners: []string{"Alex"}, Symbol: "BAD/TICKER", Date: "2026-11-15"}}},
			pointer: "/externalPurchases/1/symbol",
		},
		{
			name:    "invalid_date",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", ExternalPurchases: []planning.TaxLossHarvestingExternalPurchase{{AccountID: "ext-ira", AccountKind: "roth-ira", Owners: []string{"Alex"}, Symbol: "VTI", Date: "2026-02-30"}}},
			pointer: "/externalPurchases/0/date",
		},
		{
			name:    "invalid_event_id",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", ExternalPurchases: []planning.TaxLossHarvestingExternalPurchase{{AccountID: "ext-ira", AccountKind: "roth-ira", Owners: []string{"Alex"}, Symbol: "VTI", Date: "2026-11-15", EventID: " bad "}}},
			pointer: "/externalPurchases/0/eventId",
		},
		{
			name:    "singleton_equiv_group",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", EquivalentSymbolGroups: [][]string{{"VTI"}}},
			pointer: "/equivalentSymbolGroups/0",
		},
		{
			name:    "empty_equiv_group",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", EquivalentSymbolGroups: [][]string{{}}},
			pointer: "/equivalentSymbolGroups/0",
		},
		{
			name:    "invalid_symbol_in_equiv_group",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", EquivalentSymbolGroups: [][]string{{"VTI", "BAD/SYM"}}},
			pointer: "/equivalentSymbolGroups/0/1",
		},
		{
			name:    "duplicate_symbol_in_equiv_group",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", EquivalentSymbolGroups: [][]string{{"VTI", "vti"}}},
			pointer: "/equivalentSymbolGroups/0/1",
		},
		{
			name:    "overlapping_equiv_groups",
			req:     planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01", EquivalentSymbolGroups: [][]string{{"VTI", "VTSAX"}, {"vtsax", "ITOT"}}},
			pointer: "/equivalentSymbolGroups/1/0",
		},
	}

	for _, tc := range reqCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.ScreenTaxLossHarvesting(ctx, tc.req)
			if err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
			ptr, ok := contractjson.Pointer(err)
			if !ok || ptr != tc.pointer {
				t.Fatalf("expected pointer %q, got %q (ok=%v, err=%v)", tc.pointer, ptr, ok, err)
			}
		})
	}

	// JSON wire decoding checks (null optional arrays, unknown nested fields, missing required fields, explicit empty eventId).
	jsonCases := []struct {
		name    string
		raw     string
		pointer string
	}{
		{name: "null_external_purchases", raw: `{"asOf":"2026-12-01","externalPurchases":null}`, pointer: "/externalPurchases"},
		{name: "null_equiv_groups", raw: `{"asOf":"2026-12-01","equivalentSymbolGroups":null}`, pointer: "/equivalentSymbolGroups"},
		{name: "unknown_external_field", raw: `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"e1","accountKind":"roth-ira","owners":["Alex"],"symbol":"VTI","date":"2026-11-15","extra":1}]}`, pointer: "/externalPurchases/0/extra"},
		{name: "missing_external_date", raw: `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"e1","accountKind":"roth-ira","owners":["Alex"],"symbol":"VTI"}]}`, pointer: "/externalPurchases/0/date"},
		{name: "empty_event_id", raw: `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"e1","accountKind":"roth-ira","owners":["Alex"],"symbol":"VTI","date":"2026-11-15","eventId":""}]}`, pointer: "/externalPurchases/0/eventId"},
		{name: "empty_event_id_second_item", raw: `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"e1","accountKind":"roth-ira","owners":["Alex"],"symbol":"VTI","date":"2026-11-15"},{"accountId":"e2","accountKind":"roth-ira","owners":["Alex"],"symbol":"VTI","date":"2026-11-16","eventId":""}]}`, pointer: "/externalPurchases/1/eventId"},
		{name: "whitespace_event_id", raw: `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"e1","accountKind":"roth-ira","owners":["Alex"],"symbol":"VTI","date":"2026-11-15","eventId":"   "}]}`, pointer: "/externalPurchases/0/eventId"},
		{name: "null_event_id", raw: `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"e1","accountKind":"roth-ira","owners":["Alex"],"symbol":"VTI","date":"2026-11-15","eventId":null}]}`, pointer: "/externalPurchases/0/eventId"},
	}
	for _, tc := range jsonCases {
		t.Run(tc.name, func(t *testing.T) {
			var q planning.ScreenTaxLossHarvestingRequest
			err := json.Unmarshal([]byte(tc.raw), &q)
			if err == nil {
				t.Fatalf("expected unmarshal error for %s", tc.raw)
			}
			if !errors.Is(err, contractjson.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for %s, got %v", tc.name, err)
			}
			ptr, ok := contractjson.Pointer(err)
			if !ok || ptr != tc.pointer {
				t.Fatalf("expected pointer %q, got %q (ok=%v, err=%v)", tc.pointer, ptr, ok, err)
			}
		})
	}
}

func TestScreenTaxLossHarvestingExternalRepeatedSavedIdentity(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	dec1 := time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC)

	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Seed Alex's taxable brokerage with $100.00 cash on 2026-11-20, then post a 1-share DEMO buy on 2026-11-21 for $100.00.
	acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "broker-a", Name: "Broker A", Owners: []string{"Alex"}, Institution: "Example Brokerage", Kind: "brokerage", AsOf: "2026-11-20",
			Balance: planning.KnownBalance(usd(10000)),
			Holdings: []planning.InvestmentHolding{
				{Name: "Settled cash", AssetClass: "cash", Value: usd(10000)},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	acct, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  "broker-a",
		Revision: acct.Revision,
		Trade: planning.BrokerageTrade{
			ID: "buy-1", Date: "2026-11-21", Side: "buy", Symbol: "DEMO", Shares: 1, Price: usd(10000),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Also save a second account with an open lot (no PostBrokerageTrade execution) and a DRIP.
	otherBasis := usd(12000)
	acctB, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "broker-b", Name: "Broker B", Owners: []string{"Alex"}, Institution: "Example Brokerage", Kind: "brokerage", AsOf: "2026-11-20",
			Balance: planning.KnownBalance(usd(20000)),
			Holdings: []planning.InvestmentHolding{
				{Name: "Settled cash", AssetClass: "cash", Value: usd(10000)},
				{Name: "OTHER", Symbol: "OTHER", AssetClass: "us_equity", Value: usd(10000), CostBasis: &otherBasis, Lot: &planning.BrokerageLot{ID: "lot-other", Acquired: "2026-11-20", Shares: 1}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  "broker-b",
		Revision: acctB.Revision,
		Dividend: planning.BrokerageDividend{
			ID: "drip-1", Date: "2026-11-22", Symbol: "OTHER", Amount: usd(5000),
			Reinvestment: &planning.BrokerageReinvestment{Shares: 1, Price: usd(5000)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "DEMO", Price: mustUnitPrice(t, "80.00"), AsOf: dec1, Source: "feed"},
		{Symbol: "OTHER", Price: mustUnitPrice(t, "90.00"), AsOf: dec1, Source: "feed"},
	}); err != nil {
		t.Fatal(err)
	}

	// Baseline without externalPurchases: DEMO lot buy-1 has zero conflicts (self-lot excluded).
	base, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
	if err != nil {
		t.Fatal(err)
	}
	var demoCand *planning.TaxLossHarvestingCandidate
	for i := range base.Candidates {
		if base.Candidates[i].AccountID == "broker-a" && base.Candidates[i].LotID == "buy-1" {
			demoCand = &base.Candidates[i]
		}
	}
	if demoCand == nil || len(demoCand.Conflicts) != 0 || demoCand.LookbackClearsOn != "" {
		t.Fatalf("expected buy-1 candidate with zero conflicts in baseline, got %+v", demoCand)
	}

	// Repeating saved buy-1, saved lot-other, or saved drip-1 fails closed with indexed ErrInvalidInput.
	for _, tc := range []struct {
		name      string
		purchases []planning.TaxLossHarvestingExternalPurchase
		pointer   string
	}{
		{
			name: "repeat_saved_buy_index_0",
			purchases: []planning.TaxLossHarvestingExternalPurchase{
				{AccountID: "broker-a", AccountKind: "brokerage", Owners: []string{"Alex"}, Symbol: "DEMO", Date: "2026-11-21", EventID: "buy-1"},
			},
			pointer: "/externalPurchases/0/eventId",
		},
		{
			name: "repeat_saved_buy_index_1",
			purchases: []planning.TaxLossHarvestingExternalPurchase{
				{AccountID: "ext-ira", AccountKind: "roth-ira", Owners: []string{"Alex"}, Symbol: "DEMO", Date: "2026-11-20", EventID: "ext-1"},
				{AccountID: "broker-a", AccountKind: "brokerage", Owners: []string{"Alex"}, Symbol: "DEMO", Date: "2026-11-21", EventID: "buy-1"},
			},
			pointer: "/externalPurchases/1/eventId",
		},
		{
			name: "repeat_saved_lot",
			purchases: []planning.TaxLossHarvestingExternalPurchase{
				{AccountID: "broker-b", AccountKind: "brokerage", Owners: []string{"Alex"}, Symbol: "OTHER", Date: "2026-11-20", EventID: "lot-other"},
			},
			pointer: "/externalPurchases/0/eventId",
		},
		{
			name: "repeat_saved_drip",
			purchases: []planning.TaxLossHarvestingExternalPurchase{
				{AccountID: "broker-b", AccountKind: "brokerage", Owners: []string{"Alex"}, Symbol: "OTHER", Date: "2026-11-22", EventID: "drip-1"},
			},
			pointer: "/externalPurchases/0/eventId",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{
				AsOf:              "2026-12-01",
				ExternalPurchases: tc.purchases,
			})
			if err == nil {
				t.Fatalf("expected invalid_input for %s", tc.name)
			}
			if !errors.Is(err, contractjson.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for %s, got %v", tc.name, err)
			}
			ptr, ok := contractjson.Pointer(err)
			if !ok || ptr != tc.pointer {
				t.Fatalf("expected pointer %q, got %q (ok=%v, err=%v)", tc.pointer, ptr, ok, err)
			}
		})
	}

	// Positive control: a distinct same-day purchase in the same account (buy-2) and same eventId in a different external account (ext-ira/buy-1) are accepted and flagged.
	pos, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{
		AsOf: "2026-12-01",
		ExternalPurchases: []planning.TaxLossHarvestingExternalPurchase{
			{AccountID: "broker-a", AccountKind: "brokerage", Owners: []string{"Alex"}, Symbol: "DEMO", Date: "2026-11-21", EventID: "buy-2"},
			{AccountID: "ext-ira", AccountKind: "roth-ira", Owners: []string{"Alex"}, Symbol: "DEMO", Date: "2026-11-19", EventID: "buy-1"},
		},
	})
	if err != nil {
		t.Fatalf("positive control failed: %v", err)
	}
	demoCand = nil
	for i := range pos.Candidates {
		if pos.Candidates[i].AccountID == "broker-a" && pos.Candidates[i].LotID == "buy-1" {
			demoCand = &pos.Candidates[i]
		}
	}
	if demoCand == nil {
		t.Fatalf("missing buy-1 candidate in positive control: %+v", pos.Candidates)
	}
	wantConflicts := []planning.TaxLossHarvestingConflict{
		{AccountID: "ext-ira", AccountKind: "roth-ira", Date: "2026-11-19", Source: "external", PotentialTreatment: "ira_permanent_disallowance", EventID: "buy-1"},
		{AccountID: "broker-a", AccountKind: "brokerage", Date: "2026-11-21", Source: "external", PotentialTreatment: "taxable_deferral", EventID: "buy-2"},
	}
	if !slices.Equal(demoCand.Conflicts, wantConflicts) || demoCand.LookbackClearsOn != "2026-12-22" {
		t.Fatalf("unexpected positive control conflicts:\ngot:  %+v (clears %q)\nwant: %+v (clears 2026-12-22)", demoCand.Conflicts, demoCand.LookbackClearsOn, wantConflicts)
	}
}
