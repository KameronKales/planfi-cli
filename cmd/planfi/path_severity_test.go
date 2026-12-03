package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPathSeverityCommand(t *testing.T) {
	c := isolatedCLI(t)
	db := filepath.Join(c.dir, "never-opened.sqlite")
	body := `{"startingBalance":{"currency":"USD","amount":"99.99"},"withdrawals":[{"currency":"USD","amount":"100.00"}],"paths":[{"id":"flat","equityReturns":[0]}]}`
	var got envelope
	out := c.must(body, "--db", db, "--json", "ops", "assess-spending-paths")
	if json.Unmarshal([]byte(out), &got) != nil || !got.OK || !strings.Contains(string(got.Result), `"meanUnpaidFailed":{"currency":"USD","amount":"0.01"}`) {
		t.Fatal(out)
	}
	for _, bad := range []struct{ from, to, pointer string }{
		{`"equityReturns":[0]`, `"equityReturns":[null]`, "/paths/0/equityReturns/0"},
		{`"paths":`, `"equityAllocation":0.6,"paths":`, "/paths/0/bondReturns"},
		{`"paths":`, `"scenarioCount":20,"paths":`, "/scenarioCount"},
		{`"equityReturns":[0]`, `"equityReturns":null`, "/paths/0/equityReturns"},
	} {
		out, err := c.call(strings.Replace(body, bad.from, bad.to, 1), "--db", db, "--json", "ops", "assess-spending-paths")
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || e.Error.Code != "invalid_input" || e.Error.Pointer != bad.pointer {
			t.Fatalf("want %s, got %s (%v)", bad.pointer, out, err)
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("standalone operation touched household: %v", err)
	}
}
