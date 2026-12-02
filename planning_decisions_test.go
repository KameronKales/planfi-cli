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
