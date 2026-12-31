package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/internal/mcp"
	"github.com/KameronKales/planfi-cli/planning"
)

const familyJourneyAsOf = "2026-12-15"

func familyJourneyLastDay(month int) int {
	return time.Date(2026, time.Month(month+1), 0, 0, 0, 0, 0, time.UTC).Day()
}

func familyJourneyUSDDecimal(u planning.USD) string {
	cents := u.Cents()
	neg := cents < 0
	if neg {
		cents = -cents
	}
	if neg {
		return fmt.Sprintf("-%d.%02d", cents/100, cents%100)
	}
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

func buildFamilyJourneyOFX(month int, ledgerBal planning.USD) string {
	lastDay := familyJourneyLastDay(month)
	mm := fmt.Sprintf("%02d", month)
	return fmt.Sprintf(
		"OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n"+
			"<OFX>\n"+
			"<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>2026%s%02d120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>\n"+
			"<BANKMSGSRSV1><STMTTRNRS><TRNUID>journey-2026-%s<STATUS><CODE>0<SEVERITY>INFO</STATUS>\n"+
			"<STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>222222222<ACCTID>FICT-2026<ACCTTYPE>CHECKING</BANKACCTFROM>\n"+
			"<BANKTRANLIST><DTSTART>2026%s01000000<DTEND>2026%s%02d120000\n"+
			"<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>2026%s05120000<TRNAMT>-80.00<FITID>OFX-%s-NET<NAME>Fiber Internet Autopay</STMTTRN>\n"+
			"<STMTTRN><TRNTYPE>CREDIT<DTPOSTED>2026%s10120000<TRNAMT>1000.00<FITID>OFX-%s-DEP<NAME>Consulting Side Deposit</STMTTRN>\n"+
			"<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>2026%s14120000<TRNAMT>-125.40<FITID>OFX-%s-GROC<NAME>Meadow Market POS 00%s</STMTTRN>\n"+
			"<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>2026%s18120000<TRNAMT>-95.50<FITID>OFX-%s-SPLIT<NAME>Corner Depot General</STMTTRN>\n"+
			"</BANKTRANLIST><LEDGERBAL><BALAMT>%s<DTASOF>2026%s%02d120000</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>\n",
		mm, lastDay, mm, mm, mm, lastDay,
		mm, mm, mm, mm, mm, mm, mm, mm, mm,
		familyJourneyUSDDecimal(ledgerBal), mm, lastDay,
	)
}

func buildFamilyJourneyCSV(month int) string {
	mm := fmt.Sprintf("%02d", month)
	if month == 12 {
		return strings.Join([]string{
			"Date,Payee,Ref,Amount",
			"2026-12-05,Fiber Internet Autopay,CSV-12-NET,-95.43",
			"2026-12-10,Consulting Side Deposit,CSV-12-DEP,1000.00",
			"2026-12-12,Meadow Market POS 0012,CSV-12-GROC,-125.40",
			"2026-12-13,Corner Depot General,CSV-12-SPLIT,-95.50",
		}, "\n") + "\n"
	}
	return strings.Join([]string{
		"Date,Payee,Ref,Amount",
		fmt.Sprintf("2026-%s-05,Fiber Internet Autopay,CSV-%s-NET,-80.00", mm, mm),
		fmt.Sprintf("2026-%s-10,Consulting Side Deposit,CSV-%s-DEP,1000.00", mm, mm),
		fmt.Sprintf("2026-%s-14,Meadow Market POS 00%s,CSV-%s-GROC,-125.40", mm, mm, mm),
		fmt.Sprintf("2026-%s-18,Corner Depot General,CSV-%s-SPLIT,-95.50", mm, mm),
	}, "\n") + "\n"
}

func familyJourneyBankCSVMapping() *planning.BankCSVMapping {
	return &planning.BankCSVMapping{
		AccountType:     "deposit",
		Currency:        "USD",
		DateFormat:      "YYYY-MM-DD",
		DateColumn:      "Date",
		PayeeColumn:     "Payee",
		ReferenceColumn: "Ref",
		AmountColumn:    "Amount",
	}
}

func findBrokerageCashUSD(t *testing.T, acct planning.InvestmentAccountDetail) planning.USD {
	t.Helper()
	for _, h := range acct.Account.Holdings {
		if h.AssetClass == planning.RebalancingHoldingsAssetClassKindCash || strings.EqualFold(h.Symbol, "CASH") {
			return h.Value
		}
	}
	t.Fatalf("cash holding not found in brokerage account %s: %+v", acct.Account.ID, acct.Account.Holdings)
	return planning.USD{}
}

func mustShareQuantity(t *testing.T, s string) planning.ShareQuantity {
	t.Helper()
	q, err := planning.ParseShareQuantity(s)
	if err != nil {
		t.Fatalf("ParseShareQuantity(%q): %v", s, err)
	}
	return q
}

func mustUnitPrice(t *testing.T, s string) planning.UnitPrice {
	t.Helper()
	p, err := planning.ParseUnitPrice(s)
	if err != nil {
		t.Fatalf("ParseUnitPrice(%q): %v", s, err)
	}
	return p
}

func buildFamilyJourneyScenarioPlan(t *testing.T) planning.Plan {
	t.Helper()
	plan := buildFamilyBrainScenarioPlan(t)
	owner := "Jordan"
	plan.HouseholdRMD.Accounts[0].OwnerID = &owner
	plan.HouseholdRMD.RothAccounts[0].OwnerID = owner
	plan.Earners[0].Name = &owner
	return plan
}

func TestFamilyJourney12MonthLifecycle(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "family-journey.sqlite")

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open sqlite household: %v", err)
	}

	// =========================================================================
	// Phase 1: Opening Cash, Recurring Schedules, Merchant Rule, 12-Month
	//          OFX + CSV Bank Imports & Splits (2026-01 through 2026-12)
	// =========================================================================
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", familyBrainUSD(t, "15000.00"), ""); err != nil {
		t.Fatalf("set opening cash: %v", err)
	}

	entries := []planning.Entry{
		{
			ID:        "salary",
			Name:      "Monthly Salary",
			Kind:      "income",
			Frequency: "monthly",
			StartDate: "2026-01-01",
			Amount:    familyBrainUSD(t, "6500.00"),
		},
		{
			ID:        "housing-escrow",
			Name:      "Housing & Escrow Reserve",
			Kind:      "expense",
			Frequency: "monthly",
			StartDate: "2026-01-20",
			Amount:    familyBrainUSD(t, "2200.00"),
		},
		{
			ID:        "fiber-internet",
			Name:      "Fiber Internet",
			Kind:      "expense",
			Frequency: "monthly",
			StartDate: "2026-01-05",
			Amount:    familyBrainUSD(t, "80.00"),
		},
		{
			ID:        "auto-insurance",
			Name:      "Auto & Umbrella Insurance",
			Kind:      "expense",
			Frequency: "monthly",
			StartDate: "2026-01-28",
			Amount:    familyBrainUSD(t, "185.50"),
		},
		{
			ID:        "xss-sentinel-bill",
			Name:      `Water & Sewer <script>alert(1)</script>"`,
			Kind:      "expense",
			Frequency: "once",
			StartDate: "2026-12-22",
			Amount:    familyBrainUSD(t, "45.00"),
		},
		{
			ID:        "far-annual",
			Name:      "Day 36 Annual Membership",
			Kind:      "expense",
			Frequency: "once",
			StartDate: "2027-01-20",
			Amount:    familyBrainUSD(t, "310.00"),
		},
	}
	for _, entry := range entries {
		if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
			t.Fatalf("save entry %s: %v", entry.ID, err)
		}
	}

	if _, err := h.SaveMerchantRule(ctx, planning.MerchantRule{
		ID:            "meadow-grocer",
		Destination:   "checking",
		PayeeContains: "Meadow Market",
		Category:      "groceries",
	}); err != nil {
		t.Fatalf("save merchant rule: %v", err)
	}

	runningCheckingCents := int64(1500000) // $15,000.00
	monthEndChecking := make(map[int]planning.USD, 12)

	for month := 1; month <= 12; month++ {
		if month < 12 {
			runningCheckingCents += 69910 // +$699.10
		} else {
			runningCheckingCents += 68367 // +$683.67
		}
		monthEndChecking[month] = planning.USDFromCents(runningCheckingCents)

		var req planning.BankStatementRequest
		var splitFITID string
		mm := fmt.Sprintf("%02d", month)
		if month%2 == 1 {
			req = planning.BankStatementRequest{
				Destination: "checking",
				BankID:      "222222222",
				AccountID:   "FICT-2026",
				Statement:   buildFamilyJourneyOFX(month, monthEndChecking[month]),
			}
			splitFITID = fmt.Sprintf("OFX-%s-SPLIT", mm)
		} else {
			req = planning.BankStatementRequest{
				Destination: "checking",
				BankID:      "222222222",
				AccountID:   "FICT-2026",
				Statement:   buildFamilyJourneyCSV(month),
				CSVMapping:  familyJourneyBankCSVMapping(),
			}
			splitFITID = fmt.Sprintf("CSV-%s-SPLIT", mm)
		}

		res, err := h.ImportBankStatement(ctx, req)
		if err != nil {
			t.Fatalf("import bank statement month %02d: %v", month, err)
		}
		if len(res.Rows) != 4 {
			t.Fatalf("month %02d imported %d rows, want 4", month, len(res.Rows))
		}
		for _, row := range res.Rows {
			if row.Status != "new" {
				t.Fatalf("month %02d row %s status = %q, want new", month, row.FITID, row.Status)
			}
		}
		monthCat, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: fmt.Sprintf("2026-%s", mm)})
		if err != nil {
			t.Fatalf("CategorySpending month %02d: %v", month, err)
		}
		var splitRev planning.Revision
		for _, p := range monthCat.Postings {
			if p.FITID == splitFITID {
				splitRev = p.Revision
				break
			}
		}
		if splitRev == "" {
			t.Fatalf("month %02d missing split row %s in CategorySpending postings", month, splitFITID)
		}

		if _, err := h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{
			Destination: "checking",
			FITID:       splitFITID,
			Revision:    splitRev,
			Allocations: []planning.PostingAllocation{
				{Category: "household", Amount: familyBrainUSD(t, "60.00")},
				{Category: "supplies", Amount: familyBrainUSD(t, "35.50")},
			},
		}); err != nil {
			t.Fatalf("attribute split posting %s: %v", splitFITID, err)
		}
	}

	// Idempotency check: re-import 2026-12 CSV must report all 4 rows as duplicate.
	dupRes, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "checking",
		BankID:      "222222222",
		AccountID:   "FICT-2026",
		Statement:   buildFamilyJourneyCSV(12),
		CSVMapping:  familyJourneyBankCSVMapping(),
	})
	if err != nil {
		t.Fatalf("re-import 2026-12 CSV: %v", err)
	}
	if len(dupRes.Rows) != 4 {
		t.Fatalf("re-import 2026-12 rows = %d, want 4", len(dupRes.Rows))
	}
	for _, row := range dupRes.Rows {
		if row.Status != "duplicate" {
			t.Fatalf("re-import 2026-12 row %s status = %q, want duplicate", row.FITID, row.Status)
		}
	}

	// CategorySpending for 2026-12: groceries = $125.40 (via merchant rule), household = $60.00, supplies = $35.50.
	catReport, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-12"})
	if err != nil {
		t.Fatalf("CategorySpending 2026-12: %v", err)
	}
	catTotals := map[string]planning.USD{}
	for _, c := range catReport.Categories {
		catTotals[c.Category] = c.Net
	}
	if catTotals["groceries"] != familyBrainUSD(t, "125.40") {
		t.Fatalf("2026-12 groceries = %s, want $125.40", catTotals["groceries"])
	}
	if catTotals["household"] != familyBrainUSD(t, "60.00") {
		t.Fatalf("2026-12 household = %s, want $60.00", catTotals["household"])
	}
	if catTotals["supplies"] != familyBrainUSD(t, "35.50") {
		t.Fatalf("2026-12 supplies = %s, want $35.50", catTotals["supplies"])
	}
	foundRulePosting := false
	for _, p := range catReport.Postings {
		if p.FITID == "CSV-12-GROC" && p.MerchantRule != nil && p.MerchantRule.ID == "meadow-grocer" {
			foundRulePosting = true
			break
		}
	}
	if !foundRulePosting {
		t.Fatalf("expected CSV-12-GROC to carry non-nil MerchantRule 'meadow-grocer' in %+v", catReport.Postings)
	}

	// Independent cent-verified 12-month MonthlyBudget ledger check.
	for month := 1; month <= 11; month++ {
		ym := fmt.Sprintf("2026-%02d", month)
		bm, err := h.MonthlyBudget(ctx, ym)
		if err != nil {
			t.Fatalf("MonthlyBudget(%s): %v", ym, err)
		}
		if bm.Income != familyBrainUSD(t, "7500.00") ||
			bm.Expenses != familyBrainUSD(t, "2766.40") ||
			bm.NetChange != familyBrainUSD(t, "4733.60") {
			t.Fatalf("MonthlyBudget(%s) = (inc=%s, exp=%s, net=%s), want ($7,500.00, $2,766.40, $4,733.60)",
				ym, bm.Income, bm.Expenses, bm.NetChange)
		}
	}
	bmDec, err := h.MonthlyBudget(ctx, "2026-12")
	if err != nil {
		t.Fatalf("MonthlyBudget(2026-12): %v", err)
	}
	decOpen, ok := bmDec.Opening.Value()
	if !ok || decOpen != familyBrainUSD(t, "67069.60") {
		t.Fatalf("2026-12 opening = (%s, %v), want $67,069.60", decOpen, ok)
	}
	decClose, ok := bmDec.Closing.Value()
	if !ok || decClose != familyBrainUSD(t, "71742.77") {
		t.Fatalf("2026-12 closing = (%s, %v), want $71,742.77", decClose, ok)
	}
	if bmDec.Income != familyBrainUSD(t, "7500.00") ||
		bmDec.Expenses != familyBrainUSD(t, "2826.83") ||
		bmDec.NetChange != familyBrainUSD(t, "4673.17") {
		t.Fatalf("2026-12 totals = (inc=%s, exp=%s, net=%s), want ($7,500.00, $2,826.83, $4,673.17)",
			bmDec.Income, bmDec.Expenses, bmDec.NetChange)
	}

	// =========================================================================
	// Phase 2: 12 Monthly Chained Bank Reconciliations & Bill Variance
	// =========================================================================
	for month := 1; month <= 11; month++ {
		date := fmt.Sprintf("2026-%02d-%02d", month, familyJourneyLastDay(month))
		req := planning.BankReconciliationRequest{
			Destination: "checking",
			Date:        date,
		}
		if month == 1 {
			req.Opening = &planning.DatedCash{
				Date:   "2026-01-01",
				Amount: familyBrainUSD(t, "15000.00"),
			}
		}
		if month%2 == 0 {
			closeBal := monthEndChecking[month]
			req.BankClose = &closeBal
		}
		rec, err := h.FinishBankReconciliation(ctx, req)
		if err != nil {
			t.Fatalf("FinishBankReconciliation month %02d (%s): %v", month, date, err)
		}
		diff, diffOK := rec.Difference.Value()
		if rec.Status != "reconciled" || !diffOK || diff != familyBrainUSD(t, "0.00") {
			t.Fatalf("month %02d reconciliation = (status=%q, diff=%s/%v), want reconciled/$0.00", month, rec.Status, diff, diffOK)
		}
	}

	// Month 12 negative control: off-by-$1.00 BankClose must report difference and fail FinishBankReconciliation.
	badClose := familyBrainUSD(t, "23374.77")
	badPrev, err := h.PreviewBankReconciliation(ctx, planning.BankReconciliationRequest{
		Destination: "checking",
		Date:        familyJourneyAsOf,
		BankClose:   &badClose,
	})
	if err != nil {
		t.Fatalf("PreviewBankReconciliation off-by-$1: %v", err)
	}
	badDiff, badDiffOK := badPrev.Difference.Value()
	if badPrev.Status != "difference" || !badDiffOK || badDiff != familyBrainUSD(t, "1.00") {
		t.Fatalf("off-by-$1 preview = (status=%q, diff=%s/%v), want difference/$1.00", badPrev.Status, badDiff, badDiffOK)
	}
	if _, err := h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{
		Destination: "checking",
		Date:        familyJourneyAsOf,
		BankClose:   &badClose,
	}); err == nil {
		t.Fatal("expected FinishBankReconciliation with $1.00 difference to fail")
	}

	// Month 12 exact commit: BankClose = $23,373.77.
	exactClose := familyBrainUSD(t, "23373.77")
	rec12, err := h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{
		Destination: "checking",
		Date:        familyJourneyAsOf,
		BankClose:   &exactClose,
	})
	if err != nil {
		t.Fatalf("FinishBankReconciliation month 12: %v", err)
	}
	diff12, diff12OK := rec12.Difference.Value()
	if rec12.Status != "reconciled" || !diff12OK || diff12 != familyBrainUSD(t, "0.00") {
		t.Fatalf("month 12 reconciliation = (status=%q, diff=%s/%v), want reconciled/$0.00", rec12.Status, diff12, diff12OK)
	}

	allRecs, err := h.BankReconciliations(ctx, "checking")
	if err != nil {
		t.Fatalf("BankReconciliations: %v", err)
	}
	if len(allRecs) != 12 {
		t.Fatalf("BankReconciliations count = %d, want 12", len(allRecs))
	}

	// Bill variance for 2026-12 asOf 2026-12-15.
	bvReport, err := h.BillVariance(ctx, planning.BillVarianceRequest{
		Month: "2026-12",
		AsOf:  familyJourneyAsOf,
	})
	if err != nil {
		t.Fatalf("BillVariance: %v", err)
	}
	if bvReport.BankPostingCount != 4 || bvReport.EvidenceStatus == "no_bank_postings" {
		t.Fatalf("BillVariance evidence = (count=%d, status=%q), want count=4 and non-empty evidence",
			bvReport.BankPostingCount, bvReport.EvidenceStatus)
	}
	foundFiberVariance := false
	for _, item := range bvReport.Items {
		if item.EntryID == "fiber-internet" && item.ScheduledDate == "2026-12-05" {
			actual, actualOK := item.Actual.Value()
			variance, varOK := item.Variance.Value()
			if item.Status != "amount_changed" ||
				item.Scheduled != familyBrainUSD(t, "80.00") ||
				!actualOK || actual != familyBrainUSD(t, "95.43") ||
				!varOK || variance != familyBrainUSD(t, "15.43") {
				t.Fatalf("fiber-internet variance item = %+v, want amount_changed/$80.00/$95.43/+$15.43", item)
			}
			foundFiberVariance = true
			break
		}
	}
	if !foundFiberVariance {
		t.Fatalf("fiber-internet variance item not found in %+v", bvReport.Items)
	}

	// =========================================================================
	// Phase 3: Brokerage Statement Import, Direct Trade & Dividend Posting,
	//          Quotes & TLH Screening
	// =========================================================================
	taxableDetail, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "taxable-1",
			Name:        "Rivera Taxable Brokerage",
			Owners:      []string{"Jordan"},
			Institution: "Synthetic Brokerage",
			Kind:        "brokerage",
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(familyBrainUSD(t, "20000.00")),
			Holdings: []planning.InvestmentHolding{{
				Name:       "Settled Cash",
				AssetClass: planning.RebalancingHoldingsAssetClassKindCash,
				Value:      familyBrainUSD(t, "20000.00"),
			}},
		},
	})
	if err != nil {
		t.Fatalf("save taxable-1: %v", err)
	}

	brokerageCSV := strings.Join([]string{
		"Date,Action,Symbol,Shares,Price,Commission,Amount,CostBasis,TaxChar,Ref",
		`2024-06-15,opening_lot,VTI,100,$300.00,$0.00,,"$30,000.00",,lot-vti-open`,
		`2026-02-10,buy,VXUS,20,$60.00,$0.00,"-$1,200.00",,,buy-vxus-1`,
		`2026-03-15,dividend,VTI,,,,$180.00,,qualified,div-vti-q1`,
		`2026-06-15,interest,,,,,$45.25,,,int-q2`,
		`2026-07-10,sell,VXUS,5,$65.00,$0.00,$325.00,,,sell-vxus-1`,
	}, "\n") + "\n"

	brokReq := planning.BrokerageStatementRequest{
		Account:         "taxable-1",
		Revision:        taxableDetail.Revision,
		Statement:       brokerageCSV,
		LotReliefPolicy: "spec_id",
		LotSelections: map[string][]planning.BrokerageLotSelection{
			"sell-vxus-1": {{LotID: "buy-vxus-1", Shares: mustShareQuantity(t, "5")}},
		},
		CSVMapping: &planning.BrokerageCSVMapping{
			Currency:           "USD",
			DateFormat:         "YYYY-MM-DD",
			DateColumn:         "Date",
			ActionColumn:       "Action",
			SymbolColumn:       "Symbol",
			SharesColumn:       "Shares",
			PriceColumn:        "Price",
			CommissionColumn:   "Commission",
			AmountColumn:       "Amount",
			CostBasisColumn:    "CostBasis",
			TaxCharacterColumn: "TaxChar",
			ReferenceColumn:    "Ref",
			AmountFormat:       "currency",
		},
	}
	brokPrev, err := h.PreviewBrokerageStatement(ctx, brokReq)
	if err != nil {
		t.Fatalf("PreviewBrokerageStatement: %v", err)
	}
	if !brokPrev.Ready {
		t.Fatalf("PreviewBrokerageStatement not ready: %+v", brokPrev.Rows)
	}
	brokImport, err := h.ImportBrokerageStatement(ctx, brokReq)
	if err != nil {
		t.Fatalf("ImportBrokerageStatement: %v", err)
	}
	if !brokImport.Ready || brokImport.AppliedCount != 5 {
		t.Fatalf("ImportBrokerageStatement = (ready=%v, applied=%d), want ready=true applied=5",
			brokImport.Ready, brokImport.AppliedCount)
	}

	taxableDetail, err = h.InvestmentAccount(ctx, "taxable-1")
	if err != nil {
		t.Fatalf("reload taxable-1 after import: %v", err)
	}
	if gotCash := findBrokerageCashUSD(t, taxableDetail); gotCash != familyBrainUSD(t, "19350.25") {
		t.Fatalf("post-import settled cash = %s, want $19,350.25", gotCash)
	}

	// Direct PostBrokerageTrade: 2026-09-10 buy BND, 10 shares @ $75.00 -> cash $18,600.25.
	taxableDetail, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  "taxable-1",
		Revision: taxableDetail.Revision,
		Trade: planning.BrokerageTrade{
			ID:         "trade-bnd-1",
			Date:       "2026-09-10",
			Side:       "buy",
			Symbol:     "BND",
			Shares:     10,
			Price:      familyBrainUSD(t, "75.00"),
			Commission: familyBrainUSD(t, "0.00"),
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageTrade BND: %v", err)
	}
	if gotCash := findBrokerageCashUSD(t, taxableDetail); gotCash != familyBrainUSD(t, "18600.25") {
		t.Fatalf("post-trade settled cash = %s, want $18,600.25", gotCash)
	}

	// Direct PostBrokerageDividend: 2026-12-15 cash dividend on VTI, $185.00 qualified -> cash $18,785.25
	// (cash-only dividend advances statement asOf to 2026-12-15 without triggering a VTI wash sale).
	taxableDetail, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  "taxable-1",
		Revision: taxableDetail.Revision,
		Dividend: planning.BrokerageDividend{
			ID:           "div-vti-q3",
			Date:         familyJourneyAsOf,
			Symbol:       "VTI",
			Amount:       familyBrainUSD(t, "185.00"),
			TaxCharacter: "qualified",
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageDividend VTI: %v", err)
	}
	if gotCash := findBrokerageCashUSD(t, taxableDetail); gotCash != familyBrainUSD(t, "18785.25") {
		t.Fatalf("post-dividend settled cash = %s, want $18,785.25", gotCash)
	}

	// SaveQuotes as of 2026-12-15T20:00:00Z for all 3 held symbols.
	quoteAsOf := time.Date(2026, 12, 15, 20, 0, 0, 0, time.UTC)
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "VTI", AsOf: quoteAsOf, Price: mustUnitPrice(t, "240.00"), Source: "synthetic-journey"},
		{Symbol: "VXUS", AsOf: quoteAsOf, Price: mustUnitPrice(t, "66.00"), Source: "synthetic-journey"},
		{Symbol: "BND", AsOf: quoteAsOf, Price: mustUnitPrice(t, "76.00"), Source: "synthetic-journey"},
	}); err != nil {
		t.Fatalf("SaveQuotes: %v", err)
	}

	// ScreenTaxLossHarvesting surfaces lot-vti-open with exact $6,000.00 unrealized loss.
	tlhScreen, err := h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: familyJourneyAsOf})
	if err != nil {
		t.Fatalf("ScreenTaxLossHarvesting: %v", err)
	}
	foundVTILoss := false
	for _, cand := range tlhScreen.Candidates {
		if cand.LotID == "lot-vti-open" {
			if cand.UnrealizedGainLoss != familyBrainUSD(t, "-6000.00") {
				t.Fatalf("lot-vti-open unrealizedGainLoss = %s, want -$6,000.00", cand.UnrealizedGainLoss)
			}
			foundVTILoss = true
			break
		}
	}
	if !foundVTILoss {
		t.Fatalf("lot-vti-open not found in TLH candidates: %+v", tlhScreen.Candidates)
	}

	// =========================================================================
	// Phase 4: Loans, Equity Grants, 529, HSA Receipts & Real Estate Property
	// =========================================================================
	mortAPR := 0.06875
	mortMin := familyBrainUSD(t, "2365.00")
	mortTerm := 360
	cardAPR := 0.2299
	cardMin := familyBrainUSD(t, "140.00")
	autoAPR := 0.059
	autoMin := familyBrainUSD(t, "110.00")
	loans := []planning.LenderLoan{
		{
			ID:                 "mortgage-home",
			Date:               "2024-12-15",
			Principal:          familyBrainUSD(t, "360000.00"),
			DefaultAPR:         &mortAPR,
			DefaultMinPayment:  &mortMin,
			OriginalTermMonths: &mortTerm,
			PMI: &planning.MortgagePMIQuote{
				Monthly: familyBrainUSD(t, "180.00"),
				Months:  60,
			},
		},
		{
			ID:                "card-high-apr",
			Date:              "2025-01-15",
			Principal:         familyBrainUSD(t, "4200.00"),
			DefaultAPR:        &cardAPR,
			DefaultMinPayment: &cardMin,
		},
		{
			ID:                "auto-small",
			Date:              "2025-03-15",
			Principal:         familyBrainUSD(t, "1850.00"),
			DefaultAPR:        &autoAPR,
			DefaultMinPayment: &autoMin,
		},
	}
	for _, loan := range loans {
		if _, err := h.SaveLenderLoan(ctx, loan); err != nil {
			t.Fatalf("save lender loan %s: %v", loan.ID, err)
		}
	}

	// Equity Grant: rsu-2025 + read-only ProjectEquityComp check without revision mutation.
	grantRec, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID:          "rsu-2025",
			Kind:        "rsu",
			Symbol:      "ACME",
			Owner:       "Jordan",
			Employer:    "Synthetic Corp",
			GrantDate:   "2025-03-15",
			TotalShares: mustShareQuantity(t, "400"),
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "t1", VestDate: "2026-03-15", Shares: mustShareQuantity(t, "200")},
				{ID: "t2", VestDate: "2027-03-15", Shares: mustShareQuantity(t, "200")},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveEquityGrant: %v", err)
	}
	vestFMV := mustUnitPrice(t, "50.00")
	eqProj, err := h.ProjectEquityComp(ctx, planning.EquityCompProjectionRequest{
		GrantID: "rsu-2025",
		TaxContext: planning.EquityCompTaxContext{
			TaxYear:                       2026,
			FilingStatus:                  "single",
			BaselineOrdinaryTaxableIncome: familyBrainUSD(t, "62500.00"),
		},
		Event: planning.EquityCompEvent{
			Kind:       "rsu_vest",
			TrancheIDs: []string{"t1"},
			VestFMV:    &vestFMV,
		},
	})
	if err != nil {
		t.Fatalf("ProjectEquityComp: %v", err)
	}
	if eqProj.Status != "complete" || eqProj.RSUVest == nil || eqProj.RSUVest.OrdinaryIncome != familyBrainUSD(t, "10000.00") {
		t.Fatalf("ProjectEquityComp = %+v, want complete with ordinaryIncome=$10,000.00", eqProj)
	}
	grantAfter, err := h.GetEquityGrant(ctx, "rsu-2025")
	if err != nil || grantAfter.Revision != grantRec.Revision {
		t.Fatalf("EquityGrant after projection = (%+v, %v), want unchanged revision %q", grantAfter, err, grantRec.Revision)
	}

	// 529 Account: kid-529 (openedOn 2018-09-01 -> under 15 years, matures 2033-09-01).
	basis529 := familyBrainUSD(t, "17000.00")
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:                "kid-529",
			Name:              "Rivera College 529",
			Owners:            []string{"Jordan"},
			Institution:       "Synthetic 529",
			Kind:              "529",
			OpenedOn:          "2018-09-01",
			AsOf:              familyJourneyAsOf,
			Balance:           planning.KnownBalance(familyBrainUSD(t, "24500.00")),
			ContributionBasis: &basis529,
		},
	}); err != nil {
		t.Fatalf("save kid-529: %v", err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
		ID:        "flow-529-2026",
		Date:      "2026-06-01",
		ToAccount: "kid-529",
		Amount:    familyBrainUSD(t, "1000.00"),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow kid-529: %v", err)
	}

	// HSA Account & Receipt: hsa-family + rx-dental-2026.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "hsa-family",
			Name:        "Rivera Family HSA",
			Owners:      []string{"Jordan"},
			Institution: "Synthetic HSA",
			Kind:        "hsa",
			OpenedOn:    "2020-01-01",
			AsOf:        familyJourneyAsOf,
			Balance:     planning.KnownBalance(familyBrainUSD(t, "14000.00")),
		},
	}); err != nil {
		t.Fatalf("save hsa-family: %v", err)
	}
	hsaReceiptRec, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
		Receipt: planning.HSAReceipt{
			ID:           "rx-dental-2026",
			HSAAccountID: "hsa-family",
			ServiceDate:  "2026-05-10",
			Provider:     "Synthetic Dental",
			Amount:       familyBrainUSD(t, "1250.50"),
		},
	})
	if err != nil {
		t.Fatalf("SaveHSAReceipt: %v", err)
	}
	if hsaReceiptRec.UnreimbursedAmount != familyBrainUSD(t, "1250.50") {
		t.Fatalf("HSAReceipt unreimbursedAmount = %s, want $1,250.50", hsaReceiptRec.UnreimbursedAmount)
	}

	// Real Estate Property: home-primary linked to mortgage-home + read-only ProjectRealEstate.
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home-primary",
			Name:                      "Rivera Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Jordan",
			PurchaseDate:              "2024-12-15",
			PurchasePrice:             familyBrainUSD(t, "480000.00"),
			ClosingCosts:              familyBrainUSD(t, "12000.00"),
			PrimaryResidenceStartDate: "2024-12-15",
			PrimaryResidenceEndDate:   "2026-12-15",
			LenderLoanID:              "mortgage-home",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	reProj, err := h.ProjectRealEstate(ctx, planning.RealEstateProjectionRequest{
		PropertyID: "home-primary",
		TaxContext: planning.RealEstateTaxContext{
			TaxYear:                       2026,
			FilingStatus:                  "single",
			BaselineOrdinaryTaxableIncome: familyBrainUSD(t, "62500.00"),
		},
		Sale: planning.RealEstateSaleEvent{
			SaleDate:          "2026-12-15",
			GrossSaleProceeds: familyBrainUSD(t, "560000.00"),
			SellingCosts:      familyBrainUSD(t, "28000.00"),
		},
	})
	if err != nil {
		t.Fatalf("ProjectRealEstate: %v", err)
	}
	if reProj.Status != "complete" || reProj.Projection == nil || reProj.Projection.LinkedLoanPayoff != familyBrainUSD(t, "360000.00") {
		t.Fatalf("ProjectRealEstate = %+v, want complete with linkedLoanPayoff=$360,000.00", reProj)
	}

	// =========================================================================
	// Phase 5: Linked Investment Scenario, Forecast Receipt Capture & Offline
	//          Replay, and ops verify-household
	// =========================================================================
	createdScen, err := h.CreateScenario(ctx, "default", buildFamilyJourneyScenarioPlan(t))
	if err != nil {
		t.Fatalf("CreateScenario default: %v", err)
	}
	// Negative control: linking 2026-12 projected cash (dated 2026-12-31) into a
	// scenario with 2026 incomeTaxFunding (starting 2026-01-01) must fail closed
	// to prevent double-counting 2026 budget cash flows.
	if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
		Scenario: "default",
		Month:    "2026-12",
		Action:   planning.LinkBudgetCash,
		Revision: createdScen.Revision,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("UseBudgetCash overlapping 2026-12 err = %v, want planning.ErrInvalidInput", err)
	}
	// Link the non-overlapping 2026-01-01 opening budget cash ($15,000.00).
	linkedCash, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
		Scenario: "default",
		Month:    "opening",
		Action:   planning.LinkBudgetCash,
		Revision: createdScen.Revision,
	})
	if err != nil {
		t.Fatalf("UseBudgetCash link opening: %v", err)
	}
	if linkedCash.Revision != "2" {
		t.Fatalf("linked scenario revision = %q, want \"2\"", linkedCash.Revision)
	}

	// Snapshot expected state before closing writer handle.
	beforeState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary before close: %v", err)
	}
	goVerify, err := h.Verify(ctx)
	if err != nil {
		t.Fatalf("Go Verify: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close writer household: %v", err)
	}

	// Capture exact SQLite bytes before running any read-only surfaces.
	sqliteBeforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes before: %v", err)
	}

	// Capture forecast receipt via CLI --json ops saved-forecast-receipt.
	receiptOut := runCLIWithTarget(t, ctx, dbPath, `{"scenario":"default","months":12}`, "--json", "ops", "saved-forecast-receipt")
	var receiptEnv struct {
		OK     bool                     `json:"ok"`
		Result planning.ForecastReceipt `json:"result"`
	}
	if err := json.Unmarshal([]byte(receiptOut), &receiptEnv); err != nil || !receiptEnv.OK {
		t.Fatalf("decode saved-forecast-receipt: err=%v ok=%v raw=%s", err, receiptEnv.OK, receiptOut)
	}
	receipt := receiptEnv.Result
	if len(receipt.Rows) != 13 {
		t.Fatalf("receipt row count = %d, want 13", len(receipt.Rows))
	}
	if receipt.Rows[0].Cash != familyBrainUSD(t, "15000.00") {
		t.Fatalf("receipt.Rows[0].Cash = %s, want $15,000.00 (exact 2026-01-01 linked opening cash)", receipt.Rows[0].Cash)
	}

	// Replay receipt offline via Go planning.ReplayForecast and CLI --json ops replay-forecast.
	goReplayRows, err := planning.ReplayForecast(ctx, receipt)
	if err != nil {
		t.Fatalf("Go ReplayForecast: %v", err)
	}
	receiptBytes, err := json.Marshal(receipt)
	if err != nil {
		t.Fatalf("marshal receipt: %v", err)
	}
	cliReplayOut := runCLIWithTarget(t, ctx, dbPath, string(receiptBytes), "--json", "ops", "replay-forecast")
	var cliReplayEnv struct {
		OK     bool                    `json:"ok"`
		Result []planning.MonthBalance `json:"result"`
	}
	if err := json.Unmarshal([]byte(cliReplayOut), &cliReplayEnv); err != nil || !cliReplayEnv.OK {
		t.Fatalf("decode replay-forecast: err=%v ok=%v raw=%s", err, cliReplayEnv.OK, cliReplayOut)
	}
	if len(goReplayRows) != len(receipt.Rows) || len(cliReplayEnv.Result) != len(receipt.Rows) {
		t.Fatalf("replay lengths go=%d cli=%d want=%d", len(goReplayRows), len(cliReplayEnv.Result), len(receipt.Rows))
	}
	for i := range receipt.Rows {
		if !goReplayRows[i].Equal(receipt.Rows[i]) {
			t.Fatalf("Go replay row %d mismatch: got %+v want %+v", i, goReplayRows[i], receipt.Rows[i])
		}
		if !cliReplayEnv.Result[i].Equal(receipt.Rows[i]) {
			t.Fatalf("CLI replay row %d mismatch: got %+v want %+v", i, cliReplayEnv.Result[i], receipt.Rows[i])
		}
	}

	// Tamper negative control: altering one row balance by 1 cent must return ErrInvalidInput.
	tampered := receipt
	tampered.Rows = append([]planning.MonthBalance(nil), receipt.Rows...)
	tampered.Rows[0].Cash = planning.USDFromCents(tampered.Rows[0].Cash.Cents() + 1)
	if _, err := planning.ReplayForecast(ctx, tampered); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("tampered ReplayForecast err = %v, want planning.ErrInvalidInput", err)
	}

	// Verify household via CLI ops verify-household and Go Verify result.
	cliVerifyOut := runCLIWithTarget(t, ctx, dbPath, `{}`, "--json", "ops", "verify-household")
	var cliVerifyEnv struct {
		OK     bool                           `json:"ok"`
		Result planning.HouseholdVerification `json:"result"`
	}
	if err := json.Unmarshal([]byte(cliVerifyOut), &cliVerifyEnv); err != nil || !cliVerifyEnv.OK {
		t.Fatalf("decode verify-household: err=%v ok=%v raw=%s", err, cliVerifyEnv.OK, cliVerifyOut)
	}
	for label, v := range map[string]planning.HouseholdVerification{
		"go":  goVerify,
		"cli": cliVerifyEnv.Result,
	} {
		if !v.Valid || len(v.Issues) != 0 || v.SchemaVersion != 27 {
			t.Fatalf("%s verify-household = (valid=%v, issues=%+v, schema=%d), want valid/0/27",
				label, v.Valid, v.Issues, v.SchemaVersion)
		}
		for _, nonZeroKey := range []string{"plan", "plan_history", "investment_valuation", "investment_flow"} {
			if v.Records[nonZeroKey] <= 0 {
				t.Fatalf("%s verify-household records[%q] = %d, want > 0", label, nonZeroKey, v.Records[nonZeroKey])
			}
		}
		exactCounts := map[string]int64{
			"scenario":             1,
			"investment_account":   3,
			"quote":                3,
			"equity_grant":         1,
			"real_estate_property": 1,
			"hsa_receipt":          1,
		}
		for k, want := range exactCounts {
			if v.Records[k] != want {
				t.Fatalf("%s verify-household records[%q] = %d, want %d", label, k, v.Records[k], want)
			}
		}
	}

	// =========================================================================
	// Phase 6: Cross-Surface Verification & Zero-Mutation Check (2026-12-15)
	// =========================================================================

	// 1. ops household-state (Go + CLI; MCP checked in Surface 4 below).
	hRead, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	goState, err := hRead.StateSummary(ctx)
	if err != nil {
		t.Fatalf("Go StateSummary: %v", err)
	}
	goBrief, err := hRead.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: familyJourneyAsOf})
	if err != nil {
		t.Fatalf("Go OpportunityBrief: %v", err)
	}
	goReview, err := hRead.HouseholdReview(ctx, planning.HouseholdReviewRequest{AsOf: familyJourneyAsOf})
	if err != nil {
		t.Fatalf("Go HouseholdReview: %v", err)
	}
	if err := hRead.Close(); err != nil {
		t.Fatalf("close read-only handle: %v", err)
	}

	cliStateOut := runCLIWithTarget(t, ctx, dbPath, `{}`, "--json", "ops", "household-state")
	var cliStateEnv struct {
		OK     bool                    `json:"ok"`
		Result planning.HouseholdState `json:"result"`
	}
	if err := json.Unmarshal([]byte(cliStateOut), &cliStateEnv); err != nil || !cliStateEnv.OK {
		t.Fatalf("decode CLI household-state: err=%v ok=%v raw=%s", err, cliStateEnv.OK, cliStateOut)
	}
	if goState.Digest != beforeState.Digest || cliStateEnv.Result.Digest != beforeState.Digest {
		t.Fatalf("household-state digest mismatch: before=%q go=%q cli=%q",
			beforeState.Digest, goState.Digest, cliStateEnv.Result.Digest)
	}
	if goState.Budget.Count <= 0 || goState.BudgetCursor <= 0 || goState.Bank.Count <= 0 ||
		goState.Loans.Count != 3 || goState.Scenarios.Count <= 0 ||
		goState.ScenarioRevisions["default"] != "2" ||
		goState.Accounts.Count <= 0 ||
		goState.Quotes.Count != 3 ||
		goState.LatestQuoteAsOf == nil || !goState.LatestQuoteAsOf.Equal(quoteAsOf) {
		t.Fatalf("unexpected household-state summary: %+v", goState)
	}
	for _, acctID := range []string{"taxable-1", "kid-529", "hsa-family"} {
		if goState.AccountRevisions[acctID] == "" {
			t.Fatalf("household-state AccountRevisions missing %q: %+v", acctID, goState.AccountRevisions)
		}
	}

	// 2. DB-native household-opportunity-brief (Go + CLI; MCP verified below).
	cliBriefOut := runCLIWithTarget(t, ctx, dbPath, `{"asOf":"`+familyJourneyAsOf+`"}`, "--json", "ops", "household-opportunity-brief")
	var cliBriefEnv struct {
		OK     bool                            `json:"ok"`
		Result planning.OpportunityBriefResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(cliBriefOut), &cliBriefEnv); err != nil || !cliBriefEnv.OK {
		t.Fatalf("decode CLI household-opportunity-brief: err=%v ok=%v raw=%s", err, cliBriefEnv.OK, cliBriefOut)
	}
	goBriefJSON, err := json.Marshal(goBrief)
	if err != nil {
		t.Fatalf("marshal goBrief: %v", err)
	}
	cliBriefJSON, err := json.Marshal(cliBriefEnv.Result)
	if err != nil {
		t.Fatalf("marshal cliBrief: %v", err)
	}
	if !bytes.Equal(goBriefJSON, cliBriefJSON) {
		t.Fatalf("Go vs CLI OpportunityBrief mismatch:\nGo:  %s\nCLI: %s", goBriefJSON, cliBriefJSON)
	}
	if goBrief.SnapshotDigest != goState.Digest {
		t.Fatalf("OpportunityBrief.SnapshotDigest = %q, want %q", goBrief.SnapshotDigest, goState.Digest)
	}
	if len(goBrief.Sections) != 14 {
		t.Fatalf("OpportunityBrief sections = %d, want 14", len(goBrief.Sections))
	}

	wantStatuses := map[string]string{
		"cash_calendar":       "ready",
		"bill_variance":       "ready",
		"tax_loss_harvesting": "ready",
		"roth_conversion":     "ready",
		"debt_payoff":         "ready",
		"mortgage_refinance":  "insufficient_input",
		"rmd_qcd":             "ready",
		"social_security":     "ready",
		"education_529":       "not_applicable",
		"hsa_strategy":        "ready",
		"healthcare_bridge":   "ready",
		"household_risk":      "insufficient_input",
		"goal_feasibility":    "insufficient_input",
		"tax_year_position":   "not_applicable",
	}
	for secName, wantStatus := range wantStatuses {
		sec := findSectionByName(t, goBrief, secName)
		if sec.Status != wantStatus {
			t.Fatalf("section %s status = %q, want %q (diagnostics: %+v)", secName, sec.Status, wantStatus, sec.Diagnostics)
		}
	}

	// Elapsed-month loan/PMI invariant: 24 months elapsed (2024-12-15 -> 2026-12-15) => 336 months & 36 PMI months.
	mortSec := findSectionByName(t, goBrief, "mortgage_refinance")
	if len(mortSec.Diagnostics) != 1 || mortSec.Diagnostics[0].Code != "missing_refinance_offer" ||
		!strings.Contains(mortSec.Diagnostics[0].Message, "336 months remaining") ||
		!strings.Contains(mortSec.Diagnostics[0].Message, "36 PMI months remaining") {
		t.Fatalf("mortgage_refinance diagnostic = %+v, want missing_refinance_offer with 336/36 remaining months", mortSec.Diagnostics)
	}
	edSec := findSectionByName(t, goBrief, "education_529")
	if len(edSec.Diagnostics) != 1 || edSec.Diagnostics[0].Code != "account_under_15_years" ||
		!strings.Contains(edSec.Diagnostics[0].Message, "2033-09-01") {
		t.Fatalf("education_529 diagnostic = %+v, want account_under_15_years citing 2033-09-01", edSec.Diagnostics)
	}
	tlhSec := findSectionByName(t, goBrief, "tax_loss_harvesting")
	if tlhSec.HeadlineMetric == nil {
		t.Fatalf("tax_loss_harvesting headlineMetric is nil")
	}
	if tlhVal, ok := tlhSec.HeadlineMetric.Value.Value(); !ok || tlhVal != familyBrainUSD(t, "6000.00") {
		t.Fatalf("tax_loss_harvesting headline = (%s, %v), want $6,000.00", tlhVal, ok)
	}
	debtSec := findSectionByName(t, goBrief, "debt_payoff")
	if debtSec.HeadlineMetric == nil {
		t.Fatalf("debt_payoff headlineMetric is nil")
	}
	if debtVal, ok := debtSec.HeadlineMetric.Value.Value(); !ok || debtVal.Cents() <= 0 {
		t.Fatalf("debt_payoff headline = (%s, %v), want > $0.00", debtVal, ok)
	}

	foundBriefBV := false
	foundFPLCliff := false
	for _, opp := range goBrief.Opportunities {
		if opp.ID == "bill_variance:changed:fiber-internet:2026-12-05" {
			if v, ok := opp.Metric.Value.Value(); !ok || v != familyBrainUSD(t, "15.43") {
				t.Fatalf("bill_variance opportunity metric = (%s, %v), want $15.43", v, ok)
			}
			foundBriefBV = true
		}
		if opp.ID == "healthcare_bridge:fpl_cliff_400" {
			foundFPLCliff = true
		}
	}
	if !foundBriefBV {
		t.Fatalf("missing bill_variance:changed:fiber-internet:2026-12-05 in %+v", goBrief.Opportunities)
	}
	if !foundFPLCliff {
		t.Fatalf("missing healthcare_bridge:fpl_cliff_400 in %+v", goBrief.Opportunities)
	}

	// 3. planfi review --html -as-of 2026-12-15.
	htmlDigest := runCLIWithTarget(t, ctx, dbPath, "", "review", "--html", "-as-of", familyJourneyAsOf)
	if strings.Contains(strings.ToLower(htmlDigest), "<script") ||
		strings.Contains(htmlDigest, "http://") ||
		strings.Contains(htmlDigest, "https://") {
		t.Fatal("HTML digest violated zero-script / zero-external-URL security posture")
	}
	if goReview.UpcomingBills.Count != 4 || goReview.UpcomingBills.Total != familyBrainUSD(t, "2510.50") {
		t.Fatalf("HouseholdReview upcomingBills = (%d, %s), want (4, $2,510.50)",
			goReview.UpcomingBills.Count, goReview.UpcomingBills.Total)
	}
	revOpen, ok := goReview.BudgetMonth.Opening.Value()
	if !ok || revOpen != familyBrainUSD(t, "67069.60") {
		t.Fatalf("HouseholdReview budget opening = (%s, %v), want $67,069.60", revOpen, ok)
	}
	revClose, ok := goReview.BudgetMonth.Closing.Value()
	if !ok || revClose != familyBrainUSD(t, "71742.77") {
		t.Fatalf("HouseholdReview budget closing = (%s, %v), want $71,742.77", revClose, ok)
	}

	htmlChecks := []string{
		"<!doctype html>",
		reviewHTMLStrictCSP,
		`Water &amp; Sewer &lt;script&gt;alert(1)&lt;/script&gt;&#34;`,
		`data-metric="total-net-worth">` + formatFamilyBrainUSD(goReview.Review.NetWorth) + `</div>`,
		`data-metric="liquid-net-worth">` + formatFamilyBrainUSD(goReview.Review.LiquidNetWorth) + `</div>`,
		`data-metric="budget-opening-cash">$67,069.60</div>`,
		`data-metric="budget-closing-cash">$71,742.77</div>`,
		`Total (4 scheduled)`,
		`$2,510.50`,
		`&#43;$15.43`,
		`$6,000.00`,
		`<details class="completeness" id="domain-completeness">`,
	}
	for secName := range wantStatuses {
		htmlChecks = append(htmlChecks, fmt.Sprintf(`data-section="%s"`, secName))
	}
	for _, want := range htmlChecks {
		if !strings.Contains(htmlDigest, want) {
			t.Fatalf("HTML digest missing %q", want)
		}
	}
	if strings.Contains(htmlDigest, "Day 36 Annual Membership") || strings.Contains(htmlDigest, "far-annual") {
		t.Fatal("HTML digest unexpectedly included far-annual bill beyond asOf+30d")
	}

	// 4. Read-only planfi mcp stdio JSON-RPC session.
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- cli.Run(serveCtx, []string{"--db", dbPath, "mcp"}, inR, outW)
		_ = outW.Close()
	}()

	reader := bufio.NewReader(outR)
	sendAndRecv := func(frame string) mcp.Response {
		t.Helper()
		if _, err := io.WriteString(inW, frame+"\n"); err != nil {
			t.Fatalf("write mcp frame: %v", err)
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read mcp response: %v", err)
		}
		var resp mcp.Response
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("non-JSON-RPC line %q: %v", line, err)
		}
		if resp.JSONRPC != mcp.JSONRPCVersion {
			t.Fatalf("unexpected jsonrpc %q", resp.JSONRPC)
		}
		return resp
	}

	// initialize + notifications/initialized + tools/list (exact 5 curated tools).
	initResp := sendAndRecv(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if initResp.Error != nil {
		t.Fatalf("mcp initialize error: %+v", initResp.Error)
	}
	if _, err := io.WriteString(inW, "{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n"); err != nil {
		t.Fatalf("write initialized notification: %v", err)
	}

	listResp := sendAndRecv(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	listBytes, _ := json.Marshal(listResp.Result)
	var listResult struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(listBytes, &listResult); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	gotTools := make([]string, 0, len(listResult.Tools))
	for _, tool := range listResult.Tools {
		gotTools = append(gotTools, tool.Name)
	}
	slices.Sort(gotTools)
	wantTools := []string{
		"planfi_guide",
		"planfi_household_review",
		"planfi_opportunity_brief",
		"planfi_ops_catalog",
		"planfi_ops_sample",
		"planfi_ops_schema",
		"planfi_run_op",
	}
	if !reflect.DeepEqual(gotTools, wantTools) {
		t.Fatalf("tools/list = %v, want %v", gotTools, wantTools)
	}

	// planfi_household_review == Go HouseholdReview byte-for-byte.
	revResp := sendAndRecv(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"` + familyJourneyAsOf + `"}}}`)
	mcpReview, isErr := decodeMCPToolText[planning.HouseholdReviewResult](t, revResp)
	if isErr {
		t.Fatal("planfi_household_review returned isError=true")
	}
	goReviewJSON, _ := json.Marshal(goReview)
	mcpReviewJSON, _ := json.Marshal(mcpReview)
	if !bytes.Equal(goReviewJSON, mcpReviewJSON) {
		t.Fatalf("MCP planfi_household_review mismatch:\nGo:  %s\nMCP: %s", goReviewJSON, mcpReviewJSON)
	}

	// planfi_opportunity_brief == Go OpportunityBrief byte-for-byte.
	briefResp := sendAndRecv(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_opportunity_brief","arguments":{"asOf":"` + familyJourneyAsOf + `"}}}`)
	mcpBrief, isErr := decodeMCPToolText[planning.OpportunityBriefResult](t, briefResp)
	if isErr {
		t.Fatal("planfi_opportunity_brief returned isError=true")
	}
	mcpBriefJSON, _ := json.Marshal(mcpBrief)
	if !bytes.Equal(goBriefJSON, mcpBriefJSON) {
		t.Fatalf("MCP planfi_opportunity_brief mismatch:\nGo:  %s\nMCP: %s", goBriefJSON, mcpBriefJSON)
	}

	// planfi_run_op: household-state
	stateResp := sendAndRecv(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-state","request":{}}}}`)
	mcpState, isErr := decodeMCPToolText[struct {
		Operation string                  `json:"operation"`
		Result    planning.HouseholdState `json:"result"`
	}](t, stateResp)
	if isErr || mcpState.Operation != "household-state" || mcpState.Result.Digest != beforeState.Digest {
		t.Fatalf("MCP household-state = (%+v, isErr=%v), want digest %q", mcpState, isErr, beforeState.Digest)
	}

	// planfi_run_op: verify-household
	verResp := sendAndRecv(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"verify-household","request":{}}}}`)
	mcpVerify, isErr := decodeMCPToolText[struct {
		Operation string                         `json:"operation"`
		Result    planning.HouseholdVerification `json:"result"`
	}](t, verResp)
	if isErr || !mcpVerify.Result.Valid ||
		mcpVerify.Result.Records["equity_grant"] != 1 ||
		mcpVerify.Result.Records["real_estate_property"] != 1 ||
		mcpVerify.Result.Records["hsa_receipt"] != 1 {
		t.Fatalf("MCP verify-household = (%+v, isErr=%v)", mcpVerify, isErr)
	}

	// planfi_run_op: list-equity-grants
	eqResp := sendAndRecv(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-equity-grants","request":{}}}}`)
	mcpGrants, isErr := decodeMCPToolText[struct {
		Result []planning.EquityGrantRecord `json:"result"`
	}](t, eqResp)
	if isErr || len(mcpGrants.Result) != 1 || mcpGrants.Result[0].Grant.ID != "rsu-2025" {
		t.Fatalf("MCP list-equity-grants = (%+v, isErr=%v), want rsu-2025", mcpGrants, isErr)
	}

	// planfi_run_op: list-real-estate-properties
	reResp := sendAndRecv(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-real-estate-properties","request":{}}}}`)
	mcpProps, isErr := decodeMCPToolText[struct {
		Result []planning.RealEstatePropertyRecord `json:"result"`
	}](t, reResp)
	if isErr || len(mcpProps.Result) != 1 ||
		mcpProps.Result[0].Property.ID != "home-primary" ||
		mcpProps.Result[0].Property.LenderLoanID != "mortgage-home" {
		t.Fatalf("MCP list-real-estate-properties = (%+v, isErr=%v), want home-primary linked to mortgage-home", mcpProps, isErr)
	}

	// planfi_run_op: list-hsa-receipts
	hsaResp := sendAndRecv(`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-hsa-receipts","request":{}}}}`)
	mcpReceipts, isErr := decodeMCPToolText[struct {
		Result []planning.HSAReceiptRecord `json:"result"`
	}](t, hsaResp)
	if isErr || len(mcpReceipts.Result) != 1 || mcpReceipts.Result[0].Receipt.ID != "rx-dental-2026" {
		t.Fatalf("MCP list-hsa-receipts = (%+v, isErr=%v), want rx-dental-2026", mcpReceipts, isErr)
	}

	// planfi_run_op: list-bank-reconciliations
	recResp := sendAndRecv(`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-bank-reconciliations","request":{"destination":"checking"}}}}`)
	mcpRecs, isErr := decodeMCPToolText[struct {
		Result []planning.BankReconciliation `json:"result"`
	}](t, recResp)
	if isErr || len(mcpRecs.Result) != 12 {
		t.Fatalf("MCP list-bank-reconciliations = (len=%d, isErr=%v), want 12", len(mcpRecs.Result), isErr)
	}

	// Negative control: save-entry blocked in read-only mode.
	blockedResp := sendAndRecv(`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-entry","request":{"entry":{"id":"blocked-bill","name":"Blocked","kind":"expense","frequency":"once","startDate":"2026-12-20","amount":{"currency":"USD","amount":"10.00"}}}}}}`)
	blockedPayload, isErr := decodeMCPToolText[struct {
		Code string `json:"code"`
	}](t, blockedResp)
	if !isErr || blockedPayload.Code != "write_not_permitted" {
		t.Fatalf("MCP read-only save-entry = (%+v, isErr=%v), want isError=true code=write_not_permitted", blockedPayload, isErr)
	}

	// Clean EOF shutdown.
	_ = inW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("mcp server error on EOF: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("mcp server did not exit on EOF")
	}

	// Byte-for-byte SQLite immutability and StateSummary digest check.
	sqliteAfterBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes after: %v", err)
	}
	if !bytes.Equal(sqliteBeforeBytes, sqliteAfterBytes) {
		t.Fatal("SQLite file bytes changed during read-only Phase 5/6 surfaces")
	}
	hAfter, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen read-only after Phase 6: %v", err)
	}
	afterState, err := hAfter.StateSummary(ctx)
	_ = hAfter.Close()
	if err != nil {
		t.Fatalf("StateSummary after Phase 6: %v", err)
	}
	if afterState.Digest != beforeState.Digest {
		t.Fatalf("StateSummary digest changed during read-only surfaces: %q != %q", afterState.Digest, beforeState.Digest)
	}
}
