package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrivateSecurityReportCLI(t *testing.T) {
	c := isolatedCLI(t)
	read := func(dir, name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", "examples", dir, name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for _, name := range []string{"opening", "closing"} {
		if out, err := c.call(read("security-contributions", name), "--json", "ops", "save-investment-account"); err != nil {
			t.Fatal(err, out)
		}
	}
	request := read("security-report", "losses")
	out, err := c.call(request, "ops", "security-report", "--html")
	if err != nil || !strings.Contains(out, `data-symbol="B"`) || strings.Contains(out, `data-symbol="A"`) || !strings.Contains(out, "-5.00 USD") {
		t.Fatal(err, out)
	}
	out, err = c.call(request, "--json", "ops", "security-report")
	var result struct {
		Result struct {
			Rows         []struct{ Symbol string }
			FilteredGain struct{ Value struct{ Amount string } }
		}
	}
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || len(result.Result.Rows) != 1 || result.Result.Rows[0].Symbol != "B" || result.Result.FilteredGain.Value.Amount != "-5.00" {
		t.Fatal(err, out)
	}
	out, err = c.call(strings.Replace(request, `"ascending"`, `"sideways"`, 1), "--json", "ops", "security-report")
	if err == nil || !strings.Contains(out, "/view/direction") {
		t.Fatal(err, out)
	}
}
