package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	inputcli "github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/KameronKales/planfi-cli/planning/continuity"
)

const packetVerifyBundleUsage = `Usage: planfi [--json] packet verify-bundle [OPTIONS] FILE

Authenticate and verify an encrypted FamilyContinuityBundle/v1 offline without
opening PLANFI_DB or any default household database.
Anyone with the bundle and passphrase can recover the full household snapshot and
history (plus SQLite copy when included); ViewScope applies only to rendered packets.

Options:
  --extract NEWDIR          Extract verified bundle members privately into NEWDIR (fails if it exists).
  --passphrase-file FILE    Read bundle passphrase from a regular file (1..4096 bytes).
  --passphrase-env VAR      Read bundle passphrase from environment variable VAR.
  --passphrase-stdin        Read bundle passphrase from one line on stdin.

If no passphrase flag is provided, PLANFI_BACKUP_PASSPHRASE is used.
A literal --passphrase flag is intentionally not supported.
`

var (
	continuityExportFn  = continuity.Export
	continuityVerifyFn  = continuity.Verify
	continuityExtractFn = continuity.Extract
)

type packetBundleMode int

const (
	packetBundleModeNone packetBundleMode = iota
	packetBundleModeExport
	packetBundleModeVerify
)

// detectPacketBundleMode inspects packet subcommand arguments (before "--") to
// route continuity bundle export and verify-bundle invocations without altering
// existing planfi packet behavior.
func detectPacketBundleMode(args []string) packetBundleMode {
	var (
		sawVerify         bool
		sawExportFlag     bool
		sawPassphraseFlag bool
		sawExtractFlag    bool
		sawPositional     bool
	)
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			if !sawPositional && i+1 < len(args) && args[i+1] == "verify-bundle" {
				sawVerify = true
			}
			break
		}
		if strings.HasPrefix(tok, "-") && tok != "-" {
			name := strings.TrimLeft(tok, "-")
			hasEq := false
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				name = name[:eq]
				hasEq = true
			}
			switch name {
			case "bundle", "embed-document", "document-root":
				sawExportFlag = true
				if !hasEq && i+1 < len(args) {
					i++
				}
			case "extract":
				sawExtractFlag = true
				if !hasEq && i+1 < len(args) {
					i++
				}
			case "passphrase-file", "passphrase-env":
				sawPassphraseFlag = true
				if !hasEq && i+1 < len(args) {
					i++
				}
			case "passphrase-stdin":
				sawPassphraseFlag = true
			case "passphrase":
				sawPassphraseFlag = true
				if !hasEq && i+1 < len(args) {
					i++
				}
			case "db", "as-of", "tax-year", "scope", "view-scope", "visibility-policy", "format", "out", "scenario", "from-date":
				if !hasEq && i+1 < len(args) {
					i++
				}
			}
			continue
		}
		if !sawPositional {
			sawPositional = true
			if tok == "verify-bundle" {
				sawVerify = true
			}
		}
	}
	if sawVerify {
		return packetBundleModeVerify
	}
	if sawExportFlag || sawPassphraseFlag || sawExtractFlag {
		return packetBundleModeExport
	}
	return packetBundleModeNone
}

type stringSliceFlag struct {
	values   []string
	hasEmpty bool
}

func (s *stringSliceFlag) String() string { return strings.Join(s.values, ",") }

func (s *stringSliceFlag) Set(v string) error {
	if strings.TrimSpace(v) == "" {
		s.hasEmpty = true
	}
	s.values = append(s.values, v)
	return nil
}

func runPacketContinuityBundle(ctx context.Context, o options, args []string, in io.Reader, out io.Writer) error {
	flags := flag.NewFlagSet("packet-bundle", flag.ContinueOnError)
	flags.SetOutput(io.Discard)

	subDB := flags.String("db", "", "household SQLite file or store URL")
	asOf := flags.String("as-of", "", "snapshot civil date YYYY-MM-DD")
	bundlePath := flags.String("bundle", "", "destination encrypted bundle file path")
	documentRoot := flags.String("document-root", "", "trusted local directory root for embedded PDFs")
	embedDocs := &stringSliceFlag{}
	flags.Var(embedDocs, "embed-document", "DocumentRef ID to embed (repeatable)")
	passFile := flags.String("passphrase-file", "", "read bundle passphrase from regular file")
	passEnv := flags.String("passphrase-env", "", "read bundle passphrase from environment variable")
	passStdin := flags.Bool("passphrase-stdin", false, "read bundle passphrase from stdin")

	// Register conflicting packet flags explicitly so their values are never
	// echoed in parse errors and conflicts fail closed with invalid_input.
	_ = flags.String("scope", "", "")
	_ = flags.String("view-scope", "", "")
	_ = flags.String("format", "", "")
	_ = flags.String("out", "", "")
	_ = flags.Bool("force", false, "")
	_ = flags.String("tax-year", "", "")
	_ = flags.String("scenario", "", "")
	_ = flags.String("from-date", "", "")
	_ = flags.String("extract", "", "")

	seen := map[string]bool{}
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
			return invalidBundleInput("unexpected positional argument for continuity bundle export")
		}
		if remaining[0] == "--" {
			sawTerminator = true
			remaining = remaining[1:]
			continue
		}
		if err := flags.Parse(remaining); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				if _, werr := io.WriteString(out, packetUsage); werr != nil {
					return &continuity.Error{Code: continuity.ErrorCodeCommandFailed, Message: "failed to write usage output"}
				}
				return flag.ErrHelp
			}
			return invalidBundleInput("invalid continuity bundle flags or arguments")
		}
		flags.Visit(func(f *flag.Flag) {
			seen[f.Name] = true
		})
		pos := flags.Args()
		if len(pos) == 0 {
			break
		}
		consumed := len(remaining) - len(pos)
		if consumed > 0 && remaining[consumed-1] == "--" {
			sawTerminator = true
		}
		if kindArg == "" {
			kindArg = pos[0]
			remaining = pos[1:]
			continue
		}
		return invalidBundleInput("unexpected positional argument for continuity bundle export")
	}

	for _, conflict := range []string{"scope", "view-scope", "format", "out", "force", "tax-year", "scenario", "from-date", "extract"} {
		if seen[conflict] {
			return invalidBundleInput("conflicting flags are not allowed with --bundle")
		}
	}

	if kindArg == "" {
		return invalidBundleInput("packet continuity is required with --bundle")
	}
	kind, err := planning.ParsePacketKind(kindArg)
	if err != nil || kind != planning.PacketKindContinuity {
		return invalidBundleInput("--bundle is only supported for packet continuity")
	}

	if !seen["bundle"] || strings.TrimSpace(*bundlePath) == "" {
		return invalidBundleInput("--bundle requires a destination file path")
	}

	if embedDocs.hasEmpty {
		return invalidBundleInput("--embed-document requires a non-empty document identifier")
	}
	if seen["document-root"] && strings.TrimSpace(*documentRoot) == "" {
		return invalidBundleInput("--document-root requires a local directory path")
	}
	if len(embedDocs.values) > 0 && strings.TrimSpace(*documentRoot) == "" {
		return invalidBundleInput("--document-root is required when --embed-document is specified")
	}

	asOfVal := *asOf
	if seen["as-of"] {
		if strings.TrimSpace(asOfVal) == "" {
			return invalidBundleInput("asOf must be a valid YYYY-MM-DD civil date")
		}
	} else {
		asOfVal = packetNow().Format("2006-01-02")
	}

	if (seen["db"] && strings.TrimSpace(*subDB) == "") || (o.path != "" && strings.TrimSpace(o.path) == "") {
		return invalidBundleInput("--db requires a household path or URL")
	}
	dbPath := *subDB
	if o.path != "" && dbPath != "" && o.path != dbPath {
		return invalidBundleInput("conflicting --db values provided")
	}
	if dbPath == "" {
		dbPath = o.path
	}
	if dbPath == "" {
		dbPath = os.Getenv("PLANFI_DB")
	}
	if strings.TrimSpace(dbPath) == "" {
		return invalidBundleInput("source household is required; supply --db or PLANFI_DB")
	}

	pass, err := inputcli.ReadBackupPassphrase(inputcli.PassphraseOptions{
		HasFile:  seen["passphrase-file"],
		File:     *passFile,
		HasEnv:   seen["passphrase-env"],
		Env:      *passEnv,
		UseStdin: *passStdin,
	}, in)
	if err != nil {
		return sanitizePassphraseError(err)
	}
	defer clear(pass)

	receipt, err := continuityExportFn(ctx, continuity.ExportRequest{
		Source:           dbPath,
		Destination:      *bundlePath,
		AsOf:             asOfVal,
		DocumentRoot:     *documentRoot,
		EmbedDocumentIDs: embedDocs.values,
	}, pass)
	if err != nil {
		return ensureSanitizedBundleError(err)
	}
	return writeBundleReceiptOutput(o.mode, out, "Exported", receipt)
}

func runPacketVerifyBundle(ctx context.Context, o options, args []string, in io.Reader, out io.Writer) error {
	flags := flag.NewFlagSet("packet-verify-bundle", flag.ContinueOnError)
	flags.SetOutput(io.Discard)

	extractDir := flags.String("extract", "", "destination directory for verified extracted bundle")
	passFile := flags.String("passphrase-file", "", "read bundle passphrase from regular file")
	passEnv := flags.String("passphrase-env", "", "read bundle passphrase from environment variable")
	passStdin := flags.Bool("passphrase-stdin", false, "read bundle passphrase from stdin")

	// Register disallowed flags so their values are never echoed on error.
	_ = flags.String("db", "", "")
	_ = flags.String("bundle", "", "")
	_ = flags.String("as-of", "", "")
	_ = flags.String("document-root", "", "")
	_ = flags.String("embed-document", "", "")
	_ = flags.String("scope", "", "")
	_ = flags.String("view-scope", "", "")
	_ = flags.String("format", "", "")
	_ = flags.String("out", "", "")
	_ = flags.Bool("force", false, "")
	_ = flags.String("tax-year", "", "")
	_ = flags.String("scenario", "", "")
	_ = flags.String("from-date", "", "")

	seen := map[string]bool{}
	var positionals []string
	remaining := args
	sawTerminator := false

	for len(remaining) > 0 {
		if sawTerminator {
			positionals = append(positionals, remaining[0])
			remaining = remaining[1:]
			continue
		}
		if remaining[0] == "--" {
			sawTerminator = true
			remaining = remaining[1:]
			continue
		}
		if err := flags.Parse(remaining); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				if _, werr := io.WriteString(out, packetVerifyBundleUsage); werr != nil {
					return &continuity.Error{Code: continuity.ErrorCodeCommandFailed, Message: "failed to write usage output"}
				}
				return flag.ErrHelp
			}
			return invalidBundleInput("invalid packet verify-bundle flags or arguments")
		}
		flags.Visit(func(f *flag.Flag) {
			seen[f.Name] = true
		})
		pos := flags.Args()
		if len(pos) == 0 {
			break
		}
		consumed := len(remaining) - len(pos)
		if consumed > 0 && remaining[consumed-1] == "--" {
			sawTerminator = true
		}
		positionals = append(positionals, pos[0])
		remaining = pos[1:]
	}

	if o.path != "" || seen["db"] {
		return invalidBundleInput("--db is not allowed with packet verify-bundle")
	}
	for _, disallowed := range []string{"bundle", "as-of", "document-root", "embed-document", "scope", "view-scope", "format", "out", "force", "tax-year", "scenario", "from-date"} {
		if seen[disallowed] {
			return invalidBundleInput("unsupported flag for packet verify-bundle")
		}
	}

	if len(positionals) < 1 || positionals[0] != "verify-bundle" {
		return invalidBundleInput("invalid packet verify-bundle command")
	}
	if len(positionals) < 2 || strings.TrimSpace(positionals[1]) == "" {
		return invalidBundleInput("bundle file path is required")
	}
	if len(positionals) > 2 {
		return invalidBundleInput("unexpected positional argument for packet verify-bundle")
	}
	bundleFile := positionals[1]

	if seen["extract"] && strings.TrimSpace(*extractDir) == "" {
		return invalidBundleInput("--extract requires a destination directory path")
	}

	pass, err := inputcli.ReadBackupPassphrase(inputcli.PassphraseOptions{
		HasFile:  seen["passphrase-file"],
		File:     *passFile,
		HasEnv:   seen["passphrase-env"],
		Env:      *passEnv,
		UseStdin: *passStdin,
	}, in)
	if err != nil {
		return sanitizePassphraseError(err)
	}
	defer clear(pass)

	var receipt continuity.Receipt
	verb := "Verified"
	if seen["extract"] {
		verb = "Extracted"
		receipt, err = continuityExtractFn(ctx, bundleFile, *extractDir, pass)
	} else {
		receipt, err = continuityVerifyFn(ctx, bundleFile, pass)
	}
	if err != nil {
		return ensureSanitizedBundleError(err)
	}
	return writeBundleReceiptOutput(o.mode, out, verb, receipt)
}

func writeBundleReceiptOutput(mode inputcli.Mode, out io.Writer, verb string, receipt continuity.Receipt) error {
	if mode == inputcli.JSON {
		enc := json.NewEncoder(out)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(receipt); err != nil {
			return &continuity.Error{Code: continuity.ErrorCodeCommandFailed, Message: "failed to encode bundle receipt"}
		}
		return nil
	}
	if _, err := fmt.Fprintf(
		out,
		"%s %s (as-of %s, encrypted=%t, portable-restore=%s, sqlite-check=%s)\n",
		verb,
		receipt.Format,
		receipt.AsOf,
		receipt.Encrypted,
		receipt.PortableRestore,
		receipt.SQLiteCheck,
	); err != nil {
		return &continuity.Error{Code: continuity.ErrorCodeCommandFailed, Message: "failed to write bundle receipt"}
	}
	return nil
}

func invalidBundleInput(msg string) *continuity.Error {
	return &continuity.Error{
		Code:    continuity.ErrorCodeInvalidInput,
		Message: msg,
	}
}

func sanitizePassphraseError(err error) *continuity.Error {
	switch {
	case errors.Is(err, inputcli.ErrPassphraseConflict):
		return invalidBundleInput("supply at most one passphrase channel")
	case errors.Is(err, inputcli.ErrPassphraseRequired):
		return invalidBundleInput("bundle passphrase is required")
	case errors.Is(err, inputcli.ErrPassphraseEmpty):
		return invalidBundleInput("bundle passphrase must not be empty")
	case errors.Is(err, inputcli.ErrPassphraseTooLong):
		return invalidBundleInput("bundle passphrase exceeds maximum length")
	default:
		return invalidBundleInput("invalid or unavailable passphrase channel")
	}
}

func ensureSanitizedBundleError(err error) error {
	var ce *continuity.Error
	if errors.As(err, &ce) && ce != nil && ce.Code.IsValid() {
		return ce
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &continuity.Error{Code: continuity.ErrorCodeCanceled, Message: "continuity bundle operation canceled"}
	}
	return &continuity.Error{Code: continuity.ErrorCodeCommandFailed, Message: "continuity bundle operation failed"}
}
