package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

const (
	realEstateSlugPattern = `^[a-z0-9][a-z0-9._-]{0,63}$`
	lenderLoanSlugPattern = `^[a-z0-9][a-z0-9-]{0,63}$`
)

func positiveUSDSchema() schema {
	out := planwire.USDSchema()
	props := out["properties"].(map[string]any)
	amount := props["amount"].(map[string]any)
	amount["pattern"] = `^(?:[1-9][0-9]*(?:\.[0-9]{1,2})?|0\.(?:[1-9][0-9]?|0[1-9]))$`
	return out
}

func nonNegativeUSDSchema() schema {
	out := planwire.USDSchema()
	props := out["properties"].(map[string]any)
	amount := props["amount"].(map[string]any)
	amount["pattern"] = `^(?:0|[1-9][0-9]*)(?:\.[0-9]{1,2})?$`
	return out
}

func realEstatePropertyObjectSchema(saveRequest bool) schema {
	archivedSchema := schema{"type": "boolean"}
	if saveRequest {
		archivedSchema = schema{"const": false}
	}

	prop := objectSchema(schema{
		"id":                        schema{"type": "string", "pattern": realEstateSlugPattern},
		"name":                      schema{"type": "string", "minLength": 1, "maxLength": 120},
		"kind":                      schema{"type": "string", "enum": []string{"primary_residence", "rental", "converted_residence"}},
		"owner":                     schema{"type": "string", "minLength": 1, "maxLength": 120},
		"purchaseDate":              schema{"type": "string", "format": "date"},
		"purchasePrice":             positiveUSDSchema(),
		"closingCosts":              nonNegativeUSDSchema(),
		"landValue":                 nonNegativeUSDSchema(),
		"capitalImprovements":       nonNegativeUSDSchema(),
		"inServiceDate":             schema{"type": "string", "format": "date"},
		"primaryResidenceStartDate": schema{"type": "string", "format": "date"},
		"primaryResidenceEndDate":   schema{"type": "string", "format": "date"},
		"lenderLoanId":              schema{"type": "string", "pattern": lenderLoanSlugPattern},
		"archived":                  archivedSchema,
	}, "id", "name", "kind", "owner", "purchaseDate", "purchasePrice")

	prop["oneOf"] = []schema{
		{
			"properties": schema{
				"kind":          schema{"const": "primary_residence"},
				"inServiceDate": false,
			},
			"required": []string{"kind", "primaryResidenceStartDate", "primaryResidenceEndDate"},
		},
		{
			"properties": schema{
				"kind":                      schema{"const": "rental"},
				"primaryResidenceStartDate": false,
				"primaryResidenceEndDate":   false,
			},
			"required": []string{"kind", "inServiceDate"},
		},
		{
			"properties": schema{
				"kind": schema{"const": "converted_residence"},
			},
			"required": []string{"kind", "inServiceDate", "primaryResidenceStartDate", "primaryResidenceEndDate"},
		},
	}
	return prop
}

func realEstatePropertyRecordSchema(target schema) {
	fields := target["properties"].(schema)
	fields["property"] = realEstatePropertyObjectSchema(false)
	fields["revision"] = schema{"type": "integer", "minimum": 1}
}

func realEstateContractSchema(root schema, name string, request bool) {
	if !request {
		if name == "list-real-estate-properties" {
			realEstatePropertyRecordSchema(root["items"].(schema))
			return
		}
		realEstatePropertyRecordSchema(root)
		return
	}

	fields := root["properties"].(schema)
	switch name {
	case "save-real-estate-property":
		fields["property"] = realEstatePropertyObjectSchema(true)
		fields["revision"] = schema{"type": "integer", "minimum": 0}
	case "get-real-estate-property":
		fields["id"] = schema{"type": "string", "pattern": realEstateSlugPattern}
	case "list-real-estate-properties":
		fields["owner"] = schema{"type": "string", "maxLength": 120}
		fields["kind"] = schema{"type": "string", "enum": []string{"primary_residence", "rental", "converted_residence"}}
		fields["includeArchived"] = schema{"type": "boolean"}
	case "archive-real-estate-property":
		fields["id"] = schema{"type": "string", "pattern": realEstateSlugPattern}
		fields["revision"] = schema{"type": "integer", "minimum": 1}
	}
}
