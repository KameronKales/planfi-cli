package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	inputcli "github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

var packetNow = time.Now

const packetUsage = `Usage: planfi [--db TARGET] [--json] packet <spouse|continuity|ownership|cpa|estate> [OPTIONS]
       planfi --db SOURCE [--json] packet continuity --bundle NEWFILE [BUNDLE OPTIONS]
       planfi [--json] packet verify-bundle [PASSPHRASE OPTIONS] [--extract NEWDIR] FILE

Export a self-contained, read-only household or advisor packet in HTML, JSON, or SVG format,
or export/verify an encrypted FamilyContinuityBundle/v1 offline recovery archive.
Household reads use read-only access (OpenReadOnly). ViewScope projection applies only to
rendered packets (redaction only; not authentication or write authorization).
A continuity bundle (--bundle) contains the full household snapshot and history (plus SQLite
when enabled): anyone with the bundle and passphrase can recover the entire household, while
ViewScope applies only to the rendered packets inside the bundle. For scoped advisor sharing,
export a standalone packet instead.

Packet kinds and default scopes:
  spouse      1-page executive briefing (default scope: spouse; formats: html, json)
  continuity  "Hit-by-a-Bus" emergency binder (default scope: executor; formats: html, json)
  ownership   Visual entity/trust/beneficiary graph (default scope: estate_attorney; formats: html, json, svg)
  cpa         Tax-year organizer and lots/HSA ledger (default scope: cpa; formats: html, json)
  estate      Titling graph, trust-funding audit, deeds, and POAs (default scope: estate_attorney; formats: html, json, svg)

Options:
  --db TARGET               Household SQLite file or store URL (defaults to PLANFI_DB).
  --as-of YYYY-MM-DD        Snapshot date (defaults to today).
  --tax-year YYYY           Tax year to organize (cpa packet only; defaults to --as-of year).
  --scope SCOPE             Override ViewScope: full, spouse, cpa, estate_attorney, insurance_broker, executor.
  --visibility-policy FILE  Override visibility with a VisibilityPolicy/v1 JSON file (mutually exclusive with --scope; max 64 KiB).
  --format FORMAT           Output format: html (default), json, or svg (ownership and estate only).
  --out FILE                Write payload atomically to FILE with 0600 permissions (stdout when omitted).
  --force                   Allow --out FILE to atomically overwrite an existing file.
  --scenario ID             Active Invest scenario ID (spouse packet only).
  --from-date YYYY-MM-DD    Net worth bridge start date (spouse packet only).

Continuity bundle options (packet continuity --bundle and packet verify-bundle):
  --bundle NEWFILE          Export encrypted FamilyContinuityBundle/v1 to NEWFILE (fails if it exists).
  --embed-document ID       Embed local PDF DocumentRef ID (repeatable; requires --document-root).
  --document-root DIR       Trusted local directory root for --embed-document PDFs.
  --extract NEWDIR          Extract verified bundle into NEWDIR (verify-bundle only; fails if it exists).
  --passphrase-file FILE    Read bundle passphrase from a regular file (1..4096 bytes).
  --passphrase-env VAR      Read bundle passphrase from environment variable VAR.
  --passphrase-stdin        Read bundle passphrase from one line on stdin.
`

// RenderExportPacketHTML renders the embedded CSP-hardened offline HTML
// document for res (when res.Format == planning.PacketFormatHTML), populating
// res.HTML and updating res.PacketDigest to the deterministic SHA-256 hex
// digest of the rendered HTML payload.
func RenderExportPacketHTML(res *planning.ExportPacketResult) error {
	if res == nil {
		return contractjson.Invalid(errors.New("export packet result is required"))
	}
	if res.Format != planning.PacketFormatHTML {
		return nil
	}
	var buf bytes.Buffer
	var err error
	switch res.Kind {
	case planning.PacketKindSpouse:
		if res.Spouse == nil {
			return contractjson.At("spouse", errors.New("spouse packet payload is required"))
		}
		err = RenderSpousePacketHTML(&buf, *res.Spouse)
	case planning.PacketKindContinuity:
		if res.Continuity == nil {
			return contractjson.At("continuity", errors.New("continuity packet payload is required"))
		}
		err = RenderContinuityPacketHTML(&buf, *res.Continuity, res.EngineVersion)
	case planning.PacketKindOwnership:
		if res.Ownership == nil {
			return contractjson.At("ownership", errors.New("ownership packet payload is required"))
		}
		err = RenderOwnershipPacketHTML(&buf, *res.Ownership)
	case planning.PacketKindCPA:
		if res.CPA == nil {
			return contractjson.At("cpa", errors.New("cpa packet payload is required"))
		}
		err = WriteCPAPacketHTML(&buf, *res.CPA)
	case planning.PacketKindEstate:
		if res.Estate == nil {
			return contractjson.At("estate", errors.New("estate packet payload is required"))
		}
		err = RenderEstatePacketHTML(&buf, *res.Estate)
	default:
		return contractjson.At("kind", fmt.Errorf("unsupported packet kind %q", res.Kind))
	}
	if err != nil {
		if res.ScopeMeta.ViewScope == planning.ViewScopeCustom {
			return planning.SanitizeErrorForPolicy(nil, err)
		}
		return planning.SanitizeErrorForScope(res.ScopeMeta.ViewScope, err)
	}
	res.HTML = buf.String()
	res.PacketDigest = planning.ComputePacketPayloadDigest(buf.Bytes())
	return nil
}

type parsedPacketCLI struct {
	dbPath  string
	outPath string
	force   bool
	req     planning.ExportPacketRequest
}

func runPacket(ctx context.Context, o options, args []string, in io.Reader, out io.Writer) error {
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		usageText := packetUsage
		if len(args) >= 2 && args[1] == "verify-bundle" {
			usageText = packetVerifyBundleUsage
		}
		if _, err := io.WriteString(out, usageText); err != nil {
			return err
		}
		return flag.ErrHelp
	}
	switch detectPacketBundleMode(args) {
	case packetBundleModeExport:
		return runPacketContinuityBundle(ctx, o, args, in, out)
	case packetBundleModeVerify:
		return runPacketVerifyBundle(ctx, o, args, in, out)
	}
	parsed, helpRequested, err := parsePacketCLIArgs(o, args)
	if helpRequested {
		if _, werr := io.WriteString(out, packetUsage); werr != nil {
			return werr
		}
		return flag.ErrHelp
	}
	if err != nil {
		return err
	}

	if parsed.outPath != "" {
		if err := validatePacketOutputPath(parsed.dbPath, parsed.outPath); err != nil {
			return err
		}
	}

	h, err := planning.OpenReadOnly(ctx, parsed.dbPath)
	if err != nil {
		return err
	}
	defer h.Close()

	res, err := h.ExportPacket(ctx, parsed.req)
	if err != nil {
		return err
	}
	if res.Format == planning.PacketFormatHTML {
		if err := RenderExportPacketHTML(&res); err != nil {
			return err
		}
	}

	payload, err := encodePacketPayload(res)
	if err != nil {
		return err
	}

	if parsed.outPath != "" {
		if err := writePacketFileAtomic(parsed.dbPath, parsed.outPath, payload, parsed.force); err != nil {
			return err
		}
		if o.mode == inputcli.JSON {
			return encodePacketJSONResult(out, res)
		}
		_, err = fmt.Fprintf(out, "Wrote %s %s packet to %s (sha256 %s)\n", res.Kind, res.Format, parsed.outPath, res.PacketDigest)
		return err
	}

	if o.mode == inputcli.JSON {
		return encodePacketJSONResult(out, res)
	}
	_, err = out.Write(payload)
	return err
}

func parsePacketCLIArgs(o options, args []string) (parsedPacketCLI, bool, error) {
	if len(args) == 0 {
		return parsedPacketCLI{}, false, contractjson.At("kind", errors.New("packet kind is required: spouse, continuity, ownership, cpa, or estate; run planfi help packet"))
	}

	flags := flag.NewFlagSet("packet", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	subDB := flags.String("db", "", "household SQLite file or store URL")
	asOf := flags.String("as-of", "", "snapshot civil date YYYY-MM-DD")
	taxYearRaw := flags.String("tax-year", "", "tax year YYYY (cpa packet only)")
	scope := flags.String("scope", "", "ViewScope override")
	visibilityPolicyPath := flags.String("visibility-policy", "", "VisibilityPolicy/v1 JSON file path")
	format := flags.String("format", "", "output format: html, json, or svg")
	outPath := flags.String("out", "", "atomic output file path (0600)")
	force := flags.Bool("force", false, "overwrite existing --out file")
	scenario := flags.String("scenario", "", "active Invest scenario ID (spouse packet only)")
	fromDate := flags.String("from-date", "", "net worth bridge start date (spouse packet only)")

	seen := map[string]bool{}
	sawEmptySubDB := false
	var kindArg string
	remaining := args
	sawTerminator := false

	for len(remaining) > 0 {
		if sawTerminator {
			if kindArg == "" {
				kindArg = remaining[0]
				remaining = remaining[1:]
				continue
			}
			return parsedPacketCLI{}, false, contractjson.Invalid(fmt.Errorf("unexpected argument %q; see planfi help packet", remaining[0]))
		}
		if remaining[0] == "--" {
			sawTerminator = true
			remaining = remaining[1:]
			continue
		}
		if err := flags.Parse(remaining); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return parsedPacketCLI{}, true, nil
			}
			if strings.Contains(err.Error(), "-tax-year") {
				return parsedPacketCLI{}, false, contractjson.At("taxYear", err)
			}
			return parsedPacketCLI{}, false, contractjson.Invalid(err)
		}
		flags.Visit(func(f *flag.Flag) {
			seen[f.Name] = true
			if f.Name == "db" && strings.TrimSpace(*subDB) == "" {
				sawEmptySubDB = true
			}
		})
		pos := flags.Args()
		if len(pos) == 0 {
			break
		}
		// Detect if flags.Parse terminated because of an explicit "--".
		consumed := len(remaining) - len(pos)
		if consumed > 0 && remaining[consumed-1] == "--" {
			sawTerminator = true
		}
		if kindArg == "" {
			kindArg = pos[0]
			remaining = pos[1:]
			continue
		}
		return parsedPacketCLI{}, false, contractjson.Invalid(fmt.Errorf("unexpected argument %q; see planfi help packet", pos[0]))
	}

	if kindArg == "" {
		return parsedPacketCLI{}, false, contractjson.At("kind", errors.New("packet kind is required: spouse, continuity, ownership, cpa, or estate; run planfi help packet"))
	}
	kind, err := planning.ParsePacketKind(kindArg)
	if err != nil {
		return parsedPacketCLI{}, false, err
	}

	asOfVal := *asOf
	if !seen["as-of"] {
		asOfVal = packetNow().Format("2006-01-02")
	}

	formatVal := planning.PacketFormatHTML
	if seen["format"] {
		parsedFormat, err := planning.ParsePacketFormat(*format)
		if err != nil {
			return parsedPacketCLI{}, false, err
		}
		formatVal = parsedFormat
	}

	if seen["scope"] && seen["visibility-policy"] {
		return parsedPacketCLI{}, false, contractjson.At("visibilityPolicy", errors.New("--visibility-policy cannot be specified together with --scope"))
	}

	var scopeVal planning.ViewScope
	if seen["scope"] {
		parsedScope, err := planning.ParseViewScope(*scope)
		if err != nil {
			return parsedPacketCLI{}, false, err
		}
		scopeVal = parsedScope
	}

	var visibilityPolicyVal *planning.VisibilityPolicy
	if seen["visibility-policy"] {
		if strings.TrimSpace(*visibilityPolicyPath) == "" {
			return parsedPacketCLI{}, false, contractjson.At("visibilityPolicy", errors.New("visibilityPolicy file path must be non-empty"))
		}
		parsedPolicy, err := planning.ParseVisibilityPolicyFile(*visibilityPolicyPath)
		if err != nil {
			return parsedPacketCLI{}, false, contractjson.At("visibilityPolicy", err)
		}
		visibilityPolicyVal = &parsedPolicy
	}

	taxYearVal := 0
	if seen["tax-year"] {
		if kind != planning.PacketKindCPA {
			return parsedPacketCLI{}, false, contractjson.At("taxYear", fmt.Errorf("taxYear is only supported for cpa packets, not %q", kind))
		}
		parsedYear, err := parseStrictDecimalTaxYear(*taxYearRaw)
		if err != nil {
			return parsedPacketCLI{}, false, contractjson.At("taxYear", err)
		}
		taxYearVal = parsedYear
	}

	scenarioVal := ""
	if seen["scenario"] {
		if kind != planning.PacketKindSpouse {
			return parsedPacketCLI{}, false, contractjson.At("scenario", fmt.Errorf("scenario is only supported for spouse packets, not %q", kind))
		}
		if strings.TrimSpace(*scenario) == "" {
			return parsedPacketCLI{}, false, contractjson.At("scenario", errors.New("scenario must be non-empty"))
		}
		scenarioVal = *scenario
	}

	fromDateVal := ""
	if seen["from-date"] {
		if kind != planning.PacketKindSpouse {
			return parsedPacketCLI{}, false, contractjson.At("fromDate", fmt.Errorf("fromDate is only supported for spouse packets, not %q", kind))
		}
		if strings.TrimSpace(*fromDate) == "" {
			return parsedPacketCLI{}, false, contractjson.At("fromDate", errors.New("fromDate must be a calendar date YYYY-MM-DD"))
		}
		fromDateVal = *fromDate
	}

	if seen["out"] && strings.TrimSpace(*outPath) == "" {
		return parsedPacketCLI{}, false, contractjson.At("out", errors.New("out file path must be non-empty"))
	}

	req := planning.ExportPacketRequest{
		Kind:             kind,
		AsOf:             asOfVal,
		Format:           formatVal,
		ViewScope:        scopeVal,
		VisibilityPolicy: visibilityPolicyVal,
		TaxYear:          taxYearVal,
		Scenario:         scenarioVal,
		FromDate:         fromDateVal,
	}
	canonReq, err := req.Canonical()
	if err != nil {
		return parsedPacketCLI{}, false, err
	}

	if sawEmptySubDB || (seen["db"] && strings.TrimSpace(*subDB) == "") || (o.path != "" && strings.TrimSpace(o.path) == "") {
		return parsedPacketCLI{}, false, contractjson.Invalid(errors.New("--db requires a household path or URL"))
	}
	dbPath := *subDB
	if o.path != "" && dbPath != "" && o.path != dbPath {
		return parsedPacketCLI{}, false, contractjson.Invalid(errors.New("conflicting --db values provided before and after packet"))
	}
	if dbPath == "" {
		dbPath = o.path
	}
	if dbPath == "" {
		dbPath = os.Getenv("PLANFI_DB")
	}
	if strings.TrimSpace(dbPath) == "" {
		return parsedPacketCLI{}, false, errors.New("supply --db or PLANFI_DB for planfi packet")
	}

	return parsedPacketCLI{
		dbPath:  dbPath,
		outPath: *outPath,
		force:   *force,
		req:     canonReq,
	}, false, nil
}

func encodePacketPayload(res planning.ExportPacketResult) ([]byte, error) {
	switch res.Format {
	case planning.PacketFormatHTML:
		return []byte(res.HTML), nil
	case planning.PacketFormatSVG:
		return []byte(res.SVG), nil
	case planning.PacketFormatJSON:
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	default:
		return nil, contractjson.At("format", fmt.Errorf("unsupported packet format %q", res.Format))
	}
}

func encodePacketJSONResult(out io.Writer, res planning.ExportPacketResult) error {
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	return enc.Encode(res)
}

func parseStrictDecimalTaxYear(raw string) (int, error) {
	if len(raw) != 4 {
		return 0, fmt.Errorf("taxYear must be a four-digit decimal year YYYY from 1900 through 2199; got %q", raw)
	}
	year := 0
	for i := 0; i < 4; i++ {
		ch := raw[i]
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("taxYear must be a four-digit decimal year YYYY from 1900 through 2199; got %q", raw)
		}
		year = year*10 + int(ch-'0')
	}
	if year < 1900 || year > 2199 {
		return 0, fmt.Errorf("taxYear must be a four-digit decimal year YYYY from 1900 through 2199; got %q", raw)
	}
	return year, nil
}

func validatePacketOutputPath(sourceDB, dest string) error {
	if strings.TrimSpace(dest) == "" || storage.Scheme(sourceDB) != "" {
		return nil
	}
	srcAbs, err := storage.Path(sourceDB)
	if err != nil {
		return err
	}
	destAbs, err := filepath.Abs(dest)
	if err != nil {
		return err
	}

	destCanon := canonicalizePacketPath(destAbs)
	destDirCanon := filepath.Join(canonicalizePacketPath(filepath.Dir(destAbs)), filepath.Base(destAbs))
	destCandidates := []string{filepath.Clean(destAbs), destDirCanon, destCanon}

	destStat, destStatErr := os.Stat(destAbs)
	destLstat, destLstatErr := os.Lstat(destAbs)

	srcBases := []string{
		filepath.Clean(srcAbs),
		filepath.Join(canonicalizePacketPath(filepath.Dir(srcAbs)), filepath.Base(srcAbs)),
		canonicalizePacketPath(srcAbs),
	}
	seenProtected := map[string]struct{}{}
	sidecarSuffixes := []string{"", "-journal", "-wal", "-shm"}
	for _, base := range srcBases {
		for _, suffix := range sidecarSuffixes {
			protected := filepath.Clean(base + suffix)
			if _, ok := seenProtected[protected]; ok {
				continue
			}
			seenProtected[protected] = struct{}{}
			for _, candidate := range destCandidates {
				if samePacketPath(candidate, protected) {
					return contractjson.At("out", fmt.Errorf("output file %q cannot target the source SQLite household database or its journal/WAL/shared-memory files", dest))
				}
			}
			if protStat, err := os.Stat(protected); err == nil {
				if (destStatErr == nil && os.SameFile(protStat, destStat)) ||
					(destLstatErr == nil && os.SameFile(protStat, destLstat)) {
					return contractjson.At("out", fmt.Errorf("output file %q cannot target the source SQLite household database or its journal/WAL/shared-memory files", dest))
				}
			}
		}
	}
	return nil
}

func canonicalizePacketPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	var suffix []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs)
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := make([]string, 0, len(suffix)+1)
			parts = append(parts, resolved)
			for i := len(suffix) - 1; i >= 0; i-- {
				parts = append(parts, suffix[i])
			}
			return filepath.Clean(filepath.Join(parts...))
		}
	}
}

func samePacketPath(a, b string) bool {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func writePacketFileAtomic(sourceDB, dest string, data []byte, force bool) error {
	if err := validatePacketOutputPath(sourceDB, dest); err != nil {
		return err
	}
	info, err := os.Lstat(dest)
	if err == nil {
		if info.IsDir() {
			return fmt.Errorf("output path %q is a directory", dest)
		}
		if !force {
			return fmt.Errorf("output file %q already exists; pass --force to overwrite: %w", dest, os.ErrExist)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".planfi-packet-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	if !force {
		if err := os.Link(tmpPath, dest); err != nil {
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("output file %q already exists; pass --force to overwrite: %w", dest, os.ErrExist)
			}
			return err
		}
		return nil
	}

	if err := os.Rename(tmpPath, dest); err != nil {
		return err
	}
	cleanup = false
	return nil
}
