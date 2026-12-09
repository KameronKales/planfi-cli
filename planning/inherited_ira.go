package planning

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const (
	// InheritedIRAAccountTraditional models a fully pretax inherited Traditional IRA.
	InheritedIRAAccountTraditional = "traditional"
	// InheritedIRAAccountRoth models a qualified inherited Roth IRA (tax-free distributions,
	// always treated as pre-RBD death under IRC §408A(c)(4)).
	InheritedIRAAccountRoth = "roth"

	// Beneficiary classifications under IRC §401(a)(9)(E) & Treas. Reg. §1.401(a)(9)-4.
	InheritedBeneficiaryNonEDB                = "non_edb"
	InheritedBeneficiarySurvivingSpouse       = "surviving_spouse"
	InheritedBeneficiaryDisabled              = "disabled"
	InheritedBeneficiaryChronicallyIll        = "chronically_ill"
	InheritedBeneficiaryNotMoreThan10YYounger = "not_more_than_10_years_younger"
	InheritedBeneficiaryMinorChild            = "minor_child"
	InheritedBeneficiaryTrust                 = "trust"
	InheritedBeneficiaryEstate                = "estate"

	// Schedule strategies compared by CompareInheritedIRA.
	InheritedScheduleMinimumOnly   = "minimum_only"
	InheritedScheduleLevel10Year   = "level_10_year"
	InheritedScheduleLumpSumYear10 = "lump_sum_year_10"
)

// InheritedIRARequest compares minimum_only, level_10_year, and lump_sum_year_10
// distribution schedules for an inherited Traditional or Roth IRA under final
// Treas. Reg. §1.401(a)(9)-5 (TD 10001) and IRS Pub. 590-B Table I.
type InheritedIRARequest struct {
	AccountID            string   `json:"accountId,omitempty"`
	AccountType          string   `json:"accountType,omitempty"`
	PriorDecemberBalance *USD     `json:"priorDecemberBalance,omitempty"`
	AnnualReturnBps      int      `json:"annualReturnBps,omitempty"`
	OwnerBirthDate       string   `json:"ownerBirthDate"`
	OwnerDeathDate       string   `json:"ownerDeathDate"`
	BeneficiaryBirthDate string   `json:"beneficiaryBirthDate,omitempty"`
	BeneficiaryClass     string   `json:"beneficiaryClass"`
	FirstCalendarYear    int      `json:"firstCalendarYear,omitempty"`
	Years                int      `json:"years,omitempty"`
	SpecialCircumstances []string `json:"specialCircumstances,omitempty"`
}

// UnmarshalJSON strictly decodes InheritedIRARequest, rejecting unknown keys,
// duplicate keys, nulls, and explicitly blank optional string identifiers.
func (q *InheritedIRARequest) UnmarshalJSON(raw []byte) error {
	var w struct {
		AccountID            *string  `json:"accountId,omitempty"`
		AccountType          *string  `json:"accountType,omitempty"`
		PriorDecemberBalance *USD     `json:"priorDecemberBalance,omitempty"`
		AnnualReturnBps      int      `json:"annualReturnBps,omitempty"`
		OwnerBirthDate       string   `json:"ownerBirthDate"`
		OwnerDeathDate       string   `json:"ownerDeathDate"`
		BeneficiaryBirthDate *string  `json:"beneficiaryBirthDate,omitempty"`
		BeneficiaryClass     string   `json:"beneficiaryClass"`
		FirstCalendarYear    int      `json:"firstCalendarYear,omitempty"`
		Years                int      `json:"years,omitempty"`
		SpecialCircumstances []string `json:"specialCircumstances,omitempty"`
	}
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	if w.AccountID != nil && !inventoryLabel(*w.AccountID) {
		return contractjson.At("accountId", errors.New("supply a nonempty accountId without surrounding whitespace or control characters"))
	}
	if w.AccountType != nil && strings.TrimSpace(*w.AccountType) == "" {
		return contractjson.At("accountType", errors.New("accountType must be traditional or roth"))
	}
	if w.BeneficiaryBirthDate != nil && *w.BeneficiaryBirthDate == "" {
		return contractjson.At("beneficiaryBirthDate", errors.New("expected Gregorian date YYYY-MM-DD"))
	}
	out := InheritedIRARequest{
		PriorDecemberBalance: w.PriorDecemberBalance,
		AnnualReturnBps:      w.AnnualReturnBps,
		OwnerBirthDate:       w.OwnerBirthDate,
		OwnerDeathDate:       w.OwnerDeathDate,
		BeneficiaryClass:     w.BeneficiaryClass,
		FirstCalendarYear:    w.FirstCalendarYear,
		Years:                w.Years,
		SpecialCircumstances: w.SpecialCircumstances,
	}
	if w.AccountID != nil {
		out.AccountID = *w.AccountID
	}
	if w.AccountType != nil {
		out.AccountType = *w.AccountType
	}
	if w.BeneficiaryBirthDate != nil {
		out.BeneficiaryBirthDate = *w.BeneficiaryBirthDate
	}
	*q = out
	return nil
}

// InheritedIRAResult compares minimum_only, level_10_year, and lump_sum_year_10
// distribution schedules in exact USD cents. Unsupported accounts or elections
// return status "unsupported" with empty schedules, omitted ruleSummary, and
// structured unsupportedElections reasons.
type InheritedIRAResult struct {
	Status               string                          `json:"status"`
	RuleSummary          *InheritedIRARuleSummary        `json:"ruleSummary,omitempty"`
	Schedules            []InheritedIRASchedule          `json:"schedules"`
	UnsupportedElections []InheritedIRAUnsupportedReason `json:"unsupportedElections"`
}

// InheritedIRARuleSummary describes the controlling Treas. Reg. §1.401(a)(9)-5
// statutory parameters derived from the owner's birth/death dates and beneficiary class.
type InheritedIRARuleSummary struct {
	AccountType           string `json:"accountType"`
	BeneficiaryClass      string `json:"beneficiaryClass"`
	IsEDB                 bool   `json:"isEdb"`
	OwnerReachedRBD       bool   `json:"ownerReachedRbd"`
	RequiredBeginningDate string `json:"requiredBeginningDate,omitempty"`
	AnnualRMDsRequired    bool   `json:"annualRmdsRequired"`
	RecalculatesDivisor   bool   `json:"recalculatesDivisor"`
	FirstDistributionYear int    `json:"firstDistributionYear"`
	FirstRMDYear          *int   `json:"firstRmdYear,omitempty"`
	MandatoryEmptyYear    *int   `json:"mandatoryEmptyYear,omitempty"`
	MajorityYear          *int   `json:"majorityYear,omitempty"`
	TenYearDeadlineYear   int    `json:"tenYearDeadlineYear"`
}

// InheritedIRASchedule holds one multi-year withdrawal strategy and its totals.
type InheritedIRASchedule struct {
	Strategy string                `json:"strategy"`
	Rows     []InheritedIRAYearRow `json:"rows"`
	Totals   InheritedIRATotals    `json:"totals"`
}

// InheritedIRAYearRow reports one calendar year's inherited IRA ledger in exact cents.
type InheritedIRAYearRow struct {
	CalendarYear         int      `json:"calendarYear"`
	PostDeathYear        int      `json:"postDeathYear"`
	BeneficiaryAge       int      `json:"beneficiaryAge"`
	Table                string   `json:"table,omitempty"`
	Divisor              *float64 `json:"divisor,omitempty"` // allow-float64: IRS Pub 590-B Table I single life expectancy divisor in tenths (non-monetary)
	IsTerminalYear       bool     `json:"isTerminalYear"`
	PriorDecemberBalance USD      `json:"priorDecemberBalance"`
	PreWithdrawalBalance USD      `json:"preWithdrawalBalance"`
	RequiredRMD          USD      `json:"requiredRmd"`
	Withdrawal           USD      `json:"withdrawal"`
	TaxableDistribution  USD      `json:"taxableDistribution"`
	EndingBalance        USD      `json:"endingBalance"`
}

// InheritedIRATotals summarizes cash flows across the projected horizon and the
// closing balance after the final projected year.
type InheritedIRATotals struct {
	TotalRequiredRMD         USD `json:"totalRequiredRmd"`
	TotalWithdrawn           USD `json:"totalWithdrawn"`
	TotalTaxableDistribution USD `json:"totalTaxableDistribution"`
	FinalEndingBalance       USD `json:"finalEndingBalance"`
}

// InheritedIRAUnsupportedReason identifies one statutory boundary or declared
// special circumstance that prevents a complete inherited IRA projection.
type InheritedIRAUnsupportedReason struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

var inheritedIRASpecialMessages = map[string]string{
	"successor_beneficiary":       "Successor beneficiary schedules depend on the original beneficiary's status and death date under Treas. Reg. §1.401(a)(9)-5(e)(5).",
	"multiple_beneficiaries":      "Multiple-beneficiary separate-account elections require verifying separate accounts by December 31 of the year after death under Treas. Reg. §1.401(a)(9)-8(a).",
	"death_year_rmd_unpaid":       "An unpaid year-of-death RMD for the deceased owner must be satisfied separately in the year of death.",
	"spousal_treat_as_own":        "Treating an inherited IRA as a surviving spouse's own IRA uses living-owner lifetime RMD rules (use compare-rmd-schedule).",
	"roth_five_year_nonqualified": "Inherited Roth IRA earnings distributed before the decedent's 5-taxable-year clock completes are taxable and require basis tracking.",
	"mixed_ira_basis":             "Nondeductible Traditional IRA basis requires Form 8606 pro-rata allocation and cannot be modeled as fully pretax.",
}

// CompareInheritedIRA projects minimum_only, level_10_year, and lump_sum_year_10
// distribution schedules for an inline inherited Traditional or Roth IRA under
// final Treas. Reg. §1.401(a)(9)-5 and IRS Pub. 590-B Table I.
func CompareInheritedIRA(ctx context.Context, req InheritedIRARequest) (InheritedIRAResult, error) {
	var empty InheritedIRAResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if req.AccountID != "" {
		return empty, contractjson.At("accountId", errors.New("saved account references require a household; use (*Household).CompareInheritedIRA"))
	}
	if req.AccountType != InheritedIRAAccountTraditional && req.AccountType != InheritedIRAAccountRoth {
		return empty, contractjson.At("accountType", errors.New("accountType must be traditional or roth"))
	}
	if req.PriorDecemberBalance == nil {
		return empty, contractjson.At("priorDecemberBalance", errors.New("supply a nonnegative prior December 31 balance"))
	}
	if req.PriorDecemberBalance.cents < 0 {
		return empty, contractjson.At("priorDecemberBalance", errors.New("prior December 31 balance cannot be negative"))
	}
	return evaluateInheritedIRA(ctx, req, req.AccountType, req.PriorDecemberBalance.cents, "/priorDecemberBalance")
}

// CompareInheritedIRA projects minimum_only, level_10_year, and lump_sum_year_10
// distribution schedules for an inline inherited IRA or a saved household
// traditional-ira / roth-ira account (resolved at its exact prior December 31
// statement valuation in a single read-only transaction).
func (h *Household) CompareInheritedIRA(ctx context.Context, req InheritedIRARequest) (InheritedIRAResult, error) {
	var empty InheritedIRAResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if req.AccountID == "" {
		return CompareInheritedIRA(ctx, req)
	}
	if !inventoryLabel(req.AccountID) {
		return empty, contractjson.At("accountId", errors.New("supply a nonempty accountId without surrounding whitespace or control characters"))
	}
	if req.PriorDecemberBalance != nil {
		return empty, contractjson.At("priorDecemberBalance", errors.New("priorDecemberBalance cannot be combined with accountId"))
	}
	if req.AccountType != "" && req.AccountType != InheritedIRAAccountTraditional && req.AccountType != InheritedIRAAccountRoth {
		return empty, contractjson.At("accountType", errors.New("accountType must be traditional or roth"))
	}
	ownerDeath, ok := parseGregorianDate(req.OwnerDeathDate)
	if !ok {
		return empty, contractjson.At("ownerDeathDate", errors.New("expected Gregorian date YYYY-MM-DD"))
	}
	firstYear := req.FirstCalendarYear
	if firstYear == 0 {
		firstYear = ownerDeath.Year() + 1
	} else if firstYear < ownerDeath.Year()+1 || firstYear > ownerDeath.Year()+10 {
		return empty, contractjson.At("firstCalendarYear", errors.New("firstCalendarYear must fall within years 1 through 10 after ownerDeathDate"))
	}
	priorDec31 := fmt.Sprintf("%04d-12-31", firstYear-1)

	return transaction(ctx, h.db.View, func(tx household.Reader) (InheritedIRAResult, error) {
		current, err := readInvestmentAccount(tx, req.AccountID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return empty, rmdNotFoundAt("/accountId", fmt.Errorf("investment account %q: %w", req.AccountID, household.ErrNotFound))
			}
			return empty, err
		}
		if current.Account.Archived {
			return empty, contractjson.At("accountId", fmt.Errorf("investment account %q is archived", req.AccountID))
		}
		acctType, ok := inventoryKindToInheritedIRAType(current.Account.Kind)
		if !ok {
			return empty, contractjson.At("accountId", fmt.Errorf("investment account %q has kind %q; supply traditional-ira or roth-ira", req.AccountID, current.Account.Kind))
		}
		if req.AccountType != "" && req.AccountType != acctType {
			return empty, contractjson.At("accountType", fmt.Errorf("accountType %q conflicts with saved investment account kind %q", req.AccountType, current.Account.Kind))
		}
		history, err := readValuations(tx, req.AccountID)
		if err != nil {
			return empty, err
		}
		snap, found := valuationAsOf(history, priorDec31)
		if !found || snap.Account.AsOf != priorDec31 {
			return empty, contractjson.At("accountId", fmt.Errorf("investment account %q has no statement valuation as of %s", req.AccountID, priorDec31))
		}
		bal, known := snap.Account.Balance.Value()
		if !known {
			return empty, contractjson.At("accountId", fmt.Errorf("investment account %q has an unknown balance as of %s", req.AccountID, priorDec31))
		}
		if bal.Cents() < 0 {
			return empty, contractjson.At("accountId", fmt.Errorf("investment account %q has a negative balance as of %s", req.AccountID, priorDec31))
		}
		return evaluateInheritedIRA(ctx, req, acctType, bal.Cents(), "/accountId")
	})
}

func inventoryKindToInheritedIRAType(kind string) (string, bool) {
	switch kind {
	case "traditional-ira":
		return InheritedIRAAccountTraditional, true
	case "roth-ira":
		return InheritedIRAAccountRoth, true
	default:
		return "", false
	}
}

func evaluateInheritedIRA(ctx context.Context, req InheritedIRARequest, accountType string, priorBalanceCents int64, balancePointer string) (InheritedIRAResult, error) {
	var empty InheritedIRAResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if req.AnnualReturnBps < -10000 || req.AnnualReturnBps > 10000 {
		return empty, contractjson.At("annualReturnBps", errors.New("annualReturnBps must be between -10000 and 10000"))
	}
	ownerBirth, ok := parseGregorianDate(req.OwnerBirthDate)
	if !ok {
		return empty, contractjson.At("ownerBirthDate", errors.New("expected Gregorian date YYYY-MM-DD"))
	}
	ownerDeath, ok := parseGregorianDate(req.OwnerDeathDate)
	if !ok {
		return empty, contractjson.At("ownerDeathDate", errors.New("expected Gregorian date YYYY-MM-DD"))
	}
	if ownerDeath.Before(ownerBirth) {
		return empty, contractjson.At("ownerDeathDate", errors.New("ownerDeathDate cannot precede ownerBirthDate"))
	}

	isEntityClass := false
	isEDB := false
	switch req.BeneficiaryClass {
	case InheritedBeneficiaryNonEDB:
	case InheritedBeneficiarySurvivingSpouse, InheritedBeneficiaryDisabled,
		InheritedBeneficiaryChronicallyIll, InheritedBeneficiaryNotMoreThan10YYounger,
		InheritedBeneficiaryMinorChild:
		isEDB = true
	case InheritedBeneficiaryTrust, InheritedBeneficiaryEstate:
		isEntityClass = true
	default:
		return empty, contractjson.At("beneficiaryClass", errors.New("beneficiaryClass must be non_edb, surviving_spouse, disabled, chronically_ill, not_more_than_10_years_younger, minor_child, trust, or estate"))
	}

	var benBirth time.Time
	if req.BeneficiaryBirthDate != "" {
		benBirth, ok = parseGregorianDate(req.BeneficiaryBirthDate)
		if !ok {
			return empty, contractjson.At("beneficiaryBirthDate", errors.New("expected Gregorian date YYYY-MM-DD"))
		}
	} else if !isEntityClass {
		return empty, contractjson.At("beneficiaryBirthDate", errors.New("expected Gregorian date YYYY-MM-DD"))
	}

	deathYear := ownerDeath.Year()
	firstDistYear := deathYear + 1
	tenYearDeadline := deathYear + 10
	firstYear := req.FirstCalendarYear
	if firstYear == 0 {
		firstYear = firstDistYear
	} else if firstYear < firstDistYear || firstYear > tenYearDeadline {
		return empty, contractjson.At("firstCalendarYear", errors.New("firstCalendarYear must fall within years 1 through 10 after ownerDeathDate"))
	}
	if req.Years < 0 || req.Years > 50 {
		return empty, contractjson.At("years", errors.New("years must be an integer from 1 to 50"))
	}

	unsupported := []InheritedIRAUnsupportedReason{}
	if deathYear < 2020 {
		unsupported = append(unsupported, InheritedIRAUnsupportedReason{
			Code:    "pre_2020_death",
			Pointer: "/ownerDeathDate",
			Message: "Inherited IRAs from owners who died before 2020 are governed by pre-SECURE Act rules outside Treas. Reg. §1.401(a)(9)-5.",
		})
	}
	if req.BeneficiaryClass == InheritedBeneficiaryTrust {
		unsupported = append(unsupported, InheritedIRAUnsupportedReason{
			Code:    "trust_beneficiary",
			Pointer: "/beneficiaryClass",
			Message: "Trust see-through look-through rules (conduit vs. accumulation trusts under Treas. Reg. §1.401(a)(9)-4(f)) are outside this operation.",
		})
	}
	if req.BeneficiaryClass == InheritedBeneficiaryEstate {
		unsupported = append(unsupported, InheritedIRAUnsupportedReason{
			Code:    "estate_beneficiary",
			Pointer: "/beneficiaryClass",
			Message: "Estate (non-designated) beneficiaries follow the 5-year or ghost-life rule rather than individual beneficiary rules.",
		})
	}
	for i, code := range req.SpecialCircumstances {
		msg, exists := inheritedIRASpecialMessages[code]
		if !exists {
			return empty, rmdField("specialCircumstances", i, "", "unknown special circumstance")
		}
		unsupported = append(unsupported, InheritedIRAUnsupportedReason{
			Code:    code,
			Pointer: fmt.Sprintf("/specialCircumstances/%d", i),
			Message: msg,
		})
	}
	if len(unsupported) > 0 {
		return InheritedIRAResult{
			Status:               "unsupported",
			Schedules:            []InheritedIRASchedule{},
			UnsupportedElections: unsupported,
		}, nil
	}

	// Individual beneficiary statutory eligibility and table bounds.
	benAgeY1 := firstDistYear - benBirth.Year()
	if benAgeY1 < 0 || benAgeY1 > 120 {
		return empty, contractjson.At("beneficiaryBirthDate", errors.New("beneficiary attained age in the first distribution year must be between 0 and 120"))
	}
	if req.BeneficiaryClass == InheritedBeneficiaryNotMoreThan10YYounger {
		cutoff := addCalendarYears(ownerBirth, 10)
		if benBirth.After(cutoff) {
			return empty, contractjson.At("beneficiaryBirthDate", errors.New("not_more_than_10_years_younger beneficiary cannot be more than 10 years younger than the deceased owner"))
		}
	}
	var majorityYearPtr *int
	var mandatoryEmptyYearPtr *int
	switch req.BeneficiaryClass {
	case InheritedBeneficiaryNonEDB:
		d := tenYearDeadline
		mandatoryEmptyYearPtr = &d
	case InheritedBeneficiaryMinorChild:
		age21 := addCalendarYears(benBirth, 21)
		if !ownerDeath.Before(age21) {
			return empty, contractjson.At("beneficiaryBirthDate", errors.New("minor_child beneficiary must be under age 21 on ownerDeathDate"))
		}
		maj := benBirth.Year() + 21
		majorityYearPtr = &maj
		d := maj + 10
		mandatoryEmptyYearPtr = &d
	}

	years := req.Years
	if years == 0 {
		if mandatoryEmptyYearPtr != nil && req.BeneficiaryClass == InheritedBeneficiaryMinorChild {
			years = min(50, *mandatoryEmptyYearPtr-firstYear+1)
		} else {
			years = tenYearDeadline - firstYear + 1
		}
	}
	firstBenAge := firstYear - benBirth.Year()
	lastBenAge := firstBenAge + years - 1
	if firstBenAge < 0 || firstBenAge > 120 {
		return empty, contractjson.At("beneficiaryBirthDate", errors.New("beneficiary attained age must be between 0 and 120 throughout the projection horizon"))
	}
	if lastBenAge > 120 {
		return empty, contractjson.At("years", errors.New("beneficiary attained age must remain at most 120 throughout the projection horizon"))
	}

	ownerStartYear := inheritedOwnerRMDStartYear(ownerBirth)
	var (
		ownerReachedRBD bool
		rbdStr          string
	)
	if accountType == InheritedIRAAccountTraditional {
		rbd := time.Date(ownerStartYear+1, time.April, 1, 0, 0, 0, 0, time.UTC)
		rbdStr = rbd.Format(time.DateOnly)
		ownerReachedRBD = !ownerDeath.Before(rbd)
	}

	_, benY1Tenths, ok := specialist.RMDSingleLifeDivisorTenths(benAgeY1)
	if !ok {
		return empty, contractjson.At("beneficiaryBirthDate", errors.New("beneficiary attained age is outside IRS Table I bounds"))
	}
	var ownerGhostY1Tenths int64
	if ownerReachedRBD {
		ownerDeathAge := deathYear - ownerBirth.Year()
		_, ownerDeathTenths, ok := specialist.RMDSingleLifeDivisorTenths(ownerDeathAge)
		if !ok {
			return empty, contractjson.At("ownerBirthDate", errors.New("deceased owner attained age at death must be between 0 and 120"))
		}
		ownerGhostY1Tenths = ownerDeathTenths - 10
	}

	baseNonRecalcY1Tenths := benY1Tenths
	if ownerReachedRBD && ownerGhostY1Tenths > baseNonRecalcY1Tenths {
		baseNonRecalcY1Tenths = ownerGhostY1Tenths
	}

	recalculates := req.BeneficiaryClass == InheritedBeneficiarySurvivingSpouse
	annualRMDsRequired := isEDB || ownerReachedRBD
	var firstRMDYearPtr *int
	if annualRMDsRequired {
		startY := firstDistYear
		if recalculates && !ownerReachedRBD && ownerStartYear > startY {
			startY = ownerStartYear
		}
		firstRMDYearPtr = &startY
	}

	rule := inheritedIRAEvalRule{
		accountType:           accountType,
		beneficiaryClass:      req.BeneficiaryClass,
		deathYear:             deathYear,
		firstYear:             firstYear,
		years:                 years,
		benBirthYear:          benBirth.Year(),
		annualReturnBps:       req.AnnualReturnBps,
		ownerReachedRBD:       ownerReachedRBD,
		annualRMDsRequired:    annualRMDsRequired,
		recalculatesDivisor:   recalculates,
		firstRMDYear:          firstRMDYearPtr,
		mandatoryEmptyYear:    mandatoryEmptyYearPtr,
		tenYearDeadline:       tenYearDeadline,
		baseNonRecalcY1Tenths: baseNonRecalcY1Tenths,
		ownerGhostY1Tenths:    ownerGhostY1Tenths,
		balancePointer:        balancePointer,
	}

	strategies := []string{
		InheritedScheduleMinimumOnly,
		InheritedScheduleLevel10Year,
		InheritedScheduleLumpSumYear10,
	}
	schedules := make([]InheritedIRASchedule, 0, len(strategies))
	for _, strat := range strategies {
		s, err := runInheritedIRAStrategy(ctx, rule, priorBalanceCents, strat)
		if err != nil {
			return empty, err
		}
		schedules = append(schedules, s)
	}

	return InheritedIRAResult{
		Status: "complete",
		RuleSummary: &InheritedIRARuleSummary{
			AccountType:           accountType,
			BeneficiaryClass:      req.BeneficiaryClass,
			IsEDB:                 isEDB,
			OwnerReachedRBD:       ownerReachedRBD,
			RequiredBeginningDate: rbdStr,
			AnnualRMDsRequired:    annualRMDsRequired,
			RecalculatesDivisor:   recalculates,
			FirstDistributionYear: firstDistYear,
			FirstRMDYear:          firstRMDYearPtr,
			MandatoryEmptyYear:    mandatoryEmptyYearPtr,
			MajorityYear:          majorityYearPtr,
			TenYearDeadlineYear:   tenYearDeadline,
		},
		Schedules:            schedules,
		UnsupportedElections: []InheritedIRAUnsupportedReason{},
	}, nil
}

type inheritedIRAEvalRule struct {
	accountType           string
	beneficiaryClass      string
	deathYear             int
	firstYear             int
	years                 int
	benBirthYear          int
	annualReturnBps       int
	ownerReachedRBD       bool
	annualRMDsRequired    bool
	recalculatesDivisor   bool
	firstRMDYear          *int
	mandatoryEmptyYear    *int
	tenYearDeadline       int
	baseNonRecalcY1Tenths int64
	ownerGhostY1Tenths    int64
	balancePointer        string
}

func runInheritedIRAStrategy(ctx context.Context, rule inheritedIRAEvalRule, openingCents int64, strategy string) (InheritedIRASchedule, error) {
	var empty InheritedIRASchedule
	rows := make([]InheritedIRAYearRow, 0, rule.years)
	balance := openingCents
	var totRMD, totWithdrawn, totTaxable int64

	for y := 0; y < rule.years; y++ {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		calYear := rule.firstYear + y
		postDeathYear := calYear - rule.deathYear
		benAge := calYear - rule.benBirthYear

		prior := balance
		preWithdrawal, ok := roundApplyBps(prior, rule.annualReturnBps)
		if !ok {
			return empty, rmdInvalidAt(rule.balancePointer, "projected balance exceeds signed 64-bit cents")
		}

		var (
			table       string
			divisorPtr  *float64
			isTerminal  bool
			requiredRMD int64
		)

		switch {
		case rule.mandatoryEmptyYear != nil && calYear > *rule.mandatoryEmptyYear:
			// Past mandatory empty deadline; account is already fully distributed.
		case rule.mandatoryEmptyYear != nil && calYear == *rule.mandatoryEmptyYear:
			isTerminal = true
			requiredRMD = preWithdrawal
		case !rule.annualRMDsRequired:
			// Non-EDB pre-RBD Traditional IRA or Roth IRA in years 1-9: no annual RMD.
		case rule.recalculatesDivisor:
			// Surviving spouse EDB: annual recalculated Table I starting at firstRMDYear.
			if rule.firstRMDYear != nil && calYear >= *rule.firstRMDYear {
				_, spouseTenths, ok := specialist.RMDSingleLifeDivisorTenths(benAge)
				if !ok {
					return empty, contractjson.At("beneficiaryBirthDate", errors.New("beneficiary attained age is outside IRS Table I bounds"))
				}
				divTenths := spouseTenths
				if rule.ownerReachedRBD {
					ghostTenths := rule.ownerGhostY1Tenths - 10*int64(postDeathYear-1)
					if ghostTenths > divTenths {
						divTenths = ghostTenths
					}
				}
				table = "I"
				d := float64(divTenths) / 10
				divisorPtr = &d
				requiredRMD = min(roundDivTenths(prior, divTenths), preWithdrawal)
			}
		default:
			// Non-recalculated Table I: reduce year-1 divisor by 1.0 (10 tenths) each year.
			// Under Treas. Reg. §1.401(a)(9)-5(e)(4), when the reduced divisor reaches
			// <= 1.0 (10 tenths), the entire remaining balance must be distributed.
			divTenths := rule.baseNonRecalcY1Tenths - 10*int64(postDeathYear-1)
			if divTenths <= 10 {
				priorYearDivTenths := divTenths + 10
				if postDeathYear == 1 || priorYearDivTenths > 10 {
					isTerminal = true
					requiredRMD = preWithdrawal
				}
			} else {
				table = "I"
				d := float64(divTenths) / 10
				divisorPtr = &d
				requiredRMD = min(roundDivTenths(prior, divTenths), preWithdrawal)
			}
		}

		var withdrawal int64
		switch strategy {
		case InheritedScheduleMinimumOnly:
			withdrawal = requiredRMD
		case InheritedScheduleLevel10Year:
			if isTerminal || calYear >= rule.tenYearDeadline {
				withdrawal = preWithdrawal
			} else {
				remainingYears := int64(rule.tenYearDeadline - calYear + 1)
				target := roundDivPositive(preWithdrawal, remainingYears)
				withdrawal = min(max(requiredRMD, target), preWithdrawal)
			}
		case InheritedScheduleLumpSumYear10:
			if isTerminal || calYear >= rule.tenYearDeadline {
				withdrawal = preWithdrawal
			} else {
				withdrawal = requiredRMD
			}
		}

		ending := preWithdrawal - withdrawal
		taxable := withdrawal
		if rule.accountType == InheritedIRAAccountRoth {
			taxable = 0
		}

		var okAdd bool
		if totRMD, okAdd = addCheckedInt64(totRMD, requiredRMD); !okAdd {
			return empty, rmdInvalidAt(rule.balancePointer, "projected total RMD exceeds signed 64-bit cents")
		}
		if totWithdrawn, okAdd = addCheckedInt64(totWithdrawn, withdrawal); !okAdd {
			return empty, rmdInvalidAt(rule.balancePointer, "projected total withdrawal exceeds signed 64-bit cents")
		}
		if totTaxable, okAdd = addCheckedInt64(totTaxable, taxable); !okAdd {
			return empty, rmdInvalidAt(rule.balancePointer, "projected total taxable distribution exceeds signed 64-bit cents")
		}

		rows = append(rows, InheritedIRAYearRow{
			CalendarYear:         calYear,
			PostDeathYear:        postDeathYear,
			BeneficiaryAge:       benAge,
			Table:                table,
			Divisor:              divisorPtr,
			IsTerminalYear:       isTerminal,
			PriorDecemberBalance: USDFromCents(prior),
			PreWithdrawalBalance: USDFromCents(preWithdrawal),
			RequiredRMD:          USDFromCents(requiredRMD),
			Withdrawal:           USDFromCents(withdrawal),
			TaxableDistribution:  USDFromCents(taxable),
			EndingBalance:        USDFromCents(ending),
		})
		balance = ending
	}

	return InheritedIRASchedule{
		Strategy: strategy,
		Rows:     rows,
		Totals: InheritedIRATotals{
			TotalRequiredRMD:         USDFromCents(totRMD),
			TotalWithdrawn:           USDFromCents(totWithdrawn),
			TotalTaxableDistribution: USDFromCents(totTaxable),
			FinalEndingBalance:       USDFromCents(balance),
		},
	}, nil
}

// inheritedOwnerRMDStartYear returns the calendar year in which the deceased owner
// attains (or would have attained) their statutory RMD applicable age:
//   - Born before 1949-07-01: age 70½ (year turning 70½)
//   - Born 1949-07-01 through 1950-12-31: age 72 (SECURE 1.0)
//   - Born 1951-01-01 through 1959-12-31: age 73 (SECURE 2.0 / 89 FR 58644)
//   - Born 1960-01-01 or later: age 75 (SECURE 2.0)
func inheritedOwnerRMDStartYear(birth time.Time) int {
	if birth.Year() < 1949 || (birth.Year() == 1949 && birth.Month() < time.July) {
		if birth.Month() < time.July {
			return birth.Year() + 70
		}
		return birth.Year() + 71
	}
	if birth.Year() <= 1950 {
		return birth.Year() + 72
	}
	if birth.Year() <= 1959 {
		return birth.Year() + 73
	}
	return birth.Year() + 75
}

func addCalendarYears(d time.Time, years int) time.Time {
	targetYear := d.Year() + years
	day := d.Day()
	if d.Month() == time.February && day == 29 && !isLeapYear(targetYear) {
		day = 28
	}
	return time.Date(targetYear, d.Month(), day, 0, 0, 0, 0, time.UTC)
}

func isLeapYear(year int) bool {
	return (year%4 == 0 && year%100 != 0) || year%400 == 0
}

// roundDivPositive computes roundHalfAwayFromZero(cents / divisor) for cents >= 0, divisor > 0.
func roundDivPositive(cents, divisor int64) int64 {
	if cents == 0 {
		return 0
	}
	q := cents / divisor
	r := cents % divisor
	if 2*r >= divisor {
		q++
	}
	return q
}
