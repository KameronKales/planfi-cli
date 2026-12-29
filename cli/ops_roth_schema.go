package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

func init() {
	registerOperationSchema("compare-roth-conversions", rothConversionContractSchema)
}

// Match the Go operation's request bounds and status-dependent result fields
// while keeping root properties visible for compact schemas and generated clients.
func rothConversionContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	exclusions := []string{"state_tax", "preferential_gains", "niit", "itemized_deductions", "irmaa_appeal"}
	nonnegativeUSD := schema{"allOf": []schema{
		planwire.USDSchema(),
		{"properties": schema{"amount": schema{"pattern": `^([^-]|-0(\.0{1,2})?$)`}}},
	}}
	if request {
		fields["scenario"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		fields["accountIds"] = schema{
			"type":        "array",
			"minItems":    1,
			"uniqueItems": true,
			"items":       schema{"type": "string", "minLength": 1, "pattern": `\S`},
		}
		fields["expectedRevisions"] = schema{
			"type":                 "object",
			"additionalProperties": schema{"type": "string", "minLength": 1},
		}
		fields["sourceId"] = schema{"type": "string", "minLength": 1}
		fields["destinationId"] = schema{"type": "string", "minLength": 1}
		fields["month"] = schema{"type": "integer", "minimum": 1, "maximum": 12}
		fields["amounts"] = schema{"type": "array", "maxItems": 16, "items": nonnegativeUSD}
		fields["preferentialIncome"] = nonnegativeUSD
		fields["netInvestmentIncome"] = nonnegativeUSD
		fields["stateCode"] = schema{"type": "string", "pattern": `^[A-Z]{2}$`}
		fields["stateTaxElection"] = schema{"type": "string", "enum": []string{"full_year_ma_ordinary_fully_taxable", "full_year_fl", "other"}}
		fields["stateBaselineTaxableIncome"] = nonnegativeUSD
		fields["requiredTaxTreatments"] = schema{"type": "array", "items": schema{"type": "string", "enum": exclusions}}
		root["oneOf"] = []schema{
			{
				"required": []string{"plan"},
				"properties": schema{
					"scenario":          false,
					"accountIds":        false,
					"expectedRevisions": false,
				},
			},
			{
				"required":   []string{"scenario"},
				"properties": schema{"plan": false},
			},
		}
		root["dependentRequired"] = schema{
			"accountIds":                 []string{"scenario"},
			"expectedRevisions":          []string{"scenario", "accountIds"},
			"stateTaxElection":           []string{"stateCode"},
			"stateBaselineTaxableIncome": []string{"stateCode"},
		}
		root["allOf"] = []schema{
			{
				"if":   schema{"properties": schema{"stateCode": schema{"const": "FL"}}, "required": []string{"stateCode"}},
				"then": schema{"properties": schema{"stateBaselineTaxableIncome": false}},
			},
			{
				"if":   schema{"properties": schema{"stateTaxElection": schema{"const": "full_year_ma_ordinary_fully_taxable"}}, "required": []string{"stateTaxElection"}},
				"then": schema{"properties": schema{"stateCode": schema{"const": "MA"}}},
			},
			{
				"if":   schema{"properties": schema{"stateTaxElection": schema{"const": "full_year_fl"}}, "required": []string{"stateTaxElection"}},
				"then": schema{"properties": schema{"stateCode": schema{"const": "FL"}}},
			},
		}
		return
	}

	fields["status"] = schema{"type": "string", "enum": []string{"complete", "insufficient_input", "unsupported"}}
	fields["months"] = schema{"type": "integer", "enum": []int{12, 36}}
	fields["rulesVersion"] = schema{"type": "string", "minLength": 1}
	fields["stateCode"] = schema{"type": "string", "pattern": `^[A-Z]{2}$`}
	fields["stateRulesVersion"] = schema{"type": "string", "minLength": 1}
	fields["exclusions"] = schema{"type": "array", "minItems": 1, "items": schema{"type": "string", "enum": exclusions}}
	root["dependentRequired"] = schema{
		"stateCode":         []string{"stateRulesVersion"},
		"stateRulesVersion": []string{"stateCode"},
	}

	threshold := fields["thresholds"].(schema)["items"].(schema)
	thFields := threshold["properties"].(schema)
	thFields["kind"] = schema{"type": "string", "enum": []string{"ordinary_bracket", "marketplace_400_fpl", "medicare_irmaa"}}
	thFields["status"] = schema{"type": "string", "enum": []string{
		"at_threshold", "source_limited", "cash_limited", "rmd_blocked",
		"already_above", "no_next_threshold", "not_applicable",
	}}
	thFields["maxConversion"] = nonnegativeUSD
	thFields["premiumYear"] = schema{"type": "integer", "minimum": 2026}
	thFields["tableEdition"] = schema{"type": "string", "minLength": 1}
	threshold["oneOf"] = []schema{
		{
			"properties": schema{"status": schema{"enum": []string{"at_threshold", "source_limited", "cash_limited", "rmd_blocked"}}},
			"required":   []string{"status", "baselineIncome", "incomeCeiling", "maxConversion"},
		},
		{
			"properties": schema{"status": schema{"const": "already_above"}, "maxConversion": false},
			"required":   []string{"status", "baselineIncome", "incomeCeiling"},
		},
		{
			"properties": schema{"status": schema{"const": "no_next_threshold"}, "incomeCeiling": false, "maxConversion": false},
			"required":   []string{"status", "baselineIncome"},
		},
		{
			"properties": schema{
				"status":         schema{"const": "not_applicable"},
				"baselineIncome": false,
				"incomeCeiling":  false,
				"maxConversion":  false,
				"premiumYear":    false,
				"tableEdition":   false,
			},
			"required": []string{"status"},
		},
	}

	candidate := fields["candidates"].(schema)["items"].(schema)
	candFields := candidate["properties"].(schema)
	candFields["amount"] = nonnegativeUSD
	candFields["reasons"] = schema{
		"type":        "array",
		"minItems":    1,
		"uniqueItems": true,
		"items": schema{"type": "string", "enum": []string{
			"baseline", "ordinary_bracket", "marketplace_400_fpl", "medicare_irmaa", "all_caps", "caller",
		}},
	}
	candFields["status"] = schema{"type": "string", "enum": []string{"evaluated", "source_limited", "cash_limited", "rmd_blocked"}}
	candFields["preferentialTax"] = nonnegativeUSD
	candFields["deltaPreferentialTax"] = nonnegativeUSD
	candFields["niitMagi"] = nonnegativeUSD
	candFields["niitTax"] = nonnegativeUSD
	candFields["deltaNiitTax"] = nonnegativeUSD
	candFields["stateIncomeTax"] = nonnegativeUSD
	candFields["deltaStateIncomeTax"] = nonnegativeUSD
	candidate["oneOf"] = []schema{
		{
			"properties": schema{"status": schema{"const": "evaluated"}},
			"required":   []string{"status", "ordinaryTaxableIncome", "federalIncomeTax", "deltaFederalIncomeTax", "cashAtMonth12", "cashAtHorizon"},
		},
		{
			"properties": schema{
				"status":                schema{"enum": []string{"source_limited", "cash_limited", "rmd_blocked"}},
				"ordinaryTaxableIncome": false,
				"federalIncomeTax":      false,
				"deltaFederalIncomeTax": false,
				"preferentialTax":       false,
				"deltaPreferentialTax":  false,
				"niitMagi":              false,
				"niitTax":               false,
				"deltaNiitTax":          false,
				"stateIncomeTax":        false,
				"deltaStateIncomeTax":   false,
				"cashAtMonth12":         false,
				"cashAtHorizon":         false,
				"marketplaceMagi":       false,
				"marketplaceCredit":     false,
				"marketplaceNetPremium": false,
				"irmaaMagi":             false,
				"irmaaSurcharge":        false,
			},
			"required": []string{"status"},
		},
	}

	root["oneOf"] = []schema{
		{
			"properties": schema{
				"status":     schema{"const": "complete"},
				"issues":     schema{"type": "array", "maxItems": 0},
				"thresholds": schema{"type": "array", "minItems": 3, "maxItems": 3},
				"candidates": schema{"type": "array", "minItems": 1},
			},
			"required": []string{"status", "issues", "thresholds", "candidates"},
		},
		{
			"properties": schema{
				"status":            schema{"enum": []string{"insufficient_input", "unsupported"}},
				"stateCode":         false,
				"stateRulesVersion": false,
				"issues":            schema{"type": "array", "minItems": 1},
				"thresholds":        schema{"type": "array", "maxItems": 0},
				"candidates":        schema{"type": "array", "maxItems": 0},
			},
			"required": []string{"status", "issues", "thresholds", "candidates"},
		},
	}
}
