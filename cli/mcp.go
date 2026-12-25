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

	"github.com/KameronKales/planfi-cli/docs"
	inputcli "github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/mcp"
	"github.com/KameronKales/planfi-cli/internal/validation"
	"github.com/KameronKales/planfi-cli/planning"
)

const mcpUsage = `Usage: planfi [--db TARGET] mcp [--db TARGET] [--allow-writes]

Run an offline stdio Model Context Protocol (MCP) JSON-RPC 2.0 server.
Reads newline-delimited JSON-RPC 2.0 frames from stdin and writes JSON-RPC
responses to stdout. No non-JSON-RPC output is written to stdout.

Options:
  --db TARGET       Household SQLite file or store URL (defaults to PLANFI_DB).
  --allow-writes    Permit canonical write operations and mutating action-dependent calls
                    (non-status use-budget-cash, non-dryRun ingest-normalized-batch).
                    Default is read-only: canonical write operations are rejected,
                    read-only action-dependent calls (use-budget-cash status,
                    ingest-normalized-batch dryRun: true) run read-only (mode=ro),
                    stage-change-proposal is permitted strictly through the proposal-staging
                    fence (zero canonical table mutations), and all other existing SQLite
                    reads are opened read-only (mode=ro).
`

const (
	mcpWriteBlockedMessage    = "Write operations require starting planfi mcp with --allow-writes."
	mcpStageProposalOperation = "stage-change-proposal"
)

// mcpAccessMode classifies how an MCP tool call is permitted to access the
// household store across Layer 1 (policy check before opening any store) and
// Layer 2 (storage enforcement wrapper). Its zero value fails closed.
type mcpAccessMode uint8

const (
	mcpAccessDenyWrite mcpAccessMode = iota
	mcpAccessAllowReadOnly
	mcpAccessAllowProposalStaging
	mcpAccessAllowWrite
)

// mcpActionDependentReadOnlyPredicates maps each action-dependent operation
// name to a strict predicate deciding whether the raw request JSON object is
// strictly read-only. Unregistered action-dependent operations fail closed.
var mcpActionDependentReadOnlyPredicates = map[string]func([]byte) bool{
	"use-budget-cash":         mcpUseBudgetCashReadOnly,
	"ingest-normalized-batch": mcpIngestNormalizedBatchReadOnly,
}

type mcpOptions struct {
	dbPath      string
	allowWrites bool
	version     string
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
		return contractjson.Invalid(errors.New("usage: planfi [--db TARGET] mcp [--db TARGET] [--allow-writes]"))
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
		dbPath:      dbPath,
		allowWrites: *allowWrites,
		version:     strings.TrimSpace(releaseVersion),
	})
	return server.Serve(ctx, in, out)
}

func newMCPServer(opts mcpOptions) *mcp.Server {
	modeNote := "Server is running in read-only mode (default): canonical write operations and mutating action-dependent calls (non-status use-budget-cash, non-dryRun ingest-normalized-batch) are blocked, while read-only action-dependent calls (use-budget-cash status, ingest-normalized-batch dryRun: true) run read-only (mode=ro) and stage-change-proposal is permitted through the proposal-staging fence (mutating only ChangeProposal staging collections with zero canonical table writes). Start with --allow-writes to permit canonical household mutations."
	if opts.allowWrites {
		modeNote = "Server is running with --allow-writes enabled: write operations are permitted against the configured household store."
	}
	viewScopeNote := "Read-only operations that accept viewScope (household-graph, export-packet, and audit-log) apply deterministic fail-closed output redaction only; ViewScope is never caller authentication, household isolation, or write authorization and never weakens read-only defaults or --allow-writes enforcement."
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
					"description": "Include write operations in the returned catalog. Defaults to false in read-only mode and true when --allow-writes is enabled.",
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
		includeWrites := opts.allowWrites
		if args.IncludeWriteOps != nil {
			includeWrites = *args.IncludeWriteOps
		}
		matched := listOperations(catalogFilter{
			Domain:            args.Domain,
			Access:            args.Access,
			Search:            args.Search,
			ExcludeDeprecated: args.ExcludeDeprecated,
		})
		items := make([]mcpCatalogOperation, 0, len(matched))
		for _, op := range matched {
			if !includeWrites && op.HouseholdAccess == "write" {
				continue
			}
			items = append(items, mcpCatalogOperation{
				operationInfo: op,
				Permitted:     mcpOperationPermittedInCatalog(op.Name, op.HouseholdAccess, opts.allowWrites),
			})
		}
		return mcp.JSONToolResult(map[string]any{
			"allowWrites": opts.allowWrites,
			"count":       len(items),
			"operations":  items,
		}, false)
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
			Permitted:         mcpOperationPermittedInCatalog(contract.Name, contract.HouseholdAccess, opts.allowWrites),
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
			Permitted:       mcpOperationPermittedInCatalog(op.Name, op.HouseholdAccess, opts.allowWrites),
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
			ReadOnlyHint:    !opts.allowWrites,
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
		accessMode := evaluateMCPAccessPolicy(op, reqBytes, opts.allowWrites)
		if accessMode == mcpAccessDenyWrite {
			return mcp.JSONToolResult(mcpWriteBlockedDetail(op.Name), true)
		}

		if reqBytes[0] != '{' {
			return mcpToolError("invalid_input", op.Name, "request must be a JSON object")
		}

		// Layer 2: Storage layer enforcement gate driven directly by accessMode.
		var execCtx context.Context
		switch accessMode {
		case mcpAccessAllowReadOnly:
			execCtx = withReadOnlyHousehold(ctx)
		case mcpAccessAllowProposalStaging:
			execCtx = withProposalStagingHousehold(ctx)
		case mcpAccessAllowWrite:
			execCtx = ctx
		default:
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

func mcpOperationPermittedInCatalog(opName, access string, allowWrites bool) bool {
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

func evaluateMCPAccessPolicy(op operationDefinition, reqBytes []byte, allowWrites bool) mcpAccessMode {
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

func mcpWriteBlockedDetail(opName string) map[string]any {
	return map[string]any{
		"code":      "write_not_permitted",
		"operation": opName,
		"message":   mcpWriteBlockedMessage,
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
