package invest

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"sort"
	"time"

	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

type accountTransfer struct {
	ID       string `json:"id"`
	Scenario string `json:"scenario"`
	Date     string `json:"posted_on"`
	From     string `json:"from_account"`
	To       string `json:"to_account"`
	Amount   int64  `json:"amount_cents"`
}

type storedTransfer struct {
	Scenario string `json:"scenario_id"`
	Date     string `json:"posted_on"`
	From     string `json:"from_account"`
	To       string `json:"to_account"`
	Amount   int64  `json:"amount_cents"`
}

func transfers(tx storage.Reader, scenario string) ([]accountTransfer, error) {
	rows, err := storage.Scan(tx, "transfer")
	if err != nil {
		return nil, err
	}
	out := []accountTransfer{}
	for _, r := range rows {
		var t storedTransfer
		if err := json.Unmarshal(r.Value, &t); err != nil {
			return nil, err
		}
		if t.Scenario == scenario {
			out = append(out, accountTransfer{r.Parts[0], scenario, t.Date, t.From, t.To, t.Amount})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out, nil
}
func postingDates(tx storage.Reader, id string) (string, string, error) {
	rows, err := tx.Scan("v1/statement", storage.ScanOptions{Prefix: []string{id}, Reverse: true, Limit: 1})
	if err != nil {
		return "", "", err
	}
	var statement, transfer string
	if len(rows) > 0 {
		statement = rows[0].Parts[1]
	}
	list, err := transfers(tx, id)
	if len(list) > 0 {
		transfer = list[len(list)-1].Date
	}
	return statement, transfer, err
}

var transferID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,79}$`)

func (a app) transfer(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("transfer", flag.ContinueOnError)
	var t accountTransfer
	var id, amount string
	flags.StringVar(&id, "plan", "", "Scenario ID")
	flags.StringVar(&t.ID, "id", "", "Stable transfer ID (use it again when retrying)")
	flags.StringVar(&t.Date, "on", "", "Date posted, YYYY-MM-DD")
	flags.StringVar(&t.From, "from", "", "Source account: cash, budget or brokerage")
	flags.StringVar(&t.To, "to", "", "Destination account: cash, budget or brokerage")
	flags.StringVar(&amount, "amount", "", "Positive USD amount, at most two decimal places")
	list := flags.Bool("list", false, "List transfers for the selected scenario")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("usage: planfi invest transfer [-plan ID] -id REF -on YYYY-MM-DD -from cash|budget|brokerage -to ACCOUNT -amount USD")
	}
	if *list {
		if t.ID != "" || t.Date != "" || t.From != "" || t.To != "" || amount != "" {
			return errors.New("-list accepts only -plan")
		}
		return a.listTransfers(id, out)
	}
	if !transferID.MatchString(t.ID) {
		return errors.New("supply a stable -id with 1–80 lowercase letters, numbers, dots, dashes or underscores")
	}
	if err := postingDate(t.Date); err != nil {
		return err
	}
	valid := (t.From == "cash" || t.From == "budget") && t.To == "brokerage" || t.From == "brokerage" && (t.To == "cash" || t.To == "budget")
	if !valid {
		return errors.New("choose a transfer between cash or budget and brokerage")
	}
	cents, err := dollarsToCents(amount)
	if err != nil {
		return err
	}
	if cents == 0 || cents > maxTransferCents {
		return errors.New("transfer amount must be above zero and at most 100 million USD")
	}
	t.Amount = cents
	already := false
	err = a.transaction(func(tx storage.Writer) error {
		s, err := resolveAccountScenario(tx, id)
		if err != nil {
			return err
		}
		t.Scenario = s.ID
		rec, err := storage.Get[storedTransfer](tx, storage.K("transfer", t.ID))
		prior := accountTransfer{t.ID, rec.Scenario, rec.Date, rec.From, rec.To, rec.Amount}
		if err == nil {
			if prior != t {
				return errors.New("transfer ID is already used for different terms; inspect transfer -list")
			}
			already = true
			return nil
		}
		if !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		lastStatement, lastTransfer, err := postingDates(tx, s.ID)
		if err != nil {
			return err
		}
		data, err := readAccountData(s.Input)
		if err != nil {
			return err
		}
		inherited, err := data.inheritedBudgetTransferDate()
		if err != nil {
			return err
		}
		lastTransfer = max(lastTransfer, inherited)
		lastStatement = max(lastStatement, data.lastStatementDate())
		if t.Date <= lastStatement {
			return fmt.Errorf("the brokerage closing statement on %s already covers this date", lastStatement)
		}
		if t.Date < lastTransfer {
			return fmt.Errorf("record transfers in posting order; the latest is dated %s", lastTransfer)
		}
		brokerDelta := t.Amount
		if t.From == "brokerage" {
			brokerDelta = -brokerDelta
		}
		if err = shiftBalance(data.stocks, brokerDelta); err != nil {
			return fmt.Errorf("brokerage: %w", err)
		}
		if t.From == "budget" || t.To == "budget" {
			if s.CashSource == "" {
				return errors.New("this scenario owns its cash; choose cash or first link a Budget month with use-budget-cash -link")
			}
			before, err := budget.CashAt(tx, s.CashSource, time.Now())
			if err != nil {
				return err
			}
			if before.AsOf < t.Date || before.Kind != "projected" {
				return errors.New("link a projected Budget month that includes the posting before making a Budget transfer")
			}
			if err = budget.PostTransfer(tx, budget.Transfer{ID: t.ID, Date: t.Date, Scenario: s.ID, CashChange: -brokerDelta}); err != nil {
				return err
			}
			after, err := budget.CashAt(tx, s.CashSource, time.Now())
			if err != nil {
				return err
			}
			if after.Cents != before.Cents-brokerDelta || after.Cents < 0 {
				return errors.New("transfer would overdraw linked cash or fall outside the selected Budget period")
			}
			date, err := json.Marshal(t.Date)
			if err != nil {
				return err
			}
			data.stocks["budgetTransferAsOf"] = date
		} else {
			if s.CashSource != "" {
				return errors.New("Budget owns the effective cash balance; choose budget or unlink to use independent cash")
			}
			var lastCash struct{ AsOf string }
			for _, field := range []string{"manualObservation", "budgetObservation"} {
				if evidence := data.cash[field]; evidence != nil {
					if err := json.Unmarshal(evidence, &lastCash); err != nil {
						return err
					}
					if t.Date <= lastCash.AsOf {
						return fmt.Errorf("the cash balance on %s already covers this date", lastCash.AsOf)
					}
				}
			}
			data.ensureCash()
			if err = shiftBalance(data.cash, -brokerDelta); err != nil {
				return fmt.Errorf("cash: %w", err)
			}
			delete(data.cash, "budgetObservation")
			delete(data.cash, "manualObservation")
		}
		if err = data.write(tx, s); err != nil {
			return err
		}
		err = storage.Put(tx, storage.K("transfer", t.ID), storedTransfer{t.Scenario, t.Date, t.From, t.To, t.Amount})
		return err
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(struct {
		accountTransfer
		Already bool `json:"already_posted"`
	}{t, already})
}

func (a app) listTransfers(id string, out io.Writer) error {
	result := []accountTransfer{}
	err := a.view(func(tx storage.Reader) error {
		s, err := resolveAccountScenario(tx, id)
		if err != nil {
			return err
		}
		result, err = transfers(tx, s.ID)
		return err
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
