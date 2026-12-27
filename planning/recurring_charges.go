package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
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
	maxRecurringClusters           = 64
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
	ActivityStatus       string   `json:"activityStatus"`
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
	name               string
	bandLo             int
	bandHi             int
	minOcc             int
	minInterval        int
	annualFactor       int64
	staleThresholdDays int
}

func classifyRecurringCadence(median int) (recurringCadenceSpec, bool) {
	switch {
	case median >= 12 && median <= 16:
		return recurringCadenceSpec{name: "biweekly", bandLo: 12, bandHi: 16, minOcc: 3, minInterval: 10, annualFactor: 26, staleThresholdDays: 35}, true
	case median >= 26 && median <= 35:
		return recurringCadenceSpec{name: "monthly", bandLo: 26, bandHi: 35, minOcc: 2, minInterval: 7, annualFactor: 12, staleThresholdDays: 65}, true
	case median >= 80 && median <= 102:
		return recurringCadenceSpec{name: "quarterly", bandLo: 80, bandHi: 102, minOcc: 2, minInterval: 7, annualFactor: 4, staleThresholdDays: 130}, true
	case median >= 350 && median <= 380:
		return recurringCadenceSpec{name: "annual", bandLo: 350, bandHi: 380, minOcc: 2, minInterval: 7, annualFactor: 1, staleThresholdDays: 400}, true
	default:
		return recurringCadenceSpec{}, false
	}
}

func recurringCadenceCenter(spec recurringCadenceSpec) int {
	switch spec.name {
	case "biweekly":
		return 14
	case "monthly":
		return 30
	case "quarterly":
		return 91
	case "annual":
		return 365
	default:
		return (spec.bandLo + spec.bandHi) / 2
	}
}

type eligibleRecurringPosting struct {
	posting        budget.BankPosting
	date           time.Time
	dayNum         int
	lowerName      string
	inScope        bool
	matchedEntryID string
}

func medianRecurringInterval(stream []eligibleRecurringPosting) int {
	n := len(stream)
	intervals := make([]int, n-1)
	for i := 1; i < n; i++ {
		intervals[i-1] = stream[i].dayNum - stream[i-1].dayNum
	}
	slices.Sort(intervals)
	k := len(intervals)
	return (intervals[(k-1)/2] + intervals[k/2]) / 2
}

// areClosePairedStreams reports whether two valid recurring sub-streams (a, b)
// are same-day/close-paired: there are at least 2 distinct 1-to-1 greedily
// matched chronological occurrences with |a.dayNum - b.dayNum| < 7 AND the
// unpartitioned merchant group has at least one cycle gap >= 12 days.
func areClosePairedStreams(a, b []eligibleRecurringPosting, groupHasCycleGap bool) bool {
	if !groupHasCycleGap {
		return false
	}
	pairs := 0
	for i, j := 0, 0; i < len(a) && j < len(b); {
		d := a[i].dayNum - b[j].dayNum
		if d < 0 {
			d = -d
		}
		if d < 7 {
			pairs++
			i++
			j++
			if pairs >= 2 {
				return true
			}
		} else if a[i].dayNum < b[j].dayNum {
			i++
		} else {
			j++
		}
	}
	return false
}

// partitionRecurringSubStreams deterministically partitions a sorted merchant
// posting group into cadence-and-amount-clustered sub-streams (both same-day
// multi-policy bills and different-day multi-subscriptions). Active clusters
// are capped at maxRecurringClusters to guarantee bounded O(M) complexity.
func partitionRecurringSubStreams(sorted []eligibleRecurringPosting, strictBiweeklySeed bool) [][]eligibleRecurringPosting {
	type recurringCluster struct {
		postings        []eligibleRecurringPosting
		lastDayNum      int
		lastAmt         *big.Int
		establishedSpec recurringCadenceSpec
		hasSpec         bool
	}
	big20 := big.NewInt(20)
	big50 := big.NewInt(50)
	big100 := big.NewInt(100)

	var clusters []*recurringCluster
	for i := 0; i < len(sorted); {
		dayNum := sorted[i].dayNum
		j := i + 1
		for j < len(sorted) && sorted[j].dayNum == dayNum {
			j++
		}
		batch := slices.Clone(sorted[i:j])
		// Order same-day postings deterministically by positive amount asc, then FITID, then Key.
		// Because posting Cents are strictly negative debits, descending signed Cents equals
		// ascending positive cents without risking -MinInt64 overflow.
		slices.SortFunc(batch, func(a, b eligibleRecurringPosting) int {
			if c := cmp.Compare(b.posting.Cents, a.posting.Cents); c != 0 {
				return c
			}
			if c := cmp.Compare(a.posting.FITID, b.posting.FITID); c != 0 {
				return c
			}
			return cmp.Compare(a.posting.Key, b.posting.Key)
		})

		usedCluster := make([]bool, len(clusters))
		for _, ep := range batch {
			amt := new(big.Int).Neg(big.NewInt(ep.posting.Cents))
			bestIdx := -1
			bestTier := 2
			var bestDiff *big.Int
			bestCenterDist := 0
			for ci, cl := range clusters {
				if usedCluster[ci] {
					continue
				}
				gap := dayNum - cl.lastDayNum
				if gap < 7 {
					continue
				}
				diff := new(big.Int).Abs(new(big.Int).Sub(amt, cl.lastAmt))
				diff100 := new(big.Int).Mul(diff, big100)
				// Amount step eligibility: exact <= 50% relative to cluster's prior posting amount.
				if diff100.Cmp(new(big.Int).Mul(cl.lastAmt, big50)) > 0 {
					continue
				}

				var tier int
				var candSpec recurringCadenceSpec
				if len(cl.postings) == 1 {
					spec, ok := classifyRecurringCadence(gap)
					if !ok {
						continue
					}
					if strictBiweeklySeed && spec.name == "biweekly" && amt.Cmp(cl.lastAmt) != 0 {
						continue
					}
					tier = 0
					candSpec = spec
				} else {
					if !cl.hasSpec {
						continue
					}
					spec := cl.establishedSpec
					if gap >= spec.bandLo && gap <= spec.bandHi {
						tier = 0
						candSpec = spec
					} else if gap >= spec.minInterval && gap <= spec.bandHi+10 && diff100.Cmp(new(big.Int).Mul(cl.lastAmt, big20)) <= 0 {
						tier = 1
						candSpec = spec
					} else {
						continue
					}
				}

				centerDist := gap - recurringCadenceCenter(candSpec)
				if centerDist < 0 {
					centerDist = -centerDist
				}
				better := false
				if bestIdx < 0 || tier < bestTier {
					better = true
				} else if tier == bestTier {
					if cmpDiff := diff.Cmp(bestDiff); cmpDiff < 0 {
						better = true
					} else if cmpDiff == 0 && centerDist < bestCenterDist {
						better = true
					}
				}
				if better {
					bestIdx = ci
					bestTier = tier
					bestDiff = diff
					bestCenterDist = centerDist
				}
			}
			if bestIdx >= 0 {
				usedCluster[bestIdx] = true
				cl := clusters[bestIdx]
				cl.postings = append(cl.postings, ep)
				cl.lastDayNum = dayNum
				cl.lastAmt = amt
				cl.establishedSpec, cl.hasSpec = classifyRecurringCadence(medianRecurringInterval(cl.postings))
			} else {
				if len(clusters) >= maxRecurringClusters {
					return nil
				}
				clusters = append(clusters, &recurringCluster{
					postings:   []eligibleRecurringPosting{ep},
					lastDayNum: dayNum,
					lastAmt:    amt,
				})
				usedCluster = append(usedCluster, true)
			}
		}
		i = j
	}
	out := make([][]eligibleRecurringPosting, 0, len(clusters))
	for _, cl := range clusters {
		if len(cl.postings) >= 2 {
			out = append(out, cl.postings)
		}
	}
	return out
}

// normalizeRecurringMerchantKey collapses separator punctuation (*, #, -, /)
// into spaces so statement variants such as "CLASSPASS* MONTHLY MISSOULA MT"
// and "CLASSPASS MONTHLY MISSOULA MT" group into a single recurring stream,
// while preserving non-ASCII characters and other punctuation (e.g. "&", "'", ".").
func normalizeRecurringMerchantKey(raw string) (key, display string) {
	baseKey, display := normalizeBillMerchant(raw)
	if baseKey == "" {
		return "", ""
	}
	mapped := strings.Map(func(r rune) rune {
		switch r {
		case '*', '#', '-', '/':
			return ' '
		default:
			return r
		}
	}, baseKey)
	if norm := strings.Join(strings.Fields(mapped), " "); norm != "" {
		return norm, display
	}
	return baseKey, display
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

// roundDivBig computes exact half-away-from-zero integer division num / den for den > 0.
func roundDivBig(num, den *big.Int) *big.Int {
	half := new(big.Int).Rsh(den, 1)
	if num.Sign() >= 0 {
		adj := new(big.Int).Add(num, half)
		return adj.Quo(adj, den)
	}
	absNum := new(big.Int).Neg(num)
	adj := absNum.Add(absNum, half)
	q := adj.Quo(adj, den)
	return q.Neg(q)
}

func bigToUSD(v *big.Int, field string) (USD, error) {
	if !v.IsInt64() {
		return USD{}, fmt.Errorf("%s exceeds signed 64-bit USD cents", field)
	}
	return USDFromCents(v.Int64()), nil
}

func absUint64(v int64) uint64 {
	if v < 0 {
		return uint64(-(v + 1)) + 1
	}
	return uint64(v)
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
	schedMinTime := fromTime.AddDate(0, 0, -recurringScheduleWindowDays)
	schedMaxTime := asOfTime.AddDate(0, 0, recurringScheduleWindowDays)
	schedMinDate := schedMinTime.Format(time.DateOnly)
	schedMaxDate := schedMaxTime.Format(time.DateOnly)
	matchMaxDate := schedMaxDate
	if hasExplicitAsOf {
		matchMaxDate = asOf
	}

	var allEligible []eligibleRecurringPosting
	nonDeletedInWindow := 0
	scopedEligibleCount := 0
	earliestWindowDate := ""
	latestWindowDate := ""

	for _, bp := range p.BankPostings {
		if bp.Deleted {
			continue
		}
		inDest := q.Destination == "" || bp.Destination == q.Destination
		inWindow := bp.Date >= fromDate && bp.Date <= asOf
		inScope := inDest && inWindow
		if inScope {
			nonDeletedInWindow++
			if earliestWindowDate == "" || bp.Date < earliestWindowDate {
				earliestWindowDate = bp.Date
			}
			if bp.Date > latestWindowDate {
				latestWindowDate = bp.Date
			}
		}
		if bp.Cents >= 0 || bp.TransferID != "" || bp.NativeTransferID != "" || bp.CardPayment {
			continue
		}
		// Keep household-wide postings in the matching window so claimed scheduled
		// occurrences on another account (e.g. checking) remain claimed when
		// filtering to a single destination (e.g. visa).
		inMatchRange := bp.Date >= schedMinDate && bp.Date <= matchMaxDate
		if !inMatchRange && bp.Schedule != "" && bp.Date <= matchMaxDate {
			matchedDate := bp.MatchedDate()
			inMatchRange = matchedDate >= schedMinDate && matchedDate <= schedMaxDate
		}
		if !inScope && !inMatchRange {
			continue
		}
		t, err := time.Parse(time.DateOnly, bp.Date)
		if err != nil {
			continue
		}
		if inScope {
			scopedEligibleCount++
		}
		allEligible = append(allEligible, eligibleRecurringPosting{
			posting:   bp,
			date:      t.UTC(),
			dayNum:    int(t.UTC().Unix() / 86400),
			lowerName: strings.ToLower(bp.Name),
			inScope:   inScope,
		})
	}

	if nonDeletedInWindow == 0 {
		return report, nil
	}

	report.FromDate = fromDate
	report.AsOf = asOf
	report.ScannedPostingCount = scopedEligibleCount

	// Deterministic posting order across storage backends.
	slices.SortFunc(allEligible, func(a, b eligibleRecurringPosting) int {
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

	// Project real scheduled recurring expense occurrences (direct-cash bills and
	// card-charged monthly expenses on their purchase dates), excluding synthetic
	// card payment and allowance estimate events.
	occurrences, err := p.ScheduledRecurringExpenses(ctx, schedMinTime, schedMaxTime)
	if err != nil {
		return DetectRecurringChargesReport{}, err
	}

	// Pass 1: explicitly linked postings across the household.
	bySchedule := make(map[string][]int)
	unlinked := make([]int, 0, len(allEligible))
	for i := range allEligible {
		if schedID := allEligible[i].posting.Schedule; schedID != "" {
			allEligible[i].matchedEntryID = schedID
			bySchedule[schedID] = append(bySchedule[schedID], i)
		} else {
			unlinked = append(unlinked, i)
		}
	}

	// Pass 2: unlinked payee-name match against scheduled recurring expenses within ±5 days.
	// Card-specific recurring expenses run first and match only postings on their card;
	// direct-cash recurring expenses run second and prefer non-card postings on ties.
	usedLinked := make([]bool, len(allEligible))
	usedUnlinked := make([]bool, len(allEligible))
	for _, cardPhase := range []bool{true, false} {
		for _, occ := range occurrences {
			if (occ.CardID != "") != cardPhase {
				continue
			}
			if occ.Date < schedMinDate || occ.Date > schedMaxDate {
				continue
			}
			occTime, err := time.Parse(time.DateOnly, occ.Date)
			if err != nil {
				continue
			}
			occDay := int(occTime.UTC().Unix() / 86400)

			linkedMatched := false
			for _, idx := range bySchedule[occ.EntryID] {
				if usedLinked[idx] {
					continue
				}
				if allEligible[idx].posting.ScheduleDate == occ.Date {
					usedLinked[idx] = true
					linkedMatched = true
				}
			}
			if !linkedMatched {
				bestLinked := -1
				bestLinkedDist := recurringScheduleWindowDays + 1
				for _, idx := range bySchedule[occ.EntryID] {
					if usedLinked[idx] || allEligible[idx].posting.ScheduleDate != "" {
						continue
					}
					d := allEligible[idx].dayNum - occDay
					if d < 0 {
						d = -d
					}
					if d <= recurringScheduleWindowDays && d < bestLinkedDist {
						bestLinkedDist = d
						bestLinked = idx
					}
				}
				if bestLinked >= 0 {
					usedLinked[bestLinked] = true
					linkedMatched = true
				}
			}
			if linkedMatched {
				continue
			}

			needle := strings.ToLower(strings.TrimSpace(occ.Name))
			if needle == "" {
				continue
			}
			bestIdx := -1
			bestDist := recurringScheduleWindowDays + 1
			bestCreditCard := true
			for _, idx := range unlinked {
				if usedUnlinked[idx] {
					continue
				}
				ep := allEligible[idx]
				if occ.CardID != "" && ep.posting.Destination != occ.CardID {
					continue
				}
				if !strings.Contains(ep.lowerName, needle) {
					continue
				}
				d := ep.dayNum - occDay
				if d < 0 {
					d = -d
				}
				if d > recurringScheduleWindowDays {
					continue
				}
				if d < bestDist || (d == bestDist && occ.CardID == "" && !ep.posting.CreditCard && bestCreditCard) {
					bestDist = d
					bestIdx = idx
					bestCreditCard = ep.posting.CreditCard
				}
			}
			if bestIdx >= 0 {
				usedUnlinked[bestIdx] = true
				allEligible[bestIdx].matchedEntryID = occ.EntryID
			}
		}
	}

	// Group in-scope eligible postings by (destination, normalizedMerchantKey).
	type groupKey struct {
		destination string
		merchantKey string
	}
	type chargeGroup struct {
		destination string
		merchant    string
		postings    []eligibleRecurringPosting
	}
	groups := make(map[groupKey]*chargeGroup)
	for _, ep := range allEligible {
		if !ep.inScope {
			continue
		}
		if ep.matchedEntryID != "" && !q.IncludeScheduled {
			report.SuppressedScheduled++
			continue
		}
		mKey, display := normalizeRecurringMerchantKey(ep.posting.Name)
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

	big20 := big.NewInt(20)
	big30 := big.NewInt(30)
	big50 := big.NewInt(50)
	big100 := big.NewInt(100)
	big10000 := big.NewInt(10000)

	evaluateStream := func(merchant, destination string, stream []eligibleRecurringPosting) (RecurringChargeCandidate, *big.Int, *big.Int, bool, error) {
		n := len(stream)
		if n < 2 {
			return RecurringChargeCandidate{}, nil, nil, false, nil
		}

		// Compute consecutive day intervals and exact integer median.
		intervals := make([]int, n-1)
		for i := 1; i < n; i++ {
			intervals[i-1] = stream[i].dayNum - stream[i-1].dayNum
		}
		sortedIntervals := slices.Clone(intervals)
		slices.Sort(sortedIntervals)
		k := len(sortedIntervals)
		median := (sortedIntervals[(k-1)/2] + sortedIntervals[k/2]) / 2

		spec, ok := classifyRecurringCadence(median)
		if !ok || n < spec.minOcc {
			return RecurringChargeCandidate{}, nil, nil, false, nil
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
			return RecurringChargeCandidate{}, nil, nil, false, nil
		}

		// Amount-consistency gate (overflow-safe exact integer arithmetic).
		amounts := make([]*big.Int, n)
		totalBig := new(big.Int)
		var minBig, maxBig *big.Int
		stepChanges := 0
		stepIdx := -1
		for i, ep := range stream {
			a := new(big.Int).Neg(big.NewInt(ep.posting.Cents))
			amounts[i] = a
			totalBig.Add(totalBig, a)
			if i == 0 || a.Cmp(minBig) < 0 {
				minBig = a
			}
			if i == 0 || a.Cmp(maxBig) > 0 {
				maxBig = a
			}
			if i > 0 && a.Cmp(amounts[i-1]) != 0 {
				stepChanges++
				stepIdx = i
			}
		}

		spread := new(big.Int).Sub(maxBig, minBig)
		spread100 := new(big.Int).Mul(spread, big100)
		rule1 := false
		if n >= 3 {
			if stepChanges == 0 {
				rule1 = true
			} else if stepChanges == 1 {
				stepDiff := new(big.Int).Abs(new(big.Int).Sub(amounts[stepIdx], amounts[stepIdx-1]))
				lhs := new(big.Int).Mul(stepDiff, big100)
				rhs := new(big.Int).Mul(amounts[stepIdx-1], big50)
				rule1 = lhs.Cmp(rhs) <= 0
			}
		}
		rule2 := n == 2 && spread100.Cmp(new(big.Int).Mul(maxBig, big30)) <= 0
		rule3 := n >= 3 && spread100.Cmp(new(big.Int).Mul(maxBig, big20)) <= 0
		if !rule1 && !rule2 && !rule3 {
			return RecurringChargeCandidate{}, nil, nil, false, nil
		}

		first := stream[0]
		latest := stream[n-1]
		firstBig := amounts[0]
		latestBig := amounts[n-1]
		avgBig := roundDivBig(totalBig, big.NewInt(int64(n)))
		priceDeltaBig := new(big.Int).Sub(latestBig, firstBig)
		priceDeltaBpsBig := roundDivBig(new(big.Int).Mul(priceDeltaBig, big10000), firstBig)
		if !priceDeltaBpsBig.IsInt64() || priceDeltaBpsBig.Int64() < math.MinInt || priceDeltaBpsBig.Int64() > math.MaxInt {
			return RecurringChargeCandidate{}, nil, nil, false, errors.New("priceDeltaBps exceeds integer range")
		}
		priceDeltaBps := int(priceDeltaBpsBig.Int64())

		priceStatus := "unchanged"
		if priceDeltaBig.Sign() > 0 {
			priceStatus = "increased"
		} else if priceDeltaBig.Sign() < 0 {
			priceStatus = "decreased"
		}

		annualFactorBig := big.NewInt(spec.annualFactor)
		estAnnualBig := new(big.Int).Mul(latestBig, annualFactorBig)
		annualCreepBig := new(big.Int).Mul(priceDeltaBig, annualFactorBig)

		firstUSD, err := bigToUSD(firstBig, "firstAmount")
		if err != nil {
			return RecurringChargeCandidate{}, nil, nil, false, err
		}
		latestUSD, err := bigToUSD(latestBig, "latestAmount")
		if err != nil {
			return RecurringChargeCandidate{}, nil, nil, false, err
		}
		avgUSD, err := bigToUSD(avgBig, "averageAmount")
		if err != nil {
			return RecurringChargeCandidate{}, nil, nil, false, err
		}
		priceDeltaUSD, err := bigToUSD(priceDeltaBig, "priceDelta")
		if err != nil {
			return RecurringChargeCandidate{}, nil, nil, false, err
		}
		estAnnualUSD, err := bigToUSD(estAnnualBig, "estimatedAnnualCost")
		if err != nil {
			return RecurringChargeCandidate{}, nil, nil, false, err
		}
		annualCreepUSD, err := bigToUSD(annualCreepBig, "annualizedPriceDelta")
		if err != nil {
			return RecurringChargeCandidate{}, nil, nil, false, err
		}

		fitIDs := make([]string, n)
		scheduledEntryID := ""
		if q.IncludeScheduled {
			commonID := stream[0].matchedEntryID
			allSame := commonID != ""
			for i, ep := range stream {
				fitIDs[i] = ep.posting.FITID
				if ep.matchedEntryID != commonID {
					allSame = false
				}
			}
			if allSame {
				scheduledEntryID = commonID
			}
		} else {
			for i, ep := range stream {
				fitIDs[i] = ep.posting.FITID
			}
		}

		// Both asOf and latest.posting.Date are validated YYYY-MM-DD dates; if
		// billDateDiffDays ever fails defensively, default to "active".
		activityStatus := "active"
		if ageDays, ok := billDateDiffDays(asOf, latest.posting.Date); ok && ageDays > spec.staleThresholdDays {
			activityStatus = "stale_or_canceled"
		}

		return RecurringChargeCandidate{
			Merchant:             merchant,
			Destination:          destination,
			Cadence:              spec.name,
			MedianIntervalDays:   median,
			Occurrences:          n,
			FirstDate:            first.posting.Date,
			FirstAmount:          firstUSD,
			LatestDate:           latest.posting.Date,
			LatestAmount:         latestUSD,
			AverageAmount:        avgUSD,
			PriceStatus:          priceStatus,
			ActivityStatus:       activityStatus,
			PriceDelta:           priceDeltaUSD,
			PriceDeltaBps:        priceDeltaBps,
			EstimatedAnnualCost:  estAnnualUSD,
			AnnualizedPriceDelta: annualCreepUSD,
			NextExpectedDate:     nextExpectedRecurringDate(latest.date, spec.name),
			ScheduledEntryID:     scheduledEntryID,
			FITIDs:               fitIDs,
		}, estAnnualBig, annualCreepBig, true, nil
	}

	type evaluatedSubStream struct {
		stream         []eligibleRecurringPosting
		cand           RecurringChargeCandidate
		estAnnualBig   *big.Int
		annualCreepBig *big.Int
		minAmt         *big.Int
		maxAmt         *big.Int
	}
	big10 := big.NewInt(10)

	// acceptPartition enforces the multi-series Coherence Gate (Invariants A-D)
	// so frequent irregular or weekly retail merchants are never cherry-picked
	// into bogus recurring sub-streams.
	acceptPartition := func(merchant, destination string, groupPostings []eligibleRecurringPosting, subs [][]eligibleRecurringPosting) ([]evaluatedSubStream, error) {
		if len(subs) < 2 {
			return nil, nil
		}
		validSubs := make([]evaluatedSubStream, 0, len(subs))
		for _, sub := range subs {
			if len(sub) < 2 {
				continue
			}
			subCand, subAnnualBig, subCreepBig, subOK, err := evaluateStream(merchant, destination, sub)
			if err != nil {
				return nil, err
			}
			if !subOK {
				continue
			}
			var minAmt, maxAmt *big.Int
			for i, ep := range sub {
				a := new(big.Int).Neg(big.NewInt(ep.posting.Cents))
				if i == 0 || a.Cmp(minAmt) < 0 {
					minAmt = a
				}
				if i == 0 || a.Cmp(maxAmt) > 0 {
					maxAmt = a
				}
			}
			validSubs = append(validSubs, evaluatedSubStream{
				stream:         sub,
				cand:           subCand,
				estAnnualBig:   subAnnualBig,
				annualCreepBig: subCreepBig,
				minAmt:         minAmt,
				maxAmt:         maxAmt,
			})
		}

		// Invariant A: multi-series minimum (>= 2 valid recurring sub-streams).
		if len(validSubs) < 2 {
			return nil, nil
		}

		// Invariant B: group coverage >= 75%.
		explained := 0
		for _, v := range validSubs {
			explained += len(v.stream)
		}
		if explained*4 < len(groupPostings)*3 {
			return nil, nil
		}

		// Precompute group cycle-gap condition for Invariant C (>= 12d gap).
		groupHasCycleGap := false
		for i := 1; i < len(groupPostings); i++ {
			if groupPostings[i].dayNum-groupPostings[i-1].dayNum >= 12 {
				groupHasCycleGap = true
				break
			}
		}

		// Invariant D: every pair (A, B) of valid sub-streams must have strictly
		// disjoint amount bands (>10% separation when both vary) OR be
		// same-day/close-paired per Invariant C.
		for i := 0; i < len(validSubs); i++ {
			for j := i + 1; j < len(validSubs); j++ {
				a, b := validSubs[i], validSubs[j]
				if a.maxAmt.Cmp(b.minAmt) < 0 || b.maxAmt.Cmp(a.minAmt) < 0 {
					lo, hi := a, b
					if b.maxAmt.Cmp(a.minAmt) < 0 {
						lo, hi = b, a
					}
					if lo.minAmt.Cmp(lo.maxAmt) != 0 && hi.minAmt.Cmp(hi.maxAmt) != 0 {
						bandGap := new(big.Int).Sub(hi.minAmt, lo.maxAmt)
						lhs := new(big.Int).Mul(bandGap, big100)
						rhs := new(big.Int).Mul(hi.minAmt, big10)
						if lhs.Cmp(rhs) <= 0 {
							return nil, nil
						}
					}
					continue
				}
				if !areClosePairedStreams(a.stream, b.stream, groupHasCycleGap) {
					return nil, nil
				}
			}
		}
		return validSubs, nil
	}

	groupKeys := make([]groupKey, 0, len(groups))
	for gk := range groups {
		groupKeys = append(groupKeys, gk)
	}
	slices.SortFunc(groupKeys, func(a, b groupKey) int {
		if c := cmp.Compare(a.destination, b.destination); c != 0 {
			return c
		}
		return cmp.Compare(a.merchantKey, b.merchantKey)
	})

	totalAnnualBig := new(big.Int)
	totalCreepBig := new(big.Int)
	for _, gk := range groupKeys {
		g := groups[gk]
		if len(g.postings) < 2 {
			continue
		}
		// Sort within group deterministically by (Date, FITID, Key).
		slices.SortFunc(g.postings, func(a, b eligibleRecurringPosting) int {
			ap, bp := a.posting, b.posting
			if c := cmp.Compare(ap.Date, bp.Date); c != 0 {
				return c
			}
			if c := cmp.Compare(ap.FITID, bp.FITID); c != 0 {
				return c
			}
			return cmp.Compare(ap.Key, bp.Key)
		})

		cand, estAnnualBig, annualCreepBig, ok, err := evaluateStream(g.merchant, g.destination, g.postings)
		if err != nil {
			return DetectRecurringChargesReport{}, err
		}
		if ok {
			if cand.ActivityStatus == "active" {
				totalAnnualBig.Add(totalAnnualBig, estAnnualBig)
				totalCreepBig.Add(totalCreepBig, annualCreepBig)
			}
			report.Candidates = append(report.Candidates, cand)
			continue
		}

		// Any multi-series partition requires >= 2 valid sub-streams of >= 2 postings each.
		if len(g.postings) < 4 {
			continue
		}

		// Pass 1: strict biweekly seeding (prevents different-day monthly
		// subscriptions 12-16d apart from collapsing into a fake biweekly stream).
		accepted, err := acceptPartition(g.merchant, g.destination, g.postings, partitionRecurringSubStreams(g.postings, true))
		if err != nil {
			return DetectRecurringChargesReport{}, err
		}

		// Pass 2: fallback for close-date (<7d) biweekly policies with a step
		// change on occurrence #2.
		if len(accepted) == 0 {
			hasCloseCharges := false
			for i := 1; i < len(g.postings); i++ {
				if g.postings[i].dayNum-g.postings[i-1].dayNum < 7 {
					hasCloseCharges = true
					break
				}
			}
			if hasCloseCharges {
				accepted, err = acceptPartition(g.merchant, g.destination, g.postings, partitionRecurringSubStreams(g.postings, false))
				if err != nil {
					return DetectRecurringChargesReport{}, err
				}
			}
		}

		for _, v := range accepted {
			if v.cand.ActivityStatus == "active" {
				totalAnnualBig.Add(totalAnnualBig, v.estAnnualBig)
				totalCreepBig.Add(totalCreepBig, v.annualCreepBig)
			}
			report.Candidates = append(report.Candidates, v.cand)
		}
	}

	totalAnnualUSD, err := bigToUSD(totalAnnualBig, "totalAnnualizedCost")
	if err != nil {
		return DetectRecurringChargesReport{}, err
	}
	totalCreepUSD, err := bigToUSD(totalCreepBig, "totalAnnualizedCreep")
	if err != nil {
		return DetectRecurringChargesReport{}, err
	}

	// Deterministic candidate sort order:
	// active before stale_or_canceled -> estimatedAnnualCost desc -> abs(annualizedPriceDelta) desc -> lower(merchant) asc -> destination asc -> firstDate asc -> first FITID asc.
	slices.SortFunc(report.Candidates, func(a, b RecurringChargeCandidate) int {
		if a.ActivityStatus != b.ActivityStatus {
			if a.ActivityStatus == "active" {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(b.EstimatedAnnualCost.Cents(), a.EstimatedAnnualCost.Cents()); c != 0 {
			return c
		}
		if c := cmp.Compare(absUint64(b.AnnualizedPriceDelta.Cents()), absUint64(a.AnnualizedPriceDelta.Cents())); c != 0 {
			return c
		}
		if c := cmp.Compare(strings.ToLower(a.Merchant), strings.ToLower(b.Merchant)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Destination, b.Destination); c != 0 {
			return c
		}
		if c := cmp.Compare(a.FirstDate, b.FirstDate); c != 0 {
			return c
		}
		af, bf := "", ""
		if len(a.FITIDs) > 0 {
			af = a.FITIDs[0]
		}
		if len(b.FITIDs) > 0 {
			bf = b.FITIDs[0]
		}
		return cmp.Compare(af, bf)
	})

	report.TotalAnnualizedCost = totalAnnualUSD
	report.TotalAnnualizedCreep = totalCreepUSD

	spanDays, ok := billDateDiffDays(latestWindowDate, earliestWindowDate)
	if len(report.Candidates) == 0 && (!ok || spanDays < minRecurringHistorySpanDays) {
		report.EvidenceStatus = "insufficient_history"
	} else {
		report.EvidenceStatus = "complete"
	}

	return report, nil
}
