package cli

import (
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

const closeCategorySlugPattern = `^[a-z0-9][a-z0-9-]{0,63}$`

func init() {
	for _, name := range []string{
		"close-month",
		"household-deadlines",
		"monthly-close-status",
		"net-worth-bridge",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			closeContractSchema(root, opName, request)
		})
	}
}

func closeMonthSchema() schema {
	return schema{
		"type":    "string",
		"pattern": mandateMonthPattern,
	}
}

func closeBalanceSchema() schema {
	return schema{
		"oneOf": []schema{
			objectSchema(schema{"status": schema{"const": "unknown"}}, "status"),
			objectSchema(schema{"status": schema{"const": "known"}, "value": planwire.USDSchema()}, "status", "value"),
		},
	}
}

func closeCurrencyAmountSchema() schema {
	return objectSchema(schema{
		"currency": schema{"type": "string", "pattern": `^[A-Z]{3}$`},
		"amount":   schema{"type": "string", "pattern": `^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`},
	}, "currency", "amount")
}

func closeBalanceSheetSleeveIDSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.BalanceSheetSleeveCash,
			planning.BalanceSheetSleeveInvestments,
			planning.BalanceSheetSleeveDebt,
			planning.BalanceSheetSleeveRealEstate,
			planning.BalanceSheetSleeveOtherAssets,
		},
	}
}

func closeMonthlyStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.MonthlyCloseStatusOpen,
			planning.MonthlyCloseStatusNeedsReconciliation,
			planning.MonthlyCloseStatusReady,
			planning.MonthlyCloseStatusClosed,
		},
	}
}

func closeSLOStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": planning.CanonicalMonthlyCloseSLOStatuses(),
	}
}

func closeSLOSummarySchema() schema {
	return objectSchema(schema{
		"policyRevision":       sharedCounterRevisionSchema(),
		"reportingTimezone":    sharedNonBlankStringSchema(),
		"earliestEligibleDate": sharedCivilDateSchema(),
		"targetCloseDate":      sharedCivilDateSchema(),
		"escalationDate":       sharedCivilDateSchema(),
		"sloStatus":            closeSLOStatusSchema(),
		"eligibleToClose":      schema{"type": "boolean"},
		"closedAsOf":           sharedCivilDateSchema(),
	}, "policyRevision", "reportingTimezone", "earliestEligibleDate", "targetCloseDate", "escalationDate", "sloStatus", "eligibleToClose")
}

func closeGateCodeSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.MonthlyCloseGateBudgetClose,
			planning.MonthlyCloseGateBankReconciliation,
			planning.MonthlyCloseGateCardStatements,
			planning.MonthlyCloseGateQuoteFreshness,
			planning.MonthlyCloseGateSweepReview,
			planning.MonthlyCloseGateMandateCompliance,
			planning.MonthlyCloseGateFinancialCompleteness,
		},
	}
}

func closeGateStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.MonthlyCloseGateStatusPass,
			planning.MonthlyCloseGateStatusFail,
			planning.MonthlyCloseGateStatusWarn,
			planning.MonthlyCloseGateStatusNotApplicable,
		},
	}
}

func closeGateResultSchema() schema {
	return objectSchema(schema{
		"code":     closeGateCodeSchema(),
		"blocking": schema{"type": "boolean"},
		"status":   closeGateStatusSchema(),
		"message":  sharedNonBlankStringSchema(),
		"details": schema{
			"type":  "array",
			"items": schema{"type": "string", "minLength": 1},
		},
	}, "code", "blocking", "status", "message")
}

func closeBalanceSheetAccountSchema() schema {
	return objectSchema(schema{
		"sleeve":        closeBalanceSheetSleeveIDSchema(),
		"source":        sharedNonBlankStringSchema(),
		"id":            sharedNonBlankStringSchema(),
		"date":          sharedCivilDateSchema(),
		"native":        closeCurrencyAmountSchema(),
		"value":         closeBalanceSchema(),
		"missingReason": sharedNonBlankStringSchema(),
	}, "sleeve", "source", "id", "value")
}

func closeBalanceSheetSleeveSchema() schema {
	return objectSchema(schema{
		"knownTotal":   planwire.USDSchema(),
		"total":        closeBalanceSchema(),
		"accountCount": schema{"type": "integer", "minimum": 0},
		"missingCount": schema{"type": "integer", "minimum": 0},
		"complete":     schema{"type": "boolean"},
	}, "knownTotal", "total", "accountCount", "missingCount", "complete")
}

func closeBalanceSheetSchema() schema {
	return objectSchema(schema{
		"asOf":             sharedCivilDateSchema(),
		"currency":         schema{"type": "string", "const": "USD"},
		"complete":         schema{"type": "boolean"},
		"knownAssets":      nonNegativeUSDSchema(),
		"knownLiabilities": nonNegativeUSDSchema(),
		"knownNetWorth":    planwire.USDSchema(),
		"netWorth":         closeBalanceSchema(),
		"cash":             closeBalanceSheetSleeveSchema(),
		"investments":      closeBalanceSheetSleeveSchema(),
		"debt":             closeBalanceSheetSleeveSchema(),
		"realEstate":       closeBalanceSheetSleeveSchema(),
		"otherAssets":      closeBalanceSheetSleeveSchema(),
		"accounts": schema{
			"type":  "array",
			"items": closeBalanceSheetAccountSchema(),
		},
		"missingValuationRefs": schema{
			"type":  "array",
			"items": sharedNonBlankStringSchema(),
		},
	}, "asOf", "currency", "complete", "knownAssets", "knownLiabilities", "knownNetWorth", "netWorth", "cash", "investments", "debt", "realEstate", "otherAssets", "accounts", "missingValuationRefs")
}

func closeSweepSummarySchema() schema {
	return objectSchema(schema{
		"readiness":            schema{"type": "string", "enum": []string{"ready", "provisional", "incomplete"}},
		"quoteDate":            sharedCivilDateSchema(),
		"throughDate":          sharedCivilDateSchema(),
		"destinationAccountId": sharedNonBlankStringSchema(),
		"reserveFloor":         nonNegativeUSDSchema(),
		"shareBps":             schema{"type": "integer", "minimum": planning.MinMonthlyCloseSweepShareBps, "maximum": planning.MaxMonthlyCloseSweepShareBps},
		"surplus":              closeBalanceSchema(),
		"proposedTransfer":     closeBalanceSchema(),
		"limitingConstraint":   schema{"type": "string", "enum": []string{"household", "source", "both"}},
		"missingInputs": schema{
			"type":  "array",
			"items": sharedNonBlankStringSchema(),
		},
	}, "readiness", "quoteDate", "throughDate", "reserveFloor", "shareBps", "surplus", "proposedTransfer", "missingInputs")
}

func closeMandateSummarySchema() schema {
	return objectSchema(schema{
		"asOf":            sharedCivilDateSchema(),
		"mandateRevision": sharedCounterRevisionSchema(),
		"overallStatus":   mandateOverallStatusSchema(),
		"complete":        schema{"type": "boolean"},
		"summary":         mandateComplianceSummarySchema(),
	}, "asOf", "mandateRevision", "overallStatus", "complete", "summary")
}

func closeReviewSummarySchema() schema {
	return objectSchema(schema{
		"scenario":       sharedNonBlankStringSchema(),
		"asOf":           sharedCivilDateSchema(),
		"cashSource":     sharedNonBlankStringSchema(),
		"engineVersion":  sharedNonBlankStringSchema(),
		"netWorth":       planwire.USDSchema(),
		"liquidNetWorth": planwire.USDSchema(),
		"cash":           planwire.USDSchema(),
		"stocks":         planwire.USDSchema(),
		"warnings": schema{
			"type":  "array",
			"items": schema{"type": "string"},
		},
	}, "scenario", "asOf", "cashSource", "engineVersion", "netWorth", "liquidNetWorth", "cash", "stocks", "warnings")
}

func closeCompletenessSummarySchema() schema {
	return objectSchema(schema{
		"period":             sourcesDateRangeSchema(),
		"asOf":               sharedCivilDateSchema(),
		"status":             reconciliationCompletenessStatusSchema(),
		"closeReady":         schema{"type": "boolean"},
		"strictReconciled":   schema{"type": "boolean"},
		"openBlockingCount":  sharedNonNegativeIntSchema(),
		"authorizedCount":    sharedNonNegativeIntSchema(),
		"pendingSettlements": sharedNonNegativeIntSchema(),
		"missingCoverageRefs": schema{
			"type":  "array",
			"items": sourcesTargetRefSchema(""),
		},
	}, "period", "asOf", "status", "closeReady", "strictReconciled", "openBlockingCount", "authorizedCount", "pendingSettlements", "missingCoverageRefs")
}

func closeMonthlyClosePayloadSchema() schema {
	return objectSchema(schema{
		"month":          closeMonthSchema(),
		"monthStart":     sharedCivilDateSchema(),
		"monthEnd":       sharedCivilDateSchema(),
		"closedAsOf":     sharedCivilDateSchema(),
		"snapshotDigest": sharedSHA256HexSchema(),
		"domainDigests": schema{
			"type":                 "object",
			"minProperties":        1,
			"propertyNames":        sharedNonBlankStringSchema(),
			"additionalProperties": sharedSHA256HexSchema(),
		},
		"gates": schema{
			"type":     "array",
			"minItems": planning.MonthlyCloseGateCount,
			"maxItems": planning.MonthlyCloseGateCountWithCompleteness,
			"items":    closeGateResultSchema(),
		},
		"balanceSheet":        closeBalanceSheetSchema(),
		"sweepSummary":        closeSweepSummarySchema(),
		"mandateSummary":      closeMandateSummarySchema(),
		"reviewSummary":       closeReviewSummarySchema(),
		"completenessSummary": closeCompletenessSummarySchema(),
		"restatement":         closeRestatementMetaSchema(),
		"notes": schema{
			"type":      "string",
			"maxLength": planning.MonthlyCloseMaxNotesBytes,
		},
	}, "month", "monthStart", "monthEnd", "closedAsOf", "snapshotDigest", "domainDigests", "gates", "balanceSheet")
}

func refineCloseSharedRequestFields(fields schema) {
	fields["month"] = closeMonthSchema()
	fields["asOf"] = sharedCivilDateSchema()
	fields["asOfInstant"] = sharedRFC3339DateTimeSchema()
	fields["applyClosePolicy"] = schema{"type": "boolean"}
	fields["quoteMaxAgeDays"] = schema{
		"type":    "integer",
		"minimum": planning.MinMonthlyCloseQuoteMaxAgeDays,
		"maximum": planning.MaxMonthlyCloseQuoteMaxAgeDays,
	}
	fields["scenario"] = sharedNonBlankStringSchema()
	fields["realEstateMarketValues"] = schema{
		"type":                 "object",
		"propertyNames":        schema{"pattern": realEstateSlugPattern},
		"additionalProperties": nonNegativeUSDSchema(),
	}
	fields["sweepThroughDate"] = sharedCivilDateSchema()
	fields["sweepAccountId"] = sharedTrimmedSingleLineSchema()
	fields["sweepReserveFloor"] = nonNegativeUSDSchema()
	fields["sweepShareBps"] = schema{
		"type":    "integer",
		"minimum": planning.MinMonthlyCloseSweepShareBps,
		"maximum": planning.MaxMonthlyCloseSweepShareBps,
	}
	fields["symbolPrices"] = schema{
		"type":                 "object",
		"propertyNames":        sharedNonBlankStringSchema(),
		"additionalProperties": positiveUnitPriceSchema(),
	}
	nonBlankSymbols := schema{
		"type":  "array",
		"items": sharedNonBlankStringSchema(),
	}
	fields["employerSymbols"] = nonBlankSymbols
	fields["excludeDiversifiedSymbols"] = nonBlankSymbols
	fields["includeCompleteness"] = schema{"type": "boolean"}
	fields["requireFinancialCompleteness"] = schema{"type": "boolean"}
	fields["allowAuthorizedExceptions"] = schema{"type": "boolean"}
	fields["completenessExcludedTargets"] = schema{
		"type":     "array",
		"maxItems": reconciliationMaxFilterEntries,
		"items":    sourcesTargetRefSchema(""),
	}
	fields["completenessExcludedDomains"] = schema{
		"type":     "array",
		"maxItems": reconciliationMaxFilterEntries,
		"items":    reconciliationCompletenessDomainSchema(),
	}
}

func closeNetWorthBridgeRealEstateMapSchema() schema {
	return schema{
		"type":                 "object",
		"propertyNames":        schema{"pattern": realEstateSlugPattern},
		"additionalProperties": nonNegativeUSDSchema(),
	}
}

func closeNetWorthBridgeExtraCategoriesSchema() schema {
	return schema{
		"type": "array",
		"items": schema{
			"type":    "string",
			"pattern": closeCategorySlugPattern,
		},
	}
}

func closeNetWorthBridgeSleeveDeltaSchema() schema {
	return objectSchema(schema{
		"opening":  planwire.USDSchema(),
		"closing":  planwire.USDSchema(),
		"delta":    planwire.USDSchema(),
		"complete": schema{"type": "boolean"},
	}, "opening", "closing", "delta", "complete")
}

func closeNetWorthBridgeResidualItemSchema() schema {
	return objectSchema(schema{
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
		"amount": planwire.USDSchema(),
		"reason": sharedNonBlankStringSchema(),
		"detail": schema{"type": "string"},
	}, "sleeve", "amount", "reason")
}

func closeDeadlineCategorySchema() schema {
	return schema{
		"type": "string",
		"enum": planning.CanonicalDeadlineCategories(),
	}
}

func closeDeadlineItemSchema() schema {
	return objectSchema(schema{
		"id":            sharedNonBlankStringSchema(),
		"category":      closeDeadlineCategorySchema(),
		"subtype":       sharedNonBlankStringSchema(),
		"dueDate":       sharedCivilDateSchema(),
		"statutoryDate": sharedCivilDateSchema(),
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
		"title":           sharedNonBlankStringSchema(),
		"description":     sharedNonBlankStringSchema(),
		"amount":          closeBalanceSchema(),
		"paidAmount":      nonNegativeUSDSchema(),
		"remainingAmount": nonNegativeUSDSchema(),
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
		"source":    sharedNonBlankStringSchema(),
		"sourceId":  sharedNonBlankStringSchema(),
		"owner":     sharedNonBlankStringSchema(),
		"authority": sharedNonBlankStringSchema(),
		"taxYear":   schema{"type": "integer", "minimum": 1899, "maximum": 2200},
	}, "id", "category", "dueDate", "status", "severity", "title", "amount")
}

func closeContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "close-month":
			refineVersionedEnvelopeSchema(root, closeMonthlyClosePayloadSchema(), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "monthly-close-status":
			fields := root["properties"].(schema)
			fields["month"] = closeMonthSchema()
			fields["monthStart"] = sharedCivilDateSchema()
			fields["monthEnd"] = sharedCivilDateSchema()
			fields["asOf"] = sharedCivilDateSchema()
			fields["resolvedAsOf"] = sharedCivilDateSchema()
			fields["resolvedReportingTimezone"] = sharedNonBlankStringSchema()
			fields["status"] = closeMonthlyStatusSchema()
			fields["canClose"] = schema{"type": "boolean"}
			fields["blockers"] = schema{"type": "array", "items": sharedNonBlankStringSchema()}
			fields["gates"] = schema{
				"type":     "array",
				"minItems": planning.MonthlyCloseGateCount,
				"maxItems": planning.MonthlyCloseGateCountWithCompleteness,
				"items":    closeGateResultSchema(),
			}
			fields["balanceSheet"] = closeBalanceSheetSchema()
			fields["sweepSummary"] = closeSweepSummarySchema()
			fields["mandateSummary"] = closeMandateSummarySchema()
			fields["reviewSummary"] = closeReviewSummarySchema()
			fields["completenessSummary"] = closeCompletenessSummarySchema()
			fields["closeSlo"] = closeSLOSummarySchema()
			fields["sloStatus"] = closeSLOStatusSchema()
			refineVersionedEnvelopeSchema(fields["closedRecord"].(schema), closeMonthlyClosePayloadSchema(), civilDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
			fields["recentClosedMonths"] = schema{"type": "array", "items": closeMonthSchema()}
			fields["currentSnapshotDigest"] = sharedSHA256HexSchema()
			fields["changedSinceClose"] = schema{"type": "boolean"}
			fields["changedDomainsSinceClose"] = schema{"type": "array", "items": sharedNonBlankStringSchema()}
		case "net-worth-bridge":
			fields := root["properties"].(schema)
			fields["fromDate"] = sharedCivilDateSchema()
			fields["toDate"] = sharedCivilDateSchema()
			fields["fromCloseMonth"] = closeMonthSchema()
			fields["toCloseMonth"] = closeMonthSchema()
			fields["currency"] = schema{"type": "string", "const": "USD"}
			fields["complete"] = schema{"type": "boolean"}
			fields["reconciledToCent"] = schema{"type": "boolean", "const": true}
			fields["openingNetWorth"] = closeBalanceSchema()
			fields["closingNetWorth"] = closeBalanceSchema()
			fields["netWorthChange"] = closeBalanceSchema()
			fields["sleeves"] = objectSchema(schema{
				"cash":        closeNetWorthBridgeSleeveDeltaSchema(),
				"investments": closeNetWorthBridgeSleeveDeltaSchema(),
				"debt":        closeNetWorthBridgeSleeveDeltaSchema(),
				"realEstate":  closeNetWorthBridgeSleeveDeltaSchema(),
				"otherAssets": closeNetWorthBridgeSleeveDeltaSchema(),
			}, "cash", "investments", "debt", "realEstate", "otherAssets")
			fields["residualBreakdown"] = schema{
				"type":  "array",
				"items": closeNetWorthBridgeResidualItemSchema(),
			}
			fields["missingInputs"] = schema{
				"type":  "array",
				"items": sharedNonBlankStringSchema(),
			}
		case "household-deadlines":
			fields := root["properties"].(schema)
			fields["from"] = sharedCivilDateSchema()
			fields["through"] = sharedCivilDateSchema()
			fields["asOf"] = sharedCivilDateSchema()
			fields["complete"] = schema{"type": "boolean"}
			fields["count"] = schema{"type": "integer", "minimum": 0}
			fields["overdueCount"] = schema{"type": "integer", "minimum": 0}
			fields["criticalCount"] = schema{"type": "integer", "minimum": 0}
			fields["countsByCategory"] = schema{
				"type": "array",
				"items": objectSchema(schema{
					"category": closeDeadlineCategorySchema(),
					"count":    schema{"type": "integer", "minimum": 0},
				}, "category", "count"),
			}
			fields["deadlines"] = schema{
				"type":  "array",
				"items": closeDeadlineItemSchema(),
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
	case "monthly-close-status":
		refineCloseSharedRequestFields(fields)
	case "close-month":
		refineCloseSharedRequestFields(fields)
		fields["idempotent"] = schema{"type": "boolean"}
		fields["standingAuth"] = standingAuthContextSchema()
		fields["notes"] = schema{
			"type":      "string",
			"maxLength": planning.MonthlyCloseMaxNotesBytes,
		}
		fields["actorEntityId"] = sharedProvenanceIDSchema()
		fields["sourceDocId"] = sharedProvenanceIDSchema()
		fields["proposalId"] = sharedProvenanceIDSchema()
	case "net-worth-bridge":
		clear(root)
		root["oneOf"] = []schema{
			objectSchema(schema{
				"fromDate":                   sharedCivilDateSchema(),
				"toDate":                     sharedCivilDateSchema(),
				"fromRealEstateMarketValues": closeNetWorthBridgeRealEstateMapSchema(),
				"toRealEstateMarketValues":   closeNetWorthBridgeRealEstateMapSchema(),
				"extraTaxAndFeeCategories":   closeNetWorthBridgeExtraCategoriesSchema(),
			}, "fromDate", "toDate"),
			objectSchema(schema{
				"fromCloseMonth":           closeMonthSchema(),
				"toCloseMonth":             closeMonthSchema(),
				"extraTaxAndFeeCategories": closeNetWorthBridgeExtraCategoriesSchema(),
			}, "fromCloseMonth", "toCloseMonth"),
		}
	case "household-deadlines":
		fields["from"] = sharedCivilDateSchema()
		fields["through"] = sharedCivilDateSchema()
		fields["asOf"] = sharedCivilDateSchema()
		fields["categories"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       closeDeadlineCategorySchema(),
		}
		fields["scenario"] = sharedNonBlankStringSchema()
		fields["owners"] = schema{
			"type": "array",
			"items": objectSchema(schema{
				"id":        sharedTrimmedSingleLineSchema(),
				"birthDate": sharedCivilDateSchema(),
			}, "id", "birthDate"),
		}
		fields["includeStatutoryDefaults"] = schema{"type": "boolean"}
		fields["estateReviewIntervalYears"] = schema{
			"type":    "integer",
			"minimum": planning.MinEstateReviewIntervalYears,
			"maximum": planning.MaxEstateReviewIntervalYears,
		}
	}
}
