package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
)

func requireSQLite(t testing.TB) {
	t.Helper()
	if !sqliteEnabled {
		t.Skip("requires SQLite build")
	}
}

func TestUpgradeLegacyThenVersionOne(t *testing.T) {
	requireSQLite(t)
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("AppData", dir)
	t.Setenv("PLANFI_DB", "")
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, "budget", "budget.sqlite")
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	legacy := `CREATE TABLE plan(id TEXT PRIMARY KEY, revision TEXT NOT NULL, payload TEXT NOT NULL);
	CREATE TABLE history_start(singleton INTEGER PRIMARY KEY CHECK(singleton=1), since_ms INTEGER NOT NULL);
	CREATE TABLE plan_history(seq INTEGER PRIMARY KEY, at_ms INTEGER NOT NULL, actor TEXT NOT NULL DEFAULT 'unattributed', id TEXT NOT NULL, old_payload TEXT, new_payload TEXT);
	INSERT INTO history_start VALUES(1,123);
	INSERT INTO plan VALUES('@cash','revision-a','{"cash_cents":100,"as_of":"2024-01-01"}');
	INSERT INTO plan_history VALUES(17,567,'local','@cash',NULL,'{"cash_cents":100,"as_of":"2024-01-01"}');`
	for _, op := range []struct{ name, id, old, new string }{{"INSERT", "NEW.id", "NULL", "NEW.payload"}, {"UPDATE", "NEW.id", "OLD.payload", "NEW.payload"}, {"DELETE", "OLD.id", "OLD.payload", "NULL"}} {
		legacy += fmt.Sprintf("CREATE TRIGGER history_%s AFTER %s ON plan BEGIN INSERT INTO plan_history(at_ms,id,old_payload,new_payload) VALUES(1,%s,%s,%s); END;", op.name, op.name, op.id, op.old, op.new)
	}
	if _, err = db.Exec(legacy); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if resolved, err := Path(""); err != nil || resolved != path {
		t.Fatal(resolved, err, runtime.GOOS)
	}
	db, err = Open(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	var revision, who string
	var seq, since, rows int
	if err = db.QueryRow("SELECT revision,seq,actor,since_ms,(SELECT count(*) FROM plan_history) FROM plan,plan_history,history_start").Scan(&revision, &seq, &who, &since, &rows); err != nil || revision != "revision-a" || seq != 17 || who != "local" || since != 123 || rows != 1 {
		t.Fatal(revision, seq, who, since, rows, err)
	}
	// Simulate a database created by the first migration, then reopen it.
	if _, err = db.Exec("DROP TABLE close_policy_revision; DROP TABLE close_policy; DROP TABLE standing_auth_usage_revision; DROP TABLE standing_auth_usage; DROP TABLE standing_authorization_revision; DROP TABLE standing_authorization; DROP TABLE extraction_intake_revision; DROP TABLE extraction_intake; DROP TABLE evidence_ref_revision; DROP TABLE evidence_ref; DROP TABLE private_business_k1_revision; DROP TABLE private_business_k1; DROP TABLE tax_year_position_revision; DROP TABLE tax_year_position; DROP TABLE baseline_plan_revision; DROP TABLE baseline_plan; DROP TABLE household_life_event_revision; DROP TABLE household_life_event; DROP TABLE household_goal_revision; DROP TABLE household_goal; DROP TABLE source_record_revision; DROP TABLE source_record; DROP TABLE sync_coverage_revision; DROP TABLE sync_coverage; DROP TABLE data_source_revision; DROP TABLE data_source; DROP TABLE monthly_close_revision; DROP TABLE monthly_close; DROP TABLE exception_state_revision; DROP TABLE exception_state; DROP TABLE decision_record_revision; DROP TABLE decision_record; DROP TABLE change_proposal_revision; DROP TABLE change_proposal; DROP TABLE household_mandate_revision; DROP TABLE household_mandate; DROP TABLE insurance_policy_revision; DROP TABLE insurance_policy; DROP TABLE other_asset_revision; DROP TABLE other_asset; DROP TABLE advisor_contact_revision; DROP TABLE advisor_contact; DROP TABLE document_ref_revision; DROP TABLE document_ref; DROP TABLE ownership_edge_revision; DROP TABLE ownership_edge; DROP TABLE estate_instrument_revision; DROP TABLE estate_instrument; DROP TABLE household_entity_revision; DROP TABLE household_entity; DROP TABLE household_currency_revision; DROP TABLE hsa_receipt_revision; DROP TABLE real_estate_property_revision; DROP TABLE equity_grant_revision; DROP TABLE scenario_revision; DROP TABLE quote_observation; DROP TABLE hsa_receipt; DROP TABLE real_estate_property; DROP TABLE equity_grant; DROP TABLE household_currency_record; DROP TABLE investment_flow; DROP TABLE investment_valuation; DROP TABLE investment_account; DROP TABLE brokerage_statement; DROP TABLE account_transfer; DROP TABLE household_review; DROP TABLE review_dataset; DROP TABLE reference_data; ALTER TABLE quote DROP COLUMN as_of; ALTER TABLE quote DROP COLUMN source; ALTER TABLE scenario DROP COLUMN archived_at; ALTER TABLE scenario DROP COLUMN budget_cash_source; PRAGMA user_version=1"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != Version {
		t.Fatal(version, err)
	}
	if _, err = db.Exec("SELECT budget_cash_source FROM scenario"); err != nil {
		t.Fatal(err)
	}
}

func TestRefuseForeignAndFutureDatabase(t *testing.T) {
	requireSQLite(t)
	for _, stmt := range []string{"CREATE TABLE unrelated(id)", fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=99", applicationID), "PRAGMA application_id=12345"} {
		path := filepath.Join(t.TempDir(), "other.sqlite")
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
		if opened, err := Open(context.Background(), path); err == nil {
			opened.Close()
			t.Fatal("accepted", stmt)
		}
		var name string
		if err = db.QueryRow("SELECT name FROM sqlite_schema WHERE name='scenario'").Scan(&name); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("modified foreign db", err)
		}
		db.Close()
	}
}

func TestArchiveColumnUpgradesExistingV5Scenario(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "existing.sqlite")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO scenario(id,name,revision,budget_cash_source) VALUES('default','Saved',4,'opening');
 INSERT INTO scenario_assumption(scenario_id,field,value) VALUES('default','years','10');
 DROP TABLE close_policy_revision; DROP TABLE close_policy; DROP TABLE standing_auth_usage_revision; DROP TABLE standing_auth_usage; DROP TABLE standing_authorization_revision; DROP TABLE standing_authorization; DROP TABLE extraction_intake_revision; DROP TABLE extraction_intake; DROP TABLE evidence_ref_revision; DROP TABLE evidence_ref; DROP TABLE private_business_k1_revision; DROP TABLE private_business_k1; DROP TABLE tax_year_position_revision; DROP TABLE tax_year_position; DROP TABLE baseline_plan_revision; DROP TABLE baseline_plan; DROP TABLE household_life_event_revision; DROP TABLE household_life_event; DROP TABLE household_goal_revision; DROP TABLE household_goal; DROP TABLE source_record_revision; DROP TABLE source_record; DROP TABLE sync_coverage_revision; DROP TABLE sync_coverage; DROP TABLE data_source_revision; DROP TABLE data_source; DROP TABLE monthly_close_revision; DROP TABLE monthly_close; DROP TABLE exception_state_revision; DROP TABLE exception_state; DROP TABLE decision_record_revision; DROP TABLE decision_record; DROP TABLE change_proposal_revision; DROP TABLE change_proposal; DROP TABLE household_mandate_revision; DROP TABLE household_mandate; DROP TABLE insurance_policy_revision; DROP TABLE insurance_policy; DROP TABLE other_asset_revision; DROP TABLE other_asset; DROP TABLE advisor_contact_revision; DROP TABLE advisor_contact; DROP TABLE document_ref_revision; DROP TABLE document_ref; DROP TABLE ownership_edge_revision; DROP TABLE ownership_edge; DROP TABLE estate_instrument_revision; DROP TABLE estate_instrument; DROP TABLE household_entity_revision; DROP TABLE household_entity; DROP TABLE household_currency_revision; DROP TABLE hsa_receipt_revision; DROP TABLE real_estate_property_revision; DROP TABLE equity_grant_revision; DROP TABLE scenario_revision; DROP TABLE quote_observation; DROP TABLE hsa_receipt; DROP TABLE real_estate_property; DROP TABLE equity_grant; DROP TABLE household_currency_record; DROP TABLE investment_flow; DROP TABLE investment_valuation; DROP TABLE investment_account; ALTER TABLE scenario DROP COLUMN archived_at; PRAGMA user_version=5;`)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	// Read-only inspection of old files must work without upgrading them.
	err = InspectRecords(ctx, path, func(r Reader, v int) error {
		if v != 5 {
			t.Fatalf("expected v5, got %d", v)
		}
		rows, err := ScenarioHeaders(r, false)
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].Revision != 4 || rows[0].ArchivedAt != nil {
			t.Fatalf("old list %+v", rows)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	err = store.View(ctx, func(r Reader) error {
		s, err := Read(r, "default")
		if err == nil && (s.Revision != 4 || s.CashSource != "opening" || string(s.Input) != `{"years":10}`) {
			t.Fatalf("upgraded input %+v", s)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestInventoryUpgradeKeepsV6RecordsAndHistory(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "existing.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if _, err := db.Exec(migrations[i]); err != nil {
			t.Fatal(err)
		}
	}
	_, err = db.Exec(fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=6", applicationID))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO scenario(id,name,revision,archived_at) VALUES('old','Example',7,'2025-12-31');
		INSERT INTO plan VALUES('@cash','original','{"cash_cents":8899,"as_of":"2025-12-31"}')`)
	if err != nil {
		t.Fatal(err)
	}
	var cursor int
	if err = db.QueryRow("SELECT max(seq) FROM plan_history").Scan(&cursor); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if receipt, err := Verify(ctx, path); err != nil || receipt.SchemaVersion != 6 {
		t.Fatal(receipt, err)
	}
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var rev, cashValue string
	var latest, scenRev, count int
	if err = db.QueryRow("SELECT revision,payload,(SELECT max(seq) FROM plan_history),(SELECT revision FROM scenario WHERE archived_at='2025-12-31'),(SELECT COUNT(*) FROM investment_account) FROM plan").Scan(&rev, &cashValue, &latest, &scenRev, &count); err != nil {
		t.Fatal(err)
	}
	if rev != "original" || cashValue != `{"cash_cents":8899,"as_of":"2025-12-31"}` || latest != cursor || scenRev != 7 || count != 0 {
		t.Fatal(rev, cashValue, latest, scenRev, count)
	}
}

func TestPortfolioValuationUpgradeRetainsLatestV7Revision(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "legacy7.sqlite")
	db, e := sql.Open("sqlite", path)
	if e != nil {
		t.Fatal(e)
	}
	for _, m := range migrations[:7] {
		if _, e = db.Exec(m); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = db.Exec(fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=7", applicationID)); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(`INSERT INTO investment_account VALUES('birch',3,'{"id":"birch"}')`); e != nil {
		t.Fatal(e)
	}
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	db, e = Open(ctx, path)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	var revision int
	var raw string
	if e = db.QueryRow(`SELECT revision,account_json FROM investment_valuation WHERE account_id='birch' AND revision_key='00000000000000000003'`).Scan(&revision, &raw); e != nil || revision != 3 || raw != `{"id":"birch"}` {
		t.Fatal(revision, raw, e)
	}
}

func TestCurrencyUpgradeKeepsV8InvestmentAndBudget(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "old.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, migration := range migrations[:8] {
		if _, err = db.Exec(migration); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec(fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=8;", applicationID)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO investment_account VALUES('kept',1,'{"source":"old"}'); INSERT INTO investment_valuation VALUES('kept','00000000000000000001',1,'{"source":"old"}'); INSERT INTO plan VALUES('@balance','kept-revision','{"as_of":"2026-01-01","cash_cents":12500}');`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var source, revision string
	var count int
	if err = db.QueryRow(`SELECT account_json,(SELECT revision FROM plan WHERE id='@balance'),(SELECT count(*) FROM household_currency_record) FROM investment_valuation WHERE account_id='kept'`).Scan(&source, &revision, &count); err != nil || source != `{"source":"old"}` || revision != "kept-revision" || count != 0 {
		t.Fatal(source, revision, count, err)
	}
}

func TestEquityGrantUpgradeKeepsV9Records(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "v9.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, migration := range migrations[:9] {
		if _, err = db.Exec(migration); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec(fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=9;", applicationID)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`
		INSERT INTO plan VALUES('@balance','v9-rev','{"as_of":"2026-01-01","cash_cents":54321}');
		INSERT INTO scenario(id,name,revision,budget_cash_source) VALUES('base','Base Plan',2,'opening');
		INSERT INTO investment_account VALUES('acct-1',1,'{"id":"acct-1"}');
		INSERT INTO household_currency_record VALUES('setting','reporting','{"currency":"USD"}');
	`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	// Read-only InspectRecords on a v9 database must not mutate or upgrade it.
	if err = InspectRecords(ctx, path, func(r Reader, v int) error {
		if v != 9 {
			t.Fatalf("expected v9 during read-only inspection, got %d", v)
		}
		rows, err := ScenarioHeaders(r, false)
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].ID != "base" || rows[0].Revision != 2 {
			t.Fatalf("unexpected v9 scenarios: %+v", rows)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if receipt, err := Verify(ctx, path); err != nil || receipt.SchemaVersion != 9 {
		t.Fatalf("expected unmutated v9 after InspectRecords, got %+v (%v)", receipt, err)
	}

	// Opening upgrades transparently to the latest schema version preserving all existing records.
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != Version {
		t.Fatalf("expected user_version=%d, got %d (%v)", Version, version, err)
	}
	var planRev, scenName, acctJSON, curDoc string
	var grantCount int
	if err = db.QueryRow(`
		SELECT
			(SELECT revision FROM plan WHERE id='@balance'),
			(SELECT name FROM scenario WHERE id='base'),
			(SELECT account_json FROM investment_account WHERE id='acct-1'),
			(SELECT document FROM household_currency_record WHERE kind='setting' AND id='reporting'),
			(SELECT count(*) FROM equity_grant)
	`).Scan(&planRev, &scenName, &acctJSON, &curDoc, &grantCount); err != nil {
		t.Fatal(err)
	}
	if planRev != "v9-rev" || scenName != "Base Plan" || acctJSON != `{"id":"acct-1"}` || curDoc != `{"currency":"USD"}` || grantCount != 0 {
		t.Fatalf("preserved records mismatch: plan=%q scen=%q acct=%q cur=%q grants=%d", planRev, scenName, acctJSON, curDoc, grantCount)
	}

	// Verify STRICT and CHECK constraints on equity_grant.
	if _, err = db.Exec(`INSERT INTO equity_grant(id, revision, grant_json) VALUES('g1', 0, '{}')`); err == nil {
		t.Fatal("expected CHECK (revision > 0) violation")
	}
	if _, err = db.Exec(`INSERT INTO equity_grant(id, revision, grant_json) VALUES('g1', 1, 'not-json')`); err == nil {
		t.Fatal("expected CHECK (json_valid(grant_json)) violation")
	}
	if _, err = db.Exec(`INSERT INTO equity_grant(id, revision, grant_json) VALUES('g1', 'not-int', '{}')`); err == nil {
		t.Fatal("expected STRICT type violation for revision")
	}
	if _, err = db.Exec(`INSERT INTO equity_grant(id, revision, grant_json) VALUES('g1', 1, '{"id":"g1"}')`); err != nil {
		t.Fatalf("expected valid equity_grant insert to succeed: %v", err)
	}
}

func TestRealEstatePropertyUpgradeKeepsV10Records(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "v10.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, migration := range migrations[:10] {
		if _, err = db.Exec(migration); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec(fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=10;", applicationID)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`
		INSERT INTO plan VALUES('@balance','v10-rev','{"as_of":"2026-01-01","cash_cents":54321}');
		INSERT INTO scenario(id,name,revision,budget_cash_source) VALUES('base','Base Plan',2,'opening');
		INSERT INTO investment_account VALUES('acct-1',1,'{"id":"acct-1"}');
		INSERT INTO household_currency_record VALUES('setting','reporting','{"currency":"USD"}');
		INSERT INTO equity_grant VALUES('rsu-1',2,'{"id":"rsu-1","kind":"rsu"}');
	`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	// Read-only InspectRecords on a v10 database must not mutate or upgrade it.
	if err = InspectRecords(ctx, path, func(r Reader, v int) error {
		if v != 10 {
			t.Fatalf("expected v10 during read-only inspection, got %d", v)
		}
		rows, err := ScenarioHeaders(r, false)
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].ID != "base" || rows[0].Revision != 2 {
			t.Fatalf("unexpected v10 scenarios: %+v", rows)
		}
		grantRow, err := r.Get(K("equitygrant", "rsu-1"))
		if err != nil || len(grantRow) == 0 {
			return fmt.Errorf("expected preserved equity_grant during v10 inspection: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if receipt, err := Verify(ctx, path); err != nil || receipt.SchemaVersion != 10 || receipt.Records["equity_grant"] != 1 {
		t.Fatalf("expected unmutated v10 after InspectRecords, got %+v (%v)", receipt, err)
	}

	// Opening upgrades transparently to v11 preserving all existing records including equity_grant.
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != Version {
		t.Fatalf("expected user_version=%d, got %d (%v)", Version, version, err)
	}
	var planRev, scenName, acctJSON, curDoc, grantJSON string
	var grantRev, propCount int
	if err = db.QueryRow(`
		SELECT
			(SELECT revision FROM plan WHERE id='@balance'),
			(SELECT name FROM scenario WHERE id='base'),
			(SELECT account_json FROM investment_account WHERE id='acct-1'),
			(SELECT document FROM household_currency_record WHERE kind='setting' AND id='reporting'),
			(SELECT revision FROM equity_grant WHERE id='rsu-1'),
			(SELECT grant_json FROM equity_grant WHERE id='rsu-1'),
			(SELECT count(*) FROM real_estate_property)
	`).Scan(&planRev, &scenName, &acctJSON, &curDoc, &grantRev, &grantJSON, &propCount); err != nil {
		t.Fatal(err)
	}
	if planRev != "v10-rev" || scenName != "Base Plan" || acctJSON != `{"id":"acct-1"}` || curDoc != `{"currency":"USD"}` || grantRev != 2 || grantJSON != `{"id":"rsu-1","kind":"rsu"}` || propCount != 0 {
		t.Fatalf("preserved records mismatch: plan=%q scen=%q acct=%q cur=%q grant=(%d,%q) props=%d", planRev, scenName, acctJSON, curDoc, grantRev, grantJSON, propCount)
	}

	// Verify STRICT and CHECK constraints on real_estate_property.
	if _, err = db.Exec(`INSERT INTO real_estate_property(id, revision, property_json) VALUES('p1', 0, '{}')`); err == nil {
		t.Fatal("expected CHECK (revision > 0) violation")
	}
	if _, err = db.Exec(`INSERT INTO real_estate_property(id, revision, property_json) VALUES('p1', 1, 'not-json')`); err == nil {
		t.Fatal("expected CHECK (json_valid(property_json)) violation")
	}
	if _, err = db.Exec(`INSERT INTO real_estate_property(id, revision, property_json) VALUES('p1', 'not-int', '{}')`); err == nil {
		t.Fatal("expected STRICT type violation for revision")
	}
	if _, err = db.Exec(`INSERT INTO real_estate_property(id, revision, property_json) VALUES('p1', 1, '{"id":"p1"}')`); err != nil {
		t.Fatalf("expected valid real_estate_property insert to succeed: %v", err)
	}
}

func TestUpgradeV11ToV12PreservesRecordsAndValidatesHSAReceiptTable(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "v11.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, migration := range migrations[:11] {
		if _, err = db.Exec(migration); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec(fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=11;", applicationID)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`
		INSERT INTO plan VALUES('@balance','v11-rev','{"as_of":"2026-01-01","cash_cents":54321}');
		INSERT INTO scenario(id,name,revision,budget_cash_source) VALUES('base','Base Plan',2,'opening');
		INSERT INTO investment_account VALUES('hsa-1',1,'{"id":"hsa-1","kind":"hsa","openedOn":"2020-01-01"}');
		INSERT INTO household_currency_record VALUES('setting','reporting','{"currency":"USD"}');
		INSERT INTO equity_grant VALUES('rsu-1',2,'{"id":"rsu-1","kind":"rsu"}');
		INSERT INTO real_estate_property VALUES('home-1',3,'{"id":"home-1","kind":"primary_residence"}');
	`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	// Read-only InspectRecords on a v11 database must not mutate or upgrade it.
	if err = InspectRecords(ctx, path, func(r Reader, v int) error {
		if v != 11 {
			t.Fatalf("expected v11 during read-only inspection, got %d", v)
		}
		propRow, err := r.Get(K("realestate", "home-1"))
		if err != nil || len(propRow) == 0 {
			return fmt.Errorf("expected preserved real_estate_property during v11 inspection: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if receipt, err := Verify(ctx, path); err != nil || receipt.SchemaVersion != 11 || receipt.Records["real_estate_property"] != 1 {
		t.Fatalf("expected unmutated v11 after InspectRecords, got %+v (%v)", receipt, err)
	}

	// Opening upgrades transparently to v12 preserving all existing records including real_estate_property.
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != Version {
		t.Fatalf("expected user_version=%d, got %d (%v)", Version, version, err)
	}
	var planRev, scenName, acctJSON, curDoc, grantJSON, propJSON string
	var grantRev, propRev, receiptCount int
	if err = db.QueryRow(`
		SELECT
			(SELECT revision FROM plan WHERE id='@balance'),
			(SELECT name FROM scenario WHERE id='base'),
			(SELECT account_json FROM investment_account WHERE id='hsa-1'),
			(SELECT document FROM household_currency_record WHERE kind='setting' AND id='reporting'),
			(SELECT revision FROM equity_grant WHERE id='rsu-1'),
			(SELECT grant_json FROM equity_grant WHERE id='rsu-1'),
			(SELECT revision FROM real_estate_property WHERE id='home-1'),
			(SELECT property_json FROM real_estate_property WHERE id='home-1'),
			(SELECT count(*) FROM hsa_receipt)
	`).Scan(&planRev, &scenName, &acctJSON, &curDoc, &grantRev, &grantJSON, &propRev, &propJSON, &receiptCount); err != nil {
		t.Fatal(err)
	}
	if planRev != "v11-rev" || scenName != "Base Plan" || acctJSON != `{"id":"hsa-1","kind":"hsa","openedOn":"2020-01-01"}` ||
		curDoc != `{"currency":"USD"}` || grantRev != 2 || grantJSON != `{"id":"rsu-1","kind":"rsu"}` ||
		propRev != 3 || propJSON != `{"id":"home-1","kind":"primary_residence"}` || receiptCount != 0 {
		t.Fatalf("preserved records mismatch: plan=%q scen=%q acct=%q cur=%q grant=(%d,%q) prop=(%d,%q) receipts=%d",
			planRev, scenName, acctJSON, curDoc, grantRev, grantJSON, propRev, propJSON, receiptCount)
	}

	// Verify STRICT and CHECK constraints on hsa_receipt.
	if _, err = db.Exec(`INSERT INTO hsa_receipt(id, revision, receipt_json) VALUES('r1', 0, '{}')`); err == nil {
		t.Fatal("expected CHECK (revision > 0) violation")
	}
	if _, err = db.Exec(`INSERT INTO hsa_receipt(id, revision, receipt_json) VALUES('r1', 1, 'not-json')`); err == nil {
		t.Fatal("expected CHECK (json_valid(receipt_json)) violation")
	}
	if _, err = db.Exec(`INSERT INTO hsa_receipt(id, revision, receipt_json) VALUES('r1', 'not-int', '{}')`); err == nil {
		t.Fatal("expected STRICT type violation for revision")
	}
	if _, err = db.Exec(`INSERT INTO hsa_receipt(id, revision, receipt_json) VALUES('r1', 1, '{"id":"r1"}')`); err != nil {
		t.Fatalf("expected valid hsa_receipt insert to succeed: %v", err)
	}
}

func TestUpgradeV12ToV13BackfillsAndValidatesRevisionTables(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "v12.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, migration := range migrations[:12] {
		if _, err = db.Exec(migration); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec(fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=12;", applicationID)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`
		INSERT INTO plan VALUES('@balance','v12-rev','{"as_of":"2026-01-01","cash_cents":54321}');
		INSERT INTO quote(symbol,price_usd,as_of,source) VALUES('SYNTH-US',294.75,'2026-01-31T20:00:00Z','synthetic');
		INSERT INTO quote(symbol,price_usd,as_of,source) VALUES('LEGACY',80.0,NULL,'legacy');
		INSERT INTO scenario(id,name,revision,budget_cash_source,archived_at) VALUES('base','Base & Plan',3,'2026-01',NULL);
		INSERT INTO scenario_assumption(scenario_id,field,value) VALUES('base','years','30');
		INSERT INTO scenario_assumption(scenario_id,field,value) VALUES('base','age','40');
		INSERT INTO scenario_account(scenario_id,kind,assumptions) VALUES('base','cash','{"initialValue":5000.00}');
		INSERT INTO scenario_account(scenario_id,kind,assumptions) VALUES('base','stocks','{"initialValue":25000.00}');
		INSERT INTO scenario(id,name,revision,budget_cash_source,archived_at) VALUES('empty-arch','Archived Empty',5,NULL,'2025-12-31T00:00:00Z');
		INSERT INTO equity_grant VALUES('rsu-1',2,'{"id":"rsu-1","kind":"rsu","grantDate":"2025-02-15"}');
		INSERT INTO equity_grant VALUES('rsu-nodate',1,'{"id":"rsu-nodate","kind":"rsu"}');
		INSERT INTO real_estate_property VALUES('home-1',4,'{"id":"home-1","kind":"primary_residence","purchaseDate":"2019-06-01"}');
		INSERT INTO real_estate_property VALUES('home-nodate',1,'{"id":"home-nodate","kind":"rental"}');
		INSERT INTO hsa_receipt VALUES('rx-1',2,'{"id":"rx-1","serviceDate":"2024-05-10","amount":{"currency":"USD","amount":"512.37"}}');
		INSERT INTO hsa_receipt VALUES('rx-nodate',1,'{"id":"rx-nodate"}');
		INSERT INTO household_currency_record VALUES('settings','reporting','{"currency":"USD"}');
		INSERT INTO household_currency_record VALUES('rate','2026-01-31/EUR/USD/src','{"date":"2026-01-31","rate":"1.0845"}');
		INSERT INTO household_currency_record VALUES('posting','p-1','{"date":"2026-02-14","amount":"12.34"}');
		INSERT INTO household_currency_record VALUES('target','2026-03/groceries','{"month":"2026-03","category":"groceries"}');
		INSERT INTO household_currency_record VALUES('account','eur-checking','{"date":"2026-01-05","currency":"EUR"}');
	`); err != nil {
		t.Fatal(err)
	}
	var historySeqBefore int64
	if err = db.QueryRow("SELECT max(seq) FROM plan_history").Scan(&historySeqBefore); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	// Read-only inspection on v12 must not mutate or upgrade it.
	if receipt, err := Verify(ctx, path); err != nil || receipt.SchemaVersion != 12 {
		t.Fatalf("expected unmutated v12 before Open, got %+v (%v)", receipt, err)
	}

	// Open upgrades transparently v12 -> v13 and deterministically backfills all 6 revision tables.
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != Version {
		t.Fatalf("expected user_version=%d, got %d (%v)", Version, version, err)
	}
	var historySeqAfter int64
	if err = db.QueryRow("SELECT max(seq) FROM plan_history").Scan(&historySeqAfter); err != nil || historySeqAfter != historySeqBefore {
		t.Fatalf("plan_history mutated during v12->v13 upgrade: before=%d after=%d err=%v", historySeqBefore, historySeqAfter, err)
	}

	// Verify seeded effectiveAt, recordedAt, revision, and revision_key across all 6 tables.
	type revCheck struct {
		query       string
		wantKey     string
		wantRev     int64
		wantEff     string
		wantPayload string
	}
	checks := []revCheck{
		{
			query:   `SELECT revision_key, revision, envelope_json FROM quote_observation WHERE symbol='SYNTH-US'`,
			wantKey: "00000000000000000001", wantRev: 1, wantEff: "2026-01-31",
		},
		{
			query:   `SELECT revision_key, revision, envelope_json FROM quote_observation WHERE symbol='LEGACY'`,
			wantKey: "00000000000000000001", wantRev: 1, wantEff: "1970-01-01",
		},
		{
			query:       `SELECT revision_key, revision, envelope_json FROM scenario_revision WHERE scenario_id='base'`,
			wantKey:     "00000000000000000003",
			wantRev:     3,
			wantEff:     "1970-01-01",
			wantPayload: `{"name":"Base & Plan","budget_cash_source":"2026-01","archived_at":null,"input":{"age":40,"cash":{"initialValue":5000.00},"stocks":{"initialValue":25000.00},"years":30}}`,
		},
		{
			query:       `SELECT revision_key, revision, envelope_json FROM scenario_revision WHERE scenario_id='empty-arch'`,
			wantKey:     "00000000000000000005",
			wantRev:     5,
			wantEff:     "1970-01-01",
			wantPayload: `{"name":"Archived Empty","budget_cash_source":null,"archived_at":"2025-12-31T00:00:00Z","input":{}}`,
		},
		{
			query:   `SELECT revision_key, revision, envelope_json FROM equity_grant_revision WHERE grant_id='rsu-1'`,
			wantKey: "00000000000000000002", wantRev: 2, wantEff: "2025-02-15",
		},
		{
			query:   `SELECT revision_key, revision, envelope_json FROM equity_grant_revision WHERE grant_id='rsu-nodate'`,
			wantKey: "00000000000000000001", wantRev: 1, wantEff: "1970-01-01",
		},
		{
			query:   `SELECT revision_key, revision, envelope_json FROM real_estate_property_revision WHERE property_id='home-1'`,
			wantKey: "00000000000000000004", wantRev: 4, wantEff: "2019-06-01",
		},
		{
			query:   `SELECT revision_key, revision, envelope_json FROM real_estate_property_revision WHERE property_id='home-nodate'`,
			wantKey: "00000000000000000001", wantRev: 1, wantEff: "1970-01-01",
		},
		{
			query:   `SELECT revision_key, revision, envelope_json FROM hsa_receipt_revision WHERE receipt_id='rx-1'`,
			wantKey: "00000000000000000002", wantRev: 2, wantEff: "2024-05-10",
		},
		{
			query:   `SELECT revision_key, revision, envelope_json FROM hsa_receipt_revision WHERE receipt_id='rx-nodate'`,
			wantKey: "00000000000000000001", wantRev: 1, wantEff: "1970-01-01",
		},
		{
			query:   `SELECT revision_key, revision, envelope_json FROM household_currency_revision WHERE kind='settings' AND record_id='reporting'`,
			wantKey: "00000000000000000001", wantRev: 1, wantEff: "1970-01-01",
		},
		{
			query:   `SELECT revision_key, revision, envelope_json FROM household_currency_revision WHERE kind='rate' AND record_id='2026-01-31/EUR/USD/src'`,
			wantKey: "00000000000000000001", wantRev: 1, wantEff: "2026-01-31",
		},
		{
			query:   `SELECT revision_key, revision, envelope_json FROM household_currency_revision WHERE kind='posting' AND record_id='p-1'`,
			wantKey: "00000000000000000001", wantRev: 1, wantEff: "2026-02-14",
		},
		{
			query:   `SELECT revision_key, revision, envelope_json FROM household_currency_revision WHERE kind='target' AND record_id='2026-03/groceries'`,
			wantKey: "00000000000000000001", wantRev: 1, wantEff: "2026-03-01",
		},
		{
			query:   `SELECT revision_key, revision, envelope_json FROM household_currency_revision WHERE kind='account' AND record_id='eur-checking'`,
			wantKey: "00000000000000000001", wantRev: 1, wantEff: "1970-01-01",
		},
	}
	for _, tc := range checks {
		var key, envRaw string
		var rev int64
		if err := db.QueryRow(tc.query).Scan(&key, &rev, &envRaw); err != nil {
			t.Fatalf("query %s: %v", tc.query, err)
		}
		if key != tc.wantKey || rev != tc.wantRev {
			t.Fatalf("query %s: got (%q, %d), want (%q, %d)", tc.query, key, rev, tc.wantKey, tc.wantRev)
		}
		env, err := DecodeVersioned[json.RawMessage]([]byte(envRaw), 1, nil)
		if err != nil {
			t.Fatalf("DecodeVersioned(%s): %v (raw=%s)", tc.query, err, envRaw)
		}
		if env.SchemaVersion != 1 || env.Status != EnvelopeStatusActive || env.RecordedAt != BackfillRecordedAt || env.EffectiveAt != tc.wantEff || env.Revision != strconv.FormatInt(tc.wantRev, 10) {
			t.Fatalf("unexpected envelope for %s: %+v", tc.query, env)
		}
		if tc.wantPayload != "" && string(env.Payload) != tc.wantPayload {
			t.Fatalf("payload mismatch for %s:\ngot:  %s\nwant: %s", tc.query, string(env.Payload), tc.wantPayload)
		}
	}

	// Verify post-upgrade storage.Verify succeeds with 0 issues and exact 51-collection counts.
	receipt, err := Verify(ctx, path)
	if err != nil {
		t.Fatalf("post-upgrade Verify: %v", err)
	}
	if receipt.SchemaVersion != Version || len(receipt.Records) != 77 {
		t.Fatalf("post-upgrade Verify = (v%d, %d cols), want (v%d, 77 cols)", receipt.SchemaVersion, len(receipt.Records), Version)
	}
	for col, want := range map[string]int64{
		"quote_observation":             2,
		"scenario_revision":             2,
		"equity_grant_revision":         2,
		"real_estate_property_revision": 2,
		"hsa_receipt_revision":          2,
		"household_currency_revision":   5,
	} {
		if receipt.Records[col] != want {
			t.Fatalf("records[%q] = %d, want %d", col, receipt.Records[col], want)
		}
	}

	// Verify STRICT, CHECK (revision > 0), CHECK (json_valid(envelope_json)), and no ON DELETE CASCADE on all 6 tables.
	singleKeyTables := []struct {
		table   string
		keyCol  string
		parent  string
		delCond string
		revCond string
	}{
		{"quote_observation", "symbol", "quote", "symbol='LEGACY'", "symbol='LEGACY'"},
		{"scenario_revision", "scenario_id", "scenario", "id='empty-arch'", "scenario_id='empty-arch'"},
		{"equity_grant_revision", "grant_id", "equity_grant", "id='rsu-nodate'", "grant_id='rsu-nodate'"},
		{"real_estate_property_revision", "property_id", "real_estate_property", "id='home-nodate'", "property_id='home-nodate'"},
		{"hsa_receipt_revision", "receipt_id", "hsa_receipt", "id='rx-nodate'", "receipt_id='rx-nodate'"},
	}
	for _, tbl := range singleKeyTables {
		if _, err := db.Exec(fmt.Sprintf(`INSERT INTO %s(%s, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000000', 0, '{}')`, tbl.table, tbl.keyCol)); err == nil {
			t.Fatalf("%s accepted revision=0", tbl.table)
		}
		if _, err := db.Exec(fmt.Sprintf(`INSERT INTO %s(%s, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 1, 'not-json')`, tbl.table, tbl.keyCol)); err == nil {
			t.Fatalf("%s accepted invalid JSON", tbl.table)
		}
		if _, err := db.Exec(fmt.Sprintf(`INSERT INTO %s(%s, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 'bad-int', '{}')`, tbl.table, tbl.keyCol)); err == nil {
			t.Fatalf("%s violated STRICT integer check", tbl.table)
		}
		// Deleting from parent *_current must NOT cascade-delete *_revision rows.
		if _, err := db.Exec(fmt.Sprintf(`DELETE FROM %s WHERE %s`, tbl.parent, tbl.delCond)); err != nil {
			t.Fatalf("delete parent %s: %v", tbl.parent, err)
		}
		var remaining int
		if err := db.QueryRow(fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s`, tbl.table, tbl.revCond)).Scan(&remaining); err != nil || remaining != 1 {
			t.Fatalf("deleting %s cascaded to %s (remaining=%d, err=%v)", tbl.parent, tbl.table, remaining, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO household_currency_revision(kind, record_id, revision_key, revision, envelope_json) VALUES('rate', 'bad', '00000000000000000000', 0, '{}')`); err == nil {
		t.Fatal("household_currency_revision accepted revision=0")
	}
	if _, err := db.Exec(`INSERT INTO household_currency_revision(kind, record_id, revision_key, revision, envelope_json) VALUES('rate', 'bad', '00000000000000000001', 1, 'not-json')`); err == nil {
		t.Fatal("household_currency_revision accepted invalid JSON")
	}
	if _, err := db.Exec(`INSERT INTO household_currency_revision(kind, record_id, revision_key, revision, envelope_json) VALUES('rate', 'bad', '00000000000000000001', 'bad-int', '{}')`); err == nil {
		t.Fatal("household_currency_revision violated STRICT integer check")
	}
	if _, err := db.Exec(`DELETE FROM household_currency_record WHERE kind='account' AND id='eur-checking'`); err != nil {
		t.Fatal(err)
	}
	var curRemaining int
	if err := db.QueryRow(`SELECT count(*) FROM household_currency_revision WHERE kind='account' AND record_id='eur-checking'`).Scan(&curRemaining); err != nil || curRemaining != 1 {
		t.Fatalf("deleting household_currency_record cascaded to household_currency_revision (remaining=%d, err=%v)", curRemaining, err)
	}
}

func TestOpenPrimaryDBPermissions(t *testing.T) {
	ctx := t.Context()

	t.Run("new primary db enforces 0600 on unix", func(t *testing.T) {
		requireSQLite(t)
		path := filepath.Join(t.TempDir(), "fresh.sqlite")
		db, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
			t.Fatalf("new primary db mode = %04o, want 0600", info.Mode().Perm())
		}
	})

	t.Run("protectPrivateFile tightens permissive file on unix", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix permission bits do not apply on Windows")
		}
		path := filepath.Join(t.TempDir(), "permissive.sqlite")
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0644)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if err := file.Chmod(0644); err != nil {
			t.Fatal(err)
		}
		if err := protectPrivateFile(file, "database"); err != nil {
			t.Fatalf("protectPrivateFile failed: %v", err)
		}
		info, err := file.Stat()
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("tightened file mode = %04o, want 0600", info.Mode().Perm())
		}
	})

	t.Run("cleanup newly created db on protect error", func(t *testing.T) {
		requireSQLite(t)
		orig := protectDBFile
		t.Cleanup(func() { protectDBFile = orig })
		protectDBFile = func(_ *os.File, label string) error {
			return fmt.Errorf("%s destination does not enforce private file permissions", label)
		}
		path := filepath.Join(t.TempDir(), "unprotected.sqlite")
		db, err := Open(ctx, path)
		if err == nil {
			db.Close()
			t.Fatal("expected error when protectPrivateFile fails")
		}
		if !strings.Contains(err.Error(), "database") {
			t.Fatalf("expected descriptive database label in error, got: %v", err)
		}
		if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected newly created unprotected db to be removed, stat err = %v", statErr)
		}
	})

	t.Run("cleanup newly created db on migration error", func(t *testing.T) {
		requireSQLite(t)
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		path := filepath.Join(t.TempDir(), "canceled.sqlite")
		db, err := Open(canceled, path)
		if err == nil {
			db.Close()
			t.Fatal("expected error on canceled context")
		}
		if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected half-initialized db to be removed, stat err = %v", statErr)
		}
	})

	t.Run("pre-existing 0644 legacy db opens and upgrades cleanly", func(t *testing.T) {
		requireSQLite(t)
		path := filepath.Join(t.TempDir(), "legacy-0644.sqlite")
		rawDB, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range migrations[:11] {
			if _, err = rawDB.Exec(m); err != nil {
				rawDB.Close()
				t.Fatal(err)
			}
		}
		if _, err = rawDB.Exec(fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=11;", applicationID)); err != nil {
			rawDB.Close()
			t.Fatal(err)
		}
		if err = rawDB.Close(); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" {
			if err = os.Chmod(path, 0644); err != nil {
				t.Fatal(err)
			}
		}
		db, err := Open(ctx, path)
		if err != nil {
			t.Fatalf("expected pre-existing 0644 legacy db to open and upgrade: %v", err)
		}
		defer db.Close()
		var version int
		if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != Version {
			t.Fatalf("expected upgraded schema version %d, got %d (%v)", Version, version, err)
		}
	})

	t.Run("wal and shm sidecars tightened to 0600 on unix", func(t *testing.T) {
		requireSQLite(t)
		path := filepath.Join(t.TempDir(), "wal-sidecars.sqlite")
		db, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err = db.Exec("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; INSERT INTO quote(symbol,price_usd) VALUES('WALTEST',12.34)"); err != nil {
			t.Fatal(err)
		}
		walPath := path + "-wal"
		shmPath := path + "-shm"
		if runtime.GOOS != "windows" {
			for _, sidecar := range []string{walPath, shmPath} {
				if _, err := os.Stat(sidecar); err != nil {
					t.Fatalf("expected WAL sidecar %s to exist: %v", sidecar, err)
				}
				if err := os.Chmod(sidecar, 0644); err != nil {
					t.Fatal(err)
				}
			}
		}
		reopened, err := Open(ctx, path)
		if err != nil {
			t.Fatalf("reopen WAL db: %v", err)
		}
		defer reopened.Close()
		if runtime.GOOS != "windows" {
			for _, sidecar := range []string{walPath, shmPath} {
				info, err := os.Stat(sidecar)
				if err != nil {
					t.Fatalf("stat %s: %v", sidecar, err)
				}
				if info.Mode().Perm() != 0600 {
					t.Fatalf("sidecar %s mode = %04o, want 0600", sidecar, info.Mode().Perm())
				}
			}
		}
	})
}

func TestSQLiteConcurrentViewsAndSerializedUpdates(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "concurrent.sqlite")
	store, err := OpenStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	counterKey := K("budget", "count")
	type planRow struct {
		Revision string `json:"revision"`
		Payload  string `json:"payload"`
	}
	if err := store.Update(ctx, func(w Writer) error {
		return Put(w, counterKey, planRow{Revision: "r0", Payload: "0"})
	}); err != nil {
		t.Fatal(err)
	}

	// Two concurrent View() callbacks perform real reads and hold open
	// transactions across a shared barrier, proving no RESERVED write-lock contention.
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	viewErrs := make(chan error, 2)
	for range 2 {
		go func() {
			viewErrs <- store.View(ctx, func(r Reader) error {
				row, err := Get[planRow](r, counterKey)
				if err != nil {
					return err
				}
				if row.Payload != "0" {
					return fmt.Errorf("unexpected initial payload %q", row.Payload)
				}
				entered <- struct{}{}
				<-release
				again, err := Get[planRow](r, counterKey)
				if err != nil {
					return err
				}
				if again.Payload != "0" {
					return fmt.Errorf("unexpected post-barrier payload %q", again.Payload)
				}
				return nil
			})
		}()
	}

	deadline := time.After(3 * time.Second)
	for i := range 2 {
		select {
		case <-entered:
		case err := <-viewErrs:
			close(release)
			t.Fatalf("concurrent View() exited before barrier %d: %v", i+1, err)
		case <-deadline:
			close(release)
			t.Fatal("timed out waiting for two concurrent sqliteStore.View() transactions to overlap")
		}
	}
	close(release)
	for range 2 {
		if err := <-viewErrs; err != nil {
			t.Fatalf("concurrent View() failed: %v", err)
		}
	}

	// Verify View() propagates context cancellation rather than committing.
	canceled, cancel := context.WithCancel(ctx)
	err = store.View(canceled, func(r Reader) error {
		if _, err := r.Get(counterKey); err != nil {
			return err
		}
		cancel()
		return nil
	})
	cancel()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from canceled View(), got %v", err)
	}

	// 8 concurrent Update() writers serialize cleanly with zero lost increments.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if err := store.Update(ctx, func(w Writer) error {
				row, err := Get[planRow](w, counterKey)
				if err != nil {
					return err
				}
				n, err := strconv.Atoi(row.Payload)
				if err != nil {
					return err
				}
				return Put(w, counterKey, planRow{
					Revision: fmt.Sprintf("r-%d-%d", i, n+1),
					Payload:  strconv.Itoa(n + 1),
				})
			}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	if err := store.View(ctx, func(r Reader) error {
		row, err := Get[planRow](r, counterKey)
		if err != nil {
			return err
		}
		if row.Payload != "8" {
			return fmt.Errorf("expected final counter 8 after 8 concurrent updates, got %q", row.Payload)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteNULByteKeyRejectionAndBinaryValues(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "nul-keys.sqlite")
	store, err := OpenStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Binary NUL bytes in record values and empty-string key parts remain valid.
	type backupRow struct {
		Original []byte `json:"original"`
	}
	binVal := []byte{0, 255, 0, 1}
	quoteKey := K("quote", "")
	quotePayload := []byte(`{"price_usd":12.34,"as_of":"2026-01-01T00:00:00Z","source":"test"}`)
	if err := store.Update(ctx, func(w Writer) error {
		if err := Put(w, K("original", "bin-key"), backupRow{Original: binVal}); err != nil {
			return err
		}
		return w.Put(quoteKey, quotePayload)
	}); err != nil {
		t.Fatal(err)
	}

	if err := store.View(ctx, func(r Reader) error {
		gotBin, err := Get[backupRow](r, K("original", "bin-key"))
		if err != nil || !bytes.Equal(gotBin.Original, binVal) {
			return fmt.Errorf("binary NUL value round-trip mismatch: got=%v err=%v", gotBin.Original, err)
		}
		gotQuote, err := r.Get(quoteKey)
		if err != nil || !json.Valid(gotQuote) {
			return fmt.Errorf("empty-part key round-trip mismatch: got=%q err=%v", string(gotQuote), err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	invalidKeys := []household.Key{
		{Collection: "v1/\x00quote", Parts: []string{"ACME"}},
		{Collection: "v1/quote", Parts: []string{"AC\x00ME"}},
		{Collection: "v1/review", Parts: []string{"base", "2026\x0001"}},
		{Collection: "v1/quote"},
	}
	invalidScans := []struct {
		collection string
		opts       ScanOptions
	}{
		{"v1/\x00quote", ScanOptions{}},
		{"v1/quote", ScanOptions{Prefix: []string{"AC\x00ME"}}},
		{"v1/quote", ScanOptions{After: []string{"AC\x00ME"}}},
		{"v1/quote", ScanOptions{Limit: -1}},
	}

	if err := store.View(ctx, func(r Reader) error {
		for _, k := range invalidKeys {
			if _, err := r.Get(k); err == nil || errors.Is(err, ErrNotFound) {
				return fmt.Errorf("SQLite View.Get(%+v) expected validation error, got %v", k, err)
			}
		}
		for _, tc := range invalidScans {
			if _, err := r.Scan(tc.collection, tc.opts); err == nil {
				return fmt.Errorf("SQLite View.Scan(%q, %+v) expected validation error", tc.collection, tc.opts)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := store.Update(ctx, func(w Writer) error {
		for _, k := range invalidKeys {
			if err := w.Put(k, quotePayload); err == nil {
				return fmt.Errorf("SQLite Update.Put(%+v) expected validation error", k)
			}
			if err := w.Delete(k); err == nil {
				return fmt.Errorf("SQLite Update.Delete(%+v) expected validation error", k)
			}
			if _, err := w.Get(k); err == nil || errors.Is(err, ErrNotFound) {
				return fmt.Errorf("SQLite Update.Get(%+v) expected validation error, got %v", k, err)
			}
		}
		for _, tc := range invalidScans {
			if _, err := w.Scan(tc.collection, tc.opts); err == nil {
				return fmt.Errorf("SQLite Update.Scan(%q, %+v) expected validation error", tc.collection, tc.opts)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Confirm stored records were untouched by invalid key calls.
	if err := store.View(ctx, func(r Reader) error {
		gotBin, err := Get[backupRow](r, K("original", "bin-key"))
		if err != nil || !bytes.Equal(gotBin.Original, binVal) {
			return fmt.Errorf("stored binary record changed: got=%v err=%v", gotBin.Original, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func makeC1RowBytes(t *testing.T, rev int64, envJSON string) []byte {
	t.Helper()
	b, err := json.Marshal(RevisionRecord{Revision: rev, Envelope: envJSON})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeC1Dual(t *testing.T, w household.Writer, curCol, revCol, key string, rev int64, eff string, recorded time.Time, payload string) error {
	t.Helper()
	envBytes, err := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
		SchemaVersion: 1,
		Revision:      strconv.FormatInt(rev, 10),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   eff,
		RecordedAt:    recorded.UTC().Format(time.RFC3339Nano),
		Payload:       json.RawMessage(payload),
	})
	if err != nil {
		return err
	}
	return WriteDual(w, DualWriteRequest{
		CurrentCollection:  curCol,
		RevisionCollection: revCol,
		EntityParts:        []string{key},
		CurrentValue:       makeC1RowBytes(t, rev, string(envBytes)),
		SchemaVersion:      1,
		Revision:           rev,
		EffectiveAt:        eff,
		RecordedAt:         recorded,
		Payload:            json.RawMessage(payload),
	})
}

func TestUpgradeV13ToV14OwnershipTablesAndConstraints(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "v13-to-v14.sqlite")

	// Construct a native schema-13 database without 014.sql.
	rawDB, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 13; i++ {
		if _, err := rawDB.ExecContext(ctx, migrations[i]); err != nil {
			rawDB.Close()
			t.Fatalf("apply migration %d: %v", i+1, err)
		}
	}
	if _, err := rawDB.ExecContext(ctx, fmt.Sprintf(`
		INSERT INTO quote(symbol, price_usd, as_of, source) VALUES('SYNTH', 125.5, '2026-01-15T16:00:00Z', 'synthetic');
		INSERT INTO quote_observation(symbol, revision_key, revision, envelope_json)
		VALUES('SYNTH', '00000000000000000001', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-01-15","recordedAt":"2026-01-15T16:00:00Z","payload":{"price_usd":125.5,"as_of":"2026-01-15T16:00:00Z","source":"synthetic"}}');
		PRAGMA application_id=%d;
		PRAGMA user_version=13;
	`, applicationID)); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	// Read-only pre-upgrade inspection reports v13 and 27 collections without mutating file.
	preVerify, err := Verify(ctx, path)
	if err != nil {
		t.Fatalf("pre-upgrade Verify: %v", err)
	}
	if preVerify.SchemaVersion != 13 || len(preVerify.Records) != 27 {
		t.Fatalf("pre-upgrade Verify = (v%d, %d cols), want (v13, 27 cols)", preVerify.SchemaVersion, len(preVerify.Records))
	}

	// Open upgrades cleanly to storage.Version with empty C1 and C2 tables.
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open v13->v%d: %v", Version, err)
	}
	var ver int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil || ver != Version {
		db.Close()
		t.Fatalf("upgraded user_version = (%d, %v), want %d", ver, err, Version)
	}

	postVerify, err := Verify(ctx, path)
	if err != nil {
		db.Close()
		t.Fatalf("post-upgrade Verify: %v", err)
	}
	if postVerify.SchemaVersion != Version || len(postVerify.Records) != 77 {
		db.Close()
		t.Fatalf("post-upgrade Verify = (v%d, %d cols), want (v%d, 77 cols)", postVerify.SchemaVersion, len(postVerify.Records), Version)
	}
	for _, col := range []string{
		"household_entity", "household_entity_revision",
		"estate_instrument", "estate_instrument_revision",
		"ownership_edge", "ownership_edge_revision",
	} {
		if postVerify.Records[col] != 0 {
			db.Close()
			t.Fatalf("initial %s count = %d, want 0", col, postVerify.Records[col])
		}
	}

	// Verify STRICT, CHECK (revision > 0), CHECK (json_valid(envelope_json)), and no ON DELETE CASCADE on all 6 tables.
	pairs := []struct {
		curTable string
		revTable string
		keyCol   string
	}{
		{"household_entity", "household_entity_revision", "id"},
		{"estate_instrument", "estate_instrument_revision", "id"},
		{"ownership_edge", "ownership_edge_revision", "asset_ref"},
	}
	for _, p := range pairs {
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(%s, revision, envelope_json) VALUES('bad', 0, '{}')`, p.curTable, p.keyCol)); err == nil {
			t.Fatalf("%s accepted revision=0", p.curTable)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(%s, revision, envelope_json) VALUES('bad', 1, 'not-json')`, p.curTable, p.keyCol)); err == nil {
			t.Fatalf("%s accepted invalid JSON", p.curTable)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(%s, revision, envelope_json) VALUES('bad', 'bad-int', '{}')`, p.curTable, p.keyCol)); err == nil {
			t.Fatalf("%s violated STRICT integer check", p.curTable)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(%s, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000000', 0, '{}')`, p.revTable, p.keyCol)); err == nil {
			t.Fatalf("%s accepted revision=0", p.revTable)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(%s, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 1, 'not-json')`, p.revTable, p.keyCol)); err == nil {
			t.Fatalf("%s accepted invalid JSON", p.revTable)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(%s, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 'bad-int', '{}')`, p.revTable, p.keyCol)); err == nil {
			t.Fatalf("%s violated STRICT integer check", p.revTable)
		}

		// Insert paired current + revision rows and verify DELETE on current does NOT cascade-delete revision.
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(%s, revision, envelope_json) VALUES('keep-hist', 1, '{}')`, p.curTable, p.keyCol)); err != nil {
			t.Fatalf("insert %s: %v", p.curTable, err)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(%s, revision_key, revision, envelope_json) VALUES('keep-hist', '00000000000000000001', 1, '{}')`, p.revTable, p.keyCol)); err != nil {
			t.Fatalf("insert %s: %v", p.revTable, err)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE %s='keep-hist'`, p.curTable, p.keyCol)); err != nil {
			t.Fatalf("delete %s: %v", p.curTable, err)
		}
		var remaining int
		if err := db.QueryRowContext(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s='keep-hist'`, p.revTable, p.keyCol)).Scan(&remaining); err != nil || remaining != 1 {
			t.Fatalf("deleting %s cascaded to %s (remaining=%d, err=%v)", p.curTable, p.revTable, remaining, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyReaderC1OwnershipIntegrityAndDivergence(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)

	t.Run("clean active, updated, tombstoned, percent-encoded IDs, and future v2 pass with 0 issues", func(t *testing.T) {
		for _, backend := range []string{"memory", "sqlite"} {
			t.Run(backend, func(t *testing.T) {
				var st household.Store
				var err error
				if backend == "memory" {
					st = memory.New()
				} else {
					requireSQLite(t)
					st, err = OpenStore(ctx, filepath.Join(t.TempDir(), "c1-clean.sqlite"))
					if err != nil {
						t.Fatal(err)
					}
				}
				defer st.Close()

				if err := st.Update(ctx, func(w household.Writer) error {
					// Entity with characters requiring canonical AssetRef percent-encoding ("A:B 1" -> "entity:A%3AB%201").
					if err := writeC1Dual(t, w, "v1/householdentity", "v1/householdentityrev", "A:B 1", 1, "2026-03-01", t1,
						`{"id":"A:B 1","kind":"person","displayName":"Alex Rivera"}`); err != nil {
						return err
					}
					if err := writeC1Dual(t, w, "v1/householdentity", "v1/householdentityrev", "ren", 1, "2026-03-01", t1,
						`{"id":"ren","kind":"person","displayName":"Ren Rivera"}`); err != nil {
						return err
					}
					if err := writeC1Dual(t, w, "v1/householdentity", "v1/householdentityrev", "kit", 1, "2026-03-01", t1,
						`{"id":"kit","kind":"person","displayName":"Kit Rivera"}`); err != nil {
						return err
					}
					if err := writeC1Dual(t, w, "v1/householdentity", "v1/householdentityrev", "elm-trust", 1, "2026-03-01", t1,
						`{"id":"elm-trust","kind":"trust","displayName":"Elm Trust"}`); err != nil {
						return err
					}
					// Update elm-trust to rev 2.
					if err := writeC1Dual(t, w, "v1/householdentity", "v1/householdentityrev", "elm-trust", 2, "2026-03-02", t2,
						`{"id":"elm-trust","kind":"trust","displayName":"Elm Revocable Living Trust"}`); err != nil {
						return err
					}
					// Tombstoned entity absent from current.
					if err := writeC1Dual(t, w, "v1/householdentity", "v1/householdentityrev", "archived-person", 1, "2026-03-01", t1,
						`{"id":"archived-person","kind":"person","displayName":"Archived"}`); err != nil {
						return err
					}
					if err := TombstoneDual(w, DualWriteRequest{
						CurrentCollection:  "v1/householdentity",
						RevisionCollection: "v1/householdentityrev",
						EntityParts:        []string{"archived-person"},
						SchemaVersion:      1,
						Revision:           2,
						EffectiveAt:        "2026-03-02",
						RecordedAt:         t2,
					}); err != nil {
						return err
					}
					// Future schemaVersion=2 envelope structurally valid in both current and revision.
					v2Env := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"2026-03-01","recordedAt":"2026-03-01T12:00:00Z","payload":{"id":"future-ent","v2Only":true}}`
					if err := w.Put(K("householdentity", "future-ent"), makeC1RowBytes(t, 1, v2Env)); err != nil {
						return err
					}
					if err := w.Put(K("householdentityrev", "future-ent", FormatRevisionKey(1)), makeC1RowBytes(t, 1, v2Env)); err != nil {
						return err
					}
					// Estate instrument referencing percent-encoded entity and guardian ward.
					if err := writeC1Dual(t, w, "v1/estateinstrument", "v1/estateinstrumentrev", "will-alex", 1, "2026-03-01", t1,
						`{"id":"will-alex","kind":"will","subjectRefs":["entity:A%3AB%201"],"appointments":[{"role":"executor","entityRef":"entity:ren","priority":1},{"role":"guardian","entityRef":"entity:ren","priority":1,"wardRef":"entity:kit"}]}`); err != nil {
						return err
					}
					// Ownership edge with exact 3333+3333+3334 bps beneficiary split and percent-encoded asset/entity refs.
					return writeC1Dual(t, w, "v1/ownershipedge", "v1/ownershipedgerev", "account:A%3AB%201", 1, "2026-03-01", t1,
						`{"assetRef":"account:A%3AB%201","currentTitling":{"kind":"joint","holderRefs":["entity:A%3AB%201","entity:ren"]},"targetTitling":{"kind":"trust","holderRefs":["entity:elm-trust"]},"fundingStatus":"pending","owners":[{"entityRef":"entity:A%3AB%201","bps":5000},{"entityRef":"entity:ren","bps":5000}],"beneficiaries":{"applicability":"designated","primary":[{"entityRef":"entity:A%3AB%201","bps":3333},{"entityRef":"entity:ren","bps":3333},{"entityRef":"entity:kit","bps":3334}]}}`)
				}); err != nil {
					t.Fatal(err)
				}

				if err := st.View(ctx, func(r household.Reader) error {
					_, issues, err := VerifyReader(r, Version)
					if err != nil {
						return err
					}
					if len(issues) != 0 {
						return fmt.Errorf("expected 0 issues for clean C1 records, got %+v", issues)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			})
		}
	})

	t.Run("detects C1 current/history divergence with exact locations", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		if err := mem.Update(ctx, func(w household.Writer) error {
			// 1. Current row missing matching revision entry (0 revisions in history).
			eNoHist := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-03-01","recordedAt":"2026-03-01T12:00:00Z","payload":{"id":"e-no-hist","kind":"person","displayName":"No History"}}`
			if err := w.Put(K("householdentity", "e-no-hist"), makeC1RowBytes(t, 1, eNoHist)); err != nil {
				return err
			}

			// 2. Current row trailing latest active revision (current=rev 1, history=rev 1 + rev 2 active).
			eTrail1 := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-03-01","recordedAt":"2026-03-01T12:00:00Z","payload":{"id":"e-trailing","kind":"person","displayName":"Old"}}`
			eTrail2 := `{"schemaVersion":1,"revision":"2","status":"active","effectiveAt":"2026-03-02","recordedAt":"2026-03-02T12:00:00Z","payload":{"id":"e-trailing","kind":"person","displayName":"New"}}`
			if err := w.Put(K("householdentity", "e-trailing"), makeC1RowBytes(t, 1, eTrail1)); err != nil {
				return err
			}
			if err := w.Put(K("householdentityrev", "e-trailing", FormatRevisionKey(1)), makeC1RowBytes(t, 1, eTrail1)); err != nil {
				return err
			}
			if err := w.Put(K("householdentityrev", "e-trailing", FormatRevisionKey(2)), makeC1RowBytes(t, 2, eTrail2)); err != nil {
				return err
			}

			// 3. Tombstoned latest revision still present in current.
			eTomb1 := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-03-01","recordedAt":"2026-03-01T12:00:00Z","payload":{"id":"e-still-here","kind":"person","displayName":"Still Here"}}`
			eTomb2 := `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-03-02","recordedAt":"2026-03-02T12:00:00Z","payload":null}`
			if err := w.Put(K("householdentity", "e-still-here"), makeC1RowBytes(t, 1, eTomb1)); err != nil {
				return err
			}
			if err := w.Put(K("householdentityrev", "e-still-here", FormatRevisionKey(1)), makeC1RowBytes(t, 1, eTomb1)); err != nil {
				return err
			}
			if err := w.Put(K("householdentityrev", "e-still-here", FormatRevisionKey(2)), makeC1RowBytes(t, 2, eTomb2)); err != nil {
				return err
			}

			// 4. Active latest revision missing from current.
			eGhost1 := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-03-01","recordedAt":"2026-03-01T12:00:00Z","payload":{"id":"e-ghost","kind":"person","displayName":"Ghost"}}`
			if err := w.Put(K("householdentityrev", "e-ghost", FormatRevisionKey(1)), makeC1RowBytes(t, 1, eGhost1)); err != nil {
				return err
			}

			// 5. Current envelope_json tampered relative to matching revision entry at same rev.
			eTamperCur := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-03-01","recordedAt":"2026-03-01T12:00:00Z","payload":{"id":"e-tamper","kind":"person","displayName":"Tampered"}}`
			eTamperRev := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-03-01","recordedAt":"2026-03-01T12:00:00Z","payload":{"id":"e-tamper","kind":"person","displayName":"Original"}}`
			if err := w.Put(K("householdentity", "e-tamper"), makeC1RowBytes(t, 1, eTamperCur)); err != nil {
				return err
			}
			if err := w.Put(K("householdentityrev", "e-tamper", FormatRevisionKey(1)), makeC1RowBytes(t, 1, eTamperRev)); err != nil {
				return err
			}

			// 6. Current row itself marked tombstoned.
			eCurTomb := `{"schemaVersion":1,"revision":"1","status":"tombstoned","effectiveAt":"2026-03-01","recordedAt":"2026-03-01T12:00:00Z","payload":null}`
			if err := w.Put(K("householdentity", "e-cur-tomb"), makeC1RowBytes(t, 1, eCurTomb)); err != nil {
				return err
			}
			return w.Put(K("householdentityrev", "e-cur-tomb", FormatRevisionKey(1)), makeC1RowBytes(t, 1, eCurTomb))
		}); err != nil {
			t.Fatal(err)
		}

		var got []IntegrityIssue
		if err := mem.View(ctx, func(r household.Reader) error {
			var err error
			_, got, err = VerifyReader(r, Version)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		want := []struct {
			collection string
			key        string
			code       string
			field      string
			target     string
			targetKey  string
		}{
			{"household_entity", "e-cur-tomb", "tombstone_current_mismatch", "envelope_json", "", ""},
			{"household_entity", "e-no-hist", "orphan_reference", "revision", "household_entity_revision", "e-no-hist/00000000000000000001"},
			{"household_entity", "e-tamper", "invalid_json", "envelope_json", "household_entity_revision", "e-tamper/00000000000000000001"},
			{"household_entity", "e-trailing", "invalid_key", "revision", "household_entity_revision", "e-trailing/00000000000000000002"},
			{"household_entity_revision", "e-cur-tomb/00000000000000000001", "tombstone_current_mismatch", "", "household_entity", "e-cur-tomb"},
			{"household_entity_revision", "e-ghost/00000000000000000001", "orphan_reference", "", "household_entity", "e-ghost"},
			{"household_entity_revision", "e-still-here/00000000000000000002", "tombstone_current_mismatch", "", "household_entity", "e-still-here"},
		}
		if len(got) != len(want) {
			t.Fatalf("got %d divergence issues, want %d:\ngot=%+v", len(got), len(want), got)
		}
		for i, w := range want {
			g := got[i]
			if g.Collection != w.collection || formatTargetKey(g.Key) != w.key || g.Code != w.code || g.Field != w.field || g.Target != w.target || g.TargetKey != w.targetKey {
				t.Fatalf("issue[%d] = %+v, want %+v", i, g, w)
			}
		}
	})

	t.Run("detects dangling C1 entity refs and corrupt persisted bps shares with exact locations", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		if err := mem.Update(ctx, func(w household.Writer) error {
			// Active entity "alex" only; "missing-*" and tombstoned "gone" are NOT active.
			if err := writeC1Dual(t, w, "v1/householdentity", "v1/householdentityrev", "alex", 1, "2026-03-01", t1,
				`{"id":"alex","kind":"person","displayName":"Alex"}`); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/householdentity", "v1/householdentityrev", "gone", 1, "2026-03-01", t1,
				`{"id":"gone","kind":"person","displayName":"Gone"}`); err != nil {
				return err
			}
			if err := TombstoneDual(w, DualWriteRequest{
				CurrentCollection:  "v1/householdentity",
				RevisionCollection: "v1/householdentityrev",
				EntityParts:        []string{"gone"},
				SchemaVersion:      1,
				Revision:           2,
				EffectiveAt:        "2026-03-02",
				RecordedAt:         t2,
			}); err != nil {
				return err
			}

			// Instrument with dangling subjectRef, appointment entityRef (tombstoned), and guardian wardRef.
			if err := writeC1Dual(t, w, "v1/estateinstrument", "v1/estateinstrumentrev", "inst-bad-refs", 1, "2026-03-01", t1,
				`{"id":"inst-bad-refs","kind":"will","subjectRefs":["entity:missing-subj"],"appointments":[{"role":"guardian","entityRef":"entity:gone","priority":1,"wardRef":"entity:missing-ward"}]}`); err != nil {
				return err
			}

			// Ownership edge with corrupt owners sum (9999 bps), corrupt primary bps (0), and dangling contingent entityRef.
			if err := writeC1Dual(t, w, "v1/ownershipedge", "v1/ownershipedgerev", "account:bad-bps-1", 1, "2026-03-01", t1,
				`{"assetRef":"account:bad-bps-1","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":9999}],"beneficiaries":{"applicability":"designated","primary":[{"entityRef":"entity:alex","bps":0}],"contingent":[{"entityRef":"entity:missing-ben","bps":10000}]}}`); err != nil {
				return err
			}

			// Ownership edge with fractional bps (5000.5) and sum 10001 on primary.
			if err := writeC1Dual(t, w, "v1/ownershipedge", "v1/ownershipedgerev", "account:bad-bps-2", 1, "2026-03-01", t1,
				`{"assetRef":"account:bad-bps-2","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":5000.5}],"beneficiaries":{"applicability":"designated","primary":[{"entityRef":"entity:alex","bps":10001}]}}`); err != nil {
				return err
			}

			// Ownership edge with populated primary while applicability is not_applicable and empty owners.
			if err := writeC1Dual(t, w, "v1/ownershipedge", "v1/ownershipedgerev", "policy:bad-bps-3", 1, "2026-03-01", t1,
				`{"assetRef":"policy:bad-bps-3","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[],"beneficiaries":{"applicability":"not_applicable","primary":[{"entityRef":"entity:alex","bps":10000}]}}`); err != nil {
				return err
			}

			// Estate instrument with invalid kind.
			if err := writeC1Dual(t, w, "v1/estateinstrument", "v1/estateinstrumentrev", "inst-bad-kind", 1, "2026-03-01", t1,
				`{"id":"inst-bad-kind","kind":"unknown_instrument","subjectRefs":["entity:alex"],"appointments":[]}`); err != nil {
				return err
			}

			// Tombstoned-only ownership_edge_revision with non-canonical asset_ref key.
			badRevEnv := `{"schemaVersion":1,"revision":"1","status":"tombstoned","effectiveAt":"2026-03-01","recordedAt":"2026-03-01T12:00:00Z","payload":null}`
			return w.Put(K("ownershipedgerev", "bogus:bad key", FormatRevisionKey(1)), makeC1RowBytes(t, 1, badRevEnv))
		}); err != nil {
			t.Fatal(err)
		}

		var got []IntegrityIssue
		if err := mem.View(ctx, func(r household.Reader) error {
			var err error
			_, got, err = VerifyReader(r, Version)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		hasIssue := func(collection, key, code, field, target, targetKey string) bool {
			for _, g := range got {
				if g.Collection == collection && formatTargetKey(g.Key) == key && g.Code == code && g.Field == field && g.Target == target && g.TargetKey == targetKey {
					return true
				}
			}
			return false
		}
		required := []struct {
			collection, key, code, field, target, targetKey string
		}{
			{"estate_instrument", "inst-bad-kind", "invalid_json", "kind", "", ""},
			{"estate_instrument", "inst-bad-refs", "orphan_reference", "subjectRefs[0]", "household_entity", "missing-subj"},
			{"estate_instrument", "inst-bad-refs", "orphan_reference", "appointments[0].entityRef", "household_entity", "gone"},
			{"estate_instrument", "inst-bad-refs", "orphan_reference", "appointments[0].wardRef", "household_entity", "missing-ward"},
			{"ownership_edge", "account:bad-bps-1", "invalid_json", "owners", "", ""},
			{"ownership_edge", "account:bad-bps-1", "invalid_json", "beneficiaries.primary[0].bps", "", ""},
			{"ownership_edge", "account:bad-bps-1", "orphan_reference", "beneficiaries.contingent[0].entityRef", "household_entity", "missing-ben"},
			{"ownership_edge", "account:bad-bps-2", "invalid_json", "owners[0].bps", "", ""},
			{"ownership_edge", "account:bad-bps-2", "invalid_json", "beneficiaries.primary[0].bps", "", ""},
			{"ownership_edge", "policy:bad-bps-3", "invalid_json", "owners", "", ""},
			{"ownership_edge", "policy:bad-bps-3", "invalid_json", "beneficiaries.primary", "", ""},
			{"ownership_edge_revision", "account:bad-bps-1/00000000000000000001", "invalid_json", "owners", "", ""},
			{"ownership_edge_revision", "account:bad-bps-2/00000000000000000001", "invalid_json", "owners[0].bps", "", ""},
			{"ownership_edge_revision", "bogus:bad key/00000000000000000001", "invalid_key", "", "", ""},
		}
		for _, want := range required {
			if !hasIssue(want.collection, want.key, want.code, want.field, want.target, want.targetKey) {
				t.Fatalf("missing expected issue %+v\nall got issues: %+v", want, got)
			}
		}
	})
}

func TestMigration15C2DocumentRefAndAdvisorContactTablesAndConstraints(t *testing.T) {
	if !sqliteEnabled {
		t.Skip("SQLite disabled")
	}
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "pre-v15.sqlite")

	// Build a clean schema v14 database containing a C1 entity and a budget row.
	rawDB, err := connect(path, false)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 14; i++ {
		if _, err := rawDB.ExecContext(ctx, migrations[i]); err != nil {
			rawDB.Close()
			t.Fatalf("apply migration %d: %v", i+1, err)
		}
	}
	if _, err := rawDB.ExecContext(ctx, fmt.Sprintf(`
		INSERT INTO plan(id, revision, payload) VALUES('@cash', 'r1', '{"cash_cents":1007,"as_of":"2026-05-01"}');
		INSERT INTO household_entity(id, revision, envelope_json) VALUES('ren', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"ren","kind":"person","displayName":"Ren"}}');
		INSERT INTO household_entity_revision(id, revision_key, revision, envelope_json) VALUES('ren', '00000000000000000001', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"ren","kind":"person","displayName":"Ren"}}');
		PRAGMA application_id=%d;
		PRAGMA user_version=14;
	`, applicationID)); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	// Read-only pre-upgrade inspection reports v14 and 33 collections without mutating file.
	preVerify, err := Verify(ctx, path)
	if err != nil {
		t.Fatalf("pre-upgrade Verify: %v", err)
	}
	if preVerify.SchemaVersion != 14 || len(preVerify.Records) != 33 {
		t.Fatalf("pre-upgrade Verify = (v%d, %d cols), want (v14, 33 cols)", preVerify.SchemaVersion, len(preVerify.Records))
	}

	// Open upgrades cleanly to storage.Version with empty C2 and C3 tables and preserves prior rows.
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open v14->v%d: %v", Version, err)
	}
	defer db.Close()
	var ver int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil || ver != Version {
		t.Fatalf("upgraded user_version = (%d, %v), want %d", ver, err, Version)
	}

	postVerify, err := Verify(ctx, path)
	if err != nil {
		t.Fatalf("post-upgrade Verify: %v", err)
	}
	if postVerify.SchemaVersion != Version || len(postVerify.Records) != 77 {
		t.Fatalf("post-upgrade Verify = (v%d, %d cols), want (v%d, 77 cols)", postVerify.SchemaVersion, len(postVerify.Records), Version)
	}
	for _, col := range []string{
		"document_ref", "document_ref_revision",
		"advisor_contact", "advisor_contact_revision",
	} {
		if postVerify.Records[col] != 0 {
			t.Fatalf("initial %s count = %d, want 0", col, postVerify.Records[col])
		}
	}
	if postVerify.Records["plan"] != 1 || postVerify.Records["household_entity"] != 1 {
		t.Fatalf("upgrade altered pre-v15 counts: %+v", postVerify.Records)
	}

	// Verify STRICT, CHECK (revision > 0), CHECK (json_valid(envelope_json)), and no ON DELETE CASCADE on all 4 C2 tables.
	pairs := []struct {
		curTable string
		revTable string
	}{
		{"document_ref", "document_ref_revision"},
		{"advisor_contact", "advisor_contact_revision"},
	}
	for _, p := range pairs {
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES('bad', 0, '{}')`, p.curTable)); err == nil {
			t.Fatalf("%s accepted revision=0", p.curTable)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES('bad', 1, 'not-json')`, p.curTable)); err == nil {
			t.Fatalf("%s accepted invalid JSON", p.curTable)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES('bad', 'bad-int', '{}')`, p.curTable)); err == nil {
			t.Fatalf("%s violated STRICT integer check", p.curTable)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000000', 0, '{}')`, p.revTable)); err == nil {
			t.Fatalf("%s accepted revision=0", p.revTable)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 1, 'not-json')`, p.revTable)); err == nil {
			t.Fatalf("%s accepted invalid JSON", p.revTable)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 'bad-int', '{}')`, p.revTable)); err == nil {
			t.Fatalf("%s violated STRICT integer check", p.revTable)
		}

		// DELETE on current row must preserve revision history (no ON DELETE CASCADE).
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES('keep-hist', 1, '{}')`, p.curTable)); err != nil {
			t.Fatalf("insert %s: %v", p.curTable, err)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES('keep-hist', '00000000000000000001', 1, '{}')`, p.revTable)); err != nil {
			t.Fatalf("insert %s: %v", p.revTable, err)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id='keep-hist'`, p.curTable)); err != nil {
			t.Fatalf("delete %s: %v", p.curTable, err)
		}
		var remaining int
		if err := db.QueryRowContext(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE id='keep-hist'`, p.revTable)).Scan(&remaining); err != nil || remaining != 1 {
			t.Fatalf("deleting %s cascaded to %s: remaining=%d err=%v", p.curTable, p.revTable, remaining, err)
		}
	}
}

func TestVerifyReaderC2DocumentRefAndAdvisorContactIntegrity(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC)
	sha1 := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	sha2 := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	t.Run("accepts active, superseded, tombstoned C2 records and historical links to archived targets", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		if err := mem.Update(ctx, func(w household.Writer) error {
			// Active document_ref linked to archived property:old-home and archived entity:old-ren + capital_improvement kind.
			if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "deed-a", 1, "2026-05-01", t1,
				fmt.Sprintf(`{"id":"deed-a","kind":"deed","title":"Demo home deed","uri":"file:///demo/home-deed.pdf","sha256":%q,"effectiveDate":"2026-05-01","verifiedAt":"2026-05-01T12:00:00Z","linkedRefs":["entity:old-ren","property:old-home"]}`, sha1)); err != nil {
				return err
			}
			// Supersede deed-a to rev 2.
			if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "deed-a", 2, "2026-05-02", t2,
				fmt.Sprintf(`{"id":"deed-a","kind":"deed","title":"Demo home deed v2","uri":"file:///demo/home-deed-v2.pdf","sha256":%q,"effectiveDate":"2026-05-02","verifiedAt":"2026-05-02T12:00:00Z","linkedRefs":["property:old-home"]}`, sha2)); err != nil {
				return err
			}
			// Capital improvement document, 1040 with taxYear, and POA with poaType.
			if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "roof-2026", 1, "2026-05-01", t1,
				fmt.Sprintf(`{"id":"roof-2026","kind":"capital_improvement","title":"Roof replacement","uri":"file:///C:/docs/roof.pdf","sha256":%q,"effectiveDate":"2026-05-01","linkedRefs":["property:home"]}`, sha1)); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "return-2025", 1, "2026-05-01", t1,
				fmt.Sprintf(`{"id":"return-2025","kind":"1040","title":"2025 Form 1040","uri":"file:///demo/1040-2025.pdf","sha256":%q,"effectiveDate":"2026-04-15","taxYear":2025,"linkedRefs":["entity:ren"]}`, sha1)); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "poa-fin", 1, "2026-05-01", t1,
				fmt.Sprintf(`{"id":"poa-fin","kind":"poa","title":"Financial POA","uri":"file:///demo/poa.pdf","sha256":%q,"effectiveDate":"2026-05-01","expiresOn":"2027-05-01","poaType":"financial","linkedRefs":["entity:ren"]}`, sha1)); err != nil {
				return err
			}
			// Create and tombstone an archived document doc:archived-doc.
			if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "archived-doc", 1, "2026-05-01", t1,
				fmt.Sprintf(`{"id":"archived-doc","kind":"statement","title":"Old statement","uri":"file:///demo/old.pdf","sha256":%q,"effectiveDate":"2026-05-01","linkedRefs":[]}`, sha1)); err != nil {
				return err
			}
			if err := TombstoneDual(w, DualWriteRequest{
				CurrentCollection:  "v1/documentref",
				RevisionCollection: "v1/documentrefrev",
				EntityParts:        []string{"archived-doc"},
				SchemaVersion:      1,
				Revision:           2,
				EffectiveAt:        "2026-05-02",
				RecordedAt:         t2,
			}); err != nil {
				return err
			}
			// Active advisor referencing archived doc:archived-doc + active doc:deed-a + declared policy/other refs.
			if err := writeC1Dual(t, w, "v1/advisorcontact", "v1/advisorcontactrev", "pat", 1, "2026-05-01", t1,
				`{"id":"pat","role":"estate_attorney","name":"Pat Lee","firm":"River Law","linkedRefs":["doc:archived-doc","doc:deed-a","other:vault","policy:umbrella"]}`); err != nil {
				return err
			}
			// Create and tombstone an archived advisor.
			if err := writeC1Dual(t, w, "v1/advisorcontact", "v1/advisorcontactrev", "old-cpa", 1, "2026-05-01", t1,
				`{"id":"old-cpa","role":"cpa","name":"Former CPA","linkedRefs":[]}`); err != nil {
				return err
			}
			return TombstoneDual(w, DualWriteRequest{
				CurrentCollection:  "v1/advisorcontact",
				RevisionCollection: "v1/advisorcontactrev",
				EntityParts:        []string{"old-cpa"},
				SchemaVersion:      1,
				Revision:           2,
				EffectiveAt:        "2026-05-02",
				RecordedAt:         t2,
			})
		}); err != nil {
			t.Fatal(err)
		}

		if err := mem.View(ctx, func(r household.Reader) error {
			counts, issues, err := VerifyReader(r, Version)
			if err != nil {
				return err
			}
			if len(issues) != 0 {
				t.Fatalf("unexpected issues on valid C2 store: %+v", issues)
			}
			if counts["document_ref"] != 4 || counts["document_ref_revision"] != 7 ||
				counts["advisor_contact"] != 1 || counts["advisor_contact_revision"] != 3 {
				t.Fatalf("unexpected C2 counts: %+v", counts)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("detects corrupt C2 revision keys, corrupt envelopes, missing active current rows, and invalid payloads", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		if err := mem.Update(ctx, func(w household.Writer) error {
			// 1. Missing active current row: active rev in document_ref_revision without current row.
			orphanDocEnv := fmt.Sprintf(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"orphan-doc","kind":"deed","title":"Orphan","uri":"file:///demo/o.pdf","sha256":%q,"effectiveDate":"2026-05-01","linkedRefs":[]}}`, sha1)
			if err := w.Put(K("documentrefrev", "orphan-doc", FormatRevisionKey(1)), makeC1RowBytes(t, 1, orphanDocEnv)); err != nil {
				return err
			}

			// 2. Corrupt revision_key on advisor_contact_revision.
			badKeyEnv := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"bad-key-adv","role":"cpa","name":"Bad Key","linkedRefs":[]}}`
			if err := w.Put(K("advisorcontactrev", "bad-key-adv", "not-a-rev-key"), makeC1RowBytes(t, 1, badKeyEnv)); err != nil {
				return err
			}

			// 3. Corrupt envelope JSON (missing recordedAt / bad schemaVersion) on document_ref_revision.
			badEnv := `{"schemaVersion":0,"revision":"1","status":"active","effectiveAt":"2026-05-01","payload":{"id":"bad-env"}}`
			if err := w.Put(K("documentrefrev", "bad-env", FormatRevisionKey(1)), makeC1RowBytes(t, 1, badEnv)); err != nil {
				return err
			}

			// 4. Tombstoned latest revision with leftover current row on advisor_contact.
			if err := writeC1Dual(t, w, "v1/advisorcontact", "v1/advisorcontactrev", "zombie-adv", 1, "2026-05-01", t1,
				`{"id":"zombie-adv","role":"cpa","name":"Zombie CPA","linkedRefs":[]}`); err != nil {
				return err
			}
			tombEnv := `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-05-02","recordedAt":"2026-05-02T12:00:00Z","payload":null}`
			if err := w.Put(K("advisorcontactrev", "zombie-adv", FormatRevisionKey(2)), makeC1RowBytes(t, 2, tombEnv)); err != nil {
				return err
			}

			// 5. Divergent current vs revision envelope_json on document_ref.
			if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "div-doc", 1, "2026-05-01", t1,
				fmt.Sprintf(`{"id":"div-doc","kind":"will","title":"Original","uri":"file:///demo/will.pdf","sha256":%q,"effectiveDate":"2026-05-01","linkedRefs":[]}`, sha1)); err != nil {
				return err
			}
			tamperedDocEnv := fmt.Sprintf(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"div-doc","kind":"will","title":"Tampered","uri":"file:///demo/will.pdf","sha256":%q,"effectiveDate":"2026-05-01","linkedRefs":[]}}`, sha1)
			if err := w.Put(K("documentref", "div-doc"), makeC1RowBytes(t, 1, tamperedDocEnv)); err != nil {
				return err
			}

			// 6. Invalid DocumentRef payload (remote https URI, bad sha256, bad 1040 missing taxYear, duplicate linkedRef, non-UTC verifiedAt).
			if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "bad-doc", 1, "2026-05-01", t1,
				`{"id":"bad-doc","kind":"1040","title":"Bad 1040","uri":"https://evil.example/1040.pdf","sha256":"NOT-HEX","effectiveDate":"2026-05-01","expiresOn":"2026-04-01","verifiedAt":"2026-05-01T12:00:00+02:00","linkedRefs":["entity:ren","entity:ren"]}`); err != nil {
				return err
			}

			// 6b. Historical superseded revision with percent-encoded traversal URI while current rev 2 is tombstoned.
			if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "hist-bad-uri", 1, "2026-05-01", t1,
				fmt.Sprintf(`{"id":"hist-bad-uri","kind":"deed","title":"Traversal","uri":"file:///demo/%%2e%%2e/secret.pdf","sha256":%q,"effectiveDate":"2026-05-01","linkedRefs":[]}`, sha1)); err != nil {
				return err
			}
			if err := TombstoneDual(w, DualWriteRequest{
				CurrentCollection:  "v1/documentref",
				RevisionCollection: "v1/documentrefrev",
				EntityParts:        []string{"hist-bad-uri"},
				SchemaVersion:      1,
				Revision:           2,
				EffectiveAt:        "2026-05-02",
				RecordedAt:         t2,
			}); err != nil {
				return err
			}

			// 7. Invalid AdvisorContact payload (bad role, invalid linkedRef).
			return writeC1Dual(t, w, "v1/advisorcontact", "v1/advisorcontactrev", "bad-adv", 1, "2026-05-01", t1,
				`{"id":"bad-adv","role":"wizard","name":"Bad Adv","linkedRefs":["bogus:ref"]}`)
		}); err != nil {
			t.Fatal(err)
		}

		var got []IntegrityIssue
		if err := mem.View(ctx, func(r household.Reader) error {
			var err error
			_, got, err = VerifyReader(r, Version)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		hasIssue := func(collection, key, code, field, target, targetKey string) bool {
			for _, g := range got {
				if g.Collection == collection && formatTargetKey(g.Key) == key && g.Code == code && g.Field == field && g.Target == target && g.TargetKey == targetKey {
					return true
				}
			}
			return false
		}
		required := []struct {
			collection, key, code, field, target, targetKey string
		}{
			{"document_ref_revision", "orphan-doc/00000000000000000001", "orphan_reference", "", "document_ref", "orphan-doc"},
			{"advisor_contact_revision", "bad-key-adv/not-a-rev-key", "invalid_key", "", "", ""},
			{"document_ref_revision", "bad-env/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"advisor_contact_revision", "zombie-adv/00000000000000000002", "tombstone_current_mismatch", "", "advisor_contact", "zombie-adv"},
			{"document_ref", "div-doc", "invalid_json", "envelope_json", "document_ref_revision", "div-doc/00000000000000000001"},
			{"document_ref", "bad-doc", "invalid_json", "uri", "", ""},
			{"document_ref", "bad-doc", "invalid_json", "sha256", "", ""},
			{"document_ref", "bad-doc", "invalid_json", "expiresOn", "", ""},
			{"document_ref", "bad-doc", "invalid_json", "verifiedAt", "", ""},
			{"document_ref", "bad-doc", "invalid_json", "taxYear", "", ""},
			{"document_ref", "bad-doc", "invalid_json", "linkedRefs[1]", "", ""},
			{"document_ref_revision", "hist-bad-uri/00000000000000000001", "invalid_json", "uri", "", ""},
			{"advisor_contact", "bad-adv", "invalid_json", "role", "", ""},
			{"advisor_contact", "bad-adv", "invalid_json", "linkedRefs[0]", "", ""},
			{"advisor_contact_revision", "bad-adv/00000000000000000001", "invalid_json", "role", "", ""},
		}
		for _, want := range required {
			if !hasIssue(want.collection, want.key, want.code, want.field, want.target, want.targetKey) {
				t.Fatalf("missing expected C2 issue %+v\nall got issues: %+v", want, got)
			}
		}
	})
}

func TestMigration16C3OtherAssetTablesAndConstraints(t *testing.T) {
	if !sqliteEnabled {
		t.Skip("SQLite disabled")
	}
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "pre-v16.sqlite")

	// Build a clean schema v15 database containing budget, C1, and C2 rows.
	rawDB, err := connect(path, false)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 15; i++ {
		if _, err := rawDB.ExecContext(ctx, migrations[i]); err != nil {
			rawDB.Close()
			t.Fatalf("apply migration %d: %v", i+1, err)
		}
	}
	const sha1 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if _, err := rawDB.ExecContext(ctx, fmt.Sprintf(`
		INSERT INTO plan(id, revision, payload) VALUES('@cash', 'r1', '{"cash_cents":1007,"as_of":"2026-05-01"}');
		INSERT INTO household_entity(id, revision, envelope_json) VALUES('ren', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"ren","kind":"person","displayName":"Ren"}}');
		INSERT INTO household_entity_revision(id, revision_key, revision, envelope_json) VALUES('ren', '00000000000000000001', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"ren","kind":"person","displayName":"Ren"}}');
		INSERT INTO document_ref(id, revision, envelope_json) VALUES('deed-a', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"deed-a","kind":"deed","title":"Home Deed","uri":"file:///demo/home.pdf","sha256":"%s","effectiveDate":"2026-05-01","linkedRefs":[]}}');
		INSERT INTO document_ref_revision(id, revision_key, revision, envelope_json) VALUES('deed-a', '00000000000000000001', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"deed-a","kind":"deed","title":"Home Deed","uri":"file:///demo/home.pdf","sha256":"%s","effectiveDate":"2026-05-01","linkedRefs":[]}}');
		PRAGMA application_id=%d;
		PRAGMA user_version=15;
	`, sha1, sha1, applicationID)); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	// Read-only pre-upgrade inspection reports v15 and 37 collections without mutating file.
	preVerify, err := Verify(ctx, path)
	if err != nil {
		t.Fatalf("pre-upgrade Verify: %v", err)
	}
	if preVerify.SchemaVersion != 15 || len(preVerify.Records) != 37 {
		t.Fatalf("pre-upgrade Verify = (v%d, %d cols), want (v15, 37 cols)", preVerify.SchemaVersion, len(preVerify.Records))
	}

	// Open upgrades cleanly to storage.Version (16) with empty other_asset tables and preserves prior rows.
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open v15->v%d: %v", Version, err)
	}
	defer db.Close()
	var ver int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil || ver != Version {
		t.Fatalf("upgraded user_version = (%d, %v), want %d", ver, err, Version)
	}

	postVerify, err := Verify(ctx, path)
	if err != nil {
		t.Fatalf("post-upgrade Verify: %v", err)
	}
	if postVerify.SchemaVersion != Version || len(postVerify.Records) != 77 {
		t.Fatalf("post-upgrade Verify = (v%d, %d cols), want (v%d, 77 cols)", postVerify.SchemaVersion, len(postVerify.Records), Version)
	}
	for _, col := range []string{"other_asset", "other_asset_revision"} {
		if postVerify.Records[col] != 0 {
			t.Fatalf("initial %s count = %d, want 0", col, postVerify.Records[col])
		}
	}
	if postVerify.Records["plan"] != 1 || postVerify.Records["household_entity"] != 1 || postVerify.Records["document_ref"] != 1 {
		t.Fatalf("upgrade altered pre-v16 counts: %+v", postVerify.Records)
	}

	// Verify STRICT, CHECK (revision > 0), CHECK (json_valid(envelope_json)), and no ON DELETE CASCADE.
	if _, err := db.ExecContext(ctx, `INSERT INTO other_asset(id, revision, envelope_json) VALUES('bad', 0, '{}')`); err == nil {
		t.Fatal("other_asset accepted revision=0")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO other_asset(id, revision, envelope_json) VALUES('bad', 1, 'not-json')`); err == nil {
		t.Fatal("other_asset accepted invalid JSON")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO other_asset(id, revision, envelope_json) VALUES('bad', 'bad-int', '{}')`); err == nil {
		t.Fatal("other_asset violated STRICT integer check")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO other_asset_revision(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000000', 0, '{}')`); err == nil {
		t.Fatal("other_asset_revision accepted revision=0")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO other_asset_revision(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 1, 'not-json')`); err == nil {
		t.Fatal("other_asset_revision accepted invalid JSON")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO other_asset_revision(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 'bad-int', '{}')`); err == nil {
		t.Fatal("other_asset_revision violated STRICT integer check")
	}

	// DELETE on current row must preserve revision history (no ON DELETE CASCADE).
	if _, err := db.ExecContext(ctx, `INSERT INTO other_asset(id, revision, envelope_json) VALUES('keep-hist', 1, '{}')`); err != nil {
		t.Fatalf("insert other_asset: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO other_asset_revision(id, revision_key, revision, envelope_json) VALUES('keep-hist', '00000000000000000001', 1, '{}')`); err != nil {
		t.Fatalf("insert other_asset_revision: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM other_asset WHERE id='keep-hist'`); err != nil {
		t.Fatalf("delete other_asset: %v", err)
	}
	var remaining int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM other_asset_revision WHERE id='keep-hist'`).Scan(&remaining); err != nil || remaining != 1 {
		t.Fatalf("deleting other_asset cascaded to other_asset_revision: remaining=%d err=%v", remaining, err)
	}
}

func TestVerifyReaderC3OtherAssetIntegrity(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)

	t.Run("accepts active, superseded, unvalued, zero-valued, and tombstoned OtherAsset records", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		if err := mem.Update(ctx, func(w household.Writer) error {
			// Active valued private_business superseded from rev 1 to rev 2.
			if err := writeC1Dual(t, w, "v1/otherasset", "v1/otherassetrev", "cedar-llc", 1, "2026-06-01", t1,
				`{"id":"cedar-llc","kind":"private_business","name":"Cedar Holdings LLC","valuationUsd":{"currency":"USD","amount":"250000.07"},"valuedAsOf":"2026-06-01","costBasisUsd":{"currency":"USD","amount":"50000.00"},"documentRefIds":["operating-agreement"]}`); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/otherasset", "v1/otherassetrev", "cedar-llc", 2, "2026-06-02", t2,
				`{"id":"cedar-llc","kind":"private_business","name":"Cedar Holdings LLC","valuationUsd":{"currency":"USD","amount":"275000.13"},"valuedAsOf":"2026-06-02","costBasisUsd":{"currency":"USD","amount":"50000.00"},"documentRefIds":["operating-agreement","val-2026"]}`); err != nil {
				return err
			}
			// Known $0.00 valuation with paired valuedAsOf.
			if err := writeC1Dual(t, w, "v1/otherasset", "v1/otherassetrev", "zero-note", 1, "2026-06-01", t1,
				`{"id":"zero-note","kind":"note","name":"Settled Note","valuationUsd":{"currency":"USD","amount":"0.00"},"valuedAsOf":"2026-06-01"}`); err != nil {
				return err
			}
			// Unvalued crypto_custody with custody note (both valuationUsd and valuedAsOf omitted).
			if err := writeC1Dual(t, w, "v1/otherasset", "v1/otherassetrev", "vault-cold", 1, "2026-06-01", t1,
				`{"id":"vault-cold","kind":"crypto_custody","name":"Hardware Multisig","custodyNote":"2-of-3 hardware wallets in home safe and bank box"}`); err != nil {
				return err
			}
			// Archived (tombstoned) vehicle: current row deleted, 2 revision rows preserved.
			if err := writeC1Dual(t, w, "v1/otherasset", "v1/otherassetrev", "sold-car", 1, "2026-06-01", t1,
				`{"id":"sold-car","kind":"vehicle","name":"2021 Sedan","valuationUsd":{"currency":"USD","amount":"18500.00"},"valuedAsOf":"2026-06-01"}`); err != nil {
				return err
			}
			return TombstoneDual(w, DualWriteRequest{
				CurrentCollection:  "v1/otherasset",
				RevisionCollection: "v1/otherassetrev",
				EntityParts:        []string{"sold-car"},
				SchemaVersion:      1,
				Revision:           2,
				EffectiveAt:        "2026-06-02",
				RecordedAt:         t2,
			})
		}); err != nil {
			t.Fatal(err)
		}

		if err := mem.View(ctx, func(r household.Reader) error {
			counts, issues, err := VerifyReader(r, Version)
			if err != nil {
				return err
			}
			if len(issues) != 0 {
				t.Fatalf("unexpected issues on valid C3 store: %+v", issues)
			}
			if counts["other_asset"] != 3 || counts["other_asset_revision"] != 6 {
				t.Fatalf("unexpected C3 counts: %+v", counts)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("detects corrupt envelopes, bad revision keys, missing active current rows, zombie tombstones, and malformed payloads", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		if err := mem.Update(ctx, func(w household.Writer) error {
			// 1. Missing active current row: active rev in other_asset_revision without current row.
			orphanEnv := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":{"id":"orphan-asset","kind":"vehicle","name":"Orphan Car"}}`
			if err := w.Put(K("otherassetrev", "orphan-asset", FormatRevisionKey(1)), makeC1RowBytes(t, 1, orphanEnv)); err != nil {
				return err
			}

			// 2. Corrupt revision_key on other_asset_revision.
			badKeyEnv := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":{"id":"bad-key-asset","kind":"boat","name":"Bad Key Boat"}}`
			if err := w.Put(K("otherassetrev", "bad-key-asset", "not-20-digits"), makeC1RowBytes(t, 1, badKeyEnv)); err != nil {
				return err
			}

			// 3. Corrupt envelope JSON (schemaVersion=0, missing recordedAt).
			badEnv := `{"schemaVersion":0,"revision":"1","status":"active","effectiveAt":"2026-06-01","payload":{"id":"bad-env"}}`
			if err := w.Put(K("otherassetrev", "bad-env", FormatRevisionKey(1)), makeC1RowBytes(t, 1, badEnv)); err != nil {
				return err
			}

			// 4. Tombstoned latest revision with leftover current row.
			if err := writeC1Dual(t, w, "v1/otherasset", "v1/otherassetrev", "zombie-asset", 1, "2026-06-01", t1,
				`{"id":"zombie-asset","kind":"collectible","name":"Zombie Painting"}`); err != nil {
				return err
			}
			tombEnv := `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-06-02","recordedAt":"2026-06-02T12:00:00Z","payload":null}`
			if err := w.Put(K("otherassetrev", "zombie-asset", FormatRevisionKey(2)), makeC1RowBytes(t, 2, tombEnv)); err != nil {
				return err
			}

			// 5. Divergent current vs revision envelope_json.
			if err := writeC1Dual(t, w, "v1/otherasset", "v1/otherassetrev", "div-asset", 1, "2026-06-01", t1,
				`{"id":"div-asset","kind":"note","name":"Original Note"}`); err != nil {
				return err
			}
			tamperedEnv := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":{"id":"div-asset","kind":"note","name":"Tampered Note"}}`
			if err := w.Put(K("otherasset", "div-asset"), makeC1RowBytes(t, 1, tamperedEnv)); err != nil {
				return err
			}

			// 6. Invalid OtherAsset payload (bad kind, unpaired valuationUsd without valuedAsOf, unknown field, duplicate documentRefIds).
			return writeC1Dual(t, w, "v1/otherasset", "v1/otherassetrev", "bad-payload", 1, "2026-06-01", t1,
				`{"id":"bad-payload","kind":"spaceship","name":"Bad Asset","valuationUsd":{"currency":"USD","amount":"100.00"},"privateKey":"never","documentRefIds":["doc-1","doc-1"]}`)
		}); err != nil {
			t.Fatal(err)
		}

		var got []IntegrityIssue
		if err := mem.View(ctx, func(r household.Reader) error {
			var err error
			_, got, err = VerifyReader(r, Version)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		hasIssue := func(collection, key, code, field, target, targetKey string) bool {
			for _, g := range got {
				if g.Collection == collection && formatTargetKey(g.Key) == key && g.Code == code && g.Field == field && g.Target == target && g.TargetKey == targetKey {
					return true
				}
			}
			return false
		}
		required := []struct {
			collection, key, code, field, target, targetKey string
		}{
			{"other_asset_revision", "orphan-asset/00000000000000000001", "orphan_reference", "", "other_asset", "orphan-asset"},
			{"other_asset_revision", "bad-key-asset/not-20-digits", "invalid_key", "", "", ""},
			{"other_asset_revision", "bad-env/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"other_asset_revision", "zombie-asset/00000000000000000002", "tombstone_current_mismatch", "", "other_asset", "zombie-asset"},
			{"other_asset", "div-asset", "invalid_json", "envelope_json", "other_asset_revision", "div-asset/00000000000000000001"},
			{"other_asset", "bad-payload", "invalid_json", "kind", "", ""},
			{"other_asset", "bad-payload", "invalid_json", "valuedAsOf", "", ""},
			{"other_asset", "bad-payload", "invalid_json", "privateKey", "", ""},
			{"other_asset", "bad-payload", "invalid_json", "documentRefIds[1]", "", ""},
			{"other_asset_revision", "bad-payload/00000000000000000001", "invalid_json", "kind", "", ""},
		}
		for _, want := range required {
			if !hasIssue(want.collection, want.key, want.code, want.field, want.target, want.targetKey) {
				t.Fatalf("missing expected C3 issue %+v\nall got issues: %+v", want, got)
			}
		}
	})
}

func TestMigration17C4InsurancePolicyTablesAndConstraints(t *testing.T) {
	if !sqliteEnabled {
		t.Skip("SQLite disabled")
	}
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "pre-v17.sqlite")

	// Build a clean schema v16 database containing budget, C1, C2, and C3 rows.
	rawDB, err := connect(path, false)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 16; i++ {
		if _, err := rawDB.ExecContext(ctx, migrations[i]); err != nil {
			rawDB.Close()
			t.Fatalf("apply migration %d: %v", i+1, err)
		}
	}
	const sha1 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if _, err := rawDB.ExecContext(ctx, fmt.Sprintf(`
		INSERT INTO plan(id, revision, payload) VALUES('@cash', 'r1', '{"cash_cents":1007,"as_of":"2026-05-01"}');
		INSERT INTO household_entity(id, revision, envelope_json) VALUES('ren', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"ren","kind":"person","displayName":"Ren"}}');
		INSERT INTO household_entity_revision(id, revision_key, revision, envelope_json) VALUES('ren', '00000000000000000001', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"ren","kind":"person","displayName":"Ren"}}');
		INSERT INTO document_ref(id, revision, envelope_json) VALUES('deed-a', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"deed-a","kind":"deed","title":"Home Deed","uri":"file:///demo/home.pdf","sha256":"%s","effectiveDate":"2026-05-01","linkedRefs":[]}}');
		INSERT INTO document_ref_revision(id, revision_key, revision, envelope_json) VALUES('deed-a', '00000000000000000001', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"deed-a","kind":"deed","title":"Home Deed","uri":"file:///demo/home.pdf","sha256":"%s","effectiveDate":"2026-05-01","linkedRefs":[]}}');
		INSERT INTO other_asset(id, revision, envelope_json) VALUES('cedar-llc', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"cedar-llc","kind":"private_business","name":"Cedar Holdings LLC"}}');
		INSERT INTO other_asset_revision(id, revision_key, revision, envelope_json) VALUES('cedar-llc', '00000000000000000001', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"cedar-llc","kind":"private_business","name":"Cedar Holdings LLC"}}');
		PRAGMA application_id=%d;
		PRAGMA user_version=16;
	`, sha1, sha1, applicationID)); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	// Read-only pre-upgrade inspection reports v16 and 39 collections without mutating file.
	preVerify, err := Verify(ctx, path)
	if err != nil {
		t.Fatalf("pre-upgrade Verify: %v", err)
	}
	if preVerify.SchemaVersion != 16 || len(preVerify.Records) != 39 {
		t.Fatalf("pre-upgrade Verify = (v%d, %d cols), want (v16, 39 cols)", preVerify.SchemaVersion, len(preVerify.Records))
	}

	// Open upgrades cleanly to storage.Version (17) with empty insurance_policy tables and preserves prior rows.
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open v16->v%d: %v", Version, err)
	}
	defer db.Close()
	var ver int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil || ver != Version {
		t.Fatalf("upgraded user_version = (%d, %v), want %d", ver, err, Version)
	}

	postVerify, err := Verify(ctx, path)
	if err != nil {
		t.Fatalf("post-upgrade Verify: %v", err)
	}
	if postVerify.SchemaVersion != Version || len(postVerify.Records) != 77 {
		t.Fatalf("post-upgrade Verify = (v%d, %d cols), want (v%d, 77 cols)", postVerify.SchemaVersion, len(postVerify.Records), Version)
	}
	for _, col := range []string{"insurance_policy", "insurance_policy_revision"} {
		if postVerify.Records[col] != 0 {
			t.Fatalf("initial %s count = %d, want 0", col, postVerify.Records[col])
		}
	}
	if postVerify.Records["plan"] != 1 || postVerify.Records["household_entity"] != 1 || postVerify.Records["document_ref"] != 1 || postVerify.Records["other_asset"] != 1 {
		t.Fatalf("upgrade altered pre-v17 counts: %+v", postVerify.Records)
	}

	// Verify STRICT, CHECK (revision > 0), CHECK (json_valid(envelope_json)), and no ON DELETE CASCADE.
	if _, err := db.ExecContext(ctx, `INSERT INTO insurance_policy(id, revision, envelope_json) VALUES('bad', 0, '{}')`); err == nil {
		t.Fatal("insurance_policy accepted revision=0")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO insurance_policy(id, revision, envelope_json) VALUES('bad', 1, 'not-json')`); err == nil {
		t.Fatal("insurance_policy accepted invalid JSON")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO insurance_policy(id, revision, envelope_json) VALUES('bad', 'bad-int', '{}')`); err == nil {
		t.Fatal("insurance_policy violated STRICT integer check")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO insurance_policy_revision(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000000', 0, '{}')`); err == nil {
		t.Fatal("insurance_policy_revision accepted revision=0")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO insurance_policy_revision(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 1, 'not-json')`); err == nil {
		t.Fatal("insurance_policy_revision accepted invalid JSON")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO insurance_policy_revision(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 'bad-int', '{}')`); err == nil {
		t.Fatal("insurance_policy_revision violated STRICT integer check")
	}

	// DELETE on current row must preserve revision history (no ON DELETE CASCADE).
	if _, err := db.ExecContext(ctx, `INSERT INTO insurance_policy(id, revision, envelope_json) VALUES('keep-hist', 1, '{}')`); err != nil {
		t.Fatalf("insert insurance_policy: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO insurance_policy_revision(id, revision_key, revision, envelope_json) VALUES('keep-hist', '00000000000000000001', 1, '{}')`); err != nil {
		t.Fatalf("insert insurance_policy_revision: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM insurance_policy WHERE id='keep-hist'`); err != nil {
		t.Fatalf("delete insurance_policy: %v", err)
	}
	var remaining int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM insurance_policy_revision WHERE id='keep-hist'`).Scan(&remaining); err != nil || remaining != 1 {
		t.Fatalf("deleting insurance_policy cascaded to insurance_policy_revision: remaining=%d err=%v", remaining, err)
	}
}

func TestVerifyReaderC4InsurancePolicyIntegrity(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)

	t.Run("accepts active, superseded, employerSponsored true/false, zero-deductible, and tombstoned InsurancePolicy records", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		if err := mem.Update(ctx, func(w household.Writer) error {
			// Active term_life superseded from rev 1 to rev 2 with primary + contingent beneficiaries totaling 10000 bps.
			if err := writeC1Dual(t, w, "v1/insurancepolicy", "v1/insurancepolicyrev", "pol-term-1", 1, "2026-06-01", t1,
				`{"id":"pol-term-1","kind":"term_life","carrier":"Synthetic Mutual Life","policyNumber":"POL-TERM-100","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","linkedExpenseId":"exp-life","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"1450.25"},"renewalDate":"2026-10-01","termEndDate":"2041-10-01","beneficiaries":{"primary":[{"entityId":"casey","bps":4000},{"entityId":"jordan","bps":6000}],"contingent":[{"entityId":"trust-family","bps":10000}]},"documentRefIds":["doc-dec-1"]}`); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/insurancepolicy", "v1/insurancepolicyrev", "pol-term-1", 2, "2026-06-02", t2,
				`{"id":"pol-term-1","kind":"term_life","carrier":"Synthetic Mutual Life","policyNumber":"POL-TERM-100","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"trust-family","linkedExpenseId":"exp-life","coverageAmount":{"currency":"USD","amount":"1250000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"1625.50"},"renewalDate":"2026-10-01","termEndDate":"2041-10-01","beneficiaries":{"primary":[{"entityId":"casey","bps":4000},{"entityId":"jordan","bps":6000}]},"documentRefIds":["doc-dec-1","doc-dec-2"]}`); err != nil {
				return err
			}
			// Active employer-sponsored group disability policy ($0.00 annualPremium and deductible).
			if err := writeC1Dual(t, w, "v1/insurancepolicy", "v1/insurancepolicyrev", "pol-group-ltd", 1, "2026-06-01", t1,
				`{"id":"pol-group-ltd","kind":"disability","carrier":"Synthetic Group Benefits","policyNumber":"GRP-LTD-88","employerSponsored":true,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"180000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"0.00"},"renewalDate":"2027-01-01"}`); err != nil {
				return err
			}
			// Active perm_life (no termEndDate) and home policy linked to property:primary-home.
			if err := writeC1Dual(t, w, "v1/insurancepolicy", "v1/insurancepolicyrev", "pol-perm-1", 1, "2026-06-01", t1,
				`{"id":"pol-perm-1","kind":"perm_life","carrier":"Synthetic Whole Life","policyNumber":"WL-77","employerSponsored":false,"insuredEntityId":"jordan","ownerEntityId":"jordan","coverageAmount":{"currency":"USD","amount":"250000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"4200.00"},"renewalDate":"2026-12-01"}`); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/insurancepolicy", "v1/insurancepolicyrev", "pol-home-1", 1, "2026-06-01", t1,
				`{"id":"pol-home-1","kind":"home","carrier":"Synthetic Property Mutual","policyNumber":"HO-300","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","linkedAssetRef":"property:primary-home","coverageAmount":{"currency":"USD","amount":"850000.00"},"deductible":{"currency":"USD","amount":"2500.00"},"annualPremium":{"currency":"USD","amount":"2150.75"},"renewalDate":"2026-09-15"}`); err != nil {
				return err
			}
			// Archived (tombstoned) auto policy: current row deleted, 2 revision rows preserved.
			if err := writeC1Dual(t, w, "v1/insurancepolicy", "v1/insurancepolicyrev", "pol-old-auto", 1, "2026-06-01", t1,
				`{"id":"pol-old-auto","kind":"auto","carrier":"Synthetic Auto Mutual","policyNumber":"AU-90","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"300000.00"},"deductible":{"currency":"USD","amount":"1000.00"},"annualPremium":{"currency":"USD","amount":"1400.00"},"renewalDate":"2026-08-01"}`); err != nil {
				return err
			}
			return TombstoneDual(w, DualWriteRequest{
				CurrentCollection:  "v1/insurancepolicy",
				RevisionCollection: "v1/insurancepolicyrev",
				EntityParts:        []string{"pol-old-auto"},
				SchemaVersion:      1,
				Revision:           2,
				EffectiveAt:        "2026-06-02",
				RecordedAt:         t2,
			})
		}); err != nil {
			t.Fatal(err)
		}

		if err := mem.View(ctx, func(r household.Reader) error {
			counts, issues, err := VerifyReader(r, Version)
			if err != nil {
				return err
			}
			if len(issues) != 0 {
				t.Fatalf("unexpected issues on valid C4 store: %+v", issues)
			}
			if counts["insurance_policy"] != 4 || counts["insurance_policy_revision"] != 7 {
				t.Fatalf("unexpected C4 counts: %+v", counts)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("detects orphan revisions, bad keys, tombstone divergence, future schemaVersion, and malformed InsurancePolicy payloads", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		if err := mem.Update(ctx, func(w household.Writer) error {
			validHomePayload := `{"id":"orphan-pol","kind":"home","carrier":"Carrier","policyNumber":"P-1","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"500000.00"},"deductible":{"currency":"USD","amount":"1000.00"},"annualPremium":{"currency":"USD","amount":"1200.00"},"renewalDate":"2026-10-01"}`
			// 1. Orphan revision without current row.
			orphanEnv := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":` + validHomePayload + `}`
			if err := w.Put(K("insurancepolicyrev", "orphan-pol", FormatRevisionKey(1)), makeC1RowBytes(t, 1, orphanEnv)); err != nil {
				return err
			}

			// 2. Corrupt non-%020d revision_key.
			badKeyEnv := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":{"id":"bad-key-pol","kind":"auto","carrier":"Carrier","policyNumber":"P-2","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"100000.00"},"deductible":{"currency":"USD","amount":"500.00"},"annualPremium":{"currency":"USD","amount":"900.00"},"renewalDate":"2026-10-01"}}`
			if err := w.Put(K("insurancepolicyrev", "bad-key-pol", "not-20-digits"), makeC1RowBytes(t, 1, badKeyEnv)); err != nil {
				return err
			}

			// 3. Tombstoned latest revision with leftover current row.
			if err := writeC1Dual(t, w, "v1/insurancepolicy", "v1/insurancepolicyrev", "zombie-pol", 1, "2026-06-01", t1,
				`{"id":"zombie-pol","kind":"umbrella","carrier":"Carrier","policyNumber":"P-3","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"2000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"450.00"},"renewalDate":"2026-10-01"}`); err != nil {
				return err
			}
			tombEnv := `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-06-02","recordedAt":"2026-06-02T12:00:00Z","payload":null}`
			if err := w.Put(K("insurancepolicyrev", "zombie-pol", FormatRevisionKey(2)), makeC1RowBytes(t, 2, tombEnv)); err != nil {
				return err
			}

			// 4. Divergent current vs revision envelope_json.
			if err := writeC1Dual(t, w, "v1/insurancepolicy", "v1/insurancepolicyrev", "div-pol", 1, "2026-06-01", t1,
				`{"id":"div-pol","kind":"umbrella","carrier":"Carrier A","policyNumber":"P-4","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"300.00"},"renewalDate":"2026-10-01"}`); err != nil {
				return err
			}
			tamperedEnv := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":{"id":"div-pol","kind":"umbrella","carrier":"Carrier Tampered","policyNumber":"P-4","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"300.00"},"renewalDate":"2026-10-01"}}`
			if err := w.Put(K("insurancepolicy", "div-pol"), makeC1RowBytes(t, 1, tamperedEnv)); err != nil {
				return err
			}

			// 5. Unsupported future schemaVersion=2 on active current + revision rows.
			futureEnv := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":{"id":"future-pol"}}`
			if err := w.Put(K("insurancepolicy", "future-pol"), makeC1RowBytes(t, 1, futureEnv)); err != nil {
				return err
			}
			if err := w.Put(K("insurancepolicyrev", "future-pol", FormatRevisionKey(1)), makeC1RowBytes(t, 1, futureEnv)); err != nil {
				return err
			}

			// 6. Invalid term_life payload: missing employerSponsored, missing termEndDate, $0.00 coverageAmount, bad beneficiaries sum (9000 bps), unknown field, duplicate docRefIds.
			if err := writeC1Dual(t, w, "v1/insurancepolicy", "v1/insurancepolicyrev", "bad-term", 1, "2026-06-01", t1,
				`{"id":"bad-term","kind":"term_life","carrier":"Carrier","policyNumber":"P-5","insuredEntityId":"alex","ownerEntityId":"alex","linkedAssetRef":"policy:self","coverageAmount":{"currency":"USD","amount":"0.00"},"deductible":{"currency":"USD","amount":"-1.00"},"annualPremium":{"currency":"USD","amount":"100.00"},"renewalDate":"2026-10-01","beneficiaries":{"primary":[{"entityId":"jordan","bps":9000}]},"documentRefIds":["doc-1","doc-1"],"extraField":"nope"}`); err != nil {
				return err
			}

			// 7. Invalid perm_life payload: termEndDate must be omitted for perm_life.
			return writeC1Dual(t, w, "v1/insurancepolicy", "v1/insurancepolicyrev", "bad-perm", 1, "2026-06-01", t1,
				`{"id":"bad-perm","kind":"perm_life","carrier":"Carrier","policyNumber":"P-6","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"500000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"5000.00"},"renewalDate":"2026-10-01","termEndDate":"2040-10-01"}`)
		}); err != nil {
			t.Fatal(err)
		}

		var got []IntegrityIssue
		if err := mem.View(ctx, func(r household.Reader) error {
			var err error
			_, got, err = VerifyReader(r, Version)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		hasIssue := func(collection, key, code, field, target, targetKey string) bool {
			for _, g := range got {
				if g.Collection == collection && formatTargetKey(g.Key) == key && g.Code == code && g.Field == field && g.Target == target && g.TargetKey == targetKey {
					return true
				}
			}
			return false
		}
		required := []struct {
			collection, key, code, field, target, targetKey string
		}{
			{"insurance_policy_revision", "orphan-pol/00000000000000000001", "orphan_reference", "", "insurance_policy", "orphan-pol"},
			{"insurance_policy_revision", "bad-key-pol/not-20-digits", "invalid_key", "", "", ""},
			{"insurance_policy_revision", "zombie-pol/00000000000000000002", "tombstone_current_mismatch", "", "insurance_policy", "zombie-pol"},
			{"insurance_policy", "div-pol", "invalid_json", "envelope_json", "insurance_policy_revision", "div-pol/00000000000000000001"},
			{"insurance_policy", "future-pol", "invalid_json", "envelope_json", "", ""},
			{"insurance_policy_revision", "future-pol/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"insurance_policy", "bad-term", "invalid_json", "employerSponsored", "", ""},
			{"insurance_policy", "bad-term", "invalid_json", "linkedAssetRef", "", ""},
			{"insurance_policy", "bad-term", "invalid_json", "coverageAmount", "", ""},
			{"insurance_policy", "bad-term", "invalid_json", "deductible", "", ""},
			{"insurance_policy", "bad-term", "invalid_json", "termEndDate", "", ""},
			{"insurance_policy", "bad-term", "invalid_json", "beneficiaries.primary", "", ""},
			{"insurance_policy", "bad-term", "invalid_json", "documentRefIds[1]", "", ""},
			{"insurance_policy", "bad-term", "invalid_json", "extraField", "", ""},
			{"insurance_policy_revision", "bad-term/00000000000000000001", "invalid_json", "employerSponsored", "", ""},
			{"insurance_policy", "bad-perm", "invalid_json", "termEndDate", "", ""},
			{"insurance_policy_revision", "bad-perm/00000000000000000001", "invalid_json", "termEndDate", "", ""},
		}
		for _, want := range required {
			if !hasIssue(want.collection, want.key, want.code, want.field, want.target, want.targetKey) {
				t.Fatalf("missing expected C4 issue %+v\nall got issues: %+v", want, got)
			}
		}
	})
}

func TestUpgradeV17ToV18HouseholdMandateDualTablesAndCheckConstraints(t *testing.T) {
	if !sqliteEnabled {
		t.Skip("SQLite disabled")
	}
	ctx := t.Context()

	// Exercise upgrades from v1, v5, and v17 SQLite databases to v18.
	for _, startVer := range []int{1, 5, 17} {
		t.Run(fmt.Sprintf("from_v%d", startVer), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), fmt.Sprintf("pre-v18-from-v%d.sqlite", startVer))
			rawDB, err := connect(path, false)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < startVer; i++ {
				if _, err := rawDB.ExecContext(ctx, migrations[i]); err != nil {
					rawDB.Close()
					t.Fatalf("apply migration %d: %v", i+1, err)
				}
			}
			if _, err := rawDB.ExecContext(ctx, fmt.Sprintf(`
				INSERT INTO plan(id, revision, payload) VALUES('@cash', 'r1', '{"cash_cents":1007,"as_of":"2026-06-01"}');
				PRAGMA application_id=%d;
				PRAGMA user_version=%d;
			`, applicationID, startVer)); err != nil {
				rawDB.Close()
				t.Fatal(err)
			}
			if startVer == 17 {
				if _, err := rawDB.ExecContext(ctx, `
					INSERT INTO insurance_policy(id, revision, envelope_json) VALUES('pol-1', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":{"id":"pol-1","kind":"umbrella","carrier":"Synthetic Excess","policyNumber":"UMB-1","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"400.00"},"renewalDate":"2026-10-01"}}');
					INSERT INTO insurance_policy_revision(id, revision_key, revision, envelope_json) VALUES('pol-1', '00000000000000000001', 1, '{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":{"id":"pol-1","kind":"umbrella","carrier":"Synthetic Excess","policyNumber":"UMB-1","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"400.00"},"renewalDate":"2026-10-01"}}');
				`); err != nil {
					rawDB.Close()
					t.Fatal(err)
				}
			}
			if err := rawDB.Close(); err != nil {
				t.Fatal(err)
			}

			preVerify, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("pre-upgrade Verify(v%d): %v", startVer, err)
			}
			if preVerify.SchemaVersion != startVer {
				t.Fatalf("pre-upgrade SchemaVersion = %d, want %d", preVerify.SchemaVersion, startVer)
			}
			if startVer == 17 && len(preVerify.Records) != 41 {
				t.Fatalf("pre-upgrade v17 Verify cols = %d, want 41", len(preVerify.Records))
			}

			db, err := Open(ctx, path)
			if err != nil {
				t.Fatalf("Open v%d->v%d: %v", startVer, Version, err)
			}
			defer db.Close()

			var ver int
			if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil || ver != Version {
				t.Fatalf("upgraded user_version = (%d, %v), want %d", ver, err, Version)
			}
			postVerify, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("post-upgrade Verify: %v", err)
			}
			if postVerify.SchemaVersion != Version || len(postVerify.Records) != 77 {
				t.Fatalf("post-upgrade Verify = (v%d, %d cols), want (v%d, 77 cols)", postVerify.SchemaVersion, len(postVerify.Records), Version)
			}
			for _, col := range []string{"household_mandate", "household_mandate_revision"} {
				if postVerify.Records[col] != 0 {
					t.Fatalf("initial %s count = %d, want 0", col, postVerify.Records[col])
				}
			}
			if postVerify.Records["plan"] != 1 {
				t.Fatalf("upgrade altered plan count: %+v", postVerify.Records)
			}
			if startVer == 17 && (postVerify.Records["insurance_policy"] != 1 || postVerify.Records["insurance_policy_revision"] != 1) {
				t.Fatalf("upgrade altered v17 insurance_policy counts: %+v", postVerify.Records)
			}

			if startVer != 17 {
				return
			}

			// Verify CHECK (id = 'default'), STRICT, CHECK (revision > 0), CHECK (json_valid(envelope_json)), and no ON DELETE CASCADE.
			badInserts := []struct {
				label string
				sql   string
			}{
				{"current non-singleton id", `INSERT INTO household_mandate(id, revision, envelope_json) VALUES('other', 1, '{}')`},
				{"current revision=0", `INSERT INTO household_mandate(id, revision, envelope_json) VALUES('default', 0, '{}')`},
				{"current invalid json", `INSERT INTO household_mandate(id, revision, envelope_json) VALUES('default', 1, 'not-json')`},
				{"current STRICT int", `INSERT INTO household_mandate(id, revision, envelope_json) VALUES('default', 'bad-int', '{}')`},
				{"revision non-singleton id", `INSERT INTO household_mandate_revision(id, revision_key, revision, envelope_json) VALUES('other', '00000000000000000001', 1, '{}')`},
				{"revision revision=0", `INSERT INTO household_mandate_revision(id, revision_key, revision, envelope_json) VALUES('default', '00000000000000000000', 0, '{}')`},
				{"revision invalid json", `INSERT INTO household_mandate_revision(id, revision_key, revision, envelope_json) VALUES('default', '00000000000000000001', 1, 'not-json')`},
				{"revision STRICT int", `INSERT INTO household_mandate_revision(id, revision_key, revision, envelope_json) VALUES('default', '00000000000000000001', 'bad-int', '{}')`},
			}
			for _, tc := range badInserts {
				if _, err := db.ExecContext(ctx, tc.sql); err == nil {
					t.Fatalf("expected SQLite constraint failure for %s", tc.label)
				}
			}

			// DELETE on current row must preserve revision history (no ON DELETE CASCADE).
			if _, err := db.ExecContext(ctx, `INSERT INTO household_mandate(id, revision, envelope_json) VALUES('default', 1, '{}')`); err != nil {
				t.Fatalf("insert household_mandate: %v", err)
			}
			if _, err := db.ExecContext(ctx, `INSERT INTO household_mandate_revision(id, revision_key, revision, envelope_json) VALUES('default', '00000000000000000001', 1, '{}')`); err != nil {
				t.Fatalf("insert household_mandate_revision: %v", err)
			}
			if _, err := db.ExecContext(ctx, `DELETE FROM household_mandate WHERE id='default'`); err != nil {
				t.Fatalf("delete household_mandate: %v", err)
			}
			var remaining int
			if err := db.QueryRowContext(ctx, `SELECT count(*) FROM household_mandate_revision WHERE id='default'`).Scan(&remaining); err != nil || remaining != 1 {
				t.Fatalf("deleting household_mandate cascaded to household_mandate_revision: remaining=%d err=%v", remaining, err)
			}
		})
	}
}

func TestVerifyReaderC5HouseholdMandateIntegrity(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)

	validPayloadRev1 := `{"cashReserveFloor":{"currency":"USD","amount":"25000.00"},"cashReserveTarget":{"currency":"USD","amount":"40000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"2500.00"},"allocationTargets":[{"assetClass":"bonds","targetBps":3000,"bandBps":500},{"assetClass":"us_equity","targetBps":7000,"bandBps":500}],"maxSingleStockBps":1000,"minUmbrellaCoverageRatioBps":10000,"taxPriorityOrder":["emergency_cash","401k_match","hsa","taxable_brokerage"],"alertMaterialityUsd":{"currency":"USD","amount":"500.00"},"familyPriorities":[]}`
	validPayloadRev2 := `{"cashReserveFloor":{"currency":"USD","amount":"30000.00"},"cashReserveTarget":{"currency":"USD","amount":"50000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"3000.00"},"allocationTargets":[{"assetClass":"bonds","targetBps":2000,"bandBps":0},{"assetClass":"cash","targetBps":0,"bandBps":250},{"assetClass":"intl_equity","targetBps":2000,"bandBps":400},{"assetClass":"us_equity","targetBps":6000,"bandBps":500}],"maxSingleStockBps":1000,"minUmbrellaCoverageRatioBps":0,"taxPriorityOrder":["emergency_cash","high_interest_debt","401k_match","hsa","roth_ira","401k_max","529","taxable_brokerage"],"alertMaterialityUsd":{"currency":"USD","amount":"0.00"},"familyPriorities":["Keep six months of runway","Fund college savings"]}`

	t.Run("accepts active, superseded, and tombstoned singleton HouseholdMandate records", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		if err := mem.Update(ctx, func(w household.Writer) error {
			if err := writeC1Dual(t, w, "v1/householdmandate", "v1/householdmandaterev", "default", 1, "2026-06-01", t1, validPayloadRev1); err != nil {
				return err
			}
			return writeC1Dual(t, w, "v1/householdmandate", "v1/householdmandaterev", "default", 2, "2026-06-02", t2, validPayloadRev2)
		}); err != nil {
			t.Fatal(err)
		}
		if err := mem.View(ctx, func(r household.Reader) error {
			counts, issues, err := VerifyReader(r, Version)
			if err != nil {
				return err
			}
			if len(issues) != 0 {
				t.Fatalf("unexpected issues on valid active C5 store: %+v", issues)
			}
			if counts["household_mandate"] != 1 || counts["household_mandate_revision"] != 2 {
				t.Fatalf("unexpected active C5 counts: %+v", counts)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// Tombstone rev 3 removes current row while preserving 3 revisions.
		if err := mem.Update(ctx, func(w household.Writer) error {
			return TombstoneDual(w, DualWriteRequest{
				CurrentCollection:  "v1/householdmandate",
				RevisionCollection: "v1/householdmandaterev",
				EntityParts:        []string{"default"},
				SchemaVersion:      1,
				Revision:           3,
				EffectiveAt:        "2026-06-03",
				RecordedAt:         t3,
			})
		}); err != nil {
			t.Fatal(err)
		}
		if err := mem.View(ctx, func(r household.Reader) error {
			counts, issues, err := VerifyReader(r, Version)
			if err != nil {
				return err
			}
			if len(issues) != 0 {
				t.Fatalf("unexpected issues on tombstoned C5 store: %+v", issues)
			}
			if counts["household_mandate"] != 0 || counts["household_mandate_revision"] != 3 {
				t.Fatalf("unexpected tombstoned C5 counts: %+v", counts)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("detects non-singleton keys, orphan revisions, zombie current rows, divergence, future schemaVersion, and invalid payloads", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		if err := mem.Update(ctx, func(w household.Writer) error {
			// 1. Non-singleton key in both current and revision collections.
			if err := writeC1Dual(t, w, "v1/householdmandate", "v1/householdmandaterev", "custom-id", 1, "2026-06-01", t1, validPayloadRev1); err != nil {
				return err
			}

			// 2. Orphan active revision without current row.
			orphanEnv := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":` + validPayloadRev1 + `}`
			if err := w.Put(K("householdmandaterev", "orphan-key", FormatRevisionKey(1)), makeC1RowBytes(t, 1, orphanEnv)); err != nil {
				return err
			}

			// 3. Zombie current row: tombstoned rev 2 while current rev 1 remains.
			if err := writeC1Dual(t, w, "v1/householdmandate", "v1/householdmandaterev", "default", 1, "2026-06-01", t1, validPayloadRev1); err != nil {
				return err
			}
			tombEnv := `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-06-02","recordedAt":"2026-06-02T12:00:00Z","payload":null}`
			if err := w.Put(K("householdmandaterev", "default", FormatRevisionKey(2)), makeC1RowBytes(t, 2, tombEnv)); err != nil {
				return err
			}

			// 4. Future schemaVersion=2 on active current + revision rows.
			futureEnv := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":{}}`
			if err := w.Put(K("householdmandate", "future-id"), makeC1RowBytes(t, 1, futureEnv)); err != nil {
				return err
			}
			if err := w.Put(K("householdmandaterev", "future-id", FormatRevisionKey(1)), makeC1RowBytes(t, 1, futureEnv)); err != nil {
				return err
			}

			// 5. Malformed payload: target < floor, bad bps sum (9500), bad assetClass, bad taxPriorityOrder token, out-of-range maxSingleStockBps & minUmbrellaCoverageRatioBps, null familyPriorities, unknown field.
			badPayload := `{"cashReserveFloor":{"currency":"USD","amount":"50000.00"},"cashReserveTarget":{"currency":"USD","amount":"25000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"2500.00"},"allocationTargets":[{"assetClass":"crypto","targetBps":5000,"bandBps":500},{"assetClass":"us_equity","targetBps":4500,"bandBps":500}],"maxSingleStockBps":0,"minUmbrellaCoverageRatioBps":100001,"taxPriorityOrder":["emergency_cash","bogus_bucket"],"alertMaterialityUsd":{"currency":"USD","amount":"500.00"},"familyPriorities":null,"unknownField":true}`
			return writeC1Dual(t, w, "v1/householdmandate", "v1/householdmandaterev", "bad-payload", 1, "2026-06-01", t1, badPayload)
		}); err != nil {
			t.Fatal(err)
		}

		var got []IntegrityIssue
		if err := mem.View(ctx, func(r household.Reader) error {
			var err error
			_, got, err = VerifyReader(r, Version)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		hasIssue := func(collection, key, code, field, target, targetKey string) bool {
			for _, g := range got {
				if g.Collection == collection && formatTargetKey(g.Key) == key && g.Code == code && g.Field == field && g.Target == target && g.TargetKey == targetKey {
					return true
				}
			}
			return false
		}
		required := []struct {
			collection, key, code, field, target, targetKey string
		}{
			{"household_mandate", "custom-id", "invalid_key", "", "", ""},
			{"household_mandate_revision", "custom-id/00000000000000000001", "invalid_key", "", "", ""},
			{"household_mandate_revision", "orphan-key/00000000000000000001", "orphan_reference", "", "household_mandate", "orphan-key"},
			{"household_mandate_revision", "default/00000000000000000002", "tombstone_current_mismatch", "", "household_mandate", "default"},
			{"household_mandate", "future-id", "invalid_json", "envelope_json", "", ""},
			{"household_mandate_revision", "future-id/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"household_mandate", "bad-payload", "invalid_json", "cashReserveTarget", "", ""},
			{"household_mandate", "bad-payload", "invalid_json", "allocationTargets[0].assetClass", "", ""},
			{"household_mandate", "bad-payload", "invalid_json", "allocationTargets", "", ""},
			{"household_mandate", "bad-payload", "invalid_json", "maxSingleStockBps", "", ""},
			{"household_mandate", "bad-payload", "invalid_json", "minUmbrellaCoverageRatioBps", "", ""},
			{"household_mandate", "bad-payload", "invalid_json", "taxPriorityOrder[1]", "", ""},
			{"household_mandate", "bad-payload", "invalid_json", "familyPriorities", "", ""},
			{"household_mandate", "bad-payload", "invalid_json", "unknownField", "", ""},
			{"household_mandate_revision", "bad-payload/00000000000000000001", "invalid_json", "allocationTargets", "", ""},
		}
		for _, want := range required {
			if !hasIssue(want.collection, want.key, want.code, want.field, want.target, want.targetKey) {
				t.Fatalf("missing expected C5 issue %+v\nall got issues: %+v", want, got)
			}
		}
	})
}

func TestUpgradeV18ToV19C6GovernanceDualTablesAndCheckConstraints(t *testing.T) {
	if !sqliteEnabled {
		t.Skip("requires SQLite build")
	}
	ctx := t.Context()

	// Exercise upgrades from v1, v5, and v18 SQLite databases to v19.
	for _, startVer := range []int{1, 5, 18} {
		t.Run(fmt.Sprintf("from_v%d", startVer), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), fmt.Sprintf("pre-v19-from-v%d.sqlite", startVer))
			rawDB, err := connect(path, false)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < startVer; i++ {
				if _, err := rawDB.ExecContext(ctx, migrations[i]); err != nil {
					rawDB.Close()
					t.Fatalf("apply migration %d: %v", i+1, err)
				}
			}
			if _, err := rawDB.ExecContext(ctx, fmt.Sprintf(`
				INSERT INTO plan(id, revision, payload) VALUES('@cash', 'r1', '{"cash_cents":1007,"as_of":"2026-06-01"}');
				PRAGMA application_id=%d;
				PRAGMA user_version=%d;
			`, applicationID, startVer)); err != nil {
				rawDB.Close()
				t.Fatal(err)
			}
			if startVer == 18 {
				mandateEnv := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":{"cashReserveFloor":{"currency":"USD","amount":"25000.00"},"cashReserveTarget":{"currency":"USD","amount":"40000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"2500.00"},"allocationTargets":[{"assetClass":"bonds","targetBps":3000,"bandBps":500},{"assetClass":"us_equity","targetBps":7000,"bandBps":500}],"maxSingleStockBps":1000,"minUmbrellaCoverageRatioBps":10000,"taxPriorityOrder":["emergency_cash","401k_match","hsa","taxable_brokerage"],"alertMaterialityUsd":{"currency":"USD","amount":"500.00"},"familyPriorities":[]}}`
				if _, err := rawDB.ExecContext(ctx, `
					INSERT INTO household_mandate(id, revision, envelope_json) VALUES('default', 1, ?);
					INSERT INTO household_mandate_revision(id, revision_key, revision, envelope_json) VALUES('default', '00000000000000000001', 1, ?);
				`, mandateEnv, mandateEnv); err != nil {
					rawDB.Close()
					t.Fatal(err)
				}
			}
			if err := rawDB.Close(); err != nil {
				t.Fatal(err)
			}

			preVerify, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("pre-upgrade Verify(v%d): %v", startVer, err)
			}
			if preVerify.SchemaVersion != startVer {
				t.Fatalf("pre-upgrade SchemaVersion = %d, want %d", preVerify.SchemaVersion, startVer)
			}
			if startVer == 18 && len(preVerify.Records) != 43 {
				t.Fatalf("pre-upgrade v18 Verify cols = %d, want 43", len(preVerify.Records))
			}

			db, err := Open(ctx, path)
			if err != nil {
				t.Fatalf("Open v%d->v%d: %v", startVer, Version, err)
			}
			defer db.Close()

			var ver int
			if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil || ver != Version {
				t.Fatalf("upgraded user_version = (%d, %v), want %d", ver, err, Version)
			}
			postVerify, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("post-upgrade Verify: %v", err)
			}
			if postVerify.SchemaVersion != Version || len(postVerify.Records) != 77 {
				t.Fatalf("post-upgrade Verify = (v%d, %d cols), want (v%d, 77 cols)", postVerify.SchemaVersion, len(postVerify.Records), Version)
			}
			for _, col := range []string{
				"change_proposal", "change_proposal_revision",
				"decision_record", "decision_record_revision",
				"exception_state", "exception_state_revision",
			} {
				if postVerify.Records[col] != 0 {
					t.Fatalf("initial %s count = %d, want 0", col, postVerify.Records[col])
				}
			}
			if postVerify.Records["plan"] != 1 {
				t.Fatalf("upgrade altered plan count: %+v", postVerify.Records)
			}
			var cashPayload string
			if err := db.QueryRowContext(ctx, `SELECT payload FROM plan WHERE id='@cash'`).Scan(&cashPayload); err != nil || cashPayload != `{"cash_cents":1007,"as_of":"2026-06-01"}` {
				t.Fatalf("upgrade altered historical @cash row: (%q, %v)", cashPayload, err)
			}
			if startVer == 18 && (postVerify.Records["household_mandate"] != 1 || postVerify.Records["household_mandate_revision"] != 1) {
				t.Fatalf("upgrade altered v18 household_mandate counts: %+v", postVerify.Records)
			}

			if startVer != 18 {
				return
			}

			// Verify STRICT typing, CHECK (revision > 0), CHECK (json_valid(envelope_json)), and no ON DELETE CASCADE on all 6 C6 tables.
			for _, pair := range [][2]string{
				{"change_proposal", "change_proposal_revision"},
				{"decision_record", "decision_record_revision"},
				{"exception_state", "exception_state_revision"},
			} {
				curTbl, revTbl := pair[0], pair[1]
				badInserts := []struct {
					label string
					sql   string
				}{
					{curTbl + " revision=0", fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES('rec-1', 0, '{}')`, curTbl)},
					{curTbl + " invalid json", fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES('rec-1', 1, 'not-json')`, curTbl)},
					{curTbl + " STRICT int", fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES('rec-1', 'bad-int', '{}')`, curTbl)},
					{revTbl + " revision=0", fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES('rec-1', '00000000000000000000', 0, '{}')`, revTbl)},
					{revTbl + " invalid json", fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES('rec-1', '00000000000000000001', 1, 'not-json')`, revTbl)},
					{revTbl + " STRICT int", fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES('rec-1', '00000000000000000001', 'bad-int', '{}')`, revTbl)},
				}
				for _, tc := range badInserts {
					if _, err := db.ExecContext(ctx, tc.sql); err == nil {
						t.Fatalf("expected SQLite constraint failure for %s", tc.label)
					}
				}

				if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES('rec-1', 1, '{}')`, curTbl)); err != nil {
					t.Fatalf("insert %s: %v", curTbl, err)
				}
				if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES('rec-1', '00000000000000000001', 1, '{}')`, revTbl)); err != nil {
					t.Fatalf("insert %s: %v", revTbl, err)
				}
				if _, err := db.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id='rec-1'`, curTbl)); err != nil {
					t.Fatalf("delete %s: %v", curTbl, err)
				}
				var remaining int
				if err := db.QueryRowContext(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE id='rec-1'`, revTbl)).Scan(&remaining); err != nil || remaining != 1 {
					t.Fatalf("deleting %s cascaded to %s: remaining=%d err=%v", curTbl, revTbl, remaining, err)
				}
			}
		})
	}
}

func TestVerifyReaderC6GovernanceIntegrity(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)

	validPropPending := `{"id":"prop-1","status":"pending","title":"Stage trustee entity","summary":"Extracted from trust schedule","sourceDocumentRefId":"trust-2026","proposedBy":"mcp-assistant","proposedAt":"2026-06-01T12:00:00Z","effectiveAt":"2026-06-01","operations":[{"op":"save-household-entity","targetRef":{"domain":"household-entity","keyParts":["alex"]},"payload":{"id":"alex","kind":"person","displayName":"Alex"}}]}`
	validPropCommitted := `{"id":"prop-1","status":"committed","title":"Stage trustee entity","proposedBy":"mcp-assistant","proposedAt":"2026-06-01T12:00:00Z","effectiveAt":"2026-06-01","operations":[{"op":"save-household-entity","targetRef":{"domain":"household-entity","keyParts":["alex"]},"payload":{"id":"alex","kind":"person","displayName":"Alex"}}],"approvedBy":["alex"],"committedAt":"2026-06-02T12:00:00Z","committedRevisions":[{"index":0,"op":"save-household-entity","targetRef":{"domain":"household-entity","keyParts":["alex"]},"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-02T12:00:00Z"}]}`
	validPropRejected := `{"id":"prop-rej","status":"rejected","title":"Remove mandate","proposedBy":"mcp-assistant","proposedAt":"2026-06-01T12:00:00Z","effectiveAt":"2026-06-01","operations":[{"op":"archive-household-mandate","targetRef":{"domain":"household-mandate","keyParts":["default"]},"expectedRevision":"1"}],"rejectedBy":"alex","rejectedAt":"2026-06-01T13:00:00Z","rejectionReason":"Mandate stays active"}`

	validDecApproved := `{"id":"dec-1","title":"Keep 6-month reserve","status":"approved","category":"cash_reserve","snapshotDigest":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","receiptId":"sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","summary":"Hold $40k cash reserve.","rationale":"Covers six months of essential expenses.","alternatives":[{"title":"Hold $25k","summary":"Lower buffer","rejectedReason":"Insufficient cushion"}],"approvedBy":["alex"],"decidedAt":"2026-06-01","verificationRule":{"kind":"bank_posting","windowStart":"2026-06-01","windowEnd":"2026-06-30","expectedAmount":{"currency":"USD","amount":"2500.00"},"tolerance":{"currency":"USD","amount":"50.00"},"matchMode":"aggregate","allowExceed":true,"direction":"outflow","destination":"savings","payeeContains":"Transfer","category":"savings"}}`
	validDecVerified := `{"id":"dec-1","title":"Keep 6-month reserve","status":"verified","category":"rebalancing","snapshotDigest":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","summary":"Buy VTI in taxable.","rationale":"Rebalance equity sleeve.","alternatives":[],"approvedBy":["alex"],"decidedAt":"2026-06-01","verifiedAt":"2026-06-15","verificationRule":{"kind":"brokerage_trade","windowStart":"2026-06-01","windowEnd":"2026-06-30","expectedAmount":{"currency":"USD","amount":"5000.00"},"accountId":"taxable","side":"buy","symbol":"VTI"}}`
	validDecFlow := `{"id":"dec-flow","title":"Fund Roth","status":"proposed","category":"investing","snapshotDigest":"fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210","summary":"Transfer to Roth.","rationale":"Annual contribution.","alternatives":[],"approvedBy":[],"verificationRule":{"kind":"brokerage_flow","windowStart":"2026-06-01","windowEnd":"2026-06-30","expectedAmount":{"currency":"USD","amount":"7000.00"},"fromAccount":"checking","toAccount":"roth"}}`
	validDecPaycheck := `{"id":"dec-pay","title":"Increase 401k","status":"deferred","category":"retirement","snapshotDigest":"fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210","summary":"Bump 401k withholding.","rationale":"Hit annual cap.","alternatives":[],"approvedBy":[],"decidedAt":"2026-06-01","verificationRule":{"kind":"paycheck_actuals","windowStart":"2026-06-01","windowEnd":"2026-06-30","expectedAmount":{"currency":"USD","amount":"0.00"},"matchMode":"single","earnerId":"alex","metric":"k401_employee_per_paycheck"}}`

	validExcSnoozed := `{"fingerprint":"opp:cash-reserve/2026","status":"snoozed","snoozedUntil":"2026-07-01","note":"Waiting on bonus","updatedBy":"alex"}`
	validExcResolved := `{"fingerprint":"opp:cash-reserve/2026","status":"resolved","note":"Funded","updatedBy":"alex"}`

	t.Run("accepts active, superseded, and tombstoned ChangeProposal, DecisionRecord, and ExceptionState records", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		if err := mem.Update(ctx, func(w household.Writer) error {
			if err := writeC1Dual(t, w, "v1/changeproposal", "v1/changeproposalrev", "prop-1", 1, "2026-06-01", t1, validPropPending); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/changeproposal", "v1/changeproposalrev", "prop-1", 2, "2026-06-02", t2, validPropCommitted); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/changeproposal", "v1/changeproposalrev", "prop-rej", 1, "2026-06-01", t1, validPropRejected); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/decisionrecord", "v1/decisionrecordrev", "dec-1", 1, "2026-06-01", t1, validDecApproved); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/decisionrecord", "v1/decisionrecordrev", "dec-1", 2, "2026-06-02", t2, validDecVerified); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/decisionrecord", "v1/decisionrecordrev", "dec-flow", 1, "2026-06-01", t1, validDecFlow); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/decisionrecord", "v1/decisionrecordrev", "dec-pay", 1, "2026-06-01", t1, validDecPaycheck); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/exceptionstate", "v1/exceptionstaterev", "opp:cash-reserve/2026", 1, "2026-06-01", t1, validExcSnoozed); err != nil {
				return err
			}
			return writeC1Dual(t, w, "v1/exceptionstate", "v1/exceptionstaterev", "opp:cash-reserve/2026", 2, "2026-06-02", t2, validExcResolved)
		}); err != nil {
			t.Fatal(err)
		}
		if err := mem.View(ctx, func(r household.Reader) error {
			counts, issues, err := VerifyReader(r, Version)
			if err != nil {
				return err
			}
			if len(issues) != 0 {
				t.Fatalf("unexpected issues on valid active C6 store: %+v", issues)
			}
			if counts["change_proposal"] != 2 || counts["change_proposal_revision"] != 3 ||
				counts["decision_record"] != 3 || counts["decision_record_revision"] != 4 ||
				counts["exception_state"] != 1 || counts["exception_state_revision"] != 2 {
				t.Fatalf("unexpected active C6 counts: %+v", counts)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// Tombstone one record in each domain and verify counts & zero issues.
		if err := mem.Update(ctx, func(w household.Writer) error {
			for _, req := range []DualWriteRequest{
				{CurrentCollection: "v1/changeproposal", RevisionCollection: "v1/changeproposalrev", EntityParts: []string{"prop-rej"}, SchemaVersion: 1, Revision: 2, EffectiveAt: "2026-06-03", RecordedAt: t3},
				{CurrentCollection: "v1/decisionrecord", RevisionCollection: "v1/decisionrecordrev", EntityParts: []string{"dec-flow"}, SchemaVersion: 1, Revision: 2, EffectiveAt: "2026-06-03", RecordedAt: t3},
				{CurrentCollection: "v1/exceptionstate", RevisionCollection: "v1/exceptionstaterev", EntityParts: []string{"opp:cash-reserve/2026"}, SchemaVersion: 1, Revision: 3, EffectiveAt: "2026-06-03", RecordedAt: t3},
			} {
				if err := TombstoneDual(w, req); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := mem.View(ctx, func(r household.Reader) error {
			counts, issues, err := VerifyReader(r, Version)
			if err != nil {
				return err
			}
			if len(issues) != 0 {
				t.Fatalf("unexpected issues on tombstoned C6 store: %+v", issues)
			}
			if counts["change_proposal"] != 1 || counts["change_proposal_revision"] != 4 ||
				counts["decision_record"] != 2 || counts["decision_record_revision"] != 5 ||
				counts["exception_state"] != 0 || counts["exception_state_revision"] != 3 {
				t.Fatalf("unexpected tombstoned C6 counts: %+v", counts)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("accepts all 6 C10 ChangeProposal target verbs and rejects malformed C10 targetRefs", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		validC10Committed := `{"id":"prop-c10","status":"committed","title":"C10 batch","proposedBy":"cfo-agent","proposedAt":"2026-06-01T12:00:00Z","effectiveAt":"2026-06-01","operations":[` +
			`{"op":"save-household-goal","targetRef":{"domain":"household-goal","keyParts":["goal-retire"]},"payload":{"id":"goal-retire"}},` +
			`{"op":"archive-household-goal","targetRef":{"domain":"household-goal","keyParts":["goal-old"]},"expectedRevision":"1"},` +
			`{"op":"save-life-event","targetRef":{"domain":"household-life-event","keyParts":["ev-leave"]},"payload":{"id":"ev-leave"}},` +
			`{"op":"archive-life-event","targetRef":{"domain":"household-life-event","keyParts":["ev-old"]},"expectedRevision":"2"},` +
			`{"op":"save-baseline-plan","targetRef":{"domain":"baseline-plan","keyParts":["default"]},"payload":{"id":"default"}},` +
			`{"op":"archive-baseline-plan","targetRef":{"domain":"baseline-plan","keyParts":["legacy"]},"expectedRevision":"1"}` +
			`],"approvedBy":["alex"],"committedAt":"2026-06-02T12:00:00Z","committedRevisions":[` +
			`{"index":0,"op":"save-household-goal","targetRef":{"domain":"household-goal","keyParts":["goal-retire"]},"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-02T12:00:00Z"},` +
			`{"index":1,"op":"archive-household-goal","targetRef":{"domain":"household-goal","keyParts":["goal-old"]},"revision":"2","status":"tombstoned","effectiveAt":"2026-06-01","recordedAt":"2026-06-02T12:00:00Z"},` +
			`{"index":2,"op":"save-life-event","targetRef":{"domain":"household-life-event","keyParts":["ev-leave"]},"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-02T12:00:00Z"},` +
			`{"index":3,"op":"archive-life-event","targetRef":{"domain":"household-life-event","keyParts":["ev-old"]},"revision":"3","status":"tombstoned","effectiveAt":"2026-06-01","recordedAt":"2026-06-02T12:00:00Z"},` +
			`{"index":4,"op":"save-baseline-plan","targetRef":{"domain":"baseline-plan","keyParts":["default"]},"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-02T12:00:00Z"},` +
			`{"index":5,"op":"archive-baseline-plan","targetRef":{"domain":"baseline-plan","keyParts":["legacy"]},"revision":"2","status":"tombstoned","effectiveAt":"2026-06-01","recordedAt":"2026-06-02T12:00:00Z"}` +
			`]}`
		if err := mem.Update(ctx, func(w household.Writer) error {
			return writeC1Dual(t, w, "v1/changeproposal", "v1/changeproposalrev", "prop-c10", 1, "2026-06-01", t1, validC10Committed)
		}); err != nil {
			t.Fatal(err)
		}
		if err := mem.View(ctx, func(r household.Reader) error {
			_, issues, err := VerifyReader(r, Version)
			if err != nil {
				return err
			}
			if len(issues) != 0 {
				t.Fatalf("unexpected issues on valid C10 ChangeProposal: %+v", issues)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// Invalid C10 keyPart syntax and domain mismatch must be flagged by VerifyReader.
		badC10 := `{"id":"prop-c10-bad","status":"pending","title":"Bad C10","proposedBy":"cfo-agent","proposedAt":"2026-06-01T12:00:00Z","effectiveAt":"2026-06-01","operations":[` +
			`{"op":"save-household-goal","targetRef":{"domain":"household-goal","keyParts":["-bad-id"]},"payload":{"id":"-bad-id"}},` +
			`{"op":"save-baseline-plan","targetRef":{"domain":"household-goal","keyParts":["default"]},"payload":{"id":"default"}}` +
			`]}`
		if err := mem.Update(ctx, func(w household.Writer) error {
			return writeC1Dual(t, w, "v1/changeproposal", "v1/changeproposalrev", "prop-c10-bad", 1, "2026-06-01", t1, badC10)
		}); err != nil {
			t.Fatal(err)
		}
		if err := mem.View(ctx, func(r household.Reader) error {
			_, issues, err := VerifyReader(r, Version)
			if err != nil {
				return err
			}
			if len(issues) < 2 {
				t.Fatalf("expected >= 2 issues for malformed C10 targetRefs, got %+v", issues)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("detects schemaVersion > 1, key/payload mismatches, orphans, zombies, and invalid C6 payloads", func(t *testing.T) {
		memTarget, mem := registerMemoryStore(t)
		if err := mem.Update(ctx, func(w household.Writer) error {
			// 1. Future schemaVersion=2 on active + tombstoned C6 rows.
			futureEnv := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":{}}`
			if err := w.Put(K("changeproposal", "prop-future"), makeC1RowBytes(t, 1, futureEnv)); err != nil {
				return err
			}
			if err := w.Put(K("changeproposalrev", "prop-future", FormatRevisionKey(1)), makeC1RowBytes(t, 1, futureEnv)); err != nil {
				return err
			}
			futureTomb := `{"schemaVersion":2,"revision":"1","status":"tombstoned","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":null}`
			if err := w.Put(K("decisionrecordrev", "dec-future-tomb", FormatRevisionKey(1)), makeC1RowBytes(t, 1, futureTomb)); err != nil {
				return err
			}
			if err := w.Put(K("exceptionstate", "exc-future"), makeC1RowBytes(t, 1, futureEnv)); err != nil {
				return err
			}
			if err := w.Put(K("exceptionstaterev", "exc-future", FormatRevisionKey(1)), makeC1RowBytes(t, 1, futureEnv)); err != nil {
				return err
			}

			// 2. Orphan active revision without current row.
			orphanPropEnv := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":` + validPropPending + `}`
			if err := w.Put(K("changeproposalrev", "prop-1", FormatRevisionKey(1)), makeC1RowBytes(t, 1, orphanPropEnv)); err != nil {
				return err
			}

			// 3. Zombie current row: tombstoned rev 2 while current rev 1 remains.
			if err := writeC1Dual(t, w, "v1/decisionrecord", "v1/decisionrecordrev", "dec-1", 1, "2026-06-01", t1, validDecApproved); err != nil {
				return err
			}
			tombEnv := `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-06-02","recordedAt":"2026-06-02T12:00:00Z","payload":null}`
			if err := w.Put(K("decisionrecordrev", "dec-1", FormatRevisionKey(2)), makeC1RowBytes(t, 2, tombEnv)); err != nil {
				return err
			}

			// 4. Invalid keys + ID/fingerprint mismatches + invalid payloads across all 3 C6 domains.
			badPropPayload := `{"id":"wrong-prop-id","status":"pending","title":"Bad proposal","proposedBy":"mcp","proposedAt":"2026-06-01T12:00:00+02:00","effectiveAt":"2026-02-30","operations":[{"op":"delete-everything","targetRef":{"domain":"household-entity","keyParts":["alex"]},"payload":{}}],"committedAt":"2026-06-02T12:00:00Z","unknownProp":true}`
			if err := writeC1Dual(t, w, "v1/changeproposal", "v1/changeproposalrev", "prop-bad", 1, "2026-06-01", t1, badPropPayload); err != nil {
				return err
			}

			badDecPayload := `{"id":"wrong-dec-id","title":"Bad decision","status":"verified","category":"bogus","snapshotDigest":"NOTHEX","summary":"s","rationale":"r","alternatives":[],"approvedBy":[],"decidedAt":"2026-06-10","verifiedAt":"2026-06-05","verificationRule":{"kind":"bank_posting","windowStart":"2026-06-10","windowEnd":"2026-06-01","expectedAmount":{"currency":"USD","amount":"100.00"},"tolerance":{"currency":"USD","amount":"100.00"},"direction":"outflow","symbol":"VTI"},"unknownDec":1}`
			if err := writeC1Dual(t, w, "v1/decisionrecord", "v1/decisionrecordrev", "dec-bad", 1, "2026-06-01", t1, badDecPayload); err != nil {
				return err
			}

			badExcPayload := `{"fingerprint":"wrong-fp","status":"open","snoozedUntil":"2026-07-01","unknownExc":true}`
			if err := writeC1Dual(t, w, "v1/exceptionstate", "v1/exceptionstaterev", "exc-bad", 1, "2026-06-01", t1, badExcPayload); err != nil {
				return err
			}
			badSnoozeMissing := `{"fingerprint":"exc-snooze-missing","status":"snoozed"}`
			return writeC1Dual(t, w, "v1/exceptionstate", "v1/exceptionstaterev", "exc-snooze-missing", 1, "2026-06-01", t1, badSnoozeMissing)
		}); err != nil {
			t.Fatal(err)
		}

		// VerifyStore must fail closed with errors.Is(err, ErrUnsupportedSchemaVersion).
		if _, err := VerifyStore(ctx, memTarget); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("VerifyStore on future schemaVersion err = %v, want ErrUnsupportedSchemaVersion", err)
		}

		var got []IntegrityIssue
		if err := mem.View(ctx, func(r household.Reader) error {
			var err error
			_, got, err = VerifyReader(r, Version)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		hasIssue := func(collection, key, code, field, target, targetKey string) bool {
			for _, g := range got {
				if g.Collection == collection && formatTargetKey(g.Key) == key && g.Code == code && g.Field == field && g.Target == target && g.TargetKey == targetKey {
					return true
				}
			}
			return false
		}
		required := []struct {
			collection, key, code, field, target, targetKey string
		}{
			{"change_proposal", "prop-future", "invalid_json", "envelope_json", "", ""},
			{"change_proposal_revision", "prop-future/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"decision_record_revision", "dec-future-tomb/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"exception_state", "exc-future", "invalid_json", "envelope_json", "", ""},
			{"exception_state_revision", "exc-future/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"change_proposal_revision", "prop-1/00000000000000000001", "orphan_reference", "", "change_proposal", "prop-1"},
			{"decision_record_revision", "dec-1/00000000000000000002", "tombstone_current_mismatch", "", "decision_record", "dec-1"},
			{"change_proposal", "prop-bad", "invalid_json", "id", "", ""},
			{"change_proposal", "prop-bad", "invalid_json", "proposedAt", "", ""},
			{"change_proposal", "prop-bad", "invalid_json", "effectiveAt", "", ""},
			{"change_proposal", "prop-bad", "invalid_json", "operations[0].op", "", ""},
			{"change_proposal", "prop-bad", "invalid_json", "committedAt", "", ""},
			{"change_proposal", "prop-bad", "invalid_json", "unknownProp", "", ""},
			{"decision_record", "dec-bad", "invalid_json", "id", "", ""},
			{"decision_record", "dec-bad", "invalid_json", "category", "", ""},
			{"decision_record", "dec-bad", "invalid_json", "snapshotDigest", "", ""},
			{"decision_record", "dec-bad", "invalid_json", "approvedBy", "", ""},
			{"decision_record", "dec-bad", "invalid_json", "verifiedAt", "", ""},
			{"decision_record", "dec-bad", "invalid_json", "verificationRule.windowEnd", "", ""},
			{"decision_record", "dec-bad", "invalid_json", "verificationRule.tolerance", "", ""},
			{"decision_record", "dec-bad", "invalid_json", "verificationRule.symbol", "", ""},
			{"decision_record", "dec-bad", "invalid_json", "unknownDec", "", ""},
			{"exception_state", "exc-bad", "invalid_json", "fingerprint", "", ""},
			{"exception_state", "exc-bad", "invalid_json", "snoozedUntil", "", ""},
			{"exception_state", "exc-bad", "invalid_json", "unknownExc", "", ""},
			{"exception_state", "exc-snooze-missing", "invalid_json", "snoozedUntil", "", ""},
		}
		for _, want := range required {
			if !hasIssue(want.collection, want.key, want.code, want.field, want.target, want.targetKey) {
				t.Fatalf("missing expected C6 issue %+v\nall got issues: %+v", want, got)
			}
		}
	})
}

func sampleC7MonthlyClosePayloadJSON(month, monthStart, monthEnd, closedAsOf, cashAmt string) string {
	digest := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	gates := `[{"code":"budget_close","blocking":true,"status":"pass","message":"budget ok"},{"code":"bank_reconciliation","blocking":true,"status":"pass","message":"bank ok"},{"code":"card_statements","blocking":true,"status":"not_applicable","message":"no cards"},{"code":"quote_freshness","blocking":true,"status":"pass","message":"quotes fresh"},{"code":"sweep_review","blocking":false,"status":"pass","message":"sweep ready","details":["reserve floor met"]},{"code":"mandate_compliance","blocking":false,"status":"pass","message":"mandate pass"}]`
	bs := fmt.Sprintf(`{"asOf":%q,"currency":"USD","complete":true,"knownAssets":{"currency":"USD","amount":%q},"knownLiabilities":{"currency":"USD","amount":"0.00"},"knownNetWorth":{"currency":"USD","amount":%q},"netWorth":{"status":"known","value":{"currency":"USD","amount":%q}},"cash":{"knownTotal":{"currency":"USD","amount":%q},"total":{"status":"known","value":{"currency":"USD","amount":%q}},"accountCount":1,"missingCount":0,"complete":true},"investments":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"debt":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"realEstate":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"otherAssets":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"accounts":[{"sleeve":"cash","source":"budget-opening","id":"household-cash","date":%q,"native":{"currency":"USD","amount":%q},"value":{"status":"known","value":{"currency":"USD","amount":%q}}}],"missingValuationRefs":[]}`,
		monthEnd, cashAmt, cashAmt, cashAmt, cashAmt, cashAmt, monthEnd, cashAmt, cashAmt)
	sweep := `{"readiness":"ready","quoteDate":"2026-07-01","throughDate":"2026-07-31","destinationAccountId":"brok-1","reserveFloor":{"currency":"USD","amount":"5000.00"},"shareBps":10000,"surplus":{"status":"known","value":{"currency":"USD","amount":"2000.00"}},"proposedTransfer":{"status":"known","value":{"currency":"USD","amount":"2000.00"}},"limitingConstraint":"household","missingInputs":[]}`
	mandate := fmt.Sprintf(`{"asOf":%q,"mandateRevision":"1","overallStatus":"pass","complete":true,"summary":{"totalRules":5,"passCount":5,"warnCount":0,"breachCount":0,"incompleteCount":0,"notApplicableCount":0,"materialBreachCount":0,"materialWarnCount":0}}`, monthEnd)
	review := fmt.Sprintf(`{"scenario":"default","asOf":%q,"cashSource":"budget","engineVersion":"test","netWorth":{"currency":"USD","amount":%q},"liquidNetWorth":{"currency":"USD","amount":%q},"cash":{"currency":"USD","amount":%q},"stocks":{"currency":"USD","amount":"0.00"},"warnings":[]}`, monthEnd, cashAmt, cashAmt, cashAmt)
	return fmt.Sprintf(`{"month":%q,"monthStart":%q,"monthEnd":%q,"closedAsOf":%q,"snapshotDigest":%q,"domainDigests":{"bank":%q,"budget":%q},"gates":%s,"balanceSheet":%s,"sweepSummary":%s,"mandateSummary":%s,"reviewSummary":%s,"notes":"Monthly close verified."}`,
		month, monthStart, monthEnd, closedAsOf, digest, digest, digest, gates, bs, sweep, mandate, review)
}

func TestUpgradeV19ToV20C7MonthlyCloseDualTablesAndCheckConstraints(t *testing.T) {
	if !sqliteEnabled {
		t.Skip("requires SQLite build")
	}
	ctx := t.Context()

	// Exercise upgrades from v1, v5, and v19 SQLite databases to v20.
	for _, startVer := range []int{1, 5, 19} {
		t.Run(fmt.Sprintf("from_v%d", startVer), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), fmt.Sprintf("pre-v20-from-v%d.sqlite", startVer))
			rawDB, err := connect(path, false)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < startVer; i++ {
				if _, err := rawDB.ExecContext(ctx, migrations[i]); err != nil {
					rawDB.Close()
					t.Fatalf("apply migration %d: %v", i+1, err)
				}
			}
			if _, err := rawDB.ExecContext(ctx, fmt.Sprintf(`
				INSERT INTO plan(id, revision, payload) VALUES('@cash', 'r1', '{"cash_cents":1007,"as_of":"2026-06-01"}');
				PRAGMA application_id=%d;
				PRAGMA user_version=%d;
			`, applicationID, startVer)); err != nil {
				rawDB.Close()
				t.Fatal(err)
			}
			if startVer == 19 {
				excEnv := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":{"fingerprint":"opp:cash-reserve","status":"acknowledged","note":"Noted"}}`
				if _, err := rawDB.ExecContext(ctx, `
					INSERT INTO exception_state(id, revision, envelope_json) VALUES('opp:cash-reserve', 1, ?);
					INSERT INTO exception_state_revision(id, revision_key, revision, envelope_json) VALUES('opp:cash-reserve', '00000000000000000001', 1, ?);
				`, excEnv, excEnv); err != nil {
					rawDB.Close()
					t.Fatal(err)
				}
			}
			if err := rawDB.Close(); err != nil {
				t.Fatal(err)
			}

			preVerify, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("pre-upgrade Verify(v%d): %v", startVer, err)
			}
			if preVerify.SchemaVersion != startVer {
				t.Fatalf("pre-upgrade SchemaVersion = %d, want %d", preVerify.SchemaVersion, startVer)
			}
			if startVer == 19 && len(preVerify.Records) != 49 {
				t.Fatalf("pre-upgrade v19 Verify cols = %d, want 49", len(preVerify.Records))
			}

			db, err := Open(ctx, path)
			if err != nil {
				t.Fatalf("Open v%d->v%d: %v", startVer, Version, err)
			}
			defer db.Close()

			var ver int
			if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil || ver != Version {
				t.Fatalf("upgraded user_version = (%d, %v), want %d", ver, err, Version)
			}
			postVerify, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("post-upgrade Verify: %v", err)
			}
			if postVerify.SchemaVersion != Version || len(postVerify.Records) != 77 {
				t.Fatalf("post-upgrade Verify = (v%d, %d cols), want (v%d, 77 cols)", postVerify.SchemaVersion, len(postVerify.Records), Version)
			}
			for _, col := range []string{"monthly_close", "monthly_close_revision"} {
				if postVerify.Records[col] != 0 {
					t.Fatalf("initial %s count = %d, want 0", col, postVerify.Records[col])
				}
			}
			if postVerify.Records["plan"] != 1 {
				t.Fatalf("upgrade altered plan count: %+v", postVerify.Records)
			}
			var cashPayload string
			if err := db.QueryRowContext(ctx, `SELECT payload FROM plan WHERE id='@cash'`).Scan(&cashPayload); err != nil || cashPayload != `{"cash_cents":1007,"as_of":"2026-06-01"}` {
				t.Fatalf("upgrade altered historical @cash row: (%q, %v)", cashPayload, err)
			}
			if startVer == 19 && (postVerify.Records["exception_state"] != 1 || postVerify.Records["exception_state_revision"] != 1) {
				t.Fatalf("upgrade altered v19 exception_state counts: %+v", postVerify.Records)
			}

			if startVer != 19 {
				return
			}

			// Verify STRICT typing, CHECK (revision > 0), CHECK (json_valid(envelope_json)), and no ON DELETE CASCADE.
			badInserts := []struct {
				label string
				sql   string
			}{
				{"monthly_close revision=0", `INSERT INTO monthly_close(id, revision, envelope_json) VALUES('2026-06', 0, '{}')`},
				{"monthly_close invalid json", `INSERT INTO monthly_close(id, revision, envelope_json) VALUES('2026-06', 1, 'not-json')`},
				{"monthly_close STRICT int", `INSERT INTO monthly_close(id, revision, envelope_json) VALUES('2026-06', 'bad-int', '{}')`},
				{"monthly_close_revision revision=0", `INSERT INTO monthly_close_revision(id, revision_key, revision, envelope_json) VALUES('2026-06', '00000000000000000000', 0, '{}')`},
				{"monthly_close_revision invalid json", `INSERT INTO monthly_close_revision(id, revision_key, revision, envelope_json) VALUES('2026-06', '00000000000000000001', 1, 'not-json')`},
				{"monthly_close_revision STRICT int", `INSERT INTO monthly_close_revision(id, revision_key, revision, envelope_json) VALUES('2026-06', '00000000000000000001', 'bad-int', '{}')`},
			}
			for _, tc := range badInserts {
				if _, err := db.ExecContext(ctx, tc.sql); err == nil {
					t.Fatalf("expected SQLite constraint failure for %s", tc.label)
				}
			}

			// Deleting current row MUST NOT cascade-delete revision history.
			validEnv := fmt.Sprintf(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-30","recordedAt":"2026-07-01T12:00:00Z","payload":%s}`,
				sampleC7MonthlyClosePayloadJSON("2026-06", "2026-06-01", "2026-06-30", "2026-07-01", "10000.00"))
			if _, err := db.ExecContext(ctx, `
				INSERT INTO monthly_close(id, revision, envelope_json) VALUES('2026-06', 1, ?);
				INSERT INTO monthly_close_revision(id, revision_key, revision, envelope_json) VALUES('2026-06', '00000000000000000001', 1, ?);
				DELETE FROM monthly_close WHERE id='2026-06';
			`, validEnv, validEnv); err != nil {
				t.Fatalf("insert/delete monthly_close: %v", err)
			}
			var revCount int
			if err := db.QueryRowContext(ctx, `SELECT count(*) FROM monthly_close_revision WHERE id='2026-06'`).Scan(&revCount); err != nil || revCount != 1 {
				t.Fatalf("monthly_close_revision count after current delete = (%d, %v), want (1, nil)", revCount, err)
			}
		})
	}

	// VerifyReader catches future schemaVersion (>1), malformed YYYY-MM keys, unknown fields,
	// malformed digests, balance-sheet/gate invariants, orphan revisions, and zombie current rows.
	t.Run("verify_reader_monthly_close_integrity_and_future_schema", func(t *testing.T) {
		t1 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
		t2 := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)

		memTarget, mem := registerMemoryStore(t)
		if err := mem.Update(ctx, func(w household.Writer) error {
			// 1. Valid active + incomplete balance sheet (negative cash, missing valuation ref) passes cleanly.
			validIncomplete := `{"month":"2026-05","monthStart":"2026-05-01","monthEnd":"2026-05-31","closedAsOf":"2026-06-01","snapshotDigest":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","domainDigests":{"budget":"fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"},"gates":[{"code":"budget_close","blocking":true,"status":"pass","message":"ok"},{"code":"bank_reconciliation","blocking":true,"status":"pass","message":"ok"},{"code":"card_statements","blocking":true,"status":"not_applicable","message":"ok"},{"code":"quote_freshness","blocking":true,"status":"warn","message":"stale"},{"code":"sweep_review","blocking":false,"status":"not_applicable","message":"na"},{"code":"mandate_compliance","blocking":false,"status":"not_applicable","message":"na"}],"balanceSheet":{"asOf":"2026-05-31","currency":"USD","complete":false,"knownAssets":{"currency":"USD","amount":"100.00"},"knownLiabilities":{"currency":"USD","amount":"250.00"},"knownNetWorth":{"currency":"USD","amount":"-150.00"},"netWorth":{"status":"unknown"},"cash":{"knownTotal":{"currency":"USD","amount":"-150.00"},"total":{"status":"known","value":{"currency":"USD","amount":"-150.00"}},"accountCount":1,"missingCount":0,"complete":true},"investments":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"unknown"},"accountCount":1,"missingCount":1,"complete":false},"debt":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"realEstate":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"otherAssets":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"accounts":[{"sleeve":"cash","source":"card","id":"card-1","value":{"status":"known","value":{"currency":"USD","amount":"-150.00"}}},{"sleeve":"investments","source":"brokerage","id":"brok-1","value":{"status":"unknown"},"missingReason":"missing quote"}],"missingValuationRefs":["investments:brok-1"]}}`
			if err := writeC1Dual(t, w, "v1/monthlyclose", "v1/monthlycloserev", "2026-05", 1, "2026-05-31", t1, validIncomplete); err != nil {
				return err
			}

			// 2. Future schemaVersion=2 (active + tombstoned revision).
			futureEnv, err := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 2,
				Revision:      "1",
				Status:        EnvelopeStatusActive,
				EffectiveAt:   "2026-06-30",
				RecordedAt:    t1.Format(time.RFC3339),
				Payload:       json.RawMessage(`{}`),
			})
			if err != nil {
				return err
			}
			futureRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(futureEnv)})
			if err := w.Put(K("monthlyclose", "2026-01"), futureRow); err != nil {
				return err
			}
			if err := w.Put(K("monthlycloserev", "2026-01", FormatRevisionKey(1)), futureRow); err != nil {
				return err
			}
			futureTombEnv, err := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 2,
				Revision:      "1",
				Status:        EnvelopeStatusTombstoned,
				EffectiveAt:   "2026-02-28",
				RecordedAt:    t1.Format(time.RFC3339),
			})
			if err != nil {
				return err
			}
			futureTombRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(futureTombEnv)})
			if err := w.Put(K("monthlycloserev", "2026-02", FormatRevisionKey(1)), futureTombRow); err != nil {
				return err
			}

			// 3. Orphan revision (active rev with no current row).
			orphanPayload := sampleC7MonthlyClosePayloadJSON("2026-03", "2026-03-01", "2026-03-31", "2026-04-01", "1000.00")
			orphanEnv, _ := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-03-31", RecordedAt: t1.Format(time.RFC3339),
				Payload: json.RawMessage(orphanPayload),
			})
			orphanRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(orphanEnv)})
			if err := w.Put(K("monthlycloserev", "2026-03", FormatRevisionKey(1)), orphanRow); err != nil {
				return err
			}

			// 4. Zombie current row (latest revision is tombstoned, current row still present).
			zombiePayload := sampleC7MonthlyClosePayloadJSON("2026-04", "2026-04-01", "2026-04-30", "2026-05-01", "2000.00")
			if err := writeC1Dual(t, w, "v1/monthlyclose", "v1/monthlycloserev", "2026-04", 1, "2026-04-30", t1, zombiePayload); err != nil {
				return err
			}
			tombEnv, _ := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "2", Status: EnvelopeStatusTombstoned,
				EffectiveAt: "2026-05-02", RecordedAt: t2.Format(time.RFC3339),
			})
			tombRow, _ := json.Marshal(RevisionRecord{Revision: 2, Envelope: string(tombEnv)})
			if err := w.Put(K("monthlycloserev", "2026-04", FormatRevisionKey(2)), tombRow); err != nil {
				return err
			}

			// 5. Malformed YYYY-MM key.
			badKeyPayload := sampleC7MonthlyClosePayloadJSON("2026-06", "2026-06-01", "2026-06-30", "2026-07-01", "1000.00")
			if err := writeC1Dual(t, w, "v1/monthlyclose", "v1/monthlycloserev", "2026-13", 1, "2026-06-30", t1, badKeyPayload); err != nil {
				return err
			}

			// 6. Malformed payload: unknown field, wrong month/monthStart/monthEnd, closedAsOf < monthEnd,
			// malformed snapshotDigest & domainDigests, bad gates, bad balanceSheet math/asOf, bad sweep/mandate/notes.
			badPayload := `{"month":"2026-07","monthStart":"2026-06-02","monthEnd":"2026-06-29","closedAsOf":"2026-06-15","snapshotDigest":"NOTHEX","domainDigests":{"bad":"SHORT"},"gates":[{"code":"wrong_gate","blocking":false,"status":"bogus","message":""}],"balanceSheet":{"asOf":"2026-06-28","currency":"EUR","complete":true,"knownAssets":{"currency":"USD","amount":"100.00"},"knownLiabilities":{"currency":"USD","amount":"30.00"},"knownNetWorth":{"currency":"USD","amount":"999.00"},"netWorth":{"status":"unknown"},"cash":{"knownTotal":{"currency":"USD","amount":"100.00"},"total":{"status":"known","value":{"currency":"USD","amount":"100.00"}},"accountCount":1,"missingCount":0,"complete":true},"investments":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"debt":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"realEstate":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"otherAssets":{"knownTotal":{"currency":"USD","amount":"0.00"},"total":{"status":"known","value":{"currency":"USD","amount":"0.00"}},"accountCount":0,"missingCount":0,"complete":true},"accounts":[],"missingValuationRefs":[],"extraBS":1},"sweepSummary":{"readiness":"ready","quoteDate":"2026-07-01","throughDate":"2026-07-31","reserveFloor":{"currency":"USD","amount":"100.00"},"shareBps":20000,"surplus":{"status":"unknown"},"proposedTransfer":{"status":"unknown"},"missingInputs":[]},"mandateSummary":{"asOf":"2026-06-30","mandateRevision":"1","overallStatus":"invalid","complete":true,"summary":{"totalRules":5}},"notes":"bad\u0007bell","unknownField":true}`
			return writeC1Dual(t, w, "v1/monthlyclose", "v1/monthlycloserev", "2026-06", 1, "2026-06-30", t1, badPayload)
		}); err != nil {
			t.Fatal(err)
		}

		// VerifyStore must fail closed with ErrUnsupportedSchemaVersion.
		if _, err := VerifyStore(ctx, memTarget); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("VerifyStore on future monthly_close schemaVersion err = %v, want ErrUnsupportedSchemaVersion", err)
		}

		var got []IntegrityIssue
		if err := mem.View(ctx, func(r household.Reader) error {
			var err error
			_, got, err = VerifyReader(r, Version)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		// Valid incomplete 2026-05 record must produce zero issues.
		for _, g := range got {
			if formatTargetKey(g.Key) == "2026-05" || strings.HasPrefix(formatTargetKey(g.Key), "2026-05/") {
				t.Fatalf("valid incomplete 2026-05 monthly_close produced unexpected issue: %+v", g)
			}
		}

		hasIssue := func(collection, key, code, field, target, targetKey string) bool {
			for _, g := range got {
				if g.Collection == collection && formatTargetKey(g.Key) == key && g.Code == code && g.Field == field && g.Target == target && g.TargetKey == targetKey {
					return true
				}
			}
			return false
		}
		required := []struct {
			collection, key, code, field, target, targetKey string
		}{
			{"monthly_close", "2026-01", "invalid_json", "envelope_json", "", ""},
			{"monthly_close_revision", "2026-01/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"monthly_close_revision", "2026-02/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"monthly_close_revision", "2026-03/00000000000000000001", "orphan_reference", "", "monthly_close", "2026-03"},
			{"monthly_close_revision", "2026-04/00000000000000000002", "tombstone_current_mismatch", "", "monthly_close", "2026-04"},
			{"monthly_close", "2026-13", "invalid_key", "", "", ""},
			{"monthly_close_revision", "2026-13/00000000000000000001", "invalid_key", "", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "month", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "closedAsOf", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "snapshotDigest", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "domainDigests.bad", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "gates", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "balanceSheet.asOf", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "balanceSheet.currency", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "balanceSheet.knownNetWorth", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "balanceSheet.complete", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "balanceSheet.netWorth", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "balanceSheet.extraBS", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "sweepSummary.shareBps", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "mandateSummary.overallStatus", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "notes", "", ""},
			{"monthly_close", "2026-06", "invalid_json", "unknownField", "", ""},
		}
		for _, want := range required {
			if !hasIssue(want.collection, want.key, want.code, want.field, want.target, want.targetKey) {
				t.Fatalf("missing expected C7 issue %+v\nall got issues: %+v", want, got)
			}
		}
	})
}

func sampleA1DataSourcePayloadJSON(id, name string) string {
	return fmt.Sprintf(`{"id":%q,"name":%q,"kind":"aggregator","providerLabel":"SimpleFIN","supportedDomains":["balances","prices","transactions"],"valuationPolicy":"observed","domainPolicies":{"balances":{"maxStaleDays":3,"valuationPolicy":"observed"},"prices":{"maxStaleDays":1,"globalAuthorityRank":10}},"bindings":[{"targetRef":"bank:checking","externalAccountId":"acct-chk-01","bankAccountKind":"deposit","bankId":"021000021","supportedDomains":["balances","transactions"],"domainAuthority":{"balances":20,"transactions":10},"valuationPolicy":"observed","maxStaleDays":2},{"targetRef":"account:brok%%3A1","externalAccountId":"acct-brok-01","supportedDomains":["balances"],"domainAuthority":{"balances":15}}],"defaultMaxStaleDays":7,"paused":false,"notes":"Primary household feed."}`, id, name)
}

func sampleA1SyncCoveragePayloadJSON(sourceID, domain, targetRef, status string) string {
	scope := "*"
	targetPart := ""
	if targetRef != "" {
		scope = targetRef
		targetPart = fmt.Sprintf(`"targetRef":%q,`, targetRef)
	}
	id := sourceID + "|" + domain + "|" + scope
	extra := `"newRecordCount":3,"unchangedRecordCount":12`
	if status == "no_activity" {
		extra = `"newRecordCount":0,"unchangedRecordCount":5`
	} else if status == "partial_failure" {
		extra = `"newRecordCount":1,"errorCode":"upstream_timeout","errorMessage":"Timeout fetching page 2","resumeCursor":"cur-page-2"`
	}
	return fmt.Sprintf(`{"id":%q,"sourceId":%q,"domain":%q,%s"status":%q,"coveredFrom":"2026-01-01","coveredThrough":"2026-06-30","coveredWindows":[{"from":"2026-01-01","through":"2026-03-31"},{"from":"2026-04-15","through":"2026-06-30"}],"gaps":[{"from":"2026-04-01","through":"2026-04-14","reason":"missing_window"}],"lastSyncedAt":"2026-06-30T14:00:00Z","lastSuccessfulSyncAt":"2026-06-30T14:00:00Z",%s,"sourceDocId":"doc-sync-1"}`,
		id, sourceID, domain, targetPart, status, extra)
}

func sampleA1SourceRecordPayloadJSON(sourceID, domain, extID, targetRef, state string) string {
	id := sourceID + "|" + domain + "|" + encodeA1PercentUnreserved(extID)
	targetPart := ""
	if targetRef != "" {
		targetPart = fmt.Sprintf(`"targetRef":%q,`, targetRef)
	}
	digest := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	return fmt.Sprintf(`{"id":%q,"sourceId":%q,"externalRecordId":%q,%s"domain":%q,"lifecycleState":%q,"replacesPendingExternalId":"pend-1","effectiveDate":"2026-06-15","authorizedDate":"2026-06-14","observedAt":"2026-06-15T12:00:00Z","importedAt":"2026-06-15T12:05:00Z","sourceDocId":"doc-stmt-1","valuationPolicy":"observed","authorityRank":10,"amount":{"currency":"USD","amount":"-42.75"},"canonicalRecordRef":"bank-posting:norm/abc","payloadDigest":%q,"fieldProvenance":{"amount":{"sourceId":%q,"externalRecordId":%q,"observedAt":"2026-06-15T12:00:00Z","effectiveDate":"2026-06-15","valuationPolicy":"observed","authorityRank":10,"sourceDocId":"doc-stmt-1"}}}`,
		id, sourceID, extID, targetPart, domain, state, digest, sourceID, extID)
}

func TestUpgradeV20ToV21A1DualTablesAndCheckConstraints(t *testing.T) {
	if !sqliteEnabled {
		t.Skip("requires SQLite build")
	}
	ctx := t.Context()

	// Exercise upgrades from v1, v5, and v20 SQLite databases to v21.
	for _, startVer := range []int{1, 5, 20} {
		t.Run(fmt.Sprintf("from_v%d", startVer), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), fmt.Sprintf("pre-v21-from-v%d.sqlite", startVer))
			rawDB, err := connect(path, false)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < startVer; i++ {
				if _, err := rawDB.ExecContext(ctx, migrations[i]); err != nil {
					rawDB.Close()
					t.Fatalf("apply migration %d: %v", i+1, err)
				}
			}
			if _, err := rawDB.ExecContext(ctx, fmt.Sprintf(`
				INSERT INTO plan(id, revision, payload) VALUES('@cash', 'r1', '{"cash_cents":1007,"as_of":"2026-06-01"}');
				PRAGMA application_id=%d;
				PRAGMA user_version=%d;
			`, applicationID, startVer)); err != nil {
				rawDB.Close()
				t.Fatal(err)
			}
			if startVer == 20 {
				mcEnv := fmt.Sprintf(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-30","recordedAt":"2026-07-01T12:00:00Z","payload":%s}`,
					sampleC7MonthlyClosePayloadJSON("2026-06", "2026-06-01", "2026-06-30", "2026-07-01", "10000.00"))
				if _, err := rawDB.ExecContext(ctx, `
					INSERT INTO monthly_close(id, revision, envelope_json) VALUES('2026-06', 1, ?);
					INSERT INTO monthly_close_revision(id, revision_key, revision, envelope_json) VALUES('2026-06', '00000000000000000001', 1, ?);
				`, mcEnv, mcEnv); err != nil {
					rawDB.Close()
					t.Fatal(err)
				}
			}
			if err := rawDB.Close(); err != nil {
				t.Fatal(err)
			}

			preVerify, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("pre-upgrade Verify(v%d): %v", startVer, err)
			}
			if preVerify.SchemaVersion != startVer {
				t.Fatalf("pre-upgrade SchemaVersion = %d, want %d", preVerify.SchemaVersion, startVer)
			}
			if startVer == 20 && len(preVerify.Records) != 51 {
				t.Fatalf("pre-upgrade v20 Verify cols = %d, want 51", len(preVerify.Records))
			}

			db, err := Open(ctx, path)
			if err != nil {
				t.Fatalf("Open v%d->v%d: %v", startVer, Version, err)
			}
			defer db.Close()

			var ver int
			if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil || ver != Version {
				t.Fatalf("upgraded user_version = (%d, %v), want %d", ver, err, Version)
			}
			postVerify, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("post-upgrade Verify: %v", err)
			}
			if postVerify.SchemaVersion != Version || len(postVerify.Records) != 77 {
				t.Fatalf("post-upgrade Verify = (v%d, %d cols), want (v%d, 77 cols)", postVerify.SchemaVersion, len(postVerify.Records), Version)
			}
			for _, col := range []string{
				"data_source", "data_source_revision",
				"sync_coverage", "sync_coverage_revision",
				"source_record", "source_record_revision",
			} {
				if postVerify.Records[col] != 0 {
					t.Fatalf("initial %s count = %d, want 0", col, postVerify.Records[col])
				}
			}
			if postVerify.Records["plan"] != 1 {
				t.Fatalf("upgrade altered plan count: %+v", postVerify.Records)
			}
			var cashPayload string
			if err := db.QueryRowContext(ctx, `SELECT payload FROM plan WHERE id='@cash'`).Scan(&cashPayload); err != nil || cashPayload != `{"cash_cents":1007,"as_of":"2026-06-01"}` {
				t.Fatalf("upgrade altered historical @cash row: (%q, %v)", cashPayload, err)
			}
			if startVer == 20 && (postVerify.Records["monthly_close"] != 1 || postVerify.Records["monthly_close_revision"] != 1) {
				t.Fatalf("upgrade altered v20 monthly_close counts: %+v", postVerify.Records)
			}

			if startVer != 20 {
				return
			}

			// Verify STRICT typing, CHECK (revision > 0), CHECK (json_valid(envelope_json)), and no ON DELETE CASCADE for all 3 A1 table pairs.
			for _, pair := range []struct {
				cur, rev, sampleID, samplePayload string
			}{
				{"data_source", "data_source_revision", "src-1", sampleA1DataSourcePayloadJSON("src-1", "Source 1")},
				{"sync_coverage", "sync_coverage_revision", "src-1|transactions|bank:checking", sampleA1SyncCoveragePayloadJSON("src-1", "transactions", "bank:checking", "complete")},
				{"source_record", "source_record_revision", "src-1|transactions|tx-1", sampleA1SourceRecordPayloadJSON("src-1", "transactions", "tx-1", "bank:checking", "posted")},
			} {
				badInserts := []struct {
					label string
					sql   string
				}{
					{pair.cur + " revision=0", fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES('bad', 0, '{}')`, pair.cur)},
					{pair.cur + " invalid json", fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES('bad', 1, 'not-json')`, pair.cur)},
					{pair.cur + " STRICT int", fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES('bad', 'bad-int', '{}')`, pair.cur)},
					{pair.rev + " revision=0", fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000000', 0, '{}')`, pair.rev)},
					{pair.rev + " invalid json", fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 1, 'not-json')`, pair.rev)},
					{pair.rev + " STRICT int", fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 'bad-int', '{}')`, pair.rev)},
				}
				for _, tc := range badInserts {
					if _, err := db.ExecContext(ctx, tc.sql); err == nil {
						t.Fatalf("expected SQLite constraint failure for %s", tc.label)
					}
				}

				// Deleting current row MUST NOT cascade-delete revision history.
				validEnv := fmt.Sprintf(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-30","recordedAt":"2026-07-01T12:00:00Z","payload":%s}`, pair.samplePayload)
				if _, err := db.ExecContext(ctx,
					fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES(?, 1, ?)`, pair.cur),
					pair.sampleID, validEnv,
				); err != nil {
					t.Fatalf("insert %s: %v", pair.cur, err)
				}
				if _, err := db.ExecContext(ctx,
					fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES(?, '00000000000000000001', 1, ?)`, pair.rev),
					pair.sampleID, validEnv,
				); err != nil {
					t.Fatalf("insert %s: %v", pair.rev, err)
				}
				if _, err := db.ExecContext(ctx,
					fmt.Sprintf(`DELETE FROM %s WHERE id=?`, pair.cur),
					pair.sampleID,
				); err != nil {
					t.Fatalf("delete %s: %v", pair.cur, err)
				}
				var revCount int
				if err := db.QueryRowContext(ctx,
					fmt.Sprintf(`SELECT count(*) FROM %s WHERE id=?`, pair.rev),
					pair.sampleID,
				).Scan(&revCount); err != nil || revCount != 1 {
					t.Fatalf("%s count after current delete = (%d, %v), want (1, nil)", pair.rev, revCount, err)
				}
			}
		})
	}

	// VerifyReader catches future schemaVersion (>1), malformed keys, unknown fields,
	// payload invariants, orphan revisions, and zombie current rows across all 6 A1 collections.
	t.Run("verify_reader_a1_integrity_and_future_schema", func(t *testing.T) {
		t1 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
		t2 := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)

		memTarget, mem := registerMemoryStore(t)
		if err := mem.Update(ctx, func(w household.Writer) error {
			// 1. Valid active records across all 3 domains (including global prices scope "*" and percent-encoded externalRecordId) pass cleanly.
			if err := writeC1Dual(t, w, "v1/datasource", "v1/datasourcerev", "src-valid", 1, "2026-06-30", t1,
				sampleA1DataSourcePayloadJSON("src-valid", "Valid Feed")); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/synccoverage", "v1/synccoveragerev", "src-valid|prices|*", 1, "2026-06-30", t1,
				sampleA1SyncCoveragePayloadJSON("src-valid", "prices", "", "no_activity")); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/synccoverage", "v1/synccoveragerev", "src-valid|transactions|bank:checking", 1, "2026-06-30", t1,
				sampleA1SyncCoveragePayloadJSON("src-valid", "transactions", "bank:checking", "partial_failure")); err != nil {
				return err
			}
			encodedExtKey := "src-valid|transactions|" + encodeA1PercentUnreserved("tx|2026:01/A")
			if err := writeC1Dual(t, w, "v1/sourcerecord", "v1/sourcerecordrev", encodedExtKey, 1, "2026-06-15", t1,
				sampleA1SourceRecordPayloadJSON("src-valid", "transactions", "tx|2026:01/A", "bank:checking", "posted")); err != nil {
				return err
			}

			// 2. Future schemaVersion=2 (active + tombstoned across all 3 A1 pairs).
			futureEnv, err := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 2, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-06-30", RecordedAt: t1.Format(time.RFC3339),
				Payload: json.RawMessage(`{}`),
			})
			if err != nil {
				return err
			}
			futureRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(futureEnv)})
			for _, pair := range [][3]string{
				{"datasource", "datasourcerev", "src-future"},
				{"synccoverage", "synccoveragerev", "src-future|balances|bank:checking"},
				{"sourcerecord", "sourcerecordrev", "src-future|balances|ext-future"},
			} {
				if err := w.Put(K(pair[0], pair[2]), futureRow); err != nil {
					return err
				}
				if err := w.Put(K(pair[1], pair[2], FormatRevisionKey(1)), futureRow); err != nil {
					return err
				}
			}
			futureTombEnv, err := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 2, Revision: "1", Status: EnvelopeStatusTombstoned,
				EffectiveAt: "2026-06-30", RecordedAt: t1.Format(time.RFC3339),
			})
			if err != nil {
				return err
			}
			futureTombRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(futureTombEnv)})
			if err := w.Put(K("datasourcerev", "src-future-tomb", FormatRevisionKey(1)), futureTombRow); err != nil {
				return err
			}

			// 3. Orphan active revisions without current rows.
			orphanDS := sampleA1DataSourcePayloadJSON("src-orphan", "Orphan")
			orphanDSEnv, _ := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-06-30", RecordedAt: t1.Format(time.RFC3339),
				Payload: json.RawMessage(orphanDS),
			})
			orphanDSRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(orphanDSEnv)})
			if err := w.Put(K("datasourcerev", "src-orphan", FormatRevisionKey(1)), orphanDSRow); err != nil {
				return err
			}

			// 4. Zombie current rows (tombstoned rev 2 while current rev 1 remains).
			for _, tc := range []struct {
				cur, rev, id, payload string
			}{
				{"v1/datasource", "v1/datasourcerev", "src-zombie", sampleA1DataSourcePayloadJSON("src-zombie", "Zombie")},
				{"v1/synccoverage", "v1/synccoveragerev", "src-zombie|balances|*", sampleA1SyncCoveragePayloadJSON("src-zombie", "balances", "", "complete")},
				{"v1/sourcerecord", "v1/sourcerecordrev", "src-zombie|balances|ext-z", sampleA1SourceRecordPayloadJSON("src-zombie", "balances", "ext-z", "", "pending")},
			} {
				if err := writeC1Dual(t, w, tc.cur, tc.rev, tc.id, 1, "2026-06-30", t1, tc.payload); err != nil {
					return err
				}
				tombEnv, _ := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
					SchemaVersion: 1, Revision: "2", Status: EnvelopeStatusTombstoned,
					EffectiveAt: "2026-07-02", RecordedAt: t2.Format(time.RFC3339),
				})
				tombRow, _ := json.Marshal(RevisionRecord{Revision: 2, Envelope: string(tombEnv)})
				if err := w.Put(K(strings.TrimPrefix(tc.rev, "v1/"), tc.id, FormatRevisionKey(2)), tombRow); err != nil {
					return err
				}
			}

			// 5. Malformed keys across all 3 pairs.
			if err := writeC1Dual(t, w, "v1/datasource", "v1/datasourcerev", "BAD_UPPER_ID", 1, "2026-06-30", t1,
				sampleA1DataSourcePayloadJSON("src-valid", "Mismatch")); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/synccoverage", "v1/synccoveragerev", "src-valid|prices|bank:checking", 1, "2026-06-30", t1,
				sampleA1SyncCoveragePayloadJSON("src-valid", "prices", "", "complete")); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/sourcerecord", "v1/sourcerecordrev", "src-valid|transactions|bad%3ahex", 1, "2026-06-30", t1,
				sampleA1SourceRecordPayloadJSON("src-valid", "transactions", "bad:hex", "bank:checking", "posted")); err != nil {
				return err
			}

			// 6. Malformed payloads across all 3 domains.
			badDS := `{"id":"wrong-id","name":"","kind":"bogus","supportedDomains":["balances"],"valuationPolicy":"bogus","domainPolicies":{"balances":{"globalAuthorityRank":5},"transactions":{"maxStaleDays":-1}},"bindings":[{"targetRef":"account:a1","externalAccountId":"e1","bankAccountKind":"deposit","supportedDomains":["prices","transactions"],"domainAuthority":{"balances":0,"transactions":1001}}],"defaultMaxStaleDays":-1,"unknownDS":true}`
			if err := writeC1Dual(t, w, "v1/datasource", "v1/datasourcerev", "src-bad", 1, "2026-06-30", t1, badDS); err != nil {
				return err
			}
			badSC := `{"id":"src-bad|transactions|bank:checking","sourceId":"src-other","domain":"transactions","targetRef":"bank:checking","status":"no_activity","coveredFrom":"2026-06-30","coveredThrough":"2026-06-01","coveredWindows":[{"from":"2026-06-01","through":"2026-06-15"},{"from":"2026-06-10","through":"2026-06-20"}],"gaps":[{"from":"2026-06-10","through":"2026-06-01","reason":"bogus"}],"lastSyncedAt":"not-a-timestamp","newRecordCount":2,"errorCode":"unexpected","unknownSC":true}`
			if err := writeC1Dual(t, w, "v1/synccoverage", "v1/synccoveragerev", "src-bad|transactions|bank:checking", 1, "2026-06-30", t1, badSC); err != nil {
				return err
			}
			badSR := `{"id":"src-bad|prices|ext-1","sourceId":"src-bad","externalRecordId":"ext-other","targetRef":"bank:checking","domain":"prices","lifecycleState":"bogus","effectiveDate":"2026-02-30","observedAt":"bad-ts","importedAt":"2026-06-15T12:00:00Z","valuationPolicy":"bogus","authorityRank":9999,"amount":{"currency":"EUR","amount":"10.00"},"payloadDigest":"NOTHEX","fieldProvenance":{"amount":{"sourceId":"BAD","externalRecordId":"","observedAt":"bad","effectiveDate":"bad","valuationPolicy":"bad","authorityRank":0}},"unknownSR":true}`
			return writeC1Dual(t, w, "v1/sourcerecord", "v1/sourcerecordrev", "src-bad|prices|ext-1", 1, "2026-06-30", t1, badSR)
		}); err != nil {
			t.Fatal(err)
		}

		// VerifyStore must fail closed with ErrUnsupportedSchemaVersion.
		if _, err := VerifyStore(ctx, memTarget); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("VerifyStore on future A1 schemaVersion err = %v, want ErrUnsupportedSchemaVersion", err)
		}

		var got []IntegrityIssue
		if err := mem.View(ctx, func(r household.Reader) error {
			var err error
			_, got, err = VerifyReader(r, Version)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		// Valid records must produce zero issues.
		for _, g := range got {
			k := formatTargetKey(g.Key)
			if k == "src-valid" || strings.HasPrefix(k, "src-valid/") ||
				k == "src-valid|prices|*" || strings.HasPrefix(k, "src-valid|prices|*/") ||
				k == "src-valid|transactions|bank:checking" || strings.HasPrefix(k, "src-valid|transactions|bank:checking/") ||
				strings.HasPrefix(k, "src-valid|transactions|tx%7C2026%3A01%2FA") {
				t.Fatalf("valid A1 record produced unexpected issue: %+v", g)
			}
		}

		hasIssue := func(collection, key, code, field, target, targetKey string) bool {
			for _, g := range got {
				if g.Collection == collection && formatTargetKey(g.Key) == key && g.Code == code && g.Field == field && g.Target == target && g.TargetKey == targetKey {
					return true
				}
			}
			return false
		}
		required := []struct {
			collection, key, code, field, target, targetKey string
		}{
			{"data_source", "src-future", "invalid_json", "envelope_json", "", ""},
			{"data_source_revision", "src-future/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"data_source_revision", "src-future-tomb/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"sync_coverage", "src-future|balances|bank:checking", "invalid_json", "envelope_json", "", ""},
			{"sync_coverage_revision", "src-future|balances|bank:checking/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"source_record", "src-future|balances|ext-future", "invalid_json", "envelope_json", "", ""},
			{"source_record_revision", "src-future|balances|ext-future/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"data_source_revision", "src-orphan/00000000000000000001", "orphan_reference", "", "data_source", "src-orphan"},
			{"data_source_revision", "src-zombie/00000000000000000002", "tombstone_current_mismatch", "", "data_source", "src-zombie"},
			{"sync_coverage_revision", "src-zombie|balances|*/00000000000000000002", "tombstone_current_mismatch", "", "sync_coverage", "src-zombie|balances|*"},
			{"source_record_revision", "src-zombie|balances|ext-z/00000000000000000002", "tombstone_current_mismatch", "", "source_record", "src-zombie|balances|ext-z"},
			{"data_source", "BAD_UPPER_ID", "invalid_key", "", "", ""},
			{"data_source_revision", "BAD_UPPER_ID/00000000000000000001", "invalid_key", "", "", ""},
			{"sync_coverage", "src-valid|prices|bank:checking", "invalid_key", "", "", ""},
			{"sync_coverage_revision", "src-valid|prices|bank:checking/00000000000000000001", "invalid_key", "", "", ""},
			{"source_record", "src-valid|transactions|bad%3ahex", "invalid_key", "", "", ""},
			{"source_record_revision", "src-valid|transactions|bad%3ahex/00000000000000000001", "invalid_key", "", "", ""},
			{"data_source", "src-bad", "invalid_json", "id", "", ""},
			{"data_source", "src-bad", "invalid_json", "kind", "", ""},
			{"data_source", "src-bad", "invalid_json", "domainPolicies.balances.globalAuthorityRank", "", ""},
			{"data_source", "src-bad", "invalid_json", "bindings[0].bankAccountKind", "", ""},
			{"data_source", "src-bad", "invalid_json", "unknownDS", "", ""},
			{"sync_coverage", "src-bad|transactions|bank:checking", "invalid_json", "id", "", ""},
			{"sync_coverage", "src-bad|transactions|bank:checking", "invalid_json", "coveredWindows[1]", "", ""},
			{"sync_coverage", "src-bad|transactions|bank:checking", "invalid_json", "newRecordCount", "", ""},
			{"sync_coverage", "src-bad|transactions|bank:checking", "invalid_json", "errorCode", "", ""},
			{"sync_coverage", "src-bad|transactions|bank:checking", "invalid_json", "unknownSC", "", ""},
			{"source_record", "src-bad|prices|ext-1", "invalid_json", "id", "", ""},
			{"source_record", "src-bad|prices|ext-1", "invalid_json", "targetRef", "", ""},
			{"source_record", "src-bad|prices|ext-1", "invalid_json", "lifecycleState", "", ""},
			{"source_record", "src-bad|prices|ext-1", "invalid_json", "amount", "", ""},
			{"source_record", "src-bad|prices|ext-1", "invalid_json", "payloadDigest", "", ""},
			{"source_record", "src-bad|prices|ext-1", "invalid_json", "unknownSR", "", ""},
		}
		for _, want := range required {
			if !hasIssue(want.collection, want.key, want.code, want.field, want.target, want.targetKey) {
				t.Fatalf("missing expected A1 issue %+v\nall got issues: %+v", want, got)
			}
		}
	})
}

func sampleC10HouseholdGoalPayloadJSON(id, name string) string {
	return fmt.Sprintf(`{"id":%q,"name":%q,"category":"education","status":"active","priority":"important","priorityRank":1,"cadence":"recurring","recurrence":{"frequency":"annual","occurrenceCount":4,"annualInflationBps":400},"targetAmount":{"status":"known","value":{"currency":"USD","amount":"25000.00"}},"targetAmountBasis":"real_today","inflationReferenceDate":"2026-06-30","targetDate":"2030-06-30","targetDateRange":{"earliest":"2030-01-01","latest":"2031-06-30"},"flexibility":{"amountFlexibility":"flexible","minAcceptableAmount":{"currency":"USD","amount":"20000.00"},"timingFlexibility":"flexible_months","maxDelayMonths":12},"ownerEntityIds":["pat","sam"],"beneficiaryEntityIds":["child-maya"],"fundingSources":[{"sourceKind":"budget_cash","sourceRef":"household-cash","allocationBps":5000,"plannedMonthlyContribution":{"currency":"USD","amount":"100.00"}},{"sourceKind":"investment_account","sourceRef":"edu-529-maya","allocationBps":10000,"plannedMonthlyContribution":{"currency":"USD","amount":"300.00"},"expectedAnnualReturnBps":600},{"sourceKind":"dedicated_cash_override","sourceRef":"college-cd","allocationBps":10000,"overrideBalance":{"currency":"USD","amount":"5000.00"}}],"manualProgressOverride":{"amount":{"status":"known","value":{"currency":"USD","amount":"50000.00"}},"asOf":"2026-06-30"},"dependsOnGoalIds":["goal-emergency"],"linkedScenarioId":"base","linkedSinkingFundBillId":"tuition-bill","notes":"Four-year college tuition."}`, id, name)
}

func sampleC10LifeEventPayloadJSON(id, name string) string {
	return fmt.Sprintf(`{"id":%q,"name":%q,"kind":"parental_leave","status":"hypothetical","eventDate":"2026-07-01","endDate":"2026-12-31","affectedEntityIds":["pat"],"affectedGoalIds":["goal-education"],"impacts":{"monthlyIncomeDelta":{"status":"known","value":{"currency":"USD","amount":"-3000.00"}},"monthlyExpenseDelta":{"status":"known","value":{"currency":"USD","amount":"500.00"}},"oneTimeCashFlow":{"status":"known","value":{"currency":"USD","amount":"-1500.00"}},"oneTimeTaxImpact":{"status":"unknown"},"taxTreatment":"not_applicable","taxFilingStatusAfter":"married_joint"},"investMapping":{"earnerIndex":0,"newAnnualSalary":{"currency":"USD","amount":"120000.00"},"survivorSpendingFactorBps":8000,"ltdIsTaxable":false},"notes":"Six-month parental leave."}`, id, name)
}

func sampleC10BaselinePlanPayloadJSON(id, name string) string {
	return fmt.Sprintf(`{"id":%q,"name":%q,"status":"active","bindings":{"scenarioId":"base","budgetCashMode":"live_budget_cash","bindAllActiveInvestmentAccounts":true,"investmentAccountIds":["401k-pat"],"bindAllActiveLoans":true,"lenderLoanIds":[],"bindAllActiveProperties":true,"realEstatePropertyIds":[],"bindAllActiveOtherAssets":true,"otherAssetIds":[],"bindAllActiveGoals":true,"goalIds":["goal-education"],"bindAllPlannedLifeEvents":true,"lifeEventIds":["ev-parental-leave"],"incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","maxAssumptionAgeDays":180,"maxObservationAgeDays":45,"horizonMonths":120,"inflationBps":250,"expectedReturnsBps":{"cashBps":300,"taxableBrokerageBps":600,"taxDeferredBps":600,"taxFreeRothBps":600,"education529Bps":600,"realEstateAppreciationBps":300},"assumedMonthlyIncome":{"currency":"USD","amount":"14000.00"},"assumedMonthlyExpenses":{"currency":"USD","amount":"9000.00"},"assumedMonthlyDebtService":{"currency":"USD","amount":"1000.00"},"assumedMonthlySavingsCapacity":{"currency":"USD","amount":"4000.00"},"effectiveTaxRateBps":2200,"filingStatus":"married_joint"},"notes":"Household baseline plan."}`, id, name)
}

func TestUpgradeV21ToV22C10DualTablesAndCheckConstraints(t *testing.T) {
	if !sqliteEnabled {
		t.Skip("requires SQLite build")
	}
	ctx := t.Context()

	// Exercise upgrades from v1, v5, and v21 SQLite databases to v22.
	for _, startVer := range []int{1, 5, 21} {
		t.Run(fmt.Sprintf("from_v%d", startVer), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), fmt.Sprintf("pre-v22-from-v%d.sqlite", startVer))
			rawDB, err := connect(path, false)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < startVer; i++ {
				if _, err := rawDB.ExecContext(ctx, migrations[i]); err != nil {
					rawDB.Close()
					t.Fatalf("apply migration %d: %v", i+1, err)
				}
			}
			if _, err := rawDB.ExecContext(ctx, fmt.Sprintf(`
				INSERT INTO plan(id, revision, payload) VALUES('@cash', 'r1', '{"cash_cents":1007,"as_of":"2026-06-01"}');
				PRAGMA application_id=%d;
				PRAGMA user_version=%d;
			`, applicationID, startVer)); err != nil {
				rawDB.Close()
				t.Fatal(err)
			}
			if startVer == 21 {
				dsEnv := fmt.Sprintf(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-30","recordedAt":"2026-07-01T12:00:00Z","payload":%s}`,
					sampleA1DataSourcePayloadJSON("src-pre-v22", "Pre-v22 Source"))
				if _, err := rawDB.ExecContext(ctx, `
					INSERT INTO data_source(id, revision, envelope_json) VALUES('src-pre-v22', 1, ?);
					INSERT INTO data_source_revision(id, revision_key, revision, envelope_json) VALUES('src-pre-v22', '00000000000000000001', 1, ?);
				`, dsEnv, dsEnv); err != nil {
					rawDB.Close()
					t.Fatal(err)
				}
			}
			if err := rawDB.Close(); err != nil {
				t.Fatal(err)
			}

			preVerify, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("pre-upgrade Verify(v%d): %v", startVer, err)
			}
			if preVerify.SchemaVersion != startVer {
				t.Fatalf("pre-upgrade SchemaVersion = %d, want %d", preVerify.SchemaVersion, startVer)
			}
			if startVer == 21 && len(preVerify.Records) != 57 {
				t.Fatalf("pre-upgrade v21 Verify cols = %d, want 57", len(preVerify.Records))
			}

			db, err := Open(ctx, path)
			if err != nil {
				t.Fatalf("Open v%d->v%d: %v", startVer, Version, err)
			}
			defer db.Close()

			var ver int
			if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil || ver != Version {
				t.Fatalf("upgraded user_version = (%d, %v), want %d", ver, err, Version)
			}
			postVerify, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("post-upgrade Verify: %v", err)
			}
			if postVerify.SchemaVersion != Version || len(postVerify.Records) != 77 {
				t.Fatalf("post-upgrade Verify = (v%d, %d cols), want (v%d, 77 cols)", postVerify.SchemaVersion, len(postVerify.Records), Version)
			}
			for _, col := range []string{
				"household_goal", "household_goal_revision",
				"household_life_event", "household_life_event_revision",
				"baseline_plan", "baseline_plan_revision",
			} {
				if postVerify.Records[col] != 0 {
					t.Fatalf("initial %s count = %d, want 0", col, postVerify.Records[col])
				}
			}
			if postVerify.Records["plan"] != 1 {
				t.Fatalf("upgrade altered plan count: %+v", postVerify.Records)
			}
			var cashPayload string
			if err := db.QueryRowContext(ctx, `SELECT payload FROM plan WHERE id='@cash'`).Scan(&cashPayload); err != nil || cashPayload != `{"cash_cents":1007,"as_of":"2026-06-01"}` {
				t.Fatalf("upgrade altered historical @cash row: (%q, %v)", cashPayload, err)
			}
			if startVer == 21 && (postVerify.Records["data_source"] != 1 || postVerify.Records["data_source_revision"] != 1) {
				t.Fatalf("upgrade altered v21 data_source counts: %+v", postVerify.Records)
			}

			if startVer != 21 {
				return
			}

			// Verify STRICT typing, CHECK (revision > 0), CHECK (json_valid(envelope_json)), and no ON DELETE CASCADE for all 3 C10 table pairs.
			for _, pair := range []struct {
				cur, rev, sampleID, samplePayload string
			}{
				{"household_goal", "household_goal_revision", "goal-1", sampleC10HouseholdGoalPayloadJSON("goal-1", "Goal 1")},
				{"household_life_event", "household_life_event_revision", "ev-1", sampleC10LifeEventPayloadJSON("ev-1", "Event 1")},
				{"baseline_plan", "baseline_plan_revision", "default", sampleC10BaselinePlanPayloadJSON("default", "Default Plan")},
			} {
				badInserts := []struct {
					label string
					sql   string
				}{
					{pair.cur + " revision=0", fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES('bad', 0, '{}')`, pair.cur)},
					{pair.cur + " invalid json", fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES('bad', 1, 'not-json')`, pair.cur)},
					{pair.cur + " STRICT int", fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES('bad', 'bad-int', '{}')`, pair.cur)},
					{pair.rev + " revision=0", fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000000', 0, '{}')`, pair.rev)},
					{pair.rev + " invalid json", fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 1, 'not-json')`, pair.rev)},
					{pair.rev + " STRICT int", fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 'bad-int', '{}')`, pair.rev)},
				}
				for _, tc := range badInserts {
					if _, err := db.ExecContext(ctx, tc.sql); err == nil {
						t.Fatalf("expected SQLite constraint failure for %s", tc.label)
					}
				}

				// Deleting current row MUST NOT cascade-delete revision history.
				validEnv := fmt.Sprintf(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-30","recordedAt":"2026-07-01T12:00:00Z","payload":%s}`, pair.samplePayload)
				if _, err := db.ExecContext(ctx,
					fmt.Sprintf(`INSERT INTO %s(id, revision, envelope_json) VALUES(?, 1, ?)`, pair.cur),
					pair.sampleID, validEnv,
				); err != nil {
					t.Fatalf("insert %s: %v", pair.cur, err)
				}
				if _, err := db.ExecContext(ctx,
					fmt.Sprintf(`INSERT INTO %s(id, revision_key, revision, envelope_json) VALUES(?, '00000000000000000001', 1, ?)`, pair.rev),
					pair.sampleID, validEnv,
				); err != nil {
					t.Fatalf("insert %s: %v", pair.rev, err)
				}
				if _, err := db.ExecContext(ctx,
					fmt.Sprintf(`DELETE FROM %s WHERE id=?`, pair.cur),
					pair.sampleID,
				); err != nil {
					t.Fatalf("delete %s: %v", pair.cur, err)
				}
				var revCount int
				if err := db.QueryRowContext(ctx,
					fmt.Sprintf(`SELECT count(*) FROM %s WHERE id=?`, pair.rev),
					pair.sampleID,
				).Scan(&revCount); err != nil || revCount != 1 {
					t.Fatalf("%s count after current delete = (%d, %v), want (1, nil)", pair.rev, revCount, err)
				}
			}
		})
	}

	// VerifyReader catches future schemaVersion (>1), malformed keys, unknown fields,
	// payload invariants, orphan revisions, and zombie current rows across all 6 C10 collections.
	t.Run("verify_reader_c10_integrity_and_future_schema", func(t *testing.T) {
		t1 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
		t2 := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)

		memTarget, mem := registerMemoryStore(t)
		if err := mem.Update(ctx, func(w household.Writer) error {
			// 1. Valid active records across all 3 C10 domains (including unknown Balance targetAmount).
			if err := writeC1Dual(t, w, "v1/householdgoal", "v1/householdgoalrev", "goal-valid", 1, "2026-06-30", t1,
				sampleC10HouseholdGoalPayloadJSON("goal-valid", "Valid Education Goal")); err != nil {
				return err
			}
			goalUnknown := `{"id":"goal-unknown","name":"TBD Reserve","category":"emergency_reserve","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"},"ownerEntityIds":[],"beneficiaryEntityIds":[],"fundingSources":[],"dependsOnGoalIds":[]}`
			if err := writeC1Dual(t, w, "v1/householdgoal", "v1/householdgoalrev", "goal-unknown", 1, "2026-06-30", t1, goalUnknown); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/householdlifeevent", "v1/householdlifeeventrev", "ev-valid", 1, "2026-06-30", t1,
				sampleC10LifeEventPayloadJSON("ev-valid", "Valid Parental Leave")); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/baselineplan", "v1/baselineplanrev", "default", 1, "2026-06-30", t1,
				sampleC10BaselinePlanPayloadJSON("default", "Valid Baseline Plan")); err != nil {
				return err
			}

			// 2. Future schemaVersion=2 (active + tombstoned across all 3 C10 pairs).
			futureEnv, err := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 2, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-06-30", RecordedAt: t1.Format(time.RFC3339),
				Payload: json.RawMessage(`{}`),
			})
			if err != nil {
				return err
			}
			futureRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(futureEnv)})
			for _, pair := range [][3]string{
				{"householdgoal", "householdgoalrev", "goal-future"},
				{"householdlifeevent", "householdlifeeventrev", "ev-future"},
				{"baselineplan", "baselineplanrev", "plan-future"},
			} {
				if err := w.Put(K(pair[0], pair[2]), futureRow); err != nil {
					return err
				}
				if err := w.Put(K(pair[1], pair[2], FormatRevisionKey(1)), futureRow); err != nil {
					return err
				}
			}
			futureTombEnv, err := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 2, Revision: "1", Status: EnvelopeStatusTombstoned,
				EffectiveAt: "2026-06-30", RecordedAt: t1.Format(time.RFC3339),
			})
			if err != nil {
				return err
			}
			futureTombRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(futureTombEnv)})
			if err := w.Put(K("householdgoalrev", "goal-future-tomb", FormatRevisionKey(1)), futureTombRow); err != nil {
				return err
			}

			// 3. Orphan active revisions without current rows across all 3 C10 domains.
			for _, tc := range []struct {
				rev, id, payload string
			}{
				{"householdgoalrev", "goal-orphan", sampleC10HouseholdGoalPayloadJSON("goal-orphan", "Orphan Goal")},
				{"householdlifeeventrev", "ev-orphan", sampleC10LifeEventPayloadJSON("ev-orphan", "Orphan Event")},
				{"baselineplanrev", "plan-orphan", sampleC10BaselinePlanPayloadJSON("plan-orphan", "Orphan Plan")},
			} {
				orphanEnv, _ := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
					SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusActive,
					EffectiveAt: "2026-06-30", RecordedAt: t1.Format(time.RFC3339),
					Payload: json.RawMessage(tc.payload),
				})
				orphanRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(orphanEnv)})
				if err := w.Put(K(tc.rev, tc.id, FormatRevisionKey(1)), orphanRow); err != nil {
					return err
				}
			}

			// 4. Zombie current rows (tombstoned rev 2 while current rev 1 remains).
			for _, tc := range []struct {
				cur, rev, id, payload string
			}{
				{"v1/householdgoal", "v1/householdgoalrev", "goal-zombie", sampleC10HouseholdGoalPayloadJSON("goal-zombie", "Zombie Goal")},
				{"v1/householdlifeevent", "v1/householdlifeeventrev", "ev-zombie", sampleC10LifeEventPayloadJSON("ev-zombie", "Zombie Event")},
				{"v1/baselineplan", "v1/baselineplanrev", "plan-zombie", sampleC10BaselinePlanPayloadJSON("plan-zombie", "Zombie Plan")},
			} {
				if err := writeC1Dual(t, w, tc.cur, tc.rev, tc.id, 1, "2026-06-30", t1, tc.payload); err != nil {
					return err
				}
				tombEnv, _ := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
					SchemaVersion: 1, Revision: "2", Status: EnvelopeStatusTombstoned,
					EffectiveAt: "2026-07-02", RecordedAt: t2.Format(time.RFC3339),
				})
				tombRow, _ := json.Marshal(RevisionRecord{Revision: 2, Envelope: string(tombEnv)})
				if err := w.Put(K(strings.TrimPrefix(tc.rev, "v1/"), tc.id, FormatRevisionKey(2)), tombRow); err != nil {
					return err
				}
			}

			// 5. Malformed keys across all 3 pairs.
			if err := writeC1Dual(t, w, "v1/householdgoal", "v1/householdgoalrev", "-bad-goal-id", 1, "2026-06-30", t1,
				sampleC10HouseholdGoalPayloadJSON("goal-valid", "Mismatch")); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/householdlifeevent", "v1/householdlifeeventrev", "bad event/id", 1, "2026-06-30", t1,
				sampleC10LifeEventPayloadJSON("ev-valid", "Mismatch")); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/baselineplan", "v1/baselineplanrev", ".bad-plan", 1, "2026-06-30", t1,
				sampleC10BaselinePlanPayloadJSON("default", "Mismatch")); err != nil {
				return err
			}

			// 6. Malformed payloads across all 3 domains.
			badGoal := `{"id":"wrong-id","name":"","category":"bogus","status":"active","supersededByGoalId":"goal-bad","priority":"bogus","priorityRank":2000,"cadence":"one_time","recurrence":{"frequency":"weekly","occurrenceCount":0},"targetAmount":{"status":"known","value":{"currency":"USD","amount":"-10.00"}},"targetAmountBasis":"real_today","targetDate":"2026-02-30","flexibility":{"amountFlexibility":"bogus","timingFlexibility":"fixed","maxDelayMonths":6},"fundingSources":[{"sourceKind":"budget_cash","sourceRef":"wrong-ref","allocationBps":0,"overrideBalance":{"currency":"USD","amount":"1.00"}}],"dependsOnGoalIds":["goal-bad"],"unknownGoal":true}`
			if err := writeC1Dual(t, w, "v1/householdgoal", "v1/householdgoalrev", "goal-bad", 1, "2026-06-30", t1, badGoal); err != nil {
				return err
			}
			badEvent := `{"id":"ev-wrong","name":"   ","kind":"bogus","status":"bogus","eventDate":"2026-06-30","endDate":"2026-06-01","impacts":{"taxTreatment":"bogus","monthlyIncomeDelta":{"status":"invalid"},"taxFilingStatusAfter":"bogus"},"investMapping":{"earnerIndex":2,"survivorSpendingFactorBps":30000,"newAnnualSalary":{"currency":"USD","amount":"-1.00"}},"unknownEvent":true}`
			if err := writeC1Dual(t, w, "v1/householdlifeevent", "v1/householdlifeeventrev", "ev-bad", 1, "2026-06-30", t1, badEvent); err != nil {
				return err
			}
			badPlan := `{"id":"plan-wrong","name":"","status":"bogus","bindings":{"budgetCashMode":"bogus","incomeSource":"bogus","expenseSource":"bogus","goalIds":["g1","g1"]},"assumptions":{"assumptionsReviewedAt":"2026-02-30","maxAssumptionAgeDays":999,"horizonMonths":0,"inflationBps":9999,"expectedReturnsBps":{"cashBps":5000,"extraSleeve":100},"assumedMonthlyIncome":{"currency":"USD","amount":"-5.00"},"effectiveTaxRateBps":9000,"filingStatus":"bogus"},"unknownPlan":true}`
			return writeC1Dual(t, w, "v1/baselineplan", "v1/baselineplanrev", "plan-bad", 1, "2026-06-30", t1, badPlan)
		}); err != nil {
			t.Fatal(err)
		}

		// VerifyStore must fail closed with ErrUnsupportedSchemaVersion.
		if _, err := VerifyStore(ctx, memTarget); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("VerifyStore on future C10 schemaVersion err = %v, want ErrUnsupportedSchemaVersion", err)
		}

		var got []IntegrityIssue
		if err := mem.View(ctx, func(r household.Reader) error {
			var err error
			_, got, err = VerifyReader(r, Version)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		// Valid records must produce zero issues.
		for _, g := range got {
			k := formatTargetKey(g.Key)
			if k == "goal-valid" || strings.HasPrefix(k, "goal-valid/") ||
				k == "goal-unknown" || strings.HasPrefix(k, "goal-unknown/") ||
				k == "ev-valid" || strings.HasPrefix(k, "ev-valid/") ||
				k == "default" || strings.HasPrefix(k, "default/") {
				t.Fatalf("valid C10 record produced unexpected issue: %+v", g)
			}
		}

		hasIssue := func(collection, key, code, field, target, targetKey string) bool {
			for _, g := range got {
				if g.Collection == collection && formatTargetKey(g.Key) == key && g.Code == code && g.Field == field && g.Target == target && g.TargetKey == targetKey {
					return true
				}
			}
			return false
		}
		required := []struct {
			collection, key, code, field, target, targetKey string
		}{
			{"household_goal", "goal-future", "invalid_json", "envelope_json", "", ""},
			{"household_goal_revision", "goal-future/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"household_goal_revision", "goal-future-tomb/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"household_life_event", "ev-future", "invalid_json", "envelope_json", "", ""},
			{"household_life_event_revision", "ev-future/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"baseline_plan", "plan-future", "invalid_json", "envelope_json", "", ""},
			{"baseline_plan_revision", "plan-future/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"household_goal_revision", "goal-orphan/00000000000000000001", "orphan_reference", "", "household_goal", "goal-orphan"},
			{"household_life_event_revision", "ev-orphan/00000000000000000001", "orphan_reference", "", "household_life_event", "ev-orphan"},
			{"baseline_plan_revision", "plan-orphan/00000000000000000001", "orphan_reference", "", "baseline_plan", "plan-orphan"},
			{"household_goal_revision", "goal-zombie/00000000000000000002", "tombstone_current_mismatch", "", "household_goal", "goal-zombie"},
			{"household_life_event_revision", "ev-zombie/00000000000000000002", "tombstone_current_mismatch", "", "household_life_event", "ev-zombie"},
			{"baseline_plan_revision", "plan-zombie/00000000000000000002", "tombstone_current_mismatch", "", "baseline_plan", "plan-zombie"},
			{"household_goal", "-bad-goal-id", "invalid_key", "", "", ""},
			{"household_goal_revision", "-bad-goal-id/00000000000000000001", "invalid_key", "", "", ""},
			{"household_life_event", "bad event/id", "invalid_key", "", "", ""},
			{"household_life_event_revision", "bad event/id/00000000000000000001", "invalid_key", "", "", ""},
			{"baseline_plan", ".bad-plan", "invalid_key", "", "", ""},
			{"baseline_plan_revision", ".bad-plan/00000000000000000001", "invalid_key", "", "", ""},
			{"household_goal", "goal-bad", "invalid_json", "id", "", ""},
			{"household_goal", "goal-bad", "invalid_json", "category", "", ""},
			{"household_goal", "goal-bad", "invalid_json", "supersededByGoalId", "", ""},
			{"household_goal", "goal-bad", "invalid_json", "recurrence", "", ""},
			{"household_goal", "goal-bad", "invalid_json", "inflationReferenceDate", "", ""},
			{"household_goal", "goal-bad", "invalid_json", "flexibility.maxDelayMonths", "", ""},
			{"household_goal", "goal-bad", "invalid_json", "fundingSources[0].sourceRef", "", ""},
			{"household_goal", "goal-bad", "invalid_json", "fundingSources[0].overrideBalance", "", ""},
			{"household_goal", "goal-bad", "invalid_json", "unknownGoal", "", ""},
			{"household_life_event", "ev-bad", "invalid_json", "id", "", ""},
			{"household_life_event", "ev-bad", "invalid_json", "kind", "", ""},
			{"household_life_event", "ev-bad", "invalid_json", "endDate", "", ""},
			{"household_life_event", "ev-bad", "invalid_json", "impacts.taxTreatment", "", ""},
			{"household_life_event", "ev-bad", "invalid_json", "investMapping.earnerIndex", "", ""},
			{"household_life_event", "ev-bad", "invalid_json", "unknownEvent", "", ""},
			{"baseline_plan", "plan-bad", "invalid_json", "id", "", ""},
			{"baseline_plan", "plan-bad", "invalid_json", "status", "", ""},
			{"baseline_plan", "plan-bad", "invalid_json", "bindings.budgetCashMode", "", ""},
			{"baseline_plan", "plan-bad", "invalid_json", "bindings.goalIds[1]", "", ""},
			{"baseline_plan", "plan-bad", "invalid_json", "assumptions.horizonMonths", "", ""},
			{"baseline_plan", "plan-bad", "invalid_json", "assumptions.expectedReturnsBps.extraSleeve", "", ""},
			{"baseline_plan", "plan-bad", "invalid_json", "unknownPlan", "", ""},
		}
		for _, want := range required {
			if !hasIssue(want.collection, want.key, want.code, want.field, want.target, want.targetKey) {
				t.Fatalf("missing expected C10 issue %+v\nall got issues: %+v", want, got)
			}
		}
	})
}

func sampleTaxYearPositionPayloadJSON(taxYear int, filingStatus string) string {
	return fmt.Sprintf(
		`{"taxYear":%d,"filingStatus":%q,"priorYearSafeHarbor":{"returnFiled":true,"totalTax":{"currency":"USD","amount":"40000.00"},"agi":{"currency":"USD","amount":"150000.01"},"sourceDocumentRefId":"doc-1040-prior"},"carryforwards":{"shortTermCapitalLoss":{"currency":"USD","amount":"3500.00"},"longTermCapitalLoss":{"currency":"USD","amount":"0.00"},"charitableDeduction":{"currency":"USD","amount":"500.00"},"passiveActivityLoss":{"currency":"USD","amount":"0.00"},"sourceDocumentRefId":"doc-cf-1"},"estimatedTaxPayments":[{"id":"fed-q1","jurisdiction":"federal","quarter":1,"paymentDate":"%04d-04-15","amount":{"currency":"USD","amount":"3000.00"},"bankPostingFitid":"fitid-q1-001","documentRefId":"doc-est-q1","notes":"Q1 IRS Direct Pay"},{"id":"fed-q4","jurisdiction":"federal","quarter":4,"paymentDate":"%04d-01-15","amount":{"currency":"USD","amount":"1000.00"}},{"id":"ca-q1","jurisdiction":"state","stateCode":"CA","quarter":1,"paymentDate":"%04d-04-15","amount":{"currency":"USD","amount":"1250.50"}}],"withholdingSnapshots":[{"id":"w2-primary","source":"w2","jurisdiction":"federal","asOf":"%04d-12-31","grossIncome":{"currency":"USD","amount":"220000.00"},"taxWithheld":{"currency":"USD","amount":"34000.00"},"additionalMedicareWithheld":{"currency":"USD","amount":"180.00"},"earnerId":"alex","documentRefId":"doc-w2-1"},{"id":"ca-w2-primary","source":"w2","jurisdiction":"state","stateCode":"CA","asOf":"%04d-12-31","taxWithheld":{"currency":"USD","amount":"12000.00"},"earnerId":"alex"},{"id":"k1-wh","source":"k1","jurisdiction":"federal","asOf":"%04d-03-15","taxWithheld":{"currency":"USD","amount":"1500.00"}}],"deductionsAndCredits":{"aboveTheLineDeductions":{"currency":"USD","amount":"4300.00"},"stateAndLocalTaxesPaid":{"currency":"USD","amount":"10000.00"},"nonBrokerageCharitableCash":{"currency":"USD","amount":"2500.00"},"nonBrokerageCharitableNonCash":{"currency":"USD","amount":"0.00"},"otherItemizedDeductions":{"currency":"USD","amount":"0.00"},"nonrefundableTaxCredits":{"currency":"USD","amount":"2000.00"},"refundableTaxCredits":{"currency":"USD","amount":"0.00"}},"estimatedCurrentYearFederalTax":{"currency":"USD","amount":"52000.00"},"documentRefIds":["doc-1040-prior","doc-est-q1","doc-w2-1"],"notes":"Line 1\n\tIndented note for CPA."}`,
		taxYear, filingStatus, taxYear, taxYear+1, taxYear, taxYear, taxYear, taxYear+1,
	)
}

func TestMigration23TaxYearPosition(t *testing.T) {
	ctx := t.Context()

	// Verify fresh SQLite and upgrades from v1, v12, v20, v21, and v22 to v23 preserve
	// all historical rows with zero data loss and enforce STRICT dual-table constraints.
	for _, startVer := range []int{1, 12, 20, 21, 22} {
		t.Run(fmt.Sprintf("upgrade_v%d_to_v%d", startVer, Version), func(t *testing.T) {
			requireSQLite(t)
			path := filepath.Join(t.TempDir(), fmt.Sprintf("v%d-to-v23.sqlite", startVer))
			rawDB, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < startVer; i++ {
				if _, err := rawDB.ExecContext(ctx, migrations[i]); err != nil {
					rawDB.Close()
					t.Fatalf("apply migration %d: %v", i+1, err)
				}
			}
			if _, err := rawDB.ExecContext(ctx, fmt.Sprintf(`
				INSERT INTO plan(id, revision, payload) VALUES('@cash', 'r1', '{"cash_cents":1007,"as_of":"2026-06-01"}');
				PRAGMA application_id=%d;
				PRAGMA user_version=%d;
			`, applicationID, startVer)); err != nil {
				rawDB.Close()
				t.Fatal(err)
			}
			if startVer == 21 {
				dsEnv := fmt.Sprintf(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-30","recordedAt":"2026-07-01T12:00:00Z","payload":%s}`,
					sampleA1DataSourcePayloadJSON("src-keep", "Keep Feed"))
				if _, err := rawDB.ExecContext(ctx, `
					INSERT INTO data_source(id, revision, envelope_json) VALUES('src-keep', 1, ?);
					INSERT INTO data_source_revision(id, revision_key, revision, envelope_json) VALUES('src-keep', '00000000000000000001', 1, ?);
				`, dsEnv, dsEnv); err != nil {
					rawDB.Close()
					t.Fatal(err)
				}
			}
			if startVer == 22 {
				goalEnv := fmt.Sprintf(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-30","recordedAt":"2026-07-01T12:00:00Z","payload":%s}`,
					sampleC10HouseholdGoalPayloadJSON("goal-keep", "Keep Goal"))
				if _, err := rawDB.ExecContext(ctx, `
					INSERT INTO household_goal(id, revision, envelope_json) VALUES('goal-keep', 1, ?);
					INSERT INTO household_goal_revision(id, revision_key, revision, envelope_json) VALUES('goal-keep', '00000000000000000001', 1, ?);
				`, goalEnv, goalEnv); err != nil {
					rawDB.Close()
					t.Fatal(err)
				}
			}
			if err := rawDB.Close(); err != nil {
				t.Fatal(err)
			}

			preVerify, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("pre-upgrade Verify(v%d): %v", startVer, err)
			}
			if preVerify.SchemaVersion != startVer {
				t.Fatalf("pre-upgrade SchemaVersion = %d, want %d", preVerify.SchemaVersion, startVer)
			}
			if startVer == 21 && len(preVerify.Records) != 57 {
				t.Fatalf("pre-upgrade v21 Verify cols = %d, want 57", len(preVerify.Records))
			}
			if startVer == 22 && len(preVerify.Records) != 63 {
				t.Fatalf("pre-upgrade v22 Verify cols = %d, want 63", len(preVerify.Records))
			}

			db, err := Open(ctx, path)
			if err != nil {
				t.Fatalf("Open v%d->v%d: %v", startVer, Version, err)
			}
			defer db.Close()

			var ver int
			if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil || ver != Version {
				t.Fatalf("upgraded user_version = (%d, %v), want %d", ver, err, Version)
			}
			postVerify, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("post-upgrade Verify: %v", err)
			}
			if postVerify.SchemaVersion != Version || len(postVerify.Records) != 77 {
				t.Fatalf("post-upgrade Verify = (v%d, %d cols), want (v%d, 77 cols)", postVerify.SchemaVersion, len(postVerify.Records), Version)
			}
			for _, col := range []string{"tax_year_position", "tax_year_position_revision"} {
				if postVerify.Records[col] != 0 {
					t.Fatalf("initial %s count = %d, want 0", col, postVerify.Records[col])
				}
			}
			if postVerify.Records["plan"] != 1 {
				t.Fatalf("upgrade altered plan count: %+v", postVerify.Records)
			}
			var cashPayload string
			if err := db.QueryRowContext(ctx, `SELECT payload FROM plan WHERE id='@cash'`).Scan(&cashPayload); err != nil || cashPayload != `{"cash_cents":1007,"as_of":"2026-06-01"}` {
				t.Fatalf("upgrade altered historical @cash row: (%q, %v)", cashPayload, err)
			}
			if startVer == 21 && (postVerify.Records["data_source"] != 1 || postVerify.Records["data_source_revision"] != 1) {
				t.Fatalf("upgrade altered v21 data_source counts: %+v", postVerify.Records)
			}
			if startVer == 22 && (postVerify.Records["household_goal"] != 1 || postVerify.Records["household_goal_revision"] != 1) {
				t.Fatalf("upgrade altered v22 household_goal counts: %+v", postVerify.Records)
			}

			if startVer != 22 {
				return
			}

			// Verify STRICT typing, CHECK (revision > 0), CHECK (json_valid(envelope_json)), and no ON DELETE CASCADE.
			badInserts := []struct {
				label string
				sql   string
			}{
				{"cur revision=0", `INSERT INTO tax_year_position(id, revision, envelope_json) VALUES('2026', 0, '{}')`},
				{"cur invalid json", `INSERT INTO tax_year_position(id, revision, envelope_json) VALUES('2026', 1, 'not-json')`},
				{"cur STRICT int", `INSERT INTO tax_year_position(id, revision, envelope_json) VALUES('2026', 'bad-int', '{}')`},
				{"rev revision=0", `INSERT INTO tax_year_position_revision(id, revision_key, revision, envelope_json) VALUES('2026', '00000000000000000000', 0, '{}')`},
				{"rev invalid json", `INSERT INTO tax_year_position_revision(id, revision_key, revision, envelope_json) VALUES('2026', '00000000000000000001', 1, 'not-json')`},
				{"rev STRICT int", `INSERT INTO tax_year_position_revision(id, revision_key, revision, envelope_json) VALUES('2026', '00000000000000000001', 'bad-int', '{}')`},
			}
			for _, tc := range badInserts {
				if _, err := db.ExecContext(ctx, tc.sql); err == nil {
					t.Fatalf("expected SQLite constraint failure for %s", tc.label)
				}
			}

			validEnv := fmt.Sprintf(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-30","recordedAt":"2026-07-01T12:00:00Z","payload":%s}`,
				sampleTaxYearPositionPayloadJSON(2026, "married_joint"))
			if _, err := db.ExecContext(ctx, `INSERT INTO tax_year_position(id, revision, envelope_json) VALUES('2026', 1, ?)`, validEnv); err != nil {
				t.Fatalf("insert tax_year_position: %v", err)
			}
			if _, err := db.ExecContext(ctx, `INSERT INTO tax_year_position_revision(id, revision_key, revision, envelope_json) VALUES('2026', '00000000000000000001', 1, ?)`, validEnv); err != nil {
				t.Fatalf("insert tax_year_position_revision: %v", err)
			}
			if _, err := db.ExecContext(ctx, `DELETE FROM tax_year_position WHERE id='2026'`); err != nil {
				t.Fatalf("delete tax_year_position: %v", err)
			}
			var revCount int
			if err := db.QueryRowContext(ctx, `SELECT count(*) FROM tax_year_position_revision WHERE id='2026'`).Scan(&revCount); err != nil || revCount != 1 {
				t.Fatalf("tax_year_position_revision count after current delete = (%d, %v), want (1, nil)", revCount, err)
			}
		})
	}
}

func TestVerifyReaderTaxYearPosition(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)
	sha1 := strings.Repeat("a", 64)

	t.Run("tax_year_position_valid_and_invalid_payloads_and_secrets", func(t *testing.T) {
		memTarget, mem := registerMemoryStore(t)
		secretToken := "xprv9s21ZrQH143K3QTDL4LXw2F7HEK3wJUD2nW2nRk4stbPy6cq3jPPqjiChkVvvNKmPGJxWUtg6LnF5kejMRNNU3TGtRBeJgk33yuGBxrMPHi"
		mnemonicPhrase := "abandon ability able about above absent absorb abstract absurd abuse access accident"

		// Build >64 payments and >64 withholdings and >100 documentRefIds arrays.
		var manyPayments []string
		for i := 0; i < 65; i++ {
			manyPayments = append(manyPayments, fmt.Sprintf(`{"id":"p-%d","jurisdiction":"federal","quarter":1,"paymentDate":"2020-04-15","amount":{"currency":"USD","amount":"1.00"}}`, i))
		}
		var manyWithholdings []string
		for i := 0; i < 65; i++ {
			manyWithholdings = append(manyWithholdings, fmt.Sprintf(`{"id":"w-%d","source":"w2","jurisdiction":"federal","asOf":"2020-12-31","taxWithheld":{"currency":"USD","amount":"0.00"}}`, i))
		}
		var manyDocs []string
		for i := 0; i < 101; i++ {
			manyDocs = append(manyDocs, fmt.Sprintf(`"doc-%03d"`, i))
		}

		if err := mem.Update(ctx, func(w household.Writer) error {
			// 1. Valid active TaxYearPosition records: full payload (2026), returnFiled=false with $0/$0 (2025),
			// returnFiled=true with $0 totalTax (2024), and boundary dates (2027-04-30 payment, 2027-12-31 withholding).
			if err := writeC1Dual(t, w, "v1/taxyearposition", "v1/taxyearpositionrev", "2026", 1, "2026-06-30", t1,
				sampleTaxYearPositionPayloadJSON(2026, "married_joint")); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/taxyearposition", "v1/taxyearpositionrev", "2025", 1, "2025-12-31", t1,
				`{"taxYear":2025,"filingStatus":"single","priorYearSafeHarbor":{"returnFiled":false,"totalTax":{"currency":"USD","amount":"0.00"},"agi":{"currency":"USD","amount":"0.00"}}}`); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/taxyearposition", "v1/taxyearpositionrev", "2024", 1, "2024-12-31", t1,
				`{"taxYear":2024,"priorYearSafeHarbor":{"returnFiled":true,"totalTax":{"currency":"USD","amount":"0.00"},"agi":{"currency":"USD","amount":"15000.00"}},"estimatedTaxPayments":[{"id":"q4-bound","jurisdiction":"federal","quarter":4,"paymentDate":"2025-04-30","amount":{"currency":"USD","amount":"0.01"}}],"withholdingSnapshots":[{"id":"wh-bound","source":"1099_r","jurisdiction":"state","stateCode":"DC","asOf":"2025-12-31","taxWithheld":{"currency":"USD","amount":"0.00"}}]}`); err != nil {
				return err
			}

			// 2. Future schemaVersion=2 (active + tombstoned).
			futureEnv, _ := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 2, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2026-06-30", RecordedAt: t1.Format(time.RFC3339),
				Payload: json.RawMessage(`{"taxYear":2099}`),
			})
			futureRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(futureEnv)})
			if err := w.Put(K("taxyearposition", "2099"), futureRow); err != nil {
				return err
			}
			if err := w.Put(K("taxyearpositionrev", "2099", FormatRevisionKey(1)), futureRow); err != nil {
				return err
			}
			futureTombEnv, _ := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 2, Revision: "1", Status: EnvelopeStatusTombstoned,
				EffectiveAt: "2026-06-30", RecordedAt: t1.Format(time.RFC3339),
			})
			futureTombRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(futureTombEnv)})
			if err := w.Put(K("taxyearpositionrev", "2098", FormatRevisionKey(1)), futureTombRow); err != nil {
				return err
			}

			// 3. Orphan active revision without current row (2030) and zombie current row (2031).
			orphanEnv, _ := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusActive,
				EffectiveAt: "2030-06-30", RecordedAt: t1.Format(time.RFC3339),
				Payload: json.RawMessage(`{"taxYear":2030}`),
			})
			orphanRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(orphanEnv)})
			if err := w.Put(K("taxyearpositionrev", "2030", FormatRevisionKey(1)), orphanRow); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/taxyearposition", "v1/taxyearpositionrev", "2031", 1, "2031-06-30", t1, `{"taxYear":2031}`); err != nil {
				return err
			}
			tombEnv, _ := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 1, Revision: "2", Status: EnvelopeStatusTombstoned,
				EffectiveAt: "2031-07-02", RecordedAt: t2.Format(time.RFC3339),
			})
			tombRow, _ := json.Marshal(RevisionRecord{Revision: 2, Envelope: string(tombEnv)})
			if err := w.Put(K("taxyearpositionrev", "2031", FormatRevisionKey(2)), tombRow); err != nil {
				return err
			}

			// 4. Invalid YYYY keys (non-4-digit and out-of-range 1899).
			if err := writeC1Dual(t, w, "v1/taxyearposition", "v1/taxyearpositionrev", "2026-01", 1, "2026-06-30", t1, `{"taxYear":2026}`); err != nil {
				return err
			}
			if err := writeC1Dual(t, w, "v1/taxyearposition", "v1/taxyearpositionrev", "1899", 1, "2026-06-30", t1, `{"taxYear":1899}`); err != nil {
				return err
			}

			// 5. Invalid payload 2023: mismatched taxYear, bad filingStatus, nonzero safe harbor with returnFiled=false,
			// negative carryforward, bad payment rules, bad withholding rules, unknown field, secret in notes.
			bad2023 := fmt.Sprintf(`{
				"taxYear": 2022,
				"filingStatus": "widower",
				"priorYearSafeHarbor": {"returnFiled": false, "totalTax": {"currency": "USD", "amount": "1.00"}, "agi": {"currency": "USD", "amount": "50.00"}, "sourceDocumentRefId": " bad "},
				"carryforwards": {"shortTermCapitalLoss": {"currency": "USD", "amount": "-10.00"}},
				"estimatedTaxPayments": [
					{"id": "fed-bad", "jurisdiction": "federal", "stateCode": "CA", "quarter": 5, "paymentDate": "2022-12-31", "amount": {"currency": "USD", "amount": "0.00"}, "bankPostingFitid": "private key: supersecret", "notes": %q},
					{"id": "st-bad", "jurisdiction": "state", "quarter": 1, "paymentDate": "2024-05-01", "amount": {"currency": "USD", "amount": "100.00"}},
					{"id": "st-xx", "jurisdiction": "state", "stateCode": "XX", "quarter": 2, "paymentDate": "2023-06-15", "amount": {"currency": "USD", "amount": "100.00"}},
					{"id": "st-xx", "jurisdiction": "federal", "quarter": 3, "paymentDate": "2023-09-15", "amount": {"currency": "USD", "amount": "100.00"}}
				],
				"withholdingSnapshots": [
					{"id": "wh-bad", "source": "1099_int", "jurisdiction": "federal", "stateCode": "NY", "asOf": "2025-01-01", "taxWithheld": {"currency": "USD", "amount": "10.00"}, "additionalMedicareWithheld": {"currency": "USD", "amount": "5.00"}, "earnerId": %q},
					{"id": "wh-st", "source": "w2", "jurisdiction": "state", "asOf": "2023-06-30", "taxWithheld": {"currency": "USD", "amount": "10.00"}, "additionalMedicareWithheld": {"currency": "USD", "amount": "1.00"}}
				],
				"deductionsAndCredits": {"stateAndLocalTaxesPaid": {"currency": "USD", "amount": "-1.00"}},
				"estimatedCurrentYearFederalTax": {"currency": "USD", "amount": "-5.00"},
				"documentRefIds": ["doc-dup", "doc-dup"],
				"notes": "-----BEGIN PRIVATE KEY-----",
				"unknownExtra": true
			}`, secretToken, mnemonicPhrase)
			if err := writeC1Dual(t, w, "v1/taxyearposition", "v1/taxyearpositionrev", "2023", 1, "2023-12-31", t1, bad2023); err != nil {
				return err
			}

			// 6. Cardinality caps (>64 payments, >64 withholdings, >100 documentRefIds) on 2020.
			badCaps2020 := fmt.Sprintf(`{"taxYear":2020,"estimatedTaxPayments":[%s],"withholdingSnapshots":[%s],"documentRefIds":[%s]}`,
				strings.Join(manyPayments, ","), strings.Join(manyWithholdings, ","), strings.Join(manyDocs, ","))
			return writeC1Dual(t, w, "v1/taxyearposition", "v1/taxyearpositionrev", "2020", 1, "2020-12-31", t1, badCaps2020)
		}); err != nil {
			t.Fatal(err)
		}

		// VerifyStore must fail closed with ErrUnsupportedSchemaVersion.
		if _, err := VerifyStore(ctx, memTarget); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("VerifyStore on future TaxYearPosition schemaVersion err = %v, want ErrUnsupportedSchemaVersion", err)
		}

		var got []IntegrityIssue
		if err := mem.View(ctx, func(r household.Reader) error {
			var err error
			_, got, err = VerifyReader(r, Version)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		// Valid records (2026, 2025, 2024) must produce zero issues; no issue message may echo raw secrets.
		for _, g := range got {
			k := formatTargetKey(g.Key)
			if k == "2026" || strings.HasPrefix(k, "2026/") ||
				k == "2025" || strings.HasPrefix(k, "2025/") ||
				k == "2024" || strings.HasPrefix(k, "2024/") {
				t.Fatalf("valid TaxYearPosition produced unexpected issue: %+v", g)
			}
			if strings.Contains(g.Message, secretToken) || strings.Contains(g.Message, mnemonicPhrase) || strings.Contains(g.Message, "supersecret") {
				t.Fatalf("VerifyReader echoed secret material in issue message: %+v", g)
			}
		}

		hasIssue := func(collection, key, code, field, target, targetKey string) bool {
			for _, g := range got {
				if g.Collection == collection && formatTargetKey(g.Key) == key && g.Code == code && g.Field == field && g.Target == target && g.TargetKey == targetKey {
					return true
				}
			}
			return false
		}
		required := []struct {
			collection, key, code, field, target, targetKey string
		}{
			{"tax_year_position", "2099", "invalid_json", "envelope_json", "", ""},
			{"tax_year_position_revision", "2099/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"tax_year_position_revision", "2098/00000000000000000001", "invalid_json", "envelope_json", "", ""},
			{"tax_year_position_revision", "2030/00000000000000000001", "orphan_reference", "", "tax_year_position", "2030"},
			{"tax_year_position_revision", "2031/00000000000000000002", "tombstone_current_mismatch", "", "tax_year_position", "2031"},
			{"tax_year_position", "2026-01", "invalid_key", "", "", ""},
			{"tax_year_position_revision", "2026-01/00000000000000000001", "invalid_key", "", "", ""},
			{"tax_year_position", "1899", "invalid_key", "", "", ""},
			{"tax_year_position", "2023", "invalid_json", "taxYear", "", ""},
			{"tax_year_position", "2023", "invalid_json", "filingStatus", "", ""},
			{"tax_year_position", "2023", "invalid_json", "priorYearSafeHarbor.totalTax", "", ""},
			{"tax_year_position", "2023", "invalid_json", "priorYearSafeHarbor.agi", "", ""},
			{"tax_year_position", "2023", "invalid_json", "priorYearSafeHarbor.sourceDocumentRefId", "", ""},
			{"tax_year_position", "2023", "invalid_json", "carryforwards.shortTermCapitalLoss", "", ""},
			{"tax_year_position", "2023", "invalid_json", "estimatedTaxPayments[0].stateCode", "", ""},
			{"tax_year_position", "2023", "invalid_json", "estimatedTaxPayments[0].quarter", "", ""},
			{"tax_year_position", "2023", "invalid_json", "estimatedTaxPayments[0].amount", "", ""},
			{"tax_year_position", "2023", "invalid_json", "estimatedTaxPayments[0].bankPostingFitid", "", ""},
			{"tax_year_position", "2023", "invalid_json", "estimatedTaxPayments[0].notes", "", ""},
			{"tax_year_position", "2023", "invalid_json", "estimatedTaxPayments[1].stateCode", "", ""},
			{"tax_year_position", "2023", "invalid_json", "estimatedTaxPayments[1].paymentDate", "", ""},
			{"tax_year_position", "2023", "invalid_json", "estimatedTaxPayments[2].stateCode", "", ""},
			{"tax_year_position", "2023", "invalid_json", "estimatedTaxPayments[3].id", "", ""},
			{"tax_year_position", "2023", "invalid_json", "withholdingSnapshots[0].stateCode", "", ""},
			{"tax_year_position", "2023", "invalid_json", "withholdingSnapshots[0].asOf", "", ""},
			{"tax_year_position", "2023", "invalid_json", "withholdingSnapshots[0].additionalMedicareWithheld", "", ""},
			{"tax_year_position", "2023", "invalid_json", "withholdingSnapshots[0].earnerId", "", ""},
			{"tax_year_position", "2023", "invalid_json", "withholdingSnapshots[1].stateCode", "", ""},
			{"tax_year_position", "2023", "invalid_json", "withholdingSnapshots[1].additionalMedicareWithheld", "", ""},
			{"tax_year_position", "2023", "invalid_json", "deductionsAndCredits.stateAndLocalTaxesPaid", "", ""},
			{"tax_year_position", "2023", "invalid_json", "estimatedCurrentYearFederalTax", "", ""},
			{"tax_year_position", "2023", "invalid_json", "documentRefIds[1]", "", ""},
			{"tax_year_position", "2023", "invalid_json", "notes", "", ""},
			{"tax_year_position", "2023", "invalid_json", "unknownExtra", "", ""},
			{"tax_year_position", "2020", "invalid_json", "estimatedTaxPayments", "", ""},
			{"tax_year_position", "2020", "invalid_json", "withholdingSnapshots", "", ""},
			{"tax_year_position", "2020", "invalid_json", "documentRefIds", "", ""},
		}
		for _, want := range required {
			if !hasIssue(want.collection, want.key, want.code, want.field, want.target, want.targetKey) {
				t.Fatalf("missing expected TaxYearPosition issue %+v\nall got issues: %+v", want, got)
			}
		}
	})

	t.Run("document_ref_v1_1_tax_year_rules", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		docPayload := func(id, kind, extra string) string {
			if extra != "" {
				extra = "," + extra
			}
			return fmt.Sprintf(`{"id":%q,"kind":%q,"title":"Doc %s","uri":"file:///demo/%s.pdf","sha256":%q,"effectiveDate":"2026-04-15"%s,"linkedRefs":[]}`,
				id, kind, id, id, sha1, extra)
		}
		if err := mem.Update(ctx, func(w household.Writer) error {
			// Valid DocumentRef/v1.1 kinds:
			// 1) Required taxYear: 1040, k1, 1099, estimated_tax_receipt
			for _, kind := range []string{"1040", "k1", "1099", "estimated_tax_receipt"} {
				id := "ok-req-" + kind
				if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", id, 1, "2026-04-15", t1, docPayload(id, kind, `"taxYear":2026`)); err != nil {
					return err
				}
			}
			// 2) Optional taxYear (both omitted and supplied): w2, paystub, statement, capital_improvement
			for _, kind := range []string{"w2", "paystub", "statement", "capital_improvement"} {
				idOmit := "ok-opt-omit-" + kind
				if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", idOmit, 1, "2026-04-15", t1, docPayload(idOmit, kind, "")); err != nil {
					return err
				}
				idSet := "ok-opt-set-" + kind
				if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", idSet, 1, "2026-04-15", t1, docPayload(idSet, kind, `"taxYear":2026`)); err != nil {
					return err
				}
			}

			// Invalid DocumentRef/v1.1 cases:
			// 3) Missing or out-of-range taxYear on required kinds
			for _, kind := range []string{"k1", "1099", "estimated_tax_receipt"} {
				idMiss := "bad-miss-" + kind
				if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", idMiss, 1, "2026-04-15", t1, docPayload(idMiss, kind, "")); err != nil {
					return err
				}
			}
			if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "bad-range-k1", 1, "2026-04-15", t1, docPayload("bad-range-k1", "k1", `"taxYear":999`)); err != nil {
				return err
			}
			// 4) Out-of-range or zero taxYear on optional kind
			if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "bad-opt-w2", 1, "2026-04-15", t1, docPayload("bad-opt-w2", "w2", `"taxYear":10000`)); err != nil {
				return err
			}
			// 5) Rejected taxYear on non-tax kinds: trust, will, poa, deed, policy_dec
			for _, tc := range []struct {
				kind, extra string
			}{
				{"trust", `"taxYear":2026`},
				{"will", `"taxYear":2026`},
				{"poa", `"poaType":"financial","taxYear":2026`},
				{"deed", `"taxYear":2026`},
				{"policy_dec", `"taxYear":2026`},
			} {
				idBad := "bad-nontax-" + tc.kind
				if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", idBad, 1, "2026-04-15", t1, docPayload(idBad, tc.kind, tc.extra)); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		var got []IntegrityIssue
		if err := mem.View(ctx, func(r household.Reader) error {
			var err error
			_, got, err = VerifyReader(r, Version)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		for _, g := range got {
			k := formatTargetKey(g.Key)
			if strings.HasPrefix(k, "ok-") {
				t.Fatalf("valid DocumentRef/v1.1 produced unexpected issue: %+v", g)
			}
		}

		hasTaxYearIssue := func(id string) bool {
			for _, g := range got {
				if g.Collection == "document_ref" && formatTargetKey(g.Key) == id && g.Code == "invalid_json" && g.Field == "taxYear" {
					return true
				}
			}
			return false
		}
		for _, badID := range []string{
			"bad-miss-k1", "bad-miss-1099", "bad-miss-estimated_tax_receipt",
			"bad-range-k1", "bad-opt-w2",
			"bad-nontax-trust", "bad-nontax-will", "bad-nontax-poa", "bad-nontax-deed", "bad-nontax-policy_dec",
		} {
			if !hasTaxYearIssue(badID) {
				t.Fatalf("expected taxYear IntegrityIssue for %s, got: %+v", badID, got)
			}
		}
	})
}

func samplePrivateBusinessK1WorkedCase1JSON(id, status string) string {
	return fmt.Sprintf(
		`{"id":%q,"assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":%q,"activityType":"non_passive","ownershipPctBps":2500,"items":{"ordinaryBusinessIncome":{"currency":"USD","amount":"48250.50"},"guaranteedPayments":{"currency":"USD","amount":"12000.00"},"interestIncome":{"currency":"USD","amount":"410.25"},"ordinaryDividends":{"currency":"USD","amount":"1200.00"},"qualifiedDividends":{"currency":"USD","amount":"950.00"},"netLongTermCapitalGain":{"currency":"USD","amount":"6340.00"},"distributions":{"currency":"USD","amount":"35000.00"},"federalTaxWithheld":{"currency":"USD","amount":"1500.00"},"stateTaxWithheld":{"currency":"USD","amount":"800.00"},"stateCode":"CA"},"capitalAccount":{"method":"tax_basis","beginningCapital":{"currency":"USD","amount":"125000.00"},"contributions":{"currency":"USD","amount":"10000.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"56200.75"},"otherIncreaseDecrease":{"currency":"USD","amount":"-450.75"},"distributions":{"currency":"USD","amount":"35000.00"},"endingCapital":{"currency":"USD","amount":"155750.00"}},"documentRefIds":["doc-k1-cedar-2026"],"notes":"Form 1065 Schedule K-1 Item L verified.\n\tPartner tax-basis capital account."}`,
		id, status,
	)
}

func TestMigration24PrivateBusinessK1(t *testing.T) {
	ctx := t.Context()

	// Verify upgrades from v1, v12, v22, and v23 to v24 preserve all historical
	// rows with zero data loss and enforce STRICT dual-table constraints.
	for _, startVer := range []int{1, 12, 22, 23} {
		t.Run(fmt.Sprintf("upgrade_v%d_to_v%d", startVer, Version), func(t *testing.T) {
			requireSQLite(t)
			path := filepath.Join(t.TempDir(), fmt.Sprintf("v%d-to-v24.sqlite", startVer))
			rawDB, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < startVer; i++ {
				if _, err := rawDB.ExecContext(ctx, migrations[i]); err != nil {
					rawDB.Close()
					t.Fatalf("apply migration %d: %v", i+1, err)
				}
			}
			if _, err := rawDB.ExecContext(ctx, fmt.Sprintf(`
				INSERT INTO plan(id, revision, payload) VALUES('@cash', 'r1', '{"cash_cents":1007,"as_of":"2026-06-01"}');
				PRAGMA application_id=%d;
				PRAGMA user_version=%d;
			`, applicationID, startVer)); err != nil {
				rawDB.Close()
				t.Fatal(err)
			}
			if startVer == 23 {
				typEnv := fmt.Sprintf(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-30","recordedAt":"2026-07-01T12:00:00Z","payload":%s}`,
					sampleTaxYearPositionPayloadJSON(2026, "married_joint"))
				if _, err := rawDB.ExecContext(ctx, `
					INSERT INTO tax_year_position(id, revision, envelope_json) VALUES('2026', 1, ?);
					INSERT INTO tax_year_position_revision(id, revision_key, revision, envelope_json) VALUES('2026', '00000000000000000001', 1, ?);
				`, typEnv, typEnv); err != nil {
					rawDB.Close()
					t.Fatal(err)
				}
			}
			if err := rawDB.Close(); err != nil {
				t.Fatal(err)
			}

			preVerify, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("pre-upgrade Verify(v%d): %v", startVer, err)
			}
			if preVerify.SchemaVersion != startVer {
				t.Fatalf("pre-upgrade SchemaVersion = %d, want %d", preVerify.SchemaVersion, startVer)
			}
			if startVer == 23 && len(preVerify.Records) != 65 {
				t.Fatalf("pre-upgrade v23 Verify cols = %d, want 65", len(preVerify.Records))
			}

			db, err := Open(ctx, path)
			if err != nil {
				t.Fatalf("Open v%d->v%d: %v", startVer, Version, err)
			}
			defer db.Close()

			var ver int
			if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil || ver != Version {
				t.Fatalf("upgraded user_version = (%d, %v), want %d", ver, err, Version)
			}
			postVerify, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("post-upgrade Verify: %v", err)
			}
			if postVerify.SchemaVersion != Version || len(postVerify.Records) != 77 {
				t.Fatalf("post-upgrade Verify = (v%d, %d cols), want (v%d, 77 cols)", postVerify.SchemaVersion, len(postVerify.Records), Version)
			}
			for _, col := range []string{"private_business_k1", "private_business_k1_revision"} {
				if postVerify.Records[col] != 0 {
					t.Fatalf("initial %s count = %d, want 0", col, postVerify.Records[col])
				}
			}
			if postVerify.Records["plan"] != 1 {
				t.Fatalf("upgrade altered plan count: %+v", postVerify.Records)
			}
			var cashPayload string
			if err := db.QueryRowContext(ctx, `SELECT payload FROM plan WHERE id='@cash'`).Scan(&cashPayload); err != nil || cashPayload != `{"cash_cents":1007,"as_of":"2026-06-01"}` {
				t.Fatalf("upgrade altered historical @cash row: (%q, %v)", cashPayload, err)
			}
			if startVer == 23 && (postVerify.Records["tax_year_position"] != 1 || postVerify.Records["tax_year_position_revision"] != 1) {
				t.Fatalf("upgrade altered v23 tax_year_position counts: %+v", postVerify.Records)
			}

			if startVer != 23 {
				return
			}

			// Verify STRICT typing, CHECK (revision > 0), CHECK (json_valid(envelope_json)), and no ON DELETE CASCADE.
			badInserts := []struct {
				label string
				sql   string
			}{
				{"cur revision=0", `INSERT INTO private_business_k1(id, revision, envelope_json) VALUES('cedar-lp-2026', 0, '{}')`},
				{"cur invalid json", `INSERT INTO private_business_k1(id, revision, envelope_json) VALUES('cedar-lp-2026', 1, 'not-json')`},
				{"cur STRICT int", `INSERT INTO private_business_k1(id, revision, envelope_json) VALUES('cedar-lp-2026', 'bad-int', '{}')`},
				{"rev revision=0", `INSERT INTO private_business_k1_revision(id, revision_key, revision, envelope_json) VALUES('cedar-lp-2026', '00000000000000000000', 0, '{}')`},
				{"rev invalid json", `INSERT INTO private_business_k1_revision(id, revision_key, revision, envelope_json) VALUES('cedar-lp-2026', '00000000000000000001', 1, 'not-json')`},
				{"rev STRICT int", `INSERT INTO private_business_k1_revision(id, revision_key, revision, envelope_json) VALUES('cedar-lp-2026', '00000000000000000001', 'bad-int', '{}')`},
			}
			for _, tc := range badInserts {
				if _, err := db.ExecContext(ctx, tc.sql); err == nil {
					t.Fatalf("expected SQLite constraint failure for %s", tc.label)
				}
			}

			validEnv := fmt.Sprintf(`{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-09-15","recordedAt":"2026-09-16T12:00:00Z","payload":%s}`,
				samplePrivateBusinessK1WorkedCase1JSON("cedar-lp-2026", "final"))
			if _, err := db.ExecContext(ctx, `INSERT INTO private_business_k1(id, revision, envelope_json) VALUES('cedar-lp-2026', 1, ?)`, validEnv); err != nil {
				t.Fatalf("insert private_business_k1: %v", err)
			}
			if _, err := db.ExecContext(ctx, `INSERT INTO private_business_k1_revision(id, revision_key, revision, envelope_json) VALUES('cedar-lp-2026', '00000000000000000001', 1, ?)`, validEnv); err != nil {
				t.Fatalf("insert private_business_k1_revision: %v", err)
			}
			if _, err := db.ExecContext(ctx, `DELETE FROM private_business_k1 WHERE id='cedar-lp-2026'`); err != nil {
				t.Fatalf("delete private_business_k1: %v", err)
			}
			var revCount int
			if err := db.QueryRowContext(ctx, `SELECT count(*) FROM private_business_k1_revision WHERE id='cedar-lp-2026'`).Scan(&revCount); err != nil || revCount != 1 {
				t.Fatalf("private_business_k1_revision count after current delete = (%d, %v), want (1, nil)", revCount, err)
			}
		})
	}
}

func TestVerifyReaderPrivateBusinessK1(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 9, 15, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 9, 16, 12, 0, 0, 0, time.UTC)

	memTarget, mem := registerMemoryStore(t)
	xprvSecret := "xprv9s21ZrQH143K3QTDL4LXw2F7HEK3wJUD2nW2nRk4stbPy6cq3jPPqjiChkVvvNKmPGJxWUtg6LnF5kejMRNNU3TGtRBeJgk33yuGBxrMPHi"
	wifSecret := "5HueCGU8rMjxEXxiPuD5BDku4MkFqeZyd4dZ1jvhTVqvbTLvyTJ"
	hexSecret := strings.Repeat("ab", 32)
	mnemonicPhrase := "abandon ability able about above absent absorb abstract absurd abuse access accident"

	var manyDocs []string
	for i := 0; i < 26; i++ {
		manyDocs = append(manyDocs, fmt.Sprintf(`"doc-k1-%02d"`, i))
	}

	if err := mem.Update(ctx, func(w household.Writer) error {
		// --- VALID RECORDS (must produce 0 issues, even without active OtherAsset / DocumentRef rows) ---
		// Worked Case 1: Partnership Form 1065 exact-cent rollforward ($125,000 + $10,000 + $56,200.75 - $450.75 - $35,000 = $155,750.00).
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "cedar-lp-2026", 1, "2026-09-15", t1,
			samplePrivateBusinessK1WorkedCase1JSON("cedar-lp-2026", "final")); err != nil {
			return err
		}
		// Worked Case 2a: Partnership negative ending capital (-$20,000.00) allowed under IRC §705.
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "ok-p1065-neg-cap", 1, "2026-09-15", t1,
			`{"id":"ok-p1065-neg-cap","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"amended","activityType":"passive","ownershipPctBps":1,"items":{"ordinaryBusinessIncome":{"currency":"USD","amount":"-15000.00"},"distributions":{"currency":"USD","amount":"15000.00"}},"capitalAccount":{"method":"tax_basis","beginningCapital":{"currency":"USD","amount":"10000.00"},"contributions":{"currency":"USD","amount":"0.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"-15000.00"},"otherIncreaseDecrease":{"currency":"USD","amount":"0.00"},"distributions":{"currency":"USD","amount":"15000.00"},"endingCapital":{"currency":"USD","amount":"-20000.00"}}}`); err != nil {
			return err
		}
		// Worked Case 2b: S-Corp exact $0.00 endingCapital boundary (IRC §1367(a)(2)), plus equal qualifiedDividends == ordinaryDividends ($1,200.00).
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "ok-scorp-zero-floor", 1, "2026-09-15", t1,
			`{"id":"ok-scorp-zero-floor","assetId":"maple-scorp","taxYear":2026,"entityForm":"s_corp_1120s","status":"final","activityType":"non_passive","ownershipPctBps":10000,"items":{"ordinaryBusinessIncome":{"currency":"USD","amount":"-10000.00"},"ordinaryDividends":{"currency":"USD","amount":"1200.00"},"qualifiedDividends":{"currency":"USD","amount":"1200.00"},"distributions":{"currency":"USD","amount":"0.00"},"stateTaxWithheld":{"currency":"USD","amount":"0.00"},"stateCode":"CA"},"capitalAccount":{"method":"scorp_stock_basis","beginningCapital":{"currency":"USD","amount":"10000.00"},"contributions":{"currency":"USD","amount":"0.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"-10000.00"},"distributions":{"currency":"USD","amount":"0.00"},"endingCapital":{"currency":"USD","amount":"0.00"}}}`); err != nil {
			return err
		}
		// Valid trust_estate_1041 (no capitalAccount, zero/omitted disallowed items).
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "ok-trust-1041", 1, "2026-09-15", t1,
			`{"id":"ok-trust-1041","assetId":"oak-trust","taxYear":2026,"entityForm":"trust_estate_1041","status":"estimated","activityType":"passive","items":{"interestIncome":{"currency":"USD","amount":"500.00"},"ordinaryDividends":{"currency":"USD","amount":"250.00"},"qualifiedDividends":{"currency":"USD","amount":"250.00"},"guaranteedPayments":{"currency":"USD","amount":"0.00"},"section1231Gain":{"currency":"USD","amount":"0.00"},"section179Deduction":{"currency":"USD","amount":"0.00"},"stateTaxWithheld":{"currency":"USD","amount":"0.00"},"stateCode":"DC"}}`); err != nil {
			return err
		}

		// --- WORKED CASE 1 NEGATIVE CONTROLS: ±1-cent rollforward & distribution mismatch ---
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "bad-roll-plus1", 1, "2026-09-15", t1,
			strings.Replace(samplePrivateBusinessK1WorkedCase1JSON("bad-roll-plus1", "final"), `"endingCapital":{"currency":"USD","amount":"155750.00"}`, `"endingCapital":{"currency":"USD","amount":"155750.01"}`, 1)); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "bad-roll-minus1", 1, "2026-09-15", t1,
			strings.Replace(samplePrivateBusinessK1WorkedCase1JSON("bad-roll-minus1", "final"), `"endingCapital":{"currency":"USD","amount":"155750.00"}`, `"endingCapital":{"currency":"USD","amount":"155749.99"}`, 1)); err != nil {
			return err
		}
		badDistMismatch := samplePrivateBusinessK1WorkedCase1JSON("bad-dist-mismatch", "final")
		badDistMismatch = strings.Replace(badDistMismatch, `"otherIncreaseDecrease":{"currency":"USD","amount":"-450.75"},"distributions":{"currency":"USD","amount":"35000.00"},"endingCapital":{"currency":"USD","amount":"155750.00"}`,
			`"otherIncreaseDecrease":{"currency":"USD","amount":"-450.75"},"distributions":{"currency":"USD","amount":"34999.99"},"endingCapital":{"currency":"USD","amount":"155750.01"}`, 1)
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "bad-dist-mismatch", 1, "2026-09-15", t1, badDistMismatch); err != nil {
			return err
		}

		// --- WORKED CASE 2 NEGATIVE CONTROLS: S-corp -$0.01 endingCapital & -$0.01 beginningCapital ---
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "bad-scorp-neg-end", 1, "2026-09-15", t1,
			`{"id":"bad-scorp-neg-end","assetId":"maple-scorp","taxYear":2026,"entityForm":"s_corp_1120s","status":"final","activityType":"non_passive","items":{"distributions":{"currency":"USD","amount":"0.00"}},"capitalAccount":{"method":"scorp_stock_basis","beginningCapital":{"currency":"USD","amount":"10000.00"},"contributions":{"currency":"USD","amount":"0.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"-10000.01"},"distributions":{"currency":"USD","amount":"0.00"},"endingCapital":{"currency":"USD","amount":"-0.01"}}}`); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "bad-scorp-neg-beg", 1, "2026-09-15", t1,
			`{"id":"bad-scorp-neg-beg","assetId":"maple-scorp","taxYear":2026,"entityForm":"s_corp_1120s","status":"final","activityType":"non_passive","items":{"distributions":{"currency":"USD","amount":"0.00"}},"capitalAccount":{"method":"scorp_stock_basis","beginningCapital":{"currency":"USD","amount":"-0.01"},"contributions":{"currency":"USD","amount":"0.01"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"0.00"},"distributions":{"currency":"USD","amount":"0.00"},"endingCapital":{"currency":"USD","amount":"0.00"}}}`); err != nil {
			return err
		}

		// --- WORKED CASE 3 NEGATIVE CONTROLS ---
		// 1) qualifiedDividends > ordinaryDividends, guaranteedPayments on S-corp, wrong capitalAccount.method, missing stateCode with stateTaxWithheld > 0.
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "bad-scorp-rules", 1, "2026-09-15", t1,
			`{"id":"bad-scorp-rules","assetId":"maple-scorp","taxYear":2026,"entityForm":"s_corp_1120s","status":"final","activityType":"non_passive","ownershipPctBps":10001,"items":{"guaranteedPayments":{"currency":"USD","amount":"0.01"},"ordinaryDividends":{"currency":"USD","amount":"1200.00"},"qualifiedDividends":{"currency":"USD","amount":"1200.01"},"stateTaxWithheld":{"currency":"USD","amount":"0.01"}},"capitalAccount":{"method":"tax_basis","beginningCapital":{"currency":"USD","amount":"0.00"},"contributions":{"currency":"USD","amount":"0.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"0.00"},"distributions":{"currency":"USD","amount":"0.00"},"endingCapital":{"currency":"USD","amount":"0.00"}}}`); err != nil {
			return err
		}
		// 2) trust_estate_1041: capitalAccount, guaranteedPayments, positive section1231Gain, section179Deduction, invalid stateCode "XX".
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "bad-trust-rules", 1, "2026-09-15", t1,
			`{"id":"bad-trust-rules","assetId":"oak-trust","taxYear":2026,"entityForm":"trust_estate_1041","status":"final","activityType":"passive","ownershipPctBps":0,"items":{"guaranteedPayments":{"currency":"USD","amount":"0.01"},"section1231Gain":{"currency":"USD","amount":"0.01"},"section179Deduction":{"currency":"USD","amount":"0.01"},"stateCode":"XX"},"capitalAccount":{"method":"tax_basis","beginningCapital":{"currency":"USD","amount":"0.00"},"contributions":{"currency":"USD","amount":"0.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"0.00"},"distributions":{"currency":"USD","amount":"0.00"},"endingCapital":{"currency":"USD","amount":"0.00"}}}`); err != nil {
			return err
		}
		// 3) trust_estate_1041 negative section1231Gain (-$0.01) & blank stateCode "".
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "bad-trust-neg1231", 1, "2026-09-15", t1,
			`{"id":"bad-trust-neg1231","assetId":"oak-trust","taxYear":2026,"entityForm":"trust_estate_1041","status":"final","activityType":"passive","items":{"section1231Gain":{"currency":"USD","amount":"-0.01"},"stateCode":""}}`); err != nil {
			return err
		}
		// 4) partnership_1065 with wrong method ("scorp_stock_basis"), key/payload id mismatch, unknown field, null field, duplicate documentRefIds.
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "bad-p1065-misc", 1, "2026-09-15", t1,
			`{"id":"different-id","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{"distributions":{"currency":"USD","amount":"0.00"},"unknownItem":1,"interestIncome":null},"capitalAccount":{"method":"scorp_stock_basis","beginningCapital":{"currency":"USD","amount":"0.00"},"contributions":{"currency":"USD","amount":"0.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"0.00"},"distributions":{"currency":"USD","amount":"0.00"},"endingCapital":{"currency":"USD","amount":"0.00"}},"documentRefIds":["doc-dup","doc-dup"],"unknownTop":true}`); err != nil {
			return err
		}
		// 5) >25 documentRefIds cap.
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "bad-doc-cap", 1, "2026-09-15", t1,
			fmt.Sprintf(`{"id":"bad-doc-cap","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{},"documentRefIds":[%s]}`, strings.Join(manyDocs, ","))); err != nil {
			return err
		}
		// 6) Secret screening in notes (PEM, BIP-39, xprv, WIF, hex256).
		for _, tc := range []struct {
			id, secret string
		}{
			{"bad-sec-pem", "-----BEGIN PRIVATE KEY-----"},
			{"bad-sec-bip39", mnemonicPhrase},
			{"bad-sec-xprv", xprvSecret},
			{"bad-sec-wif", wifSecret},
			{"bad-sec-hex", hexSecret},
		} {
			payload := fmt.Sprintf(`{"id":%q,"assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{},"notes":%q}`, tc.id, tc.secret)
			if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", tc.id, 1, "2026-09-15", t1, payload); err != nil {
				return err
			}
		}
		// 7) Invalid slug key.
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "Bad_Key", 1, "2026-09-15", t1,
			`{"id":"Bad_Key","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{}}`); err != nil {
			return err
		}
		// 8) Future schemaVersion=2 (active current + revision, and tombstoned revision).
		futureEnv, _ := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
			SchemaVersion: 2, Revision: "1", Status: EnvelopeStatusActive,
			EffectiveAt: "2026-09-15", RecordedAt: t1.Format(time.RFC3339),
			Payload: json.RawMessage(`{"id":"future-k1"}`),
		})
		futureRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(futureEnv)})
		if err := w.Put(K("privatebusinessk1", "future-k1"), futureRow); err != nil {
			return err
		}
		if err := w.Put(K("privatebusinessk1rev", "future-k1", FormatRevisionKey(1)), futureRow); err != nil {
			return err
		}
		futureTombEnv, _ := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
			SchemaVersion: 2, Revision: "1", Status: EnvelopeStatusTombstoned,
			EffectiveAt: "2026-09-15", RecordedAt: t1.Format(time.RFC3339),
		})
		futureTombRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(futureTombEnv)})
		if err := w.Put(K("privatebusinessk1rev", "future-k1-tomb", FormatRevisionKey(1)), futureTombRow); err != nil {
			return err
		}
		// 9) Orphan active revision without current row + zombie current row.
		orphanEnv, _ := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
			SchemaVersion: 1, Revision: "1", Status: EnvelopeStatusActive,
			EffectiveAt: "2026-09-15", RecordedAt: t1.Format(time.RFC3339),
			Payload: json.RawMessage(`{"id":"orphan-k1","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{}}`),
		})
		orphanRow, _ := json.Marshal(RevisionRecord{Revision: 1, Envelope: string(orphanEnv)})
		if err := w.Put(K("privatebusinessk1rev", "orphan-k1", FormatRevisionKey(1)), orphanRow); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "zombie-k1", 1, "2026-09-15", t1,
			`{"id":"zombie-k1","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{}}`); err != nil {
			return err
		}
		tombEnv, _ := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
			SchemaVersion: 1, Revision: "2", Status: EnvelopeStatusTombstoned,
			EffectiveAt: "2026-09-16", RecordedAt: t2.Format(time.RFC3339),
		})
		tombRow, _ := json.Marshal(RevisionRecord{Revision: 2, Envelope: string(tombEnv)})
		return w.Put(K("privatebusinessk1rev", "zombie-k1", FormatRevisionKey(2)), tombRow)
	}); err != nil {
		t.Fatal(err)
	}

	// VerifyStore must fail closed with ErrUnsupportedSchemaVersion.
	if _, err := VerifyStore(ctx, memTarget); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("VerifyStore on future PrivateBusinessK1 schemaVersion err = %v, want ErrUnsupportedSchemaVersion", err)
	}

	var got []IntegrityIssue
	if err := mem.View(ctx, func(r household.Reader) error {
		var err error
		_, got, err = VerifyReader(r, Version)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Valid records must produce 0 issues; no issue message may echo raw secret material.
	for _, g := range got {
		k := formatTargetKey(g.Key)
		if k == "cedar-lp-2026" || strings.HasPrefix(k, "cedar-lp-2026/") || strings.HasPrefix(k, "ok-") {
			t.Fatalf("valid PrivateBusinessK1 produced unexpected issue: %+v", g)
		}
		for _, leaked := range []string{xprvSecret, wifSecret, hexSecret, mnemonicPhrase} {
			if strings.Contains(g.Message, leaked) {
				t.Fatalf("VerifyReader echoed secret material in issue message: %+v", g)
			}
		}
	}

	hasIssue := func(collection, key, code, field, target, targetKey string) bool {
		for _, g := range got {
			if g.Collection == collection && formatTargetKey(g.Key) == key && g.Code == code && g.Field == field && g.Target == target && g.TargetKey == targetKey {
				return true
			}
		}
		return false
	}
	required := []struct {
		collection, key, code, field, target, targetKey string
	}{
		{"private_business_k1", "bad-roll-plus1", "invalid_json", "capitalAccount.endingCapital", "", ""},
		{"private_business_k1", "bad-roll-minus1", "invalid_json", "capitalAccount.endingCapital", "", ""},
		{"private_business_k1", "bad-dist-mismatch", "invalid_json", "capitalAccount.distributions", "", ""},
		{"private_business_k1", "bad-scorp-neg-end", "invalid_json", "capitalAccount.endingCapital", "", ""},
		{"private_business_k1", "bad-scorp-neg-beg", "invalid_json", "capitalAccount.beginningCapital", "", ""},
		{"private_business_k1", "bad-scorp-rules", "invalid_json", "ownershipPctBps", "", ""},
		{"private_business_k1", "bad-scorp-rules", "invalid_json", "items.guaranteedPayments", "", ""},
		{"private_business_k1", "bad-scorp-rules", "invalid_json", "items.qualifiedDividends", "", ""},
		{"private_business_k1", "bad-scorp-rules", "invalid_json", "items.stateCode", "", ""},
		{"private_business_k1", "bad-scorp-rules", "invalid_json", "capitalAccount.method", "", ""},
		{"private_business_k1", "bad-trust-rules", "invalid_json", "ownershipPctBps", "", ""},
		{"private_business_k1", "bad-trust-rules", "invalid_json", "items.guaranteedPayments", "", ""},
		{"private_business_k1", "bad-trust-rules", "invalid_json", "items.section1231Gain", "", ""},
		{"private_business_k1", "bad-trust-rules", "invalid_json", "items.section179Deduction", "", ""},
		{"private_business_k1", "bad-trust-rules", "invalid_json", "items.stateCode", "", ""},
		{"private_business_k1", "bad-trust-rules", "invalid_json", "capitalAccount", "", ""},
		{"private_business_k1", "bad-trust-neg1231", "invalid_json", "items.section1231Gain", "", ""},
		{"private_business_k1", "bad-trust-neg1231", "invalid_json", "items.stateCode", "", ""},
		{"private_business_k1", "bad-p1065-misc", "invalid_json", "id", "", ""},
		{"private_business_k1", "bad-p1065-misc", "invalid_json", "unknownTop", "", ""},
		{"private_business_k1", "bad-p1065-misc", "invalid_json", "items.unknownItem", "", ""},
		{"private_business_k1", "bad-p1065-misc", "invalid_json", "items.interestIncome", "", ""},
		{"private_business_k1", "bad-p1065-misc", "invalid_json", "capitalAccount.method", "", ""},
		{"private_business_k1", "bad-p1065-misc", "invalid_json", "documentRefIds[1]", "", ""},
		{"private_business_k1", "bad-doc-cap", "invalid_json", "documentRefIds", "", ""},
		{"private_business_k1", "bad-sec-pem", "invalid_json", "notes", "", ""},
		{"private_business_k1", "bad-sec-bip39", "invalid_json", "notes", "", ""},
		{"private_business_k1", "bad-sec-xprv", "invalid_json", "notes", "", ""},
		{"private_business_k1", "bad-sec-wif", "invalid_json", "notes", "", ""},
		{"private_business_k1", "bad-sec-hex", "invalid_json", "notes", "", ""},
		{"private_business_k1", "Bad_Key", "invalid_key", "", "", ""},
		{"private_business_k1_revision", "Bad_Key/00000000000000000001", "invalid_key", "", "", ""},
		{"private_business_k1", "future-k1", "invalid_json", "envelope_json", "", ""},
		{"private_business_k1_revision", "future-k1/00000000000000000001", "invalid_json", "envelope_json", "", ""},
		{"private_business_k1_revision", "future-k1-tomb/00000000000000000001", "invalid_json", "envelope_json", "", ""},
		{"private_business_k1_revision", "orphan-k1/00000000000000000001", "orphan_reference", "", "private_business_k1", "orphan-k1"},
		{"private_business_k1_revision", "zombie-k1/00000000000000000002", "tombstone_current_mismatch", "", "private_business_k1", "zombie-k1"},
	}
	for _, want := range required {
		if !hasIssue(want.collection, want.key, want.code, want.field, want.target, want.targetKey) {
			t.Fatalf("missing expected PrivateBusinessK1 issue %+v\nall got issues: %+v", want, got)
		}
	}
}

func TestVerifyStorePayrollBreakdownAndFinancialExceptionDetail(t *testing.T) {
	ctx := t.Context()
	_, mem := registerMemoryStore(t)
	t1 := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
	digest := strings.Repeat("a", 64)

	validPayrollSR := `{"id":"adp-payroll|payroll|pay-ok","sourceId":"adp-payroll","externalRecordId":"pay-ok","targetRef":"entity:alex","domain":"payroll","lifecycleState":"posted","effectiveDate":"2026-06-05","observedAt":"2026-06-05T12:00:00Z","importedAt":"2026-06-05T12:01:00Z","valuationPolicy":"observed","authorityRank":10,"amount":{"currency":"USD","amount":"3215.48"},"payloadDigest":"` + digest + `","payrollBreakdown":{"employer":"Acme Corp","grossPay":{"currency":"USD","amount":"5000.00"},"netPay":{"currency":"USD","amount":"3215.48"},"federalTaxWithheld":{"currency":"USD","amount":"550.00"},"stateTaxWithheld":{"currency":"USD","amount":"200.00"},"socialSecurityTax":{"currency":"USD","amount":"310.00"},"medicareTax":{"currency":"USD","amount":"72.50"},"preTaxRetirement":{"currency":"USD","amount":"400.00"},"rothRetirement":{"currency":"USD","amount":"100.00"},"hsaContribution":{"currency":"USD","amount":"100.00"},"healthInsurance":{"currency":"USD","amount":"52.02"}}}`
	badNonPayrollSR := `{"id":"adp-payroll|transactions|tx-bad","sourceId":"adp-payroll","externalRecordId":"tx-bad","targetRef":"bank:checking","domain":"transactions","lifecycleState":"posted","effectiveDate":"2026-06-05","observedAt":"2026-06-05T12:00:00Z","importedAt":"2026-06-05T12:01:00Z","valuationPolicy":"observed","authorityRank":10,"amount":{"currency":"USD","amount":"3215.48"},"payloadDigest":"` + digest + `","payrollBreakdown":{"employer":"Acme Corp","grossPay":{"currency":"USD","amount":"5000.00"},"netPay":{"currency":"USD","amount":"3215.48"}}}`
	badPayrollMathSR := `{"id":"adp-payroll|payroll|pay-bad-math","sourceId":"adp-payroll","externalRecordId":"pay-bad-math","targetRef":"entity:alex","domain":"payroll","lifecycleState":"posted","effectiveDate":"2026-06-05","observedAt":"2026-06-05T12:00:00Z","importedAt":"2026-06-05T12:01:00Z","valuationPolicy":"observed","authorityRank":10,"amount":{"currency":"USD","amount":"3215.49"},"payloadDigest":"` + digest + `","payrollBreakdown":{"employer":"Acme Corp","grossPay":{"currency":"USD","amount":"5000.00"},"netPay":{"currency":"USD","amount":"3215.48"},"federalTaxWithheld":{"currency":"USD","amount":"1000.00"}}}`

	validFinExc := `{"fingerprint":"recon:unreconciled_balance:2026-06-01_2026-06-30:bank_checking-0123456789ab","status":"resolved","financial":{"category":"unreconciled_balance","domain":"checking_savings","severity":"info","closeBlocking":false,"period":{"from":"2026-06-01","through":"2026-06-30"},"affectedTargets":["bank:checking"],"evidenceSummary":"Reconciled cleanly.","sourceRule":"reconcile-household","autoResolved":true,"resolvedReason":"Statement matched to $0.00."}}`
	badFinExc := `{"fingerprint":"recon:unreconciled_balance:2026-06-01_2026-06-30:bank_bad-0123456789ab","status":"open","financial":{"category":"bogus_category","domain":"checking_savings","severity":"blocking","closeBlocking":true,"period":{"from":"2026-06-30","through":"2026-06-01"},"affectedTargets":["bank:checking"],"evidenceSummary":"Bad.","sourceRule":"reconcile-household","autoResolved":true,"unknownFin":1}}`

	if err := mem.Update(ctx, func(w household.Writer) error {
		if err := writeC1Dual(t, w, "v1/sourcerecord", "v1/sourcerecordrev", "adp-payroll|payroll|pay-ok", 1, "2026-06-05", t1, validPayrollSR); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/sourcerecord", "v1/sourcerecordrev", "adp-payroll|transactions|tx-bad", 1, "2026-06-05", t1, badNonPayrollSR); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/sourcerecord", "v1/sourcerecordrev", "adp-payroll|payroll|pay-bad-math", 1, "2026-06-05", t1, badPayrollMathSR); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/exceptionstate", "v1/exceptionstaterev", "recon:unreconciled_balance:2026-06-01_2026-06-30:bank_checking-0123456789ab", 1, "2026-06-05", t1, validFinExc); err != nil {
			return err
		}
		return writeC1Dual(t, w, "v1/exceptionstate", "v1/exceptionstaterev", "recon:unreconciled_balance:2026-06-01_2026-06-30:bank_bad-0123456789ab", 1, "2026-06-05", t1, badFinExc)
	}); err != nil {
		t.Fatal(err)
	}

	var got []IntegrityIssue
	if err := mem.View(ctx, func(r household.Reader) error {
		var err error
		_, got, err = VerifyReader(r, Version)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	for _, g := range got {
		k := formatTargetKey(g.Key)
		if strings.HasPrefix(k, "adp-payroll|payroll|pay-ok") || strings.HasPrefix(k, "recon:unreconciled_balance:2026-06-01_2026-06-30:bank_checking-0123456789ab") {
			t.Fatalf("valid record produced unexpected issue: %+v", g)
		}
	}

	hasIssue := func(collection, key, code, field string) bool {
		for _, g := range got {
			if g.Collection == collection && formatTargetKey(g.Key) == key && g.Code == code && g.Field == field {
				return true
			}
		}
		return false
	}
	for _, want := range []struct {
		collection, key, code, field string
	}{
		{"source_record", "adp-payroll|transactions|tx-bad", "invalid_json", "payrollBreakdown"},
		{"source_record", "adp-payroll|payroll|pay-bad-math", "invalid_json", "payrollBreakdown.netPay"},
		{"exception_state", "recon:unreconciled_balance:2026-06-01_2026-06-30:bank_bad-0123456789ab", "invalid_json", "financial.category"},
		{"exception_state", "recon:unreconciled_balance:2026-06-01_2026-06-30:bank_bad-0123456789ab", "invalid_json", "financial.period.through"},
		{"exception_state", "recon:unreconciled_balance:2026-06-01_2026-06-30:bank_bad-0123456789ab", "invalid_json", "financial.autoResolved"},
		{"exception_state", "recon:unreconciled_balance:2026-06-01_2026-06-30:bank_bad-0123456789ab", "invalid_json", "financial.resolvedReason"},
		{"exception_state", "recon:unreconciled_balance:2026-06-01_2026-06-30:bank_bad-0123456789ab", "invalid_json", "financial.unknownFin"},
	} {
		if !hasIssue(want.collection, want.key, want.code, want.field) {
			t.Fatalf("missing expected integrity issue %+v\nall got: %+v", want, got)
		}
	}
}

func TestUpgradeV24ToV25C11EvidenceAndIntake(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()

	// 1. Fresh database opens at Version 25 with all 4 C11 STRICT tables and CHECK constraints.
	freshPath := filepath.Join(t.TempDir(), "fresh-v25.sqlite")
	freshDB, err := Open(ctx, freshPath)
	if err != nil {
		t.Fatalf("Open fresh v25: %v", err)
	}
	var gotVersion int
	if err := freshDB.QueryRowContext(ctx, "PRAGMA user_version").Scan(&gotVersion); err != nil {
		freshDB.Close()
		t.Fatal(err)
	}
	if gotVersion != Version {
		freshDB.Close()
		t.Fatalf("fresh DB version = %d, want %d", gotVersion, Version)
	}
	for _, tbl := range []string{"evidence_ref", "extraction_intake"} {
		if _, err := freshDB.ExecContext(ctx, "INSERT INTO "+tbl+"(id, revision, envelope_json) VALUES('bad', 0, '{}')"); err == nil {
			freshDB.Close()
			t.Fatalf("%s accepted revision=0", tbl)
		}
		if _, err := freshDB.ExecContext(ctx, "INSERT INTO "+tbl+"(id, revision, envelope_json) VALUES('bad', 1, 'not-json')"); err == nil {
			freshDB.Close()
			t.Fatalf("%s accepted invalid JSON", tbl)
		}
		if _, err := freshDB.ExecContext(ctx, "INSERT INTO "+tbl+"_revision(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 0, '{}')"); err == nil {
			freshDB.Close()
			t.Fatalf("%s_revision accepted revision=0", tbl)
		}
		if _, err := freshDB.ExecContext(ctx, "INSERT INTO "+tbl+"_revision(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 1, 'not-json')"); err == nil {
			freshDB.Close()
			t.Fatalf("%s_revision accepted invalid JSON", tbl)
		}
	}
	if err := freshDB.Close(); err != nil {
		t.Fatal(err)
	}

	// 2. Synthetic v24 DB with existing K-1 + budget rows upgrades cleanly to v25 with 0 altered rows.
	upgradePath := filepath.Join(t.TempDir(), "v24-to-v25.sqlite")
	v24DB, err := sql.Open("sqlite", upgradePath)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 24; i++ {
		if _, err := v24DB.ExecContext(ctx, migrations[i]); err != nil {
			v24DB.Close()
			t.Fatalf("apply migration %d: %v", i+1, err)
		}
	}
	if _, err := v24DB.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=24", applicationID)); err != nil {
		v24DB.Close()
		t.Fatal(err)
	}
	if _, err := v24DB.ExecContext(ctx, `INSERT INTO plan(id, revision, payload) VALUES('@cash', 'rev-v24-1', '{"cash_cents":123456,"as_of":"2026-06-01"}')`); err != nil {
		v24DB.Close()
		t.Fatal(err)
	}
	if err := v24DB.Close(); err != nil {
		t.Fatal(err)
	}

	// Read-only inspection of v24 must not upgrade it.
	if err := InspectRecords(ctx, upgradePath, func(r Reader, v int) error {
		if v != 24 {
			return fmt.Errorf("InspectRecords version = %d, want 24", v)
		}
		for _, col := range []string{"v1/evidenceref", "v1/evidencerefrev", "v1/extractionintake", "v1/extractionintakerev"} {
			rows, err := r.Scan(col, ScanOptions{})
			if err != nil || len(rows) != 0 {
				return fmt.Errorf("Scan(%s) on v24 = (%d, %v), want (0, nil)", col, len(rows), err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Upgrade v24 -> v25 via OpenStore.
	upgradedStore, err := OpenStore(ctx, upgradePath)
	if err != nil {
		t.Fatalf("OpenStore upgrade v24->v25: %v", err)
	}
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	shaA := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	shaB := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	evJSON := `{"id":"ev-v25-1","targetRef":"account:vanguard-1","fieldPath":"/balance","value":{"kind":"usd","usd":{"currency":"USD","amount":"123456.78"}},"canonicalValue":"usd:12345678","dataSourceId":"src-vanguard","dataSourceDomain":"balances","effectiveDate":"2026-06-01","observedAt":"2026-06-01T12:00:00Z","extractionMethod":"authoritative_feed","qualityState":"authoritative_observed","verificationStatus":"verified","evidenceDigest":"` + shaA + `"}`
	intakeJSON := `{"id":"intake-v25-1","documentRefId":"doc-stmt-2026","documentSha256":"` + shaA + `","documentProfile":"brokerage_statement","extractionMethod":"structured_parser","extractionAgent":"local-parser-v1","completeness":"complete","contentDigest":"` + shaB + `","extractedEvidenceIds":["ev-v25-1"],"conflictCount":0,"observedAt":"2026-06-01T12:00:00Z"}`
	if err := upgradedStore.Update(ctx, func(w Writer) error {
		if err := writeC1Dual(t, w, "v1/evidenceref", "v1/evidencerefrev", "ev-v25-1", 1, "2026-06-01", t1, evJSON); err != nil {
			return err
		}
		return writeC1Dual(t, w, "v1/extractionintake", "v1/extractionintakerev", "intake-v25-1", 1, "2026-06-01", t1, intakeJSON)
	}); err != nil {
		upgradedStore.Close()
		t.Fatal(err)
	}
	if err := upgradedStore.Close(); err != nil {
		t.Fatal(err)
	}

	postVerify, err := Verify(ctx, upgradePath)
	if err != nil {
		t.Fatalf("Verify upgraded v25: %v", err)
	}
	if postVerify.SchemaVersion != Version || len(postVerify.Records) != 77 {
		t.Fatalf("post-upgrade Verify = (v%d, %d cols), want (v%d, 77 cols)", postVerify.SchemaVersion, len(postVerify.Records), Version)
	}
	if postVerify.Records["plan"] != 1 || postVerify.Records["evidence_ref"] != 1 || postVerify.Records["evidence_ref_revision"] != 1 ||
		postVerify.Records["extraction_intake"] != 1 || postVerify.Records["extraction_intake_revision"] != 1 {
		t.Fatalf("unexpected post-upgrade counts: %+v", postVerify.Records)
	}
}

func TestMigration26StandingAuthorizationUpgradeAndConstraints(t *testing.T) {
	if !sqliteEnabled {
		t.Skip("SQLite disabled")
	}
	ctx := t.Context()

	// 1. Fresh DB reaches the latest schema Version (>= 26) and enforces STRICT + CHECK constraints on all 4 v26 tables.
	freshPath := filepath.Join(t.TempDir(), "fresh-v26.sqlite")
	freshDB, err := Open(ctx, freshPath)
	if err != nil {
		t.Fatalf("Open fresh DB: %v", err)
	}
	var gotVersion int
	if err := freshDB.QueryRowContext(ctx, "PRAGMA user_version").Scan(&gotVersion); err != nil {
		freshDB.Close()
		t.Fatal(err)
	}
	if gotVersion != Version || Version < 26 {
		freshDB.Close()
		t.Fatalf("fresh DB version = %d (storage.Version = %d), want %d (>= 26)", gotVersion, Version, Version)
	}
	for _, tbl := range []string{"standing_authorization", "standing_auth_usage"} {
		if _, err := freshDB.ExecContext(ctx, "INSERT INTO "+tbl+"(id, revision, envelope_json) VALUES('bad', 0, '{}')"); err == nil {
			freshDB.Close()
			t.Fatalf("%s accepted revision=0", tbl)
		}
		if _, err := freshDB.ExecContext(ctx, "INSERT INTO "+tbl+"(id, revision, envelope_json) VALUES('bad', 1, 'not-json')"); err == nil {
			freshDB.Close()
			t.Fatalf("%s accepted invalid JSON", tbl)
		}
		if _, err := freshDB.ExecContext(ctx, "INSERT INTO "+tbl+"_revision(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 0, '{}')"); err == nil {
			freshDB.Close()
			t.Fatalf("%s_revision accepted revision=0", tbl)
		}
		if _, err := freshDB.ExecContext(ctx, "INSERT INTO "+tbl+"_revision(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 1, 'not-json')"); err == nil {
			freshDB.Close()
			t.Fatalf("%s_revision accepted invalid JSON", tbl)
		}
	}
	if err := freshDB.Close(); err != nil {
		t.Fatal(err)
	}

	// 2. Synthetic databases at user_version=1, 5, and 25 upgrade cleanly to v26 with 0 altered rows.
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	grantJSON := string(mustMarshalStandingAuth(t, testValidStandingAuthMap("grant-v26-1")))
	usage := testValidStandingAuthUsageMap("usage-v26-1")
	usage["grantId"] = "grant-v26-1"
	usage["recordedAsOf"] = "2026-06-01"
	usage["periodKey"] = "2026-06"
	usageJSON := string(mustMarshalStandingAuth(t, usage))

	for _, startVer := range []int{1, 5, 25} {
		t.Run(fmt.Sprintf("upgrade_v%d_to_v26", startVer), func(t *testing.T) {
			upgradePath := filepath.Join(t.TempDir(), fmt.Sprintf("v%d-to-v26.sqlite", startVer))
			oldDB, err := sql.Open("sqlite", upgradePath)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < startVer; i++ {
				if _, err := oldDB.ExecContext(ctx, migrations[i]); err != nil {
					oldDB.Close()
					t.Fatalf("apply migration %d: %v", i+1, err)
				}
			}
			if _, err := oldDB.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=%d", applicationID, startVer)); err != nil {
				oldDB.Close()
				t.Fatal(err)
			}
			if _, err := oldDB.ExecContext(ctx, `INSERT INTO plan(id, revision, payload) VALUES('@cash', 'rev-pre-v26', '{"cash_cents":543210,"as_of":"2026-06-01"}')`); err != nil {
				oldDB.Close()
				t.Fatal(err)
			}
			if err := oldDB.Close(); err != nil {
				t.Fatal(err)
			}

			// Read-only inspection of pre-v26 DB must not upgrade it and must scan all 4 new collections as empty.
			if err := InspectRecords(ctx, upgradePath, func(r Reader, v int) error {
				if v != startVer {
					return fmt.Errorf("InspectRecords version = %d, want %d", v, startVer)
				}
				for _, col := range []string{"v1/standingauthorization", "v1/standingauthorizationrev", "v1/standingauthusage", "v1/standingauthusagerev"} {
					rows, err := r.Scan(col, ScanOptions{})
					if err != nil || len(rows) != 0 {
						return fmt.Errorf("Scan(%s) on v%d = (%d, %v), want (0, nil)", col, startVer, len(rows), err)
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			// Upgrade to v26 via OpenStore and write active StandingAuthorization + StandingAuthorizationUsage records.
			upgradedStore, err := OpenStore(ctx, upgradePath)
			if err != nil {
				t.Fatalf("OpenStore upgrade v%d->v26: %v", startVer, err)
			}
			if err := upgradedStore.Update(ctx, func(w Writer) error {
				if err := writeC1Dual(t, w, "v1/standingauthorization", "v1/standingauthorizationrev", "grant-v26-1", 1, "2026-06-01", t1, grantJSON); err != nil {
					return err
				}
				return writeC1Dual(t, w, "v1/standingauthusage", "v1/standingauthusagerev", "usage-v26-1", 1, "2026-06-01", t1, usageJSON)
			}); err != nil {
				upgradedStore.Close()
				t.Fatal(err)
			}
			if err := upgradedStore.Close(); err != nil {
				t.Fatal(err)
			}

			postVerify, err := Verify(ctx, upgradePath)
			if err != nil {
				t.Fatalf("Verify upgraded v%d->v26: %v", startVer, err)
			}
			if postVerify.SchemaVersion != Version || len(postVerify.Records) != 77 {
				t.Fatalf("post-upgrade Verify = (v%d, %d cols), want (v%d, 77 cols)", postVerify.SchemaVersion, len(postVerify.Records), Version)
			}
			if postVerify.Records["plan"] != 1 ||
				postVerify.Records["standing_authorization"] != 1 || postVerify.Records["standing_authorization_revision"] != 1 ||
				postVerify.Records["standing_auth_usage"] != 1 || postVerify.Records["standing_auth_usage_revision"] != 1 {
				t.Fatalf("unexpected post-upgrade counts: %+v", postVerify.Records)
			}
		})
	}
}
