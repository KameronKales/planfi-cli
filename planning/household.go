package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// ErrRevisionConflict identifies a stale scenario or Budget revision, or duplicate Budget creation.
var ErrRevisionConflict = budget.ErrRevisionConflict

// ErrScenarioNotFound is returned by Review when the selected scenario is missing.
var ErrScenarioNotFound = household.ErrNotFound

// ErrWriteNotPermitted is returned when a write is attempted on a read-only household.
var ErrWriteNotPermitted = storage.ErrWriteNotPermitted

// Household runs financial operations against one transactional store.
type Household struct {
	db                household.Store
	path              string
	standingAuthScope *StandingAuthorizationScope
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

// OpenReadOnly opens an existing household without creating or mutating files.
// Write transactions on the returned household fail with ErrWriteNotPermitted.
func OpenReadOnly(ctx context.Context, path string) (*Household, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("supply a household file path or store URL")
	}
	db, err := storage.OpenReadOnlyStore(ctx, path)
	if err != nil {
		return nil, err
	}
	return &Household{db: db, path: storage.Display(path)}, nil
}

// OpenProposalStaging opens an existing household without creating files or
// mutating canonical records. View reads any collection while Update permits
// Put strictly to ChangeProposal staging collections (v1/changeproposal and
// v1/changeproposalrev); all other writes and all deletes fail with
// ErrWriteNotPermitted.
func OpenProposalStaging(ctx context.Context, path string) (*Household, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("supply a household file path or store URL")
	}
	db, err := storage.OpenProposalStagingStore(ctx, path)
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

// WithReadOnlyStore attaches a caller-supplied store wrapped so Update always fails with ErrWriteNotPermitted.
func WithReadOnlyStore(s household.Store) (*Household, error) {
	if s == nil {
		return nil, errors.New("supply a household store")
	}
	return &Household{db: storage.ReadOnlyStore(s), path: "injected"}, nil
}

// WithStandingAuthorizationScope returns a shallow-cloned *Household bound
// irreversibly to scope.ActorID and single-sampled host clock scope.EvalInstant
// with a Layer 2 household.Store wrapper rejecting direct unguarded writes to
// prohibited collections. Once bound, the scope cannot be unwrapped, dropped,
// or re-bound (ADR-0007 INV-0007-03).
func (h *Household) WithStandingAuthorizationScope(scope StandingAuthorizationScope) (*Household, error) {
	if h == nil || h.db == nil {
		return nil, contractjson.Invalid(errors.New("household is required"))
	}
	if h.standingAuthScope != nil {
		if scope.ActorID != "" && scope.ActorID != h.standingAuthScope.ActorID {
			return nil, fmt.Errorf("%w: %s: standing authorization scope is irreversible and cannot be re-bound", ErrWriteNotPermitted, StandingAuthReasonActorIdentityMismatch)
		}
		return nil, fmt.Errorf("%w: standing authorization scope is irreversible and cannot be dropped or re-bound", ErrWriteNotPermitted)
	}
	if err := scope.Validate(); err != nil {
		return nil, err
	}
	cloned := *h
	cloned.db = wrapStandingAuthScopedStore(h.db)
	cloned.standingAuthScope = &StandingAuthorizationScope{
		ActorID:     scope.ActorID,
		EvalInstant: scope.EvalInstant,
	}
	return &cloned, nil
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

// CreateScenario saves a new baseline and returns its committed revision and metadata.
// Reusing an existing ID returns ErrScenarioExists.
func (h *Household) CreateScenario(ctx context.Context, id string, plan Plan) (ScenarioInfo, error) {
	raw, err := plan.engineDocument()
	if err != nil {
		return ScenarioInfo{}, err
	}
	return h.createEngineScenario(ctx, id, raw)
}

// CreateScenarioDocument saves a canonical Invest plan and returns its committed revision and metadata.
func (h *Household) CreateScenarioDocument(ctx context.Context, id string, plan json.RawMessage) (ScenarioInfo, error) {
	raw, err := planwire.ToEngine(plan)
	if err != nil {
		return ScenarioInfo{}, err
	}
	return h.createEngineScenario(ctx, id, raw)
}

func (h *Household) createEngineScenario(ctx context.Context, id string, plan json.RawMessage) (ScenarioInfo, error) {
	if err := validScenarioID(id); err != nil {
		return ScenarioInfo{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (ScenarioInfo, error) {
		if err := storage.Write(tx, storage.Scenario{ID: id, Input: plan}, id); err != nil {
			return ScenarioInfo{}, err
		}
		header, err := storage.Get[storage.ScenarioHeader](tx, storage.K("scenario", id))
		if err != nil {
			return ScenarioInfo{}, err
		}
		return scenarioInfo(id, header), nil
	})
}

// SetOpeningCash sets cash before the date's scheduled postings. Pass an empty
// revision to create, or the last returned revision to replace an existing balance.
func (h *Household) SetOpeningCash(ctx context.Context, date string, amount USD, revision Revision) (Revision, error) {
	return transaction(ctx, h.db.Update, func(tx household.Writer) (Revision, error) {
		rev, err := budget.OpeningCash(ctx, tx, budget.Balance{Date: date, Cents: amount.Cents()}, revision.String())
		return Revision(rev), err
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
	Weekly      Frequency = "weekly"
	Quarterly   Frequency = "quarterly"
	Annual      Frequency = "annual"
	Monthly     Frequency = "monthly"
	Biweekly    Frequency = "biweekly"
	Semimonthly Frequency = "semimonthly"
)

// RecurringObligationMeta holds strictly optional operational metadata for a
// recurring Budget expense entry (such as utilities, HOA, insurance, or lawn care).
// It has zero effect on scheduled cash flows, balances, or reviews.
type RecurringObligationMeta struct {
	LinkedPropertyID   string `json:"linkedPropertyId,omitempty"`
	Provider           string `json:"provider,omitempty"`
	AccountNumberLast4 string `json:"accountNumberLast4,omitempty"`
	Autopay            *bool  `json:"autopay,omitempty"`
	PaymentMethodRef   string `json:"paymentMethodRef,omitempty"`
	PortalURL          string `json:"portalUrl,omitempty"`
	Notes              string `json:"notes,omitempty"`
}

func (m *RecurringObligationMeta) UnmarshalJSON(b []byte) error {
	type fields RecurringObligationMeta
	return contractjson.Object(b, (*fields)(m))
}

func budgetObligationMeta(m *RecurringObligationMeta) *budget.RecurringObligationMeta {
	if m == nil {
		return nil
	}
	out := &budget.RecurringObligationMeta{
		LinkedPropertyID:   m.LinkedPropertyID,
		Provider:           m.Provider,
		AccountNumberLast4: m.AccountNumberLast4,
		PaymentMethodRef:   m.PaymentMethodRef,
		PortalURL:          m.PortalURL,
		Notes:              m.Notes,
	}
	if m.Autopay != nil {
		v := *m.Autopay
		out.Autopay = &v
	}
	return out
}

func presentObligationMeta(m *budget.RecurringObligationMeta) *RecurringObligationMeta {
	if m == nil {
		return nil
	}
	out := &RecurringObligationMeta{
		LinkedPropertyID:   m.LinkedPropertyID,
		Provider:           m.Provider,
		AccountNumberLast4: m.AccountNumberLast4,
		PaymentMethodRef:   m.PaymentMethodRef,
		PortalURL:          m.PortalURL,
		Notes:              m.Notes,
	}
	if m.Autopay != nil {
		v := *m.Autopay
		out.Autopay = &v
	}
	return out
}

// Entry is a dated income or expense.
type Entry struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Kind      EntryKind `json:"kind"`
	Frequency Frequency `json:"frequency"`
	StartDate string    `json:"startDate"`
	EndDate   string    `json:"endDate,omitempty"`
	Category  string    `json:"category,omitempty"`
	CardID    string    `json:"cardId,omitempty"`
	// NextWeekday moves a weekend occurrence to Monday after month-end clamping.
	NextWeekday     bool                     `json:"nextWeekday,omitempty"`
	PreviousWeekday bool                     `json:"previousWeekday,omitempty"`
	Amount          USD                      `json:"amount"`
	PayDays         []int                    `json:"payDays,omitempty"`
	ObligationMeta  *RecurringObligationMeta `json:"obligationMeta,omitempty"`
}

func (e *Entry) UnmarshalJSON(b []byte) error {
	type fields Entry
	return contractjson.Object(b, (*fields)(e))
}

func (e Entry) budgetEntry() budget.Entry {
	return budget.Entry{
		ID: e.ID, Name: e.Name, Kind: string(e.Kind), Frequency: string(e.Frequency),
		Start: e.StartDate, End: e.EndDate, Amount: e.Amount.Cents(), PayDays: e.PayDays,
		Category: e.Category, CardID: e.CardID, PreviousWeekday: e.PreviousWeekday, NextWeekday: e.NextWeekday,
		ObligationMeta: budgetObligationMeta(e.ObligationMeta),
	}
}

// SaveEntry creates or revises a schedule. Supply its returned revision when editing it.
func (h *Household) SaveEntry(ctx context.Context, e Entry, revision Revision) (Revision, error) {
	return transaction(ctx, h.db.Update, func(tx household.Writer) (Revision, error) {
		be := e.budgetEntry()
		if err := be.Validate(); err != nil {
			return "", err
		}
		if e.ObligationMeta != nil {
			if e.ObligationMeta.Notes != "" {
				if err := ValidateNoSecretMaterial("notes", e.ObligationMeta.Notes); err != nil {
					return "", contractjson.At("obligationMeta", err)
				}
			}
			if e.ObligationMeta.LinkedPropertyID != "" {
				prop, err := readRealEstateProperty(tx, e.ObligationMeta.LinkedPropertyID)
				if err != nil {
					if errors.Is(err, household.ErrNotFound) {
						return "", contractjson.At("obligationMeta", contractjson.At("linkedPropertyId", fmt.Errorf("real estate property %q does not exist", e.ObligationMeta.LinkedPropertyID)))
					}
					return "", err
				}
				if prop.Property.Archived {
					return "", contractjson.At("obligationMeta", contractjson.At("linkedPropertyId", fmt.Errorf("real estate property %q is archived and cannot be linked", e.ObligationMeta.LinkedPropertyID)))
				}
			}
		}
		rev, err := budget.WriteEntry(ctx, tx, be, revision.String())
		return Revision(rev), err
	})
}

// DeleteEntry removes a scheduled entry at its current revision.
func (h *Household) DeleteEntry(ctx context.Context, id string, revision Revision) error {
	return h.db.Update(ctx, func(tx household.Writer) error { return budget.DeleteEntry(ctx, tx, id, revision.String()) })
}

// ReconcileMonth confirms closing cash on or after the last day of the month.
// For a correction, pass the revision from the current reconciliation.
func (h *Household) ReconcileMonth(ctx context.Context, month string, actual USD, revision Revision) (BudgetMonth, error) {
	return transaction(ctx, h.db.Update, func(tx household.Writer) (BudgetMonth, error) {
		if err := budget.ReconcileMonth(ctx, tx, month, actual.Cents(), revision.String()); err != nil {
			return BudgetMonth{}, err
		}
		return monthlyBudget(ctx, tx, month)
	})
}

// BudgetMonth separates known cash flow from balances that require opening cash evidence.
type BudgetMonth struct {
	// Coverage identifies the interval for which balances are projected.
	Coverage       *BudgetCoverage       `json:"coverage,omitempty"`
	ClosingSource  string                `json:"closingSource"`
	Reconciliation *BudgetReconciliation `json:"reconciliation,omitempty"`
	Transfers      USD                   `json:"transfers"`
	Month          string                `json:"month"`
	Opening        Balance               `json:"opening"`
	Closing        Balance               `json:"closing"`
	Income         USD                   `json:"income"`
	Expenses       USD                   `json:"expenses"`
	NetChange      USD                   `json:"netChange"`
}

// BudgetCoverage gives balances and scheduled cash flows for the portion of
// this calendar month within the forecast horizon.
type BudgetCoverage struct {
	From      string `json:"from"`
	Through   string `json:"through"`
	Opening   USD    `json:"opening"`
	Closing   USD    `json:"closing"`
	Income    USD    `json:"income"`
	Expenses  USD    `json:"expenses"`
	Transfers USD    `json:"transfers"`
	NetChange USD    `json:"netChange"`
}

// BudgetReconciliation records the original projected close and the confirmed amount.
type BudgetReconciliation struct {
	Revision           Revision `json:"revision,omitempty"`
	OriginalProjection USD      `json:"originalProjection"`
	Actual             USD      `json:"actual"`
	Variance           USD      `json:"variance"`
}

func budgetReconciliation(c budget.MonthClose) *BudgetReconciliation {
	return &BudgetReconciliation{Revision: Revision(c.Revision), OriginalProjection: USDFromCents(c.Projected), Actual: USDFromCents(c.Actual), Variance: USDFromCents(c.Variance)}
}

// MonthlyBudget returns full calendar-month scheduled flows. Opening and Closing
// are unknown when the first or last calendar day falls outside the forecast.
func (h *Household) MonthlyBudget(ctx context.Context, month string) (BudgetMonth, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) (BudgetMonth, error) { return monthlyBudget(ctx, tx, month) })
}

func monthlyBudget(ctx context.Context, tx household.Reader, month string) (BudgetMonth, error) {
	start, err := time.Parse("2006-01", month)
	if err != nil || start.Year() < 1900 || start.Year() > 2199 {
		return BudgetMonth{}, contractjson.At("month", errors.New("month must be YYYY-MM from 1900 through 2199"))
	}
	m, err := budget.Overview(ctx, tx, month)
	if err != nil {
		return BudgetMonth{}, err
	}
	flows := m.CalendarFlow
	result := BudgetMonth{Month: month, ClosingSource: "unknown", Income: USDFromCents(flows.Income), Expenses: USDFromCents(flows.Expenses), Transfers: USDFromCents(flows.Transfers), NetChange: USDFromCents(flows.Net)}
	if m.Opening != nil && m.Closing != nil {
		result.Coverage = &BudgetCoverage{From: m.From, Through: m.Through, Opening: USDFromCents(*m.Opening), Closing: USDFromCents(*m.Closing),
			Income: USDFromCents(m.Income), Expenses: USDFromCents(m.Expenses), Transfers: USDFromCents(m.Transfers), NetChange: USDFromCents(m.Net)}
		if m.From == start.Format(time.DateOnly) {
			result.Opening = observed(m.Opening)
		}
		if m.Through == start.AddDate(0, 1, -1).Format(time.DateOnly) {
			result.Closing = observed(m.Closing)
			result.ClosingSource = "projected"
		}
	}
	if check := m.Check; check != nil {
		result.Closing = observed(&check.Actual)
		result.ClosingSource = "reconciled"
		result.Reconciliation = budgetReconciliation(*check)
	}
	return result, nil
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
		return reviewTx(tx, h.path, scenario, asOf)
	})
}

func reviewTx(tx household.Reader, path, scenario, asOf string) (Review, error) {
	r, err := invest.PreviewReview(tx, path, scenario, asOf, engine.Version())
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
	Date     string   `json:"date"`
	Amount   USD      `json:"amount"`
	Revision Revision `json:"revision"`
}

func (r *OpeningCashRecord) UnmarshalJSON(b []byte) error {
	type fields OpeningCashRecord
	return contractjson.Object(b, (*fields)(r))
}

// EntryRecord contains all editable schedule fields and their current revision.
type EntryRecord struct {
	Entry    Entry    `json:"entry"`
	Revision Revision `json:"revision"`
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
			out.OpeningCash = Observation[OpeningCashRecord]{OpeningCashRecord{b.Date, USDFromCents(b.Cents), Revision(b.Revision)}, true}
		}
		for _, e := range p.Entries {
			// Booked card statements have their own command and revision lifecycle.
			if e.Statement != nil {
				continue
			}
			out.Entries = append(out.Entries, EntryRecord{
				Entry: Entry{ID: e.ID, Name: e.Name, Kind: EntryKind(e.Kind), Frequency: Frequency(e.Frequency),
					StartDate: e.Start, EndDate: e.End, Category: e.Category, CardID: e.CardID,
					PreviousWeekday: e.PreviousWeekday, NextWeekday: e.NextWeekday, PayDays: e.PayDays, Amount: USDFromCents(e.Amount),
					ObligationMeta: presentObligationMeta(e.ObligationMeta)},
				Revision: Revision(e.Revision),
			})
		}
		return out, nil
	})
}
