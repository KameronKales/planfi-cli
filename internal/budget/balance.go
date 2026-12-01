package budget

import (
	"context"
	"errors"
	"time"

	"github.com/KameronKales/planfi-cli/internal/storage"
)

// CashObservation is the dated Budget balance selected by an Invest scenario.
type CashObservation struct {
	AsOf  string
	Kind  string
	Cents int64
}

func CashAt(tx storage.Reader, selector string, now time.Time) (CashObservation, error) {
	return cashAt(tx, selector, now, "")
}

// CashForReview selects the most recent eligible close for a dated review.
func CashForReview(tx storage.Reader, selector string, asOf time.Time) (CashObservation, error) {
	return cashAt(tx, selector, asOf, asOf.Format(time.DateOnly))
}

func cashAt(tx storage.Reader, selector string, now time.Time, cutoff string) (CashObservation, error) {
	p, err := (store{tx}).load(context.Background())
	if err != nil {
		return CashObservation{}, err
	}
	if p.Balance == nil {
		return CashObservation{}, errors.New("this Budget has no opening cash balance")
	}
	switch selector {
	case "opening":
		return CashObservation{p.Balance.Date, "opening", p.Balance.Cents}, nil
	case "latest":
		var latest string
		for _, c := range p.Closes {
			end, err := date(c.Month + "-01")
			if err != nil {
				return CashObservation{}, err
			}
			if c.Month > latest && (cutoff == "" || end.AddDate(0, 1, -1).Format(time.DateOnly) <= cutoff) {
				latest = c.Month
			}
		}
		if latest == "" {
			return CashObservation{}, errors.New("no reconciled month available; select a month or confirm a month-end in Budget")
		}
		selector = latest
	case "current":
		selector = now.In(budgetZone).Format("2006-01")
	}
	first, err := date(selector + "-01")
	if err != nil {
		return CashObservation{}, errors.New("use YYYY-MM, latest, current or opening for Budget cash")
	}
	end := first.AddDate(0, 1, -1)
	if cutoff != "" && selector == cutoff[:7] && end.Format(time.DateOnly) > cutoff {
		day, err := date(cutoff)
		if err != nil {
			return CashObservation{}, err
		}
		f, err := forecast(p, day)
		if err != nil {
			return CashObservation{}, err
		}
		return CashObservation{cutoff, "projected", f.Ending}, nil
	}
	if c := p.closeFor(selector); c != nil {
		return CashObservation{end.Format(time.DateOnly), "reconciled", c.Actual}, nil
	}
	f, err := forecast(p, end)
	if err != nil {
		return CashObservation{}, err
	}
	return CashObservation{end.Format(time.DateOnly), "projected", f.Ending}, nil
}
