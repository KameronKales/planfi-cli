package budget

import (
	"testing"
	"time"
)

func TestMonthDriversReconcile(t *testing.T) {
	p := overviewPlan()
	p.Closes = []MonthClose{{Month: "2030-06", Actual: 161500}}
	p.Allowances = []CardAllowance{{Month: "2030-07", Amount: 2500}}
	c, err := compareMonths(p, comparisonInput{Month: "2030-07"})
	if err != nil {
		t.Fatal(err)
	}
	sum := int64(0)
	for _, d := range c.Drivers {
		sum += d.Difference
	}
	if sum != c.Selected.Net-c.Comparison.Net || *c.OpeningDifference+sum+c.AdjustmentDifference != *c.ClosingDifference || c.AdjustmentDifference != -3000 {
		t.Fatal(c)
	}
	v, err := monthlyOverview(p, "2030-07", time.Time{})
	if err != nil || *v.Previous.ClosingDifference != *c.ClosingDifference {
		t.Fatal(v, err)
	}
	if v, err := monthlyOverview(Plan{}, "1900-01", time.Time{}); err != nil || v.Previous != nil {
		t.Fatal(v, err)
	}
	for _, i := range []comparisonInput{{Month: "bad"}, {Month: "2030-06", CompareWith: "2030-06"}, {Month: "2030-06", CompareWith: "invalid"}} {
		if _, err := compareMonths(p, i); err == nil {
			t.Fatal(i)
		}
	}
}
func TestHistoryValidation(t *testing.T) {
	s := budgetService{}
	neg := int64(-1)
	zero := int64(0)
	for _, i := range []historyInput{{Month: "bad"}, {Month: "2027-01", After: &neg}, {Month: "2027-01", After: &zero, Since: "2020-01-01T00:00:00Z"}, {Month: "2027-01", Limit: 101}, {Month: "2027-01", Limit: -1}, {Month: "2027-01", Since: "yesterday"}} {
		if _, err := s.forecastHistory(t.Context(), i); err == nil {
			t.Fatal(i)
		}
	}
}
