package planwire

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/validation"
)

func moneySchema(unit string) map[string]any {
	pattern := `^-?(0|[1-9][0-9]*)(\.[0-9]{1,2})?$`
	if unit == "price" {
		pattern = `^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`
	}
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"currency", "amount"},
		"properties": map[string]any{"currency": map[string]any{"const": "USD"}, "amount": map[string]any{"type": "string", "pattern": pattern}}}
}

// USDSchema describes a whole-cent money value in the public wire format.
func USDSchema() map[string]any { return moneySchema("usd") }

// UnitPriceSchema describes a USD price with subcent precision.
func UnitPriceSchema() map[string]any { return moneySchema("price") }

func DescribeFor(name string) (any, error) {
	return validation.JSONSchema(name, func(path string, out map[string]any) map[string]any {
		if unit := units[path]; unit == "usd" || unit == "price" {
			return moneySchema(unit)
		}
		if props, ok := out["properties"].(map[string]any); ok {
			for key, info := range metadataSchemas(path) {
				props[key] = info
			}
		}
		return out
	})
}

func metadataSchemas(path string) map[string]any {
	str := map[string]any{"type": "string"}
	integer := map[string]any{"type": "integer"}
	obj := func(p map[string]any, required ...string) map[string]any {
		return map[string]any{"type": "object", "additionalProperties": false, "properties": p, "required": required}
	}
	switch path {
	case "cash":
		return map[string]any{
			"budgetObservation": obj(map[string]any{"selector": str, "kind": str, "asOf": str, "amountCents": integer}, "selector", "kind", "asOf", "amountCents"),
			"manualObservation": obj(map[string]any{"asOf": str, "amountUSD": moneySchema("usd")}, "asOf", "amountUSD")}
	case "stocks":
		position := obj(map[string]any{"ticker": str, "shares": map[string]any{"type": "number"}, "price": moneySchema("price"), "quoteAsOf": str}, "ticker", "shares", "price")
		return map[string]any{"budgetTransferAsOf": str, "statement": obj(map[string]any{"asOf": str, "totalCents": integer, "holdingsCents": integer, "unitemizedCents": integer, "positions": map[string]any{"type": "array", "items": position}}, "asOf", "totalCents", "holdingsCents", "unitemizedCents", "positions")}
	case "stocks.individualHoldings[]":
		return map[string]any{"price": moneySchema("price")}
	}
	return nil
}

var indexPath = regexp.MustCompile(`\.[0-9]+(\.|$)`)

func FieldGuideFor(name, query string, sample any) ([]validation.InputField, error) {
	rows, err := validation.FieldGuide(name, query, sample)
	if err != nil {
		return nil, err
	}
	for i, r := range rows {
		p := r.Path
		switch name {
		case "comprehensive-plan":
			p = strings.TrimPrefix(p, "model.")
		case "goal-solver":
			if !strings.HasPrefix(p, "input.") {
				continue
			}
			p = strings.TrimPrefix(p, "input.")
		case schema, "insurance-needs", "protection-estate-calculator":
		default:
			continue
		}
		p = indexPath.ReplaceAllStringFunc(p, func(s string) string {
			if strings.HasSuffix(s, ".") {
				return "[]."
			}
			return "[]"
		})
		if unit := units[p]; unit == "usd" || unit == "price" {
			rows[i].Type = "USD amount"
			if unit == "price" {
				rows[i].Type = "USD unit price"
			}
			if value := exampleAt(sample, r.Path); value != nil {
				if encoded, err := json.Marshal(value); err == nil {
					rows[i].Example = string(encoded)
				}
			}
		}
	}
	return rows, nil
}

func exampleAt(sample any, path string) any {
	for _, part := range strings.Split(path, ".") {
		switch v := sample.(type) {
		case map[string]any:
			sample = v[part]
		case []any:
			idx, err := strconv.Atoi(part)
			if err != nil || idx < 0 || idx >= len(v) {
				return nil
			}
			sample = v[idx]
		default:
			return nil
		}
	}
	return sample
}
