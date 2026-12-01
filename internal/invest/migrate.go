package invest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/internal/validation"
	"github.com/KameronKales/planfi-cli/quotes"
)

const dataHelp = `Usage: planfi data [-db FILE] COMMAND

  sources              Describe packaged data, original sources and refresh options.
  quotes               List cached prices, load a snapshot or refresh a vendor feed.
  history              Inspect, import or refresh historical returns.
  rentals              Inspect or load rental-market observations.
  tax [FIGURE YEAR [QUALIFIER [INCOME]]]  Show reviewed tax rules or a cited figure.
  migrate [-plan ID] [-prices PRICES.json] [PLAN.json | BACKUP.json | -]
       With no inputs, import plan.json and prices.json from the old Invest directory.
  backup FILE          Write a private, verified snapshot to a new file.
  verify [FILE]        Check an existing database read-only and report record counts.
  list                 Show database path, schema version, scenario IDs and original backup hashes.
  original SHA256      Write an imported browser backup verbatim to stdout.
`

func DataContext(ctx context.Context, args []string, out io.Writer, resolve quotes.Resolver) error {
	return DataMode(ctx, args, nil, out, resolve, cli.Auto)
}
func DataMode(ctx context.Context, args []string, in io.Reader, out io.Writer, resolve quotes.Resolver, mode cli.Mode) error {
	f := flag.NewFlagSet("data", flag.ContinueOnError)
	if mode == cli.JSON {
		f.SetOutput(out)
	}
	f.Usage = func() { fmt.Fprint(f.Output(), dataHelp) }
	path := f.String("db", "", "Shared SQLite database")
	if err := f.Parse(args); err != nil {
		return err
	}
	args = f.Args()
	if len(args) == 0 || args[0] == "help" {
		_, err := io.WriteString(out, dataHelp)
		return err
	}
	a := app{dbPath: *path, mode: mode}
	switch args[0] {
	case "tax":
		return taxCommand(args[1:], out)
	case "quotes", "history", "rentals":
		return a.referenceCommand(ctx, args[0], args[1:], out, resolve)
	case "sources":
		if len(args) != 1 {
			return errors.New("usage: planfi data sources")
		}
		_, err := io.WriteString(out, sourcesHelp)
		return err
	case "backup", "verify":
		var report storage.Verification
		var err error
		if args[0] == "backup" {
			if len(args) != 2 || args[1] == "" {
				return errors.New("usage: planfi data [-db SOURCE] backup NEW_FILE")
			}
			report, err = storage.Backup(ctx, *path, args[1])
		} else {
			if len(args) > 2 || (len(args) == 2 && (*path != "" || args[1] == "")) {
				return errors.New("usage: planfi data verify [FILE] or planfi data -db FILE verify")
			}
			target := *path
			if len(args) == 2 {
				target = args[1]
			}
			report, err = storage.Verify(ctx, target)
		}
		if err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	case "migrate":
		return a.importFiles(args[1:], in, out)
	case "list":
		if len(args) != 1 {
			return errors.New("usage: planfi data list")
		}
		type entry struct {
			CashSource string `json:"budget_cash_source,omitempty"`
			ID         string `json:"id"`
			Name       string `json:"name"`
			Revision   int64  `json:"revision"`
		}
		resolved, err := storage.Path(*path)
		if err != nil {
			return err
		}
		scenarios := []entry{}
		hashes := []string{}
		var version int
		err = storage.Inspect(ctx, resolved, func(tx *sql.Tx, v int) error {
			version = v
			if v == 0 {
				return nil
			}
			sourceColumn := "''"
			if v >= 2 {
				sourceColumn = "coalesce(budget_cash_source,'')"
			}
			rows, err := tx.Query("SELECT id,name,revision," + sourceColumn + " FROM scenario ORDER BY id")
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var e entry
				if err := rows.Scan(&e.ID, &e.Name, &e.Revision, &e.CashSource); err != nil {
					return err
				}
				scenarios = append(scenarios, e)
			}
			if err = rows.Err(); err != nil {
				return err
			}
			backups, err := tx.Query("SELECT sha256 FROM browser_backup ORDER BY sha256")
			if err != nil {
				return err
			}
			defer backups.Close()
			for backups.Next() {
				var hash string
				if err := backups.Scan(&hash); err != nil {
					return err
				}
				hashes = append(hashes, hash)
			}
			return backups.Err()
		})
		if err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"path": resolved, "schema_version": version, "scenarios": scenarios, "browser_backups": hashes})
	case "original":
		if len(args) != 2 {
			return errors.New("usage: planfi data original SHA256")
		}
		var raw []byte
		err := storage.Inspect(ctx, *path, func(tx *sql.Tx, version int) error {
			if version == 0 {
				return errors.New("this Budget database contains no browser backups")
			}
			return tx.QueryRow("SELECT original FROM browser_backup WHERE sha256=?", args[1]).Scan(&raw)
		})
		if err != nil {
			return err
		}
		_, err = out.Write(raw)
		return err
	default:
		return errors.New(dataHelp)
	}
}

type importFile struct {
	kind, target string
	raw          []byte
}

func readImport(kind, target, path string, optional bool, in io.Reader) (*importFile, error) {
	var raw []byte
	var err error
	if path == "-" {
		if in == nil {
			return nil, cli.ErrInput
		}
		raw, err = io.ReadAll(in)
	} else {
		raw, err = os.ReadFile(path)
	}
	if optional && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &importFile{kind, target, raw}, nil
}

func (a app) importFiles(args []string, in io.Reader, out io.Writer) error {
	f := flag.NewFlagSet("migrate", flag.ContinueOnError)
	if a.mode == cli.JSON {
		f.SetOutput(out)
	}
	id := f.String("plan", "", "Scenario ID for a plain plan (default: default)")
	prices := f.String("prices", "", "Legacy price file")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() > 1 {
		return errors.New("supply one plan or browser backup per import")
	}
	planPath := f.Arg(0)
	if planPath == "-" && *prices == "-" {
		return errors.New("only one import can read stdin")
	}
	discover := planPath == "" && *prices == ""
	if discover {
		var err error
		if planPath, err = legacyFile("plan.json"); err != nil {
			return err
		}
		if *prices, err = legacyFile("prices.json"); err != nil {
			return err
		}
	}
	var files []*importFile
	for _, s := range []struct{ kind, target, path string }{{"plan", *id, planPath}, {"prices", "", *prices}} {
		if s.path == "" {
			continue
		}
		file, err := readImport(s.kind, s.target, s.path, discover, in)
		if err != nil {
			return err
		}
		if file != nil {
			files = append(files, file)
		}
	}
	if len(files) == 0 {
		return errors.New("no legacy files found; pass a plan or backup JSON path")
	}
	var imported, skipped int
	err := a.transaction(func(tx *sql.Tx) error {
		for _, file := range files {
			done, err := file.apply(tx)
			if err != nil {
				return fmt.Errorf("import %s: %w", file.kind, err)
			}
			if done {
				imported++
			} else {
				skipped++
			}
		}
		return nil
	})
	if err == nil {
		if a.mode == cli.JSON {
			return json.NewEncoder(out).Encode(map[string]int{"imported": imported, "alreadyImported": skipped})
		}
		fmt.Fprintf(out, "Imported %d file(s). Already imported: %d. Run planfi data list to see scenarios.\n", imported, skipped)
	}
	return err
}

func (file importFile) apply(tx *sql.Tx) (bool, error) {
	hash := fmt.Sprintf("%x", sha256.Sum256(file.raw))
	target := file.target
	if file.kind == "plan" && target == "" {
		target = "default"
	}
	result, err := tx.Exec("INSERT OR IGNORE INTO import_receipt VALUES(?,?,?)", file.kind, target, hash)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if file.kind == "prices" {
		return true, importPrices(tx, file.raw)
	}
	var envelope map[string]json.RawMessage
	if err = json.Unmarshal(file.raw, &envelope); err != nil {
		return false, err
	}
	models := []model{{target, target, file.raw}}
	var data map[string]json.RawMessage
	_ = json.Unmarshal(envelope["data"], &data)
	if data["models"] != nil || (envelope["data"] != nil && (envelope["exportDate"] != nil || envelope["age"] == nil)) {
		var backup struct{ Data struct{ Models []model } }
		if err = json.Unmarshal(file.raw, &backup); err != nil {
			return false, err
		}
		if backup.Data.Models == nil {
			return false, errors.New("expected browser backup data.models")
		}
		if file.target != "" {
			return false, errors.New("-plan applies to a single plain plan; browser models keep their IDs")
		}
		models = backup.Data.Models
		if _, err = tx.Exec("INSERT INTO browser_backup VALUES(?,?)", hash, file.raw); err != nil {
			return false, err
		}
	}
	for _, m := range models {
		if strings.TrimSpace(m.ID) == "" {
			return false, errors.New("model has an empty ID")
		}
		if _, err = validation.Parse("NetWorthInputSchema", m.Input); err != nil {
			return false, fmt.Errorf("scenario %q: %w", m.ID, err)
		}
		if err = storage.Write(tx, storage.Scenario{ID: m.ID, Input: m.Input}, m.Name); err != nil {
			return false, err
		}
	}
	return true, nil
}

func importPrices(tx *sql.Tx, raw []byte) error {
	var prices map[string]float64
	if err := json.Unmarshal(raw, &prices); err != nil {
		return err
	}
	if prices == nil {
		return errors.New("expected a price object keyed by symbol")
	}
	for symbol, price := range prices {
		if symbol != strings.ToUpper(strings.TrimSpace(symbol)) || symbol == "" || len(symbol) > 10 || strings.ContainsAny(symbol, " \t\r\n") || price <= 0 {
			return errors.New("invalid ticker or price")
		}
		res, err := tx.Exec("INSERT INTO quote(symbol,price_usd) VALUES(?,?) ON CONFLICT(symbol) DO UPDATE SET price_usd=excluded.price_usd WHERE price_usd=excluded.price_usd", symbol, price)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("existing quote differs for %s", symbol)
		}
	}
	return nil
}
