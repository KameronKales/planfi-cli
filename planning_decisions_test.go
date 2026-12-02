package engine

import (
	"encoding/json"
	"testing"
)

func TestPriorTaxCoverage(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		want        float64
	}{
		{"estimated-quarterly-tax", `{"entity":"s_corp","filingStatus":"married_joint","netBusinessIncome":150000,"wWages":60000}`, 19746},
		{"estimated-quarterly-tax", `{"entity":"s_corp","filingStatus":"married_joint","netBusinessIncome":150000,"wWages":60000,"priorYearReturnFiled":true,"priorYearTotalTax":0,"priorYearAGI":100000}`, 0},
	} {
		r, err := (History{}).Calculate(tc.name, json.RawMessage(tc.input))
		if err != nil {
			t.Fatal(err)
		}
		safe := r.(map[string]any)["safeHarbor"].(map[string]any)
		if safe["requiredAnnualPayment"] != tc.want {
			t.Fatal(safe)
		}
	}
}

func TestInheritedMinimumWithEmptyAccount(t *testing.T) {
	r, err := (History{}).Calculate("inherited-ira", json.RawMessage(`{"accountType":"traditional","balance":316000,"beneficiaryAge":55,"filingStatus":"single","otherTaxableIncome":0,"ownerReachedRBD":true,"growthRate":-1}`))
	if err != nil {
		t.Fatal(err)
	}
	first := r.(map[string]any)["lumpYear10"].(map[string]any)["schedule"].([]any)[0].(map[string]any)
	if first["requiredRmd"] != 10000. || first["withdrawal"] != 0. || first["unmetRmd"] != 10000. {
		t.Fatal(first)
	}
}

func TestReplacementLotResale(t *testing.T) {
	var q map[string]any
	if err := json.Unmarshal([]byte(`{"assetType":"equity","filingStatus":"single","ordinaryTaxableIncome":80000,"method":"FIFO","saleDate":"2026-06-01","currentPrice":6,"saleQuantity":100,"lots":[{"acquireDate":"2023-01-02","costBasis":500,"quantity":50},{"acquireDate":"2026-05-01","costBasis":500,"quantity":50}],"recentPurchases":[{"date":"2026-06-02","quantity":110,"costBasis":660}]}`), &q); err != nil {
		t.Fatal(err)
	}
	run := func() (map[string]any, error) {
		raw, e := json.Marshal(q)
		if e != nil {
			return nil, e
		}
		v, e := (History{}).Calculate("tax-lots", raw)
		if e != nil {
			return nil, e
		}
		return v.(map[string]any), nil
	}
	first, e := run()
	if e != nil {
		t.Fatal(e)
	}
	lots := first["replacementAdjustments"].([]any)[0].(map[string]any)["replacementLots"].([]any)
	if len(lots) != 3 {
		t.Fatal(lots)
	}
	q["lots"], q["saleDate"], q["saleQuantity"], q["currentPrice"], q["recentPurchases"] = lots, "2026-09-01", 110, 16, []any{}
	next, e := run()
	if e != nil || next["realizedLongTermGain"] != 300. || next["realizedShortTermGain"] != 400. {
		t.Fatal(next, e)
	}
	lots[0].(map[string]any)["holdingPeriodStart"] = "2026-07-01"
	if _, e = run(); e == nil {
		t.Fatal("accepted holding start after actual purchase")
	}
}

func TestAggregateTaxPaymentTiming(t *testing.T) {
	base := `{"entity":"s_corp","filingStatus":"single","netBusinessIncome":150000,"wWages":60000,"priorYearReturnFiled":true,"priorYearTotalTax":8000,"priorYearAGI":100000,`
	r, err := (History{}).Calculate("estimated-quarterly-tax", json.RawMessage(base+`"paymentsMade":8000}`))
	if err != nil {
		t.Fatal(err)
	}
	risk := r.(map[string]any)["underpaymentRisk"].(map[string]any)
	if risk["annualCovered"] != true || risk["timeliness"] != "unknown" || risk["covered"] != nil {
		t.Fatal(risk)
	}
	for _, fields := range []string{`"paymentsMade":0,"estimatedPayments":[]}`, `"estimatedPayments":[{"date":"2026-02-30","amount":100}]}`} {
		if _, err = (History{}).Calculate("estimated-quarterly-tax", json.RawMessage(base+fields)); err == nil {
			t.Fatal(fields)
		}
	}
}
