package cli

import "github.com/KameronKales/planfi-cli/internal/specialist"

func init() {
	registerOperationSchema("compare-charitable-giving", charitableGivingContractSchema)
}

// Match the Go charitable giving comparison operation's calendar/horizon/bunching
// bounds, filing status and strategy enums, date formats, hydration constraints,
// and status-discriminated result fields.
func charitableGivingContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)

	filingStatuses := []string{"single", "married_joint", "married_separate", "head_of_household"}
	strategies := []string{
		"annual_cash",
		"appreciated_lots",
		"cash_daf_bunching",
		"appreciated_lots_daf_bunching",
		"qcd",
	}
	ineligibleReasons := []string{
		"horizon_too_short_for_bunching",
		"no_appreciated_ltcg_lots",
		"no_traditional_ira",
		"owner_under_70_5",
	}
	requiredTreatments := []string{
		"state_tax",
		"private_foundation",
		"short_term_appreciated_property",
		"post_70_5_deduction_offset",
		"split_interest_qcd",
	}
	unsupportedCodes := append(append([]string{}, requiredTreatments...),
		"social_security_filing_status_unsupported",
		"medicare_irmaa_filing_status_unsupported",
	)

	nonNegUSDAmount := schema{"type": "string", "pattern": `^((0|[1-9][0-9]*)(\.[0-9]{1,2})?|-0(\.0{1,2})?)$`}
	posUSDAmount := schema{"type": "string", "pattern": `^(([1-9][0-9]*)(\.[0-9]{1,2})?|0\.(0[1-9]|[1-9][0-9]?))$`}
	dateField := func() schema { return schema{"type": "string", "format": "date"} }
	trimmedLabel := func() schema { return schema{"type": "string", "minLength": 1, "pattern": `^\S(?:.*\S)?$`} }
	nonBlank := func() schema { return schema{"type": "string", "minLength": 1, "pattern": `\S`} }
	rateBps := func() schema { return schema{"type": "integer", "minimum": 0, "maximum": 2000} }

	fields["firstCalendarYear"] = schema{"type": "integer", "minimum": 2026}
	fields["years"] = schema{"type": "integer", "minimum": 1, "maximum": 10}
	fields["bunchYears"] = schema{"type": "integer", "minimum": 2, "maximum": 10}
	fields["filingStatus"] = schema{"type": "string", "enum": filingStatuses}

	if request {
		fields["taxpayerBirthDates"] = schema{
			"type":     "array",
			"maxItems": 2,
			"items":    dateField(),
		}

		fields["annualGiving"].(schema)["properties"].(schema)["amount"] = posUSDAmount
		for _, k := range []string{
			"ordinaryIncome",
			"longTermCapitalGains",
			"otherNetInvestmentIncome",
			"socialSecurityBenefits",
			"stateAndLocalTaxesPaid",
			"otherItemizedDeductions",
			"priorCashCarryforward",
			"priorLtcgLotCarryforward",
		} {
			fields[k].(schema)["properties"].(schema)["amount"] = nonNegUSDAmount
		}

		fields["inflationBps"] = rateBps()
		fields["givingInflationBps"] = rateBps()
		fields["incomeInflationBps"] = rateBps()
		fields["healthcareInflationBps"] = rateBps()
		fields["irmaaIndexing"] = schema{"type": "string", "enum": []string{specialist.IRMAABasisProjectedIndexed, "frozen_2027"}}
		fields["medicareEnrollees"] = schema{"type": "integer", "minimum": 0, "maximum": 2}

		lotProps := fields["appreciatedLots"].(schema)["items"].(schema)["properties"].(schema)
		lotProps["id"] = trimmedLabel()
		lotProps["symbol"] = nonBlank()
		lotProps["acquired"] = dateField()
		lotProps["costBasis"].(schema)["properties"].(schema)["amount"] = nonNegUSDAmount
		lotProps["marketValue"].(schema)["properties"].(schema)["amount"] = posUSDAmount

		iraProps := fields["traditionalIras"].(schema)["items"].(schema)["properties"].(schema)
		iraProps["id"] = trimmedLabel()
		iraProps["ownerBirthDate"] = dateField()
		iraProps["priorDecemberBalance"].(schema)["properties"].(schema)["amount"] = nonNegUSDAmount
		iraProps["annualReturnBps"] = schema{"type": "integer", "minimum": -10000, "maximum": 10000}
		iraProps["soleSpouseBirthDate"] = dateField()

		fields["asOf"] = dateField()
		fields["brokerageAccountIds"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       trimmedLabel(),
		}
		fields["iraAccountIds"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       trimmedLabel(),
		}
		fields["scenarioId"] = nonBlank()
		fields["requiredTaxTreatments"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       schema{"type": "string", "enum": requiredTreatments},
		}

		root["allOf"] = []schema{
			{
				"oneOf": []schema{
					{"required": []string{"scenarioId"}},
					{
						"properties": schema{"scenarioId": false},
						"required":   []string{"filingStatus"},
					},
				},
			},
			{
				"anyOf": []schema{
					{
						"properties": schema{
							"includeHouseholdBrokerageLots": schema{"const": false},
							"brokerageAccountIds":           schema{"type": "array", "maxItems": 0},
						},
					},
					{
						"required": []string{"asOf", "includeHouseholdBrokerageLots"},
						"properties": schema{
							"includeHouseholdBrokerageLots": schema{"const": true},
							"appreciatedLots":               schema{"type": "array", "maxItems": 0},
						},
					},
					{
						"required": []string{"asOf", "brokerageAccountIds"},
						"properties": schema{
							"brokerageAccountIds": schema{"type": "array", "minItems": 1},
							"appreciatedLots":     schema{"type": "array", "maxItems": 0},
						},
					},
				},
			},
		}
		return
	}

	rulesProps := fields["rulesBasis"].(schema)["properties"].(schema)
	rulesProps["rulesVersion"] = schema{"type": "string", "minLength": 1}
	rulesProps["bracketsBasis"] = schema{"type": "string", "enum": []string{
		specialist.TaxRuleBasisStatutory,
		specialist.TaxRuleBasisProjectedIndexed,
	}}
	rulesProps["seniorDeductionBasis"] = schema{"type": "string", "enum": []string{
		specialist.TaxRuleBasisStatutoryActive,
		specialist.TaxRuleBasisStatutorySunset,
		specialist.TaxRuleBasisNotApplicable,
	}}
	rulesProps["saltBasis"] = schema{"type": "string", "enum": []string{
		specialist.TaxRuleBasisStatutory,
		specialist.TaxRuleBasisStatutoryScheduled,
		specialist.TaxRuleBasisStatutorySunset,
	}}
	rulesProps["qcdLimitBasis"] = schema{"type": "string", "enum": []string{
		specialist.TaxRuleBasisStatutory,
		specialist.TaxRuleBasisProjectedIndexed,
	}}
	rulesProps["irmaaBasis"] = schema{"type": "string", "enum": []string{
		specialist.IRMAABasisCMS2026,
		specialist.IRMAABasisCMS2027,
		specialist.IRMAABasisFrozenCMS2027,
		specialist.IRMAABasisProjectedIndexed,
		specialist.IRMAABasisNotApplicable,
	}}
	rulesProps["nonItemizerBasis"] = schema{"type": "string", "enum": []string{
		specialist.TaxRuleBasisStatutoryUnindexed,
	}}

	baseYears := fields["baseline"].(schema)["properties"].(schema)["years"].(schema)
	baseYears["minItems"] = 1
	baseYears["maxItems"] = 10
	baseYearProps := baseYears["items"].(schema)["properties"].(schema)
	baseYearProps["calendarYear"] = schema{"type": "integer", "minimum": 2026}
	baseYearProps["deductionMethod"] = schema{"type": "string", "enum": []string{"standard", "itemized"}}
	baseYearProps["irmaaPremiumYear"] = schema{"type": "integer", "minimum": 2028}

	fields["recommendedStrategy"] = schema{"type": "string", "enum": strategies}

	stratItem := fields["strategies"].(schema)["items"].(schema)
	stratProps := stratItem["properties"].(schema)
	stratProps["strategy"] = schema{"type": "string", "enum": strategies}
	stratProps["ineligibleReason"] = schema{"type": "string", "enum": ineligibleReasons}
	stratProps["rank"] = schema{"type": "integer", "minimum": 1, "maximum": 5}

	stratYearProps := stratProps["years"].(schema)["items"].(schema)["properties"].(schema)
	stratYearProps["calendarYear"] = schema{"type": "integer", "minimum": 2026}
	stratYearProps["deductionMethod"] = schema{"type": "string", "enum": []string{"standard", "itemized"}}
	stratYearProps["irmaaPremiumYear"] = schema{"type": "integer", "minimum": 2028}

	selLotProps := stratYearProps["selectedLots"].(schema)["items"].(schema)["properties"].(schema)
	selLotProps["accountId"] = schema{"type": "string", "minLength": 1}
	selLotProps["lotId"] = schema{"type": "string", "minLength": 1}
	selLotProps["symbol"] = schema{"type": "string", "minLength": 1}
	selLotProps["acquired"] = dateField()
	selLotProps["gainRatioBps"] = schema{"type": "integer", "minimum": 0, "maximum": 10000}

	stratItem["if"] = schema{"properties": schema{"eligible": schema{"const": true}}}
	stratItem["then"] = schema{
		"required": []string{"rank"},
		"properties": schema{
			"ineligibleReason": false,
			"years":            schema{"minItems": 1, "maxItems": 10},
		},
	}
	stratItem["else"] = schema{
		"required": []string{"ineligibleReason"},
		"properties": schema{
			"rank":  false,
			"years": schema{"maxItems": 0},
		},
	}

	hvProps := fields["householdValuation"].(schema)["properties"].(schema)
	hvProps["asOf"] = dateField()
	hvProps["valuationStatus"] = schema{"type": "string", "enum": []string{"complete", "incomplete", "not_requested"}}
	hvProps["hydratedIraCount"] = schema{"type": "integer", "minimum": 0}
	diagProps := hvProps["diagnostics"].(schema)["items"].(schema)["properties"].(schema)
	diagProps["scope"] = schema{"type": "string", "enum": []string{"account", "lot", "quote", "scenario"}}
	diagProps["code"] = schema{"type": "string", "enum": []string{
		"archived_account",
		"undated_account",
		"short_term_lot_excluded",
		"loss_lot_excluded",
		"missing_cost_basis",
		"untracked_holding",
		"missing_quote",
		"stale_quote",
		"future_quote",
	}}
	diagProps["accountId"] = schema{"type": "string", "minLength": 1}
	diagProps["lotId"] = schema{"type": "string", "minLength": 1}
	diagProps["symbol"] = schema{"type": "string", "minLength": 1}
	diagProps["message"] = schema{"type": "string", "minLength": 1}

	unsupProps := fields["unsupportedElections"].(schema)["items"].(schema)["properties"].(schema)
	unsupProps["code"] = schema{"type": "string", "enum": unsupportedCodes}
	unsupProps["pointer"] = schema{"type": "string", "pattern": `^/`}
	unsupProps["message"] = schema{"type": "string", "minLength": 1}

	claimingStatusFields(root, "complete", []string{"baseline", "recommendedStrategy"}, "unsupported", nil)
	root["if"] = schema{"properties": schema{"status": schema{"const": "complete"}}}
	root["then"] = schema{"properties": schema{
		"strategies":           schema{"minItems": 5, "maxItems": 5},
		"unsupportedElections": schema{"maxItems": 0},
	}}
	root["else"] = schema{"properties": schema{
		"strategies":           schema{"maxItems": 0},
		"unsupportedElections": schema{"minItems": 1},
	}}
}
