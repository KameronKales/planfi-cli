package validation

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
)

func validateQCDs(rmd map[string]any, path string, sourceOwners map[string]string, ownerBirth map[string]float64) error {
	gifts, _ := rmd["qualifiedCharitableDistributions"].([]any)
	if len(gifts) == 0 {
		return nil
	}
	basis := map[string]float64{}
	workplace := map[string]bool{}
	for _, raw := range rmd["accounts"].([]any) {
		a := raw.(map[string]any)
		owner, _ := a["ownerId"].(string)
		if b, ok := a["openingNondeductibleBasis"].(float64); ok {
			basis[owner] = b
		}
		if id, ok := a["id"].(string); ok {
			workplace[id] = a["sourceEarnerId"] != nil || a["contributions"] != nil
		}
	}
	totals := map[string]int64{}
	ids := map[string]bool{}
	births := map[string]string{}
	order, _ := rmd["withdrawalOrder"].([]any)
	for _, raw := range order {
		source := raw.(map[string]any)
		births[source["ownerId"].(string)] = source["ownerBirthDate"].(string)
	}
	for i, raw := range gifts {
		g := raw.(map[string]any)
		field := fmt.Sprintf("%s.qualifiedCharitableDistributions[%d]", path, i)
		id, source, owner := g["id"].(string), g["sourceId"].(string), g["ownerId"].(string)
		if strings.TrimSpace(id) == "" || ids[id] {
			return invalid(field+".id", "enter a unique nonblank payment ID")
		}
		ids[id] = true
		if owner == "" || sourceOwners[source] != owner || workplace[source] || basis[owner] != 0 {
			return invalid(field+".sourceId", "select this owner's fully pretax traditional IRA without a workplace contribution schedule; mixed IRA basis requires separate review")
		}
		if strings.TrimSpace(g["recipient"].(string)) == "" {
			return invalid(field+".recipient", "name the eligible recipient charity")
		}
		date, err := time.Parse(time.DateOnly, g["date"].(string))
		if err != nil || date.Year() != 2026 || date.Year() < int(rmd["firstCalendarYear"].(float64)) {
			return invalid(field+".date", "enter an eligible date in the published 2026 QCD edition on or after forecast opening")
		}
		birthday := g["ownerBirthDate"].(string)
		birth, err := time.Parse(time.DateOnly, birthday)
		if err != nil || float64(birth.Year()) != ownerBirth[owner] || births[owner] != "" && births[owner] != birthday {
			return invalid(field+".ownerBirthDate", "enter a consistent birth date for the account owner")
		}
		births[owner] = birthday
		// Clamp to month-end when the target month has fewer days.
		last := time.Date(birth.Year()+70, birth.Month()+7, 0, 0, 0, 0, 0, time.UTC)
		eligible := time.Date(last.Year(), last.Month(), min(last.Day(), birth.Day()), 0, 0, 0, 0, time.UTC)
		if date.Before(eligible) {
			return invalid(field+".date", "the owner must have reached age 70½ on the transfer date")
		}
		cents := int64(math.Round(g["amount"].(float64) * 100))
		if cents <= 0 || cents > retirement.QCDLimit2026*100-totals[owner] {
			return invalid(field+".amount", "enter a positive payment within the owner's $111,000 total annual QCD exclusion for 2026")
		}
		totals[owner] += cents
	}
	return nil
}
