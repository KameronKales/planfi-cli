package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestBrokerageStatementAcrossStores(t *testing.T) {
	rawExample, err := os.ReadFile(filepath.Join("..", "..", "examples", "brokerage-statement.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Account   planning.InvestmentAccount         `json:"account"`
		Statement planning.BrokerageStatementRequest `json:"statement"`
	}
	if err := json.Unmarshal(rawExample, &fixture); err != nil {
		t.Fatal(err)
	}

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "brokerage.sqlite"))
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: fixture.Account})
			if err != nil {
				t.Fatal(err)
			}

			assertUnchanged := func(wantRev int64, wantCash int64, wantValuations int) {
				t.Helper()
				cur, err := h.InvestmentAccount(ctx, fixture.Account.ID)
				if err != nil {
					t.Fatal(err)
				}
				if cur.Revision != wantRev {
					t.Fatalf("want revision %d, got %d", wantRev, cur.Revision)
				}
				var gotCash int64
				for _, hold := range cur.Account.Holdings {
					if hold.AssetClass == "cash" && hold.Lot == nil {
						gotCash = hold.Value.Cents()
					}
				}
				if gotCash != wantCash {
					t.Fatalf("want cash %d cents, got %d cents", wantCash, gotCash)
				}
				vals, err := h.InvestmentValuations(ctx, fixture.Account.ID)
				if err != nil {
					t.Fatal(err)
				}
				if len(vals) != wantValuations {
					t.Fatalf("want %d valuations, got %d", wantValuations, len(vals))
				}
			}

			// 1. Atomic rollback: malformed row after valid earlier rows writes 0 partial revisions.
			badDate := fixture.Statement
			badDate.Statement = strings.Replace(fixture.Statement.Statement, "2026-02-28,interest", "2026-02-30,interest", 1)
			if _, err := h.ImportBrokerageStatement(ctx, badDate); err == nil {
				t.Fatal("expected malformed date row to fail")
			}
			assertUnchanged(1, 1000000, 1)

			// 2. Atomic rollback: insufficient cash row after valid earlier rows writes 0 partial revisions.
			insuffCash := fixture.Statement
			insuffCash.Statement = strings.Replace(
				fixture.Statement.Statement,
				`2026-01-10,buy,VTI,5.5,$240.10,$1.07,"($1,321.62)",,,buy-1`,
				`2026-01-10,buy,VTI,100,$240.10,$1.07,"($24,011.07)",,,buy-1`,
				1,
			)
			if _, err := h.ImportBrokerageStatement(ctx, insuffCash); err == nil {
				t.Fatal("expected insufficient cash buy row to fail")
			}
			assertUnchanged(1, 1000000, 1)

			// 3. Atomic rollback: invalid lot selection on later sell after valid earlier rows writes 0 partial revisions.
			badLot := fixture.Statement
			badLot.LotSelections = map[string][]planning.BrokerageLotSelection{
				"sell-1": {{LotID: "nonexistent-lot", Shares: planning.WholeShares(12)}},
			}
			if _, err := h.ImportBrokerageStatement(ctx, badLot); err == nil {
				t.Fatal("expected invalid lot selection to fail")
			}
			assertUnchanged(1, 1000000, 1)

			// 4. Atomic rollback: unsupported money-market sweep row after valid earlier rows writes 0 partial revisions.
			withSweep := fixture.Statement
			withSweep.Statement = fixture.Statement.Statement + "2026-03-11,buy,SPAXX,10,$1.00,$0.00,-$10.00,,,,sweep-1\n"
			if _, err := h.ImportBrokerageStatement(ctx, withSweep); err == nil {
				t.Fatal("expected unsupported SPAXX sweep row to fail import")
			}
			assertUnchanged(1, 1000000, 1)

			// 5. Full valid batch import commits atomically across all rows.
			imp, err := h.ImportBrokerageStatement(ctx, fixture.Statement)
			if err != nil {
				t.Fatalf("ImportBrokerageStatement: %v", err)
			}
			if !imp.Ready || imp.AppliedCount != 6 || imp.DuplicateCount != 0 || imp.Revision != 8 {
				t.Fatalf("unexpected import result: %+v", imp)
			}
			assertUnchanged(8, 1184940, 8)

			// 6. Idempotent re-import produces 0 duplicate lots, 0 duplicate activities, unchanged revision/cash/holdings.
			reimpReq := fixture.Statement
			reimpReq.Revision = imp.Revision
			reimp, err := h.ImportBrokerageStatement(ctx, reimpReq)
			if err != nil {
				t.Fatalf("re-import: %v", err)
			}
			if !reimp.Ready || reimp.AppliedCount != 0 || reimp.DuplicateCount != 6 || reimp.Revision != 8 {
				t.Fatalf("unexpected re-import result: %+v", reimp)
			}
			assertUnchanged(8, 1184940, 8)

			// 7. ID-less CSV row review persists and deduplicates across re-imports on every store backend.
			idlessMapping := &planning.BrokerageCSVMapping{
				Currency:        "USD",
				DateFormat:      "YYYY-MM-DD",
				DateColumn:      "Date",
				ActionColumn:    "Action",
				AmountColumn:    "Amount",
				ReferencePolicy: "review_missing",
				AmountFormat:    "currency",
			}
			idlessCSV := "Date,Action,Amount\n2026-03-20,interest,$3.11\n"
			idlessReq := planning.BrokerageStatementRequest{
				Account:    acct.Account.ID,
				Revision:   8,
				Statement:  idlessCSV,
				CSVMapping: idlessMapping,
			}
			prev, err := h.PreviewBrokerageStatement(ctx, idlessReq)
			if err != nil || prev.Ready || prev.Rows[0].Status != "needs-reference" || prev.Rows[0].ReferenceReview == nil {
				t.Fatalf("expected needs-reference preview: res=%+v err=%v", prev, err)
			}
			rev := prev.Rows[0].ReferenceReview
			idlessReq.RowReferences = map[string]planning.CSVReferenceChoice{
				rev.RowToken: {Action: "new", FITID: "int-mar-20", CandidateVersion: rev.CandidateVersion},
			}
			imp2, err := h.ImportBrokerageStatement(ctx, idlessReq)
			if err != nil || !imp2.Ready || imp2.AppliedCount != 1 || imp2.Revision != 9 {
				t.Fatalf("id-less import failed: res=%+v err=%v", imp2, err)
			}
			assertUnchanged(9, 1185251, 9)

			// Re-import exact same ID-less CSV without rowReferences -> duplicate, 0 writes.
			reimp2, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
				Account:    acct.Account.ID,
				Revision:   9,
				Statement:  idlessCSV,
				CSVMapping: idlessMapping,
			})
			if err != nil || !reimp2.Ready || reimp2.AppliedCount != 0 || reimp2.DuplicateCount != 1 || reimp2.Revision != 9 {
				t.Fatalf("id-less re-import failed: res=%+v err=%v", reimp2, err)
			}
			assertUnchanged(9, 1185251, 9)
		})
	}
}

func TestBrokerageStatementCLIEndToEnd(t *testing.T) {
	c := isolatedCLI(t)
	db := filepath.Join(t.TempDir(), "brokerage-cli.sqlite")

	rawExample, err := os.ReadFile(filepath.Join("..", "..", "examples", "brokerage-statement.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Account   json.RawMessage `json:"account"`
		Statement json.RawMessage `json:"statement"`
	}
	if err := json.Unmarshal(rawExample, &fixture); err != nil {
		t.Fatal(err)
	}

	savePayload, _ := json.Marshal(map[string]json.RawMessage{"account": fixture.Account})
	operationResult(t, c, string(savePayload), "--db", db, "ops", "save-investment-account")

	// Preview via CLI JSON.
	prevRaw := operationResult(t, c, string(fixture.Statement), "--db", db, "ops", "preview-brokerage-statement")
	var prevRes planning.BrokerageStatementResult
	if err := json.Unmarshal(prevRaw, &prevRes); err != nil || !prevRes.Ready || len(prevRes.Rows) != 6 || prevRes.AppliedCount != 0 {
		t.Fatalf("unexpected CLI preview output: %s err=%v", string(prevRaw), err)
	}

	// Import via CLI JSON.
	impRaw := operationResult(t, c, string(fixture.Statement), "--db", db, "ops", "import-brokerage-statement")
	var impRes planning.BrokerageStatementResult
	if err := json.Unmarshal(impRaw, &impRes); err != nil || !impRes.Ready || impRes.AppliedCount != 6 || impRes.Revision != 8 {
		t.Fatalf("unexpected CLI import output: %s err=%v", string(impRaw), err)
	}
	if len(impRes.Rows[5].LotRelief) != 2 || impRes.Rows[5].LotRelief[1].AllocatedBasis.String() != "480.59" {
		t.Fatalf("expected allocated basis 480.59 on leg 2, got %+v", impRes.Rows[5].LotRelief)
	}

	// Verify saved account balance & settled cash through get-investment-account.
	acctRaw := operationResult(t, c, `{"account":"oak-taxable"}`, "--db", db, "ops", "get-investment-account")
	if !strings.Contains(string(acctRaw), `"amount":"11849.40"`) || !strings.Contains(string(acctRaw), `"revision":8`) {
		t.Fatalf("expected settled cash 11849.40 and revision 8 in get-investment-account, got: %s", string(acctRaw))
	}

	// Verify invalid request returns structured invalid_input JSON error envelope.
	out, err := c.call(`{"account":"oak-taxable","revision":8,"lotReliefPolicy":"average_cost","statement":"Date,Action\n","csvMapping":{"currency":"USD","dateFormat":"YYYY-MM-DD","dateColumn":"Date","actionColumn":"Action","referencePolicy":"review_missing"}}`, "--db", db, "--json", "ops", "preview-brokerage-statement")
	if err == nil || !strings.Contains(out, `"code":"invalid_input"`) || !strings.Contains(out, `"/lotReliefPolicy"`) {
		t.Fatalf("expected invalid_input at /lotReliefPolicy, got err=%v out=%s", err, out)
	}
}
