package budget

import (
	"context"
	"errors"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

type billOverrideInput struct {
	ID       string `json:"id" jsonschema:"Direct cash bill ID from list_plan."`
	Month    string `json:"month" jsonschema:"YYYY-MM of the scheduled occurrence before weekend adjustment."`
	Amount   *int64 `json:"amount_cents,omitempty" jsonschema:"Replacement for one occurrence, including zero to skip the amount."`
	Clear    bool   `json:"clear,omitempty" jsonschema:"Set true alone to restore the regular amount."`
	Revision string `json:"revision" jsonschema:"Current bill revision from list_plan."`
}

func (e SavedEntry) allowsOverride(month string) bool {
	m, err := date(month + "-01")
	if err != nil || e.Kind != "expense" || e.CardID != "" || e.Statement != nil {
		return false
	}
	schedule := e.Entry
	schedule.PreviousWeekday = false
	schedule.NextWeekday = false
	return len(dueDates(schedule, m, m.AddDate(0, 1, -1))) == 1
}
func (s budgetService) setBillOverride(ctx context.Context, i billOverrideInput) (receipt, error) {
	if !slug.MatchString(i.ID) {
		return receipt{}, contractjson.At("id", errors.New("provide a valid lowercase bill ID"))
	}
	if i.Revision == "" {
		return receipt{}, contractjson.At("revision", errors.New("provide the current bill revision"))
	}
	if (i.Amount == nil) != i.Clear {
		return receipt{}, contractjson.Invalid(errors.New("provide either amount or clear: true"))
	}
	if i.Amount != nil && (*i.Amount < 0 || *i.Amount > maxAmount) {
		return receipt{}, contractjson.At("amount", errors.New("bill override amount outside supported range"))
	}
	p, err := s.load(ctx)
	if err != nil {
		return receipt{}, err
	}
	for _, e := range p.Entries {
		if e.ID != i.ID {
			continue
		}
		if !e.allowsOverride(i.Month) {
			return receipt{}, contractjson.At("month", errors.New("choose a month with a scheduled direct cash bill"))
		}
		if i.Revision != e.Revision {
			return receipt{}, ErrRevisionConflict
		}
		amount, exists := e.Overrides[i.Month]
		if (i.Clear && !exists) || (exists && i.Amount != nil && *i.Amount == amount) {
			return receipt{e.ID, e.Revision}, nil
		}
		if i.Clear {
			delete(e.Overrides, i.Month)
		} else {
			if e.Overrides == nil {
				e.Overrides = map[string]int64{}
			}
			e.Overrides[i.Month] = *i.Amount
		}
		e.Revision = ""
		rev, err := s.save(ctx, e.ID, i.Revision, e)
		return receipt{e.ID, rev}, err
	}
	return receipt{}, household.ErrNotFound
}

type BillAdjustment struct {
	Month  string `json:"scheduled_month"`
	Usual  int64  `json:"usual_cents"`
	Amount int64  `json:"override_cents"`
}

func (e SavedEntry) scheduledEvent(nominal, posted time.Time) Event {
	event := Event{Date: posted.Format(time.DateOnly), ID: e.ID, Name: e.Name, Kind: e.Kind, Category: e.Category, Amount: e.Amount}
	if len(e.Overrides) > 0 {
		month := nominal.Format("2006-01")
		if v, ok := e.Overrides[month]; ok {
			event.Adjustment = &BillAdjustment{month, e.Amount, v}
			event.Amount = v
		}
	}
	return event
}
