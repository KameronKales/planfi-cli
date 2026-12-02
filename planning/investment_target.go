package planning

import (
	"context"
	"errors"
	"math/big"
	"strconv"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/projection"
)

// InvestmentTargetRequest models a single balance with a constant annual gross
// return, an effective annual asset fee and equal month-end contributions.
type InvestmentTargetRequest struct {
	AnnualInflation   float64                      `json:"annualInflation,omitempty"`
	ScheduledDeposits []ScheduledInvestmentDeposit `json:"scheduledDeposits,omitempty"`
	InitialBalance    USD                          `json:"initialBalance"`
	TargetBalance     USD                          `json:"targetBalance"`
	Months            int                          `json:"months"`
	AnnualReturn      float64                      `json:"annualReturn"`
	AnnualFee         float64                      `json:"annualFee,omitempty"`
}

// ScheduledInvestmentDeposit is a one-time deposit at the end of Month (1-based).
type ScheduledInvestmentDeposit struct {
	Month  int `json:"month"`
	Amount USD `json:"amount"`
}

func (d *ScheduledInvestmentDeposit) UnmarshalJSON(raw []byte) error {
	type wire ScheduledInvestmentDeposit
	var decoded wire
	if err := contractjson.Object(raw, &decoded); err != nil {
		return err
	}
	*d = ScheduledInvestmentDeposit(decoded)
	return nil
}

func (q *InvestmentTargetRequest) UnmarshalJSON(raw []byte) error {
	type wire InvestmentTargetRequest
	var decoded wire
	if err := contractjson.Object(raw, &decoded); err != nil {
		return err
	}
	*q = InvestmentTargetRequest(decoded)
	return nil
}

// InvestmentTargetResult gives the smallest whole-cent deposit that reaches
// the target when the closing balance is reported to the nearest cent.
type InvestmentTargetResult struct {
	TargetAtHorizon     USD `json:"targetAtHorizon"`
	MonthlyContribution USD `json:"monthlyContribution"`
	ProjectedBalance    USD `json:"projectedBalance"`
}

// InvestmentTarget calculates a savings goal without accessing household storage.
func InvestmentTarget(ctx context.Context, q InvestmentTargetRequest) (InvestmentTargetResult, error) {
	var result InvestmentTargetResult
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if q.InitialBalance.Cents() < 0 {
		return result, contractjson.At("initialBalance", errors.New("opening balance must be nonnegative"))
	}
	if q.TargetBalance.Cents() < 0 {
		return result, contractjson.At("targetBalance", errors.New("target balance must be nonnegative"))
	}
	if q.Months < 1 || q.Months > 1440 {
		return result, contractjson.At("months", errors.New("supply 1 through 1440 months"))
	}
	if !(q.AnnualReturn >= -1 && q.AnnualReturn <= 1) {
		return result, contractjson.At("annualReturn", errors.New("supply a finite annual fraction from -1 to 1"))
	}
	if !(q.AnnualFee >= 0 && q.AnnualFee <= 1) {
		return result, contractjson.At("annualFee", errors.New("supply a finite annual fraction from 0 to 1"))
	}

	if !(q.AnnualInflation > -1 && q.AnnualInflation <= 1) {
		return result, contractjson.At("annualInflation", errors.New("supply a finite annual inflation fraction greater than -1 and at most 1"))
	}
	priceFactor := projection.StockReturns{Ongoing: q.AnnualInflation}.Growth(0, float64(q.Months)/12)
	target := new(big.Float).SetPrec(256).SetInt64(q.TargetBalance.Cents())
	target.Mul(target, big.NewFloat(priceFactor)).Add(target, big.NewFloat(.5))
	nominal, _ := target.Int(nil)
	if !nominal.IsInt64() {
		return result, contractjson.At("targetBalance", errors.New("inflation-adjusted target exceeds USD range"))
	}
	targetCents := nominal.Int64()
	scheduled := make([]big.Float, q.Months)
	for i, d := range q.ScheduledDeposits {
		var err error
		switch {
		case d.Month < 1 || d.Month > q.Months:
			err = contractjson.At("month", errors.New("deposit month must be within the planning horizon"))
		case d.Amount.Cents() < 0:
			err = contractjson.At("amount", errors.New("scheduled deposit must be nonnegative"))
		}
		if err != nil {
			return result, contractjson.At("scheduledDeposits", contractjson.At(strconv.Itoa(i), err))
		}
		at := scheduled[d.Month-1].SetPrec(256)
		at.Add(at, new(big.Float).SetInt64(d.Amount.Cents()))
	}
	rates := projection.StockReturns{Ongoing: q.AnnualReturn, AnnualFee: q.AnnualFee}
	factor := big.NewFloat(rates.Growth(0, 1.0/12))
	// Work in cents, with guard digits for long horizons and large balances.
	// Each month grows the existing balance and adds one unit of new deposits.
	opening := new(big.Float).SetPrec(256).SetInt64(q.InitialBalance.Cents())
	deposits := new(big.Float).SetPrec(256)
	one := big.NewFloat(1)
	for month := range q.Months {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		opening.Mul(opening, factor).Add(opening, &scheduled[month])
		deposits.Mul(deposits, factor).Add(deposits, one)
	}
	closing := func(monthly int64) *big.Float {
		value := new(big.Float).SetPrec(256).SetInt64(monthly)
		return value.Mul(value, deposits).Add(value, opening)
	}

	// Half a cent below the target rounds up to it. A final deposit equal to
	// the target always suffices, even after a complete loss in every month.
	half := big.NewFloat(0.5)
	threshold := new(big.Float).SetPrec(256).SetInt64(targetCents)
	threshold.Sub(threshold, half)
	low, high := int64(0), targetCents
	for low < high {
		mid := low + (high-low)/2
		if closing(mid).Cmp(threshold) >= 0 {
			high = mid
		} else {
			low = mid + 1
		}
	}
	balance := closing(low)
	cents, _ := balance.Add(balance, half).Int(nil)
	if !cents.IsInt64() {
		return result, contractjson.Invalid(errors.New("projected balance exceeds USD range"))
	}
	return InvestmentTargetResult{TargetAtHorizon: USDFromCents(targetCents), MonthlyContribution: USDFromCents(low), ProjectedBalance: USDFromCents(cents.Int64())}, nil
}
