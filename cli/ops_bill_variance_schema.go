package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

func init() {
	registerOperationSchema("bill-variance", billVarianceContractSchema)
}

func billVarianceContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	monthPattern := `^(19[0-9]{2}|20[0-9]{2}|21[0-9]{2})-(0[1-9]|1[0-2])$`
	nonNegativeUSD := func() schema {
		return schema{"allOf": []schema{
			planwire.USDSchema(),
			{"properties": schema{"amount": schema{"type": "string", "pattern": `^([^-]|-0(\.0{1,2})?$)`}}},
		}}
	}

	fields["month"] = schema{"type": "string", "pattern": monthPattern}
	fields["throughMonth"] = schema{"type": "string", "pattern": monthPattern}
	fields["asOf"] = schema{"type": "string", "format": "date"}
	if request {
		fields["dateWindowDays"] = schema{"type": "integer", "minimum": 0, "maximum": 14}
		return
	}

	fields["evidenceStatus"] = schema{"type": "string", "enum": []string{"complete", "partial_month", "no_bank_postings"}}
	fields["bankPostingCount"] = schema{"type": "integer", "minimum": 0}
	fields["latestPostingDate"] = schema{"type": "string", "format": "date"}
	fields["scheduledTotal"] = nonNegativeUSD()
	fields["actualTotal"] = nonNegativeUSD()

	itemSchema := fields["items"].(schema)["items"].(schema)
	itemFields := itemSchema["properties"].(schema)
	itemFields["entryId"] = schema{"type": "string", "minLength": 1}
	itemFields["name"] = schema{"type": "string", "minLength": 1}
	itemFields["scheduledDate"] = schema{"type": "string", "format": "date"}
	itemFields["scheduled"] = nonNegativeUSD()
	itemFields["status"] = schema{"type": "string", "enum": []string{"matched", "amount_changed", "missing_past_due", "upcoming"}}
	itemFields["matchedFitId"] = schema{"type": "string", "minLength": 1}
	itemFields["matchedFitIds"] = schema{
		"type":     "array",
		"minItems": 1,
		"items":    schema{"type": "string", "minLength": 1},
	}
	itemFields["matchedDate"] = schema{"type": "string", "format": "date"}

	knownObs := schema{"properties": schema{"status": schema{"const": "known"}}, "required": []string{"status", "value"}}
	unknownObs := schema{"properties": schema{"status": schema{"const": "unknown"}}, "required": []string{"status"}}
	itemSchema["oneOf"] = []schema{
		{
			"properties": schema{
				"status":   schema{"enum": []string{"matched", "amount_changed"}},
				"actual":   knownObs,
				"variance": knownObs,
			},
			"required": []string{"matchedFitId", "matchedFitIds", "matchedDate"},
		},
		{
			"properties": schema{
				"status":        schema{"enum": []string{"missing_past_due", "upcoming"}},
				"actual":        unknownObs,
				"variance":      unknownObs,
				"matchedFitId":  false,
				"matchedFitIds": false,
				"matchedDate":   false,
			},
		},
	}

	unmatchedSchema := fields["unmatchedRecurring"].(schema)["items"].(schema)
	unmatchedFields := unmatchedSchema["properties"].(schema)
	unmatchedFields["merchant"] = schema{"type": "string", "minLength": 1}
	unmatchedFields["occurrences"] = schema{"type": "integer", "minimum": 2}
	unmatchedFields["latestDate"] = schema{"type": "string", "format": "date"}
	unmatchedFields["latestAmount"] = nonNegativeUSD()
	unmatchedFields["averageAmount"] = nonNegativeUSD()
	unmatchedFields["estimatedAnnualCost"] = nonNegativeUSD()
	unmatchedFields["fitIds"] = schema{
		"type":     "array",
		"minItems": 2,
		"items":    schema{"type": "string", "minLength": 1},
	}

	driftSchema := fields["priceDrift"].(schema)["items"].(schema)
	driftFields := driftSchema["properties"].(schema)
	driftFields["entryId"] = schema{"type": "string", "minLength": 1}
	driftFields["name"] = schema{"type": "string", "minLength": 1}
	driftFields["frequency"] = schema{"type": "string", "enum": []string{"weekly", "monthly", "quarterly", "annual"}}
	driftFields["occurrences"] = schema{"type": "integer", "minimum": 2}
	driftFields["firstDate"] = schema{"type": "string", "format": "date"}
	driftFields["firstAmount"] = nonNegativeUSD()
	driftFields["latestDate"] = schema{"type": "string", "format": "date"}
	driftFields["latestAmount"] = nonNegativeUSD()
	driftFields["monthlyDelta"] = planwire.USDSchema()
	driftFields["annualizedImpact"] = planwire.USDSchema()
}
