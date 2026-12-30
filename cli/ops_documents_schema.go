package cli

import "github.com/KameronKales/planfi-cli/planning"

const (
	documentLocalURIPattern  = `^file:///[^/\s?#\\]+(?:/[^/\s?#\\]+)*$`
	documentSHA256Pattern    = `^[0-9a-f]{64}$`
	documentUTCInstantRegex  = `^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,9})?Z$`
	documentRecordedAtRegex  = `^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,9})?(?:Z|[+-][0-9]{2}:[0-9]{2})$`
	documentMultilinePattern = `^\S(?:[\s\S]*\S)?$`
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

func documentIDSchema() schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": planning.MaxDocumentIDChars,
		"pattern":   ownershipLabelPattern,
	}
}

func documentTextSchema() schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": planning.MaxDocumentTextBytes,
		"pattern":   ownershipLabelPattern,
	}
}

func documentNotesSchema() schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": planning.MaxAdvisorNotesBytes,
		"pattern":   documentMultilinePattern,
	}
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

func documentSHA256Schema() schema {
	return schema{
		"type":      "string",
		"minLength": planning.DocumentSHA256HexLen,
		"maxLength": planning.DocumentSHA256HexLen,
		"pattern":   documentSHA256Pattern,
	}
}

func documentUTCInstantSchema() schema {
	return schema{
		"type":    "string",
		"format":  "date-time",
		"pattern": documentUTCInstantRegex,
	}
}

func documentRecordedAtSchema() schema {
	return schema{
		"type":    "string",
		"format":  "date-time",
		"pattern": documentRecordedAtRegex,
	}
}

func documentCursorSchema() schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": planning.MaxDocumentURIBytes,
		"pattern":   ownershipLabelPattern,
	}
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
		"id": documentIDSchema(),
		"kind": schema{
			"type": "string",
			"enum": allDocumentKindEnum(),
		},
		"title":         documentTextSchema(),
		"uri":           documentLocalURISchema(),
		"sha256":        documentSHA256Schema(),
		"effectiveDate": ownershipDateSchema(),
		"expiresOn":     ownershipDateSchema(),
		"verifiedAt":    documentUTCInstantSchema(),
		"taxYear":       documentTaxYearSchema(),
		"poaType":       documentPOATypeSchema(),
		"linkedRefs":    documentLinkedRefsSchema(),
	}, "id", "kind", "title", "uri", "sha256", "effectiveDate", "linkedRefs")
	applyDocumentRefKindDiscriminatorRules(doc)
	return doc
}

func advisorContactPayloadSchema() schema {
	return objectSchema(schema{
		"id":         documentIDSchema(),
		"role":       documentAdvisorRoleSchema(),
		"name":       documentTextSchema(),
		"firm":       documentTextSchema(),
		"email":      documentTextSchema(),
		"phone":      documentTextSchema(),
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
			"items": documentIDSchema(),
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
		"revision":      ownershipCounterRevisionSchema(),
		"status":        schema{"type": "string", "enum": []string{string(planning.EnvelopeStatusActive), string(planning.EnvelopeStatusTombstoned)}},
		"effectiveAt":   ownershipDateSchema(),
		"recordedAt":    documentRecordedAtSchema(),
		"actorEntityId": documentIDSchema(),
		"sourceDocId":   documentIDSchema(),
		"proposalId":    documentIDSchema(),
	}, "targetRef", "revision", "status", "effectiveAt", "recordedAt")
}

func refineDocumentEnvelopeSchema(target schema, payload schema, status string) {
	fields := target["properties"].(schema)
	fields["schemaVersion"] = schema{"type": "integer", "const": 1}
	fields["revision"] = ownershipCounterRevisionSchema()
	if status != "" {
		fields["status"] = schema{"type": "string", "const": status}
	} else {
		fields["status"] = schema{"type": "string", "enum": []string{
			string(planning.EnvelopeStatusActive),
			string(planning.EnvelopeStatusTombstoned),
		}}
	}
	fields["effectiveAt"] = ownershipDateSchema()
	fields["recordedAt"] = documentRecordedAtSchema()
	fields["actorEntityId"] = documentIDSchema()
	fields["sourceDocId"] = documentIDSchema()
	fields["proposalId"] = documentIDSchema()
	fields["payload"] = payload
}

func refineDocumentMutationEnvelopeFields(fields schema) {
	fields["effectiveAt"] = ownershipDateSchema()
	fields["expectedRevision"] = ownershipCounterRevisionSchema()
	fields["actorEntityId"] = documentIDSchema()
	fields["sourceDocId"] = documentIDSchema()
	fields["proposalId"] = documentIDSchema()
}

func documentsContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "save-document-ref", "get-document-ref":
			refineDocumentEnvelopeSchema(root, documentRefPayloadSchema(), string(planning.EnvelopeStatusActive))
		case "list-document-refs":
			refineDocumentEnvelopeSchema(root["items"].(schema), documentRefPayloadSchema(), string(planning.EnvelopeStatusActive))
		case "archive-document-ref":
			refineDocumentEnvelopeSchema(root, documentRefPayloadSchema(), string(planning.EnvelopeStatusTombstoned))
		case "save-advisor-contact", "get-advisor-contact":
			refineDocumentEnvelopeSchema(root, advisorContactPayloadSchema(), string(planning.EnvelopeStatusActive))
		case "list-advisor-contacts":
			refineDocumentEnvelopeSchema(root["items"].(schema), advisorContactPayloadSchema(), string(planning.EnvelopeStatusActive))
		case "archive-advisor-contact":
			refineDocumentEnvelopeSchema(root, advisorContactPayloadSchema(), string(planning.EnvelopeStatusTombstoned))
		case "check-documents":
			fields := root["properties"].(schema)
			fields["asOf"] = ownershipDateSchema()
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
		refineDocumentMutationEnvelopeFields(fields)
		fields["payload"] = documentRefPayloadSchema()
	case "get-document-ref", "get-advisor-contact":
		fields["id"] = documentIDSchema()
	case "list-document-refs":
		fields["linkedRef"] = ownershipAnyAssetRefSchema()
		fields["taxYear"] = documentTaxYearSchema()
	case "archive-document-ref", "archive-advisor-contact":
		refineDocumentMutationEnvelopeFields(fields)
		fields["id"] = documentIDSchema()
	case "save-advisor-contact":
		refineDocumentMutationEnvelopeFields(fields)
		fields["payload"] = advisorContactPayloadSchema()
	case "list-advisor-contacts":
		fields["role"] = documentAdvisorRoleSchema()
		fields["linkedRef"] = ownershipAnyAssetRefSchema()
	case "check-documents":
		fields["asOf"] = ownershipDateSchema()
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
		fields["actorEntityId"] = documentIDSchema()
		fields["sourceDocId"] = documentIDSchema()
		fields["proposalId"] = documentIDSchema()
		fields["recordedFrom"] = documentRecordedAtSchema()
		fields["recordedUntil"] = documentRecordedAtSchema()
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
