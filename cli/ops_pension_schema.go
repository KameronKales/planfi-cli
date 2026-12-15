package cli

import "github.com/KameronKales/planfi-cli/planning"

func init() {
	registerOperationSchema("compare-pension-elections", pensionElectionContractSchema)
}

// Match the Go pension election comparison operation's calendar, age, rate, and
// option bounds, fail-closed specialCircumstances codes, nullable integer
// metrics, status-discriminated result fields, and Plan forecastInputs export.
func pensionElectionContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)

	specialCircumstances := []string{
		"period_certain_guarantee",
		"pop_up_provision",
		"non_spousal_beneficiary",
		"after_tax_pension_basis",
		"sepp_72t_schedule",
		"pbgc_guarantee_cap",
		"qdro_benefit_split",
		"qualifying_surviving_spouse",
		"segment_rate_417e_recalculation",
	}
	exclusionCodes := []string{
		"state_tax",
		"itemized_deductions",
		"social_security_and_irmaa_interaction",
		"unisex_independent_mortality",
		"credit_and_pbgc_risk",
	}
	filingStatuses := []string{"single", "married_joint"}
	optionKinds := []string{
		planning.PensionOptionKindAnnuity,
		planning.PensionOptionKindLumpSumIRARollover,
		planning.PensionOptionKindLumpSumTaxableCashOut,
	}
	unavailableReasons := []string{
		"selected_option_not_found",
		"amount_exceeds_forecast_precision",
		"pension_start_age_out_of_range",
		"household_not_representable",
		"lump_sum_missing",
		"taxable_cashout_not_representable",
		"option_not_representable",
	}

	nonNegUSDAmount := schema{"type": "string", "pattern": `^((0|[1-9][0-9]*)(\.[0-9]{1,2})?|-0(\.0{1,2})?)$`}
	posUSDAmount := schema{"type": "string", "pattern": `^(([1-9][0-9]*)(\.[0-9]{1,2})?|0\.(0[1-9]|[1-9][0-9]?))$`}
	dateField := func() schema { return schema{"type": "string", "format": "date"} }
	trimmedString := func(maxLen int) schema {
		return schema{"type": "string", "minLength": 1, "maxLength": maxLen, "pattern": `^\S(?:.*\S)?$`}
	}
	nullable := func(inner schema) schema {
		return schema{"oneOf": []schema{inner, {"type": "null"}}}
	}

	if request {
		fields["commencementYear"] = schema{"type": "integer", "minimum": 2026, "maximum": 2100}

		primaryProps := fields["primary"].(schema)["properties"].(schema)
		primaryProps["birthDate"] = dateField()
		primaryProps["deathAge"] = schema{"type": "integer", "minimum": 40, "maximum": 120}

		spouseProps := fields["spouse"].(schema)["properties"].(schema)
		spouseProps["birthDate"] = dateField()
		spouseProps["deathAge"] = schema{"type": "integer", "minimum": 18, "maximum": 120}

		options := fields["options"].(schema)
		options["minItems"] = 1
		options["maxItems"] = 8
		optProps := options["items"].(schema)["properties"].(schema)
		optProps["id"] = schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": 64,
			"pattern":   `^\S(?:.*\S)?$`,
			"not":       schema{"pattern": `^(lump_sum_ira_rollover|lump_sum_taxable_cashout)$`},
		}
		optProps["label"] = trimmedString(120)
		optProps["monthlyBenefit"].(schema)["properties"].(schema)["amount"] = posUSDAmount
		optProps["survivorPctBps"] = schema{"type": "integer", "minimum": 0, "maximum": 10000, "default": 0}
		optProps["colaBps"] = schema{"type": "integer", "minimum": 0, "maximum": 1000, "default": 0}

		fields["lumpSum"].(schema)["properties"].(schema)["amount"] = posUSDAmount
		fields["includeTaxableCashOut"] = schema{"type": "boolean", "default": false}
		fields["separatedAtOrAfterAge55"] = schema{"type": "boolean", "default": false}
		fields["benchmarkOptionId"] = trimmedString(64)

		pairs := fields["longevityPairs"].(schema)
		pairs["minItems"] = 1
		pairs["maxItems"] = 25
		pairs["uniqueItems"] = true
		pairProps := pairs["items"].(schema)["properties"].(schema)
		pairProps["primaryDeathAge"] = schema{"type": "integer", "minimum": 40, "maximum": 120}
		pairProps["spouseDeathAge"] = schema{"type": "integer", "minimum": 18, "maximum": 120}

		fields["annualReturnBps"] = schema{"type": "integer", "minimum": 0, "maximum": 2000, "default": 500}
		fields["discountRateBps"] = schema{"type": "integer", "minimum": 0, "maximum": 2000, "default": 400}
		fields["inflationBps"] = schema{"type": "integer", "minimum": 0, "maximum": 1000, "default": 0}
		fields["terminalPretaxTaxRateBps"] = schema{"type": "integer", "minimum": 0, "maximum": 5000, "default": 2200}

		fields["otherOrdinaryIncome"].(schema)["properties"].(schema)["amount"] = nonNegUSDAmount
		fields["survivorOtherOrdinaryIncome"].(schema)["properties"].(schema)["amount"] = nonNegUSDAmount
		fields["otherOrdinaryIncomeIndexed"] = schema{"type": "boolean", "default": false}
		fields["includeYearlySchedule"] = schema{"type": "boolean", "default": false}

		fields["specialCircumstances"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       schema{"type": "string", "enum": specialCircumstances},
		}

		// Cross-field constraints without altering the flat TypeScript/Python Request type.
		root["if"] = schema{"required": []string{"spouse"}}
		root["then"] = schema{
			"properties": schema{
				"longevityPairs": schema{
					"items": schema{"required": []string{"spouseDeathAge"}},
				},
			},
		}
		root["else"] = schema{
			"properties": schema{
				"survivorOtherOrdinaryIncome": false,
				"options": schema{
					"items": schema{
						"properties": schema{
							"survivorPctBps": schema{"const": 0},
						},
					},
				},
				"longevityPairs": schema{
					"items": schema{
						"properties": schema{
							"spouseDeathAge": false,
						},
					},
				},
			},
		}
		root["dependentSchemas"] = schema{
			"includeTaxableCashOut": schema{
				"if":   schema{"properties": schema{"includeTaxableCashOut": schema{"const": true}}},
				"then": schema{"required": []string{"lumpSum"}},
			},
		}
		return
	}

	rulesProps := fields["ruleSummary"].(schema)["properties"].(schema)
	rulesProps["commencementYear"] = schema{"type": "integer", "minimum": 2026, "maximum": 2100}
	rulesProps["primaryCommencementAge"] = schema{"type": "integer", "minimum": 40, "maximum": 100}
	rulesProps["spouseCommencementAge"] = schema{"type": "integer", "minimum": 18, "maximum": 100}
	rulesProps["initialFilingStatus"] = schema{"type": "string", "enum": filingStatuses}
	rulesProps["primaryRmdStartAge"] = schema{"type": "integer", "minimum": 73, "maximum": 75}
	rulesProps["spouseRmdStartAge"] = schema{"type": "integer", "minimum": 73, "maximum": 75}
	rulesProps["annualReturnBps"] = schema{"type": "integer", "minimum": 0, "maximum": 2000}
	rulesProps["discountRateBps"] = schema{"type": "integer", "minimum": 0, "maximum": 2000}
	rulesProps["inflationBps"] = schema{"type": "integer", "minimum": 0, "maximum": 1000}
	rulesProps["terminalPretaxTaxRateBps"] = schema{"type": "integer", "minimum": 0, "maximum": 5000}
	rulesProps["benchmarkOptionId"] = schema{"type": "string", "minLength": 1, "maxLength": 64}
	rulesProps["mortalityTable"] = schema{"type": "string", "minLength": 1}
	rulesProps["rulesVersion"] = schema{"type": "string", "minLength": 1}

	actuarial := fields["actuarialSummary"].(schema)
	actuarial["minItems"] = 1
	actuarial["maxItems"] = 8
	actProps := actuarial["items"].(schema)["properties"].(schema)
	actProps["optionId"] = schema{"type": "string", "minLength": 1, "maxLength": 64}
	actProps["label"] = schema{"type": "string", "minLength": 1, "maxLength": 120}
	actProps["survivorPctBps"] = schema{"type": "integer", "minimum": 0, "maximum": 10000}
	actProps["colaBps"] = schema{"type": "integer", "minimum": 0, "maximum": 1000}
	actProps["actuarialMoneysWorthBps"] = schema{"type": "integer", "minimum": 0}

	refineCell := func(cell schema) {
		cellProps := cell["properties"].(schema)
		cellProps["primaryDeathAge"] = schema{"type": "integer", "minimum": 40, "maximum": 120}
		cellProps["spouseDeathAge"] = schema{"type": "integer", "minimum": 18, "maximum": 120}
		cellProps["primaryDeathYear"] = schema{"type": "integer", "minimum": 2026}
		cellProps["spouseDeathYear"] = schema{"type": "integer", "minimum": 2026}
		cellProps["finalCalendarYear"] = schema{"type": "integer", "minimum": 2026}
		cellProps["widowTaxTransitionYear"] = schema{"type": "integer", "minimum": 2027}
		cellProps["bestOptionId"] = schema{"type": "string", "minLength": 1, "maxLength": 64}

		opts := cellProps["options"].(schema)
		opts["minItems"] = 1
		opts["maxItems"] = 10
		optProps := opts["items"].(schema)["properties"].(schema)
		optProps["optionId"] = schema{"type": "string", "minLength": 1, "maxLength": 64}
		optProps["kind"] = schema{"type": "string", "enum": optionKinds}
		optProps["label"] = schema{"type": "string", "minLength": 1, "maxLength": 120}
		optProps["survivorPctBps"] = schema{"type": "integer", "minimum": 0, "maximum": 10000}
		optProps["colaBps"] = schema{"type": "integer", "minimum": 0, "maximum": 1000}

		lscProps := optProps["lumpSumComparison"].(schema)["properties"].(schema)
		lscProps["preTaxImpliedIrrBps"] = nullable(schema{"type": "integer", "minimum": -9999, "maximum": 100000})
		lscProps["iraReplicationReturnBps"] = nullable(schema{"type": "integer", "minimum": -9999, "maximum": 100000})
		lscProps["cumulativePreTaxBreakEvenAge"] = nullable(schema{"type": "integer", "minimum": 40})
		lscProps["lumpSumDepletionAge"] = nullable(schema{"type": "integer", "minimum": 40})
		lscProps["lumpSumDepletionYear"] = nullable(schema{"type": "integer", "minimum": 2026})

		beProps := optProps["breakEvenVsSingleLife"].(schema)["properties"].(schema)
		beProps["referenceOptionId"] = schema{"type": "string", "minLength": 1, "maxLength": 64}
		beProps["calendarYear"] = nullable(schema{"type": "integer", "minimum": 2026})
		beProps["survivorAge"] = nullable(schema{"type": "integer", "minimum": 18})

		rows := optProps["yearlyRows"].(schema)
		rows["minItems"] = 1
		rowProps := rows["items"].(schema)["properties"].(schema)
		rowProps["calendarYear"] = schema{"type": "integer", "minimum": 2026}
		rowProps["primaryAge"] = schema{"type": "integer", "minimum": 40}
		rowProps["spouseAge"] = schema{"type": "integer", "minimum": 18}
		rowProps["filingStatus"] = schema{"type": "string", "enum": filingStatuses}
		rowProps["eligibleSeniors"] = schema{"type": "integer", "minimum": 0, "maximum": 2}
	}

	refineCell(fields["baseline"].(schema))
	refineCell(fields["longevityMatrix"].(schema)["items"].(schema))

	export := fields["forecastInputs"].(schema)
	exportProps := export["properties"].(schema)
	exportProps["status"] = schema{"type": "string", "enum": []string{"available", "unavailable"}}
	exportProps["reason"] = schema{"type": "string", "enum": unavailableReasons}
	exportProps["selectedOptionId"] = schema{"type": "string", "minLength": 1, "maxLength": 64}
	exportProps["earners"].(schema)["minItems"] = 1
	exportProps["earners"].(schema)["maxItems"] = 2
	exportProps["lifeEvents"].(schema)["minItems"] = 1
	exportProps["lifeEvents"].(schema)["maxItems"] = 2
	export["oneOf"] = []schema{
		{
			"properties": schema{
				"status":                    schema{"const": "available"},
				"reason":                    false,
				"lumpSumRolloverIraBalance": false,
			},
			"required": []string{"status", "selectedOptionId", "earners", "guaranteedIncome", "lifeEvents"},
		},
		{
			"properties": schema{
				"status":           schema{"const": "available"},
				"reason":           false,
				"guaranteedIncome": false,
			},
			"required": []string{"status", "selectedOptionId", "earners", "lumpSumRolloverIraBalance", "lifeEvents"},
		},
		{
			"properties": schema{
				"status":                    schema{"const": "unavailable"},
				"earners":                   false,
				"guaranteedIncome":          false,
				"lumpSumRolloverIraBalance": false,
				"lifeEvents":                false,
			},
			"required": []string{"status", "reason"},
		},
	}

	assumptions := fields["assumptions"].(schema)
	assumptions["minItems"] = 1
	assumptions["items"] = schema{"type": "string", "minLength": 1}

	exclusions := fields["exclusions"].(schema)
	exclusions["minItems"] = len(exclusionCodes)
	exclusions["maxItems"] = len(exclusionCodes)
	exclProps := exclusions["items"].(schema)["properties"].(schema)
	exclProps["code"] = schema{"type": "string", "enum": exclusionCodes}
	exclProps["message"] = schema{"type": "string", "minLength": 1}

	unsupItem := fields["unsupportedElections"].(schema)["items"].(schema)
	unsupProps := unsupItem["properties"].(schema)
	unsupProps["code"] = schema{"type": "string", "enum": specialCircumstances}
	unsupProps["pointer"] = schema{"type": "string", "pattern": `^/`}
	unsupProps["message"] = schema{"type": "string", "minLength": 1}
	unsupItem["required"] = []string{"code", "pointer", "message"}

	completeOnly := []string{
		"ruleSummary",
		"actuarialSummary",
		"baseline",
		"forecastInputs",
		"assumptions",
		"exclusions",
	}
	claimingStatusFields(root, "complete", completeOnly, "unsupported", nil)
	root["if"] = schema{"properties": schema{"status": schema{"const": "complete"}}}
	root["then"] = schema{"properties": schema{
		"longevityMatrix":      schema{"minItems": 1, "maxItems": 25},
		"unsupportedElections": schema{"maxItems": 0},
	}}
	root["else"] = schema{"properties": schema{
		"longevityMatrix":      schema{"maxItems": 0},
		"unsupportedElections": schema{"minItems": 1},
	}}
}
