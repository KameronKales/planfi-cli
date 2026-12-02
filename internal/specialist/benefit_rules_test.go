package specialist

import (
	"fmt"
	"strings"
	"testing"
)

type benefitExample = map[string]any

func benefitExampleRows(months int, accounts ...benefitExample) []benefitMonth {
	items := make([]any, len(accounts))
	for i, a := range accounts {
		items[i] = a
	}
	plan := fromPlain(benefitExample{"householdBenefits": benefitExample{"firstCalendarYear": 2026, "ordinaryMarginalRate": 0.22, "accounts": items}})
	return newEvaluation(environment{}).householdBenefits(plan, months)
}

func benefitElection(month int, values benefitExample) benefitExample {
	values["year"] = 2026
	values["month"] = month
	return values
}

func exampleBenefit(id, kind, birth string, balance float64, events ...benefitExample) benefitExample {
	items := make([]any, len(events))
	for i, e := range events {
		items[i] = e
	}
	return benefitExample{"id": id, "ownerId": "Finch", "kind": kind, "birthDate": birth, "openingBalance": balance, "annualReturn": 0.0, "events": items}
}

func requireBenefitError(t *testing.T, want string, run func()) {
	t.Helper()
	defer func() {
		v := recover()
		if v == nil || !strings.Contains(fmt.Sprint(v), want) {
			t.Fatalf("expected %q; got %v", want, v)
		}
	}()
	run()
}

func TestHSAPooledLimitAndEligibility(t *testing.T) {
	a := exampleBenefit("a", "hsa", "1971-12-31", 1000, benefitElection(1, benefitExample{"employer": 1000.0}))
	bEvent := benefitElection(4, benefitExample{"employee": 1700.0})
	b := exampleBenefit("b", "hsa", "1971-12-31", 2000, bEvent)
	for _, account := range []benefitExample{a, b} {
		account["hsaCoverage"] = "self"
		account["eligibleMonths"] = 6
	}
	// Age 55 by the last day of the tax year, six eligible months:
	// ($4,400 + $1,000)*6/12 = $2,700 including both types of deposit.
	rows := benefitExampleRows(4, a, b)
	if rows[4].balance != 5700 || rows[4].cashChange != -1700 {
		t.Fatal(rows[4])
	}
	bEvent["employee"] = 1700.01
	requireBenefitError(t, "eligible-month contribution limit", func() { benefitExampleRows(4, a, b) })
	bEvent["employee"] = 1700.0
	a["birthDate"], b["birthDate"] = "1972-01-01", "1972-01-01"
	requireBenefitError(t, "eligible-month contribution limit", func() { benefitExampleRows(4, a, b) })
	bEvent["employee"] = 1200.0
	if got := benefitExampleRows(4, a, b)[4].balance; got != 5200 {
		t.Fatal(got)
	}
	b["eligibleMonths"] = 7
	requireBenefitError(t, "same coverage", func() { benefitExampleRows(4, a, b) })
	a["hsaCoverage"], b["hsaCoverage"] = "family", "family"
	a["eligibleMonths"], b["eligibleMonths"] = 12, 12
	b["ownerId"] = "River"
	requireBenefitError(t, "spouse allocation", func() { benefitExampleRows(4, a, b) })
	for _, account := range []benefitExample{a, b} {
		account["hsaCoverage"] = "self"
	}
	if got := benefitExampleRows(4, a, b)[4].balance; got != 5200 {
		t.Fatal(got)
	}
}

func TestWorkplaceContributionLimits(t *testing.T) {
	contribution := benefitElection(1, benefitExample{"employee": 24000.0, "employer": 47000.0})
	topUp := benefitElection(4, benefitExample{"employee": 500.0, "employer": 500.0})
	a := exampleBenefit("a", "401k", "1978-12-31", 0, contribution)
	b := exampleBenefit("b", "401k", "1978-12-31", 0, topUp)
	for _, account := range []benefitExample{a, b} {
		account["employer"] = "Alder"
		account["employment"] = "current"
		account["compensation"] = 100000
	}
	if got := benefitExampleRows(4, a, b)[4].balance; got != 72000 {
		t.Fatal(got)
	}
	topUp["employer"] = 500.01
	requireBenefitError(t, "annual employer-plan additions limit", func() { benefitExampleRows(4, a, b) })
	b["employer"] = "Juniper"
	if got := benefitExampleRows(4, a, b)[4].balance; got != 72000.01 {
		t.Fatal(got)
	}
	topUp["employee"] = 500.01
	requireBenefitError(t, "employee deferrals", func() { benefitExampleRows(4, a, b) })
	topUp["employee"] = 500.0
	b["compensation"] = 999.99
	requireBenefitError(t, "eligible compensation", func() { benefitExampleRows(4, a, b) })
	b["employment"] = "former"
	requireBenefitError(t, "ordinary payroll", func() { benefitExampleRows(4, a, b) })
}

func TestPretax401kSeparationAndAgeAtDistribution(t *testing.T) {
	ev := benefitElection(1, benefitExample{"otherWithdrawal": 1000.0})
	a := exampleBenefit("former", "401k", "1966-08-31", 2000, ev)
	a["employer"] = "Aspen"
	a["employment"] = "former"
	a["separationYear"] = 2020
	flow := benefitExampleRows(1, a)[1].accounts[0]
	if flow.tax != 220 || flow.penalty != 100 || flow.cashChange != 680 {
		t.Fatal(flow)
	}
	a["separationYear"] = 2021 // Turned 55 in calendar year of separation.
	if r := benefitExampleRows(1, a)[1].accounts[0]; r.tax != 220 || r.penalty != 0 || r.cashChange != 780 {
		t.Fatal(r)
	}
	a["employment"] = "current"
	a["allowInService"] = true
	requireBenefitError(t, "age 59½", func() { benefitExampleRows(1, a) })
	// This birthday reaches 59½ in short February, before the month-end event.
	ev["month"] = 2
	if r := benefitExampleRows(2, a)[2].accounts[0]; r.tax != 220 || r.penalty != 0 {
		t.Fatal(r)
	}
	a["allowInService"] = false
	requireBenefitError(t, "plan permission", func() { benefitExampleRows(2, a) })
}

func TestWorkplaceAnnualRMDAccountBoundary(t *testing.T) {
	a := exampleBenefit("prior", "401k", "1953-03-01", 26500, benefitElection(1, benefitExample{"otherWithdrawal": 400.0}))
	a["employment"] = "former"
	a["employer"] = "Aspen"
	b := exampleBenefit("current", "401k", "1953-03-01", 53000)
	b["employment"] = "current"
	b["employer"] = "Birch"
	b["stillWorkingDeferral"] = true
	year := benefitExampleRows(12, a, b)[12]
	if year.accounts[0].required != 600 || year.accounts[1].required != 0 || year.accounts[0].balance != 25500 {
		t.Fatal(year)
	}
	b["moreThanFivePercentOwner"] = true
	year = benefitExampleRows(12, a, b)[12]
	if year.accounts[1].required != 2000 || year.accounts[1].tax != 440 {
		t.Fatal(year)
	}
	// Deferred large in-service account and separated account are never pooled.
	a["birthDate"], b["birthDate"] = "1960-03-01", "1960-03-01"
	year = benefitExampleRows(12, a, b)[12]
	if year.accounts[0].required != 0 || year.accounts[1].required != 0 {
		t.Fatal(year)
	}
}

func TestWorkplaceRetirementEndsDeferralAndPayroll(t *testing.T) {
	// Age 73 in 2026, still employed through June 2027. First RMD in
	// separation year: the prior $25,500 / Table III divisor 25.5 = $1,000.
	deposit := benefitExample{"year": 2027, "month": 6, "employee": 100.0}
	a := exampleBenefit("active", "401k", "1953-03-01", 25500, deposit)
	a["employer"] = "Juniper"
	a["employment"] = "current"
	a["stillWorkingDeferral"] = true
	a["compensation"] = 10000.0
	a["retirementDate"] = "2027-06-15"
	rows := benefitExampleRows(24, a)
	if rows[12].accounts[0].required != 0 || rows[18].accounts[0].employee != 100 || rows[24].accounts[0].required != 1000 {
		t.Fatal(rows[12], rows[18], rows[24])
	}
	deposit["month"] = 7
	requireBenefitError(t, "ordinary payroll", func() { benefitExampleRows(19, a) })

	// A month-end distribution follows separation even though the final
	// payment of wages was in that same month. At age 55 the exception applies.
	a["birthDate"] = "1972-04-25"
	deposit["month"] = 6
	deposit["otherWithdrawal"] = 1000.0
	if r := benefitExampleRows(18, a)[18].accounts[0]; r.penalty != 0 || r.tax != 220 || r.employee != 100 {
		t.Fatal(r)
	}
	deposit["month"] = 5
	requireBenefitError(t, "plan permission", func() { benefitExampleRows(17, a) })
}
