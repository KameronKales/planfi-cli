package cli_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestAdvancedPlanAcrossGoCLIAndSavedHousehold(t *testing.T) {
	payload, err := os.ReadFile("../examples/advanced-plan.json")
	if err != nil {
		t.Fatal(err)
	}
	var request struct {
		Plan   planning.Plan
		Months int
	}
	if err := json.Unmarshal(payload, &request); err != nil {
		t.Fatal(err)
	}
	result, err := planning.Forecast(t.Context(), request.Plan, request.Months)
	if err != nil {
		t.Fatal(err)
	}
	// Opening: 10,000 stocks + 5,000 cash + 200,000 home - 12,000 mortgage - 1,200 loan.
	// Month 1: spend 1,000 including scheduled payments, receive 500.25 pension,
	// and retire 100 of principal on each loan.
	if result[0].NetWorth.String() != "201800.00" || result[1].NetWorth.String() != "201500.25" {
		t.Fatal(result[:2])
	}
	var rows []planning.MonthBalance
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "household.sqlite")
	if err := json.Unmarshal(mustCommand(t, cfg, db, string(payload), "ops", "forecast"), &rows); err != nil || !reflect.DeepEqual(rows, result) {
		t.Fatal(rows, err)
	}
	body, err := json.Marshal(map[string]any{"scenario": "advanced", "plan": request.Plan})
	if err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, string(body), "ops", "create-scenario")
	if err := json.Unmarshal(mustCommand(t, cfg, db, `{"scenario":"advanced","months":12}`, "ops", "saved-forecast"), &rows); err != nil || !reflect.DeepEqual(result, rows) {
		t.Fatal(rows, err)
	}
	// Paying off the mortgage leaves no debt and preserves cent precision.
	request.Plan.RealEstate[0].Mortgage.Principal = planning.USDFromCents(0)
	request.Plan.RealEstate[0].InitialValue = planning.USDFromCents(20000007)
	rows, err = planning.Forecast(t.Context(), request.Plan, 1)
	if err != nil || rows[0].NetWorth.String() != "213800.07" {
		t.Fatal(rows, err)
	}
	for _, item := range []struct{ old, new string }{
		{`"500.25"`, `"500.251"`}, {`"years": 10`, `"years": 0`},
		{`"pensionCola": 0`, `"pensionCola": null`}, {`"rate": 0`, `"rate": 0, "unknown": 3`},
		{`"200000.00"`, `"9007199254740992.01"`},
	} {
		r, err := command(t, cfg, db, strings.Replace(string(payload), item.old, item.new, 1), "ops", "forecast")
		if !errors.Is(err, planning.ErrInvalidInput) || r.Error == nil || r.Error.Code != "invalid_input" {
			t.Errorf("%q: %v %+v", item.new, err, r)
		}
	}
}
