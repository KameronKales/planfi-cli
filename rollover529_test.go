package engine

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

func Test529TransferAnniversaryAndRoom(t *testing.T) {
	h := History{}
	for _, tc := range []struct {
		name                 string
		changes              map[string]any
		ageEligible          bool
		rows                 []any
		now, total, room, fv float64
	}{
		{"yesterday", nil, false, []any{0., 7500.}, 0, 7500, 27500, 8250},
		{"anniversary", map[string]any{"firstTransferDate": "2026-07-01"}, true, []any{7500., 4500.}, 7500, 12000, 23000, 14025},
		{"prior-cap", map[string]any{"firstTransferDate": "2026-07-01", "priorLifetimeRollovers": 34500}, true, []any{500.}, 500, 500, 0, 605},
		{"last-cent", map[string]any{"firstTransferDate": "2026-07-01", "priorLifetimeRollovers": 34999.99}, true, []any{0.01}, 0.01, 0.01, 0, .0121},
		{"published-four-transfers", map[string]any{"firstTransferDate": "2026-07-01", "leftover529Balance": 30000, "beneficiaryAge": 22, "rothGrowthRate": 0, "rollYears": 4, "yearsToRetirement": 4}, true, []any{7500., 7500., 7500., 7500.}, 7500, 30000, 5000, 30000},
		{"post-retirement", map[string]any{"accountOpenedOn": "2013-07-01", "rollYears": 4, "yearsToRetirement": 1}, false, []any{0., 0., 0., 7500.}, 0, 7500, 27500, 0},
		{"used-cap", map[string]any{"firstTransferDate": "2026-07-01", "priorLifetimeRollovers": 35000}, true, []any{}, 0, 0, 0, 0},
		{"catchup", map[string]any{"firstTransferDate": "2026-07-01", "beneficiaryAge": 50, "rollYears": 1}, true, []any{8600.}, 8600, 8600, 26400, 10406},
		{"annual-room", map[string]any{"firstTransferDate": "2026-07-01", "priorLifetimeRollovers": 5000, "priorRolloversThisYear": 1000, "beneficiaryRothContributionsThisYear": 1000, "beneficiaryTraditionalContributionsThisYear": 1500}, true, []any{4000., 7500.}, 4000, 11500, 18500, 13090},
		{"recent-gains", map[string]any{"firstTransferDate": "2026-07-01", "recentContributions5yr": 5000, "recentContributionEarnings5yr": 3000}, true, []any{4000.}, 4000, 4000, 31000, 4840},
		{"recent-loss", map[string]any{"firstTransferDate": "2026-07-01", "recentContributions5yr": 6000, "recentContributionEarnings5yr": -2000}, true, []any{7500., 500.}, 7500, 8000, 27000, 9625},
		{"no-earned-income", map[string]any{"firstTransferDate": "2026-07-01", "beneficiaryEarnedIncome": 0}, true, []any{0., 0.}, 0, 0, 35000, 0},
		{"single-year-before-anniversary", map[string]any{"firstTransferDate": "2026-06-30", "rollYears": 1, "yearsToRetirement": 0}, false, []any{0.}, 0, 0, 35000, 0},
		{"single-year-on-anniversary", map[string]any{"firstTransferDate": "2026-07-01", "rollYears": 1, "yearsToRetirement": 0}, true, []any{7500.}, 7500, 7500, 27500, 7500},
		{"single-year-last-cent", map[string]any{"firstTransferDate": "2026-07-01", "priorLifetimeRollovers": 34999.99, "rollYears": 1, "yearsToRetirement": 0}, true, []any{0.01}, 0.01, 0.01, 0, 0.01},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := map[string]any{"mode": "rollover", "accountOpenedOn": "2011-07-01", "firstTransferDate": "2026-06-30", "leftover529Balance": 12000, "beneficiaryEarnedIncome": 10000, "rollYears": 2, "yearsToRetirement": 2, "rothGrowthRate": 0.1}
			for k, v := range tc.changes {
				q[k] = v
			}
			b, _ := json.Marshal(q)
			result, err := h.Calculate("account-529-optimization", b)
			if err != nil {
				t.Fatal(err)
			}
			report := result.(map[string]any)
			if tc.name == "last-cent" && !strings.Contains(report["headline"].(string), "$0.01") {
				t.Fatalf("final cent missing from headline: %s", report["headline"])
			}
			got := report["rollover"].(map[string]any)
			if got["eligibleNow"] != tc.ageEligible || !reflect.DeepEqual(got["perYearRollover"], tc.rows) || got["availableNow"] != tc.now || got["totalRolledOver"] != tc.total || got["lifetimeCapRemaining"] != tc.room || math.Abs(got["projectedRothValueAtRetirement"].(float64)-tc.fv) > 0.000001 {
				t.Fatalf("unexpected rollover schedule: %+v", got)
			}
		})
	}
}

func Test529InvalidTransferEvidence(t *testing.T) {
	for _, tc := range []struct{ body, field string }{
		{`{"firstTransferDate":"2026-06-30"}`, "accountOpenedOn"},
		{`{"accountOpenedOn":"2011-07-01"}`, "firstTransferDate"},
		{`{"accountOpenedOn":"2011-07-01","firstTransferDate":"2026-02-30"}`, "firstTransferDate"},
		{`{"accountOpenedOn":"2011-07-01","firstTransferDate":"2025-07-01"}`, "firstTransferDate"},
		{`{"accountOpenedOn":"2011-07-01","firstTransferDate":"2026-06-30","accountOpenYears":15}`, "accountOpenYears"},
		{`{"priorLifetimeRollovers":35000.01}`, "priorLifetimeRollovers"},
		{`{"priorLifetimeRollovers":500,"priorRolloversThisYear":500.01}`, "priorRolloversThisYear"},
		{`{"recentContributions5yr":200,"recentContributionEarnings5yr":-200.01}`, "recentContributionEarnings5yr"},
	} {
		_, err := (History{}).Calculate("account-529-optimization", json.RawMessage(tc.body))
		if err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%s: got %v", tc.body, err)
		}
	}
}

func Test529SuperfundingRegression(t *testing.T) {
	result, err := (History{}).Calculate("account-529-optimization", json.RawMessage(`{"mode":"superfunding","taxYear":2026,"giftPerDonor":100000,"married":true,"beneficiaryCount":2,"superfundGrowthRate":0,"yearsUntilCollege":10}`))
	if err != nil {
		t.Fatal(err)
	}
	report := result.(map[string]any)
	sf := report["superfunding"].(map[string]any)
	if sf["annualExclusion"] != 19000. || sf["fiveYearMaxPerDonor"] != 95000. || sf["fiveYearMaxPerBeneficiary"] != 190000. || sf["giftTaxFreeAmount"] != 380000. || sf["taxableGiftOverage"] != 10000. || sf["perYearReportedGift"] != 38000. || sf["valueAtCollege"] != 380000. {
		t.Fatalf("unexpected superfunding result: %+v", sf)
	}
}
