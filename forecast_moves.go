package engine

import (
	"maps"
	"math"
)

type forecastMove struct{ age, savings float64 }

func forecastMoves(input forecastObject, retirement float64) ([]forecastMove, error) {
	move := input.obj("relocation")
	if move == nil {
		return nil, nil
	}
	type stop struct {
		age float64
		to  forecastObject
	}
	stops := []stop{{move.f("moveAge", retirement), move.obj("to")}}
	for _, next := range move.arr("followingMoves") {
		if next.f("age") <= stops[len(stops)-1].age {
			return nil, nil
		}
		stops = append(stops, stop{next.f("age"), next.obj("to")})
	}
	var results []forecastMove
	for i, s := range stops {
		ages := []float64{s.age}
		if s.age < retirement && (i+1 == len(stops) || retirement < stops[i+1].age) {
			ages = append(ages, retirement)
		}
		for _, age := range ages {
			request := maps.Clone(move)
			request["to"] = map[string]any(s.to)
			if age < retirement {
				// Wages use the ordinary-income brackets with no pension exclusion.
				request["annualSocialSecurity"] = float64(0)
				request["annualOrdinaryIncome"] = move.f("workingAnnualWages")
				for _, side := range []string{"from", "to"} {
					location := maps.Clone(request.obj(side))
					location["retirementIncomeExclusion"] = float64(0)
					request[side] = map[string]any(location)
				}
			}
			result, err := forecastSpecialist("relocation", request)
			if err != nil {
				return nil, err
			}
			results = append(results, forecastMove{age, result.f("annualDifference")})
		}
	}
	return results, nil
}
func forecastMoveSavings(phases []forecastMove, age float64) float64 {
	for i := len(phases) - 1; i >= 0; i-- {
		if age >= phases[i].age {
			return phases[i].savings
		}
	}
	return 0
}
func forecastSelfEmployed(f *forecastFamily, years int) ([]float64, error) {
	s := f.input.obj("selfEmployed")
	if !s.b("enabled") {
		return nil, nil
	}
	rows := make([]float64, years+1)
	for year := range rows {
		age := f.age + float64(year)
		if len(f.earners) > 0 {
			owner := f.earners[0]
			age = owner.f("age") + float64(year)
			if age >= owner.f("retirementAge") {
				continue
			}
		}
		deceased := false
		for _, e := range f.events {
			if e.s("type") == "earner_death" && e.f("earnerIndex", -1) == 0 && e.f("year") <= float64(year) {
				deceased = true
				break
			}
		}
		if deceased {
			continue
		}
		req := maps.Clone(s)
		req["age"] = max(0, math.Floor(age))
		r, err := forecastSpecialist("self-employed-retirement", req)
		if err != nil {
			return nil, err
		}
		rows[year] = max(0, r.f("recommendedContribution")) / 12
	}
	return rows, nil
}
