package budget

import (
	"cmp"
	"fmt"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"slices"
	"time"
)

// ExpenseElection selects a saved bill during an inclusive range of spending dates.
type ExpenseElection struct {
	EntryID     string `json:"entryId"`
	FromDate    string `json:"fromDate"`
	ThroughDate string `json:"throughDate"`
}
type ExpenseOccurrence struct {
	Date   string  `json:"date"`
	Amount float64 `json:"amount"` // Numeric engine USD, converted from stored whole cents.
}
type ExpenseSource struct {
	ExpenseElection
	Name        string              `json:"name"`
	Revision    string              `json:"revision"`
	Occurrences []ExpenseOccurrence `json:"occurrences"`
}

var ErrExpenseSource = fmt.Errorf("%w: linked Budget expense unavailable", contractjson.ErrInvalidInput)

// ExpenseSource resolves spending by occurrence. A matched bank purchase replaces
// its scheduled occurrence even when corrected to another date. Card payment and
// transfer legs never create another purchase.
func (p Plan) ExpenseSource(link ExpenseElection) (ExpenseSource, error) {
	var entry *SavedEntry
	for i := range p.Entries {
		if p.Entries[i].ID == link.EntryID {
			entry = &p.Entries[i]
			break
		}
	}
	if entry == nil || entry.Kind != "expense" || entry.Statement != nil || entry.Frequency == "once" {
		return ExpenseSource{}, fmt.Errorf("%w: %q must be a saved recurring expense", ErrExpenseSource, link.EntryID)
	}
	result := ExpenseSource{ExpenseElection: link, Name: entry.Name, Revision: entry.Revision, Occurrences: []ExpenseOccurrence{}}
	add := func(day string, cents int64) {
		if day >= link.FromDate && day <= link.ThroughDate {
			result.Occurrences = append(result.Occurrences, ExpenseOccurrence{day, float64(cents) / 100})
		}
	}
	matched := map[string]bool{}
	for _, b := range p.BankPostings {
		if b.CrossAccountLink != nil || b.Schedule != entry.ID {
			continue
		}
		matched[b.MatchedDate()] = true
		if !b.Deleted && !b.CardPayment && b.TransferID == "" && b.NativeTransferID == "" && b.Cents < 0 {
			add(b.Date, -b.Cents)
		}
	}
	lo, err := date(link.FromDate)
	if err != nil {
		return ExpenseSource{}, err
	}
	hi, err := date(link.ThroughDate)
	if err != nil {
		return ExpenseSource{}, err
	}
	eachOccurrence(entry.Entry, lo, hi, func(nominal, posted time.Time) {
		e := entry.scheduledEvent(nominal, posted)
		if !matched[e.Date] {
			add(e.Date, e.Amount)
		}
	})
	slices.SortStableFunc(result.Occurrences, func(a, b ExpenseOccurrence) int { return cmp.Compare(a.Date, b.Date) })
	return result, nil
}
