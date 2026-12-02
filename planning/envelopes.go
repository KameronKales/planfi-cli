package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

type CategoryMove struct {
	ID     string `json:"id"`
	Date   string `json:"date"`
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
	Amount USD    `json:"amount"`
}
type CategoryEnvelope struct {
	Category string `json:"category"`
	Balance  USD    `json:"balance"`
}
type EnvelopeRequest struct {
	Date string `json:"date"`
}
type EnvelopeReport struct {
	Date              string             `json:"date"`
	Cash              USD                `json:"cash"`
	Unassigned        USD                `json:"unassigned"`
	AvailableToAssign USD                `json:"availableToAssign"`
	Categories        []CategoryEnvelope `json:"categories"`
	Moves             []CategoryMove     `json:"moves"`
}

func (h *Household) CategoryEnvelopes(ctx context.Context, q EnvelopeRequest) (EnvelopeReport, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) (EnvelopeReport, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return EnvelopeReport{}, err
		}
		return envelopeReport(ctx, p, q.Date)
	})
}

// MoveCategoryFunds reassigns existing cash after the day's postings. A durable
// move ID makes a retry safe across callers and storage backends.
func (h *Household) MoveCategoryFunds(ctx context.Context, q CategoryMove) (EnvelopeReport, error) {
	var empty EnvelopeReport
	if !budget.ValidEnvelopeID(q.ID) || q.From == q.To || q.Amount.Cents() <= 0 || q.From != "" && !budget.ValidEnvelopeID(q.From) || q.To != "" && !budget.ValidEnvelopeID(q.To) {
		return empty, contractjson.Invalid(errors.New("provide a lowercase move ID, a positive USD amount and distinct category IDs; an omitted endpoint means unassigned cash"))
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (EnvelopeReport, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		move := budget.EnvelopeMove{ID: q.ID, Date: q.Date, From: q.From, To: q.To, Cents: q.Amount.Cents()}
		for _, m := range p.EnvelopeMoves {
			if m.ID == q.ID {
				if m != move {
					return empty, fmt.Errorf("a different move already uses %q: %w", q.ID, ErrRevisionConflict)
				}
				return envelopeReport(ctx, p, q.Date)
			}
		}
		report, err := envelopeReport(ctx, p, q.Date)
		if err != nil {
			return empty, err
		}
		available := report.AvailableToAssign.Cents()
		if q.From != "" {
			available = 0
		}
		for _, e := range report.Categories {
			if q.From != "" && e.Category == q.From {
				available = e.Balance.Cents()
			}
			if q.From == "" && e.Category == q.To && e.Balance.Cents() < 0 {
				// The portion covering an existing deficit requires no new cash.
				available += min(max(0, report.Unassigned.Cents()-available), -e.Balance.Cents())
			}
		}
		if q.Amount.Cents() > available {
			return empty, contractjson.At("amount", errors.New("insufficient funds at the source after that day's postings"))
		}
		// Earlier moves can spend only money that remains available after
		// later assignments from the same source. Check each affected date once.
		checked := map[string]bool{}
		for _, m := range p.EnvelopeMoves {
			if m.Date <= q.Date || m.From != q.From || checked[m.Date] {
				continue
			}
			checked[m.Date] = true
			later, err := envelopeReport(ctx, p, m.Date)
			if err != nil {
				return empty, err
			}
			remaining := later.Unassigned.Cents()
			if q.From != "" {
				remaining = 0
				for _, e := range later.Categories {
					if e.Category == q.From {
						remaining = e.Balance.Cents()
						break
					}
				}
			}
			if q.Amount.Cents() > remaining {
				return empty, contractjson.At("amount", fmt.Errorf("a later move on %s has already assigned those funds", m.Date))
			}
		}
		if err := budget.SaveEnvelopeMove(ctx, tx, move); err != nil {
			return empty, err
		}
		p.EnvelopeMoves = append(p.EnvelopeMoves, move)
		return envelopeReport(ctx, p, q.Date)
	})
}

func envelopeReport(ctx context.Context, p budget.Plan, date string) (EnvelopeReport, error) {
	out := EnvelopeReport{Date: date, Categories: []CategoryEnvelope{}, Moves: []CategoryMove{}}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return out, contractjson.At("date", errors.New("supply YYYY-MM-DD"))
	}
	if p.Balance == nil || date < p.Balance.Date {
		return out, contractjson.At("date", errors.New("record opening cash on or before this date"))
	}
	window, err := calendarFor(ctx, p, p.Balance.Date[:7], date[:7], USD{})
	if err != nil {
		return out, err
	}
	bank := map[string][]budget.PostingAllocation{}
	for _, b := range p.BankPostings {
		bank["@bank/"+b.Key] = p.Attribution(b)
	}
	schedules := map[string]string{}
	for _, e := range p.Entries {
		schedules[e.ID] = e.Category
	}
	balances := map[string]USD{}
	change := func(id string, cents int64) error {
		v, err := addMoney(balances[id], USDFromCents(cents))
		if err == nil {
			balances[id] = v
		}
		return err
	}
	var known bool
	for _, day := range window.Days {
		if day.Date < p.Balance.Date || day.Date > date {
			continue
		}
		for _, post := range day.Postings {
			if post.Kind != "expense" && post.Kind != "refund" {
				continue
			}
			if lines, isBank := bank[post.ID]; isBank {
				for _, line := range lines {
					c := line.Cents
					if post.Kind == "expense" {
						c = -c
					}
					if err := change(line.Category, c); err != nil {
						return out, err
					}
				}
			} else if cat := schedules[post.ID]; cat != "" {
				if err := change(cat, -post.Amount.Cents()); err != nil {
					return out, err
				}
			}
		}
		if day.Date == date {
			out.Cash, known = day.Closing.Value()
		}
	}
	if !known {
		return out, contractjson.At("date", errors.New("covered household cash is unavailable on that date"))
	}
	for _, m := range p.EnvelopeMoves {
		if m.Date < p.Balance.Date || m.Date > date {
			continue
		}
		if m.From != "" {
			if err := change(m.From, -m.Cents); err != nil {
				return out, err
			}
		}
		if m.To != "" {
			if err := change(m.To, m.Cents); err != nil {
				return out, err
			}
		}
		out.Moves = append(out.Moves, CategoryMove{ID: m.ID, Date: m.Date, From: m.From, To: m.To, Amount: USDFromCents(m.Cents)})
	}
	out.Unassigned = out.Cash
	free := out.Cash
	for name, bal := range balances {
		out.Unassigned, err = addMoney(out.Unassigned, USDFromCents(-bal.Cents()))
		if err != nil {
			return out, err
		}
		if bal.Cents() > 0 {
			free, err = addMoney(free, USDFromCents(-bal.Cents()))
			if err != nil {
				return out, err
			}
		}
		out.Categories = append(out.Categories, CategoryEnvelope{Category: name, Balance: bal})
	}
	out.AvailableToAssign = USDFromCents(max(0, free.Cents()))
	slices.SortFunc(out.Categories, func(a, b CategoryEnvelope) int { return strings.Compare(a.Category, b.Category) })
	slices.SortFunc(out.Moves, func(a, b CategoryMove) int {
		if a.Date != b.Date {
			return strings.Compare(a.Date, b.Date)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}
