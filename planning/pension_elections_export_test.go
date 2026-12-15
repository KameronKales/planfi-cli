package planning

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func loadPensionBasePlan(t *testing.T) Plan {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "examples", "social-security-claiming", "base-plan.json"))
	if err != nil {
		t.Fatalf("read base-plan.json: %v", err)
	}
	var p Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("unmarshal base-plan.json: %v", err)
	}
	return p
}

func TestPensionForecastInputs_AnnuityWinnerRoundTrip(t *testing.T) {
	t.Run("single_life annuity winner replays in planning.Forecast", func(t *testing.T) {
		// Case A at (95, 95) where single_life ($2,400/mo) beats lump_sum_ira_rollover.
		req := PensionElectionRequest{
			CommencementYear: 2026,
			Primary:          PensionParticipant{BirthDate: "1961-01-15", DeathAge: 95},
			Spouse:           &PensionParticipant{BirthDate: "1963-06-10", DeathAge: 95},
			Options: []PensionAnnuityOption{
				{ID: "single_life", Label: "Single Life", MonthlyBenefit: USDFromCents(2400_00), SurvivorPctBps: 0, ColaBps: 0},
				{ID: "js_50", Label: "50% J&S", MonthlyBenefit: USDFromCents(2100_00), SurvivorPctBps: 5000, ColaBps: 0},
			},
			LumpSum:                     pensionUSDPtr(400000_00),
			AnnualReturnBps:             pensionIntPtr(500),
			DiscountRateBps:             pensionIntPtr(400),
			OtherOrdinaryIncome:         pensionUSDPtr(50000_00),
			SurvivorOtherOrdinaryIncome: pensionUSDPtr(35000_00),
		}
		res, err := ComparePensionElections(context.Background(), req)
		if err != nil {
			t.Fatalf("ComparePensionElections failed: %v", err)
		}
		if res.Baseline.BestOptionID != "single_life" {
			t.Fatalf("bestOptionId = %q, want single_life", res.Baseline.BestOptionID)
		}
		fi := res.ForecastInputs
		if fi == nil || fi.Status != "available" || fi.SelectedOptionID != "single_life" || fi.Reason != "" {
			t.Fatalf("unexpected forecastInputs header: %+v", fi)
		}
		if fi.LumpSumRolloverIRABalance != nil {
			t.Fatalf("annuity winner should omit lumpSumRolloverIraBalance, got %s", fi.LumpSumRolloverIRABalance)
		}
		if len(fi.Earners) != 2 || fi.Earners[0].Age != 65 || fi.Earners[1].Age != 63 {
			t.Fatalf("earners = %+v, want 2 earners aged 65 and 63", fi.Earners)
		}
		if fi.GuaranteedIncome == nil ||
			*fi.GuaranteedIncome.Mode != GuaranteedIncomeModeKindPension ||
			*fi.GuaranteedIncome.PensionMonthly != USDFromCents(2400_00) ||
			*fi.GuaranteedIncome.PensionStartAge != 65 ||
			*fi.GuaranteedIncome.SurvivorPct != 0 ||
			*fi.GuaranteedIncome.PensionCOLA != 0 ||
			*fi.GuaranteedIncome.EarnerIndex != 0 ||
			fi.GuaranteedIncome.SurvivorEarnerIndex != nil {
			t.Fatalf("unexpected guaranteedIncome: %+v", fi.GuaranteedIncome)
		}
		// Primary dies after 31 years (ages 65..95); spouse dies after 33 years (ages 63..95).
		if len(fi.LifeEvents) != 2 ||
			fi.LifeEvents[0].Type != LifeEventsTypeKindEarnerDeath || fi.LifeEvents[0].EarnerIndex != 0 || fi.LifeEvents[0].Year != 31 ||
			fi.LifeEvents[1].Type != LifeEventsTypeKindEarnerDeath || fi.LifeEvents[1].EarnerIndex != 1 || fi.LifeEvents[1].Year != 33 {
			t.Fatalf("lifeEvents = %+v", fi.LifeEvents)
		}

		// Merge into a Plan and run planning.Forecast across primary death (month 372 -> 373).
		p := loadPensionBasePlan(t)
		p.Years = 35
		p.Earners = fi.Earners
		p.GuaranteedIncome = fi.GuaranteedIncome
		p.LifeEvents = fi.LifeEvents
		rows, err := Forecast(context.Background(), p, 32*12)
		if err != nil {
			t.Fatalf("Forecast failed: %v", err)
		}
		// Month 1 (year 0) and month 372 (end of year 30) fund $2,400.00/mo; month 373 (after primary death) drops to $0.00.
		if got := rows[1].RetirementSpending.Funded; got != USDFromCents(2400_00) {
			t.Fatalf("month 1 funded = %s, want 2400.00", got)
		}
		if got := rows[31*12].RetirementSpending.Funded; got != USDFromCents(2400_00) {
			t.Fatalf("month 372 funded = %s, want 2400.00", got)
		}
		if got := rows[31*12+1].RetirementSpending.Funded; got != USDFromCents(0) {
			t.Fatalf("month 373 (post-death single_life) funded = %s, want 0.00", got)
		}
	})

	t.Run("J&S 50% with COLA winner replays step-down and survivor stop in planning.Forecast", func(t *testing.T) {
		// Case D where cola_js50 ($1,550.07/mo, 50% survivor, 2.5% COLA) wins:
		// Primary age 73 dies 85 (13 years), spouse age 58 dies 85 (28 years).
		req := PensionElectionRequest{
			CommencementYear: 2026,
			Primary:          PensionParticipant{BirthDate: "1953-04-01", DeathAge: 85},
			Spouse:           &PensionParticipant{BirthDate: "1968-04-01", DeathAge: 85},
			Options: []PensionAnnuityOption{
				{ID: "level_js50", MonthlyBenefit: USDFromCents(1875_07), SurvivorPctBps: 5000, ColaBps: 0},
				{ID: "cola_js50", MonthlyBenefit: USDFromCents(1550_07), SurvivorPctBps: 5000, ColaBps: 250},
			},
			LumpSum:                     pensionUSDPtr(250000_03),
			DiscountRateBps:             pensionIntPtr(400),
			OtherOrdinaryIncome:         pensionUSDPtr(40000_00),
			SurvivorOtherOrdinaryIncome: pensionUSDPtr(25000_00),
		}
		res, err := ComparePensionElections(context.Background(), req)
		if err != nil {
			t.Fatalf("Case D failed: %v", err)
		}
		if res.Baseline.BestOptionID != "cola_js50" {
			t.Fatalf("bestOptionId = %q, want cola_js50", res.Baseline.BestOptionID)
		}
		fi := res.ForecastInputs
		if fi == nil || fi.Status != "available" || fi.SelectedOptionID != "cola_js50" {
			t.Fatalf("unexpected forecastInputs: %+v", fi)
		}
		gi := fi.GuaranteedIncome
		if gi == nil ||
			*gi.Mode != GuaranteedIncomeModeKindPension ||
			*gi.PensionMonthly != USDFromCents(1550_07) ||
			*gi.PensionStartAge != 73 ||
			*gi.SurvivorPct != 0.5 ||
			*gi.PensionCOLA != 0.025 ||
			*gi.EarnerIndex != 0 ||
			gi.SurvivorEarnerIndex == nil || *gi.SurvivorEarnerIndex != 1 {
			t.Fatalf("unexpected guaranteedIncome: %+v", gi)
		}

		p := loadPensionBasePlan(t)
		p.Years = 30
		p.Earners = fi.Earners
		p.GuaranteedIncome = fi.GuaranteedIncome
		p.LifeEvents = fi.LifeEvents
		rows, err := Forecast(context.Background(), p, 29*12)
		if err != nil {
			t.Fatalf("Forecast failed: %v", err)
		}
		// Year 0 (month 1): $1,550.07/mo.
		if got := rows[1].RetirementSpending.Funded; got != USDFromCents(1550_07) {
			t.Fatalf("month 1 funded = %s, want 1550.07", got)
		}
		// Year 13 (month 13*12+1 = 157, 2039, first survivor year): 50% of 1550.07 * 1.025^13 = $1,068.39/mo.
		if got := rows[13*12+1].RetirementSpending.Funded; got != USDFromCents(1068_39) {
			t.Fatalf("first survivor month funded = %s, want 1068.39", got)
		}
		// Month 28*12+1 = 337 (after spouse dies): $0.00.
		if got := rows[28*12+1].RetirementSpending.Funded; got != USDFromCents(0) {
			t.Fatalf("post-spouse-death month funded = %s, want 0.00", got)
		}
	})

	t.Run("spouse older and dies before primary orders lifeEvents chronologically and replays cleanly", func(t *testing.T) {
		req := PensionElectionRequest{
			CommencementYear: 2026,
			Primary:          PensionParticipant{BirthDate: "1966-01-15", DeathAge: 65},  // age 60 -> 6 years
			Spouse:           &PensionParticipant{BirthDate: "1960-01-15", DeathAge: 68}, // age 66 -> 3 years
			Options: []PensionAnnuityOption{
				{ID: "js_50", MonthlyBenefit: USDFromCents(2000_00), SurvivorPctBps: 5000},
			},
		}
		res, err := ComparePensionElections(context.Background(), req)
		if err != nil {
			t.Fatalf("ComparePensionElections failed: %v", err)
		}
		fi := res.ForecastInputs
		if fi == nil || fi.Status != "available" {
			t.Fatalf("unexpected forecastInputs: %+v", fi)
		}
		// Spouse dies at year 3 before primary dies at year 6.
		if len(fi.LifeEvents) != 2 ||
			fi.LifeEvents[0].EarnerIndex != 1 || fi.LifeEvents[0].Year != 3 ||
			fi.LifeEvents[1].EarnerIndex != 0 || fi.LifeEvents[1].Year != 6 {
			t.Fatalf("expected chronological lifeEvents (spouse yr 3, primary yr 6), got %+v", fi.LifeEvents)
		}

		p := loadPensionBasePlan(t)
		p.Years = 8
		p.Earners = fi.Earners
		p.GuaranteedIncome = fi.GuaranteedIncome
		p.LifeEvents = fi.LifeEvents
		rows, err := Forecast(context.Background(), p, 7*12)
		if err != nil {
			t.Fatalf("Forecast failed: %v", err)
		}
		// Primary continues receiving full $2,000.00 even after spouse dies in year 3, until primary dies after year 6.
		if got := rows[4*12].RetirementSpending.Funded; got != USDFromCents(2000_00) {
			t.Fatalf("year 4 funded after spouse death = %s, want 2000.00", got)
		}
		if got := rows[6*12+1].RetirementSpending.Funded; got != USDFromCents(0) {
			t.Fatalf("after primary death funded = %s, want 0.00", got)
		}
	})

	t.Run("single filer annuity winner replays in planning.Forecast", func(t *testing.T) {
		req := PensionElectionRequest{
			CommencementYear: 2026,
			Primary:          PensionParticipant{BirthDate: "1961-01-15", DeathAge: 70}, // age 65 -> 6 years
			Options: []PensionAnnuityOption{
				{ID: "single_life", MonthlyBenefit: USDFromCents(2400_00)},
			},
		}
		res, err := ComparePensionElections(context.Background(), req)
		if err != nil {
			t.Fatalf("ComparePensionElections failed: %v", err)
		}
		fi := res.ForecastInputs
		if fi == nil || fi.Status != "available" || fi.SelectedOptionID != "single_life" ||
			len(fi.Earners) != 1 || len(fi.LifeEvents) != 1 ||
			fi.GuaranteedIncome == nil || fi.GuaranteedIncome.SurvivorEarnerIndex != nil {
			t.Fatalf("unexpected single-filer forecastInputs: %+v", fi)
		}
		p := loadPensionBasePlan(t)
		p.Years = 8
		p.Earners = fi.Earners
		p.GuaranteedIncome = fi.GuaranteedIncome
		p.LifeEvents = fi.LifeEvents
		rows, err := Forecast(context.Background(), p, 7*12)
		if err != nil {
			t.Fatalf("Forecast failed: %v", err)
		}
		if got := rows[6*12].RetirementSpending.Funded; got != USDFromCents(2400_00) {
			t.Fatalf("month 72 funded = %s, want 2400.00", got)
		}
		if got := rows[6*12+1].RetirementSpending.Funded; got != USDFromCents(0) {
			t.Fatalf("month 73 post-death funded = %s, want 0.00", got)
		}
	})
}

func TestPensionForecastInputs_IRARolloverWinnerRoundTrip(t *testing.T) {
	// Case A baseline (85, 93) where lump_sum_ira_rollover wins ($400,000.00).
	req := PensionElectionRequest{
		CommencementYear: 2026,
		Primary:          PensionParticipant{BirthDate: "1961-01-15", DeathAge: 85},
		Spouse:           &PensionParticipant{BirthDate: "1963-06-10", DeathAge: 93},
		Options: []PensionAnnuityOption{
			{ID: "single_life", MonthlyBenefit: USDFromCents(2400_00), SurvivorPctBps: 0},
			{ID: "js_50", MonthlyBenefit: USDFromCents(2100_00), SurvivorPctBps: 5000},
		},
		LumpSum:                     pensionUSDPtr(400000_00),
		AnnualReturnBps:             pensionIntPtr(500),
		DiscountRateBps:             pensionIntPtr(400),
		OtherOrdinaryIncome:         pensionUSDPtr(50000_00),
		SurvivorOtherOrdinaryIncome: pensionUSDPtr(35000_00),
	}
	res, err := ComparePensionElections(context.Background(), req)
	if err != nil {
		t.Fatalf("ComparePensionElections failed: %v", err)
	}
	if res.Baseline.BestOptionID != PensionOptionIDLumpSumIRARollover {
		t.Fatalf("bestOptionId = %q, want lump_sum_ira_rollover", res.Baseline.BestOptionID)
	}
	fi := res.ForecastInputs
	if fi == nil || fi.Status != "available" || fi.SelectedOptionID != PensionOptionIDLumpSumIRARollover {
		t.Fatalf("unexpected forecastInputs: %+v", fi)
	}
	if fi.GuaranteedIncome != nil {
		t.Fatalf("IRA winner should omit guaranteedIncome, got %+v", fi.GuaranteedIncome)
	}
	if fi.LumpSumRolloverIRABalance == nil || *fi.LumpSumRolloverIRABalance != USDFromCents(400000_00) {
		t.Fatalf("lumpSumRolloverIraBalance = %v, want 400000.00", fi.LumpSumRolloverIRABalance)
	}
	if len(fi.Earners) != 2 || len(fi.LifeEvents) != 2 {
		t.Fatalf("expected 2 earners and 2 lifeEvents, got %d and %d", len(fi.Earners), len(fi.LifeEvents))
	}

	// Merge into Plan (placing rolled-over lump sum into Traditional balance) and run Forecast.
	p := loadPensionBasePlan(t)
	p.Years = 10
	p.Earners = fi.Earners
	p.LifeEvents = fi.LifeEvents
	p.Stocks.InitialValue = *fi.LumpSumRolloverIRABalance
	p.AccountBalances = &AccountBalances{Traditional: fi.LumpSumRolloverIRABalance}
	rows, err := Forecast(context.Background(), p, 12)
	if err != nil {
		t.Fatalf("Forecast with IRA rollover handoff failed: %v", err)
	}
	if rows[0].NetWorth != USDFromCents(400000_00) {
		t.Fatalf("opening net worth = %s, want 400000.00", rows[0].NetWorth)
	}
}

func TestPensionForecastInputs_UnavailableAndUnsupported(t *testing.T) {
	t.Run("taxable cash-out winner returns status unavailable with explicit reason", func(t *testing.T) {
		// 1-year horizon with high terminalPretaxTaxRateBps (50%) and small annuity so
		// direct taxable cash-out (low marginal tax on $50k) beats both annuity and IRA rollover.
		req := PensionElectionRequest{
			CommencementYear:         2026,
			Primary:                  PensionParticipant{BirthDate: "1961-01-15", DeathAge: 65},
			Options:                  []PensionAnnuityOption{{ID: "single_life", MonthlyBenefit: USDFromCents(500_00)}},
			LumpSum:                  pensionUSDPtr(50000_00),
			IncludeTaxableCashOut:    true,
			AnnualReturnBps:          pensionIntPtr(0),
			DiscountRateBps:          pensionIntPtr(400),
			TerminalPretaxTaxRateBps: pensionIntPtr(5000),
			OtherOrdinaryIncome:      pensionUSDPtr(0),
		}
		res, err := ComparePensionElections(context.Background(), req)
		if err != nil {
			t.Fatalf("ComparePensionElections failed: %v", err)
		}
		if res.Baseline.BestOptionID != PensionOptionIDLumpSumTaxableCashOut {
			t.Fatalf("bestOptionId = %q, want lump_sum_taxable_cashout", res.Baseline.BestOptionID)
		}
		fi := res.ForecastInputs
		if fi == nil || fi.Status != "unavailable" ||
			fi.Reason != "taxable_cashout_not_representable" ||
			fi.SelectedOptionID != PensionOptionIDLumpSumTaxableCashOut ||
			fi.Earners != nil || fi.GuaranteedIncome != nil ||
			fi.LumpSumRolloverIRABalance != nil || fi.LifeEvents != nil {
			t.Fatalf("unexpected unavailable forecastInputs: %+v", fi)
		}

		// Verify omitted Plan arrays/fields in serialized JSON.
		raw, err := json.Marshal(fi)
		if err != nil {
			t.Fatalf("marshal forecastInputs: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("unmarshal forecastInputs: %v", err)
		}
		for _, forbidden := range []string{"earners", "guaranteedIncome", "lumpSumRolloverIraBalance", "lifeEvents"} {
			if _, exists := m[forbidden]; exists {
				t.Fatalf("unavailable forecastInputs should omit %q, got %s", forbidden, raw)
			}
		}
	})

	t.Run("unsupported specialCircumstances omits forecastInputs", func(t *testing.T) {
		req := PensionElectionRequest{
			CommencementYear:     2026,
			Primary:              PensionParticipant{BirthDate: "1961-01-15", DeathAge: 85},
			Options:              []PensionAnnuityOption{{ID: "single_life", MonthlyBenefit: USDFromCents(2000_00)}},
			SpecialCircumstances: []string{"pop_up_provision"},
		}
		res, err := ComparePensionElections(context.Background(), req)
		if err != nil {
			t.Fatalf("ComparePensionElections failed: %v", err)
		}
		if res.Status != "unsupported" || res.ForecastInputs != nil {
			t.Fatalf("expected status=unsupported and nil forecastInputs, got status=%q fi=%+v", res.Status, res.ForecastInputs)
		}
	})

	t.Run("amount exceeding float64 cent precision returns status unavailable", func(t *testing.T) {
		resolved := pensionResolvedRequest{
			primaryCommencementAge:  65,
			primaryBaselineDeathAge: 85,
			options: []PensionAnnuityOption{
				{ID: "huge", MonthlyBenefit: USDFromCents(pensionForecastCentLimit / 12)},
			},
		}
		baseline := PensionLongevityCell{
			BestOptionID: "huge",
			Options: []PensionOptionOutcome{
				{OptionID: "huge", Kind: PensionOptionKindAnnuity},
			},
		}
		fi := exportPensionForecastInputs(resolved, baseline)
		if fi.Status != "unavailable" || fi.Reason != "amount_exceeds_forecast_precision" {
			t.Fatalf("expected unavailable amount_exceeds_forecast_precision, got %+v", fi)
		}
	})
}
