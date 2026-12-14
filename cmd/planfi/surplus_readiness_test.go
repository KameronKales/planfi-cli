package main

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

const readinessBroker = `{"account":{"id":"broker","name":"Example Brokerage","owners":["alex"],"institution":"Example Custodian","kind":"brokerage","asOf":"2020-01-01","balance":{"status":"known","value":{"currency":"USD","amount":"0.00"}}}}`

func surplusReadinessQuote(t *testing.T, c cliTest, date, through string) planning.InvestableSurplusResult {
	t.Helper()
	floor := planning.USDFromCents(5000000)
	q := planning.InvestableSurplusRequest{
		Date: date, ThroughDate: through, AccountID: "broker", ReserveFloor: &floor, ShareBps: new(10000),
	}
	raw, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	var cliResult planning.InvestableSurplusResult
	if err := json.Unmarshal(operationResult(t, c, string(raw), "ops", "investable-surplus"), &cliResult); err != nil {
		t.Fatal(err)
	}
	h, err := planning.OpenReadOnly(t.Context(), os.Getenv("PLANFI_DB"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	got, err := h.InvestableSurplus(t.Context(), q)
	if err != nil || !reflect.DeepEqual(cliResult, got) {
		t.Fatalf("Go %+v vs CLI %+v: %v", got, cliResult, err)
	}
	return got
}

func TestInvestableSurplusReadinessCardInputs(t *testing.T) {
	c := isolatedCLI(t)
	c.must(readinessBroker, "--json", "ops", "save-investment-account")
	budget := func(command, body string) json.RawMessage {
		t.Helper()
		return operationResult(t, c, body, "budget", command, "-")
	}
	budget("set-starting-cash", `{"as_of":"2030-01-01","cash_cents":6000000}`)
	budget("save-entry", `{"id":"rent","name":"Rent","kind":"expense","amount_cents":400000,"frequency":"once","start_date":"2030-01-09"}`)
	budget("save-card", `{"id":"everyday","name":"Everyday Card","closing_day":26,"payment_day":20}`)
	budget("save-card", `{"id":"later","name":"Later Card","closing_day":22,"payment_day":25}`)
	budget("set-card-allowance", `{"card_id":"later","payment_month":"2030-01","amount_cents":1000}`)
	quote := func(through, readiness, limit string, amount int64) planning.InvestableSurplusResult {
		t.Helper()
		out := surplusReadinessQuote(t, c, "2030-01-01", through)
		if out.Status != "quoted" || out.Readiness != readiness || out.LimitingDate != limit ||
			out.ProposedTransfer.Cents() != amount || out.CashCoverage != (planning.SurplusCashCoverage{
			Status: "complete", From: "2030-01-01", Through: through,
		}) || out.CashObservation.Kind != "opening" || out.CashObservation.AsOf != "2030-01-01" ||
			out.CashObservation.Amount.Cents() != 6000000 {
			t.Fatalf("quote: %+v", out)
		}
		return out
	}
	before := budget("list-plan", "{}")
	missing := quote("2030-01-20", "provisional", "2030-01-09", 600000)
	if len(missing.CardInputs) != 1 || missing.CardInputs[0].Status != "missing" ||
		missing.CardInputs[0].CardID != "everyday" || missing.CardInputs[0].PaymentDate != "2030-01-20" ||
		missing.CardInputs[0].StatementCloseDate != "2029-12-26" {
		t.Fatalf("missing card evidence: %+v", missing.CardInputs)
	}
	if _, known := missing.CardInputs[0].Amount.Value(); known {
		t.Fatal("missing statement reported a known amount")
	}
	nothingDue := quote("2030-01-19", "ready", "2030-01-09", 600000)
	if nothingDue.CardInputs == nil || len(nothingDue.CardInputs) != 0 {
		t.Fatalf("window excluded the due date: %+v", nothingDue.CardInputs)
	}
	if after := budget("list-plan", "{}"); string(before) != string(after) {
		t.Fatal("quote changed Budget records or revisions")
	}
	statement := budget("save-card-statement", `{"card_id":"everyday","payment_month":"2030-01","amount_cents":250000}`)
	booked := quote("2030-01-20", "ready", "2030-01-20", 350000)
	if len(booked.CardInputs) != 1 || booked.CardInputs[0].Status != "entered" {
		t.Fatalf("booked card evidence: %+v", booked.CardInputs)
	}
	if amount, known := booked.CardInputs[0].Amount.Value(); !known || amount.Cents() != 250000 {
		t.Fatal("booked statement amount did not round-trip")
	}
	withEstimate := quote("2030-01-25", "provisional", "2030-01-25", 349000)
	if len(withEstimate.CardInputs) != 2 || withEstimate.CardInputs[1].Status != "estimated" {
		t.Fatalf("estimated card evidence: %+v", withEstimate.CardInputs)
	}
	if amount, known := withEstimate.CardInputs[1].Amount.Value(); !known || amount.Cents() != 1000 {
		t.Fatal("estimated statement amount did not round-trip")
	}
	revision, err := json.Marshal(field[string](t, statement, "revision"))
	if err != nil {
		t.Fatal(err)
	}
	budget("save-card-statement", `{"card_id":"everyday","payment_month":"2030-01","amount_cents":0,"revision":`+string(revision)+`}`)
	zero := quote("2030-01-20", "ready", "2030-01-09", 600000)
	if len(zero.CardInputs) != 1 || zero.CardInputs[0].Status != "entered_zero" {
		t.Fatalf("booked zero evidence: %+v", zero.CardInputs)
	}
	if amount, known := zero.CardInputs[0].Amount.Value(); !known || amount.Cents() != 0 {
		t.Fatal("booked zero must be a known amount")
	}
}

func TestInvestableSurplusReadinessQuietCoverageGap(t *testing.T) {
	c := isolatedCLI(t)
	c.must(readinessBroker, "--json", "ops", "save-investment-account")
	c.must(`{"date":"2020-01-01","amount":{"currency":"USD","amount":"60000.00"}}`, "--json", "ops", "set-opening-cash")
	got := surplusReadinessQuote(t, c, "2030-01-01", "2030-01-03")
	if got.Readiness != "provisional" || got.LimitingDate != "2030-01-01" || got.ProposedTransfer.Cents() != 1000000 ||
		got.CashCoverage != (planning.SurplusCashCoverage{
			Status: "incomplete", From: "2030-01-01", Through: "2030-01-01", FirstUncoveredDate: "2030-01-02",
		}) {
		t.Fatalf("partial cash coverage: %+v", got)
	}
}
