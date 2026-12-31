package planning_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

type borrowedTestStore struct{ household.Store }

func (borrowedTestStore) Close() error { return nil }

func registerMemoryStoreTarget(t *testing.T, st household.Store) string {
	t.Helper()
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatal(err)
	}
	scheme := "testcopy" + hex.EncodeToString(suffix[:])
	if err := planning.RegisterStore(scheme, func(context.Context, string) (household.Store, error) {
		return borrowedTestStore{st}, nil
	}); err != nil {
		t.Fatal(err)
	}
	return scheme + "://household"
}

func domainStates(s planning.HouseholdState) map[string]planning.DomainState {
	return map[string]planning.DomainState{
		"budget":                 s.Budget,
		"bank":                   s.Bank,
		"envelopes":              s.Envelopes,
		"loans":                  s.Loans,
		"scenarios":              s.Scenarios,
		"accounts":               s.Accounts,
		"quotes":                 s.Quotes,
		"currency":               s.Currency,
		"reference":              s.Reference,
		"reviews":                s.Reviews,
		"householdEntities":      s.HouseholdEntities,
		"estateInstruments":      s.EstateInstruments,
		"ownershipEdges":         s.OwnershipEdges,
		"documents":              s.Documents,
		"advisors":               s.Advisors,
		"otherAssets":            s.OtherAssets,
		"insurancePolicies":      s.InsurancePolicies,
		"householdMandate":       s.HouseholdMandate,
		"changeProposals":        s.ChangeProposals,
		"decisionRecords":        s.DecisionRecords,
		"exceptionStates":        s.ExceptionStates,
		"monthlyCloses":          s.MonthlyCloses,
		"dataSources":            s.DataSources,
		"syncCoverages":          s.SyncCoverages,
		"sourceRecords":          s.SourceRecords,
		"householdGoals":         s.HouseholdGoals,
		"householdLifeEvents":    s.HouseholdLifeEvents,
		"baselinePlans":          s.BaselinePlans,
		"taxYearPositions":       s.TaxYearPositions,
		"privateBusinessK1s":     s.PrivateBusinessK1s,
		"evidenceRefs":           s.EvidenceRefs,
		"extractionIntakes":      s.ExtractionIntakes,
		"closePolicy":            s.ClosePolicy,
		"standingAuthorizations": s.StandingAuthorizations,
		"standingAuthUsages":     s.StandingAuthUsages,
	}
}

func assertOnlyDomainChanged(t *testing.T, changed string, before, after planning.HouseholdState) {
	t.Helper()
	if after.Digest == before.Digest {
		t.Fatalf("%s mutation did not advance overall Digest", changed)
	}
	b := domainStates(before)
	a := domainStates(after)
	for name, beforeDomain := range b {
		afterDomain := a[name]
		if name == changed {
			if afterDomain.Digest == beforeDomain.Digest {
				t.Fatalf("expected %s domain digest to advance: before=%+v after=%+v", name, beforeDomain, afterDomain)
			}
			continue
		}
		if afterDomain != beforeDomain {
			t.Fatalf("unrelated domain %q changed after %s mutation: before=%+v after=%+v", name, changed, beforeDomain, afterDomain)
		}
	}
}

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

			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if state.Digest == "" || state.BudgetCursor != 0 || state.ReportingCurrency != "USD" || state.LatestQuoteAsOf != nil {
				t.Fatalf("unexpected empty state metadata: %+v", state)
			}
			for name, ds := range domainStates(state) {
				if ds.Count != 0 || ds.Digest == "" {
					t.Fatalf("unexpected empty domain %s: %+v", name, ds)
				}
			}

			// 1. Mutate Budget (@cash and scheduled entry).
			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(500000), ""); err != nil {
				t.Fatal(err)
			}
			next, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "budget", state, next)
			if next.Budget.Count != 1 || next.BudgetCursor != 1 {
				t.Fatalf("unexpected budget state after opening cash: count=%d cursor=%d", next.Budget.Count, next.BudgetCursor)
			}
			state = next

			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID:        "rent",
				Name:      "Rent",
				Kind:      planning.Expense,
				Category:  "housing",
				Frequency: planning.Monthly,
				StartDate: "2026-01-01",
				Amount:    planning.USDFromCents(200000),
			}, ""); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "budget", state, next)
			if next.Budget.Count != 2 || next.BudgetCursor != 2 {
				t.Fatalf("unexpected budget state after save-entry: count=%d cursor=%d", next.Budget.Count, next.BudgetCursor)
			}
			state = next

			// 2. Mutate Bank (@bank/ manual posting and @merchant-rule/).
			posting, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          "groceries-1",
				Destination: "checking",
				Date:        "2026-01-05",
				Payee:       "Corner Market",
				Amount:      planning.USDFromCents(-7500),
				Category:    "groceries",
			})
			if err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "bank", state, next)
			if next.Bank.Count != 1 || next.BudgetCursor != 3 {
				t.Fatalf("unexpected bank state after manual posting: count=%d cursor=%d", next.Bank.Count, next.BudgetCursor)
			}
			state = next

			if _, err := h.SaveMerchantRule(ctx, planning.MerchantRule{
				ID:            "market",
				PayeeContains: "Corner Market",
				Category:      "groceries",
			}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "bank", state, next)
			if next.Bank.Count != 2 || next.BudgetCursor != 4 {
				t.Fatalf("unexpected bank state after merchant rule: count=%d cursor=%d", next.Bank.Count, next.BudgetCursor)
			}
			state = next

			// 3. Mutate Envelopes (@envelope/ and @spending-target/).
			if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{
				ID:     "fund-groceries",
				Date:   "2026-01-06",
				To:     "groceries",
				Amount: planning.USDFromCents(20000),
			}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "envelopes", state, next)
			if next.Envelopes.Count != 1 || next.BudgetCursor != 5 {
				t.Fatalf("unexpected envelopes state after move: count=%d cursor=%d", next.Envelopes.Count, next.BudgetCursor)
			}
			state = next

			targetAmt := planning.USDFromCents(50000)
			if _, err := h.SaveCategorySpendingTarget(ctx, planning.SaveCategorySpendingTargetRequest{
				Month:    "2026-01",
				Category: "groceries",
				Target:   &targetAmt,
			}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "envelopes", state, next)
			if next.Envelopes.Count != 2 || next.BudgetCursor != 6 {
				t.Fatalf("unexpected envelopes state after spending target: count=%d cursor=%d", next.Envelopes.Count, next.BudgetCursor)
			}
			state = next

			// 4. Mutate Loans (@lender-loan/, @escrow/, @reimbursement/).
			openingEscrow := planning.USDFromCents(150000)
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:            "home-mortgage",
				Date:          "2026-01-01",
				Principal:     planning.USDFromCents(30000000),
				OpeningEscrow: &openingEscrow,
			}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "loans", state, next)
			if next.Loans.Count != 1 || next.BudgetCursor != 7 {
				t.Fatalf("unexpected loans state after save-lender-loan: count=%d cursor=%d", next.Loans.Count, next.BudgetCursor)
			}
			state = next

			if _, err := h.RecordEscrowDisbursement(ctx, planning.EscrowDisbursement{
				LoanID:   "home-mortgage",
				ID:       "tax-q1",
				Date:     "2026-01-10",
				Category: "property-tax",
				Amount:   planning.USDFromCents(50000),
			}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "loans", state, next)
			if next.Loans.Count != 2 || next.BudgetCursor != 8 {
				t.Fatalf("unexpected loans state after escrow disbursement: count=%d cursor=%d", next.Loans.Count, next.BudgetCursor)
			}
			state = next

			if _, err := h.SaveReimbursementClaim(ctx, planning.SaveReimbursementClaimRequest{
				Claim: planning.ReimbursementClaim{
					ID:            "work-lunch",
					Payer:         "Employer",
					Expense:       planning.ClaimPosting{Destination: posting.Destination, FITID: posting.FITID},
					ClaimedAmount: planning.USDFromCents(5000),
				},
			}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "loans", state, next)
			if next.Loans.Count != 3 || next.BudgetCursor != 9 {
				t.Fatalf("unexpected loans state after reimbursement claim: count=%d cursor=%d", next.Loans.Count, next.BudgetCursor)
			}
			state = next

			// 5. Mutate Accounts (v1/inventory + v1/valuation, then v1/investflow).
			acct := planning.InvestmentAccount{
				ID: "broker", Name: "Brokerage", Kind: "brokerage", Owners: []string{"Juniper"}, Institution: "Example",
				AsOf: "2026-01-31", Balance: planning.KnownBalance(planning.USDFromCents(100000)),
				Holdings: []planning.InvestmentHolding{{Name: "Cash", AssetClass: "cash", Value: planning.USDFromCents(100000)}},
			}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "accounts", state, next)
			if next.Accounts.Count != 2 || next.AccountRevisions["broker"] != "1" || next.BudgetCursor != 9 {
				t.Fatalf("unexpected accounts state after save-investment-account: %+v", next)
			}
			state = next

			if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
				ID:        "dep-1",
				Date:      "2026-02-01",
				ToAccount: "broker",
				Amount:    planning.USDFromCents(25000),
			}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "accounts", state, next)
			if next.Accounts.Count != 3 || next.BudgetCursor != 9 {
				t.Fatalf("unexpected accounts state after save-investment-flow: %+v", next)
			}
			state = next

			// 6. Mutate Quotes and verify LatestQuoteAsOf tracks max UTC timestamp.
			price, _ := planning.ParseUnitPrice("42.125")
			t1 := time.Date(2026, 1, 10, 16, 0, 0, 0, time.UTC)
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{Symbol: "TEST1", Price: price, AsOf: t1, Source: "synthetic"}}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "quotes", state, next)
			if next.Quotes.Count != 1 || next.LatestQuoteAsOf == nil || !next.LatestQuoteAsOf.Equal(t1) {
				t.Fatalf("unexpected quotes state after first quote: count=%d latest=%v", next.Quotes.Count, next.LatestQuoteAsOf)
			}
			state = next

			t2 := time.Date(2026, 1, 20, 21, 30, 0, 0, time.UTC)
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{Symbol: "TEST2", Price: price, AsOf: t2, Source: "synthetic"}}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "quotes", state, next)
			if next.Quotes.Count != 2 || next.LatestQuoteAsOf == nil || !next.LatestQuoteAsOf.Equal(t2) {
				t.Fatalf("expected LatestQuoteAsOf=%v, got %v", t2, next.LatestQuoteAsOf)
			}
			state = next

			tMid := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{Symbol: "TEST3", Price: price, AsOf: tMid, Source: "synthetic"}}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "quotes", state, next)
			if next.Quotes.Count != 3 || next.LatestQuoteAsOf == nil || !next.LatestQuoteAsOf.Equal(t2) {
				t.Fatalf("older quote should not regress LatestQuoteAsOf: want=%v got=%v", t2, next.LatestQuoteAsOf)
			}
			state = next

			// 7. Mutate Scenarios only.
			plan := planning.Plan{
				Age: new(40.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 30,
				DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.02),
				Stocks: planning.Stocks{InitialValue: planning.USDFromCents(2500000)},
			}
			if _, err := h.CreateScenario(ctx, "base", plan); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "scenarios", state, next)
			if next.ScenarioRevisions["base"] != "1" {
				t.Fatalf("expected scenario revision 1: %+v", next.ScenarioRevisions)
			}
			state = next

			// 8. Mutate Currency and verify ReportingCurrency.
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "currency", state, next)
			if next.Currency.Count != 1 || next.ReportingCurrency != "EUR" {
				t.Fatalf("expected currency count 1 and reportingCurrency EUR: %+v", next)
			}
		})
	}
}

func TestHouseholdStateSummaryValuationReferenceReviewsAndBankPrefixesIsolation(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var st household.Store
			var err error
			if backend == "memory" {
				st = memory.New()
			} else {
				requireSQLite(t)
				st, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "lowlevel.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
			}
			h, err := planning.WithStore(st)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			putAndAssert := func(t *testing.T, expectedDomain string, key household.Key, value any) {
				t.Helper()
				if err := st.Update(ctx, func(w household.Writer) error {
					return storage.Put(w, key, value)
				}); err != nil {
					t.Fatal(err)
				}
				next, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatal(err)
				}
				assertOnlyDomainChanged(t, expectedDomain, state, next)
				state = next
			}

			// v1/valuation advances only Accounts.
			putAndAssert(t, "accounts", storage.K("valuation", "acct-1", "00000000000000000001"), map[string]any{
				"revision":     1,
				"account_json": `{"id":"acct-1"}`,
			})
			if state.Accounts.Count != 1 {
				t.Fatalf("expected accounts count 1 after valuation write, got %d", state.Accounts.Count)
			}

			// v1/reference advances only Reference.
			putAndAssert(t, "reference", storage.K("reference", "history"), storage.Reference{
				Provider: "synthetic",
				Loaded:   "2026-01-01T00:00:00Z",
				Payload:  []byte(`{"rows":1}`),
			})
			if state.Reference.Count != 1 {
				t.Fatalf("expected reference count 1, got %d", state.Reference.Count)
			}

			// Create a scenario first so SQLite foreign keys on review/transfer/statement are satisfied.
			plan := planning.Plan{
				Age: new(40.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 30,
				DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.02),
				Stocks: planning.Stocks{InitialValue: planning.USDFromCents(2500000)},
			}
			if _, err := h.CreateScenario(ctx, "base", plan); err != nil {
				t.Fatal(err)
			}
			nextScen, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "scenarios", state, nextScen)
			state = nextScen

			// Each of v1/dataset, v1/review, v1/transfer, v1/statement advances only Reviews.
			putAndAssert(t, "reviews", storage.K("dataset", "abc123"), storage.Dataset{
				Payload: []byte(`{"months":12}`),
			})
			putAndAssert(t, "reviews", storage.K("review", "base", "2026-01-31"), storage.SavedReview{
				Digest: "abc123",
				Report: []byte(`{"netWorth":"100.00"}`),
			})
			putAndAssert(t, "reviews", storage.K("transfer", "xfer-1"), map[string]any{
				"scenario_id":  "base",
				"posted_on":    "2026-01-15",
				"from_account": "budget",
				"to_account":   "brokerage",
				"amount_cents": 50000,
			})
			putAndAssert(t, "reviews", storage.K("statement", "base", "2026-01-31"), storage.Statement{
				JSON: `{"asOf":"2026-01-31"}`,
			})
			if state.Reviews.Count != 4 {
				t.Fatalf("expected reviews count 4 across review/dataset/transfer/statement, got %d", state.Reviews.Count)
			}

			// Legacy undated quote advances only Quotes without populating LatestQuoteAsOf.
			putAndAssert(t, "quotes", storage.K("quote", "LEGACY"), storage.Quote{
				Price:  80.0,
				AsOf:   nil,
				Source: "legacy",
			})
			if state.Quotes.Count != 1 || state.LatestQuoteAsOf != nil {
				t.Fatalf("expected legacy quote count 1 and nil LatestQuoteAsOf, got count=%d asOf=%v", state.Quotes.Count, state.LatestQuoteAsOf)
			}

			// All auxiliary Bank @-prefixes advance only Bank.
			for i, keyID := range []string{
				"@bank-csv-reference/tok-1",
				"@bank-correction/corr-1",
				"@bank-balance/bal-1",
				"@bank-close/close-1",
			} {
				putAndAssert(t, "bank", storage.K("budget", keyID), map[string]any{
					"revision": "rev-1",
					"payload":  `"ok"`,
				})
				if state.Bank.Count != i+1 {
					t.Fatalf("expected bank count %d after %s, got %d", i+1, keyID, state.Bank.Count)
				}
			}
		})
	}
}

func TestHouseholdStateSummaryCanonicalCrossBackendAndCopy(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()

	populateDeterministic := func(t *testing.T, st household.Store, h *planning.Household) planning.HouseholdState {
		t.Helper()
		price, err := planning.ParseUnitPrice("42.125")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "TEST1", Price: price, AsOf: time.Date(2026, 1, 15, 16, 0, 0, 0, time.UTC), Source: "synthetic"},
			{Symbol: "TEST2", Price: price, AsOf: time.Date(2026, 1, 18, 20, 0, 0, 0, time.UTC), Source: "synthetic"},
		}); err != nil {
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
		if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
			ID: "flow-1", Date: "2026-02-01", ToAccount: "broker", Amount: planning.USDFromCents(10000),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
			t.Fatal(err)
		}
		// Seed deterministic Reference, Reviews, and partitioned v1/budget + v1/history rows directly.
		if err := st.Update(ctx, func(w household.Writer) error {
			writes := []struct {
				k household.Key
				v any
			}{
				{storage.K("reference", "history"), storage.Reference{Provider: "synthetic", Loaded: "2026-01-01T00:00:00Z", Payload: []byte(`{"v":1}`)}},
				{storage.K("dataset", "d1"), storage.Dataset{Payload: []byte(`{"n":1}`)}},
				{storage.K("review", "base", "2026-01-31"), storage.SavedReview{Digest: "d1", Report: []byte(`{"ok":true}`)}},
				{storage.K("transfer", "t1"), map[string]any{"scenario_id": "base", "posted_on": "2026-01-15", "from_account": "budget", "to_account": "brokerage", "amount_cents": 10000}},
				{storage.K("statement", "base", "2026-01-31"), storage.Statement{JSON: `{"asOf":"2026-01-31"}`}},
				{storage.K("budget", "@cash"), map[string]any{"revision": "r-cash", "payload": `{"cash_cents":100000,"as_of":"2026-01-01"}`}},
				{storage.K("budget", "@bank/p1"), map[string]any{"revision": "r-bank", "payload": `{"key":"p1"}`}},
				{storage.K("budget", "@envelope/e1"), map[string]any{"revision": "r-env", "payload": `{"ID":"e1"}`}},
				{storage.K("budget", "@lender-loan/l1"), map[string]any{"revision": "r-loan", "payload": `{"ID":"l1"}`}},
				{storage.K("history", "00000000000000000004"), map[string]any{"at_ms": 1700000000000, "actor": "local", "id": "@lender-loan/l1", "old_payload": nil, "new_payload": `{"ID":"l1"}`}},
			}
			for _, item := range writes {
				if err := storage.Put(w, item.k, item.v); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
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
	memState := populateDeterministic(t, memStore, memH)

	sqlPath := filepath.Join(t.TempDir(), "canonical.sqlite")
	sqlStore, err := storage.OpenStore(ctx, sqlPath)
	if err != nil {
		t.Fatal(err)
	}
	sqlH, err := planning.WithStore(sqlStore)
	if err != nil {
		t.Fatal(err)
	}
	sqlState := populateDeterministic(t, sqlStore, sqlH)
	if err := sqlH.Close(); err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(memState, sqlState) {
		t.Fatalf("memory vs sqlite StateSummary mismatch:\nmemory: %+v\nsqlite: %+v", memState, sqlState)
	}
	if memState.BudgetCursor != 4 || memState.ReportingCurrency != "EUR" || memState.LatestQuoteAsOf == nil || !memState.LatestQuoteAsOf.Equal(time.Date(2026, 1, 18, 20, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected metadata in canonical state: %+v", memState)
	}

	// Verify storage.Copy (SQLite -> SQLite) preserves all 10 domains + metadata identically.
	sqlH2, err := planning.Open(ctx, sqlPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlH2.SaveEntry(ctx, planning.Entry{
		ID: "copy-bill", Name: "Copy Bill", Kind: planning.Expense, Category: "utilities",
		Frequency: planning.Monthly, StartDate: "2026-01-01", Amount: planning.USDFromCents(12345),
	}, ""); err != nil {
		t.Fatal(err)
	}
	beforeCopy, err := sqlH2.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if beforeCopy.BudgetCursor != 5 {
		t.Fatalf("expected budgetCursor 5 before copy, got %d", beforeCopy.BudgetCursor)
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

	// Verify storage.Copy (SQLite -> memory -> SQLite) preserves StateSummary identically.
	memCopyStore := memory.New()
	defer memCopyStore.Close()
	memCopyTarget := registerMemoryStoreTarget(t, memCopyStore)
	if err := storage.Copy(ctx, sqlPath, memCopyTarget); err != nil {
		t.Fatal(err)
	}
	memCopyH, err := planning.WithStore(borrowedTestStore{memCopyStore})
	if err != nil {
		t.Fatal(err)
	}
	defer memCopyH.Close()
	afterMemCopy, err := memCopyH.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(beforeCopy, afterMemCopy) {
		t.Fatalf("storage.Copy (sqlite -> memory) changed StateSummary:\nbefore (sqlite): %+v\nafter  (memory): %+v", beforeCopy, afterMemCopy)
	}

	roundTripPath := filepath.Join(t.TempDir(), "roundtrip.sqlite")
	if err := storage.Copy(ctx, memCopyTarget, roundTripPath); err != nil {
		t.Fatal(err)
	}
	roundTripH, err := planning.Open(ctx, roundTripPath)
	if err != nil {
		t.Fatal(err)
	}
	defer roundTripH.Close()
	afterRoundTrip, err := roundTripH.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(beforeCopy, afterRoundTrip) {
		t.Fatalf("storage.Copy (memory -> sqlite) changed StateSummary:\nbefore (sqlite): %+v\nafter  (roundtrip): %+v", beforeCopy, afterRoundTrip)
	}
}

func TestHouseholdStateSummaryCanonicalJSONEdgeCases(t *testing.T) {
	ctx := t.Context()
	digestFor := func(t *testing.T, payload []byte) string {
		t.Helper()
		st := memory.New()
		if err := st.Update(ctx, func(w household.Writer) error {
			return w.Put(household.Key{Collection: "v1/reference", Parts: []string{"test"}}, payload)
		}); err != nil {
			t.Fatal(err)
		}
		h, err := planning.WithStore(st)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		s, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return s.Reference.Digest
	}

	// Reordered keys, whitespace, and null object fields canonicalize identically.
	dBase := digestFor(t, []byte(`{"a":1,"b":"x","arr":[1,null,2]}`))
	dReordered := digestFor(t, []byte(` { "b" : "x" , "nullField" : null , "arr" : [ 1 , null , 2 ] , "a" : 1 } `))
	if dBase != dReordered {
		t.Fatalf("expected canonical digests to match: %s vs %s", dBase, dReordered)
	}
	// Null elements inside arrays must NOT be stripped.
	dNoArrNull := digestFor(t, []byte(`{"a":1,"b":"x","arr":[1,2]}`))
	if dBase == dNoArrNull {
		t.Fatalf("expected array null element to change digest")
	}
	// Trailing non-JSON garbage must NOT collide with clean JSON.
	dGarbage := digestFor(t, []byte(`{"a":1,"b":"x","arr":[1,null,2]} garbage`))
	if dBase == dGarbage {
		t.Fatalf("trailing non-JSON garbage must not collide with clean JSON digest")
	}
	// Second concatenated JSON value must NOT collide with single JSON value.
	dSecond := digestFor(t, []byte(`{"a":1,"b":"x","arr":[1,null,2]}{"extra":true}`))
	if dBase == dSecond {
		t.Fatalf("second concatenated JSON value must not collide with single JSON value")
	}
	// Plain non-JSON payloads hash deterministically without error.
	dRaw1 := digestFor(t, []byte(`not-json-payload`))
	dRaw2 := digestFor(t, []byte(`not-json-payload`))
	if dRaw1 == "" || dRaw1 != dRaw2 {
		t.Fatalf("expected deterministic raw digest for non-JSON payload")
	}
}

func TestSetReportingCurrencyOptimisticGuard(t *testing.T) {
	openHousehold := func(t *testing.T, backend string) *planning.Household {
		t.Helper()
		ctx := t.Context()
		if backend == "memory" {
			h, err := planning.WithStore(memory.New())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = h.Close() })
			return h
		}
		requireSQLite(t)
		h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "currency-guard.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	}

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openHousehold(t, backend)

			emptyState, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			// Fresh household defaults to USD; stale expectedCurrency fails with ErrRevisionConflict without mutating state.
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{
				Currency:         "EUR",
				ExpectedCurrency: "GBP",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict against default USD, got %v", err)
			} else if errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("conflict error must not match ErrInvalidInput: %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/expectedCurrency" {
				t.Fatalf("expected /expectedCurrency pointer, got %q (ok=%v, err=%v)", ptr, ok, err)
			}

			afterConflict, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(emptyState, afterConflict) || afterConflict.Currency.Count != 0 {
				t.Fatalf("rejected SetReportingCurrency mutated state: before=%+v after=%+v", emptyState, afterConflict)
			}

			// Invalid expectedCurrency fails with ErrInvalidInput at /expectedCurrency without mutating state.
			for _, bad := range []string{"INVALID", "usd"} {
				if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{
					Currency:         "EUR",
					ExpectedCurrency: bad,
				}); !errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("expected ErrInvalidInput for expectedCurrency=%q, got %v", bad, err)
				} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/expectedCurrency" {
					t.Fatalf("expected /expectedCurrency pointer for %q, got %q (ok=%v)", bad, ptr, ok)
				}
			}

			// Matching default USD succeeds and omits ExpectedCurrency from the result and stored document.
			got, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{
				Currency:         "EUR",
				ExpectedCurrency: "USD",
			})
			if err != nil {
				t.Fatal(err)
			}
			if got != (planning.ReportingCurrency{Currency: "EUR"}) {
				t.Fatalf("unexpected result: %+v", got)
			}
			afterEUR, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if afterEUR.Currency.Count != 1 || afterEUR.Currency.Digest == emptyState.Currency.Digest {
				t.Fatalf("expected currency domain to advance: %+v", afterEUR.Currency)
			}

			// Verify stored record digest matches an unguarded write to EUR (ExpectedCurrency is not persisted).
			unguarded := openHousehold(t, backend)
			if _, err := unguarded.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
				t.Fatal(err)
			}
			unguardedState, err := unguarded.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(afterEUR, unguardedState) {
				t.Fatalf("guarded vs unguarded StateSummary mismatch:\nguarded:   %+v\nunguarded: %+v", afterEUR, unguardedState)
			}

			// Stale expectedCurrency after EUR update returns ErrRevisionConflict and preserves EUR.
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{
				Currency:         "GBP",
				ExpectedCurrency: "USD",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict for stale USD, got %v", err)
			}
			stillEUR, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(afterEUR, stillEUR) {
				t.Fatalf("stale write mutated state: before=%+v after=%+v", afterEUR, stillEUR)
			}

			// Matching EUR succeeds.
			got, err = h.SetReportingCurrency(ctx, planning.ReportingCurrency{
				Currency:         "GBP",
				ExpectedCurrency: "EUR",
			})
			if err != nil || got != (planning.ReportingCurrency{Currency: "GBP"}) {
				t.Fatalf("expected GBP update to succeed, got %+v, %v", got, err)
			}
			report, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-01-31"})
			if err != nil || report.Currency != "GBP" {
				t.Fatalf("expected GBP reporting currency, got %+v, %v", report, err)
			}

			// Omitted expectedCurrency preserves unconditional overwrite behavior.
			got, err = h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "JPY"})
			if err != nil || got != (planning.ReportingCurrency{Currency: "JPY"}) {
				t.Fatalf("expected unconditional JPY overwrite to succeed, got %+v, %v", got, err)
			}
			report, err = h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-01-31"})
			if err != nil || report.Currency != "JPY" {
				t.Fatalf("expected JPY reporting currency, got %+v, %v", report, err)
			}

			// Concurrent writers racing from default USD: strictly one succeeds and one gets ErrRevisionConflict.
			racer := openHousehold(t, backend)
			var wg sync.WaitGroup
			var firstErr, secondErr error
			start := make(chan struct{})
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				_, firstErr = racer.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR", ExpectedCurrency: "USD"})
			}()
			go func() {
				defer wg.Done()
				<-start
				_, secondErr = racer.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "GBP", ExpectedCurrency: "USD"})
			}()
			close(start)
			wg.Wait()
			if !((firstErr == nil && errors.Is(secondErr, planning.ErrRevisionConflict)) ||
				(secondErr == nil && errors.Is(firstErr, planning.ErrRevisionConflict))) {
				t.Fatalf("expected exactly one success and one ErrRevisionConflict, got first=%v second=%v", firstErr, secondErr)
			}
		})
	}
}

func TestHouseholdStateSummaryC1OwnershipDomainsAndFailedWrites(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)

	writeC1 := func(t *testing.T, st household.Store, curCol, revCol, key string, rev int64, eff string, recorded time.Time, payload string) error {
		t.Helper()
		envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: 1,
			Revision:      strconv.FormatInt(rev, 10),
			Status:        storage.EnvelopeStatusActive,
			EffectiveAt:   eff,
			RecordedAt:    recorded.UTC().Format(time.RFC3339Nano),
			Payload:       json.RawMessage(payload),
		})
		if err != nil {
			return err
		}
		curBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(envBytes)})
		if err != nil {
			return err
		}
		return st.Update(ctx, func(w household.Writer) error {
			return storage.WriteDual(w, storage.DualWriteRequest{
				CurrentCollection:  curCol,
				RevisionCollection: revCol,
				EntityParts:        []string{key},
				CurrentValue:       curBytes,
				SchemaVersion:      1,
				Revision:           rev,
				EffectiveAt:        eff,
				RecordedAt:         recorded,
				Payload:            json.RawMessage(payload),
			})
		})
	}

	var memFinal planning.HouseholdState
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st household.Store
			var err error
			if backend == "memory" {
				st = memory.New()
			} else {
				requireSQLite(t)
				st, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "c1-state.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
			}
			h, err := planning.WithStore(st)
			if err != nil {
				st.Close()
				t.Fatal(err)
			}
			defer h.Close()

			// Empty/legacy household reports empty C1 counts and non-empty deterministic digests.
			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if state.HouseholdEntities.Count != 0 || state.EstateInstruments.Count != 0 || state.OwnershipEdges.Count != 0 ||
				state.HouseholdEntities.Digest == "" || state.EstateInstruments.Digest == "" || state.OwnershipEdges.Digest == "" {
				t.Fatalf("unexpected empty C1 state: %+v", state)
			}

			// 1. Mutating householdentity/householdentityrev advances only householdEntities.
			if err := writeC1(t, st, "v1/householdentity", "v1/householdentityrev", "alex", 1, "2026-03-01", t1,
				`{"id":"alex","kind":"person","displayName":"Alex Rivera"}`); err != nil {
				t.Fatal(err)
			}
			next, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "householdEntities", state, next)
			if next.HouseholdEntities.Count != 2 {
				t.Fatalf("householdEntities count = %d, want 2 (1 current + 1 revision)", next.HouseholdEntities.Count)
			}
			delta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &state})
			if err != nil {
				t.Fatal(err)
			}
			if delta.FullResyncRequired || !slices.Equal(delta.ChangedDomains, []string{"householdEntities"}) {
				t.Fatalf("StateChanges after householdEntity write = (resync=%v, domains=%v), want (false, [householdEntities])", delta.FullResyncRequired, delta.ChangedDomains)
			}
			state = next

			// 2. Failed write (stale revision conflict) leaves C1 counts and all digests completely unchanged.
			if err := writeC1(t, st, "v1/householdentity", "v1/householdentityrev", "alex", 1, "2026-03-02", t2,
				`{"id":"alex","kind":"person","displayName":"Stale Conflict"}`); !errors.Is(err, storage.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on duplicate rev 1, got %v", err)
			}
			afterFailed, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(state, afterFailed) {
				t.Fatalf("failed C1 write changed HouseholdState:\nbefore=%+v\nafter =%+v", state, afterFailed)
			}

			// 3. Mutating estateinstrument/estateinstrumentrev advances only estateInstruments.
			if err := writeC1(t, st, "v1/estateinstrument", "v1/estateinstrumentrev", "will-alex", 1, "2026-03-01", t1,
				`{"id":"will-alex","kind":"will","subjectRefs":["entity:alex"],"appointments":[]}`); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "estateInstruments", state, next)
			if next.EstateInstruments.Count != 2 {
				t.Fatalf("estateInstruments count = %d, want 2", next.EstateInstruments.Count)
			}
			state = next

			// 4. Mutating ownershipedge/ownershipedgerev advances only ownershipEdges.
			if err := writeC1(t, st, "v1/ownershipedge", "v1/ownershipedgerev", "account:broker", 1, "2026-03-01", t1,
				`{"assetRef":"account:broker","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":10000}]}`); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "ownershipEdges", state, next)
			if next.OwnershipEdges.Count != 2 {
				t.Fatalf("ownershipEdges count = %d, want 2", next.OwnershipEdges.Count)
			}
			state = next

			// 5. Tombstoning an ownership edge advances only ownershipEdges (0 current + 2 revisions = 2 rows, new digest).
			if err := st.Update(ctx, func(w household.Writer) error {
				return storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/ownershipedge",
					RevisionCollection: "v1/ownershipedgerev",
					EntityParts:        []string{"account:broker"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-03-02",
					RecordedAt:         t2,
				})
			}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "ownershipEdges", state, next)
			if next.OwnershipEdges.Count != 2 {
				t.Fatalf("ownershipEdges count after tombstone = %d, want 2 (0 current + 2 revisions)", next.OwnershipEdges.Count)
			}
			state = next

			if backend == "memory" {
				memFinal = state
			} else if !reflect.DeepEqual(memFinal, state) {
				t.Fatalf("memory vs sqlite C1 HouseholdState mismatch:\nmemory: %+v\nsqlite: %+v", memFinal, state)
			}
		})
	}
}

type scanCountingStore struct {
	household.Store
	mu    sync.Mutex
	scans map[string]int
}

func (s *scanCountingStore) recordScan(collection string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scans == nil {
		s.scans = map[string]int{}
	}
	s.scans[collection]++
}

func (s *scanCountingStore) count(collection string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scans[collection]
}

func (s *scanCountingStore) View(ctx context.Context, fn func(household.Reader) error) error {
	return s.Store.View(ctx, func(r household.Reader) error {
		return fn(scanCountingReader{Reader: r, store: s})
	})
}

type scanCountingReader struct {
	household.Reader
	store *scanCountingStore
}

func (r scanCountingReader) Scan(collection string, opts household.ScanOptions) ([]household.Record, error) {
	r.store.recordScan(collection)
	return r.Reader.Scan(collection, opts)
}

func TestHouseholdStateAndHouseholdChangesC2DocumentsAndAdvisors(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	sha1 := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	sha2 := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	writeC2 := func(t *testing.T, st household.Store, curCol, revCol, key string, rev int64, eff string, recorded time.Time, payload string) error {
		t.Helper()
		envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: 1,
			Revision:      strconv.FormatInt(rev, 10),
			Status:        storage.EnvelopeStatusActive,
			EffectiveAt:   eff,
			RecordedAt:    recorded.UTC().Format(time.RFC3339Nano),
			Payload:       json.RawMessage(payload),
		})
		if err != nil {
			return err
		}
		curBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(envBytes)})
		if err != nil {
			return err
		}
		return st.Update(ctx, func(w household.Writer) error {
			return storage.WriteDual(w, storage.DualWriteRequest{
				CurrentCollection:  curCol,
				RevisionCollection: revCol,
				EntityParts:        []string{key},
				CurrentValue:       curBytes,
				SchemaVersion:      1,
				Revision:           rev,
				EffectiveAt:        eff,
				RecordedAt:         recorded,
				Payload:            json.RawMessage(payload),
			})
		})
	}

	var memFinal planning.HouseholdState
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var rawStore household.Store
			var err error
			if backend == "memory" {
				rawStore = memory.New()
			} else {
				requireSQLite(t)
				rawStore, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "c2-state.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
			}
			spy := &scanCountingStore{Store: rawStore}
			h, err := planning.WithStore(spy)
			if err != nil {
				rawStore.Close()
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Empty household reports 0 documents/advisors and non-empty deterministic digests.
			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if state.Documents.Count != 0 || state.Advisors.Count != 0 ||
				state.Documents.Digest == "" || state.Advisors.Digest == "" {
				t.Fatalf("unexpected empty C2 state: %+v", state)
			}

			// 2. Legacy pre-C2 HouseholdState JSON token (lacking base documents/advisors fields and
			// carrying an unauthenticated placeholder digest) fails closed to fullResyncRequired=true
			// with empty deltas while returning current state to upgrade the caller's token.
			stateJSON, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			var legacyMap map[string]any
			if err := json.Unmarshal(stateJSON, &legacyMap); err != nil {
				t.Fatal(err)
			}
			delete(legacyMap, "documents")
			delete(legacyMap, "advisors")
			legacyMap["digest"] = "0000000000000000000000000000000000000000000000000000000000000000"
			legacyRaw, err := json.Marshal(legacyMap)
			if err != nil {
				t.Fatal(err)
			}
			var legacyToken planning.HouseholdState
			if err := json.Unmarshal(legacyRaw, &legacyToken); err != nil {
				t.Fatal(err)
			}
			legacyDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if !legacyDelta.FullResyncRequired || len(legacyDelta.ChangedDomains) != 0 {
				t.Fatalf("legacy pre-C2 token delta = (resync=%v, domains=%v), want (true, [])",
					legacyDelta.FullResyncRequired, legacyDelta.ChangedDomains)
			}
			if !reflect.DeepEqual(legacyDelta.State, state) {
				t.Fatalf("legacy pre-C2 token returned mismatched current state")
			}
			// Repeat poll with upgraded token yields no changes.
			noopDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyDelta.State})
			if err != nil {
				t.Fatal(err)
			}
			if noopDelta.FullResyncRequired || len(noopDelta.ChangedDomains) != 0 {
				t.Fatalf("repeat poll after legacy token upgrade = (resync=%v, domains=%v), want (false, [])",
					noopDelta.FullResyncRequired, noopDelta.ChangedDomains)
			}

			// Legacy token with stale/missing budget cursor produces fullResyncRequired=true.
			staleLegacy := legacyToken
			staleLegacy.BudgetCursor = 99
			staleRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &staleLegacy})
			if err != nil {
				t.Fatal(err)
			}
			if !staleRes.FullResyncRequired || len(staleRes.ChangedDomains) != 0 {
				t.Fatalf("stale legacy token = (resync=%v, domains=%v), want (true, [])",
					staleRes.FullResyncRequired, staleRes.ChangedDomains)
			}

			// 3. Mutating documentref + documentrefrev advances ONLY documents, and Count reflects current rows only (1, not 2).
			if err := writeC2(t, rawStore, "v1/documentref", "v1/documentrefrev", "deed-a", 1, "2026-05-01", t1,
				`{"id":"deed-a","kind":"deed","title":"Demo home deed","uri":"file:///demo/home-deed.pdf","sha256":"`+sha1+`","effectiveDate":"2026-05-01","linkedRefs":["property:home"]}`); err != nil {
				t.Fatal(err)
			}
			next, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "documents", state, next)
			if next.Documents.Count != 1 {
				t.Fatalf("documents count = %d, want 1 (current rows only)", next.Documents.Count)
			}
			delta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &state})
			if err != nil {
				t.Fatal(err)
			}
			if delta.FullResyncRequired || !slices.Equal(delta.ChangedDomains, []string{"documents"}) {
				t.Fatalf("StateChanges after doc rev 1 = (resync=%v, domains=%v), want (false, [documents])", delta.FullResyncRequired, delta.ChangedDomains)
			}
			state = next

			// 4. Superseding deed-a to rev 2 advances documents digest while keeping current Count=1.
			if err := writeC2(t, rawStore, "v1/documentref", "v1/documentrefrev", "deed-a", 2, "2026-05-02", t2,
				`{"id":"deed-a","kind":"deed","title":"Demo home deed v2","uri":"file:///demo/home-deed.pdf","sha256":"`+sha2+`","effectiveDate":"2026-05-01","verifiedAt":"2026-05-02T12:00:00Z","linkedRefs":["property:home"]}`); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "documents", state, next)
			if next.Documents.Count != 1 {
				t.Fatalf("documents count after rev 2 = %d, want 1 (current rows only)", next.Documents.Count)
			}
			state = next

			// 5. Failed write (revision conflict) leaves HouseholdState unchanged.
			if err := writeC2(t, rawStore, "v1/documentref", "v1/documentrefrev", "deed-a", 2, "2026-05-03", t3,
				`{"id":"deed-a","kind":"deed","title":"Conflict","uri":"file:///demo/home-deed.pdf","sha256":"`+sha2+`","effectiveDate":"2026-05-01","linkedRefs":[]}`); !errors.Is(err, storage.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on duplicate rev 2, got %v", err)
			}
			afterConflict, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(state, afterConflict) {
				t.Fatalf("failed C2 write mutated HouseholdState")
			}

			// 6. Mutating advisorcontact + advisorcontactrev advances ONLY advisors with current Count=1.
			if err := writeC2(t, rawStore, "v1/advisorcontact", "v1/advisorcontactrev", "pat", 1, "2026-05-01", t1,
				`{"id":"pat","role":"estate_attorney","name":"Pat Lee","firm":"River Law","linkedRefs":["doc:deed-a"]}`); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "advisors", state, next)
			if next.Advisors.Count != 1 {
				t.Fatalf("advisors count = %d, want 1 (current rows only)", next.Advisors.Count)
			}
			delta, err = h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &state})
			if err != nil {
				t.Fatal(err)
			}
			if delta.FullResyncRequired || !slices.Equal(delta.ChangedDomains, []string{"advisors"}) {
				t.Fatalf("StateChanges after advisor rev 1 = (resync=%v, domains=%v), want (false, [advisors])", delta.FullResyncRequired, delta.ChangedDomains)
			}
			state = next

			// 7. Tombstoning deed-a removes it from current state (Count=0) while preserving 3 revisions in documentrefrev.
			if err := rawStore.Update(ctx, func(w household.Writer) error {
				return storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/documentref",
					RevisionCollection: "v1/documentrefrev",
					EntityParts:        []string{"deed-a"},
					SchemaVersion:      1,
					Revision:           3,
					EffectiveAt:        "2026-05-03",
					RecordedAt:         t3,
				})
			}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "documents", state, next)
			if next.Documents.Count != 0 {
				t.Fatalf("documents count after tombstone = %d, want 0", next.Documents.Count)
			}
			state = next

			// 8. After a budget mutation, the unauthenticated pre-C2 token still fails closed while
			// the valid current-schema token produces an incremental budget delta.
			if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(1007), ""); err != nil {
				t.Fatal(err)
			}
			combinedDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if !combinedDelta.FullResyncRequired || len(combinedDelta.ChangedDomains) != 0 || len(combinedDelta.ChangedBudgetKeys) != 0 {
				t.Fatalf("combined legacy pre-C2 delta = (resync=%v, domains=%v, budgetKeys=%v), want (true, [], [])",
					combinedDelta.FullResyncRequired, combinedDelta.ChangedDomains, combinedDelta.ChangedBudgetKeys)
			}
			validBudgetDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &state})
			if err != nil {
				t.Fatal(err)
			}
			if validBudgetDelta.FullResyncRequired ||
				!slices.Equal(validBudgetDelta.ChangedDomains, []string{"budget"}) ||
				!slices.Equal(validBudgetDelta.ChangedBudgetKeys, []string{"@cash"}) {
				t.Fatalf("valid state budget delta = (resync=%v, domains=%v, budgetKeys=%v), want (false, [budget], [@cash])",
					validBudgetDelta.FullResyncRequired, validBudgetDelta.ChangedDomains, validBudgetDelta.ChangedBudgetKeys)
			}

			// 9. Prove current-state reads NEVER scan C2 revision history collections.
			if n := spy.count("v1/documentrefrev"); n != 0 {
				t.Fatalf("StateSummary/StateChanges scanned v1/documentrefrev %d times, want 0", n)
			}
			if n := spy.count("v1/advisorcontactrev"); n != 0 {
				t.Fatalf("StateSummary/StateChanges scanned v1/advisorcontactrev %d times, want 0", n)
			}
			if spy.count("v1/documentref") == 0 || spy.count("v1/advisorcontact") == 0 {
				t.Fatalf("expected current-state C2 scans to run: doc=%d adv=%d",
					spy.count("v1/documentref"), spy.count("v1/advisorcontact"))
			}

			if backend == "memory" {
				memFinal = state
			} else if !reflect.DeepEqual(memFinal, state) {
				t.Fatalf("memory vs sqlite C2 HouseholdState mismatch:\nmemory: %+v\nsqlite: %+v", memFinal, state)
			}
		})
	}
}

func TestHouseholdStateAndHouseholdChangesC3OtherAssets(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)

	writeOtherAsset := func(t *testing.T, st household.Store, key string, rev int64, eff string, recorded time.Time, payload string) error {
		t.Helper()
		envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: 1,
			Revision:      strconv.FormatInt(rev, 10),
			Status:        storage.EnvelopeStatusActive,
			EffectiveAt:   eff,
			RecordedAt:    recorded.UTC().Format(time.RFC3339Nano),
			Payload:       json.RawMessage(payload),
		})
		if err != nil {
			return err
		}
		curBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(envBytes)})
		if err != nil {
			return err
		}
		return st.Update(ctx, func(w household.Writer) error {
			return storage.WriteDual(w, storage.DualWriteRequest{
				CurrentCollection:  "v1/otherasset",
				RevisionCollection: "v1/otherassetrev",
				EntityParts:        []string{key},
				CurrentValue:       curBytes,
				SchemaVersion:      1,
				Revision:           rev,
				EffectiveAt:        eff,
				RecordedAt:         recorded,
				Payload:            json.RawMessage(payload),
			})
		})
	}

	var memFinal planning.HouseholdState
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var rawStore household.Store
			var err error
			if backend == "memory" {
				rawStore = memory.New()
			} else {
				requireSQLite(t)
				rawStore, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "c3-state.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
			}
			spy := &scanCountingStore{Store: rawStore}
			h, err := planning.WithStore(spy)
			if err != nil {
				rawStore.Close()
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Empty household reports 0 otherAssets and non-empty deterministic digest.
			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if state.OtherAssets.Count != 0 || state.OtherAssets.Digest == "" {
				t.Fatalf("unexpected empty C3 state: %+v", state)
			}

			// 2. Legacy pre-C3 HouseholdState JSON token (lacking base otherAssets field and
			// carrying an unauthenticated placeholder digest) fails closed to fullResyncRequired=true
			// with empty deltas while returning current state to upgrade the caller's token.
			stateJSON, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			var legacyMap map[string]any
			if err := json.Unmarshal(stateJSON, &legacyMap); err != nil {
				t.Fatal(err)
			}
			delete(legacyMap, "otherAssets")
			legacyMap["digest"] = "0000000000000000000000000000000000000000000000000000000000000000"
			legacyRaw, err := json.Marshal(legacyMap)
			if err != nil {
				t.Fatal(err)
			}
			var legacyToken planning.HouseholdState
			if err := json.Unmarshal(legacyRaw, &legacyToken); err != nil {
				t.Fatal(err)
			}
			legacyDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if !legacyDelta.FullResyncRequired || len(legacyDelta.ChangedDomains) != 0 {
				t.Fatalf("legacy pre-C3 token delta = (resync=%v, domains=%v), want (true, [])",
					legacyDelta.FullResyncRequired, legacyDelta.ChangedDomains)
			}
			if !reflect.DeepEqual(legacyDelta.State, state) {
				t.Fatalf("legacy pre-C3 token returned mismatched current state")
			}
			noopDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyDelta.State})
			if err != nil {
				t.Fatal(err)
			}
			if noopDelta.FullResyncRequired || len(noopDelta.ChangedDomains) != 0 {
				t.Fatalf("repeat poll after legacy token upgrade = (resync=%v, domains=%v), want (false, [])",
					noopDelta.FullResyncRequired, noopDelta.ChangedDomains)
			}

			// Stale legacy token triggers fullResyncRequired=true.
			staleLegacy := legacyToken
			staleLegacy.BudgetCursor = 99
			staleRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &staleLegacy})
			if err != nil {
				t.Fatal(err)
			}
			if !staleRes.FullResyncRequired || len(staleRes.ChangedDomains) != 0 {
				t.Fatalf("stale legacy token = (resync=%v, domains=%v), want (true, [])",
					staleRes.FullResyncRequired, staleRes.ChangedDomains)
			}

			// 3. Mutating otherasset + otherassetrev advances ONLY otherAssets with Count=1.
			if err := writeOtherAsset(t, rawStore, "cedar-llc", 1, "2026-06-01", t1,
				`{"id":"cedar-llc","kind":"private_business","name":"Cedar Holdings LLC","valuationUsd":{"currency":"USD","amount":"250000.07"},"valuedAsOf":"2026-06-01"}`); err != nil {
				t.Fatal(err)
			}
			next, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "otherAssets", state, next)
			if next.OtherAssets.Count != 1 {
				t.Fatalf("otherAssets count = %d, want 1 (current rows only)", next.OtherAssets.Count)
			}
			delta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &state})
			if err != nil {
				t.Fatal(err)
			}
			if delta.FullResyncRequired || !slices.Equal(delta.ChangedDomains, []string{"otherAssets"}) {
				t.Fatalf("StateChanges after otherAsset rev 1 = (resync=%v, domains=%v), want (false, [otherAssets])", delta.FullResyncRequired, delta.ChangedDomains)
			}
			state = next

			// 4. Superseding cedar-llc to rev 2 advances otherAssets digest while keeping current Count=1.
			if err := writeOtherAsset(t, rawStore, "cedar-llc", 2, "2026-06-02", t2,
				`{"id":"cedar-llc","kind":"private_business","name":"Cedar Holdings LLC","valuationUsd":{"currency":"USD","amount":"275000.13"},"valuedAsOf":"2026-06-02"}`); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "otherAssets", state, next)
			if next.OtherAssets.Count != 1 {
				t.Fatalf("otherAssets count after rev 2 = %d, want 1 (current rows only)", next.OtherAssets.Count)
			}
			state = next

			// 5. Failed write (revision conflict) leaves HouseholdState unchanged.
			if err := writeOtherAsset(t, rawStore, "cedar-llc", 2, "2026-06-03", t3,
				`{"id":"cedar-llc","kind":"private_business","name":"Conflict"}`); !errors.Is(err, storage.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on duplicate rev 2, got %v", err)
			}
			afterConflict, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(state, afterConflict) {
				t.Fatalf("failed C3 write mutated HouseholdState")
			}

			// 6. Tombstoning cedar-llc removes it from current state (Count=0) while preserving 3 revisions in otherassetrev.
			if err := rawStore.Update(ctx, func(w household.Writer) error {
				return storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/otherasset",
					RevisionCollection: "v1/otherassetrev",
					EntityParts:        []string{"cedar-llc"},
					SchemaVersion:      1,
					Revision:           3,
					EffectiveAt:        "2026-06-03",
					RecordedAt:         t3,
				})
			}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "otherAssets", state, next)
			if next.OtherAssets.Count != 0 {
				t.Fatalf("otherAssets count after tombstone = %d, want 0", next.OtherAssets.Count)
			}
			state = next

			// 7. After a budget mutation, the unauthenticated pre-C3 token still fails closed while
			// the valid current-schema token produces an incremental budget delta.
			if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(1007), ""); err != nil {
				t.Fatal(err)
			}
			combinedDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if !combinedDelta.FullResyncRequired || len(combinedDelta.ChangedDomains) != 0 || len(combinedDelta.ChangedBudgetKeys) != 0 {
				t.Fatalf("combined legacy pre-C3 delta = (resync=%v, domains=%v, budgetKeys=%v), want (true, [], [])",
					combinedDelta.FullResyncRequired, combinedDelta.ChangedDomains, combinedDelta.ChangedBudgetKeys)
			}
			validBudgetDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &state})
			if err != nil {
				t.Fatal(err)
			}
			if validBudgetDelta.FullResyncRequired ||
				!slices.Equal(validBudgetDelta.ChangedDomains, []string{"budget"}) ||
				!slices.Equal(validBudgetDelta.ChangedBudgetKeys, []string{"@cash"}) {
				t.Fatalf("valid state budget delta = (resync=%v, domains=%v, budgetKeys=%v), want (false, [budget], [@cash])",
					validBudgetDelta.FullResyncRequired, validBudgetDelta.ChangedDomains, validBudgetDelta.ChangedBudgetKeys)
			}

			// 8. Prove current-state reads NEVER scan v1/otherassetrev.
			if n := spy.count("v1/otherassetrev"); n != 0 {
				t.Fatalf("StateSummary/StateChanges scanned v1/otherassetrev %d times, want 0", n)
			}
			if spy.count("v1/otherasset") == 0 {
				t.Fatalf("expected current-state v1/otherasset scans to run, got 0")
			}

			if backend == "memory" {
				memFinal = state
			} else if !reflect.DeepEqual(memFinal, state) {
				t.Fatalf("memory vs sqlite C3 HouseholdState mismatch:\nmemory: %+v\nsqlite: %+v", memFinal, state)
			}
		})
	}
}

func TestHouseholdStateAndChangesC4InsurancePoliciesCurrentOnlyAndLegacyToken(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)

	writeInsurancePolicy := func(t *testing.T, st household.Store, key string, rev int64, eff string, recorded time.Time, payload string) error {
		t.Helper()
		envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: planning.InsurancePolicySchemaVersion,
			Revision:      strconv.FormatInt(rev, 10),
			Status:        storage.EnvelopeStatusActive,
			EffectiveAt:   eff,
			RecordedAt:    recorded.UTC().Format(time.RFC3339Nano),
			Payload:       json.RawMessage(payload),
		})
		if err != nil {
			return err
		}
		curBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(envBytes)})
		if err != nil {
			return err
		}
		return st.Update(ctx, func(w household.Writer) error {
			return storage.WriteDual(w, storage.DualWriteRequest{
				CurrentCollection:  "v1/insurancepolicy",
				RevisionCollection: "v1/insurancepolicyrev",
				EntityParts:        []string{key},
				CurrentValue:       curBytes,
				SchemaVersion:      planning.InsurancePolicySchemaVersion,
				Revision:           rev,
				EffectiveAt:        eff,
				RecordedAt:         recorded,
				Payload:            json.RawMessage(payload),
			})
		})
	}

	var memFinal planning.HouseholdState
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var rawStore household.Store
			var err error
			if backend == "memory" {
				rawStore = memory.New()
			} else {
				requireSQLite(t)
				rawStore, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "c4-state.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
			}
			spy := &scanCountingStore{Store: rawStore}
			h, err := planning.WithStore(spy)
			if err != nil {
				rawStore.Close()
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Empty household reports 0 insurancePolicies and non-empty deterministic digest.
			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if state.InsurancePolicies.Count != 0 || state.InsurancePolicies.Digest == "" {
				t.Fatalf("unexpected empty C4 state: %+v", state)
			}

			// 2. Legacy pre-C4 HouseholdState JSON token (lacking base insurancePolicies field and
			// carrying an unauthenticated placeholder digest) fails closed to fullResyncRequired=true
			// with empty deltas while returning current state to upgrade the caller's token.
			stateJSON, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			var legacyMap map[string]any
			if err := json.Unmarshal(stateJSON, &legacyMap); err != nil {
				t.Fatal(err)
			}
			delete(legacyMap, "insurancePolicies")
			legacyMap["digest"] = "0000000000000000000000000000000000000000000000000000000000000000"
			legacyRaw, err := json.Marshal(legacyMap)
			if err != nil {
				t.Fatal(err)
			}
			var legacyToken planning.HouseholdState
			if err := json.Unmarshal(legacyRaw, &legacyToken); err != nil {
				t.Fatal(err)
			}
			legacyDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if !legacyDelta.FullResyncRequired || len(legacyDelta.ChangedDomains) != 0 {
				t.Fatalf("legacy pre-C4 token delta = (resync=%v, domains=%v), want (true, [])",
					legacyDelta.FullResyncRequired, legacyDelta.ChangedDomains)
			}
			if !reflect.DeepEqual(legacyDelta.State, state) {
				t.Fatalf("legacy pre-C4 token returned mismatched current state")
			}
			noopDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyDelta.State})
			if err != nil {
				t.Fatal(err)
			}
			if noopDelta.FullResyncRequired || len(noopDelta.ChangedDomains) != 0 {
				t.Fatalf("repeat poll after legacy token upgrade = (resync=%v, domains=%v), want (false, [])",
					noopDelta.FullResyncRequired, noopDelta.ChangedDomains)
			}

			// Stale legacy token triggers fullResyncRequired=true.
			staleLegacy := legacyToken
			staleLegacy.BudgetCursor = 99
			staleRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &staleLegacy})
			if err != nil {
				t.Fatal(err)
			}
			if !staleRes.FullResyncRequired || len(staleRes.ChangedDomains) != 0 {
				t.Fatalf("stale legacy token = (resync=%v, domains=%v), want (true, [])",
					staleRes.FullResyncRequired, staleRes.ChangedDomains)
			}

			// 3. Mutating insurancepolicy + insurancepolicyrev advances ONLY insurancePolicies with Count=1.
			if err := writeInsurancePolicy(t, rawStore, "pol-term-1", 1, "2026-06-01", t1,
				`{"id":"pol-term-1","kind":"term_life","carrier":"Synthetic Mutual Life","policyNumber":"POL-TERM-100","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"1450.25"},"renewalDate":"2026-10-01","termEndDate":"2041-10-01"}`); err != nil {
				t.Fatal(err)
			}
			next, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "insurancePolicies", state, next)
			if next.InsurancePolicies.Count != 1 {
				t.Fatalf("insurancePolicies count = %d, want 1 (current rows only)", next.InsurancePolicies.Count)
			}
			delta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &state})
			if err != nil {
				t.Fatal(err)
			}
			if delta.FullResyncRequired || !slices.Equal(delta.ChangedDomains, []string{"insurancePolicies"}) {
				t.Fatalf("StateChanges after insurancePolicy rev 1 = (resync=%v, domains=%v), want (false, [insurancePolicies])", delta.FullResyncRequired, delta.ChangedDomains)
			}
			state = next

			// 4. Superseding pol-term-1 to rev 2 advances insurancePolicies digest while keeping current Count=1.
			if err := writeInsurancePolicy(t, rawStore, "pol-term-1", 2, "2026-06-02", t2,
				`{"id":"pol-term-1","kind":"term_life","carrier":"Synthetic Mutual Life","policyNumber":"POL-TERM-100","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"trust-family","coverageAmount":{"currency":"USD","amount":"1250000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"1625.50"},"renewalDate":"2026-10-01","termEndDate":"2041-10-01"}`); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "insurancePolicies", state, next)
			if next.InsurancePolicies.Count != 1 {
				t.Fatalf("insurancePolicies count after rev 2 = %d, want 1 (current rows only)", next.InsurancePolicies.Count)
			}
			state = next

			// 5. Failed write (revision conflict) leaves HouseholdState unchanged.
			if err := writeInsurancePolicy(t, rawStore, "pol-term-1", 2, "2026-06-03", t3,
				`{"id":"pol-term-1","kind":"term_life","carrier":"Conflict","policyNumber":"POL-TERM-100","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"1450.25"},"renewalDate":"2026-10-01","termEndDate":"2041-10-01"}`); !errors.Is(err, storage.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on duplicate rev 2, got %v", err)
			}
			afterConflict, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(state, afterConflict) {
				t.Fatalf("failed C4 write mutated HouseholdState")
			}

			// 6. Tombstoning pol-term-1 removes it from current state (Count=0) while preserving 3 revisions in insurancepolicyrev.
			if err := rawStore.Update(ctx, func(w household.Writer) error {
				return storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/insurancepolicy",
					RevisionCollection: "v1/insurancepolicyrev",
					EntityParts:        []string{"pol-term-1"},
					SchemaVersion:      planning.InsurancePolicySchemaVersion,
					Revision:           3,
					EffectiveAt:        "2026-06-03",
					RecordedAt:         t3,
				})
			}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "insurancePolicies", state, next)
			if next.InsurancePolicies.Count != 0 {
				t.Fatalf("insurancePolicies count after tombstone = %d, want 0", next.InsurancePolicies.Count)
			}
			state = next

			// 7. After a budget mutation, the unauthenticated pre-C4 token still fails closed while
			// the valid current-schema token produces an incremental budget delta.
			if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(1007), ""); err != nil {
				t.Fatal(err)
			}
			combinedDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if !combinedDelta.FullResyncRequired || len(combinedDelta.ChangedDomains) != 0 || len(combinedDelta.ChangedBudgetKeys) != 0 {
				t.Fatalf("combined legacy pre-C4 delta = (resync=%v, domains=%v, budgetKeys=%v), want (true, [], [])",
					combinedDelta.FullResyncRequired, combinedDelta.ChangedDomains, combinedDelta.ChangedBudgetKeys)
			}
			validBudgetDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &state})
			if err != nil {
				t.Fatal(err)
			}
			if validBudgetDelta.FullResyncRequired ||
				!slices.Equal(validBudgetDelta.ChangedDomains, []string{"budget"}) ||
				!slices.Equal(validBudgetDelta.ChangedBudgetKeys, []string{"@cash"}) {
				t.Fatalf("valid state budget delta = (resync=%v, domains=%v, budgetKeys=%v), want (false, [budget], [@cash])",
					validBudgetDelta.FullResyncRequired, validBudgetDelta.ChangedDomains, validBudgetDelta.ChangedBudgetKeys)
			}

			// 8. Prove current-state reads NEVER scan v1/insurancepolicyrev.
			if n := spy.count("v1/insurancepolicyrev"); n != 0 {
				t.Fatalf("StateSummary/StateChanges scanned v1/insurancepolicyrev %d times, want 0", n)
			}
			if spy.count("v1/insurancepolicy") == 0 {
				t.Fatalf("expected current-state v1/insurancepolicy scans to run, got 0")
			}

			if backend == "memory" {
				memFinal = state
			} else if !reflect.DeepEqual(memFinal, state) {
				t.Fatalf("memory vs sqlite C4 HouseholdState mismatch:\nmemory: %+v\nsqlite: %+v", memFinal, state)
			}
		})
	}
}

func makePreC5LegacyStateToken(t *testing.T, state planning.HouseholdState) planning.HouseholdState {
	t.Helper()
	overall := sha256.New()
	fmt.Fprintf(overall, "budget=%s\nbank=%s\nenvelopes=%s\nloans=%s\nscenarios=%s\naccounts=%s\nquotes=%s\ncurrency=%s\nreference=%s\nreviews=%s\nhouseholdEntities=%s\nestateInstruments=%s\nownershipEdges=%s\ndocuments=%s\nadvisors=%s\notherAssets=%s\ninsurancePolicies=%s\n",
		state.Budget.Digest, state.Bank.Digest, state.Envelopes.Digest, state.Loans.Digest,
		state.Scenarios.Digest, state.Accounts.Digest, state.Quotes.Digest,
		state.Currency.Digest, state.Reference.Digest, state.Reviews.Digest,
		state.HouseholdEntities.Digest, state.EstateInstruments.Digest, state.OwnershipEdges.Digest,
		state.Documents.Digest, state.Advisors.Digest, state.OtherAssets.Digest, state.InsurancePolicies.Digest)
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "householdMandate")
	delete(m, "changeProposals")
	delete(m, "decisionRecords")
	delete(m, "exceptionStates")
	delete(m, "monthlyCloses")
	delete(m, "dataSources")
	delete(m, "syncCoverages")
	delete(m, "sourceRecords")
	delete(m, "householdGoals")
	delete(m, "householdLifeEvents")
	delete(m, "baselinePlans")
	delete(m, "taxYearPositions")
	delete(m, "privateBusinessK1s")
	delete(m, "evidenceRefs")
	delete(m, "extractionIntakes")
	delete(m, "closePolicy")
	delete(m, "standingAuthorizations")
	delete(m, "standingAuthUsages")
	m["digest"] = hex.EncodeToString(overall.Sum(nil))
	legacyRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var legacy planning.HouseholdState
	if err := json.Unmarshal(legacyRaw, &legacy); err != nil {
		t.Fatal(err)
	}
	return legacy
}

func TestHouseholdStateC5HouseholdMandate(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)

	writeMandate := func(t *testing.T, st household.Store, rev int64, effectiveAt string, recordedAt time.Time, rawPayload string) error {
		t.Helper()
		envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: planning.HouseholdMandateSchemaVersion,
			Revision:      strconv.FormatInt(rev, 10),
			Status:        storage.EnvelopeStatusActive,
			EffectiveAt:   effectiveAt,
			RecordedAt:    recordedAt.UTC().Format(time.RFC3339Nano),
			Payload:       json.RawMessage(rawPayload),
		})
		if err != nil {
			return err
		}
		curBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(envBytes)})
		if err != nil {
			return err
		}
		return st.Update(ctx, func(w household.Writer) error {
			return storage.WriteDual(w, storage.DualWriteRequest{
				CurrentCollection:  "v1/householdmandate",
				RevisionCollection: "v1/householdmandaterev",
				EntityParts:        []string{planning.HouseholdMandateDefaultID},
				CurrentValue:       curBytes,
				SchemaVersion:      planning.HouseholdMandateSchemaVersion,
				Revision:           rev,
				EffectiveAt:        effectiveAt,
				RecordedAt:         recordedAt,
				Payload:            json.RawMessage(rawPayload),
			})
		})
	}

	rev1Payload := `{"cashReserveFloor":{"currency":"USD","amount":"25000.00"},"cashReserveTarget":{"currency":"USD","amount":"40000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"2500.00"},"allocationTargets":[{"assetClass":"bonds","targetBps":3000,"bandBps":500},{"assetClass":"us_equity","targetBps":7000,"bandBps":500}],"maxSingleStockBps":1000,"minUmbrellaCoverageRatioBps":10000,"taxPriorityOrder":["emergency_cash","401k_match","hsa","taxable_brokerage"],"alertMaterialityUsd":{"currency":"USD","amount":"500.00"},"familyPriorities":[]}`
	rev2Payload := `{"cashReserveFloor":{"currency":"USD","amount":"30000.00"},"cashReserveTarget":{"currency":"USD","amount":"50000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"3000.00"},"allocationTargets":[{"assetClass":"bonds","targetBps":2500,"bandBps":400},{"assetClass":"intl_equity","targetBps":1500,"bandBps":400},{"assetClass":"us_equity","targetBps":6000,"bandBps":500}],"maxSingleStockBps":1000,"minUmbrellaCoverageRatioBps":15000,"taxPriorityOrder":["emergency_cash","401k_match","hsa","roth_ira","taxable_brokerage"],"alertMaterialityUsd":{"currency":"USD","amount":"750.00"},"familyPriorities":["Keep six months of runway"]}`

	var memFinal planning.HouseholdState
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var rawStore household.Store
			var err error
			if backend == "memory" {
				rawStore = memory.New()
			} else {
				requireSQLite(t)
				rawStore, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "c5-state.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
			}
			spy := &scanCountingStore{Store: rawStore}
			h, err := planning.WithStore(spy)
			if err != nil {
				rawStore.Close()
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Empty household reports 0 householdMandate and non-empty deterministic digest.
			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if state.HouseholdMandate.Count != 0 || state.HouseholdMandate.Digest == "" {
				t.Fatalf("unexpected empty C5 state: %+v", state)
			}

			// 2. Authentic pre-C5 legacy HouseholdState JSON token (lacking householdMandate, authentic 17-domain digest)
			// emits ZERO false diff when householdMandate is empty and upgrades caller token cleanly.
			legacyToken := makePreC5LegacyStateToken(t, state)
			legacyDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if legacyDelta.FullResyncRequired || len(legacyDelta.ChangedDomains) != 0 {
				t.Fatalf("authentic pre-C5 token delta when empty = (resync=%v, domains=%v), want (false, [])",
					legacyDelta.FullResyncRequired, legacyDelta.ChangedDomains)
			}
			if !reflect.DeepEqual(legacyDelta.State, state) {
				t.Fatalf("pre-C5 token returned mismatched current state")
			}

			// Tampered/bogus pre-C5 digest with empty mandate still fails safe to fullResyncRequired=true.
			badLegacy := legacyToken
			badLegacy.Digest = "0000000000000000000000000000000000000000000000000000000000000000"
			badLegacyRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &badLegacy})
			if err != nil {
				t.Fatal(err)
			}
			if !badLegacyRes.FullResyncRequired || len(badLegacyRes.ChangedDomains) != 0 {
				t.Fatalf("corrupted pre-C5 digest = (resync=%v, domains=%v), want (true, [])",
					badLegacyRes.FullResyncRequired, badLegacyRes.ChangedDomains)
			}

			// 3. Mutating householdmandate + householdmandaterev advances ONLY householdMandate with Count=1.
			if err := writeMandate(t, rawStore, 1, "2026-06-01", t1, rev1Payload); err != nil {
				t.Fatal(err)
			}
			next, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "householdMandate", state, next)
			if next.HouseholdMandate.Count != 1 {
				t.Fatalf("householdMandate count = %d, want 1 (current rows only)", next.HouseholdMandate.Count)
			}
			delta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &state})
			if err != nil {
				t.Fatal(err)
			}
			if delta.FullResyncRequired || !slices.Equal(delta.ChangedDomains, []string{"householdMandate"}) {
				t.Fatalf("StateChanges after mandate rev 1 = (resync=%v, domains=%v), want (false, [householdMandate])", delta.FullResyncRequired, delta.ChangedDomains)
			}
			// Pre-C5 legacy token DOES emit householdMandate once a mandate exists.
			legacyWithMandate, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if legacyWithMandate.FullResyncRequired || !slices.Equal(legacyWithMandate.ChangedDomains, []string{"householdMandate"}) {
				t.Fatalf("pre-C5 token after mandate write = (resync=%v, domains=%v), want (false, [householdMandate])",
					legacyWithMandate.FullResyncRequired, legacyWithMandate.ChangedDomains)
			}
			state = next

			// 4. Superseding default mandate to rev 2 advances householdMandate digest while keeping current Count=1.
			if err := writeMandate(t, rawStore, 2, "2026-06-02", t2, rev2Payload); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "householdMandate", state, next)
			if next.HouseholdMandate.Count != 1 {
				t.Fatalf("householdMandate count after rev 2 = %d, want 1 (current rows only)", next.HouseholdMandate.Count)
			}
			state = next

			// 5. Failed write (revision conflict) leaves HouseholdState unchanged.
			if err := writeMandate(t, rawStore, 2, "2026-06-03", t3, rev1Payload); !errors.Is(err, storage.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on duplicate rev 2, got %v", err)
			}
			afterConflict, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(state, afterConflict) {
				t.Fatalf("failed C5 write mutated HouseholdState")
			}

			// 6. Tombstoning default mandate removes it from current state (Count=0) while preserving 3 revisions in householdmandaterev.
			if err := rawStore.Update(ctx, func(w household.Writer) error {
				return storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/householdmandate",
					RevisionCollection: "v1/householdmandaterev",
					EntityParts:        []string{planning.HouseholdMandateDefaultID},
					SchemaVersion:      planning.HouseholdMandateSchemaVersion,
					Revision:           3,
					EffectiveAt:        "2026-06-03",
					RecordedAt:         t3,
				})
			}); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "householdMandate", state, next)
			if next.HouseholdMandate.Count != 0 {
				t.Fatalf("householdMandate count after tombstone = %d, want 0", next.HouseholdMandate.Count)
			}
			state = next

			// 7. Pre-C5 legacy token combined with a budget mutation emits ONLY ["budget"] (no false householdMandate diff when empty).
			if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(1007), ""); err != nil {
				t.Fatal(err)
			}
			combinedDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if combinedDelta.FullResyncRequired ||
				!slices.Equal(combinedDelta.ChangedDomains, []string{"budget"}) ||
				!slices.Equal(combinedDelta.ChangedBudgetKeys, []string{"@cash"}) {
				t.Fatalf("combined pre-C5 delta = (resync=%v, domains=%v, budgetKeys=%v), want (false, [budget], [@cash])",
					combinedDelta.FullResyncRequired, combinedDelta.ChangedDomains, combinedDelta.ChangedBudgetKeys)
			}

			// 8. Prove current-state reads NEVER scan v1/householdmandaterev.
			if n := spy.count("v1/householdmandaterev"); n != 0 {
				t.Fatalf("StateSummary/StateChanges scanned v1/householdmandaterev %d times, want 0", n)
			}
			if spy.count("v1/householdmandate") == 0 {
				t.Fatalf("expected current-state v1/householdmandate scans to run, got 0")
			}

			if backend == "memory" {
				memFinal = state
			} else if !reflect.DeepEqual(memFinal, state) {
				t.Fatalf("memory vs sqlite C5 HouseholdState mismatch:\nmemory: %+v\nsqlite: %+v", memFinal, state)
			}
		})
	}
}

func makePreC6LegacyStateToken(t *testing.T, state planning.HouseholdState) planning.HouseholdState {
	t.Helper()
	overall := sha256.New()
	fmt.Fprintf(overall, "budget=%s\nbank=%s\nenvelopes=%s\nloans=%s\nscenarios=%s\naccounts=%s\nquotes=%s\ncurrency=%s\nreference=%s\nreviews=%s\nhouseholdEntities=%s\nestateInstruments=%s\nownershipEdges=%s\ndocuments=%s\nadvisors=%s\notherAssets=%s\ninsurancePolicies=%s\nhouseholdMandate=%s\n",
		state.Budget.Digest, state.Bank.Digest, state.Envelopes.Digest, state.Loans.Digest,
		state.Scenarios.Digest, state.Accounts.Digest, state.Quotes.Digest,
		state.Currency.Digest, state.Reference.Digest, state.Reviews.Digest,
		state.HouseholdEntities.Digest, state.EstateInstruments.Digest, state.OwnershipEdges.Digest,
		state.Documents.Digest, state.Advisors.Digest, state.OtherAssets.Digest, state.InsurancePolicies.Digest,
		state.HouseholdMandate.Digest)
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "changeProposals")
	delete(m, "decisionRecords")
	delete(m, "exceptionStates")
	delete(m, "monthlyCloses")
	delete(m, "dataSources")
	delete(m, "syncCoverages")
	delete(m, "sourceRecords")
	delete(m, "householdGoals")
	delete(m, "householdLifeEvents")
	delete(m, "baselinePlans")
	delete(m, "taxYearPositions")
	delete(m, "privateBusinessK1s")
	delete(m, "evidenceRefs")
	delete(m, "extractionIntakes")
	delete(m, "closePolicy")
	delete(m, "standingAuthorizations")
	delete(m, "standingAuthUsages")
	m["digest"] = hex.EncodeToString(overall.Sum(nil))
	legacyRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var legacy planning.HouseholdState
	if err := json.Unmarshal(legacyRaw, &legacy); err != nil {
		t.Fatal(err)
	}
	return legacy
}

func TestHouseholdStateC6GovernanceDomains(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)

	writeC6 := func(t *testing.T, st household.Store, curCol, revCol, key string, schemaVer int, rev int64, effectiveAt string, recordedAt time.Time, rawPayload string) error {
		t.Helper()
		envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: schemaVer,
			Revision:      strconv.FormatInt(rev, 10),
			Status:        storage.EnvelopeStatusActive,
			EffectiveAt:   effectiveAt,
			RecordedAt:    recordedAt.UTC().Format(time.RFC3339Nano),
			Payload:       json.RawMessage(rawPayload),
		})
		if err != nil {
			return err
		}
		curBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(envBytes)})
		if err != nil {
			return err
		}
		return st.Update(ctx, func(w household.Writer) error {
			return storage.WriteDual(w, storage.DualWriteRequest{
				CurrentCollection:  curCol,
				RevisionCollection: revCol,
				EntityParts:        []string{key},
				CurrentValue:       curBytes,
				SchemaVersion:      schemaVer,
				Revision:           rev,
				EffectiveAt:        effectiveAt,
				RecordedAt:         recordedAt,
				Payload:            json.RawMessage(rawPayload),
			})
		})
	}

	propRev1 := `{"id":"prop-1","title":"Update mandate","summary":"Adjust reserve floor","status":"pending","proposedBy":"agent","proposedAt":"2026-06-01T12:00:00Z","effectiveAt":"2026-06-01","sourceDocumentRefId":"doc-1","operations":[]}`
	propRev2 := `{"id":"prop-1","title":"Update mandate","summary":"Adjust reserve floor","status":"committed","proposedBy":"agent","proposedAt":"2026-06-01T12:00:00Z","effectiveAt":"2026-06-01","sourceDocumentRefId":"doc-1","operations":[],"approvedBy":["alex"],"committedAt":"2026-06-02T12:00:00Z","committedRevisions":[]}`
	decRev1 := `{"id":"dec-1","title":"Rebalance bonds","summary":"Move $10k to treasury fund","rationale":"Align with IPS","status":"approved","decidedOn":"2026-06-01","approvedBy":["alex"],"alternatives":[],"linkedRefs":[]}`
	decRev2 := `{"id":"dec-1","title":"Rebalance bonds","summary":"Move $10k to treasury fund","rationale":"Align with IPS","status":"executed","decidedOn":"2026-06-01","approvedBy":["alex"],"alternatives":[],"linkedRefs":[]}`
	excRev1 := `{"fingerprint":"opp:cash-reserve/2026","status":"snoozed","snoozeUntil":"2026-07-01","note":"Waiting on bonus","updatedAt":"2026-06-01T12:00:00Z","updatedBy":"alex"}`
	excRev2 := `{"fingerprint":"opp:cash-reserve/2026","status":"resolved","note":"Cash replenished","updatedAt":"2026-06-02T12:00:00Z","updatedBy":"alex"}`

	var memFinal planning.HouseholdState
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var rawStore household.Store
			var err error
			if backend == "memory" {
				rawStore = memory.New()
			} else {
				requireSQLite(t)
				rawStore, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "c6-state.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
			}
			spy := &scanCountingStore{Store: rawStore}
			h, err := planning.WithStore(spy)
			if err != nil {
				rawStore.Close()
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Empty household reports 0 counts and non-empty deterministic digests across all 3 C6 domains.
			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if state.ChangeProposals.Count != 0 || state.ChangeProposals.Digest == "" ||
				state.DecisionRecords.Count != 0 || state.DecisionRecords.Digest == "" ||
				state.ExceptionStates.Count != 0 || state.ExceptionStates.Digest == "" {
				t.Fatalf("unexpected empty C6 state: %+v", state)
			}

			// 2. Authentic pre-C6 legacy token (with 18-domain pre-C6 digest, missing C6 fields)
			// emits ZERO false diff and ZERO full resync when C6 collections are empty.
			legacyToken := makePreC6LegacyStateToken(t, state)
			legacyDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if legacyDelta.FullResyncRequired || len(legacyDelta.ChangedDomains) != 0 {
				t.Fatalf("authentic pre-C6 token when empty = (resync=%v, domains=%v), want (false, [])",
					legacyDelta.FullResyncRequired, legacyDelta.ChangedDomains)
			}
			if !reflect.DeepEqual(legacyDelta.State, state) {
				t.Fatalf("pre-C6 token returned mismatched current state")
			}

			// Tampered pre-C6 digest with empty C6 collections fails safe to fullResyncRequired=true.
			badLegacy := legacyToken
			badLegacy.Digest = "0000000000000000000000000000000000000000000000000000000000000000"
			badLegacyRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &badLegacy})
			if err != nil {
				t.Fatal(err)
			}
			if !badLegacyRes.FullResyncRequired || len(badLegacyRes.ChangedDomains) != 0 {
				t.Fatalf("corrupted pre-C6 digest = (resync=%v, domains=%v), want (true, [])",
					badLegacyRes.FullResyncRequired, badLegacyRes.ChangedDomains)
			}

			// 3. Mutating changeproposal advances ONLY changeProposals (Count=1, current rows only).
			if err := writeC6(t, rawStore, "v1/changeproposal", "v1/changeproposalrev", "prop-1", planning.ChangeProposalSchemaVersion, 1, "2026-06-01", t1, propRev1); err != nil {
				t.Fatal(err)
			}
			next, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "changeProposals", state, next)
			if next.ChangeProposals.Count != 1 {
				t.Fatalf("changeProposals count = %d, want 1", next.ChangeProposals.Count)
			}
			if err := writeC6(t, rawStore, "v1/changeproposal", "v1/changeproposalrev", "prop-1", planning.ChangeProposalSchemaVersion, 2, "2026-06-02", t2, propRev2); err != nil {
				t.Fatal(err)
			}
			next2, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "changeProposals", next, next2)
			if next2.ChangeProposals.Count != 1 {
				t.Fatalf("changeProposals count after rev 2 = %d, want 1 (current rows only)", next2.ChangeProposals.Count)
			}
			state = next2

			// 4. Mutating decisionrecord advances ONLY decisionRecords (Count=1, current rows only).
			if err := writeC6(t, rawStore, "v1/decisionrecord", "v1/decisionrecordrev", "dec-1", planning.DecisionRecordSchemaVersion, 1, "2026-06-01", t1, decRev1); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "decisionRecords", state, next)
			if next.DecisionRecords.Count != 1 {
				t.Fatalf("decisionRecords count = %d, want 1", next.DecisionRecords.Count)
			}
			if err := writeC6(t, rawStore, "v1/decisionrecord", "v1/decisionrecordrev", "dec-1", planning.DecisionRecordSchemaVersion, 2, "2026-06-02", t2, decRev2); err != nil {
				t.Fatal(err)
			}
			next2, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "decisionRecords", next, next2)
			if next2.DecisionRecords.Count != 1 {
				t.Fatalf("decisionRecords count after rev 2 = %d, want 1", next2.DecisionRecords.Count)
			}
			state = next2

			// 5. Mutating exceptionstate advances ONLY exceptionStates (Count=1, current rows only).
			if err := writeC6(t, rawStore, "v1/exceptionstate", "v1/exceptionstaterev", "opp:cash-reserve/2026", planning.ExceptionStateSchemaVersion, 1, "2026-06-01", t1, excRev1); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "exceptionStates", state, next)
			if next.ExceptionStates.Count != 1 {
				t.Fatalf("exceptionStates count = %d, want 1", next.ExceptionStates.Count)
			}
			if err := writeC6(t, rawStore, "v1/exceptionstate", "v1/exceptionstaterev", "opp:cash-reserve/2026", planning.ExceptionStateSchemaVersion, 2, "2026-06-02", t2, excRev2); err != nil {
				t.Fatal(err)
			}
			next2, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "exceptionStates", next, next2)
			if next2.ExceptionStates.Count != 1 {
				t.Fatalf("exceptionStates count after rev 2 = %d, want 1", next2.ExceptionStates.Count)
			}
			state = next2

			// Pre-C6 legacy token emits all 3 C6 domains cleanly once populated.
			legacyPopulated, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if legacyPopulated.FullResyncRequired || !slices.Equal(legacyPopulated.ChangedDomains, []string{"changeProposals", "decisionRecords", "exceptionStates"}) {
				t.Fatalf("pre-C6 token after C6 writes = (resync=%v, domains=%v), want (false, [changeProposals decisionRecords exceptionStates])",
					legacyPopulated.FullResyncRequired, legacyPopulated.ChangedDomains)
			}

			// 6. Failed write (revision conflict) leaves HouseholdState completely unchanged.
			if err := writeC6(t, rawStore, "v1/decisionrecord", "v1/decisionrecordrev", "dec-1", planning.DecisionRecordSchemaVersion, 2, "2026-06-03", t3, decRev1); !errors.Is(err, storage.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on duplicate dec-1 rev 2, got %v", err)
			}
			afterConflict, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(state, afterConflict) {
				t.Fatalf("failed C6 write mutated HouseholdState")
			}

			// 7. Tombstoning each C6 record brings Count back to 0 while preserving revision history.
			for _, tc := range []struct {
				domain string
				cur    string
				rev    string
				key    string
				ver    int
			}{
				{"changeProposals", "v1/changeproposal", "v1/changeproposalrev", "prop-1", planning.ChangeProposalSchemaVersion},
				{"decisionRecords", "v1/decisionrecord", "v1/decisionrecordrev", "dec-1", planning.DecisionRecordSchemaVersion},
				{"exceptionStates", "v1/exceptionstate", "v1/exceptionstaterev", "opp:cash-reserve/2026", planning.ExceptionStateSchemaVersion},
			} {
				if err := rawStore.Update(ctx, func(w household.Writer) error {
					return storage.TombstoneDual(w, storage.DualWriteRequest{
						CurrentCollection:  tc.cur,
						RevisionCollection: tc.rev,
						EntityParts:        []string{tc.key},
						SchemaVersion:      tc.ver,
						Revision:           3,
						EffectiveAt:        "2026-06-03",
						RecordedAt:         t3,
					})
				}); err != nil {
					t.Fatal(err)
				}
				afterTomb, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatal(err)
				}
				assertOnlyDomainChanged(t, tc.domain, state, afterTomb)
				state = afterTomb
			}
			if state.ChangeProposals.Count != 0 || state.DecisionRecords.Count != 0 || state.ExceptionStates.Count != 0 {
				t.Fatalf("expected 0 counts after tombstoning C6 records: %+v", state)
			}

			// 8. Pre-C6 token combined with a budget mutation emits ONLY ["budget"] when C6 collections are empty.
			if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(1007), ""); err != nil {
				t.Fatal(err)
			}
			combinedDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if combinedDelta.FullResyncRequired ||
				!slices.Equal(combinedDelta.ChangedDomains, []string{"budget"}) ||
				!slices.Equal(combinedDelta.ChangedBudgetKeys, []string{"@cash"}) {
				t.Fatalf("combined pre-C6 delta = (resync=%v, domains=%v, budgetKeys=%v), want (false, [budget], [@cash])",
					combinedDelta.FullResyncRequired, combinedDelta.ChangedDomains, combinedDelta.ChangedBudgetKeys)
			}

			// 9. Prove current-state reads NEVER scan any C6 *_rev collection.
			for _, revCol := range []string{"v1/changeproposalrev", "v1/decisionrecordrev", "v1/exceptionstaterev"} {
				if n := spy.count(revCol); n != 0 {
					t.Fatalf("StateSummary/StateChanges scanned %s %d times, want 0", revCol, n)
				}
			}
			for _, curCol := range []string{"v1/changeproposal", "v1/decisionrecord", "v1/exceptionstate"} {
				if spy.count(curCol) == 0 {
					t.Fatalf("expected current-state %s scans to run, got 0", curCol)
				}
			}

			if backend == "memory" {
				memFinal = state
			} else if !reflect.DeepEqual(memFinal, state) {
				t.Fatalf("memory vs sqlite C6 HouseholdState mismatch:\nmemory: %+v\nsqlite: %+v", memFinal, state)
			}
		})
	}
}

func makePreC7LegacyStateToken(t *testing.T, state planning.HouseholdState) planning.HouseholdState {
	t.Helper()
	overall := sha256.New()
	fmt.Fprintf(overall, "budget=%s\nbank=%s\nenvelopes=%s\nloans=%s\nscenarios=%s\naccounts=%s\nquotes=%s\ncurrency=%s\nreference=%s\nreviews=%s\nhouseholdEntities=%s\nestateInstruments=%s\nownershipEdges=%s\ndocuments=%s\nadvisors=%s\notherAssets=%s\ninsurancePolicies=%s\nhouseholdMandate=%s\nchangeProposals=%s\ndecisionRecords=%s\nexceptionStates=%s\n",
		state.Budget.Digest, state.Bank.Digest, state.Envelopes.Digest, state.Loans.Digest,
		state.Scenarios.Digest, state.Accounts.Digest, state.Quotes.Digest,
		state.Currency.Digest, state.Reference.Digest, state.Reviews.Digest,
		state.HouseholdEntities.Digest, state.EstateInstruments.Digest, state.OwnershipEdges.Digest,
		state.Documents.Digest, state.Advisors.Digest, state.OtherAssets.Digest, state.InsurancePolicies.Digest,
		state.HouseholdMandate.Digest,
		state.ChangeProposals.Digest, state.DecisionRecords.Digest, state.ExceptionStates.Digest)
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "monthlyCloses")
	delete(m, "dataSources")
	delete(m, "syncCoverages")
	delete(m, "sourceRecords")
	delete(m, "householdGoals")
	delete(m, "householdLifeEvents")
	delete(m, "baselinePlans")
	delete(m, "taxYearPositions")
	delete(m, "privateBusinessK1s")
	delete(m, "evidenceRefs")
	delete(m, "extractionIntakes")
	delete(m, "closePolicy")
	delete(m, "standingAuthorizations")
	delete(m, "standingAuthUsages")
	m["digest"] = hex.EncodeToString(overall.Sum(nil))
	legacyRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var legacy planning.HouseholdState
	if err := json.Unmarshal(legacyRaw, &legacy); err != nil {
		t.Fatal(err)
	}
	return legacy
}

func TestHouseholdStateC7MonthlyCloses(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)

	writeClose := func(t *testing.T, st household.Store, month string, rev int64, effectiveAt string, recordedAt time.Time, rawPayload string) error {
		t.Helper()
		envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: planning.MonthlyCloseSchemaVersion,
			Revision:      strconv.FormatInt(rev, 10),
			Status:        storage.EnvelopeStatusActive,
			EffectiveAt:   effectiveAt,
			RecordedAt:    recordedAt.UTC().Format(time.RFC3339Nano),
			Payload:       json.RawMessage(rawPayload),
		})
		if err != nil {
			return err
		}
		curBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(envBytes)})
		if err != nil {
			return err
		}
		return st.Update(ctx, func(w household.Writer) error {
			return storage.WriteDual(w, storage.DualWriteRequest{
				CurrentCollection:  "v1/monthlyclose",
				RevisionCollection: "v1/monthlycloserev",
				EntityParts:        []string{month},
				CurrentValue:       curBytes,
				SchemaVersion:      planning.MonthlyCloseSchemaVersion,
				Revision:           rev,
				EffectiveAt:        effectiveAt,
				RecordedAt:         recordedAt,
				Payload:            json.RawMessage(rawPayload),
			})
		})
	}

	closeMay := `{"month":"2026-05","closedAt":"2026-06-01T12:00:00Z","asOf":"2026-06-01","sourceStateDigest":"` + strings.Repeat("a", 64) + `","balanceSheet":{"asOf":"2026-05-31","cash":{"currency":"USD","amount":"10000.00"},"investments":{"currency":"USD","amount":"0.00"},"debt":{"currency":"USD","amount":"0.00"},"realEstate":{"currency":"USD","amount":"0.00"},"otherAssets":{"currency":"USD","amount":"0.00"},"netWorth":{"currency":"USD","amount":"10000.00"},"liquidNetWorth":{"currency":"USD","amount":"10000.00"},"sleeves":[]},"gates":[]}`
	closeJun := `{"month":"2026-06","closedAt":"2026-07-01T12:00:00Z","asOf":"2026-07-01","sourceStateDigest":"` + strings.Repeat("b", 64) + `","balanceSheet":{"asOf":"2026-06-30","cash":{"currency":"USD","amount":"12000.00"},"investments":{"currency":"USD","amount":"0.00"},"debt":{"currency":"USD","amount":"0.00"},"realEstate":{"currency":"USD","amount":"0.00"},"otherAssets":{"currency":"USD","amount":"0.00"},"netWorth":{"currency":"USD","amount":"12000.00"},"liquidNetWorth":{"currency":"USD","amount":"12000.00"},"sleeves":[]},"gates":[]}`

	var memFinal planning.HouseholdState
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var rawStore household.Store
			var err error
			if backend == "memory" {
				rawStore = memory.New()
			} else {
				requireSQLite(t)
				rawStore, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "c7-state.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
			}
			spy := &scanCountingStore{Store: rawStore}
			h, err := planning.WithStore(spy)
			if err != nil {
				rawStore.Close()
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Empty household reports MonthlyCloses Count=0 and non-empty deterministic digest.
			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if state.MonthlyCloses.Count != 0 || state.MonthlyCloses.Digest == "" {
				t.Fatalf("unexpected empty C7 state: %+v", state.MonthlyCloses)
			}

			// 2. Authentic pre-C7 legacy token (21-domain C6 digest, missing monthlyCloses)
			// emits ZERO false diff and ZERO full resync when v1/monthlyclose is empty.
			legacyToken := makePreC7LegacyStateToken(t, state)
			legacyDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if legacyDelta.FullResyncRequired || len(legacyDelta.ChangedDomains) != 0 {
				t.Fatalf("authentic pre-C7 token when empty = (resync=%v, domains=%v), want (false, [])",
					legacyDelta.FullResyncRequired, legacyDelta.ChangedDomains)
			}
			if !reflect.DeepEqual(legacyDelta.State, state) {
				t.Fatalf("pre-C7 token returned mismatched current state")
			}

			// Tampered pre-C7 digest with empty v1/monthlyclose fails safe to fullResyncRequired=true.
			badLegacy := legacyToken
			badLegacy.Digest = "0000000000000000000000000000000000000000000000000000000000000000"
			badLegacyRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &badLegacy})
			if err != nil {
				t.Fatal(err)
			}
			if !badLegacyRes.FullResyncRequired || len(badLegacyRes.ChangedDomains) != 0 {
				t.Fatalf("corrupted pre-C7 digest = (resync=%v, domains=%v), want (true, [])",
					badLegacyRes.FullResyncRequired, badLegacyRes.ChangedDomains)
			}

			// 3. Mutating v1/monthlyclose advances ONLY monthlyCloses (Count=1, then Count=2).
			if err := writeClose(t, rawStore, "2026-05", 1, "2026-05-31", t1, closeMay); err != nil {
				t.Fatal(err)
			}
			next, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "monthlyCloses", state, next)
			if next.MonthlyCloses.Count != 1 {
				t.Fatalf("monthlyCloses count = %d, want 1", next.MonthlyCloses.Count)
			}
			if err := writeClose(t, rawStore, "2026-06", 1, "2026-06-30", t2, closeJun); err != nil {
				t.Fatal(err)
			}
			next2, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "monthlyCloses", next, next2)
			if next2.MonthlyCloses.Count != 2 {
				t.Fatalf("monthlyCloses count after second close = %d, want 2", next2.MonthlyCloses.Count)
			}
			state = next2

			// Pre-C7 legacy token emits ["monthlyCloses"] cleanly once populated.
			legacyPopulated, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if legacyPopulated.FullResyncRequired || !slices.Equal(legacyPopulated.ChangedDomains, []string{"monthlyCloses"}) {
				t.Fatalf("pre-C7 token after close writes = (resync=%v, domains=%v), want (false, [monthlyCloses])",
					legacyPopulated.FullResyncRequired, legacyPopulated.ChangedDomains)
			}

			// 4. Failed write (revision conflict) leaves HouseholdState completely unchanged.
			if err := writeClose(t, rawStore, "2026-06", 1, "2026-06-30", t3, closeJun); !errors.Is(err, storage.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on duplicate 2026-06 rev 1, got %v", err)
			}
			afterConflict, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(state, afterConflict) {
				t.Fatalf("failed monthlyclose write mutated HouseholdState")
			}

			// 5. Tombstoning both closes brings Count back to 0 while preserving revision history.
			for _, month := range []string{"2026-05", "2026-06"} {
				if err := rawStore.Update(ctx, func(w household.Writer) error {
					return storage.TombstoneDual(w, storage.DualWriteRequest{
						CurrentCollection:  "v1/monthlyclose",
						RevisionCollection: "v1/monthlycloserev",
						EntityParts:        []string{month},
						SchemaVersion:      planning.MonthlyCloseSchemaVersion,
						Revision:           2,
						EffectiveAt:        "2026-07-02",
						RecordedAt:         t3,
					})
				}); err != nil {
					t.Fatal(err)
				}
				afterTomb, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatal(err)
				}
				assertOnlyDomainChanged(t, "monthlyCloses", state, afterTomb)
				state = afterTomb
			}
			if state.MonthlyCloses.Count != 0 {
				t.Fatalf("expected 0 monthlyCloses count after tombstoning, got %d", state.MonthlyCloses.Count)
			}

			// 6. Pre-C7 token combined with a budget mutation emits ONLY ["budget"] when monthlyCloses is empty.
			if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(1007), ""); err != nil {
				t.Fatal(err)
			}
			combinedDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if combinedDelta.FullResyncRequired ||
				!slices.Equal(combinedDelta.ChangedDomains, []string{"budget"}) ||
				!slices.Equal(combinedDelta.ChangedBudgetKeys, []string{"@cash"}) {
				t.Fatalf("combined pre-C7 delta = (resync=%v, domains=%v, budgetKeys=%v), want (false, [budget], [@cash])",
					combinedDelta.FullResyncRequired, combinedDelta.ChangedDomains, combinedDelta.ChangedBudgetKeys)
			}

			// 7. Prove current-state reads NEVER scan v1/monthlycloserev.
			if n := spy.count("v1/monthlycloserev"); n != 0 {
				t.Fatalf("StateSummary/StateChanges scanned v1/monthlycloserev %d times, want 0", n)
			}
			if spy.count("v1/monthlyclose") == 0 {
				t.Fatalf("expected current-state v1/monthlyclose scans to run, got 0")
			}

			if backend == "memory" {
				memFinal = state
			} else if !reflect.DeepEqual(memFinal, state) {
				t.Fatalf("memory vs sqlite C7 HouseholdState mismatch:\nmemory: %+v\nsqlite: %+v", memFinal, state)
			}
		})
	}
}

func makePreA1LegacyStateToken(t *testing.T, state planning.HouseholdState) planning.HouseholdState {
	t.Helper()
	overall := sha256.New()
	fmt.Fprintf(overall, "budget=%s\nbank=%s\nenvelopes=%s\nloans=%s\nscenarios=%s\naccounts=%s\nquotes=%s\ncurrency=%s\nreference=%s\nreviews=%s\nhouseholdEntities=%s\nestateInstruments=%s\nownershipEdges=%s\ndocuments=%s\nadvisors=%s\notherAssets=%s\ninsurancePolicies=%s\nhouseholdMandate=%s\nchangeProposals=%s\ndecisionRecords=%s\nexceptionStates=%s\nmonthlyCloses=%s\n",
		state.Budget.Digest, state.Bank.Digest, state.Envelopes.Digest, state.Loans.Digest,
		state.Scenarios.Digest, state.Accounts.Digest, state.Quotes.Digest,
		state.Currency.Digest, state.Reference.Digest, state.Reviews.Digest,
		state.HouseholdEntities.Digest, state.EstateInstruments.Digest, state.OwnershipEdges.Digest,
		state.Documents.Digest, state.Advisors.Digest, state.OtherAssets.Digest, state.InsurancePolicies.Digest,
		state.HouseholdMandate.Digest,
		state.ChangeProposals.Digest, state.DecisionRecords.Digest, state.ExceptionStates.Digest,
		state.MonthlyCloses.Digest)
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "dataSources")
	delete(m, "syncCoverages")
	delete(m, "sourceRecords")
	delete(m, "householdGoals")
	delete(m, "householdLifeEvents")
	delete(m, "baselinePlans")
	delete(m, "taxYearPositions")
	delete(m, "privateBusinessK1s")
	delete(m, "evidenceRefs")
	delete(m, "extractionIntakes")
	delete(m, "closePolicy")
	delete(m, "standingAuthorizations")
	delete(m, "standingAuthUsages")
	m["digest"] = hex.EncodeToString(overall.Sum(nil))
	legacyRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var legacy planning.HouseholdState
	if err := json.Unmarshal(legacyRaw, &legacy); err != nil {
		t.Fatal(err)
	}
	return legacy
}

func TestHouseholdStateA1DataSourceDomains(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 3, 12, 0, 0, 0, time.UTC)

	writeA1 := func(t *testing.T, st household.Store, curCol, revCol, key string, schemaVer int, rev int64, effectiveAt string, recordedAt time.Time, rawPayload string) error {
		t.Helper()
		envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: schemaVer,
			Revision:      strconv.FormatInt(rev, 10),
			Status:        storage.EnvelopeStatusActive,
			EffectiveAt:   effectiveAt,
			RecordedAt:    recordedAt.UTC().Format(time.RFC3339Nano),
			Payload:       json.RawMessage(rawPayload),
		})
		if err != nil {
			return err
		}
		curBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(envBytes)})
		if err != nil {
			return err
		}
		return st.Update(ctx, func(w household.Writer) error {
			return storage.WriteDual(w, storage.DualWriteRequest{
				CurrentCollection:  curCol,
				RevisionCollection: revCol,
				EntityParts:        []string{key},
				CurrentValue:       curBytes,
				SchemaVersion:      schemaVer,
				Revision:           rev,
				EffectiveAt:        effectiveAt,
				RecordedAt:         recordedAt,
				Payload:            json.RawMessage(rawPayload),
			})
		})
	}

	dsPayload1 := `{"id":"src-agg","name":"Aggregator Feed","kind":"aggregator","providerLabel":"simplefin","supportedDomains":["transactions","balances"],"valuationPolicy":"observed","bindings":[]}`
	dsPayload2 := `{"id":"src-agg","name":"Aggregator Feed Updated","kind":"aggregator","providerLabel":"simplefin","supportedDomains":["transactions","balances"],"valuationPolicy":"observed","bindings":[]}`
	scPayload := `{"id":"src-agg|transactions|bank:checking-1","sourceId":"src-agg","domain":"transactions","targetRef":"bank:checking-1","status":"complete","coveredFrom":"2026-06-01","coveredThrough":"2026-06-30","lastSyncedAt":"2026-07-01T12:00:00Z"}`
	srPayload := `{"id":"src-agg|transactions|ext-001","sourceId":"src-agg","domain":"transactions","targetRef":"bank:checking-1","externalRecordId":"ext-001","state":"pending","effectiveDate":"2026-07-01","observedAt":"2026-07-01T12:00:00Z","importedAt":"2026-07-01T12:05:00Z","payloadHash":"` + strings.Repeat("a", 64) + `","amount":{"currency":"USD","amount":"-42.50"}}`

	var memFinal planning.HouseholdState
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var rawStore household.Store
			var err error
			if backend == "memory" {
				rawStore = memory.New()
			} else {
				requireSQLite(t)
				rawStore, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "a1-state.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
			}
			spy := &scanCountingStore{Store: rawStore}
			h, err := planning.WithStore(spy)
			if err != nil {
				rawStore.Close()
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Empty household reports Count=0 and non-empty deterministic digests across all 3 A1 domains.
			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for name, ds := range map[string]planning.DomainState{
				"dataSources":   state.DataSources,
				"syncCoverages": state.SyncCoverages,
				"sourceRecords": state.SourceRecords,
			} {
				if ds.Count != 0 || ds.Digest == "" {
					t.Fatalf("unexpected empty A1 domain %s: %+v", name, ds)
				}
			}

			// 2. Authentic pre-A1 C7 legacy token (22-domain digest, missing A1 fields)
			// emits ZERO false diff and ZERO full resync when A1 collections are empty.
			legacyToken := makePreA1LegacyStateToken(t, state)
			legacyDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if legacyDelta.FullResyncRequired || len(legacyDelta.ChangedDomains) != 0 {
				t.Fatalf("authentic pre-A1 token when empty = (resync=%v, domains=%v), want (false, [])",
					legacyDelta.FullResyncRequired, legacyDelta.ChangedDomains)
			}
			if !reflect.DeepEqual(legacyDelta.State, state) {
				t.Fatalf("pre-A1 token returned mismatched current state")
			}

			// Tampered pre-A1 digest with empty A1 collections fails safe to fullResyncRequired=true.
			badLegacy := legacyToken
			badLegacy.Digest = "0000000000000000000000000000000000000000000000000000000000000000"
			badLegacyRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &badLegacy})
			if err != nil {
				t.Fatal(err)
			}
			if !badLegacyRes.FullResyncRequired || len(badLegacyRes.ChangedDomains) != 0 {
				t.Fatalf("corrupted pre-A1 digest = (resync=%v, domains=%v), want (true, [])",
					badLegacyRes.FullResyncRequired, badLegacyRes.ChangedDomains)
			}

			// 3. Mutating each A1 collection advances ONLY its own DomainState.
			if err := writeA1(t, rawStore, "v1/datasource", "v1/datasourcerev", "src-agg", planning.DataSourceSchemaVersion, 1, "2026-07-01", t1, dsPayload1); err != nil {
				t.Fatal(err)
			}
			next, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "dataSources", state, next)
			if next.DataSources.Count != 1 {
				t.Fatalf("dataSources count = %d, want 1", next.DataSources.Count)
			}
			// Advancing rev 1 -> rev 2 changes digest while keeping Count=1.
			if err := writeA1(t, rawStore, "v1/datasource", "v1/datasourcerev", "src-agg", planning.DataSourceSchemaVersion, 2, "2026-07-02", t2, dsPayload2); err != nil {
				t.Fatal(err)
			}
			next2, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "dataSources", next, next2)
			if next2.DataSources.Count != 1 {
				t.Fatalf("dataSources count after rev 2 = %d, want 1", next2.DataSources.Count)
			}
			state = next2

			if err := writeA1(t, rawStore, "v1/synccoverage", "v1/synccoveragerev", "src-agg|transactions|bank:checking-1", planning.SyncCoverageSchemaVersion, 1, "2026-07-01", t1, scPayload); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "syncCoverages", state, next)
			if next.SyncCoverages.Count != 1 {
				t.Fatalf("syncCoverages count = %d, want 1", next.SyncCoverages.Count)
			}
			state = next

			if err := writeA1(t, rawStore, "v1/sourcerecord", "v1/sourcerecordrev", "src-agg|transactions|ext-001", planning.SourceRecordSchemaVersion, 1, "2026-07-01", t1, srPayload); err != nil {
				t.Fatal(err)
			}
			next, err = h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "sourceRecords", state, next)
			if next.SourceRecords.Count != 1 {
				t.Fatalf("sourceRecords count = %d, want 1", next.SourceRecords.Count)
			}
			state = next

			// Pre-A1 legacy token emits all 3 A1 domains in sorted order once populated.
			legacyPopulated, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			wantA1Domains := []string{"dataSources", "sourceRecords", "syncCoverages"}
			if legacyPopulated.FullResyncRequired || !slices.Equal(legacyPopulated.ChangedDomains, wantA1Domains) {
				t.Fatalf("pre-A1 token after A1 writes = (resync=%v, domains=%v), want (false, %v)",
					legacyPopulated.FullResyncRequired, legacyPopulated.ChangedDomains, wantA1Domains)
			}

			// 4. Failed write (revision conflict) leaves HouseholdState completely unchanged.
			if err := writeA1(t, rawStore, "v1/datasource", "v1/datasourcerev", "src-agg", planning.DataSourceSchemaVersion, 2, "2026-07-03", t3, dsPayload2); !errors.Is(err, storage.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on duplicate src-agg rev 2, got %v", err)
			}
			afterConflict, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(state, afterConflict) {
				t.Fatalf("failed datasource write mutated HouseholdState")
			}

			// 5. Tombstoning each A1 record brings Count back to 0 while preserving revision history.
			for _, tc := range []struct {
				domain    string
				curCol    string
				revCol    string
				key       string
				schemaVer int
				rev       int64
			}{
				{"dataSources", "v1/datasource", "v1/datasourcerev", "src-agg", planning.DataSourceSchemaVersion, 3},
				{"syncCoverages", "v1/synccoverage", "v1/synccoveragerev", "src-agg|transactions|bank:checking-1", planning.SyncCoverageSchemaVersion, 2},
				{"sourceRecords", "v1/sourcerecord", "v1/sourcerecordrev", "src-agg|transactions|ext-001", planning.SourceRecordSchemaVersion, 2},
			} {
				if err := rawStore.Update(ctx, func(w household.Writer) error {
					return storage.TombstoneDual(w, storage.DualWriteRequest{
						CurrentCollection:  tc.curCol,
						RevisionCollection: tc.revCol,
						EntityParts:        []string{tc.key},
						SchemaVersion:      tc.schemaVer,
						Revision:           tc.rev,
						EffectiveAt:        "2026-07-03",
						RecordedAt:         t3,
					})
				}); err != nil {
					t.Fatal(err)
				}
				afterTomb, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatal(err)
				}
				assertOnlyDomainChanged(t, tc.domain, state, afterTomb)
				state = afterTomb
			}
			if state.DataSources.Count != 0 || state.SyncCoverages.Count != 0 || state.SourceRecords.Count != 0 {
				t.Fatalf("expected 0 A1 counts after tombstoning, got ds=%d sc=%d sr=%d",
					state.DataSources.Count, state.SyncCoverages.Count, state.SourceRecords.Count)
			}

			// 6. Pre-A1 token combined with a budget mutation emits ONLY ["budget"] when A1 domains are empty.
			if _, err := h.SetOpeningCash(ctx, "2026-07-01", planning.USDFromCents(1007), ""); err != nil {
				t.Fatal(err)
			}
			combinedDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if combinedDelta.FullResyncRequired ||
				!slices.Equal(combinedDelta.ChangedDomains, []string{"budget"}) ||
				!slices.Equal(combinedDelta.ChangedBudgetKeys, []string{"@cash"}) {
				t.Fatalf("combined pre-A1 delta = (resync=%v, domains=%v, budgetKeys=%v), want (false, [budget], [@cash])",
					combinedDelta.FullResyncRequired, combinedDelta.ChangedDomains, combinedDelta.ChangedBudgetKeys)
			}

			// 7. Prove current-state reads NEVER scan any A1 revision collection.
			for _, revCol := range []string{"v1/datasourcerev", "v1/synccoveragerev", "v1/sourcerecordrev"} {
				if n := spy.count(revCol); n != 0 {
					t.Fatalf("StateSummary/StateChanges scanned %s %d times, want 0", revCol, n)
				}
			}
			for _, curCol := range []string{"v1/datasource", "v1/synccoverage", "v1/sourcerecord"} {
				if spy.count(curCol) == 0 {
					t.Fatalf("expected current-state %s scans to run, got 0", curCol)
				}
			}

			if backend == "memory" {
				memFinal = state
			} else if !reflect.DeepEqual(memFinal, state) {
				t.Fatalf("memory vs sqlite A1 HouseholdState mismatch:\nmemory: %+v\nsqlite: %+v", memFinal, state)
			}
		})
	}
}

func makePreC10LegacyStateToken(t *testing.T, state planning.HouseholdState) planning.HouseholdState {
	t.Helper()
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "householdGoals")
	delete(m, "householdLifeEvents")
	delete(m, "baselinePlans")
	delete(m, "taxYearPositions")
	delete(m, "privateBusinessK1s")
	delete(m, "evidenceRefs")
	delete(m, "extractionIntakes")
	delete(m, "closePolicy")
	delete(m, "standingAuthorizations")
	delete(m, "standingAuthUsages")
	m["digest"] = b0387deOverallDigest(state)
	legacyRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var legacy planning.HouseholdState
	if err := json.Unmarshal(legacyRaw, &legacy); err != nil {
		t.Fatal(err)
	}
	return legacy
}

func c10OverallDigest(state planning.HouseholdState) string {
	overall := sha256.New()
	fmt.Fprintf(overall, "budget=%s\nbank=%s\nenvelopes=%s\nloans=%s\nscenarios=%s\naccounts=%s\nquotes=%s\ncurrency=%s\nreference=%s\nreviews=%s\nhouseholdEntities=%s\nestateInstruments=%s\nownershipEdges=%s\ndocuments=%s\nadvisors=%s\notherAssets=%s\ninsurancePolicies=%s\nhouseholdMandate=%s\nchangeProposals=%s\ndecisionRecords=%s\nexceptionStates=%s\nmonthlyCloses=%s\ndataSources=%s\nsyncCoverages=%s\nsourceRecords=%s\nhouseholdGoals=%s\nhouseholdLifeEvents=%s\nbaselinePlans=%s\n",
		state.Budget.Digest, state.Bank.Digest, state.Envelopes.Digest, state.Loans.Digest,
		state.Scenarios.Digest, state.Accounts.Digest, state.Quotes.Digest,
		state.Currency.Digest, state.Reference.Digest, state.Reviews.Digest,
		state.HouseholdEntities.Digest, state.EstateInstruments.Digest, state.OwnershipEdges.Digest,
		state.Documents.Digest, state.Advisors.Digest, state.OtherAssets.Digest, state.InsurancePolicies.Digest,
		state.HouseholdMandate.Digest,
		state.ChangeProposals.Digest, state.DecisionRecords.Digest, state.ExceptionStates.Digest,
		state.MonthlyCloses.Digest,
		state.DataSources.Digest, state.SyncCoverages.Digest, state.SourceRecords.Digest,
		state.HouseholdGoals.Digest, state.HouseholdLifeEvents.Digest, state.BaselinePlans.Digest)
	return hex.EncodeToString(overall.Sum(nil))
}

func makePreC11LegacyStateToken(t *testing.T, state planning.HouseholdState) planning.HouseholdState {
	t.Helper()
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "taxYearPositions")
	delete(m, "privateBusinessK1s")
	delete(m, "evidenceRefs")
	delete(m, "extractionIntakes")
	delete(m, "closePolicy")
	delete(m, "standingAuthorizations")
	delete(m, "standingAuthUsages")
	m["digest"] = c10OverallDigest(state)
	legacyRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var legacy planning.HouseholdState
	if err := json.Unmarshal(legacyRaw, &legacy); err != nil {
		t.Fatal(err)
	}
	return legacy
}

func c11OverallDigest(state planning.HouseholdState) string {
	overall := sha256.New()
	fmt.Fprintf(overall, "budget=%s\nbank=%s\nenvelopes=%s\nloans=%s\nscenarios=%s\naccounts=%s\nquotes=%s\ncurrency=%s\nreference=%s\nreviews=%s\nhouseholdEntities=%s\nestateInstruments=%s\nownershipEdges=%s\ndocuments=%s\nadvisors=%s\notherAssets=%s\ninsurancePolicies=%s\nhouseholdMandate=%s\nchangeProposals=%s\ndecisionRecords=%s\nexceptionStates=%s\nmonthlyCloses=%s\ndataSources=%s\nsyncCoverages=%s\nsourceRecords=%s\nhouseholdGoals=%s\nhouseholdLifeEvents=%s\nbaselinePlans=%s\ntaxYearPositions=%s\nprivateBusinessK1s=%s\n",
		state.Budget.Digest, state.Bank.Digest, state.Envelopes.Digest, state.Loans.Digest,
		state.Scenarios.Digest, state.Accounts.Digest, state.Quotes.Digest,
		state.Currency.Digest, state.Reference.Digest, state.Reviews.Digest,
		state.HouseholdEntities.Digest, state.EstateInstruments.Digest, state.OwnershipEdges.Digest,
		state.Documents.Digest, state.Advisors.Digest, state.OtherAssets.Digest, state.InsurancePolicies.Digest,
		state.HouseholdMandate.Digest,
		state.ChangeProposals.Digest, state.DecisionRecords.Digest, state.ExceptionStates.Digest,
		state.MonthlyCloses.Digest,
		state.DataSources.Digest, state.SyncCoverages.Digest, state.SourceRecords.Digest,
		state.HouseholdGoals.Digest, state.HouseholdLifeEvents.Digest, state.BaselinePlans.Digest,
		state.TaxYearPositions.Digest, state.PrivateBusinessK1s.Digest)
	return hex.EncodeToString(overall.Sum(nil))
}

func makePreC11EvidenceLegacyStateToken(t *testing.T, state planning.HouseholdState) planning.HouseholdState {
	t.Helper()
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "evidenceRefs")
	delete(m, "extractionIntakes")
	delete(m, "closePolicy")
	delete(m, "standingAuthorizations")
	delete(m, "standingAuthUsages")
	m["digest"] = c11OverallDigest(state)
	legacyRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var legacy planning.HouseholdState
	if err := json.Unmarshal(legacyRaw, &legacy); err != nil {
		t.Fatal(err)
	}
	return legacy
}

func makePreA3StandingAuthLegacyStateToken(t *testing.T, state planning.HouseholdState) planning.HouseholdState {
	t.Helper()
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "closePolicy")
	delete(m, "standingAuthorizations")
	delete(m, "standingAuthUsages")
	m["digest"] = c11EvidenceOverallDigest(state)
	legacyRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var legacy planning.HouseholdState
	if err := json.Unmarshal(legacyRaw, &legacy); err != nil {
		t.Fatal(err)
	}
	return legacy
}

func a3StandingAuthOverallDigest(state planning.HouseholdState) string {
	overall := sha256.New()
	fmt.Fprintf(overall, "budget=%s\nbank=%s\nenvelopes=%s\nloans=%s\nscenarios=%s\naccounts=%s\nquotes=%s\ncurrency=%s\nreference=%s\nreviews=%s\nhouseholdEntities=%s\nestateInstruments=%s\nownershipEdges=%s\ndocuments=%s\nadvisors=%s\notherAssets=%s\ninsurancePolicies=%s\nhouseholdMandate=%s\nchangeProposals=%s\ndecisionRecords=%s\nexceptionStates=%s\nmonthlyCloses=%s\ndataSources=%s\nsyncCoverages=%s\nsourceRecords=%s\nhouseholdGoals=%s\nhouseholdLifeEvents=%s\nbaselinePlans=%s\ntaxYearPositions=%s\nprivateBusinessK1s=%s\nevidenceRefs=%s\nextractionIntakes=%s\nclosePolicy=%s\nstandingAuthorizations=%s\nstandingAuthUsages=%s\n",
		state.Budget.Digest, state.Bank.Digest, state.Envelopes.Digest, state.Loans.Digest,
		state.Scenarios.Digest, state.Accounts.Digest, state.Quotes.Digest,
		state.Currency.Digest, state.Reference.Digest, state.Reviews.Digest,
		state.HouseholdEntities.Digest, state.EstateInstruments.Digest, state.OwnershipEdges.Digest,
		state.Documents.Digest, state.Advisors.Digest, state.OtherAssets.Digest, state.InsurancePolicies.Digest,
		state.HouseholdMandate.Digest,
		state.ChangeProposals.Digest, state.DecisionRecords.Digest, state.ExceptionStates.Digest,
		state.MonthlyCloses.Digest,
		state.DataSources.Digest, state.SyncCoverages.Digest, state.SourceRecords.Digest,
		state.HouseholdGoals.Digest, state.HouseholdLifeEvents.Digest, state.BaselinePlans.Digest,
		state.TaxYearPositions.Digest, state.PrivateBusinessK1s.Digest,
		state.EvidenceRefs.Digest, state.ExtractionIntakes.Digest,
		state.ClosePolicy.Digest,
		state.StandingAuthorizations.Digest, state.StandingAuthUsages.Digest)
	return hex.EncodeToString(overall.Sum(nil))
}

func c11EvidenceOverallDigest(state planning.HouseholdState) string {
	overall := sha256.New()
	fmt.Fprintf(overall, "budget=%s\nbank=%s\nenvelopes=%s\nloans=%s\nscenarios=%s\naccounts=%s\nquotes=%s\ncurrency=%s\nreference=%s\nreviews=%s\nhouseholdEntities=%s\nestateInstruments=%s\nownershipEdges=%s\ndocuments=%s\nadvisors=%s\notherAssets=%s\ninsurancePolicies=%s\nhouseholdMandate=%s\nchangeProposals=%s\ndecisionRecords=%s\nexceptionStates=%s\nmonthlyCloses=%s\ndataSources=%s\nsyncCoverages=%s\nsourceRecords=%s\nhouseholdGoals=%s\nhouseholdLifeEvents=%s\nbaselinePlans=%s\ntaxYearPositions=%s\nprivateBusinessK1s=%s\nevidenceRefs=%s\nextractionIntakes=%s\n",
		state.Budget.Digest, state.Bank.Digest, state.Envelopes.Digest, state.Loans.Digest,
		state.Scenarios.Digest, state.Accounts.Digest, state.Quotes.Digest,
		state.Currency.Digest, state.Reference.Digest, state.Reviews.Digest,
		state.HouseholdEntities.Digest, state.EstateInstruments.Digest, state.OwnershipEdges.Digest,
		state.Documents.Digest, state.Advisors.Digest, state.OtherAssets.Digest, state.InsurancePolicies.Digest,
		state.HouseholdMandate.Digest,
		state.ChangeProposals.Digest, state.DecisionRecords.Digest, state.ExceptionStates.Digest,
		state.MonthlyCloses.Digest,
		state.DataSources.Digest, state.SyncCoverages.Digest, state.SourceRecords.Digest,
		state.HouseholdGoals.Digest, state.HouseholdLifeEvents.Digest, state.BaselinePlans.Digest,
		state.TaxYearPositions.Digest, state.PrivateBusinessK1s.Digest,
		state.EvidenceRefs.Digest, state.ExtractionIntakes.Digest)
	return hex.EncodeToString(overall.Sum(nil))
}

func a3ClosePolicyOverallDigest(state planning.HouseholdState) string {
	overall := sha256.New()
	fmt.Fprintf(overall, "budget=%s\nbank=%s\nenvelopes=%s\nloans=%s\nscenarios=%s\naccounts=%s\nquotes=%s\ncurrency=%s\nreference=%s\nreviews=%s\nhouseholdEntities=%s\nestateInstruments=%s\nownershipEdges=%s\ndocuments=%s\nadvisors=%s\notherAssets=%s\ninsurancePolicies=%s\nhouseholdMandate=%s\nchangeProposals=%s\ndecisionRecords=%s\nexceptionStates=%s\nmonthlyCloses=%s\ndataSources=%s\nsyncCoverages=%s\nsourceRecords=%s\nhouseholdGoals=%s\nhouseholdLifeEvents=%s\nbaselinePlans=%s\ntaxYearPositions=%s\nprivateBusinessK1s=%s\nevidenceRefs=%s\nextractionIntakes=%s\nclosePolicy=%s\n",
		state.Budget.Digest, state.Bank.Digest, state.Envelopes.Digest, state.Loans.Digest,
		state.Scenarios.Digest, state.Accounts.Digest, state.Quotes.Digest,
		state.Currency.Digest, state.Reference.Digest, state.Reviews.Digest,
		state.HouseholdEntities.Digest, state.EstateInstruments.Digest, state.OwnershipEdges.Digest,
		state.Documents.Digest, state.Advisors.Digest, state.OtherAssets.Digest, state.InsurancePolicies.Digest,
		state.HouseholdMandate.Digest,
		state.ChangeProposals.Digest, state.DecisionRecords.Digest, state.ExceptionStates.Digest,
		state.MonthlyCloses.Digest,
		state.DataSources.Digest, state.SyncCoverages.Digest, state.SourceRecords.Digest,
		state.HouseholdGoals.Digest, state.HouseholdLifeEvents.Digest, state.BaselinePlans.Digest,
		state.TaxYearPositions.Digest, state.PrivateBusinessK1s.Digest,
		state.EvidenceRefs.Digest, state.ExtractionIntakes.Digest,
		state.ClosePolicy.Digest)
	return hex.EncodeToString(overall.Sum(nil))
}

func TestHouseholdStateC10PlanningDomains(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 3, 12, 0, 0, 0, time.UTC)
	const wantEmptyDomainDigest = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	const wantEmpty35Digest = "4b70a74c06e6f41f43d16dfbcab0c09eb6bdde42937ca397cba186066119a8af"

	writeC10 := func(t *testing.T, st household.Store, curCol, revCol, key string, rev int64, effectiveAt string, recordedAt time.Time, rawPayload string) error {
		t.Helper()
		envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: 1,
			Revision:      strconv.FormatInt(rev, 10),
			Status:        storage.EnvelopeStatusActive,
			EffectiveAt:   effectiveAt,
			RecordedAt:    recordedAt.UTC().Format(time.RFC3339Nano),
			Payload:       json.RawMessage(rawPayload),
		})
		if err != nil {
			return err
		}
		curBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(envBytes)})
		if err != nil {
			return err
		}
		return st.Update(ctx, func(w household.Writer) error {
			return storage.WriteDual(w, storage.DualWriteRequest{
				CurrentCollection:  curCol,
				RevisionCollection: revCol,
				EntityParts:        []string{key},
				CurrentValue:       curBytes,
				SchemaVersion:      1,
				Revision:           rev,
				EffectiveAt:        effectiveAt,
				RecordedAt:         recordedAt,
				Payload:            json.RawMessage(rawPayload),
			})
		})
	}

	goalPayload1 := `{"id":"goal-college","title":"College Fund","category":"education","priority":"important","status":"active","targetAmount":{"currency":"USD","amount":"120000.00"},"targetDate":"2036-08-01","notes":"Initial college savings target"}`
	goalPayload2 := `{"id":"goal-college","title":"College Fund Updated","category":"education","priority":"important","status":"active","targetAmount":{"currency":"USD","amount":"135000.00"},"targetDate":"2036-08-01","notes":"Updated college savings target"}`
	eventPayload1 := `{"id":"ev-sabbatical","title":"Six-Month Sabbatical","category":"sabbatical","status":"planned","startDate":"2028-01-01","endDate":"2028-06-30","notes":"Planned mid-career sabbatical"}`
	eventPayload2 := `{"id":"ev-sabbatical","title":"Six-Month Sabbatical Updated","category":"sabbatical","status":"planned","startDate":"2028-02-01","endDate":"2028-07-31","notes":"Shifted one month"}`
	planPayload1 := `{"id":"default","title":"Household Baseline Plan","status":"active","asOf":"2026-07-01","notes":"Initial baseline assumptions"}`
	planPayload2 := `{"id":"default","title":"Household Baseline Plan v2","status":"active","asOf":"2026-07-02","notes":"Updated baseline assumptions"}`

	var memFinal planning.HouseholdState
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var rawStore household.Store
			var err error
			if backend == "memory" {
				rawStore = memory.New()
			} else {
				requireSQLite(t)
				rawStore, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "c10-state.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
			}
			spy := &scanCountingStore{Store: rawStore}
			h, err := planning.WithStore(spy)
			if err != nil {
				rawStore.Close()
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Empty household reports Count=0 and deterministic SHA-256 across all 3 C10 domains and overall 32-domain digest.
			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if state.Digest != wantEmpty35Digest {
				t.Fatalf("empty 35-domain StateSummary.Digest = %s, want %s", state.Digest, wantEmpty35Digest)
			}
			for name, ds := range map[string]planning.DomainState{
				"householdGoals":      state.HouseholdGoals,
				"householdLifeEvents": state.HouseholdLifeEvents,
				"baselinePlans":       state.BaselinePlans,
			} {
				if ds.Count != 0 || ds.Digest != wantEmptyDomainDigest {
					t.Fatalf("unexpected empty C10 domain %s: %+v", name, ds)
				}
			}

			// 2. Authentic pre-C10 legacy token (25-domain b0387de digest, missing C10 fields)
			// reconciles cleanly with ZERO false diff when C10 collections are empty.
			legacyToken := makePreC10LegacyStateToken(t, state)
			if legacyToken.Digest != "3b29b72e3e9d18ba7cc5be588f2d02664d17fa9ff6efdd5520abcebd1cdf658e" {
				t.Fatalf("pre-C10 empty token digest = %s, want b0387de 3b29b72e...", legacyToken.Digest)
			}
			legacyDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if legacyDelta.FullResyncRequired || len(legacyDelta.ChangedDomains) != 0 {
				t.Fatalf("authentic pre-C10 token when empty = (resync=%v, domains=%v), want (false, [])",
					legacyDelta.FullResyncRequired, legacyDelta.ChangedDomains)
			}
			if !reflect.DeepEqual(legacyDelta.State, state) {
				t.Fatalf("pre-C10 token returned mismatched current state")
			}

			// Tampered 1-char flipped pre-C10 digest fails closed to fullResyncRequired=true.
			badLegacy := legacyToken
			badLegacy.Digest = "0" + legacyToken.Digest[1:]
			badLegacyRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &badLegacy})
			if err != nil {
				t.Fatal(err)
			}
			if !badLegacyRes.FullResyncRequired || len(badLegacyRes.ChangedDomains) != 0 {
				t.Fatalf("corrupted pre-C10 digest = (resync=%v, domains=%v), want (true, [])",
					badLegacyRes.FullResyncRequired, badLegacyRes.ChangedDomains)
			}

			// 3. Mutating each C10 collection (rev 1 -> rev 2 + conflict) advances ONLY its own DomainState.
			for _, tc := range []struct {
				domain   string
				curCol   string
				revCol   string
				key      string
				payload1 string
				payload2 string
				get      func(planning.HouseholdState) planning.DomainState
			}{
				{"householdGoals", "v1/householdgoal", "v1/householdgoalrev", "goal-college", goalPayload1, goalPayload2, func(s planning.HouseholdState) planning.DomainState { return s.HouseholdGoals }},
				{"householdLifeEvents", "v1/householdlifeevent", "v1/householdlifeeventrev", "ev-sabbatical", eventPayload1, eventPayload2, func(s planning.HouseholdState) planning.DomainState { return s.HouseholdLifeEvents }},
				{"baselinePlans", "v1/baselineplan", "v1/baselineplanrev", "default", planPayload1, planPayload2, func(s planning.HouseholdState) planning.DomainState { return s.BaselinePlans }},
			} {
				if err := writeC10(t, rawStore, tc.curCol, tc.revCol, tc.key, 1, "2026-07-01", t1, tc.payload1); err != nil {
					t.Fatalf("%s rev 1: %v", tc.domain, err)
				}
				next, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatal(err)
				}
				assertOnlyDomainChanged(t, tc.domain, state, next)
				if got := tc.get(next).Count; got != 1 {
					t.Fatalf("%s count after rev 1 = %d, want 1", tc.domain, got)
				}

				if err := writeC10(t, rawStore, tc.curCol, tc.revCol, tc.key, 2, "2026-07-02", t2, tc.payload2); err != nil {
					t.Fatalf("%s rev 2: %v", tc.domain, err)
				}
				next2, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatal(err)
				}
				assertOnlyDomainChanged(t, tc.domain, next, next2)
				if got := tc.get(next2).Count; got != 1 {
					t.Fatalf("%s count after rev 2 = %d, want 1", tc.domain, got)
				}

				// Duplicate rev 2 fails with ErrRevisionConflict and leaves HouseholdState bit-identical.
				if err := writeC10(t, rawStore, tc.curCol, tc.revCol, tc.key, 2, "2026-07-03", t3, tc.payload2); !errors.Is(err, storage.ErrRevisionConflict) {
					t.Fatalf("%s duplicate rev 2 err = %v, want ErrRevisionConflict", tc.domain, err)
				}
				afterConflict, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(next2, afterConflict) {
					t.Fatalf("%s failed write mutated HouseholdState", tc.domain)
				}
				state = next2
			}

			// Pre-C10 legacy token emits all 3 C10 domains in sorted order once populated.
			legacyPopulated, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			wantC10Domains := []string{"baselinePlans", "householdGoals", "householdLifeEvents"}
			if legacyPopulated.FullResyncRequired || !slices.Equal(legacyPopulated.ChangedDomains, wantC10Domains) {
				t.Fatalf("pre-C10 token after C10 writes = (resync=%v, domains=%v), want (false, %v)",
					legacyPopulated.FullResyncRequired, legacyPopulated.ChangedDomains, wantC10Domains)
			}

			// Tampered token: pre-C10 digest paired with non-empty C10 fields fails closed.
			tamperedPreC10 := state
			tamperedPreC10.Digest = b0387deOverallDigest(state)
			tamperedRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &tamperedPreC10})
			if err != nil {
				t.Fatal(err)
			}
			if !tamperedRes.FullResyncRequired || len(tamperedRes.ChangedDomains) != 0 {
				t.Fatalf("tampered pre-C10 digest with non-empty C10 fields = (resync=%v, domains=%v), want (true, [])",
					tamperedRes.FullResyncRequired, tamperedRes.ChangedDomains)
			}

			// 4. Tombstoning each C10 record returns Count to 0 and Digest to empty while retaining all 3 revisions in *rev.
			for _, tc := range []struct {
				domain string
				curCol string
				revCol string
				key    string
			}{
				{"householdGoals", "v1/householdgoal", "v1/householdgoalrev", "goal-college"},
				{"householdLifeEvents", "v1/householdlifeevent", "v1/householdlifeeventrev", "ev-sabbatical"},
				{"baselinePlans", "v1/baselineplan", "v1/baselineplanrev", "default"},
			} {
				if err := rawStore.Update(ctx, func(w household.Writer) error {
					return storage.TombstoneDual(w, storage.DualWriteRequest{
						CurrentCollection:  tc.curCol,
						RevisionCollection: tc.revCol,
						EntityParts:        []string{tc.key},
						SchemaVersion:      1,
						Revision:           3,
						EffectiveAt:        "2026-07-03",
						RecordedAt:         t3,
					})
				}); err != nil {
					t.Fatal(err)
				}
				afterTomb, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatal(err)
				}
				assertOnlyDomainChanged(t, tc.domain, state, afterTomb)
				state = afterTomb
			}
			for name, ds := range map[string]planning.DomainState{
				"householdGoals":      state.HouseholdGoals,
				"householdLifeEvents": state.HouseholdLifeEvents,
				"baselinePlans":       state.BaselinePlans,
			} {
				if ds.Count != 0 || ds.Digest != wantEmptyDomainDigest {
					t.Fatalf("expected empty C10 domain %s after tombstone, got %+v", name, ds)
				}
			}

			// 5. Pre-C10 token combined with a budget mutation emits ONLY ["budget"] when C10 domains are empty.
			if _, err := h.SetOpeningCash(ctx, "2026-07-01", planning.USDFromCents(1007), ""); err != nil {
				t.Fatal(err)
			}
			combinedDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if combinedDelta.FullResyncRequired ||
				!slices.Equal(combinedDelta.ChangedDomains, []string{"budget"}) ||
				!slices.Equal(combinedDelta.ChangedBudgetKeys, []string{"@cash"}) {
				t.Fatalf("combined pre-C10 delta = (resync=%v, domains=%v, budgetKeys=%v), want (false, [budget], [@cash])",
					combinedDelta.FullResyncRequired, combinedDelta.ChangedDomains, combinedDelta.ChangedBudgetKeys)
			}

			// 6. Prove current-state reads NEVER scan any C10 revision collection.
			for _, revCol := range []string{"v1/householdgoalrev", "v1/householdlifeeventrev", "v1/baselineplanrev"} {
				if n := spy.count(revCol); n != 0 {
					t.Fatalf("StateSummary/StateChanges scanned %s %d times, want 0", revCol, n)
				}
			}
			for _, curCol := range []string{"v1/householdgoal", "v1/householdlifeevent", "v1/baselineplan"} {
				if spy.count(curCol) == 0 {
					t.Fatalf("expected current-state %s scans to run, got 0", curCol)
				}
			}

			// Verify all 3 revisions remain persisted in each C10 revision collection.
			if err := rawStore.View(ctx, func(r household.Reader) error {
				for _, revCol := range []string{"v1/householdgoalrev", "v1/householdlifeeventrev", "v1/baselineplanrev"} {
					rows, err := r.Scan(revCol, household.ScanOptions{})
					if err != nil {
						return err
					}
					if len(rows) != 3 {
						t.Fatalf("%s revision count = %d, want 3", revCol, len(rows))
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			if backend == "memory" {
				memFinal = state
			} else if !reflect.DeepEqual(memFinal, state) {
				t.Fatalf("memory vs sqlite C10 HouseholdState mismatch:\nmemory: %+v\nsqlite: %+v", memFinal, state)
			}
		})
	}
}

func TestHouseholdStateC11TaxDomains(t *testing.T) {
	ctx := t.Context()
	const wantEmptyDomainDigest = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	const wantEmpty28Digest = "f810bbdf8bb6c0e7343f8d1503c88a2c60d27cbf040d790e121a710905b8903c"
	const wantEmpty35Digest = "4b70a74c06e6f41f43d16dfbcab0c09eb6bdde42937ca397cba186066119a8af"

	var memEmpty, memFinal planning.HouseholdState
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var rawStore household.Store
			var err error
			if backend == "memory" {
				rawStore = memory.New()
			} else {
				requireSQLite(t)
				rawStore, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "c11-state.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
			}
			spy := &scanCountingStore{Store: rawStore}
			h, err := planning.WithStore(spy)
			if err != nil {
				rawStore.Close()
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Empty household reports Count=0 and deterministic SHA-256 across both C11 domains and overall 32-domain digest.
			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if state.Digest != wantEmpty35Digest {
				t.Fatalf("empty 35-domain StateSummary.Digest = %s, want %s", state.Digest, wantEmpty35Digest)
			}
			if wantRef := a3StandingAuthOverallDigest(state); state.Digest != wantRef {
				t.Fatalf("empty 35-domain StateSummary.Digest = %s, want ref %s", state.Digest, wantRef)
			}
			for name, ds := range map[string]planning.DomainState{
				"taxYearPositions":   state.TaxYearPositions,
				"privateBusinessK1s": state.PrivateBusinessK1s,
			} {
				if ds.Count != 0 || ds.Digest != wantEmptyDomainDigest {
					t.Fatalf("unexpected empty C11 domain %s: %+v", name, ds)
				}
			}
			if backend == "memory" {
				memEmpty = state
			} else if !reflect.DeepEqual(memEmpty, state) {
				t.Fatalf("memory vs sqlite empty C11 HouseholdState mismatch:\nmemory: %+v\nsqlite: %+v", memEmpty, state)
			}

			// 2. Authentic pre-C11 legacy token (28-domain C10 digest, missing C11 fields)
			// reconciles cleanly with ZERO false diff when C11 collections are empty.
			legacyToken := makePreC11LegacyStateToken(t, state)
			if legacyToken.Digest != wantEmpty28Digest {
				t.Fatalf("pre-C11 empty token digest = %s, want 28-domain %s", legacyToken.Digest, wantEmpty28Digest)
			}
			legacyDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacyToken})
			if err != nil {
				t.Fatal(err)
			}
			if legacyDelta.FullResyncRequired || len(legacyDelta.ChangedDomains) != 0 {
				t.Fatalf("authentic pre-C11 token when empty = (resync=%v, domains=%v), want (false, [])",
					legacyDelta.FullResyncRequired, legacyDelta.ChangedDomains)
			}
			if !reflect.DeepEqual(legacyDelta.State, state) {
				t.Fatalf("pre-C11 token returned mismatched current state")
			}

			// Tampered 1-char flipped pre-C11 digest fails closed to fullResyncRequired=true.
			badLegacy := legacyToken
			badLegacy.Digest = "0" + legacyToken.Digest[1:]
			badLegacyRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &badLegacy})
			if err != nil {
				t.Fatal(err)
			}
			if !badLegacyRes.FullResyncRequired || len(badLegacyRes.ChangedDomains) != 0 {
				t.Fatalf("corrupted pre-C11 digest = (resync=%v, domains=%v), want (true, [])",
					badLegacyRes.FullResyncRequired, badLegacyRes.ChangedDomains)
			}

			// Seed active OtherAssetPrivateBusiness so SavePrivateBusinessK1 can link to it cleanly.
			val := planning.USDFromCents(500_000_00)
			if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				EffectiveAt: "2026-01-15",
				Payload: planning.OtherAsset{
					ID:           "biz-acme",
					Kind:         planning.OtherAssetPrivateBusiness,
					Name:         "Acme Operating LLC",
					ValuationUSD: &val,
					ValuedAsOf:   "2026-01-15",
				},
			}); err != nil {
				t.Fatalf("SaveOtherAsset: %v", err)
			}
			stateAfterAsset, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "otherAssets", state, stateAfterAsset)
			preC11WithAsset := makePreC11LegacyStateToken(t, stateAfterAsset)
			state = stateAfterAsset

			// 3. SaveTaxYearPosition rev 1 -> rev 2 + revision conflict isolates ONLY taxYearPositions.
			estTax := planning.USDFromCents(42_500_00)
			typ1, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
				EffectiveAt: "2026-04-15",
				Payload: planning.TaxYearPosition{
					TaxYear:                        2026,
					FilingStatus:                   planning.TaxYearFilingStatusMarriedJoint,
					EstimatedCurrentYearFederalTax: &estTax,
					Notes:                          "Q1 estimate",
				},
			})
			if err != nil {
				t.Fatalf("SaveTaxYearPosition rev 1: %v", err)
			}
			next, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "taxYearPositions", state, next)
			if next.TaxYearPositions.Count != 1 {
				t.Fatalf("taxYearPositions count after rev 1 = %d, want 1", next.TaxYearPositions.Count)
			}

			estTax2 := planning.USDFromCents(45_000_00)
			typ2, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: typ1.Revision,
				Payload: planning.TaxYearPosition{
					TaxYear:                        2026,
					FilingStatus:                   planning.TaxYearFilingStatusMarriedJoint,
					EstimatedCurrentYearFederalTax: &estTax2,
					Notes:                          "Q2 estimate",
				},
			})
			if err != nil {
				t.Fatalf("SaveTaxYearPosition rev 2: %v", err)
			}
			next2, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "taxYearPositions", next, next2)
			if next2.TaxYearPositions.Count != 1 {
				t.Fatalf("taxYearPositions count after rev 2 = %d, want 1", next2.TaxYearPositions.Count)
			}

			// Stale expectedRevision fails with ErrRevisionConflict and leaves HouseholdState bit-identical.
			if _, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
				EffectiveAt:      "2026-06-16",
				ExpectedRevision: typ1.Revision,
				Payload: planning.TaxYearPosition{
					TaxYear:      2026,
					FilingStatus: planning.TaxYearFilingStatusMarriedJoint,
				},
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale SaveTaxYearPosition err = %v, want ErrRevisionConflict", err)
			}
			afterConflict, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(next2, afterConflict) {
				t.Fatalf("failed SaveTaxYearPosition mutated HouseholdState")
			}
			state = next2

			// 4. SavePrivateBusinessK1 rev 1 -> rev 2 + revision conflict isolates ONLY privateBusinessK1s.
			k1_1, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				EffectiveAt: "2026-04-15",
				Payload: planning.PrivateBusinessK1{
					ID:           "k1-acme-2026",
					AssetID:      "biz-acme",
					TaxYear:      2026,
					EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
					Status:       planning.PrivateBusinessK1StatusEstimated,
					ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
					Items: planning.PrivateBusinessK1Items{
						OrdinaryBusinessIncome: planning.USDFromCents(125_000_00),
					},
				},
			})
			if err != nil {
				t.Fatalf("SavePrivateBusinessK1 rev 1: %v", err)
			}
			afterK1_1, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "privateBusinessK1s", state, afterK1_1)
			if afterK1_1.PrivateBusinessK1s.Count != 1 {
				t.Fatalf("privateBusinessK1s count after rev 1 = %d, want 1", afterK1_1.PrivateBusinessK1s.Count)
			}

			k1_2, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: k1_1.Revision,
				Payload: planning.PrivateBusinessK1{
					ID:           "k1-acme-2026",
					AssetID:      "biz-acme",
					TaxYear:      2026,
					EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
					Status:       planning.PrivateBusinessK1StatusFinal,
					ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
					Items: planning.PrivateBusinessK1Items{
						OrdinaryBusinessIncome: planning.USDFromCents(130_000_00),
					},
				},
			})
			if err != nil {
				t.Fatalf("SavePrivateBusinessK1 rev 2: %v", err)
			}
			afterK1_2, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "privateBusinessK1s", afterK1_1, afterK1_2)
			if afterK1_2.PrivateBusinessK1s.Count != 1 {
				t.Fatalf("privateBusinessK1s count after rev 2 = %d, want 1", afterK1_2.PrivateBusinessK1s.Count)
			}

			if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				EffectiveAt:      "2026-06-16",
				ExpectedRevision: k1_1.Revision,
				Payload: planning.PrivateBusinessK1{
					ID:           "k1-acme-2026",
					AssetID:      "biz-acme",
					TaxYear:      2026,
					EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
					Status:       planning.PrivateBusinessK1StatusFinal,
					ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
				},
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale SavePrivateBusinessK1 err = %v, want ErrRevisionConflict", err)
			}
			afterK1Conflict, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(afterK1_2, afterK1Conflict) {
				t.Fatalf("failed SavePrivateBusinessK1 mutated HouseholdState")
			}
			state = afterK1_2

			// Pre-C11 legacy token emits both C11 domains in canonical sorted order once populated.
			legacyPopulated, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preC11WithAsset})
			if err != nil {
				t.Fatal(err)
			}
			wantC11Domains := []string{"privateBusinessK1s", "taxYearPositions"}
			if legacyPopulated.FullResyncRequired || !slices.Equal(legacyPopulated.ChangedDomains, wantC11Domains) {
				t.Fatalf("pre-C11 token after C11 writes = (resync=%v, domains=%v), want (false, %v)",
					legacyPopulated.FullResyncRequired, legacyPopulated.ChangedDomains, wantC11Domains)
			}

			// Tampered token: pre-C11 digest paired with non-empty C11 fields fails closed.
			tamperedPreC11 := state
			tamperedPreC11.Digest = c10OverallDigest(state)
			tamperedRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &tamperedPreC11})
			if err != nil {
				t.Fatal(err)
			}
			if !tamperedRes.FullResyncRequired || len(tamperedRes.ChangedDomains) != 0 {
				t.Fatalf("tampered pre-C11 digest with non-empty C11 fields = (resync=%v, domains=%v), want (true, [])",
					tamperedRes.FullResyncRequired, tamperedRes.ChangedDomains)
			}

			// 5. Archiving (tombstoning) both C11 records returns Count=0 and Digest=empty while retaining all 3 revisions in *rev.
			if _, err := h.ArchiveTaxYearPosition(ctx, planning.ArchiveTaxYearPositionRequest{
				TaxYear:          2026,
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: typ2.Revision,
			}); err != nil {
				t.Fatalf("ArchiveTaxYearPosition: %v", err)
			}
			afterArchTYP, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "taxYearPositions", state, afterArchTYP)
			if afterArchTYP.TaxYearPositions.Count != 0 || afterArchTYP.TaxYearPositions.Digest != wantEmptyDomainDigest {
				t.Fatalf("expected empty taxYearPositions after archive, got %+v", afterArchTYP.TaxYearPositions)
			}

			if _, err := h.ArchivePrivateBusinessK1(ctx, planning.ArchivePrivateBusinessK1Request{
				ID:               "k1-acme-2026",
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: k1_2.Revision,
			}); err != nil {
				t.Fatalf("ArchivePrivateBusinessK1: %v", err)
			}
			afterArchK1, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertOnlyDomainChanged(t, "privateBusinessK1s", afterArchTYP, afterArchK1)
			if afterArchK1.PrivateBusinessK1s.Count != 0 || afterArchK1.PrivateBusinessK1s.Digest != wantEmptyDomainDigest {
				t.Fatalf("expected empty privateBusinessK1s after archive, got %+v", afterArchK1.PrivateBusinessK1s)
			}
			state = afterArchK1

			// 6. Prove current-state reads NEVER scan C11 revision collections.
			for _, revCol := range []string{"v1/taxyearpositionrev", "v1/privatebusinessk1rev"} {
				if n := spy.count(revCol); n != 0 {
					t.Fatalf("StateSummary/StateChanges scanned %s %d times, want 0", revCol, n)
				}
			}
			for _, curCol := range []string{"v1/taxyearposition", "v1/privatebusinessk1"} {
				if spy.count(curCol) == 0 {
					t.Fatalf("expected current-state %s scans to run, got 0", curCol)
				}
			}

			// Verify all 3 revisions remain persisted in each C11 revision collection.
			if err := rawStore.View(ctx, func(r household.Reader) error {
				for _, revCol := range []string{"v1/taxyearpositionrev", "v1/privatebusinessk1rev"} {
					rows, err := r.Scan(revCol, household.ScanOptions{})
					if err != nil {
						return err
					}
					if len(rows) != 3 {
						t.Fatalf("%s revision count = %d, want 3", revCol, len(rows))
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			// Verify cross-backend count parity after full lifecycle (recordedAt timestamps differ per write).
			if backend == "memory" {
				memFinal = state
			} else {
				if state.TaxYearPositions != memFinal.TaxYearPositions || state.PrivateBusinessK1s != memFinal.PrivateBusinessK1s {
					t.Fatalf("memory vs sqlite final C11 domain states mismatch:\nmemory: %+v / %+v\nsqlite: %+v / %+v",
						memFinal.TaxYearPositions, memFinal.PrivateBusinessK1s,
						state.TaxYearPositions, state.PrivateBusinessK1s)
				}
			}
		})
	}
}

func TestHouseholdStateC11EvidenceDomains(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 3, 12, 0, 0, 0, time.UTC)
	const wantEmptyDomainDigest = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	const wantEmptyB0387DEDigest = "3b29b72e3e9d18ba7cc5be588f2d02664d17fa9ff6efdd5520abcebd1cdf658e"
	const wantEmpty30Digest = "b20de6d4cbfee32adc75d68f5f2d2c8de9232d9d63a66eab1b5d8ff15dbbbba7"
	const wantEmpty35Digest = "4b70a74c06e6f41f43d16dfbcab0c09eb6bdde42937ca397cba186066119a8af"

	writeC11Evidence := func(t *testing.T, st household.Store, curCol, revCol, key string, schemaVer int, rev int64, effectiveAt string, recordedAt time.Time, rawPayload string) error {
		t.Helper()
		envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: schemaVer,
			Revision:      strconv.FormatInt(rev, 10),
			Status:        storage.EnvelopeStatusActive,
			EffectiveAt:   effectiveAt,
			RecordedAt:    recordedAt.UTC().Format(time.RFC3339Nano),
			Payload:       json.RawMessage(rawPayload),
		})
		if err != nil {
			return err
		}
		curBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(envBytes)})
		if err != nil {
			return err
		}
		return st.Update(ctx, func(w household.Writer) error {
			return storage.WriteDual(w, storage.DualWriteRequest{
				CurrentCollection:  curCol,
				RevisionCollection: revCol,
				EntityParts:        []string{key},
				CurrentValue:       curBytes,
				SchemaVersion:      schemaVer,
				Revision:           rev,
				EffectiveAt:        effectiveAt,
				RecordedAt:         recordedAt,
				Payload:            json.RawMessage(rawPayload),
			})
		})
	}

	evPayload1 := `{"id":"ev-pol-cov-1","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","value":{"kind":"usd","usd":{"currency":"USD","amount":"1000000.00"}},"documentRefId":"doc-pol-1","documentSha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","effectiveDate":"2026-07-01","observedAt":"2026-07-01T12:00:00Z","extractionMethod":"ocr_extraction","qualityState":"unverified_extraction","verificationStatus":"unverified","intakeId":"intake-pol-1"}`
	evPayload2 := `{"id":"ev-pol-cov-1","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","value":{"kind":"usd","usd":{"currency":"USD","amount":"1000000.00"}},"documentRefId":"doc-pol-1","documentSha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","effectiveDate":"2026-07-01","observedAt":"2026-07-01T12:00:00Z","extractionMethod":"ocr_extraction","qualityState":"verified_document","verificationStatus":"verified","verifiedAt":"2026-07-02T12:00:00Z","verifiedByEntityId":"entity-alex","intakeId":"intake-pol-1"}`
	intakePayload1 := `{"id":"intake-pol-1","documentRefId":"doc-pol-1","documentSha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","documentProfile":"insurance_policy","extractionMethod":"ocr_extraction","extractionAgent":"local-ocr-v1","completeness":"partial","contentDigest":"fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210","extractedEvidenceIds":["ev-pol-cov-1"],"unextractedFields":["/rider/waiver"],"conflictCount":0,"warnings":[],"observedAt":"2026-07-01T12:00:00Z"}`
	intakePayload2 := `{"id":"intake-pol-1","documentRefId":"doc-pol-1","documentSha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","documentProfile":"insurance_policy","extractionMethod":"ocr_extraction","extractionAgent":"local-ocr-v1","completeness":"complete","contentDigest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","extractedEvidenceIds":["ev-pol-cov-1"],"unextractedFields":[],"conflictCount":0,"warnings":[],"observedAt":"2026-07-02T12:00:00Z"}`

	var memEmpty, memPopulated, memFinal planning.HouseholdState
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var rawStore household.Store
			var err error
			if backend == "memory" {
				rawStore = memory.New()
			} else {
				requireSQLite(t)
				rawStore, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "c11-evidence-state.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
			}
			spy := &scanCountingStore{Store: rawStore}
			h, err := planning.WithStore(spy)
			if err != nil {
				rawStore.Close()
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Empty household reports Count=0 and deterministic SHA-256 across both C11 evidence domains and overall 32-domain digest.
			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if state.Digest != wantEmpty35Digest {
				t.Fatalf("empty 35-domain StateSummary.Digest = %s, want %s", state.Digest, wantEmpty35Digest)
			}
			if wantRef := a3StandingAuthOverallDigest(state); state.Digest != wantRef {
				t.Fatalf("empty 35-domain StateSummary.Digest = %s, want ref %s", state.Digest, wantRef)
			}
			for name, ds := range map[string]planning.DomainState{
				"evidenceRefs":      state.EvidenceRefs,
				"extractionIntakes": state.ExtractionIntakes,
			} {
				if ds.Count != 0 || ds.Digest != wantEmptyDomainDigest {
					t.Fatalf("unexpected empty C11 evidence domain %s: %+v", name, ds)
				}
			}
			if backend == "memory" {
				memEmpty = state
			} else if !reflect.DeepEqual(memEmpty, state) {
				t.Fatalf("memory vs sqlite empty C11 evidence HouseholdState mismatch:\nmemory: %+v\nsqlite: %+v", memEmpty, state)
			}

			// 2. Authentic pre-C11-evidence (30-domain) and pre-C10 (25-domain b0387de) legacy tokens
			// reconcile cleanly with ZERO false diffs when C11 evidence collections are empty.
			preC11Evidence := makePreC11EvidenceLegacyStateToken(t, state)
			if preC11Evidence.Digest != wantEmpty30Digest {
				t.Fatalf("pre-C11-evidence empty token digest = %s, want 30-domain %s", preC11Evidence.Digest, wantEmpty30Digest)
			}
			preC10 := makePreC10LegacyStateToken(t, state)
			if preC10.Digest != wantEmptyB0387DEDigest {
				t.Fatalf("pre-C10 empty token digest = %s, want b0387de %s", preC10.Digest, wantEmptyB0387DEDigest)
			}
			for _, tc := range []struct {
				name  string
				token planning.HouseholdState
			}{
				{"pre-C11-evidence", preC11Evidence},
				{"pre-C10-b0387de", preC10},
			} {
				delta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &tc.token})
				if err != nil {
					t.Fatal(err)
				}
				if delta.FullResyncRequired || len(delta.ChangedDomains) != 0 {
					t.Fatalf("authentic %s token when empty = (resync=%v, domains=%v), want (false, [])",
						tc.name, delta.FullResyncRequired, delta.ChangedDomains)
				}
				if !reflect.DeepEqual(delta.State, state) {
					t.Fatalf("%s token returned mismatched current state", tc.name)
				}

				bad := tc.token
				bad.Digest = "0" + tc.token.Digest[1:]
				if bad.Digest == tc.token.Digest {
					bad.Digest = "1" + tc.token.Digest[1:]
				}
				badRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &bad})
				if err != nil {
					t.Fatal(err)
				}
				if !badRes.FullResyncRequired || len(badRes.ChangedDomains) != 0 {
					t.Fatalf("tampered %s token = (resync=%v, domains=%v), want (true, [])",
						tc.name, badRes.FullResyncRequired, badRes.ChangedDomains)
				}
			}

			// 3. Write rev 1, update rev 2, and fail duplicate rev 2 across v1/evidenceref and v1/extractionintake.
			for _, tc := range []struct {
				domain    string
				curCol    string
				revCol    string
				key       string
				schemaVer int
				payload1  string
				payload2  string
				getCount  func(planning.HouseholdState) int
			}{
				{
					domain:    "evidenceRefs",
					curCol:    planning.EvidenceRefCollection,
					revCol:    planning.EvidenceRefRevisionCollection,
					key:       "ev-pol-cov-1",
					schemaVer: planning.EvidenceRefSchemaVersion,
					payload1:  evPayload1,
					payload2:  evPayload2,
					getCount:  func(s planning.HouseholdState) int { return s.EvidenceRefs.Count },
				},
				{
					domain:    "extractionIntakes",
					curCol:    planning.ExtractionIntakeCollection,
					revCol:    planning.ExtractionIntakeRevisionCollection,
					key:       "intake-pol-1",
					schemaVer: planning.ExtractionIntakeSchemaVersion,
					payload1:  intakePayload1,
					payload2:  intakePayload2,
					getCount:  func(s planning.HouseholdState) int { return s.ExtractionIntakes.Count },
				},
			} {
				if err := writeC11Evidence(t, rawStore, tc.curCol, tc.revCol, tc.key, tc.schemaVer, 1, "2026-07-01", t1, tc.payload1); err != nil {
					t.Fatalf("write rev 1 %s: %v", tc.domain, err)
				}
				next, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatal(err)
				}
				assertOnlyDomainChanged(t, tc.domain, state, next)
				if tc.getCount(next) != 1 {
					t.Fatalf("%s count after rev 1 = %d, want 1", tc.domain, tc.getCount(next))
				}

				if err := writeC11Evidence(t, rawStore, tc.curCol, tc.revCol, tc.key, tc.schemaVer, 2, "2026-07-02", t2, tc.payload2); err != nil {
					t.Fatalf("write rev 2 %s: %v", tc.domain, err)
				}
				next2, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatal(err)
				}
				assertOnlyDomainChanged(t, tc.domain, next, next2)
				if tc.getCount(next2) != 1 {
					t.Fatalf("%s count after rev 2 = %d, want 1", tc.domain, tc.getCount(next2))
				}

				// Duplicate rev 2 fails with ErrRevisionConflict and leaves HouseholdState bit-identical.
				if err := writeC11Evidence(t, rawStore, tc.curCol, tc.revCol, tc.key, tc.schemaVer, 2, "2026-07-03", t3, tc.payload2); !errors.Is(err, storage.ErrRevisionConflict) {
					t.Fatalf("duplicate rev 2 %s err = %v, want ErrRevisionConflict", tc.domain, err)
				}
				afterConflict, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(next2, afterConflict) {
					t.Fatalf("failed %s write mutated HouseholdState", tc.domain)
				}
				state = next2
			}

			if backend == "memory" {
				memPopulated = state
			} else if !reflect.DeepEqual(memPopulated, state) {
				t.Fatalf("memory vs sqlite populated C11 evidence HouseholdState mismatch:\nmemory: %+v\nsqlite: %+v", memPopulated, state)
			}

			// 4. Pre-C11-evidence token emits both C11 evidence domains in sorted order when populated.
			legacyPopulated, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preC11Evidence})
			if err != nil {
				t.Fatal(err)
			}
			wantBoth := []string{"evidenceRefs", "extractionIntakes"}
			if legacyPopulated.FullResyncRequired || !slices.Equal(legacyPopulated.ChangedDomains, wantBoth) {
				t.Fatalf("pre-C11-evidence token after C11 writes = (resync=%v, domains=%v), want (false, %v)",
					legacyPopulated.FullResyncRequired, legacyPopulated.ChangedDomains, wantBoth)
			}

			// Tampered token: 30-domain digest paired with non-empty C11 evidence fields fails closed.
			tampered := state
			tampered.Digest = c11OverallDigest(state)
			tamperedRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &tampered})
			if err != nil {
				t.Fatal(err)
			}
			if !tamperedRes.FullResyncRequired || len(tamperedRes.ChangedDomains) != 0 {
				t.Fatalf("tampered 30-domain digest with populated C11 fields = (resync=%v, domains=%v), want (true, [])",
					tamperedRes.FullResyncRequired, tamperedRes.ChangedDomains)
			}

			// 5. Tombstoning rev 3 returns Count=0 and empty digest while retaining all 3 revisions in *rev.
			for _, tc := range []struct {
				domain    string
				curCol    string
				revCol    string
				key       string
				schemaVer int
				getState  func(planning.HouseholdState) planning.DomainState
			}{
				{
					domain:    "evidenceRefs",
					curCol:    planning.EvidenceRefCollection,
					revCol:    planning.EvidenceRefRevisionCollection,
					key:       "ev-pol-cov-1",
					schemaVer: planning.EvidenceRefSchemaVersion,
					getState:  func(s planning.HouseholdState) planning.DomainState { return s.EvidenceRefs },
				},
				{
					domain:    "extractionIntakes",
					curCol:    planning.ExtractionIntakeCollection,
					revCol:    planning.ExtractionIntakeRevisionCollection,
					key:       "intake-pol-1",
					schemaVer: planning.ExtractionIntakeSchemaVersion,
					getState:  func(s planning.HouseholdState) planning.DomainState { return s.ExtractionIntakes },
				},
			} {
				if err := rawStore.Update(ctx, func(w household.Writer) error {
					return storage.TombstoneDual(w, storage.DualWriteRequest{
						CurrentCollection:  tc.curCol,
						RevisionCollection: tc.revCol,
						EntityParts:        []string{tc.key},
						SchemaVersion:      tc.schemaVer,
						Revision:           3,
						EffectiveAt:        "2026-07-03",
						RecordedAt:         t3,
					})
				}); err != nil {
					t.Fatalf("TombstoneDual(%s): %v", tc.domain, err)
				}
				afterTomb, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatal(err)
				}
				assertOnlyDomainChanged(t, tc.domain, state, afterTomb)
				ds := tc.getState(afterTomb)
				if ds.Count != 0 || ds.Digest != wantEmptyDomainDigest {
					t.Fatalf("expected empty %s after tombstone, got %+v", tc.domain, ds)
				}
				state = afterTomb
			}

			// 6. Prove current-state reads NEVER scan C11 revision collections.
			for _, revCol := range []string{planning.EvidenceRefRevisionCollection, planning.ExtractionIntakeRevisionCollection} {
				if n := spy.count(revCol); n != 0 {
					t.Fatalf("StateSummary/StateChanges scanned %s %d times, want 0", revCol, n)
				}
			}
			for _, curCol := range []string{planning.EvidenceRefCollection, planning.ExtractionIntakeCollection} {
				if spy.count(curCol) == 0 {
					t.Fatalf("expected current-state %s scans to run, got 0", curCol)
				}
			}

			// Verify all 3 revisions remain persisted in each C11 revision collection.
			if err := rawStore.View(ctx, func(r household.Reader) error {
				for _, revCol := range []string{planning.EvidenceRefRevisionCollection, planning.ExtractionIntakeRevisionCollection} {
					rows, err := r.Scan(revCol, household.ScanOptions{})
					if err != nil {
						return err
					}
					if len(rows) != 3 {
						t.Fatalf("%s revision count = %d, want 3", revCol, len(rows))
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			if backend == "memory" {
				memFinal = state
			} else if !reflect.DeepEqual(memFinal, state) {
				t.Fatalf("memory vs sqlite final C11 evidence HouseholdState mismatch:\nmemory: %+v\nsqlite: %+v", memFinal, state)
			}
		})
	}
}

func b0387deOverallDigest(state planning.HouseholdState) string {
	overall := sha256.New()
	fmt.Fprintf(overall, "budget=%s\nbank=%s\nenvelopes=%s\nloans=%s\nscenarios=%s\naccounts=%s\nquotes=%s\ncurrency=%s\nreference=%s\nreviews=%s\nhouseholdEntities=%s\nestateInstruments=%s\nownershipEdges=%s\ndocuments=%s\nadvisors=%s\notherAssets=%s\ninsurancePolicies=%s\nhouseholdMandate=%s\nchangeProposals=%s\ndecisionRecords=%s\nexceptionStates=%s\nmonthlyCloses=%s\ndataSources=%s\nsyncCoverages=%s\nsourceRecords=%s\n",
		state.Budget.Digest, state.Bank.Digest, state.Envelopes.Digest, state.Loans.Digest,
		state.Scenarios.Digest, state.Accounts.Digest, state.Quotes.Digest,
		state.Currency.Digest, state.Reference.Digest, state.Reviews.Digest,
		state.HouseholdEntities.Digest, state.EstateInstruments.Digest, state.OwnershipEdges.Digest,
		state.Documents.Digest, state.Advisors.Digest, state.OtherAssets.Digest, state.InsurancePolicies.Digest,
		state.HouseholdMandate.Digest,
		state.ChangeProposals.Digest, state.DecisionRecords.Digest, state.ExceptionStates.Digest,
		state.MonthlyCloses.Digest,
		state.DataSources.Digest, state.SyncCoverages.Digest, state.SourceRecords.Digest)
	return hex.EncodeToString(overall.Sum(nil))
}

func populateB0387DEParityHousehold(t *testing.T, ctx context.Context, h *planning.Household) (emptyState, populated planning.HouseholdState) {
	t.Helper()
	const wantEmptyB0387DEDigest = "3b29b72e3e9d18ba7cc5be588f2d02664d17fa9ff6efdd5520abcebd1cdf658e"
	const wantEmpty35DomainDigest = "4b70a74c06e6f41f43d16dfbcab0c09eb6bdde42937ca397cba186066119a8af"

	var err error
	emptyState, err = h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emptyState.Digest != wantEmpty35DomainDigest {
		t.Fatalf("empty StateSummary.Digest = %s, want 35-domain %s", emptyState.Digest, wantEmpty35DomainDigest)
	}
	if wantRef := a3StandingAuthOverallDigest(emptyState); emptyState.Digest != wantRef {
		t.Fatalf("empty StateSummary.Digest = %s, want ref %s", emptyState.Digest, wantRef)
	}
	if gotPreC10 := b0387deOverallDigest(emptyState); gotPreC10 != wantEmptyB0387DEDigest {
		t.Fatalf("pre-C10 empty digest = %s, want b0387de %s", gotPreC10, wantEmptyB0387DEDigest)
	}

	// Populate multiple base and post-base optional domains deterministically.
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "chk-1",
		Destination: "checking-1",
		Date:        "2026-05-15",
		Amount:      planning.USDFromCents(-10000),
		Payee:       "Corner Market",
		Category:    "groceries",
	}); err != nil {
		t.Fatalf("SaveManualPosting: %v", err)
	}
	openingCash := planning.USDFromCents(100000)
	bankClose := planning.USDFromCents(90000)
	if _, err := h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{
		Destination: "checking-1",
		Date:        "2026-05-31",
		Opening:     &planning.DatedCash{Date: "2026-05-01", Amount: openingCash},
		BankClose:   &bankClose,
	}); err != nil {
		t.Fatalf("FinishBankReconciliation: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(90000), ""); err != nil {
		t.Fatalf("ReconcileMonth: %v", err)
	}
	plan := planning.Plan{
		Age: new(40.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 30,
		DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.02),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(2500000)},
	}
	if _, err := h.CreateScenario(ctx, "base", plan); err != nil {
		t.Fatalf("CreateScenario: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: planning.InvestmentAccount{
		ID: "broker", Name: "Brokerage", Kind: "brokerage", Owners: []string{"Juniper"}, Institution: "Example",
		AsOf: "2026-05-31", Balance: planning.KnownBalance(planning.USDFromCents(250000)),
		Holdings: []planning.InvestmentHolding{{Name: "Cash", AssetClass: "cash", Value: planning.USDFromCents(250000)}},
	}}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	price, err := planning.ParseUnitPrice("50.25")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
		Symbol: "VTI", Price: price, AsOf: time.Date(2026, 5, 31, 16, 0, 0, 0, time.UTC), Source: "synthetic",
	}}); err != nil {
		t.Fatalf("SaveQuotes: %v", err)
	}
	if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
		t.Fatalf("SetReportingCurrency: %v", err)
	}
	if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-05-01",
		Payload: planning.HouseholdMandate{
			CashReserveFloor:    planning.USDFromCents(25_000_00),
			CashReserveTarget:   planning.USDFromCents(40_000_00),
			MonthlyInvestTarget: planning.USDFromCents(2_500_00),
			AllocationTargets: []planning.MandateAllocationTarget{
				{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
				{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
			},
			MaxSingleStockBps:           1000,
			MinUmbrellaCoverageRatioBps: 10000,
			TaxPriorityOrder:            []string{planning.TaxPriorityEmergencyCash},
			AlertMaterialityUSD:         planning.USDFromCents(500_00),
			FamilyPriorities:            []string{},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}
	midState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
		EffectiveAt: "2026-05-15",
		Payload: planning.DecisionRecord{
			ID:             "dec-parity-1",
			Title:          "Hold reserve",
			Status:         planning.DecisionStatusProposed,
			Category:       planning.DecisionCategoryCashReserve,
			SnapshotDigest: midState.Digest,
			Summary:        "Maintain reserve",
			Rationale:      "Policy aligned",
			ApprovedBy:     []string{},
			Alternatives:   []planning.DecisionAlternative{},
		},
	}); err != nil {
		t.Fatalf("SaveDecisionRecord: %v", err)
	}
	if _, err := h.CloseMonth(ctx, planning.CloseMonthRequest{Month: "2026-05", AsOf: "2026-06-01"}); err != nil {
		t.Fatalf("CloseMonth: %v", err)
	}
	if _, err := h.SaveDataSource(ctx, planning.SaveDataSourceRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.DataSource{
			ID:               "agg-checking",
			Name:             "Checking Aggregator",
			Kind:             planning.DataSourceKindAggregator,
			ProviderLabel:    "simplefin",
			SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
			ValuationPolicy:  planning.ValuationPolicyObserved,
			Bindings: []planning.AccountSourceBinding{{
				TargetRef:         "bank:checking-1",
				ExternalAccountID: "ext-chk-1",
				BankAccountKind:   planning.BankAccountKindDeposit,
				BankID:            "BANK-1",
				SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
				DomainAuthority:   map[planning.DataSourceDomain]int{planning.DataSourceDomainTransactions: 20},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveDataSource: %v", err)
	}

	populated, err = h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if wantRef := a3StandingAuthOverallDigest(populated); populated.Digest != wantRef {
		t.Fatalf("populated StateSummary.Digest = %s, want 35-domain ref %s", populated.Digest, wantRef)
	}
	if populated.Digest == emptyState.Digest {
		t.Fatalf("populated digest did not advance from empty digest")
	}
	return emptyState, populated
}

func TestHouseholdStateOverallDigestParityWithB0387DE(t *testing.T) {
	// Verify HouseholdState has exactly 35 DomainState fields matching our descriptor coverage.
	stateType := reflect.TypeFor[planning.HouseholdState]()
	domainFieldCount := 0
	for i := 0; i < stateType.NumField(); i++ {
		if stateType.Field(i).Type == reflect.TypeFor[planning.DomainState]() {
			domainFieldCount++
		}
	}
	if domainFieldCount != 35 {
		t.Fatalf("HouseholdState DomainState field count = %d, want 35", domainFieldCount)
	}

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "b0387de-parity.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			_, populated := populateB0387DEParityHousehold(t, ctx, h)
			if populated.Budget.Count == 0 ||
				populated.Bank.Count == 0 ||
				populated.Scenarios.Count == 0 ||
				len(populated.ScenarioRevisions) != 1 ||
				populated.Accounts.Count == 0 ||
				len(populated.AccountRevisions) != 1 ||
				populated.Quotes.Count != 1 ||
				populated.Currency.Count != 1 ||
				populated.HouseholdMandate.Count != 1 ||
				populated.DecisionRecords.Count != 1 ||
				populated.MonthlyCloses.Count != 1 ||
				populated.DataSources.Count != 1 {
				t.Fatalf("unexpected populated domain counts on %s: %+v", backend, populated)
			}
		})
	}

	t.Run("cross_backend_parity", func(t *testing.T) {
		requireSQLite(t)
		ctx := t.Context()

		memH, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer memH.Close()

		sqliteH, err := planning.Open(ctx, filepath.Join(t.TempDir(), "b0387de-cross-parity.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer sqliteH.Close()

		memEmpty, memPopulated := populateB0387DEParityHousehold(t, ctx, memH)
		sqliteEmpty, sqlitePopulated := populateB0387DEParityHousehold(t, ctx, sqliteH)

		if !reflect.DeepEqual(memEmpty, sqliteEmpty) {
			t.Fatalf("empty memory vs sqlite StateSummary mismatch:\nmemory: %+v\nsqlite: %+v", memEmpty, sqliteEmpty)
		}
		if sqlitePopulated.Budget.Count != memPopulated.Budget.Count ||
			sqlitePopulated.Bank.Count != memPopulated.Bank.Count ||
			sqlitePopulated.Scenarios.Count != memPopulated.Scenarios.Count ||
			sqlitePopulated.Accounts.Count != memPopulated.Accounts.Count ||
			sqlitePopulated.Quotes.Count != memPopulated.Quotes.Count ||
			sqlitePopulated.Currency.Count != memPopulated.Currency.Count ||
			sqlitePopulated.HouseholdMandate.Count != memPopulated.HouseholdMandate.Count ||
			sqlitePopulated.DecisionRecords.Count != memPopulated.DecisionRecords.Count ||
			sqlitePopulated.MonthlyCloses.Count != memPopulated.MonthlyCloses.Count ||
			sqlitePopulated.DataSources.Count != memPopulated.DataSources.Count {
			t.Fatalf("memory vs sqlite populated counts diverged:\nmemory: %+v\nsqlite: %+v", memPopulated, sqlitePopulated)
		}
	})
}
