package specialist

import (
	"testing"
)

func inheritedBenefit(recipient, birth, election, plan string, balance float64) benefitExample {
	a := exampleBenefit("inherited", "401k", birth, balance)
	a["ownerId"], a["employer"], a["employment"] = "Recipient", "Sponsor", "former"
	a["designatedRoth"] = benefitExample{"openingBalance": balance, "openingBasis": balance * .8, "firstContributionYear": 2024.0,
		"beneficiary": benefitExample{"participantId": "Participant", "participantBirthDate": "1948-01-01", "deathDate": "2025-12-02", "recipientClass": recipient, "planAtDeath": plan, "election": election}}
	return a
}
func inheritanceTerms(a benefitExample) benefitExample {
	return a["designatedRoth"].(benefitExample)["beneficiary"].(benefitExample)
}

func TestWorkplaceBeneficiarySchedules(t *testing.T) {
	for _, tc := range []struct {
		name, recipient, birth, election, plan string
		balance, minimum                       float64
		deadline                               int
	}{
		{"noneligible", "individual", "1990-01-01", "ten_year", "all_roth", 10000, 0, 2035},
		{"estate", "estate", "1948-01-01", "five_year", "all_roth", 10000, 0, 2030},
		{"age-101-single-life", "disabled", "1925-06-15", "life_expectancy", "all_roth", 2600, 1000, 0},
		{"spouse-recalculated", "spouse", "1976-01-01", "life_expectancy", "all_roth", 36200, 1000, 0},
		{"minor-to-majority-plus-ten", "minor_child", "2006-10-10", "life_expectancy", "all_roth", 6500, 100, 2037},
		{"age-peer", "within_ten_years", "1949-01-01", "life_expectancy", "all_roth", 13300, 1000, 0},
		{"chronically-ill", "chronically_ill", "1976-01-01", "life_expectancy", "all_roth", 36200, 1000, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := inheritedBenefit(tc.recipient, tc.birth, tc.election, tc.plan, tc.balance)
			closing := benefitExampleRows(12, a)[12].accounts[0]
			if closing.beneficiaryRequired != tc.minimum || closing.beneficiarySatisfied != tc.minimum || closing.beneficiaryDeadline != tc.deadline || closing.required != 0 || closing.rothWithdrawal != tc.minimum || closing.penalty != 0 {
				t.Fatal(closing)
			}
		})
	}
}

func TestInheritedAnnualCashOnceAndSpouseRecalculation(t *testing.T) {
	a := inheritedBenefit("spouse", "1976-04-02", "life_expectancy", "all_roth", 36200)
	a["events"] = []any{benefitElection(2, benefitExample{"rothCashPayout": benefitExample{"amount": 400.0, "planAccess": "beneficiary"}})}
	rows := benefitExampleRows(24, a)
	if r := rows[2].accounts[0]; r.beneficiaryRequired != 1000 || r.beneficiarySatisfied != 400 || r.rothWithdrawal != 400 {
		t.Fatal(r)
	}
	if r := rows[12].accounts[0]; r.beneficiarySatisfied != 1000 || r.rothWithdrawal != 600 || r.rothBalance != 35200 {
		t.Fatal(r)
	}
	// At 51 the spouse's new Table I divisor is 35.3. A nonspouse
	// instead reduces first year's divisor of 36.2 to 35.2.
	if r := rows[24].accounts[0]; r.beneficiaryRequired != 997.17 {
		t.Fatal(r)
	}
	inheritanceTerms(a)["recipientClass"] = "disabled"
	if r := benefitExampleRows(24, a)[24].accounts[0]; r.beneficiaryRequired != 1000 {
		t.Fatal(r)
	}
}

func TestInheritedSpousalDelayAndMixedAllocations(t *testing.T) {
	for _, election := range []string{"spouse_delay", "spouse_as_employee"} {
		a := inheritedBenefit("spouse", "1976-08-01", election, "all_roth", 10000)
		inheritanceTerms(a)["participantBirthDate"] = "1954-01-01" // would be 73 in 2027
		if election == "spouse_as_employee" {
			inheritanceTerms(a)["planAllocatedMinimums"] = []any{benefitExample{"year": 2027.0, "amount": 125.0}}
		}
		rows := benefitExampleRows(24, a)
		if r := rows[12].accounts[0]; r.beneficiaryRequired != 0 || r.rothWithdrawal != 0 {
			t.Fatal(r)
		}
		want := 283.29 // 10000 / 35.3
		if election == "spouse_as_employee" {
			want = 125
		}
		if r := rows[24].accounts[0]; r.beneficiaryRequired != want || r.rothWithdrawal != want {
			t.Fatal(r)
		}
	}
	for _, cond := range []string{"mixed_after_rbd", "mixed_before_rbd"} {
		a := inheritedBenefit("individual", "1976-08-01", "ten_year", cond, 10000)
		want := 0.0
		if cond == "mixed_after_rbd" {
			want = 125
			inheritanceTerms(a)["planAllocatedMinimums"] = []any{benefitExample{"year": 2026.0, "amount": 125.0}}
		}
		if r := benefitExampleRows(12, a)[12].accounts[0]; r.beneficiaryRequired != want || r.rothWithdrawal != want || r.required != 0 {
			t.Fatal(r)
		}
	}
	a := inheritedBenefit("estate", "1948-01-01", "life_expectancy", "mixed_after_rbd", 10000)
	requireBenefitError(t, "planAllocatedMinimums", func() { benefitExampleRows(1, a) })
	inheritanceTerms(a)["planAllocatedMinimums"] = []any{benefitExample{"year": 2026.0, "amount": 0.0}}
	if r := benefitExampleRows(12, a)[12].accounts[0]; r.beneficiaryRequired != 0 || r.beneficiaryDeadline != 0 {
		t.Fatal(r)
	}
}

func TestInheritedFinalPayoutIncludesGrowthAndVoluntaryCash(t *testing.T) {
	a := inheritedBenefit("estate", "1948-01-01", "five_year", "all_roth", 100)
	inheritanceTerms(a)["deathDate"] = "2021-02-01"
	a["designatedRoth"].(benefitExample)["firstContributionYear"] = 2017.0
	a["annualReturn"] = 0.12
	a["events"] = []any{benefitElection(3, benefitExample{"rothCashPayout": benefitExample{"amount": 25.0, "planAccess": "beneficiary"}})}
	rows := benefitExampleRows(12, a)
	closing := rows[12].accounts[0]
	if closing.rothBalance != 0 || closing.rothWithdrawal <= 75 || closing.beneficiaryRequired != closing.beneficiarySatisfied || closing.beneficiarySatisfied != 25+closing.rothWithdrawal || closing.beneficiaryDeadline != 2026 {
		t.Fatal(closing)
	}
}

func TestInheritedAllocationMayExceedRemainingFunds(t *testing.T) {
	a := inheritedBenefit("individual", "1976-01-01", "ten_year", "mixed_after_rbd", 1000)
	inheritanceTerms(a)["planAllocatedMinimums"] = []any{benefitExample{"year": 2026.0, "amount": 1100.0}}
	inheritanceTerms(a)["planAllocatedMinimums"] = append(inheritanceTerms(a)["planAllocatedMinimums"].([]any), benefitExample{"year": 2027.0, "amount": 10.0})
	rows := benefitExampleRows(24, a)
	r := rows[12].accounts[0]
	if r.rothWithdrawal != 1000 || r.beneficiarySatisfied != 1000 || r.beneficiaryRequired != 1100 || r.required != 0 {
		t.Fatal(r)
	}
	if r := rows[24].accounts[0]; r.beneficiaryRequired != 10 || r.beneficiarySatisfied != 0 || r.rothBalance != 0 {
		t.Fatal(r)
	}
}
