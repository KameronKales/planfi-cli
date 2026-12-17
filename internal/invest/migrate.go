package invest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

const dataHelp = `Usage: planfi data [-db FILE] COMMAND

  sources              Describe packaged data, original sources and refresh options.
  exchange-rates       Import dated ECB currency rates. Run data exchange-rates -help.
  quotes               List cached prices, load a snapshot or refresh a vendor feed.
  history              Inspect, import or refresh historical returns.
  rentals              Inspect or load rental-market observations.
  tax [FIGURE YEAR [QUALIFIER [INCOME]]]  Show reviewed tax rules or a cited figure.
  migrate [-plan ID] [-prices PRICES.json] [PLAN.json | BACKUP.json | -]
       With no inputs, import plan.json and prices.json from the old Invest directory.
  copy [DEST]          Copy all records into an empty store (or use PLANFI_DEST_DB).
  backup [-encrypt [-passphrase-file FILE | -passphrase-env VAR | -passphrase-stdin]] FILE
       Write a private, verified snapshot to a new file (optionally passphrase-encrypted).
  restore [-passphrase-file FILE | -passphrase-env VAR | -passphrase-stdin] BACKUP NEW_FILE
       Decrypt and verify an encrypted backup into a new private SQLite file.
  export FILE | -      Write a portable SHA-256-verified JSON snapshot to a new private file or stdout.
  import FILE | -      Import a verified JSON snapshot atomically into an empty store.
  verify [FILE]        Check an existing database read-only and report record counts.
  list                 Show database path, schema version, scenario IDs and original import hashes.
  original SHA256      Write an imported legacy file or browser backup verbatim to stdout.
`

func DataContext(ctx context.Context, args []string, out io.Writer, resolve quotes.Resolver) error {
	return DataMode(ctx, args, nil, out, resolve, cli.Auto)
}
func DataMode(ctx context.Context, args []string, in io.Reader, out io.Writer, resolve quotes.Resolver, mode cli.Mode) error {
	return DataWithExchangeRates(ctx, args, in, out, resolve, mode, nil)
}

// DataWithExchangeRates connects the public household writer to the data commands.
func DataWithExchangeRates(ctx context.Context, args []string, in io.Reader, out io.Writer, resolve quotes.Resolver, mode cli.Mode, exchangeRates func(context.Context, string, []string, io.Reader, io.Writer) error) error {
	f := flag.NewFlagSet("data", flag.ContinueOnError)
	if mode == cli.JSON {
		f.SetOutput(out)
	}
	f.Usage = func() { fmt.Fprint(f.Output(), dataHelp) }
	path := f.String("db", "", "Household file path or PostgreSQL URL")
	if err := f.Parse(args); err != nil {
		return err
	}
	args = f.Args()
	if len(args) == 0 || args[0] == "help" {
		_, err := io.WriteString(out, dataHelp)
		return err
	}
	a := app{ctx: ctx, dbPath: *path, mode: mode}
	switch args[0] {
	case "exchange-rates":
		if exchangeRates == nil {
			return errors.New("run planfi data exchange-rates through the PlanFi CLI")
		}
		return exchangeRates(ctx, *path, args[1:], in, out)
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
	case "copy":
		if len(args) > 2 {
			return errors.New("usage: planfi data copy [destination]")
		}
		dest := os.Getenv("PLANFI_DEST_DB")
		if len(args) == 2 {
			dest = args[1]
		}
		if err := storage.Copy(ctx, *path, dest); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(map[string]string{"destination": storage.Display(dest)})
	case "export":
		if len(args) != 2 || args[1] == "" {
			return errors.New("usage: planfi data [-db SOURCE] export NEW_FILE|-")
		}
		if args[1] == "-" {
			_, err := storage.ExportSnapshot(ctx, *path, out)
			return err
		}
		receipt, err := storage.ExportSnapshotFile(ctx, *path, args[1])
		if err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(receipt)
	case "import":
		if len(args) != 2 || args[1] == "" {
			return errors.New("usage: planfi data [-db DEST] import FILE|-")
		}
		var receipt storage.SnapshotReceipt
		var err error
		if args[1] == "-" {
			if in == nil {
				return cli.ErrInput
			}
			receipt, err = storage.ImportSnapshot(ctx, *path, in)
		} else {
			receipt, err = storage.ImportSnapshotFile(ctx, *path, args[1])
		}
		if err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(receipt)
	case "backup":
		return runDataBackup(ctx, *path, args[1:], in, out, mode)
	case "restore":
		if *path != "" {
			return errors.New("usage: planfi data restore [-passphrase-file FILE | -passphrase-env VAR | -passphrase-stdin] ENCRYPTED_BACKUP NEW_FILE")
		}
		return runDataRestore(ctx, args[1:], in, out, mode)
	case "verify":
		if len(args) > 2 || (len(args) == 2 && (*path != "" || args[1] == "")) {
			return errors.New("usage: planfi data verify [FILE] or planfi data -db FILE verify")
		}
		target := *path
		if len(args) == 2 {
			target = args[1]
		}
		report, err := storage.Verify(ctx, target)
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
		err = storage.InspectRecords(ctx, resolved, func(tx storage.Reader, v int) error {
			version = v
			if v == 0 {
				return nil
			}
			rows, err := storage.ScenarioHeaders(tx, false)
			if err != nil {
				return err
			}
			for _, h := range rows {
				e := entry{ID: h.ID, Name: h.Name, Revision: h.Revision}
				if h.CashSource != nil {
					e.CashSource = *h.CashSource
				}
				scenarios = append(scenarios, e)
			}
			originals, err := storage.Scan(tx, "original")
			if err != nil {
				return err
			}
			for _, row := range originals {
				hashes = append(hashes, row.Parts[0])
			}
			return nil
		})
		if err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"path": storage.Display(resolved), "schema_version": version, "scenarios": scenarios, "browser_backups": hashes})
	case "original":
		if len(args) != 2 {
			return errors.New("usage: planfi data original SHA256")
		}
		var raw []byte
		err := storage.InspectRecords(ctx, *path, func(tx storage.Reader, version int) error {
			if version == 0 {
				return errors.New("this Budget database contains no original Invest imports")
			}
			o, err := storage.Get[storage.Original](tx, storage.K("original", args[1]))
			raw = o.Data
			return err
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

type passphraseOptions struct {
	hasFile  bool
	file     string
	hasEnv   bool
	env      string
	useStdin bool
}

func runDataBackup(ctx context.Context, dbPath string, args []string, in io.Reader, out io.Writer, mode cli.Mode) error {
	const backupUsage = "usage: planfi data [-db SOURCE] backup [-encrypt [-passphrase-file FILE | -passphrase-env VAR | -passphrase-stdin]] NEW_FILE"
	f := flag.NewFlagSet("backup", flag.ContinueOnError)
	if mode == cli.JSON {
		f.SetOutput(out)
	}
	f.Usage = func() { fmt.Fprintln(f.Output(), backupUsage) }
	encrypt := f.Bool("encrypt", false, "Encrypt backup with a passphrase (PLFIENC v1)")
	passFile := f.String("passphrase-file", "", "Read backup passphrase from regular file")
	passEnv := f.String("passphrase-env", "", "Read backup passphrase from environment variable")
	passStdin := f.Bool("passphrase-stdin", false, "Read backup passphrase from stdin")
	if err := f.Parse(args); err != nil {
		return err
	}
	var hasFile, hasEnv bool
	f.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "passphrase-file":
			hasFile = true
		case "passphrase-env":
			hasEnv = true
		}
	})
	if !*encrypt && (hasFile || hasEnv || *passStdin) {
		return errors.New("passphrase flags require -encrypt on planfi data backup")
	}
	if f.NArg() != 1 || f.Arg(0) == "" {
		return errors.New(backupUsage)
	}

	var report storage.Verification
	var err error
	if !*encrypt {
		report, err = storage.Backup(ctx, dbPath, f.Arg(0))
	} else {
		pass, perr := readBackupPassphrase(passphraseOptions{
			hasFile:  hasFile,
			file:     *passFile,
			hasEnv:   hasEnv,
			env:      *passEnv,
			useStdin: *passStdin,
		}, in)
		if perr != nil {
			return perr
		}
		defer clear(pass)
		report, err = storage.BackupEncrypted(ctx, dbPath, f.Arg(0), pass)
	}
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

func runDataRestore(ctx context.Context, args []string, in io.Reader, out io.Writer, mode cli.Mode) error {
	const restoreUsage = "usage: planfi data restore [-passphrase-file FILE | -passphrase-env VAR | -passphrase-stdin] ENCRYPTED_BACKUP NEW_FILE"
	f := flag.NewFlagSet("restore", flag.ContinueOnError)
	if mode == cli.JSON {
		f.SetOutput(out)
	}
	f.Usage = func() { fmt.Fprintln(f.Output(), restoreUsage) }
	passFile := f.String("passphrase-file", "", "Read backup passphrase from regular file")
	passEnv := f.String("passphrase-env", "", "Read backup passphrase from environment variable")
	passStdin := f.Bool("passphrase-stdin", false, "Read backup passphrase from stdin")
	if err := f.Parse(args); err != nil {
		return err
	}
	var hasFile, hasEnv bool
	f.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "passphrase-file":
			hasFile = true
		case "passphrase-env":
			hasEnv = true
		}
	})
	if f.NArg() != 2 || f.Arg(0) == "" || f.Arg(1) == "" {
		return errors.New(restoreUsage)
	}
	pass, err := readBackupPassphrase(passphraseOptions{
		hasFile:  hasFile,
		file:     *passFile,
		hasEnv:   hasEnv,
		env:      *passEnv,
		useStdin: *passStdin,
	}, in)
	if err != nil {
		return err
	}
	defer clear(pass)

	report, err := storage.RestoreEncrypted(ctx, f.Arg(0), f.Arg(1), pass)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

func readBackupPassphrase(opts passphraseOptions, in io.Reader) ([]byte, error) {
	sources := 0
	if opts.hasFile {
		sources++
	}
	if opts.hasEnv {
		sources++
	}
	if opts.useStdin {
		sources++
	}
	if sources > 1 {
		return nil, errors.New("supply at most one of -passphrase-file, -passphrase-env, or -passphrase-stdin")
	}

	const maxRead = storage.MaxPassphraseBytes + 3

	var pass []byte
	switch {
	case opts.hasFile:
		if strings.TrimSpace(opts.file) == "" {
			return nil, errors.New("-passphrase-file requires a file path")
		}
		f, err := os.Open(opts.file)
		if err != nil {
			return nil, fmt.Errorf("read passphrase file: %w", err)
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return nil, fmt.Errorf("read passphrase file: %w", err)
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("passphrase file must be a regular file")
		}
		raw, err := io.ReadAll(io.LimitReader(f, maxRead))
		if err != nil {
			clear(raw)
			return nil, fmt.Errorf("read passphrase file: %w", err)
		}
		pass = stripSingleTrailingNewline(raw)
	case opts.hasEnv:
		if opts.env == "" {
			return nil, errors.New("-passphrase-env requires an environment variable name")
		}
		val, ok := os.LookupEnv(opts.env)
		if !ok || val == "" {
			return nil, fmt.Errorf("passphrase environment variable %s is unset or empty", opts.env)
		}
		pass = []byte(val)
	case opts.useStdin:
		if in == nil {
			return nil, cli.ErrInput
		}
		raw, err := readSingleLine(in, maxRead)
		if err != nil {
			clear(raw)
			return nil, fmt.Errorf("read passphrase from stdin: %w", err)
		}
		pass = stripSingleTrailingNewline(raw)
	default:
		val := os.Getenv("PLANFI_BACKUP_PASSPHRASE")
		if val == "" {
			return nil, errors.New("backup passphrase required: provide -passphrase-stdin, -passphrase-file, -passphrase-env, or set PLANFI_BACKUP_PASSPHRASE")
		}
		pass = []byte(val)
	}

	if len(pass) == 0 {
		clear(pass)
		return nil, errors.New("backup passphrase must not be empty")
	}
	if len(pass) > storage.MaxPassphraseBytes {
		clear(pass)
		return nil, fmt.Errorf("backup passphrase exceeds maximum length of %d bytes", storage.MaxPassphraseBytes)
	}
	return pass, nil
}

func stripSingleTrailingNewline(raw []byte) []byte {
	if bytes.HasSuffix(raw, []byte("\r\n")) {
		return raw[:len(raw)-2]
	}
	if bytes.HasSuffix(raw, []byte("\n")) {
		return raw[:len(raw)-1]
	}
	return raw
}

func readSingleLine(r io.Reader, limit int) ([]byte, error) {
	var out []byte
	var b [1]byte
	for len(out) < limit {
		n, err := r.Read(b[:])
		if n > 0 {
			out = append(out, b[0])
			if b[0] == '\n' {
				return out, nil
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil
			}
			return out, err
		}
	}
	return out, nil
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
	err := a.transaction(func(tx storage.Writer) error {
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

func (file importFile) apply(tx storage.Writer) (bool, error) {
	hash := fmt.Sprintf("%x", sha256.Sum256(file.raw))
	target := file.target
	if file.kind == "plan" && target == "" {
		target = "default"
	}
	key := storage.K("receipt", file.kind, target, hash)
	exists, err := storage.Exists(tx, key)
	if err != nil || exists {
		return false, err
	}
	if err = storage.Put(tx, key, struct{}{}); err != nil {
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
	archiveOriginal := false
	if envelope["data"] != nil && envelope["plan"] == nil && envelope["stocks"] == nil {
		if envelope["years"] != nil {
			return false, errors.New("a plan cannot include a browser backup")
		}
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
		archiveOriginal = true
	}
	// A numeric stocks.initialValue is required by the old engine schema.
	// Only this import command accepts those documents. Canonical and wrapped
	// requests go through the strict decoder, including mixed-format errors.
	for _, m := range models {
		if strings.TrimSpace(m.ID) == "" {
			return false, errors.New("model has an empty ID")
		}
		var shape struct {
			Plan   json.RawMessage
			Stocks struct{ InitialValue json.RawMessage }
		}
		if err = json.Unmarshal(m.Input, &shape); err != nil {
			return false, err
		}
		initial := bytes.TrimSpace(shape.Stocks.InitialValue)
		if shape.Plan == nil && len(initial) > 0 && (initial[0] == '-' || initial[0] >= '0' && initial[0] <= '9') {
			archiveOriginal = true
			m.Input, err = planwire.ImportLegacy(m.Input)
		} else {
			m.Input, err = authorPlan(m.Input)
		}
		if err != nil {
			return false, fmt.Errorf("scenario %q: %w", m.ID, err)
		}
		if err = storage.Write(tx, storage.Scenario{ID: m.ID, Input: m.Input}, m.Name); err != nil {
			return false, err
		}
	}
	if archiveOriginal {
		if err := storage.Put(tx, storage.K("original", hash), storage.Original{Data: file.raw}); err != nil {
			return false, err
		}
	}
	return true, nil
}

func importPrices(tx storage.Writer, raw []byte) error {
	var prices map[string]float64
	if err := json.Unmarshal(raw, &prices); err != nil {
		return err
	}
	if prices == nil {
		return errors.New("expected a price object keyed by symbol")
	}
	symbols := make([]string, 0, len(prices))
	for symbol := range prices {
		symbols = append(symbols, symbol)
	}
	sort.Strings(symbols)
	now := time.Now().UTC()
	for _, symbol := range symbols {
		price := prices[symbol]
		if symbol != strings.ToUpper(strings.TrimSpace(symbol)) || symbol == "" || len(symbol) > 10 || strings.ContainsAny(symbol, " \t\r\n") || price <= 0 {
			return errors.New("invalid ticker or price")
		}
		key := storage.K("quote", symbol)
		q, err := storage.Get[storage.Quote](tx, key)
		if err == nil {
			if q.Price != price {
				return fmt.Errorf("existing quote differs for %s", symbol)
			}
			continue
		}
		if !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		latest, err := storage.LatestRevision(tx, "v1/quote_obs", []string{symbol})
		if err != nil {
			return err
		}
		newQuote := storage.Quote{Price: price, Source: "legacy"}
		currentBytes, err := json.Marshal(newQuote)
		if err != nil {
			return err
		}
		if err = storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  "v1/quote",
			RevisionCollection: "v1/quote_obs",
			EntityParts:        []string{symbol},
			CurrentValue:       currentBytes,
			SchemaVersion:      1,
			Revision:           latest + 1,
			EffectiveAt:        storage.BackfillFallbackEffectiveAt,
			RecordedAt:         now,
			Payload:            currentBytes,
		}); err != nil {
			return err
		}
	}
	return nil
}
