package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"strings"

	"github.com/KameronKales/planfi-cli/planning"
)

const exchangeRateHelp = `Usage: planfi --db FILE data exchange-rates -currencies USD,GBP [-from YYYY-MM-DD -through YYYY-MM-DD] [-file ECB.xml|-]

Import units of each currency per EUR from the European Central Bank.
With no file, fetch the latest publication, or the historical feed for a date range.
Use -file - to read original-format XML from stdin. Existing observations can be replayed.
`

func exchangeRates(ctx context.Context, path string, args []string, in io.Reader, out io.Writer) error {
	f := flag.NewFlagSet("exchange-rates", flag.ContinueOnError)
	f.SetOutput(out)
	f.Usage = func() { io.WriteString(out, exchangeRateHelp) }
	var selection planning.ECBRateSelection
	currencies := f.String("currencies", "", "comma-separated ISO 4217 currency codes")
	file := f.String("file", "", "original ECB reference-rate XML file, or - for stdin")
	f.StringVar(&selection.From, "from", "", "first publication date")
	f.StringVar(&selection.Through, "through", "", "last publication date")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 0 {
		return errors.New(exchangeRateHelp)
	}
	if path == "" && os.Getenv("PLANFI_DB") == "" {
		return errors.New("supply --db or PLANFI_DB to store exchange rates")
	}
	for _, code := range strings.Split(*currencies, ",") {
		selection.Currencies = append(selection.Currencies, strings.ToUpper(strings.TrimSpace(code)))
	}
	var rates []planning.StatementQuote
	var err error
	switch *file {
	case "":
		rates, err = selection.Fetch(ctx, nil)
	case "-":
		rates, err = selection.Read(in)
	default:
		src, e := os.Open(*file)
		if e != nil {
			return e
		}
		defer src.Close()
		rates, err = selection.Read(src)
	}
	if err != nil {
		return err
	}
	saved, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
		return h.SaveExchangeRates(ctx, planning.SaveExchangeRatesRequest{Rates: rates})
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(saved)
}
