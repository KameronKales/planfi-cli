package cli

import "github.com/KameronKales/planfi-cli/internal/planwire"

func init() {
	for _, name := range []string{"save-real-estate-property", "get-real-estate-property", "list-real-estate-properties", "archive-real-estate-property"} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			realEstateContractSchema(root, opName, request)
		})
	}
	registerOperationSchema("project-real-estate", projectRealEstateContractSchema)
}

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
		"id":                  schema{"type": "string", "pattern": realEstateSlugPattern},
		"name":                schema{"type": "string", "minLength": 1, "maxLength": 120},
		"kind":                schema{"type": "string", "enum": []string{"primary_residence", "rental", "converted_residence"}},
		"owner":               schema{"type": "string", "minLength": 1, "maxLength": 120},
		"purchaseDate":        schema{"type": "string", "format": "date"},
		"purchasePrice":       positiveUSDSchema(),
		"closingCosts":        nonNegativeUSDSchema(),
		"landValue":           nonNegativeUSDSchema(),
		"capitalImprovements": nonNegativeUSDSchema(),
		"costBasisAdjustmentUsd": func() schema {
			out := planwire.USDSchema()
			out["description"] = "Optional signed exact-cent IRC §1016/§121 property cost-basis adjustment."
			return out
		}(),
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
	fields["revision"] = schema{"type": "string", "minLength": 1}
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
		fields["revision"] = schema{"type": "string"}
	case "get-real-estate-property":
		fields["id"] = schema{"type": "string", "pattern": realEstateSlugPattern}
	case "list-real-estate-properties":
		fields["owner"] = schema{"type": "string", "maxLength": 120}
		fields["kind"] = schema{"type": "string", "enum": []string{"primary_residence", "rental", "converted_residence"}}
		fields["includeArchived"] = schema{"type": "boolean"}
	case "archive-real-estate-property":
		fields["id"] = schema{"type": "string", "pattern": realEstateSlugPattern}
		fields["revision"] = schema{"type": "string", "minLength": 1}
	}
}

func projectRealEstateContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	exclusions := []string{
		"capital_loss_deduction_limit",
		"commercial_39yr_macrs",
		"cost_segregation",
		"itemized_deductions",
		"passive_loss_469",
		"section_1031_exchange",
		"section_121_nonqualified_use",
		"section_121_partial_exclusion",
		"state_tax",
	}
	filingStatuses := []string{"single", "married_joint", "head_of_household", "married_separate"}
	propertyKinds := []string{"primary_residence", "rental", "converted_residence"}

	if request {
		fields["propertyId"] = schema{"type": "string", "pattern": realEstateSlugPattern}
		fields["property"] = realEstatePropertyObjectSchema(false)
		fields["loanPayoffBalance"] = nonNegativeUSDSchema()

		tcProps := fields["taxContext"].(schema)["properties"].(schema)
		tcProps["taxYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2200}
		tcProps["filingStatus"] = schema{"type": "string", "enum": filingStatuses}
		tcProps["baselineOrdinaryTaxableIncome"] = nonNegativeUSDSchema()
		tcProps["baselineMagi"] = nonNegativeUSDSchema()

		saleProps := fields["sale"].(schema)["properties"].(schema)
		saleProps["saleDate"] = schema{"type": "string", "format": "date"}
		saleProps["grossSaleProceeds"] = positiveUSDSchema()
		saleProps["sellingCosts"] = nonNegativeUSDSchema()

		fields["requiredTaxTreatments"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       schema{"type": "string", "enum": exclusions},
		}

		root["oneOf"] = []schema{
			{
				"required":   []string{"propertyId", "taxContext", "sale"},
				"properties": schema{"property": false},
			},
			{
				"required":   []string{"property", "taxContext", "sale"},
				"properties": schema{"propertyId": false},
			},
		}
		return
	}

	fields["status"] = schema{"type": "string", "enum": []string{"complete", "unsupported", "insufficient_input"}}
	fields["rulesVersion"] = schema{"type": "string", "minLength": 1}
	fields["taxYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2200}
	fields["filingStatus"] = schema{"type": "string", "enum": filingStatuses}
	fields["propertyId"] = schema{"type": "string", "pattern": realEstateSlugPattern}
	fields["propertyRevision"] = schema{"type": "string", "minLength": 1}
	fields["propertyKind"] = schema{"type": "string", "enum": propertyKinds}
	fields["lenderLoanId"] = schema{"type": "string", "pattern": lenderLoanSlugPattern}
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

	projProps := fields["projection"].(schema)["properties"].(schema)
	projProps["saleDate"] = schema{"type": "string", "format": "date"}
	projProps["grossSaleProceeds"] = positiveUSDSchema()
	projProps["sellingCosts"] = nonNegativeUSDSchema()
	projProps["totalBasis"] = positiveUSDSchema()
	projProps["buildingClosingCosts"] = nonNegativeUSDSchema()
	projProps["depreciableBasis"] = nonNegativeUSDSchema()
	projProps["depreciationMonths"] = schema{"type": "integer", "minimum": 0}
	projProps["accumulatedDepreciation"] = nonNegativeUSDSchema()
	projProps["adjustedBasis"] = nonNegativeUSDSchema()
	projProps["section121Eligible"] = schema{"type": "boolean"}
	projProps["section121ExclusionCap"] = nonNegativeUSDSchema()
	projProps["section121Exclusion"] = nonNegativeUSDSchema()
	projProps["unrecaptured1250Gain"] = nonNegativeUSDSchema()
	projProps["taxableCapitalGain"] = nonNegativeUSDSchema()
	projProps["capitalGainTerm"] = schema{"type": "string", "enum": []string{"long_term", "short_term"}}
	projProps["recaptureTax"] = nonNegativeUSDSchema()
	projProps["federalCapitalGainsTax"] = nonNegativeUSDSchema()
	projProps["niitTax"] = nonNegativeUSDSchema()
	projProps["totalFederalTax"] = nonNegativeUSDSchema()
	projProps["linkedLoanPayoff"] = nonNegativeUSDSchema()

	root["oneOf"] = []schema{
		{
			"properties": schema{
				"status": schema{"const": "complete"},
				"issues": schema{"type": "array", "maxItems": 0},
			},
			"required": []string{"status", "issues", "projection"},
		},
		{
			"properties": schema{
				"status":     schema{"enum": []string{"unsupported", "insufficient_input"}},
				"issues":     schema{"type": "array", "minItems": 1},
				"projection": false,
			},
			"required": []string{"status", "issues"},
		},
	}
}
