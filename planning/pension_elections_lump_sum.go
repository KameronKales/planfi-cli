package planning

import (
	"fmt"
	"math"
	"math/big"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const (
	pensionIRALabel                = "Lump-Sum Rollover to Traditional IRA"
	pensionCashOutLabel            = "Direct Taxable Lump-Sum Cash-Out"
	pensionEarlyWithdrawalPenBps   = 1000
	pensionMandatoryWithholdingBps = 2000
	pensionMinIRRBps               = -9999
	pensionMaxIRRBps               = 100000
)

type pensionAnnuitySeries struct {
	gross       []int64
	afterTax    []int64
	cumAfterTax []int64
}

type pensionIRASimulationResult struct {
	outcome       PensionOptionOutcome
	depletionAge  *int
	depletionYear *int
}

// evaluatePensionLumpSumComparison computes per-annuity lumpSumComparison metrics
// against the offered lump sum rolled into a Traditional IRA, and returns the
// matched-IRA simulation result so the benchmark option can reuse it for the
// standalone lump_sum_ira_rollover outcome without duplicating work.
func evaluatePensionLumpSumComparison(
	resolved pensionResolvedRequest,
	annuityOutcome PensionOptionOutcome,
	series pensionAnnuitySeries,
	primaryDeathYear int,
	spouseDeathYear *int,
	yearCtxs []pensionYearTaxContext,
	includeIRAYearlyRows bool,
) (*PensionLumpSumComparison, pensionIRASimulationResult, error) {
	lumpSumCents := *resolved.lumpSumCents

	preTaxIRR := pensionSolveIRRBps(lumpSumCents, series.gross)

	// Compute the unbounded pre-tax IRA draw W_match_t needed to match each
	// year's annuity after-tax cash flow N_t (including any early-withdrawal
	// penalty, ignoring RMDs and balance depletion).
	matchGrossFlows := make([]int64, len(yearCtxs))
	for i, tc := range yearCtxs {
		wMatch, err := pensionSolveIRAGrossUnbounded(resolved, tc, series.afterTax[i], series.gross[i])
		if err != nil {
			return nil, pensionIRASimulationResult{}, err
		}
		matchGrossFlows[i] = wMatch
	}
	iraRepReturn := pensionSolveIRRBps(lumpSumCents, matchGrossFlows)

	// Cumulative pre-tax break-even age: first year where cumulative annuity
	// pre-tax cash flow reaches or exceeds the lump sum.
	var cumPreTaxBreakEvenAge *int
	var cumGross int64
	for i, g := range series.gross {
		var err error
		cumGross, err = pensionCheckedAddInt64(cumGross, g)
		if err != nil {
			return nil, pensionIRASimulationResult{}, err
		}
		if cumGross >= lumpSumCents {
			age := yearCtxs[i].primaryAge
			cumPreTaxBreakEvenAge = &age
			break
		}
	}

	sim, err := simulatePensionIRARollover(
		resolved,
		series.afterTax,
		primaryDeathYear,
		spouseDeathYear,
		yearCtxs,
		includeIRAYearlyRows,
	)
	if err != nil {
		return nil, pensionIRASimulationResult{}, err
	}

	pvDelta, err := pensionCheckedSubInt64(
		annuityOutcome.AfterTaxPresentValue.Cents(),
		sim.outcome.AfterTaxPresentValue.Cents(),
	)
	if err != nil {
		return nil, pensionIRASimulationResult{}, err
	}

	comp := &PensionLumpSumComparison{
		PreTaxImpliedIRRBps:                 preTaxIRR,
		IRAReplicationReturnBps:             iraRepReturn,
		CumulativePreTaxBreakEvenAge:        cumPreTaxBreakEvenAge,
		LumpSumDepletionAge:                 sim.depletionAge,
		LumpSumDepletionYear:                sim.depletionYear,
		TerminalIRABalanceIfMatched:         sim.outcome.TerminalPretaxBalance,
		TerminalIRAAfterTaxBequestIfMatched: sim.outcome.TerminalAfterTaxBequest,
		AfterTaxPVDeltaVsMatchedIRA:         USDFromCents(pvDelta),
	}
	return comp, sim, nil
}

// simulatePensionIRARollover models a direct IRC §402(c) rollover of lumpSum
// into a Traditional IRA (zero tax/penalty at rollover), annual RMDs on opening
// balance via Table II (>10 yr younger sole spouse) / Table III and IRC
// §408(d)(3)(C) spousal treat-as-own after primary death, tax-deferred growth,
// exact cent binary-search gross-up to match targetNetSeries, shortfall and
// depletion tracking, terminal after-tax bequest, and exact rational PV.
func simulatePensionIRARollover(
	resolved pensionResolvedRequest,
	targetNetSeries []int64,
	primaryDeathYear int,
	spouseDeathYear *int,
	yearCtxs []pensionYearTaxContext,
	includeYearlyRows bool,
) (pensionIRASimulationResult, error) {
	numYears := len(yearCtxs)
	afterTaxCFs := make([]int64, numYears)
	var rows []PensionYearlyRow
	if includeYearlyRows {
		rows = make([]PensionYearlyRow, 0, numYears)
	}

	balance := *resolved.lumpSumCents
	var cumGross, cumTax, cumPenalty, cumNet int64
	var firstYearPrimaryMo int64
	var firstYearSurvMo *USD
	var firstYearSurvNet *USD
	var depletionAge *int
	var depletionYear *int

	hasPostPrimarySurvivorYear := resolved.hasSpouse && spouseDeathYear != nil && *spouseDeathYear > primaryDeathYear

	for i, tc := range yearCtxs {
		requiredRMD, err := pensionRequiredRMDCents(resolved, tc, balance)
		if err != nil {
			return pensionIRASimulationResult{}, err
		}

		growth, err := specialist.MulBpsHalfUp(balance, resolved.annualReturnBps)
		if err != nil {
			return pensionIRASimulationResult{}, err
		}
		preWithdrawal, err := pensionCheckedAddInt64(balance, growth)
		if err != nil {
			return pensionIRASimulationResult{}, err
		}

		targetNet := targetNetSeries[i]
		targetGross, err := pensionSolveIRAGrossBounded(resolved, tc, targetNet, preWithdrawal)
		if err != nil {
			return pensionIRASimulationResult{}, err
		}

		grossWithdrawal := max(targetGross, requiredRMD)
		if grossWithdrawal > preWithdrawal {
			grossWithdrawal = preWithdrawal
		}

		incTax, err := pensionIncrementalFederalTax(tc, grossWithdrawal)
		if err != nil {
			return pensionIRASimulationResult{}, err
		}
		penalty, err := pensionIRAEarlyPenaltyCents(resolved, tc, grossWithdrawal)
		if err != nil {
			return pensionIRASimulationResult{}, err
		}
		net, err := pensionCheckedSubInt64(grossWithdrawal, incTax)
		if err != nil {
			return pensionIRASimulationResult{}, err
		}
		net, err = pensionCheckedSubInt64(net, penalty)
		if err != nil {
			return pensionIRASimulationResult{}, err
		}

		balance, err = pensionCheckedSubInt64(preWithdrawal, grossWithdrawal)
		if err != nil {
			return pensionIRASimulationResult{}, err
		}

		var shortfall int64
		if targetNet > net {
			shortfall, err = pensionCheckedSubInt64(targetNet, net)
			if err != nil {
				return pensionIRASimulationResult{}, err
			}
			if depletionYear == nil {
				dAge := tc.primaryAge
				dYear := tc.calendarYear
				depletionAge = &dAge
				depletionYear = &dYear
			}
		}

		cumGross, err = pensionCheckedAddInt64(cumGross, grossWithdrawal)
		if err != nil {
			return pensionIRASimulationResult{}, err
		}
		cumTax, err = pensionCheckedAddInt64(cumTax, incTax)
		if err != nil {
			return pensionIRASimulationResult{}, err
		}
		cumPenalty, err = pensionCheckedAddInt64(cumPenalty, penalty)
		if err != nil {
			return pensionIRASimulationResult{}, err
		}
		cumNet, err = pensionCheckedAddInt64(cumNet, net)
		if err != nil {
			return pensionIRASimulationResult{}, err
		}
		afterTaxCFs[i] = net

		if i == 0 {
			firstYearPrimaryMo, err = roundHalfAwayFromZero(big.NewInt(grossWithdrawal), big.NewInt(12))
			if err != nil {
				return pensionIRASimulationResult{}, err
			}
		}
		if hasPostPrimarySurvivorYear && tc.calendarYear == primaryDeathYear+1 {
			survMoCents, err := roundHalfAwayFromZero(big.NewInt(grossWithdrawal), big.NewInt(12))
			if err != nil {
				return pensionIRASimulationResult{}, err
			}
			moUSD := USDFromCents(survMoCents)
			netUSD := USDFromCents(net)
			firstYearSurvMo = &moUSD
			firstYearSurvNet = &netUSD
		}

		if includeYearlyRows {
			var sAgePtr *int
			var sAlivePtr *bool
			if resolved.hasSpouse {
				sAge := tc.spouseAge
				sAlive := tc.spouseAlive
				sAgePtr = &sAge
				sAlivePtr = &sAlive
			}
			rmdUSD := USDFromCents(requiredRMD)
			shortfallUSD := USDFromCents(shortfall)
			rows = append(rows, PensionYearlyRow{
				CalendarYear:               tc.calendarYear,
				PrimaryAge:                 tc.primaryAge,
				SpouseAge:                  sAgePtr,
				PrimaryAlive:               tc.primaryAlive,
				SpouseAlive:                sAlivePtr,
				FilingStatus:               tc.filingStatus,
				EligibleSeniors:            tc.eligibleSeniors,
				OtherOrdinaryIncome:        USDFromCents(tc.otherOrdinaryCents),
				GrossCashFlow:              USDFromCents(grossWithdrawal),
				RequiredRMD:                &rmdUSD,
				IncrementalFederalTax:      USDFromCents(incTax),
				EarlyWithdrawalPenalty:     USDFromCents(penalty),
				AfterTaxCashFlow:           USDFromCents(net),
				CumulativeAfterTaxCashFlow: USDFromCents(cumNet),
				ShortfallAfterTax:          &shortfallUSD,
				EndingPretaxBalance:        USDFromCents(balance),
			})
		}
	}

	terminalTax, err := specialist.MulBpsHalfUp(balance, resolved.terminalPretaxTaxRateBps)
	if err != nil {
		return pensionIRASimulationResult{}, err
	}
	terminalBequest, err := pensionCheckedSubInt64(balance, terminalTax)
	if err != nil {
		return pensionIRASimulationResult{}, err
	}
	totalAfterTax, err := pensionCheckedAddInt64(cumNet, terminalBequest)
	if err != nil {
		return pensionIRASimulationResult{}, err
	}
	pvCents, err := pensionPresentValueCents(afterTaxCFs, terminalBequest, resolved.discountRateBps)
	if err != nil {
		return pensionIRASimulationResult{}, err
	}

	outcome := PensionOptionOutcome{
		OptionID:                        PensionOptionIDLumpSumIRARollover,
		Kind:                            PensionOptionKindLumpSumIRARollover,
		Label:                           pensionIRALabel,
		CumulativePreTaxCashFlow:        USDFromCents(cumGross),
		CumulativeFederalTax:            USDFromCents(cumTax),
		CumulativeEarlyPenalty:          USDFromCents(cumPenalty),
		CumulativeAfterTaxCashFlow:      USDFromCents(cumNet),
		TerminalPretaxBalance:           USDFromCents(balance),
		TerminalAfterTaxBequest:         USDFromCents(terminalBequest),
		TotalAfterTaxValue:              USDFromCents(totalAfterTax),
		AfterTaxPresentValue:            USDFromCents(pvCents),
		FirstYearPrimaryMonthlyGross:    USDFromCents(firstYearPrimaryMo),
		FirstYearSurvivorMonthlyGross:   firstYearSurvMo,
		FirstYearSurvivorAnnualAfterTax: firstYearSurvNet,
		YearlyRows:                      rows,
	}
	return pensionIRASimulationResult{
		outcome:       outcome,
		depletionAge:  depletionAge,
		depletionYear: depletionYear,
	}, nil
}

// pensionRequiredRMDCents computes the annual required minimum distribution on
// opening balance B_t using SECURE 2.0 start ages (73/75), IRS Pub. 590-B Table
// II (>10 yr younger sole spouse) or Table III while the primary owner is alive,
// and IRC §408(d)(3)(C) spousal rollover treat-as-own (Table III once spouse
// reaches spouseRMDStartAge) in calendar years after primary death.
func pensionRequiredRMDCents(resolved pensionResolvedRequest, tc pensionYearTaxContext, openingBalance int64) (int64, error) {
	if openingBalance <= 0 {
		return 0, nil
	}
	var divisorTenths int64
	var ok bool
	switch {
	case tc.primaryAlive:
		if tc.primaryAge < resolved.primaryRMDStartAge {
			return 0, nil
		}
		ownerAge := min(tc.primaryAge, pensionMaxDeathAge)
		soleSpouse := resolved.hasSpouse && tc.spouseAlive
		spouseAge := 0
		if soleSpouse {
			spouseAge = min(max(tc.spouseAge, 0), pensionMaxDeathAge)
		}
		_, divisorTenths, ok = specialist.RMDLifetimeDivisorTenths(ownerAge, soleSpouse, spouseAge)
		if !ok {
			return 0, fmt.Errorf("missing RMD lifetime divisor for primary age %d (soleSpouse=%v, spouseAge=%d)", ownerAge, soleSpouse, spouseAge)
		}
	case resolved.hasSpouse && tc.spouseAlive && resolved.spouseRMDStartAge != nil:
		if tc.spouseAge < *resolved.spouseRMDStartAge {
			return 0, nil
		}
		ownerAge := min(tc.spouseAge, pensionMaxDeathAge)
		_, divisorTenths, ok = specialist.RMDLifetimeDivisorTenths(ownerAge, false, 0)
		if !ok {
			return 0, fmt.Errorf("missing RMD Table III divisor for surviving spouse age %d", ownerAge)
		}
	default:
		return 0, nil
	}

	num := new(big.Int).Mul(big.NewInt(openingBalance), big.NewInt(10))
	return roundHalfAwayFromZero(num, big.NewInt(divisorTenths))
}

// pensionIsPre59Half reports whether a participant born on birth has NOT yet
// attained age 59.5 by December 31 of calendarYear.
func pensionIsPre59Half(birth time.Time, calendarYear int) bool {
	return retirement.Age59AndHalf(birth).After(time.Date(calendarYear, time.December, 31, 0, 0, 0, 0, time.UTC))
}

// pensionIRAEarlyPenaltyCents returns the 10% IRC §72(t) early-withdrawal
// penalty on Traditional IRA withdrawals while the primary participant is
// alive and has not reached age 59.5 by December 31 of the calendar year.
// IRC §72(t)(2)(A)(v) Rule of 55 never exempts Traditional IRA distributions,
// and post-death survivor withdrawals incur 0% penalty under IRC §72(t)(2)(A)(ii).
func pensionIRAEarlyPenaltyCents(resolved pensionResolvedRequest, tc pensionYearTaxContext, grossCents int64) (int64, error) {
	if grossCents <= 0 || !tc.primaryAlive {
		return 0, nil
	}
	if !pensionIsPre59Half(resolved.primaryBirth, tc.calendarYear) {
		return 0, nil
	}
	return specialist.MulBpsHalfUp(grossCents, pensionEarlyWithdrawalPenBps)
}

// evaluatePensionTaxableCashOut models an opt-in direct taxable lump-sum
// distribution from the employer pension plan at t=0 (commencementYear),
// applying year-0 incremental ordinary federal tax, the 10% IRC §72(t) penalty
// unless age >= 59.5 by Dec 31 or separatedAtOrAfterAge55 (IRC §72(t)(2)(A)(v)
// Rule of 55), and separate informational 20% IRC §3405(c) mandatory withholding.
func evaluatePensionTaxableCashOut(
	resolved pensionResolvedRequest,
	primaryDeathYear int,
	spouseDeathYear *int,
	yearCtxs []pensionYearTaxContext,
	includeYearlyRows bool,
) (PensionOptionOutcome, error) {
	lumpSumCents := *resolved.lumpSumCents
	tc0 := yearCtxs[0]

	incTax, err := pensionIncrementalFederalTax(tc0, lumpSumCents)
	if err != nil {
		return PensionOptionOutcome{}, err
	}

	var earlyPenalty int64
	ruleOf55Applied := false
	if pensionIsPre59Half(resolved.primaryBirth, resolved.commencementYear) {
		if resolved.separatedAtOrAfterAge55 {
			ruleOf55Applied = true
		} else {
			earlyPenalty, err = specialist.MulBpsHalfUp(lumpSumCents, pensionEarlyWithdrawalPenBps)
			if err != nil {
				return PensionOptionOutcome{}, err
			}
		}
	}

	mandatoryWithholding, err := specialist.MulBpsHalfUp(lumpSumCents, pensionMandatoryWithholdingBps)
	if err != nil {
		return PensionOptionOutcome{}, err
	}
	totalTaxAndPenalty, err := pensionCheckedAddInt64(incTax, earlyPenalty)
	if err != nil {
		return PensionOptionOutcome{}, err
	}
	taxSettlement, err := pensionCheckedSubInt64(totalTaxAndPenalty, mandatoryWithholding)
	if err != nil {
		return PensionOptionOutcome{}, err
	}
	netProceeds, err := pensionCheckedSubInt64(lumpSumCents, totalTaxAndPenalty)
	if err != nil {
		return PensionOptionOutcome{}, err
	}

	var firstYearSurvMo *USD
	var firstYearSurvNet *USD
	if resolved.hasSpouse && spouseDeathYear != nil && *spouseDeathYear > primaryDeathYear {
		zeroMo := USDFromCents(0)
		zeroNet := USDFromCents(0)
		firstYearSurvMo = &zeroMo
		firstYearSurvNet = &zeroNet
	}

	var rows []PensionYearlyRow
	if includeYearlyRows {
		rows = make([]PensionYearlyRow, 0, len(yearCtxs))
		for i, tc := range yearCtxs {
			var sAgePtr *int
			var sAlivePtr *bool
			if resolved.hasSpouse {
				sAge := tc.spouseAge
				sAlive := tc.spouseAlive
				sAgePtr = &sAge
				sAlivePtr = &sAlive
			}
			var gross, tax, pen, net int64
			if i == 0 {
				gross = lumpSumCents
				tax = incTax
				pen = earlyPenalty
				net = netProceeds
			}
			rows = append(rows, PensionYearlyRow{
				CalendarYear:               tc.calendarYear,
				PrimaryAge:                 tc.primaryAge,
				SpouseAge:                  sAgePtr,
				PrimaryAlive:               tc.primaryAlive,
				SpouseAlive:                sAlivePtr,
				FilingStatus:               tc.filingStatus,
				EligibleSeniors:            tc.eligibleSeniors,
				OtherOrdinaryIncome:        USDFromCents(tc.otherOrdinaryCents),
				GrossCashFlow:              USDFromCents(gross),
				IncrementalFederalTax:      USDFromCents(tax),
				EarlyWithdrawalPenalty:     USDFromCents(pen),
				AfterTaxCashFlow:           USDFromCents(net),
				CumulativeAfterTaxCashFlow: USDFromCents(netProceeds),
				EndingPretaxBalance:        USDFromCents(0),
			})
		}
	}

	return PensionOptionOutcome{
		OptionID:                        PensionOptionIDLumpSumTaxableCashOut,
		Kind:                            PensionOptionKindLumpSumTaxableCashOut,
		Label:                           pensionCashOutLabel,
		CumulativePreTaxCashFlow:        USDFromCents(lumpSumCents),
		CumulativeFederalTax:            USDFromCents(incTax),
		CumulativeEarlyPenalty:          USDFromCents(earlyPenalty),
		CumulativeAfterTaxCashFlow:      USDFromCents(netProceeds),
		TerminalPretaxBalance:           USDFromCents(0),
		TerminalAfterTaxBequest:         USDFromCents(0),
		TotalAfterTaxValue:              USDFromCents(netProceeds),
		AfterTaxPresentValue:            USDFromCents(netProceeds),
		FirstYearPrimaryMonthlyGross:    USDFromCents(0),
		FirstYearSurvivorMonthlyGross:   firstYearSurvMo,
		FirstYearSurvivorAnnualAfterTax: firstYearSurvNet,
		CashOutDetails: &PensionCashOutDetails{
			GrossLumpSum:           USDFromCents(lumpSumCents),
			IncrementalFederalTax:  USDFromCents(incTax),
			EarlyWithdrawalPenalty: USDFromCents(earlyPenalty),
			RuleOf55Applied:        ruleOf55Applied,
			MandatoryWithholding:   USDFromCents(mandatoryWithholding),
			TaxSettlementAtFiling:  USDFromCents(taxSettlement),
			NetAfterTaxProceeds:    USDFromCents(netProceeds),
		},
		YearlyRows: rows,
	}, nil
}

func pensionIRANetFromGross(resolved pensionResolvedRequest, tc pensionYearTaxContext, grossCents int64) (int64, error) {
	if grossCents <= 0 {
		return 0, nil
	}
	incTax, err := pensionIncrementalFederalTax(tc, grossCents)
	if err != nil {
		return 0, err
	}
	penalty, err := pensionIRAEarlyPenaltyCents(resolved, tc, grossCents)
	if err != nil {
		return 0, err
	}
	net, err := pensionCheckedSubInt64(grossCents, incTax)
	if err != nil {
		return 0, err
	}
	return pensionCheckedSubInt64(net, penalty)
}

// pensionSolveIRAGrossBounded returns the smallest integer-cent W in
// [0, preWithdrawal] such that W - incrementalTax(W) - penalty(W) >= targetNet,
// or preWithdrawal if even full liquidation nets less than targetNet.
func pensionSolveIRAGrossBounded(
	resolved pensionResolvedRequest,
	tc pensionYearTaxContext,
	targetNet int64,
	preWithdrawal int64,
) (int64, error) {
	if targetNet <= 0 || preWithdrawal <= 0 {
		return 0, nil
	}
	maxNet, err := pensionIRANetFromGross(resolved, tc, preWithdrawal)
	if err != nil {
		return 0, err
	}
	if maxNet < targetNet {
		return preWithdrawal, nil
	}
	lo, hi := int64(0), preWithdrawal
	for lo < hi {
		mid := lo + (hi-lo)/2
		net, err := pensionIRANetFromGross(resolved, tc, mid)
		if err != nil {
			return 0, err
		}
		if net >= targetNet {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return pensionMinimizeIRAGross(resolved, tc, targetNet, lo)
}

// pensionSolveIRAGrossUnbounded returns the smallest integer-cent W >= 0 such
// that W - incrementalTax(W) - penalty(W) >= targetNet, used to build the
// cash-flow stream for iraReplicationReturnBps.
func pensionSolveIRAGrossUnbounded(
	resolved pensionResolvedRequest,
	tc pensionYearTaxContext,
	targetNet int64,
	hintGross int64,
) (int64, error) {
	if targetNet <= 0 {
		return 0, nil
	}
	hi := max(targetNet, hintGross)
	if hi <= 0 {
		hi = 1
	}
	for {
		net, err := pensionIRANetFromGross(resolved, tc, hi)
		if err != nil {
			return 0, err
		}
		if net >= targetNet {
			break
		}
		if hi > math.MaxInt64/2 {
			return 0, fmt.Errorf("IRA gross-up overflow for target net %d cents", targetNet)
		}
		hi *= 2
	}
	lo := int64(0)
	for lo < hi {
		mid := lo + (hi-lo)/2
		net, err := pensionIRANetFromGross(resolved, tc, mid)
		if err != nil {
			return 0, err
		}
		if net >= targetNet {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return pensionMinimizeIRAGross(resolved, tc, targetNet, lo)
}

// pensionMinimizeIRAGross checks 1-2 cents below lo so that a simultaneous
// 1-cent rounding step in both incremental federal tax and the 10% early
// withdrawal penalty cannot cause binary search to skip a smaller valid W.
func pensionMinimizeIRAGross(resolved pensionResolvedRequest, tc pensionYearTaxContext, targetNet, lo int64) (int64, error) {
	for {
		if lo >= 1 {
			n1, err := pensionIRANetFromGross(resolved, tc, lo-1)
			if err != nil {
				return 0, err
			}
			if n1 >= targetNet {
				lo--
				continue
			}
		}
		if lo >= 2 {
			n2, err := pensionIRANetFromGross(resolved, tc, lo-2)
			if err != nil {
				return 0, err
			}
			if n2 >= targetNet {
				lo -= 2
				continue
			}
		}
		return lo, nil
	}
}

// pensionSolveIRRBps solves sum_{t=0}^{N-1} C_t / (1+r)^(t+1) = L using a
// deterministic 200-iteration bisection mirroring internal/specialist/property_irr.go,
// rounded half-away-from-zero to nearest integer basis point in [-9999, 100000].
// Returns nil when no valid root exists or the rounded result falls outside
// [-9999, 100000].
func pensionSolveIRRBps(lumpSumCents int64, cashFlows []int64) *int {
	if lumpSumCents <= 0 {
		return nil
	}
	lastPos := -1
	for i := len(cashFlows) - 1; i >= 0; i-- {
		if cashFlows[i] < 0 {
			return nil
		}
		if cashFlows[i] > 0 {
			lastPos = i
			break
		}
	}
	if lastPos < 0 {
		return nil
	}
	for i := 0; i < lastPos; i++ {
		if cashFlows[i] < 0 {
			return nil
		}
	}

	flows := make([]float64, lastPos+2)
	flows[0] = -float64(lumpSumCents)
	for i := 0; i <= lastPos; i++ {
		flows[i+1] = float64(cashFlows[i])
	}

	// Evaluate on the side of 1 where multiplication cannot amplify a term.
	// Both expressions share the sign of NPV(g) for any positive growth factor g = 1 + r.
	residual := func(g float64) float64 {
		n := 0.0
		if g <= 1 {
			for _, cf := range flows {
				n = n*g + cf
			}
		} else {
			for i := len(flows) - 1; i >= 0; i-- {
				n = n/g + flows[i]
			}
		}
		return n
	}

	if residual(1.0) == 0 {
		zero := 0
		return &zero
	}

	lo, hi := 0.0, 1.0
	for residual(hi) > 0 {
		lo = hi
		if hi > math.MaxFloat64/2 {
			hi = math.MaxFloat64
			if residual(hi) > 0 {
				return nil
			}
			break
		}
		hi *= 2
	}

	g := lo + (hi-lo)/2
	for range 200 {
		mid := lo + (hi-lo)/2
		if mid == lo || mid == hi {
			g = mid
			break
		}
		n := residual(mid)
		if n == 0 {
			g = mid
			break
		}
		if n > 0 {
			lo = mid
		} else {
			hi = mid
		}
		g = lo + (hi-lo)/2
	}

	r := g - 1.0
	if math.IsNaN(r) || math.IsInf(r, 0) {
		return nil
	}
	bpsFloat := r * 10000.0
	if bpsFloat < float64(pensionMinIRRBps-1) || bpsFloat > float64(pensionMaxIRRBps+1) {
		return nil
	}
	bps := int(math.Round(bpsFloat))
	if bps < pensionMinIRRBps || bps > pensionMaxIRRBps {
		return nil
	}
	return &bps
}
