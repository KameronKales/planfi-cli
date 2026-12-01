package invest

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/internal/validation"
	"github.com/KameronKales/planfi-cli/quotes"
)

type accountData struct {
	document     map[string]json.RawMessage
	cash, stocks map[string]json.RawMessage
}

func readAccountData(raw []byte) (accountData, error) {
	var a accountData
	if err := json.Unmarshal(raw, &a.document); err != nil {
		return a, err
	}
	for key, part := range map[string]*map[string]json.RawMessage{"cash": &a.cash, "stocks": &a.stocks} {
		if v := a.document[key]; v != nil {
			if err := json.Unmarshal(v, part); err != nil {
				return a, err
			}
		}
		if *part == nil && key == "stocks" {
			*part = map[string]json.RawMessage{}
		}
	}
	return a, nil
}

// A missing cash account has no investment assumptions. Create it only when
// an observation or transfer actually introduces a cash balance.
func zeroCashAccount() map[string]json.RawMessage {
	return map[string]json.RawMessage{
		"initialValue": json.RawMessage("0"), "monthlyContribution": json.RawMessage("0"), "annualAppreciationRate": json.RawMessage("0"),
	}
}

func (a *accountData) ensureCash() {
	if a.cash == nil {
		a.cash = zeroCashAccount()
	}
}

func (a accountData) write(tx storage.Writer, s storage.Scenario) error {
	var err error
	if a.cash != nil {
		if a.document["cash"], err = json.Marshal(a.cash); err != nil {
			return err
		}
	}
	if a.document["stocks"], err = json.Marshal(a.stocks); err != nil {
		return err
	}
	if s.Input, err = json.Marshal(a.document); err != nil {
		return err
	}
	if _, err = validation.Parse("NetWorthInputSchema", s.Input); err != nil {
		return err
	}
	return storage.Write(tx, s, "")
}

func resolveAccountScenario(tx storage.Reader, id string) (storage.Scenario, error) {
	resolved, err := storage.Resolve(tx, id)
	if err != nil {
		return storage.Scenario{}, err
	}
	s, err := storage.Read(tx, resolved)
	if errors.Is(err, storage.ErrNotFound) && !errors.Is(err, storage.ErrScenarioArchived) {
		return s, &missingScenario{id: resolved}
	}
	return s, err
}

const maxTransferCents = int64(100_000_000_00)

var dollarPattern = regexp.MustCompile(`^[0-9]+(?:\.[0-9]{1,2})?$`)

func dollarsToCents(s string) (int64, error) {
	if !dollarPattern.MatchString(s) {
		return 0, errors.New("supply nonnegative USD with at most two decimal places")
	}
	whole, frac, _ := strings.Cut(s, ".")
	cents, err := strconv.ParseInt(whole+(frac + "00")[:2], 10, 64)
	if err != nil || cents > 100_000_000_000_000 {
		return 0, errors.New("USD amount outside the supported range")
	}
	return cents, nil
}

func postingDate(s string) error {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil || d.Year() < 1900 || d.Year() > 2199 || s > time.Now().Format(time.DateOnly) {
		return errors.New("use a posted date in YYYY-MM-DD format on or before today")
	}
	return nil
}

type position struct {
	Ticker string   `json:"ticker"`
	Shares *float64 `json:"shares"`
	Price  *float64 `json:"price,omitempty"`
}
type pricedPosition struct {
	Ticker    string  `json:"ticker"`
	Shares    float64 `json:"shares"`
	Price     float64 `json:"price"`
	QuoteAsOf string  `json:"quoteAsOf,omitempty"`
}
type statement struct {
	AsOf            string           `json:"asOf"`
	TotalCents      int64            `json:"totalCents"`
	HoldingsCents   int64            `json:"holdingsCents"`
	UnitemizedCents int64            `json:"unitemizedCents"`
	Positions       []pricedPosition `json:"positions"`
}

func readPositions(raw []byte) ([]position, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var positions []position
	if err := json.Unmarshal(raw, &positions); err != nil {
		return nil, err
	}
	if positions == nil {
		return nil, errors.New("supply holdings as a JSON array (use [] for no tracked shares)")
	}
	for i := range positions {
		p := &positions[i]
		var err error
		p.Ticker, err = quotes.NormalizeSymbol(p.Ticker)
		if err != nil {
			return nil, err
		}
		if p.Shares == nil || *p.Shares < 0 {
			return nil, fmt.Errorf("%s needs a nonnegative share count", p.Ticker)
		}
		if p.Price != nil && *p.Price <= 0 {
			return nil, fmt.Errorf("%s needs a positive statement price", p.Ticker)
		}
	}
	return positions, nil
}

func valuePositions(tx storage.Reader, items []position, asOf string) ([]pricedPosition, int64, error) {
	result := []pricedPosition{}
	var total float64
	seen := map[string]float64{}
	for _, p := range items {
		row := pricedPosition{Ticker: p.Ticker, Shares: *p.Shares}
		if row.Shares > 0 {

			if p.Price != nil && asOf != "" {
				row.Price, row.QuoteAsOf = *p.Price, asOf
			} else {
				q, err := storage.Get[storage.Quote](tx, storage.K("quote", row.Ticker))
				row.Price = q.Price
				if errors.Is(err, storage.ErrNotFound) {
					return nil, 0, fmt.Errorf("missing quote for %s; enter a price on the holding or run planfi invest quote", p.Ticker)
				}
				if err != nil {
					return nil, 0, err
				}
				if q.AsOf != nil {
					row.QuoteAsOf = *q.AsOf
				}
				if asOf != "" && !strings.HasPrefix(row.QuoteAsOf, asOf) {
					return nil, 0, fmt.Errorf("%s needs a statement price for %s; pass -holdings with price or enter a quote dated that day", p.Ticker, asOf)
				}
			}
			if prior, ok := seen[p.Ticker]; ok && prior != row.Price {
				return nil, 0, fmt.Errorf("inconsistent prices for %s", p.Ticker)
			}
			seen[p.Ticker] = row.Price
			total += row.Shares * row.Price
		}
		result = append(result, row)
	}
	if math.IsInf(total, 0) || total > 1e12 {
		return nil, 0, errors.New("holdings exceed the supported statement value")
	}
	return result, int64(math.Round(total * 100)), nil
}

// Shift a JSON dollar amount by whole cents, preserving any earlier sub-cent
// precision. Both operands are finite decimals so the rational terminates.
func shiftBalance(account map[string]json.RawMessage, delta int64) error {
	src := string(account["initialValue"])
	if src == "" {
		src = "0"
	}
	current, ok := new(big.Rat).SetString(src)
	if !ok {
		return errors.New("invalid starting balance")
	}
	current.Add(current, big.NewRat(delta, 100))
	if current.Sign() < 0 {
		return errors.New("insufficient available balance")
	}
	scale := 0
	den := new(big.Int).Set(current.Denom())
	for _, factor := range []int64{2, 5} {
		n := 0
		for new(big.Int).Mod(den, big.NewInt(factor)).Sign() == 0 {
			den.Quo(den, big.NewInt(factor))
			n++
		}
		scale = max(scale, n)
	}
	if den.Cmp(big.NewInt(1)) != 0 {
		return errors.New("unsupported fractional starting balance")
	}
	account["initialValue"] = json.RawMessage(current.FloatString(scale))
	return nil
}

func (a accountData) lastStatementDate() string {
	var s struct {
		AsOf string `json:"asOf"`
	}
	if json.Unmarshal(a.stocks["statement"], &s) == nil {
		if _, err := time.Parse(time.DateOnly, s.AsOf); err == nil {
			return s.AsOf
		}
	}
	return ""
}
func (a accountData) inheritedBudgetTransferDate() (string, error) {
	raw := a.stocks["budgetTransferAsOf"]
	if raw == nil {
		return "", nil
	}
	var date string
	if err := json.Unmarshal(raw, &date); err != nil {
		return "", err
	}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return "", fmt.Errorf("invalid brokerage Budget transfer date %q", date)
	}
	return date, nil
}

func reconcileStatement(tx storage.Writer, s storage.Scenario, a accountData, date string, total int64, holdings []byte) (statement, error) {
	var obs statement
	if err := postingDate(date); err != nil {
		return obs, err
	}
	stmt, tr, err := postingDates(tx, s.ID)
	if err != nil {
		return obs, err
	}
	latest := max(stmt, tr)
	posting, err := a.inheritedBudgetTransferDate()
	if err != nil {
		return obs, err
	}
	latest = max(latest, a.lastStatementDate(), posting)
	if date < latest {
		return obs, fmt.Errorf("statement predates the latest account posting or statement on %s", latest)
	}
	newPositions := holdings != nil
	if !newPositions {
		holdings = a.stocks["individualHoldings"]
	}
	items, err := readPositions(holdings)
	if err != nil {
		return obs, err
	}
	if !newPositions {
		// Historic plan extensions can contain an undated price. Only an
		// explicitly supplied statement price or a same-day quote is evidence.
		for i := range items {
			items[i].Price = nil
		}
	}
	positions, priced, err := valuePositions(tx, items, date)
	if err != nil {
		return obs, err
	}
	if priced > total {
		return obs, fmt.Errorf("tracked holdings total %d cents and exceed the statement by %d cents; correct shares, prices or statement total", priced, priced-total)
	}
	obs = statement{date, total, priced, total - priced, positions}
	raw, err := json.Marshal(obs)
	if err != nil {
		return obs, err
	}
	a.stocks["statement"] = raw
	a.stocks["initialValue"] = json.RawMessage(cashAmount(obs.UnitemizedCents))
	if newPositions {
		clean := make([]position, len(items))
		for i, p := range items {
			if p.Price != nil && *p.Shares > 0 {
				asOf := date + "T00:00:00.000000000Z"
				_, err = putQuote(tx, p.Ticker, storage.Quote{Price: *p.Price, AsOf: &asOf, Source: "brokerage-statement"}, true)
				if err != nil {
					return obs, err
				}
			}
			p.Price = nil
			clean[i] = p
		}
		a.stocks["individualHoldings"], err = json.Marshal(clean)
		if err != nil {
			return obs, err
		}
	}
	if err = storage.Put(tx, storage.K("statement", s.ID, date), storage.Statement{JSON: string(raw)}); err != nil {
		return obs, err
	}
	return obs, nil
}

func (a app) accounts(args []string, in io.Reader, out io.Writer) error {
	setup := len(args) > 0 && args[0] == "setup"
	if setup {
		args = args[1:]
	}
	flags := flag.NewFlagSet("accounts", flag.ContinueOnError)
	id := flags.String("plan", "", "Scenario ID")
	amount := flags.String("statement", "", "Brokerage statement total in USD including tracked shares")
	date := flags.String("as-of", "", "Statement closing date")
	file := flags.String("holdings", "", "Replace holdings from a JSON array of ticker, shares and optional statement price")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("usage: planfi invest accounts [setup] [-plan ID] [-statement USD -as-of DATE [-holdings FILE]]")
	}
	if setup {
		if *amount != "" || *date != "" || *file != "" {
			return errors.New("use setup interactively or pass a statement with flags")
		}
		if a.mode.NoPrompts() {
			return fmt.Errorf("%w; use invest accounts -statement USD -as-of DATE", cli.ErrInteractive)
		}
		return a.accountSetup(*id, cli.Lines(in), out, "", nil)
	}
	if *amount != "" || *date != "" || *file != "" {
		total, err := dollarsToCents(*amount)
		if err != nil {
			return err
		}
		if err = postingDate(*date); err != nil {
			return err
		}
		var holdings []byte
		if *file != "" {
			if *file == "-" {
				holdings, err = io.ReadAll(in)
			} else {
				holdings, err = os.ReadFile(*file)
			}
			if err != nil {
				return err
			}
			if len(holdings) == 0 {
				return errors.New("holdings file is empty")
			}
		}
		return a.statement(*id, *date, total, holdings, out, nil)
	}
	var report map[string]any
	err := a.transaction(func(tx storage.Writer) error {
		s, err := resolveAccountScenario(tx, *id)
		if err != nil {
			return err
		}
		data, err := readAccountData(s.Input)
		if err != nil {
			return err
		}
		items, err := readPositions(data.stocks["individualHoldings"])
		if err != nil {
			return err
		}
		positions, cents, err := valuePositions(tx, items, "")
		if err != nil {
			return err
		}
		initial := data.stocks["initialValue"]
		if initial == nil {
			initial = json.RawMessage("0")
		}
		var unitemized float64
		if err = json.Unmarshal(initial, &unitemized); err != nil {
			return err
		}
		independent := data.cash["initialValue"]
		if independent == nil {
			independent = json.RawMessage("0")
		}
		cash := map[string]any{"source": "invest", "effective_usd": independent, "independent_usd": independent}
		if s.CashSource != "" {
			cash["source"] = "budget"
			cash["selector"] = s.CashSource
			obs, err := budget.CashAt(tx, s.CashSource, time.Now())
			if err != nil {
				return err
			}
			if err := checkBudgetAlignment(tx, s, obs.Kind, obs.AsOf); err != nil {
				return err
			}
			cash["effective_usd"] = json.RawMessage(cashAmount(obs.Cents))
			cash["as_of"] = obs.AsOf
			cash["basis"] = obs.Kind
		} else if err := checkBudgetSnapshot(tx, s); err != nil {
			return err
		}
		report = map[string]any{"scenario": s.ID, "cash": cash, "brokerage": map[string]any{"source": "invest", "unitemized_usd": initial, "holdings_cents": cents, "positions": positions, "estimated_total_cents": int64(math.Round(unitemized*100)) + cents, "last_statement": data.stocks["statement"]}}
		return nil
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(report)
}

func (a app) statement(id, date string, total int64, holdings []byte, out io.Writer, seed *storage.Scenario) error {
	var obs statement
	err := a.transaction(func(tx storage.Writer) error {
		if seed != nil {
			if err := storage.Write(tx, *seed, seed.ID); err != nil {
				return err
			}
		}
		s, err := resolveAccountScenario(tx, id)
		if err != nil {
			return err
		}
		data, err := readAccountData(s.Input)
		if err != nil {
			return err
		}
		obs, err = reconcileStatement(tx, s, data, date, total, holdings)
		if err != nil {
			return err
		}
		return data.write(tx, s)
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(obs)
}

func (a app) accountSetup(id string, scan *bufio.Scanner, out io.Writer, amount string, seed *storage.Scenario) error {
	ask := func(q string) (string, error) {
		fmt.Fprint(out, q+" ")
		if !scan.Scan() {
			if err := scan.Err(); err != nil {
				return "", err
			}
			return "", io.EOF
		}
		return strings.TrimSpace(scan.Text()), nil
	}
	fmt.Fprintln(out, "A brokerage statement includes the value of its shares. PlanFi subtracts those holdings before saving the remaining balance.")
	var err error
	if amount == "" {
		amount, err = ask("Total brokerage statement value in USD:")
		if err != nil {
			return err
		}
	}
	total, err := dollarsToCents(amount)
	if err != nil {
		return err
	}
	date, err := ask("Statement closing date (YYYY-MM-DD):")
	if err != nil {
		return err
	}
	if err = postingDate(date); err != nil {
		return err
	}
	list, err := ask("Use existing tracked shares [Enter] or replace with a new list [new]?")
	if err != nil {
		return err
	}
	var holdings []byte
	if list == "new" {
		items := []position{}
		for {
			ticker, err := ask("Ticker (Enter to finish):")
			if err != nil {
				return err
			}
			if ticker == "" {
				break
			}
			count, err := ask("Number of shares:")
			if err != nil {
				return err
			}
			shares, err := strconv.ParseFloat(count, 64)
			if err != nil {
				return err
			}
			raw, err := ask("Price per share on the statement in USD:")
			if err != nil {
				return err
			}
			price, err := strconv.ParseFloat(raw, 64)
			if err != nil {
				return err
			}
			items = append(items, position{ticker, &shares, &price})
		}
		holdings, err = json.Marshal(items)
		if err != nil {
			return err
		}
	} else if list != "" {
		return errors.New("enter new or leave blank to keep existing holdings")
	}
	return a.statement(id, date, total, holdings, out, seed)
}
