package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestUpgradeLegacyThenVersionOne(t *testing.T) {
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
	if _, err = db.Exec("DROP TABLE hsa_receipt; DROP TABLE real_estate_property; DROP TABLE equity_grant; DROP TABLE household_currency_record; DROP TABLE investment_flow; DROP TABLE investment_valuation; DROP TABLE investment_account; DROP TABLE brokerage_statement; DROP TABLE account_transfer; DROP TABLE household_review; DROP TABLE review_dataset; DROP TABLE reference_data; ALTER TABLE quote DROP COLUMN as_of; ALTER TABLE quote DROP COLUMN source; ALTER TABLE scenario DROP COLUMN archived_at; ALTER TABLE scenario DROP COLUMN budget_cash_source; PRAGMA user_version=1"); err != nil {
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
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "existing.sqlite")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO scenario(id,name,revision,budget_cash_source) VALUES('default','Saved',4,'opening');
 INSERT INTO scenario_assumption(scenario_id,field,value) VALUES('default','years','10');
 DROP TABLE hsa_receipt; DROP TABLE real_estate_property; DROP TABLE equity_grant; DROP TABLE household_currency_record; DROP TABLE investment_flow; DROP TABLE investment_valuation; DROP TABLE investment_account; ALTER TABLE scenario DROP COLUMN archived_at; PRAGMA user_version=5;`)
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
