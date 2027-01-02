package cli

import (
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	for _, name := range []string{
		"save-close-policy",
		"get-close-policy",
		"archive-close-policy",
		"preview-restatement",
		"restate-month",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			closeAutonomousContractSchema(root, opName, request)
		})
	}
}

func closeRestatementMetaSchema() schema {
	return objectSchema(schema{
		"priorRevision":              sharedCounterRevisionSchema(),
		"priorSnapshotDigest":        sharedSHA256HexSchema(),
		"triggerMonth":               closeMonthSchema(),
		"cascaded":                   schema{"type": "boolean"},
		"reason":                     sharedNonBlankTextSchema(planning.MonthlyCloseMaxNotesBytes),
		"grossAccountDelta":          closeBalanceSchema(),
		"netWorthDelta":              closeBalanceSchema(),
		"aggregateMaterialityImpact": closeBalanceSchema(),
		"authorizationMode": schema{
			"type": "string",
			"enum": []string{
				planning.MonthlyCloseRestatementAuthExplicitApproval,
				planning.MonthlyCloseRestatementAuthStandingAuth,
			},
		},
		"approvedBy": schema{
			"type":     "array",
			"minItems": 1,
			"items":    sharedProvenanceIDSchema(),
		},
		"standingAuthGrantId": sharedCanonicalIDSchema(),
		"standingAuthActorId": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.StandingAuthMaxActorIDBytes,
			"pattern":   `^[\x21-\x7e]{1,128}$`,
		},
		"standingAuthUsageId": sharedNonBlankStringSchema(),
		"supportingEvidenceRefs": schema{
			"type":  "array",
			"items": sharedNonBlankTextSchema(256),
		},
	},
		"priorRevision",
		"priorSnapshotDigest",
		"triggerMonth",
		"reason",
		"grossAccountDelta",
		"netWorthDelta",
		"aggregateMaterialityImpact",
		"authorizationMode",
	)
}

func closeRestatementAccountDeltaSchema() schema {
	return objectSchema(schema{
		"sleeve":          closeBalanceSheetSleeveIDSchema(),
		"source":          sharedNonBlankStringSchema(),
		"id":              sharedNonBlankStringSchema(),
		"priorValue":      closeBalanceSchema(),
		"recomputedValue": closeBalanceSchema(),
		"delta":           closeBalanceSchema(),
	}, "sleeve", "source", "id", "priorValue", "recomputedValue", "delta")
}

func closeRestatementMonthImpactSchema() schema {
	return objectSchema(schema{
		"month":               closeMonthSchema(),
		"priorRevision":       sharedCounterRevisionSchema(),
		"nextRevision":        sharedCounterRevisionSchema(),
		"priorSnapshotDigest": sharedSHA256HexSchema(),
		"changedSinceClose":   schema{"type": "boolean"},
		"changedDomainsSinceClose": schema{
			"type":  "array",
			"items": sharedNonBlankStringSchema(),
		},
		"priorNetWorth":      closeBalanceSchema(),
		"recomputedNetWorth": closeBalanceSchema(),
		"netWorthDelta":      closeBalanceSchema(),
		"grossAccountDelta":  closeBalanceSchema(),
		"accountDeltas": schema{
			"type":  "array",
			"items": closeRestatementAccountDeltaSchema(),
		},
		"canRestate": schema{"type": "boolean"},
		"blockers": schema{
			"type":  "array",
			"items": sharedNonBlankStringSchema(),
		},
		"gates": schema{
			"type":     "array",
			"minItems": planning.MonthlyCloseGateCount,
			"maxItems": planning.MonthlyCloseGateCountWithCompleteness,
			"items":    closeGateResultSchema(),
		},
		"priorBalanceSheet":      closeBalanceSheetSchema(),
		"recomputedBalanceSheet": closeBalanceSheetSchema(),
	},
		"month",
		"priorRevision",
		"nextRevision",
		"priorSnapshotDigest",
		"changedSinceClose",
		"changedDomainsSinceClose",
		"priorNetWorth",
		"recomputedNetWorth",
		"netWorthDelta",
		"grossAccountDelta",
		"accountDeltas",
		"canRestate",
		"blockers",
		"gates",
		"priorBalanceSheet",
		"recomputedBalanceSheet",
	)
}

func closePolicyPayloadSchema(request bool) schema {
	required := []string{
		"reportingTimezone",
		"earliestEligibleDay",
		"targetCloseDay",
		"escalationDay",
	}
	if !request {
		required = append(required,
			"requireFinancialCompleteness",
			"allowAuthorizedExceptions",
			"quoteMaxAgeDays",
		)
	}
	return objectSchema(schema{
		"reportingTimezone": sharedNonBlankStringSchema(),
		"earliestEligibleDay": schema{
			"type":    "integer",
			"minimum": planning.MinClosePolicyDay,
			"maximum": planning.MaxClosePolicyDay,
		},
		"targetCloseDay": schema{
			"type":    "integer",
			"minimum": planning.MinClosePolicyDay,
			"maximum": planning.MaxClosePolicyDay,
		},
		"escalationDay": schema{
			"type":    "integer",
			"minimum": planning.MinClosePolicyDay,
			"maximum": planning.MaxClosePolicyDay,
		},
		"requireFinancialCompleteness": schema{"type": "boolean"},
		"allowAuthorizedExceptions":    schema{"type": "boolean"},
		"quoteMaxAgeDays": schema{
			"type":    "integer",
			"minimum": 0,
			"maximum": planning.MaxClosePolicyQuoteMaxAgeDays,
		},
		"excludedCompletenessDomains": schema{
			"type":     "array",
			"maxItems": reconciliationMaxFilterEntries,
			"items":    reconciliationCompletenessDomainSchema(),
		},
		"excludedCompletenessTargets": schema{
			"type":     "array",
			"maxItems": reconciliationMaxFilterEntries,
			"items":    sourcesTargetRefSchema(""),
		},
	}, required...)
}

func closeAutonomousContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "save-close-policy", "get-close-policy":
			refineVersionedEnvelopeSchema(root, closePolicyPayloadSchema(false), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "archive-close-policy":
			refineVersionedEnvelopeSchema(root, closePolicyPayloadSchema(false), civilDateEnvelopeOptions(string(planning.EnvelopeStatusTombstoned)))
		case "preview-restatement":
			fields, _ := root["properties"].(schema)
			if fields == nil {
				return
			}
			fields["month"] = closeMonthSchema()
			fields["resolvedAsOf"] = sharedCivilDateSchema()
			fields["resolvedReportingTimezone"] = sharedNonBlankStringSchema()
			fields["currentSnapshotDigest"] = sharedSHA256HexSchema()
			fields["householdStateDigest"] = sharedSHA256HexSchema()
			fields["needsRestatement"] = schema{"type": "boolean"}
			fields["canRestate"] = schema{"type": "boolean"}
			fields["cascadeSubsequent"] = schema{"type": "boolean"}
			fields["blockers"] = schema{
				"type":  "array",
				"items": sharedNonBlankStringSchema(),
			}
			fields["target"] = closeRestatementMonthImpactSchema()
			fields["affectedSubsequent"] = schema{
				"type":  "array",
				"items": closeRestatementMonthImpactSchema(),
			}
			fields["aggregateMaterialityImpact"] = closeBalanceSchema()
			if authSchema, ok := fields["authorization"].(schema); ok {
				if authProps, ok := authSchema["properties"].(schema); ok {
					if d, ok := authProps["decision"].(schema); ok {
						d["enum"] = standingAuthDecisionEnum
					}
				}
			}
		case "restate-month":
			fields, _ := root["properties"].(schema)
			if fields == nil {
				return
			}
			fields["month"] = closeMonthSchema()
			fields["resolvedAsOf"] = sharedCivilDateSchema()
			fields["resolvedReportingTimezone"] = sharedNonBlankStringSchema()
			fields["cascadeSubsequent"] = schema{"type": "boolean"}
			fields["aggregateMaterialityImpact"] = closeBalanceSchema()
			if targetSchema, ok := fields["target"].(schema); ok {
				refineVersionedEnvelopeSchema(targetSchema, closeMonthlyClosePayloadSchema(), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
			}
			if cascadedSchema, ok := fields["cascaded"].(schema); ok {
				if itemSchema, ok := cascadedSchema["items"].(schema); ok {
					refineVersionedEnvelopeSchema(itemSchema, closeMonthlyClosePayloadSchema(), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
				}
			}
		}
		return
	}

	fields, _ := root["properties"].(schema)
	if fields == nil {
		return
	}
	switch name {
	case "save-close-policy":
		fields["payload"] = closePolicyPayloadSchema(true)
		fields["effectiveAt"] = sharedCivilDateSchema()
		fields["expectedRevision"] = sharedCounterRevisionSchema()
		fields["actorEntityId"] = sharedProvenanceIDSchema()
		fields["sourceDocId"] = sharedProvenanceIDSchema()
		fields["proposalId"] = sharedProvenanceIDSchema()
	case "get-close-policy":
		fields["asOf"] = sharedCivilDateSchema()
	case "archive-close-policy":
		fields["effectiveAt"] = sharedCivilDateSchema()
		fields["expectedRevision"] = sharedCounterRevisionSchema()
		fields["actorEntityId"] = sharedProvenanceIDSchema()
		fields["sourceDocId"] = sharedProvenanceIDSchema()
		fields["proposalId"] = sharedProvenanceIDSchema()
	case "preview-restatement":
		refineCloseSharedRequestFields(fields)
		fields["cascadeSubsequent"] = schema{"type": "boolean"}
		fields["standingAuth"] = standingAuthContextSchema()
		fields["sourceDocId"] = sharedProvenanceIDSchema()
		fields["evidenceRefIds"] = schema{
			"type":  "array",
			"items": sharedNonBlankTextSchema(256),
		}
		fields["sourceAuthorityRank"] = schema{
			"type":    "integer",
			"minimum": 1,
		}
	case "restate-month":
		refineCloseSharedRequestFields(fields)
		fields["expectedRevision"] = sharedCounterRevisionSchema()
		fields["reason"] = sharedNonBlankTextSchema(planning.MonthlyCloseMaxNotesBytes)
		fields["approvedBy"] = schema{
			"type":     "array",
			"minItems": 1,
			"items":    sharedProvenanceIDSchema(),
		}
		saSchema := standingAuthContextSchema()
		saSchema["required"] = []string{"grantId", "actorId", "expectedSnapshotDigest"}
		fields["standingAuth"] = saSchema
		fields["cascadeSubsequent"] = schema{"type": "boolean"}
		fields["supportingEvidenceRefs"] = schema{
			"type":  "array",
			"items": sharedNonBlankTextSchema(256),
		}
		fields["notes"] = schema{
			"type":      "string",
			"maxLength": planning.MonthlyCloseMaxNotesBytes,
		}
		fields["actorEntityId"] = sharedProvenanceIDSchema()
		fields["sourceDocId"] = sharedProvenanceIDSchema()
		fields["proposalId"] = sharedProvenanceIDSchema()
		fields["evidenceRefIds"] = schema{
			"type":  "array",
			"items": sharedNonBlankTextSchema(256),
		}
		fields["sourceAuthorityRank"] = schema{
			"type":    "integer",
			"minimum": 1,
		}
	}
}
