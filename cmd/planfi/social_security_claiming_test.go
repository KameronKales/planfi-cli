package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSocialSecurityClaimingWire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "compare-social-security-claiming"
	db := filepath.Join(c.dir, "unused.sqlite")
	sample := c.must("", "ops", "sample", name)
	var request map[string]any
	if err := json.Unmarshal([]byte(sample), &request); err != nil {
		t.Fatal(err)
	}
	delete(request, "claimPairs")
	grid, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		OK     bool
		Result struct {
			Status string
			Pairs  []struct {
				A         int                     `json:"aAgeMonths"`
				B         int                     `json:"bAgeMonths"`
				Lifetime  struct{ Amount string } `json:"lifetimeBenefits"`
				BreakEven *string                 `json:"breakEvenVsEarliestMonth"`
			}
			BestPair struct {
				A int `json:"aAgeMonths"`
				B int `json:"bAgeMonths"`
			}
		}
	}
	out := c.must(string(grid), "--db", db, "--json", "ops", name)
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Result.Status != "complete" || len(result.Result.Pairs) != 81 || result.Result.BestPair.A != 840 || result.Result.BestPair.B != 792 {
		t.Fatalf("status %s, pairs %d, best %+v", result.Result.Status, len(result.Result.Pairs), result.Result.BestPair)
	}
	want := map[[2]int]string{
		{744, 744}: "1001700.00", {804, 804}: "1098000.00", {840, 744}: "1148640.00",
		{840, 792}: "1154052.00", {840, 804}: "1153440.00", {840, 840}: "1117440.00",
	}
	wantBreakEven := map[[2]int]string{
		{744, 744}: "2026-01", {840, 744}: "2045-02", {840, 792}: "2044-10",
	}
	for i, row := range result.Result.Pairs {
		if row.A != 744+12*(i/9) || row.B != 744+12*(i%9) {
			t.Fatalf("pair %d: %d/%d", i, row.A, row.B)
		}
		if total, ok := want[[2]int{row.A, row.B}]; ok && total != row.Lifetime.Amount {
			t.Errorf("%d/%d: lifetime %s, want %s", row.A, row.B, row.Lifetime.Amount, total)
		}
		if be, ok := wantBreakEven[[2]int{row.A, row.B}]; ok && (row.BreakEven == nil || *row.BreakEven != be) {
			t.Errorf("%d/%d: breakEvenVsEarliestMonth %v, want %s", row.A, row.B, row.BreakEven, be)
		}
	}
	base := string(grid[:len(grid)-1])
	for _, bad := range []struct{ body, pointer string }{
		{`{}`, "/spouses"},
		{`{"scenario":""}`, "/scenario"},
		{`{"scenario":"baseline","spouses":[]}`, "/scenario"},
		{base + `,"scenario":"baseline"}`, "/scenario"},
		{base + `,"claimPairs":[]}`, "/claimPairs"},
		{base + `,"claimPairs":null}`, "/claimPairs"},
		{base + `,"claimPairs":[{"aAgeMonths":841,"bAgeMonths":744}]}`, "/claimPairs/0/aAgeMonths"},
		{base + `,"unknown":0}`, "/unknown"},
		{strings.Replace(string(grid), `"3000.00"`, `"3000.001"`, 1), "/spouses/0/monthlyPia/amount"},
		{strings.Replace(string(grid), `"3000.00"`, `"3000.05"`, 1), "/spouses/0/monthlyPia"},
		{strings.Replace(string(grid), `"USD"`, `"EUR"`, 1), "/spouses/0/monthlyPia/currency"},
		{strings.Replace(string(grid), `{"amount":"1000.00","currency":"USD"}`, `null`, 1), "/spouses/1/monthlyPia"},
		{base + `,"claimPairs":[{"aAgeMonths":744.5,"bAgeMonths":744}]}`, "/claimPairs/0/aAgeMonths"},
		{base + `,"annualRealDiscountRate":1.1}`, "/annualRealDiscountRate"},
	} {
		out, err := c.call(bad.body, "--db", db, "--json", "ops", name)
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || e.Error.Code != "invalid_input" || e.Error.Pointer != bad.pointer {
			t.Errorf("want invalid_input at %s, got %s (%v)", bad.pointer, out, err)
		}
	}
	// Unsupported elections exit 0 with ok:true and omit winner/export.
	reqFile := filepath.Join(c.dir, "unsupported.json")
	if err := os.WriteFile(reqFile, []byte(base+`,"claimPairs":[{"aAgeMonths":840,"bAgeMonths":744}],"specialCircumstances":["earnings_test"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	unsupOut := c.must("", "--db", db, "--json", "ops", name, reqFile)
	var unsup struct {
		OK     bool `json:"ok"`
		Result struct {
			Status         string          `json:"status"`
			BestPair       json.RawMessage `json:"bestPair"`
			ForecastInputs json.RawMessage `json:"forecastInputs"`
			Pairs          []struct {
				Status  string `json:"status"`
				Reasons []struct {
					Code    string `json:"code"`
					Pointer string `json:"pointer"`
				} `json:"reasons"`
			} `json:"pairs"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(unsupOut), &unsup); err != nil {
		t.Fatal(err)
	}
	if !unsup.OK || unsup.Result.Status != "unsupported" || len(unsup.Result.BestPair) != 0 || len(unsup.Result.ForecastInputs) != 0 ||
		len(unsup.Result.Pairs) != 1 || unsup.Result.Pairs[0].Status != "unsupported" ||
		len(unsup.Result.Pairs[0].Reasons) != 1 || unsup.Result.Pairs[0].Reasons[0].Code != "earnings_test" {
		t.Fatalf("unexpected unsupported CLI output: %s", unsupOut)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("standalone calculation touched household: %v", err)
	}

	// Saved-household scenario mode: create scenario and verify byte-for-byte CLI parity with inline spouses.
	baseRaw, err := os.ReadFile(filepath.Join("..", "..", "examples", "baseline-income-tax.json"))
	if err != nil {
		t.Fatal(err)
	}
	var baseWrap map[string]any
	if err := json.Unmarshal(baseRaw, &baseWrap); err != nil {
		t.Fatal(err)
	}
	planObj := baseWrap["plan"].(map[string]any)
	rmdObj := planObj["householdRmd"].(map[string]any)
	rmdObj["firstCalendarYear"] = 2026
	rmdObj["filingStatus"] = "married_joint"
	rmdObj["seniorDeductions"] = map[string]any{"taxpayerBirthDates": []string{"1964-01-02", "1964-01-02"}}
	planObj["earners"] = []any{
		map[string]any{"name": "A", "age": 62, "retirementAge": 62, "annualSalary": map[string]any{"currency": "USD", "amount": "0.00"}, "workStatus": "not_working"},
		map[string]any{"name": "B", "age": 62, "retirementAge": 62, "annualSalary": map[string]any{"currency": "USD", "amount": "0.00"}, "workStatus": "not_working"},
	}
	planObj["socialSecurity"] = []any{
		map[string]any{"earnerIndex": 0, "startAge": 67, "monthlyAmount": map[string]any{"currency": "USD", "amount": "3000.00"}},
		map[string]any{"earnerIndex": 1, "startAge": 67, "monthlyAmount": map[string]any{"currency": "USD", "amount": "1000.00"}},
	}
	planObj["lifeEvents"] = []any{
		map[string]any{"type": "earner_death", "earnerIndex": 0, "year": 18},
		map[string]any{"type": "earner_death", "earnerIndex": 1, "year": 29},
	}
	createReq, _ := json.Marshal(map[string]any{"scenario": "baseline", "plan": planObj})
	c.must(string(createReq), "--db", db, "--json", "ops", "create-scenario")

	savedOut := c.must(`{"scenario":"baseline","claimPairs":[{"aAgeMonths":840,"bAgeMonths":744}]}`, "--db", db, "--json", "ops", name)
	inlineOut := c.must(`{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-01"}],"claimPairs":[{"aAgeMonths":840,"bAgeMonths":744}]}`, "--json", "ops", name)
	if savedOut != inlineOut {
		t.Fatalf("saved scenario CLI output differs from inline:\nsaved:  %s\ninline: %s", savedOut, inlineOut)
	}
	// A delayed payment alone cannot identify the worker's full-retirement-age PIA.
	planObj["socialSecurity"].([]any)[0].(map[string]any)["startAge"] = 70
	createReq, err = json.Marshal(map[string]any{"scenario": "delayed", "plan": planObj})
	if err != nil {
		t.Fatal(err)
	}
	c.must(string(createReq), "--db", db, "--json", "ops", "create-scenario")
	bad, err := c.call(`{"scenario":"delayed"}`, "--db", db, "--json", "ops", name)
	var invalid envelope
	if err == nil || json.Unmarshal([]byte(bad), &invalid) != nil || invalid.OK || invalid.Error == nil ||
		invalid.Error.Code != "invalid_input" || invalid.Error.Pointer != "/scenario" || !strings.Contains(invalid.Error.Message, "socialSecurity[0]") {
		t.Fatalf("expected invalid_input at /scenario for delayed payment, got %s (%v)", bad, err)
	}
	badJSON, err := c.call(`{`, "--json", "ops", name)
	invalid = envelope{}
	if err == nil || json.Unmarshal([]byte(badJSON), &invalid) != nil || invalid.OK || invalid.Error == nil || invalid.Error.Code != "invalid_input" {
		t.Fatalf("expected invalid_input for malformed JSON, got %s (%v)", badJSON, err)
	}

	// One-earner married couple ($3,000 / $0.00) and single-worker CLI wire checks.
	oneEarnerOut := c.must(`{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"0.00"},"deathMonth":"2055-01"}],"claimPairs":[{"aAgeMonths":744,"bAgeMonths":744},{"aAgeMonths":804,"bAgeMonths":804},{"aAgeMonths":840,"bAgeMonths":744},{"aAgeMonths":840,"bAgeMonths":804}]}`, "--json", "ops", name)
	var oneEarnerRes struct {
		OK     bool `json:"ok"`
		Result struct {
			Status   string `json:"status"`
			BestPair struct {
				A int `json:"aAgeMonths"`
				B int `json:"bAgeMonths"`
			} `json:"bestPair"`
			Pairs []struct {
				A        int                     `json:"aAgeMonths"`
				B        int                     `json:"bAgeMonths"`
				Lifetime struct{ Amount string } `json:"lifetimeBenefits"`
			} `json:"pairs"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(oneEarnerOut), &oneEarnerRes); err != nil {
		t.Fatal(err)
	}
	if !oneEarnerRes.OK || oneEarnerRes.Result.Status != "complete" || len(oneEarnerRes.Result.Pairs) != 4 ||
		oneEarnerRes.Result.Pairs[0].Lifetime.Amount != "990900.00" ||
		oneEarnerRes.Result.Pairs[1].Lifetime.Amount != "1098000.00" ||
		oneEarnerRes.Result.Pairs[2].Lifetime.Amount != "1117440.00" ||
		oneEarnerRes.Result.Pairs[3].Lifetime.Amount != "1117440.00" ||
		oneEarnerRes.Result.BestPair.A != 840 || oneEarnerRes.Result.BestPair.B != 744 {
		t.Fatalf("unexpected one-earner CLI result: %s", oneEarnerOut)
	}

	// Single worker default 9-age grid omits bAgeMonths/bClaimMonth and exports 1 earner.
	singleOut := c.must(`{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"}]}`, "--json", "ops", name)
	if strings.Contains(singleOut, `"bAgeMonths"`) || strings.Contains(singleOut, `"bClaimMonth"`) {
		t.Fatalf("single-worker CLI output should omit bAgeMonths and bClaimMonth: %s", singleOut)
	}
	var singleRes struct {
		OK     bool `json:"ok"`
		Result struct {
			Status   string `json:"status"`
			BestPair struct {
				A int `json:"aAgeMonths"`
			} `json:"bestPair"`
			Pairs []struct {
				A        int                     `json:"aAgeMonths"`
				Lifetime struct{ Amount string } `json:"lifetimeBenefits"`
			} `json:"pairs"`
			ForecastInputs struct {
				Status     string `json:"status"`
				Earners    []any  `json:"earners"`
				LifeEvents []any  `json:"lifeEvents"`
			} `json:"forecastInputs"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(singleOut), &singleRes); err != nil {
		t.Fatal(err)
	}
	if !singleRes.OK || singleRes.Result.Status != "complete" || len(singleRes.Result.Pairs) != 9 ||
		singleRes.Result.BestPair.A != 792 ||
		singleRes.Result.Pairs[0].Lifetime.Amount != "453600.00" ||
		singleRes.Result.Pairs[5].Lifetime.Amount != "468000.00" ||
		singleRes.Result.Pairs[8].Lifetime.Amount != "446400.00" ||
		singleRes.Result.ForecastInputs.Status != "available" ||
		len(singleRes.Result.ForecastInputs.Earners) != 1 ||
		len(singleRes.Result.ForecastInputs.LifeEvents) != 1 {
		t.Fatalf("unexpected single-worker CLI result: %s", singleOut)
	}

	// Pre-claim worker death at age 68 with 81-pair default grid completes with valid bestPair and forecastInputs.
	preClaimOut := c.must(`{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2032-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2054-01"}]}`, "--json", "ops", name)
	var preClaim struct {
		OK     bool `json:"ok"`
		Result struct {
			Status string `json:"status"`
			Pairs  []struct {
				A        int                     `json:"aAgeMonths"`
				B        int                     `json:"bAgeMonths"`
				Status   string                  `json:"status"`
				Lifetime struct{ Amount string } `json:"lifetimeBenefits"`
			} `json:"pairs"`
			BestPair struct {
				A int `json:"aAgeMonths"`
				B int `json:"bAgeMonths"`
			} `json:"bestPair"`
			ForecastInputs struct {
				Status string `json:"status"`
			} `json:"forecastInputs"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(preClaimOut), &preClaim); err != nil {
		t.Fatal(err)
	}
	if !preClaim.OK || preClaim.Result.Status != "complete" || len(preClaim.Result.Pairs) != 81 ||
		preClaim.Result.BestPair.A != 816 || preClaim.Result.BestPair.B != 744 ||
		preClaim.Result.ForecastInputs.Status != "available" ||
		preClaim.Result.Pairs[8*9+0].Lifetime.Amount != "905760.00" {
		t.Fatalf("unexpected pre-claim 81-pair grid CLI output: %s", preClaimOut)
	}
}
