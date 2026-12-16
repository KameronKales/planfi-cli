package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

func init() {
	for _, name := range []string{"save-equity-grant", "get-equity-grant", "list-equity-grants", "archive-equity-grant"} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			equityGrantContractSchema(root, opName, request)
		})
	}
	registerOperationSchema("project-equity-comp", projectEquityCompContractSchema)
}

const equityGrantSlugPattern = `^[a-z0-9][a-z0-9._-]{0,63}$`

func positiveShareQuantitySchema() schema {
	out := brokerageShareSchema()
	delete(out, "minimum")
	out["exclusiveMinimum"] = 0
	return out
}

func positiveUnitPriceSchema() schema {
	out := planwire.UnitPriceSchema()
	props := out["properties"].(map[string]any)
	amount := props["amount"].(map[string]any)
	amount["pattern"] = `^(?:[1-9][0-9]*(?:\.[0-9]+)?|0\.[0-9]*[1-9][0-9]*)$`
	return out
}

func equityGrantObjectSchema(saveRequest bool) schema {
	trancheSchema := objectSchema(schema{
		"id":       schema{"type": "string", "pattern": equityGrantSlugPattern},
		"vestDate": schema{"type": "string", "format": "date"},
		"shares":   positiveShareQuantitySchema(),
	}, "id", "vestDate", "shares")

	vestingArray := func(minItems int) schema {
		out := schema{"type": "array", "items": trancheSchema}
		if minItems > 0 {
			out["minItems"] = minItems
		}
		return out
	}

	archivedSchema := schema{"type": "boolean"}
	if saveRequest {
		archivedSchema = schema{"const": false}
	}

	grant := objectSchema(schema{
		"id":              schema{"type": "string", "pattern": equityGrantSlugPattern},
		"kind":            schema{"type": "string", "enum": []string{"rsu", "iso", "espp"}},
		"symbol":          schema{"type": "string", "minLength": 1, "maxLength": 32, "pattern": `^\S+$`},
		"owner":           schema{"type": "string", "minLength": 1, "maxLength": 120},
		"employer":        schema{"type": "string", "maxLength": 120},
		"grantDate":       schema{"type": "string", "format": "date"},
		"totalShares":     positiveShareQuantitySchema(),
		"archived":        archivedSchema,
		"vestingSchedule": vestingArray(0),
		"strikePrice":     positiveUnitPriceSchema(),
		"expirationDate":  schema{"type": "string", "format": "date"},
		"purchaseDate":    schema{"type": "string", "format": "date"},
		"offeringFmv":     positiveUnitPriceSchema(),
		"purchaseFmv":     positiveUnitPriceSchema(),
		"purchasePrice":   positiveUnitPriceSchema(),
		"discountBps":     schema{"type": "integer", "minimum": 0, "maximum": 1500},
		"lookback":        schema{"type": "boolean"},
	}, "id", "kind", "symbol", "owner", "grantDate", "totalShares")

	grant["oneOf"] = []schema{
		{
			"properties": schema{
				"kind":            schema{"const": "rsu"},
				"vestingSchedule": vestingArray(1),
				"strikePrice":     false,
				"expirationDate":  false,
				"purchaseDate":    false,
				"offeringFmv":     false,
				"purchaseFmv":     false,
				"purchasePrice":   false,
				"discountBps":     false,
				"lookback":        false,
			},
			"required": []string{"kind", "vestingSchedule"},
		},
		{
			"properties": schema{
				"kind":          schema{"const": "iso"},
				"purchaseDate":  false,
				"offeringFmv":   false,
				"purchaseFmv":   false,
				"purchasePrice": false,
				"discountBps":   false,
				"lookback":      false,
			},
			"required": []string{"kind", "strikePrice"},
		},
		{
			"properties": schema{
				"kind":            schema{"const": "espp"},
				"vestingSchedule": false,
				"strikePrice":     false,
				"expirationDate":  false,
			},
			"required": []string{"kind", "purchaseDate", "offeringFmv", "purchaseFmv", "purchasePrice", "discountBps", "lookback"},
		},
	}
	return grant
}

func equityGrantRecordSchema(target schema) {
	fields := target["properties"].(schema)
	fields["grant"] = equityGrantObjectSchema(false)
	fields["revision"] = schema{"type": "string", "minLength": 1}
}

func equityGrantContractSchema(root schema, name string, request bool) {
	if !request {
		if name == "list-equity-grants" {
			equityGrantRecordSchema(root["items"].(schema))
			return
		}
		equityGrantRecordSchema(root)
		return
	}

	fields := root["properties"].(schema)
	switch name {
	case "save-equity-grant":
		fields["grant"] = equityGrantObjectSchema(true)
		fields["revision"] = schema{"type": "string"}
	case "get-equity-grant":
		fields["id"] = schema{"type": "string", "pattern": equityGrantSlugPattern}
	case "list-equity-grants":
		fields["owner"] = schema{"type": "string", "maxLength": 120}
		fields["symbol"] = schema{"type": "string", "maxLength": 32}
		fields["kind"] = schema{"type": "string", "enum": []string{"rsu", "iso", "espp"}}
		fields["includeArchived"] = schema{"type": "boolean"}
	case "archive-equity-grant":
		fields["id"] = schema{"type": "string", "pattern": equityGrantSlugPattern}
		fields["revision"] = schema{"type": "string", "minLength": 1}
	}
}

func projectEquityCompContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	exclusions := []string{
		"amt_credit_carryforward",
		"capital_loss_deduction_limit",
		"fica_payroll_tax",
		"iso_disqualifying_disposition",
		"itemized_deductions",
		"qsbs_section_1202",
		"section_83b_election",
		"state_tax",
	}
	filingStatuses := []string{"single", "married_joint", "head_of_household", "married_separate"}
	eventKinds := []string{"rsu_vest", "iso_exercise_hold", "iso_qualifying_sale", "espp_sale"}
	nonNegativeUSD := func() schema {
		return schema{"allOf": []schema{
			planwire.USDSchema(),
			{"properties": schema{"amount": schema{"type": "string", "pattern": `^([^-]|-0(\.0{1,2})?$)`}}},
		}}
	}

	if request {
		fields["grantId"] = schema{"type": "string", "pattern": equityGrantSlugPattern}
		fields["grant"] = equityGrantObjectSchema(false)

		tcProps := fields["taxContext"].(schema)["properties"].(schema)
		tcProps["taxYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2200}
		tcProps["filingStatus"] = schema{"type": "string", "enum": filingStatuses}
		tcProps["baselineOrdinaryTaxableIncome"] = nonNegativeUSD()
		tcProps["baselineMagi"] = nonNegativeUSD()
		tcProps["priorSupplementalWages"] = nonNegativeUSD()
		tcProps["withholdingRateBps"] = schema{"type": "integer", "minimum": 0, "maximum": 10000}

		ev := fields["event"].(schema)
		evProps := ev["properties"].(schema)
		evProps["kind"] = schema{"type": "string", "enum": eventKinds}
		evProps["trancheIds"] = schema{
			"type":        "array",
			"minItems":    1,
			"uniqueItems": true,
			"items":       schema{"type": "string", "pattern": equityGrantSlugPattern},
		}
		evProps["shares"] = positiveShareQuantitySchema()
		evProps["vestFmv"] = positiveUnitPriceSchema()
		evProps["exerciseDate"] = schema{"type": "string", "format": "date"}
		evProps["exerciseFmv"] = positiveUnitPriceSchema()
		evProps["saleDate"] = schema{"type": "string", "format": "date"}
		evProps["saleFmv"] = positiveUnitPriceSchema()
		ev["oneOf"] = []schema{
			{
				"properties": schema{
					"kind":         schema{"const": "rsu_vest"},
					"shares":       false,
					"exerciseDate": false,
					"exerciseFmv":  false,
					"saleDate":     false,
					"saleFmv":      false,
				},
				"required": []string{"kind", "vestFmv", "trancheIds"},
			},
			{
				"properties": schema{
					"kind":         schema{"const": "rsu_vest"},
					"trancheIds":   false,
					"exerciseDate": false,
					"exerciseFmv":  false,
					"saleDate":     false,
					"saleFmv":      false,
				},
				"required": []string{"kind", "vestFmv", "shares"},
			},
			{
				"properties": schema{
					"kind":         schema{"const": "rsu_vest"},
					"trancheIds":   false,
					"shares":       false,
					"exerciseDate": false,
					"exerciseFmv":  false,
					"saleDate":     false,
					"saleFmv":      false,
				},
				"required": []string{"kind", "vestFmv"},
			},
			{
				"properties": schema{
					"kind":       schema{"const": "iso_exercise_hold"},
					"trancheIds": false,
					"vestFmv":    false,
					"saleDate":   false,
					"saleFmv":    false,
				},
				"required": []string{"kind", "shares", "exerciseDate", "exerciseFmv"},
			},
			{
				"properties": schema{
					"kind":       schema{"const": "iso_qualifying_sale"},
					"trancheIds": false,
					"vestFmv":    false,
				},
				"required": []string{"kind", "shares", "exerciseDate", "saleDate", "saleFmv"},
			},
			{
				"properties": schema{
					"kind":         schema{"const": "espp_sale"},
					"trancheIds":   false,
					"vestFmv":      false,
					"exerciseDate": false,
					"exerciseFmv":  false,
				},
				"required": []string{"kind", "saleDate", "saleFmv"},
			},
		}

		fields["requiredTaxTreatments"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       schema{"type": "string", "enum": exclusions},
		}

		root["oneOf"] = []schema{
			{
				"required":   []string{"grantId", "taxContext", "event"},
				"properties": schema{"grant": false},
			},
			{
				"required":   []string{"grant", "taxContext", "event"},
				"properties": schema{"grantId": false},
			},
		}
		return
	}

	fields["status"] = schema{"type": "string", "enum": []string{"complete", "unsupported", "insufficient_input"}}
	fields["rulesVersion"] = schema{"type": "string", "minLength": 1}
	fields["taxYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2200}
	fields["filingStatus"] = schema{"type": "string", "enum": filingStatuses}
	fields["grantId"] = schema{"type": "string", "pattern": equityGrantSlugPattern}
	fields["grantRevision"] = schema{"type": "string", "minLength": 1}
	fields["grantKind"] = schema{"type": "string", "enum": []string{"rsu", "iso", "espp"}}
	fields["eventKind"] = schema{"type": "string", "enum": eventKinds}
	fields["exclusions"] = schema{
		"type":        "array",
		"minItems":    1,
		"uniqueItems": true,
		"items":       schema{"type": "string", "enum": exclusions},
	}

	issueProps := fields["issues"].(schema)["items"].(schema)["properties"].(schema)
	issueProps["code"] = schema{"type": "string", "minLength": 1}
	issueProps["pointer"] = schema{"type": "string", "pattern": `^/`}
	issueProps["message"] = schema{"type": "string", "minLength": 1}

	rsuProps := fields["rsuVest"].(schema)["properties"].(schema)
	rsuProps["shares"] = positiveShareQuantitySchema()
	rsuProps["vestFmv"] = positiveUnitPriceSchema()
	rsuTranches := rsuProps["tranches"].(schema)
	rsuTranches["minItems"] = 1
	rsuTrancheProps := rsuTranches["items"].(schema)["properties"].(schema)
	rsuTrancheProps["trancheId"] = schema{"type": "string", "pattern": equityGrantSlugPattern}
	rsuTrancheProps["vestDate"] = schema{"type": "string", "format": "date"}
	rsuTrancheProps["shares"] = positiveShareQuantitySchema()
	rsuProps["withholdingMethod"] = schema{"type": "string", "enum": []string{"statutory_supplemental", "caller_override"}}

	isoHoldProps := fields["isoExerciseHold"].(schema)["properties"].(schema)
	isoHoldProps["exerciseDate"] = schema{"type": "string", "format": "date"}
	isoHoldProps["shares"] = positiveShareQuantitySchema()
	isoHoldProps["strikePrice"] = positiveUnitPriceSchema()
	isoHoldProps["exerciseFmv"] = positiveUnitPriceSchema()

	isoSaleProps := fields["isoQualifyingSale"].(schema)["properties"].(schema)
	isoSaleProps["exerciseDate"] = schema{"type": "string", "format": "date"}
	isoSaleProps["saleDate"] = schema{"type": "string", "format": "date"}
	isoSaleProps["shares"] = positiveShareQuantitySchema()
	isoSaleProps["strikePrice"] = positiveUnitPriceSchema()
	isoSaleProps["saleFmv"] = positiveUnitPriceSchema()

	esppProps := fields["esppSale"].(schema)["properties"].(schema)
	esppProps["offeringDate"] = schema{"type": "string", "format": "date"}
	esppProps["purchaseDate"] = schema{"type": "string", "format": "date"}
	esppProps["saleDate"] = schema{"type": "string", "format": "date"}
	esppProps["shares"] = positiveShareQuantitySchema()
	esppProps["disposition"] = schema{"type": "string", "enum": []string{"qualifying", "disqualifying"}}
	esppProps["capitalGainTerm"] = schema{"type": "string", "enum": []string{"long_term", "short_term"}}

	root["oneOf"] = []schema{
		{
			"properties": schema{
				"status":            schema{"const": "complete"},
				"grantKind":         schema{"const": "rsu"},
				"eventKind":         schema{"const": "rsu_vest"},
				"issues":            schema{"type": "array", "maxItems": 0},
				"isoExerciseHold":   false,
				"isoQualifyingSale": false,
				"esppSale":          false,
			},
			"required": []string{"status", "grantKind", "eventKind", "issues", "rsuVest"},
		},
		{
			"properties": schema{
				"status":            schema{"const": "complete"},
				"grantKind":         schema{"const": "iso"},
				"eventKind":         schema{"const": "iso_exercise_hold"},
				"issues":            schema{"type": "array", "maxItems": 0},
				"rsuVest":           false,
				"isoQualifyingSale": false,
				"esppSale":          false,
			},
			"required": []string{"status", "grantKind", "eventKind", "issues", "isoExerciseHold"},
		},
		{
			"properties": schema{
				"status":          schema{"const": "complete"},
				"grantKind":       schema{"const": "iso"},
				"eventKind":       schema{"const": "iso_qualifying_sale"},
				"issues":          schema{"type": "array", "maxItems": 0},
				"rsuVest":         false,
				"isoExerciseHold": false,
				"esppSale":        false,
			},
			"required": []string{"status", "grantKind", "eventKind", "issues", "isoQualifyingSale"},
		},
		{
			"properties": schema{
				"status":            schema{"const": "complete"},
				"grantKind":         schema{"const": "espp"},
				"eventKind":         schema{"const": "espp_sale"},
				"issues":            schema{"type": "array", "maxItems": 0},
				"rsuVest":           false,
				"isoExerciseHold":   false,
				"isoQualifyingSale": false,
			},
			"required": []string{"status", "grantKind", "eventKind", "issues", "esppSale"},
		},
		{
			"properties": schema{
				"status":            schema{"enum": []string{"unsupported", "insufficient_input"}},
				"issues":            schema{"type": "array", "minItems": 1},
				"rsuVest":           false,
				"isoExerciseHold":   false,
				"isoQualifyingSale": false,
				"esppSale":          false,
			},
			"required": []string{"status", "issues"},
		},
	}
}
