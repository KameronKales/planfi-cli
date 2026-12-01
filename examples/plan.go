// Package examples contains synthetic inputs distributed with PlanFi.
package examples

import _ "embed"

// Plan is the sample investment plan used by the CLI demo.
//
//go:embed plan.json
var Plan string
