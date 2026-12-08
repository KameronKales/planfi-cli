package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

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
		dpSchema["anyOf"] = []schema{
			{"required": []string{"savedLoans"}},
			{"required": []string{"inlineLoans"}},
		}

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
		pmi := func() schema {
			return schema{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"monthly", "months"},
				"properties": schema{
					"monthly": nonNegativeUSD(),
					"months":  schema{"type": "integer", "minimum": 0, "maximum": 600},
				},
			}
		}
		mr["currentPMI"] = pmi()
		mr["newPMI"] = pmi()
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
			{"required": []string{"currentBalance"}, "properties": schema{"loanId": false}},
		}
		return
	}

	sectionNames := []string{
		"cash_calendar", "bill_variance", "tax_loss_harvesting",
		"roth_conversion", "debt_payoff", "mortgage_refinance",
		"rmd_qcd", "social_security", "education_529",
	}
	sectionStatuses := []string{
		"ready", "incomplete", "insufficient_input",
		"not_applicable", "unsupported", "not_connected",
	}
	headlineMetricKinds := []string{
		"lowest_projected_cash", "gross_unrealized_loss",
		"gross_conversion_headroom", "lifetime_interest_savings_nominal",
		"horizon_net_worth_savings_nominal",
	}
	itemMetricKinds := []string{
		"reserve_peak_gap", "scheduled_bill_amount", "bill_variance_signed",
		"gross_unrealized_loss", "gross_conversion_headroom",
		"lifetime_interest_savings_nominal", "horizon_net_worth_savings_nominal",
	}
	itemKinds := []string{
		"cash_reserve_breach", "bill_missing_past_due", "bill_amount_changed",
		"tlh_harvest_candidate", "roth_conversion_headroom",
		"debt_avalanche_savings", "mortgage_refinance_savings",
	}
	priorityTiers := []string{
		"liquidity_risk", "statutory_deadline", "cash_flow_variance",
		"tax_optimization", "debt_optimization",
	}

	fields["snapshotDigest"] = schema{"type": "string", "pattern": "^[0-9a-f]{64}$"}

	sectionsSchema := fields["sections"].(schema)
	sectionsSchema["minItems"] = 9
	sectionsSchema["maxItems"] = 9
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
