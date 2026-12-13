package planning_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestRebalanceSavedStatements(t *testing.T) {
	for _, storage := range []string{"sqlite", "memory"} {
		t.Run(storage, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if storage == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "portfolio.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			data, err := os.ReadFile("../examples/rebalance-inventory.json")
			if err != nil {
				t.Fatal(err)
			}
			var fixture struct {
				Accounts []planning.InvestmentAccount
				Preview  planning.InventoryRebalanceRequest
			}
			if err = json.Unmarshal(data, &fixture); err != nil {
				t.Fatal(err)
			}
			save := func(a planning.InvestmentAccount, rev planning.Revision) {
				t.Helper()
				if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: a, Revision: rev}); err != nil {
					t.Fatal(err)
				}
			}
			for _, a := range fixture.Accounts {
				save(a, "")
			}
			q := fixture.Preview
			preview := func() planning.InventoryRebalanceResult {
				t.Helper()
				r, err := h.RebalanceWithAccounts(ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			r := preview()
			if r.Proposal == nil || len(r.Proposal.Trades) != 2 || len(r.Proposal.Allocation) != 2 || r.Proposal.Allocation[0].CurrentPct != .8 || r.Proposal.EstimatedTax.Cents() != 0 {
				t.Fatal(r)
			}
			for i, action := range []string{"sell", "buy"} {
				tr := r.Proposal.Trades[i]
				if tr.AccountID != "finch-ira" || tr.Action != action || tr.Amount.Cents() != 300000 {
					t.Fatal(tr)
				}
			}
			again := preview()
			if !reflect.DeepEqual(r, again) {
				t.Fatal("preview changed holdings or revisions")
			}
			a := fixture.Accounts[1]
			a.Holdings[0].AssetClass = ""
			save(a, "1")
			if _, err := h.RebalanceWithAccounts(ctx, q); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal(err)
			}
			q.ExpectedRevisions[a.ID] = "2"
			missing := preview()
			if missing.Proposal != nil || len(missing.Missing) == 0 {
				t.Fatal(missing)
			}
			a.Holdings = nil
			save(a, "2")
			q.ExpectedRevisions[a.ID] = "3"
			residual := preview()
			amount, known := residual.Sources[1].UnitemizedBalance.Value()
			if residual.Proposal != nil || !known || amount.Cents() != 200000 {
				t.Fatal(residual)
			}
			a = fixture.Accounts[1]
			a.Holdings[0].CostBasis = nil
			save(a, "3")
			q.ExpectedRevisions[a.ID] = "4"
			if x := preview(); x.Proposal != nil || len(x.Missing) == 0 {
				t.Fatal(x)
			}
			a = fixture.Accounts[1]
			a.AsOf = "2026-02-28"
			save(a, "4")
			q.ExpectedRevisions[a.ID] = "5"
			if _, err = h.RebalanceWithAccounts(ctx, q); err == nil {
				t.Fatal("mixed dates accepted")
			}
		})
	}
}

func TestRebalanceKeepsProceedsInsideTwoIRAs(t *testing.T) {
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	q := planning.InventoryRebalanceRequest{AccountIDs: []string{"small", "large"}, FilingStatus: "single", Targets: []planning.RebalancingTargets{{AssetClass: "bonds", TargetPct: 1}}}
	money := planning.USDFromCents
	for i, id := range q.AccountIDs {
		value := money(int64(i+1)*100000 + 51)
		a := planning.InvestmentAccount{ID: id, Name: id, Institution: "Example", Kind: "traditional-ira", Owners: []string{id}, AsOf: "2026-01-31", Balance: planning.KnownBalance(value), Holdings: []planning.InvestmentHolding{{Name: "Same Fund", Symbol: "STOCK", AssetClass: "us_equity", Value: value}}}
		if _, err = h.SaveInvestmentAccount(t.Context(), planning.SaveInvestmentAccountRequest{Account: a}); err != nil {
			t.Fatal(err)
		}
	}
	r, err := h.RebalanceWithAccounts(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	cash := map[string]int64{}
	for _, trade := range r.Proposal.Trades {
		cents := trade.Amount.Cents()
		if trade.Action == "sell" && ((trade.AccountID == "small" && cents != 100000) || (trade.AccountID == "large" && cents != 200000)) {
			t.Fatalf("oversold a fractional-dollar lot: %+v", trade)
		}
		if trade.Action == "buy" {
			cents = -cents
		}
		cash[trade.AccountID] += cents
	}
	if len(r.Proposal.Trades) != 4 || len(cash) != 2 || cash["small"] != 0 || cash["large"] != 0 {
		t.Fatal(r.Proposal.Trades)
	}
}

func TestRebalanceWithAccountsWashSalePropagation(t *testing.T) {
	usd := planning.USDFromCents
	rebalanceReq := planning.InventoryRebalanceRequest{
		AccountIDs:            []string{"taxable"},
		FilingStatus:          "single",
		OrdinaryTaxableIncome: usd(5000000),
		Targets:               []planning.RebalancingTargets{{AssetClass: "bonds", TargetPct: 1}},
	}

	t.Run("cross_lot_drip_then_unselected_roth_ira_disallowance", func(t *testing.T) {
		for _, storage := range []string{"memory", "sqlite"} {
			t.Run(storage, func(t *testing.T) {
				ctx := t.Context()
				var h *planning.Household
				var err error
				if storage == "memory" {
					h, err = planning.WithStore(memory.New())
				} else {
					requireSQLite(t)
					h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "tlh2.sqlite"))
				}
				if err != nil {
					t.Fatal(err)
				}
				defer h.Close()

				// 1. Taxable brokerage: 10 sh DEMO bought 2025-06-01 (loss: $800 value vs $1,000 basis)
				// + 1 sh DRIP on 2026-11-20 ($80 value vs $80 basis) on asOf 2026-12-01.
				buy1Basis := usd(100000)
				dripBasis := usd(8000)
				taxable := planning.InvestmentAccount{
					ID:          "taxable",
					Name:        "Taxable Brokerage",
					Institution: "Example",
					Kind:        "brokerage",
					Owners:      []string{"Juniper"},
					AsOf:        "2026-12-01",
					Balance:     planning.KnownBalance(usd(88000)),
					Holdings: []planning.InvestmentHolding{
						{
							Name:       "DEMO buy-1",
							Symbol:     "DEMO",
							AssetClass: "us_equity",
							Value:      usd(80000),
							CostBasis:  &buy1Basis,
							Term:       "long",
							Lot:        &planning.BrokerageLot{ID: "buy-1", Acquired: "2025-06-01", Shares: 10},
						},
						{
							Name:                "DEMO drip-1",
							Symbol:              "DEMO",
							AssetClass:          "us_equity",
							Value:               usd(8000),
							CostBasis:           &dripBasis,
							Term:                "short",
							RecentPurchaseDates: []string{"2026-11-20"},
							Lot:                 &planning.BrokerageLot{ID: "drip-1", Acquired: "2026-11-20", Shares: 1},
						},
					},
				}
				if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: taxable}); err != nil {
					t.Fatal(err)
				}

				res, err := h.RebalanceWithAccounts(ctx, rebalanceReq)
				if err != nil {
					t.Fatal(err)
				}
				if res.Proposal == nil {
					t.Fatalf("expected proposal, missing=%v", res.Missing)
				}
				var foundBuy1 bool
				for _, tr := range res.Proposal.Trades {
					if tr.Action == "sell" && tr.Holding == "DEMO buy-1" {
						foundBuy1 = true
						if !tr.WashSaleDeferred || tr.WashSaleTreatment != "taxable_deferral" {
							t.Fatalf("expected taxable_deferral on buy-1 from cross-lot DRIP, got %+v", tr)
						}
					}
				}
				if !foundBuy1 {
					t.Fatalf("expected sell trade for DEMO buy-1, got %+v", res.Proposal.Trades)
				}

				// 2. Add unselected same-owner Roth IRA with DEMO purchase on 2026-11-18 (#420 baseline).
				// Strictest risk (ira_permanent_disallowance) must override taxable_deferral!
				roth := planning.InvestmentAccount{
					ID:          "roth",
					Name:        "Juniper Roth IRA",
					Institution: "Example",
					Kind:        "roth-ira",
					Owners:      []string{"Juniper"},
					AsOf:        "2026-12-01",
					Balance:     planning.KnownBalance(usd(50000)),
					Holdings: []planning.InvestmentHolding{{
						Name:                "DEMO Roth",
						Symbol:              "DEMO",
						AssetClass:          "us_equity",
						Value:               usd(50000),
						RecentPurchaseDates: []string{"2026-11-18"},
					}},
				}
				if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: roth}); err != nil {
					t.Fatal(err)
				}

				res2, err := h.RebalanceWithAccounts(ctx, rebalanceReq)
				if err != nil {
					t.Fatal(err)
				}
				foundBuy1 = false
				for _, tr := range res2.Proposal.Trades {
					if tr.Action == "sell" && tr.Holding == "DEMO buy-1" {
						foundBuy1 = true
						if !tr.WashSaleDeferred || tr.WashSaleTreatment != "ira_permanent_disallowance" {
							t.Fatalf("expected ira_permanent_disallowance on buy-1 from Roth IRA buy, got %+v", tr)
						}
					}
				}
				if !foundBuy1 {
					t.Fatalf("expected sell trade for DEMO buy-1, got %+v", res2.Proposal.Trades)
				}
			})
		}
	})

	t.Run("self_lot_bought_10_days_ago_not_wash_sale", func(t *testing.T) {
		ctx := t.Context()
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		basis := usd(100000)
		taxable := planning.InvestmentAccount{
			ID:          "taxable",
			Name:        "Taxable Brokerage",
			Institution: "Example",
			Kind:        "brokerage",
			Owners:      []string{"Juniper"},
			AsOf:        "2026-12-01",
			Balance:     planning.KnownBalance(usd(80000)),
			Holdings: []planning.InvestmentHolding{{
				Name:                "DEMO recent-self",
				Symbol:              "DEMO",
				AssetClass:          "us_equity",
				Value:               usd(80000),
				CostBasis:           &basis,
				Term:                "short",
				RecentPurchaseDates: []string{"2026-11-21"},
				Lot:                 &planning.BrokerageLot{ID: "recent-self", Acquired: "2026-11-21", Shares: 10},
			}},
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: taxable}); err != nil {
			t.Fatal(err)
		}
		res, err := h.RebalanceWithAccounts(ctx, rebalanceReq)
		if err != nil {
			t.Fatal(err)
		}
		if res.Proposal == nil || len(res.Proposal.Trades) == 0 {
			t.Fatalf("expected proposal trades, got %+v", res)
		}
		for _, tr := range res.Proposal.Trades {
			if tr.Action == "sell" && (tr.WashSaleDeferred || tr.WashSaleTreatment != "") {
				t.Fatalf("single lot bought 10d ago must NOT trigger wash sale (IRC §1091 self-lot exclusion), got %+v", tr)
			}
		}
	})

	t.Run("gain_sale_with_ira_purchase_not_wash_sale", func(t *testing.T) {
		ctx := t.Context()
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		basis := usd(60000) // Gain: $800 value vs $600 basis
		taxable := planning.InvestmentAccount{
			ID:          "taxable",
			Name:        "Taxable Brokerage",
			Institution: "Example",
			Kind:        "brokerage",
			Owners:      []string{"Juniper"},
			AsOf:        "2026-12-01",
			Balance:     planning.KnownBalance(usd(80000)),
			Holdings: []planning.InvestmentHolding{{
				Name:       "DEMO gain-lot",
				Symbol:     "DEMO",
				AssetClass: "us_equity",
				Value:      usd(80000),
				CostBasis:  &basis,
				Term:       "long",
				Lot:        &planning.BrokerageLot{ID: "gain-lot", Acquired: "2025-06-01", Shares: 10},
			}},
		}
		roth := planning.InvestmentAccount{
			ID:          "roth",
			Name:        "Juniper Roth IRA",
			Institution: "Example",
			Kind:        "roth-ira",
			Owners:      []string{"Juniper"},
			AsOf:        "2026-12-01",
			Balance:     planning.KnownBalance(usd(50000)),
			Holdings: []planning.InvestmentHolding{{
				Name:                "DEMO Roth",
				Symbol:              "DEMO",
				AssetClass:          "us_equity",
				Value:               usd(50000),
				RecentPurchaseDates: []string{"2026-11-18"},
			}},
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: taxable}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: roth}); err != nil {
			t.Fatal(err)
		}
		res, err := h.RebalanceWithAccounts(ctx, rebalanceReq)
		if err != nil {
			t.Fatal(err)
		}
		for _, tr := range res.Proposal.Trades {
			if tr.Action == "sell" && (tr.WashSaleDeferred || tr.WashSaleTreatment != "") {
				t.Fatalf("gain sale must NOT set washSaleDeferred or washSaleTreatment, got %+v", tr)
			}
		}
	})
}
