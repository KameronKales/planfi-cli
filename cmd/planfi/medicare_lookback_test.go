package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func medicarePlan(t *testing.T) planning.Plan {
	t.Helper()
	b, err := os.ReadFile("../../examples/medicare-premium-lookback.json")
	if err != nil {
		t.Fatal(err)
	}
	var req struct{ Plan planning.Plan }
	if err := json.Unmarshal(b, &req); err != nil {
		t.Fatal(err)
	}
	return req.Plan
}

func TestMedicareLookbackThroughPublicContracts(t *testing.T) {
	ctx := t.Context()
	p := medicarePlan(t)
	r, err := planning.Forecast(ctx, p, 36)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"plan": p, "months": 36})
	if err != nil {
		t.Fatal(err)
	}
	c := isolatedCLI(t)
	var cli []planning.MonthBalance
	if err := json.Unmarshal(operationResult(t, c, string(raw), "ops", "forecast"), &cli); err != nil {
		t.Fatal(err)
	}
	if len(cli) != 37 || len(r) != len(cli) {
		t.Fatalf("Go %d rows, CLI %d", len(r), len(cli))
	}
	for i := range r {
		if !cli[i].Equal(r[i]) {
			t.Errorf("month %d CLI disagrees with Go", i)
		}
	}
	for i := 1; i <= 36; i++ {
		f := r[i].MedicarePremiums
		if f == nil || len(f.Beneficiaries) != 1 {
			t.Fatalf("month %d: %+v", i, f)
		}
		b := f.Beneficiaries[0]
		source := 2024 + (i-1)/12
		expected := int64(9570)
		if source == 2026 {
			expected = 9910
		}
		if source == 2025 {
			expected = 0
		}
		if b.PersonID != "Juniper" || b.IncomeYear != source || b.PremiumYear != source+2 || b.FilingStatus != "single" || b.PartBMonths != 1 || b.PartDMonths != 1 || f.Due.Cents() != expected || f.Paid.Cents() != expected || f.Unpaid.Cents() != 0 {
			t.Errorf("month %d: %+v %+v", i, b, f)
		}
		if source == 2026 && (b.MAGI.Cents() != 11200100 || b.TableEdition != "frozen_CMS_2027") {
			t.Fatal(b)
		}
	}
	if r[1].RMD.FederalTax.Cents() != 22 || r[36].Cash.Cents() != 766218 || r[12].Cash.Cents() != 885138 {
		t.Fatal(r[1].RMD.FederalTax, r[36].Cash, r[12].Cash)
	}
	wire, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var annual struct {
		Data struct {
			Summary []struct {
				MedicarePremiums struct {
					Due, Paid     float64
					Beneficiaries []struct {
						PartB, PartD             float64
						PartBMonths, PartDMonths int
					}
				}
			}
		}
	}
	if err := json.Unmarshal(operationResult(t, c, string(wire), "invest", "forecast", "-"), &annual); err != nil {
		t.Fatal(err)
	}
	y := annual.Data.Summary[1].MedicarePremiums
	if y.Due != 1148.4 || y.Paid != 1148.4 || len(y.Beneficiaries) != 1 || y.Beneficiaries[0].PartB != 974.4 || y.Beneficiaries[0].PartD != 174 || y.Beneficiaries[0].PartBMonths != 12 {
		t.Fatal(y)
	}
	h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "household.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err = h.CreateScenario(ctx, "medicare", p); err != nil {
		t.Fatal(err)
	}
	receipt, err := h.ForecastWithReceipt(ctx, "medicare", 36)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := planning.ReplayForecast(ctx, receipt)
	if err != nil {
		t.Fatal(err)
	}
	for i := range r {
		if !r[i].Equal(replayed[i]) {
			t.Fatal("replay month", i)
		}
	}
	p.HouseholdRMD.Conversions = nil
	without, err := planning.Forecast(ctx, p, 36)
	if err != nil {
		t.Fatal(err)
	}
	if without[24].Cash.Cents()-r[24].Cash.Cents() != 22 || without[36].Cash.Cents()-r[36].Cash.Cents() != 118942 || without[36].MedicarePremiums.Due.Cents() != 0 {
		t.Fatal(r[36], without[36])
	}
}

func TestMedicareCoverageAndUnpaidPremiums(t *testing.T) {
	p := medicarePlan(t)
	p.HouseholdRMD.Conversions = nil
	p.Cash.InitialValue = planning.USDFromCents(10000)
	cfg := p.HouseholdRMD.MedicareSurcharges
	cfg.People[0].PartD = nil
	cfg.People[0].PartB.EndMonth = "2026-02"
	cfg.People[1].PartD = &planning.MedicareCoverageMonths{StartMonth: "2026-02", EndMonth: "2026-02"}
	cfg.HistoricalIncome[0].FilingStatus = "married_joint"
	cfg.HistoricalIncome[0].MAGI = planning.USDFromCents(21800100)
	r, err := planning.Forecast(t.Context(), p, 3)
	if err != nil {
		t.Fatal(err)
	}
	f := r[2].MedicarePremiums
	if r[1].Cash.Cents() != 1880 || len(f.Beneficiaries) != 2 || f.Beneficiaries[0].PartB.Cents() != 8120 || f.Beneficiaries[0].PartDMonths != 0 || f.Beneficiaries[1].PartD.Cents() != 1450 || f.Due.Cents() != 9570 || f.Paid.Cents() != 1880 || f.Unpaid.Cents() != 7690 || r[3].DebtBalance.Cents() != 7690 || r[3].MedicarePremiums.Unpaid.Cents() != 7690 {
		t.Fatal(r, f)
	}
}

func TestMedicareInvalidLookback(t *testing.T) {
	for _, tc := range []struct {
		field  string
		change func(*planning.MedicareSurchargePolicy)
	}{
		{"futureTable", func(c *planning.MedicareSurchargePolicy) { c.FutureTable = nil }},
		{"historicalIncome", func(c *planning.MedicareSurchargePolicy) { c.HistoricalIncome = nil }},
		{"personId", func(c *planning.MedicareSurchargePolicy) { c.People[1].PersonID = c.People[0].PersonID }},
		{"endMonth", func(c *planning.MedicareSurchargePolicy) { c.People[0].PartD.EndMonth = "2025-12" }},
	} {
		p := medicarePlan(t)
		tc.change(p.HouseholdRMD.MedicareSurcharges)
		_, err := planning.Forecast(t.Context(), p, 1)
		if err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Fatalf("%s: %v", tc.field, err)
		}
	}
}

func TestMedicareMAGIIncludesTaxableSocialSecurityAndInterest(t *testing.T) {
	p := medicarePlan(t)
	// $90,600 ordinary income + $1,000 interest + 85% of $24,000 benefits
	// puts the single return at $112,000. Only the converted $1 crosses the cliff.
	raw, err := os.ReadFile("../../examples/social-security-tax.json")
	if err != nil {
		t.Fatal(err)
	}
	var social struct{ Plan planning.Plan }
	if err = json.Unmarshal(raw, &social); err != nil {
		t.Fatal(err)
	}
	p.SocialSecurity = social.Plan.SocialSecurity
	p.HouseholdRMD.IncomeTaxFunding = social.Plan.HouseholdRMD.IncomeTaxFunding
	p.HouseholdRMD.OtherOrdinaryIncome = planning.USDFromCents(9060000)
	p.HouseholdRMD.IncomeTaxFunding.SocialSecurityTax.AnnualTaxExemptInterest = planning.USDFromCents(100000)
	for _, x := range []struct {
		convert       bool
		magi, premium int64
	}{{true, 11200100, 9910}, {false, 11200000, 0}} {
		if !x.convert {
			p.HouseholdRMD.Conversions = nil
		}
		r, err := planning.Forecast(t.Context(), p, 25)
		if err != nil {
			t.Fatal(err)
		}
		got := r[25].MedicarePremiums
		if got.Beneficiaries[0].MAGI.Cents() != x.magi || got.Due.Cents() != x.premium {
			t.Fatalf("conversion=%v: %+v", x.convert, got)
		}
	}
}

func TestMedicareLookbackUsesTaxableOrderedDraws(t *testing.T) {
	p := medicarePlan(t)
	p.HouseholdRMD.Conversions = nil
	p.HouseholdRMD.RothAccounts[0].OpeningBalance = planning.USDFromCents(1000000)
	p.DesiredAnnualSpend = new(planning.USDFromCents(1200))
	p.Cash.InitialValue = planning.USDFromCents(0)
	p.HouseholdRMD.MedicareSurcharges.HistoricalIncome[0].MAGI = planning.USDFromCents(10900000)
	traditional := planning.RetirementWithdrawalSource{AccountID: "traditional", OwnerID: "Juniper", OwnerBirthDate: "1961-01-01"}
	roth := planning.RetirementWithdrawalSource{AccountID: "roth", OwnerID: "Juniper", OwnerBirthDate: "1961-01-01", FirstRothContributionYear: new(planning.Integer(2015))}
	for _, tc := range []struct {
		sources []planning.RetirementWithdrawalSource
		due     int64
	}{{[]planning.RetirementWithdrawalSource{roth, traditional}, 0}, {[]planning.RetirementWithdrawalSource{traditional, roth}, 9910}} {
		p.HouseholdRMD.WithdrawalOrder = tc.sources
		rows, err := planning.Forecast(t.Context(), p, 25)
		if err != nil {
			t.Fatal(err)
		}
		f := rows[25].MedicarePremiums
		if f.Due.Cents() != tc.due || f.Beneficiaries[0].IncomeYear != 2026 {
			t.Fatalf("first source %s: %+v", tc.sources[0].AccountID, f)
		}
	}
}
