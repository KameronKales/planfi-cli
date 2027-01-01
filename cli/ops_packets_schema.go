package cli

import (
	"slices"

	"github.com/KameronKales/planfi-cli/planning"
)

const visibilityEffectiveBoundPattern = `^(?:[0-9]{4}-[0-9]{2}-[0-9]{2}|[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,9})?(?:Z|[+-][0-9]{2}:[0-9]{2}))$`

func init() {
	for _, name := range []string{
		"household-graph",
		"export-packet",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			packetsContractSchema(root, opName, request)
		})
	}
}

func packetsViewScopeSchema() schema {
	scopes := planning.AllViewScopes()
	enumVals := make([]string, len(scopes))
	for i, s := range scopes {
		enumVals[i] = string(s)
	}
	return schema{
		"type":        "string",
		"enum":        enumVals,
		"description": "Deterministic fail-closed read-only output redaction projection (not caller authentication, household isolation, or write authorization).",
	}
}

func packetsScopeProjectionMetaSchema() schema {
	meta := objectSchema(schema{
		"viewScope": schema{
			"oneOf": []schema{
				{"$ref": "#/$defs/ViewScope"},
				{"const": string(planning.ViewScopeCustom)},
			},
			"description": "Effective redaction projection: one of the six canonical ViewScope presets, or output-only \"custom\" when a non-preset VisibilityPolicy/v1 is active.",
		},
		"policyDigest": sharedSHA256HexSchema(),
		"policyOmittedDomains": schema{
			"type":  "array",
			"items": sharedProvenanceIDSchema(),
		},
		"authorizationBoundaryNotice": schema{
			"type":  "string",
			"const": planning.ViewScopeAuthorizationBoundaryNotice,
		},
	}, "viewScope", "policyOmittedDomains", "authorizationBoundaryNotice")
	meta["if"] = schema{
		"properties": schema{
			"viewScope": schema{"const": string(planning.ViewScopeCustom)},
		},
	}
	meta["then"] = schema{
		"required": []string{"policyDigest"},
	}
	meta["else"] = schema{
		"properties": schema{
			"policyDigest": false,
		},
	}
	return meta
}

func visibilityEffectiveBoundSchema() schema {
	return schema{
		"type":    "string",
		"pattern": visibilityEffectiveBoundPattern,
	}
}

func packetsVisibilityEffectiveRangeSchema() schema {
	out := objectSchema(schema{
		"from":  visibilityEffectiveBoundSchema(),
		"until": visibilityEffectiveBoundSchema(),
	})
	out["minProperties"] = 1
	out["description"] = "Inclusive effective date/timestamp window (civil YYYY-MM-DD or RFC3339/RFC3339Nano); requires at least one of from or until with from <= until."
	return out
}

func packetsVisibilityFieldGroupValues() []string {
	groups := planning.AllVisibilityFieldGroups()
	vals := make([]string, len(groups))
	for i, g := range groups {
		vals[i] = string(g)
	}
	return vals
}

func packetsHealthFlagCategoryValues() []string {
	return []string{
		string(planning.GraphFlagCategoryOwnership),
		string(planning.GraphFlagCategoryDocuments),
		string(planning.GraphFlagCategoryCoverage),
		string(planning.GraphFlagCategoryContinuity),
	}
}

func packetsEstateInstrumentKindValues() []string {
	return []string{
		string(planning.EstateInstrumentRevocableTrust),
		string(planning.EstateInstrumentIrrevocableTrust),
		string(planning.EstateInstrumentWill),
		string(planning.EstateInstrumentFinPOA),
		string(planning.EstateInstrumentMedPOA),
	}
}

func uniqueStringEnumArraySchema(values []string) schema {
	return schema{
		"type":        "array",
		"uniqueItems": true,
		"items": schema{
			"type": "string",
			"enum": slices.Clone(values),
		},
	}
}

func uniqueItemArraySchema(item schema) schema {
	return schema{
		"type":        "array",
		"uniqueItems": true,
		"items":       item,
	}
}

func packetsVisibilityPolicySchema() schema {
	domains := planning.AllVisibilityDomains()
	fieldGroups := packetsVisibilityFieldGroupValues()
	nodeKinds := packetsGraphNodeKindValues()
	edgeKinds := packetsGraphEdgeKindValues()
	flagCategories := packetsHealthFlagCategoryValues()
	docKinds := allDocumentKindEnum()
	estateKinds := packetsEstateInstrumentKindValues()

	policy := objectSchema(schema{
		"schemaVersion": schema{
			"type":  "integer",
			"const": planning.VisibilityPolicySchemaVersion,
		},
		"baseScope":                  schema{"$ref": "#/$defs/ViewScope"},
		"allowDomains":               uniqueStringEnumArraySchema(domains),
		"denyDomains":                uniqueStringEnumArraySchema(domains),
		"allowFieldGroups":           uniqueStringEnumArraySchema(fieldGroups),
		"denyFieldGroups":            uniqueStringEnumArraySchema(fieldGroups),
		"allowGraphNodeKinds":        uniqueStringEnumArraySchema(nodeKinds),
		"denyGraphNodeKinds":         uniqueStringEnumArraySchema(nodeKinds),
		"allowGraphEdgeKinds":        uniqueStringEnumArraySchema(edgeKinds),
		"denyGraphEdgeKinds":         uniqueStringEnumArraySchema(edgeKinds),
		"allowHealthFlagCategories":  uniqueStringEnumArraySchema(flagCategories),
		"denyHealthFlagCategories":   uniqueStringEnumArraySchema(flagCategories),
		"allowDocumentKinds":         uniqueStringEnumArraySchema(docKinds),
		"denyDocumentKinds":          uniqueStringEnumArraySchema(docKinds),
		"allowEstateInstrumentKinds": uniqueStringEnumArraySchema(estateKinds),
		"denyEstateInstrumentKinds":  uniqueStringEnumArraySchema(estateKinds),
		"allowAdvisorRoles":          uniqueItemArraySchema(documentAdvisorRoleSchema()),
		"denyAdvisorRoles":           uniqueItemArraySchema(documentAdvisorRoleSchema()),
		"allowDecisionCategories":    uniqueItemArraySchema(governanceDecisionCategorySchema()),
		"denyDecisionCategories":     uniqueItemArraySchema(governanceDecisionCategorySchema()),
		"allowOtherAssetKinds":       uniqueItemArraySchema(otherAssetKindSchema()),
		"denyOtherAssetKinds":        uniqueItemArraySchema(otherAssetKindSchema()),
		"allowAssetRefs":             uniqueItemArraySchema(ownershipAnyAssetRefSchema()),
		"denyAssetRefs":              uniqueItemArraySchema(ownershipAnyAssetRefSchema()),
		"taxYears": schema{
			"type":     "array",
			"minItems": 1,
			"items":    packetsTaxYearSchema(),
		},
		"effectiveRange": schema{"$ref": "#/$defs/VisibilityEffectiveRange"},
	}, "schemaVersion")
	policy["description"] = "Declarative, composable, fail-closed VisibilityPolicy/v1 read-only projection policy (omitted baseScope starts deny-all; explicit deny* overrides allow* and baseScope)."
	return policy
}

func packetsVisibilityPolicyRequestDefs() schema {
	return schema{
		"ViewScope":                packetsViewScopeSchema(),
		"VisibilityEffectiveRange": packetsVisibilityEffectiveRangeSchema(),
		"VisibilityPolicy":         packetsVisibilityPolicySchema(),
	}
}

func applyViewScopeVisibilityPolicyExclusivity(root schema) {
	root["not"] = schema{
		"required": []string{"viewScope", "visibilityPolicy"},
	}
}

func packetsKindSchema() schema {
	kinds := planning.AllPacketKinds()
	enumVals := make([]string, len(kinds))
	for i, k := range kinds {
		enumVals[i] = string(k)
	}
	return schema{
		"type": "string",
		"enum": enumVals,
	}
}

func packetsFormatSchema() schema {
	formats := planning.AllPacketFormats()
	enumVals := make([]string, len(formats))
	for i, f := range formats {
		enumVals[i] = string(f)
	}
	return schema{
		"type": "string",
		"enum": enumVals,
	}
}

func packetsNonSVGFormatSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.PacketFormatJSON),
			string(planning.PacketFormatHTML),
		},
	}
}

func packetsTaxYearSchema() schema {
	return schema{
		"type":    "integer",
		"minimum": 1900,
		"maximum": 2199,
	}
}

func packetsCompletenessSchema() schema {
	return objectSchema(schema{
		"complete": schema{"type": "boolean"},
		"missingInputs": schema{
			"type":  "array",
			"items": sharedNonBlankStringSchema(),
		},
	}, "complete", "missingInputs")
}

func packetsGraphNodeKindValues() []string {
	return []string{
		string(planning.GraphNodeEntity),
		string(planning.GraphNodeEstateInstrument),
		string(planning.GraphNodeAccount),
		string(planning.GraphNodeProperty),
		string(planning.GraphNodeLoan),
		string(planning.GraphNodePolicy),
		string(planning.GraphNodeGrant),
		string(planning.GraphNodeOtherAsset),
		string(planning.GraphNodeDocument),
		string(planning.GraphNodeContact),
		string(planning.GraphNodeObligation),
	}
}

func packetsGraphEdgeKindValues() []string {
	return []string{
		string(planning.GraphEdgeOwnership),
		string(planning.GraphEdgeTrustFunding),
		string(planning.GraphEdgeFiduciaryAppointment),
		string(planning.GraphEdgeBeneficiary),
		string(planning.GraphEdgeInsuredBy),
		string(planning.GraphEdgeInsuresAsset),
		string(planning.GraphEdgeSecuredBy),
		string(planning.GraphEdgePaymentAutopay),
		string(planning.GraphEdgeDocumentProvenance),
		string(planning.GraphEdgeAdvisorLink),
	}
}

func packetsGraphNodeSchema() schema {
	return objectSchema(schema{
		"id":        sharedNonBlankStringSchema(),
		"kind":      schema{"type": "string", "enum": packetsGraphNodeKindValues()},
		"subtype":   sharedNonBlankStringSchema(),
		"label":     sharedNonBlankStringSchema(),
		"valuation": closeBalanceSchema(),
		"metadata": schema{
			"type":                 "object",
			"propertyNames":        sharedNonBlankStringSchema(),
			"additionalProperties": schema{"type": "string"},
		},
	}, "id", "kind", "label")
}

func packetsGraphEdgeSchema() schema {
	return objectSchema(schema{
		"kind":       schema{"type": "string", "enum": packetsGraphEdgeKindValues()},
		"fromNodeId": sharedNonBlankStringSchema(),
		"toNodeId":   sharedNonBlankStringSchema(),
		"label":      sharedNonBlankStringSchema(),
		"bps": schema{
			"type":    "integer",
			"minimum": planning.MinOwnershipShareBps,
			"maximum": planning.MaxOwnershipBps,
		},
		"metadata": schema{
			"type":                 "object",
			"propertyNames":        sharedNonBlankStringSchema(),
			"additionalProperties": schema{"type": "string"},
		},
	}, "kind", "fromNodeId", "toNodeId")
}

func packetsGraphHealthFlagSchema() schema {
	return objectSchema(schema{
		"code": sharedNonBlankStringSchema(),
		"severity": schema{
			"type": "string",
			"enum": []string{
				string(planning.GraphFlagSeverityAction),
				string(planning.GraphFlagSeverityWarning),
				string(planning.GraphFlagSeverityInfo),
			},
		},
		"category": schema{
			"type": "string",
			"enum": packetsHealthFlagCategoryValues(),
		},
		"nodeId":  sharedNonBlankStringSchema(),
		"message": sharedNonBlankStringSchema(),
	}, "code", "severity", "category", "message")
}

func packetsGraphSummarySchema() schema {
	nonNegInt := schema{"type": "integer", "minimum": 0}
	return objectSchema(schema{
		"nodeCount":       nonNegInt,
		"edgeCount":       nonNegInt,
		"healthFlagCount": nonNegInt,
		"nodeCountsByKind": schema{
			"type":                 "object",
			"propertyNames":        schema{"type": "string", "enum": packetsGraphNodeKindValues()},
			"additionalProperties": nonNegInt,
		},
		"edgeCountsByKind": schema{
			"type":                 "object",
			"propertyNames":        schema{"type": "string", "enum": packetsGraphEdgeKindValues()},
			"additionalProperties": nonNegInt,
		},
		"actionFlagCount":  nonNegInt,
		"warningFlagCount": nonNegInt,
		"infoFlagCount":    nonNegInt,
	}, "nodeCount", "edgeCount", "healthFlagCount", "nodeCountsByKind", "edgeCountsByKind", "actionFlagCount", "warningFlagCount", "infoFlagCount")
}

func refineHouseholdGraphResultFields(fields schema) {
	fields["schemaVersion"] = schema{"type": "integer", "const": planning.HouseholdGraphSchemaVersion}
	fields["asOf"] = sharedCivilDateSchema()
	fields["graphDigest"] = sharedSHA256HexSchema()
	fields["scopeMeta"] = schema{"$ref": "#/$defs/ScopeProjectionMeta"}
	fields["completeness"] = packetsCompletenessSchema()
	fields["nodes"] = schema{"type": "array", "items": packetsGraphNodeSchema()}
	fields["edges"] = schema{"type": "array", "items": packetsGraphEdgeSchema()}
	fields["healthFlags"] = schema{"type": "array", "items": packetsGraphHealthFlagSchema()}
	fields["summary"] = packetsGraphSummarySchema()
}

func packetsProjectedDocumentRefSchema() schema {
	return objectSchema(schema{
		"id": sharedProvenanceIDSchema(),
		"kind": schema{
			"type": "string",
			"enum": allDocumentKindEnum(),
		},
		"title":         sharedBoundedSingleLineTextSchema(planning.MaxDocumentTextBytes),
		"uri":           documentLocalURISchema(),
		"sha256":        sharedSHA256HexSchema(),
		"effectiveDate": sharedCivilDateSchema(),
		"expiresOn":     sharedCivilDateSchema(),
		"verifiedAt":    sharedUTCInstantSchema(),
		"taxYear":       documentTaxYearSchema(),
		"poaType":       documentPOATypeSchema(),
		"linkedRefs":    documentLinkedRefsSchema(),
	}, "id", "kind", "title", "sha256", "effectiveDate", "linkedRefs")
}

func packetsProjectedAdvisorContactSchema() schema {
	return objectSchema(schema{
		"id":         sharedProvenanceIDSchema(),
		"role":       documentAdvisorRoleSchema(),
		"name":       sharedBoundedSingleLineTextSchema(planning.MaxDocumentTextBytes),
		"firm":       sharedBoundedSingleLineTextSchema(planning.MaxDocumentTextBytes),
		"email":      sharedBoundedSingleLineTextSchema(planning.MaxDocumentTextBytes),
		"phone":      sharedBoundedSingleLineTextSchema(planning.MaxDocumentTextBytes),
		"notes":      documentNotesSchema(),
		"linkedRefs": documentLinkedRefsSchema(),
	}, "id", "role", "name", "linkedRefs")
}

func refineExportPacketResultNested(fields schema) {
	if spouse, ok := fields["spouse"].(schema); ok {
		sp := spouse["properties"].(schema)
		sp["schemaVersion"] = schema{"type": "integer", "const": planning.SpousePacketSchemaVersion}
		sp["asOf"] = sharedCivilDateSchema()
		sp["scopeMeta"] = schema{"$ref": "#/$defs/ScopeProjectionMeta"}
		sp["completeness"] = packetsCompletenessSchema()
		if bs, ok := sp["balanceSheet"].(schema); ok {
			bsp := bs["properties"].(schema)
			bsp["asOf"] = sharedCivilDateSchema()
			bsp["currency"] = schema{"type": "string", "const": "USD"}
		}
		if nwb, ok := sp["netWorthBridge"].(schema); ok {
			nwbp := nwb["properties"].(schema)
			nwbp["fromDate"] = sharedCivilDateSchema()
			nwbp["toDate"] = sharedCivilDateSchema()
			nwbp["currency"] = schema{"type": "string", "const": "USD"}
		}
		if mandate, ok := sp["mandate"].(schema); ok {
			mp := mandate["properties"].(schema)
			mp["asOf"] = sharedCivilDateSchema()
			mp["status"] = schema{
				"type": "string",
				"enum": []string{
					planning.MandateStatusPass,
					planning.MandateStatusWarn,
					planning.MandateStatusBreach,
					planning.MandateStatusIncomplete,
					planning.SpouseMandateStatusNotConfigured,
					planning.SpouseMandateStatusPolicyOmitted,
				},
			}
		}
		if deadlines, ok := sp["deadlines"].(schema); ok {
			dp := deadlines["properties"].(schema)
			dp["from"] = sharedCivilDateSchema()
			dp["through"] = sharedCivilDateSchema()
			dp["asOf"] = sharedCivilDateSchema()
			dp["count"] = schema{"type": "integer", "minimum": 0}
			dp["overdueCount"] = schema{"type": "integer", "minimum": 0}
			dp["criticalCount"] = schema{"type": "integer", "minimum": 0}
		}
	}
	if cont, ok := fields["continuity"].(schema); ok {
		cp := cont["properties"].(schema)
		cp["schemaVersion"] = schema{"type": "integer", "const": planning.ContinuityPacketSchemaVersion}
		cp["asOf"] = sharedCivilDateSchema()
		cp["scopeMeta"] = schema{"$ref": "#/$defs/ScopeProjectionMeta"}
		cp["completeness"] = packetsCompletenessSchema()
		cp["advisorContacts"] = schema{"type": "array", "items": packetsProjectedAdvisorContactSchema()}
		cp["healthFlags"] = schema{"type": "array", "items": packetsGraphHealthFlagSchema()}
	}
	if own, ok := fields["ownership"].(schema); ok {
		op := own["properties"].(schema)
		op["schemaVersion"] = schema{"type": "integer", "const": planning.OwnershipEstatePacketSchemaVersion}
		op["asOf"] = sharedCivilDateSchema()
		op["scopeMeta"] = schema{"$ref": "#/$defs/ScopeProjectionMeta"}
		op["completeness"] = packetsCompletenessSchema()
		if g, ok := op["graph"].(schema); ok {
			refineHouseholdGraphResultFields(g["properties"].(schema))
		}
	}
	if cpa, ok := fields["cpa"].(schema); ok {
		cp := cpa["properties"].(schema)
		cp["schemaVersion"] = schema{"type": "integer", "const": planning.CPAPacketSchemaVersion}
		cp["asOf"] = sharedCivilDateSchema()
		cp["taxYear"] = packetsTaxYearSchema()
		cp["windowStart"] = sharedCivilDateSchema()
		cp["windowEnd"] = sharedCivilDateSchema()
		cp["packetDigest"] = sharedSHA256HexSchema()
		cp["scopeMeta"] = schema{"$ref": "#/$defs/ScopeProjectionMeta"}
		cp["documents"] = schema{"type": "array", "items": packetsProjectedDocumentRefSchema()}
		cp["missingInputs"] = schema{"type": "array", "items": sharedNonBlankStringSchema()}
	}
	if est, ok := fields["estate"].(schema); ok {
		ep := est["properties"].(schema)
		ep["schemaVersion"] = schema{"type": "integer", "const": planning.OwnershipEstatePacketSchemaVersion}
		ep["asOf"] = sharedCivilDateSchema()
		ep["scopeMeta"] = schema{"$ref": "#/$defs/ScopeProjectionMeta"}
		ep["completeness"] = packetsCompletenessSchema()
		if g, ok := ep["graph"].(schema); ok {
			refineHouseholdGraphResultFields(g["properties"].(schema))
		}
		ep["advisorContacts"] = schema{"type": "array", "items": packetsProjectedAdvisorContactSchema()}
	}
}

func packetsContractSchema(root schema, name string, request bool) {
	if !request {
		root["$defs"] = schema{
			"ViewScope":           packetsViewScopeSchema(),
			"ScopeProjectionMeta": packetsScopeProjectionMetaSchema(),
		}
		fields := root["properties"].(schema)
		switch name {
		case "household-graph":
			refineHouseholdGraphResultFields(fields)
		case "export-packet":
			fields["schemaVersion"] = schema{"type": "integer", "const": planning.PacketExportSchemaVersion}
			fields["kind"] = packetsKindSchema()
			fields["format"] = packetsFormatSchema()
			fields["asOf"] = sharedCivilDateSchema()
			fields["engineVersion"] = sharedNonBlankStringSchema()
			fields["packetDigest"] = sharedSHA256HexSchema()
			fields["scopeMeta"] = schema{"$ref": "#/$defs/ScopeProjectionMeta"}
			fields["completeness"] = packetsCompletenessSchema()
			fields["html"] = schema{"type": "string", "minLength": 1}
			fields["svg"] = schema{"type": "string", "minLength": 1}
			refineExportPacketResultNested(fields)
			root["oneOf"] = []schema{
				{
					"properties": schema{
						"kind":       schema{"const": string(planning.PacketKindSpouse)},
						"format":     packetsNonSVGFormatSchema(),
						"continuity": false,
						"ownership":  false,
						"cpa":        false,
						"estate":     false,
						"svg":        false,
					},
					"required": []string{"kind", "spouse"},
				},
				{
					"properties": schema{
						"kind":      schema{"const": string(planning.PacketKindContinuity)},
						"format":    packetsNonSVGFormatSchema(),
						"spouse":    false,
						"ownership": false,
						"cpa":       false,
						"estate":    false,
						"svg":       false,
					},
					"required": []string{"kind", "continuity"},
				},
				{
					"properties": schema{
						"kind":       schema{"const": string(planning.PacketKindOwnership)},
						"spouse":     false,
						"continuity": false,
						"cpa":        false,
						"estate":     false,
					},
					"required": []string{"kind", "ownership"},
				},
				{
					"properties": schema{
						"kind":       schema{"const": string(planning.PacketKindCPA)},
						"format":     packetsNonSVGFormatSchema(),
						"spouse":     false,
						"continuity": false,
						"ownership":  false,
						"estate":     false,
						"svg":        false,
					},
					"required": []string{"kind", "cpa"},
				},
				{
					"properties": schema{
						"kind":       schema{"const": string(planning.PacketKindEstate)},
						"spouse":     false,
						"continuity": false,
						"ownership":  false,
						"cpa":        false,
					},
					"required": []string{"kind", "estate"},
				},
			}
		}
		return
	}

	root["$defs"] = packetsVisibilityPolicyRequestDefs()
	fields := root["properties"].(schema)
	switch name {
	case "household-graph":
		fields["asOf"] = sharedCivilDateSchema()
		fields["viewScope"] = schema{"$ref": "#/$defs/ViewScope"}
		fields["visibilityPolicy"] = schema{"$ref": "#/$defs/VisibilityPolicy"}
		fields["realEstateMarketValues"] = closeNetWorthBridgeRealEstateMapSchema()
		fields["includeHealthFlags"] = schema{"type": "boolean"}
		applyViewScopeVisibilityPolicyExclusivity(root)
	case "export-packet":
		fields["kind"] = packetsKindSchema()
		fields["asOf"] = sharedCivilDateSchema()
		fields["format"] = packetsFormatSchema()
		fields["viewScope"] = schema{"$ref": "#/$defs/ViewScope"}
		fields["visibilityPolicy"] = schema{"$ref": "#/$defs/VisibilityPolicy"}
		fields["taxYear"] = packetsTaxYearSchema()
		fields["scenario"] = sharedNonBlankStringSchema()
		fields["fromDate"] = sharedCivilDateSchema()
		fields["realEstateMarketValues"] = closeNetWorthBridgeRealEstateMapSchema()
		applyViewScopeVisibilityPolicyExclusivity(root)
		root["oneOf"] = []schema{
			{
				"properties": schema{
					"kind":    schema{"const": string(planning.PacketKindSpouse)},
					"format":  packetsNonSVGFormatSchema(),
					"taxYear": false,
				},
				"required": []string{"kind"},
			},
			{
				"properties": schema{
					"kind":     schema{"const": string(planning.PacketKindContinuity)},
					"format":   packetsNonSVGFormatSchema(),
					"taxYear":  false,
					"scenario": false,
					"fromDate": false,
				},
				"required": []string{"kind"},
			},
			{
				"properties": schema{
					"kind":     schema{"const": string(planning.PacketKindOwnership)},
					"taxYear":  false,
					"scenario": false,
					"fromDate": false,
				},
				"required": []string{"kind"},
			},
			{
				"properties": schema{
					"kind":     schema{"const": string(planning.PacketKindCPA)},
					"format":   packetsNonSVGFormatSchema(),
					"scenario": false,
					"fromDate": false,
				},
				"required": []string{"kind"},
			},
			{
				"properties": schema{
					"kind":     schema{"const": string(planning.PacketKindEstate)},
					"taxYear":  false,
					"scenario": false,
					"fromDate": false,
				},
				"required": []string{"kind"},
			},
		}
	}
}
