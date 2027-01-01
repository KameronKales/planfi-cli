// Package cli provides the PlanFi command entry point for custom builds.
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
	"strings"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	samples "github.com/KameronKales/planfi-cli/examples"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/marketdata"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/validation"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/KameronKales/planfi-cli/planning/continuity"
	"github.com/KameronKales/planfi-cli/quotes"
)

var releaseVersion = engine.Version()

var commandNames = []string{"demo", "ops", "guide", "welcome", "invest", "budget", "review", "packet", "data", "mcp", "version"}

const usage = `Usage: planfi [--interactive | --non-interactive | --json] [--db TARGET] COMMAND

  demo     Compare saving more (planfi demo) or moving payday (planfi demo budget).
  ops      Run planfi ops examples for sample forecasts or planfi ops help for typed operations.
  guide    Read the offline guides. Start with planfi guide start.
  welcome  Choose a guided session or learn how to call PlanFi from an app.
  invest   Create a financial plan, project investments and test retirement spending.
  budget   Schedule income and bills, track cards and forecast cash.
  review   Review household progress and save or replay a dated snapshot.
  packet   Export offline HTML, JSON, or SVG household and advisor packets.
  data     Manage local data, backups and optional vendor updates.
  mcp      Run an offline stdio MCP JSON-RPC 2.0 server for AI assistants and local apps.
  version  Print the PlanFi release version.

In a terminal, run planfi to open the welcome menu. For scripts, --non-interactive
disables prompts. For applications, --json returns one versioned JSON response.
Set PLANFI_DB or --db to a household file or PostgreSQL URL.
For scoped standing-authorization ops, pair --standing-auth-actor ID with --standing-auth-as-of YYYY-MM-DD|RFC3339.
Use - for JSON input on stdin. Run planfi help invest, planfi help budget, or planfi help ops forecast.
`

// Config customizes a PlanFi command without changing process-wide state.
type Config struct {
	// QuoteResolver may supply an adapter for an application-defined provider.
	// Return (nil, nil) to use the built-in resolver for that name.
	QuoteResolver quotes.Resolver
}

func (c Config) resolveQuotes(name, location string) (quotes.Provider, error) {
	if c.QuoteResolver != nil {
		p, err := c.QuoteResolver(name, location)
		if err != nil || p != nil {
			return p, err
		}
	}
	return marketdata.OpenQuoteProvider(name, location)
}

type options struct {
	config            Config
	mode              cli.Mode
	path              string
	standingAuthScope *planning.StandingAuthorizationScope
}

func globalOptions(args []string) (options, []string, error) {
	var o options
	var interactive, batch, machine bool
	var standingAuthActor, standingAuthAsOf string
	var standingAuthActorSet, standingAuthAsOfSet bool
	var parseErr error
	setErr := func(err error) {
		if parseErr == nil {
			parseErr = err
		}
	}
parse:
	for len(args) > 0 {
		arg := args[0]
		switch {
		case arg == "--interactive":
			interactive = true
		case arg == "--non-interactive":
			batch = true
		case arg == "--json":
			machine = true
		case arg == "--db" || arg == "-db":
			if len(args) < 2 || args[1] == "" {
				setErr(errors.New("--db requires a household path or URL"))
				break parse
			}
			o.path = args[1]
			args = args[1:]
		case strings.HasPrefix(arg, "--db="):
			o.path = strings.TrimPrefix(arg, "--db=")
			if o.path == "" {
				setErr(errors.New("--db requires a household path or URL"))
			}
		case arg == "--standing-auth-actor":
			if standingAuthActorSet {
				setErr(contractjson.Invalid(errors.New("--standing-auth-actor cannot be repeated")))
			}
			if len(args) < 2 || args[1] == "" {
				setErr(contractjson.Invalid(errors.New("--standing-auth-actor requires an actor ID")))
				break parse
			}
			standingAuthActor = args[1]
			standingAuthActorSet = true
			args = args[1:]
		case strings.HasPrefix(arg, "--standing-auth-actor="):
			if standingAuthActorSet {
				setErr(contractjson.Invalid(errors.New("--standing-auth-actor cannot be repeated")))
			}
			standingAuthActor = strings.TrimPrefix(arg, "--standing-auth-actor=")
			standingAuthActorSet = true
			if standingAuthActor == "" {
				setErr(contractjson.Invalid(errors.New("--standing-auth-actor requires an actor ID")))
			}
		case arg == "--standing-auth-as-of":
			if standingAuthAsOfSet {
				setErr(contractjson.Invalid(errors.New("--standing-auth-as-of cannot be repeated")))
			}
			if len(args) < 2 || args[1] == "" {
				setErr(contractjson.Invalid(errors.New("--standing-auth-as-of requires YYYY-MM-DD or RFC 3339 timestamp")))
				break parse
			}
			standingAuthAsOf = args[1]
			standingAuthAsOfSet = true
			args = args[1:]
		case strings.HasPrefix(arg, "--standing-auth-as-of="):
			if standingAuthAsOfSet {
				setErr(contractjson.Invalid(errors.New("--standing-auth-as-of cannot be repeated")))
			}
			standingAuthAsOf = strings.TrimPrefix(arg, "--standing-auth-as-of=")
			standingAuthAsOfSet = true
			if standingAuthAsOf == "" {
				setErr(contractjson.Invalid(errors.New("--standing-auth-as-of requires YYYY-MM-DD or RFC 3339 timestamp")))
			}
		case arg == "--":
			args = args[1:]
			break parse
		default:
			break parse
		}
		args = args[1:]
	}
	switch {
	case machine:
		o.mode = cli.JSON
	case batch:
		o.mode = cli.Batch
	case interactive:
		o.mode = cli.Interactive
	}
	if interactive && (batch || machine) {
		setErr(errors.New("--interactive conflicts with --non-interactive and --json"))
	}
	if parseErr == nil && (standingAuthActorSet || standingAuthAsOfSet) {
		switch {
		case standingAuthActorSet && !standingAuthAsOfSet:
			setErr(contractjson.Invalid(errors.New("--standing-auth-actor requires --standing-auth-as-of <YYYY-MM-DD|RFC3339>")))
		case !standingAuthActorSet && standingAuthAsOfSet:
			setErr(contractjson.Invalid(errors.New("--standing-auth-as-of requires --standing-auth-actor <ACTOR_ID>")))
		default:
			if err := planning.ValidateStandingAuthActorID(standingAuthActor); err != nil {
				setErr(fmt.Errorf("--standing-auth-actor: %w", err))
			} else if evalInstant, err := planning.ParseStandingAuthAsOf(standingAuthAsOf); err != nil {
				setErr(fmt.Errorf("--standing-auth-as-of: %w", err))
			} else {
				pinned := evalInstant
				o.standingAuthScope = &planning.StandingAuthorizationScope{
					ActorID:     standingAuthActor,
					EvalInstant: func() time.Time { return pinned },
				}
			}
		}
	}
	return o, args, parseErr
}

// Run executes a command using caller-provided streams. A nil input is an empty stream.
func Run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	return (Config{}).Run(ctx, args, in, out)
}

// Run executes a command with this configuration.
func (c Config) Run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if in == nil {
		in = strings.NewReader("")
	}
	o, args, err := globalOptions(args)
	o.config = c
	if o.mode != cli.JSON {
		if err != nil {
			return err
		}
		return dispatch(ctx, o, args, in, out)
	}
	var result bytes.Buffer
	if err == nil {
		err = dispatch(ctx, o, args, in, &result)
	}
	if errors.Is(err, flag.ErrHelp) {
		err = nil
	}
	response := map[string]any{"apiVersion": 1, "ok": err == nil}
	if err == nil {
		raw := bytes.TrimSpace(result.Bytes())
		switch {
		case len(raw) == 0:
			response["result"] = nil
		case json.Valid(raw):
			response["result"] = json.RawMessage(raw)
		default:
			response["result"] = strings.TrimSuffix(result.String(), "\n")
		}
	} else {
		var bundleErr *continuity.Error
		if errors.As(err, &bundleErr) && bundleErr != nil && bundleErr.Code.IsValid() {
			msg := bundleErr.Message
			if msg == "" {
				msg = bundleErr.Code.String()
			}
			response["error"] = map[string]any{
				"code":    bundleErr.Code.String(),
				"message": msg,
			}
		} else {
			code := cliJSONErrorCode(args, err)
			detail := map[string]any{"code": code, "message": err.Error()}
			var syntax *requestSyntaxError
			if errors.As(err, &syntax) {
				detail["source"] = syntax.source
				detail["line"] = syntax.line
				detail["column"] = syntax.column
			}
			var inputError *validation.Error
			if errors.As(err, &inputError) && inputError.Path != "" {
				detail["path"] = inputError.Path
			}
			if pointer, ok := planning.InputPointer(err); ok {
				detail["pointer"] = pointer
			}
			response["error"] = detail
		}
	}
	if writeErr := json.NewEncoder(out).Encode(response); writeErr != nil {
		return writeErr
	}
	if err != nil {
		return &reportedError{err}
	}
	return nil
}

// The JSON error has already been delivered to stdout for the calling app.
type reportedError struct{ error }

func (e *reportedError) Unwrap() error { return e.error }

func cliJSONErrorCode(args []string, err error) string {
	code := "command_failed"
	if (len(args) > 0 && (args[0] == "ops" || args[0] == "packet")) || (len(args) > 1 && args[0] == "invest" && args[1] == "accounts") {
		switch {
		case errors.Is(err, planning.ErrRevisionConflict):
			code = "revision_conflict"
		case errors.Is(err, planning.ErrScenarioNotFound):
			code = "not_found"
		case errors.Is(err, planning.ErrIncompatibleReceipt):
			code = "incompatible_version"
		case errors.Is(err, planning.ErrScenarioExists):
			code = "already_exists"
		case len(args) > 0 && args[0] == "packet" && errors.Is(err, os.ErrExist):
			code = "already_exists"
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			code = "canceled"
		}
	}
	switch {
	case errors.Is(err, planning.ErrScopeWideningDenied):
		code = "scope_widening_denied"
	case errors.Is(err, planning.ErrWriteNotPermitted):
		code = "write_not_permitted"
	case errors.Is(err, planning.ErrInvalidInput):
		code = "invalid_input"
	case errors.Is(err, cli.ErrInteractive):
		code = "interactive_required"
	case errors.Is(err, cli.ErrInput):
		code = "input_required"
	}
	return code
}

func dispatch(ctx context.Context, o options, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || args[0] == "welcome" {
		if len(args) > 1 {
			return errors.New("usage: planfi welcome")
		}
		if o.mode == cli.Interactive || o.mode == cli.Auto && cli.Terminal(in) && cli.Terminal(out) {
			return welcome(ctx, o, in, out)
		}
		if o.mode == cli.JSON {
			return json.NewEncoder(out).Encode(map[string]any{"commands": commandNames, "input": "Use - for a JSON document on stdin.", "help": "Run planfi --json invest help or planfi --json budget help."})
		}
		_, err := io.WriteString(out, "Welcome to PlanFi. Plan your investments and household cash flow locally.\n\n"+usage)
		return err
	}
	cmd, rest := args[0], args[1:]
	if o.standingAuthScope != nil && cmd != "ops" {
		return fmt.Errorf("%w: --standing-auth-actor and --standing-auth-as-of are only supported with planfi ops", planning.ErrWriteNotPermitted)
	}
	if o.path != "" {
		switch cmd {
		case "review", "data", "invest", "budget":
			rest = append([]string{"-db", o.path}, rest...)
		}
	}
	switch cmd {
	case "ops":
		opCtx := ctx
		if o.standingAuthScope != nil {
			opCtx = withStandingAuthScope(opCtx, *o.standingAuthScope)
		}
		return operations(opCtx, o.path, rest, in, out)
	case "guide":
		return runGuide(o.mode == cli.JSON, rest, out)
	case "demo":
		if len(rest) > 0 && rest[0] == "budget" {
			return budget.Demo(rest[1:], out, o.mode == cli.JSON)
		}
		doc, err := planwire.ToEngine([]byte(samples.Plan))
		if err != nil {
			return err
		}
		return invest.Demo(doc, rest, out, o.mode == cli.JSON)
	case "version", "--version", "-V":
		if len(rest) != 0 {
			return errors.New("usage: planfi version")
		}
		version := strings.TrimSpace(releaseVersion)
		if o.mode == cli.JSON {
			return json.NewEncoder(out).Encode(map[string]string{"version": version})
		}
		_, err := fmt.Fprintln(out, "planfi", version)
		return err
	case "review":
		return invest.ReviewWithHooks(ctx, rest, out, strings.TrimSpace(releaseVersion), invest.ReviewHooks{
			Brief:      renderReviewOpportunityBrief,
			RenderHTML: renderReviewHTML,
			ForceJSON:  o.mode == cli.JSON,
		})
	case "packet":
		return runPacket(ctx, o, rest, in, out)
	case "data":
		return invest.DataWithExchangeRates(ctx, rest, in, out, o.config.resolveQuotes, o.mode, exchangeRates)
	case "invest":
		return invest.RunWithAccountInventory(ctx, rest, in, out, o.mode, investmentAccounts)
	case "budget":
		return budget.RunMode(ctx, rest, in, out, o.mode)
	case "mcp":
		return runMCP(ctx, o, rest, in, out)
	case "--help", "-h", "help":
		if len(rest) > 0 {
			return helpTopic(ctx, o, rest, in, out)
		}
		_, err := io.WriteString(out, usage)
		return err
	default:
		return cli.UnknownName("command", cmd, "planfi", commandNames, "planfi help")
	}
}

// helpTopic routes only to known help handlers. It never dispatches a user-supplied action.
func helpTopic(ctx context.Context, o options, args []string, in io.Reader, out io.Writer) error {
	group := args[0]
	switch group {
	case "invest", "budget", "ops":
		return dispatch(ctx, o, append([]string{group, "help"}, args[1:]...), in, out)
	case "guide":
		return runGuide(o.mode == cli.JSON, args[1:], out)
	case "data":
		if len(args) == 2 && args[1] == "exchange-rates" {
			_, err := io.WriteString(out, exchangeRateHelp)
			return err
		}
		if len(args) == 1 {
			return dispatch(ctx, o, []string{"data", "help"}, in, out)
		}
	case "review", "demo":
		if len(args) == 1 || (group == "demo" && len(args) == 2 && args[1] == "budget") {
			err := dispatch(ctx, o, append(append([]string{}, args...), "--help"), in, out)
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
	case "mcp":
		if len(args) == 1 {
			_, err := io.WriteString(out, mcpUsage)
			return err
		}
	case "packet":
		if len(args) == 1 {
			_, err := io.WriteString(out, packetUsage)
			return err
		}
		if len(args) == 2 && args[1] == "verify-bundle" {
			_, err := io.WriteString(out, packetVerifyBundleUsage)
			return err
		}
	case "welcome", "version":
		if len(args) == 1 {
			_, err := fmt.Fprintf(out, "Usage: planfi %s\n", group)
			return err
		}
	default:
		return cli.UnknownName("help topic", group, "planfi help", commandNames, "planfi help")
	}
	return fmt.Errorf("run planfi help %s for this command's options", group)
}

// Main runs the command with process streams and returns its exit code.
func Main() int {
	return (Config{}).Main()
}

// Main runs the configured command with the process arguments and streams.
func (c Config) Main() int {
	err := c.Run(context.Background(), os.Args[1:], os.Stdin, os.Stdout)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return 0
	}
	var reported *reportedError
	if !errors.As(err, &reported) {
		fmt.Fprintln(os.Stderr, "planfi:", err)
	}
	return 1
}
