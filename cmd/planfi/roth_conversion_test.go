package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestCompareRothConversionsWire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "compare-roth-conversions"
	db := filepath.Join(c.dir, "unopened.sqlite")

	sample := c.must("", "ops", "sample", name)

	// Run CLI twice and compare with direct Go API call; never touch DB.
	firstRaw := c.must(sample, "--db", db, "--json", "ops", name)
	secondRaw := c.must(sample, "--db", db, "--json", "ops", name)
	if firstRaw != secondRaw {
		t.Fatalf("non-repeatable CLI output:\nfirst:  %s\nsecond: %s", firstRaw, secondRaw)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("read-only operation created database: %v", err)
	}

	var env struct {
		APIVersion int                                     `json:"apiVersion"`
		OK         bool                                    `json:"ok"`
		Result     planning.RothConversionComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(firstRaw), &env); err != nil {
		t.Fatal(err)
	}
	if env.APIVersion != 1 || !env.OK || env.Result.Status != "complete" {
		t.Fatalf("unexpected CLI envelope: %s", firstRaw)
	}

	var goReq planning.RothConversionComparisonRequest
	if err := json.Unmarshal([]byte(sample), &goReq); err != nil {
		t.Fatal(err)
	}
	goRes1, err := planning.CompareRothConversions(t.Context(), goReq)
	if err != nil {
		t.Fatal(err)
	}
	goRes2, err := planning.CompareRothConversions(t.Context(), goReq)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(goRes1, goRes2) || !reflect.DeepEqual(goRes1, env.Result) {
		t.Fatalf("Go/CLI parity mismatch:\nGo:  %+v\nCLI: %+v", goRes1, env.Result)
	}

	// Verify each evaluated candidate matches a live `ops forecast` CLI replay.
	var reqMap map[string]any
	if err := json.Unmarshal([]byte(sample), &reqMap); err != nil {
		t.Fatal(err)
	}
	for _, cand := range env.Result.Candidates {
		if cand.Status != "evaluated" {
			continue
		}
		var planMap map[string]any
		rawPlan, _ := json.Marshal(reqMap["plan"])
		if err := json.Unmarshal(rawPlan, &planMap); err != nil {
			t.Fatal(err)
		}
		if cand.Amount.Cents() > 0 {
			planMap["householdRmd"].(map[string]any)["conversions"] = []any{
				map[string]any{
					"sourceId":         "traditional",
					"destinationId":    "roth",
					"year":             2026,
					"month":            1,
					"amount":           map[string]any{"currency": "USD", "amount": cand.Amount.String()},
					"taxPaymentSource": "cash",
				},
			}
		}
		forecastInput, _ := json.Marshal(map[string]any{"plan": planMap, "months": env.Result.Months})
		forecastRaw := c.must(string(forecastInput), "--db", db, "--json", "ops", "forecast")
		var fEnv struct {
			OK     bool                    `json:"ok"`
			Result []planning.MonthBalance `json:"result"`
		}
		if err := json.Unmarshal([]byte(forecastRaw), &fEnv); err != nil || !fEnv.OK {
			t.Fatalf("forecast replay failed for %s: %s (%v)", cand.Amount, forecastRaw, err)
		}
		var taxCents int64
		for m := 1; m <= 12; m++ {
			taxCents += fEnv.Result[m].RMD.IncomeTax.TotalLiability.Cents()
		}
		if planning.USDFromCents(taxCents) != *cand.FederalIncomeTax || fEnv.Result[12].Cash != *cand.CashAtMonth12 {
			t.Fatalf("CLI forecast replay mismatch for %s: compare tax=%s cash=%s vs forecast tax=%s cash=%s",
				cand.Amount, *cand.FederalIncomeTax, *cand.CashAtMonth12, planning.USDFromCents(taxCents), fEnv.Result[12].Cash)
		}
	}

	// Missing financial elections over CLI JSON (even when forecast validation
	// would reject them) must return ok:true with status insufficient_input.
	acaFixture, err := os.ReadFile(filepath.Join("..", "..", "examples", "marketplace-household.json"))
	if err != nil {
		t.Fatal(err)
	}
	var acaWrap map[string]any
	if err := json.Unmarshal(acaFixture, &acaWrap); err != nil {
		t.Fatal(err)
	}
	acaPlan := acaWrap["plan"].(map[string]any)
	acaRMD := acaPlan["householdRmd"].(map[string]any)
	delete(acaRMD, "conversions")
	delete(acaRMD, "incomeTaxFunding")
	acaNoFundReq, _ := json.Marshal(map[string]any{
		"plan": acaPlan, "sourceId": "traditional", "destinationId": "roth", "month": 1,
	})
	acaNoFundOut := c.must(string(acaNoFundReq), "--db", db, "--json", "ops", name)
	var noFundEnv struct {
		OK     bool                                    `json:"ok"`
		Result planning.RothConversionComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(acaNoFundOut), &noFundEnv); err != nil || !noFundEnv.OK || noFundEnv.Result.Status != "insufficient_input" {
		t.Fatalf("expected insufficient_input for ACA without incomeTaxFunding: %s (%v)", acaNoFundOut, err)
	}

	medicareFixture, err := os.ReadFile(filepath.Join("..", "..", "examples", "medicare-premium-lookback.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mcWrap map[string]any
	if err := json.Unmarshal(medicareFixture, &mcWrap); err != nil {
		t.Fatal(err)
	}
	mcPlan := mcWrap["plan"].(map[string]any)
	mcRMD := mcPlan["householdRmd"].(map[string]any)
	delete(mcRMD, "conversions")
	mcRMD["incomeTaxFunding"] = reqMap["plan"].(map[string]any)["householdRmd"].(map[string]any)["incomeTaxFunding"]
	mcRMD["seniorDeductions"] = reqMap["plan"].(map[string]any)["householdRmd"].(map[string]any)["seniorDeductions"]
	delete(mcRMD["medicareSurcharges"].(map[string]any), "futureTable")
	delete(mcRMD["medicareSurcharges"].(map[string]any), "historicalIncome")
	mcReq, _ := json.Marshal(map[string]any{
		"plan": mcPlan, "sourceId": "traditional", "destinationId": "roth", "month": 1,
	})
	mcOut := c.must(string(mcReq), "--db", db, "--json", "ops", name)
	var mcEnv struct {
		OK     bool                                    `json:"ok"`
		Result planning.RothConversionComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(mcOut), &mcEnv); err != nil || !mcEnv.OK || mcEnv.Result.Status != "insufficient_input" || len(mcEnv.Result.Issues) < 2 {
		t.Fatalf("expected insufficient_input for Medicare without futureTable/historicalIncome: %s (%v)", mcOut, err)
	}

	// Malformed inputs exit 1 with invalid_input and RFC 6901 pointer.
	for _, bad := range []struct{ body, pointer string }{
		{strings.Replace(sample, `"month":1`, `"month":0`, 1), "/month"},
		{strings.Replace(sample, `"19550.01"`, `"-1.00"`, 1), "/amounts/0"},
		{strings.Replace(sample, `"USD"`, `"EUR"`, 1), "/amounts/0/currency"},
		{strings.Replace(sample, `"destinationId":"roth"`, `"destinationId":"missing"`, 1), "/destinationId"},
	} {
		out, err := c.call(bad.body, "--db", db, "--json", "ops", name)
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || e.Error.Code != "invalid_input" || e.Error.Pointer != bad.pointer {
			t.Errorf("want invalid_input at %s, got %s (%v)", bad.pointer, out, err)
		}
	}

	// Existing 2026 conversion returns invalid_input pointing to the event.
	baselineFixture, err := os.ReadFile(filepath.Join("..", "..", "examples", "baseline-income-tax.json"))
	if err != nil {
		t.Fatal(err)
	}
	var baseWrap map[string]any
	if err := json.Unmarshal(baselineFixture, &baseWrap); err != nil {
		t.Fatal(err)
	}
	dupConvReq, _ := json.Marshal(map[string]any{
		"plan": baseWrap["plan"], "sourceId": "traditional", "destinationId": "roth", "month": 1,
	})
	out, err := c.call(string(dupConvReq), "--db", db, "--json", "ops", name)
	var e envelope
	if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || e.Error.Code != "invalid_input" || e.Error.Pointer != "/plan/householdRmd/conversions/0" {
		t.Fatalf("expected invalid_input at /plan/householdRmd/conversions/0, got %s (%v)", out, err)
	}

	// Reject accountIds / expectedRevisions without scenario (must not open DB).
	for _, tc := range []struct {
		field   string
		val     any
		pointer string
	}{
		{"accountIds", []string{"traditional"}, "/accountIds"},
		{"expectedRevisions", map[string]int64{"traditional": 1}, "/expectedRevisions"},
	} {
		var badMap map[string]any
		if err := json.Unmarshal([]byte(sample), &badMap); err != nil {
			t.Fatal(err)
		}
		badMap[tc.field] = tc.val
		rawBad, _ := json.Marshal(badMap)
		badOut, err := c.call(string(rawBad), "--db", db, "--json", "ops", name)
		var badEnv envelope
		if err == nil || json.Unmarshal([]byte(badOut), &badEnv) != nil || badEnv.OK || badEnv.Error == nil || badEnv.Error.Code != "invalid_input" || badEnv.Error.Pointer != tc.pointer {
			t.Fatalf("expected invalid_input at %s for inline plan + %s, got %s (%v)", tc.pointer, tc.field, badOut, err)
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("read-only operation created database during error checks: %v", err)
	}

	// Saved-household scenario mode: create scenario in db and verify identical CLI JSON output.
	var sampleMap map[string]any
	if err := json.Unmarshal([]byte(sample), &sampleMap); err != nil {
		t.Fatal(err)
	}
	createReq, _ := json.Marshal(map[string]any{"scenario": "baseline", "plan": sampleMap["plan"]})
	c.must(string(createReq), "--db", db, "--json", "ops", "create-scenario")

	savedReq, _ := json.Marshal(map[string]any{
		"scenario":      "baseline",
		"sourceId":      sampleMap["sourceId"],
		"destinationId": sampleMap["destinationId"],
		"month":         sampleMap["month"],
		"amounts":       sampleMap["amounts"],
	})
	savedOut := c.must(string(savedReq), "--db", db, "--json", "ops", name)
	inlineOut := c.must(sample, "--json", "ops", name)
	if savedOut != inlineOut {
		t.Fatalf("saved scenario CLI output differs from inline:\nsaved:  %s\ninline: %s", savedOut, inlineOut)
	}

	// Saved Traditional/Roth IRA statements overlay balances via accountIds + expectedRevisions
	// without mutating stored state, and stale expectedRevisions returns revision_conflict.
	c.must(`{"account":{"id":"traditional","name":"Juniper Traditional IRA","kind":"traditional-ira","institution":"Cedar","owners":["Juniper"],"asOf":"2025-12-31","balance":{"status":"known","value":{"currency":"USD","amount":"12345.67"}}}}`, "--db", db, "--json", "ops", "save-investment-account")
	c.must(`{"account":{"id":"roth","name":"Juniper Roth IRA","kind":"roth-ira","institution":"Cedar","owners":["Juniper"],"asOf":"2025-12-31","balance":{"status":"known","value":{"currency":"USD","amount":"25432.10"}}}}`, "--db", db, "--json", "ops", "save-investment-account")

	overlayCLIReq, _ := json.Marshal(map[string]any{
		"scenario":          "baseline",
		"accountIds":        []string{"traditional", "roth"},
		"expectedRevisions": map[string]int64{"traditional": 1, "roth": 1},
		"sourceId":          sampleMap["sourceId"],
		"destinationId":     sampleMap["destinationId"],
		"month":             sampleMap["month"],
	})
	overlayCLIOut := c.must(string(overlayCLIReq), "--db", db, "--json", "ops", name)

	var inlineOverlayMap map[string]any
	if err := json.Unmarshal([]byte(sample), &inlineOverlayMap); err != nil {
		t.Fatal(err)
	}
	delete(inlineOverlayMap, "amounts")
	inlineOverlayRMD := inlineOverlayMap["plan"].(map[string]any)["householdRmd"].(map[string]any)
	inlineOverlayRMD["accounts"].([]any)[0].(map[string]any)["priorDecemberBalance"] = map[string]any{"currency": "USD", "amount": "12345.67"}
	inlineOverlayRMD["rothAccounts"].([]any)[0].(map[string]any)["openingBalance"] = map[string]any{"currency": "USD", "amount": "25432.10"}
	inlineOverlayBytes, _ := json.Marshal(inlineOverlayMap)
	inlineOverlayOut := c.must(string(inlineOverlayBytes), "--json", "ops", name)
	if overlayCLIOut != inlineOverlayOut {
		t.Fatalf("CLI accountIds overlay differs from equivalent inline plan:\nsaved:  %s\ninline: %s", overlayCLIOut, inlineOverlayOut)
	}

	// Stored scenario remains unchanged after accountIds overlay.
	if afterOut := c.must(string(savedReq), "--db", db, "--json", "ops", name); afterOut != inlineOut {
		t.Fatalf("saved scenario mutated after accountIds overlay:\nafter:  %s\ninline: %s", afterOut, inlineOut)
	}

	// Stale expectedRevisions fails with revision_conflict and exact JSON pointer.
	staleCLIReq, _ := json.Marshal(map[string]any{
		"scenario":          "baseline",
		"accountIds":        []string{"traditional", "roth"},
		"expectedRevisions": map[string]int64{"traditional": 99, "roth": 1},
		"sourceId":          sampleMap["sourceId"],
		"destinationId":     sampleMap["destinationId"],
		"month":             sampleMap["month"],
	})
	staleOut, err := c.call(string(staleCLIReq), "--db", db, "--json", "ops", name)
	var staleEnv envelope
	if err == nil || json.Unmarshal([]byte(staleOut), &staleEnv) != nil || staleEnv.OK || staleEnv.Error == nil || staleEnv.Error.Code != "revision_conflict" || staleEnv.Error.Pointer != "/expectedRevisions/traditional" {
		t.Fatalf("expected revision_conflict at /expectedRevisions/traditional, got %s (%v)", staleOut, err)
	}

	// Reject both scenario and plan at /scenario.
	bothReq, _ := json.Marshal(map[string]any{
		"scenario":      "baseline",
		"plan":          sampleMap["plan"],
		"sourceId":      sampleMap["sourceId"],
		"destinationId": sampleMap["destinationId"],
		"month":         sampleMap["month"],
	})
	bothOut, err := c.call(string(bothReq), "--db", db, "--json", "ops", name)
	var bothEnv envelope
	if err == nil || json.Unmarshal([]byte(bothOut), &bothEnv) != nil || bothEnv.OK || bothEnv.Error == nil || bothEnv.Error.Code != "invalid_input" || bothEnv.Error.Pointer != "/scenario" {
		t.Fatalf("expected invalid_input at /scenario when both scenario and plan supplied, got %s (%v)", bothOut, err)
	}

	// Link non-round Budget cash ($1,234.56) and verify CLI saved-scenario output reflects cash_limited headroom.
	c.must(`{"date":"2026-01-01","amount":{"currency":"USD","amount":"1234.56"}}`, "--db", db, "--json", "ops", "set-opening-cash")
	c.must(`{"scenario":"baseline","revision":1,"action":"link","month":"opening"}`, "--db", db, "--json", "ops", "use-budget-cash")
	linkedOut := c.must(string(savedReq), "--db", db, "--json", "ops", name)
	var linkedEnv struct {
		OK     bool                                    `json:"ok"`
		Result planning.RothConversionComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(linkedOut), &linkedEnv); err != nil || !linkedEnv.OK || linkedEnv.Result.Status != "complete" || len(linkedEnv.Result.Thresholds) == 0 || linkedEnv.Result.Thresholds[0].Status != "cash_limited" {
		t.Fatalf("expected linked $1,234.56 Budget cash to yield cash_limited threshold via CLI, got %s (%v)", linkedOut, err)
	}
}

func TestCompareRothConversionsLTCGAndNIITWire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "compare-roth-conversions"
	sample := c.must("", "ops", "sample", name)

	var reqMap map[string]any
	if err := json.Unmarshal([]byte(sample), &reqMap); err != nil {
		t.Fatal(err)
	}
	plan := reqMap["plan"].(map[string]any)
	plan["age"] = 60
	plan["retirementAge"] = 60
	plan["desiredAnnualSpend"] = map[string]any{"currency": "USD", "amount": "159466.00"}
	plan["cash"].(map[string]any)["initialValue"] = map[string]any{"currency": "USD", "amount": "2590.00"}
	rmd := plan["householdRmd"].(map[string]any)
	rmd["otherOrdinaryIncome"] = map[string]any{"currency": "USD", "amount": "195000.00"}
	rmd["seniorDeductions"] = map[string]any{"taxpayerBirthDates": []string{"1966-01-02"}}
	rmd["incomeTaxFunding"] = map[string]any{
		"incomeBasis":              "gross",
		"annualFederalWithholding": map[string]any{"currency": "USD", "amount": "35534.00"},
	}
	rmd["accounts"].([]any)[0].(map[string]any)["birthYear"] = 1966
	reqMap["amounts"] = []any{map[string]any{"currency": "USD", "amount": "10000.00"}}
	reqMap["netInvestmentIncome"] = map[string]any{"currency": "USD", "amount": "20000.00"}
	reqBytes, _ := json.Marshal(reqMap)

	rawCLI := c.must(string(reqBytes), "--json", "ops", name)
	var env struct {
		OK     bool                                    `json:"ok"`
		Result planning.RothConversionComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(rawCLI), &env); err != nil || !env.OK {
		t.Fatalf("unexpected NIIT CLI output: %s (%v)", rawCLI, err)
	}
	var goReq planning.RothConversionComparisonRequest
	if err := json.Unmarshal(reqBytes, &goReq); err != nil {
		t.Fatal(err)
	}
	goRes, err := planning.CompareRothConversions(t.Context(), goReq)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(goRes, env.Result) {
		t.Fatalf("Go/CLI NIIT parity mismatch:\nGo:  %+v\nCLI: %+v", goRes, env.Result)
	}
	var found bool
	for _, cand := range env.Result.Candidates {
		if cand.Amount.String() == "10000.00" {
			found = true
			if cand.Status != "evaluated" || cand.DeltaNIITTax == nil || cand.DeltaNIITTax.String() != "190.00" ||
				cand.DeltaFederalIncomeTax == nil || cand.DeltaFederalIncomeTax.String() != "2590.00" {
				t.Fatalf("unexpected CLI $10k NIIT candidate: %+v", cand)
			}
		}
	}
	if !found {
		t.Fatalf("missing $10,000.00 candidate in CLI NIIT result: %+v", env.Result.Candidates)
	}

	// Negative preferentialIncome exits 1 with invalid_input at /preferentialIncome.
	reqMap["preferentialIncome"] = map[string]any{"currency": "USD", "amount": "-1.00"}
	badBytes, _ := json.Marshal(reqMap)
	badOut, err := c.call(string(badBytes), "--json", "ops", name)
	var errEnv struct {
		OK    bool `json:"ok"`
		Error *struct {
			Code    string `json:"code"`
			Pointer string `json:"pointer"`
		} `json:"error"`
	}
	if err == nil || json.Unmarshal([]byte(badOut), &errEnv) != nil || errEnv.OK || errEnv.Error == nil ||
		errEnv.Error.Code != "invalid_input" || errEnv.Error.Pointer != "/preferentialIncome" {
		t.Fatalf("expected invalid_input at /preferentialIncome, got %s (%v)", badOut, err)
	}
}

func TestCompareRothConversionsBenefitsAndQCDWire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "compare-roth-conversions"
	sample := c.must("", "ops", "sample", name)

	// 1. CLI JSON with fixed federal householdBenefits (former 401(k) RMD) + Jan 1 QCD:
	// verify Go/CLI parity and exact ops forecast replay parity.
	var reqMap map[string]any
	if err := json.Unmarshal([]byte(sample), &reqMap); err != nil {
		t.Fatal(err)
	}
	plan := reqMap["plan"].(map[string]any)
	plan["age"] = 75
	plan["retirementAge"] = 65
	plan["desiredAnnualSpend"] = map[string]any{"currency": "USD", "amount": "50000.00"}
	plan["cash"].(map[string]any)["initialValue"] = map[string]any{"currency": "USD", "amount": "25000.00"}
	rmd := plan["householdRmd"].(map[string]any)
	rmd["otherOrdinaryIncome"] = map[string]any{"currency": "USD", "amount": "50000.00"}
	rmd["seniorDeductions"] = map[string]any{"taxpayerBirthDates": []string{"1951-01-02"}}
	rmd["incomeTaxFunding"] = map[string]any{
		"incomeBasis":              "gross",
		"annualFederalWithholding": map[string]any{"currency": "USD", "amount": "0.00"},
	}
	acc0 := rmd["accounts"].([]any)[0].(map[string]any)
	acc0["birthYear"] = 1951
	acc0["priorDecemberBalance"] = map[string]any{"currency": "USD", "amount": "246000.00"} // $10,000 RMD
	rmd["qualifiedCharitableDistributions"] = []any{
		map[string]any{
			"id":             "qcd-1",
			"sourceId":       "traditional",
			"ownerId":        "Juniper",
			"ownerBirthDate": "1951-01-02",
			"date":           "2026-01-01",
			"recipient":      "Example Charity",
			"amount":         map[string]any{"currency": "USD", "amount": "6000.00"},
			"qualification":  "direct_eligible_charity_no_offset",
		},
	}
	plan["householdBenefits"] = map[string]any{
		"firstCalendarYear": 2026,
		"accounts": []any{
			map[string]any{
				"id":             "former-401k",
				"ownerId":        "Juniper",
				"kind":           "401k",
				"employer":       "OldCo",
				"birthDate":      "1951-01-02",
				"openingBalance": map[string]any{"currency": "USD", "amount": "246000.00"}, // $10,000 Month-12 RMD
				"annualReturn":   0,
				"employment":     "former",
			},
		},
	}
	reqBytes, _ := json.Marshal(reqMap)

	rawCLI := c.must(string(reqBytes), "--json", "ops", name)
	var env struct {
		OK     bool                                    `json:"ok"`
		Result planning.RothConversionComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(rawCLI), &env); err != nil || !env.OK || env.Result.Status != "complete" {
		t.Fatalf("unexpected benefits+QCD CLI output: %s (%v)", rawCLI, err)
	}
	var goReq planning.RothConversionComparisonRequest
	if err := json.Unmarshal(reqBytes, &goReq); err != nil {
		t.Fatal(err)
	}
	goRes, err := planning.CompareRothConversions(t.Context(), goReq)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(goRes, env.Result) {
		t.Fatalf("Go/CLI benefits+QCD parity mismatch:\nGo:  %+v\nCLI: %+v", goRes, env.Result)
	}
	// $50k ordinary + $4k remaining IRA RMD (after $6k QCD) + $10k 401(k) RMD = $64k MAGI;
	// deductions = $24,150 -> $39,850 baseline taxable -> $10,550.00 12% headroom to $50,400.
	if len(env.Result.Thresholds) == 0 || env.Result.Thresholds[0].Status != "at_threshold" ||
		env.Result.Thresholds[0].BaselineIncome.String() != "39850.00" ||
		env.Result.Thresholds[0].MaxConversion.String() != "10550.00" {
		t.Fatalf("unexpected CLI benefits+QCD threshold: %+v", env.Result.Thresholds)
	}

	// Verify exact ops forecast CLI replay parity at the $10,550.00 conversion ceiling.
	rmd["conversions"] = []any{
		map[string]any{
			"sourceId":         "traditional",
			"destinationId":    "roth",
			"year":             2026,
			"month":            1,
			"amount":           map[string]any{"currency": "USD", "amount": "10550.00"},
			"taxPaymentSource": "cash",
		},
	}
	forecastReq, _ := json.Marshal(map[string]any{"plan": plan, "months": 12})
	forecastOut := c.must(string(forecastReq), "--json", "ops", "forecast")
	var forecastEnv struct {
		OK     bool                    `json:"ok"`
		Result []planning.MonthBalance `json:"result"`
	}
	if err := json.Unmarshal([]byte(forecastOut), &forecastEnv); err != nil || !forecastEnv.OK || len(forecastEnv.Result) != 13 {
		t.Fatalf("unexpected ops forecast replay output: %s (%v)", forecastOut, err)
	}
	var replayTaxCents int64
	for m := 1; m <= 12; m++ {
		if forecastEnv.Result[m].RMD != nil && forecastEnv.Result[m].RMD.IncomeTax != nil {
			replayTaxCents += forecastEnv.Result[m].RMD.IncomeTax.TotalLiability.Cents()
		}
	}
	var found bool
	for _, cand := range env.Result.Candidates {
		if cand.Amount.String() == "10550.00" {
			found = true
			if cand.FederalIncomeTax.Cents() != replayTaxCents || *cand.CashAtMonth12 != forecastEnv.Result[12].Cash {
				t.Fatalf("CLI ops forecast replay mismatch: cand=(tax=%s cash12=%s) forecast=(tax=%s cash12=%s)",
					cand.FederalIncomeTax, cand.CashAtMonth12, planning.USDFromCents(replayTaxCents), forecastEnv.Result[12].Cash)
			}
		}
	}
	if !found {
		t.Fatalf("missing $10,550.00 candidate in CLI result: %+v", env.Result.Candidates)
	}

	// 2. householdBenefits.stateTax != nil fails closed as ok: true, status: "unsupported" (state_tax).
	delete(rmd, "conversions")
	plan["householdBenefits"].(map[string]any)["stateTax"] = map[string]any{
		"openingState":         "MA",
		"privatePretax401kIds": []string{"former-401k"},
		"assumptions":          "zero_basis_exemptions_used_below_surtax",
	}
	stateReqBytes, _ := json.Marshal(reqMap)
	stateOut := c.must(string(stateReqBytes), "--json", "ops", name)
	var stateEnv struct {
		OK     bool                                    `json:"ok"`
		Result planning.RothConversionComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(stateOut), &stateEnv); err != nil || !stateEnv.OK ||
		stateEnv.Result.Status != "unsupported" || len(stateEnv.Result.Issues) != 1 ||
		stateEnv.Result.Issues[0].Code != "state_tax" || stateEnv.Result.Issues[0].Pointer != "/plan/householdBenefits/stateTax" {
		t.Fatalf("expected fail-closed unsupported state_tax over CLI JSON, got %s (%v)", stateOut, err)
	}
}
