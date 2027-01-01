package cli

import (
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/planning"
)

const taxStateCodePattern = `^[A-Z]{2}$`

func init() {
	for _, name := range []string{
		"save-tax-year-position",
		"get-tax-year-position",
		"list-tax-year-positions",
		"archive-tax-year-position",
		"save-private-business-k1",
		"get-private-business-k1",
		"list-private-business-k1s",
		"archive-private-business-k1",
		"project-tax-year-position",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			taxContractSchema(root, opName, request)
		})
	}
}

func taxYearIntSchema() schema {
	return schema{
		"type":    "integer",
		"minimum": planning.TaxYearPositionMinTaxYear,
		"maximum": planning.TaxYearPositionMaxTaxYear,
	}
}

func taxSlugSchema() schema {
	return schema{
		"type":    "string",
		"pattern": realEstateSlugPattern,
	}
}

func taxStateCodeSchema() schema {
	return schema{
		"type":      "string",
		"minLength": 2,
		"maxLength": 2,
		"pattern":   taxStateCodePattern,
	}
}

func taxFilingStatusSchema() schema {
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

func taxJurisdictionSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.TaxJurisdictionFederal,
			planning.TaxJurisdictionState,
		},
	}
}

func taxWithholdingSourceSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.TaxWithholdingSourceW2,
			planning.TaxWithholdingSource1099Int,
			planning.TaxWithholdingSource1099Div,
			planning.TaxWithholdingSource1099B,
			planning.TaxWithholdingSource1099R,
			planning.TaxWithholdingSource1099NEC,
			planning.TaxWithholdingSourceK1,
			planning.TaxWithholdingSourceOther,
		},
	}
}

func taxPriorYearSafeHarborSchema() schema {
	return objectSchema(schema{
		"returnFiled":         schema{"type": "boolean"},
		"totalTax":            nonNegativeUSDSchema(),
		"agi":                 nonNegativeUSDSchema(),
		"sourceDocumentRefId": sharedProvenanceIDSchema(),
	}, "returnFiled", "totalTax", "agi")
}

func taxYearCarryforwardsSchema() schema {
	return objectSchema(schema{
		"shortTermCapitalLoss": nonNegativeUSDSchema(),
		"longTermCapitalLoss":  nonNegativeUSDSchema(),
		"charitableDeduction":  nonNegativeUSDSchema(),
		"passiveActivityLoss":  nonNegativeUSDSchema(),
		"sourceDocumentRefId":  sharedProvenanceIDSchema(),
	})
}

func taxEstimatedTaxPaymentSchema() schema {
	return objectSchema(schema{
		"id":           taxSlugSchema(),
		"jurisdiction": taxJurisdictionSchema(),
		"stateCode":    taxStateCodeSchema(),
		"quarter": schema{
			"type":    "integer",
			"minimum": 1,
			"maximum": 4,
		},
		"paymentDate": sharedCivilDateSchema(),
		"amount":      positiveUSDSchema(),
		"bankPostingFitid": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.TaxYearPositionMaxFITIDRunes,
			"pattern":   `\S`,
		},
		"documentRefId": sharedProvenanceIDSchema(),
		"notes": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.TaxYearPositionMaxPaymentNotesBytes,
			"pattern":   `\S`,
		},
	}, "id", "jurisdiction", "quarter", "paymentDate", "amount")
}

func taxWithholdingSnapshotSchema() schema {
	return objectSchema(schema{
		"id":                         taxSlugSchema(),
		"source":                     taxWithholdingSourceSchema(),
		"jurisdiction":               taxJurisdictionSchema(),
		"stateCode":                  taxStateCodeSchema(),
		"asOf":                       sharedCivilDateSchema(),
		"grossIncome":                nonNegativeUSDSchema(),
		"taxWithheld":                nonNegativeUSDSchema(),
		"additionalMedicareWithheld": nonNegativeUSDSchema(),
		"earnerId": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.TaxYearPositionMaxEarnerIDRunes,
			"pattern":   `\S`,
		},
		"documentRefId": sharedProvenanceIDSchema(),
	}, "id", "source", "jurisdiction", "asOf", "taxWithheld")
}

func taxYearDeductionsAndCreditsSchema() schema {
	return objectSchema(schema{
		"aboveTheLineDeductions":        nonNegativeUSDSchema(),
		"stateAndLocalTaxesPaid":        nonNegativeUSDSchema(),
		"nonBrokerageCharitableCash":    nonNegativeUSDSchema(),
		"nonBrokerageCharitableNonCash": nonNegativeUSDSchema(),
		"otherItemizedDeductions":       nonNegativeUSDSchema(),
		"nonrefundableTaxCredits":       nonNegativeUSDSchema(),
		"refundableTaxCredits":          nonNegativeUSDSchema(),
	})
}

func taxYearPositionPayloadSchema() schema {
	return objectSchema(schema{
		"taxYear":             taxYearIntSchema(),
		"filingStatus":        taxFilingStatusSchema(),
		"priorYearSafeHarbor": taxPriorYearSafeHarborSchema(),
		"carryforwards":       taxYearCarryforwardsSchema(),
		"estimatedTaxPayments": schema{
			"type":     "array",
			"maxItems": planning.TaxYearPositionMaxEstimatedPayments,
			"items":    taxEstimatedTaxPaymentSchema(),
		},
		"withholdingSnapshots": schema{
			"type":     "array",
			"maxItems": planning.TaxYearPositionMaxWithholdingSnapshots,
			"items":    taxWithholdingSnapshotSchema(),
		},
		"deductionsAndCredits":           taxYearDeductionsAndCreditsSchema(),
		"estimatedCurrentYearFederalTax": nonNegativeUSDSchema(),
		"documentRefIds": schema{
			"type":        "array",
			"maxItems":    planning.TaxYearPositionMaxDocumentRefIDs,
			"uniqueItems": true,
			"items":       sharedProvenanceIDSchema(),
		},
		"notes": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.TaxYearPositionMaxNotesBytes,
			"pattern":   `\S`,
		},
	}, "taxYear")
}

func taxK1EntityFormSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.PrivateBusinessK1EntityFormPartnership1065,
			planning.PrivateBusinessK1EntityFormSCorp1120S,
			planning.PrivateBusinessK1EntityFormTrustEstate1041,
		},
	}
}

func taxK1StatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.PrivateBusinessK1StatusEstimated,
			planning.PrivateBusinessK1StatusFinal,
			planning.PrivateBusinessK1StatusAmended,
		},
	}
}

func taxK1ProjectedStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.PrivateBusinessK1StatusEstimated,
			planning.PrivateBusinessK1StatusFinal,
			planning.PrivateBusinessK1StatusAmended,
			planning.TaxYearK1StatusMissing,
		},
	}
}

func taxK1ActivityTypeSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.PrivateBusinessK1ActivityNonPassive,
			planning.PrivateBusinessK1ActivityPassive,
		},
	}
}

func taxK1CapitalAccountMethodSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.PrivateBusinessCapitalMethodTaxBasis,
			planning.PrivateBusinessCapitalMethodSCorpStockBasis,
		},
	}
}

func taxPrivateBusinessK1ItemsSchema() schema {
	return objectSchema(schema{
		"ordinaryBusinessIncome":    planwire.USDSchema(),
		"netRentalRealEstateIncome": planwire.USDSchema(),
		"otherNetRentalIncome":      planwire.USDSchema(),
		"guaranteedPayments":        nonNegativeUSDSchema(),
		"interestIncome":            nonNegativeUSDSchema(),
		"ordinaryDividends":         nonNegativeUSDSchema(),
		"qualifiedDividends":        nonNegativeUSDSchema(),
		"netShortTermCapitalGain":   planwire.USDSchema(),
		"netLongTermCapitalGain":    planwire.USDSchema(),
		"section1231Gain":           planwire.USDSchema(),
		"section179Deduction":       nonNegativeUSDSchema(),
		"qbiSection199AIncome":      planwire.USDSchema(),
		"distributions":             nonNegativeUSDSchema(),
		"federalTaxWithheld":        nonNegativeUSDSchema(),
		"stateTaxWithheld":          nonNegativeUSDSchema(),
		"stateCode":                 taxStateCodeSchema(),
	})
}

func taxPrivateBusinessCapitalAccountSchema() schema {
	return objectSchema(schema{
		"method":                   taxK1CapitalAccountMethodSchema(),
		"beginningCapital":         planwire.USDSchema(),
		"contributions":            nonNegativeUSDSchema(),
		"currentYearNetIncomeLoss": planwire.USDSchema(),
		"otherIncreaseDecrease":    planwire.USDSchema(),
		"distributions":            nonNegativeUSDSchema(),
		"endingCapital":            planwire.USDSchema(),
	}, "method", "beginningCapital", "contributions", "currentYearNetIncomeLoss", "distributions", "endingCapital")
}

func taxPrivateBusinessK1PayloadSchema() schema {
	return objectSchema(schema{
		"id":           taxSlugSchema(),
		"assetId":      otherAssetIDSchema(),
		"taxYear":      taxYearIntSchema(),
		"entityForm":   taxK1EntityFormSchema(),
		"status":       taxK1StatusSchema(),
		"activityType": taxK1ActivityTypeSchema(),
		"ownershipPctBps": schema{
			"type":    "integer",
			"minimum": planning.PrivateBusinessK1MinOwnershipPctBps,
			"maximum": planning.PrivateBusinessK1MaxOwnershipPctBps,
		},
		"items":          taxPrivateBusinessK1ItemsSchema(),
		"capitalAccount": taxPrivateBusinessCapitalAccountSchema(),
		"documentRefIds": schema{
			"type":        "array",
			"maxItems":    25,
			"uniqueItems": true,
			"items":       sharedProvenanceIDSchema(),
		},
		"notes": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.TaxYearPositionMaxNotesBytes,
			"pattern":   `\S`,
		},
	}, "id", "assetId", "taxYear", "entityForm", "status", "activityType", "items")
}

func taxYearBrokerageSummarySchema() schema {
	return objectSchema(schema{
		"shortTermNetGain":     planwire.USDSchema(),
		"longTermNetGain":      planwire.USDSchema(),
		"unknownTermNetGain":   planwire.USDSchema(),
		"totalNetProceeds":     planwire.USDSchema(),
		"totalAllocatedBasis":  planwire.USDSchema(),
		"totalNetRealizedGain": planwire.USDSchema(),
		"lotSaleCount":         schema{"type": "integer", "minimum": 0},
		"qualifiedDividends":   nonNegativeUSDSchema(),
		"ordinaryDividends":    nonNegativeUSDSchema(),
		"unknownDividends":     nonNegativeUSDSchema(),
		"brokerageInterest":    nonNegativeUSDSchema(),
		"washSaleStatus": schema{
			"type":  "string",
			"const": planning.TaxYearWashSaleBeforeAdjustments,
		},
	}, "shortTermNetGain", "longTermNetGain", "totalNetProceeds", "totalAllocatedBasis", "totalNetRealizedGain", "lotSaleCount", "qualifiedDividends", "ordinaryDividends", "unknownDividends", "brokerageInterest", "washSaleStatus")
}

func taxYearPrivateBusinessEntrySchema() schema {
	return objectSchema(schema{
		"assetId":                otherAssetIDSchema(),
		"assetRef":               ownershipAnyAssetRefSchema(),
		"assetName":              sharedNonBlankStringSchema(),
		"k1Id":                   taxSlugSchema(),
		"entityForm":             taxK1EntityFormSchema(),
		"status":                 taxK1ProjectedStatusSchema(),
		"activityType":           taxK1ActivityTypeSchema(),
		"items":                  taxPrivateBusinessK1ItemsSchema(),
		"capitalAccount":         taxPrivateBusinessCapitalAccountSchema(),
		"priorYearEndingCapital": planwire.USDSchema(),
		"capitalContinuityDelta": planwire.USDSchema(),
	}, "assetId", "assetRef", "assetName", "status")
}

func taxYearPrivateBusinessTotalsSchema() schema {
	return objectSchema(schema{
		"assetCount":                       schema{"type": "integer", "minimum": 0},
		"k1Count":                          schema{"type": "integer", "minimum": 0},
		"missingK1Count":                   schema{"type": "integer", "minimum": 0},
		"estimatedK1Count":                 schema{"type": "integer", "minimum": 0},
		"ordinaryBusinessIncome":           planwire.USDSchema(),
		"nonPassiveOrdinaryBusinessIncome": planwire.USDSchema(),
		"netRentalRealEstateIncome":        planwire.USDSchema(),
		"otherNetRentalIncome":             planwire.USDSchema(),
		"guaranteedPayments":               nonNegativeUSDSchema(),
		"interestIncome":                   nonNegativeUSDSchema(),
		"ordinaryDividends":                nonNegativeUSDSchema(),
		"qualifiedDividends":               nonNegativeUSDSchema(),
		"netShortTermCapitalGain":          planwire.USDSchema(),
		"netLongTermCapitalGain":           planwire.USDSchema(),
		"section1231Gain":                  planwire.USDSchema(),
		"section179Deduction":              nonNegativeUSDSchema(),
		"qbiSection199AIncome":             planwire.USDSchema(),
		"distributions":                    nonNegativeUSDSchema(),
		"federalTaxWithheld":               nonNegativeUSDSchema(),
		"stateTaxWithheld":                 nonNegativeUSDSchema(),
	},
		"assetCount",
		"k1Count",
		"missingK1Count",
		"estimatedK1Count",
		"ordinaryBusinessIncome",
		"nonPassiveOrdinaryBusinessIncome",
		"netRentalRealEstateIncome",
		"otherNetRentalIncome",
		"guaranteedPayments",
		"interestIncome",
		"ordinaryDividends",
		"qualifiedDividends",
		"netShortTermCapitalGain",
		"netLongTermCapitalGain",
		"section1231Gain",
		"section179Deduction",
		"qbiSection199AIncome",
		"distributions",
		"federalTaxWithheld",
		"stateTaxWithheld",
	)
}

func taxYearPrivateBusinessesSummarySchema() schema {
	return objectSchema(schema{
		"assets": schema{
			"type":  "array",
			"items": taxYearPrivateBusinessEntrySchema(),
		},
		"totals": taxYearPrivateBusinessTotalsSchema(),
	}, "assets", "totals")
}

func taxYearCapitalGainsSummarySchema() schema {
	return objectSchema(schema{
		"brokerageShortTermNetGain":      planwire.USDSchema(),
		"k1ShortTermNetGain":             planwire.USDSchema(),
		"combinedShortTermNetGain":       planwire.USDSchema(),
		"brokerageLongTermNetGain":       planwire.USDSchema(),
		"k1LongTermNetGain":              planwire.USDSchema(),
		"combinedLongTermNetGain":        planwire.USDSchema(),
		"priorShortTermLossCarryforward": closeBalanceSchema(),
		"priorLongTermLossCarryforward":  closeBalanceSchema(),
		"netShortTermAfterCarryforward":  planwire.USDSchema(),
		"netLongTermAfterCarryforward":   planwire.USDSchema(),
	},
		"brokerageShortTermNetGain",
		"k1ShortTermNetGain",
		"combinedShortTermNetGain",
		"brokerageLongTermNetGain",
		"k1LongTermNetGain",
		"combinedLongTermNetGain",
		"priorShortTermLossCarryforward",
		"priorLongTermLossCarryforward",
	)
}

func taxYearQuarterEstimatedPaymentsSchema() schema {
	return objectSchema(schema{
		"quarter": schema{
			"type":    "integer",
			"minimum": 1,
			"maximum": 4,
		},
		"dueDate":       sharedCivilDateSchema(),
		"statutoryDate": sharedCivilDateSchema(),
		"amountPaid":    nonNegativeUSDSchema(),
		"paymentCount":  schema{"type": "integer", "minimum": 0},
		"payments": schema{
			"type":  "array",
			"items": taxEstimatedTaxPaymentSchema(),
		},
	}, "quarter", "dueDate", "amountPaid", "paymentCount", "payments")
}

func taxYearStatePaymentSummarySchema() schema {
	return objectSchema(schema{
		"stateCode":         taxStateCodeSchema(),
		"withholding":       nonNegativeUSDSchema(),
		"estimatedPayments": nonNegativeUSDSchema(),
		"total":             nonNegativeUSDSchema(),
		"paymentCount":      schema{"type": "integer", "minimum": 0},
	}, "stateCode", "withholding", "estimatedPayments", "total", "paymentCount")
}

func taxYearPaymentsSummarySchema() schema {
	return objectSchema(schema{
		"federalWithholdingTotal": nonNegativeUSDSchema(),
		"federalWithholdingBySource": schema{
			"type":                 "object",
			"propertyNames":        taxWithholdingSourceSchema(),
			"additionalProperties": nonNegativeUSDSchema(),
		},
		"federalEstimatedTotal": nonNegativeUSDSchema(),
		"federalEstimatedByQuarter": schema{
			"type":     "array",
			"minItems": 4,
			"maxItems": 4,
			"items":    taxYearQuarterEstimatedPaymentsSchema(),
		},
		"totalFederalPayments": nonNegativeUSDSchema(),
		"statePaymentsByState": schema{
			"type":                 "object",
			"propertyNames":        taxStateCodeSchema(),
			"additionalProperties": taxYearStatePaymentSummarySchema(),
		},
	},
		"federalWithholdingTotal",
		"federalWithholdingBySource",
		"federalEstimatedTotal",
		"federalEstimatedByQuarter",
		"totalFederalPayments",
		"statePaymentsByState",
	)
}

func taxYearSafeHarborSummarySchema() schema {
	return objectSchema(schema{
		"status": schema{
			"type": "string",
			"enum": []string{
				planning.TaxYearSafeHarborStatusComplete,
				planning.TaxYearSafeHarborStatusPriorYearOnly,
				planning.TaxYearSafeHarborStatusCurrentYearOnly,
				planning.TaxYearSafeHarborStatusInsufficientInput,
			},
		},
		"filingStatus":                   taxFilingStatusSchema(),
		"estimatedCurrentYearFederalTax": nonNegativeUSDSchema(),
		"priorYearSafeHarbor":            taxPriorYearSafeHarborSchema(),
		"currentYear90Target":            nonNegativeUSDSchema(),
		"priorYearTarget":                nonNegativeUSDSchema(),
		"priorYearHighIncomeThreshold":   nonNegativeUSDSchema(),
		"priorYearPctBps": schema{
			"type": "integer",
			"enum": []int{
				specialist.SafeHarborPriorYearBaseRateBps,
				specialist.SafeHarborPriorYearHighIncomeRateBps,
			},
		},
		"requiredAnnualPayment": nonNegativeUSDSchema(),
		"bindingMethod": schema{
			"type": "string",
			"enum": []string{
				specialist.SafeHarborMethodBelow1000,
				specialist.SafeHarborMethodCurrentYear90,
				specialist.SafeHarborMethodPriorYear100,
				specialist.SafeHarborMethodPriorYear110,
			},
		},
		"safeHarborMet":       schema{"type": "boolean"},
		"taxMinusWithholding": planwire.USDSchema(),
		"safeHarborShortfall": nonNegativeUSDSchema(),
		"safeHarborSurplus":   nonNegativeUSDSchema(),
	}, "status")
}

func taxYearCrossDomainEvidenceSchema() schema {
	return objectSchema(schema{
		"hsa": objectSchema(schema{
			"taxYearIncurred":            nonNegativeUSDSchema(),
			"taxYearReimbursed":          nonNegativeUSDSchema(),
			"cumulativeUnreimbursedAsOf": nonNegativeUSDSchema(),
			"receiptCount":               schema{"type": "integer", "minimum": 0},
		}, "taxYearIncurred", "taxYearReimbursed", "cumulativeUnreimbursedAsOf", "receiptCount"),
		"equityComp": objectSchema(schema{
			"vestingEventCount": schema{"type": "integer", "minimum": 0},
			"esppPurchaseCount": schema{"type": "integer", "minimum": 0},
			"grantIds": schema{
				"type":  "array",
				"items": sharedNonBlankStringSchema(),
			},
		}, "vestingEventCount", "esppPurchaseCount", "grantIds"),
		"realEstate": objectSchema(schema{
			"propertyCount":                 schema{"type": "integer", "minimum": 0},
			"ytdPropertyTaxEscrowDisbursed": nonNegativeUSDSchema(),
		}, "propertyCount", "ytdPropertyTaxEscrowDisbursed"),
		"accountFlows": objectSchema(schema{
			"rothConversionTotal":          nonNegativeUSDSchema(),
			"plan529DepositTotal":          nonNegativeUSDSchema(),
			"verifiedPaycheckActualsCount": schema{"type": "integer", "minimum": 0},
		}, "rothConversionTotal", "plan529DepositTotal", "verifiedPaycheckActualsCount"),
	}, "hsa", "equityComp", "realEstate", "accountFlows")
}

func taxYearDocumentSummarySchema() schema {
	return objectSchema(schema{
		"id": sharedProvenanceIDSchema(),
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
				string(planning.DocumentKindK1),
				string(planning.DocumentKind1099),
				string(planning.DocumentKindEstimatedTaxReceipt),
			},
		},
		"title":         sharedNonBlankStringSchema(),
		"effectiveDate": sharedCivilDateSchema(),
		"sha256":        sharedSHA256HexSchema(),
		"taxYear":       taxYearIntSchema(),
		"linkedRefs": schema{
			"type":  "array",
			"items": ownershipAnyAssetRefSchema(),
		},
	}, "id", "kind", "title", "effectiveDate", "linkedRefs")
}

func taxYearDiagnosticSchema() schema {
	return objectSchema(schema{
		"code": schema{
			"type": "string",
			"enum": []string{
				planning.TaxYearDiagPositionNotFound,
				planning.TaxYearDiagMissingFilingStatus,
				planning.TaxYearDiagMissingPriorYearSafeHarbor,
				planning.TaxYearDiagPriorYearReturnNotFiled,
				planning.TaxYearDiagMissingEstimatedCurrentYearTax,
				planning.TaxYearDiagMissingCapitalLossCarryforward,
				planning.TaxYearDiagK1Missing,
				planning.TaxYearDiagK1Estimated,
				planning.TaxYearDiagK1CapitalContinuityMismatch,
				planning.TaxYearDiagBrokerageUnknownTermLots,
				planning.TaxYearDiagBrokerageUnknownDividends,
			},
		},
		"severity": schema{
			"type": "string",
			"enum": []string{
				planning.TaxYearDiagnosticSeverityInfo,
				planning.TaxYearDiagnosticSeverityWarning,
			},
		},
		"subjectRef": sharedNonBlankStringSchema(),
		"message":    sharedNonBlankStringSchema(),
	}, "code", "severity", "message")
}

func taxContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "save-tax-year-position", "get-tax-year-position":
			refineVersionedEnvelopeSchema(root, taxYearPositionPayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "list-tax-year-positions":
			refineVersionedEnvelopeSchema(root["items"].(schema), taxYearPositionPayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "archive-tax-year-position":
			refineVersionedEnvelopeSchema(root, taxYearPositionPayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusTombstoned)))
		case "save-private-business-k1", "get-private-business-k1":
			refineVersionedEnvelopeSchema(root, taxPrivateBusinessK1PayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "list-private-business-k1s":
			refineVersionedEnvelopeSchema(root["items"].(schema), taxPrivateBusinessK1PayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "archive-private-business-k1":
			refineVersionedEnvelopeSchema(root, taxPrivateBusinessK1PayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusTombstoned)))
		case "project-tax-year-position":
			fields := root["properties"].(schema)
			fields["taxYear"] = taxYearIntSchema()
			fields["asOf"] = sharedCivilDateSchema()
			fields["activityThrough"] = sharedCivilDateSchema()
			fields["rulesVersion"] = sharedNonBlankStringSchema()
			fields["completeness"] = schema{
				"type": "string",
				"enum": []string{
					planning.TaxYearCompletenessComplete,
					planning.TaxYearCompletenessIncomplete,
				},
			}
			fields["positionFound"] = schema{"type": "boolean"}
			fields["positionRevision"] = sharedCounterRevisionSchema()
			fields["filingStatus"] = taxFilingStatusSchema()
			fields["brokerage"] = taxYearBrokerageSummarySchema()
			fields["privateBusinesses"] = taxYearPrivateBusinessesSummarySchema()
			fields["capitalGains"] = taxYearCapitalGainsSummarySchema()
			fields["payments"] = taxYearPaymentsSummarySchema()
			fields["safeHarbor"] = taxYearSafeHarborSummarySchema()
			fields["deductionsAndCredits"] = taxYearDeductionsAndCreditsSchema()
			fields["evidence"] = taxYearCrossDomainEvidenceSchema()
			fields["documents"] = schema{
				"type":  "array",
				"items": taxYearDocumentSummarySchema(),
			}
			fields["diagnostics"] = schema{
				"type":  "array",
				"items": taxYearDiagnosticSchema(),
			}
			fields["missingInputs"] = schema{
				"type":  "array",
				"items": sharedNonBlankStringSchema(),
			}
			fields["unsupportedBoundaries"] = schema{
				"type": "array",
				"items": schema{
					"type": "string",
					"enum": []string{
						planning.TaxYearUnsupportedStateTaxLiability,
						planning.TaxYearUnsupportedWashSales,
						planning.TaxYearUnsupportedPassiveActivityLimits,
						planning.TaxYearUnsupportedSection199AQBI,
						planning.TaxYearUnsupportedSection1231And179,
					},
				},
			}
		}
		return
	}

	fields, _ := root["properties"].(schema)
	switch name {
	case "save-tax-year-position":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["payload"] = taxYearPositionPayloadSchema()
	case "get-tax-year-position":
		fields["taxYear"] = taxYearIntSchema()
	case "list-tax-year-positions":
		fields["fromTaxYear"] = taxYearIntSchema()
		fields["throughTaxYear"] = taxYearIntSchema()
	case "archive-tax-year-position":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["taxYear"] = taxYearIntSchema()
	case "save-private-business-k1":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["payload"] = taxPrivateBusinessK1PayloadSchema()
	case "get-private-business-k1":
		fields["id"] = taxSlugSchema()
	case "list-private-business-k1s":
		fields["taxYear"] = taxYearIntSchema()
		fields["assetId"] = otherAssetIDSchema()
	case "archive-private-business-k1":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["id"] = taxSlugSchema()
	case "project-tax-year-position":
		fields["taxYear"] = taxYearIntSchema()
		fields["asOf"] = sharedCivilDateSchema()
	}
}
