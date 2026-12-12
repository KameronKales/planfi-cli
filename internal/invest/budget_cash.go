package invest

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

func cashAmount(cents int64) string {
	if cents < 0 {
		return "-" + fmt.Sprintf("%d.%02d", -(cents/100), -(cents%100))
	}
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

// The ledger covers transfers posted here. Brokerage inputs retain the latest
// posting date when a scenario is forked or exported without its ledger.
func checkBudgetAlignment(tx storage.Reader, s storage.Scenario, kind, asOf string) error {
	rows, err := transfers(tx, s.ID)
	if err != nil {
		return err
	}
	var recorded string
	for _, t := range rows {
		if t.From == "budget" || t.To == "budget" {
			recorded = max(recorded, t.Date)
		}
	}
	var plan struct {
		Stocks struct{ BudgetTransferAsOf string }
	}
	if err := json.Unmarshal(s.Input, &plan); err != nil {
		return err
	}
	last := max(recorded, plan.Stocks.BudgetTransferAsOf)
	if last == "" {
		return nil
	}
	posted, err := time.Parse(time.DateOnly, last)
	if err != nil {
		return fmt.Errorf("invalid brokerage Budget transfer date %q", last)
	}
	// A Budget opening balance precedes the transactions on its own date.
	if last > asOf || last == asOf && kind == "opening" {
		return fmt.Errorf("Budget %s balance dated %s omits a transfer already in brokerage on %s. Use planfi invest use-budget-cash -plan %s -month %s -link or review with a reconciled Budget month covering the transfer", kind, asOf, last, s.ID, posted.Format("2006-01"))
	}
	return nil
}

func checkBudgetSnapshot(tx storage.Reader, s storage.Scenario) error {
	if snapshot := EffectiveBudgetCash(s.Input); snapshot != nil {
		return checkBudgetAlignment(tx, s, snapshot.Kind, snapshot.AsOf)
	}
	return nil
}

// A forecast gets an in-memory override. The saved independent assumption
// survives linking and unlinking, including unrelated edits made while linked.
func applyCash(tx storage.Reader, s *storage.Scenario, selector string, obs budget.CashObservation) error {
	if err := checkBudgetAlignment(tx, *s, obs.Kind, obs.AsOf); err != nil {
		return err
	}
	if obs.Cents < 0 {
		return errors.New("the selected Budget cash balance is negative; Invest requires a nonnegative cash assumption")
	}
	var fields, cash map[string]json.RawMessage
	if err := json.Unmarshal(s.Input, &fields); err != nil {
		return err
	}
	if v := fields["cash"]; v != nil {
		if err := json.Unmarshal(v, &cash); err != nil {
			return err
		}
	}
	if cash == nil {
		cash = zeroCashAccount()
	}
	cash["initialValue"] = json.RawMessage(cashAmount(obs.Cents))
	evidence := cashObservation{Selector: selector, Kind: obs.Kind, AsOf: obs.AsOf, Cents: obs.Cents}
	var err error
	cash["budgetObservation"], err = json.Marshal(evidence)
	if err != nil {
		return err
	}
	fields["cash"], err = json.Marshal(cash)
	if err != nil {
		return err
	}
	s.Input, err = json.Marshal(fields)
	if err != nil {
		return err
	}
	_, err = validation.Parse("NetWorthInputSchema", s.Input)
	return err
}

func (a app) useBudgetCash(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("use-budget-cash", flag.ContinueOnError)
	id := flags.String("plan", "", "Database scenario ID")
	revision := flags.Int64("revision", 0, "Require this scenario revision when changing a cash selection")
	month := flags.String("month", "", "Budget month: YYYY-MM, latest (last reconciled), current, or opening")
	link := flags.Bool("link", false, "Refresh this balance every time a projection runs")
	unlink := flags.Bool("unlink", false, "Restore the scenario's independent assumption")
	status := flags.Bool("status", false, "Show the saved cash source")
	if err := flags.Parse(args); err != nil {
		return err
	}
	providedRevision := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "revision" {
			providedRevision = true
		}
	})
	if providedRevision && (*revision <= 0 || *status) {
		return contractjson.Invalid(errors.New("-revision must be positive and used with link, copy or unlink"))
	}
	if flags.NArg() != 0 || *unlink && (*link || *month != "" || *status) || *status && (*link || *month != "") {
		return errors.New("usage: planfi invest use-budget-cash [-plan ID] [-revision N] [-month YYYY-MM|latest|current|opening] [-link] | -unlink | -status")
	}
	action := "copy"
	switch {
	case *link:
		action = "link"
	case *unlink:
		action = "unlink"
	case *status:
		action = "status"
	}
	var result CashSelection
	err := a.transaction(func(tx storage.Writer) error {
		var err error
		result, err = SelectBudgetCash(tx, *id, action, *month, time.Now(), *revision)
		return err
	})
	if err != nil {
		return err
	}
	if a.mode == cli.JSON {
		return json.NewEncoder(out).Encode(result)
	}
	_, err = fmt.Fprintln(out, result.message(action))
	return err
}

// CashSelection preserves the original Invest report format.
type CashSelection struct {
	Revision    int64            `json:"revision"`
	Scenario    string           `json:"scenario"`
	Linked      bool             `json:"linked"`
	Observation *cashObservation `json:"observation"`
}

func (s CashSelection) message(action string) string {
	if s.Linked || action == "copy" {
		verb := "Copied"
		if s.Linked {
			verb = "Linked"
		}
		o := s.Observation
		return fmt.Sprintf("%s %s Budget cash of $%s as of %s for scenario %s (selection %s).", verb, o.Kind, cashAmount(o.Cents), o.AsOf, s.Scenario, o.Selector)
	}
	if s.Observation != nil {
		return fmt.Sprintf("Scenario %s uses a snapshot of %s.", s.Scenario, s.Observation)
	}
	return fmt.Sprintf("Scenario %s uses its own cash assumption.", s.Scenario)
}

// InspectBudgetCash reads the scenario's current Budget cash selection in a read-only transaction.
func InspectBudgetCash(tx storage.Reader, id, selector string, now time.Time) (CashSelection, error) {
	if selector != "" {
		return CashSelection{}, contractjson.Invalid(errors.New("status does not take a month"))
	}
	s, err := resolvedScenarioAt(tx, id, false, now)
	if err != nil {
		return CashSelection{}, err
	}
	result := CashSelection{Revision: s.Revision, Scenario: s.ID, Observation: EffectiveBudgetCash(s.Input)}
	if s.CashSource == "" {
		if err := checkBudgetSnapshot(tx, s); err != nil {
			return CashSelection{}, err
		}
		return result, nil
	}
	obs, err := budget.CashAt(tx, s.CashSource, now)
	if err != nil {
		return CashSelection{}, fmt.Errorf("Budget cash (%s): %w", s.CashSource, err)
	}
	if err := applyCash(tx, &s, s.CashSource, obs); err != nil {
		return CashSelection{}, err
	}
	result.Linked = true
	result.Observation = EffectiveBudgetCash(s.Input)
	return result, nil
}

// SelectBudgetCash resolves the evidence and applies the choice in the caller's transaction.
// Status reads through the current link. Copy freezes the selected amount in the scenario.
func SelectBudgetCash(tx storage.Writer, id, action, selector string, now time.Time, expectedRevision int64) (CashSelection, error) {
	result, err := selectBudgetCash(tx, id, action, selector, now, expectedRevision)
	if err != nil {
		return CashSelection{}, err
	}
	header, err := storage.Get[storage.ScenarioHeader](tx, storage.K("scenario", result.Scenario))
	if err != nil {
		return CashSelection{}, err
	}
	result.Revision = header.Revision
	return result, nil
}

func selectBudgetCash(tx storage.Writer, id, action, selector string, now time.Time, expectedRevision int64) (CashSelection, error) {
	switch action {
	case "link", "copy":
		if selector == "" {
			selector = "latest"
		}
		switch selector {
		case "latest", "opening", "current":
		default:
			month, err := time.Parse("2006-01", selector)
			if err != nil || month.Year() < 1900 || month.Year() > 2199 {
				return CashSelection{}, contractjson.Invalid(errors.New("month must be YYYY-MM from 1900 through 2199, latest, current or opening"))
			}
		}
	case "unlink", "status":
		if selector != "" {
			return CashSelection{}, contractjson.Invalid(fmt.Errorf("%s does not take a month", action))
		}
	default:
		return CashSelection{}, contractjson.Invalid(errors.New("action must be link, copy, unlink or status"))
	}
	s, err := resolvedScenarioAt(tx, id, false, now)
	if err != nil {
		return CashSelection{}, err
	}
	if expectedRevision > 0 && s.Revision != expectedRevision {
		return CashSelection{}, fmt.Errorf("%w: scenario %q is now revision %d", storage.ErrRevisionConflict, s.ID, s.Revision)
	}
	result := CashSelection{Scenario: s.ID, Observation: EffectiveBudgetCash(s.Input)}
	if action == "unlink" || action == "status" && s.CashSource == "" {
		if err := checkBudgetSnapshot(tx, s); err != nil {
			return CashSelection{}, err
		}
		if action == "unlink" {
			if err := storage.Link(tx, s.ID, ""); err != nil {
				return CashSelection{}, err
			}
		}
		return result, nil
	}
	if action == "status" {
		selector = s.CashSource
	}
	obs, err := budget.CashAt(tx, selector, now)
	if err != nil {
		return CashSelection{}, fmt.Errorf("Budget cash (%s): %w", selector, err)
	}
	if err := applyCash(tx, &s, selector, obs); err != nil {
		return CashSelection{}, err
	}
	switch action {
	case "link":
		err = storage.Link(tx, s.ID, selector)
	case "copy":
		s.CashSource = ""
		err = storage.Write(tx, s, "")
	}
	if err != nil {
		return CashSelection{}, err
	}
	result.Linked = action != "copy"
	result.Observation = EffectiveBudgetCash(s.Input)
	return result, nil
}

// The observation travels with the effective cash assumption in JSON exports
// and stored snapshots. Only scenario.budget_cash_source enables live refresh.
type cashObservation struct {
	Selector string `json:"selector"`
	Kind     string `json:"kind"`
	AsOf     string `json:"asOf"`
	Cents    int64  `json:"amountCents"`
}

func (o cashObservation) String() string {
	return fmt.Sprintf("%s Budget cash of $%s as of %s (selection %s)", o.Kind, cashAmount(o.Cents), o.AsOf, o.Selector)
}

// EffectiveBudgetCash returns a Budget observation only when it describes the effective opening cash.
func EffectiveBudgetCash(raw []byte) *cashObservation {
	var doc struct {
		Cash struct {
			Observation  *cashObservation `json:"budgetObservation"`
			InitialValue float64
		}
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	o := doc.Cash.Observation
	if o == nil || o.AsOf == "" || o.Kind == "" || o.Selector == "" || o.Cents < 0 || float64(o.Cents)/100 != doc.Cash.InitialValue {
		return nil
	}
	return o
}
