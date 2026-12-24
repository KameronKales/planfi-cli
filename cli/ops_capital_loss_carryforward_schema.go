package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

func init() {
	registerOperationSchema("project-capital-loss-carryforward", capitalLossCarryforwardContractSchema)
}

func capitalLossCarryforwardContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	filingStatuses := []string{"single", "married_joint", "head_of_household", "married_separate"}
	exclusions := []string{
		"state_tax",
		"negative_taxable_income_worksheet",
		"death_carryforward_expiration",
	}
	issueCodes := []string{
		"unsupported_tax_year",
		"state_tax",
		"negative_taxable_income_worksheet",
		"death_carryforward_expiration",
	}
	nonNegativeUSD := func() schema {
		return schema{"allOf": []schema{
			planwire.USDSchema(),
			{"properties": schema{"amount": schema{"type": "string", "pattern": `^([^-]|-0(\.0{1,2})?$)`}}},
		}}
	}

	if request {
		fields["startTaxYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2200}
		fields["years"] = schema{"type": "integer", "minimum": 1, "maximum": 40}
		fields["filingStatus"] = schema{"type": "string", "enum": filingStatuses}
		for _, key := range []string{
			"openingShortTermLoss",
			"openingLongTermLoss",
			"annualRealizedShortTermGains",
			"annualRealizedLongTermGains",
			"annualNewShortTermLosses",
			"annualNewLongTermLosses",
		} {
			fields[key] = nonNegativeUSD()
		}
		fields["requiredTaxTreatments"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       schema{"type": "string", "enum": exclusions},
		}
		overrides := fields["yearOverrides"].(schema)
		overrides["maxItems"] = 40
		ovProps := overrides["items"].(schema)["properties"].(schema)
		ovProps["taxYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2239}
		ovProps["filingStatus"] = schema{"type": "string", "enum": filingStatuses}
		for _, key := range []string{
			"realizedShortTermGains",
			"realizedLongTermGains",
			"newShortTermLosses",
			"newLongTermLosses",
		} {
			ovProps[key] = nonNegativeUSD()
		}
		return
	}

	fields["status"] = schema{"type": "string", "enum": []string{"complete", "unsupported"}}
	fields["startTaxYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2200}
	fields["years"] = schema{"type": "integer", "minimum": 1, "maximum": 40}
	fields["filingStatus"] = schema{"type": "string", "enum": filingStatuses}
	fields["rulesVersion"] = schema{"type": "string", "minLength": 1}
	fields["ordinaryLossDeductionCap"] = nonNegativeUSD()
	fields["capRuleBasis"] = schema{"type": "string", "const": "statutory_unindexed"}
	fields["exclusions"] = schema{
		"type":     "array",
		"minItems": len(exclusions),
		"maxItems": len(exclusions),
		"items":    schema{"type": "string", "enum": exclusions},
	}

	issueProps := fields["issues"].(schema)["items"].(schema)["properties"].(schema)
	issueProps["code"] = schema{"type": "string", "enum": issueCodes}
	issueProps["pointer"] = schema{"type": "string", "pattern": `^/`}
	issueProps["message"] = schema{"type": "string", "minLength": 1}

	rowProps := fields["rows"].(schema)["items"].(schema)["properties"].(schema)
	rowProps["yearIndex"] = schema{"type": "integer", "minimum": 1, "maximum": 40}
	rowProps["taxYear"] = schema{"type": "integer", "minimum": 2026, "maximum": 2239}
	rowProps["filingStatus"] = schema{"type": "string", "enum": filingStatuses}
	rowProps["capRuleBasis"] = schema{"type": "string", "const": "statutory_unindexed"}
	for _, key := range []string{
		"ordinaryLossDeductionCap",
		"openingShortTermLoss",
		"openingLongTermLoss",
		"openingTotalLoss",
		"realizedShortTermGains",
		"realizedLongTermGains",
		"newShortTermLosses",
		"newLongTermLosses",
		"newTotalLosses",
		"shortTermLossAppliedToGain",
		"longTermLossAppliedToGain",
		"shortTermGainsOffset",
		"longTermGainsOffset",
		"gainsOffset",
		"taxableShortTermGain",
		"taxableLongTermGain",
		"shortTermOrdinaryOffset",
		"longTermOrdinaryOffset",
		"ordinaryOffset",
		"endingShortTermLoss",
		"endingLongTermLoss",
		"endingTotalLoss",
	} {
		rowProps[key] = nonNegativeUSD()
	}

	totalsProps := fields["totals"].(schema)["properties"].(schema)
	totalsProps["exhaustedTaxYear"] = schema{"type": "integer", "minimum": 2026, "maximum": 2239}
	for _, key := range []string{
		"initialShortTermLoss",
		"initialLongTermLoss",
		"initialTotalLoss",
		"totalNewShortTermLosses",
		"totalNewLongTermLosses",
		"totalNewLosses",
		"totalShortTermGainsOffset",
		"totalLongTermGainsOffset",
		"totalGainsOffset",
		"totalShortTermOrdinaryOffset",
		"totalLongTermOrdinaryOffset",
		"totalOrdinaryOffset",
		"finalShortTermLoss",
		"finalLongTermLoss",
		"finalTotalLoss",
	} {
		totalsProps[key] = nonNegativeUSD()
	}

	root["oneOf"] = []schema{
		{
			"properties": schema{
				"status": schema{"const": "complete"},
				"issues": schema{"type": "array", "maxItems": 0},
				"rows":   schema{"type": "array", "minItems": 1, "maxItems": 40},
			},
			"required": []string{"status", "issues", "rows", "totals"},
		},
		{
			"properties": schema{
				"status": schema{"const": "unsupported"},
				"issues": schema{"type": "array", "minItems": 1},
				"rows":   schema{"type": "array", "maxItems": 0},
			},
			"required": []string{"status", "issues", "rows"},
		},
	}
}
