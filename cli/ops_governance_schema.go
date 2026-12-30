package cli

import (
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

const (
	governanceFingerprintPattern       = `^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$`
	governanceRFC6901PointerRegex      = `^(?:|/(?:[^~]|~[01])*)$`
	governanceVerificationSymbolMaxLen = 32
)

var governanceProposalTargetDomains = []string{
	"advisor-contact",
	"baseline-plan",
	"document-ref",
	"estate-instrument",
	"household-entity",
	"household-goal",
	"household-life-event",
	"household-mandate",
	"insurance-policy",
	"other-asset",
	"ownership-edge",
}

var governanceArchiveOps = []string{
	planning.ChangeProposalOpArchiveAdvisorContact,
	planning.ChangeProposalOpArchiveBaselinePlan,
	planning.ChangeProposalOpArchiveDocumentRef,
	planning.ChangeProposalOpArchiveEstateInstrument,
	planning.ChangeProposalOpArchiveHouseholdEntity,
	planning.ChangeProposalOpArchiveHouseholdGoal,
	planning.ChangeProposalOpArchiveHouseholdMandate,
	planning.ChangeProposalOpArchiveInsurancePolicy,
	planning.ChangeProposalOpArchiveLifeEvent,
	planning.ChangeProposalOpArchiveOtherAsset,
	planning.ChangeProposalOpArchiveOwnershipEdge,
}

func init() {
	for _, name := range []string{
		"archive-decision-record",
		"archive-exception-state",
		"commit-change-proposal",
		"get-change-proposal",
		"get-decision-record",
		"get-exception-state",
		"list-change-proposals",
		"list-decision-records",
		"list-exception-states",
		"preview-change-proposal",
		"reject-change-proposal",
		"save-decision-record",
		"save-exception-state",
		"stage-change-proposal",
		"verify-decision-execution",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			governanceContractSchema(root, opName, request)
		})
	}
}

func governanceFingerprintSchema() schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": planning.ExceptionStateMaxFingerprintBytes,
		"pattern":   governanceFingerprintPattern,
	}
}

func governanceSelectorIDSchema() schema {
	return sharedBoundedSingleLineTextSchema(planning.DecisionVerificationMaxSelectorBytes)
}

func governanceRFC6901PointerSchema() schema {
	return schema{
		"type":    "string",
		"pattern": governanceRFC6901PointerRegex,
	}
}

func governanceChangeProposalStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.ChangeProposalStatusPending),
			string(planning.ChangeProposalStatusCommitted),
			string(planning.ChangeProposalStatusRejected),
		},
	}
}

func governanceChangeProposalOpSchema() schema {
	return schema{
		"type": "string",
		"enum": planning.ChangeProposalSupportedOps(),
	}
}

func governanceChangeProposalTargetRefSchema() schema {
	return objectSchema(schema{
		"domain": schema{
			"type": "string",
			"enum": governanceProposalTargetDomains,
		},
		"keyParts": schema{
			"type":     "array",
			"minItems": 1,
			"maxItems": 1,
			"items": schema{
				"type":      "string",
				"minLength": 1,
				"maxLength": planning.MaxDocumentURIBytes,
				"pattern":   sharedTrimmedSingleLinePattern,
			},
		},
	}, "domain", "keyParts")
}

func governanceChangeProposalOperationSchema() schema {
	op := objectSchema(schema{
		"op":               governanceChangeProposalOpSchema(),
		"targetRef":        governanceChangeProposalTargetRefSchema(),
		"expectedRevision": sharedCounterRevisionSchema(),
		"effectiveAt":      sharedCivilDateSchema(),
		"payload":          schema{"type": "object"},
	}, "op", "targetRef")
	op["if"] = schema{
		"properties": schema{
			"op": schema{"enum": governanceArchiveOps},
		},
	}
	op["then"] = schema{
		"required": []string{"expectedRevision"},
		"properties": schema{
			"payload": false,
		},
	}
	op["else"] = schema{
		"required": []string{"payload"},
	}
	return op
}

func governanceCommittedProposalRevisionSchema() schema {
	return objectSchema(schema{
		"index": schema{
			"type":    "integer",
			"minimum": 0,
			"maximum": planning.ChangeProposalMaxOperations - 1,
		},
		"op":          governanceChangeProposalOpSchema(),
		"targetRef":   governanceChangeProposalTargetRefSchema(),
		"revision":    sharedCounterRevisionSchema(),
		"status":      schema{"type": "string", "enum": []string{string(planning.EnvelopeStatusActive), string(planning.EnvelopeStatusTombstoned)}},
		"effectiveAt": sharedCivilDateSchema(),
		"recordedAt":  sharedUTCInstantSchema(),
	}, "index", "op", "targetRef", "revision", "status", "effectiveAt", "recordedAt")
}

func governanceChangeProposalPayloadSchema(fixedStatus planning.ChangeProposalStatus) schema {
	statusSchema := governanceChangeProposalStatusSchema()
	if fixedStatus != "" {
		statusSchema = schema{"type": "string", "const": string(fixedStatus)}
	}
	payload := objectSchema(schema{
		"id":                  sharedCanonicalIDSchema(),
		"status":              statusSchema,
		"title":               sharedNonBlankTextSchema(planning.ChangeProposalMaxTitleBytes),
		"summary":             sharedNonBlankTextSchema(planning.ChangeProposalMaxSummaryBytes),
		"sourceDocumentRefId": sharedProvenanceIDSchema(),
		"proposedBy":          sharedNonBlankTextSchema(planning.ChangeProposalMaxProposedByBytes),
		"proposedAt":          sharedUTCInstantSchema(),
		"effectiveAt":         sharedCivilDateSchema(),
		"operations": schema{
			"type":     "array",
			"minItems": 1,
			"maxItems": planning.ChangeProposalMaxOperations,
			"items":    governanceChangeProposalOperationSchema(),
		},
		"approvedBy": schema{
			"type":        "array",
			"minItems":    1,
			"maxItems":    planning.ChangeProposalMaxApprovedBy,
			"uniqueItems": true,
			"items":       sharedProvenanceIDSchema(),
		},
		"standingAuthId":       sharedCanonicalIDSchema(),
		"standingAuthRevision": sharedCounterRevisionSchema(),
		"committedAt":          sharedUTCInstantSchema(),
		"committedRevisions": schema{
			"type":     "array",
			"minItems": 1,
			"maxItems": planning.ChangeProposalMaxOperations,
			"items":    governanceCommittedProposalRevisionSchema(),
		},
		"rejectedBy":      sharedNonBlankTextSchema(planning.ChangeProposalMaxRejectedByBytes),
		"rejectedAt":      sharedUTCInstantSchema(),
		"rejectionReason": sharedNonBlankTextSchema(planning.ChangeProposalMaxRejectionReasonBytes),
	}, "id", "status", "title", "proposedBy", "proposedAt", "effectiveAt", "operations")

	payload["if"] = schema{
		"properties": schema{
			"status": schema{"const": string(planning.ChangeProposalStatusPending)},
		},
	}
	payload["then"] = schema{
		"properties": schema{
			"approvedBy":           false,
			"standingAuthId":       false,
			"standingAuthRevision": false,
			"committedAt":          false,
			"committedRevisions":   false,
			"rejectedBy":           false,
			"rejectedAt":           false,
			"rejectionReason":      false,
		},
	}
	payload["else"] = schema{
		"if": schema{
			"properties": schema{
				"status": schema{"const": string(planning.ChangeProposalStatusCommitted)},
			},
		},
		"then": schema{
			"required": []string{"committedAt", "committedRevisions"},
			"properties": schema{
				"rejectedBy":      false,
				"rejectedAt":      false,
				"rejectionReason": false,
			},
			"if": schema{
				"required": []string{"standingAuthId"},
			},
			"then": schema{
				"required": []string{"standingAuthId", "standingAuthRevision"},
				"properties": schema{
					"approvedBy": false,
				},
			},
			"else": schema{
				"required": []string{"approvedBy"},
				"properties": schema{
					"standingAuthId":       false,
					"standingAuthRevision": false,
				},
			},
		},
		"else": schema{
			"required": []string{"rejectedBy", "rejectedAt"},
			"properties": schema{
				"approvedBy":           false,
				"standingAuthId":       false,
				"standingAuthRevision": false,
				"committedAt":          false,
				"committedRevisions":   false,
			},
		},
	}
	return payload
}

func governanceFieldChangeSchema() schema {
	fc := objectSchema(schema{
		"pointer": governanceRFC6901PointerSchema(),
		"kind": schema{
			"type": "string",
			"enum": []string{
				string(planning.ChangeProposalFieldAdd),
				string(planning.ChangeProposalFieldReplace),
				string(planning.ChangeProposalFieldRemove),
			},
		},
		"before": schema{},
		"after":  schema{},
	}, "pointer", "kind")
	fc["if"] = schema{
		"properties": schema{
			"kind": schema{"const": string(planning.ChangeProposalFieldAdd)},
		},
	}
	fc["then"] = schema{
		"required": []string{"after"},
		"properties": schema{
			"before": false,
		},
	}
	fc["else"] = schema{
		"if": schema{
			"properties": schema{
				"kind": schema{"const": string(planning.ChangeProposalFieldRemove)},
			},
		},
		"then": schema{
			"required": []string{"before"},
			"properties": schema{
				"after": false,
			},
		},
		"else": schema{
			"required": []string{"before", "after"},
		},
	}
	return fc
}

func governanceOperationDiffSchema() schema {
	return objectSchema(schema{
		"index": schema{
			"type":    "integer",
			"minimum": 0,
			"maximum": planning.ChangeProposalMaxOperations - 1,
		},
		"op":        governanceChangeProposalOpSchema(),
		"targetRef": governanceChangeProposalTargetRefSchema(),
		"action": schema{
			"type": "string",
			"enum": []string{
				string(planning.ChangeProposalActionCreate),
				string(planning.ChangeProposalActionUpdate),
				string(planning.ChangeProposalActionArchive),
				string(planning.ChangeProposalActionNoop),
			},
		},
		"currentRevision":  sharedCounterRevisionSchema(),
		"expectedRevision": sharedCounterRevisionSchema(),
		"effectiveAt":      sharedCivilDateSchema(),
		"fieldChanges": schema{
			"type":  "array",
			"items": governanceFieldChangeSchema(),
		},
	}, "index", "op", "targetRef", "action", "effectiveAt", "fieldChanges")
}

func governanceValidationErrorSchema() schema {
	return objectSchema(schema{
		"operationIndex": schema{
			"type":    "integer",
			"minimum": 0,
			"maximum": planning.ChangeProposalMaxOperations - 1,
		},
		"pointer": governanceRFC6901PointerSchema(),
		"code":    sharedProvenanceIDSchema(),
		"message": sharedNonBlankTextSchema(planning.ChangeProposalMaxSummaryBytes),
	}, "code", "message")
}

func governanceDiffPreviewSchema(requireValid bool) schema {
	validSchema := schema{"type": "boolean"}
	if requireValid {
		validSchema = schema{"type": "boolean", "const": true}
	}
	preview := objectSchema(schema{
		"proposalId": sharedCanonicalIDSchema(),
		"valid":      validSchema,
		"operationCount": schema{
			"type":    "integer",
			"minimum": 1,
			"maximum": planning.ChangeProposalMaxOperations,
		},
		"operations": schema{
			"type":     "array",
			"maxItems": planning.ChangeProposalMaxOperations,
			"items":    governanceOperationDiffSchema(),
		},
		"validationErrors": schema{
			"type":  "array",
			"items": governanceValidationErrorSchema(),
		},
	}, "valid", "operationCount", "operations", "validationErrors")

	preview["if"] = schema{
		"properties": schema{
			"valid": schema{"const": true},
		},
	}
	preview["then"] = schema{
		"properties": schema{
			"operations":       schema{"minItems": 1},
			"validationErrors": schema{"maxItems": 0},
		},
	}
	preview["else"] = schema{
		"properties": schema{
			"validationErrors": schema{"minItems": 1},
		},
	}
	return preview
}

func governanceStageChangeProposalRequestSchema() schema {
	return objectSchema(schema{
		"id":                  sharedCanonicalIDSchema(),
		"title":               sharedNonBlankTextSchema(planning.ChangeProposalMaxTitleBytes),
		"summary":             sharedNonBlankTextSchema(planning.ChangeProposalMaxSummaryBytes),
		"sourceDocumentRefId": sharedProvenanceIDSchema(),
		"proposedBy":          sharedNonBlankTextSchema(planning.ChangeProposalMaxProposedByBytes),
		"effectiveAt":         sharedCivilDateSchema(),
		"operations": schema{
			"type":     "array",
			"minItems": 1,
			"maxItems": planning.ChangeProposalMaxOperations,
			"items":    governanceChangeProposalOperationSchema(),
		},
		"actorEntityId": sharedProvenanceIDSchema(),
	}, "id", "title", "proposedBy", "effectiveAt", "operations")
}

func governanceDecisionStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.DecisionStatusProposed),
			string(planning.DecisionStatusApproved),
			string(planning.DecisionStatusDeferred),
			string(planning.DecisionStatusRejected),
			string(planning.DecisionStatusExecuted),
			string(planning.DecisionStatusVerified),
		},
	}
}

func governanceDecisionCategorySchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.DecisionCategoryCashReserve),
			string(planning.DecisionCategoryInvesting),
			string(planning.DecisionCategoryRebalancing),
			string(planning.DecisionCategoryTax),
			string(planning.DecisionCategoryRetirement),
			string(planning.DecisionCategoryDebt),
			string(planning.DecisionCategoryRealEstate),
			string(planning.DecisionCategoryInsurance),
			string(planning.DecisionCategoryEstate),
			string(planning.DecisionCategoryEducation),
			string(planning.DecisionCategoryHealthcare),
			string(planning.DecisionCategoryBudget),
			string(planning.DecisionCategoryOther),
		},
	}
}

func governanceDecisionAlternativeSchema() schema {
	return objectSchema(schema{
		"title":          sharedNonBlankTextSchema(planning.DecisionRecordMaxTitleBytes),
		"summary":        sharedNonBlankTextSchema(planning.DecisionRecordMaxSummaryBytes),
		"rejectedReason": sharedNonBlankTextSchema(planning.DecisionRecordMaxSummaryBytes),
	}, "title", "summary")
}

func governanceVerificationRuleKindSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.DecisionVerificationRuleBankPosting),
			string(planning.DecisionVerificationRuleBrokerageFlow),
			string(planning.DecisionVerificationRuleBrokerageTrade),
			string(planning.DecisionVerificationRulePaycheckActuals),
		},
	}
}

func governanceVerificationMatchModeSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.DecisionVerificationMatchSingle),
			string(planning.DecisionVerificationMatchAggregate),
		},
	}
}

func governancePaycheckMetricSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.DecisionVerificationMetricFederalWithholdingPerPaycheck,
			planning.DecisionVerificationMetricK401EmployeePerPaycheck,
			planning.DecisionVerificationMetricHSAEmployeePerPaycheck,
			planning.DecisionVerificationMetricYTDFederalWithholding,
			planning.DecisionVerificationMetricYTDK401Employee,
			planning.DecisionVerificationMetricYTDHSAEmployee,
		},
	}
}

func governanceDecisionVerificationRuleSchema() schema {
	rule := objectSchema(schema{
		"kind":           governanceVerificationRuleKindSchema(),
		"windowStart":    sharedCivilDateSchema(),
		"windowEnd":      sharedCivilDateSchema(),
		"expectedAmount": nonNegativeUSDSchema(),
		"tolerance":      nonNegativeUSDSchema(),
		"matchMode":      governanceVerificationMatchModeSchema(),
		"allowExceed":    schema{"type": "boolean"},
		"direction": schema{
			"type": "string",
			"enum": []string{
				planning.DecisionVerificationDirectionOutflow,
				planning.DecisionVerificationDirectionInflow,
				planning.DecisionVerificationDirectionAny,
			},
		},
		"destination":   governanceSelectorIDSchema(),
		"payeeContains": sharedNonBlankTextSchema(planning.DecisionVerificationMaxSelectorBytes),
		"category":      governanceSelectorIDSchema(),
		"fromAccount":   governanceSelectorIDSchema(),
		"toAccount":     governanceSelectorIDSchema(),
		"accountId":     governanceSelectorIDSchema(),
		"side": schema{
			"type": "string",
			"enum": []string{
				planning.DecisionVerificationTradeSideBuy,
				planning.DecisionVerificationTradeSideSell,
			},
		},
		"symbol": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": governanceVerificationSymbolMaxLen,
			"pattern":   `\S`,
		},
		"earnerId": governanceSelectorIDSchema(),
		"metric":   governancePaycheckMetricSchema(),
	}, "kind", "windowStart", "windowEnd", "expectedAmount")

	rule["if"] = schema{
		"properties": schema{
			"kind": schema{"const": string(planning.DecisionVerificationRuleBankPosting)},
		},
	}
	rule["then"] = schema{
		"required": []string{"direction"},
		"properties": schema{
			"expectedAmount": positiveUSDSchema(),
			"fromAccount":    false,
			"toAccount":      false,
			"accountId":      false,
			"side":           false,
			"symbol":         false,
			"earnerId":       false,
			"metric":         false,
		},
	}
	rule["else"] = schema{
		"if": schema{
			"properties": schema{
				"kind": schema{"const": string(planning.DecisionVerificationRuleBrokerageFlow)},
			},
		},
		"then": schema{
			"anyOf": []schema{
				{"required": []string{"fromAccount"}},
				{"required": []string{"toAccount"}},
			},
			"properties": schema{
				"expectedAmount": positiveUSDSchema(),
				"direction":      false,
				"destination":    false,
				"payeeContains":  false,
				"category":       false,
				"accountId":      false,
				"side":           false,
				"symbol":         false,
				"earnerId":       false,
				"metric":         false,
			},
		},
		"else": schema{
			"if": schema{
				"properties": schema{
					"kind": schema{"const": string(planning.DecisionVerificationRuleBrokerageTrade)},
				},
			},
			"then": schema{
				"required": []string{"accountId", "side", "symbol"},
				"properties": schema{
					"expectedAmount": positiveUSDSchema(),
					"direction":      false,
					"destination":    false,
					"payeeContains":  false,
					"category":       false,
					"fromAccount":    false,
					"toAccount":      false,
					"earnerId":       false,
					"metric":         false,
				},
			},
			"else": schema{
				"required": []string{"earnerId", "metric"},
				"properties": schema{
					"matchMode":     schema{"const": string(planning.DecisionVerificationMatchSingle)},
					"direction":     false,
					"destination":   false,
					"payeeContains": false,
					"category":      false,
					"fromAccount":   false,
					"toAccount":     false,
					"accountId":     false,
					"side":          false,
					"symbol":        false,
				},
			},
		},
	}
	return rule
}

func governanceDecisionRecordPayloadSchema() schema {
	rec := objectSchema(schema{
		"id":             sharedCanonicalIDSchema(),
		"title":          sharedNonBlankTextSchema(planning.DecisionRecordMaxTitleBytes),
		"status":         governanceDecisionStatusSchema(),
		"category":       governanceDecisionCategorySchema(),
		"snapshotDigest": sharedSHA256HexSchema(),
		"receiptId": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.DecisionRecordMaxReceiptIDBytes,
			"pattern":   sharedTrimmedSingleLinePattern,
		},
		"summary":   sharedNonBlankTextSchema(planning.DecisionRecordMaxSummaryBytes),
		"rationale": sharedNonBlankTextSchema(planning.DecisionRecordMaxRationaleBytes),
		"alternatives": schema{
			"type":     "array",
			"maxItems": planning.DecisionRecordMaxAlternatives,
			"items":    governanceDecisionAlternativeSchema(),
		},
		"approvedBy": schema{
			"type":        "array",
			"maxItems":    planning.DecisionRecordMaxApprovedBy,
			"uniqueItems": true,
			"items":       sharedProvenanceIDSchema(),
		},
		"decidedAt":        sharedCivilDateSchema(),
		"verificationRule": governanceDecisionVerificationRuleSchema(),
		"verifiedAt":       sharedCivilDateSchema(),
	}, "id", "title", "status", "category", "snapshotDigest", "summary", "rationale", "alternatives", "approvedBy")

	rec["if"] = schema{
		"properties": schema{
			"status": schema{"const": string(planning.DecisionStatusVerified)},
		},
	}
	rec["then"] = schema{
		"required": []string{"decidedAt", "verifiedAt"},
		"properties": schema{
			"approvedBy": schema{"minItems": 1},
		},
	}
	rec["else"] = schema{
		"if": schema{
			"properties": schema{
				"status": schema{
					"enum": []string{
						string(planning.DecisionStatusApproved),
						string(planning.DecisionStatusExecuted),
					},
				},
			},
		},
		"then": schema{
			"required": []string{"decidedAt"},
			"properties": schema{
				"approvedBy": schema{"minItems": 1},
				"verifiedAt": false,
			},
		},
		"else": schema{
			"if": schema{
				"properties": schema{
					"status": schema{
						"enum": []string{
							string(planning.DecisionStatusDeferred),
							string(planning.DecisionStatusRejected),
						},
					},
				},
			},
			"then": schema{
				"required": []string{"decidedAt"},
				"properties": schema{
					"verifiedAt": false,
				},
			},
			"else": schema{
				"properties": schema{
					"verifiedAt": false,
				},
			},
		},
	}
	return rec
}

func governancePaycheckObservationSchema() schema {
	return objectSchema(schema{
		"earnerId":     governanceSelectorIDSchema(),
		"observedDate": sharedCivilDateSchema(),
		"metric":       governancePaycheckMetricSchema(),
		"amount":       nonNegativeUSDSchema(),
	}, "earnerId", "observedDate", "metric", "amount")
}

func governanceVerificationStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.DecisionVerificationVerified),
			string(planning.DecisionVerificationPartial),
			string(planning.DecisionVerificationVarianceExceeded),
			string(planning.DecisionVerificationPending),
			string(planning.DecisionVerificationOverdue),
			string(planning.DecisionVerificationInsufficientInput),
			string(planning.DecisionVerificationNotApplicable),
		},
	}
}

func governanceVerificationEvidenceSchema() schema {
	return objectSchema(schema{
		"recordId":    sharedProvenanceIDSchema(),
		"date":        sharedCivilDateSchema(),
		"amount":      nonNegativeUSDSchema(),
		"description": sharedNonBlankTextSchema(planning.DecisionVerificationMaxEvidenceDescriptionBytes),
	}, "recordId", "date", "amount")
}

func governanceVerificationItemSchema() schema {
	return objectSchema(schema{
		"decisionId":     sharedCanonicalIDSchema(),
		"title":          sharedNonBlankTextSchema(planning.DecisionRecordMaxTitleBytes),
		"decisionStatus": governanceDecisionStatusSchema(),
		"status":         governanceVerificationStatusSchema(),
		"ruleKind":       governanceVerificationRuleKindSchema(),
		"matchMode":      governanceVerificationMatchModeSchema(),
		"windowStart":    sharedCivilDateSchema(),
		"windowEnd":      sharedCivilDateSchema(),
		"expectedAmount": riskBalanceSchema(nonNegativeUSDSchema()),
		"observedAmount": riskBalanceSchema(nonNegativeUSDSchema()),
		"variance":       riskBalanceSchema(planwire.USDSchema()),
		"evidence": schema{
			"type":  "array",
			"items": governanceVerificationEvidenceSchema(),
		},
		"diagnosticCode": sharedProvenanceIDSchema(),
		"message":        sharedNonBlankTextSchema(planning.DecisionRecordMaxSummaryBytes),
	}, "decisionId", "title", "decisionStatus", "status", "expectedAmount", "observedAmount", "variance", "evidence", "message")
}

func governanceVerificationSummarySchema() schema {
	nonNegInt := schema{"type": "integer", "minimum": 0}
	return objectSchema(schema{
		"total":             nonNegInt,
		"verified":          nonNegInt,
		"partial":           nonNegInt,
		"varianceExceeded":  nonNegInt,
		"pending":           nonNegInt,
		"overdue":           nonNegInt,
		"insufficientInput": nonNegInt,
		"notApplicable":     nonNegInt,
	}, "total", "verified", "partial", "varianceExceeded", "pending", "overdue", "insufficientInput", "notApplicable")
}

func governanceExceptionStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.ExceptionStatusOpen),
			string(planning.ExceptionStatusAcknowledged),
			string(planning.ExceptionStatusSnoozed),
			string(planning.ExceptionStatusResolved),
		},
	}
}

func governanceFinancialExceptionDetailSchema() schema {
	detail := objectSchema(schema{
		"category": reconciliationFinancialExceptionCategorySchema(),
		"domain": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": 64,
			"pattern":   sourcesIDPattern,
		},
		"severity":        reconciliationFinancialExceptionSeveritySchema(),
		"closeBlocking":   schema{"type": "boolean"},
		"financialImpact": planwire.USDSchema(),
		"period":          sourcesDateRangeSchema(),
		"affectedTargets": schema{
			"type":     "array",
			"maxItems": planning.FinancialExceptionMaxAffectedTargets,
			"items":    sourcesTargetRefSchema(""),
		},
		"evidenceSummary": sharedNonBlankTextSchema(planning.FinancialExceptionMaxEvidenceSummaryBytes),
		"sourceRule": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.FinancialExceptionMaxSourceRuleBytes,
			"pattern":   sharedTrimmedSingleLinePattern,
		},
		"autoResolved":   schema{"type": "boolean"},
		"resolvedReason": sharedNonBlankTextSchema(planning.FinancialExceptionMaxResolvedReasonBytes),
	}, "category", "domain", "severity", "closeBlocking", "period", "affectedTargets", "evidenceSummary", "sourceRule")

	detail["if"] = schema{
		"required": []string{"autoResolved"},
		"properties": schema{
			"autoResolved": schema{"const": true},
		},
	}
	detail["then"] = schema{
		"required": []string{"resolvedReason"},
	}
	return detail
}

func governanceExceptionStatePayloadSchema() schema {
	state := objectSchema(schema{
		"fingerprint":  governanceFingerprintSchema(),
		"status":       governanceExceptionStatusSchema(),
		"snoozedUntil": sharedCivilDateSchema(),
		"note":         sharedNonBlankTextSchema(planning.ExceptionStateMaxNoteBytes),
		"updatedBy": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.ExceptionStateMaxUpdatedByBytes,
			"pattern":   sharedTrimmedSingleLinePattern,
		},
		"financial": governanceFinancialExceptionDetailSchema(),
	}, "fingerprint", "status")

	state["allOf"] = []schema{
		{
			"if": schema{
				"properties": schema{
					"status": schema{"const": string(planning.ExceptionStatusSnoozed)},
				},
			},
			"then": schema{
				"required": []string{"snoozedUntil"},
			},
			"else": schema{
				"properties": schema{
					"snoozedUntil": false,
				},
			},
		},
		{
			"if": schema{
				"required": []string{"financial"},
				"properties": schema{
					"financial": schema{
						"required": []string{"autoResolved"},
						"properties": schema{
							"autoResolved": schema{"const": true},
						},
					},
				},
			},
			"then": schema{
				"properties": schema{
					"status": schema{"const": string(planning.ExceptionStatusResolved)},
				},
			},
		},
	}
	return state
}

func governanceContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "stage-change-proposal":
			fields := root["properties"].(schema)
			refineVersionedEnvelopeSchema(fields["proposal"].(schema), governanceChangeProposalPayloadSchema(planning.ChangeProposalStatusPending), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
			fields["diffPreview"] = governanceDiffPreviewSchema(true)
		case "preview-change-proposal":
			clear(root)
			for k, v := range governanceDiffPreviewSchema(false) {
				root[k] = v
			}
		case "get-change-proposal":
			refineVersionedEnvelopeSchema(root, governanceChangeProposalPayloadSchema(""), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "list-change-proposals":
			refineVersionedEnvelopeSchema(root["items"].(schema), governanceChangeProposalPayloadSchema(""), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "commit-change-proposal":
			fields := root["properties"].(schema)
			refineVersionedEnvelopeSchema(fields["proposal"].(schema), governanceChangeProposalPayloadSchema(planning.ChangeProposalStatusCommitted), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
			fields["committedRevisions"] = schema{
				"type":     "array",
				"minItems": 1,
				"maxItems": planning.ChangeProposalMaxOperations,
				"items":    governanceCommittedProposalRevisionSchema(),
			}
		case "reject-change-proposal":
			refineVersionedEnvelopeSchema(root, governanceChangeProposalPayloadSchema(planning.ChangeProposalStatusRejected), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "save-decision-record", "get-decision-record":
			refineVersionedEnvelopeSchema(root, governanceDecisionRecordPayloadSchema(), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "list-decision-records":
			refineVersionedEnvelopeSchema(root["items"].(schema), governanceDecisionRecordPayloadSchema(), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "archive-decision-record":
			refineVersionedEnvelopeSchema(root, governanceDecisionRecordPayloadSchema(), civilDateEnvelopeOptions(string(planning.EnvelopeStatusTombstoned)))
		case "verify-decision-execution":
			fields := root["properties"].(schema)
			fields["asOf"] = sharedCivilDateSchema()
			fields["snapshotDigest"] = sharedSHA256HexSchema()
			fields["items"] = schema{
				"type":  "array",
				"items": governanceVerificationItemSchema(),
			}
			fields["summary"] = governanceVerificationSummarySchema()
		case "save-exception-state", "get-exception-state":
			refineVersionedEnvelopeSchema(root, governanceExceptionStatePayloadSchema(), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "list-exception-states":
			refineVersionedEnvelopeSchema(root["items"].(schema), governanceExceptionStatePayloadSchema(), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "archive-exception-state":
			refineVersionedEnvelopeSchema(root, governanceExceptionStatePayloadSchema(), civilDateEnvelopeOptions(string(planning.EnvelopeStatusTombstoned)))
		}
		return
	}

	fields, _ := root["properties"].(schema)
	switch name {
	case "stage-change-proposal":
		clear(root)
		for k, v := range governanceStageChangeProposalRequestSchema() {
			root[k] = v
		}
	case "preview-change-proposal":
		clear(root)
		root["oneOf"] = []schema{
			objectSchema(schema{"proposalId": sharedCanonicalIDSchema()}, "proposalId"),
			objectSchema(schema{"draft": governanceStageChangeProposalRequestSchema()}, "draft"),
		}
	case "get-change-proposal":
		fields["id"] = sharedCanonicalIDSchema()
		fields["asOf"] = sharedCivilDateSchema()
	case "list-change-proposals":
		fields["status"] = governanceChangeProposalStatusSchema()
		fields["sourceDocumentRefId"] = sharedProvenanceIDSchema()
		fields["asOf"] = sharedCivilDateSchema()
	case "commit-change-proposal":
		fields["id"] = sharedCanonicalIDSchema()
		fields["expectedRevision"] = sharedCounterRevisionSchema()
		fields["approvedBy"] = schema{
			"type":        "array",
			"minItems":    1,
			"maxItems":    planning.ChangeProposalMaxApprovedBy,
			"uniqueItems": true,
			"items":       sharedProvenanceIDSchema(),
		}
		fields["standingAuth"] = objectSchema(schema{
			"grantId": sharedCanonicalIDSchema(),
			"actorId": schema{
				"type":      "string",
				"minLength": 1,
				"maxLength": planning.StandingAuthMaxActorIDBytes,
				"pattern":   `^[\x21-\x7e]{1,128}$`,
			},
			"expectedSnapshotDigest": sharedSHA256HexSchema(),
			"idempotencyKey":         sharedNonBlankTextSchema(planning.StandingAuthMaxIdempotencyKeyBytes),
		}, "grantId", "actorId")
		fields["expectedSnapshotDigest"] = sharedSHA256HexSchema()
		fields["actorEntityId"] = sharedProvenanceIDSchema()
		fields["effectiveAt"] = sharedCivilDateSchema()
		root["if"] = schema{
			"required": []string{"standingAuth"},
		}
		root["then"] = schema{
			"properties": schema{
				"approvedBy": false,
			},
			"anyOf": []schema{
				{"required": []string{"expectedSnapshotDigest"}},
				{
					"properties": schema{
						"standingAuth": schema{
							"required": []string{"expectedSnapshotDigest"},
						},
					},
				},
			},
		}
		root["else"] = schema{
			"required": []string{"approvedBy"},
		}
	case "reject-change-proposal":
		fields["id"] = sharedCanonicalIDSchema()
		fields["expectedRevision"] = sharedCounterRevisionSchema()
		fields["rejectedBy"] = sharedNonBlankTextSchema(planning.ChangeProposalMaxRejectedByBytes)
		fields["rejectionReason"] = sharedNonBlankTextSchema(planning.ChangeProposalMaxRejectionReasonBytes)
		fields["effectiveAt"] = sharedCivilDateSchema()
		fields["actorEntityId"] = sharedProvenanceIDSchema()
	case "save-decision-record":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["payload"] = governanceDecisionRecordPayloadSchema()
	case "get-decision-record":
		fields["id"] = sharedCanonicalIDSchema()
		fields["asOf"] = sharedCivilDateSchema()
	case "list-decision-records":
		fields["status"] = governanceDecisionStatusSchema()
		fields["category"] = governanceDecisionCategorySchema()
		fields["asOf"] = sharedCivilDateSchema()
	case "archive-decision-record":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["id"] = sharedCanonicalIDSchema()
	case "verify-decision-execution":
		fields["asOf"] = sharedCivilDateSchema()
		fields["decisionId"] = sharedCanonicalIDSchema()
		fields["statuses"] = schema{
			"type":        "array",
			"minItems":    1,
			"maxItems":    6,
			"uniqueItems": true,
			"items":       governanceDecisionStatusSchema(),
		}
		fields["paycheckObservations"] = schema{
			"type":  "array",
			"items": governancePaycheckObservationSchema(),
		}
	case "save-exception-state":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["payload"] = governanceExceptionStatePayloadSchema()
	case "get-exception-state":
		fields["fingerprint"] = governanceFingerprintSchema()
		fields["asOf"] = sharedCivilDateSchema()
	case "list-exception-states":
		fields["status"] = governanceExceptionStatusSchema()
		fields["prefix"] = governanceFingerprintSchema()
		fields["asOf"] = sharedCivilDateSchema()
	case "archive-exception-state":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["fingerprint"] = governanceFingerprintSchema()
	}
}
