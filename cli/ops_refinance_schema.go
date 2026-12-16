package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

func init() {
	registerOperationSchema("compare-mortgage-refinance", refinanceContractSchema)
}

func mortgagePMIQuoteSchema() schema {
	nonNegativeUSD := schema{"allOf": []schema{planwire.USDSchema(), {"properties": schema{"amount": schema{"type": "string", "pattern": `^([^-]|-0(\.0{1,2})?$)`}}}}}
	return schema{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"monthly", "months"},
		"properties": schema{
			"monthly": nonNegativeUSD,
			"months":  schema{"type": "integer", "minimum": 0, "maximum": 600},
		},
		"oneOf": []schema{
			{
				"properties": schema{
					"monthly": schema{"properties": schema{"amount": schema{"type": "string", "pattern": `^-?0(\.0{1,2})?$`}}},
					"months":  schema{"const": 0},
				},
			},
			{
				"properties": schema{
					"monthly": schema{"properties": schema{"amount": schema{"type": "string", "not": schema{"pattern": `^(-|0(\.0{1,2})?$)`}}}},
					"months":  schema{"type": "integer", "minimum": 1, "maximum": 600},
				},
			},
		},
	}
}

// Match the Go mortgage refinance operation's source exclusivity, note-rate
// grid, PMI quote bounds, nullable crossing months, and status branches.
func refinanceContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	nonNegativeUSD := func() schema {
		return schema{"allOf": []schema{planwire.USDSchema(), {"properties": schema{"amount": schema{"type": "string", "pattern": `^([^-]|-0(\.0{1,2})?$)`}}}}}
	}
	positiveUSD := func() schema {
		return schema{"allOf": []schema{planwire.USDSchema(), {"properties": schema{"amount": schema{"not": schema{"pattern": `^(-|0(\.0{1,2})?$)`}}}}}}
	}
	fields["asOf"] = schema{"type": "string", "format": "date"}
	fields["closingCostMode"] = schema{"type": "string", "enum": []string{"upfront_cash", "rolled_in"}}

	if request {
		fields["loanId"] = schema{"type": "string", "minLength": 1}
		fields["currentBalance"] = nonNegativeUSD()
		rate := func() schema {
			return schema{"type": "number", "minimum": 0, "maximum": 1, "description": "Fixed nominal annual note rate as a fraction in [0, 1] on the 0.000001 grid."}
		}
		fields["currentAnnualRate"] = rate()
		fields["newAnnualRate"] = rate()
		term := func() schema {
			return schema{"type": "integer", "minimum": 1, "maximum": 600}
		}
		fields["currentRemainingMonths"] = term()
		fields["newTermMonths"] = term()
		fields["currentMonthlyPI"] = positiveUSD()
		fields["closingCosts"] = nonNegativeUSD()
		fields["discountPoints"] = nonNegativeUSD()
		fields["cashOutAmount"] = nonNegativeUSD()
		fields["appraisedValue"] = positiveUSD()
		fields["pmiDropRule"] = schema{"type": "string", "enum": []string{"manual", "hpa_78_scheduled"}}
		newPMI := func() schema {
			return schema{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"monthly"},
				"properties": schema{
					"monthly": nonNegativeUSD(),
					"months":  schema{"type": "integer", "minimum": 0, "maximum": 600},
				},
				"oneOf": []schema{
					{
						"properties": schema{
							"monthly": schema{"properties": schema{"amount": schema{"type": "string", "pattern": `^-?0(\.0{1,2})?$`}}},
							"months":  schema{"const": 0},
						},
					},
					{
						"properties": schema{
							"monthly": schema{"properties": schema{"amount": schema{"type": "string", "not": schema{"pattern": `^(-|0(\.0{1,2})?$)`}}}},
							"months":  schema{"type": "integer", "minimum": 0, "maximum": 600},
						},
					},
				},
			}
		}
		fields["currentPMI"] = mortgagePMIQuoteSchema()
		fields["newPMI"] = newPMI()
		fields["horizonMonths"] = schema{"type": "integer", "minimum": 0, "maximum": 600}
		fields["annualOpportunityRate"] = schema{
			"type":        "number",
			"minimum":     0,
			"maximum":     1,
			"description": "Optional effective annual investment opportunity cost discount rate as a fraction in [0, 1] on the 0.000001 grid.",
		}
		fields["federalTax"] = schema{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"marginalRateBps", "itemizing"},
			"description":          "Optional federal after-tax mortgage interest deduction (IRC §163(h)(3)) and refinance discount-point amortization (IRC §461(g)) settings. acquisitionDebtLimit defaults to $750,000.00; unamortizedOldPoints defaults to $0.00.",
			"properties": schema{
				"marginalRateBps": schema{
					"type":        "integer",
					"minimum":     0,
					"maximum":     10000,
					"description": "Federal marginal ordinary income tax rate in basis points (0 to 10000; e.g., 2400 for 24%, 3500 for 35%).",
				},
				"itemizing": schema{
					"type":        "boolean",
					"description": "Whether the household itemizes deductions; false produces after-tax savings identical to pre-tax savings.",
				},
				"acquisitionDebtLimit": nonNegativeUSD(),
				"unamortizedOldPoints": nonNegativeUSD(),
			},
		}
		fields["specialCircumstances"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items": schema{"type": "string", "enum": []string{
				"adjustable_rate", "balloon", "cash_out", "fha_or_va",
				"interest_only", "opportunity_cost", "prepayment_penalty", "tax_deduction",
			}},
		}
		root["oneOf"] = []schema{
			{"required": []string{"loanId"}, "properties": schema{"currentBalance": false}},
			{"required": []string{"currentBalance", "currentAnnualRate", "currentRemainingMonths"}, "properties": schema{"loanId": false}},
		}
		root["allOf"] = []schema{
			{
				"oneOf": []schema{
					{
						"required": []string{"pmiDropRule", "appraisedValue"},
						"properties": schema{
							"pmiDropRule":    schema{"const": "hpa_78_scheduled"},
							"appraisedValue": positiveUSD(),
						},
					},
					{
						"properties": schema{
							"pmiDropRule": schema{"const": "manual"},
							"newPMI":      mortgagePMIQuoteSchema(),
						},
					},
				},
			},
		}
		return
	}

	fields["status"] = schema{"type": "string", "enum": []string{
		"complete", "no_outstanding_balance", "unsupported", "insufficient_input",
	}}
	fields["reasons"] = schema{
		"type":        "array",
		"minItems":    1,
		"uniqueItems": true,
		"items": schema{"type": "string", "enum": []string{
			"adjustable_rate", "balloon", "cash_out", "fha_or_va",
			"interest_only", "opportunity_cost", "payment_schedule_mismatch",
			"prepayment_penalty", "tax_deduction",
		}},
	}
	fields["missing"] = schema{
		"type":        "array",
		"minItems":    1,
		"maxItems":    2,
		"uniqueItems": true,
		"items":       schema{"type": "string", "enum": []string{"/currentPMI", "/newPMI"}},
	}

	for _, side := range []string{"keep", "refinance"} {
		sideFields := fields[side].(schema)["properties"].(schema)
		sideFields["payoffMonth"] = schema{"type": "integer", "minimum": 1, "maximum": 600}
	}
	fields["atHorizon"].(schema)["properties"].(schema)["month"] = schema{"type": "integer", "minimum": 0, "maximum": 600}
	fields["atOldPayoff"].(schema)["properties"].(schema)["month"] = schema{"type": "integer", "minimum": 1, "maximum": 600}
	fields["atFullPayoff"].(schema)["properties"].(schema)["month"] = schema{"type": "integer", "minimum": 1, "maximum": 600}

	nullableMonth := func() schema {
		return schema{"oneOf": []schema{
			{"type": "integer", "minimum": 1, "maximum": 600},
			{"type": "null"},
		}}
	}
	fields["netCashProceeds"] = planwire.USDSchema()
	fields["newLtvBps"] = schema{"type": "integer", "minimum": 0}
	fields["derivedNewPmiMonths"] = schema{"type": "integer", "minimum": 0, "maximum": 600}
	fields["cashFlowBreakEvenMonth"] = nullableMonth()
	fields["netWorthBreakEvenMonth"] = nullableMonth()
	fields["netWorthReversalMonth"] = nullableMonth()
	fields["npvBreakEvenMonth"] = nullableMonth()
	fields["npvReversalMonth"] = nullableMonth()
	fields["afterTaxBreakEvenMonth"] = nullableMonth()
	fields["afterTaxReversalMonth"] = nullableMonth()

	completeFields := []string{
		"keep", "refinance",
		"cashFlowBreakEvenMonth", "netWorthBreakEvenMonth", "netWorthReversalMonth",
		"atHorizon", "atOldPayoff", "atFullPayoff",
	}
	completeOptionalFields := []string{
		"netCashProceeds", "newLtvBps", "derivedNewPmiMonths",
		"npvBreakEvenMonth", "npvReversalMonth",
		"afterTaxBreakEvenMonth", "afterTaxReversalMonth",
	}
	branch := func(status string, required, absent []string) schema {
		props := schema{"status": schema{"const": status}}
		for _, k := range absent {
			props[k] = false
		}
		return schema{"properties": props, "required": append([]string{"status"}, required...)}
	}
	allWithout := func(keep []string) []string {
		all := append(append([]string{"reasons", "missing"}, completeFields...), completeOptionalFields...)
		out := make([]string, 0, len(all))
		for _, k := range all {
			skip := false
			for _, j := range keep {
				if k == j {
					skip = true
					break
				}
			}
			if !skip {
				out = append(out, k)
			}
		}
		return out
	}
	completeAllowed := append(append([]string{}, completeFields...), completeOptionalFields...)
	root["oneOf"] = []schema{
		branch("complete", completeFields, allWithout(completeAllowed)),
		branch("no_outstanding_balance", nil, allWithout(nil)),
		branch("unsupported", []string{"reasons"}, allWithout([]string{"reasons"})),
		branch("insufficient_input", []string{"missing"}, allWithout([]string{"missing"})),
	}
}
