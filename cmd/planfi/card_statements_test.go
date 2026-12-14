package main

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestUpcomingCardStatements(t *testing.T) {
	c := isolatedCLI(t)
	const request = `{"paymentMonth":"2031-01"}`
	read := func() []planning.UpcomingCardStatement {
		t.Helper()
		var rows []planning.UpcomingCardStatement
		raw := operationResult(t, c, request, "ops", "upcoming-card-statements")
		if err := json.Unmarshal(raw, &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if rows := read(); rows == nil || len(rows) != 0 {
		t.Fatalf("empty result: %v", rows)
	}

	put := func(name, body string) json.RawMessage {
		t.Helper()
		return operationResult(t, c, body, "budget", name, "-")
	}
	put("set-starting-cash", `{"as_of":"2030-12-01","cash_cents":10000}`)
	zulu := put("save-card", `{"id":"zulu","name":"Zulu Card","closing_day":26,"payment_day":20}`)
	put("save-card", `{"id":"alpha","name":"Alpha Card","closing_day":26,"payment_day":20}`)
	put("save-card", `{"id":"ahead","name":"Ahead Card","closing_day":31,"payment_day":31}`)
	want := []planning.UpcomingCardStatement{
		{CardID: "alpha", Name: "Alpha Card", StatementCloseDate: "2030-12-26", PaymentDate: "2031-01-20"},
		{CardID: "zulu", Name: "Zulu Card", StatementCloseDate: "2030-12-26", PaymentDate: "2031-01-20"},
		{CardID: "ahead", Name: "Ahead Card", StatementCloseDate: "2030-12-31", PaymentDate: "2031-01-31"},
	}
	if rows := read(); !reflect.DeepEqual(rows, want) {
		t.Fatalf("unbooked rows: %+v", rows)
	}

	put("save-card-statement", `{"card_id":"alpha","payment_month":"2031-01","amount_cents":0}`)
	put("save-card-statement", `{"card_id":"zulu","payment_month":"2031-01","amount_cents":1007}`)
	update, err := json.Marshal(map[string]any{
		"id": "zulu", "name": "Zulu Card", "closing_day": 31, "payment_day": 31,
		"revision": field[string](t, zulu, "revision"),
	})
	if err != nil {
		t.Fatal(err)
	}
	put("save-card", string(update))
	want[0].StatementEntered = true
	want[1].StatementEntered = true

	h, err := planning.OpenReadOnly(t.Context(), os.Getenv("PLANFI_DB"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	period := planning.CashCalendarPeriod{Month: "2030-12", ThroughMonth: "2031-01", ReserveFloor: planning.USDFromCents(9500)}
	before, err := h.CashCalendar(t.Context(), period)
	if err != nil {
		t.Fatal(err)
	}
	records := put("list-plan", "{}")
	for range 2 {
		goRows, err := h.UpcomingCardStatements(t.Context(), "2031-01")
		if err != nil || !reflect.DeepEqual(goRows, want) || !reflect.DeepEqual(read(), want) {
			t.Fatalf("booked cycles: %+v, want %+v: %v", goRows, want, err)
		}
	}
	march, err := h.UpcomingCardStatements(t.Context(), "2031-03")
	if err != nil || len(march) != 3 || march[2].CardID != "zulu" ||
		march[2].StatementCloseDate != "2031-02-28" || march[2].PaymentDate != "2031-03-31" {
		t.Fatalf("short month after schedule change: %+v %v", march, err)
	}
	after, err := h.CashCalendar(t.Context(), period)
	if err != nil || !reflect.DeepEqual(after, before) || string(records) != string(put("list-plan", "{}")) {
		t.Fatalf("statement lookup changed the calendar or saved records: %v", err)
	}
	var postings int
	for _, day := range after.Days {
		for _, p := range day.Postings {
			if p.ID != "@statement/zulu/2031-01" {
				continue
			}
			postings++
			cash, known := day.Closing.Value()
			if day.Date != "2031-01-20" || p.Amount.Cents() != 1007 || !known || cash.Cents() != 8993 {
				t.Fatalf("unexpected posting: %+v on %s", p, day.Date)
			}
		}
	}
	if postings != 1 {
		t.Fatalf("got %d booked payments, want 1", postings)
	}
	for _, body := range []string{`{}`, `{"paymentMonth":"2031-13"}`, `{"paymentMonth":"2031-1"}`} {
		raw, err := c.call(body, "--json", "ops", "upcoming-card-statements")
		var response envelope
		if parseErr := json.Unmarshal([]byte(raw), &response); parseErr != nil || err == nil ||
			response.APIVersion != 1 || response.OK || response.Error == nil ||
			response.Error.Code != "invalid_input" || response.Error.Pointer != "/paymentMonth" {
			t.Fatalf("invalid month: %s, %v", raw, err)
		}
	}
}

func TestUpcomingCardStatementsEmptyMemory(t *testing.T) {
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	rows, err := h.UpcomingCardStatements(t.Context(), "2031-01")
	if err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("empty memory result: %+v %v", rows, err)
	}
}
