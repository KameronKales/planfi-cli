package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
)

func TestMortgageInsuranceDiagnostics(t *testing.T) {
	fixture, err := os.ReadFile("../examples/mortgage-insurance.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(map[string]any, map[string]any)
	}{
		{"government policy", func(_ map[string]any, p map[string]any) { p["coverage"] = "fha" }},
		{"missing history", func(_ map[string]any, p map[string]any) { delete(p, "originalValue") }},
		{"rental", func(h map[string]any, _ map[string]any) { h["isRentalProperty"] = true }},
		{"fractional approval", func(_ map[string]any, p map[string]any) { p["firstUnbilledAfterApproval"] = 2.5 }},
		{"unqualified approval", func(_ map[string]any, p map[string]any) { p["firstUnbilledAfterApproval"] = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input map[string]any
			if err := json.Unmarshal(fixture, &input); err != nil {
				t.Fatal(err)
			}
			h := input["plan"].(map[string]any)["realEstate"].([]any)[0].(map[string]any)
			tc.edit(h, h["mortgage"].(map[string]any)["privateMortgageInsurance"].(map[string]any))
			body, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			got, err := command(t, cli.Config{}, filepath.Join(t.TempDir(), "house.sqlite"), string(body), "ops", "forecast")
			if err == nil || got.Error == nil || got.Error.Code != "invalid_input" || !strings.Contains(got.Error.Message, "realEstate") {
				t.Fatal(got, err)
			}
		})
	}
}
