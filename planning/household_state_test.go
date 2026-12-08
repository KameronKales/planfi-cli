package planning_test

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestHouseholdStateSummaryIsolatesDomainChanges(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			empty, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if empty.Digest == "" || empty.Budget.Count != 0 || empty.Scenarios.Count != 0 || empty.Quotes.Count != 0 {
				t.Fatalf("unexpected empty state: %+v", empty)
			}

			// Mutate Budget only.
			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(100000), ""); err != nil {
				t.Fatal(err)
			}
			afterBudget, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if afterBudget.Budget.Digest == empty.Budget.Digest || afterBudget.Digest == empty.Digest {
				t.Fatalf("expected budget and overall digests to advance")
			}
			if afterBudget.Scenarios.Digest != empty.Scenarios.Digest || afterBudget.Quotes.Digest != empty.Quotes.Digest || afterBudget.Accounts.Digest != empty.Accounts.Digest {
				t.Fatalf("unrelated domains changed after budget write")
			}

			// Mutate Quotes only.
			price, _ := planning.ParseUnitPrice("42.125")
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{Symbol: "TEST", Price: price, AsOf: time.Date(2026, 1, 15, 16, 0, 0, 0, time.UTC), Source: "synthetic"}}); err != nil {
				t.Fatal(err)
			}
			afterQuote, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if afterQuote.Quotes.Digest == afterBudget.Quotes.Digest || afterQuote.Quotes.Count != 1 {
				t.Fatalf("expected quotes digest to advance: %+v", afterQuote.Quotes)
			}
			if afterQuote.Budget.Digest != afterBudget.Budget.Digest || afterQuote.Scenarios.Digest != afterBudget.Scenarios.Digest {
				t.Fatalf("unrelated domains changed after quote write")
			}

			// Mutate Scenarios only.
			plan := planning.Plan{
				Age: new(40.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 30,
				DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.02),
				Stocks: planning.Stocks{InitialValue: planning.USDFromCents(2500000)},
			}
			if _, err := h.CreateScenario(ctx, "base", plan); err != nil {
				t.Fatal(err)
			}
			afterScenario, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if afterScenario.ScenarioRevisions["base"] != 1 || afterScenario.Scenarios.Digest == afterQuote.Scenarios.Digest {
				t.Fatalf("expected scenario revision 1 and updated digest: %+v", afterScenario)
			}
			if afterScenario.Budget.Digest != afterQuote.Budget.Digest || afterScenario.Quotes.Digest != afterQuote.Quotes.Digest {
				t.Fatalf("unrelated domains changed after scenario write")
			}
		})
	}
}

func TestHouseholdStateSummaryCanonicalCrossBackendAndCopy(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()

	populate := func(t *testing.T, h *planning.Household) planning.HouseholdState {
		t.Helper()
		price, err := planning.ParseUnitPrice("42.125")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
			Symbol: "TEST",
			Price:  price,
			AsOf:   time.Date(2026, 1, 15, 16, 0, 0, 0, time.UTC),
			Source: "synthetic",
		}}); err != nil {
			t.Fatal(err)
		}
		plan := planning.Plan{
			Age: new(40.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 30,
			DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.02),
			Stocks: planning.Stocks{InitialValue: planning.USDFromCents(2500000)},
		}
		if _, err := h.CreateScenario(ctx, "base", plan); err != nil {
			t.Fatal(err)
		}
		acct := planning.InvestmentAccount{
			ID: "broker", Name: "Brokerage", Kind: "brokerage", Owners: []string{"Juniper"}, Institution: "Example",
			AsOf: "2026-01-31", Balance: planning.KnownBalance(planning.USDFromCents(100000)),
			Holdings: []planning.InvestmentHolding{{Name: "Cash", AssetClass: "cash", Value: planning.USDFromCents(100000)}},
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
			t.Fatal(err)
		}
		state, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}

	memStore := memory.New()
	memH, err := planning.WithStore(memStore)
	if err != nil {
		t.Fatal(err)
	}
	defer memH.Close()
	memState := populate(t, memH)

	sqlPath := filepath.Join(t.TempDir(), "canonical.sqlite")
	sqlH, err := planning.Open(ctx, sqlPath)
	if err != nil {
		t.Fatal(err)
	}
	sqlState := populate(t, sqlH)
	if err := sqlH.Close(); err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(memState, sqlState) {
		t.Fatalf("memory vs sqlite StateSummary mismatch:\nmemory: %+v\nsqlite: %+v", memState, sqlState)
	}

	// Now also populate Budget (which carries wall-clock timestamps on individual writes)
	// and verify storage.Copy between SQLite and memory preserves StateSummary identically.
	sqlH2, err := planning.Open(ctx, sqlPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlH2.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(123456), ""); err != nil {
		t.Fatal(err)
	}
	beforeCopy, err := sqlH2.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlH2.Close(); err != nil {
		t.Fatal(err)
	}

	copiedPath := filepath.Join(t.TempDir(), "copied.sqlite")
	if err := storage.Copy(ctx, sqlPath, copiedPath); err != nil {
		t.Fatal(err)
	}
	copiedH, err := planning.Open(ctx, copiedPath)
	if err != nil {
		t.Fatal(err)
	}
	defer copiedH.Close()
	afterCopy, err := copiedH.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(beforeCopy, afterCopy) {
		t.Fatalf("storage.Copy changed StateSummary:\nbefore (sqlite): %+v\nafter  (copied): %+v", beforeCopy, afterCopy)
	}
}
