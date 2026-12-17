package cli

import "github.com/KameronKales/planfi-cli/planning"

const (
	ownershipLabelPattern       = `^\S(?:.*\S)?$`
	ownershipISODatePattern     = `^[0-9]{4}-[0-9]{2}-[0-9]{2}$`
	ownershipCounterRevPattern  = `^[1-9][0-9]*$`
	ownershipEntityRefPattern   = `^entity:(?:[A-Za-z0-9._~-]|%[0-9A-F]{2})+$`
	ownershipOwnableRefPattern  = `^(?:account|property|policy|grant|other):(?:[A-Za-z0-9._~-]|%[0-9A-F]{2})+$`
	ownershipAnyAssetRefPattern = `^(?:account|property|policy|grant|other|entity|doc):(?:[A-Za-z0-9._~-]|%[0-9A-F]{2})+$`
	ownershipAuditPathPattern   = `^(?:|/.*)$`
)

func init() {
	for _, name := range []string{
		"save-household-entity",
		"get-household-entity",
		"list-household-entities",
		"archive-household-entity",
		"save-estate-instrument",
		"get-estate-instrument",
		"list-estate-instruments",
		"archive-estate-instrument",
		"save-ownership-edge",
		"get-ownership-edge",
		"list-ownership-edges",
		"archive-ownership-edge",
		"audit-ownership",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			ownershipContractSchema(root, opName, request)
		})
	}
}

func ownershipLabelSchema() schema {
	return schema{"type": "string", "minLength": 1, "pattern": ownershipLabelPattern}
}

func ownershipDateSchema() schema {
	return schema{"type": "string", "format": "date", "pattern": ownershipISODatePattern}
}

func ownershipCounterRevisionSchema() schema {
	return schema{"type": "string", "pattern": ownershipCounterRevPattern}
}

func ownershipProvenanceSchema() schema {
	return schema{"type": "string", "maxLength": 128}
}

func ownershipEntityRefSchema() schema {
	return schema{"type": "string", "pattern": ownershipEntityRefPattern}
}

func ownershipOwnableRefSchema() schema {
	return schema{"type": "string", "pattern": ownershipOwnableRefPattern}
}

func ownershipAnyAssetRefSchema() schema {
	return schema{"type": "string", "pattern": ownershipAnyAssetRefPattern}
}

func ownershipHouseholdEntityPayloadSchema() schema {
	return objectSchema(schema{
		"id": ownershipLabelSchema(),
		"kind": schema{"type": "string", "enum": []string{
			string(planning.HouseholdEntityPerson),
			string(planning.HouseholdEntityTrust),
			string(planning.HouseholdEntityLLC),
			string(planning.HouseholdEntityEstate),
		}},
		"displayName": ownershipLabelSchema(),
	}, "id", "kind", "displayName")
}

func ownershipEstateAppointmentSchema() schema {
	appt := objectSchema(schema{
		"role": schema{"type": "string", "enum": []string{
			string(planning.EstateRoleGrantor),
			string(planning.EstateRoleTrustee),
			string(planning.EstateRoleSuccessorTrustee),
			string(planning.EstateRoleExecutor),
			string(planning.EstateRoleGuardian),
			string(planning.EstateRoleAgent),
		}},
		"entityRef": ownershipEntityRefSchema(),
		"priority":  schema{"type": "integer", "minimum": 1},
		"wardRef":   ownershipEntityRefSchema(),
	}, "role", "entityRef", "priority")
	appt["if"] = schema{"properties": schema{"role": schema{"const": string(planning.EstateRoleGuardian)}}}
	appt["then"] = schema{"required": []string{"wardRef"}}
	appt["else"] = schema{"properties": schema{"wardRef": false}}
	return appt
}

func ownershipEstateInstrumentPayloadSchema() schema {
	inst := objectSchema(schema{
		"id": ownershipLabelSchema(),
		"kind": schema{"type": "string", "enum": []string{
			string(planning.EstateInstrumentRevocableTrust),
			string(planning.EstateInstrumentIrrevocableTrust),
			string(planning.EstateInstrumentWill),
			string(planning.EstateInstrumentFinPOA),
			string(planning.EstateInstrumentMedPOA),
		}},
		"subjectRefs": schema{
			"type":        "array",
			"minItems":    1,
			"uniqueItems": true,
			"items":       ownershipEntityRefSchema(),
		},
		"appointments": schema{
			"type":  "array",
			"items": ownershipEstateAppointmentSchema(),
		},
	}, "id", "kind", "subjectRefs", "appointments")
	inst["if"] = schema{
		"properties": schema{
			"kind": schema{"enum": []string{
				string(planning.EstateInstrumentRevocableTrust),
				string(planning.EstateInstrumentIrrevocableTrust),
			}},
		},
	}
	inst["then"] = schema{
		"properties": schema{
			"subjectRefs": schema{"maxItems": 1},
			"appointments": schema{
				"items": schema{
					"properties": schema{
						"role": schema{"enum": []string{
							string(planning.EstateRoleGrantor),
							string(planning.EstateRoleTrustee),
							string(planning.EstateRoleSuccessorTrustee),
						}},
					},
				},
			},
		},
	}
	inst["else"] = schema{
		"if": schema{"properties": schema{"kind": schema{"const": string(planning.EstateInstrumentWill)}}},
		"then": schema{
			"properties": schema{
				"appointments": schema{
					"items": schema{
						"properties": schema{
							"role": schema{"enum": []string{
								string(planning.EstateRoleExecutor),
								string(planning.EstateRoleGuardian),
							}},
						},
					},
				},
			},
		},
		"else": schema{
			"properties": schema{
				"appointments": schema{
					"items": schema{
						"properties": schema{
							"role": schema{"const": string(planning.EstateRoleAgent)},
						},
					},
				},
			},
		},
	}
	return inst
}

func ownershipTitleSchema() schema {
	title := objectSchema(schema{
		"kind": schema{"type": "string", "enum": []string{
			string(planning.OwnershipTitleIndividual),
			string(planning.OwnershipTitleJoint),
			string(planning.OwnershipTitleTrust),
			string(planning.OwnershipTitleLLC),
			string(planning.OwnershipTitleEstate),
			string(planning.OwnershipTitleUGMA),
			string(planning.OwnershipTitleUTMA),
		}},
		"holderRefs": schema{
			"type":        "array",
			"minItems":    1,
			"uniqueItems": true,
			"items":       ownershipEntityRefSchema(),
		},
		"custodianRef": ownershipEntityRefSchema(),
	}, "kind", "holderRefs")
	title["if"] = schema{"properties": schema{"kind": schema{"enum": []string{string(planning.OwnershipTitleUGMA), string(planning.OwnershipTitleUTMA)}}}}
	title["then"] = schema{
		"required": []string{"custodianRef"},
		"properties": schema{
			"holderRefs": schema{"minItems": 1, "maxItems": 1},
		},
	}
	title["else"] = schema{
		"properties": schema{
			"custodianRef": false,
		},
		"if": schema{"properties": schema{"kind": schema{"const": string(planning.OwnershipTitleJoint)}}},
		"then": schema{
			"properties": schema{
				"holderRefs": schema{"minItems": 2},
			},
		},
		"else": schema{
			"properties": schema{
				"holderRefs": schema{"minItems": 1, "maxItems": 1},
			},
		},
	}
	return title
}

func ownershipShareSchema() schema {
	return objectSchema(schema{
		"entityRef": ownershipEntityRefSchema(),
		"bps":       schema{"type": "integer", "minimum": planning.MinOwnershipShareBps, "maximum": planning.MaxOwnershipBps},
	}, "entityRef", "bps")
}

func ownershipBeneficiariesSchema() schema {
	ben := objectSchema(schema{
		"applicability": schema{"type": "string", "enum": []string{
			string(planning.BeneficiaryApplicabilityDesignated),
			string(planning.BeneficiaryApplicabilityNotApplicable),
			string(planning.BeneficiaryApplicabilityUnknown),
		}},
		"primary": schema{
			"type":  "array",
			"items": ownershipShareSchema(),
		},
		"contingent": schema{
			"type":  "array",
			"items": ownershipShareSchema(),
		},
	})
	ben["if"] = schema{
		"required": []string{"applicability"},
		"properties": schema{
			"applicability": schema{"const": string(planning.BeneficiaryApplicabilityDesignated)},
		},
	}
	ben["else"] = schema{
		"properties": schema{
			"primary":    schema{"maxItems": 0},
			"contingent": schema{"maxItems": 0},
		},
	}
	return ben
}

func ownershipEdgePayloadSchema() schema {
	edge := objectSchema(schema{
		"assetRef":       ownershipOwnableRefSchema(),
		"currentTitling": ownershipTitleSchema(),
		"targetTitling":  ownershipTitleSchema(),
		"fundingStatus": schema{"type": "string", "enum": []string{
			string(planning.OwnershipFundingFunded),
			string(planning.OwnershipFundingPending),
			string(planning.OwnershipFundingIntentionallyOutside),
		}},
		"owners": schema{
			"type":     "array",
			"minItems": 1,
			"items":    ownershipShareSchema(),
		},
		"beneficiaries": ownershipBeneficiariesSchema(),
		"transferEvidence": schema{"type": "string", "enum": []string{
			string(planning.TransferEvidenceSurvivorship),
			string(planning.TransferEvidencePODTOD),
			string(planning.TransferEvidenceNone),
			string(planning.TransferEvidenceUnknown),
		}},
		"verifiedAsOf": ownershipDateSchema(),
	}, "assetRef", "currentTitling", "targetTitling", "fundingStatus", "owners")
	edge["if"] = schema{"properties": schema{"fundingStatus": schema{"const": string(planning.OwnershipFundingFunded)}}}
	edge["then"] = schema{
		"properties": schema{
			"currentTitling": schema{"properties": schema{"kind": schema{"const": string(planning.OwnershipTitleTrust)}}},
			"targetTitling":  schema{"properties": schema{"kind": schema{"const": string(planning.OwnershipTitleTrust)}}},
		},
	}
	edge["else"] = schema{
		"if": schema{"properties": schema{"fundingStatus": schema{"const": string(planning.OwnershipFundingPending)}}},
		"then": schema{
			"properties": schema{
				"targetTitling": schema{"properties": schema{"kind": schema{"const": string(planning.OwnershipTitleTrust)}}},
			},
		},
		"else": schema{
			"properties": schema{
				"currentTitling": schema{"properties": schema{"kind": schema{"not": schema{"const": string(planning.OwnershipTitleTrust)}}}},
				"targetTitling":  schema{"properties": schema{"kind": schema{"not": schema{"const": string(planning.OwnershipTitleTrust)}}}},
			},
		},
	}
	return edge
}

func refineOwnershipEnvelopeSchema(target schema, payload schema, status string) {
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
	fields["recordedAt"] = schema{"type": "string", "format": "date-time"}
	fields["actorEntityId"] = ownershipProvenanceSchema()
	fields["sourceDocId"] = ownershipProvenanceSchema()
	fields["proposalId"] = ownershipProvenanceSchema()
	fields["payload"] = payload
}

func refineOwnershipMutationEnvelopeFields(fields schema) {
	fields["effectiveAt"] = ownershipDateSchema()
	fields["expectedRevision"] = ownershipCounterRevisionSchema()
	fields["actorEntityId"] = ownershipProvenanceSchema()
	fields["sourceDocId"] = ownershipProvenanceSchema()
	fields["proposalId"] = ownershipProvenanceSchema()
}

func ownershipContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "save-household-entity", "get-household-entity":
			refineOwnershipEnvelopeSchema(root, ownershipHouseholdEntityPayloadSchema(), string(planning.EnvelopeStatusActive))
		case "list-household-entities":
			refineOwnershipEnvelopeSchema(root["items"].(schema), ownershipHouseholdEntityPayloadSchema(), string(planning.EnvelopeStatusActive))
		case "archive-household-entity":
			refineOwnershipEnvelopeSchema(root, ownershipHouseholdEntityPayloadSchema(), string(planning.EnvelopeStatusTombstoned))
		case "save-estate-instrument", "get-estate-instrument":
			refineOwnershipEnvelopeSchema(root, ownershipEstateInstrumentPayloadSchema(), string(planning.EnvelopeStatusActive))
		case "list-estate-instruments":
			refineOwnershipEnvelopeSchema(root["items"].(schema), ownershipEstateInstrumentPayloadSchema(), string(planning.EnvelopeStatusActive))
		case "archive-estate-instrument":
			refineOwnershipEnvelopeSchema(root, ownershipEstateInstrumentPayloadSchema(), string(planning.EnvelopeStatusTombstoned))
		case "save-ownership-edge", "get-ownership-edge":
			refineOwnershipEnvelopeSchema(root, ownershipEdgePayloadSchema(), string(planning.EnvelopeStatusActive))
		case "list-ownership-edges":
			refineOwnershipEnvelopeSchema(root["items"].(schema), ownershipEdgePayloadSchema(), string(planning.EnvelopeStatusActive))
		case "archive-ownership-edge":
			refineOwnershipEnvelopeSchema(root, ownershipEdgePayloadSchema(), string(planning.EnvelopeStatusTombstoned))
		case "audit-ownership":
			fields := root["properties"].(schema)
			fields["assetsReviewed"] = schema{"type": "integer", "minimum": 0}
			findingProps := fields["findings"].(schema)["items"].(schema)["properties"].(schema)
			findingProps["ref"] = ownershipAnyAssetRefSchema()
			findingProps["code"] = schema{"type": "string", "enum": []string{
				string(planning.OwnershipFindingMissingEdge),
				string(planning.OwnershipFindingUnresolvedAsset),
				string(planning.OwnershipFindingPendingTrustRetitling),
				string(planning.OwnershipFindingUnverifiedTitle),
				string(planning.OwnershipFindingMissingPrimary),
				string(planning.OwnershipFindingMissingContingent),
				string(planning.OwnershipFindingDesignationUnverified),
				string(planning.OwnershipFindingIndividualRecorded),
				string(planning.OwnershipFindingReviewAccountTitling),
				string(planning.OwnershipFindingPotentialProbate),
				string(planning.OwnershipFindingTransferUnknown),
			}}
			findingProps["path"] = schema{"type": "string", "pattern": ownershipAuditPathPattern}
		}
		return
	}

	fields, _ := root["properties"].(schema)
	switch name {
	case "save-household-entity":
		refineOwnershipMutationEnvelopeFields(fields)
		fields["payload"] = ownershipHouseholdEntityPayloadSchema()
	case "get-household-entity", "get-estate-instrument":
		fields["id"] = ownershipLabelSchema()
	case "archive-household-entity", "archive-estate-instrument":
		refineOwnershipMutationEnvelopeFields(fields)
		fields["id"] = ownershipLabelSchema()
	case "save-estate-instrument":
		refineOwnershipMutationEnvelopeFields(fields)
		fields["payload"] = ownershipEstateInstrumentPayloadSchema()
	case "save-ownership-edge":
		refineOwnershipMutationEnvelopeFields(fields)
		fields["payload"] = ownershipEdgePayloadSchema()
	case "get-ownership-edge":
		fields["assetRef"] = ownershipOwnableRefSchema()
	case "archive-ownership-edge":
		refineOwnershipMutationEnvelopeFields(fields)
		fields["assetRef"] = ownershipOwnableRefSchema()
	case "list-household-entities", "list-estate-instruments", "list-ownership-edges", "audit-ownership":
		// Empty closed object: additionalProperties: false, properties: {}.
	}
}
