package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/examples"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/household/postgres"
	"github.com/KameronKales/planfi-cli/household/storetest"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

// Only the database created by this test is removed. The supplied database
// is used solely as the administrative connection for CREATE/DROP DATABASE.
func disposablePostgres(t *testing.T) string {
	t.Helper()
	target := os.Getenv("PLANFI_TEST_POSTGRES")
	if target == "" {
		t.Skip("set PLANFI_TEST_POSTGRES to run against a disposable PostgreSQL server")
	}
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal("invalid test PostgreSQL URL")
	}
	admin, err := sql.Open("postgres", target)
	if err != nil {
		t.Fatal("invalid test PostgreSQL connection")
	}
	t.Cleanup(func() { admin.Close() })
	var suffix [10]byte
	rand.Read(suffix[:])
	name := "planfi_contract_" + hex.EncodeToString(suffix[:])
	if _, err := admin.ExecContext(t.Context(), "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP DATABASE " + name); err != nil {
			t.Error(err)
		}
	})
	u.Path = "/" + name
	return u.String()
}
func TestPostgresStoreContract(t *testing.T) {
	db, err := postgres.Open(t.Context(), disposablePostgres(t))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	storetest.Run(t, db)
}

type borrowed struct{ household.Store }

func (b borrowed) Close() error { return nil }

func TestHouseholdBackends(t *testing.T) {
	var savedBacktestBaseline map[string]planning.SavedBacktestResult
	var billVarianceBaseline *planning.BillVarianceReport
	var stateSummaryBaseline *planning.HouseholdState
	for _, backend := range []string{"sqlite", "memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			c := isolatedCLI(t)
			target := os.Getenv("PLANFI_DB")
			ctx := t.Context()
			var h *planning.Household
			var err error
			switch backend {
			case "postgres":
				target = disposablePostgres(t)
			case "memory":
				store := memory.New()
				defer store.Close()
				var suffix [6]byte
				rand.Read(suffix[:])
				scheme := "test" + hex.EncodeToString(suffix[:])
				target = scheme + "://example"
				if err := planning.RegisterStore(scheme, func(context.Context, string) (household.Store, error) { return borrowed{store}, nil }); err != nil {
					t.Fatal(err)
				}
				h, err = planning.WithStore(borrowed{store})
			}
			t.Setenv("PLANFI_DB", target)
			if h == nil {
				h, err = planning.Open(ctx, target)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			if _, err := h.SetOpeningCash(ctx, "2024-02-01", planning.USDFromCents(100005), ""); err != nil {
				t.Fatal(err)
			}
			entry := planning.Entry{ID: "pay", Name: "Pay", Kind: planning.Income, Frequency: planning.Once, StartDate: "2024-02-29", Amount: planning.USDFromCents(10002)}
			rev, err := h.SaveEntry(ctx, entry, "")
			if err != nil || rev == "" {
				t.Fatal(rev, err)
			}
			if _, err := h.SaveEntry(ctx, entry, "stale"); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal("stale write", err)
			}
			created, err := h.CreateScenario(ctx, "base", testPlan())
			if err != nil {
				t.Fatal(err)
			}
			selection, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{Revision: created.Revision, Scenario: "base", Action: planning.LinkBudgetCash, Month: "2024-02"})
			evidence, known := selection.Observation.Value()
			if err != nil || !known || !selection.Linked || evidence.Kind != "projected" || evidence.AsOf != "2024-02-29" || evidence.Amount.Cents() != 110007 {
				t.Fatal(selection, err)
			}
			rows, err := h.Forecast(ctx, "base", 1)
			if err != nil || rows[0].Cash.Cents() != 110007 {
				t.Fatal(rows, err)
			}
			review, err := h.Review(ctx, "base", "2024-02-29")
			if err != nil || review.Cash.Cents() != 110007 {
				t.Fatal(review, err)
			}
			// A transfer touches the scenario, the Budget ledger and its audit trail.
			args := []string{"invest", "transfer", "-plan", "base", "-id", "move-7", "-on", "2024-02-02", "-from", "budget", "-to", "brokerage", "-amount", "0.07"}
			c.must("", args...)
			c.must("", args...)
			moved, err := h.Forecast(ctx, "base", 1)
			if err != nil || moved[0].Cash.Cents() != 110000 {
				t.Fatal(moved, err)
			}
			c.must("", "invest", "quote", "-as-of", "2024-02-01", "EXAMPLE", "12.34")
			saved := operationResult(t, c, "", "review", "-plan", "base", "-as-of", "2024-02-29", "-save")
			overview := operationResult(t, c, `{"month":"2024-02"}`, "ops", "budget-month")
			history := operationResult(t, c, `{"month":"2024-02","after_sequence":0}`, "budget", "forecast-history", "-")
			if field[int64](t, history, "next_sequence") != 3 {
				t.Fatal(string(history))
			}
			prices := operationResult(t, c, "", "data", "quotes")
			ledger := operationResult(t, c, "", "invest", "transfer", "-plan", "base", "-list")
			operationResult(t, c, `{"grant":{"id":"copy-rsu","kind":"rsu","symbol":"ACME","owner":"Juniper","grantDate":"2025-02-15","totalShares":100,"vestingSchedule":[{"id":"t1","vestDate":"2026-02-15","shares":100}]}}`, "ops", "save-equity-grant")
			savedGrants := operationResult(t, c, `{"includeArchived":true}`, "ops", "list-equity-grants")
			operationResult(t, c, `{"property":{"id":"copy-home","name":"Copy Residence","kind":"primary_residence","owner":"Juniper","purchaseDate":"2019-06-01","purchasePrice":{"currency":"USD","amount":"400000.00"},"closingCosts":{"currency":"USD","amount":"10000.00"},"primaryResidenceStartDate":"2019-06-01","primaryResidenceEndDate":"2026-07-15"}}`, "ops", "save-real-estate-property")
			savedProperties := operationResult(t, c, `{"includeArchived":true}`, "ops", "list-real-estate-properties")
			operationResult(t, c, `{"account":{"id":"copy-hsa","name":"Copy HSA","owners":["Juniper"],"institution":"Example HSA","kind":"hsa","openedOn":"2020-01-01","asOf":"2026-01-01","balance":{"status":"known","value":{"currency":"USD","amount":"10000.00"}}}}`, "ops", "save-investment-account")
			operationResult(t, c, `{"receipt":{"id":"copy-rx-1","hsaAccountId":"copy-hsa","serviceDate":"2021-02-01","provider":"Copy Clinic","amount":{"currency":"USD","amount":"450.00"},"reimbursedAmount":{"currency":"USD","amount":"50.00"},"reimbursedOn":"2021-03-01"}}`, "ops", "save-hsa-receipt")
			savedHSAReceipts := operationResult(t, c, `{"includeArchived":true}`, "ops", "list-hsa-receipts")
			stateSummary := operationResult(t, c, `{}`, "ops", "household-state")
			goStateSummary, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var cliStateSummary planning.HouseholdState
			if err := json.Unmarshal(stateSummary, &cliStateSummary); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(goStateSummary, cliStateSummary) {
				t.Fatalf("backend %s Go vs CLI StateSummary mismatch:\ngo:  %+v\ncli: %+v", backend, goStateSummary, cliStateSummary)
			}
			// Compare all deterministic StateSummary domains and metadata across sqlite, memory, and postgres.
			// (SetOpeningCash/SaveEntry generate random budget revisions and review -save stamps wall-clock capturedAt,
			// so Budget.Digest, Reviews.Digest, and overall Digest are compared in full via TestStateSummaryCanonicalCrossBackendAndCopy.)
			if stateSummaryBaseline == nil {
				copied := goStateSummary
				stateSummaryBaseline = &copied
			} else {
				want, got := *stateSummaryBaseline, goStateSummary
				if got.Budget.Count != want.Budget.Count ||
					got.BudgetCursor != want.BudgetCursor ||
					got.Bank != want.Bank ||
					got.Envelopes != want.Envelopes ||
					got.Loans != want.Loans ||
					got.Scenarios != want.Scenarios ||
					!reflect.DeepEqual(got.ScenarioRevisions, want.ScenarioRevisions) ||
					got.Accounts != want.Accounts ||
					!reflect.DeepEqual(got.AccountRevisions, want.AccountRevisions) ||
					got.Quotes != want.Quotes ||
					!reflect.DeepEqual(got.LatestQuoteAsOf, want.LatestQuoteAsOf) ||
					got.Currency != want.Currency ||
					got.ReportingCurrency != want.ReportingCurrency ||
					got.Reference != want.Reference ||
					got.Reviews.Count != want.Reviews.Count ||
					got.HouseholdEntities != want.HouseholdEntities ||
					got.EstateInstruments != want.EstateInstruments ||
					got.OwnershipEdges != want.OwnershipEdges ||
					got.Documents != want.Documents ||
					got.Advisors != want.Advisors ||
					got.OtherAssets != want.OtherAssets {
					t.Fatalf("StateSummary backend %s diverged from baseline:\ngot:  %+v\nwant: %+v", backend, got, want)
				}
			}
			check := func(c cliTest) {
				t.Helper()
				for _, pair := range [][2]json.RawMessage{
					{prices, operationResult(t, c, "", "data", "quotes")},
					{ledger, operationResult(t, c, "", "invest", "transfer", "-plan", "base", "-list")},
					{saved, operationResult(t, c, "", "review", "-plan", "base", "-replay", "2024-02-29")},
					{overview, operationResult(t, c, `{"month":"2024-02"}`, "ops", "budget-month")},
					{history, operationResult(t, c, `{"month":"2024-02","after_sequence":0}`, "budget", "forecast-history", "-")},
					{stateSummary, operationResult(t, c, `{}`, "ops", "household-state")},
					{savedGrants, operationResult(t, c, `{"includeArchived":true}`, "ops", "list-equity-grants")},
					{savedProperties, operationResult(t, c, `{"includeArchived":true}`, "ops", "list-real-estate-properties")},
					{savedHSAReceipts, operationResult(t, c, `{"includeArchived":true}`, "ops", "list-hsa-receipts")},
				} {
					var want, got any
					if json.Unmarshal(pair[0], &want) != nil || json.Unmarshal(pair[1], &got) != nil || !reflect.DeepEqual(want, got) {
						t.Fatal("household changed during copy or replay")
					}
				}
			}
			check(c)
			if strings.Contains(c.must("", "data", "list"), "sslmode=") {
				t.Fatal("connection string leaked")
			}
			dest := filepath.Join(c.dir, "copy.sqlite")
			c.must("", "data", "copy", dest)
			if _, err := c.call("", "data", "copy", dest); err == nil {
				t.Fatal("replaced populated destination")
			}
			snap := filepath.Join(c.dir, "backup.sqlite")
			c.must("", "data", "backup", snap)
			c.must("", "data", "verify")
			for _, path := range []string{dest, snap} {
				t.Setenv("PLANFI_DB", path)
				check(c)
				copiedH, err := planning.Open(ctx, path)
				if err != nil {
					t.Fatal(err)
				}
				copiedState, err := copiedH.StateSummary(ctx)
				copiedH.Close()
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(goStateSummary, copiedState) {
					t.Fatalf("backend %s StateSummary diverged after copy/backup to %s:\nbefore: %+v\nafter:  %+v", backend, path, goStateSummary, copiedState)
				}
			}
			if backend == "postgres" {
				fresh := disposablePostgres(t)
				t.Setenv("PLANFI_DEST_DB", fresh)
				c.must("", "data", "copy")
				t.Setenv("PLANFI_DB", fresh)
				check(c)
				copiedH, err := planning.Open(ctx, fresh)
				if err != nil {
					t.Fatal(err)
				}
				copiedState, err := copiedH.StateSummary(ctx)
				copiedH.Close()
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(goStateSummary, copiedState) {
					t.Fatalf("postgres->postgres copy StateSummary diverged:\nbefore: %+v\nafter:  %+v", goStateSummary, copiedState)
				}
			}
			t.Setenv("PLANFI_DB", target)
			checkTypedHouseholdEdits(t, c, h, rev)
			checkRMDScheduleBackendParity(t, c, h)
			checkManualPostingAndBillOverrideParity(t, c, h)
			checkArchiveImmutabilityAndListLoansParity(t, c, h)
			checkHSAStrategyBackendParity(t, c, h)
			checkHSAReceiptBackendParity(t, c, h)
			checkSavedSpendingPathsBackendParity(t, c, h)
			gotSavedBacktest := checkSavedBacktestBackendParity(t, c, h)
			if savedBacktestBaseline == nil {
				savedBacktestBaseline = gotSavedBacktest
			} else if !reflect.DeepEqual(gotSavedBacktest, savedBacktestBaseline) {
				t.Fatalf("saved-backtest backend %s diverged from baseline:\ngot=%+v\nwant=%+v", backend, gotSavedBacktest, savedBacktestBaseline)
			}
			checkEquityGrantBackendParity(t, c, h)
			checkRealEstatePropertyBackendParity(t, c, h)
			checkCompareRothConversionsBackendParity(t, c, h)
			checkCompare529FundingBackendParity(t, c, h)
			checkCompareDebtVsInvestBackendParity(t, c, h)
			checkDebtPayoffAndMortgageRefinanceBackendParity(t, c, h)
			checkHouseholdChangesBackendParity(t, c, h)
			gotBillVariance := checkBillVarianceBackendParity(t, c, h)
			if billVarianceBaseline == nil {
				billVarianceBaseline = &gotBillVariance
			} else if !reflect.DeepEqual(gotBillVariance, *billVarianceBaseline) {
				t.Fatalf("bill-variance backend %s diverged from baseline:\ngot=%+v\nwant=%+v", backend, gotBillVariance, *billVarianceBaseline)
			}
			checkHouseholdVerifyBackendParity(t, c, h, backend, target)

		})
	}
}

func TestPostgresHouseholdIsolation(t *testing.T) {
	root, err := url.Parse(disposablePostgres(t))
	if err != nil {
		t.Fatal(err)
	}
	open := func(scope string) *planning.Household {
		t.Helper()
		q := root.Query()
		q.Set("household", scope)
		root.RawQuery = q.Encode()
		h, err := planning.Open(t.Context(), root.String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close() })
		return h
	}
	a, b := open("a"), open("ab")
	if _, err := a.SetOpeningCash(t.Context(), "2024-01-01", planning.USDFromCents(12345), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateScenario(t.Context(), "base", testPlan()); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Forecast(t.Context(), "base", 1); !errors.Is(err, planning.ErrScenarioNotFound) {
		t.Fatal(err)
	}
	m, err := b.MonthlyBudget(t.Context(), "2024-01")
	if _, known := m.Closing.Value(); err != nil || known {
		t.Fatal(m, err)
	}
	if _, err := b.SetOpeningCash(t.Context(), "2024-01-01", planning.USDFromCents(0), ""); err != nil {
		t.Fatal(err)
	}
	again, err := a.MonthlyBudget(t.Context(), "2024-01")
	if v, k := again.Closing.Value(); err != nil || !k || v.Cents() != 12345 {
		t.Fatal(again, err)
	}
}

func registerTestMemoryTarget(t *testing.T) (string, household.Store) {
	t.Helper()
	store := memory.New()
	t.Cleanup(func() { store.Close() })
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatal(err)
	}
	scheme := "test" + hex.EncodeToString(suffix[:])
	if err := planning.RegisterStore(scheme, func(context.Context, string) (household.Store, error) {
		return borrowed{store}, nil
	}); err != nil {
		t.Fatal(err)
	}
	return scheme + "://example", store
}

func TestWithoutSQLite(t *testing.T) {
	for _, target := range []string{"memory", "postgres"} {
		t.Run(target, func(t *testing.T) {
			ctx := t.Context()
			c := isolatedCLI(t)
			var srcTarget, dstFileTarget, dstStreamTarget string
			var h *planning.Household
			var err error
			if target == "postgres" {
				srcTarget = disposablePostgres(t)
				dstFileTarget = disposablePostgres(t)
				dstStreamTarget = disposablePostgres(t)
				h, err = planning.Open(ctx, srcTarget)
			} else {
				var store household.Store
				srcTarget, store = registerTestMemoryTarget(t)
				dstFileTarget, _ = registerTestMemoryTarget(t)
				dstStreamTarget, _ = registerTestMemoryTarget(t)
				h, err = planning.WithStore(borrowed{store})
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			t.Setenv("PLANFI_DB", srcTarget)
			if _, err := h.SetOpeningCash(ctx, "2024-02-01", planning.USDFromCents(10007), ""); err != nil {
				t.Fatal(err)
			}
			if _, err := h.CreateScenario(ctx, "independent", testPlan()); err != nil {
				t.Fatal(err)
			}
			wantForecast, err := h.Forecast(ctx, "independent", 1)
			if err != nil {
				t.Fatal(err)
			}
			srcVerify, err := storage.VerifyStore(ctx, srcTarget)
			if err != nil {
				t.Fatal(err)
			}

			// File export/import with 0600 private permissions and no-overwrite check.
			snapPath := filepath.Join(c.dir, "nosqlite-snapshot.json")
			expRaw := c.must("", "data", "export", snapPath)
			var expReceipt storage.SnapshotReceipt
			if err := json.Unmarshal([]byte(expRaw), &expReceipt); err != nil {
				t.Fatal(err)
			}
			if expReceipt.Format != storage.SnapshotFormat || expReceipt.SHA256 == "" || !reflect.DeepEqual(expReceipt.Records, srcVerify.Records) {
				t.Fatalf("unexpected export receipt: %+v vs verify %+v", expReceipt, srcVerify)
			}
			info, err := os.Stat(snapPath)
			if err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
				t.Fatalf("snapshot mode = %o, want 0600", info.Mode().Perm())
			}
			if _, err := c.call("", "data", "export", snapPath); err == nil {
				t.Fatal("overwrote existing snapshot file")
			}

			t.Setenv("PLANFI_DB", dstFileTarget)
			impRaw := c.must("", "data", "import", snapPath)
			var impReceipt storage.SnapshotReceipt
			if err := json.Unmarshal([]byte(impRaw), &impReceipt); err != nil {
				t.Fatal(err)
			}
			if impReceipt.SHA256 != expReceipt.SHA256 || !reflect.DeepEqual(impReceipt.Records, srcVerify.Records) {
				t.Fatalf("import receipt mismatch: %+v vs %+v", impReceipt, srcVerify)
			}
			dstVerify, err := storage.VerifyStore(ctx, dstFileTarget)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(dstVerify.Records, srcVerify.Records) {
				t.Fatalf("VerifyStore mismatch after nosqlite import: got=%+v want=%+v", dstVerify.Records, srcVerify.Records)
			}
			// Re-importing into non-empty target fails atomically with zero mutation.
			if _, err := c.call("", "data", "import", snapPath); err == nil {
				t.Fatal("imported into non-empty target")
			}
			reopened, err := planning.Open(ctx, dstFileTarget)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			gotForecast, err := reopened.Forecast(ctx, "independent", 1)
			if err != nil || !reflect.DeepEqual(gotForecast, wantForecast) {
				t.Fatalf("forecast mismatch after nosqlite import: got=%+v want=%+v err=%v", gotForecast, wantForecast, err)
			}

			// Streaming stdout/stdin export/import without touching SQLite.
			t.Setenv("PLANFI_DB", srcTarget)
			streamed := c.must("", "data", "export", "-")
			t.Setenv("PLANFI_DB", dstStreamTarget)
			c.must(streamed, "data", "import", "-")
			streamVerify, err := storage.VerifyStore(ctx, dstStreamTarget)
			if err != nil || !reflect.DeepEqual(streamVerify.Records, srcVerify.Records) {
				t.Fatalf("stream VerifyStore mismatch: got=%+v want=%+v err=%v", streamVerify.Records, srcVerify.Records, err)
			}

			// Corrupted checksum fails cleanly with zero mutation.
			emptyTarget, _ := registerTestMemoryTarget(t)
			t.Setenv("PLANFI_DB", emptyTarget)
			corrupted := strings.Replace(streamed, "independent", "corrupted00", 1)
			if _, err := c.call(corrupted, "data", "import", "-"); err == nil {
				t.Fatal("accepted corrupted snapshot stream")
			}
			emptyVerify, err := storage.VerifyStore(ctx, emptyTarget)
			if err != nil {
				t.Fatal(err)
			}
			for col, count := range emptyVerify.Records {
				if count != 0 {
					t.Fatalf("corrupted import mutated %s (%d records)", col, count)
				}
			}
		})
	}
}

type interruptedCopy struct {
	borrowed
	fail bool
}

func (s *interruptedCopy) Update(ctx context.Context, fn func(household.Writer) error) error {
	return s.Store.Update(ctx, func(w household.Writer) error {
		if s.fail {
			return fn(&limitedWriter{Writer: w, remaining: 130})
		}
		return fn(w)
	})
}

type limitedWriter struct {
	household.Writer
	remaining int
}

func (w *limitedWriter) Put(k household.Key, v []byte) error {
	if w.remaining == 0 {
		return errors.New("simulated storage failure")
	}
	w.remaining--
	return w.Writer.Put(k, v)
}

func TestCopyRollbackAcrossPages(t *testing.T) {
	c := isolatedCLI(t)
	prices := map[string]int{}
	for i := 0; i < 200; i++ {
		prices[fmt.Sprintf("S%03d", i)] = i + 1
	}
	raw, err := json.Marshal(prices)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(c.dir, "prices.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	c.must("", "data", "migrate", "-prices", path)
	store := memory.New()
	defer store.Close()
	dest := &interruptedCopy{borrowed: borrowed{store}, fail: true}
	var suffix [6]byte
	rand.Read(suffix[:])
	scheme := "paged" + hex.EncodeToString(suffix[:])
	if err := planning.RegisterStore(scheme, func(context.Context, string) (household.Store, error) { return dest, nil }); err != nil {
		t.Fatal(err)
	}
	target := scheme + "://household"
	if _, err := c.call("", "data", "copy", target); err == nil || !strings.Contains(err.Error(), "simulated storage failure") {
		t.Fatal("expected destination failure", err)
	}
	dest.fail = false
	c.must("", "data", "copy", target)
	t.Setenv("PLANFI_DB", target)
	verified := operationResult(t, c, "", "data", "verify")
	if got := field[map[string]int](t, verified, "records")["quote"]; got != len(prices) {
		t.Fatalf("copied %d of %d quotes", got, len(prices))
	}
}

// Exercise the entire scenario lifecycle against each supported store, including a contested write.
func TestScenarioLifecycleBackends(t *testing.T) {
	for _, backend := range []string{"sqlite", "memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "household.sqlite"))
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			empty, err := h.ListScenarios(ctx, false)
			if err != nil || empty == nil || len(empty) != 0 {
				t.Fatal(empty, err)
			}
			created, err := h.CreateScenario(ctx, "baseline", testPlan())
			if err != nil {
				t.Fatal(err)
			}
			cashRev, err := h.SetOpeningCash(ctx, "2024-02-01", planning.USDFromCents(98765), "")
			if err != nil {
				t.Fatal(err)
			}
			_, err = h.UseBudgetCash(ctx, planning.BudgetCashRequest{Revision: created.Revision, Scenario: "baseline", Action: planning.LinkBudgetCash, Month: "opening"})
			if err != nil {
				t.Fatal(err)
			}
			base, err := h.GetScenario(ctx, "baseline")
			if err != nil || base.Revision != "2" || base.BudgetCashSource != "opening" || base.Plan.Cash.InitialValue.Cents() != 90000 {
				t.Fatal(base, err)
			}
			effective, err := h.ExtractScenario(ctx, "baseline")
			if err != nil || effective.Cash.InitialValue.Cents() != 98765 || effective.Cash.BudgetObservation == nil {
				t.Fatal(effective.Cash, err)
			}
			fork, err := h.ForkScenario(ctx, "baseline", "alternative", base.Revision)
			if err != nil || fork.Revision != "1" || fork.BudgetCashSource != "" {
				t.Fatal(fork, err)
			}
			if _, err = h.SetOpeningCash(ctx, "2024-02-01", planning.USDFromCents(100000), cashRev); err != nil {
				t.Fatal(err)
			}
			alternative, err := h.GetScenario(ctx, "alternative")
			if err != nil || alternative.Plan.Cash.InitialValue.Cents() != 98765 || alternative.Plan.Cash.BudgetObservation == nil {
				t.Fatal(alternative, err)
			}
			if _, err = h.EditScenario(ctx, "alternative", "1", "cash.initialValue", float64(1)); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatal(err)
			}
			// Exactly one contender commits, independent of changes to the source household.
			outcomes := make(chan error, 2)
			for range 2 {
				go func() {
					_, err := h.EditScenario(ctx, "alternative", "1", "cash.initialValue", planning.USDFromCents(150007))
					outcomes <- err
				}()
			}
			first, second := <-outcomes, <-outcomes
			if !(first == nil && errors.Is(second, planning.ErrRevisionConflict) || second == nil && errors.Is(first, planning.ErrRevisionConflict)) {
				t.Fatal(first, second)
			}
			current, err := h.GetScenario(ctx, "alternative")
			if err != nil || current.Revision != "2" || current.Plan.Cash.BudgetObservation != nil || current.Plan.Cash.InitialValue.Cents() != 150007 {
				t.Fatal(current, err)
			}
			comparison, err := h.CompareScenarios(ctx, "baseline", "alternative", 1)
			if err != nil || comparison.Difference.ClosingNetWorth.Cents() != 50007 {
				t.Fatal(comparison, err)
			}
			if _, err = h.ArchiveScenario(ctx, "alternative", "1"); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal(err)
			}
			archived, err := h.ArchiveScenario(ctx, "alternative", "2")
			if err != nil || !archived.Archived || archived.Revision != "3" {
				t.Fatal(archived, err)
			}
			active, err := h.ListScenarios(ctx, false)
			if err != nil || len(active) != 1 || active[0].Scenario != "baseline" || active[0].Revision != "2" {
				t.Fatal(active, err)
			}
			all, err := h.ListScenarios(ctx, true)
			if err != nil || len(all) != 2 || all[0] != archived {
				t.Fatal(all, err)
			}
			record, err := h.GetScenario(ctx, "alternative")
			if err != nil || record.ScenarioInfo != archived || record.Plan.Cash.InitialValue.Cents() != 150007 {
				t.Fatal(record, err)
			}
			if _, err = h.Forecast(ctx, "alternative", 1); !errors.Is(err, planning.ErrScenarioNotFound) {
				t.Fatal(err)
			}
			if _, err = h.EditScenario(ctx, "alternative", "3", "years", 2); !errors.Is(err, planning.ErrScenarioNotFound) {
				t.Fatal(err)
			}
			if _, err = h.ForkScenario(ctx, "baseline", "alternative", "2"); !errors.Is(err, planning.ErrScenarioExists) {
				t.Fatal(err)
			}
		})
	}
}

func TestStatementMatchesAndFundsInvestAcrossStores(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "bank.sqlite"))
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			raw, err := os.ReadFile("../../examples/bank-statement.json")
			if err != nil {
				t.Fatal(err)
			}
			var q planning.BankStatementRequest
			if err = json.Unmarshal(raw, &q); err != nil {
				t.Fatal(err)
			}
			if _, err = h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(100000), ""); err != nil {
				t.Fatal(err)
			}
			bill := planning.Entry{ID: "bill", Name: "Fixture debit", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2024-01-16", Amount: planning.USDFromCents(7550)}
			if _, err = h.SaveEntry(ctx, bill, ""); err != nil {
				t.Fatal(err)
			}
			preview, err := h.PreviewBankStatement(ctx, q)
			if err != nil || !preview.Ready || preview.Rows[1].Schedule != "bill" {
				t.Fatal(preview, err)
			}
			month := func(want string) {
				m, err := h.MonthlyBudget(ctx, "2024-01")
				if err != nil {
					t.Fatal(err)
				}
				v, ok := m.Closing.Value()
				if !ok || v.String() != want {
					t.Fatal(m)
				}
			}
			month("924.50")
			bill.ID = "bill-two"
			if _, err = h.SaveEntry(ctx, bill, ""); err != nil {
				t.Fatal(err)
			}
			preview, err = h.PreviewBankStatement(ctx, q)
			if err != nil || preview.Ready || len(preview.Rows[1].Candidates) != 2 {
				t.Fatal(preview, err)
			}
			if _, err = h.ImportBankStatement(ctx, q); err == nil {
				t.Fatal("unresolved match committed")
			}
			month("849.00")
			q.Matches = map[string]string{"JUN-02": "bill-two"}
			if _, err = h.ImportBankStatement(ctx, q); err != nil {
				t.Fatal(err)
			}
			month("1049.00") // Two distinct scheduled bills; exactly one was matched.
			report, err := h.ImportBankStatement(ctx, q)
			if err != nil || report.Rows[0].Status != "duplicate" || report.Rows[1].Status != "duplicate" {
				t.Fatal(report, err)
			}
			q.Matches = nil
			original := q
			q.Statement = strings.Replace(q.Statement, "200.00", "201.00", 1)
			report, err = h.PreviewBankStatement(ctx, q)
			if err != nil || report.Ready {
				t.Fatal(report, err)
			}
			if _, err = h.ImportBankStatement(ctx, q); err == nil {
				t.Fatal("changed amount accepted")
			}
			q = original
			q.Statement = strings.Replace(q.Statement, "-75.50", "-75.501", 1)
			if _, err = h.ImportBankStatement(ctx, q); err == nil {
				t.Fatal("sub-cent posting accepted")
			}
			month("1049.00")
			q = original
			q.Statement = strings.ReplaceAll(q.Statement, "FICT-1001", "FICT-1002")
			q.AccountID = "FICT-1002"
			q.Destination = "savings"
			q.Matches = map[string]string{"JUN-02": "separate"}
			if report, err = h.ImportBankStatement(ctx, q); err != nil || report.Rows[0].Status != "new" {
				t.Fatal(report, err)
			}
			month("1173.50")
			data, err := os.ReadFile("../../examples/plan.json")
			if err != nil {
				t.Fatal(err)
			}
			created, err := h.CreateScenarioDocument(ctx, "linked", data)
			if err != nil {
				t.Fatal(err)
			}
			_, err = h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "linked", Action: planning.LinkBudgetCash, Month: "2024-01", Revision: created.Revision})
			if err != nil {
				t.Fatal(err)
			}
			rows, err := h.Forecast(ctx, "linked", 1)
			if err != nil || rows[0].Cash.Cents() != 117350 {
				t.Fatal(rows, err)
			}
		})
	}
}

func checkTypedHouseholdEdits(t *testing.T, c cliTest, h *planning.Household, revision planning.Revision) {
	t.Helper()
	ctx := t.Context()
	failure := func(op, body, code, pointer string) {
		t.Helper()
		out, err := c.call(body, "--json", "ops", op)
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.APIVersion != 1 || e.Error == nil || e.Error.Code != code || e.Error.Pointer != pointer {
			t.Fatalf("%s: %s (%v)", op, out, err)
		}
	}
	failure("delete-entry", `{"id":"pay","revision":"stale"}`, "revision_conflict", "")
	records, err := h.BudgetRecords(ctx)
	if err != nil || len(records.Entries) != 1 || records.Entries[0].Revision != revision {
		t.Fatal(records, err)
	}
	if err := h.DeleteEntry(ctx, "pay", revision); err != nil {
		t.Fatal(err)
	}
	failure("delete-entry", `{"id":"pay","revision":"old"}`, "not_found", "")
	failure("reconcile-month", `{"month":"2024-13","actual":{"currency":"USD","amount":"0.00"}}`, "invalid_input", "/month")
	failure("reconcile-month", `{"month":"2024-02","actual":{"currency":"USD","amount":"0.005"}}`, "invalid_input", "/actual/amount")
	month, err := h.ReconcileMonth(ctx, "2024-02", planning.USDFromCents(1007), "")
	if err != nil || month.Reconciliation == nil || month.Reconciliation.Actual.Cents() != 1007 || month.Reconciliation.Revision == "" {
		t.Fatal(month, err)
	}
	original := month.Reconciliation
	failure("reconcile-month", `{"month":"2024-02","actual":{"currency":"USD","amount":"9.99"},"revision":"stale"}`, "revision_conflict", "")
	read := operationResult(t, c, `{"month":"2024-02"}`, "ops", "budget-month")
	saved := field[planning.BudgetReconciliation](t, read, "reconciliation")
	if saved != *original {
		t.Fatalf("stale write changed reconciliation: %+v", saved)
	}
	req := fmt.Sprintf(`{"month":"2024-02","actual":{"currency":"USD","amount":"0.00"},"revision":%q}`, original.Revision)
	correction := operationResult(t, c, req, "ops", "reconcile-month")
	confirmed := field[planning.BudgetReconciliation](t, correction, "reconciliation")
	if confirmed.Actual.Cents() != 0 || confirmed.OriginalProjection != original.OriginalProjection || confirmed.Variance.Cents() != -original.OriginalProjection.Cents() || confirmed.Revision == original.Revision {
		t.Fatal(confirmed)
	}
	rows, err := h.Forecast(ctx, "base", 1)
	if err != nil || rows[0].Cash.Cents() != 0 {
		t.Fatal(rows, err)
	}
	// Two editors correct the same confirmed close. Exactly one can commit.
	done := make(chan error, 2)
	for _, cents := range []int64{1007, 1234} {
		go func() {
			_, err := h.ReconcileMonth(ctx, "2024-02", planning.USDFromCents(cents), confirmed.Revision)
			done <- err
		}()
	}
	first, second := <-done, <-done
	if !((first == nil && errors.Is(second, planning.ErrRevisionConflict)) || (second == nil && errors.Is(first, planning.ErrRevisionConflict))) {
		t.Fatal("concurrent corrections", first, second)
	}

	prev := http.DefaultTransport
	http.DefaultTransport = offlineTransport{t}
	defer func() { http.DefaultTransport = prev }()
	plan := testPlan()
	plan.Stocks.IndividualHoldings = []planning.Holding{{Ticker: "DEMO", Shares: 2}}
	if _, err := h.CreateScenario(ctx, "quoted", plan); err != nil {
		t.Fatal(err)
	}
	const quote = `{"symbol":"demo","price":{"currency":"USD","amount":"42.125"},"asOf":"2024-02-29T15:00:00-05:00","source":"synthetic"}`
	batch := func(items ...string) string { return `{"items":[` + strings.Join(items, ",") + `]}` }
	savedJSON := operationResult(t, c, batch(quote), "ops", "save-quotes")
	prices, err := h.Quotes(ctx, []string{"demo"})
	if err != nil || len(prices) != 1 || prices[0].Symbol != "DEMO" || prices[0].Price.String() != "42.125" || prices[0].AsOf.Format(time.RFC3339) != "2024-02-29T20:00:00Z" || prices[0].Source != "synthetic" {
		t.Fatal(prices, err)
	}
	savedGo, err := h.SaveQuotes(ctx, prices)
	if err != nil || len(savedGo) != 1 || savedGo[0].Symbol != "DEMO" || savedGo[0].Price.String() != "42.125" {
		t.Fatal(savedGo, err)
	}
	demoListed := operationResult(t, c, `{"symbols":["demo"]}`, "ops", "list-quotes")
	if string(savedJSON) != string(demoListed) {
		t.Fatalf("save-quotes returned %s, list-quotes returned %s", savedJSON, demoListed)
	}
	before := operationResult(t, c, "{}", "ops", "list-quotes")
	newSymbol := strings.Replace(quote, "demo", "OTHER", 1)
	for _, tc := range []struct{ replace, with, path string }{
		{"42.125", "1e3", "/items/1/price/amount"}, {"42.125", "0", "/items/1/price/amount"}, {"2024-02-29", "2024-02-28", "/items/1/asOf"},
	} {
		failure("save-quotes", batch(newSymbol, strings.Replace(quote, tc.replace, tc.with, 1)), "invalid_input", tc.path)
		if after := operationResult(t, c, "{}", "ops", "list-quotes"); string(after) != string(before) {
			t.Fatal("failed batch changed stored quotes", string(after))
		}
	}
	rows, err = h.Forecast(ctx, "quoted", 1)
	// Opening cash $900 + unitemized stocks $1,200 + 2 shares at $42.125.
	if err != nil || rows[0].NetWorth.Cents() != 218425 {
		t.Fatal(rows, err)
	}
	out := operationResult(t, c, `{"scenario":"quoted","months":1}`, "ops", "saved-forecast")
	var wire []planning.MonthBalance
	if json.Unmarshal(out, &wire) != nil || len(wire) != 2 || wire[0].NetWorth != rows[0].NetWorth {
		t.Fatal(string(out))
	}
}

func checkRMDScheduleBackendParity(t *testing.T, c cliTest, h *planning.Household) {
	t.Helper()
	ctx := t.Context()

	bal := planning.USDFromCents(26501007)
	laterBal := planning.USDFromCents(29000000)
	qcdAmt := planning.USDFromCents(401007)
	rev1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "rmd-ira",
			Name:        "Backend Traditional IRA",
			Owners:      []string{"Juniper"},
			Institution: "Example Custodian",
			Kind:        "traditional-ira",
			AsOf:        "2025-12-31",
			Balance:     planning.KnownBalance(bal),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Revision: rev1.Revision,
		Account: planning.InvestmentAccount{
			ID:          "rmd-ira",
			Name:        "Backend Traditional IRA",
			Owners:      []string{"Juniper"},
			Institution: "Example Custodian",
			Kind:        "traditional-ira",
			AsOf:        "2026-06-30",
			Balance:     planning.KnownBalance(laterBal),
		},
	}); err != nil {
		t.Fatal(err)
	}

	rmdPlan := testPlan()
	id := "rmd-ira"
	owner := "Juniper"
	zero := planning.USDFromCents(0)
	rmdPlan.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusSingle,
		OtherOrdinaryIncome: zero,
		Accounts: []planning.HouseholdIRA{{
			ID:                        &id,
			OwnerID:                   &owner,
			BirthYear:                 1953,
			PriorDecemberBalance:      bal,
			AnnualReturn:              0,
			OpeningNondeductibleBasis: &zero,
		}},
		SeniorDeductions: &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1953-01-02"}},
		QualifiedCharitableDistributions: []planning.QualifiedCharitableDistribution{{
			ID:             "backend-qcd",
			SourceID:       "rmd-ira",
			OwnerID:        "Juniper",
			OwnerBirthDate: "1953-01-02",
			Date:           "2026-01-01",
			Recipient:      "Town Library Foundation",
			Amount:         qcdAmt,
			Qualification:  planning.HouseholdRMDQualifiedCharitableDistributionsQualificationKindDirectEligibleCharityNoOffset,
		}},
	}
	if _, err := h.CreateScenario(ctx, "rmd-qcd", rmdPlan); err != nil {
		t.Fatal(err)
	}

	wantInline, err := planning.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             1,
		Accounts: []planning.RMDScheduleAccount{{
			ID:                   "rmd-ira",
			Type:                 planning.RMDAccountTraditionalIRA,
			PriorDecemberBalance: &bal,
		}},
		QCDElections: []planning.RMDScheduleQCDElection{{
			AccountID:     "rmd-ira",
			Date:          "2026-01-01",
			Amount:        &qcdAmt,
			Qualification: planning.QCDQualificationDirectNoOffset,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	gotAccounts, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		AccountIDs:        []string{"rmd-ira"},
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             1,
		QCDElections: []planning.RMDScheduleQCDElection{{
			AccountID:     "rmd-ira",
			Date:          "2026-01-01",
			Amount:        &qcdAmt,
			Qualification: planning.QCDQualificationDirectNoOffset,
		}},
	})
	if err != nil || !reflect.DeepEqual(gotAccounts, wantInline) {
		t.Fatalf("backend accountIds mismatch: err=%v got=%+v want=%+v", err, gotAccounts, wantInline)
	}

	gotScenario, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
		ScenarioID:        "rmd-qcd",
		FirstCalendarYear: 2026,
		Years:             1,
	})
	if err != nil || !reflect.DeepEqual(gotScenario, wantInline) {
		t.Fatalf("backend scenarioId mismatch: err=%v got=%+v want=%+v", err, gotScenario, wantInline)
	}

	cliJSON := operationResult(t, c, `{"scenarioId":"rmd-qcd","firstCalendarYear":2026,"years":1}`, "ops", "compare-rmd-schedule")
	var gotCLI planning.RMDScheduleResult
	if err := json.Unmarshal(cliJSON, &gotCLI); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotCLI, wantInline) {
		t.Fatalf("backend CLI JSON mismatch:\ngot=%+v\nwant=%+v", gotCLI, wantInline)
	}

	// Verify CompareInheritedIRA saved-account parity across backends and CLI JSON.
	inhInline, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
		AccountType:          planning.InheritedIRAAccountTraditional,
		PriorDecemberBalance: &bal,
		OwnerBirthDate:       "1950-06-15",
		OwnerDeathDate:       "2025-07-01",
		BeneficiaryBirthDate: "1971-06-15",
		BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
	})
	if err != nil {
		t.Fatal(err)
	}
	inhSaved, err := h.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
		AccountID:            "rmd-ira",
		OwnerBirthDate:       "1950-06-15",
		OwnerDeathDate:       "2025-07-01",
		BeneficiaryBirthDate: "1971-06-15",
		BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
	})
	if err != nil || !reflect.DeepEqual(inhSaved, inhInline) {
		t.Fatalf("backend CompareInheritedIRA mismatch: err=%v got=%+v want=%+v", err, inhSaved, inhInline)
	}
	inhCLIJSON := operationResult(t, c, `{"accountId":"rmd-ira","ownerBirthDate":"1950-06-15","ownerDeathDate":"2025-07-01","beneficiaryBirthDate":"1971-06-15","beneficiaryClass":"non_edb"}`, "ops", "compare-inherited-ira")
	var inhCLI planning.InheritedIRAResult
	if err := json.Unmarshal(inhCLIJSON, &inhCLI); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(inhCLI, inhInline) {
		t.Fatalf("backend CompareInheritedIRA CLI JSON mismatch:\ngot=%+v\nwant=%+v", inhCLI, inhInline)
	}
}

func checkCompareDebtVsInvestBackendParity(t *testing.T, c cliTest, h *planning.Household) {
	t.Helper()
	ctx := t.Context()

	dviPrincipal := planning.USDFromCents(2501007) // $25,010.07 non-round principal
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:        "dvi-mortgage",
		Date:      "2026-01-01",
		Principal: dviPrincipal,
	}); err != nil {
		t.Fatal(err)
	}
	dviInline, err := planning.CompareDebtVsInvest(ctx, planning.CompareDebtVsInvestRequest{
		AsOf:                    "2026-01-31",
		ExtraMonthlyPayment:     planning.USDFromCents(30000),
		ExpectedAnnualReturnBps: 600,
		CapitalGainsTaxRateBps:  1500,
		InlineLoans: []planning.InlineDebtVsInvestLoan{{
			ID:                          "dvi-mortgage",
			Balance:                     dviPrincipal,
			APR:                         0.065,
			MinPayment:                  planning.USDFromCents(50000),
			MarginalTaxDeductionRateBps: 2400,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	dviSaved, err := h.CompareDebtVsInvest(ctx, planning.CompareDebtVsInvestRequest{
		AsOf:                    "2026-01-31",
		ExtraMonthlyPayment:     planning.USDFromCents(30000),
		ExpectedAnnualReturnBps: 600,
		CapitalGainsTaxRateBps:  1500,
		SavedLoans: []planning.SavedDebtVsInvestLoan{{
			LoanID:                      "dvi-mortgage",
			APR:                         0.065,
			MinPayment:                  planning.USDFromCents(50000),
			MarginalTaxDeductionRateBps: 2400,
		}},
	})
	if err != nil || !reflect.DeepEqual(dviSaved, dviInline) {
		t.Fatalf("backend CompareDebtVsInvest mismatch: err=%v got=%+v want=%+v", err, dviSaved, dviInline)
	}
	dviCLIJSON := operationResult(t, c, `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"300.00"},"expectedAnnualReturnBps":600,"capitalGainsTaxRateBps":1500,"savedLoans":[{"loanId":"dvi-mortgage","apr":0.065,"minPayment":{"currency":"USD","amount":"500.00"},"marginalTaxDeductionRateBps":2400}]}`, "ops", "compare-debt-vs-invest")
	var dviCLI planning.CompareDebtVsInvestReport
	if err := json.Unmarshal(dviCLIJSON, &dviCLI); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(dviCLI, dviInline) {
		t.Fatalf("backend CompareDebtVsInvest CLI JSON mismatch:\ngot=%+v\nwant=%+v", dviCLI, dviInline)
	}
}

func checkBillVarianceBackendParity(t *testing.T, c cliTest, h *planning.Household) planning.BillVarianceReport {
	t.Helper()
	ctx := t.Context()

	for _, entry := range []planning.Entry{
		{ID: "bv-store-isp", Name: "Store Fiber", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-06-05", Category: "utilities", Amount: planning.USDFromCents(6537)},
		{ID: "bv-store-rent", Name: "Store Rent", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-06-30", Category: "housing", Amount: planning.USDFromCents(145000)},
	} {
		if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, post := range []planning.ManualPostingRequest{
		{ID: "bv-store-isp-jun", Destination: "checking", Date: "2026-06-05", Payee: "Store Fiber Autopay", Amount: planning.USDFromCents(-6537)},
		{ID: "bv-store-isp-jul", Destination: "checking", Date: "2026-07-05", Payee: "Store Fiber Autopay", Amount: planning.USDFromCents(-7037)},
		{ID: "bv-store-rent-jul1", Destination: "checking", Date: "2026-07-01", Payee: "Store Rent LLC", Amount: planning.USDFromCents(-145000)},
		{ID: "bv-store-sub-jun", Destination: "checking", Date: "2026-06-14", Payee: "MusicStream #101", Amount: planning.USDFromCents(-1299)},
		{ID: "bv-store-sub-jul", Destination: "checking", Date: "2026-07-14", Payee: "MusicStream #202", Amount: planning.USDFromCents(-1299)},
	} {
		if _, err := h.SaveManualPosting(ctx, post); err != nil {
			t.Fatal(err)
		}
	}

	req := planning.BillVarianceRequest{Month: "2026-06", ThroughMonth: "2026-07"}
	goRep, err := h.BillVariance(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	cliRaw := operationResult(t, c, `{"month":"2026-06","throughMonth":"2026-07"}`, "ops", "bill-variance")
	var cliRep planning.BillVarianceReport
	if err := json.Unmarshal(cliRaw, &cliRep); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cliRep, goRep) {
		t.Fatalf("backend CLI bill-variance mismatch:\nCLI=%+v\nGo =%+v", cliRep, goRep)
	}
	if goRep.EvidenceStatus != "partial_month" || goRep.BankPostingCount != 5 || len(goRep.PriceDrift) != 1 || len(goRep.UnmatchedRecurring) != 1 {
		t.Fatalf("unexpected bill-variance backend parity result: %+v", goRep)
	}
	return goRep
}

func checkManualPostingAndBillOverrideParity(t *testing.T, c cliTest, h *planning.Household) {
	t.Helper()
	ctx := t.Context()

	// 1. Save a manual posting via Go API, inspect via CLI JSON, then void via CLI JSON.
	saved, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "backend-man-1",
		Destination: "checking",
		Date:        "2024-02-15",
		Payee:       "Corner Grocer",
		Amount:      planning.USDFromCents(-1234),
		Category:    "groceries",
	})
	if err != nil || saved.Revision == "" {
		t.Fatalf("backend SaveManualPosting failed: %+v %v", saved, err)
	}
	voidReq := fmt.Sprintf(`{"id":"backend-man-1","destination":"checking","revision":%q}`, saved.Revision)
	voidRes := operationResult(t, c, voidReq, "ops", "void-manual-posting")
	if field[string](t, voidRes, "id") != "backend-man-1" {
		t.Fatalf("unexpected void-manual-posting result: %s", string(voidRes))
	}

	// 2. Create a recurring bill, override a single month to $0.00, then clear:true to restore.
	billRev, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "backend-water",
		Name:      "Water",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2024-03-10",
		Category:  "utilities",
		Amount:    planning.USDFromCents(4567),
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	zero := planning.USDFromCents(0)
	billRev, err = h.SetBillOverride(ctx, planning.BillOverrideRequest{
		ID:       "backend-water",
		Month:    "2024-03",
		Amount:   &zero,
		Revision: billRev,
	})
	if err != nil {
		t.Fatalf("backend SetBillOverride $0.00 failed: %v", err)
	}
	marZero, err := h.MonthlyBudget(ctx, "2024-03")
	if err != nil {
		t.Fatal(err)
	}
	aprBase, err := h.MonthlyBudget(ctx, "2024-04")
	if err != nil {
		t.Fatal(err)
	}
	if marZero.Expenses.Cents() != 0 || aprBase.Expenses.Cents() != 4567 {
		t.Fatalf("expected Mar $0.00 and Apr $45.67, got Mar=%s Apr=%s", marZero.Expenses, aprBase.Expenses)
	}

	clearReq := fmt.Sprintf(`{"id":"backend-water","month":"2024-03","clear":true,"revision":%q}`, billRev)
	operationResult(t, c, clearReq, "ops", "set-bill-override")
	marRestored, err := h.MonthlyBudget(ctx, "2024-03")
	if err != nil {
		t.Fatal(err)
	}
	if marRestored.Expenses.Cents() != 4567 {
		t.Fatalf("expected Mar restored to $45.67 after clear:true, got %s", marRestored.Expenses)
	}
}

func checkArchiveImmutabilityAndListLoansParity(t *testing.T, c cliTest, h *planning.Household) {
	t.Helper()
	ctx := t.Context()

	// 1. Save two loans, archive one, verify list-lender-loans and loan-register via Go API & CLI JSON.
	loanB, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID: "backend-zeta", Date: "2024-02-01", Principal: planning.USDFromCents(200000),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID: "backend-alpha", Date: "2024-02-01", Principal: planning.USDFromCents(100000),
	}); err != nil {
		t.Fatal(err)
	}
	archivedLoan, err := h.ArchiveLenderLoan(ctx, "backend-zeta", loanB.Revision)
	if err != nil || !archivedLoan.Archived {
		t.Fatalf("backend ArchiveLenderLoan failed: %+v %v", archivedLoan, err)
	}

	activeJSON := operationResult(t, c, `{}`, "ops", "list-lender-loans")
	var activeLoans []planning.LenderLoan
	if err := json.Unmarshal(activeJSON, &activeLoans); err != nil {
		t.Fatal(err)
	}
	if len(activeLoans) != 1 || activeLoans[0].ID != "backend-alpha" || activeLoans[0].Archived {
		t.Fatalf("expected only backend-alpha in active list-lender-loans, got %+v", activeLoans)
	}

	allJSON := operationResult(t, c, `{"includeArchived":true}`, "ops", "list-lender-loans")
	var allLoans []planning.LenderLoan
	if err := json.Unmarshal(allJSON, &allLoans); err != nil {
		t.Fatal(err)
	}
	if len(allLoans) != 2 || allLoans[0].ID != "backend-alpha" || allLoans[1].ID != "backend-zeta" || !allLoans[1].Archived {
		t.Fatalf("expected sorted [backend-alpha, backend-zeta(archived)], got %+v", allLoans)
	}

	regJSON := operationResult(t, c, `{"loanId":"backend-zeta","date":"2024-02-29"}`, "ops", "loan-register")
	var reg planning.LoanRegisterReport
	if err := json.Unmarshal(regJSON, &reg); err != nil {
		t.Fatal(err)
	}
	if !reg.Loan.Archived || reg.RemainingDebt.Cents() != 200000 {
		t.Fatalf("expected loan-register to preserve archived:true and $2,000.00 balance, got %+v", reg)
	}

	// 2. Verify archived loan and archived investment account reject mutations with invalid_input.
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID: "backend-zeta", Date: "2024-02-01", Principal: planning.USDFromCents(200000), Revision: archivedLoan.Revision,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput mutating archived loan, got %v", err)
	}
	acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "backend-archived-acct", Name: "Archived Acct", Kind: "brokerage", Institution: "Example",
			Owners: []string{"Juniper"}, AsOf: "2024-02-01", Balance: planning.KnownBalance(planning.USDFromCents(100000)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	archivedAcct, err := h.ArchiveInvestmentAccount(ctx, "backend-archived-acct", acct.Revision)
	if err != nil || !archivedAcct.Account.Archived {
		t.Fatalf("backend ArchiveInvestmentAccount failed: %+v %v", archivedAcct, err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Revision: archivedAcct.Revision,
		Account: planning.InvestmentAccount{
			ID: "backend-archived-acct", Name: "Archived Acct", Kind: "brokerage", Institution: "Example",
			Owners: []string{"Juniper"}, AsOf: "2024-02-15", Balance: planning.KnownBalance(planning.USDFromCents(120000)),
		},
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput mutating archived investment account, got %v", err)
	}
}

func checkHSAStrategyBackendParity(t *testing.T, c cliTest, h *planning.Household) {
	t.Helper()
	ctx := t.Context()

	// 1. Saved inventory HSA account parity across Go API and CLI JSON.
	hsaBal := planning.USDFromCents(1250050)
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "backend-hsa", Name: "Backend HSA", Kind: "hsa", Institution: "Example HSA",
			Owners: []string{"Juniper"}, AsOf: "2026-01-01", Balance: planning.KnownBalance(hsaBal),
		},
	}); err != nil {
		t.Fatal(err)
	}

	startYear := 2026
	ownerAge := 54
	medicareAge := 65
	emp := planning.USDFromCents(100000)
	ee := planning.USDFromCents(400000)
	qme := planning.USDFromCents(200000)
	hsaRet := 0.07
	ordRate := 0.22
	fica := 0.0765
	spouseEmp := planning.USDFromCents(50000)
	spouseEE := planning.USDFromCents(450000)

	zeroReceipts := planning.USDFromCents(0)
	goAcctRes, err := h.CompareHSAStrategy(ctx, planning.HSAStrategyComparisonRequest{
		HSAAccountID:                   "backend-hsa",
		StartYear:                      &startYear,
		OwnerAge:                       &ownerAge,
		HorizonYears:                   2,
		Coverage:                       "family",
		MedicareEnrollmentAge:          &medicareAge,
		ExistingUnreimbursedReceipts:   &zeroReceipts,
		AnnualEmployerContribution:     &emp,
		AnnualEmployeeContribution:     &ee,
		ContributionChannel:            "payroll_section_125",
		PayrollFICARate:                &fica,
		AnnualQualifiedMedicalExpenses: &qme,
		HSAAnnualReturn:                &hsaRet,
		AlternativeAnnualReturn:        0.07,
		AlternativeAnnualYieldRate:     0.02,
		AlternativeYieldTaxKind:        "qualified_dividend",
		CurrentOrdinaryMarginalRate:    &ordRate,
		LongTermCapitalGainsRate:       0.15,
		TerminalWithdrawalKind:         "qualified_medical",
		Spouse: &planning.HSAStrategySpouseInput{
			OwnerAge:                   55,
			AnnualEmployerContribution: &spouseEmp,
			AnnualEmployeeContribution: &spouseEE,
			ContributionChannel:        "payroll_section_125",
			PayrollFICARate:            &fica,
		},
	})
	if err != nil || goAcctRes.Status != "complete" {
		t.Fatalf("backend CompareHSAStrategy (hsaAccountId) failed: %+v %v", goAcctRes, err)
	}
	cliAcctJSON := operationResult(t, c, `{
		"hsaAccountId":"backend-hsa",
		"startYear":2026,
		"ownerAge":54,
		"horizonYears":2,
		"coverage":"family",
		"medicareEnrollmentAge":65,
		"existingUnreimbursedReceipts":{"currency":"USD","amount":"0.00"},
		"annualEmployerContribution":{"currency":"USD","amount":"1000.00"},
		"annualEmployeeContribution":{"currency":"USD","amount":"4000.00"},
		"contributionChannel":"payroll_section_125",
		"payrollFicaRate":0.0765,
		"annualQualifiedMedicalExpenses":{"currency":"USD","amount":"2000.00"},
		"hsaAnnualReturn":0.07,
		"alternativeAnnualReturn":0.07,
		"alternativeAnnualYieldRate":0.02,
		"alternativeYieldTaxKind":"qualified_dividend",
		"currentOrdinaryMarginalRate":0.22,
		"longTermCapitalGainsRate":0.15,
		"terminalWithdrawalKind":"qualified_medical",
		"spouse":{
			"ownerAge":55,
			"annualEmployerContribution":{"currency":"USD","amount":"500.00"},
			"annualEmployeeContribution":{"currency":"USD","amount":"4500.00"},
			"contributionChannel":"payroll_section_125",
			"payrollFicaRate":0.0765
		}
	}`, "ops", "compare-hsa-strategy")
	var cliAcctRes planning.HSAStrategyComparisonResult
	if err := json.Unmarshal(cliAcctJSON, &cliAcctRes); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cliAcctRes, goAcctRes) {
		t.Fatalf("backend CompareHSAStrategy CLI/Go mismatch:\ngot=%+v\nwant=%+v", cliAcctRes, goAcctRes)
	}
	// Year 1: primary (age 54) capped at $4,375 ($625 excess), spouse (age 55) allowed full $5,000 (under $5,375).
	if goAcctRes.Years[0].AllowedEmployerContribution.Cents() != 150000 ||
		goAcctRes.Years[0].AllowedEmployeeContribution.Cents() != 787500 ||
		goAcctRes.Years[0].ExcessContributionCapped.Cents() != 62500 {
		t.Fatalf("unexpected dual-spouse year 1 capping: %+v", goAcctRes.Years[0])
	}
}

func checkSavedSpendingPathsBackendParity(t *testing.T, c cliTest, h *planning.Household) {
	t.Helper()
	ctx := t.Context()

	plan := planning.Plan{
		Age: new(65.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 25,
		DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.0),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(8000000)},
		Cash:   &planning.Cash{InitialValue: planning.USDFromCents(500000)},
		SocialSecurity: []planning.SocialSecurity{{
			StartAge:      65.0,
			MonthlyAmount: planning.USDFromCents(100000),
		}},
	}
	if _, err := h.CreateScenario(ctx, "backend-ssp", plan); err != nil {
		t.Fatal(err)
	}
	acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "backend-ssp-acct", Name: "Backend Brokerage", Kind: "brokerage", Institution: "Example",
			Owners: []string{"Juniper"}, AsOf: "2026-01-31", Balance: planning.KnownBalance(planning.USDFromCents(12000000)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	goRes, err := h.SimulateSpendingPaths(ctx, planning.SavedSpendingPathsRequest{
		Scenario:          "backend-ssp",
		AccountIDs:        []string{"backend-ssp-acct"},
		ExpectedRevisions: map[string]planning.Revision{"backend-ssp-acct": acct.Revision},
		Months:            12,
		WithdrawalMode:    "scenario_net",
		Seed:              19,
		PathCount:         4,
	})
	if err != nil {
		t.Fatalf("backend SimulateSpendingPaths failed: %v", err)
	}
	cliRaw := operationResult(t, c, `{
		"scenario":"backend-ssp",
		"accountIds":["backend-ssp-acct"],
		"expectedRevisions":{"backend-ssp-acct":1},
		"months":12,
		"withdrawalMode":"scenario_net",
		"seed":19,
		"pathCount":4
	}`, "ops", "saved-spending-paths")
	var cliRes planning.SavedSpendingPathsResult
	if err := json.Unmarshal(cliRaw, &cliRes); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cliRes, goRes) {
		t.Fatalf("backend saved-spending-paths CLI/Go mismatch:\ngot=%+v\nwant=%+v", cliRes, goRes)
	}
	if goRes.StartingBalance.Cents() != 12500000 || goRes.MonthlyWithdrawal.Cents() != 200000 || len(goRes.Sources) != 1 {
		t.Fatalf("unexpected backend saved-spending-paths result: %+v", goRes)
	}
}

func checkSavedBacktestBackendParity(t *testing.T, c cliTest, h *planning.Household) map[string]planning.SavedBacktestResult {
	t.Helper()
	ctx := t.Context()

	plan := planning.Plan{
		Age: new(65.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 25,
		DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.0),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(8000000)},
		Cash:   &planning.Cash{InitialValue: planning.USDFromCents(500000)},
		SocialSecurity: []planning.SocialSecurity{{
			StartAge:      65.0,
			MonthlyAmount: planning.USDFromCents(100000),
		}},
	}
	if _, err := h.CreateScenario(ctx, "backend-sbt", plan); err != nil {
		t.Fatal(err)
	}
	acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "backend-sbt-acct", Name: "Backend Backtest Brokerage", Kind: "brokerage", Institution: "Example",
			Owners: []string{"Juniper"}, AsOf: "2026-01-31", Balance: planning.KnownBalance(planning.USDFromCents(12000000)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Constant mode with accountIds + expectedRevisions against bundled Shiller history.
	goConst, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:          "backend-sbt",
		AccountIDs:        []string{"backend-sbt-acct"},
		ExpectedRevisions: map[string]planning.Revision{"backend-sbt-acct": acct.Revision},
		Months:            12,
	})
	if err != nil {
		t.Fatalf("backend Backtest constant failed: %v", err)
	}
	cliConstRaw := operationResult(t, c, `{
		"scenario":"backend-sbt",
		"accountIds":["backend-sbt-acct"],
		"expectedRevisions":{"backend-sbt-acct":1},
		"months":12
	}`, "ops", "saved-backtest")
	var cliConst planning.SavedBacktestResult
	if err := json.Unmarshal(cliConstRaw, &cliConst); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cliConst, goConst) {
		t.Fatalf("backend saved-backtest constant CLI/Go mismatch:\ngot=%+v\nwant=%+v", cliConst, goConst)
	}
	if goConst.StartingBalance.Cents() != 12500000 ||
		goConst.WithdrawalMode != "constant" ||
		goConst.AnnualSpending == nil || goConst.AnnualSpending.Cents() != 3600000 ||
		goConst.HistorySource != "bundled" ||
		len(goConst.Sources) != 1 {
		t.Fatalf("unexpected backend saved-backtest constant result: %+v", goConst)
	}

	// 2. scenario_net mode with accountIds + expectedRevisions against bundled Shiller history.
	goNet, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:          "backend-sbt",
		AccountIDs:        []string{"backend-sbt-acct"},
		ExpectedRevisions: map[string]planning.Revision{"backend-sbt-acct": acct.Revision},
		Months:            12,
		WithdrawalMode:    "scenario_net",
	})
	if err != nil {
		t.Fatalf("backend Backtest scenario_net failed: %v", err)
	}
	cliNetRaw := operationResult(t, c, `{
		"scenario":"backend-sbt",
		"accountIds":["backend-sbt-acct"],
		"expectedRevisions":{"backend-sbt-acct":1},
		"months":12,
		"withdrawalMode":"scenario_net"
	}`, "ops", "saved-backtest")
	var cliNet planning.SavedBacktestResult
	if err := json.Unmarshal(cliNetRaw, &cliNet); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cliNet, goNet) {
		t.Fatalf("backend saved-backtest scenario_net CLI/Go mismatch:\ngot=%+v\nwant=%+v", cliNet, goNet)
	}
	if goNet.StartingBalance.Cents() != 12500000 ||
		goNet.WithdrawalMode != "scenario_net" ||
		len(goNet.Withdrawals) != 12 || goNet.Withdrawals[0].Cents() != 200000 ||
		goNet.HistorySource != "bundled" ||
		len(goNet.Sources) != 1 {
		t.Fatalf("unexpected backend saved-backtest scenario_net result: %+v", goNet)
	}

	// 3. Stored custom data history parity across backends, then reset to bundled.
	histPath := c.write("backend-sbt-history.json", `{"yearlyDates":["2020-01"],"monthlyReturns":[0,0,0,-0.5]}`)
	c.must("", "data", "history", "-file", histPath)
	goCustom, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:          "backend-sbt",
		AccountIDs:        []string{"backend-sbt-acct"},
		ExpectedRevisions: map[string]planning.Revision{"backend-sbt-acct": acct.Revision},
		Months:            3,
		WithdrawalMode:    "scenario_net",
	})
	if err != nil {
		t.Fatalf("backend Backtest custom history failed: %v", err)
	}
	cliCustomRaw := operationResult(t, c, `{
		"scenario":"backend-sbt",
		"accountIds":["backend-sbt-acct"],
		"expectedRevisions":{"backend-sbt-acct":1},
		"months":3,
		"withdrawalMode":"scenario_net"
	}`, "ops", "saved-backtest")
	c.must("", "data", "history", "-reset")
	var cliCustom planning.SavedBacktestResult
	if err := json.Unmarshal(cliCustomRaw, &cliCustom); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cliCustom, goCustom) {
		t.Fatalf("backend saved-backtest custom-history CLI/Go mismatch:\ngot=%+v\nwant=%+v", cliCustom, goCustom)
	}
	// Window 2 (2020-02..2020-04): ($125,000 - $4,000) * 0.5 - $2,000 = $60,500 - $2,000 = $58,500.00.
	if goCustom.HistorySource != "file" ||
		goCustom.Backtest.TotalScenarios != 2 ||
		goCustom.Backtest.HardestWindow.EndingReserve.Cents() != 5850000 {
		t.Fatalf("unexpected backend saved-backtest custom-history result: %+v", goCustom)
	}

	return map[string]planning.SavedBacktestResult{
		"constant":     goConst,
		"scenario_net": goNet,
		"custom":       goCustom,
	}
}

func checkEquityGrantBackendParity(t *testing.T, c cliTest, h *planning.Household) {
	t.Helper()
	ctx := t.Context()

	// Create RSU via Go API (rev 1) and update via CLI (rev 1 -> 2).
	rsuRev1, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID: "backend-z-rsu", Kind: "rsu", Symbol: "acme", Owner: "Alex", Employer: "Acme Corp",
			GrantDate: "2025-02-15", TotalShares: planning.WholeShares(500),
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "t1", VestDate: "2026-02-15", Shares: planning.WholeShares(250)},
				{ID: "t2", VestDate: "2027-02-15", Shares: planning.WholeShares(250)},
			},
		},
	})
	if err != nil || rsuRev1.Revision != "1" || rsuRev1.Grant.Symbol != "ACME" {
		t.Fatalf("backend SaveEquityGrant RSU failed: %+v (%v)", rsuRev1, err)
	}

	// Create ESPP with fractional shares via CLI (rev 1).
	esppJSON := operationResult(t, c, `{
		"grant":{
			"id":"backend-a-espp",
			"kind":"espp",
			"symbol":"beta",
			"owner":"Sam",
			"grantDate":"2024-05-01",
			"totalShares":117.647059,
			"purchaseDate":"2024-11-01",
			"offeringFmv":{"currency":"USD","amount":"100.00"},
			"purchaseFmv":{"currency":"USD","amount":"120.00"},
			"purchasePrice":{"currency":"USD","amount":"85.00"},
			"discountBps":1500,
			"lookback":true
		}
	}`, "ops", "save-equity-grant")
	var esppCLI planning.EquityGrantRecord
	if err := json.Unmarshal(esppJSON, &esppCLI); err != nil {
		t.Fatal(err)
	}
	esppGo, err := h.GetEquityGrant(ctx, "backend-a-espp")
	if err != nil || !reflect.DeepEqual(esppCLI, esppGo) || esppGo.Grant.TotalShares.String() != "117.647059" {
		t.Fatalf("backend ESPP CLI/Go parity failed: cli=%+v go=%+v err=%v", esppCLI, esppGo, err)
	}

	// Update RSU 1 -> 2 via CLI.
	rsuRev2JSON := operationResult(t, c, `{
		"revision":1,
		"grant":{
			"id":"backend-z-rsu",
			"kind":"rsu",
			"symbol":"ACME",
			"owner":"Alex",
			"employer":"Acme Holdings",
			"grantDate":"2025-02-15",
			"totalShares":500,
			"vestingSchedule":[
				{"id":"t1","vestDate":"2026-02-15","shares":250},
				{"id":"t2","vestDate":"2027-02-15","shares":250}
			]
		}
	}`, "ops", "save-equity-grant")
	var rsuRev2 planning.EquityGrantRecord
	if err := json.Unmarshal(rsuRev2JSON, &rsuRev2); err != nil || rsuRev2.Revision != "2" || rsuRev2.Grant.Employer != "Acme Holdings" {
		t.Fatalf("backend update RSU 1->2 failed: %+v (%v)", rsuRev2, err)
	}

	// Duplicate create (revision:0) and stale update (revision:1) both fail with revision_conflict.
	for _, body := range []string{
		`{"grant":{"id":"backend-z-rsu","kind":"rsu","symbol":"ACME","owner":"Alex","grantDate":"2025-02-15","totalShares":500,"vestingSchedule":[{"id":"t1","vestDate":"2026-02-15","shares":500}]}}`,
		`{"revision":1,"grant":{"id":"backend-z-rsu","kind":"rsu","symbol":"ACME","owner":"Alex","grantDate":"2025-02-15","totalShares":500,"vestingSchedule":[{"id":"t1","vestDate":"2026-02-15","shares":500}]}}`,
	} {
		out, err := c.call(body, "--json", "ops", "save-equity-grant")
		var env envelope
		if err == nil || json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "revision_conflict" {
			t.Fatalf("expected revision_conflict for %s, got %s (%v)", body, out, err)
		}
	}

	// Missing ID returns not_found.
	if out, err := c.call(`{"id":"does-not-exist"}`, "--json", "ops", "get-equity-grant"); err == nil {
		t.Fatalf("expected error on missing grant: %s", out)
	} else {
		var env envelope
		if json.Unmarshal([]byte(out), &env) != nil || env.Error == nil || env.Error.Code != "not_found" {
			t.Fatalf("expected not_found, got %s", out)
		}
	}

	// Archive RSU 2 -> 3 via CLI, verify hidden by default and immutable on save.
	archivedJSON := operationResult(t, c, `{"id":"backend-z-rsu","revision":2}`, "ops", "archive-equity-grant")
	var archived planning.EquityGrantRecord
	if err := json.Unmarshal(archivedJSON, &archived); err != nil || archived.Revision != "3" || !archived.Grant.Archived {
		t.Fatalf("backend archive RSU 2->3 failed: %+v (%v)", archived, err)
	}
	activeJSON := operationResult(t, c, `{}`, "ops", "list-equity-grants")
	var active []planning.EquityGrantRecord
	if err := json.Unmarshal(activeJSON, &active); err != nil {
		t.Fatal(err)
	}
	if len(active) != 2 || active[0].Grant.ID != "backend-a-espp" || active[1].Grant.ID != "copy-rsu" {
		t.Fatalf("expected deterministic active list [backend-a-espp, copy-rsu], got %+v", active)
	}
	allJSON := operationResult(t, c, `{"includeArchived":true}`, "ops", "list-equity-grants")
	var all []planning.EquityGrantRecord
	if err := json.Unmarshal(allJSON, &all); err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].Grant.ID != "backend-a-espp" || all[1].Grant.ID != "backend-z-rsu" || !all[1].Grant.Archived || all[2].Grant.ID != "copy-rsu" {
		t.Fatalf("expected sorted includeArchived list, got %+v", all)
	}
	if out, err := c.call(`{"revision":3,"grant":{"id":"backend-z-rsu","kind":"rsu","symbol":"ACME","owner":"Alex","grantDate":"2025-02-15","totalShares":500,"vestingSchedule":[{"id":"t1","vestDate":"2026-02-15","shares":500}]}}`, "--json", "ops", "save-equity-grant"); err == nil {
		t.Fatalf("expected invalid_input editing archived grant, got %s", out)
	} else {
		var env envelope
		if json.Unmarshal([]byte(out), &env) != nil || env.Error == nil || env.Error.Code != "invalid_input" {
			t.Fatalf("expected invalid_input editing archived grant, got %s", out)
		}
	}
}

func checkRealEstatePropertyBackendParity(t *testing.T, c cliTest, h *planning.Household) {
	t.Helper()
	ctx := t.Context()

	// Create an active LenderLoan and an archived LenderLoan to verify referential checks across all backends.
	activeLoan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:        "re-backend-loan",
		Date:      "2021-03-01",
		Principal: planning.USDFromCents(40000000),
	})
	if err != nil {
		t.Fatal(err)
	}
	archLoan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:        "re-backend-archived-loan",
		Date:      "2021-03-01",
		Principal: planning.USDFromCents(30000000),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ArchiveLenderLoan(ctx, archLoan.ID, archLoan.Revision); err != nil {
		t.Fatal(err)
	}

	// Missing lenderLoanId returns not_found; archived lenderLoanId returns invalid_input at /property/lenderLoanId.
	if out, err := c.call(`{"property":{"id":"backend-bad-loan","name":"Bad Loan","kind":"rental","owner":"Sam","purchaseDate":"2021-03-01","purchasePrice":{"currency":"USD","amount":"500000.00"},"landValue":{"currency":"USD","amount":"100000.00"},"inServiceDate":"2021-03-01","lenderLoanId":"does-not-exist"}}`, "--json", "ops", "save-real-estate-property"); err == nil {
		t.Fatalf("expected not_found on missing lenderLoanId, got %s", out)
	} else {
		var env envelope
		if json.Unmarshal([]byte(out), &env) != nil || env.Error == nil || env.Error.Code != "not_found" {
			t.Fatalf("expected not_found on missing lenderLoanId, got %s", out)
		}
	}
	if out, err := c.call(`{"property":{"id":"backend-arch-loan","name":"Archived Loan","kind":"rental","owner":"Sam","purchaseDate":"2021-03-01","purchasePrice":{"currency":"USD","amount":"500000.00"},"landValue":{"currency":"USD","amount":"100000.00"},"inServiceDate":"2021-03-01","lenderLoanId":"re-backend-archived-loan"}}`, "--json", "ops", "save-real-estate-property"); err == nil {
		t.Fatalf("expected invalid_input on archived lenderLoanId, got %s", out)
	} else {
		var env envelope
		if json.Unmarshal([]byte(out), &env) != nil || env.Error == nil || env.Error.Code != "invalid_input" || env.Error.Pointer != "/property/lenderLoanId" {
			t.Fatalf("expected invalid_input at /property/lenderLoanId, got %s", out)
		}
	}

	// Create primary property via Go API (rev 1) and update via CLI (rev 1 -> 2).
	primaryRev1, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "backend-z-primary",
			Name:                      "  Oak Residence  ",
			Kind:                      "primary_residence",
			Owner:                     "Alex",
			PurchaseDate:              "2019-06-01",
			PurchasePrice:             planning.USDFromCents(40000000),
			ClosingCosts:              planning.USDFromCents(1000000),
			CapitalImprovements:       planning.USDFromCents(4000000),
			PrimaryResidenceStartDate: "2019-06-01",
			PrimaryResidenceEndDate:   "2026-07-15",
		},
	})
	if err != nil || primaryRev1.Revision != "1" || primaryRev1.Property.Name != "Oak Residence" {
		t.Fatalf("backend SaveRealEstateProperty primary failed: %+v (%v)", primaryRev1, err)
	}

	// Create linked rental via CLI (rev 1) and verify CLI/Go parity.
	rentalJSON := operationResult(t, c, `{
		"property":{
			"id":"backend-a-rental",
			"name":"Maple Duplex",
			"kind":"rental",
			"owner":"Sam",
			"purchaseDate":"2021-03-01",
			"purchasePrice":{"currency":"USD","amount":"500000.00"},
			"closingCosts":{"currency":"USD","amount":"15000.00"},
			"landValue":{"currency":"USD","amount":"100000.00"},
			"inServiceDate":"2021-03-01",
			"lenderLoanId":"`+activeLoan.ID+`"
		}
	}`, "ops", "save-real-estate-property")
	var rentalCLI planning.RealEstatePropertyRecord
	if err := json.Unmarshal(rentalJSON, &rentalCLI); err != nil {
		t.Fatal(err)
	}
	rentalGo, err := h.GetRealEstateProperty(ctx, "backend-a-rental")
	if err != nil || !reflect.DeepEqual(rentalCLI, rentalGo) || rentalGo.Property.LenderLoanID != activeLoan.ID {
		t.Fatalf("backend rental CLI/Go parity failed: cli=%+v go=%+v err=%v", rentalCLI, rentalGo, err)
	}

	// Update primary 1 -> 2 via CLI.
	primaryRev2JSON := operationResult(t, c, `{
		"revision":1,
		"property":{
			"id":"backend-z-primary",
			"name":"Oak Residence Updated",
			"kind":"primary_residence",
			"owner":"Alex",
			"purchaseDate":"2019-06-01",
			"purchasePrice":{"currency":"USD","amount":"400000.00"},
			"closingCosts":{"currency":"USD","amount":"10000.00"},
			"capitalImprovements":{"currency":"USD","amount":"45000.00"},
			"primaryResidenceStartDate":"2019-06-01",
			"primaryResidenceEndDate":"2026-07-15"
		}
	}`, "ops", "save-real-estate-property")
	var primaryRev2 planning.RealEstatePropertyRecord
	if err := json.Unmarshal(primaryRev2JSON, &primaryRev2); err != nil || primaryRev2.Revision != "2" || primaryRev2.Property.Name != "Oak Residence Updated" {
		t.Fatalf("backend update primary 1->2 failed: %+v (%v)", primaryRev2, err)
	}

	// Duplicate create (revision:0) and stale update (revision:1) both fail with revision_conflict.
	for _, body := range []string{
		`{"property":{"id":"backend-z-primary","name":"Oak","kind":"primary_residence","owner":"Alex","purchaseDate":"2019-06-01","purchasePrice":{"currency":"USD","amount":"400000.00"},"primaryResidenceStartDate":"2019-06-01","primaryResidenceEndDate":"2026-07-15"}}`,
		`{"revision":1,"property":{"id":"backend-z-primary","name":"Oak","kind":"primary_residence","owner":"Alex","purchaseDate":"2019-06-01","purchasePrice":{"currency":"USD","amount":"400000.00"},"primaryResidenceStartDate":"2019-06-01","primaryResidenceEndDate":"2026-07-15"}}`,
	} {
		out, err := c.call(body, "--json", "ops", "save-real-estate-property")
		var env envelope
		if err == nil || json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "revision_conflict" {
			t.Fatalf("expected revision_conflict for %s, got %s (%v)", body, out, err)
		}
	}

	// Missing ID returns not_found.
	if out, err := c.call(`{"id":"does-not-exist"}`, "--json", "ops", "get-real-estate-property"); err == nil {
		t.Fatalf("expected error on missing property: %s", out)
	} else {
		var env envelope
		if json.Unmarshal([]byte(out), &env) != nil || env.Error == nil || env.Error.Code != "not_found" {
			t.Fatalf("expected not_found, got %s", out)
		}
	}

	// Archive primary 2 -> 3 via CLI, verify hidden by default, sorted ascending, and immutable on save.
	archivedJSON := operationResult(t, c, `{"id":"backend-z-primary","revision":2}`, "ops", "archive-real-estate-property")
	var archived planning.RealEstatePropertyRecord
	if err := json.Unmarshal(archivedJSON, &archived); err != nil || archived.Revision != "3" || !archived.Property.Archived {
		t.Fatalf("backend archive primary 2->3 failed: %+v (%v)", archived, err)
	}
	activeJSON := operationResult(t, c, `{}`, "ops", "list-real-estate-properties")
	var active []planning.RealEstatePropertyRecord
	if err := json.Unmarshal(activeJSON, &active); err != nil {
		t.Fatal(err)
	}
	if len(active) != 2 || active[0].Property.ID != "backend-a-rental" || active[1].Property.ID != "copy-home" {
		t.Fatalf("expected deterministic active list [backend-a-rental, copy-home], got %+v", active)
	}
	allJSON := operationResult(t, c, `{"includeArchived":true}`, "ops", "list-real-estate-properties")
	var all []planning.RealEstatePropertyRecord
	if err := json.Unmarshal(allJSON, &all); err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].Property.ID != "backend-a-rental" || all[1].Property.ID != "backend-z-primary" || !all[1].Property.Archived || all[2].Property.ID != "copy-home" {
		t.Fatalf("expected sorted includeArchived list, got %+v", all)
	}
	if out, err := c.call(`{"revision":3,"property":{"id":"backend-z-primary","name":"Oak","kind":"primary_residence","owner":"Alex","purchaseDate":"2019-06-01","purchasePrice":{"currency":"USD","amount":"400000.00"},"primaryResidenceStartDate":"2019-06-01","primaryResidenceEndDate":"2026-07-15"}}`, "--json", "ops", "save-real-estate-property"); err == nil {
		t.Fatalf("expected invalid_input editing archived property, got %s", out)
	} else {
		var env envelope
		if json.Unmarshal([]byte(out), &env) != nil || env.Error == nil || env.Error.Code != "invalid_input" {
			t.Fatalf("expected invalid_input editing archived property, got %s", out)
		}
	}
}

func checkCompareRothConversionsBackendParity(t *testing.T, c cliTest, h *planning.Household) {
	t.Helper()
	ctx := t.Context()

	rawFixture, err := os.ReadFile(filepath.Join("..", "..", "examples", "baseline-income-tax.json"))
	if err != nil {
		t.Fatal(err)
	}
	var wrap struct {
		Plan planning.Plan `json:"plan"`
	}
	if err := json.Unmarshal(rawFixture, &wrap); err != nil {
		t.Fatal(err)
	}
	plan := wrap.Plan
	plan.HouseholdRMD.Conversions = nil
	tradID := "backend-roth-trad"
	rothID := "backend-roth-ira"
	plan.HouseholdRMD.Accounts[0].ID = &tradID
	plan.HouseholdRMD.RothAccounts[0].ID = rothID

	if _, err := h.CreateScenario(ctx, "backend-roth-scen", plan); err != nil {
		t.Fatal(err)
	}
	tradBal := planning.USDFromCents(1234567)
	rothBal := planning.USDFromCents(2543210)
	tradAcct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: tradID, Name: "Backend Traditional IRA", Kind: "traditional-ira", Institution: "Cedar",
			Owners: []string{"Juniper"}, AsOf: "2025-12-31", Balance: planning.KnownBalance(tradBal),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rothAcct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: rothID, Name: "Backend Roth IRA", Kind: "roth-ira", Institution: "Cedar",
			Owners: []string{"Juniper"}, AsOf: "2025-12-31", Balance: planning.KnownBalance(rothBal),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var inlineWrap struct {
		Plan planning.Plan `json:"plan"`
	}
	if err := json.Unmarshal(rawFixture, &inlineWrap); err != nil {
		t.Fatal(err)
	}
	inlinePlan := inlineWrap.Plan
	inlinePlan.HouseholdRMD.Conversions = nil
	inlinePlan.HouseholdRMD.Accounts[0].ID = &tradID
	inlinePlan.HouseholdRMD.Accounts[0].PriorDecemberBalance = tradBal
	inlinePlan.HouseholdRMD.RothAccounts[0].ID = rothID
	inlinePlan.HouseholdRMD.RothAccounts[0].OpeningBalance = rothBal

	inlineRes, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Plan: inlinePlan, SourceID: tradID, DestinationID: rothID, Month: 1,
	})
	if err != nil || inlineRes.Status != "complete" {
		t.Fatalf("inline CompareRothConversions failed: %+v (%v)", inlineRes, err)
	}
	goRes, err := h.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Scenario:          "backend-roth-scen",
		AccountIDs:        []string{tradID, rothID},
		ExpectedRevisions: map[string]planning.Revision{tradID: tradAcct.Revision, rothID: rothAcct.Revision},
		SourceID:          tradID,
		DestinationID:     rothID,
		Month:             1,
	})
	if err != nil {
		t.Fatalf("backend Household.CompareRothConversions failed: %v", err)
	}
	if !reflect.DeepEqual(goRes, inlineRes) {
		t.Fatalf("backend CompareRothConversions Go/inline mismatch:\ngo=%+v\ninline=%+v", goRes, inlineRes)
	}

	cliRaw := operationResult(t, c, `{
		"scenario":"backend-roth-scen",
		"accountIds":["backend-roth-trad","backend-roth-ira"],
		"expectedRevisions":{"backend-roth-trad":1,"backend-roth-ira":1},
		"sourceId":"backend-roth-trad",
		"destinationId":"backend-roth-ira",
		"month":1
	}`, "ops", "compare-roth-conversions")
	var cliRes planning.RothConversionComparisonResult
	if err := json.Unmarshal(cliRaw, &cliRes); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cliRes, goRes) {
		t.Fatalf("backend compare-roth-conversions CLI/Go mismatch:\ncli=%+v\ngo=%+v", cliRes, goRes)
	}
	if len(goRes.Thresholds) == 0 || goRes.Thresholds[0].Status != "source_limited" ||
		goRes.Thresholds[0].MaxConversion == nil || goRes.Thresholds[0].MaxConversion.Cents() != 1234567 {
		t.Fatalf("unexpected overlaid threshold: %+v", goRes.Thresholds)
	}

	// Stored scenario remains unmutated after overlay.
	stored, err := h.GetScenario(ctx, "backend-roth-scen")
	if err != nil || stored.Plan.HouseholdRMD.Accounts[0].PriorDecemberBalance.Cents() != 10000000 ||
		stored.Plan.HouseholdRMD.RothAccounts[0].OpeningBalance.Cents() != 0 {
		t.Fatalf("backend stored scenario mutated: %+v (%v)", stored, err)
	}

	// Stale expectedRevisions fails with ErrRevisionConflict (Go) and revision_conflict + pointer (CLI).
	if _, err := h.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Scenario:          "backend-roth-scen",
		AccountIDs:        []string{tradID, rothID},
		ExpectedRevisions: map[string]planning.Revision{tradID: "2", rothID: rothAcct.Revision},
		SourceID:          tradID,
		DestinationID:     rothID,
		Month:             1,
	}); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict on stale expectedRevisions, got %v", err)
	}
	if out, err := c.call(`{
		"scenario":"backend-roth-scen",
		"accountIds":["backend-roth-trad","backend-roth-ira"],
		"expectedRevisions":{"backend-roth-trad":2,"backend-roth-ira":1},
		"sourceId":"backend-roth-trad",
		"destinationId":"backend-roth-ira",
		"month":1
	}`, "--json", "ops", "compare-roth-conversions"); err == nil {
		t.Fatalf("expected revision_conflict on stale expectedRevisions, got %s", out)
	} else {
		var env envelope
		if json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "revision_conflict" || env.Error.Pointer != "/expectedRevisions/backend-roth-trad" {
			t.Fatalf("expected revision_conflict at /expectedRevisions/backend-roth-trad, got %s", out)
		}
	}

	// accountIds / expectedRevisions without scenario return invalid_input with exact pointer.
	for _, tc := range []struct {
		body, pointer string
	}{
		{`{"accountIds":["backend-roth-trad"],"sourceId":"backend-roth-trad","destinationId":"backend-roth-ira","month":1}`, "/accountIds"},
		{`{"expectedRevisions":{"backend-roth-trad":1},"sourceId":"backend-roth-trad","destinationId":"backend-roth-ira","month":1}`, "/expectedRevisions"},
	} {
		out, err := c.call(tc.body, "--json", "ops", "compare-roth-conversions")
		var env envelope
		if err == nil || json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "invalid_input" || env.Error.Pointer != tc.pointer {
			t.Fatalf("expected invalid_input at %s, got %s (%v)", tc.pointer, out, err)
		}
	}
}

func checkCompare529FundingBackendParity(t *testing.T, c cliTest, h *planning.Household) {
	t.Helper()
	ctx := t.Context()

	// Seed a non-round 529 account with ledger-reconstructed basis ($0.00 opening + $5,000.01 + $3,000.02 = $8,000.03)
	// and beneficiary "Alex", plus a separate beneficiary "Blair".
	rev1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "backend-529-alex-1",
			Name:        "Backend Alex 529",
			Owners:      []string{"Juniper"},
			Institution: "Birch State 529",
			Kind:        "529",
			Beneficiary: "Alex",
			OpenedOn:    "2011-07-01",
			AsOf:        "2011-07-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(0)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, flow := range []planning.InvestmentFlow{
		{ID: "b529-dep-1", Date: "2012-03-15", ToAccount: "backend-529-alex-1", Amount: planning.USDFromCents(500001)},
		{ID: "b529-dep-2", Date: "2018-06-01", ToAccount: "backend-529-alex-1", Amount: planning.USDFromCents(300002)},
	} {
		if _, err := h.SaveInvestmentFlow(ctx, flow); err != nil {
			t.Fatal(err)
		}
	}
	rev2, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Revision: rev1.Revision,
		Account: planning.InvestmentAccount{
			ID:          "backend-529-alex-1",
			Name:        "Backend Alex 529",
			Owners:      []string{"Juniper"},
			Institution: "Birch State 529",
			Kind:        "529",
			Beneficiary: "Alex",
			OpenedOn:    "2011-07-01",
			AsOf:        "2026-07-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(1000007)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:                "backend-529-blair-1",
			Name:              "Backend Blair 529",
			Owners:            []string{"Juniper"},
			Institution:       "Birch State 529",
			Kind:              "529",
			Beneficiary:       "Blair",
			OpenedOn:          "2011-07-01",
			AsOf:              "2026-07-01",
			Balance:           planning.KnownBalance(planning.USDFromCents(600000)),
			ContributionBasis: func() *planning.USD { v := planning.USDFromCents(500000); return &v }(),
		},
	}); err != nil {
		t.Fatal(err)
	}

	rate22 := 2200
	sameBen := true
	age25 := 25
	seasoned := planning.USDFromCents(600000)
	comp := planning.USDFromCents(1000000)
	zero := planning.USDFromCents(0)
	bal := planning.USDFromCents(1000007)
	basis := planning.USDFromCents(800003)

	inlineRes, err := planning.Compare529Funding(ctx, planning.Education529ComparisonRequest{
		AsOf:                   "2026-07-01",
		OpeningBalance:         &bal,
		OpeningBasis:           &basis,
		Years:                  []planning.Education529YearInput{},
		OrdinaryFederalRateBps: &rate22,
		Rollover: &planning.Education529RolloverInput{
			AccountOpenedOn:                  "2011-07-01",
			SameBeneficiarySinceOpening:      &sameBen,
			BeneficiaryAgeAtYearEnd:          &age25,
			SeasonedBalance:                  &seasoned,
			BeneficiaryCompensation:          &comp,
			TraditionalContributionsThisYear: &zero,
			RothContributionsThisYear:        &zero,
			PriorRolloversThisYear:           &zero,
			PriorLifetimeRollovers:           &zero,
		},
	})
	if err != nil || inlineRes.Status != "complete" {
		t.Fatalf("inline Compare529Funding failed: %+v (%v)", inlineRes, err)
	}

	savedReq := planning.Education529ComparisonRequest{
		AccountID:              "backend-529-alex-1",
		Years:                  []planning.Education529YearInput{},
		OrdinaryFederalRateBps: &rate22,
		Rollover: &planning.Education529RolloverInput{
			SameBeneficiarySinceOpening:      &sameBen,
			BeneficiaryAgeAtYearEnd:          &age25,
			SeasonedBalance:                  &seasoned,
			BeneficiaryCompensation:          &comp,
			TraditionalContributionsThisYear: &zero,
			RothContributionsThisYear:        &zero,
			PriorRolloversThisYear:           &zero,
			PriorLifetimeRollovers:           &zero,
		},
	}
	goRes, err := h.Compare529Funding(ctx, savedReq)
	if err != nil {
		t.Fatalf("backend Compare529Funding failed: %v", err)
	}
	wantSoloAcct := &planning.Education529AccountSource{
		AccountID:       "backend-529-alex-1",
		Revision:        rev2.Revision,
		AsOf:            "2026-07-01",
		StatementAsOf:   "2026-07-01",
		BalanceSource:   "account",
		BasisSource:     "ledger",
		OpenedOnSource:  "account",
		BasisAnchorDate: "2011-07-01",
		Beneficiary:     "Alex",
	}
	if !reflect.DeepEqual(goRes.Account, wantSoloAcct) {
		t.Fatalf("backend solo 529 provenance mismatch:\ngot:  %+v\nwant: %+v", goRes.Account, wantSoloAcct)
	}
	goWithoutAcct := goRes
	goWithoutAcct.Account = nil
	if !reflect.DeepEqual(goWithoutAcct, inlineRes) {
		t.Fatalf("backend Compare529Funding Go/inline mismatch:\ngo=%+v\ninline=%+v", goWithoutAcct, inlineRes)
	}

	reqJSON, err := json.Marshal(savedReq)
	if err != nil {
		t.Fatal(err)
	}
	cliRaw := operationResult(t, c, string(reqJSON), "ops", "compare-529-funding")
	var cliRes planning.Education529ComparisonResult
	if err := json.Unmarshal(cliRaw, &cliRes); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cliRes, goRes) {
		t.Fatalf("backend compare-529-funding CLI/Go mismatch:\ncli=%+v\ngo=%+v", cliRes, goRes)
	}

	// Add a sibling 529 for Alex (case-insensitive) plus an archived sibling, then re-verify Go/CLI parity.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "backend-529-alex-2",
			Name:        "Backend Alex Sibling 529",
			Owners:      []string{"Juniper"},
			Institution: "Cedar 529",
			Kind:        "529",
			Beneficiary: "alex",
			AsOf:        "2026-07-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(400000)),
		},
	}); err != nil {
		t.Fatal(err)
	}
	arch529, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "backend-529-alex-archived",
			Name:        "Archived Alex 529",
			Owners:      []string{"Juniper"},
			Institution: "Cedar 529",
			Kind:        "529",
			Beneficiary: "Alex",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ArchiveInvestmentAccount(ctx, "backend-529-alex-archived", arch529.Revision); err != nil {
		t.Fatal(err)
	}

	goShared, err := h.Compare529Funding(ctx, savedReq)
	if err != nil {
		t.Fatal(err)
	}
	if goShared.Status != "complete" || goShared.Account == nil ||
		!reflect.DeepEqual(goShared.Account.SiblingBeneficiaryAccountIDs, []string{"backend-529-alex-2"}) ||
		!strings.Contains(goShared.Account.SharedBeneficiaryWarning, "$35,000.00") {
		t.Fatalf("backend shared-beneficiary provenance mismatch: %+v", goShared.Account)
	}
	cliSharedRaw := operationResult(t, c, string(reqJSON), "ops", "compare-529-funding")
	var cliShared planning.Education529ComparisonResult
	if err := json.Unmarshal(cliSharedRaw, &cliShared); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cliShared, goShared) {
		t.Fatalf("backend shared compare-529-funding CLI/Go mismatch:\ncli=%+v\ngo=%+v", cliShared, goShared)
	}

	// Non-529 accounts reject beneficiary across all backends in Go and CLI.
	for _, kind := range []string{"brokerage", "hsa"} {
		_, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          "backend-bad-ben-" + kind,
				Name:        "Bad Beneficiary " + kind,
				Owners:      []string{"Juniper"},
				Institution: "Birch",
				Kind:        kind,
				Beneficiary: "Alex",
			},
		})
		if !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for %s beneficiary, got %v", kind, err)
		}
		if ptr, ok := planning.InputPointer(err); !ok || ptr != "/account/beneficiary" {
			t.Fatalf("expected /account/beneficiary for %s, got %q (%v)", kind, ptr, ok)
		}

		body := fmt.Sprintf(`{"account":{"id":"backend-bad-cli-%s","name":"Bad %s","owners":["Juniper"],"institution":"Birch","kind":%q,"beneficiary":"Alex","balance":{"status":"unknown"}}}`, kind, kind, kind)
		out, err := c.call(body, "--json", "ops", "save-investment-account")
		var env envelope
		if err == nil || json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "invalid_input" || env.Error.Pointer != "/account/beneficiary" {
			t.Fatalf("CLI %s beneficiary: expected invalid_input at /account/beneficiary, got %s (%v)", kind, out, err)
		}
	}
}

func checkHSAReceiptBackendParity(t *testing.T, c cliTest, h *planning.Household) {
	t.Helper()
	ctx := t.Context()

	// Create one HSA account with openedOn and one without openedOn to verify IRC §223(d)(2) across all backends.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "backend-hsa-shoebox", Name: "Backend Shoebox HSA", Kind: "hsa", Institution: "Example HSA",
			Owners: []string{"Juniper"}, OpenedOn: "2020-03-15", AsOf: "2026-01-01",
			Balance: planning.KnownBalance(planning.USDFromCents(2000000)),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "backend-hsa-no-open", Name: "Backend Undated HSA", Kind: "hsa", Institution: "Example HSA",
			Owners: []string{"Juniper"}, AsOf: "2026-01-01",
			Balance: planning.KnownBalance(planning.USDFromCents(500000)),
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Missing openedOn and openedOn - 1d cliff both return invalid_input with exact RFC 6901 pointers.
	for _, tc := range []struct {
		body, pointer string
	}{
		{`{"receipt":{"id":"rx-no-open","hsaAccountId":"backend-hsa-no-open","serviceDate":"2026-01-10","provider":"Clinic","amount":{"currency":"USD","amount":"100.00"}}}`, "/receipt/hsaAccountId"},
		{`{"receipt":{"id":"rx-pre-open","hsaAccountId":"backend-hsa-shoebox","serviceDate":"2020-03-14","provider":"Clinic","amount":{"currency":"USD","amount":"100.00"}}}`, "/receipt/serviceDate"},
	} {
		out, err := c.call(tc.body, "--json", "ops", "save-hsa-receipt")
		var env envelope
		if err == nil || json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "invalid_input" || env.Error.Pointer != tc.pointer {
			t.Fatalf("expected invalid_input at %s, got %s (%v)", tc.pointer, out, err)
		}
	}

	// Save opening-day receipt via Go API (partial reimbursement: $1,200.55 - $200.55 = $1,000.00) and a second via CLI ($500.00).
	rx1Go, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
		Receipt: planning.HSAReceipt{
			ID:               "backend-rx-a",
			HSAAccountID:     "backend-hsa-shoebox",
			ServiceDate:      "2020-03-15",
			Provider:         "  Opening Day Dental  ",
			Amount:           planning.USDFromCents(120055),
			ReimbursedAmount: planning.USDFromCents(20055),
			ReimbursedOn:     "2020-04-01",
		},
	})
	if err != nil || rx1Go.Revision != "1" || rx1Go.UnreimbursedAmount.Cents() != 100000 || rx1Go.Receipt.Provider != "Opening Day Dental" {
		t.Fatalf("backend SaveHSAReceipt rx1 failed: %+v (%v)", rx1Go, err)
	}
	rx2JSON := operationResult(t, c, `{"receipt":{"id":"backend-rx-b","hsaAccountId":"backend-hsa-shoebox","serviceDate":"2022-08-10","provider":"Vision Clinic","amount":{"currency":"USD","amount":"500.00"}}}`, "ops", "save-hsa-receipt")
	var rx2CLI planning.HSAReceiptRecord
	if err := json.Unmarshal(rx2JSON, &rx2CLI); err != nil || rx2CLI.Revision != "1" || rx2CLI.UnreimbursedAmount.Cents() != 50000 {
		t.Fatalf("backend CLI save-hsa-receipt rx2 failed: %+v (%v)", rx2CLI, err)
	}
	rx3JSON := operationResult(t, c, `{"receipt":{"id":"backend-rx-c","hsaAccountId":"backend-hsa-shoebox","serviceDate":"2023-05-01","provider":"Archived Receipt","amount":{"currency":"USD","amount":"750.00"}}}`, "ops", "save-hsa-receipt")
	var rx3CLI planning.HSAReceiptRecord
	if err := json.Unmarshal(rx3JSON, &rx3CLI); err != nil || rx3CLI.Revision != "1" {
		t.Fatalf("backend CLI save-hsa-receipt rx3 failed: %+v (%v)", rx3CLI, err)
	}
	// Duplicate create and stale update return revision_conflict.
	for _, body := range []string{
		`{"receipt":{"id":"backend-rx-b","hsaAccountId":"backend-hsa-shoebox","serviceDate":"2022-08-10","provider":"Vision Clinic","amount":{"currency":"USD","amount":"500.00"}}}`,
		`{"revision":9,"receipt":{"id":"backend-rx-b","hsaAccountId":"backend-hsa-shoebox","serviceDate":"2022-08-10","provider":"Vision Clinic","amount":{"currency":"USD","amount":"500.00"}}}`,
	} {
		out, err := c.call(body, "--json", "ops", "save-hsa-receipt")
		var env envelope
		if err == nil || json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "revision_conflict" {
			t.Fatalf("expected revision_conflict for %s, got %s (%v)", body, out, err)
		}
	}
	// Archive rx3 (rev 1 -> 2) and verify active vs includeArchived listing parity across Go and CLI.
	archJSON := operationResult(t, c, `{"id":"backend-rx-c","revision":1}`, "ops", "archive-hsa-receipt")
	var archCLI planning.HSAReceiptRecord
	if err := json.Unmarshal(archJSON, &archCLI); err != nil || archCLI.Revision != "2" || !archCLI.Receipt.Archived {
		t.Fatalf("backend archive-hsa-receipt failed: %+v (%v)", archCLI, err)
	}
	activeCLIJSON := operationResult(t, c, `{"hsaAccountId":"backend-hsa-shoebox"}`, "ops", "list-hsa-receipts")
	var activeCLI []planning.HSAReceiptRecord
	if err := json.Unmarshal(activeCLIJSON, &activeCLI); err != nil {
		t.Fatal(err)
	}
	activeGo, err := h.ListHSAReceipts(ctx, planning.HSAReceiptFilter{HSAAccountID: "backend-hsa-shoebox"})
	if err != nil || !reflect.DeepEqual(activeCLI, activeGo) || len(activeGo) != 2 {
		t.Fatalf("backend active ListHSAReceipts mismatch: cli=%+v go=%+v err=%v", activeCLI, activeGo, err)
	}

	// Verify CompareHSAStrategy auto-sum ($1,000.00 + $500.00 = $1,500.00) and explicit $0.00 override parity in Go & CLI.
	startYear := 2026
	ownerAge := 60
	zero := planning.USDFromCents(0)
	qme := planning.USDFromCents(200000)
	hsaRet := 0.07
	ordRate := 0.22
	horRate := 0.22
	autoGo, err := h.CompareHSAStrategy(ctx, planning.HSAStrategyComparisonRequest{
		HSAAccountID:                   "backend-hsa-shoebox",
		StartYear:                      &startYear,
		OwnerAge:                       &ownerAge,
		HorizonYears:                   5,
		AnnualEmployerContribution:     &zero,
		AnnualEmployeeContribution:     &zero,
		AnnualQualifiedMedicalExpenses: &qme,
		HSAAnnualReturn:                &hsaRet,
		AlternativeAnnualReturn:        0.07,
		AlternativeAnnualYieldRate:     0.02,
		AlternativeYieldTaxKind:        "qualified_dividend",
		CurrentOrdinaryMarginalRate:    &ordRate,
		LongTermCapitalGainsRate:       0.15,
		HorizonOrdinaryMarginalRate:    &horRate,
		TerminalWithdrawalKind:         "shoebox_then_nonqualified",
	})
	if err != nil || autoGo.Status != "complete" || autoGo.InvestAndDefer == nil || autoGo.InvestAndDefer.UnreimbursedReceipts.Cents() != 1150000 {
		t.Fatalf("backend auto-sum CompareHSAStrategy failed: %+v (%v)", autoGo, err)
	}
	autoCLIJSON := operationResult(t, c, `{"hsaAccountId":"backend-hsa-shoebox","startYear":2026,"ownerAge":60,"horizonYears":5,"annualEmployerContribution":{"currency":"USD","amount":"0.00"},"annualEmployeeContribution":{"currency":"USD","amount":"0.00"},"annualQualifiedMedicalExpenses":{"currency":"USD","amount":"2000.00"},"hsaAnnualReturn":0.07,"alternativeAnnualReturn":0.07,"alternativeAnnualYieldRate":0.02,"alternativeYieldTaxKind":"qualified_dividend","currentOrdinaryMarginalRate":0.22,"longTermCapitalGainsRate":0.15,"horizonOrdinaryMarginalRate":0.22,"terminalWithdrawalKind":"shoebox_then_nonqualified"}`, "ops", "compare-hsa-strategy")
	var autoCLI planning.HSAStrategyComparisonResult
	if err := json.Unmarshal(autoCLIJSON, &autoCLI); err != nil || !reflect.DeepEqual(autoCLI, autoGo) {
		t.Fatalf("backend auto-sum CLI/Go mismatch: cli=%+v go=%+v err=%v", autoCLI, autoGo, err)
	}

	zeroOverride := planning.USDFromCents(0)
	zeroGo, err := h.CompareHSAStrategy(ctx, planning.HSAStrategyComparisonRequest{
		HSAAccountID:                   "backend-hsa-shoebox",
		StartYear:                      &startYear,
		OwnerAge:                       &ownerAge,
		HorizonYears:                   5,
		ExistingUnreimbursedReceipts:   &zeroOverride,
		AnnualEmployerContribution:     &zero,
		AnnualEmployeeContribution:     &zero,
		AnnualQualifiedMedicalExpenses: &qme,
		HSAAnnualReturn:                &hsaRet,
		AlternativeAnnualReturn:        0.07,
		AlternativeAnnualYieldRate:     0.02,
		AlternativeYieldTaxKind:        "qualified_dividend",
		CurrentOrdinaryMarginalRate:    &ordRate,
		LongTermCapitalGainsRate:       0.15,
		HorizonOrdinaryMarginalRate:    &horRate,
		TerminalWithdrawalKind:         "shoebox_then_nonqualified",
	})
	if err != nil || zeroGo.Status != "complete" || zeroGo.InvestAndDefer == nil || zeroGo.InvestAndDefer.UnreimbursedReceipts.Cents() != 1000000 {
		t.Fatalf("backend $0.00 override CompareHSAStrategy failed: %+v (%v)", zeroGo, err)
	}
	zeroCLIJSON := operationResult(t, c, `{"hsaAccountId":"backend-hsa-shoebox","startYear":2026,"ownerAge":60,"horizonYears":5,"existingUnreimbursedReceipts":{"currency":"USD","amount":"0.00"},"annualEmployerContribution":{"currency":"USD","amount":"0.00"},"annualEmployeeContribution":{"currency":"USD","amount":"0.00"},"annualQualifiedMedicalExpenses":{"currency":"USD","amount":"2000.00"},"hsaAnnualReturn":0.07,"alternativeAnnualReturn":0.07,"alternativeAnnualYieldRate":0.02,"alternativeYieldTaxKind":"qualified_dividend","currentOrdinaryMarginalRate":0.22,"longTermCapitalGainsRate":0.15,"horizonOrdinaryMarginalRate":0.22,"terminalWithdrawalKind":"shoebox_then_nonqualified"}`, "ops", "compare-hsa-strategy")
	var zeroCLI planning.HSAStrategyComparisonResult
	if err := json.Unmarshal(zeroCLIJSON, &zeroCLI); err != nil || !reflect.DeepEqual(zeroCLI, zeroGo) {
		t.Fatalf("backend $0.00 override CLI/Go mismatch: cli=%+v go=%+v err=%v", zeroCLI, zeroGo, err)
	}
}

func TestSocialSecurityClaimingAcrossStores(t *testing.T) {
	ctx := t.Context()

	loadClaimingPlan := func(deathYearB float64) planning.Plan {
		t.Helper()
		rawFixture, err := os.ReadFile(filepath.Join("..", "..", "examples", "baseline-income-tax.json"))
		if err != nil {
			t.Fatal(err)
		}
		var wrap struct {
			Plan planning.Plan `json:"plan"`
		}
		if err := json.Unmarshal(rawFixture, &wrap); err != nil {
			t.Fatal(err)
		}
		plan := wrap.Plan
		plan.HouseholdRMD.FirstCalendarYear = 2026
		plan.HouseholdRMD.FilingStatus = planning.FilingStatusMarriedJoint
		plan.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
			TaxpayerBirthDates: []string{"1964-01-02", "1964-01-02"},
		}
		nameA, nameB := "A", "B"
		age62 := 62.0
		zero := planning.USDFromCents(0)
		notWorking := planning.EarnersWorkStatusKindNotWorking
		plan.Earners = []planning.Earner{
			{Name: &nameA, Age: age62, RetirementAge: &age62, AnnualSalary: &zero, WorkStatus: &notWorking},
			{Name: &nameB, Age: age62, RetirementAge: &age62, AnnualSalary: &zero, WorkStatus: &notWorking},
		}
		e0, e1 := planning.Integer(0), planning.Integer(1)
		plan.SocialSecurity = []planning.SocialSecurity{
			{EarnerIndex: &e0, StartAge: 67, MonthlyAmount: planning.USDFromCents(300000)},
			{EarnerIndex: &e1, StartAge: 67, MonthlyAmount: planning.USDFromCents(100000)},
		}
		plan.LifeEvents = []planning.LifeEvent{
			{Type: planning.LifeEventsTypeKindEarnerDeath, EarnerIndex: 0, Year: 18},
			{Type: planning.LifeEventsTypeKindEarnerDeath, EarnerIndex: 1, Year: deathYearB},
		}
		return plan
	}

	pia := func(cents int64) *planning.USD { v := planning.USDFromCents(cents); return &v }
	goldenSpouses := []planning.SocialSecurityClaimingSpouse{
		{BirthDate: "1964-01-02", MonthlyPIA: pia(300000), DeathMonth: "2044-01"},
		{BirthDate: "1964-01-02", MonthlyPIA: pia(100000), DeathMonth: "2055-01"},
	}
	shortSpouses := []planning.SocialSecurityClaimingSpouse{
		{BirthDate: "1964-01-02", MonthlyPIA: pia(300000), DeathMonth: "2044-01"},
		{BirthDate: "1964-01-02", MonthlyPIA: pia(100000), DeathMonth: "2045-02"},
	}
	keyPairs := []planning.SocialSecurityClaimPair{
		{AAgeMonths: 744, BAgeMonths: 744},
		{AAgeMonths: 840, BAgeMonths: 744},
		{AAgeMonths: 840, BAgeMonths: 792},
	}

	type parityCase struct {
		name      string
		inlineReq planning.SocialSecurityClaimingRequest
		savedReq  planning.SocialSecurityClaimingRequest
	}
	cases := []parityCase{
		{
			name:      "full-grid-r0",
			inlineReq: planning.SocialSecurityClaimingRequest{Spouses: goldenSpouses},
			savedReq:  planning.SocialSecurityClaimingRequest{Scenario: "baseline"},
		},
		{
			name: "discounted-r003",
			inlineReq: planning.SocialSecurityClaimingRequest{
				Spouses:                goldenSpouses,
				ClaimPairs:             keyPairs,
				AnnualRealDiscountRate: 0.03,
			},
			savedReq: planning.SocialSecurityClaimingRequest{
				Scenario:               "baseline",
				ClaimPairs:             keyPairs,
				AnnualRealDiscountRate: 0.03,
			},
		},
		{
			name: "short-longevity-null-breakeven",
			inlineReq: planning.SocialSecurityClaimingRequest{
				Spouses:    shortSpouses,
				ClaimPairs: []planning.SocialSecurityClaimPair{{AAgeMonths: 840, BAgeMonths: 744}},
			},
			savedReq: planning.SocialSecurityClaimingRequest{
				Scenario:   "short",
				ClaimPairs: []planning.SocialSecurityClaimPair{{AAgeMonths: 840, BAgeMonths: 744}},
			},
		},
	}

	// Establish canonical inline Go + CLI bytes once so every backend matches both inline and each other byte-for-byte.
	refCLI := isolatedCLI(t)
	canonicalGo := make(map[string][]byte, len(cases))
	canonicalCLI := make(map[string]string, len(cases))
	for _, tc := range cases {
		res, err := planning.CompareSocialSecurityClaiming(ctx, tc.inlineReq)
		if err != nil || res.Status != "complete" {
			t.Fatalf("%s inline failed: %+v (%v)", tc.name, res, err)
		}
		goBytes, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		canonicalGo[tc.name] = goBytes

		inlineBody, err := json.Marshal(tc.inlineReq)
		if err != nil {
			t.Fatal(err)
		}
		canonicalCLI[tc.name] = refCLI.must(string(inlineBody), "--json", "ops", "compare-social-security-claiming")
	}

	baselinePlan := loadClaimingPlan(29)
	shortPlan := loadClaimingPlan(19 + 1.0/12.0) // 2026-01 + 229 months = 2045-02
	delayedPlan := loadClaimingPlan(29)
	delayedPlan.SocialSecurity[0].StartAge = 70

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			c := isolatedCLI(t)
			var target string
			var h *planning.Household
			var err error
			switch backend {
			case "memory":
				store := memory.New()
				defer store.Close()
				var suffix [6]byte
				rand.Read(suffix[:])
				scheme := "ssclaim" + hex.EncodeToString(suffix[:])
				target = scheme + "://household"
				if err := planning.RegisterStore(scheme, func(context.Context, string) (household.Store, error) { return borrowed{store}, nil }); err != nil {
					t.Fatal(err)
				}
				h, err = planning.WithStore(borrowed{store})
			case "sqlite":
				target = filepath.Join(t.TempDir(), "claiming.sqlite")
				h, err = planning.Open(ctx, target)
			case "postgres":
				target = disposablePostgres(t)
				h, err = planning.Open(ctx, target)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			t.Setenv("PLANFI_DB", target)

			if _, err := h.CreateScenario(ctx, "baseline", baselinePlan); err != nil {
				t.Fatal(err)
			}
			if _, err := h.CreateScenario(ctx, "short", shortPlan); err != nil {
				t.Fatal(err)
			}
			if _, err := h.CreateScenario(ctx, "delayed", delayedPlan); err != nil {
				t.Fatal(err)
			}

			for _, tc := range cases {
				got, err := h.CompareSocialSecurityClaiming(ctx, tc.savedReq)
				if err != nil {
					t.Fatalf("%s/%s Go failed: %v", backend, tc.name, err)
				}
				gotGoBytes, err := json.Marshal(got)
				if err != nil {
					t.Fatal(err)
				}
				if string(gotGoBytes) != string(canonicalGo[tc.name]) {
					t.Fatalf("%s/%s Go JSON differs from canonical inline:\ngot:  %s\nwant: %s", backend, tc.name, gotGoBytes, canonicalGo[tc.name])
				}

				savedBody, err := json.Marshal(tc.savedReq)
				if err != nil {
					t.Fatal(err)
				}
				gotCLI := c.must(string(savedBody), "--json", "ops", "compare-social-security-claiming")
				if gotCLI != canonicalCLI[tc.name] {
					t.Fatalf("%s/%s CLI JSON differs from canonical inline:\ngot:  %s\nwant: %s", backend, tc.name, gotCLI, canonicalCLI[tc.name])
				}
			}

			// Verify explicit breakeven fields on the discounted and short-longevity cases.
			disc, err := h.CompareSocialSecurityClaiming(ctx, cases[1].savedReq)
			if err != nil {
				t.Fatal(err)
			}
			for i, want := range []string{"2026-01", "2051-08", "2052-02"} {
				if disc.Pairs[i].BreakEvenVsEarliestMonth == nil || *disc.Pairs[i].BreakEvenVsEarliestMonth != want {
					t.Fatalf("%s discounted pair %d breakeven = %v, want %q", backend, i, disc.Pairs[i].BreakEvenVsEarliestMonth, want)
				}
			}
			shortRes, err := h.CompareSocialSecurityClaiming(ctx, cases[2].savedReq)
			if err != nil || shortRes.Pairs[0].BreakEvenVsEarliestMonth != nil {
				t.Fatalf("%s short-longevity breakeven = %v (%v), want nil", backend, shortRes.Pairs[0].BreakEvenVsEarliestMonth, err)
			}

			// Verify missing and invalid saved scenarios behave identically across stores.
			if _, err := h.CompareSocialSecurityClaiming(ctx, planning.SocialSecurityClaimingRequest{Scenario: "missing"}); !errors.Is(err, planning.ErrScenarioNotFound) {
				t.Fatalf("%s expected ErrScenarioNotFound, got %v", backend, err)
			}
			if out, err := c.call(`{"scenario":"missing"}`, "--json", "ops", "compare-social-security-claiming"); err == nil {
				t.Fatalf("%s expected CLI error for missing scenario, got %s", backend, out)
			} else {
				var env envelope
				if json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "not_found" || env.Error.Pointer != "/scenario" {
					t.Fatalf("%s expected not_found at /scenario, got %s", backend, out)
				}
			}
			if _, err := h.CompareSocialSecurityClaiming(ctx, planning.SocialSecurityClaimingRequest{Scenario: "delayed"}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("%s expected ErrInvalidInput for delayed scenario, got %v", backend, err)
			}
			if out, err := c.call(`{"scenario":"delayed"}`, "--json", "ops", "compare-social-security-claiming"); err == nil {
				t.Fatalf("%s expected CLI error for delayed scenario, got %s", backend, out)
			} else {
				var env envelope
				if json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "invalid_input" || env.Error.Pointer != "/scenario" {
					t.Fatalf("%s expected invalid_input at /scenario, got %s", backend, out)
				}
			}

			// Stored scenario remains unmutated at revision 1 after read-only comparisons.
			stored, err := h.GetScenario(ctx, "baseline")
			if err != nil || stored.Revision != "1" {
				t.Fatalf("%s stored scenario mutated: rev=%s err=%v", backend, stored.Revision, err)
			}
		})
	}
}

func checkDebtPayoffAndMortgageRefinanceBackendParity(t *testing.T, c cliTest, h *planning.Household) {
	t.Helper()
	ctx := t.Context()

	// 1. Persist optional contractual terms on saved LenderLoan records across memory, SQLite, and PostgreSQL.
	cardLoan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:                "backend-card-high",
		Date:              "2026-01-01",
		Principal:         planning.USDFromCents(500007),
		DefaultAPR:        new(0.24),
		DefaultMinPayment: new(planning.USDFromCents(15007)),
	})
	if err != nil || cardLoan.DefaultAPR == nil || *cardLoan.DefaultAPR != 0.24 || cardLoan.DefaultMinPayment == nil || cardLoan.DefaultMinPayment.Cents() != 15007 {
		t.Fatalf("backend SaveLenderLoan card defaults failed: %+v (%v)", cardLoan, err)
	}
	mortLoan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:                 "backend-mortgage",
		Date:               "2026-01-01",
		Principal:          planning.USDFromCents(30000007),
		DefaultAPR:         new(0.07),
		OriginalTermMonths: new(264),
		MonthlyPI:          new(planning.USDFromCents(223500)),
		PMI:                &planning.MortgagePMIQuote{Monthly: planning.USDFromCents(18000), Months: 36},
	})
	if err != nil || mortLoan.DefaultAPR == nil || *mortLoan.DefaultAPR != 0.07 ||
		mortLoan.OriginalTermMonths == nil || *mortLoan.OriginalTermMonths != 264 ||
		mortLoan.MonthlyPI == nil || mortLoan.MonthlyPI.Cents() != 223500 ||
		mortLoan.PMI == nil || mortLoan.PMI.Monthly.Cents() != 18000 || mortLoan.PMI.Months != 36 {
		t.Fatalf("backend SaveLenderLoan mortgage defaults failed: %+v (%v)", mortLoan, err)
	}
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:        "backend-bare-loan",
		Date:      "2026-01-01",
		Principal: planning.USDFromCents(100000),
	}); err != nil {
		t.Fatal(err)
	}

	// Verify list-lender-loans and loan-register round-trip the persisted contractual terms via CLI JSON.
	regRaw := operationResult(t, c, `{"loanId":"backend-mortgage","date":"2026-01-31"}`, "ops", "loan-register")
	var reg planning.LoanRegisterReport
	if err := json.Unmarshal(regRaw, &reg); err != nil {
		t.Fatal(err)
	}
	if reg.Loan.DefaultAPR == nil || *reg.Loan.DefaultAPR != 0.07 ||
		reg.Loan.OriginalTermMonths == nil || *reg.Loan.OriginalTermMonths != 264 ||
		reg.Loan.MonthlyPI == nil || reg.Loan.MonthlyPI.Cents() != 223500 ||
		reg.Loan.PMI == nil || reg.Loan.PMI.Monthly.Cents() != 18000 || reg.Loan.PMI.Months != 36 {
		t.Fatalf("backend loan-register dropped contractual terms: %+v", reg.Loan)
	}

	// 2. CompareDebtPayoff: default inheritance, explicit override precedence, Go/CLI/inline parity, and missing-term rejection.
	debtInline, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: planning.USDFromCents(20000),
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "backend-card-high", Balance: planning.USDFromCents(500007), APR: 0.24, MinPayment: planning.USDFromCents(15007)},
			{ID: "backend-auto-inline", Balance: planning.USDFromCents(200000), APR: 0.06, MinPayment: planning.USDFromCents(10000)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	debtGo, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: planning.USDFromCents(20000),
		SavedLoans:          []planning.SavedDebtPayoffSelection{{LoanID: "backend-card-high"}},
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "backend-auto-inline", Balance: planning.USDFromCents(200000), APR: 0.06, MinPayment: planning.USDFromCents(10000)},
		},
	})
	if err != nil || !reflect.DeepEqual(debtGo, debtInline) {
		t.Fatalf("backend CompareDebtPayoff inherited Go/inline mismatch: err=%v\ngo=%+v\ninline=%+v", err, debtGo, debtInline)
	}
	debtCLIRaw := operationResult(t, c, `{
		"asOf":"2026-01-31",
		"extraMonthlyPayment":{"currency":"USD","amount":"200.00"},
		"savedLoans":[{"loanId":"backend-card-high"}],
		"inlineLoans":[{"id":"backend-auto-inline","balance":{"currency":"USD","amount":"2000.00"},"apr":0.06,"minPayment":{"currency":"USD","amount":"100.00"}}]
	}`, "ops", "compare-debt-payoff")
	var debtCLI planning.CompareDebtPayoffReport
	if err := json.Unmarshal(debtCLIRaw, &debtCLI); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(debtCLI, debtGo) {
		t.Fatalf("backend compare-debt-payoff CLI/Go mismatch:\ncli=%+v\ngo=%+v", debtCLI, debtGo)
	}

	// Request override precedence on saved loan (override APR to 0.00 and minPayment to $500.07).
	debtOverrideGo, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: planning.USDFromCents(0),
		SavedLoans: []planning.SavedDebtPayoffSelection{
			{LoanID: "backend-card-high", APR: new(0.0), MinPayment: new(planning.USDFromCents(500007))},
		},
	})
	if err != nil || debtOverrideGo.Baseline.Status != planning.DebtPayoffPaidOff || *debtOverrideGo.Baseline.MonthsToDebtFree != 1 || debtOverrideGo.Baseline.TotalInterestPaid.Cents() != 0 {
		t.Fatalf("backend CompareDebtPayoff override failed: %+v (%v)", debtOverrideGo, err)
	}

	// Missing terms on bare saved loan return invalid_input at exact pointers over CLI JSON.
	for _, tc := range []struct {
		body, pointer string
	}{
		{`{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"0.00"},"savedLoans":[{"loanId":"backend-bare-loan","minPayment":{"currency":"USD","amount":"50.00"}}]}`, "/savedLoans/0/apr"},
		{`{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"0.00"},"savedLoans":[{"loanId":"backend-bare-loan","apr":0.05}]}`, "/savedLoans/0/minPayment"},
	} {
		out, err := c.call(tc.body, "--json", "ops", "compare-debt-payoff")
		var env envelope
		if err == nil || json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "invalid_input" || env.Error.Pointer != tc.pointer {
			t.Fatalf("expected compare-debt-payoff invalid_input at %s, got %s (%v)", tc.pointer, out, err)
		}
	}

	// 3. CompareMortgageRefinance: default inheritance, override precedence, Go/CLI/inline parity, and missing-term rejection.
	zeroPMI := &planning.MortgagePMIQuote{Monthly: planning.USD{}, Months: 0}
	refiInline, err := planning.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
		AsOf:                   "2026-01-31",
		CurrentBalance:         new(planning.USDFromCents(30000007)),
		CurrentAnnualRate:      new(0.07),
		CurrentRemainingMonths: new(264),
		CurrentMonthlyPI:       new(planning.USDFromCents(223500)),
		NewAnnualRate:          0.0575,
		NewTermMonths:          360,
		ClosingCostMode:        "upfront_cash",
		ClosingCosts:           planning.USDFromCents(500000),
		DiscountPoints:         new(planning.USDFromCents(100000)),
		CurrentPMI:             &planning.MortgagePMIQuote{Monthly: planning.USDFromCents(18000), Months: 36},
		NewPMI:                 zeroPMI,
		HorizonMonths:          60,
	})
	if err != nil || refiInline.Status != "complete" {
		t.Fatalf("inline CompareMortgageRefinance failed: %+v (%v)", refiInline, err)
	}
	refiGo, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
		AsOf:            "2026-01-31",
		LoanID:          "backend-mortgage",
		NewAnnualRate:   0.0575,
		NewTermMonths:   360,
		ClosingCostMode: "upfront_cash",
		ClosingCosts:    planning.USDFromCents(500000),
		DiscountPoints:  new(planning.USDFromCents(100000)),
		NewPMI:          zeroPMI,
		HorizonMonths:   60,
	})
	if err != nil || refiGo.Status != "complete" {
		t.Fatalf("backend Household.CompareMortgageRefinance failed: %+v (%v)", refiGo, err)
	}
	if rec, ok := refiGo.RecordedPrincipal.Value(); !ok || rec.Cents() != 30000007 {
		t.Fatalf("expected known recordedPrincipal $300,000.07, got %+v", refiGo.RecordedPrincipal)
	}
	wantRefiSaved := refiInline
	wantRefiSaved.RecordedPrincipal = planning.KnownBalance(planning.USDFromCents(30000007))
	if !reflect.DeepEqual(refiGo, wantRefiSaved) {
		t.Fatalf("backend CompareMortgageRefinance Go/inline mismatch:\ngo=%+v\nwant=%+v", refiGo, wantRefiSaved)
	}

	refiCLIRaw := operationResult(t, c, `{
		"asOf":"2026-01-31",
		"loanId":"backend-mortgage",
		"newAnnualRate":0.0575,
		"newTermMonths":360,
		"closingCostMode":"upfront_cash",
		"closingCosts":{"currency":"USD","amount":"5000.00"},
		"discountPoints":{"currency":"USD","amount":"1000.00"},
		"newPMI":{"monthly":{"currency":"USD","amount":"0.00"},"months":0},
		"horizonMonths":60
	}`, "ops", "compare-mortgage-refinance")
	var refiCLI planning.MortgageRefinanceResult
	if err := json.Unmarshal(refiCLIRaw, &refiCLI); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(refiCLI, refiGo) {
		t.Fatalf("backend compare-mortgage-refinance CLI/Go mismatch:\ncli=%+v\ngo=%+v", refiCLI, refiGo)
	}

	// Override currentPMI to zero via request takes precedence over saved $180/36m PMI.
	refiOverride, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
		AsOf:            "2026-01-31",
		LoanID:          "backend-mortgage",
		NewAnnualRate:   0.0575,
		NewTermMonths:   360,
		ClosingCostMode: "upfront_cash",
		ClosingCosts:    planning.USDFromCents(500000),
		DiscountPoints:  new(planning.USDFromCents(100000)),
		CurrentPMI:      zeroPMI,
		NewPMI:          zeroPMI,
		HorizonMonths:   60,
	})
	if err != nil || refiOverride.Status != "complete" || refiOverride.Keep.TotalPMI.Cents() != 0 {
		t.Fatalf("backend CompareMortgageRefinance PMI override failed: %+v (%v)", refiOverride, err)
	}

	// Seasoned mortgage: elapsed calendar months reduce inherited originalTermMonths and pmi.months across all stores.
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:                 "backend-seasoned-mortgage",
		Date:               "2020-01-01",
		Principal:          planning.USDFromCents(28000007),
		DefaultAPR:         new(0.07),
		OriginalTermMonths: new(360),
		PMI:                &planning.MortgagePMIQuote{Monthly: planning.USDFromCents(18000), Months: 84},
	}); err != nil {
		t.Fatal(err)
	}
	seasonedInline, err := planning.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
		AsOf:                   "2025-01-01",
		CurrentBalance:         new(planning.USDFromCents(28000007)),
		CurrentAnnualRate:      new(0.07),
		CurrentRemainingMonths: new(300),
		NewAnnualRate:          0.0575,
		NewTermMonths:          360,
		ClosingCostMode:        "upfront_cash",
		ClosingCosts:           planning.USDFromCents(600000),
		CurrentPMI:             &planning.MortgagePMIQuote{Monthly: planning.USDFromCents(18000), Months: 24},
		NewPMI:                 zeroPMI,
		HorizonMonths:          60,
	})
	if err != nil || seasonedInline.Status != "complete" {
		t.Fatalf("inline seasoned CompareMortgageRefinance failed: %+v (%v)", seasonedInline, err)
	}
	seasonedGo, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
		AsOf:            "2025-01-01",
		LoanID:          "backend-seasoned-mortgage",
		NewAnnualRate:   0.0575,
		NewTermMonths:   360,
		ClosingCostMode: "upfront_cash",
		ClosingCosts:    planning.USDFromCents(600000),
		NewPMI:          zeroPMI,
		HorizonMonths:   60,
	})
	if err != nil || seasonedGo.Status != "complete" {
		t.Fatalf("backend seasoned CompareMortgageRefinance failed: %+v (%v)", seasonedGo, err)
	}
	wantSeasoned := seasonedInline
	wantSeasoned.RecordedPrincipal = planning.KnownBalance(planning.USDFromCents(28000007))
	if !reflect.DeepEqual(seasonedGo, wantSeasoned) {
		t.Fatalf("backend seasoned CompareMortgageRefinance mismatch:\ngot=%+v\nwant=%+v", seasonedGo, wantSeasoned)
	}

	// Missing rate/term on bare saved loan and elapsed >= originalTermMonths return invalid_input at exact pointers over CLI JSON.
	for _, tc := range []struct {
		body, pointer string
	}{
		{`{"asOf":"2026-01-31","loanId":"backend-bare-loan","currentRemainingMonths":240,"newAnnualRate":0.055,"newTermMonths":240,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"4000.00"},"currentPMI":{"monthly":{"currency":"USD","amount":"0.00"},"months":0},"newPMI":{"monthly":{"currency":"USD","amount":"0.00"},"months":0},"horizonMonths":60}`, "/currentAnnualRate"},
		{`{"asOf":"2026-01-31","loanId":"backend-bare-loan","currentAnnualRate":0.065,"newAnnualRate":0.055,"newTermMonths":240,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"4000.00"},"currentPMI":{"monthly":{"currency":"USD","amount":"0.00"},"months":0},"newPMI":{"monthly":{"currency":"USD","amount":"0.00"},"months":0},"horizonMonths":60}`, "/currentRemainingMonths"},
		{`{"asOf":"2050-01-01","loanId":"backend-seasoned-mortgage","newAnnualRate":0.0575,"newTermMonths":360,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"6000.00"},"newPMI":{"monthly":{"currency":"USD","amount":"0.00"},"months":0},"horizonMonths":60}`, "/currentRemainingMonths"},
	} {
		out, err := c.call(tc.body, "--json", "ops", "compare-mortgage-refinance")
		var env envelope
		if err == nil || json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "invalid_input" || env.Error.Pointer != tc.pointer {
			t.Fatalf("expected compare-mortgage-refinance invalid_input at %s, got %s (%v)", tc.pointer, out, err)
		}
	}
}

func checkHouseholdChangesBackendParity(t *testing.T, c cliTest, h *planning.Household) {
	t.Helper()
	ctx := t.Context()

	// 1. Omitted since returns fullResyncRequired: true via both Go API and CLI JSON.
	goInitial, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	cliInitialRaw := operationResult(t, c, `{}`, "ops", "household-changes")
	var cliInitial planning.HouseholdChangesResult
	if err := json.Unmarshal(cliInitialRaw, &cliInitial); err != nil {
		t.Fatal(err)
	}
	if !goInitial.FullResyncRequired || !reflect.DeepEqual(goInitial, cliInitial) {
		t.Fatalf("initial household-changes mismatch:\ngo:  %+v\ncli: %+v", goInitial, cliInitial)
	}

	// 2. Repeat call with returned state yields empty change lists on memory, sqlite, and postgres.
	goRepeat, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &goInitial.State})
	if err != nil {
		t.Fatal(err)
	}
	repeatBody, err := json.Marshal(planning.HouseholdChangesRequest{Since: &goInitial.State})
	if err != nil {
		t.Fatal(err)
	}
	var cliRepeat planning.HouseholdChangesResult
	if err := json.Unmarshal(operationResult(t, c, string(repeatBody), "ops", "household-changes"), &cliRepeat); err != nil {
		t.Fatal(err)
	}
	if goRepeat.FullResyncRequired ||
		len(goRepeat.ChangedDomains) != 0 ||
		len(goRepeat.ChangedScenarioIDs) != 0 ||
		len(goRepeat.RemovedScenarioIDs) != 0 ||
		len(goRepeat.ChangedAccountIDs) != 0 ||
		len(goRepeat.RemovedAccountIDs) != 0 ||
		len(goRepeat.ChangedBudgetKeys) != 0 ||
		len(goRepeat.RemovedBudgetKeys) != 0 ||
		!reflect.DeepEqual(goRepeat, cliRepeat) {
		t.Fatalf("repeat household-changes mismatch:\ngo:  %+v\ncli: %+v", goRepeat, cliRepeat)
	}

	// 3. Targeted edits across budget, scenarios, and accounts return exact deltas.
	entryRev, err := h.SaveEntry(ctx, planning.Entry{
		ID: "sync-delta-entry", Name: "Sync Delta", Kind: planning.Expense, Frequency: planning.Once,
		StartDate: "2026-04-01", Amount: planning.USDFromCents(4567),
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.CreateScenario(ctx, "sync-delta-scen", testPlan()); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "sync-delta-acct", Name: "Sync Delta Acct", Kind: "brokerage",
			Owners: []string{"Juniper"}, Institution: "Example", AsOf: "2026-04-01",
			Balance: planning.KnownBalance(planning.USDFromCents(78900)),
		},
	}); err != nil {
		t.Fatal(err)
	}

	goDelta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &goRepeat.State})
	if err != nil {
		t.Fatal(err)
	}
	deltaBody, err := json.Marshal(planning.HouseholdChangesRequest{Since: &goRepeat.State})
	if err != nil {
		t.Fatal(err)
	}
	var cliDelta planning.HouseholdChangesResult
	if err := json.Unmarshal(operationResult(t, c, string(deltaBody), "ops", "household-changes"), &cliDelta); err != nil {
		t.Fatal(err)
	}
	if goDelta.FullResyncRequired ||
		!reflect.DeepEqual(goDelta.ChangedDomains, []string{"accounts", "budget", "scenarios"}) ||
		!reflect.DeepEqual(goDelta.ChangedScenarioIDs, []string{"sync-delta-scen"}) ||
		!reflect.DeepEqual(goDelta.ChangedAccountIDs, []string{"sync-delta-acct"}) ||
		!reflect.DeepEqual(goDelta.ChangedBudgetKeys, []string{"sync-delta-entry"}) ||
		len(goDelta.RemovedBudgetKeys) != 0 ||
		!reflect.DeepEqual(goDelta, cliDelta) {
		t.Fatalf("targeted household-changes mismatch:\ngo:  %+v\ncli: %+v", goDelta, cliDelta)
	}

	// 4. Delete budget entry -> exact removedBudgetKeys, then repeat call yields empty lists.
	if err := h.DeleteEntry(ctx, "sync-delta-entry", entryRev); err != nil {
		t.Fatal(err)
	}
	goDel, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &goDelta.State})
	if err != nil {
		t.Fatal(err)
	}
	if goDel.FullResyncRequired ||
		!reflect.DeepEqual(goDel.ChangedDomains, []string{"budget"}) ||
		len(goDel.ChangedBudgetKeys) != 0 ||
		!reflect.DeepEqual(goDel.RemovedBudgetKeys, []string{"sync-delta-entry"}) {
		t.Fatalf("delete household-changes mismatch: %+v", goDel)
	}

	goFinal, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &goDel.State})
	if err != nil {
		t.Fatal(err)
	}
	finalBody, err := json.Marshal(planning.HouseholdChangesRequest{Since: &goDel.State})
	if err != nil {
		t.Fatal(err)
	}
	var cliFinal planning.HouseholdChangesResult
	if err := json.Unmarshal(operationResult(t, c, string(finalBody), "ops", "household-changes"), &cliFinal); err != nil {
		t.Fatal(err)
	}
	if goFinal.FullResyncRequired ||
		len(goFinal.ChangedDomains) != 0 ||
		len(goFinal.ChangedBudgetKeys) != 0 ||
		len(goFinal.RemovedBudgetKeys) != 0 ||
		!reflect.DeepEqual(goFinal, cliFinal) {
		t.Fatalf("final repeat household-changes mismatch:\ngo:  %+v\ncli: %+v", goFinal, cliFinal)
	}
}

func checkHouseholdVerifyBackendParity(t *testing.T, c cliTest, h *planning.Household, backend, target string) {
	t.Helper()
	ctx := t.Context()

	// 1. Clean household verifies identically via Go API, CLI ops verify-household, and storage.VerifyStore without mutation.
	stateBefore := operationResult(t, c, `{}`, "ops", "household-state")
	goClean, err := h.Verify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var cliClean planning.HouseholdVerification
	if err := json.Unmarshal(operationResult(t, c, `{}`, "ops", "verify-household"), &cliClean); err != nil {
		t.Fatal(err)
	}
	if !goClean.Valid || len(goClean.Issues) != 0 || !reflect.DeepEqual(goClean, cliClean) {
		t.Fatalf("clean verify-household mismatch on %s:\ngo:  %+v\ncli: %+v", backend, goClean, cliClean)
	}
	storeClean, err := storage.VerifyStore(ctx, target)
	if err != nil {
		t.Fatalf("storage.VerifyStore failed on clean %s: %v", backend, err)
	}
	if !reflect.DeepEqual(storeClean.Records, goClean.Records) {
		t.Fatalf("VerifyStore records mismatch on %s:\nstore: %+v\ngo:    %+v", backend, storeClean.Records, goClean.Records)
	}
	if out, err := c.call(`{"unexpected":true}`, "--json", "ops", "verify-household"); err == nil {
		t.Fatalf("expected verify-household to reject unexpected field on %s, got %s", backend, out)
	}
	stateAfter := operationResult(t, c, `{}`, "ops", "household-state")
	if string(stateBefore) != string(stateAfter) {
		t.Fatalf("verify-household mutated clean %s state", backend)
	}

	// 2. Corrupted isolated store of the same backend detects orphan scenario_assumption,
	// household_review, investment_valuation, and invalid JSON payloads without mutating state.
	t.Run("corrupted-verify", func(t *testing.T) {
		var (
			badTarget string
			hBad      *planning.Household
			rawStore  household.Store
			err       error
		)
		switch backend {
		case "sqlite":
			badTarget = filepath.Join(t.TempDir(), "corrupt-verify.sqlite")
			hBad, err = planning.Open(ctx, badTarget)
		case "memory":
			mem := memory.New()
			t.Cleanup(func() { mem.Close() })
			rawStore = mem
			var suffix [6]byte
			rand.Read(suffix[:])
			scheme := "badverify" + hex.EncodeToString(suffix[:])
			badTarget = scheme + "://example"
			if err := planning.RegisterStore(scheme, func(context.Context, string) (household.Store, error) { return borrowed{mem}, nil }); err != nil {
				t.Fatal(err)
			}
			hBad, err = planning.WithStore(borrowed{mem})
		case "postgres":
			badTarget = disposablePostgres(t)
			hBad, err = planning.Open(ctx, badTarget)
		}
		if err != nil {
			t.Fatal(err)
		}
		defer hBad.Close()
		if _, err := hBad.CreateScenario(ctx, "base", testPlan()); err != nil {
			t.Fatal(err)
		}

		if backend == "sqlite" {
			rawDB, err := sql.Open("sqlite", badTarget)
			if err != nil {
				t.Fatal(err)
			}
			_, err = rawDB.Exec(`
				PRAGMA foreign_keys=OFF;
				INSERT INTO scenario_assumption(scenario_id,field,value) VALUES('ghost','years','10');
				INSERT INTO household_review(scenario_id,as_of,history_digest,report) VALUES('ghost','2026-01-31','ghost-ds',X'7B7D');
				INSERT INTO investment_valuation(account_id,revision_key,revision,account_json) VALUES('ghost-acct','00000000000000000001',1,'{"id":"ghost-acct"}');
				INSERT INTO plan(id,revision,payload) VALUES('corrupt-plan','r1','{not-json');
			`)
			rawDB.Close()
			if err != nil {
				t.Fatal(err)
			}
		} else {
			inject := func(w household.Writer) error {
				if err := storage.Put(w, storage.K("assumption", "ghost", "years"), map[string]any{"value": "10"}); err != nil {
					return err
				}
				if err := storage.Put(w, storage.K("review", "ghost", "2026-01-31"), storage.SavedReview{Digest: "ghost-ds", Report: []byte(`{}`)}); err != nil {
					return err
				}
				if err := storage.Put(w, storage.K("valuation", "ghost-acct", "00000000000000000001"), map[string]any{"revision": 1, "account_json": `{"id":"ghost-acct"}`}); err != nil {
					return err
				}
				return w.Put(storage.K("budget", "corrupt-plan"), []byte(`{"revision":"r1","payload":"{not-json"}`))
			}
			if rawStore != nil {
				if err := rawStore.Update(ctx, inject); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := storage.Update(ctx, badTarget, inject); err != nil {
					t.Fatal(err)
				}
			}
		}

		t.Setenv("PLANFI_DB", badTarget)
		badBefore := operationResult(t, c, `{}`, "ops", "household-state")
		goBad, err := hBad.Verify(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var cliBad planning.HouseholdVerification
		if err := json.Unmarshal(operationResult(t, c, `{}`, "ops", "verify-household"), &cliBad); err != nil {
			t.Fatal(err)
		}
		badAfter := operationResult(t, c, `{}`, "ops", "household-state")
		if string(badBefore) != string(badAfter) {
			t.Fatalf("verify-household mutated corrupted %s state", backend)
		}
		if goBad.Valid || !reflect.DeepEqual(goBad, cliBad) {
			t.Fatalf("corrupted verify-household mismatch on %s:\ngo:  %+v\ncli: %+v", backend, goBad, cliBad)
		}
		wantIssues := 5
		if backend == "sqlite" {
			// Direct INSERT INTO plan fires SQLite's history_INSERT trigger, copying the bad payload to plan_history.
			wantIssues = 6
		}
		if len(goBad.Issues) != wantIssues {
			t.Fatalf("expected %d integrity issues on %s, got %d: %+v", wantIssues, backend, len(goBad.Issues), goBad.Issues)
		}
		if _, err := storage.VerifyStore(ctx, badTarget); err == nil {
			t.Fatalf("expected VerifyStore to fail on corrupted %s store", backend)
		}
		if _, err := c.call("", "data", "verify"); err == nil {
			t.Fatalf("expected data verify CLI to fail on corrupted %s store", backend)
		}
	})
}

func TestAllCollectionsRoundTripAndSnapshot(t *testing.T) {
	expectedCollections := []string{
		"scenario", "scenario_assumption", "scenario_account", "scenario_revision",
		"quote", "quote_observation", "browser_backup", "import_receipt",
		"history_start", "plan", "plan_history",
		"reference_data", "review_dataset", "household_review",
		"hsa_receipt", "hsa_receipt_revision",
		"real_estate_property", "real_estate_property_revision",
		"equity_grant", "equity_grant_revision",
		"household_currency_record", "household_currency_revision",
		"investment_account", "investment_valuation", "investment_flow",
		"account_transfer", "brokerage_statement",
		"household_entity", "household_entity_revision",
		"estate_instrument", "estate_instrument_revision",
		"ownership_edge", "ownership_edge_revision",
		"document_ref", "document_ref_revision",
		"advisor_contact", "advisor_contact_revision",
		"other_asset", "other_asset_revision",
		"insurance_policy", "insurance_policy_revision",
		"household_mandate", "household_mandate_revision",
		"change_proposal", "change_proposal_revision",
		"decision_record", "decision_record_revision",
		"exception_state", "exception_state_revision",
		"monthly_close", "monthly_close_revision",
		"data_source", "data_source_revision",
		"sync_coverage", "sync_coverage_revision",
		"source_record", "source_record_revision",
		"household_goal", "household_goal_revision",
		"household_life_event", "household_life_event_revision",
		"baseline_plan", "baseline_plan_revision",
		"tax_year_position", "tax_year_position_revision",
		"private_business_k1", "private_business_k1_revision",
		"evidence_ref", "evidence_ref_revision",
		"extraction_intake", "extraction_intake_revision",
		"standing_authorization", "standing_authorization_revision",
		"standing_auth_usage", "standing_auth_usage_revision",
		"close_policy", "close_policy_revision",
	}

	readExample := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", "examples", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	for _, backend := range []string{"sqlite", "memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			c := isolatedCLI(t)
			srcTarget := os.Getenv("PLANFI_DB")
			var h *planning.Household
			var err error
			switch backend {
			case "postgres":
				srcTarget = disposablePostgres(t)
			case "memory":
				var store household.Store
				srcTarget, store = registerTestMemoryTarget(t)
				h, err = planning.WithStore(borrowed{store})
			}
			t.Setenv("PLANFI_DB", srcTarget)
			if h == nil {
				h, err = planning.Open(ctx, srcTarget)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Browser backup import -> scenario, scenario_assumption, scenario_account, browser_backup (BLOB), import_receipt (0-field {}).
			browserRaw := `{"data":{"models":[{"id":"base","name":"Base Household","input":` + example(t) + `}],"snapshots":{"base":[]},"netWorthHistory":[{"id":"nw-1","date":"2024-01-01","netWorth":30000}]}}`
			browserPath := c.write("browser-backup.json", browserRaw)
			browserHash := fmt.Sprintf("%x", sha256.Sum256([]byte(browserRaw)))
			c.must("", "data", "migrate", browserPath)

			// 2. Undated legacy prices import -> quote (as_of=nil) + import_receipt with empty target "".
			pricesPath := c.write("legacy-prices.json", `{"LEGACY":18.75}`)
			c.must("", "data", "migrate", "-prices", pricesPath)
			// Dated quote with sub-cent price.
			operationResult(t, c, `{"items":[{"symbol":"DEMO","price":{"currency":"USD","amount":"42.125"},"asOf":"2024-02-29T15:00:00-05:00","source":"synthetic"}]}`, "ops", "save-quotes")

			// 3. Budget + history + history_start + #383 (manual posting & $0.00 bill override) + #384 (merchant rule, category target, active & archived lender loans).
			if _, err := h.SetOpeningCash(ctx, "2024-02-01", planning.USDFromCents(100005), ""); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID: "pay", Name: "Paycheck", Kind: planning.Income, Frequency: planning.Once,
				StartDate: "2024-02-15", Amount: planning.USDFromCents(50002),
			}, ""); err != nil {
				t.Fatal(err)
			}
			billRev, err := h.SaveEntry(ctx, planning.Entry{
				ID: "water", Name: "Water", Kind: planning.Expense, Frequency: planning.Monthly,
				StartDate: "2024-03-10", Category: "utilities", Amount: planning.USDFromCents(4567),
			}, "")
			if err != nil {
				t.Fatal(err)
			}
			zero := planning.USDFromCents(0)
			if _, err := h.SetBillOverride(ctx, planning.BillOverrideRequest{
				ID: "water", Month: "2024-03", Amount: &zero, Revision: billRev,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID: "man-1", Destination: "checking", Date: "2024-02-18",
				Payee: "Corner Grocer", Amount: planning.USDFromCents(-1234), Category: "groceries",
			}); err != nil {
				t.Fatal(err)
			}
			operationResult(t, c, `{"id":"rule-groceries","payeeContains":"Corner Grocer","category":"groceries"}`, "ops", "save-merchant-rule")
			operationResult(t, c, `{"month":"2024-02","category":"groceries","target":{"currency":"USD","amount":"250.00"}}`, "ops", "save-category-spending-target")
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID: "loan-active", Date: "2024-02-01", Principal: planning.USDFromCents(100000),
			}); err != nil {
				t.Fatal(err)
			}
			loanToArchive, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID: "loan-archived", Date: "2024-02-01", Principal: planning.USDFromCents(200000),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveLenderLoan(ctx, "loan-archived", loanToArchive.Revision); err != nil {
				t.Fatal(err)
			}

			// 4. Link scenario to Budget cash, fork & archive a second scenario, record transfer & brokerage statement, then reconcile month.
			baseRec, err := h.GetScenario(ctx, "base")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
				Revision: baseRec.Revision, Scenario: "base", Action: planning.LinkBudgetCash, Month: "2024-02",
			}); err != nil {
				t.Fatal(err)
			}
			baseRec, err = h.GetScenario(ctx, "base")
			if err != nil {
				t.Fatal(err)
			}
			forked, err := h.ForkScenario(ctx, "base", "archived-plan", baseRec.Revision)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveScenario(ctx, "archived-plan", forked.Revision); err != nil {
				t.Fatal(err)
			}
			c.must("", "invest", "transfer", "-plan", "base", "-id", "xfer-1", "-on", "2024-02-02", "-from", "budget", "-to", "brokerage", "-amount", "0.07")
			c.must("", "invest", "accounts", "-plan", "base", "-statement", "2500.00", "-as-of", "2024-02-29")
			if _, err := h.ReconcileMonth(ctx, "2024-02", planning.USDFromCents(148766), ""); err != nil {
				t.Fatal(err)
			}

			// 5. Reference data (BLOB) + Saved review (review_dataset BLOB + household_review BLOB).
			c.must("", "data", "rentals", "-file", filepath.Join("..", "..", "examples", "rentals.json"))
			savedReview := operationResult(t, c, "", "review", "-plan", "base", "-as-of", "2024-02-29", "-save")

			// 6. Investment inventory (active + archived #384), valuations (2 revisions), and investment flows.
			acct1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "acct-hsa", Name: "Snapshot HSA", Owners: []string{"Juniper"}, Institution: "Example HSA",
					Kind: "hsa", OpenedOn: "2020-01-01", AsOf: "2026-01-01",
					Balance: planning.KnownBalance(planning.USDFromCents(1000000)),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Revision: acct1.Revision,
				Account: planning.InvestmentAccount{
					ID: "acct-hsa", Name: "Snapshot HSA", Owners: []string{"Juniper"}, Institution: "Example HSA",
					Kind: "hsa", OpenedOn: "2020-01-01", AsOf: "2026-02-01",
					Balance: planning.KnownBalance(planning.USDFromCents(1050007)),
				},
			}); err != nil {
				t.Fatal(err)
			}
			acctArch, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "acct-closed", Name: "Closed Brokerage", Owners: []string{"Juniper"}, Institution: "Example",
					Kind: "brokerage", AsOf: "2026-01-01",
					Balance: planning.KnownBalance(planning.USDFromCents(250000)),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveInvestmentAccount(ctx, "acct-closed", acctArch.Revision); err != nil {
				t.Fatal(err)
			}
			operationResult(t, c, `{"id":"flow-1","date":"2026-02-01","toAccount":"acct-hsa","amount":{"currency":"USD","amount":"500.07"}}`, "ops", "save-investment-flow")

			// 7. Multi-currency records (household_currency_record).
			operationResult(t, c, readExample("household-fx-currency.json"), "ops", "set-reporting-currency")
			operationResult(t, c, readExample("household-fx-rates.json"), "ops", "save-exchange-rates")
			operationResult(t, c, readExample("household-fx-budget.json"), "ops", "save-currency-budget-records")

			// 8. Equity grant, real estate property, and HSA receipt (migrations 10, 11, 12).
			operationResult(t, c, `{"grant":{"id":"snap-rsu","kind":"rsu","symbol":"ACME","owner":"Juniper","grantDate":"2025-02-15","totalShares":100,"vestingSchedule":[{"id":"t1","vestDate":"2026-02-15","shares":100}]}}`, "ops", "save-equity-grant")
			operationResult(t, c, `{"property":{"id":"snap-home","name":"Snapshot Home","kind":"primary_residence","owner":"Juniper","purchaseDate":"2019-06-01","purchasePrice":{"currency":"USD","amount":"400000.00"},"closingCosts":{"currency":"USD","amount":"10000.00"},"primaryResidenceStartDate":"2019-06-01","primaryResidenceEndDate":"2026-07-15"}}`, "ops", "save-real-estate-property")
			operationResult(t, c, `{"receipt":{"id":"snap-rx-1","hsaAccountId":"acct-hsa","serviceDate":"2021-02-01","provider":"Snapshot Clinic","amount":{"currency":"USD","amount":"450.00"},"reimbursedAmount":{"currency":"USD","amount":"50.00"},"reimbursedOn":"2021-03-01"}}`, "ops", "save-hsa-receipt")

			// 8b. Backfill versioned revision envelopes for the 6 mutable legacy domains (migration 13 / BackfillRevisions)
			// and seed all 6 C1 ownership collections (migration 14) including active + tombstoned history.
			bfStore, err := storage.OpenStore(ctx, srcTarget)
			if err != nil {
				t.Fatal(err)
			}
			if err := storage.BackfillRevisions(ctx, bfStore); err != nil {
				bfStore.Close()
				t.Fatal(err)
			}
			if err := bfStore.Update(ctx, func(w household.Writer) error {
				ts1 := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
				ts2 := time.Date(2026, 2, 2, 12, 0, 0, 0, time.UTC)
				writeC1 := func(curCol, revCol, key string, rev int64, eff string, recorded time.Time, payload string) error {
					envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
						SchemaVersion: 1,
						Revision:      fmt.Sprintf("%d", rev),
						Status:        storage.EnvelopeStatusActive,
						EffectiveAt:   eff,
						RecordedAt:    recorded.Format(time.RFC3339Nano),
						Payload:       json.RawMessage(payload),
					})
					if err != nil {
						return err
					}
					curBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(envBytes)})
					if err != nil {
						return err
					}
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
				}
				if err := writeC1("v1/householdentity", "v1/householdentityrev", "alex", 1, "2026-02-01", ts1,
					`{"id":"alex","kind":"person","displayName":"Alex Rivera"}`); err != nil {
					return err
				}
				if err := writeC1("v1/householdentity", "v1/householdentityrev", "elm-trust", 1, "2026-02-01", ts1,
					`{"id":"elm-trust","kind":"trust","displayName":"Elm Revocable Trust"}`); err != nil {
					return err
				}
				if err := writeC1("v1/householdentity", "v1/householdentityrev", "old-entity", 1, "2026-02-01", ts1,
					`{"id":"old-entity","kind":"person","displayName":"Archived Person"}`); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/householdentity",
					RevisionCollection: "v1/householdentityrev",
					EntityParts:        []string{"old-entity"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}
				if err := writeC1("v1/estateinstrument", "v1/estateinstrumentrev", "elm-doc", 1, "2026-02-01", ts1,
					`{"id":"elm-doc","kind":"revocable_trust","subjectRefs":["entity:elm-trust"],"appointments":[{"role":"grantor","entityRef":"entity:alex","priority":1},{"role":"trustee","entityRef":"entity:alex","priority":1}]}`); err != nil {
					return err
				}
				if err := writeC1("v1/ownershipedge", "v1/ownershipedgerev", "account:acct-hsa", 1, "2026-02-01", ts1,
					`{"assetRef":"account:acct-hsa","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":10000}],"beneficiaries":{"applicability":"designated","primary":[{"entityRef":"entity:elm-trust","bps":10000}]}}`); err != nil {
					return err
				}
				// Seed all 4 C2 provenance collections (migration 15) including superseded + tombstoned history
				// and historical links referencing archived targets (entity:old-entity, doc:archived-deed).
				const c2SHA1 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
				const c2SHA2 = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
				if err := writeC1("v1/documentref", "v1/documentrefrev", "deed-home", 1, "2026-02-01", ts1,
					fmt.Sprintf(`{"id":"deed-home","kind":"deed","title":"Snapshot Home Deed","uri":"file:///demo/home-deed.pdf","sha256":%q,"effectiveDate":"2026-02-01","linkedRefs":["entity:old-entity","property:snap-home"]}`, c2SHA1)); err != nil {
					return err
				}
				if err := writeC1("v1/documentref", "v1/documentrefrev", "deed-home", 2, "2026-02-02", ts2,
					fmt.Sprintf(`{"id":"deed-home","kind":"deed","title":"Snapshot Home Deed v2","uri":"file:///demo/home-deed.pdf","sha256":%q,"effectiveDate":"2026-02-01","verifiedAt":"2026-02-02T12:00:00Z","linkedRefs":["entity:old-entity","property:snap-home"]}`, c2SHA2)); err != nil {
					return err
				}
				if err := writeC1("v1/documentref", "v1/documentrefrev", "archived-deed", 1, "2026-02-01", ts1,
					fmt.Sprintf(`{"id":"archived-deed","kind":"deed","title":"Archived Deed","uri":"file:///demo/old-deed.pdf","sha256":%q,"effectiveDate":"2026-02-01","linkedRefs":[]}`, c2SHA1)); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/documentref",
					RevisionCollection: "v1/documentrefrev",
					EntityParts:        []string{"archived-deed"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}
				if err := writeC1("v1/advisorcontact", "v1/advisorcontactrev", "pat", 1, "2026-02-01", ts1,
					`{"id":"pat","role":"estate_attorney","name":"Pat Lee","firm":"River Law","linkedRefs":["doc:archived-deed","doc:deed-home"]}`); err != nil {
					return err
				}
				if err := writeC1("v1/advisorcontact", "v1/advisorcontactrev", "archived-cpa", 1, "2026-02-01", ts1,
					`{"id":"archived-cpa","role":"cpa","name":"Former CPA","linkedRefs":[]}`); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/advisorcontact",
					RevisionCollection: "v1/advisorcontactrev",
					EntityParts:        []string{"archived-cpa"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}
				// Seed both C3 OtherAsset collections (migration 16) including active rev 1 -> rev 2 and tombstone.
				if err := writeC1("v1/otherasset", "v1/otherassetrev", "cedar-llc", 1, "2026-02-01", ts1,
					`{"id":"cedar-llc","kind":"private_business","name":"Cedar Holdings LLC","valuationUsd":{"currency":"USD","amount":"250000.07"},"valuedAsOf":"2026-02-01","costBasisUsd":{"currency":"USD","amount":"50000.00"},"documentRefIds":["deed-home"]}`); err != nil {
					return err
				}
				if err := writeC1("v1/otherasset", "v1/otherassetrev", "cedar-llc", 2, "2026-02-02", ts2,
					`{"id":"cedar-llc","kind":"private_business","name":"Cedar Holdings LLC","valuationUsd":{"currency":"USD","amount":"275000.13"},"valuedAsOf":"2026-02-02","costBasisUsd":{"currency":"USD","amount":"50000.00"},"documentRefIds":["deed-home"]}`); err != nil {
					return err
				}
				if err := writeC1("v1/otherasset", "v1/otherassetrev", "sold-car", 1, "2026-02-01", ts1,
					`{"id":"sold-car","kind":"vehicle","name":"2021 Sedan","valuationUsd":{"currency":"USD","amount":"18500.00"},"valuedAsOf":"2026-02-01"}`); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/otherasset",
					RevisionCollection: "v1/otherassetrev",
					EntityParts:        []string{"sold-car"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}
				// Seed both C4 InsurancePolicy collections (migration 17) including active rev 1 -> rev 2 and tombstone.
				if err := writeC1("v1/insurancepolicy", "v1/insurancepolicyrev", "pol-term-1", 1, "2026-02-01", ts1,
					`{"id":"pol-term-1","kind":"term_life","carrier":"Synthetic Mutual Life","policyNumber":"POL-TERM-100","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"1450.25"},"renewalDate":"2026-10-01","termEndDate":"2041-10-01","beneficiaries":{"primary":[{"entityId":"jordan","bps":10000}]},"documentRefIds":["deed-home"]}`); err != nil {
					return err
				}
				if err := writeC1("v1/insurancepolicy", "v1/insurancepolicyrev", "pol-term-1", 2, "2026-02-02", ts2,
					`{"id":"pol-term-1","kind":"term_life","carrier":"Synthetic Mutual Life","policyNumber":"POL-TERM-100","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1250000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"1625.50"},"renewalDate":"2026-10-01","termEndDate":"2041-10-01","beneficiaries":{"primary":[{"entityId":"jordan","bps":10000}]},"documentRefIds":["deed-home"]}`); err != nil {
					return err
				}
				if err := writeC1("v1/insurancepolicy", "v1/insurancepolicyrev", "pol-old-auto", 1, "2026-02-01", ts1,
					`{"id":"pol-old-auto","kind":"auto","carrier":"Synthetic Auto Mutual","policyNumber":"AUTO-200","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"300000.00"},"deductible":{"currency":"USD","amount":"1000.00"},"annualPremium":{"currency":"USD","amount":"1800.00"},"renewalDate":"2026-08-01"}`); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/insurancepolicy",
					RevisionCollection: "v1/insurancepolicyrev",
					EntityParts:        []string{"pol-old-auto"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}
				// Seed both C5 HouseholdMandate singleton collections (migration 18) including rev 1 -> rev 2.
				if err := writeC1("v1/householdmandate", "v1/householdmandaterev", "default", 1, "2026-02-01", ts1,
					`{"cashReserveFloor":{"currency":"USD","amount":"25000.00"},"cashReserveTarget":{"currency":"USD","amount":"40000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"2500.00"},"allocationTargets":[{"assetClass":"bonds","targetBps":3000,"bandBps":500},{"assetClass":"us_equity","targetBps":7000,"bandBps":500}],"maxSingleStockBps":1000,"minUmbrellaCoverageRatioBps":10000,"taxPriorityOrder":["emergency_cash","401k_match","hsa","taxable_brokerage"],"alertMaterialityUsd":{"currency":"USD","amount":"500.00"},"familyPriorities":["Keep six months of runway"]}`); err != nil {
					return err
				}
				if err := writeC1("v1/householdmandate", "v1/householdmandaterev", "default", 2, "2026-02-02", ts2,
					`{"cashReserveFloor":{"currency":"USD","amount":"30000.00"},"cashReserveTarget":{"currency":"USD","amount":"50000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"3000.00"},"allocationTargets":[{"assetClass":"bonds","targetBps":2500,"bandBps":400},{"assetClass":"intl_equity","targetBps":1500,"bandBps":400},{"assetClass":"us_equity","targetBps":6000,"bandBps":500}],"maxSingleStockBps":1000,"minUmbrellaCoverageRatioBps":15000,"taxPriorityOrder":["emergency_cash","401k_match","hsa","roth_ira","taxable_brokerage"],"alertMaterialityUsd":{"currency":"USD","amount":"750.00"},"familyPriorities":["Keep six months of runway","Fund college savings"]}`); err != nil {
					return err
				}
				// Seed all 6 C6 governance collections (migration 19): active, superseded, and tombstoned envelopes.
				if err := writeC1("v1/changeproposal", "v1/changeproposalrev", "prop-2026-01", 1, "2026-02-01", ts1,
					`{"id":"prop-2026-01","status":"pending","title":"Add trustee entity","proposedBy":"mcp-assistant","proposedAt":"2026-02-01T12:00:00Z","effectiveAt":"2026-02-01","operations":[{"op":"save-household-entity","targetRef":{"domain":"household-entity","keyParts":["alex"]},"payload":{"id":"alex","kind":"person","displayName":"Alex"}}]}`); err != nil {
					return err
				}
				if err := writeC1("v1/changeproposal", "v1/changeproposalrev", "prop-2026-01", 2, "2026-02-02", ts2,
					`{"id":"prop-2026-01","status":"committed","title":"Add trustee entity","proposedBy":"mcp-assistant","proposedAt":"2026-02-01T12:00:00Z","effectiveAt":"2026-02-01","operations":[{"op":"save-household-entity","targetRef":{"domain":"household-entity","keyParts":["alex"]},"payload":{"id":"alex","kind":"person","displayName":"Alex"}}],"approvedBy":["alex"],"committedAt":"2026-02-02T12:00:00Z","committedRevisions":[{"index":0,"op":"save-household-entity","targetRef":{"domain":"household-entity","keyParts":["alex"]},"revision":"1","status":"active","effectiveAt":"2026-02-01","recordedAt":"2026-02-02T12:00:00Z"}]}`); err != nil {
					return err
				}
				if err := writeC1("v1/changeproposal", "v1/changeproposalrev", "prop-old", 1, "2026-02-01", ts1,
					`{"id":"prop-old","status":"rejected","title":"Retired proposal","proposedBy":"mcp-assistant","proposedAt":"2026-02-01T12:00:00Z","effectiveAt":"2026-02-01","operations":[{"op":"archive-household-mandate","targetRef":{"domain":"household-mandate","keyParts":["default"]},"expectedRevision":"1"}],"rejectedBy":"alex","rejectedAt":"2026-02-01T13:00:00Z","rejectionReason":"Superseded"}`); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/changeproposal",
					RevisionCollection: "v1/changeproposalrev",
					EntityParts:        []string{"prop-old"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}
				if err := writeC1("v1/decisionrecord", "v1/decisionrecordrev", "dec-2026-01", 1, "2026-02-01", ts1,
					`{"id":"dec-2026-01","title":"Keep 6-month reserve","status":"approved","category":"cash_reserve","snapshotDigest":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","summary":"Hold $40k cash reserve.","rationale":"Covers six months of essential expenses.","alternatives":[{"title":"Hold $25k","summary":"Lower buffer"}],"approvedBy":["alex"],"decidedAt":"2026-02-01","verificationRule":{"kind":"bank_posting","windowStart":"2026-02-01","windowEnd":"2026-02-28","expectedAmount":{"currency":"USD","amount":"2500.00"},"tolerance":{"currency":"USD","amount":"50.00"},"direction":"outflow","destination":"savings"}}`); err != nil {
					return err
				}
				if err := writeC1("v1/decisionrecord", "v1/decisionrecordrev", "dec-old", 1, "2026-02-01", ts1,
					`{"id":"dec-old","title":"Draft note","status":"proposed","category":"other","snapshotDigest":"fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210","summary":"Temporary draft.","rationale":"Testing tombstone round-trip.","alternatives":[],"approvedBy":[]}`); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/decisionrecord",
					RevisionCollection: "v1/decisionrecordrev",
					EntityParts:        []string{"dec-old"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}
				if err := writeC1("v1/exceptionstate", "v1/exceptionstaterev", "opp:cash-reserve", 1, "2026-02-01", ts1,
					`{"fingerprint":"opp:cash-reserve","status":"snoozed","snoozedUntil":"2026-06-01","note":"Waiting for bonus deposit","updatedBy":"alex"}`); err != nil {
					return err
				}
				if err := writeC1("v1/exceptionstate", "v1/exceptionstaterev", "opp:old-alert", 1, "2026-02-01", ts1,
					`{"fingerprint":"opp:old-alert","status":"resolved","note":"Handled"}`); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/exceptionstate",
					RevisionCollection: "v1/exceptionstaterev",
					EntityParts:        []string{"opp:old-alert"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}
				// Seed C7 MonthlyClose collections (migration 20): active, superseded, and tombstoned envelopes.
				mcDigest := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
				mcGates := `[{"code":"budget_close","blocking":true,"status":"pass","message":"budget ok"},{"code":"bank_reconciliation","blocking":true,"status":"pass","message":"bank ok"},{"code":"card_statements","blocking":true,"status":"not_applicable","message":"no cards"},{"code":"quote_freshness","blocking":true,"status":"pass","message":"quotes fresh"},{"code":"sweep_review","blocking":false,"status":"pass","message":"sweep ready"},{"code":"mandate_compliance","blocking":false,"status":"pass","message":"mandate pass"}]`
				mcBS := func(asOf, amt string) string {
					return fmt.Sprintf(`{"asOf":%q,"currency":"USD","complete":true,"knownAssets":{"currency":"USD","amount":%q},"knownLiabilities":{"currency":"USD","amount":"0.00"},"knownNetWorth":{"currency":"USD","amount":%q},"netWorth":{"status":"known","value":{"currency":"USD","amount":%q}},"cash":{"knownTotal":{"currency":"USD","amount":%q},"total":{"status":"known","value":{"currency":"USD","amount":%q}},"accountCount":1,"missingCount":0,"complete":true},"investments":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"debt":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"realEstate":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"otherAssets":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"accounts":[{"sleeve":"cash","source":"budget-opening","id":"household-cash","date":%q,"value":{"status":"known","value":{"currency":"USD","amount":%q}}}],"missingValuationRefs":[]}`,
						asOf, amt, amt, amt, amt, amt, asOf, amt)
				}
				mcRev1 := fmt.Sprintf(`{"month":"2026-01","monthStart":"2026-01-01","monthEnd":"2026-01-31","closedAsOf":"2026-02-01","snapshotDigest":%q,"domainDigests":{"budget":%q},"gates":%s,"balanceSheet":%s,"notes":"Initial close"}`,
					mcDigest, mcDigest, mcGates, mcBS("2026-01-31", "10000.00"))
				mcRev2 := fmt.Sprintf(`{"month":"2026-01","monthStart":"2026-01-01","monthEnd":"2026-01-31","closedAsOf":"2026-02-02","snapshotDigest":%q,"domainDigests":{"budget":%q},"gates":%s,"balanceSheet":%s,"restatement":{"priorRevision":"1","priorSnapshotDigest":%q,"triggerMonth":"2026-01","reason":"Late dividend posted","grossAccountDelta":{"status":"known","value":{"currency":"USD","amount":"250.55"}},"netWorthDelta":{"status":"known","value":{"currency":"USD","amount":"250.55"}},"aggregateMaterialityImpact":{"status":"known","value":{"currency":"USD","amount":"250.55"}},"authorizationMode":"explicit_approval","approvedBy":["entity-alex"]},"notes":"Amended close"}`,
					mcDigest, mcDigest, mcGates, mcBS("2026-01-31", "10250.55"), mcDigest)
				mcOld := fmt.Sprintf(`{"month":"2025-12","monthStart":"2025-12-01","monthEnd":"2025-12-31","closedAsOf":"2026-01-05","snapshotDigest":%q,"domainDigests":{"budget":%q},"gates":%s,"balanceSheet":%s}`,
					mcDigest, mcDigest, mcGates, mcBS("2025-12-31", "9500.00"))
				if err := writeC1("v1/monthlyclose", "v1/monthlycloserev", "2026-01", 1, "2026-01-31", ts1, mcRev1); err != nil {
					return err
				}
				if err := writeC1("v1/monthlyclose", "v1/monthlycloserev", "2026-01", 2, "2026-01-31", ts2, mcRev2); err != nil {
					return err
				}
				if err := writeC1("v1/monthlyclose", "v1/monthlycloserev", "2025-12", 1, "2025-12-31", ts1, mcOld); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/monthlyclose",
					RevisionCollection: "v1/monthlycloserev",
					EntityParts:        []string{"2025-12"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}

				// Seed A1 DataSource, SyncCoverage, and SourceRecord collections (migration 21):
				// active, superseded, and tombstoned envelopes marshaled from real planning contracts.
				mustCanonicalJSON := func(v any) string {
					b, err := json.Marshal(v)
					if err != nil {
						t.Fatalf("marshal A1 fixture: %v", err)
					}
					return string(b)
				}
				staleDays3 := 3
				staleDays2 := 2
				globalRank10 := 10
				dsActiveV1, err := (planning.DataSource{
					ID:            "src-simplefin",
					Name:          "SimpleFIN Primary",
					Kind:          planning.DataSourceKindAggregator,
					ProviderLabel: "SimpleFIN",
					SupportedDomains: []planning.DataSourceDomain{
						planning.DataSourceDomainBalances,
						planning.DataSourceDomainPrices,
						planning.DataSourceDomainTransactions,
					},
					ValuationPolicy: planning.ValuationPolicyObserved,
					DomainPolicies: map[planning.DataSourceDomain]planning.DomainFreshnessPolicy{
						planning.DataSourceDomainBalances: {MaxStaleDays: &staleDays3, ValuationPolicy: planning.ValuationPolicyObserved},
						planning.DataSourceDomainPrices:   {MaxStaleDays: &staleDays2, GlobalAuthorityRank: &globalRank10},
					},
					Bindings: []planning.AccountSourceBinding{
						{
							TargetRef:         "bank:checking",
							ExternalAccountID: "sf-chk-01",
							BankAccountKind:   planning.BankAccountKindDeposit,
							BankID:            "021000021",
							SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainBalances, planning.DataSourceDomainTransactions},
							DomainAuthority:   map[planning.DataSourceDomain]int{planning.DataSourceDomainBalances: 20, planning.DataSourceDomainTransactions: 10},
							ValuationPolicy:   planning.ValuationPolicyObserved,
							MaxStaleDays:      &staleDays2,
						},
					},
					DefaultMaxStaleDays: 7,
					Notes:               "Initial feed config.",
				}).Canonical()
				if err != nil {
					return err
				}
				dsActiveV2 := dsActiveV1
				dsActiveV2.Name = "SimpleFIN Primary v2"
				dsOld, err := (planning.DataSource{
					ID:               "src-legacy-csv",
					Name:             "Legacy CSV Drop",
					Kind:             planning.DataSourceKindStatementFile,
					SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
					ValuationPolicy:  planning.ValuationPolicyManualAttested,
				}).Canonical()
				if err != nil {
					return err
				}
				if err := writeC1("v1/datasource", "v1/datasourcerev", dsActiveV1.ID, 1, "2026-01-31", ts1, mustCanonicalJSON(dsActiveV1)); err != nil {
					return err
				}
				if err := writeC1("v1/datasource", "v1/datasourcerev", dsActiveV2.ID, 2, "2026-02-01", ts2, mustCanonicalJSON(dsActiveV2)); err != nil {
					return err
				}
				if err := writeC1("v1/datasource", "v1/datasourcerev", dsOld.ID, 1, "2026-01-15", ts1, mustCanonicalJSON(dsOld)); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/datasource",
					RevisionCollection: "v1/datasourcerev",
					EntityParts:        []string{dsOld.ID},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}

				scActiveID, err := planning.FormatSyncCoverageID(dsActiveV1.ID, planning.DataSourceDomainTransactions, "bank:checking")
				if err != nil {
					return err
				}
				scActiveV1, err := (planning.SyncCoverage{
					ID:                   scActiveID,
					SourceID:             dsActiveV1.ID,
					Domain:               planning.DataSourceDomainTransactions,
					TargetRef:            "bank:checking",
					Status:               planning.SyncCoverageStatusComplete,
					CoveredFrom:          "2026-01-01",
					CoveredThrough:       "2026-01-31",
					CoveredWindows:       []planning.DateRange{{From: "2026-01-01", Through: "2026-01-31"}},
					LastSyncedAt:         ts1.Format(time.RFC3339),
					LastSuccessfulSyncAt: ts1.Format(time.RFC3339),
					NewRecordCount:       4,
					UnchangedRecordCount: 10,
				}).Canonical()
				if err != nil {
					return err
				}
				scActiveV2, err := (planning.SyncCoverage{
					ID:                   scActiveID,
					SourceID:             dsActiveV1.ID,
					Domain:               planning.DataSourceDomainTransactions,
					TargetRef:            "bank:checking",
					Status:               planning.SyncCoverageStatusNoActivity,
					CoveredFrom:          "2026-01-01",
					CoveredThrough:       "2026-02-02",
					CoveredWindows:       []planning.DateRange{{From: "2026-01-01", Through: "2026-02-02"}},
					LastSyncedAt:         ts2.Format(time.RFC3339),
					LastSuccessfulSyncAt: ts2.Format(time.RFC3339),
					NewRecordCount:       0,
					UnchangedRecordCount: 14,
				}).Canonical()
				if err != nil {
					return err
				}
				scOldID, err := planning.FormatSyncCoverageID(dsOld.ID, planning.DataSourceDomainPrices, "")
				if err != nil {
					return err
				}
				scOld, err := (planning.SyncCoverage{
					ID:           scOldID,
					SourceID:     dsOld.ID,
					Domain:       planning.DataSourceDomainPrices,
					Status:       planning.SyncCoverageStatusPartialFailure,
					LastSyncedAt: ts1.Format(time.RFC3339),
					ErrorCode:    "rate_limited",
					ErrorMessage: "429 retry later",
				}).Canonical()
				if err != nil {
					return err
				}
				if err := writeC1("v1/synccoverage", "v1/synccoveragerev", scActiveV1.ID, 1, "2026-01-31", ts1, mustCanonicalJSON(scActiveV1)); err != nil {
					return err
				}
				if err := writeC1("v1/synccoverage", "v1/synccoveragerev", scActiveV2.ID, 2, "2026-02-02", ts2, mustCanonicalJSON(scActiveV2)); err != nil {
					return err
				}
				if err := writeC1("v1/synccoverage", "v1/synccoveragerev", scOld.ID, 1, "2026-01-31", ts1, mustCanonicalJSON(scOld)); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/synccoverage",
					RevisionCollection: "v1/synccoveragerev",
					EntityParts:        []string{scOld.ID},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}

				srActiveID, err := planning.FormatSourceRecordID(dsActiveV1.ID, planning.DataSourceDomainTransactions, "tx|2026:01/001")
				if err != nil {
					return err
				}
				amtNeg := planning.USDFromCents(-4275)
				srActiveV1, err := (planning.SourceRecord{
					ID:               srActiveID,
					SourceID:         dsActiveV1.ID,
					ExternalRecordID: "tx|2026:01/001",
					TargetRef:        "bank:checking",
					Domain:           planning.DataSourceDomainTransactions,
					LifecycleState:   planning.SourceRecordStatePending,
					EffectiveDate:    "2026-01-15",
					AuthorizedDate:   "2026-01-14",
					ObservedAt:       ts1.Format(time.RFC3339),
					ImportedAt:       ts1.Format(time.RFC3339),
					ValuationPolicy:  planning.ValuationPolicyObserved,
					AuthorityRank:    10,
					Amount:           &amtNeg,
					PayloadDigest:    mcDigest,
				}).Canonical()
				if err != nil {
					return err
				}
				srActiveV2 := srActiveV1
				srActiveV2.LifecycleState = planning.SourceRecordStatePosted
				srActiveV2.ObservedAt = ts2.Format(time.RFC3339)
				srActiveV2.ImportedAt = ts2.Format(time.RFC3339)
				srActiveV2.CanonicalRecordRef = "bank-posting:norm/test001"
				srActiveV2.FieldProvenance = map[string]planning.FieldProvenanceEntry{
					"amount": {
						SourceID:         dsActiveV1.ID,
						ExternalRecordID: "tx|2026:01/001",
						ObservedAt:       ts2.Format(time.RFC3339),
						EffectiveDate:    "2026-01-15",
						ValuationPolicy:  planning.ValuationPolicyObserved,
						AuthorityRank:    10,
					},
				}
				srOldID, err := planning.FormatSourceRecordID(dsOld.ID, planning.DataSourceDomainTransactions, "legacy-row-1")
				if err != nil {
					return err
				}
				srOld, err := (planning.SourceRecord{
					ID:               srOldID,
					SourceID:         dsOld.ID,
					ExternalRecordID: "legacy-row-1",
					TargetRef:        "bank:checking",
					Domain:           planning.DataSourceDomainTransactions,
					LifecycleState:   planning.SourceRecordStateExpired,
					EffectiveDate:    "2026-01-10",
					ObservedAt:       ts1.Format(time.RFC3339),
					ImportedAt:       ts1.Format(time.RFC3339),
					ValuationPolicy:  planning.ValuationPolicyManualAttested,
					AuthorityRank:    50,
					PayloadDigest:    mcDigest,
				}).Canonical()
				if err != nil {
					return err
				}
				if err := writeC1("v1/sourcerecord", "v1/sourcerecordrev", srActiveV1.ID, 1, "2026-01-15", ts1, mustCanonicalJSON(srActiveV1)); err != nil {
					return err
				}
				if err := writeC1("v1/sourcerecord", "v1/sourcerecordrev", srActiveV2.ID, 2, "2026-01-16", ts2, mustCanonicalJSON(srActiveV2)); err != nil {
					return err
				}
				if err := writeC1("v1/sourcerecord", "v1/sourcerecordrev", srOld.ID, 1, "2026-01-10", ts1, mustCanonicalJSON(srOld)); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/sourcerecord",
					RevisionCollection: "v1/sourcerecordrev",
					EntityParts:        []string{srOld.ID},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}

				// Seed C10 HouseholdGoal, HouseholdLifeEvent, and BaselineFinancialPlan collections (migration 22):
				// active, superseded, and tombstoned envelopes.
				goalActiveV1 := `{"id":"goal-education","name":"Maya College Fund","category":"education","status":"active","priority":"important","priorityRank":1,"cadence":"one_time","targetAmount":{"status":"known","value":{"currency":"USD","amount":"115000.00"}},"targetAmountBasis":"nominal","targetDate":"2031-06-30","flexibility":{"amountFlexibility":"flexible","minAcceptableAmount":{"currency":"USD","amount":"105000.00"},"timingFlexibility":"fixed","maxDelayMonths":0},"ownerEntityIds":["pat"],"beneficiaryEntityIds":["child-maya"],"fundingSources":[{"sourceKind":"investment_account","sourceRef":"edu-529-maya","allocationBps":10000,"plannedMonthlyContribution":{"currency":"USD","amount":"200.00"},"expectedAnnualReturnBps":600}],"dependsOnGoalIds":[],"notes":"College savings goal."}`
				goalActiveV2 := `{"id":"goal-education","name":"Maya College Fund v2","category":"education","status":"active","priority":"important","priorityRank":1,"cadence":"one_time","targetAmount":{"status":"known","value":{"currency":"USD","amount":"120000.00"}},"targetAmountBasis":"nominal","targetDate":"2031-06-30","flexibility":{"amountFlexibility":"flexible","minAcceptableAmount":{"currency":"USD","amount":"105000.00"},"timingFlexibility":"fixed","maxDelayMonths":0},"ownerEntityIds":["pat"],"beneficiaryEntityIds":["child-maya"],"fundingSources":[{"sourceKind":"investment_account","sourceRef":"edu-529-maya","allocationBps":10000,"plannedMonthlyContribution":{"currency":"USD","amount":"250.00"},"expectedAnnualReturnBps":600}],"dependsOnGoalIds":[],"notes":"Updated college savings goal."}`
				goalOld := `{"id":"goal-old-car","name":"Legacy Vehicle Goal","category":"discretionary","status":"canceled","priority":"aspirational","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"discretionary","timingFlexibility":"flexible_months","maxDelayMonths":12},"ownerEntityIds":[],"beneficiaryEntityIds":[],"fundingSources":[],"dependsOnGoalIds":[]}`
				if err := writeC1("v1/householdgoal", "v1/householdgoalrev", "goal-education", 1, "2026-01-31", ts1, goalActiveV1); err != nil {
					return err
				}
				if err := writeC1("v1/householdgoal", "v1/householdgoalrev", "goal-education", 2, "2026-02-01", ts2, goalActiveV2); err != nil {
					return err
				}
				if err := writeC1("v1/householdgoal", "v1/householdgoalrev", "goal-old-car", 1, "2026-01-15", ts1, goalOld); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/householdgoal",
					RevisionCollection: "v1/householdgoalrev",
					EntityParts:        []string{"goal-old-car"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}

				evActiveV1 := `{"id":"ev-parental-leave","name":"Parental Leave","kind":"parental_leave","status":"hypothetical","eventDate":"2026-07-01","endDate":"2026-12-31","affectedEntityIds":["pat"],"affectedGoalIds":["goal-education"],"impacts":{"monthlyIncomeDelta":{"status":"known","value":{"currency":"USD","amount":"-3000.00"}},"monthlyExpenseDelta":{"status":"known","value":{"currency":"USD","amount":"500.00"}},"taxTreatment":"not_applicable"},"investMapping":{"earnerIndex":0},"notes":"Six-month leave."}`
				evActiveV2 := `{"id":"ev-parental-leave","name":"Parental Leave Revised","kind":"parental_leave","status":"planned","eventDate":"2026-07-01","endDate":"2026-12-31","affectedEntityIds":["pat"],"affectedGoalIds":["goal-education"],"impacts":{"monthlyIncomeDelta":{"status":"known","value":{"currency":"USD","amount":"-2800.00"}},"monthlyExpenseDelta":{"status":"known","value":{"currency":"USD","amount":"500.00"}},"taxTreatment":"not_applicable"},"investMapping":{"earnerIndex":0},"notes":"Confirmed leave."}`
				evOld := `{"id":"ev-old-move","name":"Canceled Relocation","kind":"relocation","status":"canceled","eventDate":"2026-09-01","affectedEntityIds":[],"affectedGoalIds":[],"impacts":{"taxTreatment":"not_applicable"}}`
				if err := writeC1("v1/householdlifeevent", "v1/householdlifeeventrev", "ev-parental-leave", 1, "2026-01-31", ts1, evActiveV1); err != nil {
					return err
				}
				if err := writeC1("v1/householdlifeevent", "v1/householdlifeeventrev", "ev-parental-leave", 2, "2026-02-01", ts2, evActiveV2); err != nil {
					return err
				}
				if err := writeC1("v1/householdlifeevent", "v1/householdlifeeventrev", "ev-old-move", 1, "2026-01-15", ts1, evOld); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/householdlifeevent",
					RevisionCollection: "v1/householdlifeeventrev",
					EntityParts:        []string{"ev-old-move"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}

				bpActiveV1 := `{"id":"default","name":"Household Baseline Plan","status":"active","bindings":{"scenarioId":"base","budgetCashMode":"live_budget_cash","bindAllActiveInvestmentAccounts":true,"investmentAccountIds":[],"bindAllActiveLoans":true,"lenderLoanIds":[],"bindAllActiveProperties":true,"realEstatePropertyIds":[],"bindAllActiveOtherAssets":true,"otherAssetIds":[],"bindAllActiveGoals":true,"goalIds":[],"bindAllPlannedLifeEvents":true,"lifeEventIds":[],"incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-01-15","maxAssumptionAgeDays":180,"maxObservationAgeDays":45,"horizonMonths":120,"inflationBps":250,"expectedReturnsBps":{"cashBps":300,"taxableBrokerageBps":600,"taxDeferredBps":600,"education529Bps":600},"assumedMonthlyIncome":{"currency":"USD","amount":"14000.00"},"assumedMonthlyExpenses":{"currency":"USD","amount":"9000.00"},"assumedMonthlyDebtService":{"currency":"USD","amount":"1000.00"},"effectiveTaxRateBps":2200,"filingStatus":"married_joint"},"notes":"Initial baseline."}`
				bpActiveV2 := `{"id":"default","name":"Household Baseline Plan v2","status":"active","bindings":{"scenarioId":"base","budgetCashMode":"live_budget_cash","bindAllActiveInvestmentAccounts":true,"investmentAccountIds":[],"bindAllActiveLoans":true,"lenderLoanIds":[],"bindAllActiveProperties":true,"realEstatePropertyIds":[],"bindAllActiveOtherAssets":true,"otherAssetIds":[],"bindAllActiveGoals":true,"goalIds":[],"bindAllPlannedLifeEvents":true,"lifeEventIds":[],"incomeSource":"budget_recurring","expenseSource":"budget_recurring"},"assumptions":{"assumptionsReviewedAt":"2026-02-01","maxAssumptionAgeDays":180,"maxObservationAgeDays":45,"horizonMonths":120,"inflationBps":250,"expectedReturnsBps":{"cashBps":300,"taxableBrokerageBps":600,"taxDeferredBps":600,"education529Bps":600},"assumedMonthlyIncome":{"currency":"USD","amount":"14000.00"},"assumedMonthlyExpenses":{"currency":"USD","amount":"9000.00"},"assumedMonthlyDebtService":{"currency":"USD","amount":"1000.00"},"effectiveTaxRateBps":2200,"filingStatus":"married_joint"},"notes":"Updated baseline."}`
				bpOld := `{"id":"draft-2025","name":"Prior Draft Plan","status":"archived","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2025-12-01","horizonMonths":60}}`
				if err := writeC1("v1/baselineplan", "v1/baselineplanrev", "default", 1, "2026-01-31", ts1, bpActiveV1); err != nil {
					return err
				}
				if err := writeC1("v1/baselineplan", "v1/baselineplanrev", "default", 2, "2026-02-01", ts2, bpActiveV2); err != nil {
					return err
				}
				if err := writeC1("v1/baselineplan", "v1/baselineplanrev", "draft-2025", 1, "2026-01-15", ts1, bpOld); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/baselineplan",
					RevisionCollection: "v1/baselineplanrev",
					EntityParts:        []string{"draft-2025"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}

				// Seed TaxYearPosition collections (migration 23): active (v1 -> v2) and tombstoned (v1 -> tombstone v2).
				typ2026V1 := `{"taxYear":2026,"filingStatus":"married_joint","priorYearSafeHarbor":{"returnFiled":true,"totalTax":{"currency":"USD","amount":"40000.00"},"agi":{"currency":"USD","amount":"150000.01"}},"carryforwards":{"shortTermCapitalLoss":{"currency":"USD","amount":"3500.00"},"longTermCapitalLoss":{"currency":"USD","amount":"1000.00"}},"estimatedTaxPayments":[{"id":"fed-q1","jurisdiction":"federal","quarter":1,"paymentDate":"2026-04-15","amount":{"currency":"USD","amount":"3000.00"}}],"withholdingSnapshots":[{"id":"w2-primary","source":"w2","jurisdiction":"federal","asOf":"2026-06-30","grossIncome":{"currency":"USD","amount":"120000.00"},"taxWithheld":{"currency":"USD","amount":"24000.00"},"additionalMedicareWithheld":{"currency":"USD","amount":"180.00"}}],"estimatedCurrentYearFederalTax":{"currency":"USD","amount":"52000.00"},"notes":"Mid-year 2026 tax-year position."}`
				typ2026V2 := `{"taxYear":2026,"filingStatus":"married_joint","priorYearSafeHarbor":{"returnFiled":true,"totalTax":{"currency":"USD","amount":"40000.00"},"agi":{"currency":"USD","amount":"150000.01"}},"carryforwards":{"shortTermCapitalLoss":{"currency":"USD","amount":"3500.00"},"longTermCapitalLoss":{"currency":"USD","amount":"1000.00"}},"estimatedTaxPayments":[{"id":"fed-q1","jurisdiction":"federal","quarter":1,"paymentDate":"2026-04-15","amount":{"currency":"USD","amount":"3000.00"}},{"id":"ca-q1","jurisdiction":"state","stateCode":"CA","quarter":1,"paymentDate":"2026-04-15","amount":{"currency":"USD","amount":"1250.00"}}],"withholdingSnapshots":[{"id":"w2-primary","source":"w2","jurisdiction":"federal","asOf":"2026-12-31","grossIncome":{"currency":"USD","amount":"240000.00"},"taxWithheld":{"currency":"USD","amount":"34000.00"},"additionalMedicareWithheld":{"currency":"USD","amount":"360.00"}}],"deductionsAndCredits":{"stateAndLocalTaxesPaid":{"currency":"USD","amount":"10000.00"}},"estimatedCurrentYearFederalTax":{"currency":"USD","amount":"52000.00"},"notes":"Updated 2026 tax-year position."}`
				typ2025Old := `{"taxYear":2025,"filingStatus":"married_joint","priorYearSafeHarbor":{"returnFiled":false,"totalTax":{"currency":"USD","amount":"0.00"},"agi":{"currency":"USD","amount":"0.00"}}}`
				if err := writeC1("v1/taxyearposition", "v1/taxyearpositionrev", "2026", 1, "2026-06-30", ts1, typ2026V1); err != nil {
					return err
				}
				if err := writeC1("v1/taxyearposition", "v1/taxyearpositionrev", "2026", 2, "2026-12-31", ts2, typ2026V2); err != nil {
					return err
				}
				if err := writeC1("v1/taxyearposition", "v1/taxyearpositionrev", "2025", 1, "2025-12-31", ts1, typ2025Old); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/taxyearposition",
					RevisionCollection: "v1/taxyearpositionrev",
					EntityParts:        []string{"2025"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}

				// Seed PrivateBusinessK1 collections (migration 24): active (v1 -> v2) and tombstoned (v1 -> tombstone v2).
				k1CedarV1 := `{"id":"cedar-lp-2026","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"estimated","activityType":"non_passive","ownershipPctBps":2500,"items":{"ordinaryBusinessIncome":{"currency":"USD","amount":"45000.00"},"guaranteedPayments":{"currency":"USD","amount":"12000.00"},"distributions":{"currency":"USD","amount":"30000.00"},"federalTaxWithheld":{"currency":"USD","amount":"1500.00"}},"capitalAccount":{"method":"tax_basis","beginningCapital":{"currency":"USD","amount":"125000.00"},"contributions":{"currency":"USD","amount":"10000.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"45000.00"},"otherIncreaseDecrease":{"currency":"USD","amount":"0.00"},"distributions":{"currency":"USD","amount":"30000.00"},"endingCapital":{"currency":"USD","amount":"150000.00"}},"notes":"Estimated 2026 Cedar LP K-1."}`
				k1CedarV2 := `{"id":"cedar-lp-2026","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","ownershipPctBps":2500,"items":{"ordinaryBusinessIncome":{"currency":"USD","amount":"48250.50"},"guaranteedPayments":{"currency":"USD","amount":"12000.00"},"interestIncome":{"currency":"USD","amount":"410.25"},"ordinaryDividends":{"currency":"USD","amount":"1200.00"},"qualifiedDividends":{"currency":"USD","amount":"950.00"},"netLongTermCapitalGain":{"currency":"USD","amount":"6340.00"},"distributions":{"currency":"USD","amount":"35000.00"},"federalTaxWithheld":{"currency":"USD","amount":"1500.00"},"stateTaxWithheld":{"currency":"USD","amount":"800.00"},"stateCode":"CA"},"capitalAccount":{"method":"tax_basis","beginningCapital":{"currency":"USD","amount":"125000.00"},"contributions":{"currency":"USD","amount":"10000.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"56200.75"},"otherIncreaseDecrease":{"currency":"USD","amount":"-450.75"},"distributions":{"currency":"USD","amount":"35000.00"},"endingCapital":{"currency":"USD","amount":"155750.00"}},"notes":"Final 2026 Cedar LP K-1."}`
				k1Old := `{"id":"maple-scorp-2025","assetId":"maple-scorp","taxYear":2025,"entityForm":"s_corp_1120s","status":"final","activityType":"passive","items":{"ordinaryBusinessIncome":{"currency":"USD","amount":"-10000.00"},"distributions":{"currency":"USD","amount":"0.00"}},"capitalAccount":{"method":"scorp_stock_basis","beginningCapital":{"currency":"USD","amount":"10000.00"},"contributions":{"currency":"USD","amount":"0.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"-10000.00"},"distributions":{"currency":"USD","amount":"0.00"},"endingCapital":{"currency":"USD","amount":"0.00"}}}`
				if err := writeC1("v1/privatebusinessk1", "v1/privatebusinessk1rev", "cedar-lp-2026", 1, "2026-03-15", ts1, k1CedarV1); err != nil {
					return err
				}
				if err := writeC1("v1/privatebusinessk1", "v1/privatebusinessk1rev", "cedar-lp-2026", 2, "2026-09-15", ts2, k1CedarV2); err != nil {
					return err
				}
				if err := writeC1("v1/privatebusinessk1", "v1/privatebusinessk1rev", "maple-scorp-2025", 1, "2025-12-31", ts1, k1Old); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/privatebusinessk1",
					RevisionCollection: "v1/privatebusinessk1rev",
					EntityParts:        []string{"maple-scorp-2025"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}

				// Seed C11 EvidenceRef and ExtractionIntake collections (migration 25): active (v1 -> v2) and tombstoned (v1 -> tombstone v2).
				c11ShaA := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
				c11ShaB := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
				c11EvActiveV1 := `{"id":"ev-policy-cov-2026","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","value":{"kind":"usd","usd":{"currency":"USD","amount":"1500000.00"}},"canonicalValue":"usd:150000000","documentRefId":"doc-policy-dec-2026","documentSha256":"` + c11ShaA + `","locator":{"pageStart":1,"pageEnd":2,"section":"Declarations","lineOrBox":"Box 4","characterSpan":"10:42"},"effectiveDate":"2026-03-15","observedAt":"2026-03-15T12:00:00Z","extractionMethod":"ocr_extraction","qualityState":"unverified_extraction","verificationStatus":"unverified","authorityRank":20,"modelConfidenceBps":9600,"extractionAgent":"local-ocr-v1","intakeId":"intake-policy-2026","evidenceDigest":"` + c11ShaB + `","notes":"Initial OCR extraction."}`
				c11EvActiveV2 := `{"id":"ev-policy-cov-2026","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","value":{"kind":"usd","usd":{"currency":"USD","amount":"1500000.00"}},"canonicalValue":"usd:150000000","documentRefId":"doc-policy-dec-2026","documentSha256":"` + c11ShaA + `","locator":{"pageStart":1,"pageEnd":2,"section":"Declarations","lineOrBox":"Box 4","characterSpan":"10:42"},"effectiveDate":"2026-03-15","observedAt":"2026-03-15T12:00:00Z","extractionMethod":"ocr_extraction","qualityState":"authoritative_observed","verificationStatus":"verified","authorityRank":10,"modelConfidenceBps":9600,"extractionAgent":"local-ocr-v1","intakeId":"intake-policy-2026","verifiedAt":"2026-03-16T09:00:00Z","verifiedByEntityId":"entity-alex","verificationNote":"Verified against signed declarations page.","relatedRevisions":[{"targetRef":{"domain":"insurance-policy","keyParts":["term-20y"]},"revision":"1"}],"evidenceDigest":"` + c11ShaB + `","notes":"Verified coverage amount."}`
				c11EvOld := `{"id":"ev-tax-agi-2025","targetRef":"tax:2025%2Fentity-alex","fieldPath":"/agi","value":{"kind":"usd","usd":{"currency":"USD","amount":"182500.25"}},"canonicalValue":"usd:18250025","effectiveDate":"2025-12-31","observedAt":"2026-01-15T08:00:00Z","extractionMethod":"manual_entry","qualityState":"manual_attested","verificationStatus":"verified","verifiedAt":"2026-01-15T08:05:00Z","verifiedByEntityId":"entity-alex","evidenceDigest":"` + c11ShaA + `"}`
				if err := writeC1("v1/evidenceref", "v1/evidencerefrev", "ev-policy-cov-2026", 1, "2026-03-15", ts1, c11EvActiveV1); err != nil {
					return err
				}
				if err := writeC1("v1/evidenceref", "v1/evidencerefrev", "ev-policy-cov-2026", 2, "2026-03-16", ts2, c11EvActiveV2); err != nil {
					return err
				}
				if err := writeC1("v1/evidenceref", "v1/evidencerefrev", "ev-tax-agi-2025", 1, "2025-12-31", ts1, c11EvOld); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/evidenceref",
					RevisionCollection: "v1/evidencerefrev",
					EntityParts:        []string{"ev-tax-agi-2025"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}

				c11IntakeActiveV1 := `{"id":"intake-policy-2026","documentRefId":"doc-policy-dec-2026","documentSha256":"` + c11ShaA + `","documentProfile":"insurance_policy","extractionMethod":"ocr_extraction","extractionAgent":"local-ocr-v1","completeness":"partial","contentDigest":"` + c11ShaB + `","extractedEvidenceIds":["ev-policy-cov-2026"],"unextractedFields":["/rider/waiverOfPremium"],"conflictCount":0,"warnings":["Page 3 table faintly scanned"],"observedAt":"2026-03-15T12:00:00Z","notes":"Initial pass."}`
				c11IntakeActiveV2 := `{"id":"intake-policy-2026","documentRefId":"doc-policy-dec-2026","documentSha256":"` + c11ShaA + `","documentProfile":"insurance_policy","extractionMethod":"hybrid_extraction","extractionAgent":"local-hybrid-v2","completeness":"complete","contentDigest":"` + c11ShaA + `","extractedEvidenceIds":["ev-policy-cov-2026"],"stagedProposalId":"prop-policy-2026","conflictCount":1,"observedAt":"2026-03-16T09:00:00Z","notes":"Full re-extraction."}`
				c11IntakeOld := `{"id":"intake-trust-2025","documentRefId":"doc-trust-2025","documentSha256":"` + c11ShaB + `","documentProfile":"trust","extractionMethod":"manual_entry","extractionAgent":"manual-review-v1","completeness":"complete","contentDigest":"` + c11ShaB + `","extractedEvidenceIds":["ev-tax-agi-2025"],"conflictCount":0,"observedAt":"2025-12-31T10:00:00Z"}`
				if err := writeC1("v1/extractionintake", "v1/extractionintakerev", "intake-policy-2026", 1, "2026-03-15", ts1, c11IntakeActiveV1); err != nil {
					return err
				}
				if err := writeC1("v1/extractionintake", "v1/extractionintakerev", "intake-policy-2026", 2, "2026-03-16", ts2, c11IntakeActiveV2); err != nil {
					return err
				}
				if err := writeC1("v1/extractionintake", "v1/extractionintakerev", "intake-trust-2025", 1, "2025-12-31", ts1, c11IntakeOld); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/extractionintake",
					RevisionCollection: "v1/extractionintakerev",
					EntityParts:        []string{"intake-trust-2025"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}

				// Seed updated and archived grants with two immutable usage receipts.
				a3Prohibited := `["external_money_movement","institution_beneficiary_change","legal_arrangement_change","mutate_beneficiaries","mutate_close_policy","mutate_estate_instrument","mutate_household_entity","mutate_household_mandate","mutate_ownership_edge","mutate_standing_authorization","mutate_strategic_plan","securities_trade_execution"]`
				a3GrantActiveV1 := `{"id":"grant-bookkeeper-2026","title":"Monthly Bookkeeping Grant","limits":{"merchant_rule_application":{},"statement_ingestion":{"single":{"currency":"USD","amount":"15000.00"},"cumulative":{"currency":"USD","amount":"50000.00"}}},"authorizedActors":["agent:bookkeeper","agent:closer"],"permittedDomains":["bank","brokerage"],"permittedAccounts":["bank:checking-main"],"requiredEvidence":{"requireCompletenessCloseReady":true,"minAuthorityRank":20,"requiredSourceDomains":["balances","transactions"]},"cumulativePeriod":"monthly","effectiveFrom":"2026-01-01","expiresAt":"2026-12-31","prohibitedActions":` + a3Prohibited + `,"approvedBy":["alex"],"snapshotDigest":"` + c11ShaA + `"}`
				a3GrantActiveV2 := `{"id":"grant-bookkeeper-2026","title":"Monthly Bookkeeping Grant Narrowed","limits":{"statement_ingestion":{"single":{"currency":"USD","amount":"10000.00"},"cumulative":{"currency":"USD","amount":"40000.00"}}},"authorizedActors":["agent:bookkeeper"],"permittedDomains":["bank"],"permittedAccounts":["bank:checking-main"],"requiredEvidence":{"requireCompletenessCloseReady":true,"minAuthorityRank":10,"requiredSourceDomains":["balances","transactions"]},"cumulativePeriod":"monthly","effectiveFrom":"2026-02-01","expiresAt":"2026-11-30","prohibitedActions":` + a3Prohibited + `,"approvedBy":["alex"],"snapshotDigest":"` + c11ShaB + `"}`
				a3GrantOld := `{"id":"grant-legacy-2025","title":"Legacy 2025 Grant","limits":{"monthly_close":{}},"authorizedActors":["agent:closer"],"requiredEvidence":{},"cumulativePeriod":"quarterly","effectiveFrom":"2025-01-01","expiresAt":"2025-12-31","revokedAt":"2025-12-15T18:00:00Z","revokedBy":"alex","revocationReason":"Year-end rotation","prohibitedActions":` + a3Prohibited + `,"approvedBy":["alex"]}`
				if err := writeC1("v1/standingauthorization", "v1/standingauthorizationrev", "grant-bookkeeper-2026", 1, "2026-01-01", ts1, a3GrantActiveV1); err != nil {
					return err
				}
				if err := writeC1("v1/standingauthorization", "v1/standingauthorizationrev", "grant-bookkeeper-2026", 2, "2026-02-01", ts2, a3GrantActiveV2); err != nil {
					return err
				}
				if err := writeC1("v1/standingauthorization", "v1/standingauthorizationrev", "grant-legacy-2025", 1, "2025-01-01", ts1, a3GrantOld); err != nil {
					return err
				}
				if err := storage.TombstoneDual(w, storage.DualWriteRequest{
					CurrentCollection:  "v1/standingauthorization",
					RevisionCollection: "v1/standingauthorizationrev",
					EntityParts:        []string{"grant-legacy-2025"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-02-02",
					RecordedAt:         ts2,
				}); err != nil {
					return err
				}

				a3UsageActive := `{"id":"usage-grant-bookkeeper-2026-2026-03-stmt-001","grantId":"grant-bookkeeper-2026","grantRevision":"2","periodKey":"2026-03","actorId":"agent:bookkeeper","operationClass":"statement_ingestion","operationName":"import-bank-statement","idempotencyKey":"stmt-2026-03-checking-main","absImpact":{"currency":"USD","amount":"4215.67"},"evidenceDigest":"` + c11ShaA + `","targetRefs":["bank:checking-main"],"recordedAsOf":"2026-03-15"}`
				a3UsageOld := `{"id":"usage-grant-legacy-2025-2025-Q4-close-001","grantId":"grant-legacy-2025","grantRevision":"1","periodKey":"2025-Q4","actorId":"agent:closer","operationClass":"monthly_close","operationName":"close-month","idempotencyKey":"close-2025-11","absImpact":{"currency":"USD","amount":"0.00"},"evidenceDigest":"` + c11ShaB + `","targetRefs":["month:2025-11"],"recordedAsOf":"2025-12-05"}`
				if err := writeC1("v1/standingauthusage", "v1/standingauthusagerev", "usage-grant-bookkeeper-2026-2026-03-stmt-001", 1, "2026-03-15", ts1, a3UsageActive); err != nil {
					return err
				}
				if err := writeC1("v1/standingauthusage", "v1/standingauthusagerev", "usage-grant-legacy-2025-2025-Q4-close-001", 1, "2025-12-05", ts1, a3UsageOld); err != nil {
					return err
				}

				a3ClosePolicyV1 := `{"reportingTimezone":"America/New_York","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7,"excludedCompletenessDomains":["payroll"],"excludedCompletenessTargets":["bank:checking-archive"]}`
				a3ClosePolicyV2 := `{"reportingTimezone":"America/Chicago","earliestEligibleDay":3,"targetCloseDay":6,"escalationDay":12,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":false,"quoteMaxAgeDays":5}`
				if err := writeC1("v1/closepolicy", "v1/closepolicyrev", "default", 1, "2026-01-01", ts1, a3ClosePolicyV1); err != nil {
					return err
				}
				return writeC1("v1/closepolicy", "v1/closepolicyrev", "default", 2, "2026-02-01", ts2, a3ClosePolicyV2)
			}); err != nil {
				bfStore.Close()
				t.Fatal(err)
			}
			if err := bfStore.Close(); err != nil {
				t.Fatal(err)
			}

			// Confirm ALL 77 logical collections are populated (count > 0).
			srcVerify, err := storage.VerifyStore(ctx, srcTarget)
			if err != nil {
				t.Fatal(err)
			}
			if len(srcVerify.Records) != len(expectedCollections) {
				t.Fatalf("expected %d collections in VerifyStore, got %d: %+v", len(expectedCollections), len(srcVerify.Records), srcVerify.Records)
			}
			for _, name := range expectedCollections {
				if srcVerify.Records[name] <= 0 {
					t.Fatalf("collection %q was not populated (count=%d): %+v", name, srcVerify.Records[name], srcVerify.Records)
				}
			}

			// Capture baseline public query outputs across every domain.
			type queryCheck struct {
				label string
				body  string
				args  []string
			}
			queries := []queryCheck{
				{"quotes", `{}`, []string{"ops", "list-quotes"}},
				{"scenarios", `{"includeArchived":true}`, []string{"ops", "list-scenarios"}},
				{"forecast", `{"scenario":"base","months":1}`, []string{"ops", "saved-forecast"}},
				{"budget-feb", `{"month":"2024-02"}`, []string{"ops", "budget-month"}},
				{"budget-mar", `{"month":"2024-03"}`, []string{"ops", "budget-month"}},
				{"history", `{"month":"2024-02","after_sequence":0}`, []string{"budget", "forecast-history", "-"}},
				{"merchant-rules", `{}`, []string{"ops", "merchant-rules"}},
				{"category-plan", `{"month":"2024-02","category":"groceries"}`, []string{"ops", "category-spending-plan"}},
				{"lender-loans", `{"includeArchived":true}`, []string{"ops", "list-lender-loans"}},
				{"archived-loan-reg", `{"loanId":"loan-archived","date":"2024-02-29"}`, []string{"ops", "loan-register"}},
				{"accounts", `{"includeArchived":true}`, []string{"ops", "list-investment-accounts"}},
				{"valuations", `{"account":"acct-hsa"}`, []string{"ops", "investment-valuations"}},
				{"fx-report", readExample("household-fx-report.json"), []string{"ops", "household-currency-report"}},
				{"equity-grants", `{"includeArchived":true}`, []string{"ops", "list-equity-grants"}},
				{"real-estate", `{"includeArchived":true}`, []string{"ops", "list-real-estate-properties"}},
				{"hsa-receipts", `{"includeArchived":true}`, []string{"ops", "list-hsa-receipts"}},
				{"household-state", `{}`, []string{"ops", "household-state"}},
				{"transfers", "", []string{"invest", "transfer", "-plan", "base", "-list"}},
				{"statement-accts", "", []string{"invest", "accounts", "-plan", "base"}},
				{"review-replay", "", []string{"review", "-plan", "base", "-replay", "2024-02-29"}},
				{"rentals-ref", "", []string{"data", "rentals"}},
			}
			baselines := make([]json.RawMessage, len(queries))
			for i, q := range queries {
				baselines[i] = operationResult(t, c, q.body, q.args...)
			}
			_ = savedReview

			verifyTarget := func(label, target string) {
				t.Helper()
				gotVerify, err := storage.VerifyStore(ctx, target)
				if err != nil {
					t.Fatalf("%s VerifyStore failed: %v", label, err)
				}
				if !reflect.DeepEqual(gotVerify.Records, srcVerify.Records) {
					t.Fatalf("%s VerifyStore counts diverged:\ngot:  %+v\nwant: %+v", label, gotVerify.Records, srcVerify.Records)
				}
				t.Setenv("PLANFI_DB", target)
				for i, q := range queries {
					got := operationResult(t, c, q.body, q.args...)
					var wantVal, gotVal any
					if err := json.Unmarshal(baselines[i], &wantVal); err != nil {
						t.Fatalf("%s baseline %s unmarshal: %v", label, q.label, err)
					}
					if err := json.Unmarshal(got, &gotVal); err != nil {
						t.Fatalf("%s target %s unmarshal: %v", label, q.label, err)
					}
					if !reflect.DeepEqual(wantVal, gotVal) {
						t.Fatalf("%s query %s diverged:\ngot:  %s\nwant: %s", label, q.label, string(got), string(baselines[i]))
					}
				}
				// Verify BLOB browser_backup byte-for-byte recovery.
				if gotOrig := c.must("", "data", "original", browserHash); gotOrig != browserRaw {
					t.Fatalf("%s browser_backup BLOB diverged", label)
				}
				// Verify 0-field import_receipt preserved (re-importing browser backup is a no-op).
				reimport := operationResult(t, c, "", "data", "migrate", browserPath)
				if field[int](t, reimport, "imported") != 0 || field[int](t, reimport, "alreadyImported") != 1 {
					t.Fatalf("%s import_receipt lost: re-migrate returned %s", label, string(reimport))
				}
				if strings.Contains(c.must("", "data", "list"), "sslmode=") {
					t.Fatalf("%s connection string leaked", label)
				}
			}

			// A. Export to private file (0600) and import into SQLite, memory, and (when postgres) postgres.
			snapPath := filepath.Join(c.dir, "all-21.snapshot.json")
			expOut := c.must("", "data", "export", snapPath)
			var expReceipt storage.SnapshotReceipt
			if err := json.Unmarshal([]byte(expOut), &expReceipt); err != nil {
				t.Fatal(err)
			}
			if expReceipt.Format != storage.SnapshotFormat || expReceipt.SHA256 == "" || !reflect.DeepEqual(expReceipt.Records, srcVerify.Records) {
				t.Fatalf("export receipt mismatch: %+v vs %+v", expReceipt, srcVerify.Records)
			}
			info, err := os.Stat(snapPath)
			if err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
				t.Fatalf("exported snapshot mode = %o, want 0600", info.Mode().Perm())
			}
			if _, err := c.call("", "data", "export", snapPath); err == nil {
				t.Fatal("data export overwrote existing file")
			}

			sqliteImportTarget := filepath.Join(c.dir, "imported-file.sqlite")
			t.Setenv("PLANFI_DB", sqliteImportTarget)
			impOut := c.must("", "data", "import", snapPath)
			var impReceipt storage.SnapshotReceipt
			if err := json.Unmarshal([]byte(impOut), &impReceipt); err != nil {
				t.Fatal(err)
			}
			if impReceipt.SHA256 != expReceipt.SHA256 || !reflect.DeepEqual(impReceipt.Records, srcVerify.Records) {
				t.Fatalf("import receipt mismatch: %+v vs %+v", impReceipt, expReceipt)
			}
			verifyTarget("export/import-file->sqlite", sqliteImportTarget)

			memImportTarget, _ := registerTestMemoryTarget(t)
			t.Setenv("PLANFI_DB", memImportTarget)
			c.must("", "data", "import", snapPath)
			verifyTarget("export/import-file->memory", memImportTarget)

			if backend == "postgres" {
				pgImportTarget := disposablePostgres(t)
				t.Setenv("PLANFI_DB", pgImportTarget)
				c.must("", "data", "import", snapPath)
				verifyTarget("export/import-file->postgres", pgImportTarget)
			}

			// B. Streaming stdout/stdin export/import.
			t.Setenv("PLANFI_DB", srcTarget)
			streamSnap := c.must("", "data", "export", "-")
			streamTarget, _ := registerTestMemoryTarget(t)
			t.Setenv("PLANFI_DB", streamTarget)
			c.must(streamSnap, "data", "import", "-")
			verifyTarget("export/import-stream->memory", streamTarget)

			// C. data copy round-trip across all 21 collections.
			t.Setenv("PLANFI_DB", srcTarget)
			copyDest := filepath.Join(c.dir, "copied-all.sqlite")
			c.must("", "data", "copy", copyDest)
			verifyTarget("data-copy->sqlite", copyDest)

			// D. data backup round-trip across all 21 collections.
			t.Setenv("PLANFI_DB", srcTarget)
			backupDest := filepath.Join(c.dir, "backed-up-all.sqlite")
			c.must("", "data", "backup", backupDest)
			verifyTarget("data-backup->sqlite", backupDest)

			// E. Atomicity / negative checks via CLI (corrupted SHA-256, truncated stream, malformed record, non-empty target).
			rawSnap, err := os.ReadFile(snapPath)
			if err != nil {
				t.Fatal(err)
			}
			corruptPath := c.write("corrupt.json", strings.Replace(string(rawSnap), expReceipt.SHA256, strings.Repeat("0", 64), 1))
			badSQLite := filepath.Join(c.dir, "never-created.sqlite")
			t.Setenv("PLANFI_DB", badSQLite)
			if _, err := c.call("", "data", "import", corruptPath); err == nil {
				t.Fatal("accepted corrupted SHA-256 snapshot")
			}
			if _, err := os.Stat(badSQLite); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("corrupted import created SQLite file: %v", err)
			}

			truncTarget, _ := registerTestMemoryTarget(t)
			t.Setenv("PLANFI_DB", truncTarget)
			if _, err := c.call(streamSnap[:len(streamSnap)/2], "data", "import", "-"); err == nil {
				t.Fatal("accepted truncated snapshot stream")
			}
			truncVerify, err := storage.VerifyStore(ctx, truncTarget)
			if err != nil {
				t.Fatal(err)
			}
			for col, count := range truncVerify.Records {
				if count != 0 {
					t.Fatalf("truncated import mutated %s (%d)", col, count)
				}
			}

			// Malformed record with recomputed valid SHA-256 (orphan assumption).
			var malformedSnap storage.Snapshot
			if err := json.Unmarshal(rawSnap, &malformedSnap); err != nil {
				t.Fatal(err)
			}
			for i := range malformedSnap.Collections {
				if malformedSnap.Collections[i].Name == "assumption" && len(malformedSnap.Collections[i].Records) > 0 {
					malformedSnap.Collections[i].Records[0].Parts = []string{"missing-scenario", "years"}
				}
			}
			// Recompute SHA-256 over canonical checksum body.
			sumBody, err := json.Marshal(struct {
				Format        string                       `json:"format"`
				SchemaVersion int                          `json:"schema_version"`
				Collections   []storage.SnapshotCollection `json:"collections"`
			}{
				Format:        malformedSnap.Format,
				SchemaVersion: malformedSnap.SchemaVersion,
				Collections:   malformedSnap.Collections,
			})
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(sumBody)
			malformedSnap.SHA256 = hex.EncodeToString(sum[:])
			malformedBytes, err := json.Marshal(malformedSnap)
			if err != nil {
				t.Fatal(err)
			}
			malformedTarget, _ := registerTestMemoryTarget(t)
			t.Setenv("PLANFI_DB", malformedTarget)
			if _, err := c.call(string(malformedBytes), "data", "import", "-"); err == nil {
				t.Fatal("accepted malformed orphan record snapshot")
			}
			malformedVerify, err := storage.VerifyStore(ctx, malformedTarget)
			if err != nil {
				t.Fatal(err)
			}
			for col, count := range malformedVerify.Records {
				if count != 0 {
					t.Fatalf("malformed import mutated %s (%d)", col, count)
				}
			}

			// Non-empty target fails atomically with zero mutation.
			t.Setenv("PLANFI_DB", sqliteImportTarget)
			if _, err := c.call("", "data", "import", snapPath); err == nil {
				t.Fatal("imported into non-empty SQLite target")
			}
			verifyTarget("non-empty-target-unchanged", sqliteImportTarget)
		})
	}
}

func TestSQLitePrimaryDBPermissionsAndConcurrentReads(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "household.sqlite")
	h, err := planning.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("planning.Open SQLite mode = %04o, want 0600", info.Mode().Perm())
		}
	}

	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(123456), ""); err != nil {
		t.Fatal(err)
	}
	price, err := planning.ParseUnitPrice("42.125")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
		Symbol: "DEMO",
		Price:  price,
		AsOf:   time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC),
		Source: "synthetic",
	}}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			m, err := h.MonthlyBudget(ctx, "2026-01")
			if err != nil {
				t.Error(err)
				return
			}
			v, known := m.Closing.Value()
			if !known || v.Cents() != 123456 {
				t.Errorf("unexpected closing cash: %+v", m.Closing)
			}
			quotes, err := h.Quotes(ctx, []string{"DEMO"})
			if err != nil || len(quotes) != 1 || quotes[0].Price.String() != "42.125" {
				t.Errorf("unexpected quotes: %+v (%v)", quotes, err)
			}
		})
	}
	wg.Wait()
}

func registerDisposableMemoryTarget(t *testing.T, st household.Store) string {
	t.Helper()
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatal(err)
	}
	scheme := "teststate" + hex.EncodeToString(suffix[:])
	if err := planning.RegisterStore(scheme, func(context.Context, string) (household.Store, error) {
		return borrowed{st}, nil
	}); err != nil {
		t.Fatal(err)
	}
	return scheme + "://household"
}

func TestStateSummaryCanonicalCrossBackendAndCopy(t *testing.T) {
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
		if _, err := h.CreateScenario(ctx, "base", testPlan()); err != nil {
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

	assertCopyPreservesState := func(t *testing.T, label, src, dst string, want planning.HouseholdState) {
		t.Helper()
		if err := storage.Copy(ctx, src, dst); err != nil {
			t.Fatalf("%s storage.Copy failed: %v", label, err)
		}
		copiedH, err := planning.Open(ctx, dst)
		if err != nil {
			t.Fatalf("%s open destination failed: %v", label, err)
		}
		defer copiedH.Close()
		got, err := copiedH.StateSummary(ctx)
		if err != nil {
			t.Fatalf("%s StateSummary failed: %v", label, err)
		}
		if !reflect.DeepEqual(want, got) {
			t.Fatalf("%s changed StateSummary:\nwant: %+v\ngot:  %+v", label, want, got)
		}
	}

	// 1. SQLite baseline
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

	// 2. Memory parity + SQLite <-> memory storage.Copy parity
	memStore := memory.New()
	defer memStore.Close()
	memTarget := registerDisposableMemoryTarget(t, memStore)
	memH, err := planning.WithStore(borrowed{memStore})
	if err != nil {
		t.Fatal(err)
	}
	defer memH.Close()
	memState := populateDeterministic(t, memStore, memH)
	if !reflect.DeepEqual(sqlState, memState) {
		t.Fatalf("sqlite vs memory StateSummary mismatch:\nsqlite: %+v\nmemory: %+v", sqlState, memState)
	}

	memDestStore := memory.New()
	defer memDestStore.Close()
	memDestTarget := registerDisposableMemoryTarget(t, memDestStore)
	assertCopyPreservesState(t, "sqlite->memory", sqlPath, memDestTarget, sqlState)
	assertCopyPreservesState(t, "memory->sqlite", memTarget, filepath.Join(t.TempDir(), "from-memory.sqlite"), sqlState)

	// 3. PostgreSQL parity + SQLite/memory <-> PostgreSQL storage.Copy parity (gated on PLANFI_TEST_POSTGRES)
	t.Run("postgres", func(t *testing.T) {
		pgURL := disposablePostgres(t)
		pgStore, err := postgres.Open(ctx, pgURL)
		if err != nil {
			t.Fatal(err)
		}
		pgH, err := planning.WithStore(pgStore)
		if err != nil {
			t.Fatal(err)
		}
		pgState := populateDeterministic(t, pgStore, pgH)
		if err := pgH.Close(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(sqlState, pgState) {
			t.Fatalf("sqlite vs postgres StateSummary mismatch:\nsqlite:   %+v\npostgres: %+v", sqlState, pgState)
		}
		if !reflect.DeepEqual(memState, pgState) {
			t.Fatalf("memory vs postgres StateSummary mismatch:\nmemory:   %+v\npostgres: %+v", memState, pgState)
		}

		assertCopyPreservesState(t, "sqlite->postgres", sqlPath, disposablePostgres(t), sqlState)
		assertCopyPreservesState(t, "postgres->sqlite", pgURL, filepath.Join(t.TempDir(), "from-postgres.sqlite"), sqlState)

		pgToMemStore := memory.New()
		defer pgToMemStore.Close()
		assertCopyPreservesState(t, "postgres->memory", pgURL, registerDisposableMemoryTarget(t, pgToMemStore), sqlState)
		assertCopyPreservesState(t, "memory->postgres", memTarget, disposablePostgres(t), sqlState)
	})
}

func TestCurrencyPostingSplitsAcrossStores(t *testing.T) {
	var canonicalGo, canonicalCLI string

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			c := isolatedCLI(t)
			target := os.Getenv("PLANFI_DB")
			ctx := t.Context()
			var h *planning.Household
			var err error
			switch backend {
			case "postgres":
				target = disposablePostgres(t)
				h, err = planning.Open(ctx, target)
			case "sqlite":
				h, err = planning.Open(ctx, target)
			case "memory":
				store := memory.New()
				defer store.Close()
				var suffix [6]byte
				rand.Read(suffix[:])
				scheme := "cursplit" + hex.EncodeToString(suffix[:])
				target = scheme + "://example"
				if err := planning.RegisterStore(scheme, func(context.Context, string) (household.Store, error) { return borrowed{store}, nil }); err != nil {
					t.Fatal(err)
				}
				h, err = planning.WithStore(borrowed{store})
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { h.Close() }()
			t.Setenv("PLANFI_DB", target)

			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveExchangeRates(ctx, planning.SaveExchangeRatesRequest{Rates: []planning.StatementQuote{
				{BaseCurrency: "EUR", QuoteCurrency: "JPY", Rate: "200", Date: "2026-01-01", Source: "store-parity"},
			}}); err != nil {
				t.Fatal(err)
			}

			// Save legacy single-category postings first to confirm 100% backward compatibility.
			legacy := planning.SaveCurrencyBudgetRecordsRequest{
				Accounts: []planning.CurrencyAccount{
					{ID: "eur-cash", Date: "2026-01-01", Opening: planning.CurrencyAmount{Currency: "EUR", Amount: "250.00"}},
					{ID: "jpy-cash", Date: "2026-01-01", Opening: planning.CurrencyAmount{Currency: "JPY", Amount: "5000"}},
				},
				Targets: []planning.CurrencyBudgetTarget{
					{Month: "2026-01", Category: "groceries", Target: planning.CurrencyAmount{Currency: "EUR", Amount: "120.00"}},
				},
				Postings: []planning.CurrencyPosting{
					{ID: "legacy-single", Date: "2026-01-04", Account: "eur-cash", Kind: "expense", Amount: planning.CurrencyAmount{Currency: "EUR", Amount: "15.00"}, Category: "dining"},
					{ID: "legacy-refund", Date: "2026-01-05", Account: "eur-cash", Kind: "refund", Amount: planning.CurrencyAmount{Currency: "EUR", Amount: "5.00"}, Category: "dining"},
				},
			}
			if s, err := h.SaveCurrencyBudgetRecords(ctx, legacy); err != nil || s.Saved != 5 {
				t.Fatalf("%s legacy save = %+v, err=%v", backend, s, err)
			}

			// Save 140.00 EUR split via CLI JSON and 1500 JPY split + split refund via Go API.
			c.must(`{"postings":[{"id":"eur-split","date":"2026-01-10","account":"eur-cash","kind":"expense","amount":{"currency":"EUR","amount":"140.00"},"allocations":[{"category":"groceries","amount":{"currency":"EUR","amount":"90.00"}},{"category":"household","amount":{"currency":"EUR","amount":"50.00"}}]}]}`, "--json", "ops", "save-currency-budget-records")
			if s, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				Postings: []planning.CurrencyPosting{
					{
						ID:      "jpy-split",
						Date:    "2026-01-10",
						Account: "jpy-cash",
						Kind:    "expense",
						Amount:  planning.CurrencyAmount{Currency: "JPY", Amount: "1500"},
						Allocations: []planning.CurrencyPostingAllocation{
							{Category: "groceries", Amount: planning.CurrencyAmount{Currency: "JPY", Amount: "1000"}},
							{Category: "household", Amount: planning.CurrencyAmount{Currency: "JPY", Amount: "500"}},
						},
					},
					{
						ID:      "eur-split-refund",
						Date:    "2026-01-12",
						Account: "eur-cash",
						Kind:    "refund",
						Amount:  planning.CurrencyAmount{Currency: "EUR", Amount: "30.00"},
						Allocations: []planning.CurrencyPostingAllocation{
							{Category: "groceries", Amount: planning.CurrencyAmount{Currency: "EUR", Amount: "20.00"}},
							{Category: "household", Amount: planning.CurrencyAmount{Currency: "EUR", Amount: "10.00"}},
						},
					},
				},
			}); err != nil || s.Saved != 2 {
				t.Fatalf("%s split save = %+v, err=%v", backend, s, err)
			}

			// Reopen persistent stores to verify serialized CurrencyPosting records survive round-trip cleanly.
			if backend != "memory" {
				h.Close()
				h, err = planning.Open(ctx, target)
				if err != nil {
					t.Fatal(err)
				}
			}

			got, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-01-31"})
			if err != nil {
				t.Fatal(err)
			}
			// eur-cash: 250.00 - 15.00 + 5.00 - 140.00 + 30.00 = 130.00 EUR.
			// jpy-cash: 5000 - 1500 = 3500 JPY (= 17.50 EUR).
			// netWorth: 147.50 EUR.
			if got.NetWorth.Value == nil || got.NetWorth.Value.Amount != "147.50" {
				t.Fatalf("%s netWorth = %+v, want 147.50 EUR", backend, got.NetWorth)
			}
			cats := map[string]string{}
			for _, cat := range got.Categories {
				cats[cat.Category] = cat.Spending.Value.Amount
			}
			// dining: 10.00; groceries: 90.00 + 5.00 - 20.00 = 75.00; household: 50.00 + 2.50 - 10.00 = 42.50.
			if cats["dining"] != "10.00" || cats["groceries"] != "75.00" || cats["household"] != "42.50" {
				t.Fatalf("%s categories = %+v", backend, cats)
			}

			gotGoBytes, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			gotCLI := c.must(`{"asOf":"2026-01-31"}`, "--json", "ops", "household-currency-report")
			if canonicalGo == "" {
				canonicalGo = string(gotGoBytes)
				canonicalCLI = gotCLI
			} else {
				if string(gotGoBytes) != canonicalGo {
					t.Fatalf("%s Go report diverged:\ngot:  %s\nwant: %s", backend, gotGoBytes, canonicalGo)
				}
				if gotCLI != canonicalCLI {
					t.Fatalf("%s CLI report diverged:\ngot:  %s\nwant: %s", backend, gotCLI, canonicalCLI)
				}
			}

			// Invalid CLI split requests fail with invalid_input + exact JSON pointer and zero mutation.
			for _, tc := range []struct {
				name    string
				body    string
				pointer string
			}{
				{
					name:    "both category and allocations",
					body:    `{"postings":[{"id":"bad-both","date":"2026-01-15","account":"eur-cash","kind":"expense","amount":{"currency":"EUR","amount":"140.00"},"category":"groceries","allocations":[{"category":"groceries","amount":{"currency":"EUR","amount":"90.00"}},{"category":"household","amount":{"currency":"EUR","amount":"50.00"}}]}]}`,
					pointer: "/postings/0/allocations",
				},
				{
					name:    "mismatched currency",
					body:    `{"postings":[{"id":"bad-cur","date":"2026-01-15","account":"eur-cash","kind":"expense","amount":{"currency":"EUR","amount":"140.00"},"allocations":[{"category":"groceries","amount":{"currency":"EUR","amount":"90.00"}},{"category":"household","amount":{"currency":"GBP","amount":"50.00"}}]}]}`,
					pointer: "/postings/0/allocations/1/amount",
				},
				{
					name:    "duplicate category",
					body:    `{"postings":[{"id":"bad-dup","date":"2026-01-15","account":"eur-cash","kind":"expense","amount":{"currency":"EUR","amount":"140.00"},"allocations":[{"category":"groceries","amount":{"currency":"EUR","amount":"90.00"}},{"category":"groceries","amount":{"currency":"EUR","amount":"50.00"}}]}]}`,
					pointer: "/postings/0/allocations/1/category",
				},
				{
					name:    "non-positive minor units",
					body:    `{"postings":[{"id":"bad-zero","date":"2026-01-15","account":"jpy-cash","kind":"expense","amount":{"currency":"JPY","amount":"1500"},"allocations":[{"category":"groceries","amount":{"currency":"JPY","amount":"1500"}},{"category":"household","amount":{"currency":"JPY","amount":"0"}}]}]}`,
					pointer: "/postings/0/allocations/1/amount",
				},
				{
					name:    "off-by-1 minor unit EUR",
					body:    `{"postings":[{"id":"bad-sum-eur","date":"2026-01-15","account":"eur-cash","kind":"expense","amount":{"currency":"EUR","amount":"140.00"},"allocations":[{"category":"groceries","amount":{"currency":"EUR","amount":"90.00"}},{"category":"household","amount":{"currency":"EUR","amount":"49.99"}}]}]}`,
					pointer: "/postings/0/allocations",
				},
				{
					name:    "off-by-1 minor unit JPY",
					body:    `{"postings":[{"id":"bad-sum-jpy","date":"2026-01-15","account":"jpy-cash","kind":"expense","amount":{"currency":"JPY","amount":"1500"},"allocations":[{"category":"groceries","amount":{"currency":"JPY","amount":"1000"}},{"category":"household","amount":{"currency":"JPY","amount":"501"}}]}]}`,
					pointer: "/postings/0/allocations",
				},
			} {
				out, err := c.call(tc.body, "--json", "ops", "save-currency-budget-records")
				if err == nil {
					t.Fatalf("%s/%s unexpectedly succeeded: %s", backend, tc.name, out)
				}
				var env envelope
				if json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "invalid_input" || env.Error.Pointer != tc.pointer {
					t.Fatalf("%s/%s expected invalid_input at %s, got %s", backend, tc.name, tc.pointer, out)
				}
			}
			if afterCLI := c.must(`{"asOf":"2026-01-31"}`, "--json", "ops", "household-currency-report"); afterCLI != canonicalCLI {
				t.Fatalf("%s invalid CLI split mutated state:\ngot:  %s\nwant: %s", backend, afterCLI, canonicalCLI)
			}
		})
	}
}

func TestOwnershipAC1LifecycleAndStoreParity(t *testing.T) {
	ctx := t.Context()

	type c1RevisionSummary struct {
		Collection  string
		EntityKey   string
		Revision    planning.Revision
		Status      planning.EnvelopeStatus
		EffectiveAt string
		Payload     json.RawMessage
	}

	readC1Revisions := func(t *testing.T, target string) ([]household.Record, []c1RevisionSummary) {
		t.Helper()
		var rawAll []household.Record
		var summaries []c1RevisionSummary
		if err := storage.InspectRecords(ctx, target, func(r household.Reader, _ int) error {
			for _, col := range []string{"v1/householdentityrev", "v1/estateinstrumentrev", "v1/ownershipedgerev"} {
				rows, err := r.Scan(col, household.ScanOptions{})
				if err != nil {
					return err
				}
				for _, row := range rows {
					rawAll = append(rawAll, household.Record{
						Parts: append([]string{col}, row.Parts...),
						Value: append([]byte(nil), row.Value...),
					})
					var rec storage.RevisionRecord
					if err := json.Unmarshal(row.Value, &rec); err != nil {
						return err
					}
					env, err := planning.DecodeVersioned[json.RawMessage]([]byte(rec.Envelope), 1, nil)
					if err != nil {
						return err
					}
					summaries = append(summaries, c1RevisionSummary{
						Collection:  col,
						EntityKey:   row.Parts[0],
						Revision:    env.Revision,
						Status:      env.Status,
						EffectiveAt: env.EffectiveAt,
						Payload:     env.Payload,
					})
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("readC1Revisions(%s): %v", target, err)
		}
		return rawAll, summaries
	}

	var baselineSummaries []c1RevisionSummary

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var target string
			var h *planning.Household
			var err error

			switch backend {
			case "memory":
				var st household.Store
				target, st = registerTestMemoryTarget(t)
				h, err = planning.WithStore(borrowed{st})
			case "sqlite":
				srcFixture := filepath.Join("..", "..", "testdata", "upgrade-corpus", "v0.1.0-schema13", "household.sqlite")
				rawFixture, readErr := os.ReadFile(srcFixture)
				if readErr != nil {
					t.Fatalf("read pre-C1 schema13 fixture: %v", readErr)
				}
				target = filepath.Join(t.TempDir(), "pre-c1-schema13.sqlite")
				if writeErr := os.WriteFile(target, rawFixture, 0o600); writeErr != nil {
					t.Fatalf("write pre-C1 sqlite copy: %v", writeErr)
				}
				h, err = planning.Open(ctx, target)
				if err != nil && strings.Contains(err.Error(), "this build omits SQLite") {
					t.Skip("SQLite disabled under planfi_nosqlite build tag")
				}
			case "postgres":
				target = disposablePostgres(t)
				h, err = planning.Open(ctx, target)
			}
			if err != nil {
				t.Fatalf("open %s household: %v", backend, err)
			}
			defer h.Close()

			// 1. Pre-C1 baseline starts with empty C1 domains and passes VerifyStore (migrated to v14 on SQLite).
			preState, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("pre-C1 StateSummary: %v", err)
			}
			if preState.HouseholdEntities.Count != 0 || preState.EstateInstruments.Count != 0 || preState.OwnershipEdges.Count != 0 {
				t.Fatalf("expected empty pre-C1 domains, got %+v", preState)
			}
			if ents, err := h.ListHouseholdEntities(ctx); err != nil || len(ents) != 0 {
				t.Fatalf("pre-C1 ListHouseholdEntities = (%d, %v)", len(ents), err)
			}
			if insts, err := h.ListEstateInstruments(ctx); err != nil || len(insts) != 0 {
				t.Fatalf("pre-C1 ListEstateInstruments = (%d, %v)", len(insts), err)
			}
			if edges, err := h.ListOwnershipEdges(ctx); err != nil || len(edges) != 0 {
				t.Fatalf("pre-C1 ListOwnershipEdges = (%d, %v)", len(edges), err)
			}
			if ver, err := storage.VerifyStore(ctx, target); err != nil || (backend == "sqlite" && ver.SchemaVersion != storage.Version) {
				t.Fatalf("pre-C1 VerifyStore = (%+v, %v)", ver, err)
			}

			// Verify pre-C1 snapshot compatibility (schema_version=13 omitting C1 collections imports cleanly into a fresh target).
			var preSnapBuf bytes.Buffer
			if _, err := storage.ExportSnapshot(ctx, target, &preSnapBuf); err != nil {
				t.Fatalf("export pre-C1 snapshot: %v", err)
			}
			var legacySnap storage.Snapshot
			if err := json.Unmarshal(preSnapBuf.Bytes(), &legacySnap); err != nil {
				t.Fatalf("unmarshal pre-C1 snapshot: %v", err)
			}
			legacySnap.SchemaVersion = 13
			filteredCols := make([]storage.SnapshotCollection, 0, len(legacySnap.Collections))
			for _, sc := range legacySnap.Collections {
				switch sc.Name {
				case "householdentity", "householdentityrev", "estateinstrument", "estateinstrumentrev", "ownershipedge", "ownershipedgerev":
					continue
				}
				filteredCols = append(filteredCols, sc)
			}
			legacySnap.Collections = filteredCols
			checksumBody, err := json.Marshal(struct {
				Format        string                       `json:"format"`
				SchemaVersion int                          `json:"schema_version"`
				Collections   []storage.SnapshotCollection `json:"collections"`
			}{
				Format:        legacySnap.Format,
				SchemaVersion: legacySnap.SchemaVersion,
				Collections:   legacySnap.Collections,
			})
			if err != nil {
				t.Fatal(err)
			}
			legacyDigest := sha256.Sum256(checksumBody)
			legacySnap.SHA256 = hex.EncodeToString(legacyDigest[:])
			legacySnapBytes, err := json.Marshal(legacySnap)
			if err != nil {
				t.Fatal(err)
			}
			legacyImportTarget, legacyImportStore := registerTestMemoryTarget(t)
			if _, err := storage.ImportSnapshot(ctx, legacyImportTarget, bytes.NewReader(legacySnapBytes)); err != nil {
				t.Fatalf("import pre-C1 legacy snapshot: %v", err)
			}
			legacyH, err := planning.WithStore(borrowed{legacyImportStore})
			if err != nil {
				t.Fatal(err)
			}
			legacyState, err := legacyH.StateSummary(ctx)
			_ = legacyH.Close()
			if err != nil || legacyState.HouseholdEntities.Count != 0 || legacyState.EstateInstruments.Count != 0 || legacyState.OwnershipEdges.Count != 0 {
				t.Fatalf("legacy pre-C1 snapshot import state = (%+v, %v)", legacyState, err)
			}

			// 2. Seed AC-1 synthetic family entities (Alex, Ren, child Kit, successor Jo, Elm Trust,
			// legacy escaped person "A:B 1", plus archivable LLC).
			for _, ent := range []planning.HouseholdEntity{
				{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				{ID: "ren", Kind: planning.HouseholdEntityPerson, DisplayName: "Ren Rivera"},
				{ID: "kit", Kind: planning.HouseholdEntityPerson, DisplayName: "Kit Rivera"},
				{ID: "jo", Kind: planning.HouseholdEntityPerson, DisplayName: "Jo Rivera"},
				{ID: "elm", Kind: planning.HouseholdEntityTrust, DisplayName: "Elm Revocable Living Trust"},
				{ID: "A:B 1", Kind: planning.HouseholdEntityPerson, DisplayName: "Legacy Escaped Holder"},
				{ID: "temp-llc", Kind: planning.HouseholdEntityLLC, DisplayName: "Temporary Holding LLC"},
			} {
				if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
					Payload:       ent,
					EffectiveAt:   "2026-06-01",
					ActorEntityID: "entity:alex",
					SourceDocID:   "doc:c1-intake",
				}); err != nil {
					t.Fatalf("SaveHouseholdEntity(%s): %v", ent.ID, err)
				}
			}

			// 3. Seed AC-1 estate instruments: joint revocable trust (co-grantors/co-trustees p1 + successor p2),
			// will with executor + Kit guardian, fin_poa, and med_poa.
			for _, inst := range []planning.EstateInstrument{
				{
					ID:          "elm-trust",
					Kind:        planning.EstateInstrumentRevocableTrust,
					SubjectRefs: []planning.AssetRef{"entity:elm"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleGrantor, EntityRef: "entity:alex", Priority: 1},
						{Role: planning.EstateRoleGrantor, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
						{Role: planning.EstateRoleTrustee, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleSuccessorTrustee, EntityRef: "entity:jo", Priority: 2},
					},
				},
				{
					ID:          "alex-will",
					Kind:        planning.EstateInstrumentWill,
					SubjectRefs: []planning.AssetRef{"entity:alex"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleExecutor, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleExecutor, EntityRef: "entity:jo", Priority: 2},
						{Role: planning.EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1, WardRef: "entity:kit"},
					},
				},
				{
					ID:          "alex-fin-poa",
					Kind:        planning.EstateInstrumentFinPOA,
					SubjectRefs: []planning.AssetRef{"entity:alex"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleAgent, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleAgent, EntityRef: "entity:jo", Priority: 2},
					},
				},
				{
					ID:          "alex-med-poa",
					Kind:        planning.EstateInstrumentMedPOA,
					SubjectRefs: []planning.AssetRef{"entity:alex"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleAgent, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleAgent, EntityRef: "entity:jo", Priority: 2},
					},
				},
			} {
				if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
					Payload:     inst,
					EffectiveAt: "2026-06-01",
					SourceDocID: "doc:estate-signing",
				}); err != nil {
					t.Fatalf("SaveEstateInstrument(%s): %v", inst.ID, err)
				}
			}

			// 4. Seed native assets including a legacy account ID needing AssetRef percent-escaping ("A:B 1" -> account:A%3AB%201).
			for _, acct := range []planning.InvestmentAccount{
				{
					ID: "A:B 1", Name: "Legacy Escaped Account", Owners: []string{"Legacy Label"},
					Institution: "Example Custody", Kind: "brokerage", AsOf: "2026-06-01",
					Balance: planning.KnownBalance(planning.USDFromCents(0)),
				},
				{
					ID: "c1-ira-alex", Name: "Alex IRA", Owners: []string{"Alex"},
					Institution: "Example Custody", Kind: "traditional-ira", AsOf: "2026-06-01",
					Balance: planning.KnownBalance(planning.USDFromCents(15000000)),
				},
			} {
				if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct}); err != nil {
					t.Fatalf("SaveInvestmentAccount(%s): %v", acct.ID, err)
				}
			}
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID: "c1-home", Name: "C1 Primary Home", Kind: "primary_residence", Owner: "Alex & Ren",
					PurchaseDate: "2020-06-01", PurchasePrice: planning.USDFromCents(70000000),
					PrimaryResidenceStartDate: "2020-06-01", PrimaryResidenceEndDate: "2026-06-01",
				},
			}); err != nil {
				t.Fatalf("SaveRealEstateProperty: %v", err)
			}
			shares50, err := planning.ParseShareQuantity("50")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant: planning.EquityGrant{
					ID: "c1-rsu", Kind: "rsu", Symbol: "ACME", Owner: "Alex",
					GrantDate: "2025-06-01", TotalShares: shares50,
					VestingSchedule: []planning.EquityVestTranche{{ID: "t1", VestDate: "2026-06-01", Shares: shares50}},
				},
			}); err != nil {
				t.Fatalf("SaveEquityGrant: %v", err)
			}

			// 5. Create OwnershipEdges across native (escaped account, IRA, property, grant) and declared (policy, other) assets.
			escapedRef, err := planning.FormatAssetRef(planning.AssetRefAccount, "A:B 1")
			if err != nil || escapedRef != "account:A%3AB%201" {
				t.Fatalf("FormatAssetRef(A:B 1) = (%q, %v)", escapedRef, err)
			}
			for _, edge := range []planning.OwnershipEdge{
				{
					AssetRef:       "property:c1-home",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alex", "entity:ren"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
					FundingStatus:  planning.OwnershipFundingPending,
					Owners: []planning.OwnershipShare{
						{EntityRef: "entity:alex", Bps: 5000},
						{EntityRef: "entity:ren", Bps: 5000},
					},
					Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
					TransferEvidence: planning.TransferEvidenceSurvivorship,
					VerifiedAsOf:     "2026-06-01",
				},
				{
					AssetRef:       escapedRef,
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:A%3AB%201"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:A%3AB%201"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:A%3AB%201", Bps: 10000}},
				},
				{
					AssetRef:       "account:c1-ira-alex",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
					Beneficiaries: planning.BeneficiaryDesignations{
						Applicability: planning.BeneficiaryApplicabilityDesignated,
						Primary:       []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
						Contingent: []planning.OwnershipShare{
							{EntityRef: "entity:kit", Bps: 5000},
							{EntityRef: "entity:jo", Bps: 5000},
						},
					},
					VerifiedAsOf: "2026-06-01",
				},
				{
					AssetRef:       "grant:c1-rsu",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				},
				{
					AssetRef:       "policy:c1-term-life",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
					Beneficiaries: planning.BeneficiaryDesignations{
						Applicability: planning.BeneficiaryApplicabilityDesignated,
						Primary:       []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
					},
				},
				{
					AssetRef:       "other:c1-archive-me",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleLLC, HolderRefs: []planning.AssetRef{"entity:temp-llc"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleLLC, HolderRefs: []planning.AssetRef{"entity:temp-llc"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:temp-llc", Bps: 10000}},
				},
			} {
				if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
					Payload:     edge,
					EffectiveAt: "2026-06-01",
					SourceDocID: "doc:title-review",
				}); err != nil {
					t.Fatalf("SaveOwnershipEdge(%s): %v", edge.AssetRef, err)
				}
			}

			// 6. Failed writes (unresolvable person ref, person as trust title, duplicate appointment,
			// archiving referenced entity) must reject and leave HouseholdState counts/digests unchanged.
			stateBeforeFailures, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload: planning.EstateInstrument{
					ID:           "bad-ghost",
					Kind:         planning.EstateInstrumentWill,
					SubjectRefs:  []planning.AssetRef{"entity:ghost"},
					Appointments: []planning.EstateAppointment{},
				},
				EffectiveAt: "2026-06-02",
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected invalid_input for ghost ref, got %v", err)
			}
			if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload: planning.EstateInstrument{
					ID:          "bad-dup",
					Kind:        planning.EstateInstrumentWill,
					SubjectRefs: []planning.AssetRef{"entity:alex"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleExecutor, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleExecutor, EntityRef: "entity:ren", Priority: 2},
					},
				},
				EffectiveAt: "2026-06-02",
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected invalid_input for duplicate appointment, got %v", err)
			}
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "policy:bad-trust-person",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:alex"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:alex"}},
					FundingStatus:  planning.OwnershipFundingFunded,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				},
				EffectiveAt: "2026-06-02",
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected invalid_input for person as trust title, got %v", err)
			}
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID: "temp-llc", EffectiveAt: "2026-06-02", ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected archive of edge-referenced temp-llc to fail, got %v", err)
			}
			stateAfterFailures, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if stateAfterFailures.Digest != stateBeforeFailures.Digest ||
				stateAfterFailures.HouseholdEntities != stateBeforeFailures.HouseholdEntities ||
				stateAfterFailures.EstateInstruments != stateBeforeFailures.EstateInstruments ||
				stateAfterFailures.OwnershipEdges != stateBeforeFailures.OwnershipEdges {
				t.Fatalf("failed writes mutated HouseholdState:\nbefore=%+v\nafter=%+v", stateBeforeFailures, stateAfterFailures)
			}

			// 7. Concurrent replace on property:c1-home at rev "1" -> single winner at rev "2", then stale retry -> rev "3".
			const workers = 4
			start := make(chan struct{})
			var wg sync.WaitGroup
			errs := make([]error, workers)
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					<-start
					_, errs[idx] = h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
						Payload: planning.OwnershipEdge{
							AssetRef:       "property:c1-home",
							CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alex", "entity:ren"}},
							TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
							FundingStatus:  planning.OwnershipFundingPending,
							Owners: []planning.OwnershipShare{
								{EntityRef: "entity:alex", Bps: 5000},
								{EntityRef: "entity:ren", Bps: 5000},
							},
							Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
							TransferEvidence: planning.TransferEvidenceSurvivorship,
							VerifiedAsOf:     "2026-06-10",
						},
						EffectiveAt:      "2026-06-10",
						ExpectedRevision: "1",
					})
				}(i)
			}
			close(start)
			wg.Wait()
			wins, conflicts := 0, 0
			for _, e := range errs {
				switch {
				case e == nil:
					wins++
				case errors.Is(e, planning.ErrRevisionConflict):
					conflicts++
				default:
					t.Fatalf("unexpected concurrent replace err: %v", e)
				}
			}
			if wins != 1 || conflicts != workers-1 {
				t.Fatalf("concurrent replace wins=%d conflicts=%d, want 1 and %d", wins, conflicts, workers-1)
			}

			// Stale loser re-reads rev "2" and writes rev "3" (deed retitled into Elm Trust).
			curHome, err := h.GetOwnershipEdge(ctx, "property:c1-home")
			if err != nil || curHome.Revision != "2" {
				t.Fatalf("GetOwnershipEdge after concurrent replace = (%+v, %v)", curHome, err)
			}
			if rev3, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "property:c1-home",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
					FundingStatus:  planning.OwnershipFundingFunded,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
					Beneficiaries:  planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
					VerifiedAsOf:   "2026-06-20",
				},
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: curHome.Revision,
				SourceDocID:      "doc:deed-retitled",
			}); err != nil || rev3.Revision != "3" {
				t.Fatalf("stale retry rev3 = (%+v, %v)", rev3, err)
			}

			// 8. Archive other:c1-archive-me, then archive temp-llc once unreferenced.
			if archEdge, err := h.ArchiveOwnershipEdge(ctx, planning.ArchiveOwnershipEdgeRequest{
				AssetRef: "other:c1-archive-me", EffectiveAt: "2026-07-01", ExpectedRevision: "1",
			}); err != nil || archEdge.Revision != "2" || archEdge.Status != planning.EnvelopeStatusTombstoned {
				t.Fatalf("ArchiveOwnershipEdge = (%+v, %v)", archEdge, err)
			}
			if archEnt, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID: "temp-llc", EffectiveAt: "2026-07-02", ExpectedRevision: "1",
			}); err != nil || archEnt.Revision != "2" || archEnt.Status != planning.EnvelopeStatusTombstoned {
				t.Fatalf("ArchiveHouseholdEntity(temp-llc) = (%+v, %v)", archEnt, err)
			}

			// Verify C0 bi-temporal ReadAsOf history on source before copy/snapshot.
			if err := storage.InspectRecords(ctx, target, func(r household.Reader, _ int) error {
				rev1, err := planning.ReadAsOf[planning.OwnershipEdge](r, "v1/ownershipedgerev", []string{"property:c1-home"}, planning.AsOfQuery{EffectiveDate: "2026-06-01"}, 1, nil)
				if err != nil || rev1.Revision != "1" || rev1.Payload.FundingStatus != planning.OwnershipFundingPending {
					return fmt.Errorf("ReadAsOf 2026-06-01 = (%+v, %v)", rev1, err)
				}
				rev3, err := planning.ReadAsOf[planning.OwnershipEdge](r, "v1/ownershipedgerev", []string{"property:c1-home"}, planning.AsOfQuery{EffectiveDate: "2026-06-20"}, 1, nil)
				if err != nil || rev3.Revision != "3" || rev3.Payload.FundingStatus != planning.OwnershipFundingFunded {
					return fmt.Errorf("ReadAsOf 2026-06-20 = (%+v, %v)", rev3, err)
				}
				tomb, err := planning.ReadAsOf[planning.OwnershipEdge](r, "v1/ownershipedgerev", []string{"other:c1-archive-me"}, planning.AsOfQuery{EffectiveDate: "2026-07-01", IncludeTombstoned: true}, 1, nil)
				if err != nil || tomb.Status != planning.EnvelopeStatusTombstoned {
					return fmt.Errorf("ReadAsOf tombstoned = (%+v, %v)", tomb, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			// Capture source verification, HouseholdState, current lists, and raw C1 revisions + tombstones.
			srcVerify, err := storage.VerifyStore(ctx, target)
			if err != nil {
				t.Fatalf("source VerifyStore: %v", err)
			}
			srcState, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			srcEntities, err := h.ListHouseholdEntities(ctx)
			if err != nil {
				t.Fatal(err)
			}
			srcInstruments, err := h.ListEstateInstruments(ctx)
			if err != nil {
				t.Fatal(err)
			}
			srcEdges, err := h.ListOwnershipEdges(ctx)
			if err != nil {
				t.Fatal(err)
			}
			srcRawRevs, srcSummaries := readC1Revisions(t, target)

			if baselineSummaries == nil {
				baselineSummaries = srcSummaries
			} else if !reflect.DeepEqual(srcSummaries, baselineSummaries) {
				t.Fatalf("backend %s C1 revision summaries diverged from baseline:\ngot:  %+v\nwant: %+v", backend, srcSummaries, baselineSummaries)
			}

			verifyRoundTrip := func(label, dstTarget string) {
				t.Helper()
				dstVerify, err := storage.VerifyStore(ctx, dstTarget)
				if err != nil {
					t.Fatalf("%s VerifyStore: %v", label, err)
				}
				if !reflect.DeepEqual(dstVerify.Records, srcVerify.Records) {
					t.Fatalf("%s VerifyStore counts diverged:\ngot:  %+v\nwant: %+v", label, dstVerify.Records, srcVerify.Records)
				}
				dstH, err := planning.Open(ctx, dstTarget)
				if err != nil {
					t.Fatalf("%s Open: %v", label, err)
				}
				defer dstH.Close()
				dstState, err := dstH.StateSummary(ctx)
				if err != nil {
					t.Fatalf("%s StateSummary: %v", label, err)
				}
				if !reflect.DeepEqual(dstState, srcState) {
					t.Fatalf("%s HouseholdState diverged:\ngot:  %+v\nwant: %+v", label, dstState, srcState)
				}
				dstEnts, err := dstH.ListHouseholdEntities(ctx)
				if err != nil || !reflect.DeepEqual(dstEnts, srcEntities) {
					t.Fatalf("%s entities mismatch: err=%v", label, err)
				}
				dstInsts, err := dstH.ListEstateInstruments(ctx)
				if err != nil || !reflect.DeepEqual(dstInsts, srcInstruments) {
					t.Fatalf("%s instruments mismatch: err=%v", label, err)
				}
				dstEdges, err := dstH.ListOwnershipEdges(ctx)
				if err != nil || !reflect.DeepEqual(dstEdges, srcEdges) {
					t.Fatalf("%s edges mismatch: err=%v", label, err)
				}
				// Verify legacy escaped assetRef survives round-trip verbatim.
				gotEscaped, err := dstH.GetOwnershipEdge(ctx, "account:A%3AB%201")
				if err != nil || gotEscaped.Payload.AssetRef != "account:A%3AB%201" {
					t.Fatalf("%s GetOwnershipEdge(escaped) = (%+v, %v)", label, gotEscaped, err)
				}
				// Verify exact historical payloads + tombstones survived byte-for-byte.
				dstRawRevs, _ := readC1Revisions(t, dstTarget)
				if !reflect.DeepEqual(dstRawRevs, srcRawRevs) {
					t.Fatalf("%s raw C1 revision history/tombstones diverged", label)
				}
			}

			// 9. storage.Copy round-trip (to memory, and also to same persistent backend type).
			copyMemTarget, copyMemStore := registerTestMemoryTarget(t)
			if err := storage.Copy(ctx, target, copyMemTarget); err != nil {
				t.Fatalf("storage.Copy(%s->memory): %v", backend, err)
			}
			verifyRoundTrip(backend+"-copy->memory", copyMemTarget)
			if backend == "sqlite" {
				copySQLite := filepath.Join(t.TempDir(), "copy.sqlite")
				if err := storage.Copy(ctx, target, copySQLite); err != nil {
					t.Fatalf("storage.Copy(sqlite->sqlite): %v", err)
				}
				verifyRoundTrip("sqlite-copy->sqlite", copySQLite)
			}
			if backend == "postgres" {
				copyPG := disposablePostgres(t)
				if err := storage.Copy(ctx, target, copyPG); err != nil {
					t.Fatalf("storage.Copy(postgres->postgres): %v", err)
				}
				verifyRoundTrip("postgres-copy->postgres", copyPG)
			}

			// 10. HouseholdSnapshot/v1 export/import round-trip with identical history and tombstones.
			var snapBuf bytes.Buffer
			if _, err := storage.ExportSnapshot(ctx, target, &snapBuf); err != nil {
				t.Fatalf("ExportSnapshot(%s): %v", backend, err)
			}
			snapMemTarget, _ := registerTestMemoryTarget(t)
			if _, err := storage.ImportSnapshot(ctx, snapMemTarget, bytes.NewReader(snapBuf.Bytes())); err != nil {
				t.Fatalf("ImportSnapshot(%s->memory): %v", backend, err)
			}
			verifyRoundTrip(backend+"-snapshot->memory", snapMemTarget)
			if backend == "sqlite" {
				snapSQLite := filepath.Join(t.TempDir(), "snap.sqlite")
				if _, err := storage.ImportSnapshot(ctx, snapSQLite, bytes.NewReader(snapBuf.Bytes())); err != nil {
					t.Fatalf("ImportSnapshot(sqlite->sqlite): %v", err)
				}
				verifyRoundTrip("sqlite-snapshot->sqlite", snapSQLite)
			}
			if backend == "postgres" {
				snapPG := disposablePostgres(t)
				if _, err := storage.ImportSnapshot(ctx, snapPG, bytes.NewReader(snapBuf.Bytes())); err != nil {
					t.Fatalf("ImportSnapshot(postgres->postgres): %v", err)
				}
				verifyRoundTrip("postgres-snapshot->postgres", snapPG)
			}

			// 11. verify-household divergence detection: deleting current v1/ownershipedge while keeping
			// active latest revision in v1/ownershipedgerev must be caught by both VerifyStore and h.Verify.
			if err := copyMemStore.Update(ctx, func(w household.Writer) error {
				return w.Delete(storage.K("ownershipedge", "property:c1-home"))
			}); err != nil {
				t.Fatalf("inject divergence: %v", err)
			}
			if _, err := storage.VerifyStore(ctx, copyMemTarget); err == nil {
				t.Fatalf("expected VerifyStore to detect current/history divergence on ownershipedge")
			}
			divergedH, err := planning.WithStore(borrowed{copyMemStore})
			if err != nil {
				t.Fatal(err)
			}
			verReport, err := divergedH.Verify(ctx)
			_ = divergedH.Close()
			if err != nil {
				t.Fatalf("divergedH.Verify returned unexpected error: %v", err)
			}
			if verReport.Valid || len(verReport.Issues) == 0 {
				t.Fatalf("expected Verify to flag current/history divergence, got %+v", verReport)
			}
		})
	}
}

func TestDocumentAndAdvisorContactAC1StoreParity(t *testing.T) {
	ctx := t.Context()

	const (
		sha1 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		sha2 = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	)

	type c2RevisionSummary struct {
		Collection  string
		EntityKey   string
		Revision    planning.Revision
		Status      planning.EnvelopeStatus
		EffectiveAt string
		Payload     json.RawMessage
	}

	readC2Revisions := func(t *testing.T, target string) ([]household.Record, []c2RevisionSummary) {
		t.Helper()
		var rawAll []household.Record
		var summaries []c2RevisionSummary
		if err := storage.InspectRecords(ctx, target, func(r household.Reader, _ int) error {
			for _, col := range []string{"v1/documentrefrev", "v1/advisorcontactrev"} {
				rows, err := r.Scan(col, household.ScanOptions{})
				if err != nil {
					return err
				}
				for _, row := range rows {
					rawAll = append(rawAll, household.Record{
						Parts: append([]string{col}, row.Parts...),
						Value: append([]byte(nil), row.Value...),
					})
					var rec storage.RevisionRecord
					if err := json.Unmarshal(row.Value, &rec); err != nil {
						return err
					}
					env, err := planning.DecodeVersioned[json.RawMessage]([]byte(rec.Envelope), 1, nil)
					if err != nil {
						return err
					}
					summaries = append(summaries, c2RevisionSummary{
						Collection:  col,
						EntityKey:   row.Parts[0],
						Revision:    env.Revision,
						Status:      env.Status,
						EffectiveAt: env.EffectiveAt,
						Payload:     env.Payload,
					})
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("readC2Revisions(%s): %v", target, err)
		}
		return rawAll, summaries
	}

	var baselineSummaries []c2RevisionSummary

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			openBackend := func(t *testing.T, label string) (string, *planning.Household) {
				t.Helper()
				switch backend {
				case "memory":
					target, st := registerTestMemoryTarget(t)
					h, err := planning.WithStore(borrowed{st})
					if err != nil {
						t.Fatalf("open memory (%s): %v", label, err)
					}
					t.Cleanup(func() { _ = h.Close() })
					return target, h
				case "sqlite":
					target := filepath.Join(t.TempDir(), label+".sqlite")
					h, err := planning.Open(ctx, target)
					if err != nil {
						if strings.Contains(err.Error(), "this build omits SQLite") {
							t.Skip("SQLite disabled under planfi_nosqlite build tag")
						}
						t.Fatalf("open sqlite (%s): %v", label, err)
					}
					t.Cleanup(func() { _ = h.Close() })
					return target, h
				case "postgres":
					target := disposablePostgres(t)
					h, err := planning.Open(ctx, target)
					if err != nil {
						t.Fatalf("open postgres (%s): %v", label, err)
					}
					t.Cleanup(func() { _ = h.Close() })
					return target, h
				default:
					t.Fatalf("unknown backend %q", backend)
					return "", nil
				}
			}

			target, h := openBackend(t, "c2-main")

			// 1. Seed AC-1 native targets: property home, person ren.
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID:                        "home",
					Name:                      "Primary Residence",
					Kind:                      "primary_residence",
					Owner:                     "Ren Rivera",
					PurchaseDate:              "2020-05-01",
					PurchasePrice:             planning.USDFromCents(60000000),
					PrimaryResidenceStartDate: "2020-05-01",
					PrimaryResidenceEndDate:   "2026-05-01",
				},
			}); err != nil {
				t.Fatalf("SaveRealEstateProperty(home): %v", err)
			}
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload: planning.HouseholdEntity{
					ID:          "ren",
					Kind:        planning.HouseholdEntityPerson,
					DisplayName: "Ren Rivera",
				},
				EffectiveAt: "2026-05-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity(ren): %v", err)
			}

			// 2. AC-1 fixture: deed deed-a -> property:home, estate attorney pat -> doc:deed-a.
			deed := planning.DocumentRef{
				ID:            "deed-a",
				Kind:          planning.DocumentKindDeed,
				Title:         "Demo home deed",
				URI:           "file:///demo/home-deed.pdf",
				SHA256:        sha1,
				EffectiveDate: "2026-05-01",
				VerifiedAt:    "2026-05-02T12:00:00Z",
				LinkedRefs:    []planning.AssetRef{"property:home"},
			}
			deedRev1, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload:       deed,
				EffectiveAt:   "2026-05-01",
				ActorEntityID: "entity:ren",
				SourceDocID:   "doc:intake-2026",
			})
			if err != nil || deedRev1.Revision != "1" || deedRev1.Status != planning.EnvelopeStatusActive {
				t.Fatalf("SaveDocumentRef(deed-a) = (%+v, %v)", deedRev1, err)
			}

			pat := planning.AdvisorContact{
				ID:         "pat",
				Role:       planning.AdvisorRoleEstateAttorney,
				Name:       "Pat Lee",
				Firm:       "River Law",
				Email:      "pat@example.invalid",
				Phone:      "555-0100",
				Notes:      "Primary estate counsel",
				LinkedRefs: []planning.AssetRef{"doc:deed-a"},
			}
			patRev1, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
				Payload:       pat,
				EffectiveAt:   "2026-05-01",
				ActorEntityID: "entity:ren",
				SourceDocID:   "doc:deed-a",
			})
			if err != nil || patRev1.Revision != "1" || patRev1.Status != planning.EnvelopeStatusActive {
				t.Fatalf("SaveAdvisorContact(pat) = (%+v, %v)", patRev1, err)
			}

			// Guarded no-op returns exact current envelope without appending noise.
			stateBeforeNoop, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			noopDeed, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload:          deed,
				EffectiveAt:      "2026-05-01",
				ExpectedRevision: "1",
				ActorEntityID:    "entity:ren",
				SourceDocID:      "doc:intake-2026",
			})
			if err != nil || !reflect.DeepEqual(noopDeed, deedRev1) {
				t.Fatalf("guarded no-op deed = (%+v, %v), want %+v", noopDeed, err, deedRev1)
			}
			stateAfterNoop, err := h.StateSummary(ctx)
			if err != nil || stateAfterNoop.Digest != stateBeforeNoop.Digest {
				t.Fatalf("guarded no-op changed HouseholdState: before=%+v after=%+v err=%v", stateBeforeNoop, stateAfterNoop, err)
			}

			// 3. Competing concurrent revision-1 updates on pat -> exactly one rev 2 + remaining revision_conflict.
			const workers = 4
			start := make(chan struct{})
			errs := make([]error, workers)
			var wg sync.WaitGroup
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					<-start
					p := pat
					p.Phone = "555-0200"
					_, errs[idx] = h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
						Payload:          p,
						EffectiveAt:      "2026-05-03",
						ExpectedRevision: "1",
						ActorEntityID:    "entity:ren",
					})
				}(i)
			}
			close(start)
			wg.Wait()
			wins, conflicts := 0, 0
			for _, e := range errs {
				switch {
				case e == nil:
					wins++
				case errors.Is(e, planning.ErrRevisionConflict):
					conflicts++
				default:
					t.Fatalf("unexpected concurrent advisor error: %v", e)
				}
			}
			if wins != 1 || conflicts != workers-1 {
				t.Fatalf("concurrent advisor replace wins=%d conflicts=%d, want 1 and %d", wins, conflicts, workers-1)
			}
			gotPat2, err := h.GetAdvisorContact(ctx, planning.GetAdvisorContactRequest{ID: "pat"})
			if err != nil || gotPat2.Revision != "2" || gotPat2.Payload.Phone != "555-0200" {
				t.Fatalf("GetAdvisorContact after concurrent replace = (%+v, %v)", gotPat2, err)
			}

			// 4. Attestation-reset on URI/SHA-256 mutation: stale carryover cleared, fresh explicit preserved.
			deedReset := deedRev1.Payload
			deedReset.SHA256 = sha2
			deedRev2, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload:          deedReset,
				EffectiveAt:      "2026-05-04",
				ExpectedRevision: "1",
				ActorEntityID:    "entity:ren",
			})
			if err != nil || deedRev2.Revision != "2" || deedRev2.Payload.VerifiedAt != "" {
				t.Fatalf("attestation-reset rev2 = (%+v, %v)", deedRev2, err)
			}
			deedFresh := deedRev2.Payload
			deedFresh.URI = "file:///demo/home-deed-v2.pdf"
			deedFresh.VerifiedAt = "2026-05-05T12:00:00Z"
			deedRev3, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload:          deedFresh,
				EffectiveAt:      "2026-05-05",
				ExpectedRevision: "2",
				ActorEntityID:    "entity:ren",
			})
			if err != nil || deedRev3.Revision != "3" || deedRev3.Payload.VerifiedAt != "2026-05-05T12:00:00Z" {
				t.Fatalf("fresh attestation rev3 = (%+v, %v)", deedRev3, err)
			}

			// 5. Add a second document + archive it to verify tombstone & ID reservation round-trip.
			tempDoc := planning.DocumentRef{
				ID:            "temp-policy",
				Kind:          planning.DocumentKindPolicyDec,
				Title:         "Old policy dec",
				URI:           "file:///demo/policy-old.pdf",
				SHA256:        sha1,
				EffectiveDate: "2025-05-01",
				ExpiresOn:     "2026-05-01",
				LinkedRefs:    []planning.AssetRef{"policy:home-1"},
			}
			if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload:     tempDoc,
				EffectiveAt: "2025-05-01",
			}); err != nil {
				t.Fatalf("SaveDocumentRef(temp-policy): %v", err)
			}
			archTemp, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
				ID:               "temp-policy",
				EffectiveAt:      "2026-05-06",
				ExpectedRevision: "1",
				ActorEntityID:    "entity:ren",
			})
			if err != nil || archTemp.Revision != "2" || archTemp.Status != planning.EnvelopeStatusTombstoned {
				t.Fatalf("ArchiveDocumentRef(temp-policy) = (%+v, %v)", archTemp, err)
			}
			if _, err := h.GetDocumentRef(ctx, planning.GetDocumentRefRequest{ID: "temp-policy"}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetDocumentRef after archive err = %v, want ErrNotFound", err)
			}
			if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload:     tempDoc,
				EffectiveAt: "2026-05-07",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("re-create archived doc err = %v, want ErrAlreadyExists", err)
			}

			// 6. Verify ListDocumentRefs & ListAdvisorContacts filtering and cross-backend summary parity.
			srcVerify, err := storage.VerifyStore(ctx, target)
			if err != nil {
				t.Fatalf("source VerifyStore: %v", err)
			}
			srcState, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			srcDocs, err := h.ListDocumentRefs(ctx, planning.ListDocumentRefsRequest{LinkedRef: "property:home"})
			if err != nil || len(srcDocs) != 1 || srcDocs[0].Payload.ID != "deed-a" {
				t.Fatalf("ListDocumentRefs(property:home) = (%+v, %v)", srcDocs, err)
			}
			srcAdvs, err := h.ListAdvisorContacts(ctx, planning.ListAdvisorContactsRequest{
				Role:      planning.AdvisorRoleEstateAttorney,
				LinkedRef: "doc:deed-a",
			})
			if err != nil || len(srcAdvs) != 1 || srcAdvs[0].Payload.ID != "pat" {
				t.Fatalf("ListAdvisorContacts(estate_attorney AND doc:deed-a) = (%+v, %v)", srcAdvs, err)
			}
			srcRawRevs, srcSummaries := readC2Revisions(t, target)
			// Expect deed-a (3 revs) + temp-policy (2 revs) + pat (2 revs) = 7 total revision rows.
			if len(srcSummaries) != 7 {
				t.Fatalf("C2 revision count = %d, want 7 (zero noise from losers/no-ops)", len(srcSummaries))
			}
			if baselineSummaries == nil {
				baselineSummaries = srcSummaries
			} else if !reflect.DeepEqual(srcSummaries, baselineSummaries) {
				t.Fatalf("backend %s C2 revision summaries diverged from baseline:\ngot:  %+v\nwant: %+v", backend, srcSummaries, baselineSummaries)
			}

			// 7. Copy and HouseholdSnapshot/v1 round-trip parity.
			verifyRoundTrip := func(label, dstTarget string) {
				t.Helper()
				dstVerify, err := storage.VerifyStore(ctx, dstTarget)
				if err != nil {
					t.Fatalf("%s VerifyStore: %v", label, err)
				}
				if !reflect.DeepEqual(dstVerify.Records, srcVerify.Records) {
					t.Fatalf("%s VerifyStore counts diverged: got=%+v want=%+v", label, dstVerify.Records, srcVerify.Records)
				}
				dstH, err := planning.Open(ctx, dstTarget)
				if err != nil {
					t.Fatalf("%s Open: %v", label, err)
				}
				defer dstH.Close()
				dstState, err := dstH.StateSummary(ctx)
				if err != nil || !reflect.DeepEqual(dstState, srcState) {
					t.Fatalf("%s StateSummary diverged: err=%v got=%+v want=%+v", label, err, dstState, srcState)
				}
				dstDocs, err := dstH.ListDocumentRefs(ctx, planning.ListDocumentRefsRequest{LinkedRef: "property:home"})
				if err != nil || !reflect.DeepEqual(dstDocs, srcDocs) {
					t.Fatalf("%s ListDocumentRefs mismatch: err=%v", label, err)
				}
				dstAdvs, err := dstH.ListAdvisorContacts(ctx, planning.ListAdvisorContactsRequest{
					Role:      planning.AdvisorRoleEstateAttorney,
					LinkedRef: "doc:deed-a",
				})
				if err != nil || !reflect.DeepEqual(dstAdvs, srcAdvs) {
					t.Fatalf("%s ListAdvisorContacts mismatch: err=%v", label, err)
				}
				dstRawRevs, _ := readC2Revisions(t, dstTarget)
				if !reflect.DeepEqual(dstRawRevs, srcRawRevs) {
					t.Fatalf("%s raw C2 revision history/tombstones diverged", label)
				}
			}

			copyMemTarget, _ := registerTestMemoryTarget(t)
			if err := storage.Copy(ctx, target, copyMemTarget); err != nil {
				t.Fatalf("storage.Copy(%s->memory): %v", backend, err)
			}
			verifyRoundTrip(backend+"-copy->memory", copyMemTarget)
			if backend == "sqlite" {
				copySQLite := filepath.Join(t.TempDir(), "c2-copy.sqlite")
				if err := storage.Copy(ctx, target, copySQLite); err != nil {
					t.Fatalf("storage.Copy(sqlite->sqlite): %v", err)
				}
				verifyRoundTrip("sqlite-copy->sqlite", copySQLite)
			}
			if backend == "postgres" {
				copyPG := disposablePostgres(t)
				if err := storage.Copy(ctx, target, copyPG); err != nil {
					t.Fatalf("storage.Copy(postgres->postgres): %v", err)
				}
				verifyRoundTrip("postgres-copy->postgres", copyPG)
			}

			var snapBuf bytes.Buffer
			if _, err := storage.ExportSnapshot(ctx, target, &snapBuf); err != nil {
				t.Fatalf("ExportSnapshot(%s): %v", backend, err)
			}
			snapMemTarget, _ := registerTestMemoryTarget(t)
			if _, err := storage.ImportSnapshot(ctx, snapMemTarget, bytes.NewReader(snapBuf.Bytes())); err != nil {
				t.Fatalf("ImportSnapshot(%s->memory): %v", backend, err)
			}
			verifyRoundTrip(backend+"-snapshot->memory", snapMemTarget)
			if backend == "sqlite" {
				snapSQLite := filepath.Join(t.TempDir(), "c2-snap.sqlite")
				if _, err := storage.ImportSnapshot(ctx, snapSQLite, bytes.NewReader(snapBuf.Bytes())); err != nil {
					t.Fatalf("ImportSnapshot(sqlite->sqlite): %v", err)
				}
				verifyRoundTrip("sqlite-snapshot->sqlite", snapSQLite)
			}
			if backend == "postgres" {
				snapPG := disposablePostgres(t)
				if _, err := storage.ImportSnapshot(ctx, snapPG, bytes.NewReader(snapBuf.Bytes())); err != nil {
					t.Fatalf("ImportSnapshot(postgres->postgres): %v", err)
				}
				verifyRoundTrip("postgres-snapshot->postgres", snapPG)
			}

			// 8. Budget opening-cash non-interference across $10.07, known $0.00, and omitted cash.
			for _, tc := range []struct {
				name      string
				setCash   bool
				cashCents int64
			}{
				{"cash_10_07", true, 1007},
				{"cash_0_00", true, 0},
				{"cash_unknown", false, 0},
			} {
				_, bh := openBackend(t, "c2-budget-"+tc.name)
				if tc.setCash {
					if _, err := bh.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(tc.cashCents), ""); err != nil {
						t.Fatalf("SetOpeningCash(%s): %v", tc.name, err)
					}
				}
				before, err := bh.MonthlyBudget(ctx, "2026-05")
				if err != nil {
					t.Fatalf("MonthlyBudget before (%s): %v", tc.name, err)
				}
				if _, err := bh.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
					Payload: planning.DocumentRef{
						ID:            "stmt-1",
						Kind:          planning.DocumentKindStatement,
						Title:         "Bank statement",
						URI:           "file:///demo/stmt.pdf",
						SHA256:        sha1,
						EffectiveDate: "2026-05-01",
						LinkedRefs:    []planning.AssetRef{"other:checking"},
					},
					EffectiveAt: "2026-05-01",
				}); err != nil {
					t.Fatalf("SaveDocumentRef (%s): %v", tc.name, err)
				}
				if _, err := bh.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
					Payload: planning.AdvisorContact{
						ID:         "cpa-1",
						Role:       planning.AdvisorRoleCPA,
						Name:       "Taylor CPA",
						LinkedRefs: []planning.AssetRef{"doc:stmt-1"},
					},
					EffectiveAt: "2026-05-01",
				}); err != nil {
					t.Fatalf("SaveAdvisorContact (%s): %v", tc.name, err)
				}
				after, err := bh.MonthlyBudget(ctx, "2026-05")
				if err != nil {
					t.Fatalf("MonthlyBudget after (%s): %v", tc.name, err)
				}
				if !reflect.DeepEqual(after, before) {
					t.Fatalf("backend %s (%s) BudgetMonth mutated:\nbefore=%+v\nafter =%+v", backend, tc.name, before, after)
				}
			}
		})
	}
}

func TestOtherAssetCRUDNetWorthOwnershipStoreParity(t *testing.T) {
	ctx := t.Context()

	const (
		docSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		bip39  = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
	)

	usdPtr := func(cents int64) *planning.USD {
		v := planning.USDFromCents(cents)
		return &v
	}

	var baselineUSDReport *planning.HouseholdCurrencyReport
	var baselineEURReport *planning.HouseholdCurrencyReport
	var baselineAudit *planning.OwnershipAuditResult

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			openBackend := func(t *testing.T, label string) (string, *planning.Household) {
				t.Helper()
				switch backend {
				case "memory":
					target, st := registerTestMemoryTarget(t)
					h, err := planning.WithStore(borrowed{st})
					if err != nil {
						t.Fatalf("open memory (%s): %v", label, err)
					}
					t.Cleanup(func() { _ = h.Close() })
					return target, h
				case "sqlite":
					target := filepath.Join(t.TempDir(), label+".sqlite")
					h, err := planning.Open(ctx, target)
					if err != nil {
						if strings.Contains(err.Error(), "this build omits SQLite") {
							t.Skip("SQLite disabled under planfi_nosqlite build tag")
						}
						t.Fatalf("open sqlite (%s): %v", label, err)
					}
					t.Cleanup(func() { _ = h.Close() })
					return target, h
				case "postgres":
					target := disposablePostgres(t)
					h, err := planning.Open(ctx, target)
					if err != nil {
						t.Fatalf("open postgres (%s): %v", label, err)
					}
					t.Cleanup(func() { _ = h.Close() })
					return target, h
				default:
					t.Fatalf("unknown backend %q", backend)
					return "", nil
				}
			}

			target, h := openBackend(t, "c3-other-asset")

			// Seed opening cash ($10,000.00), active DocumentRef, and trust HouseholdEntity.
			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(1000000), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload: planning.DocumentRef{
					ID:            "llc-oa",
					Kind:          planning.DocumentKindStatement,
					Title:         "Cedar Holdings Operating Agreement",
					URI:           "file:///vault/llc-oa.pdf",
					SHA256:        docSHA,
					EffectiveDate: "2026-01-15",
				},
				EffectiveAt: "2026-01-15",
			}); err != nil {
				t.Fatalf("SaveDocumentRef: %v", err)
			}
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload: planning.HouseholdEntity{
					ID:          "elm",
					Kind:        planning.HouseholdEntityTrust,
					DisplayName: "Elm Revocable Trust",
				},
				EffectiveAt: "2026-01-15",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity: %v", err)
			}

			// Case F-2: Secret rejection writes 0 rows/revisions.
			if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:          "bad-secret",
					Kind:        planning.OtherAssetCryptoCustody,
					Name:        "Cold Storage",
					CustodyNote: bip39,
				},
				EffectiveAt: "2026-03-01",
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("secret rejection err = %v, want ErrInvalidInput", err)
			}

			// Save llc-1 ($25,000.07, costBasis $10,000.00 excluded), boat-1 ($0.00), and unvalued note-1.
			llcRev1, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:             "llc-1",
					Kind:           planning.OtherAssetPrivateBusiness,
					Name:           "Cedar Holdings LLC",
					ValuationUSD:   usdPtr(2500007),
					ValuedAsOf:     "2026-03-01",
					CostBasisUSD:   usdPtr(1000000),
					DocumentRefIDs: []string{"llc-oa"},
				},
				EffectiveAt: "2026-03-01",
			})
			if err != nil || llcRev1.Revision != "1" {
				t.Fatalf("SaveOtherAsset(llc-1) = (%+v, %v)", llcRev1, err)
			}
			if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:           "boat-1",
					Kind:         planning.OtherAssetBoat,
					Name:         "Bay Skiff",
					ValuationUSD: usdPtr(0),
					ValuedAsOf:   "2026-04-01",
				},
				EffectiveAt: "2026-04-01",
			}); err != nil {
				t.Fatalf("SaveOtherAsset(boat-1): %v", err)
			}
			noteRev1, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:   "note-1",
					Kind: planning.OtherAssetNote,
					Name: "Family Note",
				},
				EffectiveAt: "2026-05-01",
			})
			if err != nil {
				t.Fatalf("SaveOtherAsset(note-1): %v", err)
			}

			// Guarded no-op leaves revision unchanged.
			noopNote, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload:          noteRev1.Payload,
				EffectiveAt:      noteRev1.EffectiveAt,
				ExpectedRevision: noteRev1.Revision,
			})
			if err != nil || !reflect.DeepEqual(noopNote, noteRev1) {
				t.Fatalf("guarded no-op = (%+v, %v), want %+v", noopNote, err, noteRev1)
			}

			// Case F-1 (USD): KnownNetWorth = $35,000.07, MissingAccountCount = 1, NetWorth = unknown (incomplete-inputs).
			usdReport, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("HouseholdCurrencyReport(USD): %v", err)
			}
			if usdReport.KnownNetWorth != (planning.CurrencyAmount{Currency: "USD", Amount: "35000.07"}) ||
				usdReport.MissingAccountCount != 1 ||
				usdReport.NetWorth.Status != "unknown" ||
				usdReport.NetWorth.Reason != "incomplete-inputs" {
				t.Fatalf("usdReport = %+v", usdReport)
			}
			if baselineUSDReport == nil {
				cp := usdReport
				baselineUSDReport = &cp
			} else if !reflect.DeepEqual(usdReport, *baselineUSDReport) {
				t.Fatalf("backend %s USD report mismatch:\ngot =%+v\nwant=%+v", backend, usdReport, *baselineUSDReport)
			}

			// Case F-6: C1 OwnershipAudit lifecycle on other:llc-1 (missing -> clean -> unresolved after archive).
			trustTitle := planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}}
			for _, ref := range []planning.AssetRef{"other:boat-1", "other:llc-1", "other:note-1"} {
				if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
					EffectiveAt: "2026-06-01",
					Payload: planning.OwnershipEdge{
						AssetRef:         ref,
						CurrentTitling:   trustTitle,
						TargetTitling:    trustTitle,
						FundingStatus:    planning.OwnershipFundingFunded,
						Owners:           []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
						Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
						TransferEvidence: planning.TransferEvidenceNone,
						VerifiedAsOf:     "2026-06-01",
					},
				}); err != nil {
					t.Fatalf("SaveOwnershipEdge(%s): %v", ref, err)
				}
			}
			cleanAudit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil || !cleanAudit.Complete || cleanAudit.AssetsReviewed != 3 || len(cleanAudit.Findings) != 0 {
				t.Fatalf("cleanAudit = (%+v, %v)", cleanAudit, err)
			}

			// Archive llc-1 on 2026-07-01 -> AuditHouseholdOwnership emits unresolved_asset; 2026-06-30 EUR report still sees llc-1 (€22,500.06).
			if _, err := h.ArchiveOtherAsset(ctx, planning.ArchiveOtherAssetRequest{
				ID:               "llc-1",
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: llcRev1.Revision,
			}); err != nil {
				t.Fatalf("ArchiveOtherAsset(llc-1): %v", err)
			}
			archAudit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(archived): %v", err)
			}
			wantAudit := planning.OwnershipAuditResult{
				Complete:       false,
				AssetsReviewed: 3,
				Findings: []planning.OwnershipAuditFinding{
					{Ref: "other:llc-1", Code: planning.OwnershipFindingUnresolvedAsset, Path: "/assetRef"},
				},
			}
			if !reflect.DeepEqual(archAudit, wantAudit) {
				t.Fatalf("archAudit = %+v, want %+v", archAudit, wantAudit)
			}
			if baselineAudit == nil {
				cp := archAudit
				baselineAudit = &cp
			} else if !reflect.DeepEqual(archAudit, *baselineAudit) {
				t.Fatalf("backend %s audit mismatch:\ngot =%+v\nwant=%+v", backend, archAudit, *baselineAudit)
			}

			// Case F-1 (EUR): 1 USD = 0.90 EUR -> llc-1 = €22,500.06, KnownNetWorth = €31,500.06.
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
				t.Fatalf("SetReportingCurrency: %v", err)
			}
			if _, err := h.SaveExchangeRates(ctx, planning.SaveExchangeRatesRequest{
				Rates: []planning.StatementQuote{
					{BaseCurrency: "USD", QuoteCurrency: "EUR", Rate: "0.90", Date: "2026-06-30", Source: "ECB"},
				},
			}); err != nil {
				t.Fatalf("SaveExchangeRates: %v", err)
			}
			eurReport, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("HouseholdCurrencyReport(EUR): %v", err)
			}
			if eurReport.KnownNetWorth != (planning.CurrencyAmount{Currency: "EUR", Amount: "31500.06"}) {
				t.Fatalf("eurReport = %+v", eurReport)
			}
			if baselineEURReport == nil {
				cp := eurReport
				baselineEURReport = &cp
			} else if !reflect.DeepEqual(eurReport, *baselineEURReport) {
				t.Fatalf("backend %s EUR report mismatch:\ngot =%+v\nwant=%+v", backend, eurReport, *baselineEURReport)
			}

			// Verify storage.Copy and HouseholdSnapshot/v1 preserve EUR report + ownership audit identically.
			verifyCopied := func(label, dst string) {
				t.Helper()
				dh, err := planning.Open(ctx, dst)
				if err != nil {
					t.Fatalf("open %s: %v", label, err)
				}
				defer dh.Close()
				gotEUR, err := dh.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
				if err != nil || !reflect.DeepEqual(gotEUR, eurReport) {
					t.Fatalf("%s EUR report mismatch: got=%+v err=%v", label, gotEUR, err)
				}
				gotAudit, err := dh.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
				if err != nil || !reflect.DeepEqual(gotAudit, archAudit) {
					t.Fatalf("%s audit mismatch: got=%+v err=%v", label, gotAudit, err)
				}
			}

			copyMem, _ := registerTestMemoryTarget(t)
			if err := storage.Copy(ctx, target, copyMem); err != nil {
				t.Fatalf("storage.Copy(%s->memory): %v", backend, err)
			}
			verifyCopied(backend+"-copy->memory", copyMem)

			var snap bytes.Buffer
			if _, err := storage.ExportSnapshot(ctx, target, &snap); err != nil {
				t.Fatalf("ExportSnapshot(%s): %v", backend, err)
			}
			snapMem, _ := registerTestMemoryTarget(t)
			if _, err := storage.ImportSnapshot(ctx, snapMem, bytes.NewReader(snap.Bytes())); err != nil {
				t.Fatalf("ImportSnapshot(%s->memory): %v", backend, err)
			}
			verifyCopied(backend+"-snapshot->memory", snapMem)
		})
	}
}

func TestInsurancePolicyCRUDOwnershipAndReplayStoreParity(t *testing.T) {
	ctx := t.Context()

	const docSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	boolPtr := func(v bool) *bool { return &v }

	var baselineAudit *planning.OwnershipAuditResult
	var baselineBudget *planning.BudgetMonth
	var baselineCalendar *planning.CashCalendar
	var baselineReview *planning.Review
	var baselineForecast []planning.MonthBalance

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			openBackend := func(t *testing.T, label string) (string, *planning.Household) {
				t.Helper()
				switch backend {
				case "memory":
					target, st := registerTestMemoryTarget(t)
					h, err := planning.WithStore(borrowed{st})
					if err != nil {
						t.Fatalf("open memory (%s): %v", label, err)
					}
					t.Cleanup(func() { _ = h.Close() })
					return target, h
				case "sqlite":
					target := filepath.Join(t.TempDir(), label+".sqlite")
					h, err := planning.Open(ctx, target)
					if err != nil {
						if strings.Contains(err.Error(), "this build omits SQLite") {
							t.Skip("SQLite disabled under planfi_nosqlite build tag")
						}
						t.Fatalf("open sqlite (%s): %v", label, err)
					}
					t.Cleanup(func() { _ = h.Close() })
					return target, h
				case "postgres":
					target := disposablePostgres(t)
					h, err := planning.Open(ctx, target)
					if err != nil {
						t.Fatalf("open postgres (%s): %v", label, err)
					}
					t.Cleanup(func() { _ = h.Close() })
					return target, h
				default:
					t.Fatalf("unknown backend %q", backend)
					return "", nil
				}
			}

			target, h := openBackend(t, "c4-insurance-policy")

			// Seed Case R-5 baseline: $1,000.07 opening cash, recurring term-prem ($2,400/yr),
			// Invest scenario linked to Budget cash, C1 entities, active property, and C2 policy_dec doc.
			if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(100007), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID:        "term-prem",
				Name:      "Term Life Premium",
				Kind:      planning.Expense,
				Frequency: planning.Annual,
				StartDate: "2026-05-15",
				Amount:    planning.USDFromCents(240000),
			}, ""); err != nil {
				t.Fatalf("SaveEntry(term-prem): %v", err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID:        "salary",
				Name:      "Monthly Salary",
				Kind:      planning.Income,
				Frequency: planning.Monthly,
				StartDate: "2026-05-01",
				Amount:    planning.USDFromCents(600000),
			}, ""); err != nil {
				t.Fatalf("SaveEntry(salary): %v", err)
			}
			scenInfo, err := h.CreateScenarioDocument(ctx, "baseline", []byte(examples.Plan))
			if err != nil {
				t.Fatalf("CreateScenarioDocument: %v", err)
			}
			if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
				Scenario: "baseline",
				Action:   planning.LinkBudgetCash,
				Month:    "2026-05",
				Revision: scenInfo.Revision,
			}); err != nil {
				t.Fatalf("UseBudgetCash: %v", err)
			}
			alexEnv, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				EffectiveAt: "2026-01-15",
			})
			if err != nil {
				t.Fatalf("SaveHouseholdEntity(alex): %v", err)
			}
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "sam", Kind: planning.HouseholdEntityPerson, DisplayName: "Sam Rivera"},
				EffectiveAt: "2026-01-15",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity(sam): %v", err)
			}
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "trust-1", Kind: planning.HouseholdEntityTrust, DisplayName: "Rivera Trust"},
				EffectiveAt: "2026-01-15",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity(trust-1): %v", err)
			}
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID:                        "main-home",
					Name:                      "Main Home",
					Kind:                      "primary_residence",
					Owner:                     "Alex",
					PurchaseDate:              "2021-06-01",
					PurchasePrice:             planning.USDFromCents(45000000),
					PrimaryResidenceStartDate: "2021-06-01",
					PrimaryResidenceEndDate:   "2026-06-01",
				},
			}); err != nil {
				t.Fatalf("SaveRealEstateProperty: %v", err)
			}
			if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload: planning.DocumentRef{
					ID:            "term-dec",
					Kind:          planning.DocumentKindPolicyDec,
					Title:         "Term Life Declarations",
					URI:           "file:///vault/term-dec.pdf",
					SHA256:        docSHA,
					EffectiveDate: "2026-01-15",
				},
				EffectiveAt: "2026-01-15",
			}); err != nil {
				t.Fatalf("SaveDocumentRef: %v", err)
			}

			// Capture baseline Case R-5 outputs before any InsurancePolicy writes.
			bmBefore, err := h.MonthlyBudget(ctx, "2026-05")
			if err != nil {
				t.Fatalf("MonthlyBudget before: %v", err)
			}
			calBefore, err := h.CashCalendar(ctx, planning.CashCalendarPeriod{
				Month: "2026-05", ThroughMonth: "2026-06", ReserveFloor: planning.USDFromCents(50000),
			})
			if err != nil {
				t.Fatalf("CashCalendar before: %v", err)
			}
			revBefore, err := h.Review(ctx, "baseline", "2026-05-31")
			if err != nil {
				t.Fatalf("Review before: %v", err)
			}
			fcBefore, err := h.Forecast(ctx, "baseline", 12)
			if err != nil {
				t.Fatalf("Forecast before: %v", err)
			}

			// Invalid cross-domain reference (non-person insured on term_life) fails atomically with JSON pointer.
			if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload: planning.InsurancePolicy{
					ID:              "bad-insured",
					Kind:            planning.InsurancePolicyTermLife,
					Carrier:         "Acme Life",
					PolicyNumber:    "BAD-1",
					InsuredEntityID: "trust-1",
					OwnerEntityID:   "trust-1",
					CoverageAmount:  planning.USDFromCents(100000000),
					Deductible:      planning.USDFromCents(0),
					AnnualPremium:   planning.USDFromCents(240000),
					RenewalDate:     "2027-05-15",
					TermEndDate:     "2046-05-15",
				},
				EffectiveAt: "2026-05-01",
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("non-person insured err = %v, want ErrInvalidInput", err)
			} else if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/payload/insuredEntityId" {
				t.Fatalf("non-person insured pointer = (%q, %v), want /payload/insuredEntityId", ptr, ok)
			}

			// Save portable term_life linked to term-prem and policy_dec, plus employer disability policy.
			termPayload := planning.InsurancePolicy{
				ID:                "term-port",
				Kind:              planning.InsurancePolicyTermLife,
				Carrier:           "Acme Life",
				PolicyNumber:      "TL-100",
				EmployerSponsored: false,
				InsuredEntityID:   "alex",
				OwnerEntityID:     "trust-1",
				LinkedAssetRef:    "property:main-home",
				LinkedExpenseID:   "term-prem",
				CoverageAmount:    planning.USDFromCents(100000000),
				Deductible:        planning.USDFromCents(0),
				AnnualPremium:     planning.USDFromCents(240000),
				RenewalDate:       "2027-05-15",
				TermEndDate:       "2046-05-15",
				Beneficiaries: &planning.PolicyBeneficiaries{
					Primary: []planning.PolicyBeneficiaryShare{{EntityID: "sam", Bps: 10000}},
				},
				DocumentRefIDs: []string{"term-dec"},
			}
			polRev1, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload:     termPayload,
				EffectiveAt: "2026-05-01",
			})
			if err != nil || polRev1.Revision != "1" {
				t.Fatalf("SaveInsurancePolicy(term-port) = (%+v, %v)", polRev1, err)
			}
			if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload: planning.InsurancePolicy{
					ID:                "a-ltd-emp",
					Kind:              planning.InsurancePolicyDisability,
					Carrier:           "Group LTD",
					PolicyNumber:      "LTD-1",
					EmployerSponsored: true,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    planning.USDFromCents(9600000),
					Deductible:        planning.USDFromCents(0),
					AnnualPremium:     planning.USDFromCents(0),
					RenewalDate:       "2027-01-01",
				},
				EffectiveAt: "2026-05-01",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(a-ltd-emp): %v", err)
			}

			// Guarded no-op returns exact rev1 without appending a revision.
			noopEnv, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload:          termPayload,
				EffectiveAt:      "2026-05-01",
				ExpectedRevision: "1",
			})
			if err != nil || !reflect.DeepEqual(noopEnv, polRev1) {
				t.Fatalf("guarded no-op = (%+v, %v), want %+v", noopEnv, err, polRev1)
			}

			// Concurrent edits on revision "1": one wins (rev "2"), one returns ErrRevisionConflict.
			var wg sync.WaitGroup
			gate := make(chan struct{})
			type res struct {
				env planning.VersionedEnvelope[planning.InsurancePolicy]
				err error
			}
			out := make([]res, 2)
			for i := 0; i < 2; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					p := termPayload
					p.AnnualPremium = planning.USDFromCents(245000 + int64(idx)*500)
					<-gate
					env, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
						Payload:          p,
						EffectiveAt:      "2026-05-05",
						ExpectedRevision: "1",
					})
					out[idx] = res{env: env, err: err}
				}(i)
			}
			close(gate)
			wg.Wait()
			var wins, conflicts int
			var polRev2 planning.VersionedEnvelope[planning.InsurancePolicy]
			for _, r := range out {
				switch {
				case r.err == nil:
					wins++
					polRev2 = r.env
				case errors.Is(r.err, planning.ErrRevisionConflict):
					conflicts++
				default:
					t.Fatalf("concurrent SaveInsurancePolicy error: %v", r.err)
				}
			}
			if wins != 1 || conflicts != 1 || polRev2.Revision != "2" {
				t.Fatalf("concurrent race: wins=%d conflicts=%d rev=%q", wins, conflicts, polRev2.Revision)
			}

			// List conjunctive filter & ascending ID order.
			filtered, err := h.ListInsurancePolicies(ctx, planning.ListInsurancePoliciesRequest{
				InsuredEntityID:   "alex",
				EmployerSponsored: boolPtr(true),
			})
			if err != nil || len(filtered) != 1 || filtered[0].Payload.ID != "a-ltd-emp" {
				t.Fatalf("filtered ListInsurancePolicies = (%+v, %v)", filtered, err)
			}

			// C1 Entity archive guard blocks archiving alex while referenced by active policies.
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "alex",
				EffectiveAt:      "2026-05-10",
				ExpectedRevision: alexEnv.Revision,
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("ArchiveHouseholdEntity(alex) err = %v, want ErrInvalidInput", err)
			}

			// C1 Ownership audit: active policies produce missing_ownership_edge; adding verified edge clears it;
			// archiving term-port leaves unresolved_asset on policy:term-port.
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "policy:term-port",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:trust-1"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:trust-1"}},
					FundingStatus:  planning.OwnershipFundingFunded,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:trust-1", Bps: 10000}},
					Beneficiaries: planning.BeneficiaryDesignations{
						Applicability: planning.BeneficiaryApplicabilityDesignated,
						Primary:       []planning.OwnershipShare{{EntityRef: "entity:sam", Bps: 10000}},
						Contingent:    []planning.OwnershipShare{{EntityRef: "entity:trust-1", Bps: 10000}},
					},
					VerifiedAsOf: "2026-05-10",
				},
				EffectiveAt: "2026-05-10",
			}); err != nil {
				t.Fatalf("SaveOwnershipEdge(policy:term-port): %v", err)
			}

			// Archive term-port -> tombstone rev 3, permanently reserves ID, produces unresolved_asset in audit.
			tomb, err := h.ArchiveInsurancePolicy(ctx, planning.ArchiveInsurancePolicyRequest{
				ID:               "term-port",
				EffectiveAt:      "2026-05-15",
				ExpectedRevision: polRev2.Revision,
			})
			if err != nil || tomb.Revision != "3" || tomb.Status != planning.EnvelopeStatusTombstoned {
				t.Fatalf("ArchiveInsurancePolicy = (%+v, %v)", tomb, err)
			}
			if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload:     termPayload,
				EffectiveAt: "2026-05-20",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("recreate archived ID err = %v, want ErrAlreadyExists", err)
			}

			audit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership: %v", err)
			}
			var sawMissingLtd, sawUnresolvedTerm bool
			for _, f := range audit.Findings {
				if f.Ref == "policy:a-ltd-emp" && f.Code == planning.OwnershipFindingMissingEdge {
					sawMissingLtd = true
				}
				if f.Ref == "policy:term-port" && f.Code == planning.OwnershipFindingUnresolvedAsset {
					sawUnresolvedTerm = true
				}
			}
			if !sawMissingLtd || !sawUnresolvedTerm {
				t.Fatalf("unexpected audit findings: %+v", audit.Findings)
			}

			// Verify Case R-5 exact 0-cent replay delta after save, edit, and archive.
			bmAfter, err := h.MonthlyBudget(ctx, "2026-05")
			if err != nil || !reflect.DeepEqual(bmAfter, bmBefore) {
				t.Fatalf("BudgetMonth diverged: err=%v before=%+v after=%+v", err, bmBefore, bmAfter)
			}
			calAfter, err := h.CashCalendar(ctx, planning.CashCalendarPeriod{
				Month: "2026-05", ThroughMonth: "2026-06", ReserveFloor: planning.USDFromCents(50000),
			})
			if err != nil || !reflect.DeepEqual(calAfter, calBefore) {
				t.Fatalf("CashCalendar diverged: err=%v", err)
			}
			revAfter, err := h.Review(ctx, "baseline", "2026-05-31")
			if err != nil || !reflect.DeepEqual(revAfter, revBefore) {
				t.Fatalf("Review diverged: err=%v", err)
			}
			fcAfter, err := h.Forecast(ctx, "baseline", 12)
			if err != nil || !reflect.DeepEqual(fcAfter, fcBefore) {
				t.Fatalf("Forecast diverged: err=%v", err)
			}

			// Verify cross-backend parity across memory, sqlite, and postgres.
			if baselineAudit == nil {
				cpA := audit
				cpB := bmAfter
				cpC := calAfter
				cpR := revAfter
				baselineAudit = &cpA
				baselineBudget = &cpB
				baselineCalendar = &cpC
				baselineReview = &cpR
				baselineForecast = fcAfter
			} else {
				if !reflect.DeepEqual(audit, *baselineAudit) {
					t.Fatalf("backend %s audit mismatch:\ngot =%+v\nwant=%+v", backend, audit, *baselineAudit)
				}
				if !reflect.DeepEqual(bmAfter, *baselineBudget) || !reflect.DeepEqual(calAfter, *baselineCalendar) ||
					!reflect.DeepEqual(revAfter, *baselineReview) || !reflect.DeepEqual(fcAfter, baselineForecast) {
					t.Fatalf("backend %s Case R-5 replay mismatch", backend)
				}
			}

			// Verify storage.Copy and HouseholdSnapshot/v1 preserve active & archived policies and audit identically.
			verifyCopied := func(label, dst string) {
				t.Helper()
				dh, err := planning.Open(ctx, dst)
				if err != nil {
					t.Fatalf("open %s: %v", label, err)
				}
				defer dh.Close()
				gotList, err := dh.ListInsurancePolicies(ctx, planning.ListInsurancePoliciesRequest{})
				if err != nil || len(gotList) != 1 || gotList[0].Payload.ID != "a-ltd-emp" {
					t.Fatalf("%s ListInsurancePolicies = (%+v, %v)", label, gotList, err)
				}
				if _, err := dh.GetInsurancePolicy(ctx, "term-port"); !errors.Is(err, planning.ErrNotFound) {
					t.Fatalf("%s GetInsurancePolicy(archived) = %v, want ErrNotFound", label, err)
				}
				gotAudit, err := dh.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
				if err != nil || !reflect.DeepEqual(gotAudit, audit) {
					t.Fatalf("%s audit mismatch: got=%+v err=%v", label, gotAudit, err)
				}
			}

			copyMem, _ := registerTestMemoryTarget(t)
			if err := storage.Copy(ctx, target, copyMem); err != nil {
				t.Fatalf("storage.Copy(%s->memory): %v", backend, err)
			}
			verifyCopied(backend+"-copy->memory", copyMem)

			var snap bytes.Buffer
			if _, err := storage.ExportSnapshot(ctx, target, &snap); err != nil {
				t.Fatalf("ExportSnapshot(%s): %v", backend, err)
			}
			snapMem, _ := registerTestMemoryTarget(t)
			if _, err := storage.ImportSnapshot(ctx, snapMem, bytes.NewReader(snap.Bytes())); err != nil {
				t.Fatalf("ImportSnapshot(%s->memory): %v", backend, err)
			}
			verifyCopied(backend+"-snapshot->memory", snapMem)
		})
	}
}

func TestHouseholdRiskCrossBackendParity(t *testing.T) {
	ctx := t.Context()
	intPtr := func(v int) *int { return &v }
	usdPtr := func(cents int64) *planning.USD { u := planning.USDFromCents(cents); return &u }
	pricePtr := func(t *testing.T, v string) *planning.UnitPrice {
		t.Helper()
		p, err := planning.ParseUnitPrice(v)
		if err != nil {
			t.Fatalf("ParseUnitPrice(%q): %v", v, err)
		}
		return &p
	}

	var baselinePayloads map[string][]byte

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var h *planning.Household
			switch backend {
			case "memory":
				_, st := registerTestMemoryTarget(t)
				var err error
				h, err = planning.WithStore(borrowed{st})
				if err != nil {
					t.Fatalf("open memory: %v", err)
				}
				t.Cleanup(func() { _ = h.Close() })
			case "sqlite":
				target := filepath.Join(t.TempDir(), "c4-household-risk.sqlite")
				var err error
				h, err = planning.Open(ctx, target)
				if err != nil {
					if strings.Contains(err.Error(), "this build omits SQLite") {
						t.Skip("SQLite disabled under planfi_nosqlite build tag")
					}
					t.Fatalf("open sqlite: %v", err)
				}
				t.Cleanup(func() { _ = h.Close() })
			case "postgres":
				target := disposablePostgres(t)
				var err error
				h, err = planning.Open(ctx, target)
				if err != nil {
					t.Fatalf("open postgres: %v", err)
				}
				t.Cleanup(func() { _ = h.Close() })
			}

			// Seed unified R-1..R-4 household (omitting opening cash first to test R-4(d)).
			for _, ent := range []planning.HouseholdEntity{
				{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				{ID: "sam", Kind: planning.HouseholdEntityPerson, DisplayName: "Sam Rivera"},
			} {
				if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
					Payload: ent, EffectiveAt: "2020-01-01",
				}); err != nil {
					t.Fatalf("SaveHouseholdEntity(%s): %v", ent.ID, err)
				}
			}

			for _, e := range []planning.Entry{
				{ID: "housing", Name: "Housing", Kind: planning.Expense, Amount: planning.USDFromCents(300_000), Frequency: planning.Monthly, StartDate: "2025-01-01"},
				{ID: "groceries", Name: "Groceries", Kind: planning.Expense, Amount: planning.USDFromCents(80_000), Frequency: planning.Monthly, StartDate: "2025-01-01"},
				{ID: "term-prem", Name: "Term Life Premium", Kind: planning.Expense, Amount: planning.USDFromCents(240_000), Frequency: planning.Annual, StartDate: "2025-01-01"},
				{ID: "dining", Name: "Dining", Kind: planning.Expense, Category: "dining", Amount: planning.USDFromCents(60_000), Frequency: planning.Monthly, StartDate: "2025-01-01"},
				{ID: "travel", Name: "Travel", Kind: planning.Expense, Category: "travel", Amount: planning.USDFromCents(120_000), Frequency: planning.Quarterly, StartDate: "2025-01-01"},
				{ID: "salary", Name: "Salary", Kind: planning.Income, Amount: planning.USDFromCents(1_500_000), Frequency: planning.Monthly, StartDate: "2025-01-01"},
			} {
				if _, err := h.SaveEntry(ctx, e, ""); err != nil {
					t.Fatalf("SaveEntry(%s): %v", e.ID, err)
				}
			}

			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "taxable-main", Name: "Taxable Brokerage", Owners: []string{"Alex"},
					Institution: "Vanguard", Kind: "brokerage", AsOf: "2026-06-15",
					Balance: planning.KnownBalance(planning.USDFromCents(80_000_000)),
					Holdings: []planning.InvestmentHolding{
						{Name: "Acme Corp", Symbol: "ACME", Value: planning.USDFromCents(10_000_000)},
						{Name: "Total Stock", Symbol: "VTI", Value: planning.USDFromCents(70_000_000)},
					},
				},
			}); err != nil {
				t.Fatalf("SaveInvestmentAccount: %v", err)
			}
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant: planning.EquityGrant{
					ID: "acme-rsu", Kind: "rsu", Symbol: "ACME", Owner: "Alex", GrantDate: "2024-06-01",
					TotalShares: planning.WholeShares(2000),
					VestingSchedule: []planning.EquityVestTranche{
						{ID: "t1", VestDate: "2025-06-01", Shares: planning.WholeShares(1000)},
						{ID: "t2", VestDate: "2027-06-01", Shares: planning.WholeShares(1000)},
					},
				},
			}); err != nil {
				t.Fatalf("SaveEquityGrant(rsu): %v", err)
			}
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant: planning.EquityGrant{
					ID: "acme-iso", Kind: "iso", Symbol: "ACME", Owner: "Alex", GrantDate: "2024-06-01",
					ExpirationDate: "2034-06-01", TotalShares: planning.WholeShares(1000), StrikePrice: pricePtr(t, "80.00"),
				},
			}); err != nil {
				t.Fatalf("SaveEquityGrant(iso): %v", err)
			}
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant: planning.EquityGrant{
					ID: "acme-iso-uw", Kind: "iso", Symbol: "ACME", Owner: "Alex", GrantDate: "2024-06-01",
					ExpirationDate: "2034-06-01", TotalShares: planning.WholeShares(500), StrikePrice: pricePtr(t, "250.00"),
				},
			}); err != nil {
				t.Fatalf("SaveEquityGrant(iso-uw): %v", err)
			}
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
				Symbol: "ACME", AsOf: time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC), Price: *pricePtr(t, "150.00"), Source: "test",
			}}); err != nil {
				t.Fatalf("SaveQuotes: %v", err)
			}
			if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID: "art-1", Name: "Fine Art", Kind: planning.OtherAssetCollectible,
					ValuationUSD: usdPtr(10_000_000), ValuedAsOf: "2026-06-01",
				},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveOtherAsset: %v", err)
			}
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID: "main-home", Name: "Main Home", Kind: "primary_residence", Owner: "Alex",
					PurchaseDate: "2020-01-01", PurchasePrice: planning.USDFromCents(45_000_000),
					PrimaryResidenceStartDate: "2020-01-01", PrimaryResidenceEndDate: "2050-01-01",
				},
			}); err != nil {
				t.Fatalf("SaveRealEstateProperty: %v", err)
			}
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID: "mort-1", Date: "2026-06-01",
				Principal: planning.USDFromCents(40_000_000),
			}); err != nil {
				t.Fatalf("SaveLenderLoan: %v", err)
			}

			ben := &planning.PolicyBeneficiaries{Primary: []planning.PolicyBeneficiaryShare{{EntityID: "sam", Bps: 10000}}}
			for _, p := range []planning.InsurancePolicy{
				{
					ID: "umb-1", Kind: planning.InsurancePolicyUmbrella, Carrier: "SafeCo", PolicyNumber: "UM-9001",
					EmployerSponsored: false, InsuredEntityID: "alex", OwnerEntityID: "alex",
					CoverageAmount: planning.USDFromCents(100_000_000), Deductible: planning.USDFromCents(0), AnnualPremium: planning.USDFromCents(0),
					RenewalDate: "2026-01-01",
				},
				{
					ID: "term-port", Kind: planning.InsurancePolicyTermLife, Carrier: "Acme Life", PolicyNumber: "TL-9002",
					EmployerSponsored: false, InsuredEntityID: "alex", OwnerEntityID: "alex",
					LinkedExpenseID: "term-prem", CoverageAmount: planning.USDFromCents(100_000_000),
					Deductible: planning.USDFromCents(0), AnnualPremium: planning.USDFromCents(240_000),
					RenewalDate: "2026-01-01", TermEndDate: "2028-06-15", Beneficiaries: ben,
				},
				{
					ID: "term-emp", Kind: planning.InsurancePolicyTermLife, Carrier: "Group Life", PolicyNumber: "GE-9003",
					EmployerSponsored: true, InsuredEntityID: "alex", OwnerEntityID: "alex",
					CoverageAmount: planning.USDFromCents(80_000_000), Deductible: planning.USDFromCents(0), AnnualPremium: planning.USDFromCents(0),
					RenewalDate: "2026-01-01", TermEndDate: "2035-12-31", Beneficiaries: ben,
				},
				{
					ID: "term-exp", Kind: planning.InsurancePolicyTermLife, Carrier: "Old Life", PolicyNumber: "EX-9004",
					EmployerSponsored: false, InsuredEntityID: "alex", OwnerEntityID: "alex",
					CoverageAmount: planning.USDFromCents(50_000_000), Deductible: planning.USDFromCents(0), AnnualPremium: planning.USDFromCents(0),
					RenewalDate: "2025-06-14", TermEndDate: "2026-06-14", Beneficiaries: ben,
				},
				{
					ID: "ltd-emp", Kind: planning.InsurancePolicyDisability, Carrier: "Group LTD", PolicyNumber: "LD-9005",
					EmployerSponsored: true, InsuredEntityID: "alex", OwnerEntityID: "alex",
					CoverageAmount: planning.USDFromCents(9_600_000), Deductible: planning.USDFromCents(0), AnnualPremium: planning.USDFromCents(0),
					RenewalDate: "2026-01-01",
				},
			} {
				if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
					Payload: p, EffectiveAt: "2025-01-01",
				}); err != nil {
					t.Fatalf("SaveInsurancePolicy(%s): %v", p.ID, err)
				}
			}

			gotPayloads := map[string][]byte{}
			runAndCheckReadOnly := func(name string, req planning.AssessHouseholdRiskRequest) planning.AssessHouseholdRiskResult {
				t.Helper()
				before, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatalf("StateSummary before (%s): %v", name, err)
				}
				res, err := h.AssessHouseholdRisk(ctx, req)
				if err != nil {
					t.Fatalf("AssessHouseholdRisk(%s): %v", name, err)
				}
				after, err := h.StateSummary(ctx)
				if err != nil {
					t.Fatalf("StateSummary after (%s): %v", name, err)
				}
				if !reflect.DeepEqual(before, after) {
					t.Fatalf("AssessHouseholdRisk(%s) mutated store state", name)
				}
				raw, err := json.Marshal(res)
				if err != nil {
					t.Fatalf("Marshal(%s): %v", name, err)
				}
				gotPayloads[name] = raw
				return res
			}

			baseReq := planning.AssessHouseholdRiskRequest{
				AsOf:                      "2026-06-15",
				RealEstateMarketValues:    map[string]planning.USD{"main-home": planning.USDFromCents(50_000_000)},
				ExcludeDiversifiedSymbols: []string{"VTI"},
				DiscretionaryCategories:   []string{"dining", "travel"},
				TargetRunwayMonths:        intPtr(6),
			}

			// R-4(d): Omitted cash -> insufficient_input / missing_liquid_cash.
			resOmitted := runAndCheckReadOnly("r4-omitted", baseReq)
			if resOmitted.Complete || resOmitted.JobLossRunway.Status != planning.RiskStatusInsufficientInput {
				t.Fatalf("omitted cash: complete=%v status=%q", resOmitted.Complete, resOmitted.JobLossRunway.Status)
			}

			// R-4(a) + unified R-1..R-4: $29,999.99 opening cash -> 1-cent shortfall boundary.
			cashRev, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(2_999_999), "")
			if err != nil {
				t.Fatalf("SetOpeningCash($29,999.99): %v", err)
			}
			resShort := runAndCheckReadOnly("unified-r1-r4-short", baseReq)
			if !resShort.Complete {
				t.Fatalf("expected Complete=true on unified-r1-r4-short")
			}
			if resShort.JobLossRunway.BaselineFullMonths == nil || *resShort.JobLossRunway.BaselineFullMonths != 5 ||
				resShort.JobLossRunway.BaselineRunwayMonthsHundredths == nil || *resShort.JobLossRunway.BaselineRunwayMonthsHundredths != 600 ||
				resShort.JobLossRunway.MeetsBaselineTarget == nil || *resShort.JobLossRunway.MeetsBaselineTarget {
				t.Fatalf("unexpected R-4(a) baseline runway: %+v", resShort.JobLossRunway)
			}
			if v, ok := resShort.JobLossRunway.BaselineShortfallUSD.Value(); !ok || v.Cents() != 1 {
				t.Fatalf("R-4(a) baselineShortfallUsd = (%v, %v), want $0.01", v, ok)
			}
			if resShort.JobLossRunway.ReducedFullMonths == nil || *resShort.JobLossRunway.ReducedFullMonths != 7 ||
				resShort.JobLossRunway.ReducedRunwayMonthsHundredths == nil || *resShort.JobLossRunway.ReducedRunwayMonthsHundredths != 750 ||
				resShort.JobLossRunway.MeetsReducedTarget == nil || !*resShort.JobLossRunway.MeetsReducedTarget {
				t.Fatalf("unexpected R-4(a) reduced runway: %+v", resShort.JobLossRunway)
			}
			if len(resShort.JobLossRunway.LapsedEmployerSponsoredPolicies) != 2 ||
				resShort.JobLossRunway.LapsedEmployerSponsoredPolicies[0].PolicyID != "ltd-emp" ||
				resShort.JobLossRunway.LapsedEmployerSponsoredPolicies[1].PolicyID != "term-emp" {
				t.Fatalf("unexpected lapsedEmployerSponsoredPolicies: %+v", resShort.JobLossRunway.LapsedEmployerSponsoredPolicies)
			}
			if resShort.Concentration.EmployerEquityConcentrationBps == nil || *resShort.Concentration.EmployerEquityConcentrationBps != 3137 {
				t.Fatalf("unexpected R-3 employerEquityConcentrationBps: %+v", resShort.Concentration.EmployerEquityConcentrationBps)
			}

			// R-4(b): $30,000.00 -> shortfall clears.
			cashRev, err = h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(3_000_000), cashRev)
			if err != nil {
				t.Fatalf("SetOpeningCash($30,000.00): %v", err)
			}
			resClean := runAndCheckReadOnly("r4-clean", baseReq)
			if resClean.JobLossRunway.MeetsBaselineTarget == nil || !*resClean.JobLossRunway.MeetsBaselineTarget {
				t.Fatalf("R-4(b) meetsBaselineTarget = %v, want true", resClean.JobLossRunway.MeetsBaselineTarget)
			}
			if v, ok := resClean.JobLossRunway.BaselineShortfallUSD.Value(); !ok || v.Cents() != 0 {
				t.Fatalf("R-4(b) baselineShortfallUsd = (%v, %v), want $0.00", v, ok)
			}

			// R-4(c): known $0.00 -> 0 months and $30,000.00 shortfall.
			if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(0), cashRev); err != nil {
				t.Fatalf("SetOpeningCash($0.00): %v", err)
			}
			resZero := runAndCheckReadOnly("r4-zero", baseReq)
			if resZero.JobLossRunway.BaselineFullMonths == nil || *resZero.JobLossRunway.BaselineFullMonths != 0 {
				t.Fatalf("R-4(c) baselineFullMonths = %v, want 0", resZero.JobLossRunway.BaselineFullMonths)
			}
			if v, ok := resZero.JobLossRunway.BaselineShortfallUSD.Value(); !ok || v.Cents() != 3_000_000 {
				t.Fatalf("R-4(c) baselineShortfallUsd = (%v, %v), want $30,000.00", v, ok)
			}

			if baselinePayloads == nil {
				baselinePayloads = gotPayloads
			} else {
				for k, want := range baselinePayloads {
					if !bytes.Equal(gotPayloads[k], want) {
						t.Fatalf("backend %s mismatch on %s:\ngot:  %s\nwant: %s", backend, k, gotPayloads[k], want)
					}
				}
			}
		})
	}
}

func TestHouseholdMandateCRUDAndBiTemporalStoreParity(t *testing.T) {
	ctx := t.Context()

	baseMandate := func() planning.HouseholdMandate {
		return planning.HouseholdMandate{
			CashReserveFloor:    planning.USDFromCents(2_500_000),
			CashReserveTarget:   planning.USDFromCents(4_000_000),
			MonthlyInvestTarget: planning.USDFromCents(350_000),
			AllocationTargets: []planning.MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 2500, BandBps: 300},
				{AssetClass: "intl_equity", TargetBps: 1500, BandBps: 300},
			},
			MaxSingleStockBps:           1000,
			MinUmbrellaCoverageRatioBps: 15000,
			TaxPriorityOrder: []string{
				planning.TaxPriorityEmergencyCash,
				planning.TaxPriority401kMatch,
				planning.TaxPriorityHSA,
				planning.TaxPriorityRothIRA,
				planning.TaxPriority401kMax,
				planning.TaxPriorityTaxableBrokerage,
			},
			AlertMaterialityUSD: planning.USDFromCents(50_000),
			FamilyPriorities: []string{
				"Protect 6 months liquid emergency runway",
				"Max tax-advantaged accounts before taxable brokerage",
			},
		}
	}

	var baselineBudget *planning.BudgetMonth
	var baselineCalendar *planning.CashCalendar
	var baselineReview *planning.Review
	var baselineForecast []planning.MonthBalance
	var baselineMandatePayload *planning.HouseholdMandate

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			openBackend := func(t *testing.T, label string) (string, *planning.Household) {
				t.Helper()
				switch backend {
				case "memory":
					target, st := registerTestMemoryTarget(t)
					h, err := planning.WithStore(borrowed{st})
					if err != nil {
						t.Fatalf("open memory (%s): %v", label, err)
					}
					t.Cleanup(func() { _ = h.Close() })
					return target, h
				case "sqlite":
					target := filepath.Join(t.TempDir(), label+".sqlite")
					h, err := planning.Open(ctx, target)
					if err != nil {
						if strings.Contains(err.Error(), "this build omits SQLite") {
							t.Skip("SQLite disabled under planfi_nosqlite build tag")
						}
						t.Fatalf("open sqlite (%s): %v", label, err)
					}
					t.Cleanup(func() { _ = h.Close() })
					return target, h
				case "postgres":
					target := disposablePostgres(t)
					h, err := planning.Open(ctx, target)
					if err != nil {
						t.Fatalf("open postgres (%s): %v", label, err)
					}
					t.Cleanup(func() { _ = h.Close() })
					return target, h
				default:
					t.Fatalf("unknown backend %q", backend)
					return "", nil
				}
			}

			target, h := openBackend(t, "c5-household-mandate")

			// Seed baseline Budget/Review/Forecast state with non-round dollars.
			if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(100007), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID:        "salary",
				Name:      "Monthly Salary",
				Kind:      planning.Income,
				Frequency: planning.Monthly,
				StartDate: "2026-05-01",
				Amount:    planning.USDFromCents(600003),
			}, ""); err != nil {
				t.Fatalf("SaveEntry(salary): %v", err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID:        "housing",
				Name:      "Housing",
				Kind:      planning.Expense,
				Frequency: planning.Monthly,
				StartDate: "2026-05-05",
				Amount:    planning.USDFromCents(240019),
			}, ""); err != nil {
				t.Fatalf("SaveEntry(housing): %v", err)
			}
			scenInfo, err := h.CreateScenarioDocument(ctx, "baseline", []byte(examples.Plan))
			if err != nil {
				t.Fatalf("CreateScenarioDocument: %v", err)
			}
			if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
				Scenario: "baseline",
				Action:   planning.LinkBudgetCash,
				Month:    "2026-05",
				Revision: scenInfo.Revision,
			}); err != nil {
				t.Fatalf("UseBudgetCash: %v", err)
			}

			bmBefore, err := h.MonthlyBudget(ctx, "2026-05")
			if err != nil {
				t.Fatalf("MonthlyBudget before: %v", err)
			}
			calBefore, err := h.CashCalendar(ctx, planning.CashCalendarPeriod{
				Month: "2026-05", ThroughMonth: "2026-06", ReserveFloor: planning.USDFromCents(50000),
			})
			if err != nil {
				t.Fatalf("CashCalendar before: %v", err)
			}
			revBefore, err := h.Review(ctx, "baseline", "2026-05-31")
			if err != nil {
				t.Fatalf("Review before: %v", err)
			}
			fcBefore, err := h.Forecast(ctx, "baseline", 12)
			if err != nil {
				t.Fatalf("Forecast before: %v", err)
			}

			// Invalid / secret write leaves zero rows.
			badSecret := baseMandate()
			badSecret.FamilyPriorities = []string{"abandon ability able about above absent absorb abstract absurd abuse access accident"}
			if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				Payload:     badSecret,
				EffectiveAt: "2026-05-01",
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("secret write err = %v, want ErrInvalidInput", err)
			} else if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/payload/familyPriorities/0" {
				t.Fatalf("secret write pointer = (%q, %v), want /payload/familyPriorities/0", ptr, ok)
			}
			if _, err := h.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetHouseholdMandate after failed secret write = %v, want ErrNotFound", err)
			}

			// First create with non-empty expectedRevision -> ErrNotFound.
			if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				Payload:          baseMandate(),
				EffectiveAt:      "2026-05-01",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("first create with expectedRevision err = %v, want ErrNotFound", err)
			}

			// First create -> rev 1 active.
			rev1, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				Payload:       baseMandate(),
				EffectiveAt:   "2026-05-01",
				ActorEntityID: "alex",
				SourceDocID:   "ips-2026",
				ProposalID:    "prop-1",
			})
			if err != nil || rev1.Revision != "1" || rev1.Status != planning.EnvelopeStatusActive {
				t.Fatalf("SaveHouseholdMandate(rev1) = (%+v, %v)", rev1, err)
			}

			// Replace active without expectedRevision -> ErrAlreadyExists.
			if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				Payload:     baseMandate(),
				EffectiveAt: "2026-05-02",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("replace without expectedRevision err = %v, want ErrAlreadyExists", err)
			}

			// Guarded idempotent no-op returns exact rev1 with zero extra revisions.
			noopEnv, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				Payload:          baseMandate(),
				EffectiveAt:      "2026-05-01",
				ExpectedRevision: "1",
				ActorEntityID:    "alex",
				SourceDocID:      "ips-2026",
				ProposalID:       "prop-1",
			})
			if err != nil || !reflect.DeepEqual(noopEnv, rev1) {
				t.Fatalf("guarded no-op = (%+v, %v), want %+v", noopEnv, err, rev1)
			}

			// Concurrent replace on rev 1: 1 wins (rev 2), 1 returns ErrRevisionConflict.
			var wg sync.WaitGroup
			gate := make(chan struct{})
			type saveRes struct {
				env planning.VersionedEnvelope[planning.HouseholdMandate]
				err error
			}
			out := make([]saveRes, 2)
			for i := 0; i < 2; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					p := baseMandate()
					p.CashReserveTarget = planning.USDFromCents(4_500_000 + int64(idx)*100_000)
					<-gate
					env, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
						Payload:          p,
						EffectiveAt:      "2026-05-15",
						ExpectedRevision: "1",
					})
					out[idx] = saveRes{env: env, err: err}
				}(i)
			}
			close(gate)
			wg.Wait()
			var wins, conflicts int
			var rev2 planning.VersionedEnvelope[planning.HouseholdMandate]
			for _, r := range out {
				switch {
				case r.err == nil:
					wins++
					rev2 = r.env
				case errors.Is(r.err, planning.ErrRevisionConflict):
					conflicts++
				default:
					t.Fatalf("concurrent SaveHouseholdMandate error: %v", r.err)
				}
			}
			if wins != 1 || conflicts != 1 || rev2.Revision != "2" {
				t.Fatalf("concurrent race: wins=%d conflicts=%d rev=%q", wins, conflicts, rev2.Revision)
			}

			// Archive rev 2 -> tombstone rev 3.
			tomb3, err := h.ArchiveHouseholdMandate(ctx, planning.ArchiveHouseholdMandateRequest{
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: "2",
				ActorEntityID:    "alex",
			})
			if err != nil || tomb3.Revision != "3" || tomb3.Status != planning.EnvelopeStatusTombstoned {
				t.Fatalf("ArchiveHouseholdMandate = (%+v, %v)", tomb3, err)
			}
			if _, err := h.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetHouseholdMandate(archived) = %v, want ErrNotFound", err)
			}

			// Re-adopt after archive: wrong expectedRevision -> ErrRevisionConflict; matching tombstone rev "3" -> active rev 4.
			if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				Payload:          baseMandate(),
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "2",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("re-adopt with stale expectedRevision err = %v, want ErrRevisionConflict", err)
			}
			rev4Payload := baseMandate()
			rev4Payload.MonthlyInvestTarget = planning.USDFromCents(400_000)
			rev4, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				Payload:          rev4Payload,
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "3",
				ActorEntityID:    "sam",
			})
			if err != nil || rev4.Revision != "4" || rev4.Status != planning.EnvelopeStatusActive {
				t.Fatalf("re-adopt rev4 = (%+v, %v)", rev4, err)
			}

			// Verify bi-temporal AsOf reads and AuditLog across the full lifecycle.
			checkLifecycleReads := func(label string, hh *planning.Household) {
				t.Helper()
				cur, err := hh.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{})
				if err != nil || cur.Revision != "4" || !reflect.DeepEqual(cur.Payload, rev4.Payload) {
					t.Fatalf("%s GetHouseholdMandate(current) = (%+v, %v), want rev 4", label, cur, err)
				}
				if _, err := hh.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{AsOf: "2026-04-30"}); !errors.Is(err, planning.ErrNotFound) {
					t.Fatalf("%s AsOf 2026-04-30 err = %v, want ErrNotFound", label, err)
				}
				a1, err := hh.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{AsOf: "2026-05-01"})
				if err != nil || a1.Revision != "1" || !reflect.DeepEqual(a1.Payload, rev1.Payload) {
					t.Fatalf("%s AsOf 2026-05-01 = (%+v, %v), want rev 1", label, a1, err)
				}
				a2, err := hh.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{AsOf: "2026-05-15"})
				if err != nil || a2.Revision != "2" || !reflect.DeepEqual(a2.Payload, rev2.Payload) {
					t.Fatalf("%s AsOf 2026-05-15 = (%+v, %v), want rev 2", label, a2, err)
				}
				if _, err := hh.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{AsOf: "2026-06-15"}); !errors.Is(err, planning.ErrNotFound) {
					t.Fatalf("%s AsOf 2026-06-15 (tombstoned) err = %v, want ErrNotFound", label, err)
				}
				a4, err := hh.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{AsOf: "2026-07-15"})
				if err != nil || a4.Revision != "4" || !reflect.DeepEqual(a4.Payload, rev4.Payload) {
					t.Fatalf("%s AsOf 2026-07-15 = (%+v, %v), want rev 4", label, a4, err)
				}
				auditRes, err := hh.AuditLog(ctx, planning.AuditLogRequest{
					TargetRef: &planning.AuditLogTargetRef{
						Domain:   "household-mandate",
						KeyParts: []string{planning.HouseholdMandateDefaultID},
					},
					Limit: 10,
				})
				if err != nil || len(auditRes.Entries) != 4 {
					t.Fatalf("%s AuditLog(household-mandate) len=%d err=%v, want 4", label, len(auditRes.Entries), err)
				}
				if auditRes.Entries[0].Revision != "1" || auditRes.Entries[2].Status != planning.EnvelopeStatusTombstoned || auditRes.Entries[3].Revision != "4" {
					t.Fatalf("%s unexpected AuditLog entries: %+v", label, auditRes.Entries)
				}
				verifyRes, err := hh.Verify(ctx)
				if err != nil || len(verifyRes.Issues) != 0 {
					t.Fatalf("%s Verify issues=%+v err=%v", label, verifyRes.Issues, err)
				}
			}

			checkLifecycleReads(backend, h)

			// Verify exact 0-cent replay delta on Budget/Review/Forecast.
			bmAfter, err := h.MonthlyBudget(ctx, "2026-05")
			if err != nil || !reflect.DeepEqual(bmAfter, bmBefore) {
				t.Fatalf("BudgetMonth diverged: err=%v", err)
			}
			calAfter, err := h.CashCalendar(ctx, planning.CashCalendarPeriod{
				Month: "2026-05", ThroughMonth: "2026-06", ReserveFloor: planning.USDFromCents(50000),
			})
			if err != nil || !reflect.DeepEqual(calAfter, calBefore) {
				t.Fatalf("CashCalendar diverged: err=%v", err)
			}
			revAfter, err := h.Review(ctx, "baseline", "2026-05-31")
			if err != nil || !reflect.DeepEqual(revAfter, revBefore) {
				t.Fatalf("Review diverged: err=%v", err)
			}
			fcAfter, err := h.Forecast(ctx, "baseline", 12)
			if err != nil || !reflect.DeepEqual(fcAfter, fcBefore) {
				t.Fatalf("Forecast diverged: err=%v", err)
			}

			// Verify cross-backend parity across memory, sqlite, and postgres.
			if baselineMandatePayload == nil {
				cpM := rev4.Payload
				cpB := bmAfter
				cpC := calAfter
				cpR := revAfter
				baselineMandatePayload = &cpM
				baselineBudget = &cpB
				baselineCalendar = &cpC
				baselineReview = &cpR
				baselineForecast = fcAfter
			} else {
				if !reflect.DeepEqual(rev4.Payload, *baselineMandatePayload) {
					t.Fatalf("backend %s mandate payload mismatch:\ngot =%+v\nwant=%+v", backend, rev4.Payload, *baselineMandatePayload)
				}
				if !reflect.DeepEqual(bmAfter, *baselineBudget) || !reflect.DeepEqual(calAfter, *baselineCalendar) ||
					!reflect.DeepEqual(revAfter, *baselineReview) || !reflect.DeepEqual(fcAfter, baselineForecast) {
					t.Fatalf("backend %s replay mismatch", backend)
				}
			}

			// Verify 4-way parity through storage.Copy and HouseholdSnapshot/v1.
			copyMem, _ := registerTestMemoryTarget(t)
			if err := storage.Copy(ctx, target, copyMem); err != nil {
				t.Fatalf("storage.Copy(%s->memory): %v", backend, err)
			}
			copiedH, err := planning.Open(ctx, copyMem)
			if err != nil {
				t.Fatalf("open copyMem: %v", err)
			}
			checkLifecycleReads(backend+"-copy->memory", copiedH)
			_ = copiedH.Close()

			var snap bytes.Buffer
			if _, err := storage.ExportSnapshot(ctx, target, &snap); err != nil {
				t.Fatalf("ExportSnapshot(%s): %v", backend, err)
			}
			snapMem, _ := registerTestMemoryTarget(t)
			if _, err := storage.ImportSnapshot(ctx, snapMem, bytes.NewReader(snap.Bytes())); err != nil {
				t.Fatalf("ImportSnapshot(%s->memory): %v", backend, err)
			}
			snappedH, err := planning.Open(ctx, snapMem)
			if err != nil {
				t.Fatalf("open snapMem: %v", err)
			}
			checkLifecycleReads(backend+"-snapshot->memory", snappedH)
			_ = snappedH.Close()
		})
	}
}

func TestDecisionRecordAndExceptionStateCRUDAndBiTemporalStoreParity(t *testing.T) {
	ctx := t.Context()
	const sampleDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	baseDecision := func() planning.DecisionRecord {
		return planning.DecisionRecord{
			ID:             "dec-2026-07-auto-invest",
			Title:          "Automate $2,500 monthly taxable index transfer",
			Status:         planning.DecisionStatusApproved,
			Category:       planning.DecisionCategoryInvesting,
			SnapshotDigest: sampleDigest,
			ReceiptID:      "sha256:" + sampleDigest,
			Summary:        "Transfer $2,500.00 monthly from joint checking to taxable brokerage.",
			Rationale:      "Cash reserve exceeds target floor; deploying surplus maintains target equity band.",
			Alternatives: []planning.DecisionAlternative{
				{
					Title:          "Hold extra cash in HYSA",
					Summary:        "Leave monthly surplus in savings at 4.0% APY.",
					RejectedReason: "Exceeds cash reserve target.",
				},
			},
			ApprovedBy: []string{"person-sam", "person-alex"},
			DecidedAt:  "2026-07-01",
			VerificationRule: &planning.DecisionVerificationRule{
				Kind:           planning.DecisionVerificationRuleBankPosting,
				WindowStart:    "2026-07-01",
				WindowEnd:      "2026-07-31",
				ExpectedAmount: planning.USDFromCents(250_000),
				Tolerance:      planning.USDFromCents(1_000),
				Direction:      planning.DecisionVerificationDirectionOutflow,
				Destination:    "joint-checking",
				PayeeContains:  "Vanguard",
				Category:       "investing",
			},
		}
	}

	const sampleFP = "bill_variance:missing:rent:2026-07-01"
	const secondFP = "cash_calendar:breach:2026-07-15"

	var baselineDecision *planning.DecisionRecord
	var baselineException *planning.ExceptionState
	var baselineBudget *planning.BudgetMonth
	var baselineForecast []planning.MonthBalance

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var target string
			var h *planning.Household
			var err error
			switch backend {
			case "memory":
				var st household.Store
				target, st = registerTestMemoryTarget(t)
				h, err = planning.WithStore(borrowed{st})
			case "sqlite":
				target = filepath.Join(t.TempDir(), "c6-decision-exception.sqlite")
				h, err = planning.Open(ctx, target)
				if err != nil && strings.Contains(err.Error(), "this build omits SQLite") {
					t.Skip("SQLite disabled under planfi_nosqlite build tag")
				}
			case "postgres":
				target = disposablePostgres(t)
				h, err = planning.Open(ctx, target)
			}
			if err != nil {
				t.Fatalf("open %s: %v", backend, err)
			}
			defer h.Close()

			// Seed baseline Budget + Forecast state to assert 0-cent replay delta.
			if _, err := h.SetOpeningCash(ctx, "2026-07-01", planning.USDFromCents(100007), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID:        "salary",
				Name:      "Monthly Salary",
				Kind:      planning.Income,
				Frequency: planning.Monthly,
				StartDate: "2026-07-01",
				Amount:    planning.USDFromCents(600003),
			}, ""); err != nil {
				t.Fatalf("SaveEntry: %v", err)
			}
			if _, err := h.CreateScenarioDocument(ctx, "baseline", []byte(examples.Plan)); err != nil {
				t.Fatalf("CreateScenarioDocument: %v", err)
			}
			bmBefore, err := h.MonthlyBudget(ctx, "2026-07")
			if err != nil {
				t.Fatalf("MonthlyBudget before: %v", err)
			}
			fcBefore, err := h.Forecast(ctx, "baseline", 12)
			if err != nil {
				t.Fatalf("Forecast before: %v", err)
			}

			// Seed HouseholdEntities required for DecisionRecord.ApprovedBy.
			for _, id := range []string{"person-alex", "person-sam"} {
				if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
					Payload: planning.HouseholdEntity{
						ID:          id,
						Kind:        planning.HouseholdEntityPerson,
						DisplayName: "Entity " + id,
					},
					EffectiveAt: "2026-01-01",
				}); err != nil {
					t.Fatalf("SaveHouseholdEntity(%s): %v", id, err)
				}
			}

			// DecisionRecord: unknown approvedBy entity rejected atomically.
			badDec := baseDecision()
			badDec.ApprovedBy = []string{"person-alex", "person-missing"}
			if _, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
				Payload:     badDec,
				EffectiveAt: "2026-07-01",
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("missing approvedBy err = %v, want ErrInvalidInput", err)
			} else if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/payload/approvedBy/1" {
				t.Fatalf("missing approvedBy ptr = (%q, %v), want /payload/approvedBy/1", ptr, ok)
			}

			// DecisionRecord rev 1 -> idempotent no-op -> rev 2 -> archive rev 3 -> re-adopt rev 4.
			decRev1, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
				Payload:       baseDecision(),
				EffectiveAt:   "2026-07-01",
				ActorEntityID: "person-alex",
				SourceDocID:   "doc-minutes",
				ProposalID:    "prop-dec-1",
			})
			if err != nil || decRev1.Revision != "1" {
				t.Fatalf("SaveDecisionRecord(rev1) = (%+v, %v)", decRev1, err)
			}
			decNoop, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
				Payload:          baseDecision(),
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
				ActorEntityID:    "person-alex",
				SourceDocID:      "doc-minutes",
				ProposalID:       "prop-dec-1",
			})
			if err != nil || !reflect.DeepEqual(decNoop, decRev1) {
				t.Fatalf("DecisionRecord guarded no-op = (%+v, %v), want %+v", decNoop, err, decRev1)
			}
			// Archiving approving entity person-sam must succeed and not block household lifecycle.
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "person-sam",
				EffectiveAt:      "2026-07-05",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatalf("ArchiveHouseholdEntity(person-sam): %v", err)
			}
			decP2 := baseDecision()
			decP2.Status = planning.DecisionStatusExecuted
			decP2.ApprovedBy = []string{"person-alex"}
			decRev2, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
				Payload:          decP2,
				EffectiveAt:      "2026-07-15",
				ExpectedRevision: "1",
			})
			if err != nil || decRev2.Revision != "2" {
				t.Fatalf("SaveDecisionRecord(rev2) = (%+v, %v)", decRev2, err)
			}
			if _, err := h.ArchiveDecisionRecord(ctx, planning.ArchiveDecisionRecordRequest{
				ID:               decP2.ID,
				EffectiveAt:      "2026-08-01",
				ExpectedRevision: "2",
			}); err != nil {
				t.Fatalf("ArchiveDecisionRecord(rev3): %v", err)
			}
			decP4 := decP2
			decP4.Status = planning.DecisionStatusVerified
			decP4.VerifiedAt = "2026-09-01"
			decRev4, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
				Payload:          decP4,
				EffectiveAt:      "2026-09-01",
				ExpectedRevision: "3",
			})
			if err != nil || decRev4.Revision != "4" {
				t.Fatalf("SaveDecisionRecord(re-adopt rev4) = (%+v, %v)", decRev4, err)
			}

			// ExceptionState: invalid snoozedUntil rejected; rev 1 -> idempotent no-op -> rev 2 -> archive rev 3 -> re-adopt rev 4.
			if _, err := h.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{
				Payload:     planning.ExceptionState{Fingerprint: sampleFP, Status: planning.ExceptionStatusSnoozed},
				EffectiveAt: "2026-07-01",
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("snoozed without snoozedUntil err = %v, want ErrInvalidInput", err)
			}
			excRev1, err := h.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{
				Payload: planning.ExceptionState{
					Fingerprint:  sampleFP,
					Status:       planning.ExceptionStatusSnoozed,
					SnoozedUntil: "2026-07-15",
					Note:         "Landlord traveling",
					UpdatedBy:    "person-alex",
				},
				EffectiveAt:   "2026-07-01",
				ActorEntityID: "person-alex",
			})
			if err != nil || excRev1.Revision != "1" {
				t.Fatalf("SaveExceptionState(rev1) = (%+v, %v)", excRev1, err)
			}
			excNoop, err := h.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{
				Payload: planning.ExceptionState{
					Fingerprint:  sampleFP,
					Status:       planning.ExceptionStatusSnoozed,
					SnoozedUntil: "2026-07-15",
					Note:         "  Landlord traveling  ",
					UpdatedBy:    "person-alex",
				},
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
				ActorEntityID:    "person-alex",
			})
			if err != nil || !reflect.DeepEqual(excNoop, excRev1) {
				t.Fatalf("ExceptionState guarded no-op = (%+v, %v), want %+v", excNoop, err, excRev1)
			}
			excRev2, err := h.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{
				Payload: planning.ExceptionState{
					Fingerprint: sampleFP,
					Status:      planning.ExceptionStatusAcknowledged,
					Note:        "Follow up next week",
				},
				EffectiveAt:      "2026-07-15",
				ExpectedRevision: "1",
			})
			if err != nil || excRev2.Revision != "2" {
				t.Fatalf("SaveExceptionState(rev2) = (%+v, %v)", excRev2, err)
			}
			if _, err := h.ArchiveExceptionState(ctx, planning.ArchiveExceptionStateRequest{
				Fingerprint:      sampleFP,
				EffectiveAt:      "2026-08-01",
				ExpectedRevision: "2",
			}); err != nil {
				t.Fatalf("ArchiveExceptionState(rev3): %v", err)
			}
			excRev4, err := h.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{
				Payload: planning.ExceptionState{
					Fingerprint: sampleFP,
					Status:      planning.ExceptionStatusResolved,
					Note:        "Rent posted",
				},
				EffectiveAt:      "2026-09-01",
				ExpectedRevision: "3",
			})
			if err != nil || excRev4.Revision != "4" {
				t.Fatalf("SaveExceptionState(re-adopt rev4) = (%+v, %v)", excRev4, err)
			}
			if _, err := h.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{
				Payload: planning.ExceptionState{
					Fingerprint: secondFP,
					Status:      planning.ExceptionStatusOpen,
				},
				EffectiveAt: "2026-07-01",
			}); err != nil {
				t.Fatalf("SaveExceptionState(secondFP): %v", err)
			}

			checkReads := func(label string, hh *planning.Household) {
				t.Helper()
				curDec, err := hh.GetDecisionRecord(ctx, planning.GetDecisionRecordRequest{ID: decRev4.Payload.ID})
				if err != nil || curDec.Revision != "4" || !reflect.DeepEqual(curDec.Payload, decRev4.Payload) {
					t.Fatalf("%s GetDecisionRecord(current) = (%+v, %v)", label, curDec, err)
				}
				asOfDec1, err := hh.GetDecisionRecord(ctx, planning.GetDecisionRecordRequest{ID: decRev4.Payload.ID, AsOf: "2026-07-10"})
				if err != nil || asOfDec1.Revision != "1" || !reflect.DeepEqual(asOfDec1.Payload, decRev1.Payload) {
					t.Fatalf("%s GetDecisionRecord(asOf 2026-07-10) = (%+v, %v)", label, asOfDec1, err)
				}
				if _, err := hh.GetDecisionRecord(ctx, planning.GetDecisionRecordRequest{ID: decRev4.Payload.ID, AsOf: "2026-08-15"}); !errors.Is(err, planning.ErrNotFound) {
					t.Fatalf("%s GetDecisionRecord(tombstoned asOf) err = %v, want ErrNotFound", label, err)
				}
				listDec, err := hh.ListDecisionRecords(ctx, planning.ListDecisionRecordsRequest{
					Status:   planning.DecisionStatusVerified,
					Category: planning.DecisionCategoryInvesting,
				})
				if err != nil || len(listDec) != 1 || listDec[0].Revision != "4" {
					t.Fatalf("%s ListDecisionRecords = (%+v, %v)", label, listDec, err)
				}

				curExc, err := hh.GetExceptionState(ctx, planning.GetExceptionStateRequest{Fingerprint: sampleFP})
				if err != nil || curExc.Revision != "4" || !reflect.DeepEqual(curExc.Payload, excRev4.Payload) {
					t.Fatalf("%s GetExceptionState(current) = (%+v, %v)", label, curExc, err)
				}
				asOfExc1, err := hh.GetExceptionState(ctx, planning.GetExceptionStateRequest{Fingerprint: sampleFP, AsOf: "2026-07-10"})
				if err != nil || asOfExc1.Revision != "1" || !reflect.DeepEqual(asOfExc1.Payload, excRev1.Payload) {
					t.Fatalf("%s GetExceptionState(asOf 2026-07-10) = (%+v, %v)", label, asOfExc1, err)
				}
				if _, err := hh.GetExceptionState(ctx, planning.GetExceptionStateRequest{Fingerprint: sampleFP, AsOf: "2026-08-15"}); !errors.Is(err, planning.ErrNotFound) {
					t.Fatalf("%s GetExceptionState(tombstoned asOf) err = %v, want ErrNotFound", label, err)
				}
				listExcPrefix, err := hh.ListExceptionStates(ctx, planning.ListExceptionStatesRequest{
					Prefix: "bill_variance:",
					Status: planning.ExceptionStatusResolved,
				})
				if err != nil || len(listExcPrefix) != 1 || listExcPrefix[0].Payload.Fingerprint != sampleFP {
					t.Fatalf("%s ListExceptionStates(prefix+status) = (%+v, %v)", label, listExcPrefix, err)
				}
				verifyRes, err := hh.Verify(ctx)
				if err != nil || len(verifyRes.Issues) != 0 {
					t.Fatalf("%s Verify issues=%+v err=%v", label, verifyRes.Issues, err)
				}
			}

			checkReads(backend, h)

			// Verify 0-cent replay delta.
			bmAfter, err := h.MonthlyBudget(ctx, "2026-07")
			if err != nil || !reflect.DeepEqual(bmAfter, bmBefore) {
				t.Fatalf("MonthlyBudget diverged: err=%v", err)
			}
			fcAfter, err := h.Forecast(ctx, "baseline", 12)
			if err != nil || !reflect.DeepEqual(fcAfter, fcBefore) {
				t.Fatalf("Forecast diverged: err=%v", err)
			}

			// Verify cross-backend parity across memory, sqlite, and postgres.
			if baselineDecision == nil {
				cpD := decRev4.Payload
				cpE := excRev4.Payload
				cpB := bmAfter
				baselineDecision = &cpD
				baselineException = &cpE
				baselineBudget = &cpB
				baselineForecast = fcAfter
			} else {
				if !reflect.DeepEqual(decRev4.Payload, *baselineDecision) {
					t.Fatalf("backend %s DecisionRecord payload mismatch", backend)
				}
				if !reflect.DeepEqual(excRev4.Payload, *baselineException) {
					t.Fatalf("backend %s ExceptionState payload mismatch", backend)
				}
				if !reflect.DeepEqual(bmAfter, *baselineBudget) || !reflect.DeepEqual(fcAfter, baselineForecast) {
					t.Fatalf("backend %s replay mismatch", backend)
				}
			}

			// 4-way parity through storage.Copy and HouseholdSnapshot/v1.
			copyMem, _ := registerTestMemoryTarget(t)
			if err := storage.Copy(ctx, target, copyMem); err != nil {
				t.Fatalf("storage.Copy(%s->memory): %v", backend, err)
			}
			copiedH, err := planning.Open(ctx, copyMem)
			if err != nil {
				t.Fatalf("open copyMem: %v", err)
			}
			checkReads(backend+"-copy->memory", copiedH)
			_ = copiedH.Close()

			var snap bytes.Buffer
			if _, err := storage.ExportSnapshot(ctx, target, &snap); err != nil {
				t.Fatalf("ExportSnapshot(%s): %v", backend, err)
			}
			snapMem, _ := registerTestMemoryTarget(t)
			if _, err := storage.ImportSnapshot(ctx, snapMem, bytes.NewReader(snap.Bytes())); err != nil {
				t.Fatalf("ImportSnapshot(%s->memory): %v", backend, err)
			}
			snappedH, err := planning.Open(ctx, snapMem)
			if err != nil {
				t.Fatalf("open snapMem: %v", err)
			}
			checkReads(backend+"-snapshot->memory", snappedH)
			_ = snappedH.Close()
		})
	}
}
