package cli

func init() {
	registerOperationSchema("compare-rmd-schedule", rmdScheduleContractSchema)
}

// Match the Go operation's calendar, age, account, QCD and status-dependent
// result boundaries. Relative dates, funding checks, aggregate limits and
// arithmetic bounds still require the planning engine.
func rmdScheduleContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	specialCodes := []string{
		"inherited_account", "still_working_deferral", "first_year_april_deferral",
		"mixed_ira_basis", "post_70_5_deduction_offset", "split_interest_qcd",
		"ongoing_sep_simple", "cross_account_rmd_funding", "beneficiary_change",
	}
	if request {
		fields["scenarioId"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		fields["ownerId"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		fields["accountIds"] = schema{
			"type":        "array",
			"minItems":    1,
			"uniqueItems": true,
			"items":       schema{"type": "string", "minLength": 1, "pattern": `\S`},
		}
		fields["ownerBirthDate"] = schema{"type": "string", "format": "date"}
		owners := fields["owners"].(schema)
		owners["minItems"] = 1
		ownerProps := owners["items"].(schema)["properties"].(schema)
		ownerProps["id"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		ownerProps["birthDate"] = schema{"type": "string", "format": "date"}
		fields["firstCalendarYear"] = schema{"type": "integer", "minimum": 2026}
		fields["years"] = schema{"type": "integer", "minimum": 1, "maximum": 50}
		fields["includeSavedQcds"] = schema{"type": "boolean"}
		fields["iraRmdMode"] = schema{"type": "string", "enum": []string{"per_account", "aggregate"}}
		fields["iraFundingOrder"] = schema{
			"type":        "array",
			"minItems":    1,
			"uniqueItems": true,
			"items":       schema{"type": "string", "minLength": 1, "pattern": `\S`},
		}
		fields["deferFirstRmd"] = schema{"type": "boolean"}
		actuals := fields["actualDistributions"].(schema)
		actualProps := actuals["items"].(schema)["properties"].(schema)
		actualProps["accountId"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		actualProps["calendarYear"] = schema{"type": "integer", "minimum": 2026}
		actualAmt := actualProps["amount"].(schema)["properties"].(schema)
		actualAmt["amount"] = schema{"type": "string", "pattern": `^((0|[1-9][0-9]*)(\.[0-9]{1,2})?|-0(\.0{1,2})?)$`}

		accounts := fields["accounts"].(schema)
		accounts["minItems"] = 1
		acctProps := accounts["items"].(schema)["properties"].(schema)
		acctProps["id"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		acctProps["ownerId"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		acctProps["type"] = schema{"type": "string", "enum": []string{"traditional_ira", "workplace_pretax"}}
		balProps := acctProps["priorDecemberBalance"].(schema)["properties"].(schema)
		balProps["amount"] = schema{"type": "string", "pattern": `^((0|[1-9][0-9]*)(\.[0-9]{1,2})?|-0(\.0{1,2})?)$`}
		acctProps["annualReturnBps"] = schema{"type": "integer", "minimum": -10000, "maximum": 10000, "default": 0}
		acctProps["soleSpouseBirthDate"] = schema{"type": "string", "format": "date"}
		acctProps["deferFirstRmd"] = schema{"type": "boolean"}

		gifts := fields["qcdElections"].(schema)
		giftProps := gifts["items"].(schema)["properties"].(schema)
		giftProps["accountId"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		giftProps["date"] = schema{"type": "string", "format": "date"}
		amtProps := giftProps["amount"].(schema)["properties"].(schema)
		amtProps["amount"] = schema{"type": "string", "pattern": `^(([1-9][0-9]*)(\.[0-9]{1,2})?|0\.(0[1-9]|[1-9][0-9]?))$`}
		giftProps["qualification"] = schema{"type": "string", "const": "direct_eligible_charity_no_offset"}

		fields["specialCircumstances"].(schema)["items"] = schema{"type": "string", "enum": specialCodes}
		root["anyOf"] = []schema{
			{"required": []string{"scenarioId"}, "properties": schema{"owners": false}},
			{"required": []string{"scenarioId", "owners"}, "properties": schema{"ownerBirthDate": false, "ownerId": false}},
			{"required": []string{"ownerBirthDate", "accounts"}, "properties": schema{"owners": false}},
			{"required": []string{"ownerBirthDate", "accountIds"}, "properties": schema{"owners": false}},
			{"required": []string{"owners", "accounts"}, "properties": schema{"ownerBirthDate": false, "ownerId": false}},
			{"required": []string{"owners", "accountIds"}, "properties": schema{"ownerBirthDate": false, "ownerId": false}},
		}
		root["dependentRequired"] = schema{
			"includeSavedQcds": []string{"scenarioId"},
		}
		return
	}

	row := fields["rows"].(schema)["items"].(schema)
	rowProps := row["properties"].(schema)
	rowProps["calendarYear"] = schema{"type": "integer", "minimum": 2026}
	rowProps["ownerId"] = schema{"type": "string", "minLength": 1}
	rowProps["ownerAge"] = schema{"type": "integer", "minimum": 0, "maximum": 120}
	rowProps["accountId"] = schema{"type": "string", "minLength": 1}
	rowProps["table"] = schema{"type": "string", "enum": []string{"II", "III"}}
	rowProps["divisor"] = schema{"type": "number", "exclusiveMinimum": 0}
	row["dependentRequired"] = schema{"table": []string{"divisor"}, "divisor": []string{"table"}}

	unsupProps := fields["unsupportedElections"].(schema)["items"].(schema)["properties"].(schema)
	unsupProps["code"] = schema{"type": "string", "enum": append(append([]string{}, specialCodes...), "qcd_year_unsupported")}
	unsupProps["pointer"] = schema{"type": "string", "pattern": `^/`}
	unsupProps["message"] = schema{"type": "string", "minLength": 1}

	claimingStatusFields(root, "complete", []string{"totals"}, "unsupported", nil)
	root["if"] = schema{"properties": schema{"status": schema{"const": "complete"}}}
	root["then"] = schema{"properties": schema{"rows": schema{"minItems": 1}, "unsupportedElections": schema{"maxItems": 0}}}
	root["else"] = schema{"properties": schema{"rows": schema{"maxItems": 0}, "unsupportedElections": schema{"minItems": 1}}}
}
