package planning

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// SurplusFundingSource assigns the saved household's operating cash and schedules
// to individual accounts. AccountID names the account the transfer would debit.
type SurplusFundingSource struct {
	AccountID      string         `json:"accountId"`
	Accounts       []CashAccount  `json:"accounts"`
	Transfers      []CashTransfer `json:"transfers,omitempty"`
	TargetTransfer *USD           `json:"targetTransfer,omitempty"`
}

func (s *SurplusFundingSource) UnmarshalJSON(raw []byte) error {
	type wire SurplusFundingSource
	return contractjson.Object(raw, (*wire)(s))
}

// SurplusTargetWindow concerns one alternative transfer, after that day's
// postings. A feasible date preserves both constraints through the requested horizon.
type SurplusTargetWindow struct {
	Amount                USD    `json:"amount"`
	Status                string `json:"status"` // feasible or not_feasible
	EarliestDate          string `json:"earliestDate,omitempty"`
	Capacity              *USD   `json:"capacity,omitempty"`
	HouseholdLimitingDate string `json:"householdLimitingDate,omitempty"`
	SourceLimitingDate    string `json:"sourceLimitingDate,omitempty"`
	LimitingConstraint    string `json:"limitingConstraint,omitempty"`
}

// SurplusFundingQuote reports the two independent limits on the start date.
// LimitingDate is the earliest lowest source-account close within the horizon.
type SurplusFundingQuote struct {
	AccountID          string               `json:"accountId"`
	ReserveFloor       USD                  `json:"reserveFloor"`
	LimitingDate       string               `json:"limitingDate"`
	ClosingCash        USD                  `json:"closingCash"`
	Available          USD                  `json:"available"`
	HouseholdShare     USD                  `json:"householdShare"`
	LimitingConstraint string               `json:"limitingConstraint"` // household, source or both
	Target             *SurplusTargetWindow `json:"target,omitempty"`
}

type surplusCashDay struct {
	date       string
	closing    USD
	unreserved USD
}

// Both floors and positive headroom are nonnegative, so subtraction cannot overflow.
func aboveFloor(cash, floor USD) USD {
	if cash.cents <= floor.cents {
		return USD{}
	}
	return USDFromCents(cash.cents - floor.cents)
}

func surplusShare(cash USD, basisPoints int) USD {
	// Floor to whole cents without overflowing the product at large balances.
	bps := int64(basisPoints)
	return USDFromCents(cash.cents/10000*bps + cash.cents%10000*bps/10000)
}

func quoteFundingSource(ctx context.Context, q InvestableSurplusRequest, household []surplusCashDay) (SurplusFundingQuote, error) {
	var quote SurplusFundingQuote
	source := q.FundingSource
	invalid := func(field string, err error) error {
		return contractjson.At("fundingSource", contractjson.At(field, err))
	}
	if strings.TrimSpace(source.AccountID) == "" || source.AccountID == q.AccountID {
		return quote, invalid("accountId", errors.New("select a funding cash account distinct from the receiving brokerage"))
	}
	if source.TargetTransfer != nil && source.TargetTransfer.cents <= 0 {
		return quote, invalid("targetTransfer", errors.New("supply a positive one-time target transfer"))
	}
	found := false
	for i, account := range source.Accounts {
		if account.ID == q.AccountID {
			return quote, contractjson.At("fundingSource", atItem("accounts", i, contractjson.At("id", errors.New("exclude the receiving brokerage from operating cash"))))
		}
		if account.ID == source.AccountID {
			found = true
		}
		if account.OpeningCash == nil || account.OpeningCash.Date > q.Date {
			return quote, contractjson.At("fundingSource", atItem("accounts", i, contractjson.At("openingCash", fmt.Errorf("record opening cash for %q on or before %s, including a known zero", account.ID, q.Date))))
		}
	}
	if !found {
		return quote, invalid("accountId", errors.New("select an existing funding cash account in accounts"))
	}
	projected, err := projectAccountCashThrough(ctx, AccountCashRequest{
		Month: q.Date[:7], ThroughMonth: q.ThroughDate[:7], Accounts: source.Accounts, Transfers: source.Transfers,
	}, q.ThroughDate)
	if err != nil {
		if ctx.Err() != nil {
			return quote, ctx.Err()
		}
		return quote, contractjson.At("fundingSource", err)
	}
	first := len(projected.Household) - len(household)
	if first < 0 || len(household) == 0 {
		return quote, invalid("accounts", errors.New("supply account coverage across the inclusive household quote window"))
	}
	selected := projected.Accounts[source.AccountID]
	// Validate in chronological order to report the first date that needs attention.
	for i, h := range household {
		if err := ctx.Err(); err != nil {
			return quote, err
		}
		total := projected.Household[first+i]
		cash, known := total.Closing.Value()
		if !known || total.Date != h.date || selected.Days[first+i].SpendingCapacity == nil {
			return quote, invalid("accounts", fmt.Errorf("all operating accounts need covered daily closes on %s", h.date))
		}
		if cash != h.closing {
			return quote, invalid("accounts", fmt.Errorf("on %s the operating accounts close at %s, but saved household cash closes at %s; reconcile their observations and schedules", h.date, cash.String(), h.closing.String()))
		}
	}
	quote.AccountID, quote.ReserveFloor = source.AccountID, selected.ReserveFloor
	today := selected.Days[first].SpendingCapacity
	quote.Available, quote.LimitingDate = today.Amount, today.LimitingDate
	if source.TargetTransfer != nil {
		quote.Target = &SurplusTargetWindow{Amount: *source.TargetTransfer, Status: "not_feasible"}
	}
	// Reuse the account calendar’s suffix minimum on each day. One reverse
	// pass finds the household suffix minima after earmarks and the elected share.
	var lowestFree, targetCapacity USD
	var householdLowDate string
	for i := len(household) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return quote, err
		}
		h := household[i]
		sourceDay := selected.Days[first+i]
		cap := sourceDay.SpendingCapacity
		if h.date == quote.LimitingDate {
			quote.ClosingCash, _ = sourceDay.Closing.Value()
		}
		if householdLowDate == "" || h.unreserved.cents <= lowestFree.cents {
			lowestFree, householdLowDate = h.unreserved, h.date
		}
		quote.HouseholdShare = surplusShare(aboveFloor(lowestFree, *q.ReserveFloor), *q.ShareBps)
		switch {
		case cap.Amount.cents < quote.HouseholdShare.cents:
			quote.LimitingConstraint = "source"
		case cap.Amount.cents > quote.HouseholdShare.cents:
			quote.LimitingConstraint = "household"
		default:
			quote.LimitingConstraint = "both"
		}
		capacity := USDFromCents(min(quote.HouseholdShare.cents, cap.Amount.cents))
		if target := quote.Target; target != nil && target.Amount.cents <= capacity.cents {
			target.Status, target.EarliestDate = "feasible", h.date
			targetCapacity = capacity
			target.Capacity = &targetCapacity
			target.HouseholdLimitingDate, target.SourceLimitingDate = householdLowDate, cap.LimitingDate
			target.LimitingConstraint = quote.LimitingConstraint
		}
	}
	return quote, nil
}
