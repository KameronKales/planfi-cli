package budget

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
)

type overviewInput struct {
	Month string `json:"month,omitempty" jsonschema:"YYYY-MM. Defaults to the current local planning month."`
}
type MonthlyLine struct {
	Adjustments []BillAdjustment `json:"bill_adjustments,omitempty"`
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Amount      int64            `json:"amount_cents"`
	Count       int              `json:"occurrences"`
}
type MonthPosition struct {
	Availability *CashAvailability `json:"cash_availability,omitempty"`
	Check        *MonthClose       `json:"month_end_check,omitempty"`
	CashFlow
	Month   string `json:"month"`
	From    string `json:"from"`
	Through string `json:"through"`
	Opening *int64 `json:"opening_cents"`
	Closing *int64 `json:"closing_cents"`
}
type MonthSummary struct {
	CalendarFlow     CashFlow        `json:"-"`
	Explanation      CashExplanation `json:"cash_explanation"`
	AllowanceExpense int64           `json:"allowance_expense_cents"`
	MonthPosition
	Allowance     AllowanceUsage `json:"card_allowance"`
	Bills         []MonthlyLine  `json:"bills"`
	BillTotal     int64          `json:"bill_total_cents"`
	IncomeSources []MonthlyLine  `json:"income_sources"`
	Cards         []CardPayment  `json:"card_payments"`
	CardTotal     int64          `json:"card_total_cents"`
}
type MonthlyOverview struct {
	Previous      *MonthComparison `json:"previous_month_comparison,omitempty"`
	HistoryCursor int64            `json:"history_cursor" jsonschema:"Use as after_sequence with forecast_history to explain subsequent changes to this forecast."`
	MonthSummary
	Outlook []MonthPosition `json:"outlook"`
}
type YearCalendar struct {
	CashFlow
	First   string         `json:"first_month"`
	Last    string         `json:"last_month"`
	Opening *int64         `json:"opening_cents"`
	Closing *int64         `json:"closing_cents"`
	Months  []MonthSummary `json:"months"`
}

var budgetZone = time.Local

func (s budgetService) monthlyOverview(ctx context.Context, i overviewInput) (MonthlyOverview, error) {
	p, err := s.load(ctx)
	if err != nil {
		return MonthlyOverview{}, err
	}
	return monthlyOverview(p, i.Month, time.Now())
}

func groupedLines(events []Event, kind string) []MonthlyLine {
	lines := map[string]MonthlyLine{}
	for _, e := range events {
		if e.Kind != kind || e.ID == estimateID || statementID.MatchString(e.ID) {
			continue
		}
		l := lines[e.ID]
		l.ID = e.ID
		l.Name = e.Name
		if e.Adjustment != nil {
			l.Adjustments = append(l.Adjustments, *e.Adjustment)
		}
		l.Count++
		l.Amount += e.Amount
		lines[e.ID] = l
	}
	out := make([]MonthlyLine, 0, len(lines))
	for _, l := range lines {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Amount != out[j].Amount {
			return out[i].Amount > out[j].Amount
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func monthSummaries(p Plan, selection string, today time.Time, count int) ([]MonthSummary, error) {
	if selection == "" {
		selection = today.In(budgetZone).Format("2006-01")
		current, _ := date(selection + "-01")
		next := current.AddDate(0, 1, 0)
		// Start on the next month when the current plan has no activity left in its opening month.
		if p.Balance != nil && strings.HasPrefix(p.Balance.Date, selection+"-") {
			start, err := date(p.Balance.Date)
			if err != nil {
				return nil, err
			}
			if len(calendarRange(p, start, next.AddDate(0, 0, -1)).Events) == 0 && len(calendarRange(p, next, next.AddDate(0, 1, -1)).Events) > 0 {
				selection = next.Format("2006-01")
			}
		}
	}
	first, err := date(selection + "-01")
	if err != nil {
		return nil, errors.New("month must be YYYY-MM from 1900 through 2199")
	}
	var opening, horizon time.Time
	positions := map[string]Month{}
	if p.Balance != nil {
		opening, err = date(p.Balance.Date)
		if err != nil {
			return nil, err
		}
		horizon = shiftMonth(opening, 120)
		end := first.AddDate(0, count, -1)
		if end.After(horizon) {
			end = horizon
		}
		if !end.Before(opening) && !first.After(horizon) {
			f, err := forecast(p, end)
			if err != nil {
				return nil, err
			}
			for _, m := range f.Months {
				positions[m.Month] = m
			}
		}
	}
	out := make([]MonthSummary, 0, count)
	for n := 0; n < count; n++ {
		lo := first.AddDate(0, n, 0)
		if lo.Year() > 2199 {
			break
		}
		hi := lo.AddDate(0, 1, -1)
		key := lo.Format("2006-01")
		m, covered := positions[key]
		if covered {
			if lo.Before(opening) {
				lo = opening
			}
			if hi.After(horizon) {
				hi = horizon
			}
		}
		pos := MonthPosition{Month: key, From: lo.Format(time.DateOnly), Through: hi.Format(time.DateOnly)}
		if covered {
			pos.Availability = &m.CashAvailability
			pos.Check = m.Check
			pos.Opening = &m.Opening
			pos.Closing = &m.Closing
		}
		activity := calendarRange(p, lo, hi)
		pos.CashFlow = activity.CashFlow
		calendarFlow := activity.CashFlow
		if lo.Day() != 1 || hi.AddDate(0, 0, 1).Day() != 1 {
			start := monthStart(lo)
			calendarFlow = calendarRange(p, start, start.AddDate(0, 1, -1)).CashFlow
		}
		summary := MonthSummary{CalendarFlow: calendarFlow, MonthPosition: pos, Bills: groupedLines(activity.Events, "expense"), IncomeSources: groupedLines(activity.Events, "income"), Cards: activity.CardPayments, CardTotal: activity.CardTotal, Allowance: activity.Allowance}
		for _, bill := range summary.Bills {
			summary.BillTotal += bill.Amount
		}
		summary.AllowanceExpense = summary.Expenses - summary.BillTotal - summary.CardTotal
		summary.Explanation = explainCash(summary)
		out = append(out, summary)
	}
	return out, nil
}

func monthlyOverview(p Plan, selection string, today time.Time) (MonthlyOverview, error) {
	months, err := monthSummaries(p, selection, today, 6)
	if err != nil {
		return MonthlyOverview{}, err
	}
	out := MonthlyOverview{MonthSummary: months[0], HistoryCursor: p.cursor}
	if prior := adjacentMonth(out.Month, -1); prior != "" {
		before, err := monthSummaries(p, prior, today, 1)
		if err != nil {
			return MonthlyOverview{}, err
		}
		comparison := compareSummaries(before[0], out.MonthSummary)
		out.Previous = &comparison
	}
	for _, month := range months {
		out.Outlook = append(out.Outlook, month.MonthPosition)
	}
	return out, nil
}

func yearCalendar(p Plan, selection string, today time.Time) (YearCalendar, error) {
	months, err := monthSummaries(p, selection, today, 12)
	if err != nil {
		return YearCalendar{}, err
	}
	first, last := months[0], months[len(months)-1]
	out := YearCalendar{First: first.Month, Last: last.Month, Opening: first.Opening, Closing: last.Closing, Months: months}
	for _, month := range months {
		out.Income += month.Income
		out.Expenses += month.Expenses
		out.Transfers += month.Transfers
		out.Net += month.Net
	}
	return out, nil
}
func (s budgetService) yearCalendar(ctx context.Context, i overviewInput) (YearCalendar, error) {
	p, err := s.load(ctx)
	if err != nil {
		return YearCalendar{}, err
	}
	return yearCalendar(p, i.Month, time.Now())
}
func adjacentMonth(value string, delta int) string {
	d, _ := time.Parse("2006-01", value)
	d = d.AddDate(0, delta, 0)
	if d.Year() < 1900 || d.Year() > 2199 {
		return ""
	}
	return d.Format("2006-01")
}
