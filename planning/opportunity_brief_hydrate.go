package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

type briefScenarioState string

const (
	briefScenarioResolved    briefScenarioState = "resolved"
	briefScenarioNone        briefScenarioState = "none"
	briefScenarioAmbiguous   briefScenarioState = "ambiguous"
	briefScenarioUnavailable briefScenarioState = "unavailable"
)

type resolvedBriefScenario struct {
	state     briefScenarioState
	id        string
	plan      Plan
	activeIDs []string
	loadErr   error
}

// resolveBriefScenario resolves the optional top-level scenario selector inside
// the single read-only OpportunityBrief snapshot transaction.
//
// When scenarioID is explicit, missing or archived scenarios fail with a
// located ErrNotFound at /scenario. When scenarioID is omitted, active
// "default" takes priority, then a sole active scenario; 0 active scenarios
// yield briefScenarioNone and >=2 non-default active scenarios yield
// briefScenarioAmbiguous without failing non-scenario brief sections.
func resolveBriefScenario(tx household.Reader, scenarioID string, asOfUTC time.Time) (resolvedBriefScenario, error) {
	if scenarioID != "" {
		if err := validScenarioID(scenarioID); err != nil {
			return resolvedBriefScenario{}, contractjson.At("scenario", err)
		}
		s, err := invest.EffectiveScenario(tx, scenarioID, asOfUTC)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return resolvedBriefScenario{}, &locatedError{
					pointer: "/scenario",
					cause:   err,
				}
			}
			return resolvedBriefScenario{}, err
		}
		plan, err := decodeStoredPlan(s.Input)
		if err != nil {
			return resolvedBriefScenario{}, err
		}
		return resolvedBriefScenario{
			state: briefScenarioResolved,
			id:    scenarioID,
			plan:  plan,
		}, nil
	}

	headers, err := storage.ScenarioHeaders(tx, false)
	if err != nil {
		return resolvedBriefScenario{}, err
	}
	if len(headers) == 0 {
		return resolvedBriefScenario{state: briefScenarioNone}, nil
	}

	chosenID := ""
	activeIDs := make([]string, 0, len(headers))
	for _, h := range headers {
		activeIDs = append(activeIDs, h.ID)
		if h.ID == "default" {
			chosenID = "default"
		}
	}
	slices.Sort(activeIDs)
	if chosenID == "" {
		if len(activeIDs) == 1 {
			chosenID = activeIDs[0]
		} else {
			return resolvedBriefScenario{
				state:     briefScenarioAmbiguous,
				activeIDs: activeIDs,
			}, nil
		}
	}

	s, err := invest.EffectiveScenario(tx, chosenID, asOfUTC)
	if err != nil {
		return resolvedBriefScenario{
			state:   briefScenarioUnavailable,
			id:      chosenID,
			loadErr: err,
		}, nil
	}
	plan, err := decodeStoredPlan(s.Input)
	if err != nil {
		return resolvedBriefScenario{
			state:   briefScenarioUnavailable,
			id:      chosenID,
			loadErr: err,
		}, nil
	}
	return resolvedBriefScenario{
		state: briefScenarioResolved,
		id:    chosenID,
		plan:  plan,
	}, nil
}

func ambiguousScenarioSection(section, detailOp string, sc resolvedBriefScenario) OpportunitySectionSummary {
	return OpportunitySectionSummary{
		Section:  section,
		Status:   "insufficient_input",
		DetailOp: detailOp,
		Diagnostics: []OpportunityDiagnostic{{
			Code:    "ambiguous_scenario",
			Message: fmt.Sprintf("Multiple active saved scenarios exist [%s] without a \"default\" scenario; supply top-level scenario to evaluate %s.", strings.Join(sc.activeIDs, ", "), section),
		}},
	}
}

type activeLoanSnapshot struct {
	loan      budget.LenderLoan
	remaining USD
}

func activeLenderLoansAsOf(p budget.Plan, asOf string) ([]activeLoanSnapshot, error) {
	loans := make([]budget.LenderLoan, 0, len(p.LenderLoans))
	for _, l := range p.LenderLoans {
		if l.Archived || l.Date > asOf {
			continue
		}
		loans = append(loans, l)
	}
	slices.SortFunc(loans, func(a, b budget.LenderLoan) int {
		return cmp.Compare(a.ID, b.ID)
	})
	out := make([]activeLoanSnapshot, 0, len(loans))
	for _, l := range loans {
		_, remaining, err := lenderPrincipalAsOf(p, l, asOf)
		if err != nil {
			return nil, err
		}
		out = append(out, activeLoanSnapshot{loan: l, remaining: remaining})
	}
	return out, nil
}

func isMortgageEligibleLoan(l budget.LenderLoan) bool {
	return l.OriginalTermMonths != nil || l.PMI != nil || l.EscrowOpened || l.OpeningEscrow != 0
}

func briefDebtPayoffAuto(ctx context.Context, p budget.Plan, asOf string, extraMonthlyPayment USD) (OpportunitySectionSummary, []opportunityWork, error) {
	sec := OpportunitySectionSummary{
		Section:     "debt_payoff",
		DetailOp:    "compare-debt-payoff",
		Diagnostics: []OpportunityDiagnostic{},
	}
	active, err := activeLenderLoansAsOf(p, asOf)
	if err != nil {
		return sec, nil, err
	}
	if len(active) == 0 {
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "not_configured",
			Message: "Supply debtPayoff inputs or save active lender loans with defaultApr and defaultMinPayment to evaluate debt avalanche savings.",
		}}
		return sec, nil, nil
	}

	var evaluable []SavedDebtPayoffSelection
	var missingTermsIDs []string
	for _, item := range active {
		if item.remaining.Cents() <= 0 {
			continue
		}
		if item.loan.DefaultAPRMillionths != nil && item.loan.DefaultMinPayment != nil {
			evaluable = append(evaluable, SavedDebtPayoffSelection{LoanID: item.loan.ID})
		} else {
			missingTermsIDs = append(missingTermsIDs, item.loan.ID)
		}
	}

	if len(evaluable) == 0 && len(missingTermsIDs) == 0 {
		sec.Status = "not_applicable"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "no_outstanding_debt",
			Message: fmt.Sprintf("All active saved lender loans have $0.00 remaining principal as of %s.", asOf),
		}}
		return sec, nil, nil
	}
	if len(evaluable) == 0 {
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "missing_loan_terms",
			Message: fmt.Sprintf("Active saved lender loan(s) [%s] have positive balance as of %s but are missing saved defaultApr and/or defaultMinPayment.", strings.Join(missingTermsIDs, ", "), asOf),
		}}
		return sec, nil, nil
	}

	res, err := compareDebtPayoffWithPlan(ctx, p, CompareDebtPayoffRequest{
		AsOf:                asOf,
		ExtraMonthlyPayment: extraMonthlyPayment,
		SavedLoans:          evaluable,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return OpportunitySectionSummary{}, nil, err
		}
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "invalid_saved_loan_terms",
			Message: fmt.Sprintf("Saved lender loan terms could not be evaluated as of %s: %v", asOf, err),
		}}
		return sec, nil, nil
	}

	sec, items := formatDebtPayoffBriefResult(res)
	if len(missingTermsIDs) > 0 {
		sec.Status = "incomplete"
		sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
			Code:    "partial_loan_terms",
			Message: fmt.Sprintf("Skipped active lender loan(s) [%s] missing saved defaultApr and/or defaultMinPayment; household-wide debt payoff savings are incomplete.", strings.Join(missingTermsIDs, ", ")),
		})
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "lifetime_interest_savings_nominal",
			Value: Balance{},
		}
		for i := range items {
			if !slices.Contains(items[i].item.Caveats, "partial_loan_terms") {
				items[i].item.Caveats = append(items[i].item.Caveats, "partial_loan_terms")
			}
		}
	}
	return sec, items, nil
}

func inspectSavedMortgageForBrief(l budget.LenderLoan, remaining USD, asOf string) string {
	elapsed := calendarMonthsBetween(l.Date, asOf)
	var missing []string
	var details []string
	details = append(details, fmt.Sprintf("%s remaining", formatBriefUSD(remaining)))

	if l.DefaultAPRMillionths == nil {
		missing = append(missing, "defaultApr")
	}
	if l.OriginalTermMonths == nil {
		missing = append(missing, "originalTermMonths")
	} else {
		remMonths := *l.OriginalTermMonths - elapsed
		if remMonths <= 0 {
			missing = append(missing, fmt.Sprintf("originalTermMonths (%d elapsed >= %d)", elapsed, *l.OriginalTermMonths))
		} else {
			details = append(details, fmt.Sprintf("%d months remaining", remMonths))
		}
	}
	if l.PMI == nil {
		missing = append(missing, "pmi")
	} else if v, err := applySavedMortgageDefaults(validatedRefinance{
		hasCurrentRate:      true,
		hasCurrentRemaining: true,
		currentRemainingMonths: max(1, func() int {
			if l.OriginalTermMonths != nil {
				return *l.OriginalTermMonths - elapsed
			}
			return max(1, l.PMI.Months-elapsed)
		}()),
	}, l, asOf); err == nil && v.currentPMI != nil {
		if v.currentPMI.Months > 0 && v.currentPMI.Monthly.Cents() > 0 {
			details = append(details, fmt.Sprintf("%d PMI months remaining", v.currentPMI.Months))
		} else {
			details = append(details, "0 PMI months remaining")
		}
	} else {
		missing = append(missing, "pmi")
	}

	desc := fmt.Sprintf("%q (%s)", l.ID, strings.Join(details, ", "))
	if len(missing) > 0 {
		desc += fmt.Sprintf(" [missing saved terms: %s]", strings.Join(missing, ", "))
	}
	return desc
}

func briefMortgageRefinanceAuto(p budget.Plan, asOf string) (OpportunitySectionSummary, []opportunityWork, error) {
	sec := OpportunitySectionSummary{
		Section:     "mortgage_refinance",
		DetailOp:    "compare-mortgage-refinance",
		Diagnostics: []OpportunityDiagnostic{},
	}
	active, err := activeLenderLoansAsOf(p, asOf)
	if err != nil {
		return sec, nil, err
	}
	if len(active) == 0 {
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "not_configured",
			Message: "Supply mortgageRefinance inputs (loanId or currentBalance and refinance offer terms) to evaluate refinance savings.",
		}}
		return sec, nil, nil
	}

	var positive []activeLoanSnapshot
	var eligible []activeLoanSnapshot
	for _, item := range active {
		if item.remaining.Cents() <= 0 {
			continue
		}
		positive = append(positive, item)
		if isMortgageEligibleLoan(item.loan) {
			eligible = append(eligible, item)
		}
	}
	if len(positive) == 0 {
		sec.Status = "not_applicable"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "no_outstanding_balance",
			Message: fmt.Sprintf("All active saved lender loans have $0.00 remaining principal as of %s.", asOf),
		}}
		return sec, nil, nil
	}

	candidates := eligible
	if len(candidates) == 0 {
		candidates = positive
	}
	descs := make([]string, 0, len(candidates))
	for _, c := range candidates {
		descs = append(descs, inspectSavedMortgageForBrief(c.loan, c.remaining, asOf))
	}
	sec.Status = "insufficient_input"
	sec.Diagnostics = []OpportunityDiagnostic{{
		Code:    "missing_refinance_offer",
		Message: fmt.Sprintf("Saved mortgage candidate(s) as of %s: %s. Supply mortgageRefinance offer terms (newAnnualRate, newTermMonths, closingCostMode, closingCosts, newPMI, horizonMonths) to evaluate refinance savings.", asOf, strings.Join(descs, "; ")),
	}}
	return sec, nil, nil
}

func resolveBriefMortgageLoanID(p budget.Plan, asOf string) (string, *OpportunitySectionSummary, error) {
	active, err := activeLenderLoansAsOf(p, asOf)
	if err != nil {
		return "", nil, err
	}
	if len(active) == 0 {
		sec := OpportunitySectionSummary{
			Section:  "mortgage_refinance",
			Status:   "insufficient_input",
			DetailOp: "compare-mortgage-refinance",
			Diagnostics: []OpportunityDiagnostic{{
				Code:    "not_configured",
				Message: "No active saved lender loan exists to pair with the mortgageRefinance offer; save a lender loan or supply loanId/currentBalance.",
			}},
		}
		return "", &sec, nil
	}
	var positive []activeLoanSnapshot
	var eligible []activeLoanSnapshot
	for _, item := range active {
		if item.remaining.Cents() <= 0 {
			continue
		}
		positive = append(positive, item)
		if isMortgageEligibleLoan(item.loan) {
			eligible = append(eligible, item)
		}
	}
	if len(positive) == 0 {
		sec := OpportunitySectionSummary{
			Section:  "mortgage_refinance",
			Status:   "not_applicable",
			DetailOp: "compare-mortgage-refinance",
			Diagnostics: []OpportunityDiagnostic{{
				Code:    "no_outstanding_balance",
				Message: fmt.Sprintf("All active saved lender loans have $0.00 remaining principal as of %s.", asOf),
			}},
		}
		return "", &sec, nil
	}
	if len(eligible) == 1 {
		return eligible[0].loan.ID, nil, nil
	}
	if len(eligible) > 1 {
		ids := make([]string, 0, len(eligible))
		for _, c := range eligible {
			ids = append(ids, c.loan.ID)
		}
		sec := OpportunitySectionSummary{
			Section:  "mortgage_refinance",
			Status:   "insufficient_input",
			DetailOp: "compare-mortgage-refinance",
			Diagnostics: []OpportunityDiagnostic{{
				Code:    "ambiguous_saved_mortgage",
				Message: fmt.Sprintf("Multiple active saved mortgage-eligible loans exist [%s]; supply mortgageRefinance.loanId to select one.", strings.Join(ids, ", ")),
			}},
		}
		return "", &sec, nil
	}
	if len(positive) == 1 {
		return positive[0].loan.ID, nil, nil
	}
	ids := make([]string, 0, len(positive))
	for _, c := range positive {
		ids = append(ids, c.loan.ID)
	}
	sec := OpportunitySectionSummary{
		Section:  "mortgage_refinance",
		Status:   "insufficient_input",
		DetailOp: "compare-mortgage-refinance",
		Diagnostics: []OpportunityDiagnostic{{
			Code:    "ambiguous_saved_mortgage",
			Message: fmt.Sprintf("Multiple active saved lender loans exist [%s]; supply mortgageRefinance.loanId to select one.", strings.Join(ids, ", ")),
		}},
	}
	return "", &sec, nil
}

func activeInvestmentAccountsByKind(tx household.Reader, kind string) ([]InvestmentAccountDetail, error) {
	var out []InvestmentAccountDetail
	if err := scanInvestmentAccounts(tx, func(d InvestmentAccountDetail) error {
		if d.Account.Archived || d.Account.Kind != kind {
			return nil
		}
		out = append(out, d)
		return nil
	}); err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b InvestmentAccountDetail) int {
		return cmp.Compare(a.Account.ID, b.Account.ID)
	})
	return out, nil
}

func resolveBrief529AccountID(tx household.Reader) (string, *OpportunitySectionSummary, error) {
	accounts, err := activeInvestmentAccountsByKind(tx, "529")
	if err != nil {
		return "", nil, err
	}
	if len(accounts) == 0 {
		sec := OpportunitySectionSummary{
			Section:  "education_529",
			Status:   "insufficient_input",
			DetailOp: "compare-529-funding",
			Diagnostics: []OpportunityDiagnostic{{
				Code:    "not_configured",
				Message: "No active saved 529 account exists; save a 529 account or supply education529.accountId or openingBalance.",
			}},
		}
		return "", &sec, nil
	}
	if len(accounts) == 1 {
		return accounts[0].Account.ID, nil, nil
	}
	ids := make([]string, 0, len(accounts))
	for _, a := range accounts {
		ids = append(ids, a.Account.ID)
	}
	sec := OpportunitySectionSummary{
		Section:  "education_529",
		Status:   "insufficient_input",
		DetailOp: "compare-529-funding",
		Diagnostics: []OpportunityDiagnostic{{
			Code:    "ambiguous_529_account",
			Message: fmt.Sprintf("Multiple active saved 529 accounts exist [%s]; supply education529.accountId to select one.", strings.Join(ids, ", ")),
		}},
	}
	return "", &sec, nil
}

func briefEducation529Auto(tx household.Reader, asOf string, asOfDate time.Time) (OpportunitySectionSummary, []opportunityWork, error) {
	sec := OpportunitySectionSummary{
		Section:     "education_529",
		DetailOp:    "compare-529-funding",
		Diagnostics: []OpportunityDiagnostic{},
	}
	accounts, err := activeInvestmentAccountsByKind(tx, "529")
	if err != nil {
		return sec, nil, err
	}
	if len(accounts) == 0 {
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "not_configured",
			Message: "Supply education529 inputs or save an active 529 account to evaluate 529 education funding and SECURE 2.0 Roth rollover eligibility.",
		}}
		return sec, nil, nil
	}

	type under15Info struct {
		accountID    string
		openedOn     string
		maturityDate string
	}

	zeroCount := 0
	var under15 []under15Info
	var matureIDs []string
	var unverifiedIDs []string
	var specificDiags []OpportunityDiagnostic

	for _, acct := range accounts {
		id := acct.Account.ID
		resolved, err := resolveHousehold529Account(tx, Education529ComparisonRequest{
			AccountID: id,
			AsOf:      asOf,
		})
		if err != nil {
			unverifiedIDs = append(unverifiedIDs, id)
			code := "incomplete_529_account"
			msg := err.Error()
			if strings.Contains(msg, "after statement date") {
				code = "stale_529_flow"
			}
			specificDiags = append(specificDiags, OpportunityDiagnostic{
				Code:    code,
				Message: fmt.Sprintf("Saved 529 account %q could not be fully hydrated as of %s: %s", id, asOf, msg),
			})
			continue
		}

		if resolved.effectiveBalance.Cents() <= 0 {
			zeroCount++
			continue
		}

		if resolved.openedOnSource == "unknown" || resolved.effectiveRollover == nil || resolved.effectiveRollover.AccountOpenedOn == "" {
			unverifiedIDs = append(unverifiedIDs, id)
			specificDiags = append(specificDiags, OpportunityDiagnostic{
				Code:    "missing_529_opened_on",
				Message: fmt.Sprintf("Saved 529 account %q (%s balance as of %s) has no recorded openedOn date to verify the statutory 15-year SECURE 2.0 seasoning rule (IRC §529(c)(3)(E)(i)).", id, formatBriefUSD(resolved.effectiveBalance), asOf),
			})
			if resolved.basisSource == "unknown" {
				specificDiags = append(specificDiags, OpportunityDiagnostic{
					Code:    "missing_529_basis",
					Message: resolved.basisUnknownMsg,
				})
			}
			continue
		}

		openedOnStr := resolved.effectiveRollover.AccountOpenedOn
		openedOnTime, parseErr := parseStrictISODate(openedOnStr)
		if parseErr != nil {
			unverifiedIDs = append(unverifiedIDs, id)
			specificDiags = append(specificDiags, OpportunityDiagnostic{
				Code:    "missing_529_opened_on",
				Message: fmt.Sprintf("Saved 529 account %q has an invalid openedOn date %q.", id, openedOnStr),
			})
			continue
		}
		maturityDate := specialist.Rollover529Anniversary(openedOnTime).Format(time.DateOnly)
		if !specialist.Rollover529Mature(openedOnTime, asOfDate) {
			under15 = append(under15, under15Info{
				accountID:    id,
				openedOn:     openedOnStr,
				maturityDate: maturityDate,
			})
			continue
		}

		matureIDs = append(matureIDs, id)
		if resolved.basisSource == "unknown" && resolved.basisUnknownMsg != "" {
			specificDiags = append(specificDiags, OpportunityDiagnostic{
				Code:    "missing_529_basis",
				Message: resolved.basisUnknownMsg,
			})
		}
	}

	if len(matureIDs) > 0 || len(unverifiedIDs) > 0 {
		sec.Status = "insufficient_input"
		var parts []string
		if len(matureIDs) > 0 {
			parts = append(parts, fmt.Sprintf("15+ year seasoned 529 account(s) [%s] require beneficiary age, earned compensation, same-beneficiary history, and provider-confirmed 5-year seasoned balance", strings.Join(matureIDs, ", ")))
		}
		if len(unverifiedIDs) > 0 {
			parts = append(parts, fmt.Sprintf("529 account(s) [%s] lack verified statement/opening evidence", strings.Join(unverifiedIDs, ", ")))
		}
		sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
			Code:    "missing_529_rollover_evidence",
			Message: fmt.Sprintf("Cannot evaluate SECURE 2.0 529-to-Roth rollover as of %s without explicit education529 inputs: %s.", asOf, strings.Join(parts, "; ")),
		})
		sec.Diagnostics = append(sec.Diagnostics, specificDiags...)
		return sec, nil, nil
	}

	if len(under15) > 0 {
		sec.Status = "not_applicable"
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "rollover_transferable",
			Value: KnownBalance(USD{}),
		}
		descs := make([]string, 0, len(under15))
		for _, u := range under15 {
			descs = append(descs, fmt.Sprintf("%q (opened %s, matures %s)", u.accountID, u.openedOn, u.maturityDate))
		}
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "account_under_15_years",
			Message: fmt.Sprintf("Active positive-balance 529 account(s) have not met the statutory 15-year seasoning rule (IRC §529(c)(3)(E)(i)) as of %s: %s.", asOf, strings.Join(descs, ", ")),
		}}
		return sec, nil, nil
	}

	// All active 529 accounts have $0.00 balance.
	sec.Status = "not_applicable"
	sec.HeadlineMetric = &OpportunityMetric{
		Kind:  "rollover_transferable",
		Value: KnownBalance(USD{}),
	}
	ids := make([]string, 0, len(accounts))
	for _, a := range accounts {
		ids = append(ids, a.Account.ID)
	}
	sec.Diagnostics = []OpportunityDiagnostic{{
		Code:    "zero_529_balance",
		Message: fmt.Sprintf("All active 529 account(s) [%s] have $0.00 balance as of %s (%d account(s)).", strings.Join(ids, ", "), asOf, zeroCount),
	}}
	return sec, nil, nil
}

func hasPlanHouseholdBenefitsHSA(plan Plan) bool {
	if plan.HouseholdBenefits == nil {
		return false
	}
	for _, acct := range plan.HouseholdBenefits.Accounts {
		if acct.Kind == HouseholdBenefitsAccountsKindKindHSA {
			return true
		}
	}
	return false
}

func clampBriefInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func derive2026LTCGRate(filingStatus string, taxableIncome USD) (float64, error) {
	if taxableIncome.Cents() < 0 {
		return 0, errors.New("currentTaxableIncome must be nonnegative")
	}
	rules, err := specialist.ResolveTaxRulesYear(2026, filingStatus, 0)
	if err != nil {
		return 0, err
	}
	c := taxableIncome.Cents()
	switch {
	case c <= rules.LTCGZeroBracketTopCents:
		return 0.0, nil
	case c <= rules.LTCGFifteenBracketTopCents:
		return 0.15, nil
	default:
		return 0.20, nil
	}
}

func briefHSAStrategyAuto(ctx context.Context, tx household.Reader, asOfDate time.Time, sc resolvedBriefScenario) (OpportunitySectionSummary, []opportunityWork, error) {
	sec := OpportunitySectionSummary{
		Section:     "hsa_strategy",
		DetailOp:    "compare-hsa-strategy",
		Diagnostics: []OpportunityDiagnostic{},
	}

	activeHSAs, err := activeInvestmentAccountsByKind(tx, "hsa")
	if err != nil {
		return sec, nil, err
	}

	var (
		invBalanceCents int64
		invAllKnown     = len(activeHSAs) > 0
		receiptCents    int64
		receiptErr      error
		invIDs          = make([]string, 0, len(activeHSAs))
	)
	for _, d := range activeHSAs {
		invIDs = append(invIDs, d.Account.ID)
		if bal, known := d.Account.Balance.Value(); known && bal.Cents() >= 0 {
			if invAllKnown {
				if sum, addErr := checkedAdd64(invBalanceCents, bal.Cents()); addErr == nil {
					invBalanceCents = sum
				} else {
					invAllKnown = false
				}
			}
		} else {
			invAllKnown = false
		}
		if receiptErr == nil {
			rSum, rErr := sumUnreimbursedHSAReceipts(tx, d.Account)
			if rErr != nil {
				receiptErr = rErr
			} else if sum, addErr := checkedAdd64(receiptCents, rSum.Cents()); addErr == nil {
				receiptCents = sum
			} else {
				receiptErr = addErr
			}
		}
	}
	receiptTotal := USDFromCents(receiptCents)

	inventorySummary := func() string {
		if len(activeHSAs) == 0 {
			return ""
		}
		balDesc := "unknown balance"
		if invAllKnown {
			balDesc = fmt.Sprintf("%s balance", formatBriefUSD(USDFromCents(invBalanceCents)))
		}
		receiptDesc := fmt.Sprintf("%s unreimbursed receipts", formatBriefUSD(receiptTotal))
		if receiptErr != nil {
			receiptDesc = fmt.Sprintf("receipt ledger error (%v)", receiptErr)
		}
		return fmt.Sprintf("Hydrated active HSA inventory [%s] (%s, %s).", strings.Join(invIDs, ", "), balDesc, receiptDesc)
	}

	switch sc.state {
	case briefScenarioAmbiguous:
		return ambiguousScenarioSection("hsa_strategy", "compare-hsa-strategy", sc), nil, nil
	case briefScenarioUnavailable:
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "scenario_unavailable",
			Message: fmt.Sprintf("Saved scenario %q could not be resolved for HSA strategy evaluation: %v", sc.id, sc.loadErr),
		}}
		return sec, nil, nil
	case briefScenarioNone:
		sec.Status = "insufficient_input"
		if len(activeHSAs) == 0 {
			sec.Diagnostics = []OpportunityDiagnostic{{
				Code:    "not_configured",
				Message: "Supply hsaStrategy inputs or configure HSA retirement assumptions in a saved scenario to evaluate HSA spend-now versus invest-and-defer compounding advantage.",
			}}
		} else {
			sec.Diagnostics = []OpportunityDiagnostic{{
				Code:    "missing_hsa_strategy_assumptions",
				Message: fmt.Sprintf("%s Save a scenario with hsaRetirement assumptions (annualQualifiedMedicalSpend, expectedReturn, coverageType, marginalRateOverride, filingStatus, currentTaxableIncome) or pass inline hsaStrategy inputs.", inventorySummary()),
			}}
		}
		return sec, nil, nil
	}

	// briefScenarioResolved
	hasBenefitsHSA := hasPlanHouseholdBenefitsHSA(sc.plan)
	hasRetirementHSA := sc.plan.HSARetirement != nil
	if !hasBenefitsHSA && !hasRetirementHSA {
		sec.Status = "insufficient_input"
		if len(activeHSAs) == 0 {
			sec.Diagnostics = []OpportunityDiagnostic{{
				Code:    "not_configured",
				Message: "Supply hsaStrategy inputs or configure HSA retirement assumptions in a saved scenario to evaluate HSA spend-now versus invest-and-defer compounding advantage.",
			}}
		} else {
			sec.Diagnostics = []OpportunityDiagnostic{{
				Code:    "missing_hsa_strategy_assumptions",
				Message: fmt.Sprintf("%s Scenario %q defines no HSA strategy assumptions (annualQualifiedMedicalSpend, expectedReturn, coverageType, marginalRateOverride, filingStatus, currentTaxableIncome).", inventorySummary(), sc.id),
			}}
		}
		return sec, nil, nil
	}

	planForResolve := sc.plan
	if !hasBenefitsHSA && planForResolve.HouseholdBenefits != nil {
		planForResolve.HouseholdBenefits = nil
	}
	startYear := asOfDate.Year()
	baseReq := HSAStrategyComparisonRequest{
		Scenario:  sc.id,
		StartYear: &startYear,
	}
	resolved, scenarioUnsupported, err := resolveHSARequestFromPlan(baseReq, planForResolve)
	if err != nil {
		sec.Status = "insufficient_input"
		msg := fmt.Sprintf("Saved scenario %q HSA configuration could not be hydrated: %v", sc.id, err)
		if inv := inventorySummary(); inv != "" {
			msg = inv + " " + msg
		}
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "missing_hsa_strategy_assumptions",
			Message: msg,
		}}
		return sec, nil, nil
	}

	// Supplement medical spend from HSARetirement when HouseholdBenefits was primary.
	if hasBenefitsHSA && sc.plan.HSARetirement != nil {
		hr := sc.plan.HSARetirement
		if resolved.AnnualQualifiedMedicalExpenses == nil && hr.AnnualQualifiedMedicalSpend != nil {
			qme := *hr.AnnualQualifiedMedicalSpend
			resolved.AnnualQualifiedMedicalExpenses = &qme
		}
		if resolved.CurrentOrdinaryMarginalRate == nil && hr.MarginalRateOverride != nil {
			r := *hr.MarginalRateOverride
			resolved.CurrentOrdinaryMarginalRate = &r
		}
	}

	// If scenario omitted opening HSA balance, use sole active HSA inventory account balance when known.
	if resolved.OpeningHSABalance == nil && len(activeHSAs) == 1 && invAllKnown {
		bal := USDFromCents(invBalanceCents)
		resolved.OpeningHSABalance = &bal
	}

	if receiptErr != nil {
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "invalid_hsa_receipts",
			Message: fmt.Sprintf("Saved HSA receipt ledger could not be hydrated: %v", receiptErr),
		}}
		return sec, nil, nil
	}
	if resolved.ExistingUnreimbursedReceipts == nil {
		rCopy := receiptTotal
		resolved.ExistingUnreimbursedReceipts = &rCopy
	}

	resolved.HorizonYears = clampBriefInt(int(sc.plan.Years), 1, 50)
	resolved.AlternativeAnnualReturn = sc.plan.Stocks.AnnualAppreciationRate
	resolved.AlternativeAnnualYieldRate = 0.0
	resolved.AlternativeYieldTaxKind = "qualified_dividend"
	if resolved.ContributionChannel == "" && resolved.AnnualEmployeeContribution != nil && resolved.AnnualEmployeeContribution.Cents() > 0 {
		resolved.ContributionChannel = "direct_form_8889"
	}
	if resolved.Spouse != nil && resolved.Spouse.ContributionChannel == "" && resolved.Spouse.AnnualEmployeeContribution != nil && resolved.Spouse.AnnualEmployeeContribution.Cents() > 0 {
		resolved.Spouse.ContributionChannel = "direct_form_8889"
	}

	var missingAssumptions []string
	if resolved.OwnerAge == nil {
		missingAssumptions = append(missingAssumptions, "ownerAge")
	}
	if resolved.OpeningHSABalance == nil {
		missingAssumptions = append(missingAssumptions, "openingHsaBalance")
	}
	if resolved.Coverage == "" {
		missingAssumptions = append(missingAssumptions, "coverageType")
	}
	if resolved.AnnualQualifiedMedicalExpenses == nil {
		missingAssumptions = append(missingAssumptions, "annualQualifiedMedicalSpend")
	}
	if resolved.HSAAnnualReturn == nil {
		missingAssumptions = append(missingAssumptions, "expectedReturn")
	}
	if resolved.CurrentOrdinaryMarginalRate == nil {
		missingAssumptions = append(missingAssumptions, "marginalRateOverride")
	}
	if _, rateErr := hsaRateToMillionths(resolved.AlternativeAnnualReturn, hsaRateMillionthsScale, "[0, 1]"); rateErr != nil {
		missingAssumptions = append(missingAssumptions, "stocks.annualAppreciationRate")
	}

	// TerminalWithdrawalKind from DrawdownMode.
	if sc.plan.HSARetirement != nil && sc.plan.HSARetirement.DrawdownMode != nil {
		switch *sc.plan.HSARetirement.DrawdownMode {
		case HSARetirementDrawdownModeKindMedicalFirst:
			resolved.TerminalWithdrawalKind = "qualified_medical"
		case HSARetirementDrawdownModeKindNonMedical:
			resolved.TerminalWithdrawalKind = "shoebox_then_nonqualified"
		default:
			missingAssumptions = append(missingAssumptions, fmt.Sprintf("drawdownMode(%s)", *sc.plan.HSARetirement.DrawdownMode))
		}
	} else {
		resolved.TerminalWithdrawalKind = "qualified_medical"
	}

	// Derive 2026 IRS LTCG bracket (0%/15%/20%) from (FilingStatus, CurrentTaxableIncome).
	var missingLTCGParts []string
	if sc.plan.HSARetirement == nil || sc.plan.HSARetirement.FilingStatus == nil || *sc.plan.HSARetirement.FilingStatus == "" {
		missingLTCGParts = append(missingLTCGParts, "filingStatus")
	}
	if sc.plan.HSARetirement == nil || sc.plan.HSARetirement.CurrentTaxableIncome == nil {
		missingLTCGParts = append(missingLTCGParts, "currentTaxableIncome")
	}
	if len(missingLTCGParts) == 0 {
		ltcgRate, ltcgErr := derive2026LTCGRate(string(*sc.plan.HSARetirement.FilingStatus), *sc.plan.HSARetirement.CurrentTaxableIncome)
		if ltcgErr != nil {
			missingLTCGParts = append(missingLTCGParts, fmt.Sprintf("filingStatus/currentTaxableIncome (%v)", ltcgErr))
		} else {
			resolved.LongTermCapitalGainsRate = ltcgRate
		}
	}

	if len(missingAssumptions) > 0 || len(missingLTCGParts) > 0 {
		sec.Status = "insufficient_input"
		prefix := ""
		if resolved.OpeningHSABalance != nil {
			prefix = fmt.Sprintf("Hydrated HSA balance %s and %s unreimbursed receipts", formatBriefUSD(*resolved.OpeningHSABalance), formatBriefUSD(receiptTotal))
		} else if inv := inventorySummary(); inv != "" {
			prefix = strings.TrimSuffix(inv, ".")
		}
		if len(missingAssumptions) > 0 {
			msg := fmt.Sprintf("Scenario %q is missing required HSA strategy assumptions [%s].", sc.id, strings.Join(missingAssumptions, ", "))
			if prefix != "" {
				msg = prefix + "; " + msg
			}
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    "missing_hsa_strategy_assumptions",
				Message: msg,
			})
		}
		if len(missingLTCGParts) > 0 {
			msg := fmt.Sprintf("Scenario %q is missing required 2026 LTCG rate inputs [%s] to derive longTermCapitalGainsRate.", sc.id, strings.Join(missingLTCGParts, ", "))
			if prefix != "" {
				msg = prefix + "; " + msg
			}
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    "missing_hsa_ltcg_rate",
				Message: msg,
			})
		}
		return sec, nil, nil
	}

	res, err := evaluateHSAStrategy(ctx, resolved, false, scenarioUnsupported)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return OpportunitySectionSummary{}, nil, err
		}
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "missing_hsa_strategy_assumptions",
			Message: fmt.Sprintf("Hydrated HSA strategy for scenario %q could not be evaluated: %v", sc.id, err),
		}}
		return sec, nil, nil
	}

	sec, items := formatHSAStrategyBriefResult(res, []string{"zero_assumed_alternative_dividend_yield"})
	return sec, items, nil
}

type briefRothPair struct {
	sourceIdx         int
	sourceID          string
	destID            string
	priorBalanceCents int64
}

func briefRothConversionAuto(ctx context.Context, asOfDate time.Time, sc resolvedBriefScenario) (OpportunitySectionSummary, []opportunityWork, error) {
	sec := OpportunitySectionSummary{
		Section:     "roth_conversion",
		DetailOp:    "compare-roth-conversions",
		Diagnostics: []OpportunityDiagnostic{},
	}

	switch sc.state {
	case briefScenarioAmbiguous:
		return ambiguousScenarioSection("roth_conversion", "compare-roth-conversions", sc), nil, nil
	case briefScenarioUnavailable:
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "scenario_unavailable",
			Message: fmt.Sprintf("Saved scenario %q could not be resolved for Roth conversion evaluation: %v", sc.id, sc.loadErr),
		}}
		return sec, nil, nil
	case briefScenarioNone:
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "not_configured",
			Message: "Supply rothConversion inputs or save a scenario with householdRmd traditional and Roth IRA accounts to evaluate Roth conversion headroom.",
		}}
		return sec, nil, nil
	}

	rmd := sc.plan.HouseholdRMD
	if rmd == nil {
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "not_configured",
			Message: fmt.Sprintf("Saved scenario %q defines no householdRmd configuration; configure householdRmd or supply rothConversion inputs.", sc.id),
		}}
		return sec, nil, nil
	}

	if int(rmd.FirstCalendarYear) != asOfDate.Year() {
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "scenario_tax_year_mismatch",
			Message: fmt.Sprintf("Saved scenario %q householdRmd.firstCalendarYear (%d) does not match asOf year (%d).", sc.id, int(rmd.FirstCalendarYear), asOfDate.Year()),
		}}
		return sec, nil, nil
	}

	var pairs []briefRothPair
	for i, acc := range rmd.Accounts {
		if acc.ID == nil || strings.TrimSpace(*acc.ID) == "" || acc.PriorDecemberBalance.Cents() <= 0 {
			continue
		}
		if acc.OwnerID == nil || strings.TrimSpace(*acc.OwnerID) == "" {
			continue
		}
		srcOwner := strings.TrimSpace(*acc.OwnerID)
		for _, roth := range rmd.RothAccounts {
			if strings.TrimSpace(roth.ID) == "" {
				continue
			}
			if strings.TrimSpace(roth.OwnerID) != srcOwner {
				continue
			}
			pairs = append(pairs, briefRothPair{
				sourceIdx:         i,
				sourceID:          *acc.ID,
				destID:            roth.ID,
				priorBalanceCents: acc.PriorDecemberBalance.Cents(),
			})
		}
	}

	if len(pairs) == 0 {
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "missing_roth_conversion_pair",
			Message: fmt.Sprintf("Saved scenario %q has no same-owner Traditional IRA (with positive priorDecemberBalance and id) and Roth IRA pair for Roth conversion evaluation.", sc.id),
		}}
		return sec, nil, nil
	}

	slices.SortFunc(pairs, func(a, b briefRothPair) int {
		if c := cmp.Compare(b.priorBalanceCents, a.priorBalanceCents); c != 0 {
			return c
		}
		if c := cmp.Compare(a.sourceID, b.sourceID); c != 0 {
			return c
		}
		return cmp.Compare(a.destID, b.destID)
	})
	selected := pairs[0]

	var extraCaveats []string
	if len(pairs) > 1 {
		extraCaveats = append(extraCaveats, "auto_selected_largest_traditional_ira")
	}
	for i, acc := range rmd.Accounts {
		if i != selected.sourceIdx && acc.PriorDecemberBalance.Cents() > 0 {
			extraCaveats = append(extraCaveats, "additional_traditional_ira_accounts_exist")
			break
		}
	}

	res, err := CompareRothConversions(ctx, RothConversionComparisonRequest{
		Plan:          sc.plan,
		SourceID:      selected.sourceID,
		DestinationID: selected.destID,
		Month:         int(asOfDate.Month()),
		hasPlan:       true,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return OpportunitySectionSummary{}, nil, err
		}
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "incomplete_scenario_roth_conversion",
			Message: fmt.Sprintf("Saved scenario %q Roth conversion pair (%s -> %s) could not be evaluated: %v", sc.id, selected.sourceID, selected.destID, err),
		}}
		return sec, nil, nil
	}

	sec, items := formatRothConversionBriefResult(res, selected.sourceID, selected.destID, extraCaveats)
	return sec, items, nil
}

func hasScenarioRMDAccounts(plan Plan) bool {
	if plan.HouseholdRMD != nil && len(plan.HouseholdRMD.Accounts) > 0 {
		return true
	}
	if plan.HouseholdBenefits != nil {
		for _, ba := range plan.HouseholdBenefits.Accounts {
			if ba.Kind == HouseholdBenefitsAccountsKindKind401K {
				return true
			}
		}
	}
	return false
}

func hasExplicitScenarioOwnerBirthDate(plan Plan, ownerID string) bool {
	if plan.HouseholdBenefits != nil {
		for _, ba := range plan.HouseholdBenefits.Accounts {
			if ba.OwnerID == ownerID && ba.BirthDate != "" {
				return true
			}
		}
	}
	if plan.HouseholdRMD != nil {
		for _, qcd := range plan.HouseholdRMD.QualifiedCharitableDistributions {
			if qcd.OwnerID == ownerID && qcd.OwnerBirthDate != "" {
				return true
			}
		}
	}
	return false
}

func activeRMDRetirementInventory(tx household.Reader) ([]InvestmentAccountDetail, error) {
	var out []InvestmentAccountDetail
	if err := scanInvestmentAccounts(tx, func(d InvestmentAccountDetail) error {
		if d.Account.Archived {
			return nil
		}
		if _, eligible := inventoryKindToRMDAccountType(d.Account.Kind); !eligible {
			return nil
		}
		out = append(out, d)
		return nil
	}); err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b InvestmentAccountDetail) int {
		return cmp.Compare(a.Account.ID, b.Account.ID)
	})
	return out, nil
}

func classifyAutoRMDError(err error) OpportunityDiagnostic {
	code := "incomplete_scenario_rmd"
	if ptr, ok := contractjson.Pointer(err); ok {
		switch ptr {
		case "/ownerBirthDate", "/owners":
			code = "missing_owner_birth_date"
		case "/firstCalendarYear":
			code = "scenario_tax_year_mismatch"
		}
	}
	return OpportunityDiagnostic{
		Code:    code,
		Message: err.Error(),
	}
}

func briefRMDQCDAuto(ctx context.Context, tx household.Reader, asOfDate time.Time, sc resolvedBriefScenario) (OpportunitySectionSummary, []opportunityWork, error) {
	sec := OpportunitySectionSummary{
		Section:     "rmd_qcd",
		DetailOp:    "compare-rmd-schedule",
		Diagnostics: []OpportunityDiagnostic{},
	}

	if asOfDate.Year() < 2026 {
		sec.Status = "unsupported"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "unsupported_tax_year",
			Message: fmt.Sprintf("RMD and QCD schedule evaluation requires tax year 2026 or later (asOf year is %d).", asOfDate.Year()),
		}}
		return sec, nil, nil
	}

	switch sc.state {
	case briefScenarioAmbiguous:
		return ambiguousScenarioSection("rmd_qcd", "compare-rmd-schedule", sc), nil, nil
	case briefScenarioUnavailable:
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "scenario_unavailable",
			Message: fmt.Sprintf("Saved scenario %q could not be resolved for RMD/QCD evaluation: %v", sc.id, sc.loadErr),
		}}
		return sec, nil, nil
	}

	if sc.state == briefScenarioResolved && hasScenarioRMDAccounts(sc.plan) {
		includeSaved := true
		res, err := compareRMDScheduleWithTx(ctx, tx, RMDScheduleRequest{
			ScenarioID:        sc.id,
			FirstCalendarYear: asOfDate.Year(),
			Years:             1,
			IncludeSavedQCDs:  &includeSaved,
		})
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return OpportunitySectionSummary{}, nil, err
			}
			sec.Status = "insufficient_input"
			sec.Diagnostics = []OpportunityDiagnostic{classifyAutoRMDError(err)}
			return sec, nil, nil
		}
		sec, items := formatRMDQCDBriefResult(res)
		return sec, items, nil
	}

	invAccounts, err := activeRMDRetirementInventory(tx)
	if err != nil {
		return sec, nil, err
	}
	if len(invAccounts) == 0 {
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "not_configured",
			Message: "Supply rmd inputs or save RMD-eligible retirement accounts with owner birth dates and prior-Dec-31 valuations to evaluate current-year RMD and QCD obligations.",
		}}
		return sec, nil, nil
	}

	priorDec31 := fmt.Sprintf("%04d-12-31", asOfDate.Year()-1)
	accountIDs := make([]string, 0, len(invAccounts))
	var missingPriorDec31IDs []string
	var invalidOwnerAccts []string
	ownerSet := make(map[string]struct{})
	var uniqueOwners []string

	for _, d := range invAccounts {
		id := d.Account.ID
		accountIDs = append(accountIDs, id)

		history, err := readValuations(tx, id)
		if err != nil {
			return sec, nil, err
		}
		snap, found := valuationAsOf(history, priorDec31)
		validPrior := false
		if found && snap.Account.AsOf == priorDec31 {
			if bal, known := snap.Account.Balance.Value(); known && bal.Cents() >= 0 {
				validPrior = true
				if snap.Account.DesignatedRothBalance != nil {
					rc := snap.Account.DesignatedRothBalance.Cents()
					if rc < 0 || rc > bal.Cents() {
						validPrior = false
					}
				}
			}
		}
		if !validPrior {
			missingPriorDec31IDs = append(missingPriorDec31IDs, id)
		}

		if len(d.Account.Owners) != 1 || strings.TrimSpace(d.Account.Owners[0]) == "" {
			invalidOwnerAccts = append(invalidOwnerAccts, id)
		} else {
			owner := d.Account.Owners[0]
			if _, seen := ownerSet[owner]; !seen {
				ownerSet[owner] = struct{}{}
				uniqueOwners = append(uniqueOwners, owner)
			}
		}
	}
	slices.Sort(uniqueOwners)

	var missingBirthOwners []string
	for _, owner := range uniqueOwners {
		if sc.state != briefScenarioResolved {
			missingBirthOwners = append(missingBirthOwners, owner)
			continue
		}
		if len(uniqueOwners) == 1 {
			if _, _, err := resolveScenarioOwnerBirthDate(sc.plan, owner, "", time.Time{}, "", "/ownerBirthDate"); err != nil {
				missingBirthOwners = append(missingBirthOwners, owner)
			}
		} else {
			if !hasExplicitScenarioOwnerBirthDate(sc.plan, owner) {
				missingBirthOwners = append(missingBirthOwners, owner)
				continue
			}
			if _, _, err := resolveScenarioOwnerBirthDate(sc.plan, owner, "", time.Time{}, "", "/owners"); err != nil {
				missingBirthOwners = append(missingBirthOwners, owner)
			}
		}
	}

	if len(invalidOwnerAccts) > 0 || len(missingBirthOwners) > 0 || len(missingPriorDec31IDs) > 0 {
		sec.Status = "insufficient_input"
		if len(invalidOwnerAccts) > 0 || len(missingBirthOwners) > 0 {
			var parts []string
			if len(missingBirthOwners) > 0 {
				parts = append(parts, fmt.Sprintf("missing unambiguous exact YYYY-MM-DD birth date in saved scenario for owner(s) [%s]", strings.Join(missingBirthOwners, ", ")))
			}
			if len(invalidOwnerAccts) > 0 {
				parts = append(parts, fmt.Sprintf("retirement account(s) [%s] must have a single named owner", strings.Join(invalidOwnerAccts, ", ")))
			}
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    "missing_owner_birth_date",
				Message: fmt.Sprintf("Cannot evaluate RMD obligations for active retirement inventory [%s]: %s.", strings.Join(accountIDs, ", "), strings.Join(parts, "; ")),
			})
		}
		if len(missingPriorDec31IDs) > 0 {
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    "missing_prior_dec31_valuation",
				Message: fmt.Sprintf("Active retirement account(s) [%s] require an exact %s known statement balance valuation to compute %d RMDs.", strings.Join(missingPriorDec31IDs, ", "), priorDec31, asOfDate.Year()),
			})
		}
		return sec, nil, nil
	}

	includeSaved := true
	res, err := compareRMDScheduleWithTx(ctx, tx, RMDScheduleRequest{
		ScenarioID:        sc.id,
		AccountIDs:        accountIDs,
		FirstCalendarYear: asOfDate.Year(),
		Years:             1,
		IncludeSavedQCDs:  &includeSaved,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return OpportunitySectionSummary{}, nil, err
		}
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{classifyAutoRMDError(err)}
		return sec, nil, nil
	}
	sec, items := formatRMDQCDBriefResult(res)
	return sec, items, nil
}

func briefSocialSecurityAuto(ctx context.Context, tx household.Reader, sc resolvedBriefScenario) (OpportunitySectionSummary, []opportunityWork, error) {
	sec := OpportunitySectionSummary{
		Section:     "social_security",
		DetailOp:    "compare-social-security-claiming",
		Diagnostics: []OpportunityDiagnostic{},
	}

	switch sc.state {
	case briefScenarioAmbiguous:
		return ambiguousScenarioSection("social_security", "compare-social-security-claiming", sc), nil, nil
	case briefScenarioUnavailable:
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "scenario_unavailable",
			Message: fmt.Sprintf("Saved scenario %q could not be resolved for Social Security claiming evaluation: %v", sc.id, sc.loadErr),
		}}
		return sec, nil, nil
	case briefScenarioNone:
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "not_configured",
			Message: "Supply socialSecurity inputs or save a scenario with Social Security PIA, taxpayerBirthDates, and earner_death events to evaluate Social Security claiming uplift.",
		}}
		return sec, nil, nil
	}

	if len(sc.plan.SocialSecurity) == 0 {
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "not_configured",
			Message: fmt.Sprintf("Saved scenario %q defines no socialSecurity entries; configure socialSecurity or supply inline socialSecurity inputs.", sc.id),
		}}
		return sec, nil, nil
	}

	if _, err := socialSecuritySpousesFromPlan(sc.plan); err != nil {
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "incomplete_scenario_social_security",
			Message: fmt.Sprintf("Saved scenario %q Social Security configuration is incomplete for claiming comparison: %v", sc.id, err),
		}}
		return sec, nil, nil
	}

	res, err := compareSocialSecurityClaimingWithTx(ctx, tx, SocialSecurityClaimingRequest{
		Scenario: sc.id,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return OpportunitySectionSummary{}, nil, err
		}
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "incomplete_scenario_social_security",
			Message: fmt.Sprintf("Saved scenario %q Social Security claiming comparison could not be evaluated: %v", sc.id, err),
		}}
		return sec, nil, nil
	}

	sec, items := formatSocialSecurityBriefResult(res, []string{"real_discount_rate_zero_default"})
	return sec, items, nil
}

func briefHealthcareBridgeAuto(ctx context.Context, tx household.Reader, sc resolvedBriefScenario) (OpportunitySectionSummary, []opportunityWork, error) {
	sec := OpportunitySectionSummary{
		Section:     "healthcare_bridge",
		DetailOp:    "compare-healthcare-bridge",
		Diagnostics: []OpportunityDiagnostic{},
	}

	switch sc.state {
	case briefScenarioAmbiguous:
		return ambiguousScenarioSection("healthcare_bridge", "compare-healthcare-bridge", sc), nil, nil
	case briefScenarioUnavailable:
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "scenario_unavailable",
			Message: fmt.Sprintf("Saved scenario %q could not be resolved for healthcare bridge evaluation: %v", sc.id, sc.loadErr),
		}}
		return sec, nil, nil
	case briefScenarioNone:
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "not_configured",
			Message: "Supply healthcareBridge inputs or save a scenario with householdRmd.marketplaceCoverage to evaluate pre-65 COBRA-versus-ACA premiums, cash shortfalls, and 400% FPL cliff proximity.",
		}}
		return sec, nil, nil
	}

	if sc.plan.HouseholdRMD == nil || sc.plan.HouseholdRMD.MarketplaceCoverage == nil {
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "not_configured",
			Message: fmt.Sprintf("Saved scenario %q defines no householdRmd.marketplaceCoverage; configure marketplaceCoverage or supply inline healthcareBridge inputs.", sc.id),
		}}
		return sec, nil, nil
	}

	res, err := compareHealthcareBridgeTx(ctx, tx, HealthcareBridgeRequest{
		Scenario: sc.id,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return OpportunitySectionSummary{}, nil, err
		}
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "incomplete_scenario_healthcare_bridge",
			Message: fmt.Sprintf("Saved scenario %q healthcare bridge configuration is incomplete: %v", sc.id, err),
		}}
		return sec, nil, nil
	}

	sec, items := formatHealthcareBridgeBriefResult(res)
	return sec, items, nil
}

func briefGoalFeasibility(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	asOf string,
	in *GoalFeasibilityBriefInput,
) (OpportunitySectionSummary, []opportunityWork, error) {
	if in == nil {
		activeGoals, err := listHouseholdGoalsTx(tx, ListHouseholdGoalsRequest{
			AsOf:   asOf,
			Status: GoalStatusActive,
		})
		if err != nil {
			return OpportunitySectionSummary{}, nil, err
		}
		if len(activeGoals) == 0 {
			return OpportunitySectionSummary{
				Section:          "goal_feasibility",
				Status:           "insufficient_input",
				OpportunityCount: 0,
				DetailOp:         "evaluate-goal-feasibility",
				Diagnostics: []OpportunityDiagnostic{{
					Code:    "not_configured",
					Message: "Save an active household goal and baseline financial plan or supply goalFeasibility inputs to evaluate competing-goal feasibility.",
				}},
			}, nil, nil
		}

		plansAsOf, err := listBaselinePlansAsOfTx(tx, asOf)
		if err != nil {
			return OpportunitySectionSummary{}, nil, err
		}
		if _, planErr := selectDefaultOrSoleBaselinePlan(plansAsOf, asOf); planErr != nil {
			if errors.Is(planErr, household.ErrNotFound) {
				return OpportunitySectionSummary{
					Section:          "goal_feasibility",
					Status:           "insufficient_input",
					OpportunityCount: 0,
					DetailOp:         "evaluate-goal-feasibility",
					Diagnostics: []OpportunityDiagnostic{{
						Code:    "missing_baseline_plan",
						Message: fmt.Sprintf("Found %d active household goal(s) as of %s, but no active baseline financial plan exists; save an active baseline plan to evaluate goal feasibility.", len(activeGoals), asOf),
					}},
				}, nil, nil
			}
			return OpportunitySectionSummary{
				Section:          "goal_feasibility",
				Status:           "insufficient_input",
				OpportunityCount: 0,
				DetailOp:         "evaluate-goal-feasibility",
				Diagnostics: []OpportunityDiagnostic{{
					Code:    "ambiguous_baseline_plan",
					Message: fmt.Sprintf("Multiple active baseline financial plans exist as of %s without a \"default\" plan; supply goalFeasibility.planId to evaluate goal feasibility.", asOf),
				}},
			}, nil, nil
		}

		res, err := evaluateGoalFeasibilityTx(ctx, tx, dbPath, EvaluateGoalFeasibilityRequest{
			AsOf: asOf,
		})
		if err != nil {
			return OpportunitySectionSummary{}, nil, err
		}
		sec, items := formatGoalFeasibilityBriefResult(res)
		return sec, items, nil
	}

	canon, err := in.toEvaluateGoalFeasibilityRequest(asOf).Canonical()
	if err != nil {
		return OpportunitySectionSummary{}, nil, wrapSubRequestError("goalFeasibility", err)
	}
	res, err := evaluateGoalFeasibilityTx(ctx, tx, dbPath, canon)
	if err != nil {
		return OpportunitySectionSummary{}, nil, wrapSubRequestError("goalFeasibility", err)
	}
	sec, items := formatGoalFeasibilityBriefResult(res)
	return sec, items, nil
}

func formatGoalFeasibilityBriefResult(res GoalFeasibilityResult) (OpportunitySectionSummary, []opportunityWork) {
	sec := OpportunitySectionSummary{
		Section:     "goal_feasibility",
		DetailOp:    "evaluate-goal-feasibility",
		Diagnostics: []OpportunityDiagnostic{},
	}

	goals := res.Goals
	conflicts := res.Conflicts
	monthlyCapShortfall := res.BaselineSummary.MonthlyCapacityShortfall
	completeness := res.Completeness
	missingInputs := res.MissingInputs
	var modeCaveats []string

	switch {
	case res.Sensitivity != nil:
		goals = res.Sensitivity.RevisedGoals
		conflicts = res.Sensitivity.RevisedConflicts
		monthlyCapShortfall = res.Sensitivity.MonthlyCapacityShortfallAfter
		modeCaveats = append(modeCaveats, "assumption_sensitivity_applied")
	case res.LifeEventImpact != nil:
		goals = res.LifeEventImpact.PostShockGoals
		conflicts = res.LifeEventImpact.PostShockConflicts
		monthlyCapShortfall = res.LifeEventImpact.MonthlyCapacityShortfallAfter
		if res.LifeEventImpact.Completeness != BaselineCompletenessComplete {
			completeness = res.LifeEventImpact.Completeness
		}
		if len(res.LifeEventImpact.MissingInputs) > 0 {
			missingInputs = append(slices.Clone(missingInputs), res.LifeEventImpact.MissingInputs...)
		}
		modeCaveats = append(modeCaveats, "hypothetical_life_event_applied")
	}

	seenDiag := make(map[string]struct{}, len(res.BaselineSummary.Diagnostics))
	staleMsg := ""
	for _, d := range res.BaselineSummary.Diagnostics {
		code := string(d.Code)
		if code == "stale_assumptions" && staleMsg == "" {
			staleMsg = d.Message
		}
		key := code + "\x00" + d.Message
		if _, dup := seenDiag[key]; dup {
			continue
		}
		seenDiag[key] = struct{}{}
		sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
			Code:    code,
			Message: d.Message,
		})
	}

	if len(goals) == 0 && len(conflicts) == 0 && !res.BaselineSummary.AssumptionsStale {
		sec.Status = "not_applicable"
		sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
			Code:    "no_bound_active_goals",
			Message: fmt.Sprintf("Baseline plan %q has no bound active household goals as of %s.", res.PlanID, res.AsOf),
		})
		return sec, nil
	}

	if completeness == BaselineCompletenessComplete {
		sec.Status = "ready"
	} else {
		sec.Status = "incomplete"
		if len(missingInputs) > 0 {
			uniqueMissing := make([]string, 0, len(missingInputs))
			seenMissing := make(map[string]struct{}, len(missingInputs))
			for _, m := range missingInputs {
				if _, dup := seenMissing[m]; dup {
					continue
				}
				seenMissing[m] = struct{}{}
				uniqueMissing = append(uniqueMissing, m)
			}
			slices.Sort(uniqueMissing)
			msg := fmt.Sprintf("Goal feasibility evaluation is incomplete as of %s due to missing inputs: %s.", res.AsOf, strings.Join(uniqueMissing, ", "))
			key := "missing_goal_inputs\x00" + msg
			if _, dup := seenDiag[key]; !dup {
				seenDiag[key] = struct{}{}
				sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
					Code:    "missing_goal_inputs",
					Message: msg,
				})
			}
		}
	}

	var (
		items           []opportunityWork
		hasMaxShortfall bool
		maxShortfall    USD
	)

	// 1. Goal funding shortfalls (goal_feasibility:shortfall:<goalId>).
	for _, g := range goals {
		shortfall, ok := g.ExpectedShortfall.Value()
		if !ok || shortfall.Cents() <= 0 {
			continue
		}
		if !hasMaxShortfall || shortfall.Cents() > maxShortfall.Cents() {
			hasMaxShortfall = true
			maxShortfall = shortfall
		}
		caveats := slices.Clone(modeCaveats)
		if caveats == nil {
			caveats = []string{}
		}
		if g.Status == GoalFeasibilityStatusAtRisk {
			caveats = append(caveats, "goal_at_risk_flexible")
		}
		if g.ResolutionOptions.CanCloseWithSpareCapacity {
			caveats = append(caveats, "can_close_with_spare_capacity")
		}
		if g.ResolutionOptions.MeetsMinAcceptableAmount {
			caveats = append(caveats, "meets_min_acceptable_amount")
		}
		if res.BaselineSummary.AssumptionsStale {
			caveats = append(caveats, "assumptions_stale")
		}

		projStr := "unknown"
		if p, pOK := g.ProjectedFunded.Value(); pOK {
			projStr = formatBriefUSD(p)
		}
		targetStr := "unknown"
		if tgt, tOK := g.NominalTarget.Value(); tOK {
			targetStr = formatBriefUSD(tgt)
		}
		incNote := ""
		if inc, iOK := g.RequiredIncrementalMonthly.Value(); iOK && inc.Cents() > 0 {
			incNote = fmt.Sprintf(" (needs +%s/mo incremental funding)", formatBriefUSD(inc))
		}
		summary := fmt.Sprintf("%s (%s %s) projects %s vs. %s target — %s expected shortfall%s.",
			g.Name, g.Priority, g.Category, projStr, targetStr, formatBriefUSD(shortfall), incNote)

		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           fmt.Sprintf("goal_feasibility:shortfall:%s", g.GoalID),
				Section:      "goal_feasibility",
				Kind:         "goal_funding_shortfall",
				PriorityTier: "goal_planning",
				PriorityRank: 7,
				Title:        fmt.Sprintf("Goal funding shortfall: %s", g.Name),
				Summary:      summary,
				Metric: OpportunityMetric{
					Kind:  "goal_expected_shortfall",
					Value: KnownBalance(shortfall),
				},
				Caveats:  caveats,
				DetailOp: "evaluate-goal-feasibility",
			},
		})
	}

	// 2. Competing-goal conflicts (goal_feasibility:conflict:<kind>:<key>).
	for _, c := range conflicts {
		caveats := slices.Clone(modeCaveats)
		if caveats == nil {
			caveats = []string{}
		}
		caveats = append(caveats, string(c.Kind))
		if c.Severity == GoalConflictSeverityError {
			caveats = append(caveats, "severity_error")
		}

		title := fmt.Sprintf("Goal conflict: %s", c.ResourceKey)
		metric := OpportunityMetric{
			Kind:  "goal_funding_conflict",
			Value: Balance{},
		}
		switch c.Kind {
		case GoalConflictOverallocatedFundingSource:
			title = fmt.Sprintf("Overallocated goal funding source: %s", c.ResourceKey)
		case GoalConflictSavingsCapacityDeficit:
			title = "Monthly goal savings capacity deficit"
			if c.MonthlyCapacityShortfall != nil {
				metric = OpportunityMetric{
					Kind:  "goal_monthly_capacity_shortfall",
					Value: *c.MonthlyCapacityShortfall,
				}
			}
		case GoalConflictDependencyShortfall:
			title = fmt.Sprintf("Goal dependency shortfall: %s", c.ResourceKey)
		}

		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           fmt.Sprintf("goal_feasibility:conflict:%s:%s", c.Kind, c.ResourceKey),
				Section:      "goal_feasibility",
				Kind:         "goal_conflict",
				PriorityTier: "goal_planning",
				PriorityRank: 7,
				Title:        title,
				Summary:      c.Message,
				Metric:       metric,
				Caveats:      caveats,
				DetailOp:     "evaluate-goal-feasibility",
			},
		})
	}

	// 3. Stale baseline plan assumptions (goal_feasibility:stale_assumptions:<planId>).
	if res.BaselineSummary.AssumptionsStale {
		msg := staleMsg
		if msg == "" {
			msg = fmt.Sprintf("Baseline financial plan %q forward assumptions are stale as of %s and should be reviewed.", res.PlanID, res.AsOf)
		}
		caveats := slices.Clone(modeCaveats)
		if caveats == nil {
			caveats = []string{}
		}
		caveats = append(caveats, "stale_baseline_assumptions")
		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           fmt.Sprintf("goal_feasibility:stale_assumptions:%s", res.PlanID),
				Section:      "goal_feasibility",
				Kind:         "goal_stale_assumptions",
				PriorityTier: "goal_planning",
				PriorityRank: 7,
				Title:        fmt.Sprintf("Stale baseline plan assumptions: %s", res.PlanID),
				Summary:      msg,
				Metric: OpportunityMetric{
					Kind:  "goal_stale_assumptions",
					Value: Balance{},
				},
				Caveats:  caveats,
				DetailOp: "evaluate-goal-feasibility",
			},
		})
	}

	switch {
	case hasMaxShortfall:
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "goal_expected_shortfall",
			Value: KnownBalance(maxShortfall),
		}
	case func() bool {
		v, ok := monthlyCapShortfall.Value()
		return ok && v.Cents() > 0
	}():
		v, _ := monthlyCapShortfall.Value()
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "goal_monthly_capacity_shortfall",
			Value: KnownBalance(v),
		}
	case sec.Status == "ready":
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "goal_expected_shortfall",
			Value: KnownBalance(USDFromCents(0)),
		}
	case sec.Status == "incomplete":
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "goal_expected_shortfall",
			Value: Balance{},
		}
	}

	sec.OpportunityCount = len(items)
	return sec, items
}

const taxYearBriefMaxK1Items = 8

func hasTaxYearBriefDataTx(ctx context.Context, tx household.Reader, taxYear int, asOf string) (bool, error) {
	if _, _, err := readActiveTaxYearPosition(tx, taxYear); err == nil {
		return true, nil
	} else if !errors.Is(err, ErrNotFound) {
		return false, err
	}
	otherAssets, err := loadOtherAssetsAsOf(ctx, tx, asOf)
	if err != nil {
		return false, err
	}
	for _, oa := range otherAssets {
		if oa.Kind == OtherAssetPrivateBusiness {
			return true, nil
		}
	}
	k1s, err := listActivePrivateBusinessK1sTx(tx, ListPrivateBusinessK1sRequest{TaxYear: taxYear})
	if err != nil {
		return false, err
	}
	return len(k1s) > 0, nil
}

func briefTaxYearPosition(
	ctx context.Context,
	tx household.Reader,
	taxYear int,
	asOf string,
) (OpportunitySectionSummary, []opportunityWork, error) {
	hasData, err := hasTaxYearBriefDataTx(ctx, tx, taxYear, asOf)
	if err != nil {
		return OpportunitySectionSummary{}, nil, err
	}
	if !hasData {
		return OpportunitySectionSummary{
			Section:          "tax_year_position",
			Status:           "not_applicable",
			OpportunityCount: 0,
			DetailOp:         "project-tax-year-position",
			Diagnostics: []OpportunityDiagnostic{{
				Code:    "no_tax_year_position",
				Message: fmt.Sprintf("No active %d tax-year position or private-business asset exists as of %s.", taxYear, asOf),
			}},
		}, nil, nil
	}

	proj, err := projectTaxYearPositionTx(ctx, tx, taxYear, asOf)
	if err != nil {
		return OpportunitySectionSummary{}, nil, err
	}
	sec, items := formatTaxYearPositionBriefResult(proj)
	return sec, items, nil
}

func nextTaxYearEstimatedDueDate(quarters []TaxYearQuarterEstimatedPayments, asOf string) string {
	for _, q := range quarters {
		if q.DueDate >= asOf {
			return q.DueDate
		}
	}
	if len(quarters) > 0 {
		return quarters[len(quarters)-1].DueDate
	}
	return ""
}

func absInt64Saturating(v int64) int64 {
	if v < 0 {
		if v == -1<<63 {
			return 1<<63 - 1
		}
		return -v
	}
	return v
}

func formatTaxYearPositionBriefResult(proj TaxYearPositionProjection) (OpportunitySectionSummary, []opportunityWork) {
	sec := OpportunitySectionSummary{
		Section:     "tax_year_position",
		DetailOp:    "project-tax-year-position",
		Diagnostics: []OpportunityDiagnostic{},
	}
	if proj.Completeness == TaxYearCompletenessComplete {
		sec.Status = "ready"
	} else {
		sec.Status = "incomplete"
	}

	seenDiag := make(map[string]struct{}, len(proj.Diagnostics))
	for _, d := range proj.Diagnostics {
		key := d.Code + "\x00" + d.Message
		if _, dup := seenDiag[key]; dup {
			continue
		}
		seenDiag[key] = struct{}{}
		sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
			Code:    d.Code,
			Message: d.Message,
		})
	}

	var (
		items             []opportunityWork
		headlineShortfall *OpportunityMetric
		headlineK1Delta   *OpportunityMetric
		maxAbsDeltaCents  int64
	)

	// 1. Federal IRC §6654 safe-harbor shortfall (Rank 2 statutory_deadline).
	if proj.SafeHarbor.SafeHarborShortfall != nil && proj.SafeHarbor.SafeHarborShortfall.Cents() > 0 {
		shortfall := *proj.SafeHarbor.SafeHarborShortfall
		var target USD
		switch {
		case proj.SafeHarbor.RequiredAnnualPayment != nil:
			target = *proj.SafeHarbor.RequiredAnnualPayment
		case proj.SafeHarbor.PriorYearTarget != nil:
			target = *proj.SafeHarbor.PriorYearTarget
		}
		caveats := []string{"federal_irc_6654_only"}
		switch proj.SafeHarbor.Status {
		case TaxYearSafeHarborStatusPriorYearOnly:
			caveats = append(caveats, "prior_year_target_only")
		case TaxYearSafeHarborStatusCurrentYearOnly:
			caveats = append(caveats, "current_year_target_only")
		}
		dueDate := nextTaxYearEstimatedDueDate(proj.Payments.FederalEstimatedByQuarter, proj.AsOf)
		metric := OpportunityMetric{
			Kind:  "tax_year_safe_harbor_shortfall",
			Value: KnownBalance(shortfall),
		}
		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           fmt.Sprintf("tax_year_position:safe_harbor_shortfall:%04d", proj.TaxYear),
				Section:      "tax_year_position",
				Kind:         "tax_year_safe_harbor_shortfall",
				PriorityTier: "statutory_deadline",
				PriorityRank: 2,
				Title:        fmt.Sprintf("%d federal IRC §6654 safe-harbor shortfall", proj.TaxYear),
				Summary:      fmt.Sprintf("Federal tax payments (%s through %s) are %s below the %s safe-harbor target (%s).", formatBriefUSD(proj.Payments.TotalFederalPayments), proj.AsOf, formatBriefUSD(shortfall), formatBriefUSD(target), proj.SafeHarbor.BindingMethod),
				Metric:       metric,
				Date:         dueDate,
				Caveats:      caveats,
				DetailOp:     "project-tax-year-position",
			},
		})
		headlineShortfall = &metric
	}

	// 2. K-1 capital-account continuity mismatches (bounded, materiality-aware signed USD delta).
	var continuityMismatches []TaxYearPrivateBusinessEntry
	var pendingK1s []TaxYearPrivateBusinessEntry
	for _, entry := range proj.PrivateBusinesses.Assets {
		if entry.CapitalContinuityDelta != nil && entry.CapitalContinuityDelta.Cents() != 0 {
			continuityMismatches = append(continuityMismatches, entry)
			absDelta := absInt64Saturating(entry.CapitalContinuityDelta.Cents())
			if headlineK1Delta == nil || absDelta > maxAbsDeltaCents {
				maxAbsDeltaCents = absDelta
				m := OpportunityMetric{
					Kind:  "tax_year_k1_continuity_delta",
					Value: KnownBalance(*entry.CapitalContinuityDelta),
				}
				headlineK1Delta = &m
			}
		}
		if entry.Status == TaxYearK1StatusMissing || entry.Status == PrivateBusinessK1StatusEstimated {
			pendingK1s = append(pendingK1s, entry)
		}
	}

	emitContinuityLimit := len(continuityMismatches)
	continuityOverflow := 0
	if emitContinuityLimit > taxYearBriefMaxK1Items {
		emitContinuityLimit = taxYearBriefMaxK1Items - 1
		continuityOverflow = len(continuityMismatches) - emitContinuityLimit
	}
	for _, entry := range continuityMismatches[:emitContinuityLimit] {
		delta := *entry.CapitalContinuityDelta
		priorEnding := USD{}
		if entry.PriorYearEndingCapital != nil {
			priorEnding = *entry.PriorYearEndingCapital
		}
		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           fmt.Sprintf("tax_year_position:k1_continuity:%04d:%s", proj.TaxYear, entry.AssetID),
				Section:      "tax_year_position",
				Kind:         "tax_year_k1_continuity_mismatch",
				PriorityTier: "tax_optimization",
				PriorityRank: 4,
				Title:        fmt.Sprintf("%d K-1 capital-account continuity mismatch: %s", proj.TaxYear, entry.AssetName),
				Summary:      fmt.Sprintf("Schedule K-1 %s (%s) beginning capital differs from %d ending capital (%s) by %s.", entry.K1ID, entry.AssetRef, proj.TaxYear-1, formatBriefUSD(priorEnding), formatSignedBriefUSD(delta)),
				Metric: OpportunityMetric{
					Kind:  "tax_year_k1_continuity_delta",
					Value: KnownBalance(delta),
				},
				Caveats:  []string{"capital_account_rollforward_discrepancy"},
				DetailOp: "project-tax-year-position",
			},
		})
	}
	if continuityOverflow > 0 {
		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           fmt.Sprintf("tax_year_position:k1_continuity_more:%04d", proj.TaxYear),
				Section:      "tax_year_position",
				Kind:         "tax_year_k1_continuity_mismatch",
				PriorityTier: "tax_optimization",
				PriorityRank: 4,
				Title:        fmt.Sprintf("%d additional K-1 capital-account continuity mismatches (%d)", continuityOverflow, proj.TaxYear),
				Summary:      fmt.Sprintf("%d additional private-business Schedule K-1 records have beginning-to-prior-ending capital-account discrepancies in %d.", continuityOverflow, proj.TaxYear),
				Metric: OpportunityMetric{
					Kind:  "tax_year_k1_continuity_delta",
					Value: Balance{},
				},
				Caveats:  []string{"capital_account_rollforward_discrepancy", "bounded_summary"},
				DetailOp: "project-tax-year-position",
			},
		})
	}

	// 3. Missing or estimated K-1s (bounded, unknown metric — never fabricating $0.00).
	emitPendingLimit := len(pendingK1s)
	pendingOverflow := 0
	if emitPendingLimit > taxYearBriefMaxK1Items {
		emitPendingLimit = taxYearBriefMaxK1Items - 1
		pendingOverflow = len(pendingK1s) - emitPendingLimit
	}
	for _, entry := range pendingK1s[:emitPendingLimit] {
		var title, summary, caveat string
		if entry.Status == TaxYearK1StatusMissing {
			title = fmt.Sprintf("Missing %d Schedule K-1: %s", proj.TaxYear, entry.AssetName)
			summary = fmt.Sprintf("No active %d Schedule K-1 is recorded for private business %s (%s).", proj.TaxYear, entry.AssetName, entry.AssetRef)
			caveat = TaxYearDiagK1Missing
		} else {
			title = fmt.Sprintf("Estimated %d Schedule K-1 pending final: %s", proj.TaxYear, entry.AssetName)
			summary = fmt.Sprintf("Schedule K-1 %s for %s (%s) is still marked estimated; record the final or amended K-1 when received.", entry.K1ID, entry.AssetName, entry.AssetRef)
			caveat = TaxYearDiagK1Estimated
		}
		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           fmt.Sprintf("tax_year_position:k1_pending:%04d:%s", proj.TaxYear, entry.AssetID),
				Section:      "tax_year_position",
				Kind:         "tax_year_k1_pending",
				PriorityTier: "tax_optimization",
				PriorityRank: 4,
				Title:        title,
				Summary:      summary,
				Metric: OpportunityMetric{
					Kind:  "tax_year_k1_pending",
					Value: Balance{},
				},
				Caveats:  []string{caveat},
				DetailOp: "project-tax-year-position",
			},
		})
	}
	if pendingOverflow > 0 {
		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           fmt.Sprintf("tax_year_position:k1_pending_more:%04d", proj.TaxYear),
				Section:      "tax_year_position",
				Kind:         "tax_year_k1_pending",
				PriorityTier: "tax_optimization",
				PriorityRank: 4,
				Title:        fmt.Sprintf("%d additional pending %d Schedule K-1s", pendingOverflow, proj.TaxYear),
				Summary:      fmt.Sprintf("%d additional private-business Schedule K-1 records are missing or still estimated for %d.", pendingOverflow, proj.TaxYear),
				Metric: OpportunityMetric{
					Kind:  "tax_year_k1_pending",
					Value: Balance{},
				},
				Caveats:  []string{"bounded_summary"},
				DetailOp: "project-tax-year-position",
			},
		})
	}

	// 4. Missing carryforwards or safe-harbor anchors (single bounded item per tax year).
	var anchorCodes []string
	var anchorLabels []string
	anchorSeen := make(map[string]struct{})
	for _, d := range proj.Diagnostics {
		var label string
		switch d.Code {
		case TaxYearDiagPositionNotFound:
			label = "tax-year position record"
		case TaxYearDiagMissingFilingStatus:
			label = "filing status"
		case TaxYearDiagMissingPriorYearSafeHarbor:
			label = "prior-year IRC §6654 safe-harbor anchor"
		case TaxYearDiagMissingEstimatedCurrentYearTax:
			label = "estimated current-year federal tax"
		case TaxYearDiagMissingCapitalLossCarryforward:
			label = "prior-year capital-loss carryforwards"
		default:
			continue
		}
		if _, dup := anchorSeen[d.Code]; dup {
			continue
		}
		anchorSeen[d.Code] = struct{}{}
		anchorCodes = append(anchorCodes, d.Code)
		anchorLabels = append(anchorLabels, label)
	}
	if len(anchorCodes) > 0 {
		slices.Sort(anchorCodes)
		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           fmt.Sprintf("tax_year_position:missing_anchors:%04d", proj.TaxYear),
				Section:      "tax_year_position",
				Kind:         "tax_year_missing_anchors",
				PriorityTier: "tax_optimization",
				PriorityRank: 4,
				Title:        fmt.Sprintf("Incomplete %d tax-year anchors or carryforwards", proj.TaxYear),
				Summary:      fmt.Sprintf("Tax year %d projection is missing %s; record known values (or explicit $0.00 where applicable) to complete safe-harbor and IRC §1222 netting.", proj.TaxYear, strings.Join(anchorLabels, ", ")),
				Metric: OpportunityMetric{
					Kind:  "tax_year_missing_anchors",
					Value: Balance{},
				},
				Caveats:  anchorCodes,
				DetailOp: "project-tax-year-position",
			},
		})
	}

	// Headline metric precedence (never summing heterogeneous metrics):
	// safe-harbor shortfall > K-1 continuity delta > known $0.00 shortfall > unknown.
	switch {
	case headlineShortfall != nil:
		sec.HeadlineMetric = headlineShortfall
	case headlineK1Delta != nil:
		sec.HeadlineMetric = headlineK1Delta
	case proj.SafeHarbor.SafeHarborShortfall != nil:
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "tax_year_safe_harbor_shortfall",
			Value: KnownBalance(USDFromCents(0)),
		}
	default:
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "tax_year_safe_harbor_shortfall",
			Value: Balance{},
		}
	}

	sec.OpportunityCount = len(items)
	return sec, items
}
