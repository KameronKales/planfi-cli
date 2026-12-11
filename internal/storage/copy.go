package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Keep the existing verification receipt names independent of an adapter's tables.
type collection struct {
	name, receipt string
	since         int
}

var collections = []collection{
	{"scenario", "scenario", 1}, {"assumption", "scenario_assumption", 1}, {"account", "scenario_account", 1},
	{"quote", "quote", 1}, {"original", "browser_backup", 1}, {"receipt", "import_receipt", 1},
	{"start", "history_start", 0}, {"budget", "plan", 0}, {"history", "plan_history", 0},
	{"reference", "reference_data", 3}, {"dataset", "review_dataset", 4}, {"review", "household_review", 4},
	{"hsareceipt", "hsa_receipt", 12},
	{"realestate", "real_estate_property", 11},
	{"equitygrant", "equity_grant", 10},
	{"currency", "household_currency_record", 9},
	{"inventory", "investment_account", 7}, {"valuation", "investment_valuation", 8}, {"investflow", "investment_flow", 8},
	{"transfer", "account_transfer", 5}, {"statement", "brokerage_statement", 5},
}

func VerifyStore(ctx context.Context, target string) (Verification, error) {
	report := Verification{Path: Display(target), Records: map[string]int64{}}
	err := InspectRecords(ctx, target, func(r Reader, v int) error {
		report.SchemaVersion = v
		for _, c := range collections {
			if v < c.since {
				continue
			}
			name := c.name
			var count int64
			err := walk(r, name, func(row Record) error {
				if !json.Valid(row.Value) {
					return fmt.Errorf("invalid %s record", name)
				}
				count++
				return nil
			})
			if err != nil {
				return err
			}
			report.Records[c.receipt] = count
		}
		return nil
	})
	return report, err
}

// Copy transfers one committed snapshot into a logically empty target. A failed
// copy leaves the target's previous financial records unchanged.
func Copy(ctx context.Context, source, dest string) error {
	if dest == "" {
		return errors.New("supply a destination household")
	}
	if Target(source) == dest {
		return errors.New("source and destination are the same household")
	}
	if Scheme(source) == "" && Scheme(dest) == "" {
		a, err := Path(source)
		if err != nil {
			return err
		}
		b, err := filepath.Abs(dest)
		if err != nil {
			return err
		}
		src, _ := os.Stat(a)
		dst, _ := os.Stat(b)
		if a == b || src != nil && dst != nil && os.SameFile(src, dst) {
			return errors.New("source and destination are the same household")
		}
	}
	return InspectRecords(ctx, source, func(r Reader, version int) error {
		dst, err := OpenStore(ctx, dest)
		if err != nil {
			return err
		}
		defer dst.Close()
		return dst.Update(ctx, func(w Writer) error {
			for _, c := range collections {
				name := c.name
				if name == "start" {
					continue
				}
				rows, err := w.Scan("v1/"+name, ScanOptions{Limit: 1})
				if err != nil {
					return err
				}
				if len(rows) > 0 {
					return errors.New("destination already contains household records")
				}
			}
			for _, c := range collections {
				name := c.name
				if version < c.since {
					continue
				}
				err := walk(r, name, func(row Record) error {
					if err := ctx.Err(); err != nil {
						return err
					}
					if err := w.Put(K(name, row.Parts...), row.Value); err != nil {
						return fmt.Errorf("copy %s: %w", name, err)
					}
					return nil
				})
				if err != nil {
					return err
				}
			}
			return nil
		})
	})
}

func walk(r Reader, name string, visit func(Record) error) error {
	options := ScanOptions{Limit: 128}
	for {
		rows, err := r.Scan("v1/"+name, options)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err := visit(row); err != nil {
				return err
			}
		}
		if len(rows) < options.Limit {
			return nil
		}
		options.After = rows[len(rows)-1].Parts
	}
}
