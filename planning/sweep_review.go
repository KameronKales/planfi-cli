package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// MonthEndSweepReviewRequest configures a read-only month-end brokerage sweep
// review in PlanFi Budget. When ReserveFloor is omitted, MonthEndSweepReview
// inherits the active HouseholdMandate cashReserveFloor if one is saved.
type MonthEndSweepReviewRequest struct {
	Month         string                `json:"month"`
	ThroughDate   string                `json:"throughDate"`
	QuoteDate     string                `json:"quoteDate,omitempty"`
	AccountID     string                `json:"accountId,omitempty"`
	ReserveFloor  *USD                  `json:"reserveFloor,omitempty"`
	ShareBps      *int                  `json:"shareBps"`
	FundingSource *SurplusFundingSource `json:"fundingSource,omitempty"`
}

// MonthEndSweepClose summarizes the reviewed month's closing cash and
// reconciliation status.
type MonthEndSweepClose struct {
	Month          string                `json:"month"`
	ClosingDate    string                `json:"closingDate"`
	ClosingSource  string                `json:"closingSource"`
	ClosingCash    Balance               `json:"closingCash"`
	Reconciliation *BudgetReconciliation `json:"reconciliation,omitempty"`
}

// MonthEndSweepDestination identifies the selected taxable brokerage account or
// flags that no destination account was supplied.
type MonthEndSweepDestination struct {
	Status      string `json:"status"`
	AccountID   string `json:"accountId,omitempty"`
	AccountName string `json:"accountName,omitempty"`
}

// MonthEndSweepBreakdown details the limiting date, reserve basis, earmark
// deductions, operating cash headroom, and optional funding source cap.
type MonthEndSweepBreakdown struct {
	LimitingDate         string                    `json:"limitingDate"`
	ReserveBasis         string                    `json:"reserveBasis"`
	ReserveFloor         USD                       `json:"reserveFloor"`
	ShareBps             int                       `json:"shareBps"`
	HouseholdCash        USD                       `json:"householdCash"`
	CategoryReserve      USD                       `json:"categoryReserve"`
	CardPaymentReserve   USD                       `json:"cardPaymentReserve"`
	UnreservedCash       USD                       `json:"unreservedCash"`
	Surplus              USD                       `json:"surplus"`
	ProposedTransfer     USD                       `json:"proposedTransfer"`
	OperatingCashLimit   SurplusOperatingCashLimit `json:"operatingCashLimit"`
	FundingAccountStatus string                    `json:"fundingAccountStatus"`
	LimitingConstraint   string                    `json:"limitingConstraint"`
	FundingSource        *SurplusFundingQuote      `json:"fundingSource,omitempty"`
}

// MonthEndSweepReviewResult composes month-end closing cash, next-open-month
// quote date resolution, outstanding card statements, reserve breakdown, sweep
// readiness, and missing-input diagnostics from one read-only snapshot.
type MonthEndSweepReviewResult struct {
	Month                 string                   `json:"month"`
	Readiness             string                   `json:"readiness"`
	Close                 MonthEndSweepClose       `json:"close"`
	QuoteDate             string                   `json:"quoteDate"`
	QuoteDateReason       string                   `json:"quoteDateReason"`
	ThroughDate           string                   `json:"throughDate"`
	Destination           MonthEndSweepDestination `json:"destination"`
	FundingAccountStatus  string                   `json:"fundingAccountStatus"`
	ReserveBasis          string                   `json:"reserveBasis"`
	CashObservation       *BudgetCashEvidence      `json:"cashObservation,omitempty"`
	CashCoverage          *SurplusCashCoverage     `json:"cashCoverage,omitempty"`
	OutstandingStatements []SurplusCardInput       `json:"outstandingStatements"`
	CardInputs            []SurplusCardInput       `json:"cardInputs"`
	MissingInputs         []string                 `json:"missingInputs"`
	Breakdown             *MonthEndSweepBreakdown  `json:"breakdown,omitempty"`
	Quote                 *InvestableSurplusResult `json:"quote,omitempty"`
	MandateApplied        *MandateHydrationInfo    `json:"mandateApplied,omitempty"`
}

// MonthEndSweepReview composes month-end closing cash, automatic next-open-month
// quote date resolution, outstanding statements, reserve breakdown, and sweep
// readiness in a single read-only household snapshot. It writes nothing.
func (h *Household) MonthEndSweepReview(ctx context.Context, req MonthEndSweepReviewRequest) (MonthEndSweepReviewResult, error) {
	if _, _, err := validateMonthEndSweepReviewRequest(req); err != nil {
		return MonthEndSweepReviewResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (MonthEndSweepReviewResult, error) {
		return monthEndSweepReviewTx(ctx, tx, req)
	})
}

func validateMonthEndSweepReviewRequest(req MonthEndSweepReviewRequest) (monthStart, monthEnd string, err error) {
	start, err := time.Parse("2006-01", req.Month)
	if err != nil || len(req.Month) != 7 || start.Format("2006-01") != req.Month || start.Year() < 1900 || start.Year() > 2199 {
		return "", "", contractjson.At("month", errors.New("month must be YYYY-MM from 1900 through 2199"))
	}
	if !validBankDate(req.ThroughDate) {
		return "", "", contractjson.At("throughDate", errors.New("supply YYYY-MM-DD"))
	}
	if req.ReserveFloor != nil && req.ReserveFloor.Cents() < 0 {
		return "", "", contractjson.At("reserveFloor", errors.New("supply a nonnegative unassigned cash reserve"))
	}
	if req.ShareBps == nil || *req.ShareBps < 0 || *req.ShareBps > 10000 {
		return "", "", contractjson.At("shareBps", errors.New("supply 0 to 10000 basis points; 5000 is 50 percent"))
	}
	if req.QuoteDate != "" && !validBankDate(req.QuoteDate) {
		return "", "", contractjson.At("quoteDate", errors.New("supply YYYY-MM-DD"))
	}
	return start.Format(time.DateOnly), start.AddDate(0, 1, -1).Format(time.DateOnly), nil
}

func monthEndSweepReviewTx(ctx context.Context, tx household.Reader, req MonthEndSweepReviewRequest) (MonthEndSweepReviewResult, error) {
	var empty MonthEndSweepReviewResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if tx == nil {
		return empty, contractjson.Invalid(errors.New("household reader is required"))
	}
	monthStart, monthEnd, err := validateMonthEndSweepReviewRequest(req)
	if err != nil {
		return empty, err
	}
	effectiveReserveFloor := req.ReserveFloor
	var mandateApplied *MandateHydrationInfo
	if effectiveReserveFloor == nil {
		mandateEnv, ok, err := readActiveMandateTx(tx)
		if err != nil {
			return empty, err
		}
		if !ok {
			return empty, contractjson.At("reserveFloor", errors.New("supply a nonnegative unassigned cash reserve"))
		}
		floor := mandateEnv.Payload.CashReserveFloor
		effectiveReserveFloor = &floor
		mandateApplied = &MandateHydrationInfo{
			Revision:       mandateEnv.Revision,
			EffectiveAt:    mandateEnv.EffectiveAt,
			HydratedFields: []string{"reserveFloor"},
		}
	}

	destination := MonthEndSweepDestination{Status: "missing"}
	missingInputs := []string{}
	if req.AccountID != "" {
		account, err := readInvestmentAccount(tx, req.AccountID)
		if err != nil {
			return empty, err
		}
		if account.Account.Kind != "brokerage" {
			return empty, contractjson.At("accountId", errors.New("select a taxable brokerage account; restricted retirement contributions require a separate eligibility check"))
		}
		destination = MonthEndSweepDestination{
			Status:      "selected",
			AccountID:   req.AccountID,
			AccountName: account.Account.Name,
		}
	} else {
		missingInputs = append(missingInputs, "destination_account")
	}
	if req.FundingSource == nil {
		missingInputs = append(missingInputs, "funding_source")
	}

	p, err := budget.Records(ctx, tx)
	if err != nil {
		return empty, err
	}
	bm, err := monthlyBudget(ctx, tx, req.Month)
	if err != nil {
		return empty, err
	}

	closeInfo := MonthEndSweepClose{
		Month:          req.Month,
		ClosingDate:    monthEnd,
		ClosingSource:  bm.ClosingSource,
		ClosingCash:    bm.Closing,
		Reconciliation: bm.Reconciliation,
	}

	latestClosedMonth := ""
	for _, c := range p.Closes {
		if c.Month > latestClosedMonth {
			latestClosedMonth = c.Month
		}
	}

	var quoteDate, quoteDateReason string
	if req.QuoteDate == "" {
		if latestClosedMonth != "" && latestClosedMonth >= req.Month {
			next, err := nextOpenMonthStart(latestClosedMonth)
			if err != nil {
				return empty, contractjson.At("month", err)
			}
			quoteDate = next
			quoteDateReason = "next_open_month"
		} else {
			quoteDate = monthEnd
			quoteDateReason = "month_end"
		}
	} else {
		if latestClosedMonth != "" && req.QuoteDate[:7] <= latestClosedMonth {
			next, err := nextOpenMonthStart(latestClosedMonth)
			if err != nil {
				return empty, contractjson.At("quoteDate", errors.New("confirmed Budget months leave no open month through 2199"))
			}
			return empty, contractjson.At("quoteDate", fmt.Errorf("a confirmed Budget month requires a quote date in a later open month; earliest eligible date is %s", next))
		}
		if req.QuoteDate < monthEnd {
			return empty, contractjson.At("quoteDate", fmt.Errorf("quoteDate must be on or after the reviewed month's closing date %s", monthEnd))
		}
		quoteDate = req.QuoteDate
		quoteDateReason = "explicit"
	}

	if req.ThroughDate < quoteDate {
		return empty, contractjson.At("throughDate", fmt.Errorf("throughDate must be on or after quoteDate %s", quoteDate))
	}

	result := MonthEndSweepReviewResult{
		Month:                 req.Month,
		Close:                 closeInfo,
		QuoteDate:             quoteDate,
		QuoteDateReason:       quoteDateReason,
		ThroughDate:           req.ThroughDate,
		Destination:           destination,
		FundingAccountStatus:  "unavailable",
		ReserveBasis:          "unassigned_cash",
		OutstandingStatements: []SurplusCardInput{},
		CardInputs:            surplusCardInputs(p, quoteDate, req.ThroughDate),
		MissingInputs:         missingInputs,
		MandateApplied:        mandateApplied,
	}

	outstandingStart := quoteDate
	if closeInfo.ClosingSource != "reconciled" {
		outstandingStart = monthStart
		if p.Balance != nil && p.Balance.Date > outstandingStart {
			outstandingStart = p.Balance.Date
		}
	}
	for _, row := range surplusCardInputs(p, outstandingStart, req.ThroughDate) {
		if row.Status == "missing" || row.Status == "estimated" {
			result.OutstandingStatements = append(result.OutstandingStatements, row)
		}
	}
	slices.SortFunc(result.OutstandingStatements, func(a, b SurplusCardInput) int {
		return cmp.Or(
			cmp.Compare(a.StatementCloseDate, b.StatementCloseDate),
			cmp.Compare(a.PaymentDate, b.PaymentDate),
			cmp.Compare(a.CardID, b.CardID),
		)
	})

	if p.Balance != nil {
		obs := surplusCashObservation(p)
		result.CashObservation = &obs
	}

	if p.Balance == nil || p.Balance.Date > quoteDate {
		result.MissingInputs = append(result.MissingInputs, "opening_cash")
	} else {
		surplusReq := InvestableSurplusRequest{
			Date:          quoteDate,
			ThroughDate:   req.ThroughDate,
			AccountID:     req.AccountID,
			ReserveFloor:  effectiveReserveFloor,
			ShareBps:      req.ShareBps,
			FundingSource: req.FundingSource,
		}
		qRes, err := investableSurplusFromPlan(ctx, p, surplusReq, destination.AccountID, destination.AccountName)
		if err != nil {
			if errors.Is(err, errNoCoveredCashDate) {
				result.MissingInputs = append(result.MissingInputs, "cash_coverage")
			} else {
				return empty, err
			}
		} else {
			coverage := qRes.CashCoverage
			result.CashCoverage = &coverage
			result.FundingAccountStatus = qRes.FundingAccountStatus
			result.CardInputs = qRes.CardInputs
			result.Breakdown = &MonthEndSweepBreakdown{
				LimitingDate:         qRes.LimitingDate,
				ReserveBasis:         qRes.ReserveBasis,
				ReserveFloor:         qRes.ReserveFloor,
				ShareBps:             qRes.ShareBps,
				HouseholdCash:        qRes.HouseholdCash,
				CategoryReserve:      qRes.CategoryReserve,
				CardPaymentReserve:   qRes.CardPaymentReserve,
				UnreservedCash:       qRes.UnreservedCash,
				Surplus:              qRes.Surplus,
				ProposedTransfer:     qRes.ProposedTransfer,
				OperatingCashLimit:   qRes.OperatingCashLimit,
				FundingAccountStatus: qRes.FundingAccountStatus,
				LimitingConstraint:   qRes.LimitingConstraint,
				FundingSource:        qRes.FundingSource,
			}
			if destination.Status == "selected" {
				qCopy := qRes
				result.Quote = &qCopy
			}
		}
	}

	slices.Sort(result.MissingInputs)

	switch {
	case result.Breakdown == nil:
		result.Readiness = "incomplete"
	case result.CashCoverage == nil || result.CashCoverage.Status != "complete" || len(result.OutstandingStatements) > 0 || result.Destination.Status != "selected":
		result.Readiness = "provisional"
	default:
		result.Readiness = "ready"
	}

	return result, nil
}

func nextOpenMonthStart(month string) (string, error) {
	t, err := time.Parse("2006-01", month)
	if err != nil {
		return "", errors.New("confirmed Budget month is invalid")
	}
	next := t.AddDate(0, 1, 0)
	if next.Year() > 2199 {
		return "", errors.New("next open month exceeds supported year 2199")
	}
	return next.Format(time.DateOnly), nil
}
