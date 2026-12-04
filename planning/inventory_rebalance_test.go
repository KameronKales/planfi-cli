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
			save := func(a planning.InvestmentAccount, rev int64) {
				t.Helper()
				if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: a, Revision: rev}); err != nil {
					t.Fatal(err)
				}
			}
			for _, a := range fixture.Accounts {
				save(a, 0)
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
			save(a, 1)
			if _, err := h.RebalanceWithAccounts(ctx, q); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal(err)
			}
			q.ExpectedRevisions[a.ID] = 2
			missing := preview()
			if missing.Proposal != nil || len(missing.Missing) == 0 {
				t.Fatal(missing)
			}
			a.Holdings = nil
			save(a, 2)
			q.ExpectedRevisions[a.ID] = 3
			residual := preview()
			amount, known := residual.Sources[1].UnitemizedBalance.Value()
			if residual.Proposal != nil || !known || amount.Cents() != 200000 {
				t.Fatal(residual)
			}
			a = fixture.Accounts[1]
			a.Holdings[0].CostBasis = nil
			save(a, 3)
			q.ExpectedRevisions[a.ID] = 4
			if x := preview(); x.Proposal != nil || len(x.Missing) == 0 {
				t.Fatal(x)
			}
			a = fixture.Accounts[1]
			a.AsOf = "2026-02-28"
			save(a, 4)
			q.ExpectedRevisions[a.ID] = 5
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
