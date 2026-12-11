package planning

import "time"

// SocialSecurityForecastInputs contains the selected pair's Plan fields on a
// common monthly age clock. Unavailable exports omit all three Plan arrays.
type SocialSecurityForecastInputs struct {
	Status         string           `json:"status"`
	Reason         string           `json:"reason,omitempty"`
	OriginMonth    string           `json:"originMonth,omitempty"`
	Earners        []Earner         `json:"earners,omitzero"`
	SocialSecurity []SocialSecurity `json:"socialSecurity,omitzero"`
	LifeEvents     []LifeEvent      `json:"lifeEvents,omitzero"`
}

func exportSocialSecurityForecast(workers []claimWorker, originMonth int, periods []SocialSecurityClaimingPeriod) *SocialSecurityForecastInputs {
	unavailable := &SocialSecurityForecastInputs{Status: "unavailable", Reason: "schedule_not_representable"}
	fragment := &SocialSecurityForecastInputs{Status: "available", OriginMonth: claimMonthName(originMonth), SocialSecurity: []SocialSecurity{}}
	names := [2]string{"A", "B"}
	for i, worker := range workers {
		openingAge := float64(originMonth-worker.ageOrigin) / 12
		if openingAge < 0 || openingAge > 120 {
			return unavailable
		}
		fragment.Earners = append(fragment.Earners, Earner{
			Name: &names[i], Age: openingAge, RetirementAge: new(openingAge),
			AnnualSalary: new(USD), WorkStatus: new(EarnersWorkStatusKindNotWorking),
		})
	}
	first, last := 0, -1
	if len(workers) == 2 {
		last = 1
		if workers[1].death < workers[0].death {
			first, last = 1, 0
		}
	}
	deathOrder := []int{first}
	if last >= 0 {
		deathOrder = append(deathOrder, last)
	}
	for _, i := range deathOrder {
		if workers[i].death < originMonth {
			return unavailable
		}
		fragment.LifeEvents = append(fragment.LifeEvents, LifeEvent{
			Type: LifeEventsTypeKindEarnerDeath, EarnerIndex: float64(i),
			Year:       float64(workers[i].death-originMonth) / 12,
			Parameters: &LifeEventParameters{SurvivorSpendingFactor: new(1.)},
		})
	}

	// Plan adds each living recipient's active entries, then applies the
	// survivor floor. Entries persist until that recipient dies.
	var active, floor [2]int64
	for _, period := range periods {
		start, _ := time.Parse("2006-01", period.StartMonth)
		month := claimMonthIndex(start)
		var householdCents int64
		for i, recipient := range period.Recipients {
			if month >= workers[i].death {
				continue
			}
			startAge := float64(month-workers[i].ageOrigin) / 12
			target := recipient.Total.Cents()
			// The forecast engine cannot preserve adjacent cents beyond
			// this dollar range (internal/planwire.ProjectedCents).
			const forecastCentLimit = (1 << 46) * 100
			if target >= forecastCentLimit-householdCents {
				return unavailable
			}
			householdCents += target
			if last >= 0 && month == workers[first].death && i == last {
				if startAge < 0 || startAge > 120 {
					return unavailable
				}
				floor[i] = target
				fragment.LifeEvents[0].Parameters.SSSurvivorElection = &SurvivorElection{
					EarnerIndex: Integer(i), MonthlyEntitlement: recipient.Total, StartAge: startAge,
				}
			}
			current := max(active[i], floor[i])
			if target == current {
				continue
			}
			// Plan entries cannot decrease a payment, nor start outside
			// the Social Security startAge range in the Plan schema.
			if target < current || startAge < 60 || startAge > 75 {
				return unavailable
			}
			fragment.SocialSecurity = append(fragment.SocialSecurity, SocialSecurity{
				EarnerIndex: new(Integer(i)), StartAge: startAge, MonthlyAmount: USDFromCents(target - active[i]),
			})
			active[i] = target
		}
	}
	return fragment
}
