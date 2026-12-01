package invest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"

	"github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

func (a app) quote(args []string, out io.Writer) error {
	f := flag.NewFlagSet("quote", flag.ContinueOnError)
	asOf := f.String("as-of", "", "Observation time (RFC3339 or YYYY-MM-DD; default now)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 2 {
		return errors.New("usage: planfi invest quote [-as-of DATE] SYMBOL USD_PRICE")
	}
	symbol, err := quotes.NormalizeSymbol(f.Arg(0))
	if err != nil {
		return err
	}
	price, err := strconv.ParseFloat(f.Arg(1), 64)
	if err != nil || price <= 0 || math.IsInf(price, 0) || math.IsNaN(price) {
		return errors.New("supply a positive finite USD price")
	}
	stamp := time.Now().UTC()
	if *asOf != "" {
		stamp, err = time.Parse(time.RFC3339Nano, *asOf)
		if err != nil {
			stamp, err = time.Parse(time.DateOnly, *asOf)
		}
		if err != nil {
			return errors.New("use RFC3339 or YYYY-MM-DD for -as-of")
		}
	}
	if err = a.view(func(tx storage.Reader) error { return a.checkLegacyPrices(tx) }); err != nil {
		return err
	}
	n, err := a.saveQuotes(context.Background(), []quotes.Quote{{Symbol: symbol, Price: price, AsOf: stamp, Source: "manual"}})
	if err == nil {
		if a.mode == cli.JSON {
			return json.NewEncoder(out).Encode(map[string]any{"symbol": symbol, "updated": n != 0})
		}
		if n == 0 {
			_, err = fmt.Fprintln(out, "Retained existing quote for", symbol)
		} else {
			_, err = fmt.Fprintf(out, "%s %.2f USD as of %s (manual)\n", symbol, price, stamp.UTC().Format(time.RFC3339Nano))
		}
	}
	return err
}
