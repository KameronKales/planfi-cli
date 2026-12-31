package cli

import (
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

const (
	strategyIDPattern   = `^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$`
	strategyRefPattern  = `^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`
	strategyKindPattern = `^[a-z0-9][a-z0-9._-]{0,63}$`
	strategyYMPattern   = `^(19[0-9]{2}|20[0-9]{2}|21[0-9]{2})-(0[1-9]|1[0-2])$`
)

func init() {
	for _, name := range []string{
		"extract-candidate-actions",
		"evaluate-composite-strategies",
		"check-strategy-staleness",
		"generate-candidate-strategies",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			strategyContractSchema(root, opName, request)
		})
	}
}

func strategyIDSchema() schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": planning.StrategyMaxIDBytes,
		"pattern":   strategyIDPattern,
	}
}

func strategyRefSchema() schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": planning.StrategyMaxRefBytes,
		"pattern":   strategyRefPattern,
	}
}

func strategyKindSchema() schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": planning.StrategyMaxIDBytes,
		"pattern":   strategyKindPattern,
	}
}

func strategyYearMonthSchema() schema {
	return schema{
		"type":    "string",
		"pattern": strategyYMPattern,
	}
}

func strategyTaxYearSchema() schema {
	return schema{
		"type":    "integer",
		"minimum": planning.StrategyMinCivilYear,
		"maximum": planning.StrategyMaxCivilYear,
	}
}

func strategyTextSchema(maxBytes int) schema {
	return schema{
		"type":      "string",
		"minLength": 1,
		"maxLength": maxBytes,
		"pattern":   `\S`,
	}
}

func strategyNonZeroUSDSchema() schema {
	out := planwire.USDSchema()
	props := out["properties"].(map[string]any)
	amount := props["amount"].(map[string]any)
	amount["pattern"] = `^-?(?:[1-9][0-9]*(?:\.[0-9]{1,2})?|0\.(?:[1-9][0-9]?|0[1-9]))$`
	return out
}

func strategyBalanceDefSchema() schema {
	return schema{
		"oneOf": []schema{
			objectSchema(schema{"status": schema{"const": "unknown"}}, "status"),
			objectSchema(schema{"status": schema{"const": "known"}, "value": schema{"$ref": "#/$defs/StrategyUSD"}}, "status", "value"),
		},
	}
}

func strategyOptionalDigestSchema() schema {
	return schema{
		"type":    "string",
		"pattern": `^(?:sha256:)?[0-9a-f]{64}$`,
	}
}

func strategyFilingStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.TaxYearFilingStatusSingle,
			planning.TaxYearFilingStatusMarriedJoint,
			planning.TaxYearFilingStatusMarriedSeparate,
			planning.TaxYearFilingStatusHeadOfHousehold,
		},
	}
}

func strategyTimingSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.StrategyTimingUpfront),
			string(planning.StrategyTimingMonthly),
		},
	}
}

func strategyDirectionSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.StrategyDirectionDebit),
			string(planning.StrategyDirectionCredit),
		},
	}
}

func strategyStatutoryRuleIDSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.StatutoryRuleElectiveDeferral401k,
			planning.StatutoryRuleDefinedContributionAnnualAdditions,
			planning.StatutoryRuleIRAContributionLimit,
			planning.StatutoryRuleHSAContributionLimit,
			planning.StatutoryRuleAnnualGiftExclusion,
			planning.StatutoryRuleQCDAnnualLimit,
		},
	}
}

func strategyEligibilityFlagSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.TaxEligibilityFlagRothIRAContribution,
			planning.TaxEligibilityFlagTraditionalIRADeductible,
			planning.TaxEligibilityFlagTraditionalIRANondeductible,
			planning.TaxEligibilityFlagPretax401kCatchup,
		},
	}
}

func strategyRequiredTaxTreatmentSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.StrategyTaxTreatmentStateTax,
			planning.StrategyTaxTreatmentIRMAA,
			planning.StrategyTaxTreatmentNIIT,
			planning.StrategyTaxTreatmentAMT,
		},
	}
}

func strategyHSACoverageTierSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.StrategyHSACoverageSelfOnly,
			planning.StrategyHSACoverageFamily,
		},
	}
}

func strategyAllocationBreachSeveritySchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.StrategyAllocationBreachBlockingOnWorsen),
			string(planning.StrategyAllocationBreachWarningOnly),
			string(planning.StrategyAllocationBreachAlwaysBlocking),
		},
	}
}

func strategyCompletenessSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.StrategyCompletenessComplete),
			string(planning.StrategyCompletenessPartial),
		},
	}
}

func strategySubCompletenessSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.StrategySubCompletenessComplete),
			string(planning.StrategySubCompletenessIncomplete),
			string(planning.StrategySubCompletenessNotApplicable),
		},
	}
}

func strategyViolationSeveritySchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.StrategyViolationSeverityBlocking),
			string(planning.StrategyViolationSeverityWarning),
		},
	}
}

func strategyViolationCodeSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.StrategyViolationMissingActionDependency,
			planning.StrategyViolationMutuallyExclusiveActions,
			planning.StrategyViolationActionDependencyCycle,
			planning.StrategyViolationResourceOverallocated,
			planning.StrategyViolationMandateCashReserveBreach,
			planning.StrategyViolationMandateCashReserveBelowTgt,
			planning.StrategyViolationMonthlySavingsCapacity,
			planning.StrategyViolationDebtOverpayment,
			planning.StrategyViolationContributionLimitExceeded,
			planning.StrategyViolationBucketLimitExceeded,
			planning.StrategyViolationMandateSingleStockBreach,
			planning.StrategyViolationMandateAllocationBandBreach,
			planning.StrategyViolationGoalPriorityInversion,
		},
	}
}

func strategyMandateStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.MandateStatusPass,
			planning.MandateStatusWarn,
			planning.MandateStatusBreach,
			planning.MandateStatusIncomplete,
			"no_active_mandate",
		},
	}
}

func strategyAssetClassSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{"us_equity", "intl_equity", "bonds", "reit", "cash", "other"},
	}
}

func strategyStalenessStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.StrategyStalenessFresh),
			string(planning.StrategyStalenessStale),
			string(planning.StrategyStalenessInvalidated),
		},
	}
}

func strategyStalenessReasonSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.StrategyReasonHouseholdStateChanged,
			planning.StrategyReasonCashBalanceChanged,
			planning.StrategyReasonBoundRevisionChanged,
			planning.StrategyReasonMandateRevisionChanged,
			planning.StrategyReasonBaselinePlanChanged,
			planning.StrategyReasonAsOfChanged,
			planning.StrategyReasonTaxYearChanged,
			planning.StrategyReasonObligationsChanged,
			planning.StrategyReasonTaxRulesVersionChanged,
			planning.StrategyReasonEngineVersionChanged,
			planning.StrategyReasonStrategyNowInfeasible,
			planning.StrategyReasonActionWindowExpired,
			planning.StrategyReasonBoundRecordArchived,
		},
	}
}

func strategyBoundRevisionSchema() schema {
	return objectSchema(schema{
		"domain":   strategyTextSchema(planning.StrategyMaxIDBytes),
		"id":       strategyTextSchema(planning.StrategyMaxRefBytes),
		"revision": strategyTextSchema(planning.StrategyMaxRefBytes),
		"asOf":     otherAssetCivilDateSchema(),
	}, "domain", "id", "revision")
}

func strategyResourceLimitSchema() schema {
	return objectSchema(schema{
		"resourceRef": strategyRefSchema(),
		"maxDebit":    schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
		"timing":      strategyTimingSchema(),
		"startDate":   otherAssetCivilDateSchema(),
		"endDate":     otherAssetCivilDateSchema(),
		"description": strategyTextSchema(planning.StrategyMaxSummaryBytes),
	}, "resourceRef", "maxDebit", "timing")
}

func strategyBucketLimitSchema() schema {
	return objectSchema(schema{
		"bucketRef":   strategyRefSchema(),
		"taxYear":     strategyTaxYearSchema(),
		"maxTotal":    schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
		"ytdUsed":     schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
		"startDate":   otherAssetCivilDateSchema(),
		"endDate":     otherAssetCivilDateSchema(),
		"description": strategyTextSchema(planning.StrategyMaxSummaryBytes),
	}, "bucketRef", "taxYear", "maxTotal")
}

func strategyYTDBucketInputSchema() schema {
	return objectSchema(schema{
		"bucketRef":           strategyRefSchema(),
		"taxYear":             strategyTaxYearSchema(),
		"statutoryRuleId":     strategyStatutoryRuleIDSchema(),
		"subjectEntityId":     strategyIDSchema(),
		"beneficiaryEntityId": strategyIDSchema(),
		"employeeYtd":         schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
		"employerYtd":         schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
		"priorEmployerYtd":    schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
	}, "bucketRef", "taxYear", "employeeYtd")
}

func strategyCandidateActionSchema() schema {
	resourceEffect := objectSchema(schema{
		"resourceRef":   strategyRefSchema(),
		"amount":        schema{"$ref": "#/$defs/StrategyPositiveUSD"},
		"timing":        strategyTimingSchema(),
		"direction":     strategyDirectionSchema(),
		"effectiveDate": otherAssetCivilDateSchema(),
	}, "resourceRef", "amount", "timing", "direction")

	bucketEffect := objectSchema(schema{
		"bucketRef":           strategyRefSchema(),
		"taxYear":             strategyTaxYearSchema(),
		"amount":              schema{"$ref": "#/$defs/StrategyPositiveUSD"},
		"effectiveDate":       otherAssetCivilDateSchema(),
		"statutoryRuleId":     strategyStatutoryRuleIDSchema(),
		"subjectEntityId":     strategyIDSchema(),
		"beneficiaryEntityId": strategyIDSchema(),
	}, "bucketRef", "taxYear", "amount")

	taxEffects := objectSchema(schema{
		"taxYear":                     strategyTaxYearSchema(),
		"ordinaryIncomeDelta":         schema{"$ref": "#/$defs/StrategyBalance"},
		"ltcgDelta":                   schema{"$ref": "#/$defs/StrategyBalance"},
		"taxPaidFromResourceRef":      strategyRefSchema(),
		"standaloneEstimatedTaxDelta": schema{"$ref": "#/$defs/StrategyBalance"},
		"eligibilityFlags": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       strategyEligibilityFlagSchema(),
		},
	})

	portfolioDelta := objectSchema(schema{
		"accountId":   strategyIDSchema(),
		"assetClass":  strategyAssetClassSchema(),
		"symbol":      schema{"type": "string", "minLength": 1, "maxLength": 32, "pattern": `^\S+$`},
		"amountDelta": schema{"$ref": "#/$defs/StrategyNonZeroUSD"},
	}, "accountId", "assetClass", "amountDelta")

	cashFlow := objectSchema(schema{
		"monthlyDelta": schema{"$ref": "#/$defs/StrategyBalance"},
		"oneTimeDelta": schema{"$ref": "#/$defs/StrategyBalance"},
	})

	horizon := objectSchema(schema{
		"startDate": otherAssetCivilDateSchema(),
		"endDate":   otherAssetCivilDateSchema(),
		"horizonMonths": schema{
			"type":    "integer",
			"minimum": planning.StrategyMinHorizonMonths,
			"maximum": planning.StrategyMaxHorizonMonths,
		},
	}, "startDate", "horizonMonths")

	// INV-0009-06: intentionally omits standingAuthorizationEligible (closed object).
	authorization := objectSchema(schema{
		"requirement": schema{
			"type": "string",
			"enum": []string{
				string(planning.StrategyAuthExplicitHumanApproval),
				string(planning.StrategyAuthInformationalOnly),
			},
		},
		"requiredApproverEntityIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       strategyIDSchema(),
		},
	}, "requirement")

	provenance := objectSchema(schema{
		"householdStateDigest":  documentSHA256Schema(),
		"asOf":                  otherAssetCivilDateSchema(),
		"assumptionsDigest":     strategyOptionalDigestSchema(),
		"forecastReceiptDigest": strategyOptionalDigestSchema(),
		"caveats": schema{
			"type":  "array",
			"items": strategyTextSchema(planning.StrategyMaxCaveatBytes),
		},
	}, "householdStateDigest", "asOf", "caveats")

	idList := func() schema {
		return schema{"type": "array", "items": strategyIDSchema()}
	}

	return objectSchema(schema{
		"id":                    strategyIDSchema(),
		"kind":                  strategyKindSchema(),
		"sourceOp":              strategyKindSchema(),
		"sourceItemId":          strategyTextSchema(planning.StrategyMaxRefBytes),
		"title":                 strategyTextSchema(planning.StrategyMaxTitleBytes),
		"summary":               strategyTextSchema(planning.StrategyMaxSummaryBytes),
		"affectedAccounts":      idList(),
		"affectedEntities":      idList(),
		"resourceEffects":       schema{"type": "array", "items": resourceEffect},
		"bucketEffects":         schema{"type": "array", "items": bucketEffect},
		"taxEffects":            taxEffects,
		"portfolioEffects":      schema{"type": "array", "items": portfolioDelta},
		"cashFlowImpact":        cashFlow,
		"horizon":               horizon,
		"expectedNetWorthDelta": schema{"$ref": "#/$defs/StrategyBalance"},
		"goalIds":               idList(),
		"evidenceRefs":          idList(),
		"dependsOn":             idList(),
		"incompatibleWith":      idList(),
		"authorization":         authorization,
		"provenance":            provenance,
	}, "id", "sourceOp", "title", "summary", "horizon", "authorization", "provenance")
}

func strategyCompositeStrategySchema() schema {
	return objectSchema(schema{
		"id":          strategyIDSchema(),
		"name":        strategyTextSchema(planning.StrategyMaxTitleBytes),
		"description": strategyTextSchema(planning.StrategyMaxSummaryBytes),
		"actionIds": schema{
			"type":        "array",
			"maxItems":    planning.StrategyMaxActionsPerStrategy,
			"uniqueItems": true,
			"items":       strategyIDSchema(),
		},
		"priorityOrder": schema{
			"type":        "array",
			"maxItems":    planning.StrategyMaxActionsPerStrategy,
			"uniqueItems": true,
			"items":       strategyIDSchema(),
		},
	}, "id", "name", "actionIds")
}

func strategyEvaluationContextSchema() schema {
	return objectSchema(schema{
		"cashHorizonThroughMonth":      strategyYearMonthSchema(),
		"baselinePlanId":               goalsCanonicalIDSchema(),
		"allocationBandBreachSeverity": strategyAllocationBreachSeveritySchema(),
		"actionSource": schema{
			"type": "string",
			"enum": []string{
				planning.StrategyActionSourceCallerSupplied,
				planning.StrategyActionSourceExtracted,
				planning.StrategyActionSourceMerged,
			},
		},
		"filingStatus": strategyFilingStatusSchema(),
		"filingStatusSource": schema{
			"type": "string",
			"enum": []string{
				planning.StrategyContextSourceRequest,
				planning.StrategyContextSourceTaxYearPosition,
				planning.StrategyContextSourceUnspecified,
			},
		},
		"baselineTaxableOrdinaryIncome": schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
		"baselineTaxableOrdinaryIncomeSource": schema{
			"type": "string",
			"enum": []string{
				planning.StrategyContextSourceRequest,
				planning.StrategyContextSourceUnspecified,
			},
		},
		"taxpayerBirthDates": schema{
			"type":                 "object",
			"propertyNames":        strategyIDSchema(),
			"additionalProperties": otherAssetCivilDateSchema(),
		},
		"hsaCoverageTier": schema{
			"type":                 "object",
			"propertyNames":        strategyIDSchema(),
			"additionalProperties": strategyHSACoverageTierSchema(),
		},
		"priorYearEmployerFICAWages": schema{
			"type":                 "object",
			"propertyNames":        strategyIDSchema(),
			"additionalProperties": schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
		},
		"ytdBuckets":           schema{"type": "array", "items": schema{"$ref": "#/$defs/StrategyYTDBucketInput"}},
		"callerResourceLimits": schema{"type": "array", "items": schema{"$ref": "#/$defs/StrategyResourceLimit"}},
		"callerBucketLimits":   schema{"type": "array", "items": schema{"$ref": "#/$defs/StrategyBucketLimit"}},
		"requiredTaxTreatments": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       strategyRequiredTaxTreatmentSchema(),
		},
	}, "cashHorizonThroughMonth", "allocationBandBreachSeverity", "actionSource", "filingStatusSource", "baselineTaxableOrdinaryIncomeSource")
}

func strategyEvaluationReceiptSchema() schema {
	return objectSchema(schema{
		"receiptVersion":       schema{"type": "integer", "const": planning.StrategyEvaluationReceiptVersion},
		"engineVersion":        strategyTextSchema(planning.StrategyMaxIDBytes),
		"taxRulesVersion":      strategyTextSchema(planning.StrategyMaxIDBytes),
		"asOf":                 otherAssetCivilDateSchema(),
		"householdStateDigest": documentSHA256Schema(),
		"mandateRevision":      strategyTextSchema(planning.StrategyMaxRefBytes),
		"baselinePlanRevision": strategyTextSchema(planning.StrategyMaxRefBytes),
		"boundRevisions":       schema{"type": "array", "items": schema{"$ref": "#/$defs/StrategyBoundRevision"}},
		"actionCatalogDigest":  baselinePrefixedSHA256Schema(),
		"strategyDigests": schema{
			"type":                 "object",
			"minProperties":        1,
			"propertyNames":        strategyIDSchema(),
			"additionalProperties": baselinePrefixedSHA256Schema(),
		},
		"evaluationContext": schema{"$ref": "#/$defs/StrategyEvaluationContext"},
		"evaluatedStrategyIds": schema{
			"type":        "array",
			"minItems":    1,
			"uniqueItems": true,
			"items":       strategyIDSchema(),
		},
		"feasibleStrategyIds": schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       strategyIDSchema(),
		},
		"integrityDigest": baselinePrefixedSHA256Schema(),
	}, "receiptVersion", "engineVersion", "taxRulesVersion", "asOf", "householdStateDigest", "boundRevisions", "actionCatalogDigest", "strategyDigests", "evaluationContext", "evaluatedStrategyIds", "feasibleStrategyIds", "integrityDigest")
}

func strategyConstraintViolationSchema() schema {
	return objectSchema(schema{
		"code":            strategyViolationCodeSchema(),
		"severity":        strategyViolationSeveritySchema(),
		"constraint":      closeNonBlankStringSchema(),
		"message":         closeNonBlankStringSchema(),
		"resourceRef":     strategyRefSchema(),
		"bucketRef":       strategyRefSchema(),
		"actionIds":       schema{"type": "array", "items": strategyIDSchema()},
		"goalIds":         schema{"type": "array", "items": strategyIDSchema()},
		"excessAmount":    schema{"$ref": "#/$defs/StrategyUSD"},
		"limitAmount":     schema{"$ref": "#/$defs/StrategyUSD"},
		"requestedAmount": schema{"$ref": "#/$defs/StrategyUSD"},
	}, "code", "severity", "constraint", "message")
}

func strategyTradeoffDeltaSchema() schema {
	return objectSchema(schema{
		"upfrontCashDelta":            schema{"$ref": "#/$defs/StrategyUSD"},
		"monthlyCashFlowDelta":        schema{"$ref": "#/$defs/StrategyBalance"},
		"netWorthDelta":               schema{"$ref": "#/$defs/StrategyBalance"},
		"totalGoalShortfallReduction": schema{"$ref": "#/$defs/StrategyBalance"},
		"jointIncrementalTaxDelta":    schema{"$ref": "#/$defs/StrategyBalance"},
		"blockingViolationDelta":      schema{"type": "integer"},
		"warningDelta":                schema{"type": "integer"},
		"summary":                     closeNonBlankStringSchema(),
	}, "upfrontCashDelta", "monthlyCashFlowDelta", "netWorthDelta", "totalGoalShortfallReduction", "jointIncrementalTaxDelta", "blockingViolationDelta", "warningDelta")
}

func strategyBaselineSummarySchema() schema {
	return objectSchema(schema{
		"observedLiquidCash":         schema{"$ref": "#/$defs/StrategyBalance"},
		"troughCash":                 schema{"$ref": "#/$defs/StrategyBalance"},
		"deployableCash":             schema{"$ref": "#/$defs/StrategyBalance"},
		"reserveFloor":               schema{"$ref": "#/$defs/StrategyBalance"},
		"reserveTarget":              schema{"$ref": "#/$defs/StrategyBalance"},
		"monthlySavingsCapacity":     schema{"$ref": "#/$defs/StrategyBalance"},
		"baselineFederalOrdinaryTax": schema{"$ref": "#/$defs/StrategyBalance"},
		"mandatePresent":             schema{"type": "boolean"},
		"mandateStatus":              strategyMandateStatusSchema(),
		"totalGoalShortfall":         schema{"$ref": "#/$defs/StrategyBalance"},
		"goalShortfalls": schema{
			"type":                 "object",
			"propertyNames":        strategyIDSchema(),
			"additionalProperties": schema{"$ref": "#/$defs/StrategyBalance"},
		},
		"missingInputs": schema{"type": "array", "items": closeNonBlankStringSchema()},
	}, "observedLiquidCash", "troughCash", "deployableCash", "reserveFloor", "reserveTarget", "monthlySavingsCapacity", "baselineFederalOrdinaryTax", "mandatePresent", "mandateStatus", "totalGoalShortfall", "missingInputs")
}

// strategyEvaluationSchema omits any "recommended" field (ADR-0009; additionalProperties: false).
func strategyEvaluationSchema() schema {
	actionShare := objectSchema(schema{
		"actionId":  strategyIDSchema(),
		"direction": strategyDirectionSchema(),
		"amount":    schema{"$ref": "#/$defs/StrategyPositiveUSD"},
		"source":    closeNonBlankStringSchema(),
	}, "actionId", "direction", "amount")

	resourceAlloc := objectSchema(schema{
		"resourceRef":   strategyRefSchema(),
		"timing":        strategyTimingSchema(),
		"windowStart":   otherAssetCivilDateSchema(),
		"windowEnd":     otherAssetCivilDateSchema(),
		"available":     schema{"$ref": "#/$defs/StrategyBalance"},
		"totalDebits":   schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
		"totalCredits":  schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
		"netAllocated":  schema{"$ref": "#/$defs/StrategyUSD"},
		"remaining":     schema{"$ref": "#/$defs/StrategyBalance"},
		"overallocated": schema{"type": "boolean"},
		"allocations":   schema{"type": "array", "items": actionShare},
	}, "resourceRef", "timing", "available", "totalDebits", "totalCredits", "netAllocated", "remaining", "overallocated", "allocations")

	bucketLedger := objectSchema(schema{
		"bucketRef":            strategyRefSchema(),
		"taxYear":              strategyTaxYearSchema(),
		"statutoryRuleId":      strategyStatutoryRuleIDSchema(),
		"subjectEntityId":      strategyIDSchema(),
		"beneficiaryEntityId":  strategyIDSchema(),
		"windowStart":          otherAssetCivilDateSchema(),
		"windowEnd":            otherAssetCivilDateSchema(),
		"limit":                schema{"$ref": "#/$defs/StrategyBalance"},
		"ytdUsed":              schema{"$ref": "#/$defs/StrategyBalance"},
		"strategyAdded":        schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
		"projectedTotal":       schema{"$ref": "#/$defs/StrategyBalance"},
		"remainingHeadroom":    schema{"$ref": "#/$defs/StrategyBalance"},
		"exceeded":             schema{"type": "boolean"},
		"completeness":         strategySubCompletenessSchema(),
		"missingInputs":        schema{"type": "array", "items": closeNonBlankStringSchema()},
		"unsupportedElections": schema{"type": "array", "items": closeNonBlankStringSchema()},
		"actionIds":            schema{"type": "array", "items": strategyIDSchema()},
	}, "bucketRef", "taxYear", "limit", "ytdUsed", "strategyAdded", "projectedTotal", "remainingHeadroom", "exceeded", "completeness", "actionIds")

	cashFlowSummary := objectSchema(schema{
		"upfrontCashDebit":      schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
		"upfrontCashCredit":     schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
		"netUpfrontCashOutflow": schema{"$ref": "#/$defs/StrategyUSD"},
		"cashTaxOutflow":        schema{"$ref": "#/$defs/StrategyBalance"},
		"monthlyOutflow":        schema{"$ref": "#/$defs/StrategyUSD"},
		"monthlyDelta":          schema{"$ref": "#/$defs/StrategyBalance"},
		"oneTimeDelta":          schema{"$ref": "#/$defs/StrategyBalance"},
	}, "upfrontCashDebit", "upfrontCashCredit", "netUpfrontCashOutflow", "cashTaxOutflow", "monthlyOutflow", "monthlyDelta", "oneTimeDelta")

	taxSummary := objectSchema(schema{
		"taxYear":      strategyTaxYearSchema(),
		"filingStatus": strategyFilingStatusSchema(),
		"filingStatusSource": schema{
			"type": "string",
			"enum": []string{
				planning.StrategyContextSourceRequest,
				planning.StrategyContextSourceTaxYearPosition,
				planning.StrategyContextSourceUnspecified,
			},
		},
		"taxRulesVersion":                   closeNonBlankStringSchema(),
		"completeness":                      strategySubCompletenessSchema(),
		"baselineTaxableOrdinaryIncome":     schema{"$ref": "#/$defs/StrategyBalance"},
		"ordinaryIncomeDeltaTotal":          schema{"$ref": "#/$defs/StrategyBalance"},
		"postStrategyTaxableOrdinaryIncome": schema{"$ref": "#/$defs/StrategyBalance"},
		"ltcgDeltaTotal":                    schema{"$ref": "#/$defs/StrategyBalance"},
		"baselineFederalOrdinaryTax":        schema{"$ref": "#/$defs/StrategyBalance"},
		"postStrategyFederalOrdinaryTax":    schema{"$ref": "#/$defs/StrategyBalance"},
		"standaloneTaxSum":                  schema{"$ref": "#/$defs/StrategyBalance"},
		"jointIncrementalTax":               schema{"$ref": "#/$defs/StrategyBalance"},
		"taxInteractionDelta":               schema{"$ref": "#/$defs/StrategyBalance"},
		"cashTaxDebitsByResource": schema{
			"type":                 "object",
			"propertyNames":        strategyRefSchema(),
			"additionalProperties": schema{"$ref": "#/$defs/StrategyUSD"},
		},
		"excludedTaxRegimes":   schema{"type": "array", "minItems": 1, "items": closeNonBlankStringSchema()},
		"missingInputs":        schema{"type": "array", "items": closeNonBlankStringSchema()},
		"unsupportedElections": schema{"type": "array", "items": closeNonBlankStringSchema()},
		"caveats":              schema{"type": "array", "items": closeNonBlankStringSchema()},
	}, "completeness", "baselineTaxableOrdinaryIncome", "ordinaryIncomeDeltaTotal", "postStrategyTaxableOrdinaryIncome", "ltcgDeltaTotal", "baselineFederalOrdinaryTax", "postStrategyFederalOrdinaryTax", "standaloneTaxSum", "jointIncrementalTax", "taxInteractionDelta", "excludedTaxRegimes")

	mandateCompliance := objectSchema(schema{
		"mandatePresent":               schema{"type": "boolean"},
		"mandateRevision":              strategyTextSchema(planning.StrategyMaxRefBytes),
		"status":                       strategyMandateStatusSchema(),
		"cashReserveFloor":             schema{"$ref": "#/$defs/StrategyBalance"},
		"cashReserveTarget":            schema{"$ref": "#/$defs/StrategyBalance"},
		"projectedTroughCash":          schema{"$ref": "#/$defs/StrategyBalance"},
		"breachesCashFloor":            schema{"type": "boolean"},
		"belowCashTarget":              schema{"type": "boolean"},
		"maxSingleStockBps":            schema{"type": "integer", "minimum": 0, "maximum": 10000},
		"breachesSingleStock":          schema{"type": "boolean"},
		"breachesAllocationBand":       schema{"type": "boolean"},
		"allocationBandBreachSeverity": strategyAllocationBreachSeveritySchema(),
		"breachedSymbols":              schema{"type": "array", "items": closeNonBlankStringSchema()},
		"breachedAssetClasses":         schema{"type": "array", "items": strategyAssetClassSchema()},
		"diagnostics":                  schema{"type": "array", "items": closeNonBlankStringSchema()},
	}, "mandatePresent", "status", "cashReserveFloor", "cashReserveTarget", "projectedTroughCash", "breachesCashFloor", "belowCashTarget", "breachesSingleStock", "breachesAllocationBand", "allocationBandBreachSeverity")

	goalImpact := objectSchema(schema{
		"goalId": strategyIDSchema(),
		"name":   closeNonBlankStringSchema(),
		"priority": schema{
			"type": "string",
			"enum": []string{
				string(planning.GoalPriorityEssential),
				string(planning.GoalPriorityImportant),
				string(planning.GoalPriorityAspirational),
			},
		},
		"shortfallBefore":    schema{"$ref": "#/$defs/StrategyBalance"},
		"shortfallAfter":     schema{"$ref": "#/$defs/StrategyBalance"},
		"shortfallReduction": schema{"$ref": "#/$defs/StrategyBalance"},
		"fundedDelta":        schema{"$ref": "#/$defs/StrategyBalance"},
		"priorityInversion":  schema{"type": "boolean"},
		"actionIds":          schema{"type": "array", "items": strategyIDSchema()},
	}, "goalId", "shortfallBefore", "shortfallAfter", "shortfallReduction", "fundedDelta", "actionIds")

	pairwiseTradeoff := objectSchema(schema{
		"otherStrategyId": strategyIDSchema(),
		"feasibilityDiff": schema{
			"type": "string",
			"enum": []string{
				"both_feasible",
				"feasible_vs_infeasible",
				"infeasible_vs_feasible",
				"both_infeasible",
			},
		},
		"delta": strategyTradeoffDeltaSchema(),
	}, "otherStrategyId", "feasibilityDiff", "delta")

	return objectSchema(schema{
		"strategyId":                strategyIDSchema(),
		"strategyName":              strategyTextSchema(planning.StrategyMaxTitleBytes),
		"actionIds":                 schema{"type": "array", "items": strategyIDSchema()},
		"rank":                      schema{"type": "integer", "minimum": 1},
		"feasible":                  schema{"type": "boolean"},
		"completeness":              strategyCompletenessSchema(),
		"violations":                schema{"type": "array", "items": strategyConstraintViolationSchema()},
		"warnings":                  schema{"type": "array", "items": strategyConstraintViolationSchema()},
		"missingInputs":             schema{"type": "array", "items": closeNonBlankStringSchema()},
		"unsupportedElections":      schema{"type": "array", "items": closeNonBlankStringSchema()},
		"resourceAllocations":       schema{"type": "array", "items": resourceAlloc},
		"bucketLedgers":             schema{"type": "array", "items": bucketLedger},
		"cashFlowSummary":           cashFlowSummary,
		"netWorthImpact":            schema{"$ref": "#/$defs/StrategyBalance"},
		"taxSummary":                taxSummary,
		"mandateCompliance":         mandateCompliance,
		"goalImpacts":               schema{"type": "array", "items": goalImpact},
		"assumptionsAndUncertainty": schema{"type": "array", "items": closeNonBlankStringSchema()},
		"tradeoffsVsBaseline":       strategyTradeoffDeltaSchema(),
		"tradeoffsVsAlternatives":   schema{"type": "array", "items": pairwiseTradeoff},
		"decisionRecordDraft":       governanceDecisionRecordPayloadSchema(),
	}, "strategyId", "strategyName", "actionIds", "rank", "feasible", "completeness", "violations", "warnings", "missingInputs", "unsupportedElections", "resourceAllocations", "bucketLedgers", "cashFlowSummary", "netWorthImpact", "taxSummary", "mandateCompliance", "goalImpacts", "assumptionsAndUncertainty", "tradeoffsVsBaseline", "tradeoffsVsAlternatives")
}

func strategyBoundRevisionDiffSchema() schema {
	return objectSchema(schema{
		"domain":           strategyTextSchema(planning.StrategyMaxIDBytes),
		"id":               strategyTextSchema(planning.StrategyMaxRefBytes),
		"expectedRevision": strategyTextSchema(planning.StrategyMaxRefBytes),
		"revision":         strategyTextSchema(planning.StrategyMaxRefBytes),
		"status": schema{
			"type": "string",
			"enum": []string{"changed", "archived", "missing"},
		},
	}, "domain", "id", "expectedRevision", "status")
}

func strategyResultCommonDefs() schema {
	return schema{
		"StrategyUSD":               planwire.USDSchema(),
		"StrategyNonNegativeUSD":    nonNegativeUSDSchema(),
		"StrategyPositiveUSD":       positiveUSDSchema(),
		"StrategyBalance":           strategyBalanceDefSchema(),
		"StrategyBoundRevision":     strategyBoundRevisionSchema(),
		"StrategyResourceLimit":     strategyResourceLimitSchema(),
		"StrategyBucketLimit":       strategyBucketLimitSchema(),
		"StrategyYTDBucketInput":    strategyYTDBucketInputSchema(),
		"StrategyEvaluationContext": strategyEvaluationContextSchema(),
	}
}

func strategyContractSchema(root schema, name string, request bool) {
	fields := root["properties"].(schema)
	switch name {
	case "extract-candidate-actions":
		if request {
			root["$defs"] = schema{
				"StrategyNonNegativeUSD": nonNegativeUSDSchema(),
				"StrategyPositiveUSD":    positiveUSDSchema(),
			}
			nonNegRef := func() schema { return schema{"$ref": "#/$defs/StrategyNonNegativeUSD"} }
			posRef := func() schema { return schema{"$ref": "#/$defs/StrategyPositiveUSD"} }

			fields["asOf"] = otherAssetCivilDateSchema()
			fields["scenario"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
			fields["baselinePlanId"] = goalsCanonicalIDSchema()
			fields["cashHorizonThroughMonth"] = strategyYearMonthSchema()
			fields["alertMaterialityUsd"] = nonNegRef()

			cc := fields["cashCalendar"].(schema)["properties"].(schema)
			cc["throughMonth"] = strategyYearMonthSchema()
			cc["reserveFloor"] = nonNegRef()

			rothExclusions := []string{"state_tax", "preferential_gains", "niit", "itemized_deductions", "irmaa_appeal"}
			rc := fields["rothConversion"].(schema)["properties"].(schema)
			rc["scenario"] = schema{"type": "string", "minLength": 1}
			rc["sourceId"] = schema{"type": "string", "minLength": 1}
			rc["destinationId"] = schema{"type": "string", "minLength": 1}
			rc["month"] = schema{"type": "integer", "minimum": 1, "maximum": 12}
			rc["amounts"] = schema{"type": "array", "maxItems": 16, "items": nonNegRef()}
			rc["requiredTaxTreatments"] = schema{"type": "array", "items": schema{"type": "string", "enum": rothExclusions}}

			loanID := schema{"type": "string", "pattern": "^[a-z0-9][a-z0-9-]{0,63}$"}
			apr := schema{"type": "number", "minimum": 0, "maximum": 1, "multipleOf": 0.000001}
			dp := fields["debtPayoff"].(schema)["properties"].(schema)
			dp["extraMonthlyPayment"] = nonNegRef()
			saved := dp["savedLoans"].(schema)["items"].(schema)["properties"].(schema)
			saved["loanId"] = loanID
			saved["apr"] = apr
			saved["minPayment"] = nonNegRef()
			inline := dp["inlineLoans"].(schema)["items"].(schema)["properties"].(schema)
			inline["id"] = loanID
			inline["balance"] = posRef()
			inline["apr"] = apr
			inline["minPayment"] = nonNegRef()

			mrSchema := fields["mortgageRefinance"].(schema)
			mr := mrSchema["properties"].(schema)
			mr["loanId"] = schema{"type": "string", "minLength": 1}
			mr["currentBalance"] = nonNegRef()
			rate := func() schema { return schema{"type": "number", "minimum": 0, "maximum": 1} }
			term := func() schema { return schema{"type": "integer", "minimum": 1, "maximum": 600} }
			mr["currentAnnualRate"] = rate()
			mr["newAnnualRate"] = rate()
			mr["currentRemainingMonths"] = term()
			mr["newTermMonths"] = term()
			mr["currentMonthlyPI"] = posRef()
			mr["closingCostMode"] = schema{"type": "string", "enum": []string{"upfront_cash", "rolled_in"}}
			mr["closingCosts"] = nonNegRef()
			mr["discountPoints"] = nonNegRef()
			mr["currentPMI"] = mortgagePMIQuoteSchema()
			mr["newPMI"] = mortgagePMIQuoteSchema()
			mr["horizonMonths"] = schema{"type": "integer", "minimum": 0, "maximum": 600}
			mr["specialCircumstances"] = schema{
				"type":        "array",
				"uniqueItems": true,
				"items": schema{"type": "string", "enum": []string{
					"adjustable_rate", "balloon", "cash_out", "fha_or_va",
					"interest_only", "opportunity_cost", "prepayment_penalty", "tax_deduction",
				}},
			}
			mrSchema["oneOf"] = []schema{
				{"required": []string{"loanId"}, "properties": schema{"currentBalance": false}},
				{"required": []string{"currentBalance", "currentAnnualRate", "currentRemainingMonths"}, "properties": schema{"loanId": false}},
				{"properties": schema{"loanId": false, "currentBalance": false}},
			}

			rmdSchema := fields["rmd"].(schema)
			rmd := rmdSchema["properties"].(schema)
			rmd["scenarioId"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
			rmd["ownerId"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
			rmd["accountIds"] = schema{
				"type":        "array",
				"minItems":    1,
				"uniqueItems": true,
				"items":       schema{"type": "string", "minLength": 1, "pattern": `\S`},
			}
			rmd["ownerBirthDate"] = otherAssetCivilDateSchema()
			rmdAcct := rmd["accounts"].(schema)["items"].(schema)["properties"].(schema)
			rmdAcct["id"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
			rmdAcct["type"] = schema{"type": "string", "enum": []string{"traditional_ira", "workplace_pretax"}}
			rmdAcct["priorDecemberBalance"] = nonNegRef()
			rmdAcct["annualReturnBps"] = schema{"type": "integer", "minimum": -10000, "maximum": 10000}
			rmdAcct["soleSpouseBirthDate"] = otherAssetCivilDateSchema()
			rmd["accounts"].(schema)["minItems"] = 1
			rmdQCD := rmd["qcdElections"].(schema)["items"].(schema)["properties"].(schema)
			rmdQCD["accountId"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
			rmdQCD["date"] = otherAssetCivilDateSchema()
			rmdQCD["amount"] = posRef()
			rmdQCD["qualification"] = schema{"type": "string", "enum": []string{"direct_eligible_charity_no_offset"}}
			rmd["specialCircumstances"] = schema{
				"type":        "array",
				"uniqueItems": true,
				"items": schema{"type": "string", "enum": []string{
					"beneficiary_change", "cross_account_rmd_funding", "first_year_april_deferral",
					"inherited_account", "mixed_ira_basis", "ongoing_sep_simple",
					"post_70_5_deduction_offset", "split_interest_qcd", "still_working_deferral",
				}},
			}
			rmdSchema["anyOf"] = []schema{
				{"required": []string{"scenarioId"}},
				{"required": []string{"ownerBirthDate", "accounts"}},
				{"required": []string{"ownerBirthDate", "accountIds"}},
			}
			rmdSchema["dependentRequired"] = schema{
				"includeSavedQcds": []string{"scenarioId"},
			}

			refineHouseholdRiskOptionsSchema(fields["householdRisk"].(schema)["properties"].(schema), nonNegRef, posRef)

			gf := fields["goalFeasibility"].(schema)["properties"].(schema)
			gf["planId"] = goalsCanonicalIDSchema()
			gfIDList := func() schema {
				return schema{
					"type":        "array",
					"minItems":    1,
					"uniqueItems": true,
					"items":       goalsCanonicalIDSchema(),
				}
			}
			gf["goalIds"] = gfIDList()
			gf["includeLifeEventIds"] = gfIDList()
			gf["hypotheticalLifeEventIds"] = gfIDList()
			gf["assumptionSensitivity"] = objectSchema(schema{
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
				"monthlySavingsDelta": objectSchema(schema{
					"status": schema{"const": "known"},
					"value":  planwire.USDSchema(),
				}, "status", "value"),
			})
			gf["realEstateMarketValues"] = schema{
				"type":                 "object",
				"propertyNames":        schema{"pattern": realEstateSlugPattern},
				"additionalProperties": nonNegRef(),
			}
			gf["symbolPrices"] = schema{
				"type":                 "object",
				"propertyNames":        schema{"minLength": 1, "pattern": `\S`},
				"additionalProperties": positiveUnitPriceSchema(),
			}
			return
		}

		root["$defs"] = schema{
			"StrategyUSD":         planwire.USDSchema(),
			"StrategyPositiveUSD": positiveUSDSchema(),
			"StrategyNonZeroUSD":  strategyNonZeroUSDSchema(),
			"StrategyBalance":     strategyBalanceDefSchema(),
		}
		fields["asOf"] = otherAssetCivilDateSchema()
		fields["householdStateDigest"] = documentSHA256Schema()
		fields["completeness"] = strategyCompletenessSchema()
		fields["actions"] = schema{"type": "array", "items": strategyCandidateActionSchema()}
		fields["missingInputs"] = schema{"type": "array", "items": closeNonBlankStringSchema()}

		sectionsSchema := fields["sourceSections"].(schema)
		sectionsSchema["minItems"] = 14
		sectionsSchema["maxItems"] = 14
		secFields := sectionsSchema["items"].(schema)["properties"].(schema)
		secFields["section"] = schema{"type": "string", "enum": []string{
			"cash_calendar", "bill_variance", "tax_loss_harvesting",
			"roth_conversion", "debt_payoff", "mortgage_refinance",
			"rmd_qcd", "social_security", "education_529",
			"hsa_strategy", "healthcare_bridge", "household_risk",
			"goal_feasibility", "tax_year_position",
		}}
		secFields["status"] = schema{"type": "string", "enum": []string{
			"ready", "incomplete", "insufficient_input",
			"not_applicable", "unsupported", "not_connected",
		}}
		secFields["opportunityCount"] = schema{"type": "integer", "minimum": 0}
		secFields["detailOp"] = closeNonBlankStringSchema()
		secDiagFields := secFields["diagnostics"].(schema)["items"].(schema)["properties"].(schema)
		secDiagFields["code"] = closeNonBlankStringSchema()
		secDiagFields["message"] = closeNonBlankStringSchema()

		diagFields := fields["diagnostics"].(schema)["items"].(schema)["properties"].(schema)
		diagFields["code"] = closeNonBlankStringSchema()
		diagFields["message"] = closeNonBlankStringSchema()

	case "evaluate-composite-strategies":
		if request {
			root["$defs"] = schema{
				"StrategyUSD":              planwire.USDSchema(),
				"StrategyNonNegativeUSD":   nonNegativeUSDSchema(),
				"StrategyPositiveUSD":      positiveUSDSchema(),
				"StrategyNonZeroUSD":       strategyNonZeroUSDSchema(),
				"StrategyBalance":          strategyBalanceDefSchema(),
				"CandidateFinancialAction": strategyCandidateActionSchema(),
				"CompositeStrategy":        strategyCompositeStrategySchema(),
				"StrategyResourceLimit":    strategyResourceLimitSchema(),
				"StrategyBucketLimit":      strategyBucketLimitSchema(),
				"StrategyYTDBucketInput":   strategyYTDBucketInputSchema(),
			}
			fields["asOf"] = otherAssetCivilDateSchema()
			fields["baselinePlanId"] = goalsCanonicalIDSchema()
			fields["cashHorizonThroughMonth"] = strategyYearMonthSchema()
			fields["allocationBandBreachSeverity"] = strategyAllocationBreachSeveritySchema()
			fields["filingStatus"] = strategyFilingStatusSchema()
			fields["baselineTaxableOrdinaryIncome"] = schema{"$ref": "#/$defs/StrategyNonNegativeUSD"}
			fields["taxpayerBirthDates"] = schema{
				"type":                 "object",
				"propertyNames":        strategyIDSchema(),
				"additionalProperties": otherAssetCivilDateSchema(),
			}
			fields["priorYearEmployerFICAWages"] = schema{
				"type":                 "object",
				"propertyNames":        strategyIDSchema(),
				"additionalProperties": schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
			}
			fields["hsaCoverageTier"] = schema{
				"type":                 "object",
				"propertyNames":        strategyIDSchema(),
				"additionalProperties": strategyHSACoverageTierSchema(),
			}
			fields["ytdBuckets"] = schema{"type": "array", "items": schema{"$ref": "#/$defs/StrategyYTDBucketInput"}}
			fields["resourceLimits"] = schema{"type": "array", "items": schema{"$ref": "#/$defs/StrategyResourceLimit"}}
			fields["bucketLimits"] = schema{"type": "array", "items": schema{"$ref": "#/$defs/StrategyBucketLimit"}}
			fields["requiredTaxTreatments"] = schema{
				"type":        "array",
				"uniqueItems": true,
				"items":       strategyRequiredTaxTreatmentSchema(),
			}
			fields["actions"] = schema{
				"type":     "array",
				"maxItems": planning.StrategyMaxActionsPerRequest,
				"items":    schema{"$ref": "#/$defs/CandidateFinancialAction"},
			}
			fields["strategies"] = schema{
				"type":     "array",
				"minItems": 1,
				"maxItems": planning.StrategyMaxStrategiesPerRequest,
				"items":    schema{"$ref": "#/$defs/CompositeStrategy"},
			}
			root["required"] = []string{"asOf", "strategies"}
			return
		}

		root["$defs"] = strategyResultCommonDefs()
		fields["asOf"] = otherAssetCivilDateSchema()
		fields["householdStateDigest"] = documentSHA256Schema()
		fields["taxRulesVersion"] = strategyTextSchema(planning.StrategyMaxIDBytes)
		fields["mandateRevision"] = strategyTextSchema(planning.StrategyMaxRefBytes)
		fields["baselinePlanRevision"] = strategyTextSchema(planning.StrategyMaxRefBytes)
		fields["rankingBasis"] = schema{"type": "array", "minItems": 1, "items": closeNonBlankStringSchema()}
		fields["baseline"] = strategyBaselineSummarySchema()
		fields["evaluations"] = schema{"type": "array", "minItems": 1, "items": strategyEvaluationSchema()}
		fields["receipt"] = strategyEvaluationReceiptSchema()

	case "check-strategy-staleness":
		if request {
			root["$defs"] = schema{
				"StrategyUSD":               planwire.USDSchema(),
				"StrategyNonNegativeUSD":    nonNegativeUSDSchema(),
				"StrategyPositiveUSD":       positiveUSDSchema(),
				"StrategyNonZeroUSD":        strategyNonZeroUSDSchema(),
				"StrategyBalance":           strategyBalanceDefSchema(),
				"StrategyBoundRevision":     strategyBoundRevisionSchema(),
				"StrategyResourceLimit":     strategyResourceLimitSchema(),
				"StrategyBucketLimit":       strategyBucketLimitSchema(),
				"StrategyYTDBucketInput":    strategyYTDBucketInputSchema(),
				"StrategyEvaluationContext": strategyEvaluationContextSchema(),
				"StrategyEvaluationReceipt": strategyEvaluationReceiptSchema(),
				"CandidateFinancialAction":  strategyCandidateActionSchema(),
				"CompositeStrategy":         strategyCompositeStrategySchema(),
			}
			fields["asOf"] = otherAssetCivilDateSchema()
			fields["receipt"] = schema{"$ref": "#/$defs/StrategyEvaluationReceipt"}
			fields["strategyId"] = strategyIDSchema()
			fields["actions"] = schema{
				"type":     "array",
				"maxItems": planning.StrategyMaxActionsPerRequest,
				"items":    schema{"$ref": "#/$defs/CandidateFinancialAction"},
			}
			fields["strategy"] = schema{"$ref": "#/$defs/CompositeStrategy"}
			root["required"] = []string{"asOf", "receipt"}
			return
		}

		root["$defs"] = strategyResultCommonDefs()
		fields["asOf"] = otherAssetCivilDateSchema()
		fields["receiptAsOf"] = otherAssetCivilDateSchema()
		fields["receiptIntegrityDigest"] = baselinePrefixedSHA256Schema()
		fields["status"] = strategyStalenessStatusSchema()
		fields["reasons"] = schema{"type": "array", "items": strategyStalenessReasonSchema()}
		fields["previousHouseholdDigest"] = documentSHA256Schema()
		fields["currentHouseholdDigest"] = documentSHA256Schema()
		fields["changedBoundRevisions"] = schema{"type": "array", "items": strategyBoundRevisionDiffSchema()}
		fields["expiredActionIds"] = schema{"type": "array", "items": strategyIDSchema()}
		fields["reevaluatedStrategyId"] = strategyIDSchema()
		fields["reevaluatedEvaluation"] = strategyEvaluationSchema()
		fields["reevaluatedReceipt"] = strategyEvaluationReceiptSchema()

	case "generate-candidate-strategies":
		if request {
			root["$defs"] = schema{
				"StrategyUSD":              planwire.USDSchema(),
				"StrategyNonNegativeUSD":   nonNegativeUSDSchema(),
				"StrategyPositiveUSD":      positiveUSDSchema(),
				"StrategyNonZeroUSD":       strategyNonZeroUSDSchema(),
				"StrategyBalance":          strategyBalanceDefSchema(),
				"CandidateFinancialAction": strategyCandidateActionSchema(),
				"CompositeStrategy":        strategyCompositeStrategySchema(),
				"StrategyResourceLimit":    strategyResourceLimitSchema(),
				"StrategyBucketLimit":      strategyBucketLimitSchema(),
				"StrategyYTDBucketInput":   strategyYTDBucketInputSchema(),
			}
			fields["asOf"] = otherAssetCivilDateSchema()
			fields["scenario"] = schema{"type": "string", "minLength": 1, "pattern": `\S`}
			fields["baselinePlanId"] = goalsCanonicalIDSchema()
			fields["cashHorizonThroughMonth"] = strategyYearMonthSchema()
			fields["alertMaterialityUsd"] = schema{"$ref": "#/$defs/StrategyNonNegativeUSD"}
			fields["allocationBandBreachSeverity"] = strategyAllocationBreachSeveritySchema()
			fields["filingStatus"] = strategyFilingStatusSchema()
			fields["baselineTaxableOrdinaryIncome"] = schema{"$ref": "#/$defs/StrategyNonNegativeUSD"}
			fields["taxpayerBirthDates"] = schema{
				"type":                 "object",
				"propertyNames":        strategyIDSchema(),
				"additionalProperties": otherAssetCivilDateSchema(),
			}
			fields["priorYearEmployerFICAWages"] = schema{
				"type":                 "object",
				"propertyNames":        strategyIDSchema(),
				"additionalProperties": schema{"$ref": "#/$defs/StrategyNonNegativeUSD"},
			}
			fields["hsaCoverageTier"] = schema{
				"type":                 "object",
				"propertyNames":        strategyIDSchema(),
				"additionalProperties": strategyHSACoverageTierSchema(),
			}
			fields["ytdBuckets"] = schema{"type": "array", "items": schema{"$ref": "#/$defs/StrategyYTDBucketInput"}}
			fields["resourceLimits"] = schema{"type": "array", "items": schema{"$ref": "#/$defs/StrategyResourceLimit"}}
			fields["bucketLimits"] = schema{"type": "array", "items": schema{"$ref": "#/$defs/StrategyBucketLimit"}}
			fields["requiredTaxTreatments"] = schema{
				"type":        "array",
				"uniqueItems": true,
				"items":       strategyRequiredTaxTreatmentSchema(),
			}
			fields["customActions"] = schema{
				"type":     "array",
				"maxItems": planning.StrategyMaxActionsPerRequest,
				"items":    schema{"$ref": "#/$defs/CandidateFinancialAction"},
			}
			fields["customStrategies"] = schema{
				"type":     "array",
				"maxItems": planning.StrategyMaxStrategiesPerRequest,
				"items":    schema{"$ref": "#/$defs/CompositeStrategy"},
			}
			fields["maxCandidateActions"] = schema{
				"type":    "integer",
				"minimum": 1,
				"maximum": planning.StrategyGenerateMaxCandidateActions,
			}
			fields["maxActionsPerStrategy"] = schema{
				"type":    "integer",
				"minimum": 1,
				"maximum": planning.StrategyGenerateMaxActionsPerStrategy,
			}
			fields["maxGeneratedStrategies"] = schema{
				"type":    "integer",
				"minimum": 1,
				"maximum": planning.StrategyGenerateMaxGeneratedStrategies,
			}
			fields["maxEvaluatedCombinations"] = schema{
				"type":    "integer",
				"minimum": 1,
				"maximum": planning.StrategyGenerateMaxEvaluatedCombinations,
			}
			root["required"] = []string{"asOf"}
			return
		}

		defs := strategyResultCommonDefs()
		defs["StrategyNonZeroUSD"] = strategyNonZeroUSDSchema()
		root["$defs"] = defs

		fields["asOf"] = otherAssetCivilDateSchema()
		fields["householdStateDigest"] = documentSHA256Schema()
		fields["taxRulesVersion"] = strategyTextSchema(planning.StrategyMaxIDBytes)
		fields["mandateRevision"] = strategyTextSchema(planning.StrategyMaxRefBytes)
		fields["baselinePlanRevision"] = strategyTextSchema(planning.StrategyMaxRefBytes)
		fields["optimalityClaim"] = schema{
			"type":  "string",
			"const": planning.StrategyGenerateOptimalityClaim,
		}
		fields["rankingBasis"] = schema{"type": "array", "minItems": 1, "items": closeNonBlankStringSchema()}
		fields["searchSpaceSummary"] = objectSchema(schema{
			"candidatePoolCount":    schema{"type": "integer", "minimum": 0, "maximum": planning.StrategyGenerateMaxCandidateActions},
			"totalPossibleSubsets":  schema{"type": "integer", "minimum": 0},
			"combinationsEvaluated": schema{"type": "integer", "minimum": 0, "maximum": planning.StrategyGenerateMaxEvaluatedCombinations},
			"prunedInfeasibleCount": schema{"type": "integer", "minimum": 0},
			"truncatedByBounds":     schema{"type": "boolean"},
		}, "candidatePoolCount", "totalPossibleSubsets", "combinationsEvaluated", "prunedInfeasibleCount", "truncatedByBounds")
		fields["baseline"] = strategyBaselineSummarySchema()
		fields["candidateActions"] = schema{"type": "array", "items": strategyCandidateActionSchema()}
		fields["generatedStrategies"] = schema{"type": "array", "items": strategyCompositeStrategySchema()}
		fields["evaluations"] = schema{"type": "array", "items": strategyEvaluationSchema()}
		fields["receipt"] = strategyEvaluationReceiptSchema()
	}
}
