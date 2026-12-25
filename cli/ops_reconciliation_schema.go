package cli

import (
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

const reconciliationMaxFilterEntries = 256

func init() {
	for _, name := range []string{
		"assess-financial-completeness",
		"preview-household-reconciliation",
		"reconcile-household",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			reconciliationContractSchema(root, opName, request)
		})
	}
}

func reconciliationCompletenessStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.CompletenessStatusCompleteReconciled,
			planning.CompletenessStatusCompleteWithAuthorizedExceptions,
			planning.CompletenessStatusAwaitingSettlement,
			planning.CompletenessStatusAwaitingSync,
			planning.CompletenessStatusMissingCoverage,
			planning.CompletenessStatusStale,
			planning.CompletenessStatusUnreconciled,
			planning.CompletenessStatusAmbiguous,
			planning.CompletenessStatusUnsupported,
			planning.CompletenessStatusPolicyExcluded,
		},
	}
}

func reconciliationCompletenessDomainSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.CompletenessDomainCheckingSavings,
			planning.CompletenessDomainCreditCards,
			planning.CompletenessDomainBrokerage,
			planning.CompletenessDomainRetirement,
			planning.CompletenessDomainHSA,
			planning.CompletenessDomainPayroll,
			planning.CompletenessDomainLoans,
			planning.CompletenessDomainBudget,
		},
	}
}

func reconciliationFinancialExceptionCategorySchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.FinancialExceptionCategoryUnreconciledBalance,
			planning.FinancialExceptionCategoryMissingSyncCoverage,
			planning.FinancialExceptionCategoryStaleSyncCoverage,
			planning.FinancialExceptionCategoryAwaitingSettlement,
			planning.FinancialExceptionCategoryAwaitingSync,
			planning.FinancialExceptionCategoryAmbiguousTransfer,
			planning.FinancialExceptionCategoryUnmatchedTransferLeg,
			planning.FinancialExceptionCategoryPayrollMismatch,
			planning.FinancialExceptionCategoryPositionMismatch,
			planning.FinancialExceptionCategoryLoanPaymentDiscrepancy,
			planning.FinancialExceptionCategoryBudgetUnreconciled,
			planning.FinancialExceptionCategoryMerchantRuleConflict,
			planning.FinancialExceptionCategoryUnsupportedDomain,
		},
	}
}

func reconciliationFinancialExceptionSeveritySchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.FinancialExceptionSeverityInfo,
			planning.FinancialExceptionSeverityWarning,
			planning.FinancialExceptionSeverityBlocking,
		},
	}
}

func reconciliationExceptionActionKindSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.ReconciliationExceptionActionOpened,
			planning.ReconciliationExceptionActionUpdated,
			planning.ReconciliationExceptionActionUnchanged,
			planning.ReconciliationExceptionActionPreservedAuthorized,
			planning.ReconciliationExceptionActionAutoResolved,
			planning.ReconciliationExceptionActionReopened,
		},
	}
}

func reconciliationCrossAccountMatchKindSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.CrossAccountMatchKindBankTransfer,
			planning.CrossAccountMatchKindCardPayment,
			planning.CrossAccountMatchKindInvestmentContribution,
			planning.CrossAccountMatchKindInvestmentWithdrawal,
			planning.CrossAccountMatchKindPayrollNetDeposit,
			planning.CrossAccountMatchKindPayrollRetirementContribution,
			planning.CrossAccountMatchKindPayrollHSAContribution,
		},
	}
}

func reconciliationCrossAccountMatchStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.CrossAccountMatchStatusUnambiguous,
			planning.CrossAccountMatchStatusAmbiguous,
		},
	}
}

func reconciliationEvidenceSchema() schema {
	return objectSchema(schema{
		"openingDate":           otherAssetCivilDateSchema(),
		"opening":               closeBalanceSchema(),
		"activity":              closeBalanceSchema(),
		"expectedClosing":       closeBalanceSchema(),
		"observedClosing":       closeBalanceSchema(),
		"unexplainedDifference": closeBalanceSchema(),
		"syncCoverageStatus":    sourcesEffectiveCoverageStatusSchema(),
		"coveredThrough":        otherAssetCivilDateSchema(),
		"stalenessDays":         sourcesNonNegativeIntSchema(),
		"coverageGaps": schema{
			"type":  "array",
			"items": sourcesCoverageGapSchema(),
		},
		"pendingCount":     sourcesNonNegativeIntSchema(),
		"pendingNetAmount": planwire.USDSchema(),
		"sourceIds": schema{
			"type":  "array",
			"items": sourcesIDSchema(),
		},
	}, "opening", "activity", "expectedClosing", "observedClosing", "unexplainedDifference", "pendingCount")
}

func reconciliationCompletenessFindingSchema() schema {
	return objectSchema(schema{
		"fingerprint":     governanceFingerprintSchema(),
		"category":        reconciliationFinancialExceptionCategorySchema(),
		"domain":          reconciliationCompletenessDomainSchema(),
		"severity":        reconciliationFinancialExceptionSeveritySchema(),
		"closeBlocking":   schema{"type": "boolean"},
		"authorized":      schema{"type": "boolean"},
		"exceptionStatus": governanceExceptionStatusSchema(),
		"financialImpact": planwire.USDSchema(),
		"affectedTargets": schema{
			"type":  "array",
			"items": sourcesTargetRefSchema(""),
		},
		"summary": closeNonBlankStringSchema(),
	}, "fingerprint", "category", "domain", "severity", "closeBlocking", "authorized", "affectedTargets", "summary")
}

func reconciliationTargetCompletenessItemSchema() schema {
	return objectSchema(schema{
		"domain":     reconciliationCompletenessDomainSchema(),
		"targetRef":  sourcesTargetRefSchema(""),
		"name":       closeNonBlankStringSchema(),
		"status":     reconciliationCompletenessStatusSchema(),
		"closeReady": schema{"type": "boolean"},
		"evidence":   reconciliationEvidenceSchema(),
		"findings": schema{
			"type":  "array",
			"items": reconciliationCompletenessFindingSchema(),
		},
		"authorizedExceptions": schema{
			"type":  "array",
			"items": governanceFingerprintSchema(),
		},
	}, "domain", "name", "status", "closeReady", "evidence", "findings")
}

func reconciliationDomainCompletenessSummarySchema() schema {
	return objectSchema(schema{
		"domain":       reconciliationCompletenessDomainSchema(),
		"status":       reconciliationCompletenessStatusSchema(),
		"targetCount":  sourcesNonNegativeIntSchema(),
		"readyCount":   sourcesNonNegativeIntSchema(),
		"blockedCount": sourcesNonNegativeIntSchema(),
		"statusCounts": schema{
			"type":                 "object",
			"propertyNames":        reconciliationCompletenessStatusSchema(),
			"additionalProperties": sourcesNonNegativeIntSchema(),
		},
	}, "domain", "status", "targetCount", "readyCount", "blockedCount", "statusCounts")
}

func reconciliationCompletenessReportSchema() schema {
	return objectSchema(schema{
		"period":           sourcesDateRangeSchema(),
		"asOf":             otherAssetCivilDateSchema(),
		"status":           reconciliationCompletenessStatusSchema(),
		"closeReady":       schema{"type": "boolean"},
		"strictReconciled": schema{"type": "boolean"},
		"domains": schema{
			"type":  "array",
			"items": reconciliationDomainCompletenessSummarySchema(),
		},
		"items": schema{
			"type":  "array",
			"items": reconciliationTargetCompletenessItemSchema(),
		},
		"findings": schema{
			"type":  "array",
			"items": reconciliationCompletenessFindingSchema(),
		},
		"openBlockingCount":  sourcesNonNegativeIntSchema(),
		"authorizedCount":    sourcesNonNegativeIntSchema(),
		"pendingSettlements": sourcesNonNegativeIntSchema(),
		"missingCoverageRefs": schema{
			"type":  "array",
			"items": sourcesTargetRefSchema(""),
		},
	}, "period", "asOf", "status", "closeReady", "strictReconciled", "domains", "items", "findings", "openBlockingCount", "authorizedCount", "pendingSettlements", "missingCoverageRefs")
}

func reconciliationBankTransferCandidateLegSchema() schema {
	return objectSchema(schema{
		"destination":    closeNonBlankStringSchema(),
		"fitId":          closeNonBlankStringSchema(),
		"revision":       closeNonBlankStringSchema(),
		"date":           otherAssetCivilDateSchema(),
		"payee":          schema{"type": "string"},
		"amount":         planwire.USDSchema(),
		"creditCard":     schema{"type": "boolean"},
		"transferId":     closeNonBlankStringSchema(),
		"merchantRuleId": closeNonBlankStringSchema(),
	}, "destination", "fitId", "revision", "date", "payee", "amount", "creditCard")
}

func reconciliationBankTransferLegSchema() schema {
	return objectSchema(schema{
		"fitId":  closeNonBlankStringSchema(),
		"date":   otherAssetCivilDateSchema(),
		"change": planwire.USDSchema(),
		"statementClose": objectSchema(schema{
			"date":   otherAssetCivilDateSchema(),
			"amount": planwire.USDSchema(),
		}, "date", "amount"),
	}, "fitId", "date", "change")
}

func reconciliationPairedBankTransferSchema() schema {
	return objectSchema(schema{
		"transferId":     closeNonBlankStringSchema(),
		"cardPayment":    schema{"type": "boolean"},
		"alreadyPaired":  schema{"type": "boolean"},
		"debitRevision":  closeNonBlankStringSchema(),
		"creditRevision": closeNonBlankStringSchema(),
		"transfer": objectSchema(schema{
			"id":     closeNonBlankStringSchema(),
			"status": schema{"type": "string", "enum": []string{"paired", "pending"}},
			"from":   closeNonBlankStringSchema(),
			"to":     closeNonBlankStringSchema(),
			"debit":  reconciliationBankTransferLegSchema(),
			"credit": reconciliationBankTransferLegSchema(),
		}, "id", "status", "from", "to"),
	}, "transferId", "cardPayment", "debitRevision", "creditRevision", "transfer")
}

func reconciliationCrossAccountMatchCandidateSchema() schema {
	return objectSchema(schema{
		"kind":            reconciliationCrossAccountMatchKindSchema(),
		"status":          reconciliationCrossAccountMatchStatusSchema(),
		"suggestedLinkId": closeNonBlankStringSchema(),
		"dayDelta":        sourcesNonNegativeIntSchema(),
		"principal":       planwire.USDSchema(),
		"fee":             nonNegativeUSDSchema(),
		"crossPeriod":     schema{"type": "boolean"},
		"bankLegs": schema{
			"type":  "array",
			"items": reconciliationBankTransferCandidateLegSchema(),
		},
		"targetRef":          sourcesTargetRefSchema(""),
		"investmentFlowId":   closeNonBlankStringSchema(),
		"investmentFlowDate": otherAssetCivilDateSchema(),
		"sourceRecordId":     closeNonBlankStringSchema(),
		"payrollDate":        otherAssetCivilDateSchema(),
		"ambiguityReason":    closeNonBlankStringSchema(),
	}, "kind", "status", "suggestedLinkId", "dayDelta", "principal", "fee")
}

func reconciliationExceptionActionSchema() schema {
	return objectSchema(schema{
		"fingerprint":      governanceFingerprintSchema(),
		"action":           reconciliationExceptionActionKindSchema(),
		"previousStatus":   governanceExceptionStatusSchema(),
		"status":           governanceExceptionStatusSchema(),
		"previousRevision": ownershipCounterRevisionSchema(),
		"revision":         ownershipCounterRevisionSchema(),
		"closeBlocking":    schema{"type": "boolean"},
		"financialImpact":  planwire.USDSchema(),
		"reason":           closeNonBlankStringSchema(),
	}, "fingerprint", "action", "status", "closeBlocking", "reason")
}

func refineReconciliationSharedRequestFields(fields schema) {
	fields["period"] = sourcesDateRangeSchema()
	fields["asOf"] = otherAssetCivilDateSchema()
	fields["domains"] = schema{
		"type":     "array",
		"maxItems": reconciliationMaxFilterEntries,
		"items":    reconciliationCompletenessDomainSchema(),
	}
	fields["targets"] = schema{
		"type":     "array",
		"maxItems": reconciliationMaxFilterEntries,
		"items":    sourcesTargetRefSchema(""),
	}
	fields["excludedDomains"] = schema{
		"type":     "array",
		"maxItems": reconciliationMaxFilterEntries,
		"items":    reconciliationCompletenessDomainSchema(),
	}
	fields["excludedTargets"] = schema{
		"type":     "array",
		"maxItems": reconciliationMaxFilterEntries,
		"items":    sourcesTargetRefSchema(""),
	}
	fields["maxTransferDayDelta"] = schema{
		"type":    "integer",
		"minimum": 0,
		"maximum": planning.MaxCompletenessMaxTransferDayDelta,
	}
	fields["maxPayrollContributionDays"] = schema{
		"type":    "integer",
		"minimum": 0,
		"maximum": planning.MaxCompletenessMaxPayrollContributionDays,
	}
	fields["maxTransferFee"] = nonNegativeUSDSchema()
	fields["quoteMaxAgeDays"] = schema{
		"type":    "integer",
		"minimum": 0,
		"maximum": planning.MaxCompletenessQuoteMaxAgeDays,
	}
}

func reconciliationContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "assess-financial-completeness":
			replaceSchema(root, reconciliationCompletenessReportSchema())
		case "preview-household-reconciliation", "reconcile-household":
			dryRun := name == "preview-household-reconciliation"
			replaceSchema(root, objectSchema(schema{
				"dryRun":  schema{"type": "boolean", "const": dryRun},
				"period":  sourcesDateRangeSchema(),
				"asOf":    otherAssetCivilDateSchema(),
				"applied": schema{"type": "boolean", "const": !dryRun},
				"closedMonthsProtected": schema{
					"type":  "array",
					"items": closeMonthSchema(),
				},
				"bankTransfersPaired": schema{
					"type":  "array",
					"items": reconciliationPairedBankTransferSchema(),
				},
				"crossAccountMatches": schema{
					"type":  "array",
					"items": reconciliationCrossAccountMatchCandidateSchema(),
				},
				"crossAccountLinkedCount": sourcesNonNegativeIntSchema(),
				"ambiguousMatchCount":     sourcesNonNegativeIntSchema(),
				"merchantRulesApplied":    sourcesNonNegativeIntSchema(),
				"merchantRuleConflicts":   sourcesNonNegativeIntSchema(),
				"exceptionsOpened":        sourcesNonNegativeIntSchema(),
				"exceptionsUpdated":       sourcesNonNegativeIntSchema(),
				"exceptionsUnchanged":     sourcesNonNegativeIntSchema(),
				"exceptionsAutoResolved":  sourcesNonNegativeIntSchema(),
				"exceptionsReopened":      sourcesNonNegativeIntSchema(),
				"exceptionActions": schema{
					"type":  "array",
					"items": reconciliationExceptionActionSchema(),
				},
				"completeness": reconciliationCompletenessReportSchema(),
			}, "dryRun", "period", "asOf", "applied", "bankTransfersPaired", "crossAccountMatches", "crossAccountLinkedCount", "ambiguousMatchCount", "merchantRulesApplied", "merchantRuleConflicts", "exceptionsOpened", "exceptionsUpdated", "exceptionsUnchanged", "exceptionsAutoResolved", "exceptionsReopened", "exceptionActions", "completeness"))
		}
		return
	}

	fields, _ := root["properties"].(schema)
	switch name {
	case "assess-financial-completeness":
		refineReconciliationSharedRequestFields(fields)
	case "preview-household-reconciliation", "reconcile-household":
		refineReconciliationSharedRequestFields(fields)
		fields["applyMerchantRules"] = schema{"type": "boolean"}
		fields["applyTransferPairing"] = schema{"type": "boolean"}
		fields["syncExceptions"] = schema{"type": "boolean"}
		fields["actorEntityId"] = documentIDSchema()
		fields["sourceDocId"] = documentIDSchema()
		fields["proposalId"] = documentIDSchema()
	}
}

func replaceSchema(dst, src schema) {
	clear(dst)
	for k, v := range src {
		dst[k] = v
	}
}
