package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
)

func runCLIJSON(t *testing.T, db, input string, args ...string) (map[string]any, error) {
	t.Helper()
	full := []string{"--json"}
	if db != "" {
		full = append(full, "--db", db)
	}
	full = append(full, args...)
	var out bytes.Buffer
	err := (cli.Config{}).Run(t.Context(), full, strings.NewReader(input), &out)
	var env map[string]any
	if uerr := json.Unmarshal(out.Bytes(), &env); uerr != nil {
		t.Fatalf("invalid JSON envelope (%v): %s", uerr, out.String())
	}
	return env, err
}

func TestCompareDebtPayoffCLI(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "household.sqlite")

	// 1. Inline-only CLI call works without opening any household DB.
	unopenedDB := filepath.Join(dir, "never-created.sqlite")
	inlineReq := `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"200.00"},"inlineLoans":[{"id":"card-high","balance":{"currency":"USD","amount":"5000.00"},"apr":0.24,"minPayment":{"currency":"USD","amount":"150.00"}},{"id":"auto-small","balance":{"currency":"USD","amount":"2000.00"},"apr":0.06,"minPayment":{"currency":"USD","amount":"100.00"}}]}`
	inlineEnv, err := runCLIJSON(t, "", inlineReq, "ops", "compare-debt-payoff")
	if err != nil || inlineEnv["ok"] != true {
		t.Fatalf("inline CLI failed: %v %+v", err, inlineEnv)
	}
	if _, statErr := os.Stat(unopenedDB); !os.IsNotExist(statErr) {
		t.Fatalf("unexpected DB file created: %v", statErr)
	}

	// 2. Seed card-high in a temporary SQLite household and run mixed saved + inline AC1 request.
	saveEnv, err := runCLIJSON(t, db, `{"id":"card-high","date":"2026-01-01","principal":{"currency":"USD","amount":"5000.00"}}`, "ops", "save-lender-loan")
	if err != nil || saveEnv["ok"] != true {
		t.Fatalf("save-lender-loan failed: %v %+v", err, saveEnv)
	}
	stateBefore, err := runCLIJSON(t, db, `{}`, "ops", "household-state")
	if err != nil || stateBefore["ok"] != true {
		t.Fatalf("household-state failed: %v", err)
	}

	mixedReq := `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"200.00"},"savedLoans":[{"loanId":"card-high","apr":0.24,"minPayment":{"currency":"USD","amount":"150.00"}}],"inlineLoans":[{"id":"auto-small","balance":{"currency":"USD","amount":"2000.00"},"apr":0.06,"minPayment":{"currency":"USD","amount":"100.00"}}]}`
	mixedEnv, err := runCLIJSON(t, db, mixedReq, "ops", "compare-debt-payoff")
	if err != nil || mixedEnv["ok"] != true {
		t.Fatalf("mixed CLI failed: %v %+v", err, mixedEnv)
	}

	// Verify exact parity between saved+inline CLI and inline-only CLI.
	inlineBytes, _ := json.Marshal(inlineEnv["result"])
	mixedBytes, _ := json.Marshal(mixedEnv["result"])
	if string(inlineBytes) != string(mixedBytes) {
		t.Fatalf("CLI mixed vs inline mismatch:\n  inline: %s\n  mixed:  %s", inlineBytes, mixedBytes)
	}

	var report planning.CompareDebtPayoffReport
	if err := json.Unmarshal(mixedBytes, &report); err != nil {
		t.Fatal(err)
	}
	if report.Baseline.TotalInterestPaid.String() != "3434.68" ||
		report.Avalanche.TotalInterestPaid.String() != "1056.26" ||
		report.Snowball.TotalInterestPaid.String() != "1307.37" ||
		report.Baseline.InterestSavedVsBaseline.String() != "0.00" ||
		*report.Baseline.MonthsSavedVsBaseline != 0 ||
		report.Avalanche.InterestSavedVsBaseline.String() != "2378.42" ||
		*report.Avalanche.MonthsSavedVsBaseline != 38 ||
		report.Snowball.InterestSavedVsBaseline.String() != "2127.31" ||
		*report.Snowball.MonthsSavedVsBaseline != 37 {
		t.Fatalf("AC1 CLI mismatch: %+v", report)
	}

	// 3. Invalid second row returns exit error, structured error code & pointer, and leaves household state intact.
	badSecondRow := `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"200.00"},"savedLoans":[{"loanId":"card-high","apr":0.24,"minPayment":{"currency":"USD","amount":"150.00"}},{"loanId":"missing-loan","apr":0.10,"minPayment":{"currency":"USD","amount":"50.00"}}]}`
	badEnv, err := runCLIJSON(t, db, badSecondRow, "ops", "compare-debt-payoff")
	if err == nil || badEnv["ok"] != false {
		t.Fatalf("expected failure for missing second row, got %v %+v", err, badEnv)
	}
	errObj := badEnv["error"].(map[string]any)
	if errObj["code"] != "not_found" || errObj["pointer"] != "/savedLoans/1/loanId" {
		t.Fatalf("unexpected missing error: %+v", errObj)
	}

	badPrecision := `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"0.00"},"savedLoans":[{"loanId":"card-high","apr":0.24,"minPayment":{"currency":"USD","amount":"150.00"}}],"inlineLoans":[{"id":"auto-small","balance":{"currency":"USD","amount":"2000.00"},"apr":0.0612501,"minPayment":{"currency":"USD","amount":"100.00"}}]}`
	precEnv, err := runCLIJSON(t, db, badPrecision, "ops", "compare-debt-payoff")
	if err == nil || precEnv["ok"] != false {
		t.Fatalf("expected failure for bad APR precision, got %v %+v", err, precEnv)
	}
	precErr := precEnv["error"].(map[string]any)
	if precErr["code"] != "invalid_input" || precErr["pointer"] != "/inlineLoans/0/apr" {
		t.Fatalf("unexpected precision error: %+v", precErr)
	}

	stateAfter, err := runCLIJSON(t, db, `{}`, "ops", "household-state")
	if err != nil || stateAfter["ok"] != true {
		t.Fatalf("household-state after failed reads failed: %v", err)
	}
	beforeBytes, _ := json.Marshal(stateBefore["result"])
	afterBytes, _ := json.Marshal(stateAfter["result"])
	if string(beforeBytes) != string(afterBytes) {
		t.Fatalf("household state changed after failed compare-debt-payoff:\n  before: %s\n  after:  %s", beforeBytes, afterBytes)
	}

	// 4. AC5 legacy calculator regression check: ops calculate debt-payoff preserves $1,056.25 / $1,307.36.
	legacyReq := `{"calculator":"debt-payoff","input":{"debts":[{"name":"card-high","balance":5000,"rate":0.24,"min_payment":150},{"name":"auto-small","balance":2000,"rate":0.06,"min_payment":100}],"extraMonthlyPayment":200}}`
	legacyEnv, err := runCLIJSON(t, "", legacyReq, "ops", "calculate")
	if err != nil || legacyEnv["ok"] != true {
		t.Fatalf("legacy calculate debt-payoff failed: %v %+v", err, legacyEnv)
	}
	legacyResult := legacyEnv["result"].(map[string]any)["output"].(map[string]any)
	avLegacy := legacyResult["avalanche"].(map[string]any)
	sbLegacy := legacyResult["snowball"].(map[string]any)
	if avLegacy["total_interest_paid"] != 1056.25 || sbLegacy["total_interest_paid"] != 1307.36 {
		t.Fatalf("legacy debt-payoff regression: avalanche=%v snowball=%v", avLegacy["total_interest_paid"], sbLegacy["total_interest_paid"])
	}

	// 5. Custom order + deferred-interest cliff + lump-sum windfall CLI round-trip and v1 omission check.
	if _, hasCustom := mixedEnv["result"].(map[string]any)["custom"]; hasCustom {
		t.Fatalf("v1 response without customOrder must omit custom field: %s", mixedBytes)
	}
	customReq := `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"400.00"},"customOrder":["store-promo","card-small-high"],"inlineLoans":[{"id":"card-small-high","balance":{"currency":"USD","amount":"1000.00"},"apr":0.24,"minPayment":{"currency":"USD","amount":"50.00"}},{"id":"store-promo","balance":{"currency":"USD","amount":"1500.00"},"apr":0,"minPayment":{"currency":"USD","amount":"100.00"},"promo":{"postPromoApr":0.2999,"promoEndMonth":"2026-04","deferredInterest":true}}]}`
	customEnv, err := runCLIJSON(t, "", customReq, "ops", "compare-debt-payoff")
	if err != nil || customEnv["ok"] != true {
		t.Fatalf("custom CLI failed: %v %+v", err, customEnv)
	}
	customBytes, _ := json.Marshal(customEnv["result"])
	var customRep planning.CompareDebtPayoffReport
	if err := json.Unmarshal(customBytes, &customRep); err != nil {
		t.Fatal(err)
	}
	if customRep.Custom == nil ||
		customRep.Avalanche.TotalInterestPaid.String() != "175.31" ||
		customRep.Snowball.TotalInterestPaid.String() != "175.31" ||
		customRep.Custom.TotalInterestPaid.String() != "83.88" {
		t.Fatalf("custom deferred-interest cliff CLI mismatch: %+v", customRep)
	}

	badCustomReq := `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"100.00"},"customOrder":["unknown-id"],"inlineLoans":[{"id":"a","balance":{"currency":"USD","amount":"100.00"},"apr":0,"minPayment":{"currency":"USD","amount":"10.00"}}]}`
	badCustomEnv, err := runCLIJSON(t, "", badCustomReq, "ops", "compare-debt-payoff")
	if err == nil || badCustomEnv["ok"] != false {
		t.Fatalf("expected error for unknown customOrder ID, got %v %+v", err, badCustomEnv)
	}
	badCustomErr := badCustomEnv["error"].(map[string]any)
	if badCustomErr["code"] != "invalid_input" || badCustomErr["pointer"] != "/customOrder/0" {
		t.Fatalf("unexpected customOrder error: %+v", badCustomErr)
	}
}
