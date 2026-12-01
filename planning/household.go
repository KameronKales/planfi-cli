package planning

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// ErrScenarioExists identifies an attempt to create an existing scenario.
var ErrScenarioExists = storage.ErrScenarioExists

// ErrRevisionConflict means a Budget write used a stale revision or tried to create an existing record.
var ErrRevisionConflict = budget.ErrRevisionConflict

// ErrScenarioNotFound is returned by Review when the selected scenario is missing.
var ErrScenarioNotFound = household.ErrNotFound

// Household runs financial operations against one transactional store.
type Household struct {
	db   household.Store
	path string
}

// Open opens or creates a household and applies PlanFi schema migrations.
func Open(ctx context.Context, path string) (*Household, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("supply a household file path or store URL")
	}
	db, err := storage.OpenStore(ctx, path)
	if err != nil {
		return nil, err
	}
	return &Household{db: db, path: storage.Display(path)}, nil
}

// Close releases this household's database connections.
func (h *Household) Close() error { return h.db.Close() }

// WithStore attaches a caller-supplied store. The household takes ownership of Close.
func WithStore(s household.Store) (*Household, error) {
	if s == nil {
		return nil, errors.New("supply a household store")
	}
	return &Household{db: s, path: "injected"}, nil
}

// RegisterStore makes an application-defined URL scheme available to Open.
func RegisterStore(scheme string, open func(context.Context, string) (household.Store, error)) error {
	return storage.Register(scheme, open)
}

func transaction[T any, Tx any](ctx context.Context, run func(context.Context, func(Tx) error) error, fn func(Tx) (T, error)) (T, error) {
	var result T
	err := run(ctx, func(tx Tx) error { var e error; result, e = fn(tx); return e })
	if err != nil {
		var zero T
		return zero, err
	}
	return result, nil
}

// CreateScenario saves a new baseline. Reusing an existing ID returns an error.
func (h *Household) CreateScenario(ctx context.Context, id string, plan Plan) error {
	raw, err := plan.engineDocument()
	if err != nil {
		return err
	}
	return h.createEngineScenario(ctx, id, raw)
}

// CreateScenarioDocument saves a scenario from the same canonical JSON used by Invest.
func (h *Household) CreateScenarioDocument(ctx context.Context, id string, plan json.RawMessage) error {
	raw, err := planwire.ToEngine(plan)
	if err != nil {
		return err
	}
	return h.createEngineScenario(ctx, id, raw)
}

func (h *Household) createEngineScenario(ctx context.Context, id string, plan json.RawMessage) error {
	if strings.TrimSpace(id) == "" {
		return contractjson.Invalid(errors.New("scenario ID is required"))
	}
	_, err := transaction(ctx, h.db.Update, func(tx household.Writer) (struct{}, error) {
		return struct{}{}, storage.Write(tx, storage.Scenario{ID: id, Input: plan}, id)
	})
	return err
}

// SetOpeningCash sets cash before the date's scheduled postings. Pass an empty
// revision to create, or the last returned revision to replace an existing balance.
func (h *Household) SetOpeningCash(ctx context.Context, date string, amount USD, revision string) (string, error) {
	return transaction(ctx, h.db.Update, func(tx household.Writer) (string, error) {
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
	return transaction(ctx, h.db.Update, func(tx household.Writer) (string, error) {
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
		return BudgetMonth{}, contractjson.Invalid(errors.New("month must be YYYY-MM"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (BudgetMonth, error) {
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
		return Review{}, contractjson.Invalid(errors.New("scenario is required"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (Review, error) {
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
	snapshot, err := h.forecastInputs(ctx, scenario, months, nil)
	if err != nil {
		return nil, err
	}
	return project(ctx, snapshot.Scenario.Input, months, snapshot.History)
}

func (h *Household) forecastInputs(ctx context.Context, scenario string, months int, evidence *invest.MarketEvidence) (invest.ForecastInputs, error) {
	if strings.TrimSpace(scenario) == "" {
		return invest.ForecastInputs{}, contractjson.Invalid(errors.New("scenario is required"))
	}
	if err := validateMonths(months); err != nil {
		return invest.ForecastInputs{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (invest.ForecastInputs, error) {
		return invest.ScenarioInputs(tx, h.path, scenario, time.Now().UTC(), evidence)
	})
}

// OpeningCashRecord is the starting observation and the revision used for edits.
type OpeningCashRecord struct {
	Date     string `json:"date"`
	Amount   USD    `json:"amount"`
	Revision string `json:"revision"`
}

func (r *OpeningCashRecord) UnmarshalJSON(b []byte) error {
	type fields OpeningCashRecord
	return contractjson.Object(b, (*fields)(r))
}

// EntryRecord contains all editable schedule fields and their current revision.
type EntryRecord struct {
	Entry    Entry  `json:"entry"`
	Revision string `json:"revision"`
}

// BudgetRecords contains editable Budget inputs from one read.
// OpeningCash is unknown until the household records a starting balance.
type BudgetRecords struct {
	OpeningCash Observation[OpeningCashRecord] `json:"openingCash"`
	Entries     []EntryRecord                  `json:"entries"`
}

// BudgetRecords reads opening cash and user-editable scheduled entries, with their revisions.
func (h *Household) BudgetRecords(ctx context.Context) (BudgetRecords, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) (BudgetRecords, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return BudgetRecords{}, err
		}
		out := BudgetRecords{Entries: make([]EntryRecord, 0, len(p.Entries))}
		if b := p.Balance; b != nil {
			out.OpeningCash = Observation[OpeningCashRecord]{OpeningCashRecord{b.Date, USDFromCents(b.Cents), b.Revision}, true}
		}
		for _, e := range p.Entries {
			// Booked card statements have their own command and revision lifecycle.
			if e.Statement != nil {
				continue
			}
			out.Entries = append(out.Entries, EntryRecord{
				Entry: Entry{ID: e.ID, Name: e.Name, Kind: EntryKind(e.Kind), Frequency: Frequency(e.Frequency),
					StartDate: e.Start, EndDate: e.End, Category: e.Category, CardID: e.CardID,
					PreviousWeekday: e.PreviousWeekday, PayDays: e.PayDays, Amount: USDFromCents(e.Amount)},
				Revision: e.Revision,
			})
		}
		return out, nil
	})
}
