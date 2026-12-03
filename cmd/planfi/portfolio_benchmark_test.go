package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestPortfolioBenchmarkWire(t *testing.T) {
	c := isolatedCLI(t)
	const op = "portfolio-performance"
	const base = `{"accountIds":["home"],"from":"2026-01-01","through":"2026-02-01","benchmark":`
	const prefix = `{"name":"Policy","source":"Fixture","currency":"USD","basis":"total_return","observations":`
	for _, v := range []struct{ benchmark, pointer string }{
		{prefix + `[{"date":"2026-01-01","level":0}]}`, "/benchmark/observations/0/level"},
		{prefix + `[{"date":"2026-01-01","level":1},{"date":"2026-01-01","level":2}]}`, "/benchmark/observations/1/date"},
		{prefix + `[{"date":"2026-01-01","level":1,"unexpected":true}]}`, "/benchmark/observations/0/unexpected"},
		{`{"name":"Policy","currency":"USD","basis":"price","observations":[]}`, "/benchmark/source"},
	} {
		out, callErr := c.call(base+v.benchmark+"}", "--json", "ops", op)
		var reply struct {
			Error struct{ Code, Pointer string }
		}
		if err := json.Unmarshal([]byte(out), &reply); err != nil || callErr == nil || reply.Error.Code != "invalid_input" || reply.Error.Pointer != v.pointer {
			t.Fatalf("expected %s; got %v, %s", v.pointer, callErr, out)
		}
	}
	const prior = `{"account":"home"}`
	for _, body := range []string{
		`{"account":{"id":"home","name":"Home","owners":["Robin"],"institution":"Demo","kind":"brokerage","asOf":"2026-01-01","balance":{"status":"known","value":{"currency":"USD","amount":"100.07"}}}}`,
		`{"revision":1,"account":{"id":"home","name":"Home","owners":["Robin"],"institution":"Demo","kind":"brokerage","asOf":"2026-02-01","balance":{"status":"known","value":{"currency":"USD","amount":"100.07"}}}}`,
	} {
		operationResult(t, c, body, "ops", "save-investment-account")
	}
	before := operationResult(t, c, prior, "ops", "investment-valuations")
	raw := operationResult(t, c, base+prefix+`[{"date":"2026-01-01","level":100},{"date":"2026-02-01","level":105}]}}`, "ops", op)
	var got struct {
		Benchmark struct {
			Active *float64 `json:"activeReturnPoints"`
		}
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.Benchmark.Active == nil || *got.Benchmark.Active != -5 {
		t.Fatalf("benchmark: %s", raw)
	}
	after := operationResult(t, c, prior, "ops", "investment-valuations")
	if !bytes.Equal(before, after) {
		t.Fatal("comparison changed statement history")
	}
}
