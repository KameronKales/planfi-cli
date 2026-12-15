package budget

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// An allowance is keyed by its first payment month. A month-specific override
// wins for that month, then the most recently effective recurring amount resumes.
type CardAllowance struct {
	CardID   string `json:"card_id,omitempty" jsonschema:"Optional card slug. Projects this card payment until a full statement is entered. Omit for the household-wide allowance."`
	Month    string `json:"payment_month" jsonschema:"YYYY-MM when this allowance starts"`
	Amount   int64  `json:"amount_cents" jsonschema:"Ordinary card spending per payment month in USD cents. Zero turns the allowance off."`
	OneMonth bool   `json:"one_month_only,omitempty" jsonschema:"Apply only in this payment month instead of recurring from it onward"`
	Revision string `json:"revision,omitempty" jsonschema:"Current revision to edit an existing allowance for this month and scope"`
}

func (a CardAllowance) id() string {
	prefix := "@allowance/"
	if a.CardID != "" {
		prefix += "card/" + a.CardID + "/"
	}
	if a.OneMonth {
		return prefix + "once/" + a.Month
	}
	return prefix + "monthly/" + a.Month
}

func (s budgetService) setCardAllowance(ctx context.Context, a CardAllowance) (receipt, error) {
	if _, err := date(a.Month + "-01"); err != nil || a.Amount < 0 || a.Amount > maxAmount {
		return receipt{}, errors.New("provide a payment month YYYY-MM and a nonnegative allowance in the supported range")
	}
	if a.CardID != "" {
		if !slug.MatchString(a.CardID) {
			return receipt{}, errors.New("invalid card_id")
		}
		p, err := s.load(ctx)
		if err != nil {
			return receipt{}, err
		}
		if !slices.ContainsFunc(p.Cards, func(c SavedCard) bool { return c.ID == a.CardID }) {
			return receipt{}, errors.New("unknown card_id")
		}
	}
	id, previous := a.id(), a.Revision
	a.Revision = ""
	rev, err := s.save(ctx, id, previous, a)
	return receipt{id, rev}, err
}

type AllowanceUsage struct {
	Configured bool  `json:"configured"`
	Target     int64 `json:"target_cents"`
	Ordinary   int64 `json:"ordinary_statement_cents"`
	Scheduled  int64 `json:"projected_recurring_cents"`
	Remaining  int64 `json:"remaining_estimate_cents"`
}

func effectiveAllowance(p Plan, month, cardID string) *CardAllowance {
	var effective *CardAllowance
	for i := range p.Allowances {
		a := &p.Allowances[i]
		if a.CardID != cardID {
			continue
		}
		if a.OneMonth {
			if a.Month == month {
				effective = a
				break
			}
		} else if a.Month <= month && (effective == nil || a.Month > effective.Month) {
			effective = a
		}
	}
	return effective
}
func allowanceFor(p Plan, month string, payments []CardPayment) AllowanceUsage {
	var usage AllowanceUsage
	if effective := effectiveAllowance(p, month, ""); effective != nil {
		usage.Configured, usage.Target = true, effective.Amount
	}
	for _, pay := range payments {
		if pay.Entered {
			usage.Ordinary += pay.Amount - pay.Extraordinary
		} else {
			usage.Scheduled += pay.Amount
		}
	}
	usage.Remaining = max(0, usage.Target-usage.Ordinary-usage.Scheduled)
	return usage
}

// Existing purchase-dated statements represent individual planned purchases.
// An explicit split allows ordinary and exceptional spending on the same bill.
func (e SavedEntry) extraordinary() int64 {
	if e.Statement == nil {
		return 0
	}
	if e.Statement.Extra != nil {
		return *e.Statement.Extra
	}
	if e.Statement.Purchase != "" {
		return e.Amount
	}
	return 0
}

func (e SavedEntry) purchaseAmount() int64 {
	if e.Statement == nil || e.Statement.Purchase == "" {
		return 0
	}
	if e.Statement.PurchaseAmount != nil {
		return *e.Statement.PurchaseAmount
	}
	if e.Statement.Extra != nil && *e.Statement.Extra > 0 {
		return *e.Statement.Extra
	}
	return e.Amount
}

// ExtraordinaryCents returns the resolved extraordinary statement portion in cents.
func (e SavedEntry) ExtraordinaryCents() int64 { return e.extraordinary() }

// PurchaseAmountCents returns the resolved purchase-dated statement portion in cents.
func (e SavedEntry) PurchaseAmountCents() int64 { return e.purchaseAmount() }

type CardCommitment struct {
	CardID string `json:"card_id"`
	Name   string `json:"name"`
	Due    string `json:"payment_date"`
	Amount int64  `json:"amount_cents"`
}

type CashAvailability struct {
	Committed   int64            `json:"committed_to_cards_cents"`
	Unassigned  int64            `json:"unassigned_cash_cents"`
	Commitments []CardCommitment `json:"outstanding_cards"`
}

func availability(p Plan, asOf string, cash int64) CashAvailability {
	out := CashAvailability{Commitments: []CardCommitment{}}
	if len(p.Cards) == 0 {
		out.Unassigned = cash
		return out
	}
	day, _ := date(asOf)
	// A charge after this month's close can remain unpaid until two months later.
	for n := 0; n <= 2; n++ {
		cards := p.cardMonth(monthStart(day).AddDate(0, n, 0))
		for _, pay := range cards.payments {
			if asOf >= pay.Due {
				continue
			}
			amount := pay.Amount - pay.EstimateRemainder
			if asOf < pay.Close {
				var incurred int64
				for _, charge := range pay.Recurring {
					if charge.Date <= asOf {
						incurred += charge.Amount
					}
				}
				if e, ok := cards.statements[pay.CardID]; ok && e.Statement.Purchase != "" && e.Statement.Purchase <= asOf {
					// An ordinary dated purchase may already include scheduled spending.
					purchase := e.purchaseAmount()
					extra := min(purchase, e.extraordinary())
					incurred = extra + max(incurred, purchase-extra)
				}
				amount = min(pay.Amount, incurred)
			}
			if amount > 0 {
				out.Commitments = append(out.Commitments, CardCommitment{pay.CardID, pay.Name, pay.Due, amount})
				out.Committed += amount
			}
		}
	}
	out.Unassigned = cash - out.Committed
	return out
}

type closeInput struct {
	Month    string `json:"month" jsonschema:"Completed month YYYY-MM (or today if today is local month end)"`
	Actual   int64  `json:"actual_cash_cents" jsonschema:"Confirmed total household cash after all postings on the last calendar day"`
	Revision string `json:"revision,omitempty" jsonschema:"Supply current month-end revision to correct a confirmed amount"`
}
type MonthClose struct {
	Month     string `json:"month"`
	Projected int64  `json:"original_projected_cents"`
	Actual    int64  `json:"actual_cash_cents"`
	Variance  int64  `json:"variance_cents"`
	Revision  string `json:"revision,omitempty"`
}

func (p Plan) closeFor(month string) *MonthClose {
	for i := range p.Closes {
		if p.Closes[i].Month == month {
			return &p.Closes[i]
		}
	}
	return nil
}

func reconcile(p Plan, i closeInput, now time.Time) (MonthClose, error) {
	first, err := date(i.Month + "-01")
	if err != nil {
		return MonthClose{}, contractjson.At("month", err)
	}
	if i.Actual < -maxAmount || i.Actual > maxAmount {
		return MonthClose{}, contractjson.At("actual", errors.New("confirmed cash outside supported range"))
	}
	end := first.AddDate(0, 1, -1)
	if end.Format(time.DateOnly) > now.In(budgetZone).Format(time.DateOnly) {
		return MonthClose{}, contractjson.At("month", errors.New("confirm a month only on or after its last day in local time"))
	}
	prev := p.closeFor(i.Month)
	var projected int64
	if prev != nil {
		if i.Revision != prev.Revision {
			return MonthClose{}, ErrRevisionConflict
		}
		projected = prev.Projected
	} else {
		if i.Revision != "" {
			return MonthClose{}, ErrRevisionConflict
		}
		f, err := forecast(p, end)
		if err != nil {
			return MonthClose{}, err
		}
		projected = f.Ending
	}
	return MonthClose{Month: i.Month, Actual: i.Actual, Projected: projected, Variance: i.Actual - projected}, nil
}

func (s budgetService) confirmMonthEnd(ctx context.Context, i closeInput) (MonthClose, error) {
	p, err := s.load(ctx)
	if err != nil {
		return MonthClose{}, err
	}
	close, err := reconcile(p, i, time.Now())
	if err != nil {
		return MonthClose{}, err
	}
	// Capture the forecast and the new checkpoint against the very same plan.
	close.Revision, err = s.save(ctx, "@close/"+i.Month, i.Revision, close)
	return close, err
}
