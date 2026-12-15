package main

import (
	"encoding/json"
	"errors"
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

func TestSaveCardAndStatementParityAndRevisionChecks(t *testing.T) {
	c := isolatedCLI(t)
	ctx := t.Context()

	// Seed opening cash ($1,000.00 on 2030-12-01), card schedule via typed CLI,
	// card allowance ($400.00/mo), and a recurring card charge ($50.00/mo).
	operationResult(t, c, `{"date":"2030-12-01","amount":{"currency":"USD","amount":"1000.00"}}`, "ops", "set-opening-cash")

	var cliCard planning.SavedCard
	rawCard := operationResult(t, c, `{"id":"everyday","name":"Everyday Card","closingDay":26,"paymentDay":20}`, "ops", "save-card")
	if err := json.Unmarshal(rawCard, &cliCard); err != nil {
		t.Fatal(err)
	}
	if cliCard.ID != "everyday" || cliCard.Name != "Everyday Card" || cliCard.ClosingDay != 26 || cliCard.PaymentDay != 20 || cliCard.Revision == "" {
		t.Fatalf("unexpected CLI SavedCard: %+v", cliCard)
	}

	// Set a $400.00 allowance starting in payment month 2031-01 and a $50.00 recurring card charge so 2031-01 has a $400.00 estimate.
	operationResult(t, c, `{"payment_month":"2031-01","card_id":"everyday","amount_cents":40000}`, "budget", "set-card-allowance", "-")
	operationResult(t, c, `{"entry":{"id":"streaming","name":"Streaming","kind":"expense","frequency":"monthly","startDate":"2030-12-05","cardId":"everyday","amount":{"currency":"USD","amount":"50.00"}}}`, "ops", "save-entry")

	h, err := planning.Open(ctx, os.Getenv("PLANFI_DB"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Before booking, 2031-01-20 carries the $400.00 estimate and 2030-12-26 close has no cash debit.
	calPeriod := planning.CashCalendarPeriod{Month: "2030-12", ThroughMonth: "2031-01"}
	beforeCal, err := h.CashCalendar(ctx, calPeriod)
	if err != nil {
		t.Fatal(err)
	}
	checkCalendarDay := func(cal planning.CashCalendar, wantDate string, wantClosingCents int64, wantPostings int, wantStmtID string, wantStmtCents *int64) {
		t.Helper()
		found := false
		for _, day := range cal.Days {
			if day.Date != wantDate {
				continue
			}
			found = true
			closing, known := day.Closing.Value()
			if !known || closing.Cents() != wantClosingCents {
				t.Fatalf("day %s closing = %v (known=%v), want %d cents", wantDate, closing, known, wantClosingCents)
			}
			if len(day.Postings) != wantPostings {
				t.Fatalf("day %s postings = %+v, want %d", wantDate, day.Postings, wantPostings)
			}
			if wantStmtCents != nil {
				var count int
				for _, p := range day.Postings {
					if p.ID == wantStmtID {
						count++
						if p.Amount.Cents() != *wantStmtCents {
							t.Fatalf("day %s statement amount = %d, want %d", wantDate, p.Amount.Cents(), *wantStmtCents)
						}
					}
				}
				if count != 1 {
					t.Fatalf("day %s statement posting count for %s = %d, want 1", wantDate, wantStmtID, count)
				}
			}
		}
		if !found {
			t.Fatalf("date %s missing from calendar", wantDate)
		}
	}
	estCents := int64(40000)
	checkCalendarDay(beforeCal, "2030-12-26", 100000, 0, "", nil)
	checkCalendarDay(beforeCal, "2031-01-20", 60000, 1, "@statement/everyday/2031-01", &estCents)

	// AC 1: Stale revision on SaveCard fails in both Go and CLI with zero writes.
	beforeState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	beforePlan := string(operationResult(t, c, "{}", "budget", "list-plan", "-"))
	for _, badRev := range []planning.Revision{"", "stale-rev"} {
		if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
			ID: "everyday", Name: "Should Fail", ClosingDay: 15, PaymentDay: 10, Revision: badRev,
		}); !errors.Is(err, planning.ErrRevisionConflict) {
			t.Fatalf("Go SaveCard(%q) err = %v, want ErrRevisionConflict", badRev, err)
		}
		reqBytes, _ := json.Marshal(map[string]any{
			"id": "everyday", "name": "Should Fail", "closingDay": 15, "paymentDay": 10, "revision": string(badRev),
		})
		rawErr, err := c.call(string(reqBytes), "--json", "ops", "save-card")
		var env envelope
		if parseErr := json.Unmarshal([]byte(rawErr), &env); parseErr != nil || err == nil || env.Error == nil || env.Error.Code != "revision_conflict" {
			t.Fatalf("CLI save-card(%q) expected revision_conflict, got %s (err=%v)", badRev, rawErr, err)
		}
	}
	if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
		ID: "brand-new", Name: "Brand New", ClosingDay: 12, PaymentDay: 8, Revision: "unexpected",
	}); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("Go SaveCard(new with revision) err = %v, want ErrRevisionConflict", err)
	}
	afterConflictState, err := h.StateSummary(ctx)
	if err != nil || afterConflictState.Digest != beforeState.Digest || string(operationResult(t, c, "{}", "budget", "list-plan", "-")) != beforePlan {
		t.Fatal("stale SaveCard conflict mutated household state")
	}

	// Go updates the card created by typed CLI using its returned revision (parity on the same schedule).
	goUpdatedCard, err := h.SaveCard(ctx, planning.SaveCardRequest{
		ID: "everyday", Name: "Everyday Primary", ClosingDay: 26, PaymentDay: 20, Revision: cliCard.Revision,
	})
	if err != nil || goUpdatedCard.Name != "Everyday Primary" || goUpdatedCard.Revision == "" || goUpdatedCard.Revision == cliCard.Revision {
		t.Fatalf("Go SaveCard update failed: %+v %v", goUpdatedCard, err)
	}

	// AC 2: Book $10.07 statement via typed CLI; verify it replaces the $400.00 estimate once,
	// debits cash on 2031-01-20 only (closing $989.93), and statement close (2030-12-26) does NOT debit cash.
	var cliStmt planning.SavedCardStatement
	rawStmt := operationResult(t, c, `{"cardId":"everyday","paymentMonth":"2031-01","amount":{"currency":"USD","amount":"10.07"}}`, "ops", "save-card-statement")
	if err := json.Unmarshal(rawStmt, &cliStmt); err != nil {
		t.Fatal(err)
	}
	if cliStmt.ID != "@statement/everyday/2031-01" || cliStmt.CardID != "everyday" || cliStmt.Name != "Everyday Primary" ||
		cliStmt.PaymentMonth != "2031-01" || cliStmt.StatementCloseDate != "2030-12-26" || cliStmt.PaymentDate != "2031-01-20" ||
		cliStmt.Amount.Cents() != 1007 || cliStmt.ExtraordinaryAmount.Cents() != 0 || cliStmt.Revision == "" {
		t.Fatalf("unexpected CLI SavedCardStatement: %+v", cliStmt)
	}
	bookedCal, err := h.CashCalendar(ctx, calPeriod)
	if err != nil {
		t.Fatal(err)
	}
	bookedCents := int64(1007)
	checkCalendarDay(bookedCal, "2030-12-26", 100000, 0, "", nil)
	checkCalendarDay(bookedCal, "2031-01-19", 100000, 0, "", nil)
	checkCalendarDay(bookedCal, "2031-01-20", 98993, 1, "@statement/everyday/2031-01", &bookedCents)

	// Now update the card schedule via typed CLI to closingDay 15, paymentDay 10.
	cardEditReq, _ := json.Marshal(map[string]any{
		"id": "everyday", "name": "Everyday Moved", "closingDay": 15, "paymentDay": 10, "revision": string(goUpdatedCard.Revision),
	})
	var movedCard planning.SavedCard
	if err := json.Unmarshal(operationResult(t, c, string(cardEditReq), "ops", "save-card"), &movedCard); err != nil {
		t.Fatal(err)
	}
	if movedCard.ClosingDay != 15 || movedCard.PaymentDay != 10 || movedCard.Revision == goUpdatedCard.Revision {
		t.Fatalf("unexpected moved card: %+v", movedCard)
	}

	// Stale revision on SaveCardStatement fails in Go and CLI without changing state.
	beforeStmtEditState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, badRev := range []planning.Revision{"", "stale-stmt-rev"} {
		if _, err := h.SaveCardStatement(ctx, planning.SaveCardStatementRequest{
			CardID: "everyday", PaymentMonth: "2031-01", Amount: planning.USDFromCents(2543), Revision: badRev,
		}); !errors.Is(err, planning.ErrRevisionConflict) {
			t.Fatalf("Go SaveCardStatement(%q) err = %v, want ErrRevisionConflict", badRev, err)
		}
		badStmtReq, _ := json.Marshal(map[string]any{
			"cardId": "everyday", "paymentMonth": "2031-01",
			"amount": map[string]any{"currency": "USD", "amount": "25.43"}, "revision": string(badRev),
		})
		rawErr, err := c.call(string(badStmtReq), "--json", "ops", "save-card-statement")
		var env envelope
		if parseErr := json.Unmarshal([]byte(rawErr), &env); parseErr != nil || err == nil || env.Error == nil || env.Error.Code != "revision_conflict" {
			t.Fatalf("CLI save-card-statement(%q) expected revision_conflict, got %s (err=%v)", badRev, rawErr, err)
		}
	}
	afterBadStmtState, err := h.StateSummary(ctx)
	if err != nil || afterBadStmtState.Digest != beforeStmtEditState.Digest {
		t.Fatal("stale SaveCardStatement mutated household state")
	}

	// Edit the booked 2031-01 statement via Go to $25.43: booked dates (2030-12-26 / 2031-01-20) must be preserved,
	// while unbooked 2031-02 uses the updated schedule (2031-01-15 / 2031-02-10).
	editedStmt, err := h.SaveCardStatement(ctx, planning.SaveCardStatementRequest{
		CardID: "everyday", PaymentMonth: "2031-01", Amount: planning.USDFromCents(2543), Revision: cliStmt.Revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	if editedStmt.StatementCloseDate != "2030-12-26" || editedStmt.PaymentDate != "2031-01-20" ||
		editedStmt.Amount.Cents() != 2543 || editedStmt.Revision == cliStmt.Revision {
		t.Fatalf("edited statement did not preserve booked dates: %+v", editedStmt)
	}
	editedCal, err := h.CashCalendar(ctx, calPeriod)
	if err != nil {
		t.Fatal(err)
	}
	editedCents := int64(2543)
	checkCalendarDay(editedCal, "2030-12-26", 100000, 0, "", nil)
	checkCalendarDay(editedCal, "2031-01-10", 100000, 0, "", nil)
	checkCalendarDay(editedCal, "2031-01-20", 97457, 1, "@statement/everyday/2031-01", &editedCents)

	febRows, err := h.UpcomingCardStatements(ctx, "2031-02")
	if err != nil || len(febRows) != 1 || febRows[0].StatementCloseDate != "2031-01-15" || febRows[0].PaymentDate != "2031-02-10" || febRows[0].StatementEntered {
		t.Fatalf("unexpected 2031-02 cycle after schedule move: %+v %v", febRows, err)
	}

	// Explicit zero ($0.00) statement via typed CLI marks statementEntered=true and replaces the estimate.
	var zeroStmt planning.SavedCardStatement
	rawZero := operationResult(t, c, `{"cardId":"everyday","paymentMonth":"2031-02","amount":{"currency":"USD","amount":"0.00"}}`, "ops", "save-card-statement")
	if err := json.Unmarshal(rawZero, &zeroStmt); err != nil {
		t.Fatal(err)
	}
	if zeroStmt.Amount.Cents() != 0 || zeroStmt.StatementCloseDate != "2031-01-15" || zeroStmt.PaymentDate != "2031-02-10" {
		t.Fatalf("unexpected explicit zero statement: %+v", zeroStmt)
	}
	febAfterZero, err := h.UpcomingCardStatements(ctx, "2031-02")
	if err != nil || len(febAfterZero) != 1 || !febAfterZero[0].StatementEntered {
		t.Fatalf("explicit zero statement not marked entered: %+v %v", febAfterZero, err)
	}
	febCal, err := h.CashCalendar(ctx, planning.CashCalendarPeriod{Month: "2031-01", ThroughMonth: "2031-02"})
	if err != nil {
		t.Fatal(err)
	}
	zeroCents := int64(0)
	checkCalendarDay(febCal, "2031-01-15", 100000, 0, "", nil)
	checkCalendarDay(febCal, "2031-02-10", 97457, 1, "@statement/everyday/2031-02", &zeroCents)

	// Legacy interoperability: legacy budget save-card-statement can update the revision created by typed ops,
	// and legacy budget save-card can update the card revision created by typed ops.
	legacyStmtUpdate, _ := json.Marshal(map[string]any{
		"card_id": "everyday", "payment_month": "2031-02", "amount_cents": 1550, "revision": string(zeroStmt.Revision),
	})
	legacyStmtRaw := operationResult(t, c, string(legacyStmtUpdate), "budget", "save-card-statement", "-")
	if field[string](t, legacyStmtRaw, "revision") == "" {
		t.Fatalf("legacy save-card-statement missing revision: %s", legacyStmtRaw)
	}
	legacyCardUpdate, _ := json.Marshal(map[string]any{
		"id": "everyday", "name": "Everyday Legacy", "closing_day": 18, "payment_day": 12, "revision": string(movedCard.Revision),
	})
	legacyCardRaw := operationResult(t, c, string(legacyCardUpdate), "budget", "save-card", "-")
	if field[string](t, legacyCardRaw, "revision") == "" {
		t.Fatalf("legacy save-card missing revision: %s", legacyCardRaw)
	}

	// Purchase-dated statement split + validation pointers with zero partial writes.
	beforeInvalidState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		op      string
		body    string
		pointer string
	}{
		{"save-card", `{"id":"BAD","name":"Bad","closingDay":26,"paymentDay":20}`, "/id"},
		{"save-card", `{"id":"ok","name":"   ","closingDay":26,"paymentDay":20}`, "/name"},
		{"save-card", `{"id":"ok","name":"Ok","closingDay":0,"paymentDay":20}`, "/closingDay"},
		{"save-card", `{"id":"ok","name":"Ok","closingDay":26,"paymentDay":32}`, "/paymentDay"},
		{"save-card-statement", `{"cardId":"missing-card","paymentMonth":"2031-03","amount":{"currency":"USD","amount":"10.00"}}`, "/cardId"},
		{"save-card-statement", `{"cardId":"everyday","paymentMonth":"2031-13","amount":{"currency":"USD","amount":"10.00"}}`, "/paymentMonth"},
		{"save-card-statement", `{"cardId":"everyday","paymentMonth":"2031-03","amount":{"currency":"USD","amount":"-1.00"}}`, "/amount"},
		{"save-card-statement", `{"cardId":"everyday","paymentMonth":"2031-03","amount":{"currency":"USD","amount":"10.00"},"purchaseAmount":{"currency":"USD","amount":"5.00"}}`, "/purchaseAmount"},
		{"save-card-statement", `{"cardId":"everyday","paymentMonth":"2031-03","amount":{"currency":"USD","amount":"10.00"},"extraordinaryAmount":{"currency":"USD","amount":"12.00"}}`, "/extraordinaryAmount"},
		{"save-card-statement", `{"cardId":"everyday","paymentMonth":"2031-03","amount":{"currency":"USD","amount":"10.00"},"purchaseDate":"2031-03-01"}`, "/purchaseDate"},
	} {
		rawErr, err := c.call(tc.body, "--json", "ops", tc.op)
		var env envelope
		if parseErr := json.Unmarshal([]byte(rawErr), &env); parseErr != nil || err == nil || env.Error == nil || env.Error.Code != "invalid_input" || env.Error.Pointer != tc.pointer {
			t.Fatalf("%s(%s): got %s (err=%v), want invalid_input at %s", tc.op, tc.body, rawErr, err, tc.pointer)
		}
	}
	afterInvalidState, err := h.StateSummary(ctx)
	if err != nil || afterInvalidState.Digest != beforeInvalidState.Digest {
		t.Fatal("invalid card requests mutated household state")
	}

	// Verify Go + CLI exact result parity on a fresh in-memory store vs SQLite.
	hMem, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer hMem.Close()
	memCard, err := hMem.SaveCard(ctx, planning.SaveCardRequest{ID: "everyday", Name: "Everyday Primary", ClosingDay: 26, PaymentDay: 20})
	if err != nil || memCard.Revision == "" {
		t.Fatalf("memory SaveCard: %+v %v", memCard, err)
	}
	purchaseAmt := planning.USDFromCents(400)
	extraAmt := planning.USDFromCents(400)
	memStmt, err := hMem.SaveCardStatement(ctx, planning.SaveCardStatementRequest{
		CardID: "everyday", PaymentMonth: "2031-01", Amount: planning.USDFromCents(1007),
		PurchaseDate: "2030-12-10", PurchaseAmount: &purchaseAmt, ExtraordinaryAmount: &extraAmt,
	})
	if err != nil {
		t.Fatalf("memory SaveCardStatement: %v", err)
	}
	if memStmt.ID != "@statement/everyday/2031-01" || memStmt.StatementCloseDate != "2030-12-26" || memStmt.PaymentDate != "2031-01-20" ||
		memStmt.PurchaseDate != "2030-12-10" || memStmt.PurchaseAmount == nil || memStmt.PurchaseAmount.Cents() != 400 || memStmt.ExtraordinaryAmount.Cents() != 400 {
		t.Fatalf("unexpected memory purchase-dated statement: %+v", memStmt)
	}
	memEdited, err := hMem.SaveCardStatement(ctx, planning.SaveCardStatementRequest{
		CardID: "everyday", PaymentMonth: "2031-01", Amount: planning.USDFromCents(250), Revision: memStmt.Revision,
	})
	if err != nil {
		t.Fatalf("memory SaveCardStatement edit: %v", err)
	}
	if memEdited.PurchaseDate != "2030-12-10" || memEdited.PurchaseAmount == nil || memEdited.PurchaseAmount.Cents() != 250 || memEdited.ExtraordinaryAmount.Cents() != 250 {
		t.Fatalf("memory edit did not preserve purchase date and clamp split amounts: %+v", memEdited)
	}
}
