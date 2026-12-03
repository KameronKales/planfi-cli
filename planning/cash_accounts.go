package planning

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// CashAccount supplies direct cash schedules and the account's own opening observation.
type CashAccount struct {
	ID           string     `json:"id"`
	OpeningCash  *DatedCash `json:"openingCash,omitempty"`
	ReserveFloor USD        `json:"reserveFloor"`
	Entries      []Entry    `json:"entries"`
}

func (a *CashAccount) UnmarshalJSON(raw []byte) error {
	type wire CashAccount
	return contractjson.Object(raw, (*wire)(a))
}

// CashTransfer is a single instruction for two opposite postings on the same date.
type CashTransfer struct {
	ID     string `json:"id"`
	Date   string `json:"date"`
	From   string `json:"from"`
	To     string `json:"to"`
	Amount USD    `json:"amount"`
}

func (t *CashTransfer) UnmarshalJSON(raw []byte) error {
	type wire CashTransfer
	return contractjson.Object(raw, (*wire)(t))
}

type AccountCashRequest struct {
	Month        string         `json:"month"`
	ThroughMonth string         `json:"throughMonth,omitempty"`
	Accounts     []CashAccount  `json:"accounts"`
	Transfers    []CashTransfer `json:"transfers,omitempty"`
}

func (q *AccountCashRequest) UnmarshalJSON(raw []byte) error {
	type wire AccountCashRequest
	return contractjson.Object(raw, (*wire)(q))
}

type HouseholdCashDay struct {
	Date      string  `json:"date"`
	NetChange USD     `json:"netChange"`
	Closing   Balance `json:"closing"`
}

type AccountCashForecast struct {
	Accounts  map[string]CashCalendar `json:"accounts"`
	Household []HouseholdCashDay      `json:"household"`
}

func atItem(field string, i int, err error) error {
	return contractjson.At(field, contractjson.At(strconv.Itoa(i), err))
}

// ProjectAccountCash forecasts end-of-day checking and savings balances without a store.
func ProjectAccountCash(ctx context.Context, q AccountCashRequest) (AccountCashForecast, error) {
	return projectAccountCashThrough(ctx, q, "")
}

func projectAccountCashThrough(ctx context.Context, q AccountCashRequest, cutoff string) (AccountCashForecast, error) {
	if err := ctx.Err(); err != nil {
		return AccountCashForecast{}, err
	}
	if len(q.Accounts) == 0 {
		return AccountCashForecast{}, contractjson.At("accounts", errors.New("provide at least one cash account"))
	}
	plans := make(map[string]*budget.Plan, len(q.Accounts))
	for i, a := range q.Accounts {
		if strings.TrimSpace(a.ID) == "" || plans[a.ID] != nil {
			return AccountCashForecast{}, atItem("accounts", i, contractjson.At("id", errors.New("provide a unique nonempty account ID")))
		}
		if a.ReserveFloor.cents < 0 {
			return AccountCashForecast{}, atItem("accounts", i, contractjson.At("reserveFloor", errors.New("reserve floor must be nonnegative")))
		}
		p, err := cashSchedule(ctx, a.OpeningCash, a.Entries)
		if ctx.Err() != nil {
			return AccountCashForecast{}, ctx.Err()
		}
		if err != nil {
			return AccountCashForecast{}, atItem("accounts", i, err)
		}
		plans[a.ID] = &p
	}
	seen := map[string]bool{}
	for i, t := range q.Transfers {
		if err := ctx.Err(); err != nil {
			return AccountCashForecast{}, err
		}
		var err error
		switch {
		case seen[t.ID]:
			err = contractjson.At("id", errors.New("duplicate transfer ID"))
		case plans[t.From] == nil:
			err = contractjson.At("from", errors.New("unknown source account"))
		case plans[t.To] == nil || t.To == t.From:
			err = contractjson.At("to", errors.New("select a different existing destination account"))
		default:
			err = budget.ScheduleCashTransfer(plans[t.From], plans[t.To], t.ID, t.Date, t.From, t.To, t.Amount.cents)
		}
		if err != nil {
			return AccountCashForecast{}, atItem("transfers", i, err)
		}
		seen[t.ID] = true
	}
	out := AccountCashForecast{Accounts: make(map[string]CashCalendar, len(q.Accounts))}
	for i, a := range q.Accounts {
		c, err := calendarThrough(ctx, *plans[a.ID], q.Month, q.ThroughMonth, a.ReserveFloor, cutoff)
		if err != nil {
			return AccountCashForecast{}, err
		}
		out.Accounts[a.ID] = c
		if i == 0 {
			out.Household = make([]HouseholdCashDay, len(c.Days))
		}
		for j, d := range c.Days {
			h := &out.Household[j]
			if i == 0 {
				*h = HouseholdCashDay{d.Date, d.NetChange, d.Closing}
				continue
			}
			h.NetChange, err = addMoney(h.NetChange, d.NetChange)
			if err != nil {
				return AccountCashForecast{}, err
			}
			if !d.Closing.known || !h.Closing.known {
				h.Closing = Balance{}
				continue
			}
			h.Closing.value, err = addMoney(h.Closing.value, d.Closing.value)
			if err != nil {
				return AccountCashForecast{}, err
			}
		}
	}
	return out, nil
}
