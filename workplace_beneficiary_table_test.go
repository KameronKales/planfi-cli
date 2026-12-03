package engine

import (
	"encoding/json"
	"testing"
)

// 26 CFR 1.401(a)(9)-9(b) Table I, ages 100, 101, 102.
func TestInheritedIRASingleLifeTableAge101(t *testing.T) {
	result, err := (History{}).Calculate("inherited-ira", json.RawMessage(`{"accountType":"traditional","balance":2600,"beneficiaryAge":101,"filingStatus":"single","otherTaxableIncome":0,"ownerReachedRBD":true,"growthRate":0,"taxYear":2026}`))
	if err != nil {
		t.Fatal(err)
	}
	first := result.(map[string]any)["lumpYear10"].(map[string]any)["schedule"].([]any)[0].(map[string]any)
	if first["requiredRmd"] != 1000.0 || first["withdrawal"] != 1000.0 {
		t.Fatal(first)
	}
}
