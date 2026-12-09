package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareInheritedIRAWire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "compare-inherited-ira"
	db := filepath.Join(c.dir, "unused.sqlite")

	// Discover in forecast catalog with householdAccess: "read".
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
	found := false
	for _, item := range catalogEnv.Result {
		if item.Name == name {
			found = true
			if item.HouseholdAccess != "read" {
				t.Fatalf("want householdAccess=read for %s, got %q", name, item.HouseholdAccess)
			}
		}
	}
	if !found {
		t.Fatalf("forecast catalog missing %s: %s", name, catalogOut)
	}

	// Inspect schema -example and run sample via file, stdin, and implicit stdin without creating --db.
	schemaOut := c.must("", "--db", db, "--json", "ops", "schema", "-example", name)
	if !strings.Contains(schemaOut, `"exampleRequest"`) || !strings.Contains(schemaOut, `"trust_beneficiary"`) || !strings.Contains(schemaOut, `"pre_2020_death"`) {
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
			Status      string `json:"status"`
			RuleSummary *struct {
				AccountType           string `json:"accountType"`
				OwnerReachedRBD       bool   `json:"ownerReachedRbd"`
				RequiredBeginningDate string `json:"requiredBeginningDate"`
				MandatoryEmptyYear    *int   `json:"mandatoryEmptyYear"`
			} `json:"ruleSummary"`
			Schedules []struct {
				Strategy string `json:"strategy"`
				Rows     []struct {
					CalendarYear   int                     `json:"calendarYear"`
					Divisor        *float64                `json:"divisor"`
					IsTerminalYear bool                    `json:"isTerminalYear"`
					RequiredRMD    struct{ Amount string } `json:"requiredRmd"`
					Withdrawal     struct{ Amount string } `json:"withdrawal"`
					EndingBalance  struct{ Amount string } `json:"endingBalance"`
				} `json:"rows"`
				Totals struct {
					TotalWithdrawn     struct{ Amount string } `json:"totalWithdrawn"`
					FinalEndingBalance struct{ Amount string } `json:"finalEndingBalance"`
				} `json:"totals"`
			} `json:"schedules"`
			UnsupportedElections []struct {
				Code    string `json:"code"`
				Pointer string `json:"pointer"`
			} `json:"unsupportedElections"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(outFile), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.APIVersion != 1 || !reply.OK || reply.Result.Status != "complete" || reply.Result.RuleSummary == nil || len(reply.Result.Schedules) != 3 {
		t.Fatalf("unexpected sample envelope: %s", outFile)
	}
	if !reply.Result.RuleSummary.OwnerReachedRBD || reply.Result.RuleSummary.RequiredBeginningDate != "2026-04-01" {
		t.Fatalf("unexpected ruleSummary: %+v", reply.Result.RuleSummary)
	}
	if reply.Result.Schedules[0].Strategy != "minimum_only" || reply.Result.Schedules[0].Rows[0].RequiredRMD.Amount != "10000.00" || reply.Result.Schedules[0].Rows[9].Withdrawal.Amount != "226000.00" {
		t.Fatalf("unexpected minimum_only schedule: %+v", reply.Result.Schedules[0])
	}
	if reply.Result.Schedules[1].Strategy != "level_10_year" || reply.Result.Schedules[1].Rows[0].Withdrawal.Amount != "31600.00" {
		t.Fatalf("unexpected level_10_year schedule: %+v", reply.Result.Schedules[1])
	}

	// Unsupported trust beneficiary returns ok:true, status:"unsupported".
	trustOut := c.must(`{"accountType":"traditional","priorDecemberBalance":{"currency":"USD","amount":"100000.00"},"ownerBirthDate":"1955-06-15","ownerDeathDate":"2025-07-01","beneficiaryClass":"trust"}`, "--db", db, "--json", "ops", name)
	var trustReply struct {
		OK     bool `json:"ok"`
		Result struct {
			Status               string `json:"status"`
			UnsupportedElections []struct {
				Code    string `json:"code"`
				Pointer string `json:"pointer"`
			} `json:"unsupportedElections"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(trustOut), &trustReply); err != nil {
		t.Fatal(err)
	}
	if !trustReply.OK || trustReply.Result.Status != "unsupported" || len(trustReply.Result.UnsupportedElections) != 1 || trustReply.Result.UnsupportedElections[0].Code != "trust_beneficiary" {
		t.Fatalf("unexpected trust unsupported reply: %s", trustOut)
	}

	// Saved household traditional-ira via --db matches inline output byte-for-byte.
	liveDB := filepath.Join(c.dir, "household.sqlite")
	c.must(`{"account":{"id":"inh-ira","name":"Inherited Traditional IRA","institution":"Example Custodian","kind":"traditional-ira","owners":["Morgan"],"asOf":"2025-12-31","balance":{"status":"known","value":{"currency":"USD","amount":"316010.07"}}}}`, "--db", liveDB, "--json", "ops", "save-investment-account")
	savedOut := c.must(`{"accountId":"inh-ira","annualReturnBps":300,"ownerBirthDate":"1950-06-15","ownerDeathDate":"2025-07-01","beneficiaryBirthDate":"1971-06-15","beneficiaryClass":"non_edb"}`, "--db", liveDB, "--json", "ops", name)
	inlineOut := c.must(`{"accountType":"traditional","priorDecemberBalance":{"currency":"USD","amount":"316010.07"},"annualReturnBps":300,"ownerBirthDate":"1950-06-15","ownerDeathDate":"2025-07-01","beneficiaryBirthDate":"1971-06-15","beneficiaryClass":"non_edb"}`, "--db", db, "--json", "ops", name)
	if savedOut != inlineOut {
		t.Fatalf("saved household CLI output diverged from inline:\nsaved=%s\ninline=%s", savedOut, inlineOut)
	}

	// Structured invalid_input error with RFC 6901 field pointer.
	badOut, badErr := c.call(`{"accountType":"traditional","priorDecemberBalance":{"currency":"USD","amount":"100000.00"},"ownerBirthDate":"1960-06-15","ownerDeathDate":"2025-07-01","beneficiaryBirthDate":"1970-06-16","beneficiaryClass":"not_more_than_10_years_younger"}`, "--db", db, "--json", "ops", name)
	if badErr == nil {
		t.Fatalf("expected error for >10 years younger beneficiary, got: %s", badOut)
	}
	var errReply struct {
		OK    bool `json:"ok"`
		Error struct {
			Code    string `json:"code"`
			Pointer string `json:"pointer"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(badOut), &errReply); err != nil {
		t.Fatal(err)
	}
	if errReply.OK || errReply.Error.Code != "invalid_input" || errReply.Error.Pointer != "/beneficiaryBirthDate" {
		t.Fatalf("unexpected structured error: %s", badOut)
	}

	// TypeScript and Python generation work without opening DB.
	tsOut := c.must("", "--db", db, "ops", "typescript", name)
	if !strings.Contains(tsOut, "export type Request =") || !strings.Contains(tsOut, `"trust_beneficiary"`) || !strings.Contains(tsOut, `"minimum_only"`) {
		t.Fatalf("unexpected TypeScript output: %s", tsOut)
	}
	pyOut := c.must("", "--db", db, "ops", "python", name)
	if !strings.Contains(pyOut, "beneficiaryClass") || !strings.Contains(pyOut, "minimum_only") || !strings.Contains(pyOut, "pre_2020_death") {
		t.Fatalf("unexpected Python output: %s", pyOut)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("discovery/typegen created database: %v", err)
	}
}
