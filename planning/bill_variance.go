package planning

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// BillVarianceRequest compares scheduled Budget expense occurrences for a month
// against matched actual bank postings.
type BillVarianceRequest struct {
	Month string `json:"month"`
	AsOf  string `json:"asOf,omitempty"`
}

func (q *BillVarianceRequest) UnmarshalJSON(raw []byte) error {
	type wire BillVarianceRequest
	return contractjson.Object(raw, (*wire)(q))
}

// BillVarianceItem describes one scheduled bill occurrence and its observed actual payment.
type BillVarianceItem struct {
	EntryID       string  `json:"entryId"`
	Name          string  `json:"name"`
	Category      string  `json:"category,omitempty"`
	ScheduledDate string  `json:"scheduledDate"`
	Scheduled     USD     `json:"scheduled"`
	Actual        Balance `json:"actual"`
	Variance      Balance `json:"variance"`
	Status        string  `json:"status"`
	MatchedFITID  string  `json:"matchedFitId,omitempty"`
	MatchedDate   string  `json:"matchedDate,omitempty"`
}

// BillVarianceReport summarizes scheduled vs actual bills for one calendar month.
type BillVarianceReport struct {
	Month          string             `json:"month"`
	AsOf           string             `json:"asOf"`
	ScheduledTotal USD                `json:"scheduledTotal"`
	ActualTotal    USD                `json:"actualTotal"`
	Items          []BillVarianceItem `json:"items"`
}

// BillVariance compares scheduled Budget expenses in q.Month against actual
// imported bank postings without mutating the household.
func (h *Household) BillVariance(ctx context.Context, q BillVarianceRequest) (BillVarianceReport, error) {
	var empty BillVarianceReport
	first, err := time.Parse("2006-01", q.Month)
	if err != nil || len(q.Month) != 7 {
		return empty, contractjson.At("month", errors.New("use YYYY-MM format"))
	}
	monthEnd := first.AddDate(0, 1, -1).Format(time.DateOnly)
	asOf := monthEnd
	if q.AsOf != "" {
		if _, err := time.Parse(time.DateOnly, q.AsOf); err != nil {
			return empty, contractjson.At("asOf", errors.New("use YYYY-MM-DD format"))
		}
		asOf = q.AsOf
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (BillVarianceReport, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		return billVarianceWithPlan(ctx, p, q.Month, asOf)
	})
}

func billVarianceWithPlan(ctx context.Context, p budget.Plan, month, asOf string) (BillVarianceReport, error) {
	var empty BillVarianceReport
	categories := map[string]string{}
	for _, e := range p.Entries {
		categories[e.ID] = e.Category
	}
	schedPlan := p
	schedPlan.BankPostings = nil
	window, err := budget.ProjectCalendarWindow(ctx, schedPlan, month, month)
	if err != nil {
		return empty, err
	}
	var actuals []budget.BankPosting
	for _, bp := range p.BankPostings {
		if bp.Deleted || bp.Cents >= 0 || bp.TransferID != "" || bp.NativeTransferID != "" || !strings.HasPrefix(bp.Date, month+"-") || bp.Date > asOf {
			continue
		}
		actuals = append(actuals, bp)
	}
	used := make([]bool, len(actuals))
	report := BillVarianceReport{
		Month: month,
		AsOf:  asOf,
		Items: []BillVarianceItem{},
	}
	var schedSum, actualSum int64
	for _, ev := range window.Events {
		if ev.Kind != "expense" {
			continue
		}
		scheduledCents := ev.Amount
		schedSum += scheduledCents
		matchIdx := -1
		for i, bp := range actuals {
			if used[i] {
				continue
			}
			if bp.Schedule == ev.ID && (bp.ScheduleDate == "" || bp.ScheduleDate == ev.Date) {
				matchIdx = i
				break
			}
		}
		if matchIdx < 0 {
			needle := strings.ToLower(strings.TrimSpace(ev.Name))
			if needle != "" {
				for i, bp := range actuals {
					if used[i] || bp.Schedule != "" {
						continue
					}
					if strings.Contains(strings.ToLower(bp.Name), needle) {
						matchIdx = i
						break
					}
				}
			}
		}
		item := BillVarianceItem{
			EntryID:       ev.ID,
			Name:          ev.Name,
			Category:      categories[ev.ID],
			ScheduledDate: ev.Date,
			Scheduled:     USDFromCents(scheduledCents),
		}
		if matchIdx >= 0 {
			used[matchIdx] = true
			bp := actuals[matchIdx]
			actualCents := -bp.Cents
			actualSum += actualCents
			diff := actualCents - scheduledCents
			item.Actual = KnownBalance(USDFromCents(actualCents))
			item.Variance = KnownBalance(USDFromCents(diff))
			item.MatchedFITID = bp.FITID
			item.MatchedDate = bp.Date
			if diff == 0 {
				item.Status = "matched"
			} else {
				item.Status = "amount_changed"
			}
		} else if ev.Date <= asOf {
			item.Status = "missing_past_due"
		} else {
			item.Status = "upcoming"
		}
		report.Items = append(report.Items, item)
	}
	report.ScheduledTotal = USDFromCents(schedSum)
	report.ActualTotal = USDFromCents(actualSum)
	return report, nil
}
