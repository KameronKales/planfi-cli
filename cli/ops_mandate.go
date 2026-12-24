package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

const (
	mandateMonthPattern = `^(19|20|21)[0-9]{2}-(0[1-9]|1[0-2])$`
)

func init() {
	registerOperation(operation[planning.SaveHouseholdMandateRequest, planning.VersionedEnvelope[planning.HouseholdMandate]](
		"mandate",
		"save-household-mandate",
		"Create, replace, or monotonically re-adopt the singleton household Financial Constitution (HouseholdMandate/v1) with exact-cent USD thresholds, 10000-bps allocation targets, canonical tax priority order, and optimistic expectedRevision locking.",
		"write",
	))
	registerOperation(operation[planning.GetHouseholdMandateRequest, planning.VersionedEnvelope[planning.HouseholdMandate]](
		"mandate",
		"get-household-mandate",
		"Read the current active singleton HouseholdMandate envelope, or resolve the active mandate bi-temporally as of an optional YYYY-MM-DD civil date.",
		"read",
	))
	registerOperation(operation[planning.ArchiveHouseholdMandateRequest, planning.VersionedEnvelope[planning.HouseholdMandate]](
		"mandate",
		"archive-household-mandate",
		"Tombstone the active singleton HouseholdMandate at its observed expectedRevision while preserving immutable revision history for bi-temporal replay and audit-log inspection.",
		"write",
	))
	registerOperation(operation[planning.EvaluateMandateRequest, planning.EvaluateMandateResult](
		"mandate",
		"evaluate-mandate",
		"Evaluate deterministic single-snapshot compliance across all 5 canonical HouseholdMandate policy rules (cash_reserve, monthly_invest_target, allocation_targets, max_single_stock, umbrella_coverage) as of a YYYY-MM-DD civil date.",
		"read",
	))

	registerOperationDispatcher(dispatchMandateOp)

	for _, name := range []string{
		"save-household-mandate",
		"get-household-mandate",
		"archive-household-mandate",
		"evaluate-mandate",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			mandateContractSchema(root, opName, request)
		})
	}
}

func dispatchMandateOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "save-household-mandate":
		var q planning.SaveHouseholdMandateRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveHouseholdMandate(ctx, q)
		})
		return res, err, true
	case "get-household-mandate":
		var q planning.GetHouseholdMandateRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetHouseholdMandate(ctx, q)
		})
		return res, err, true
	case "archive-household-mandate":
		var q planning.ArchiveHouseholdMandateRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveHouseholdMandate(ctx, q)
		})
		return res, err, true
	case "evaluate-mandate":
		var q planning.EvaluateMandateRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.EvaluateMandate(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}

func mandateAssetClassSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			"us_equity",
			"intl_equity",
			"bonds",
			"reit",
			"cash",
			"other",
		},
	}
}

func mandateTaxPriorityTokenSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.TaxPriorityEmergencyCash,
			planning.TaxPriorityHighInterestDebt,
			planning.TaxPriority401kMatch,
			planning.TaxPriorityHSA,
			planning.TaxPriorityRothIRA,
			planning.TaxPriority401kMax,
			planning.TaxPriority529,
			planning.TaxPriorityTaxableBrokerage,
		},
	}
}

func mandateTaxPriorityOrderSchema() schema {
	return schema{
		"type":        "array",
		"minItems":    1,
		"maxItems":    8,
		"uniqueItems": true,
		"items":       mandateTaxPriorityTokenSchema(),
		"description": "Ordered unique list of 1-8 canonical household tax-advantaged and reserve funding priority tokens.",
	}
}

func mandateFamilyPrioritiesSchema() schema {
	return schema{
		"type":        "array",
		"maxItems":    planning.HouseholdMandateMaxPriorities,
		"uniqueItems": true,
		"items": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.HouseholdMandateMaxPriorityBytes,
			"pattern":   `\S`,
		},
		"description": "Ordered unique list of 0-20 non-secret family planning priorities (each 1-160 UTF-8 bytes, nonblank, no control characters).",
	}
}

func mandateAllocationTargetSchema() schema {
	return objectSchema(schema{
		"assetClass": mandateAssetClassSchema(),
		"targetBps": schema{
			"type":        "integer",
			"minimum":     0,
			"maximum":     10000,
			"description": "Target allocation weight in exact integer basis points (0..10000); all entries must sum to exactly 10000 bps.",
		},
		"bandBps": schema{
			"type":        "integer",
			"minimum":     0,
			"maximum":     10000,
			"description": "Absolute drift tolerance band in exact integer basis points (0..10000).",
		},
	}, "assetClass", "targetBps", "bandBps")
}

func householdMandatePayloadSchema() schema {
	floor := nonNegativeUSDSchema()
	floor["description"] = "Minimum liquid deposit cash reserve floor in exact-cent USD (>= $0.00, <= $1,000,000,000.00)."
	target := nonNegativeUSDSchema()
	target["description"] = "Target liquid deposit cash reserve in exact-cent USD (>= cashReserveFloor, <= $1,000,000,000.00)."
	monthlyInvest := nonNegativeUSDSchema()
	monthlyInvest["description"] = "Monthly net external investment contribution target in exact-cent USD (>= $0.00, <= $1,000,000,000.00)."
	materiality := nonNegativeUSDSchema()
	materiality["description"] = "Minimum exact-cent USD variance threshold for flagging a rule breach or warning as material (>= $0.00, <= $1,000,000,000.00)."

	return objectSchema(schema{
		"cashReserveFloor":    floor,
		"cashReserveTarget":   target,
		"monthlyInvestTarget": monthlyInvest,
		"allocationTargets": schema{
			"type":        "array",
			"minItems":    1,
			"maxItems":    6,
			"items":       mandateAllocationTargetSchema(),
			"description": "1-6 unique asset-class allocation targets whose targetBps values sum to exactly 10000 bps, persisted sorted by ascending assetClass.",
		},
		"maxSingleStockBps": schema{
			"type":        "integer",
			"minimum":     1,
			"maximum":     10000,
			"description": "Maximum allowed non-diversified single-stock concentration in exact integer basis points (1..10000).",
		},
		"minUmbrellaCoverageRatioBps": schema{
			"type":        "integer",
			"minimum":     0,
			"maximum":     planning.HouseholdMandateMaxRatioBps,
			"description": "Minimum umbrella liability coverage ratio relative to net worth in exact integer basis points (0..100000, where 10000 = 1.00x net worth; 0 disables rule).",
		},
		"taxPriorityOrder":    mandateTaxPriorityOrderSchema(),
		"alertMaterialityUsd": materiality,
		"familyPriorities":    mandateFamilyPrioritiesSchema(),
	}, "cashReserveFloor", "cashReserveTarget", "monthlyInvestTarget", "allocationTargets", "maxSingleStockBps", "minUmbrellaCoverageRatioBps", "taxPriorityOrder", "alertMaterialityUsd", "familyPriorities")
}

func mandateRuleIDSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.MandateRuleCashReserve,
			planning.MandateRuleMonthlyInvestTarget,
			planning.MandateRuleAllocationTargets,
			planning.MandateRuleMaxSingleStock,
			planning.MandateRuleUmbrellaCoverage,
		},
	}
}

func mandateRuleStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.MandateStatusPass,
			planning.MandateStatusWarn,
			planning.MandateStatusBreach,
			planning.MandateStatusIncomplete,
			planning.MandateStatusNotApplicable,
		},
	}
}

func mandateOverallStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.MandateStatusPass,
			planning.MandateStatusWarn,
			planning.MandateStatusBreach,
			planning.MandateStatusIncomplete,
		},
	}
}

func mandateAllocationEvaluationSchema() schema {
	return objectSchema(schema{
		"assetClass":  mandateAssetClassSchema(),
		"targetBps":   schema{"type": "integer", "minimum": 0, "maximum": 10000},
		"bandBps":     schema{"type": "integer", "minimum": 0, "maximum": 10000},
		"actualBps":   schema{"type": "integer", "minimum": 0, "maximum": 10000},
		"driftBps":    schema{"type": "integer", "minimum": -10000, "maximum": 10000},
		"observedUsd": nonNegativeUSDSchema(),
		"targetUsd":   nonNegativeUSDSchema(),
		"varianceUsd": planwire.USDSchema(),
		"status": schema{
			"type": "string",
			"enum": []string{
				planning.MandateStatusPass,
				planning.MandateStatusWarn,
				planning.MandateStatusBreach,
			},
		},
		"material": schema{"type": "boolean"},
	}, "assetClass", "targetBps", "bandBps", "actualBps", "driftBps", "observedUsd", "targetUsd", "varianceUsd", "status", "material")
}

func mandateRuleDiagnosticSchema() schema {
	return objectSchema(schema{
		"code":       schema{"type": "string", "minLength": 1},
		"subjectRef": schema{"type": "string", "minLength": 1},
		"message":    schema{"type": "string", "minLength": 1},
	}, "code", "message")
}

func mandateRuleEvaluationSchema() schema {
	return objectSchema(schema{
		"ruleId":               mandateRuleIDSchema(),
		"status":               mandateRuleStatusSchema(),
		"material":             schema{"type": "boolean"},
		"observedUsd":          riskBalanceSchema(planwire.USDSchema()),
		"targetUsd":            riskBalanceSchema(nonNegativeUSDSchema()),
		"varianceUsd":          riskBalanceSchema(planwire.USDSchema()),
		"secondaryVarianceUsd": riskBalanceSchema(planwire.USDSchema()),
		"observedBps":          schema{"type": "integer", "minimum": 0},
		"targetBps":            schema{"type": "integer", "minimum": 0, "maximum": planning.HouseholdMandateMaxRatioBps},
		"varianceBps":          schema{"type": "integer"},
		"subjectRef":           schema{"type": "string", "minLength": 1},
		"message":              schema{"type": "string", "minLength": 1},
		"allocationDetails": schema{
			"type":     "array",
			"minItems": 1,
			"items":    mandateAllocationEvaluationSchema(),
		},
		"diagnostics": schema{
			"type":  "array",
			"items": mandateRuleDiagnosticSchema(),
		},
	}, "ruleId", "status", "material", "observedUsd", "targetUsd", "varianceUsd", "message", "diagnostics")
}

func mandateComplianceSummarySchema() schema {
	ruleCount := schema{"type": "integer", "minimum": 0, "maximum": planning.MandateRuleCount}
	return objectSchema(schema{
		"totalRules":          schema{"type": "integer", "const": planning.MandateRuleCount},
		"passCount":           ruleCount,
		"warnCount":           ruleCount,
		"breachCount":         ruleCount,
		"incompleteCount":     ruleCount,
		"notApplicableCount":  ruleCount,
		"materialBreachCount": ruleCount,
		"materialWarnCount":   ruleCount,
	}, "totalRules", "passCount", "warnCount", "breachCount", "incompleteCount", "notApplicableCount", "materialBreachCount", "materialWarnCount")
}

func refineEvaluateMandateRequestSchema(fields schema) {
	fields["asOf"] = otherAssetCivilDateSchema()
	fields["month"] = schema{
		"type":        "string",
		"pattern":     mandateMonthPattern,
		"description": "Optional YYYY-MM calendar month for monthly_invest_target evaluation (must not be after asOf's month; defaults to asOf[:7]).",
	}
	fields["accountIds"] = schema{
		"type":        "array",
		"minItems":    1,
		"uniqueItems": true,
		"items":       ownershipLabelSchema(),
		"description": "Optional subset of active investment account IDs to evaluate for allocation_targets.",
	}
	fields["realEstateMarketValues"] = schema{
		"type":                 "object",
		"propertyNames":        schema{"pattern": realEstateSlugPattern},
		"additionalProperties": nonNegativeUSDSchema(),
		"description":          "Optional caller-supplied civil-date market values keyed by saved real estate property slug (never falls back to purchasePrice).",
	}
	fields["netWorthOverrideUsd"] = nonNegativeUSDSchema()
	fields["symbolPrices"] = schema{
		"type":                 "object",
		"propertyNames":        schema{"minLength": 1, "pattern": `\S`},
		"additionalProperties": positiveUnitPriceSchema(),
		"description":          "Optional positive unit price overrides keyed by ticker symbol.",
	}
	nonBlankStringArray := schema{
		"type":  "array",
		"items": schema{"type": "string", "minLength": 1, "pattern": `\S`},
	}
	fields["employerSymbols"] = nonBlankStringArray
	fields["excludeDiversifiedSymbols"] = nonBlankStringArray
	fields["liquidCashOverrideUsd"] = nonNegativeUSDSchema()
}

func mandateGoalAlignmentSummarySchema() schema {
	return objectSchema(schema{
		"activeGoalCount":               schema{"type": "integer", "minimum": 1},
		"emergencyReserveGoalCount":     schema{"type": "integer", "minimum": 0},
		"conflictCount":                 schema{"type": "integer", "minimum": 0},
		"emergencyReserveGoalTargetUsd": riskBalanceSchema(nonNegativeUSDSchema()),
		"emergencyReserveAlignment": schema{
			"type": "string",
			"enum": []string{
				planning.MandateGoalAlignmentAligned,
				planning.MandateGoalAlignmentBelowTarget,
				planning.MandateGoalAlignmentBelowFloor,
				planning.MandateGoalAlignmentIncomplete,
				planning.MandateGoalAlignmentNotApplicable,
			},
		},
		"emergencyReserveVarianceFloorUsd":  riskBalanceSchema(planwire.USDSchema()),
		"emergencyReserveVarianceTargetUsd": riskBalanceSchema(planwire.USDSchema()),
		"totalPlannedMonthlyUsd":            nonNegativeUSDSchema(),
		"plannedMonthlyInvestmentUsd":       nonNegativeUSDSchema(),
		"monthlyInvestTargetUsd":            nonNegativeUSDSchema(),
		"monthlyInvestVarianceUsd":          planwire.USDSchema(),
		"monthlyInvestAlignment": schema{
			"type": "string",
			"enum": []string{
				planning.MandateGoalAlignmentAligned,
				planning.MandateGoalAlignmentBelowTarget,
				planning.MandateGoalAlignmentNotApplicable,
			},
		},
		"taxPriorityAlignment": schema{
			"type": "string",
			"enum": []string{
				planning.MandateGoalAlignmentAligned,
				planning.MandateGoalAlignmentMisaligned,
				planning.MandateGoalAlignmentNotApplicable,
			},
		},
		"alignedTaxPriorityTokens": schema{
			"type":        "array",
			"maxItems":    8,
			"uniqueItems": true,
			"items":       mandateTaxPriorityTokenSchema(),
		},
		"diagnostics": schema{
			"type":  "array",
			"items": mandateRuleDiagnosticSchema(),
		},
	},
		"activeGoalCount",
		"emergencyReserveGoalCount",
		"conflictCount",
		"emergencyReserveGoalTargetUsd",
		"emergencyReserveAlignment",
		"totalPlannedMonthlyUsd",
		"plannedMonthlyInvestmentUsd",
		"monthlyInvestTargetUsd",
		"monthlyInvestVarianceUsd",
		"monthlyInvestAlignment",
		"taxPriorityAlignment",
		"alignedTaxPriorityTokens",
		"diagnostics",
	)
}

func refineEvaluateMandateResultSchema(fields schema) {
	fields["asOf"] = otherAssetCivilDateSchema()
	fields["month"] = schema{"type": "string", "pattern": mandateMonthPattern}
	fields["snapshotDigest"] = schema{"type": "string", "minLength": 1}
	fields["mandateRevision"] = ownershipCounterRevisionSchema()
	fields["mandateEffectiveAt"] = otherAssetCivilDateSchema()
	fields["alertMaterialityUsd"] = nonNegativeUSDSchema()
	fields["taxPriorityOrder"] = mandateTaxPriorityOrderSchema()
	fields["familyPriorities"] = mandateFamilyPrioritiesSchema()
	fields["overallStatus"] = mandateOverallStatusSchema()
	fields["complete"] = schema{"type": "boolean"}
	fields["summary"] = mandateComplianceSummarySchema()
	fields["rules"] = schema{
		"type":        "array",
		"minItems":    planning.MandateRuleCount,
		"maxItems":    planning.MandateRuleCount,
		"items":       mandateRuleEvaluationSchema(),
		"description": "Fixed 5-rule evaluation results in canonical order: cash_reserve, monthly_invest_target, allocation_targets, max_single_stock, umbrella_coverage.",
	}
	fields["goalAlignment"] = mandateGoalAlignmentSummarySchema()
}

func mandateContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "save-household-mandate", "get-household-mandate":
			refineDocumentEnvelopeSchema(root, householdMandatePayloadSchema(), string(planning.EnvelopeStatusActive))
			root["properties"].(schema)["effectiveAt"] = otherAssetCivilDateSchema()
		case "archive-household-mandate":
			refineDocumentEnvelopeSchema(root, householdMandatePayloadSchema(), string(planning.EnvelopeStatusTombstoned))
			root["properties"].(schema)["effectiveAt"] = otherAssetCivilDateSchema()
		case "evaluate-mandate":
			refineEvaluateMandateResultSchema(root["properties"].(schema))
		}
		return
	}

	fields, _ := root["properties"].(schema)
	switch name {
	case "save-household-mandate":
		refineDocumentMutationEnvelopeFields(fields)
		fields["effectiveAt"] = otherAssetCivilDateSchema()
		fields["payload"] = householdMandatePayloadSchema()
	case "get-household-mandate":
		fields["asOf"] = otherAssetCivilDateSchema()
	case "archive-household-mandate":
		refineDocumentMutationEnvelopeFields(fields)
		fields["effectiveAt"] = otherAssetCivilDateSchema()
	case "evaluate-mandate":
		refineEvaluateMandateRequestSchema(fields)
	}
}
