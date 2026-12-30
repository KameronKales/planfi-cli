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
		"earliest": sharedCivilDateSchema(),
		"latest":   sharedCivilDateSchema(),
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
			"pattern":   sharedTrimmedSingleLinePattern,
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
		"asOf":   sharedCivilDateSchema(),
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
		"id":                 sharedCanonicalIDSchema(),
		"name":               sharedNonBlankTextSchema(planning.HouseholdGoalMaxNameBytes),
		"category":           goalsCategorySchema(),
		"status":             goalsStatusSchema(),
		"supersededByGoalId": sharedCanonicalIDSchema(),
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
		"inflationReferenceDate": sharedCivilDateSchema(),
		"targetDate":             sharedCivilDateSchema(),
		"targetDateRange":        goalsDateRangeSchema(),
		"flexibility":            goalsFlexibilitySchema(),
		"ownerEntityIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedTrimmedSingleLineSchema(),
		},
		"beneficiaryEntityIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedTrimmedSingleLineSchema(),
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
			"items":       sharedCanonicalIDSchema(),
		},
		"linkedScenarioId":        sharedProvenanceIDSchema(),
		"linkedSinkingFundBillId": sharedProvenanceIDSchema(),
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
		"id":        sharedCanonicalIDSchema(),
		"name":      sharedNonBlankTextSchema(planning.HouseholdLifeEventMaxNameBytes),
		"kind":      lifeEventKindSchema(),
		"status":    lifeEventStatusSchema(),
		"eventDate": sharedCivilDateSchema(),
		"endDate":   sharedCivilDateSchema(),
		"affectedEntityIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedTrimmedSingleLineSchema(),
		},
		"affectedGoalIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedCanonicalIDSchema(),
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
			"items": sharedCanonicalIDSchema(),
		},
	}, "monthOffset", "month", "incomeDelta", "expenseDelta", "debtPaymentDelta", "oneTimeCashFlow", "oneTimeTaxImpact", "netMonthlyCapacityDelta", "eventIds")
}

func goalsUnmappedLifeEventDiagnosticSchema() schema {
	return objectSchema(schema{
		"eventId": sharedCanonicalIDSchema(),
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
		"message": sharedNonBlankStringSchema(),
	}, "eventId", "kind", "reason", "message")
}

func goalsContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "save-household-goal", "get-household-goal":
			refineVersionedEnvelopeSchema(root, goalsHouseholdGoalPayloadSchema(false), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "list-household-goals":
			refineVersionedEnvelopeSchema(root["items"].(schema), goalsHouseholdGoalPayloadSchema(false), civilDateEnvelopeOptions(""))
		case "archive-household-goal":
			refineVersionedEnvelopeSchema(root, goalsHouseholdGoalPayloadSchema(false), civilDateEnvelopeOptions(string(planning.EnvelopeStatusTombstoned)))
		case "save-life-event", "get-life-event":
			refineVersionedEnvelopeSchema(root, goalsLifeEventPayloadSchema(false), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "list-life-events":
			refineVersionedEnvelopeSchema(root["items"].(schema), goalsLifeEventPayloadSchema(false), civilDateEnvelopeOptions(""))
		case "archive-life-event":
			refineVersionedEnvelopeSchema(root, goalsLifeEventPayloadSchema(false), civilDateEnvelopeOptions(string(planning.EnvelopeStatusTombstoned)))
		case "compose-life-events":
			fields := root["properties"].(schema)
			fields["asOf"] = sharedCivilDateSchema()
			fields["horizonMonths"] = schema{
				"type":    "integer",
				"minimum": 1,
				"maximum": planning.HouseholdLifeEventMaxHorizonMonths,
			}
			fields["scenarioId"] = sharedNonBlankStringSchema()
			fields["scenarioRevision"] = sharedCounterRevisionSchema()
			fields["completeness"] = schema{
				"type": "string",
				"enum": []string{"complete", "partial"},
			}
			fields["appliedEventIds"] = schema{
				"type":  "array",
				"items": sharedCanonicalIDSchema(),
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
				"items": sharedNonBlankStringSchema(),
			}
		}
		return
	}

	fields, _ := root["properties"].(schema)
	switch name {
	case "save-household-goal":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["payload"] = goalsHouseholdGoalPayloadSchema(true)
	case "get-household-goal":
		fields["id"] = sharedCanonicalIDSchema()
		fields["asOf"] = sharedCivilDateSchema()
	case "list-household-goals":
		fields["asOf"] = sharedCivilDateSchema()
		fields["category"] = goalsCategorySchema()
		fields["status"] = goalsStatusSchema()
		fields["priority"] = goalsPrioritySchema()
		fields["entityId"] = sharedTrimmedSingleLineSchema()
		fields["includeArchived"] = schema{"type": "boolean"}
	case "archive-household-goal":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["id"] = sharedCanonicalIDSchema()
	case "save-life-event":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["payload"] = goalsLifeEventPayloadSchema(true)
	case "get-life-event":
		fields["id"] = sharedCanonicalIDSchema()
		fields["asOf"] = sharedCivilDateSchema()
	case "list-life-events":
		fields["asOf"] = sharedCivilDateSchema()
		fields["kind"] = lifeEventKindSchema()
		fields["status"] = lifeEventStatusSchema()
		fields["entityId"] = sharedTrimmedSingleLineSchema()
		fields["goalId"] = sharedCanonicalIDSchema()
		fields["includeArchived"] = schema{"type": "boolean"}
	case "archive-life-event":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["id"] = sharedCanonicalIDSchema()
	case "compose-life-events":
		fields["asOf"] = sharedCivilDateSchema()
		fields["scenarioId"] = sharedNonBlankStringSchema()
		fields["eventIds"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       sharedCanonicalIDSchema(),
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
