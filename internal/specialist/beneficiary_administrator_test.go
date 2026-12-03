package specialist

import "testing"

func TestAdministratorScheduleContinuesAcrossSuccessions(t *testing.T) {
	a := inheritedBenefit("successor", "2000-05-12", "administrator_schedule", "all_roth", 10000)
	b := inheritanceTerms(a)
	b["deathDate"] = "2021-12-10"
	b["administratorSchedule"] = benefitExample{"rule": "original_ten_year", "deadlineYear": 2031.0, "priorBeneficiaryId": "First", "priorBeneficiaryDeathDate": "2025-12-15", "taxRecipient": "individual"}
	a["designatedRoth"].(benefitExample)["firstContributionYear"] = 2018.0
	var minimums []any
	for y := 2026; y < 2031; y++ {
		required := 0.0
		if y == 2026 {
			required = 125
		}
		minimums = append(minimums, benefitExample{"year": float64(y), "amount": required})
	}
	b["planAllocatedMinimums"] = minimums
	a["events"] = []any{benefitElection(2, benefitExample{"rothCashPayout": benefitExample{"amount": 50.0, "planAccess": "beneficiary"}})}
	rows := benefitExampleRows(72, a)
	for _, tc := range []struct {
		month                                int
		required, satisfied, cash, remaining float64
	}{{2, 125, 50, 50, 9950}, {12, 125, 125, 75, 9875}, {24, 0, 0, 0, 9875}, {72, 9875, 9875, 9875, 0}} {
		r := rows[tc.month].accounts[0]
		if r.beneficiaryRequired != tc.required || r.beneficiarySatisfied != tc.satisfied || r.rothWithdrawal != tc.cash || r.rothBalance != tc.remaining || r.beneficiaryDeadline != 2031 || r.required != 0 {
			t.Fatalf("month %d: %+v", tc.month, r)
		}
	}
}

func TestFiduciaryLifeExpectancySuppliedForEachYear(t *testing.T) {
	a := inheritedBenefit("trust", "1948-01-01", "administrator_schedule", "all_roth", 10000)
	b := inheritanceTerms(a)
	b["administratorSchedule"] = benefitExample{"rule": "life_expectancy", "taxRecipient": "fiduciary"}
	b["planAllocatedMinimums"] = []any{benefitExample{"year": 2026.0, "amount": 250.0}, benefitExample{"year": 2027.0, "amount": 0.0}}
	rows := benefitExampleRows(24, a)
	r := rows[12].accounts[0]
	if r.rothPayout.taxableEarnings != 50 || r.penalty != 0 || r.rothWithdrawal != 250 || r.beneficiaryDeadline != 0 || r.beneficiaryRequired != 250 {
		t.Fatal(r)
	}
	if r = rows[24].accounts[0]; r.beneficiaryRequired != 0 || r.rothBalance != 9750 {
		t.Fatal(r)
	}
	requireBenefitError(t, "planAllocatedMinimums", func() { benefitExampleRows(25, a) })
}
