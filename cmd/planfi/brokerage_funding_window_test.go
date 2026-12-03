package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestBrokerageFundingWindowCommand(t *testing.T) {
	c := isolatedCLI(t)
	f := bankFixture[surplusFixture](t, "investable-surplus")
	wire := func(v any) string {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	call := func(op string, request any) json.RawMessage {
		t.Helper()
		return operationResult(t, c, wire(request), "ops", op)
	}
	call("set-opening-cash", f.Opening)
	call("save-entry", map[string]planning.Entry{"entry": f.Bill.Entry})
	call("save-investment-account", f.Account)
	budget := call("budget-records", map[string]any{})
	holding := call("get-investment-account", map[string]string{"account": "broker"})
	prior := call("investable-surplus", f.Query)
	if bytes.Contains(prior, []byte("fundingSource")) || field[planning.USD](t, prior, "proposedTransfer").Cents() != 20000 {
		t.Fatalf("legacy quote: %s", prior)
	}
	if help := c.must("", "ops", "help"); !strings.Contains(help, "funding account") {
		t.Fatalf("source operation missing in help")
	}
	schema := operationResult(t, c, "", "ops", "schema", "investable-surplus")
	for _, name := range []string{"fundingSource", "targetTransfer", "earliestDate", "limitingConstraint", "sourceLimitingDate", "householdLimitingDate"} {
		if !bytes.Contains(schema, []byte(`"`+name+`"`)) {
			t.Fatalf("missing %s from published operation schema", name)
		}
	}
	usd := planning.USDFromCents
	day := "2026-01-01"
	base := planning.SurplusFundingSource{AccountID: "checking", Accounts: []planning.CashAccount{
		{ID: "checking", OpeningCash: &planning.DatedCash{Date: day, Amount: usd(120000)}, ReserveFloor: usd(10000), Entries: []planning.Entry{f.Bill.Entry}},
		{ID: "savings", OpeningCash: &planning.DatedCash{Date: day, Amount: usd(130000)}, ReserveFloor: usd(0), Entries: []planning.Entry{}},
	}}
	for _, tc := range []struct {
		name, transferDate, through                         string
		incoming, target, today, sourceCash, targetCapacity int64
		constraint, earliest                                string
		laterReturn                                         bool
	}{
		{"early", "2026-01-04", "2026-01-31", 60000, 20000, 20000, 70000, 20000, "household", day, false},
		{"late", "2026-01-07", "2026-01-31", 60000, 20000, 0, 10000, 20000, "source", "2026-01-07", false},
		{"source cap used once", "2026-01-04", "2026-01-31", 12500, 12500, 12500, 22500, 12500, "source", day, false},
		{"one cent too high", "2026-01-04", "2026-01-31", 12500, 12501, 12500, 22500, 0, "source", "", false},
		{"equal constraints", "2026-01-04", "2026-01-31", 20000, 20000, 20000, 30000, 20000, "both", day, false},
		{"future source reserve binds", "2026-01-07", "2026-01-31", 60000, 20000, 0, 10000, 0, "source", "", true},
		{"ending before later return", "2026-01-07", "2026-01-19", 60000, 20000, 0, 10000, 20000, "source", "2026-01-07", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := f.Query
			q.ThroughDate = tc.through
			source := base
			source.TargetTransfer = new(usd(tc.target))
			source.Transfers = []planning.CashTransfer{{ID: "topup", Date: tc.transferDate, From: "savings", To: "checking", Amount: usd(tc.incoming)}}
			if tc.laterReturn {
				source.Transfers = append(source.Transfers, planning.CashTransfer{ID: "return", Date: "2026-01-20", From: "checking", To: "savings", Amount: usd(55000)})
			}
			q.FundingSource = &source
			var out planning.InvestableSurplusResult
			if err := json.Unmarshal(call("investable-surplus", q), &out); err != nil {
				t.Fatal(err)
			}
			detail := out.FundingSource
			if detail == nil || detail.Target == nil || out.ProposedTransfer.Cents() != tc.today || out.LimitingDate != "2026-01-05" ||
				detail.LimitingDate != "2026-01-05" || detail.ClosingCash.Cents() != tc.sourceCash || detail.Available.Cents() != tc.sourceCash-10000 ||
				detail.HouseholdShare.Cents() != 20000 || detail.LimitingConstraint != tc.constraint || detail.Target.Amount.Cents() != tc.target {
				t.Fatalf("funding quote: %s", wire(out))
			}
			target := detail.Target
			if tc.earliest == "" {
				if target.Status != "not_feasible" || target.EarliestDate != "" || target.Capacity != nil || target.HouseholdLimitingDate != "" || target.SourceLimitingDate != "" || target.LimitingConstraint != "" {
					t.Fatalf("unavailable target: %+v", target)
				}
			} else {
				expectedLow := "2026-01-05"
				if tc.earliest != day {
					expectedLow = tc.earliest
				}
				if target.Status != "feasible" || target.EarliestDate != tc.earliest || target.Capacity == nil || target.Capacity.Cents() != tc.targetCapacity || target.SourceLimitingDate != expectedLow || target.HouseholdLimitingDate != expectedLow {
					t.Fatalf("feasible target: %+v", target)
				}
			}
		})
	}
	for _, test := range []struct{ name, pointer string }{
		{"unknown source", "/fundingSource/accounts/0/openingCash"},
		{"unbalanced schedules", "/fundingSource/accounts"},
		{"unknown funding ID", "/fundingSource/accountId"},
		{"zero target", "/fundingSource/targetTransfer"},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := base
			source.Accounts = append([]planning.CashAccount(nil), base.Accounts...)
			switch test.name {
			case "unknown source":
				source.Accounts[0].OpeningCash = nil
			case "unbalanced schedules":
				source.Accounts[0].Entries = []planning.Entry{}
			case "unknown funding ID":
				source.AccountID = "elsewhere"
			case "zero target":
				source.TargetTransfer = new(usd(0))
			}
			q := f.Query
			q.FundingSource = &source
			out, err := c.call(wire(q), "--json", "ops", "investable-surplus")
			var r envelope
			if decode := json.Unmarshal([]byte(out), &r); decode != nil || err == nil || r.OK || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Pointer != test.pointer {
				t.Fatalf("expected invalid_input at %s, got %+v, err=%v", test.pointer, r.Error, err)
			}
		})
	}
	if !bytes.Equal(budget, call("budget-records", map[string]any{})) || !bytes.Equal(holding, call("get-investment-account", map[string]string{"account": "broker"})) {
		t.Fatal("a funding quote changed saved Budget or Invest records")
	}
}
