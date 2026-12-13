package main

import (
	"encoding/json"
	"fmt"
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
				if cur.Revision != planning.RevisionFromInt64(wantRev) {
					t.Fatalf("want revision %d, got %s", wantRev, cur.Revision)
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
			if !imp.Ready || imp.AppliedCount != 6 || imp.DuplicateCount != 0 || imp.Revision != "8" {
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
			if !reimp.Ready || reimp.AppliedCount != 0 || reimp.DuplicateCount != 6 || reimp.Revision != "8" {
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
				Revision:   "8",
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
			if err != nil || !imp2.Ready || imp2.AppliedCount != 1 || imp2.Revision != "9" {
				t.Fatalf("id-less import failed: res=%+v err=%v", imp2, err)
			}
			assertUnchanged(9, 1185251, 9)

			// Re-import exact same ID-less CSV without rowReferences -> duplicate, 0 writes.
			reimp2, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
				Account:    acct.Account.ID,
				Revision:   "9",
				Statement:  idlessCSV,
				CSVMapping: idlessMapping,
			})
			if err != nil || !reimp2.Ready || reimp2.AppliedCount != 0 || reimp2.DuplicateCount != 1 || reimp2.Revision != "9" {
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
	if err := json.Unmarshal(impRaw, &impRes); err != nil || !impRes.Ready || impRes.AppliedCount != 6 || impRes.Revision != "8" {
		t.Fatalf("unexpected CLI import output: %s err=%v", string(impRaw), err)
	}
	if len(impRes.Rows[5].LotRelief) != 2 || impRes.Rows[5].LotRelief[1].AllocatedBasis.String() != "480.59" {
		t.Fatalf("expected allocated basis 480.59 on leg 2, got %+v", impRes.Rows[5].LotRelief)
	}

	// Verify saved account balance & settled cash through get-investment-account.
	acctRaw := operationResult(t, c, `{"account":"oak-taxable"}`, "--db", db, "ops", "get-investment-account")
	if !strings.Contains(string(acctRaw), `"amount":"11849.40"`) || !strings.Contains(string(acctRaw), `"revision":"8"`) {
		t.Fatalf("expected settled cash 11849.40 and revision 8 in get-investment-account, got: %s", string(acctRaw))
	}

	// Verify invalid request returns structured invalid_input JSON error envelope.
	out, err := c.call(`{"account":"oak-taxable","revision":8,"lotReliefPolicy":"average_cost","statement":"Date,Action\n","csvMapping":{"currency":"USD","dateFormat":"YYYY-MM-DD","dateColumn":"Date","actionColumn":"Action","referencePolicy":"review_missing"}}`, "--db", db, "--json", "ops", "preview-brokerage-statement")
	if err == nil || !strings.Contains(out, `"code":"invalid_input"`) || !strings.Contains(out, `"/lotReliefPolicy"`) {
		t.Fatalf("expected invalid_input at /lotReliefPolicy, got err=%v out=%s", err, out)
	}
}

func TestBrokerageStatementCSVPresetAcrossStores(t *testing.T) {
	rawExample, err := os.ReadFile(filepath.Join("..", "..", "examples", "brokerage-csv-presets.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Account  planning.InvestmentAccount         `json:"account"`
		Fidelity planning.BrokerageStatementRequest `json:"fidelity"`
		Vanguard planning.BrokerageStatementRequest `json:"vanguard"`
		Schwab   planning.BrokerageStatementRequest `json:"schwab"`
	}
	if err := json.Unmarshal(rawExample, &fixture); err != nil {
		t.Fatal(err)
	}

	type presetCase struct {
		name           string
		req            planning.BrokerageStatementRequest
		wantCash       int64
		wantRev        int64
		wantApplied    int
		badDateOld     string
		badDateNew     string
		sweepLine      string
		overlapCSV     string
		overlapMatchIx int
		overlapNewIx   int
		overlapCash    int64
	}
	cases := []presetCase{
		{
			name:        "fidelity",
			req:         fixture.Fidelity,
			wantCash:    924940,
			wantRev:     6,
			wantApplied: 5,
			badDateOld:  "02/28/2026,INTEREST EARNED",
			badDateNew:  "02/30/2026,INTEREST EARNED",
			sweepLine:   "01/15/2026,YOU BOUGHT SPAXX,SPAXX**,MONEY MARKET,Cash,10,$1.00,$0.00,$0.00,,-$10.00\n",
			overlapCSV: strings.Join([]string{
				"Run Date,Action,Symbol,Description,Type,Quantity,Price ($),Commission ($),Fees ($),Accrued Interest ($),Amount ($)",
				"03/31/2026,INTEREST EARNED,,CORE CASH SWEEP,Cash,,,,,$0.00,$12.34",
				"02/28/2026,INTEREST EARNED,,CORE CASH SWEEP,Cash,,,,,$0.00,$10.07",
			}, "\n") + "\n",
			overlapMatchIx: 1,
			overlapNewIx:   0,
			overlapCash:    926174,
		},
		{
			name:        "vanguard",
			req:         fixture.Vanguard,
			wantCash:    1184940,
			wantRev:     8,
			wantApplied: 6,
			badDateOld:  "02/28/2026,02/28/2026,Interest",
			badDateNew:  "02/30/2026,02/30/2026,Interest",
			sweepLine:   "12345678,03/11/2026,03/11/2026,Sweep in,Sweep VMFXX,VANGUARD FEDERAL MONEY MARKET FUND,VMFXX,10,$1.00,-$10.00,$0.00,-$10.00,$0.00,CASH\n",
			overlapCSV: strings.Join([]string{
				"Account Number,Trade Date,Transaction Type,Symbol,Shares,Share Price,Transaction Description,Commission Fees,Investment Name,Net Amount",
				"12345678,02/28/2026,Interest,,0.0,0.00,Bank Sweep Interest,$0.00,CORE CASH,$10.07",
				"12345678,03/31/2026,Interest,,0.0,0.00,Bank Sweep Interest,$0.00,CORE CASH,$12.34",
			}, "\n") + "\n",
			overlapMatchIx: 0,
			overlapNewIx:   1,
			overlapCash:    1186174,
		},
		{
			name:        "schwab",
			req:         fixture.Schwab,
			wantCash:    924940,
			wantRev:     6,
			wantApplied: 5,
			badDateOld:  `"02/28/2026","Bank Interest"`,
			badDateNew:  `"02/30/2026","Bank Interest"`,
			sweepLine:   `"03/11/2026","Buy","SWVXX","SCHWAB VALUE ADVANTAGE MONEY FUND","10","$1.00","","-$10.00"` + "\n",
			overlapCSV: strings.Join([]string{
				`"Transactions  for account Individual ...123 as of 04/01/2026"`,
				`"Date","Action","Symbol","Description","Quantity","Price","Fees & Comm","Amount"`,
				`"03/31/2026","Bank Interest","","BANK INTEREST","","","",$12.34`,
				`"02/28/2026","Bank Interest","","BANK INTEREST","","","",$10.07`,
				`"Transactions Total","","","","","","",$22.41`,
			}, "\n") + "\n",
			overlapMatchIx: 1,
			overlapNewIx:   0,
			overlapCash:    926174,
		},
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
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "brokerage-presets.sqlite"))
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					acct := fixture.Account
					acct.ID = "preset-" + tc.name
					if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct}); err != nil {
						t.Fatal(err)
					}

					assertState := func(wantRev int64, wantCash int64, wantVals int) {
						t.Helper()
						cur, err := h.InvestmentAccount(ctx, acct.ID)
						if err != nil {
							t.Fatal(err)
						}
						if cur.Revision != planning.RevisionFromInt64(wantRev) {
							t.Fatalf("want revision %d, got %s", wantRev, cur.Revision)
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
						vals, err := h.InvestmentValuations(ctx, acct.ID)
						if err != nil {
							t.Fatal(err)
						}
						if len(vals) != wantVals {
							t.Fatalf("want %d valuations, got %d", wantVals, len(vals))
						}
					}

					req := tc.req
					req.Account = acct.ID

					// 1. Atomic rollback on malformed row after valid earlier rows -> 0 partial revisions.
					badReq := req
					badReq.Statement = strings.Replace(req.Statement, tc.badDateOld, tc.badDateNew, 1)
					if _, err := h.ImportBrokerageStatement(ctx, badReq); err == nil {
						t.Fatalf("%s: expected malformed date row to fail", tc.name)
					}
					assertState(1, 1000000, 1)

					// 2. Atomic rollback on money-market sweep row -> 0 partial revisions.
					sweepReq := req
					if tc.name == "fidelity" {
						sweepReq.Statement = strings.Replace(req.Statement, "\n\n\"The data", "\n"+tc.sweepLine+"\n\"The data", 1)
					} else if tc.name == "schwab" {
						sweepReq.Statement = strings.Replace(req.Statement, "\"Transactions Total\"", tc.sweepLine+"\"Transactions Total\"", 1)
					} else {
						sweepReq.Statement = req.Statement + tc.sweepLine
					}
					if _, err := h.ImportBrokerageStatement(ctx, sweepReq); err == nil {
						t.Fatalf("%s: expected money-market sweep row to fail import", tc.name)
					}
					assertState(1, 1000000, 1)

					// 3. Preview with csvPreset="auto", assign rowReferences, and import atomically.
					prev, err := h.PreviewBrokerageStatement(ctx, req)
					if err != nil {
						t.Fatalf("%s preview: %v", tc.name, err)
					}
					if prev.CSVPreset != tc.name || len(prev.Rows) != tc.wantApplied {
						t.Fatalf("%s unexpected preview: preset=%q rows=%d", tc.name, prev.CSVPreset, len(prev.Rows))
					}
					refs := make(map[string]planning.CSVReferenceChoice, len(prev.Rows))
					for i, row := range prev.Rows {
						refs[row.ReferenceReview.RowToken] = planning.CSVReferenceChoice{
							Action:           "new",
							FITID:            fmt.Sprintf("%s-row-%d", tc.name, i+1),
							CandidateVersion: row.ReferenceReview.CandidateVersion,
						}
					}
					impReq := req
					impReq.RowReferences = refs
					imp, err := h.ImportBrokerageStatement(ctx, impReq)
					if err != nil {
						t.Fatalf("%s import: %v", tc.name, err)
					}
					if !imp.Ready || imp.CSVPreset != tc.name || imp.AppliedCount != tc.wantApplied || imp.DuplicateCount != 0 || imp.Revision != planning.RevisionFromInt64(tc.wantRev) {
						t.Fatalf("%s unexpected import result: %+v", tc.name, imp)
					}
					assertState(tc.wantRev, tc.wantCash, int(tc.wantRev))

					// 4. Identical re-import (without rowReferences, using explicit preset) -> 0 applied, all duplicates.
					reimpReq := req
					reimpReq.CSVPreset = tc.name
					reimpReq.Revision = imp.Revision
					reimp, err := h.ImportBrokerageStatement(ctx, reimpReq)
					if err != nil {
						t.Fatalf("%s re-import: %v", tc.name, err)
					}
					if !reimp.Ready || reimp.CSVPreset != tc.name || reimp.AppliedCount != 0 || reimp.DuplicateCount != tc.wantApplied || reimp.Revision != planning.RevisionFromInt64(tc.wantRev) {
						t.Fatalf("%s unexpected re-import result: %+v", tc.name, reimp)
					}
					assertState(tc.wantRev, tc.wantCash, int(tc.wantRev))

					// 5. Overlapping export -> match existing row via CandidateFITIDs + add new row -> 0 duplicate lots/activities.
					ovReq := planning.BrokerageStatementRequest{
						Account:   acct.ID,
						Revision:  imp.Revision,
						CSVPreset: "auto",
						Statement: tc.overlapCSV,
					}
					ovPrev, err := h.PreviewBrokerageStatement(ctx, ovReq)
					if err != nil {
						t.Fatalf("%s overlap preview: %v", tc.name, err)
					}
					matchRev := ovPrev.Rows[tc.overlapMatchIx].ReferenceReview
					newRev := ovPrev.Rows[tc.overlapNewIx].ReferenceReview
					if len(matchRev.CandidateFITIDs) != 1 {
						t.Fatalf("%s expected 1 overlap candidate, got %+v", tc.name, matchRev)
					}
					ovReq.RowReferences = map[string]planning.CSVReferenceChoice{
						matchRev.RowToken: {Action: "match", FITID: matchRev.CandidateFITIDs[0], CandidateVersion: matchRev.CandidateVersion},
						newRev.RowToken:   {Action: "new", FITID: tc.name + "-overlap-new", CandidateVersion: newRev.CandidateVersion},
					}
					ovImp, err := h.ImportBrokerageStatement(ctx, ovReq)
					if err != nil {
						t.Fatalf("%s overlap import: %v", tc.name, err)
					}
					if !ovImp.Ready || ovImp.AppliedCount != 1 || ovImp.DuplicateCount != 1 || ovImp.Revision != planning.RevisionFromInt64(tc.wantRev+1) {
						t.Fatalf("%s unexpected overlap import: %+v", tc.name, ovImp)
					}
					assertState(tc.wantRev+1, tc.overlapCash, int(tc.wantRev+1))
				})
			}
		})
	}
}

func TestBrokerageStatementCSVPresetCLIEndToEnd(t *testing.T) {
	c := isolatedCLI(t)
	db := filepath.Join(t.TempDir(), "brokerage-presets-cli.sqlite")

	rawExample, err := os.ReadFile(filepath.Join("..", "..", "examples", "brokerage-csv-presets.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Account  json.RawMessage                    `json:"account"`
		Vanguard planning.BrokerageStatementRequest `json:"vanguard"`
	}
	if err := json.Unmarshal(rawExample, &fixture); err != nil {
		t.Fatal(err)
	}
	savePayload, _ := json.Marshal(map[string]json.RawMessage{"account": fixture.Account})
	operationResult(t, c, string(savePayload), "--db", db, "ops", "save-investment-account")

	// Preview Vanguard combined Holdings + Transactions CSV via CLI JSON with csvPreset="auto".
	reqJSON, _ := json.Marshal(fixture.Vanguard)
	prevRaw := operationResult(t, c, string(reqJSON), "--db", db, "ops", "preview-brokerage-statement")
	var prevRes planning.BrokerageStatementResult
	if err := json.Unmarshal(prevRaw, &prevRes); err != nil || prevRes.CSVPreset != "vanguard" || len(prevRes.Rows) != 6 {
		t.Fatalf("unexpected CLI preset preview: %s err=%v", string(prevRaw), err)
	}

	// Supply rowReferences from preview and import atomically via CLI JSON.
	refs := make(map[string]planning.CSVReferenceChoice, len(prevRes.Rows))
	for i, row := range prevRes.Rows {
		refs[row.ReferenceReview.RowToken] = planning.CSVReferenceChoice{
			Action:           "new",
			FITID:            fmt.Sprintf("cli-van-%d", i+1),
			CandidateVersion: row.ReferenceReview.CandidateVersion,
		}
	}
	impReq := fixture.Vanguard
	impReq.RowReferences = refs
	impJSON, _ := json.Marshal(impReq)
	impRaw := operationResult(t, c, string(impJSON), "--db", db, "ops", "import-brokerage-statement")
	var impRes planning.BrokerageStatementResult
	if err := json.Unmarshal(impRaw, &impRes); err != nil || !impRes.Ready || impRes.CSVPreset != "vanguard" || impRes.AppliedCount != 6 || impRes.Revision != "8" {
		t.Fatalf("unexpected CLI preset import: %s err=%v", string(impRaw), err)
	}

	// Verify structured invalid_input at /csvPreset when both csvPreset and csvMapping supplied.
	out, err := c.call(`{"account":"preset-taxable","revision":8,"csvPreset":"fidelity","csvMapping":{"currency":"USD","dateFormat":"YYYY-MM-DD","dateColumn":"Date","actionColumn":"Action","referencePolicy":"review_missing"},"statement":"Date,Action\n"}`, "--db", db, "--json", "ops", "preview-brokerage-statement")
	if err == nil || !strings.Contains(out, `"code":"invalid_input"`) || !strings.Contains(out, `"/csvPreset"`) {
		t.Fatalf("expected invalid_input at /csvPreset for mutual exclusion, got err=%v out=%s", err, out)
	}

	// Verify structured invalid_input at /csvPreset when csvPreset="auto" receives unrecognized headers.
	out, err = c.call(`{"account":"preset-taxable","revision":8,"csvPreset":"auto","statement":"Date,Action,Symbol,Amount\n2026-01-10,buy,VTI,-100.00\n"}`, "--db", db, "--json", "ops", "preview-brokerage-statement")
	if err == nil || !strings.Contains(out, `"code":"invalid_input"`) || !strings.Contains(out, `"/csvPreset"`) {
		t.Fatalf("expected invalid_input at /csvPreset for unrecognized auto headers, got err=%v out=%s", err, out)
	}
}

func TestBrokerageStatementOFXAcrossStores(t *testing.T) {
	rawExample, err := os.ReadFile(filepath.Join("..", "..", "examples", "brokerage-ofx-statement.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Account       planning.InvestmentAccount         `json:"account"`
		OFX102        planning.BrokerageStatementRequest `json:"ofx102"`
		OFX220Overlap planning.BrokerageStatementRequest `json:"ofx220Overlap"`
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
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "brokerage-ofx.sqlite"))
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: fixture.Account}); err != nil {
				t.Fatal(err)
			}

			assertState := func(wantRev int64, wantCash int64, wantVals int) {
				t.Helper()
				cur, err := h.InvestmentAccount(ctx, fixture.Account.ID)
				if err != nil {
					t.Fatal(err)
				}
				if cur.Revision != planning.RevisionFromInt64(wantRev) {
					t.Fatalf("want revision %d, got %s", wantRev, cur.Revision)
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
				if len(vals) != wantVals {
					t.Fatalf("want %d valuations, got %d", wantVals, len(vals))
				}
			}

			// 1. Atomic rollback: malformed date after valid earlier OFX transactions -> 0 partial revisions.
			badDate := fixture.OFX102
			badDate.Statement = strings.Replace(fixture.OFX102.Statement, "20260228120000", "20260230120000", 1)
			if _, err := h.ImportBrokerageStatement(ctx, badDate); err == nil {
				t.Fatal("expected malformed OFX date to fail")
			}
			assertState(1, 1000000, 1)

			// 2. Atomic rollback: unresolved CUSIP after valid earlier OFX transactions -> 0 partial revisions.
			unresolved := fixture.OFX102
			unresolved.SecurityAliases = nil
			if _, err := h.ImportBrokerageStatement(ctx, unresolved); err == nil {
				t.Fatal("expected unresolved CUSIP to fail")
			}
			assertState(1, 1000000, 1)

			// 3. Atomic rollback: insufficient cash buy after valid opening state -> 0 partial revisions.
			insuffCash := fixture.OFX102
			insuffCash.Statement = strings.Replace(fixture.OFX102.Statement, "<UNITS>5.5\n<UNITPRICE>240.10\n<COMMISSION>1.00\n<FEES>0.07\n<TOTAL>-1321.62", "<UNITS>100\n<UNITPRICE>240.10\n<COMMISSION>1.00\n<FEES>0.07\n<TOTAL>-24011.07", 1)
			if _, err := h.ImportBrokerageStatement(ctx, insuffCash); err == nil {
				t.Fatal("expected insufficient cash OFX buy to fail")
			}
			assertState(1, 1000000, 1)

			// 4. Atomic rollback: unsupported money-market sweep after valid earlier transactions -> 0 partial revisions.
			withSweep := fixture.OFX102
			withSweep.Statement = strings.Replace(
				fixture.OFX102.Statement,
				"</INVTRANLIST>",
				"<BUYMF><INVBUY><INVTRAN><FITID>ofx-sweep-1\n<DTTRADE>20260320\n</INVTRAN><SECID><UNIQUEID>31617H102\n<UNIQUEIDTYPE>CUSIP\n</SECID><UNITS>10\n<UNITPRICE>1.00\n<TOTAL>-10.00\n</INVBUY><BUYTYPE>BUY\n</BUYMF>\n</INVTRANLIST>",
				1,
			)
			withSweep.SecurityAliases = map[string]string{"921908109": "VTSAX", "31617H102": "SPAXX"}
			if _, err := h.ImportBrokerageStatement(ctx, withSweep); err == nil {
				t.Fatal("expected SPAXX sweep transaction to block OFX import")
			}
			assertState(1, 1000000, 1)

			// 5. Full valid OFX 1.02 SGML batch import commits atomically.
			imp, err := h.ImportBrokerageStatement(ctx, fixture.OFX102)
			if err != nil {
				t.Fatalf("import OFX 1.02: %v", err)
			}
			if !imp.Ready || imp.AppliedCount != 7 || imp.DuplicateCount != 0 || imp.Revision != "9" || len(imp.PositionReconciliation) != 2 {
				t.Fatalf("unexpected OFX 1.02 import result: %+v", imp)
			}
			assertState(9, 1172940, 9)

			// 6. Idempotent FITID re-import of identical OFX 1.02 produces 0 writes and 7 duplicates.
			reimpReq := fixture.OFX102
			reimpReq.Revision = imp.Revision
			reimp, err := h.ImportBrokerageStatement(ctx, reimpReq)
			if err != nil {
				t.Fatalf("re-import OFX 1.02: %v", err)
			}
			if !reimp.Ready || reimp.AppliedCount != 0 || reimp.DuplicateCount != 7 || reimp.Revision != "9" {
				t.Fatalf("unexpected OFX 1.02 re-import result: %+v", reimp)
			}
			assertState(9, 1172940, 9)

			// 7. Overlapping OFX 2.20 XML statement deduplicates prior FITIDs and commits only new activity.
			ovImp, err := h.ImportBrokerageStatement(ctx, fixture.OFX220Overlap)
			if err != nil {
				t.Fatalf("import OFX 2.20 overlap: %v", err)
			}
			if !ovImp.Ready || ovImp.AppliedCount != 1 || ovImp.DuplicateCount != 2 || ovImp.Revision != "10" {
				t.Fatalf("unexpected OFX 2.20 overlap result: %+v", ovImp)
			}
			assertState(10, 1174174, 10)
		})
	}
}

func TestBrokerageStatementOFXCLIEndToEnd(t *testing.T) {
	c := isolatedCLI(t)
	db := filepath.Join(t.TempDir(), "brokerage-ofx-cli.sqlite")

	rawExample, err := os.ReadFile(filepath.Join("..", "..", "examples", "brokerage-ofx-statement.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Account       json.RawMessage `json:"account"`
		OFX102        json.RawMessage `json:"ofx102"`
		OFX220Overlap json.RawMessage `json:"ofx220Overlap"`
	}
	if err := json.Unmarshal(rawExample, &fixture); err != nil {
		t.Fatal(err)
	}

	savePayload, _ := json.Marshal(map[string]json.RawMessage{"account": fixture.Account})
	operationResult(t, c, string(savePayload), "--db", db, "ops", "save-investment-account")

	// Preview OFX 1.02 SGML via CLI JSON.
	prevRaw := operationResult(t, c, string(fixture.OFX102), "--db", db, "ops", "preview-brokerage-statement")
	var prevRes planning.BrokerageStatementResult
	if err := json.Unmarshal(prevRaw, &prevRes); err != nil || !prevRes.Ready || len(prevRes.Rows) != 7 || len(prevRes.PositionReconciliation) != 2 {
		t.Fatalf("unexpected CLI OFX preview: %s err=%v", string(prevRaw), err)
	}

	// Import OFX 1.02 SGML via CLI JSON.
	impRaw := operationResult(t, c, string(fixture.OFX102), "--db", db, "ops", "import-brokerage-statement")
	var impRes planning.BrokerageStatementResult
	if err := json.Unmarshal(impRaw, &impRes); err != nil || !impRes.Ready || impRes.AppliedCount != 7 || impRes.Revision != "9" {
		t.Fatalf("unexpected CLI OFX import: %s err=%v", string(impRaw), err)
	}

	// Import overlapping OFX 2.20 XML via CLI JSON.
	ovRaw := operationResult(t, c, string(fixture.OFX220Overlap), "--db", db, "ops", "import-brokerage-statement")
	var ovRes planning.BrokerageStatementResult
	if err := json.Unmarshal(ovRaw, &ovRes); err != nil || !ovRes.Ready || ovRes.AppliedCount != 1 || ovRes.DuplicateCount != 2 || ovRes.Revision != "10" {
		t.Fatalf("unexpected CLI OFX 2.20 overlap import: %s err=%v", string(ovRaw), err)
	}

	// Bank-only OFX returns structured invalid_input at /statement directing callers to preview-bank-statement.
	out, err := c.call(`{"account":"ofx-taxable","revision":10,"statement":"<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"}`, "--db", db, "--json", "ops", "preview-brokerage-statement")
	if err == nil || !strings.Contains(out, `"code":"invalid_input"`) || !strings.Contains(out, `"/statement"`) || !strings.Contains(out, "preview-bank-statement") {
		t.Fatalf("expected invalid_input at /statement directing to preview-bank-statement, got err=%v out=%s", err, out)
	}
}
