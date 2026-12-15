package planning

// pensionForecastCentLimit matches internal/planwire.ProjectedCents and
// social_security_export.go so exported USD values remain lossless as float64
// dollars inside Plan.
const pensionForecastCentLimit = (1 << 46) * 100

// exportPensionForecastInputs builds Plan-ready handoff fields for the
// baseline longevity cell's winning pension election (guaranteedIncome for an
// annuity winner, lumpSumRolloverIraBalance for a Traditional IRA rollover
// winner, or status "unavailable" with an explicit reason when the winning
// election cannot be represented directly in Plan).
func exportPensionForecastInputs(resolved pensionResolvedRequest, baseline PensionLongevityCell) *PensionForecastInputs {
	selectedID := baseline.BestOptionID
	unavailable := func(reason string) *PensionForecastInputs {
		return &PensionForecastInputs{
			Status:           "unavailable",
			Reason:           reason,
			SelectedOptionID: selectedID,
		}
	}

	var selected *PensionOptionOutcome
	for i := range baseline.Options {
		if baseline.Options[i].OptionID == selectedID {
			selected = &baseline.Options[i]
			break
		}
	}
	if selected == nil {
		return unavailable("selected_option_not_found")
	}

	switch selected.Kind {
	case PensionOptionKindAnnuity:
		var opt *PensionAnnuityOption
		for i := range resolved.options {
			if resolved.options[i].ID == selectedID {
				opt = &resolved.options[i]
				break
			}
		}
		if opt == nil {
			return unavailable("selected_option_not_found")
		}
		if opt.MonthlyBenefit.Cents() <= 0 || opt.MonthlyBenefit.Cents() >= pensionForecastCentLimit/12 {
			return unavailable("amount_exceeds_forecast_precision")
		}
		if resolved.primaryCommencementAge < pensionMinPrimaryAge || resolved.primaryCommencementAge > pensionMaxPrimaryAge {
			return unavailable("pension_start_age_out_of_range")
		}
		earners, lifeEvents, ok := buildPensionForecastHousehold(resolved)
		if !ok {
			return unavailable("household_not_representable")
		}

		mode := GuaranteedIncomeModeKindPension
		monthly := opt.MonthlyBenefit
		startAge := Integer(resolved.primaryCommencementAge)
		survPct := float64(opt.SurvivorPctBps) / 10000.0
		cola := float64(opt.ColaBps) / 10000.0
		earnerIdx := Integer(0)
		gi := &GuaranteedIncome{
			Mode:            &mode,
			PensionMonthly:  &monthly,
			PensionStartAge: &startAge,
			SurvivorPct:     &survPct,
			PensionCOLA:     &cola,
			EarnerIndex:     &earnerIdx,
		}
		if resolved.hasSpouse && opt.SurvivorPctBps > 0 {
			survIdx := Integer(1)
			gi.SurvivorEarnerIndex = &survIdx
		}
		return &PensionForecastInputs{
			Status:           "available",
			SelectedOptionID: selectedID,
			Earners:          earners,
			GuaranteedIncome: gi,
			LifeEvents:       lifeEvents,
		}

	case PensionOptionKindLumpSumIRARollover:
		if resolved.lumpSumCents == nil || *resolved.lumpSumCents <= 0 {
			return unavailable("lump_sum_missing")
		}
		if *resolved.lumpSumCents >= pensionForecastCentLimit {
			return unavailable("amount_exceeds_forecast_precision")
		}
		earners, lifeEvents, ok := buildPensionForecastHousehold(resolved)
		if !ok {
			return unavailable("household_not_representable")
		}
		iraBal := USDFromCents(*resolved.lumpSumCents)
		return &PensionForecastInputs{
			Status:                    "available",
			SelectedOptionID:          selectedID,
			Earners:                   earners,
			LumpSumRolloverIRABalance: &iraBal,
			LifeEvents:                lifeEvents,
		}

	case PensionOptionKindLumpSumTaxableCashOut:
		return unavailable("taxable_cashout_not_representable")

	default:
		return unavailable("option_not_representable")
	}
}

func buildPensionForecastHousehold(resolved pensionResolvedRequest) ([]Earner, []LifeEvent, bool) {
	pAge := float64(resolved.primaryCommencementAge)
	if pAge < 0 || pAge > pensionMaxDeathAge {
		return nil, nil, false
	}
	pYears := resolved.primaryBaselineDeathAge - resolved.primaryCommencementAge + 1
	if pYears < 1 {
		return nil, nil, false
	}

	primaryName := "Primary"
	earners := []Earner{
		{
			Name:          &primaryName,
			Age:           pAge,
			RetirementAge: new(pAge),
			AnnualSalary:  new(USD),
			WorkStatus:    new(EarnersWorkStatusKindNotWorking),
		},
	}
	primaryDeath := LifeEvent{
		Type:        LifeEventsTypeKindEarnerDeath,
		EarnerIndex: 0,
		Year:        float64(pYears),
		Parameters:  &LifeEventParameters{SurvivorSpendingFactor: new(1.0)},
	}

	if !resolved.hasSpouse {
		return earners, []LifeEvent{primaryDeath}, true
	}

	sAge := float64(resolved.spouseCommencementAge)
	if sAge < 0 || sAge > pensionMaxDeathAge {
		return nil, nil, false
	}
	sYears := resolved.spouseBaselineDeathAge - resolved.spouseCommencementAge + 1
	if sYears < 1 {
		return nil, nil, false
	}

	spouseName := "Spouse"
	earners = append(earners, Earner{
		Name:          &spouseName,
		Age:           sAge,
		RetirementAge: new(sAge),
		AnnualSalary:  new(USD),
		WorkStatus:    new(EarnersWorkStatusKindNotWorking),
	})
	spouseDeath := LifeEvent{
		Type:        LifeEventsTypeKindEarnerDeath,
		EarnerIndex: 1,
		Year:        float64(sYears),
		Parameters:  &LifeEventParameters{SurvivorSpendingFactor: new(1.0)},
	}

	lifeEvents := []LifeEvent{primaryDeath, spouseDeath}
	if sYears < pYears {
		lifeEvents = []LifeEvent{spouseDeath, primaryDeath}
	}
	return earners, lifeEvents, true
}
