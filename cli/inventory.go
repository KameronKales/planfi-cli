package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/KameronKales/planfi-cli/examples"
	inputcli "github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

type investmentAccountLookup struct {
	Account string `json:"account"`
}

const accountUsage = `Usage: planfi invest accounts COMMAND

  list [--owner NAME] [--custodian NAME] [--kind TYPE] [--search TEXT] [--as-of YYYY-MM-DD]
  show ID|NAME                 Show the account balance, date and optional holdings.
  add ID --name NAME --owner NAME --custodian NAME --kind TYPE [--employer NAME]
         [--balance USD --as-of YYYY-MM-DD] [--opened-on YYYY-MM-DD]
         [--contribution-basis USD] [--beneficiary NAME]
         Repeat --owner for a joint account.
  example                      Print an editable account with two holdings.
  export ID|NAME                Print the current account as a revision-checked save request.
  save [REQUEST.json|-]        Create or update the complete account from JSON.
  history ID                   Show retained statements and corrections.
  interest [REQUEST.json|-]    Credit ordinary bank-sweep interest to settled brokerage cash.
  dividend [REQUEST.json|-]    Record a cash dividend or reinvest it in the paying security.
  split [REQUEST.json|-]       Record a forward or reverse split for all open lots of a security.
  transfer [REQUEST.json|-]   Move a specific lot in kind between two same-owner taxable accounts.
  trade [REQUEST.json|-]       Record a settled equity purchase or specific-lot sale.
  flow [REQUEST.json|-]        Record a deposit, withdrawal or transfer.
  performance [REQUEST.json|-] Measure growth, cumulative time-weighted and annualized personal returns.
  rebalance [REQUEST.json|-]   Preview target allocation and trades from selected account holdings.
  forecast [REQUEST.json|-]    Project selected brokerage, IRA, pretax 401(k), or HSA balances. Set brokerageAllocation.cashAnnualReturn to separate settled cash.

For example, run planfi invest accounts list --owner Finch or
planfi invest accounts show "Former employer plan". Use --json before invest for app output.
Run planfi guide invest for kinds, revisions and forecast source rules.
`

func investmentAccounts(ctx context.Context, path string, args []string, in io.Reader, out io.Writer, mode inputcli.Mode) error {
	action, args := args[0], args[1:]
	if action == "help" || len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, err := io.WriteString(out, accountUsage)
		return err
	}
	if action == "example" {
		if len(args) != 0 {
			return errors.New("usage: planfi invest accounts example")
		}
		_, err := io.WriteString(out, examples.InvestmentAccount)
		return err
	}
	path, err := storage.Path(path)
	if err != nil {
		return err
	}
	switch action {
	case "history":
		if len(args) != 1 {
			return errors.New("usage: planfi invest accounts history ID")
		}
		return withInventoryHistory(ctx, path, args[0], out)
	case "split":
		return operations(ctx, path, append([]string{"post-brokerage-split"}, args...), in, out)
	case "interest":
		return operations(ctx, path, append([]string{"post-brokerage-interest"}, args...), in, out)
	case "dividend":
		return operations(ctx, path, append([]string{"post-brokerage-dividend"}, args...), in, out)
	case "transfer":
		return operations(ctx, path, append([]string{"transfer-brokerage-lot"}, args...), in, out)
	case "trade":
		return operations(ctx, path, append([]string{"post-brokerage-trade"}, args...), in, out)
	case "flow", "performance":
		op := "portfolio-performance"
		if action == "flow" {
			op = "save-investment-flow"
		}
		return operations(ctx, path, append([]string{op}, args...), in, out)
	case "save", "forecast", "rebalance":
		op := "save-investment-account"
		if action == "rebalance" {
			op = "rebalance-with-accounts"
		}
		if action == "forecast" {
			op = "forecast-with-accounts"
		}
		return operations(ctx, path, append([]string{op}, args...), in, out)
	case "list":
		flags := flag.NewFlagSet("accounts list", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		var q planning.InvestmentAccountFilter
		flags.StringVar(&q.AsOf, "as-of", "", "latest retained statement for each account on or before this date")
		flags.StringVar(&q.Owner, "owner", "", "owner")
		flags.StringVar(&q.Institution, "custodian", "", "institution")
		flags.StringVar(&q.Kind, "kind", "", "account kind")
		flags.StringVar(&q.Search, "search", "", "search names, labels and account IDs")
		if err := flags.Parse(args); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("usage: planfi invest accounts list [--owner NAME] [--custodian NAME] [--kind TYPE] [--search TEXT] [--as-of YYYY-MM-DD]")
		}
		h, err := planning.Open(ctx, path)
		if err != nil {
			return err
		}
		defer h.Close()
		inventory, err := h.InvestmentAccounts(ctx, q)
		if err != nil {
			return err
		}
		if mode == inputcli.JSON {
			return json.NewEncoder(out).Encode(inventory)
		}
		return printInventory(out, inventory)
	case "show", "export":
		if len(args) == 0 {
			return errors.New("supply an account ID or name from planfi invest accounts list")
		}
		h, err := planning.Open(ctx, path)
		if err != nil {
			return err
		}
		defer h.Close()
		d, err := h.InvestmentAccount(ctx, strings.Join(args, " "))
		if err != nil {
			return err
		}
		if action == "export" {
			request := planning.SaveInvestmentAccountRequest{Account: d.Account, Revision: d.Revision, NativeStatement: d.NativeStatement}
			if request.NativeStatement != nil {
				// Editing a quote should derive a new USD valuation from the
				// exported native evidence, without retaining the old USD total.
				request.Account.Balance = planning.Balance{}
			}
			return json.NewEncoder(out).Encode(request)
		}
		if mode == inputcli.JSON {
			return json.NewEncoder(out).Encode(d)
		}
		return printAccount(out, d)
	case "add":
		if len(args) == 0 {
			return errors.New("supply a stable ID and account fields; run planfi invest accounts help")
		}
		q := planning.SaveInvestmentAccountRequest{}
		q.Account.ID = args[0]
		flags := flag.NewFlagSet("accounts add", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		flags.StringVar(&q.Account.Name, "name", "", "account display name")
		flags.Func("owner", "account owner; may repeat", func(v string) error { q.Account.Owners = append(q.Account.Owners, v); return nil })
		flags.StringVar(&q.Account.Institution, "custodian", "", "custodian or institution")
		flags.StringVar(&q.Account.Kind, "kind", "", "account kind")
		flags.StringVar(&q.Account.Employer, "employer", "", "plan sponsor")
		flags.StringVar(&q.Account.AsOf, "as-of", "", "statement date")
		flags.StringVar(&q.Account.OpenedOn, "opened-on", "", "account opening date")
		flags.StringVar(&q.Account.Beneficiary, "beneficiary", "", "designated 529 beneficiary")
		balance := flags.String("balance", "", "statement balance in USD")
		contributionBasis := flags.String("contribution-basis", "", "529 cumulative contribution basis in USD")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("unexpected extra argument; quote names containing spaces")
		}
		if *balance != "" {
			value, err := planning.ParseUSD(*balance)
			if err != nil {
				return contractjson.At("balance", err)
			}
			q.Account.Balance = planning.KnownBalance(value)
		}
		if *contributionBasis != "" {
			value, err := planning.ParseUSD(*contributionBasis)
			if err != nil {
				return contractjson.At("contributionBasis", err)
			}
			q.Account.ContributionBasis = &value
		}
		h, err := planning.Open(ctx, path)
		if err != nil {
			return err
		}
		defer h.Close()
		d, err := h.SaveInvestmentAccount(ctx, q)
		if err != nil {
			return err
		}
		if mode == inputcli.JSON {
			return json.NewEncoder(out).Encode(d)
		}
		return printAccount(out, d)
	default:
		return inputcli.UnknownName("account action", action, "planfi invest accounts", []string{"list", "show", "add", "export", "save", "example", "forecast", "history", "flow", "transfer", "trade", "dividend", "interest", "split", "performance", "setup"}, "planfi invest accounts help")
	}
}

func displayedBalance(b planning.Balance) string {
	if v, ok := b.Value(); ok {
		return "$" + v.String()
	}
	return "unknown"
}

func withInventoryHistory(ctx context.Context, path, id string, out io.Writer) error {
	raw, err := json.Marshal(investmentAccountLookup{Account: id})
	if err != nil {
		return err
	}
	return operations(ctx, path, []string{"investment-valuations"}, strings.NewReader(string(raw)), out)
}

func printInventory(out io.Writer, inventory planning.InvestmentInventory) error {
	if len(inventory.Accounts) == 0 {
		_, err := fmt.Fprintln(out, "No matching accounts. Run planfi invest accounts add or adjust your filters.")
		return err
	}
	w := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "ACCOUNT\tID\tOWNER\tCUSTODIAN\tTYPE\tBALANCE\tAS OF")
	for _, detail := range inventory.Accounts {
		a := detail.Account
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", a.Name, a.ID, strings.Join(a.Owners, ", "), a.Institution, a.Kind, displayedBalance(a.Balance), a.AsOf)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	for _, group := range inventory.ByInstitution {
		fmt.Fprintf(out, "%s: $%s recorded, %d unknown\n", group.Institution, group.KnownBalanceTotal, group.UnknownBalanceCount)
	}
	_, err := fmt.Fprintf(out, "Total of known balances: $%s (%d unknown)\n", inventory.KnownBalanceTotal, inventory.UnknownBalanceCount)
	return err
}

func printAccount(out io.Writer, d planning.InvestmentAccountDetail) error {
	a := d.Account
	fmt.Fprintf(out, "%s (%s)\n%s · %s · %s\n", a.Name, a.ID, strings.Join(a.Owners, ", "), a.Institution, a.Kind)
	if a.Employer != "" {
		fmt.Fprintln(out, "Employer:", a.Employer)
	}
	if a.Beneficiary != "" {
		fmt.Fprintln(out, "Beneficiary:", a.Beneficiary)
	}
	if a.OpenedOn != "" {
		fmt.Fprintln(out, "Opened:", a.OpenedOn)
	}
	fmt.Fprintf(out, "Balance: %s", displayedBalance(a.Balance))
	if a.AsOf != "" {
		fmt.Fprint(out, " as of ", a.AsOf)
	}
	fmt.Fprintln(out)
	if a.ContributionBasis != nil {
		fmt.Fprintf(out, "Contribution basis: $%s\n", a.ContributionBasis)
	}
	if n := d.NativeStatement; n != nil {
		fmt.Fprintf(out, "Statement quantity: %s %s", n.Amount, n.Currency)
		if q := n.Quote; q != nil {
			fmt.Fprintf(out, " at %s %s/%s, %s (%s)", q.Rate, q.QuoteCurrency, q.BaseCurrency, q.Date, q.Source)
		} else {
			fmt.Fprint(out, " (no exchange rate supplied)")
		}
		fmt.Fprintln(out)
	}
	if len(a.Holdings) == 0 {
		fmt.Fprintln(out, "Holdings have not been itemized.")
	} else {
		for _, holding := range a.Holdings {
			label := holding.Name
			if holding.Symbol != "" {
				label += " (" + holding.Symbol + ")"
			}
			if holding.Lot != nil {
				label += fmt.Sprintf(" · %s shares · lot %s · basis $%s", holding.Lot.Quantity(), holding.Lot.ID, holding.CostBasis)
			}
			fmt.Fprintf(out, "  %s: $%s\n", label, holding.Value)
		}
		fmt.Fprintf(out, "Itemized value: $%s\nBalance less itemized value: %s (%s)\n", d.ItemizedValue, displayedBalance(d.UnitemizedBalance), d.HoldingsStatus)
	}
	if d.Transfer != nil {
		fmt.Fprintf(out, "In-kind transfer %s: %s shares of %s from %s to %s, carrying $%s basis\n", d.Transfer.Transfer.ID, d.Transfer.Transfer.Shares.String(), d.Transfer.Symbol, d.Transfer.Transfer.FromAccount, d.Transfer.Transfer.ToAccount, d.Transfer.AllocatedBasis)
	}
	if d.Split != nil {
		fmt.Fprintf(out, "Split %s (%s), %d new for %d old shares across %d lots\n", d.Split.Split.ID, d.Split.Split.Symbol, d.Split.Split.NewShares, d.Split.Split.OldShares, len(d.Split.Lots))
	}
	if d.Interest != nil {
		fmt.Fprintf(out, "Interest %s, credited $%s to settled USD cash\n", d.Interest.Interest.ID, d.Interest.CashChange)
	}
	if d.Dividend != nil {
		fmt.Fprintf(out, "Dividend %s (%s), income $%s, cash change $%s, reinvested basis $%s\n", d.Dividend.Dividend.ID, d.Dividend.Dividend.Symbol, d.Dividend.Dividend.Amount, d.Dividend.CashChange, d.Dividend.ReinvestedBasis)
	}
	if d.Execution != nil {
		fmt.Fprintf(out, "Execution %s (%s), cash change $%s, realized gain $%s", d.Execution.Trade.ID, d.Execution.Trade.Side, d.Execution.CashChange, d.Execution.RealizedGain)
		if d.Execution.Term != "" {
			fmt.Fprintf(out, " (%s-term, acquired %s)", d.Execution.Term, d.Execution.Acquired)
		}
		fmt.Fprintln(out)
	}
	_, err := fmt.Fprintf(out, "Revision: %s\n", d.Revision)
	return err
}
