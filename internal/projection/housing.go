package projection

import (
	"fmt"
	"math"

	"github.com/KameronKales/planfi-cli/internal/jsmath"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

// Housing posts cash at future closings and reconciles owner-occupied loans
// against the retirement spending that actually cleared in each interval.
type Housing struct{ homes []homeLoan }

type homeLoan struct {
	index, purchase, sale, term                 int
	rental, future                              bool
	price, principal, rate, installment, extra  float64
	scheduled, balance, unpaidInterest, arrears float64
	diverged                                    bool
}

type MortgageAdjustment struct {
	Index            int
	Balance, Arrears float64
}
type HousingMonth struct {
	CashPaid float64
	Loans    []MortgageAdjustment
}

func NewHousing(properties []any) *Housing {
	h := &Housing{}
	for i, item := range properties {
		p, _ := item.(map[string]any)
		m, _ := p["mortgage"].(map[string]any)
		rental, _ := p["isRentalProperty"].(bool)
		principal := amount(m, "principal")
		months := amount(m, "years") * 12
		term := int(math.Ceil(months))
		rate := amount(m, "annualInterestRate") / 12
		due := 0.0
		if term > 0 {
			due = principal / months
			if rate != 0 {
				due = principal * rate / -jsmath.Expm1(-months*jsmath.Log1p(rate))
			}
		}
		sale := math.MaxInt
		if n, ok := p["sellYearsFromNow"].(float64); ok {
			sale = int(math.Round(n * 12))
		}
		yearsToPurchase := amount(p, "purchaseYearsFromNow")
		h.homes = append(h.homes, homeLoan{
			index: i, purchase: int(math.Round(yearsToPurchase * 12)), sale: sale,
			future: yearsToPurchase > 0, rental: rental, price: amount(p, "initialValue"),
			principal: principal, rate: rate, term: term, installment: due, extra: amount(m, "extraMonthlyPayment"),
			scheduled: principal, balance: principal,
		})
	}
	return h
}

func (l *homeLoan) fundingError(month int, message string) error {
	return &validation.Error{Path: fmt.Sprintf("realEstate[%d]", l.index), Message: fmt.Sprintf("month %d: %s", month, message)}
}

func (l *homeLoan) active(month int) bool {
	return !l.rental && month > l.purchase && month <= l.sale
}

func (l *homeLoan) apply(payment float64) {
	interest := min(l.unpaidInterest, payment)
	l.unpaidInterest -= interest
	l.balance = max(0, l.balance-(payment-interest))
}

// payLoans funds all contractual installments before any voluntary extra principal.
// The wage ceiling and available spending/cash are shared across the household.
func (h *Housing) payLoans(month int, retiredShare, fundedSpending, cash, earnings float64) (cashPaid, wageRollover float64) {
	fund := func(target float64) float64 {
		working := min(earnings, target*(1-retiredShare))
		earnings -= working
		retired := min(fundedSpending, target*retiredShare)
		fundedSpending -= retired
		fromCash := min(max(0, cash-cashPaid), max(0, target-working-retired))
		cashPaid += fromCash
		return working + retired + fromCash
	}
	for i := range h.homes {
		l := &h.homes[i]
		if !l.active(month) {
			continue
		}
		l.scheduled = max(0, l.scheduled*(1+l.rate)-l.installment-l.extra)
		l.unpaidInterest += l.balance * l.rate
		owed := l.balance + l.unpaidInterest
		due := min(owed, l.installment+l.arrears)
		if month-l.purchase >= l.term {
			due = owed
		}
		paid := fund(due)
		l.apply(paid)
		l.arrears = max(0, due-paid)
		// At payoff only the unused portion of an installment is released.
		if owed <= due {
			wageRollover += max(0, l.installment-due)
		}
	}
	for i := range h.homes {
		l := &h.homes[i]
		if !l.active(month) || l.principal <= 0 {
			continue
		}
		due := min(l.extra, l.balance+l.unpaidInterest)
		l.apply(fund(due))
		if l.balance+l.unpaidInterest <= 1e-8 {
			wageRollover += max(0, l.extra-due)
		}
		if l.balance+l.unpaidInterest-l.scheduled > 1e-8 {
			l.diverged = true
		}
	}
	return cashPaid, min(wageRollover, earnings)
}

// WorkingRollovers limits automatic brokerage deposits to released mortgage
// payments supported by the entered wages. Cash-funded early payoff does not
// produce an additional wage-funded contribution before this schedule releases it.
func (h *Housing) WorkingRollovers(periods int, monthlyEarnings func(int) float64) []float64 {
	limits := make([]float64, periods+1)
	for m := 1; m <= periods; m++ {
		_, limits[m] = h.payLoans(m, 0, 0, 0, monthlyEarnings(m-1))
	}
	return limits
}

func (h *Housing) Month(month int, retiredShare, fundedSpending, cash, earnings float64) (HousingMonth, error) {
	var result HousingMonth
	result.CashPaid, _ = h.payLoans(month, retiredShare, fundedSpending, cash, earnings)
	for i := range h.homes {
		l := &h.homes[i]
		if !l.diverged || !l.active(month) {
			continue
		}
		debt := l.balance + l.unpaidInterest
		if month == l.sale {
			// The property sale already deducted the scheduled payoff.
			extra := max(0, debt-l.scheduled)
			if extra > cash-result.CashPaid+1e-8 {
				return result, l.fundingError(month, fmt.Sprintf("sale cannot settle the outstanding mortgage; %.2f USD of additional cash required", extra-(cash-result.CashPaid)))
			}
			result.CashPaid += min(extra, cash-result.CashPaid)
		} else {
			result.Loans = append(result.Loans, MortgageAdjustment{l.index, debt, l.arrears})
		}
	}
	for i := range h.homes {
		l := &h.homes[i]
		if !l.future || month != l.purchase {
			continue
		}
		if l.sale <= month {
			return result, l.fundingError(month, "future sale must follow the purchase month")
		}
		down := l.price - l.principal
		if down < 0 {
			return result, l.fundingError(month, "mortgage principal exceeds the future purchase price")
		}
		available := max(0, cash-result.CashPaid)
		if down > available+1e-8 {
			return result, l.fundingError(month, fmt.Sprintf("purchase requires %.2f USD of cash equity; %.2f USD available after spending", down, available))
		}
		result.CashPaid += min(down, available)
	}
	return result, nil
}

// PropertyCash checks the signed balance before the household cash floor is
// applied. Rental deficits and underwater sales require real cash to settle.
func PropertyCash(month int, available, propertyCash float64) (float64, error) {
	if propertyCash < 0 && available < -1e-8 {
		return 0, &validation.Error{Path: "realEstate", Message: fmt.Sprintf("month %d: property cash flows require %.2f USD of additional cash", month, -available)}
	}
	return max(0, available), nil
}
