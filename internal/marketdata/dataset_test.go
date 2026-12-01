package marketdata_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/marketdata"
)

func TestShillerCSVKeepsLastComputableMonthlyReturn(t *testing.T) {
	// Columns may move. Dividends apply to the opening observation; February's
	// known price/CPI still determines a return although its dividend is blank.
	header := "\ufeffConsumer Price Index,Date,Dividend,SP500,Long Interest Rate\n"
	csv := header + "100,2024-01-01,12,100,6\n102,2024-02-01,,110,5\n103,2024-03-01,,115,6\n"
	raw, err := marketdata.ShillerCSV(strings.NewReader(csv))
	if err != nil {
		t.Fatal(err)
	}
	h, err := engine.DecodeHistory(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.MonthlyReturns) != 1 || len(h.BondReturns) != 1 || len(h.YearlyDates) != 1 || h.YearlyDates[0] != "2024-01-01" {
		t.Fatal(h)
	}
	equity := (110.0+12.0/12)/100/(102.0/100) - 1
	bond := (1+6.0/1200)/(102.0/100) - 1
	if math.Abs(h.MonthlyReturns[0]-equity) > 1e-12 || math.Abs(h.BondReturns[0]-bond) > 1e-12 {
		t.Fatal(h)
	}
	for _, bad := range []string{
		csv + "104,2024-04-01,4,118,5\n",
		header + "100,2024-01-01,12,100,6\n",
		strings.Replace(csv, "Dividend", "Volume", 1),
	} {
		if _, err := marketdata.ShillerCSV(strings.NewReader(bad)); err == nil {
			t.Fatal("accepted invalid Shiller input", bad)
		}
	}
}
func TestFileDatasetCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := marketdata.FileDataset("absent").Load(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
