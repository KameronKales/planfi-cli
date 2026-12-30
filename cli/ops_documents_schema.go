package cli

import "github.com/KameronKales/planfi-cli/planning"

const (
	documentLocalURIPattern = `^file:///[^/\s?#\\]+(?:/[^/\s?#\\]+)*$`
)

func init() {
	for _, name := range []string{
		"save-document-ref",
		"get-document-ref",
		"list-document-refs",
		"archive-document-ref",
		"save-advisor-contact",
		"get-advisor-contact",
		"list-advisor-contacts",
		"archive-advisor-contact",
		"check-documents",
		"audit-log",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			documentsContractSchema(root, opName, request)
		})
	}
}

func documentNotesSchema() schema {
	return sharedBoundedMultilineTextSchema(planning.MaxAdvisorNotesBytes)
}

func documentLocalURISchema() schema {
	return schema{
		"type":      "string",
		"format":    "uri",
		"minLength": 9,
		"maxLength": planning.MaxDocumentURIBytes,
		"pattern":   documentLocalURIPattern,
	}
}

func documentCursorSchema() schema {
	return sharedBoundedSingleLineTextSchema(planning.MaxDocumentURIBytes)
}

func documentLinkedRefsSchema() schema {
	return schema{
		"type":        "array",
		"maxItems":    planning.MaxDocumentLinkedRefs,
		"uniqueItems": true,
		"items":       ownershipAnyAssetRefSchema(),
	}
}

func documentTaxYearSchema() schema {
	return schema{
		"type":    "integer",
		"minimum": planning.MinDocumentTaxYear,
		"maximum": planning.MaxDocumentTaxYear,
	}
}

func documentPOATypeSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.POATypeFinancial),
			string(planning.POATypeMedical),
		},
	}
}

func documentAdvisorRoleSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.AdvisorRoleCPA),
			string(planning.AdvisorRoleEstateAttorney),
			string(planning.AdvisorRoleInsurance),
			string(planning.AdvisorRoleAdvisor),
			string(planning.AdvisorRoleHR),
		},
	}
}

func applyKindDiscriminatorRules(target schema) {
	target["if"] = schema{
		"properties": schema{
			"kind": schema{"const": string(planning.DocumentKind1040)},
		},
	}
	target["then"] = schema{
		"required": []string{"taxYear"},
		"properties": schema{
			"poaType": false,
		},
	}
	target["else"] = schema{
		"if": schema{
			"properties": schema{
				"kind": schema{"const": string(planning.DocumentKindPOA)},
			},
		},
		"then": schema{
			"required": []string{"poaType"},
			"properties": schema{
				"taxYear": false,
			},
		},
		"else": schema{
			"properties": schema{
				"taxYear": false,
				"poaType": false,
			},
		},
	}
}

func applyDocumentRefKindDiscriminatorRules(target schema) {
	target["if"] = schema{
		"properties": schema{
			"kind": schema{
				"enum": []string{
					string(planning.DocumentKind1040),
					string(planning.DocumentKindK1),
					string(planning.DocumentKind1099),
					string(planning.DocumentKindEstimatedTaxReceipt),
				},
			},
		},
	}
	target["then"] = schema{
		"required": []string{"taxYear"},
		"properties": schema{
			"poaType": false,
		},
	}
	target["else"] = schema{
		"if": schema{
			"properties": schema{
				"kind": schema{
					"enum": []string{
						string(planning.DocumentKindW2),
						string(planning.DocumentKindPaystub),
						string(planning.DocumentKindStatement),
						string(planning.DocumentKindCapitalImprovement),
					},
				},
			},
		},
		"then": schema{
			"properties": schema{
				"poaType": false,
			},
		},
		"else": schema{
			"if": schema{
				"properties": schema{
					"kind": schema{"const": string(planning.DocumentKindPOA)},
				},
			},
			"then": schema{
				"required": []string{"poaType"},
				"properties": schema{
					"taxYear": false,
				},
			},
			"else": schema{
				"properties": schema{
					"taxYear": false,
					"poaType": false,
				},
			},
		},
	}
}

func allDocumentKindEnum() []string {
	return []string{
		string(planning.DocumentKindTrust),
		string(planning.DocumentKindWill),
		string(planning.DocumentKindPOA),
		string(planning.DocumentKindDeed),
		string(planning.DocumentKindPolicyDec),
		string(planning.DocumentKind1040),
		string(planning.DocumentKindW2),
		string(planning.DocumentKindPaystub),
		string(planning.DocumentKindStatement),
		string(planning.DocumentKindCapitalImprovement),
		string(planning.DocumentKindK1),
		string(planning.DocumentKind1099),
		string(planning.DocumentKindEstimatedTaxReceipt),
	}
}

func documentRefPayloadSchema() schema {
	doc := objectSchema(schema{
		"id": sharedProvenanceIDSchema(),
		"kind": schema{
			"type": "string",
			"enum": allDocumentKindEnum(),
		},
		"title":         sharedBoundedSingleLineTextSchema(planning.MaxDocumentTextBytes),
		"uri":           documentLocalURISchema(),
		"sha256":        sharedSHA256HexSchema(),
		"effectiveDate": sharedISODateSchema(),
		"expiresOn":     sharedISODateSchema(),
		"verifiedAt":    sharedUTCInstantSchema(),
		"taxYear":       documentTaxYearSchema(),
		"poaType":       documentPOATypeSchema(),
		"linkedRefs":    documentLinkedRefsSchema(),
	}, "id", "kind", "title", "uri", "sha256", "effectiveDate", "linkedRefs")
	applyDocumentRefKindDiscriminatorRules(doc)
	return doc
}

func advisorContactPayloadSchema() schema {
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

func checkDocumentRequirementSchema() schema {
	req := objectSchema(schema{
		"kind": schema{
			"type": "string",
			"enum": []string{
				string(planning.DocumentKindTrust),
				string(planning.DocumentKindWill),
				string(planning.DocumentKindPOA),
				string(planning.DocumentKindDeed),
				string(planning.DocumentKindPolicyDec),
				string(planning.DocumentKind1040),
			},
		},
		"linkedRef": ownershipAnyAssetRefSchema(),
		"poaType":   documentPOATypeSchema(),
		"taxYear":   documentTaxYearSchema(),
	}, "kind", "linkedRef")
	applyKindDiscriminatorRules(req)
	return req
}

func checkDocumentRowSchema() schema {
	row := objectSchema(schema{
		"requirement": checkDocumentRequirementSchema(),
		"status": schema{
			"type": "string",
			"enum": []string{
				string(planning.CheckDocumentStatusCurrent),
				string(planning.CheckDocumentStatusUnverified),
				string(planning.CheckDocumentStatusExpired),
				string(planning.CheckDocumentStatusMissing),
				string(planning.CheckDocumentStatusUnknownTarget),
			},
		},
		"documentIds": schema{
			"type":  "array",
			"items": sharedProvenanceIDSchema(),
		},
	}, "requirement", "status", "documentIds")
	row["if"] = schema{
		"properties": schema{
			"status": schema{
				"enum": []string{
					string(planning.CheckDocumentStatusMissing),
					string(planning.CheckDocumentStatusUnknownTarget),
				},
			},
		},
	}
	row["then"] = schema{
		"properties": schema{
			"documentIds": schema{"maxItems": 0},
		},
	}
	return row
}

func auditLogTargetRefSchema() schema {
	return objectSchema(schema{
		"domain": schema{
			"type": "string",
			"enum": planning.AuditLogCoveredDomains(),
		},
		"keyParts": schema{
			"type":     "array",
			"minItems": 1,
			"items": schema{
				"type":      "string",
				"minLength": 1,
				"maxLength": planning.MaxDocumentURIBytes,
			},
		},
	}, "domain", "keyParts")
}

func auditLogEntrySchema() schema {
	return objectSchema(schema{
		"targetRef":     auditLogTargetRefSchema(),
		"revision":      sharedCounterRevisionSchema(),
		"status":        schema{"type": "string", "enum": []string{string(planning.EnvelopeStatusActive), string(planning.EnvelopeStatusTombstoned)}},
		"effectiveAt":   sharedISODateSchema(),
		"recordedAt":    sharedRFC3339DateTimeSchema(),
		"actorEntityId": sharedProvenanceIDSchema(),
		"sourceDocId":   sharedProvenanceIDSchema(),
		"proposalId":    sharedProvenanceIDSchema(),
	}, "targetRef", "revision", "status", "effectiveAt", "recordedAt")
}

func documentsContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "save-document-ref", "get-document-ref":
			refineVersionedEnvelopeSchema(root, documentRefPayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "list-document-refs":
			refineVersionedEnvelopeSchema(root["items"].(schema), documentRefPayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "archive-document-ref":
			refineVersionedEnvelopeSchema(root, documentRefPayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusTombstoned)))
		case "save-advisor-contact", "get-advisor-contact":
			refineVersionedEnvelopeSchema(root, advisorContactPayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "list-advisor-contacts":
			refineVersionedEnvelopeSchema(root["items"].(schema), advisorContactPayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "archive-advisor-contact":
			refineVersionedEnvelopeSchema(root, advisorContactPayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusTombstoned)))
		case "check-documents":
			fields := root["properties"].(schema)
			fields["asOf"] = sharedISODateSchema()
			fields["checks"] = schema{
				"type":  "array",
				"items": checkDocumentRowSchema(),
			}
		case "audit-log":
			root["$defs"] = schema{
				"ViewScope":           packetsViewScopeSchema(),
				"ScopeProjectionMeta": packetsScopeProjectionMetaSchema(),
			}
			fields := root["properties"].(schema)
			fields["entries"] = schema{
				"type":  "array",
				"items": auditLogEntrySchema(),
			}
			fields["coveredDomains"] = schema{
				"type": "array",
				"items": schema{
					"type": "string",
					"enum": planning.AuditLogCoveredDomains(),
				},
			}
			fields["nextCursor"] = documentCursorSchema()
			fields["scopeMeta"] = schema{"$ref": "#/$defs/ScopeProjectionMeta"}
		}
		return
	}

	fields, _ := root["properties"].(schema)
	switch name {
	case "save-document-ref":
		refineVersionedMutationEnvelopeFields(fields, isoDateEnvelopeOptions(""))
		fields["payload"] = documentRefPayloadSchema()
	case "get-document-ref", "get-advisor-contact":
		fields["id"] = sharedProvenanceIDSchema()
	case "list-document-refs":
		fields["linkedRef"] = ownershipAnyAssetRefSchema()
		fields["taxYear"] = documentTaxYearSchema()
	case "archive-document-ref", "archive-advisor-contact":
		refineVersionedMutationEnvelopeFields(fields, isoDateEnvelopeOptions(""))
		fields["id"] = sharedProvenanceIDSchema()
	case "save-advisor-contact":
		refineVersionedMutationEnvelopeFields(fields, isoDateEnvelopeOptions(""))
		fields["payload"] = advisorContactPayloadSchema()
	case "list-advisor-contacts":
		fields["role"] = documentAdvisorRoleSchema()
		fields["linkedRef"] = ownershipAnyAssetRefSchema()
	case "check-documents":
		fields["asOf"] = sharedISODateSchema()
		fields["requirements"] = schema{
			"type":        "array",
			"minItems":    planning.MinCheckDocumentRequirements,
			"maxItems":    planning.MaxCheckDocumentRequirements,
			"uniqueItems": true,
			"items":       checkDocumentRequirementSchema(),
		}
	case "audit-log":
		root["$defs"] = packetsVisibilityPolicyRequestDefs()
		fields["targetRef"] = auditLogTargetRefSchema()
		fields["actorEntityId"] = sharedProvenanceIDSchema()
		fields["sourceDocId"] = sharedProvenanceIDSchema()
		fields["proposalId"] = sharedProvenanceIDSchema()
		fields["recordedFrom"] = sharedRFC3339DateTimeSchema()
		fields["recordedUntil"] = sharedRFC3339DateTimeSchema()
		fields["limit"] = schema{
			"type":    "integer",
			"minimum": planning.MinAuditLogLimit,
			"maximum": planning.MaxAuditLogLimit,
		}
		fields["after"] = documentCursorSchema()
		fields["viewScope"] = schema{"$ref": "#/$defs/ViewScope"}
		fields["visibilityPolicy"] = schema{"$ref": "#/$defs/VisibilityPolicy"}
		applyViewScopeVisibilityPolicyExclusivity(root)
	}
}
