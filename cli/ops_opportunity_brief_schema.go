package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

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
		fields["scenario"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}

		// cashCalendar
		cc := fields["cashCalendar"].(schema)["properties"].(schema)
		cc["throughMonth"] = schema{"type": "string", "pattern": `^(19[0-9]{2}|20[0-9]{2}|21[0-9]{2})-(0[1-9]|1[0-2])$`}
		cc["reserveFloor"] = nonNegativeUSD()

		// rothConversion
		rothExclusions := []string{"state_tax", "preferential_gains", "niit", "itemized_deductions", "irmaa_appeal"}
		rc := fields["rothConversion"].(schema)["properties"].(schema)
		rc["scenario"] = schema{"type": "string", "minLength": 1}
		rc["sourceId"] = schema{"type": "string", "minLength": 1}
		rc["destinationId"] = schema{"type": "string", "minLength": 1}
		rc["month"] = schema{"type": "integer", "minimum": 1, "maximum": 12}
		rc["amounts"] = schema{"type": "array", "maxItems": 16, "items": nonNegativeUSD()}
		rc["requiredTaxTreatments"] = schema{"type": "array", "items": schema{"type": "string", "enum": rothExclusions}}

		// debtPayoff
		loanID := schema{"type": "string", "pattern": "^[a-z0-9][a-z0-9-]{0,63}$"}
		apr := schema{"type": "number", "minimum": 0, "maximum": 1, "multipleOf": 0.000001}
		dpSchema := fields["debtPayoff"].(schema)
		dp := dpSchema["properties"].(schema)
		dp["extraMonthlyPayment"] = nonNegativeUSD()
		saved := dp["savedLoans"].(schema)["items"].(schema)["properties"].(schema)
		saved["loanId"] = loanID
		saved["apr"] = apr
		saved["minPayment"] = nonNegativeUSD()
		inline := dp["inlineLoans"].(schema)["items"].(schema)["properties"].(schema)
		inline["id"] = loanID
		inline["balance"] = positiveUSD()
		inline["apr"] = apr
		inline["minPayment"] = nonNegativeUSD()

		// mortgageRefinance
		mrSchema := fields["mortgageRefinance"].(schema)
		mr := mrSchema["properties"].(schema)
		mr["loanId"] = schema{"type": "string", "minLength": 1}
		mr["currentBalance"] = nonNegativeUSD()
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
		mr["currentMonthlyPI"] = positiveUSD()
		mr["closingCostMode"] = schema{"type": "string", "enum": []string{"upfront_cash", "rolled_in"}}
		mr["closingCosts"] = nonNegativeUSD()
		mr["discountPoints"] = nonNegativeUSD()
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
		rmdAcct["priorDecemberBalance"] = nonNegativeUSD()
		rmdAcct["annualReturnBps"] = schema{"type": "integer", "minimum": -10000, "maximum": 10000}
		rmdAcct["soleSpouseBirthDate"] = dateSchema()
		rmd["accounts"].(schema)["minItems"] = 1
		rmdQCD := rmd["qcdElections"].(schema)["items"].(schema)["properties"].(schema)
		rmdQCD["accountId"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		rmdQCD["date"] = dateSchema()
		rmdQCD["amount"] = positiveUSD()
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
		return
	}

	sectionNames := []string{
		"cash_calendar", "bill_variance", "tax_loss_harvesting",
		"roth_conversion", "debt_payoff", "mortgage_refinance",
		"rmd_qcd", "social_security", "education_529",
		"hsa_strategy", "healthcare_bridge",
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
	}
	itemMetricKinds := []string{
		"reserve_peak_gap", "scheduled_bill_amount", "bill_variance_signed",
		"gross_unrealized_loss", "gross_conversion_headroom",
		"lifetime_interest_savings_nominal", "horizon_net_worth_savings_nominal",
		"required_minimum_distribution",
		"claiming_pv_uplift", "rollover_net_advantage", "rollover_transferable",
		"hsa_net_advantage", "healthcare_bridge_net_savings",
		"healthcare_bridge_cash_shortfall", "healthcare_bridge_cliff_loss",
	}
	itemKinds := []string{
		"cash_reserve_breach", "bill_missing_past_due", "bill_amount_changed",
		"tlh_harvest_candidate", "roth_conversion_headroom",
		"debt_avalanche_savings", "mortgage_refinance_savings",
		"rmd_distribution_due", "social_security_claiming_uplift",
		"education_529_roth_rollover",
		"hsa_invest_and_defer", "healthcare_bridge_cash_shortfall",
		"healthcare_bridge_savings", "healthcare_bridge_fpl_cliff",
	}
	priorityTiers := []string{
		"liquidity_risk", "statutory_deadline", "cash_flow_variance",
		"tax_optimization", "debt_optimization",
	}

	fields["snapshotDigest"] = schema{"type": "string", "pattern": "^[0-9a-f]{64}$"}

	sectionsSchema := fields["sections"].(schema)
	sectionsSchema["minItems"] = 11
	sectionsSchema["maxItems"] = 11
	secFields := sectionsSchema["items"].(schema)["properties"].(schema)
	secFields["section"] = schema{"type": "string", "enum": sectionNames}
	secFields["status"] = schema{"type": "string", "enum": sectionStatuses}
	secFields["opportunityCount"] = schema{"type": "integer", "minimum": 0}
	secFields["headlineMetric"].(schema)["properties"].(schema)["kind"] = schema{"type": "string", "enum": headlineMetricKinds}
	secFields["detailOp"] = schema{"type": "string", "minLength": 1}
	diagFields := secFields["diagnostics"].(schema)["items"].(schema)["properties"].(schema)
	diagFields["code"] = schema{"type": "string", "minLength": 1}
	diagFields["message"] = schema{"type": "string", "minLength": 1}

	itemFields := fields["opportunities"].(schema)["items"].(schema)["properties"].(schema)
	itemFields["id"] = schema{"type": "string", "minLength": 1}
	itemFields["section"] = schema{"type": "string", "enum": sectionNames}
	itemFields["kind"] = schema{"type": "string", "enum": itemKinds}
	itemFields["priorityTier"] = schema{"type": "string", "enum": priorityTiers}
	itemFields["priorityRank"] = schema{"type": "integer", "minimum": 1, "maximum": 5}
	itemFields["title"] = schema{"type": "string", "minLength": 1}
	itemFields["summary"] = schema{"type": "string", "minLength": 1}
	itemFields["metric"].(schema)["properties"].(schema)["kind"] = schema{"type": "string", "enum": itemMetricKinds}
	itemFields["date"] = dateSchema()
	itemFields["caveats"] = schema{"type": "array", "items": schema{"type": "string", "minLength": 1}}
	itemFields["detailOp"] = schema{"type": "string", "minLength": 1}
}
