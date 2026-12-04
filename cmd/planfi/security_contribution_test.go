package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSecurityContributionExample(t *testing.T) {
	c := isolatedCLI(t)
	for _, step := range []struct{ file, op, want string }{
		{"opening", "save-investment-account", ""},
		{"closing", "save-investment-account", ""},
		{"request", "portfolio-performance", "-5.00"},
		{"correction", "save-investment-account", ""},
		{"request", "portfolio-performance", "5.00"},
	} {
		input, err := os.ReadFile(filepath.Join("..", "..", "examples", "security-contributions", step.file+".json"))
		if err != nil {
			t.Fatal(err)
		}
		out, err := c.call(string(input), "--json", "ops", step.op)
		if err != nil {
			t.Fatal(step.file, err, out)
		}
		if step.want == "" {
			continue
		}
		var response struct {
			Result struct {
				SecurityAttribution struct {
					Securities []struct {
						Symbol string
						Gain   struct{ Amount string }
					}
				}
			}
		}
		if err = json.Unmarshal([]byte(out), &response); err != nil {
			t.Fatal(err)
		}
		rows := response.Result.SecurityAttribution.Securities
		if len(rows) != 2 || rows[1].Symbol != "B" || rows[1].Gain.Amount != step.want {
			t.Fatal(step.file, out)
		}
	}
}
