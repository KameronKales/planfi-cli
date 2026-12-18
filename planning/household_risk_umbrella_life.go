package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// Life coverage expiry status values on LifePolicyExpiryDetail.Status.
	lifePolicyStatusExpired      = "expired"
	lifePolicyStatusExpiringSoon = "expiring_soon"
	lifePolicyStatusActive       = "active"

	// Life coverage income source values on LifeCoverageDiagnostic.IncomeSource.
	lifeIncomeSourceExplicitHousehold = "explicit_household_income"
	lifeIncomeSourceInsuredMap        = "insured_annual_incomes"
	lifeIncomeSourceBudgetRecurring   = "budget_recurring_income"
	lifeIncomeSourceMissing           = "missing"
)

func isInsurancePolicyExpired(p InsurancePolicy, asOf string) bool {
	return p.TermEndDate != "" && p.TermEndDate < asOf
}

// loadRiskPoliciesAsOfTx bi-temporally reads all non-tombstoned InsurancePolicy
// records effective as of asOf from the C0 revision table inside tx, returning:
//   - allAsOf: all non-tombstoned policies effective <= asOf (including expired),
//     ordered by ascending policy ID;
//   - active: active in-force unexpired policies (termEndDate == "" || termEndDate >= asOf),
//     ordered by ascending policy ID;
//   - summary: RiskPolicyInventorySummary computed over active and expired policies.
func loadRiskPoliciesAsOfTx(
	tx household.Reader,
	asOf string,
) (allAsOf []InsurancePolicy, active []InsurancePolicy, summary RiskPolicyInventorySummary, err error) {
	if err := validateInsurancePolicyCivilDate("asOf", asOf); err != nil {
		return nil, nil, RiskPolicyInventorySummary{}, contractjson.At("asOf", err)
	}
	records, err := storage.ScanAsOf[InsurancePolicy](
		tx,
		insurancePolicyRevisionCollection,
		nil,
		storage.AsOfQuery{EffectiveDate: asOf},
		InsurancePolicySchemaVersion,
		nil,
	)
	if err != nil {
		return nil, nil, RiskPolicyInventorySummary{}, err
	}

	allAsOf = make([]InsurancePolicy, 0, len(records))
	active = make([]InsurancePolicy, 0, len(records))

	var (
		totalAnnualPremiumCents            int64
		linkedAnnualPremiumCents           int64
		unlinkedPortableAnnualPremiumCents int64
	)

	for _, rec := range records {
		if len(rec.EntityParts) != 1 || rec.EntityParts[0] == "" {
			return nil, nil, RiskPolicyInventorySummary{}, fmt.Errorf("unexpected insurance policy entity key %v", rec.EntityParts)
		}
		if rec.Envelope.Payload.ID != rec.EntityParts[0] {
			return nil, nil, RiskPolicyInventorySummary{}, fmt.Errorf("stored insurance policy payload id %q does not match key %q", rec.Envelope.Payload.ID, rec.EntityParts[0])
		}
		policy, err := rec.Envelope.Payload.Canonical()
		if err != nil {
			return nil, nil, RiskPolicyInventorySummary{}, fmt.Errorf("corrupt insurance policy %q: %w", rec.EntityParts[0], err)
		}
		allAsOf = append(allAsOf, policy)

		if isInsurancePolicyExpired(policy, asOf) {
			summary.ExpiredPolicyCount++
			continue
		}

		active = append(active, policy)
		summary.ActivePolicyCount++
		if policy.EmployerSponsored {
			summary.EmployerSponsoredPolicyCount++
		} else {
			summary.PortablePolicyCount++
		}

		premCents := policy.AnnualPremium.Cents()
		totalAnnualPremiumCents, err = checkedAdd64(totalAnnualPremiumCents, premCents)
		if err != nil {
			return nil, nil, RiskPolicyInventorySummary{}, err
		}
		if policy.LinkedExpenseID != "" {
			linkedAnnualPremiumCents, err = checkedAdd64(linkedAnnualPremiumCents, premCents)
			if err != nil {
				return nil, nil, RiskPolicyInventorySummary{}, err
			}
		} else if !policy.EmployerSponsored {
			unlinkedPortableAnnualPremiumCents, err = checkedAdd64(unlinkedPortableAnnualPremiumCents, premCents)
			if err != nil {
				return nil, nil, RiskPolicyInventorySummary{}, err
			}
		}
	}

	summary.TotalAnnualPremiumUSD = USDFromCents(totalAnnualPremiumCents)
	summary.LinkedAnnualPremiumUSD = USDFromCents(linkedAnnualPremiumCents)
	summary.UnlinkedPortableAnnualPremiumUSD = USDFromCents(unlinkedPortableAnnualPremiumCents)
	return allAsOf, active, summary, nil
}

// buildRiskCurrencyReportTx constructs a USD-denominated HouseholdCurrencyReport
// and returns the loaded budget.Plan inside an existing read-only snapshot tx so
// umbrella net worth, life income resolution, and job-loss runway share one
// consistent read without opening a second transaction.
func buildRiskCurrencyReportTx(
	ctx context.Context,
	tx household.Reader,
	asOf string,
) (HouseholdCurrencyReport, budget.Plan, error) {
	if err := validateInsurancePolicyCivilDate("asOf", asOf); err != nil {
		return HouseholdCurrencyReport{}, budget.Plan{}, contractjson.At("asOf", err)
	}
	quotes, err := currencyRecords[StatementQuote](tx, "rate")
	if err != nil {
		return HouseholdCurrencyReport{}, budget.Plan{}, err
	}
	plan, err := budget.Records(ctx, tx)
	if err != nil {
		return HouseholdCurrencyReport{}, budget.Plan{}, err
	}
	b := currencyReportBuilder{
		result: HouseholdCurrencyReport{
			AsOf:       asOf,
			Currency:   "USD",
			Accounts:   []CurrencyAccountValue{},
			Categories: []CurrencyCategory{},
			Postings:   []CurrencySpendingLine{},
		},
		rates:   indexCurrencyRates(quotes),
		targets: map[string]CurrencyAmount{},
	}
	for _, t := range plan.SpendingTargets {
		if t.Month == asOf[:7] {
			b.targets[t.Category] = currencyAmount("USD", t.Cents)
		}
	}
	if err := b.nativeBudget(tx, plan); err != nil {
		return HouseholdCurrencyReport{}, budget.Plan{}, err
	}
	if err := b.existingBudget(ctx, plan); err != nil {
		return HouseholdCurrencyReport{}, budget.Plan{}, err
	}
	if err := b.investments(tx); err != nil {
		return HouseholdCurrencyReport{}, budget.Plan{}, err
	}
	if err := b.otherAssets(tx); err != nil {
		return HouseholdCurrencyReport{}, budget.Plan{}, err
	}
	if err := b.finish(); err != nil {
		return HouseholdCurrencyReport{}, budget.Plan{}, err
	}
	return b.result, plan, nil
}

// assessHouseholdUmbrella evaluates excess liability umbrella coverage against
// observed household USD net worth in exact integer cents and exact basis points
// inside a single read-only snapshot as of asOf.
func assessHouseholdUmbrella(
	tx household.Reader,
	asOf string,
	req AssessHouseholdRiskRequest,
	activePolicies []InsurancePolicy,
	currencyReport HouseholdCurrencyReport,
) (UmbrellaRiskDiagnostic, []RiskDiagnostic, error) {
	if err := validateInsurancePolicyCivilDate("asOf", asOf); err != nil {
		return UmbrellaRiskDiagnostic{}, nil, contractjson.At("asOf", err)
	}
	if req.AsOf == "" {
		req.AsOf = asOf
	}
	canon, err := req.Canonical()
	if err != nil {
		return UmbrellaRiskDiagnostic{}, nil, err
	}

	var (
		portableUmbrellaCents int64
		employerUmbrellaCents int64
	)
	for _, p := range activePolicies {
		if p.Kind != InsurancePolicyUmbrella || isInsurancePolicyExpired(p, asOf) {
			continue
		}
		if p.EmployerSponsored {
			employerUmbrellaCents, err = checkedAdd64(employerUmbrellaCents, p.CoverageAmount.Cents())
		} else {
			portableUmbrellaCents, err = checkedAdd64(portableUmbrellaCents, p.CoverageAmount.Cents())
		}
		if err != nil {
			return UmbrellaRiskDiagnostic{}, nil, err
		}
	}
	totalUmbrellaCents, err := checkedAdd64(portableUmbrellaCents, employerUmbrellaCents)
	if err != nil {
		return UmbrellaRiskDiagnostic{}, nil, err
	}

	targetRatioBps := canon.effectiveMinUmbrellaCoverageRatioBps()

	diags := make([]RiskDiagnostic, 0)
	var (
		knownNetWorthCents       int64
		netWorthCents            int64
		netWorthKnown            bool
		unvaluedPropertyIDs      []string
		hasMissingNetWorthInputs bool
	)

	if canon.NetWorthOverrideUSD != nil {
		knownNetWorthCents = canon.NetWorthOverrideUSD.Cents()
		netWorthCents = knownNetWorthCents
		netWorthKnown = true
	} else {
		if currencyReport.Currency != "" && currencyReport.Currency != "USD" {
			return UmbrellaRiskDiagnostic{}, nil, fmt.Errorf("umbrella diagnostic requires a USD currency report, got %q", currencyReport.Currency)
		}
		if currencyReport.KnownNetWorth.Currency != "" {
			knownNetWorthCents, err = currencyReport.KnownNetWorth.minor()
			if err != nil {
				return UmbrellaRiskDiagnostic{}, nil, err
			}
		}

		for _, acct := range currencyReport.Accounts {
			if acct.Reported.Value != nil {
				continue
			}
			hasMissingNetWorthInputs = true
			if targetRatioBps > 0 {
				reason := acct.Reported.Reason
				if reason == "" {
					reason = "unknown-value"
				}
				diags = append(diags, RiskDiagnostic{
					Domain:     RiskDomainUmbrella,
					Severity:   RiskSeverityWarning,
					Code:       "missing_net_worth_inputs",
					SubjectRef: acct.Source + ":" + acct.ID,
					Message:    fmt.Sprintf("net worth input %s %q is unavailable as of %s (%s)", acct.Source, acct.ID, asOf, reason),
				})
			}
		}

		sq := storage.AsOfQuery{EffectiveDate: asOf}
		propRecords, err := realEstatePropertiesAsOfTx(tx, sq, nil, RealEstatePropertyFilter{})
		if err != nil {
			return UmbrellaRiskDiagnostic{}, nil, err
		}
		observedPropertyCount := 0
		for _, rec := range propRecords {
			prop := rec.Property
			if prop.Archived || prop.PurchaseDate > asOf {
				continue
			}
			if val, ok := canon.RealEstateMarketValues[prop.ID]; ok {
				knownNetWorthCents, err = checkedAdd64(knownNetWorthCents, val.Cents())
				if err != nil {
					return UmbrellaRiskDiagnostic{}, nil, err
				}
				observedPropertyCount++
			} else if targetRatioBps > 0 {
				unvaluedPropertyIDs = append(unvaluedPropertyIDs, prop.ID)
				diags = append(diags, RiskDiagnostic{
					Domain:     RiskDomainUmbrella,
					Severity:   RiskSeverityWarning,
					Code:       "missing_real_estate_valuation",
					SubjectRef: "property:" + prop.ID,
					Message:    fmt.Sprintf("active real estate property %q lacks a supplied market value as of %s; purchase price is not substituted", prop.ID, asOf),
				})
			} else {
				hasMissingNetWorthInputs = true
			}
		}
		slices.Sort(unvaluedPropertyIDs)

		if !hasMissingNetWorthInputs && len(unvaluedPropertyIDs) == 0 && len(currencyReport.Accounts) == 0 && observedPropertyCount == 0 {
			hasMissingNetWorthInputs = true
			if targetRatioBps > 0 {
				diags = append(diags, RiskDiagnostic{
					Domain:     RiskDomainUmbrella,
					Severity:   RiskSeverityWarning,
					Code:       "missing_net_worth_inputs",
					SubjectRef: "household",
					Message:    fmt.Sprintf("no observed financial accounts or valued real estate properties exist as of %s to compute household net worth", asOf),
				})
			}
		}

		if !hasMissingNetWorthInputs && len(unvaluedPropertyIDs) == 0 {
			netWorthKnown = true
			netWorthCents = knownNetWorthCents
		}
	}

	out := UmbrellaRiskDiagnostic{
		KnownNetWorthUSD:                     USDFromCents(knownNetWorthCents),
		UmbrellaCoverageUSD:                  USDFromCents(totalUmbrellaCents),
		PortableUmbrellaCoverageUSD:          USDFromCents(portableUmbrellaCents),
		EmployerSponsoredUmbrellaCoverageUSD: USDFromCents(employerUmbrellaCents),
		UnvaluedPropertyIDs:                  slices.Clip(unvaluedPropertyIDs),
		Diagnostics:                          []RiskDiagnostic{},
	}

	if targetRatioBps == 0 {
		out.Status = RiskStatusNotApplicable
		if netWorthKnown {
			out.NetWorthUSD = KnownBalance(USDFromCents(netWorthCents))
			if netWorthCents > 0 {
				ratioBps, err := computeRiskBps(totalUmbrellaCents, netWorthCents)
				if err != nil {
					return UmbrellaRiskDiagnostic{}, nil, err
				}
				out.CoverageRatioBps = &ratioBps
			}
		}
		out.RecommendedCoverageUSD = KnownBalance(USDFromCents(0))
		out.RawNetWorthGapUSD = KnownBalance(USDFromCents(0))
		out.RecommendedGapUSD = KnownBalance(USDFromCents(0))
	} else if !netWorthKnown {
		out.Status = RiskStatusIncomplete
	} else {
		out.NetWorthUSD = KnownBalance(USDFromCents(netWorthCents))
		if netWorthCents <= 0 {
			out.RecommendedCoverageUSD = KnownBalance(USDFromCents(0))
			out.RawNetWorthGapUSD = KnownBalance(USDFromCents(0))
			out.RecommendedGapUSD = KnownBalance(USDFromCents(0))
			if totalUmbrellaCents == 0 {
				out.Status = RiskStatusNotApplicable
			} else {
				out.Status = RiskStatusReady
			}
		} else {
			minCoverageCents := canon.effectiveUmbrellaMinCoverageUSD().Cents()
			stepCents := canon.effectiveUmbrellaStepUSD().Cents()

			targetNetWorthCents, err := scaleByBps(netWorthCents, targetRatioBps)
			if err != nil {
				return UmbrellaRiskDiagnostic{}, nil, err
			}
			steppedCents, err := ceilCentsToStep(targetNetWorthCents, stepCents)
			if err != nil {
				return UmbrellaRiskDiagnostic{}, nil, err
			}
			recommendedCents := max(minCoverageCents, steppedCents)

			rawGapCents, err := checkedPositiveGapCents(netWorthCents, totalUmbrellaCents)
			if err != nil {
				return UmbrellaRiskDiagnostic{}, nil, err
			}
			recommendedGapCents, err := checkedPositiveGapCents(recommendedCents, totalUmbrellaCents)
			if err != nil {
				return UmbrellaRiskDiagnostic{}, nil, err
			}
			ratioBps, err := computeRiskBps(totalUmbrellaCents, netWorthCents)
			if err != nil {
				return UmbrellaRiskDiagnostic{}, nil, err
			}

			out.Status = RiskStatusReady
			out.RecommendedCoverageUSD = KnownBalance(USDFromCents(recommendedCents))
			out.RawNetWorthGapUSD = KnownBalance(USDFromCents(rawGapCents))
			out.RecommendedGapUSD = KnownBalance(USDFromCents(recommendedGapCents))
			out.CoverageRatioBps = &ratioBps

			if totalUmbrellaCents == 0 {
				diags = append(diags, RiskDiagnostic{
					Domain:     RiskDomainUmbrella,
					Severity:   RiskSeverityAction,
					Code:       "missing_umbrella_policy",
					SubjectRef: "umbrella",
					Message:    fmt.Sprintf("no active umbrella liability policy covers observed net worth of %s", USDFromCents(netWorthCents).String()),
				})
			}
			if recommendedGapCents > 0 {
				diags = append(diags, RiskDiagnostic{
					Domain:     RiskDomainUmbrella,
					Severity:   RiskSeverityAction,
					Code:       "umbrella_liability_gap",
					SubjectRef: "umbrella",
					Message:    fmt.Sprintf("active umbrella coverage (%s) is %s below recommended %s coverage for %s net worth", USDFromCents(totalUmbrellaCents).String(), USDFromCents(recommendedGapCents).String(), USDFromCents(recommendedCents).String(), USDFromCents(netWorthCents).String()),
				})
			}
		}
	}

	sortRiskDiagnostics(diags)
	out.Diagnostics = slices.Clone(diags)
	if out.Diagnostics == nil {
		out.Diagnostics = []RiskDiagnostic{}
	}
	return out, diags, nil
}

// assessHouseholdLifeAndExpiry evaluates civil month-end clamped term-life expiry
// windows, household and per-insured income-replacement targets, missing life
// beneficiaries, and portable vs. employer-sponsored life and disability coverage.
func assessHouseholdLifeAndExpiry(
	asOf string,
	req AssessHouseholdRiskRequest,
	policiesAsOf []InsurancePolicy,
	budgetPlan budget.Plan,
) (LifeCoverageDiagnostic, []RiskDiagnostic, error) {
	if err := validateInsurancePolicyCivilDate("asOf", asOf); err != nil {
		return LifeCoverageDiagnostic{}, nil, contractjson.At("asOf", err)
	}
	if req.AsOf == "" {
		req.AsOf = asOf
	}
	canon, err := req.Canonical()
	if err != nil {
		return LifeCoverageDiagnostic{}, nil, err
	}

	multiple := canon.effectiveIncomeReplacementMultiple()
	warningMonths := canon.effectiveTermExpiryWarningMonths()
	expiryCutoffDate, err := addCalendarMonthsClamped(asOf, warningMonths)
	if err != nil {
		return LifeCoverageDiagnostic{}, nil, err
	}

	var (
		portableLifeCents              int64
		employerLifeCents              int64
		portableDisabilityCents        int64
		employerDisabilityCents        int64
		insuredPortableLifeCents       = map[string]int64{}
		insuredEmployerLifeCents       = map[string]int64{}
		insuredPortableDisabilityCents = map[string]int64{}
		insuredEmployerDisabilityCents = map[string]int64{}
		termPolicies                   = make([]LifePolicyExpiryDetail, 0)
		diags                          = make([]RiskDiagnostic, 0)
	)

	for _, p := range policiesAsOf {
		if p.Kind == InsurancePolicyTermLife {
			daysRemaining, err := civilDaysBetween(asOf, p.TermEndDate)
			if err != nil {
				return LifeCoverageDiagnostic{}, nil, err
			}
			var expiryStatus string
			switch {
			case p.TermEndDate < asOf:
				expiryStatus = lifePolicyStatusExpired
			case p.TermEndDate <= expiryCutoffDate:
				expiryStatus = lifePolicyStatusExpiringSoon
				diags = append(diags, RiskDiagnostic{
					Domain:     RiskDomainLife,
					Severity:   RiskSeverityAction,
					Code:       "term_life_expiring_soon",
					SubjectRef: "policy:" + p.ID,
					Message:    fmt.Sprintf("term life policy %q (%s) expires on %s (%d days remaining, within %d-month cutoff %s)", p.ID, p.CoverageAmount.String(), p.TermEndDate, daysRemaining, warningMonths, expiryCutoffDate),
				})
			default:
				expiryStatus = lifePolicyStatusActive
			}
			termPolicies = append(termPolicies, LifePolicyExpiryDetail{
				PolicyID:          p.ID,
				Carrier:           p.Carrier,
				InsuredEntityID:   p.InsuredEntityID,
				EmployerSponsored: p.EmployerSponsored,
				CoverageAmountUSD: p.CoverageAmount,
				TermEndDate:       p.TermEndDate,
				Status:            expiryStatus,
				DaysRemaining:     daysRemaining,
			})
		}

		if isInsurancePolicyExpired(p, asOf) {
			continue
		}

		switch p.Kind {
		case InsurancePolicyTermLife, InsurancePolicyPermLife:
			if p.EmployerSponsored {
				employerLifeCents, err = checkedAdd64(employerLifeCents, p.CoverageAmount.Cents())
				if err != nil {
					return LifeCoverageDiagnostic{}, nil, err
				}
				insuredEmployerLifeCents[p.InsuredEntityID], err = checkedAdd64(insuredEmployerLifeCents[p.InsuredEntityID], p.CoverageAmount.Cents())
				if err != nil {
					return LifeCoverageDiagnostic{}, nil, err
				}
			} else {
				portableLifeCents, err = checkedAdd64(portableLifeCents, p.CoverageAmount.Cents())
				if err != nil {
					return LifeCoverageDiagnostic{}, nil, err
				}
				insuredPortableLifeCents[p.InsuredEntityID], err = checkedAdd64(insuredPortableLifeCents[p.InsuredEntityID], p.CoverageAmount.Cents())
				if err != nil {
					return LifeCoverageDiagnostic{}, nil, err
				}
			}
			if p.Beneficiaries == nil || len(p.Beneficiaries.Primary) == 0 {
				diags = append(diags, RiskDiagnostic{
					Domain:     RiskDomainLife,
					Severity:   RiskSeverityWarning,
					Code:       "missing_life_beneficiaries",
					SubjectRef: "policy:" + p.ID,
					Message:    fmt.Sprintf("active %s policy %q has no primary beneficiaries designated", p.Kind, p.ID),
				})
			}

		case InsurancePolicyDisability:
			if p.EmployerSponsored {
				employerDisabilityCents, err = checkedAdd64(employerDisabilityCents, p.CoverageAmount.Cents())
				if err != nil {
					return LifeCoverageDiagnostic{}, nil, err
				}
				insuredEmployerDisabilityCents[p.InsuredEntityID], err = checkedAdd64(insuredEmployerDisabilityCents[p.InsuredEntityID], p.CoverageAmount.Cents())
				if err != nil {
					return LifeCoverageDiagnostic{}, nil, err
				}
			} else {
				portableDisabilityCents, err = checkedAdd64(portableDisabilityCents, p.CoverageAmount.Cents())
				if err != nil {
					return LifeCoverageDiagnostic{}, nil, err
				}
				insuredPortableDisabilityCents[p.InsuredEntityID], err = checkedAdd64(insuredPortableDisabilityCents[p.InsuredEntityID], p.CoverageAmount.Cents())
				if err != nil {
					return LifeCoverageDiagnostic{}, nil, err
				}
			}
		}
	}

	slices.SortFunc(termPolicies, func(a, b LifePolicyExpiryDetail) int {
		if c := cmp.Compare(a.TermEndDate, b.TermEndDate); c != 0 {
			return c
		}
		return cmp.Compare(a.PolicyID, b.PolicyID)
	})

	totalLifeCents, err := checkedAdd64(portableLifeCents, employerLifeCents)
	if err != nil {
		return LifeCoverageDiagnostic{}, nil, err
	}
	totalDisabilityCents, err := checkedAdd64(portableDisabilityCents, employerDisabilityCents)
	if err != nil {
		return LifeCoverageDiagnostic{}, nil, err
	}

	incomeSource, annualIncomeCents, incomeKnown, err := resolveRiskAnnualIncome(asOf, canon, budgetPlan)
	if err != nil {
		return LifeCoverageDiagnostic{}, nil, err
	}

	out := LifeCoverageDiagnostic{
		IncomeSource:                                incomeSource,
		IncomeReplacementMultiple:                   multiple,
		TermExpiryWarningMonths:                     warningMonths,
		ExpiryCutoffDate:                            expiryCutoffDate,
		PortableLifeCoverageUSD:                     USDFromCents(portableLifeCents),
		EmployerSponsoredLifeCoverageUSD:            USDFromCents(employerLifeCents),
		TotalLifeCoverageUSD:                        USDFromCents(totalLifeCents),
		PortableDisabilityAnnualBenefitUSD:          USDFromCents(portableDisabilityCents),
		EmployerSponsoredDisabilityAnnualBenefitUSD: USDFromCents(employerDisabilityCents),
		TotalDisabilityAnnualBenefitUSD:             USDFromCents(totalDisabilityCents),
		TermPolicies:                                termPolicies,
		Diagnostics:                                 []RiskDiagnostic{},
	}

	if incomeKnown {
		out.AnnualIncomeUSD = KnownBalance(USDFromCents(annualIncomeCents))
	}

	if len(canon.InsuredAnnualIncomes) > 0 {
		insuredIDs := make([]string, 0, len(canon.InsuredAnnualIncomes))
		for id := range canon.InsuredAnnualIncomes {
			insuredIDs = append(insuredIDs, id)
		}
		slices.Sort(insuredIDs)

		byInsured := make([]InsuredLifeCoverageDetail, 0, len(insuredIDs))
		for _, id := range insuredIDs {
			incCents := canon.InsuredAnnualIncomes[id].Cents()
			tgtCents, err := checkedMul64(incCents, int64(multiple))
			if err != nil {
				return LifeCoverageDiagnostic{}, nil, err
			}
			portLife := insuredPortableLifeCents[id]
			empLife := insuredEmployerLifeCents[id]
			totLife, err := checkedAdd64(portLife, empLife)
			if err != nil {
				return LifeCoverageDiagnostic{}, nil, err
			}
			totGap, err := checkedPositiveGapCents(tgtCents, totLife)
			if err != nil {
				return LifeCoverageDiagnostic{}, nil, err
			}
			portGap, err := checkedPositiveGapCents(tgtCents, portLife)
			if err != nil {
				return LifeCoverageDiagnostic{}, nil, err
			}
			portDis := insuredPortableDisabilityCents[id]
			empDis := insuredEmployerDisabilityCents[id]
			totDis, err := checkedAdd64(portDis, empDis)
			if err != nil {
				return LifeCoverageDiagnostic{}, nil, err
			}
			byInsured = append(byInsured, InsuredLifeCoverageDetail{
				InsuredEntityID:                             id,
				AnnualIncomeUSD:                             USDFromCents(incCents),
				TargetLifeCoverageUSD:                       USDFromCents(tgtCents),
				PortableLifeCoverageUSD:                     USDFromCents(portLife),
				EmployerSponsoredLifeCoverageUSD:            USDFromCents(empLife),
				TotalLifeCoverageUSD:                        USDFromCents(totLife),
				TotalLifeCoverageGapUSD:                     USDFromCents(totGap),
				PortableLifeCoverageGapUSD:                  USDFromCents(portGap),
				PortableDisabilityAnnualBenefitUSD:          USDFromCents(portDis),
				EmployerSponsoredDisabilityAnnualBenefitUSD: USDFromCents(empDis),
				TotalDisabilityAnnualBenefitUSD:             USDFromCents(totDis),
			})
		}
		out.ByInsured = byInsured
	}

	var (
		targetCents int64
		targetKnown bool
	)
	if canon.TargetLifeCoverageUSD != nil {
		targetCents = canon.TargetLifeCoverageUSD.Cents()
		targetKnown = true
	} else if incomeKnown {
		targetCents, err = checkedMul64(annualIncomeCents, int64(multiple))
		if err != nil {
			return LifeCoverageDiagnostic{}, nil, err
		}
		targetKnown = true
	}

	if targetKnown {
		totalGapCents, err := checkedPositiveGapCents(targetCents, totalLifeCents)
		if err != nil {
			return LifeCoverageDiagnostic{}, nil, err
		}
		portableGapCents, err := checkedPositiveGapCents(targetCents, portableLifeCents)
		if err != nil {
			return LifeCoverageDiagnostic{}, nil, err
		}

		out.Status = RiskStatusReady
		out.TargetLifeCoverageUSD = KnownBalance(USDFromCents(targetCents))
		out.TotalLifeCoverageGapUSD = KnownBalance(USDFromCents(totalGapCents))
		out.PortableLifeCoverageGapUSD = KnownBalance(USDFromCents(portableGapCents))

		if totalGapCents > 0 {
			diags = append(diags, RiskDiagnostic{
				Domain:     RiskDomainLife,
				Severity:   RiskSeverityAction,
				Code:       "life_coverage_gap",
				SubjectRef: "household",
				Message:    fmt.Sprintf("total active life coverage (%s) is %s below target coverage (%s)", USDFromCents(totalLifeCents).String(), USDFromCents(totalGapCents).String(), USDFromCents(targetCents).String()),
			})
		}
		if portableGapCents > 0 && employerLifeCents > 0 {
			diags = append(diags, RiskDiagnostic{
				Domain:     RiskDomainLife,
				Severity:   RiskSeverityWarning,
				Code:       "employer_dependent_life_coverage",
				SubjectRef: "household",
				Message:    fmt.Sprintf("portable life coverage (%s) leaves a %s gap against target (%s) if %s of employer-sponsored life coverage lapses on job loss", USDFromCents(portableLifeCents).String(), USDFromCents(portableGapCents).String(), USDFromCents(targetCents).String(), USDFromCents(employerLifeCents).String()),
			})
		}
	} else {
		out.Status = RiskStatusInsufficientInput
		diags = append(diags, RiskDiagnostic{
			Domain:     RiskDomainLife,
			Severity:   RiskSeverityWarning,
			Code:       "missing_household_income",
			SubjectRef: "household",
			Message:    fmt.Sprintf("no annual household income, insured annual incomes, or active recurring budget income entries exist as of %s to compute life coverage target", asOf),
		})
	}

	if employerDisabilityCents > 0 && portableDisabilityCents == 0 {
		diags = append(diags, RiskDiagnostic{
			Domain:     RiskDomainLife,
			Severity:   RiskSeverityWarning,
			Code:       "employer_dependent_disability_coverage",
			SubjectRef: "household",
			Message:    fmt.Sprintf("all %s of annual disability coverage is employer-sponsored with $0.00 portable individual coverage", USDFromCents(employerDisabilityCents).String()),
		})
	}

	sortRiskDiagnostics(diags)
	out.Diagnostics = slices.Clone(diags)
	if out.Diagnostics == nil {
		out.Diagnostics = []RiskDiagnostic{}
	}
	return out, diags, nil
}

func resolveRiskAnnualIncome(
	asOf string,
	req AssessHouseholdRiskRequest,
	plan budget.Plan,
) (source string, annualCents int64, known bool, err error) {
	if req.AnnualHouseholdIncomeUSD != nil {
		return lifeIncomeSourceExplicitHousehold, req.AnnualHouseholdIncomeUSD.Cents(), true, nil
	}
	if len(req.InsuredAnnualIncomes) > 0 {
		ids := make([]string, 0, len(req.InsuredAnnualIncomes))
		for id := range req.InsuredAnnualIncomes {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		var sum int64
		for _, id := range ids {
			sum, err = checkedAdd64(sum, req.InsuredAnnualIncomes[id].Cents())
			if err != nil {
				return "", 0, false, err
			}
		}
		return lifeIncomeSourceInsuredMap, sum, true, nil
	}

	var (
		sum   int64
		count int
	)
	for _, entry := range plan.Entries {
		if entry.Kind != "income" {
			continue
		}
		if entry.Start > asOf || (entry.End != "" && entry.End < asOf) {
			continue
		}
		annualized, ok, err := annualizeRiskRecurringIncomeCents(entry.Amount, entry.Frequency)
		if err != nil {
			return "", 0, false, err
		}
		if !ok {
			continue
		}
		sum, err = checkedAdd64(sum, annualized)
		if err != nil {
			return "", 0, false, err
		}
		count++
	}
	if count > 0 {
		return lifeIncomeSourceBudgetRecurring, sum, true, nil
	}
	return lifeIncomeSourceMissing, 0, false, nil
}

func annualizeRiskRecurringIncomeCents(amountCents int64, freq string) (int64, bool, error) {
	var mult int64
	switch Frequency(freq) {
	case Weekly:
		mult = 52
	case Biweekly:
		mult = 26
	case Semimonthly:
		mult = 24
	case Monthly:
		mult = 12
	case Quarterly:
		mult = 4
	case Annual:
		mult = 1
	default:
		return 0, false, nil
	}
	annualized, err := checkedMul64(amountCents, mult)
	if err != nil {
		return 0, false, err
	}
	return annualized, true, nil
}

func addCalendarMonthsClamped(isoDate string, months int) (string, error) {
	t, err := parseStrictISODate(isoDate)
	if err != nil {
		return "", err
	}
	totalMonths := (t.Year()*12 + int(t.Month()-1)) + months
	year := totalMonths / 12
	monthIdx := totalMonths % 12
	if monthIdx < 0 {
		monthIdx += 12
		year--
	}
	month := time.Month(monthIdx + 1)
	maxDay := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	day := min(t.Day(), maxDay)
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), nil
}

func civilDaysBetween(fromISO, toISO string) (int, error) {
	from, err := parseStrictISODate(fromISO)
	if err != nil {
		return 0, err
	}
	to, err := parseStrictISODate(toISO)
	if err != nil {
		return 0, err
	}
	const secondsPerDay int64 = 86400
	return int((to.Unix() - from.Unix()) / secondsPerDay), nil
}

func ceilCentsToStep(amountCents, stepCents int64) (int64, error) {
	if stepCents <= 0 {
		return 0, contractjson.Invalid(errors.New("step must be positive"))
	}
	if amountCents <= 0 {
		return 0, nil
	}
	a := big.NewInt(amountCents)
	s := big.NewInt(stepCents)
	num := new(big.Int).Add(a, s)
	num.Sub(num, big.NewInt(1))
	steps := new(big.Int).Quo(num, s)
	rounded := new(big.Int).Mul(steps, s)
	if !rounded.IsInt64() {
		return 0, contractjson.Invalid(errors.New("arithmetic overflow"))
	}
	return rounded.Int64(), nil
}

func checkedPositiveGapCents(targetCents, actualCents int64) (int64, error) {
	diff, err := checkedSub64(targetCents, actualCents)
	if err != nil {
		return 0, err
	}
	if diff <= 0 {
		return 0, nil
	}
	return diff, nil
}
