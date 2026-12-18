package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

const (
	obligationLast4Pattern            = `^[0-9]{4}$`
	obligationPaymentMethodRefPattern = `^(account|card):[a-z0-9][a-z0-9._-]{0,63}$`
	obligationPortalURLPattern        = `^https://[^\s/@?#]+(?:[/?#][^\s]*)?$`
)

func init() {
	registerOperation(operation[planning.PropertySummaryRequest, planning.PropertySummaryResult](
		"loans",
		"property-summary",
		"Return a single-snapshot read-only per-house continuity dossier uniting §121 cost basis, redacted C2 documents, C1 titling, deduplicated mortgages/escrow/PMI, linked recurring bills, payment plumbing, and completeness gaps.",
		"read",
	))
	registerOperationDispatcher(dispatchPropertySummaryOp)
	registerOperationSchema("property-summary", propertySummarySchema)
}

func dispatchPropertySummaryOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "property-summary":
		var q planning.PropertySummaryRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.PropertySummary(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}

func propertyDocumentSummarySchema() schema {
	// Explicitly omits raw DocumentRef.uri via additionalProperties: false.
	return objectSchema(schema{
		"id": documentIDSchema(),
		"kind": schema{
			"type": "string",
			"enum": []string{
				string(planning.DocumentKindTrust),
				string(planning.DocumentKindWill),
				string(planning.DocumentKindPOA),
				string(planning.DocumentKindDeed),
				string(planning.DocumentKindPolicyDec),
				string(planning.DocumentKind1040),
				string(planning.DocumentKindW2),
				string(planning.DocumentKindPaystub),
				string(planning.DocumentKindStatement),
				string(planning.DocumentKindCapitalImprovement),
			},
		},
		"title":         documentTextSchema(),
		"effectiveDate": ownershipDateSchema(),
		"expiresOn":     ownershipDateSchema(),
		"verifiedAt":    documentUTCInstantSchema(),
		"status": schema{
			"type": "string",
			"enum": []string{
				string(planning.CheckDocumentStatusCurrent),
				string(planning.CheckDocumentStatusUnverified),
				string(planning.CheckDocumentStatusExpired),
			},
		},
	}, "id", "kind", "title", "effectiveDate", "status")
}

func propertyPaymentAccountRefSchema() schema {
	return objectSchema(schema{
		"accountId": schema{"type": "string", "pattern": realEstateSlugPattern},
		"status":    schema{"type": "string", "enum": []string{"known", "declared_only"}},
		"viaCardId": schema{"type": "string", "pattern": cardSlugPattern},
	}, "accountId", "status")
}

func propertyPaymentCardRefSchema() schema {
	return objectSchema(schema{
		"cardId":                 schema{"type": "string", "pattern": cardSlugPattern},
		"name":                   schema{"type": "string", "minLength": 1, "maxLength": 160},
		"autopayAccountId":       schema{"type": "string", "pattern": realEstateSlugPattern},
		"primaryHolderEntityRef": ownershipEntityRefSchema(),
		"authorizedUserEntityRefs": schema{
			"type":        "array",
			"maxItems":    20,
			"uniqueItems": true,
			"items":       ownershipEntityRefSchema(),
		},
	}, "cardId", "name")
}

func propertyIdentitySummarySchema() schema {
	return objectSchema(schema{
		"id":           schema{"type": "string", "pattern": realEstateSlugPattern},
		"name":         schema{"type": "string", "minLength": 1, "maxLength": 120},
		"kind":         schema{"type": "string", "enum": []string{"primary_residence", "rental", "converted_residence"}},
		"owner":        schema{"type": "string", "minLength": 1, "maxLength": 120},
		"purchaseDate": ownershipDateSchema(),
		"archived":     schema{"type": "boolean"},
		"revision":     schema{"type": "string", "minLength": 1},
	}, "id", "name", "kind", "owner", "purchaseDate", "archived", "revision")
}

func propertyCostBasisSummarySchema() schema {
	return objectSchema(schema{
		"purchasePriceUsd":       positiveUSDSchema(),
		"closingCostsUsd":        nonNegativeUSDSchema(),
		"capitalImprovementsUsd": nonNegativeUSDSchema(),
		"costBasisAdjustmentUsd": planwire.USDSchema(),
		"adjustedBasisUsd":       nonNegativeUSDSchema(),
		"capitalImprovementDocs": schema{
			"type":  "array",
			"items": propertyDocumentSummarySchema(),
		},
		"basisAuditStatus": schema{
			"type": "string",
			"enum": []string{
				string(planning.PropertyBasisAuditDocumented),
				string(planning.PropertyBasisAuditUnverifiedReceipts),
				string(planning.PropertyBasisAuditMissingReceipts),
			},
		},
	}, "purchasePriceUsd", "closingCostsUsd", "capitalImprovementsUsd", "adjustedBasisUsd", "capitalImprovementDocs", "basisAuditStatus")
}

func propertyTitlingSummarySchema() schema {
	return objectSchema(schema{
		"currentTitling": ownershipTitleSchema(),
		"targetTitling":  ownershipTitleSchema(),
		"fundingStatus": schema{
			"type": "string",
			"enum": []string{
				string(planning.OwnershipFundingFunded),
				string(planning.OwnershipFundingPending),
				string(planning.OwnershipFundingIntentionallyOutside),
			},
		},
		"owners": schema{
			"type":     "array",
			"minItems": 1,
			"items":    ownershipShareSchema(),
		},
		"beneficiaries": ownershipBeneficiariesSchema(),
		"verifiedAsOf":  ownershipDateSchema(),
		"entities": schema{
			"type":  "array",
			"items": ownershipHouseholdEntityPayloadSchema(),
		},
	}, "currentTitling", "targetTitling", "fundingStatus", "owners", "entities")
}

func propertyMortgageSummarySchema() schema {
	return objectSchema(schema{
		"loanId":               schema{"type": "string", "pattern": lenderLoanSlugPattern},
		"date":                 ownershipDateSchema(),
		"archived":             schema{"type": "boolean"},
		"status":               schema{"type": "string", "enum": []string{"open", "not_open_as_of", "archived"}},
		"remainingDebtUsd":     planwire.USDSchema(),
		"escrowBalanceUsd":     planwire.USDSchema(),
		"monthlyPIUsd":         positiveUSDSchema(),
		"activeMonthlyPMIUsd":  nonNegativeUSDSchema(),
		"autopayAccountId":     schema{"type": "string", "pattern": realEstateSlugPattern},
		"autopayAccountStatus": schema{"type": "string", "enum": []string{"known", "declared_only", "unconfigured"}},
		"escrowDisbursementsYtd": schema{
			"type": "array",
			"items": objectSchema(schema{
				"category": schema{"type": "string", "minLength": 1},
				"count":    schema{"type": "integer", "minimum": 1},
				"totalUsd": nonNegativeUSDSchema(),
			}, "category", "count", "totalUsd"),
		},
	}, "loanId", "date", "archived", "status", "autopayAccountStatus", "escrowDisbursementsYtd")
}

func propertyBillSummarySchema() schema {
	return objectSchema(schema{
		"id":                     schema{"type": "string", "minLength": 1},
		"name":                   schema{"type": "string", "minLength": 1},
		"category":               schema{"type": "string"},
		"frequency":              schema{"type": "string", "enum": []string{"weekly", "monthly", "quarterly", "annual"}},
		"amountUsd":              positiveUSDSchema(),
		"startDate":              ownershipDateSchema(),
		"endDate":                ownershipDateSchema(),
		"status":                 schema{"type": "string", "enum": []string{"active", "upcoming", "ended"}},
		"annualizedUsd":          positiveUSDSchema(),
		"provider":               schema{"type": "string", "minLength": 1, "maxLength": 120},
		"accountNumberLast4":     schema{"type": "string", "pattern": obligationLast4Pattern},
		"autopay":                schema{"type": "boolean"},
		"paymentMethodRef":       schema{"type": "string", "pattern": obligationPaymentMethodRefPattern},
		"portalUrl":              schema{"type": "string", "format": "uri", "maxLength": 2048, "pattern": obligationPortalURLPattern},
		"notes":                  schema{"type": "string", "maxLength": 1024},
		"resolvedPaymentAccount": propertyPaymentAccountRefSchema(),
		"resolvedCard":           propertyPaymentCardRefSchema(),
	}, "id", "name", "frequency", "amountUsd", "startDate", "status", "annualizedUsd")
}

func propertyRecurringCostSummarySchema() schema {
	return objectSchema(schema{
		"activeBillCount":                    schema{"type": "integer", "minimum": 0},
		"annualizedRecurringBillsUsd":        nonNegativeUSDSchema(),
		"monthlyEquivalentRecurringBillsUsd": nonNegativeUSDSchema(),
		"categoryBreakdown": schema{
			"type": "array",
			"items": objectSchema(schema{
				"category":             schema{"type": "string"},
				"billCount":            schema{"type": "integer", "minimum": 1},
				"annualizedUsd":        positiveUSDSchema(),
				"monthlyEquivalentUsd": nonNegativeUSDSchema(),
			}, "category", "billCount", "annualizedUsd", "monthlyEquivalentUsd"),
		},
	}, "activeBillCount", "annualizedRecurringBillsUsd", "monthlyEquivalentRecurringBillsUsd", "categoryBreakdown")
}

func propertyPaymentPlumbingSchema() schema {
	return objectSchema(schema{
		"accounts": schema{
			"type":  "array",
			"items": propertyPaymentAccountRefSchema(),
		},
		"cards": schema{
			"type":  "array",
			"items": propertyPaymentCardRefSchema(),
		},
	}, "accounts", "cards")
}

func propertyCompletenessSchema() schema {
	gapSchema := objectSchema(schema{
		"code": schema{
			"type": "string",
			"enum": []string{
				string(planning.PropertyGapMissingDeed),
				string(planning.PropertyGapUnverifiedDeed),
				string(planning.PropertyGapMissingOwnershipEdge),
				string(planning.PropertyGapPendingTrustRetitling),
				string(planning.PropertyGapUnverifiedTitle),
				string(planning.PropertyGapMissingImprovementReceipts),
				string(planning.PropertyGapUnverifiedImprovementReceipts),
				string(planning.PropertyGapMissingMortgageAutopay),
				string(planning.PropertyGapUnconfiguredBillAutopay),
				string(planning.PropertyGapMissingCardAutopay),
				string(planning.PropertyGapArchivedLinkedLoan),
				string(planning.PropertyGapLoanNotOpenAsOf),
			},
		},
		"subjectRef": schema{"type": "string", "minLength": 1},
		"message":    schema{"type": "string", "minLength": 1},
	}, "code", "subjectRef", "message")
	return objectSchema(schema{
		"complete": schema{"type": "boolean"},
		"gaps": schema{
			"type":  "array",
			"items": gapSchema,
		},
	}, "complete", "gaps")
}

func propertySummaryItemSchema() schema {
	return objectSchema(schema{
		"property":  propertyIdentitySummarySchema(),
		"costBasis": propertyCostBasisSummarySchema(),
		"deedDocs": schema{
			"type":  "array",
			"items": propertyDocumentSummarySchema(),
		},
		"otherLinkedDocs": schema{
			"type":  "array",
			"items": propertyDocumentSummarySchema(),
		},
		"titling": propertyTitlingSummarySchema(),
		"mortgages": schema{
			"type":  "array",
			"items": propertyMortgageSummarySchema(),
		},
		"totalMortgageDebtUsd":  planwire.USDSchema(),
		"totalEscrowBalanceUsd": planwire.USDSchema(),
		"recurringBills": schema{
			"type":  "array",
			"items": propertyBillSummarySchema(),
		},
		"recurringCostSummary": propertyRecurringCostSummarySchema(),
		"paymentPlumbing":      propertyPaymentPlumbingSchema(),
		"completeness":         propertyCompletenessSchema(),
	}, "property", "costBasis", "deedDocs", "otherLinkedDocs", "mortgages", "totalMortgageDebtUsd", "recurringBills", "recurringCostSummary", "paymentPlumbing", "completeness")
}

func propertySummarySchema(root schema, request bool) {
	fields := root["properties"].(schema)
	if request {
		asOf := otherAssetCivilDateSchema()
		asOf["description"] = "Inclusive valuation and audit cutoff civil date (YYYY-MM-DD, 1900-2199)."
		fields["asOf"] = asOf
		fields["propertyId"] = schema{
			"type":        "string",
			"pattern":     realEstateSlugPattern,
			"description": "Optional saved property ID; returns that single property (including if archived) or not_found.",
		}
		fields["includeArchived"] = schema{
			"type":        "boolean",
			"description": "When propertyId is omitted, include archived properties alongside active properties.",
		}
		return
	}
	fields["asOf"] = otherAssetCivilDateSchema()
	fields["properties"] = schema{
		"type":  "array",
		"items": propertySummaryItemSchema(),
	}
}
