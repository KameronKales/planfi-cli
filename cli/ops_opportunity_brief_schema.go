package cli

import (
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperationSchema("household-opportunity-brief", opportunityBriefContractSchema)
}

func opportunityBriefContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	dateSchema := func() schema {
		return schema{"type": "string", "format": "date"}
	}
	nonNegativeUSD := func() schema {
		return schema{"allOf": []schema{
			planwire.USDSchema(),
			{"properties": schema{"amount": schema{"type": "string", "pattern": `^([^-]|-0(\.0{1,2})?$)`}}},
		}}
	}
	positiveUSD := func() schema {
		return schema{"allOf": []schema{
			planwire.USDSchema(),
			{"properties": schema{"amount": schema{"type": "string", "not": schema{"pattern": `^(-|0(\.0{1,2})?$)`}}}},
		}}
	}

	fields["asOf"] = dateSchema()
	if request {
		root["$defs"] = schema{
			"NonNegativeUSD": nonNegativeUSD(),
			"PositiveUSD":    positiveUSD(),
		}
		nonNegRef := func() schema { return schema{"$ref": "#/$defs/NonNegativeUSD"} }
		posRef := func() schema { return schema{"$ref": "#/$defs/PositiveUSD"} }

		fields["scenario"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		fields["alertMaterialityUsd"] = nonNegRef()
		fields["quietMode"] = schema{"type": "boolean"}
		fields["includeSuppressed"] = schema{"type": "boolean"}
		root["if"] = schema{
			"properties": schema{"includeSuppressed": schema{"const": true}},
			"required":   []string{"includeSuppressed"},
		}
		root["then"] = schema{
			"properties": schema{"quietMode": schema{"const": true}},
			"required":   []string{"quietMode"},
		}

		// cashCalendar
		cc := fields["cashCalendar"].(schema)["properties"].(schema)
		cc["throughMonth"] = schema{"type": "string", "pattern": `^(19[0-9]{2}|20[0-9]{2}|21[0-9]{2})-(0[1-9]|1[0-2])$`}
		cc["reserveFloor"] = nonNegRef()

		// rothConversion
		rothExclusions := []string{"state_tax", "preferential_gains", "niit", "itemized_deductions", "irmaa_appeal"}
		rc := fields["rothConversion"].(schema)["properties"].(schema)
		rc["scenario"] = schema{"type": "string", "minLength": 1}
		rc["sourceId"] = schema{"type": "string", "minLength": 1}
		rc["destinationId"] = schema{"type": "string", "minLength": 1}
		rc["month"] = schema{"type": "integer", "minimum": 1, "maximum": 12}
		rc["amounts"] = schema{"type": "array", "maxItems": 16, "items": nonNegRef()}
		rc["requiredTaxTreatments"] = schema{"type": "array", "items": schema{"type": "string", "enum": rothExclusions}}

		// debtPayoff
		loanID := schema{"type": "string", "pattern": "^[a-z0-9][a-z0-9-]{0,63}$"}
		apr := schema{"type": "number", "minimum": 0, "maximum": 1, "multipleOf": 0.000001}
		dpSchema := fields["debtPayoff"].(schema)
		dp := dpSchema["properties"].(schema)
		dp["extraMonthlyPayment"] = nonNegRef()
		saved := dp["savedLoans"].(schema)["items"].(schema)["properties"].(schema)
		saved["loanId"] = loanID
		saved["apr"] = apr
		saved["minPayment"] = nonNegRef()
		inline := dp["inlineLoans"].(schema)["items"].(schema)["properties"].(schema)
		inline["id"] = loanID
		inline["balance"] = posRef()
		inline["apr"] = apr
		inline["minPayment"] = nonNegRef()

		// mortgageRefinance
		mrSchema := fields["mortgageRefinance"].(schema)
		mr := mrSchema["properties"].(schema)
		mr["loanId"] = schema{"type": "string", "minLength": 1}
		mr["currentBalance"] = nonNegRef()
		rate := func() schema {
			return schema{"type": "number", "minimum": 0, "maximum": 1}
		}
		term := func() schema {
			return schema{"type": "integer", "minimum": 1, "maximum": 600}
		}
		mr["currentAnnualRate"] = rate()
		mr["newAnnualRate"] = rate()
		mr["currentRemainingMonths"] = term()
		mr["newTermMonths"] = term()
		mr["currentMonthlyPI"] = posRef()
		mr["closingCostMode"] = schema{"type": "string", "enum": []string{"upfront_cash", "rolled_in"}}
		mr["closingCosts"] = nonNegRef()
		mr["discountPoints"] = nonNegRef()
		mr["currentPMI"] = mortgagePMIQuoteSchema()
		mr["newPMI"] = mortgagePMIQuoteSchema()
		mr["horizonMonths"] = schema{"type": "integer", "minimum": 0, "maximum": 600}
		mr["specialCircumstances"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items": schema{"type": "string", "enum": []string{
				"adjustable_rate", "balloon", "cash_out", "fha_or_va",
				"interest_only", "opportunity_cost", "prepayment_penalty", "tax_deduction",
			}},
		}
		mrSchema["oneOf"] = []schema{
			{"required": []string{"loanId"}, "properties": schema{"currentBalance": false}},
			{"required": []string{"currentBalance", "currentAnnualRate", "currentRemainingMonths"}, "properties": schema{"loanId": false}},
			{"properties": schema{"loanId": false, "currentBalance": false}},
		}

		// rmd
		rmdSchema := fields["rmd"].(schema)
		rmd := rmdSchema["properties"].(schema)
		rmd["scenarioId"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		rmd["ownerId"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		rmd["accountIds"] = schema{
			"type":        "array",
			"minItems":    1,
			"uniqueItems": true,
			"items":       schema{"type": "string", "minLength": 1, "pattern": `\S`},
		}
		rmd["ownerBirthDate"] = dateSchema()
		rmdAcct := rmd["accounts"].(schema)["items"].(schema)["properties"].(schema)
		rmdAcct["id"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		rmdAcct["type"] = schema{"type": "string", "enum": []string{"traditional_ira", "workplace_pretax"}}
		rmdAcct["priorDecemberBalance"] = nonNegRef()
		rmdAcct["annualReturnBps"] = schema{"type": "integer", "minimum": -10000, "maximum": 10000}
		rmdAcct["soleSpouseBirthDate"] = dateSchema()
		rmd["accounts"].(schema)["minItems"] = 1
		rmdQCD := rmd["qcdElections"].(schema)["items"].(schema)["properties"].(schema)
		rmdQCD["accountId"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		rmdQCD["date"] = dateSchema()
		rmdQCD["amount"] = posRef()
		rmdQCD["qualification"] = schema{"type": "string", "enum": []string{"direct_eligible_charity_no_offset"}}
		rmd["specialCircumstances"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items": schema{"type": "string", "enum": []string{
				"beneficiary_change", "cross_account_rmd_funding", "first_year_april_deferral",
				"inherited_account", "mixed_ira_basis", "ongoing_sep_simple",
				"post_70_5_deduction_offset", "split_interest_qcd", "still_working_deferral",
			}},
		}
		rmdSchema["anyOf"] = []schema{
			{"required": []string{"scenarioId"}},
			{"required": []string{"ownerBirthDate", "accounts"}},
			{"required": []string{"ownerBirthDate", "accountIds"}},
		}
		rmdSchema["dependentRequired"] = schema{
			"includeSavedQcds": []string{"scenarioId"},
		}

		// socialSecurity
		claimingContractSchema(fields["socialSecurity"].(schema), true)

		// education529 (asOf defaults to top-level brief asOf when omitted inline;
		// omitting both accountId and openingBalance auto-resolves a sole active 529 account).
		eduSchema := fields["education529"].(schema)
		education529ContractSchema(eduSchema, true)
		if allOf, ok := eduSchema["allOf"].([]schema); ok && len(allOf) > 0 {
			if oneOf, ok := allOf[0]["oneOf"].([]schema); ok && len(oneOf) == 2 {
				oneOf[1]["required"] = []string{"openingBalance"}
				allOf[0]["oneOf"] = append(oneOf, schema{
					"properties": schema{"accountId": false, "openingBalance": false},
				})
			}
		}

		// hsaStrategy
		hsaStrategyContractSchema(fields["hsaStrategy"].(schema), true)

		// healthcareBridge
		healthcareBridgeContractSchema(fields["healthcareBridge"].(schema), true)

		// householdRisk (inherits top-level brief asOf)
		refineHouseholdRiskOptionsSchema(fields["householdRisk"].(schema)["properties"].(schema), nonNegRef, posRef)

		// goalFeasibility (inherits top-level brief asOf)
		gf := fields["goalFeasibility"].(schema)["properties"].(schema)
		gf["planId"] = sharedCanonicalIDSchema()
		gfIDList := func() schema {
			return schema{
				"type":        "array",
				"minItems":    1,
				"uniqueItems": true,
				"items":       sharedCanonicalIDSchema(),
			}
		}
		gf["goalIds"] = gfIDList()
		gf["includeLifeEventIds"] = gfIDList()
		gf["hypotheticalLifeEventIds"] = gfIDList()
		gf["assumptionSensitivity"] = objectSchema(schema{
			"returnDeltaBps": schema{
				"type":    "integer",
				"minimum": planning.GoalSensitivityMinReturnDeltaBps,
				"maximum": planning.GoalSensitivityMaxReturnDeltaBps,
			},
			"inflationDeltaBps": schema{
				"type":    "integer",
				"minimum": planning.GoalSensitivityMinInflationDeltaBps,
				"maximum": planning.GoalSensitivityMaxInflationDeltaBps,
			},
			"monthlySavingsDelta": objectSchema(schema{
				"status": schema{"const": "known"},
				"value":  planwire.USDSchema(),
			}, "status", "value"),
		})
		gf["realEstateMarketValues"] = schema{
			"type":                 "object",
			"propertyNames":        schema{"pattern": realEstateSlugPattern},
			"additionalProperties": nonNegRef(),
		}
		gf["symbolPrices"] = schema{
			"type":                 "object",
			"propertyNames":        schema{"minLength": 1, "pattern": `\S`},
			"additionalProperties": positiveUnitPriceSchema(),
		}
		return
	}

	sectionNames := []string{
		"cash_calendar", "bill_variance", "tax_loss_harvesting",
		"roth_conversion", "debt_payoff", "mortgage_refinance",
		"rmd_qcd", "social_security", "education_529",
		"hsa_strategy", "healthcare_bridge", "household_risk",
		"goal_feasibility", "tax_year_position",
	}
	sectionStatuses := []string{
		"ready", "incomplete", "insufficient_input",
		"not_applicable", "unsupported", "not_connected",
	}
	headlineMetricKinds := []string{
		"lowest_projected_cash", "gross_unrealized_loss",
		"gross_conversion_headroom", "lifetime_interest_savings_nominal",
		"horizon_net_worth_savings_nominal", "required_minimum_distribution",
		"claiming_pv_uplift", "rollover_net_advantage", "rollover_transferable",
		"hsa_net_advantage", "healthcare_bridge_net_savings", "healthcare_bridge_net_premium",
		"emergency_runway_shortfall", "term_life_expiring_coverage", "life_coverage_gap",
		"umbrella_liability_gap", "concentrated_equity_exposure",
		"goal_expected_shortfall", "goal_monthly_capacity_shortfall",
		"tax_year_safe_harbor_shortfall", "tax_year_k1_continuity_delta",
	}
	itemMetricKinds := []string{
		"reserve_peak_gap", "scheduled_bill_amount", "bill_variance_signed",
		"gross_unrealized_loss", "gross_conversion_headroom",
		"lifetime_interest_savings_nominal", "horizon_net_worth_savings_nominal",
		"required_minimum_distribution",
		"claiming_pv_uplift", "rollover_net_advantage", "rollover_transferable",
		"hsa_net_advantage", "healthcare_bridge_net_savings",
		"healthcare_bridge_cash_shortfall", "healthcare_bridge_cliff_loss",
		"emergency_runway_shortfall", "term_life_expiring_coverage", "life_coverage_gap",
		"umbrella_liability_gap", "concentrated_equity_exposure",
		"goal_expected_shortfall", "goal_monthly_capacity_shortfall",
		"goal_funding_conflict", "goal_stale_assumptions",
		"tax_year_safe_harbor_shortfall", "tax_year_k1_continuity_delta",
		"tax_year_k1_pending", "tax_year_missing_anchors",
	}
	itemKinds := []string{
		"cash_reserve_breach", "bill_missing_past_due", "bill_amount_changed",
		"tlh_harvest_candidate", "roth_conversion_headroom",
		"debt_avalanche_savings", "mortgage_refinance_savings",
		"rmd_distribution_due", "social_security_claiming_uplift",
		"education_529_roth_rollover",
		"hsa_invest_and_defer", "healthcare_bridge_cash_shortfall",
		"healthcare_bridge_savings", "healthcare_bridge_fpl_cliff",
		"risk_emergency_runway_shortfall", "risk_term_life_expiring",
		"risk_life_coverage_gap", "risk_umbrella_liability_gap",
		"risk_equity_concentration",
		"goal_funding_shortfall", "goal_conflict", "goal_stale_assumptions",
		"tax_year_safe_harbor_shortfall", "tax_year_k1_continuity_mismatch",
		"tax_year_k1_pending", "tax_year_missing_anchors",
	}
	priorityTiers := []string{
		"liquidity_risk", "statutory_deadline", "cash_flow_variance",
		"tax_optimization", "debt_optimization", "risk_protection",
		"goal_planning",
	}

	fields["snapshotDigest"] = schema{"type": "string", "pattern": "^[0-9a-f]{64}$"}

	sectionsSchema := fields["sections"].(schema)
	sectionsSchema["minItems"] = 14
	sectionsSchema["maxItems"] = 14
	secFields := sectionsSchema["items"].(schema)["properties"].(schema)
	secFields["section"] = schema{"type": "string", "enum": sectionNames}
	secFields["status"] = schema{"type": "string", "enum": sectionStatuses}
	secFields["opportunityCount"] = schema{"type": "integer", "minimum": 0}
	secFields["headlineMetric"].(schema)["properties"].(schema)["kind"] = schema{"type": "string", "enum": headlineMetricKinds}
	secFields["detailOp"] = schema{"type": "string", "minLength": 1}
	diagFields := secFields["diagnostics"].(schema)["items"].(schema)["properties"].(schema)
	diagFields["code"] = schema{"type": "string", "minLength": 1}
	diagFields["message"] = schema{"type": "string", "minLength": 1}

	refineOpportunityItem := func(itemFields schema) {
		itemFields["id"] = schema{"type": "string", "minLength": 1}
		itemFields["section"] = schema{"type": "string", "enum": sectionNames}
		itemFields["kind"] = schema{"type": "string", "enum": itemKinds}
		itemFields["priorityTier"] = schema{"type": "string", "enum": priorityTiers}
		itemFields["priorityRank"] = schema{"type": "integer", "minimum": 1, "maximum": 7}
		itemFields["title"] = schema{"type": "string", "minLength": 1}
		itemFields["summary"] = schema{"type": "string", "minLength": 1}
		itemFields["metric"].(schema)["properties"].(schema)["kind"] = schema{"type": "string", "enum": itemMetricKinds}
		itemFields["date"] = dateSchema()
		itemFields["caveats"] = schema{"type": "array", "items": schema{"type": "string", "minLength": 1}}
		itemFields["detailOp"] = schema{"type": "string", "minLength": 1}
	}
	refineOpportunityItem(fields["opportunities"].(schema)["items"].(schema)["properties"].(schema))

	mandateProps := fields["mandateApplied"].(schema)["properties"].(schema)
	mandateProps["revision"] = schema{"type": "string", "pattern": `^[1-9][0-9]*$`}
	mandateProps["effectiveAt"] = dateSchema()
	mandateProps["hydratedFields"] = schema{
		"type":        "array",
		"minItems":    1,
		"uniqueItems": true,
		"items": schema{
			"type": "string",
			"enum": []string{
				"alertMaterialityUsd",
				"cashCalendar.reserveFloor",
				"householdRisk.minUmbrellaCoverageRatioBps",
				"householdRisk.singleStockThresholdBps",
			},
		},
	}

	quietProps := fields["quietSummary"].(schema)["properties"].(schema)
	quietProps["enabled"] = schema{"type": "boolean", "const": true}
	quietProps["totalBeforeFiltering"] = schema{"type": "integer", "minimum": 0}
	quietProps["remainingCount"] = schema{"type": "integer", "minimum": 0}
	quietProps["suppressedCount"] = schema{"type": "integer", "minimum": 0}
	quietProps["suppressedBySnooze"] = schema{"type": "integer", "minimum": 0}
	quietProps["suppressedByAcknowledge"] = schema{"type": "integer", "minimum": 0}
	quietProps["suppressedByResolve"] = schema{"type": "integer", "minimum": 0}
	quietProps["suppressedByMateriality"] = schema{"type": "integer", "minimum": 0}
	quietProps["materialityThresholdUsd"] = nonNegativeUSD()

	suppressedItem := fields["suppressedOpportunities"].(schema)["items"].(schema)
	suppressedProps := suppressedItem["properties"].(schema)
	refineOpportunityItem(suppressedProps["item"].(schema)["properties"].(schema))
	suppressedProps["reason"] = schema{
		"type": "string",
		"enum": []string{
			string(planning.OpportunitySuppressionReasonResolved),
			string(planning.OpportunitySuppressionReasonAcknowledged),
			string(planning.OpportunitySuppressionReasonSnoozed),
			string(planning.OpportunitySuppressionReasonMateriality),
		},
	}
	suppressedProps["snoozedUntil"] = dateSchema()
	suppressedProps["exceptionNote"] = schema{"type": "string", "minLength": 1}
	suppressedItem["oneOf"] = []schema{
		{
			"properties": schema{
				"reason":       schema{"const": string(planning.OpportunitySuppressionReasonSnoozed)},
				"snoozedUntil": dateSchema(),
			},
			"required": []string{"reason", "snoozedUntil"},
		},
		{
			"properties": schema{
				"reason": schema{"enum": []string{
					string(planning.OpportunitySuppressionReasonResolved),
					string(planning.OpportunitySuppressionReasonAcknowledged),
				}},
				"snoozedUntil": false,
			},
			"required": []string{"reason"},
		},
		{
			"properties": schema{
				"reason":        schema{"const": string(planning.OpportunitySuppressionReasonMateriality)},
				"snoozedUntil":  false,
				"exceptionNote": false,
			},
			"required": []string{"reason"},
		},
	}
	root["dependentRequired"] = schema{
		"suppressedOpportunities": []string{"quietSummary"},
	}
}
