// Package examples contains synthetic inputs distributed with PlanFi.
package examples

import _ "embed"

// Plan is the canonical sample document printed by invest example plan.
//
//go:embed plan.json
var Plan string

// ForecastRequest wraps the sample plan with a twelve-month projection horizon.
func ForecastRequest() string {
	return "{\"plan\":" + Plan + ",\"months\":12}\n"
}
