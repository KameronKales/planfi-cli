package cli

import (
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperationSchema("check-paycheck-pace", paycheckPaceContractSchema)
}

// Match the Go paycheck pace operation's 2026 tax year, filing-status/earner
// cardinality, non-negative/signed USD bounds, 401(k) match tier and HSA
// last-month constraints, deterministic warning/exclusion enums, and
// complete-vs-unsupported result branches.
func paycheckPaceContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)

	filingStatuses := []string{"single", "married_joint", "married_separate", "head_of_household"}
	hsaCoverages := []string{planning.PaycheckHSACoverageSelfOnly, planning.PaycheckHSACoverageFamily}
	treatments := []string{
		planning.PaycheckTreatmentStateTax,
		planning.PaycheckTreatmentAMT,
		planning.PaycheckTreatmentSelfEmploymentTax,
		planning.PaycheckTreatmentForeignEarnedIncome,
		planning.PaycheckTreatmentNonCalendarPayrollYear,
		planning.PaycheckTreatmentHSAMidYearCoverage,
	}
	safeHarborMethods := []string{
		specialist.SafeHarborMethodBelow1000,
		specialist.SafeHarborMethodCurrentYear90,
		specialist.SafeHarborMethodPriorYear100,
		specialist.SafeHarborMethodPriorYear110,
	}
	warningSeverities := []string{
		planning.PaycheckWarningSeverityHigh,
		planning.PaycheckWarningSeverityWarning,
		planning.PaycheckWarningSeverityInfo,
	}
	warningCodes := []string{
		planning.PaycheckWarningEarly401kCapOutMatchForfeiture,
		planning.PaycheckWarningMandatoryRothCatchupPlanLacks,
		planning.PaycheckWarningMandatoryRothCatchupReclassified,
		planning.PaycheckWarningPriorYearFICAWagesNotProvided,
		planning.PaycheckWarningSection415cCapReached,
		planning.PaycheckWarningProjected402gExcessDeferral,
		planning.PaycheckWarningHSALastMonthTestingPeriod,
		planning.PaycheckWarningHSAMFJFamilyCoverageElevation,
		planning.PaycheckWarningProjectedHSAExcessContribution,
		planning.PaycheckWarningNoRemainingPayPeriodsWithholding,
		planning.PaycheckWarningTaxYearNetCapitalLossPresent,
		planning.PaycheckWarningTaxYearK1ComplexItemsExcluded,
	}
	taxPriorityTokens := []string{
		planning.TaxPriorityEmergencyCash,
		planning.TaxPriorityHighInterestDebt,
		planning.TaxPriority401kMatch,
		planning.TaxPriorityHSA,
		planning.TaxPriorityRothIRA,
		planning.TaxPriority401kMax,
		planning.TaxPriority529,
		planning.TaxPriorityTaxableBrokerage,
	}
	payrollBucketTokens := []string{
		planning.TaxPriority401kMatch,
		planning.TaxPriorityHSA,
		planning.TaxPriority401kMax,
	}

	nonNegUSDAmount := schema{"type": "string", "pattern": `^((0|[1-9][0-9]*)(\.[0-9]{1,2})?|-0(\.0{1,2})?)$`}
	setNonNegUSD := func(props schema, keys ...string) {
		for _, k := range keys {
			props[k].(schema)["properties"].(schema)["amount"] = nonNegUSDAmount
		}
	}
	trimmedID := func() schema {
		return schema{"type": "string", "minLength": 1, "pattern": `^\S(?:.*\S)?$`}
	}
	ageField := func() schema { return schema{"type": "integer", "minimum": 0, "maximum": 120} }
	periodsField := func() schema { return schema{"type": "integer", "minimum": 0, "maximum": 53} }

	fields["filingStatus"] = schema{"type": "string", "enum": filingStatuses}

	if request {
		fields["taxYear"] = schema{"type": "integer", "minimum": 2026, "maximum": 2026, "default": 2026}
		fields["spouseAge"] = ageField()

		earners := fields["earners"].(schema)
		earners["minItems"] = 1
		earners["maxItems"] = 2
		earnerProps := earners["items"].(schema)["properties"].(schema)
		earnerProps["id"] = trimmedID()
		earnerProps["age"] = ageField()
		earnerProps["remainingPayPeriods"] = periodsField()
		setNonNegUSD(earnerProps,
			"grossPerPaycheck",
			"ytdGross",
			"ytdFederalWithholding",
			"currentFederalWithholdingPerPaycheck",
			"ytdSupplementalPay",
			"expectedSupplementalPay",
			"expectedSupplementalWithholding",
			"ytdPreTaxSection125",
			"preTaxSection125PerPaycheck",
		)

		k401Props := earnerProps["k401"].(schema)["properties"].(schema)
		setNonNegUSD(k401Props,
			"ytdPreTaxDeferral",
			"ytdRothDeferral",
			"ytdEmployerMatch",
			"currentPreTaxPerPaycheck",
			"currentRothPerPaycheck",
			"priorYearEmployerFicaWages",
		)
		k401Props["planOffersRoth"] = schema{"type": "boolean", "default": true}
		matchProps := k401Props["employerMatch"].(schema)["properties"].(schema)
		tiers := matchProps["tiers"].(schema)
		tiers["minItems"] = 1
		tiers["maxItems"] = 3
		tierProps := tiers["items"].(schema)["properties"].(schema)
		tierProps["matchRateBps"] = schema{"type": "integer", "minimum": 1, "maximum": 20000}
		tierProps["upToGrossPctBps"] = schema{"type": "integer", "minimum": 1, "maximum": 10000}
		matchProps["hasTrueUp"] = schema{"type": "boolean", "default": false}

		hsaObj := earnerProps["hsa"].(schema)
		hsaProps := hsaObj["properties"].(schema)
		hsaProps["coverage"] = schema{"type": "string", "enum": hsaCoverages}
		hsaProps["eligibleMonths"] = schema{"type": "integer", "minimum": 0, "maximum": 12}
		hsaProps["lastMonthRule"] = schema{"type": "boolean", "default": false}
		setNonNegUSD(hsaProps,
			"ytdEmployee",
			"ytdEmployer",
			"currentEmployeePerPaycheck",
			"currentEmployerPerPaycheck",
		)
		hsaObj["if"] = schema{
			"properties": schema{"lastMonthRule": schema{"const": true}},
			"required":   []string{"lastMonthRule"},
		}
		hsaObj["then"] = schema{
			"properties": schema{"eligibleMonths": schema{"minimum": 1}},
		}

		priorEmpProps := earnerProps["priorEmployer"].(schema)["properties"].(schema)
		setNonNegUSD(priorEmpProps,
			"ytdGross",
			"ytdPreTax401k",
			"ytdRoth401k",
			"ytdHsaEmployee",
			"ytdHsaEmployer",
			"ytdPreTaxSection125",
			"ytdFederalWithholding",
			"ytdAdditionalMedicareWithholding",
		)

		setNonNegUSD(fields,
			"primarySpouseHsaFamilyShare",
			"otherOrdinaryIncome",
			"longTermCapitalGains",
			"otherNetInvestmentIncome",
			"aboveTheLineDeductions",
			"stateAndLocalTaxesPaid",
			"otherItemizedDeductions",
			"nonrefundableTaxCredits",
			"refundableTaxCredits",
			"estimatedTaxPaymentsMade",
			"alertMaterialityUsd",
		)

		priorYearProps := fields["priorYear"].(schema)["properties"].(schema)
		setNonNegUSD(priorYearProps, "totalTax", "agi")

		fields["requiredTaxTreatments"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       schema{"type": "string", "enum": treatments},
		}
		fields["taxPriorityOrder"] = schema{
			"type":        "array",
			"minItems":    1,
			"maxItems":    len(taxPriorityTokens),
			"uniqueItems": true,
			"items":       schema{"type": "string", "enum": taxPriorityTokens},
		}
		fields["useTaxYearPosition"] = schema{
			"type":        "boolean",
			"default":     false,
			"description": "Opt in to read-only single-snapshot hydration of omitted/zero safe-harbor, estimated-payment, deduction/credit, and investment-income fields from the persisted TaxYearPosition projection. Requires asOf and a household store.",
		}
		fields["asOf"] = schema{
			"type":        "string",
			"format":      "date",
			"pattern":     `^[0-9]{4}-[0-9]{2}-[0-9]{2}$`,
			"description": "Inclusive civil cutoff date (YYYY-MM-DD, on or after taxYear-01-01) required iff useTaxYearPosition is true.",
		}

		// Cross-field filing-status and cardinality constraints without altering
		// the flat TypeScript/Python Request type.
		root["if"] = schema{
			"properties": schema{"filingStatus": schema{"const": "married_joint"}},
			"required":   []string{"filingStatus"},
		}
		root["else"] = schema{
			"properties": schema{
				"earners":                     schema{"maxItems": 1},
				"spouseAge":                   false,
				"primarySpouseHsaFamilyShare": false,
			},
		}
		root["dependentSchemas"] = schema{
			"spouseAge": schema{
				"properties": schema{
					"filingStatus": schema{"const": "married_joint"},
					"earners":      schema{"maxItems": 1},
				},
			},
			"primarySpouseHsaFamilyShare": schema{
				"properties": schema{
					"filingStatus": schema{"const": "married_joint"},
					"earners":      schema{"minItems": 2},
				},
			},
			"asOf": schema{
				"properties": schema{
					"useTaxYearPosition": schema{"const": true},
				},
				"required": []string{"useTaxYearPosition"},
			},
		}
		root["allOf"] = []schema{
			{
				"if": schema{
					"properties": schema{"useTaxYearPosition": schema{"const": true}},
					"required":   []string{"useTaxYearPosition"},
				},
				"then": schema{
					"required": []string{"asOf"},
				},
			},
		}
		return
	}

	fields["taxYear"] = schema{"type": "integer", "minimum": 2026, "maximum": 2026}
	fields["rulesVersion"] = schema{"type": "string", "minLength": 1}

	taxProps := fields["federalTax"].(schema)["properties"].(schema)
	taxProps["deductionMethod"] = schema{"type": "string", "enum": []string{"standard", "itemized"}}
	// projectedAgi, projectedBalanceDue, and netAdditionalMedicareDrift are signed USD.
	setNonNegUSD(taxProps,
		"projectedGrossW2Wages",
		"projectedTaxableW2Wages",
		"projectedMedicareWages",
		"standardPlusAgedDeduction",
		"seniorEnhancedDeduction",
		"section68Reduction",
		"totalDeductionApplied",
		"ordinaryTaxableIncome",
		"ltcgTaxableIncome",
		"ordinaryIncomeTax",
		"ltcgTax",
		"niitTax",
		"additionalMedicareTax",
		"projectedTotalFederalTax",
		"projectedIncomeTaxWithholding",
		"projectedAdditionalMedicareWithholding",
		"projectedTotalWithholding",
		"estimatedTaxPaymentsMade",
		"projectedTotalPayments",
		"projectedOverwithholding",
	)

	shProps := fields["safeHarbor"].(schema)["properties"].(schema)
	shProps["bindingMethod"] = schema{"type": "string", "enum": safeHarborMethods}
	shProps["priorYearPctBps"] = schema{"type": "integer", "enum": []int{10000, 11000}}
	// taxMinusWithholding is signed USD (negative when overwithheld).
	setNonNegUSD(shProps,
		"currentYear90Target",
		"priorYearTarget",
		"priorYearHighIncomeThreshold",
		"requiredAnnualPayment",
		"safeHarborShortfall",
		"safeHarborSurplus",
		"extraWithholdingNeededForSafeHarbor",
		"extraWithholdingNeededForZeroBalance",
	)

	earners := fields["earners"].(schema)
	earners["minItems"] = 1
	earners["maxItems"] = 2
	earnerProps := earners["items"].(schema)["properties"].(schema)
	earnerProps["id"] = schema{"type": "string", "minLength": 1}
	earnerProps["age"] = ageField()
	earnerProps["remainingPayPeriods"] = periodsField()
	setNonNegUSD(earnerProps,
		"projectedGrossWages",
		"projectedTaxableW2Wages",
		"projectedMedicareWages",
		"projectedIncomeTaxWithholding",
		"projectedSupplementalWithholding",
		"projectedAdditionalMedicareWithholding",
		"w4Step4cExtraPerPaycheckForSafeHarbor",
		"w4Step4cExtraPerPaycheckForZeroBalance",
	)

	k401Props := earnerProps["k401"].(schema)["properties"].(schema)
	setNonNegUSD(k401Props,
		"baseLimit",
		"catchupLimit",
		"effectiveCatchupLimit",
		"totalElectiveLimit",
		"reclassifiedToRothCatchup",
		"combinedYtdDeferrals",
		"projectedCurrentEmployerDeferrals",
		"projectedCombinedDeferrals",
		"projectedCombinedPreTaxDeferrals",
		"projectedCombinedRothDeferrals",
		"remainingIrsRoom",
		"projectedUnfilledRoom",
		"projectedExcessDeferral",
		"recommendedPerPaycheckToHitCap",
		"projectedRemainingEmployerMatch",
		"projectedForfeitedEmployerMatch",
		"minimumPerPaycheckForFullMatch",
	)
	k401Props["irsCapOutPayPeriod"] = schema{"type": "integer", "minimum": 1, "maximum": 53}
	k401Props["currentEmployerCapOutPayPeriod"] = schema{"type": "integer", "minimum": 1, "maximum": 53}
	k401Props["recommendedPerPaycheckRemainderCents"] = schema{"type": "integer", "minimum": 0, "maximum": 52}

	hsaProps := earnerProps["hsa"].(schema)["properties"].(schema)
	hsaProps["effectiveCoverage"] = schema{"type": "string", "enum": hsaCoverages}
	hsaProps["effectiveMonths"] = schema{"type": "integer", "minimum": 0, "maximum": 12}
	setNonNegUSD(hsaProps,
		"baseLimit",
		"catchupLimit",
		"totalLimit",
		"projectedTotalEmployee",
		"projectedTotalEmployer",
		"projectedTotalContributions",
		"allowedEmployeeDeduction",
		"remainingEmployeeRoom",
		"projectedUnfilledRoom",
		"projectedExcessContribution",
		"recommendedEmployeePerPaycheck",
	)
	hsaProps["recommendedEmployeeRemainderCents"] = schema{"type": "integer", "minimum": 0, "maximum": 52}

	hhHSAProps := fields["householdHsa"].(schema)["properties"].(schema)
	setNonNegUSD(hhHSAProps,
		"combinedLimit",
		"combinedProjectedContributions",
		"combinedExcessContributions",
	)

	warnProps := fields["warnings"].(schema)["items"].(schema)["properties"].(schema)
	warnProps["code"] = schema{"type": "string", "enum": warningCodes}
	warnProps["severity"] = schema{"type": "string", "enum": warningSeverities}
	warnProps["earnerId"] = schema{"type": "string", "minLength": 1}
	warnProps["message"] = schema{"type": "string", "minLength": 1}

	exclusions := fields["exclusions"].(schema)
	exclusions["minItems"] = len(treatments)
	exclusions["maxItems"] = len(treatments)
	exclusions["uniqueItems"] = true
	exclusions["items"] = schema{"type": "string", "enum": treatments}

	assumptions := fields["assumptions"].(schema)
	assumptions["minItems"] = 1
	assumptions["items"] = schema{"type": "string", "minLength": 1}

	unsupItem := fields["unsupportedElections"].(schema)["items"].(schema)
	unsupProps := unsupItem["properties"].(schema)
	unsupProps["code"] = schema{"type": "string", "enum": treatments}
	unsupProps["pointer"] = schema{"type": "string", "pattern": `^/`}
	unsupProps["message"] = schema{"type": "string", "minLength": 1}
	unsupItem["required"] = []string{"code", "pointer", "message"}

	mgSchema := fields["mandateGuidance"].(schema)
	mgSchema["description"] = "Optional HouseholdMandate-informed materiality and payroll-bucket priority guidance populated whenever alertMaterialityUsd and/or taxPriorityOrder is supplied or hydrated."
	mgProps := mgSchema["properties"].(schema)
	setNonNegUSD(mgProps, "alertMaterialityUsd")
	mgProps["prioritizedPayrollBuckets"] = schema{
		"type":        "array",
		"maxItems":    len(payrollBucketTokens),
		"uniqueItems": true,
		"items":       schema{"type": "string", "enum": payrollBucketTokens},
	}

	mandateSchema := fields["mandateApplied"].(schema)
	mandateSchema["description"] = "Provenance recorded when omitted alertMaterialityUsd and/or taxPriorityOrder fields were hydrated from the active HouseholdMandate; omitted otherwise."
	mandateProps := mandateSchema["properties"].(schema)
	mandateProps["revision"] = schema{"type": "string", "pattern": `^[1-9][0-9]*$`}
	mandateProps["effectiveAt"] = schema{"type": "string", "format": "date", "pattern": `^[0-9]{4}-[0-9]{2}-[0-9]{2}$`}
	mandateProps["hydratedFields"] = schema{
		"type":        "array",
		"minItems":    1,
		"maxItems":    2,
		"uniqueItems": true,
		"items": schema{
			"type": "string",
			"enum": []string{
				"alertMaterialityUsd",
				"taxPriorityOrder",
			},
		},
	}

	refineTaxYearPositionHydrationInfoSchema(fields["taxYearPositionApplied"].(schema), []string{
		"aboveTheLineDeductions",
		"estimatedTaxPaymentsMade",
		"longTermCapitalGains",
		"nonrefundableTaxCredits",
		"otherItemizedDeductions",
		"otherNetInvestmentIncome",
		"otherOrdinaryIncome",
		"priorYear",
		"refundableTaxCredits",
		"stateAndLocalTaxesPaid",
	})

	completeRequired := []string{
		"federalTax",
		"safeHarbor",
		"earners",
		"exclusions",
		"assumptions",
	}
	claimingStatusFields(root, planning.PaycheckPaceStatusComplete, completeRequired, planning.PaycheckPaceStatusUnsupported, nil)
	// Forbid householdHsa, mandateGuidance, mandateApplied, and
	// taxYearPositionApplied when status is unsupported while keeping them
	// optional on complete.
	oneOf := root["oneOf"].([]schema)
	oneOf[1]["properties"].(schema)["householdHsa"] = false
	oneOf[1]["properties"].(schema)["mandateGuidance"] = false
	oneOf[1]["properties"].(schema)["mandateApplied"] = false
	oneOf[1]["properties"].(schema)["taxYearPositionApplied"] = false
	root["if"] = schema{"properties": schema{"status": schema{"const": planning.PaycheckPaceStatusComplete}}}
	root["then"] = schema{"properties": schema{
		"unsupportedElections": schema{"maxItems": 0},
	}}
	root["else"] = schema{"properties": schema{
		"warnings":             schema{"maxItems": 0},
		"unsupportedElections": schema{"minItems": 1, "maxItems": len(treatments)},
	}}
}

func refineTaxYearPositionHydrationInfoSchema(target schema, hydratedFieldEnum []string) {
	target["description"] = "Provenance recorded when omitted or zero caller fields were hydrated from a single-snapshot TaxYearPositionProjection; omitted otherwise."
	props := target["properties"].(schema)
	props["taxYear"] = schema{
		"type":    "integer",
		"minimum": planning.TaxYearPositionMinTaxYear,
		"maximum": planning.TaxYearPositionMaxTaxYear,
	}
	props["asOf"] = schema{
		"type":    "string",
		"format":  "date",
		"pattern": `^[0-9]{4}-[0-9]{2}-[0-9]{2}$`,
	}
	props["revision"] = schema{
		"type":    "string",
		"pattern": `^[1-9][0-9]*$`,
	}
	props["completeness"] = schema{
		"type": "string",
		"enum": []string{
			planning.TaxYearCompletenessComplete,
			planning.TaxYearCompletenessIncomplete,
		},
	}
	props["hydratedFields"] = schema{
		"type":        "array",
		"minItems":    1,
		"maxItems":    len(hydratedFieldEnum),
		"uniqueItems": true,
		"items": schema{
			"type": "string",
			"enum": hydratedFieldEnum,
		},
	}
}
