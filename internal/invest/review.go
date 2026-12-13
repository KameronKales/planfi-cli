package invest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

type reviewOptions struct {
	path, plan, date, show, replay, cash, budgetMonth, format string
	save, list, noBrief, html                                 bool
	quoteDays                                                 int
}

// ReviewSnapshot captures the structured point-in-time review state passed to
// custom renderers such as the offline HTML family digest.
type ReviewSnapshot struct {
	Scenario       string
	AsOf           string
	Captured       string
	EngineVersion  string
	RulesVersion   string
	TaxYear        int
	CashAsOf       string
	CashSource     string
	HistorySource  string
	HistoryThrough string
	Balances       map[string]float64
	Decision       DecisionReport
	Warnings       []string
	Previous       string
	Changes        []string
	NoBrief        bool
	Saved          bool
	Archived       bool
	ArchivedMode   string // "", "show", or "replay"
}

// ReviewHooks supplies optional live brief and HTML rendering callbacks to ReviewWithHooks.
type ReviewHooks struct {
	// Brief formats the live text-mode Household opportunities summary for the resolved scenario.
	Brief func(ctx context.Context, store household.Store, scenario, asOf string) (string, error)
	// RenderHTML writes a self-contained HTML5 digest directly to out.
	// For archived reviews (-show/-replay), store is nil and snap.Archived is true.
	RenderHTML func(ctx context.Context, out io.Writer, store household.Store, snap ReviewSnapshot) error
	// ForceJSON indicates the global --json flag is active so conflicting HTML flags are rejected.
	ForceJSON bool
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

func (r review) snapshot(o reviewOptions, archivedMode string) ReviewSnapshot {
	balances := make(map[string]float64, len(r.Balances))
	for k, v := range r.Balances {
		balances[k] = v
	}
	return ReviewSnapshot{
		Scenario:       r.Scenario,
		AsOf:           r.AsOf,
		Captured:       r.Captured,
		EngineVersion:  r.EngineVersion,
		RulesVersion:   r.RulesVersion,
		TaxYear:        r.TaxYear,
		CashAsOf:       r.CashAsOf,
		CashSource:     r.CashSource,
		HistorySource:  r.HistorySource,
		HistoryThrough: r.HistoryThrough,
		Balances:       balances,
		Decision:       r.Decision,
		Warnings:       append([]string(nil), r.Warnings...),
		Previous:       r.Previous,
		Changes:        append([]string(nil), r.Changes...),
		NoBrief:        o.noBrief,
		Saved:          o.save,
		Archived:       archivedMode != "",
		ArchivedMode:   archivedMode,
	}
}

// Review records a complete point-in-time view in one database transaction.
// Source selection is local to the review and never invokes a vendor.
func Review(ctx context.Context, args []string, out io.Writer, version string) error {
	return ReviewWithHooks(ctx, args, out, version, ReviewHooks{})
}

// ReviewWithBrief runs a household review and, on live text runs when -no-brief
// is not set, invokes briefFn against the open store before closing it to append
// a concise Household opportunities summary.
func ReviewWithBrief(ctx context.Context, args []string, out io.Writer, version string, briefFn func(context.Context, household.Store, string) (string, error)) error {
	var hooks ReviewHooks
	if briefFn != nil {
		hooks.Brief = func(ctx context.Context, store household.Store, _ string, asOf string) (string, error) {
			return briefFn(ctx, store, asOf)
		}
	}
	return ReviewWithHooks(ctx, args, out, version, hooks)
}

// ReviewWithHooks runs a household review with optional live text-brief and
// offline HTML rendering callbacks.
func ReviewWithHooks(ctx context.Context, args []string, out io.Writer, version string, hooks ReviewHooks) error {
	var o reviewOptions
	f := flag.NewFlagSet("review", flag.ContinueOnError)
	f.SetOutput(out)
	f.StringVar(&o.path, "db", "", "Household file path or PostgreSQL URL")
	f.StringVar(&o.plan, "plan", "", "Saved scenario ID")
	f.StringVar(&o.date, "as-of", "", "Review date, YYYY-MM-DD (default today)")
	f.BoolVar(&o.save, "save", false, "Save an immutable dated review")
	f.StringVar(&o.show, "show", "", "Open a saved review by date")
	f.StringVar(&o.replay, "replay", "", "Recalculate from a saved review's frozen inputs and check against its results")
	f.BoolVar(&o.list, "list", false, "List saved dates for this scenario")
	f.BoolVar(&o.noBrief, "no-brief", false, "Omit the live Household opportunities summary section from text and HTML output")
	f.StringVar(&o.cash, "cash", "", "Observed cash in USD; saving also updates independent scenario cash")
	f.StringVar(&o.budgetMonth, "budget-month", "", "Use a reconciled Budget month (YYYY-MM or latest) for this review")
	f.IntVar(&o.quoteDays, "max-quote-days", 30, "Flag observations older than this many calendar days")
	f.BoolVar(&o.html, "html", false, "Write a self-contained offline HTML5 family digest to stdout")
	f.StringVar(&o.format, "format", "text", "Output format: text, json, or html")
	if err := f.Parse(args); err != nil {
		return err
	}
	var formatSet bool
	f.Visit(func(fl *flag.Flag) {
		if fl.Name == "format" {
			formatSet = true
		}
	})
	if hooks.ForceJSON {
		if o.html || (formatSet && o.format == "html") {
			return contractjson.Invalid(errors.New("--html and -format html cannot be combined with --json"))
		}
		if !formatSet {
			o.format = "json"
		}
	}
	if o.html {
		if formatSet && o.format != "html" {
			return contractjson.Invalid(fmt.Errorf("--html cannot be combined with -format %s", o.format))
		}
		o.format = "html"
	}
	if f.NArg() != 0 || (o.format != "text" && o.format != "json" && o.format != "html") || o.quoteDays < 0 {
		return contractjson.Invalid(errors.New("usage: planfi review [options]; see planfi review -help"))
	}
	if o.format == "html" && o.list {
		return contractjson.Invalid(errors.New("--html and -format html cannot be combined with -list"))
	}
	if o.format == "html" && hooks.RenderHTML == nil {
		return errors.New("HTML review rendering is not configured")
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
		return storage.InspectRecords(ctx, o.path, func(tx storage.Reader, schema int) error {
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
			return openReview(ctx, tx, id, o, version, out, hooks)
		})
	}
	var r review
	var public json.RawMessage
	run := func(tx storage.Reader, w storage.Writer) error {
		id, err := storage.Resolve(tx, o.plan)
		if err != nil {
			return err
		}
		r, err = captureReview(tx, w, id, o, version, d)
		if err == nil && o.format == "json" {
			// Fail inside the transaction if the requested export cannot represent a legacy input.
			public, err = json.Marshal(r)
			if err == nil {
				public, err = publicReview(public)
			}
		}
		return err
	}
	db, err := storage.OpenStore(ctx, o.path)
	if err != nil {
		return err
	}
	defer db.Close()
	if o.save {
		err = db.Update(ctx, func(w storage.Writer) error { return run(w, w) })
	} else {
		err = db.View(ctx, func(r storage.Reader) error { return run(r, nil) })
	}
	if err != nil {
		return err
	}
	if o.format == "json" {
		return encodeReview(out, public)
	}
	if o.format == "html" {
		return hooks.RenderHTML(ctx, out, db, r.snapshot(o, ""))
	}
	var briefText string
	if hooks.Brief != nil && o.format == "text" && !o.noBrief && !o.list && o.show == "" && o.replay == "" {
		briefText, err = hooks.Brief(ctx, db, r.Scenario, r.AsOf)
		if err != nil {
			return err
		}
	}
	return printReview(out, r, o, briefText)
}

// Convert only the embedded plans. Preserve the rest of an archived report,
// including exact numeric literals and fields introduced by its originating version.
func publicReview(raw json.RawMessage) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for _, name := range []string{"effectivePlan", "assumptionsWithDefaults"} {
		if plan, ok := fields[name]; ok {
			converted, err := planwire.FromEngine(plan)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			fields[name] = converted
		}
	}
	return json.Marshal(fields)
}

func encodeReview(out io.Writer, raw json.RawMessage) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(raw)
}

func listReviewDates(tx storage.Reader, id, format string, out io.Writer) error {
	dates := []string{}
	var err error
	if tx != nil {
		rows, err := tx.Scan("v1/review", storage.ScanOptions{Prefix: []string{id}, Reverse: true})
		if err != nil {
			return err
		}
		for _, row := range rows {
			dates = append(dates, row.Parts[1])
		}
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

func openReview(ctx context.Context, tx storage.Reader, id string, o reviewOptions, version string, out io.Writer, hooks ReviewHooks) error {
	date := o.show
	archivedMode := "show"
	if date == "" {
		date = o.replay
		archivedMode = "replay"
	}
	item, err := storage.Get[storage.SavedReview](tx, storage.K("review", id, date))
	if errors.Is(err, storage.ErrNotFound) {
		return fmt.Errorf("no saved review for %s on %s; see planfi review -list", id, date)
	}
	if err != nil {
		return err
	}
	var r review
	if o.replay != "" || o.format != "json" {
		if err := json.Unmarshal(item.Report, &r); err != nil {
			return err
		}
		if o.replay != "" {
			if err := replayReview(tx, r, version); err != nil {
				return err
			}
		}
	}
	if o.format == "json" {
		public, err := publicReview(item.Report)
		if err != nil {
			return err
		}
		return encodeReview(out, public)
	}
	if o.format == "html" {
		return hooks.RenderHTML(ctx, out, nil, r.snapshot(o, archivedMode))
	}
	return printReview(out, r, o, "")
}
func readReview(tx storage.Reader, id, date string) (review, error) {
	var r review
	item, err := storage.Get[storage.SavedReview](tx, storage.K("review", id, date))
	raw := item.Report
	if errors.Is(err, storage.ErrNotFound) {
		return r, fmt.Errorf("no saved review for %s on %s; see planfi review -list", id, date)
	}
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(raw, &r)
	return r, err
}

func captureReview(tx storage.Reader, w storage.Writer, id string, o reviewOptions, version string, date time.Time) (review, error) {
	rules := specialist.TaxRulesInfo()
	r := review{Scenario: id, AsOf: o.date, Captured: time.Now().UTC().Format(time.RFC3339Nano), EngineVersion: version, RulesVersion: rules.RulesVersion, TaxYear: rules.DefaultTaxYear, CashSource: "scenario assumption", Warnings: []string{}, Changes: []string{}, Quotes: []quoteObservation{}}
	s, err := storage.Read(tx, id)
	if errors.Is(err, storage.ErrNotFound) {
		return r, fmt.Errorf("create a scenario first with planfi invest start -plan %s: %w", id, storage.ErrNotFound)
	}
	if err != nil {
		return r, err
	}
	if err := (app{dbPath: o.path}).checkLegacyPrices(tx); err != nil {
		return r, err
	}
	if o.save {
		exists, err := storage.Exists(tx, storage.K("review", id, o.date))
		if err != nil {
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
			rows, err := tx.Scan("v1/review", storage.ScanOptions{Prefix: []string{id}, Reverse: true, Limit: 1})
			if err != nil {
				return r, err
			}
			newer := len(rows) > 0 && rows[0].Parts[1] > o.date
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
		accounts.ensureCash()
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
			if err := storage.Write(w, s, ""); err != nil {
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
	if evidence := EffectiveBudgetCash(s.Input); evidence != nil {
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
	rows, err := tx.Scan("v1/review", storage.ScanOptions{Prefix: []string{id}, After: []string{id, o.date}, Reverse: true, Limit: 1})
	if err != nil {
		return r, err
	}
	var prev string
	if len(rows) > 0 {
		prev = rows[0].Parts[1]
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
		key := storage.K("dataset", r.HistoryDigest)
		ok, err := storage.Exists(w, key)
		if err != nil {
			return r, err
		}
		if !ok {
			if err := storage.Put(w, key, storage.Dataset{Payload: raw}); err != nil {
				return r, err
			}
		}
		blob, err := json.Marshal(r)
		if err != nil {
			return r, err
		}
		if err = storage.Put(w, storage.K("review", id, o.date), storage.SavedReview{Digest: r.HistoryDigest, Report: blob}); err != nil {
			return r, err
		}
	}
	return r, nil
}

func replayReview(tx storage.Reader, r review, version string) error {
	if r.EngineVersion != version || specialist.TaxRulesInfo().RulesVersion != r.RulesVersion {
		return fmt.Errorf("recalculation requires PlanFi %s and rules %s; -show displays the original result on this version", r.EngineVersion, r.RulesVersion)
	}
	ds, err := storage.Get[storage.Dataset](tx, storage.K("dataset", r.HistoryDigest))
	raw := ds.Payload
	if err != nil {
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
	if !reviewMatches(b, d, r) {
		return errors.New("replayed results differ from saved review")
	}
	return nil
}

// PreviewReview captures the CLI's current review using the supplied transaction without saving it.
func PreviewReview(tx storage.Reader, path, scenario, asOf, version string) (review, error) {
	d, err := reviewDate(asOf)
	if err != nil {
		return review{}, err
	}
	id, err := storage.Resolve(tx, scenario)
	if err != nil {
		return review{}, err
	}
	return captureReview(tx, nil, id, reviewOptions{path: path, plan: id, date: asOf, quoteDays: 30}, version, d)
}

func reviewDate(asOf string) (time.Time, error) {
	d, err := time.Parse(time.DateOnly, asOf)
	if err != nil || d.Year() < 1 || asOf > time.Now().Format(time.DateOnly) {
		return time.Time{}, contractjson.Invalid(errors.New("-as-of requires a review date through today, YYYY-MM-DD"))
	}
	return d, nil
}
