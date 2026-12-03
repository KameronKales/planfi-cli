package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeededSpendingCommand(t *testing.T) {
	c := isolatedCLI(t)
	db := filepath.Join(c.dir, "unused.sqlite")
	body := `{"startingBalance":{"currency":"USD","amount":"10.06"},"withdrawals":[{"currency":"USD","amount":"10.07"}],"pathCount":1,"seed":0,"history":{"firstMonth":"2020-01","source":"flat","equityReturns":[0]}}`
	out := c.must(body, "--db", db, "--json", "ops", "simulate-spending-paths")
	if !strings.Contains(out, `"worstUnpaid":{"currency":"USD","amount":"0.01"}`) {
		t.Fatal(out)
	}
	for _, bad := range []struct{ from, to, pointer string }{
		{`"seed":0,`, "", "/seed"}, {`"seed":0`, `"seed":-1`, "/seed"}, {`"seed":0`, `"seed":4294967296`, "/seed"},
		{`"seed":0`, `"seed":0,"blockMonths":2`, "/blockMonths"}, {`"seed":0`, `"seed":0,"equityAllocation":0.5`, "/history/bondReturns"},
		{`"equityReturns":[0]`, `"equityReturns":[null]`, "/history/equityReturns/0"}, {`"firstMonth":"2020-01"`, `"firstMonth":"wrong"`, "/history/firstMonth"},
	} {
		out, err := c.call(strings.Replace(body, bad.from, bad.to, 1), "--db", db, "--json", "ops", "simulate-spending-paths")
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.Error == nil || e.Error.Pointer != bad.pointer {
			t.Fatal(bad.pointer, out, err)
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
