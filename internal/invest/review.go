package invest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

type reviewOptions struct {
	path, plan, date, show, replay, cash, budgetMonth, format string
	save, list                                                bool
	quoteDays                                                 int
}

type quoteObservation struct {
	Symbol string  `json:"symbol"`
	Price  float64 `json:"priceUSD"`
	AsOf   *string `json:"asOf"`
	Source string  `json:"source"`
}
type review struct {
	Scenario             string             `json:"scenario"`
	AsOf                 string             `json:"asOf"`
	Captured             string             `json:"capturedAt"`
	EngineVersion        string             `json:"engineVersion"`
	RulesVersion         string             `json:"taxRulesVersion"`
	TaxYear              int                `json:"defaultTaxYear"`
	Transfers            []reviewTransfer   `json:"transfers,omitempty"`
	Statement            json.RawMessage    `json:"brokerageStatement,omitempty"`
	Revision             int64              `json:"scenarioRevision"`
	DefaultedAssumptions json.RawMessage    `json:"assumptionsWithDefaults"`
	QuoteAgeLimitDays    int                `json:"quoteAgeLimitDays"`
	Input                json.RawMessage    `json:"effectivePlan"`
	CashAsOf             string             `json:"cashAsOf,omitempty"`
	CashSource           string             `json:"cashSource"`
	Quotes               []quoteObservation `json:"quotes"`
	HistorySource        string             `json:"historySource"`
	HistoryDigest        string             `json:"historySHA256"`
	HistoryThrough       string             `json:"historyThrough"`
	Balances             map[string]float64 `json:"openingBalancesUSD"`
	Decision             DecisionReport     `json:"decision"`
	Warnings             []string           `json:"attention"`
	Previous             string             `json:"previousReview,omitempty"`
	Changes              []string           `json:"changes"`
}

// Review records a complete point-in-time view in one database transaction.
// Source selection is local to the review and never invokes a vendor.
func Review(ctx context.Context, args []string, out io.Writer, version string) error {
	var o reviewOptions
	f := flag.NewFlagSet("review", flag.ContinueOnError)
	f.SetOutput(out)
	f.StringVar(&o.path, "db", "", "Shared SQLite database")
	f.StringVar(&o.plan, "plan", "", "Saved scenario ID")
	f.StringVar(&o.date, "as-of", "", "Review date, YYYY-MM-DD (default today)")
	f.BoolVar(&o.save, "save", false, "Save an immutable dated review")
	f.StringVar(&o.show, "show", "", "Open a saved review by date")
	f.StringVar(&o.replay, "replay", "", "Recalculate from a saved review's frozen inputs and check against its results")
	f.BoolVar(&o.list, "list", false, "List saved dates for this scenario")
	f.StringVar(&o.cash, "cash", "", "Observed cash in USD; saving also updates independent scenario cash")
	f.StringVar(&o.budgetMonth, "budget-month", "", "Use a reconciled Budget month (YYYY-MM or latest) for this review")
	f.IntVar(&o.quoteDays, "max-quote-days", 30, "Flag observations older than this many calendar days")
	f.StringVar(&o.format, "format", "text", "Output format: text or json")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || o.format != "text" && o.format != "json" || o.quoteDays < 0 {
		return errors.New("usage: planfi review [options]; see planfi review -help")
	}
	historical := 0
	if o.list {
		historical++
	}
	if o.show != "" {
		historical++
	}
	if o.replay != "" {
		historical++
	}
	if historical > 1 || historical == 1 && (o.save || o.date != "" || o.cash != "" || o.budgetMonth != "") || o.cash != "" && o.budgetMonth != "" {
		return errors.New("choose a current review or one of -list, -show DATE, -replay DATE; choose one cash source")
	}
	today := time.Now().Format(time.DateOnly)
	if o.date == "" {
		o.date = today
	}
	d, err := reviewDate(o.date)
	if err != nil {
		return err
	}
	for _, s := range []string{o.show, o.replay} {
		if s != "" {
			if _, err := time.Parse(time.DateOnly, s); err != nil {
				return errors.New("use YYYY-MM-DD for a saved review")
			}
		}
	}
	if historical > 0 {
		return storage.Inspect(ctx, o.path, func(tx *sql.Tx, schema int) error {
			if schema < 4 {
				if o.list {
					return listReviewDates(nil, o.plan, o.format, out)
				}
				return errors.New("this database predates saved reviews")
			}
			id, err := storage.Resolve(tx, o.plan)
			if err != nil {
				return err
			}
			if o.list {
				return listReviewDates(tx, id, o.format, out)
			}
			return openReview(ctx, tx, id, o, version, out)
		})
	}
	db, err := storage.Open(ctx, o.path)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id, err := storage.Resolve(tx, o.plan)
	if err != nil {
		return err
	}
	r, err := captureReview(tx, id, o, version, d)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return writeReview(out, r, o)
}
func writeReview(out io.Writer, r review, o reviewOptions) error {
	if o.format == "json" {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		return e.Encode(r)
	}
	return printReview(out, r, o)
}

func listReviewDates(tx *sql.Tx, id, format string, out io.Writer) error {
	dates := []string{}
	var err error
	if tx != nil {
		rows, err := tx.Query("SELECT as_of FROM household_review WHERE scenario_id=? ORDER BY as_of DESC", id)
		if err != nil {
			return err
		}
		for rows.Next() {
			var date string
			if err := rows.Scan(&date); err != nil {
				rows.Close()
				return err
			}
			dates = append(dates, date)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	if format == "json" {
		return json.NewEncoder(out).Encode(dates)
	}
	if len(dates) == 0 {
		_, err = fmt.Fprintln(out, "No saved reviews for", id)
		return err
	}
	_, err = fmt.Fprintln(out, strings.Join(dates, "\n"))
	return err
}

func openReview(ctx context.Context, tx *sql.Tx, id string, o reviewOptions, version string, out io.Writer) error {
	date := o.show
	if date == "" {
		date = o.replay
	}
	if o.show != "" && o.format == "json" {
		var raw json.RawMessage
		if err := tx.QueryRowContext(ctx, "SELECT report FROM household_review WHERE scenario_id=? AND as_of=?", id, date).Scan(&raw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("no saved review for %s on %s; see planfi review -list", id, date)
			}
			return err
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(raw)
	}
	r, err := readReview(tx, id, date)
	if err != nil {
		return err
	}
	if o.replay != "" {
		if err = replayReview(tx, r, version); err != nil {
			return err
		}
	}
	return writeReview(out, r, o)
}
func readReview(tx *sql.Tx, id, date string) (review, error) {
	var r review
	var raw []byte
	err := tx.QueryRow("SELECT report FROM household_review WHERE scenario_id=? AND as_of=?", id, date).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return r, fmt.Errorf("no saved review for %s on %s; see planfi review -list", id, date)
	}
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(raw, &r)
	return r, err
}

func captureReview(tx *sql.Tx, id string, o reviewOptions, version string, date time.Time) (review, error) {
	rules := specialist.TaxRulesInfo()
	r := review{Scenario: id, AsOf: o.date, Captured: time.Now().UTC().Format(time.RFC3339Nano), EngineVersion: version, RulesVersion: rules.RulesVersion, TaxYear: rules.DefaultTaxYear, CashSource: "scenario assumption", Warnings: []string{}, Changes: []string{}, Quotes: []quoteObservation{}}
	s, err := storage.Read(tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return r, fmt.Errorf("create a scenario first with planfi invest start -plan %s: %w", id, sql.ErrNoRows)
	}
	if err != nil {
		return r, err
	}
	if err := (app{dbPath: o.path}).checkLegacyPrices(tx); err != nil {
		return r, err
	}
	if o.save {
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM household_review WHERE scenario_id=? AND as_of=?)", id, o.date).Scan(&exists); err != nil {
			return r, err
		}
		if exists {
			return r, fmt.Errorf("review already saved for %s; reopen with -show %s", o.date, o.date)
		}
	}
	if o.cash != "" {
		if s.CashSource != "" {
			return r, errors.New("this scenario uses Budget cash; unlink it before recording independent cash")
		}
		cents, err := dollarsToCents(o.cash)
		if err != nil {
			return r, err
		}
		amount := float64(cents) / 100
		accounts, err := readAccountData(s.Input)
		if err != nil {
			return r, err
		}
		if o.save {
			var newer bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM household_review WHERE scenario_id=? AND as_of>?)", id, o.date).Scan(&newer); err != nil {
				return r, err
			}
			var previous struct{ AsOf string }
			if entry := accounts.cash["manualObservation"]; len(entry) > 0 {
				if err := json.Unmarshal(entry, &previous); err != nil {
					return r, err
				}
			}
			if newer || previous.AsOf > o.date {
				return r, errors.New("a newer review or cash observation exists; a backdated save cannot replace current cash")
			}
		}
		delete(accounts.cash, "budgetObservation")
		accounts.cash["initialValue"] = json.RawMessage(cashAmount(cents))
		accounts.cash["manualObservation"], err = json.Marshal(map[string]any{"asOf": o.date, "amountUSD": amount})
		if err != nil {
			return r, err
		}
		accounts.document["cash"], err = json.Marshal(accounts.cash)
		if err != nil {
			return r, err
		}
		s.Input, err = json.Marshal(accounts.document)
		if err != nil {
			return r, err
		}
		if o.save {
			if err := storage.Write(tx, s, ""); err != nil {
				return r, err
			}
			s.Revision++
		}
	}
	selector := s.CashSource
	if o.budgetMonth != "" {
		if o.budgetMonth != "latest" {
			if _, err := time.Parse("2006-01", o.budgetMonth); err != nil {
				return r, errors.New("-budget-month accepts YYYY-MM or latest")
			}
		}
		selector = o.budgetMonth
	}
	if selector != "" {
		obs, err := budget.CashForReview(tx, selector, date.Add(12*time.Hour))
		if err != nil {
			return r, err
		}
		if o.budgetMonth != "" && obs.Kind != "reconciled" {
			return r, errors.New("choose a reconciled Budget month or confirm it in Budget first")
		}
		if obs.AsOf > o.date {
			return r, fmt.Errorf("Budget observation %s follows review date %s; choose an earlier closed month", obs.AsOf, o.date)
		}
		if err = applyCash(tx, &s, selector, obs); err != nil {
			return r, err
		}
	}
	if evidence := observationFrom(s.Input); evidence != nil {
		if selector == "" {
			if err := checkBudgetAlignment(tx, s, evidence.Kind, evidence.AsOf); err != nil {
				return r, err
			}
		}
		if evidence.AsOf > o.date {
			return r, fmt.Errorf("cash observation %s follows review date", evidence.AsOf)
		}
		r.CashSource = evidence.String()
		r.CashAsOf = evidence.AsOf
		if evidence.Kind == "projected" {
			r.Warnings = append(r.Warnings, fmt.Sprintf("Cash for %s is a Budget projection. Confirm the month-end to use actual cash.", evidence.AsOf))
		}
	} else {
		var doc struct {
			Cash struct {
				InitialValue      float64
				ManualObservation *struct {
					AsOf      string
					AmountUSD float64
				}
			}
		}
		if err := json.Unmarshal(s.Input, &doc); err != nil {
			return r, err
		}
		if obs := doc.Cash.ManualObservation; obs != nil && obs.AmountUSD == doc.Cash.InitialValue {
			if obs.AsOf > o.date {
				return r, fmt.Errorf("cash observation %s follows review date", obs.AsOf)
			}
			r.CashSource = "manual balance on " + obs.AsOf
			r.CashAsOf = obs.AsOf
		}
	}
	normalized, err := validation.Parse("NetWorthInputSchema", s.Input)
	if err != nil {
		return r, err
	}
	r.DefaultedAssumptions, err = json.Marshal(normalized)
	if err != nil {
		return r, err
	}
	r.QuoteAgeLimitDays = o.quoteDays
	r.Input = s.Input
	r.Revision = s.Revision
	h, raw, err := captureReviewMarket(tx, &r, date, o.quoteDays)
	if err != nil {
		return r, err
	}
	r.Balances, r.Decision, err = reviewResults(r.Input, h)
	if err != nil {
		return r, err
	}
	var prev string
	err = tx.QueryRow("SELECT as_of FROM household_review WHERE scenario_id=? AND as_of<? ORDER BY as_of DESC LIMIT 1", id, o.date).Scan(&prev)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return r, err
	}
	r.Previous = prev
	if err = reviewLedger(tx, &r); err != nil {
		return r, err
	}
	if err := reviewFreshness(&r, date); err != nil {
		return r, err
	}
	if prev != "" {
		p, err := readReview(tx, id, prev)
		if err != nil {
			return r, err
		}
		r.Changes = reviewChanges(p, r)
		if err := compareExpected(tx, p, &r); err != nil {
			return r, err
		}
	}
	if o.save {
		if _, err = tx.Exec("INSERT INTO review_dataset(digest,payload) VALUES(?,?) ON CONFLICT(digest) DO NOTHING", r.HistoryDigest, raw); err != nil {
			return r, err
		}
		blob, err := json.Marshal(r)
		if err != nil {
			return r, err
		}
		if _, err = tx.Exec("INSERT INTO household_review(scenario_id,as_of,history_digest,report) VALUES(?,?,?,?)", id, o.date, r.HistoryDigest, blob); err != nil {
			return r, err
		}
	}
	return r, nil
}

func replayReview(tx *sql.Tx, r review, version string) error {
	if r.EngineVersion != version || specialist.TaxRulesInfo().RulesVersion != r.RulesVersion {
		return fmt.Errorf("recalculation requires PlanFi %s and rules %s; -show displays the original result on this version", r.EngineVersion, r.RulesVersion)
	}
	var raw []byte
	if err := tx.QueryRow("SELECT payload FROM review_dataset WHERE digest=?", r.HistoryDigest).Scan(&raw); err != nil {
		return err
	}
	if digest(raw) != r.HistoryDigest {
		return errors.New("stored review dataset checksum differs")
	}
	h, err := decodeReviewMarket(raw, r.Quotes, r.AsOf)
	if err != nil {
		return err
	}
	b, d, err := reviewResults(r.Input, h)
	if err != nil {
		return err
	}
	resultMatch := func(x, y any) bool {
		a, e := json.Marshal(x)
		c, f := json.Marshal(y)
		return e == nil && f == nil && bytes.Equal(a, c)
	}
	if !resultMatch(b, r.Balances) || !resultMatch(d, r.Decision) {
		return errors.New("replayed results differ from saved review")
	}
	return nil
}

// PreviewReview captures the CLI's current review using the supplied transaction without saving it.
func PreviewReview(tx *sql.Tx, path, scenario, asOf, version string) (review, error) {
	d, err := reviewDate(asOf)
	if err != nil {
		return review{}, err
	}
	id, err := storage.Resolve(tx, scenario)
	if err != nil {
		return review{}, err
	}
	return captureReview(tx, id, reviewOptions{path: path, plan: id, date: asOf, quoteDays: 30}, version, d)
}

func reviewDate(asOf string) (time.Time, error) {
	d, err := time.Parse(time.DateOnly, asOf)
	if err != nil || d.Year() < 1 || asOf > time.Now().Format(time.DateOnly) {
		return time.Time{}, errors.New("-as-of requires a review date through today, YYYY-MM-DD")
	}
	return d, nil
}
