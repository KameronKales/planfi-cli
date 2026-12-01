package marketdata

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// DatasetProvider supplies a complete snapshot, fetched only by an explicit
// refresh. The consumer validates the dataset before publishing it in SQLite.
type DatasetProvider interface {
	Load(context.Context) ([]byte, error)
}

type FileDataset string

func (p FileDataset) Load(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(string(p))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 32 << 20
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(raw) > limit {
		return nil, errors.New("dataset exceeds 32 MiB")
	}
	return raw, err
}

type JSONDataset string

func (p JSONDataset) Load(ctx context.Context) ([]byte, error) { return Fetch(ctx, string(p)) }

type ShillerDataset struct{}

func (ShillerDataset) Load(ctx context.Context) ([]byte, error) {
	raw, err := Fetch(ctx, "https://raw.githubusercontent.com/datasets/s-and-p-500/main/data/data.csv")
	if err != nil {
		return nil, err
	}
	return ShillerCSV(strings.NewReader(string(raw)))
}

// ShillerCSV maps nominal observations to the raw history decoder. A return
// needs the previous month's dividend. Publishers may leave it blank at the
// end of the series; retain the last calculable month and reject internal gaps.
func ShillerCSV(r io.Reader) ([]byte, error) {
	reader := csv.NewReader(r)
	header, err := reader.Read()
	if err != nil {
		return nil, err
	}
	keys := []string{"Date", "SP500", "Dividend", "Consumer Price Index", "Long Interest Rate"}
	var indexes []int
	for _, k := range keys {
		index := -1
		for i, field := range header {
			if strings.TrimPrefix(field, "\ufeff") == k {
				index = i
				break
			}
		}
		if index < 0 {
			return nil, fmt.Errorf("Shiller CSV missing column %q", k)
		}
		indexes = append(indexes, index)
	}
	type record struct{ Date, P, D, CPI, Rate_GS10 string }
	rows := []record{}
	tail := false
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		obs := record{row[indexes[0]], row[indexes[1]], row[indexes[2]], row[indexes[3]], row[indexes[4]]}
		if tail {
			if obs.D != "" {
				return nil, errors.New("Shiller CSV has an interior dividend gap")
			}
			continue
		}
		rows = append(rows, obs)
		tail = obs.D == ""
	}
	if len(rows) < 2 {
		return nil, errors.New("Shiller CSV has insufficient complete data")
	}
	return json.Marshal(struct {
		PriceBasis string   `json:"priceBasis"`
		Data       []record `json:"data"`
	}{"nominal", rows})
}
