package projection

import "math"

// BenefitWindow expresses the recipient's ages on the projection's common
// age axis so both calculation paths post the same months.
type BenefitWindow struct{ Start, End float64 }

func (w BenefitWindow) Active(age float64) bool { return age+1e-9 >= w.Start && age+1e-9 < w.End }

// GuaranteedPayment expresses the recipient's payment ages on the household clock.
type GuaranteedPayment struct {
	ageOffset                 float64
	ownerDeath, survivorDeath float64 // Household ages at each event.
	survivorFraction          float64
	assigned                  bool
}

// NewGuaranteedPayment receives validated household fields. Unassigned income
// follows the legacy household age clock.
func NewGuaranteedPayment(income map[string]any, members, events []any, householdAge float64) GuaranteedPayment {
	index, assigned := income["earnerIndex"].(float64)
	if !assigned {
		return GuaranteedPayment{}
	}
	owner := members[int(index)].(map[string]any)
	p := GuaranteedPayment{assigned: true, ageOffset: owner["age"].(float64) - householdAge,
		ownerDeath: math.Inf(1), survivorDeath: math.Inf(1)}
	survivor, hasSurvivor := income["survivorEarnerIndex"].(float64)
	if hasSurvivor {
		p.survivorFraction, _ = income["survivorPct"].(float64)
	}
	for _, item := range events {
		event := item.(map[string]any)
		if event["type"] != "earner_death" {
			continue
		}
		death := householdAge + event["year"].(float64)
		switch {
		case event["earnerIndex"] == index:
			p.ownerDeath = min(p.ownerDeath, death)
		case hasSurvivor && event["earnerIndex"] == survivor:
			p.survivorDeath = min(p.survivorDeath, death)
		}
	}
	return p
}

func (p GuaranteedPayment) RecipientAge(householdAge float64) float64 {
	return householdAge + p.ageOffset
}

// Fraction applies a survivor election only to a pension already in payment.
func (p GuaranteedPayment) Fraction(householdAge, startAge float64) float64 {
	if !p.assigned || householdAge+1e-9 < p.ownerDeath {
		return 1
	}
	if householdAge+1e-9 >= p.survivorDeath || p.RecipientAge(p.ownerDeath) <= startAge+1e-9 {
		return 0
	}
	return p.survivorFraction
}

// BenefitWindows takes the normalized household input, which resolved each
// multi-earner benefit to an earner index during validation.
func BenefitWindows(plan map[string]any) []BenefitWindow {
	entries, _ := plan["socialSecurity"].([]any)
	earners, _ := plan["earners"].([]any)
	events, _ := plan["lifeEvents"].([]any)
	oldest, _ := plan["age"].(float64)
	if len(earners) > 0 {
		oldest = 0
	}
	for _, e := range earners {
		oldest = max(oldest, e.(map[string]any)["age"].(float64))
	}
	windows := make([]BenefitWindow, len(entries))
	for i, item := range entries {
		b := item.(map[string]any)
		w := BenefitWindow{Start: b["startAge"].(float64), End: math.Inf(1)}
		index, hasOwner := b["earnerIndex"].(float64)
		if hasOwner {
			earner := earners[int(index)].(map[string]any)
			w.Start += oldest - earner["age"].(float64)
		}
		if hasOwner || len(earners) == 0 {
			for _, item := range events {
				event := item.(map[string]any)
				if event["type"] == "earner_death" && event["earnerIndex"] == index {
					w.End = min(w.End, oldest+event["year"].(float64))
				}
			}
		}
		windows[i] = w
	}
	return windows
}
