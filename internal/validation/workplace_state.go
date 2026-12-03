package validation

import (
	"fmt"
	"time"
)

func validateWorkplaceStateTax(benefits, plan map[string]any, path string) error {
	cfg, _ := benefits["stateTax"].(map[string]any)
	if cfg == nil {
		return nil
	}
	path += ".stateTax"
	if benefits["firstCalendarYear"] != float64(2026) {
		return invalid(path, "the reviewed MA and FL private retirement distribution rules cover calendar year 2026")
	}
	if plan["multiStatePartYearTax"] != nil {
		return invalid(path, "choose one state-tax cash projection; the aggregate multiStatePartYearTax input cannot identify overlapping retirement payments")
	}
	if move, _ := cfg["move"].(map[string]any); move != nil {
		date, err := time.Parse(time.DateOnly, move["date"].(string))
		if err != nil || date.Year() != 2026 {
			return invalid(path+".move.date", "supply the actual domicile change date in 2026 (YYYY-MM-DD)")
		}
		if move["to"] == cfg["openingState"] {
			return invalid(path+".move.to", "select a different supported state or omit the move")
		}
	}
	accounts := map[string]map[string]any{}
	for _, raw := range benefits["accounts"].([]any) {
		a := raw.(map[string]any)
		accounts[a["id"].(string)] = a
	}
	ids := cfg["privatePretax401kIds"].([]any)
	if len(ids) == 0 {
		return invalid(path+".privatePretax401kIds", "select at least one fully pretax private employer 401(k)")
	}
	seen := map[string]bool{}
	for i, v := range ids {
		id := v.(string)
		if accounts[id]["designatedRoth"] != nil {
			return invalid(fmt.Sprintf("%s.privatePretax401kIds[%d]", path, i), "this state election certifies a fully pretax private plan; omit the mixed Roth account from the state election")
		}
		if seen[id] || accounts[id]["kind"] != "401k" {
			return invalid(fmt.Sprintf("%s.privatePretax401kIds[%d]", path, i), "select a distinct modeled private 401(k) account ID with zero state basis")
		}
		seen[id] = true
	}
	return nil
}
