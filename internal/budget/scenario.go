package budget

import (
	"context"
	"errors"
	"slices"
)

type ScenarioChange struct {
	ID     string `json:"id,omitempty" jsonschema:"Existing schedule to modify for this calculation only."`
	Start  string `json:"start_date,omitempty" jsonschema:"Replacement first occurrence for an existing schedule."`
	Amount *int64 `json:"amount_cents,omitempty" jsonschema:"Replacement amount per occurrence for the existing schedule."`
	Add    *Entry `json:"add_entry,omitempty" jsonschema:"New hypothetical income or expense. Use a unique ID. Supply this alone."`
}
type scenarioInput struct {
	From    string           `json:"from_month" jsonschema:"First month-end to compare, YYYY-MM."`
	Through string           `json:"through_month" jsonschema:"Last month-end to compare, YYYY-MM."`
	Changes []ScenarioChange `json:"changes"`
}
type ScenarioMonth struct {
	Month              string `json:"month"`
	Baseline           int64  `json:"baseline_cash_after_bills_cents"`
	Scenario           int64  `json:"scenario_cash_after_bills_cents"`
	Delta              int64  `json:"difference_cents"`
	BaselineUnassigned int64  `json:"baseline_after_card_commitments_cents"`
	ScenarioUnassigned int64  `json:"scenario_after_card_commitments_cents"`
}
type ScenarioReport struct {
	Months []ScenarioMonth `json:"months"`
	Lowest ScenarioMonth   `json:"lowest_scenario_month_end"`
}

func scenarioPlan(p Plan, changes []ScenarioChange) (Plan, error) {
	if len(changes) == 0 || len(changes) > 100 {
		return Plan{}, errors.New("provide between 1 and 100 hypothetical changes")
	}
	p.Entries = slices.Clone(p.Entries)
	seen := map[string]bool{}
	for _, c := range changes {
		id := c.ID
		if c.Add != nil {
			if c.ID != "" || c.Amount != nil || c.Start != "" {
				return Plan{}, errors.New("supply add_entry alone")
			}
			id = c.Add.ID
		}
		if seen[id] {
			return Plan{}, errors.New("combine changes to the same schedule in one item")
		}
		seen[id] = true
		i := slices.IndexFunc(p.Entries, func(e SavedEntry) bool { return e.ID == id })
		var e Entry
		if c.Add != nil {
			if i >= 0 {
				return Plan{}, errors.New("hypothetical entry ID already exists")
			}
			e = *c.Add
		} else {
			if i < 0 || p.Entries[i].Statement != nil {
				return Plan{}, errors.New("choose an existing income or bill schedule")
			}
			if c.Start == "" && c.Amount == nil {
				return Plan{}, errors.New("provide start_date or amount_cents")
			}
			e = p.Entries[i].Entry
			if c.Start != "" {
				e.Start = c.Start
			}
			if c.Amount != nil {
				e.Amount = *c.Amount
			}
		}
		if err := e.validate(); err != nil {
			return Plan{}, err
		}
		if e.CardID != "" && !slices.ContainsFunc(p.Cards, func(card SavedCard) bool { return card.ID == e.CardID }) {
			return Plan{}, errors.New("unknown card_id")
		}
		if i >= 0 {
			p.Entries[i].Entry = e
		} else {
			p.Entries = append(p.Entries, SavedEntry{Entry: e})
		}
	}
	return p, nil
}

func simulateCash(p Plan, i scenarioInput) (ScenarioReport, error) {
	from, err := date(i.From + "-01")
	if err != nil {
		return ScenarioReport{}, err
	}
	last, err := date(i.Through + "-01")
	if err != nil || last.Before(from) {
		return ScenarioReport{}, errors.New("through_month must be a valid month on or after from_month")
	}
	if p.Balance == nil || len(p.Balance.Date) != 10 || i.From < p.Balance.Date[:7] {
		return ScenarioReport{}, errors.New("requested months require an opening cash balance covering the period")
	}
	preview, err := scenarioPlan(p, i.Changes)
	if err != nil {
		return ScenarioReport{}, err
	}
	end := last.AddDate(0, 1, -1)
	var projections [2]Forecast
	for n, plan := range []Plan{p, preview} {
		projections[n], err = forecast(plan, end)
		if err != nil {
			return ScenarioReport{}, err
		}
	}
	base, changed := projections[0], projections[1]
	var out ScenarioReport
	for n, m := range changed.Months {
		if m.Month < from.Format("2006-01") {
			continue
		}
		b := base.Months[n]
		row := ScenarioMonth{m.Month, b.Closing, m.Closing, m.Closing - b.Closing, b.Unassigned, m.Unassigned}
		if len(out.Months) == 0 || row.Scenario < out.Lowest.Scenario {
			out.Lowest = row
		}
		out.Months = append(out.Months, row)
	}
	return out, nil
}

func (s budgetService) whatIf(ctx context.Context, i scenarioInput) (ScenarioReport, error) {
	p, err := s.load(ctx)
	if err != nil {
		return ScenarioReport{}, err
	}
	return simulateCash(p, i)
}
