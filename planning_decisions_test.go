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
