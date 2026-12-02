// Package examples contains synthetic inputs distributed with PlanFi.
package examples

import (
	_ "embed"
	"strconv"
)

// InvestmentAccount is the sample write request for invest accounts example.
//
//go:embed investment-account.json
var InvestmentAccount string

// Plan is the canonical sample document printed by invest example plan.
//
//go:embed plan.json
var Plan string

//go:embed care-and-debt.json
var careAndDebt string

//go:embed advanced-plan.json
var mortgageAndPension string

//go:embed financial-cases/retire-and-buy.json
var retireAndBuy string

//go:embed one-year-stock-loss.json
var oneYearStockLoss string

//go:embed household-rmd.json
var householdRMD string

//go:embed retirement-account-lifecycle.json
var retirementAccountLifecycle string

//go:embed staggered-retirement.json
var staggeredRetirement string

func forecastRequest(plan string, months int) string {
	return "{\"plan\":" + plan + ",\"months\":" + strconv.Itoa(months) + "}\n"
}

// ForecastRequest wraps the sample plan with a twelve-month projection horizon.
func ForecastRequest() string {
	return forecastRequest(Plan, 12)
}

// ForecastExample describes a bundled synthetic forecast and its ready-to-run request.
type ForecastExample struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Request     string `json:"-"`
}

// ForecastExamples returns the scenarios offered by ops examples in display order.
func ForecastExamples() []ForecastExample {
	return []ForecastExample{
		{"monthly-saving", "Project monthly stock and cash contributions over 12 months.", ForecastRequest()},
		{"care-and-debt", "Follow an uninsured care episode, an owner-occupied mortgage and a consumer loan through three months without wages.", careAndDebt},
		{"mortgage-and-pension", "Project 12 months of retirement spending with a pension, a mortgaged home and a separate loan.", mortgageAndPension},
		{"one-year-stock-loss", "Project a 20% stock loss over one year with flat cash and no new contributions.", forecastRequest(oneYearStockLoss, 12)},
		{"household-rmd", "Trace a traditional IRA distribution into federal tax, retirement spending and cash.", forecastRequest(householdRMD, 12)},
		{"retirement-account-lifecycle", "Follow two owners from their final year of contributions through retirement withdrawals and each owner's first required distribution.", forecastRequest(retirementAccountLifecycle, 49)},
		{"staggered-retirement", "Compare retirement dates with a first-year stock loss, temporary coverage and delayed benefits through age 95.", forecastRequest(staggeredRetirement, 396)},
		{"retire-and-buy", "Finance a car at retirement in month 12 and see the first loan payment and retirement withdrawal in month 13.", forecastRequest(retireAndBuy, 13)},
	}
}

// CashCalendar is a complete project-cash-calendar request for the fictional rent and payday example.
//
//go:embed cash-calendar.json
var CashCalendar string

// AccountCash is a complete operating-account cash forecast.
//
//go:embed account-cash.json
var AccountCash string

// InvestmentTarget is the three-month saving goal for ops investment-target.
//
//go:embed investment-target.json
var InvestmentTarget string
