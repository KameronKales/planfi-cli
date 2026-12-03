package validation

import (
	"strings"
	"testing"
)

func TestInheritedWorkplaceInputBoundaries(t *testing.T) {
	type obj = map[string]any
	for _, tc := range []struct {
		name, field string
		edit        func(obj, obj, obj)
	}{
		{"ordinary", "", func(a, r, b obj) {}},
		{"death-after-statement", ".deathDate", func(a, r, b obj) { b["deathDate"] = "2026-01-01" }},
		{"missing-basis", ".designatedRoth", func(a, r, b obj) { delete(r, "openingBasis") }},
		{"contribution-after-death", ".firstContributionYear", func(a, r, b obj) { r["firstContributionYear"] = 2026.0 }},
		{"separate-inherited-asset", ".openingBalance", func(a, r, b obj) { a["openingBalance"] = 10001.0 }},
		{"wrong-owner", ".participantId", func(a, r, b obj) { b["participantId"] = "Recipient" }},
		{"date-before-death", ".participantBirthDate", func(a, r, b obj) { b["participantBirthDate"] = "2025-12-31" }},
		{"cash-before-beneficiary-birth", ".birthDate", func(a, r, b obj) { a["birthDate"] = "2026-01-02" }},
		{"payroll-into-beneficiary", ".employee", func(a, r, b obj) { a["events"] = []any{obj{"employee": 1.0}} }},
		{"owner-access", ".planAccess", func(a, r, b obj) { a["events"] = []any{obj{"rothCashPayout": obj{"planAccess": "separation"}}} }},
		{"estate-before-death-five-years", "", func(a, r, b obj) {
			a["birthDate"] = b["participantBirthDate"]
			b["recipientClass"] = "estate"
			b["election"] = "five_year"
		}},
		{"estate-cannot-use-ten-years", ".election", func(a, r, b obj) { a["birthDate"] = b["participantBirthDate"]; b["recipientClass"] = "estate" }},
		{"day-before-ten-year-cutoff", "", func(a, r, b obj) {
			a["birthDate"] = "1959-12-31"
			b["recipientClass"] = "within_ten_years"
			b["election"] = "life_expectancy"
		}},
		{"exact-ten-year-cutoff", "", func(a, r, b obj) {
			a["birthDate"] = "1960-01-01"
			b["recipientClass"] = "within_ten_years"
			b["election"] = "life_expectancy"
		}},
		{"day-after-ten-year-cutoff", ".recipientClass", func(a, r, b obj) {
			a["birthDate"] = "1960-01-02"
			b["recipientClass"] = "within_ten_years"
			b["election"] = "life_expectancy"
		}},
		{"minor-day-before-21", "", func(a, r, b obj) {
			a["birthDate"] = "2004-12-03"
			b["recipientClass"] = "minor_child"
			b["election"] = "life_expectancy"
		}},
		{"child-on-21st-birthday", ".recipientClass", func(a, r, b obj) {
			a["birthDate"] = "2004-12-02"
			b["recipientClass"] = "minor_child"
			b["election"] = "life_expectancy"
		}},
		{"post-rbd-estate", "", func(a, r, b obj) {
			a["birthDate"] = b["participantBirthDate"]
			b["recipientClass"] = "estate"
			b["planAtDeath"] = "mixed_after_rbd"
			b["election"] = "life_expectancy"
		}},
		{"post-rbd-estate-no-five-year-rule", ".election", func(a, r, b obj) {
			a["birthDate"] = b["participantBirthDate"]
			b["recipientClass"] = "estate"
			b["planAtDeath"] = "mixed_after_rbd"
			b["election"] = "five_year"
		}},
		{"positive-balance-after-deadline", ".deathDate", func(a, r, b obj) {
			a["birthDate"] = b["participantBirthDate"]
			b["deathDate"] = "2020-01-01"
			r["firstContributionYear"] = 2010.0
			b["recipientClass"] = "estate"
			b["election"] = "five_year"
		}},
		{"pre-2024-actual-rbd-required", ".requiredBeginningDate", func(a, r, b obj) {
			b["participantBirthDate"] = "1940-01-01"
			b["deathDate"] = "2023-01-01"
			r["firstContributionYear"] = 2010.0
		}},
		{"legacy-entirely-roth-after-rbd", "", func(a, r, b obj) {
			b["participantBirthDate"] = "1940-01-01"
			b["deathDate"] = "2023-01-01"
			r["firstContributionYear"] = 2010.0
			b["requiredBeginningDate"] = "2011-04-01"
		}},
		{"impossible-rbd", ".planAtDeath", func(a, r, b obj) { b["participantBirthDate"] = "1970-01-01"; b["planAtDeath"] = "mixed_after_rbd" }},
		{"scholarship-not-a-Roth-minimum", ".planAllocatedMinimums", func(a, r, b obj) { b["planAllocatedMinimums"] = []any{obj{"year": 2026.0, "amount": 20.0}} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := obj{"participantId": "Decedent", "participantBirthDate": "1950-01-01", "deathDate": "2025-12-02", "recipientClass": "individual", "planAtDeath": "all_roth", "election": "ten_year"}
			r := obj{"openingBalance": 10000.0, "openingBasis": 8000.0, "firstContributionYear": 2024.0, "beneficiary": b}
			a := obj{"birthDate": "1976-01-01", "ownerId": "Recipient", "openingBalance": 10000.0, "employment": "former"}
			tc.edit(a, r, b)
			err := validateWorkplaceBeneficiary(a, r, "account", 2026)
			if tc.field == "" && err != nil || tc.field != "" && (err == nil || !strings.Contains(err.Error(), tc.field)) {
				t.Fatalf("field %s, got %v", tc.field, err)
			}
		})
	}
}
