package validation

import (
	"fmt"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
)

func validateWithdrawalOrder(rmd map[string]any, path string, traditional, roth map[string]string, ownerBirth map[string]float64) error {
	basisOwners, err := earlyRothOwners(rmd, path, roth)
	if err != nil {
		return err
	}
	raw, ok := rmd["withdrawalOrder"].([]any)
	if !ok {
		if len(basisOwners) != 0 {
			return invalid(path+".withdrawalOrder", "select a named Roth IRA for each regular contribution basis election")
		}
		return nil
	}
	field := path + ".withdrawalOrder"
	if len(raw) == 0 {
		return invalid(field, "select at least one named IRA")
	}
	for i, raw := range rmd["accounts"].([]any) {
		account := raw.(map[string]any)
		if basis, _ := account["openingNondeductibleBasis"].(float64); basis > 0 {
			return invalid(fmt.Sprintf("%s.accounts[%d].openingNondeductibleBasis", path, i), "named spending draws currently support fully pretax traditional IRAs and qualified Roth IRAs")
		}
	}
	firstYear := int(rmd["firstCalendarYear"].(float64))
	opening := time.Date(firstYear, 1, 1, 0, 0, 0, 0, time.UTC)
	seen := map[string]bool{}
	births := map[string]string{}
	rothYears := map[string]int{}
	for i, item := range raw {
		source := item.(map[string]any)
		p := fmt.Sprintf("%s[%d]", field, i)
		id := source["accountId"].(string)
		owner := source["ownerId"].(string)
		rothOwner, isRoth := roth[id]
		accountOwner := traditional[id]
		if isRoth {
			accountOwner = rothOwner
		}
		if seen[id] || accountOwner == "" || accountOwner != owner {
			return invalid(p+".accountId", "select each traditional or qualified Roth IRA once with its actual named owner")
		}
		seen[id] = true
		date := source["ownerBirthDate"].(string)
		birth, err := time.Parse("2006-01-02", date)
		year, known := ownerBirth[owner]
		if err != nil || known && year != float64(birth.Year()) || births[owner] != "" && births[owner] != date {
			return invalid(p+".ownerBirthDate", "supply the owner's consistent ISO birth date matching their traditional IRA records")
		}
		births[owner] = date
		tracksRothBasis := isRoth && basisOwners[owner]
		if !tracksRothBasis && retirement.Age59AndHalf(birth).After(opening) {
			return invalid(p+".ownerBirthDate", "named withdrawals require age 59½ by the forecast opening on %s", opening.Format("2006-01-02"))
		}
		first, hasFirst := source["firstRothContributionYear"].(float64)
		switch {
		case isRoth && (!hasFirst || (!tracksRothBasis && int(first)+5 > firstYear) || int(first) > firstYear || int(first) < birth.Year()):
			return invalid(p+".firstRothContributionYear", "enter the owner's first Roth contribution tax year and complete the five-tax-year holding period by forecast opening")
		case !isRoth && hasFirst:
			return invalid(p+".firstRothContributionYear", "enter this field only for a qualified Roth source")
		case isRoth && rothYears[owner] != 0 && rothYears[owner] != int(first):
			return invalid(p+".firstRothContributionYear", "an owner's Roth IRAs share their first contribution tax year")
		}
		if isRoth {
			rothYears[owner] = int(first)
		}
	}
	for owner := range basisOwners {
		if _, ok := rothYears[owner]; !ok {
			return invalid(path+".withdrawalOrder", "select a Roth IRA for the elected owner %s", owner)
		}
	}
	return nil
}

// The basis belongs to the owner, even when a withdrawal comes from a different IRA.
func earlyRothOwners(rmd map[string]any, path string, roth map[string]string) (map[string]bool, error) {
	owners := make(map[string]bool)
	layered := make(map[string]bool)
	firstRothYear := make(map[string]int)
	order, _ := rmd["withdrawalOrder"].([]any)
	for _, item := range order {
		source := item.(map[string]any)
		if y, ok := source["firstRothContributionYear"].(float64); ok {
			firstRothYear[source["ownerId"].(string)] = int(y)
		}
	}
	pools, _ := rmd["rothContributionBasis"].([]any)
	for i, raw := range pools {
		pool := raw.(map[string]any)
		owner := pool["ownerId"].(string)
		if owner == "" || owners[owner] {
			return nil, invalid(fmt.Sprintf("%s.rothContributionBasis[%d].ownerId", path, i), "enter complete regular contribution basis once per distinct owner")
		}
		owners[owner] = true
		if err := validateRothExceptions(pool, fmt.Sprintf("%s.rothContributionBasis[%d]", path, i), int(rmd["firstCalendarYear"].(float64)), roth, order); err != nil {
			return nil, err
		}
		field := fmt.Sprintf("%s.rothContributionBasis[%d].conversionLayers", path, i)
		layers, supplied := pool["conversionLayers"].([]any)
		layered[owner] = pool["basisHistory"] == "regular_contributions_conversions_and_earnings"
		if layered[owner] != supplied {
			return nil, invalid(field, "supply a complete conversion-year array (including an explicit empty array) only with the conversion-layer basis history")
		}
		seen := map[int]bool{}
		for j, raw := range layers {
			layer := raw.(map[string]any)
			year := int(layer["year"].(float64))
			if seen[year] || year < 1998 || year < firstRothYear[owner] || year >= int(rmd["firstCalendarYear"].(float64)) {
				return nil, invalid(fmt.Sprintf("%s[%d].year", field, j), "enter one remaining amount per prior conversion tax year, on or after the owner's first Roth year")
			}
			seen[year] = true
		}
	}
	conversions, _ := rmd["conversions"].([]any)
	for i, raw := range conversions {
		id, _ := raw.(map[string]any)["destinationId"].(string)
		if owners[roth[id]] && !layered[roth[id]] {
			return nil, invalid(fmt.Sprintf("%s.conversions[%d].destinationId", path, i), "a conversion adds a separate Roth basis layer; remove the regular-contributions-only election for this owner")
		}
	}
	return owners, nil
}
