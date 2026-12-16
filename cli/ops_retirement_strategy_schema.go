package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

func init() {
	registerOperationSchema("compare-retirement-strategy", retirementStrategyContractSchema)
}

// Match the Go retirement strategy comparison operation's input modes (inline
// household or saved scenario with optional overrides), field bounds,
// controlled rule-basis and exclusion vocabularies, and status-dependent
// result schemas while keeping root properties visible for compact schemas and
// generated TypeScript/Python clients.
func retirementStrategyContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	exclusions := []string{
		"state_tax",
		"niit",
		"itemized_deductions",
		"irmaa_appeal",
		"early_withdrawal_penalty",
		"short_term_gains",
	}
	withdrawalOrders := []string{
		"taxable_first",
		"pretax_first",
		"pro_rata",
	}
	usStates := []string{
		"AL", "AK", "AZ", "AR", "CA", "CO", "CT", "DE", "DC", "FL",
		"GA", "HI", "ID", "IL", "IN", "IA", "KS", "KY", "LA", "ME",
		"MD", "MA", "MI", "MN", "MS", "MO", "MT", "NE", "NV", "NH",
		"NJ", "NM", "NY", "NC", "ND", "OH", "OK", "OR", "PA", "RI",
		"SC", "SD", "TN", "TX", "UT", "VT", "VA", "WA", "WV", "WI",
		"WY",
	}
	nonNegativeUSD := func() schema {
		return schema{"allOf": []schema{
			planwire.USDSchema(),
			{"properties": schema{"amount": schema{"type": "string", "pattern": `^([^-]|-0(\.0{1,2})?$)`}}},
		}}
	}
	dimeNonNegativeUSD := func() schema {
		return schema{"allOf": []schema{
			planwire.USDSchema(),
			{"properties": schema{"amount": schema{"type": "string", "pattern": `^((0|[1-9][0-9]*)(\.[0-9]0?)?|-0(\.00?)?)$`}}},
		}}
	}
	nonBlankString := func() schema {
		return schema{"type": "string", "minLength": 1, "pattern": `\S`}
	}
	applyMedicare := func(med schema) {
		medProps := med["properties"].(schema)
		enrollees := medProps["enrollees"].(schema)
		enrolleeProps := enrollees["items"].(schema)["properties"].(schema)
		enrolleeProps["personId"] = nonBlankString()
		enrolleeProps["startYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2199}
	}
	applyACA := func(aca schema) {
		acaProps := aca["properties"].(schema)
		acaProps["startYear"] = schema{"type": "integer", "minimum": 2026, "maximum": 2199}
		acaProps["endYear"] = schema{"type": "integer", "minimum": 2026, "maximum": 2199}
		acaProps["state"] = schema{"type": "string", "enum": usStates}
		acaProps["householdSize"] = schema{"type": "integer", "minimum": 1, "maximum": 20}
		acaProps["annualBenchmarkPremium"] = nonNegativeUSD()
		acaProps["annualEnrollmentPremium"] = nonNegativeUSD()
	}
	applyTerminalTaxRates := func(tr schema, isRequest bool) {
		trProps := tr["properties"].(schema)
		trProps["pretaxRateBps"] = schema{"type": "integer", "minimum": 0, "maximum": 5000}
		trProps["taxableGainRateBps"] = schema{"type": "integer", "minimum": 0, "maximum": 3000}
		if isRequest {
			delete(tr, "required")
		}
	}

	if request {
		fields["scenario"] = nonBlankString()
		fields["taxableBasis"] = nonNegativeUSD()
		fields["firstCalendarYear"] = schema{"type": "integer", "minimum": 2026, "maximum": 2199}
		fields["years"] = schema{"type": "integer", "minimum": 1, "maximum": 40}
		fields["inflationBps"] = schema{"type": "integer", "minimum": 0, "maximum": 1500}
		fields["healthcareInflationBps"] = schema{"type": "integer", "minimum": 0, "maximum": 1500}
		fields["irmaaIndexing"] = schema{"type": "string", "enum": []string{"projected_indexed", "frozen_2027"}}

		priorItem := fields["priorMagi"].(schema)["items"].(schema)
		priorProps := priorItem["properties"].(schema)
		priorProps["incomeYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2199}
		priorProps["magi"] = nonNegativeUSD()

		applyMedicare(fields["medicare"].(schema))
		applyACA(fields["aca"].(schema))
		applyTerminalTaxRates(fields["terminalTaxRates"].(schema), true)

		fields["requiredTaxTreatments"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       schema{"type": "string", "enum": exclusions},
		}

		hh := fields["household"].(schema)
		hhProps := hh["properties"].(schema)
		hhProps["filingStatus"] = schema{
			"type": "string",
			"enum": []string{
				"single",
				"married_joint",
				"married_separate",
				"head_of_household",
				"qualifying_surviving_spouse",
			},
		}
		hhProps["taxpayerBirthDates"] = schema{
			"type":     "array",
			"minItems": 1,
			"maxItems": 2,
			"items":    schema{"type": "string", "format": "date"},
		}
		hhProps["baseAnnualSpending"] = nonNegativeUSD()
		hhProps["otherOrdinaryIncome"] = nonNegativeUSD()
		hhProps["taxExemptInterest"] = nonNegativeUSD()
		hhProps["cash"] = nonNegativeUSD()
		hhProps["cashReturnBps"] = schema{"type": "integer", "minimum": -5000, "maximum": 3000}
		hhProps["taxable"] = nonNegativeUSD()
		hhProps["taxableBasis"] = nonNegativeUSD()
		hhProps["taxableReturnBps"] = schema{"type": "integer", "minimum": -5000, "maximum": 3000}

		pretax := hhProps["pretaxAccounts"].(schema)
		pretax["maxItems"] = 8
		pretaxProps := pretax["items"].(schema)["properties"].(schema)
		pretaxProps["id"] = nonBlankString()
		pretaxProps["birthYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2199}
		pretaxProps["priorDecemberBalance"] = nonNegativeUSD()
		pretaxProps["annualReturnBps"] = schema{"type": "integer", "minimum": -5000, "maximum": 3000}
		pretaxProps["soleSpouseBirthYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2238}

		hhProps["roth"] = nonNegativeUSD()
		hhProps["rothReturnBps"] = schema{"type": "integer", "minimum": -5000, "maximum": 3000}

		ssItem := hhProps["socialSecurity"].(schema)["items"].(schema)
		ssProps := ssItem["properties"].(schema)
		ssProps["id"] = nonBlankString()
		ssProps["annualBenefit"] = nonNegativeUSD()
		ssProps["startYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2199}
		ssProps["startMonth"] = schema{"type": "integer", "minimum": 1, "maximum": 12}
		ssProps["birthDate"] = schema{"type": "string", "format": "date"}
		ssProps["monthlyPia"] = dimeNonNegativeUSD()
		ssProps["claimAgeMonths"] = schema{"type": "integer", "minimum": 744, "maximum": 840}
		ssProps["colaBps"] = schema{"type": "integer", "minimum": 0, "maximum": 1500}
		ssItem["oneOf"] = []schema{
			{
				"required": []string{"id", "annualBenefit", "startYear"},
				"properties": schema{
					"birthDate":      false,
					"monthlyPia":     false,
					"claimAgeMonths": false,
				},
			},
			{
				"required": []string{"id", "birthDate", "monthlyPia", "claimAgeMonths"},
				"properties": schema{
					"annualBenefit": false,
					"startYear":     false,
					"startMonth":    false,
				},
			},
		}

		applyMedicare(hhProps["medicare"].(schema))
		applyACA(hhProps["aca"].(schema))

		strategies := fields["strategies"].(schema)
		strategies["minItems"] = 1
		strategies["maxItems"] = 8
		stratProps := strategies["items"].(schema)["properties"].(schema)
		stratProps["id"] = nonBlankString()
		stratProps["withdrawalOrder"] = schema{"type": "string", "enum": withdrawalOrders}

		rcProps := stratProps["rothConversion"].(schema)["properties"].(schema)
		rcProps["startYear"] = schema{"type": "integer", "minimum": 2026, "maximum": 2238}
		rcProps["endYear"] = schema{"type": "integer", "minimum": 2026, "maximum": 2238}
		rcProps["targetBracketRateBps"] = schema{"type": "integer", "enum": []int{1000, 1200, 2200, 2400, 3200, 3500}}
		rcProps["maxAnnualConversion"] = nonNegativeUSD()
		rcProps["avoidIrmaaTier"] = schema{"type": "integer", "minimum": 0, "maximum": 5}
		rcProps["conversionTaxSource"] = schema{"type": "string", "enum": []string{"outside", "withhold"}}

		ovProps := stratProps["socialSecurityOverrides"].(schema)["items"].(schema)["properties"].(schema)
		ovProps["beneficiaryId"] = nonBlankString()
		ovProps["claimAgeMonths"] = schema{"type": "integer", "minimum": 744, "maximum": 840}

		root["oneOf"] = []schema{
			{
				"required":   []string{"household", "firstCalendarYear", "years", "strategies"},
				"properties": schema{"scenario": false},
			},
			{
				"required":   []string{"scenario", "strategies"},
				"properties": schema{"household": false},
			},
		}
		return
	}

	fields["status"] = schema{"type": "string", "enum": []string{"complete", "insufficient_input", "unsupported"}}
	fields["rulesVersion"] = schema{"type": "string", "minLength": 1}
	fields["firstCalendarYear"] = schema{"type": "integer", "minimum": 2026, "maximum": 2199}
	fields["years"] = schema{"type": "integer", "minimum": 1, "maximum": 40}
	fields["baselineStrategyId"] = schema{"type": "string", "minLength": 1}
	fields["statutoryTaxYears"] = schema{"type": "array", "items": schema{"type": "integer", "minimum": 2026, "maximum": 2238}}
	fields["projectedTaxYears"] = schema{"type": "array", "items": schema{"type": "integer", "minimum": 2026, "maximum": 2238}}
	applyTerminalTaxRates(fields["terminalTaxRates"].(schema), false)
	fields["exclusions"] = schema{
		"type":        "array",
		"minItems":    1,
		"uniqueItems": true,
		"items":       schema{"type": "string", "enum": exclusions},
	}

	issueProps := fields["issues"].(schema)["items"].(schema)["properties"].(schema)
	issueProps["code"] = schema{"type": "string", "minLength": 1}
	issueProps["pointer"] = schema{"type": "string", "pattern": `^/`}
	issueProps["message"] = schema{"type": "string", "minLength": 1}

	stratItem := fields["strategies"].(schema)["items"].(schema)
	stratProps := stratItem["properties"].(schema)
	stratProps["id"] = schema{"type": "string", "minLength": 1}
	stratProps["withdrawalOrder"] = schema{"type": "string", "enum": withdrawalOrders}

	sumProps := stratProps["summary"].(schema)["properties"].(schema)
	sumProps["firstShortfallYear"] = schema{"type": "integer", "minimum": 2026, "maximum": 2238}
	sumProps["irmaaCliffYears"] = schema{"type": "integer", "minimum": 0, "maximum": 40}
	sumProps["acaCliffYears"] = schema{"type": "integer", "minimum": 0, "maximum": 40}

	yearsArr := stratProps["years"].(schema)
	yearsArr["minItems"] = 1
	yearsArr["maxItems"] = 40
	yearProps := yearsArr["items"].(schema)["properties"].(schema)
	yearProps["calendarYear"] = schema{"type": "integer", "minimum": 2026, "maximum": 2238}
	basisProps := yearProps["taxRuleBasis"].(schema)["properties"].(schema)
	basisProps["federalBrackets"] = schema{"type": "string", "enum": []string{"statutory", "projected_indexed"}}
	basisProps["seniorDeduction"] = schema{"type": "string", "enum": []string{"statutory_active", "statutory_sunset"}}
	basisProps["socialSecurity"] = schema{"type": "string", "enum": []string{"statutory_unindexed"}}
	basisProps["irmaa"] = schema{"type": "string", "enum": []string{"CMS_2026", "CMS_2027", "projected_indexed", "frozen_CMS_2027", "not_applicable"}}
	basisProps["aca"] = schema{"type": "string", "enum": []string{"statutory", "projected_indexed", "not_applicable"}}
	yearProps["rothConversionCapReason"] = schema{
		"type": "string",
		"enum": []string{"none", "bracket", "irmaa", "aca", "annual_cap", "affordability", "pretax_exhausted"},
	}
	yearProps["irmaaLookbackYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2238}
	yearProps["irmaaTier"] = schema{"type": "integer", "minimum": 0, "maximum": 5}

	root["oneOf"] = []schema{
		{
			"properties": schema{
				"status":     schema{"const": "complete"},
				"issues":     schema{"type": "array", "maxItems": 0},
				"strategies": schema{"type": "array", "minItems": 1, "maxItems": 8},
			},
			"required": []string{"status", "firstCalendarYear", "years", "baselineStrategyId", "issues", "strategies"},
		},
		{
			"properties": schema{
				"status":     schema{"enum": []string{"insufficient_input", "unsupported"}},
				"issues":     schema{"type": "array", "minItems": 1},
				"strategies": schema{"type": "array", "maxItems": 0},
			},
			"required": []string{"status", "issues", "strategies"},
		},
	}
}
