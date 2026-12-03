package validation

import (
	"fmt"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
)

func validateInheritedWorkplaceReceipt(a, roth, b map[string]any, c retirement.WorkplaceBeneficiaryCalendar, field string, firstYear int) (time.Time, error) {
	receipt, ok := b["receipt"].(map[string]any)
	if !ok {
		return time.Time{}, nil
	}
	path := field + ".designatedRoth.beneficiary.receipt"
	date, err := time.Parse(time.DateOnly, receipt["date"].(string))
	if err != nil || date.Year() < firstYear || date.Before(c.Death) {
		return date, invalid(path+".date", "enter a dated transfer in or after the forecast opening year, on or after the participant’s death")
	}
	if deadline := c.DeadlineYear(); deadline > 0 && date.Year() > deadline {
		return date, invalid(path+".date", "the receipt follows the plan’s December 31, %d payout deadline; review the overdue interest with its administrator", deadline)
	}
	basis, _ := roth["openingBasis"].(float64)
	if a["openingBalance"].(float64) != 0 || roth["openingBalance"].(float64) != 0 || basis != 0 {
		return date, invalid(path, "start the receiving interest at zero and enter the transferred value and remaining basis only on its receipt")
	}
	if l, _ := roth["inPlanRollovers"].([]any); len(l) > 0 {
		return date, invalid(field+".designatedRoth.inPlanRollovers", "an asset acquired later cannot already hold opening in-plan rollover basis")
	}
	_, due := receipt["deathYearUnpaidMinimum"]
	if due != (c.AfterRBD() && date.Year() == c.Death.Year()) {
		return date, invalid(path+".deathYearUnpaidMinimum", "enter the retained source’s administrator-confirmed unpaid participant amount, including zero, only for a receipt in the year of an after-RBD death")
	}
	events, _ := a["events"].([]any)
	for i, raw := range events {
		e := raw.(map[string]any)
		closing := time.Date(int(e["year"].(float64)), time.Month(e["month"].(float64))+1, 0, 0, 0, 0, 0, time.UTC)
		if closing.Before(date) {
			return date, invalid(fmt.Sprintf("%s.events[%d]", field, i), "a distribution cannot precede the recipient’s dated ownership")
		}
	}
	return date, nil
}
