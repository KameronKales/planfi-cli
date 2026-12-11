package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMortgageRefinanceWire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "compare-mortgage-refinance"

	// Verify discovery in loans domain with read access.
	catOut := c.must("", "--json", "ops", "catalog", "-domain", "loans")
	var catEnv struct {
		OK     bool `json:"ok"`
		Result []struct {
			Name            string `json:"name"`
			Domain          string `json:"domain"`
			HouseholdAccess string `json:"householdAccess"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(catOut), &catEnv); err != nil {
		t.Fatal(err)
	}
	foundOp := false
	for _, entry := range catEnv.Result {
		if entry.Name == name && entry.Domain == "loans" && entry.HouseholdAccess == "read" {
			foundOp = true
		}
	}
	if !foundOp {
		t.Fatalf("missing %s in loans catalog: %s", name, catOut)
	}

	// AC3: Inline call with --db inside a nonexistent directory succeeds without creating it.
	missingDir := filepath.Join(c.dir, "never-created-dir")
	nonexistentDB := filepath.Join(missingDir, "household.sqlite")
	sample := c.must("", "ops", "sample", name)

	type refiEnvelope struct {
		APIVersion int  `json:"apiVersion"`
		OK         bool `json:"ok"`
		Result     struct {
			AsOf              string `json:"asOf"`
			ClosingCostMode   string `json:"closingCostMode"`
			Status            string `json:"status"`
			RecordedPrincipal struct {
				Status string `json:"status"`
				Value  *struct {
					Currency string `json:"currency"`
					Amount   string `json:"amount"`
				} `json:"value"`
			} `json:"recordedPrincipal"`
			Reasons                []string `json:"reasons"`
			Missing                []string `json:"missing"`
			CashFlowBreakEvenMonth *int     `json:"cashFlowBreakEvenMonth"`
			NetWorthBreakEvenMonth *int     `json:"netWorthBreakEvenMonth"`
			NetWorthReversalMonth  *int     `json:"netWorthReversalMonth"`
			NPVBreakEvenMonth      *int     `json:"npvBreakEvenMonth"`
			NPVReversalMonth       *int     `json:"npvReversalMonth"`
			Keep                   *struct {
				MonthlyPI       struct{ Amount string } `json:"monthlyPI"`
				PayoffMonth     int                     `json:"payoffMonth"`
				TotalInterest   struct{ Amount string } `json:"totalInterest"`
				TotalPMI        struct{ Amount string } `json:"totalPMI"`
				TotalCashOutlay struct{ Amount string } `json:"totalCashOutlay"`
			} `json:"keep"`
			Refinance *struct {
				MonthlyPI       struct{ Amount string } `json:"monthlyPI"`
				PayoffMonth     int                     `json:"payoffMonth"`
				TotalCashOutlay struct{ Amount string } `json:"totalCashOutlay"`
			} `json:"refinance"`
			AtHorizon *struct {
				Month                       int                      `json:"month"`
				KeepCashOutlay              struct{ Amount string }  `json:"keepCashOutlay"`
				RefinanceCashOutlay         struct{ Amount string }  `json:"refinanceCashOutlay"`
				KeepRemainingPrincipal      struct{ Amount string }  `json:"keepRemainingPrincipal"`
				RefinanceRemainingPrincipal struct{ Amount string }  `json:"refinanceRemainingPrincipal"`
				CashFlowSavings             struct{ Amount string }  `json:"cashFlowSavings"`
				NetWorthSavings             struct{ Amount string }  `json:"netWorthSavings"`
				NPVSavings                  *struct{ Amount string } `json:"npvSavings"`
			} `json:"atHorizon"`
			AtOldPayoff *struct {
				Month           int                      `json:"month"`
				NetWorthSavings struct{ Amount string }  `json:"netWorthSavings"`
				NPVSavings      *struct{ Amount string } `json:"npvSavings"`
			} `json:"atOldPayoff"`
			AtFullPayoff *struct {
				Month           int                      `json:"month"`
				NetWorthSavings struct{ Amount string }  `json:"netWorthSavings"`
				NPVSavings      *struct{ Amount string } `json:"npvSavings"`
			} `json:"atFullPayoff"`
		} `json:"result"`
	}

	out := c.must(sample, "--db", nonexistentDB, "--json", "ops", name)
	if _, err := os.Stat(missingDir); !os.IsNotExist(err) {
		t.Fatalf("inline refinance call created nonexistent --db parent directory: %v", err)
	}
	var env refiEnvelope
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	if env.APIVersion != 1 || !env.OK || env.Result.Status != "complete" || env.Result.RecordedPrincipal.Status != "unknown" {
		t.Fatalf("unexpected sample response: %s", out)
	}
	if env.Result.Keep.MonthlyPI.Amount != "2230.27" || env.Result.Refinance.MonthlyPI.Amount != "1750.72" ||
		*env.Result.CashFlowBreakEvenMonth != 13 || *env.Result.NetWorthBreakEvenMonth != 21 || *env.Result.NetWorthReversalMonth != 239 ||
		env.Result.AtHorizon.NetWorthSavings.Amount != "10102.58" ||
		env.Result.AtOldPayoff.NetWorthSavings.Amount != "-13859.98" ||
		env.Result.AtFullPayoff.NetWorthSavings.Amount != "-47465.15" {
		t.Fatalf("sample AC1 numbers mismatch: %s", out)
	}
	if strings.Contains(out, `"npvSavings"`) || strings.Contains(out, `"npvBreakEvenMonth"`) || strings.Contains(out, `"npvReversalMonth"`) {
		t.Fatalf("omitted annualOpportunityRate must not emit NPV keys: %s", out)
	}

	// NPV discounting via CLI JSON: r=0 matches netWorthSavings exactly; r=0.05 matches independent derivation.
	var qNPV0 map[string]any
	if err := json.Unmarshal([]byte(sample), &qNPV0); err != nil {
		t.Fatal(err)
	}
	qNPV0["annualOpportunityRate"] = 0
	rawNPV0, _ := json.Marshal(qNPV0)
	outNPV0 := c.must(string(rawNPV0), "--db", nonexistentDB, "--json", "ops", name)
	var envNPV0 refiEnvelope
	if err := json.Unmarshal([]byte(outNPV0), &envNPV0); err != nil {
		t.Fatal(err)
	}
	if !envNPV0.OK || envNPV0.Result.Status != "complete" ||
		envNPV0.Result.NPVBreakEvenMonth == nil || *envNPV0.Result.NPVBreakEvenMonth != 21 ||
		envNPV0.Result.NPVReversalMonth == nil || *envNPV0.Result.NPVReversalMonth != 239 ||
		envNPV0.Result.AtHorizon.NPVSavings == nil || envNPV0.Result.AtHorizon.NPVSavings.Amount != "10102.58" ||
		envNPV0.Result.AtOldPayoff.NPVSavings == nil || envNPV0.Result.AtOldPayoff.NPVSavings.Amount != "-13859.98" ||
		envNPV0.Result.AtFullPayoff.NPVSavings == nil || envNPV0.Result.AtFullPayoff.NPVSavings.Amount != "-47465.15" {
		t.Fatalf("r=0 NPV CLI mismatch: %s", outNPV0)
	}

	var qNPV5 map[string]any
	if err := json.Unmarshal([]byte(sample), &qNPV5); err != nil {
		t.Fatal(err)
	}
	qNPV5["annualOpportunityRate"] = 0.05
	rawNPV5, _ := json.Marshal(qNPV5)
	outNPV5 := c.must(string(rawNPV5), "--db", nonexistentDB, "--json", "ops", name)
	if !strings.Contains(outNPV5, `"npvReversalMonth":null`) {
		t.Fatalf("expected explicit null npvReversalMonth at r=0.05: %s", outNPV5)
	}
	var envNPV5 refiEnvelope
	if err := json.Unmarshal([]byte(outNPV5), &envNPV5); err != nil {
		t.Fatal(err)
	}
	if !envNPV5.OK || envNPV5.Result.Status != "complete" ||
		envNPV5.Result.NPVBreakEvenMonth == nil || *envNPV5.Result.NPVBreakEvenMonth != 21 ||
		envNPV5.Result.NPVReversalMonth != nil ||
		envNPV5.Result.AtHorizon.NPVSavings == nil || envNPV5.Result.AtHorizon.NPVSavings.Amount != "9552.73" ||
		envNPV5.Result.AtOldPayoff.NPVSavings == nil || envNPV5.Result.AtOldPayoff.NPVSavings.Amount != "25502.87" ||
		envNPV5.Result.AtFullPayoff.NPVSavings == nil || envNPV5.Result.AtFullPayoff.NPVSavings.Amount != "23997.35" {
		t.Fatalf("r=0.05 NPV CLI mismatch: %s", outNPV5)
	}

	// AC1 Quote 3 (15y upfront: null reversal explicitly emitted).
	var q15 map[string]any
	if err := json.Unmarshal([]byte(sample), &q15); err != nil {
		t.Fatal(err)
	}
	q15["newAnnualRate"] = 0.0525
	q15["newTermMonths"] = 180
	raw15, _ := json.Marshal(q15)
	out15 := c.must(string(raw15), "--db", nonexistentDB, "--json", "ops", name)
	if !strings.Contains(out15, `"netWorthReversalMonth":null`) {
		t.Fatalf("expected explicit null netWorthReversalMonth in JSON: %s", out15)
	}
	var env15 refiEnvelope
	if err := json.Unmarshal([]byte(out15), &env15); err != nil {
		t.Fatal(err)
	}
	if env15.Result.Refinance.MonthlyPI.Amount != "2411.63" || *env15.Result.CashFlowBreakEvenMonth != 198 || *env15.Result.NetWorthBreakEvenMonth != 14 || env15.Result.NetWorthReversalMonth != nil || env15.Result.AtFullPayoff.NetWorthSavings.Amount != "148698.53" {
		t.Fatalf("15y AC1 mismatch: %s", out15)
	}

	// AC4: Status recovery via CLI (insufficient_input and unsupported exit 0 with ok:true and withhold savings).
	var qMissing map[string]any
	_ = json.Unmarshal([]byte(sample), &qMissing)
	delete(qMissing, "newPMI")
	rawMissing, _ := json.Marshal(qMissing)
	outMissing := c.must(string(rawMissing), "--db", nonexistentDB, "--json", "ops", name)
	var envMissing refiEnvelope
	_ = json.Unmarshal([]byte(outMissing), &envMissing)
	if !envMissing.OK || envMissing.Result.Status != "insufficient_input" || !slices.Equal(envMissing.Result.Missing, []string{"/newPMI"}) || envMissing.Result.Keep != nil || strings.Contains(outMissing, `"atHorizon"`) {
		t.Fatalf("unexpected insufficient_input response: %s", outMissing)
	}

	var qUnsup map[string]any
	_ = json.Unmarshal([]byte(sample), &qUnsup)
	qUnsup["specialCircumstances"] = []string{"cash_out"}
	rawUnsup, _ := json.Marshal(qUnsup)
	outUnsup := c.must(string(rawUnsup), "--db", nonexistentDB, "--json", "ops", name)
	var envUnsup refiEnvelope
	_ = json.Unmarshal([]byte(outUnsup), &envUnsup)
	if !envUnsup.OK || envUnsup.Result.Status != "unsupported" || !slices.Equal(envUnsup.Result.Reasons, []string{"cash_out"}) || envUnsup.Result.Keep != nil || strings.Contains(outUnsup, `"cashFlowBreakEvenMonth"`) {
		t.Fatalf("unexpected unsupported response: %s", outUnsup)
	}

	// AC4: Malformed requests exit 1 with ok:false, invalid_input, and RFC 6901 pointer.
	baseTrim := strings.TrimSpace(sample)
	baseOpen := baseTrim[:len(baseTrim)-1]
	badCLI := []struct {
		name    string
		body    string
		pointer string
	}{
		{"3-decimal fee", strings.Replace(sample, `"5000.00"`, `"5000.001"`, 1), "/closingCosts/amount"},
		{"unsupported currency", strings.Replace(sample, `"USD"`, `"EUR"`, 1), "/currentBalance/currency"},
		{"rate off-grid", strings.Replace(sample, `0.0575`, `0.0575001`, 1), "/newAnnualRate"},
		{"negative term", strings.Replace(sample, `360`, `-12`, 1), "/newTermMonths"},
		{"duplicate source", baseOpen + `,"loanId":"birch"}`, ""},
		{"unknown election", baseOpen + `,"specialCircumstances":["heloc"]}`, "/specialCircumstances/0"},
		{"unknown field", baseOpen + `,"extra":true}`, "/extra"},
		{"null horizon", strings.Replace(baseTrim, `"horizonMonths":60`, `"horizonMonths":null`, 1), "/horizonMonths"},
		{"negative opportunity rate", baseOpen + `,"annualOpportunityRate":-0.01}`, "/annualOpportunityRate"},
		{"opportunity rate above 1", baseOpen + `,"annualOpportunityRate":1.01}`, "/annualOpportunityRate"},
		{"opportunity rate off-grid", baseOpen + `,"annualOpportunityRate":0.0500001}`, "/annualOpportunityRate"},
		{"null opportunity rate", baseOpen + `,"annualOpportunityRate":null}`, "/annualOpportunityRate"},
	}
	for _, tc := range badCLI {
		outBad, err := c.call(tc.body, "--db", nonexistentDB, "--json", "ops", name)
		var e envelope
		if err == nil || json.Unmarshal([]byte(outBad), &e) != nil || e.OK || e.Error == nil || e.Error.Code != "invalid_input" {
			t.Errorf("%s: want invalid_input exit 1, got %s (%v)", tc.name, outBad, err)
			continue
		}
		if tc.pointer != "" && e.Error.Pointer != tc.pointer {
			t.Errorf("%s: want pointer %q, got %q (%s)", tc.name, tc.pointer, e.Error.Pointer, outBad)
		}
	}

	// AC3: Saved lender loan read and standalone parity over real SQLite CLI commands.
	db := filepath.Join(c.dir, "saved.sqlite")
	saveLoanOut := c.must(`{"id":"birch","date":"2026-01-01","principal":{"currency":"USD","amount":"300100.07"},"openingEscrow":{"currency":"USD","amount":"777.77"}}`, "--db", db, "--json", "ops", "save-lender-loan")
	var savedLoanEnv struct {
		Result struct {
			Revision string `json:"revision"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(saveLoanOut), &savedLoanEnv); err != nil {
		t.Fatal(err)
	}
	pJanOut := c.must(`{"destination":"checking","id":"pay-jan","date":"2026-01-31","payee":"Servicer","amount":{"currency":"USD","amount":"-125.50"}}`, "--db", db, "--json", "ops", "save-manual-posting")
	var postJan struct {
		Result struct {
			FITID    string `json:"fitId"`
			Revision string `json:"revision"`
		} `json:"result"`
	}
	_ = json.Unmarshal([]byte(pJanOut), &postJan)
	payJanReq, _ := json.Marshal(map[string]any{
		"loanId":      "birch",
		"destination": "checking",
		"fitId":       postJan.Result.FITID,
		"revision":    postJan.Result.Revision,
		"principal":   map[string]any{"currency": "USD", "amount": "100.00"},
		"interest":    map[string]any{"currency": "USD", "amount": "20.00"},
		"escrow":      map[string]any{"currency": "USD", "amount": "5.50"},
	})
	c.must(string(payJanReq), "--db", db, "--json", "ops", "record-loan-payment")

	pFebOut := c.must(`{"destination":"checking","id":"pay-feb","date":"2026-02-01","payee":"Servicer","amount":{"currency":"USD","amount":"-125.50"}}`, "--db", db, "--json", "ops", "save-manual-posting")
	var postFeb struct {
		Result struct {
			FITID    string `json:"fitId"`
			Revision string `json:"revision"`
		} `json:"result"`
	}
	_ = json.Unmarshal([]byte(pFebOut), &postFeb)
	payFebReq, _ := json.Marshal(map[string]any{
		"loanId":      "birch",
		"destination": "checking",
		"fitId":       postFeb.Result.FITID,
		"revision":    postFeb.Result.Revision,
		"principal":   map[string]any{"currency": "USD", "amount": "100.00"},
		"interest":    map[string]any{"currency": "USD", "amount": "20.00"},
		"escrow":      map[string]any{"currency": "USD", "amount": "5.50"},
	})
	c.must(string(payFebReq), "--db", db, "--json", "ops", "record-loan-payment")

	// Saved refinance call vs inline $300,000.07 call.
	var qSaved map[string]any
	_ = json.Unmarshal([]byte(sample), &qSaved)
	delete(qSaved, "currentBalance")
	qSaved["loanId"] = "birch"
	rawSaved, _ := json.Marshal(qSaved)
	savedOut := c.must(string(rawSaved), "--db", db, "--json", "ops", name)
	var savedEnv refiEnvelope
	_ = json.Unmarshal([]byte(savedOut), &savedEnv)
	if !savedEnv.OK || savedEnv.Result.Status != "complete" || savedEnv.Result.RecordedPrincipal.Status != "known" || savedEnv.Result.RecordedPrincipal.Value == nil || savedEnv.Result.RecordedPrincipal.Value.Amount != "300000.07" {
		t.Fatalf("unexpected saved refinance response: %s", savedOut)
	}

	var qInlineParity map[string]any
	_ = json.Unmarshal([]byte(sample), &qInlineParity)
	qInlineParity["currentBalance"] = map[string]any{"currency": "USD", "amount": "300000.07"}
	rawInlineParity, _ := json.Marshal(qInlineParity)
	inlineOut := c.must(string(rawInlineParity), "--db", nonexistentDB, "--json", "ops", name)
	var inlineEnv refiEnvelope
	_ = json.Unmarshal([]byte(inlineOut), &inlineEnv)
	if savedEnv.Result.AtHorizon.NetWorthSavings.Amount != inlineEnv.Result.AtHorizon.NetWorthSavings.Amount ||
		savedEnv.Result.AtOldPayoff.NetWorthSavings.Amount != inlineEnv.Result.AtOldPayoff.NetWorthSavings.Amount ||
		savedEnv.Result.AtFullPayoff.NetWorthSavings.Amount != inlineEnv.Result.AtFullPayoff.NetWorthSavings.Amount ||
		savedEnv.Result.Keep.TotalCashOutlay.Amount != inlineEnv.Result.Keep.TotalCashOutlay.Amount ||
		savedEnv.Result.Refinance.TotalCashOutlay.Amount != inlineEnv.Result.Refinance.TotalCashOutlay.Amount {
		t.Fatalf("saved vs inline CLI parity failed:\nsaved=%s\ninline=%s", savedOut, inlineOut)
	}

	// Missing saved loan returns not_found.
	qSaved["loanId"] = "nonexistent"
	rawNotFound, _ := json.Marshal(qSaved)
	nfOut, nfErr := c.call(string(rawNotFound), "--db", db, "--json", "ops", name)
	var nfEnv envelope
	if nfErr == nil || json.Unmarshal([]byte(nfOut), &nfEnv) != nil || nfEnv.OK || nfEnv.Error == nil || nfEnv.Error.Code != "not_found" {
		t.Fatalf("expected not_found for missing loanId, got %s (%v)", nfOut, nfErr)
	}

	// Archived loan returns invalid_input at /loanId.
	archReq, _ := json.Marshal(map[string]any{"id": "birch", "revision": savedLoanEnv.Result.Revision})
	c.must(string(archReq), "--db", db, "--json", "ops", "archive-lender-loan")
	archOut, archErr := c.call(string(rawSaved), "--db", db, "--json", "ops", name)
	var archEnv envelope
	if archErr == nil || json.Unmarshal([]byte(archOut), &archEnv) != nil || archEnv.OK || archEnv.Error == nil || archEnv.Error.Code != "invalid_input" || archEnv.Error.Pointer != "/loanId" {
		t.Fatalf("expected invalid_input at /loanId for archived loan, got %s (%v)", archOut, archErr)
	}
}

func TestMortgageRefinanceCashOutAndHPA78Wire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "compare-mortgage-refinance"
	nonexistentDB := filepath.Join(c.dir, "never-created", "household.sqlite")
	sample := c.must("", "ops", "sample", name)

	type extendedEnvelope struct {
		APIVersion int  `json:"apiVersion"`
		OK         bool `json:"ok"`
		Result     struct {
			Status              string                   `json:"status"`
			Missing             []string                 `json:"missing"`
			NetCashProceeds     *struct{ Amount string } `json:"netCashProceeds"`
			NewLtvBps           *int                     `json:"newLtvBps"`
			DerivedNewPMIMonths *int                     `json:"derivedNewPmiMonths"`
			Refinance           *struct {
				OpeningPrincipal struct{ Amount string } `json:"openingPrincipal"`
				UpfrontCashCost  struct{ Amount string } `json:"upfrontCashCost"`
				MonthlyPI        struct{ Amount string } `json:"monthlyPI"`
				TotalPMI         struct{ Amount string } `json:"totalPMI"`
			} `json:"refinance"`
			AtHorizon *struct {
				Month           int                     `json:"month"`
				CashFlowSavings struct{ Amount string } `json:"cashFlowSavings"`
				NetWorthSavings struct{ Amount string } `json:"netWorthSavings"`
			} `json:"atHorizon"`
		} `json:"result"`
	}

	// Backward compatibility: default sample emits none of the new optional keys.
	sampleOut := c.must(sample, "--db", nonexistentDB, "--json", "ops", name)
	for _, key := range []string{`"netCashProceeds"`, `"newLtvBps"`, `"derivedNewPmiMonths"`} {
		if strings.Contains(sampleOut, key) {
			t.Fatalf("default sample unexpectedly emitted %s: %s", key, sampleOut)
		}
	}

	// $50k cash-out + $400k appraisedValue + hpa_78_scheduled over CLI wire (omitting newPMI.months).
	var qCashOut map[string]any
	if err := json.Unmarshal([]byte(sample), &qCashOut); err != nil {
		t.Fatal(err)
	}
	qCashOut["cashOutAmount"] = map[string]any{"currency": "USD", "amount": "50000.00"}
	qCashOut["appraisedValue"] = map[string]any{"currency": "USD", "amount": "400000.00"}
	qCashOut["pmiDropRule"] = "hpa_78_scheduled"
	qCashOut["newPMI"] = map[string]any{"monthly": map[string]any{"currency": "USD", "amount": "180.00"}}
	qCashOut["horizonMonths"] = 0
	rawCashOut, _ := json.Marshal(qCashOut)
	outCashOut := c.must(string(rawCashOut), "--db", nonexistentDB, "--json", "ops", name)
	var envCashOut extendedEnvelope
	if err := json.Unmarshal([]byte(outCashOut), &envCashOut); err != nil {
		t.Fatal(err)
	}
	if !envCashOut.OK || envCashOut.Result.Status != "complete" ||
		envCashOut.Result.NetCashProceeds == nil || envCashOut.Result.NetCashProceeds.Amount != "44000.00" ||
		envCashOut.Result.NewLtvBps == nil || *envCashOut.Result.NewLtvBps != 8750 ||
		envCashOut.Result.DerivedNewPMIMonths == nil || *envCashOut.Result.DerivedNewPMIMonths != 84 ||
		envCashOut.Result.Refinance.OpeningPrincipal.Amount != "350000.00" ||
		envCashOut.Result.Refinance.TotalPMI.Amount != "15120.00" ||
		envCashOut.Result.AtHorizon.NetWorthSavings.Amount != "-6000.00" {
		t.Fatalf("unexpected CLI cash-out + HPA response: %s", outCashOut)
	}

	// 80.00% LTV boundary with hpa_78_scheduled and omitted newPMI -> complete with 0 PMI months.
	var q80 map[string]any
	_ = json.Unmarshal([]byte(sample), &q80)
	q80["currentBalance"] = map[string]any{"currency": "USD", "amount": "320000.00"}
	q80["appraisedValue"] = map[string]any{"currency": "USD", "amount": "400000.00"}
	q80["pmiDropRule"] = "hpa_78_scheduled"
	delete(q80, "newPMI")
	raw80, _ := json.Marshal(q80)
	out80 := c.must(string(raw80), "--db", nonexistentDB, "--json", "ops", name)
	var env80 extendedEnvelope
	_ = json.Unmarshal([]byte(out80), &env80)
	if !env80.OK || env80.Result.Status != "complete" ||
		env80.Result.NewLtvBps == nil || *env80.Result.NewLtvBps != 8000 ||
		env80.Result.DerivedNewPMIMonths == nil || *env80.Result.DerivedNewPMIMonths != 0 ||
		env80.Result.Refinance.TotalPMI.Amount != "0.00" {
		t.Fatalf("unexpected CLI 80.00%% LTV response: %s", out80)
	}

	// 80.01% LTV boundary with omitted newPMI -> insufficient_input at /newPMI.
	q80["currentBalance"] = map[string]any{"currency": "USD", "amount": "320040.00"}
	raw8001, _ := json.Marshal(q80)
	out8001 := c.must(string(raw8001), "--db", nonexistentDB, "--json", "ops", name)
	var env8001 extendedEnvelope
	_ = json.Unmarshal([]byte(out8001), &env8001)
	if !env8001.OK || env8001.Result.Status != "insufficient_input" || !slices.Equal(env8001.Result.Missing, []string{"/newPMI"}) {
		t.Fatalf("expected insufficient_input for 80.01%% LTV without newPMI: %s", out8001)
	}

	// Saved lender loan + cash-out + HPA 78% parity on non-round balance $300,000.07.
	db := filepath.Join(c.dir, "cashout.sqlite")
	c.must(`{"id":"cedar","date":"2026-01-01","principal":{"currency":"USD","amount":"300000.07"}}`, "--db", db, "--json", "ops", "save-lender-loan")
	qSaved := map[string]any{
		"asOf":                   "2026-01-31",
		"loanId":                 "cedar",
		"currentAnnualRate":      0.07,
		"currentRemainingMonths": 264,
		"newAnnualRate":          0.0575,
		"newTermMonths":          360,
		"closingCostMode":        "rolled_in",
		"closingCosts":           map[string]any{"currency": "USD", "amount": "5000.00"},
		"discountPoints":         map[string]any{"currency": "USD", "amount": "1000.00"},
		"cashOutAmount":          map[string]any{"currency": "USD", "amount": "50000.00"},
		"appraisedValue":         map[string]any{"currency": "USD", "amount": "400000.00"},
		"pmiDropRule":            "hpa_78_scheduled",
		"currentPMI":             map[string]any{"monthly": map[string]any{"currency": "USD", "amount": "0.00"}, "months": 0},
		"newPMI":                 map[string]any{"monthly": map[string]any{"currency": "USD", "amount": "180.00"}},
		"horizonMonths":          0,
	}
	rawSaved, _ := json.Marshal(qSaved)
	savedOut := c.must(string(rawSaved), "--db", db, "--json", "ops", name)
	var envSaved extendedEnvelope
	_ = json.Unmarshal([]byte(savedOut), &envSaved)
	if !envSaved.OK || envSaved.Result.Status != "complete" ||
		envSaved.Result.Refinance.OpeningPrincipal.Amount != "356000.07" ||
		envSaved.Result.NetCashProceeds == nil || envSaved.Result.NetCashProceeds.Amount != "50000.00" ||
		envSaved.Result.NewLtvBps == nil || *envSaved.Result.NewLtvBps != 8900 ||
		envSaved.Result.AtHorizon.NetWorthSavings.Amount != "-6000.00" {
		t.Fatalf("unexpected saved cash-out + HPA response: %s", savedOut)
	}

	// Malformed CLI inputs exit 1 with invalid_input and RFC 6901 pointer.
	baseTrim := strings.TrimSpace(sample)
	baseOpen := baseTrim[:len(baseTrim)-1]
	badCLI := []struct {
		name    string
		body    string
		pointer string
	}{
		{"negative cashOutAmount", baseOpen + `,"cashOutAmount":{"currency":"USD","amount":"-1.00"}}`, "/cashOutAmount"},
		{"zero appraisedValue", baseOpen + `,"appraisedValue":{"currency":"USD","amount":"0.00"}}`, "/appraisedValue"},
		{"hpa without appraisedValue", baseOpen + `,"pmiDropRule":"hpa_78_scheduled"}`, "/appraisedValue"},
		{"unknown pmiDropRule", baseOpen + `,"pmiDropRule":"auto_80"}`, "/pmiDropRule"},
		{"empty pmiDropRule", baseOpen + `,"pmiDropRule":""}`, "/pmiDropRule"},
	}
	for _, tc := range badCLI {
		outBad, err := c.call(tc.body, "--db", nonexistentDB, "--json", "ops", name)
		var e envelope
		if err == nil || json.Unmarshal([]byte(outBad), &e) != nil || e.OK || e.Error == nil || e.Error.Code != "invalid_input" || e.Error.Pointer != tc.pointer {
			t.Errorf("%s: want invalid_input at %q, got %s (%v)", tc.name, tc.pointer, outBad, err)
		}
	}
}

func TestMortgageRefinanceFederalTaxWire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "compare-mortgage-refinance"
	nonexistentDB := filepath.Join(c.dir, "never-created-dir", "household.sqlite")
	sample := c.must("", "ops", "sample", name)

	// 1. Omitted federalTax omits all after-tax fields.
	baseOut := c.must(sample, "--db", nonexistentDB, "--json", "ops", name)
	for _, key := range []string{"afterTaxNetWorthSavings", "afterTaxBreakEvenMonth", "afterTaxReversalMonth"} {
		if strings.Contains(baseOut, key) {
			t.Fatalf("omitted federalTax leaked %q: %s", key, baseOut)
		}
	}

	type taxEnv struct {
		OK     bool `json:"ok"`
		Result struct {
			Status                 string `json:"status"`
			NetWorthBreakEvenMonth *int   `json:"netWorthBreakEvenMonth"`
			NetWorthReversalMonth  *int   `json:"netWorthReversalMonth"`
			AfterTaxBreakEvenMonth *int   `json:"afterTaxBreakEvenMonth"`
			AfterTaxReversalMonth  *int   `json:"afterTaxReversalMonth"`
			AtHorizon              *struct {
				NetWorthSavings         struct{ Amount string }  `json:"netWorthSavings"`
				AfterTaxNetWorthSavings *struct{ Amount string } `json:"afterTaxNetWorthSavings"`
			} `json:"atHorizon"`
			AtOldPayoff *struct {
				NetWorthSavings         struct{ Amount string }  `json:"netWorthSavings"`
				AfterTaxNetWorthSavings *struct{ Amount string } `json:"afterTaxNetWorthSavings"`
			} `json:"atOldPayoff"`
			AtFullPayoff *struct {
				NetWorthSavings         struct{ Amount string }  `json:"netWorthSavings"`
				AfterTaxNetWorthSavings *struct{ Amount string } `json:"afterTaxNetWorthSavings"`
			} `json:"atFullPayoff"`
		} `json:"result"`
	}

	runReq := func(mutate func(map[string]any)) (string, taxEnv) {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal([]byte(sample), &m); err != nil {
			t.Fatal(err)
		}
		mutate(m)
		raw, _ := json.Marshal(m)
		out := c.must(string(raw), "--db", nonexistentDB, "--json", "ops", name)
		var env taxEnv
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatal(err)
		}
		return out, env
	}

	// 2. $300k at 24% itemizing.
	out300, env300 := runReq(func(m map[string]any) {
		m["federalTax"] = map[string]any{"marginalRateBps": 2400, "itemizing": true}
	})
	if !env300.OK || env300.Result.Status != "complete" ||
		env300.Result.AfterTaxBreakEvenMonth == nil || *env300.Result.AfterTaxBreakEvenMonth != 27 ||
		env300.Result.AfterTaxReversalMonth == nil || *env300.Result.AfterTaxReversalMonth != 235 ||
		env300.Result.AtHorizon.AfterTaxNetWorthSavings == nil || env300.Result.AtHorizon.AfterTaxNetWorthSavings.Amount != "6277.96" ||
		env300.Result.AtFullPayoff.AfterTaxNetWorthSavings.Amount != "-37273.51" {
		t.Fatalf("unexpected $300k 24%% after-tax output: %s", out300)
	}

	// 3. $1M at 35% with default $750k cap (75% pro-rated).
	out1M, env1M := runReq(func(m map[string]any) {
		m["currentBalance"] = map[string]any{"currency": "USD", "amount": "1000000.00"}
		m["federalTax"] = map[string]any{"marginalRateBps": 3500, "itemizing": true}
	})
	if !env1M.OK || env1M.Result.AfterTaxBreakEvenMonth == nil || *env1M.Result.AfterTaxBreakEvenMonth != 8 ||
		env1M.Result.AtHorizon.AfterTaxNetWorthSavings == nil || env1M.Result.AtHorizon.AfterTaxNetWorthSavings.Amount != "33643.86" ||
		env1M.Result.AtFullPayoff.AfterTaxNetWorthSavings.Amount != "-107588.16" {
		t.Fatalf("unexpected $1M 35%% after-tax output: %s", out1M)
	}

	// 4. itemizing: false produces after-tax == pre-tax identically.
	outStd, envStd := runReq(func(m map[string]any) {
		m["federalTax"] = map[string]any{
			"marginalRateBps":      3500,
			"itemizing":            false,
			"unamortizedOldPoints": map[string]any{"currency": "USD", "amount": "2400.00"},
		}
	})
	if *envStd.Result.AfterTaxBreakEvenMonth != *envStd.Result.NetWorthBreakEvenMonth ||
		*envStd.Result.AfterTaxReversalMonth != *envStd.Result.NetWorthReversalMonth ||
		envStd.Result.AtHorizon.AfterTaxNetWorthSavings.Amount != envStd.Result.AtHorizon.NetWorthSavings.Amount ||
		envStd.Result.AtOldPayoff.AfterTaxNetWorthSavings.Amount != envStd.Result.AtOldPayoff.NetWorthSavings.Amount ||
		envStd.Result.AtFullPayoff.AfterTaxNetWorthSavings.Amount != envStd.Result.AtFullPayoff.NetWorthSavings.Amount {
		t.Fatalf("itemizing:false mismatch with pre-tax: %s", outStd)
	}

	// 5. Shorter 15y term emits explicit null afterTaxReversalMonth.
	out15, env15 := runReq(func(m map[string]any) {
		m["newAnnualRate"] = 0.0525
		m["newTermMonths"] = 180
		m["federalTax"] = map[string]any{"marginalRateBps": 2400, "itemizing": true}
	})
	if !strings.Contains(out15, `"afterTaxReversalMonth":null`) || env15.Result.AfterTaxReversalMonth != nil || *env15.Result.AfterTaxBreakEvenMonth != 18 {
		t.Fatalf("15y after-tax mismatch: %s", out15)
	}

	// 6. Malformed federalTax inputs exit 1 with invalid_input and RFC 6901 pointer.
	badCases := []struct {
		name    string
		tax     any
		pointer string
	}{
		{"bps out of range", map[string]any{"marginalRateBps": 10001, "itemizing": true}, "/federalTax/marginalRateBps"},
		{"negative cap", map[string]any{"marginalRateBps": 2400, "itemizing": true, "acquisitionDebtLimit": map[string]any{"currency": "USD", "amount": "-1.00"}}, "/federalTax/acquisitionDebtLimit"},
		{"3-decimal old points", map[string]any{"marginalRateBps": 2400, "itemizing": true, "unamortizedOldPoints": map[string]any{"currency": "USD", "amount": "10.001"}}, "/federalTax/unamortizedOldPoints/amount"},
		{"unknown nested field", map[string]any{"marginalRateBps": 2400, "itemizing": true, "extra": 1}, "/federalTax/extra"},
	}
	for _, tc := range badCases {
		var m map[string]any
		_ = json.Unmarshal([]byte(sample), &m)
		m["federalTax"] = tc.tax
		raw, _ := json.Marshal(m)
		outBad, err := c.call(string(raw), "--db", nonexistentDB, "--json", "ops", name)
		var e envelope
		if err == nil || json.Unmarshal([]byte(outBad), &e) != nil || e.OK || e.Error == nil || e.Error.Code != "invalid_input" || e.Error.Pointer != tc.pointer {
			t.Errorf("%s: want invalid_input at %q, got %s (%v)", tc.name, tc.pointer, outBad, err)
		}
	}
}
