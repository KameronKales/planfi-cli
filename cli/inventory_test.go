package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestInvestmentInventoryHouseholdCommands(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "household.sqlite")
	accounts := func(args ...string) []string { return append([]string{"invest", "accounts"}, args...) }
	human := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := cfg.Run(t.Context(), append([]string{"invest", "-db", db, "accounts"}, args...), nil, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if text := human("list"); !strings.Contains(text, "accounts add") {
		t.Fatal(text)
	}
	former := mustCommand(t, cfg, "", "", "invest", "accounts", "example")
	mustCommand(t, cfg, db, string(former), accounts("save", "-")...)
	human("add", "finch-current", "--name", "Current employer plan", "--owner", "Finch", "--custodian", "Cinder Custody", "--kind", "401k", "--balance", "2100.10", "--as-of", "2026-01-31")
	human("add", "river-hsa", "--name", "Health savings", "--owner", "River", "--custodian", "Birch Bank", "--kind", "hsa")
	human("add", "finch-hsa", "--name", "Health savings", "--owner", "Finch", "--custodian", "Birch Bank", "--kind", "hsa", "--balance", "0", "--as-of", "2026-01-31")
	human("add", "joint", "--name", "Joint brokerage", "--owner", "Finch", "--owner", "River", "--custodian", "Birch Bank", "--kind", "brokerage", "--balance", "500.07", "--as-of", "2026-01-31")
	var inventory planning.InvestmentInventory
	read := func(args ...string) planning.InvestmentInventory {
		t.Helper()
		var v planning.InvestmentInventory
		raw := mustCommand(t, cfg, db, "", accounts(args...)...)
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	inventory = read("list")
	if len(inventory.Accounts) != 5 || len(inventory.ByInstitution) != 2 || inventory.KnownBalanceTotal.String() != "8000.24" || inventory.UnknownBalanceCount != 1 {
		t.Fatal(inventory)
	}
	if f := read("list", "--owner", "River", "--custodian", "Birch Bank"); len(f.Accounts) != 2 || f.KnownBalanceTotal.String() != "500.07" {
		t.Fatal(f)
	}
	if f := read("list", "--kind", "401k", "--search", "Ash Works"); len(f.Accounts) != 1 || f.Accounts[0].Account.ID != "finch-former" {
		t.Fatal(f)
	}
	if listing := human("list"); !strings.Contains(listing, "$8000.24") || !strings.Contains(listing, "1 unknown") || !strings.Contains(listing, "2026-01-31") {
		t.Fatal(listing)
	}
	if detail := human("show", "former employer plan"); !strings.Contains(detail, "$4000.02") || !strings.Contains(detail, "Synthetic Equity Fund") {
		t.Fatal(detail)
	}
	if detail := human("show", "river-hsa"); !strings.Contains(detail, "unknown") {
		t.Fatal(detail)
	}
	if detail := human("show", "finch-hsa"); !strings.Contains(detail, "$0.00") {
		t.Fatal(detail)
	}
	r, err := command(t, cfg, db, "", accounts("show", "Health savings")...)
	if err == nil || !strings.Contains(r.Error.Message, "river-hsa") || !strings.Contains(r.Error.Message, "finch-hsa") {
		t.Fatal(r.Error, err)
	}
	var update planning.SaveInvestmentAccountRequest
	if err := json.Unmarshal(mustCommand(t, cfg, db, "", accounts("export", "finch-former")...), &update); err != nil {
		t.Fatal(err)
	}
	update.Account.Name = "Old company plan"
	raw, err := json.Marshal(update)
	if err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, string(raw), accounts("save", "-")...)
	r, err = command(t, cfg, db, string(raw), accounts("save", "-")...)
	if err == nil || r.Error.Code != "revision_conflict" {
		t.Fatal(r.Error, err)
	}
	if detail := human("show", "Old company plan"); !strings.Contains(detail, "$5400.07") {
		t.Fatal(detail)
	}
	if text := human("help"); !strings.Contains(text, "--balance USD") || !strings.Contains(text, "forecast") {
		t.Fatal(text)
	}
}

func TestPostTradeFromObservedOpeningLot(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "brokerage.sqlite")
	raw, err := os.ReadFile("../examples/brokerage-trades.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]map[string]any
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	// Enter the broker's existing six-share lot with $303 basis, then sell two at $60 with $2 fee.
	opening := fixture["statement"]
	delete(opening, "reconcileTrades")
	delete(opening, "revision")
	run := func(op string, q any) map[string]any {
		t.Helper()
		body, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		var result map[string]any
		if err = json.Unmarshal(mustCommand(t, cfg, db, string(body), "ops", op), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	run("save-investment-account", opening)
	overlap := fixture["buy"]
	overlap["trade"].(map[string]any)["date"] = "2026-02-02"
	overlap["trade"].(map[string]any)["shares"] = 1
	collision, _ := json.Marshal(overlap)
	if _, err := command(t, cfg, db, string(collision), "ops", "post-brokerage-trade"); err == nil {
		t.Fatal("buy reused an opening lot ID")
	}
	sale := fixture["sale"]
	sale["revision"] = 1
	sale["trade"].(map[string]any)["shares"] = 2
	out := run("post-brokerage-trade", sale)
	receipt := out["execution"].(map[string]any)
	if receipt["realizedGain"].(map[string]any)["amount"] != "17.00" || receipt["allocatedBasis"].(map[string]any)["amount"] != "101.00" {
		t.Fatal(receipt)
	}
	if receipt["acquired"] != "2026-01-05" || receipt["term"] != "short" {
		t.Fatal(receipt)
	}
	var display bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"invest", "-db", db, "accounts", "show", "juniper"}, nil, &display); err != nil || !strings.Contains(display.String(), "short-term, acquired 2026-01-05") {
		t.Fatal(display.String(), err)
	}
	// A copied household retains the original receipt and accepts a retry without reposting.
	copyPath := filepath.Join(t.TempDir(), "copy.sqlite")
	mustCommand(t, cfg, db, "", "data", "copy", copyPath)
	db = copyPath
	if got := run("post-brokerage-trade", sale); !reflect.DeepEqual(got, out) {
		t.Fatal(got)
	}
}

func TestDividendConvenienceCommand(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "dividend.sqlite")
	raw, err := os.ReadFile("../examples/brokerage-dividends.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Opening, Buy json.RawMessage
		Cash         struct{ Payment json.RawMessage }
	}
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, string(fixture.Opening), "invest", "accounts", "save", "-")
	mustCommand(t, cfg, db, string(fixture.Buy), "invest", "accounts", "trade", "-")
	d := mustCommand(t, cfg, db, string(fixture.Cash.Payment), "invest", "accounts", "dividend", "-")
	var receipt planning.InvestmentAccountDetail
	if err = json.Unmarshal(d, &receipt); err != nil || receipt.Dividend == nil || receipt.Dividend.Dividend.TaxCharacter != "unknown" {
		t.Fatal(string(d), err)
	}
	var out bytes.Buffer
	if err = cfg.Run(t.Context(), []string{"invest", "-db", db, "accounts", "show", "juniper"}, nil, &out); err != nil || !strings.Contains(out.String(), "income $50.00") {
		t.Fatal(out.String(), err)
	}
	malformed := strings.Replace(string(fixture.Cash.Payment), `"symbol":`, `"withholding": 8, "symbol":`, 1)
	if _, err = command(t, cfg, db, malformed, "invest", "accounts", "dividend", "-"); err == nil {
		t.Fatal("unknown dividend field accepted")
	}
}

func TestFractionalShareErrorPointersAndRetry(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "fraction.sqlite")
	raw, err := os.ReadFile("../examples/brokerage-dividends.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Opening, Buy json.RawMessage
		Reinvest     struct{ Payment json.RawMessage }
	}
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, string(fixture.Opening), "ops", "save-investment-account")
	mustCommand(t, cfg, db, string(fixture.Buy), "ops", "post-brokerage-trade")
	body := strings.Replace(string(fixture.Reinvest.Payment), `"shares": 1`, `"shares": 0.2500001`, 1)
	reply, err := command(t, cfg, db, body, "ops", "post-brokerage-dividend")
	if err == nil || reply.Error.Pointer != "/dividend/reinvestment/shares" {
		t.Fatal(reply.Error, err)
	}
	body = strings.Replace(body, "0.2500001", "25e-2", 1)
	receipt := mustCommand(t, cfg, db, body, "ops", "post-brokerage-dividend")
	again := mustCommand(t, cfg, db, strings.Replace(body, "25e-2", "0.250000", 1), "ops", "post-brokerage-dividend")
	if string(receipt) != string(again) {
		t.Fatal("equivalent decimal inputs changed the receipt")
	}
	var out bytes.Buffer
	if err = cfg.Run(t.Context(), []string{"invest", "-db", db, "accounts", "show", "juniper"}, nil, &out); err != nil || !strings.Contains(out.String(), "0.25 shares") {
		t.Fatal(out.String(), err)
	}
	bad := `{"account":"juniper","revision":3,"trade":{"id":"sale","date":"2026-02-01","side":"sell","symbol":"DEMO","lotId":"distribution-1","shares":0.250001,"price":{"currency":"USD","amount":"40"},"commission":{"currency":"USD","amount":"0"}}}`
	reply, err = command(t, cfg, db, bad, "ops", "post-brokerage-trade")
	if err == nil || reply.Error.Pointer != "/trade/shares" {
		t.Fatal(reply.Error, err)
	}
}

func TestSplitConvenienceCommandAndErrorPointer(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "split.sqlite")
	raw, err := os.ReadFile("../examples/brokerage-dividends.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct{ Opening, Buy json.RawMessage }
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, string(fixture.Opening), "invest", "accounts", "save", "-")
	mustCommand(t, cfg, db, string(fixture.Buy), "invest", "accounts", "trade", "-")
	body := `{"account":"juniper","revision":2,"split":{"id":"corp-1","date":"2026-01-06","symbol":"DEMO","newShares":2,"oldShares":1}}`
	bad := strings.Replace(body, `"newShares":2`, `"newShares":0`, 1)
	reply, err := command(t, cfg, db, bad, "invest", "accounts", "split", "-")
	if err == nil || reply.Error.Pointer != "/split/newShares" {
		t.Fatal(reply.Error, err)
	}
	result := mustCommand(t, cfg, db, body, "invest", "accounts", "split", "-")
	var detail planning.InvestmentAccountDetail
	if err := json.Unmarshal(result, &detail); err != nil || detail.Split == nil || len(detail.Split.Lots) != 1 {
		t.Fatal(string(result), err)
	}
	lot := detail.Split.Lots[0]
	if lot.Before != planning.WholeShares(10) || lot.After != planning.WholeShares(20) {
		t.Fatal(lot)
	}
	var out bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"invest", "-db", db, "accounts", "show", "juniper"}, nil, &out); err != nil || !strings.Contains(out.String(), "2 new for 1 old shares") {
		t.Fatal(out.String(), err)
	}
}

func TestActualInterestCLI(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "cash.sqlite")
	raw, err := os.ReadFile("../examples/brokerage-dividends.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct{ Opening json.RawMessage }
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, string(fixture.Opening), "invest", "accounts", "save", "-")
	q := `{"account":"juniper","revision":1,"interest":{"id":"sweep","date":"2026-01-03","amount":{"currency":"USD","amount":"4.17"}}}`
	bad := strings.Replace(q, "4.17", "0.00", 1)
	r, err := command(t, cfg, db, bad, "invest", "accounts", "interest", "-")
	if err == nil || r.Error.Pointer != "/interest/amount" {
		t.Fatal(r.Error, err)
	}
	mustCommand(t, cfg, db, q, "invest", "accounts", "interest", "-")
	var out bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"invest", "-db", db, "accounts", "show", "juniper"}, nil, &out); err != nil || !strings.Contains(out.String(), "Interest sweep, credited $4.17") {
		t.Fatal(out.String(), err)
	}
}

func TestNativeStatementDirectionsAndExport(t *testing.T) {
	requireSQLite(t)
	db := filepath.Join(t.TempDir(), "acct.sqlite")
	raw, err := os.ReadFile("../examples/native-currency-statement.json")
	if err != nil {
		t.Fatal(err)
	}
	cfg := cli.Config{}
	mustCommand(t, cfg, db, string(raw), "invest", "accounts", "save", "-")
	var text bytes.Buffer
	if err = cfg.Run(t.Context(), []string{"invest", "-db", db, "accounts", "show", "euro-reserve"}, nil, &text); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"100.00 EUR", "1.10 USD/EUR", "2026-01-30", "Synthetic custodian"} {
		if !strings.Contains(text.String(), s) {
			t.Fatal(text.String())
		}
	}
	var editable planning.SaveInvestmentAccountRequest
	if err = json.Unmarshal(mustCommand(t, cfg, db, "", "invest", "accounts", "export", "euro-reserve"), &editable); err != nil {
		t.Fatal(err)
	}
	if editable.NativeStatement == nil || editable.NativeStatement.Quote.Rate != "1.10" || editable.Revision != "1" || editable.Account.Balance != (planning.Balance{}) {
		t.Fatal(editable)
	}
	editable.Account.AsOf = "2026-02-28"
	editable.NativeStatement.Quote.Rate = "1.20"
	editable.NativeStatement.Quote.Date = "2026-02-27"
	body, _ := json.Marshal(editable)
	mustCommand(t, cfg, db, string(body), "invest", "accounts", "save", "-")
	var earlier planning.InvestmentInventory
	if err = json.Unmarshal(mustCommand(t, cfg, db, "", "invest", "accounts", "list", "--as-of", "2026-01-31"), &earlier); err != nil || earlier.KnownBalanceTotal.String() != "110.00" || earlier.Accounts[0].NativeStatement.Quote.Rate != "1.10" {
		t.Fatal(earlier, err)
	}
}

func TestInvestmentAccount529CLIAddAndShow(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "edu529.sqlite")

	var out bytes.Buffer
	err := cfg.Run(t.Context(), []string{
		"invest", "-db", db, "accounts", "add", "edu-529",
		"--name", "College 529",
		"--owner", "Finch",
		"--custodian", "Birch State 529",
		"--kind", "529",
		"--beneficiary", "Alex",
		"--opened-on", "2011-07-01",
		"--balance", "10000.00",
		"--as-of", "2025-07-01",
		"--contribution-basis", "8000.00",
	}, nil, &out)
	if err != nil {
		t.Fatalf("invest accounts add 529 failed: %v", err)
	}
	for _, want := range []string{"College 529 (edu-529)", "529", "Beneficiary: Alex", "Opened: 2011-07-01", "Balance: $10000.00 as of 2025-07-01", "Contribution basis: $8000.00"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("add output missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if err := cfg.Run(t.Context(), []string{"invest", "-db", db, "accounts", "show", "edu-529"}, nil, &out); err != nil {
		t.Fatalf("invest accounts show 529 failed: %v", err)
	}
	for _, want := range []string{"Beneficiary: Alex", "Opened: 2011-07-01", "Contribution basis: $8000.00"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("show output missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if err := cfg.Run(t.Context(), []string{"invest", "-db", db, "accounts", "help"}, nil, &out); err != nil {
		t.Fatalf("invest accounts help failed: %v", err)
	}
	if !strings.Contains(out.String(), "--beneficiary NAME") {
		t.Fatalf("help output missing --beneficiary flag:\n%s", out.String())
	}

	var detail planning.InvestmentAccountDetail
	raw := mustCommand(t, cfg, db, "", "invest", "accounts", "show", "edu-529")
	if err := json.Unmarshal(raw, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Account.Kind != "529" || detail.Account.Beneficiary != "Alex" ||
		detail.Account.OpenedOn != "2011-07-01" ||
		detail.Account.ContributionBasis == nil || detail.Account.ContributionBasis.Cents() != 800000 {
		t.Fatalf("unexpected 529 detail: %+v", detail)
	}

	// Non-529 kinds reject --beneficiary with invalid_input at /account/beneficiary.
	for _, kind := range []string{"brokerage", "hsa"} {
		resp, err := command(t, cfg, db, "", "invest", "accounts", "add", "bad-"+kind,
			"--name", "Bad "+kind,
			"--owner", "Finch",
			"--custodian", "Birch",
			"--kind", kind,
			"--beneficiary", "Alex",
		)
		if err == nil || resp.Error == nil || resp.Error.Code != "invalid_input" || resp.Error.Pointer != "/account/beneficiary" {
			t.Fatalf("kind %s with --beneficiary: got resp=%+v err=%v, want invalid_input at /account/beneficiary", kind, resp.Error, err)
		}
	}
}
