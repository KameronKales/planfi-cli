package planning

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

// ErrRevisionConflict means a Budget write used a stale revision or tried to create an existing record.
var ErrRevisionConflict = budget.ErrRevisionConflict

// ErrScenarioNotFound is returned by Review when the selected scenario is missing.
var ErrScenarioNotFound = sql.ErrNoRows

// Household is a local SQLite household. Use one explicit path per household.
type Household struct {
	db   *sql.DB
	path string
}

// Open opens or creates a household and applies PlanFi schema migrations.
func Open(ctx context.Context, path string) (*Household, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("supply a household database path")
	}
	db, err := storage.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	return &Household{db: db, path: path}, nil
}

// Close releases this household's database connections.
func (h *Household) Close() error { return h.db.Close() }

func transaction[T any](ctx context.Context, db *sql.DB, fn func(*sql.Tx) (T, error)) (T, error) {
	var zero T
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	v, err := fn(tx)
	if err != nil {
		return zero, err
	}
	if err = tx.Commit(); err != nil {
		return zero, err
	}
	return v, nil
}

// CreateScenario saves a new baseline. Reusing an existing ID returns an error.
func (h *Household) CreateScenario(ctx context.Context, id string, plan Plan) error {
	raw, err := plan.Document()
	if err != nil {
		return err
	}
	return h.CreateScenarioDocument(ctx, id, raw)
}

// CreateScenarioDocument preserves additional fields from a full PlanFi plan.
func (h *Household) CreateScenarioDocument(ctx context.Context, id string, plan json.RawMessage) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("scenario ID is required")
	}
	if _, err := validation.Parse("NetWorthInputSchema", plan); err != nil {
		return err
	}
	_, err := transaction(ctx, h.db, func(tx *sql.Tx) (struct{}, error) {
		return struct{}{}, storage.Write(tx, storage.Scenario{ID: id, Input: plan}, id)
	})
	return err
}

// SetOpeningCash sets cash before the date's scheduled postings. Pass an empty
// revision to create, or the last returned revision to replace an existing balance.
func (h *Household) SetOpeningCash(ctx context.Context, date string, amount USD, revision string) (string, error) {
	return transaction(ctx, h.db, func(tx *sql.Tx) (string, error) {
		return budget.OpeningCash(ctx, tx, budget.Balance{Date: date, Cents: amount.Cents()}, revision)
	})
}

// EntryKind distinguishes inflows from outflows. Amounts are positive for both.
type EntryKind string

const (
	Income  EntryKind = "income"
	Expense EntryKind = "expense"
)

type Frequency string

const (
	Once        Frequency = "once"
	Monthly     Frequency = "monthly"
	Biweekly    Frequency = "biweekly"
	Semimonthly Frequency = "semimonthly"
)

// Entry is a dated income or expense.
type Entry struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Kind            EntryKind `json:"kind"`
	Frequency       Frequency `json:"frequency"`
	StartDate       string    `json:"startDate"`
	EndDate         string    `json:"endDate,omitempty"`
	Category        string    `json:"category,omitempty"`
	CardID          string    `json:"cardId,omitempty"`
	PreviousWeekday bool      `json:"previousWeekday,omitempty"`
	Amount          USD       `json:"amount"`
	PayDays         []int     `json:"payDays,omitempty"`
}

func (e *Entry) UnmarshalJSON(b []byte) error {
	type fields Entry
	return contractjson.Object(b, (*fields)(e))
}

// SaveEntry creates or revises a schedule. Supply its returned revision when editing it.
func (h *Household) SaveEntry(ctx context.Context, e Entry, revision string) (string, error) {
	return transaction(ctx, h.db, func(tx *sql.Tx) (string, error) {
		return budget.WriteEntry(ctx, tx, budget.Entry{
			ID: e.ID, Name: e.Name, Kind: string(e.Kind), Frequency: string(e.Frequency),
			Start: e.StartDate, End: e.EndDate, Amount: e.Amount.Cents(), PayDays: e.PayDays,
			Category: e.Category, CardID: e.CardID, PreviousWeekday: e.PreviousWeekday,
		}, revision)
	})
}

// BudgetMonth separates known cash flow from balances that require opening cash evidence.
type BudgetMonth struct {
	Month     string  `json:"month"`
	Opening   Balance `json:"opening"`
	Closing   Balance `json:"closing"`
	Income    USD     `json:"income"`
	Expenses  USD     `json:"expenses"`
	NetChange USD     `json:"netChange"`
}

// MonthlyBudget returns the calendar month's projected or reconciled balances and cash flow.
func (h *Household) MonthlyBudget(ctx context.Context, month string) (BudgetMonth, error) {
	if _, err := time.Parse("2006-01", month); err != nil {
		return BudgetMonth{}, errors.New("month must be YYYY-MM")
	}
	return transaction(ctx, h.db, func(tx *sql.Tx) (BudgetMonth, error) {
		m, err := budget.Overview(ctx, tx, month)
		return BudgetMonth{Month: m.Month, Opening: observed(m.Opening), Closing: observed(m.Closing), Income: USDFromCents(m.Income), Expenses: USDFromCents(m.Expenses), NetChange: USDFromCents(m.Net)}, err
	})
}

// Review is a dated preview. CashSource describes the observation or assumption used.
type Review struct {
	Scenario       string   `json:"scenario"`
	AsOf           string   `json:"asOf"`
	CashSource     string   `json:"cashSource"`
	EngineVersion  string   `json:"engineVersion"`
	NetWorth       USD      `json:"netWorth"`
	LiquidNetWorth USD      `json:"liquidNetWorth"`
	Cash           USD      `json:"cash"`
	Stocks         USD      `json:"stocks"`
	Warnings       []string `json:"warnings"`
}

// Review previews a saved scenario on a date through today, including its linked
// Budget cash if applicable. It does not save a snapshot or contact a vendor.
func (h *Household) Review(ctx context.Context, scenario, asOf string) (Review, error) {
	if strings.TrimSpace(scenario) == "" {
		return Review{}, errors.New("scenario is required")
	}
	return transaction(ctx, h.db, func(tx *sql.Tx) (Review, error) {
		r, err := invest.PreviewReview(tx, h.path, scenario, asOf, engine.Version())
		if err != nil {
			return Review{}, err
		}
		values := make(map[string]*float64, len(r.Balances))
		for key, value := range r.Balances {
			values[key] = &value
		}
		b, err := balances(values, 0)
		if err != nil {
			return Review{}, err
		}
		stocks, err := rowMoney(values, "stockValue")
		if err != nil {
			return Review{}, err
		}
		return Review{Scenario: r.Scenario, AsOf: r.AsOf, CashSource: r.CashSource, EngineVersion: r.EngineVersion, NetWorth: b.NetWorth, LiquidNetWorth: b.LiquidNetWorth, Cash: b.Cash, Stocks: stocks, Warnings: r.Warnings}, nil
	})
}

// Forecast projects a saved scenario using the household's current local prices,
// return-history edition and any linked Budget balance. The inputs are read together.
func (h *Household) Forecast(ctx context.Context, scenario string, months int) ([]MonthBalance, error) {
	if strings.TrimSpace(scenario) == "" {
		return nil, errors.New("scenario is required")
	}
	if err := validateMonths(months); err != nil {
		return nil, err
	}
	type inputs struct {
		plan    json.RawMessage
		history engine.History
	}
	snapshot, err := transaction(ctx, h.db, func(tx *sql.Tx) (inputs, error) {
		plan, history, err := invest.ScenarioInputs(tx, h.path, scenario)
		return inputs{plan, history}, err
	})
	if err != nil {
		return nil, err
	}
	return project(ctx, snapshot.plan, months, snapshot.history)
}
