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
