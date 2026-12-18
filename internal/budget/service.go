package budget

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

type budgetService struct{ store }

type calendarInput struct {
	Month string `json:"month" jsonschema:"Calendar month, YYYY-MM"`
}
type listInput struct {
	Category string `json:"category,omitempty" jsonschema:"Optional category, e.g. credit-card"`
	Kind     string `json:"kind,omitempty" jsonschema:"Optional income or expense filter; omit to see the full plan"`
}
type saveInput struct {
	Entry
	Revision string `json:"revision,omitempty" jsonschema:"Omit to create. For an edit, send the current revision from list_plan and all desired entry fields."`
}
type balanceInput struct {
	Balance
	Revision string `json:"revision,omitempty" jsonschema:"Omit for first balance. For replacement use starting_cash.revision from list_plan."`
}
type deleteInput struct {
	ID       string `json:"id"`
	Revision string `json:"revision" jsonschema:"Current entry revision from list_plan"`
}
type forecastInput struct {
	Through string `json:"through,omitempty" jsonschema:"Inclusive YYYY-MM-DD. Use this OR months_ahead."`
	Months  *int   `json:"months_ahead,omitempty" jsonschema:"Calendar months from today in local time. Default 6. Range 0–120."`
}
type receipt struct {
	ID       string `json:"id"`
	Revision string `json:"revision,omitempty"`
}

func (s budgetService) listPlan(ctx context.Context, i listInput) (Plan, error) {
	if i.Kind != "" && i.Kind != "income" && i.Kind != "expense" {
		return Plan{}, errors.New("kind must be income or expense")
	}
	p, err := s.load(ctx)
	if i.Kind != "" || i.Category != "" {
		rows := []SavedEntry{}
		for _, e := range p.Entries {
			if (i.Kind == "" || e.Kind == i.Kind) && (i.Category == "" || i.Category == e.Category) {
				rows = append(rows, e)
			}
		}
		p.Entries = rows
	}
	return p, err
}

func (s budgetService) saveEntry(ctx context.Context, i saveInput) (receipt, error) {
	if err := i.Entry.validate(); err != nil {
		return receipt{}, contractjson.Invalid(err)
	}
	i.Entry.ObligationMeta = i.Entry.ObligationMeta.normalized()
	saved := SavedEntry{Entry: i.Entry}
	var paymentCardID string
	if i.ObligationMeta != nil {
		if id, ok := strings.CutPrefix(i.ObligationMeta.PaymentMethodRef, "card:"); ok {
			paymentCardID = id
		}
	}
	if i.CardID != "" || i.Revision != "" || paymentCardID != "" {
		p, err := s.load(ctx)
		if err != nil {
			return receipt{}, err
		}
		if i.CardID != "" && !slices.ContainsFunc(p.Cards, func(c SavedCard) bool { return c.ID == i.CardID }) {
			return receipt{}, contractjson.Invalid(errors.New("unknown card_id; list the cards or save its schedule first"))
		}
		if paymentCardID != "" && !slices.ContainsFunc(p.Cards, func(c SavedCard) bool { return c.ID == paymentCardID }) {
			return receipt{}, contractjson.At("obligationMeta", contractjson.At("paymentMethodRef", fmt.Errorf("unknown card %q in paymentMethodRef; save the card schedule first", paymentCardID)))
		}
		for _, existing := range p.Entries {
			if existing.ID != i.ID {
				continue
			}
			saved.Overrides = existing.Overrides
			for month := range saved.Overrides {
				if !saved.allowsOverride(month) {
					return receipt{}, contractjson.Invalid(errors.New("this edit removes a bill occurrence with an override; clear its override first"))
				}
			}
			break
		}
	}
	rev, err := s.save(ctx, i.ID, i.Revision, saved)
	return receipt{i.ID, rev}, err
}

func (s budgetService) setStartingCash(ctx context.Context, i balanceInput) (receipt, error) {
	if err := i.Balance.validate(); err != nil {
		return receipt{}, contractjson.Invalid(err)
	}
	p, err := s.load(ctx)
	if err != nil {
		return receipt{}, err
	}
	for _, t := range p.Transfers {
		if i.Date > t.Date {
			return receipt{}, contractjson.Invalid(errors.New("opening cash date must include each posted transfer"))
		}
	}
	for _, c := range p.Closes {
		if i.Date[:7] > c.Month {
			return receipt{}, contractjson.Invalid(errors.New("opening cash date must include each confirmed month"))
		}
	}
	rev, err := s.save(ctx, "@cash", i.Revision, i.Balance)
	return receipt{"starting_cash", rev}, err
}

func (s budgetService) removeEntry(ctx context.Context, i deleteInput) (receipt, error) {
	if !slug.MatchString(i.ID) && !statementID.MatchString(i.ID) {
		return receipt{}, contractjson.At("id", errors.New("invalid entry ID"))
	}
	if i.Revision == "" {
		return receipt{}, contractjson.At("revision", errors.New("entry revision is required"))
	}
	err := s.change(i.ID, i.Revision, nil)
	return receipt{ID: i.ID}, err
}

func (s budgetService) monthCalendar(ctx context.Context, i calendarInput) (Calendar, error) {
	p, err := s.load(ctx)
	if err != nil {
		return Calendar{}, err
	}
	out, err := calendar(p, i.Month)
	return out, err
}

func (s budgetService) forecastCash(ctx context.Context, i forecastInput) (Forecast, error) {
	if i.Through != "" && i.Months != nil {
		return Forecast{}, errors.New("choose through or months_ahead")
	}
	var end time.Time
	if i.Through != "" {
		var err error
		end, err = date(i.Through)
		if err != nil {
			return Forecast{}, err
		}
	} else {
		n := 6
		if i.Months != nil {
			n = *i.Months
		}
		if n < 0 || n > 120 {
			return Forecast{}, errors.New("months_ahead must be 0–120")
		}
		today, _ := date(time.Now().In(budgetZone).Format(time.DateOnly))
		end = shiftMonth(today, n)
	}
	p, err := s.load(ctx)
	if err != nil {
		return Forecast{}, err
	}
	f, err := forecast(p, end)
	return f, err
}

func (s budgetService) saveCard(ctx context.Context, i SavedCard) (receipt, error) {
	if err := i.Card.validate(); err != nil {
		return receipt{}, err
	}
	card := i.Card.normalized()
	rev, err := s.save(ctx, "@card/"+card.ID, i.Revision, card)
	return receipt{card.ID, rev}, err
}

func (s budgetService) saveCardStatement(ctx context.Context, i statementInput) (SavedEntry, error) {
	p, err := s.load(ctx)
	if err != nil {
		return SavedEntry{}, err
	}
	e, err := i.booked(p)
	if err != nil {
		return SavedEntry{}, err
	}
	e.Revision = ""
	e.Revision, err = s.save(ctx, e.ID, i.Revision, e)
	return e, err
}
