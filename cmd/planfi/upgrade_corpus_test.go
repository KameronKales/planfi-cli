//go:build !planfi_nosqlite

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

var updateUpgradeCorpus = flag.Bool("update-upgrade-corpus", false, "regenerate golden fixtures under testdata/upgrade-corpus/")
var updateSchema13Corpus = flag.Bool("update-schema13-corpus", false, "regenerate only the v0.1.0-schema13 golden fixture without modifying frozen pre-v13 binaries")

type upgradeCorpusManifest struct {
	SnapshotID                    string                         `json:"snapshotId"`
	CapturedAtVersion             string                         `json:"capturedAtVersion"`
	InitialSchemaVersion          int                            `json:"initialSchemaVersion"`
	ExpectedUpgradedSchemaVersion int                            `json:"expectedUpgradedSchemaVersion"`
	ExpectedVerify                upgradeCorpusExpectedVerify    `json:"expectedVerify"`
	ExpectedTotals                upgradeCorpusExpectedTotals    `json:"expectedTotals"`
	ExpectedForecasts             *upgradeCorpusExpectedForecast `json:"expectedForecasts,omitempty"`
}

type upgradeCorpusExpectedVerify struct {
	Valid         bool             `json:"valid"`
	SchemaVersion int              `json:"schemaVersion"`
	Records       map[string]int64 `json:"records"`
	IssueCount    int              `json:"issueCount"`
}

type upgradeCorpusExpectedTotals struct {
	CashBalance                string `json:"cashBalance,omitempty"`
	CashRevision               string `json:"cashRevision,omitempty"`
	MinPlanHistorySeq          int64  `json:"minPlanHistorySeq,omitempty"`
	HistoryStartSinceMs        int64  `json:"historyStartSinceMs,omitempty"`
	PlanHistoryActor           string `json:"planHistoryActor,omitempty"`
	BudgetMonth                string `json:"budgetMonth,omitempty"`
	BudgetMonthOpeningCash     string `json:"budgetMonthOpeningCash,omitempty"`
	BudgetMonthIncome          string `json:"budgetMonthIncome,omitempty"`
	BudgetMonthExpenses        string `json:"budgetMonthExpenses,omitempty"`
	BudgetMonthEndingCash      string `json:"budgetMonthEndingCash,omitempty"`
	OverrideMonth              string `json:"overrideMonth,omitempty"`
	OverrideMonthExpenses      string `json:"overrideMonthExpenses,omitempty"`
	OverrideMonthEndingCash    string `json:"overrideMonthEndingCash,omitempty"`
	BankJournalPostingCount    int    `json:"bankJournalPostingCount,omitempty"`
	BankReconciliationCount    int    `json:"bankReconciliationCount,omitempty"`
	BankReconciliationClose    string `json:"bankReconciliationClose,omitempty"`
	MerchantRuleCount          int    `json:"merchantRuleCount,omitempty"`
	BrokerageAccountCount      int    `json:"brokerageAccountCount,omitempty"`
	BrokerageTotalValuation    string `json:"brokerageTotalValuation,omitempty"`
	BrokerageTotalCostBasis    string `json:"brokerageTotalCostBasis,omitempty"`
	BrokerageTaxableCash       string `json:"brokerageTaxableCash,omitempty"`
	LoanID                     string `json:"loanId,omitempty"`
	LoanRemainingPrincipal     string `json:"loanRemainingPrincipal,omitempty"`
	LoanEscrowBalance          string `json:"loanEscrowBalance,omitempty"`
	EquityGrantID              string `json:"equityGrantId,omitempty"`
	EquityGrantRevision        string `json:"equityGrantRevision,omitempty"`
	EquityGrantTotalShares     string `json:"equityGrantTotalShares,omitempty"`
	HSAReceiptID               string `json:"hsaReceiptId,omitempty"`
	HSAReceiptRevision         string `json:"hsaReceiptRevision,omitempty"`
	HSAUnreimbursedTotal       string `json:"hsaUnreimbursedTotal,omitempty"`
	RealEstatePropertyID       string `json:"realEstatePropertyId,omitempty"`
	RealEstatePropertyRevision string `json:"realEstatePropertyRevision,omitempty"`
	RealEstatePurchasePrice    string `json:"realEstatePurchasePrice,omitempty"`
	RealEstateAdjustedBasis    string `json:"realEstateAdjustedBasis,omitempty"`
	ReimbursementClaimID       string `json:"reimbursementClaimId,omitempty"`
	ReimbursementOutstanding   string `json:"reimbursementOutstanding,omitempty"`
	ActiveScenarioCount        int    `json:"activeScenarioCount,omitempty"`
	ArchivedScenarioCount      int    `json:"archivedScenarioCount,omitempty"`
	ArchivedScenarioID         string `json:"archivedScenarioId,omitempty"`
	BaseScenarioRevision       string `json:"baseScenarioRevision,omitempty"`
	QuoteSymbol                string `json:"quoteSymbol,omitempty"`
	QuotePrice                 string `json:"quotePrice,omitempty"`
	ReportingCurrency          string `json:"reportingCurrency,omitempty"`
	FXPair                     string `json:"fxPair,omitempty"`
	FXRate                     string `json:"fxRate,omitempty"`
}

type upgradeCorpusExpectedForecast struct {
	V6 upgradeCorpusForecastPin `json:"v6"`
	V7 upgradeCorpusForecastPin `json:"v7"`
}

type upgradeCorpusForecastPin struct {
	ReceiptFile      string   `json:"receiptFile"`
	Scenario         string   `json:"scenario"`
	ScenarioRevision string   `json:"scenarioRevision"`
	AccountIDs       []string `json:"accountIds,omitempty"`
	Months           int      `json:"months"`
	RowCount         int      `json:"rowCount"`
	OpeningNetWorth  string   `json:"openingNetWorth"`
	ClosingNetWorth  string   `json:"closingNetWorth"`
	OpeningCash      string   `json:"openingCash"`
	ClosingCash      string   `json:"closingCash"`
}

func upgradeCorpusRoot() string {
	return filepath.Join("..", "..", "testdata", "upgrade-corpus")
}

func mustParseUSD(t *testing.T, amount string) planning.USD {
	t.Helper()
	u, err := planning.ParseUSD(amount)
	if err != nil {
		t.Fatalf("ParseUSD(%q): %v", amount, err)
	}
	return u
}

func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func snapshotDirHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	hashes := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.HasSuffix(rel, "-wal") || strings.HasSuffix(rel, "-shm") {
			t.Fatalf("unexpected SQLite sidecar file inside corpus: %s", rel)
		}
		hashes[rel] = fileSHA256(t, path)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return hashes
}

func copyFixtureFile(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(dst), err)
	}
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("open %s: %v", src, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatalf("create %s: %v", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		t.Fatalf("copy %s -> %s: %v", src, dst, err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close %s: %v", dst, err)
	}
}

func writeJSONLF(t *testing.T, path string, value any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(value); err != nil {
		t.Fatalf("encode %s: %v", path, err)
	}
	data := bytes.ReplaceAll(buf.Bytes(), []byte("\r\n"), []byte("\n"))
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func compactSQLiteFixture(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open sqlite for compaction %s: %v", path, err)
	}
	if _, err := db.Exec("PRAGMA journal_mode=DELETE; VACUUM;"); err != nil {
		db.Close()
		t.Fatalf("compact sqlite %s: %v", path, err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close compacted sqlite %s: %v", path, err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		_ = os.Remove(path + suffix)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatalf("chmod compacted sqlite %s: %v", path, err)
	}
}

func loadManifest(t *testing.T, path string) upgradeCorpusManifest {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read manifest %s: %v", path, err)
	}
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("manifest %s has UTF-8 BOM", path)
	}
	if bytes.Contains(data, []byte("\r\n")) {
		t.Fatalf("manifest %s contains CRLF line endings", path)
	}
	var m upgradeCorpusManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("decode manifest %s: %v", path, err)
	}
	return m
}

func regenerateUpgradeCorpus(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	root := upgradeCorpusRoot()
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatalf("mkdir %s: %v", root, err)
	}

	buildLegacyPreV1Fixture(t, ctx, filepath.Join(root, "legacy-pre-v1"))
	buildV6PreInventoryFixture(t, ctx, filepath.Join(root, "v6-pre-inventory"))
	buildV010Schema12AndReceipts(t, ctx, filepath.Join(root, "v0.1.0-schema12"), filepath.Join(root, "receipts"))
}

func buildLegacyPreV1Fixture(t *testing.T, ctx context.Context, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	dbPath := filepath.Join(dir, "budget.sqlite")
	_ = os.Remove(dbPath)

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	legacySQL := `
CREATE TABLE plan(id TEXT PRIMARY KEY, revision TEXT NOT NULL, payload TEXT NOT NULL);
CREATE TABLE history_start(singleton INTEGER PRIMARY KEY CHECK(singleton=1), since_ms INTEGER NOT NULL);
CREATE TABLE plan_history(seq INTEGER PRIMARY KEY, at_ms INTEGER NOT NULL, actor TEXT NOT NULL DEFAULT 'unattributed', id TEXT NOT NULL, old_payload TEXT, new_payload TEXT);
INSERT INTO history_start VALUES(1, 1705276800000);
INSERT INTO plan VALUES('@cash', 'rev-legacy-cash-1', '{"as_of":"2024-01-15","cash_cents":142783}');
INSERT INTO plan VALUES('legacy-salary', 'rev-legacy-inc-1', '{"id":"legacy-salary","name":"Alder Legacy Salary","kind":"income","amount_cents":421567,"frequency":"monthly","start_date":"2024-01-15"}');
INSERT INTO plan VALUES('legacy-rent', 'rev-legacy-bill-1', '{"id":"legacy-rent","name":"Alder Legacy Rent","kind":"expense","amount_cents":187549,"frequency":"monthly","start_date":"2024-01-20"}');
INSERT INTO plan_history VALUES(17, 1705276800500, 'local', '@cash', NULL, '{"as_of":"2024-01-15","cash_cents":142783}');
CREATE TRIGGER history_INSERT AFTER INSERT ON plan BEGIN INSERT INTO plan_history(at_ms,id,old_payload,new_payload) VALUES(1,NEW.id,NULL,NEW.payload); END;
CREATE TRIGGER history_UPDATE AFTER UPDATE ON plan BEGIN INSERT INTO plan_history(at_ms,id,old_payload,new_payload) VALUES(1,NEW.id,OLD.payload,NEW.payload); END;
CREATE TRIGGER history_DELETE AFTER DELETE ON plan BEGIN INSERT INTO plan_history(at_ms,id,old_payload,new_payload) VALUES(1,OLD.id,OLD.payload,NULL); END;
`
	if _, err := db.Exec(legacySQL); err != nil {
		db.Close()
		t.Fatalf("seed legacy db: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}
	compactSQLiteFixture(t, dbPath)

	// Upgrade a temp copy to compute exact post-upgrade verification manifest.
	workPath := filepath.Join(t.TempDir(), "legacy-check.sqlite")
	copyFixtureFile(t, dbPath, workPath)
	h, err := planning.Open(ctx, workPath)
	if err != nil {
		t.Fatalf("open upgraded legacy copy: %v", err)
	}
	defer h.Close()
	ver, err := h.Verify(ctx)
	if err != nil || !ver.Valid || len(ver.Issues) != 0 {
		t.Fatalf("verify upgraded legacy copy: %+v (%v)", ver, err)
	}
	bm, err := h.MonthlyBudget(ctx, "2024-01")
	if err != nil {
		t.Fatalf("legacy MonthlyBudget(2024-01): %v", err)
	}
	_, okOpen := bm.Opening.Value()
	closeCash, okClose := bm.Closing.Value()
	if okOpen || !okClose {
		t.Fatalf("legacy 2024-01 budget expected mid-month unknown opening and known closing: %+v", bm)
	}

	manifest := upgradeCorpusManifest{
		SnapshotID:                    "legacy-pre-v1",
		CapturedAtVersion:             engine.Version(),
		InitialSchemaVersion:          0,
		ExpectedUpgradedSchemaVersion: storage.Version,
		ExpectedVerify: upgradeCorpusExpectedVerify{
			Valid:         ver.Valid,
			SchemaVersion: ver.SchemaVersion,
			Records:       ver.Records,
			IssueCount:    len(ver.Issues),
		},
		ExpectedTotals: upgradeCorpusExpectedTotals{
			CashBalance:           "1427.83",
			CashRevision:          "rev-legacy-cash-1",
			MinPlanHistorySeq:     17,
			HistoryStartSinceMs:   1705276800000,
			PlanHistoryActor:      "local",
			BudgetMonth:           "2024-01",
			BudgetMonthIncome:     bm.Income.String(),
			BudgetMonthExpenses:   bm.Expenses.String(),
			BudgetMonthEndingCash: closeCash.String(),
		},
	}
	writeJSONLF(t, filepath.Join(dir, "manifest.json"), manifest)
}

func buildV6PreInventoryFixture(t *testing.T, ctx context.Context, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	dbPath := filepath.Join(dir, "household.sqlite")
	_ = os.Remove(dbPath)

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open v6 db: %v", err)
	}
	for i := 1; i <= 6; i++ {
		sqlBytes, err := os.ReadFile(filepath.Join("..", "..", "internal", "storage", fmt.Sprintf("%03d.sql", i)))
		if err != nil {
			db.Close()
			t.Fatalf("read migration %03d.sql: %v", i, err)
		}
		if _, err := db.Exec(string(sqlBytes)); err != nil {
			db.Close()
			t.Fatalf("apply migration %03d.sql: %v", i, err)
		}
	}
	const appID = 0x504c4649
	if _, err := db.Exec(fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=6;", appID)); err != nil {
		db.Close()
		t.Fatalf("set v6 pragmas: %v", err)
	}

	seedSQL := `
UPDATE history_start SET since_ms = 1767139200000 WHERE singleton = 1;
INSERT INTO plan(id, revision, payload) VALUES('@cash', 'v6-cash-rev', '{"as_of":"2025-12-31","cash_cents":8899}');
UPDATE plan_history SET at_ms = 1767139200500, actor = 'local';
INSERT INTO scenario(id, name, revision, budget_cash_source, archived_at) VALUES('base', 'Alder V6 Base', 4, 'opening', NULL);
INSERT INTO scenario_assumption(scenario_id, field, value) VALUES
  ('base', 'age', '40'),
  ('base', 'retirementAge', '65'),
  ('base', 'years', '30'),
  ('base', 'lifeExpectancy', '90'),
  ('base', 'desiredAnnualSpend', '36000'),
  ('base', 'safeWithdrawalRate', '0.04'),
  ('base', 'inflationRate', '0.02');
INSERT INTO scenario_account(scenario_id, kind, assumptions) VALUES
  ('base', 'stocks', '{"initialValue":25000,"monthlyContribution":300,"annualAppreciationRate":0.05}'),
  ('base', 'cash', '{"initialValue":5000,"monthlyContribution":100,"annualAppreciationRate":0.01}');
INSERT INTO scenario(id, name, revision, budget_cash_source, archived_at) VALUES('archived-plan', 'Alder V6 Archived', 7, NULL, '2025-12-31');
INSERT INTO scenario_assumption(scenario_id, field, value) VALUES
  ('archived-plan', 'age', '40'),
  ('archived-plan', 'years', '10');
INSERT INTO scenario_account(scenario_id, kind, assumptions) VALUES
  ('archived-plan', 'stocks', '{"initialValue":12000,"monthlyContribution":100,"annualAppreciationRate":0.04}'),
  ('archived-plan', 'cash', '{"initialValue":2500,"monthlyContribution":50,"annualAppreciationRate":0.01}');
INSERT INTO quote(symbol, price_usd, as_of, source) VALUES('SYNTH-US', 284.35, '2025-12-31T20:00:00Z', 'synthetic-corpus');
`
	if _, err := db.Exec(seedSQL); err != nil {
		db.Close()
		t.Fatalf("seed v6 db: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close v6 db: %v", err)
	}
	compactSQLiteFixture(t, dbPath)

	workPath := filepath.Join(t.TempDir(), "v6-check.sqlite")
	copyFixtureFile(t, dbPath, workPath)
	h, err := planning.Open(ctx, workPath)
	if err != nil {
		t.Fatalf("open upgraded v6 copy: %v", err)
	}
	defer h.Close()
	ver, err := h.Verify(ctx)
	if err != nil || !ver.Valid || len(ver.Issues) != 0 {
		t.Fatalf("verify upgraded v6 copy: %+v (%v)", ver, err)
	}

	manifest := upgradeCorpusManifest{
		SnapshotID:                    "v6-pre-inventory",
		CapturedAtVersion:             engine.Version(),
		InitialSchemaVersion:          6,
		ExpectedUpgradedSchemaVersion: storage.Version,
		ExpectedVerify: upgradeCorpusExpectedVerify{
			Valid:         ver.Valid,
			SchemaVersion: ver.SchemaVersion,
			Records:       ver.Records,
			IssueCount:    len(ver.Issues),
		},
		ExpectedTotals: upgradeCorpusExpectedTotals{
			CashBalance:           "88.99",
			CashRevision:          "v6-cash-rev",
			MinPlanHistorySeq:     1,
			HistoryStartSinceMs:   1767139200000,
			PlanHistoryActor:      "local",
			ActiveScenarioCount:   1,
			ArchivedScenarioCount: 1,
			ArchivedScenarioID:    "archived-plan",
			BaseScenarioRevision:  "4",
			QuoteSymbol:           "SYNTH-US",
			QuotePrice:            "284.35",
		},
	}
	writeJSONLF(t, filepath.Join(dir, "manifest.json"), manifest)
}

func buildV010Schema12AndReceipts(t *testing.T, ctx context.Context, dir, receiptsDir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.MkdirAll(receiptsDir, 0755); err != nil {
		t.Fatalf("mkdir %s: %v", receiptsDir, err)
	}
	dbPath := filepath.Join(dir, "household.sqlite")
	_ = os.Remove(dbPath)

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open v0.1.0-schema12 db: %v", err)
	}

	// 1. Budget: opening cash $6,342.19, recurring income $8,412.37, bills $2,145.83 + $187.46, plus 2026-02 bill override.
	cashRev, err := h.SetOpeningCash(ctx, "2026-01-01", mustParseUSD(t, "6342.19"), "")
	if err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "alder-salary",
		Name:      "Alder Household Salary",
		Kind:      planning.Income,
		Frequency: planning.Monthly,
		StartDate: "2026-01-01",
		Amount:    mustParseUSD(t, "8412.37"),
	}, ""); err != nil {
		t.Fatalf("SaveEntry salary: %v", err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "alder-housing",
		Name:      "Alder Housing Reserve",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2026-01-05",
		Amount:    mustParseUSD(t, "2145.83"),
	}, ""); err != nil {
		t.Fatalf("SaveEntry housing: %v", err)
	}
	utilRev, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "alder-utilities",
		Name:      "Alder Municipal Utilities",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2026-01-12",
		Amount:    mustParseUSD(t, "187.46"),
	}, "")
	if err != nil {
		t.Fatalf("SaveEntry utilities: %v", err)
	}
	overrideAmt := mustParseUSD(t, "212.95")
	if _, err := h.SetBillOverride(ctx, planning.BillOverrideRequest{
		ID:       "alder-utilities",
		Month:    "2026-02",
		Amount:   &overrideAmt,
		Revision: utilRev,
	}); err != nil {
		t.Fatalf("SetBillOverride: %v", err)
	}

	// 2. Bank postings: merchant rule, manual checking postings, card CSV posting, finished reconciliation.
	if _, err := h.SaveMerchantRule(ctx, planning.MerchantRule{
		ID:            "alder-grocer-rule",
		Destination:   "checking",
		PayeeContains: "Alder Corner Market",
		Category:      "groceries",
	}); err != nil {
		t.Fatalf("SaveMerchantRule: %v", err)
	}
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "alder-grocery-1",
		Destination: "checking",
		Date:        "2026-01-14",
		Payee:       "Alder Corner Market",
		Amount:      mustParseUSD(t, "-143.27"),
		Category:    "groceries",
	}); err != nil {
		t.Fatalf("SaveManualPosting grocery: %v", err)
	}
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "alder-travel-exp",
		Destination: "checking",
		Date:        "2026-01-16",
		Payee:       "Synthetic Regional Rail",
		Amount:      mustParseUSD(t, "-289.54"),
		Category:    "travel",
	}); err != nil {
		t.Fatalf("SaveManualPosting travel exp: %v", err)
	}
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "alder-travel-repay",
		Destination: "checking",
		Date:        "2026-01-22",
		Payee:       "Alder Employer Reimbursement",
		Amount:      mustParseUSD(t, "100.00"),
		Category:    "travel",
	}); err != nil {
		t.Fatalf("SaveManualPosting travel repay: %v", err)
	}
	mortPmtPosting, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "alder-mortgage-pmt-1",
		Destination: "checking",
		Date:        "2026-01-25",
		Payee:       "Alder Home Servicer",
		Amount:      mustParseUSD(t, "-2487.63"),
	})
	if err != nil {
		t.Fatalf("SaveManualPosting mortgage payment: %v", err)
	}

	// Credit card posting via CSV import so both checking and card registers are populated.
	cardCSV := "Date,Payee,Ref,Amount\n2026-01-18,Alder Corner Market,ALDER-CARD-01,-56.73\n"
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "alder-card",
		BankID:      "999999999",
		AccountID:   "ALDER-CARD-0001",
		Statement:   cardCSV,
		CSVMapping: &planning.BankCSVMapping{
			AccountType:     "credit-card",
			Currency:        "USD",
			DateFormat:      "YYYY-MM-DD",
			DateColumn:      "Date",
			PayeeColumn:     "Payee",
			ReferenceColumn: "Ref",
			AmountColumn:    "Amount",
		},
	}); err != nil {
		t.Fatalf("ImportBankStatement alder-card: %v", err)
	}

	// Finish checking reconciliation on 2026-01-31:
	// Opening $6,342.19 - $143.27 - $289.54 + $100.00 - $2,487.63 = $3,521.75.
	reconClose := mustParseUSD(t, "3521.75")
	if _, err := h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{
		Destination: "checking",
		Date:        "2026-01-31",
		Opening: &planning.DatedCash{
			Date:   "2026-01-01",
			Amount: mustParseUSD(t, "6342.19"),
		},
		BankClose: &reconClose,
	}); err != nil {
		t.Fatalf("FinishBankReconciliation: %v", err)
	}

	// 3. Brokerage lots & inventory: alder-taxable (SYNTH-US lot + trade + dividend -> cash $1,234.56) and alder-hsa + investment flow.
	taxableDetail, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "alder-taxable",
			Name:        "Alder Taxable Brokerage",
			Owners:      []string{"Morgan"},
			Institution: "Synthetic Brokerage",
			Kind:        "brokerage",
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(mustParseUSD(t, "11234.56")),
			Holdings: []planning.InvestmentHolding{{
				Name:       "Settled Cash",
				AssetClass: planning.RebalancingHoldingsAssetClassKindCash,
				Value:      mustParseUSD(t, "11234.56"),
			}},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount alder-taxable: %v", err)
	}
	taxableDetail, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  "alder-taxable",
		Revision: taxableDetail.Revision,
		Trade: planning.BrokerageTrade{
			ID:         "alder-buy-synth-1",
			Date:       "2026-01-15",
			Side:       "buy",
			Symbol:     "SYNTH-US",
			Shares:     35,
			Price:      mustParseUSD(t, "286.12"),
			Commission: mustParseUSD(t, "0.00"),
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageTrade: %v", err)
	}
	taxableDetail, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  "alder-taxable",
		Revision: taxableDetail.Revision,
		Dividend: planning.BrokerageDividend{
			ID:           "alder-div-synth-1",
			Date:         "2026-01-31",
			Symbol:       "SYNTH-US",
			Amount:       mustParseUSD(t, "14.20"),
			TaxCharacter: "qualified",
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageDividend: %v", err)
	}

	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "alder-hsa",
			Name:        "Alder Family HSA",
			Owners:      []string{"Morgan"},
			Institution: "Synthetic HSA",
			Kind:        "hsa",
			OpenedOn:    "2021-01-01",
			AsOf:        "2026-01-31",
			Balance:     planning.KnownBalance(mustParseUSD(t, "8765.43")),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount alder-hsa: %v", err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
		ID:        "alder-hsa-contrib-2026",
		Date:      "2026-01-15",
		ToAccount: "alder-hsa",
		Amount:    mustParseUSD(t, "358.33"),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow: %v", err)
	}

	// 4. Scenarios & offline synthetic quote.
	samplePlanBytes, err := os.ReadFile(filepath.Join("..", "..", "examples", "plan.json"))
	if err != nil {
		t.Fatalf("read examples/plan.json: %v", err)
	}
	var samplePlan planning.Plan
	if err := json.Unmarshal(samplePlanBytes, &samplePlan); err != nil {
		t.Fatalf("decode examples/plan.json: %v", err)
	}
	if _, err := h.CreateScenario(ctx, "base", samplePlan); err != nil {
		t.Fatalf("CreateScenario base: %v", err)
	}
	linkedInfo, err := h.ForkScenario(ctx, "base", "budget-linked", "1")
	if err != nil {
		t.Fatalf("ForkScenario budget-linked: %v", err)
	}
	if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
		Scenario: "budget-linked",
		Action:   "link",
		Month:    "2026-01",
		Revision: linkedInfo.Revision,
	}); err != nil {
		t.Fatalf("UseBudgetCash budget-linked: %v", err)
	}
	draftInfo, err := h.ForkScenario(ctx, "base", "prior-draft", "1")
	if err != nil {
		t.Fatalf("ForkScenario prior-draft: %v", err)
	}
	if _, err := h.ArchiveScenario(ctx, "prior-draft", draftInfo.Revision); err != nil {
		t.Fatalf("ArchiveScenario prior-draft: %v", err)
	}

	quotePrice, err := planning.ParseUnitPrice("294.75")
	if err != nil {
		t.Fatalf("ParseUnitPrice: %v", err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
		Symbol: "SYNTH-US",
		Price:  quotePrice,
		AsOf:   time.Date(2026, 1, 31, 20, 0, 0, 0, time.UTC),
		Source: "synthetic-corpus",
	}}); err != nil {
		t.Fatalf("SaveQuotes: %v", err)
	}

	// 5. Loans: alder-mortgage ($312,450.75, 6.125%) + recorded payment + escrow disbursement.
	mortAPR := 0.06125
	mortTerm := 360
	openEscrow := mustParseUSD(t, "1250.00")
	minPmt := mustParseUSD(t, "2087.18")
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:                 "alder-mortgage",
		Date:               "2026-01-01",
		Principal:          mustParseUSD(t, "312450.75"),
		OpeningEscrow:      &openEscrow,
		DefaultAPR:         &mortAPR,
		DefaultMinPayment:  &minPmt,
		OriginalTermMonths: &mortTerm,
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	pmtEscrow := mustParseUSD(t, "400.45")
	if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
		LoanID:      "alder-mortgage",
		Principal:   mustParseUSD(t, "492.38"),
		Interest:    mustParseUSD(t, "1594.80"),
		Escrow:      &pmtEscrow,
		Destination: "checking",
		FITID:       "alder-mortgage-pmt-1",
		Revision:    mortPmtPosting.Revision,
	}); err != nil {
		t.Fatalf("RecordLoanPayment: %v", err)
	}
	if _, err := h.RecordEscrowDisbursement(ctx, planning.EscrowDisbursement{
		LoanID:   "alder-mortgage",
		ID:       "alder-tax-disb-1",
		Date:     "2026-01-28",
		Category: "property-tax",
		Amount:   mustParseUSD(t, "812.35"),
	}); err != nil {
		t.Fatalf("RecordEscrowDisbursement: %v", err)
	}

	// 6. Equity grants: alder-rsu-2025.
	totalShares, err := planning.ParseShareQuantity("125.5")
	if err != nil {
		t.Fatalf("ParseShareQuantity: %v", err)
	}
	t1Shares, err := planning.ParseShareQuantity("62.75")
	if err != nil {
		t.Fatalf("ParseShareQuantity: %v", err)
	}
	t2Shares, err := planning.ParseShareQuantity("62.75")
	if err != nil {
		t.Fatalf("ParseShareQuantity: %v", err)
	}
	grantRec, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID:          "alder-rsu-2025",
			Kind:        "rsu",
			Symbol:      "SYNTH-US",
			Owner:       "Morgan",
			Employer:    "Alder Synthetic Labs",
			GrantDate:   "2025-02-15",
			TotalShares: totalShares,
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "tranche-1", VestDate: "2026-02-15", Shares: t1Shares},
				{ID: "tranche-2", VestDate: "2027-02-15", Shares: t2Shares},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveEquityGrant: %v", err)
	}

	// 7. HSA receipts: alder-hsa-dental ($418.75, serviceDate >= hsaEstablishedDate).
	hsaRec, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
		Receipt: planning.HSAReceipt{
			ID:           "alder-hsa-dental",
			HSAAccountID: "alder-hsa",
			ServiceDate:  "2026-01-20",
			Provider:     "Alder Synthetic Dental",
			Amount:       mustParseUSD(t, "418.75"),
		},
	})
	if err != nil {
		t.Fatalf("SaveHSAReceipt: %v", err)
	}

	// 8. Real estate: alder-primary linked to alder-mortgage.
	reRec, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "alder-primary",
			Name:                      "Alder Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Morgan",
			PurchaseDate:              "2026-01-01",
			PurchasePrice:             mustParseUSD(t, "465000.00"),
			ClosingCosts:              mustParseUSD(t, "11235.25"),
			CapitalImprovements:       mustParseUSD(t, "36115.00"),
			PrimaryResidenceStartDate: "2026-01-01",
			PrimaryResidenceEndDate:   "2026-01-31",
			LenderLoanID:              "alder-mortgage",
		},
	})
	if err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}

	// 9. Reimbursements: alder-travel-claim ($289.54 outlay, $100.00 partial repayment -> $189.54 outstanding).
	if _, err := h.SaveReimbursementClaim(ctx, planning.SaveReimbursementClaimRequest{
		Claim: planning.ReimbursementClaim{
			ID:    "alder-travel-claim",
			Payer: "Alder Synthetic Labs",
			Expense: planning.ClaimPosting{
				Destination: "checking",
				FITID:       "alder-travel-exp",
			},
			ClaimedAmount: mustParseUSD(t, "289.54"),
			Repayments: []planning.ReimbursementPayment{{
				Posting: planning.ClaimPosting{
					Destination: "checking",
					FITID:       "alder-travel-repay",
				},
				Amount: mustParseUSD(t, "100.00"),
			}},
		},
	}); err != nil {
		t.Fatalf("SaveReimbursementClaim: %v", err)
	}

	// 10. Currency records: reporting currency USD + 1 synthetic FX rate observation (EUR/USD).
	if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "USD"}); err != nil {
		t.Fatalf("SetReportingCurrency: %v", err)
	}
	if _, err := h.SaveExchangeRates(ctx, planning.SaveExchangeRatesRequest{
		Rates: []planning.StatementQuote{{
			BaseCurrency:  "EUR",
			QuoteCurrency: "USD",
			Rate:          "1.0845",
			Date:          "2026-01-31",
			Source:        "synthetic-corpus",
		}},
	}); err != nil {
		t.Fatalf("SaveExchangeRates: %v", err)
	}

	// Capture live v6 and v7 receipts before closing.
	v6Receipt, err := h.ForecastWithReceipt(ctx, "base", 12)
	if err != nil {
		t.Fatalf("ForecastWithReceipt v6: %v", err)
	}
	v7Receipt, err := h.ForecastWithAccountsReceipt(ctx, planning.InventoryForecastRequest{
		Scenario:          "budget-linked",
		AccountIDs:        []string{"alder-taxable"},
		ExpectedRevisions: map[string]planning.Revision{"alder-taxable": taxableDetail.Revision},
		Months:            12,
	})
	if err != nil {
		t.Fatalf("ForecastWithAccountsReceipt v7: %v", err)
	}

	// Collect verification and exact-cent domain totals before closing.
	ver, err := h.Verify(ctx)
	if err != nil || !ver.Valid || len(ver.Issues) != 0 {
		t.Fatalf("Verify v0.1.0-schema12: %+v (%v)", ver, err)
	}
	bmJan, err := h.MonthlyBudget(ctx, "2026-01")
	if err != nil {
		t.Fatalf("MonthlyBudget(2026-01): %v", err)
	}
	bmFeb, err := h.MonthlyBudget(ctx, "2026-02")
	if err != nil {
		t.Fatalf("MonthlyBudget(2026-02): %v", err)
	}
	janOpen, _ := bmJan.Opening.Value()
	janClose, _ := bmJan.Closing.Value()
	febClose, _ := bmFeb.Closing.Value()

	journal, err := h.ExportBankJournal(ctx, planning.BankJournalRequest{
		Destination: "checking",
		Opening: &planning.DatedCash{
			Date:   "2026-01-01",
			Amount: mustParseUSD(t, "6342.19"),
		},
		Through:   "2026-01-31",
		BankClose: &reconClose,
	})
	if err != nil {
		t.Fatalf("ExportBankJournal: %v", err)
	}
	recons, err := h.BankReconciliations(ctx, "checking")
	if err != nil {
		t.Fatalf("BankReconciliations: %v", err)
	}
	inv, err := h.InvestmentAccounts(ctx, planning.InvestmentAccountFilter{})
	if err != nil {
		t.Fatalf("InvestmentAccounts: %v", err)
	}
	if inv.UnknownBalanceCount != 0 {
		t.Fatalf("expected all investment accounts to have known balances, unknown=%d", inv.UnknownBalanceCount)
	}
	invTotalVal := inv.KnownBalanceTotal
	var taxableCash planning.USD
	var totalCostBasisCents int64
	for _, acct := range inv.Accounts {
		for _, holding := range acct.Account.Holdings {
			if acct.Account.ID == "alder-taxable" && holding.AssetClass == planning.RebalancingHoldingsAssetClassKindCash {
				taxableCash = holding.Value
			}
			if holding.CostBasis != nil {
				totalCostBasisCents += holding.CostBasis.Cents()
			}
		}
	}
	loanReg, err := h.LoanRegister(ctx, planning.LoanRegisterRequest{
		LoanID: "alder-mortgage",
		Date:   "2026-01-31",
	})
	if err != nil {
		t.Fatalf("LoanRegister: %v", err)
	}
	claimsReport, err := h.ReimbursementClaims(ctx, planning.ReimbursementClaimsRequest{
		Date: "2026-01-31",
	})
	if err != nil {
		t.Fatalf("ReimbursementClaims: %v", err)
	}

	if err := h.Close(); err != nil {
		t.Fatalf("close v0.1.0-schema12 db: %v", err)
	}

	// Stabilize history_start / plan_history timestamps & compact to single file.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("reopen v0.1.0-schema12 sqlite: %v", err)
	}
	if _, err := rawDB.Exec("UPDATE history_start SET since_ms = 1767225600000 WHERE singleton = 1; UPDATE plan_history SET at_ms = 1767225600500;"); err != nil {
		rawDB.Close()
		t.Fatalf("stabilize timestamps: %v", err)
	}
	var minSeq int64
	if err := rawDB.QueryRow("SELECT min(seq) FROM plan_history").Scan(&minSeq); err != nil {
		rawDB.Close()
		t.Fatalf("read min plan_history seq: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close raw v0.1.0-schema12 db: %v", err)
	}
	compactSQLiteFixture(t, dbPath)

	// Write pinned v6 & v7 receipts plus the 4 retired/mismatched receipts.
	writeJSONLF(t, filepath.Join(receiptsDir, "v6-scenario.receipt.json"), v6Receipt)
	writeJSONLF(t, filepath.Join(receiptsDir, "v7-inventory.receipt.json"), v7Receipt)

	writeDerivedReceipt(t, v6Receipt, filepath.Join(receiptsDir, "retired-v4-legacy-revision.receipt.json"), func(doc map[string]any) {
		doc["receiptVersion"] = 4
		doc["engineVersion"] = "0.1.0-rc.19"
		doc["taxRulesVersion"] = "2026.1"
		doc["scenarioRevision"] = 1
	})
	writeDerivedReceipt(t, v7Receipt, filepath.Join(receiptsDir, "retired-v5-legacy-format.receipt.json"), func(doc map[string]any) {
		doc["receiptVersion"] = 5
		doc["engineVersion"] = "0.1.0-rc.25"
		doc["taxRulesVersion"] = "2026.5"
	})
	writeDerivedReceipt(t, v6Receipt, filepath.Join(receiptsDir, "mismatched-engine-v6.receipt.json"), func(doc map[string]any) {
		doc["receiptVersion"] = 6
		doc["engineVersion"] = "0.0.1-retired"
		doc["taxRulesVersion"] = specialist.TaxRulesInfo().RulesVersion
	})
	writeDerivedReceipt(t, v6Receipt, filepath.Join(receiptsDir, "mismatched-tax-rules-v6.receipt.json"), func(doc map[string]any) {
		doc["receiptVersion"] = 6
		doc["engineVersion"] = engine.Version()
		doc["taxRulesVersion"] = "2024.1"
	})

	adjustedBasis := planning.USDFromCents(
		reRec.Property.PurchasePrice.Cents() + reRec.Property.ClosingCosts.Cents() + reRec.Property.CapitalImprovements.Cents(),
	)

	manifest := upgradeCorpusManifest{
		SnapshotID:                    "v0.1.0-schema12",
		CapturedAtVersion:             engine.Version(),
		InitialSchemaVersion:          storage.Version,
		ExpectedUpgradedSchemaVersion: storage.Version,
		ExpectedVerify: upgradeCorpusExpectedVerify{
			Valid:         ver.Valid,
			SchemaVersion: ver.SchemaVersion,
			Records:       ver.Records,
			IssueCount:    len(ver.Issues),
		},
		ExpectedTotals: upgradeCorpusExpectedTotals{
			CashBalance:                "6342.19",
			CashRevision:               cashRev.String(),
			MinPlanHistorySeq:          minSeq,
			HistoryStartSinceMs:        1767225600000,
			BudgetMonth:                "2026-01",
			BudgetMonthOpeningCash:     janOpen.String(),
			BudgetMonthIncome:          bmJan.Income.String(),
			BudgetMonthExpenses:        bmJan.Expenses.String(),
			BudgetMonthEndingCash:      janClose.String(),
			OverrideMonth:              "2026-02",
			OverrideMonthExpenses:      bmFeb.Expenses.String(),
			OverrideMonthEndingCash:    febClose.String(),
			BankJournalPostingCount:    journal.PostingCount,
			BankReconciliationCount:    len(recons),
			BankReconciliationClose:    reconClose.String(),
			MerchantRuleCount:          1,
			BrokerageAccountCount:      len(inv.Accounts),
			BrokerageTotalValuation:    invTotalVal.String(),
			BrokerageTotalCostBasis:    planning.USDFromCents(totalCostBasisCents).String(),
			BrokerageTaxableCash:       taxableCash.String(),
			LoanID:                     "alder-mortgage",
			LoanRemainingPrincipal:     loanReg.RemainingDebt.String(),
			LoanEscrowBalance:          loanReg.Escrow.Balance.String(),
			EquityGrantID:              grantRec.Grant.ID,
			EquityGrantRevision:        grantRec.Revision.String(),
			EquityGrantTotalShares:     grantRec.Grant.TotalShares.String(),
			HSAReceiptID:               hsaRec.Receipt.ID,
			HSAReceiptRevision:         hsaRec.Revision.String(),
			HSAUnreimbursedTotal:       hsaRec.UnreimbursedAmount.String(),
			RealEstatePropertyID:       reRec.Property.ID,
			RealEstatePropertyRevision: reRec.Revision.String(),
			RealEstatePurchasePrice:    reRec.Property.PurchasePrice.String(),
			RealEstateAdjustedBasis:    adjustedBasis.String(),
			ReimbursementClaimID:       "alder-travel-claim",
			ReimbursementOutstanding:   claimsReport.ReviewedOutstanding.String(),
			ActiveScenarioCount:        2,
			ArchivedScenarioCount:      1,
			ArchivedScenarioID:         "prior-draft",
			BaseScenarioRevision:       "1",
			QuoteSymbol:                "SYNTH-US",
			QuotePrice:                 "294.75",
			ReportingCurrency:          "USD",
			FXPair:                     "EUR/USD",
			FXRate:                     "1.0845",
		},
		ExpectedForecasts: &upgradeCorpusExpectedForecast{
			V6: upgradeCorpusForecastPin{
				ReceiptFile:      "v6-scenario.receipt.json",
				Scenario:         v6Receipt.Scenario,
				ScenarioRevision: v6Receipt.ScenarioRevision.String(),
				Months:           v6Receipt.Months,
				RowCount:         len(v6Receipt.Rows),
				OpeningNetWorth:  v6Receipt.Rows[0].NetWorth.String(),
				ClosingNetWorth:  v6Receipt.Rows[len(v6Receipt.Rows)-1].NetWorth.String(),
				OpeningCash:      v6Receipt.Rows[0].Cash.String(),
				ClosingCash:      v6Receipt.Rows[len(v6Receipt.Rows)-1].Cash.String(),
			},
			V7: upgradeCorpusForecastPin{
				ReceiptFile:      "v7-inventory.receipt.json",
				Scenario:         v7Receipt.Scenario,
				ScenarioRevision: v7Receipt.ScenarioRevision.String(),
				AccountIDs:       []string{"alder-taxable"},
				Months:           v7Receipt.Months,
				RowCount:         len(v7Receipt.Rows),
				OpeningNetWorth:  v7Receipt.Rows[0].NetWorth.String(),
				ClosingNetWorth:  v7Receipt.Rows[len(v7Receipt.Rows)-1].NetWorth.String(),
				OpeningCash:      v7Receipt.Rows[0].Cash.String(),
				ClosingCash:      v7Receipt.Rows[len(v7Receipt.Rows)-1].Cash.String(),
			},
		},
	}
	writeJSONLF(t, filepath.Join(dir, "manifest.json"), manifest)
}

func writeDerivedReceipt(t *testing.T, base planning.ForecastReceipt, path string, mutate func(map[string]any)) {
	t.Helper()
	raw, err := json.Marshal(base)
	if err != nil {
		t.Fatalf("marshal base receipt: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal base receipt map: %v", err)
	}
	mutate(doc)
	writeJSONLF(t, path, doc)
}

func assertVerifyMatchesManifest(t *testing.T, label string, got planning.HouseholdVerification, want upgradeCorpusExpectedVerify) {
	t.Helper()
	if got.Valid != want.Valid {
		t.Fatalf("%s: valid = %v, want %v (issues=%+v)", label, got.Valid, want.Valid, got.Issues)
	}
	if got.SchemaVersion != want.SchemaVersion {
		t.Fatalf("%s: schemaVersion = %d, want %d", label, got.SchemaVersion, want.SchemaVersion)
	}
	if len(got.Issues) != want.IssueCount {
		t.Fatalf("%s: issues = %d (%+v), want %d", label, len(got.Issues), got.Issues, want.IssueCount)
	}
	if len(got.Records) != len(want.Records) {
		t.Fatalf("%s: records collections = %d (%v), want %d (%v)", label, len(got.Records), got.Records, len(want.Records), want.Records)
	}
	for k, wantCount := range want.Records {
		if gotCount, ok := got.Records[k]; !ok || gotCount != wantCount {
			t.Fatalf("%s: records[%q] = %d (present=%v), want %d", label, k, gotCount, ok, wantCount)
		}
	}
}

func TestUpgradeCorpus(t *testing.T) {
	if *updateUpgradeCorpus {
		regenerateUpgradeCorpus(t)
	}
	if *updateSchema13Corpus {
		buildV010Schema13Fixture(t, t.Context(), filepath.Join(upgradeCorpusRoot(), "v0.1.0-schema13"))
	}

	root := upgradeCorpusRoot()
	beforeHashes := snapshotDirHashes(t, root)
	t.Cleanup(func() {
		afterHashes := snapshotDirHashes(t, root)
		if len(beforeHashes) != len(afterHashes) {
			t.Fatalf("corpus file count mutated: before=%d after=%d", len(beforeHashes), len(afterHashes))
		}
		for k, before := range beforeHashes {
			if after := afterHashes[k]; after != before {
				t.Fatalf("checked-in corpus fixture %s was mutated: before=%s after=%s", k, before, after)
			}
		}
	})

	// AC-1: Verify expected files exist and manifests have valid structure.
	expectedFiles := []string{
		"legacy-pre-v1/budget.sqlite",
		"legacy-pre-v1/manifest.json",
		"v6-pre-inventory/household.sqlite",
		"v6-pre-inventory/manifest.json",
		"v0.1.0-schema12/household.sqlite",
		"v0.1.0-schema12/manifest.json",
		"v0.1.0-schema13/household.sqlite",
		"v0.1.0-schema13/manifest.json",
		"envelopes/v1-active.envelope.json",
		"envelopes/v1-tombstoned.envelope.json",
		"envelopes/v99-future.envelope.json",
		"receipts/v6-scenario.receipt.json",
		"receipts/v7-inventory.receipt.json",
		"receipts/retired-v4-legacy-revision.receipt.json",
		"receipts/retired-v5-legacy-format.receipt.json",
		"receipts/mismatched-engine-v6.receipt.json",
		"receipts/mismatched-tax-rules-v6.receipt.json",
	}
	for _, rel := range expectedFiles {
		if _, ok := beforeHashes[rel]; !ok {
			t.Fatalf("missing required golden corpus file: %s", rel)
		}
	}

	t.Run("legacy-pre-v1", func(t *testing.T) {
		verifyLegacyPreV1Snapshot(t, root)
	})
	t.Run("v6-pre-inventory", func(t *testing.T) {
		verifyV6PreInventorySnapshot(t, root)
	})
	t.Run("v0.1.0-schema12", func(t *testing.T) {
		verifyV010Schema12Snapshot(t, root)
	})
	t.Run("v0.1.0-schema13", func(t *testing.T) {
		verifyV010Schema13Snapshot(t, root)
	})
	t.Run("envelopes", func(t *testing.T) {
		verifyUpgradeCorpusEnvelopes(t, root)
	})
	t.Run("receipts", func(t *testing.T) {
		verifyUpgradeCorpusReceipts(t, root)
	})
}

func verifyPreUpgradeReadOnly(t *testing.T, tempDB string, wantInitialVersion int) {
	t.Helper()
	ctx := t.Context()
	beforeSHA := fileSHA256(t, tempDB)
	receipt, err := storage.Verify(ctx, tempDB)
	if err != nil {
		t.Fatalf("pre-upgrade storage.Verify(%s): %v", tempDB, err)
	}
	if receipt.SchemaVersion != wantInitialVersion {
		t.Fatalf("pre-upgrade SchemaVersion = %d, want %d", receipt.SchemaVersion, wantInitialVersion)
	}
	afterSHA := fileSHA256(t, tempDB)
	if beforeSHA != afterSHA {
		t.Fatalf("pre-upgrade storage.Verify mutated %s: before=%s after=%s", tempDB, beforeSHA, afterSHA)
	}
}

func verifyLegacyPreV1Snapshot(t *testing.T, root string) {
	ctx := t.Context()
	c := isolatedCLI(t)
	manifest := loadManifest(t, filepath.Join(root, "legacy-pre-v1", "manifest.json"))
	if manifest.InitialSchemaVersion != 0 || manifest.ExpectedUpgradedSchemaVersion != storage.Version {
		t.Fatalf("unexpected legacy manifest versions: %+v", manifest)
	}

	workDB := filepath.Join(t.TempDir(), "legacy-pre-v1.sqlite")
	copyFixtureFile(t, filepath.Join(root, "legacy-pre-v1", "budget.sqlite"), workDB)
	verifyPreUpgradeReadOnly(t, workDB, 0)

	// Open & upgrade via planning.Open.
	h, err := planning.Open(ctx, workDB)
	if err != nil {
		t.Fatalf("planning.Open legacy copy: %v", err)
	}
	defer h.Close()

	// Verify via Go API and CLI ops verify-household.
	goVer, err := h.Verify(ctx)
	if err != nil {
		t.Fatalf("Go h.Verify: %v", err)
	}
	assertVerifyMatchesManifest(t, "legacy Go Verify", goVer, manifest.ExpectedVerify)

	t.Setenv("PLANFI_DB", workDB)
	cliVerRaw := operationResult(t, c, `{}`, "ops", "verify-household")
	var cliVer planning.HouseholdVerification
	if err := json.Unmarshal(cliVerRaw, &cliVer); err != nil {
		t.Fatalf("decode CLI verify-household: %v", err)
	}
	assertVerifyMatchesManifest(t, "legacy CLI verify-household", cliVer, manifest.ExpectedVerify)

	// Verify exact-cent opening cash & revision token across Go and CLI.
	goRecs, err := h.BudgetRecords(ctx)
	if err != nil {
		t.Fatalf("Go BudgetRecords: %v", err)
	}
	goCash, ok := goRecs.OpeningCash.Value()
	if !ok {
		t.Fatalf("expected known opening cash after legacy upgrade")
	}
	if goCash.Amount.String() != manifest.ExpectedTotals.CashBalance || goCash.Revision.String() != manifest.ExpectedTotals.CashRevision {
		t.Fatalf("Go opening cash = (%s, rev=%s), want (%s, rev=%s)",
			goCash.Amount, goCash.Revision, manifest.ExpectedTotals.CashBalance, manifest.ExpectedTotals.CashRevision)
	}

	cliRecsRaw := operationResult(t, c, `{}`, "ops", "list-budget-records")
	var cliRecs planning.BudgetRecords
	if err := json.Unmarshal(cliRecsRaw, &cliRecs); err != nil {
		t.Fatalf("decode CLI list-budget-records: %v", err)
	}
	cliCash, ok := cliRecs.OpeningCash.Value()
	if !ok || cliCash.Amount.String() != manifest.ExpectedTotals.CashBalance || cliCash.Revision.String() != manifest.ExpectedTotals.CashRevision {
		t.Fatalf("CLI opening cash = (%+v, ok=%v), want (%s, rev=%s)",
			cliCash, ok, manifest.ExpectedTotals.CashBalance, manifest.ExpectedTotals.CashRevision)
	}

	// Verify exact-cent budget-month parity across Go and CLI.
	// Because @cash has mid-month as_of 2024-01-15, Opening for 2024-01 is unknown while Closing is exact.
	goMonth, err := h.MonthlyBudget(ctx, manifest.ExpectedTotals.BudgetMonth)
	if err != nil {
		t.Fatalf("Go MonthlyBudget: %v", err)
	}
	_, okOpen := goMonth.Opening.Value()
	goClose, okClose := goMonth.Closing.Value()
	if okOpen || !okClose ||
		goMonth.Income.String() != manifest.ExpectedTotals.BudgetMonthIncome ||
		goMonth.Expenses.String() != manifest.ExpectedTotals.BudgetMonthExpenses ||
		goClose.String() != manifest.ExpectedTotals.BudgetMonthEndingCash {
		t.Fatalf("Go legacy budget month = (openKnown=%v inc=%s exp=%s close=%s), want (false, %s, %s, %s)",
			okOpen, goMonth.Income, goMonth.Expenses, goClose,
			manifest.ExpectedTotals.BudgetMonthIncome,
			manifest.ExpectedTotals.BudgetMonthExpenses,
			manifest.ExpectedTotals.BudgetMonthEndingCash)
	}
	cliMonthRaw := operationResult(t, c, fmt.Sprintf(`{"month":%q}`, manifest.ExpectedTotals.BudgetMonth), "ops", "budget-month")
	var cliMonth planning.BudgetMonth
	if err := json.Unmarshal(cliMonthRaw, &cliMonth); err != nil {
		t.Fatalf("decode CLI budget-month: %v", err)
	}
	_, cliOpenKnown := cliMonth.Opening.Value()
	cliClose, ok := cliMonth.Closing.Value()
	if cliOpenKnown || !ok || cliClose.String() != manifest.ExpectedTotals.BudgetMonthEndingCash ||
		cliMonth.Income.String() != manifest.ExpectedTotals.BudgetMonthIncome ||
		cliMonth.Expenses.String() != manifest.ExpectedTotals.BudgetMonthExpenses {
		t.Fatalf("CLI legacy budget month mismatch: %+v", cliMonth)
	}

	// Verify optimistic concurrency on upgraded legacy DB:
	// 1. Stale revision must fail with revision_conflict and leave @cash unchanged at $1,427.83.
	if _, err := h.SetOpeningCash(ctx, "2024-01-15", mustParseUSD(t, "1999.99"), "stale-rev"); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("Go stale revision err = %v, want ErrRevisionConflict", err)
	}
	out, cliErr := c.call(`{"date":"2024-01-15","amount":{"currency":"USD","amount":"1999.99"},"revision":"stale-rev"}`, "--json", "ops", "set-opening-cash")
	if cliErr == nil {
		t.Fatalf("CLI stale revision unexpectedly succeeded: %s", out)
	}
	var errEnv envelope
	if err := json.Unmarshal([]byte(out), &errEnv); err != nil || errEnv.OK || errEnv.Error == nil || errEnv.Error.Code != "revision_conflict" {
		t.Fatalf("CLI stale revision envelope = %s (err=%v), want revision_conflict", out, err)
	}
	afterStale, err := h.BudgetRecords(ctx)
	if err != nil {
		t.Fatalf("BudgetRecords after stale write: %v", err)
	}
	afterStaleCash, _ := afterStale.OpeningCash.Value()
	if afterStaleCash.Amount.String() != manifest.ExpectedTotals.CashBalance || afterStaleCash.Revision.String() != manifest.ExpectedTotals.CashRevision {
		t.Fatalf("cash mutated after stale conflict: %+v", afterStaleCash)
	}

	// 2. Valid revision "rev-legacy-cash-1" must succeed and update cash cleanly.
	nextRev, err := h.SetOpeningCash(ctx, "2024-01-15", mustParseUSD(t, "1500.05"), planning.Revision(manifest.ExpectedTotals.CashRevision))
	if err != nil || nextRev == "" || nextRev.String() == manifest.ExpectedTotals.CashRevision {
		t.Fatalf("valid revision update failed: nextRev=%q err=%v", nextRev, err)
	}
}

func verifyV6PreInventorySnapshot(t *testing.T, root string) {
	ctx := t.Context()
	c := isolatedCLI(t)
	manifest := loadManifest(t, filepath.Join(root, "v6-pre-inventory", "manifest.json"))
	if manifest.InitialSchemaVersion != 6 || manifest.ExpectedUpgradedSchemaVersion != storage.Version {
		t.Fatalf("unexpected v6 manifest versions: %+v", manifest)
	}

	workDB := filepath.Join(t.TempDir(), "v6-pre-inventory.sqlite")
	copyFixtureFile(t, filepath.Join(root, "v6-pre-inventory", "household.sqlite"), workDB)
	verifyPreUpgradeReadOnly(t, workDB, 6)

	h, err := planning.Open(ctx, workDB)
	if err != nil {
		t.Fatalf("planning.Open v6 copy: %v", err)
	}
	defer h.Close()

	goVer, err := h.Verify(ctx)
	if err != nil {
		t.Fatalf("Go h.Verify v6: %v", err)
	}
	assertVerifyMatchesManifest(t, "v6 Go Verify", goVer, manifest.ExpectedVerify)

	t.Setenv("PLANFI_DB", workDB)
	cliVerRaw := operationResult(t, c, `{}`, "ops", "verify-household")
	var cliVer planning.HouseholdVerification
	if err := json.Unmarshal(cliVerRaw, &cliVer); err != nil {
		t.Fatalf("decode CLI verify-household v6: %v", err)
	}
	assertVerifyMatchesManifest(t, "v6 CLI verify-household", cliVer, manifest.ExpectedVerify)

	// Verify exact-cent Budget cash & revision token.
	goRecs, err := h.BudgetRecords(ctx)
	if err != nil {
		t.Fatalf("Go BudgetRecords v6: %v", err)
	}
	goCash, ok := goRecs.OpeningCash.Value()
	if !ok || goCash.Amount.String() != manifest.ExpectedTotals.CashBalance || goCash.Revision.String() != manifest.ExpectedTotals.CashRevision {
		t.Fatalf("v6 Go cash = (%+v, ok=%v), want (%s, rev=%s)",
			goCash, ok, manifest.ExpectedTotals.CashBalance, manifest.ExpectedTotals.CashRevision)
	}

	// Verify active and archived scenarios across Go and CLI.
	goScenarios, err := h.ListScenarios(ctx, true)
	if err != nil {
		t.Fatalf("Go ListScenarios v6: %v", err)
	}
	cliScenariosRaw := operationResult(t, c, `{"includeArchived":true}`, "ops", "list-scenarios")
	var cliScenarios []planning.ScenarioInfo
	if err := json.Unmarshal(cliScenariosRaw, &cliScenarios); err != nil {
		t.Fatalf("decode CLI list-scenarios v6: %v", err)
	}
	for label, list := range map[string][]planning.ScenarioInfo{"Go": goScenarios, "CLI": cliScenarios} {
		var activeCount, archivedCount int
		var foundBase, foundArchived bool
		for _, s := range list {
			if s.Archived {
				archivedCount++
				if s.Scenario == manifest.ExpectedTotals.ArchivedScenarioID && s.Revision == "7" {
					foundArchived = true
				}
			} else {
				activeCount++
				if s.Scenario == "base" && s.Revision.String() == manifest.ExpectedTotals.BaseScenarioRevision {
					foundBase = true
				}
			}
		}
		if activeCount != manifest.ExpectedTotals.ActiveScenarioCount || archivedCount != manifest.ExpectedTotals.ArchivedScenarioCount || !foundBase || !foundArchived {
			t.Fatalf("%s v6 scenarios mismatch: %+v", label, list)
		}
	}

	// Verify dated quote across Go and CLI.
	goQuotes, err := h.Quotes(ctx, []string{manifest.ExpectedTotals.QuoteSymbol})
	if err != nil || len(goQuotes) != 1 || goQuotes[0].Price.String() != manifest.ExpectedTotals.QuotePrice || goQuotes[0].Source != "synthetic-corpus" {
		t.Fatalf("v6 Go quotes = %+v (err=%v), want %s @ %s", goQuotes, err, manifest.ExpectedTotals.QuoteSymbol, manifest.ExpectedTotals.QuotePrice)
	}
	cliQuotesRaw := operationResult(t, c, fmt.Sprintf(`{"symbols":[%q]}`, manifest.ExpectedTotals.QuoteSymbol), "ops", "list-quotes")
	var cliQuotes []planning.QuoteObservation
	if err := json.Unmarshal(cliQuotesRaw, &cliQuotes); err != nil {
		t.Fatalf("decode CLI list-quotes v6: %v", err)
	}
	if len(cliQuotes) != 1 || cliQuotes[0].Price.String() != manifest.ExpectedTotals.QuotePrice || cliQuotes[0].Source != "synthetic-corpus" {
		t.Fatalf("v6 CLI quotes = %+v", cliQuotes)
	}
}

func verifyV010Schema12Snapshot(t *testing.T, root string) {
	ctx := t.Context()
	c := isolatedCLI(t)
	manifest := loadManifest(t, filepath.Join(root, "v0.1.0-schema12", "manifest.json"))
	if manifest.InitialSchemaVersion != 12 || manifest.ExpectedUpgradedSchemaVersion != storage.Version {
		t.Fatalf("unexpected v0.1.0-schema12 manifest versions: %+v", manifest)
	}

	workDB := filepath.Join(t.TempDir(), "v0.1.0-schema12.sqlite")
	copyFixtureFile(t, filepath.Join(root, "v0.1.0-schema12", "household.sqlite"), workDB)
	verifyPreUpgradeReadOnly(t, workDB, 12)

	// Pre-upgrade read-only AsOf fallback over untouched schema-12 database must not mutate bytes.
	preAsOfSHA := fileSHA256(t, workDB)
	roH, err := planning.OpenReadOnly(ctx, workDB)
	if err != nil {
		t.Fatalf("planning.OpenReadOnly v0.1.0-schema12 copy: %v", err)
	}
	verifyUpgradedV12AsOfReplay(t, ctx, "pre-upgrade-ro-v12", roH)
	if err := roH.Close(); err != nil {
		t.Fatalf("close read-only v12 household: %v", err)
	}
	if afterAsOfSHA := fileSHA256(t, workDB); afterAsOfSHA != preAsOfSHA {
		t.Fatalf("pre-upgrade OpenReadOnly AsOf mutated v12 copy: before=%s after=%s", preAsOfSHA, afterAsOfSHA)
	}

	h, err := planning.Open(ctx, workDB)
	if err != nil {
		t.Fatalf("planning.Open v0.1.0-schema12 copy: %v", err)
	}
	defer h.Close()

	verifyAlderHouseholdParity(t, "v0.1.0-schema12", workDB, h, c, manifest)
	verifyUpgradedV12AsOfReplay(t, ctx, "upgraded-v12-to-v13", h)
}

func verifyUpgradedV12AsOfReplay(t *testing.T, ctx context.Context, label string, h *planning.Household) {
	t.Helper()
	// 2025-12-31: equity grant (2025-02-15), backfilled scenarios (1970-01-01), reporting currency USD (1970-01-01);
	// real estate (2026-01-01), HSA receipt (2026-01-20), and SYNTH-US quote (2026-01-31) are not yet effective.
	snap2025, err := h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-31"})
	if err != nil {
		t.Fatalf("%s HouseholdSnapshotAsOf(2025-12-31): %v", label, err)
	}
	if snap2025.ReportingCurrency != "USD" || len(snap2025.EquityGrants) != 1 ||
		len(snap2025.Scenarios) != 3 || len(snap2025.RealEstateProperties) != 0 ||
		len(snap2025.HSAReceipts) != 0 || len(snap2025.Quotes) != 0 {
		t.Fatalf("%s snap2025 mismatch: currency=%q grants=%d scenarios=%d props=%d hsa=%d quotes=%d",
			label, snap2025.ReportingCurrency, len(snap2025.EquityGrants), len(snap2025.Scenarios),
			len(snap2025.RealEstateProperties), len(snap2025.HSAReceipts), len(snap2025.Quotes))
	}

	// 2026-01-19: property effective (2026-01-01), HSA receipt (2026-01-20) still absent.
	snapJan19, err := h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-01-19"})
	if err != nil {
		t.Fatalf("%s HouseholdSnapshotAsOf(2026-01-19): %v", label, err)
	}
	if len(snapJan19.RealEstateProperties) != 1 || snapJan19.RealEstateProperties[0].Property.ID != "alder-primary" ||
		len(snapJan19.HSAReceipts) != 0 || len(snapJan19.Quotes) != 0 {
		t.Fatalf("%s snapJan19 mismatch: props=%d hsa=%d quotes=%d",
			label, len(snapJan19.RealEstateProperties), len(snapJan19.HSAReceipts), len(snapJan19.Quotes))
	}

	// 2026-01-20: HSA receipt becomes effective ($418.75 unreimbursed); quote (2026-01-31) still absent.
	snapJan20, err := h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-01-20"})
	if err != nil {
		t.Fatalf("%s HouseholdSnapshotAsOf(2026-01-20): %v", label, err)
	}
	if len(snapJan20.HSAReceipts) != 1 || snapJan20.HSAReceipts[0].UnreimbursedAmount.String() != "418.75" || len(snapJan20.Quotes) != 0 {
		t.Fatalf("%s snapJan20 mismatch: hsa=%+v quotes=%d", label, snapJan20.HSAReceipts, len(snapJan20.Quotes))
	}

	// 2026-01-31 with RecordedCutoff at deterministic backfill sentinel 1970-01-01T00:00:00Z:
	// all 6 backfilled domains must be visible with exact values.
	cutoff := storage.BackfillRecordedTime
	snapJan31, err := h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{
		EffectiveDate:  "2026-01-31",
		RecordedCutoff: &cutoff,
	})
	if err != nil {
		t.Fatalf("%s HouseholdSnapshotAsOf(2026-01-31, sentinel cutoff): %v", label, err)
	}
	if snapJan31.ReportingCurrency != "USD" ||
		len(snapJan31.Quotes) != 1 || snapJan31.Quotes[0].Price.String() != "294.75" ||
		len(snapJan31.Scenarios) != 3 ||
		len(snapJan31.EquityGrants) != 1 || snapJan31.EquityGrants[0].Grant.TotalShares.String() != "125.5" ||
		len(snapJan31.RealEstateProperties) != 1 || snapJan31.RealEstateProperties[0].Property.PurchasePrice.String() != "465000.00" ||
		len(snapJan31.HSAReceipts) != 1 || snapJan31.HSAReceipts[0].UnreimbursedAmount.String() != "418.75" {
		t.Fatalf("%s snapJan31 mismatch: %+v", label, snapJan31)
	}
}

func verifyAlderHouseholdParity(t *testing.T, label, workDB string, h *planning.Household, c cliTest, manifest upgradeCorpusManifest) {
	t.Helper()
	ctx := t.Context()
	t.Setenv("PLANFI_DB", workDB)

	// 0. Verify household integrity in Go and CLI.
	goVer, err := h.Verify(ctx)
	if err != nil {
		t.Fatalf("%s Go Verify: %v", label, err)
	}
	assertVerifyMatchesManifest(t, label+" Go Verify", goVer, manifest.ExpectedVerify)

	cliVerRaw := operationResult(t, c, `{}`, "ops", "verify-household")
	var cliVer planning.HouseholdVerification
	if err := json.Unmarshal(cliVerRaw, &cliVer); err != nil {
		t.Fatalf("decode CLI verify-household: %v", err)
	}
	assertVerifyMatchesManifest(t, label+" CLI verify-household", cliVer, manifest.ExpectedVerify)

	// 1. Budget exact-cent parity (opening cash & revision, base month, bill-override month) across Go and CLI.
	want := manifest.ExpectedTotals
	goBudgetRecs, err := h.BudgetRecords(ctx)
	if err != nil {
		t.Fatalf("Go BudgetRecords: %v", err)
	}
	cliBudgetRecsRaw := operationResult(t, c, `{}`, "ops", "list-budget-records")
	var cliBudgetRecs planning.BudgetRecords
	if err := json.Unmarshal(cliBudgetRecsRaw, &cliBudgetRecs); err != nil {
		t.Fatalf("decode CLI list-budget-records: %v", err)
	}
	for label, recs := range map[string]planning.BudgetRecords{"Go": goBudgetRecs, "CLI": cliBudgetRecs} {
		oc, ok := recs.OpeningCash.Value()
		if !ok || oc.Amount.String() != want.CashBalance || oc.Revision.String() != want.CashRevision {
			t.Fatalf("%s opening cash = (%+v, ok=%v), want (%s, rev=%s)", label, oc, ok, want.CashBalance, want.CashRevision)
		}
	}
	goJan, err := h.MonthlyBudget(ctx, want.BudgetMonth)
	if err != nil {
		t.Fatalf("Go MonthlyBudget(%s): %v", want.BudgetMonth, err)
	}
	cliJanRaw := operationResult(t, c, fmt.Sprintf(`{"month":%q}`, want.BudgetMonth), "ops", "budget-month")
	var cliJan planning.BudgetMonth
	if err := json.Unmarshal(cliJanRaw, &cliJan); err != nil {
		t.Fatalf("decode CLI budget-month %s: %v", want.BudgetMonth, err)
	}
	for label, bm := range map[string]planning.BudgetMonth{"Go": goJan, "CLI": cliJan} {
		open, okOpen := bm.Opening.Value()
		closeBal, okClose := bm.Closing.Value()
		if !okOpen || !okClose ||
			open.String() != want.BudgetMonthOpeningCash ||
			bm.Income.String() != want.BudgetMonthIncome ||
			bm.Expenses.String() != want.BudgetMonthExpenses ||
			closeBal.String() != want.BudgetMonthEndingCash {
			t.Fatalf("%s budget-month %s = (open=%s inc=%s exp=%s close=%s), want (%s, %s, %s, %s)",
				label, want.BudgetMonth, open, bm.Income, bm.Expenses, closeBal,
				want.BudgetMonthOpeningCash, want.BudgetMonthIncome, want.BudgetMonthExpenses, want.BudgetMonthEndingCash)
		}
	}

	goFeb, err := h.MonthlyBudget(ctx, want.OverrideMonth)
	if err != nil {
		t.Fatalf("Go MonthlyBudget(%s): %v", want.OverrideMonth, err)
	}
	cliFebRaw := operationResult(t, c, fmt.Sprintf(`{"month":%q}`, want.OverrideMonth), "ops", "budget-month")
	var cliFeb planning.BudgetMonth
	if err := json.Unmarshal(cliFebRaw, &cliFeb); err != nil {
		t.Fatalf("decode CLI budget-month %s: %v", want.OverrideMonth, err)
	}
	for label, bm := range map[string]planning.BudgetMonth{"Go": goFeb, "CLI": cliFeb} {
		closeBal, ok := bm.Closing.Value()
		if !ok || bm.Expenses.String() != want.OverrideMonthExpenses || closeBal.String() != want.OverrideMonthEndingCash {
			t.Fatalf("%s override budget-month %s = (exp=%s close=%s), want (%s, %s)",
				label, want.OverrideMonth, bm.Expenses, closeBal, want.OverrideMonthExpenses, want.OverrideMonthEndingCash)
		}
	}

	// 2. Bank postings, merchant rules, and bank reconciliation parity across Go and CLI.
	wantBankClose := mustParseUSD(t, want.BankReconciliationClose)
	goJournal, err := h.ExportBankJournal(ctx, planning.BankJournalRequest{
		Destination: "checking",
		Opening: &planning.DatedCash{
			Date:   "2026-01-01",
			Amount: mustParseUSD(t, want.CashBalance),
		},
		Through:   "2026-01-31",
		BankClose: &wantBankClose,
	})
	if err != nil {
		t.Fatalf("Go ExportBankJournal: %v", err)
	}
	cliJournalRaw := operationResult(t, c, fmt.Sprintf(`{"destination":"checking","opening":{"date":"2026-01-01","amount":{"currency":"USD","amount":%q}},"through":"2026-01-31","bankClose":{"currency":"USD","amount":%q}}`, want.CashBalance, want.BankReconciliationClose), "ops", "export-bank-journal")
	var cliJournal planning.BankJournal
	if err := json.Unmarshal(cliJournalRaw, &cliJournal); err != nil {
		t.Fatalf("decode CLI export-bank-journal: %v", err)
	}
	if goJournal.PostingCount != want.BankJournalPostingCount || cliJournal.PostingCount != want.BankJournalPostingCount ||
		goJournal.Closing.String() != want.BankReconciliationClose || cliJournal.Closing.String() != want.BankReconciliationClose {
		t.Fatalf("bank journal Go=(count=%d close=%s) CLI=(count=%d close=%s), want (count=%d close=%s)",
			goJournal.PostingCount, goJournal.Closing, cliJournal.PostingCount, cliJournal.Closing,
			want.BankJournalPostingCount, want.BankReconciliationClose)
	}

	goRecons, err := h.BankReconciliations(ctx, "checking")
	if err != nil {
		t.Fatalf("Go BankReconciliations: %v", err)
	}
	cliReconsRaw := operationResult(t, c, `{"destination":"checking"}`, "ops", "list-bank-reconciliations")
	var cliRecons []planning.BankReconciliation
	if err := json.Unmarshal(cliReconsRaw, &cliRecons); err != nil {
		t.Fatalf("decode CLI list-bank-reconciliations: %v", err)
	}
	if len(goRecons) != want.BankReconciliationCount || len(cliRecons) != want.BankReconciliationCount {
		t.Fatalf("bank reconciliations count Go=%d CLI=%d, want %d", len(goRecons), len(cliRecons), want.BankReconciliationCount)
	}
	if goRecons[0].Status != "reconciled" || cliRecons[0].Status != "reconciled" {
		t.Fatalf("reconciliation status Go=%q CLI=%q, want reconciled", goRecons[0].Status, cliRecons[0].Status)
	}
	goReconClose, ok := goRecons[0].Calculated.Value()
	cliReconClose, okCLI := cliRecons[0].Calculated.Value()
	if !ok || !okCLI || goReconClose.String() != want.BankReconciliationClose || cliReconClose.String() != want.BankReconciliationClose {
		t.Fatalf("reconciliation close Go=%s CLI=%s, want %s", goReconClose, cliReconClose, want.BankReconciliationClose)
	}

	cliRulesRaw := operationResult(t, c, `{}`, "ops", "list-merchant-rules")
	var cliRules []planning.MerchantRule
	if err := json.Unmarshal(cliRulesRaw, &cliRules); err != nil {
		t.Fatalf("decode CLI list-merchant-rules: %v", err)
	}
	if len(cliRules) != want.MerchantRuleCount || cliRules[0].ID != "alder-grocer-rule" {
		t.Fatalf("merchant rules = %+v, want %d with alder-grocer-rule", cliRules, want.MerchantRuleCount)
	}

	// 3. Brokerage lots & inventory exact-cent valuation and cost basis parity across Go and CLI.
	goInv, err := h.InvestmentAccounts(ctx, planning.InvestmentAccountFilter{})
	if err != nil {
		t.Fatalf("Go InvestmentAccounts: %v", err)
	}
	cliInvRaw := operationResult(t, c, `{}`, "ops", "list-investment-accounts")
	var cliInv planning.InvestmentInventory
	if err := json.Unmarshal(cliInvRaw, &cliInv); err != nil {
		t.Fatalf("decode CLI list-investment-accounts: %v", err)
	}
	for label, inv := range map[string]planning.InvestmentInventory{"Go": goInv, "CLI": cliInv} {
		if inv.UnknownBalanceCount != 0 || len(inv.Accounts) != want.BrokerageAccountCount || inv.KnownBalanceTotal.String() != want.BrokerageTotalValuation {
			t.Fatalf("%s inventory = (count=%d unknown=%d total=%s), want (count=%d unknown=0 total=%s)",
				label, len(inv.Accounts), inv.UnknownBalanceCount, inv.KnownBalanceTotal, want.BrokerageAccountCount, want.BrokerageTotalValuation)
		}
		var costBasisCents int64
		var cashVal string
		for _, acct := range inv.Accounts {
			for _, hld := range acct.Account.Holdings {
				if acct.Account.ID == "alder-taxable" && hld.AssetClass == planning.RebalancingHoldingsAssetClassKindCash {
					cashVal = hld.Value.String()
				}
				if hld.CostBasis != nil {
					costBasisCents += hld.CostBasis.Cents()
				}
			}
		}
		if planning.USDFromCents(costBasisCents).String() != want.BrokerageTotalCostBasis || cashVal != want.BrokerageTaxableCash {
			t.Fatalf("%s brokerage basis/cash = (%s, %s), want (%s, %s)",
				label, planning.USDFromCents(costBasisCents), cashVal, want.BrokerageTotalCostBasis, want.BrokerageTaxableCash)
		}
	}

	// 4. Scenarios & quotes parity across Go and CLI.
	goScenarios, err := h.ListScenarios(ctx, true)
	if err != nil {
		t.Fatalf("Go ListScenarios: %v", err)
	}
	cliScenariosRaw := operationResult(t, c, `{"includeArchived":true}`, "ops", "list-scenarios")
	var cliScenarios []planning.ScenarioInfo
	if err := json.Unmarshal(cliScenariosRaw, &cliScenarios); err != nil {
		t.Fatalf("decode CLI list-scenarios: %v", err)
	}
	for label, list := range map[string][]planning.ScenarioInfo{"Go": goScenarios, "CLI": cliScenarios} {
		var activeCount, archivedCount int
		var baseRev string
		var foundArchived bool
		for _, s := range list {
			if s.Archived {
				archivedCount++
				if s.Scenario == want.ArchivedScenarioID {
					foundArchived = true
				}
			} else {
				activeCount++
				if s.Scenario == "base" {
					baseRev = s.Revision.String()
				}
			}
		}
		if activeCount != want.ActiveScenarioCount || archivedCount != want.ArchivedScenarioCount || baseRev != want.BaseScenarioRevision || !foundArchived {
			t.Fatalf("%s scenarios mismatch: active=%d archived=%d baseRev=%q list=%+v", label, activeCount, archivedCount, baseRev, list)
		}
	}

	cliQuotesRaw := operationResult(t, c, fmt.Sprintf(`{"symbols":[%q]}`, want.QuoteSymbol), "ops", "list-quotes")
	var cliQuotes []planning.QuoteObservation
	if err := json.Unmarshal(cliQuotesRaw, &cliQuotes); err != nil {
		t.Fatalf("decode CLI list-quotes: %v", err)
	}
	if len(cliQuotes) != 1 || cliQuotes[0].Price.String() != want.QuotePrice {
		t.Fatalf("CLI quotes = %+v, want %s @ %s", cliQuotes, want.QuoteSymbol, want.QuotePrice)
	}

	// 5. Loans & loan register exact-cent remaining principal and escrow parity across Go and CLI.
	goLoans, err := h.ListLenderLoans(ctx, planning.ListLenderLoansRequest{})
	if err != nil {
		t.Fatalf("Go ListLenderLoans: %v", err)
	}
	cliLoansRaw := operationResult(t, c, `{}`, "ops", "list-lender-loans")
	var cliLoans []planning.LenderLoan
	if err := json.Unmarshal(cliLoansRaw, &cliLoans); err != nil {
		t.Fatalf("decode CLI list-lender-loans: %v", err)
	}
	if len(goLoans) != 1 || len(cliLoans) != 1 || goLoans[0].ID != want.LoanID || cliLoans[0].ID != want.LoanID {
		t.Fatalf("lender loans mismatch: Go=%+v CLI=%+v", goLoans, cliLoans)
	}

	goLoanReg, err := h.LoanRegister(ctx, planning.LoanRegisterRequest{LoanID: want.LoanID, Date: "2026-01-31"})
	if err != nil {
		t.Fatalf("Go LoanRegister: %v", err)
	}
	cliLoanRegRaw := operationResult(t, c, fmt.Sprintf(`{"loanId":%q,"date":"2026-01-31"}`, want.LoanID), "ops", "get-loan-register")
	var cliLoanReg planning.LoanRegisterReport
	if err := json.Unmarshal(cliLoanRegRaw, &cliLoanReg); err != nil {
		t.Fatalf("decode CLI get-loan-register: %v", err)
	}
	for label, reg := range map[string]planning.LoanRegisterReport{"Go": goLoanReg, "CLI": cliLoanReg} {
		if reg.RemainingDebt.String() != want.LoanRemainingPrincipal || reg.Escrow == nil || reg.Escrow.Balance.String() != want.LoanEscrowBalance {
			t.Fatalf("%s loan register = (principal=%s escrow=%+v), want (%s, %s)",
				label, reg.RemainingDebt, reg.Escrow, want.LoanRemainingPrincipal, want.LoanEscrowBalance)
		}
	}

	// 6. Equity grants parity across Go and CLI.
	goGrants, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{})
	if err != nil {
		t.Fatalf("Go ListEquityGrants: %v", err)
	}
	cliGrantsRaw := operationResult(t, c, `{}`, "ops", "list-equity-grants")
	var cliGrants []planning.EquityGrantRecord
	if err := json.Unmarshal(cliGrantsRaw, &cliGrants); err != nil {
		t.Fatalf("decode CLI list-equity-grants: %v", err)
	}
	for label, list := range map[string][]planning.EquityGrantRecord{"Go": goGrants, "CLI": cliGrants} {
		if len(list) != 1 || list[0].Grant.ID != want.EquityGrantID ||
			list[0].Revision.String() != want.EquityGrantRevision ||
			list[0].Grant.TotalShares.String() != want.EquityGrantTotalShares {
			t.Fatalf("%s equity grants mismatch: %+v", label, list)
		}
	}

	// 7. HSA receipts parity across Go and CLI.
	goHSAs, err := h.ListHSAReceipts(ctx, planning.HSAReceiptFilter{})
	if err != nil {
		t.Fatalf("Go ListHSAReceipts: %v", err)
	}
	cliHSAsRaw := operationResult(t, c, `{}`, "ops", "list-hsa-receipts")
	var cliHSAs []planning.HSAReceiptRecord
	if err := json.Unmarshal(cliHSAsRaw, &cliHSAs); err != nil {
		t.Fatalf("decode CLI list-hsa-receipts: %v", err)
	}
	for label, list := range map[string][]planning.HSAReceiptRecord{"Go": goHSAs, "CLI": cliHSAs} {
		if len(list) != 1 || list[0].Receipt.ID != want.HSAReceiptID ||
			list[0].Revision.String() != want.HSAReceiptRevision ||
			list[0].UnreimbursedAmount.String() != want.HSAUnreimbursedTotal {
			t.Fatalf("%s HSA receipts mismatch: %+v", label, list)
		}
	}

	// 8. Real estate properties parity across Go and CLI.
	goProps, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{})
	if err != nil {
		t.Fatalf("Go ListRealEstateProperties: %v", err)
	}
	cliPropsRaw := operationResult(t, c, `{}`, "ops", "list-real-estate-properties")
	var cliProps []planning.RealEstatePropertyRecord
	if err := json.Unmarshal(cliPropsRaw, &cliProps); err != nil {
		t.Fatalf("decode CLI list-real-estate-properties: %v", err)
	}
	for label, list := range map[string][]planning.RealEstatePropertyRecord{"Go": goProps, "CLI": cliProps} {
		if len(list) != 1 || list[0].Property.ID != want.RealEstatePropertyID ||
			list[0].Revision.String() != want.RealEstatePropertyRevision ||
			list[0].Property.LenderLoanID != want.LoanID ||
			list[0].Property.PurchasePrice.String() != want.RealEstatePurchasePrice {
			t.Fatalf("%s real estate mismatch: %+v", label, list)
		}
		adj := planning.USDFromCents(list[0].Property.PurchasePrice.Cents() + list[0].Property.ClosingCosts.Cents() + list[0].Property.CapitalImprovements.Cents())
		if adj.String() != want.RealEstateAdjustedBasis {
			t.Fatalf("%s real estate adjusted basis = %s, want %s", label, adj, want.RealEstateAdjustedBasis)
		}
	}

	// 9. Reimbursements parity across Go and CLI.
	goClaims, err := h.ReimbursementClaims(ctx, planning.ReimbursementClaimsRequest{Date: "2026-01-31"})
	if err != nil {
		t.Fatalf("Go ReimbursementClaims: %v", err)
	}
	cliClaimsRaw := operationResult(t, c, `{"date":"2026-01-31"}`, "ops", "list-reimbursement-claims")
	var cliClaims planning.ReimbursementClaimsReport
	if err := json.Unmarshal(cliClaimsRaw, &cliClaims); err != nil {
		t.Fatalf("decode CLI list-reimbursement-claims: %v", err)
	}
	for label, rep := range map[string]planning.ReimbursementClaimsReport{"Go": goClaims, "CLI": cliClaims} {
		if len(rep.Claims) != 1 || rep.Claims[0].Claim.ID != want.ReimbursementClaimID ||
			rep.ReviewedOutstanding.String() != want.ReimbursementOutstanding {
			t.Fatalf("%s reimbursement claims mismatch: %+v", label, rep)
		}
	}

	// 10. Currency records parity via household-currency-report.
	goCurr, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-01-31"})
	if err != nil {
		t.Fatalf("Go HouseholdCurrencyReport: %v", err)
	}
	cliCurrRaw := operationResult(t, c, `{"asOf":"2026-01-31"}`, "ops", "household-currency-report")
	var cliCurr planning.HouseholdCurrencyReport
	if err := json.Unmarshal(cliCurrRaw, &cliCurr); err != nil {
		t.Fatalf("decode CLI household-currency-report: %v", err)
	}
	if goCurr.Currency != want.ReportingCurrency || cliCurr.Currency != want.ReportingCurrency {
		t.Fatalf("reporting currency Go=%q CLI=%q, want %q", goCurr.Currency, cliCurr.Currency, want.ReportingCurrency)
	}
}

func buildV010Schema13Fixture(t *testing.T, ctx context.Context, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	dbPath := filepath.Join(dir, "household.sqlite")
	_ = os.Remove(dbPath)

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open v0.1.0-schema13 db: %v", err)
	}

	// 1. Budget: opening cash $6,342.19, recurring income $8,412.37, bills $2,145.83 + $187.46, plus 2026-02 bill override.
	cashRev, err := h.SetOpeningCash(ctx, "2026-01-01", mustParseUSD(t, "6342.19"), "")
	if err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "alder-salary",
		Name:      "Alder Household Salary",
		Kind:      planning.Income,
		Frequency: planning.Monthly,
		StartDate: "2026-01-01",
		Amount:    mustParseUSD(t, "8412.37"),
	}, ""); err != nil {
		t.Fatalf("SaveEntry salary: %v", err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "alder-housing",
		Name:      "Alder Housing Reserve",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2026-01-05",
		Amount:    mustParseUSD(t, "2145.83"),
	}, ""); err != nil {
		t.Fatalf("SaveEntry housing: %v", err)
	}
	utilRev, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "alder-utilities",
		Name:      "Alder Municipal Utilities",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2026-01-12",
		Amount:    mustParseUSD(t, "187.46"),
	}, "")
	if err != nil {
		t.Fatalf("SaveEntry utilities: %v", err)
	}
	overrideAmt := mustParseUSD(t, "212.95")
	if _, err := h.SetBillOverride(ctx, planning.BillOverrideRequest{
		ID:       "alder-utilities",
		Month:    "2026-02",
		Amount:   &overrideAmt,
		Revision: utilRev,
	}); err != nil {
		t.Fatalf("SetBillOverride: %v", err)
	}

	// 2. Bank postings: merchant rule, manual checking postings, card CSV posting, finished reconciliation.
	if _, err := h.SaveMerchantRule(ctx, planning.MerchantRule{
		ID:            "alder-grocer-rule",
		Destination:   "checking",
		PayeeContains: "Alder Corner Market",
		Category:      "groceries",
	}); err != nil {
		t.Fatalf("SaveMerchantRule: %v", err)
	}
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "alder-grocery-1",
		Destination: "checking",
		Date:        "2026-01-14",
		Payee:       "Alder Corner Market",
		Amount:      mustParseUSD(t, "-143.27"),
		Category:    "groceries",
	}); err != nil {
		t.Fatalf("SaveManualPosting grocery: %v", err)
	}
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "alder-travel-exp",
		Destination: "checking",
		Date:        "2026-01-16",
		Payee:       "Synthetic Regional Rail",
		Amount:      mustParseUSD(t, "-289.54"),
		Category:    "travel",
	}); err != nil {
		t.Fatalf("SaveManualPosting travel exp: %v", err)
	}
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "alder-travel-repay",
		Destination: "checking",
		Date:        "2026-01-22",
		Payee:       "Alder Employer Reimbursement",
		Amount:      mustParseUSD(t, "100.00"),
		Category:    "travel",
	}); err != nil {
		t.Fatalf("SaveManualPosting travel repay: %v", err)
	}
	mortPmtPosting, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "alder-mortgage-pmt-1",
		Destination: "checking",
		Date:        "2026-01-25",
		Payee:       "Alder Home Servicer",
		Amount:      mustParseUSD(t, "-2487.63"),
	})
	if err != nil {
		t.Fatalf("SaveManualPosting mortgage payment: %v", err)
	}

	cardCSV := "Date,Payee,Ref,Amount\n2026-01-18,Alder Corner Market,ALDER-CARD-01,-56.73\n"
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "alder-card",
		BankID:      "999999999",
		AccountID:   "ALDER-CARD-0001",
		Statement:   cardCSV,
		CSVMapping: &planning.BankCSVMapping{
			AccountType:     "credit-card",
			Currency:        "USD",
			DateFormat:      "YYYY-MM-DD",
			DateColumn:      "Date",
			PayeeColumn:     "Payee",
			ReferenceColumn: "Ref",
			AmountColumn:    "Amount",
		},
	}); err != nil {
		t.Fatalf("ImportBankStatement alder-card: %v", err)
	}

	reconClose := mustParseUSD(t, "3521.75")
	if _, err := h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{
		Destination: "checking",
		Date:        "2026-01-31",
		Opening: &planning.DatedCash{
			Date:   "2026-01-01",
			Amount: mustParseUSD(t, "6342.19"),
		},
		BankClose: &reconClose,
	}); err != nil {
		t.Fatalf("FinishBankReconciliation: %v", err)
	}

	// 3. Brokerage lots & inventory.
	taxableDetail, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "alder-taxable",
			Name:        "Alder Taxable Brokerage",
			Owners:      []string{"Morgan"},
			Institution: "Synthetic Brokerage",
			Kind:        "brokerage",
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(mustParseUSD(t, "11234.56")),
			Holdings: []planning.InvestmentHolding{{
				Name:       "Settled Cash",
				AssetClass: planning.RebalancingHoldingsAssetClassKindCash,
				Value:      mustParseUSD(t, "11234.56"),
			}},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount alder-taxable: %v", err)
	}
	taxableDetail, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  "alder-taxable",
		Revision: taxableDetail.Revision,
		Trade: planning.BrokerageTrade{
			ID:         "alder-buy-synth-1",
			Date:       "2026-01-15",
			Side:       "buy",
			Symbol:     "SYNTH-US",
			Shares:     35,
			Price:      mustParseUSD(t, "286.12"),
			Commission: mustParseUSD(t, "0.00"),
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageTrade: %v", err)
	}
	taxableDetail, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  "alder-taxable",
		Revision: taxableDetail.Revision,
		Dividend: planning.BrokerageDividend{
			ID:           "alder-div-synth-1",
			Date:         "2026-01-31",
			Symbol:       "SYNTH-US",
			Amount:       mustParseUSD(t, "14.20"),
			TaxCharacter: "qualified",
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageDividend: %v", err)
	}

	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "alder-hsa",
			Name:        "Alder Family HSA",
			Owners:      []string{"Morgan"},
			Institution: "Synthetic HSA",
			Kind:        "hsa",
			OpenedOn:    "2021-01-01",
			AsOf:        "2026-01-31",
			Balance:     planning.KnownBalance(mustParseUSD(t, "8765.43")),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount alder-hsa: %v", err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
		ID:        "alder-hsa-contrib-2026",
		Date:      "2026-01-15",
		ToAccount: "alder-hsa",
		Amount:    mustParseUSD(t, "358.33"),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow: %v", err)
	}

	// 4. Scenarios (5 revision rows across 3 scenarios) & multi-revision quotes (2 revision rows for SYNTH-US).
	samplePlanBytes, err := os.ReadFile(filepath.Join("..", "..", "examples", "plan.json"))
	if err != nil {
		t.Fatalf("read examples/plan.json: %v", err)
	}
	var samplePlan planning.Plan
	if err := json.Unmarshal(samplePlanBytes, &samplePlan); err != nil {
		t.Fatalf("decode examples/plan.json: %v", err)
	}
	if _, err := h.CreateScenario(ctx, "base", samplePlan); err != nil {
		t.Fatalf("CreateScenario base: %v", err)
	}
	linkedInfo, err := h.ForkScenario(ctx, "base", "budget-linked", "1")
	if err != nil {
		t.Fatalf("ForkScenario budget-linked: %v", err)
	}
	if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
		Scenario: "budget-linked",
		Action:   "link",
		Month:    "2026-01",
		Revision: linkedInfo.Revision,
	}); err != nil {
		t.Fatalf("UseBudgetCash budget-linked: %v", err)
	}
	draftInfo, err := h.ForkScenario(ctx, "base", "prior-draft", "1")
	if err != nil {
		t.Fatalf("ForkScenario prior-draft: %v", err)
	}
	if _, err := h.ArchiveScenario(ctx, "prior-draft", draftInfo.Revision); err != nil {
		t.Fatalf("ArchiveScenario prior-draft: %v", err)
	}

	quotePrice1, err := planning.ParseUnitPrice("284.35")
	if err != nil {
		t.Fatalf("ParseUnitPrice rev 1: %v", err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
		Symbol: "SYNTH-US",
		Price:  quotePrice1,
		AsOf:   time.Date(2025, 12, 31, 20, 0, 0, 0, time.UTC),
		Source: "synthetic-corpus",
	}}); err != nil {
		t.Fatalf("SaveQuotes rev 1: %v", err)
	}
	quotePrice2, err := planning.ParseUnitPrice("294.75")
	if err != nil {
		t.Fatalf("ParseUnitPrice rev 2: %v", err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
		Symbol: "SYNTH-US",
		Price:  quotePrice2,
		AsOf:   time.Date(2026, 1, 31, 20, 0, 0, 0, time.UTC),
		Source: "synthetic-corpus",
	}}); err != nil {
		t.Fatalf("SaveQuotes rev 2: %v", err)
	}

	// 5. Loans.
	mortAPR := 0.06125
	mortTerm := 360
	openEscrow := mustParseUSD(t, "1250.00")
	minPmt := mustParseUSD(t, "2087.18")
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:                 "alder-mortgage",
		Date:               "2026-01-01",
		Principal:          mustParseUSD(t, "312450.75"),
		OpeningEscrow:      &openEscrow,
		DefaultAPR:         &mortAPR,
		DefaultMinPayment:  &minPmt,
		OriginalTermMonths: &mortTerm,
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	pmtEscrow := mustParseUSD(t, "400.45")
	if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
		LoanID:      "alder-mortgage",
		Principal:   mustParseUSD(t, "492.38"),
		Interest:    mustParseUSD(t, "1594.80"),
		Escrow:      &pmtEscrow,
		Destination: "checking",
		FITID:       "alder-mortgage-pmt-1",
		Revision:    mortPmtPosting.Revision,
	}); err != nil {
		t.Fatalf("RecordLoanPayment: %v", err)
	}
	if _, err := h.RecordEscrowDisbursement(ctx, planning.EscrowDisbursement{
		LoanID:   "alder-mortgage",
		ID:       "alder-tax-disb-1",
		Date:     "2026-01-28",
		Category: "property-tax",
		Amount:   mustParseUSD(t, "812.35"),
	}); err != nil {
		t.Fatalf("RecordEscrowDisbursement: %v", err)
	}

	// 6. Equity grants: rev 1 (125.5 shares) -> rev 2 (130.5 shares).
	totalShares1, err := planning.ParseShareQuantity("125.5")
	if err != nil {
		t.Fatalf("ParseShareQuantity: %v", err)
	}
	t1Shares, err := planning.ParseShareQuantity("62.75")
	if err != nil {
		t.Fatalf("ParseShareQuantity: %v", err)
	}
	t2Shares1, err := planning.ParseShareQuantity("62.75")
	if err != nil {
		t.Fatalf("ParseShareQuantity: %v", err)
	}
	grantRec, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID:          "alder-rsu-2025",
			Kind:        "rsu",
			Symbol:      "SYNTH-US",
			Owner:       "Morgan",
			Employer:    "Alder Synthetic Labs",
			GrantDate:   "2025-02-15",
			TotalShares: totalShares1,
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "tranche-1", VestDate: "2026-02-15", Shares: t1Shares},
				{ID: "tranche-2", VestDate: "2027-02-15", Shares: t2Shares1},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveEquityGrant rev 1: %v", err)
	}
	totalShares2, err := planning.ParseShareQuantity("130.5")
	if err != nil {
		t.Fatalf("ParseShareQuantity rev 2: %v", err)
	}
	t2Shares2, err := planning.ParseShareQuantity("67.75")
	if err != nil {
		t.Fatalf("ParseShareQuantity rev 2 tranche: %v", err)
	}
	grantRec, err = h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Revision: grantRec.Revision,
		Grant: planning.EquityGrant{
			ID:          "alder-rsu-2025",
			Kind:        "rsu",
			Symbol:      "SYNTH-US",
			Owner:       "Morgan",
			Employer:    "Alder Synthetic Labs",
			GrantDate:   "2025-02-15",
			TotalShares: totalShares2,
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "tranche-1", VestDate: "2026-02-15", Shares: t1Shares},
				{ID: "tranche-2", VestDate: "2027-02-15", Shares: t2Shares2},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveEquityGrant rev 2: %v", err)
	}

	// 7. HSA receipts: rev 1 ($418.75 unreimbursed) -> rev 2 ($118.75 partial reimbursement on 2026-02-15 -> $300.00 unreimbursed).
	hsaRec, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
		Receipt: planning.HSAReceipt{
			ID:           "alder-hsa-dental",
			HSAAccountID: "alder-hsa",
			ServiceDate:  "2026-01-20",
			Provider:     "Alder Synthetic Dental",
			Amount:       mustParseUSD(t, "418.75"),
		},
	})
	if err != nil {
		t.Fatalf("SaveHSAReceipt rev 1: %v", err)
	}
	hsaRec, err = h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
		Revision: hsaRec.Revision,
		Receipt: planning.HSAReceipt{
			ID:               "alder-hsa-dental",
			HSAAccountID:     "alder-hsa",
			ServiceDate:      "2026-01-20",
			Provider:         "Alder Synthetic Dental",
			Amount:           mustParseUSD(t, "418.75"),
			ReimbursedAmount: mustParseUSD(t, "118.75"),
			ReimbursedOn:     "2026-02-15",
		},
	})
	if err != nil {
		t.Fatalf("SaveHSAReceipt rev 2: %v", err)
	}

	// 8. Real estate: rev 1 ($36,115.00 improvements -> $512,350.25 basis) -> rev 2 ($41,115.00 -> $517,350.25 basis).
	reRec, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "alder-primary",
			Name:                      "Alder Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Morgan",
			PurchaseDate:              "2026-01-01",
			PurchasePrice:             mustParseUSD(t, "465000.00"),
			ClosingCosts:              mustParseUSD(t, "11235.25"),
			CapitalImprovements:       mustParseUSD(t, "36115.00"),
			PrimaryResidenceStartDate: "2026-01-01",
			PrimaryResidenceEndDate:   "2026-01-31",
			LenderLoanID:              "alder-mortgage",
		},
	})
	if err != nil {
		t.Fatalf("SaveRealEstateProperty rev 1: %v", err)
	}
	reRec, err = h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Revision: reRec.Revision,
		Property: planning.RealEstateProperty{
			ID:                        "alder-primary",
			Name:                      "Alder Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Morgan",
			PurchaseDate:              "2026-01-01",
			PurchasePrice:             mustParseUSD(t, "465000.00"),
			ClosingCosts:              mustParseUSD(t, "11235.25"),
			CapitalImprovements:       mustParseUSD(t, "41115.00"),
			PrimaryResidenceStartDate: "2026-01-01",
			PrimaryResidenceEndDate:   "2026-02-15",
			LenderLoanID:              "alder-mortgage",
		},
	})
	if err != nil {
		t.Fatalf("SaveRealEstateProperty rev 2: %v", err)
	}

	// 9. Reimbursements.
	if _, err := h.SaveReimbursementClaim(ctx, planning.SaveReimbursementClaimRequest{
		Claim: planning.ReimbursementClaim{
			ID:    "alder-travel-claim",
			Payer: "Alder Synthetic Labs",
			Expense: planning.ClaimPosting{
				Destination: "checking",
				FITID:       "alder-travel-exp",
			},
			ClaimedAmount: mustParseUSD(t, "289.54"),
			Repayments: []planning.ReimbursementPayment{{
				Posting: planning.ClaimPosting{
					Destination: "checking",
					FITID:       "alder-travel-repay",
				},
				Amount: mustParseUSD(t, "100.00"),
			}},
		},
	}); err != nil {
		t.Fatalf("SaveReimbursementClaim: %v", err)
	}

	// 10. Currency records: reporting CAD (rev 1) -> USD (rev 2) + EUR/USD FX rate (1.0845).
	if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "CAD"}); err != nil {
		t.Fatalf("SetReportingCurrency rev 1: %v", err)
	}
	if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "USD"}); err != nil {
		t.Fatalf("SetReportingCurrency rev 2: %v", err)
	}
	if _, err := h.SaveExchangeRates(ctx, planning.SaveExchangeRatesRequest{
		Rates: []planning.StatementQuote{{
			BaseCurrency:  "EUR",
			QuoteCurrency: "USD",
			Rate:          "1.0845",
			Date:          "2026-01-31",
			Source:        "synthetic-corpus",
		}},
	}); err != nil {
		t.Fatalf("SaveExchangeRates: %v", err)
	}

	// Capture live v6 and v7 forecasts and domain totals before stabilizing timestamps.
	v6Receipt, err := h.ForecastWithReceipt(ctx, "base", 12)
	if err != nil {
		t.Fatalf("ForecastWithReceipt v6: %v", err)
	}
	v7Receipt, err := h.ForecastWithAccountsReceipt(ctx, planning.InventoryForecastRequest{
		Scenario:          "budget-linked",
		AccountIDs:        []string{"alder-taxable"},
		ExpectedRevisions: map[string]planning.Revision{"alder-taxable": taxableDetail.Revision},
		Months:            12,
	})
	if err != nil {
		t.Fatalf("ForecastWithAccountsReceipt v7: %v", err)
	}
	bmJan, err := h.MonthlyBudget(ctx, "2026-01")
	if err != nil {
		t.Fatalf("MonthlyBudget(2026-01): %v", err)
	}
	bmFeb, err := h.MonthlyBudget(ctx, "2026-02")
	if err != nil {
		t.Fatalf("MonthlyBudget(2026-02): %v", err)
	}
	janOpen, _ := bmJan.Opening.Value()
	janClose, _ := bmJan.Closing.Value()
	febClose, _ := bmFeb.Closing.Value()

	journal, err := h.ExportBankJournal(ctx, planning.BankJournalRequest{
		Destination: "checking",
		Opening: &planning.DatedCash{
			Date:   "2026-01-01",
			Amount: mustParseUSD(t, "6342.19"),
		},
		Through:   "2026-01-31",
		BankClose: &reconClose,
	})
	if err != nil {
		t.Fatalf("ExportBankJournal: %v", err)
	}
	recons, err := h.BankReconciliations(ctx, "checking")
	if err != nil {
		t.Fatalf("BankReconciliations: %v", err)
	}
	inv, err := h.InvestmentAccounts(ctx, planning.InvestmentAccountFilter{})
	if err != nil {
		t.Fatalf("InvestmentAccounts: %v", err)
	}
	var taxableCash planning.USD
	var totalCostBasisCents int64
	for _, acct := range inv.Accounts {
		for _, holding := range acct.Account.Holdings {
			if acct.Account.ID == "alder-taxable" && holding.AssetClass == planning.RebalancingHoldingsAssetClassKindCash {
				taxableCash = holding.Value
			}
			if holding.CostBasis != nil {
				totalCostBasisCents += holding.CostBasis.Cents()
			}
		}
	}
	loanReg, err := h.LoanRegister(ctx, planning.LoanRegisterRequest{
		LoanID: "alder-mortgage",
		Date:   "2026-01-31",
	})
	if err != nil {
		t.Fatalf("LoanRegister: %v", err)
	}
	claimsReport, err := h.ReimbursementClaims(ctx, planning.ReimbursementClaimsRequest{
		Date: "2026-01-31",
	})
	if err != nil {
		t.Fatalf("ReimbursementClaims: %v", err)
	}

	if err := h.Close(); err != nil {
		t.Fatalf("close v0.1.0-schema13 db: %v", err)
	}

	// Stabilize wall-clock timestamps across plan_history and all 6 schema-13 revision tables
	// so bi-temporal AsOf replay assertions remain deterministic across any host clock.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("reopen v0.1.0-schema13 sqlite: %v", err)
	}
	stabilizeSQL := `
UPDATE history_start SET since_ms = 1767225600000 WHERE singleton = 1;
UPDATE plan_history SET at_ms = 1767225600500;
UPDATE quote_observation SET envelope_json = json_set(envelope_json, '$.recordedAt', '2025-12-31T20:05:00Z') WHERE symbol = 'SYNTH-US' AND revision = 1;
UPDATE quote_observation SET envelope_json = json_set(envelope_json, '$.recordedAt', '2026-01-31T20:05:00Z') WHERE symbol = 'SYNTH-US' AND revision = 2;
UPDATE scenario_revision SET envelope_json = json_set(envelope_json, '$.effectiveAt', '2026-01-01', '$.recordedAt', '2026-01-01T12:00:00Z') WHERE scenario_id = 'base' AND revision = 1;
UPDATE scenario_revision SET envelope_json = json_set(envelope_json, '$.effectiveAt', '2026-01-01', '$.recordedAt', '2026-01-01T12:05:00Z') WHERE scenario_id = 'budget-linked' AND revision = 1;
UPDATE scenario_revision SET envelope_json = json_set(envelope_json, '$.effectiveAt', '2026-01-15', '$.recordedAt', '2026-01-15T12:00:00Z') WHERE scenario_id = 'budget-linked' AND revision = 2;
UPDATE scenario_revision SET envelope_json = json_set(envelope_json, '$.effectiveAt', '2026-01-01', '$.recordedAt', '2026-01-01T12:10:00Z') WHERE scenario_id = 'prior-draft' AND revision = 1;
UPDATE scenario_revision SET envelope_json = json_set(envelope_json, '$.effectiveAt', '2026-02-01', '$.recordedAt', '2026-02-01T12:00:00Z') WHERE scenario_id = 'prior-draft' AND revision = 2;
UPDATE equity_grant_revision SET envelope_json = json_set(envelope_json, '$.recordedAt', '2025-02-15T12:00:00Z') WHERE grant_id = 'alder-rsu-2025' AND revision = 1;
UPDATE equity_grant_revision SET envelope_json = json_set(envelope_json, '$.effectiveAt', '2026-02-15', '$.recordedAt', '2026-02-15T12:00:00Z') WHERE grant_id = 'alder-rsu-2025' AND revision = 2;
UPDATE hsa_receipt_revision SET envelope_json = json_set(envelope_json, '$.recordedAt', '2026-01-20T12:00:00Z') WHERE receipt_id = 'alder-hsa-dental' AND revision = 1;
UPDATE hsa_receipt_revision SET envelope_json = json_set(envelope_json, '$.effectiveAt', '2026-02-15', '$.recordedAt', '2026-02-15T12:00:00Z') WHERE receipt_id = 'alder-hsa-dental' AND revision = 2;
UPDATE real_estate_property_revision SET envelope_json = json_set(envelope_json, '$.recordedAt', '2026-01-01T12:00:00Z') WHERE property_id = 'alder-primary' AND revision = 1;
UPDATE real_estate_property_revision SET envelope_json = json_set(envelope_json, '$.effectiveAt', '2026-02-15', '$.recordedAt', '2026-02-15T12:00:00Z') WHERE property_id = 'alder-primary' AND revision = 2;
UPDATE household_currency_revision SET envelope_json = json_set(envelope_json, '$.effectiveAt', '2026-01-01', '$.recordedAt', '2026-01-01T12:00:00Z') WHERE kind = 'settings' AND revision = 1;
UPDATE household_currency_revision SET envelope_json = json_set(envelope_json, '$.effectiveAt', '2026-01-31', '$.recordedAt', '2026-01-31T12:00:00Z') WHERE kind = 'settings' AND revision = 2;
UPDATE household_currency_revision SET envelope_json = json_set(envelope_json, '$.recordedAt', '2026-01-31T20:00:00Z') WHERE kind = 'rate' AND revision = 1;
`
	if _, err := rawDB.Exec(stabilizeSQL); err != nil {
		rawDB.Close()
		t.Fatalf("stabilize schema-13 timestamps: %v", err)
	}
	var minSeq int64
	if err := rawDB.QueryRow("SELECT min(seq) FROM plan_history").Scan(&minSeq); err != nil {
		rawDB.Close()
		t.Fatalf("read min plan_history seq: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close raw v0.1.0-schema13 db: %v", err)
	}
	compactSQLiteFixture(t, dbPath)

	// Re-verify post-stabilization to populate manifest accurately.
	if _, err := storage.Verify(ctx, dbPath); err != nil {
		t.Fatalf("storage.Verify stabilized v0.1.0-schema13: %v", err)
	}
	roCheck, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("planning.OpenReadOnly stabilized v0.1.0-schema13: %v", err)
	}
	ver, err := roCheck.Verify(ctx)
	if closeErr := roCheck.Close(); closeErr != nil {
		t.Fatalf("close stabilized check household: %v", closeErr)
	}
	if err != nil || !ver.Valid || len(ver.Issues) != 0 {
		t.Fatalf("planning.Verify stabilized v0.1.0-schema13: %+v (%v)", ver, err)
	}

	adjustedBasis := planning.USDFromCents(
		reRec.Property.PurchasePrice.Cents() + reRec.Property.ClosingCosts.Cents() + reRec.Property.CapitalImprovements.Cents(),
	)

	manifest := upgradeCorpusManifest{
		SnapshotID:                    "v0.1.0-schema13",
		CapturedAtVersion:             engine.Version(),
		InitialSchemaVersion:          storage.Version,
		ExpectedUpgradedSchemaVersion: storage.Version,
		ExpectedVerify: upgradeCorpusExpectedVerify{
			Valid:         ver.Valid,
			SchemaVersion: ver.SchemaVersion,
			Records:       ver.Records,
			IssueCount:    len(ver.Issues),
		},
		ExpectedTotals: upgradeCorpusExpectedTotals{
			CashBalance:                "6342.19",
			CashRevision:               cashRev.String(),
			MinPlanHistorySeq:          minSeq,
			HistoryStartSinceMs:        1767225600000,
			BudgetMonth:                "2026-01",
			BudgetMonthOpeningCash:     janOpen.String(),
			BudgetMonthIncome:          bmJan.Income.String(),
			BudgetMonthExpenses:        bmJan.Expenses.String(),
			BudgetMonthEndingCash:      janClose.String(),
			OverrideMonth:              "2026-02",
			OverrideMonthExpenses:      bmFeb.Expenses.String(),
			OverrideMonthEndingCash:    febClose.String(),
			BankJournalPostingCount:    journal.PostingCount,
			BankReconciliationCount:    len(recons),
			BankReconciliationClose:    reconClose.String(),
			MerchantRuleCount:          1,
			BrokerageAccountCount:      len(inv.Accounts),
			BrokerageTotalValuation:    inv.KnownBalanceTotal.String(),
			BrokerageTotalCostBasis:    planning.USDFromCents(totalCostBasisCents).String(),
			BrokerageTaxableCash:       taxableCash.String(),
			LoanID:                     "alder-mortgage",
			LoanRemainingPrincipal:     loanReg.RemainingDebt.String(),
			LoanEscrowBalance:          loanReg.Escrow.Balance.String(),
			EquityGrantID:              grantRec.Grant.ID,
			EquityGrantRevision:        grantRec.Revision.String(),
			EquityGrantTotalShares:     grantRec.Grant.TotalShares.String(),
			HSAReceiptID:               hsaRec.Receipt.ID,
			HSAReceiptRevision:         hsaRec.Revision.String(),
			HSAUnreimbursedTotal:       hsaRec.UnreimbursedAmount.String(),
			RealEstatePropertyID:       reRec.Property.ID,
			RealEstatePropertyRevision: reRec.Revision.String(),
			RealEstatePurchasePrice:    reRec.Property.PurchasePrice.String(),
			RealEstateAdjustedBasis:    adjustedBasis.String(),
			ReimbursementClaimID:       "alder-travel-claim",
			ReimbursementOutstanding:   claimsReport.ReviewedOutstanding.String(),
			ActiveScenarioCount:        2,
			ArchivedScenarioCount:      1,
			ArchivedScenarioID:         "prior-draft",
			BaseScenarioRevision:       "1",
			QuoteSymbol:                "SYNTH-US",
			QuotePrice:                 "294.75",
			ReportingCurrency:          "USD",
			FXPair:                     "EUR/USD",
			FXRate:                     "1.0845",
		},
		ExpectedForecasts: &upgradeCorpusExpectedForecast{
			V6: upgradeCorpusForecastPin{
				ReceiptFile:      "v6-scenario.receipt.json",
				Scenario:         v6Receipt.Scenario,
				ScenarioRevision: v6Receipt.ScenarioRevision.String(),
				Months:           v6Receipt.Months,
				RowCount:         len(v6Receipt.Rows),
				OpeningNetWorth:  v6Receipt.Rows[0].NetWorth.String(),
				ClosingNetWorth:  v6Receipt.Rows[len(v6Receipt.Rows)-1].NetWorth.String(),
				OpeningCash:      v6Receipt.Rows[0].Cash.String(),
				ClosingCash:      v6Receipt.Rows[len(v6Receipt.Rows)-1].Cash.String(),
			},
			V7: upgradeCorpusForecastPin{
				ReceiptFile:      "v7-inventory.receipt.json",
				Scenario:         v7Receipt.Scenario,
				ScenarioRevision: v7Receipt.ScenarioRevision.String(),
				AccountIDs:       []string{"alder-taxable"},
				Months:           v7Receipt.Months,
				RowCount:         len(v7Receipt.Rows),
				OpeningNetWorth:  v7Receipt.Rows[0].NetWorth.String(),
				ClosingNetWorth:  v7Receipt.Rows[len(v7Receipt.Rows)-1].NetWorth.String(),
				OpeningCash:      v7Receipt.Rows[0].Cash.String(),
				ClosingCash:      v7Receipt.Rows[len(v7Receipt.Rows)-1].Cash.String(),
			},
		},
	}
	writeJSONLF(t, filepath.Join(dir, "manifest.json"), manifest)
}

func verifyV010Schema13Snapshot(t *testing.T, root string) {
	ctx := t.Context()
	c := isolatedCLI(t)
	manifest := loadManifest(t, filepath.Join(root, "v0.1.0-schema13", "manifest.json"))
	if manifest.InitialSchemaVersion != 13 || manifest.ExpectedUpgradedSchemaVersion != storage.Version {
		t.Fatalf("unexpected v0.1.0-schema13 manifest versions: %+v", manifest)
	}
	if manifest.ExpectedForecasts == nil {
		t.Fatalf("v0.1.0-schema13 manifest missing expectedForecasts")
	}

	workDB := filepath.Join(t.TempDir(), "v0.1.0-schema13.sqlite")
	copyFixtureFile(t, filepath.Join(root, "v0.1.0-schema13", "household.sqlite"), workDB)
	verifyPreUpgradeReadOnly(t, workDB, 13)

	// Read-only AsOf replay over frozen schema-13 database must not mutate file bytes.
	preAsOfSHA := fileSHA256(t, workDB)
	roH, err := planning.OpenReadOnly(ctx, workDB)
	if err != nil {
		t.Fatalf("planning.OpenReadOnly v0.1.0-schema13 copy: %v", err)
	}
	verifySchema13AsOfReplay(t, ctx, "ro-v13", roH)
	if err := roH.Close(); err != nil {
		t.Fatalf("close read-only v13 household: %v", err)
	}
	if afterAsOfSHA := fileSHA256(t, workDB); afterAsOfSHA != preAsOfSHA {
		t.Fatalf("OpenReadOnly AsOf mutated v13 copy: before=%s after=%s", preAsOfSHA, afterAsOfSHA)
	}

	h, err := planning.Open(ctx, workDB)
	if err != nil {
		t.Fatalf("planning.Open v0.1.0-schema13 copy: %v", err)
	}
	defer h.Close()

	verifyAlderHouseholdParity(t, "v0.1.0-schema13", workDB, h, c, manifest)
	verifySchema13AsOfReplay(t, ctx, "rw-v13", h)

	// Verify 0-cent forecast continuity on pinned v6 and v7 receipts against native schema-13 DB.
	v6Live, err := h.ForecastWithReceipt(ctx, manifest.ExpectedForecasts.V6.Scenario, manifest.ExpectedForecasts.V6.Months)
	if err != nil {
		t.Fatalf("v13 ForecastWithReceipt v6: %v", err)
	}
	taxableAcct, err := h.InvestmentAccount(ctx, "alder-taxable")
	if err != nil {
		t.Fatalf("v13 InvestmentAccount alder-taxable: %v", err)
	}
	v7Live, err := h.ForecastWithAccountsReceipt(ctx, planning.InventoryForecastRequest{
		Scenario:          manifest.ExpectedForecasts.V7.Scenario,
		AccountIDs:        manifest.ExpectedForecasts.V7.AccountIDs,
		ExpectedRevisions: map[string]planning.Revision{"alder-taxable": taxableAcct.Revision},
		Months:            manifest.ExpectedForecasts.V7.Months,
	})
	if err != nil {
		t.Fatalf("v13 ForecastWithAccountsReceipt v7: %v", err)
	}
	for _, tc := range []struct {
		name string
		pin  upgradeCorpusForecastPin
		live planning.ForecastReceipt
	}{
		{"v6", manifest.ExpectedForecasts.V6, v6Live},
		{"v7", manifest.ExpectedForecasts.V7, v7Live},
	} {
		raw, err := os.ReadFile(filepath.Join(root, "receipts", tc.pin.ReceiptFile))
		if err != nil {
			t.Fatalf("read pinned receipt %s: %v", tc.pin.ReceiptFile, err)
		}
		var pinned struct {
			Rows []planning.MonthBalance `json:"rows"`
		}
		if err := json.Unmarshal(raw, &pinned); err != nil {
			t.Fatalf("decode pinned receipt %s: %v", tc.pin.ReceiptFile, err)
		}
		pinnedJSON, _ := json.Marshal(pinned.Rows)
		liveJSON, _ := json.Marshal(tc.live.Rows)
		if !bytes.Equal(pinnedJSON, liveJSON) {
			t.Fatalf("v0.1.0-schema13 %s forecast diverged from pinned %s", tc.name, tc.pin.ReceiptFile)
		}
	}
}

func verifySchema13AsOfReplay(t *testing.T, ctx context.Context, label string, h *planning.Household) {
	t.Helper()

	// 1. 2025-12-31: rev 1 quote ($284.35), rev 1 equity grant (125.5 shares); scenarios/property/HSA not yet effective.
	snap2025, err := h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-31"})
	if err != nil {
		t.Fatalf("%s HouseholdSnapshotAsOf(2025-12-31): %v", label, err)
	}
	if len(snap2025.Quotes) != 1 || snap2025.Quotes[0].Price.String() != "284.35" ||
		len(snap2025.EquityGrants) != 1 || snap2025.EquityGrants[0].Grant.TotalShares.String() != "125.5" ||
		len(snap2025.Scenarios) != 0 || len(snap2025.RealEstateProperties) != 0 || len(snap2025.HSAReceipts) != 0 {
		t.Fatalf("%s snap2025 mismatch: quotes=%+v grants=%+v scenarios=%d props=%d hsa=%d",
			label, snap2025.Quotes, snap2025.EquityGrants, len(snap2025.Scenarios), len(snap2025.RealEstateProperties), len(snap2025.HSAReceipts))
	}

	// 1b. 2026-01-15: reporting currency was CAD (rev 1) before switching to USD on 2026-01-31 (rev 2).
	currJan15, err := h.ReportingCurrencyAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-01-15"})
	if err != nil || currJan15 != "CAD" {
		t.Fatalf("%s ReportingCurrencyAsOf(2026-01-15) = (%q, %v), want CAD", label, currJan15, err)
	}

	// 2. 2026-01-31: rev 2 quote ($294.75), rev 1 HSA ($418.75 unreimbursed), rev 1 property ($512,350.25 basis),
	// rev 1 equity grant (125.5 shares), prior-draft still active (archived on 2026-02-01).
	snapJan31, err := h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-01-31"})
	if err != nil {
		t.Fatalf("%s HouseholdSnapshotAsOf(2026-01-31): %v", label, err)
	}
	if snapJan31.ReportingCurrency != "USD" ||
		len(snapJan31.Quotes) != 1 || snapJan31.Quotes[0].Price.String() != "294.75" ||
		len(snapJan31.EquityGrants) != 1 || snapJan31.EquityGrants[0].Revision != "1" || snapJan31.EquityGrants[0].Grant.TotalShares.String() != "125.5" ||
		len(snapJan31.HSAReceipts) != 1 || snapJan31.HSAReceipts[0].Revision != "1" || snapJan31.HSAReceipts[0].UnreimbursedAmount.String() != "418.75" ||
		len(snapJan31.RealEstateProperties) != 1 || snapJan31.RealEstateProperties[0].Revision != "1" ||
		snapJan31.RealEstateProperties[0].Property.CapitalImprovements.String() != "36115.00" ||
		len(snapJan31.Scenarios) != 3 {
		t.Fatalf("%s snapJan31 mismatch: %+v", label, snapJan31)
	}
	draftJan31, err := h.ScenarioAsOf(ctx, "prior-draft", planning.AsOfQuery{EffectiveDate: "2026-01-31"})
	if err != nil || draftJan31.Archived || draftJan31.Revision != "1" {
		t.Fatalf("%s prior-draft @ 2026-01-31 = (rev=%s archived=%v err=%v), want rev=1 archived=false",
			label, draftJan31.Revision, draftJan31.Archived, err)
	}

	// 3. 2026-02-15: rev 2 updates visible across HSA ($300.00 unreimbursed), property ($41,115.00 improvements -> $517,350.25 basis),
	// equity grant (130.5 shares), and prior-draft archived (rev 2).
	snapFeb15, err := h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-02-15"})
	if err != nil {
		t.Fatalf("%s HouseholdSnapshotAsOf(2026-02-15): %v", label, err)
	}
	if len(snapFeb15.EquityGrants) != 1 || snapFeb15.EquityGrants[0].Revision != "2" || snapFeb15.EquityGrants[0].Grant.TotalShares.String() != "130.5" ||
		len(snapFeb15.HSAReceipts) != 1 || snapFeb15.HSAReceipts[0].Revision != "2" || snapFeb15.HSAReceipts[0].UnreimbursedAmount.String() != "300.00" ||
		len(snapFeb15.RealEstateProperties) != 1 || snapFeb15.RealEstateProperties[0].Revision != "2" ||
		snapFeb15.RealEstateProperties[0].Property.CapitalImprovements.String() != "41115.00" {
		t.Fatalf("%s snapFeb15 mismatch: %+v", label, snapFeb15)
	}
	draftFeb15, err := h.ScenarioAsOf(ctx, "prior-draft", planning.AsOfQuery{EffectiveDate: "2026-02-15"})
	if err != nil || !draftFeb15.Archived || draftFeb15.Revision != "2" {
		t.Fatalf("%s prior-draft @ 2026-02-15 = (rev=%s archived=%v err=%v), want rev=2 archived=true",
			label, draftFeb15.Revision, draftFeb15.Archived, err)
	}

	// 4. Knowledge cutoff: EffectiveDate 2026-02-15 with RecordedCutoff 2026-02-01T23:59:59Z
	// includes prior-draft archive (recorded 2026-02-01T12:00:00Z) while excluding 2026-02-15 rev 2 edits.
	cutoff := time.Date(2026, 2, 1, 23, 59, 59, 0, time.UTC)
	snapCutoff, err := h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{
		EffectiveDate:  "2026-02-15",
		RecordedCutoff: &cutoff,
	})
	if err != nil {
		t.Fatalf("%s HouseholdSnapshotAsOf(2026-02-15, cutoff 2026-02-01): %v", label, err)
	}
	if len(snapCutoff.EquityGrants) != 1 || snapCutoff.EquityGrants[0].Revision != "1" || snapCutoff.EquityGrants[0].Grant.TotalShares.String() != "125.5" ||
		len(snapCutoff.HSAReceipts) != 1 || snapCutoff.HSAReceipts[0].Revision != "1" || snapCutoff.HSAReceipts[0].UnreimbursedAmount.String() != "418.75" ||
		len(snapCutoff.RealEstateProperties) != 1 || snapCutoff.RealEstateProperties[0].Revision != "1" ||
		snapCutoff.RealEstateProperties[0].Property.CapitalImprovements.String() != "36115.00" {
		t.Fatalf("%s snapCutoff mismatch: %+v", label, snapCutoff)
	}
	draftCutoff, err := h.ScenarioAsOf(ctx, "prior-draft", planning.AsOfQuery{
		EffectiveDate:  "2026-02-15",
		RecordedCutoff: &cutoff,
	})
	if err != nil || !draftCutoff.Archived || draftCutoff.Revision != "2" {
		t.Fatalf("%s prior-draft @ cutoff = (rev=%s archived=%v err=%v), want rev=2 archived=true",
			label, draftCutoff.Revision, draftCutoff.Archived, err)
	}
}

func verifyUpgradeCorpusEnvelopes(t *testing.T, root string) {
	ctx := t.Context()
	dir := filepath.Join(root, "envelopes")

	readStrict := func(name string) []byte {
		t.Helper()
		p := filepath.Join(dir, name)
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) || bytes.Contains(data, []byte("\r\n")) {
			t.Fatalf("envelope fixture %s must be UTF-8 without BOM and LF line endings", name)
		}
		return data
	}

	type v1Payload struct {
		ID     string `json:"id"`
		Amount string `json:"amount"`
	}
	type v2Payload struct {
		ID         string `json:"id"`
		Amount     string `json:"amount"`
		BasisCents int64  `json:"basisCents"`
	}

	activeRaw := readStrict("v1-active.envelope.json")
	tombRaw := readStrict("v1-tombstoned.envelope.json")
	futureRaw := readStrict("v99-future.envelope.json")

	upcasters := map[int]planning.UpcasterFunc{
		1: func(raw json.RawMessage) (json.RawMessage, error) {
			var v1 v1Payload
			if err := json.Unmarshal(raw, &v1); err != nil {
				return nil, err
			}
			usd, err := planning.ParseUSD(v1.Amount)
			if err != nil {
				return nil, err
			}
			return json.Marshal(v2Payload{
				ID:         v1.ID,
				Amount:     v1.Amount,
				BasisCents: usd.Cents(),
			})
		},
	}

	// 1. Active v1 -> v2 pure upcaster determinism via public planning.DecodeVersioned.
	pass1, err := planning.DecodeVersioned[v2Payload](activeRaw, 2, upcasters)
	if err != nil {
		t.Fatalf("planning.DecodeVersioned v1-active pass 1: %v", err)
	}
	pass2, err := planning.DecodeVersioned[v2Payload](activeRaw, 2, upcasters)
	if err != nil {
		t.Fatalf("planning.DecodeVersioned v1-active pass 2: %v", err)
	}
	if pass1.SchemaVersion != 2 || pass1.Revision != "1" || pass1.Status != planning.EnvelopeStatusActive ||
		pass1.Payload.BasisCents != 12345 || pass1 != pass2 {
		t.Fatalf("unexpected planning upcasted v1-active: pass1=%+v pass2=%+v", pass1, pass2)
	}
	if _, err := planning.DecodeVersioned[v2Payload](activeRaw, 2, nil); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("missing upcaster err = %v, want planning.ErrUnsupportedSchemaVersion", err)
	}

	// 2. Tombstoned v1 envelope via public planning.DecodeVersioned.
	tomb, err := planning.DecodeVersioned[v2Payload](tombRaw, 2, upcasters)
	if err != nil {
		t.Fatalf("planning.DecodeVersioned v1-tombstoned: %v", err)
	}
	if tomb.SchemaVersion != 2 || tomb.Revision != "2" || tomb.Status != planning.EnvelopeStatusTombstoned ||
		tomb.Payload != (v2Payload{}) {
		t.Fatalf("unexpected planning tombstoned envelope: %+v", tomb)
	}

	// 3. Future v99 envelope fails closed in DecodeVersioned, ReadAsOf, and ScanAsOf.
	if _, err := planning.DecodeVersioned[v2Payload](futureRaw, 2, upcasters); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("v99 DecodeVersioned err = %v, want planning.ErrUnsupportedSchemaVersion", err)
	}

	st := memory.New()
	defer st.Close()
	if err := st.Update(ctx, func(tx household.Writer) error {
		putRev := func(entity string, rev int64, rawEnv []byte) error {
			recBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(rawEnv)})
			if err != nil {
				return err
			}
			return tx.Put(household.Key{
				Collection: "v1/corpus_rev",
				Parts:      []string{entity, storage.FormatRevisionKey(rev)},
			}, recBytes)
		}
		if err := putRev("item-1", 1, activeRaw); err != nil {
			return err
		}
		if err := putRev("item-1", 2, tombRaw); err != nil {
			return err
		}
		return putRev("item-future", 1, futureRaw)
	}); err != nil {
		t.Fatalf("seed memory corpus_rev: %v", err)
	}

	if err := st.View(ctx, func(r household.Reader) error {
		got, err := planning.ReadAsOf[v2Payload](r, "v1/corpus_rev", []string{"item-1"}, planning.AsOfQuery{EffectiveDate: "2026-01-31"}, 2, upcasters)
		if err != nil || got.SchemaVersion != 2 || got.Payload.BasisCents != 12345 {
			t.Fatalf("planning.ReadAsOf active item-1 = (%+v, %v)", got, err)
		}
		if _, err := planning.ReadAsOf[v2Payload](r, "v1/corpus_rev", []string{"item-1"}, planning.AsOfQuery{EffectiveDate: "2026-02-01"}, 2, upcasters); !errors.Is(err, household.ErrNotFound) {
			t.Fatalf("planning.ReadAsOf tombstoned item-1 err = %v, want ErrNotFound", err)
		}
		if _, err := planning.ReadAsOf[v2Payload](r, "v1/corpus_rev", []string{"item-future"}, planning.AsOfQuery{EffectiveDate: "2026-03-15"}, 2, upcasters); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
			t.Fatalf("planning.ReadAsOf v99 err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := planning.ScanAsOf[v2Payload](r, "v1/corpus_rev", nil, planning.AsOfQuery{EffectiveDate: "2026-03-15"}, 2, upcasters); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
			t.Fatalf("planning.ScanAsOf v99 err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func verifyUpgradeCorpusReceipts(t *testing.T, root string) {
	ctx := t.Context()
	c := isolatedCLI(t)
	manifest := loadManifest(t, filepath.Join(root, "v0.1.0-schema12", "manifest.json"))
	if manifest.ExpectedForecasts == nil {
		t.Fatalf("v0.1.0-schema12 manifest missing expectedForecasts")
	}

	workDB := filepath.Join(t.TempDir(), "receipts-db.sqlite")
	copyFixtureFile(t, filepath.Join(root, "v0.1.0-schema12", "household.sqlite"), workDB)

	expectCLIReplayErr := func(label string, body []byte, wantCode string) {
		t.Helper()
		t.Setenv("PLANFI_DB", "unknown-store://offline")
		out, err := c.call(string(body), "--json", "ops", "replay-forecast")
		if err == nil {
			t.Fatalf("%s: expected CLI error %q, succeeded with %s", label, wantCode, out)
		}
		var env envelope
		if uErr := json.Unmarshal([]byte(out), &env); uErr != nil || env.OK || env.Error == nil {
			t.Fatalf("%s: malformed error envelope %s (err=%v)", label, out, uErr)
		}
		if env.Error.Code != wantCode {
			t.Fatalf("%s: CLI error code = %q, want %q (body=%s)", label, env.Error.Code, wantCode, out)
		}
	}

	readPinnedRowsAndMeta := func(filename string) ([]byte, string, string, int, []planning.MonthBalance) {
		t.Helper()
		path := filepath.Join(root, "receipts", filename)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) || bytes.Contains(raw, []byte("\r\n")) {
			t.Fatalf("receipt %s must be UTF-8 without BOM and LF line endings", filename)
		}
		var envelope struct {
			ReceiptVersion  int                     `json:"receiptVersion"`
			EngineVersion   string                  `json:"engineVersion"`
			TaxRulesVersion string                  `json:"taxRulesVersion"`
			Rows            []planning.MonthBalance `json:"rows"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			t.Fatalf("parse pinned metadata for %s: %v", filename, err)
		}
		return raw, envelope.EngineVersion, envelope.TaxRulesVersion, envelope.ReceiptVersion, envelope.Rows
	}

	// 1. Live v6 & v7 receipts generated from the temp copy of v0.1.0-schema12/household.sqlite.
	// Always verifies exact-cent row continuity against pinned golden rows, regardless of cmd/planfi/VERSION.
	h, err := planning.Open(ctx, workDB)
	if err != nil {
		t.Fatalf("planning.Open for live receipts: %v", err)
	}
	liveV6Go, err := h.ForecastWithReceipt(ctx, manifest.ExpectedForecasts.V6.Scenario, manifest.ExpectedForecasts.V6.Months)
	if err != nil {
		h.Close()
		t.Fatalf("Go ForecastWithReceipt v6: %v", err)
	}
	taxableAcct, err := h.InvestmentAccount(ctx, "alder-taxable")
	if err != nil {
		h.Close()
		t.Fatalf("InvestmentAccount alder-taxable: %v", err)
	}
	liveV7Go, err := h.ForecastWithAccountsReceipt(ctx, planning.InventoryForecastRequest{
		Scenario:          manifest.ExpectedForecasts.V7.Scenario,
		AccountIDs:        manifest.ExpectedForecasts.V7.AccountIDs,
		ExpectedRevisions: map[string]planning.Revision{"alder-taxable": taxableAcct.Revision},
		Months:            manifest.ExpectedForecasts.V7.Months,
	})
	if err != nil {
		h.Close()
		t.Fatalf("Go ForecastWithAccountsReceipt v7: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close live receipt household: %v", err)
	}

	t.Setenv("PLANFI_DB", workDB)
	liveV6CLIRaw := operationResult(t, c, fmt.Sprintf(`{"scenario":%q,"months":%d}`, manifest.ExpectedForecasts.V6.Scenario, manifest.ExpectedForecasts.V6.Months), "ops", "saved-forecast-receipt")
	liveV7CLIRaw := operationResult(t, c, fmt.Sprintf(`{"scenario":%q,"accountIds":["alder-taxable"],"expectedRevisions":{"alder-taxable":%q},"months":%d}`,
		manifest.ExpectedForecasts.V7.Scenario, taxableAcct.Revision, manifest.ExpectedForecasts.V7.Months), "ops", "saved-forecast-receipt")

	for _, tc := range []struct {
		name      string
		pin       upgradeCorpusForecastPin
		liveGo    planning.ForecastReceipt
		liveCLI   json.RawMessage
		wantVer   int
		wantV7Src bool
	}{
		{"v6-scenario", manifest.ExpectedForecasts.V6, liveV6Go, liveV6CLIRaw, 6, false},
		{"v7-inventory", manifest.ExpectedForecasts.V7, liveV7Go, liveV7CLIRaw, 7, true},
	} {
		t.Run("live-and-static-"+tc.name, func(t *testing.T) {
			staticRaw, staticEngine, staticTax, staticVer, pinnedRows := readPinnedRowsAndMeta(tc.pin.ReceiptFile)
			if staticVer != tc.wantVer {
				t.Fatalf("%s static receiptVersion = %d, want %d", tc.name, staticVer, tc.wantVer)
			}
			if tc.liveGo.ReceiptVersion != tc.wantVer {
				t.Fatalf("%s live Go receiptVersion = %d, want %d", tc.name, tc.liveGo.ReceiptVersion, tc.wantVer)
			}
			if tc.wantV7Src {
				if len(tc.liveGo.AccountSources) != 1 || tc.liveGo.AccountSources[0].AccountID != "alder-taxable" || tc.liveGo.BudgetCashSource == nil {
					t.Fatalf("%s missing v7 accountSources or budgetCashSource: sources=%+v cash=%+v", tc.name, tc.liveGo.AccountSources, tc.liveGo.BudgetCashSource)
				}
			}

			// Byte-identical JSON row parity between pinned static receipt and live generated receipts.
			pinnedRowsJSON, err := json.Marshal(pinnedRows)
			if err != nil {
				t.Fatalf("marshal pinned rows: %v", err)
			}
			liveGoRowsJSON, err := json.Marshal(tc.liveGo.Rows)
			if err != nil {
				t.Fatalf("marshal live Go rows: %v", err)
			}
			if !bytes.Equal(liveGoRowsJSON, pinnedRowsJSON) {
				t.Fatalf("%s live Go rows diverged from pinned %s", tc.name, tc.pin.ReceiptFile)
			}

			var liveCLIReceipt planning.ForecastReceipt
			if err := json.Unmarshal(tc.liveCLI, &liveCLIReceipt); err != nil {
				t.Fatalf("decode live CLI receipt: %v", err)
			}
			liveCLIRowsJSON, err := json.Marshal(liveCLIReceipt.Rows)
			if err != nil {
				t.Fatalf("marshal live CLI rows: %v", err)
			}
			if !bytes.Equal(liveCLIRowsJSON, pinnedRowsJSON) {
				t.Fatalf("%s live CLI rows diverged from pinned %s", tc.name, tc.pin.ReceiptFile)
			}

			// Check manifest exact-cent opening/closing pins.
			if len(pinnedRows) != tc.pin.RowCount ||
				pinnedRows[0].NetWorth.String() != tc.pin.OpeningNetWorth ||
				pinnedRows[len(pinnedRows)-1].NetWorth.String() != tc.pin.ClosingNetWorth ||
				pinnedRows[0].Cash.String() != tc.pin.OpeningCash ||
				pinnedRows[len(pinnedRows)-1].Cash.String() != tc.pin.ClosingCash {
				t.Fatalf("%s manifest pin mismatch: got (len=%d nw=%s->%s cash=%s->%s), want (len=%d nw=%s->%s cash=%s->%s)",
					tc.name, len(pinnedRows), pinnedRows[0].NetWorth, pinnedRows[len(pinnedRows)-1].NetWorth,
					pinnedRows[0].Cash, pinnedRows[len(pinnedRows)-1].Cash,
					tc.pin.RowCount, tc.pin.OpeningNetWorth, tc.pin.ClosingNetWorth, tc.pin.OpeningCash, tc.pin.ClosingCash)
			}

			// Offline replay of live receipts (unusable PLANFI_DB) via both Go and CLI.
			t.Setenv("PLANFI_DB", "unknown-store://offline")
			replayedLiveGo, err := planning.ReplayForecast(ctx, tc.liveGo)
			if err != nil {
				t.Fatalf("%s Go live replay failed: %v", tc.name, err)
			}
			replayedLiveGoJSON, _ := json.Marshal(replayedLiveGo)
			if !bytes.Equal(replayedLiveGoJSON, pinnedRowsJSON) {
				t.Fatalf("%s Go live replay rows mismatch", tc.name)
			}
			replayedLiveCLIRaw := operationResult(t, c, string(tc.liveCLI), "ops", "replay-forecast")
			var replayedLiveCLI []planning.MonthBalance
			if err := json.Unmarshal(replayedLiveCLIRaw, &replayedLiveCLI); err != nil {
				t.Fatalf("decode CLI live replay: %v", err)
			}
			replayedLiveCLIJSON, _ := json.Marshal(replayedLiveCLI)
			if !bytes.Equal(replayedLiveCLIJSON, pinnedRowsJSON) {
				t.Fatalf("%s CLI live replay rows mismatch", tc.name)
			}

			// Direct replay of static frozen receipt:
			// Matches current engine & tax rules -> MUST succeed byte-identically;
			// Differs (e.g. automated Changesets version bump) -> MUST fail with incompatible_version.
			versionsMatch := staticEngine == engine.Version() && staticTax == specialist.TaxRulesInfo().RulesVersion
			if versionsMatch {
				var staticReceipt planning.ForecastReceipt
				if err := json.Unmarshal(staticRaw, &staticReceipt); err != nil {
					t.Fatalf("%s unmarshal static receipt: %v", tc.name, err)
				}
				goStaticRows, err := planning.ReplayForecast(ctx, staticReceipt)
				if err != nil {
					t.Fatalf("%s Go static replay failed: %v", tc.name, err)
				}
				goStaticJSON, _ := json.Marshal(goStaticRows)
				if !bytes.Equal(goStaticJSON, pinnedRowsJSON) {
					t.Fatalf("%s Go static replay rows mismatch", tc.name)
				}
				cliStaticRaw := operationResult(t, c, string(staticRaw), "ops", "replay-forecast")
				var cliStaticRows []planning.MonthBalance
				if err := json.Unmarshal(cliStaticRaw, &cliStaticRows); err != nil {
					t.Fatalf("decode CLI static replay: %v", err)
				}
				cliStaticJSON, _ := json.Marshal(cliStaticRows)
				if !bytes.Equal(cliStaticJSON, pinnedRowsJSON) {
					t.Fatalf("%s CLI static replay rows mismatch", tc.name)
				}
			} else {
				var staticReceipt planning.ForecastReceipt
				if err := json.Unmarshal(staticRaw, &staticReceipt); !errors.Is(err, planning.ErrIncompatibleReceipt) {
					t.Fatalf("%s mismatched-version Go unmarshal err = %v, want ErrIncompatibleReceipt", tc.name, err)
				}
				expectCLIReplayErr("static-"+tc.name+"-version-drift", staticRaw, "incompatible_version")
			}
		})
	}

	// 2. All four retired / mismatched static receipts MUST fail with ErrIncompatibleReceipt / "incompatible_version".
	retiredFixtures := []struct {
		file    string
		version int
		engine  string
		tax     string
	}{
		{"retired-v4-legacy-revision.receipt.json", 4, "0.1.0-rc.19", "2026.1"},
		{"retired-v5-legacy-format.receipt.json", 5, "0.1.0-rc.25", "2026.5"},
		{"mismatched-engine-v6.receipt.json", 6, "0.0.1-retired", specialist.TaxRulesInfo().RulesVersion},
		{"mismatched-tax-rules-v6.receipt.json", 6, engine.Version(), "2024.1"},
	}
	for _, rf := range retiredFixtures {
		t.Run("retired-"+rf.file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(root, "receipts", rf.file))
			if err != nil {
				t.Fatalf("read %s: %v", rf.file, err)
			}
			// Go UnmarshalJSON check:
			var decoded planning.ForecastReceipt
			if err := json.Unmarshal(raw, &decoded); !errors.Is(err, planning.ErrIncompatibleReceipt) {
				t.Fatalf("%s Go UnmarshalJSON err = %v, want ErrIncompatibleReceipt", rf.file, err)
			}
			// Direct Go ReplayForecast struct check:
			goStruct := liveV6Go
			goStruct.ReceiptVersion = rf.version
			goStruct.EngineVersion = rf.engine
			goStruct.TaxRulesVersion = rf.tax
			if _, err := planning.ReplayForecast(ctx, goStruct); !errors.Is(err, planning.ErrIncompatibleReceipt) {
				t.Fatalf("%s Go ReplayForecast err = %v, want ErrIncompatibleReceipt", rf.file, err)
			}
			// CLI ops replay-forecast check:
			expectCLIReplayErr(rf.file, raw, "incompatible_version")
		})
	}

	// 3. Tampered receipt negative control: +$0.01 on rows[12].netWorth MUST fail with ErrInvalidInput / "invalid_input".
	t.Run("tampered-v6-negative-control", func(t *testing.T) {
		tamperedGo := liveV6Go
		tamperedGo.Rows = slices.Clone(liveV6Go.Rows)
		tamperedGo.Rows[12].NetWorth = planning.USDFromCents(tamperedGo.Rows[12].NetWorth.Cents() + 1)
		if _, err := planning.ReplayForecast(ctx, tamperedGo); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("Go tampered +$0.01 err = %v, want ErrInvalidInput", err)
		}

		var doc map[string]any
		if err := json.Unmarshal(liveV6CLIRaw, &doc); err != nil {
			t.Fatalf("unmarshal live v6 CLI JSON: %v", err)
		}
		rows := doc["rows"].([]any)
		row12 := rows[12].(map[string]any)
		nw := row12["netWorth"].(map[string]any)
		nw["amount"] = planning.USDFromCents(liveV6Go.Rows[12].NetWorth.Cents() + 1).String()
		tamperedBytes, err := json.Marshal(doc)
		if err != nil {
			t.Fatalf("marshal tampered v6 JSON: %v", err)
		}
		expectCLIReplayErr("tampered-v6-plus-1-cent", tamperedBytes, "invalid_input")
	})

	// Ensure manifest records keys are stably inspectable (no stray files).
	keys := make([]string, 0, len(manifest.ExpectedVerify.Records))
	for k := range manifest.ExpectedVerify.Records {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) != 77 {
		t.Fatalf("expected 77 logical collections in v0.1.0-schema12 verify manifest, got %d (%v)", len(keys), keys)
	}
}
