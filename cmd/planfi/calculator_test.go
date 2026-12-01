package main

import (
	"encoding/json"
	"testing"
)

func TestEmergencyFundRunway(t *testing.T) {
	cli := isolatedCLI(t)
	input := `{"monthlyEssentialExpenses":2000,"monthlyVariableExpenses":1000,"currentLiquidSavings":12000,"cashAPY":0,"expectedInvestReturn":0.07,"dependents":0,"jobStability":"average","incomeStreams":"dual","incomeVariability":"stable","hasDisabilityInsurance":false}`
	result := cli.must(input, "invest", "calculate", "emergency-fund", "-")
	var answer struct {
		Crisis float64 `json:"currentRunwayMonthsCrisis"`
		Normal float64 `json:"currentRunwayMonthsNormal"`
	}
	if err := json.Unmarshal([]byte(result), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Crisis != 6 || answer.Normal != 4 {
		t.Fatalf("got crisis runway %v and normal runway %v, want 6 and 4 months", answer.Crisis, answer.Normal)
	}
}
