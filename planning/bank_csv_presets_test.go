package planning

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
)

func TestBankCSVPresetsMetadataAndDetection(t *testing.T) {
	presets := BankCSVPresets()
	wantOrder := []string{"amex-card", "capital-one-card", "chase-card", "chase-checking"}
	if len(presets) != len(wantOrder) {
		t.Fatalf("got %d presets, want %d", len(presets), len(wantOrder))
	}
	for i, want := range wantOrder {
		if presets[i].Name != want {
			t.Fatalf("preset[%d].Name = %q, want %q", i, presets[i].Name, want)
		}
		if presets[i].Institution == "" || presets[i].AccountType == "" || presets[i].DateFormat == "" {
			t.Fatalf("preset[%d] missing metadata: %+v", i, presets[i])
		}
		if len(presets[i].RequiredHeaders) == 0 || len(presets[i].AutoDetectSignatures) == 0 {
			t.Fatalf("preset[%d] missing headers/signatures: %+v", i, presets[i])
		}
	}
	if !presets[0].InvertAmountSign || presets[0].NativeReferenceColumn != "Reference" || presets[0].SupportsRunningBalance {
		t.Fatalf("unexpected amex-card info: %+v", presets[0])
	}
	if !presets[3].SupportsRunningBalance || presets[3].InvertAmountSign {
		t.Fatalf("unexpected chase-checking info: %+v", presets[3])
	}
	// Mutating the returned slice must not mutate subsequent calls.
	presets[0].Name = "mutated"
	presets[0].RequiredHeaders[0] = "mutated"
	presets[0].AutoDetectSignatures[0][0] = "mutated"
	again := BankCSVPresets()
	if again[0].Name != "amex-card" || again[0].RequiredHeaders[0] == "mutated" || again[0].AutoDetectSignatures[0][0] == "mutated" {
		t.Fatalf("BankCSVPresets returned shared mutable slices: %+v", again[0])
	}

	for _, tc := range []struct {
		name      string
		statement string
		want      string
	}{
		{
			name:      "chase-checking with BOM, spaces, trailing empty header",
			statement: "\uFEFF Details , Posting Date , Description , Amount , Type , Balance , Check or Slip # ,\r\nDEBIT,01/20/2026,AMEX,-$80.00,ACH_DEBIT,$920.05,,\r\n",
			want:      "chase-checking",
		},
		{
			name:      "chase-card reordered columns",
			statement: "Amount,Type,Category,Description,Post Date,Transaction Date,Memo\n-$10.00,Sale,Travel,Air,01/05/2026,01/04/2026,\n",
			want:      "chase-card",
		},
		{
			name:      "amex-card 5-column",
			statement: "Date,Description,Card Member,Account #,Amount\n01/05/2026,Corner Market,JANE DOE,-10001,$120.07\n",
			want:      "amex-card",
		},
		{
			name:      "amex-card extended",
			statement: "Date,Description,Amount,Extended Details,Appears On Your Statement As,Reference,Category\n01/05/2026,Corner Market,$120.07,GROCERY,CORNER MARKET,'320260050000000001',Merchandise\n",
			want:      "amex-card",
		},
		{
			name:      "capital-one-card",
			statement: "Transaction Date,Posted Date,Card No.,Description,Category,Debit,Credit\n2026-01-12,2026-01-12,1234,City Coffee,Dining,5.75,\n",
			want:      "capital-one-card",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DetectBankCSVPreset(tc.statement)
			if err != nil || got != tc.want {
				t.Fatalf("DetectBankCSVPreset() = (%q, %v), want (%q, nil)", got, err, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		name      string
		statement string
	}{
		{name: "bare 3-col amex fails closed", statement: "Date,Description,Amount\n01/05/2026,Corner Market,$120.07\n"},
		{name: "unknown headers", statement: "Day,Vendor,Total\n2026-01-05,Shop,10.00\n"},
		{name: "ambiguous multi-preset headers", statement: "Details,Posting Date,Description,Amount,Type,Balance,Transaction Date,Post Date,Category\n"},
		{name: "interior empty header", statement: "Details,,Posting Date,Description,Amount,Type,Balance\n"},
		{name: "duplicate header", statement: "Details,Details,Posting Date,Description,Amount,Type,Balance\n"},
		{name: "empty statement", statement: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DetectBankCSVPreset(tc.statement)
			if err == nil || !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("DetectBankCSVPreset() = (%q, %v), want ErrInvalidInput", got, err)
			}
		})
	}
}

// Case F1 — Amex Positive-Charge Inversion + Chase Checking Paired Card Payment & Running Balance.
func TestBankCSVPresetCaseF1AmexAndChaseChecking(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	if _, err := h.SetOpeningCash(ctx, "2026-01-01", USDFromCents(100005), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.MoveCategoryFunds(ctx, CategoryMove{
		ID:     "fund-groceries",
		Date:   "2026-01-01",
		To:     "groceries",
		Amount: USDFromCents(25000),
	}); err != nil {
		t.Fatal(err)
	}

	amexCSV := strings.Join([]string{
		"Date,Description,Card Member,Account #,Amount,Extended Details,Appears On Your Statement As,Reference,Category",
		"01/05/2026,Corner Market,JANE DOE,-10001,$120.07,GROCERY,CORNER MARKET,'320260050000000001',Merchandise",
		"01/08/2026,Corner Market,JANE DOE,-10001,-$20.03,GROCERY REFUND,CORNER MARKET,'320260080000000002',Merchandise",
		"01/20/2026,AUTOPAY PAYMENT,JANE DOE,-10001,($80.00),AUTOPAY,AUTOPAY PAYMENT,'320260200000000003',Payment",
		"",
	}, "\n")

	amexReq := BankStatementRequest{
		BankID:      "amex",
		AccountID:   "amex-1001",
		Destination: "amex",
		CSVPreset:   "auto",
		Statement:   amexCSV,
		Allocations: map[string][]PostingAllocation{
			"320260050000000001": {{Category: "groceries", Amount: USDFromCents(12007)}},
			"320260080000000002": {{Category: "groceries", Amount: USDFromCents(2003)}},
		},
		Transfers: map[string]BankTransferSelection{
			"320260200000000003": {ID: "pay-jan", Counterparty: "checking", CardPayment: true},
		},
	}

	amexPreview, err := h.PreviewBankStatement(ctx, amexReq)
	if err != nil {
		t.Fatalf("amex preview failed: %v", err)
	}
	if amexPreview.CSVPreset != "amex-card" || !amexPreview.Ready || len(amexPreview.Rows) != 3 {
		t.Fatalf("unexpected amex preview: %+v", amexPreview)
	}
	if amexPreview.Rows[0].FITID != "320260050000000001" || amexPreview.Rows[0].Amount.Cents() != -12007 {
		t.Fatalf("unexpected amex row 0: %+v", amexPreview.Rows[0])
	}
	if amexPreview.Rows[1].FITID != "320260080000000002" || amexPreview.Rows[1].Amount.Cents() != 2003 {
		t.Fatalf("unexpected amex row 1: %+v", amexPreview.Rows[1])
	}
	if amexPreview.Rows[2].FITID != "320260200000000003" || amexPreview.Rows[2].Amount.Cents() != 8000 {
		t.Fatalf("unexpected amex row 2: %+v", amexPreview.Rows[2])
	}

	amexImported, err := h.ImportBankStatement(ctx, amexReq)
	if err != nil || amexImported.CSVPreset != "amex-card" || !amexImported.Ready {
		t.Fatalf("amex import failed: %+v %v", amexImported, err)
	}

	// Chase Checking with trailing comma on data row and running balance verification.
	opening := USDFromCents(100005)
	chaseCSV := strings.Join([]string{
		"Details,Posting Date,Description,Amount,Type,Balance,Check or Slip #",
		"DEBIT,01/20/2026,AMEX EPAYMENT,-$80.00,ACH_DEBIT,$920.05,,",
		"   ",
	}, "\n")
	chaseReq := BankStatementRequest{
		BankID:                   "chase",
		AccountID:                "chk-2002",
		Destination:              "checking",
		CSVPreset:                "auto",
		CSVRunningBalanceOpening: &opening,
		Statement:                chaseCSV,
	}
	chasePreview, err := h.PreviewBankStatement(ctx, chaseReq)
	if err != nil {
		t.Fatalf("chase preview failed: %v", err)
	}
	if chasePreview.CSVPreset != "chase-checking" || chasePreview.Ready || len(chasePreview.Rows) != 1 {
		t.Fatalf("unexpected chase preview: %+v", chasePreview)
	}
	rev := chasePreview.Rows[0].ReferenceReview
	if chasePreview.Rows[0].Status != "needs-reference" || rev == nil || chasePreview.Rows[0].CSVLine != 2 {
		t.Fatalf("expected needs-reference review on line 2: %+v", chasePreview.Rows[0])
	}

	chaseReq.CSVReferences = map[string]CSVReferenceChoice{
		rev.RowToken: {Action: "new", FITID: "chk-pay-jan", CandidateVersion: rev.CandidateVersion},
	}
	chaseReq.Transfers = map[string]BankTransferSelection{
		"chk-pay-jan": {ID: "pay-jan", Counterparty: "amex", CardPayment: true},
	}
	chaseImported, err := h.ImportBankStatement(ctx, chaseReq)
	if err != nil || chaseImported.CSVPreset != "chase-checking" || !chaseImported.Ready || chaseImported.Rows[0].Status != "transfer-paired" {
		t.Fatalf("chase import failed: %+v %v", chaseImported, err)
	}

	// Verify exact financial results for Case F1.
	spending, err := h.CategorySpending(ctx, CategorySpendingRequest{Month: "2026-01"})
	if err != nil {
		t.Fatal(err)
	}
	if len(spending.Categories) != 1 || spending.Categories[0].Category != "groceries" ||
		spending.Categories[0].Purchases.Cents() != 12007 ||
		spending.Categories[0].Refunds.Cents() != 2003 ||
		spending.Categories[0].Net.Cents() != 10004 {
		t.Fatalf("unexpected groceries spending: %+v", spending.Categories)
	}

	month, err := h.MonthlyBudget(ctx, "2026-01")
	if err != nil {
		t.Fatal(err)
	}
	closing, known := month.Closing.Value()
	if !known || closing.Cents() != 92005 {
		t.Fatalf("checking closing = (%v, %v), want 92005 cents", closing, known)
	}

	amexClose := USDFromCents(-2004)
	amexZero := USDFromCents(0)
	amexRec, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "amex",
		Date:        "2026-01-31",
		Opening:     &DatedCash{Date: "2026-01-01", Amount: amexZero},
		BankClose:   &amexClose,
	})
	if err != nil {
		t.Fatal(err)
	}
	amexCalc, amexKnown := amexRec.Calculated.Value()
	if amexRec.Status != "reconciled" || !amexKnown || amexCalc.Cents() != -2004 {
		t.Fatalf("unexpected amex reconciliation: %+v", amexRec)
	}

	envelopes, err := h.CategoryEnvelopes(ctx, EnvelopeRequest{Date: "2026-01-31"})
	if err != nil {
		t.Fatal(err)
	}
	if envelopes.Cash.Cents() != 92005 || envelopes.CardPaymentReserve.Cents() != 2004 || envelopes.Unassigned.Cents() != 75005 {
		t.Fatalf("unexpected envelopes summary: %+v", envelopes)
	}
	if len(envelopes.Categories) != 1 || envelopes.Categories[0].Category != "groceries" || envelopes.Categories[0].Balance.Cents() != 14996 {
		t.Fatalf("unexpected groceries envelope: %+v", envelopes.Categories)
	}
	netAssets := envelopes.Cash.Cents() + amexCalc.Cents()
	if netAssets != 90001 {
		t.Fatalf("net assets = %d cents, want 90001", netAssets)
	}

	// Adjacent falsifying check: without sign inversion on Amex positive charge,
	// $120.07 parses as +12007 cents (CREDIT), causing a card-credit classification conflict.
	hNoInvert, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer hNoInvert.Close()
	noInvertRes, err := hNoInvert.PreviewBankStatement(ctx, BankStatementRequest{
		BankID:      "amex",
		AccountID:   "amex-1001",
		Destination: "amex",
		Statement:   "Date,Description,Amount,Reference\n01/05/2026,Corner Market,$120.07,R1\n",
		CSVMapping: &BankCSVMapping{
			AccountType:      "credit-card",
			Currency:         "USD",
			DateFormat:       "MM/DD/YYYY",
			DateColumn:       "Date",
			PayeeColumn:      "Description",
			AmountColumn:     "Amount",
			ReferenceColumn:  "Reference",
			AmountFormat:     "currency",
			InvertAmountSign: false,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if noInvertRes.Ready || noInvertRes.Rows[0].Amount.Cents() != 12007 || noInvertRes.Rows[0].Status != "conflict" {
		t.Fatalf("expected uninverted positive Amex charge to be +12007 conflict, got %+v", noInvertRes)
	}
}

// Case F2 — Cross-Issuer Sign & Formatting Parity (chase-card vs capital-one-card vs amex-card)
// plus manual csvMapping with amountFormat: "currency" + invertAmountSign: true.
func TestBankCSVPresetCaseF2CrossIssuerParity(t *testing.T) {
	ctx := t.Context()
	cases := []struct {
		name      string
		preset    string
		wantPres  string
		mapping   *BankCSVMapping
		statement string
	}{
		{
			name:      "chase-card auto",
			preset:    "auto",
			wantPres:  "chase-card",
			statement: "Transaction Date,Post Date,Description,Category,Type,Amount,Memo\n01/09/2026,01/10/2026,Airline Co,Travel,Sale,\"-$1,234.56\",\n01/11/2026,01/12/2026,Airline Co,Travel,Return,$50.25,\n",
		},
		{
			name:      "chase-card explicit",
			preset:    "chase-card",
			wantPres:  "chase-card",
			statement: "Transaction Date,Post Date,Description,Category,Type,Amount\n01/09/2026,01/10/2026,Airline Co,Travel,Sale,\"-$1,234.56\"\n01/11/2026,01/12/2026,Airline Co,Travel,Return,$50.25\n",
		},
		{
			name:      "capital-one-card auto",
			preset:    "auto",
			wantPres:  "capital-one-card",
			statement: "Transaction Date,Posted Date,Card No.,Description,Category,Debit,Credit\n2026-01-09,2026-01-10,4242,Airline Co,Travel,\"1,234.56\",\n2026-01-11,2026-01-12,4242,Airline Co,Travel,,50.25\n",
		},
		{
			name:      "amex-card auto",
			preset:    "auto",
			wantPres:  "amex-card",
			statement: "Date,Description,Card Member,Account #,Amount\n01/10/2026,Airline Co,JANE DOE,-10001,\"$1,234.56\"\n01/12/2026,Airline Co,JANE DOE,-10001,-$50.25\n",
		},
		{
			name:     "manual currency+invert",
			wantPres: "",
			mapping: &BankCSVMapping{
				AccountType:      "credit-card",
				Currency:         "USD",
				DateFormat:       "MM/DD/YYYY",
				DateColumn:       "Date",
				PayeeColumn:      "Description",
				AmountColumn:     "Amount",
				ReferencePolicy:  "review_missing",
				AmountFormat:     "currency",
				InvertAmountSign: true,
			},
			statement: "Date,Description,Amount\n01/10/2026,Airline Co,\"$1,234.56\"\n01/12/2026,Airline Co,-$50.25\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, err := WithStore(memory.New())
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			req := BankStatementRequest{
				BankID:      "issuer",
				AccountID:   "card-1",
				Destination: "travel-card",
				CSVPreset:   tc.preset,
				CSVMapping:  tc.mapping,
				Statement:   tc.statement,
			}
			prev, err := h.PreviewBankStatement(ctx, req)
			if err != nil {
				t.Fatalf("preview failed: %v", err)
			}
			if prev.CSVPreset != tc.wantPres {
				t.Fatalf("CSVPreset = %q, want %q", prev.CSVPreset, tc.wantPres)
			}
			if len(prev.Rows) != 2 || prev.Rows[0].Amount.Cents() != -123456 || prev.Rows[1].Amount.Cents() != 5025 {
				t.Fatalf("unexpected row amounts: %+v", prev.Rows)
			}
			req.CSVReferences = map[string]CSVReferenceChoice{
				prev.Rows[0].ReferenceReview.RowToken: {Action: "new", FITID: "t1", CandidateVersion: prev.Rows[0].ReferenceReview.CandidateVersion},
				prev.Rows[1].ReferenceReview.RowToken: {Action: "new", FITID: "t2", CandidateVersion: prev.Rows[1].ReferenceReview.CandidateVersion},
			}
			req.Allocations = map[string][]PostingAllocation{
				"t1": {{Category: "travel", Amount: USDFromCents(123456)}},
				"t2": {{Category: "travel", Amount: USDFromCents(5025)}},
			}
			imp, err := h.ImportBankStatement(ctx, req)
			if err != nil || !imp.Ready {
				t.Fatalf("import failed: %+v %v", imp, err)
			}

			spending, err := h.CategorySpending(ctx, CategorySpendingRequest{Month: "2026-01"})
			if err != nil {
				t.Fatal(err)
			}
			if spending.Net.Cents() != 118431 {
				t.Fatalf("net travel spending = %d cents, want 118431", spending.Net.Cents())
			}
			closeBal := USDFromCents(-118431)
			zero := USDFromCents(0)
			rec, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
				Destination: "travel-card",
				Date:        "2026-01-31",
				Opening:     &DatedCash{Date: "2026-01-01", Amount: zero},
				BankClose:   &closeBal,
			})
			if err != nil {
				t.Fatal(err)
			}
			calc, known := rec.Calculated.Value()
			if rec.Status != "reconciled" || !known || calc.Cents() != -118431 {
				t.Fatalf("card liability = %+v", rec)
			}
		})
	}
}

// Case F3 — Same-Day Duplicate Purchases & Idempotent Re-Import (Capital One + Amex Extended).
func TestBankCSVPresetCaseF3DuplicatesAndReimport(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	capOneCSV := strings.Join([]string{
		"Transaction Date,Posted Date,Card No.,Description,Category,Debit,Credit",
		"2026-01-12,2026-01-12,1234,City Coffee,Dining,5.75,",
		"2026-01-12,2026-01-12,1234,City Coffee,Dining,5.75,",
	}, "\n") + "\n"

	// Preview with "auto", then import with explicit "capital-one-card": rowTokens must match!
	autoPreview, err := h.PreviewBankStatement(ctx, BankStatementRequest{
		BankID:      "capone",
		AccountID:   "1234",
		Destination: "capone",
		CSVPreset:   "auto",
		Statement:   capOneCSV,
	})
	if err != nil {
		t.Fatal(err)
	}
	if autoPreview.CSVPreset != "capital-one-card" || autoPreview.Ready || len(autoPreview.Rows) != 2 {
		t.Fatalf("unexpected auto preview: %+v", autoPreview)
	}
	tok1 := autoPreview.Rows[0].ReferenceReview.RowToken
	tok2 := autoPreview.Rows[1].ReferenceReview.RowToken
	if tok1 == tok2 || autoPreview.Rows[0].CSVLine != 2 || autoPreview.Rows[1].CSVLine != 3 {
		t.Fatalf("expected distinct rowTokens on lines 2 & 3: %+v", autoPreview.Rows)
	}

	explicitImport, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "capone",
		AccountID:   "1234",
		Destination: "capone",
		CSVPreset:   "capital-one-card",
		Statement:   capOneCSV,
		CSVReferences: map[string]CSVReferenceChoice{
			tok1: {Action: "new", FITID: "coffee-1", CandidateVersion: autoPreview.Rows[0].ReferenceReview.CandidateVersion},
			tok2: {Action: "new", FITID: "coffee-2", CandidateVersion: autoPreview.Rows[1].ReferenceReview.CandidateVersion},
		},
		Allocations: map[string][]PostingAllocation{
			"coffee-1": {{Category: "dining", Amount: USDFromCents(575)}},
			"coffee-2": {{Category: "dining", Amount: USDFromCents(575)}},
		},
	})
	if err != nil || !explicitImport.Ready || explicitImport.Rows[0].Status != "new" || explicitImport.Rows[1].Status != "new" {
		t.Fatalf("explicit import failed: %+v %v", explicitImport, err)
	}

	// Re-importing under both "auto" and "capital-one-card" yields zero new postings.
	for _, preset := range []string{"auto", "capital-one-card"} {
		reimp, err := h.ImportBankStatement(ctx, BankStatementRequest{
			BankID:      "capone",
			AccountID:   "1234",
			Destination: "capone",
			CSVPreset:   preset,
			Statement:   capOneCSV,
		})
		if err != nil || !reimp.Ready || reimp.Rows[0].Status != "duplicate" || reimp.Rows[1].Status != "duplicate" {
			t.Fatalf("re-import (%s) failed: %+v %v", preset, reimp, err)
		}
	}
	spending, err := h.CategorySpending(ctx, CategorySpendingRequest{Month: "2026-01"})
	if err != nil || spending.Net.Cents() != 1150 {
		t.Fatalf("coffee net spending = %+v, err %v, want 1150", spending, err)
	}

	// Overlapping Amex Extended export with native Reference + blank Reference fallback.
	amex1 := strings.Join([]string{
		"Date,Description,Card Member,Account #,Amount,Extended Details,Appears On Your Statement As,Reference,Category",
		"01/05/2026,Corner Market,JANE DOE,-10001,$120.07,GROCERY,CORNER MARKET,'320260050000000001',Merchandise",
	}, "\n") + "\n"
	res1, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "amex",
		AccountID:   "amex-1001",
		Destination: "amex",
		CSVPreset:   "auto",
		Statement:   amex1,
	})
	if err != nil || !res1.Ready || res1.Rows[0].FITID != "320260050000000001" || res1.Rows[0].Status != "new" {
		t.Fatalf("amex1 import failed: %+v %v", res1, err)
	}

	amex2 := strings.Join([]string{
		"Date,Description,Card Member,Account #,Amount,Extended Details,Appears On Your Statement As,Reference,Category",
		"01/05/2026,Corner Market,JANE DOE,-10001,$120.07,GROCERY,CORNER MARKET,'320260050000000001',Merchandise",
		"01/06/2026,Book Shop,JANE DOE,-10001,$15.09,BOOKS,BOOK SHOP,'320260060000000002',Merchandise",
	}, "\n") + "\n"
	res2, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "amex",
		AccountID:   "amex-1001",
		Destination: "amex",
		CSVPreset:   "auto",
		Statement:   amex2,
	})
	if err != nil || !res2.Ready || res2.Rows[0].Status != "duplicate" || res2.Rows[1].Status != "new" || res2.Rows[1].Amount.Cents() != -1509 {
		t.Fatalf("amex2 overlapping import failed: %+v %v", res2, err)
	}

	// Amex Extended row with blank Reference falls back to review_missing.
	amexBlankRef := strings.Join([]string{
		"Date,Description,Card Member,Account #,Amount,Extended Details,Appears On Your Statement As,Reference,Category",
		"01/07/2026,Cafe,JANE DOE,-10001,$4.50,CAFE,CAFE,,Dining",
	}, "\n") + "\n"
	resBlank, err := h.PreviewBankStatement(ctx, BankStatementRequest{
		BankID:      "amex",
		AccountID:   "amex-1001",
		Destination: "amex",
		CSVPreset:   "auto",
		Statement:   amexBlankRef,
	})
	if err != nil || resBlank.Ready || resBlank.Rows[0].Status != "needs-reference" || resBlank.Rows[0].ReferenceReview == nil {
		t.Fatalf("expected blank Amex Reference to fall back to review_missing, got %+v %v", resBlank, err)
	}
}

// Case F4, AC4, AC5 — Fail-Closed Validation, Pointers, Currency Grammar, Edge Cases & DoS Bounds.
func TestBankCSVPresetCaseF4ValidationAndPointers(t *testing.T) {
	ctx := t.Context()
	open := USDFromCents(100000)

	// Bare 3-column Date,Description,Amount: fails closed under "auto", succeeds under explicit "amex-card".
	bare3 := "Date,Description,Amount\n01/05/2026,Corner Market,$120.07\n"
	_, err := (BankStatementRequest{
		BankID:      "amex",
		AccountID:   "1001",
		Destination: "amex",
		CSVPreset:   "auto",
		Statement:   bare3,
	}).parse()
	if ptr, ok := InputPointer(err); !errors.Is(err, ErrInvalidInput) || !ok || ptr != "/csvPreset" {
		t.Fatalf("bare 3-col auto: err=%v, ptr=(%q,%v), want ErrInvalidInput at /csvPreset", err, ptr, ok)
	}

	parsedAmex3, err := (BankStatementRequest{
		BankID:      "amex",
		AccountID:   "1001",
		Destination: "amex",
		CSVPreset:   "amex-card",
		Statement:   bare3,
	}).parse()
	if err != nil || !parsedAmex3.creditCard || parsedAmex3.csvPreset != "amex-card" || parsedAmex3.rows[0].amount.Cents() != -12007 {
		t.Fatalf("explicit amex-card on bare 3-col failed: %+v %v", parsedAmex3, err)
	}

	pointerCases := []struct {
		name    string
		req     BankStatementRequest
		wantPtr string
		match   string
	}{
		{
			name: "csvPreset and csvMapping both supplied",
			req: BankStatementRequest{
				BankID:      "b",
				AccountID:   "a",
				Destination: "d",
				CSVPreset:   "amex-card",
				CSVMapping:  &BankCSVMapping{Currency: "USD", DateFormat: "YYYY-MM-DD", DateColumn: "Date", PayeeColumn: "Payee", AmountColumn: "Amount", ReferencePolicy: "review_missing"},
				Statement:   bare3,
			},
			wantPtr: "/csvPreset",
			match:   "either csvPreset or csvMapping, not both",
		},
		{
			name: "unknown csvPreset",
			req: BankStatementRequest{
				BankID:      "b",
				AccountID:   "a",
				Destination: "d",
				CSVPreset:   "discover-card",
				Statement:   bare3,
			},
			wantPtr: "/csvPreset",
			match:   "chase-checking",
		},
		{
			name: "csvRunningBalanceOpening without csvPreset",
			req: BankStatementRequest{
				BankID:                   "b",
				AccountID:                "a",
				Destination:              "d",
				CSVRunningBalanceOpening: &open,
				Statement:                bare3,
			},
			wantPtr: "/csvRunningBalanceOpening",
			match:   "csvPreset",
		},
		{
			name: "csvRunningBalanceOpening with credit-card preset",
			req: BankStatementRequest{
				BankID:                   "b",
				AccountID:                "a",
				Destination:              "d",
				CSVPreset:                "amex-card",
				CSVRunningBalanceOpening: &open,
				Statement:                bare3,
			},
			wantPtr: "/csvRunningBalanceOpening",
			match:   "amex-card",
		},
		{
			name: "invalid csvMapping.amountFormat",
			req: BankStatementRequest{
				BankID:      "b",
				AccountID:   "a",
				Destination: "d",
				CSVMapping: &BankCSVMapping{
					Currency:        "USD",
					DateFormat:      "YYYY-MM-DD",
					DateColumn:      "Date",
					PayeeColumn:     "Payee",
					AmountColumn:    "Amount",
					ReferencePolicy: "review_missing",
					AmountFormat:    "euro",
				},
				Statement: "Date,Payee,Amount\n2026-01-05,Shop,10.00\n",
			},
			wantPtr: "/csvMapping/amountFormat",
			match:   "amountFormat",
		},
		{
			name: "invertAmountSign with split debit/credit",
			req: BankStatementRequest{
				BankID:      "b",
				AccountID:   "a",
				Destination: "d",
				CSVMapping: &BankCSVMapping{
					Currency:         "USD",
					DateFormat:       "YYYY-MM-DD",
					DateColumn:       "Date",
					PayeeColumn:      "Payee",
					DebitColumn:      "Debit",
					CreditColumn:     "Credit",
					ReferencePolicy:  "review_missing",
					InvertAmountSign: true,
				},
				Statement: "Date,Payee,Debit,Credit\n2026-01-05,Shop,10.00,\n",
			},
			wantPtr: "/csvMapping/invertAmountSign",
			match:   "invertAmountSign",
		},
	}

	for _, tc := range pointerCases {
		t.Run(tc.name, func(t *testing.T) {
			h, err := WithStore(memory.New())
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			_, err = h.PreviewBankStatement(ctx, tc.req)
			ptr, ok := InputPointer(err)
			if !errors.Is(err, ErrInvalidInput) || !ok || ptr != tc.wantPtr || !strings.Contains(err.Error(), tc.match) {
				t.Fatalf("got err=%v ptr=(%q,%v), want ErrInvalidInput ptr=%q containing %q", err, ptr, ok, tc.wantPtr, tc.match)
			}
		})
	}

	// Account-type conflict guard: importing amex-card into an existing deposit destination fails with zero state change.
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", USDFromCents(50000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "shared-bank",
		AccountID:   "acc-1",
		Destination: "checking",
		CSVMapping: &BankCSVMapping{
			AccountType:     "deposit",
			Currency:        "USD",
			DateFormat:      "YYYY-MM-DD",
			DateColumn:      "Date",
			PayeeColumn:     "Payee",
			AmountColumn:    "Amount",
			ReferenceColumn: "Ref",
		},
		Statement: "Date,Payee,Amount,Ref\n2026-01-05,Deposit,100.00,D1\n",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "shared-bank",
		AccountID:   "acc-1",
		Destination: "checking",
		CSVPreset:   "amex-card",
		Statement:   "Date,Description,Amount,Reference\n01/06/2026,Shop,$25.00,'R2'\n",
	}); err == nil || !strings.Contains(err.Error(), "account type conflicts") {
		t.Fatalf("expected account type conflict, got %v", err)
	}
	month, err := h.MonthlyBudget(ctx, "2026-01")
	if err != nil {
		t.Fatal(err)
	}
	if closing, ok := month.Closing.Value(); !ok || closing.Cents() != 60000 {
		t.Fatalf("state changed after account type conflict: %v (%v)", closing, ok)
	}
}

func TestParseCurrencyCSVAmountGrammar(t *testing.T) {
	valid := []struct {
		raw    string
		signed bool
		want   int64
	}{
		{"$1,234.56", true, 123456},
		{"-$1,234.56", true, -123456},
		{"$-1,234.56", true, -123456},
		{"($1,234.56)", true, -123456},
		{"(1234.56)", true, -123456},
		{"+$50.00", true, 5000},
		{"$+50.00", true, 5000},
		{"  $12.34  ", true, 1234},
		{"$0", true, 0},
		{"$0.00", true, 0},
		{"0.5", true, 50},
		{"$100,000,000.00", true, 10000000000},
		{"-$100,000,000.00", true, -10000000000},
		{"", false, 0},
		{"   ", false, 0},
		{"1,234.56", false, 123456},
		{"$50.25", false, 5025},
		{"+$50.25", false, 5025},
	}
	for _, tc := range valid {
		got, err := parseCurrencyCSVAmount(tc.raw, tc.signed)
		if err != nil || got.Cents() != tc.want {
			t.Errorf("parseCurrencyCSVAmount(%q, %t) = (%d, %v), want (%d, nil)", tc.raw, tc.signed, got.Cents(), err, tc.want)
		}
	}

	invalid := []struct {
		raw    string
		signed bool
	}{
		{"10,07", true},
		{"$10,07", true},
		{"1,23.45", true},
		{"0,100.00", true},
		{"1,,000.00", true},
		{",100.00", true},
		{"100,.00", true},
		{"$10.075", true},
		{".50", true},
		{"10.", true},
		{"($10.00)", false},
		{"(10.00)", false},
		{"-$10.00", false},
		{"(-$10.00)", true},
		{"-(10.00)", true},
		{"(+10.00)", true},
		{"($-10.00)", true},
		{"$$10.00", true},
		{"$ 10.00", true},
		{"( $10.00 )", true},
		{"1e2", true},
		{"1E2", true},
		{"+-10.00", true},
		{"--10.00", true},
		{"-+10.00", true},
		{"++10.00", true},
		{"\u00a0$10.00", true},
		{"$10.00\x00", true},
		{"$100,000,000.01", true},
		{"-$100,000,000.01", true},
		{"", true},
		{"$", true},
		{"()", true},
		{"00.50", true},
	}
	for _, tc := range invalid {
		if got, err := parseCurrencyCSVAmount(tc.raw, tc.signed); err == nil {
			t.Errorf("parseCurrencyCSVAmount(%q, %t) = %s, want error", tc.raw, tc.signed, got)
		}
	}
}

func TestBankCSVEdgeCasesAndDoSBounds(t *testing.T) {
	// Pending row with blank Post Date / Posted Date fails closed with explicit message.
	for _, tc := range []struct {
		name      string
		preset    string
		statement string
	}{
		{
			name:      "chase-card blank Post Date",
			preset:    "chase-card",
			statement: "Transaction Date,Post Date,Description,Category,Type,Amount\n01/10/2026,,Pending Shop,Shopping,Sale,-$12.34\n",
		},
		{
			name:      "capital-one-card blank Posted Date",
			preset:    "capital-one-card",
			statement: "Transaction Date,Posted Date,Card No.,Description,Category,Debit,Credit\n2026-01-10,,1234,Pending Shop,Shopping,12.34,\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := (BankStatementRequest{
				BankID:      "b",
				AccountID:   "a",
				Destination: "d",
				CSVPreset:   tc.preset,
				Statement:   tc.statement,
			}).parse()
			if err == nil || !strings.Contains(err.Error(), "CSV line 2: missing posting date; export posted transactions only") {
				t.Fatalf("got %v, want missing posting date on line 2", err)
			}
		})
	}

	// Non-empty extra trailing column fails with wrong number of fields.
	_, err := (BankStatementRequest{
		BankID:      "chase",
		AccountID:   "chk",
		Destination: "checking",
		CSVPreset:   "chase-checking",
		Statement:   "Details,Posting Date,Description,Amount,Type,Balance,Check or Slip #\nDEBIT,01/20/2026,AMEX,-$80.00,ACH_DEBIT,$920.05,,EXTRA\n",
	}).parse()
	if err == nil || !strings.Contains(err.Error(), "CSV line 2: wrong number of fields") {
		t.Fatalf("expected wrong number of fields on non-empty extra column, got %v", err)
	}

	// Chase running balance off by $0.01 fails at offending line.
	open := USDFromCents(100005)
	_, err = (BankStatementRequest{
		BankID:                   "chase",
		AccountID:                "chk",
		Destination:              "checking",
		CSVPreset:                "chase-checking",
		CSVRunningBalanceOpening: &open,
		Statement:                "Details,Posting Date,Description,Amount,Type,Balance,Check or Slip #\nDEBIT,01/20/2026,AMEX,-$80.00,ACH_DEBIT,$920.04,,\n",
	}).parse()
	if err == nil || !strings.Contains(err.Error(), "CSV line 2: running balance mismatch: calculated 920.05 USD, statement 920.04 USD") {
		t.Fatalf("expected 1-cent running balance mismatch on line 2, got %v", err)
	}

	// Blank whitespace-only lines preserve physical csvLine numbers.
	parsed, err := (BankStatementRequest{
		BankID:      "amex",
		AccountID:   "1001",
		Destination: "amex",
		CSVPreset:   "amex-card",
		Statement:   "\uFEFFDate,Description,Amount\r\n   \r\n01/05/2026,Shop A,$10.00\r\n\t\r\n01/06/2026,Shop B,$20.00\r\n   \r\n",
	}).parse()
	if err != nil || len(parsed.rows) != 2 || parsed.rows[0].line != 3 || parsed.rows[1].line != 5 {
		t.Fatalf("expected lines 3 and 5 after blank lines, got %+v %v", parsed.rows, err)
	}

	// >64 columns rejected (both manual and preset).
	var cols []string
	for i := 0; i < 65; i++ {
		cols = append(cols, "C"+strings.Repeat("x", i%3)+string(rune('A'+i%26))+string(rune('0'+i/26)))
	}
	wideCSV := strings.Join(cols, ",") + "\n" + strings.Repeat("1,", 64) + "1\n"
	if _, err := DetectBankCSVPreset(wideCSV); err == nil || !strings.Contains(err.Error(), "64") {
		t.Fatalf("expected >64 columns error from DetectBankCSVPreset, got %v", err)
	}
	if _, err := (BankStatementRequest{
		BankID:      "b",
		AccountID:   "a",
		Destination: "d",
		CSVMapping: &BankCSVMapping{
			Currency:        "USD",
			DateFormat:      "YYYY-MM-DD",
			DateColumn:      cols[0],
			PayeeColumn:     cols[1],
			AmountColumn:    cols[2],
			ReferencePolicy: "review_missing",
		},
		Statement: wideCSV,
	}).parse(); err == nil || !strings.Contains(err.Error(), "64") {
		t.Fatalf("expected >64 columns error from parseBankCSV, got %v", err)
	}

	// >100,000 rows rejected within 4 MiB payload cap.
	var sb strings.Builder
	sb.Grow(1800000)
	sb.WriteString("Date,Description,Amount\n")
	for i := 0; i < 100001; i++ {
		sb.WriteString("01/01/2026,A,1\n")
	}
	if _, err := (BankStatementRequest{
		BankID:      "amex",
		AccountID:   "1001",
		Destination: "amex",
		CSVPreset:   "amex-card",
		Statement:   sb.String(),
	}).parse(); err == nil || !strings.Contains(err.Error(), "100000") {
		t.Fatalf("expected >100000 rows error, got %v", err)
	}
}

func TestBankCSVBackwardCompatibilityJSON(t *testing.T) {
	// Manual mapping JSON must remain bit-for-bit identical (no amountFormat/invertAmountSign emitted by default).
	m := BankCSVMapping{
		AccountType:     "deposit",
		Currency:        "USD",
		DateFormat:      "YYYY-MM-DD",
		DateColumn:      "Date",
		PayeeColumn:     "Payee",
		AmountColumn:    "Amount",
		ReferencePolicy: "review_missing",
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "amountFormat") || strings.Contains(string(raw), "invertAmountSign") {
		t.Fatalf("unexpected default fields in BankCSVMapping JSON: %s", raw)
	}

	// BankStatementResult.CSVPreset must be omitted in JSON for manual csvMapping and OFX.
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	res, err := h.PreviewBankStatement(ctx, csvRequest())
	if err != nil {
		t.Fatal(err)
	}
	resJSON, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(resJSON), "csvPreset") {
		t.Fatalf("csvPreset should be omitted for manual csvMapping: %s", resJSON)
	}
}
