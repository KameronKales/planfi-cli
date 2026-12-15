package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/google/jsonschema-go/jsonschema"
)

// Exercise the public subprocess wire format without importing a planning type.
// The independent Draft 2020-12 validator is a test dependency only.
func TestOperationContracts(t *testing.T) {
	requireSQLite(t)
	db := filepath.Join(t.TempDir(), "synthetic.sqlite")
	cfg := cli.Config{}
	var catalog []struct{ Name, Description, HouseholdAccess string }
	if err := json.Unmarshal(mustCommand(t, cfg, db, "", "ops", "catalog"), &catalog); err != nil {
		t.Fatal(err)
	}
	type schemas struct{ request, result *jsonschema.Resolved }
	contracts := map[string]schemas{}
	examples := map[string]any{}
	for _, entry := range catalog {
		var spec struct{ RequestSchema, ResultSchema jsonschema.Schema }
		if err := json.Unmarshal(mustCommand(t, cfg, db, "", "ops", "schema", entry.Name), &spec); err != nil {
			t.Fatal(entry.Name, err)
		}
		req, err := spec.RequestSchema.Resolve(nil)
		if err != nil {
			t.Fatal(entry.Name, "request", err)
		}
		result, err := spec.ResultSchema.Resolve(nil)
		if err != nil {
			t.Fatal(entry.Name, "result", err)
		}
		if _, found := contracts[entry.Name]; found || entry.Description == "" || entry.HouseholdAccess == "" {
			t.Fatalf("invalid catalog entry %+v", entry)
		}
		sample := mustCommand(t, cfg, db, "", "ops", "sample", entry.Name)
		var value any
		if err := json.Unmarshal(sample, &value); err != nil {
			t.Fatal(entry.Name, err)
		}
		if err := req.Validate(value); err != nil {
			t.Fatal(entry.Name, "published example", err)
		}
		examples[entry.Name] = json.RawMessage(sample)
		if entry.Name == "replay-forecast" {
			var rows []any
			if err := json.Unmarshal(mustCommand(t, cfg, "", string(sample), "ops", "replay-forecast"), &rows); err != nil || len(rows) != 2 {
				t.Fatalf("bundled receipt did not replay: %v, rows %d", err, len(rows))
			}
		}
		for _, flags := range [][]string{nil, {"-compact"}} {
			args := append([]string{"ops", "schema"}, flags...)
			var both, plain map[string]any
			if err := json.Unmarshal(mustCommand(t, cfg, db, "", append(args, entry.Name)...), &plain); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(mustCommand(t, cfg, db, "", append(args, "-example", entry.Name)...), &both); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(both["exampleRequest"], value) {
				t.Fatal(entry.Name, "sample differs from schema example")
			}
			delete(both, "exampleRequest")
			if !reflect.DeepEqual(plain, both) {
				t.Fatal(entry.Name, "opt-in example changed the schema")
			}
		}
		contracts[entry.Name] = schemas{req, result}
	}
	// The release gate replays these same synthetic wire values against both
	// schema representations using an independent Draft 2020-12 validator.
	var samples *json.Encoder
	if path := os.Getenv("PLANFI_CONTRACT_SAMPLES"); path != "" {
		file, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := file.Close(); err != nil {
				t.Error(err)
			}
		})
		samples = json.NewEncoder(file)
	}
	visited := map[string]bool{}
	decode := func(raw []byte) any {
		t.Helper()
		var result any
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	run := func(name string, body any) any {
		t.Helper()
		c, ok := contracts[name]
		if !ok {
			t.Fatal("operation missing from catalog", name)
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.request.Validate(decode(raw)); err != nil {
			t.Fatal(name, "request", err)
		}
		resultRaw := mustCommand(t, cfg, db, string(raw), "ops", name)
		result := decode(resultRaw)
		if err := c.result.Validate(result); err != nil {
			t.Fatal(name, "result", err)
		}
		if samples != nil {
			if err := samples.Encode(map[string]any{
				"operation": name,
				"request":   json.RawMessage(raw),
				"result":    json.RawMessage(resultRaw),
			}); err != nil {
				t.Fatal(err)
			}
		}
		visited[name] = true
		return result
	}
	type object = map[string]any
	example := decode(mustCommand(t, cfg, db, "", "ops", "example")).(object)
	run("set-reporting-currency", examples["set-reporting-currency"])
	guardedCurrency := run("set-reporting-currency", object{"currency": "GBP", "expectedCurrency": "GBP"}).(object)
	if guardedCurrency["currency"] != "GBP" || guardedCurrency["expectedCurrency"] != nil {
		t.Fatalf("unexpected guarded set-reporting-currency result: %+v", guardedCurrency)
	}
	run("save-exchange-rates", examples["save-exchange-rates"])
	run("save-currency-budget-records", examples["save-currency-budget-records"])
	run("save-currency-budget-records", object{
		"accounts": []any{
			object{"id": "euro-split", "date": "2026-01-01", "opening": object{"currency": "EUR", "amount": "200.00"}},
		},
		"postings": []any{
			object{
				"id":      "eur-split-expense",
				"date":    "2026-01-10",
				"account": "euro-split",
				"kind":    "expense",
				"amount":  object{"currency": "EUR", "amount": "140.00"},
				"allocations": []any{
					object{"category": "groceries", "amount": object{"currency": "EUR", "amount": "90.00"}},
					object{"category": "household", "amount": object{"currency": "EUR", "amount": "50.00"}},
				},
			},
		},
	})
	for _, invalidPosting := range []object{
		{
			"id":       "both",
			"date":     "2026-01-10",
			"account":  "euro-split",
			"kind":     "expense",
			"amount":   object{"currency": "EUR", "amount": "140.00"},
			"category": "groceries",
			"allocations": []any{
				object{"category": "groceries", "amount": object{"currency": "EUR", "amount": "90.00"}},
				object{"category": "household", "amount": object{"currency": "EUR", "amount": "50.00"}},
			},
		},
		{
			"id":          "empty-allocations",
			"date":        "2026-01-10",
			"account":     "euro-split",
			"kind":        "expense",
			"amount":      object{"currency": "EUR", "amount": "140.00"},
			"allocations": []any{},
		},
		{
			"id":      "neither",
			"date":    "2026-01-10",
			"account": "euro-split",
			"kind":    "expense",
			"amount":  object{"currency": "EUR", "amount": "140.00"},
		},
		{
			"id":      "income-allocations",
			"date":    "2026-01-10",
			"account": "euro-split",
			"kind":    "income",
			"amount":  object{"currency": "EUR", "amount": "140.00"},
			"allocations": []any{
				object{"category": "groceries", "amount": object{"currency": "EUR", "amount": "140.00"}},
			},
		},
	} {
		if err := contracts["save-currency-budget-records"].request.Validate(object{"postings": []any{invalidPosting}}); err == nil {
			t.Fatalf("accepted invalid currency posting schema: %+v", invalidPosting)
		}
	}
	fxReport := run("household-currency-report", examples["household-currency-report"]).(object)
	for _, invalid := range []object{{"status": "known"}, {"status": "unknown"}, {"status": "estimate"}, {"status": "unknown", "reason": "missing-rate", "value": object{"currency": "GBP", "amount": "1.00"}}} {
		fxReport["netWorth"] = invalid
		if err := contracts["household-currency-report"].result.Validate(fxReport); err == nil {
			t.Fatalf("accepted impossible currency result: %+v", invalid)
		}
	}
	plan := example["plan"]
	run("forecast", plan)
	run("forecast", example)
	exceptionFile, err := os.ReadFile("../examples/roth-exception-home-seasoned.json")
	if err != nil {
		t.Fatal(err)
	}
	run("forecast", decode(exceptionFile))
	v := run("validate-forecast", example).(object)
	if notes, ok := v["notes"].([]any); !ok || len(notes) != 0 {
		t.Fatal(v)
	}
	casePlan := decode(mustCommand(t, cfg, db, "", "ops", "example", "retire-and-buy")).(object)
	run("validate-forecast", casePlan)
	careRequest := decode(mustCommand(t, cfg, db, "", "ops", "example")).(object)
	careRequest["plan"].(object)["longTermCare"] = object{"currentAge": 40, "probabilityNeedCare": 0.4}
	care := run("validate-forecast", careRequest).(object)
	notes := care["notes"].([]any)
	if len(notes) != 1 {
		t.Fatal(care)
	}
	note := notes[0].(object)
	if note["field"] != "longTermCare.probabilityNeedCare" || note["calculator"] != "long-term-care" || note["code"] != "specified_care_episode" {
		t.Fatal(note)
	}

	run("forecast-summary", example)
	run("compare-plans", object{"baseline": plan, "alternative": plan})
	historyFixture, err := os.ReadFile("../examples/household-historical.json")
	if err != nil {
		t.Fatal(err)
	}
	run("compare-plans", decode(historyFixture))
	run("bank-register-changes", examples["bank-register-changes"])
	empty := object{}
	run("budget-records", empty)
	run("list-budget-records", empty)
	emptyMonth := run("budget-month", object{"month": "2024-02"}).(object)
	for _, v := range []any{nil, object{"status": "unknown", "value": nil}, object{"status": "unknown", "value": object{"currency": "USD", "amount": "0.00"}}, object{"status": "known"}} {
		emptyMonth["opening"] = v
		if err := contracts["budget-month"].result.Validate(emptyMonth); err == nil {
			t.Fatalf("schema accepted invalid opening: %+v", v)
		}
	}
	usd := object{"currency": "USD", "amount": "100.01"}
	accountInput := decode(mustCommand(t, cfg, db, "", "budget", "example", "account-cash"))
	accountResult := run("project-account-cash", accountInput).(object)
	reserve := accountResult["accounts"].(object)["checking"].(object)["reserve"].(object)
	if reserve["daysBelow"] != 2.0 || reserve["lowestCash"].(object)["amount"] != "-500.07" {
		t.Fatal(reserve)
	}
	for _, frequency := range []string{"weekly", "quarterly", "annual"} {
		run("project-cash-calendar", object{"month": "2024-02", "reserveFloor": usd, "entries": []any{object{"id": "bill", "name": "Bill", "amount": usd, "kind": "expense", "frequency": frequency, "startDate": "2024-02-29", "nextWeekday": true}}})
	}
	run("simulate-spending-paths", object{"startingBalance": object{"currency": "USD", "amount": "180.00"}, "withdrawals": []any{object{"currency": "USD", "amount": "90.00"}}, "pathCount": 1, "seed": 0})
	run("simulate-spending-paths", object{"startingBalance": object{"currency": "USD", "amount": "120000.00"}, "withdrawals": []any{object{"currency": "USD", "amount": "500.00"}}, "pathCount": 1, "seed": 0, "spendingPolicy": object{"kind": "vpw", "vpwReturn": 0.05}})
	inhComplete := run("compare-inherited-ira", examples["compare-inherited-ira"]).(object)
	run("compare-inherited-ira", object{
		"accountType":          "roth",
		"priorDecemberBalance": object{"currency": "USD", "amount": "100000.00"},
		"ownerBirthDate":       "1955-06-15",
		"ownerDeathDate":       "2025-07-01",
		"beneficiaryBirthDate": "1985-06-15",
		"beneficiaryClass":     "non_edb",
	})
	run("compare-inherited-ira", object{
		"accountType":          "traditional",
		"priorDecemberBalance": object{"currency": "USD", "amount": "69000.00"},
		"ownerBirthDate":       "1975-06-15",
		"ownerDeathDate":       "2025-07-01",
		"beneficiaryBirthDate": "2010-06-15",
		"beneficiaryClass":     "minor_child",
	})
	inhUnsupported := run("compare-inherited-ira", object{
		"accountType":          "traditional",
		"priorDecemberBalance": object{"currency": "USD", "amount": "100000.00"},
		"ownerBirthDate":       "1945-06-15",
		"ownerDeathDate":       "2019-12-31",
		"beneficiaryClass":     "trust",
	}).(object)
	inhUnsupported["ruleSummary"] = inhComplete["ruleSummary"]
	if err := contracts["compare-inherited-ira"].result.Validate(inhUnsupported); err == nil {
		t.Fatal("schema accepted unsupported inherited IRA result with ruleSummary")
	}
	delete(inhUnsupported, "ruleSummary")
	inhUnsupported["schedules"] = inhComplete["schedules"]
	if err := contracts["compare-inherited-ira"].result.Validate(inhUnsupported); err == nil {
		t.Fatal("schema accepted unsupported inherited IRA result with schedules")
	}
	inhUnsupported["schedules"] = []any{}
	inhUnsupported["unsupportedElections"] = []any{}
	if err := contracts["compare-inherited-ira"].result.Validate(inhUnsupported); err == nil {
		t.Fatal("schema accepted unsupported inherited IRA result with empty unsupportedElections")
	}
	delete(inhComplete, "ruleSummary")
	if err := contracts["compare-inherited-ira"].result.Validate(inhComplete); err == nil {
		t.Fatal("schema accepted complete inherited IRA result without ruleSummary")
	}
	for _, badInhReq := range []object{
		{"ownerBirthDate": "1952-06-15", "ownerDeathDate": "2026-04-01", "beneficiaryClass": "non_edb"},
		{"accountId": "traditional", "priorDecemberBalance": object{"currency": "USD", "amount": "100.00"}, "ownerBirthDate": "1952-06-15", "ownerDeathDate": "2026-04-01", "beneficiaryClass": "non_edb"},
		{"accountType": "traditional", "priorDecemberBalance": object{"currency": "USD", "amount": "-1.00"}, "ownerBirthDate": "1952-06-15", "ownerDeathDate": "2026-04-01", "beneficiaryClass": "non_edb"},
	} {
		if err := contracts["compare-inherited-ira"].request.Validate(badInhReq); err == nil {
			t.Fatalf("schema accepted invalid inherited IRA request: %+v", badInhReq)
		}
	}
	run("compare-rmd-schedule", examples["compare-rmd-schedule"])
	run("compare-rmd-schedule", object{
		"owners": []any{
			object{"id": "spouse-a", "birthDate": "1953-01-02"},
			object{"id": "spouse-b", "birthDate": "1960-01-01"},
		},
		"firstCalendarYear": 2026,
		"years":             1,
		"accounts": []any{
			object{
				"id":                   "ira-a",
				"ownerId":              "spouse-a",
				"type":                 "traditional_ira",
				"priorDecemberBalance": object{"currency": "USD", "amount": "265000.00"},
			},
			object{
				"id":                   "ira-b",
				"ownerId":              "spouse-b",
				"type":                 "traditional_ira",
				"priorDecemberBalance": object{"currency": "USD", "amount": "246000.00"},
			},
		},
		"qcdElections": []any{
			object{
				"accountId":     "ira-a",
				"date":          "2026-03-01",
				"amount":        object{"currency": "USD", "amount": "4000.00"},
				"qualification": "direct_eligible_charity_no_offset",
			},
		},
	})
	run("compare-rmd-schedule", object{
		"ownerBirthDate":    "1953-01-02",
		"firstCalendarYear": 2026,
		"years":             2,
		"deferFirstRmd":     true,
		"accounts": []any{
			object{
				"id":                   "ira",
				"type":                 "traditional_ira",
				"priorDecemberBalance": object{"currency": "USD", "amount": "265000.00"},
			},
		},
		"actualDistributions": []any{
			object{
				"accountId":    "ira",
				"calendarYear": 2027,
				"amount":       object{"currency": "USD", "amount": "15000.00"},
			},
		},
	})
	rmdComplete := run("compare-rmd-schedule", object{
		"ownerBirthDate":    "1951-06-15",
		"firstCalendarYear": 2026,
		"years":             1,
		"accounts": []any{
			object{
				"id":                   "ira",
				"type":                 "traditional_ira",
				"priorDecemberBalance": object{"currency": "USD", "amount": "283000.00"},
				"soleSpouseBirthDate":  "1966-06-15",
			},
		},
	}).(object)
	rmdUnsupported := run("compare-rmd-schedule", object{
		"ownerBirthDate":    "1953-01-02",
		"firstCalendarYear": 2026,
		"years":             2,
		"accounts": []any{
			object{
				"id":                   "ira",
				"type":                 "traditional_ira",
				"priorDecemberBalance": object{"currency": "USD", "amount": "265000.00"},
			},
		},
		"qcdElections": []any{
			object{
				"accountId":     "ira",
				"date":          "2027-01-15",
				"amount":        object{"currency": "USD", "amount": "4000.00"},
				"qualification": "direct_eligible_charity_no_offset",
			},
		},
		"specialCircumstances": []any{"first_year_april_deferral"},
	}).(object)
	rmdUnsupported["totals"] = rmdComplete["totals"]
	if err := contracts["compare-rmd-schedule"].result.Validate(rmdUnsupported); err == nil {
		t.Fatal("schema accepted unsupported RMD schedule result with totals")
	}
	delete(rmdUnsupported, "totals")
	rmdUnsupported["rows"] = rmdComplete["rows"]
	if err := contracts["compare-rmd-schedule"].result.Validate(rmdUnsupported); err == nil {
		t.Fatal("schema accepted unsupported RMD schedule result with non-empty rows")
	}
	rmdUnsupported["rows"] = []any{}
	rmdUnsupported["unsupportedElections"] = []any{}
	if err := contracts["compare-rmd-schedule"].result.Validate(rmdUnsupported); err == nil {
		t.Fatal("schema accepted unsupported RMD schedule result with empty unsupportedElections")
	}
	rmdCompleteWithUnsup := object{
		"status":               rmdComplete["status"],
		"rows":                 rmdComplete["rows"],
		"totals":               rmdComplete["totals"],
		"unsupportedElections": []any{object{"code": "qcd_year_unsupported", "pointer": "/qcdElections/0/date", "message": "unsupported"}},
	}
	if err := contracts["compare-rmd-schedule"].result.Validate(rmdCompleteWithUnsup); err == nil {
		t.Fatal("schema accepted complete RMD schedule result with unsupportedElections")
	}
	delete(rmdComplete, "totals")
	if err := contracts["compare-rmd-schedule"].result.Validate(rmdComplete); err == nil {
		t.Fatal("schema accepted complete RMD schedule result without totals")
	}
	for _, validRMDReq := range []object{
		{"scenarioId": "retire", "firstCalendarYear": 2026, "years": 2},
		{"scenarioId": "retire", "ownerId": "Juniper", "includeSavedQcds": false, "firstCalendarYear": 2026, "years": 1},
		{"ownerBirthDate": "1953-01-02", "firstCalendarYear": 2026, "years": 2, "accountIds": []any{"ira-main"}},
		{"owners": []any{object{"id": "Juniper", "birthDate": "1953-01-02"}, object{"id": "Rowan", "birthDate": "1960-01-01"}}, "firstCalendarYear": 2026, "years": 2, "accountIds": []any{"ira-juniper", "ira-rowan"}},
		{"owners": []any{object{"id": "Juniper", "birthDate": "1953-01-02"}, object{"id": "Rowan", "birthDate": "1960-01-01"}}, "firstCalendarYear": 2026, "years": 1, "accounts": []any{object{"id": "ira-j", "ownerId": "Juniper", "type": "traditional_ira", "priorDecemberBalance": object{"currency": "USD", "amount": "1000.00"}}}},
		{"scenarioId": "retire", "accountIds": []any{"ira-main"}, "firstCalendarYear": 2026, "years": 1, "accounts": []any{object{"id": "extra-ira", "type": "traditional_ira", "priorDecemberBalance": object{"currency": "USD", "amount": "1000.00"}}}},
	} {
		if err := contracts["compare-rmd-schedule"].request.Validate(validRMDReq); err != nil {
			t.Fatalf("schema rejected valid RMD schedule request %+v: %v", validRMDReq, err)
		}
	}
	for _, badRMDReq := range []object{
		{"firstCalendarYear": 2026, "years": 1},
		{"ownerBirthDate": "1953-01-02", "firstCalendarYear": 2026, "years": 1},
		{"accountIds": []any{"ira-main"}, "firstCalendarYear": 2026, "years": 1},
		{"ownerBirthDate": "1953-01-02", "firstCalendarYear": 2026, "years": 1, "accountIds": []any{"ira-main"}, "includeSavedQcds": true},
		{"ownerBirthDate": "1953-01-02", "firstCalendarYear": 2026, "years": 1, "accountIds": []any{}},
		{"ownerBirthDate": "1953-01-02", "firstCalendarYear": 2026, "years": 1, "accounts": []any{}},
		{"scenarioId": "", "firstCalendarYear": 2026, "years": 1},
		{"ownerBirthDate": "1953-01-02", "firstCalendarYear": 2026, "years": 1, "accountIds": []any{"ira-main", "ira-main"}},
		{"owners": []any{}, "firstCalendarYear": 2026, "years": 1, "accounts": []any{object{"id": "ira", "type": "traditional_ira", "priorDecemberBalance": object{"currency": "USD", "amount": "1000.00"}}}},
		{"ownerBirthDate": "1953-01-02", "owners": []any{object{"id": "Juniper", "birthDate": "1953-01-02"}}, "firstCalendarYear": 2026, "years": 1, "accounts": []any{object{"id": "ira", "ownerId": "Juniper", "type": "traditional_ira", "priorDecemberBalance": object{"currency": "USD", "amount": "1000.00"}}}},
		{"scenarioId": "retire", "ownerId": "Juniper", "owners": []any{object{"id": "Juniper", "birthDate": "1953-01-02"}}, "firstCalendarYear": 2026, "years": 1},
	} {
		if err := contracts["compare-rmd-schedule"].request.Validate(badRMDReq); err == nil {
			t.Fatalf("schema accepted invalid RMD schedule request: %+v", badRMDReq)
		}
	}
	eduComplete := run("compare-529-funding", examples["compare-529-funding"]).(object)
	var eduReqMissing, eduReqUnsupported, eduReqNoRate object
	if err := json.Unmarshal(examples["compare-529-funding"].(json.RawMessage), &eduReqMissing); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(examples["compare-529-funding"].(json.RawMessage), &eduReqUnsupported); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(examples["compare-529-funding"].(json.RawMessage), &eduReqNoRate); err != nil {
		t.Fatal(err)
	}
	delete(eduReqMissing, "ordinaryFederalRateBps")
	eduInsufficient := run("compare-529-funding", eduReqMissing).(object)
	eduReqUnsupported["requiredTreatments"] = []any{"state_tax_recapture"}
	eduUnsupported := run("compare-529-funding", eduReqUnsupported).(object)
	if eduComplete["status"] != "complete" || eduInsufficient["status"] != "insufficient_input" || eduUnsupported["status"] != "unsupported" {
		t.Fatalf("unexpected compare-529-funding statuses: %v / %v / %v", eduComplete["status"], eduInsufficient["status"], eduUnsupported["status"])
	}
	eduComplete["issues"] = eduInsufficient["issues"]
	if err := contracts["compare-529-funding"].result.Validate(eduComplete); err == nil {
		t.Fatal("schema accepted complete compare-529-funding result with issues")
	}
	eduUnsupported["issues"] = []any{}
	if err := contracts["compare-529-funding"].result.Validate(eduUnsupported); err == nil {
		t.Fatal("schema accepted unsupported compare-529-funding result without issues")
	}
	delete(eduReqNoRate, "annualReturnBps")
	if err := contracts["compare-529-funding"].request.Validate(eduReqNoRate); err == nil {
		t.Fatal("schema accepted nonempty compare-529-funding years without annualReturnBps")
	}
	for _, validEduReq := range []object{
		{"accountId": "edu-529", "years": []any{}},
		{"accountId": "edu-529", "asOf": "2026-07-01", "openingBalance": object{"currency": "USD", "amount": "0.00"}, "openingBasis": object{"currency": "USD", "amount": "0.00"}, "years": []any{}},
		{"asOf": "2026-07-01", "openingBalance": object{"currency": "USD", "amount": "100.00"}, "years": []any{}},
	} {
		if err := contracts["compare-529-funding"].request.Validate(validEduReq); err != nil {
			t.Fatalf("schema rejected valid compare-529-funding request %+v: %v", validEduReq, err)
		}
	}
	for _, badEduReq := range []object{
		{"years": []any{}},
		{"asOf": "2026-07-01", "years": []any{}},
		{"openingBalance": object{"currency": "USD", "amount": "100.00"}, "years": []any{}},
		{"accountId": "", "years": []any{}},
		{"accountId": "   ", "years": []any{}},
	} {
		if err := contracts["compare-529-funding"].request.Validate(badEduReq); err == nil {
			t.Fatalf("schema accepted invalid compare-529-funding request: %+v", badEduReq)
		}
	}
	eduWithAccount := run("compare-529-funding", examples["compare-529-funding"]).(object)
	eduWithAccount["account"] = object{
		"accountId":                    "edu-529",
		"revision":                     "1",
		"asOf":                         "2025-07-01",
		"statementAsOf":                "2025-07-01",
		"balanceSource":                "account",
		"basisSource":                  "statement",
		"openedOnSource":               "account",
		"basisAnchorDate":              "2025-07-01",
		"beneficiary":                  "Alex",
		"siblingBeneficiaryAccountIds": []any{"edu-529-b"},
		"sharedBeneficiaryWarning":     "Beneficiary \"Alex\" is shared with sibling 529 account(s) [edu-529-b].",
	}
	if err := contracts["compare-529-funding"].result.Validate(eduWithAccount); err != nil {
		t.Fatalf("schema rejected valid compare-529-funding result with account provenance: %v", err)
	}
	for _, badAcct := range []object{
		{"accountId": "edu-529", "revision": "", "asOf": "2025-07-01", "balanceSource": "account", "basisSource": "statement", "openedOnSource": "account"},
		{"accountId": "edu-529", "revision": 1, "asOf": "2025-07-01", "balanceSource": "account", "basisSource": "statement", "openedOnSource": "account"},
		{"accountId": "edu-529", "revision": "1", "asOf": "2025-07-01", "balanceSource": "invalid", "basisSource": "statement", "openedOnSource": "account"},
		{"accountId": "edu-529", "revision": "1", "asOf": "2025-07-01", "balanceSource": "account", "basisSource": "inferred", "openedOnSource": "account"},
		{"accountId": "edu-529", "revision": "1", "asOf": "2025-07-01", "balanceSource": "account", "basisSource": "statement", "openedOnSource": "guessed"},
		{"accountId": "edu-529", "revision": "1", "asOf": "2025-07-01", "balanceSource": "account", "basisSource": "statement", "openedOnSource": "account", "beneficiary": "   "},
		{"accountId": "edu-529", "revision": "1", "asOf": "2025-07-01", "balanceSource": "account", "basisSource": "statement", "openedOnSource": "account", "siblingBeneficiaryAccountIds": []any{}},
		{"accountId": "edu-529", "revision": "1", "asOf": "2025-07-01", "balanceSource": "account", "basisSource": "statement", "openedOnSource": "account", "sharedBeneficiaryWarning": ""},
	} {
		eduWithAccount["account"] = badAcct
		if err := contracts["compare-529-funding"].result.Validate(eduWithAccount); err == nil {
			t.Fatalf("schema accepted invalid compare-529-funding account provenance: %+v", badAcct)
		}
	}
	save529Req := object{
		"account": object{
			"id":          "edu-schema-529",
			"name":        "Schema 529",
			"owners":      []string{"Finch"},
			"institution": "Birch State 529",
			"kind":        "529",
			"beneficiary": "Alex",
			"asOf":        "2025-07-01",
			"balance":     object{"status": "known", "value": object{"currency": "USD", "amount": "10000.00"}},
		},
	}
	if err := contracts["save-investment-account"].request.Validate(save529Req); err != nil {
		t.Fatalf("schema rejected valid 529 save-investment-account request with beneficiary: %v", err)
	}
	save529Req["account"].(object)["beneficiary"] = "   "
	if err := contracts["save-investment-account"].request.Validate(save529Req); err == nil {
		t.Fatal("schema accepted whitespace-only beneficiary on save-investment-account")
	}
	var eduReqMultiHybrid object
	if err := json.Unmarshal(examples["compare-529-funding"].(json.RawMessage), &eduReqMultiHybrid); err != nil {
		t.Fatal(err)
	}
	eduReqMultiHybrid["asOf"] = "2026-07-01"
	eduReqMultiHybrid["openingBalance"] = object{"currency": "USD", "amount": "50000.00"}
	eduReqMultiHybrid["openingBasis"] = object{"currency": "USD", "amount": "30000.00"}
	eduReqMultiHybrid["years"] = []any{}
	eduReqMultiHybrid["hybridLiquidation"] = true
	eduReqMultiHybrid["liquidationPenaltyWaiverAmount"] = object{"currency": "USD", "amount": "5000.00"}
	eduReqMultiHybrid["rollover"].(object)["seasonedBalance"] = object{"currency": "USD", "amount": "50000.00"}
	eduReqMultiHybrid["rollover"].(object)["scheduleYears"] = 5
	eduMultiHybridRes := run("compare-529-funding", eduReqMultiHybrid).(object)
	if eduMultiHybridRes["status"] != "complete" || eduMultiHybridRes["hybridLiquidation"] == nil {
		t.Fatalf("unexpected multi-year hybrid result: %+v", eduMultiHybridRes)
	}
	if err := contracts["compare-529-funding"].result.Validate(eduMultiHybridRes); err != nil {
		t.Fatalf("schema rejected valid multi-year hybrid compare-529-funding result: %v", err)
	}
	for _, badMultiReq := range []object{
		{"asOf": "2026-07-01", "openingBalance": object{"currency": "USD", "amount": "100.00"}, "years": []any{}, "rollover": object{"scheduleYears": 0}},
		{"asOf": "2026-07-01", "openingBalance": object{"currency": "USD", "amount": "100.00"}, "years": []any{}, "rollover": object{"scheduleYears": 11}},
		{"asOf": "2026-07-01", "openingBalance": object{"currency": "USD", "amount": "100.00"}, "years": []any{}, "liquidationPenaltyWaiverAmount": object{"currency": "USD", "amount": "-1.00"}},
	} {
		if err := contracts["compare-529-funding"].request.Validate(badMultiReq); err == nil {
			t.Fatalf("schema accepted invalid multi-year/waiver compare-529-funding request: %+v", badMultiReq)
		}
	}
	eduMultiHybridRes["rollover"].(object)["schedule"].([]any)[0].(object)["limitBasis"] = "invalid_basis"
	if err := contracts["compare-529-funding"].result.Validate(eduMultiHybridRes); err == nil {
		t.Fatal("schema accepted invalid rollover schedule limitBasis")
	}
	eduWithCaps := run("compare-529-funding", object{
		"asOf":                               "2024-07-01",
		"openingBalance":                     object{"currency": "USD", "amount": "50000.00"},
		"openingBasis":                       object{"currency": "USD", "amount": "40000.00"},
		"annualReturnBps":                    0,
		"tuitionInflationBps":                0,
		"priorLifetimeStudentLoanRepayments": object{"currency": "USD", "amount": "2000.00"},
		"years": []any{
			object{
				"contribution":                 object{"currency": "USD", "amount": "0.00"},
				"qualifiedExpenseAtAsOfPrices": object{"currency": "USD", "amount": "0.00"},
				"k12ExpenseAtAsOfPrices":       object{"currency": "USD", "amount": "12000.00"},
				"studentLoanRepayment":         object{"currency": "USD", "amount": "5000.00"},
			},
			object{
				"contribution":                 object{"currency": "USD", "amount": "0.00"},
				"qualifiedExpenseAtAsOfPrices": object{"currency": "USD", "amount": "0.00"},
				"k12ExpenseAtAsOfPrices":       object{"currency": "USD", "amount": "22000.00"},
				"studentLoanRepayment":         object{"currency": "USD", "amount": "4500.00"},
			},
		},
		"ordinaryFederalRateBps": 2200,
		"rollover":               object{"seasonedBalance": object{"currency": "USD", "amount": "0.00"}},
	}).(object)
	if eduWithCaps["status"] != "complete" || eduWithCaps["capSummary"] == nil {
		t.Fatalf("expected complete compare-529-funding result with capSummary, got %+v", eduWithCaps)
	}
	sfComplete := run("plan-529-superfunding", examples["plan-529-superfunding"]).(object)
	sfMarried := run("plan-529-superfunding", object{
		"taxYear":                    2026,
		"giftSplitting":              true,
		"contributionPerBeneficiary": object{"currency": "USD", "amount": "190000.00"},
		"beneficiaryCount":           2,
	}).(object)
	sfUnsupported := run("plan-529-superfunding", object{
		"taxYear":                    2027,
		"contributionPerBeneficiary": object{"currency": "USD", "amount": "95000.00"},
	}).(object)
	if sfComplete["status"] != "complete" || sfMarried["status"] != "complete" || sfUnsupported["status"] != "unsupported" {
		t.Fatalf("unexpected plan-529-superfunding statuses: %v / %v / %v", sfComplete["status"], sfMarried["status"], sfUnsupported["status"])
	}
	sfComplete["issues"] = sfUnsupported["issues"]
	if err := contracts["plan-529-superfunding"].result.Validate(sfComplete); err == nil {
		t.Fatal("schema accepted complete plan-529-superfunding result with issues")
	}
	sfUnsupported["issues"] = []any{}
	if err := contracts["plan-529-superfunding"].result.Validate(sfUnsupported); err == nil {
		t.Fatal("schema accepted unsupported plan-529-superfunding result without issues")
	}
	for _, badSFReq := range []object{
		{"contributionPerBeneficiary": object{"currency": "USD", "amount": "95000.00"}},
		{"taxYear": 2026, "beneficiaryCount": 0, "contributionPerBeneficiary": object{"currency": "USD", "amount": "95000.00"}},
		{"taxYear": 2026, "contributionPerBeneficiary": object{"currency": "USD", "amount": "-1.00"}},
	} {
		if err := contracts["plan-529-superfunding"].request.Validate(badSFReq); err == nil {
			t.Fatalf("schema accepted invalid plan-529-superfunding request: %+v", badSFReq)
		}
	}
	hsaComplete := run("compare-hsa-strategy", examples["compare-hsa-strategy"]).(object)
	hbComplete := run("compare-healthcare-bridge", examples["compare-healthcare-bridge"]).(object)
	var hbReqNoCobra, hbReqInsuff, hbReqUnsupported object
	if err := json.Unmarshal(examples["compare-healthcare-bridge"].(json.RawMessage), &hbReqNoCobra); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(examples["compare-healthcare-bridge"].(json.RawMessage), &hbReqInsuff); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(examples["compare-healthcare-bridge"].(json.RawMessage), &hbReqUnsupported); err != nil {
		t.Fatal(err)
	}
	delete(hbReqNoCobra, "cobra")
	hbNoCobra := run("compare-healthcare-bridge", hbReqNoCobra).(object)
	delete(hbReqInsuff, "futureRulesPolicy")
	hbInsufficient := run("compare-healthcare-bridge", hbReqInsuff).(object)
	hbReqUnsupported["filingStatus"] = "married_separate"
	hbUnsupported := run("compare-healthcare-bridge", hbReqUnsupported).(object)
	if hbComplete["status"] != "complete" || hbNoCobra["status"] != "complete" ||
		hbInsufficient["status"] != "insufficient_input" || hbUnsupported["status"] != "unsupported" {
		t.Fatalf("unexpected compare-healthcare-bridge statuses: %v / %v / %v / %v",
			hbComplete["status"], hbNoCobra["status"], hbInsufficient["status"], hbUnsupported["status"])
	}
	if err := contracts["compare-healthcare-bridge"].request.Validate(object{"scenario": "marketplace"}); err != nil {
		t.Fatalf("schema rejected valid saved scenario compare-healthcare-bridge request: %v", err)
	}
	if err := contracts["compare-healthcare-bridge"].request.Validate(object{"state": "CA"}); err == nil {
		t.Fatal("schema accepted incomplete inline compare-healthcare-bridge request")
	}
	hbComplete["issues"] = hbInsufficient["issues"]
	if err := contracts["compare-healthcare-bridge"].result.Validate(hbComplete); err == nil {
		t.Fatal("schema accepted complete compare-healthcare-bridge result with issues")
	}
	hbUnsupported["magiSensitivity"] = hbNoCobra["magiSensitivity"]
	if err := contracts["compare-healthcare-bridge"].result.Validate(hbUnsupported); err == nil {
		t.Fatal("schema accepted unsupported compare-healthcare-bridge result with magiSensitivity")
	}
	hbInsufficient["issues"] = []any{}
	if err := contracts["compare-healthcare-bridge"].result.Validate(hbInsufficient); err == nil {
		t.Fatal("schema accepted insufficient_input compare-healthcare-bridge result without issues")
	}
	hbSplitAgeReq := object{
		"coverageStartMonth": "2026-01",
		"medicareStartMonth": "2027-01",
		"state":              "CA",
		"householdSize":      2,
		"filingStatus":       "married_joint",
		"ordinaryIncome":     object{"currency": "USD", "amount": "63450.00"},
		"marketplace": object{
			"monthlyEnrollmentPremium": object{"currency": "USD", "amount": "2200.00"},
			"monthlyBenchmarkPremium":  object{"currency": "USD", "amount": "2200.00"},
			"eligibility":              "eligible_federal_coverage",
		},
		"spouseTransition": object{
			"firstMedicareStartMonth": "2026-07",
			"postTransitionMarketplace": object{
				"monthlyEnrollmentPremium": object{"currency": "USD", "amount": "1100.00"},
				"monthlyBenchmarkPremium":  object{"currency": "USD", "amount": "1100.00"},
				"eligibility":              "eligible_federal_coverage",
			},
		},
		"requiredTreatments": []any{"couple_split_age_medicare"},
	}
	hbSplitAge := run("compare-healthcare-bridge", hbSplitAgeReq).(object)
	if hbSplitAge["status"] != "complete" {
		t.Fatalf("expected complete split-age compare-healthcare-bridge result, got %+v", hbSplitAge)
	}
	var hsaReqNullBE, hsaReqMissing, hsaReqUnsupported object
	if err := json.Unmarshal(examples["compare-hsa-strategy"].(json.RawMessage), &hsaReqNullBE); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(examples["compare-hsa-strategy"].(json.RawMessage), &hsaReqMissing); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(examples["compare-hsa-strategy"].(json.RawMessage), &hsaReqUnsupported); err != nil {
		t.Fatal(err)
	}
	hsaReqNullBE["hsaAnnualReturn"] = 0.005
	hsaNullBE := run("compare-hsa-strategy", hsaReqNullBE).(object)
	hsaReqMissing["terminalWithdrawalKind"] = "shoebox_then_nonqualified"
	hsaInsufficient := run("compare-hsa-strategy", hsaReqMissing).(object)
	hsaReqUnsupported["state"] = "CA"
	hsaUnsupported := run("compare-hsa-strategy", hsaReqUnsupported).(object)
	if hsaComplete["status"] != "complete" || hsaNullBE["status"] != "complete" || hsaNullBE["breakEvenYear"] != nil ||
		hsaInsufficient["status"] != "insufficient_input" || hsaUnsupported["status"] != "unsupported" {
		t.Fatalf("unexpected compare-hsa-strategy statuses: %v / %v (be=%v) / %v / %v",
			hsaComplete["status"], hsaNullBE["status"], hsaNullBE["breakEvenYear"], hsaInsufficient["status"], hsaUnsupported["status"])
	}
	// Validate saved hsaAccountId and saved scenario request shapes against schema.
	var hsaSavedAcctReq object
	if err := json.Unmarshal(examples["compare-hsa-strategy"].(json.RawMessage), &hsaSavedAcctReq); err != nil {
		t.Fatal(err)
	}
	delete(hsaSavedAcctReq, "openingHsaBalance")
	hsaSavedAcctReq["hsaAccountId"] = "main-hsa"
	if err := contracts["compare-hsa-strategy"].request.Validate(hsaSavedAcctReq); err != nil {
		t.Fatalf("schema rejected valid saved hsaAccountId compare-hsa-strategy request: %v", err)
	}
	// Saved hsaAccountId request omitting existingUnreimbursedReceipts must also validate (auto-sums shoebox).
	var hsaSavedAcctOmitReceipts object
	if err := json.Unmarshal(examples["compare-hsa-strategy"].(json.RawMessage), &hsaSavedAcctOmitReceipts); err != nil {
		t.Fatal(err)
	}
	delete(hsaSavedAcctOmitReceipts, "openingHsaBalance")
	delete(hsaSavedAcctOmitReceipts, "existingUnreimbursedReceipts")
	hsaSavedAcctOmitReceipts["hsaAccountId"] = "main-hsa"
	if err := contracts["compare-hsa-strategy"].request.Validate(hsaSavedAcctOmitReceipts); err != nil {
		t.Fatalf("schema rejected saved hsaAccountId compare-hsa-strategy request omitting existingUnreimbursedReceipts: %v", err)
	}
	hsaSavedAcctReq["openingHsaBalance"] = object{"currency": "USD", "amount": "10000.00"}
	if err := contracts["compare-hsa-strategy"].request.Validate(hsaSavedAcctReq); err == nil {
		t.Fatal("schema accepted compare-hsa-strategy request with both hsaAccountId and openingHsaBalance without scenario")
	}
	hsaScenReq := object{
		"scenario":                     "hsa-base",
		"horizonYears":                 12,
		"existingUnreimbursedReceipts": object{"currency": "USD", "amount": "1500.00"},
		"alternativeAnnualReturn":      0.07,
		"alternativeAnnualYieldRate":   0.02,
		"alternativeYieldTaxKind":      "qualified_dividend",
		"longTermCapitalGainsRate":     0.15,
		"terminalWithdrawalKind":       "qualified_medical",
	}
	if err := contracts["compare-hsa-strategy"].request.Validate(hsaScenReq); err != nil {
		t.Fatalf("schema rejected valid saved scenario compare-hsa-strategy request: %v", err)
	}
	if err := contracts["compare-hsa-strategy"].request.Validate(object{"horizonYears": 10}); err == nil {
		t.Fatal("schema accepted incomplete inline compare-hsa-strategy request")
	}
	// Validate opt-in lastMonthRule and medicarePartAEffectiveMonth live results and schema bounds.
	var hsaLastMonthReq, hsaLookbackReq object
	if err := json.Unmarshal(examples["compare-hsa-strategy"].(json.RawMessage), &hsaLastMonthReq); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(examples["compare-hsa-strategy"].(json.RawMessage), &hsaLookbackReq); err != nil {
		t.Fatal(err)
	}
	hsaLastMonthReq["horizonYears"] = 2
	hsaLastMonthReq["coverage"] = "self_only"
	hsaLastMonthReq["firstYearEligibleMonths"] = 1
	hsaLastMonthReq["annualEmployeeContribution"] = object{"currency": "USD", "amount": "4400.00"}
	hsaLastMonthReq["contributionChannel"] = "direct_form_8889"
	hsaLastMonthReq["lastMonthRule"] = object{"eligibleDec1": true, "satisfiesTestingPeriod": false}
	hsaLastMonthReq["requiredTaxTreatments"] = []string{"last_month_rule"}
	hsaLastMonthRes := run("compare-hsa-strategy", hsaLastMonthReq).(object)
	if hsaLastMonthRes["status"] != "complete" {
		t.Fatalf("expected complete lastMonthRule compare-hsa-strategy result, got %+v", hsaLastMonthRes)
	}
	hsaLookbackReq["ownerAge"] = 66
	hsaLookbackReq["horizonYears"] = 2
	hsaLookbackReq["coverage"] = "self_only"
	hsaLookbackReq["medicareEnrollmentAge"] = 66
	hsaLookbackReq["medicarePartAEffectiveMonth"] = 10
	hsaLookbackReq["annualEmployeeContribution"] = object{"currency": "USD", "amount": "5400.00"}
	hsaLookbackReq["contributionChannel"] = "direct_form_8889"
	hsaLookbackReq["requiredTaxTreatments"] = []string{"medicare_retroactive_lookback"}
	hsaLookbackRes := run("compare-hsa-strategy", hsaLookbackReq).(object)
	if hsaLookbackRes["status"] != "complete" {
		t.Fatalf("expected complete medicarePartAEffectiveMonth compare-hsa-strategy result, got %+v", hsaLookbackRes)
	}
	hsaLastMonthReq["lastMonthRule"] = object{"eligibleDec1": true}
	if err := contracts["compare-hsa-strategy"].request.Validate(hsaLastMonthReq); err == nil {
		t.Fatal("schema accepted lastMonthRule missing satisfiesTestingPeriod")
	}
	hsaLookbackReq["medicarePartAEffectiveMonth"] = 13
	if err := contracts["compare-hsa-strategy"].request.Validate(hsaLookbackReq); err == nil {
		t.Fatal("schema accepted out-of-range medicarePartAEffectiveMonth 13")
	}
	// Negative result contract assertions.
	hsaComplete["issues"] = hsaInsufficient["issues"]
	if err := contracts["compare-hsa-strategy"].result.Validate(hsaComplete); err == nil {
		t.Fatal("schema accepted complete compare-hsa-strategy result with issues")
	}
	hsaUnsupported["netAdvantage"] = object{"currency": "USD", "amount": "0.00"}
	if err := contracts["compare-hsa-strategy"].result.Validate(hsaUnsupported); err == nil {
		t.Fatal("schema accepted unsupported compare-hsa-strategy result with comparative netAdvantage")
	}
	hsaInsufficient["issues"] = []any{}
	if err := contracts["compare-hsa-strategy"].result.Validate(hsaInsufficient); err == nil {
		t.Fatal("schema accepted insufficient_input compare-hsa-strategy result without issues")
	}
	rothComplete := run("compare-roth-conversions", examples["compare-roth-conversions"]).(object)
	var rothReqMissing, rothReqUnsupported object
	if err := json.Unmarshal(examples["compare-roth-conversions"].(json.RawMessage), &rothReqMissing); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(examples["compare-roth-conversions"].(json.RawMessage), &rothReqUnsupported); err != nil {
		t.Fatal(err)
	}
	delete(rothReqMissing["plan"].(object)["householdRmd"].(object)["accounts"].([]any)[0].(object), "openingNondeductibleBasis")
	rothInsufficient := run("compare-roth-conversions", rothReqMissing).(object)
	rothReqUnsupported["requiredTaxTreatments"] = []any{"state_tax"}
	rothUnsupported := run("compare-roth-conversions", rothReqUnsupported).(object)
	if rothComplete["status"] != "complete" || rothInsufficient["status"] != "insufficient_input" || rothUnsupported["status"] != "unsupported" {
		t.Fatalf("unexpected compare-roth-conversions statuses: %v / %v / %v", rothComplete["status"], rothInsufficient["status"], rothUnsupported["status"])
	}
	rothUnsupported["candidates"] = []any{rothComplete["candidates"].([]any)[0]}
	if err := contracts["compare-roth-conversions"].result.Validate(rothUnsupported); err == nil {
		t.Fatal("schema accepted unsupported compare-roth-conversions result with candidates")
	}
	rothComplete["issues"] = rothInsufficient["issues"]
	if err := contracts["compare-roth-conversions"].result.Validate(rothComplete); err == nil {
		t.Fatal("schema accepted complete compare-roth-conversions result with issues")
	}
	// Validate scenario-only request, saved accountIds/expectedRevisions, and exclusivity rules.
	rothScenReq := object{"scenario": "baseline", "sourceId": "traditional", "destinationId": "roth", "month": 1}
	if err := contracts["compare-roth-conversions"].request.Validate(rothScenReq); err != nil {
		t.Fatalf("schema rejected valid scenario-only compare-roth-conversions request: %v", err)
	}
	rothScenAcctReq := object{
		"scenario":            "baseline",
		"accountIds":          []any{"traditional", "roth"},
		"expectedRevisions":   object{"traditional": "1", "roth": "2"},
		"sourceId":            "traditional",
		"destinationId":       "roth",
		"month":               1,
		"preferentialIncome":  object{"currency": "USD", "amount": "20000.00"},
		"netInvestmentIncome": object{"currency": "USD", "amount": "20000.00"},
	}
	if err := contracts["compare-roth-conversions"].request.Validate(rothScenAcctReq); err != nil {
		t.Fatalf("schema rejected valid scenario+accountIds+expectedRevisions+LTCG/NIIT compare-roth-conversions request: %v", err)
	}
	var rothOptInReq object
	if err := json.Unmarshal(examples["compare-roth-conversions"].(json.RawMessage), &rothOptInReq); err != nil {
		t.Fatal(err)
	}
	rothOptInReq["preferentialIncome"] = object{"currency": "USD", "amount": "20000.00"}
	rothOptInReq["netInvestmentIncome"] = object{"currency": "USD", "amount": "20000.00"}
	rothOptInRes := run("compare-roth-conversions", rothOptInReq).(object)
	if rothOptInRes["status"] != "complete" {
		t.Fatalf("unexpected opt-in compare-roth-conversions status: %v", rothOptInRes["status"])
	}
	if err := contracts["compare-roth-conversions"].result.Validate(rothOptInRes); err != nil {
		t.Fatalf("schema rejected opt-in LTCG/NIIT compare-roth-conversions result: %v", err)
	}
	badUnexec := object{
		"amount":       object{"currency": "USD", "amount": "10000.00"},
		"reasons":      []any{"caller"},
		"status":       "cash_limited",
		"deltaNiitTax": object{"currency": "USD", "amount": "190.00"},
	}
	rothBadUnexec := object{
		"status":       rothOptInRes["status"],
		"incomeYear":   rothOptInRes["incomeYear"],
		"months":       rothOptInRes["months"],
		"rulesVersion": rothOptInRes["rulesVersion"],
		"issues":       []any{},
		"exclusions":   rothOptInRes["exclusions"],
		"thresholds":   rothOptInRes["thresholds"],
		"candidates":   []any{badUnexec},
	}
	if err := contracts["compare-roth-conversions"].result.Validate(rothBadUnexec); err == nil {
		t.Fatal("schema accepted cash_limited compare-roth-conversions candidate with deltaNiitTax")
	}
	var rothBothReq, rothPlanAccts, rothPlanRevs, rothNegPref, rothNegNIIT object
	for _, dst := range []*object{&rothBothReq, &rothPlanAccts, &rothPlanRevs, &rothNegPref, &rothNegNIIT} {
		if err := json.Unmarshal(examples["compare-roth-conversions"].(json.RawMessage), dst); err != nil {
			t.Fatal(err)
		}
	}
	rothBothReq["scenario"] = "baseline"
	rothPlanAccts["accountIds"] = []any{"traditional"}
	rothPlanRevs["expectedRevisions"] = object{"traditional": "1"}
	rothNegPref["preferentialIncome"] = object{"currency": "USD", "amount": "-0.01"}
	rothNegNIIT["netInvestmentIncome"] = object{"currency": "USD", "amount": "-0.01"}
	for _, bad := range []struct {
		name string
		req  object
	}{
		{"both scenario and plan", rothBothReq},
		{"neither scenario nor plan", object{"sourceId": "traditional", "destinationId": "roth", "month": 1}},
		{"plan with accountIds", rothPlanAccts},
		{"plan with expectedRevisions", rothPlanRevs},
		{"scenario with expectedRevisions without accountIds", object{"scenario": "baseline", "expectedRevisions": object{"traditional": "1"}, "sourceId": "traditional", "destinationId": "roth", "month": 1}},
		{"scenario with empty accountIds", object{"scenario": "baseline", "accountIds": []any{}, "sourceId": "traditional", "destinationId": "roth", "month": 1}},
		{"scenario with duplicate accountIds", object{"scenario": "baseline", "accountIds": []any{"traditional", "traditional"}, "sourceId": "traditional", "destinationId": "roth", "month": 1}},
		{"negative preferentialIncome", rothNegPref},
		{"negative netInvestmentIncome", rothNegNIIT},
	} {
		if err := contracts["compare-roth-conversions"].request.Validate(bad.req); err == nil {
			t.Fatalf("schema accepted invalid compare-roth-conversions request (%s)", bad.name)
		}
	}
	rsComplete := run("compare-retirement-strategy", examples["compare-retirement-strategy"]).(object)
	// A horizon starting in the last supported opening year can extend past it.
	rsLate := run("compare-retirement-strategy", object{
		"firstCalendarYear": 2199, "years": 2,
		"household": object{
			"filingStatus": "single", "taxpayerBirthDates": []string{"2139-01-02"},
			"baseAnnualSpending": object{"currency": "USD", "amount": "0.00"},
			"pretaxAccounts": []object{{
				"id": "ira", "birthYear": 2139, "soleSpouseBirthYear": 2200,
				"priorDecemberBalance": object{"currency": "USD", "amount": "10000.00"},
			}},
		},
		"strategies": []object{{
			"id": "baseline", "withdrawalOrder": "taxable_first",
			"rothConversion": object{"startYear": 2200, "endYear": 2200, "maxAnnualConversion": usd},
		}},
	}).(object)
	if rsLate["status"] != "complete" {
		t.Fatalf("expected complete retirement strategy across 2199–2200: %v", rsLate)
	}
	var rsReqMissingMagi, rsReqUnsupportedTreat, rsReqUnsupportedFiling, rsReqUnsupportedWithhold object
	for _, dst := range []*object{&rsReqMissingMagi, &rsReqUnsupportedTreat, &rsReqUnsupportedFiling, &rsReqUnsupportedWithhold} {
		if err := json.Unmarshal(examples["compare-retirement-strategy"].(json.RawMessage), dst); err != nil {
			t.Fatal(err)
		}
	}
	delete(rsReqMissingMagi, "priorMagi")
	rsInsufficient := run("compare-retirement-strategy", rsReqMissingMagi).(object)
	rsReqUnsupportedTreat["requiredTaxTreatments"] = []any{"state_tax"}
	rsUnsupportedTreat := run("compare-retirement-strategy", rsReqUnsupportedTreat).(object)
	rsReqUnsupportedFiling["household"].(object)["filingStatus"] = "married_separate"
	rsUnsupportedFiling := run("compare-retirement-strategy", rsReqUnsupportedFiling).(object)
	rsReqUnsupportedWithhold["household"].(object)["pretaxAccounts"].([]any)[0].(object)["birthYear"] = 1968
	rsReqUnsupportedWithhold["strategies"].([]any)[1].(object)["rothConversion"].(object)["conversionTaxSource"] = "withhold"
	rsUnsupportedWithhold := run("compare-retirement-strategy", rsReqUnsupportedWithhold).(object)
	if rsComplete["status"] != "complete" || rsInsufficient["status"] != "insufficient_input" ||
		rsUnsupportedTreat["status"] != "unsupported" || rsUnsupportedFiling["status"] != "unsupported" ||
		rsUnsupportedWithhold["status"] != "unsupported" {
		t.Fatalf("unexpected compare-retirement-strategy statuses: %v / %v / %v / %v / %v",
			rsComplete["status"], rsInsufficient["status"], rsUnsupportedTreat["status"],
			rsUnsupportedFiling["status"], rsUnsupportedWithhold["status"])
	}
	// Validate scenario-only request and oneOf exclusivity (reject both or neither, unknown fields, negative amounts).
	rsScenReq := object{
		"scenario": "retire-base",
		"strategies": []any{
			object{"id": "baseline", "withdrawalOrder": "taxable_first"},
		},
	}
	if err := contracts["compare-retirement-strategy"].request.Validate(rsScenReq); err != nil {
		t.Fatalf("schema rejected valid scenario-only compare-retirement-strategy request: %v", err)
	}
	var rsBothReq object
	if err := json.Unmarshal(examples["compare-retirement-strategy"].(json.RawMessage), &rsBothReq); err != nil {
		t.Fatal(err)
	}
	rsBothReq["scenario"] = "retire-base"
	if err := contracts["compare-retirement-strategy"].request.Validate(rsBothReq); err == nil {
		t.Fatal("schema accepted compare-retirement-strategy request with both scenario and household")
	}
	if err := contracts["compare-retirement-strategy"].request.Validate(object{
		"firstCalendarYear": 2026,
		"years":             10,
		"strategies":        []any{object{"id": "baseline", "withdrawalOrder": "taxable_first"}},
	}); err == nil {
		t.Fatal("schema accepted compare-retirement-strategy request with neither scenario nor household")
	}
	rsScenUnknown := object{
		"scenario":     "retire-base",
		"unknownField": true,
		"strategies":   []any{object{"id": "baseline", "withdrawalOrder": "taxable_first"}},
	}
	if err := contracts["compare-retirement-strategy"].request.Validate(rsScenUnknown); err == nil {
		t.Fatal("schema accepted compare-retirement-strategy request with unknown field")
	}
	// Negative result contract assertions.
	rsCompleteBad := object{}
	for k, v := range rsComplete {
		rsCompleteBad[k] = v
	}
	rsCompleteBad["issues"] = rsInsufficient["issues"]
	if err := contracts["compare-retirement-strategy"].result.Validate(rsCompleteBad); err == nil {
		t.Fatal("schema accepted complete compare-retirement-strategy result with issues")
	}
	rsUnsupportedBad := object{}
	for k, v := range rsUnsupportedTreat {
		rsUnsupportedBad[k] = v
	}
	rsUnsupportedBad["strategies"] = []any{rsComplete["strategies"].([]any)[0]}
	if err := contracts["compare-retirement-strategy"].result.Validate(rsUnsupportedBad); err == nil {
		t.Fatal("schema accepted unsupported compare-retirement-strategy result with strategies")
	}
	rsInsufficientBad := object{}
	for k, v := range rsInsufficient {
		rsInsufficientBad[k] = v
	}
	rsInsufficientBad["issues"] = []any{}
	if err := contracts["compare-retirement-strategy"].result.Validate(rsInsufficientBad); err == nil {
		t.Fatal("schema accepted insufficient_input compare-retirement-strategy result without issues")
	}
	claimingComplete := run("compare-social-security-claiming", examples["compare-social-security-claiming"]).(object)
	completeRow := claimingComplete["pairs"].([]any)[0].(object)
	if completeRow["breakEvenVsEarliestMonth"] != "2045-02" {
		t.Fatalf("expected breakEvenVsEarliestMonth 2045-02 on sample, got %v", completeRow["breakEvenVsEarliestMonth"])
	}
	claimingNullBreakEven := run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2044-01"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "1000.00"}, "deathMonth": "2045-02"},
		},
		"claimPairs": []any{object{"aAgeMonths": 840, "bAgeMonths": 744}},
	}).(object)
	nullRow := claimingNullBreakEven["pairs"].([]any)[0].(object)
	if v, present := nullRow["breakEvenVsEarliestMonth"]; !present || v != nil {
		t.Fatalf("expected explicit null breakEvenVsEarliestMonth on short-longevity row, got present=%v val=%v", present, v)
	}
	if err := contracts["compare-social-security-claiming"].request.Validate(object{"scenario": "baseline"}); err != nil {
		t.Fatalf("schema rejected valid scenario-only compare-social-security-claiming request: %v", err)
	}
	var ssBothReq object
	if err := json.Unmarshal(examples["compare-social-security-claiming"].(json.RawMessage), &ssBothReq); err != nil {
		t.Fatal(err)
	}
	ssBothReq["scenario"] = "baseline"
	if err := contracts["compare-social-security-claiming"].request.Validate(ssBothReq); err == nil {
		t.Fatal("schema accepted compare-social-security-claiming request with both scenario and spouses")
	}
	if err := contracts["compare-social-security-claiming"].request.Validate(object{}); err == nil {
		t.Fatal("schema accepted compare-social-security-claiming request with neither scenario nor spouses")
	}
	claimingUnsupported := run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2044-01"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "1000.00"}, "deathMonth": "2055-01"},
		},
		"claimPairs":           []any{object{"aAgeMonths": 840, "bAgeMonths": 744}},
		"specialCircumstances": []any{"earnings_test"},
	}).(object)
	claimingUnavailable := run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2044-01"},
			object{"birthDate": "1954-02-02", "monthlyPia": object{"currency": "USD", "amount": "1000.00"}, "deathMonth": "2055-01"},
		},
		"claimPairs": []any{object{"aAgeMonths": 840, "bAgeMonths": 744}},
	}).(object)
	run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2032-01"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "1000.00"}, "deathMonth": "2054-01"},
		},
	})
	run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2024-01"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "1000.00"}, "deathMonth": "2054-01"},
		},
		"claimPairs": []any{object{"aAgeMonths": 804, "bAgeMonths": 804}},
	})
	run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1960-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2023-12"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "1000.00"}, "deathMonth": "2054-01"},
		},
		"claimPairs": []any{object{"aAgeMonths": 744, "bAgeMonths": 744}},
	})
	delete(completeRow, "breakEvenVsEarliestMonth")
	if err := contracts["compare-social-security-claiming"].result.Validate(claimingComplete); err == nil {
		t.Fatal("schema accepted complete claiming row without breakEvenVsEarliestMonth")
	}
	claimingUnsupported["pairs"].([]any)[0].(object)["breakEvenVsEarliestMonth"] = nil
	if err := contracts["compare-social-security-claiming"].result.Validate(claimingUnsupported); err == nil {
		t.Fatal("schema accepted unsupported claiming row with breakEvenVsEarliestMonth")
	}
	delete(claimingUnsupported["pairs"].([]any)[0].(object), "breakEvenVsEarliestMonth")
	claimingUnsupported["bestPair"] = object{"aAgeMonths": 840, "bAgeMonths": 744}
	if err := contracts["compare-social-security-claiming"].result.Validate(claimingUnsupported); err == nil {
		t.Fatal("schema accepted unsupported claiming result with bestPair")
	}
	claimingUnavailable["forecastInputs"].(object)["earners"] = []any{}
	if err := contracts["compare-social-security-claiming"].result.Validate(claimingUnavailable); err == nil {
		t.Fatal("schema accepted unavailable forecastInputs with earners")
	}
	run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2044-01"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "0.00"}, "deathMonth": "2055-01"},
		},
		"claimPairs": []any{
			object{"aAgeMonths": 744, "bAgeMonths": 744},
			object{"aAgeMonths": 804, "bAgeMonths": 804},
			object{"aAgeMonths": 840, "bAgeMonths": 744},
			object{"aAgeMonths": 840, "bAgeMonths": 804},
		},
	})
	run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2044-01"},
		},
	})
	run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2044-01"},
		},
		"claimPairs": []any{object{"aAgeMonths": 744}, object{"aAgeMonths": 804}, object{"aAgeMonths": 840}},
	})
	if err := contracts["compare-social-security-claiming"].request.Validate(object{"spouses": []any{}}); err == nil {
		t.Fatal("schema accepted compare-social-security-claiming request with empty spouses")
	}
	if err := contracts["compare-social-security-claiming"].request.Validate(object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2044-01"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "1000.00"}, "deathMonth": "2055-01"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "500.00"}, "deathMonth": "2055-01"},
		},
	}); err == nil {
		t.Fatal("schema accepted compare-social-security-claiming request with three spouses")
	}
	run("compare-mortgage-refinance", examples["compare-mortgage-refinance"])
	var refiNPVReq object
	if err := json.Unmarshal(examples["compare-mortgage-refinance"].(json.RawMessage), &refiNPVReq); err != nil {
		t.Fatal(err)
	}
	refiNPVReq["annualOpportunityRate"] = 0.05
	run("compare-mortgage-refinance", refiNPVReq)
	refiNPVReq["annualOpportunityRate"] = 0
	run("compare-mortgage-refinance", refiNPVReq)
	var refiCashOutReq object
	if err := json.Unmarshal(examples["compare-mortgage-refinance"].(json.RawMessage), &refiCashOutReq); err != nil {
		t.Fatal(err)
	}
	refiCashOutReq["cashOutAmount"] = object{"currency": "USD", "amount": "50000.00"}
	refiCashOutReq["appraisedValue"] = object{"currency": "USD", "amount": "400000.00"}
	refiCashOutReq["pmiDropRule"] = "hpa_78_scheduled"
	refiCashOutReq["newPMI"] = object{"monthly": object{"currency": "USD", "amount": "180.00"}}
	run("compare-mortgage-refinance", refiCashOutReq)
	refiCashOutReq["annualOpportunityRate"] = 0.05
	run("compare-mortgage-refinance", refiCashOutReq)
	var refi80ExemptReq object
	if err := json.Unmarshal(examples["compare-mortgage-refinance"].(json.RawMessage), &refi80ExemptReq); err != nil {
		t.Fatal(err)
	}
	refi80ExemptReq["currentBalance"] = object{"currency": "USD", "amount": "320000.00"}
	refi80ExemptReq["appraisedValue"] = object{"currency": "USD", "amount": "400000.00"}
	refi80ExemptReq["pmiDropRule"] = "hpa_78_scheduled"
	delete(refi80ExemptReq, "newPMI")
	run("compare-mortgage-refinance", refi80ExemptReq)
	var refiTaxReq object
	if err := json.Unmarshal(examples["compare-mortgage-refinance"].(json.RawMessage), &refiTaxReq); err != nil {
		t.Fatal(err)
	}
	refiTaxReq["federalTax"] = object{
		"marginalRateBps":      2400,
		"itemizing":            true,
		"acquisitionDebtLimit": object{"currency": "USD", "amount": "750000.00"},
		"unamortizedOldPoints": object{"currency": "USD", "amount": "2400.00"},
	}
	run("compare-mortgage-refinance", refiTaxReq)
	refiTaxReq["annualOpportunityRate"] = 0.05
	run("compare-mortgage-refinance", refiTaxReq)
	delete(refiTaxReq, "annualOpportunityRate")
	refiTaxReq["federalTax"] = object{
		"marginalRateBps": 2400,
		"itemizing":       false,
	}
	run("compare-mortgage-refinance", refiTaxReq)
	refiNullCrossings := run("compare-mortgage-refinance", object{
		"asOf":                   "2026-01-31",
		"currentBalance":         object{"currency": "USD", "amount": "10.07"},
		"currentAnnualRate":      0,
		"currentRemainingMonths": 2,
		"newAnnualRate":          0,
		"newTermMonths":          2,
		"closingCostMode":        "upfront_cash",
		"closingCosts":           object{"currency": "USD", "amount": "0.01"},
		"currentPMI":             object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
		"newPMI":                 object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
		"horizonMonths":          2,
	}).(object)
	refiMissing := run("compare-mortgage-refinance", object{
		"asOf":                   "2026-01-31",
		"currentBalance":         object{"currency": "USD", "amount": "300000.00"},
		"currentAnnualRate":      0.07,
		"currentRemainingMonths": 264,
		"newAnnualRate":          0.0575,
		"newTermMonths":          360,
		"closingCostMode":        "upfront_cash",
		"closingCosts":           object{"currency": "USD", "amount": "5000.00"},
		"currentPMI":             object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
		"horizonMonths":          60,
	}).(object)
	refiUnsupported := run("compare-mortgage-refinance", object{
		"asOf":                   "2026-01-31",
		"currentBalance":         object{"currency": "USD", "amount": "300000.00"},
		"currentAnnualRate":      0.07,
		"currentRemainingMonths": 264,
		"newAnnualRate":          0.0575,
		"newTermMonths":          360,
		"closingCostMode":        "upfront_cash",
		"closingCosts":           object{"currency": "USD", "amount": "5000.00"},
		"currentPMI":             object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
		"newPMI":                 object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
		"horizonMonths":          60,
		"specialCircumstances":   []any{"cash_out"},
	}).(object)
	run("compare-mortgage-refinance", object{
		"asOf":                   "2026-01-31",
		"currentBalance":         object{"currency": "USD", "amount": "0.00"},
		"currentAnnualRate":      0.07,
		"currentRemainingMonths": 264,
		"newAnnualRate":          0.0575,
		"newTermMonths":          360,
		"closingCostMode":        "upfront_cash",
		"closingCosts":           object{"currency": "USD", "amount": "5000.00"},
		"horizonMonths":          60,
	})
	// Verify schema rejects source exclusivity violations, missing inline rate/term, invalid PMI quotes, missing nullable fields, and status-branch leaks.
	for _, badRefiReq := range []object{
		{"asOf": "2026-01-31", "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "loanId": "birch", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "newPMI": object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 12}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60, "annualOpportunityRate": -0.01},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60, "annualOpportunityRate": 1.01},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "pmiDropRule": "hpa_78_scheduled", "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "appraisedValue": object{"currency": "USD", "amount": "0.00"}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "cashOutAmount": object{"currency": "USD", "amount": "-1.00"}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "newPMI": object{"monthly": object{"currency": "USD", "amount": "180.00"}}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "appraisedValue": object{"currency": "USD", "amount": "400000.00"}, "pmiDropRule": "hpa_78_scheduled", "newPMI": object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 12}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60, "federalTax": object{"marginalRateBps": -1, "itemizing": true}},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60, "federalTax": object{"marginalRateBps": 10001, "itemizing": true}},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60, "federalTax": object{"marginalRateBps": 2400, "itemizing": true, "acquisitionDebtLimit": object{"currency": "USD", "amount": "-1.00"}}},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60, "federalTax": object{"marginalRateBps": 2400, "itemizing": true, "unamortizedOldPoints": object{"currency": "USD", "amount": "-1.00"}}},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60, "federalTax": object{"itemizing": true}},
	} {
		if err := contracts["compare-mortgage-refinance"].request.Validate(badRefiReq); err == nil {
			t.Fatalf("schema accepted invalid mortgage refinance request: %+v", badRefiReq)
		}
	}
	delete(refiNullCrossings, "netWorthReversalMonth")
	if err := contracts["compare-mortgage-refinance"].result.Validate(refiNullCrossings); err == nil {
		t.Fatal("schema accepted complete mortgage refinance result missing netWorthReversalMonth")
	}
	refiMissing["keep"] = object{}
	if err := contracts["compare-mortgage-refinance"].result.Validate(refiMissing); err == nil {
		t.Fatal("schema accepted insufficient_input mortgage refinance result with keep")
	}
	delete(refiMissing, "keep")
	for _, leak := range []struct {
		key string
		val any
	}{
		{"netCashProceeds", object{"currency": "USD", "amount": "44000.00"}},
		{"newLtvBps", 8750},
		{"derivedNewPmiMonths", 84},
	} {
		refiMissing[leak.key] = leak.val
		if err := contracts["compare-mortgage-refinance"].result.Validate(refiMissing); err == nil {
			t.Fatalf("schema accepted insufficient_input mortgage refinance result with %s", leak.key)
		}
		delete(refiMissing, leak.key)
	}
	refiUnsupported["missing"] = []any{"/newPMI"}
	if err := contracts["compare-mortgage-refinance"].result.Validate(refiUnsupported); err == nil {
		t.Fatal("schema accepted unsupported mortgage refinance result with missing")
	}
	delete(refiUnsupported, "missing")
	refiUnsupported["npvBreakEvenMonth"] = 21
	if err := contracts["compare-mortgage-refinance"].result.Validate(refiUnsupported); err == nil {
		t.Fatal("schema accepted unsupported mortgage refinance result with npvBreakEvenMonth")
	}
	delete(refiUnsupported, "npvBreakEvenMonth")
	refiUnsupported["afterTaxBreakEvenMonth"] = 27
	if err := contracts["compare-mortgage-refinance"].result.Validate(refiUnsupported); err == nil {
		t.Fatal("schema accepted unsupported mortgage refinance result with afterTaxBreakEvenMonth")
	}
	run("assess-spending-paths", object{"startingBalance": object{"currency": "USD", "amount": "9.99"}, "withdrawals": []any{object{"currency": "USD", "amount": "10.00"}}, "paths": []any{object{"id": "flat", "equityReturns": []any{0}}}})
	run("assess-spending-paths", object{
		"startingBalance": object{"currency": "USD", "amount": "100000.00"},
		"withdrawals":     []any{object{"currency": "USD", "amount": "500.00"}},
		"paths":           []any{object{"id": "flat", "equityReturns": []any{0}}},
		"spendingPolicy": object{
			"kind":            "guardrails",
			"upperGuardrail":  0.2,
			"lowerGuardrail":  0.2,
			"cutPct":          0.1,
			"raisePct":        0.1,
			"inflationFreeze": true,
			"annualInflation": 0.03,
			"floorMonthly":    object{"currency": "USD", "amount": "400.00"},
			"ceilingMonthly":  object{"currency": "USD", "amount": "600.00"},
		},
	})
	run("assess-spending-paths", object{
		"startingBalance": object{"currency": "USD", "amount": "100000.00"},
		"withdrawals":     []any{object{"currency": "USD", "amount": "500.00"}},
		"paths":           []any{object{"id": "flat", "equityReturns": []any{0}}},
		"spendingPolicy": object{
			"kind":       "smile",
			"startAge":   74,
			"smileBands": []any{object{"minAge": 65, "multiplier": 1.0}, object{"minAge": 75, "multiplier": 0.9}},
		},
	})
	goal := decode(mustCommand(t, cfg, db, "", "invest", "example", "investment-target")).(object)
	run("investment-target", goal)
	goal["scheduledDeposits"] = []any{object{"month": 2, "amount": usd}}
	run("investment-target", goal)
	for _, bad := range []any{object{"month": 0, "amount": usd}, object{"month": 2, "amount": object{"currency": "USD", "amount": "-1.00"}}, object{"month": 2}} {
		goal["scheduledDeposits"] = []any{bad}
		if err := contracts["investment-target"].request.Validate(goal); err == nil {
			t.Fatalf("schema accepted deposit %v", bad)
		}
	}
	delete(goal, "scheduledDeposits")
	goal["annualInflation"] = .02
	run("investment-target", goal)
	goal["annualInflation"] = -1.
	if err := contracts["investment-target"].request.Validate(goal); err == nil {
		t.Fatal("schema accepted a price level of zero")
	}
	run("project-cash-calendar", object{"month": "2024-02", "reserveFloor": usd, "entries": []any{}})
	bankFile, err := os.ReadFile("../examples/bank-statement.json")
	if err != nil {
		t.Fatal(err)
	}
	run("save-merchant-rule", examples["save-merchant-rule"])
	run("merchant-rules", object{})
	run("list-merchant-rules", object{})
	csvFile, err := os.ReadFile("../examples/bank-csv-first.json")
	if err != nil {
		t.Fatal(err)
	}
	csv := decode(csvFile).(object)
	csv["destination"] = "csv-checking"
	cardFile, err := os.ReadFile("../examples/card-register-csv.json")
	if err != nil {
		t.Fatal(err)
	}
	run("preview-bank-statement", decode(cardFile).(object)["card"])
	run("preview-bank-statement", csv)
	run("import-bank-statement", csv)
	noID := object{"bankId": "demo-no-id", "accountId": "savings", "destination": "reviewed-savings",
		"csvMapping": object{"dateColumn": "Date", "payeeColumn": "Payee", "amountColumn": "Amount", "dateFormat": "YYYY-MM-DD", "currency": "USD", "referencePolicy": "review_missing"},
		"statement":  "Date,Payee,Amount\n2026-04-01,Parking,-2.35\n"}
	preview := run("preview-bank-statement", noID).(object)
	review := preview["rows"].([]any)[0].(object)["referenceReview"].(object)
	noID["csvReferences"] = object{review["rowToken"].(string): object{"fitId": "PARKING", "action": "new", "candidateVersion": review["candidateVersion"]}}
	run("import-bank-statement", noID)
	presetFile, err := os.ReadFile("../examples/bank-csv-presets.json")
	if err != nil {
		t.Fatal(err)
	}
	presetExamples := decode(presetFile).(object)
	amexPreset := presetExamples["amex"].(object)
	amexPreset["transfers"].(object)["320260200000000003"].(object)["counterparty"] = "preset-checking"
	amexPrev := run("preview-bank-statement", amexPreset).(object)
	if amexPrev["csvPreset"] != "amex-card" || amexPrev["ready"] != true {
		t.Fatalf("unexpected amex preset preview: %+v", amexPrev)
	}
	run("import-bank-statement", amexPreset)
	chasePreset := presetExamples["chaseChecking"].(object)
	chasePreset["destination"] = "preset-checking"
	chasePrev := run("preview-bank-statement", chasePreset).(object)
	if chasePrev["csvPreset"] != "chase-checking" || chasePrev["ready"] != false {
		t.Fatalf("unexpected chase preset preview: %+v", chasePrev)
	}
	chaseRev := chasePrev["rows"].([]any)[0].(object)["referenceReview"].(object)
	chasePreset["csvReferences"] = object{chaseRev["rowToken"].(string): object{"fitId": "chk-pay-jan", "action": "new", "candidateVersion": chaseRev["candidateVersion"]}}
	chasePreset["transfers"] = object{"chk-pay-jan": object{"id": "pay-jan", "counterparty": "amex", "cardPayment": true}}
	chaseImp := run("import-bank-statement", chasePreset).(object)
	if chaseImp["csvPreset"] != "chase-checking" || chaseImp["ready"] != true {
		t.Fatalf("unexpected chase preset import: %+v", chaseImp)
	}
	if err := contracts["preview-bank-statement"].request.Validate(object{
		"bankId": "b", "accountId": "a", "destination": "d", "csvPreset": "unknown-bank", "statement": "",
	}); err == nil {
		t.Fatal("schema accepted invalid csvPreset enum value")
	}
	if err := contracts["preview-bank-statement"].request.Validate(object{
		"bankId": "b", "accountId": "a", "destination": "d", "statement": "",
		"csvMapping": object{"currency": "USD", "dateFormat": "YYYY-MM-DD", "dateColumn": "Date", "payeeColumn": "Payee", "amountColumn": "Amount", "amountFormat": "euro"},
	}); err == nil {
		t.Fatal("schema accepted invalid csvMapping.amountFormat enum value")
	}
	bank := decode(bankFile)
	run("preview-bank-statement", bank)
	run("import-bank-statement", bank)
	spending := run("category-spending", object{"month": "2024-01"}).(object)
	bankRows := spending["postings"].([]any)
	posted := bankRows[1].(object)
	run("attribute-bank-posting", object{"destination": posted["destination"], "fitId": posted["fitId"], "revision": posted["revision"], "allocations": []object{{"category": "groceries", "amount": object{"currency": "USD", "amount": "75.50"}}}})
	observedSpending := object{"firstMonth": "2024-01", "lastMonth": "2024-01", "destinations": []string{"checking"}, "categories": []string{"groceries"}}
	run("retirement-spending-baseline", observedSpending)
	choicesFixture, err := os.ReadFile("../examples/retirement-spending-baseline.json")
	if err != nil {
		t.Fatal(err)
	}
	run("create-scenario", object{"scenario": "choices", "plan": decode(choicesFixture).(object)["plan"]})
	run("compare-retirement-spending", object{"scenario": "choices", "months": 1, "cashFloor": usd, "annualSpending": []object{usd}, "observedBaseline": observedSpending})
	run("save-reimbursement-claim", object{"revision": "", "claim": object{"id": "meals", "payer": "Example Employer", "expense": object{"fitId": posted["fitId"], "destination": posted["destination"]}, "claimedAmount": object{"currency": "USD", "amount": "50.00"}}})
	run("reimbursement-claims", examples["reimbursement-claims"])
	run("list-reimbursement-claims", examples["list-reimbursement-claims"])
	run("save-lender-loan", examples["save-lender-loan"])
	run("save-lender-loan", object{
		"id":                 "mortgage-defaults",
		"date":               "2024-01-01",
		"principal":          object{"currency": "USD", "amount": "300000.00"},
		"defaultApr":         0.07,
		"defaultMinPayment":  object{"currency": "USD", "amount": "2230.27"},
		"originalTermMonths": 264,
		"monthlyPI":          object{"currency": "USD", "amount": "2235.00"},
		"pmi":                object{"monthly": object{"currency": "USD", "amount": "180.00"}, "months": 36},
	})
	for _, badLoan := range []object{
		{"id": "bad-loan", "date": "2024-01-01", "principal": object{"currency": "USD", "amount": "100.00"}, "defaultApr": 1.5},
		{"id": "bad-loan", "date": "2024-01-01", "principal": object{"currency": "USD", "amount": "100.00"}, "defaultMinPayment": object{"currency": "USD", "amount": "-1.00"}},
		{"id": "bad-loan", "date": "2024-01-01", "principal": object{"currency": "USD", "amount": "100.00"}, "originalTermMonths": 0},
		{"id": "bad-loan", "date": "2024-01-01", "principal": object{"currency": "USD", "amount": "100.00"}, "monthlyPI": object{"currency": "USD", "amount": "0.00"}},
		{"id": "bad-loan", "date": "2024-01-01", "principal": object{"currency": "USD", "amount": "100.00"}, "pmi": object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 12}},
	} {
		if err := contracts["save-lender-loan"].request.Validate(badLoan); err == nil {
			t.Fatalf("schema accepted invalid save-lender-loan contractual terms: %+v", badLoan)
		}
	}
	updated := run("category-spending", object{"month": "2024-01"}).(object)["postings"].([]any)[1].(object)
	run("record-loan-payment", object{"fitId": updated["fitId"], "destination": updated["destination"], "revision": updated["revision"], "loanId": "term-loan", "principal": object{"currency": "USD", "amount": "70.00"}, "interest": object{"currency": "USD", "amount": "5.50"}})
	run("record-escrow-disbursement", examples["record-escrow-disbursement"])
	run("loan-register", examples["loan-register"])
	run("get-loan-register", examples["get-loan-register"])
	run("compare-debt-payoff", object{
		"asOf":                "2024-01-31",
		"extraMonthlyPayment": object{"currency": "USD", "amount": "50.00"},
		"savedLoans":          []object{{"loanId": "term-loan", "apr": 0.12, "minPayment": object{"currency": "USD", "amount": "100.00"}}, {"loanId": "mortgage-defaults"}},
		"inlineLoans":         []object{{"id": "auto-small", "balance": object{"currency": "USD", "amount": "200.00"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "50.00"}}},
	})
	debtCustom := run("compare-debt-payoff", object{
		"asOf":                "2026-01-31",
		"extraMonthlyPayment": object{"currency": "USD", "amount": "400.00"},
		"customOrder":         []string{"store-promo", "card-small-high"},
		"lumpSumPayments":     []object{{"month": "2026-04", "amount": object{"currency": "USD", "amount": "100.00"}}},
		"inlineLoans": []object{
			{"id": "card-small-high", "balance": object{"currency": "USD", "amount": "1000.00"}, "apr": 0.24, "minPayment": object{"currency": "USD", "amount": "50.00"}},
			{"id": "store-promo", "balance": object{"currency": "USD", "amount": "1500.00"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "100.00"}, "promo": object{"postPromoApr": 0.2999, "promoEndMonth": "2026-04", "deferredInterest": true}},
		},
	}).(object)
	if _, ok := debtCustom["custom"]; !ok {
		t.Fatal("compare-debt-payoff with customOrder omitted custom result")
	}
	dviComplete := run("compare-debt-vs-invest", object{
		"asOf":                    "2024-01-31",
		"extraMonthlyPayment":     object{"currency": "USD", "amount": "50.00"},
		"expectedAnnualReturnBps": 700,
		"capitalGainsTaxRateBps":  1500,
		"savedLoans":              []object{{"loanId": "term-loan", "apr": 0.12, "minPayment": object{"currency": "USD", "amount": "100.00"}, "marginalTaxDeductionRateBps": 2400}},
		"inlineLoans":             []object{{"id": "auto-small", "balance": object{"currency": "USD", "amount": "200.00"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "50.00"}}},
	}).(object)
	dviIncomplete := run("compare-debt-vs-invest", object{
		"asOf":                    "2026-01-31",
		"extraMonthlyPayment":     object{"currency": "USD", "amount": "1.00"},
		"expectedAnnualReturnBps": 700,
		"capitalGainsTaxRateBps":  1500,
		"inlineLoans":             []object{{"id": "solo", "balance": object{"currency": "USD", "amount": "100.00"}, "apr": 0.12, "minPayment": object{"currency": "USD", "amount": "1.00"}}},
	}).(object)
	run("compare-debt-vs-invest", object{
		"asOf":                    "2026-01-31",
		"extraMonthlyPayment":     object{"currency": "USD", "amount": "0.00"},
		"expectedAnnualReturnBps": 700,
		"capitalGainsTaxRateBps":  1500,
		"inlineLoans":             []object{{"id": "over", "balance": object{"currency": "USD", "amount": "1200.01"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "1.00"}}},
	})
	dviIncomplete["netWorthDelta"] = object{"currency": "USD", "amount": "0.00"}
	if err := contracts["compare-debt-vs-invest"].result.Validate(dviIncomplete); err == nil {
		t.Fatal("schema accepted insufficient_payment compare-debt-vs-invest with non-null netWorthDelta")
	}
	dviComplete["winner"] = nil
	if err := contracts["compare-debt-vs-invest"].result.Validate(dviComplete); err == nil {
		t.Fatal("schema accepted complete compare-debt-vs-invest with null winner")
	}
	if err := contracts["compare-debt-vs-invest"].request.Validate(object{
		"asOf":                    "2026-01-31",
		"extraMonthlyPayment":     object{"currency": "USD", "amount": "0.00"},
		"expectedAnnualReturnBps": 700,
		"capitalGainsTaxRateBps":  1500,
	}); err == nil {
		t.Fatal("schema accepted compare-debt-vs-invest request without savedLoans or inlineLoans")
	}
	run("compare-mortgage-refinance", object{
		"asOf":            "2024-01-31",
		"loanId":          "mortgage-defaults",
		"newAnnualRate":   0.0575,
		"newTermMonths":   360,
		"closingCostMode": "upfront_cash",
		"closingCosts":    object{"currency": "USD", "amount": "5000.00"},
		"discountPoints":  object{"currency": "USD", "amount": "1000.00"},
		"newPMI":          object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
		"horizonMonths":   60,
	})
	qcdFixture, err := os.ReadFile("../examples/qualified-charitable-distribution.json")
	if err != nil {
		t.Fatal(err)
	}
	run("create-scenario", object{"scenario": "rmd-qcd-saved", "plan": decode(qcdFixture).(object)["plan"]})
	run("save-investment-account", object{
		"account": object{
			"id":          "traditional",
			"name":        "Traditional IRA",
			"owners":      []string{"Juniper"},
			"institution": "Example Custodian",
			"kind":        "traditional-ira",
			"asOf":        "2025-12-31",
			"balance":     object{"status": "known", "value": object{"currency": "USD", "amount": "265000.00"}},
		},
	})
	run("compare-rmd-schedule", object{"scenarioId": "rmd-qcd-saved", "firstCalendarYear": 2026, "years": 1})
	run("compare-rmd-schedule", object{"accountIds": []string{"traditional"}, "ownerBirthDate": "1953-01-02", "firstCalendarYear": 2026, "years": 1})
	run("compare-rmd-schedule", object{"scenarioId": "rmd-qcd-saved", "accountIds": []string{"traditional"}, "firstCalendarYear": 2026, "years": 1, "includeSavedQcds": true})
	charitableComplete := run("compare-charitable-giving", examples["compare-charitable-giving"]).(object)
	if charitableComplete["status"] != "complete" {
		t.Fatalf("expected complete compare-charitable-giving sample, got %v", charitableComplete["status"])
	}
	charitableUnsupported := run("compare-charitable-giving", object{
		"firstCalendarYear":     2026,
		"years":                 2,
		"filingStatus":          "single",
		"annualGiving":          object{"currency": "USD", "amount": "10000.00"},
		"ordinaryIncome":        object{"currency": "USD", "amount": "150000.00"},
		"requiredTaxTreatments": []string{"state_tax"},
	}).(object)
	if charitableUnsupported["status"] != "unsupported" {
		t.Fatalf("expected unsupported compare-charitable-giving result, got %v", charitableUnsupported["status"])
	}
	pensionComplete := run("compare-pension-elections", examples["compare-pension-elections"]).(object)
	if pensionComplete["status"] != "complete" {
		t.Fatalf("expected complete compare-pension-elections sample, got %v", pensionComplete["status"])
	}
	pensionUnsupported := run("compare-pension-elections", object{
		"commencementYear": 2026,
		"primary":          object{"birthDate": "1961-01-15", "deathAge": 85},
		"options": []object{
			{"id": "single_life", "monthlyBenefit": object{"currency": "USD", "amount": "2400.00"}},
		},
		"specialCircumstances": []string{"pop_up_provision"},
	}).(object)
	if pensionUnsupported["status"] != "unsupported" {
		t.Fatalf("expected unsupported compare-pension-elections result, got %v", pensionUnsupported["status"])
	}
	run("compare-inherited-ira", object{"accountId": "traditional", "ownerBirthDate": "1950-06-15", "ownerDeathDate": "2025-07-01", "beneficiaryBirthDate": "1971-06-15", "beneficiaryClass": "surviving_spouse"})
	debtIncomplete := run("compare-debt-payoff", object{
		"asOf":                "2026-01-31",
		"extraMonthlyPayment": object{"currency": "USD", "amount": "1.00"},
		"inlineLoans":         []object{{"id": "solo", "balance": object{"currency": "USD", "amount": "100.00"}, "apr": 0.12, "minPayment": object{"currency": "USD", "amount": "1.00"}}},
	}).(object)
	run("compare-debt-payoff", object{
		"asOf":                "2026-01-31",
		"extraMonthlyPayment": object{"currency": "USD", "amount": "0.00"},
		"inlineLoans":         []object{{"id": "over", "balance": object{"currency": "USD", "amount": "1200.01"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "1.00"}}},
	})
	// Schema rejects impossible combinations on both incomplete and paid_off payloads.
	badIncomplete := decode(mustCommand(t, cfg, "", `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"1.00"},"inlineLoans":[{"id":"solo","balance":{"currency":"USD","amount":"100.00"},"apr":0.12,"minPayment":{"currency":"USD","amount":"1.00"}}]}`, "ops", "compare-debt-payoff")).(object)
	badIncomplete["baseline"].(object)["totalInterestPaid"] = object{"currency": "USD", "amount": "0.00"}
	if err := contracts["compare-debt-payoff"].result.Validate(badIncomplete); err == nil {
		t.Fatal("schema accepted insufficient_payment with non-null totalInterestPaid")
	}
	debtIncomplete["avalanche"].(object)["totalInterestPaid"] = nil
	if err := contracts["compare-debt-payoff"].result.Validate(debtIncomplete); err == nil {
		t.Fatal("schema accepted paid_off with null totalInterestPaid")
	}
	if err := contracts["compare-debt-payoff"].request.Validate(object{"asOf": "2026-01-31", "extraMonthlyPayment": object{"currency": "USD", "amount": "0.00"}}); err == nil {
		t.Fatal("schema accepted compare-debt-payoff request without savedLoans or inlineLoans")
	}
	if _, ok := debtIncomplete["custom"]; ok {
		t.Fatal("compare-debt-payoff without customOrder must omit custom field")
	}
	if err := contracts["compare-debt-payoff"].request.Validate(object{
		"asOf":                "2026-01-31",
		"extraMonthlyPayment": object{"currency": "USD", "amount": "0.00"},
		"customOrder":         []string{},
		"inlineLoans":         []object{{"id": "a", "balance": object{"currency": "USD", "amount": "100.00"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "10.00"}}},
	}); err == nil {
		t.Fatal("schema accepted empty customOrder")
	}
	if err := contracts["compare-debt-payoff"].request.Validate(object{
		"asOf":                "2026-01-31",
		"extraMonthlyPayment": object{"currency": "USD", "amount": "0.00"},
		"lumpSumPayments":     []object{{"month": "2026-04", "amount": object{"currency": "USD", "amount": "0.00"}}},
		"inlineLoans":         []object{{"id": "a", "balance": object{"currency": "USD", "amount": "100.00"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "10.00"}}},
	}); err == nil {
		t.Fatal("schema accepted zero lumpSumPayments amount")
	}
	if err := contracts["compare-debt-payoff"].request.Validate(object{
		"asOf":                "2026-01-31",
		"extraMonthlyPayment": object{"currency": "USD", "amount": "0.00"},
		"inlineLoans":         []object{{"id": "a", "balance": object{"currency": "USD", "amount": "100.00"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "10.00"}, "promo": object{"promoEndMonth": "2026-04"}}},
	}); err == nil {
		t.Fatal("schema accepted promo without postPromoApr")
	}
	debtCustom["custom"].(object)["totalInterestPaid"] = nil
	if err := contracts["compare-debt-payoff"].result.Validate(debtCustom); err == nil {
		t.Fatal("schema accepted paid_off custom strategy with null totalInterestPaid")
	}
	run("bank-transfers", object{})
	run("list-bank-transfers", object{})
	reconcile := object{"destination": "checking", "date": "2024-01-31", "opening": object{"date": "2024-01-01", "amount": object{"currency": "USD", "amount": "1000.00"}}}
	balance := run("preview-bank-reconciliation", reconcile).(object)["calculated"].(object)["value"]
	run("export-bank-journal", object{"destination": "checking", "opening": reconcile["opening"], "through": "2024-01-31", "bankClose": balance})
	run("finish-bank-reconciliation", reconcile)
	run("bank-reconciliations", examples["bank-reconciliations"])
	run("list-bank-reconciliations", examples["list-bank-reconciliations"])
	run("bank-correction-history", examples["bank-correction-history"])
	run("budget-calendar", object{"month": "2024-02", "reserveFloor": usd})
	run("set-opening-cash", object{"date": "2024-02-01", "amount": usd})
	run("move-category-funds", object{"id": "reserve-car", "date": "2024-02-01", "to": "repairs", "amount": object{"currency": "USD", "amount": "1.00"}})
	run("quote-envelope-priorities", object{"date": "2024-02-01", "targets": []object{{"category": "repairs", "target": usd, "dueDate": "2024-05-01"}}})
	run("quote-envelope-target", examples["quote-envelope-target"])
	run("save-category-spending-target", examples["save-category-spending-target"])
	run("category-spending-plan", object{"month": "2024-02", "category": "repairs"})
	run("category-envelopes", object{"date": "2024-02-01"})
	pay := run("save-entry", examples["save-entry"])
	run("budget-records", empty)
	run("budget-month", object{"month": "2024-02"})
	bvBill := run("save-entry", object{"entry": object{"id": "bv-net", "name": "Fiber Net", "kind": "expense", "frequency": "monthly", "startDate": "2024-02-05", "amount": object{"currency": "USD", "amount": "50.00"}}}).(object)
	bvMiss := run("save-entry", object{"entry": object{"id": "bv-gym", "name": "Local Gym", "kind": "expense", "frequency": "once", "startDate": "2024-02-10", "amount": object{"currency": "USD", "amount": "25.00"}}}).(object)
	bvPost := run("save-manual-posting", object{"id": "bv-net-pay", "destination": "checking", "date": "2024-02-05", "payee": "Fiber Net Autopay", "amount": object{"currency": "USD", "amount": "-55.00"}}).(object)
	bvPost2 := run("save-manual-posting", object{"id": "bv-net-pay-mar", "destination": "checking", "date": "2024-03-05", "payee": "Fiber Net Autopay", "amount": object{"currency": "USD", "amount": "-60.00"}}).(object)
	bvSub1 := run("save-manual-posting", object{"id": "bv-sub-feb", "destination": "checking", "date": "2024-02-12", "payee": "StreamFlix #1001", "amount": object{"currency": "USD", "amount": "-14.99"}}).(object)
	bvSub2 := run("save-manual-posting", object{"id": "bv-sub-mar", "destination": "checking", "date": "2024-03-12", "payee": "StreamFlix #2002", "amount": object{"currency": "USD", "amount": "-14.99"}}).(object)
	bvReport := run("bill-variance", object{"month": "2024-02", "asOf": "2024-02-15", "dateWindowDays": 5}).(object)
	if len(bvReport["items"].([]any)) < 2 {
		t.Fatalf("expected non-empty bill-variance items, got %v", bvReport)
	}
	bvMulti := run("bill-variance", object{"month": "2024-02", "throughMonth": "2024-03", "dateWindowDays": 5}).(object)
	if len(bvMulti["unmatchedRecurring"].([]any)) != 1 || len(bvMulti["priceDrift"].([]any)) != 1 {
		t.Fatalf("expected non-empty unmatchedRecurring and priceDrift, got %v", bvMulti)
	}
	run("void-manual-posting", object{"id": "bv-net-pay", "destination": "checking", "revision": bvPost["revision"]})
	run("void-manual-posting", object{"id": "bv-net-pay-mar", "destination": "checking", "revision": bvPost2["revision"]})
	run("void-manual-posting", object{"id": "bv-sub-feb", "destination": "checking", "revision": bvSub1["revision"]})
	run("void-manual-posting", object{"id": "bv-sub-mar", "destination": "checking", "revision": bvSub2["revision"]})
	run("delete-entry", object{"id": "bv-net", "revision": bvBill["revision"]})
	run("delete-entry", object{"id": "bv-gym", "revision": bvMiss["revision"]})
	btDefault := run("backtest", examples["backtest"]).(object)
	if _, hasWindows := btDefault["windows"]; hasWindows {
		t.Fatalf("expected windows omitted when includeWindows is false, got %v", btDefault)
	}
	if _, hasSWR := btDefault["maximumSafeAnnualSpending"]; hasSWR {
		t.Fatalf("expected maximumSafeAnnualSpending omitted when includeMaxSafeSpending is false, got %v", btDefault)
	}
	btFull := run("backtest", object{
		"retirementBalance":        object{"currency": "USD", "amount": "1200.00"},
		"annualSpending":           object{"currency": "USD", "amount": "1200.00"},
		"currentAge":               65,
		"lifeExpectancy":           66,
		"includeMaxSafeSpending":   true,
		"safeSpendingFundingShare": 1.0,
		"includeWindows":           true,
		"history": object{
			"source":        "Synthetic flat year",
			"firstMonth":    "2000-01",
			"equityReturns": []float64{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		},
	}).(object)
	if btFull["maximumSafeAnnualSpending"].(object)["amount"] != "1200.00" || len(btFull["windows"].([]any)) != 1 {
		t.Fatalf("unexpected full backtest contract result: %v", btFull)
	}
	btSchedule := run("backtest", object{
		"retirementBalance": object{"currency": "USD", "amount": "200.00"},
		"withdrawals": []object{
			{"currency": "USD", "amount": "100.00"},
			{"currency": "USD", "amount": "100.00"},
		},
		"includeWindows": true,
		"history": object{
			"source":        "Synthetic crash",
			"firstMonth":    "2000-01",
			"equityReturns": []float64{0, 0, -0.5},
		},
	}).(object)
	if btSchedule["requestedMonths"].(float64) != 2 || btSchedule["successfulScenarios"].(float64) != 1 || len(btSchedule["windows"].([]any)) != 2 {
		t.Fatalf("unexpected schedule backtest contract result: %v", btSchedule)
	}
	run("calculate", examples["calculate"])
	id := object{"scenario": "base"}
	initial := run("create-scenario", object{"scenario": "base", "plan": plan}).(object)
	inventoryExample := decode(mustCommand(t, cfg, db, "", "invest", "accounts", "example")).(object)
	former := run("save-investment-account", inventoryExample).(object)
	run("list-investment-accounts", examples["list-investment-accounts"])
	nativeInput, err := os.ReadFile("../examples/native-currency-statement.json")
	if err != nil {
		t.Fatal(err)
	}
	foreign := run("save-investment-account", decode(nativeInput)).(object)
	if foreign["account"].(object)["balance"].(object)["value"].(object)["amount"] != "110.00" || foreign["nativeStatement"].(object)["amount"] != "100.00" {
		t.Fatalf("foreign statement evidence: %v", foreign)
	}
	inventoryAsOf := run("list-investment-accounts", object{"owner": "Robin", "asOf": "2026-01-31"}).(object)
	if inventoryAsOf["knownBalanceTotal"].(object)["amount"] != "110.00" {
		t.Fatal(inventoryAsOf)
	}
	run("get-investment-account", object{"account": "Former employer plan"})
	brokerage := object{"id": "synthetic-joint", "name": "Joint", "kind": "brokerage", "owners": []string{"Finch", "River"}, "institution": "Cinder", "asOf": "2026-01-31", "balance": object{"status": "known", "value": usd}}
	run("save-investment-account", object{"account": brokerage})
	run("investable-surplus", object{"date": "2024-02-01", "throughDate": "2024-02-15", "accountId": "synthetic-joint", "reserveFloor": usd, "shareBps": 5000})
	// Source balances are end-of-day amounts. Use the saved calendar's actual
	// first close to keep this contract fixture independent of other operations.
	firstDay := run("budget-calendar", object{"month": "2024-02", "reserveFloor": usd}).(object)["days"].([]any)[0].(object)
	firstClose := firstDay["closing"].(object)["value"]
	query := object{
		"date": "2024-02-01", "throughDate": "2024-02-01", "accountId": "synthetic-joint",
		"reserveFloor": usd, "shareBps": 5000, "fundingSource": object{
			"accountId": "operating", "targetTransfer": usd, "accounts": []object{{
				"id": "operating", "openingCash": object{"date": "2024-02-01", "amount": firstClose},
				"reserveFloor": usd, "entries": []object{},
			}},
		},
	}
	sourceQuote := run("investable-surplus", query).(object)["fundingSource"].(object)
	if sourceQuote["accountId"] != "operating" || sourceQuote["target"].(object)["amount"].(object)["amount"] != "100.01" {
		t.Fatalf("missing funding source contract: %+v", sourceQuote)
	}
	sweepReview := run("month-end-sweep-review", object{
		"month": "2024-02", "throughDate": "2024-03-15", "accountId": "synthetic-joint",
		"reserveFloor": usd, "shareBps": 5000,
	}).(object)
	if sweepReview["quoteDate"] != "2024-02-29" || sweepReview["quoteDateReason"] != "month_end" || sweepReview["readiness"] != "ready" {
		t.Fatalf("unexpected month-end-sweep-review contract: %+v", sweepReview)
	}
	run("month-end-sweep-review", object{
		"month": "2024-02", "throughDate": "2024-03-15",
		"reserveFloor": usd, "shareBps": 5000,
	})
	run("rebalance-with-accounts", object{"accountIds": []string{"synthetic-joint"}, "targets": []object{{"assetClass": "bonds", "targetPct": 1}}, "filingStatus": "single", "ordinaryTaxableIncome": usd})

	tradeAccount := object{"id": "trade-broker", "name": "Broker", "kind": "brokerage", "owners": []string{"Finch"}, "institution": "Broker", "asOf": "2026-01-31", "balance": object{"status": "known", "value": usd}, "holdings": []object{{"name": "Cash", "assetClass": "cash", "value": usd}}}
	run("save-investment-account", object{"account": tradeAccount})
	run("post-brokerage-trade", object{"account": "trade-broker", "revision": "1", "trade": object{"id": "first-buy", "date": "2026-02-02", "side": "buy", "symbol": "DEMO", "shares": 1, "price": usd, "commission": object{"currency": "USD", "amount": "0.00"}}})
	payment := object{"id": "cash-payout", "date": "2026-02-03", "symbol": "DEMO", "amount": usd}
	dividend := object{"account": "trade-broker", "revision": "2", "dividend": payment}
	run("post-brokerage-dividend", dividend)
	run("post-brokerage-split", object{"account": "trade-broker", "revision": "3", "split": object{"id": "split", "date": "2026-02-05", "symbol": "DEMO", "newShares": 1, "oldShares": 2}})
	run("post-brokerage-interest", examples["post-brokerage-interest"])
	for _, invalidAmount := range []string{"0.00", "-1.00"} {
		q := object{"account": "trade-broker", "revision": "5", "interest": object{"id": "invalid", "date": "2026-02-06", "amount": object{"currency": "USD", "amount": invalidAmount}}}
		if err := contracts["post-brokerage-interest"].request.Validate(q); err == nil {
			t.Fatal("schema accepted nonpositive interest", invalidAmount)
		}
	}
	reinvestment := object{"shares": 0.25, "price": usd}
	payment["reinvestment"] = reinvestment
	if err := contracts["post-brokerage-dividend"].request.Validate(dividend); err != nil {
		t.Fatal(err)
	}
	reinvestment["shares"] = 0.2500001
	if err := contracts["post-brokerage-dividend"].request.Validate(dividend); err == nil {
		t.Fatal("schema accepted sub-millionth shares")
	}
	delete(payment, "reinvestment")
	payment["taxCharacter"] = "return_of_capital"
	if err := contracts["post-brokerage-dividend"].request.Validate(dividend); err == nil {
		t.Fatal("dividend schema accepted return of capital")
	}

	stmtCash := object{"currency": "USD", "amount": "10000.00"}
	stmtAccount := object{"id": "stmt-broker", "name": "Statement Broker", "kind": "brokerage", "owners": []string{"Finch"}, "institution": "Broker", "asOf": "2026-01-01", "balance": object{"status": "known", "value": stmtCash}, "holdings": []object{{"name": "Cash", "assetClass": "cash", "value": stmtCash}}}
	run("save-investment-account", object{"account": stmtAccount})
	// OFX 2.20 XML preview example with securityAliases and INVPOSLIST validates Draft 2020-12 request/result schemas.
	ofxPrevRes := run("preview-brokerage-statement", examples["preview-brokerage-statement"]).(object)
	if ofxPrevRes["ready"] != true {
		t.Fatalf("expected OFX preview ready=true, got %+v", ofxPrevRes)
	}
	if _, hasPreset := ofxPrevRes["csvPreset"]; hasPreset {
		t.Fatalf("expected csvPreset omitted for OFX statement, got %+v", ofxPrevRes)
	}
	if recon, ok := ofxPrevRes["positionReconciliation"].([]any); !ok || len(recon) != 2 {
		t.Fatalf("expected 2 positionReconciliation entries for OFX preview, got %+v", ofxPrevRes["positionReconciliation"])
	}
	// OFX 1.02 SGML preview also validates Draft 2020-12 schemas.
	ofx102PrevRes := run("preview-brokerage-statement", object{
		"account":   "stmt-broker",
		"revision":  "1",
		"statement": "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\n\n<OFX><INVSTMTMSGSRSV1><INVSTMTTRNRS><INVSTMTRS><CURDEF>USD<INVACCTFROM><BROKERID>b<ACCTID>a</INVACCTFROM><INVTRANLIST><INCOME><INVTRAN><FITID>ofx-sgml-div<DTTRADE>20260201</INVTRAN><SECID><UNIQUEID>922908769<UNIQUEIDTYPE>CUSIP</SECID><INCOMETYPE>DIV<TOTAL>42.15</INCOME></INVTRANLIST><INVPOSLIST><POSSTOCK><INVPOS><SECID><UNIQUEID>922908769<UNIQUEIDTYPE>CUSIP</SECID><POSTYPE>LONG<UNITS>5<MKTVAL>1250.00<DTPRICEASOF>20260228</INVPOS></POSSTOCK></INVPOSLIST></INVSTMTRS></INVSTMTTRNRS></INVSTMTMSGSRSV1><SECLISTMSGSRSV1><SECLIST><STOCKINFO><SECINFO><SECID><UNIQUEID>922908769<UNIQUEIDTYPE>CUSIP</SECID><TICKER>VTI</SECINFO></STOCKINFO></SECLIST></SECLISTMSGSRSV1></OFX>\n",
	}).(object)
	if ofx102PrevRes["ready"] != true {
		t.Fatalf("expected OFX 1.02 SGML preview ready=true, got %+v", ofx102PrevRes)
	}
	// Preset auto-detection previews (Fidelity, Vanguard multi-section, Schwab) validate Draft 2020-12 schemas.
	presetPrevRes := run("preview-brokerage-statement", object{
		"account":   "stmt-broker",
		"revision":  "1",
		"csvPreset": "auto",
		"statement": "Brokerage Account History\n\nRun Date,Action,Symbol,Description,Type,Quantity,Price ($),Commission ($),Fees ($),Accrued Interest ($),Amount ($)\n02/28/2026,INTEREST EARNED,,CORE CASH SWEEP,Cash,,,,,$0.00,$10.07\n02/01/2026,DIVIDEND RECEIVED VANGUARD TOTAL STOCK MKT ETF (VTI) (Cash),VTI,VANGUARD TOTAL STOCK MKT ETF,Cash,,,,,,$42.15\n01/10/2026,YOU BOUGHT VANGUARD TOTAL STOCK MKT ETF (VTI) (Cash),VTI,VANGUARD TOTAL STOCK MKT ETF,Cash,5.5,$240.10,$1.00,$0.07,,\"-$1,321.62\"\n\n\"Date downloaded 03/15/2026\"\n",
	}).(object)
	if presetPrevRes["csvPreset"] != "fidelity" || presetPrevRes["ready"] != false {
		t.Fatalf("expected fidelity auto preview result, got %+v", presetPrevRes)
	}
	// Vanguard multi-section and Schwab auto-detection previews validate Draft 2020-12 schemas.
	vanPrevRes := run("preview-brokerage-statement", object{
		"account":   "stmt-broker",
		"revision":  "1",
		"csvPreset": "auto",
		"statement": "Account Number,Investment Name,Symbol,Shares,Share Price,Total Value\n12345678,VANGUARD TOTAL STOCK MARKET ETF,VTI,10,$250.00,\"$2,500.00\"\n\nAccount Number,Trade Date,Transaction Type,Symbol,Shares,Share Price,Transaction Description,Commission Fees,Investment Name,Net Amount\n12345678,2026-01-15,Sweep in,VMFXX,100,$1.00,Sweep,$0.00,VANGUARD FEDERAL MONEY MARKET FUND,-$100.00\n",
	}).(object)
	if vanPrevRes["csvPreset"] != "vanguard" || vanPrevRes["ready"] != false {
		t.Fatalf("expected vanguard auto preview result, got %+v", vanPrevRes)
	}
	schPrevRes := run("preview-brokerage-statement", object{
		"account":   "stmt-broker",
		"revision":  "1",
		"csvPreset": "auto",
		"statement": "\"Transactions for account ...123\"\n\"Date\",\"Action\",\"Symbol\",\"Description\",\"Quantity\",\"Price\",\"Fees & Comm\",\"Amount\"\n\"01/10/2026\",\"Buy\",\"VTI\",\"VTI\",\"5.5\",\"$240.10\",\"$1.07\",\"($1,321.62)\"\n\"Transactions Total\",\"\",\"\",\"\",\"\",\"\",\"\",\"-$1,321.62\"\n",
	}).(object)
	if schPrevRes["csvPreset"] != "schwab" || schPrevRes["ready"] != false {
		t.Fatalf("expected schwab auto preview result, got %+v", schPrevRes)
	}
	stmtImportExample := decode(examples["import-brokerage-statement"].(json.RawMessage)).(object)
	// Default spec_id without lotSelections emits needs-lot-selection and ready=false.
	stmtPreviewNoSel := object{
		"account":    "stmt-broker",
		"revision":   "1",
		"csvMapping": stmtImportExample["csvMapping"],
		"statement":  stmtImportExample["statement"],
	}
	noSelRes := run("preview-brokerage-statement", stmtPreviewNoSel).(object)
	if noSelRes["ready"] != false {
		t.Fatalf("expected ready=false when spec_id lotSelections omitted, got %+v", noSelRes)
	}
	if _, hasPreset := noSelRes["csvPreset"]; hasPreset {
		t.Fatalf("expected csvPreset omitted for manual csvMapping, got %+v", noSelRes)
	}
	impRes := run("import-brokerage-statement", examples["import-brokerage-statement"]).(object)
	if impRes["ready"] != true || impRes["appliedCount"] != float64(6) || impRes["duplicateCount"] != float64(0) {
		t.Fatalf("unexpected brokerage statement import result: %+v", impRes)
	}
	// Re-importing produces 0 applied and 6 duplicates.
	reimp := object{
		"account":         "stmt-broker",
		"revision":        impRes["revision"],
		"csvMapping":      stmtImportExample["csvMapping"],
		"lotReliefPolicy": "spec_id",
		"lotSelections":   stmtImportExample["lotSelections"],
		"statement":       stmtImportExample["statement"],
	}
	reimpRes := run("import-brokerage-statement", reimp).(object)
	if reimpRes["ready"] != true || reimpRes["appliedCount"] != float64(0) || reimpRes["duplicateCount"] != float64(6) {
		t.Fatalf("unexpected brokerage statement re-import result: %+v", reimpRes)
	}
	if err := contracts["preview-brokerage-statement"].request.Validate(object{
		"account": "stmt-broker", "revision": "1", "csvPreset": "robinhood", "statement": "Date,Action\n",
	}); err == nil {
		t.Fatal("preview-brokerage-statement schema accepted unsupported csvPreset")
	}
	if err := contracts["preview-brokerage-statement"].request.Validate(object{
		"account": "stmt-broker", "revision": "1", "lotReliefPolicy": "average_cost", "statement": "Date,Action\n",
	}); err == nil {
		t.Fatal("preview-brokerage-statement schema accepted unsupported lotReliefPolicy")
	}
	if err := contracts["preview-brokerage-statement"].request.Validate(object{
		"account": "stmt-broker", "revision": "1", "securityAliases": object{"921908109": ""}, "statement": "<OFX/>",
	}); err == nil {
		t.Fatal("preview-brokerage-statement schema accepted empty securityAliases value")
	}
	if err := contracts["preview-brokerage-statement"].request.Validate(object{
		"account": "stmt-broker", "revision": 0, "statement": "Date,Action\n",
	}); err == nil {
		t.Fatal("preview-brokerage-statement schema accepted revision 0")
	}

	run("investment-valuations", object{"account": "synthetic-joint"})
	run("list-investment-valuations", object{"account": "synthetic-joint"})
	run("save-investment-flow", object{"id": "actual-in", "date": "2026-02-01", "toAccount": "synthetic-joint", "amount": usd})
	run("portfolio-performance", object{"accountIds": []string{"synthetic-joint"}, "from": "2026-01-31", "through": "2026-02-28"})
	run("currency-security-report", object{"accountIds": []string{"synthetic-joint"}, "from": "2026-01-31", "through": "2026-02-28", "completeRecords": true, "currency": "GBP"})
	run("security-report", object{"accountIds": []string{"synthetic-joint"}, "from": "2026-01-31", "through": "2026-02-28", "completeRecords": true})
	attribution := object{"accountIds": []any{"synthetic-joint"}, "from": "2026-01-31", "through": "2026-02-28", "securityAttribution": "complete-records"}
	run("portfolio-performance", attribution)
	attribution["securityAttribution"] = "estimate"
	if err := contracts["portfolio-performance"].request.Validate(attribution); err == nil {
		t.Fatal("schema accepted an unsupported security attribution mode")
	}
	run("portfolio-performance", object{"accountIds": []string{"synthetic-joint"}, "from": "2026-01-31", "through": "2026-02-28",
		"benchmark": object{"name": "Index", "source": "Household data", "currency": "USD", "basis": "total_return", "observations": []any{object{"date": "2026-01-31", "level": 100.0}, object{"date": "2026-02-28", "level": 103.32}}}})

	selected := object{"scenario": "base", "accountIds": []string{"synthetic-joint"}, "expectedRevisions": object{"synthetic-joint": "1"}, "months": 2}
	run("forecast-with-accounts", selected)
	run("replay-forecast", run("saved-forecast-receipt", selected))
	run("get-scenario", id)
	run("extract-scenario", id)
	run("list-scenarios", empty)
	link := run("use-budget-cash", object{"scenario": "base", "action": "link", "month": "2024-02", "revision": initial["revision"]}).(object)
	stateRes := run("household-state", object{}).(object)
	for _, key := range []string{"digest", "budget", "budgetCursor", "bank", "envelopes", "loans", "scenarios", "scenarioRevisions", "accounts", "accountRevisions", "quotes", "currency", "reportingCurrency", "reference", "reviews"} {
		if _, ok := stateRes[key]; !ok {
			t.Fatalf("household-state missing expected key %q in %+v", key, stateRes)
		}
	}
	if _, ok := stateRes["latestQuoteAsOf"]; ok {
		t.Fatalf("household-state unexpectedly set latestQuoteAsOf before any quotes were saved: %+v", stateRes["latestQuoteAsOf"])
	}
	initialChanges := run("household-changes", object{}).(object)
	if initialChanges["fullResyncRequired"] != true {
		t.Fatalf("expected fullResyncRequired=true when since is omitted, got %+v", initialChanges)
	}
	noChanges := run("household-changes", object{"since": stateRes}).(object)
	if noChanges["fullResyncRequired"] != false {
		t.Fatalf("expected fullResyncRequired=false on repeat state, got %+v", noChanges)
	}
	if err := contracts["household-changes"].request.Validate(object{"unknownField": true}); err == nil {
		t.Fatal("household-changes schema accepted unknownField")
	}
	verifyRes := run("verify-household", object{}).(object)
	if verifyRes["valid"] != true {
		t.Fatalf("expected verify-household valid=true, got %+v", verifyRes)
	}
	if issues, ok := verifyRes["issues"].([]any); !ok || len(issues) != 0 {
		t.Fatalf("expected empty issues array from verify-household, got %+v", verifyRes["issues"])
	}
	if records, ok := verifyRes["records"].(object); !ok || records["scenario"] == nil {
		t.Fatalf("expected records map from verify-household, got %+v", verifyRes["records"])
	}
	if err := contracts["verify-household"].request.Validate(object{"unknownField": true}); err == nil {
		t.Fatal("verify-household schema accepted unknownField")
	}
	invalidVerify := object{
		"valid":         false,
		"schemaVersion": 12,
		"records":       object{"scenario": 1},
		"issues":        []any{object{"code": "bogus_code", "collection": "scenario", "key": []any{"x"}, "message": "bad"}},
	}
	if err := contracts["verify-household"].result.Validate(invalidVerify); err == nil {
		t.Fatal("verify-household result schema accepted unknown issue code")
	}
	briefRes := run("household-opportunity-brief", examples["household-opportunity-brief"]).(object)
	if sections, ok := briefRes["sections"].([]any); !ok || len(sections) != 11 {
		t.Fatalf("expected 11 opportunity brief sections, got %+v", briefRes)
	}
	run("household-opportunity-brief", object{
		"asOf": "2026-06-15",
		"socialSecurity": object{
			"spouses": []any{
				object{"birthDate": "1964-06-15", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2054-06"},
				object{"birthDate": "1964-06-15", "monthlyPia": object{"currency": "USD", "amount": "1500.00"}, "deathMonth": "2054-06"},
			},
			"claimPairs":             []any{object{"aAgeMonths": 744, "bAgeMonths": 744}, object{"aAgeMonths": 840, "bAgeMonths": 804}},
			"annualRealDiscountRate": 0.02,
		},
		"education529": object{
			"openingBalance":         object{"currency": "USD", "amount": "10000.00"},
			"openingBasis":           object{"currency": "USD", "amount": "4000.00"},
			"years":                  []any{},
			"ordinaryFederalRateBps": 2200,
			"rollover": object{
				"accountOpenedOn":                  "2008-01-15",
				"sameBeneficiarySinceOpening":      true,
				"beneficiaryAgeAtYearEnd":          24,
				"seasonedBalance":                  object{"currency": "USD", "amount": "10000.00"},
				"beneficiaryCompensation":          object{"currency": "USD", "amount": "20000.00"},
				"traditionalContributionsThisYear": object{"currency": "USD", "amount": "0.00"},
				"rothContributionsThisYear":        object{"currency": "USD", "amount": "0.00"},
				"priorRolloversThisYear":           object{"currency": "USD", "amount": "0.00"},
				"priorLifetimeRollovers":           object{"currency": "USD", "amount": "0.00"},
			},
		},
		"hsaStrategy": object{
			"startYear":                      2026,
			"ownerAge":                       45,
			"horizonYears":                   10,
			"state":                          "TX",
			"coverage":                       "self_only",
			"openingHsaBalance":              object{"currency": "USD", "amount": "10000.00"},
			"existingUnreimbursedReceipts":   object{"currency": "USD", "amount": "0.00"},
			"annualEmployerContribution":     object{"currency": "USD", "amount": "0.00"},
			"annualEmployeeContribution":     object{"currency": "USD", "amount": "0.00"},
			"annualQualifiedMedicalExpenses": object{"currency": "USD", "amount": "2000.00"},
			"annualMedicalExpenseGrowthRate": 0.0,
			"hsaAnnualReturn":                0.07,
			"alternativeAnnualReturn":        0.07,
			"alternativeAnnualYieldRate":     0.02,
			"alternativeYieldTaxKind":        "qualified_dividend",
			"currentOrdinaryMarginalRate":    0.24,
			"longTermCapitalGainsRate":       0.15,
			"terminalWithdrawalKind":         "qualified_medical",
		},
		"healthcareBridge": object{
			"coverageStartMonth": "2026-01",
			"medicareStartMonth": "2027-01",
			"state":              "CA",
			"householdSize":      1,
			"filingStatus":       "single",
			"ordinaryIncome":     object{"currency": "USD", "amount": "45000.00"},
			"marketplace": object{
				"monthlyEnrollmentPremium": object{"currency": "USD", "amount": "1221.30"},
				"monthlyBenchmarkPremium":  object{"currency": "USD", "amount": "1221.30"},
				"eligibility":              "eligible_federal_coverage",
			},
			"cobra": object{
				"monthlyPremium": object{"currency": "USD", "amount": "800.00"},
				"months":         12,
			},
			"cashFlow": object{
				"openingCash":         object{"currency": "USD", "amount": "5000.00"},
				"annualOtherSpending": object{"currency": "USD", "amount": "0.00"},
			},
		},
	})
	if err := contracts["household-opportunity-brief"].request.Validate(object{"asOf": "2026-06-15", "extra": true}); err == nil {
		t.Fatal("schema accepted unknown field in household-opportunity-brief request")
	}
	if err := contracts["household-opportunity-brief"].request.Validate(object{"asOf": "2026-06-15", "scenario": "   "}); err == nil {
		t.Fatal("schema accepted whitespace-only scenario in household-opportunity-brief request")
	}
	if err := contracts["household-opportunity-brief"].request.Validate(object{
		"asOf": "2026-06-15",
		"mortgageRefinance": object{
			"loanId":                 "home-mtg",
			"currentBalance":         object{"currency": "USD", "amount": "300000.00"},
			"currentAnnualRate":      0.07,
			"currentRemainingMonths": 336,
			"newAnnualRate":          0.055,
			"newTermMonths":          360,
			"closingCostMode":        "upfront_cash",
			"closingCosts":           object{"currency": "USD", "amount": "4000.00"},
			"horizonMonths":          60,
		},
	}); err == nil {
		t.Fatal("schema accepted both loanId and currentBalance in household-opportunity-brief mortgageRefinance")
	}
	run("household-opportunity-brief", object{
		"asOf":     "2026-06-15",
		"scenario": "base",
		"debtPayoff": object{
			"extraMonthlyPayment": object{"currency": "USD", "amount": "100.00"},
		},
		"mortgageRefinance": object{
			"newAnnualRate":   0.055,
			"newTermMonths":   360,
			"closingCostMode": "upfront_cash",
			"closingCosts":    object{"currency": "USD", "amount": "4000.00"},
			"newPMI":          object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
			"horizonMonths":   60,
		},
		"education529": object{
			"years": []any{},
		},
	})
	run("review", object{"scenario": "base", "asOf": "2024-02-29"})
	months := object{"scenario": "base", "months": 2}
	run("saved-forecast", months)
	run("saved-forecast-summary", months)
	run("saved-backtest", object{"scenario": "base", "months": 12})
	if err := contracts["saved-backtest"].request.Validate(object{"scenario": "base", "months": 12, "extra": true}); err == nil {
		t.Fatal("schema accepted unknown field in saved-backtest request")
	}
	run("saved-spending-paths", object{"scenario": "base", "months": 12, "seed": 42, "pathCount": 4})
	run("saved-spending-paths", object{"scenario": "base", "months": 12, "seed": 42, "pathCount": 4, "spendingPolicy": object{"kind": "percent_of_portfolio", "withdrawalRate": 0.04}})
	receipt := run("saved-forecast-receipt", months)
	run("replay-forecast", receipt)
	fork := run("fork-scenario", object{"source": "base", "target": "alt", "revision": link["revision"]}).(object)
	edit := run("edit-scenario", object{"scenario": "alt", "revision": fork["revision"], "path": "stocks.annualAppreciationRate", "value": 0.02}).(object)
	run("compare-scenarios", object{"baseline": "base", "alternative": "alt", "months": 2})
	run("archive-scenario", object{"scenario": "alt", "revision": edit["revision"]})
	receiver := object{"id": "receiving", "kind": "brokerage", "name": "New custodian", "institution": "Example", "owners": []string{"Finch"}, "asOf": "2026-02-06", "balance": object{"status": "known", "value": object{"currency": "USD", "amount": "0.00"}}}
	run("save-investment-account", object{"account": receiver})
	run("transfer-brokerage-lot", object{"id": "deliver", "date": "2026-02-06", "fromAccount": "trade-broker", "toAccount": "receiving", "fromRevision": "5", "toRevision": "1", "lotId": "first-buy", "shares": 0.25, "price": usd})
	run("delete-entry", object{"id": "pay", "revision": pay.(object)["revision"]})
	run("reconcile-month", object{"month": "2024-02", "actual": usd})
	reconciledSweep := run("month-end-sweep-review", object{
		"month": "2024-02", "throughDate": "2024-03-15", "accountId": "synthetic-joint",
		"reserveFloor": usd, "shareBps": 5000,
	}).(object)
	if reconciledSweep["quoteDate"] != "2024-03-01" || reconciledSweep["quoteDateReason"] != "next_open_month" || reconciledSweep["readiness"] != "ready" {
		t.Fatalf("unexpected reconciled month-end-sweep-review contract: %+v", reconciledSweep)
	}
	run("save-quotes", examples["save-quotes"])
	run("list-quotes", examples["list-quotes"])
	run("save-quotes", object{"items": []object{{"symbol": "DEMO", "price": object{"currency": "USD", "amount": "40.00"}, "asOf": "2026-02-06T21:00:00Z", "source": "synthetic"}}})
	stateWithQuotes := run("household-state", object{}).(object)
	if got, ok := stateWithQuotes["latestQuoteAsOf"].(string); !ok || got == "" {
		t.Fatalf("household-state missing latestQuoteAsOf after save-quotes: %+v", stateWithQuotes)
	}
	run("screen-tax-loss-harvesting", object{"asOf": "2026-02-06"})
	run("evaluate-tax-loss-harvesting", examples["evaluate-tax-loss-harvesting"])
	tempRule := run("save-merchant-rule", object{"id": "temp-rule", "payeeContains": "Temp", "category": "misc"}).(object)
	run("delete-merchant-rule", object{"id": "temp-rule", "revision": tempRule["revision"]})
	tempTarget := run("save-category-spending-target", object{"month": "2026-08", "category": "misc", "target": usd}).(object)
	run("delete-category-spending-target", object{"month": "2026-08", "category": "misc", "revision": tempTarget["revision"]})
	run("archive-investment-account", object{"id": "finch-former", "revision": former["revision"]})
	archived := run("get-investment-account", object{"account": "finch-former"}).(object)
	if archived["account"].(object)["archived"] != true {
		t.Fatal("archived account missing its marker", archived)
	}
	inventory := run("list-investment-accounts", object{"includeArchived": true}).(object)
	foundArchived := false
	for _, entry := range inventory["accounts"].([]any) {
		account := entry.(object)["account"].(object)
		if account["id"] == "finch-former" && account["archived"] == true {
			foundArchived = true
			break
		}
	}
	if !foundArchived {
		t.Fatal("archived account missing from inventory", inventory)
	}
	tempLoan := run("save-lender-loan", object{"id": "temp-loan", "date": "2026-01-01", "principal": usd}).(object)
	run("archive-lender-loan", object{"id": "temp-loan", "revision": tempLoan["revision"]})
	rsuGrant := run("save-equity-grant", examples["save-equity-grant"]).(object)
	run("save-equity-grant", object{
		"grant": object{
			"id":             "iso-acme-2024",
			"kind":           "iso",
			"symbol":         "ACME",
			"owner":          "Alex",
			"grantDate":      "2024-03-01",
			"totalShares":    4000,
			"strikePrice":    object{"currency": "USD", "amount": "10.00"},
			"expirationDate": "2034-03-01",
		},
	})
	run("save-equity-grant", object{
		"grant": object{
			"id":            "espp-acme-2024h1",
			"kind":          "espp",
			"symbol":        "ACME",
			"owner":         "Alex",
			"grantDate":     "2024-05-01",
			"totalShares":   117.647059,
			"purchaseDate":  "2024-11-01",
			"offeringFmv":   object{"currency": "USD", "amount": "100.00"},
			"purchaseFmv":   object{"currency": "USD", "amount": "120.00"},
			"purchasePrice": object{"currency": "USD", "amount": "85.00"},
			"discountBps":   1500,
			"lookback":      true,
		},
	})
	run("get-equity-grant", object{"id": "rsu-acme-2025"})
	run("list-equity-grants", object{"kind": "rsu"})
	run("project-equity-comp", examples["project-equity-comp"])
	run("project-equity-comp", object{
		"grantId": "rsu-acme-2025",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
			"priorSupplementalWages":        object{"currency": "USD", "amount": "0.00"},
		},
		"event": object{
			"kind":       "rsu_vest",
			"trancheIds": []string{"t1"},
			"vestFmv":    object{"currency": "USD", "amount": "210.03"},
		},
	})
	run("project-equity-comp", object{
		"grantId": "iso-acme-2024",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "250000.00"},
		},
		"event": object{
			"kind":         "iso_exercise_hold",
			"shares":       4000,
			"exerciseDate": "2026-04-01",
			"exerciseFmv":  object{"currency": "USD", "amount": "85.00"},
		},
	})
	run("project-equity-comp", object{
		"grantId": "iso-acme-2024",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "150000.00"},
			"baselineMagi":                  object{"currency": "USD", "amount": "166100.00"},
		},
		"event": object{
			"kind":         "iso_qualifying_sale",
			"shares":       1000,
			"exerciseDate": "2025-03-01",
			"saleDate":     "2026-03-02",
			"saleFmv":      object{"currency": "USD", "amount": "100.00"},
		},
	})
	run("project-equity-comp", object{
		"grantId": "espp-acme-2024h1",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
			"baselineMagi":                  object{"currency": "USD", "amount": "196100.00"},
		},
		"event": object{
			"kind":     "espp_sale",
			"saleDate": "2026-05-02",
			"saleFmv":  object{"currency": "USD", "amount": "140.00"},
		},
	})
	// Fail-closed unsupported and insufficient_input responses validate against result schema.
	run("project-equity-comp", object{
		"grantId": "rsu-acme-2025",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
		},
		"event": object{
			"kind":       "rsu_vest",
			"trancheIds": []string{"t1"},
			"vestFmv":    object{"currency": "USD", "amount": "210.03"},
		},
		"requiredTaxTreatments": []string{"state_tax"},
	})
	run("project-equity-comp", object{
		"grantId": "espp-acme-2024h1",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
		},
		"event": object{
			"kind":     "espp_sale",
			"saleDate": "2026-05-02",
			"saleFmv":  object{"currency": "USD", "amount": "140.00"},
		},
	})
	if err := contracts["project-equity-comp"].request.Validate(object{
		"grantId": "rsu-acme-2025",
		"grant":   rsuGrant["grant"],
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
		},
		"event": object{
			"kind":       "rsu_vest",
			"trancheIds": []string{"t1"},
			"vestFmv":    object{"currency": "USD", "amount": "210.03"},
		},
	}); err == nil {
		t.Fatal("schema accepted both grantId and grant on project-equity-comp request")
	}
	if err := contracts["project-equity-comp"].request.Validate(object{
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
		},
		"event": object{
			"kind":       "rsu_vest",
			"trancheIds": []string{"t1"},
			"vestFmv":    object{"currency": "USD", "amount": "210.03"},
		},
	}); err == nil {
		t.Fatal("schema accepted project-equity-comp request without grantId or grant")
	}
	if err := contracts["project-equity-comp"].request.Validate(object{
		"grantId": "rsu-acme-2025",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
		},
		"event": object{
			"kind":       "rsu_vest",
			"trancheIds": []string{"t1"},
			"shares":     250,
			"vestFmv":    object{"currency": "USD", "amount": "210.03"},
		},
	}); err == nil {
		t.Fatal("schema accepted both trancheIds and shares on rsu_vest event")
	}
	archivedGrant := run("archive-equity-grant", object{"id": "rsu-acme-2025", "revision": rsuGrant["revision"]}).(object)
	if archivedGrant["grant"].(object)["archived"] != true {
		t.Fatal("archived equity grant missing archived marker", archivedGrant)
	}
	activeGrants := run("list-equity-grants", object{}).([]any)
	for _, entry := range activeGrants {
		if entry.(object)["grant"].(object)["id"] == "rsu-acme-2025" {
			t.Fatal("archived equity grant should be hidden by default", activeGrants)
		}
	}
	allGrants := run("list-equity-grants", object{"includeArchived": true}).([]any)
	foundArchivedGrant := false
	for _, entry := range allGrants {
		grant := entry.(object)["grant"].(object)
		if grant["id"] == "rsu-acme-2025" && grant["archived"] == true {
			foundArchivedGrant = true
			break
		}
	}
	if !foundArchivedGrant {
		t.Fatal("archived equity grant missing from list-equity-grants with includeArchived", allGrants)
	}
	if err := contracts["save-equity-grant"].request.Validate(object{
		"grant": object{
			"id":          "bad-rsu",
			"kind":        "rsu",
			"symbol":      "ACME",
			"owner":       "Alex",
			"grantDate":   "2025-02-15",
			"totalShares": 100,
			"strikePrice": object{"currency": "USD", "amount": "10.00"},
			"vestingSchedule": []object{
				{"id": "t1", "vestDate": "2026-02-15", "shares": 100},
			},
		},
	}); err == nil {
		t.Fatal("schema accepted strikePrice on RSU grant")
	}
	if err := contracts["save-equity-grant"].request.Validate(object{
		"grant": object{
			"id":          "bad-archived",
			"kind":        "rsu",
			"symbol":      "ACME",
			"owner":       "Alex",
			"grantDate":   "2025-02-15",
			"totalShares": 100,
			"archived":    true,
			"vestingSchedule": []object{
				{"id": "t1", "vestDate": "2026-02-15", "shares": 100},
			},
		},
	}); err == nil {
		t.Fatal("schema accepted archived:true on save-equity-grant request")
	}
	if err := contracts["save-equity-grant"].request.Validate(object{
		"grant": object{
			"id":            "bad-espp",
			"kind":          "espp",
			"symbol":        "ACME",
			"owner":         "Alex",
			"grantDate":     "2024-05-01",
			"totalShares":   100,
			"purchaseDate":  "2024-11-01",
			"offeringFmv":   object{"currency": "USD", "amount": "100.00"},
			"purchaseFmv":   object{"currency": "USD", "amount": "120.00"},
			"purchasePrice": object{"currency": "USD", "amount": "85.00"},
			"discountBps":   1501,
			"lookback":      true,
		},
	}); err == nil {
		t.Fatal("schema accepted discountBps > 1500 on ESPP grant")
	}
	activeLoans := run("list-lender-loans", object{}).([]any)
	for _, entry := range activeLoans {
		if entry.(object)["id"] == "temp-loan" {
			t.Fatal("archived loan should be hidden by default", activeLoans)
		}
	}
	allLoans := run("list-lender-loans", object{"includeArchived": true}).([]any)
	foundTempLoan := false
	for _, entry := range allLoans {
		loan := entry.(object)
		if loan["id"] == "temp-loan" && loan["archived"] == true {
			foundTempLoan = true
			break
		}
	}
	if !foundTempLoan {
		t.Fatal("archived loan missing from list-lender-loans with includeArchived", allLoans)
	}
	rentalLoan := run("save-lender-loan", object{"id": "maple-mortgage", "date": "2021-03-01", "principal": object{"currency": "USD", "amount": "400000.00"}}).(object)
	primaryProp := run("save-real-estate-property", examples["save-real-estate-property"]).(object)
	run("save-real-estate-property", object{
		"property": object{
			"id":            "rental-maple-duplex",
			"name":          "Maple Duplex",
			"kind":          "rental",
			"owner":         "Sam",
			"purchaseDate":  "2021-03-01",
			"purchasePrice": object{"currency": "USD", "amount": "500000.00"},
			"closingCosts":  object{"currency": "USD", "amount": "15000.00"},
			"landValue":     object{"currency": "USD", "amount": "100000.00"},
			"inServiceDate": "2021-03-01",
			"lenderLoanId":  rentalLoan["id"],
		},
	})
	run("save-real-estate-property", object{
		"property": object{
			"id":                        "converted-birch-bungalow",
			"name":                      "Birch Bungalow",
			"kind":                      "converted_residence",
			"owner":                     "Alex",
			"purchaseDate":              "2020-01-15",
			"purchasePrice":             object{"currency": "USD", "amount": "400000.00"},
			"landValue":                 object{"currency": "USD", "amount": "80000.00"},
			"inServiceDate":             "2024-01-15",
			"primaryResidenceStartDate": "2020-01-15",
			"primaryResidenceEndDate":   "2024-01-15",
		},
	})
	run("get-real-estate-property", object{"id": "home-oak-ave"})
	run("list-real-estate-properties", object{"kind": "primary_residence"})
	run("project-real-estate", examples["project-real-estate"])
	run("project-real-estate", object{
		"propertyId":        "home-oak-ave",
		"loanPayoffBalance": object{"currency": "USD", "amount": "220000.00"},
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "150000.00"},
			"baselineMagi":                  object{"currency": "USD", "amount": "166100.00"},
		},
		"sale": object{
			"saleDate":          "2026-07-15",
			"grossSaleProceeds": object{"currency": "USD", "amount": "850000.00"},
			"sellingCosts":      object{"currency": "USD", "amount": "50000.00"},
		},
	})
	run("project-real-estate", object{
		"propertyId": "rental-maple-duplex",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
			"baselineMagi":                  object{"currency": "USD", "amount": "196100.00"},
		},
		"sale": object{
			"saleDate":          "2026-06-15",
			"grossSaleProceeds": object{"currency": "USD", "amount": "620000.00"},
			"sellingCosts":      object{"currency": "USD", "amount": "37200.00"},
		},
	})
	run("project-real-estate", object{
		"propertyId": "converted-birch-bungalow",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
			"baselineMagi":                  object{"currency": "USD", "amount": "196100.00"},
		},
		"sale": object{
			"saleDate":          "2026-07-15",
			"grossSaleProceeds": object{"currency": "USD", "amount": "600000.00"},
			"sellingCosts":      object{"currency": "USD", "amount": "30000.00"},
		},
	})
	reUnsupported := run("project-real-estate", object{
		"propertyId": "home-oak-ave",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "married_separate",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "150000.00"},
		},
		"sale": object{
			"saleDate":          "2026-07-15",
			"grossSaleProceeds": object{"currency": "USD", "amount": "850000.00"},
		},
		"requiredTaxTreatments": []string{"state_tax"},
	}).(object)
	if reUnsupported["status"] != "unsupported" {
		t.Fatalf("expected unsupported project-real-estate status, got %v", reUnsupported)
	}
	reInsufficient := run("project-real-estate", object{
		"propertyId": "home-oak-ave",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "150000.00"},
		},
		"sale": object{
			"saleDate":          "2026-07-15",
			"grossSaleProceeds": object{"currency": "USD", "amount": "850000.00"},
			"sellingCosts":      object{"currency": "USD", "amount": "50000.00"},
		},
	}).(object)
	if reInsufficient["status"] != "insufficient_input" {
		t.Fatalf("expected insufficient_input project-real-estate status, got %v", reInsufficient)
	}
	archivedProp := run("archive-real-estate-property", object{"id": "home-oak-ave", "revision": primaryProp["revision"]}).(object)
	if archivedProp["property"].(object)["archived"] != true {
		t.Fatal("archived real estate property missing archived marker", archivedProp)
	}
	activeProps := run("list-real-estate-properties", object{}).([]any)
	for _, entry := range activeProps {
		if entry.(object)["property"].(object)["id"] == "home-oak-ave" {
			t.Fatal("archived real estate property should be hidden by default", activeProps)
		}
	}
	allProps := run("list-real-estate-properties", object{"includeArchived": true}).([]any)
	foundArchivedProp := false
	for _, entry := range allProps {
		prop := entry.(object)["property"].(object)
		if prop["id"] == "home-oak-ave" && prop["archived"] == true {
			foundArchivedProp = true
			break
		}
	}
	if !foundArchivedProp {
		t.Fatal("archived real estate property missing from list-real-estate-properties with includeArchived", allProps)
	}
	// HSA QME receipt shoebox CRUD contracts (save-hsa-receipt, list-hsa-receipts, archive-hsa-receipt).
	run("save-investment-account", object{
		"account": object{
			"id":          "main-hsa",
			"name":        "Main HSA",
			"owners":      []any{"Alex"},
			"institution": "Fidelity",
			"kind":        "hsa",
			"openedOn":    "2020-01-01",
			"asOf":        "2026-01-01",
			"balance":     object{"status": "known", "value": object{"currency": "USD", "amount": "10000.00"}},
		},
	})
	savedHSAReceipt := run("save-hsa-receipt", examples["save-hsa-receipt"]).(object)
	if savedHSAReceipt["unreimbursedAmount"].(object)["amount"] != "1000.00" {
		t.Fatalf("unexpected saved HSA receipt unreimbursedAmount: %+v", savedHSAReceipt)
	}
	listedHSAReceipts := run("list-hsa-receipts", examples["list-hsa-receipts"]).([]any)
	if len(listedHSAReceipts) != 1 {
		t.Fatalf("expected 1 active unreimbursed HSA receipt, got %+v", listedHSAReceipts)
	}
	archivedHSAReceipt := run("archive-hsa-receipt", object{"id": "dental-2026-01", "revision": savedHSAReceipt["revision"]}).(object)
	if archivedHSAReceipt["receipt"].(object)["archived"] != true {
		t.Fatalf("expected archived HSA receipt, got %+v", archivedHSAReceipt)
	}
	activeHSAReceipts := run("list-hsa-receipts", object{"hsaAccountId": "main-hsa"}).([]any)
	if len(activeHSAReceipts) != 0 {
		t.Fatalf("expected archived HSA receipt hidden by default, got %+v", activeHSAReceipts)
	}
	allHSAReceipts := run("list-hsa-receipts", object{"hsaAccountId": "main-hsa", "includeArchived": true}).([]any)
	if len(allHSAReceipts) != 1 || allHSAReceipts[0].(object)["receipt"].(object)["archived"] != true {
		t.Fatalf("expected archived HSA receipt with includeArchived, got %+v", allHSAReceipts)
	}
	if err := contracts["save-hsa-receipt"].request.Validate(object{
		"receipt": object{
			"id":           "bad-arch-rx",
			"hsaAccountId": "main-hsa",
			"serviceDate":  "2026-01-15",
			"provider":     "Clinic",
			"amount":       object{"currency": "USD", "amount": "100.00"},
			"archived":     true,
		},
	}); err == nil {
		t.Fatal("schema accepted archived: true on save-hsa-receipt")
	}
	if err := contracts["save-hsa-receipt"].request.Validate(object{
		"receipt": object{
			"id":           "bad-zero-rx",
			"hsaAccountId": "main-hsa",
			"serviceDate":  "2026-01-15",
			"provider":     "Clinic",
			"amount":       object{"currency": "USD", "amount": "0.00"},
		},
	}); err == nil {
		t.Fatal("schema accepted zero amount on save-hsa-receipt")
	}
	if err := contracts["save-real-estate-property"].request.Validate(object{
		"property": object{
			"id":                        "bad-primary",
			"name":                      "Bad Primary",
			"kind":                      "primary_residence",
			"owner":                     "Alex",
			"purchaseDate":              "2020-01-01",
			"purchasePrice":             object{"currency": "USD", "amount": "400000.00"},
			"inServiceDate":             "2021-01-01",
			"primaryResidenceStartDate": "2020-01-01",
			"primaryResidenceEndDate":   "2026-01-01",
		},
	}); err == nil {
		t.Fatal("schema accepted inServiceDate on primary_residence property")
	}
	if err := contracts["save-real-estate-property"].request.Validate(object{
		"property": object{
			"id":                        "bad-archived",
			"name":                      "Bad Archived",
			"kind":                      "primary_residence",
			"owner":                     "Alex",
			"purchaseDate":              "2020-01-01",
			"purchasePrice":             object{"currency": "USD", "amount": "400000.00"},
			"primaryResidenceStartDate": "2020-01-01",
			"primaryResidenceEndDate":   "2026-01-01",
			"archived":                  true,
		},
	}); err == nil {
		t.Fatal("schema accepted archived: true on save-real-estate-property")
	}
	if err := contracts["save-real-estate-property"].request.Validate(object{
		"property": object{
			"id":                        "bad-rental",
			"name":                      "Bad Rental",
			"kind":                      "rental",
			"owner":                     "Sam",
			"purchaseDate":              "2021-03-01",
			"purchasePrice":             object{"currency": "USD", "amount": "500000.00"},
			"inServiceDate":             "2021-03-01",
			"primaryResidenceStartDate": "2021-03-01",
		},
	}); err == nil {
		t.Fatal("schema accepted primaryResidenceStartDate on rental property")
	}
	for _, badProjectRE := range []object{
		{
			"propertyId": "home-oak-ave",
			"property":   primaryProp["property"],
			"taxContext": object{"taxYear": 2026, "filingStatus": "single", "baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "150000.00"}},
			"sale":       object{"saleDate": "2026-07-15", "grossSaleProceeds": object{"currency": "USD", "amount": "850000.00"}},
		},
		{
			"taxContext": object{"taxYear": 2026, "filingStatus": "single", "baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "150000.00"}},
			"sale":       object{"saleDate": "2026-07-15", "grossSaleProceeds": object{"currency": "USD", "amount": "850000.00"}},
		},
		{
			"propertyId":        "home-oak-ave",
			"loanPayoffBalance": object{"currency": "USD", "amount": "-1.00"},
			"taxContext":        object{"taxYear": 2026, "filingStatus": "single", "baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "150000.00"}},
			"sale":              object{"saleDate": "2026-07-15", "grossSaleProceeds": object{"currency": "USD", "amount": "850000.00"}},
		},
	} {
		if err := contracts["project-real-estate"].request.Validate(badProjectRE); err == nil {
			t.Fatalf("schema accepted invalid project-real-estate request %v", badProjectRE)
		}
	}
	badREUnsupported := object{}
	for k, v := range reUnsupported {
		badREUnsupported[k] = v
	}
	badREUnsupported["projection"] = object{"saleDate": "2026-07-15"}
	if err := contracts["project-real-estate"].result.Validate(badREUnsupported); err == nil {
		t.Fatal("schema accepted projection payload on unsupported project-real-estate result")
	}
	tempBill := run("save-entry", object{"entry": object{"id": "temp-bill", "name": "Temp Bill", "kind": "expense", "frequency": "monthly", "startDate": "2026-01-15", "amount": usd}}).(object)
	run("set-bill-override", object{"id": "temp-bill", "month": "2026-01", "amount": object{"currency": "USD", "amount": "120.00"}, "revision": tempBill["revision"]})
	manual := run("save-manual-posting", object{"id": "manual-1", "destination": "checking", "date": "2026-01-08", "payee": "Corner Market", "amount": object{"currency": "USD", "amount": "-42.15"}, "category": "groceries"}).(object)
	run("void-manual-posting", object{"id": "manual-1", "destination": "checking", "revision": manual["revision"]})
	savedCard := run("save-card", examples["save-card"]).(object)
	run("save-card", object{"id": "everyday", "name": "Everyday Rewards", "closingDay": 26, "paymentDay": 20, "revision": savedCard["revision"]})
	savedStmt := run("save-card-statement", examples["save-card-statement"]).(object)
	run("save-card-statement", object{
		"cardId":       "everyday",
		"paymentMonth": "2031-01",
		"amount":       object{"currency": "USD", "amount": "0.00"},
		"revision":     savedStmt["revision"],
	})
	run("save-card-statement", object{
		"cardId":              "everyday",
		"paymentMonth":        "2031-02",
		"amount":              object{"currency": "USD", "amount": "125.50"},
		"purchaseDate":        "2031-01-10",
		"purchaseAmount":      object{"currency": "USD", "amount": "50.25"},
		"extraordinaryAmount": object{"currency": "USD", "amount": "50.25"},
	})
	run("upcoming-card-statements", examples["upcoming-card-statements"])
	retroRule := run("save-merchant-rule", object{"id": "retro-corner", "payeeContains": "Corner Market", "category": "groceries"}).(object)
	_ = retroRule
	retroManual := run("save-manual-posting", object{"id": "manual-retro-1", "destination": "checking", "date": "2026-01-09", "payee": "Corner Market #2", "amount": object{"currency": "USD", "amount": "-18.45"}}).(object)
	_ = retroManual
	retroPreview := run("preview-merchant-rules", object{"destination": "checking", "fromDate": "2026-01-01", "throughDate": "2026-01-31", "scope": "uncategorized"}).(object)
	run("apply-merchant-rules", object{
		"destination":      "checking",
		"fromDate":         "2026-01-01",
		"throughDate":      "2026-01-31",
		"scope":            "uncategorized",
		"ruleSetRevision":  retroPreview["ruleSetRevision"],
		"snapshotRevision": retroPreview["snapshotRevision"],
	})

	for op := range contracts {
		if !visited[op] {
			t.Errorf("no fixture for published operation %s", op)
		}
	}
	for _, tc := range []struct {
		name string
		body any
	}{
		{"set-opening-cash", object{"date": "2024-02-01", "amount": object{"currency": "USD", "amount": 0}}},
		{"set-opening-cash", object{"date": "2024-02-01", "amount": object{"currency": "USD"}}},
		{"set-opening-cash", object{"date": "2024-02-01", "amount": usd, "revision": nil}},
		{"forecast", object{"plan": plan, "months": 0}},
		{"forecast", object{"plan": plan}},
		{"forecast", object{"plan": plan, "months": 1, "unexpected": true}},
		{"use-budget-cash", object{"scenario": "base", "action": "unlink"}},
		{"screen-tax-loss-harvesting", object{}},
		{"screen-tax-loss-harvesting", object{"asOf": "2026-12-01", "extra": true}},
		{"save-card", object{"id": "BAD", "name": "Bad", "closingDay": 26, "paymentDay": 20}},
		{"save-card", object{"id": "everyday", "name": "   ", "closingDay": 26, "paymentDay": 20}},
		{"save-card", object{"id": "everyday", "name": "Everyday", "closingDay": 0, "paymentDay": 20}},
		{"save-card", object{"id": "everyday", "name": "Everyday", "closingDay": 26, "paymentDay": 32}},
		{"save-card", object{"id": "everyday", "name": "Everyday", "closingDay": 26, "paymentDay": 20, "extra": true}},
		{"save-card-statement", object{"cardId": "everyday", "paymentMonth": "2031-13", "amount": object{"currency": "USD", "amount": "10.07"}}},
		{"save-card-statement", object{"cardId": "everyday", "paymentMonth": "2031-01", "amount": object{"currency": "USD", "amount": "-1.00"}}},
		{"save-card-statement", object{"cardId": "everyday", "paymentMonth": "2031-01", "amount": object{"currency": "USD", "amount": "10.07"}, "extra": true}},
		{"preview-merchant-rules", object{"scope": "invalid"}},
		{"preview-merchant-rules", object{"fromDate": "2026-13-01"}},
		{"preview-merchant-rules", object{"ruleIds": []any{""}}},
		{"preview-merchant-rules", object{"extra": true}},
		{"apply-merchant-rules", object{"scope": "invalid"}},
		{"apply-merchant-rules", object{"throughDate": "not-a-date"}},
		{"apply-merchant-rules", object{"extra": true}},
	} {
		if err := contracts[tc.name].request.Validate(tc.body); err == nil {
			t.Fatalf("%s schema accepted malformed request %+v", tc.name, tc.body)
		}
	}
	for _, tc := range []struct {
		body any
		path string
	}{
		{object{"plan": plan, "months": 0}, "months"},
		{object{"plan": object{"stocks": object{"initialValue": 1200}}, "months": 1}, "stocks.initialValue"},
	} {
		raw, _ := json.Marshal(tc.body)
		r, err := command(t, cfg, db, string(raw), "ops", "validate-forecast")
		if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Path != tc.path {
			t.Fatalf("unexpected diagnostic %+v: %v", r.Error, err)
		}
	}
}

func TestCompactOperationSchema(t *testing.T) {
	cfg := cli.Config{}
	var stdout bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"--json", "ops", "schema", "-compact", "-example", "replay-forecast"}, strings.NewReader(""), &stdout); err != nil {
		t.Fatal(err)
	}
	if stdout.Len() >= 15000 {
		t.Fatalf("compact replay response including envelope and example is %d bytes", stdout.Len())
	}

	rawPlan := mustCommand(t, cfg, "", "", "ops", "schema", "plan")
	var plan jsonschema.Schema
	if err := json.Unmarshal(rawPlan, &plan); err != nil || plan.Schema != "https://json-schema.org/draft/2020-12/schema" {
		t.Fatal(err)
	}
	type contract struct{ RequestSchema, ResultSchema jsonschema.Schema }
	for _, name := range []string{"forecast", "create-scenario", "get-scenario", "extract-scenario", "saved-forecast-receipt", "replay-forecast", "compare-plans", "validate-forecast", "forecast-summary", "compare-debt-payoff", "compare-debt-vs-invest"} {
		t.Run(name, func(t *testing.T) {
			var full, compact contract
			fullRaw := mustCommand(t, cfg, "", "", "ops", "schema", name)
			raw := mustCommand(t, cfg, "", "", "ops", "schema", "-compact", name)
			if (name == "forecast" || name == "create-scenario") && len(raw)+50 >= 10000 {
				t.Fatalf("compact schema is %d bytes", len(raw))
			}
			withExample := mustCommand(t, cfg, "", "", "ops", "schema", "-compact", "-example", name)
			var sampleWrap struct {
				ExampleRequest json.RawMessage `json:"exampleRequest"`
			}
			if err := json.Unmarshal(withExample, &sampleWrap); err != nil {
				t.Fatal(err)
			}
			if len(sampleWrap.ExampleRequest) == 0 || len(sampleWrap.ExampleRequest) >= 10000 {
				t.Fatalf("exampleRequest for %s is %d bytes (want 1..9999)", name, len(sampleWrap.ExampleRequest))
			}
			if err := json.Unmarshal(fullRaw, &full); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &compact); err != nil {
				t.Fatal(err)
			}
			opts := &jsonschema.ResolveOptions{Loader: func(u *url.URL) (*jsonschema.Schema, error) {
				switch u.String() {
				case "urn:planfi:schema:plan":
					return &plan, nil
				case "urn:planfi:schema:" + name + ":result":
					var result jsonschema.Schema
					err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "-result", name), &result)
					return &result, err
				default:
					return nil, fmt.Errorf("unexpected reference %s", u)
				}
			}}
			request, err := compact.RequestSchema.Resolve(opts)
			if err != nil {
				t.Fatal(err)
			}
			result, err := compact.ResultSchema.Resolve(opts)
			if err != nil {
				t.Fatal(err)
			}
			if name == "replay-forecast" {
				fullRequest, err := full.RequestSchema.Resolve(nil)
				if err != nil {
					t.Fatal(err)
				}
				checkReplayReceipt(t, cfg, sampleWrap.ExampleRequest, fullRequest, request)
			}
			if name == "forecast" {
				sample := mustCommand(t, cfg, "", "", "ops", "example")
				var valid any
				if err := json.Unmarshal(sample, &valid); err != nil {
					t.Fatal(err)
				}
				if err := request.Validate(valid); err != nil {
					t.Fatal(err)
				}
				if err := request.Validate(map[string]any{"plan": map[string]any{}, "months": 12}); err == nil {
					t.Fatal("compact schema accepted an empty plan")
				}
				rows := mustCommand(t, cfg, "", string(sample), "ops", "forecast")
				if err := json.Unmarshal(rows, &valid); err != nil {
					t.Fatal(err)
				}
				if err := result.Validate(valid); err != nil {
					t.Fatal(err)
				}
				valid.([]any)[0].(map[string]any)["debtService"] = "invalid"
				if err := result.Validate(valid); err == nil {
					t.Fatal("nested result reference lost its constraints")
				}
				if !reflect.DeepEqual(full.RequestSchema.Defs["Plan"], &plan) {
					t.Fatal("standalone Plan differs from full contract")
				}
			}
		})
	}
	for _, args := range [][]string{{"-compact"}, {"-bogus", "forecast"}, {"-compact", "missing"}, {"forecast", "extra"}, {"-result", "-compact", "forecast"}, {"-result", "-example", "forecast"}, {"-result", "missing"}} {
		r, err := command(t, cfg, "", "", append([]string{"ops", "schema"}, args...)...)
		if err == nil || r.Error == nil || r.Error.Code != "invalid_input" {
			t.Fatal(args, r, err)
		}
	}
}

// Every catalog operation gets exactly one row in the embedded operations reference.
func TestOperationReferenceCoverage(t *testing.T) {
	cfg := cli.Config{}
	var catalog []struct{ Name, Domain string }
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog"), &catalog); err != nil {
		t.Fatal(err)
	}
	guide, err := os.ReadFile("../docs/operations.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(guide), "## Operation reference\n")
	if !found {
		t.Fatal("missing operation reference")
	}
	table, _, _ := strings.Cut(section, "\n### Reload a Budget edit")
	headings := map[string]string{"Forecasts": "forecast", "Scenarios and Reviews": "scenarios", "Budget and Cash Calendar": "budget", "Bank Statements and Reconciliation": "bank", "Category Envelopes": "envelopes", "Brokerage and Portfolio": "brokerage", "Quotes": "quotes", "Loans and Reimbursements": "loans", "Multi-Currency": "currency"}
	counts := map[string]int{}
	domains := map[string]string{}
	domain := ""
	for line := range strings.SplitSeq(table, "\n") {
		if title, ok := strings.CutPrefix(line, "### "); ok {
			domain = headings[title]
			if domain == "" {
				t.Fatal("unrecognized reference heading", title)
			}
		}
		cell, ok := strings.CutPrefix(line, "| `")
		if !ok {
			continue
		}
		name, _, ok := strings.Cut(cell, "` |")
		if !ok {
			t.Fatalf("malformed operation row %q", line)
		}
		domains[name] = domain
		counts[name]++
	}
	for _, op := range catalog {
		if domains[op.Name] != op.Domain {
			t.Errorf("%s documented in %q, catalog has %q", op.Name, domains[op.Name], op.Domain)
		}
		if counts[op.Name] != 1 {
			t.Errorf("operation %q has %d reference rows", op.Name, counts[op.Name])
		}
		delete(counts, op.Name)
	}
	for name := range counts {
		t.Errorf("unregistered operation %q in reference table", name)
	}
}

func TestCatalogDiscovery(t *testing.T) {
	cfg := cli.Config{}
	type entry struct{ Name, Description, HouseholdAccess, Domain string }
	catalog := func(args ...string) []entry {
		t.Helper()
		var entries []entry
		raw := mustCommand(t, cfg, "", "", append([]string{"ops", "catalog"}, args...)...)
		if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
			t.Fatal(err, string(raw))
		}
		return entries
	}
	all := catalog()
	domains := map[string]bool{}
	for i, e := range all {
		domains[e.Domain] = true
		if i > 0 && (all[i-1].Domain > e.Domain || all[i-1].Domain == e.Domain && all[i-1].Name >= e.Name) {
			t.Fatal("unordered catalog", e)
		}
	}
	for _, d := range strings.Fields("bank brokerage budget currency envelopes forecast loans quotes scenarios") {
		if !domains[d] {
			t.Fatal(d)
		}
	}
	if len(domains) != 9 {
		t.Fatal(domains)
	}
	quotes := catalog("-domain", "quotes")
	if len(quotes) != 2 || quotes[0].Name != "list-quotes" || quotes[1].Name != "save-quotes" {
		t.Fatal(quotes)
	}
	match := catalog("-search", "UNIT PRICES", "-domain", "quotes")
	if len(match) != 1 || match[0].Name != "save-quotes" {
		t.Fatal(match)
	}
	if got := catalog("-search", "QUOTES"); len(got) < 2 {
		t.Fatal(got)
	}
	if got := catalog("-domain", "bank", "-search", "no-such-match"); len(got) != 0 {
		t.Fatal(got)
	}
	for _, args := range [][]string{{"-domain", "missing"}, {"-unknown"}, {"extra"}, {"-search"}} {
		r, err := command(t, cfg, "", "", append([]string{"ops", "catalog"}, args...)...)
		if err == nil || r.Error == nil || r.Error.Code != "invalid_input" {
			t.Fatal(args, r, err)
		}
	}
}

func TestOpsCatalogFilters(t *testing.T) {
	cfg := cli.Config{}
	type entry struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		Description     string `json:"description"`
		HouseholdAccess string `json:"householdAccess"`
		DeprecatedFor   string `json:"deprecatedFor,omitempty"`
	}
	catalog := func(args ...string) ([]entry, json.RawMessage) {
		t.Helper()
		raw := mustCommand(t, cfg, "", "", append([]string{"ops", "catalog"}, args...)...)
		var entries []entry
		if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
			t.Fatalf("ops catalog %v: err=%v raw=%s", args, err, string(raw))
		}
		return entries, raw
	}
	assertSorted := func(entries []entry) {
		t.Helper()
		for i := 1; i < len(entries); i++ {
			prev, cur := entries[i-1], entries[i]
			if prev.Domain > cur.Domain || (prev.Domain == cur.Domain && prev.Name >= cur.Name) {
				t.Fatalf("catalog not sorted at index %d: %+v then %+v", i, prev, cur)
			}
		}
	}
	hasName := func(entries []entry, name string) bool {
		for _, e := range entries {
			if e.Name == name {
				return true
			}
		}
		return false
	}

	all, allRaw := catalog()
	assertSorted(all)

	// AC-1: -access exact filtering & exhaustive partition.
	landmarks := map[string]string{
		"none":             "forecast",
		"read":             "budget-month",
		"write":            "save-entry",
		"action-dependent": "use-budget-cash",
	}
	seenByAccess := make(map[string]string, len(all))
	totalPartition := 0
	for _, mode := range []string{"none", "read", "write", "action-dependent"} {
		got, _ := catalog("-access", mode)
		assertSorted(got)
		if len(got) == 0 {
			t.Fatalf("-access %s returned empty list", mode)
		}
		if !hasName(got, landmarks[mode]) {
			t.Fatalf("-access %s missing expected operation %q", mode, landmarks[mode])
		}
		for _, e := range got {
			if e.HouseholdAccess != mode {
				t.Fatalf("-access %s returned operation %q with householdAccess %q", mode, e.Name, e.HouseholdAccess)
			}
			if prevMode, dup := seenByAccess[e.Name]; dup {
				t.Fatalf("operation %q appeared in both %q and %q", e.Name, prevMode, mode)
			}
			seenByAccess[e.Name] = mode
		}
		totalPartition += len(got)
	}
	if totalPartition != len(all) {
		t.Fatalf("partition count %d != total catalog count %d", totalPartition, len(all))
	}
	if _, emptyRaw := catalog("-access", ""); string(emptyRaw) != string(allRaw) {
		t.Fatal("-access '' should match unfiltered catalog")
	}

	// AC-2: -access fail-closed validation.
	for _, bad := range []string{"bogus", "READ", " read", "read,none"} {
		r, err := command(t, cfg, "", "", "ops", "catalog", "-access", bad)
		if err == nil || r.Error == nil || r.Error.Code != "invalid_input" {
			t.Fatalf("-access %q: expected invalid_input, got r=%+v err=%v", bad, r, err)
		}
		if !strings.Contains(r.Error.Message, "unknown access") || !strings.Contains(r.Error.Message, "none, read, write, action-dependent") {
			t.Fatalf("-access %q: unexpected error message %q", bad, r.Error.Message)
		}
	}
	if r, err := command(t, cfg, "", "", "ops", "catalog", "-access"); err == nil || r.Error == nil || r.Error.Code != "invalid_input" {
		t.Fatalf("-access missing arg: expected invalid_input, got r=%+v err=%v", r, err)
	}

	// AC-3: -exclude-deprecated filtering.
	canonical, _ := catalog("-exclude-deprecated")
	assertSorted(canonical)
	var expectedCanonical []entry
	for _, e := range all {
		if e.DeprecatedFor == "" {
			expectedCanonical = append(expectedCanonical, e)
		}
	}
	if len(canonical) != len(expectedCanonical) {
		t.Fatalf("-exclude-deprecated returned %d entries, want %d", len(canonical), len(expectedCanonical))
	}
	for i := range canonical {
		if canonical[i] != expectedCanonical[i] {
			t.Fatalf("-exclude-deprecated mismatch at %d: got %+v, want %+v", i, canonical[i], expectedCanonical[i])
		}
		if canonical[i].DeprecatedFor != "" {
			t.Fatalf("-exclude-deprecated returned deprecated entry %+v", canonical[i])
		}
	}
	deprecatedAliases := map[string]string{
		"bank-reconciliations":  "list-bank-reconciliations",
		"bank-transfers":        "list-bank-transfers",
		"budget-records":        "list-budget-records",
		"investment-valuations": "list-investment-valuations",
		"loan-register":         "get-loan-register",
		"merchant-rules":        "list-merchant-rules",
		"reimbursement-claims":  "list-reimbursement-claims",
	}
	for alias, replacement := range deprecatedAliases {
		if hasName(canonical, alias) {
			t.Errorf("-exclude-deprecated still contains deprecated alias %q", alias)
		}
		if !hasName(canonical, replacement) {
			t.Errorf("-exclude-deprecated missing canonical operation %q", replacement)
		}
	}
	if _, falseRaw := catalog("-exclude-deprecated=false"); string(falseRaw) != string(allRaw) {
		t.Fatal("-exclude-deprecated=false should match unfiltered catalog")
	}

	// AC-4: Filter composition & empty-match behavior.
	quotesWrite, _ := catalog("-domain", "quotes", "-access", "write")
	if len(quotesWrite) != 1 || quotesWrite[0].Name != "save-quotes" {
		t.Fatalf("-domain quotes -access write: got %+v", quotesWrite)
	}

	bankReadCanon, _ := catalog("-domain", "bank", "-access", "read", "-exclude-deprecated")
	assertSorted(bankReadCanon)
	var expectedBankReadCanon []entry
	for _, e := range all {
		if e.Domain == "bank" && e.HouseholdAccess == "read" && e.DeprecatedFor == "" {
			expectedBankReadCanon = append(expectedBankReadCanon, e)
		}
	}
	if len(bankReadCanon) != len(expectedBankReadCanon) {
		t.Fatalf("-domain bank -access read -exclude-deprecated: got %d entries, want %d", len(bankReadCanon), len(expectedBankReadCanon))
	}
	for i := range bankReadCanon {
		if bankReadCanon[i] != expectedBankReadCanon[i] {
			t.Fatalf("bank read canonical mismatch at %d: got %+v, want %+v", i, bankReadCanon[i], expectedBankReadCanon[i])
		}
	}
	for _, omitted := range []string{"bank-reconciliations", "bank-transfers", "merchant-rules"} {
		if hasName(bankReadCanon, omitted) {
			t.Errorf("bank read canonical unexpectedly contains %q", omitted)
		}
	}
	for _, retained := range []string{"list-bank-reconciliations", "list-bank-transfers", "list-merchant-rules"} {
		if !hasName(bankReadCanon, retained) {
			t.Errorf("bank read canonical missing %q", retained)
		}
	}

	bankTransfer, _ := catalog("-domain", "bank", "-access", "read", "-search", "transfer", "-exclude-deprecated")
	if !hasName(bankTransfer, "list-bank-transfers") || hasName(bankTransfer, "bank-transfers") {
		t.Fatalf("-domain bank -access read -search transfer -exclude-deprecated: got %+v", bankTransfer)
	}

	quotesNone, quotesNoneRaw := catalog("-domain", "quotes", "-access", "none")
	if len(quotesNone) != 0 || strings.TrimSpace(string(quotesNoneRaw)) != "[]" {
		t.Fatalf("-domain quotes -access none: expected empty JSON array [], got %s", string(quotesNoneRaw))
	}

	// AC-5: ops list parity and DB isolation.
	unusedDB := filepath.Join(t.TempDir(), "unused.sqlite")
	catFiltered := mustCommand(t, cfg, unusedDB, "", "ops", "catalog", "-access", "read", "-exclude-deprecated")
	listFiltered := mustCommand(t, cfg, unusedDB, "", "ops", "list", "-access", "read", "-exclude-deprecated")
	if string(catFiltered) != string(listFiltered) {
		t.Fatal("filtered ops list output differed from ops catalog")
	}
	if _, err := os.Stat(unusedDB); !os.IsNotExist(err) {
		t.Fatalf("ops catalog/list should not create DB %q", unusedDB)
	}

	// AC-6: Extra positional arg returns updated usage line.
	r, err := command(t, cfg, "", "", "ops", "catalog", "extra")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" ||
		!strings.Contains(r.Error.Message, "[-domain DOMAIN] [-access ACCESS] [-search TEXT] [-exclude-deprecated]") {
		t.Fatalf("extra arg: unexpected error r=%+v err=%v", r, err)
	}
}

func checkReplayReceipt(t *testing.T, cfg cli.Config, example json.RawMessage, full, compact *jsonschema.Resolved) {
	t.Helper()
	type object = map[string]any
	cases := []struct {
		name   string
		valid  bool
		mutate func(receipt, row, cash object)
	}{
		{"example", true, nil},
		{"zero", true, func(_, _, cash object) { cash["amount"] = "0.00" }},
		{"missing rows", false, func(receipt, _, _ object) { delete(receipt, "rows") }},
		{"null rows", false, func(receipt, _, _ object) { receipt["rows"] = nil }},
		{"missing cash", false, func(_, row, _ object) { delete(row, "cash") }},
		{"extra property", false, func(_, row, _ object) { row["unexpected"] = true }},
		{"currency", false, func(_, _, cash object) { cash["currency"] = "EUR" }},
		{"precision", false, func(_, _, cash object) { cash["amount"] = "0.001" }},
		{"changed scenario", true, func(receipt, _, _ object) { receipt["scenario"] = "changed" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var receipt object
			if err := json.Unmarshal(example, &receipt); err != nil {
				t.Fatal(err)
			}
			rows := receipt["rows"].([]any)
			row := rows[0].(object)
			if tc.mutate != nil {
				tc.mutate(receipt, row, row["cash"].(object))
			}
			for mode, schema := range map[string]*jsonschema.Resolved{"full": full, "compact": compact} {
				if err := schema.Validate(receipt); (err == nil) != tc.valid {
					t.Fatalf("%s validation: %v", mode, err)
				}
			}
			switch tc.name {
			case "example":
				var replay []any
				if err := json.Unmarshal(mustCommand(t, cfg, "", string(example), "ops", "replay-forecast"), &replay); err != nil {
					t.Fatal(err)
				}
				if len(rows) != 2 || !reflect.DeepEqual(replay, rows) {
					t.Fatal("replay differs from captured rows")
				}
				for i, amount := range []string{"5000.00", "5104.15"} {
					r := replay[i].(object)
					if r["month"] != float64(i) || !reflect.DeepEqual(r["cash"], object{"currency": "USD", "amount": amount}) {
						t.Fatal(i, r["cash"])
					}
				}
			case "changed scenario":
				body, err := json.Marshal(receipt)
				if err != nil {
					t.Fatal(err)
				}
				response, err := command(t, cfg, "", string(body), "ops", "replay-forecast")
				if err == nil || response.Error == nil || response.Error.Code != "invalid_input" || !strings.Contains(response.Error.Message, "digest does not match") {
					t.Fatal(response, err)
				}
			}
		})
	}
}

// Resolve every external reference and JSON Pointer using only public CLI output.
func TestCompactSchemaReferenceTargets(t *testing.T) {
	cfg := cli.Config{}
	read := func(target any, args ...string) {
		t.Helper()
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", append([]string{"ops"}, args...)...), target); err != nil {
			t.Fatal(err)
		}
	}
	var catalog []struct{ Name string }
	read(&catalog, "catalog")
	docs := map[string]map[string]any{}
	var plan map[string]any
	read(&plan, "schema", "plan")
	docs["urn:planfi:schema:plan"] = plan
	for _, op := range catalog {
		var result map[string]any
		read(&result, "schema", "-result", op.Name)
		uri := "urn:planfi:schema:" + op.Name + ":result"
		if result["$id"] != uri {
			t.Fatal(op.Name, result["$id"])
		}
		if defs, ok := result["$defs"].(map[string]any); ok && !reflect.DeepEqual(defs["Plan"], map[string]any{"$ref": "urn:planfi:schema:plan"}) {
			t.Fatal(op.Name, "unexpected embedded Plan")
		}
		docs[uri] = result
	}
	refs := map[string]bool{}
	var walk func(any)
	walk = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			if ref, ok := v["$ref"].(string); ok && strings.HasPrefix(ref, "urn:planfi:schema:") {
				refs[ref] = true
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	for _, op := range catalog {
		var doc any
		read(&doc, "schema", "-compact", op.Name)
		if op.Name == "replay-forecast" {
			rowItem := func(contract any) any {
				req := contract.(map[string]any)["requestSchema"].(map[string]any)
				rows := req["properties"].(map[string]any)["rows"].(map[string]any)
				return rows["items"]
			}
			uri := "urn:planfi:schema:replay-forecast:result"
			var full any
			read(&full, "schema", op.Name)
			if !reflect.DeepEqual(rowItem(doc), map[string]any{"$ref": uri + "#/items"}) ||
				!reflect.DeepEqual(rowItem(full), docs[uri]["items"]) {
				t.Fatal("compact replay rows must reference the full inline row definition")
			}
		}
		walk(doc)
	}
	if !refs["urn:planfi:schema:plan"] || !refs["urn:planfi:schema:replay-forecast:result#/items"] {
		t.Fatal("missing external references", refs)
	}
	for ref := range refs {
		uri, fragment, _ := strings.Cut(ref, "#")
		doc, ok := docs[uri]
		if !ok {
			t.Fatal("missing target", ref)
		}
		var node any = doc
		pointer, err := url.PathUnescape(fragment)
		if err != nil {
			t.Fatal(ref, err)
		}
		if pointer == "" {
			continue
		}
		for _, token := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
			key := strings.NewReplacer("~1", "/", "~0", "~").Replace(token)
			fields, ok := node.(map[string]any)
			if !ok {
				t.Fatal("expected object in schema path", ref, key)
			}
			node, ok = fields[key]
			if !ok {
				t.Fatal("missing schema path", ref, key)
			}
		}
	}
}
