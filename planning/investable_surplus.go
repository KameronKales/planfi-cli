package planning

import (
	"context"
	"errors"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// InvestableSurplusRequest prices a single transfer after today's postings. The
// reserve floor is additional to earmarked categories and issuer payment reserves.
type InvestableSurplusRequest struct {
	Date          string                `json:"date"`
	ThroughDate   string                `json:"throughDate"`
	AccountID     string                `json:"accountId"`
	ReserveFloor  *USD                  `json:"reserveFloor"`
	ShareBps      *int                  `json:"shareBps"`
	FundingSource *SurplusFundingSource `json:"fundingSource,omitempty"`
}

// InvestableSurplusResult identifies the first limiting day and its cash commitments.
// ProposedTransfer rounds down to a whole cent to stay within the selected share.
type InvestableSurplusResult struct {
	Status             string               `json:"status"`
	Date               string               `json:"date"`
	ThroughDate        string               `json:"throughDate"`
	AccountID          string               `json:"accountId"`
	AccountName        string               `json:"accountName"`
	ShareBps           int                  `json:"shareBps"`
	ReserveFloor       USD                  `json:"reserveFloor"`
	LimitingDate       string               `json:"limitingDate"`
	HouseholdCash      USD                  `json:"householdCash"`
	CategoryReserve    USD                  `json:"categoryReserve"`
	CardPaymentReserve USD                  `json:"cardPaymentReserve"`
	UnreservedCash     USD                  `json:"unreservedCash"`
	Surplus            USD                  `json:"surplus"`
	ProposedTransfer   USD                  `json:"proposedTransfer"`
	FundingSource      *SurplusFundingQuote `json:"fundingSource,omitempty"`
	Readiness          string               `json:"readiness"`
	CashObservation    BudgetCashEvidence   `json:"cashObservation"`
	CashCoverage       SurplusCashCoverage  `json:"cashCoverage"`
	CardInputs         []SurplusCardInput   `json:"cardInputs"`

	ReserveBasis         string                    `json:"reserveBasis"`
	OperatingCashLimit   SurplusOperatingCashLimit `json:"operatingCashLimit"`
	FundingAccountStatus string                    `json:"fundingAccountStatus"`
	LimitingConstraint   string                    `json:"limitingConstraint"`
}

// SurplusOperatingCashLimit shows the lowest operating close in the covered
// window and its headroom above the household floor before earmarks.
type SurplusOperatingCashLimit struct {
	Date        string `json:"date"`
	ClosingCash USD    `json:"closingCash"`
	Headroom    USD    `json:"headroom"`
}

// surplusDates also captures events invisible to the operating cash calendar.
func surplusDates(p budget.Plan, start string) (map[string]bool, error) {
	// Household cash changes on a posted day. Earmarks and card obligations
	// can also change on a date with no cash event.
	dates := map[string]bool{start: true}
	for _, m := range p.EnvelopeMoves {
		dates[m.Date] = true
	}
	issuers := map[string]bool{}
	for _, row := range p.BankPostings {
		if row.CreditCard {
			issuers[row.Destination] = true
		}
		if row.CardPayment {
			issuers[row.Counterparty] = true
		}
		if row.CreditCard || row.CardPayment {
			dates[row.Date] = true
		}
	}
	// The first issuer statement can establish preexisting debt on its opening day.
	for issuer := range issuers {
		receipts, err := bankCloseHistory(p, issuer)
		if err != nil {
			return nil, err
		}
		if len(receipts) > 0 && receipts[0].Opening != nil {
			dates[receipts[0].Opening.Date] = true
		}
	}
	return dates, nil
}

var errNoCoveredCashDate = errors.New("no covered cash date in the selected period")

// InvestableSurplus computes an estimate from a single Budget and account snapshot.
// It creates no transfer, trade, receipt or change to the account statement.
func (h *Household) InvestableSurplus(ctx context.Context, q InvestableSurplusRequest) (InvestableSurplusResult, error) {
	var empty InvestableSurplusResult
	if !validBankDate(q.Date) {
		return empty, contractjson.At("date", errors.New("supply YYYY-MM-DD"))
	}
	if !validBankDate(q.ThroughDate) || q.ThroughDate < q.Date {
		return empty, contractjson.At("throughDate", errors.New("supply an inclusive horizon on or after date"))
	}
	if q.ReserveFloor == nil || q.ReserveFloor.Cents() < 0 {
		return empty, contractjson.At("reserveFloor", errors.New("supply a nonnegative unassigned cash reserve"))
	}
	if q.ShareBps == nil || *q.ShareBps < 0 || *q.ShareBps > 10000 {
		return empty, contractjson.At("shareBps", errors.New("supply 0 to 10000 basis points; 5000 is 50 percent"))
	}
	if q.AccountID == "" {
		return empty, contractjson.At("accountId", errors.New("select a taxable brokerage account ID"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (InvestableSurplusResult, error) {
		account, err := readInvestmentAccount(tx, q.AccountID)
		if err != nil {
			return empty, err
		}
		if account.Account.Kind != "brokerage" {
			return empty, contractjson.At("accountId", errors.New("select a taxable brokerage account; restricted retirement contributions require a separate eligibility check"))
		}
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		return investableSurplusFromPlan(ctx, p, q, q.AccountID, account.Account.Name)
	})
}

func investableSurplusFromPlan(ctx context.Context, p budget.Plan, q InvestableSurplusRequest, accountID, accountName string) (InvestableSurplusResult, error) {
	var empty InvestableSurplusResult
	if p.Balance == nil || p.Balance.Date > q.Date {
		return empty, contractjson.At("date", errors.New("record opening cash on or before the proposed transfer date"))
	}
	for _, close := range p.Closes {
		if close.Month >= q.Date[:7] {
			return empty, contractjson.At("date", errors.New("choose a transfer date after all closed Budget months"))
		}
	}
	// The original household-only operation projects complete calendar months.
	// With a source election, neither calendar needs days past the exact horizon.
	cutoff := ""
	if q.FundingSource != nil {
		cutoff = q.ThroughDate
	}
	window, err := calendarThrough(ctx, p, p.Balance.Date[:7], q.ThroughDate[:7], USD{}, cutoff)
	if err != nil {
		return empty, err
	}
	result := InvestableSurplusResult{Status: "quoted", Date: q.Date, ThroughDate: q.ThroughDate, AccountID: accountID, AccountName: accountName, ReserveFloor: *q.ReserveFloor, ShareBps: *q.ShareBps}
	result.CashObservation = surplusCashObservation(p)
	result.CashCoverage = SurplusCashCoverage{Status: "complete", From: q.Date}
	result.ReserveBasis = "unassigned_cash"
	result.FundingAccountStatus = "unavailable"
	result.LimitingConstraint = "household"
	dates, err := surplusDates(p, q.Date)
	if err != nil {
		return empty, err
	}
	var coverage []surplusCashDay
	var free USD
	for _, day := range window.Days {
		if day.Date < q.Date || day.Date > q.ThroughDate {
			continue
		}
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		closing, known := day.Closing.Value()
		if !known {
			if q.FundingSource != nil {
				return empty, contractjson.At("throughDate", errors.New("the saved household needs covered operating cash on every requested date, including "+day.Date))
			}
			if result.CashCoverage.FirstUncoveredDate == "" {
				result.CashCoverage.Status = "incomplete"
				result.CashCoverage.FirstUncoveredDate = day.Date
			}
			continue
		}
		result.CashCoverage.Through = day.Date
		if low := &result.OperatingCashLimit; low.Date == "" || closing.cents < low.ClosingCash.cents {
			low.Date, low.ClosingCash = day.Date, closing
		}
		if dates[day.Date] || day.Reconciliation != nil || len(day.Postings) > 0 {
			report, err := envelopeReportFromCalendar(p, day.Date, window)
			if err != nil {
				return empty, err
			}
			free, err = unreservedEnvelopeCash(report)
			if err != nil {
				return empty, err
			}
			if result.LimitingDate == "" || free.cents < result.UnreservedCash.cents {
				result.LimitingDate = day.Date
				result.HouseholdCash = report.Cash
				afterCard, err := moneyDifference(report.Cash, report.CardPaymentReserve)
				if err != nil {
					return empty, err
				}
				result.CategoryReserve, err = moneyDifference(afterCard, free)
				if err != nil {
					return empty, err
				}
				result.CardPaymentReserve = report.CardPaymentReserve
				result.UnreservedCash = free
			}
		}
		if q.FundingSource != nil {
			coverage = append(coverage, surplusCashDay{day.Date, closing, free})
		}
	}
	if result.LimitingDate == "" {
		return empty, contractjson.At("date", errNoCoveredCashDate)
	}
	result.OperatingCashLimit.Headroom = aboveFloor(result.OperatingCashLimit.ClosingCash, result.ReserveFloor)
	result.Surplus = aboveFloor(result.UnreservedCash, result.ReserveFloor)
	result.ProposedTransfer = surplusShare(result.Surplus, result.ShareBps)
	if q.FundingSource != nil {
		funding, err := quoteFundingSource(ctx, q, coverage)
		if err != nil {
			return empty, err
		}
		result.FundingSource = &funding
		result.FundingAccountStatus = "checked"
		result.LimitingConstraint = funding.LimitingConstraint
		result.ProposedTransfer = USDFromCents(min(result.ProposedTransfer.cents, funding.Available.cents))
	}
	result.CardInputs = surplusCardInputs(p, q.Date, q.ThroughDate)
	result.Readiness = surplusReadiness(result.CashCoverage, result.CardInputs)
	return result, nil
}
