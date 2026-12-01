package invest

import (
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/cli"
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
func checkBudgetAlignment(tx *sql.Tx, s storage.Scenario, kind, asOf string) error {
	var recorded string
	err := tx.QueryRow(`SELECT coalesce(max(posted_on),'') FROM account_transfer
		WHERE scenario_id=? AND (from_account='budget' OR to_account='budget')`, s.ID).Scan(&recorded)
	if err != nil {
		return err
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

func checkBudgetSnapshot(tx *sql.Tx, s storage.Scenario) error {
	if snapshot := observationFrom(s.Input); snapshot != nil {
		return checkBudgetAlignment(tx, s, snapshot.Kind, snapshot.AsOf)
	}
	return nil
}

// A forecast gets an in-memory override. The saved independent assumption
// survives linking and unlinking, including unrelated edits made while linked.
func applyCash(tx *sql.Tx, s *storage.Scenario, selector string, obs budget.CashObservation) error {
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
		cash = map[string]json.RawMessage{}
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
	month := flags.String("month", "", "Budget month: YYYY-MM, latest (last reconciled), current, or opening")
	link := flags.Bool("link", false, "Refresh this balance every time a projection runs")
	unlink := flags.Bool("unlink", false, "Restore the scenario's independent assumption")
	status := flags.Bool("status", false, "Show the saved cash source")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *unlink && (*link || *month != "" || *status) || *status && (*link || *month != "") {
		return errors.New("usage: planfi invest use-budget-cash [-plan ID] [-month YYYY-MM|latest|current|opening] [-link] | -unlink | -status")
	}
	if *month == "" {
		*month = "latest"
	}
	var message string
	var receipt struct {
		Scenario    string           `json:"scenario"`
		Linked      bool             `json:"linked"`
		Observation *cashObservation `json:"observation"`
	}
	err := a.transaction(func(tx *sql.Tx) error {
		scenario, err := storage.Resolve(tx, *id)
		if err != nil {
			return err
		}
		s, err := storage.Read(tx, scenario)
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("create or import the Invest scenario first")
		}
		if err != nil {
			return err
		}
		receipt.Scenario = s.ID
		receipt.Observation = observationFrom(s.Input)
		if *unlink {
			if err := checkBudgetSnapshot(tx, s); err != nil {
				return err
			}
			if _, err = tx.Exec("UPDATE scenario SET budget_cash_source=NULL,revision=revision+1 WHERE id=? AND budget_cash_source IS NOT NULL", s.ID); err != nil {
				return err
			}
			message = fmt.Sprintf("Scenario %s uses its own cash assumption.", s.ID)
			return nil
		}
		if *status {
			if s.CashSource == "" {
				message = fmt.Sprintf("Scenario %s uses its own cash assumption.", s.ID)
				if evidence := observationFrom(s.Input); evidence != nil {
					if err := checkBudgetAlignment(tx, s, evidence.Kind, evidence.AsOf); err != nil {
						return err
					}
					message = fmt.Sprintf("Scenario %s uses a snapshot of %s.", s.ID, evidence)
				}
				return nil
			}
			*month = s.CashSource
		}
		obs, err := budget.CashAt(tx, *month, time.Now())
		if err != nil {
			return fmt.Errorf("Budget cash (%s): %w", *month, err)
		}
		if err = applyCash(tx, &s, *month, obs); err != nil {
			return err
		}
		var action string
		switch {
		case *status:
			action = "Linked"
		case *link:
			_, err = tx.Exec("UPDATE scenario SET budget_cash_source=?,revision=revision+1 WHERE id=?", *month, s.ID)
			action = "Linked"
		default:
			s.CashSource = ""
			err = storage.Write(tx, s, "")
			action = "Copied"
		}
		receipt.Observation = observationFrom(s.Input)
		receipt.Linked = *link || *status
		message = fmt.Sprintf("%s %s Budget cash of $%s as of %s for scenario %s (selection %s).", action, obs.Kind, cashAmount(obs.Cents), obs.AsOf, s.ID, *month)
		return err
	})
	if err == nil {
		if a.mode == cli.JSON {
			return json.NewEncoder(out).Encode(receipt)
		}
		_, err = fmt.Fprintln(out, message)
	}
	return err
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

func observationFrom(raw []byte) *cashObservation {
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
