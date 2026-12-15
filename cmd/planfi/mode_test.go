package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
)

type unreadableInput struct{ t *testing.T }

func (r unreadableInput) Read([]byte) (int, error) { r.t.Fatal("unexpected stdin read"); return 0, nil }

type envelope struct {
	APIVersion int             `json:"apiVersion"`
	OK         bool            `json:"ok"`
	Result     json.RawMessage `json:"result"`
	Error      *struct {
		Code, Message, Path, Pointer, Source string
		Line, Column                         int
	} `json:"error"`
}

func TestPromptFreeCommandsDoNotReadOrCreateHousehold(t *testing.T) {
	db := filepath.Join(t.TempDir(), "never-created.sqlite")
	for _, tc := range []struct {
		args []string
		ok   bool
		code string
	}{
		{nil, true, ""},
		{[]string{"welcome"}, true, ""},
		{[]string{"invest"}, true, ""},
		{[]string{"budget"}, true, ""},
		{[]string{"ops", "examples"}, true, ""},
		{[]string{"ops", "list"}, true, ""},
		{[]string{"ops", "list", "forecast"}, false, "invalid_input"},
		{[]string{"ops", "schema", "list"}, false, "invalid_input"},
		{[]string{"ops", "example", "retire-and-buy"}, true, ""},
		{[]string{"ops", "example", "unknown"}, false, "invalid_input"},
		{[]string{"ops", "example", "a", "b"}, false, "invalid_input"},
		{[]string{"ops", "examples", "a"}, false, "invalid_input"},
		{[]string{"invest", "start"}, false, "interactive_required"},
		{[]string{"budget", "start"}, false, "interactive_required"},
		{[]string{"invest", "accounts", "setup"}, false, "interactive_required"},
		{[]string{"invest", "backtest"}, false, "input_required"},
		{[]string{"invest", "calculate", "emergency-fund"}, false, "input_required"},
		{[]string{"data", "quotes", "-watch", "10s"}, false, "command_failed"},
		{[]string{"--interactive"}, false, "command_failed"},
	} {
		var out bytes.Buffer
		args := append([]string{"--json", "--db", db}, tc.args...)
		err := cli.Run(context.Background(), args, unreadableInput{t}, &out)
		var e envelope
		if dec := json.Unmarshal(out.Bytes(), &e); dec != nil || e.APIVersion != 1 || e.OK != tc.ok || (err == nil) != tc.ok || !tc.ok && (e.Error == nil || e.Error.Code != tc.code) {
			t.Fatalf("%v: %v %s", tc.args, err, out.String())
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("created household", err)
	}
}

func TestWelcomeAndGuidedSessionsShareBufferedInput(t *testing.T) {
	c := isolatedCLI(t)
	// One stream contains the launcher choices, all guided answers and quit.
	answers := "oops\n4\n1\n40\n65\n90\n25000\n5000\n300\n36000\n5\n2\n2\n2026-01-01\n4500\n4\n3\n5\n"
	got := c.must(answers, "--interactive", "welcome")
	for _, want := range []string{"Welcome to PlanFi.", "Enter a number", "--json version", "Saved scenario: default", "PlanFi Budget", "Household review"} {
		if !strings.Contains(got, want) {
			t.Fatalf("did not find %q in %s", want, got)
		}
	}
	if got := c.must("", "--non-interactive", "invest", "extract"); !json.Valid([]byte(got)) {
		t.Fatal(got)
	}
}

func TestAppInvocationWithOwnDatabase(t *testing.T) {
	c := isolatedCLI(t)
	db := filepath.Join(c.dir, "app database.sqlite")
	call := func(body string, args ...string) envelope {
		t.Helper()
		out := c.must(body, append([]string{"--db", db, "--json"}, args...)...)
		var e envelope
		if err := json.Unmarshal([]byte(out), &e); err != nil || !e.OK || e.APIVersion != 1 {
			t.Fatal(out, err)
		}
		return e
	}
	p := example(t)
	for i := 0; i < 2; i++ {
		var receipt struct {
			Imported        int
			AlreadyImported int `json:"alreadyImported"`
		}
		e := call(p, "data", "migrate", "-")
		if err := json.Unmarshal(e.Result, &receipt); err != nil || receipt.Imported != 1-i || receipt.AlreadyImported != i {
			t.Fatal(string(e.Result), err)
		}
	}
	call("", "invest", "edit", "stocks.monthlyContribution", `{"currency":"USD","amount":"10.00"}`)
	call("", "invest", "forecast", "-monthly", "-months", "2", "@default")
	call(`{"as_of":"2024-06-01","cash_cents":1000}`, "budget", "set-starting-cash", "-")
	e := call("", "invest", "use-budget-cash", "-month", "opening", "-link")
	if !strings.Contains(string(e.Result), `"linked":true`) {
		t.Fatal(string(e.Result))
	}
	e = call("", "review", "-as-of", "2024-06-30")
	if !strings.Contains(string(e.Result), `"cashValue":10`) {
		t.Fatal(string(e.Result))
	}
	if _, err := os.Stat(os.Getenv("PLANFI_DB")); !os.IsNotExist(err) {
		t.Fatal("wrote to default household", err)
	}
}

func TestFirstLaunchContextualHelp(t *testing.T) {
	db := filepath.Join(t.TempDir(), "absent.sqlite")
	for _, tc := range []struct {
		args []string
		want string
	}{{[]string{"invest"}, "planfi invest"}, {[]string{"budget"}, "planfi budget"}, {[]string{"help", "invest", "calculate"}, "emergency-fund"}, {[]string{"help", "budget", "set-starting-cash"}, "cash_cents"}, {[]string{"help", "ops", "forecast"}, "planfi ops example"}, {[]string{"ops", "investment-target", "--help"}, "planfi invest example investment-target"}, {[]string{"ops", "help", "save-entry"}, "Writes to the selected household"}, {[]string{"ops", "use-budget-cash", "-h"}, "revision"}, {[]string{"help", "data"}, "planfi data"}, {[]string{"help", "review"}, "-as-of"}} {
		var out bytes.Buffer
		if err := cli.Run(t.Context(), append([]string{"--db", db}, tc.args...), strings.NewReader(""), &out); err != nil || !strings.Contains(out.String(), tc.want) {
			t.Fatalf("%v: %v %s", tc.args, err, out.String())
		}
	}
	c := isolatedCLI(t)
	var ops []struct{ Name string }
	if err := json.Unmarshal([]byte(c.must("", "ops", "catalog")), &ops); err != nil {
		t.Fatal(err)
	}
	for _, op := range ops {
		var out bytes.Buffer
		err := cli.Run(t.Context(), []string{"--json", "--db", db, "ops", op.Name, "--help"}, unreadableInput{t}, &out)
		var result envelope
		if err != nil || json.Unmarshal(out.Bytes(), &result) != nil || !result.OK || !strings.Contains(string(result.Result), "planfi ops schema "+op.Name) {
			t.Fatal(op.Name, err, out.String())
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("help opened a household: %v", err)
	}
	answers := "40\n65\n90\n25000\n5000\n300\n36000\n5\n2\n"
	if got := c.must(answers, "invest"); !strings.Contains(got, "Saved scenario") {
		t.Fatal(got)
	}
}

func TestOperationListAlias(t *testing.T) {
	c := isolatedCLI(t)
	unusedDB := filepath.Join(c.dir, "unused-catalog.sqlite")
	for _, mode := range [][]string{{}, {"--json"}} {
		for _, filter := range [][]string{{}, {"-access", "read", "-exclude-deprecated"}} {
			base := append(append([]string{}, mode...), "--db", unusedDB)
			catalog := c.must("", append(append(append([]string{}, base...), "ops", "catalog"), filter...)...)
			if got := c.must("", append(append(append([]string{}, base...), "ops", "list"), filter...)...); got != catalog {
				t.Fatalf("list and catalog returned different registries for mode=%v filter=%v", mode, filter)
			}
		}
	}
	if _, err := os.Stat(unusedDB); !os.IsNotExist(err) {
		t.Fatal("ops catalog/list created the unused database")
	}
	for _, args := range [][]string{{"ops", "catalog", "--help"}, {"ops", "list", "--help"}, {"help", "ops", "catalog"}} {
		help := c.must("", args...)
		for _, want := range []string{"ops list", "ops catalog", "ops schema NAME", "ops examples", "-access", "-exclude-deprecated", "none, read, write, action-dependent"} {
			if !strings.Contains(help, want) {
				t.Errorf("%v help lacks %q", args, want)
			}
		}
	}
	opsHelp := c.must("", "help", "ops")
	for _, want := range []string{"-access", "-exclude-deprecated"} {
		if !strings.Contains(opsHelp, want) {
			t.Errorf("help ops lacks %q", want)
		}
	}
}

func TestOperationRequestFilename(t *testing.T) {
	c := isolatedCLI(t)
	raw := c.must("", "invest", "example", "investment-target")
	file := c.write("my goal.json", raw)
	db := filepath.Join(c.dir, "from file.sqlite")
	var fileOut bytes.Buffer
	if err := cli.Run(t.Context(), []string{"--json", "--db", db, "ops", "investment-target", file}, unreadableInput{t}, &fileOut); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--json", "ops", "investment-target"}, {"--json", "ops", "investment-target", "-"}} {
		if got := c.must(raw, args...); got != fileOut.String() {
			t.Fatal(got, fileOut.String())
		}
	}
	for _, tc := range []struct {
		args           []string
		code, contains string
	}{{[]string{"investment-target", "-"}, "input_required", "planfi help ops investment-target"}, {[]string{"investment-target", filepath.Join(c.dir, "missing.json")}, "invalid_input", "missing.json"}, {[]string{"forecast", "a", "b"}, "invalid_input", "supply one input"}, {[]string{"forecast", "--json"}, "invalid_input", "before ops"}, {[]string{"examples", file}, "invalid_input", "usage"}, {[]string{"forecast", c.write("oversized.json", strings.Repeat(" ", (4<<20)+1))}, "invalid_input", "4 MiB"}} {
		out, err := c.call("", append([]string{"--json", "--db", db, "ops"}, tc.args...)...)
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.Error == nil || e.Error.Code != tc.code || !strings.Contains(e.Error.Message, tc.contains) {
			t.Fatal(tc, out)
		}
	}
	bad := c.write("broken.json", strings.Replace(raw, "USD", "EUR", 1))
	out, err := c.call("", "--json", "ops", "investment-target", bad)
	var e envelope
	if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.Error == nil || e.Error.Pointer != "/initialBalance/currency" {
		t.Fatal(out)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("stateless file request opened the household")
	}
	write := c.write("opening.json", `{"date":"2026-01-01","amount":{"currency":"USD","amount":"125.50"}}`)
	c.must("", "--db", db, "ops", "set-opening-cash", write)
	if out := c.must("{}", "--db", db, "ops", "budget-records", "-"); !strings.Contains(out, "125.50") {
		t.Fatal(out)
	}
}

func TestPublicTypoRecovery(t *testing.T) {
	db := filepath.Join(t.TempDir(), "unused.sqlite")
	for _, tc := range []struct {
		args      []string
		code, tip string
	}{
		{[]string{"invset"}, "command_failed", "planfi invest?"},
		{[]string{"ops", "forcast"}, "invalid_input", "planfi ops forecast?"},
		{[]string{"ops", "schema", "investment_tArget"}, "invalid_input", "planfi ops schema investment-target?"},
		{[]string{"ops", "tax-lots"}, "invalid_input", "planfi invest example tax-lots | planfi --json invest calculate tax-lots -"},
		{[]string{"invest", "calculate", "tax-lot"}, "command_failed", "planfi invest calculate tax-lots?"},
		{[]string{"invest", "calculate", "investment-target"}, "command_failed", "planfi --json ops investment-target"},
		{[]string{"invest", "calculate", "plan"}, "command_failed", "planfi --json ops forecast"},
		{[]string{"invest", "example", "does-not-exist"}, "command_failed", "see planfi invest calculators"},
		{[]string{"invest", "calclators"}, "command_failed", "planfi invest calculators?"},
		{[]string{"budget", "set-starting-cas"}, "command_failed", "planfi budget set-starting-cash?"},
	} {
		var out bytes.Buffer
		err := cli.Run(t.Context(), append([]string{"--json", "--db", db}, tc.args...), unreadableInput{t}, &out)
		var e envelope
		if err == nil || json.Unmarshal(out.Bytes(), &e) != nil || e.OK || e.Error == nil || e.Error.Code != tc.code || !strings.Contains(e.Error.Message, tc.tip) {
			t.Fatal(tc, out.String())
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("typo executed a household operation")
	}
	c := isolatedCLI(t)
	sample := c.must("", "invest", "example", "tax-lots")
	result := operationResult(t, c, sample, "invest", "calculate", "tax-lots", "-")
	if field[float64](t, result, "afterTaxProceeds") != 7000 {
		t.Fatal(string(result))
	}
}

func TestForecastSyntaxLocation(t *testing.T) {
	c := isolatedCLI(t)
	for _, tc := range []struct {
		name, op, body, token string
		line, column          int
		fromFile              bool
	}{
		{"bare-file", "forecast", "{\n  \"stocks\": x}", "invalid character", 2, 13, true},
		{"wrapped-stdin", "validate-forecast", "{\r\n  \"plan\": {\r\n    \"age\": x}}", "invalid character", 3, 12, false},
		{"trailing-second-value", "forecast-summary", "{}\n  {}", "after top-level value", 2, 3, true},
		{"end-after-newline", "forecast", "{\"plan\":\n", "unexpected end", 2, 1, false},
		{"end-after-digit", "validate-forecast", "{\"months\":12", "unexpected end", 1, 13, true},
		{"unicode", "forecast-summary", "{\"é🚀\": x}", "invalid character", 1, 8, false},
		{"bad-final-byte", "forecast", "{\"a\":x", "invalid character", 1, 6, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			arg, source, body := "-", "stdin", tc.body
			if tc.fromFile {
				arg = c.write("mistake.json", tc.body)
				source, body = arg, ""
			}
			out, err := c.call(body, "--json", "ops", tc.op, arg)
			var e envelope
			if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.APIVersion != 1 || e.Error == nil ||
				e.Error.Code != "invalid_input" || e.Error.Source != source || e.Error.Line != tc.line ||
				e.Error.Column != tc.column || e.Error.Pointer != "" || !strings.Contains(e.Error.Message, tc.token) {
				t.Fatal(out)
			}
			_, human := c.call(body, "ops", tc.op, arg)
			if human == nil || !strings.Contains(human.Error(), fmt.Sprintf("%s:%d:%d:", source, tc.line, tc.column)) {
				t.Fatalf("human error = %v", human)
			}
		})
	}

	original := c.must("", "ops", "example")
	for _, bad := range []struct{ body, pointer string }{
		{body: "[]"}, {body: "null"}, {body: "true"},
		{strings.Replace(original, `"25000.00"`, `"25.000"`, 1), "/plan/stocks/initialValue/amount"},
	} {
		out, err := c.call(bad.body, "--json", "ops", "forecast", "-")
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.Error == nil ||
			e.Error.Source != "" || e.Error.Line != 0 || e.Error.Column != 0 || e.Error.Pointer != bad.pointer ||
			e.Error.Code != "invalid_input" {
			t.Fatal(out)
		}
	}
	for _, ctl := range []struct {
		body, ending string
		rows         int
	}{
		{original, "36187.26", 13},
		{strings.Replace(original, `"months":12`, `"months":1`, 1), "30506.00", 2},
	} {
		var e envelope
		out := c.must(ctl.body, "--json", "ops", "forecast")
		var rows []struct{ NetWorth struct{ Amount string } }
		if json.Unmarshal([]byte(out), &e) != nil || !e.OK || json.Unmarshal(e.Result, &rows) != nil ||
			len(rows) != ctl.rows || rows[0].NetWorth.Amount != "30000.00" || rows[len(rows)-1].NetWorth.Amount != ctl.ending {
			t.Fatal(out)
		}
	}
	if _, err := os.Stat(filepath.Join(c.dir, "household.sqlite")); !os.IsNotExist(err) {
		t.Fatal("forecast diagnostic wrote a household", err)
	}
}
