package specialist

import (
	"fmt"
	"strings"
)

// Withholding is credited evenly under the default Form 2210 convention.
// Compare cumulative payments at each deadline so an early surplus carries
// forward, while a late payment cannot erase an earlier installment shortfall.
func installmentCoverage(year int, dates []value, required, withholding float64, dated value, paid float64) (*array, string) {
	rows := arrayOf()
	unknown := nullish(dated) && paid > 0 && withholding < required
	status := "met"
	lastTarget := 0.
	for i, label := range dates {
		dueYear := year
		monthDay := text(label)
		if strings.HasSuffix(monthDay, "(next yr)") {
			dueYear++
			monthDay = strings.TrimSuffix(monthDay, "(next yr)")
		}
		due := fmt.Sprintf("%04d-%s", dueYear, monthDay)
		fraction := float64(i+1) / float64(len(dates))
		target := quotedCents(max(0, required-withholding) * fraction)
		row := objectOf(entry{"dueDate", label}, entry{"date", due}, entry{"amount", quotedCents(target - lastTarget)}, entry{"cumulativeEstimatedTarget", target})
		lastTarget = target
		if unknown {
			status = "unknown"
			set(row, "shortfallAtDeadline", nil)
		} else {
			credited := 0.
			for _, payment := range elements(dated) {
				if text(get(payment, "date")) <= due {
					credited += number(get(payment, "amount"))
				}
			}
			gap := max(0, quotedCents(target-credited))
			set(row, "shortfallAtDeadline", gap)
			if gap > 0 {
				status = "shortfall"
			}
		}
		rows.items = append(rows.items, row)
	}
	return rows, status
}
