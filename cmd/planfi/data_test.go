package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

type cliTest struct {
	t   *testing.T
	dir string
}

func isolatedCLI(t *testing.T) cliTest {
	dir := t.TempDir()
	t.Setenv("PLANFI_DB", filepath.Join(dir, "household.sqlite"))
	return cliTest{t, dir}
}
func (c cliTest) call(body string, args ...string) (string, error) {
	var out bytes.Buffer
	err := cli.Run(context.Background(), args, strings.NewReader(body), &out)
	return out.String(), err
}
func (c cliTest) must(body string, args ...string) string {
	c.t.Helper()
	out, err := c.call(body, args...)
	if err != nil {
		c.t.Fatalf("%v: %v", args, err)
	}
	return out
}
func (c cliTest) write(name, content string) string {
	c.t.Helper()
	p := filepath.Join(c.dir, name)
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		c.t.Fatal(err)
	}
	return p
}
func example(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../examples/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
func (c cliTest) cash(want float64) {
	c.t.Helper()
	var plan struct {
		Cash struct{ InitialValue planning.USD }
	}
	s := c.must("", "invest", "extract", "@")
	if err := json.Unmarshal([]byte(s), &plan); err != nil || plan.Cash.InitialValue.String() != fmt.Sprintf("%.2f", want) {
		c.t.Fatalf("cash %v, want %v (%v)", plan.Cash.InitialValue, want, err)
	}
}
func TestIndependentAndLinkedMonthlyCash(t *testing.T) {
	c := isolatedCLI(t)
	saved := c.write("plan.json", example(t))
	c.must("", "data", "migrate", saved)
	base := c.must("", "invest", "forecast", "@")
	var before, after any
	file := c.must("", "invest", "forecast", saved)
	if err := json.Unmarshal([]byte(file), &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(base), &after); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("migration changed forecast")
	}
	c.cash(5000)
	if _, err := c.call("", "invest", "use-budget-cash", "-link"); err == nil {
		t.Fatal("linked without a budget")
	}
	c.must(`{"as_of":"2024-01-01","cash_cents":100001}`, "budget", "set-starting-cash", "-")
	c.must(`{"id":"bill","kind":"expense","name":"Bill","amount_cents":1201,"frequency":"monthly","start_date":"2024-01-02"}`, "budget", "save-entry", "-")
	c.cash(5000)
	if got := c.must("", "invest", "use-budget-cash", "-month", "2024-02", "-link"); !strings.Contains(got, "projected Budget cash of $975.99") {
		t.Fatal(got)
	}
	c.cash(975.99)
	if base == c.must("", "invest", "forecast", "@") {
		t.Fatal("linked forecast ignored cash source")
	}
	c.must(`{"month":"2024-01","actual_cash_cents":90124}`, "budget", "confirm-month-end", "-")
	c.cash(889.23)
	c.must("", "invest", "use-budget-cash", "-link", "-month", "latest")
	c.cash(901.24)
	c.must(`{"month":"2024-02","actual_cash_cents":78999}`, "budget", "confirm-month-end", "-")
	c.cash(789.99)
	c.must("", "invest", "edit", "stocks.monthlyContribution.amount", `"400.00"`)
	if got := c.must("", "invest", "use-budget-cash", "-status"); !strings.Contains(got, "reconciled Budget cash of $789.99 as of 2024-02-29") {
		t.Fatal(got)
	}
	c.must("", "invest", "use-budget-cash", "-unlink")
	c.cash(5000)
	c.must("", "invest", "use-budget-cash", "-month", "2024-01")
	c.cash(901.24)
	c.must(`{"month":"2024-03","actual_cash_cents":50000}`, "budget", "confirm-month-end", "-")
	c.cash(901.24)
	c.must("", "data", "migrate", saved)
	c.cash(901.24)
	if _, err := c.call("", "invest", "use-budget-cash", "-month", "1901-01", "-link"); err == nil {
		t.Fatal("accepted uncovered month")
	}
	c.cash(901.24)
}
func TestImportAtomicRoundTrip(t *testing.T) {
	c := isolatedCLI(t)
	base, err := planwire.ToEngine([]byte(example(t)))
	if err != nil {
		t.Fatal(err)
	}
	plan := strings.Replace(string(base), `"age":`, `"extension":{"v":9007199254740993,"optional":null,"list":[]}, "age":`, 1)
	file := c.write("individual.json", plan)
	prices := c.write("prices.json", `{"EXAMPLE":-3}`)
	if _, err := c.call("", "data", "migrate", "-prices", prices, file); err == nil {
		t.Fatal("invalid price accepted")
	}
	if _, err := c.call("", "invest", "extract", "@"); err == nil {
		t.Fatal("failed import retained plan")
	}
	c.write("prices.json", `{"EXAMPLE":25}`)
	c.must("", "data", "migrate", "-prices", prices, file)
	c.must("", "invest", "edit", "age", "41")
	if got := c.must("", "invest", "extract", "@"); strings.Contains(got, "extension") {
		t.Fatal("unknown historical extension leaked into the public plan")
	}
	originalHash := fmt.Sprintf("%x", sha256.Sum256([]byte(plan)))
	if got := c.must("", "data", "original", originalHash); got != plan {
		t.Fatal("historical input, including the exact extension integer, was not archived")
	}
	backup := func(last string) string {
		return fmt.Sprintf(`{"version":"1.1.0","data":{"models":[{"id":"one","name":"Baseline","input":%s},{"id":%q,"name":"Other","input":%s}],"snapshots":{"one":[]},"netWorthHistory":[],"theme":{"mode":"light"}}}`, plan, last, plan)
	}
	bad := c.write("conflict.json", backup("default"))
	if _, err := c.call("", "data", "migrate", bad); err == nil {
		t.Fatal("overwrote scenario")
	}
	if _, err := c.call("", "invest", "extract", "@one"); err == nil {
		t.Fatal("partial import")
	}
	raw := backup("two") + "\n"
	path := c.write("backup.json", raw)
	c.must("", "data", "migrate", path)
	c.must("", "data", "migrate", path)
	c.must("", "invest", "forecast", "@two")
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
	if got := c.must("", "data", "original", hash); got != raw {
		t.Fatal("browser backup bytes changed")
	}
	if got := c.must("", "data", "list"); !strings.Contains(got, hash) {
		t.Fatal("missing backup receipt")
	}
	if original, err := os.ReadFile(file); err != nil || string(original) != plan {
		t.Fatal("input file changed", err)
	}
}
