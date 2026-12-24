package cli

import (
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	for _, name := range []string{
		"save-household-goal",
		"get-household-goal",
		"list-household-goals",
		"archive-household-goal",
		"save-life-event",
		"get-life-event",
		"list-life-events",
		"archive-life-event",
		"compose-life-events",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			goalsContractSchema(root, opName, request)
		})
	}
}

func goalsCanonicalIDSchema() schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": 64,
		"pattern":   governanceCanonicalIDPattern,
	}
}

func goalsCategorySchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.GoalCategoryRetirement),
			string(planning.GoalCategoryEducation),
			string(planning.GoalCategoryHomePurchase),
			string(planning.GoalCategoryEmergencyReserve),
			string(planning.GoalCategoryGiftsMultigenerational),
			string(planning.GoalCategoryDebtRepayment),
			string(planning.GoalCategoryFamilySupport),
			string(planning.GoalCategoryDiscretionary),
		},
	}
}

func goalsStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.GoalStatusActive),
			string(planning.GoalStatusCompleted),
			string(planning.GoalStatusDeferred),
			string(planning.GoalStatusCanceled),
			string(planning.GoalStatusSuperseded),
		},
	}
}

func goalsPrioritySchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.GoalPriorityEssential),
			string(planning.GoalPriorityImportant),
			string(planning.GoalPriorityAspirational),
		},
	}
}

func goalsCadenceSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.GoalCadenceOneTime),
			string(planning.GoalCadenceRecurring),
		},
	}
}

func goalsRecurrenceSchema() schema {
	return objectSchema(schema{
		"frequency": schema{
			"type": "string",
			"enum": []string{
				planning.GoalRecurrenceMonthly,
				planning.GoalRecurrenceQuarterly,
				planning.GoalRecurrenceAnnual,
			},
		},
		"occurrenceCount": schema{
			"type":    "integer",
			"minimum": 1,
			"maximum": planning.HouseholdGoalMaxOccurrenceCount,
		},
		"annualInflationBps": schema{
			"type":    "integer",
			"minimum": planning.HouseholdGoalMinAnnualInflationBps,
			"maximum": planning.HouseholdGoalMaxAnnualInflationBps,
		},
	}, "frequency", "occurrenceCount")
}

func goalsDateRangeSchema() schema {
	return objectSchema(schema{
		"earliest": otherAssetCivilDateSchema(),
		"latest":   otherAssetCivilDateSchema(),
	}, "earliest", "latest")
}

func goalsFlexibilitySchema() schema {
	flex := objectSchema(schema{
		"amountFlexibility": schema{
			"type": "string",
			"enum": []string{
				planning.GoalAmountFlexibilityFixed,
				planning.GoalAmountFlexibilityFlexible,
				planning.GoalAmountFlexibilityDiscretionary,
			},
		},
		"minAcceptableAmount": nonNegativeUSDSchema(),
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
	}, "amountFlexibility", "timingFlexibility")
	flex["if"] = schema{
		"required": []string{"timingFlexibility"},
		"properties": schema{
			"timingFlexibility": schema{"const": planning.GoalTimingFlexibilityFixed},
		},
	}
	flex["then"] = schema{
		"properties": schema{
			"maxDelayMonths": schema{"maximum": 0},
		},
	}
	return flex
}

func goalsFundingSourceSchema(forRequest bool) schema {
	required := []string{"sourceKind", "sourceRef", "allocationBps"}
	if forRequest {
		required = []string{"sourceKind", "sourceRef"}
	}
	src := objectSchema(schema{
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
			},
		},
		"sourceRef": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.HouseholdGoalMaxSourceRefBytes,
			"pattern":   ownershipLabelPattern,
		},
		"allocationBps": schema{
			"type":    "integer",
			"minimum": planning.HouseholdGoalMinAllocationBps,
			"maximum": planning.HouseholdGoalMaxAllocationBps,
		},
		"plannedMonthlyContribution": nonNegativeUSDSchema(),
		"expectedAnnualReturnBps": schema{
			"type":    "integer",
			"minimum": planning.HouseholdGoalMinReturnBps,
			"maximum": planning.HouseholdGoalMaxReturnBps,
		},
		"overrideBalance": nonNegativeUSDSchema(),
	}, required...)
	src["allOf"] = []schema{
		{
			"if": schema{
				"required": []string{"sourceKind"},
				"properties": schema{
					"sourceKind": schema{"const": planning.GoalFundingSourceDedicatedCashOverride},
				},
			},
			"then": schema{
				"required": []string{"overrideBalance"},
			},
			"else": schema{
				"properties": schema{
					"overrideBalance": false,
				},
			},
		},
		{
			"if": schema{
				"required": []string{"sourceKind"},
				"properties": schema{
					"sourceKind": schema{"const": planning.GoalFundingSourceBudgetCash},
				},
			},
			"then": schema{
				"properties": schema{
					"sourceRef": schema{"const": planning.HouseholdGoalBudgetCashRef},
				},
			},
		},
	}
	return src
}

func goalsManualProgressSchema() schema {
	return objectSchema(schema{
		"amount": riskBalanceSchema(nonNegativeUSDSchema()),
		"asOf":   otherAssetCivilDateSchema(),
	}, "amount", "asOf")
}

func goalsHouseholdGoalPayloadSchema(forRequest bool) schema {
	required := []string{
		"id",
		"name",
		"category",
		"status",
		"priority",
		"cadence",
		"targetAmount",
		"flexibility",
	}
	if !forRequest {
		required = append(required,
			"targetAmountBasis",
			"ownerEntityIds",
			"beneficiaryEntityIds",
			"fundingSources",
			"dependsOnGoalIds",
		)
	}
	goal := objectSchema(schema{
		"id":                 goalsCanonicalIDSchema(),
		"name":               governanceTextSchema(planning.HouseholdGoalMaxNameBytes),
		"category":           goalsCategorySchema(),
		"status":             goalsStatusSchema(),
		"supersededByGoalId": goalsCanonicalIDSchema(),
		"priority":           goalsPrioritySchema(),
		"priorityRank": schema{
			"type":    "integer",
			"minimum": 0,
			"maximum": planning.HouseholdGoalMaxPriorityRank,
		},
		"cadence":      goalsCadenceSchema(),
		"recurrence":   goalsRecurrenceSchema(),
		"targetAmount": riskBalanceSchema(nonNegativeUSDSchema()),
		"targetAmountBasis": schema{
			"type": "string",
			"enum": []string{
				planning.GoalTargetBasisNominal,
				planning.GoalTargetBasisRealToday,
			},
		},
		"inflationReferenceDate": otherAssetCivilDateSchema(),
		"targetDate":             otherAssetCivilDateSchema(),
		"targetDateRange":        goalsDateRangeSchema(),
		"flexibility":            goalsFlexibilitySchema(),
		"ownerEntityIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       ownershipLabelSchema(),
		},
		"beneficiaryEntityIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       ownershipLabelSchema(),
		},
		"fundingSources": schema{
			"type":     "array",
			"maxItems": planning.HouseholdGoalMaxFundingSources,
			"items":    goalsFundingSourceSchema(forRequest),
		},
		"manualProgressOverride": goalsManualProgressSchema(),
		"dependsOnGoalIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       goalsCanonicalIDSchema(),
		},
		"linkedScenarioId":        documentIDSchema(),
		"linkedSinkingFundBillId": documentIDSchema(),
		"notes": schema{
			"type":      "string",
			"maxLength": planning.HouseholdGoalMaxNotesBytes,
		},
	}, required...)
	goal["allOf"] = []schema{
		{
			"if": schema{
				"required": []string{"status"},
				"properties": schema{
					"status": schema{"const": string(planning.GoalStatusSuperseded)},
				},
			},
			"else": schema{
				"properties": schema{
					"supersededByGoalId": false,
				},
			},
		},
		{
			"if": schema{
				"required": []string{"cadence"},
				"properties": schema{
					"cadence": schema{"const": string(planning.GoalCadenceRecurring)},
				},
			},
			"then": schema{
				"required": []string{"recurrence"},
			},
			"else": schema{
				"properties": schema{
					"recurrence": false,
				},
			},
		},
		{
			"if": schema{
				"required": []string{"targetAmountBasis"},
				"properties": schema{
					"targetAmountBasis": schema{"const": planning.GoalTargetBasisRealToday},
				},
			},
			"then": schema{
				"required": []string{"inflationReferenceDate"},
			},
			"else": schema{
				"properties": schema{
					"inflationReferenceDate": false,
				},
			},
		},
	}
	return goal
}

func lifeEventKindSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.LifeEventKindBirthAdoption),
			string(planning.LifeEventKindEmploymentChange),
			string(planning.LifeEventKindParentalLeave),
			string(planning.LifeEventKindRelocation),
			string(planning.LifeEventKindPropertyPurchase),
			string(planning.LifeEventKindPropertySale),
			string(planning.LifeEventKindRetirement),
			string(planning.LifeEventKindMarriageSeparation),
			string(planning.LifeEventKindInheritance),
			string(planning.LifeEventKindMemberDeath),
			string(planning.LifeEventKindDisabilityLTCShock),
		},
	}
}

func lifeEventStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.LifeEventStatusPlanned),
			string(planning.LifeEventStatusHypothetical),
			string(planning.LifeEventStatusOccurred),
			string(planning.LifeEventStatusCanceled),
		},
	}
}

func lifeEventTaxTreatmentSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.LifeEventTaxNotApplicable),
			string(planning.LifeEventTaxExempt),
			string(planning.LifeEventTaxOrdinaryIncome),
			string(planning.LifeEventTaxCapitalGain),
			string(planning.LifeEventTaxUnknown),
		},
	}
}

func lifeEventFilingStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.LifeEventFilingStatusSingle,
			planning.LifeEventFilingStatusMarriedJoint,
			planning.LifeEventFilingStatusMarriedSeparate,
			planning.LifeEventFilingStatusHeadOfHousehold,
			planning.LifeEventFilingStatusQualifyingSurvivingSpouse,
		},
	}
}

func lifeEventImpactsSchema() schema {
	return objectSchema(schema{
		"monthlyIncomeDelta":           closeBalanceSchema(),
		"monthlyExpenseDelta":          closeBalanceSchema(),
		"oneTimeCashFlow":              closeBalanceSchema(),
		"oneTimeTaxImpact":             closeBalanceSchema(),
		"taxTreatment":                 lifeEventTaxTreatmentSchema(),
		"assetValuationDelta":          closeBalanceSchema(),
		"liabilityPrincipalDelta":      closeBalanceSchema(),
		"liabilityMonthlyPaymentDelta": closeBalanceSchema(),
		"taxFilingStatusAfter":         lifeEventFilingStatusSchema(),
	}, "taxTreatment")
}

func lifeEventInvestMappingSchema() schema {
	return objectSchema(schema{
		"earnerIndex": schema{
			"type":    "integer",
			"minimum": 0,
			"maximum": 1,
		},
		"newAnnualSalary": nonNegativeUSDSchema(),
		"survivorSpendingFactorBps": schema{
			"type":    "integer",
			"minimum": 0,
			"maximum": planning.HouseholdLifeEventMaxSurvivorFactorBps,
		},
		"lifeInsuranceLumpSum":    nonNegativeUSDSchema(),
		"ssSurvivorAnnualBenefit": nonNegativeUSDSchema(),
		"ltdAnnualBenefit":        nonNegativeUSDSchema(),
		"ltdIsTaxable":            schema{"type": "boolean"},
	})
}

func goalsLifeEventPayloadSchema(forRequest bool) schema {
	required := []string{
		"id",
		"name",
		"kind",
		"status",
		"eventDate",
		"impacts",
	}
	if !forRequest {
		required = append(required, "affectedEntityIds", "affectedGoalIds")
	}
	return objectSchema(schema{
		"id":        goalsCanonicalIDSchema(),
		"name":      governanceTextSchema(planning.HouseholdLifeEventMaxNameBytes),
		"kind":      lifeEventKindSchema(),
		"status":    lifeEventStatusSchema(),
		"eventDate": otherAssetCivilDateSchema(),
		"endDate":   otherAssetCivilDateSchema(),
		"affectedEntityIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       ownershipLabelSchema(),
		},
		"affectedGoalIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       goalsCanonicalIDSchema(),
		},
		"impacts":       lifeEventImpactsSchema(),
		"investMapping": lifeEventInvestMappingSchema(),
		"notes": schema{
			"type":      "string",
			"maxLength": planning.HouseholdLifeEventMaxNotesBytes,
		},
	}, required...)
}

func goalsLifeEventMonthlyImpactSchema() schema {
	return objectSchema(schema{
		"monthOffset":             schema{"type": "integer", "minimum": 0},
		"month":                   closeMonthSchema(),
		"incomeDelta":             planwire.USDSchema(),
		"expenseDelta":            planwire.USDSchema(),
		"debtPaymentDelta":        planwire.USDSchema(),
		"oneTimeCashFlow":         planwire.USDSchema(),
		"oneTimeTaxImpact":        planwire.USDSchema(),
		"netMonthlyCapacityDelta": planwire.USDSchema(),
		"eventIds": schema{
			"type":  "array",
			"items": goalsCanonicalIDSchema(),
		},
	}, "monthOffset", "month", "incomeDelta", "expenseDelta", "debtPaymentDelta", "oneTimeCashFlow", "oneTimeTaxImpact", "netMonthlyCapacityDelta", "eventIds")
}

func goalsUnmappedLifeEventDiagnosticSchema() schema {
	return objectSchema(schema{
		"eventId": goalsCanonicalIDSchema(),
		"kind":    lifeEventKindSchema(),
		"reason": schema{
			"type": "string",
			"enum": []string{
				planning.LifeEventUnmappedHouseholdLayerOnly,
				planning.LifeEventUnmappedMissingEarnerIndex,
				planning.LifeEventUnmappedAlreadyStarted,
				planning.LifeEventUnmappedOutsideHorizon,
			},
		},
		"message": closeNonBlankStringSchema(),
	}, "eventId", "kind", "reason", "message")
}

func goalsContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "save-household-goal", "get-household-goal":
			refineGovernanceEnvelopeSchema(root, goalsHouseholdGoalPayloadSchema(false), string(planning.EnvelopeStatusActive))
		case "list-household-goals":
			refineGovernanceEnvelopeSchema(root["items"].(schema), goalsHouseholdGoalPayloadSchema(false), "")
		case "archive-household-goal":
			refineGovernanceEnvelopeSchema(root, goalsHouseholdGoalPayloadSchema(false), string(planning.EnvelopeStatusTombstoned))
		case "save-life-event", "get-life-event":
			refineGovernanceEnvelopeSchema(root, goalsLifeEventPayloadSchema(false), string(planning.EnvelopeStatusActive))
		case "list-life-events":
			refineGovernanceEnvelopeSchema(root["items"].(schema), goalsLifeEventPayloadSchema(false), "")
		case "archive-life-event":
			refineGovernanceEnvelopeSchema(root, goalsLifeEventPayloadSchema(false), string(planning.EnvelopeStatusTombstoned))
		case "compose-life-events":
			fields := root["properties"].(schema)
			fields["asOf"] = otherAssetCivilDateSchema()
			fields["horizonMonths"] = schema{
				"type":    "integer",
				"minimum": 1,
				"maximum": planning.HouseholdLifeEventMaxHorizonMonths,
			}
			fields["scenarioId"] = closeNonBlankStringSchema()
			fields["scenarioRevision"] = ownershipCounterRevisionSchema()
			fields["completeness"] = schema{
				"type": "string",
				"enum": []string{"complete", "partial"},
			}
			fields["appliedEventIds"] = schema{
				"type":  "array",
				"items": goalsCanonicalIDSchema(),
			}
			fields["monthlyImpacts"] = schema{
				"type":  "array",
				"items": goalsLifeEventMonthlyImpactSchema(),
			}
			if investItems, ok := fields["investLifeEvents"].(schema)["items"].(schema); ok {
				if itemProps, ok := investItems["properties"].(schema); ok {
					itemProps["type"] = schema{
						"type": "string",
						"enum": []string{
							string(planning.LifeEventsTypeKindQuitJob),
							string(planning.LifeEventsTypeKindPartTime),
							string(planning.LifeEventsTypeKindCareerBreak),
							string(planning.LifeEventsTypeKindReturnToWork),
							string(planning.LifeEventsTypeKindSalaryChange),
							string(planning.LifeEventsTypeKindHaveChildren),
							string(planning.LifeEventsTypeKindChildrenLeave),
							string(planning.LifeEventsTypeKindEarnerDeath),
							string(planning.LifeEventsTypeKindEarnerDisability),
						},
					}
				}
			}
			fields["unmappedEventDiagnostics"] = schema{
				"type":  "array",
				"items": goalsUnmappedLifeEventDiagnosticSchema(),
			}
			fields["missingInputs"] = schema{
				"type":  "array",
				"items": closeNonBlankStringSchema(),
			}
		}
		return
	}

	fields, _ := root["properties"].(schema)
	switch name {
	case "save-household-goal":
		refineDocumentMutationEnvelopeFields(fields)
		fields["effectiveAt"] = otherAssetCivilDateSchema()
		fields["payload"] = goalsHouseholdGoalPayloadSchema(true)
	case "get-household-goal":
		fields["id"] = goalsCanonicalIDSchema()
		fields["asOf"] = otherAssetCivilDateSchema()
	case "list-household-goals":
		fields["asOf"] = otherAssetCivilDateSchema()
		fields["category"] = goalsCategorySchema()
		fields["status"] = goalsStatusSchema()
		fields["priority"] = goalsPrioritySchema()
		fields["entityId"] = ownershipLabelSchema()
		fields["includeArchived"] = schema{"type": "boolean"}
	case "archive-household-goal":
		refineDocumentMutationEnvelopeFields(fields)
		fields["effectiveAt"] = otherAssetCivilDateSchema()
		fields["id"] = goalsCanonicalIDSchema()
	case "save-life-event":
		refineDocumentMutationEnvelopeFields(fields)
		fields["effectiveAt"] = otherAssetCivilDateSchema()
		fields["payload"] = goalsLifeEventPayloadSchema(true)
	case "get-life-event":
		fields["id"] = goalsCanonicalIDSchema()
		fields["asOf"] = otherAssetCivilDateSchema()
	case "list-life-events":
		fields["asOf"] = otherAssetCivilDateSchema()
		fields["kind"] = lifeEventKindSchema()
		fields["status"] = lifeEventStatusSchema()
		fields["entityId"] = ownershipLabelSchema()
		fields["goalId"] = goalsCanonicalIDSchema()
		fields["includeArchived"] = schema{"type": "boolean"}
	case "archive-life-event":
		refineDocumentMutationEnvelopeFields(fields)
		fields["effectiveAt"] = otherAssetCivilDateSchema()
		fields["id"] = goalsCanonicalIDSchema()
	case "compose-life-events":
		fields["asOf"] = otherAssetCivilDateSchema()
		fields["scenarioId"] = closeNonBlankStringSchema()
		fields["eventIds"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       goalsCanonicalIDSchema(),
		}
		fields["includeStatuses"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       lifeEventStatusSchema(),
		}
		fields["horizonMonths"] = schema{
			"type":    "integer",
			"minimum": 1,
			"maximum": planning.HouseholdLifeEventMaxHorizonMonths,
		}
	}
}
