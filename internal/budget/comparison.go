package budget

import (
	"context"
	"errors"
	"sort"
	"time"
)

type comparisonInput struct {
	Month       string `json:"month"`
	CompareWith string `json:"compare_with,omitempty" jsonschema:"Comparison month. Defaults to the preceding calendar month."`
}
type CashDriver struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Group       string `json:"group"`
	Before      int64  `json:"comparison_month_signed_cents"`
	After       int64  `json:"selected_month_signed_cents"`
	Difference  int64  `json:"contribution_to_net_change_cents"`
	BeforeCount int    `json:"comparison_occurrences"`
	AfterCount  int    `json:"selected_occurrences"`
}
type MonthComparison struct {
	Selected             MonthPosition `json:"selected"`
	Comparison           MonthPosition `json:"comparison"`
	Drivers              []CashDriver  `json:"changes_in_monthly_cash_flow"`
	ClosingDifference    *int64        `json:"difference_in_closing_cash_cents"`
	OpeningDifference    *int64        `json:"difference_in_opening_cash_cents"`
	AdjustmentDifference int64         `json:"difference_in_month_end_adjustments_cents"`
}

func compareSummaries(a, b MonthSummary) MonthComparison {
	out := MonthComparison{Comparison: a.MonthPosition, Selected: b.MonthPosition, AdjustmentDifference: b.Explanation.Reconciliation - a.Explanation.Reconciliation}
	if a.Closing != nil && b.Closing != nil {
		opening, closing := *b.Opening-*a.Opening, *b.Closing-*a.Closing
		out.OpeningDifference, out.ClosingDifference = &opening, &closing
	}
	rows := map[string]CashDriver{}
	for n, m := range []MonthSummary{a, b} {
		add := func(id, name, group string, amount int64, count int) {
			d := rows[group+"/"+id]
			d.ID, d.Name, d.Group = id, name, group
			if n == 0 {
				d.Before, d.BeforeCount = amount, count
			} else {
				d.After, d.AfterCount = amount, count
			}
			d.Difference = d.After - d.Before
			rows[group+"/"+id] = d
		}
		for _, e := range m.IncomeSources {
			add(e.ID, e.Name, "income", e.Amount, e.Count)
		}
		for _, e := range m.Bills {
			add(e.ID, e.Name, "bill", -e.Amount, e.Count)
		}
		for _, e := range m.Cards {
			if e.Amount != 0 {
				add(e.CardID, e.Name, "card", -e.Amount, 1)
			}
		}
		if m.Transfers != 0 {
			add("@transfers", "Net brokerage transfers", "transfer", m.Transfers, 1)
		}
		if m.AllowanceExpense != 0 {
			add(estimateID, "Remaining ordinary card estimate", "allowance", -m.AllowanceExpense, 1)
		}
	}
	for _, d := range rows {
		if d.Difference != 0 || d.BeforeCount != d.AfterCount {
			out.Drivers = append(out.Drivers, d)
		}
	}
	sort.Slice(out.Drivers, func(i, j int) bool {
		a, b := out.Drivers[i], out.Drivers[j]
		x, y := max(a.Difference, -a.Difference), max(b.Difference, -b.Difference)
		if x != y {
			return x > y
		}
		return a.Group+"/"+a.ID < b.Group+"/"+b.ID
	})
	return out
}

func compareMonths(p Plan, i comparisonInput) (MonthComparison, error) {
	if i.Month == "" {
		return MonthComparison{}, errors.New("month is required")
	}
	if i.CompareWith == "" {
		selected, err := date(i.Month + "-01")
		if err != nil {
			return MonthComparison{}, err
		}
		i.CompareWith = selected.AddDate(0, -1, 0).Format("2006-01")
	}
	if i.CompareWith == i.Month {
		return MonthComparison{}, errors.New("choose two distinct months")
	}
	a, err := monthSummaries(p, i.CompareWith, time.Time{}, 1)
	if err != nil {
		return MonthComparison{}, err
	}
	b, err := monthSummaries(p, i.Month, time.Time{}, 1)
	if err != nil {
		return MonthComparison{}, err
	}
	return compareSummaries(a[0], b[0]), nil
}

func (s budgetService) compareMonths(ctx context.Context, i comparisonInput) (MonthComparison, error) {
	p, err := s.load(ctx)
	if err != nil {
		return MonthComparison{}, err
	}
	return compareMonths(p, i)
}
