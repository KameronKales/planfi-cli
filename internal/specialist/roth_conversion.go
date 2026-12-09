package specialist

import (
	"fmt"
	"maps"
	"math"
	"slices"
)

// RothConversionCapture records the exact first-year baseline state during a
// standard forecast so CompareRothConversions can search gross cent ceilings
// with the same tax, basis, Marketplace and Medicare rules as householdIRAs.
type RothConversionCapture struct {
	SourceID string
	Month    int

	firstYear            int
	taxModel             annualOrdinaryTaxModel
	baseTax              float64
	inputs               []value
	owners               []string
	openingBasis         map[string]float64
	srcIdx               int
	srcOwner             string
	rmdBlocked           bool
	maxSourceCents       int64
	preReconcileRows     []iraMonth
	baselineBenefits     []benefitMonth
	baselineMonthDeposit float64
	marketplace          *marketplacePolicy
	medicare             *medicareLookback
	availableCashAtMonth float64
	capturedWindow       bool
	capturedYear         bool
	capturedCash         bool
}

// RothProbe holds the shared evaluator's exact outputs for one gross cent amount.
type RothProbe struct {
	GrossCents          int64
	OrdinaryTaxableBase float64
	ConversionTax       float64
	CashSufficient      bool
	MarketplaceMAGI     float64
	IRMAAMAGI           float64
}

// RothConversionEvaluator searches and verifies single-year conversion amounts
// against the captured baseline state.
type RothConversionEvaluator struct {
	capture *RothConversionCapture
	eval    *evaluation
	probes  map[int64]RothProbe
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

func (c *RothConversionCapture) captureYearOnePostReconcile(deposit float64) {
	c.baselineMonthDeposit = deposit
}

func (c *RothConversionCapture) captureAvailableCash(month int, available float64) {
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
	return &RothConversionEvaluator{
		capture: c,
		eval:    newEvaluation(withMarket(MarketData{})),
		probes:  make(map[int64]RothProbe, 64),
	}, nil
}

// RMDBlocked reports whether an unpaid RMD obligation blocks conversions from
// the selected source account in the requested month.
func (e *RothConversionEvaluator) RMDBlocked() bool { return e.capture.rmdBlocked }

// MaxSourceCents returns the maximum whole-cent gross conversion available in
// the selected source account at conversion time (0 when RMD-blocked).
func (e *RothConversionEvaluator) MaxSourceCents() int64 { return e.capture.maxSourceCents }

// NeedsCashReplayVerification reports whether a same-month RMD combined with
// nonzero owner basis could shift same-month RMD deposit rounding by one cent.
func (e *RothConversionEvaluator) NeedsCashReplayVerification() bool {
	if e.capture.openingBasis[e.capture.srcOwner] <= 0 {
		return false
	}
	return e.capture.preReconcileRows[e.capture.Month-1].gross > 0
}

// Probe evaluates one gross conversion amount (in integer cents) using the
// exact same annual basis, Social Security, senior deduction, federal tax,
// Marketplace MAGI, and IRMAA MAGI formulas as householdIRAs.
func (e *RothConversionEvaluator) Probe(cents int64) RothProbe {
	if cached, ok := e.probes[cents]; ok {
		return cached
	}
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
	for idx := range yearRows {
		flow := &yearRows[idx]
		gross := flow.gross + flow.voluntary
		taxable := gross
		for _, owner := range flow.basis {
			taxable -= owner.exempt
		}
		taxable += flow.conversionExempt
		distributedYTD += taxable
		withoutConversion := quotedCents(c.taxModel.federalTax(e.eval, distributedYTD) - c.baseTax)
		distributedYTD += flow.converted - flow.conversionExempt
		newTaxYTD := quotedCents(c.taxModel.federalTax(e.eval, distributedYTD) - c.baseTax)
		flow.tax = quotedCents(newTaxYTD - taxYTD)
		flow.conversionTax = quotedCents(newTaxYTD - withoutConversion)
		taxYTD = newTaxYTD
		flow.deposit = quotedCents(gross - flow.tax + flow.conversionTax)
		if idx+1 < len(c.baselineBenefits) {
			for j := range c.baselineBenefits[idx+1].accounts {
				distributedYTD += c.baselineBenefits[idx+1].accounts[j].taxable
				taxYTD = quotedCents(c.taxModel.federalTax(e.eval, distributedYTD) - c.baseTax)
			}
		}
	}

	ordinaryTaxableBase := c.taxModel.taxableIncome(distributedYTD)
	conversionTax := yearRows[c.Month-1].conversionTax
	deltaDeposit := yearRows[c.Month-1].deposit - c.baselineMonthDeposit
	cashSufficient := conversionTax <= 0 || (c.availableCashAtMonth+deltaDeposit+1e-8 >= conversionTax)

	probe := RothProbe{
		GrossCents:          cents,
		OrdinaryTaxableBase: ordinaryTaxableBase,
		ConversionTax:       conversionTax,
		CashSufficient:      cashSufficient,
	}
	if c.marketplace != nil {
		probe.MarketplaceMAGI = quotedCents(c.taxModel.grossOrdinary + distributedYTD + c.taxModel.ssYear.gross + c.taxModel.ssYear.exemptInterest + c.marketplace.additional)
	}
	if c.medicare != nil {
		_, taxableSocial := c.taxModel.ssYear.taxable(c.taxModel.grossOrdinary+distributedYTD, c.taxModel.status)
		probe.IRMAAMAGI = quotedCents(c.taxModel.grossOrdinary + c.taxModel.ssYear.exemptInterest + taxableSocial + distributedYTD + c.medicare.additional[c.firstYear])
	}
	e.probes[cents] = probe
	return probe
}

// OrdinaryBracketCeiling returns the first federal ordinary bracket upper bound
// at or above baselineTaxable, or hasNext=false if already in the top bracket.
func (e *RothConversionEvaluator) OrdinaryBracketCeiling(baselineTaxable float64) (ceiling float64, hasNext bool) {
	brackets := readProperty(federal_tax_BRACKETS_2026, e.capture.taxModel.status)
	for _, b := range elements(brackets) {
		upTo := number(get(b, "upTo"))
		if math.IsInf(upTo, 1) {
			return 0, false
		}
		if baselineTaxable <= upTo {
			return upTo, true
		}
	}
	return 0, false
}

// MarketplaceThreshold reports whether ACA 400% FPL coverage applies in 2026
// and returns the inclusive household MAGI ceiling (4 * poverty line).
func (e *RothConversionEvaluator) MarketplaceThreshold() (applicable bool, ceiling float64) {
	p := e.capture.marketplace
	if p == nil || p.eligibility != "eligible_federal_coverage" {
		return false, 0
	}
	covered := 0
	for m := 1; m <= 12; m++ {
		if p.covered(e.capture.firstYear, m) {
			covered++
		}
	}
	if covered == 0 {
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
