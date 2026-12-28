package main

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
	"time"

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

func TestTackedWashSaleLotAcrossStores(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var (
				h      *planning.Household
				target string
				err    error
			)
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				target = filepath.Join(t.TempDir(), "tacked.sqlite")
				h, err = planning.Open(ctx, target)
			case "postgres":
				target = disposablePostgres(t)
				h, err = planning.Open(ctx, target)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = h.Close() }()

			usd := planning.USDFromCents
			replBasis := usd(100000)
			washAdj := usd(20000)
			freshBasis := usd(100000)
			oldBasis := usd(110000)

			primary := planning.InvestmentAccount{
				ID: "taxable-primary", Name: "Primary Taxable", Owners: []string{"Alex"}, Kind: "brokerage",
				Institution: "Example", AsOf: "2026-12-01", Balance: planning.KnownBalance(usd(180000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "Settled USD", AssetClass: "cash", Value: usd(10000)},
					{
						Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity",
						Value: usd(85000), CostBasis: &replBasis,
						Lot: &planning.BrokerageLot{
							ID:                      "repl-1",
							Acquired:                "2026-11-15",
							HoldingPeriodStart:      "2025-06-01",
							WashSaleBasisAdjustment: &washAdj,
							Shares:                  10,
						},
					},
					{
						Name: "OTHER", Symbol: "OTHER", AssetClass: "us_equity",
						Value: usd(85000), CostBasis: &freshBasis,
						Lot: &planning.BrokerageLot{
							ID:       "fresh-1",
							Acquired: "2026-11-15",
							Shares:   10,
						},
					},
				},
			}
			savedPrimary, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: primary})
			if err != nil {
				t.Fatal(err)
			}
			if savedPrimary.Account.Holdings[1].Term != "long" || savedPrimary.Account.Holdings[2].Term != "short" {
				t.Fatalf("unexpected derived terms on save: %+v", savedPrimary.Account.Holdings)
			}

			// A sibling brokerage holding an older DEMO lot must still detect repl-1's
			// actual 2026-11-15 purchase date as a 30-day wash-sale conflict.
			sibling := planning.InvestmentAccount{
				ID: "taxable-sibling", Name: "Sibling Taxable", Owners: []string{"Alex"}, Kind: "brokerage",
				Institution: "Other", AsOf: "2026-12-01", Balance: planning.KnownBalance(usd(85000)),
				Holdings: []planning.InvestmentHolding{{
					Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity",
					Value: usd(85000), CostBasis: &oldBasis,
					Lot: &planning.BrokerageLot{ID: "old-1", Acquired: "2024-01-10", Shares: 10},
				}},
			}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: sibling}); err != nil {
				t.Fatal(err)
			}

			price, err := planning.ParseUnitPrice("85.00")
			if err != nil {
				t.Fatal(err)
			}
			stamp := time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC)
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
				{Symbol: "DEMO", Price: price, AsOf: stamp, Source: "synthetic"},
				{Symbol: "OTHER", Price: price, AsOf: stamp, Source: "synthetic"},
			}); err != nil {
				t.Fatal(err)
			}

			screen, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
			if err != nil {
				t.Fatal(err)
			}
			if screen.ValuationStatus != "complete" || len(screen.Candidates) != 3 {
				t.Fatalf("unexpected screen result: %+v", screen)
			}
			byLot := map[string]planning.TaxLossHarvestingCandidate{}
			for _, c := range screen.Candidates {
				byLot[c.LotID] = c
			}
			replCand := byLot["repl-1"]
			if replCand.Term != "long" || replCand.Acquired != "2026-11-15" ||
				replCand.CostBasis.Cents() != 100000 || replCand.MarketValue.Cents() != 85000 ||
				replCand.UnrealizedGainLoss.Cents() != -15000 || len(replCand.Conflicts) != 0 {
				t.Fatalf("unexpected repl-1 screen candidate: %+v", replCand)
			}
			freshCand := byLot["fresh-1"]
			if freshCand.Term != "short" || freshCand.Acquired != "2026-11-15" || freshCand.UnrealizedGainLoss.Cents() != -15000 {
				t.Fatalf("unexpected fresh-1 screen candidate: %+v", freshCand)
			}
			oldCand := byLot["old-1"]
			if oldCand.Term != "long" || len(oldCand.Conflicts) != 1 || oldCand.Conflicts[0].Date != "2026-11-15" || oldCand.Conflicts[0].PotentialTreatment != "taxable_deferral" {
				t.Fatalf("expected old-1 to flag repl-1 actual 2026-11-15 purchase, got %+v", oldCand)
			}

			// Selling repl-1 on 2026-12-01 classifies as long-term and preserves adjusted basis and holdingPeriodStart.
			sellRepl := planning.PostBrokerageTradeRequest{
				Account: "taxable-primary", Revision: savedPrimary.Revision,
				Trade: planning.BrokerageTrade{ID: "sell-repl", Date: "2026-12-01", Side: "sell", Symbol: "DEMO", LotID: "repl-1", Shares: 10, Price: usd(8500)},
			}
			soldRepl, err := h.PostBrokerageTrade(ctx, sellRepl)
			if err != nil {
				t.Fatal(err)
			}
			if soldRepl.Execution == nil || soldRepl.Execution.Term != "long" || soldRepl.Execution.Acquired != "2026-11-15" ||
				soldRepl.Execution.HoldingPeriodStart != "2025-06-01" || soldRepl.Execution.AllocatedBasis.Cents() != 100000 ||
				soldRepl.Execution.RealizedGain.Cents() != -15000 {
				t.Fatalf("unexpected repl-1 sale execution: %+v", soldRepl.Execution)
			}

			// Selling untacked fresh-1 on 2026-12-01 classifies as short-term.
			sellFresh := planning.PostBrokerageTradeRequest{
				Account: "taxable-primary", Revision: soldRepl.Revision,
				Trade: planning.BrokerageTrade{ID: "sell-fresh", Date: "2026-12-01", Side: "sell", Symbol: "OTHER", LotID: "fresh-1", Shares: 10, Price: usd(8500)},
			}
			soldFresh, err := h.PostBrokerageTrade(ctx, sellFresh)
			if err != nil {
				t.Fatal(err)
			}
			if soldFresh.Execution == nil || soldFresh.Execution.Term != "short" || soldFresh.Execution.HoldingPeriodStart != "" {
				t.Fatalf("unexpected fresh-1 sale execution: %+v", soldFresh.Execution)
			}

			if backend != "memory" {
				if err := h.Close(); err != nil {
					t.Fatal(err)
				}
				h, err = planning.Open(ctx, target)
				if err != nil {
					t.Fatal(err)
				}
				replay, err := h.PostBrokerageTrade(ctx, sellRepl)
				if err != nil || !reflect.DeepEqual(replay, soldRepl) {
					t.Fatalf("persisted replay diverged: %+v err=%v", replay, err)
				}
			}
		})
	}
}

func TestTackedWashSaleLotCLIAndLegacyCompatibility(t *testing.T) {
	db := filepath.Join(t.TempDir(), "cli-tacked.sqlite")

	// Seed a legacy pre-feature stored account directly via save-investment-account without new fields.
	legacyAcct := `{"account":{"id":"legacy","name":"Legacy","owners":["Alex"],"institution":"Example","kind":"brokerage","asOf":"2026-12-01","balance":{"status":"known","value":{"currency":"USD","amount":"850.00"}},"holdings":[{"name":"OLD","symbol":"OLD","assetClass":"us_equity","value":{"currency":"USD","amount":"850.00"},"costBasis":{"currency":"USD","amount":"1000.00"},"lot":{"id":"old-lot","acquired":"2025-01-10","shares":10}}]}}`
	if env, err := runCLIJSON(t, db, legacyAcct, "ops", "save-investment-account"); err != nil || env["ok"] != true {
		t.Fatalf("legacy save failed: err=%v env=%+v", err, env)
	}

	// Save replacement lot with tacked holdingPeriodStart and washSaleBasisAdjustment via CLI.
	replAcct := `{"account":{"id":"wash","name":"Wash Repl","owners":["Alex"],"institution":"Example","kind":"brokerage","asOf":"2026-12-01","balance":{"status":"known","value":{"currency":"USD","amount":"950.00"}},"holdings":[{"name":"Cash","assetClass":"cash","value":{"currency":"USD","amount":"100.00"}},{"name":"DEMO","symbol":"DEMO","assetClass":"us_equity","value":{"currency":"USD","amount":"850.00"},"costBasis":{"currency":"USD","amount":"1000.00"},"lot":{"id":"repl-1","acquired":"2026-11-15","holdingPeriodStart":"2025-06-01","washSaleBasisAdjustment":{"currency":"USD","amount":"200.00"},"shares":10}}]}}`
	savedEnv, err := runCLIJSON(t, db, replAcct, "ops", "save-investment-account")
	if err != nil || savedEnv["ok"] != true {
		t.Fatalf("tacked save failed: err=%v env=%+v", err, savedEnv)
	}
	savedBytes, _ := json.Marshal(savedEnv["result"])
	var savedDetail planning.InvestmentAccountDetail
	if err := json.Unmarshal(savedBytes, &savedDetail); err != nil {
		t.Fatal(err)
	}
	if savedDetail.Account.Holdings[1].Term != "long" || savedDetail.Account.Holdings[1].Lot.HoldingPeriodStart != "2025-06-01" ||
		savedDetail.Account.Holdings[1].Lot.WashSaleBasisAdjustment == nil || savedDetail.Account.Holdings[1].Lot.WashSaleBasisAdjustment.Cents() != 20000 {
		t.Fatalf("unexpected CLI save result: %+v", savedDetail.Account.Holdings[1])
	}

	quotes := `{"items":[{"symbol":"DEMO","price":{"currency":"USD","amount":"85.00"},"asOf":"2026-12-01T21:00:00Z","source":"synthetic"},{"symbol":"OLD","price":{"currency":"USD","amount":"85.00"},"asOf":"2026-12-01T21:00:00Z","source":"synthetic"}]}`
	if env, err := runCLIJSON(t, db, quotes, "ops", "save-quotes"); err != nil || env["ok"] != true {
		t.Fatalf("save-quotes failed: err=%v env=%+v", err, env)
	}

	screenEnv, err := runCLIJSON(t, db, `{"asOf":"2026-12-01"}`, "ops", "screen-tax-loss-harvesting")
	if err != nil || screenEnv["ok"] != true {
		t.Fatalf("screen failed: err=%v env=%+v", err, screenEnv)
	}
	screenBytes, _ := json.Marshal(screenEnv["result"])
	var screenRes planning.ScreenTaxLossHarvestingResult
	if err := json.Unmarshal(screenBytes, &screenRes); err != nil {
		t.Fatal(err)
	}
	if screenRes.ValuationStatus != "complete" || len(screenRes.Candidates) != 2 {
		t.Fatalf("unexpected CLI screen result: %+v", screenRes)
	}
	var foundRepl bool
	for _, c := range screenRes.Candidates {
		if c.LotID == "repl-1" {
			foundRepl = true
			if c.Term != "long" || c.Acquired != "2026-11-15" || c.CostBasis.Cents() != 100000 || c.UnrealizedGainLoss.Cents() != -15000 {
				t.Fatalf("unexpected CLI repl-1 candidate: %+v", c)
			}
		}
	}
	if !foundRepl {
		t.Fatalf("repl-1 missing from CLI screen candidates: %+v", screenRes.Candidates)
	}

	sellReq := `{"account":"wash","revision":"1","trade":{"id":"sell-repl","date":"2026-12-01","side":"sell","symbol":"DEMO","lotId":"repl-1","shares":10,"price":{"currency":"USD","amount":"85.00"},"commission":{"currency":"USD","amount":"0.00"}}}`
	sellEnv, err := runCLIJSON(t, db, sellReq, "ops", "post-brokerage-trade")
	if err != nil || sellEnv["ok"] != true {
		t.Fatalf("sell failed: err=%v env=%+v", err, sellEnv)
	}
	sellBytes, _ := json.Marshal(sellEnv["result"])
	var sellDetail planning.InvestmentAccountDetail
	if err := json.Unmarshal(sellBytes, &sellDetail); err != nil {
		t.Fatal(err)
	}
	if sellDetail.Execution == nil || sellDetail.Execution.Term != "long" ||
		sellDetail.Execution.HoldingPeriodStart != "2025-06-01" || sellDetail.Execution.RealizedGain.Cents() != -15000 {
		t.Fatalf("unexpected CLI sell execution: %+v", sellDetail.Execution)
	}

	// Invalid holdingPeriodStart > acquired and malformed date fail with invalid_input and exact RFC 6901 pointer.
	for _, tc := range []struct {
		name    string
		payload string
		pointer string
	}{
		{
			name:    "after-acquired",
			payload: `{"account":{"id":"bad1","name":"Bad1","owners":["Alex"],"institution":"Example","kind":"brokerage","asOf":"2026-12-01","balance":{"status":"known","value":{"currency":"USD","amount":"850.00"}},"holdings":[{"name":"DEMO","symbol":"DEMO","assetClass":"us_equity","value":{"currency":"USD","amount":"850.00"},"costBasis":{"currency":"USD","amount":"1000.00"},"lot":{"id":"repl-1","acquired":"2026-11-15","holdingPeriodStart":"2026-11-16","shares":10}}]}}`,
			pointer: "/account/holdings/0/lot/holdingPeriodStart",
		},
		{
			name:    "malformed-date",
			payload: `{"account":{"id":"bad2","name":"Bad2","owners":["Alex"],"institution":"Example","kind":"brokerage","asOf":"2026-12-01","balance":{"status":"known","value":{"currency":"USD","amount":"850.00"}},"holdings":[{"name":"DEMO","symbol":"DEMO","assetClass":"us_equity","value":{"currency":"USD","amount":"850.00"},"costBasis":{"currency":"USD","amount":"1000.00"},"lot":{"id":"repl-1","acquired":"2026-11-15","holdingPeriodStart":"2025-02-29","shares":10}}]}}`,
			pointer: "/account/holdings/0/lot/holdingPeriodStart",
		},
		{
			name:    "negative-wash-adjustment",
			payload: `{"account":{"id":"bad3","name":"Bad3","owners":["Alex"],"institution":"Example","kind":"brokerage","asOf":"2026-12-01","balance":{"status":"known","value":{"currency":"USD","amount":"850.00"}},"holdings":[{"name":"DEMO","symbol":"DEMO","assetClass":"us_equity","value":{"currency":"USD","amount":"850.00"},"costBasis":{"currency":"USD","amount":"1000.00"},"lot":{"id":"repl-1","acquired":"2026-11-15","holdingPeriodStart":"2025-06-01","washSaleBasisAdjustment":{"currency":"USD","amount":"-1.00"},"shares":10}}]}}`,
			pointer: "/account/holdings/0/lot/washSaleBasisAdjustment",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, err := runCLIJSON(t, db, tc.payload, "ops", "save-investment-account")
			if err == nil || env["ok"] != false {
				t.Fatalf("expected invalid_input error, got err=%v env=%+v", err, env)
			}
			errObj, _ := env["error"].(map[string]any)
			if errObj["code"] != "invalid_input" || errObj["pointer"] != tc.pointer {
				t.Fatalf("unexpected error envelope: %+v", env)
			}
		})
	}

	// Regression for PR #606 finding 1 via CLI/SQLite:
	// Existing lot without tacked fields -> unrelated $1 OTHER buy -> save statement
	// adding only holdingPeriodStart -> sell DEMO -> long-term, $1,000 basis, -$150 loss.
	t.Run("retroactive-holding-period-start-allows-sale", func(t *testing.T) {
		initAcct := `{"account":{"id":"retro","name":"Retro","owners":["Alex"],"institution":"Example","kind":"brokerage","asOf":"2026-12-01","balance":{"status":"known","value":{"currency":"USD","amount":"950.00"}},"holdings":[{"name":"Cash","assetClass":"cash","value":{"currency":"USD","amount":"100.00"}},{"name":"DEMO","symbol":"DEMO","assetClass":"us_equity","value":{"currency":"USD","amount":"850.00"},"costBasis":{"currency":"USD","amount":"1000.00"},"lot":{"id":"repl-1","acquired":"2026-11-15","shares":10}}]}}`
		if env, err := runCLIJSON(t, db, initAcct, "ops", "save-investment-account"); err != nil || env["ok"] != true {
			t.Fatalf("initial save failed: err=%v env=%+v", err, env)
		}
		buyOther := `{"account":"retro","revision":"1","trade":{"id":"buy-other","date":"2026-12-01","side":"buy","symbol":"OTHER","shares":1,"price":{"currency":"USD","amount":"1.00"},"commission":{"currency":"USD","amount":"0.00"}}}`
		buyEnv, err := runCLIJSON(t, db, buyOther, "ops", "post-brokerage-trade")
		if err != nil || buyEnv["ok"] != true {
			t.Fatalf("unrelated buy failed: err=%v env=%+v", err, buyEnv)
		}
		buyBytes, _ := json.Marshal(buyEnv["result"])
		var afterBuy planning.InvestmentAccountDetail
		if err := json.Unmarshal(buyBytes, &afterBuy); err != nil {
			t.Fatal(err)
		}
		afterBuy.Account.Holdings[1].Lot.HoldingPeriodStart = "2025-06-01"
		saveReqBytes, err := json.Marshal(planning.SaveInvestmentAccountRequest{
			Account:  afterBuy.Account,
			Revision: afterBuy.Revision,
		})
		if err != nil {
			t.Fatal(err)
		}
		saveEnv, err := runCLIJSON(t, db, string(saveReqBytes), "ops", "save-investment-account")
		if err != nil || saveEnv["ok"] != true {
			t.Fatalf("statement adding holdingPeriodStart failed: err=%v env=%+v", err, saveEnv)
		}
		saveBytes, _ := json.Marshal(saveEnv["result"])
		var afterSave planning.InvestmentAccountDetail
		if err := json.Unmarshal(saveBytes, &afterSave); err != nil {
			t.Fatal(err)
		}
		if afterSave.Revision != "3" || afterSave.Account.Holdings[1].Term != "long" {
			t.Fatalf("expected revision 3 and long term, got rev=%s term=%q", afterSave.Revision, afterSave.Account.Holdings[1].Term)
		}
		sellRetro := `{"account":"retro","revision":"3","trade":{"id":"sell-retro","date":"2026-12-01","side":"sell","symbol":"DEMO","lotId":"repl-1","shares":10,"price":{"currency":"USD","amount":"85.00"},"commission":{"currency":"USD","amount":"0.00"}}}`
		retroSellEnv, err := runCLIJSON(t, db, sellRetro, "ops", "post-brokerage-trade")
		if err != nil || retroSellEnv["ok"] != true {
			t.Fatalf("sale after adding holdingPeriodStart failed: err=%v env=%+v", err, retroSellEnv)
		}
		retroSellBytes, _ := json.Marshal(retroSellEnv["result"])
		var retroSold planning.InvestmentAccountDetail
		if err := json.Unmarshal(retroSellBytes, &retroSold); err != nil {
			t.Fatal(err)
		}
		if retroSold.Execution == nil || retroSold.Execution.Term != "long" ||
			retroSold.Execution.HoldingPeriodStart != "2025-06-01" ||
			retroSold.Execution.AllocatedBasis.Cents() != 100000 ||
			retroSold.Execution.RealizedGain.Cents() != -15000 {
			t.Fatalf("unexpected execution: %+v", retroSold.Execution)
		}
	})

	// Regression for PR #606 finding 2 via CLI/SQLite:
	// Nondividend distribution reduced current costBasis to $125 below $200 washSaleBasisAdjustment.
	t.Run("wash-sale-adjustment-exceeds-reduced-current-basis", func(t *testing.T) {
		rocAcct := `{"account":{"id":"roc-wash","name":"ROC Wash","owners":["Alex"],"institution":"Example","kind":"brokerage","asOf":"2026-12-01","balance":{"status":"known","value":{"currency":"USD","amount":"950.00"}},"holdings":[{"name":"Cash","assetClass":"cash","value":{"currency":"USD","amount":"100.00"}},{"name":"DEMO","symbol":"DEMO","assetClass":"us_equity","value":{"currency":"USD","amount":"850.00"},"costBasis":{"currency":"USD","amount":"125.00"},"lot":{"id":"repl-1","acquired":"2026-11-15","holdingPeriodStart":"2025-06-01","washSaleBasisAdjustment":{"currency":"USD","amount":"200.00"},"shares":10}}]}}`
		rocSaveEnv, err := runCLIJSON(t, db, rocAcct, "ops", "save-investment-account")
		if err != nil || rocSaveEnv["ok"] != true {
			t.Fatalf("save with reduced basis < washSaleBasisAdjustment failed: err=%v env=%+v", err, rocSaveEnv)
		}
		rocSell := `{"account":"roc-wash","revision":"1","trade":{"id":"sell-roc","date":"2026-12-01","side":"sell","symbol":"DEMO","lotId":"repl-1","shares":10,"price":{"currency":"USD","amount":"85.00"},"commission":{"currency":"USD","amount":"0.00"}}}`
		rocSellEnv, err := runCLIJSON(t, db, rocSell, "ops", "post-brokerage-trade")
		if err != nil || rocSellEnv["ok"] != true {
			t.Fatalf("sale of reduced-basis wash lot failed: err=%v env=%+v", err, rocSellEnv)
		}
		rocSellBytes, _ := json.Marshal(rocSellEnv["result"])
		var rocSold planning.InvestmentAccountDetail
		if err := json.Unmarshal(rocSellBytes, &rocSold); err != nil {
			t.Fatal(err)
		}
		if rocSold.Execution == nil || rocSold.Execution.Term != "long" ||
			rocSold.Execution.HoldingPeriodStart != "2025-06-01" ||
			rocSold.Execution.AllocatedBasis.Cents() != 12500 ||
			rocSold.Execution.RealizedGain.Cents() != 72500 {
			t.Fatalf("unexpected execution on reduced-basis lot: %+v", rocSold.Execution)
		}
	})
}
