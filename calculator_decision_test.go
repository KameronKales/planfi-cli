package engine

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Exercise the same published base requests through the Go library. The CLI
// conformance runner also verifies each alternative election in these groups.
func TestCalculatorDecisionFixtures(t *testing.T) {
	data, err := os.ReadFile("examples/financial-cases/planning-conformance.json")
	if err != nil {
		t.Fatal(err)
	}
	var suite struct {
		Groups []struct {
			ID      string
			Command []string
			Input   json.RawMessage
			Cases   []struct{ Expected map[string]any }
		}
	}
	if err = json.Unmarshal(data, &suite); err != nil {
		t.Fatal(err)
	}
	for _, g := range suite.Groups {
		if !strings.HasPrefix(g.ID, "calculator-audit-") {
			continue
		}
		t.Run(g.ID, func(t *testing.T) {
			value, err := (History{}).Calculate(g.Command[2], g.Input)
			if err != nil {
				t.Fatal(err)
			}
			// Normalize the API's numeric and nullable wire types before comparison.
			raw, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			var result any
			if err = json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
			for pointer, want := range g.Cases[0].Expected {
				got := result
				for _, key := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
					switch v := got.(type) {
					case map[string]any:
						var found bool
						got, found = v[key]
						if !found {
							t.Fatalf("missing %s", pointer)
						}
					case []any:
						i, err := strconv.Atoi(key)
						if err != nil || i < 0 || i >= len(v) {
							t.Fatalf("missing %s", pointer)
						}
						got = v[i]
					default:
						t.Fatalf("missing %s", pointer)
					}
				}
				if got != want {
					t.Errorf("%s = %v, want %v", pointer, got, want)
				}
			}
		})
	}
}
