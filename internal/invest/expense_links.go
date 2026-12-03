package invest

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func resolveBudgetExpenses(tx storage.Reader, s *storage.Scenario) error {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(s.Input, &doc); err != nil {
		return err
	}
	if doc["budgetExpenseLinks"] == nil {
		return nil
	}
	var links struct {
		FirstMonth string                   `json:"firstMonth"`
		Entries    []budget.ExpenseElection `json:"entries"`
	}
	if err := json.Unmarshal(doc["budgetExpenseLinks"], &links); err != nil {
		return err
	}
	if cash := EffectiveBudgetCash(s.Input); cash != nil {
		day, err := time.Parse(time.DateOnly, cash.AsOf)
		if err != nil {
			return err
		}
		if cash.Kind != "opening" {
			day = day.AddDate(0, 0, 1)
		}
		if day.Format(time.DateOnly) != links.FirstMonth+"-01" {
			return fmt.Errorf("%w: budgetExpenseLinks.firstMonth must start immediately after the selected Budget close or on its opening date (%s)", budget.ErrExpenseSource, day.Format(time.DateOnly))
		}
	}
	p, err := budget.Records(context.Background(), tx)
	if err != nil {
		return err
	}
	frozen := struct {
		FirstMonth string                 `json:"firstMonth"`
		Bills      []budget.ExpenseSource `json:"bills"`
	}{FirstMonth: links.FirstMonth}
	for _, entry := range links.Entries {
		source, err := p.ExpenseSource(entry)
		if err != nil {
			return err
		}
		frozen.Bills = append(frozen.Bills, source)
	}
	delete(doc, "budgetExpenseLinks")
	doc["budgetExpenseSchedule"], err = json.Marshal(frozen)
	if err != nil {
		return err
	}
	s.Input, err = json.Marshal(doc)
	return err
}
