package budget

import "testing"

func TestStatementBoundaries(t *testing.T) {
	p := Plan{Cards: []SavedCard{{Card: Card{ID: "travel", Name: "Travel", CloseDay: 31, DueDay: 30}}}}
	for _, tc := range []struct {
		month, purchase, close, due string
		valid                       bool
	}{
		{"2027-01", "2026-12-01", "2026-12-31", "2027-01-30", true},
		{"2027-02", "2027-01-31", "2027-01-31", "2027-02-28", true},
		{"2028-03", "2028-02-29", "2028-02-29", "2028-03-30", true},
		{"2027-01", "2026-11-30", "", "", false},
		{"2027-01", "2027-01-01", "", "", false},
		{"2027-13", "", "", "", false},
	} {
		i := statementInput{CardID: "travel", Month: tc.month, Purchase: tc.purchase, Amount: 0}
		got, err := i.booked(p)
		if tc.valid {
			if err != nil || got.Start != tc.due || got.Statement.Close != tc.close || got.Frequency != "once" {
				t.Fatal(tc, got, err)
			}
		} else if err == nil {
			t.Fatal("invalid cycle accepted", tc)
		}
	}
}

func TestCardValidation(t *testing.T) {
	base := Card{ID: "travel", Name: "Travel card", CloseDay: 1, DueDay: 31}
	if err := base.validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Card){
		func(c *Card) { c.ID = "@cash" }, func(c *Card) { c.Name = " " },
		func(c *Card) { c.CloseDay = 0 }, func(c *Card) { c.CloseDay = 32 },
		func(c *Card) { c.DueDay = 0 }, func(c *Card) { c.DueDay = 32 },
	} {
		c := base
		change(&c)
		if c.validate() == nil {
			t.Fatal("accepted", c)
		}
	}
	p := Plan{Cards: []SavedCard{{Card: base}}}
	for _, i := range []statementInput{
		{CardID: "missing", Month: "2028-04"}, {CardID: "travel", Month: "2028-04", Amount: -1},
		{CardID: "travel", Month: "2028-04", Amount: maxAmount + 1},
		{CardID: "travel", Month: "2028-4"}, {CardID: "travel", Month: "2028-04", Purchase: "invalid"},
	} {
		if _, err := i.booked(p); err == nil {
			t.Fatal("invalid input accepted", i)
		}
	}
}

func TestCardCalendarsAndCash(t *testing.T) {
	p := Plan{Balance: &SavedBalance{Balance: Balance{"2027-01-01", 20000}}, Cards: []SavedCard{
		{Card: Card{ID: "travel", Name: "Travel", CloseDay: 30, DueDay: 7}},
		{Card: Card{ID: "store", Name: "Store", CloseDay: 19, DueDay: 11}},
		{Card: Card{ID: "fuel", Name: "Fuel", CloseDay: 9, DueDay: 14}},
	}}
	checkMonth := func(month string, want int64, events int, entered map[string]bool) {
		t.Helper()
		c, err := calendar(p, month)
		if err != nil || len(c.CardPayments) != 3 || c.CardTotal != want || c.Expenses != want || len(c.Events) != events {
			t.Fatal(c, err)
		}
		for _, pay := range c.CardPayments {
			if pay.Entered != entered[pay.CardID] || (!pay.Entered && pay.Amount != 0) {
				t.Fatal(pay)
			}
		}
	}
	checkMonth("2027-01", 0, 0, nil)
	for _, in := range []statementInput{
		{CardID: "travel", Month: "2027-01", Amount: 410, Purchase: "2026-12-07"},
		{CardID: "store", Month: "2027-01", Amount: 0},
		{CardID: "fuel", Month: "2027-02", Amount: 108},
	} {
		e, err := in.booked(p)
		if err != nil {
			t.Fatal(err)
		}
		e.Revision = "original"
		p.Entries = append(p.Entries, e)
	}
	checkMonth("2027-01", 410, 2, map[string]bool{"travel": true, "store": true})
	checkMonth("2027-02", 108, 1, map[string]bool{"fuel": true})
	checkMonth("2027-03", 0, 0, nil)
	// A schedule change affects future entries. Editing a booked total keeps the original cycle.
	p.Cards[0].DueDay = 23
	p.Cards[0].CloseDay = 21
	edit := statementInput{CardID: "travel", Month: "2027-01", Amount: 470}
	if _, err := edit.booked(p); err != ErrRevisionConflict {
		t.Fatal(err)
	}
	edit.Revision = "original"
	e, err := edit.booked(p)
	if err != nil || e.Start != "2027-01-07" || e.Statement.Close != "2026-12-30" || e.Statement.Purchase != "2026-12-07" {
		t.Fatal(e, err)
	}
	p.Entries[0] = e
	jan, _ := calendar(p, "2027-01")
	if jan.CardPayments[0].Due != e.Start || jan.CardPayments[0].Close != e.Statement.Close || jan.CardTotal != 470 {
		t.Fatal(jan)
	}
	feb, err := (statementInput{CardID: "travel", Month: "2027-02"}).booked(p)
	if err != nil || feb.Start != "2027-02-23" || feb.Statement.Close != "2027-01-21" {
		t.Fatal(feb, err)
	}
	for _, tc := range []struct {
		d    string
		cash int64
	}{{"2027-01-06", 20000}, {"2027-01-07", 19530}, {"2027-02-13", 19530}, {"2027-02-14", 19422}, {"2027-07-01", 19422}} {
		d, _ := date(tc.d)
		f, err := forecast(p, d)
		if err != nil || f.Ending != tc.cash {
			t.Fatal(tc, f, err)
		}
	}
}
