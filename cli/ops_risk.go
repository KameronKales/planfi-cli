package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

const (
	insurancePolicyLinkedAssetRefPattern = `^(?:property|other|account|grant):(?:[A-Za-z0-9._~-]|%[0-9A-F]{2})+$`
)

func init() {
	registerOperation(operation[planning.SaveInsurancePolicyRequest, planning.VersionedEnvelope[planning.InsurancePolicy]](
		"risk",
		"save-insurance-policy",
		"Create or replace a versioned household insurance policy (term/perm life, disability, umbrella, home, auto, or LTC) with explicit employerSponsored flag, exact-bps beneficiaries, and optimistic expectedRevision locking.",
		"write",
	))
	registerOperation(operation[planning.InsurancePolicyIDRequest, planning.VersionedEnvelope[planning.InsurancePolicy]](
		"risk",
		"get-insurance-policy",
		"Read one active insurance policy envelope by stable ID.",
		"read",
	))
	registerOperation(operation[planning.ListInsurancePoliciesRequest, []planning.VersionedEnvelope[planning.InsurancePolicy]](
		"risk",
		"list-insurance-policies",
		"List active insurance policy envelopes ordered by ascending ID, optionally filtered conjunctively by kind, insuredEntityId, ownerEntityId, and employerSponsored, hiding tombstoned records.",
		"read",
	))
	registerOperation(operation[planning.ArchiveInsurancePolicyRequest, planning.VersionedEnvelope[planning.InsurancePolicy]](
		"risk",
		"archive-insurance-policy",
		"Tombstone an active insurance policy at its observed revision while preserving immutable revision history and reserving its ID.",
		"write",
	))
	registerOperation(operation[planning.AssessHouseholdRiskRequest, planning.AssessHouseholdRiskResult](
		"risk",
		"assess-household-risk",
		"Evaluate deterministic single-snapshot household risk diagnostics as of a date: umbrella liability gap, term-life expiry and employer-portability gap, single-stock and employer-equity concentration bps, and job-loss emergency runway.",
		"read",
	))

	registerOperationDispatcher(dispatchRiskOp)

	for _, name := range []string{
		"save-insurance-policy",
		"get-insurance-policy",
		"list-insurance-policies",
		"archive-insurance-policy",
		"assess-household-risk",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			riskContractSchema(root, opName, request)
		})
	}
}

func dispatchRiskOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "save-insurance-policy":
		var q planning.SaveInsurancePolicyRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveInsurancePolicy(ctx, q)
		})
		return res, err, true
	case "get-insurance-policy":
		var q planning.InsurancePolicyIDRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetInsurancePolicy(ctx, q.ID)
		})
		return res, err, true
	case "list-insurance-policies":
		var q planning.ListInsurancePoliciesRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListInsurancePolicies(ctx, q)
		})
		return res, err, true
	case "archive-insurance-policy":
		var q planning.ArchiveInsurancePolicyRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveInsurancePolicy(ctx, q)
		})
		return res, err, true
	case "assess-household-risk":
		var q planning.AssessHouseholdRiskRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.AssessHouseholdRisk(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}

func insurancePolicyIDSchema() schema {
	return schema{
		"type":        "string",
		"pattern":     realEstateSlugPattern,
		"description": "Stable lowercase insurance policy slug matching ^[a-z0-9][a-z0-9._-]{0,63}$.",
	}
}

func insurancePolicyKindSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.InsurancePolicyTermLife),
			string(planning.InsurancePolicyPermLife),
			string(planning.InsurancePolicyDisability),
			string(planning.InsurancePolicyUmbrella),
			string(planning.InsurancePolicyHome),
			string(planning.InsurancePolicyAuto),
			string(planning.InsurancePolicyLTC),
		},
	}
}

func insurancePolicyBeneficiaryShareSchema() schema {
	return objectSchema(schema{
		"entityId": sharedTrimmedSingleLineSchema(),
		"bps": schema{
			"type":        "integer",
			"minimum":     planning.MinOwnershipShareBps,
			"maximum":     planning.MaxOwnershipBps,
			"description": "Exact integer basis-point beneficiary share (1..10000); populated tiers must sum to exactly 10000 bps.",
		},
	}, "entityId", "bps")
}

func insurancePolicyBeneficiariesSchema() schema {
	tier := schema{
		"type":     "array",
		"minItems": 1,
		"items":    insurancePolicyBeneficiaryShareSchema(),
	}
	return objectSchema(schema{
		"primary":    tier,
		"contingent": tier,
	}, "primary")
}

func insurancePolicyPayloadSchema() schema {
	coverage := positiveUSDSchema()
	coverage["description"] = "Exact-cent USD coverage amount (strictly > $0.00, <= $1,000,000,000.00)."
	deductible := nonNegativeUSDSchema()
	deductible["description"] = "Exact-cent USD policy deductible (>= $0.00)."
	premium := nonNegativeUSDSchema()
	premium["description"] = "Exact-cent USD annualized policy premium (>= $0.00)."

	out := objectSchema(schema{
		"id":   insurancePolicyIDSchema(),
		"kind": insurancePolicyKindSchema(),
		"carrier": schema{
			"type":        "string",
			"minLength":   1,
			"maxLength":   120,
			"pattern":     `\S`,
			"description": "Insurance carrier name (1-120 UTF-8 bytes, nonblank, no control characters).",
		},
		"policyNumber": schema{
			"type":        "string",
			"minLength":   1,
			"maxLength":   80,
			"pattern":     `\S`,
			"description": "Non-secret policy identifier (1-80 UTF-8 bytes, nonblank, no control characters or secrets).",
		},
		"employerSponsored": schema{
			"type":        "boolean",
			"description": "Explicit portability flag: false for portable individual coverage, true for employer-sponsored coverage that terminates on job loss.",
		},
		"insuredEntityId": sharedTrimmedSingleLineSchema(),
		"ownerEntityId":   sharedTrimmedSingleLineSchema(),
		"linkedAssetRef": schema{
			"type":        "string",
			"pattern":     insurancePolicyLinkedAssetRefPattern,
			"description": "Optional canonical native AssetRef (property:, other:, account:, or grant:) linked to this policy.",
		},
		"linkedExpenseId": sharedTrimmedSingleLineSchema(),
		"coverageAmount":  coverage,
		"deductible":      deductible,
		"annualPremium":   premium,
		"renewalDate":     sharedCivilDateSchema(),
		"termEndDate":     sharedCivilDateSchema(),
		"beneficiaries":   insurancePolicyBeneficiariesSchema(),
		"documentRefIds": schema{
			"type":        "array",
			"maxItems":    100,
			"uniqueItems": true,
			"items":       sharedProvenanceIDSchema(),
			"description": "Optional list of up to 100 unique active C2 DocumentRef IDs, persisted sorted in ascending byte order.",
		},
	}, "id", "kind", "carrier", "policyNumber", "employerSponsored", "insuredEntityId", "ownerEntityId", "coverageAmount", "deductible", "annualPremium", "renewalDate")

	out["if"] = schema{
		"properties": schema{
			"kind": schema{"const": string(planning.InsurancePolicyTermLife)},
		},
	}
	out["then"] = schema{
		"required": []string{"termEndDate"},
	}
	out["else"] = schema{
		"if": schema{
			"properties": schema{
				"kind": schema{"const": string(planning.InsurancePolicyPermLife)},
			},
		},
		"then": schema{
			"properties": schema{
				"termEndDate": false,
			},
		},
	}
	return out
}

func riskStatusSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			planning.RiskStatusReady,
			planning.RiskStatusIncomplete,
			planning.RiskStatusInsufficientInput,
			planning.RiskStatusNotApplicable,
		},
	}
}

func riskBalanceSchema(valueSchema schema) schema {
	return schema{"oneOf": []schema{
		objectSchema(schema{"status": schema{"const": "unknown"}}, "status"),
		objectSchema(schema{"status": schema{"const": "known"}, "value": valueSchema}, "status", "value"),
	}}
}

func riskDiagnosticSchema() schema {
	return objectSchema(schema{
		"domain": schema{
			"type": "string",
			"enum": []string{
				planning.RiskDomainPolicy,
				planning.RiskDomainUmbrella,
				planning.RiskDomainLife,
				planning.RiskDomainConcentration,
				planning.RiskDomainRunway,
			},
		},
		"severity": schema{
			"type": "string",
			"enum": []string{
				planning.RiskSeverityInfo,
				planning.RiskSeverityWarning,
				planning.RiskSeverityAction,
			},
		},
		"code":       schema{"type": "string", "minLength": 1},
		"subjectRef": schema{"type": "string", "minLength": 1},
		"message":    schema{"type": "string", "minLength": 1},
	}, "domain", "severity", "code", "message")
}

func refineAssessHouseholdRiskRequestSchema(fields schema) {
	fields["asOf"] = sharedCivilDateSchema()
	refineHouseholdRiskOptionsSchema(fields, nonNegativeUSDSchema, positiveUSDSchema)
}

func refineHouseholdRiskOptionsSchema(fields schema, nonNegUSD, posUSD func() schema) {
	fields["realEstateMarketValues"] = schema{
		"type":                 "object",
		"propertyNames":        schema{"pattern": realEstateSlugPattern},
		"additionalProperties": nonNegUSD(),
		"description":          "Optional caller-supplied civil-date market values keyed by saved real estate property slug (never falls back to purchasePrice).",
	}
	fields["netWorthOverrideUsd"] = nonNegUSD()
	fields["umbrellaMinCoverageUsd"] = nonNegUSD()
	fields["umbrellaStepUsd"] = posUSD()
	fields["minUmbrellaCoverageRatioBps"] = schema{
		"type":    "integer",
		"minimum": planning.MinUmbrellaCoverageRatioBps,
		"maximum": planning.MaxUmbrellaCoverageRatioBps,
	}
	fields["annualHouseholdIncomeUsd"] = nonNegUSD()
	fields["insuredAnnualIncomes"] = schema{
		"type":                 "object",
		"propertyNames":        schema{"pattern": realEstateSlugPattern},
		"additionalProperties": nonNegUSD(),
		"description":          "Optional per-insured annual income map keyed by entity slug (mutually exclusive with annualHouseholdIncomeUsd).",
	}
	fields["incomeReplacementMultiple"] = schema{
		"type":    "integer",
		"minimum": planning.MinIncomeReplacementMultiple,
		"maximum": planning.MaxIncomeReplacementMultiple,
	}
	fields["targetLifeCoverageUsd"] = nonNegUSD()
	fields["termExpiryWarningMonths"] = schema{
		"type":    "integer",
		"minimum": planning.MinTermExpiryWarningMonths,
		"maximum": planning.MaxTermExpiryWarningMonths,
	}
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
	fields["singleStockThresholdBps"] = schema{
		"type":    "integer",
		"minimum": planning.MinConcentrationThresholdBps,
		"maximum": planning.MaxConcentrationThresholdBps,
	}
	fields["employerEquityThresholdBps"] = schema{
		"type":    "integer",
		"minimum": planning.MinConcentrationThresholdBps,
		"maximum": planning.MaxConcentrationThresholdBps,
	}
	fields["liquidCashOverrideUsd"] = nonNegUSD()
	fields["baselineMonthlySpendUsd"] = posUSD()
	fields["reducedMonthlySpendUsd"] = posUSD()
	fields["discretionaryCategories"] = schema{
		"type":  "array",
		"items": schema{"type": "string", "pattern": lenderLoanSlugPattern},
	}
	fields["discretionaryCutBps"] = schema{
		"type":    "integer",
		"minimum": planning.MinDiscretionaryCutBps,
		"maximum": planning.MaxDiscretionaryCutBps,
	}
	fields["discretionaryReductionBps"] = schema{
		"type":    "integer",
		"minimum": planning.MinDiscretionaryReductionBps,
		"maximum": planning.MaxDiscretionaryReductionBps,
	}
	fields["targetRunwayMonths"] = schema{
		"type":    "integer",
		"minimum": planning.MinTargetRunwayMonths,
		"maximum": planning.MaxTargetRunwayMonths,
	}
}

func refineAssessHouseholdRiskResultSchema(fields schema) {
	nonNegInt := schema{"type": "integer", "minimum": 0}
	bpsRatio := schema{"type": "integer", "minimum": 0, "maximum": 10000}
	diagList := schema{"type": "array", "items": riskDiagnosticSchema()}

	fields["asOf"] = sharedCivilDateSchema()
	fields["policySummary"] = objectSchema(schema{
		"activePolicyCount":                nonNegInt,
		"portablePolicyCount":              nonNegInt,
		"employerSponsoredPolicyCount":     nonNegInt,
		"expiredPolicyCount":               nonNegInt,
		"totalAnnualPremiumUsd":            nonNegativeUSDSchema(),
		"linkedAnnualPremiumUsd":           nonNegativeUSDSchema(),
		"unlinkedPortableAnnualPremiumUsd": nonNegativeUSDSchema(),
	}, "activePolicyCount", "portablePolicyCount", "employerSponsoredPolicyCount", "expiredPolicyCount", "totalAnnualPremiumUsd", "linkedAnnualPremiumUsd", "unlinkedPortableAnnualPremiumUsd")

	fields["umbrella"] = objectSchema(schema{
		"status":                               riskStatusSchema(),
		"netWorthUsd":                          riskBalanceSchema(planwire.USDSchema()),
		"knownNetWorthUsd":                     planwire.USDSchema(),
		"umbrellaCoverageUsd":                  nonNegativeUSDSchema(),
		"portableUmbrellaCoverageUsd":          nonNegativeUSDSchema(),
		"employerSponsoredUmbrellaCoverageUsd": nonNegativeUSDSchema(),
		"recommendedCoverageUsd":               riskBalanceSchema(nonNegativeUSDSchema()),
		"rawNetWorthGapUsd":                    riskBalanceSchema(nonNegativeUSDSchema()),
		"recommendedGapUsd":                    riskBalanceSchema(nonNegativeUSDSchema()),
		"coverageRatioBps":                     nonNegInt,
		"unvaluedPropertyIds":                  schema{"type": "array", "items": schema{"type": "string", "pattern": realEstateSlugPattern}},
		"diagnostics":                          diagList,
	}, "status", "netWorthUsd", "knownNetWorthUsd", "umbrellaCoverageUsd", "portableUmbrellaCoverageUsd", "employerSponsoredUmbrellaCoverageUsd", "recommendedCoverageUsd", "rawNetWorthGapUsd", "recommendedGapUsd", "diagnostics")

	termPolicyDetail := objectSchema(schema{
		"policyId":          insurancePolicyIDSchema(),
		"carrier":           schema{"type": "string", "minLength": 1},
		"insuredEntityId":   sharedTrimmedSingleLineSchema(),
		"employerSponsored": schema{"type": "boolean"},
		"coverageAmountUsd": positiveUSDSchema(),
		"termEndDate":       sharedCivilDateSchema(),
		"status":            schema{"type": "string", "enum": []string{"expired", "expiring_soon", "active"}},
		"daysRemaining":     schema{"type": "integer"},
	}, "policyId", "carrier", "insuredEntityId", "employerSponsored", "coverageAmountUsd", "termEndDate", "status", "daysRemaining")

	insuredLifeDetail := objectSchema(schema{
		"insuredEntityId":                             sharedTrimmedSingleLineSchema(),
		"annualIncomeUsd":                             nonNegativeUSDSchema(),
		"targetLifeCoverageUsd":                       nonNegativeUSDSchema(),
		"portableLifeCoverageUsd":                     nonNegativeUSDSchema(),
		"employerSponsoredLifeCoverageUsd":            nonNegativeUSDSchema(),
		"totalLifeCoverageUsd":                        nonNegativeUSDSchema(),
		"totalLifeCoverageGapUsd":                     nonNegativeUSDSchema(),
		"portableLifeCoverageGapUsd":                  nonNegativeUSDSchema(),
		"portableDisabilityAnnualBenefitUsd":          nonNegativeUSDSchema(),
		"employerSponsoredDisabilityAnnualBenefitUsd": nonNegativeUSDSchema(),
		"totalDisabilityAnnualBenefitUsd":             nonNegativeUSDSchema(),
	}, "insuredEntityId", "annualIncomeUsd", "targetLifeCoverageUsd", "portableLifeCoverageUsd", "employerSponsoredLifeCoverageUsd", "totalLifeCoverageUsd", "totalLifeCoverageGapUsd", "portableLifeCoverageGapUsd", "portableDisabilityAnnualBenefitUsd", "employerSponsoredDisabilityAnnualBenefitUsd", "totalDisabilityAnnualBenefitUsd")

	fields["lifeAndExpiry"] = objectSchema(schema{
		"status":          riskStatusSchema(),
		"incomeSource":    schema{"type": "string", "enum": []string{"explicit_household_income", "insured_annual_incomes", "budget_recurring_income", "missing"}},
		"annualIncomeUsd": riskBalanceSchema(nonNegativeUSDSchema()),
		"incomeReplacementMultiple": schema{
			"type":    "integer",
			"minimum": planning.MinIncomeReplacementMultiple,
			"maximum": planning.MaxIncomeReplacementMultiple,
		},
		"termExpiryWarningMonths": schema{
			"type":    "integer",
			"minimum": planning.MinTermExpiryWarningMonths,
			"maximum": planning.MaxTermExpiryWarningMonths,
		},
		"expiryCutoffDate":                            sharedCivilDateSchema(),
		"portableLifeCoverageUsd":                     nonNegativeUSDSchema(),
		"employerSponsoredLifeCoverageUsd":            nonNegativeUSDSchema(),
		"totalLifeCoverageUsd":                        nonNegativeUSDSchema(),
		"targetLifeCoverageUsd":                       riskBalanceSchema(nonNegativeUSDSchema()),
		"totalLifeCoverageGapUsd":                     riskBalanceSchema(nonNegativeUSDSchema()),
		"portableLifeCoverageGapUsd":                  riskBalanceSchema(nonNegativeUSDSchema()),
		"portableDisabilityAnnualBenefitUsd":          nonNegativeUSDSchema(),
		"employerSponsoredDisabilityAnnualBenefitUsd": nonNegativeUSDSchema(),
		"totalDisabilityAnnualBenefitUsd":             nonNegativeUSDSchema(),
		"termPolicies":                                schema{"type": "array", "items": termPolicyDetail},
		"byInsured":                                   schema{"type": "array", "items": insuredLifeDetail},
		"diagnostics":                                 diagList,
	}, "status", "incomeSource", "annualIncomeUsd", "incomeReplacementMultiple", "termExpiryWarningMonths", "expiryCutoffDate", "portableLifeCoverageUsd", "employerSponsoredLifeCoverageUsd", "totalLifeCoverageUsd", "targetLifeCoverageUsd", "totalLifeCoverageGapUsd", "portableLifeCoverageGapUsd", "portableDisabilityAnnualBenefitUsd", "employerSponsoredDisabilityAnnualBenefitUsd", "totalDisabilityAnnualBenefitUsd", "termPolicies", "diagnostics")

	concentrationPosition := objectSchema(schema{
		"symbol":                       schema{"type": "string", "minLength": 1},
		"brokerageValueUsd":            nonNegativeUSDSchema(),
		"grantValueUsd":                nonNegativeUSDSchema(),
		"combinedValueUsd":             nonNegativeUSDSchema(),
		"concentrationBps":             bpsRatio,
		"isEmployerEquity":             schema{"type": "boolean"},
		"isDiversified":                schema{"type": "boolean"},
		"breachesSingleStockThreshold": schema{"type": "boolean"},
	}, "symbol", "brokerageValueUsd", "grantValueUsd", "combinedValueUsd", "isEmployerEquity", "isDiversified", "breachesSingleStockThreshold")

	fields["concentration"] = objectSchema(schema{
		"status": riskStatusSchema(),
		"singleStockThresholdBps": schema{
			"type":    "integer",
			"minimum": planning.MinConcentrationThresholdBps,
			"maximum": planning.MaxConcentrationThresholdBps,
		},
		"employerEquityThresholdBps": schema{
			"type":    "integer",
			"minimum": planning.MinConcentrationThresholdBps,
			"maximum": planning.MaxConcentrationThresholdBps,
		},
		"totalBrokerageAssetsUsd":         riskBalanceSchema(nonNegativeUSDSchema()),
		"knownBrokerageAssetsUsd":         nonNegativeUSDSchema(),
		"totalEmployerGrantExposureUsd":   riskBalanceSchema(nonNegativeUSDSchema()),
		"totalPortfolioDenominatorUsd":    riskBalanceSchema(nonNegativeUSDSchema()),
		"totalEmployerEquityUsd":          riskBalanceSchema(nonNegativeUSDSchema()),
		"employerEquityConcentrationBps":  bpsRatio,
		"breachesEmployerEquityThreshold": schema{"type": "boolean"},
		"settledGrantSharesExcluded": schema{
			"type":        "number",
			"minimum":     0,
			"multipleOf":  0.000001,
			"description": "Nonnegative settled equity grant shares excluded from grant exposure to prevent double-counting brokerage holdings.",
		},
		"unitemizedAccountIds":     schema{"type": "array", "items": schema{"type": "string", "minLength": 1}},
		"missingBalanceAccountIds": schema{"type": "array", "items": schema{"type": "string", "minLength": 1}},
		"missingQuoteSymbols":      schema{"type": "array", "items": schema{"type": "string", "minLength": 1}},
		"positions":                schema{"type": "array", "items": concentrationPosition},
		"diagnostics":              diagList,
	}, "status", "singleStockThresholdBps", "employerEquityThresholdBps", "totalBrokerageAssetsUsd", "knownBrokerageAssetsUsd", "totalEmployerGrantExposureUsd", "totalPortfolioDenominatorUsd", "totalEmployerEquityUsd", "breachesEmployerEquityThreshold", "settledGrantSharesExcluded", "positions", "diagnostics")

	lapsedPolicy := objectSchema(schema{
		"policyId":          insurancePolicyIDSchema(),
		"kind":              insurancePolicyKindSchema(),
		"carrier":           schema{"type": "string", "minLength": 1},
		"insuredEntityId":   sharedTrimmedSingleLineSchema(),
		"coverageAmountUsd": positiveUSDSchema(),
	}, "policyId", "kind", "carrier", "insuredEntityId", "coverageAmountUsd")

	fields["jobLossRunway"] = objectSchema(schema{
		"status": riskStatusSchema(),
		"targetRunwayMonths": schema{
			"type":    "integer",
			"minimum": planning.MinTargetRunwayMonths,
			"maximum": planning.MaxTargetRunwayMonths,
		},
		"liquidCashUsd":                            riskBalanceSchema(planwire.USDSchema()),
		"baselineMonthlySpendUsd":                  riskBalanceSchema(positiveUSDSchema()),
		"reducedMonthlySpendUsd":                   riskBalanceSchema(nonNegativeUSDSchema()),
		"reductionBasis":                           schema{"type": "string", "enum": []string{"explicit_reduced_spend", "discretionary_categories", "uniform_discretionary_cut"}},
		"baselineFullMonths":                       nonNegInt,
		"baselineRunwayMonthsHundredths":           nonNegInt,
		"targetBaselineFundUsd":                    riskBalanceSchema(nonNegativeUSDSchema()),
		"baselineShortfallUsd":                     riskBalanceSchema(nonNegativeUSDSchema()),
		"meetsBaselineTarget":                      schema{"type": "boolean"},
		"reducedFullMonths":                        nonNegInt,
		"reducedRunwayMonthsHundredths":            nonNegInt,
		"targetReducedFundUsd":                     riskBalanceSchema(nonNegativeUSDSchema()),
		"reducedShortfallUsd":                      riskBalanceSchema(nonNegativeUSDSchema()),
		"meetsReducedTarget":                       schema{"type": "boolean"},
		"lapsedEmployerSponsoredPolicies":          schema{"type": "array", "items": lapsedPolicy},
		"lapsedEmployerLifeCoverageUsd":            nonNegativeUSDSchema(),
		"lapsedEmployerDisabilityAnnualBenefitUsd": nonNegativeUSDSchema(),
		"diagnostics":                              diagList,
	}, "status", "targetRunwayMonths", "liquidCashUsd", "baselineMonthlySpendUsd", "reducedMonthlySpendUsd", "targetBaselineFundUsd", "baselineShortfallUsd", "targetReducedFundUsd", "reducedShortfallUsd", "lapsedEmployerSponsoredPolicies", "lapsedEmployerLifeCoverageUsd", "lapsedEmployerDisabilityAnnualBenefitUsd", "diagnostics")

	fields["diagnostics"] = diagList

	mandateSchema := fields["mandateApplied"].(schema)
	mandateSchema["description"] = "Provenance recorded when omitted thresholds were hydrated from the bi-temporal HouseholdMandate; omitted otherwise."
	mandateProps := mandateSchema["properties"].(schema)
	mandateProps["revision"] = schema{"type": "string", "pattern": `^[1-9][0-9]*$`}
	mandateProps["effectiveAt"] = sharedCivilDateSchema()
	mandateProps["hydratedFields"] = schema{
		"type":        "array",
		"minItems":    1,
		"uniqueItems": true,
		"items":       schema{"type": "string", "enum": []string{"minUmbrellaCoverageRatioBps", "singleStockThresholdBps"}},
	}
}

func riskContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "save-insurance-policy", "get-insurance-policy":
			refineVersionedEnvelopeSchema(root, insurancePolicyPayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "list-insurance-policies":
			refineVersionedEnvelopeSchema(root["items"].(schema), insurancePolicyPayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusActive)))
		case "archive-insurance-policy":
			refineVersionedEnvelopeSchema(root, insurancePolicyPayloadSchema(), isoDateEnvelopeOptions(string(planning.EnvelopeStatusTombstoned)))
		case "assess-household-risk":
			refineAssessHouseholdRiskResultSchema(root["properties"].(schema))
		}
		return
	}

	fields, _ := root["properties"].(schema)
	switch name {
	case "save-insurance-policy":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["payload"] = insurancePolicyPayloadSchema()
	case "get-insurance-policy":
		fields["id"] = insurancePolicyIDSchema()
	case "list-insurance-policies":
		fields["kind"] = insurancePolicyKindSchema()
		fields["insuredEntityId"] = sharedTrimmedSingleLineSchema()
		fields["ownerEntityId"] = sharedTrimmedSingleLineSchema()
		fields["employerSponsored"] = schema{"type": "boolean"}
	case "archive-insurance-policy":
		refineVersionedMutationEnvelopeFields(fields, civilDateEnvelopeOptions(""))
		fields["id"] = insurancePolicyIDSchema()
	case "assess-household-risk":
		refineAssessHouseholdRiskRequestSchema(fields)
	}
}
