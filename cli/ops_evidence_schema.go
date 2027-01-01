package cli

import (
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

const (
	evidenceTargetRefPattern     = `^(?:bank|card|account|loan|property|other|grant|entity|policy|instrument|ownership|mandate|doc|tax|scenario):(?:[A-Za-z0-9._~-]|%[0-9A-F]{2})+$`
	evidenceFieldPathPattern     = `^(?:/(?:[^~/]|~[01])+)+$`
	evidenceCharacterSpanPattern = `^[0-9]+:[0-9]+$`
	evidenceCurrencyCodePattern  = `^[A-Z]{3}$`
	evidenceDecimalAmountPattern = `^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?$`
)

func init() {
	for _, name := range []string{
		"archive-evidence-ref",
		"assess-evidence-conflicts",
		"discover-missing-evidence",
		"get-evidence-ref",
		"get-extraction-intake",
		"intake-document-extraction",
		"list-evidence-refs",
		"list-extraction-intakes",
		"resolve-evidence-conflict",
		"save-evidence-ref",
		"verify-evidence-ref",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			evidenceContractSchema(root, opName, request)
		})
	}
}

func evidenceIDSchema() schema {
	return sharedPatternIDSchema(planning.EvidenceMaxIDBytes, sharedLowercaseCanonicalIDPattern)
}

func evidenceTargetRefSchema() schema {
	return schema{
		"type":      "string",
		"minLength": 5,
		"pattern":   evidenceTargetRefPattern,
	}
}

func evidenceFieldPathSchema() schema {
	return schema{
		"type":      "string",
		"minLength": planning.EvidenceMinFieldPathBytes,
		"maxLength": planning.EvidenceMaxFieldPathBytes,
		"pattern":   evidenceFieldPathPattern,
	}
}

func evidenceQualityStateSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.EvidenceQualityAuthoritativeObserved),
			string(planning.EvidenceQualityManualAttested),
			string(planning.EvidenceQualityInferred),
			string(planning.EvidenceQualityEstimated),
			string(planning.EvidenceQualityUnverifiedExtraction),
		},
	}
}

func evidencePromoteQualityStateSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.EvidenceQualityAuthoritativeObserved),
			string(planning.EvidenceQualityManualAttested),
		},
	}
}

func evidenceEffectiveStateSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.EffectiveEvidenceAuthoritativeObserved),
			string(planning.EffectiveEvidenceManualAttested),
			string(planning.EffectiveEvidenceInferred),
			string(planning.EffectiveEvidenceEstimated),
			string(planning.EffectiveEvidenceUnverifiedExtraction),
			string(planning.EffectiveEvidenceConflicting),
			string(planning.EffectiveEvidenceMissing),
		},
	}
}

func evidenceVerificationStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.EvidenceVerificationUnverified),
			string(planning.EvidenceVerificationVerified),
			string(planning.EvidenceVerificationRejected),
			string(planning.EvidenceVerificationSuperseded),
		},
	}
}

func evidenceExtractionMethodSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.EvidenceMethodAuthoritativeFeed),
			string(planning.EvidenceMethodStructuredParser),
			string(planning.EvidenceMethodOCRExtraction),
			string(planning.EvidenceMethodLLMExtraction),
			string(planning.EvidenceMethodHybridExtraction),
			string(planning.EvidenceMethodManualEntry),
			string(planning.EvidenceMethodDerivedCalculation),
		},
	}
}

func evidenceIntakeExtractionMethodSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.EvidenceMethodStructuredParser),
			string(planning.EvidenceMethodOCRExtraction),
			string(planning.EvidenceMethodLLMExtraction),
			string(planning.EvidenceMethodHybridExtraction),
			string(planning.EvidenceMethodManualEntry),
		},
	}
}

func evidenceDocumentProfileSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.ExtractionProfileTrust),
			string(planning.ExtractionProfileWill),
			string(planning.ExtractionProfilePropertyDeed),
			string(planning.ExtractionProfileInsurancePolicy),
			string(planning.ExtractionProfileBrokerageStatement),
			string(planning.ExtractionProfilePayrollRecord),
			string(planning.ExtractionProfileTaxDocument),
			string(planning.ExtractionProfileLoanStatement),
		},
	}
}

func evidenceIntakeCompletenessSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.IntakeCompletenessPartial),
			string(planning.IntakeCompletenessComplete),
		},
	}
}

func evidenceIntakeStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.ExtractionIntakeStatusCreated),
			string(planning.ExtractionIntakeStatusUpdated),
			string(planning.ExtractionIntakeStatusDuplicate),
			string(planning.ExtractionIntakeStatusPreview),
		},
	}
}

func evidenceScopeSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.EvidenceScopeEstateOwnership),
			string(planning.EvidenceScopeInsuranceRisk),
			string(planning.EvidenceScopeRealEstateDebt),
			string(planning.EvidenceScopeRetirementTax),
			string(planning.EvidenceScopeCashIngestion),
			string(planning.EvidenceScopePayrollIncome),
		},
	}
}

func evidenceMissingPrioritySchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.MissingEvidencePriorityCritical),
			string(planning.MissingEvidencePriorityHigh),
			string(planning.MissingEvidencePriorityMedium),
			string(planning.MissingEvidencePriorityLow),
		},
	}
}

func evidenceMissingCodeSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.MissingEvidenceCodeMissing),
			string(planning.MissingEvidenceCodeUnverifiedReview),
			string(planning.MissingEvidenceCodeConflictingResolve),
			string(planning.MissingEvidenceCodeDocumentChanged),
			string(planning.MissingEvidenceCodeStaleSourceCoverage),
		},
	}
}

func evidenceVerifyActionSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.VerifyEvidenceActionVerify),
			string(planning.VerifyEvidenceActionReject),
		},
	}
}

func evidenceConflictStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.EvidenceConflictStatusNone),
			string(planning.EvidenceConflictStatusCorroborated),
			string(planning.EvidenceConflictStatusAuthorityResolvable),
			string(planning.EvidenceConflictStatusHumanApprovalRequired),
		},
	}
}

func evidenceConflictCodeSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.EvidenceConflictCodeValueDisagreement),
			string(planning.EvidenceConflictCodeUnverifiedPendingSupersede),
			string(planning.EvidenceConflictCodeDocumentDigestDrift),
		},
	}
}

func evidenceResolutionPolicySchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.EvidenceResolutionPolicyAuthorityPrecedence),
			string(planning.EvidenceResolutionPolicyHumanApproval),
		},
	}
}

func evidenceLoserActionSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.EvidenceLoserActionSuperseded),
			string(planning.EvidenceLoserActionRejected),
		},
	}
}

func evidenceModelConfidenceBpsSchema() schema {
	return schema{
		"type":        "integer",
		"minimum":     planning.EvidenceMinModelConfidenceBps,
		"maximum":     planning.EvidenceMaxModelConfidenceBps,
		"description": "Advisory extraction confidence in integer basis points (0..10000); never affects verification, conflict precedence, or human approval gates.",
	}
}

func evidenceCurrencyAmountSchema() schema {
	return objectSchema(schema{
		"currency": schema{
			"type":    "string",
			"pattern": evidenceCurrencyCodePattern,
		},
		"amount": schema{
			"type":    "string",
			"pattern": evidenceDecimalAmountPattern,
		},
	}, "currency", "amount")
}

func evidenceValueSchema() schema {
	return schema{
		"oneOf": []schema{
			objectSchema(schema{
				"kind": schema{"type": "string", "const": string(planning.EvidenceValueUSD)},
				"usd":  planwire.USDSchema(),
			}, "kind", "usd"),
			objectSchema(schema{
				"kind":           schema{"type": "string", "const": string(planning.EvidenceValueCurrencyAmount)},
				"currencyAmount": evidenceCurrencyAmountSchema(),
			}, "kind", "currencyAmount"),
			objectSchema(schema{
				"kind": schema{"type": "string", "const": string(planning.EvidenceValueBps)},
				"bps":  schema{"type": "integer"},
			}, "kind", "bps"),
			objectSchema(schema{
				"kind": schema{"type": "string", "const": string(planning.EvidenceValueDate)},
				"date": sharedCivilDateSchema(),
			}, "kind", "date"),
			objectSchema(schema{
				"kind":    schema{"type": "string", "const": string(planning.EvidenceValueInteger)},
				"integer": schema{"type": "integer"},
			}, "kind", "integer"),
			objectSchema(schema{
				"kind":    schema{"type": "string", "const": string(planning.EvidenceValueBoolean)},
				"boolean": schema{"type": "boolean"},
			}, "kind", "boolean"),
			objectSchema(schema{
				"kind":   schema{"type": "string", "const": string(planning.EvidenceValueString)},
				"string": sharedNonBlankTextSchema(planning.EvidenceMaxStringValueBytes),
			}, "kind", "string"),
		},
	}
}

func evidenceLocatorSchema() schema {
	loc := objectSchema(schema{
		"pageStart": schema{
			"type":    "integer",
			"minimum": 1,
		},
		"pageEnd": schema{
			"type":    "integer",
			"minimum": 1,
		},
		"section":     sharedBoundedSingleLineTextSchema(planning.EvidenceMaxLocatorSectionBytes),
		"lineOrBox":   sharedBoundedSingleLineTextSchema(planning.EvidenceMaxLocatorLineOrBoxBytes),
		"anchorLabel": sharedBoundedSingleLineTextSchema(planning.EvidenceMaxLocatorAnchorBytes),
		"characterSpan": schema{
			"type":    "string",
			"pattern": evidenceCharacterSpanPattern,
		},
	})
	loc["minProperties"] = 1
	loc["dependentRequired"] = schema{
		"pageEnd": []string{"pageStart"},
	}
	return loc
}

func evidenceRelatedRevisionSchema() schema {
	return objectSchema(schema{
		"targetRef": auditLogTargetRefSchema(),
		"revision":  sharedCounterRevisionSchema(),
	}, "targetRef", "revision")
}

func evidenceRefPayloadSchema(stored bool) schema {
	required := []string{
		"id",
		"targetRef",
		"fieldPath",
		"value",
		"effectiveDate",
		"observedAt",
		"extractionMethod",
		"qualityState",
		"verificationStatus",
	}
	if stored {
		required = append(required, "canonicalValue", "evidenceDigest")
	}
	payload := objectSchema(schema{
		"id":                     evidenceIDSchema(),
		"targetRef":              evidenceTargetRefSchema(),
		"fieldPath":              evidenceFieldPathSchema(),
		"value":                  evidenceValueSchema(),
		"canonicalValue":         schema{"type": "string", "minLength": 1, "pattern": `\S`},
		"documentRefId":          sharedProvenanceIDSchema(),
		"documentSha256":         sharedSHA256HexSchema(),
		"dataSourceId":           sourcesIDSchema(),
		"dataSourceDomain":       sourcesDomainSchema(),
		"sourceRecordId":         sharedBoundedSingleLineTextSchema(planning.EvidenceMaxSourceRecordIDBytes),
		"locator":                evidenceLocatorSchema(),
		"effectiveDate":          sharedCivilDateSchema(),
		"observedAt":             sharedUTCInstantSchema(),
		"extractionMethod":       evidenceExtractionMethodSchema(),
		"qualityState":           evidenceQualityStateSchema(),
		"verificationStatus":     evidenceVerificationStatusSchema(),
		"authorityRank":          sourcesAuthorityRankSchema(),
		"modelConfidenceBps":     evidenceModelConfidenceBpsSchema(),
		"extractionAgent":        sharedBoundedSingleLineTextSchema(planning.EvidenceMaxExtractionAgentBytes),
		"intakeId":               evidenceIDSchema(),
		"verifiedAt":             sharedUTCInstantSchema(),
		"verifiedByEntityId":     sharedProvenanceIDSchema(),
		"verificationNote":       sharedNonBlankTextSchema(planning.EvidenceMaxNoteBytes),
		"supersededByEvidenceId": evidenceIDSchema(),
		"relatedRevisions": schema{
			"type":     "array",
			"maxItems": planning.EvidenceMaxRelatedRevisions,
			"items":    evidenceRelatedRevisionSchema(),
		},
		"evidenceDigest": sharedSHA256HexSchema(),
		"notes":          sharedNonBlankTextSchema(planning.EvidenceMaxNoteBytes),
	}, required...)

	payload["dependentRequired"] = schema{
		"documentSha256":     []string{"documentRefId"},
		"dataSourceId":       []string{"dataSourceDomain"},
		"dataSourceDomain":   []string{"dataSourceId"},
		"sourceRecordId":     []string{"dataSourceId"},
		"verifiedAt":         []string{"verifiedByEntityId"},
		"verifiedByEntityId": []string{"verifiedAt"},
	}

	payload["allOf"] = []schema{
		{
			"if": schema{
				"properties": schema{
					"verificationStatus": schema{"const": string(planning.EvidenceVerificationSuperseded)},
				},
			},
			"then": schema{
				"required": []string{"supersededByEvidenceId"},
			},
			"else": schema{
				"properties": schema{
					"supersededByEvidenceId": false,
				},
			},
		},
		{
			"if": schema{
				"properties": schema{
					"verificationStatus": schema{"const": string(planning.EvidenceVerificationUnverified)},
				},
			},
			"then": schema{
				"properties": schema{
					"verifiedAt":         false,
					"verifiedByEntityId": false,
				},
			},
		},
		{
			"if": schema{
				"properties": schema{
					"verificationStatus": schema{"const": string(planning.EvidenceVerificationRejected)},
				},
			},
			"then": schema{
				"required": []string{"verifiedAt", "verifiedByEntityId"},
			},
		},
	}

	return payload
}

func evidenceFieldObservationSchema() schema {
	return objectSchema(schema{
		"evidenceId":          sharedBoundedSingleLineTextSchema(planning.EvidenceMaxSourceRecordIDBytes),
		"revision":            sharedCounterRevisionSchema(),
		"canonicalValue":      schema{"type": "string", "minLength": 1, "pattern": `\S`},
		"value":               evidenceValueSchema(),
		"effectiveDate":       sharedCivilDateSchema(),
		"observedAt":          sharedUTCInstantSchema(),
		"extractionMethod":    evidenceExtractionMethodSchema(),
		"qualityState":        evidenceQualityStateSchema(),
		"verificationStatus":  evidenceVerificationStatusSchema(),
		"documentRefId":       sharedProvenanceIDSchema(),
		"dataSourceId":        sourcesIDSchema(),
		"dataSourceDomain":    sourcesDomainSchema(),
		"sourceRecordId":      sharedBoundedSingleLineTextSchema(planning.EvidenceMaxSourceRecordIDBytes),
		"authorityRank":       sourcesAuthorityRankSchema(),
		"modelConfidenceBps":  evidenceModelConfidenceBpsSchema(),
		"precedenceTier":      schema{"type": "integer", "minimum": 1, "maximum": 5},
		"documentDigestDrift": schema{"type": "boolean"},
		"projectedFromSource": schema{"type": "boolean"},
	}, "evidenceId", "canonicalValue", "effectiveDate", "observedAt", "extractionMethod", "qualityState", "verificationStatus", "precedenceTier")
}

func evidenceFieldAssessmentSchema() schema {
	return objectSchema(schema{
		"targetRef":                   evidenceTargetRefSchema(),
		"fieldPath":                   evidenceFieldPathSchema(),
		"effectiveDate":               sharedCivilDateSchema(),
		"effectiveState":              evidenceEffectiveStateSchema(),
		"conflictStatus":              evidenceConflictStatusSchema(),
		"conflictCode":                evidenceConflictCodeSchema(),
		"conflictCount":               sharedNonNegativeIntSchema(),
		"documentDigestDrift":         schema{"type": "boolean"},
		"driftEvidenceIds":            schema{"type": "array", "items": evidenceIDSchema()},
		"corroboratingEvidenceIds":    schema{"type": "array", "items": sharedBoundedSingleLineTextSchema(planning.EvidenceMaxSourceRecordIDBytes)},
		"incumbentVerifiedEvidenceId": sharedBoundedSingleLineTextSchema(planning.EvidenceMaxSourceRecordIDBytes),
		"recommendedWinnerEvidenceId": sharedBoundedSingleLineTextSchema(planning.EvidenceMaxSourceRecordIDBytes),
		"requiresHumanApproval":       schema{"type": "boolean"},
		"humanApprovalReasons": schema{
			"type": "array",
			"items": schema{
				"type":      "string",
				"minLength": 1,
				"pattern":   `\S`,
			},
		},
		"disagreementDeltaUsd": nonNegativeUSDSchema(),
		"disagreementDeltaBps": sharedNonNegativeIntSchema(),
		"observations": schema{
			"type":  "array",
			"items": evidenceFieldObservationSchema(),
		},
	}, "targetRef", "fieldPath", "effectiveState", "conflictStatus", "conflictCount", "requiresHumanApproval", "observations")
}

func evidenceConflictsSummarySchema() schema {
	return objectSchema(schema{
		"totalFields":                sharedNonNegativeIntSchema(),
		"conflictingFields":          sharedNonNegativeIntSchema(),
		"authorityResolvableFields":  sharedNonNegativeIntSchema(),
		"humanApprovalRequiredCount": sharedNonNegativeIntSchema(),
		"corroboratedFields":         sharedNonNegativeIntSchema(),
		"documentDigestDriftFields":  sharedNonNegativeIntSchema(),
	}, "totalFields", "conflictingFields", "authorityResolvableFields", "humanApprovalRequiredCount", "corroboratedFields", "documentDigestDriftFields")
}

func evidenceStagedProposalResultSchema() schema {
	return objectSchema(schema{
		"proposal":    versionedEnvelopeObjectSchema(governanceChangeProposalPayloadSchema(planning.ChangeProposalStatusPending), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive))),
		"diffPreview": governanceDiffPreviewSchema(true),
	}, "proposal", "diffPreview")
}

func evidenceIngestNormalizedBatchResultSchema() schema {
	return objectSchema(schema{
		"sourceId":          sourcesIDSchema(),
		"dryRun":            schema{"type": "boolean"},
		"ready":             schema{"type": "boolean"},
		"applied":           schema{"type": "boolean"},
		"totalItems":        sharedNonNegativeIntSchema(),
		"appliedCount":      sharedNonNegativeIntSchema(),
		"pendingCount":      sharedNonNegativeIntSchema(),
		"promotedCount":     sharedNonNegativeIntSchema(),
		"expiredCount":      sharedNonNegativeIntSchema(),
		"duplicateCount":    sharedNonNegativeIntSchema(),
		"corroboratedCount": sharedNonNegativeIntSchema(),
		"ignoredStaleCount": sharedNonNegativeIntSchema(),
		"conflictCount":     sharedNonNegativeIntSchema(),
		"items": schema{
			"type":  "array",
			"items": sourcesIngestItemOutcomeSchema(),
		},
		"conflicts": schema{
			"type":  "array",
			"items": sourcesIngestItemConflictSchema(),
		},
		"coverage": versionedEnvelopeObjectSchema(sourcesSyncCoveragePayloadSchema(), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive))),
	}, "sourceId", "dryRun", "ready", "applied", "totalItems", "appliedCount", "pendingCount", "promotedCount", "expiredCount", "duplicateCount", "corroboratedCount", "ignoredStaleCount", "conflictCount", "items", "conflicts")
}

func evidenceExtractedFieldFactSchema() schema {
	return objectSchema(schema{
		"targetRef":          evidenceTargetRefSchema(),
		"fieldPath":          evidenceFieldPathSchema(),
		"value":              evidenceValueSchema(),
		"effectiveDate":      sharedCivilDateSchema(),
		"locator":            evidenceLocatorSchema(),
		"modelConfidenceBps": evidenceModelConfidenceBpsSchema(),
		"notes":              sharedNonBlankTextSchema(planning.EvidenceMaxNoteBytes),
	}, "targetRef", "fieldPath", "value", "effectiveDate", "locator")
}

func evidenceExtractionStagedProposalSchema() schema {
	return objectSchema(schema{
		"id":          sharedCanonicalIDSchema(),
		"title":       sharedNonBlankTextSchema(planning.ChangeProposalMaxTitleBytes),
		"summary":     sharedNonBlankTextSchema(planning.ChangeProposalMaxSummaryBytes),
		"proposedBy":  sharedNonBlankTextSchema(planning.ChangeProposalMaxProposedByBytes),
		"effectiveAt": sharedCivilDateSchema(),
		"operations": schema{
			"type":     "array",
			"minItems": 1,
			"maxItems": planning.ChangeProposalMaxOperations,
			"items":    governanceChangeProposalOperationSchema(),
		},
		"actorEntityId": sharedProvenanceIDSchema(),
	}, "id", "title", "proposedBy", "effectiveAt", "operations")
}

func evidenceExtractionIntakePayloadSchema() schema {
	return objectSchema(schema{
		"id":               evidenceIDSchema(),
		"documentRefId":    sharedProvenanceIDSchema(),
		"documentSha256":   sharedSHA256HexSchema(),
		"documentProfile":  evidenceDocumentProfileSchema(),
		"dataSourceId":     sourcesIDSchema(),
		"extractionMethod": evidenceIntakeExtractionMethodSchema(),
		"extractionAgent":  sharedBoundedSingleLineTextSchema(planning.EvidenceMaxExtractionAgentBytes),
		"completeness":     evidenceIntakeCompletenessSchema(),
		"contentDigest":    sharedSHA256HexSchema(),
		"extractedEvidenceIds": schema{
			"type":        "array",
			"minItems":    planning.ExtractionIntakeMinFacts,
			"maxItems":    planning.ExtractionIntakeMaxFacts,
			"uniqueItems": true,
			"items":       evidenceIDSchema(),
		},
		"unextractedFields": schema{
			"type":        "array",
			"maxItems":    planning.ExtractionIntakeMaxUnextracted,
			"uniqueItems": true,
			"items":       evidenceFieldPathSchema(),
		},
		"stagedProposalId": sharedCanonicalIDSchema(),
		"conflictCount":    sharedNonNegativeIntSchema(),
		"warnings": schema{
			"type":     "array",
			"maxItems": planning.ExtractionIntakeMaxWarnings,
			"items":    sharedBoundedSingleLineTextSchema(planning.ExtractionIntakeMaxWarningBytes),
		},
		"observedAt": sharedUTCInstantSchema(),
		"notes":      sharedNonBlankTextSchema(planning.EvidenceMaxNoteBytes),
	}, "id", "documentRefId", "documentSha256", "documentProfile", "extractionMethod", "extractionAgent", "completeness", "contentDigest", "extractedEvidenceIds", "conflictCount", "observedAt")
}

func evidenceMissingSummarySchema() schema {
	return objectSchema(schema{
		"totalItems":                 sharedNonNegativeIntSchema(),
		"missingCount":               sharedNonNegativeIntSchema(),
		"unverifiedCount":            sharedNonNegativeIntSchema(),
		"conflictingCount":           sharedNonNegativeIntSchema(),
		"staleCount":                 sharedNonNegativeIntSchema(),
		"humanApprovalRequiredCount": sharedNonNegativeIntSchema(),
	}, "totalItems", "missingCount", "unverifiedCount", "conflictingCount", "staleCount", "humanApprovalRequiredCount")
}

func evidenceMissingItemSchema() schema {
	return objectSchema(schema{
		"code":            evidenceMissingCodeSchema(),
		"priority":        evidenceMissingPrioritySchema(),
		"scope":           evidenceScopeSchema(),
		"targetRef":       evidenceTargetRefSchema(),
		"fieldPath":       evidenceFieldPathSchema(),
		"currentState":    evidenceEffectiveStateSchema(),
		"factDescription": sharedBoundedSingleLineTextSchema(planning.EvidenceMaxNoteBytes),
		"whyRequired":     sharedBoundedSingleLineTextSchema(planning.EvidenceMaxNoteBytes),
		"affectedCalculations": schema{
			"type":     "array",
			"minItems": 1,
			"items": schema{
				"type":      "string",
				"minLength": 1,
				"pattern":   `\S`,
			},
		},
		"candidateProfiles": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       evidenceDocumentProfileSchema(),
		},
		"candidateDocumentRefIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedProvenanceIDSchema(),
		},
		"candidateDataSourceIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sourcesIDSchema(),
		},
		"existingEvidenceIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       evidenceIDSchema(),
		},
		"requiresVerification":  schema{"type": "boolean"},
		"requiresHumanApproval": schema{"type": "boolean"},
		"suggestedAction":       sharedBoundedSingleLineTextSchema(planning.EvidenceMaxNoteBytes),
	}, "code", "priority", "scope", "targetRef", "fieldPath", "currentState", "factDescription", "whyRequired", "affectedCalculations", "requiresVerification", "requiresHumanApproval", "suggestedAction")
}

func evidenceContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "save-evidence-ref", "get-evidence-ref", "verify-evidence-ref":
			refineVersionedEnvelopeSchema(root, evidenceRefPayloadSchema(true), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "archive-evidence-ref":
			refineVersionedEnvelopeSchema(root, evidenceRefPayloadSchema(true), civilDateEnvelopeOptions(string(planning.EnvelopeStatusTombstoned)))
		case "list-evidence-refs":
			refineVersionedEnvelopeSchema(root["items"].(schema), evidenceRefPayloadSchema(true), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "assess-evidence-conflicts":
			fields := root["properties"].(schema)
			fields["asOf"] = sharedCivilDateSchema()
			fields["summary"] = evidenceConflictsSummarySchema()
			fields["fields"] = schema{
				"type":  "array",
				"items": evidenceFieldAssessmentSchema(),
			}
		case "resolve-evidence-conflict":
			fields := root["properties"].(schema)
			fields["targetRef"] = evidenceTargetRefSchema()
			fields["fieldPath"] = evidenceFieldPathSchema()
			fields["effectiveDate"] = sharedCivilDateSchema()
			fields["resolutionPolicy"] = evidenceResolutionPolicySchema()
			fields["winningEvidence"] = versionedEnvelopeObjectSchema(evidenceRefPayloadSchema(true), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
			fields["updatedLosers"] = schema{
				"type":  "array",
				"items": versionedEnvelopeObjectSchema(evidenceRefPayloadSchema(true), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive))),
			}
			fields["stagedProposal"] = evidenceStagedProposalResultSchema()
			fields["remainingAssessment"] = evidenceFieldAssessmentSchema()
		case "intake-document-extraction":
			fields := root["properties"].(schema)
			fields["status"] = evidenceIntakeStatusSchema()
			fields["dryRun"] = schema{"type": "boolean"}
			fields["intake"] = versionedEnvelopeObjectSchema(evidenceExtractionIntakePayloadSchema(), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
			fields["createdEvidenceRefs"] = schema{
				"type":  "array",
				"items": versionedEnvelopeObjectSchema(evidenceRefPayloadSchema(true), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive))),
			}
			fields["reusedEvidenceIds"] = schema{
				"type":  "array",
				"items": evidenceIDSchema(),
			}
			fields["createdEvidenceCount"] = sharedNonNegativeIntSchema()
			fields["duplicateFactCount"] = sharedNonNegativeIntSchema()
			fields["conflictDetected"] = schema{"type": "boolean"}
			fields["conflictCount"] = sharedNonNegativeIntSchema()
			fields["conflicts"] = schema{
				"type":  "array",
				"items": evidenceFieldAssessmentSchema(),
			}
			fields["stagedProposal"] = evidenceStagedProposalResultSchema()
			fields["normalizedPreview"] = evidenceIngestNormalizedBatchResultSchema()
			fields["warnings"] = schema{
				"type":     "array",
				"maxItems": planning.ExtractionIntakeMaxWarnings,
				"items":    sharedBoundedSingleLineTextSchema(planning.ExtractionIntakeMaxWarningBytes),
			}
		case "get-extraction-intake":
			refineVersionedEnvelopeSchema(root, evidenceExtractionIntakePayloadSchema(), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "list-extraction-intakes":
			refineVersionedEnvelopeSchema(root["items"].(schema), evidenceExtractionIntakePayloadSchema(), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "discover-missing-evidence":
			fields := root["properties"].(schema)
			fields["asOf"] = sharedCivilDateSchema()
			fields["complete"] = schema{"type": "boolean"}
			fields["summary"] = evidenceMissingSummarySchema()
			fields["items"] = schema{
				"type":  "array",
				"items": evidenceMissingItemSchema(),
			}
		}
		return
	}

	fields, _ := root["properties"].(schema)
	switch name {
	case "save-evidence-ref":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["payload"] = evidenceRefPayloadSchema(false)
	case "get-evidence-ref":
		fields["id"] = evidenceIDSchema()
		fields["asOf"] = sharedCivilDateSchema()
	case "list-evidence-refs":
		fields["targetRef"] = evidenceTargetRefSchema()
		fields["fieldPath"] = evidenceFieldPathSchema()
		fields["documentRefId"] = sharedProvenanceIDSchema()
		fields["dataSourceId"] = sourcesIDSchema()
		fields["intakeId"] = evidenceIDSchema()
		fields["qualityState"] = evidenceQualityStateSchema()
		fields["verificationStatus"] = evidenceVerificationStatusSchema()
		fields["asOf"] = sharedCivilDateSchema()
	case "archive-evidence-ref":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["id"] = evidenceIDSchema()
	case "verify-evidence-ref":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["id"] = evidenceIDSchema()
		fields["action"] = evidenceVerifyActionSchema()
		fields["verifiedByEntityId"] = sharedProvenanceIDSchema()
		fields["verifiedAt"] = sharedUTCInstantSchema()
		fields["promoteQualityState"] = evidencePromoteQualityStateSchema()
		fields["verificationNote"] = sharedNonBlankTextSchema(planning.EvidenceMaxNoteBytes)
		root["if"] = schema{
			"properties": schema{
				"action": schema{"const": string(planning.VerifyEvidenceActionReject)},
			},
		}
		root["then"] = schema{
			"properties": schema{
				"promoteQualityState": false,
			},
		}
	case "assess-evidence-conflicts":
		fields["asOf"] = sharedCivilDateSchema()
		fields["targetRefs"] = schema{
			"type":        "array",
			"maxItems":    planning.EvidenceConflictMaxTargets,
			"uniqueItems": true,
			"items":       evidenceTargetRefSchema(),
		}
		fields["fieldPaths"] = schema{
			"type":        "array",
			"maxItems":    planning.EvidenceConflictMaxFieldPaths,
			"uniqueItems": true,
			"items":       evidenceFieldPathSchema(),
		}
		fields["includeSourceRecords"] = schema{"type": "boolean"}
		fields["onlyConflicts"] = schema{"type": "boolean"}
	case "resolve-evidence-conflict":
		fields["targetRef"] = evidenceTargetRefSchema()
		fields["fieldPath"] = evidenceFieldPathSchema()
		fields["effectiveDate"] = sharedCivilDateSchema()
		fields["winningEvidenceId"] = evidenceIDSchema()
		fields["rejectAll"] = schema{"type": "boolean"}
		fields["resolutionPolicy"] = evidenceResolutionPolicySchema()
		fields["resolvedByEntityId"] = sharedProvenanceIDSchema()
		fields["resolvedAt"] = sharedUTCInstantSchema()
		fields["effectiveAt"] = sharedCivilDateSchema()
		fields["promoteQualityState"] = evidencePromoteQualityStateSchema()
		fields["loserAction"] = evidenceLoserActionSchema()
		fields["reason"] = sharedNonBlankTextSchema(planning.EvidenceMaxNoteBytes)
		fields["expectedRevisions"] = schema{
			"type":                 "object",
			"minProperties":        1,
			"propertyNames":        schema{"pattern": sharedLowercaseCanonicalIDPattern},
			"additionalProperties": sharedCounterRevisionSchema(),
		}
		fields["stageProposal"] = governanceStageChangeProposalRequestSchema()
		fields["actorEntityId"] = sharedProvenanceIDSchema()
		fields["sourceDocId"] = sharedProvenanceIDSchema()
		fields["proposalId"] = sharedProvenanceIDSchema()
		root["allOf"] = []schema{
			{
				"if": schema{
					"required": []string{"rejectAll"},
					"properties": schema{
						"rejectAll": schema{"const": true},
					},
				},
				"then": schema{
					"properties": schema{
						"winningEvidenceId":   false,
						"promoteQualityState": false,
						"resolutionPolicy":    schema{"const": string(planning.EvidenceResolutionPolicyHumanApproval)},
						"loserAction":         schema{"const": string(planning.EvidenceLoserActionRejected)},
					},
				},
				"else": schema{
					"required": []string{"winningEvidenceId"},
				},
			},
			{
				"if": schema{
					"properties": schema{
						"resolutionPolicy": schema{"const": string(planning.EvidenceResolutionPolicyHumanApproval)},
					},
				},
				"then": schema{
					"required": []string{"resolvedByEntityId"},
				},
				"else": schema{
					"properties": schema{
						"promoteQualityState": false,
					},
				},
			},
		}
	case "intake-document-extraction":
		fields["id"] = evidenceIDSchema()
		fields["effectiveAt"] = sharedCivilDateSchema()
		fields["expectedRevision"] = sharedCounterRevisionSchema()
		fields["documentRefId"] = sharedProvenanceIDSchema()
		fields["documentProfile"] = evidenceDocumentProfileSchema()
		fields["dataSourceId"] = sourcesIDSchema()
		fields["extractionMethod"] = evidenceIntakeExtractionMethodSchema()
		fields["extractionAgent"] = sharedBoundedSingleLineTextSchema(planning.EvidenceMaxExtractionAgentBytes)
		fields["completeness"] = evidenceIntakeCompletenessSchema()
		fields["observedAt"] = sharedUTCInstantSchema()
		fields["facts"] = schema{
			"type":     "array",
			"minItems": planning.ExtractionIntakeMinFacts,
			"maxItems": planning.ExtractionIntakeMaxFacts,
			"items":    evidenceExtractedFieldFactSchema(),
		}
		fields["unextractedFields"] = schema{
			"type":        "array",
			"maxItems":    planning.ExtractionIntakeMaxUnextracted,
			"uniqueItems": true,
			"items":       evidenceFieldPathSchema(),
		}
		fields["proposedChanges"] = evidenceExtractionStagedProposalSchema()
		if previewObj, ok := fields["previewNormalizedBatch"].(schema); ok {
			refineIngestNormalizedBatchRequest(previewObj)
			if subDefs, ok := previewObj["$defs"].(schema); ok {
				defs, _ := root["$defs"].(schema)
				if defs == nil {
					defs = schema{}
				}
				for k, v := range subDefs {
					defs[k] = v
				}
				root["$defs"] = defs
				delete(previewObj, "$defs")
			}
		}
		fields["dryRun"] = schema{"type": "boolean"}
		fields["notes"] = sharedNonBlankTextSchema(planning.EvidenceMaxNoteBytes)
		fields["actorEntityId"] = sharedProvenanceIDSchema()
		fields["sourceDocId"] = sharedProvenanceIDSchema()
		fields["proposalId"] = sharedProvenanceIDSchema()
	case "get-extraction-intake":
		fields["id"] = evidenceIDSchema()
		fields["asOf"] = sharedCivilDateSchema()
	case "list-extraction-intakes":
		fields["documentRefId"] = sharedProvenanceIDSchema()
		fields["documentProfile"] = evidenceDocumentProfileSchema()
		fields["dataSourceId"] = sourcesIDSchema()
		fields["completeness"] = evidenceIntakeCompletenessSchema()
		fields["asOf"] = sharedCivilDateSchema()
	case "discover-missing-evidence":
		fields["asOf"] = sharedCivilDateSchema()
		fields["scopes"] = schema{
			"type":        "array",
			"maxItems":    6,
			"uniqueItems": true,
			"items":       evidenceScopeSchema(),
		}
		fields["targetRefs"] = schema{
			"type":        "array",
			"maxItems":    planning.EvidenceDiscoverMaxTargets,
			"uniqueItems": true,
			"items":       evidenceTargetRefSchema(),
		}
	}
}
