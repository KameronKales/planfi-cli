package budget

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/cli"
)

type budgetSession struct {
	ctx  context.Context
	path string
	in   *bufio.Scanner
	out  io.Writer
}

func (s budgetSession) call(name string, input, output any) error {
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	args := []string{name, "-"}
	if s.path != "" {
		args = append([]string{"-db", s.path}, args...)
	}
	var encoded bytes.Buffer
	if err = Run(s.ctx, args, bytes.NewReader(data), &encoded); err != nil {
		return err
	}
	if output == nil {
		return nil
	}
	return json.Unmarshal(encoded.Bytes(), output)
}
func (s budgetSession) ask(label string) (string, error) {
	fmt.Fprint(s.out, label, " ")
	if !s.in.Scan() {
		if err := s.in.Err(); err != nil {
			return "", err
		}
		return "", io.EOF
	}
	return strings.TrimSpace(s.in.Text()), nil
}
func (s budgetSession) day(label string) (string, error) {
	today := time.Now().Format(time.DateOnly)
	for {
		v, err := s.ask(label + " [" + today + "]:")
		if err != nil {
			return "", err
		}
		if v == "" {
			return today, nil
		}
		if _, err = date(v); err == nil {
			return v, nil
		}
		fmt.Fprintln(s.out, "Use a date in YYYY-MM-DD format.")
	}
}

func parseDollars(raw string) (int64, error) {
	negative := strings.HasPrefix(raw, "-")
	raw = strings.TrimPrefix(raw, "-")
	whole, fraction, _ := strings.Cut(raw, ".")
	if whole == "" || len(fraction) > 2 || strings.Trim(whole+fraction, "0123456789") != "" {
		return 0, errors.New("enter dollars with up to two decimal places")
	}
	cents, err := strconv.ParseInt(whole+fraction+strings.Repeat("0", 2-len(fraction)), 10, 64)
	if err != nil || cents > maxAmount {
		return 0, errors.New("amount exceeds supported range")
	}
	if negative {
		return -cents, nil
	}
	return cents, nil
}
func (s budgetSession) amount(label string, positive bool) (int64, error) {
	for {
		text, err := s.ask(label)
		if err != nil {
			return 0, err
		}
		cents, err := parseDollars(text)
		if err == nil && (!positive || cents > 0) {
			return cents, nil
		}
		fmt.Fprintln(s.out, "Enter an amount in dollars, such as 125.50. Income and bills must be positive.")
	}
}
func currency(cents int64) string {
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	return fmt.Sprintf("%s$%d.%02d", sign, cents/100, cents%100)
}
func (s budgetSession) addEntry(kind string) error {
	name, err := s.ask("Name:")
	if err != nil {
		return err
	}
	amount, err := s.amount("Dollars per occurrence:", true)
	if err != nil {
		return err
	}
	start, err := s.day("First posting date")
	if err != nil {
		return err
	}
	options := "once/weekly/monthly/quarterly/annual"
	if kind == "income" {
		options += "/biweekly/semimonthly"
	}
	frequency, err := s.ask("Frequency (" + options + ") [monthly]:")
	if err != nil {
		return err
	}
	if frequency == "" {
		frequency = "monthly"
	}
	var id [8]byte
	if _, err = rand.Read(id[:]); err != nil {
		return err
	}
	e := Entry{ID: "entry-" + hex.EncodeToString(id[:]), Name: name, Kind: kind, Amount: amount, Frequency: frequency, Start: start}
	if frequency == "semimonthly" {
		days, err := s.ask("Two pay days, separated by a space (e.g. 1 15):")
		if err != nil {
			return err
		}
		for _, part := range strings.Fields(days) {
			n, err := strconv.Atoi(part)
			if err != nil {
				return errors.New("pay days must be integers")
			}
			e.PayDays = append(e.PayDays, n)
		}
	}
	return s.call("save-entry", e, nil)
}
func (s budgetSession) report(month string) error {
	var result MonthlyOverview
	if err := s.call("monthly-overview", overviewInput{Month: month}, &result); err != nil {
		return err
	}
	fmt.Fprintf(s.out, "\n%s   Income %s   Expenses %s   Net %s\n", result.Month, currency(result.Income), currency(result.Expenses), currency(result.Net))
	if result.Transfers != 0 {
		fmt.Fprintln(s.out, "Net internal transfers", currency(result.Transfers))
	}
	if c := result.Check; c != nil {
		variance := currency(c.Variance)
		if c.Variance > 0 {
			variance = "+" + variance
		}
		fmt.Fprintln(s.out, "Originally projected closing cash", currency(c.Projected))
		fmt.Fprintln(s.out, "Confirmed closing cash", currency(c.Actual))
		fmt.Fprintln(s.out, "Variance", variance)
	} else if result.Closing != nil {
		fmt.Fprintln(s.out, "Projected closing cash", currency(*result.Closing))
	}
	for _, line := range result.Bills {
		fmt.Fprintf(s.out, "  %s  %s\n", line.Name, currency(line.Amount))
	}
	return nil
}

// Reuse the revision from the month shown to the user, so competing
// corrections cannot replace a newly confirmed balance.
func (s budgetSession) confirm(month string) error {
	var overview MonthlyOverview
	if err := s.call("monthly-overview", overviewInput{Month: month}, &overview); err != nil {
		return err
	}
	last, err := date(month + "-01")
	if err != nil {
		return err
	}
	last = last.AddDate(0, 1, -1)
	if last.Format(time.DateOnly) > time.Now().In(budgetZone).Format(time.DateOnly) {
		return errors.New("choose a completed month with Show month")
	}
	if overview.Closing == nil {
		return errors.New("select a month covered by your Budget forecast")
	}
	input := closeInput{Month: month}
	if overview.Check != nil {
		input.Revision = overview.Check.Revision
		fmt.Fprintln(s.out, "Previously confirmed", currency(overview.Check.Actual))
	} else {
		fmt.Fprintln(s.out, "Projected closing cash", currency(*overview.Closing))
	}
	input.Actual, err = s.amount("Actual closing cash on "+last.Format(time.DateOnly)+" in dollars:", false)
	if err != nil {
		return err
	}
	return s.call("confirm-month-end", input, nil)
}

func start(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	s := budgetSession{ctx, path, cli.Lines(in), out}
	fmt.Fprintln(out, "PlanFi Budget · Cash-flow planner")
	var plan Plan
	if err := s.call("list-plan", listInput{}, &plan); err != nil {
		return err
	}
	if plan.Balance == nil {
		day, err := s.day("Opening cash date")
		if err != nil {
			return err
		}
		cash, err := s.amount("Opening cash in dollars:", false)
		if err != nil {
			return err
		}
		if err = s.call("set-starting-cash", Balance{Date: day, Cents: cash}, nil); err != nil {
			return err
		}
		plan.Balance = &SavedBalance{Balance: Balance{Date: day, Cents: cash}}
	}
	month := max(time.Now().Format("2006-01"), plan.Balance.Date[:7])
	if err := s.report(month); err != nil {
		return err
	}
	for {
		choice, err := s.ask("\n1 Add income   2 Add bill   3 Show month   4 Exit   5 Confirm selected month-end\nChoice [4]:")
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch choice {
		case "", "4":
			return nil
		case "1":
			err = s.addEntry("income")
		case "2":
			err = s.addEntry("expense")
		case "5":
			err = s.confirm(month)
		case "3":
			var value string
			value, err = s.ask("Month [" + month + "]:")
			if err == nil && value != "" {
				if _, err = date(value + "-01"); err == nil {
					month = value
				}
			}
		default:
			fmt.Fprintln(out, "Choose 1, 2, 3, 4 or 5.")
			continue
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			fmt.Fprintln(out, err)
			continue
		}
		if err = s.report(month); err != nil {
			fmt.Fprintln(out, err)
		}
	}
}
