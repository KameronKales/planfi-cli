package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestJointLifeRMDForecastAndReplay(t *testing.T) {
	c := isolatedCLI(t)
	raw, err := os.ReadFile("../../examples/joint-life-rmd.json")
	if err != nil {
		t.Fatal(err)
	}
	var request struct {
		Plan   planning.Plan `json:"plan"`
		Months int           `json:"months"`
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		t.Fatal(err)
	}
	accounts := request.Plan.HouseholdRMD.Accounts
	lastYear := planning.Integer(2026)
	accounts[0].Beneficiary.ThroughYear = &lastYear
	second := accounts[0]
	id := "other-ira"
	second.ID = &id
	second.Beneficiary = &planning.RMDBeneficiary{Designation: planning.RMDBeneficiaryDesignationNotSoleSpouse}
	request.Plan.HouseholdRMD.Accounts = append(accounts, second)
	request.Plan.HouseholdRMD.OtherOrdinaryIncome = planning.USDFromCents(10000000)
	rows, err := planning.Forecast(t.Context(), request.Plan, request.Months)
	if err != nil {
		t.Fatal(err)
	}
	marshal := func(input any) string {
		b, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var cliRows []planning.MonthBalance
	if err := json.Unmarshal(operationResult(t, c, marshal(request), "ops", "forecast"), &cliRows); err != nil {
		t.Fatal(err)
	}
	for i, row := range rows {
		if !row.Equal(cliRows[i]) {
			t.Fatalf("Go and CLI disagree in month %d", i)
		}
	}
	january := rows[1].RMD
	if a, b := january.Accounts[0].Determination, january.Accounts[1].Determination; a.Table != "II" || a.Divisor != 28.3 || a.RequiredGross.Cents() != 1000000 || b.Table != "III" || b.Divisor != 24.6 || b.RequiredGross.Cents() != 1150407 {
		t.Fatalf("January accounts %+v %+v", a, b)
	}
	if january.Gross.Cents() != 2150407 || january.FederalTax.Cents() != 258049 || rows[1].Cash.Cents() != 1892358 || january.AccountBalance.Cents() != 54449593 {
		t.Fatalf("mixed accounts and incremental tax: %+v", january)
	}
	if d := rows[13].RMD.Accounts[0].Determination; d.Table != "III" || d.BeneficiaryAssumption != "not_sole_spouse" || d.Divisor != 23.7 {
		t.Fatalf("post-election determination: %+v", d)
	}
	operationResult(t, c, marshal(map[string]any{"scenario": "ira", "plan": request.Plan}), "ops", "create-scenario")
	receipt := operationResult(t, c, `{"scenario":"ira","months":13}`, "ops", "saved-forecast-receipt")
	var replay []planning.MonthBalance
	if err := json.Unmarshal(operationResult(t, c, string(receipt), "ops", "replay-forecast"), &replay); err != nil {
		t.Fatal(err)
	}
	if len(replay) != len(rows) {
		t.Fatal("wrong replay horizon")
	}
	for i, row := range rows {
		if !replay[i].Equal(row) {
			t.Fatalf("replay differs in month %d", i)
		}
	}
}

func TestJointLifeRMDStandalone(t *testing.T) {
	c := isolatedCLI(t)
	for _, tc := range []struct {
		birth, table      string
		divisor, required float64
	}{
		{"1966-12-31", "II", 28.3, 10000}, {"1962-01-01", "II", 25.3, 11185.77}, {"1961-12-31", "III", 24.6, 11504.07},
	} {
		input := `{"traditionalBalance":283000,"currentAge":75,"birthYear":1951,"lifeExpectancy":76,"taxYear":2026,"ownerId":"owner","beneficiary":{"designation":"sole_spouse","spouseId":"spouse","spouseBirthDate":"` + tc.birth + `","throughYear":2026}}`
		var got struct {
			Schedule []struct {
				Table    string
				Divisor  float64
				Required float64 `json:"required_gross"`
			}
		}
		if err := json.Unmarshal(operationResult(t, c, input, "invest", "calculate", "rmd-projection", "-"), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Schedule) != 2 || got.Schedule[0].Table != tc.table || got.Schedule[0].Divisor != tc.divisor || got.Schedule[0].Required != tc.required || got.Schedule[1].Table != "III" {
			t.Fatalf("%s: %+v", tc.birth, got)
		}
	}
}

func TestJointLifeRMDRejectsInvalidElections(t *testing.T) {
	c := isolatedCLI(t)
	raw, err := os.ReadFile("../../examples/joint-life-rmd.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path string
		change     func(map[string]any, map[string]any, map[string]any)
	}{
		{"bad date", "beneficiary/spouseBirthDate", func(_, _, b map[string]any) { b["spouseBirthDate"] = "1966-02-30" }},
		{"future birth", "beneficiary/spouseBirthDate", func(_, _, b map[string]any) { b["spouseBirthDate"] = "2030-01-01" }},
		{"missing spouse", "beneficiary/spouseId", func(_, _, b map[string]any) { delete(b, "spouseId") }},
		{"invalid designation", "beneficiary/designation", func(_, _, b map[string]any) { b["designation"] = "some_relative" }},
		{"self", "beneficiary/spouseId", func(_, a, b map[string]any) { b["spouseId"] = a["ownerId"] }},
		{"uncertain owner", "ownerId", func(_, a, _ map[string]any) { delete(a, "ownerId") }},
		{"contradictory designation", "beneficiary/spouseId", func(_, _, b map[string]any) { b["designation"] = "not_sole_spouse" }},
		{"before first year", "beneficiary/throughYear", func(_, _, b map[string]any) { b["throughYear"] = 2025 }},
		{"conflicting spouse birthday", "1/beneficiary/spouseBirthDate", func(r, a, b map[string]any) {
			r["accounts"] = []any{a, map[string]any{"annualReturn": 0, "birthYear": 1951, "priorDecemberBalance": a["priorDecemberBalance"], "ownerId": a["ownerId"], "beneficiary": map[string]any{"designation": "sole_spouse", "spouseId": b["spouseId"], "spouseBirthDate": "1965-12-01"}}}
		}},
		{"spouse is another IRA owner with different birth year", "beneficiary/spouseBirthDate", func(r, a, b map[string]any) {
			r["accounts"] = []any{a, map[string]any{"annualReturn": 0, "birthYear": 1965, "priorDecemberBalance": a["priorDecemberBalance"], "ownerId": b["spouseId"]}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input map[string]any
			if err := json.Unmarshal(raw, &input); err != nil {
				t.Fatal(err)
			}
			r := input["plan"].(map[string]any)["householdRmd"].(map[string]any)
			a := r["accounts"].([]any)[0].(map[string]any)
			tc.change(r, a, a["beneficiary"].(map[string]any))
			body, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			output, err := c.call(string(body), "--json", "ops", "forecast")
			if err == nil {
				t.Fatal("accepted contradictory or unsupported election")
			}
			var problem struct {
				Error struct{ Pointer, Message string }
			}
			if err := json.Unmarshal([]byte(output), &problem); err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(problem.Error.Pointer, "/"+tc.path) {
				t.Fatalf("wanted path %s: %s", tc.path, output)
			}
		})
	}
}

func TestJointLifeRMDModeledDeath(t *testing.T) {
	raw, err := os.ReadFile("../../examples/joint-life-rmd.json")
	if err != nil {
		t.Fatal(err)
	}
	var input struct{ Plan planning.Plan }
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	owner, spouse := "Owner", "Spouse"
	input.Plan.Earners = []planning.Earner{{ID: &owner, Age: 75}, {ID: &spouse, Age: 60}}
	input.Plan.LifeEvents = []planning.LifeEvent{{Type: planning.LifeEventsTypeKindEarnerDeath, EarnerIndex: 1, Year: 0.5}}
	_, err = planning.Forecast(t.Context(), input.Plan, 13)
	if err == nil || !strings.Contains(err.Error(), "beneficiary.throughYear") {
		t.Fatalf("unconfirmed last year: %v", err)
	}
	until := planning.Integer(2026)
	input.Plan.HouseholdRMD.Accounts[0].Beneficiary.ThroughYear = &until
	rows, err := planning.Forecast(t.Context(), input.Plan, 13)
	if err != nil {
		t.Fatal(err)
	}
	if rows[1].RMD.Accounts[0].Determination.Table != "II" || rows[13].RMD.Accounts[0].Determination.Table != "III" {
		t.Fatal("wrong year of change")
	}
	input.Plan.LifeEvents[0].EarnerIndex = 0
	_, err = planning.Forecast(t.Context(), input.Plan, 13)
	if err == nil || !strings.Contains(err.Error(), "inherited accounts") {
		t.Fatalf("owner death: %v", err)
	}
}
