package planning

import (
	"errors"
	"fmt"
	"math"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	SpendingPolicyGuardrails         = "guardrails"
	SpendingPolicyVPW                = "vpw"
	SpendingPolicyPercentOfPortfolio = "percent_of_portfolio"
	SpendingPolicySmile              = "smile"

	defaultUpperGuardrail = 0.20
	defaultLowerGuardrail = 0.20
	defaultCutPct         = 0.10
	defaultRaisePct       = 0.10
	defaultVPWReturn      = 0.05
)

var defaultSmileBands = []SmileAgeBand{
	{MinAge: 0, Multiplier: 1.00},
	{MinAge: 75, Multiplier: 0.90},
	{MinAge: 85, Multiplier: 0.95},
}

// SmileAgeBand sets a real-spending multiplier relative to the baseline
// withdrawal schedule for retiree ages at or above MinAge until the next band.
type SmileAgeBand struct {
	MinAge     int     `json:"minAge"`
	Multiplier float64 `json:"multiplier"` // allow-float64: unitless real-spending multiplier relative to baseline withdrawal
}

func (b *SmileAgeBand) UnmarshalJSON(raw []byte) error {
	type wire struct {
		MinAge     *int     `json:"minAge"`
		Multiplier *float64 `json:"multiplier"` // allow-float64: unitless real-spending multiplier relative to baseline withdrawal
	}
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	if w.MinAge == nil {
		return contractjson.At("minAge", errors.New("minAge is required"))
	}
	if w.Multiplier == nil {
		return contractjson.At("multiplier", errors.New("multiplier is required"))
	}
	*b = SmileAgeBand{MinAge: *w.MinAge, Multiplier: *w.Multiplier}
	return nil
}

// SpendingPolicy configures a balance- or age-responsive withdrawal rule for
// retirement spending path stress testing. Omitting SpendingPolicy preserves
// fixed-schedule withdrawals byte-for-byte.
type SpendingPolicy struct {
	Kind             string         `json:"kind"`
	UpperGuardrail   *float64       `json:"upperGuardrail,omitempty"` // allow-float64: prosperity guardrail band fraction in (0,1)
	LowerGuardrail   *float64       `json:"lowerGuardrail,omitempty"` // allow-float64: capital-preservation guardrail band fraction in (0,1]
	CutPct           *float64       `json:"cutPct,omitempty"`         // allow-float64: capital-preservation spending cut fraction in [0,1)
	RaisePct         *float64       `json:"raisePct,omitempty"`       // allow-float64: prosperity spending raise fraction in [0,1]
	InflationFreeze  *bool          `json:"inflationFreeze,omitempty"`
	AnnualInflation  *float64       `json:"annualInflation,omitempty"` // allow-float64: annual inflation fraction in [0,1) used for real-dollar inflation-freeze rule
	HorizonGateYears *int           `json:"horizonGateYears,omitempty"`
	VPWReturn        *float64       `json:"vpwReturn,omitempty"`      // allow-float64: expected annual real return in (-1,1] for VPW annuity factor
	WithdrawalRate   *float64       `json:"withdrawalRate,omitempty"` // allow-float64: annual withdrawal rate fraction in (0,1] for percent_of_portfolio
	StartAge         *int           `json:"startAge,omitempty"`
	SmileBands       []SmileAgeBand `json:"smileBands,omitempty"`
	FloorMonthly     *USD           `json:"floorMonthly,omitempty"`
	CeilingMonthly   *USD           `json:"ceilingMonthly,omitempty"`
}

func (p *SpendingPolicy) UnmarshalJSON(raw []byte) error {
	type wire SpendingPolicy
	return contractjson.Object(raw, (*wire)(p))
}

func validateSpendingPolicy(p *SpendingPolicy) error {
	if p == nil {
		return nil
	}
	if p.FloorMonthly != nil {
		if _, err := pathInputDollars(*p.FloorMonthly); err != nil {
			return contractjson.At("floorMonthly", err)
		}
	}
	if p.CeilingMonthly != nil {
		if _, err := pathInputDollars(*p.CeilingMonthly); err != nil {
			return contractjson.At("ceilingMonthly", err)
		}
	}
	if p.FloorMonthly != nil && p.CeilingMonthly != nil && p.FloorMonthly.Cents() > p.CeilingMonthly.Cents() {
		return contractjson.At("floorMonthly", errors.New("floorMonthly must not exceed ceilingMonthly"))
	}

	if p.Kind != SpendingPolicyGuardrails {
		if p.UpperGuardrail != nil {
			return contractjson.At("upperGuardrail", errors.New("upperGuardrail is only valid when kind is guardrails"))
		}
		if p.LowerGuardrail != nil {
			return contractjson.At("lowerGuardrail", errors.New("lowerGuardrail is only valid when kind is guardrails"))
		}
		if p.CutPct != nil {
			return contractjson.At("cutPct", errors.New("cutPct is only valid when kind is guardrails"))
		}
		if p.RaisePct != nil {
			return contractjson.At("raisePct", errors.New("raisePct is only valid when kind is guardrails"))
		}
		if p.InflationFreeze != nil {
			return contractjson.At("inflationFreeze", errors.New("inflationFreeze is only valid when kind is guardrails"))
		}
		if p.AnnualInflation != nil {
			return contractjson.At("annualInflation", errors.New("annualInflation is only valid when kind is guardrails"))
		}
		if p.HorizonGateYears != nil {
			return contractjson.At("horizonGateYears", errors.New("horizonGateYears is only valid when kind is guardrails"))
		}
	}
	if p.Kind != SpendingPolicyVPW && p.VPWReturn != nil {
		return contractjson.At("vpwReturn", errors.New("vpwReturn is only valid when kind is vpw"))
	}
	if p.Kind != SpendingPolicyPercentOfPortfolio && p.WithdrawalRate != nil {
		return contractjson.At("withdrawalRate", errors.New("withdrawalRate is only valid when kind is percent_of_portfolio"))
	}
	if p.Kind != SpendingPolicySmile {
		if p.StartAge != nil {
			return contractjson.At("startAge", errors.New("startAge is only valid when kind is smile"))
		}
		if len(p.SmileBands) > 0 {
			return contractjson.At("smileBands", errors.New("smileBands is only valid when kind is smile"))
		}
	}

	switch p.Kind {
	case SpendingPolicyGuardrails:
		if p.UpperGuardrail != nil && !(*p.UpperGuardrail > 0 && *p.UpperGuardrail < 1) {
			return contractjson.At("upperGuardrail", errors.New("use a finite fraction greater than 0 and less than 1"))
		}
		if p.LowerGuardrail != nil && !(*p.LowerGuardrail > 0 && *p.LowerGuardrail <= 1) {
			return contractjson.At("lowerGuardrail", errors.New("use a finite fraction greater than 0 and at most 1"))
		}
		if p.CutPct != nil && !(*p.CutPct >= 0 && *p.CutPct < 1) {
			return contractjson.At("cutPct", errors.New("use a finite fraction from 0 through less than 1"))
		}
		if p.RaisePct != nil && !(*p.RaisePct >= 0 && *p.RaisePct <= 1) {
			return contractjson.At("raisePct", errors.New("use a finite fraction from 0 through 1"))
		}
		if p.AnnualInflation != nil && !(*p.AnnualInflation >= 0 && *p.AnnualInflation < 1) {
			return contractjson.At("annualInflation", errors.New("use a finite fraction from 0 through less than 1"))
		}
		if p.HorizonGateYears != nil && (*p.HorizonGateYears < 0 || *p.HorizonGateYears > 100) {
			return contractjson.At("horizonGateYears", errors.New("use an integer from 0 through 100"))
		}
	case SpendingPolicyVPW:
		if p.VPWReturn != nil && !(*p.VPWReturn > -1 && *p.VPWReturn <= 1) {
			return contractjson.At("vpwReturn", errors.New("use a finite annual real return greater than -1 and at most 1"))
		}
	case SpendingPolicyPercentOfPortfolio:
		if p.WithdrawalRate == nil || !(*p.WithdrawalRate > 0 && *p.WithdrawalRate <= 1) {
			return contractjson.At("withdrawalRate", errors.New("supply a finite annual withdrawal rate greater than 0 and at most 1"))
		}
	case SpendingPolicySmile:
		if p.StartAge == nil || *p.StartAge < 0 || *p.StartAge > 120 {
			return contractjson.At("startAge", errors.New("supply an integer startAge from 0 through 120"))
		}
		for i, band := range p.SmileBands {
			if band.MinAge < 0 || band.MinAge > 120 {
				return contractjson.At("smileBands", contractjson.At(fmt.Sprint(i), contractjson.At("minAge", errors.New("use an integer minAge from 0 through 120"))))
			}
			if i > 0 && band.MinAge <= p.SmileBands[i-1].MinAge {
				return contractjson.At("smileBands", contractjson.At(fmt.Sprint(i), contractjson.At("minAge", errors.New("smileBands minAge values must be strictly increasing"))))
			}
			if !(band.Multiplier >= 0 && band.Multiplier <= 5) {
				return contractjson.At("smileBands", contractjson.At(fmt.Sprint(i), contractjson.At("multiplier", errors.New("use a finite multiplier from 0 through 5"))))
			}
		}
	default:
		return contractjson.At("kind", errors.New("kind must be guardrails, vpw, percent_of_portfolio, or smile"))
	}
	return nil
}

func clampMonthlyCents(cents int64, p *SpendingPolicy) int64 {
	if cents < 0 {
		cents = 0
	}
	if p.FloorMonthly != nil && cents < p.FloorMonthly.Cents() {
		cents = p.FloorMonthly.Cents()
	}
	if p.CeilingMonthly != nil && cents > p.CeilingMonthly.Cents() {
		cents = p.CeilingMonthly.Cents()
	}
	return cents
}

func smileMultiplier(bands []SmileAgeBand, age int) float64 {
	mult := 1.0
	for _, band := range bands {
		if age >= band.MinAge {
			mult = band.Multiplier
		} else {
			break
		}
	}
	return mult
}

type dynamicPathOutcome struct {
	outcome       SpendingPathOutcome
	unpaidDollars float64
}

func runDynamicSpendingPath(
	id string,
	startingBalance USD,
	baselineWithdrawals []USD,
	equityReturns RealReturns,
	bondReturns RealReturns,
	options engine.BacktestOptions,
	policy *SpendingPolicy,
) (dynamicPathOutcome, error) {
	var empty dynamicPathOutcome
	h := engine.History{MonthlyReturns: equityReturns, BondReturns: bondReturns, YearlyDates: []string{"2000"}}
	factors, err := h.GrowthFactors(options)
	if err != nil {
		return empty, err
	}
	months := len(baselineWithdrawals)
	balance := float64(startingBalance.Cents()) / 100.0
	maxScale := balance
	for _, w := range baselineWithdrawals {
		if wd := float64(w.Cents()) / 100.0; wd > maxScale {
			maxScale = wd
		}
	}
	if policy.CeilingMonthly != nil {
		if cd := float64(policy.CeilingMonthly.Cents()) / 100.0; cd > maxScale {
			maxScale = cd
		}
	}
	if policy.FloorMonthly != nil {
		if fd := float64(policy.FloorMonthly.Cents()) / 100.0; fd > maxScale {
			maxScale = fd
		}
	}
	tolerance := min(1e-8, 4*(math.Nextafter(1, 2)-1)*maxScale*float64(months))

	// Policy parameters and state.
	upperBand := defaultUpperGuardrail
	lowerBand := defaultLowerGuardrail
	cutPct := defaultCutPct
	raisePct := defaultRaisePct
	freezeEnabled := true
	annualInflation := 0.0
	horizonGateYears := 0
	vpwReturn := defaultVPWReturn
	withdrawalRate := 0.0
	bands := defaultSmileBands
	startAge := 0

	switch policy.Kind {
	case SpendingPolicyGuardrails:
		if policy.UpperGuardrail != nil {
			upperBand = *policy.UpperGuardrail
		}
		if policy.LowerGuardrail != nil {
			lowerBand = *policy.LowerGuardrail
		}
		if policy.CutPct != nil {
			cutPct = *policy.CutPct
		}
		if policy.RaisePct != nil {
			raisePct = *policy.RaisePct
		}
		if policy.InflationFreeze != nil {
			freezeEnabled = *policy.InflationFreeze
		}
		if policy.AnnualInflation != nil {
			annualInflation = *policy.AnnualInflation
		}
		if policy.HorizonGateYears != nil {
			horizonGateYears = *policy.HorizonGateYears
		}
	case SpendingPolicyVPW:
		if policy.VPWReturn != nil {
			vpwReturn = *policy.VPWReturn
		}
	case SpendingPolicyPercentOfPortfolio:
		withdrawalRate = *policy.WithdrawalRate
	case SpendingPolicySmile:
		startAge = *policy.StartAge
		if len(policy.SmileBands) > 0 {
			bands = policy.SmileBands
		}
	}

	var (
		currentMonthlyCents int64
		initialRate         float64
		hasInitialRate      bool
		yearReturnFactor    = 1.0
	)
	if policy.Kind == SpendingPolicyGuardrails {
		currentMonthlyCents = clampMonthlyCents(baselineWithdrawals[0].Cents(), policy)
		if balance > 0 && currentMonthlyCents > 0 {
			initialRate = (float64(currentMonthlyCents*12) / 100.0) / balance
			hasInitialRate = true
		}
	}

	var (
		carry               float64
		funded              = true
		monthsFunded        = 0
		firstShortfall      float64
		totalUnpaidDollars  float64
		unpaidComp          float64
		totalDeliveredCents int64
		minDeliveredCents   int64
		maxSpendingCutPct   float64
	)

	for m := 0; m < months; m++ {
		if m%12 == 0 {
			switch policy.Kind {
			case SpendingPolicyGuardrails:
				if m > 0 {
					priorYearNegative := yearReturnFactor < 1.0-1e-12
					yearReturnFactor = 1.0
					tentativeCents := currentMonthlyCents
					tentativeAnnual := float64(tentativeCents*12) / 100.0

					// Guyton-Klinger inflation-freeze rule: skip inflation adjustment
					// (reducing real spending by 1/(1+annualInflation)) after a negative
					// portfolio return year when current withdrawal rate exceeds initial rate.
					rateAboveInitial := hasInitialRate && (balance <= 0 || tentativeAnnual/balance > initialRate*(1+1e-12))
					if freezeEnabled && annualInflation > 0 && priorYearNegative && rateAboveInitial {
						frozen, err := projectedUSD(float64(tentativeCents) / (100.0 * (1.0 + annualInflation)))
						if err != nil {
							return empty, err
						}
						tentativeCents = frozen.Cents()
						tentativeAnnual = float64(tentativeCents*12) / 100.0
					}

					nextCents := tentativeCents
					if hasInitialRate {
						remainingMonths := months - m
						cutThreshold := initialRate * (1.0 + lowerBand)
						raiseThreshold := initialRate * (1.0 - upperBand)
						cutTriggered := balance <= 0 || tentativeAnnual/balance > cutThreshold*(1+1e-12)
						raiseTriggered := balance > 0 && tentativeAnnual/balance < raiseThreshold*(1-1e-12)
						if cutTriggered && remainingMonths > horizonGateYears*12 {
							cutUSD, err := projectedUSD(float64(tentativeCents) * (1.0 - cutPct) / 100.0)
							if err != nil {
								return empty, err
							}
							nextCents = cutUSD.Cents()
						} else if raiseTriggered {
							raiseUSD, err := projectedUSD(float64(tentativeCents) * (1.0 + raisePct) / 100.0)
							if err != nil {
								return empty, err
							}
							nextCents = raiseUSD.Cents()
						}
					}
					currentMonthlyCents = clampMonthlyCents(nextCents, policy)
				}
			case SpendingPolicyVPW:
				remainingMonths := months - m
				var monthlyDollars float64
				if balance > 0 {
					if remainingMonths <= 12 {
						monthlyDollars = balance / float64(remainingMonths)
					} else {
						remYears := float64(remainingMonths) / 12.0
						if vpwReturn == 0 {
							monthlyDollars = balance / float64(remainingMonths)
						} else {
							// Annuity-due VPW rate: r / ((1 + r) * (1 - (1 + r)^(-n))).
							rate := vpwReturn / ((1.0 + vpwReturn) * (1.0 - math.Pow(1.0+vpwReturn, -remYears)))
							monthlyDollars = (balance * rate) / 12.0
						}
					}
				}
				targetUSD, err := projectedUSD(monthlyDollars)
				if err != nil {
					return empty, err
				}
				currentMonthlyCents = clampMonthlyCents(targetUSD.Cents(), policy)
			case SpendingPolicyPercentOfPortfolio:
				var monthlyDollars float64
				if balance > 0 {
					monthlyDollars = (balance * withdrawalRate) / 12.0
				}
				targetUSD, err := projectedUSD(monthlyDollars)
				if err != nil {
					return empty, err
				}
				currentMonthlyCents = clampMonthlyCents(targetUSD.Cents(), policy)
			}
		}

		targetCents := currentMonthlyCents
		if policy.Kind == SpendingPolicySmile {
			age := startAge + m/12
			mult := smileMultiplier(bands, age)
			targetUSD, err := projectedUSD(float64(baselineWithdrawals[m].Cents()) * mult / 100.0)
			if err != nil {
				return empty, err
			}
			targetCents = clampMonthlyCents(targetUSD.Cents(), policy)
		}

		gross := factors[m]
		yearReturnFactor *= gross
		available := max(0, balance*gross)
		targetDollars := float64(targetCents) / 100.0
		remaining := available - targetDollars
		carry = carry*max(0, gross) + ((available - remaining) - targetDollars)
		nextBalance := remaining + carry
		carry -= nextBalance - remaining

		var deliveredCents int64
		if nextBalance < -tolerance {
			shortfall := -nextBalance
			if funded {
				funded = false
				monthsFunded = m
				firstShortfall = shortfall
			}
			availUSD, err := projectedUSD(available)
			if err != nil {
				return empty, err
			}
			deliveredCents = min(availUSD.Cents(), targetCents)
			if deliveredCents < 0 {
				deliveredCents = 0
			}
			y := shortfall - unpaidComp
			t := totalUnpaidDollars + y
			unpaidComp = (t - totalUnpaidDollars) - y
			totalUnpaidDollars = t
			balance, carry = 0, 0
		} else {
			deliveredCents = targetCents
			if math.Abs(nextBalance) <= tolerance {
				balance, carry = 0, 0
			} else {
				balance = nextBalance
			}
		}

		totalDeliveredCents += deliveredCents
		if m == 0 || deliveredCents < minDeliveredCents {
			minDeliveredCents = deliveredCents
		}
		if baseCents := baselineWithdrawals[m].Cents(); baseCents > 0 && deliveredCents < baseCents {
			cut := float64(baseCents-deliveredCents) / float64(baseCents)
			if cut > maxSpendingCutPct {
				maxSpendingCutPct = cut
			}
		}
	}

	if funded {
		monthsFunded = months
	}
	endingUSD, err := projectedUSD(balance)
	if err != nil {
		return empty, err
	}
	totalUnpaidUSD, err := projectedUSD(totalUnpaidDollars)
	if err != nil {
		return empty, err
	}
	firstShortfallUSD, err := projectedUSD(firstShortfall)
	if err != nil {
		return empty, err
	}
	minMonthlyUSD := USDFromCents(minDeliveredCents)
	totalDeliveredUSD := USDFromCents(totalDeliveredCents)
	maxCut := maxSpendingCutPct

	row := SpendingPathOutcome{
		ID:                     id,
		Funded:                 funded,
		MonthsFunded:           monthsFunded,
		FirstShortfall:         firstShortfallUSD,
		TotalUnpaid:            totalUnpaidUSD,
		EndingBalance:          endingUSD,
		MaxMarketDrawdown:      engine.MarketDrawdown(factors),
		MinMonthlySpending:     &minMonthlyUSD,
		TotalSpendingDelivered: &totalDeliveredUSD,
		MaxSpendingCutPct:      &maxCut,
	}
	if !funded {
		firstMonth := monthsFunded + 1
		row.FirstUnfundedMonth = &firstMonth
	}
	return dynamicPathOutcome{outcome: row, unpaidDollars: totalUnpaidDollars}, nil
}
