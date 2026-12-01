// Package examples contains synthetic inputs distributed with PlanFi.
package examples

import _ "embed"

// Plan is the full Invest document printed by invest example plan.
//
//go:embed plan.json
var Plan string

//go:embed forecast.json
var forecast string

// ForecastRequest returns the typed request shared by the investment demo and ops example.
func ForecastRequest() string { return forecast }
