package planning_test

import (
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

const syntheticFidelityCSV = `
Brokerage Account History
Account: Individual - X12345678

Run Date,Action,Symbol,Description,Type,Quantity,Price ($),Commission ($),Fees ($),Accrued Interest ($),Amount ($)
03/10/2026,YOU SOLD VANGUARD TOTAL STOCK MKT ETF (VTI) (Cash),VTI,VANGUARD TOTAL STOCK MKT ETF,Cash,-2,$260.00,$1.00,$0.20,,$518.80
02/28/2026,INTEREST EARNED, ,CORE CASH SWEEP,Cash,,,,,$0.00,$10.07
02/15/2026,REINVESTMENT VANGUARD TOTAL STOCK MKT ETF (VTI) (Cash),VTI,VANGUARD TOTAL STOCK MKT ETF,Cash,0.25,$250.00,$0.00,$0.00,,-$62.50
02/01/2026,DIVIDEND RECEIVED VANGUARD TOTAL STOCK MKT ETF (VTI) (Cash),VTI,VANGUARD TOTAL STOCK MKT ETF,Cash,,,,,,$42.15
01/10/2026,YOU BOUGHT VANGUARD TOTAL STOCK MKT ETF (VTI) (Cash),VTI,VANGUARD TOTAL STOCK MKT ETF,Cash,5.5,$240.10,$1.00,$0.07,,"-$1,321.62"

"The data and information in this spreadsheet is provided to you solely for your use."
"Date downloaded 03/15/2026 10:15 a.m ET"
`

const syntheticVanguardCombinedCSV = `Account Number,Investment Name,Symbol,Shares,Share Price,Total Value,Cost Basis,Acquisition Date
12345678,VANGUARD TOTAL STOCK MARKET ETF,VTI,10,$200.00,"$2,000.00","$2,000.00",2024-06-15

Account Number,Trade Date,Settlement Date,Transaction Type,Transaction Description,Investment Name,Symbol,Shares,Share Price,Principal Amount,Commission Fees,Net Amount,Accrued Interest,Account Type
12345678,2026-01-10,2026-01-12,Buy,Buy VTI,VANGUARD TOTAL STOCK MARKET ETF,VTI,5.5,$240.10,"-$1,320.55",$1.07,"-$1,321.62",$0.00,CASH
12345678,02/01/2026,02/01/2026,Dividend,Dividend VTI,VANGUARD TOTAL STOCK MARKET ETF,VTI,0.0,0.00,$42.15,$0.00,$42.15,$0.00,CASH
12345678,02/15/2026,02/15/2026,Reinvestment,Reinvestment VTI,VANGUARD TOTAL STOCK MARKET ETF,VTI,0.25,$250.00,-$62.50,$0.00,-$62.50,$0.00,CASH
12345678,02/28/2026,02/28/2026,Interest,Bank Sweep Interest,CORE CASH,,0.0,0.00,$10.07,$0.00,$10.07,$0.00,CASH
12345678,03/10/2026,03/11/2026,Sell,Sell VTI,VANGUARD TOTAL STOCK MARKET ETF,VTI,-12,$260.00,"$3,120.00",$1.20,"$3,118.80",$0.00,CASH
`

const syntheticSchwabCSV = `"Transactions  for account Individual ...123 as of 03/15/2026 10:00:00 ET"

"Date","Action","Symbol","Description","Quantity","Price","Fees & Comm","Amount"
"03/10/2026","Sell","VTI","VANGUARD TOTAL STOCK MKT ETF","2","$260.00","$1.20","$518.80"
"02/28/2026","Bank Interest","","BANK INTEREST","","","",$10.07
"02/15/2026 as of 02/14/2026","Reinvest Shares","VTI","VANGUARD TOTAL STOCK MKT ETF","0.25","$250.00","","-$62.50"
"02/01/2026","Qualified Dividend","VTI","VANGUARD TOTAL STOCK MKT ETF","","","","$42.15"
"01/10/2026","Buy","VTI","VANGUARD TOTAL STOCK MKT ETF","5.5","$240.10","$1.07","($1,321.62)"
"Transactions Total","","","","","","","-$813.10"
`

func assertInvalidPointer(t *testing.T, err error, wantPtr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected invalid_input error at %q, got nil", wantPtr)
	}
	gotPtr, ok := contractjson.Pointer(err)
	if !ok {
		t.Fatalf("expected JSON pointer %q, got none (err=%v)", wantPtr, err)
	}
	if gotPtr != wantPtr {
		t.Fatalf("expected pointer %q, got %q (err=%v)", wantPtr, gotPtr, err)
	}
}

func TestBrokerageCSVPresetsDiscoveryAndAutoDetection(t *testing.T) {
	presets := planning.BrokerageCSVPresets()
	if len(presets) != 3 {
		t.Fatalf("expected 3 presets, got %d: %+v", len(presets), presets)
	}
	wantOrder := []string{"fidelity", "schwab", "vanguard"}
	for i, want := range wantOrder {
		if presets[i].Name != want {
			t.Fatalf("preset[%d] = %q, want %q", i, presets[i].Name, want)
		}
		if len(presets[i].RequiredHeaders) == 0 || len(presets[i].AutoDetectSignatures) == 0 || len(presets[i].SweepSymbols) == 0 {
			t.Fatalf("preset %q missing metadata: %+v", want, presets[i])
		}
	}
	// Mutate returned copy and confirm defensive copy preserves package state.
	presets[0].RequiredHeaders[0] = "MUTATED"
	presets[0].SweepSymbols[0] = "MUTATED"
	fresh := planning.BrokerageCSVPresets()
	if fresh[0].RequiredHeaders[0] == "MUTATED" || fresh[0].SweepSymbols[0] == "MUTATED" {
		t.Fatal("BrokerageCSVPresets did not return defensive copies")
	}

	// Unambiguous auto-detection for each institution (including preambles/multi-section).
	cases := []struct {
		name string
		csv  string
		want string
	}{
		{"fidelity", syntheticFidelityCSV, "fidelity"},
		{"vanguard-combined", syntheticVanguardCombinedCSV, "vanguard"},
		{"vanguard-transactions-only", "Account Number,Trade Date,Transaction Type,Symbol,Shares,Share Price,Transaction Description,Commission Fees,Investment Name,Principal Amount\n123,2026-01-10,Buy,VTI,1,$200.00,Buy VTI,$0.00,VTI,-$200.00\n", "vanguard"},
		{"schwab", syntheticSchwabCSV, "schwab"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := planning.DetectBrokerageCSVPreset(tc.csv)
			if err != nil || got != tc.want {
				t.Fatalf("DetectBrokerageCSVPreset(%s) = (%q, %v), want (%q, nil)", tc.name, got, err, tc.want)
			}
		})
	}

	// Fail-closed cases: generic unrecognized headers, ambiguous multi-preset headers, NUL, empty, >64 cols.
	ambiguousHeader := "Run Date,Action,Symbol,Description,Quantity,Price ($),Commission ($),Fees ($),Amount ($),Date,Price,Fees & Comm,Amount\n"
	tooManyCols := strings.Repeat("Col,", 65) + "End\n"
	for _, tc := range []struct {
		name string
		csv  string
	}{
		{"generic-brokerage", "Date,Action,Symbol,Shares,Price,Amount\n2026-01-10,buy,VTI,5,200.00,-1000.00\n"},
		{"generic-3-col", "Date,Description,Amount\n01/10/2026,Buy VTI,-1000.00\n"},
		{"ambiguous-fidelity-schwab", ambiguousHeader},
		{"empty", ""},
		{"nul-byte", "Run Date,Action\x00,Symbol\n"},
		{"too-many-cols", tooManyCols},
		{"too-many-preamble-lines", strings.Repeat("Banner line\n", 30) + syntheticSchwabCSV},
	} {
		t.Run("reject-"+tc.name, func(t *testing.T) {
			if got, err := planning.DetectBrokerageCSVPreset(tc.csv); err == nil {
				t.Fatalf("expected error for %s, got preset %q", tc.name, got)
			}
		})
	}
}

func TestBrokerageCSVPresetsMutualExclusionAndAutoFailClosed(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestBrokerageHousehold(t, "oak-preset", "2026-01-01", 1000000)

	// Both csvPreset and csvMapping supplied -> fail closed at /csvPreset.
	_, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:    acct.Account.ID,
		Revision:   acct.Revision,
		Statement:  syntheticFidelityCSV,
		CSVPreset:  "fidelity",
		CSVMapping: standardBrokerageMapping(),
	})
	assertInvalidPointer(t, err, "/csvPreset")

	// Unsupported csvPreset -> fail closed at /csvPreset.
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		Statement: syntheticFidelityCSV,
		CSVPreset: "robinhood",
	})
	assertInvalidPointer(t, err, "/csvPreset")

	// Auto on unrecognized headers -> fail closed at /csvPreset.
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		Statement: "Date,Action,Symbol,Shares,Price,Amount\n2026-01-10,buy,VTI,5,200.00,-1000.00\n",
		CSVPreset: "auto",
	})
	assertInvalidPointer(t, err, "/csvPreset")

	// Auto on ambiguous headers matching >1 presets -> fail closed at /csvPreset.
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		Statement: "Run Date,Action,Symbol,Description,Quantity,Price ($),Commission ($),Fees ($),Amount ($),Date,Price,Fees & Comm,Amount\n",
		CSVPreset: "auto",
	})
	assertInvalidPointer(t, err, "/csvPreset")

	// Neither csvPreset nor csvMapping dispatches to OFX/QFX and rejects raw CSV at /statement.
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		Statement: syntheticFidelityCSV,
	})
	assertInvalidPointer(t, err, "/statement")
}

func TestBrokerageCSVPresetsFidelityEndToEndAndOverlap(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestBrokerageHousehold(t, "fid-taxable", "2026-01-01", 1000000) // $10,000.00

	// 1. Preview with auto vs explicit fidelity -> identical rowTokens and resolved csvPreset="fidelity".
	autoPrev, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		CSVPreset: "auto",
		Statement: syntheticFidelityCSV,
	})
	if err != nil {
		t.Fatalf("PreviewBrokerageStatement(auto): %v", err)
	}
	if autoPrev.CSVPreset != "fidelity" || autoPrev.Ready || len(autoPrev.Rows) != 5 {
		t.Fatalf("unexpected auto Fidelity preview: %+v", autoPrev)
	}
	explicitPrev, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		CSVPreset: "fidelity",
		Statement: syntheticFidelityCSV,
	})
	if err != nil {
		t.Fatalf("PreviewBrokerageStatement(fidelity): %v", err)
	}
	for i := range autoPrev.Rows {
		if autoPrev.Rows[i].ReferenceReview == nil || explicitPrev.Rows[i].ReferenceReview == nil {
			t.Fatalf("row %d missing referenceReview", i)
		}
		if autoPrev.Rows[i].ReferenceReview.RowToken != explicitPrev.Rows[i].ReferenceReview.RowToken {
			t.Fatalf("row %d token mismatch between auto and explicit fidelity", i)
		}
	}

	// 2. Assign durable rowReferences; verify default spec_id holds sell as needs-lot-selection.
	ids := []string{"fid-sell-1", "fid-int-1", "fid-drip-1", "fid-div-1", "fid-buy-1"}
	refs := make(map[string]planning.CSVReferenceChoice, len(ids))
	for i, id := range ids {
		rev := autoPrev.Rows[i].ReferenceReview
		refs[rev.RowToken] = planning.CSVReferenceChoice{
			Action:           "new",
			FITID:            id,
			CandidateVersion: rev.CandidateVersion,
		}
	}
	prevNoLot, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:       acct.Account.ID,
		Revision:      acct.Revision,
		CSVPreset:     "auto",
		Statement:     syntheticFidelityCSV,
		RowReferences: refs,
	})
	if err != nil {
		t.Fatalf("PreviewBrokerageStatement(refs): %v", err)
	}
	if prevNoLot.Ready || prevNoLot.Rows[0].Status != "needs-lot-selection" {
		t.Fatalf("expected sell row needs-lot-selection under default spec_id, got %+v", prevNoLot.Rows[0])
	}

	// 3. Import with explicit spec_id lotSelection (2 shares from fid-buy-1).
	// Cash math: 10000.00 - 1321.62 + 42.15 + 0.00 + 10.07 + 518.80 = $9,249.40 (924940 cents).
	// Basis of 2 sh from 5.5 sh ($1,321.62): round(132162 * 2 / 5.5) = $480.59 -> gain = $518.80 - $480.59 = $38.21.
	imp, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:       acct.Account.ID,
		Revision:      acct.Revision,
		CSVPreset:     "auto",
		Statement:     syntheticFidelityCSV,
		RowReferences: refs,
		LotSelections: map[string][]planning.BrokerageLotSelection{
			"fid-sell-1": {{LotID: "fid-buy-1", Shares: mustStmtShares(t, "2")}},
		},
	})
	if err != nil {
		t.Fatalf("ImportBrokerageStatement(fidelity): %v", err)
	}
	if !imp.Ready || imp.CSVPreset != "fidelity" || imp.AppliedCount != 5 || imp.DuplicateCount != 0 || imp.Revision != "6" {
		t.Fatalf("unexpected Fidelity import result: %+v", imp)
	}
	if len(imp.Rows[0].LotRelief) != 1 || imp.Rows[0].LotRelief[0].AllocatedBasis.Cents() != 48059 || imp.Rows[0].LotRelief[0].RealizedGain.Cents() != 3821 {
		t.Fatalf("unexpected Fidelity sell lotRelief: %+v", imp.Rows[0].LotRelief)
	}
	gotAcct, err := h.InvestmentAccount(ctx, acct.Account.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cash := findCashCents(t, gotAcct); cash != 924940 {
		t.Fatalf("want cash 924940 cents ($9,249.40), got %d", cash)
	}

	// 4. Re-import identical Fidelity CSV without rowReferences -> 0 applied, 5 duplicates.
	reimp, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  imp.Revision,
		CSVPreset: "fidelity",
		Statement: syntheticFidelityCSV,
	})
	if err != nil {
		t.Fatalf("re-import Fidelity: %v", err)
	}
	if !reimp.Ready || reimp.CSVPreset != "fidelity" || reimp.AppliedCount != 0 || reimp.DuplicateCount != 5 || reimp.Revision != "6" {
		t.Fatalf("unexpected Fidelity re-import: %+v", reimp)
	}

	// 5. Overlapping Fidelity export (contains previously imported 02/28 interest + new 03/31 interest).
	overlapCSV := strings.Join([]string{
		"Run Date,Action,Symbol,Description,Type,Quantity,Price ($),Commission ($),Fees ($),Accrued Interest ($),Amount ($)",
		"03/31/2026,INTEREST EARNED,,CORE CASH SWEEP,Cash,,,,,$0.00,$12.34",
		"02/28/2026,INTEREST EARNED,,CORE CASH SWEEP,Cash,,,,,$0.00,$10.07",
		`"Date downloaded 04/01/2026"`,
	}, "\n") + "\n"
	overlapPrev, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  imp.Revision,
		CSVPreset: "auto",
		Statement: overlapCSV,
	})
	if err != nil {
		t.Fatalf("overlap preview: %v", err)
	}
	if len(overlapPrev.Rows) != 2 || len(overlapPrev.Rows[1].ReferenceReview.CandidateFITIDs) != 1 || overlapPrev.Rows[1].ReferenceReview.CandidateFITIDs[0] != "fid-int-1" {
		t.Fatalf("expected overlap row 1 to propose candidate fid-int-1, got %+v", overlapPrev.Rows)
	}
	overlapImp, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  imp.Revision,
		CSVPreset: "auto",
		Statement: overlapCSV,
		RowReferences: map[string]planning.CSVReferenceChoice{
			overlapPrev.Rows[0].ReferenceReview.RowToken: {Action: "new", FITID: "fid-int-2", CandidateVersion: overlapPrev.Rows[0].ReferenceReview.CandidateVersion},
			overlapPrev.Rows[1].ReferenceReview.RowToken: {Action: "match", FITID: "fid-int-1", CandidateVersion: overlapPrev.Rows[1].ReferenceReview.CandidateVersion},
		},
	})
	if err != nil {
		t.Fatalf("overlap import: %v", err)
	}
	if !overlapImp.Ready || overlapImp.AppliedCount != 1 || overlapImp.DuplicateCount != 1 || overlapImp.Revision != "7" {
		t.Fatalf("unexpected overlap import result: %+v", overlapImp)
	}
	gotAfterOverlap, _ := h.InvestmentAccount(ctx, acct.Account.ID)
	if cash := findCashCents(t, gotAfterOverlap); cash != 926174 { // 9249.40 + 12.34
		t.Fatalf("want cash 926174 cents, got %d", cash)
	}

	// 6. Unexpected data row after Fidelity trailing disclaimer fails closed.
	afterDisclaimerCSV := syntheticFidelityCSV + "04/02/2026,INTEREST EARNED,,CORE CASH SWEEP,Cash,,,,,$0.00,$1.00\n"
	if _, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  overlapImp.Revision,
		CSVPreset: "fidelity",
		Statement: afterDisclaimerCSV,
	}); err == nil {
		t.Fatal("expected data row after Fidelity trailing disclaimer to fail closed")
	}
}

func TestBrokerageCSVPresetsVanguardRequiresLotRecords(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestBrokerageHousehold(t, "lot-records", "2026-01-01", 1000000)
	const header = "Account Number,Investment Name,Symbol,Shares,Share Price,Total Value,"
	const holding = "123,Example ETF,VTI,10,$300.00,$3000.00,"
	for _, tc := range []struct {
		name, columns, values, missing, date string
	}{
		{"missing basis column", "Acquisition Date", "2020-06-15", "Cost Basis", "2020-06-15"},
		{"blank basis cell", "Acquisition Date,Cost Basis", "2020-06-15,", "Cost Basis", "2020-06-15"},
		{"valuation date only", "Date,Cost Basis", "2020-06-15,$2100.07", "Acquisition Date", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := planning.BrokerageStatementRequest{
				Account: acct.Account.ID, Revision: acct.Revision, CSVPreset: "vanguard",
				Statement: header + tc.columns + "\n" + holding + tc.values,
			}
			prev, err := h.PreviewBrokerageStatement(ctx, req)
			if err != nil || prev.Ready || len(prev.Rows) != 1 {
				t.Fatalf("preview = %+v, err = %v", prev, err)
			}
			row := prev.Rows[0]
			if row.Kind != "unsupported" || row.Status != "unsupported-row" || row.Date != tc.date || !strings.Contains(row.Reason, tc.missing) {
				t.Fatalf("expected a diagnostic for missing %s, got %+v", tc.missing, row)
			}
			if _, err := h.ImportBrokerageStatement(ctx, req); err == nil {
				t.Fatal("import accepted an incomplete holding")
			}
			after, err := h.InvestmentAccount(ctx, acct.Account.ID)
			if err != nil || after.Revision != acct.Revision || len(after.Account.Holdings) != len(acct.Account.Holdings) {
				t.Fatalf("account after rejected import = %+v, err = %v", after, err)
			}
		})
	}
}

func TestBrokerageCSVPresetsVanguardMultiSectionAndUndatedHoldings(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestBrokerageHousehold(t, "van-taxable", "2026-01-01", 1000000)

	// 1. Combined Vanguard Holdings (with Acquisition Date + Cost Basis) + Transactions via auto preset.
	prev, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		CSVPreset: "auto",
		Statement: syntheticVanguardCombinedCSV,
	})
	if err != nil {
		t.Fatalf("PreviewBrokerageStatement(vanguard combined): %v", err)
	}
	if prev.CSVPreset != "vanguard" || len(prev.Rows) != 6 {
		t.Fatalf("expected vanguard preset with 6 rows, got preset=%q rows=%d", prev.CSVPreset, len(prev.Rows))
	}
	if prev.Rows[0].Kind != "opening_lot" || prev.Rows[0].Date != "2024-06-15" || prev.Rows[0].Symbol != "VTI" {
		t.Fatalf("unexpected Vanguard opening_lot row: %+v", prev.Rows[0])
	}

	ids := []string{"van-open-1", "van-buy-1", "van-div-1", "van-drip-1", "van-int-1", "van-sell-1"}
	refs := make(map[string]planning.CSVReferenceChoice, len(ids))
	for i, id := range ids {
		rev := prev.Rows[i].ReferenceReview
		refs[rev.RowToken] = planning.CSVReferenceChoice{Action: "new", FITID: id, CandidateVersion: rev.CandidateVersion}
	}

	// Import using explicit FIFO (10 sh van-open-1 + 2 sh van-buy-1 -> matches worked example $11,849.40 cash!).
	imp, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:         acct.Account.ID,
		Revision:        acct.Revision,
		CSVPreset:       "auto",
		LotReliefPolicy: "fifo",
		Statement:       syntheticVanguardCombinedCSV,
		RowReferences:   refs,
	})
	if err != nil {
		t.Fatalf("ImportBrokerageStatement(vanguard combined): %v", err)
	}
	if !imp.Ready || imp.CSVPreset != "vanguard" || imp.AppliedCount != 6 || imp.DuplicateCount != 0 || imp.Revision != "8" {
		t.Fatalf("unexpected Vanguard import result: %+v", imp)
	}
	got, _ := h.InvestmentAccount(ctx, acct.Account.ID)
	if cash := findCashCents(t, got); cash != 1184940 {
		t.Fatalf("want cash 1184940 cents ($11,849.40), got %d", cash)
	}

	// Re-import identical combined Vanguard CSV without rowReferences -> 0 applied, 6 duplicates.
	reimp, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:         acct.Account.ID,
		Revision:        imp.Revision,
		CSVPreset:       "vanguard",
		LotReliefPolicy: "fifo",
		Statement:       syntheticVanguardCombinedCSV,
	})
	if err != nil || !reimp.Ready || reimp.AppliedCount != 0 || reimp.DuplicateCount != 6 || reimp.Revision != "8" {
		t.Fatalf("unexpected Vanguard re-import: res=%+v err=%v", reimp, err)
	}

	// 2. Single-section Vanguard Transactions using Principal Amount only (no Net Amount column).
	principalOnlyCSV := strings.Join([]string{
		"Account Number,Trade Date,Transaction Type,Symbol,Shares,Share Price,Transaction Description,Commission Fees,Investment Name,Principal Amount",
		"12345678,2026-03-20,Buy,VTI,2,$250.00,Buy VTI,$1.00,VANGUARD TOTAL STOCK MARKET ETF,-$500.00",
	}, "\n") + "\n"
	pPrev, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  imp.Revision,
		CSVPreset: "auto",
		Statement: principalOnlyCSV,
	})
	if err != nil || pPrev.CSVPreset != "vanguard" || len(pPrev.Rows) != 1 || pPrev.Rows[0].Amount.Cents() != -50100 {
		t.Fatalf("unexpected Principal Amount Vanguard preview: res=%+v err=%v", pPrev, err)
	}

	// 3. Standard 6-column undated Vanguard Holdings + Transactions surfaces explicit unsupported-row
	// diagnostics without fabricating acquisition dates while still parsing Transactions rows.
	undatedCombined := strings.Join([]string{
		"Account Number,Investment Name,Symbol,Shares,Share Price,Total Value",
		"12345678,VANGUARD TOTAL STOCK MARKET ETF,VTI,10,$250.00,$2,500.00",
		"12345678,VANGUARD FEDERAL MONEY MARKET FUND,VMFXX,1000,$1.00,$1,000.00",
		"",
		"Account Number,Trade Date,Transaction Type,Symbol,Shares,Share Price,Transaction Description,Commission Fees,Investment Name,Net Amount",
		"12345678,03/25/2026,Interest,,0.0,0.00,Cash Interest,$0.00,CORE CASH,$5.00",
	}, "\n") + "\n"
	// Quote $2,500.00 and $1,000.00 properly for RFC 4180 CSV.
	undatedCombined = strings.ReplaceAll(undatedCombined, "$2,500.00", `"$2,500.00"`)
	undatedCombined = strings.ReplaceAll(undatedCombined, "$1,000.00", `"$1,000.00"`)

	uPrev, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  imp.Revision,
		CSVPreset: "auto",
		Statement: undatedCombined,
	})
	if err != nil {
		t.Fatalf("undated Vanguard combined preview failed: %v", err)
	}
	if uPrev.CSVPreset != "vanguard" || uPrev.Ready || len(uPrev.Rows) != 3 {
		t.Fatalf("unexpected undated Vanguard combined preview: %+v", uPrev)
	}
	if uPrev.Rows[0].Status != "unsupported-row" || uPrev.Rows[0].Date != "" || !strings.Contains(uPrev.Rows[0].Reason, "Acquisition Date") {
		t.Fatalf("expected undated VTI holding row to be unsupported-row with empty date, got %+v", uPrev.Rows[0])
	}
	if uPrev.Rows[1].Status != "unsupported-row" || !strings.Contains(uPrev.Rows[1].Reason, "VMFXX") {
		t.Fatalf("expected VMFXX holding row to be unsupported-row, got %+v", uPrev.Rows[1])
	}
	if uPrev.Rows[2].Kind != "interest" || uPrev.Rows[2].Date != "2026-03-25" || uPrev.Rows[2].Amount.Cents() != 500 {
		t.Fatalf("expected transaction row to parse cleanly, got %+v", uPrev.Rows[2])
	}
}

func TestBrokerageCSVPresetsSchwabEndToEndAndTaxCharacter(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestBrokerageHousehold(t, "schwab-taxable", "2026-01-01", 1000000)

	prev, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:         acct.Account.ID,
		Revision:        acct.Revision,
		CSVPreset:       "auto",
		LotReliefPolicy: "fifo",
		Statement:       syntheticSchwabCSV,
	})
	if err != nil {
		t.Fatalf("PreviewBrokerageStatement(schwab): %v", err)
	}
	if prev.CSVPreset != "schwab" || len(prev.Rows) != 5 {
		t.Fatalf("expected schwab preset with 5 rows (skipping banner and Transactions Total), got %+v", prev)
	}
	// Verify "02/15/2026 as of 02/14/2026" parsed to 2026-02-15 and parenthesized buy amount parsed cleanly.
	if prev.Rows[2].Kind != "drip" || prev.Rows[2].Date != "2026-02-15" {
		t.Fatalf("unexpected Schwab drip row: %+v", prev.Rows[2])
	}
	if prev.Rows[4].Kind != "buy" || prev.Rows[4].Amount.Cents() != -132162 {
		t.Fatalf("unexpected Schwab buy row: %+v", prev.Rows[4])
	}

	ids := []string{"sch-sell-1", "sch-int-1", "sch-drip-1", "sch-div-1", "sch-buy-1"}
	refs := make(map[string]planning.CSVReferenceChoice, len(ids))
	for i, id := range ids {
		rev := prev.Rows[i].ReferenceReview
		refs[rev.RowToken] = planning.CSVReferenceChoice{Action: "new", FITID: id, CandidateVersion: rev.CandidateVersion}
	}

	imp, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:         acct.Account.ID,
		Revision:        acct.Revision,
		CSVPreset:       "auto",
		LotReliefPolicy: "fifo",
		Statement:       syntheticSchwabCSV,
		RowReferences:   refs,
	})
	if err != nil {
		t.Fatalf("ImportBrokerageStatement(schwab): %v", err)
	}
	if !imp.Ready || imp.CSVPreset != "schwab" || imp.AppliedCount != 5 || imp.Revision != "6" {
		t.Fatalf("unexpected Schwab import: %+v", imp)
	}
	got, _ := h.InvestmentAccount(ctx, acct.Account.ID)
	if cash := findCashCents(t, got); cash != 924940 {
		t.Fatalf("want cash 924940 cents, got %d", cash)
	}
	// Confirm "Qualified Dividend" persisted taxCharacter="qualified".
	vals, err := h.InvestmentValuations(ctx, acct.Account.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundQualified := false
	for _, v := range vals {
		if v.Dividend != nil && v.Dividend.Dividend.ID == "sch-div-1" && v.Dividend.Dividend.TaxCharacter == "qualified" {
			foundQualified = true
		}
	}
	if !foundQualified {
		t.Fatal("expected Schwab Qualified Dividend to persist taxCharacter=qualified")
	}

	// Re-import identical Schwab CSV without rowReferences -> 0 applied, 5 duplicates.
	reimp, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:         acct.Account.ID,
		Revision:        imp.Revision,
		CSVPreset:       "schwab",
		LotReliefPolicy: "fifo",
		Statement:       syntheticSchwabCSV,
	})
	if err != nil || !reimp.Ready || reimp.AppliedCount != 0 || reimp.DuplicateCount != 5 || reimp.Revision != "6" {
		t.Fatalf("unexpected Schwab re-import: res=%+v err=%v", reimp, err)
	}

	// Unexpected row after Schwab Transactions Total fails closed.
	afterTotal := syntheticSchwabCSV + `"03/11/2026","Bank Interest","","BANK INTEREST","","","",$1.00` + "\n"
	if _, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  imp.Revision,
		CSVPreset: "schwab",
		Statement: afterTotal,
	}); err == nil {
		t.Fatal("expected row after Schwab Transactions Total footer to fail closed")
	}
}

func TestBrokerageCSVPresetsSweepsAndUnsupportedActions(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestBrokerageHousehold(t, "ex-taxable", "2026-01-01", 1000000)

	// Fidelity: SPAXX** sweep, EFT transfer, and bond accrued interest -> all unsupported-row.
	fidExcl := strings.Join([]string{
		"Run Date,Action,Symbol,Description,Type,Quantity,Price ($),Commission ($),Fees ($),Accrued Interest ($),Amount ($)",
		"01/15/2026,YOU BOUGHT FIDELITY GOVERNMENT MONEY MARKET (SPAXX),SPAXX**,FIDELITY GOVERNMENT MONEY MARKET,Cash,100,$1.00,$0.00,$0.00,,-$100.00",
		"01/20/2026,ELECTRONIC FUNDS TRANSFER RECEIVED,,EFT DEPOSIT,Cash,,,,,,$500.00",
		"01/25/2026,YOU BOUGHT US TREASURY NOTE,UST26,US TREASURY,Cash,1,$990.00,$0.00,$0.00,$5.25,-$995.25",
	}, "\n") + "\n"
	fRes, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		CSVPreset: "fidelity",
		Statement: fidExcl,
	})
	if err != nil || fRes.Ready || len(fRes.Rows) != 3 {
		t.Fatalf("unexpected Fidelity exclusions preview: res=%+v err=%v", fRes, err)
	}
	for i, wantSub := range []string{"SPAXX", "unsupported Fidelity brokerage action", "accrued interest"} {
		if fRes.Rows[i].Status != "unsupported-row" || !strings.Contains(fRes.Rows[i].Reason, wantSub) {
			t.Fatalf("Fidelity row %d want unsupported-row containing %q, got %+v", i, wantSub, fRes.Rows[i])
		}
	}

	// Vanguard: VMFXX sweep and Capital gain (LT) -> unsupported-row.
	vanExcl := strings.Join([]string{
		"Account Number,Trade Date,Transaction Type,Symbol,Shares,Share Price,Transaction Description,Commission Fees,Investment Name,Net Amount",
		"12345678,2026-01-15,Sweep in,VMFXX,100,$1.00,Sweep to VMFXX,$0.00,VANGUARD FEDERAL MONEY MARKET FUND,-$100.00",
		"12345678,2026-01-20,Capital gain (LT),VTI,0.0,0.00,LT Cap Gain,$0.00,VANGUARD TOTAL STOCK MARKET ETF,$25.00",
	}, "\n") + "\n"
	vRes, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		CSVPreset: "vanguard",
		Statement: vanExcl,
	})
	if err != nil || vRes.Ready || len(vRes.Rows) != 2 {
		t.Fatalf("unexpected Vanguard exclusions preview: res=%+v err=%v", vRes, err)
	}
	for i, wantSub := range []string{"VMFXX", "unsupported Vanguard brokerage action"} {
		if vRes.Rows[i].Status != "unsupported-row" || !strings.Contains(vRes.Rows[i].Reason, wantSub) {
			t.Fatalf("Vanguard row %d want unsupported-row containing %q, got %+v", i, wantSub, vRes.Rows[i])
		}
	}

	// Schwab: SWVXX sweep, split cash-only Reinvest Dividend, MoneyLink Transfer -> unsupported-row.
	schExcl := strings.Join([]string{
		`"Date","Action","Symbol","Description","Quantity","Price","Fees & Comm","Amount"`,
		`"01/15/2026","Buy","SWVXX","SCHWAB VALUE ADVANTAGE MONEY FUND","100","$1.00","","-$100.00"`,
		`"02/15/2026","Reinvest Dividend","VTI","VANGUARD TOTAL STOCK MKT ETF","","","","$62.50"`,
		`"02/20/2026","MoneyLink Transfer","","ACH TRANSFER","","","","$500.00"`,
	}, "\n") + "\n"
	sRes, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		CSVPreset: "schwab",
		Statement: schExcl,
	})
	if err != nil || sRes.Ready || len(sRes.Rows) != 3 {
		t.Fatalf("unexpected Schwab exclusions preview: res=%+v err=%v", sRes, err)
	}
	for i, wantSub := range []string{"SWVXX", "double-count", "unsupported Schwab brokerage action"} {
		if sRes.Rows[i].Status != "unsupported-row" || !strings.Contains(sRes.Rows[i].Reason, wantSub) {
			t.Fatalf("Schwab row %d want unsupported-row containing %q, got %+v", i, wantSub, sRes.Rows[i])
		}
	}
}

func TestBrokerageCSVPresetsVanguardHoldingValuation(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestBrokerageHousehold(t, "taxable", "2026-01-01", 1000000)
	req := planning.BrokerageStatementRequest{
		Account: acct.Account.ID, Revision: acct.Revision, CSVPreset: "auto",
		Statement: "Account Number,Investment Name,Symbol,Shares,Share Price,Total Value,Acquisition Date,Cost Basis\n" +
			"123,Example ETF,VTI,10,,3000.00,2020-06-15,2100.07",
	}
	prev, err := h.PreviewBrokerageStatement(ctx, req)
	if err != nil || len(prev.Rows) != 1 || prev.Rows[0].ReferenceReview == nil {
		t.Fatalf("preview = %+v, err = %v", prev, err)
	}
	ref := prev.Rows[0].ReferenceReview
	req.RowReferences = map[string]planning.CSVReferenceChoice{
		ref.RowToken: {Action: "new", FITID: "opening", CandidateVersion: ref.CandidateVersion},
	}
	if _, err := h.ImportBrokerageStatement(ctx, req); err != nil {
		t.Fatal(err)
	}
	got, err := h.InvestmentAccount(ctx, acct.Account.ID)
	if err != nil || len(got.Account.Holdings) != 2 {
		t.Fatalf("account = %+v, err = %v", got, err)
	}
	lot := got.Account.Holdings[1]
	if lot.Value.Cents() != 300000 || lot.CostBasis == nil || lot.CostBasis.Cents() != 210007 {
		t.Fatalf("opening lot = %+v", lot)
	}
}

func TestBrokerageCSVPresetsVanguardSingleSourceAccount(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestBrokerageHousehold(t, "taxable", "2026-01-01", 1000000)
	req := planning.BrokerageStatementRequest{
		Account: acct.Account.ID, Revision: acct.Revision, CSVPreset: "auto",
		Statement: strings.Replace(syntheticVanguardCombinedCSV, "12345678,2026-01-10", "9876,2026-01-10", 1),
	}
	if _, err := h.PreviewBrokerageStatement(ctx, req); err == nil {
		t.Fatal("preview accepted different source accounts in Holdings and Transactions")
	} else {
		assertInvalidPointer(t, err, "/statement")
	}
	if _, err := h.ImportBrokerageStatement(ctx, req); err == nil {
		t.Fatal("import accepted a mixed-account statement")
	}
	got, err := h.InvestmentAccount(ctx, acct.Account.ID)
	if err != nil || got.Revision != acct.Revision {
		t.Fatalf("mixed-account import: revision = %s, err = %v", got.Revision, err)
	}
}

func TestBrokerageCSVPresetsSplitDividend(t *testing.T) {
	for _, tc := range []struct{ preset, header, dividend, drip string }{
		{"fidelity",
			"Run Date,Action,Symbol,Description,Type,Quantity,Price ($),Commission ($),Fees ($),Accrued Interest ($),Amount ($)",
			"02/15/2026,DIVIDEND RECEIVED,VTI,Example ETF,Cash,,,,,,62.50",
			"02/15/2026,REINVESTMENT,VTI,Example ETF,Cash,0.25,250.00,0,0,,-62.50"},
		{"vanguard",
			"Account Number,Trade Date,Transaction Type,Symbol,Shares,Share Price,Transaction Description,Commission Fees,Investment Name,Net Amount",
			"123,2026-02-15,Dividend,VTI,,,Dividend,0,Example ETF,62.50",
			"123,2026-02-15,Reinvestment,VTI,0.25,250.00,Reinvestment,0,Example ETF,-62.50"},
	} {
		t.Run(tc.preset, func(t *testing.T) {
			ctx := t.Context()
			h, acct := newTestBrokerageHousehold(t, "taxable", "2026-01-01", 1000000)
			req := planning.BrokerageStatementRequest{
				Account: acct.Account.ID, Revision: acct.Revision, CSVPreset: tc.preset,
				Statement: strings.Join([]string{tc.header, tc.drip, tc.dividend}, "\n"),
			}
			prev, err := h.PreviewBrokerageStatement(ctx, req)
			if err != nil || prev.Ready || len(prev.Rows) != 2 {
				t.Fatalf("split dividend preview = %+v, err = %v", prev, err)
			}
			for _, row := range prev.Rows {
				if row.Status != "unsupported-row" || !strings.Contains(row.Reason, "twice") {
					t.Fatalf("split dividend diagnostic = %+v", row)
				}
			}

			// Two separate exports can contain the two legs of the same distribution.
			req.Statement = tc.header + "\n" + tc.drip
			prev, err = h.PreviewBrokerageStatement(ctx, req)
			if err != nil || len(prev.Rows) != 1 || prev.Rows[0].ReferenceReview == nil {
				t.Fatalf("single DRIP preview = %+v, err = %v", prev, err)
			}
			ref := prev.Rows[0].ReferenceReview
			req.RowReferences = map[string]planning.CSVReferenceChoice{
				ref.RowToken: {Action: "new", FITID: "drip", CandidateVersion: ref.CandidateVersion},
			}
			imp, err := h.ImportBrokerageStatement(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			req.Statement = tc.header + "\n" + tc.dividend
			req.Revision = imp.Revision
			req.RowReferences = nil
			prev, err = h.PreviewBrokerageStatement(ctx, req)
			if err != nil || prev.Ready || len(prev.Rows) != 1 || prev.Rows[0].Status != "unsupported-row" {
				t.Fatalf("cash leg of saved DRIP = %+v, err = %v", prev, err)
			}
		})
	}
}

func TestBrokerageCSVPresetsVanguardOverlappingAcquisition(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestBrokerageHousehold(t, "taxable", "2026-01-01", 1000000)
	const holding = "Account Number,Investment Name,Symbol,Shares,Share Price,Total Value,Acquisition Date,Cost Basis\n123,Example ETF,VTI,10,200,2000,2026-01-10,2000"
	const purchases = "Account Number,Trade Date,Transaction Type,Symbol,Shares,Share Price,Transaction Description,Commission Fees,Investment Name,Net Amount\n123,2026-01-10,Buy,VTI,10,200,Buy,0,Example ETF,-2000"
	req := planning.BrokerageStatementRequest{
		Account: acct.Account.ID, Revision: acct.Revision, CSVPreset: "auto",
		Statement: holding + "\n\n" + purchases,
	}
	prev, err := h.PreviewBrokerageStatement(ctx, req)
	if err != nil || prev.Ready || len(prev.Rows) != 2 {
		t.Fatalf("preview = %+v, err = %v", prev, err)
	}
	for _, row := range prev.Rows {
		if row.Status != "unsupported-row" || !strings.Contains(row.Reason, "acquisition date") {
			t.Fatalf("expected overlapping lot diagnostic, got %+v", row)
		}
	}
	if _, err := h.ImportBrokerageStatement(ctx, req); err == nil {
		t.Fatal("accepted the same acquisition from both sections")
	}
}
