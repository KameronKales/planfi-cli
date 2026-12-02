package main

import (
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestInvestmentInventoryAcrossStores(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			var target string
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				target = filepath.Join(t.TempDir(), "household.sqlite")
				h, err = planning.Open(ctx, target)
			case "postgres":
				target = disposablePostgres(t)
				h, err = planning.Open(ctx, target)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			usd := planning.USDFromCents
			known := func(c int64) planning.Balance { return planning.KnownBalance(usd(c)) }
			former := planning.InvestmentAccount{
				ID: "old-plan", Name: "Former plan", Owners: []string{"Avery"}, Institution: "Meadow", Employer: "Finch Works", Kind: "401k", AsOf: "2026-11-30", Balance: known(120007),
				Holdings: []planning.InvestmentHolding{{Name: "Core fund", Symbol: "FIXTURE", Value: usd(70007)}},
			}
			first, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: former})
			if err != nil || first.Revision != 1 || first.HoldingsStatus != "partial" || first.ItemizedValue.Cents() != 70007 {
				t.Fatal(first, err)
			}
			if residual, ok := first.UnitemizedBalance.Value(); !ok || residual.Cents() != 50000 {
				t.Fatal(residual, ok)
			}
			if _, err = h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: former}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal(err)
			}
			current := former
			current.ID = "new-plan"
			current.Name = "Current plan"
			current.Employer = "New River"
			current.Holdings = nil
			current.Balance = known(0)
			hsa := planning.InvestmentAccount{ID: "hsa", Name: "Medical", Owners: []string{"Blair"}, Kind: "hsa", Institution: "Bay"}
			joint := planning.InvestmentAccount{ID: "broker", Name: "Joint assets", Owners: []string{"Avery", "Blair"}, Kind: "brokerage", Institution: "Bay", Balance: known(30005), AsOf: "2026-12-01"}
			for _, a := range []planning.InvestmentAccount{current, hsa, joint} {
				if _, err = h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: a}); err != nil {
					t.Fatal(err)
				}
			}
			report, err := h.InvestmentAccounts(ctx, planning.InvestmentAccountFilter{})
			if err != nil || report.KnownBalanceTotal.Cents() != 150012 || report.UnknownBalanceCount != 1 || len(report.Accounts) != 4 || report.EarliestAsOf != "2026-11-30" || report.LatestAsOf != "2026-12-01" || len(report.ByInstitution) != 2 || report.ByInstitution[0].Institution != "Bay" || report.ByInstitution[0].KnownBalanceTotal.Cents() != 30005 || report.ByInstitution[0].UnknownBalanceCount != 1 {
				t.Fatal(report, err)
			}
			filtered, err := h.InvestmentAccounts(ctx, planning.InvestmentAccountFilter{Owner: "avery", Institution: "MEADOW", Kind: "401k", Search: "Finch"})
			if err != nil || len(filtered.Accounts) != 1 || filtered.Accounts[0].Account.ID != "old-plan" {
				t.Fatal(filtered, err)
			}
			got, err := h.InvestmentAccount(ctx, "FORMER PLAN")
			if err != nil || !reflect.DeepEqual(got, first) {
				t.Fatal(got, err)
			}
			bad := former
			bad.AsOf = "2026-02-29"
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: bad, Revision: 1}); err == nil {
				t.Fatal("invalid date accepted")
			}
			again, err := h.InvestmentAccount(ctx, former.ID)
			if err != nil || !reflect.DeepEqual(again, first) {
				t.Fatal(again, err)
			}
			current.Name = former.Name
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: current, Revision: 1}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.InvestmentAccount(ctx, former.Name); err == nil || !strings.Contains(err.Error(), "multiple") {
				t.Fatal(err)
			}
			if _, err := h.InvestmentAccount(ctx, "missing"); !errors.Is(err, household.ErrNotFound) {
				t.Fatal(err)
			}
			former.Holdings[0].Value = usd(125007)
			last, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: former, Revision: 1})
			if err != nil || last.Revision != 2 || last.HoldingsStatus != "over-itemized" {
				t.Fatal(last, err)
			}
			if v, ok := last.UnitemizedBalance.Value(); !ok || v.Cents() != -5000 {
				t.Fatal(v, ok)
			}
			stale := planning.SaveInvestmentAccountRequest{Account: former, Revision: 1}
			if _, err := h.SaveInvestmentAccount(ctx, stale); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal(err)
			}
			// Both editors observed revision two. Exactly one edit can commit.
			edit := planning.SaveInvestmentAccountRequest{Account: former, Revision: 2}
			start := make(chan struct{})
			results := make(chan error, 2)
			for range 2 {
				go func() { <-start; _, err := h.SaveInvestmentAccount(ctx, edit); results <- err }()
			}
			close(start)
			one, two := <-results, <-results
			if !(one == nil && errors.Is(two, planning.ErrRevisionConflict) || two == nil && errors.Is(one, planning.ErrRevisionConflict)) {
				t.Fatal(one, two)
			}
			last, err = h.InvestmentAccount(ctx, former.ID)
			if err != nil || last.Revision != 3 {
				t.Fatal(last, err)
			}

			flow := planning.InvestmentFlow{ID: "deposit", Date: "2026-12-01", ToAccount: former.ID, Amount: usd(1007)}
			if _, err := h.SaveInvestmentFlow(ctx, flow); err != nil {
				t.Fatal(err)
			}
			if history, e := h.InvestmentValuations(ctx, former.ID); e != nil || len(history) != 3 {
				t.Fatal(history, e)
			}
			if target != "" {
				copyPath := filepath.Join(t.TempDir(), "copy.sqlite")
				if err = storage.Copy(ctx, target, copyPath); err != nil {
					t.Fatal(err)
				}
				rec, err := storage.Verify(ctx, copyPath)
				if err != nil || rec.Records["investment_account"] != 4 || rec.Records["investment_valuation"] != 7 || rec.Records["investment_flow"] != 1 {
					t.Fatal(rec, err)
				}
				copyHouse, err := planning.Open(ctx, copyPath)
				if err != nil {
					t.Fatal(err)
				}
				defer copyHouse.Close()
				r, e := copyHouse.PortfolioPerformance(ctx, planning.PortfolioPerformanceRequest{AccountIDs: []string{former.ID}, From: "2026-11-30", Through: "2026-12-01"})
				if e != nil || len(r.Flows) != 1 || r.Household.NetExternalFlow.Cents() != 1007 {
					t.Fatal(r, e)
				}
				copied, err := copyHouse.InvestmentAccount(ctx, former.ID)
				if err != nil || !reflect.DeepEqual(copied, last) {
					t.Fatal(copied, err)
				}
				if backend == "sqlite" {
					backup := filepath.Join(t.TempDir(), "backup.sqlite")
					if rec, err = storage.Backup(ctx, target, backup); err != nil || rec.Records["investment_account"] != 4 || rec.Records["investment_valuation"] != 7 || rec.Records["investment_flow"] != 1 {
						t.Fatal(rec, err)
					}
				}
			}
		})
	}
}

func TestInventoryGuardsAndKnownZero(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	a := planning.InvestmentAccount{ID: "example", Name: "Example", Kind: "hsa", Institution: "Sample", Owners: []string{"Avery"}, Balance: planning.KnownBalance(planning.USDFromCents(0)), AsOf: "2026-12-01"}
	for _, tc := range []struct {
		path string
		edit func(*planning.InvestmentAccount)
	}{
		{"/account/asOf", func(a *planning.InvestmentAccount) { a.AsOf = "" }},
		{"/account/id", func(a *planning.InvestmentAccount) { a.ID = "\x00" }},
		{"/account/kind", func(a *planning.InvestmentAccount) { a.Kind = "business-loan" }},
		{"/account/owners", func(a *planning.InvestmentAccount) { a.Owners = []string{"Avery", "Avery"} }},
		{"/account/owners", func(a *planning.InvestmentAccount) { a.Owners = []string{"Avery", "Blair"} }},
		{"/account/holdings/0/value", func(a *planning.InvestmentAccount) {
			a.Holdings = []planning.InvestmentHolding{{Name: "Fund", Value: planning.USDFromCents(-1)}}
		}},
		{"/account/holdings/1/value", func(a *planning.InvestmentAccount) {
			a.Holdings = []planning.InvestmentHolding{{Name: "A", Value: planning.USDFromCents(math.MaxInt64)}, {Name: "B", Value: planning.USDFromCents(1)}}
		}},
	} {
		bad := a
		tc.edit(&bad)
		_, err = h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: bad})
		p, _ := planning.InputPointer(err)
		if p != tc.path {
			t.Fatal(p, err)
		}
	}
	out, err := h.InvestmentAccounts(ctx, planning.InvestmentAccountFilter{})
	if err != nil || len(out.Accounts) != 0 {
		t.Fatal(out, err)
	}
	save := func(a planning.InvestmentAccount) planning.InvestmentAccountDetail {
		t.Helper()
		d, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: a})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := save(a)
	if v, known := d.Account.Balance.Value(); !known || v.Cents() != 0 || d.HoldingsStatus != "unitemized" {
		t.Fatal(d)
	}
	a.ID = "unverified"
	a.Balance = planning.Balance{}
	a.Holdings = []planning.InvestmentHolding{{Name: "Fund", Value: planning.USDFromCents(700)}}
	d = save(a)
	if _, known := d.UnitemizedBalance.Value(); known || d.HoldingsStatus != "unverified" {
		t.Fatal(d)
	}
	a.ID = "balanced"
	a.Balance = planning.KnownBalance(planning.USDFromCents(700))
	d = save(a)
	if d.HoldingsStatus != "reconciled" {
		t.Fatal(d)
	}
	a.ID = "max"
	a.Balance = planning.KnownBalance(planning.USDFromCents(math.MaxInt64))
	save(a)
	if _, err = h.InvestmentAccounts(ctx, planning.InvestmentAccountFilter{}); err == nil {
		t.Fatal("inventory total overflow accepted")
	}
}
