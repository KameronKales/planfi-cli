package cli

import (
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	for _, name := range []string{
		"save-baseline-plan",
		"get-baseline-plan",
		"list-baseline-plan-revisions",
		"archive-baseline-plan",
		"evaluate-baseline-plan",
		"evaluate-goal-feasibility",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			goalsPlanContractSchema(root, opName, request)
		})
	}
}

func baselinePlanStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.BaselinePlanStatusActive),
			string(planning.BaselinePlanStatusArchived),
		},
	}
}

func baselineBudgetCashModeSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.BaselineBudgetCashModeLive),
			string(planning.BaselineBudgetCashModeLatestMonthlyClose),
			string(planning.BaselineBudgetCashModeNone),
		},
	}
}

func baselineCashFlowSourceModeSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.BaselineCashFlowSourceBudgetRecurring),
			string(planning.BaselineCashFlowSourceAssumptionOnly),
		},
	}
}

func baselineObservedFlowSourceSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.BaselineFlowSourceObservedBudget),
			string(planning.BaselineFlowSourceAssumed),
			string(planning.BaselineFlowSourceUnknown),
		},
	}
}

func baselineCompletenessSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.BaselineCompletenessComplete),
			string(planning.BaselineCompletenessPartial),
		},
	}
}

func baselineDiagnosticCodeSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.BaselineDiagnosticStaleAssumptions),
			string(planning.BaselineDiagnosticMissingAssumption),
			string(planning.BaselineDiagnosticStaleObservation),
			string(planning.BaselineDiagnosticMissingObservation),
		},
	}
}

func baselineDiagnosticSeveritySchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.BaselineDiagnosticSeverityWarning),
			string(planning.BaselineDiagnosticSeverityError),
			string(planning.BaselineDiagnosticSeverityInfo),
		},
	}
}

func baselineReturnBpsSchema() schema {
	return schema{
		"type":    "integer",
		"minimum": planning.BaselinePlanMinReturnBps,
		"maximum": planning.BaselinePlanMaxReturnBps,
	}
}

func baselineReturnAssumptionsSchema() schema {
	return objectSchema(schema{
		"cashBps":                   baselineReturnBpsSchema(),
		"taxableBrokerageBps":       baselineReturnBpsSchema(),
		"taxDeferredBps":            baselineReturnBpsSchema(),
		"taxFreeRothBps":            baselineReturnBpsSchema(),
		"education529Bps":           baselineReturnBpsSchema(),
		"realEstateAppreciationBps": baselineReturnBpsSchema(),
	})
}

func baselineObservationBindingsSchema() schema {
	return objectSchema(schema{
		"scenarioId": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.BaselinePlanMaxLinkIDBytes,
			"pattern":   sharedTrimmedSingleLinePattern,
		},
		"budgetCashMode":                  baselineBudgetCashModeSchema(),
		"bindAllActiveInvestmentAccounts": schema{"type": "boolean"},
		"investmentAccountIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedTrimmedSingleLineSchema(),
		},
		"bindAllActiveLoans": schema{"type": "boolean"},
		"lenderLoanIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedTrimmedSingleLineSchema(),
		},
		"bindAllActiveProperties": schema{"type": "boolean"},
		"realEstatePropertyIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedTrimmedSingleLineSchema(),
		},
		"bindAllActiveOtherAssets": schema{"type": "boolean"},
		"otherAssetIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedTrimmedSingleLineSchema(),
		},
		"bindAllActiveGoals": schema{"type": "boolean"},
		"goalIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedCanonicalIDSchema(),
		},
		"bindAllPlannedLifeEvents": schema{"type": "boolean"},
		"lifeEventIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedCanonicalIDSchema(),
		},
		"incomeSource":  baselineCashFlowSourceModeSchema(),
		"expenseSource": baselineCashFlowSourceModeSchema(),
	}, "budgetCashMode", "incomeSource", "expenseSource")
}

func baselinePlanAssumptionsSchema(forRequest bool) schema {
	required := []string{"assumptionsReviewedAt", "horizonMonths"}
	if !forRequest {
		required = append(required, "maxAssumptionAgeDays", "maxObservationAgeDays", "expectedReturnsBps")
	}
	return objectSchema(schema{
		"assumptionsReviewedAt": sharedCivilDateSchema(),
		"maxAssumptionAgeDays": schema{
			"type":    "integer",
			"minimum": 1,
			"maximum": planning.BaselinePlanMaxAssumptionAgeDays,
		},
		"maxObservationAgeDays": schema{
			"type":    "integer",
			"minimum": 1,
			"maximum": planning.BaselinePlanMaxObservationAgeDays,
		},
		"horizonMonths": schema{
			"type":    "integer",
			"minimum": 1,
			"maximum": planning.BaselinePlanMaxHorizonMonths,
		},
		"inflationBps": schema{
			"type":    "integer",
			"minimum": planning.BaselinePlanMinInflationBps,
			"maximum": planning.BaselinePlanMaxInflationBps,
		},
		"expectedReturnsBps":            baselineReturnAssumptionsSchema(),
		"assumedMonthlyIncome":          nonNegativeUSDSchema(),
		"assumedMonthlyExpenses":        nonNegativeUSDSchema(),
		"assumedMonthlyDebtService":     nonNegativeUSDSchema(),
		"assumedMonthlySavingsCapacity": planwire.USDSchema(),
		"effectiveTaxRateBps": schema{
			"type":    "integer",
			"minimum": 0,
			"maximum": planning.BaselinePlanMaxEffectiveTaxRateBps,
		},
		"filingStatus": lifeEventFilingStatusSchema(),
	}, required...)
}

func baselinePlanPayloadSchema(forRequest bool) schema {
	return objectSchema(schema{
		"id":          sharedCanonicalIDSchema(),
		"name":        sharedNonBlankTextSchema(planning.BaselinePlanMaxNameBytes),
		"status":      baselinePlanStatusSchema(),
		"bindings":    baselineObservationBindingsSchema(),
		"assumptions": baselinePlanAssumptionsSchema(forRequest),
		"notes": schema{
			"type":      "string",
			"maxLength": planning.BaselinePlanMaxNotesBytes,
		},
	}, "id", "name", "status", "bindings", "assumptions")
}

func baselineObservedCashFlowLineSchema() schema {
	return objectSchema(schema{
		"amount": closeBalanceSchema(),
		"source": baselineObservedFlowSourceSchema(),
	}, "amount", "source")
}

func baselineObservedCashFlowSchema() schema {
	return objectSchema(schema{
		"monthlyIncome":                   baselineObservedCashFlowLineSchema(),
		"monthlyExpenses":                 baselineObservedCashFlowLineSchema(),
		"monthlyDebtService":              baselineObservedCashFlowLineSchema(),
		"availableMonthlySavingsCapacity": baselineObservedCashFlowLineSchema(),
	}, "monthlyIncome", "monthlyExpenses", "monthlyDebtService", "availableMonthlySavingsCapacity")
}

func baselineDiagnosticSchema() schema {
	return objectSchema(schema{
		"code":       baselineDiagnosticCodeSchema(),
		"severity":   baselineDiagnosticSeveritySchema(),
		"subjectRef": sharedNonBlankStringSchema(),
		"message":    sharedNonBlankStringSchema(),
	}, "code", "severity", "subjectRef", "message")
}

func baselinePrefixedSHA256Schema() schema {
	return schema{
		"type":      "string",
		"minLength": 71,
		"maxLength": 71,
		"pattern":   `^sha256:[0-9a-f]{64}$`,
	}
}

func baselineBoundRevisionSchema() schema {
	return objectSchema(schema{
		"domain": sharedNonBlankStringSchema(),
		"id":     sharedNonBlankStringSchema(),
		"revision": schema{
			"type":    "string",
			"pattern": `^(0|[1-9][0-9]*)$`,
		},
		"asOf": sharedCivilDateSchema(),
	}, "domain", "id", "revision")
}

func goalSensitivitySpecSchema() schema {
	knownBalance := objectSchema(schema{
		"status": schema{"const": "known"},
		"value":  planwire.USDSchema(),
	}, "status", "value")
	return objectSchema(schema{
		"returnDeltaBps": schema{
			"type":    "integer",
			"minimum": planning.GoalSensitivityMinReturnDeltaBps,
			"maximum": planning.GoalSensitivityMaxReturnDeltaBps,
		},
		"inflationDeltaBps": schema{
			"type":    "integer",
			"minimum": planning.GoalSensitivityMinInflationDeltaBps,
			"maximum": planning.GoalSensitivityMaxInflationDeltaBps,
		},
		"monthlySavingsDelta": knownBalance,
	})
}

func goalFeasibilityStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.GoalFeasibilityStatusUnassessed),
			string(planning.GoalFeasibilityStatusFunded),
			string(planning.GoalFeasibilityStatusOnTrack),
			string(planning.GoalFeasibilityStatusAtRisk),
			string(planning.GoalFeasibilityStatusShortfall),
		},
	}
}

func goalConflictKindSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.GoalConflictOverallocatedFundingSource),
			string(planning.GoalConflictSavingsCapacityDeficit),
			string(planning.GoalConflictDependencyShortfall),
		},
	}
}

func goalConflictSeveritySchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.GoalConflictSeverityWarning),
			string(planning.GoalConflictSeverityError),
		},
	}
}

func goalSourceProjectionSchema() schema {
	return objectSchema(schema{
		"sourceKind": schema{
			"type": "string",
			"enum": []string{
				planning.GoalFundingSourceInvestmentAccount,
				planning.GoalFundingSourceBudgetCash,
				planning.GoalFundingSourceEnvelope,
				planning.GoalFundingSourceSinkingFundBill,
				planning.GoalFundingSourceRealEstateEquity,
				planning.GoalFundingSourceOtherAsset,
				planning.GoalFundingSourceDedicatedCashOverride,
				"manual_progress_override",
			},
		},
		"sourceRef": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.HouseholdGoalMaxSourceRefBytes,
			"pattern":   sharedTrimmedSingleLinePattern,
		},
		"requestedAllocationBps": schema{
			"type":    "integer",
			"minimum": planning.HouseholdGoalMinAllocationBps,
			"maximum": planning.HouseholdGoalMaxAllocationBps,
		},
		"effectiveAllocationBps": schema{
			"type":    "integer",
			"minimum": 0,
			"maximum": planning.HouseholdGoalMaxAllocationBps,
		},
		"plannedMonthlyContribution": nonNegativeUSDSchema(),
		"annualReturnBps":            schema{"type": "integer"},
		"openingBalance":             planwire.USDSchema(),
		"totalContributions":         planwire.USDSchema(),
		"totalInterest":              planwire.USDSchema(),
		"endingBalance":              planwire.USDSchema(),
	}, "effectiveAllocationBps", "openingBalance", "totalContributions", "totalInterest", "endingBalance")
}

func goalRecurringLedgerEntrySchema() schema {
	return objectSchema(schema{
		"index":            schema{"type": "integer", "minimum": 0},
		"month":            schema{"type": "integer", "minimum": 0},
		"due":              planwire.USDSchema(),
		"paid":             planwire.USDSchema(),
		"shortfall":        planwire.USDSchema(),
		"remainingBalance": planwire.USDSchema(),
	}, "index", "month", "due", "paid", "shortfall", "remainingBalance")
}

func goalResolutionOptionsSchema() schema {
	return objectSchema(schema{
		"amountFlexibility": schema{
			"type": "string",
			"enum": []string{
				planning.GoalAmountFlexibilityFixed,
				planning.GoalAmountFlexibilityFlexible,
				planning.GoalAmountFlexibilityDiscretionary,
			},
		},
		"minAcceptableAmount":      nonNegativeUSDSchema(),
		"meetsMinAcceptableAmount": schema{"type": "boolean"},
		"timingFlexibility": schema{
			"type": "string",
			"enum": []string{
				planning.GoalTimingFlexibilityFixed,
				planning.GoalTimingFlexibilityFlexibleMonths,
				planning.GoalTimingFlexibilityFlexibleYears,
			},
		},
		"maxDelayMonths": schema{
			"type":    "integer",
			"minimum": 0,
			"maximum": planning.HouseholdGoalMaxDelayMonths,
		},
		"minDelayMonthsToFund":          schema{"type": "integer", "minimum": 0},
		"canCloseWithSpareCapacity":     schema{"type": "boolean"},
		"allocatedSpareCapacityMonthly": closeBalanceSchema(),
	}, "amountFlexibility", "meetsMinAcceptableAmount", "timingFlexibility", "maxDelayMonths", "canCloseWithSpareCapacity", "allocatedSpareCapacityMonthly")
}

func goalBaselineSummarySchema() schema {
	return objectSchema(schema{
		"availableMonthlySavingsCapacity": closeBalanceSchema(),
		"totalPlannedMonthly":             planwire.USDSchema(),
		"totalRequiredMonthly":            planwire.USDSchema(),
		"monthlyCapacityShortfall":        closeBalanceSchema(),
		"assumptionsStale":                schema{"type": "boolean"},
		"assumptionsDigest":               baselinePrefixedSHA256Schema(),
		"diagnostics": schema{
			"type":  "array",
			"items": baselineDiagnosticSchema(),
		},
	}, "availableMonthlySavingsCapacity", "totalPlannedMonthly", "totalRequiredMonthly", "monthlyCapacityShortfall", "assumptionsStale", "diagnostics")
}

func goalFeasibilityItemSchema() schema {
	return objectSchema(schema{
		"goalId":   sharedCanonicalIDSchema(),
		"name":     sharedNonBlankTextSchema(planning.HouseholdGoalMaxNameBytes),
		"category": goalsCategorySchema(),
		"priority": goalsPrioritySchema(),
		"priorityRank": schema{
			"type":    "integer",
			"minimum": 1,
			"maximum": planning.HouseholdGoalMaxPriorityRank,
		},
		"cadence":                    goalsCadenceSchema(),
		"status":                     goalFeasibilityStatusSchema(),
		"monthsToTarget":             schema{"type": "integer", "minimum": 0},
		"nominalTarget":              closeBalanceSchema(),
		"currentFunded":              closeBalanceSchema(),
		"projectedFunded":            closeBalanceSchema(),
		"expectedShortfall":          closeBalanceSchema(),
		"requiredImmediateLumpSum":   closeBalanceSchema(),
		"requiredIncrementalMonthly": closeBalanceSchema(),
		"sourceProjections": schema{
			"type":  "array",
			"items": goalSourceProjectionSchema(),
		},
		"recurringOccurrences": schema{
			"type":  "array",
			"items": goalRecurringLedgerEntrySchema(),
		},
		"resolutionOptions": goalResolutionOptionsSchema(),
		"missingInputs": schema{
			"type":  "array",
			"items": sharedNonBlankStringSchema(),
		},
	}, "goalId", "name", "category", "priority", "cadence", "status", "nominalTarget", "currentFunded", "projectedFunded", "expectedShortfall", "requiredImmediateLumpSum", "requiredIncrementalMonthly", "sourceProjections", "resolutionOptions", "missingInputs")
}

func goalConflictSchema() schema {
	return objectSchema(schema{
		"kind":        goalConflictKindSchema(),
		"severity":    goalConflictSeveritySchema(),
		"resourceKey": sharedNonBlankStringSchema(),
		"goalIds": schema{
			"type":  "array",
			"items": sharedCanonicalIDSchema(),
		},
		"allocatedBps":             schema{"type": "integer", "minimum": 1},
		"excessBps":                schema{"type": "integer", "minimum": 1},
		"monthlyCapacityShortfall": closeBalanceSchema(),
		"message":                  sharedNonBlankStringSchema(),
	}, "kind", "severity", "resourceKey", "goalIds", "message")
}

func goalFeasibilityShiftSchema() schema {
	return objectSchema(schema{
		"goalId":                           sharedCanonicalIDSchema(),
		"statusBefore":                     goalFeasibilityStatusSchema(),
		"statusAfter":                      goalFeasibilityStatusSchema(),
		"projectedFundedBefore":            closeBalanceSchema(),
		"projectedFundedAfter":             closeBalanceSchema(),
		"shortfallBefore":                  closeBalanceSchema(),
		"shortfallAfter":                   closeBalanceSchema(),
		"shortfallDelta":                   closeBalanceSchema(),
		"requiredIncrementalMonthlyBefore": closeBalanceSchema(),
		"requiredIncrementalMonthlyAfter":  closeBalanceSchema(),
		"requiredIncrementalMonthlyDelta":  closeBalanceSchema(),
		"minDelayMonthsToFundBefore":       schema{"type": "integer", "minimum": 0},
		"minDelayMonthsToFundAfter":        schema{"type": "integer", "minimum": 0},
	}, "goalId", "statusBefore", "statusAfter", "projectedFundedBefore", "projectedFundedAfter", "shortfallBefore", "shortfallAfter", "shortfallDelta", "requiredIncrementalMonthlyBefore", "requiredIncrementalMonthlyAfter", "requiredIncrementalMonthlyDelta")
}

func goalLifeEventImpactSchema() schema {
	return objectSchema(schema{
		"hypotheticalLifeEventIds": schema{
			"type":  "array",
			"items": sharedCanonicalIDSchema(),
		},
		"completeness": baselineCompletenessSchema(),
		"missingInputs": schema{
			"type":  "array",
			"items": sharedNonBlankStringSchema(),
		},
		"monthlyCapacityBefore":          closeBalanceSchema(),
		"monthlyCapacityAfter":           closeBalanceSchema(),
		"monthlyCapacityDelta":           closeBalanceSchema(),
		"monthlyCapacityShortfallBefore": closeBalanceSchema(),
		"monthlyCapacityShortfallAfter":  closeBalanceSchema(),
		"totalRequiredMonthlyBefore":     planwire.USDSchema(),
		"totalRequiredMonthlyAfter":      planwire.USDSchema(),
		"goalShifts": schema{
			"type":  "array",
			"items": goalFeasibilityShiftSchema(),
		},
		"postShockGoals": schema{
			"type":  "array",
			"items": goalFeasibilityItemSchema(),
		},
		"postShockConflicts": schema{
			"type":  "array",
			"items": goalConflictSchema(),
		},
	}, "hypotheticalLifeEventIds", "completeness", "missingInputs", "monthlyCapacityBefore", "monthlyCapacityAfter", "monthlyCapacityDelta", "monthlyCapacityShortfallBefore", "monthlyCapacityShortfallAfter", "totalRequiredMonthlyBefore", "totalRequiredMonthlyAfter", "goalShifts", "postShockGoals", "postShockConflicts")
}

func goalSensitivityResultSchema() schema {
	return objectSchema(schema{
		"spec":                           goalSensitivitySpecSchema(),
		"monthlyCapacityBefore":          closeBalanceSchema(),
		"monthlyCapacityAfter":           closeBalanceSchema(),
		"monthlyCapacityDelta":           closeBalanceSchema(),
		"monthlyCapacityShortfallBefore": closeBalanceSchema(),
		"monthlyCapacityShortfallAfter":  closeBalanceSchema(),
		"totalRequiredMonthlyBefore":     planwire.USDSchema(),
		"totalRequiredMonthlyAfter":      planwire.USDSchema(),
		"goalShifts": schema{
			"type":  "array",
			"items": goalFeasibilityShiftSchema(),
		},
		"revisedGoals": schema{
			"type":  "array",
			"items": goalFeasibilityItemSchema(),
		},
		"revisedConflicts": schema{
			"type":  "array",
			"items": goalConflictSchema(),
		},
	}, "spec", "monthlyCapacityBefore", "monthlyCapacityAfter", "monthlyCapacityDelta", "monthlyCapacityShortfallBefore", "monthlyCapacityShortfallAfter", "totalRequiredMonthlyBefore", "totalRequiredMonthlyAfter", "goalShifts", "revisedGoals", "revisedConflicts")
}

func goalsPlanContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "save-baseline-plan", "get-baseline-plan":
			refineVersionedEnvelopeSchema(root, baselinePlanPayloadSchema(false), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "list-baseline-plan-revisions":
			refineVersionedEnvelopeSchema(root["items"].(schema), baselinePlanPayloadSchema(false), civilDateEnvelopeOptions(""))
		case "archive-baseline-plan":
			refineVersionedEnvelopeSchema(root, baselinePlanPayloadSchema(false), civilDateEnvelopeOptions(string(planning.EnvelopeStatusTombstoned)))
		case "evaluate-baseline-plan":
			fields := root["properties"].(schema)
			if planEnv, ok := fields["plan"].(schema); ok {
				refineVersionedEnvelopeSchema(planEnv, baselinePlanPayloadSchema(false), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
			}
			fields["asOf"] = sharedCivilDateSchema()
			fields["completeness"] = baselineCompletenessSchema()
			fields["assumptionsStale"] = schema{"type": "boolean"}
			fields["assumptionAgeDays"] = schema{"type": "integer"}
			fields["observedBalanceSheet"] = closeBalanceSheetSchema()
			fields["cashFlow"] = baselineObservedCashFlowSchema()
			fields["boundGoalIds"] = schema{
				"type":  "array",
				"items": sharedCanonicalIDSchema(),
			}
			fields["boundLifeEventIds"] = schema{
				"type":  "array",
				"items": sharedCanonicalIDSchema(),
			}
			fields["missingInputs"] = schema{
				"type":  "array",
				"items": sharedNonBlankStringSchema(),
			}
			fields["diagnostics"] = schema{
				"type":  "array",
				"items": baselineDiagnosticSchema(),
			}
			// Preserve the auto-generated forecastReceipt subschema (which references #/$defs/Plan).
			if receiptSchema, ok := fields["receipt"].(schema); ok {
				if receiptProps, ok := receiptSchema["properties"].(schema); ok {
					receiptProps["receiptVersion"] = schema{"type": "integer", "const": planning.BaselinePlanReceiptVersion}
					receiptProps["engineVersion"] = sharedNonBlankStringSchema()
					receiptProps["planId"] = sharedCanonicalIDSchema()
					receiptProps["planRevision"] = sharedCounterRevisionSchema()
					receiptProps["asOf"] = sharedCivilDateSchema()
					receiptProps["householdStateDigest"] = sharedSHA256HexSchema()
					receiptProps["boundRevisions"] = schema{
						"type":  "array",
						"items": baselineBoundRevisionSchema(),
					}
					receiptProps["assumptionsDigest"] = baselinePrefixedSHA256Schema()
					receiptProps["observationsDigest"] = baselinePrefixedSHA256Schema()
					receiptProps["integrityDigest"] = baselinePrefixedSHA256Schema()
				}
			}
		case "evaluate-goal-feasibility":
			fields := root["properties"].(schema)
			fields["asOf"] = sharedCivilDateSchema()
			fields["planId"] = sharedCanonicalIDSchema()
			fields["planRevision"] = sharedCounterRevisionSchema()
			fields["householdStateDigest"] = sharedSHA256HexSchema()
			fields["completeness"] = baselineCompletenessSchema()
			fields["missingInputs"] = schema{
				"type":  "array",
				"items": sharedNonBlankStringSchema(),
			}
			fields["baselineSummary"] = goalBaselineSummarySchema()
			fields["goals"] = schema{
				"type":  "array",
				"items": goalFeasibilityItemSchema(),
			}
			fields["conflicts"] = schema{
				"type":  "array",
				"items": goalConflictSchema(),
			}
			fields["lifeEventImpact"] = goalLifeEventImpactSchema()
			fields["sensitivity"] = goalSensitivityResultSchema()
		}
		return
	}

	fields, _ := root["properties"].(schema)
	switch name {
	case "save-baseline-plan":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["payload"] = baselinePlanPayloadSchema(true)
	case "get-baseline-plan":
		fields["planId"] = sharedCanonicalIDSchema()
		fields["asOf"] = sharedCivilDateSchema()
	case "list-baseline-plan-revisions":
		fields["planId"] = sharedCanonicalIDSchema()
	case "archive-baseline-plan":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["id"] = sharedCanonicalIDSchema()
	case "evaluate-baseline-plan":
		fields["planId"] = sharedCanonicalIDSchema()
		fields["asOf"] = sharedCivilDateSchema()
		fields["realEstateMarketValues"] = closeNetWorthBridgeRealEstateMapSchema()
		fields["symbolPrices"] = schema{
			"type":                 "object",
			"propertyNames":        sharedNonBlankStringSchema(),
			"additionalProperties": positiveUnitPriceSchema(),
		}
		fields["includeForecastReceipt"] = schema{"type": "boolean"}
	case "evaluate-goal-feasibility":
		fields["asOf"] = sharedCivilDateSchema()
		fields["planId"] = sharedCanonicalIDSchema()
		fields["goalIds"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedCanonicalIDSchema(),
		}
		fields["includeLifeEventIds"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedCanonicalIDSchema(),
		}
		fields["hypotheticalLifeEventIds"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedCanonicalIDSchema(),
		}
		fields["assumptionSensitivity"] = goalSensitivitySpecSchema()
		fields["realEstateMarketValues"] = closeNetWorthBridgeRealEstateMapSchema()
		fields["symbolPrices"] = schema{
			"type":                 "object",
			"propertyNames":        sharedNonBlankStringSchema(),
			"additionalProperties": positiveUnitPriceSchema(),
		}
	}
}
