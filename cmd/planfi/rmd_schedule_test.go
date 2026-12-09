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

	// AC5: discover in forecast catalog with householdAccess: "read", inspect schema -example, run sample via file and stdin with no DB created.
	catalogOut := c.must("", "--db", db, "--json", "ops", "catalog", "-domain", "forecast")
	var catalogEnv struct {
		OK     bool `json:"ok"`
		Result []struct {
			Name            string `json:"name"`
			HouseholdAccess string `json:"householdAccess"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(catalogOut), &catalogEnv); err != nil {
		t.Fatal(err)
	}
	foundRMD := false
	for _, item := range catalogEnv.Result {
		if item.Name == name {
			foundRMD = true
			if item.HouseholdAccess != "read" {
				t.Fatalf("want householdAccess=read for %s, got %q", name, item.HouseholdAccess)
			}
		}
	}
	if !foundRMD {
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

	// TypeScript and Python generation work without opening DB.
	tsOut := c.must("", "--db", db, "ops", "typescript", name)
	if !strings.Contains(tsOut, "export type Request =") || !strings.Contains(tsOut, `"qcd_year_unsupported"`) || !strings.Contains(tsOut, "scenarioId") || !strings.Contains(tsOut, "owners") {
		t.Fatalf("unexpected TypeScript output: %s", tsOut)
	}
	pyOut := c.must("", "--db", db, "ops", "python", name)
	if !strings.Contains(pyOut, "scenarioId") || !strings.Contains(pyOut, "accountIds") || !strings.Contains(pyOut, "includeSavedQcds") || !strings.Contains(pyOut, "owners") {
		t.Fatalf("unexpected Python output: %s", pyOut)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("discovery/typegen created database: %v", err)
	}
}

func TestCompareRMDScheduleWireHousehold(t *testing.T) {
	c := isolatedCLI(t)
	const name = "compare-rmd-schedule"
	db := filepath.Join(c.dir, "household.sqlite")

	// Household-backed request without --db or PLANFI_DB fails with command_failed and omitted pointer.
	t.Setenv("PLANFI_DB", "")
	noDBOut, err := c.call(`{"scenarioId":"retire","firstCalendarYear":2026,"years":1}`, "--json", "ops", name)
	var noDBReply envelope
	if err == nil || json.Unmarshal([]byte(noDBOut), &noDBReply) != nil || noDBReply.OK || noDBReply.Error == nil || noDBReply.Error.Code != "command_failed" || noDBReply.Error.Pointer != "" {
		t.Fatalf("want command_failed with omitted pointer when --db absent, got %s (%v)", noDBOut, err)
	}

	// Seed saved accounts (2025-12-31 + newer 2026-06-30 statement + 401(k) with designated Roth).
	c.must(`{
		"account": {
			"id": "ira-main",
			"name": "Main Traditional IRA",
			"owners": ["Juniper"],
			"institution": "Example Custodian",
			"kind": "traditional-ira",
			"asOf": "2025-12-31",
			"balance": {"status": "known", "value": {"currency": "USD", "amount": "265010.07"}}
		}
	}`, "--db", db, "--json", "ops", "save-investment-account")
	c.must(`{
		"revision": 1,
		"account": {
			"id": "ira-main",
			"name": "Main Traditional IRA",
			"owners": ["Juniper"],
			"institution": "Example Custodian",
			"kind": "traditional-ira",
			"asOf": "2026-06-30",
			"balance": {"status": "known", "value": {"currency": "USD", "amount": "290000.00"}}
		}
	}`, "--db", db, "--json", "ops", "save-investment-account")
	c.must(`{
		"account": {
			"id": "old-401k",
			"name": "Former 401(k)",
			"owners": ["Juniper"],
			"institution": "Example Plan",
			"kind": "401k",
			"asOf": "2025-12-31",
			"balance": {"status": "known", "value": {"currency": "USD", "amount": "100010.07"}},
			"designatedRothBalance": {"currency": "USD", "amount": "15000.00"}
		}
	}`, "--db", db, "--json", "ops", "save-investment-account")

	// Saved-account CLI JSON output matches inline CLI JSON output byte-for-byte.
	savedReq := `{
		"accountIds": ["ira-main", "old-401k"],
		"ownerBirthDate": "1953-01-02",
		"firstCalendarYear": 2026,
		"years": 2,
		"qcdElections": [{
			"accountId": "ira-main",
			"date": "2026-01-01",
			"amount": {"currency": "USD", "amount": "4010.07"},
			"qualification": "direct_eligible_charity_no_offset"
		}]
	}`
	inlineReq := `{
		"ownerBirthDate": "1953-01-02",
		"firstCalendarYear": 2026,
		"years": 2,
		"accounts": [
			{"id": "ira-main", "type": "traditional_ira", "priorDecemberBalance": {"currency": "USD", "amount": "265010.07"}},
			{"id": "old-401k", "type": "workplace_pretax", "priorDecemberBalance": {"currency": "USD", "amount": "85010.07"}}
		],
		"qcdElections": [{
			"accountId": "ira-main",
			"date": "2026-01-01",
			"amount": {"currency": "USD", "amount": "4010.07"},
			"qualification": "direct_eligible_charity_no_offset"
		}]
	}`
	savedOut := c.must(savedReq, "--db", db, "--json", "ops", name)
	inlineOut := c.must(inlineReq, "--db", db, "--json", "ops", name)
	if savedOut != inlineOut {
		t.Fatalf("saved-account CLI output differs from inline:\nsaved=%s\ninline=%s", savedOut, inlineOut)
	}

	// Create saved QCD scenario (W3) and verify scenarioId-only and includeSavedQcds modes via CLI JSON.
	qcdExample, err := os.ReadFile(filepath.Join("..", "..", "examples", "qualified-charitable-distribution.json"))
	if err != nil {
		t.Fatal(err)
	}
	var wrapped struct {
		Plan map[string]any `json:"plan"`
	}
	if err := json.Unmarshal(qcdExample, &wrapped); err != nil {
		t.Fatal(err)
	}
	wrapped.Plan["householdRmd"].(map[string]any)["accounts"].([]any)[0].(map[string]any)["annualReturn"] = 0.05
	createReq, err := json.Marshal(map[string]any{"scenario": "retire-qcd", "plan": wrapped.Plan})
	if err != nil {
		t.Fatal(err)
	}
	c.must(string(createReq), "--db", db, "--json", "ops", "create-scenario")

	w3Out := c.must(`{"scenarioId":"retire-qcd","firstCalendarYear":2026,"years":1}`, "--db", db, "--json", "ops", name)
	if !strings.Contains(w3Out, `"paidToCharity":{"currency":"USD","amount":"4000.00"}`) ||
		!strings.Contains(w3Out, `"taxableRmd":{"currency":"USD","amount":"6000.00"}`) ||
		!strings.Contains(w3Out, `"endingBalance":{"currency":"USD","amount":"267750.00"}`) {
		t.Fatalf("unexpected W3 CLI output: %s", w3Out)
	}
	w3NoSaved := c.must(`{"scenarioId":"retire-qcd","firstCalendarYear":2026,"years":1,"includeSavedQcds":false}`, "--db", db, "--json", "ops", name)
	if !strings.Contains(w3NoSaved, `"paidToCharity":{"currency":"USD","amount":"0.00"}`) ||
		!strings.Contains(w3NoSaved, `"taxableRmd":{"currency":"USD","amount":"10000.00"}`) {
		t.Fatalf("unexpected W3 includeSavedQcds=false CLI output: %s", w3NoSaved)
	}

	// Verify not_found and invalid_input CLI codes and RFC 6901 pointers.
	for _, tc := range []struct {
		name    string
		body    string
		code    string
		pointer string
	}{
		{"unknown scenarioId", `{"scenarioId":"missing","firstCalendarYear":2026,"years":1}`, "not_found", "/scenarioId"},
		{"unknown accountIds[1]", `{"accountIds":["ira-main","missing-acct"],"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1}`, "not_found", "/accountIds/1"},
		{"empty scenarioId", `{"scenarioId":"","firstCalendarYear":2026,"years":1}`, "invalid_input", "/scenarioId"},
		{"empty accountIds", `{"accountIds":[],"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1}`, "invalid_input", "/accountIds"},
		{"includeSavedQcds without scenarioId", `{"accountIds":["ira-main"],"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1,"includeSavedQcds":true}`, "invalid_input", "/includeSavedQcds"},
		{"combined 2026 QCD cap breach", `{"scenarioId":"retire-qcd","firstCalendarYear":2026,"years":1,"includeSavedQcds":true,"qcdElections":[{"accountId":"traditional","date":"2026-02-01","amount":{"currency":"USD","amount":"107000.01"},"qualification":"direct_eligible_charity_no_offset"}]}`, "invalid_input", "/qcdElections/0/amount"},
		{"workplace_pretax in iraFundingOrder", `{"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1,"iraRmdMode":"aggregate","iraFundingOrder":["w401k"],"accounts":[{"id":"ira-1","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"265000.00"}},{"id":"w401k","type":"workplace_pretax","priorDecemberBalance":{"currency":"USD","amount":"265000.00"}}]}`, "invalid_input", "/iraFundingOrder/0"},
		{"iraFundingOrder without aggregate mode", `{"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1,"iraFundingOrder":["ira-1"],"accounts":[{"id":"ira-1","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"265000.00"}}]}`, "invalid_input", "/iraFundingOrder"},
	} {
		out, err := c.call(tc.body, "--db", db, "--json", "ops", name)
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || len(e.Result) != 0 || e.Error == nil || e.Error.Code != tc.code || e.Error.Pointer != tc.pointer {
			t.Errorf("%s: want %s at %s, got %s (%v)", tc.name, tc.code, tc.pointer, out, err)
		}
	}

	// Verify aggregate Traditional IRA RMD + strict 401(k) non-aggregation over CLI wire.
	aggOut := c.must(`{
		"ownerBirthDate":"1953-01-02",
		"firstCalendarYear":2026,
		"years":1,
		"iraRmdMode":"aggregate",
		"iraFundingOrder":["ira-2","ira-1"],
		"accounts":[
			{"id":"ira-1","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"265000.00"}},
			{"id":"ira-2","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"265000.00"}},
			{"id":"w401k","type":"workplace_pretax","priorDecemberBalance":{"currency":"USD","amount":"265000.00"}}
		],
		"qcdElections":[{"accountId":"ira-1","date":"2026-03-01","amount":{"currency":"USD","amount":"15000.00"},"qualification":"direct_eligible_charity_no_offset"}]
	}`, "--json", "ops", name)
	if !strings.Contains(aggOut, `"appliedQcd":{"currency":"USD","amount":"15000.00"}`) ||
		!strings.Contains(aggOut, `"taxableRmd":{"currency":"USD","amount":"15000.00"}`) {
		t.Fatalf("unexpected aggregate CLI output: %s", aggOut)
	}

	// Verify dual-spouse inline (standalone, no DB opened) and saved multi-owner scenarioId without ownerId over CLI wire.
	dualInlineReq := `{
		"owners":[
			{"id":"Juniper","birthDate":"1953-01-02"},
			{"id":"Rowan","birthDate":"1952-06-15"}
		],
		"firstCalendarYear":2026,
		"years":1,
		"accounts":[
			{"id":"j-ira","ownerId":"Juniper","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"2650000.00"}},
			{"id":"r-ira","ownerId":"Rowan","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"2550000.00"}}
		],
		"qcdElections":[
			{"accountId":"j-ira","date":"2026-03-01","amount":{"currency":"USD","amount":"111000.00"},"qualification":"direct_eligible_charity_no_offset"},
			{"accountId":"r-ira","date":"2026-03-01","amount":{"currency":"USD","amount":"111000.00"},"qualification":"direct_eligible_charity_no_offset"}
		]
	}`
	unusedDB := filepath.Join(c.dir, "dual-unused.sqlite")
	dualInlineOut := c.must(dualInlineReq, "--db", unusedDB, "--json", "ops", name)
	if _, err := os.Stat(unusedDB); !os.IsNotExist(err) {
		t.Fatalf("inline dual-spouse operation created database: %v", err)
	}
	if !strings.Contains(dualInlineOut, `"ownerId":"Juniper"`) ||
		!strings.Contains(dualInlineOut, `"ownerId":"Rowan"`) ||
		!strings.Contains(dualInlineOut, `"paidToCharity":{"currency":"USD","amount":"222000.00"}`) {
		t.Fatalf("unexpected dual-spouse inline CLI output: %s", dualInlineOut)
	}

	// Create matching saved multi-owner scenario and verify scenarioId without ownerId matches inline byte-for-byte.
	couplePlanRaw, err := os.ReadFile(filepath.Join("..", "..", "examples", "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	var couplePlan map[string]any
	if err := json.Unmarshal(couplePlanRaw, &couplePlan); err != nil {
		t.Fatal(err)
	}
	couplePlan["householdRmd"] = map[string]any{
		"firstCalendarYear":   2026,
		"filingStatus":        "married_joint",
		"otherOrdinaryIncome": map[string]any{"currency": "USD", "amount": "0.00"},
		"accounts": []any{
			map[string]any{"id": "j-ira", "ownerId": "Juniper", "birthYear": 1953, "priorDecemberBalance": map[string]any{"currency": "USD", "amount": "2650000.00"}, "annualReturn": 0},
			map[string]any{"id": "r-ira", "ownerId": "Rowan", "birthYear": 1952, "priorDecemberBalance": map[string]any{"currency": "USD", "amount": "2550000.00"}, "annualReturn": 0},
		},
		"qualifiedCharitableDistributions": []any{
			map[string]any{"id": "qcd-j", "sourceId": "j-ira", "ownerId": "Juniper", "ownerBirthDate": "1953-01-02", "date": "2026-03-01", "recipient": "Civic Library", "amount": map[string]any{"currency": "USD", "amount": "111000.00"}, "qualification": "direct_eligible_charity_no_offset"},
			map[string]any{"id": "qcd-r", "sourceId": "r-ira", "ownerId": "Rowan", "ownerBirthDate": "1952-06-15", "date": "2026-03-01", "recipient": "Civic Food Bank", "amount": map[string]any{"currency": "USD", "amount": "111000.00"}, "qualification": "direct_eligible_charity_no_offset"},
		},
	}
	createCoupleReq, err := json.Marshal(map[string]any{"scenario": "couple-rmd", "plan": couplePlan})
	if err != nil {
		t.Fatal(err)
	}
	c.must(string(createCoupleReq), "--db", db, "--json", "ops", "create-scenario")
	dualSavedOut := c.must(`{"scenarioId":"couple-rmd","firstCalendarYear":2026,"years":1}`, "--db", db, "--json", "ops", name)
	if dualSavedOut != dualInlineOut {
		t.Fatalf("saved dual-spouse scenario CLI output differs from inline:\nsaved=%s\ninline=%s", dualSavedOut, dualInlineOut)
	}

	// Dual-spouse negative wire fixtures: per-owner $111,000.01 rejection and ambiguous ownerId mapping.
	for _, tc := range []struct {
		name    string
		body    string
		pointer string
	}{
		{
			name:    "second spouse exceeds $111,000.00 cap by 1 cent",
			body:    strings.Replace(dualInlineReq, `{"accountId":"r-ira","date":"2026-03-01","amount":{"currency":"USD","amount":"111000.00"}`, `{"accountId":"r-ira","date":"2026-03-01","amount":{"currency":"USD","amount":"111000.01"}`, 1),
			pointer: "/qcdElections/1/amount",
		},
		{
			name:    "ambiguous missing account ownerId in dual-spouse request",
			body:    `{"owners":[{"id":"Juniper","birthDate":"1953-01-02"},{"id":"Rowan","birthDate":"1960-01-01"}],"firstCalendarYear":2026,"years":1,"accounts":[{"id":"j-ira","ownerId":"Juniper","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"265000.00"}},{"id":"r-ira","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"246000.00"}}]}`,
			pointer: "/accounts/1/ownerId",
		},
	} {
		out, err := c.call(tc.body, "--db", unusedDB, "--json", "ops", name)
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || len(e.Result) != 0 || e.Error == nil || e.Error.Code != "invalid_input" || e.Error.Pointer != tc.pointer {
			t.Errorf("%s: want invalid_input at %s, got %s (%v)", tc.name, tc.pointer, out, err)
		}
	}
}
