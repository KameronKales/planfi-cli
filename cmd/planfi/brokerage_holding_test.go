package main

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestOrdinaryBrokerageDispositionAcrossStores(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			target := filepath.Join(t.TempDir(), "household.sqlite")
			if backend == "postgres" {
				target = disposablePostgres(t)
			}
			h, err := planning.Open(ctx, target)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { h.Close() }()
			usd := planning.USDFromCents
			for _, c := range []struct {
				id, acquired, sold, term string
				basis, tax               int64
			}{
				{"before", "2025-03-03", "2026-03-02", "short", 80000, 4400},
				{"exact", "2025-03-03", "2026-03-03", "short", 80000, 4400},
				{"after", "2025-03-03", "2026-03-04", "long", 80000, 3000},
				{"leap-short", "2024-02-29", "2025-02-28", "short", 80000, 4400},
				{"leap-long-loss", "2024-02-29", "2025-03-01", "long", 110000, 0},
			} {
				basis := usd(c.basis)
				stock := planning.InvestmentHolding{Name: "Example", Symbol: "EX", AssetClass: "us_equity",
					Value: usd(100000), CostBasis: &basis, Term: "short", Lot: &planning.BrokerageLot{ID: "buy", Shares: 10, Acquired: c.acquired}}
				cash := planning.InvestmentHolding{Name: "Settled USD", Value: usd(2000), AssetClass: "cash"}
				a := planning.InvestmentAccount{ID: c.id, Name: "Taxable", Owners: []string{"Robin"}, Kind: "brokerage",
					Institution: "Example", AsOf: c.sold, Balance: planning.KnownBalance(usd(102000)), Holdings: []planning.InvestmentHolding{stock, cash}}
				saved, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: a})
				if err != nil || saved.Account.Holdings[0].Term != c.term || a.Holdings[0].Term != "short" {
					t.Fatalf("%s: saved %+v, caller term %q, error %v", c.id, saved, a.Holdings[0].Term, err)
				}
				q := planning.InventoryRebalanceRequest{AccountIDs: []string{c.id}, FilingStatus: "single", OrdinaryTaxableIncome: usd(10000000),
					Targets: []planning.RebalancingTargets{{AssetClass: "bonds", TargetPct: 1}}}
				preview, err := h.RebalanceWithAccounts(ctx, q)
				if err != nil || preview.Proposal == nil || (c.basis < 100000 && preview.Proposal.EstimatedTax.Cents() != c.tax) {
					t.Fatalf("%s: proposal %+v, missing %v, error %v", c.id, preview.Proposal, preview.Missing, err)
				}
				sale := planning.PostBrokerageTradeRequest{Account: c.id, Revision: saved.Revision,
					Trade: planning.BrokerageTrade{ID: "close", Date: c.sold, Side: "sell", Symbol: "EX", LotID: "buy", Shares: 10, Price: usd(10000)}}
				sold, err := h.PostBrokerageTrade(ctx, sale)
				if err != nil || sold.Execution == nil || sold.Execution.Term != c.term || sold.Execution.Acquired != c.acquired ||
					sold.Execution.RealizedGain.Cents() != 100000-c.basis || len(sold.Account.Holdings) != 1 {
					t.Fatalf("%s: receipt %+v, error %v", c.id, sold.Execution, err)
				}
				if err := h.Close(); err != nil {
					t.Fatal(err)
				}
				h, err = planning.Open(ctx, target)
				if err != nil {
					t.Fatal(err)
				}
				retry, err := h.PostBrokerageTrade(ctx, sale)
				if err != nil || !reflect.DeepEqual(retry, sold) {
					t.Fatalf("%s: changed persisted sale receipt: %+v, error %v", c.id, retry, err)
				}
			}
		})
	}
}

// A legacy full sale retains no remaining lot from which to infer its tax dates.
func TestReplaysPreHoldingPeriodReceipt(t *testing.T) {
	ctx := t.Context()
	store := memory.New()
	h, err := planning.WithStore(store)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	old := `{"account":{"id":"legacy","name":"Legacy","owners":["Robin"],"institution":"Example","kind":"brokerage","asOf":"2026-03-04","balance":{"status":"known","value":{"currency":"USD","amount":"1000.00"}},"holdings":[{"name":"Cash","assetClass":"cash","value":{"currency":"USD","amount":"1000.00"}}]},"execution":{"trade":{"id":"close","date":"2026-03-04","side":"sell","symbol":"EX","lotId":"old-lot","shares":10,"price":{"currency":"USD","amount":"100.00"},"commission":{"currency":"USD","amount":"0.00"}},"cashChange":{"currency":"USD","amount":"1000.00"},"allocatedBasis":{"currency":"USD","amount":"800.00"},"realizedGain":{"currency":"USD","amount":"200.00"}}}`
	row, err := json.Marshal(map[string]any{"revision": 3, "account_json": old})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Update(ctx, func(w household.Writer) error {
		return w.Put(household.Key{Collection: "v1/inventory", Parts: []string{"legacy"}}, row)
	}); err != nil {
		t.Fatal(err)
	}
	var original struct{ Execution json.RawMessage }
	if err := json.Unmarshal([]byte(old), &original); err != nil {
		t.Fatal(err)
	}
	var receipt planning.BrokerageExecution
	if err := json.Unmarshal(original.Execution, &receipt); err != nil {
		t.Fatal(err)
	}
	retried, err := h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{Account: "legacy", Revision: "2", Trade: receipt.Trade})
	if err != nil {
		t.Fatal(err)
	}
	actual, err := json.Marshal(retried.Execution)
	if err != nil || string(actual) != string(original.Execution) {
		t.Fatal(string(actual), err)
	}
}

func TestInheritedBrokerageLotAcrossStores(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			target := filepath.Join(t.TempDir(), "holdings.sqlite")
			if backend == "postgres" {
				target = disposablePostgres(t)
			}
			h, err := planning.Open(ctx, target)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { h.Close() }()
			usd := planning.USDFromCents
			basis := usd(10005)
			stock := planning.InvestmentHolding{Name: "Inherited stock", Symbol: "EX", AssetClass: "us_equity", CostBasis: &basis, Value: usd(11000), Lot: &planning.BrokerageLot{ID: "estate", Shares: 3, Acquired: "2026-02-01", AcquisitionType: planning.BrokerageInherited}}
			account := planning.InvestmentAccount{ID: "estate-stock", Name: "Robin brokerage", Owners: []string{"Robin"}, Kind: "brokerage", Institution: "Example", AsOf: "2026-02-01", Balance: planning.KnownBalance(usd(11000)), Holdings: []planning.InvestmentHolding{{Name: "Cash", AssetClass: "cash", Value: usd(0)}, stock}}
			saved, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: account})
			if err != nil || saved.Account.Holdings[1].Term != "long" {
				t.Fatal(saved, err)
			}
			// The split changes units only; original date and documented lot basis carry.
			split, err := h.PostBrokerageSplit(ctx, planning.PostBrokerageSplitRequest{Account: account.ID, Revision: saved.Revision, Split: planning.BrokerageSplit{ID: "split", Symbol: "EX", Date: "2026-02-02", NewShares: 2, OldShares: 1}})
			if err != nil {
				t.Fatal(err)
			}
			sell := planning.PostBrokerageTradeRequest{Account: account.ID, Revision: split.Revision, Trade: planning.BrokerageTrade{ID: "partial", Symbol: "EX", Date: "2026-02-03", Side: "sell", LotID: "estate", Shares: 2, Price: usd(1500)}}
			sold, err := h.PostBrokerageTrade(ctx, sell)
			if err != nil {
				t.Fatal(err)
			}
			x := sold.Execution
			remainder := sold.Account.Holdings[1]
			if x.AcquisitionType != planning.BrokerageInherited || x.Term != "long" || x.Acquired != "2026-02-01" || x.AllocatedBasis.Cents() != 3335 || x.RealizedGain.Cents() != -335 || remainder.CostBasis.Cents() != 6670 || remainder.Lot.AcquisitionType != planning.BrokerageInherited || remainder.Lot.Shares != 4 {
				t.Fatal(x, remainder)
			}
			statement := planning.SaveInvestmentAccountRequest{Account: sold.Account, Revision: sold.Revision, ReconcileTrades: true}
			statement.Account.AsOf = "2026-02-28"
			changed := *remainder.Lot
			statement.Account.Holdings = append([]planning.InvestmentHolding(nil), sold.Account.Holdings...)
			changed.AcquisitionType = planning.BrokeragePurchase
			statement.Account.Holdings[1].Lot = &changed
			if _, err = h.SaveInvestmentAccount(ctx, statement); err == nil {
				t.Fatal("reconciliation silently lost inherited treatment")
			}
			statement.Account.Holdings[1] = remainder
			if _, err = h.SaveInvestmentAccount(ctx, statement); err != nil {
				t.Fatal(err)
			}
			if err = h.Close(); err != nil {
				t.Fatal(err)
			}
			h, err = planning.Open(ctx, target)
			if err != nil {
				t.Fatal(err)
			}
			replay, err := h.PostBrokerageTrade(ctx, sell)
			if err != nil || !reflect.DeepEqual(replay, sold) {
				t.Fatal("historical execution changed", err)
			}
			latest, err := h.InvestmentAccount(ctx, account.ID)
			if err != nil || latest.Account.Holdings[1].Term != "long" {
				t.Fatal(latest, err)
			}
			receiving := planning.InvestmentAccount{ID: "second", Name: "Second taxable custodian", Owners: account.Owners, Kind: "brokerage", Institution: "Other", AsOf: "2026-02-28", Balance: planning.KnownBalance(usd(0))}
			to, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: receiving})
			if err != nil {
				t.Fatal(err)
			}
			transfer := planning.BrokerageLotTransferRequest{ID: "delivery", Date: "2026-03-01", FromAccount: account.ID, ToAccount: receiving.ID, FromRevision: latest.Revision, ToRevision: to.Revision, LotID: "estate", Shares: planning.WholeShares(2), Price: usd(1500)}
			moved, err := h.TransferBrokerageLot(ctx, transfer)
			if err != nil || moved.Movement.AcquisitionType != planning.BrokerageInherited || moved.Movement.AllocatedBasis.Cents() != 3335 {
				t.Fatal(moved, err)
			}
			for _, id := range []string{account.ID, receiving.ID} {
				mark, err := h.InvestmentAccount(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				lot := mark.Account.Holdings[1]
				if lot.Lot.AcquisitionType != planning.BrokerageInherited || lot.Lot.Acquired != "2026-02-01" || lot.Term != "long" || lot.Lot.Shares != 2 {
					t.Fatal(lot)
				}
				sale := planning.PostBrokerageTradeRequest{Account: id, Revision: mark.Revision, Trade: planning.BrokerageTrade{ID: "liquidate", Date: "2026-03-02", Side: "sell", LotID: lot.Lot.ID, Symbol: "EX", Shares: 2, Price: usd(1700)}}
				receipt, err := h.PostBrokerageTrade(ctx, sale)
				if err != nil || receipt.Execution.Term != "long" || receipt.Execution.AcquisitionType != planning.BrokerageInherited || receipt.Execution.RealizedGain.Cents() != 65 {
					t.Fatal(receipt, err)
				}
			}
			changed.AcquisitionType = "gift"
			bad := account
			bad.ID = "bad"
			bad.Holdings = append([]planning.InvestmentHolding(nil), account.Holdings...)
			bad.Holdings[1].Lot = &changed
			if _, err = h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: bad}); err == nil {
				t.Fatal("accepted unmodeled gifted basis")
			}
		})
	}
}
