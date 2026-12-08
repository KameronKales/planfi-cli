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

// CompareDebtPayoffRequest compares minimums-only, avalanche and snowball payoff
// schedules across selected saved lender loans, inline loans or both as of AsOf.
type CompareDebtPayoffRequest struct {
	AsOf                string                     `json:"asOf"`
	ExtraMonthlyPayment USD                        `json:"extraMonthlyPayment"`
	SavedLoans          []SavedDebtPayoffSelection `json:"savedLoans,omitempty"`
	InlineLoans         []InlineDebtPayoffLoan     `json:"inlineLoans,omitempty"`
}

// SavedDebtPayoffSelection references an active saved lender loan and supplies
// its fixed nominal APR and monthly minimum principal-and-interest payment.
type SavedDebtPayoffSelection struct {
	LoanID     string  `json:"loanId"`
	APR        float64 `json:"apr"` // allow-float64: fixed nominal annual rate fraction in [0,1] at 0.000001 increments
	MinPayment USD     `json:"minPayment"`
}

// InlineDebtPayoffLoan supplies a standalone liability balance and payment terms
// without reading household storage.
type InlineDebtPayoffLoan struct {
	ID         string  `json:"id"`
	Balance    USD     `json:"balance"`
	APR        float64 `json:"apr"` // allow-float64: fixed nominal annual rate fraction in [0,1] at 0.000001 increments
	MinPayment USD     `json:"minPayment"`
}

// CompareDebtPayoffReport compares baseline (minimums only), avalanche (highest
// APR first) and snowball (lowest remaining balance first) from the same balances.
type CompareDebtPayoffReport struct {
	AsOf      string                   `json:"asOf"`
	Baseline  DebtPayoffStrategyResult `json:"baseline"`
	Avalanche DebtPayoffStrategyResult `json:"avalanche"`
	Snowball  DebtPayoffStrategyResult `json:"snowball"`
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

func (s *SavedDebtPayoffSelection) UnmarshalJSON(raw []byte) error {
	var w struct {
		LoanID     string            `json:"loanId"`
		APR        wireDebtPayoffAPR `json:"apr"`
		MinPayment USD               `json:"minPayment"`
	}
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	*s = SavedDebtPayoffSelection{
		LoanID:     w.LoanID,
		APR:        float64(w.APR),
		MinPayment: w.MinPayment,
	}
	return nil
}

func (l *InlineDebtPayoffLoan) UnmarshalJSON(raw []byte) error {
	var w struct {
		ID         string            `json:"id"`
		Balance    USD               `json:"balance"`
		APR        wireDebtPayoffAPR `json:"apr"`
		MinPayment USD               `json:"minPayment"`
	}
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	*l = InlineDebtPayoffLoan{
		ID:         w.ID,
		Balance:    w.Balance,
		APR:        float64(w.APR),
		MinPayment: w.MinPayment,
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

type payoffLoanInput struct {
	id             string
	balanceCents   int64
	rateMillionths int64
	minPayCents    int64
}

type validatedPayoffInputs struct {
	asOfYear   int
	asOfMonth  int
	extraCents int64
	saved      []payoffLoanInput
	inline     []payoffLoanInput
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
		rate, err := aprToMillionths(row.APR)
		if err != nil {
			return out, atItem("savedLoans", i, contractjson.At("apr", err))
		}
		if row.MinPayment.Cents() < 0 {
			return out, atItem("savedLoans", i, contractjson.At("minPayment", errors.New("minPayment must be nonnegative")))
		}
		out.saved = append(out.saved, payoffLoanInput{
			id:             row.LoanID,
			rateMillionths: rate,
			minPayCents:    row.MinPayment.Cents(),
		})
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
		out.inline = append(out.inline, payoffLoanInput{
			id:             row.ID,
			balanceCents:   row.Balance.Cents(),
			rateMillionths: rate,
			minPayCents:    row.MinPayment.Cents(),
		})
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
	return runDebtPayoffComparison(ctx, q.AsOf, in.asOfYear, in.asOfMonth, in.extraCents, in.inline)
}

// CompareDebtPayoff resolves selected active saved lender loans at the inclusive
// close of AsOf in one read transaction and compares baseline, avalanche and
// snowball schedules across saved and inline loans.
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
	return runDebtPayoffComparison(ctx, q.AsOf, in.asOfYear, in.asOfMonth, in.extraCents, loans)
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
	return runDebtPayoffComparison(ctx, q.AsOf, in.asOfYear, in.asOfMonth, in.extraCents, loans)
}

type debtPayoffStrategy int

const (
	strategyBaseline debtPayoffStrategy = iota
	strategyAvalanche
	strategySnowball
)

func runDebtPayoffComparison(ctx context.Context, asOf string, asOfYear, asOfMonth int, extraCents int64, loans []payoffLoanInput) (CompareDebtPayoffReport, error) {
	pool, err := checkedPayoffPool(loans, extraCents)
	if err != nil {
		return CompareDebtPayoffReport{}, err
	}
	baseline, err := simulateDebtPayoff(ctx, asOfYear, asOfMonth, pool, loans, strategyBaseline)
	if err != nil {
		return CompareDebtPayoffReport{}, err
	}
	avalanche, err := simulateDebtPayoff(ctx, asOfYear, asOfMonth, pool, loans, strategyAvalanche)
	if err != nil {
		return CompareDebtPayoffReport{}, err
	}
	snowball, err := simulateDebtPayoff(ctx, asOfYear, asOfMonth, pool, loans, strategySnowball)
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
	return CompareDebtPayoffReport{
		AsOf:      asOf,
		Baseline:  baseline,
		Avalanche: avalanche,
		Snowball:  snowball,
	}, nil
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
	id              string
	balance         int64
	rateMillionths  int64
	minPay          int64
	accruedInterest int64
	interest        int64
	due             int64
	cappedMin       int64
	rem             int64
}

func simulateDebtPayoff(ctx context.Context, asOfYear, asOfMonth int, pool int64, inputs []payoffLoanInput, strategy debtPayoffStrategy) (DebtPayoffStrategyResult, error) {
	state := make([]payoffLoanState, len(inputs))
	for i, in := range inputs {
		state[i] = payoffLoanState{
			id:             in.id,
			balance:        in.balanceCents,
			rateMillionths: in.rateMillionths,
			minPay:         in.minPayCents,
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
		for _, idx := range active {
			s := &state[idx]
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

		if hasInfeasibilityProof(state, active, strategy, pool, sumCappedMins) {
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
			s.rem = s.due - s.cappedMin
		}

		if strategy != strategyBaseline {
			surplus := pool - sumCappedMins
			live = live[:0]
			for _, idx := range active {
				if state[idx].rem > 0 {
					live = append(live, idx)
				}
			}
			slices.SortFunc(live, func(a, b int) int {
				la, lb := &state[a], &state[b]
				if strategy == strategyAvalanche {
					if c := cmp.Compare(lb.rateMillionths, la.rateMillionths); c != 0 {
						return c
					}
					if c := cmp.Compare(la.rem, lb.rem); c != 0 {
						return c
					}
					return cmp.Compare(la.id, lb.id)
				}
				if c := cmp.Compare(la.rem, lb.rem); c != 0 {
					return c
				}
				if c := cmp.Compare(lb.rateMillionths, la.rateMillionths); c != 0 {
					return c
				}
				return cmp.Compare(la.id, lb.id)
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
			state[idx].balance = state[idx].rem
			if state[idx].balance == 0 {
				retired = append(retired, idx)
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
