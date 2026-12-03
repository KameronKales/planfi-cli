package projection

import (
	"fmt"
	"math"
	"math/big"
	"strconv"

	"github.com/KameronKales/planfi-cli/internal/jsmath"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

// RestrictedEscrow totals lender-held assets without adding them to liquid
// balances or making them available to fund retirement spending.
func RestrictedEscrow(debts []any) (float64, bool) {
	var total float64
	observed := false
	for _, item := range debts {
		debt, _ := item.(map[string]any)
		if balance, ok := debt["restrictedEscrow"].(float64); ok {
			total += balance
			observed = true
		}
	}
	return total, observed
}

// HouseholdLoans settles owner-occupied mortgages and consumer debts against
// the same monthly funds, then posts any cash needed for a property closing.
type HouseholdLoans struct {
	homes []homeLoan
	debts []installmentDebt
}

type homeLoan struct {
	index, purchase, sale, term                 int
	rental, future                              bool
	price, principal, rate, installment, extra  float64
	scheduled, balance, unpaidInterest, arrears float64
	diverged                                    bool
	insurance                                   *mortgageInsurance
}

type MortgageAdjustment struct {
	Index            int
	Balance, Arrears float64
}
type HousingMonth struct {
	CashPaid                                                        float64
	DebtBalance, DebtArrears, DebtPaid, DebtExtraPaid, DebtInterest float64
	Loans                                                           []MortgageAdjustment
	Insurance                                                       []any
	UnpaidInsurance                                                 float64
}

func NewHouseholdLoans(properties, debts []any) *HouseholdLoans {
	h := &HouseholdLoans{}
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
			scheduled: principal, balance: principal, insurance: newMortgageInsurance(m, principal),
		})
	}
	for _, item := range debts {
		d, _ := item.(map[string]any)
		if balance := amount(d, "balance"); balance > 0 {
			h.debts = append(h.debts, installmentDebt{balance: debtMoney(balance), monthlyRate: decimalMonthlyRate(amount(d, "rate")), minimum: debtMoney(amount(d, "minPayment")), extra: debtMoney(amount(d, "extraPayment"))})
		}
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

func debtMoney(n float64) float64 { return math.Round(n*100) / 100 }

// A fractional income allocation can cover only whole cents of consumer debt.
func fundedDebtMoney(n float64) float64 { return math.Floor(n*100+1e-9) / 100 }

type installmentDebt struct {
	balance, minimum, extra, arrears float64
	monthlyRate                      *big.Rat
}

func decimalMonthlyRate(annualRate float64) *big.Rat {
	rate, _ := new(big.Rat).SetString(strconv.FormatFloat(annualRate, 'g', -1, 64))
	return rate.Quo(rate, big.NewRat(12, 1))
}

// Interest is posted in cents. Use the decimal APR to distinguish $0.015
// from a binary approximation just below the half-cent rounding boundary.
func (d installmentDebt) interest() float64 {
	if d.balance == 0 || d.monthlyRate.Sign() == 0 {
		return 0
	}
	cents := new(big.Rat).SetFloat64(math.Round(d.balance * 100))
	cents.Mul(cents, d.monthlyRate)
	cents.Add(cents, big.NewRat(1, 2))
	rounded := new(big.Int).Quo(cents.Num(), cents.Denom())
	dollars, _ := new(big.Rat).SetFrac(rounded, big.NewInt(100)).Float64()
	return dollars
}

type LoanPayments struct {
	HomeRollover, DebtRollover, BrokeragePayment float64
	cashPaid, debtPaid, debtExtra, interest      float64
}

func (h *HouseholdLoans) payLoans(month int, retiredShare, fundedSpending, cash, earnings, broker float64) LoanPayments {
	var payments LoanPayments
	fund := func(target float64, postCents bool) float64 {
		working := min(earnings, target*(1-retiredShare))
		retired := min(fundedSpending, target*retiredShare)
		availableCash := max(0, cash-payments.cashPaid)
		paid := min(target, working+retired+availableCash)
		if postCents {
			paid = fundedDebtMoney(paid)
		}
		working = min(working, paid)
		retired = min(retired, max(0, paid-working))
		earnings -= working
		fundedSpending -= retired
		payments.cashPaid += max(0, paid-working-retired)
		return paid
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
		paid := fund(due, false)
		if p := l.insurance; p != nil {
			p.installmentPaid, p.extraPaid = paid, 0
			if owed < 0.005 && p.ended == "" {
				p.ended = "paid_off"
			}
		}
		l.apply(paid)
		l.arrears = max(0, due-paid)
		if owed <= due {
			payments.HomeRollover += max(0, l.installment-due)
		}
	}
	// Premiums consume available funds alongside minimum debt payments.
	for i := range h.homes {
		l := &h.homes[i]
		if p := l.insurance; p != nil && l.active(month) {
			p.settle(l, month-l.purchase, fund)
		}
	}
	// Each obligation gets its minimum before any receives elective principal.
	for i := range h.debts {
		d := &h.debts[i]
		interest := d.interest()
		payments.interest += interest
		d.balance = debtMoney(d.balance + interest)
		due := min(d.balance, d.minimum+d.arrears)
		paid := fund(due, true)
		d.balance = debtMoney(d.balance - paid)
		d.arrears = debtMoney(max(0, due-paid))
		payments.debtPaid += paid
		if d.balance <= 1e-8 {
			payments.DebtRollover += max(0, d.minimum-due)
		}
	}
	for i := range h.homes {
		l := &h.homes[i]
		if !l.active(month) || l.principal <= 0 {
			continue
		}
		due := min(l.extra, l.balance+l.unpaidInterest)
		extra := fund(due, false)
		l.apply(extra)
		if p := l.insurance; p != nil {
			p.extraPaid = extra
			if p.eligible == 0 && p.atThreshold(l.balance, 80) {
				p.eligible = month - l.purchase
			}
			if l.balance+l.unpaidInterest < 0.005 && p.ended == "" {
				p.ended = "paid_off"
			}
		}
		if l.balance+l.unpaidInterest <= 1e-8 {
			payments.HomeRollover += max(0, l.extra-due)
		}
		if l.balance+l.unpaidInterest-l.scheduled > 1e-8 {
			l.diverged = true
		}
	}
	for i := range h.debts {
		d := &h.debts[i]
		due := min(d.balance, d.extra)
		// While working, voluntary payments may divert available investments.
		// Retired household members pay from already funded spending or cash.
		invested := min(broker-payments.BrokeragePayment, due*(1-retiredShare))
		retired := min(fundedSpending, due*retiredShare)
		paid := fundedDebtMoney(min(due, invested+retired+max(0, cash-payments.cashPaid)))
		invested = min(invested, paid)
		retired = min(retired, max(0, paid-invested))
		payments.BrokeragePayment += invested
		fundedSpending -= retired
		payments.cashPaid += max(0, paid-invested-retired)
		d.balance = debtMoney(max(0, d.balance-paid))
		catchup := min(d.arrears, paid)
		d.arrears -= catchup
		payments.debtPaid += paid
		payments.debtExtra += paid - catchup
	}
	payments.HomeRollover = min(earnings, payments.HomeRollover*(1-retiredShare))
	payments.DebtRollover = min(earnings-payments.HomeRollover, payments.DebtRollover*(1-retiredShare))
	return payments
}

// WorkingPayments generates a conservative savings schedule without assuming
// retirement income or cash will later be available. Brokerage is an actual
// available balance, so a selected extra cannot create an unfunded withdrawal.
func (h *HouseholdLoans) WorkingPayments(month int, retiredShare, earnings, brokerage float64) LoanPayments {
	return h.payLoans(month, retiredShare, 0, 0, earnings, max(0, brokerage))
}

// WorkingRollovers limits automatic brokerage deposits to released mortgage
// payments supported by the entered wages. Cash-funded early payoff does not
// produce an additional wage-funded contribution before this schedule releases it.
func (h *HouseholdLoans) WorkingRollovers(periods int, monthlyEarnings func(int) float64) []float64 {
	limits := make([]float64, periods+1)
	for m := 1; m <= periods; m++ {
		limits[m] = h.WorkingPayments(m, 0, monthlyEarnings(m-1), 0).HomeRollover
	}
	return limits
}

func (h *HouseholdLoans) Month(month int, retiredShare, fundedSpending, cash, earnings, brokeragePayment float64) (HousingMonth, error) {
	var result HousingMonth
	if month > 0 {
		p := h.payLoans(month, retiredShare, fundedSpending, cash, earnings, brokeragePayment)
		// A cash-funded earlier payoff can leave part of the working
		// savings diversion unused. Return it to the household exactly once.
		result.CashPaid = p.cashPaid - (brokeragePayment - p.BrokeragePayment)
		result.DebtPaid, result.DebtExtraPaid, result.DebtInterest = p.debtPaid, p.debtExtra, p.interest
	}
	for _, d := range h.debts {
		result.DebtBalance += d.balance
		result.DebtArrears += d.arrears
	}
	for i := range h.homes {
		l := &h.homes[i]
		if p := l.insurance; p != nil && month >= l.purchase && month <= l.sale {
			if l.principal == 0 {
				p.ended = "paid_off"
			}
			n := month - l.purchase
			if p.approved == n && n > 0 && (p.eligible == 0 || l.arrears >= 0.005 || p.arrears >= 0.005 || p.ended == "") {
				return result, l.fundingError(month, "confirmed first unbilled payment requires current payments and prior or scheduled 80% eligibility; review the servicer effective installment")
			}
			result.Insurance = append(result.Insurance, p.receipt(l, n))
			result.UnpaidInsurance += p.arrears
			if month == l.sale && p.arrears > 0 {
				return result, l.fundingError(month, "sale with outstanding mortgage insurance requires a confirmed settlement")
			}
		}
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
