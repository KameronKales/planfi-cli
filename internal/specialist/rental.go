package specialist

import (
	"github.com/KameronKales/planfi-cli/internal/rental"
)

// An imported market replaces the bundled record for its city/state. Build a
// request-local slice so a caller's observations never change another household.
func (ctx *evaluation) rentalRecords() []value {
	bundled := elements(str_market_data_STR_MARKETS)
	if len(ctx.RentalMarkets) == 0 {
		return bundled
	}
	records := make([]value, 0, len(bundled)+len(ctx.RentalMarkets))
	keys := make(map[string]bool, len(ctx.RentalMarkets))
	for _, r := range ctx.RentalMarkets {
		keys[r.MarketKey] = true
		o := objectOf(entry{"marketKey", r.MarketKey}, entry{"city", r.City}, entry{"state", r.State},
			entry{"adr", r.ADR}, entry{"occupancy", r.Occupancy}, entry{"source", r.Source}, entry{"asOf", r.AsOf}, entry{"origin", "imported-dataset"})
		for key, v := range map[string]string{"propertyTypeHint": r.PropertyTypeHint, "category": r.Category, "sourceUrl": r.SourceURL, "seasonalityNote": r.SeasonalityNote, "confidence": r.Confidence} {
			if v != "" {
				set(o, key, v)
			}
		}
		if len(r.Aliases) > 0 {
			aliases := arrayOf()
			for _, alias := range r.Aliases {
				aliases.items = append(aliases.items, alias)
			}
			set(o, "aliases", aliases)
		}
		records = append(records, o)
	}
	for _, record := range bundled {
		if !keys[text(get(record, "marketKey"))] {
			records = append(records, record)
		}
	}
	return records
}

func (ctx *evaluation) str_market_data_lookupSTRMarket(args ...value) value {
	location, ok := argument(args, 0).(string)
	if !ok || location == "" {
		return objectOf(entry{"found", false}, entry{"reason", "no-market-data"}, entry{"normalizedQuery", objectOf()})
	}
	q := ctx.str_market_data_normalize(location)
	slug := text(get(q, "citySlug"))
	state := get(q, "state")
	normalized := objectOf(entry{"city", get(q, "cityRaw")}, entry{"state", state})
	candidates := arrayOf()
	var match value
	var kind string
	for _, record := range ctx.rentalRecords() {
		if !nullish(state) && !truth(equal(state, get(record, "state"))) {
			continue
		}
		matched := ""
		if rental.Slug(text(get(record, "city"))) == slug {
			matched = "city-only"
			if !nullish(state) {
				matched = "exact"
			}
		} else if raw := get(record, "aliases"); !nullish(raw) {
			for _, alias := range elements(raw) {
				if rental.Slug(text(alias)) == slug {
					matched = "alias"
					break
				}
			}
		}
		if matched != "" {
			candidates.items = append(candidates.items, objectOf(entry{"city", get(record, "city")}, entry{"state", get(record, "state")}))
			match, kind = record, matched
		}
	}
	switch len(candidates.items) {
	case 0:
		return objectOf(entry{"found", false}, entry{"reason", "no-market-data"}, entry{"normalizedQuery", normalized})
	case 1:
		return objectOf(entry{"found", true}, entry{"matchType", kind}, entry{"record", match})
	default:
		return objectOf(entry{"found", false}, entry{"reason", "ambiguous-city"}, entry{"candidates", candidates}, entry{"normalizedQuery", normalized})
	}
}
