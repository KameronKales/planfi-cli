package cli

func init() {
	registerOperationSchema("compare-social-security-claiming", claimingContractSchema)
}

// Match the Go operation's calendar, age and election boundaries. Relative
// dates, arithmetic limits and entitlement still require the planning engine.
func claimingContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	age := schema{"type": "integer", "minimum": 744, "maximum": 840}
	month := schema{"type": "string", "pattern": "^[0-9]{4}-(0[1-9]|1[0-2])$"}
	pairAges := func(pair schema) {
		fields := pair["properties"].(schema)
		fields["aAgeMonths"], fields["bAgeMonths"] = age, age
	}
	if request {
		fields["scenario"] = schema{"type": "string", "minLength": 1}
		spouses := fields["spouses"].(schema)
		spouses["minItems"], spouses["maxItems"] = 1, 2
		person := spouses["items"].(schema)["properties"].(schema)
		person["birthDate"] = schema{"type": "string", "format": "date"}
		person["deathMonth"] = month
		pia := person["monthlyPia"].(schema)["properties"].(schema)
		pia["amount"] = schema{"type": "string", "pattern": `^((0|[1-9][0-9]*)(\.[0-9]0?)?|-0(\.00?)?)$`}
		pairs := fields["claimPairs"].(schema)
		pairs["minItems"], pairs["maxItems"], pairs["uniqueItems"] = 1, 81, true
		pairAges(pairs["items"].(schema))
		fields["annualRealDiscountRate"] = schema{"type": "number", "minimum": 0, "maximum": 1, "default": 0}
		fields["specialCircumstances"].(schema)["items"] = schema{"type": "string", "enum": []string{
			"restricted_application", "divorced_or_remarried", "disability", "child_in_care_or_family_maximum",
			"earnings_test", "historical_wep_gpo", "survivor_switching",
		}}
		root["oneOf"] = []schema{
			{"required": []string{"spouses"}, "properties": schema{"scenario": false}},
			{"required": []string{"scenario"}, "properties": schema{"spouses": false}},
		}
		return
	}
	fields["valuationMonth"] = month
	pairAges(fields["bestPair"].(schema))
	pairs := fields["pairs"].(schema)
	pairs["minItems"], pairs["maxItems"] = 1, 81
	row := pairs["items"].(schema)
	pairAges(row)
	rowFields := row["properties"].(schema)
	rowFields["aClaimMonth"], rowFields["bClaimMonth"] = month, month
	rowFields["breakEvenVsEarliestMonth"] = schema{"oneOf": []schema{month, {"type": "null"}}}
	rowFields["reasons"].(schema)["minItems"] = 1
	periods := rowFields["periods"].(schema)
	periods["minItems"] = 1
	period := periods["items"].(schema)["properties"].(schema)
	period["startMonth"], period["endMonth"] = month, month
	recipients := period["recipients"].(schema)
	recipients["minItems"], recipients["maxItems"] = 1, 2
	claimingStatusFields(row, "complete", []string{"periods", "lifetimeBenefits", "presentValue", "breakEvenVsEarliestMonth"}, "unsupported", []string{"reasons"})
	claimingStatusFields(root, "complete", []string{"bestPair", "forecastInputs"}, "unsupported", nil)
	export := fields["forecastInputs"].(schema)
	exportFields := export["properties"].(schema)
	exportFields["originMonth"] = month
	exportFields["reason"] = schema{"const": "schedule_not_representable"}
	claimingStatusFields(export, "available", []string{"originMonth", "earners", "socialSecurity", "lifeEvents"}, "unavailable", []string{"reason"})
}

// Only fields belonging to the selected state may occur. Keep the root
// properties visible for compact schema references and generated clients.
func claimingStatusFields(obj schema, first string, firstFields []string, second string, secondFields []string) {
	obj["properties"].(schema)["status"] = schema{"type": "string", "enum": []string{first, second}}
	state := func(status string, required, absent []string) schema {
		props := schema{"status": schema{"const": status}}
		for _, k := range absent {
			props[k] = false
		}
		return schema{"properties": props, "required": append([]string{"status"}, required...)}
	}
	obj["oneOf"] = []schema{state(first, firstFields, secondFields), state(second, secondFields, firstFields)}
}
