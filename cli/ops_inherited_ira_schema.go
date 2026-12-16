package cli

func init() {
	registerOperationSchema("compare-inherited-ira", inheritedIRAContractSchema)
}

// Match the Go operation's beneficiary-class, date, account-source, and
// status-dependent result boundaries for compare-inherited-ira. Relative
// calendar dates, RBD determination, and exact cent schedules still require
// the planning engine.
func inheritedIRAContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	specialCodes := []string{
		"successor_beneficiary",
		"multiple_beneficiaries",
		"death_year_rmd_unpaid",
		"spousal_treat_as_own",
		"roth_five_year_nonqualified",
		"mixed_ira_basis",
	}
	if request {
		fields["accountId"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
		fields["accountType"] = schema{"type": "string", "enum": []string{"traditional", "roth"}}
		balProps := fields["priorDecemberBalance"].(schema)["properties"].(schema)
		balProps["amount"] = schema{"type": "string", "pattern": `^((0|[1-9][0-9]*)(\.[0-9]{1,2})?|-0(\.0{1,2})?)$`}
		fields["annualReturnBps"] = schema{"type": "integer", "minimum": -10000, "maximum": 10000, "default": 0}
		fields["ownerBirthDate"] = schema{"type": "string", "format": "date"}
		fields["ownerDeathDate"] = schema{"type": "string", "format": "date"}
		fields["beneficiaryBirthDate"] = schema{"type": "string", "format": "date"}
		fields["beneficiaryClass"] = schema{
			"type": "string",
			"enum": []string{
				"non_edb",
				"surviving_spouse",
				"disabled",
				"chronically_ill",
				"not_more_than_10_years_younger",
				"minor_child",
				"trust",
				"estate",
			},
		}
		fields["firstCalendarYear"] = schema{"type": "integer", "minimum": 1}
		fields["years"] = schema{"type": "integer", "minimum": 1, "maximum": 50}
		fields["specialCircumstances"].(schema)["items"] = schema{"type": "string", "enum": specialCodes}
		root["oneOf"] = []schema{
			{"required": []string{"accountId"}, "properties": schema{"priorDecemberBalance": false}},
			{"required": []string{"accountType", "priorDecemberBalance"}, "properties": schema{"accountId": false}},
		}
		return
	}

	summaryProps := fields["ruleSummary"].(schema)["properties"].(schema)
	summaryProps["accountType"] = schema{"type": "string", "enum": []string{"traditional", "roth"}}
	summaryProps["beneficiaryClass"] = schema{
		"type": "string",
		"enum": []string{
			"non_edb",
			"surviving_spouse",
			"disabled",
			"chronically_ill",
			"not_more_than_10_years_younger",
			"minor_child",
		},
	}
	summaryProps["requiredBeginningDate"] = schema{"type": "string", "format": "date"}
	summaryProps["firstDistributionYear"] = schema{"type": "integer", "minimum": 2021}
	summaryProps["firstRmdYear"] = schema{"type": "integer", "minimum": 2021}
	summaryProps["mandatoryEmptyYear"] = schema{"type": "integer", "minimum": 2030}
	summaryProps["majorityYear"] = schema{"type": "integer", "minimum": 2020}
	summaryProps["tenYearDeadlineYear"] = schema{"type": "integer", "minimum": 2030}

	sched := fields["schedules"].(schema)["items"].(schema)
	schedProps := sched["properties"].(schema)
	schedProps["strategy"] = schema{"type": "string", "enum": []string{"minimum_only", "level_10_year", "lump_sum_year_10"}}
	rows := schedProps["rows"].(schema)
	rows["minItems"] = 1
	row := rows["items"].(schema)
	rowProps := row["properties"].(schema)
	rowProps["calendarYear"] = schema{"type": "integer", "minimum": 2021}
	rowProps["postDeathYear"] = schema{"type": "integer", "minimum": 1}
	rowProps["beneficiaryAge"] = schema{"type": "integer", "minimum": 0, "maximum": 120}
	rowProps["table"] = schema{"type": "string", "const": "I"}
	rowProps["divisor"] = schema{"type": "number", "exclusiveMinimum": 0}
	row["dependentRequired"] = schema{"table": []string{"divisor"}, "divisor": []string{"table"}}

	unsupCodes := append([]string{"pre_2020_death", "trust_beneficiary", "estate_beneficiary"}, specialCodes...)
	unsupProps := fields["unsupportedElections"].(schema)["items"].(schema)["properties"].(schema)
	unsupProps["code"] = schema{"type": "string", "enum": unsupCodes}
	unsupProps["pointer"] = schema{"type": "string", "pattern": `^/`}
	unsupProps["message"] = schema{"type": "string", "minLength": 1}

	claimingStatusFields(root, "complete", []string{"ruleSummary"}, "unsupported", nil)
	root["if"] = schema{"properties": schema{"status": schema{"const": "complete"}}}
	root["then"] = schema{"properties": schema{"schedules": schema{"minItems": 3, "maxItems": 3}, "unsupportedElections": schema{"maxItems": 0}}}
	root["else"] = schema{"properties": schema{"schedules": schema{"maxItems": 0}, "unsupportedElections": schema{"minItems": 1}}}
}
