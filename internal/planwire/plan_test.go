package planwire

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

func TestUnitsCoverEveryNumericField(t *testing.T) {
	seen := map[string]bool{}
	_, err := validation.JSONSchema(schema, func(path string, s map[string]any) map[string]any {
		if s["type"] == "number" || s["type"] == "integer" {
			switch units[path] {
			case "number", "usd", "price":
			default:
				t.Errorf("missing reviewed unit for %s", path)
			}
			seen[path] = true
		}
		return s
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(inventory), "\n") {
		path, _, _ := strings.Cut(line, "\t")
		if !seen[path] {
			t.Errorf("unit path absent from schema: %s", path)
		}
	}
}

func TestLegacyImportPreservesRecognizedValuesAndPresence(t *testing.T) {
	raw := []byte(`{"years":1,"stocks":{"initialValue":1200.07,"monthlyContribution":0,"annualAppreciationRate":0,"individualHoldings":[{"ticker":"SAMPLE","shares":0.125,"price":1.0025}]},"oldExtension":{"unknown":9007199254740993,"nil":null}}`)
	clean, err := ImportLegacy(raw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(clean), "oldExtension") || strings.Contains(string(clean), "\"cash\"") {
		t.Fatal(string(clean))
	}
	wire, err := FromEngine(clean)
	if err != nil {
		t.Fatal(err)
	}
	again, err := ToEngine(wire)
	if err != nil {
		t.Fatal(err)
	}
	var input struct {
		Stocks struct {
			InitialValue       float64
			IndividualHoldings []struct{ Price, Shares float64 }
		}
	}
	if err := json.Unmarshal(again, &input); err != nil {
		t.Fatal(err)
	}
	if len(input.Stocks.IndividualHoldings) != 1 || input.Stocks.InitialValue != 1200.07 || input.Stocks.IndividualHoldings[0].Price != 1.0025 || input.Stocks.IndividualHoldings[0].Shares != 0.125 {
		t.Fatal(string(again))
	}
	if _, err := FromEngine(raw); err == nil {
		t.Fatal("normal export silently dropped a historical extension")
	}
	if _, err := ImportLegacy([]byte(strings.Replace(string(raw), "1200.07", "1200.071", 1))); err == nil {
		t.Fatal("silently rounded subcent principal")
	}
}

func TestExactNumber(t *testing.T) {
	for _, v := range []string{"1", "1.00", "-0", "0.125", "3.14159", "1e-16"} {
		if _, err := ExactNumber(v); err != nil {
			t.Errorf("%s: %v", v, err)
		}
	}
	for _, v := range []string{"0.123456789012345678", "9007199254740993", "1.00000000000000001", "1e-100000"} {
		if _, err := ExactNumber(v); err == nil {
			t.Errorf("accepted lossy numeric input %s", v)
		}
	}
}

func TestUnwrapReturnsSyntaxCauseForMalformedForecast(t *testing.T) {
	raw := []byte("{\n \"plan\": @}")
	_, _, err := Unwrap(raw)
	var syntax *json.SyntaxError
	if !errors.Is(err, contractjson.ErrInvalidInput) || !errors.As(err, &syntax) || syntax.Offset != 12 {
		t.Fatalf("error = %v, syntax = %#v", err, syntax)
	}
	_, _, err = Unwrap([]byte("[]"))
	if !errors.Is(err, contractjson.ErrInvalidInput) || errors.As(err, &syntax) || !strings.Contains(err.Error(), "expected a plan object") {
		t.Fatal(err)
	}
}
