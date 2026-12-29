package specialist

import (
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/KameronKales/planfi-cli/internal/statetax"
)

// RothConversionCapture records the exact first-year baseline state during a
// standard forecast so CompareRothConversions can search gross cent ceilings
// with the same tax, basis, Marketplace and Medicare rules as householdIRAs.
type RothConversionCapture struct {
	SourceID                  string
	Month                     int
	CashAnnualReturn          float64
	HasPreferentialIncome     bool
	PreferentialIncomeCents   int64
	HasNetInvestmentIncome    bool
	NetInvestmentIncomeCents  int64
	StateSchedule             *statetax.Schedule
	StateBaselineTaxableCents int64
	ExtraConversionTaxCents   int64

	firstYear                 int
	taxModel                  annualOrdinaryTaxModel
	baseTax                   float64
	inputs                    []value
	owners                    []string
	openingBasis              map[string]float64
	srcIdx                    int
	srcOwner                  string
	rmdBlocked                bool
	maxSourceCents            int64
	preReconcileRows          []iraMonth
	baselineBenefits          []benefitMonth
	baselineDeposits          []float64
	baselineBenefitTaxes      []float64
	baselineBenefitCashChange []float64
	marketplace               *marketplacePolicy
	medicare                  *medicareLookback
	availableCashByMonth      []float64
	availableCashAtMonth      float64
	capturedWindow            bool
	capturedYear              bool
	capturedCash              bool
}

// RothProbe holds the shared evaluator's exact outputs for one gross cent amount.
type RothProbe struct {
	GrossCents                int64
	OrdinaryTaxableBase       float64
	ConversionTax             float64
	PreferentialTaxCents      int64
	DeltaPreferentialTaxCents int64
	NIITMAGICents             int64
	NIITTaxCents              int64
	DeltaNIITTaxCents         int64
	StateTaxCents             int64
	DeltaStateTaxCents        int64
	CashSufficient            bool
	MarketplaceMAGI           float64
	IRMAAMAGI                 float64
}

// RothConversionEvaluator searches and verifies single-year conversion amounts
// against the captured baseline state.
type RothConversionEvaluator struct {
	capture              *RothConversionCapture
	probes               map[int64]RothProbe
	rules                TaxRulesYear
	baselinePrefTaxCents int64
	baselineNiitTaxCents int64
}

func (c *RothConversionCapture) captureConversionWindow(accounts []iraAccount, inputs []value) {
	c.srcIdx = -1
	for i := range accounts {
		if accounts[i].id != c.SourceID {
			continue
		}
		c.srcIdx = i
		c.srcOwner = text(get(inputs[i], "ownerId"))
		available := accounts[i].balance
		c.rmdBlocked = false
		for _, ob := range accounts[i].obligations {
			if ob.remaining > 0 {
				c.rmdBlocked = true
				available = 0
				break
			}
		}
		c.maxSourceCents = max(0, int64(math.Floor((available+1e-9)*100)))
		c.capturedWindow = true
		return
	}
}

func (c *RothConversionCapture) captureYearOnePreReconcile(
	firstYear int,
	taxModel annualOrdinaryTaxModel,
	baseTax float64,
	inputs []value,
	owners []string,
	openingBasis map[string]float64,
	yearRows []iraMonth,
	benefits []benefitMonth,
	marketplace *marketplacePolicy,
	medicare *medicareLookback,
) {
	c.firstYear = firstYear
	c.taxModel = taxModel
	c.baseTax = baseTax
	c.inputs = slices.Clone(inputs)
	c.owners = slices.Clone(owners)
	c.openingBasis = maps.Clone(openingBasis)
	c.preReconcileRows = make([]iraMonth, len(yearRows))
	for i, row := range yearRows {
		copied := row
		copied.accounts = slices.Clone(row.accounts)
		copied.basis = nil
		c.preReconcileRows[i] = copied
	}
	if len(benefits) > 0 {
		limit := min(len(benefits), 13)
		c.baselineBenefits = make([]benefitMonth, limit)
		for i := 0; i < limit; i++ {
			b := benefits[i]
			b.accounts = slices.Clone(b.accounts)
			c.baselineBenefits[i] = b
		}
	}
	c.marketplace = marketplace
	c.medicare = medicare
	c.capturedYear = true
}

func (c *RothConversionCapture) captureYearOnePostReconcile(yearRows []iraMonth, benefits []benefitMonth) {
	c.baselineDeposits = make([]float64, len(yearRows))
	for i, row := range yearRows {
		c.baselineDeposits[i] = row.deposit
	}
	if len(benefits) > 0 {
		limit := min(len(benefits), 13)
		c.baselineBenefitTaxes = make([]float64, limit)
		for m := 1; m < limit; m++ {
			var sum float64
			for _, acc := range benefits[m].accounts {
				sum = quotedCents(sum + acc.tax)
			}
			c.baselineBenefitTaxes[m] = sum
		}
		c.baselineBenefitCashChange = make([]float64, len(benefits))
		for m := 1; m < len(benefits); m++ {
			c.baselineBenefitCashChange[m] = benefits[m].cashChange
		}
	}
}

func (c *RothConversionCapture) captureAvailableCash(month int, available float64) {
	if month >= 0 {
		if len(c.availableCashByMonth) <= month {
			grown := make([]float64, month+1)
			copy(grown, c.availableCashByMonth)
			c.availableCashByMonth = grown
		}
		c.availableCashByMonth[month] = available
	}
	if month == c.Month {
		c.availableCashAtMonth = available
		c.capturedCash = true
	}
}

// Evaluator constructs a reusable, memoized probe evaluator from a completed
// baseline forecast capture.
func (c *RothConversionCapture) Evaluator() (*RothConversionEvaluator, error) {
	if !c.capturedWindow || !c.capturedYear || !c.capturedCash || c.srcIdx < 0 {
		return nil, fmt.Errorf("incomplete Roth conversion baseline capture for %q in month %d", c.SourceID, c.Month)
	}
	rules := c.taxModel.rules
	if len(rules.OrdinaryBrackets) == 0 {
		resolved, err := ResolveTaxRulesYear(retirementTaxBaseYear, text(c.taxModel.status), 0)
		if err != nil {
			return nil, fmt.Errorf("resolve 2026 federal tax rules: %w", err)
		}
		rules = resolved
		c.taxModel.rules = resolved
	}
	e := &RothConversionEvaluator{
		capture: c,
		probes:  make(map[int64]RothProbe, 64),
		rules:   rules,
	}
	if c.HasPreferentialIncome || c.HasNetInvestmentIncome {
		p0 := e.computeProbe(0)
		e.baselinePrefTaxCents = p0.PreferentialTaxCents
		e.baselineNiitTaxCents = p0.NIITTaxCents
		p0.DeltaPreferentialTaxCents = 0
		p0.DeltaNIITTaxCents = 0
		e.probes[0] = p0
	}
	return e, nil
}

// RMDBlocked reports whether an unpaid RMD obligation blocks conversions from
// the selected source account in the requested month.
func (e *RothConversionEvaluator) RMDBlocked() bool { return e.capture.rmdBlocked }

// MaxSourceCents returns the maximum whole-cent gross conversion available in
// the selected source account at conversion time (0 when RMD-blocked).
func (e *RothConversionEvaluator) MaxSourceCents() int64 { return e.capture.maxSourceCents }

// NeedsCashReplayVerification reports whether a same-month RMD combined with
// nonzero owner basis, or an active householdBenefits schedule, requires
// verifying the exact cash boundary against the ordinary forecast replay.
func (e *RothConversionEvaluator) NeedsCashReplayVerification() bool {
	if len(e.capture.baselineBenefits) > 0 {
		return true
	}
	if e.capture.openingBasis[e.capture.srcOwner] <= 0 {
		return false
	}
	return e.capture.preReconcileRows[e.capture.Month-1].gross > 0
}

// Probe evaluates one gross conversion amount (in integer cents) using the
// exact same annual basis, Social Security, senior deduction, federal tax,
// optional Schedule D LTCG stacking, optional 3.8% NIIT, Marketplace MAGI, and
// IRMAA MAGI formulas as householdIRAs.
func (e *RothConversionEvaluator) Probe(cents int64) RothProbe {
	if cached, ok := e.probes[cents]; ok {
		return cached
	}
	probe := e.computeProbe(cents)
	e.probes[cents] = probe
	return probe
}

func (e *RothConversionEvaluator) computeProbe(cents int64) RothProbe {
	c := e.capture
	grossDollars := float64(cents) / 100
	yearRows := make([]iraMonth, len(c.preReconcileRows))
	for i, row := range c.preReconcileRows {
		copied := row
		copied.accounts = slices.Clone(row.accounts)
		copied.basis = nil
		copied.conversionExempt = 0
		copied.tax = 0
		copied.conversionTax = 0
		copied.deposit = 0
		yearRows[i] = copied
	}
	if cents > 0 {
		yearRows[c.Month-1].accounts[c.srcIdx].converted += grossDollars
		yearRows[c.Month-1].converted += grossDollars
		// When the owner has nonzero opening basis, annualReturn is 0 and no
		// contributions occur in the decision year, so December close falls by
		// the exact converted amount.
		yearRows[len(yearRows)-1].accounts[c.srcIdx].balance = quotedCents(max(0, yearRows[len(yearRows)-1].accounts[c.srcIdx].balance-grossDollars))
	}
	basis := maps.Clone(c.openingBasis)
	reconcileIRABasis(yearRows, c.inputs, c.owners, basis)

	var distributedYTD, taxYTD float64
	monthBenefitTaxes := make([]float64, len(yearRows))
	for idx := range yearRows {
		flow := &yearRows[idx]
		gross := flow.gross + flow.voluntary
		taxable := gross
		for _, owner := range flow.basis {
			taxable -= owner.exempt
		}
		taxable += flow.conversionExempt
		distributedYTD += taxable
		withoutConversion := quotedCents(c.taxModel.federalTax(distributedYTD) - c.baseTax)
		distributedYTD += flow.converted - flow.conversionExempt
		newTaxYTD := quotedCents(c.taxModel.federalTax(distributedYTD) - c.baseTax)
		flow.tax = quotedCents(newTaxYTD - taxYTD)
		flow.conversionTax = quotedCents(newTaxYTD - withoutConversion)
		taxYTD = newTaxYTD
		flow.deposit = quotedCents(gross - flow.tax + flow.conversionTax)
		if idx+1 < len(c.baselineBenefits) {
			var benefitTax float64
			for j := range c.baselineBenefits[idx+1].accounts {
				distributedYTD += c.baselineBenefits[idx+1].accounts[j].taxable
				total := quotedCents(c.taxModel.federalTax(distributedYTD) - c.baseTax)
				benefitTax = quotedCents(benefitTax + quotedCents(total-taxYTD))
				taxYTD = total
			}
			monthBenefitTaxes[idx] = benefitTax
		}
	}

	netBeforeFloor, ssTaxable := c.taxModel.netOrdinaryBeforeFloor(distributedYTD)
	ordinaryTaxableBase := math.Max(0, netBeforeFloor)
	conversionTax := yearRows[c.Month-1].conversionTax

	var prefTaxCents, deltaPrefTaxCents int64
	if c.HasPreferentialIncome {
		ordTaxableCents := dollarsToCents(ordinaryTaxableBase)
		var unusedDeductionCents int64
		if netBeforeFloor < 0 {
			unusedDeductionCents = dollarsToCents(-netBeforeFloor)
		}
		taxablePrefCents := max(int64(0), c.PreferentialIncomeCents-unusedDeductionCents)
		if tax, err := e.rules.LTCGTaxCents(ordTaxableCents, taxablePrefCents); err == nil {
			prefTaxCents = tax
		}
		if cents > 0 {
			deltaPrefTaxCents = prefTaxCents - e.baselinePrefTaxCents
		}
	}

	var niitMagiCents, niitTaxCents, deltaNiitTaxCents int64
	if c.HasNetInvestmentIncome {
		// IRC §1411(d) MAGI equals AGI (gross ordinary + taxable IRA/benefit
		// distributions + taxable Social Security + preferential LTCG/qualified
		// dividends; tax-exempt interest is excluded).
		niitMagiCents = max(int64(0), dollarsToCents(c.taxModel.grossOrdinary+distributedYTD+ssTaxable))
		if c.HasPreferentialIncome {
			niitMagiCents += c.PreferentialIncomeCents
		}
		if tax, err := e.rules.NIITTaxCents(niitMagiCents, max(int64(0), c.NetInvestmentIncomeCents)); err == nil {
			niitTaxCents = tax
		}
		if cents > 0 {
			deltaNiitTaxCents = niitTaxCents - e.baselineNiitTaxCents
		}
	}

	var stateTaxCents, deltaStateTaxCents int64
	if c.StateSchedule != nil {
		if annual, delta, err := c.StateSchedule.ConversionTaxCents(c.StateBaselineTaxableCents, cents); err == nil {
			stateTaxCents = annual
			deltaStateTaxCents = delta
		}
	}

	totalConversionTax := conversionTax
	if deltaPrefTaxCents != 0 || deltaNiitTaxCents != 0 || deltaStateTaxCents != 0 {
		totalConversionTax = quotedCents(conversionTax + float64(deltaPrefTaxCents+deltaNiitTaxCents+deltaStateTaxCents)/100)
	}
	cashGrowth := math.Pow(1+c.CashAnnualReturn, 1.0/12)
	hasBenefits := len(c.baselineBenefits) > 0
	cashSufficient := true
	var cumDeltaCash float64
	horizon := len(c.availableCashByMonth) - 1
	if horizon < c.Month {
		horizon = c.Month
	}
	for m := 1; m <= horizon; m++ {
		if m > 1 {
			cumDeltaCash *= cashGrowth
		}
		if m <= len(yearRows) && m <= len(c.baselineDeposits) {
			cumDeltaCash += yearRows[m-1].deposit - c.baselineDeposits[m-1]
		}
		var deltaBenefitCash float64
		if hasBenefits && m < len(c.baselineBenefitTaxes) {
			deltaBenefitCash = quotedCents(c.baselineBenefitTaxes[m] - monthBenefitTaxes[m-1])
			cumDeltaCash += deltaBenefitCash
		}
		avail := c.availableCashAtMonth + cumDeltaCash
		if m < len(c.availableCashByMonth) {
			avail = c.availableCashByMonth[m] + cumDeltaCash
		}
		if hasBenefits && m < len(c.baselineBenefitCashChange) {
			netBenefitFlow := quotedCents(c.baselineBenefitCashChange[m] + deltaBenefitCash)
			if netBenefitFlow < -1e-8 && avail < -1e-8 {
				cashSufficient = false
				break
			}
		}
		if m == c.Month {
			if totalConversionTax > 0 && avail+1e-8 < totalConversionTax {
				cashSufficient = false
				break
			}
			cumDeltaCash -= totalConversionTax
			if !hasBenefits {
				break
			}
		}
	}

	probe := RothProbe{
		GrossCents:                cents,
		OrdinaryTaxableBase:       ordinaryTaxableBase,
		ConversionTax:             conversionTax,
		PreferentialTaxCents:      prefTaxCents,
		DeltaPreferentialTaxCents: deltaPrefTaxCents,
		NIITMAGICents:             niitMagiCents,
		NIITTaxCents:              niitTaxCents,
		DeltaNIITTaxCents:         deltaNiitTaxCents,
		StateTaxCents:             stateTaxCents,
		DeltaStateTaxCents:        deltaStateTaxCents,
		CashSufficient:            cashSufficient,
	}
	if c.marketplace != nil {
		probe.MarketplaceMAGI = quotedCents(c.taxModel.grossOrdinary + distributedYTD + c.taxModel.ssYear.gross + c.taxModel.ssYear.exemptInterest + c.marketplace.additional)
	}
	if c.medicare != nil {
		probe.IRMAAMAGI = quotedCents(c.taxModel.grossOrdinary + c.taxModel.ssYear.exemptInterest + ssTaxable + distributedYTD + c.medicare.additional[c.firstYear])
	}
	return probe
}

// OrdinaryBracketCeiling returns the first federal ordinary bracket upper bound
// at or above baselineTaxable, or hasNext=false if already in the top bracket.
func (e *RothConversionEvaluator) OrdinaryBracketCeiling(baselineTaxable float64) (ceiling float64, hasNext bool) {
	ceilingCents, ok := e.rules.NextOrdinaryBracketCeilingCents(dollarsToCents(baselineTaxable))
	if !ok {
		return 0, false
	}
	return float64(ceilingCents) / 100, true
}

// MarketplaceThreshold reports whether ACA 400% FPL coverage applies in 2026
// and returns the inclusive household MAGI ceiling (4 * poverty line).
func (e *RothConversionEvaluator) MarketplaceThreshold() (applicable bool, ceiling float64) {
	p := e.capture.marketplace
	if p == nil || p.eligibility != "eligible_federal_coverage" {
		return false, 0
	}
	if !p.hasCoveredMonthsInYear(e.capture.firstYear) {
		return false, 0
	}
	return true, quotedCents(4 * p.line)
}

// MedicareIRMAAThreshold reports whether Medicare IRMAA applies for the
// two-year lookback premium year (incomeYear + 2), along with its edition and
// the inclusive last safe cent before the next surcharge tier.
func (e *RothConversionEvaluator) MedicareIRMAAThreshold(baselineMagi float64) (applicable bool, premiumYear int, tableEdition string, ceiling float64, hasNext bool) {
	p := e.capture.medicare
	if p == nil {
		return false, 0, "", 0, false
	}
	premiumYear = e.capture.firstYear + 2
	covered := false
	for m := 1; m <= 12 && !covered; m++ {
		date := fmt.Sprintf("%04d-%02d", premiumYear, m)
		for _, person := range p.people {
			if (date >= person.bStart && date <= person.bEnd) || (date >= person.dStart && date <= person.dEnd) {
				covered = true
				break
			}
		}
	}
	if !covered {
		return false, 0, "", 0, false
	}
	tableYear := min(premiumYear, 2027)
	tableEdition = fmt.Sprintf("CMS_%d", tableYear)
	if premiumYear > 2027 {
		tableEdition = "frozen_CMS_2027"
	}
	tier := medicareTierForYear(baselineMagi, text(e.capture.taxModel.status), tableYear)
	if nullish(tier.next) {
		return true, premiumYear, tableEdition, 0, false
	}
	return true, premiumYear, tableEdition, number(tier.next), true
}
