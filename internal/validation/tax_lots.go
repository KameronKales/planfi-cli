package validation

import (
	"fmt"
	"math"
	"time"
)

// CheckTaxLotSale validates the sale inventory before selecting any lots. The
// evaluation clock supplies the effective date when the caller omits saleDate.
func CheckTaxLotSale(input map[string]any, path, defaultSaleDate string) error {
	checkDate := func(name, date string) error {
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			return invalid(childPath(path, name), "expected a valid YYYY-MM-DD date")
		}
		return nil
	}
	saleDate, explicit := input["saleDate"].(string)
	if explicit {
		if err := checkDate("saleDate", saleDate); err != nil {
			return err
		}
	} else {
		saleDate = defaultSaleDate
	}
	quantity, _ := input["saleQuantity"].(float64)
	lots, _ := input["lots"].([]any)
	available := 0.0
	inventory := make(map[string]float64, len(lots))
	for i, row := range lots {
		l := row.(map[string]any)
		date := l["acquireDate"].(string)
		field := fmt.Sprintf("lots[%d].acquireDate", i)
		if err := checkDate(field, date); err != nil {
			return err
		}
		if start, ok := l["holdingPeriodStart"].(string); ok {
			field := fmt.Sprintf("lots[%d].holdingPeriodStart", i)
			if err := checkDate(field, start); err != nil {
				return err
			}
			if start > date {
				return invalid(childPath(path, field), "holding period must start by the acquisition date")
			}
		}
		if saleDate != "" && date > saleDate {
			return invalid(childPath(path, field), "acquisition is later than the sale date")
		}
		id, supplied := l["id"].(string)
		if !supplied {
			id = fmt.Sprintf("lot-%d", i+1)
		}
		if _, exists := inventory[id]; exists || id == "" {
			return invalid(childPath(path, fmt.Sprintf("lots[%d].id", i)), "supply a unique, nonempty lot ID")
		}
		q := l["quantity"].(float64)
		inventory[id] = q
		available += q
	}
	purchases, _ := input["recentPurchases"].([]any)
	for i, p := range purchases {
		if err := checkDate(fmt.Sprintf("recentPurchases[%d].date", i), p.(map[string]any)["date"].(string)); err != nil {
			return err
		}
	}
	ids, _ := input["specificLotIds"].([]any)
	if input["method"] == "SPECIFIC" && len(ids) == 0 && quantity > 0 {
		return invalid(childPath(path, "specificLotIds"), "supply the ordered lot IDs for a specific identification sale")
	}
	if len(ids) > 0 {
		selected := 0.0
		used := map[string]bool{}
		for i, v := range ids {
			id := v.(string)
			q, ok := inventory[id]
			if !ok || used[id] {
				return invalid(childPath(path, fmt.Sprintf("specificLotIds[%d]", i)), "lot %q is missing or repeated", id)
			}
			used[id] = true
			selected += q
		}
		// Specific lots are included in the method comparison whenever supplied.
		available = selected
	}
	// Permit only the rounding of adjacent binary64 share quantities (e.g.
	// 0.1+0.2). A genuinely insufficient fractional position must fail.
	if quantity > 0 && (available == 0 || quantity > math.Nextafter(available, math.Inf(1))) {
		return invalid(childPath(path, "saleQuantity"), "requested %g shares but only %g are available in the eligible lots", quantity, available)
	}
	return nil
}

func checkRebalanceInstructions(input map[string]any, path string) error {
	targets := input["targets"].([]any)
	seen := make(map[string]bool, len(targets))
	for i, row := range targets {
		class := row.(map[string]any)["assetClass"].(string)
		if seen[class] {
			return invalid(childPath(path, fmt.Sprintf("targets[%d].assetClass", i)), "supply one target weight per asset class")
		}
		seen[class] = true
	}
	validDate := func(field, date string) error {
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			return invalid(childPath(path, field), "expected a valid YYYY-MM-DD date")
		}
		return nil
	}
	if date, ok := input["rebalanceDate"].(string); ok {
		if err := validDate("rebalanceDate", date); err != nil {
			return err
		}
	}
	for i, h := range input["holdings"].([]any) {
		dates, _ := h.(map[string]any)["recentPurchaseDates"].([]any)
		for j, date := range dates {
			if err := validDate(fmt.Sprintf("holdings[%d].recentPurchaseDates[%d]", i, j), date.(string)); err != nil {
				return err
			}
		}
	}
	return nil
}
