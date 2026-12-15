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
	maxBillVarianceMonths         = 12
)

// BillVarianceRequest compares scheduled Budget expense occurrences for a month
// or multi-month range (up to 12 months) against matched actual bank postings.
type BillVarianceRequest struct {
	Month          string `json:"month"`
	ThroughMonth   string `json:"throughMonth,omitempty"`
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

// UnmatchedRecurringCandidate describes an unscheduled debit merchant appearing
// across at least two distinct calendar months in the requested range.
type UnmatchedRecurringCandidate struct {
	Merchant            string   `json:"merchant"`
	Occurrences         int      `json:"occurrences"`
	LatestDate          string   `json:"latestDate"`
	LatestAmount        USD      `json:"latestAmount"`
	AverageAmount       USD      `json:"averageAmount"`
	EstimatedAnnualCost USD      `json:"estimatedAnnualCost"`
	FITIDs              []string `json:"fitIds"`
}

// BillPriceDrift reports observed multi-month price drift for a matched recurring bill entry.
type BillPriceDrift struct {
	EntryID          string `json:"entryId"`
	Name             string `json:"name"`
	Category         string `json:"category,omitempty"`
	Frequency        string `json:"frequency"`
	Occurrences      int    `json:"occurrences"`
	FirstDate        string `json:"firstDate"`
	FirstAmount      USD    `json:"firstAmount"`
	LatestDate       string `json:"latestDate"`
	LatestAmount     USD    `json:"latestAmount"`
	MonthlyDelta     USD    `json:"monthlyDelta"`
	AnnualizedImpact USD    `json:"annualizedImpact"`
}

// BillVarianceReport summarizes scheduled vs actual bills over one or more calendar months.
type BillVarianceReport struct {
	Month              string                        `json:"month"`
	ThroughMonth       string                        `json:"throughMonth"`
	AsOf               string                        `json:"asOf"`
	EvidenceStatus     string                        `json:"evidenceStatus"`
	BankPostingCount   int                           `json:"bankPostingCount"`
	LatestPostingDate  string                        `json:"latestPostingDate,omitempty"`
	ScheduledTotal     USD                           `json:"scheduledTotal"`
	ActualTotal        USD                           `json:"actualTotal"`
	Items              []BillVarianceItem            `json:"items"`
	UnmatchedRecurring []UnmatchedRecurringCandidate `json:"unmatchedRecurring"`
	PriceDrift         []BillPriceDrift              `json:"priceDrift"`
}

func parseBillVarianceMonth(raw, field string) (time.Time, error) {
	t, err := time.Parse("2006-01", raw)
	if err != nil || len(raw) != 7 || t.Year() < 1900 || t.Year() > 2199 {
		return time.Time{}, contractjson.At(field, errors.New("use YYYY-MM format from 1900 through 2199"))
	}
	return t, nil
}

// BillVariance compares scheduled Budget expenses in q.Month (through optional
// q.ThroughMonth, up to 12 months) against actual imported bank postings without
// mutating the household.
func (h *Household) BillVariance(ctx context.Context, q BillVarianceRequest) (BillVarianceReport, error) {
	var empty BillVarianceReport
	first, err := parseBillVarianceMonth(q.Month, "month")
	if err != nil {
		return empty, err
	}
	throughMonth := q.Month
	last := first
	if q.ThroughMonth != "" {
		last, err = parseBillVarianceMonth(q.ThroughMonth, "throughMonth")
		if err != nil {
			return empty, err
		}
		spanMonths := (last.Year()-first.Year())*12 + int(last.Month()-first.Month()) + 1
		if last.Before(first) || spanMonths > maxBillVarianceMonths {
			return empty, contractjson.At("throughMonth", errors.New("throughMonth must be on or after month and cover at most 12 months"))
		}
		throughMonth = q.ThroughMonth
	}
	rangeEnd := last.AddDate(0, 1, -1).Format(time.DateOnly)
	asOf := rangeEnd
	explicitAsOf := false
	if q.AsOf != "" {
		if _, err := time.Parse(time.DateOnly, q.AsOf); err != nil || len(q.AsOf) != 10 {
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
		return billVarianceRangeWithPlan(ctx, p, q.Month, throughMonth, asOf, explicitAsOf, windowDays)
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
	return billVarianceRangeWithPlan(ctx, p, month, month, asOf, explicitAsOf, windowDays)
}

func billVarianceRangeWithPlan(ctx context.Context, p budget.Plan, month, throughMonth, asOf string, explicitAsOf bool, windowDays int) (BillVarianceReport, error) {
	var empty BillVarianceReport
	first, err := parseBillVarianceMonth(month, "month")
	if err != nil {
		return empty, err
	}
	if throughMonth == "" {
		throughMonth = month
	}
	last, err := parseBillVarianceMonth(throughMonth, "throughMonth")
	if err != nil {
		return empty, err
	}
	spanMonths := (last.Year()-first.Year())*12 + int(last.Month()-first.Month()) + 1
	if last.Before(first) || spanMonths > maxBillVarianceMonths {
		return empty, contractjson.At("throughMonth", errors.New("throughMonth must be on or after month and cover at most 12 months"))
	}

	rangeStart := first.Format(time.DateOnly)
	rangeEndTime := last.AddDate(0, 1, -1)
	rangeEnd := rangeEndTime.Format(time.DateOnly)
	minDate := first.AddDate(0, 0, -windowDays).Format(time.DateOnly)
	maxDate := asOf
	if !explicitAsOf {
		maxDate = rangeEndTime.AddDate(0, 0, windowDays).Format(time.DateOnly)
	}

	categories := make(map[string]string, len(p.Entries))
	frequencies := make(map[string]string, len(p.Entries))
	for _, e := range p.Entries {
		categories[e.ID] = e.Category
		frequencies[e.ID] = e.Frequency
	}
	schedPlan := p
	schedPlan.BankPostings = nil
	window, err := budget.ProjectCalendarWindow(ctx, schedPlan, month, throughMonth)
	if err != nil {
		return empty, err
	}

	type actualCandidate struct {
		posting   budget.BankPosting
		counted   bool
		lowerName string
		dayNum    int
		dayOK     bool
	}
	var actuals []actualCandidate
	bankPostingCount := 0
	latestPostingDate := ""
	for _, bp := range p.BankPostings {
		if bp.Deleted {
			continue
		}
		matchedDate := bp.MatchedDate()
		matchedInRange := bp.Schedule != "" && matchedDate >= rangeStart && matchedDate <= rangeEnd
		inRange := bp.Date >= rangeStart && bp.Date <= rangeEnd
		counted := (inRange || matchedInRange) && bp.Date <= maxDate
		if counted {
			bankPostingCount++
			if bp.Date > latestPostingDate {
				latestPostingDate = bp.Date
			}
		}
		if bp.Cents >= 0 || bp.TransferID != "" || bp.NativeTransferID != "" || bp.CardPayment {
			continue
		}
		if bp.Date > maxDate {
			continue
		}
		if matchedInRange || (bp.Date >= minDate && bp.Date <= maxDate) {
			var dayNum int
			var dayOK bool
			if t, err := time.Parse(time.DateOnly, bp.Date); err == nil {
				dayNum = int(t.Unix() / 86400)
				dayOK = true
			}
			actuals = append(actuals, actualCandidate{
				posting:   bp,
				counted:   counted,
				lowerName: strings.ToLower(bp.Name),
				dayNum:    dayNum,
				dayOK:     dayOK,
			})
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
	bySchedule := make(map[string][]int)
	unlinked := make([]int, 0, len(actuals))
	for i, cand := range actuals {
		if cand.posting.Schedule != "" {
			bySchedule[cand.posting.Schedule] = append(bySchedule[cand.posting.Schedule], i)
		} else {
			unlinked = append(unlinked, i)
		}
	}
	report := BillVarianceReport{
		Month:              month,
		ThroughMonth:       throughMonth,
		AsOf:               asOf,
		Items:              []BillVarianceItem{},
		UnmatchedRecurring: []UnmatchedRecurringCandidate{},
		PriceDrift:         []BillPriceDrift{},
	}

	var schedSum, actualSum int64
	for _, ev := range window.Events {
		if ev.Kind != "expense" {
			continue
		}
		scheduledCents := ev.Amount
		schedSum += scheduledCents

		var evDay int
		var evDayOK bool
		if t, err := time.Parse(time.DateOnly, ev.Date); err == nil {
			evDay = int(t.Unix() / 86400)
			evDayOK = true
		}

		// Pass 1: aggregate all explicitly linked postings for (ev.ID, ev.Date)
		// (supporting both cross-month cleared dates and multi-part split payments).
		var matchedIdxs []int
		for _, i := range bySchedule[ev.ID] {
			if used[i] {
				continue
			}
			cand := actuals[i]
			bp := cand.posting
			if bp.ScheduleDate != "" {
				if bp.ScheduleDate == ev.Date {
					matchedIdxs = append(matchedIdxs, i)
				}
				continue
			}
			if cand.dayOK && evDayOK {
				d := cand.dayNum - evDay
				if d < 0 {
					d = -d
				}
				if d <= windowDays {
					matchedIdxs = append(matchedIdxs, i)
				}
			}
		}

		// Pass 2: unlinked payee-name fallback within ±windowDays, preferring nearest date.
		if len(matchedIdxs) == 0 {
			needle := strings.ToLower(strings.TrimSpace(ev.Name))
			if needle != "" && evDayOK {
				bestIdx := -1
				bestDist := windowDays + 1
				for _, i := range unlinked {
					if used[i] {
						continue
					}
					cand := actuals[i]
					if !cand.dayOK || !strings.Contains(cand.lowerName, needle) {
						continue
					}
					d := cand.dayNum - evDay
					if d < 0 {
						d = -d
					}
					if d > windowDays {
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

	// Detect unmatched non-transfer recurring debits appearing in >=2 distinct calendar months.
	type unmatchedGroup struct {
		key            string
		merchant       string
		distinctMonths map[string]struct{}
		occurrences    int
		totalCents     int64
		latestDate     string
		latestCents    int64
		fitIDs         []string
	}
	unmatchedByKey := map[string]*unmatchedGroup{}
	for i, cand := range actuals {
		bp := cand.posting
		if used[i] || bp.Schedule != "" {
			continue
		}
		if bp.Date < rangeStart || bp.Date > rangeEnd {
			continue
		}
		key, display := normalizeBillMerchant(bp.Name)
		if key == "" {
			continue
		}
		g := unmatchedByKey[key]
		if g == nil {
			g = &unmatchedGroup{
				key:            key,
				distinctMonths: map[string]struct{}{},
			}
			unmatchedByKey[key] = g
		}
		g.merchant = display
		if len(bp.Date) >= 7 {
			g.distinctMonths[bp.Date[:7]] = struct{}{}
		}
		debitCents := -bp.Cents
		g.occurrences++
		g.totalCents += debitCents
		g.latestDate = bp.Date
		g.latestCents = debitCents
		g.fitIDs = append(g.fitIDs, bp.FITID)
	}
	for _, g := range unmatchedByKey {
		if len(g.distinctMonths) < 2 {
			continue
		}
		avgCents := roundDivSigned(g.totalCents, int64(g.occurrences))
		annualCents := roundDivSigned(g.totalCents*12, int64(len(g.distinctMonths)))
		report.UnmatchedRecurring = append(report.UnmatchedRecurring, UnmatchedRecurringCandidate{
			Merchant:            g.merchant,
			Occurrences:         g.occurrences,
			LatestDate:          g.latestDate,
			LatestAmount:        USDFromCents(g.latestCents),
			AverageAmount:       USDFromCents(avgCents),
			EstimatedAnnualCost: USDFromCents(annualCents),
			FITIDs:              g.fitIDs,
		})
	}
	slices.SortFunc(report.UnmatchedRecurring, func(a, b UnmatchedRecurringCandidate) int {
		if c := cmp.Compare(b.EstimatedAnnualCost.Cents(), a.EstimatedAnnualCost.Cents()); c != 0 {
			return c
		}
		if c := cmp.Compare(strings.ToLower(a.Merchant), strings.ToLower(b.Merchant)); c != 0 {
			return c
		}
		return cmp.Compare(a.LatestDate, b.LatestDate)
	})

	// Compute per-entry price drift for matched recurring bills spanning >=2 distinct months.
	type driftGroup struct {
		entryID        string
		name           string
		category       string
		frequency      string
		distinctMonths map[string]struct{}
		occurrences    int
		firstDate      string
		firstCents     int64
		latestDate     string
		latestCents    int64
	}
	driftByEntry := map[string]*driftGroup{}
	for _, it := range report.Items {
		actual, ok := it.Actual.Value()
		if !ok {
			continue
		}
		freq := frequencies[it.EntryID]
		if freq == "once" {
			continue
		}
		g := driftByEntry[it.EntryID]
		if g == nil {
			g = &driftGroup{
				entryID:        it.EntryID,
				name:           it.Name,
				category:       it.Category,
				frequency:      freq,
				distinctMonths: map[string]struct{}{},
				firstDate:      it.MatchedDate,
				firstCents:     actual.Cents(),
			}
			driftByEntry[it.EntryID] = g
		}
		if len(it.ScheduledDate) >= 7 {
			g.distinctMonths[it.ScheduledDate[:7]] = struct{}{}
		}
		g.occurrences++
		g.latestDate = it.MatchedDate
		g.latestCents = actual.Cents()
	}
	for _, g := range driftByEntry {
		if len(g.distinctMonths) < 2 || g.latestCents == g.firstCents {
			continue
		}
		delta := g.latestCents - g.firstCents
		monthlyDelta, annualImpact := annualizeBillDelta(delta, g.frequency)
		freq := g.frequency
		if freq == "" {
			freq = "monthly"
		}
		report.PriceDrift = append(report.PriceDrift, BillPriceDrift{
			EntryID:          g.entryID,
			Name:             g.name,
			Category:         g.category,
			Frequency:        freq,
			Occurrences:      g.occurrences,
			FirstDate:        g.firstDate,
			FirstAmount:      USDFromCents(g.firstCents),
			LatestDate:       g.latestDate,
			LatestAmount:     USDFromCents(g.latestCents),
			MonthlyDelta:     USDFromCents(monthlyDelta),
			AnnualizedImpact: USDFromCents(annualImpact),
		})
	}
	slices.SortFunc(report.PriceDrift, func(a, b BillPriceDrift) int {
		if c := cmp.Compare(absInt64(b.AnnualizedImpact.Cents()), absInt64(a.AnnualizedImpact.Cents())); c != 0 {
			return c
		}
		if c := cmp.Compare(b.AnnualizedImpact.Cents(), a.AnnualizedImpact.Cents()); c != 0 {
			return c
		}
		return cmp.Compare(a.EntryID, b.EntryID)
	})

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

func roundDivSigned(num, den int64) int64 {
	if num >= 0 {
		return (num + den/2) / den
	}
	return -((-num + den/2) / den)
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func annualizeBillDelta(deltaCents int64, frequency string) (monthlyDelta, annualizedImpact int64) {
	switch frequency {
	case "weekly":
		annualizedImpact = deltaCents * 52
		monthlyDelta = roundDivSigned(annualizedImpact, 12)
	case "quarterly":
		annualizedImpact = deltaCents * 4
		monthlyDelta = roundDivSigned(annualizedImpact, 12)
	case "annual":
		annualizedImpact = deltaCents
		monthlyDelta = roundDivSigned(annualizedImpact, 12)
	default:
		monthlyDelta = deltaCents
		annualizedImpact = deltaCents * 12
	}
	return monthlyDelta, annualizedImpact
}

func normalizeBillMerchant(raw string) (key, display string) {
	s := strings.Join(strings.Fields(raw), " ")
	if s == "" {
		return "", ""
	}
	for range 4 {
		next := stripMerchantTrailingNoise(s)
		if next == "" || next == s {
			break
		}
		s = next
	}
	return strings.ToLower(s), s
}

func stripMerchantTrailingNoise(s string) string {
	// Strip trailing "#<ref>" or "*<ref>" suffix when it contains a digit.
	if idx := strings.LastIndexAny(s, "#*"); idx > 0 {
		suffix := strings.TrimSpace(s[idx+1:])
		prefix := strings.TrimRight(strings.TrimSpace(s[:idx]), "-/,:*# ")
		if prefix != "" && containsASCIIByteDigit(suffix) {
			return prefix
		}
	}
	// Inspect the last space-delimited token for trailing dates or pure numeric references.
	if idx := strings.LastIndexByte(s, ' '); idx > 0 {
		lastTok := s[idx+1:]
		prefix := strings.TrimRight(strings.TrimSpace(s[:idx]), "-/,:*# ")
		if prefix != "" && (isMerchantDateToken(lastTok) || (len(lastTok) >= 2 && isAllASCIIDigits(lastTok))) {
			return prefix
		}
	}
	return s
}

func containsASCIIByteDigit(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			return true
		}
	}
	return false
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isMerchantDateToken(tok string) bool {
	if len(tok) == 10 && tok[4] == '-' && tok[7] == '-' {
		return isAllASCIIDigits(tok[0:4]) && isAllASCIIDigits(tok[5:7]) && isAllASCIIDigits(tok[8:10])
	}
	if len(tok) == 5 && (tok[2] == '/' || tok[2] == '-') {
		return isAllASCIIDigits(tok[0:2]) && isAllASCIIDigits(tok[3:5])
	}
	if len(tok) == 8 && tok[2] == '/' && tok[5] == '/' {
		return isAllASCIIDigits(tok[0:2]) && isAllASCIIDigits(tok[3:5]) && isAllASCIIDigits(tok[6:8])
	}
	if len(tok) == 10 && tok[2] == '/' && tok[5] == '/' {
		return isAllASCIIDigits(tok[0:2]) && isAllASCIIDigits(tok[3:5]) && isAllASCIIDigits(tok[6:10])
	}
	return false
}
