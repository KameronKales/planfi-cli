package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

func init() {
	registerOperationSchema("compare-hsa-strategy", hsaStrategyContractSchema)
	for _, name := range []string{"save-hsa-receipt", "list-hsa-receipts", "archive-hsa-receipt"} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			hsaReceiptContractSchema(root, opName, request)
		})
	}
}

// Match the Go HSA strategy comparison operation's input source modes (inline,
// saved hsaAccountId, saved scenario), rate/age bounds, nullable breakEvenYear,
// and status-discriminated result fields.
func hsaStrategyContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	exclusions := []string{
		"state_tax",
		"niit",
		"spousal_hsa_allocation",
		"last_month_rule",
		"medicare_retroactive_lookback",
		"contribution_limit_indexing",
		"itemized_medical_deduction",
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
	rate := func(max float64, desc string) schema {
		return schema{"type": "number", "minimum": 0, "maximum": max, "description": desc}
	}

	fields["startYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2200}
	fields["horizonYears"] = schema{"type": "integer", "minimum": 1, "maximum": 50}
	fields["medicareEnrollmentAge"] = schema{"type": "integer", "minimum": 65, "maximum": 100}
	fields["terminalWithdrawalKind"] = schema{"type": "string", "enum": []string{"qualified_medical", "shoebox_then_nonqualified"}}

	if request {
		lastMonthRule := func() schema {
			return schema{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"eligibleDec1", "satisfiesTestingPeriod"},
				"properties": schema{
					"eligibleDec1":           schema{"type": "boolean"},
					"satisfiesTestingPeriod": schema{"type": "boolean"},
				},
			}
		}
		fields["scenario"] = schema{"type": "string", "minLength": 1}
		fields["hsaAccountId"] = schema{"type": "string", "minLength": 1}
		fields["ownerAge"] = schema{"type": "integer", "minimum": 18, "maximum": 100}
		fields["state"] = schema{"type": "string", "enum": usStates}
		fields["coverage"] = schema{"type": "string", "enum": []string{"self_only", "family"}}
		fields["firstYearEligibleMonths"] = schema{"type": "integer", "minimum": 0, "maximum": 12}
		fields["medicarePartAEffectiveMonth"] = schema{"type": "integer", "minimum": 1, "maximum": 12}
		fields["lastMonthRule"] = lastMonthRule()
		fields["openingHsaBalance"] = nonNegativeUSD()
		fields["existingUnreimbursedReceipts"] = nonNegativeUSD()
		fields["annualEmployerContribution"] = nonNegativeUSD()
		fields["annualEmployeeContribution"] = nonNegativeUSD()
		fields["contributionChannel"] = schema{"type": "string", "enum": []string{"payroll_section_125", "direct_form_8889"}}
		fields["payrollFicaRate"] = rate(0.0765, "Payroll FICA tax rate fraction in [0, 0.0765] on the 0.000001 grid.")
		fields["annualQualifiedMedicalExpenses"] = nonNegativeUSD()
		fields["annualMedicalExpenseGrowthRate"] = rate(0.25, "Annual medical expense growth fraction in [0, 0.25] on the 0.000001 grid.")
		fields["hsaAnnualReturn"] = rate(1, "Expected annual HSA investment return fraction in [0, 1] on the 0.000001 grid.")
		fields["alternativeAnnualReturn"] = rate(1, "Expected annual alternative account total return fraction in [0, 1] on the 0.000001 grid.")
		fields["alternativeAnnualYieldRate"] = rate(1, "Expected annual taxable yield fraction in [0, alternativeAnnualReturn] on the 0.000001 grid.")
		fields["alternativeYieldTaxKind"] = schema{"type": "string", "enum": []string{"qualified_dividend", "ordinary_interest"}}
		fields["currentOrdinaryMarginalRate"] = rate(1, "Current federal ordinary marginal tax rate fraction in [0, 1] on the 0.000001 grid.")
		fields["longTermCapitalGainsRate"] = rate(1, "Federal long-term capital gains and qualified dividend rate fraction in [0, 1] on the 0.000001 grid.")
		fields["horizonOrdinaryMarginalRate"] = rate(1, "Horizon federal ordinary marginal tax rate fraction in [0, 1] on the 0.000001 grid.")
		fields["requiredTaxTreatments"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       schema{"type": "string", "enum": exclusions},
		}
		fields["spouse"] = schema{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"ownerAge"},
			"properties": schema{
				"ownerAge":                    schema{"type": "integer", "minimum": 18, "maximum": 100},
				"firstYearEligibleMonths":     schema{"type": "integer", "minimum": 0, "maximum": 12},
				"medicareEnrollmentAge":       schema{"type": "integer", "minimum": 65, "maximum": 100},
				"medicarePartAEffectiveMonth": schema{"type": "integer", "minimum": 1, "maximum": 12},
				"lastMonthRule":               lastMonthRule(),
				"openingHsaBalance":           nonNegativeUSD(),
				"annualEmployerContribution":  nonNegativeUSD(),
				"annualEmployeeContribution":  nonNegativeUSD(),
				"contributionChannel":         schema{"type": "string", "enum": []string{"payroll_section_125", "direct_form_8889"}},
				"payrollFicaRate":             rate(0.0765, "Spouse payroll FICA tax rate fraction in [0, 0.0765] on the 0.000001 grid."),
				"primaryFamilyLimitShare":     nonNegativeUSD(),
			},
		}

		inlineRequired := []string{
			"startYear",
			"ownerAge",
			"horizonYears",
			"openingHsaBalance",
			"existingUnreimbursedReceipts",
			"annualEmployerContribution",
			"annualEmployeeContribution",
			"annualQualifiedMedicalExpenses",
			"hsaAnnualReturn",
			"alternativeAnnualReturn",
			"alternativeAnnualYieldRate",
			"alternativeYieldTaxKind",
			"currentOrdinaryMarginalRate",
			"longTermCapitalGainsRate",
			"terminalWithdrawalKind",
		}
		savedAccountRequired := []string{
			"hsaAccountId",
			"startYear",
			"ownerAge",
			"horizonYears",
			"annualEmployerContribution",
			"annualEmployeeContribution",
			"annualQualifiedMedicalExpenses",
			"hsaAnnualReturn",
			"alternativeAnnualReturn",
			"alternativeAnnualYieldRate",
			"alternativeYieldTaxKind",
			"currentOrdinaryMarginalRate",
			"longTermCapitalGainsRate",
			"terminalWithdrawalKind",
		}
		savedScenarioRequired := []string{
			"scenario",
			"horizonYears",
			"existingUnreimbursedReceipts",
			"alternativeAnnualReturn",
			"alternativeAnnualYieldRate",
			"alternativeYieldTaxKind",
			"longTermCapitalGainsRate",
			"terminalWithdrawalKind",
		}
		root["oneOf"] = []schema{
			{
				"required":   inlineRequired,
				"properties": schema{"scenario": false, "hsaAccountId": false},
			},
			{
				"required":   savedAccountRequired,
				"properties": schema{"scenario": false, "openingHsaBalance": false},
			},
			{
				"required": savedScenarioRequired,
			},
		}
		return
	}

	fields["status"] = schema{"type": "string", "enum": []string{"complete", "insufficient_input", "unsupported"}}
	fields["horizonOwnerAge"] = schema{"type": "integer", "minimum": 18, "maximum": 149}
	fields["rulesVersion"] = schema{"type": "string", "minLength": 1}
	fields["exclusions"] = schema{
		"type":        "array",
		"minItems":    len(exclusions) - 3,
		"maxItems":    len(exclusions),
		"uniqueItems": true,
		"items":       schema{"type": "string", "enum": exclusions},
	}
	fields["breakEvenYear"] = schema{"oneOf": []schema{
		{"type": "integer", "minimum": 1, "maximum": 50},
		{"type": "null"},
	}}

	yearItem := fields["years"].(schema)["items"].(schema)
	yearFields := yearItem["properties"].(schema)
	yearFields["year"] = schema{"type": "integer", "minimum": 1, "maximum": 50}
	yearFields["calendarYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2250}
	yearFields["ownerAge"] = schema{"type": "integer", "minimum": 18, "maximum": 149}

	completeFields := []string{
		"totalQualifiedMedicalExpenses",
		"contributions",
		"spendNow",
		"investAndDefer",
		"netAdvantage",
		"breakEvenYear",
		"qualifiedMedicalNetAdvantage",
		"shoeboxThenNonQualifiedNetAdvantage",
	}
	nonCompleteProps := schema{
		"status": schema{"enum": []string{"insufficient_input", "unsupported"}},
		"issues": schema{"type": "array", "minItems": 1},
		"years":  schema{"type": "array", "maxItems": 0},
	}
	for _, k := range completeFields {
		nonCompleteProps[k] = false
	}
	root["oneOf"] = []schema{
		{
			"properties": schema{
				"status": schema{"const": "complete"},
				"issues": schema{"type": "array", "maxItems": 0},
				"years":  schema{"type": "array", "minItems": 1},
			},
			"required": append([]string{"status", "issues", "years"}, completeFields...),
		},
		{
			"properties": nonCompleteProps,
			"required":   []string{"status", "issues", "years"},
		},
	}
}

const hsaReceiptSlugPattern = `^[a-z0-9][a-z0-9._-]{0,63}$`

func hsaReceiptObjectSchema(saveRequest bool) schema {
	archivedSchema := schema{"type": "boolean"}
	if saveRequest {
		archivedSchema = schema{"const": false}
	}
	return objectSchema(schema{
		"id":               schema{"type": "string", "pattern": hsaReceiptSlugPattern},
		"hsaAccountId":     schema{"type": "string", "minLength": 1},
		"serviceDate":      schema{"type": "string", "format": "date"},
		"provider":         schema{"type": "string", "minLength": 1, "maxLength": 120},
		"description":      schema{"type": "string", "maxLength": 240},
		"amount":           positiveUSDSchema(),
		"reimbursedAmount": nonNegativeUSDSchema(),
		"reimbursedOn":     schema{"type": "string", "format": "date"},
		"archived":         archivedSchema,
	}, "id", "hsaAccountId", "serviceDate", "provider", "amount")
}

func hsaReceiptRecordSchema(target schema) {
	fields := target["properties"].(schema)
	fields["receipt"] = hsaReceiptObjectSchema(false)
	fields["revision"] = schema{"type": "string", "minLength": 1}
	fields["unreimbursedAmount"] = nonNegativeUSDSchema()
}

func hsaReceiptContractSchema(root schema, name string, request bool) {
	if !request {
		if name == "list-hsa-receipts" {
			hsaReceiptRecordSchema(root["items"].(schema))
			return
		}
		hsaReceiptRecordSchema(root)
		return
	}

	fields := root["properties"].(schema)
	switch name {
	case "save-hsa-receipt":
		fields["receipt"] = hsaReceiptObjectSchema(true)
		fields["revision"] = schema{"type": "string"}
	case "list-hsa-receipts":
		fields["hsaAccountId"] = schema{"type": "string", "minLength": 1}
		fields["unreimbursedOnly"] = schema{"type": "boolean"}
		fields["includeArchived"] = schema{"type": "boolean"}
	case "archive-hsa-receipt":
		fields["id"] = schema{"type": "string", "pattern": hsaReceiptSlugPattern}
		fields["revision"] = schema{"type": "string", "minLength": 1}
	}
}
