package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/retirement"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

// SocialSecurityClaimingRequest compares one insured worker or two spouses in caller order.
// Omit ClaimPairs to compare all 9 single-worker or 81 married whole-year combinations from 62 to 70.
type SocialSecurityClaimingRequest struct {
	Scenario               string                         `json:"scenario,omitempty"`
	Spouses                []SocialSecurityClaimingSpouse `json:"spouses,omitempty"`
	ClaimPairs             []SocialSecurityClaimPair      `json:"claimPairs,omitempty"`
	AnnualRealDiscountRate float64                        `json:"annualRealDiscountRate,omitempty"` // allow-float64: effective annual real discount rate as a fraction in [0,1]
	SpecialCircumstances   []string                       `json:"specialCircumstances,omitempty"`
}
type SocialSecurityClaimingSpouse struct {
	BirthDate  string `json:"birthDate"`
	MonthlyPIA *USD   `json:"monthlyPia"`
	DeathMonth string `json:"deathMonth"`
}
type SocialSecurityClaimPair struct {
	AAgeMonths int `json:"aAgeMonths"`
	BAgeMonths int `json:"bAgeMonths,omitempty"`
}

func (q *SocialSecurityClaimingRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Scenario               *string                        `json:"scenario,omitempty"`
		Spouses                []SocialSecurityClaimingSpouse `json:"spouses,omitempty"`
		ClaimPairs             []SocialSecurityClaimPair      `json:"claimPairs,omitempty"`
		AnnualRealDiscountRate float64                        `json:"annualRealDiscountRate,omitempty"` // allow-float64: effective annual real discount rate as a fraction in [0,1]
		SpecialCircumstances   []string                       `json:"specialCircumstances,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	hasScenario := wire.Scenario != nil
	if hasScenario && strings.TrimSpace(*wire.Scenario) == "" {
		return contractjson.At("scenario", errors.New("scenario must be nonblank"))
	}
	if hasScenario && wire.Spouses != nil {
		return contractjson.At("scenario", errors.New("supply either scenario or spouses, not both"))
	}
	if !hasScenario && len(wire.Spouses) == 0 {
		return contractjson.At("spouses", errors.New("supply either spouses or scenario"))
	}
	scenario := ""
	if wire.Scenario != nil {
		scenario = *wire.Scenario
	}
	*q = SocialSecurityClaimingRequest{
		Scenario:               scenario,
		Spouses:                wire.Spouses,
		ClaimPairs:             wire.ClaimPairs,
		AnnualRealDiscountRate: wire.AnnualRealDiscountRate,
		SpecialCircumstances:   wire.SpecialCircumstances,
	}
	return nil
}
func (s *SocialSecurityClaimingSpouse) UnmarshalJSON(raw []byte) error {
	type wire SocialSecurityClaimingSpouse
	return contractjson.Object(raw, (*wire)(s))
}
func (p *SocialSecurityClaimPair) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AAgeMonths int  `json:"aAgeMonths"`
		BAgeMonths *int `json:"bAgeMonths,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	b := 0
	if wire.BAgeMonths != nil {
		if *wire.BAgeMonths == 0 {
			return contractjson.At("bAgeMonths", errors.New("expected an age in months from 744 to 840"))
		}
		b = *wire.BAgeMonths
	}
	*p = SocialSecurityClaimPair{AAgeMonths: wire.AAgeMonths, BAgeMonths: b}
	return nil
}

type SocialSecurityClaimingResult struct {
	Status         string                        `json:"status"`
	ValuationMonth string                        `json:"valuationMonth"`
	Pairs          []SocialSecurityClaimingRow   `json:"pairs"`
	BestPair       *SocialSecurityClaimPair      `json:"bestPair,omitempty"`
	ForecastInputs *SocialSecurityForecastInputs `json:"forecastInputs,omitempty"`
}
type SocialSecurityClaimingRow struct {
	AAgeMonths               int                            `json:"aAgeMonths"`
	BAgeMonths               int                            `json:"bAgeMonths,omitempty"`
	AClaimMonth              string                         `json:"aClaimMonth"`
	BClaimMonth              string                         `json:"bClaimMonth,omitempty"`
	Status                   string                         `json:"status"`
	LifetimeBenefits         *USD                           `json:"lifetimeBenefits,omitempty"`
	PresentValue             *USD                           `json:"presentValue,omitempty"`
	BreakEvenVsEarliestMonth *string                        `json:"breakEvenVsEarliestMonth,omitempty"`
	Periods                  []SocialSecurityClaimingPeriod `json:"periods,omitempty"`
	Reasons                  []SocialSecurityClaimingReason `json:"reasons,omitempty"`
}

// MarshalJSON ensures complete rows always emit nullable breakEvenVsEarliestMonth
// (including JSON null) while unsupported rows omit all complete-only fields.
func (r SocialSecurityClaimingRow) MarshalJSON() ([]byte, error) {
	if r.Status == "complete" {
		type completeRowWire struct {
			AAgeMonths               int                            `json:"aAgeMonths"`
			BAgeMonths               int                            `json:"bAgeMonths,omitempty"`
			AClaimMonth              string                         `json:"aClaimMonth"`
			BClaimMonth              string                         `json:"bClaimMonth,omitempty"`
			Status                   string                         `json:"status"`
			LifetimeBenefits         *USD                           `json:"lifetimeBenefits"`
			PresentValue             *USD                           `json:"presentValue"`
			BreakEvenVsEarliestMonth *string                        `json:"breakEvenVsEarliestMonth"`
			Periods                  []SocialSecurityClaimingPeriod `json:"periods"`
		}
		return json.Marshal(completeRowWire{
			AAgeMonths:               r.AAgeMonths,
			BAgeMonths:               r.BAgeMonths,
			AClaimMonth:              r.AClaimMonth,
			BClaimMonth:              r.BClaimMonth,
			Status:                   r.Status,
			LifetimeBenefits:         r.LifetimeBenefits,
			PresentValue:             r.PresentValue,
			BreakEvenVsEarliestMonth: r.BreakEvenVsEarliestMonth,
			Periods:                  r.Periods,
		})
	}
	type unsupportedRowWire struct {
		AAgeMonths  int                            `json:"aAgeMonths"`
		BAgeMonths  int                            `json:"bAgeMonths,omitempty"`
		AClaimMonth string                         `json:"aClaimMonth"`
		BClaimMonth string                         `json:"bClaimMonth,omitempty"`
		Status      string                         `json:"status"`
		Reasons     []SocialSecurityClaimingReason `json:"reasons,omitempty"`
	}
	return json.Marshal(unsupportedRowWire{
		AAgeMonths:  r.AAgeMonths,
		BAgeMonths:  r.BAgeMonths,
		AClaimMonth: r.AClaimMonth,
		BClaimMonth: r.BClaimMonth,
		Status:      r.Status,
		Reasons:     r.Reasons,
	})
}

type SocialSecurityClaimingReason struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}
type SocialSecurityClaimingPeriod struct {
	StartMonth string                          `json:"startMonth"`
	EndMonth   string                          `json:"endMonth"`
	Recipients []SocialSecurityClaimingPayment `json:"recipients"`
}
type SocialSecurityClaimingPayment struct {
	Own            USD `json:"own"`
	SpousalExcess  USD `json:"spousalExcess"`
	SurvivorExcess USD `json:"survivorExcess"`
	Total          USD `json:"total"`
}

// claimWorker uses calendar months indexed from January of year zero and PIA in dimes.
type claimWorker struct {
	ageOrigin, firstLegal, retirementFRA, survivorFRA, death int
	pia                                                      int64
}

func claimMonthName(m int) string     { return fmt.Sprintf("%04d-%02d", m/12, m%12+1) }
func claimMonthIndex(t time.Time) int { return t.Year()*12 + int(t.Month()) - 1 }
func claimField(group string, i int, field, message string) error {
	err := errors.New(message)
	if field != "" {
		err = contractjson.At(field, err)
	}
	return contractjson.At(group, contractjson.At(strconv.Itoa(i), err))
}
func claimWorkerDetails(s SocialSecurityClaimingSpouse, i int) (claimWorker, error) {
	var w claimWorker
	birth, err := time.Parse("2006-01-02", s.BirthDate)
	if err != nil || birth.Year() < 1 {
		return w, claimField("spouses", i, "birthDate", "expected Gregorian date YYYY-MM-DD")
	}
	death, err := time.Parse("2006-01", s.DeathMonth)
	birthMonth := claimMonthIndex(birth)
	w.death = claimMonthIndex(death)
	if err != nil || w.death <= birthMonth || w.death > birthMonth+120*12 {
		return w, claimField("spouses", i, "deathMonth", "expected YYYY-MM after birth and by age 120")
	}
	if s.MonthlyPIA == nil || s.MonthlyPIA.cents < 0 || s.MonthlyPIA.cents%10 != 0 {
		return w, claimField("spouses", i, "monthlyPia", "supply a nonnegative monthly statement PIA in whole dimes")
	}
	w.pia = s.MonthlyPIA.cents / 10
	// SSA treats an age as attained on the day before the birthday. The
	// entire-month test only applies to the first month eligible at 62.
	attained := birth.AddDate(0, 0, -1)
	w.ageOrigin = claimMonthIndex(attained)
	w.firstLegal = birthMonth + 62*12
	if birth.Day() > 2 {
		w.firstLegal++
	}
	// Both supported birth cohorts begin after 1953. The survivor FRA
	// transition starts two birth years later than the retirement transition.
	w.retirementFRA = claimMonthIndex(retirement.FullRetirementMonth(birth))
	w.survivorFRA = w.ageOrigin + 66*12 + 2*min(6, max(0, attained.Year()-1956))
	return w, nil
}

func claimingPairs(in []SocialSecurityClaimPair, workerCount int) ([]SocialSecurityClaimPair, error) {
	if in == nil {
		if workerCount == 1 {
			grid := make([]SocialSecurityClaimPair, 0, 9)
			for a := 744; a <= 840; a += 12 {
				grid = append(grid, SocialSecurityClaimPair{AAgeMonths: a})
			}
			return grid, nil
		}
		grid := make([]SocialSecurityClaimPair, 0, 81)
		for a := 744; a <= 840; a += 12 {
			for b := 744; b <= 840; b += 12 {
				grid = append(grid, SocialSecurityClaimPair{a, b})
			}
		}
		return grid, nil
	}
	if len(in) == 0 || len(in) > 81 {
		return nil, contractjson.At("claimPairs", errors.New("supply 1 to 81 unique claiming-age pairs"))
	}
	seen := map[SocialSecurityClaimPair]bool{}
	for i, p := range in {
		if p.AAgeMonths < 744 || p.AAgeMonths > 840 {
			return nil, claimField("claimPairs", i, "aAgeMonths", "expected an age in months from 744 to 840")
		}
		if workerCount == 1 {
			if p.BAgeMonths != 0 {
				return nil, claimField("claimPairs", i, "bAgeMonths", "bAgeMonths is only valid when two spouses are supplied")
			}
		} else if p.BAgeMonths < 744 || p.BAgeMonths > 840 {
			return nil, claimField("claimPairs", i, "bAgeMonths", "expected an age in months from 744 to 840")
		}
		if seen[p] {
			return nil, claimField("claimPairs", i, "", "duplicate claiming-age pair")
		}
		seen[p] = true
	}
	sorted := slices.Clone(in)
	slices.SortFunc(sorted, func(a, b SocialSecurityClaimPair) int {
		if a.AAgeMonths != b.AAgeMonths {
			return a.AAgeMonths - b.AAgeMonths
		}
		return a.BAgeMonths - b.BAgeMonths
	})
	return sorted, nil
}

var claimingSpecialMessages = map[string]string{
	"restricted_application":          "A restricted application requires a separate filing election.",
	"divorced_or_remarried":           "A divorced or remarried spouse needs a separate entitlement assessment.",
	"disability":                      "Disability benefits require a separate entitlement assessment.",
	"child_in_care_or_family_maximum": "Child-in-care and family maximum rules require additional household information.",
	"earnings_test":                   "The retirement earnings test requires a separate withholding calculation.",
	"historical_wep_gpo":              "Historically affected months require separate WEP or GPO calculations.",
	"survivor_switching":              "Switching between survivor and own benefits requires a separate election.",
}

// CompareSocialSecurityClaiming resolves an optional saved household scenario
// (reading two spouses' taxpayerBirthDates, Social Security PIAs, and earner_death
// life events) and ranks gross benefits over the resolved lifetimes without mutating state.
func (h *Household) CompareSocialSecurityClaiming(ctx context.Context, req SocialSecurityClaimingRequest) (SocialSecurityClaimingResult, error) {
	if err := ctx.Err(); err != nil {
		return SocialSecurityClaimingResult{}, err
	}
	if req.Scenario == "" {
		return CompareSocialSecurityClaiming(ctx, req)
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (SocialSecurityClaimingResult, error) {
		return compareSocialSecurityClaimingWithTx(ctx, tx, req)
	})
}

func compareSocialSecurityClaimingWithTx(ctx context.Context, tx household.Reader, req SocialSecurityClaimingRequest) (SocialSecurityClaimingResult, error) {
	var empty SocialSecurityClaimingResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if req.Scenario != "" {
		if req.Spouses != nil {
			return empty, contractjson.At("scenario", errors.New("supply either scenario or spouses, not both"))
		}
		if err := validScenarioID(req.Scenario); err != nil {
			return empty, contractjson.At("scenario", err)
		}
		stored, err := storage.Read(tx, req.Scenario)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return empty, &locatedError{pointer: "/scenario", cause: err}
			}
			return empty, err
		}
		plan, err := decodeStoredPlan(stored.Input)
		if err != nil {
			return empty, contractjson.At("scenario", err)
		}
		spouses, err := socialSecuritySpousesFromPlan(plan)
		if err != nil {
			return empty, contractjson.At("scenario", err)
		}
		req.Scenario = ""
		req.Spouses = spouses
	}
	return CompareSocialSecurityClaiming(ctx, req)
}

func socialSecuritySpousesFromPlan(plan Plan) ([]SocialSecurityClaimingSpouse, error) {
	if plan.HouseholdRMD == nil || plan.HouseholdRMD.SeniorDeductions == nil ||
		len(plan.HouseholdRMD.SeniorDeductions.TaxpayerBirthDates) < 1 ||
		len(plan.HouseholdRMD.SeniorDeductions.TaxpayerBirthDates) > 2 {
		return nil, errors.New("saved scenario must define one or two taxpayerBirthDates under householdRmd.seniorDeductions")
	}
	count := len(plan.HouseholdRMD.SeniorDeductions.TaxpayerBirthDates)
	startYear := int(plan.HouseholdRMD.FirstCalendarYear)
	if startYear < 1 {
		return nil, errors.New("saved scenario must define a positive householdRmd.firstCalendarYear")
	}
	if len(plan.SocialSecurity) != count {
		return nil, fmt.Errorf("saved scenario must define exactly %d socialSecurity entries, one per taxpayer", count)
	}
	if len(plan.Earners) > count {
		return nil, fmt.Errorf("saved scenario must describe at most %d earners", count)
	}
	deaths, err := claimingDeathMonths(plan.LifeEvents, startYear*12, count)
	if err != nil {
		return nil, err
	}

	earnerNames := make([]string, len(plan.Earners))
	for i, earner := range plan.Earners {
		if earner.Name != nil {
			earnerNames[i] = *earner.Name
		}
	}
	spouses := make([]SocialSecurityClaimingSpouse, count)
	for i, ss := range plan.SocialSecurity {
		idx := i
		if ss.EarnerIndex != nil {
			if *ss.EarnerIndex < 0 || int(*ss.EarnerIndex) >= count {
				if count == 1 {
					return nil, fmt.Errorf("socialSecurity[%d].earnerIndex must be 0", i)
				}
				return nil, fmt.Errorf("socialSecurity[%d].earnerIndex must be 0 or 1", i)
			}
			idx = int(*ss.EarnerIndex)
		} else if len(earnerNames) > 0 {
			name := ""
			if ss.Name != nil {
				name = *ss.Name
			}
			owner, err := validation.ImplicitBenefitOwner(earnerNames, name, ss.IsSpouse)
			if err != nil || owner != i {
				return nil, fmt.Errorf("socialSecurity[%d] needs an explicit earnerIndex because its saved owner does not match its position", i)
			}
		} else if ss.IsSpouse != nil && ((*ss.IsSpouse && i == 0) || (!*ss.IsSpouse && i == 1)) {
			return nil, fmt.Errorf("socialSecurity[%d] needs an explicit earnerIndex because its saved owner does not match its position", i)
		}
		if spouses[idx].MonthlyPIA != nil {
			return nil, fmt.Errorf("multiple socialSecurity entries for earner %d", idx)
		}
		spouse := SocialSecurityClaimingSpouse{
			BirthDate:  plan.HouseholdRMD.SeniorDeductions.TaxpayerBirthDates[idx],
			MonthlyPIA: &ss.MonthlyAmount,
			DeathMonth: deaths[idx],
		}
		w, err := claimWorkerDetails(spouse, idx)
		if err != nil {
			return nil, fmt.Errorf("saved earner %d: %v", idx, err)
		}
		// Only a fixed own-record amount at full retirement age supplies
		// the PIA directly. An adjusted award cannot be inverted exactly.
		fraMonths := w.retirementFRA - w.ageOrigin
		if math.Abs(ss.StartAge*12-float64(fraMonths)) > 1e-7 ||
			(ss.ClaimAge != nil && math.Abs(*ss.ClaimAge*12-float64(fraMonths)) > 1e-7) {
			return nil, fmt.Errorf("socialSecurity[%d] must supply a monthlyAmount at full retirement age (%d years %d months) for earner %d", i, fraMonths/12, fraMonths%12, idx)
		}
		if ss.FRA != nil && math.Abs(*ss.FRA*12-float64(fraMonths)) > 1e-7 {
			return nil, fmt.Errorf("socialSecurity[%d].fra does not match full retirement age (%d years %d months) for earner %d", i, fraMonths/12, fraMonths%12, idx)
		}
		if len(ss.EarningsHistory) > 0 || (ss.AIME != nil && ss.AIME.cents > 0) {
			return nil, fmt.Errorf("socialSecurity[%d] must supply a fixed monthlyAmount for earner %d", i, idx)
		}
		spouses[idx] = spouse
	}
	return spouses, nil
}

// An earner_death offset identifies a calendar month relative to the plan's January origin.
func claimingDeathMonths(events []LifeEvent, originMonth, count int) ([]string, error) {
	deaths := make([]string, count)
	for i, ev := range events {
		if ev.Type != LifeEventsTypeKindEarnerDeath {
			continue
		}
		idx := int(ev.EarnerIndex)
		if math.Trunc(ev.EarnerIndex) != ev.EarnerIndex || idx < 0 || idx >= count {
			if count == 1 {
				return nil, fmt.Errorf("lifeEvents[%d].earnerIndex must be 0 for earner_death", i)
			}
			return nil, fmt.Errorf("lifeEvents[%d].earnerIndex must be 0 or 1 for earner_death", i)
		}
		if deaths[idx] != "" {
			return nil, fmt.Errorf("multiple earner_death events for earner %d", idx)
		}
		if ev.Year < 0 {
			return nil, fmt.Errorf("lifeEvents[%d].year must be nonnegative", i)
		}
		months := ev.Year * 12
		if math.Abs(months-math.Round(months)) > 1e-7 {
			return nil, fmt.Errorf("lifeEvents[%d].year must identify a whole month for earner_death", i)
		}
		deaths[idx] = claimMonthName(originMonth + int(math.Round(months)))
	}
	for i := range count {
		if deaths[i] == "" {
			return nil, errors.New("saved scenario must define one earner_death life event for each taxpayer")
		}
	}
	return deaths, nil
}

// CompareSocialSecurityClaiming ranks gross benefits over the supplied lifetimes.
// An unsupported pair retains its dates and reasons and prevents selection of a winner.
func CompareSocialSecurityClaiming(ctx context.Context, req SocialSecurityClaimingRequest) (SocialSecurityClaimingResult, error) {
	var empty SocialSecurityClaimingResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if req.Scenario != "" {
		return empty, contractjson.At("scenario", errors.New("saved scenario requires a Household; use Household.CompareSocialSecurityClaiming"))
	}
	if len(req.Spouses) < 1 || len(req.Spouses) > 2 {
		return empty, contractjson.At("spouses", errors.New("supply one worker or two spouses in A/B order"))
	}
	workers := make([]claimWorker, len(req.Spouses))
	var reasons []SocialSecurityClaimingReason
	hasInsuredWorker := false
	for i, s := range req.Spouses {
		w, err := claimWorkerDetails(s, i)
		if err != nil {
			return empty, err
		}
		workers[i] = w
		if s.BirthDate < "1954-01-02" {
			reasons = append(reasons, SocialSecurityClaimingReason{"pre_deemed_filing_cohort", fmt.Sprintf("/spouses/%d/birthDate", i), "This birth cohort has additional claiming elections."})
		}
		if w.pia > 0 {
			hasInsuredWorker = true
		}
	}
	if !hasInsuredWorker {
		for i := range workers {
			reasons = append(reasons, SocialSecurityClaimingReason{"no_own_record", fmt.Sprintf("/spouses/%d/monthlyPia", i), "At least one spouse must have a positive own-record primary insurance amount."})
		}
	}
	for i, s := range req.SpecialCircumstances {
		msg, ok := claimingSpecialMessages[s]
		if !ok {
			return empty, claimField("specialCircumstances", i, "", "unknown special circumstance")
		}
		reasons = append(reasons, SocialSecurityClaimingReason{s, fmt.Sprintf("/specialCircumstances/%d", i), msg})
	}
	if math.IsNaN(req.AnnualRealDiscountRate) || req.AnnualRealDiscountRate < 0 || req.AnnualRealDiscountRate > 1 {
		return empty, contractjson.At("annualRealDiscountRate", errors.New("expected an effective annual decimal rate from 0 to 1"))
	}
	pairs, err := claimingPairs(req.ClaimPairs, len(workers))
	if err != nil {
		return empty, err
	}
	origin := workers[0].firstLegal
	lastDeath := workers[0].death
	if len(workers) == 2 {
		origin = min(origin, workers[1].firstLegal)
		firstDeath := min(workers[0].death, workers[1].death)
		lastDeath = max(workers[0].death, workers[1].death)
		if firstDeath < lastDeath && firstDeath < origin {
			survivor := workers[0]
			deceased := workers[1]
			if workers[1].death > firstDeath {
				survivor = workers[1]
				deceased = workers[0]
			}
			if deceased.pia > 0 && firstDeath >= survivor.ageOrigin+720 {
				origin = firstDeath
			}
		}
	}
	out := SocialSecurityClaimingResult{Status: "complete", ValuationMonth: claimMonthName(origin)}
	// All candidates share the same monthly discount factors and (62, 62) PV baseline.
	var weights claimingDiscounts
	if req.AnnualRealDiscountRate > 0 && len(reasons) == 0 && lastDeath > origin {
		weights = newClaimingDiscounts(req.AnnualRealDiscountRate, lastDeath-origin)
	}
	var baseline claimingBaseline
	best := 0
	for i, p := range pairs {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		row, err := claimingRow(ctx, p, workers, origin, reasons, weights, &baseline)
		if err != nil {
			return empty, err
		}
		out.Pairs = append(out.Pairs, row)
		if row.Status == "unsupported" {
			out.Status = "unsupported"
		} else if out.Status == "complete" && row.PresentValue.cents > out.Pairs[best].PresentValue.cents {
			best = i
		}
	}
	if out.Status == "complete" {
		out.BestPair = &pairs[best]
		out.ForecastInputs = exportSocialSecurityForecast(workers, origin, out.Pairs[best].Periods)
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	return out, nil
}
