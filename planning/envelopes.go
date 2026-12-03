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
	CardPaymentReserve USD                `json:"cardPaymentReserve"`
	Date               string             `json:"date"`
	Cash               USD                `json:"cash"`
	Unassigned         USD                `json:"unassigned"`
	AvailableToAssign  USD                `json:"availableToAssign"`
	Categories         []CategoryEnvelope `json:"categories"`
	Moves              []CategoryMove     `json:"moves"`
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
		available := report.assignmentCapacity(q.From, q.To)
		if q.Amount.Cents() > available {
			return empty, contractjson.At("amount", errors.New("insufficient funds at the source after that day's postings"))
		}
		limit, limitingDate, err := laterAssignmentLimit(ctx, p, q.Date, q.From, available)
		if err != nil {
			return empty, err
		}
		if q.Amount.Cents() > limit {
			return empty, contractjson.At("amount", fmt.Errorf("a later move on %s has already assigned those funds", limitingDate))
		}
		if err := budget.SaveEnvelopeMove(ctx, tx, move); err != nil {
			return empty, err
		}
		p.EnvelopeMoves = append(p.EnvelopeMoves, move)
		return envelopeReport(ctx, p, q.Date)
	})
}

func (r EnvelopeReport) categoryBalance(category string) USD {
	for _, entry := range r.Categories {
		if entry.Category == category {
			return entry.Balance
		}
	}
	return USD{}
}

// assignmentCapacity uses the same dated cash and deficit policy for a quote and a move.
func (r EnvelopeReport) assignmentCapacity(from, to string) int64 {
	if from != "" {
		return r.categoryBalance(from).Cents()
	}
	free := r.AvailableToAssign.Cents()
	balance := r.categoryBalance(to).Cents()
	if balance < 0 && r.Unassigned.Cents() > free {
		// Covering an existing deficit can reassign cash up to the unassigned total.
		extra := r.Unassigned.Cents() - free
		if balance > -extra {
			extra = -balance
		}
		return free + extra
	}
	return free
}

// A backdated assignment cannot consume cash committed to an existing later move.
func laterAssignmentLimit(ctx context.Context, p budget.Plan, date, from string, available int64) (int64, string, error) {
	var limitingDate string
	checked := map[string]bool{}
	for _, move := range p.EnvelopeMoves {
		if move.Date <= date || move.From != from || checked[move.Date] {
			continue
		}
		checked[move.Date] = true
		later, err := envelopeReport(ctx, p, move.Date)
		if err != nil {
			return 0, "", err
		}
		remaining := later.Unassigned.Cents()
		if from != "" {
			remaining = later.categoryBalance(from).Cents()
		}
		if remaining < available {
			available, limitingDate = remaining, move.Date
		}
	}
	return max(0, available), limitingDate, nil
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
	return envelopeReportFromCalendar(p, date, window)
}

// Reuse one household projection when comparing envelope balances on several dates.
func envelopeReportFromCalendar(p budget.Plan, date string, window CashCalendar) (EnvelopeReport, error) {
	out := EnvelopeReport{Date: date, Categories: []CategoryEnvelope{}, Moves: []CategoryMove{}}
	var err error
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
	out.CardPaymentReserve, err = reserveCardPayments(p, date, change)
	if err != nil {
		return out, err
	}
	out.Unassigned, err = moneyDifference(out.Cash, out.CardPaymentReserve)
	if err != nil {
		return out, err
	}
	for name, bal := range balances {
		out.Unassigned, err = addMoney(out.Unassigned, USDFromCents(-bal.Cents()))
		if err != nil {
			return out, err
		}
		out.Categories = append(out.Categories, CategoryEnvelope{Category: name, Balance: bal})
	}
	free, err := unreservedEnvelopeCash(out)
	if err != nil {
		return out, err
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

// Negative category balances cannot finance new allocations. Positive category
// balances and issuer payment reserves are separate claims on operating cash.
func unreservedEnvelopeCash(r EnvelopeReport) (USD, error) {
	free, err := moneyDifference(r.Cash, r.CardPaymentReserve)
	if err != nil {
		return USD{}, err
	}
	for _, c := range r.Categories {
		if c.Balance.Cents() > 0 {
			free, err = moneyDifference(free, c.Balance)
			if err != nil {
				return USD{}, err
			}
		}
	}
	return free, nil
}

// reserveCardPayments reserves cash for posted card charges until the payment
// actually leaves checking. An issuer's payment credit may clear on another day.
func reserveCardPayments(p budget.Plan, date string, change func(string, int64) error) (USD, error) {
	cards := map[string]USD{}
	starts := map[string]string{}
	for _, b := range p.BankPostings {
		id := b.Destination
		if !b.CreditCard {
			if !b.CardPayment {
				continue
			}
			id = b.Counterparty
		}
		if _, ok := cards[id]; ok {
			continue
		}
		cards[id] = USD{}
		history, err := bankCloseHistory(p, id)
		if err != nil {
			return USD{}, err
		}
		if len(history) > 0 && history[0].Opening != nil && history[0].Opening.Date <= date {
			// Opening is the signed account balance before the first date's transactions.
			starts[id] = history[0].Opening.Date
			cards[id], err = moneyDifference(USD{}, history[0].Opening.Amount)
			if err != nil {
				return USD{}, err
			}
		}
	}
	for _, b := range p.BankPostings {
		if b.Deleted || b.Date > date {
			continue
		}
		id := b.Destination
		delta := int64(0)
		switch {
		case b.CreditCard && b.TransferID == "":
			delta = -b.Cents
			if b.Date >= p.Balance.Date {
				for _, line := range p.Attribution(b) {
					amount := line.Cents
					if b.Cents < 0 {
						amount = -amount
					}
					if err := change(line.Category, amount); err != nil {
						return USD{}, err
					}
				}
			}
		case !b.CreditCard && b.CardPayment:
			id = b.Counterparty
			delta = b.Cents
		default:
			continue
		}
		if b.Date < starts[id] {
			continue
		}
		updated, err := addMoney(cards[id], USDFromCents(delta))
		if err != nil {
			return USD{}, err
		}
		cards[id] = updated
	}
	var total USD
	for _, balance := range cards {
		if balance.Cents() > 0 {
			var err error
			total, err = addMoney(total, balance)
			if err != nil {
				return USD{}, err
			}
		}
	}
	return total, nil
}
