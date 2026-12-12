package planning_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func registerTempMemoryStore(t *testing.T, store household.Store) string {
	t.Helper()
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatal(err)
	}
	scheme := "verifytest" + hex.EncodeToString(suffix[:])
	if err := planning.RegisterStore(scheme, func(context.Context, string) (household.Store, error) {
		return nonClosingStore{store}, nil
	}); err != nil {
		t.Fatal(err)
	}
	return scheme + "://household"
}

type nonClosingStore struct{ household.Store }

func (nonClosingStore) Close() error { return nil }

func verifyTestPlan() planning.Plan {
	return planning.Plan{
		Age: new(40.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 30,
		DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.02),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(2500000)},
	}
}

func TestHouseholdVerifyCleanAndNonMutating(t *testing.T) {
	ctx := t.Context()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var (
				h      *planning.Household
				target string
				raw    household.Store
				err    error
			)
			if backend == "memory" {
				mem := memory.New()
				t.Cleanup(func() { mem.Close() })
				raw = mem
				target = registerTempMemoryStore(t, mem)
				h, err = planning.WithStore(nonClosingStore{mem})
			} else {
				requireSQLite(t)
				target = filepath.Join(t.TempDir(), "clean.sqlite")
				h, err = planning.Open(ctx, target)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(250050), ""); err != nil {
				t.Fatal(err)
			}
			if _, err := h.CreateScenario(ctx, "base", verifyTestPlan()); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "acct-1", Name: "Taxable", Kind: "brokerage",
					Owners: []string{"Juniper"}, Institution: "Example", AsOf: "2026-01-31",
					Balance: planning.KnownBalance(planning.USDFromCents(100000)),
				},
			}); err != nil {
				t.Fatal(err)
			}
			// Seed linked dataset, review, transfer, and statement records.
			seed := func(w household.Writer) error {
				if err := storage.Put(w, storage.K("dataset", "digest-1"), storage.Dataset{Payload: []byte(`{"v":1}`)}); err != nil {
					return err
				}
				if err := storage.Put(w, storage.K("review", "base", "2026-01-31"), storage.SavedReview{Digest: "digest-1", Report: []byte(`{"ok":true}`)}); err != nil {
					return err
				}
				if err := storage.Put(w, storage.K("transfer", "xfer-1"), map[string]any{
					"scenario_id": "base", "posted_on": "2026-01-15",
					"from_account": "budget", "to_account": "brokerage", "amount_cents": 1007,
				}); err != nil {
					return err
				}
				return storage.Put(w, storage.K("statement", "base", "2026-01-31"), storage.Statement{JSON: `{"asOf":"2026-01-31"}`})
			}
			if backend == "memory" {
				if err := raw.Update(ctx, seed); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := storage.Update(ctx, target, seed); err != nil {
					t.Fatal(err)
				}
			}

			before, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			got, err := h.Verify(ctx)
			if err != nil {
				t.Fatal(err)
			}
			after, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("Verify mutated household state:\nbefore=%+v\nafter=%+v", before, after)
			}
			if !got.Valid || got.Issues == nil || len(got.Issues) != 0 {
				t.Fatalf("expected valid household with empty issues, got %+v", got)
			}
			if got.SchemaVersion != storage.CurrentModel {
				t.Fatalf("schemaVersion=%d want %d", got.SchemaVersion, storage.CurrentModel)
			}
			for col, want := range map[string]int64{
				"scenario":             1,
				"household_review":     1,
				"review_dataset":       1,
				"account_transfer":     1,
				"brokerage_statement":  1,
				"investment_account":   1,
				"investment_valuation": 1,
				"plan":                 1,
			} {
				if got.Records[col] != want {
					t.Fatalf("records[%q]=%d want %d (all=%+v)", col, got.Records[col], want, got.Records)
				}
			}

			storeReport, err := storage.VerifyStore(ctx, target)
			if err != nil {
				t.Fatalf("VerifyStore failed on clean %s store: %v", backend, err)
			}
			if !reflect.DeepEqual(storeReport.Records, got.Records) {
				t.Fatalf("VerifyStore records mismatch:\nstore=%+v\nhousehold=%+v", storeReport.Records, got.Records)
			}
			if backend == "sqlite" {
				sqliteReport, err := storage.Verify(ctx, target)
				if err != nil {
					t.Fatalf("storage.Verify failed on clean sqlite: %v", err)
				}
				if !reflect.DeepEqual(sqliteReport.Records, got.Records) {
					t.Fatalf("storage.Verify records mismatch:\nsqlite=%+v\nhousehold=%+v", sqliteReport.Records, got.Records)
				}
			}
		})
	}
}

func TestHouseholdVerifyDetectsAllOrphanReferences(t *testing.T) {
	ctx := t.Context()
	mem := memory.New()
	defer mem.Close()
	target := registerTempMemoryStore(t, mem)
	h, err := planning.WithStore(nonClosingStore{mem})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Seed one valid scenario so we can test review.history_digest -> missing dataset independently.
	if _, err := h.CreateScenario(ctx, "valid-scen", verifyTestPlan()); err != nil {
		t.Fatal(err)
	}
	if err := mem.Update(ctx, func(w household.Writer) error {
		if err := storage.Put(w, storage.K("assumption", "missing-scen", "years"), map[string]any{"value": "10"}); err != nil {
			return err
		}
		if err := storage.Put(w, storage.K("account", "missing-scen", "cash"), map[string]any{"assumptions": `{"initialValue":100}`}); err != nil {
			return err
		}
		if err := storage.Put(w, storage.K("review", "missing-scen", "2026-01-31"), storage.SavedReview{Digest: "missing-ds", Report: []byte(`{}`)}); err != nil {
			return err
		}
		if err := storage.Put(w, storage.K("review", "valid-scen", "2026-02-28"), storage.SavedReview{Digest: "missing-ds-2", Report: []byte(`{}`)}); err != nil {
			return err
		}
		if err := storage.Put(w, storage.K("transfer", "orphan-xfer"), map[string]any{
			"scenario_id": "missing-scen", "posted_on": "2026-01-10",
			"from_account": "budget", "to_account": "brokerage", "amount_cents": 500,
		}); err != nil {
			return err
		}
		if err := storage.Put(w, storage.K("statement", "missing-scen", "2026-01-31"), storage.Statement{JSON: `{}`}); err != nil {
			return err
		}
		return storage.Put(w, storage.K("valuation", "missing-acct", "00000000000000000001"), map[string]any{
			"revision": 1, "account_json": `{"id":"missing-acct"}`,
		})
	}); err != nil {
		t.Fatal(err)
	}

	before, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got, err := h.Verify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	after, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("Verify mutated corrupted household state")
	}
	if got.Valid {
		t.Fatalf("expected invalid household, got %+v", got)
	}

	want := []struct {
		code, collection, field, target, targetKey string
		key                                        []string
	}{
		{"orphan_reference", "account_transfer", "scenario_id", "scenario", "missing-scen", []string{"orphan-xfer"}},
		{"orphan_reference", "brokerage_statement", "", "scenario", "missing-scen", []string{"missing-scen", "2026-01-31"}},
		{"orphan_reference", "household_review", "", "scenario", "missing-scen", []string{"missing-scen", "2026-01-31"}},
		{"orphan_reference", "household_review", "history_digest", "review_dataset", "missing-ds", []string{"missing-scen", "2026-01-31"}},
		{"orphan_reference", "household_review", "history_digest", "review_dataset", "missing-ds-2", []string{"valid-scen", "2026-02-28"}},
		{"orphan_reference", "investment_valuation", "", "investment_account", "missing-acct", []string{"missing-acct", "00000000000000000001"}},
		{"orphan_reference", "scenario_account", "", "scenario", "missing-scen", []string{"missing-scen", "cash"}},
		{"orphan_reference", "scenario_assumption", "", "scenario", "missing-scen", []string{"missing-scen", "years"}},
	}
	if len(got.Issues) != len(want) {
		t.Fatalf("got %d issues, want %d:\ngot=%+v", len(got.Issues), len(want), got.Issues)
	}
	for i, w := range want {
		issue := got.Issues[i]
		if issue.Code != w.code || issue.Collection != w.collection || issue.Field != w.field ||
			issue.Target != w.target || issue.TargetKey != w.targetKey || !reflect.DeepEqual(issue.Key, w.key) || issue.Message == "" {
			t.Fatalf("issue[%d]=%+v, want %+v", i, issue, w)
		}
	}

	// VerifyStore must return an error on orphan references while still reporting counts.
	storeReport, err := storage.VerifyStore(ctx, target)
	if err == nil {
		t.Fatalf("expected VerifyStore to fail on orphan records, got report=%+v", storeReport)
	}
	if storeReport.Records["scenario_assumption"] != got.Records["scenario_assumption"] || storeReport.Records["investment_valuation"] != 1 {
		t.Fatalf("unexpected VerifyStore record counts: %+v", storeReport.Records)
	}
}

func TestHouseholdVerifyDetectsInvalidJSONAndSQLiteOrphans(t *testing.T) {
	ctx := t.Context()

	t.Run("memory-invalid-json-and-key", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		target := registerTempMemoryStore(t, mem)
		h, err := planning.WithStore(nonClosingStore{mem})
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		if err := mem.Update(ctx, func(w household.Writer) error {
			if err := w.Put(storage.K("quote", "BAD"), []byte("{not-json")); err != nil {
				return err
			}
			if err := w.Put(storage.K("budget", "bad-plan"), []byte(`{"revision":"r1","payload":"{broken"}`)); err != nil {
				return err
			}
			if err := w.Put(storage.K("history", "00000000000000000001"), []byte(`{"at_ms":1,"actor":"local","id":"bad-plan","old_payload":null,"new_payload":"{broken"}`)); err != nil {
				return err
			}
			return w.Put(storage.K("assumption", "only-one-part"), []byte(`{"value":"10"}`))
		}); err != nil {
			t.Fatal(err)
		}

		got, err := h.Verify(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got.Valid {
			t.Fatalf("expected invalid household, got %+v", got)
		}
		foundInvalidJSON := 0
		foundInvalidKey := 0
		foundOrphan := 0
		for _, issue := range got.Issues {
			switch issue.Code {
			case "invalid_json":
				foundInvalidJSON++
			case "invalid_key":
				foundInvalidKey++
			case "orphan_reference":
				foundOrphan++
			}
		}
		if foundInvalidJSON != 3 || foundInvalidKey != 1 || foundOrphan != 1 {
			t.Fatalf("unexpected issue breakdown (json=%d key=%d orphan=%d): %+v", foundInvalidJSON, foundInvalidKey, foundOrphan, got.Issues)
		}
		if _, err := storage.VerifyStore(ctx, target); err == nil {
			t.Fatal("expected VerifyStore to reject invalid JSON payloads")
		}
	})

	t.Run("sqlite-orphans-and-invalid-plan-payload", func(t *testing.T) {
		requireSQLite(t)
		dbPath := filepath.Join(t.TempDir(), "corrupt.sqlite")
		h, err := planning.Open(ctx, dbPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.CreateScenario(ctx, "base", verifyTestPlan()); err != nil {
			t.Fatal(err)
		}
		if err := h.Close(); err != nil {
			t.Fatal(err)
		}

		// Inject orphan scenario_assumption, orphan household_review, orphan investment_valuation,
		// and invalid JSON in plan.payload directly in SQLite.
		rawDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		_, err = rawDB.Exec(`
			PRAGMA foreign_keys=OFF;
			INSERT INTO scenario_assumption(scenario_id,field,value) VALUES('ghost','years','10');
			INSERT INTO household_review(scenario_id,as_of,history_digest,report) VALUES('ghost','2026-01-31','ghost-digest',X'7B7D');
			INSERT INTO investment_valuation(account_id,revision_key,revision,account_json) VALUES('ghost-acct','00000000000000000001',1,'{"id":"ghost-acct"}');
			INSERT INTO plan(id,revision,payload) VALUES('corrupt-entry','rev-1','{not-valid-json');
		`)
		if err != nil {
			rawDB.Close()
			t.Fatal(err)
		}
		if err := rawDB.Close(); err != nil {
			t.Fatal(err)
		}

		h2, err := planning.Open(ctx, dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer h2.Close()

		before, err := h2.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got, err := h2.Verify(ctx)
		if err != nil {
			t.Fatal(err)
		}
		after, err := h2.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("Verify mutated corrupted SQLite household")
		}
		if got.Valid {
			t.Fatalf("expected invalid SQLite household, got %+v", got)
		}
		// Expect 6 issues:
		// 1. household_review -> scenario ('ghost')
		// 2. household_review.history_digest -> review_dataset ('ghost-digest')
		// 3. investment_valuation -> investment_account ('ghost-acct')
		// 4. plan.payload invalid_json ('corrupt-entry')
		// 5. plan_history.new_payload invalid_json (populated by SQLite history_INSERT trigger)
		// 6. scenario_assumption -> scenario ('ghost')
		if len(got.Issues) != 6 {
			t.Fatalf("expected 6 issues on corrupted sqlite, got %d: %+v", len(got.Issues), got.Issues)
		}
		if _, err := storage.VerifyStore(ctx, dbPath); err == nil {
			t.Fatal("expected VerifyStore to fail on corrupted SQLite household")
		}
		if _, err := storage.Verify(ctx, dbPath); err == nil {
			t.Fatal("expected storage.Verify to fail on corrupted SQLite household")
		}
	})

	t.Run("sqlite-orphan-valuation-only-caught-by-verify", func(t *testing.T) {
		requireSQLite(t)
		// investment_valuation has no SQLite FOREIGN KEY constraint, so pragma_foreign_key_check
		// alone misses it; storage.Verify must still catch it via VerifyReader.
		dbPath := filepath.Join(t.TempDir(), "orphan-val.sqlite")
		h, err := planning.Open(ctx, dbPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.Close(); err != nil {
			t.Fatal(err)
		}
		rawDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rawDB.Exec(`INSERT INTO investment_valuation(account_id,revision_key,revision,account_json) VALUES('orphan-acct','00000000000000000001',1,'{"id":"orphan-acct"}')`); err != nil {
			rawDB.Close()
			t.Fatal(err)
		}
		if err := rawDB.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := storage.Verify(ctx, dbPath); err == nil {
			t.Fatal("expected storage.Verify to catch orphan investment_valuation without SQLite FK")
		}
	})
}

func TestHouseholdVerifyCanceledContext(t *testing.T) {
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.Verify(ctx); err == nil {
		t.Fatal("expected error for canceled context")
	}
}
