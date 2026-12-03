package validation

import (
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
)

func TestAdministratorScheduleEvidence(t *testing.T) {
	type obj = map[string]any
	date := func(d string) time.Time {
		v, err := time.Parse(time.DateOnly, d)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct {
		name, field string
		edit        func(obj, obj, *retirement.WorkplaceBeneficiaryCalendar)
	}{
		{"continue-original-ten", "", func(a, b obj, c *retirement.WorkplaceBeneficiaryCalendar) {}},
		{"no-reset-after-succession", ".deadlineYear", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) { s["deadlineYear"] = 2035.0 }},
		{"deadline-required", ".deadlineYear", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) { delete(s, "deadlineYear") }},
		{"source-death-required", ".priorBeneficiaryDeathDate", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) { delete(s, "priorBeneficiaryDeathDate") }},
		{"new-person", ".priorBeneficiaryId", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) { s["priorBeneficiaryId"] = "Sam" }},
		{"before-succession", ".receipt.date", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) { b["receipt"] = obj{"date": "2025-12-01"} }},
		{"successor-born-after-original-death", "", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) { c.RecipientBirth = date("2022-04-01") }},
		{"successor-unborn-at-transfer", ".priorBeneficiaryDeathDate", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) { c.RecipientBirth = date("2026-01-02") }},
		{"new-edb-period", "", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) {
			s["rule"] = "eligible_death_ten_year"
			s["triggerDate"] = "2025-12-15"
			s["deadlineYear"] = 2035.0
		}},
		{"multiple-successive-deaths-no-reset", ".deadlineYear", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) {
			s["rule"] = "eligible_death_ten_year"
			s["triggerDate"] = "2023-01-01"
			s["deadlineYear"] = 2035.0
		}},
		{"prior-trigger-required", ".triggerDate", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) { s["rule"] = "eligible_death_ten_year" }},
		{"prior-trigger-must-precede-succession", ".triggerDate", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) {
			s["rule"] = "eligible_death_ten_year"
			s["triggerDate"] = "2025-12-16"
		}},
		{"minor-clock", "", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) {
			s["rule"] = "child_majority_ten_year"
			s["triggerDate"] = "2023-05-10"
			s["deadlineYear"] = 2033.0
		}},
		{"spouse-before-commencement-substitution", "", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) {
			s["rule"] = "spouse_substitution_five_year"
			s["deadlineYear"] = 2030.0
		}},
		{"spouse-lifetime-before-commencement", "", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) {
			s["rule"] = "spouse_substitution_life_expectancy"
			delete(s, "deadlineYear")
		}},
		{"after-rbd-no-spousal-substitution", ".rule", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) {
			s["rule"] = "spouse_substitution_five_year"
			c.PlanAtDeath = "mixed_after_rbd"
		}},
		{"new-successor-needs-terminal-year", ".rule", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) {
			s["rule"] = "life_expectancy"
			delete(s, "deadlineYear")
		}},
		{"old-grandfathered-life", "", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) {
			c.Death = date("2017-05-01")
			s["rule"] = "life_expectancy"
			delete(s, "deadlineYear")
			s["priorBeneficiaryDeathDate"] = "2019-08-01"
		}},
		{"old-grandfathered-CARES-calendar", "", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) {
			c.Death = date("2019-01-01")
			s["rule"] = "original_five_year"
			s["deadlineYear"] = 2025.0
		}},
		{"direct-trust", "", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) {
			c.RecipientClass = "trust"
			s["taxRecipient"] = "fiduciary"
			c.RecipientBirth = c.ParticipantBirth
			delete(s, "priorBeneficiaryId")
			delete(s, "priorBeneficiaryDeathDate")
		}},
		{"trust-personal-returns", ".taxRecipient", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) { c.RecipientClass = "trust" }},
		{"trust-receiving-at-succession", "", func(s, b obj, c *retirement.WorkplaceBeneficiaryCalendar) {
			s["taxRecipient"] = "fiduciary"
			c.RecipientBirth = c.ParticipantBirth
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := obj{"taxRecipient": "individual", "rule": "original_ten_year", "deadlineYear": 2031.0, "priorBeneficiaryId": "First", "priorBeneficiaryDeathDate": "2025-12-15"}
			b := obj{"administratorSchedule": s, "participantId": "Pat"}
			c := retirement.WorkplaceBeneficiaryCalendar{ParticipantBirth: date("1960-01-01"), RecipientBirth: date("1990-01-01"), Death: date("2021-12-10"), RecipientClass: "successor", Election: "administrator_schedule", PlanAtDeath: "all_roth"}
			tc.edit(s, b, &c)
			err := validateAdministratorSchedule(obj{"ownerId": "Sam"}, b, &c, "account.beneficiary", 2026)
			if (tc.field == "" && err != nil) || (tc.field != "" && (err == nil || !strings.Contains(err.Error(), tc.field))) {
				t.Fatalf("field %q; got %v", tc.field, err)
			}
		})
	}
}

func TestTrustRetainedIncomeSeparateFilingUnit(t *testing.T) {
	b := map[string]any{"participantId": "Pat", "recipientClass": "trust", "administratorSchedule": map[string]any{"taxRecipient": "fiduciary"}}
	cfg := map[string]any{"accounts": []any{map[string]any{"ownerId": "Trust", "designatedRoth": map[string]any{"beneficiary": b}}}}
	if err := validateBeneficiaryPlanIdentities(cfg, map[string]any{"householdRmd": map[string]any{}}, "benefits"); err == nil || !strings.Contains(err.Error(), "fiduciary-specific") {
		t.Fatal(err)
	}
	cfg["accounts"] = append(cfg["accounts"].([]any), map[string]any{"ownerId": "Person"})
	if err := validateBeneficiaryPlanIdentities(cfg, map[string]any{}, "benefits"); err == nil || !strings.Contains(err.Error(), "separate projection") {
		t.Fatal(err)
	}
}

func TestFiduciaryNamesCannotTurnPersonalAssetsIntoTrustAssets(t *testing.T) {
	type obj = map[string]any
	for _, class := range []string{"estate", "trust", "successor"} {
		b := obj{"participantId": "Pat", "recipientClass": class}
		if class != "estate" {
			b["administratorSchedule"] = obj{"taxRecipient": "fiduciary"}
		}
		a := obj{"ownerId": "Entity", "designatedRoth": obj{"beneficiary": b}}
		for _, name := range []string{"Entity", "Someone else"} {
			cfg := obj{"accounts": []any{a, obj{"ownerId": name}}}
			if err := validateBeneficiaryPlanIdentities(cfg, obj{}, "benefits"); err == nil || !strings.Contains(err.Error(), "separate projection") {
				t.Fatalf("%s with %s: %v", class, name, err)
			}
		}
		sameEntity := obj{"ownerId": "Entity", "designatedRoth": obj{"beneficiary": obj{"participantId": "Other decedent", "recipientClass": "estate"}}}
		if err := validateBeneficiaryPlanIdentities(obj{"accounts": []any{a, sameEntity}}, obj{}, "benefits"); err != nil {
			t.Fatal(err)
		}
	}
}
