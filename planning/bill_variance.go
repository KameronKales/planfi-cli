package planning

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	defaultBillVarianceWindowDays = 5
	maxBillVarianceWindowDays     = 14
)

// BillVarianceRequest compares scheduled Budget expense occurrences for a month
// against matched actual bank postings.
type BillVarianceRequest struct {
	Month          string `json:"month"`
	AsOf           string `json:"asOf,omitempty"`
	DateWindowDays *int   `json:"dateWindowDays,omitempty"`
}

func (q *BillVarianceRequest) UnmarshalJSON(raw []byte) error {
	type wire BillVarianceRequest
	return contractjson.Object(raw, (*wire)(q))
}

// BillVarianceItem describes one scheduled bill occurrence and its observed actual payment.
type BillVarianceItem struct {
	EntryID       string   `json:"entryId"`
	Name          string   `json:"name"`
	Category      string   `json:"category,omitempty"`
	ScheduledDate string   `json:"scheduledDate"`
	Scheduled     USD      `json:"scheduled"`
	Actual        Balance  `json:"actual"`
	Variance      Balance  `json:"variance"`
	Status        string   `json:"status"`
	MatchedFITID  string   `json:"matchedFitId,omitempty"`
	MatchedFITIDs []string `json:"matchedFitIds,omitempty"`
	MatchedDate   string   `json:"matchedDate,omitempty"`
}

// BillVarianceReport summarizes scheduled vs actual bills for one calendar month.
type BillVarianceReport struct {
	Month             string             `json:"month"`
	AsOf              string             `json:"asOf"`
	EvidenceStatus    string             `json:"evidenceStatus"`
	BankPostingCount  int                `json:"bankPostingCount"`
	LatestPostingDate string             `json:"latestPostingDate,omitempty"`
	ScheduledTotal    USD                `json:"scheduledTotal"`
	ActualTotal       USD                `json:"actualTotal"`
	Items             []BillVarianceItem `json:"items"`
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
	explicitAsOf := false
	if q.AsOf != "" {
		if _, err := time.Parse(time.DateOnly, q.AsOf); err != nil {
			return empty, contractjson.At("asOf", errors.New("use YYYY-MM-DD format"))
		}
		asOf = q.AsOf
		explicitAsOf = true
	}
	windowDays := defaultBillVarianceWindowDays
	if q.DateWindowDays != nil {
		if *q.DateWindowDays < 0 || *q.DateWindowDays > maxBillVarianceWindowDays {
			return empty, contractjson.At("dateWindowDays", errors.New("dateWindowDays must be an integer from 0 to 14"))
		}
		windowDays = *q.DateWindowDays
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (BillVarianceReport, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		return billVarianceWithPlan(ctx, p, q.Month, asOf, explicitAsOf, windowDays)
	})
}

func billDateDiffDays(a, b string) (int, bool) {
	ta, err := time.Parse(time.DateOnly, a)
	if err != nil {
		return 0, false
	}
	tb, err := time.Parse(time.DateOnly, b)
	if err != nil {
		return 0, false
	}
	days := int(ta.Sub(tb) / (24 * time.Hour))
	if days < 0 {
		days = -days
	}
	return days, true
}

func billVarianceWithPlan(ctx context.Context, p budget.Plan, month, asOf string, explicitAsOf bool, windowDays int) (BillVarianceReport, error) {
	var empty BillVarianceReport
	first, err := time.Parse("2006-01", month)
	if err != nil || len(month) != 7 {
		return empty, contractjson.At("month", errors.New("use YYYY-MM format"))
	}
	monthEndTime := first.AddDate(0, 1, -1)
	minDate := first.AddDate(0, 0, -windowDays).Format(time.DateOnly)
	maxDate := asOf
	if !explicitAsOf {
		maxDate = monthEndTime.AddDate(0, 0, windowDays).Format(time.DateOnly)
	}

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

	type actualCandidate struct {
		posting budget.BankPosting
		counted bool
	}
	var actuals []actualCandidate
	bankPostingCount := 0
	latestPostingDate := ""
	for _, bp := range p.BankPostings {
		if bp.Deleted {
			continue
		}
		matchedInMonth := bp.Schedule != "" && strings.HasPrefix(bp.MatchedDate(), month+"-")
		inMonth := strings.HasPrefix(bp.Date, month+"-")
		counted := (inMonth || matchedInMonth) && bp.Date <= maxDate
		if counted {
			bankPostingCount++
			if bp.Date > latestPostingDate {
				latestPostingDate = bp.Date
			}
		}
		if bp.Cents >= 0 || bp.TransferID != "" || bp.NativeTransferID != "" {
			continue
		}
		if bp.Date > maxDate {
			continue
		}
		if matchedInMonth || (bp.Date >= minDate && bp.Date <= maxDate) {
			actuals = append(actuals, actualCandidate{posting: bp, counted: counted})
		}
	}

	// Deterministic candidate order across all storage backends.
	slices.SortFunc(actuals, func(a, b actualCandidate) int {
		ap, bp := a.posting, b.posting
		if c := cmp.Compare(ap.Date, bp.Date); c != 0 {
			return c
		}
		if c := cmp.Compare(ap.FITID, bp.FITID); c != 0 {
			return c
		}
		if c := cmp.Compare(ap.Destination, bp.Destination); c != 0 {
			return c
		}
		return cmp.Compare(ap.Key, bp.Key)
	})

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

		// Pass 1: aggregate all explicitly linked postings for (ev.ID, ev.Date)
		// (supporting both cross-month cleared dates and multi-part split payments).
		var matchedIdxs []int
		for i, cand := range actuals {
			bp := cand.posting
			if used[i] || bp.Schedule != ev.ID {
				continue
			}
			if bp.ScheduleDate != "" {
				if bp.ScheduleDate == ev.Date {
					matchedIdxs = append(matchedIdxs, i)
				}
				continue
			}
			if d, ok := billDateDiffDays(bp.Date, ev.Date); ok && d <= windowDays {
				matchedIdxs = append(matchedIdxs, i)
			}
		}

		// Pass 2: unlinked payee-name fallback within ±windowDays, preferring nearest date.
		if len(matchedIdxs) == 0 {
			needle := strings.ToLower(strings.TrimSpace(ev.Name))
			if needle != "" {
				bestIdx := -1
				bestDist := windowDays + 1
				for i, cand := range actuals {
					bp := cand.posting
					if used[i] || bp.Schedule != "" {
						continue
					}
					if !strings.Contains(strings.ToLower(bp.Name), needle) {
						continue
					}
					d, ok := billDateDiffDays(bp.Date, ev.Date)
					if !ok || d > windowDays {
						continue
					}
					if d < bestDist {
						bestDist = d
						bestIdx = i
					}
				}
				if bestIdx >= 0 {
					matchedIdxs = append(matchedIdxs, bestIdx)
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
		if len(matchedIdxs) > 0 {
			var actualCents int64
			fitIDs := make([]string, 0, len(matchedIdxs))
			latestMatchDate := ""
			for _, idx := range matchedIdxs {
				used[idx] = true
				bp := actuals[idx].posting
				if !actuals[idx].counted {
					actuals[idx].counted = true
					bankPostingCount++
					if bp.Date > latestPostingDate {
						latestPostingDate = bp.Date
					}
				}
				actualCents += -bp.Cents
				fitIDs = append(fitIDs, bp.FITID)
				if bp.Date > latestMatchDate {
					latestMatchDate = bp.Date
				}
			}
			actualSum += actualCents
			diff := actualCents - scheduledCents
			item.Actual = KnownBalance(USDFromCents(actualCents))
			item.Variance = KnownBalance(USDFromCents(diff))
			item.MatchedFITID = fitIDs[0]
			item.MatchedFITIDs = fitIDs
			item.MatchedDate = latestMatchDate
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

	hasMissingAfterLatest := false
	if latestPostingDate != "" {
		for _, it := range report.Items {
			if it.Status == "missing_past_due" && it.ScheduledDate > latestPostingDate {
				hasMissingAfterLatest = true
				break
			}
		}
	}

	report.BankPostingCount = bankPostingCount
	report.LatestPostingDate = latestPostingDate
	switch {
	case bankPostingCount == 0:
		report.EvidenceStatus = "no_bank_postings"
	case hasMissingAfterLatest:
		report.EvidenceStatus = "partial_month"
	default:
		report.EvidenceStatus = "complete"
	}

	report.ScheduledTotal = USDFromCents(schedSum)
	report.ActualTotal = USDFromCents(actualSum)
	return report, nil
}
