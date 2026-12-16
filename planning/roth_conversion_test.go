package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func openRothTestHousehold(t *testing.T, backend string, dbName string) *planning.Household {
	t.Helper()
	var (
		h   *planning.Household
		err error
	)
	switch backend {
	case "memory":
		h, err = planning.WithStore(memory.New())
	case "sqlite":
		requireSQLite(t)
		h, err = planning.Open(t.Context(), filepath.Join(t.TempDir(), dbName))
	default:
		t.Fatalf("unknown backend %q", backend)
	}
	if err != nil {
		t.Fatalf("open %s household: %v", backend, err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func loadExamplePlan(t *testing.T, name string) planning.Plan {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "examples", name))
	if err != nil {
		t.Fatal(err)
	}
	var wrapper struct {
		Plan planning.Plan `json:"plan"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		t.Fatal(name, err)
	}
	return wrapper.Plan
}

func usd(t *testing.T, s string) planning.USD {
	t.Helper()
	v, err := planning.ParseUSD(s)
	if err != nil {
		t.Fatal(s, err)
	}
	return v
}

func findCandidate(t *testing.T, res planning.RothConversionComparisonResult, amount string) planning.RothConversionCandidate {
	t.Helper()
	want := usd(t, amount)
	for _, c := range res.Candidates {
		if c.Amount == want {
			return c
		}
	}
	t.Fatalf("candidate %s not found in %+v", amount, res.Candidates)
	return planning.RothConversionCandidate{}
}

func findThreshold(t *testing.T, res planning.RothConversionComparisonResult, kind string) planning.RothConversionThreshold {
	t.Helper()
	for _, th := range res.Thresholds {
		if th.Kind == kind {
			return th
		}
	}
	t.Fatalf("threshold %s not found in %+v", kind, res.Thresholds)
	return planning.RothConversionThreshold{}
}

func replayAnnualFederalTax(t *testing.T, plan planning.Plan, sourceID, destID string, month int, amount planning.USD, months int) (planning.USD, []planning.MonthBalance) {
	t.Helper()
	copyPlan := plan
	rmd := *plan.HouseholdRMD
	convs := slices.Clone(rmd.Conversions)
	if amount.Cents() > 0 {
		convs = append(convs, planning.HouseholdRothConversion{
			SourceID:         sourceID,
			DestinationID:    destID,
			Year:             rmd.FirstCalendarYear,
			Month:            planning.Integer(month),
			Amount:           amount,
			TaxPaymentSource: planning.HouseholdRMDConversionsTaxPaymentSourceKindCash,
		})
	}
	rmd.Conversions = convs
	copyPlan.HouseholdRMD = &rmd
	rows, err := planning.Forecast(t.Context(), copyPlan, months)
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	for m := 1; m <= 12; m++ {
		if rows[m].RMD != nil && rows[m].RMD.IncomeTax != nil {
			total += rows[m].RMD.IncomeTax.TotalLiability.Cents()
		}
	}
	return planning.USDFromCents(total), rows
}

func TestCompareRothConversionsAC1Linear(t *testing.T) {
	plan := loadExamplePlan(t, "baseline-income-tax.json")
	plan.HouseholdRMD.Conversions = nil
	snapshot, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}

	req := planning.RothConversionComparisonRequest{
		Plan:          plan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "19550.01"), usd(t, "19551.00")},
	}
	res, err := planning.CompareRothConversions(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "complete" || res.IncomeYear != 2026 || res.Months != 12 || res.RulesVersion == "" {
		t.Fatalf("unexpected header: %+v", res)
	}
	if len(res.Issues) != 0 || len(res.Exclusions) != 5 || len(res.Thresholds) != 3 {
		t.Fatalf("unexpected arrays: %+v", res)
	}
	if res.Thresholds[0].Kind != "ordinary_bracket" || res.Thresholds[1].Kind != "marketplace_400_fpl" || res.Thresholds[2].Kind != "medicare_irmaa" {
		t.Fatalf("unexpected threshold order: %+v", res.Thresholds)
	}

	ord := res.Thresholds[0]
	if ord.Status != "at_threshold" || *ord.BaselineIncome != usd(t, "30850.00") || *ord.IncomeCeiling != usd(t, "50400.00") || *ord.MaxConversion != usd(t, "19550.00") {
		t.Fatalf("ordinary threshold mismatch: %+v", ord)
	}
	if res.Thresholds[1].Status != "not_applicable" || res.Thresholds[2].Status != "not_applicable" {
		t.Fatalf("expected inactive ACA/IRMAA: %+v", res.Thresholds)
	}

	c0 := findCandidate(t, res, "0.00")
	if !slices.Equal(c0.Reasons, []string{"baseline"}) || *c0.OrdinaryTaxableIncome != usd(t, "30850.00") || *c0.FederalIncomeTax != usd(t, "3454.00") || *c0.DeltaFederalIncomeTax != usd(t, "0.00") || *c0.CashAtMonth12 != usd(t, "6546.00") || *c0.CashAtHorizon != usd(t, "6546.00") {
		t.Fatalf("baseline candidate mismatch: %+v", c0)
	}
	cCap := findCandidate(t, res, "19550.00")
	if !slices.Equal(cCap.Reasons, []string{"ordinary_bracket", "all_caps"}) || *cCap.OrdinaryTaxableIncome != usd(t, "50400.00") || *cCap.FederalIncomeTax != usd(t, "5800.00") || *cCap.DeltaFederalIncomeTax != usd(t, "2346.00") || *cCap.CashAtMonth12 != usd(t, "4200.00") {
		t.Fatalf("cap candidate mismatch: %+v", cCap)
	}
	cCent := findCandidate(t, res, "19550.01")
	if !slices.Equal(cCent.Reasons, []string{"caller"}) || *cCent.OrdinaryTaxableIncome != usd(t, "50400.01") || *cCent.FederalIncomeTax != usd(t, "5800.00") {
		t.Fatalf("next-cent candidate mismatch: %+v", cCent)
	}
	cDollar := findCandidate(t, res, "19551.00")
	if *cDollar.FederalIncomeTax != usd(t, "5800.22") || *cDollar.DeltaFederalIncomeTax != usd(t, "2346.22") || *cDollar.CashAtMonth12 != usd(t, "4199.78") {
		t.Fatalf("+$1 candidate mismatch: %+v", cDollar)
	}

	// Verify exact parity with ordinary forecast replay and immutability of input plan.
	for _, c := range res.Candidates {
		fedTax, rows := replayAnnualFederalTax(t, plan, "traditional", "roth", 1, c.Amount, 12)
		if *c.FederalIncomeTax != fedTax || *c.CashAtMonth12 != rows[12].Cash {
			t.Fatalf("replay mismatch for %s: got tax %s cash %s, replay tax %s cash %s", c.Amount, *c.FederalIncomeTax, *c.CashAtMonth12, fedTax, rows[12].Cash)
		}
	}
	after, err := json.Marshal(plan)
	if err != nil || string(after) != string(snapshot) {
		t.Fatalf("input plan mutated")
	}
}

func TestCompareRothConversionsAC2SeniorPhaseout(t *testing.T) {
	plan := loadExamplePlan(t, "baseline-income-tax.json")
	plan.HouseholdRMD.Conversions = nil
	eightyK := usd(t, "80000.00")
	fiftyK := usd(t, "50000.00")
	plan.DesiredAnnualSpend = &eightyK
	plan.HouseholdRMD.OtherOrdinaryIncome = eightyK
	plan.Cash.InitialValue = fiftyK

	res, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          plan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "46745.29"), usd(t, "46746.28")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ord := findThreshold(t, res, "ordinary_bracket")
	if ord.Status != "at_threshold" || *ord.BaselineIncome != usd(t, "56150.00") || *ord.IncomeCeiling != usd(t, "105700.00") || *ord.MaxConversion != usd(t, "46745.28") {
		t.Fatalf("senior phaseout threshold mismatch: %+v", ord)
	}
	cCap := findCandidate(t, res, "46745.28")
	if *cCap.FederalIncomeTax != usd(t, "17966.00") || *cCap.DeltaFederalIncomeTax != usd(t, "10901.00") || *cCap.OrdinaryTaxableIncome != usd(t, "105700.00") {
		t.Fatalf("phaseout cap mismatch: %+v", cCap)
	}
	cNext := findCandidate(t, res, "46745.29")
	if *cNext.FederalIncomeTax != usd(t, "17966.00") || *cNext.OrdinaryTaxableIncome != usd(t, "105700.01") {
		t.Fatalf("phaseout next-cent mismatch: %+v", cNext)
	}
	cPlusOne := findCandidate(t, res, "46746.28")
	if *cPlusOne.FederalIncomeTax != usd(t, "17966.25") {
		t.Fatalf("phaseout +$1 tax mismatch: %+v", cPlusOne)
	}
}

func TestCompareRothConversionsAC3ACACliff(t *testing.T) {
	plan := loadExamplePlan(t, "marketplace-household.json")
	plan.HouseholdRMD.Conversions = nil
	sixtyK := usd(t, "60000.00")
	plan.DesiredAnnualSpend = &sixtyK
	plan.HouseholdRMD.OtherOrdinaryIncome = sixtyK

	res, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          plan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "2600.00"), usd(t, "2600.01")},
	})
	if err != nil {
		t.Fatal(err)
	}
	aca := findThreshold(t, res, "marketplace_400_fpl")
	if aca.Status != "at_threshold" || *aca.BaselineIncome != usd(t, "60000.00") || *aca.IncomeCeiling != usd(t, "62600.00") || *aca.MaxConversion != usd(t, "2600.00") {
		t.Fatalf("ACA threshold mismatch: %+v", aca)
	}
	cSafe := findCandidate(t, res, "2600.00")
	if !slices.Equal(cSafe.Reasons, []string{"marketplace_400_fpl", "all_caps", "caller"}) || *cSafe.MarketplaceMAGI != usd(t, "62600.00") || *cSafe.MarketplaceCredit != usd(t, "8420.64") || *cSafe.MarketplaceNetPremium != usd(t, "6234.96") {
		t.Fatalf("ACA safe candidate mismatch: %+v", cSafe)
	}
	cOver := findCandidate(t, res, "2600.01")
	if *cOver.MarketplaceMAGI != usd(t, "62600.01") || *cOver.MarketplaceCredit != usd(t, "0.00") || *cOver.MarketplaceNetPremium != usd(t, "14655.60") {
		t.Fatalf("ACA over-cliff candidate mismatch: %+v", cOver)
	}

	// Known zero headroom at exact $62,600.00 baseline.
	atCliff := usd(t, "62600.00")
	plan.DesiredAnnualSpend = &atCliff
	plan.HouseholdRMD.OtherOrdinaryIncome = atCliff
	resZero, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: plan, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	acaZero := findThreshold(t, resZero, "marketplace_400_fpl")
	if acaZero.Status != "at_threshold" || acaZero.MaxConversion == nil || *acaZero.MaxConversion != usd(t, "0.00") {
		t.Fatalf("expected known zero ACA max: %+v", acaZero)
	}
	c0 := findCandidate(t, resZero, "0.00")
	if !slices.Equal(c0.Reasons, []string{"baseline", "marketplace_400_fpl", "all_caps"}) {
		t.Fatalf("expected baseline + marketplace + all_caps on $0: %+v", c0.Reasons)
	}

	// Already above at $62,600.01 -> omit maxConversion and omit all_caps.
	above := usd(t, "62600.01")
	plan.DesiredAnnualSpend = &above
	plan.HouseholdRMD.OtherOrdinaryIncome = above
	resAbove, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: plan, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	acaAbove := findThreshold(t, resAbove, "marketplace_400_fpl")
	if acaAbove.Status != "already_above" || acaAbove.MaxConversion != nil {
		t.Fatalf("expected already_above without maxConversion: %+v", acaAbove)
	}
	for _, c := range resAbove.Candidates {
		if slices.Contains(c.Reasons, "all_caps") {
			t.Fatalf("all_caps must be omitted when ACA baseline is already_above: %+v", c)
		}
	}

	// Unelected coverage -> not_applicable.
	plan.HouseholdRMD.MarketplaceCoverage = nil
	resNone, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: plan, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	acaNone := findThreshold(t, resNone, "marketplace_400_fpl")
	if acaNone.Status != "not_applicable" || acaNone.BaselineIncome != nil || acaNone.IncomeCeiling != nil || acaNone.MaxConversion != nil {
		t.Fatalf("expected not_applicable ACA: %+v", acaNone)
	}
	if resNone.Candidates[0].MarketplaceMAGI != nil || resNone.Candidates[0].MarketplaceCredit != nil {
		t.Fatalf("expected omitted marketplace candidate fields when not_applicable")
	}
}

func TestCompareRothConversionsAC4IRMAALookback(t *testing.T) {
	ac1 := loadExamplePlan(t, "baseline-income-tax.json")
	plan := loadExamplePlan(t, "medicare-premium-lookback.json")
	plan.HouseholdRMD.Conversions = nil
	hundredK := usd(t, "100000.00")
	fiftyK := usd(t, "50000.00")
	plan.DesiredAnnualSpend = &hundredK
	plan.HouseholdRMD.OtherOrdinaryIncome = hundredK
	plan.Cash.InitialValue = fiftyK
	plan.HouseholdRMD.IncomeTaxFunding = ac1.HouseholdRMD.IncomeTaxFunding
	plan.HouseholdRMD.SeniorDeductions = ac1.HouseholdRMD.SeniorDeductions

	res, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          plan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "12000.01")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Months != 36 || res.IncomeYear != 2026 {
		t.Fatalf("expected 36-month horizon for Medicare lookback: %+v", res)
	}
	irmaa := findThreshold(t, res, "medicare_irmaa")
	if irmaa.Status != "at_threshold" || irmaa.PremiumYear != 2028 || irmaa.TableEdition != "frozen_CMS_2027" || *irmaa.BaselineIncome != usd(t, "100000.00") || *irmaa.IncomeCeiling != usd(t, "112000.00") || *irmaa.MaxConversion != usd(t, "12000.00") {
		t.Fatalf("IRMAA threshold mismatch: %+v", irmaa)
	}

	cSafe := findCandidate(t, res, "12000.00")
	if !slices.Equal(cSafe.Reasons, []string{"medicare_irmaa", "all_caps"}) || *cSafe.IRMAAMAGI != usd(t, "112000.00") || *cSafe.IRMAASurcharge != usd(t, "0.00") || *cSafe.CashAtHorizon != usd(t, "10866.20") {
		t.Fatalf("IRMAA safe candidate mismatch: %+v", cSafe)
	}
	cOver := findCandidate(t, res, "12000.01")
	if *cOver.IRMAAMAGI != usd(t, "112000.01") || *cOver.IRMAASurcharge != usd(t, "1189.20") || *cOver.CashAtHorizon != usd(t, "9677.00") {
		t.Fatalf("IRMAA over candidate mismatch: %+v", cOver)
	}

	// Verify 2026 and 2027 surcharges agree across the pair in ordinary forecast replay.
	_, safeRows := replayAnnualFederalTax(t, plan, "traditional", "roth", 1, usd(t, "12000.00"), 36)
	_, overRows := replayAnnualFederalTax(t, plan, "traditional", "roth", 1, usd(t, "12000.01"), 36)
	for m := 1; m <= 24; m++ {
		if !reflect.DeepEqual(safeRows[m].MedicarePremiums, overRows[m].MedicarePremiums) {
			t.Fatalf("month %d Medicare surcharges differed across 2026 conversion pair", m)
		}
	}

	// Known zero at $112,000 baseline.
	atTier := usd(t, "112000.00")
	planAtTier := plan
	rmdTier := *plan.HouseholdRMD
	rmdTier.OtherOrdinaryIncome = atTier
	planAtTier.DesiredAnnualSpend = &atTier
	planAtTier.HouseholdRMD = &rmdTier
	resZero, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: planAtTier, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	irmaaZero := findThreshold(t, resZero, "medicare_irmaa")
	if irmaaZero.Status != "at_threshold" || irmaaZero.MaxConversion == nil || *irmaaZero.MaxConversion != usd(t, "0.00") {
		t.Fatalf("expected known zero IRMAA max: %+v", irmaaZero)
	}

	// Six months of Part B-only coverage gives 6 * $83.70 = $502.20 above boundary.
	planSixB := plan
	rmdSixB := *plan.HouseholdRMD
	mcSixB := *rmdSixB.MedicareSurcharges
	mcSixB.People = []planning.MedicareBeneficiary{
		{
			PersonID: "Juniper",
			PartB:    &planning.MedicareCoverageMonths{StartMonth: "2028-01", EndMonth: "2028-06"},
		},
	}
	rmdSixB.MedicareSurcharges = &mcSixB
	planSixB.HouseholdRMD = &rmdSixB
	resSixB, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          planSixB,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "12000.01")},
	})
	if err != nil {
		t.Fatal(err)
	}
	cSixB := findCandidate(t, resSixB, "12000.01")
	if *cSixB.IRMAASurcharge != usd(t, "502.20") {
		t.Fatalf("expected $502.20 for 6 months Part B-only, got %s", *cSixB.IRMAASurcharge)
	}
}

func TestCompareRothConversionsAC5SocialSecurityAndBasis(t *testing.T) {
	// Social Security tax torpedo case.
	ssPlan := loadExamplePlan(t, "social-security-tax.json")
	ssPlan.HouseholdRMD.Conversions = nil
	resSS, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          ssPlan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "6432.44")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ordSS := findThreshold(t, resSS, "ordinary_bracket")
	if ordSS.Status != "at_threshold" || *ordSS.IncomeCeiling != usd(t, "12400.00") || *ordSS.MaxConversion != usd(t, "6432.43") {
		t.Fatalf("Social Security threshold mismatch: %+v", ordSS)
	}
	cSSCap := findCandidate(t, resSS, "6432.43")
	cSSNext := findCandidate(t, resSS, "6432.44")
	if *cSSCap.OrdinaryTaxableIncome != usd(t, "12400.00") || *cSSNext.OrdinaryTaxableIncome != usd(t, "12400.01") {
		t.Fatalf("Social Security boundary mismatch: cap=%+v next=%+v", cSSCap, cSSNext)
	}

	// Nondeductible IRA basis case ($20,000 basis on $100,000 total IRA).
	basisPlan := loadExamplePlan(t, "baseline-income-tax.json")
	basisPlan.HouseholdRMD.Conversions = nil
	twentyK := usd(t, "20000.00")
	basisPlan.HouseholdRMD.Accounts[0].OpeningNondeductibleBasis = &twentyK
	resBasis, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          basisPlan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "24437.51")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ordBasis := findThreshold(t, resBasis, "ordinary_bracket")
	if ordBasis.Status != "at_threshold" || *ordBasis.IncomeCeiling != usd(t, "50400.00") || *ordBasis.MaxConversion != usd(t, "24437.50") {
		t.Fatalf("basis threshold mismatch: %+v", ordBasis)
	}
	cBasisCap := findCandidate(t, resBasis, "24437.50")
	cBasisNext := findCandidate(t, resBasis, "24437.51")
	if *cBasisCap.OrdinaryTaxableIncome != usd(t, "50400.00") || *cBasisCap.FederalIncomeTax != usd(t, "5800.00") || *cBasisNext.OrdinaryTaxableIncome != usd(t, "50400.01") {
		t.Fatalf("basis boundary mismatch: cap=%+v next=%+v", cBasisCap, cBasisNext)
	}

	// Split $100,000 across two same-owner IRAs -> same exact $24,437.50 result.
	splitPlan := loadExamplePlan(t, "baseline-income-tax.json")
	splitPlan.HouseholdRMD.Conversions = nil
	splitPlan.HouseholdRMD.Accounts[0].PriorDecemberBalance = usd(t, "60000.00")
	splitPlan.HouseholdRMD.Accounts[0].OpeningNondeductibleBasis = &twentyK
	otherID := "traditional-2"
	ownerID := "Juniper"
	splitPlan.HouseholdRMD.Accounts = append(splitPlan.HouseholdRMD.Accounts, planning.HouseholdIRA{
		BirthYear:            1961,
		AnnualReturn:         0,
		PriorDecemberBalance: usd(t, "40000.00"),
		ID:                   &otherID,
		OwnerID:              &ownerID,
	})
	resSplit, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          splitPlan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
	})
	if err != nil {
		t.Fatal(err)
	}
	ordSplit := findThreshold(t, resSplit, "ordinary_bracket")
	if *ordSplit.MaxConversion != usd(t, "24437.50") {
		t.Fatalf("split-IRA basis mismatch: %+v", ordSplit)
	}

	// Missing owner basis yields insufficient_input; supplied zero gives AC1 ($19,550.00).
	missingBasis := loadExamplePlan(t, "baseline-income-tax.json")
	missingBasis.HouseholdRMD.Conversions = nil
	missingBasis.HouseholdRMD.Accounts[0].OpeningNondeductibleBasis = nil
	resMissing, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: missingBasis, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resMissing.Status != "insufficient_input" || len(resMissing.Thresholds) != 0 || len(resMissing.Candidates) != 0 || len(resMissing.Issues) != 1 || resMissing.Issues[0].Pointer != "/plan/householdRmd/accounts/0/openingNondeductibleBasis" {
		t.Fatalf("unexpected missing basis result: %+v", resMissing)
	}
}

func TestCompareRothConversionsAC6FundingAndRMDLimits(t *testing.T) {
	// 1. Small source IRA ($10.07) with caller $10.08.
	smallPlan := loadExamplePlan(t, "baseline-income-tax.json")
	smallPlan.HouseholdRMD.Conversions = nil
	smallPlan.HouseholdRMD.Accounts[0].PriorDecemberBalance = usd(t, "10.07")
	resSmall, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          smallPlan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "10.08")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ordSmall := findThreshold(t, resSmall, "ordinary_bracket")
	if ordSmall.Status != "source_limited" || *ordSmall.MaxConversion != usd(t, "10.07") {
		t.Fatalf("small IRA threshold mismatch: %+v", ordSmall)
	}
	c1007 := findCandidate(t, resSmall, "10.07")
	c1008 := findCandidate(t, resSmall, "10.08")
	if c1007.Status != "evaluated" || c1008.Status != "source_limited" || c1008.FederalIncomeTax != nil || c1008.CashAtMonth12 != nil {
		t.Fatalf("small IRA candidates mismatch: 10.07=%+v 10.08=%+v", c1007, c1008)
	}

	// 2. Insufficient conversion-date cash ($100 cash, $100,000 IRA).
	lowCash := loadExamplePlan(t, "baseline-income-tax.json")
	lowCash.HouseholdRMD.Conversions = nil
	lowCash.Cash.InitialValue = usd(t, "100.00")
	resLowCash, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          lowCash,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "500.00"), usd(t, "19550.00")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ordCash := findThreshold(t, resLowCash, "ordinary_bracket")
	if ordCash.Status != "cash_limited" || ordCash.MaxConversion == nil || ordCash.MaxConversion.Cents() <= 0 || ordCash.MaxConversion.Cents() >= 1955000 {
		t.Fatalf("low cash threshold mismatch: %+v", ordCash)
	}
	c500 := findCandidate(t, resLowCash, "500.00")
	cBig := findCandidate(t, resLowCash, "19550.00")
	if c500.Status != "evaluated" || cBig.Status != "cash_limited" || cBig.FederalIncomeTax != nil {
		t.Fatalf("low cash candidates mismatch: 500=%+v big=%+v", c500, cBig)
	}

	// 3. Age 73 RMD: $26,500 / 26.5 = $1,000 Jan RMD -> at most $25,500 convertible.
	rmdPlan := loadExamplePlan(t, "baseline-income-tax.json")
	rmdPlan.HouseholdRMD.Conversions = nil
	zero := usd(t, "0.00")
	rmdPlan.DesiredAnnualSpend = &zero
	rmdPlan.HouseholdRMD.OtherOrdinaryIncome = zero
	rmdPlan.Cash.InitialValue = usd(t, "50000.00")
	rmdPlan.HouseholdRMD.Accounts[0].BirthYear = 1953
	rmdPlan.HouseholdRMD.Accounts[0].PriorDecemberBalance = usd(t, "26500.00")
	rmdPlan.HouseholdRMD.SeniorDeductions.TaxpayerBirthDates = []string{"1953-01-02"}

	resRMD, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          rmdPlan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "25500.01")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ordRMD := findThreshold(t, resRMD, "ordinary_bracket")
	if ordRMD.Status != "source_limited" || *ordRMD.MaxConversion != usd(t, "25500.00") {
		t.Fatalf("age-73 RMD threshold mismatch: %+v", ordRMD)
	}
	if findCandidate(t, resRMD, "25500.00").Status != "evaluated" || findCandidate(t, resRMD, "25500.01").Status != "source_limited" {
		t.Fatalf("age-73 RMD candidate statuses mismatch: %+v", resRMD.Candidates)
	}

	// 4. First-RMD deferral blocks January conversion completely.
	deferTrue := true
	rmdPlan.HouseholdRMD.Accounts[0].DeferFirstRMD = &deferTrue
	resDefer, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          rmdPlan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "1.00")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ordDefer := findThreshold(t, resDefer, "ordinary_bracket")
	if ordDefer.Status != "rmd_blocked" || ordDefer.MaxConversion == nil || *ordDefer.MaxConversion != usd(t, "0.00") {
		t.Fatalf("deferred RMD threshold mismatch: %+v", ordDefer)
	}
	if findCandidate(t, resDefer, "0.00").Status != "evaluated" {
		t.Fatalf("expected baseline $0 evaluated when RMD-blocked")
	}
	cBlocked := findCandidate(t, resDefer, "1.00")
	if cBlocked.Status != "rmd_blocked" || cBlocked.FederalIncomeTax != nil {
		t.Fatalf("expected $1.00 rmd_blocked without financials: %+v", cBlocked)
	}
}

func TestCompareRothConversionsAC7IntegrationEdges(t *testing.T) {
	base := loadExamplePlan(t, "baseline-income-tax.json")
	base.HouseholdRMD.Conversions = nil

	// Duplicate caller amounts + other-year conversion preserved.
	otherYearPlan := base
	rmdOther := *base.HouseholdRMD
	rmdOther.Conversions = []planning.HouseholdRothConversion{{
		SourceID: "traditional", DestinationID: "roth", Year: 2027, Month: 1,
		Amount: usd(t, "5000.00"), TaxPaymentSource: planning.HouseholdRMDConversionsTaxPaymentSourceKindCash,
	}}
	otherYearPlan.HouseholdRMD = &rmdOther
	resDup, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          otherYearPlan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "100.00"), usd(t, "100.00"), usd(t, "0.00")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resDup.Candidates) != 3 {
		t.Fatalf("expected 3 deduplicated candidates, got %d: %+v", len(resDup.Candidates), resDup.Candidates)
	}
	if !slices.Equal(resDup.Candidates[0].Reasons, []string{"baseline", "caller"}) {
		t.Fatalf("expected baseline+caller on $0: %+v", resDup.Candidates[0].Reasons)
	}
	if !slices.Equal(resDup.Candidates[1].Reasons, []string{"caller"}) || resDup.Candidates[1].Amount != usd(t, "100.00") {
		t.Fatalf("expected deduplicated $100: %+v", resDup.Candidates[1])
	}

	// Top federal bracket + top IRMAA tier + inclusive top-tier boundary ($499,999.99).
	topPlan := loadExamplePlan(t, "medicare-premium-lookback.json")
	topPlan.HouseholdRMD.Conversions = nil
	topPlan.HouseholdRMD.IncomeTaxFunding = base.HouseholdRMD.IncomeTaxFunding
	topPlan.HouseholdRMD.SeniorDeductions = base.HouseholdRMD.SeniorDeductions
	topPlan.Cash.InitialValue = usd(t, "500000.00")
	sevenHundredK := usd(t, "700000.00")
	topPlan.DesiredAnnualSpend = &sevenHundredK
	topPlan.HouseholdRMD.OtherOrdinaryIncome = sevenHundredK
	resTop, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: topPlan, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if findThreshold(t, resTop, "ordinary_bracket").Status != "no_next_threshold" || findThreshold(t, resTop, "medicare_irmaa").Status != "no_next_threshold" {
		t.Fatalf("expected top tiers no_next_threshold: %+v", resTop.Thresholds)
	}
	if resTop.Candidates[0].IRMAASurcharge == nil || resTop.Candidates[0].IRMAASurcharge.Cents() <= 0 {
		t.Fatalf("expected top-tier IRMAA surcharge still priced: %+v", resTop.Candidates[0])
	}
	for _, c := range resTop.Candidates {
		if slices.Contains(c.Reasons, "all_caps") {
			t.Fatalf("expected all_caps omitted when no applicable maxima exist")
		}
	}

	nearTop := usd(t, "499000.00")
	topPlan.DesiredAnnualSpend = &nearTop
	topPlan.HouseholdRMD.OtherOrdinaryIncome = nearTop
	resNearTop, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: topPlan, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	irmaaNear := findThreshold(t, resNearTop, "medicare_irmaa")
	if irmaaNear.Status != "at_threshold" || *irmaaNear.IncomeCeiling != usd(t, "499999.99") || *irmaaNear.MaxConversion != usd(t, "999.99") {
		t.Fatalf("expected inclusive top-tier safe cent $499,999.99 / max $999.99: %+v", irmaaNear)
	}

	// Invalid inputs: existing 2026 conversion, invalid month, >16 amounts, negative amount, unknown treatment, cross-owner.
	withConv := loadExamplePlan(t, "baseline-income-tax.json")
	_, err = planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: withConv, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if ptr, ok := planning.InputPointer(err); !errors.Is(err, planning.ErrInvalidInput) || !ok || ptr != "/plan/householdRmd/conversions/0" {
		t.Fatalf("expected existing 2026 conversion error at /plan/householdRmd/conversions/0, got %v (%q)", err, ptr)
	}
	if _, err = planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: base, SourceID: "traditional", DestinationID: "roth", Month: 13,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected invalid month error, got %v", err)
	}
	tooMany := make([]planning.USD, 17)
	if _, err = planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: base, SourceID: "traditional", DestinationID: "roth", Month: 1, Amounts: tooMany,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected excessive amounts error, got %v", err)
	}
	if _, err = planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: base, SourceID: "traditional", DestinationID: "roth", Month: 1, RequiredTaxTreatments: []string{"unknown_flag"},
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected unknown treatment error, got %v", err)
	}
	crossOwner := base
	rmdCross := *base.HouseholdRMD
	rmdCross.RothAccounts = []planning.HouseholdRothIRA{{ID: "roth", OwnerID: "OtherOwner", OpeningBalance: usd(t, "0.00")}}
	crossOwner.HouseholdRMD = &rmdCross
	if _, err = planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: crossOwner, SourceID: "traditional", DestinationID: "roth", Month: 1,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected cross-owner error, got %v", err)
	}

	// Missing inputs: incomeTaxFunding, seniorDeductions, socialSecurityTax, medicare futureTable, medicare historicalIncome.
	noFunding := base
	rmdNoFund := *base.HouseholdRMD
	rmdNoFund.IncomeTaxFunding = nil
	noFunding.HouseholdRMD = &rmdNoFund
	resNoFund, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: noFunding, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil || resNoFund.Status != "insufficient_input" || resNoFund.Issues[0].Pointer != "/plan/householdRmd/incomeTaxFunding" {
		t.Fatalf("expected missing incomeTaxFunding insufficient_input, got %+v (%v)", resNoFund, err)
	}

	noMedicareTable := loadExamplePlan(t, "medicare-premium-lookback.json")
	noMedicareTable.HouseholdRMD.Conversions = nil
	noMedicareTable.HouseholdRMD.IncomeTaxFunding = base.HouseholdRMD.IncomeTaxFunding
	noMedicareTable.HouseholdRMD.SeniorDeductions = base.HouseholdRMD.SeniorDeductions
	noMedicareTable.HouseholdRMD.MedicareSurcharges.FutureTable = nil
	noMedicareTable.HouseholdRMD.MedicareSurcharges.HistoricalIncome = nil
	resNoMC, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: noMedicareTable, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil || resNoMC.Status != "insufficient_input" || len(resNoMC.Issues) < 2 {
		t.Fatalf("expected missing Medicare futureTable + historicalIncome insufficient_input, got %+v (%v)", resNoMC, err)
	}

	// Unsupported elections: requiredTaxTreatments, nonzero basis + growth, state tax.
	resExcl, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: base, SourceID: "traditional", DestinationID: "roth", Month: 1,
		RequiredTaxTreatments: []string{"state_tax"},
	})
	if err != nil || resExcl.Status != "unsupported" || resExcl.Issues[0].Code != "state_tax" || resExcl.Issues[0].Pointer != "/requiredTaxTreatments/0" {
		t.Fatalf("expected unsupported state_tax, got %+v (%v)", resExcl, err)
	}

	basisGrowth := base
	rmdBG := *base.HouseholdRMD
	accsBG := slices.Clone(rmdBG.Accounts)
	tenK := usd(t, "10000.00")
	accsBG[0].OpeningNondeductibleBasis = &tenK
	accsBG[0].AnnualReturn = 0.05
	rmdBG.Accounts = accsBG
	basisGrowth.HouseholdRMD = &rmdBG
	resBG, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: basisGrowth, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil || resBG.Status != "unsupported" || resBG.Issues[0].Pointer != "/plan/householdRmd/accounts/0/annualReturn" {
		t.Fatalf("expected unsupported basis with growth, got %+v (%v)", resBG, err)
	}

	// Cancellation returns context error without partial results.
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	resCanceled, err := planning.CompareRothConversions(canceledCtx, planning.RothConversionComparisonRequest{
		Plan: base, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if !errors.Is(err, context.Canceled) || resCanceled.Status != "" || len(resCanceled.Candidates) != 0 {
		t.Fatalf("expected context.Canceled without partial results, got %+v, %v", resCanceled, err)
	}

	// Coincident execution limit and threshold ceiling -> execution limit takes precedence.
	coincide := base
	rmdCoincide := *base.HouseholdRMD
	accsCoincide := slices.Clone(rmdCoincide.Accounts)
	accsCoincide[0].PriorDecemberBalance = usd(t, "19550.00")
	rmdCoincide.Accounts = accsCoincide
	coincide.HouseholdRMD = &rmdCoincide
	resCoincide, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: coincide, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	ordCoincide := findThreshold(t, resCoincide, "ordinary_bracket")
	if ordCoincide.Status != "source_limited" || *ordCoincide.MaxConversion != usd(t, "19550.00") {
		t.Fatalf("expected source_limited precedence when execution and threshold coincide: %+v", ordCoincide)
	}

	// Missing socialSecurityTax when Social Security benefits are present -> insufficient_input.
	ssMissing := loadExamplePlan(t, "social-security-tax.json")
	ssMissing.HouseholdRMD.Conversions = nil
	ssMissing.HouseholdRMD.IncomeTaxFunding.SocialSecurityTax = nil
	resSSMissing, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: ssMissing, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil || resSSMissing.Status != "insufficient_input" || resSSMissing.Issues[0].Code != "missing_social_security_tax" {
		t.Fatalf("expected missing_social_security_tax, got %+v (%v)", resSSMissing, err)
	}

	// Unsupported year (2027), overlapping withdrawals, modeled gainHarvesting, and nonzero basis + contributions.
	year2027 := base
	rmd2027 := *base.HouseholdRMD
	rmd2027.FirstCalendarYear = 2027
	year2027.HouseholdRMD = &rmd2027
	res2027, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: year2027, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil || res2027.Status != "unsupported" || res2027.Issues[0].Code != "unsupported_tax_year" {
		t.Fatalf("expected unsupported_tax_year for 2027, got %+v (%v)", res2027, err)
	}

	withDrawals := base
	rmdW := *base.HouseholdRMD
	rmdW.Withdrawals = &planning.RetirementWithdrawalSchedule{StartYear: 2026, EndYear: 2026, AnnualGrossTarget: usd(t, "5000.00")}
	withDrawals.HouseholdRMD = &rmdW
	resW, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: withDrawals, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil || resW.Status != "unsupported" || resW.Issues[0].Code != "unsupported_voluntary_withdrawals" {
		t.Fatalf("expected unsupported_voluntary_withdrawals, got %+v (%v)", resW, err)
	}

	withGains := base
	enabledTrue := true
	withGains.GainHarvesting = &planning.GainHarvesting{Enabled: &enabledTrue}
	resGains, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: withGains, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil || resGains.Status != "unsupported" || resGains.Issues[0].Code != "preferential_gains" {
		t.Fatalf("expected unsupported preferential_gains, got %+v (%v)", resGains, err)
	}

	// Married filing jointly with two eligible seniors inside the $150,000-$250,000 12% combined phaseout.
	mfj := loadExamplePlan(t, "baseline-income-tax.json")
	mfj.HouseholdRMD.Conversions = nil
	mfj.HouseholdRMD.FilingStatus = planning.FilingStatusMarriedJoint
	income160k := usd(t, "160000.00")
	mfj.DesiredAnnualSpend = &income160k
	mfj.HouseholdRMD.OtherOrdinaryIncome = income160k
	mfj.Cash.InitialValue = usd(t, "100000.00")
	mfj.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
		TaxpayerBirthDates: []string{"1961-01-02", "1961-03-04"},
	}
	resMFJ, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: mfj, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil || resMFJ.Status != "complete" {
		t.Fatalf("expected complete MFJ result, got %+v (%v)", resMFJ, err)
	}
	// MFJ 2026: std=32200, aged=2*1650=3300, enhanced=2*(6000 - 0.06*(160000-150000)) = 2*5400 = 10800 -> total ded=46300,
	// baseline taxable = 160000 - 46300 = 113700 (22% ceiling = 211400).
	// Phaseout runs from 160000 to 250000 (+90000 MAGI, +100800 taxable -> 214500 > 211400), so entire headroom stays in 1.12 slope:
	// (211400 - 113700) / 1.12 = 97700 / 1.12 = 87232.1428... -> $87,232.14.
	ordMFJ := findThreshold(t, resMFJ, "ordinary_bracket")
	if ordMFJ.Status != "at_threshold" || *ordMFJ.BaselineIncome != usd(t, "113700.00") || *ordMFJ.IncomeCeiling != usd(t, "211400.00") || *ordMFJ.MaxConversion != usd(t, "87232.14") {
		t.Fatalf("MFJ two-senior phaseout mismatch: %+v", ordMFJ)
	}
}

func TestHouseholdCompareRothConversions(t *testing.T) {
	ctx := t.Context()
	plan := loadExamplePlan(t, "baseline-income-tax.json")
	plan.HouseholdRMD.Conversions = nil
	plan.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
		TaxpayerBirthDates: []string{"1961-01-02"},
	}

	inlineRes, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Plan:          plan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
	})
	if err != nil || inlineRes.Status != "complete" {
		t.Fatalf("inline CompareRothConversions failed: %+v (%v)", inlineRes, err)
	}

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h := openRothTestHousehold(t, backend, "roth.db")
			info, err := h.CreateScenario(ctx, "baseline", plan)
			if err != nil {
				t.Fatalf("CreateScenario: %v", err)
			}

			savedRes, err := h.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
				Scenario:      "baseline",
				SourceID:      "traditional",
				DestinationID: "roth",
				Month:         1,
			})
			if err != nil {
				t.Fatalf("Household.CompareRothConversions failed: %v", err)
			}
			inlineJSON, _ := json.Marshal(inlineRes)
			savedJSON, _ := json.Marshal(savedRes)
			if string(inlineJSON) != string(savedJSON) {
				t.Fatalf("saved scenario result differs from inline:\nsaved:  %s\ninline: %s", savedJSON, inlineJSON)
			}

			// Reject both scenario and plan.
			if _, err := h.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
				Scenario: "baseline", Plan: plan, SourceID: "traditional", DestinationID: "roth", Month: 1,
			}); err == nil {
				t.Fatal("expected error when both scenario and plan are provided")
			}

			// Reject unknown scenario with ErrScenarioNotFound.
			if _, err := h.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
				Scenario: "missing", SourceID: "traditional", DestinationID: "roth", Month: 1,
			}); !errors.Is(err, planning.ErrScenarioNotFound) {
				t.Fatalf("expected ErrScenarioNotFound for missing scenario, got %v", err)
			}

			// Standalone CompareRothConversions rejects scenario without Household.
			if _, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
				Scenario: "baseline", SourceID: "traditional", DestinationID: "roth", Month: 1,
			}); err == nil {
				t.Fatal("expected error when calling standalone CompareRothConversions with scenario")
			}

			// Whitespace-only scenario must be rejected at /scenario (not silently ignored).
			if _, err := h.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
				Scenario: "   ", Plan: plan, SourceID: "traditional", DestinationID: "roth", Month: 1,
			}); err == nil {
				t.Fatal("expected error for whitespace-only scenario with plan")
			}
			if _, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
				Scenario: "   ", SourceID: "traditional", DestinationID: "roth", Month: 1,
			}); err == nil {
				t.Fatal("expected error for whitespace-only scenario on standalone CompareRothConversions")
			}

			// JSON Marshal -> Unmarshal round-trip for a Scenario-only request must omit zero Plan.
			scenReq := planning.RothConversionComparisonRequest{
				Scenario:      "baseline",
				SourceID:      "traditional",
				DestinationID: "roth",
				Month:         1,
			}
			wireBytes, err := json.Marshal(scenReq)
			if err != nil {
				t.Fatalf("Marshal Scenario-only request: %v", err)
			}
			var roundTripped planning.RothConversionComparisonRequest
			if err := json.Unmarshal(wireBytes, &roundTripped); err != nil {
				t.Fatalf("Unmarshal Scenario-only request (%s): %v", wireBytes, err)
			}
			if roundTripped.Scenario != "baseline" {
				t.Fatalf("expected round-tripped scenario baseline, got %+v", roundTripped)
			}

			// Saved-account overlay via accountIds + expectedRevisions in one snapshot
			// matches an equivalent inline plan without mutating stored state.
			tradRev1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "traditional", Name: "Juniper Traditional IRA", Kind: "traditional-ira", Institution: "Cedar",
					Owners: []string{"Juniper"}, AsOf: "2025-12-31", Balance: planning.KnownBalance(usd(t, "12345.67")),
				},
			})
			if err != nil {
				t.Fatalf("SaveInvestmentAccount traditional: %v", err)
			}
			rothRev1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "roth", Name: "Juniper Roth IRA", Kind: "roth-ira", Institution: "Cedar",
					Owners: []string{"Juniper"}, AsOf: "2025-12-31", Balance: planning.KnownBalance(usd(t, "25432.10")),
				},
			})
			if err != nil {
				t.Fatalf("SaveInvestmentAccount roth: %v", err)
			}

			overlayPlan := loadExamplePlan(t, "baseline-income-tax.json")
			overlayPlan.HouseholdRMD.Conversions = nil
			overlayPlan.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1961-01-02"}}
			overlayPlan.HouseholdRMD.Accounts[0].PriorDecemberBalance = usd(t, "12345.67")
			overlayPlan.HouseholdRMD.RothAccounts[0].OpeningBalance = usd(t, "25432.10")
			inlineOverlayRes, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
				Plan: overlayPlan, SourceID: "traditional", DestinationID: "roth", Month: 1,
			})
			if err != nil || inlineOverlayRes.Status != "complete" {
				t.Fatalf("inline overlay CompareRothConversions failed: %+v (%v)", inlineOverlayRes, err)
			}
			savedOverlayRes, err := h.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
				Scenario:          "baseline",
				AccountIDs:        []string{"traditional", "roth"},
				ExpectedRevisions: map[string]planning.Revision{"traditional": tradRev1.Revision, "roth": rothRev1.Revision},
				SourceID:          "traditional",
				DestinationID:     "roth",
				Month:             1,
			})
			if err != nil {
				t.Fatalf("Household.CompareRothConversions with accountIds failed: %v", err)
			}
			inlineOverlayJSON, _ := json.Marshal(inlineOverlayRes)
			savedOverlayJSON, _ := json.Marshal(savedOverlayRes)
			if string(savedOverlayJSON) != string(inlineOverlayJSON) {
				t.Fatalf("accountIds overlay differs from equivalent inline plan:\nsaved:  %s\ninline: %s", savedOverlayJSON, inlineOverlayJSON)
			}
			overlayOrd := findThreshold(t, savedOverlayRes, "ordinary_bracket")
			if overlayOrd.Status != "source_limited" || overlayOrd.MaxConversion == nil || overlayOrd.MaxConversion.Cents() != 1234567 {
				t.Fatalf("expected source_limited at $12,345.67, got %+v", overlayOrd)
			}
			// Independently derived tax at $12,345.67 conversion (all in 12% bracket):
			// baseline tax $3,454.00 + round(0.12 * $12,345.67 = $1,481.4804) = $4,935.48; month-12 cash $5,064.52.
			overlayCand := findCandidate(t, savedOverlayRes, "12345.67")
			if overlayCand.FederalIncomeTax == nil || overlayCand.FederalIncomeTax.Cents() != 493548 ||
				overlayCand.DeltaFederalIncomeTax == nil || overlayCand.DeltaFederalIncomeTax.Cents() != 148148 ||
				overlayCand.CashAtMonth12 == nil || overlayCand.CashAtMonth12.Cents() != 506452 {
				t.Fatalf("unexpected overlaid candidate amounts: %+v", overlayCand)
			}
			// Stored scenario remains unmutated after overlay.
			storedScen, err := h.GetScenario(ctx, "baseline")
			if err != nil || storedScen.Plan.HouseholdRMD.Accounts[0].PriorDecemberBalance.Cents() != 10000000 ||
				storedScen.Plan.HouseholdRMD.RothAccounts[0].OpeningBalance.Cents() != 0 {
				t.Fatalf("stored scenario mutated by overlay: %+v (%v)", storedScen, err)
			}

			// JSON Marshal -> Unmarshal round-trip preserves scenario + accountIds + expectedRevisions.
			overlayWireReq := planning.RothConversionComparisonRequest{
				Scenario:          "baseline",
				AccountIDs:        []string{"traditional", "roth"},
				ExpectedRevisions: map[string]planning.Revision{"traditional": tradRev1.Revision, "roth": rothRev1.Revision},
				SourceID:          "traditional",
				DestinationID:     "roth",
				Month:             1,
			}
			overlayWireBytes, err := json.Marshal(overlayWireReq)
			if err != nil {
				t.Fatalf("Marshal overlay request: %v", err)
			}
			var overlayRoundTripped planning.RothConversionComparisonRequest
			if err := json.Unmarshal(overlayWireBytes, &overlayRoundTripped); err != nil {
				t.Fatalf("Unmarshal overlay request (%s): %v", overlayWireBytes, err)
			}
			if overlayRoundTripped.Scenario != "baseline" || len(overlayRoundTripped.AccountIDs) != 2 ||
				overlayRoundTripped.ExpectedRevisions["traditional"] != tradRev1.Revision {
				t.Fatalf("unexpected round-tripped overlay request: %+v", overlayRoundTripped)
			}

			// Advance traditional IRA to revision 2 and verify stale expectedRevisions returns ErrRevisionConflict.
			tradRev2, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Revision: tradRev1.Revision,
				Account: planning.InvestmentAccount{
					ID: "traditional", Name: "Juniper Traditional IRA", Kind: "traditional-ira", Institution: "Cedar",
					Owners: []string{"Juniper"}, AsOf: "2025-12-31", Balance: planning.KnownBalance(usd(t, "14321.09")),
				},
			})
			if err != nil || tradRev2.Revision != "2" {
				t.Fatalf("SaveInvestmentAccount rev2: %+v (%v)", tradRev2, err)
			}
			_, err = h.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
				Scenario:          "baseline",
				AccountIDs:        []string{"traditional", "roth"},
				ExpectedRevisions: map[string]planning.Revision{"traditional": tradRev1.Revision, "roth": rothRev1.Revision},
				SourceID:          "traditional",
				DestinationID:     "roth",
				Month:             1,
			})
			if !errors.Is(err, planning.ErrRevisionConflict) || errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrRevisionConflict (not ErrInvalidInput) for stale expectedRevisions, got %v", err)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != "/expectedRevisions/traditional" {
				t.Fatalf("expected pointer /expectedRevisions/traditional, got %q (ok=%v, err=%v)", ptr, ok, err)
			}
			freshOverlayRes, err := h.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
				Scenario:          "baseline",
				AccountIDs:        []string{"traditional", "roth"},
				ExpectedRevisions: map[string]planning.Revision{"traditional": tradRev2.Revision, "roth": rothRev1.Revision},
				SourceID:          "traditional",
				DestinationID:     "roth",
				Month:             1,
			})
			if err != nil {
				t.Fatalf("fresh expectedRevisions failed: %v", err)
			}
			if th := findThreshold(t, freshOverlayRes, "ordinary_bracket"); th.MaxConversion == nil || th.MaxConversion.Cents() != 1432109 {
				t.Fatalf("expected updated balance $14,321.09, got %+v", th)
			}

			// Reject accountIds / expectedRevisions without scenario (Go API and JSON) with exact pointers.
			for _, tc := range []struct {
				name    string
				req     planning.RothConversionComparisonRequest
				pointer string
			}{
				{
					name:    "plan + accountIds",
					req:     planning.RothConversionComparisonRequest{Plan: plan, AccountIDs: []string{"traditional"}, SourceID: "traditional", DestinationID: "roth", Month: 1},
					pointer: "/accountIds",
				},
				{
					name:    "plan + expectedRevisions",
					req:     planning.RothConversionComparisonRequest{Plan: plan, ExpectedRevisions: map[string]planning.Revision{"traditional": "1"}, SourceID: "traditional", DestinationID: "roth", Month: 1},
					pointer: "/expectedRevisions",
				},
				{
					name:    "scenario + empty accountIds",
					req:     planning.RothConversionComparisonRequest{Scenario: "baseline", AccountIDs: []string{}, SourceID: "traditional", DestinationID: "roth", Month: 1},
					pointer: "/accountIds",
				},
				{
					name:    "scenario + blank accountId",
					req:     planning.RothConversionComparisonRequest{Scenario: "baseline", AccountIDs: []string{"   "}, SourceID: "traditional", DestinationID: "roth", Month: 1},
					pointer: "/accountIds/0",
				},
				{
					name:    "scenario + duplicate accountIds",
					req:     planning.RothConversionComparisonRequest{Scenario: "baseline", AccountIDs: []string{"traditional", "traditional"}, SourceID: "traditional", DestinationID: "roth", Month: 1},
					pointer: "/accountIds/1",
				},
				{
					name:    "scenario + expectedRevisions without accountIds",
					req:     planning.RothConversionComparisonRequest{Scenario: "baseline", ExpectedRevisions: map[string]planning.Revision{"traditional": "2"}, SourceID: "traditional", DestinationID: "roth", Month: 1},
					pointer: "/expectedRevisions",
				},
				{
					name:    "scenario + unselected expectedRevisions key",
					req:     planning.RothConversionComparisonRequest{Scenario: "baseline", AccountIDs: []string{"traditional"}, ExpectedRevisions: map[string]planning.Revision{"roth": "1"}, SourceID: "traditional", DestinationID: "roth", Month: 1},
					pointer: "/expectedRevisions",
				},
			} {
				if _, err := h.CompareRothConversions(ctx, tc.req); !errors.Is(err, planning.ErrInvalidInput) {
					t.Errorf("%s: expected ErrInvalidInput on Household.CompareRothConversions, got %v", tc.name, err)
				} else if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.pointer {
					t.Errorf("%s: expected pointer %s, got %q (ok=%v, err=%v)", tc.name, tc.pointer, ptr, ok, err)
				}
			}
			for _, tc := range []struct {
				name    string
				req     planning.RothConversionComparisonRequest
				pointer string
			}{
				{
					name:    "standalone plan + accountIds",
					req:     planning.RothConversionComparisonRequest{Plan: plan, AccountIDs: []string{"traditional"}, SourceID: "traditional", DestinationID: "roth", Month: 1},
					pointer: "/accountIds",
				},
				{
					name:    "standalone plan + expectedRevisions",
					req:     planning.RothConversionComparisonRequest{Plan: plan, ExpectedRevisions: map[string]planning.Revision{"traditional": "1"}, SourceID: "traditional", DestinationID: "roth", Month: 1},
					pointer: "/expectedRevisions",
				},
			} {
				if _, err := planning.CompareRothConversions(ctx, tc.req); !errors.Is(err, planning.ErrInvalidInput) {
					t.Errorf("%s: expected ErrInvalidInput, got %v", tc.name, err)
				} else if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.pointer {
					t.Errorf("%s: expected pointer %s, got %q (ok=%v, err=%v)", tc.name, tc.pointer, ptr, ok, err)
				}
			}
			for _, tc := range []struct {
				name    string
				raw     string
				pointer string
			}{
				{
					name:    "JSON accountIds without scenario",
					raw:     `{"accountIds":["traditional"],"sourceId":"traditional","destinationId":"roth","month":1}`,
					pointer: "/accountIds",
				},
				{
					name:    "JSON expectedRevisions without scenario",
					raw:     `{"expectedRevisions":{"traditional":1},"sourceId":"traditional","destinationId":"roth","month":1}`,
					pointer: "/expectedRevisions",
				},
				{
					name:    "JSON scenario + empty accountIds",
					raw:     `{"scenario":"baseline","accountIds":[],"sourceId":"traditional","destinationId":"roth","month":1}`,
					pointer: "/accountIds",
				},
				{
					name:    "JSON scenario + expectedRevisions without accountIds",
					raw:     `{"scenario":"baseline","expectedRevisions":{"traditional":1},"sourceId":"traditional","destinationId":"roth","month":1}`,
					pointer: "/expectedRevisions",
				},
			} {
				var dst planning.RothConversionComparisonRequest
				err := json.Unmarshal([]byte(tc.raw), &dst)
				if !errors.Is(err, planning.ErrInvalidInput) {
					t.Errorf("%s: expected ErrInvalidInput, got %v", tc.name, err)
				} else if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.pointer {
					t.Errorf("%s: expected pointer %s, got %q (ok=%v, err=%v)", tc.name, tc.pointer, ptr, ok, err)
				}
			}

			// Linked Budget cash (non-round $1,234.56) overrides stored plan cash and tightens cash-limited headroom.
			if _, err := h.SetOpeningCash(ctx, "2026-01-01", usd(t, "1234.56"), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
				Scenario: "baseline", Revision: info.Revision, Action: planning.LinkBudgetCash, Month: "opening",
			}); err != nil {
				t.Fatalf("UseBudgetCash link: %v", err)
			}
			linkedRes, err := h.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
				Scenario: "baseline", SourceID: "traditional", DestinationID: "roth", Month: 1,
			})
			if err != nil || linkedRes.Status != "complete" {
				t.Fatalf("linked Budget cash CompareRothConversions failed: %+v (%v)", linkedRes, err)
			}
			linkedOrd := findThreshold(t, linkedRes, "ordinary_bracket")
			inlineOrd := findThreshold(t, inlineRes, "ordinary_bracket")
			if linkedOrd.Status != "cash_limited" || linkedOrd.MaxConversion == nil || linkedOrd.MaxConversion.Cents() >= inlineOrd.MaxConversion.Cents() {
				t.Fatalf("expected linked $1,234.56 Budget cash to tighten conversion headroom (cash_limited), got linked=%+v inline=%+v", linkedOrd, inlineOrd)
			}
		})
	}
}

func TestCompareRothConversionsDualSpouseMFJMultiOwnerBasisIsolation(t *testing.T) {
	// MFJ household with two age-65 spouses inside the 12% combined enhanced
	// senior deduction phaseout ($150,000-$250,000) and 2028 frozen CMS 2027
	// Medicare IRMAA tier-1 ceiling ($224,000.00).
	//
	// Independent derivation:
	//   Baseline income: $160,000.00.
	//   MFJ 2026 deduction: $32,200 std + 2*$1,650 aged ($3,300)
	//     + 2*($6,000 - 0.06*($160,000 - $150,000)) ($10,800) = $46,300.00.
	//   Baseline taxable: $160,000 - $46,300 = $113,700.00 (22% ceiling $211,400.00).
	//   Baseline federal tax: $2,480 + $9,120 + 0.22*$12,900 = $14,438.00.
	//   Remaining taxable room: $211,400 - $113,700 = $97,700.00.
	//   Inside the 12% MFJ phaseout, each $1 of taxable conversion adds $1.12 to
	//   taxable base -> max taxable conversion = floor($97,700 / 1.12) = $87,232.14.
	//   Joint IRMAA headroom to $224,000.00 = $64,000.00 taxable conversion;
	//   crossing triggers 2 spouses * 12 mo * ($83.70 + $15.40) = $2,378.40 in 2028.
	//
	// Per-owner Form 8606 basis isolation (IRC §408(d)(2)):
	//   - Juniper owns two traditional IRAs totaling $200,000 ($120k + $80k) with
	//     $40,000.00 opening basis (20% nontaxable / 80% taxable):
	//       * Ordinary bracket cap: $109,040.18 gross (exempt round(0.20*$109,040.18)
	//         = $21,808.04 -> $87,232.14 taxable; $109,040.19 yields $87,232.15 taxable
	//         and crosses $211,400.00).
	//       * IRMAA cap: $80,000.00 gross ($16,000.00 exempt -> $64,000.00 taxable,
	//         joint MAGI $224,000.00, surcharge $0.00; $80,000.01 -> $2,378.40).
	//   - Oak owns one traditional IRA of $150,000 with $0.00 opening basis (100% taxable):
	//       * Ordinary bracket cap: $87,232.14 gross ($87,232.15 crosses $211,400.00).
	//       * IRMAA cap: $64,000.00 gross ($64,000.01 -> $2,378.40).
	ac1 := loadExamplePlan(t, "baseline-income-tax.json")
	plan := loadExamplePlan(t, "medicare-premium-lookback.json")
	plan.HouseholdRMD.Conversions = nil
	plan.HouseholdRMD.FilingStatus = planning.FilingStatusMarriedJoint
	income160k := usd(t, "160000.00")
	plan.DesiredAnnualSpend = &income160k
	plan.HouseholdRMD.OtherOrdinaryIncome = income160k
	plan.Cash.InitialValue = usd(t, "150000.00")
	plan.HouseholdRMD.IncomeTaxFunding = ac1.HouseholdRMD.IncomeTaxFunding
	plan.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
		TaxpayerBirthDates: []string{"1961-01-02", "1961-03-04"},
	}

	juniperOwner := "Juniper"
	juniperID1 := "juniper-trad-1"
	juniperID2 := "juniper-trad-2"
	oakOwner := "Oak"
	oakID := "oak-trad"
	fortyK := usd(t, "40000.00")
	zeroUSD := usd(t, "0.00")

	plan.HouseholdRMD.Accounts = []planning.HouseholdIRA{
		{
			ID:                        &juniperID1,
			OwnerID:                   &juniperOwner,
			BirthYear:                 1961,
			AnnualReturn:              0,
			PriorDecemberBalance:      usd(t, "120000.00"),
			OpeningNondeductibleBasis: &fortyK,
		},
		{
			ID:                   &juniperID2,
			OwnerID:              &juniperOwner,
			BirthYear:            1961,
			AnnualReturn:         0,
			PriorDecemberBalance: usd(t, "80000.00"),
		},
		{
			ID:                        &oakID,
			OwnerID:                   &oakOwner,
			BirthYear:                 1961,
			AnnualReturn:              0,
			PriorDecemberBalance:      usd(t, "150000.00"),
			OpeningNondeductibleBasis: &zeroUSD,
		},
	}
	plan.HouseholdRMD.RothAccounts = []planning.HouseholdRothIRA{
		{ID: "juniper-roth", OwnerID: "Juniper", OpeningBalance: zeroUSD, AnnualReturn: 0},
		{ID: "oak-roth", OwnerID: "Oak", OpeningBalance: zeroUSD, AnnualReturn: 0},
	}
	plan.HouseholdRMD.MedicareSurcharges.HistoricalIncome = []planning.MedicareHistoricalIncome{
		{IncomeYear: 2024, MAGI: income160k, FilingStatus: planning.FilingStatusMarriedJoint},
		{IncomeYear: 2025, MAGI: income160k, FilingStatus: planning.FilingStatusMarriedJoint},
	}
	plan.HouseholdRMD.MedicareSurcharges.People = []planning.MedicareBeneficiary{
		{
			PersonID: "Juniper",
			PartB:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2028-12"},
			PartD:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2028-12"},
		},
		{
			PersonID: "Oak",
			PartB:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2028-12"},
			PartD:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2028-12"},
		},
	}

	// 1. Juniper converts using her isolated 20% basis pool across two traditional IRAs.
	resJuniper, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          plan,
		SourceID:      "juniper-trad-1",
		DestinationID: "juniper-roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "80000.01"), usd(t, "109040.19")},
	})
	if err != nil || resJuniper.Status != "complete" {
		t.Fatalf("Juniper dual-spouse conversion failed: %+v (%v)", resJuniper, err)
	}
	jOrd := findThreshold(t, resJuniper, "ordinary_bracket")
	if jOrd.Status != "at_threshold" || *jOrd.BaselineIncome != usd(t, "113700.00") || *jOrd.IncomeCeiling != usd(t, "211400.00") || *jOrd.MaxConversion != usd(t, "109040.18") {
		t.Fatalf("Juniper ordinary threshold mismatch: %+v", jOrd)
	}
	jIRMAA := findThreshold(t, resJuniper, "medicare_irmaa")
	if jIRMAA.Status != "at_threshold" || jIRMAA.PremiumYear != 2028 || *jIRMAA.IncomeCeiling != usd(t, "224000.00") || *jIRMAA.MaxConversion != usd(t, "80000.00") {
		t.Fatalf("Juniper IRMAA threshold mismatch: %+v", jIRMAA)
	}
	jSafeIRMAA := findCandidate(t, resJuniper, "80000.00")
	jOverIRMAA := findCandidate(t, resJuniper, "80000.01")
	if *jSafeIRMAA.IRMAAMAGI != usd(t, "224000.00") || *jSafeIRMAA.IRMAASurcharge != usd(t, "0.00") ||
		*jOverIRMAA.IRMAAMAGI != usd(t, "224000.01") || *jOverIRMAA.IRMAASurcharge != usd(t, "2378.40") {
		t.Fatalf("Juniper IRMAA boundary mismatch: safe=%+v over=%+v", jSafeIRMAA, jOverIRMAA)
	}
	jOrdCap := findCandidate(t, resJuniper, "109040.18")
	jOrdOver := findCandidate(t, resJuniper, "109040.19")
	if *jOrdCap.OrdinaryTaxableIncome != usd(t, "211400.00") || *jOrdCap.FederalIncomeTax != usd(t, "35932.00") ||
		*jOrdCap.DeltaFederalIncomeTax != usd(t, "21494.00") || *jOrdOver.OrdinaryTaxableIncome != usd(t, "211400.01") {
		t.Fatalf("Juniper bracket boundary mismatch: cap=%+v over=%+v", jOrdCap, jOrdOver)
	}
	for _, c := range resJuniper.Candidates {
		fedTax, rows := replayAnnualFederalTax(t, plan, "juniper-trad-1", "juniper-roth", 1, c.Amount, 36)
		if *c.FederalIncomeTax != fedTax || *c.CashAtMonth12 != rows[12].Cash || *c.CashAtHorizon != rows[36].Cash {
			t.Fatalf("Juniper replay mismatch at %s: got tax=%s m12=%s m36=%s, replay tax=%s m12=%s m36=%s",
				c.Amount, *c.FederalIncomeTax, *c.CashAtMonth12, *c.CashAtHorizon, fedTax, rows[12].Cash, rows[36].Cash)
		}
	}

	// 2. Oak converts using his isolated 0% basis pool; joint MAGI/tax/IRMAA still couple identically.
	resOak, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          plan,
		SourceID:      "oak-trad",
		DestinationID: "oak-roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "64000.01"), usd(t, "87232.15")},
	})
	if err != nil || resOak.Status != "complete" {
		t.Fatalf("Oak dual-spouse conversion failed: %+v (%v)", resOak, err)
	}
	oOrd := findThreshold(t, resOak, "ordinary_bracket")
	if oOrd.Status != "at_threshold" || *oOrd.BaselineIncome != usd(t, "113700.00") || *oOrd.IncomeCeiling != usd(t, "211400.00") || *oOrd.MaxConversion != usd(t, "87232.14") {
		t.Fatalf("Oak ordinary threshold mismatch: %+v", oOrd)
	}
	oIRMAA := findThreshold(t, resOak, "medicare_irmaa")
	if oIRMAA.Status != "at_threshold" || *oIRMAA.IncomeCeiling != usd(t, "224000.00") || *oIRMAA.MaxConversion != usd(t, "64000.00") {
		t.Fatalf("Oak IRMAA threshold mismatch: %+v", oIRMAA)
	}
	oSafeIRMAA := findCandidate(t, resOak, "64000.00")
	oOverIRMAA := findCandidate(t, resOak, "64000.01")
	if *oSafeIRMAA.IRMAAMAGI != usd(t, "224000.00") || *oSafeIRMAA.IRMAASurcharge != usd(t, "0.00") ||
		*oOverIRMAA.IRMAAMAGI != usd(t, "224000.01") || *oOverIRMAA.IRMAASurcharge != usd(t, "2378.40") {
		t.Fatalf("Oak IRMAA boundary mismatch: safe=%+v over=%+v", oSafeIRMAA, oOverIRMAA)
	}
	oOrdCap := findCandidate(t, resOak, "87232.14")
	oOrdOver := findCandidate(t, resOak, "87232.15")
	if *oOrdCap.OrdinaryTaxableIncome != usd(t, "211400.00") || *oOrdCap.FederalIncomeTax != usd(t, "35932.00") ||
		*oOrdCap.DeltaFederalIncomeTax != usd(t, "21494.00") || *oOrdOver.OrdinaryTaxableIncome != usd(t, "211400.01") {
		t.Fatalf("Oak bracket boundary mismatch: cap=%+v over=%+v", oOrdCap, oOrdOver)
	}
	for _, c := range resOak.Candidates {
		fedTax, rows := replayAnnualFederalTax(t, plan, "oak-trad", "oak-roth", 1, c.Amount, 36)
		if *c.FederalIncomeTax != fedTax || *c.CashAtMonth12 != rows[12].Cash || *c.CashAtHorizon != rows[36].Cash {
			t.Fatalf("Oak replay mismatch at %s: got tax=%s m12=%s m36=%s, replay tax=%s m12=%s m36=%s",
				c.Amount, *c.FederalIncomeTax, *c.CashAtMonth12, *c.CashAtHorizon, fedTax, rows[12].Cash, rows[36].Cash)
		}
	}

	// 3. Cross-spouse conversion (Juniper IRA -> Oak Roth) must fail closed.
	if _, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          plan,
		SourceID:      "juniper-trad-1",
		DestinationID: "oak-roth",
		Month:         1,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for cross-spouse conversion, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/destinationId" {
		t.Fatalf("expected pointer /destinationId for cross-spouse conversion, got %q (ok=%v)", ptr, ok)
	}

	// 4. Missing basis on Oak alone must still return insufficient_input pointing to Oak's account.
	missingOak := plan
	rmdMissing := *plan.HouseholdRMD
	accsMissing := slices.Clone(rmdMissing.Accounts)
	accsMissing[2].OpeningNondeductibleBasis = nil
	rmdMissing.Accounts = accsMissing
	missingOak.HouseholdRMD = &rmdMissing
	resMissing, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          missingOak,
		SourceID:      "juniper-trad-1",
		DestinationID: "juniper-roth",
		Month:         1,
	})
	if err != nil || resMissing.Status != "insufficient_input" || len(resMissing.Issues) != 1 || resMissing.Issues[0].Pointer != "/plan/householdRmd/accounts/2/openingNondeductibleBasis" {
		t.Fatalf("expected insufficient_input for Oak's missing basis, got %+v (%v)", resMissing, err)
	}
}

func TestCompareRothConversionsMidYearAndYearEndReplay(t *testing.T) {
	// 1. Nonzero cash growth + nonzero IRA growth: compare month 6 vs month 12.
	// With $10,000.00 cash earning 6% APR, converting in month 6 pays conversion
	// tax 6 months earlier than month 12, reducing month-12 ending cash by lost
	// cash interest; every candidate must match planning.Forecast to the exact cent.
	for _, month := range []int{6, 12} {
		plan := loadExamplePlan(t, "baseline-income-tax.json")
		plan.HouseholdRMD.Conversions = nil
		plan.Cash.AnnualAppreciationRate = 0.06
		plan.HouseholdRMD.Accounts[0].AnnualReturn = 0.06

		res, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
			Plan:          plan,
			SourceID:      "traditional",
			DestinationID: "roth",
			Month:         month,
			Amounts:       []planning.USD{usd(t, "10000.00"), usd(t, "19550.01"), usd(t, "19551.00")},
		})
		if err != nil || res.Status != "complete" {
			t.Fatalf("month %d conversion failed: %+v (%v)", month, res, err)
		}
		ord := findThreshold(t, res, "ordinary_bracket")
		if ord.Status != "at_threshold" || *ord.MaxConversion != usd(t, "19550.00") {
			t.Fatalf("month %d ordinary threshold mismatch: %+v", month, ord)
		}
		for _, c := range res.Candidates {
			fedTax, rows := replayAnnualFederalTax(t, plan, "traditional", "roth", month, c.Amount, 12)
			if *c.FederalIncomeTax != fedTax || *c.CashAtMonth12 != rows[12].Cash || *c.CashAtHorizon != rows[12].Cash {
				t.Fatalf("month %d replay mismatch at %s: got tax=%s m12=%s, replay tax=%s m12=%s",
					month, c.Amount, *c.FederalIncomeTax, *c.CashAtMonth12, fedTax, rows[12].Cash)
			}
			// Confirm conversion tax settled in the selected conversion month.
			if c.Amount.Cents() > 0 && (rows[month].RMD == nil || rows[month].RMD.IncomeTax == nil || rows[month].RMD.IncomeTax.TotalLiability.Cents() <= 0) {
				t.Fatalf("month %d expected positive tax liability in conversion month for %s", month, c.Amount)
			}
		}
	}

	// Verify month 12 preserves strictly more ending cash than month 6 when cash earns interest.
	growthPlan := loadExamplePlan(t, "baseline-income-tax.json")
	growthPlan.HouseholdRMD.Conversions = nil
	growthPlan.Cash.AnnualAppreciationRate = 0.06
	resM6, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: growthPlan, SourceID: "traditional", DestinationID: "roth", Month: 6,
	})
	if err != nil {
		t.Fatal(err)
	}
	resM12, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: growthPlan, SourceID: "traditional", DestinationID: "roth", Month: 12,
	})
	if err != nil {
		t.Fatal(err)
	}
	cM6 := findCandidate(t, resM6, "19550.00")
	cM12 := findCandidate(t, resM12, "19550.00")
	if cM12.CashAtMonth12.Cents() <= cM6.CashAtMonth12.Cents() {
		t.Fatalf("expected month 12 conversion cash (%s) > month 6 conversion cash (%s) under 6%% cash return",
			*cM12.CashAtMonth12, *cM6.CashAtMonth12)
	}

	// 2. Small growing IRA ($10,000 opening, 12% annual return): convertible
	// source balance grows between month 6 and month 12 and matches forecast replay.
	smallGrow := loadExamplePlan(t, "baseline-income-tax.json")
	smallGrow.HouseholdRMD.Conversions = nil
	smallGrow.HouseholdRMD.Accounts[0].PriorDecemberBalance = usd(t, "10000.00")
	smallGrow.HouseholdRMD.Accounts[0].AnnualReturn = 0.12
	resSmallM6, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: smallGrow, SourceID: "traditional", DestinationID: "roth", Month: 6,
	})
	if err != nil {
		t.Fatal(err)
	}
	resSmallM12, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: smallGrow, SourceID: "traditional", DestinationID: "roth", Month: 12,
	})
	if err != nil {
		t.Fatal(err)
	}
	ordSmallM6 := findThreshold(t, resSmallM6, "ordinary_bracket")
	ordSmallM12 := findThreshold(t, resSmallM12, "ordinary_bracket")
	if ordSmallM6.Status != "source_limited" || ordSmallM12.Status != "source_limited" {
		t.Fatalf("expected source_limited on small growing IRA: m6=%+v m12=%+v", ordSmallM6, ordSmallM12)
	}
	if ordSmallM6.MaxConversion.Cents() <= 1000000 || ordSmallM12.MaxConversion.Cents() <= ordSmallM6.MaxConversion.Cents() {
		t.Fatalf("expected growing source cap m12 (%s) > m6 (%s) > $10,000.00", *ordSmallM12.MaxConversion, *ordSmallM6.MaxConversion)
	}
	for _, tc := range []struct {
		month int
		res   planning.RothConversionComparisonResult
	}{{6, resSmallM6}, {12, resSmallM12}} {
		for _, c := range tc.res.Candidates {
			fedTax, rows := replayAnnualFederalTax(t, smallGrow, "traditional", "roth", tc.month, c.Amount, 12)
			if *c.FederalIncomeTax != fedTax || *c.CashAtMonth12 != rows[12].Cash {
				t.Fatalf("small growing IRA month %d replay mismatch at %s: got tax=%s cash=%s, replay tax=%s cash=%s",
					tc.month, c.Amount, *c.FederalIncomeTax, *c.CashAtMonth12, fedTax, rows[12].Cash)
			}
		}
	}

	// 3. Form 8606 pro-rata basis ($20,000 on $100,000 IRA) at month 6 and month 12
	// matches forecast replay to the exact cent.
	basisPlan := loadExamplePlan(t, "baseline-income-tax.json")
	basisPlan.HouseholdRMD.Conversions = nil
	twentyK := usd(t, "20000.00")
	basisPlan.HouseholdRMD.Accounts[0].OpeningNondeductibleBasis = &twentyK
	for _, month := range []int{6, 12} {
		resBasis, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
			Plan:          basisPlan,
			SourceID:      "traditional",
			DestinationID: "roth",
			Month:         month,
			Amounts:       []planning.USD{usd(t, "24437.51")},
		})
		if err != nil || resBasis.Status != "complete" {
			t.Fatalf("basis month %d failed: %+v (%v)", month, resBasis, err)
		}
		ordBasis := findThreshold(t, resBasis, "ordinary_bracket")
		if ordBasis.Status != "at_threshold" || *ordBasis.MaxConversion != usd(t, "24437.50") {
			t.Fatalf("basis month %d threshold mismatch: %+v", month, ordBasis)
		}
		for _, c := range resBasis.Candidates {
			fedTax, rows := replayAnnualFederalTax(t, basisPlan, "traditional", "roth", month, c.Amount, 12)
			if *c.FederalIncomeTax != fedTax || *c.CashAtMonth12 != rows[12].Cash {
				t.Fatalf("basis month %d replay mismatch at %s: got tax=%s cash=%s, replay tax=%s cash=%s",
					month, c.Amount, *c.FederalIncomeTax, *c.CashAtMonth12, fedTax, rows[12].Cash)
			}
		}
	}

	// 4. Cash-limited mid-year vs year-end conversions:
	// (a) With $546.00 opening cash (0% return) and $55,000 income/spend, available
	// conversion-date cash in month 12 is exactly $546.00. Inside the 12% bracket:
	// 0.12 * $4,550.04 = $546.0048 -> rounds to $546.00 (executable), while
	// 0.12 * $4,550.05 = $546.006 -> $546.01 (> $546.00 -> cash_limited).
	tightCash := loadExamplePlan(t, "baseline-income-tax.json")
	tightCash.HouseholdRMD.Conversions = nil
	tightCash.Cash.InitialValue = usd(t, "546.00")
	resTight12, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          tightCash,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         12,
		Amounts:       []planning.USD{usd(t, "4550.05")},
	})
	if err != nil || resTight12.Status != "complete" {
		t.Fatalf("tight cash month 12 failed: %+v (%v)", resTight12, err)
	}
	ordTight12 := findThreshold(t, resTight12, "ordinary_bracket")
	if ordTight12.Status != "cash_limited" || ordTight12.MaxConversion == nil || *ordTight12.MaxConversion != usd(t, "4550.04") {
		t.Fatalf("tight cash month 12 threshold mismatch: %+v", ordTight12)
	}
	cTightCap := findCandidate(t, resTight12, "4550.04")
	cTightOver := findCandidate(t, resTight12, "4550.05")
	if cTightCap.Status != "evaluated" || *cTightCap.CashAtMonth12 != usd(t, "0.00") || *cTightCap.DeltaFederalIncomeTax != usd(t, "546.00") ||
		cTightOver.Status != "cash_limited" || cTightOver.FederalIncomeTax != nil {
		t.Fatalf("tight cash month 12 candidates mismatch: cap=%+v over=%+v", cTightCap, cTightOver)
	}
	fedTaxTight, rowsTight := replayAnnualFederalTax(t, tightCash, "traditional", "roth", 12, usd(t, "4550.04"), 12)
	if *cTightCap.FederalIncomeTax != fedTaxTight || *cTightCap.CashAtMonth12 != rowsTight[12].Cash {
		t.Fatalf("tight cash month 12 replay mismatch: got tax=%s cash=%s, replay tax=%s cash=%s",
			*cTightCap.FederalIncomeTax, *cTightCap.CashAtMonth12, fedTaxTight, rowsTight[12].Cash)
	}

	// (b) With $1,000.00 cash growing at 6% APR, month 12 has more cash available
	// for conversion tax than month 6; both cash_limited maxima match forecast replay.
	growCash := loadExamplePlan(t, "baseline-income-tax.json")
	growCash.HouseholdRMD.Conversions = nil
	growCash.Cash.InitialValue = usd(t, "1000.00")
	growCash.Cash.AnnualAppreciationRate = 0.06
	resCashM6, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: growCash, SourceID: "traditional", DestinationID: "roth", Month: 6,
	})
	if err != nil {
		t.Fatal(err)
	}
	resCashM12, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: growCash, SourceID: "traditional", DestinationID: "roth", Month: 12,
	})
	if err != nil {
		t.Fatal(err)
	}
	ordCashM6 := findThreshold(t, resCashM6, "ordinary_bracket")
	ordCashM12 := findThreshold(t, resCashM12, "ordinary_bracket")
	if ordCashM6.Status != "cash_limited" || ordCashM12.Status != "cash_limited" ||
		ordCashM12.MaxConversion.Cents() <= ordCashM6.MaxConversion.Cents() {
		t.Fatalf("expected cash_limited m12 (%+v) > m6 (%+v)", ordCashM12, ordCashM6)
	}
	for _, tc := range []struct {
		month int
		res   planning.RothConversionComparisonResult
	}{{6, resCashM6}, {12, resCashM12}} {
		for _, c := range tc.res.Candidates {
			fedTax, rows := replayAnnualFederalTax(t, growCash, "traditional", "roth", tc.month, c.Amount, 12)
			if *c.FederalIncomeTax != fedTax || *c.CashAtMonth12 != rows[12].Cash {
				t.Fatalf("growing cash month %d replay mismatch at %s: got tax=%s cash=%s, replay tax=%s cash=%s",
					tc.month, c.Amount, *c.FederalIncomeTax, *c.CashAtMonth12, fedTax, rows[12].Cash)
			}
		}
	}
}

func makeRothAge60Plan(t *testing.T, status planning.FilingStatus, ordinary, withholding, spend, cash, ira, basis string) planning.Plan {
	t.Helper()
	plan := loadExamplePlan(t, "baseline-income-tax.json")
	age60 := 60.0
	plan.Age = &age60
	plan.RetirementAge = &age60
	spendUSD := usd(t, spend)
	plan.DesiredAnnualSpend = &spendUSD
	plan.Cash.InitialValue = usd(t, cash)
	plan.Cash.AnnualAppreciationRate = 0
	plan.HouseholdRMD.Conversions = nil
	plan.HouseholdRMD.FilingStatus = status
	plan.HouseholdRMD.OtherOrdinaryIncome = usd(t, ordinary)
	plan.HouseholdRMD.IncomeTaxFunding.AnnualFederalWithholding = usd(t, withholding)
	birthDates := []string{"1966-01-02"}
	if status == planning.FilingStatusMarriedJoint {
		birthDates = []string{"1966-01-02", "1966-06-15"}
	}
	plan.HouseholdRMD.SeniorDeductions.TaxpayerBirthDates = birthDates
	plan.HouseholdRMD.Accounts[0].BirthYear = 1966
	plan.HouseholdRMD.Accounts[0].PriorDecemberBalance = usd(t, ira)
	b := usd(t, basis)
	plan.HouseholdRMD.Accounts[0].OpeningNondeductibleBasis = &b
	return plan
}

func TestCompareRothConversionsLTCGStackingAndNIIT(t *testing.T) {
	// 1. Omitting preferentialIncome and netInvestmentIncome produces byte-identical
	// v1 exclusions and omits all new breakdown fields from marshaled JSON.
	basePlan := loadExamplePlan(t, "baseline-income-tax.json")
	basePlan.HouseholdRMD.Conversions = nil
	v1Res, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: basePlan, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	wantV1Exclusions := []string{"state_tax", "preferential_gains", "niit", "itemized_deductions", "irmaa_appeal"}
	if !slices.Equal(v1Res.Exclusions, wantV1Exclusions) {
		t.Fatalf("v1 exclusions = %v, want %v", v1Res.Exclusions, wantV1Exclusions)
	}
	rawV1, err := json.Marshal(v1Res)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"preferentialTax", "deltaPreferentialTax", "niitMagi", "niitTax", "deltaNiitTax"} {
		if strings.Contains(string(rawV1), forbidden) {
			t.Fatalf("omitted opt-in fields leaked %q into v1 JSON: %s", forbidden, rawV1)
		}
	}

	// 2a. Single filer age 60 ($16,100 std ded), $40,000 ordinary taxable ($56,100 gross)
	// + $20,000 LTCG converting $10,000:
	// 2026 Schedule D single 0% LTCG top is $49,450 (Rev. Proc. 2025-32), so $9,450 shifts
	// 0% -> 15% (+$1,417.50 LTCG tax) on top of +$1,200.00 12% ordinary tax (+$2,617.50 total).
	plan40k := makeRothAge60Plan(t, planning.FilingStatusSingle, "56100.00", "4552.00", "51548.00", "10000.00", "100000.00", "0.00")
	ltcg20k := usd(t, "20000.00")
	res40k, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                  plan40k,
		SourceID:              "traditional",
		DestinationID:         "roth",
		Month:                 1,
		Amounts:               []planning.USD{usd(t, "10000.00")},
		PreferentialIncome:    &ltcg20k,
		RequiredTaxTreatments: []string{"preferential_gains"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res40k.Status != "complete" {
		t.Fatalf("expected complete when preferential_gains satisfied by opt-in, got %+v", res40k)
	}
	if !slices.Equal(res40k.Exclusions, []string{"state_tax", "niit", "itemized_deductions", "irmaa_appeal"}) {
		t.Fatalf("unexpected exclusions with preferentialIncome: %v", res40k.Exclusions)
	}
	c40k0 := findCandidate(t, res40k, "0.00")
	c40k10 := findCandidate(t, res40k, "10000.00")
	if *c40k0.OrdinaryTaxableIncome != usd(t, "40000.00") || *c40k0.PreferentialTax != usd(t, "1582.50") ||
		*c40k0.DeltaPreferentialTax != usd(t, "0.00") || *c40k0.FederalIncomeTax != usd(t, "6134.50") {
		t.Fatalf("unexpected $40k LTCG baseline candidate: %+v", c40k0)
	}
	if *c40k10.OrdinaryTaxableIncome != usd(t, "50000.00") || *c40k10.PreferentialTax != usd(t, "3000.00") ||
		*c40k10.DeltaPreferentialTax != usd(t, "1417.50") || *c40k10.FederalIncomeTax != usd(t, "8752.00") ||
		*c40k10.DeltaFederalIncomeTax != usd(t, "2617.50") || *c40k10.CashAtMonth12 != usd(t, "7382.50") {
		t.Fatalf("unexpected $40k + $10k LTCG candidate: %+v", c40k10)
	}
	if c40k10.NIITMAGI != nil || c40k10.NIITTax != nil || c40k10.DeltaNIITTax != nil {
		t.Fatalf("NIIT fields should be omitted when netInvestmentIncome is nil: %+v", c40k10)
	}

	// 2b. Single filer age 60, $39,450 ordinary taxable ($55,550 gross) + $20,000 LTCG
	// converting $10,000: all $10,000 shifts 0% -> 15% ($39,450 -> $49,450) for exact
	// +$1,500.00 incremental LTCG tax on top of +$1,200.00 12% ordinary tax (+$2,700.00 total).
	plan39450 := makeRothAge60Plan(t, planning.FilingStatusSingle, "55550.00", "4486.00", "51064.00", "10000.00", "100000.00", "0.00")
	res39450, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:               plan39450,
		SourceID:           "traditional",
		DestinationID:      "roth",
		Month:              1,
		Amounts:            []planning.USD{usd(t, "10000.00")},
		PreferentialIncome: &ltcg20k,
	})
	if err != nil {
		t.Fatal(err)
	}
	c39450Base := findCandidate(t, res39450, "0.00")
	c39450Conv := findCandidate(t, res39450, "10000.00")
	if *c39450Base.PreferentialTax != usd(t, "1500.00") || *c39450Conv.PreferentialTax != usd(t, "3000.00") ||
		*c39450Conv.DeltaPreferentialTax != usd(t, "1500.00") || *c39450Conv.DeltaFederalIncomeTax != usd(t, "2700.00") ||
		*c39450Conv.CashAtMonth12 != usd(t, "7300.00") {
		t.Fatalf("unexpected exact +$1,500.00 LTCG shift candidate: base=%+v conv=%+v", c39450Base, c39450Conv)
	}

	// 2c. Single filer crossing 15% -> 20% LTCG threshold ($545,500 single):
	// $540,000 ordinary taxable + $20,000 LTCG converting $10,000 pushes $5,500 from 15% to 20% (+$275.00).
	plan540k := makeRothAge60Plan(t, planning.FilingStatusSingle, "556100.00", "160000.00", "396100.00", "50000.00", "100000.00", "0.00")
	res540k, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:               plan540k,
		SourceID:           "traditional",
		DestinationID:      "roth",
		Month:              1,
		Amounts:            []planning.USD{usd(t, "10000.00")},
		PreferentialIncome: &ltcg20k,
	})
	if err != nil {
		t.Fatal(err)
	}
	c540kBase := findCandidate(t, res540k, "0.00")
	c540kConv := findCandidate(t, res540k, "10000.00")
	if *c540kBase.PreferentialTax != usd(t, "3725.00") || *c540kConv.PreferentialTax != usd(t, "4000.00") ||
		*c540kConv.DeltaPreferentialTax != usd(t, "275.00") {
		t.Fatalf("unexpected 15%%->20%% LTCG candidate: base=%+v conv=%+v", c540kBase, c540kConv)
	}

	// 2d. Standard deduction spillover (IRS QDCGT Worksheet):
	// Single age 65 ($24,150 total ded), $10,000 ordinary income, $60,000 LTCG:
	// Baseline taxable = $45,850 ($0 ord, $45,850 LTCG @ 0% = $0.00).
	// Converting $10,000 consumes $10,000 of deduction -> $55,850 LTCG -> $6,400 @ 15% = $960.00 LTCG tax!
	planSpill := loadExamplePlan(t, "baseline-income-tax.json")
	planSpill.HouseholdRMD.Conversions = nil
	planSpill.HouseholdRMD.OtherOrdinaryIncome = usd(t, "10000.00")
	spendSpill := usd(t, "10000.00")
	planSpill.DesiredAnnualSpend = &spendSpill
	planSpill.Cash.InitialValue = usd(t, "10000.00")
	ltcg60k := usd(t, "60000.00")
	resSpill, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:               planSpill,
		SourceID:           "traditional",
		DestinationID:      "roth",
		Month:              1,
		Amounts:            []planning.USD{usd(t, "10000.00")},
		PreferentialIncome: &ltcg60k,
	})
	if err != nil {
		t.Fatal(err)
	}
	cSpillBase := findCandidate(t, resSpill, "0.00")
	cSpillConv := findCandidate(t, resSpill, "10000.00")
	if *cSpillBase.OrdinaryTaxableIncome != usd(t, "0.00") || *cSpillBase.PreferentialTax != usd(t, "0.00") ||
		*cSpillConv.OrdinaryTaxableIncome != usd(t, "0.00") || *cSpillConv.PreferentialTax != usd(t, "960.00") ||
		*cSpillConv.DeltaPreferentialTax != usd(t, "960.00") || *cSpillConv.DeltaFederalIncomeTax != usd(t, "960.00") {
		t.Fatalf("unexpected deduction spillover LTCG candidate: base=%+v conv=%+v", cSpillBase, cSpillConv)
	}

	// 3a. Single filer at $195,000 MAGI with $20,000 NII converting $10,000:
	// Triggers exact +$190.00 3.8% NIIT (3.8% * ($205,000 - $200,000)) on top of +$2,400.00 24% ordinary tax.
	// With $2,500.00 available cash, NIIT tightens cash-limited headroom from $10,416.66 down to $9,676.27,
	// making the $10,000.00 candidate cash_limited.
	planNIIT := makeRothAge60Plan(t, planning.FilingStatusSingle, "195000.00", "35534.00", "159466.00", "2500.00", "100000.00", "0.00")
	resNoNIIT, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          planNIIT,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "10000.00")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ordNoNIIT := findThreshold(t, resNoNIIT, "ordinary_bracket")
	// round(10416.68 * 0.24) = $2,500.00; round(10416.69 * 0.24) = $2,500.01.
	if ordNoNIIT.Status != "cash_limited" || *ordNoNIIT.MaxConversion != usd(t, "10416.68") {
		t.Fatalf("without NIIT expected cash_limited $10,416.68, got %+v", ordNoNIIT)
	}
	cNoNIIT10k := findCandidate(t, resNoNIIT, "10000.00")
	if cNoNIIT10k.Status != "evaluated" || *cNoNIIT10k.DeltaFederalIncomeTax != usd(t, "2400.00") {
		t.Fatalf("without NIIT expected $10k evaluated at $2,400.00 delta tax, got %+v", cNoNIIT10k)
	}

	nii20k := usd(t, "20000.00")
	resWithNIITTight, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                  planNIIT,
		SourceID:              "traditional",
		DestinationID:         "roth",
		Month:                 1,
		Amounts:               []planning.USD{usd(t, "10000.00")},
		NetInvestmentIncome:   &nii20k,
		RequiredTaxTreatments: []string{"niit"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resWithNIITTight.Status != "complete" {
		t.Fatalf("expected complete when niit satisfied by opt-in, got %+v", resWithNIITTight)
	}
	if !slices.Equal(resWithNIITTight.Exclusions, []string{"state_tax", "preferential_gains", "itemized_deductions", "irmaa_appeal"}) {
		t.Fatalf("unexpected exclusions with netInvestmentIncome: %v", resWithNIITTight.Exclusions)
	}
	ordTight := findThreshold(t, resWithNIITTight, "ordinary_bracket")
	if ordTight.Status != "cash_limited" || *ordTight.MaxConversion != usd(t, "9676.27") {
		t.Fatalf("with NIIT expected tightened cash_limited $9,676.27, got %+v", ordTight)
	}
	cTightCap := findCandidate(t, resWithNIITTight, "9676.27")
	if cTightCap.Status != "evaluated" || *cTightCap.DeltaNIITTax != usd(t, "177.70") ||
		*cTightCap.DeltaFederalIncomeTax != usd(t, "2500.00") || *cTightCap.CashAtMonth12 != usd(t, "0.00") {
		t.Fatalf("unexpected tightened NIIT cap candidate: %+v", cTightCap)
	}
	cTight10k := findCandidate(t, resWithNIITTight, "10000.00")
	if cTight10k.Status != "cash_limited" || cTight10k.NIITMAGI != nil || cTight10k.NIITTax != nil || cTight10k.DeltaNIITTax != nil {
		t.Fatalf("expected $10k candidate to be cash_limited with nil NIIT fields, got %+v", cTight10k)
	}

	// With $2,590.00 cash, $10,000.00 is exactly executable and triggers +$190.00 NIIT ($2,590.00 total delta tax).
	planNIITFunded := makeRothAge60Plan(t, planning.FilingStatusSingle, "195000.00", "35534.00", "159466.00", "2590.00", "100000.00", "0.00")
	resNIITFunded, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                planNIITFunded,
		SourceID:            "traditional",
		DestinationID:       "roth",
		Month:               1,
		Amounts:             []planning.USD{usd(t, "10000.00")},
		NetInvestmentIncome: &nii20k,
	})
	if err != nil {
		t.Fatal(err)
	}
	cNIITBase := findCandidate(t, resNIITFunded, "0.00")
	cNIIT10k := findCandidate(t, resNIITFunded, "10000.00")
	if *cNIITBase.NIITMAGI != usd(t, "195000.00") || *cNIITBase.NIITTax != usd(t, "0.00") || *cNIITBase.DeltaNIITTax != usd(t, "0.00") {
		t.Fatalf("unexpected NIIT baseline candidate: %+v", cNIITBase)
	}
	if cNIIT10k.Status != "evaluated" || *cNIIT10k.NIITMAGI != usd(t, "205000.00") ||
		*cNIIT10k.NIITTax != usd(t, "190.00") || *cNIIT10k.DeltaNIITTax != usd(t, "190.00") ||
		*cNIIT10k.DeltaFederalIncomeTax != usd(t, "2590.00") || *cNIIT10k.CashAtMonth12 != usd(t, "0.00") {
		t.Fatalf("unexpected funded NIIT $10k candidate: %+v", cNIIT10k)
	}

	// 3b. Combined preferentialIncome + netInvestmentIncome ($175,000 ordinary + $20,000 LTCG + $20,000 NII)
	// => MAGI = $195,000 (no double-counting of NII), converting $10,000 => MAGI $205,000 => +$190.00 NIIT.
	planCombined := makeRothAge60Plan(t, planning.FilingStatusSingle, "175000.00", "30734.00", "144266.00", "10000.00", "100000.00", "0.00")
	resCombined, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                  planCombined,
		SourceID:              "traditional",
		DestinationID:         "roth",
		Month:                 1,
		Amounts:               []planning.USD{usd(t, "10000.00")},
		PreferentialIncome:    &ltcg20k,
		NetInvestmentIncome:   &nii20k,
		RequiredTaxTreatments: []string{"preferential_gains", "niit"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resCombined.Status != "complete" || !slices.Equal(resCombined.Exclusions, []string{"state_tax", "itemized_deductions", "irmaa_appeal"}) {
		t.Fatalf("unexpected combined status/exclusions: %+v", resCombined)
	}
	cComb10k := findCandidate(t, resCombined, "10000.00")
	if *cComb10k.NIITMAGI != usd(t, "205000.00") || *cComb10k.DeltaNIITTax != usd(t, "190.00") ||
		*cComb10k.PreferentialTax != usd(t, "3000.00") || *cComb10k.DeltaPreferentialTax != usd(t, "0.00") ||
		*cComb10k.DeltaFederalIncomeTax != usd(t, "2590.00") {
		t.Fatalf("unexpected combined LTCG+NIIT candidate: %+v", cComb10k)
	}

	// 3c. Form 8606 pro-rata basis (20% exempt on $100k IRA) + NIIT:
	// $10,000 gross conversion adds only $8,000 to AGI/MAGI ($195,000 -> $203,000 -> $3,000 * 3.8% = $114.00 NIIT).
	planBasisNIIT := makeRothAge60Plan(t, planning.FilingStatusSingle, "195000.00", "35534.00", "159466.00", "10000.00", "100000.00", "20000.00")
	resBasisNIIT, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                planBasisNIIT,
		SourceID:            "traditional",
		DestinationID:       "roth",
		Month:               1,
		Amounts:             []planning.USD{usd(t, "10000.00")},
		NetInvestmentIncome: &nii20k,
	})
	if err != nil {
		t.Fatal(err)
	}
	cBasis10k := findCandidate(t, resBasisNIIT, "10000.00")
	if *cBasis10k.NIITMAGI != usd(t, "203000.00") || *cBasis10k.DeltaNIITTax != usd(t, "114.00") {
		t.Fatalf("unexpected Form 8606 + NIIT candidate: %+v", cBasis10k)
	}

	// 3d. MFJ 2026 thresholds ($98,900 0% LTCG top, $250,000 NIIT threshold).
	planMFJLTCG := makeRothAge60Plan(t, planning.FilingStatusMarriedJoint, "121100.00", "10172.00", "110928.00", "10000.00", "100000.00", "0.00")
	resMFJLTCG, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:               planMFJLTCG,
		SourceID:           "traditional",
		DestinationID:      "roth",
		Month:              1,
		Amounts:            []planning.USD{usd(t, "10000.00")},
		PreferentialIncome: &ltcg20k,
	})
	if err != nil {
		t.Fatal(err)
	}
	cMFJLTCG := findCandidate(t, resMFJLTCG, "10000.00")
	if *cMFJLTCG.DeltaPreferentialTax != usd(t, "1500.00") || *cMFJLTCG.DeltaFederalIncomeTax != usd(t, "2700.00") {
		t.Fatalf("unexpected MFJ LTCG candidate: %+v", cMFJLTCG)
	}

	planMFJNIIT := makeRothAge60Plan(t, planning.FilingStatusMarriedJoint, "245000.00", "37000.00", "208000.00", "10000.00", "100000.00", "0.00")
	resMFJNIIT, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                planMFJNIIT,
		SourceID:            "traditional",
		DestinationID:       "roth",
		Month:               1,
		Amounts:             []planning.USD{usd(t, "10000.00")},
		NetInvestmentIncome: &nii20k,
	})
	if err != nil {
		t.Fatal(err)
	}
	cMFJNIIT := findCandidate(t, resMFJNIIT, "10000.00")
	if *cMFJNIIT.NIITMAGI != usd(t, "255000.00") || *cMFJNIIT.DeltaNIITTax != usd(t, "190.00") {
		t.Fatalf("unexpected MFJ NIIT candidate: %+v", cMFJNIIT)
	}

	// 4. Explicit $0.00 opt-in keeps zero observable and removes exclusions; negative inputs fail with invalid_input.
	zeroUSD := usd(t, "0.00")
	resZeroOptIn, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                basePlan,
		SourceID:            "traditional",
		DestinationID:       "roth",
		Month:               1,
		PreferentialIncome:  &zeroUSD,
		NetInvestmentIncome: &zeroUSD,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resZeroOptIn.Exclusions, []string{"state_tax", "itemized_deductions", "irmaa_appeal"}) {
		t.Fatalf("zero opt-in exclusions = %v", resZeroOptIn.Exclusions)
	}
	cZero0 := findCandidate(t, resZeroOptIn, "0.00")
	if cZero0.PreferentialTax == nil || *cZero0.PreferentialTax != zeroUSD ||
		cZero0.NIITTax == nil || *cZero0.NIITTax != zeroUSD {
		t.Fatalf("expected observable $0.00 preferential/NIIT fields on zero opt-in: %+v", cZero0)
	}

	negUSD := planning.USDFromCents(-1)
	if _, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: basePlan, SourceID: "traditional", DestinationID: "roth", Month: 1, PreferentialIncome: &negUSD,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput at /preferentialIncome, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/preferentialIncome" {
		t.Fatalf("expected pointer /preferentialIncome, got %q (ok=%v)", ptr, ok)
	}
	if _, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan: basePlan, SourceID: "traditional", DestinationID: "roth", Month: 1, NetInvestmentIncome: &negUSD,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput at /netInvestmentIncome, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/netInvestmentIncome" {
		t.Fatalf("expected pointer /netInvestmentIncome, got %q (ok=%v)", ptr, ok)
	}
}

func TestCompareRothConversionsBenefitsAndQCD(t *testing.T) {
	ctx := t.Context()
	strPtr := func(s string) *string { return &s }
	usdPtr := func(s string) *planning.USD { v := usd(t, s); return &v }
	intPtr := func(n int) *planning.Integer { v := planning.Integer(n); return &v }
	floatPtr := func(f float64) *float64 { return &f }
	boolPtr := func(b bool) *bool { return &b }
	empCurrent := planning.HouseholdBenefitsAccountsEmploymentKindCurrent
	empFormer := planning.HouseholdBenefitsAccountsEmploymentKindFormer
	hsaSelf := planning.HouseholdBenefitsAccountsHSACoverageKindSelf

	// 1. Fixed 2026 householdBenefits (401(k) + HSA contribution schedules, no stateTax):
	// exact cent parity against ops forecast replay, plus later-month benefit cash tightening.
	planContrib := loadExamplePlan(t, "baseline-income-tax.json")
	planContrib.Age = floatPtr(60)
	planContrib.RetirementAge = floatPtr(60)
	planContrib.DesiredAnnualSpend = usdPtr("46180.00")
	planContrib.Cash.InitialValue = usd(t, "5000.00")
	planContrib.HouseholdRMD.Conversions = nil
	planContrib.HouseholdRMD.OtherOrdinaryIncome = usd(t, "50000.00")
	planContrib.HouseholdRMD.Accounts[0].BirthYear = 1966
	planContrib.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
		TaxpayerBirthDates: []string{"1966-01-02"},
	}
	planContrib.HouseholdRMD.IncomeTaxFunding = &planning.IncomeTaxFunding{
		IncomeBasis:              planning.IncomeBasisGross,
		AnnualFederalWithholding: usd(t, "3820.00"),
	}
	planContrib.HouseholdBenefits = &planning.HouseholdBenefits{
		FirstCalendarYear: 2026,
		Accounts: []planning.BenefitAccount{
			{
				ID:             "work-401k",
				OwnerID:        "Juniper",
				Kind:           planning.HouseholdBenefitsAccountsKindKind401K,
				Employer:       strPtr("Acme"),
				BirthDate:      "1966-01-02",
				OpeningBalance: usd(t, "40000.00"),
				AnnualReturn:   0,
				Employment:     &empCurrent,
				Compensation:   usdPtr("50000.00"),
				Events: []planning.BenefitAccountEvent{
					{Year: 2026, Month: 1, Employee: usdPtr("500.00"), Employer: usdPtr("250.00")},
					{Year: 2026, Month: 6, Employee: usdPtr("1500.00"), Employer: usdPtr("750.00")},
				},
			},
			{
				ID:             "work-hsa",
				OwnerID:        "Juniper",
				Kind:           planning.HouseholdBenefitsAccountsKindKindHSA,
				BirthDate:      "1966-01-02",
				OpeningBalance: usd(t, "5000.00"),
				AnnualReturn:   0,
				HSACoverage:    &hsaSelf,
				EligibleMonths: intPtr(12),
				Events: []planning.BenefitAccountEvent{
					{Year: 2026, Month: 1, Employee: usdPtr("400.00"), Employer: usdPtr("100.00")},
					{Year: 2026, Month: 3, QualifiedWithdrawal: usdPtr("100.00")},
				},
			},
		},
	}

	resContrib, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Plan:          planContrib,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "16500.01")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resContrib.Status != "complete" || len(resContrib.Issues) != 0 {
		t.Fatalf("expected complete result for federal householdBenefits, got %+v", resContrib)
	}
	ordContrib := findThreshold(t, resContrib, "ordinary_bracket")
	if ordContrib.Status != "at_threshold" || *ordContrib.BaselineIncome != usd(t, "33900.00") || *ordContrib.IncomeCeiling != usd(t, "50400.00") || *ordContrib.MaxConversion != usd(t, "16500.00") {
		t.Fatalf("unexpected householdBenefits ordinary_bracket threshold: %+v", ordContrib)
	}
	c16500 := findCandidate(t, resContrib, "16500.00")
	if *c16500.OrdinaryTaxableIncome != usd(t, "50400.00") || *c16500.FederalIncomeTax != usd(t, "5800.00") || *c16500.DeltaFederalIncomeTax != usd(t, "1980.00") || *c16500.CashAtMonth12 != usd(t, "720.00") {
		t.Fatalf("unexpected $16,500.00 householdBenefits candidate: %+v", c16500)
	}
	for _, cand := range resContrib.Candidates {
		if cand.Status != "evaluated" {
			continue
		}
		fedTax, rows := replayAnnualFederalTax(t, planContrib, "traditional", "roth", 1, cand.Amount, 12)
		if *cand.FederalIncomeTax != fedTax || *cand.CashAtMonth12 != rows[12].Cash {
			t.Fatalf("replay mismatch at %s: cand=(tax=%s cash12=%s) forecast=(tax=%s cash12=%s)",
				cand.Amount, cand.FederalIncomeTax, cand.CashAtMonth12, fedTax, rows[12].Cash)
		}
	}

	// Tight opening cash ($3,500): Month 6 employee 401(k) transfer (-$1,500) caps Month 1
	// conversion tax at $1,200.00 -> exact $10,000.04 cash_limited ceiling; $10,000.05 fails.
	planContribTight := planContrib
	planContribTight.Cash.InitialValue = usd(t, "3500.00")
	resContribTight, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Plan:          planContribTight,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "10000.05")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ordTight := findThreshold(t, resContribTight, "ordinary_bracket")
	if ordTight.Status != "cash_limited" || *ordTight.MaxConversion != usd(t, "10000.04") {
		t.Fatalf("expected cash_limited at $10,000.04 preserving Month 6 401(k) transfer, got %+v", ordTight)
	}
	cMaxTight := findCandidate(t, resContribTight, "10000.04")
	if cMaxTight.Status != "evaluated" || *cMaxTight.DeltaFederalIncomeTax != usd(t, "1200.00") || *cMaxTight.CashAtMonth12 != usd(t, "0.00") {
		t.Fatalf("unexpected $10,000.04 tight candidate: %+v", cMaxTight)
	}
	cOverTight := findCandidate(t, resContribTight, "10000.05")
	if cOverTight.Status != "cash_limited" {
		t.Fatalf("expected $10,000.05 to be cash_limited, got %+v", cOverTight)
	}
	fedTight, rowsTight := replayAnnualFederalTax(t, planContribTight, "traditional", "roth", 1, usd(t, "10000.04"), 12)
	if *cMaxTight.FederalIncomeTax != fedTight || *cMaxTight.CashAtMonth12 != rowsTight[12].Cash {
		t.Fatalf("tight replay mismatch: cand=(%s, %s) forecast=(%s, %s)", cMaxTight.FederalIncomeTax, cMaxTight.CashAtMonth12, fedTight, rowsTight[12].Cash)
	}

	// 2. Taxable former 401(k) RMD in Month 12 stacks with Month 1 Roth conversion across
	// both the 12% bracket ceiling and the 22% + 6% OBBBA senior phaseout hump.
	plan401kRMD := loadExamplePlan(t, "baseline-income-tax.json")
	plan401kRMD.Age = floatPtr(75)
	plan401kRMD.RetirementAge = floatPtr(65)
	plan401kRMD.DesiredAnnualSpend = usdPtr("50000.00")
	plan401kRMD.Cash.InitialValue = usd(t, "25000.00")
	plan401kRMD.HouseholdRMD.Conversions = nil
	plan401kRMD.HouseholdRMD.OtherOrdinaryIncome = usd(t, "50000.00")
	plan401kRMD.HouseholdRMD.Accounts[0].BirthYear = 1951
	plan401kRMD.HouseholdRMD.Accounts[0].PriorDecemberBalance = usd(t, "123000.00") // /24.6 = $5,000.00 RMD
	plan401kRMD.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
		TaxpayerBirthDates: []string{"1951-01-02"},
	}
	plan401kRMD.HouseholdRMD.IncomeTaxFunding = &planning.IncomeTaxFunding{
		IncomeBasis:              planning.IncomeBasisGross,
		AnnualFederalWithholding: usd(t, "0.00"),
	}
	plan401kRMD.HouseholdBenefits = &planning.HouseholdBenefits{
		FirstCalendarYear: 2026,
		Accounts: []planning.BenefitAccount{
			{
				ID:             "former-401k",
				OwnerID:        "Juniper",
				Kind:           planning.HouseholdBenefitsAccountsKindKind401K,
				Employer:       strPtr("OldCo"),
				BirthDate:      "1951-01-02",
				OpeningBalance: usd(t, "246000.00"), // /24.6 = $10,000.00 Month-12 401(k) RMD
				AnnualReturn:   0,
				Employment:     &empFormer,
			},
		},
	}

	res401kRMD, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Plan:          plan401kRMD,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "20000.00")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res401kRMD.Status != "complete" {
		t.Fatalf("expected complete 401(k) RMD result, got %+v", res401kRMD)
	}
	ord401k := findThreshold(t, res401kRMD, "ordinary_bracket")
	if ord401k.Status != "at_threshold" || *ord401k.BaselineIncome != usd(t, "40850.00") || *ord401k.IncomeCeiling != usd(t, "50400.00") || *ord401k.MaxConversion != usd(t, "9550.00") {
		t.Fatalf("unexpected 401(k) RMD bracket threshold: %+v", ord401k)
	}
	c20k := findCandidate(t, res401kRMD, "20000.00")
	// $20k conversion pushes Month-12 $10k 401(k) RMD into 22% + 6% senior phaseout (+$1,132.00 extra tax on 401k RMD + $2,445.00 conversion tax = $3,577.00).
	if *c20k.OrdinaryTaxableIncome != usd(t, "61450.00") || *c20k.FederalIncomeTax != usd(t, "8231.00") || *c20k.DeltaFederalIncomeTax != usd(t, "3577.00") || *c20k.CashAtMonth12 != usd(t, "31769.00") {
		t.Fatalf("unexpected $20,000.00 stacked 401(k) RMD candidate: %+v", c20k)
	}
	for _, cand := range res401kRMD.Candidates {
		fedTax, rows := replayAnnualFederalTax(t, plan401kRMD, "traditional", "roth", 1, cand.Amount, 12)
		if *cand.FederalIncomeTax != fedTax || *cand.CashAtMonth12 != rows[12].Cash {
			t.Fatalf("401(k) RMD replay mismatch at %s: cand=(%s, %s) forecast=(%s, %s)",
				cand.Amount, cand.FederalIncomeTax, cand.CashAtMonth12, fedTax, rows[12].Cash)
		}
	}

	// 3. householdBenefits.stateTax != nil MUST continue to fail closed as status: "unsupported" (state_tax).
	planStateTax := plan401kRMD
	hbState := *plan401kRMD.HouseholdBenefits
	hbState.StateTax = &planning.WorkplaceStateTaxElection{
		OpeningState:         planning.WorkplaceResidenceStateMA,
		PrivatePretax401KIds: []string{"former-401k"},
		Assumptions:          planning.HouseholdBenefitsStateTaxAssumptionsKindZeroBasisExemptionsUsedBelowSurtax,
	}
	planStateTax.HouseholdBenefits = &hbState
	resStateTax, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Plan:          planStateTax,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resStateTax.Status != "unsupported" || len(resStateTax.Issues) != 1 || resStateTax.Issues[0].Code != "state_tax" || resStateTax.Issues[0].Pointer != "/plan/householdBenefits/stateTax" || len(resStateTax.Thresholds) != 0 || len(resStateTax.Candidates) != 0 {
		t.Fatalf("expected fail-closed unsupported state_tax for householdBenefits.stateTax, got %+v", resStateTax)
	}

	// 4. Fixed decision-year QCD reduces baseline taxable RMD and Medicare IRMAA MAGI
	// identically to ops forecast replay (partial Jan 1 QCD vs no QCD vs Jan 2 post-RMD QCD).
	planQCD := loadExamplePlan(t, "medicare-premium-lookback.json")
	planQCD.Age = floatPtr(75)
	planQCD.RetirementAge = floatPtr(65)
	planQCD.DesiredAnnualSpend = usdPtr("95000.00")
	planQCD.Cash.InitialValue = usd(t, "50000.00")
	planQCD.HouseholdRMD.Conversions = nil
	planQCD.HouseholdRMD.OtherOrdinaryIncome = usd(t, "95000.00")
	planQCD.HouseholdRMD.Accounts[0].BirthYear = 1951
	planQCD.HouseholdRMD.Accounts[0].PriorDecemberBalance = usd(t, "246000.00") // /24.6 = $10,000.00 RMD
	planQCD.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
		TaxpayerBirthDates: []string{"1951-01-02"},
	}
	planQCD.HouseholdRMD.IncomeTaxFunding = &planning.IncomeTaxFunding{
		IncomeBasis:              planning.IncomeBasisGross,
		AnnualFederalWithholding: usd(t, "0.00"),
	}
	planQCD.HouseholdRMD.MedicareSurcharges.HistoricalIncome = []planning.MedicareHistoricalIncome{
		{IncomeYear: 2024, FilingStatus: planning.FilingStatusSingle, MAGI: usd(t, "95000.00")},
		{IncomeYear: 2025, FilingStatus: planning.FilingStatusSingle, MAGI: usd(t, "95000.00")},
	}

	// Baseline without QCD: $10k taxable RMD -> $105k MAGI -> $7k IRMAA headroom.
	resNoQCD, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Plan: planQCD, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	irmaaNoQCD := findThreshold(t, resNoQCD, "medicare_irmaa")
	if *irmaaNoQCD.BaselineIncome != usd(t, "105000.00") || *irmaaNoQCD.MaxConversion != usd(t, "7000.00") {
		t.Fatalf("unexpected no-QCD IRMAA threshold: %+v", irmaaNoQCD)
	}

	// With $6,000 Jan 1 QCD: taxable RMD drops to $4,000, MAGI drops $105k -> $99k,
	// IRMAA headroom rises $7k -> $13k, 22% senior-phaseout headroom = $27,745.28.
	planQCDJan1 := planQCD
	rmdJan1 := *planQCD.HouseholdRMD
	rmdJan1.QualifiedCharitableDistributions = []planning.QualifiedCharitableDistribution{
		{
			ID:             "qcd-jan1",
			SourceID:       "traditional",
			OwnerID:        "Juniper",
			OwnerBirthDate: "1951-01-02",
			Date:           "2026-01-01",
			Recipient:      "Example Community Food Bank",
			Amount:         usd(t, "6000.00"),
			Qualification:  planning.HouseholdRMDQualifiedCharitableDistributionsQualificationKindDirectEligibleCharityNoOffset,
		},
	}
	planQCDJan1.HouseholdRMD = &rmdJan1
	resQCDJan1, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Plan:          planQCDJan1,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "13000.01")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resQCDJan1.Status != "complete" || resQCDJan1.Months != 36 {
		t.Fatalf("expected complete 36-month QCD result, got %+v", resQCDJan1)
	}
	irmaaQCD := findThreshold(t, resQCDJan1, "medicare_irmaa")
	if irmaaQCD.Status != "at_threshold" || *irmaaQCD.BaselineIncome != usd(t, "99000.00") || *irmaaQCD.IncomeCeiling != usd(t, "112000.00") || *irmaaQCD.MaxConversion != usd(t, "13000.00") {
		t.Fatalf("unexpected Jan 1 QCD IRMAA threshold: %+v", irmaaQCD)
	}
	ordQCD := findThreshold(t, resQCDJan1, "ordinary_bracket")
	if ordQCD.Status != "at_threshold" || *ordQCD.BaselineIncome != usd(t, "76290.00") || *ordQCD.IncomeCeiling != usd(t, "105700.00") || *ordQCD.MaxConversion != usd(t, "27745.28") {
		t.Fatalf("unexpected Jan 1 QCD ordinary_bracket threshold: %+v", ordQCD)
	}
	cSafeQCD := findCandidate(t, resQCDJan1, "13000.00")
	cOverQCD := findCandidate(t, resQCDJan1, "13000.01")
	if *cSafeQCD.IRMAAMAGI != usd(t, "112000.00") || *cSafeQCD.IRMAASurcharge != usd(t, "0.00") ||
		*cOverQCD.IRMAAMAGI != usd(t, "112000.01") || *cOverQCD.IRMAASurcharge != usd(t, "1189.20") {
		t.Fatalf("unexpected QCD IRMAA cliff candidates: safe=%+v over=%+v", cSafeQCD, cOverQCD)
	}
	for _, cand := range resQCDJan1.Candidates {
		fedTax, rows := replayAnnualFederalTax(t, planQCDJan1, "traditional", "roth", 1, cand.Amount, 36)
		if *cand.FederalIncomeTax != fedTax || *cand.CashAtMonth12 != rows[12].Cash || *cand.CashAtHorizon != rows[36].Cash {
			t.Fatalf("Jan 1 QCD replay mismatch at %s: cand=(tax=%s cash12=%s cash36=%s) forecast=(tax=%s cash12=%s cash36=%s)",
				cand.Amount, cand.FederalIncomeTax, cand.CashAtMonth12, cand.CashAtHorizon, fedTax, rows[12].Cash, rows[36].Cash)
		}
		if rows[12].RMD == nil || rows[12].RMD.QualifiedCharitableYearMAGI == nil || *rows[12].RMD.QualifiedCharitableYearMAGI != *cand.IRMAAMAGI {
			t.Fatalf("Jan 1 QCD QualifiedCharitableYearMAGI mismatch at %s: forecast=%+v cand=%s", cand.Amount, rows[12].RMD, cand.IRMAAMAGI)
		}
	}

	// Jan 2 QCD (after Jan 1 scheduled RMD) does NOT reduce taxable RMD ($105k MAGI preserved).
	planQCDJan2 := planQCD
	rmdJan2 := *planQCD.HouseholdRMD
	rmdJan2.QualifiedCharitableDistributions = []planning.QualifiedCharitableDistribution{
		{
			ID:             "qcd-jan2",
			SourceID:       "traditional",
			OwnerID:        "Juniper",
			OwnerBirthDate: "1951-01-02",
			Date:           "2026-01-02",
			Recipient:      "Example Community Food Bank",
			Amount:         usd(t, "6000.00"),
			Qualification:  planning.HouseholdRMDQualifiedCharitableDistributionsQualificationKindDirectEligibleCharityNoOffset,
		},
	}
	planQCDJan2.HouseholdRMD = &rmdJan2
	resQCDJan2, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Plan: planQCDJan2, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	irmaaJan2 := findThreshold(t, resQCDJan2, "medicare_irmaa")
	if *irmaaJan2.BaselineIncome != usd(t, "105000.00") || *irmaaJan2.MaxConversion != usd(t, "7000.00") {
		t.Fatalf("expected Jan 2 post-RMD QCD to keep $105,000 MAGI and $7,000 IRMAA headroom, got %+v", irmaaJan2)
	}

	// 5. RMD-first conversion limits with deferFirstRmd=true:
	// Partial Jan 15 QCD ($6k of $10k RMD) stays rmd_blocked; full Jan 15 QCD ($10k) unlocks Month 1;
	// full June 15 QCD ($10k) blocks Month 1 and unlocks Month 6.
	planDefer := loadExamplePlan(t, "baseline-income-tax.json")
	planDefer.Age = floatPtr(73)
	planDefer.RetirementAge = floatPtr(65)
	planDefer.DesiredAnnualSpend = usdPtr("55000.00")
	planDefer.Cash.InitialValue = usd(t, "25000.00")
	planDefer.HouseholdRMD.Conversions = nil
	planDefer.HouseholdRMD.OtherOrdinaryIncome = usd(t, "55000.00")
	planDefer.HouseholdRMD.Accounts[0].BirthYear = 1953
	planDefer.HouseholdRMD.Accounts[0].PriorDecemberBalance = usd(t, "265000.00") // /26.5 = $10,000.00 RMD
	planDefer.HouseholdRMD.Accounts[0].DeferFirstRMD = boolPtr(true)
	planDefer.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
		TaxpayerBirthDates: []string{"1953-01-02"},
	}

	withDeferQCD := func(date, amount string) planning.Plan {
		cp := planDefer
		rmdCopy := *planDefer.HouseholdRMD
		rmdCopy.QualifiedCharitableDistributions = []planning.QualifiedCharitableDistribution{
			{
				ID:             "qcd-defer",
				SourceID:       "traditional",
				OwnerID:        "Juniper",
				OwnerBirthDate: "1953-01-02",
				Date:           date,
				Recipient:      "Example Library",
				Amount:         usd(t, amount),
				Qualification:  planning.HouseholdRMDQualifiedCharitableDistributionsQualificationKindDirectEligibleCharityNoOffset,
			},
		}
		cp.HouseholdRMD = &rmdCopy
		return cp
	}

	// 5a. Partial $6k QCD on 2026-01-15 leaves $4k unpaid RMD -> Month 1 stays rmd_blocked.
	resPartialDefer, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Plan:          withDeferQCD("2026-01-15", "6000.00"),
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		Amounts:       []planning.USD{usd(t, "1000.00")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ordPartial := findThreshold(t, resPartialDefer, "ordinary_bracket")
	cPartial1k := findCandidate(t, resPartialDefer, "1000.00")
	if ordPartial.Status != "rmd_blocked" || *ordPartial.MaxConversion != usd(t, "0.00") || cPartial1k.Status != "rmd_blocked" {
		t.Fatalf("expected partial QCD to remain rmd_blocked, got threshold=%+v cand=%+v", ordPartial, cPartial1k)
	}

	// 5b. Full $10k QCD on 2026-01-15 satisfies RMD first -> Month 1 unlocks ($19,550.00 12% headroom).
	planFullJan := withDeferQCD("2026-01-15", "10000.00")
	resFullJan, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Plan:          planFullJan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
	})
	if err != nil {
		t.Fatal(err)
	}
	ordFullJan := findThreshold(t, resFullJan, "ordinary_bracket")
	if ordFullJan.Status != "at_threshold" || *ordFullJan.BaselineIncome != usd(t, "30850.00") || *ordFullJan.MaxConversion != usd(t, "19550.00") {
		t.Fatalf("expected full Jan 15 QCD to unlock $19,550.00 headroom, got %+v", ordFullJan)
	}
	cFullJan := findCandidate(t, resFullJan, "19550.00")
	fedFullJan, rowsFullJan := replayAnnualFederalTax(t, planFullJan, "traditional", "roth", 1, usd(t, "19550.00"), 12)
	if *cFullJan.FederalIncomeTax != fedFullJan || *cFullJan.CashAtMonth12 != rowsFullJan[12].Cash {
		t.Fatalf("full Jan 15 QCD replay mismatch: cand=(%s, %s) forecast=(%s, %s)", cFullJan.FederalIncomeTax, cFullJan.CashAtMonth12, fedFullJan, rowsFullJan[12].Cash)
	}

	// 5c. Full $10k QCD on 2026-06-15 blocks Month 1 (RMD not yet paid) and unlocks Month 6.
	planFullJune := withDeferQCD("2026-06-15", "10000.00")
	resJuneM1, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Plan: planFullJune, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if th := findThreshold(t, resJuneM1, "ordinary_bracket"); th.Status != "rmd_blocked" {
		t.Fatalf("expected Month 1 before June QCD to be rmd_blocked, got %+v", th)
	}
	resJuneM6, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Plan: planFullJune, SourceID: "traditional", DestinationID: "roth", Month: 6,
	})
	if err != nil {
		t.Fatal(err)
	}
	if th := findThreshold(t, resJuneM6, "ordinary_bracket"); th.Status != "at_threshold" || *th.MaxConversion != usd(t, "19550.00") {
		t.Fatalf("expected Month 6 after June 15 QCD to unlock $19,550.00 headroom, got %+v", th)
	}

	// 6. Saved household scenario combining federal householdBenefits + fixed decision-year QCD
	// matches inline CompareRothConversions identically.
	planCombined := planQCDJan1
	planCombined.HouseholdBenefits = plan401kRMD.HouseholdBenefits
	inlineComb, err := planning.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
		Plan: planCombined, SourceID: "traditional", DestinationID: "roth", Month: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run("saved_benefits_qcd_"+backend, func(t *testing.T) {
			h := openRothTestHousehold(t, backend, "benefits-qcd.sqlite")
			if _, err := h.CreateScenario(ctx, "retired-benefits-qcd", planCombined); err != nil {
				t.Fatal(err)
			}
			savedComb, err := h.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
				Scenario: "retired-benefits-qcd", SourceID: "traditional", DestinationID: "roth", Month: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(savedComb, inlineComb) {
				t.Fatalf("saved vs inline benefits+QCD mismatch:\nsaved:  %+v\ninline: %+v", savedComb, inlineComb)
			}
			// Combined: $95k ordinary + $4k remaining IRA RMD (after $6k QCD) + $10k 401(k) RMD = $109k IRMAA MAGI -> $3,000.00 IRMAA headroom!
			irmaaComb := findThreshold(t, savedComb, "medicare_irmaa")
			if irmaaComb.Status != "at_threshold" || *irmaaComb.BaselineIncome != usd(t, "109000.00") || *irmaaComb.MaxConversion != usd(t, "3000.00") {
				t.Fatalf("unexpected combined benefits+QCD IRMAA threshold: %+v", irmaaComb)
			}
		})
	}
}
