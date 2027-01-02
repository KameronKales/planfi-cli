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
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/docs"
	inputcli "github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/mcp"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/internal/validation"
	"github.com/KameronKales/planfi-cli/planning"
)

const mcpUsage = `Usage: planfi [--db TARGET] mcp [--db TARGET] [--allow-writes | --standing-auth --actor ID [--standing-auth-as-of YYYY-MM-DD|RFC3339]] [--visibility-policy FILE | --max-view-scope SCOPE]

Run an offline stdio Model Context Protocol (MCP) JSON-RPC 2.0 server.
Reads newline-delimited JSON-RPC 2.0 frames from stdin and writes JSON-RPC
responses to stdout. No non-JSON-RPC output is written to stdout.

Options:
  --db TARGET                     Household SQLite file or store URL (defaults to PLANFI_DB).
  --allow-writes                  Permit canonical write operations and mutating action-dependent calls
                                  (non-status use-budget-cash, non-dryRun ingest-normalized-batch).
                                  Mutually exclusive with --standing-auth and non-full visibility ceilings.
                                  Default is read-only: canonical write operations are rejected,
                                  read-only action-dependent calls (use-budget-cash status,
                                  ingest-normalized-batch dryRun: true) run read-only (mode=ro),
                                  stage-change-proposal is permitted strictly through the proposal-staging
                                  fence (zero canonical table mutations), and all other existing SQLite
                                  reads are opened read-only (mode=ro).
  --standing-auth                 Enable the irreversible standing-authorization cooperative write fence
                                  (requires --actor; mutually exclusive with --allow-writes and non-full
                                  visibility ceilings). Permits only allowlisted routine-maintenance writes
                                  classified in planning's single standing-auth registry backed by Layer 2
                                  WithStandingAuthorizationScope, stage-change-proposal via the proposal-
                                  staging fence, and read-only calls via mode=ro; denies record-sync-coverage
                                  and all non-allowlisted write operations before opening the DB for writes.
  --actor ID                      Host-bound actor identifier required with --standing-auth (cannot be
                                  overridden by tool requests; self-attested unless authenticated by host).
  --standing-auth-as-of TIMESTAMP Optional pinned evaluation date/timestamp (YYYY-MM-DD or RFC 3339) for
                                  --standing-auth. When omitted, the MCP host injects time.Now().UTC().
  --visibility-policy FILE        Pin a host-enforced VisibilityPolicy/v1 JSON ceiling file (max 64 KiB;
                                  mutually exclusive with --max-view-scope). Non-full ceilings permit only
                                  policy-enforced read ops (household-graph, audit-log, export-packet) and
                                  stateless calculations, block unscoped household reads and all writes
                                  (including stage-change-proposal), and reject caller scope widening
                                  before opening the household database.
  --max-view-scope SCOPE          Pin a host-enforced ViewScope ceiling (full, spouse, cpa, estate_attorney,
                                  insurance_broker, executor; mutually exclusive with --visibility-policy).
`

const (
	mcpWriteBlockedMessage             = "Write operations require starting planfi mcp with --allow-writes."
	mcpPolicyEnforcedOpRequiredMessage = "Operation requires full visibility; active MCP visibility ceiling permits only policy-enforced read operations (household-graph, audit-log, export-packet) and stateless calculations."
	mcpStageProposalOperation          = "stage-change-proposal"
)

// mcpAccessMode classifies how an MCP tool call is permitted to access the
// household store across Layer 1 (policy check before opening any store) and
// Layer 2 (storage enforcement wrapper). Its zero value fails closed.
type mcpAccessMode uint8

const (
	mcpAccessDenyWrite mcpAccessMode = iota
	mcpAccessDenyUnscopedRead
	mcpAccessAllowReadOnly
	mcpAccessAllowProposalStaging
	mcpAccessAllowStandingAuth
	mcpAccessAllowWrite
)

// mcpPolicyEnforcedReadOps lists the read-only operations that enforce
// ViewScope / VisibilityPolicy/v1 projections under a host-pinned MCP ceiling.
var mcpPolicyEnforcedReadOps = map[string]struct{}{
	"household-graph": {},
	"audit-log":       {},
	"export-packet":   {},
}

func isMCPPolicyEnforcedReadOp(opName string) bool {
	_, ok := mcpPolicyEnforcedReadOps[opName]
	return ok
}

// mcpActionDependentReadOnlyPredicates maps each action-dependent operation
// name to a strict predicate deciding whether the raw request JSON object is
// strictly read-only. Unregistered action-dependent operations fail closed.
var mcpActionDependentReadOnlyPredicates = map[string]func([]byte) bool{
	"use-budget-cash":         mcpUseBudgetCashReadOnly,
	"ingest-normalized-batch": mcpIngestNormalizedBatchReadOnly,
	"run-autonomous-cycle":    mcpRunAutonomousCycleReadOnly,
}

type mcpOptions struct {
	dbPath               string
	allowWrites          bool
	standingAuthScope    *planning.StandingAuthorizationScope
	version              string
	visibilityCeiling    *planning.CompiledVisibilityPolicy
	visibilityCeilingRaw *planning.VisibilityPolicy
}

func (o mcpOptions) visibilityCeilingActive() bool {
	return o.visibilityCeiling != nil && o.visibilityCeiling.IsRestricted()
}

func (o mcpOptions) standingAuthActive() bool {
	return o.standingAuthScope != nil
}

func runMCP(ctx context.Context, o options, args []string, in io.Reader, out io.Writer) error {
	if o.mode == inputcli.JSON {
		return contractjson.Invalid(errors.New("mcp does not accept --json; stdio is reserved for MCP JSON-RPC 2.0"))
	}
	if o.mode == inputcli.Interactive {
		return contractjson.Invalid(errors.New("mcp does not accept --interactive; stdio is reserved for MCP JSON-RPC 2.0"))
	}

	flags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	subDB := flags.String("db", "", "household SQLite file or store URL")
	allowWrites := flags.Bool("allow-writes", false, "permit write operations")
	standingAuth := flags.Bool("standing-auth", false, "enable standing-authorization cooperative write fence")
	actor := flags.String("actor", "", "host-bound actor ID for --standing-auth")
	standingAuthAsOf := flags.String("standing-auth-as-of", "", "optional pinned YYYY-MM-DD or RFC 3339 timestamp for --standing-auth")
	visibilityPolicyPath := flags.String("visibility-policy", "", "host-pinned VisibilityPolicy/v1 JSON ceiling file")
	maxViewScope := flags.String("max-view-scope", "", "host-pinned ViewScope ceiling")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			if _, werr := io.WriteString(out, mcpUsage); werr != nil {
				return werr
			}
			return flag.ErrHelp
		}
		return contractjson.Invalid(err)
	}
	if flags.NArg() != 0 {
		return contractjson.Invalid(errors.New("usage: planfi [--db TARGET] mcp [--db TARGET] [--allow-writes | --standing-auth --actor ID [--standing-auth-as-of YYYY-MM-DD|RFC3339]] [--visibility-policy FILE | --max-view-scope SCOPE]"))
	}

	seen := map[string]bool{}
	flags.Visit(func(f *flag.Flag) {
		seen[f.Name] = true
	})

	if seen["visibility-policy"] && seen["max-view-scope"] {
		return contractjson.At("visibilityPolicy", errors.New("--visibility-policy cannot be specified together with --max-view-scope"))
	}

	var visibilityCeiling *planning.CompiledVisibilityPolicy
	var visibilityCeilingRaw *planning.VisibilityPolicy
	if seen["visibility-policy"] {
		rawPolicy, err := planning.ParseVisibilityPolicyFile(*visibilityPolicyPath)
		if err != nil {
			return contractjson.At("visibilityPolicy", err)
		}
		compiled, err := planning.CompileVisibilityPolicy(rawPolicy)
		if err != nil {
			return contractjson.At("visibilityPolicy", err)
		}
		visibilityCeiling = compiled
		visibilityCeilingRaw = &rawPolicy
	}
	if seen["max-view-scope"] {
		scope, err := planning.ParseViewScope(*maxViewScope)
		if err != nil {
			return err
		}
		compiled, err := planning.CompileViewScope(scope)
		if err != nil {
			return err
		}
		visibilityCeiling = compiled
	}
	if visibilityCeiling != nil && visibilityCeiling.IsRestricted() && *allowWrites {
		return contractjson.Invalid(errors.New("--allow-writes cannot be combined with a non-full MCP visibility ceiling"))
	}
	if visibilityCeiling != nil && visibilityCeiling.IsRestricted() && *standingAuth {
		return contractjson.Invalid(errors.New("--standing-auth cannot be combined with a non-full MCP visibility ceiling"))
	}
	if *standingAuth && *allowWrites {
		return contractjson.Invalid(errors.New("--standing-auth cannot be combined with --allow-writes"))
	}

	var standingAuthScope *planning.StandingAuthorizationScope
	if *standingAuth {
		if !seen["actor"] || *actor == "" {
			return contractjson.Invalid(errors.New("--standing-auth requires --actor <ACTOR_ID>"))
		}
		if err := planning.ValidateStandingAuthActorID(*actor); err != nil {
			return fmt.Errorf("--actor: %w", err)
		}
		var evalClock func() time.Time
		if seen["standing-auth-as-of"] {
			evalInstant, err := planning.ParseStandingAuthAsOf(*standingAuthAsOf)
			if err != nil {
				return fmt.Errorf("--standing-auth-as-of: %w", err)
			}
			pinned := evalInstant
			evalClock = func() time.Time { return pinned }
		} else {
			evalClock = func() time.Time { return time.Now().UTC() }
		}
		scope := planning.StandingAuthorizationScope{
			ActorID:     *actor,
			EvalInstant: evalClock,
		}
		if err := scope.Validate(); err != nil {
			return err
		}
		standingAuthScope = &scope
	} else {
		if seen["actor"] {
			return contractjson.Invalid(errors.New("--actor requires --standing-auth"))
		}
		if seen["standing-auth-as-of"] {
			return contractjson.Invalid(errors.New("--standing-auth-as-of requires --standing-auth"))
		}
	}

	dbPath := *subDB
	if o.path != "" && dbPath != "" && o.path != dbPath {
		return contractjson.Invalid(errors.New("conflicting --db values provided before and after mcp"))
	}
	if dbPath == "" {
		dbPath = o.path
	}
	if dbPath == "" {
		dbPath = os.Getenv("PLANFI_DB")
	}

	server := newMCPServer(mcpOptions{
		dbPath:               dbPath,
		allowWrites:          *allowWrites,
		standingAuthScope:    standingAuthScope,
		version:              strings.TrimSpace(releaseVersion),
		visibilityCeiling:    visibilityCeiling,
		visibilityCeilingRaw: visibilityCeilingRaw,
	})
	return server.Serve(ctx, in, out)
}

func newMCPServer(opts mcpOptions) *mcp.Server {
	modeNote := "Server is running in read-only mode (default): canonical write operations and mutating action-dependent calls (non-status use-budget-cash, non-dryRun ingest-normalized-batch) are blocked, while read-only action-dependent calls (use-budget-cash status, ingest-normalized-batch dryRun: true) run read-only (mode=ro) and stage-change-proposal is permitted through the proposal-staging fence (mutating only ChangeProposal staging collections with zero canonical table writes). Start with --allow-writes to permit canonical household mutations."
	if opts.visibilityCeilingActive() {
		modeNote = "Server is running under a host-pinned read-only visibility ceiling: only policy-enforced read operations (household-graph, audit-log, export-packet) and stateless calculations (householdAccess: none) are permitted. Omitted scopes inherit the host ceiling (never full), caller widening attempts fail before opening the household database (scope_widening_denied), unscoped household reads (planfi_household_review, planfi_opportunity_brief, raw list-/get- ops, and read-only action-dependent calls) are blocked (policy_enforced_op_required), and all write operations (including stage-change-proposal) are blocked (write_not_permitted)."
	} else if opts.standingAuthActive() {
		modeNote = fmt.Sprintf("Server is running under --standing-auth bound to actor %q: Layer 1 derives write eligibility solely from planning's canonical standing-auth registry (allowing read-only ops and RO action-dependent calls via mode=ro, stage-change-proposal via ProposalStagingStore, and allowlisted routine-maintenance writes via Layer 2 WithStandingAuthorizationScope; denying record-sync-coverage and all non-allowlisted writes with write_not_permitted before DB write open). %s", opts.standingAuthScope.ActorID, planning.StandingAuthorizationTrustBoundaryNotice)
	} else if opts.allowWrites {
		modeNote = "Server is running with --allow-writes enabled: write operations are permitted against the configured household store."
	}
	viewScopeNote := "Read-only operations that accept viewScope or visibilityPolicy (household-graph, export-packet, and audit-log) apply deterministic fail-closed output redaction only; ViewScope and VisibilityPolicy are never caller authentication, household isolation, or write authorization and never weaken read-only defaults or --allow-writes enforcement."
	server := mcp.NewServer(mcp.ServerConfig{
		Name:         "planfi",
		Version:      opts.version,
		Instructions: "Offline local-first PlanFi financial planning engine over stdio MCP JSON-RPC 2.0. Use curated read-only family-advisor tools planfi_household_review and planfi_opportunity_brief, discover operations with planfi_ops_catalog, inspect Draft 2020-12 request/result schemas with planfi_ops_schema, fetch canonical synthetic request JSON with planfi_ops_sample, run typed operations with planfi_run_op, and list or read embedded offline Markdown guides and walkthroughs with planfi_guide. " + viewScopeNote + " " + modeNote,
	})
	registerMCPAdvisorTools(server, opts)
	registerMCPOpsTools(server, opts)
	return server
}

func registerMCPAdvisorTools(server *mcp.Server, opts mcpOptions) {
	server.RegisterTool(mcp.Tool{
		Name:        "planfi_household_review",
		Description: "Return a single-snapshot read-only household review combining the dated Invest scenario review, current-month BudgetMonth, and 30-day upcoming scheduled bills summary.",
		InputSchema: schema{
			"$schema":              schemaDraft,
			"type":                 "object",
			"additionalProperties": false,
			"properties": schema{
				"asOf": schema{
					"type":        "string",
					"format":      "date",
					"description": "Optional review date (YYYY-MM-DD, through today). Defaults to today.",
				},
				"scenario": schema{
					"type":        "string",
					"minLength":   1,
					"pattern":     `\S`,
					"description": "Optional active scenario ID. Resolves active 'default' or sole active scenario when omitted.",
				},
			},
		},
		Annotations: &mcp.ToolAnnotations{
			Title:           "PlanFi Household Review",
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
	}, func(ctx context.Context, raw json.RawMessage) (mcp.CallToolResult, error) {
		if opts.visibilityCeilingActive() {
			return mcp.JSONToolResult(mcpPolicyEnforcedOpRequiredDetail("planfi_household_review"), true)
		}
		reqBytes := bytes.TrimSpace(raw)
		if len(reqBytes) == 0 {
			reqBytes = []byte("{}")
		}
		var req planning.HouseholdReviewRequest
		if err := json.Unmarshal(reqBytes, &req); err != nil {
			return mcpErrorFromGo("planfi_household_review", contractjson.Invalid(err))
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), opts.dbPath, func(h *planning.Household) (any, error) {
			return h.HouseholdReview(ctx, req)
		})
		if err != nil {
			return mcpErrorFromGo("planfi_household_review", err)
		}
		return mcp.JSONToolResult(res, false)
	})

	briefContract, err := describeOperation("household-opportunity-brief", false)
	if err != nil {
		panic(fmt.Sprintf("mcp: describe household-opportunity-brief schema: %v", err))
	}

	server.RegisterTool(mcp.Tool{
		Name:        "planfi_opportunity_brief",
		Description: "Run the read-only, single-snapshot, DB-native 14-domain household opportunity brief with optional scenario selection and per-domain overrides.",
		InputSchema: briefContract.Request,
		Annotations: &mcp.ToolAnnotations{
			Title:           "PlanFi Opportunity Brief",
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
	}, func(ctx context.Context, raw json.RawMessage) (mcp.CallToolResult, error) {
		if opts.visibilityCeilingActive() {
			return mcp.JSONToolResult(mcpPolicyEnforcedOpRequiredDetail("planfi_opportunity_brief"), true)
		}
		reqBytes := bytes.TrimSpace(raw)
		if len(reqBytes) == 0 {
			reqBytes = []byte("{}")
		}
		var req planning.OpportunityBriefRequest
		if err := json.Unmarshal(reqBytes, &req); err != nil {
			return mcpErrorFromGo("planfi_opportunity_brief", contractjson.Invalid(err))
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), opts.dbPath, func(h *planning.Household) (any, error) {
			return h.OpportunityBrief(ctx, req)
		})
		if err != nil {
			return mcpErrorFromGo("planfi_opportunity_brief", err)
		}
		return mcp.JSONToolResult(res, false)
	})
}

type mcpCatalogArgs struct {
	Domain            string `json:"domain,omitempty"`
	Access            string `json:"access,omitempty"`
	Search            string `json:"search,omitempty"`
	IncludeWriteOps   *bool  `json:"includeWriteOps,omitempty"`
	ExcludeDeprecated bool   `json:"excludeDeprecated,omitempty"`
}

type mcpCatalogOperation struct {
	operationInfo
	Permitted bool `json:"permitted"`
}

type mcpSchemaArgs struct {
	Operation      string `json:"operation"`
	Compact        bool   `json:"compact,omitempty"`
	IncludeExample bool   `json:"includeExample,omitempty"`
}

type mcpSchemaResult struct {
	operationContract
	Permitted bool `json:"permitted"`
}

type mcpSampleArgs struct {
	Name string `json:"name"`
}

type mcpSampleResult struct {
	Name            string          `json:"name"`
	Domain          string          `json:"domain"`
	HouseholdAccess string          `json:"householdAccess"`
	DeprecatedFor   string          `json:"deprecatedFor,omitempty"`
	Permitted       bool            `json:"permitted"`
	Sample          json.RawMessage `json:"sample"`
}

type mcpRunOpArgs struct {
	Operation string          `json:"operation"`
	Request   json.RawMessage `json:"request,omitempty"`
}

type mcpGuideArgs struct {
	Topic   string `json:"topic,omitempty"`
	Example bool   `json:"example,omitempty"`
}

type mcpGuideListResult struct {
	Kind   string           `json:"kind"`
	Count  int              `json:"count"`
	Guides []docs.GuideInfo `json:"guides"`
}

func registerMCPOpsTools(server *mcp.Server, opts mcpOptions) {
	domains := make([]any, len(operationDomains))
	for i, d := range operationDomains {
		domains[i] = d
	}
	accessModes := make([]any, len(operationAccessModes))
	for i, a := range operationAccessModes {
		accessModes[i] = a
	}

	server.RegisterTool(mcp.Tool{
		Name:        "planfi_ops_catalog",
		Description: "List registered PlanFi typed operations filtered by optional domain, household access mode, search keyword, deprecation status, and write-operation inclusion, annotating each operation with whether it is permitted in the current server mode.",
		InputSchema: schema{
			"$schema":              schemaDraft,
			"type":                 "object",
			"additionalProperties": false,
			"properties": schema{
				"domain": schema{
					"type":        "string",
					"enum":        domains,
					"description": "Optional operation domain filter.",
				},
				"access": schema{
					"type":        "string",
					"enum":        accessModes,
					"description": "Optional household access mode filter. Note: write operations still require includeWriteOps: true or starting the server with --allow-writes.",
				},
				"search": schema{
					"type":        "string",
					"description": "Optional case-insensitive substring filter over operation name, domain, and description.",
				},
				"includeWriteOps": schema{
					"type":        "boolean",
					"description": "Include write operations in the returned catalog. Defaults to false in read-only mode and true when --allow-writes or --standing-auth is enabled.",
				},
				"excludeDeprecated": schema{
					"type":        "boolean",
					"description": "Omit legacy operation aliases whose deprecatedFor field is set.",
				},
			},
		},
		Annotations: &mcp.ToolAnnotations{
			Title:           "PlanFi Operations Catalog",
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
	}, func(_ context.Context, raw json.RawMessage) (mcp.CallToolResult, error) {
		var args mcpCatalogArgs
		if err := contractjson.Object(raw, &args); err != nil {
			return mcpErrorFromGo("", err)
		}
		if args.Domain != "" && !slices.Contains(operationDomains, args.Domain) {
			return mcpToolError("invalid_input", "", fmt.Sprintf("unknown domain %q; choose from %s", args.Domain, strings.Join(operationDomains, ", ")))
		}
		if args.Access != "" && !slices.Contains(operationAccessModes, args.Access) {
			return mcpToolError("invalid_input", "", fmt.Sprintf("unknown access %q; choose from %s", args.Access, strings.Join(operationAccessModes, ", ")))
		}
		standingAuthActive := opts.standingAuthActive()
		includeWrites := opts.allowWrites || standingAuthActive
		if args.IncludeWriteOps != nil {
			includeWrites = *args.IncludeWriteOps
		}
		matched := listOperations(catalogFilter{
			Domain:            args.Domain,
			Access:            args.Access,
			Search:            args.Search,
			ExcludeDeprecated: args.ExcludeDeprecated,
		})
		ceilingActive := opts.visibilityCeilingActive()
		items := make([]mcpCatalogOperation, 0, len(matched))
		for _, op := range matched {
			if !includeWrites && op.HouseholdAccess == "write" {
				continue
			}
			items = append(items, mcpCatalogOperation{
				operationInfo: op,
				Permitted:     mcpOperationPermittedInCatalog(op.Name, op.HouseholdAccess, opts.allowWrites, standingAuthActive, ceilingActive),
			})
		}
		res := map[string]any{
			"allowWrites":             opts.allowWrites,
			"standingAuthActive":      standingAuthActive,
			"visibilityCeilingActive": ceilingActive,
			"count":                   len(items),
			"operations":              items,
		}
		if standingAuthActive {
			res["standingAuthActor"] = opts.standingAuthScope.ActorID
		}
		return mcp.JSONToolResult(res, false)
	})

	server.RegisterTool(mcp.Tool{
		Name:        "planfi_ops_schema",
		Description: "Return Draft 2020-12 request and result JSON Schemas (and an optional synthetic example request) for one named PlanFi operation.",
		InputSchema: schema{
			"$schema":              schemaDraft,
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"operation"},
			"properties": schema{
				"operation": schema{
					"type":        "string",
					"minLength":   1,
					"description": "Registered PlanFi operation name (from planfi_ops_catalog).",
				},
				"compact": schema{
					"type":        "boolean",
					"description": "Use compact schema references for shared Plan definitions.",
				},
				"includeExample": schema{
					"type":        "boolean",
					"description": "Include a synthetic example request document.",
				},
			},
		},
		Annotations: &mcp.ToolAnnotations{
			Title:           "PlanFi Operation Schema",
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
	}, func(_ context.Context, raw json.RawMessage) (mcp.CallToolResult, error) {
		var args mcpSchemaArgs
		if err := contractjson.Object(raw, &args); err != nil {
			return mcpErrorFromGo("", err)
		}
		if strings.TrimSpace(args.Operation) == "" {
			return mcpToolError("invalid_input", "", "operation is required")
		}
		contract, err := describeOperation(args.Operation, args.Compact)
		if err != nil {
			return mcpErrorFromGo(args.Operation, err)
		}
		if args.IncludeExample {
			contract.ExampleRequest, err = exampleRequest(args.Operation)
			if err != nil {
				return mcpErrorFromGo(args.Operation, err)
			}
		}
		return mcp.JSONToolResult(mcpSchemaResult{
			operationContract: contract,
			Permitted:         mcpOperationPermittedInCatalog(contract.Name, contract.HouseholdAccess, opts.allowWrites, opts.standingAuthActive(), opts.visibilityCeilingActive()),
		}, false)
	})

	server.RegisterTool(mcp.Tool{
		Name:        "planfi_ops_sample",
		Description: "Return the canonical synthetic request JSON sample for one named PlanFi operation (same source as planfi ops sample), annotated with whether the operation is permitted in the current server mode.",
		InputSchema: schema{
			"$schema":              schemaDraft,
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"name"},
			"properties": schema{
				"name": schema{
					"type":        "string",
					"minLength":   1,
					"description": "Registered PlanFi operation name (from planfi_ops_catalog, matching planfi ops sample NAME).",
				},
			},
		},
		Annotations: &mcp.ToolAnnotations{
			Title:           "PlanFi Operation Sample",
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
	}, func(_ context.Context, raw json.RawMessage) (mcp.CallToolResult, error) {
		var args mcpSampleArgs
		if err := contractjson.Object(raw, &args); err != nil {
			return mcpErrorFromGo("", err)
		}
		if strings.TrimSpace(args.Name) == "" {
			return mcpToolError("invalid_input", "", "name is required")
		}
		op, ok := findOperation(args.Name)
		if !ok {
			return mcpErrorFromGo(args.Name, unknownOperation(args.Name, "planfi ops sample"))
		}
		sample, err := exampleRequest(op.Name)
		if err != nil {
			return mcpErrorFromGo(op.Name, err)
		}
		return mcp.JSONToolResult(mcpSampleResult{
			Name:            op.Name,
			Domain:          op.Domain,
			HouseholdAccess: op.HouseholdAccess,
			DeprecatedFor:   op.DeprecatedFor,
			Permitted:       mcpOperationPermittedInCatalog(op.Name, op.HouseholdAccess, opts.allowWrites, opts.standingAuthActive(), opts.visibilityCeilingActive()),
			Sample:          sample,
		}, false)
	})

	server.RegisterTool(mcp.Tool{
		Name:        "planfi_run_op",
		Description: "Execute a registered typed PlanFi operation subject to the server's read-only gate (permitting stage-change-proposal through the proposal-staging fence; canonical writes require --allow-writes) and configured household database.",
		InputSchema: schema{
			"$schema":              schemaDraft,
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"operation"},
			"properties": schema{
				"operation": schema{
					"type":        "string",
					"minLength":   1,
					"description": "Registered PlanFi operation name to execute.",
				},
				"request": schema{
					"type":        "object",
					"description": "Typed operation request JSON object matching planfi_ops_schema. Omit for operations that take an empty object.",
				},
			},
		},
		Annotations: &mcp.ToolAnnotations{
			Title:           "Run PlanFi Operation",
			ReadOnlyHint:    !opts.allowWrites && !opts.standingAuthActive(),
			DestructiveHint: opts.allowWrites,
			IdempotentHint:  false,
			OpenWorldHint:   false,
		},
	}, func(ctx context.Context, raw json.RawMessage) (mcp.CallToolResult, error) {
		var args mcpRunOpArgs
		if err := contractjson.Object(raw, &args); err != nil {
			return mcpErrorFromGo("", err)
		}
		if strings.TrimSpace(args.Operation) == "" {
			return mcpToolError("invalid_input", "", "operation is required")
		}
		op, ok := findOperation(args.Operation)
		if !ok {
			return mcpErrorFromGo(args.Operation, unknownOperation(args.Operation, "planfi ops"))
		}

		reqBytes := bytes.TrimSpace(args.Request)
		if len(reqBytes) == 0 {
			reqBytes = []byte("{}")
		}

		// Layer 1: Operation access policy gate (runs before any household store open).
		ceilingActive := opts.visibilityCeilingActive()
		standingAuthActive := opts.standingAuthActive()
		accessMode := evaluateMCPAccessPolicy(op, reqBytes, opts.allowWrites, standingAuthActive, ceilingActive)
		switch accessMode {
		case mcpAccessDenyWrite:
			if standingAuthActive && !ceilingActive {
				return mcp.JSONToolResult(mcpStandingAuthBlockedDetail(op.Name), true)
			}
			return mcp.JSONToolResult(mcpWriteBlockedDetail(op.Name), true)
		case mcpAccessDenyUnscopedRead:
			return mcp.JSONToolResult(mcpPolicyEnforcedOpRequiredDetail(op.Name), true)
		}

		if reqBytes[0] != '{' {
			return mcpToolError("invalid_input", op.Name, "request must be a JSON object")
		}

		// Layer 1b: Pre-DB visibility ceiling validation and scope injection for
		// policy-enforced read operations under a non-full host ceiling.
		if ceilingActive && isMCPPolicyEnforcedReadOp(op.Name) {
			var err error
			reqBytes, err = enforceMCPVisibilityCeiling(op.Name, reqBytes, opts)
			if err != nil {
				return mcpErrorFromGo(op.Name, err)
			}
		}

		// Layer 2: Storage layer enforcement gate driven directly by accessMode.
		var execCtx context.Context
		switch accessMode {
		case mcpAccessAllowReadOnly:
			execCtx = withReadOnlyHousehold(ctx)
			if standingAuthActive && (op.HouseholdAccess == "read" || op.HouseholdAccess == "action-dependent") {
				execCtx = withStandingAuthScope(execCtx, *opts.standingAuthScope)
			}
		case mcpAccessAllowProposalStaging:
			execCtx = withProposalStagingHousehold(ctx)
		case mcpAccessAllowStandingAuth:
			if !standingAuthActive {
				return mcp.JSONToolResult(mcpWriteBlockedDetail(op.Name), true)
			}
			execCtx = withStandingAuthScope(ctx, *opts.standingAuthScope)
		case mcpAccessAllowWrite:
			if standingAuthActive {
				return mcp.JSONToolResult(mcpStandingAuthBlockedDetail(op.Name), true)
			}
			execCtx = ctx
		default:
			if standingAuthActive {
				return mcp.JSONToolResult(mcpStandingAuthBlockedDetail(op.Name), true)
			}
			return mcp.JSONToolResult(mcpWriteBlockedDetail(op.Name), true)
		}

		res, err := typedOperation(execCtx, opts.dbPath, op.Name, "mcp", reqBytes)
		if err != nil {
			return mcpErrorFromGo(op.Name, err)
		}
		return mcp.JSONToolResult(map[string]any{
			"operation": op.Name,
			"result":    res,
		}, false)
	})

	server.RegisterTool(mcp.Tool{
		Name:        "planfi_guide",
		Description: "List or read PlanFi's embedded offline Markdown guides and worked CLI walkthrough examples (same source as planfi guide). Omit topic to list available topics and titles; supply topic to return the full Markdown document.",
		InputSchema: schema{
			"$schema":              schemaDraft,
			"type":                 "object",
			"additionalProperties": false,
			"properties": schema{
				"topic": schema{
					"type":        "string",
					"description": "Optional guide or walkthrough topic name (for example 'start', 'operations', 'integration', or 'dated-household' with example=true). Omit to list available topics.",
				},
				"example": schema{
					"type":        "boolean",
					"description": "Read or list worked CLI walkthrough examples instead of reference guides. Defaults to false.",
				},
			},
		},
		Annotations: &mcp.ToolAnnotations{
			Title:           "PlanFi Offline Guides",
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
	}, func(_ context.Context, raw json.RawMessage) (mcp.CallToolResult, error) {
		var args mcpGuideArgs
		if err := contractjson.Object(raw, &args); err != nil {
			return mcpErrorFromGo("", err)
		}
		if args.Topic == "" {
			items, err := docs.List(args.Example)
			if err != nil {
				return mcpErrorFromGo("", err)
			}
			kind := "guide"
			if args.Example {
				kind = "example"
			}
			if items == nil {
				items = []docs.GuideInfo{}
			}
			return mcp.JSONToolResult(mcpGuideListResult{
				Kind:   kind,
				Count:  len(items),
				Guides: items,
			}, false)
		}
		doc, err := docs.Read(args.Topic, args.Example)
		if err != nil {
			if errors.Is(err, docs.ErrInvalidTopic) || errors.Is(err, docs.ErrGuideNotFound) {
				return mcpToolError("invalid_input", "", err.Error())
			}
			return mcpErrorFromGo("", err)
		}
		return mcp.JSONToolResult(doc, false)
	})
}

// evaluateMCPStandingAuthRegistryPolicy derives Layer 1 standing-authorization
// eligibility strictly from planning's single canonical default-deny registry
// (planning/standing_auth_registry.go) with zero duplicated operation lists.
func evaluateMCPStandingAuthRegistryPolicy(opName string) mcpAccessMode {
	entry, ok := planning.StandingAuthOpRegistryEntry(opName)
	if !ok {
		return mcpAccessDenyWrite
	}
	switch entry.Disposition {
	case planning.StandingAuthDispositionStagingOnly:
		return mcpAccessAllowProposalStaging
	case planning.StandingAuthDispositionAllowClass:
		return mcpAccessAllowStandingAuth
	default:
		return mcpAccessDenyWrite
	}
}

func mcpOperationPermittedInCatalog(opName, access string, allowWrites, standingAuth, ceilingActive bool) bool {
	if ceilingActive {
		switch access {
		case "none":
			return true
		case "read":
			return isMCPPolicyEnforcedReadOp(opName)
		case "write", "action-dependent":
			return false
		default:
			// Fail closed for any unrecognized household access mode.
			return false
		}
	}
	if standingAuth {
		switch access {
		case "none", "read":
			return true
		case "write":
			mode := evaluateMCPStandingAuthRegistryPolicy(opName)
			return mode == mcpAccessAllowProposalStaging || mode == mcpAccessAllowStandingAuth
		case "action-dependent":
			if _, hasReadOnly := mcpActionDependentReadOnlyPredicates[opName]; hasReadOnly {
				return true
			}
			mode := evaluateMCPStandingAuthRegistryPolicy(opName)
			return mode == mcpAccessAllowProposalStaging || mode == mcpAccessAllowStandingAuth
		default:
			// Fail closed for any unrecognized household access mode.
			return false
		}
	}
	switch access {
	case "none", "read":
		return true
	case "write":
		return allowWrites || opName == mcpStageProposalOperation
	case "action-dependent":
		if allowWrites {
			return true
		}
		_, hasReadOnly := mcpActionDependentReadOnlyPredicates[opName]
		return hasReadOnly
	default:
		// Fail closed for any unrecognized household access mode.
		return false
	}
}

func evaluateMCPAccessPolicy(op operationDefinition, reqBytes []byte, allowWrites, standingAuth, ceilingActive bool) mcpAccessMode {
	if ceilingActive {
		switch op.HouseholdAccess {
		case "none":
			return mcpAccessAllowReadOnly
		case "read":
			if isMCPPolicyEnforcedReadOp(op.Name) {
				return mcpAccessAllowReadOnly
			}
			return mcpAccessDenyUnscopedRead
		case "write":
			return mcpAccessDenyWrite
		case "action-dependent":
			if pred, ok := mcpActionDependentReadOnlyPredicates[op.Name]; ok && pred(reqBytes) {
				return mcpAccessDenyUnscopedRead
			}
			return mcpAccessDenyWrite
		default:
			// Fail closed for any unrecognized household access mode.
			return mcpAccessDenyWrite
		}
	}
	if standingAuth {
		switch op.HouseholdAccess {
		case "none", "read":
			return mcpAccessAllowReadOnly
		case "write":
			return evaluateMCPStandingAuthRegistryPolicy(op.Name)
		case "action-dependent":
			if pred, ok := mcpActionDependentReadOnlyPredicates[op.Name]; ok && pred(reqBytes) {
				return mcpAccessAllowReadOnly
			}
			return evaluateMCPStandingAuthRegistryPolicy(op.Name)
		default:
			// Fail closed for any unrecognized household access mode.
			return mcpAccessDenyWrite
		}
	}
	switch op.HouseholdAccess {
	case "none", "read":
		return mcpAccessAllowReadOnly
	case "write":
		if allowWrites {
			return mcpAccessAllowWrite
		}
		if op.Name == mcpStageProposalOperation {
			return mcpAccessAllowProposalStaging
		}
		return mcpAccessDenyWrite
	case "action-dependent":
		if pred, ok := mcpActionDependentReadOnlyPredicates[op.Name]; ok && pred(reqBytes) {
			return mcpAccessAllowReadOnly
		}
		if allowWrites {
			return mcpAccessAllowWrite
		}
		return mcpAccessDenyWrite
	default:
		// Fail closed for any unrecognized household access mode.
		return mcpAccessDenyWrite
	}
}

var (
	mcpAllGraphNodeKinds = []planning.GraphNodeKind{
		planning.GraphNodeAccount,
		planning.GraphNodeContact,
		planning.GraphNodeDocument,
		planning.GraphNodeEntity,
		planning.GraphNodeEstateInstrument,
		planning.GraphNodeGrant,
		planning.GraphNodeLoan,
		planning.GraphNodeObligation,
		planning.GraphNodeOtherAsset,
		planning.GraphNodePolicy,
		planning.GraphNodeProperty,
	}
	mcpAllGraphEdgeKinds = []planning.GraphEdgeKind{
		planning.GraphEdgeAdvisorLink,
		planning.GraphEdgeBeneficiary,
		planning.GraphEdgeDocumentProvenance,
		planning.GraphEdgeFiduciaryAppointment,
		planning.GraphEdgeInsuredBy,
		planning.GraphEdgeInsuresAsset,
		planning.GraphEdgeOwnership,
		planning.GraphEdgePaymentAutopay,
		planning.GraphEdgeSecuredBy,
		planning.GraphEdgeTrustFunding,
	}
	mcpAllHealthFlagCategories = []planning.GraphHealthFlagCategory{
		planning.GraphFlagCategoryContinuity,
		planning.GraphFlagCategoryCoverage,
		planning.GraphFlagCategoryDocuments,
		planning.GraphFlagCategoryOwnership,
	}
	mcpAllDocumentKinds = []planning.DocumentKind{
		planning.DocumentKind1040,
		planning.DocumentKind1099,
		planning.DocumentKindCapitalImprovement,
		planning.DocumentKindDeed,
		planning.DocumentKindEstimatedTaxReceipt,
		planning.DocumentKindK1,
		planning.DocumentKindPOA,
		planning.DocumentKindPaystub,
		planning.DocumentKindPolicyDec,
		planning.DocumentKindStatement,
		planning.DocumentKindTrust,
		planning.DocumentKindW2,
		planning.DocumentKindWill,
	}
	mcpAllEstateInstrumentKinds = []planning.EstateInstrumentKind{
		planning.EstateInstrumentFinPOA,
		planning.EstateInstrumentIrrevocableTrust,
		planning.EstateInstrumentMedPOA,
		planning.EstateInstrumentRevocableTrust,
		planning.EstateInstrumentWill,
	}
	mcpAllAdvisorRoles = []planning.AdvisorRole{
		planning.AdvisorRoleAdvisor,
		planning.AdvisorRoleCPA,
		planning.AdvisorRoleEstateAttorney,
		planning.AdvisorRoleHR,
		planning.AdvisorRoleInsurance,
	}
	mcpAllDecisionCategories = []planning.DecisionCategory{
		planning.DecisionCategoryBudget,
		planning.DecisionCategoryCashReserve,
		planning.DecisionCategoryDebt,
		planning.DecisionCategoryEducation,
		planning.DecisionCategoryEstate,
		planning.DecisionCategoryHealthcare,
		planning.DecisionCategoryInsurance,
		planning.DecisionCategoryInvesting,
		planning.DecisionCategoryOther,
		planning.DecisionCategoryRealEstate,
		planning.DecisionCategoryRebalancing,
		planning.DecisionCategoryRetirement,
		planning.DecisionCategoryTax,
	}
	mcpAllOtherAssetKinds = []planning.OtherAssetKind{
		planning.OtherAssetBoat,
		planning.OtherAssetCollectible,
		planning.OtherAssetCryptoCustody,
		planning.OtherAssetNote,
		planning.OtherAssetPrivateBusiness,
		planning.OtherAssetVehicle,
	}
)

func cloneMCPVisibilityPolicy(p planning.VisibilityPolicy) planning.VisibilityPolicy {
	out := planning.VisibilityPolicy{
		SchemaVersion:              p.SchemaVersion,
		BaseScope:                  p.BaseScope,
		AllowDomains:               slices.Clone(p.AllowDomains),
		DenyDomains:                slices.Clone(p.DenyDomains),
		AllowFieldGroups:           slices.Clone(p.AllowFieldGroups),
		DenyFieldGroups:            slices.Clone(p.DenyFieldGroups),
		AllowGraphNodeKinds:        slices.Clone(p.AllowGraphNodeKinds),
		DenyGraphNodeKinds:         slices.Clone(p.DenyGraphNodeKinds),
		AllowGraphEdgeKinds:        slices.Clone(p.AllowGraphEdgeKinds),
		DenyGraphEdgeKinds:         slices.Clone(p.DenyGraphEdgeKinds),
		AllowHealthFlagCategories:  slices.Clone(p.AllowHealthFlagCategories),
		DenyHealthFlagCategories:   slices.Clone(p.DenyHealthFlagCategories),
		AllowDocumentKinds:         slices.Clone(p.AllowDocumentKinds),
		DenyDocumentKinds:          slices.Clone(p.DenyDocumentKinds),
		AllowEstateInstrumentKinds: slices.Clone(p.AllowEstateInstrumentKinds),
		DenyEstateInstrumentKinds:  slices.Clone(p.DenyEstateInstrumentKinds),
		AllowAdvisorRoles:          slices.Clone(p.AllowAdvisorRoles),
		DenyAdvisorRoles:           slices.Clone(p.DenyAdvisorRoles),
		AllowDecisionCategories:    slices.Clone(p.AllowDecisionCategories),
		DenyDecisionCategories:     slices.Clone(p.DenyDecisionCategories),
		AllowOtherAssetKinds:       slices.Clone(p.AllowOtherAssetKinds),
		DenyOtherAssetKinds:        slices.Clone(p.DenyOtherAssetKinds),
		AllowAssetRefs:             slices.Clone(p.AllowAssetRefs),
		DenyAssetRefs:              slices.Clone(p.DenyAssetRefs),
		TaxYears:                   slices.Clone(p.TaxYears),
	}
	if p.EffectiveRange != nil {
		rng := *p.EffectiveRange
		out.EffectiveRange = &rng
	}
	return out
}

func materializeMCPVisibilityPolicy(
	effective *planning.CompiledVisibilityPolicy,
	rawCeiling *planning.VisibilityPolicy,
) (planning.VisibilityPolicy, error) {
	if effective == nil {
		return planning.VisibilityPolicy{}, planning.ErrScopeWideningDenied
	}
	if rawCeiling != nil {
		if rawCompiled, err := planning.CompileVisibilityPolicy(*rawCeiling); err == nil && rawCompiled.Digest() == effective.Digest() {
			return cloneMCPVisibilityPolicy(*rawCeiling), nil
		}
	}
	pol := planning.VisibilityPolicy{
		SchemaVersion: planning.VisibilityPolicySchemaVersion,
	}
	for _, d := range planning.AllVisibilityDomains() {
		if effective.AllowsDomain(d) {
			pol.AllowDomains = append(pol.AllowDomains, d)
		}
	}
	for _, fg := range planning.AllVisibilityFieldGroups() {
		if effective.AllowsFieldGroup(fg) {
			pol.AllowFieldGroups = append(pol.AllowFieldGroups, fg)
		}
	}
	for _, nk := range mcpAllGraphNodeKinds {
		if effective.AllowsGraphNodeKind(nk) {
			pol.AllowGraphNodeKinds = append(pol.AllowGraphNodeKinds, nk)
		}
	}
	for _, ek := range mcpAllGraphEdgeKinds {
		if effective.AllowsGraphEdgeKind(ek) {
			pol.AllowGraphEdgeKinds = append(pol.AllowGraphEdgeKinds, ek)
		}
	}
	for _, hc := range mcpAllHealthFlagCategories {
		if effective.AllowsHealthFlagCategory(hc) {
			pol.AllowHealthFlagCategories = append(pol.AllowHealthFlagCategories, hc)
		}
	}
	for _, dk := range mcpAllDocumentKinds {
		if effective.AllowsDocumentKind(dk) {
			pol.AllowDocumentKinds = append(pol.AllowDocumentKinds, dk)
		}
	}
	for _, ik := range mcpAllEstateInstrumentKinds {
		if effective.AllowsEstateInstrument(ik) {
			pol.AllowEstateInstrumentKinds = append(pol.AllowEstateInstrumentKinds, ik)
		}
	}
	for _, ar := range mcpAllAdvisorRoles {
		if effective.AllowsAdvisorContact(ar) {
			pol.AllowAdvisorRoles = append(pol.AllowAdvisorRoles, ar)
		}
	}
	for _, dc := range mcpAllDecisionCategories {
		if effective.AllowsDecisionRecord(dc) {
			pol.AllowDecisionCategories = append(pol.AllowDecisionCategories, dc)
		}
	}
	for _, ok := range mcpAllOtherAssetKinds {
		if effective.AllowsOtherAsset(ok) {
			pol.AllowOtherAssetKinds = append(pol.AllowOtherAssetKinds, ok)
		}
	}
	if rawCeiling != nil {
		pol.AllowAssetRefs = slices.Clone(rawCeiling.AllowAssetRefs)
		pol.DenyAssetRefs = slices.Clone(rawCeiling.DenyAssetRefs)
		pol.TaxYears = slices.Clone(rawCeiling.TaxYears)
		if rawCeiling.EffectiveRange != nil {
			rng := *rawCeiling.EffectiveRange
			pol.EffectiveRange = &rng
		}
	}
	recompiled, err := planning.CompileVisibilityPolicy(pol)
	if err != nil || recompiled.Digest() != effective.Digest() {
		return planning.VisibilityPolicy{}, fmt.Errorf("mcp: materialized visibility policy digest mismatch")
	}
	return pol, nil
}

func applyMCPCeilingToScopeFields(
	effective *planning.CompiledVisibilityPolicy,
	rawCeiling *planning.VisibilityPolicy,
	viewScope *planning.ViewScope,
	visPolicy **planning.VisibilityPolicy,
) error {
	if effective == nil {
		return planning.ErrScopeWideningDenied
	}
	if preset, ok := effective.PresetScope(); ok {
		*viewScope = preset
		*visPolicy = nil
		return nil
	}
	pol, err := materializeMCPVisibilityPolicy(effective, rawCeiling)
	if err != nil {
		return err
	}
	*viewScope = ""
	*visPolicy = &pol
	return nil
}

func mcpShouldUpgradeAsOfWidening(reqBytes []byte, err error, ceiling *planning.CompiledVisibilityPolicy) bool {
	if !ceiling.HasEffectiveRange() {
		return false
	}
	ptr, ok := planning.InputPointer(err)
	if !ok || ptr != "/asOf" {
		return false
	}
	obj, ok := decodeStrictMCPJSONObject(reqBytes)
	if !ok {
		return false
	}
	asOf, ok := obj["asOf"].(string)
	if !ok || storage.ValidateEffectiveAt(asOf) != nil {
		return false
	}
	return !ceiling.AllowsCivilDate(asOf)
}

func mcpShouldUpgradeCPATaxYearWidening(reqBytes []byte, err error, ceiling *planning.CompiledVisibilityPolicy) bool {
	if !ceiling.HasTaxYearFilter() {
		return false
	}
	ptr, ok := planning.InputPointer(err)
	if !ok || ptr != "/taxYear" {
		return false
	}
	obj, ok := decodeStrictMCPJSONObject(reqBytes)
	if !ok {
		return false
	}
	kind, ok := obj["kind"].(string)
	if !ok || kind != string(planning.PacketKindCPA) {
		return false
	}
	asOf, _ := obj["asOf"].(string)
	var taxYear int
	if rawYear, exists := obj["taxYear"]; exists {
		f, ok := rawYear.(float64)
		if !ok || f != float64(int(f)) {
			return false
		}
		taxYear = int(f)
		if taxYear < 1900 || taxYear > 2199 {
			return false
		}
	}
	effectiveTaxYear, yErr := (planning.CPAPacketRequest{AsOf: asOf, TaxYear: taxYear}).EffectiveTaxYear()
	if yErr != nil {
		return false
	}
	return !ceiling.AllowsTaxYear(effectiveTaxYear)
}

func enforceAuditLogWindowCeiling(req planning.AuditLogRequest, ceiling *planning.CompiledVisibilityPolicy) error {
	if !ceiling.HasEffectiveRange() {
		return nil
	}
	cFrom, cHasFrom, cUntilExcl, cHasUntil, cEmpty := ceiling.EffectiveRangeBounds()
	if req.RecordedFrom != "" {
		reqFrom, err := storage.ValidateRecordedAt(req.RecordedFrom)
		if err != nil {
			return contractjson.At("recordedFrom", err)
		}
		if cEmpty || (cHasFrom && reqFrom.Before(cFrom)) || (cHasUntil && !reqFrom.Before(cUntilExcl)) {
			return fmt.Errorf("%w: recordedFrom is outside host-pinned visibility ceiling effectiveRange", planning.ErrScopeWideningDenied)
		}
	}
	if req.RecordedUntil != "" {
		reqUntil, err := storage.ValidateRecordedAt(req.RecordedUntil)
		if err != nil {
			return contractjson.At("recordedUntil", err)
		}
		if cEmpty || (cHasUntil && reqUntil.After(cUntilExcl)) || (cHasFrom && !reqUntil.After(cFrom)) {
			return fmt.Errorf("%w: recordedUntil is outside host-pinned visibility ceiling effectiveRange", planning.ErrScopeWideningDenied)
		}
	}
	return nil
}

func enforceMCPVisibilityCeiling(opName string, reqBytes []byte, opts mcpOptions) ([]byte, error) {
	ceiling := opts.visibilityCeiling
	if ceiling == nil || !ceiling.IsRestricted() {
		return reqBytes, nil
	}

	switch opName {
	case "household-graph":
		var req planning.HouseholdGraphRequest
		if err := decodeContractObjectJSON(reqBytes, &req); err != nil {
			if mcpShouldUpgradeAsOfWidening(reqBytes, err, ceiling) {
				return nil, fmt.Errorf("%w: asOf is outside host-pinned visibility ceiling effectiveRange", planning.ErrScopeWideningDenied)
			}
			return nil, err
		}
		if ceiling.HasEffectiveRange() && !ceiling.AllowsCivilDate(req.AsOf) {
			return nil, fmt.Errorf("%w: asOf is outside host-pinned visibility ceiling effectiveRange", planning.ErrScopeWideningDenied)
		}
		if req.ViewScope == "" && req.VisibilityPolicy == nil {
			if err := applyMCPCeilingToScopeFields(ceiling, opts.visibilityCeilingRaw, &req.ViewScope, &req.VisibilityPolicy); err != nil {
				return nil, err
			}
		} else {
			requested, err := planning.ResolveRequestVisibilityPolicy(req.ViewScope, req.VisibilityPolicy, planning.ViewScopeFull)
			if err != nil {
				return nil, err
			}
			if _, err := planning.EnforceVisibilityCeiling(ceiling, requested); err != nil {
				return nil, fmt.Errorf("%w: requested visibility widens beyond host-pinned MCP ceiling", err)
			}
		}
		return json.Marshal(req)

	case "audit-log":
		var req planning.AuditLogRequest
		if err := contractjson.Object(reqBytes, &req); err != nil {
			return nil, err
		}
		if err := req.Validate(); err != nil {
			return nil, err
		}
		if err := enforceAuditLogWindowCeiling(req, ceiling); err != nil {
			return nil, err
		}
		if req.ViewScope == "" && req.VisibilityPolicy == nil {
			if err := applyMCPCeilingToScopeFields(ceiling, opts.visibilityCeilingRaw, &req.ViewScope, &req.VisibilityPolicy); err != nil {
				return nil, err
			}
		} else {
			requested, err := planning.ResolveRequestVisibilityPolicy(req.ViewScope, req.VisibilityPolicy, planning.ViewScopeFull)
			if err != nil {
				return nil, err
			}
			if _, err := planning.EnforceVisibilityCeiling(ceiling, requested); err != nil {
				return nil, fmt.Errorf("%w: requested visibility widens beyond host-pinned MCP ceiling", err)
			}
		}
		return json.Marshal(req)

	case "export-packet":
		var req planning.ExportPacketRequest
		if err := decodeContractObjectJSON(reqBytes, &req); err != nil {
			if mcpShouldUpgradeAsOfWidening(reqBytes, err, ceiling) {
				return nil, fmt.Errorf("%w: asOf is outside host-pinned visibility ceiling effectiveRange", planning.ErrScopeWideningDenied)
			}
			if mcpShouldUpgradeCPATaxYearWidening(reqBytes, err, ceiling) {
				return nil, fmt.Errorf("%w: taxYear is outside host-pinned visibility ceiling taxYears", planning.ErrScopeWideningDenied)
			}
			return nil, err
		}
		if ceiling.HasEffectiveRange() && !ceiling.AllowsCivilDate(req.AsOf) {
			return nil, fmt.Errorf("%w: asOf is outside host-pinned visibility ceiling effectiveRange", planning.ErrScopeWideningDenied)
		}
		if req.Kind == planning.PacketKindCPA && ceiling.HasTaxYearFilter() {
			effectiveTaxYear, err := (planning.CPAPacketRequest{AsOf: req.AsOf, TaxYear: req.TaxYear}).EffectiveTaxYear()
			if err != nil {
				return nil, err
			}
			if !ceiling.AllowsTaxYear(effectiveTaxYear) {
				return nil, fmt.Errorf("%w: taxYear is outside host-pinned visibility ceiling taxYears", planning.ErrScopeWideningDenied)
			}
		}
		if req.ViewScope == "" && req.VisibilityPolicy == nil {
			defaultPol, err := planning.CompileViewScope(req.Kind.DefaultViewScope())
			if err != nil {
				return nil, err
			}
			effective := planning.IntersectVisibilityPolicies(ceiling, defaultPol)
			if err := applyMCPCeilingToScopeFields(effective, opts.visibilityCeilingRaw, &req.ViewScope, &req.VisibilityPolicy); err != nil {
				return nil, err
			}
		} else {
			requested, err := planning.ResolveRequestVisibilityPolicy(req.ViewScope, req.VisibilityPolicy, req.Kind.DefaultViewScope())
			if err != nil {
				return nil, err
			}
			if _, err := planning.EnforceVisibilityCeiling(ceiling, requested); err != nil {
				return nil, fmt.Errorf("%w: requested visibility widens beyond host-pinned MCP ceiling", err)
			}
		}
		return json.Marshal(req)

	default:
		return nil, fmt.Errorf("%w: operation %q is not policy-enforced", planning.ErrScopeWideningDenied, opName)
	}
}

func decodeStrictMCPJSONObject(reqBytes []byte) (map[string]any, bool) {
	d := json.NewDecoder(bytes.NewReader(reqBytes))
	v, err := contractjson.ReadValue(d)
	if err != nil {
		return nil, false
	}
	obj, ok := v.(map[string]any)
	return obj, ok
}

func mcpUseBudgetCashReadOnly(reqBytes []byte) bool {
	obj, ok := decodeStrictMCPJSONObject(reqBytes)
	if !ok {
		return false
	}
	action, ok := obj["action"].(string)
	return ok && action == string(planning.InspectBudgetCash)
}

func mcpIngestNormalizedBatchReadOnly(reqBytes []byte) bool {
	obj, ok := decodeStrictMCPJSONObject(reqBytes)
	if !ok {
		return false
	}
	dryRun, ok := obj["dryRun"].(bool)
	return ok && dryRun
}

func mcpRunAutonomousCycleReadOnly(reqBytes []byte) bool {
	obj, ok := decodeStrictMCPJSONObject(reqBytes)
	if !ok {
		return false
	}
	dryRun, ok := obj["dryRun"].(bool)
	return ok && dryRun
}

func mcpWriteBlockedDetail(opName string) map[string]any {
	return map[string]any{
		"code":      "write_not_permitted",
		"operation": opName,
		"message":   mcpWriteBlockedMessage,
	}
}

func mcpStandingAuthBlockedDetail(opName string) map[string]any {
	reason := planning.StandingAuthReasonUnpermittedUnderStandingAuth
	if entry, ok := planning.StandingAuthOpRegistryEntry(opName); ok && entry.DenyReason != "" {
		reason = entry.DenyReason
	}
	return map[string]any{
		"code":        "write_not_permitted",
		"operation":   opName,
		"decision":    string(planning.StandingAuthDecisionDenied),
		"reasonCodes": []string{reason},
		"message":     fmt.Sprintf("Operation %q is not permitted under standing authorization (%s).", opName, reason),
	}
}

func mcpPolicyEnforcedOpRequiredDetail(opName string) map[string]any {
	return map[string]any{
		"code":      "policy_enforced_op_required",
		"operation": opName,
		"message":   mcpPolicyEnforcedOpRequiredMessage,
	}
}

func mcpToolError(code, operation, message string) (mcp.CallToolResult, error) {
	detail := map[string]any{
		"code":    code,
		"message": message,
	}
	if operation != "" {
		detail["operation"] = operation
	}
	return mcp.JSONToolResult(detail, true)
}

func mcpErrorFromGo(operation string, err error) (mcp.CallToolResult, error) {
	var saErr *planning.StandingAuthorizationError
	if errors.As(err, &saErr) && saErr != nil {
		code := "write_not_permitted"
		if errors.Is(err, planning.ErrRevisionConflict) {
			code = "revision_conflict"
		}
		detail := map[string]any{
			"code":        code,
			"message":     saErr.Error(),
			"decision":    string(saErr.Decision),
			"reasonCodes": slices.Clone(saErr.ReasonCodes),
		}
		if operation != "" {
			detail["operation"] = operation
		}
		if saErr.Evaluation != nil {
			detail["evaluation"] = saErr.Evaluation
		}
		return mcp.JSONToolResult(detail, true)
	}
	if errors.Is(err, planning.ErrWriteNotPermitted) {
		return mcp.JSONToolResult(mcpWriteBlockedDetail(operation), true)
	}
	code := "command_failed"
	switch {
	case errors.Is(err, planning.ErrRevisionConflict):
		code = "revision_conflict"
	case errors.Is(err, planning.ErrScenarioNotFound):
		code = "not_found"
	case errors.Is(err, planning.ErrIncompatibleReceipt):
		code = "incompatible_version"
	case errors.Is(err, planning.ErrScenarioExists):
		code = "already_exists"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		code = "canceled"
	case errors.Is(err, planning.ErrScopeWideningDenied):
		code = "scope_widening_denied"
	case errors.Is(err, planning.ErrInvalidInput):
		code = "invalid_input"
	}
	detail := map[string]any{
		"code":    code,
		"message": err.Error(),
	}
	if operation != "" {
		detail["operation"] = operation
	}
	var inputError *validation.Error
	if errors.As(err, &inputError) && inputError.Path != "" {
		detail["path"] = inputError.Path
	}
	if pointer, ok := planning.InputPointer(err); ok {
		detail["pointer"] = pointer
	}
	return mcp.JSONToolResult(detail, true)
}
