package projection

import (
	"math"
	"time"
)

// BudgetExpenseMonths aggregates frozen occurrences by zero-based forecast month.
// Whole-cent accumulation keeps a week's bills distinct from a rounded annual average.
type BudgetExpenseMonths map[int]int64

func NewBudgetExpenseMonths(schedule map[string]any) BudgetExpenseMonths {
	if schedule == nil {
		return nil
	}
	first, _ := time.Parse("2006-01", schedule["firstMonth"].(string))
	totals := BudgetExpenseMonths{}
	for _, bill := range schedule["bills"].([]any) {
		for _, occ := range bill.(map[string]any)["occurrences"].([]any) {
			record := occ.(map[string]any)
			day, _ := time.Parse(time.DateOnly, record["date"].(string))
			month := 12*(day.Year()-first.Year()) + int(day.Month()) - int(first.Month())
			totals[month] += int64(math.Round(record["amount"].(float64) * 100))
		}
	}
	return totals
}

// AnnualRate converts this interval's bills to the annual rate expected by RetirementSpending.
func (m BudgetExpenseMonths) AnnualRate(start, months int) float64 {
	if len(m) == 0 {
		return 0
	}
	var cents int64
	for i := start; i < start+months; i++ {
		cents += m[i]
	}
	return float64(cents) / 100 * 12 / float64(months)
}
