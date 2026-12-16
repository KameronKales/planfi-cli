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
	defaultRecurringLookbackMonths = 15
	minRecurringLookbackMonths     = 2
	maxRecurringLookbackMonths     = 36
	recurringScheduleWindowDays    = 5
	minRecurringHistorySpanDays    = 26
)

// DetectRecurringChargesRequest configures deterministic recurring-charge and
// subscription price-creep detection over imported household bank postings.
type DetectRecurringChargesRequest struct {
	AsOf             string `json:"asOf,omitempty"`
	LookbackMonths   *int   `json:"lookbackMonths,omitempty"`
	Destination      string `json:"destination,omitempty"`
	IncludeScheduled bool   `json:"includeScheduled,omitempty"`
}

func (q *DetectRecurringChargesRequest) UnmarshalJSON(raw []byte) error {
	type wire DetectRecurringChargesRequest
	return contractjson.Object(raw, (*wire)(q))
}

// RecurringChargeCandidate describes one detected recurring charge stream and
// its exact-cent price-creep metrics over the requested lookback window.
type RecurringChargeCandidate struct {
	Merchant             string   `json:"merchant"`
	Destination          string   `json:"destination"`
	Cadence              string   `json:"cadence"`
	MedianIntervalDays   int      `json:"medianIntervalDays"`
	Occurrences          int      `json:"occurrences"`
	FirstDate            string   `json:"firstDate"`
	FirstAmount          USD      `json:"firstAmount"`
	LatestDate           string   `json:"latestDate"`
	LatestAmount         USD      `json:"latestAmount"`
	AverageAmount        USD      `json:"averageAmount"`
	PriceStatus          string   `json:"priceStatus"`
	PriceDelta           USD      `json:"priceDelta"`
	PriceDeltaBps        int      `json:"priceDeltaBps"`
	EstimatedAnnualCost  USD      `json:"estimatedAnnualCost"`
	AnnualizedPriceDelta USD      `json:"annualizedPriceDelta"`
	NextExpectedDate     string   `json:"nextExpectedDate"`
	ScheduledEntryID     string   `json:"scheduledEntryId,omitempty"`
	FITIDs               []string `json:"fitIds"`
}

// DetectRecurringChargesReport summarizes detected recurring charges and
// annualized subscription price creep across imported bank postings.
type DetectRecurringChargesReport struct {
	FromDate             string                     `json:"fromDate,omitempty"`
	AsOf                 string                     `json:"asOf,omitempty"`
	LookbackMonths       int                        `json:"lookbackMonths"`
	Destination          string                     `json:"destination,omitempty"`
	EvidenceStatus       string                     `json:"evidenceStatus"`
	ScannedPostingCount  int                        `json:"scannedPostingCount"`
	SuppressedScheduled  int                        `json:"suppressedScheduled"`
	Candidates           []RecurringChargeCandidate `json:"candidates"`
	TotalAnnualizedCost  USD                        `json:"totalAnnualizedCost"`
	TotalAnnualizedCreep USD                        `json:"totalAnnualizedCreep"`
}

func parseRecurringDate(raw, field string) (time.Time, error) {
	t, err := time.Parse(time.DateOnly, raw)
	if err != nil || len(raw) != 10 || t.Year() < 1900 || t.Year() > 2199 {
		return time.Time{}, contractjson.At(field, errors.New("use YYYY-MM-DD format from 1900 through 2199"))
	}
	return t.UTC(), nil
}

// DetectRecurringCharges deterministically detects recurring debits (biweekly,
// monthly, quarterly, annual) and subscription price creep from imported bank
// postings without mutating household state.
func (h *Household) DetectRecurringCharges(ctx context.Context, q DetectRecurringChargesRequest) (DetectRecurringChargesReport, error) {
	var empty DetectRecurringChargesReport

	var explicitAsOfTime time.Time
	hasExplicitAsOf := false
	if q.AsOf != "" {
		t, err := parseRecurringDate(q.AsOf, "asOf")
		if err != nil {
			return empty, err
		}
		explicitAsOfTime = t
		hasExplicitAsOf = true
	}

	lookbackMonths := defaultRecurringLookbackMonths
	if q.LookbackMonths != nil {
		if *q.LookbackMonths < minRecurringLookbackMonths || *q.LookbackMonths > maxRecurringLookbackMonths {
			return empty, contractjson.At("lookbackMonths", errors.New("lookbackMonths must be an integer from 2 to 36"))
		}
		lookbackMonths = *q.LookbackMonths
	}

	if q.Destination != "" && strings.TrimSpace(q.Destination) != q.Destination {
		return empty, contractjson.At("destination", errors.New("destination must not have leading or trailing whitespace"))
	}

	return transaction(ctx, h.db.View, func(tx household.Reader) (DetectRecurringChargesReport, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		return detectRecurringChargesWithPlan(ctx, p, q, explicitAsOfTime, hasExplicitAsOf, lookbackMonths)
	})
}

type recurringCadenceSpec struct {
	name         string
	bandLo       int
	bandHi       int
	minOcc       int
	minInterval  int
	annualFactor int64
}

func classifyRecurringCadence(median int) (recurringCadenceSpec, bool) {
	switch {
	case median >= 12 && median <= 16:
		return recurringCadenceSpec{name: "biweekly", bandLo: 12, bandHi: 16, minOcc: 3, minInterval: 10, annualFactor: 26}, true
	case median >= 26 && median <= 35:
		return recurringCadenceSpec{name: "monthly", bandLo: 26, bandHi: 35, minOcc: 2, minInterval: 7, annualFactor: 12}, true
	case median >= 80 && median <= 102:
		return recurringCadenceSpec{name: "quarterly", bandLo: 80, bandHi: 102, minOcc: 2, minInterval: 7, annualFactor: 4}, true
	case median >= 350 && median <= 380:
		return recurringCadenceSpec{name: "annual", bandLo: 350, bandHi: 380, minOcc: 2, minInterval: 7, annualFactor: 1}, true
	default:
		return recurringCadenceSpec{}, false
	}
}

func nextExpectedRecurringDate(latest time.Time, cadence string) string {
	switch cadence {
	case "biweekly":
		return latest.AddDate(0, 0, 14).Format(time.DateOnly)
	case "monthly":
		return latest.AddDate(0, 1, 0).Format(time.DateOnly)
	case "quarterly":
		return latest.AddDate(0, 3, 0).Format(time.DateOnly)
	case "annual":
		return latest.AddDate(1, 0, 0).Format(time.DateOnly)
	default:
		return latest.Format(time.DateOnly)
	}
}

func clampCalendarMonth(t time.Time) string {
	if t.Year() < 1900 {
		return "1900-01"
	}
	if t.Year() > 2199 {
		return "2199-12"
	}
	return t.Format("2006-01")
}

func detectRecurringChargesWithPlan(
	ctx context.Context,
	p budget.Plan,
	q DetectRecurringChargesRequest,
	explicitAsOfTime time.Time,
	hasExplicitAsOf bool,
	lookbackMonths int,
) (DetectRecurringChargesReport, error) {
	report := DetectRecurringChargesReport{
		LookbackMonths:       lookbackMonths,
		Destination:          q.Destination,
		EvidenceStatus:       "no_bank_postings",
		Candidates:           []RecurringChargeCandidate{},
		TotalAnnualizedCost:  USDFromCents(0),
		TotalAnnualizedCreep: USDFromCents(0),
	}

	var asOfTime time.Time
	asOf := ""
	if hasExplicitAsOf {
		asOfTime = explicitAsOfTime
		asOf = q.AsOf
	} else {
		for _, bp := range p.BankPostings {
			if bp.Deleted {
				continue
			}
			if q.Destination != "" && bp.Destination != q.Destination {
				continue
			}
			if bp.Date > asOf {
				asOf = bp.Date
			}
		}
		if asOf == "" {
			return report, nil
		}
		parsed, err := parseRecurringDate(asOf, "asOf")
		if err != nil {
			return DetectRecurringChargesReport{}, err
		}
		asOfTime = parsed
	}

	fromTime := asOfTime.AddDate(0, -lookbackMonths, 0)
	fromDate := fromTime.Format(time.DateOnly)

	type eligiblePosting struct {
		posting        budget.BankPosting
		date           time.Time
		dayNum         int
		lowerName      string
		matchedEntryID string
	}

	var eligible []eligiblePosting
	nonDeletedInWindow := 0
	earliestWindowDate := ""
	latestWindowDate := ""

	for _, bp := range p.BankPostings {
		if bp.Deleted {
			continue
		}
		if q.Destination != "" && bp.Destination != q.Destination {
			continue
		}
		if bp.Date < fromDate || bp.Date > asOf {
			continue
		}
		nonDeletedInWindow++
		if earliestWindowDate == "" || bp.Date < earliestWindowDate {
			earliestWindowDate = bp.Date
		}
		if bp.Date > latestWindowDate {
			latestWindowDate = bp.Date
		}
		if bp.Cents >= 0 || bp.TransferID != "" || bp.NativeTransferID != "" || bp.CardPayment {
			continue
		}
		t, err := time.Parse(time.DateOnly, bp.Date)
		if err != nil {
			continue
		}
		eligible = append(eligible, eligiblePosting{
			posting:   bp,
			date:      t.UTC(),
			dayNum:    int(t.UTC().Unix() / 86400),
			lowerName: strings.ToLower(bp.Name),
		})
	}

	if nonDeletedInWindow == 0 {
		return report, nil
	}

	report.FromDate = fromDate
	report.AsOf = asOf
	report.ScannedPostingCount = len(eligible)

	// Deterministic posting order across storage backends.
	slices.SortFunc(eligible, func(a, b eligiblePosting) int {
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

	// Match postings against scheduled recurring Budget expenses within ±5 days.
	frequencies := make(map[string]string, len(p.Entries))
	for _, e := range p.Entries {
		frequencies[e.ID] = e.Frequency
	}
	schedMinTime := fromTime.AddDate(0, 0, -recurringScheduleWindowDays)
	schedMaxTime := asOfTime.AddDate(0, 0, recurringScheduleWindowDays)
	schedMinDate := schedMinTime.Format(time.DateOnly)
	schedMaxDate := schedMaxTime.Format(time.DateOnly)

	schedPlan := p
	schedPlan.BankPostings = nil
	schedPlan.Balance = nil
	window, err := budget.ProjectCalendarWindow(ctx, schedPlan, clampCalendarMonth(schedMinTime), clampCalendarMonth(schedMaxTime))
	if err != nil {
		return DetectRecurringChargesReport{}, err
	}

	// Pass 1: explicitly linked postings.
	bySchedule := make(map[string][]int)
	unlinked := make([]int, 0, len(eligible))
	for i := range eligible {
		if schedID := eligible[i].posting.Schedule; schedID != "" {
			eligible[i].matchedEntryID = schedID
			bySchedule[schedID] = append(bySchedule[schedID], i)
		} else {
			unlinked = append(unlinked, i)
		}
	}

	// Pass 2: unlinked payee-name match against scheduled recurring expenses within ±5 days.
	usedLinked := make([]bool, len(eligible))
	usedUnlinked := make([]bool, len(eligible))
	for _, ev := range window.Events {
		if ev.Kind != "expense" || frequencies[ev.ID] == "once" {
			continue
		}
		if ev.Date < schedMinDate || ev.Date > schedMaxDate {
			continue
		}
		evTime, err := time.Parse(time.DateOnly, ev.Date)
		if err != nil {
			continue
		}
		evDay := int(evTime.UTC().Unix() / 86400)

		linkedMatched := false
		for _, idx := range bySchedule[ev.ID] {
			if usedLinked[idx] {
				continue
			}
			bp := eligible[idx].posting
			if bp.ScheduleDate != "" {
				if bp.ScheduleDate == ev.Date {
					usedLinked[idx] = true
					linkedMatched = true
				}
				continue
			}
			d := eligible[idx].dayNum - evDay
			if d < 0 {
				d = -d
			}
			if d <= recurringScheduleWindowDays {
				usedLinked[idx] = true
				linkedMatched = true
			}
		}
		if linkedMatched {
			continue
		}

		needle := strings.ToLower(strings.TrimSpace(ev.Name))
		if needle == "" {
			continue
		}
		bestIdx := -1
		bestDist := recurringScheduleWindowDays + 1
		for _, idx := range unlinked {
			if usedUnlinked[idx] {
				continue
			}
			if !strings.Contains(eligible[idx].lowerName, needle) {
				continue
			}
			d := eligible[idx].dayNum - evDay
			if d < 0 {
				d = -d
			}
			if d > recurringScheduleWindowDays {
				continue
			}
			if d < bestDist {
				bestDist = d
				bestIdx = idx
			}
		}
		if bestIdx >= 0 {
			usedUnlinked[bestIdx] = true
			eligible[bestIdx].matchedEntryID = ev.ID
		}
	}

	// Group eligible postings by (destination, normalizedMerchantKey).
	type groupKey struct {
		destination string
		merchantKey string
	}
	type chargeGroup struct {
		destination string
		merchant    string
		postings    []eligiblePosting
	}
	groups := make(map[groupKey]*chargeGroup)
	for _, ep := range eligible {
		if ep.matchedEntryID != "" && !q.IncludeScheduled {
			report.SuppressedScheduled++
			continue
		}
		mKey, display := normalizeBillMerchant(ep.posting.Name)
		if mKey == "" {
			continue
		}
		gk := groupKey{destination: ep.posting.Destination, merchantKey: mKey}
		g := groups[gk]
		if g == nil {
			g = &chargeGroup{
				destination: ep.posting.Destination,
			}
			groups[gk] = g
		}
		g.merchant = display
		g.postings = append(g.postings, ep)
	}

	var totalAnnualCents, totalCreepCents int64
	for _, g := range groups {
		n := len(g.postings)
		if n < 2 {
			continue
		}
		// Sort within group deterministically by (Date, FITID, Key).
		slices.SortFunc(g.postings, func(a, b eligiblePosting) int {
			ap, bp := a.posting, b.posting
			if c := cmp.Compare(ap.Date, bp.Date); c != 0 {
				return c
			}
			if c := cmp.Compare(ap.FITID, bp.FITID); c != 0 {
				return c
			}
			return cmp.Compare(ap.Key, bp.Key)
		})

		// Compute consecutive day intervals and exact integer median.
		intervals := make([]int, n-1)
		for i := 1; i < n; i++ {
			intervals[i-1] = g.postings[i].dayNum - g.postings[i-1].dayNum
		}
		sortedIntervals := slices.Clone(intervals)
		slices.Sort(sortedIntervals)
		k := len(sortedIntervals)
		median := (sortedIntervals[(k-1)/2] + sortedIntervals[k/2]) / 2

		spec, ok := classifyRecurringCadence(median)
		if !ok || n < spec.minOcc {
			continue
		}

		// Regularity gate: every interval >= minInterval and >= 75% in-band.
		inBandCount := 0
		regular := true
		for _, iv := range intervals {
			if iv < spec.minInterval {
				regular = false
				break
			}
			if iv >= spec.bandLo && iv <= spec.bandHi {
				inBandCount++
			}
		}
		if !regular || inBandCount*4 < len(intervals)*3 {
			continue
		}

		// Amount-consistency gate (all exact integer arithmetic).
		amounts := make([]int64, n)
		var totalCents int64
		minCents := -g.postings[0].posting.Cents
		maxCents := minCents
		stepChanges := 0
		stepIdx := -1
		for i, ep := range g.postings {
			a := -ep.posting.Cents
			amounts[i] = a
			totalCents += a
			if a < minCents {
				minCents = a
			}
			if a > maxCents {
				maxCents = a
			}
			if i > 0 && a != amounts[i-1] {
				stepChanges++
				stepIdx = i
			}
		}

		rule1 := n >= 3 && (stepChanges == 0 || (stepChanges == 1 && absInt64(amounts[stepIdx]-amounts[stepIdx-1])*100 <= amounts[stepIdx-1]*50))
		rule2 := n == 2 && (maxCents-minCents)*100 <= maxCents*30
		rule3 := n >= 3 && (maxCents-minCents)*100 <= maxCents*20
		if !rule1 && !rule2 && !rule3 {
			continue
		}

		first := g.postings[0]
		latest := g.postings[n-1]
		firstCents := amounts[0]
		latestCents := amounts[n-1]
		avgCents := roundDivSigned(totalCents, int64(n))
		priceDelta := latestCents - firstCents
		priceDeltaBps := int(roundDivSigned(priceDelta*10000, firstCents))

		priceStatus := "unchanged"
		if priceDelta > 0 {
			priceStatus = "increased"
		} else if priceDelta < 0 {
			priceStatus = "decreased"
		}

		estAnnualCents := latestCents * spec.annualFactor
		annualCreepCents := priceDelta * spec.annualFactor

		fitIDs := make([]string, n)
		scheduledEntryID := ""
		if q.IncludeScheduled {
			commonID := g.postings[0].matchedEntryID
			allSame := commonID != ""
			for i, ep := range g.postings {
				fitIDs[i] = ep.posting.FITID
				if ep.matchedEntryID != commonID {
					allSame = false
				}
			}
			if allSame {
				scheduledEntryID = commonID
			}
		} else {
			for i, ep := range g.postings {
				fitIDs[i] = ep.posting.FITID
			}
		}

		totalAnnualCents += estAnnualCents
		totalCreepCents += annualCreepCents

		report.Candidates = append(report.Candidates, RecurringChargeCandidate{
			Merchant:             g.merchant,
			Destination:          g.destination,
			Cadence:              spec.name,
			MedianIntervalDays:   median,
			Occurrences:          n,
			FirstDate:            first.posting.Date,
			FirstAmount:          USDFromCents(firstCents),
			LatestDate:           latest.posting.Date,
			LatestAmount:         USDFromCents(latestCents),
			AverageAmount:        USDFromCents(avgCents),
			PriceStatus:          priceStatus,
			PriceDelta:           USDFromCents(priceDelta),
			PriceDeltaBps:        priceDeltaBps,
			EstimatedAnnualCost:  USDFromCents(estAnnualCents),
			AnnualizedPriceDelta: USDFromCents(annualCreepCents),
			NextExpectedDate:     nextExpectedRecurringDate(latest.date, spec.name),
			ScheduledEntryID:     scheduledEntryID,
			FITIDs:               fitIDs,
		})
	}

	// Deterministic candidate sort order:
	// estimatedAnnualCost desc -> abs(annualizedPriceDelta) desc -> lower(merchant) asc -> destination asc.
	slices.SortFunc(report.Candidates, func(a, b RecurringChargeCandidate) int {
		if c := cmp.Compare(b.EstimatedAnnualCost.Cents(), a.EstimatedAnnualCost.Cents()); c != 0 {
			return c
		}
		if c := cmp.Compare(absInt64(b.AnnualizedPriceDelta.Cents()), absInt64(a.AnnualizedPriceDelta.Cents())); c != 0 {
			return c
		}
		if c := cmp.Compare(strings.ToLower(a.Merchant), strings.ToLower(b.Merchant)); c != 0 {
			return c
		}
		return cmp.Compare(a.Destination, b.Destination)
	})

	report.TotalAnnualizedCost = USDFromCents(totalAnnualCents)
	report.TotalAnnualizedCreep = USDFromCents(totalCreepCents)

	spanDays, ok := billDateDiffDays(latestWindowDate, earliestWindowDate)
	if len(report.Candidates) == 0 && (!ok || spanDays < minRecurringHistorySpanDays) {
		report.EvidenceStatus = "insufficient_history"
	} else {
		report.EvidenceStatus = "complete"
	}

	return report, nil
}
