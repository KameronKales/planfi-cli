package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

// Match the Go operation's request bounds, conditional schedule rate fields,
// and status/issues result invariants while keeping root properties visible
// for compact schemas and generated clients.
func education529ContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	exclusions := []string{
		"state_tax_recapture",
		"state_penalty",
		"niit",
		"additional_tax_exception",
		"beneficiary_change",
	}
	statuses := []string{"complete", "insufficient_input", "unsupported"}
	issueCodes := []string{"missing_evidence", "unsupported_year", "unsupported_treatment", "beneficiary_change"}
	isoDate := func() schema {
		return schema{"type": "string", "format": "date", "pattern": `^[0-9]{4}-[0-9]{2}-[0-9]{2}$`}
	}
	nonNegativeUSD := func() schema {
		return schema{"allOf": []schema{
			planwire.USDSchema(),
			{"properties": schema{"amount": schema{"type": "string", "pattern": `^([^-]|-0(\.0{1,2})?$)`}}},
		}}
	}

	if request {
		fields["accountId"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		fields["asOf"] = isoDate()
		fields["openingBalance"] = nonNegativeUSD()
		fields["openingBasis"] = nonNegativeUSD()
		fields["annualReturnBps"] = schema{"type": "integer", "minimum": -10000, "maximum": 10000}
		fields["tuitionInflationBps"] = schema{"type": "integer", "minimum": -10000, "maximum": 10000}
		fields["ordinaryFederalRateBps"] = schema{"type": "integer", "minimum": 0, "maximum": 10000}
		fields["liquidationPenaltyWaiverAmount"] = nonNegativeUSD()
		fields["requiredTreatments"] = schema{
			"type":  "array",
			"items": schema{"type": "string", "enum": exclusions},
		}
		years := fields["years"].(schema)
		years["maxItems"] = 50
		yearItem := years["items"].(schema)["properties"].(schema)
		yearItem["contribution"] = nonNegativeUSD()
		yearItem["qualifiedExpenseAtAsOfPrices"] = nonNegativeUSD()

		rollover := fields["rollover"].(schema)["properties"].(schema)
		rollover["accountOpenedOn"] = isoDate()
		rollover["beneficiaryAgeAtYearEnd"] = schema{"type": "integer", "minimum": 0}
		rollover["seasonedBalance"] = nonNegativeUSD()
		rollover["beneficiaryCompensation"] = nonNegativeUSD()
		rollover["traditionalContributionsThisYear"] = nonNegativeUSD()
		rollover["rothContributionsThisYear"] = nonNegativeUSD()
		rollover["priorRolloversThisYear"] = nonNegativeUSD()
		rollover["priorLifetimeRollovers"] = nonNegativeUSD()
		rollover["scheduleYears"] = schema{"type": "integer", "minimum": 1, "maximum": 10}

		root["allOf"] = []schema{
			{
				"oneOf": []schema{
					{"required": []string{"accountId"}},
					{
						"properties": schema{"accountId": false},
						"required":   []string{"asOf", "openingBalance"},
					},
				},
			},
			{
				"oneOf": []schema{
					{"properties": schema{"years": schema{"type": "array", "maxItems": 0}}},
					{
						"properties": schema{"years": schema{"type": "array", "minItems": 1}},
						"required":   []string{"annualReturnBps", "tuitionInflationBps"},
					},
				},
			},
		}
		return
	}

	fields["status"] = schema{"type": "string", "enum": statuses}
	fields["decisionDate"] = isoDate()
	fields["decisionYear"] = schema{"type": "integer"}
	fields["rulesVersion"] = schema{"type": "string", "minLength": 1}
	account := fields["account"].(schema)["properties"].(schema)
	account["accountId"] = schema{"type": "string", "minLength": 1}
	account["revision"] = schema{"type": "integer", "minimum": 1}
	account["asOf"] = isoDate()
	account["statementAsOf"] = isoDate()
	account["balanceSource"] = schema{"type": "string", "enum": []string{"account", "override"}}
	account["basisSource"] = schema{"type": "string", "enum": []string{"statement", "ledger", "override", "unknown"}}
	account["openedOnSource"] = schema{"type": "string", "enum": []string{"account", "override", "unknown"}}
	account["basisAnchorDate"] = isoDate()
	account["beneficiary"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
	account["siblingBeneficiaryAccountIds"] = schema{
		"type":     "array",
		"minItems": 1,
		"items":    schema{"type": "string", "minLength": 1, "pattern": `\S`},
	}
	account["sharedBeneficiaryWarning"] = schema{"type": "string", "minLength": 1}
	fields["exclusions"] = schema{
		"type":     "array",
		"minItems": len(exclusions),
		"maxItems": len(exclusions),
		"items":    schema{"type": "string", "enum": exclusions},
	}

	issue := fields["issues"].(schema)["items"].(schema)["properties"].(schema)
	issue["code"] = schema{"type": "string", "enum": issueCodes}
	issue["pointer"] = schema{"type": "string", "minLength": 1}
	issue["message"] = schema{"type": "string", "minLength": 1}

	row := fields["rows"].(schema)["items"].(schema)["properties"].(schema)
	row["date"] = isoDate()
	row["openingBalance"] = nonNegativeUSD()
	row["contribution"] = nonNegativeUSD()
	row["expense"] = nonNegativeUSD()
	row["funded"] = nonNegativeUSD()
	row["shortfall"] = nonNegativeUSD()
	row["closingBalance"] = nonNegativeUSD()

	fields["totalExpense"] = nonNegativeUSD()
	fields["totalFunded"] = nonNegativeUSD()
	fields["totalShortfall"] = nonNegativeUSD()
	fields["leftoverBalance"] = nonNegativeUSD()

	rollover := fields["rollover"].(schema)["properties"].(schema)
	rollover["status"] = schema{"type": "string", "enum": statuses}
	rolloverSchedule := rollover["schedule"].(schema)
	rolloverSchedule["minItems"] = 1
	rolloverSchedule["maxItems"] = 10
	scheduleItem := rolloverSchedule["items"].(schema)["properties"].(schema)
	scheduleItem["date"] = isoDate()
	scheduleItem["taxYear"] = schema{"type": "integer"}
	scheduleItem["limitBasis"] = schema{"type": "string", "enum": []string{"statutory", "projected_flat"}}
	scheduleItem["transferable"] = nonNegativeUSD()
	scheduleItem["cumulativeTransferred"] = nonNegativeUSD()
	scheduleItem["remaining529"] = nonNegativeUSD()

	liquidation := fields["liquidation"].(schema)["properties"].(schema)
	liquidation["status"] = schema{"type": "string", "enum": statuses}
	liquidation["gross"] = nonNegativeUSD()
	liquidation["penaltyWaiverApplied"] = nonNegativeUSD()

	hybrid := fields["hybridLiquidation"].(schema)["properties"].(schema)
	hybrid["status"] = schema{"type": "string", "enum": statuses}

	root["oneOf"] = []schema{
		{
			"properties": schema{
				"status": schema{"const": "complete"},
				"issues": schema{"type": "array", "maxItems": 0},
			},
			"required": []string{"status", "issues"},
		},
		{
			"properties": schema{
				"status": schema{"enum": []string{"insufficient_input", "unsupported"}},
				"issues": schema{"type": "array", "minItems": 1},
			},
			"required": []string{"status", "issues"},
		},
	}
}
