package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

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
	fields["revision"] = schema{"type": "integer", "minimum": 1}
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
		fields["revision"] = schema{"type": "integer", "minimum": 0}
	case "get-equity-grant":
		fields["id"] = schema{"type": "string", "pattern": equityGrantSlugPattern}
	case "list-equity-grants":
		fields["owner"] = schema{"type": "string", "maxLength": 120}
		fields["symbol"] = schema{"type": "string", "maxLength": 32}
		fields["kind"] = schema{"type": "string", "enum": []string{"rsu", "iso", "espp"}}
		fields["includeArchived"] = schema{"type": "boolean"}
	case "archive-equity-grant":
		fields["id"] = schema{"type": "string", "pattern": equityGrantSlugPattern}
		fields["revision"] = schema{"type": "integer", "minimum": 1}
	}
}
