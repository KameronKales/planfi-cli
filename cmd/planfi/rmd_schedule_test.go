package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareRMDScheduleWire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "compare-rmd-schedule"
	db := filepath.Join(c.dir, "unused.sqlite")

	// AC6: discover in forecast catalog, inspect schema -example, run sample via file and stdin with no DB created.
	catalogOut := c.must("", "--db", db, "--json", "ops", "catalog", "-domain", "forecast")
	if !strings.Contains(catalogOut, `"`+name+`"`) {
		t.Fatalf("forecast catalog missing %s: %s", name, catalogOut)
	}
	schemaOut := c.must("", "--db", db, "--json", "ops", "schema", "-example", name)
	if !strings.Contains(schemaOut, `"exampleRequest"`) || !strings.Contains(schemaOut, `"qcd_year_unsupported"`) {
		t.Fatalf("unexpected schema output: %s", schemaOut)
	}
	sample := c.must("", "--db", db, "ops", "sample", name)
	reqFile := filepath.Join(c.dir, "request.json")
	if err := os.WriteFile(reqFile, []byte(sample), 0o600); err != nil {
		t.Fatal(err)
	}

	outFile := c.must("", "--db", db, "--json", "ops", name, reqFile)
	outStdin := c.must(sample, "--db", db, "--json", "ops", name, "-")
	outRepeat := c.must(sample, "--db", db, "--json", "ops", name)
	if outFile != outStdin || outFile != outRepeat {
		t.Fatalf("non-identical outputs across file/stdin/repeat:\nfile=%s\nstdin=%s\nrepeat=%s", outFile, outStdin, outRepeat)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("standalone operation created database: %v", err)
	}

	var reply struct {
		APIVersion int  `json:"apiVersion"`
		OK         bool `json:"ok"`
		Result     struct {
			Status string `json:"status"`
			Rows   []struct {
				CalendarYear int      `json:"calendarYear"`
				OwnerAge     int      `json:"ownerAge"`
				AccountID    string   `json:"accountId"`
				Table        string   `json:"table"`
				Divisor      *float64 `json:"divisor"`
				Baseline     struct {
					PriorDecemberBalance struct{ Amount string } `json:"priorDecemberBalance"`
					GrossRMD             struct{ Amount string } `json:"grossRmd"`
					TaxableRMD           struct{ Amount string } `json:"taxableRmd"`
					EndingBalance        struct{ Amount string } `json:"endingBalance"`
				} `json:"baseline"`
				WithQCD struct {
					PriorDecemberBalance struct{ Amount string } `json:"priorDecemberBalance"`
					GrossRMD             struct{ Amount string } `json:"grossRmd"`
					PaidToCharity        struct{ Amount string } `json:"paidToCharity"`
					AppliedQCD           struct{ Amount string } `json:"appliedQcd"`
					ExcessQCD            struct{ Amount string } `json:"excessQcd"`
					TaxableRMD           struct{ Amount string } `json:"taxableRmd"`
					EndingBalance        struct{ Amount string } `json:"endingBalance"`
				} `json:"withQcd"`
			} `json:"rows"`
			Totals struct {
				Baseline struct {
					GrossRMD      struct{ Amount string } `json:"grossRmd"`
					TaxableRMD    struct{ Amount string } `json:"taxableRmd"`
					EndingBalance struct{ Amount string } `json:"endingBalance"`
				} `json:"baseline"`
				WithQCD struct {
					GrossRMD      struct{ Amount string } `json:"grossRmd"`
					PaidToCharity struct{ Amount string } `json:"paidToCharity"`
					AppliedQCD    struct{ Amount string } `json:"appliedQcd"`
					ExcessQCD     struct{ Amount string } `json:"excessQcd"`
					TaxableRMD    struct{ Amount string } `json:"taxableRmd"`
					EndingBalance struct{ Amount string } `json:"endingBalance"`
				} `json:"withQcd"`
			} `json:"totals"`
			UnsupportedElections []any `json:"unsupportedElections"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(outFile), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.APIVersion != 1 || !reply.OK || reply.Result.Status != "complete" || len(reply.Result.Rows) != 2 || len(reply.Result.UnsupportedElections) != 0 {
		t.Fatalf("unexpected AC1 envelope: %s", outFile)
	}
	r0, r1 := reply.Result.Rows[0], reply.Result.Rows[1]
	if r0.CalendarYear != 2026 || r0.OwnerAge != 73 || r0.Table != "III" || r0.Divisor == nil || *r0.Divisor != 26.5 ||
		r0.Baseline.TaxableRMD.Amount != "10000.00" || r0.Baseline.EndingBalance.Amount != "255000.00" ||
		r0.WithQCD.PaidToCharity.Amount != "4000.00" || r0.WithQCD.AppliedQCD.Amount != "4000.00" ||
		r0.WithQCD.ExcessQCD.Amount != "0.00" || r0.WithQCD.TaxableRMD.Amount != "6000.00" ||
		r0.WithQCD.EndingBalance.Amount != "255000.00" {
		t.Fatalf("unexpected 2026 row: %+v", r0)
	}
	if r1.CalendarYear != 2027 || r1.OwnerAge != 74 || r1.Table != "III" || r1.Divisor == nil || *r1.Divisor != 25.5 ||
		r1.Baseline.EndingBalance.Amount != "245000.00" || r1.WithQCD.EndingBalance.Amount != "245000.00" {
		t.Fatalf("unexpected 2027 row: %+v", r1)
	}
	if reply.Result.Totals.Baseline.TaxableRMD.Amount != "20000.00" || reply.Result.Totals.WithQCD.TaxableRMD.Amount != "16000.00" ||
		reply.Result.Totals.Baseline.EndingBalance.Amount != "245000.00" || reply.Result.Totals.WithQCD.EndingBalance.Amount != "245000.00" {
		t.Fatalf("unexpected totals: %+v", reply.Result.Totals)
	}

	// Unsupported result exits 0, omits totals, returns empty rows and structured reasons.
	unsupReq := `{
		"ownerBirthDate": "1953-01-02",
		"firstCalendarYear": 2026,
		"years": 2,
		"accounts": [{"id": "ira", "type": "traditional_ira", "priorDecemberBalance": {"currency": "USD", "amount": "100.02"}}],
		"qcdElections": [
			{"accountId": "ira", "date": "2026-03-15", "amount": {"currency": "USD", "amount": "100.01"}, "qualification": "direct_eligible_charity_no_offset"},
			{"accountId": "ira", "date": "2027-01-15", "amount": {"currency": "USD", "amount": "0.01"}, "qualification": "direct_eligible_charity_no_offset"}],
		"specialCircumstances": ["first_year_april_deferral"]
	}`
	unsupOut := c.must(unsupReq, "--db", db, "--json", "ops", name)
	var unsup struct {
		OK     bool `json:"ok"`
		Result struct {
			Status               string          `json:"status"`
			Rows                 []any           `json:"rows"`
			Totals               json.RawMessage `json:"totals"`
			UnsupportedElections []struct {
				Code    string `json:"code"`
				Pointer string `json:"pointer"`
				Message string `json:"message"`
			} `json:"unsupportedElections"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(unsupOut), &unsup); err != nil {
		t.Fatal(err)
	}
	if !unsup.OK || unsup.Result.Status != "unsupported" || len(unsup.Result.Rows) != 0 || len(unsup.Result.Totals) != 0 ||
		len(unsup.Result.UnsupportedElections) != 2 ||
		unsup.Result.UnsupportedElections[0].Code != "first_year_april_deferral" ||
		unsup.Result.UnsupportedElections[0].Pointer != "/specialCircumstances/0" ||
		unsup.Result.UnsupportedElections[1].Code != "qcd_year_unsupported" ||
		unsup.Result.UnsupportedElections[1].Pointer != "/qcdElections/1/date" {
		t.Fatalf("unexpected unsupported response: %s", unsupOut)
	}

	// The funded 2027 transfer is outside the bundled rule edition.
	laterGift := strings.NewReplacer("2026-01-01", "2027-01-01", "4000.00", "255000.00").Replace(sample)
	if out := c.must(laterGift, "--db", db, "--json", "ops", name); !strings.Contains(out, `"qcd_year_unsupported"`) {
		t.Fatalf("expected unsupported year for fully funded gift: %s", out)
	}

	// AC5: Negative request fixtures return exit 1, invalid_input, and exact request-relative pointer.
	for _, bad := range []struct {
		name    string
		body    string
		pointer string
	}{
		{
			"gift exceeds the prior year's closing balance",
			strings.Replace(laterGift, "255000.00", "255000.01", 1),
			"/qcdElections/0/amount",
		},
		{
			"unfunded gift with unsupported elections",
			strings.Replace(unsupReq, `"100.02"`, `"100.00"`, 1),
			"/qcdElections/0/amount",
		},
		{
			"missing priorDecemberBalance",
			`{"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1,"accounts":[{"id":"ira","type":"traditional_ira"}]}`,
			"/accounts/0/priorDecemberBalance",
		},
		{
			"empty accounts",
			`{"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1,"accounts":[]}`,
			"/accounts",
		},
		{
			"unknown field",
			`{"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1,"accounts":[{"id":"ira","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"100.00"}}],"extra":true}`,
			"/extra",
		},
		{
			"excess precision",
			`{"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1,"accounts":[{"id":"ira","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"100.001"}}]}`,
			"/accounts/0/priorDecemberBalance/amount",
		},
		{
			"workplace QCD rejected at accountId",
			`{"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1,"accounts":[{"id":"plan401k","type":"workplace_pretax","priorDecemberBalance":{"currency":"USD","amount":"265000.00"}}],"qcdElections":[{"accountId":"plan401k","date":"2026-01-01","amount":{"currency":"USD","amount":"4000.00"},"qualification":"direct_eligible_charity_no_offset"}]}`,
			"/qcdElections/0/accountId",
		},
		{
			"pre-70.5 QCD rejected at date",
			`{"ownerBirthDate":"1955-08-31","firstCalendarYear":2026,"years":1,"accounts":[{"id":"ira","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"1000.00"}}],"qcdElections":[{"accountId":"ira","date":"2026-02-27","amount":{"currency":"USD","amount":"100.00"},"qualification":"direct_eligible_charity_no_offset"}]}`,
			"/qcdElections/0/date",
		},
		{
			"insufficient funds rejected at amount",
			`{"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1,"accounts":[{"id":"ira","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"100.00"}}],"qcdElections":[{"accountId":"ira","date":"2026-01-01","amount":{"currency":"USD","amount":"100.01"},"qualification":"direct_eligible_charity_no_offset"}]}`,
			"/qcdElections/0/amount",
		},
	} {
		out, err := c.call(bad.body, "--db", db, "--json", "ops", name)
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || len(e.Result) != 0 || e.Error == nil || e.Error.Code != "invalid_input" || e.Error.Pointer != bad.pointer {
			t.Errorf("%s: want invalid_input at %s, got %s (%v)", bad.name, bad.pointer, out, err)
		}
	}

	// TypeScript generation works without opening DB.
	tsOut := c.must("", "--db", db, "ops", "typescript", name)
	if !strings.Contains(tsOut, "export type Request =") || !strings.Contains(tsOut, `"qcd_year_unsupported"`) {
		t.Fatalf("unexpected TypeScript output: %s", tsOut)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("discovery/typegen created database: %v", err)
	}
}
