package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestCompareDebtVsInvestCLI(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "household.sqlite")

	// 1. Inline-only CLI call works without creating or opening any household DB.
	unopenedDB := filepath.Join(dir, "never-created.sqlite")
	inlineReq := `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"200.00"},"expectedAnnualReturnBps":700,"capitalGainsTaxRateBps":1500,"inlineLoans":[{"id":"card-high","balance":{"currency":"USD","amount":"5000.00"},"apr":0.24,"minPayment":{"currency":"USD","amount":"150.00"}},{"id":"auto-small","balance":{"currency":"USD","amount":"2000.00"},"apr":0.06,"minPayment":{"currency":"USD","amount":"100.00"}}]}`
	inlineEnv, err := runCLIJSON(t, "", inlineReq, "ops", "compare-debt-vs-invest")
	if err != nil || inlineEnv["ok"] != true {
		t.Fatalf("inline CLI failed: %v %+v", err, inlineEnv)
	}
	if _, statErr := os.Stat(unopenedDB); !os.IsNotExist(statErr) {
		t.Fatalf("unexpected DB file created: %v", statErr)
	}

	// 2. Seed card-high in a temporary SQLite household and verify exact mixed saved+inline parity.
	saveEnv, err := runCLIJSON(t, db, `{"id":"card-high","date":"2026-01-01","principal":{"currency":"USD","amount":"5000.00"}}`, "ops", "save-lender-loan")
	if err != nil || saveEnv["ok"] != true {
		t.Fatalf("save-lender-loan failed: %v %+v", err, saveEnv)
	}
	stateBefore, err := runCLIJSON(t, db, `{}`, "ops", "household-state")
	if err != nil || stateBefore["ok"] != true {
		t.Fatalf("household-state failed: %v", err)
	}

	mixedReq := `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"200.00"},"expectedAnnualReturnBps":700,"capitalGainsTaxRateBps":1500,"savedLoans":[{"loanId":"card-high","apr":0.24,"minPayment":{"currency":"USD","amount":"150.00"}}],"inlineLoans":[{"id":"auto-small","balance":{"currency":"USD","amount":"2000.00"},"apr":0.06,"minPayment":{"currency":"USD","amount":"100.00"}}]}`
	mixedEnv, err := runCLIJSON(t, db, mixedReq, "ops", "compare-debt-vs-invest")
	if err != nil || mixedEnv["ok"] != true {
		t.Fatalf("mixed CLI failed: %v %+v", err, mixedEnv)
	}

	inlineBytes, _ := json.Marshal(inlineEnv["result"])
	mixedBytes, _ := json.Marshal(mixedEnv["result"])
	if string(inlineBytes) != string(mixedBytes) {
		t.Fatalf("CLI mixed vs inline mismatch:\n  inline: %s\n  mixed:  %s", inlineBytes, mixedBytes)
	}

	var report planning.CompareDebtVsInvestReport
	if err := json.Unmarshal(mixedBytes, &report); err != nil {
		t.Fatal(err)
	}
	if report.Status != planning.DebtVsInvestComplete ||
		*report.Winner != planning.DebtVsInvestWinnerPayDebtFirst ||
		report.NetWorthDelta.String() != "2058.58" ||
		report.PayDebtFirst.EndingNetWorth.String() != "18837.12" ||
		report.InvestExtra.EndingNetWorth.String() != "16778.54" {
		t.Fatalf("unexpected CLI report: %+v", report)
	}

	// 3. Deductible mortgage adjacent boundary flips winner via CLI JSON.
	dedReq := `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"300.00"},"expectedAnnualReturnBps":600,"capitalGainsTaxRateBps":1500,"inlineLoans":[{"id":"mortgage","balance":{"currency":"USD","amount":"25000.00"},"apr":0.065,"minPayment":{"currency":"USD","amount":"500.00"},"marginalTaxDeductionRateBps":2400}]}`
	dedEnv, err := runCLIJSON(t, "", dedReq, "ops", "compare-debt-vs-invest")
	if err != nil || dedEnv["ok"] != true {
		t.Fatalf("deductible CLI failed: %v %+v", err, dedEnv)
	}
	dedBytes, _ := json.Marshal(dedEnv["result"])
	var dedReport planning.CompareDebtVsInvestReport
	if err := json.Unmarshal(dedBytes, &dedReport); err != nil {
		t.Fatal(err)
	}
	if *dedReport.Winner != planning.DebtVsInvestWinnerInvestExtra || dedReport.NetWorthDelta.String() != "-79.00" {
		t.Fatalf("deductible mortgage CLI mismatch: %+v", dedReport)
	}

	// 4. Invalid inputs return exit error, structured code/pointer, and leave household state untouched.
	badMissing := `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"200.00"},"expectedAnnualReturnBps":700,"capitalGainsTaxRateBps":1500,"savedLoans":[{"loanId":"card-high","apr":0.24,"minPayment":{"currency":"USD","amount":"150.00"}},{"loanId":"missing-loan","apr":0.10,"minPayment":{"currency":"USD","amount":"50.00"}}]}`
	badEnv, err := runCLIJSON(t, db, badMissing, "ops", "compare-debt-vs-invest")
	if err == nil || badEnv["ok"] != false {
		t.Fatalf("expected failure for missing saved loan, got %v %+v", err, badEnv)
	}
	errObj := badEnv["error"].(map[string]any)
	if errObj["code"] != "not_found" || errObj["pointer"] != "/savedLoans/1/loanId" {
		t.Fatalf("unexpected missing error: %+v", errObj)
	}

	badDed := `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"0.00"},"expectedAnnualReturnBps":700,"capitalGainsTaxRateBps":1500,"inlineLoans":[{"id":"auto","balance":{"currency":"USD","amount":"2000.00"},"apr":0.06,"minPayment":{"currency":"USD","amount":"100.00"},"marginalTaxDeductionRateBps":12000}]}`
	dedErrEnv, err := runCLIJSON(t, db, badDed, "ops", "compare-debt-vs-invest")
	if err == nil || dedErrEnv["ok"] != false {
		t.Fatalf("expected failure for bad marginalTaxDeductionRateBps, got %v %+v", err, dedErrEnv)
	}
	dedErr := dedErrEnv["error"].(map[string]any)
	if dedErr["code"] != "invalid_input" || dedErr["pointer"] != "/inlineLoans/0/marginalTaxDeductionRateBps" {
		t.Fatalf("unexpected deduction error: %+v", dedErr)
	}

	stateAfter, err := runCLIJSON(t, db, `{}`, "ops", "household-state")
	if err != nil || stateAfter["ok"] != true {
		t.Fatalf("household-state after failed reads failed: %v", err)
	}
	beforeBytes, _ := json.Marshal(stateBefore["result"])
	afterBytes, _ := json.Marshal(stateAfter["result"])
	if string(beforeBytes) != string(afterBytes) {
		t.Fatalf("household state changed after failed compare-debt-vs-invest:\n  before: %s\n  after:  %s", beforeBytes, afterBytes)
	}
}
