package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// HouseholdReviewRequest selects an optional review date (defaulting to today)
// and optional scenario ID (resolving active "default" or sole active scenario).
type HouseholdReviewRequest struct {
	AsOf     string `json:"asOf,omitempty"`
	Scenario string `json:"scenario,omitempty"`
}

func (q *HouseholdReviewRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf     *string `json:"asOf,omitempty"`
		Scenario *string `json:"scenario,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf := ""
	if wire.AsOf != nil {
		if strings.TrimSpace(*wire.AsOf) == "" {
			return contractjson.At("asOf", errors.New("supply asOf as YYYY-MM-DD from 1900 through 2199"))
		}
		asOf = *wire.AsOf
	}
	scenario := ""
	if wire.Scenario != nil {
		if err := validScenarioID(*wire.Scenario); err != nil {
			return contractjson.At("scenario", err)
		}
		scenario = *wire.Scenario
	}
	*q = HouseholdReviewRequest{
		AsOf:     asOf,
		Scenario: scenario,
	}
	return nil
}

// UpcomingBill is one scheduled expense posting due within the review window.
type UpcomingBill struct {
	Date   string `json:"date"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Amount USD    `json:"amount"`
}

// UpcomingBillsSummary aggregates scheduled expense postings in [From, Through].
type UpcomingBillsSummary struct {
	From    string         `json:"from"`
	Through string         `json:"through"`
	Count   int            `json:"count"`
	Total   USD            `json:"total"`
	Bills   []UpcomingBill `json:"bills"`
}

// HouseholdReviewResult combines a dated Invest review, current-month BudgetMonth,
// and 30-day upcoming scheduled bills summary from one read-only snapshot.
type HouseholdReviewResult struct {
	AsOf           string               `json:"asOf"`
	SnapshotDigest string               `json:"snapshotDigest"`
	Review         Review               `json:"review"`
	BudgetMonth    BudgetMonth          `json:"budgetMonth"`
	UpcomingBills  UpcomingBillsSummary `json:"upcomingBills"`
}

// HouseholdReview evaluates a dated scenario review, current-month budget
// overview, and 30-day upcoming scheduled bills inside one read-only snapshot
// transaction.
func (h *Household) HouseholdReview(ctx context.Context, req HouseholdReviewRequest) (HouseholdReviewResult, error) {
	var empty HouseholdReviewResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	asOf := req.AsOf
	if asOf == "" {
		asOf = time.Now().Format(time.DateOnly)
	}
	asOfDate, err := time.Parse(time.DateOnly, asOf)
	if err != nil || asOfDate.Year() < 1900 || asOfDate.Year() > 2199 {
		return empty, contractjson.At("asOf", errors.New("supply asOf as YYYY-MM-DD from 1900 through 2199"))
	}
	if req.Scenario != "" {
		if err := validScenarioID(req.Scenario); err != nil {
			return empty, contractjson.At("scenario", err)
		}
	}

	month := asOf[:7]
	throughDate := asOfDate.AddDate(0, 0, 30)
	throughDateStr := throughDate.Format(time.DateOnly)
	throughMonth := throughDate.Format("2006-01")

	return transaction(ctx, h.db.View, func(tx household.Reader) (HouseholdReviewResult, error) {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		state, err := stateSummaryTx(tx)
		if err != nil {
			return empty, err
		}
		scenarioID, err := resolveReviewScenario(tx, req.Scenario)
		if err != nil {
			return empty, err
		}
		rev, err := reviewTx(tx, h.path, scenarioID, asOf)
		if err != nil {
			return empty, err
		}
		if rev.Warnings == nil {
			rev.Warnings = []string{}
		}
		bm, err := monthlyBudget(ctx, tx, month)
		if err != nil {
			return empty, err
		}
		budgetPlan, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		cal, err := calendarFor(ctx, budgetPlan, month, throughMonth, USD{})
		if err != nil {
			return empty, err
		}
		bills := []UpcomingBill{}
		var total USD
		for _, day := range cal.Days {
			if day.Date < asOf || day.Date > throughDateStr {
				continue
			}
			for _, p := range day.Postings {
				if p.Kind != string(Expense) || strings.HasPrefix(p.ID, "@bank/") {
					continue
				}
				bills = append(bills, UpcomingBill{
					Date:   day.Date,
					ID:     p.ID,
					Name:   p.Name,
					Amount: p.Amount,
				})
				total, err = addMoney(total, p.Amount)
				if err != nil {
					return empty, err
				}
			}
		}
		return HouseholdReviewResult{
			AsOf:           asOf,
			SnapshotDigest: state.Digest,
			Review:         rev,
			BudgetMonth:    bm,
			UpcomingBills: UpcomingBillsSummary{
				From:    asOf,
				Through: throughDateStr,
				Count:   len(bills),
				Total:   total,
				Bills:   bills,
			},
		}, nil
	})
}

func resolveReviewScenario(tx household.Reader, scenarioID string) (string, error) {
	if scenarioID != "" {
		return scenarioID, nil
	}
	headers, err := storage.ScenarioHeaders(tx, false)
	if err != nil {
		return "", err
	}
	if len(headers) == 0 {
		return "", fmt.Errorf("no active scenario found: %w", ErrScenarioNotFound)
	}
	activeIDs := make([]string, 0, len(headers))
	for _, h := range headers {
		if h.ID == "default" {
			return "default", nil
		}
		activeIDs = append(activeIDs, h.ID)
	}
	if len(activeIDs) == 1 {
		return activeIDs[0], nil
	}
	slices.Sort(activeIDs)
	return "", contractjson.At("scenario", fmt.Errorf("multiple active scenarios (%s); specify scenario", strings.Join(activeIDs, ", ")))
}
