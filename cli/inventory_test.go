package cli_test

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestInvestmentInventoryHouseholdCommands(t *testing.T) {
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
