package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	debtPayoffHorizonMonths = 1200
	aprMillionthsScale      = 1_000_000
)

var (
	debtPayoffYearMillionths = big.NewInt(12_000_000)
	debtPayoffHalfYear       = big.NewInt(6_000_000)
	aprDecimalNumber         = regexp.MustCompile(`^(0|[1-9][0-9]*)(?:\.([0-9]+))?(?:[eE]([+-]?[0-9]+))?$`)
)

// DebtPayoffStatus describes whether a debt payoff strategy retired all loans.
type DebtPayoffStatus string

const (
	DebtPayoffPaidOff             DebtPayoffStatus = "paid_off"
	DebtPayoffInsufficientPayment DebtPayoffStatus = "insufficient_payment"
	DebtPayoffHorizonExceeded     DebtPayoffStatus = "horizon_exceeded"
)

// CompareDebtPayoffRequest compares minimums-only, avalanche, snowball and
// optional custom-priority payoff schedules across selected saved lender loans,
// inline loans or both as of AsOf.
type CompareDebtPayoffRequest struct {
	AsOf                string                     `json:"asOf"`
	ExtraMonthlyPayment USD                        `json:"extraMonthlyPayment"`
	SavedLoans          []SavedDebtPayoffSelection `json:"savedLoans,omitempty"`
	InlineLoans         []InlineDebtPayoffLoan     `json:"inlineLoans,omitempty"`
	CustomOrder         []string                   `json:"customOrder,omitempty"`
	LumpSumPayments     []DebtPayoffLumpSum        `json:"lumpSumPayments,omitempty"`
}

// DebtPayoffLumpSum schedules a one-time extra payment applied to the active
// target pool in Month (YYYY-MM) for accelerated payoff strategies.
type DebtPayoffLumpSum struct {
	Month  string `json:"month"`
	Amount USD    `json:"amount"`
}

// DebtPayoffPromo models a promotional APR period through PromoEndMonth
// (YYYY-MM) after which the loan switches to PostPromoAPR, optionally
// capitalizing deferred accrued interest if any balance remains unpaid.
type DebtPayoffPromo struct {
	PostPromoAPR     float64 `json:"postPromoApr"` // allow-float64: fixed nominal annual rate fraction in [0,1] at 0.000001 increments
	PromoEndMonth    string  `json:"promoEndMonth"`
	DeferredInterest bool    `json:"deferredInterest,omitempty"`
}

// SavedDebtPayoffSelection references an active saved lender loan, optionally
// overrides its persisted defaultApr and defaultMinPayment terms, and may
// supply an optional promotional APR schedule.
type SavedDebtPayoffSelection struct {
	LoanID     string           `json:"loanId"`
	APR        *float64         `json:"apr,omitempty"` // allow-float64: fixed nominal annual rate fraction in [0,1] at 0.000001 increments
	MinPayment *USD             `json:"minPayment,omitempty"`
	Promo      *DebtPayoffPromo `json:"promo,omitempty"`
}

// InlineDebtPayoffLoan supplies a standalone liability balance, payment terms
// and optional promotional APR schedule without reading household storage.
type InlineDebtPayoffLoan struct {
	ID         string           `json:"id"`
	Balance    USD              `json:"balance"`
	APR        float64          `json:"apr"` // allow-float64: fixed nominal annual rate fraction in [0,1] at 0.000001 increments
	MinPayment USD              `json:"minPayment"`
	Promo      *DebtPayoffPromo `json:"promo,omitempty"`
}

// CompareDebtPayoffReport compares baseline (minimums only), avalanche (highest
// APR first), snowball (lowest remaining balance first) and optional custom
// priority order from the same balances.
type CompareDebtPayoffReport struct {
	AsOf      string                    `json:"asOf"`
	Baseline  DebtPayoffStrategyResult  `json:"baseline"`
	Avalanche DebtPayoffStrategyResult  `json:"avalanche"`
	Snowball  DebtPayoffStrategyResult  `json:"snowball"`
	Custom    *DebtPayoffStrategyResult `json:"custom,omitempty"`
}

// DebtPayoffStrategyResult reports completion status, lifetime totals, savings
// versus a completed baseline, per-loan payoff milestones and any remaining IDs.
type DebtPayoffStrategyResult struct {
	Status                  DebtPayoffStatus      `json:"status"`
	MonthsSimulated         int                   `json:"monthsSimulated"`
	MonthsToDebtFree        *int                  `json:"monthsToDebtFree"`
	DebtFreeMonth           *string               `json:"debtFreeMonth"`
	TotalInterestPaid       *USD                  `json:"totalInterestPaid"`
	InterestSavedVsBaseline *USD                  `json:"interestSavedVsBaseline"`
	MonthsSavedVsBaseline   *int                  `json:"monthsSavedVsBaseline"`
	Milestones              []DebtPayoffMilestone `json:"milestones"`
	RemainingLoanIDs        []string              `json:"remainingLoanIds"`
}

// DebtPayoffMilestone records the payoff month, lifetime interest and contractual
// minimum freed when a loan retires.
type DebtPayoffMilestone struct {
	LoanID              string `json:"loanId"`
	Month               int    `json:"month"`
	PayoffMonth         string `json:"payoffMonth"`
	InterestPaid        USD    `json:"interestPaid"`
	MonthlyMinimumFreed USD    `json:"monthlyMinimumFreed"`
}

type wireDebtPayoffAPR float64

func (a *wireDebtPayoffAPR) UnmarshalJSON(raw []byte) error {
	millionths, err := parseAPRMillionths(string(raw))
	if err != nil {
		return err
	}
	*a = wireDebtPayoffAPR(float64(millionths) / aprMillionthsScale)
	return nil
}

func (q *CompareDebtPayoffRequest) UnmarshalJSON(raw []byte) error {
	type wire CompareDebtPayoffRequest
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	*q = CompareDebtPayoffRequest(w)
	return nil
}

func (l *DebtPayoffLumpSum) UnmarshalJSON(raw []byte) error {
	type wire DebtPayoffLumpSum
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	*l = DebtPayoffLumpSum(w)
	return nil
}

func (p *DebtPayoffPromo) UnmarshalJSON(raw []byte) error {
	var w struct {
		PostPromoAPR     wireDebtPayoffAPR `json:"postPromoApr"`
		PromoEndMonth    string            `json:"promoEndMonth"`
		DeferredInterest bool              `json:"deferredInterest,omitempty"`
	}
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	*p = DebtPayoffPromo{
		PostPromoAPR:     float64(w.PostPromoAPR),
		PromoEndMonth:    w.PromoEndMonth,
		DeferredInterest: w.DeferredInterest,
	}
	return nil
}

func (s *SavedDebtPayoffSelection) UnmarshalJSON(raw []byte) error {
	var w struct {
		LoanID     string             `json:"loanId"`
		APR        *wireDebtPayoffAPR `json:"apr,omitempty"`
		MinPayment *USD               `json:"minPayment,omitempty"`
		Promo      *DebtPayoffPromo   `json:"promo,omitempty"`
	}
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	out := SavedDebtPayoffSelection{
		LoanID:     w.LoanID,
		MinPayment: w.MinPayment,
		Promo:      w.Promo,
	}
	if w.APR != nil {
		apr := float64(*w.APR)
		out.APR = &apr
	}
	*s = out
	return nil
}

func (l *InlineDebtPayoffLoan) UnmarshalJSON(raw []byte) error {
	var w struct {
		ID         string            `json:"id"`
		Balance    USD               `json:"balance"`
		APR        wireDebtPayoffAPR `json:"apr"`
		MinPayment USD               `json:"minPayment"`
		Promo      *DebtPayoffPromo  `json:"promo,omitempty"`
	}
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	*l = InlineDebtPayoffLoan{
		ID:         w.ID,
		Balance:    w.Balance,
		APR:        float64(w.APR),
		MinPayment: w.MinPayment,
		Promo:      w.Promo,
	}
	return nil
}

type locatedError struct {
	pointer string
	cause   error
}

func (e *locatedError) Error() string        { return e.cause.Error() }
func (e *locatedError) Unwrap() error        { return e.cause }
func (e *locatedError) InputPointer() string { return e.pointer }

func parseAPRMillionths(raw string) (int64, error) {
	parts := aprDecimalNumber.FindStringSubmatch(strings.TrimSpace(raw))
	if parts == nil {
		return 0, errors.New("supply APR as a JSON number from 0 through 1 in increments of 0.000001")
	}
	digits := strings.TrimLeft(parts[1]+parts[2], "0")
	if len(digits) == 0 {
		return 0, nil
	}
	var exponent int64
	if parts[3] != "" {
		var err error
		exponent, err = strconv.ParseInt(parts[3], 10, 32)
		if err != nil {
			return 0, errors.New("APR exponent is outside the supported range")
		}
	}
	significant := strings.TrimRight(digits, "0")
	power := exponent - int64(len(parts[2])) + int64(len(digits)-len(significant))
	if power < -6 {
		return 0, errors.New("APR supports at most six fractional digits (0.000001 increments)")
	}
	if int64(len(significant))+power > 1 {
		return 0, errors.New("APR must be between 0 and 1 inclusive")
	}
	scaled := significant + strings.Repeat("0", int(power+6))
	millionths, err := strconv.ParseInt(scaled, 10, 64)
	if err != nil || millionths < 0 || millionths > aprMillionthsScale {
		return 0, errors.New("APR must be between 0 and 1 inclusive")
	}
	return millionths, nil
}

func aprToMillionths(apr float64) (int64, error) {
	if math.IsNaN(apr) || math.IsInf(apr, 0) || apr < 0 || apr > 1 || math.Signbit(apr) {
		return 0, errors.New("supply APR as a finite annual fraction from 0 through 1")
	}
	return parseAPRMillionths(strconv.FormatFloat(apr, 'f', -1, 64))
}

type payoffPromoInput struct {
	enabled                 bool
	postPromoRateMillionths int64
	promoEndElapsed         int
	deferredInterest        bool
}

type payoffLoanInput struct {
	id             string
	balanceCents   int64
	hasAPR         bool
	rateMillionths int64
	hasMinPay      bool
	minPayCents    int64
	promo          payoffPromoInput
}

type payoffSimulationOptions struct {
	hasCustom       bool
	customRank      map[string]int
	lumpSums        map[int]int64
	maxLumpSumMonth int
}

type validatedPayoffInputs struct {
	asOfYear   int
	asOfMonth  int
	extraCents int64
	saved      []payoffLoanInput
	inline     []payoffLoanInput
	opts       payoffSimulationOptions
}

func parsePayoffMonth(raw string) (year, month int, ok bool) {
	if len(raw) != 7 || raw[4] != '-' {
		return 0, 0, false
	}
	for i := 0; i < 7; i++ {
		if i == 4 {
			continue
		}
		if raw[i] < '0' || raw[i] > '9' {
			return 0, 0, false
		}
	}
	year, err := strconv.Atoi(raw[:4])
	if err != nil {
		return 0, 0, false
	}
	month, err = strconv.Atoi(raw[5:7])
	if err != nil || month < 1 || month > 12 {
		return 0, 0, false
	}
	return year, month, true
}

func validatePayoffMonthElapsed(raw, fieldName string, asOfYear, asOfMonth int) (int, error) {
	year, month, ok := parsePayoffMonth(raw)
	if !ok {
		return 0, contractjson.At(fieldName, fmt.Errorf("supply %s as YYYY-MM", fieldName))
	}
	elapsed := (year-asOfYear)*12 + (month - asOfMonth)
	if elapsed <= 0 {
		return 0, contractjson.At(fieldName, fmt.Errorf("%s must be after asOf month", fieldName))
	}
	if elapsed > debtPayoffHorizonMonths {
		return 0, contractjson.At(fieldName, fmt.Errorf("%s must be within %d months after asOf", fieldName, debtPayoffHorizonMonths))
	}
	return elapsed, nil
}

func validateDebtPayoffPromo(promo *DebtPayoffPromo, asOfYear, asOfMonth int) (payoffPromoInput, error) {
	if promo == nil {
		return payoffPromoInput{}, nil
	}
	postRate, err := aprToMillionths(promo.PostPromoAPR)
	if err != nil {
		return payoffPromoInput{}, contractjson.At("postPromoApr", err)
	}
	endElapsed, err := validatePayoffMonthElapsed(promo.PromoEndMonth, "promoEndMonth", asOfYear, asOfMonth)
	if err != nil {
		return payoffPromoInput{}, err
	}
	return payoffPromoInput{
		enabled:                 true,
		postPromoRateMillionths: postRate,
		promoEndElapsed:         endElapsed,
		deferredInterest:        promo.DeferredInterest,
	}, nil
}

func validateCompareDebtPayoffRequest(q CompareDebtPayoffRequest, allowSaved bool) (validatedPayoffInputs, error) {
	var out validatedPayoffInputs
	if !validBankDate(q.AsOf) {
		return out, contractjson.At("asOf", errors.New("supply a valid calendar date as YYYY-MM-DD"))
	}
	d, _ := time.Parse(time.DateOnly, q.AsOf)
	out.asOfYear, out.asOfMonth = d.Year(), int(d.Month())
	if q.ExtraMonthlyPayment.Cents() < 0 {
		return out, contractjson.At("extraMonthlyPayment", errors.New("extraMonthlyPayment must be nonnegative"))
	}
	out.extraCents = q.ExtraMonthlyPayment.Cents()
	if !allowSaved && len(q.SavedLoans) > 0 {
		return out, contractjson.At("savedLoans", errors.New("saved loans require a household; use Household.CompareDebtPayoff or supply inlineLoans"))
	}
	if len(q.SavedLoans) == 0 && len(q.InlineLoans) == 0 {
		return out, contractjson.Invalid(errors.New("select at least one saved or inline loan"))
	}
	seen := make(map[string]bool, len(q.SavedLoans)+len(q.InlineLoans))
	out.saved = make([]payoffLoanInput, 0, len(q.SavedLoans))
	for i, row := range q.SavedLoans {
		if !budget.ValidEnvelopeID(row.LoanID) {
			return out, atItem("savedLoans", i, contractjson.At("loanId", errors.New("supply a lowercase loan ID")))
		}
		if seen[row.LoanID] {
			return out, atItem("savedLoans", i, contractjson.At("loanId", fmt.Errorf("duplicate loan ID %q", row.LoanID)))
		}
		seen[row.LoanID] = true
		item := payoffLoanInput{id: row.LoanID}
		if row.APR != nil {
			rate, err := aprToMillionths(*row.APR)
			if err != nil {
				return out, atItem("savedLoans", i, contractjson.At("apr", err))
			}
			item.hasAPR = true
			item.rateMillionths = rate
		}
		if row.MinPayment != nil {
			if row.MinPayment.Cents() < 0 {
				return out, atItem("savedLoans", i, contractjson.At("minPayment", errors.New("minPayment must be nonnegative")))
			}
			item.hasMinPay = true
			item.minPayCents = row.MinPayment.Cents()
		}
		promo, err := validateDebtPayoffPromo(row.Promo, out.asOfYear, out.asOfMonth)
		if err != nil {
			return out, atItem("savedLoans", i, contractjson.At("promo", err))
		}
		item.promo = promo
		out.saved = append(out.saved, item)
	}
	out.inline = make([]payoffLoanInput, 0, len(q.InlineLoans))
	for i, row := range q.InlineLoans {
		if !budget.ValidEnvelopeID(row.ID) {
			return out, atItem("inlineLoans", i, contractjson.At("id", errors.New("supply a lowercase loan ID")))
		}
		if seen[row.ID] {
			return out, atItem("inlineLoans", i, contractjson.At("id", fmt.Errorf("duplicate loan ID %q", row.ID)))
		}
		seen[row.ID] = true
		if row.Balance.Cents() <= 0 {
			return out, atItem("inlineLoans", i, contractjson.At("balance", errors.New("balance must be positive")))
		}
		rate, err := aprToMillionths(row.APR)
		if err != nil {
			return out, atItem("inlineLoans", i, contractjson.At("apr", err))
		}
		if row.MinPayment.Cents() < 0 {
			return out, atItem("inlineLoans", i, contractjson.At("minPayment", errors.New("minPayment must be nonnegative")))
		}
		promo, err := validateDebtPayoffPromo(row.Promo, out.asOfYear, out.asOfMonth)
		if err != nil {
			return out, atItem("inlineLoans", i, contractjson.At("promo", err))
		}
		out.inline = append(out.inline, payoffLoanInput{
			id:             row.ID,
			balanceCents:   row.Balance.Cents(),
			hasAPR:         true,
			rateMillionths: rate,
			hasMinPay:      true,
			minPayCents:    row.MinPayment.Cents(),
			promo:          promo,
		})
	}
	if q.CustomOrder != nil {
		if len(q.CustomOrder) == 0 {
			return out, contractjson.At("customOrder", errors.New("customOrder must contain at least one selected loan ID"))
		}
		customRank := make(map[string]int, len(q.CustomOrder))
		for i, id := range q.CustomOrder {
			if !budget.ValidEnvelopeID(id) {
				return out, atItem("customOrder", i, errors.New("supply a lowercase loan ID"))
			}
			if !seen[id] {
				return out, atItem("customOrder", i, fmt.Errorf("loan ID %q is not in savedLoans or inlineLoans", id))
			}
			if _, dup := customRank[id]; dup {
				return out, atItem("customOrder", i, fmt.Errorf("duplicate loan ID %q in customOrder", id))
			}
			customRank[id] = i
		}
		out.opts.hasCustom = true
		out.opts.customRank = customRank
	}
	if len(q.LumpSumPayments) > 0 {
		lumpSums := make(map[int]int64, len(q.LumpSumPayments))
		for i, ls := range q.LumpSumPayments {
			elapsed, err := validatePayoffMonthElapsed(ls.Month, "month", out.asOfYear, out.asOfMonth)
			if err != nil {
				return out, atItem("lumpSumPayments", i, err)
			}
			if ls.Amount.Cents() <= 0 {
				return out, atItem("lumpSumPayments", i, contractjson.At("amount", errors.New("amount must be positive")))
			}
			sum, err := checkedAddNonnegInt64(lumpSums[elapsed], ls.Amount.Cents())
			if err != nil {
				return out, atItem("lumpSumPayments", i, contractjson.At("amount", err))
			}
			lumpSums[elapsed] = sum
			if elapsed > out.opts.maxLumpSumMonth {
				out.opts.maxLumpSumMonth = elapsed
			}
		}
		out.opts.lumpSums = lumpSums
	}
	return out, nil
}

// CompareDebtPayoff compares minimums-only, avalanche and snowball schedules
// on inline loan inputs without opening a household store.
func CompareDebtPayoff(ctx context.Context, q CompareDebtPayoffRequest) (CompareDebtPayoffReport, error) {
	if err := ctx.Err(); err != nil {
		return CompareDebtPayoffReport{}, err
	}
	in, err := validateCompareDebtPayoffRequest(q, false)
	if err != nil {
		return CompareDebtPayoffReport{}, err
	}
	return runDebtPayoffComparison(ctx, q.AsOf, in.asOfYear, in.asOfMonth, in.extraCents, in.inline, in.opts)
}

// CompareDebtPayoff resolves selected active saved lender loans at the inclusive
// close of AsOf in one read transaction and compares baseline, avalanche,
// snowball and optional custom-priority schedules across saved and inline loans.
func (h *Household) CompareDebtPayoff(ctx context.Context, q CompareDebtPayoffRequest) (CompareDebtPayoffReport, error) {
	if err := ctx.Err(); err != nil {
		return CompareDebtPayoffReport{}, err
	}
	in, err := validateCompareDebtPayoffRequest(q, true)
	if err != nil {
		return CompareDebtPayoffReport{}, err
	}
	loans := make([]payoffLoanInput, 0, len(in.saved)+len(in.inline))
	if len(in.saved) > 0 {
		resolved, err := transaction(ctx, h.db.View, func(tx household.Reader) ([]payoffLoanInput, error) {
			p, err := budget.Records(ctx, tx)
			if err != nil {
				return nil, err
			}
			return resolveSavedDebtPayoffLoans(p, q.AsOf, in.saved)
		})
		if err != nil {
			return CompareDebtPayoffReport{}, err
		}
		loans = append(loans, resolved...)
	}
	loans = append(loans, in.inline...)
	return runDebtPayoffComparison(ctx, q.AsOf, in.asOfYear, in.asOfMonth, in.extraCents, loans, in.opts)
}

func resolveSavedDebtPayoffLoans(p budget.Plan, asOf string, saved []payoffLoanInput) ([]payoffLoanInput, error) {
	out := make([]payoffLoanInput, len(saved))
	for i, item := range saved {
		l, err := findLenderLoan(p, item.id)
		if err != nil {
			return nil, &locatedError{
				pointer: fmt.Sprintf("/savedLoans/%d/loanId", i),
				cause:   err,
			}
		}
		if l.Archived {
			return nil, atItem("savedLoans", i, contractjson.At("loanId", fmt.Errorf("lender loan %q is archived", item.id)))
		}
		if asOf < l.Date {
			return nil, atItem("savedLoans", i, contractjson.At("loanId", fmt.Errorf("lender loan %q opens on %s, after asOf %s", item.id, l.Date, asOf)))
		}
		_, remaining, err := lenderPrincipalAsOf(p, l, asOf)
		if err != nil {
			return nil, atItem("savedLoans", i, err)
		}
		if remaining.Cents() <= 0 {
			return nil, atItem("savedLoans", i, contractjson.At("loanId", fmt.Errorf("lender loan %q is already settled on %s", item.id, asOf)))
		}
		if !item.hasAPR {
			if l.DefaultAPRMillionths == nil {
				return nil, atItem("savedLoans", i, contractjson.At("apr", fmt.Errorf("lender loan %q has no saved defaultApr; supply apr or save defaultApr on the loan", item.id)))
			}
			item.hasAPR = true
			item.rateMillionths = *l.DefaultAPRMillionths
		}
		if !item.hasMinPay {
			if l.DefaultMinPayment == nil {
				return nil, atItem("savedLoans", i, contractjson.At("minPayment", fmt.Errorf("lender loan %q has no saved defaultMinPayment; supply minPayment or save defaultMinPayment on the loan", item.id)))
			}
			item.hasMinPay = true
			item.minPayCents = *l.DefaultMinPayment
		}
		item.balanceCents = remaining.Cents()
		out[i] = item
	}
	return out, nil
}

func compareDebtPayoffWithPlan(ctx context.Context, p budget.Plan, q CompareDebtPayoffRequest) (CompareDebtPayoffReport, error) {
	if err := ctx.Err(); err != nil {
		return CompareDebtPayoffReport{}, err
	}
	in, err := validateCompareDebtPayoffRequest(q, true)
	if err != nil {
		return CompareDebtPayoffReport{}, err
	}
	loans := make([]payoffLoanInput, 0, len(in.saved)+len(in.inline))
	if len(in.saved) > 0 {
		resolved, err := resolveSavedDebtPayoffLoans(p, q.AsOf, in.saved)
		if err != nil {
			return CompareDebtPayoffReport{}, err
		}
		loans = append(loans, resolved...)
	}
	loans = append(loans, in.inline...)
	return runDebtPayoffComparison(ctx, q.AsOf, in.asOfYear, in.asOfMonth, in.extraCents, loans, in.opts)
}

type debtPayoffStrategy int

const (
	strategyBaseline debtPayoffStrategy = iota
	strategyAvalanche
	strategySnowball
	strategyCustom
)

func runDebtPayoffComparison(ctx context.Context, asOf string, asOfYear, asOfMonth int, extraCents int64, loans []payoffLoanInput, opts payoffSimulationOptions) (CompareDebtPayoffReport, error) {
	pool, err := checkedPayoffPool(loans, extraCents)
	if err != nil {
		return CompareDebtPayoffReport{}, err
	}
	baseline, err := simulateDebtPayoff(ctx, asOfYear, asOfMonth, pool, loans, strategyBaseline, opts)
	if err != nil {
		return CompareDebtPayoffReport{}, err
	}
	avalanche, err := simulateDebtPayoff(ctx, asOfYear, asOfMonth, pool, loans, strategyAvalanche, opts)
	if err != nil {
		return CompareDebtPayoffReport{}, err
	}
	snowball, err := simulateDebtPayoff(ctx, asOfYear, asOfMonth, pool, loans, strategySnowball, opts)
	if err != nil {
		return CompareDebtPayoffReport{}, err
	}
	if err := populateSavingsVsBaseline(&baseline, baseline); err != nil {
		return CompareDebtPayoffReport{}, err
	}
	if err := populateSavingsVsBaseline(&avalanche, baseline); err != nil {
		return CompareDebtPayoffReport{}, err
	}
	if err := populateSavingsVsBaseline(&snowball, baseline); err != nil {
		return CompareDebtPayoffReport{}, err
	}
	report := CompareDebtPayoffReport{
		AsOf:      asOf,
		Baseline:  baseline,
		Avalanche: avalanche,
		Snowball:  snowball,
	}
	if opts.hasCustom {
		custom, err := simulateDebtPayoff(ctx, asOfYear, asOfMonth, pool, loans, strategyCustom, opts)
		if err != nil {
			return CompareDebtPayoffReport{}, err
		}
		if err := populateSavingsVsBaseline(&custom, baseline); err != nil {
			return CompareDebtPayoffReport{}, err
		}
		report.Custom = &custom
	}
	return report, nil
}

func populateSavingsVsBaseline(target *DebtPayoffStrategyResult, baseline DebtPayoffStrategyResult) error {
	if baseline.Status != DebtPayoffPaidOff || target.Status != DebtPayoffPaidOff {
		return nil
	}
	savedInterest, err := moneyDifference(*baseline.TotalInterestPaid, *target.TotalInterestPaid)
	if err != nil {
		return err
	}
	savedMonths := *baseline.MonthsToDebtFree - *target.MonthsToDebtFree
	target.InterestSavedVsBaseline = &savedInterest
	target.MonthsSavedVsBaseline = &savedMonths
	return nil
}

func checkedAddNonnegInt64(a, b int64) (int64, error) {
	if b > math.MaxInt64-a {
		return 0, contractjson.Invalid(errors.New("debt payoff calculation exceeds signed 64-bit cents"))
	}
	return a + b, nil
}

func checkedPayoffPool(loans []payoffLoanInput, extraCents int64) (int64, error) {
	pool := extraCents
	var err error
	for _, l := range loans {
		pool, err = checkedAddNonnegInt64(pool, l.minPayCents)
		if err != nil {
			return 0, err
		}
	}
	return pool, nil
}

func monthlyInterestHalfUp(balanceCents, rateMillionths int64) int64 {
	if balanceCents == 0 || rateMillionths == 0 {
		return 0
	}
	n := new(big.Int).Mul(big.NewInt(balanceCents), big.NewInt(rateMillionths))
	n.Add(n, debtPayoffHalfYear)
	n.Quo(n, debtPayoffYearMillionths)
	return n.Int64()
}

func payoffCalendarMonth(asOfYear, asOfMonth, elapsed int) string {
	total := (asOfMonth - 1) + elapsed
	year := asOfYear + total/12
	month := total%12 + 1
	return fmt.Sprintf("%04d-%02d", year, month)
}

type payoffLoanState struct {
	id                      string
	balance                 int64
	rateMillionths          int64
	minPay                  int64
	hasPromo                bool
	postPromoRateMillionths int64
	promoEndElapsed         int
	deferredInterest        bool
	deferredAccrued         int64
	customRank              int
	accruedInterest         int64
	interest                int64
	due                     int64
	cappedMin               int64
	rem                     int64
}

func simulateDebtPayoff(ctx context.Context, asOfYear, asOfMonth int, pool int64, inputs []payoffLoanInput, strategy debtPayoffStrategy, opts payoffSimulationOptions) (DebtPayoffStrategyResult, error) {
	defaultRank := len(opts.customRank)
	state := make([]payoffLoanState, len(inputs))
	for i, in := range inputs {
		rank := defaultRank
		if r, ok := opts.customRank[in.id]; ok {
			rank = r
		}
		state[i] = payoffLoanState{
			id:                      in.id,
			balance:                 in.balanceCents,
			rateMillionths:          in.rateMillionths,
			minPay:                  in.minPayCents,
			hasPromo:                in.promo.enabled,
			postPromoRateMillionths: in.promo.postPromoRateMillionths,
			promoEndElapsed:         in.promo.promoEndElapsed,
			deferredInterest:        in.promo.deferredInterest,
			customRank:              rank,
		}
	}
	milestones := []DebtPayoffMilestone{}
	active := make([]int, 0, len(state))
	live := make([]int, 0, len(state))
	retired := make([]int, 0, len(state))
	months := 0

	for {
		if err := ctx.Err(); err != nil {
			return DebtPayoffStrategyResult{}, err
		}
		active = active[:0]
		for i := range state {
			if state[i].balance > 0 {
				active = append(active, i)
			}
		}
		if len(active) == 0 {
			var totalInterest int64
			var err error
			for i := range state {
				totalInterest, err = checkedAddNonnegInt64(totalInterest, state[i].accruedInterest)
				if err != nil {
					return DebtPayoffStrategyResult{}, err
				}
			}
			debtFreeMonth := payoffCalendarMonth(asOfYear, asOfMonth, months)
			monthsVal := months
			interestUSD := USDFromCents(totalInterest)
			return DebtPayoffStrategyResult{
				Status:            DebtPayoffPaidOff,
				MonthsSimulated:   months,
				MonthsToDebtFree:  &monthsVal,
				DebtFreeMonth:     &debtFreeMonth,
				TotalInterestPaid: &interestUSD,
				Milestones:        milestones,
				RemainingLoanIDs:  []string{},
			}, nil
		}

		// Compute next month's rounded interest, amount due and capped minimums for proof check and step.
		var sumCappedMins int64
		hasFutureRateDrop := false
		for _, idx := range active {
			s := &state[idx]
			if s.hasPromo && s.postPromoRateMillionths < s.rateMillionths {
				hasFutureRateDrop = true
			}
			s.interest = monthlyInterestHalfUp(s.balance, s.rateMillionths)
			var err error
			s.due, err = checkedAddNonnegInt64(s.balance, s.interest)
			if err != nil {
				return DebtPayoffStrategyResult{}, err
			}
			s.cappedMin = min(s.minPay, s.due)
			sumCappedMins, err = checkedAddNonnegInt64(sumCappedMins, s.cappedMin)
			if err != nil {
				return DebtPayoffStrategyResult{}, err
			}
		}

		hasFutureLumpSum := strategy != strategyBaseline && months+1 <= opts.maxLumpSumMonth
		if !hasFutureLumpSum && !hasFutureRateDrop && hasInfeasibilityProof(state, active, strategy, pool, sumCappedMins) {
			return DebtPayoffStrategyResult{
				Status:           DebtPayoffInsufficientPayment,
				MonthsSimulated:  months,
				Milestones:       milestones,
				RemainingLoanIDs: sortedActiveLoanIDs(state, active),
			}, nil
		}

		if months >= debtPayoffHorizonMonths {
			return DebtPayoffStrategyResult{
				Status:           DebtPayoffHorizonExceeded,
				MonthsSimulated:  months,
				Milestones:       milestones,
				RemainingLoanIDs: sortedActiveLoanIDs(state, active),
			}, nil
		}

		months++
		for _, idx := range active {
			s := &state[idx]
			var err error
			s.accruedInterest, err = checkedAddNonnegInt64(s.accruedInterest, s.interest)
			if err != nil {
				return DebtPayoffStrategyResult{}, err
			}
			if s.hasPromo && s.deferredInterest && months <= s.promoEndElapsed {
				postInt := monthlyInterestHalfUp(s.balance, s.postPromoRateMillionths)
				if postInt > s.interest {
					s.deferredAccrued, err = checkedAddNonnegInt64(s.deferredAccrued, postInt-s.interest)
					if err != nil {
						return DebtPayoffStrategyResult{}, err
					}
				}
			}
			s.rem = s.due - s.cappedMin
		}

		if strategy != strategyBaseline {
			surplus := pool - sumCappedMins
			if lump := opts.lumpSums[months]; lump > 0 {
				var err error
				surplus, err = checkedAddNonnegInt64(surplus, lump)
				if err != nil {
					return DebtPayoffStrategyResult{}, err
				}
			}
			live = live[:0]
			for _, idx := range active {
				if state[idx].rem > 0 {
					live = append(live, idx)
				}
			}
			slices.SortFunc(live, func(a, b int) int {
				la, lb := &state[a], &state[b]
				switch strategy {
				case strategyAvalanche:
					if c := cmp.Compare(lb.rateMillionths, la.rateMillionths); c != 0 {
						return c
					}
					if c := cmp.Compare(la.rem, lb.rem); c != 0 {
						return c
					}
					return cmp.Compare(la.id, lb.id)
				case strategyCustom:
					if c := cmp.Compare(la.customRank, lb.customRank); c != 0 {
						return c
					}
					if c := cmp.Compare(lb.rateMillionths, la.rateMillionths); c != 0 {
						return c
					}
					if c := cmp.Compare(la.rem, lb.rem); c != 0 {
						return c
					}
					return cmp.Compare(la.id, lb.id)
				default:
					if c := cmp.Compare(la.rem, lb.rem); c != 0 {
						return c
					}
					if c := cmp.Compare(lb.rateMillionths, la.rateMillionths); c != 0 {
						return c
					}
					return cmp.Compare(la.id, lb.id)
				}
			})
			for _, idx := range live {
				if surplus <= 0 {
					break
				}
				pay := min(surplus, state[idx].rem)
				state[idx].rem -= pay
				surplus -= pay
			}
		}

		retired = retired[:0]
		for _, idx := range active {
			s := &state[idx]
			s.balance = s.rem
			if s.balance == 0 {
				retired = append(retired, idx)
				continue
			}
			if s.hasPromo && months == s.promoEndElapsed {
				if s.deferredInterest && s.deferredAccrued > 0 {
					var err error
					s.balance, err = checkedAddNonnegInt64(s.balance, s.deferredAccrued)
					if err != nil {
						return DebtPayoffStrategyResult{}, err
					}
					s.accruedInterest, err = checkedAddNonnegInt64(s.accruedInterest, s.deferredAccrued)
					if err != nil {
						return DebtPayoffStrategyResult{}, err
					}
					s.deferredAccrued = 0
				}
				s.rateMillionths = s.postPromoRateMillionths
				s.hasPromo = false
			}
		}
		if len(retired) > 0 {
			slices.SortFunc(retired, func(a, b int) int {
				return cmp.Compare(state[a].id, state[b].id)
			})
			monthLabel := payoffCalendarMonth(asOfYear, asOfMonth, months)
			for _, idx := range retired {
				s := &state[idx]
				milestones = append(milestones, DebtPayoffMilestone{
					LoanID:              s.id,
					Month:               months,
					PayoffMonth:         monthLabel,
					InterestPaid:        USDFromCents(s.accruedInterest),
					MonthlyMinimumFreed: USDFromCents(s.minPay),
				})
			}
		}
	}
}

func hasInfeasibilityProof(state []payoffLoanState, active []int, strategy debtPayoffStrategy, pool, sumCappedMins int64) bool {
	if strategy == strategyBaseline {
		for _, idx := range active {
			if state[idx].cappedMin <= state[idx].interest {
				return true
			}
		}
		return false
	}
	surplus := pool - sumCappedMins
	everyBlocked := true
	for _, idx := range active {
		s := &state[idx]
		if s.interest >= pool {
			return true
		}
		// Maximum payment loan i can receive after reserving all other active loans' capped minimums.
		maxPay := s.cappedMin + surplus
		if s.interest < maxPay {
			everyBlocked = false
		}
	}
	return everyBlocked
}

func sortedActiveLoanIDs(state []payoffLoanState, active []int) []string {
	ids := make([]string, len(active))
	for i, idx := range active {
		ids[i] = state[idx].id
	}
	slices.Sort(ids)
	return ids
}
