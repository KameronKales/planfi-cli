package cli

import (
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	for _, name := range []string{
		"save-close-policy",
		"get-close-policy",
		"archive-close-policy",
		"preview-restatement",
		"restate-month",
		"monthly-close-summary",
		"run-autonomous-cycle",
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
		case "monthly-close-summary":
			refineMonthlyCloseSummaryResult(root)
		case "run-autonomous-cycle":
			refineRunAutonomousCycleResult(root)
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
	case "monthly-close-summary":
		refineMonthlyCloseSummaryRequest(root, fields)
	case "run-autonomous-cycle":
		refineRunAutonomousCycleRequest(root, fields)
	}
}

func closeAutonomousRef(name string) schema {
	return schema{"$ref": "#/$defs/" + name}
}

func refineCloseAutonomousSummaryRequestShared(defs schema, fields schema) {
	defs["Date"] = sharedCivilDateSchema()
	defs["PosUSD"] = nonNegativeUSDSchema()
	defs["Str"] = sharedNonBlankStringSchema()
	defs["REMap"] = schema{
		"type":                 "object",
		"propertyNames":        schema{"pattern": realEstateSlugPattern},
		"additionalProperties": closeAutonomousRef("PosUSD"),
	}
	defs["StrList"] = schema{
		"type":  "array",
		"items": closeAutonomousRef("Str"),
	}
	defs["RMDOwner"] = objectSchema(schema{
		"id":        sharedTrimmedSingleLineSchema(),
		"birthDate": closeAutonomousRef("Date"),
	}, "id", "birthDate")

	fields["month"] = closeMonthSchema()
	fields["asOf"] = closeAutonomousRef("Date")
	fields["asOfInstant"] = sharedRFC3339DateTimeSchema()
	fields["scenario"] = closeAutonomousRef("Str")
	fields["deadlineWindowDays"] = schema{
		"type":    "integer",
		"minimum": planning.MinMonthlyCloseSummaryDeadlineWindowDays,
		"maximum": planning.MaxMonthlyCloseSummaryDeadlineWindowDays,
	}
	fields["quoteMaxAgeDays"] = schema{
		"type":    "integer",
		"minimum": planning.MinMonthlyCloseQuoteMaxAgeDays,
		"maximum": planning.MaxMonthlyCloseQuoteMaxAgeDays,
	}
	fields["realEstateMarketValues"] = closeAutonomousRef("REMap")
	fields["openingRealEstateMarketValues"] = closeAutonomousRef("REMap")
	fields["symbolPrices"] = schema{
		"type":                 "object",
		"propertyNames":        closeAutonomousRef("Str"),
		"additionalProperties": positiveUnitPriceSchema(),
	}
	fields["employerSymbols"] = closeAutonomousRef("StrList")
	fields["excludeDiversifiedSymbols"] = closeAutonomousRef("StrList")
	fields["extraTaxAndFeeCategories"] = closeNetWorthBridgeExtraCategoriesSchema()
	fields["owners"] = schema{
		"type":  "array",
		"items": closeAutonomousRef("RMDOwner"),
	}
	fields["includeStatutoryDefaults"] = schema{"type": "boolean"}
}

func refineMonthlyCloseSummaryRequest(root, fields schema) {
	defs := schema{}
	refineCloseAutonomousSummaryRequestShared(defs, fields)
	root["$defs"] = defs
}

func refineRunAutonomousCycleRequest(root, fields schema) {
	defs := schema{}
	refineCloseAutonomousSummaryRequestShared(defs, fields)
	defs["ProvID"] = sharedProvenanceIDSchema()
	defs["RefList"] = schema{
		"type":  "array",
		"items": sharedNonBlankTextSchema(256),
	}
	root["$defs"] = defs

	fields["dryRun"] = schema{"type": "boolean"}
	fields["applyMerchantRules"] = schema{"type": "boolean"}
	fields["applyTransferPairing"] = schema{"type": "boolean"}
	fields["syncExceptions"] = schema{"type": "boolean"}
	fields["allowRestatement"] = schema{"type": "boolean"}
	fields["cascadeSubsequent"] = schema{"type": "boolean"}
	fields["restatementReason"] = sharedNonBlankTextSchema(planning.MonthlyCloseMaxNotesBytes)
	fields["notes"] = schema{
		"type":      "string",
		"maxLength": planning.MonthlyCloseMaxNotesBytes,
	}
	fields["actorEntityId"] = closeAutonomousRef("ProvID")
	fields["sourceDocId"] = closeAutonomousRef("ProvID")
	fields["proposalId"] = closeAutonomousRef("ProvID")
	fields["evidenceRefIds"] = closeAutonomousRef("RefList")
	fields["sourceAuthorityRank"] = schema{
		"type":    "integer",
		"minimum": 1,
	}
	fields["supportingEvidenceRefs"] = closeAutonomousRef("RefList")
	fields["standingAuth"] = standingAuthContextSchema()
}

// buildCompactMonthlyCloseSummaryDefs populates compact, $ref-deduplicated
// Draft 2020-12 definitions shared by monthly-close-summary and
// run-autonomous-cycle result schemas so both stay well under the 25,000-byte
// compact ceiling enforced by scripts/check-schema-codegen.py.
func buildCompactMonthlyCloseSummaryDefs() schema {
	ref := closeAutonomousRef
	defs := schema{
		"USD":    planwire.USDSchema(),
		"PosUSD": nonNegativeUSDSchema(),
		"Bal": schema{
			"oneOf": []schema{
				objectSchema(schema{"status": schema{"const": "unknown"}}, "status"),
				objectSchema(schema{"status": schema{"const": "known"}, "value": ref("USD")}, "status", "value"),
			},
		},
		"Date":   sharedCivilDateSchema(),
		"Month":  closeMonthSchema(),
		"SHA256": sharedSHA256HexSchema(),
		"Str":    sharedNonBlankStringSchema(),
		"Rev":    sharedCounterRevisionSchema(),
		"Uint":   sharedNonNegativeIntSchema(),
		"RuleCount": schema{
			"type":    "integer",
			"minimum": 0,
			"maximum": planning.MandateRuleCount,
		},
		"DateRange": objectSchema(schema{
			"from":    ref("Date"),
			"through": ref("Date"),
		}, "from", "through"),
		"Sleeve":      closeBalanceSheetSleeveIDSchema(),
		"DeadlineCat": closeDeadlineCategorySchema(),
		"AuthDec":     schema{"type": "string", "enum": standingAuthDecisionEnum},
		"TargetRef":   sourcesTargetRefSchema(""),
		"StrList": schema{
			"type":  "array",
			"items": ref("Str"),
		},
		"CloseSLO": objectSchema(schema{
			"policyRevision":       ref("Rev"),
			"reportingTimezone":    ref("Str"),
			"earliestEligibleDate": ref("Date"),
			"targetCloseDate":      ref("Date"),
			"escalationDate":       ref("Date"),
			"sloStatus":            closeSLOStatusSchema(),
			"eligibleToClose":      schema{"type": "boolean"},
			"closedAsOf":           ref("Date"),
		}, "policyRevision", "reportingTimezone", "earliestEligibleDate", "targetCloseDate", "escalationDate", "sloStatus", "eligibleToClose"),
		"SleeveDelta": objectSchema(schema{
			"opening":  ref("USD"),
			"closing":  ref("USD"),
			"delta":    ref("USD"),
			"complete": schema{"type": "boolean"},
		}, "opening", "closing", "delta", "complete"),
		"NetWorthBridge": objectSchema(schema{
			"fromDate":             ref("Date"),
			"toDate":               ref("Date"),
			"fromCloseMonth":       ref("Month"),
			"toCloseMonth":         ref("Month"),
			"currency":             schema{"type": "string", "const": "USD"},
			"complete":             schema{"type": "boolean"},
			"reconciledToCent":     schema{"type": "boolean", "const": true},
			"openingNetWorth":      ref("Bal"),
			"closingNetWorth":      ref("Bal"),
			"netWorthChange":       ref("Bal"),
			"knownOpeningNetWorth": ref("USD"),
			"knownClosingNetWorth": ref("USD"),
			"knownNetWorthChange":  ref("USD"),
			"netCashSavings":       ref("USD"),
			"marketReturn":         ref("USD"),
			"debtPrincipalPaydown": ref("USD"),
			"assetValuationDelta":  ref("USD"),
			"taxesAndFees":         ref("USD"),
			"unexplainedResidual":  ref("USD"),
			"sleeves": objectSchema(schema{
				"cash":        ref("SleeveDelta"),
				"investments": ref("SleeveDelta"),
				"debt":        ref("SleeveDelta"),
				"realEstate":  ref("SleeveDelta"),
				"otherAssets": ref("SleeveDelta"),
			}, "cash", "investments", "debt", "realEstate", "otherAssets"),
			"marketReturnBreakdown": objectSchema(schema{
				"recordedDividends":   ref("USD"),
				"recordedInterest":    ref("USD"),
				"priceAndOtherReturn": ref("USD"),
			}, "recordedDividends", "recordedInterest", "priceAndOtherReturn"),
			"taxesAndFeesBreakdown": objectSchema(schema{
				"cashTaxes":            ref("USD"),
				"cashFees":             ref("USD"),
				"escrowTaxes":          ref("USD"),
				"brokerageCommissions": ref("USD"),
			}, "cashTaxes", "cashFees", "escrowTaxes", "brokerageCommissions"),
			"residualBreakdown": schema{
				"type": "array",
				"items": objectSchema(schema{
					"sleeve": schema{
						"type": "string",
						"enum": []string{
							planning.NetWorthBridgeResidualSleeveCash,
							planning.NetWorthBridgeResidualSleeveInvestments,
							planning.NetWorthBridgeResidualSleeveDebt,
							planning.NetWorthBridgeResidualSleeveAssets,
							planning.NetWorthBridgeResidualSleeveFX,
						},
					},
					"amount": ref("USD"),
					"reason": ref("Str"),
					"detail": schema{"type": "string"},
				}, "sleeve", "amount", "reason"),
			},
			"missingInputs": ref("StrList"),
		},
			"fromDate", "toDate", "currency", "complete", "reconciledToCent",
			"openingNetWorth", "closingNetWorth", "netWorthChange",
			"knownOpeningNetWorth", "knownClosingNetWorth", "knownNetWorthChange",
			"netCashSavings", "marketReturn", "debtPrincipalPaydown",
			"assetValuationDelta", "taxesAndFees", "unexplainedResidual",
			"sleeves", "marketReturnBreakdown", "taxesAndFeesBreakdown",
			"residualBreakdown", "missingInputs",
		),
		"BudgetMonth": objectSchema(schema{
			"coverage": objectSchema(schema{
				"from":      ref("Date"),
				"through":   ref("Date"),
				"opening":   ref("USD"),
				"closing":   ref("USD"),
				"income":    ref("USD"),
				"expenses":  ref("USD"),
				"transfers": ref("USD"),
				"netChange": ref("USD"),
			}, "from", "through", "opening", "closing", "income", "expenses", "transfers", "netChange"),
			"closingSource": schema{"type": "string", "enum": []string{"unknown", "projected", "reconciled"}},
			"reconciliation": objectSchema(schema{
				"revision":           ref("Str"),
				"originalProjection": ref("USD"),
				"actual":             ref("USD"),
				"variance":           ref("USD"),
			}, "originalProjection", "actual", "variance"),
			"transfers": ref("USD"),
			"month":     ref("Month"),
			"opening":   ref("Bal"),
			"closing":   ref("Bal"),
			"income":    ref("USD"),
			"expenses":  ref("USD"),
			"netChange": ref("USD"),
		}, "closingSource", "transfers", "month", "opening", "closing", "income", "expenses", "netChange"),
		"MandateSummary": objectSchema(schema{
			"asOf":            ref("Date"),
			"mandateRevision": ref("Rev"),
			"overallStatus":   mandateOverallStatusSchema(),
			"complete":        schema{"type": "boolean"},
			"summary": objectSchema(schema{
				"totalRules":          schema{"type": "integer", "const": planning.MandateRuleCount},
				"passCount":           ref("RuleCount"),
				"warnCount":           ref("RuleCount"),
				"breachCount":         ref("RuleCount"),
				"incompleteCount":     ref("RuleCount"),
				"notApplicableCount":  ref("RuleCount"),
				"materialBreachCount": ref("RuleCount"),
				"materialWarnCount":   ref("RuleCount"),
			}, "totalRules", "passCount", "warnCount", "breachCount", "incompleteCount", "notApplicableCount", "materialBreachCount", "materialWarnCount"),
		}, "asOf", "mandateRevision", "overallStatus", "complete", "summary"),
		"CompletenessSummary": objectSchema(schema{
			"period":             ref("DateRange"),
			"asOf":               ref("Date"),
			"status":             reconciliationCompletenessStatusSchema(),
			"closeReady":         schema{"type": "boolean"},
			"strictReconciled":   schema{"type": "boolean"},
			"openBlockingCount":  ref("Uint"),
			"authorizedCount":    ref("Uint"),
			"pendingSettlements": ref("Uint"),
			"missingCoverageRefs": schema{
				"type":  "array",
				"items": ref("TargetRef"),
			},
		}, "period", "asOf", "status", "closeReady", "strictReconciled", "openBlockingCount", "authorizedCount", "pendingSettlements", "missingCoverageRefs"),
		"DeadlineItem": objectSchema(schema{
			"id":            ref("Str"),
			"category":      ref("DeadlineCat"),
			"subtype":       ref("Str"),
			"dueDate":       ref("Date"),
			"statutoryDate": ref("Date"),
			"status": schema{
				"type": "string",
				"enum": []string{
					planning.DeadlineStatusOverdue,
					planning.DeadlineStatusDueToday,
					planning.DeadlineStatusUpcoming,
				},
			},
			"severity": schema{
				"type": "string",
				"enum": []string{
					planning.DeadlineSeverityCritical,
					planning.DeadlineSeverityWarning,
					planning.DeadlineSeverityInfo,
				},
			},
			"title":           ref("Str"),
			"description":     ref("Str"),
			"amount":          ref("Bal"),
			"paidAmount":      ref("PosUSD"),
			"remainingAmount": ref("PosUSD"),
			"paymentStatus": schema{
				"type": "string",
				"enum": []string{
					planning.DeadlinePaymentStatusUnpaid,
					planning.DeadlinePaymentStatusPartial,
					planning.DeadlinePaymentStatusPaid,
					planning.DeadlinePaymentStatusRecordedTargetUnknown,
				},
			},
			"projected": schema{"type": "boolean"},
			"source":    ref("Str"),
			"sourceId":  ref("Str"),
			"owner":     ref("Str"),
			"authority": ref("Str"),
			"taxYear":   schema{"type": "integer", "minimum": 1899, "maximum": 2200},
		}, "id", "category", "dueDate", "status", "severity", "title", "amount"),
		"Deadlines": objectSchema(schema{
			"from":          ref("Date"),
			"through":       ref("Date"),
			"asOf":          ref("Date"),
			"complete":      schema{"type": "boolean"},
			"count":         ref("Uint"),
			"overdueCount":  ref("Uint"),
			"criticalCount": ref("Uint"),
			"countsByCategory": schema{
				"type": "array",
				"items": objectSchema(schema{
					"category": ref("DeadlineCat"),
					"count":    ref("Uint"),
				}, "category", "count"),
			},
			"deadlines": schema{
				"type":  "array",
				"items": ref("DeadlineItem"),
			},
			"missingInputs": ref("StrList"),
		}, "from", "through", "asOf", "complete", "count", "overdueCount", "criticalCount", "countsByCategory", "deadlines", "missingInputs"),
		"ExceptionState": objectSchema(schema{
			"fingerprint":  ref("Str"),
			"status":       schema{"type": "string", "enum": []string{"open", "acknowledged", "snoozed", "resolved"}},
			"snoozedUntil": ref("Date"),
			"note":         schema{"type": "string"},
			"updatedBy":    ref("Str"),
			"financial": objectSchema(schema{
				"category":        ref("Str"),
				"domain":          ref("Str"),
				"severity":        schema{"type": "string", "enum": []string{"info", "warning", "blocking"}},
				"closeBlocking":   schema{"type": "boolean"},
				"financialImpact": ref("USD"),
				"period":          ref("DateRange"),
				"affectedTargets": schema{"type": "array", "items": ref("TargetRef")},
				"evidenceSummary": schema{"type": "string"},
				"sourceRule":      ref("Str"),
				"autoResolved":    schema{"type": "boolean"},
				"resolvedReason":  schema{"type": "string"},
			}, "category", "domain", "severity", "closeBlocking", "period", "affectedTargets", "evidenceSummary", "sourceRule"),
		}, "fingerprint", "status"),
		"BSSleeve": objectSchema(schema{
			"knownTotal":   ref("USD"),
			"total":        ref("Bal"),
			"accountCount": ref("Uint"),
			"missingCount": ref("Uint"),
			"complete":     schema{"type": "boolean"},
		}, "knownTotal", "total", "accountCount", "missingCount", "complete"),
		"BalanceSheet": objectSchema(schema{
			"asOf":             ref("Date"),
			"currency":         schema{"type": "string", "const": "USD"},
			"complete":         schema{"type": "boolean"},
			"knownAssets":      ref("PosUSD"),
			"knownLiabilities": ref("PosUSD"),
			"knownNetWorth":    ref("USD"),
			"netWorth":         ref("Bal"),
			"cash":             ref("BSSleeve"),
			"investments":      ref("BSSleeve"),
			"debt":             ref("BSSleeve"),
			"realEstate":       ref("BSSleeve"),
			"otherAssets":      ref("BSSleeve"),
			"accounts": schema{
				"type": "array",
				"items": objectSchema(schema{
					"sleeve":        ref("Sleeve"),
					"source":        ref("Str"),
					"id":            ref("Str"),
					"date":          ref("Date"),
					"native":        closeCurrencyAmountSchema(),
					"value":         ref("Bal"),
					"missingReason": ref("Str"),
				}, "sleeve", "source", "id", "value"),
			},
			"missingValuationRefs": ref("StrList"),
		}, "asOf", "currency", "complete", "knownAssets", "knownLiabilities", "knownNetWorth", "netWorth", "cash", "investments", "debt", "realEstate", "otherAssets", "accounts", "missingValuationRefs"),
		"GateResult": objectSchema(schema{
			"code":     closeGateCodeSchema(),
			"blocking": schema{"type": "boolean"},
			"status":   closeGateStatusSchema(),
			"message":  ref("Str"),
			"details":  ref("StrList"),
		}, "code", "blocking", "status", "message"),
		"RestatImpact": objectSchema(schema{
			"month":                    ref("Month"),
			"priorRevision":            ref("Rev"),
			"nextRevision":             ref("Rev"),
			"priorSnapshotDigest":      ref("SHA256"),
			"changedSinceClose":        schema{"type": "boolean"},
			"changedDomainsSinceClose": ref("StrList"),
			"priorNetWorth":            ref("Bal"),
			"recomputedNetWorth":       ref("Bal"),
			"netWorthDelta":            ref("Bal"),
			"grossAccountDelta":        ref("Bal"),
			"accountDeltas": schema{
				"type": "array",
				"items": objectSchema(schema{
					"sleeve":          ref("Sleeve"),
					"source":          ref("Str"),
					"id":              ref("Str"),
					"priorValue":      ref("Bal"),
					"recomputedValue": ref("Bal"),
					"delta":           ref("Bal"),
				}, "sleeve", "source", "id", "priorValue", "recomputedValue", "delta"),
			},
			"canRestate": schema{"type": "boolean"},
			"blockers":   ref("StrList"),
			"gates": schema{
				"type":     "array",
				"minItems": planning.MonthlyCloseGateCount,
				"maxItems": planning.MonthlyCloseGateCountWithCompleteness,
				"items":    ref("GateResult"),
			},
			"priorBalanceSheet":      ref("BalanceSheet"),
			"recomputedBalanceSheet": ref("BalanceSheet"),
		},
			"month", "priorRevision", "nextRevision", "priorSnapshotDigest",
			"changedSinceClose", "changedDomainsSinceClose",
			"priorNetWorth", "recomputedNetWorth", "netWorthDelta", "grossAccountDelta",
			"accountDeltas", "canRestate", "blockers", "gates",
			"priorBalanceSheet", "recomputedBalanceSheet",
		),
		"AuthResult": objectSchema(schema{
			"decision":                  ref("AuthDec"),
			"grantId":                   ref("Str"),
			"policyVersion":             ref("Rev"),
			"policyDigest":              ref("SHA256"),
			"evidenceDigest":            ref("SHA256"),
			"resolvedAsOf":              ref("Date"),
			"resolvedReportingTimezone": ref("Str"),
			"reasonCodes":               ref("StrList"),
			"singleOpImpact":            ref("Bal"),
			"singleOpLimit":             ref("USD"),
			"cumulativePeriodKey":       ref("Str"),
			"cumulativePeriodLimit":     ref("USD"),
			"priorCumulativeUsed":       ref("USD"),
			"projectedCumulativeUsed":   ref("Bal"),
			"trustBoundaryNotice":       ref("Str"),
		}, "decision", "evidenceDigest", "resolvedAsOf", "resolvedReportingTimezone", "reasonCodes", "singleOpImpact", "priorCumulativeUsed", "projectedCumulativeUsed", "trustBoundaryNotice"),
		"PreviewRestatement": objectSchema(schema{
			"month":                      ref("Month"),
			"resolvedAsOf":               ref("Date"),
			"resolvedReportingTimezone":  ref("Str"),
			"currentSnapshotDigest":      ref("SHA256"),
			"householdStateDigest":       ref("SHA256"),
			"needsRestatement":           schema{"type": "boolean"},
			"canRestate":                 schema{"type": "boolean"},
			"cascadeSubsequent":          schema{"type": "boolean"},
			"blockers":                   ref("StrList"),
			"target":                     ref("RestatImpact"),
			"affectedSubsequent":         schema{"type": "array", "items": ref("RestatImpact")},
			"aggregateMaterialityImpact": ref("Bal"),
			"authorization":              ref("AuthResult"),
		},
			"month", "resolvedAsOf", "resolvedReportingTimezone",
			"currentSnapshotDigest", "householdStateDigest",
			"needsRestatement", "canRestate", "cascadeSubsequent",
			"blockers", "target", "affectedSubsequent", "aggregateMaterialityImpact",
		),
	}
	return defs
}

func compactMonthlyCloseSummaryProperties() schema {
	ref := closeAutonomousRef
	return schema{
		"month":                     ref("Month"),
		"monthStart":                ref("Date"),
		"monthEnd":                  ref("Date"),
		"resolvedAsOf":              ref("Date"),
		"resolvedReportingTimezone": ref("Str"),
		"snapshotDigest":            ref("SHA256"),
		"closeStatus":               closeMonthlyStatusSchema(),
		"closeRevision":             ref("Rev"),
		"changedSinceClose":         schema{"type": "boolean"},
		"changedDomainsSinceClose":  ref("StrList"),
		"closeSlo":                  ref("CloseSLO"),
		"openingNetWorth":           ref("Bal"),
		"closingNetWorth":           ref("Bal"),
		"netWorthBridge":            ref("NetWorthBridge"),
		"budgetStatus":              ref("BudgetMonth"),
		"mandateSummary":            ref("MandateSummary"),
		"completenessSummary":       ref("CompletenessSummary"),
		"deadlines":                 ref("Deadlines"),
		"openExceptions":            schema{"type": "array", "items": ref("ExceptionState")},
		"restatementPreview":        ref("PreviewRestatement"),
		"actionRequired":            schema{"type": "boolean"},
		"actionReasons": schema{
			"type": "array",
			"items": schema{
				"type": "string",
				"enum": planning.CanonicalMonthlyCloseActionReasons(),
			},
		},
	}
}

var monthlyCloseSummaryRequiredFields = []string{
	"month", "monthStart", "monthEnd", "resolvedAsOf", "resolvedReportingTimezone",
	"snapshotDigest", "closeStatus", "changedSinceClose", "changedDomainsSinceClose",
	"openingNetWorth", "closingNetWorth", "netWorthBridge", "budgetStatus",
	"deadlines", "openExceptions", "actionRequired", "actionReasons",
}

func refineMonthlyCloseSummaryResult(root schema) {
	root["$defs"] = buildCompactMonthlyCloseSummaryDefs()
	root["properties"] = compactMonthlyCloseSummaryProperties()
	root["required"] = monthlyCloseSummaryRequiredFields
}

func refineRunAutonomousCycleResult(root schema) {
	ref := closeAutonomousRef
	defs := buildCompactMonthlyCloseSummaryDefs()
	defs["Stage"] = schema{"type": "string", "enum": planning.CanonicalAutonomousCycleStages()}
	defs["AuthClass"] = schema{"type": "string", "enum": standingAuthClassEnum}
	defs["Summary"] = objectSchema(compactMonthlyCloseSummaryProperties(), monthlyCloseSummaryRequiredFields...)
	defs["StepReceipt"] = objectSchema(schema{
		"stage":                 ref("Stage"),
		"status":                schema{"type": "string", "enum": planning.CanonicalAutonomousCycleStepStatuses()},
		"mutated":               schema{"type": "boolean"},
		"operationClasses":      schema{"type": "array", "items": ref("AuthClass")},
		"authorizationDecision": ref("AuthDec"),
		"reasonCodes":           ref("StrList"),
		"blockers":              ref("StrList"),
		"materialityImpact":     ref("Bal"),
		"usageIds":              ref("StrList"),
		"closeRevision":         ref("Rev"),
		"cascadedMonths":        schema{"type": "array", "items": ref("Month")},
		"message":               ref("Str"),
	}, "stage", "status", "mutated", "message")
	defs["Escalation"] = objectSchema(schema{
		"stage":                 ref("Stage"),
		"code":                  ref("Str"),
		"severity":              schema{"type": "string", "enum": []string{planning.AutonomousCycleEscalationSeverityBlocking, planning.AutonomousCycleEscalationSeverityWarning}},
		"operationClass":        ref("AuthClass"),
		"authorizationDecision": ref("AuthDec"),
		"reasonCodes":           ref("StrList"),
		"message":               ref("Str"),
	}, "stage", "code", "severity", "message")

	root["$defs"] = defs
	root["properties"] = schema{
		"month":                     ref("Month"),
		"dryRun":                    schema{"type": "boolean"},
		"resolvedAsOf":              ref("Date"),
		"resolvedReportingTimezone": ref("Str"),
		"authEvalDate":              ref("Date"),
		"periodKey":                 ref("Str"),
		"writesPerformed":           schema{"type": "boolean"},
		"totalMaterialityConsumed":  ref("PosUSD"),
		"steps":                     schema{"type": "array", "items": ref("StepReceipt")},
		"escalations":               schema{"type": "array", "items": ref("Escalation")},
		"actionRequired":            schema{"type": "boolean"},
		"summary":                   ref("Summary"),
		"trustBoundaryNotice":       ref("Str"),
	}
	root["required"] = []string{
		"month", "dryRun", "resolvedAsOf", "resolvedReportingTimezone",
		"writesPerformed", "totalMaterialityConsumed", "steps",
		"escalations", "actionRequired", "summary", "trustBoundaryNotice",
	}
}
