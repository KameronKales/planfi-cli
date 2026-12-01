package budget

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"
)

// Demo forecasts a synthetic month's cash without opening a household database.
func Demo(args []string, out io.Writer, machine bool) error {
	flags := flag.NewFlagSet("demo budget", flag.ContinueOnError)
	flags.SetOutput(out)
	payday := flags.Int("payday", 15, "January day when the sample paycheck arrives (1 to 31)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *payday < 1 || *payday > 31 {
		return errors.New("usage: planfi demo budget [-payday DAY]; choose a day from 1 to 31")
	}
	rent := Entry{ID: "rent", Kind: "expense", Name: "Rent", Amount: 120000, Frequency: "once", Start: "2030-01-05"}
	pay := Entry{ID: "pay", Kind: "income", Name: "Paycheck", Amount: 150000, Frequency: "once", Start: fmt.Sprintf("2030-01-%02d", *payday)}
	plan := Plan{
		Balance: &SavedBalance{Balance: Balance{Date: "2030-01-01", Cents: 100000}},
		Entries: []SavedEntry{{Entry: rent}, {Entry: pay}},
	}
	rentDay, _ := time.Parse(time.DateOnly, rent.Start)
	afterRent, err := forecast(plan, rentDay)
	if err != nil {
		return err
	}
	end, err := forecast(plan, time.Date(2030, 1, 31, 0, 0, 0, 0, time.UTC))
	if err != nil {
		return err
	}
	if machine {
		return json.NewEncoder(out).Encode(map[string]any{
			"opening_cents": plan.Balance.Cents, "rent_date": rent.Start, "rent_cents": rent.Amount,
			"pay_date": pay.Start, "pay_cents": pay.Amount, "rent_day_closing_cents": afterRent.Ending,
			"month_end_date": end.Through, "month_end_closing_cents": end.Ending,
		})
	}
	_, err = fmt.Fprintf(out, "Will cash cover rent before payday?\n\n"+
		"January opens with %s. Rent of %s posts January 5.\n"+
		"One paycheck of %s arrives January %d.\n\n"+
		"Cash at the end of January 5     %s\nCash at the end of January 31    %s\n\n"+
		"Change the payday: planfi demo budget -payday 3\nStart your own budget: planfi budget\n",
		currency(plan.Balance.Cents), currency(rent.Amount), currency(pay.Amount), *payday,
		currency(afterRent.Ending), currency(end.Ending))
	return err
}
