package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

func init() {
	registerOperationSchema("compare-healthcare-bridge", healthcareBridgeContractSchema)
}

// Match the Go healthcare bridge comparison operation's input modes (standalone
// inline JSON or saved household scenario with optional inline overrides),
// field bounds, controlled assumption/exclusion/warning vocabularies, and
// status-discriminated result fields.
func healthcareBridgeContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	exclusions := []string{
		"state_tax",
		"state_aca_subsidy",
		"enhanced_arpa_ira_subsidies",
		"medicaid_csr",
		"employer_affordability",
		"preferential_gains",
		"niit",
		"itemized_deductions",
		"senior_deductions",
		"couple_split_age_medicare",
		"advance_ptc_credits",
	}
	assumptions := []string{
		"no_advance_ptc_credits",
		"federal_standard_deduction_only",
		"cobra_premium_quoted_verbatim",
		"future_rules_frozen_2026",
		"split_age_couple_medicare_transition",
	}
	usStates := []string{
		"AL", "AK", "AZ", "AR", "CA", "CO", "CT", "DE", "DC", "FL",
		"GA", "HI", "ID", "IL", "IN", "IA", "KS", "KY", "LA", "ME",
		"MD", "MA", "MI", "MN", "MS", "MO", "MT", "NE", "NV", "NH",
		"NJ", "NM", "NY", "NC", "ND", "OH", "OK", "OR", "PA", "RI",
		"SC", "SD", "TN", "TX", "UT", "VT", "VA", "WA", "WV", "WI",
		"WY",
	}
	monthPattern := `^(19[0-9]{2}|20[0-9]{2}|21[0-9]{2})-(0[1-9]|1[0-2])$`
	nonNegativeUSD := func() schema {
		return schema{"allOf": []schema{
			planwire.USDSchema(),
			{"properties": schema{"amount": schema{"type": "string", "pattern": `^([^-]|-0(\.0{1,2})?$)`}}},
		}}
	}

	fields["coverageStartMonth"] = schema{"type": "string", "pattern": monthPattern}
	fields["medicareStartMonth"] = schema{"type": "string", "pattern": monthPattern}

	if request {
		fields["scenario"] = schema{"type": "string", "minLength": 1}
		fields["state"] = schema{"type": "string", "enum": usStates}
		fields["householdSize"] = schema{"type": "integer", "minimum": 1, "maximum": 20}
		fields["filingStatus"] = schema{"type": "string", "enum": []string{"single", "married_joint", "married_separate", "head_of_household"}}
		fields["ordinaryIncome"] = nonNegativeUSD()
		fields["additionalMagi"] = nonNegativeUSD()

		annualItem := fields["annualIncome"].(schema)["items"].(schema)
		annualProps := annualItem["properties"].(schema)
		annualProps["year"] = schema{"type": "integer", "minimum": 1900, "maximum": 2199}
		annualProps["ordinaryIncome"] = nonNegativeUSD()
		annualProps["additionalMagi"] = nonNegativeUSD()
		fields["annualIncome"].(schema)["maxItems"] = 16

		mpProps := fields["marketplace"].(schema)["properties"].(schema)
		mpProps["monthlyEnrollmentPremium"] = nonNegativeUSD()
		mpProps["monthlyBenchmarkPremium"] = nonNegativeUSD()
		mpProps["eligibility"] = schema{"type": "string", "enum": []string{"eligible_federal_coverage", "no_federal_credit"}}
		mpProps["annualPremiumInflationBps"] = schema{"type": "integer", "minimum": 0, "maximum": 2500}

		cobraProps := fields["cobra"].(schema)["properties"].(schema)
		cobraProps["monthlyPremium"] = nonNegativeUSD()
		cobraProps["months"] = schema{"type": "integer", "minimum": 1, "maximum": 36}

		stProps := fields["spouseTransition"].(schema)["properties"].(schema)
		stProps["firstMedicareStartMonth"] = schema{"type": "string", "pattern": monthPattern}
		postMPProps := stProps["postTransitionMarketplace"].(schema)["properties"].(schema)
		postMPProps["monthlyEnrollmentPremium"] = nonNegativeUSD()
		postMPProps["monthlyBenchmarkPremium"] = nonNegativeUSD()
		postMPProps["eligibility"] = schema{"type": "string", "enum": []string{"eligible_federal_coverage", "no_federal_credit"}}
		postMPProps["annualPremiumInflationBps"] = schema{"type": "integer", "minimum": 0, "maximum": 2500}
		postCobraProps := stProps["postTransitionCobra"].(schema)["properties"].(schema)
		postCobraProps["monthlyPremium"] = nonNegativeUSD()
		fields["spouseTransition"].(schema)["required"] = []string{"firstMedicareStartMonth", "postTransitionMarketplace"}

		cashProps := fields["cashFlow"].(schema)["properties"].(schema)
		cashProps["openingCash"] = nonNegativeUSD()
		cashProps["annualOtherSpending"] = nonNegativeUSD()

		fields["sensitivityYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2199}
		fields["magiDeltas"].(schema)["maxItems"] = 16
		fields["futureRulesPolicy"] = schema{"type": "string", "enum": []string{"freeze_2026"}}
		fields["requiredTreatments"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       schema{"type": "string", "enum": exclusions},
		}

		inlineRequired := []string{
			"coverageStartMonth",
			"medicareStartMonth",
			"state",
			"householdSize",
			"filingStatus",
			"ordinaryIncome",
			"marketplace",
		}
		root["oneOf"] = []schema{
			{
				"required":   inlineRequired,
				"properties": schema{"scenario": false},
			},
			{
				"required": []string{"scenario"},
			},
		}
		return
	}

	fields["status"] = schema{"type": "string", "enum": []string{"complete", "insufficient_input", "unsupported"}}
	fields["rulesVersion"] = schema{"type": "string", "minLength": 1}
	fields["bridgeMonths"] = schema{"type": "integer", "minimum": 1, "maximum": 180}
	fields["assumptions"] = schema{
		"type":        "array",
		"uniqueItems": true,
		"items":       schema{"type": "string", "enum": assumptions},
	}
	fields["exclusions"] = schema{
		"type":        "array",
		"minItems":    len(exclusions) - 1,
		"maxItems":    len(exclusions),
		"uniqueItems": true,
		"items":       schema{"type": "string", "enum": exclusions},
	}

	warnItem := fields["warnings"].(schema)["items"].(schema)
	warnProps := warnItem["properties"].(schema)
	warnProps["code"] = schema{"type": "string", "enum": []string{
		"cobra_truncated_at_medicare",
		"split_year_full_year_magi",
		"partial_year_full_year_magi_and_tax",
		"below_100_fpl_no_federal_credit",
	}}
	warnProps["strategy"] = schema{"type": "string", "enum": []string{"aca_immediate", "cobra_first"}}
	warnProps["year"] = schema{"type": "integer", "minimum": 1900, "maximum": 2250}

	stratItem := fields["strategies"].(schema)["items"].(schema)
	stratProps := stratItem["properties"].(schema)
	stratProps["kind"] = schema{"type": "string", "enum": []string{"aca_immediate", "cobra_first"}}
	yearItem := stratProps["years"].(schema)["items"].(schema)
	yearProps := yearItem["properties"].(schema)
	yearProps["ruleBasis"] = schema{"type": "string", "enum": []string{"enacted_2026", "frozen_2026_schedule"}}

	compProps := fields["comparison"].(schema)["properties"].(schema)
	compProps["lowerNetPremiumStrategy"] = schema{"type": "string", "enum": []string{"aca_immediate", "cobra_first", "tie"}}

	sensProps := fields["magiSensitivity"].(schema)["properties"].(schema)
	sensProps["ruleBasis"] = schema{"type": "string", "enum": []string{"enacted_2026", "frozen_2026_schedule"}}
	sensProps["incomeCharacter"] = schema{"type": "string", "enum": []string{"ordinary"}}
	threshArr := sensProps["fplThresholds"].(schema)
	threshArr["minItems"] = 7
	threshArr["maxItems"] = 7
	threshProps := threshArr["items"].(schema)["properties"].(schema)
	threshProps["status"] = schema{"type": "string", "enum": []string{"above_baseline", "at_baseline", "below_baseline"}}

	root["oneOf"] = []schema{
		{
			"properties": schema{
				"status":     schema{"const": "complete"},
				"issues":     schema{"type": "array", "maxItems": 0},
				"strategies": schema{"type": "array", "minItems": 1, "maxItems": 2},
			},
			"required": []string{"status", "issues", "strategies", "magiSensitivity"},
		},
		{
			"properties": schema{
				"status":          schema{"enum": []string{"insufficient_input", "unsupported"}},
				"issues":          schema{"type": "array", "minItems": 1},
				"strategies":      schema{"type": "array", "maxItems": 0},
				"comparison":      false,
				"magiSensitivity": false,
			},
			"required": []string{"status", "issues", "strategies"},
		},
	}
}
