package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/internal/mcp"
	"github.com/KameronKales/planfi-cli/planning"
)

func mcpCallJSON(t *testing.T, id int, tool string, args any) string {
	t.Helper()
	rawArgs, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal args for %s: %v", tool, err)
	}
	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      tool,
			"arguments": json.RawMessage(rawArgs),
		},
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal rpc for %s: %v", tool, err)
	}
	return string(raw)
}

func mcpReasonCodes(obj map[string]any) []string {
	raw, ok := obj["reasonCodes"].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func assertSQLiteDigestAndBytesUnchanged(t *testing.T, dbPath string, wantDigest string, wantBytes []byte, label string) {
	t.Helper()
	afterBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("%s: read sqlite bytes: %v", label, err)
	}
	if !bytes.Equal(wantBytes, afterBytes) {
		t.Fatalf("%s: SQLite file bytes changed on denied/rolled-back operation", label)
	}
	hRO, err := planning.OpenReadOnly(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("%s: open read-only: %v", label, err)
	}
	afterState, err := hRO.StateSummary(context.Background())
	_ = hRO.Close()
	if err != nil {
		t.Fatalf("%s: StateSummary: %v", label, err)
	}
	if afterState.Digest != wantDigest {
		t.Fatalf("%s: digest changed from %q to %q", label, wantDigest, afterState.Digest)
	}
}

func snapshotSQLiteState(t *testing.T, dbPath string) (string, []byte) {
	t.Helper()
	hRO, err := planning.OpenReadOnly(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("open read-only: %v", err)
	}
	state, err := hRO.StateSummary(context.Background())
	_ = hRO.Close()
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	rawBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes: %v", err)
	}
	return state.Digest, rawBytes
}

func seedMCPStandingAuthHousehold(t *testing.T) (string, string) {
	t.Helper()
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mcp-standing-auth.sqlite")

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() {
		if err := h.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	}()

	// Scenario for read-only use-budget-cash status check.
	planDoc, err := exampleRequest("forecast")
	if err != nil {
		t.Fatalf("forecast example: %v", err)
	}
	if _, err := h.CreateScenarioDocument(ctx, "default", planDoc); err != nil {
		t.Fatalf("create scenario: %v", err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(250000), ""); err != nil {
		t.Fatalf("set opening cash: %v", err)
	}

	// Approver entity.
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.HouseholdEntity{
			ID:          "entity-alex",
			Kind:        planning.HouseholdEntityPerson,
			DisplayName: "Alex Rivera",
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}

	// Active data source for bank:checking.
	if _, err := h.SaveDataSource(ctx, planning.SaveDataSourceRequest{
		EffectiveAt: "2026-05-01",
		Payload: planning.DataSource{
			ID:               "src-mcp-chk",
			Name:             "MCP Checking Feed",
			Kind:             planning.DataSourceKindAggregator,
			SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
			ValuationPolicy:  planning.ValuationPolicyObserved,
			Bindings: []planning.AccountSourceBinding{{
				TargetRef:         "bank:checking",
				BankAccountKind:   "deposit",
				ExternalAccountID: "ext-mcp-chk",
				SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
				DomainAuthority:   map[planning.DataSourceDomain]int{planning.DataSourceDomainTransactions: 10},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveDataSource: %v", err)
	}

	// Investment account holding 100 shares of VTI with baseline quote $250.00
	// so save-quotes materiality deltas are exact-cent deterministic.
	vtiPrice, err := planning.ParseUnitPrice("250.00")
	if err != nil {
		t.Fatalf("ParseUnitPrice: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "taxable-mcp",
			Name:        "Taxable Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-05-31",
			Balance:     planning.KnownBalance(planning.USDFromCents(30000_00)),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", Value: planning.USDFromCents(5000_00), AssetClass: planning.RebalancingHoldingsAssetClassKindCash},
				{
					Name:       "VTI",
					Symbol:     "VTI",
					Value:      planning.USDFromCents(25000_00),
					AssetClass: planning.RebalancingHoldingsAssetClassKindUsEquity,
					CostBasis:  ptrUSD(20000_00),
					Lot:        &planning.BrokerageLot{ID: "lot-vti", Acquired: "2025-01-10", Shares: 100},
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	if _, err := h.SaveQuotesBatch(ctx, planning.SaveQuotesRequest{
		Items: []planning.QuoteObservation{{
			Symbol: "VTI",
			Price:  vtiPrice,
			AsOf:   time.Date(2026, 5, 31, 20, 0, 0, 0, time.UTC),
			Source: "seed",
		}},
	}); err != nil {
		t.Fatalf("SaveQuotesBatch seed: %v", err)
	}

	// Seed two opposite-sign bank postings for pair-bank-transfers and
	// an uncategorized posting + unambiguous merchant rule + manual posting
	// for apply-merchant-rules tests.
	bankCSV := &planning.BankCSVMapping{
		Currency:        "USD",
		DateFormat:      "YYYY-MM-DD",
		DateColumn:      "Date",
		PayeeColumn:     "Payee",
		AmountColumn:    "Amount",
		ReferenceColumn: "Ref",
	}
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		BankID:      "110",
		AccountID:   "0001",
		Destination: "checking",
		CSVMapping:  bankCSV,
		Statement: strings.Join([]string{
			"Date,Payee,Amount,Ref",
			"2026-06-02,Transfer to Savings,-500.00,MCP-XFER-OUT",
			"2026-06-03,Green Grocer Market,-82.40,MCP-GROC-1",
		}, "\n") + "\n",
	}); err != nil {
		t.Fatalf("ImportBankStatement checking: %v", err)
	}
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		BankID:      "110",
		AccountID:   "0002",
		Destination: "savings",
		CSVMapping:  bankCSV,
		Statement:   "Date,Payee,Amount,Ref\n2026-06-02,Transfer from Checking,500.00,MCP-XFER-IN\n",
	}); err != nil {
		t.Fatalf("ImportBankStatement savings: %v", err)
	}
	if _, err := h.SaveMerchantRule(ctx, planning.MerchantRule{
		ID:            "rule-grocer",
		Destination:   "checking",
		PayeeContains: "Green Grocer",
		Category:      "groceries",
	}); err != nil {
		t.Fatalf("SaveMerchantRule: %v", err)
	}

	// Multi-class standing authorization grant for agent:bookkeeper (effective Q2 2026).
	const grantID = "grant-mcp-q2"
	if _, err := h.SaveStandingAuthorization(ctx, planning.SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload: planning.StandingAuthorization{
			ID:               grantID,
			Title:            "MCP Q2 Routine Bookkeeping",
			AuthorizedActors: []string{"agent:bookkeeper"},
			Limits: map[planning.StandingAuthorizationClass]planning.StandingAuthorizationClassLimit{
				planning.StandingAuthClassStatementIngestion:      {Single: ptrUSD(5000_00), Cumulative: ptrUSD(8000_00)},
				planning.StandingAuthClassQuoteUpdate:             {Single: ptrUSD(2000_00), Cumulative: ptrUSD(3000_00)},
				planning.StandingAuthClassTransferPairing:         {Single: ptrUSD(25_00), Cumulative: ptrUSD(50_00)},
				planning.StandingAuthClassMerchantRuleApplication: {},
				planning.StandingAuthClassRoutineProposalCommit:   {},
			},
			RequiredEvidence:  planning.StandingAuthorizationEvidence{},
			CumulativePeriod:  planning.StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-06-30",
			ProhibitedActions: planning.StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		},
	}); err != nil {
		t.Fatalf("SaveStandingAuthorization: %v", err)
	}

	return dbPath, grantID
}

func TestMCPStandingAuthFlagValidation(t *testing.T) {
	ctx := context.Background()

	// Restricted visibility policy file for conflict checks.
	policyPath := filepath.Join(t.TempDir(), "cpa-policy.json")
	if err := os.WriteFile(policyPath, []byte(`{"schemaVersion":1,"baseScope":"cpa"}`), 0o600); err != nil {
		t.Fatalf("write policy file: %v", err)
	}

	// Verify --help documents --standing-auth, --actor, and --standing-auth-as-of.
	var helpOut bytes.Buffer
	if err := Run(ctx, []string{"mcp", "--help"}, strings.NewReader(""), &helpOut); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("mcp --help err = %v, want flag.ErrHelp", err)
	}
	for _, token := range []string{"--standing-auth", "--actor", "--standing-auth-as-of"} {
		if !strings.Contains(helpOut.String(), token) {
			t.Fatalf("mcp --help missing %q:\n%s", token, helpOut.String())
		}
	}

	cases := []struct {
		name         string
		args         []string
		wantSentinel error
		wantSubstr   string
	}{
		{
			name:         "standing_auth_without_actor",
			args:         []string{"mcp", "--standing-auth"},
			wantSentinel: planning.ErrInvalidInput,
			wantSubstr:   "--standing-auth requires --actor",
		},
		{
			name:         "standing_auth_empty_actor",
			args:         []string{"mcp", "--standing-auth", "--actor", ""},
			wantSentinel: planning.ErrInvalidInput,
			wantSubstr:   "--standing-auth requires --actor",
		},
		{
			name:         "standing_auth_invalid_actor_whitespace",
			args:         []string{"mcp", "--standing-auth", "--actor", "agent bad"},
			wantSentinel: planning.ErrInvalidInput,
			wantSubstr:   "--actor",
		},
		{
			name:         "actor_without_standing_auth",
			args:         []string{"mcp", "--actor", "agent:bookkeeper"},
			wantSentinel: planning.ErrInvalidInput,
			wantSubstr:   "--actor requires --standing-auth",
		},
		{
			name:         "standing_auth_as_of_without_standing_auth",
			args:         []string{"mcp", "--standing-auth-as-of", "2026-06-05"},
			wantSentinel: planning.ErrInvalidInput,
			wantSubstr:   "--standing-auth-as-of requires --standing-auth",
		},
		{
			name:         "standing_auth_combined_with_allow_writes",
			args:         []string{"mcp", "--standing-auth", "--actor", "agent:bookkeeper", "--allow-writes"},
			wantSentinel: planning.ErrInvalidInput,
			wantSubstr:   "--standing-auth cannot be combined with --allow-writes",
		},
		{
			name:         "standing_auth_combined_with_max_view_scope",
			args:         []string{"mcp", "--standing-auth", "--actor", "agent:bookkeeper", "--max-view-scope", "cpa"},
			wantSentinel: planning.ErrInvalidInput,
			wantSubstr:   "--standing-auth cannot be combined with a non-full MCP visibility ceiling",
		},
		{
			name:         "standing_auth_combined_with_visibility_policy",
			args:         []string{"mcp", "--standing-auth", "--actor", "agent:bookkeeper", "--visibility-policy", policyPath},
			wantSentinel: planning.ErrInvalidInput,
			wantSubstr:   "--standing-auth cannot be combined with a non-full MCP visibility ceiling",
		},
		{
			name:         "standing_auth_invalid_as_of",
			args:         []string{"mcp", "--standing-auth", "--actor", "agent:bookkeeper", "--standing-auth-as-of", "not-a-date"},
			wantSentinel: planning.ErrInvalidInput,
			wantSubstr:   "--standing-auth-as-of",
		},
		{
			name:         "standing_auth_empty_as_of",
			args:         []string{"mcp", "--standing-auth", "--actor", "agent:bookkeeper", "--standing-auth-as-of", ""},
			wantSentinel: planning.ErrInvalidInput,
			wantSubstr:   "--standing-auth-as-of",
		},
		{
			name:         "global_standing_auth_flags_rejected_for_mcp",
			args:         []string{"--standing-auth-actor", "agent:bookkeeper", "--standing-auth-as-of", "2026-06-05", "mcp"},
			wantSentinel: planning.ErrWriteNotPermitted,
			wantSubstr:   "only supported with planfi ops",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := Run(ctx, tc.args, strings.NewReader(""), &out)
			if err == nil {
				t.Fatalf("Run(%v) unexpectedly succeeded; stdout=%q", tc.args, out.String())
			}
			if !errors.Is(err, tc.wantSentinel) {
				t.Fatalf("Run(%v) err = %v, want sentinel %v", tc.args, err, tc.wantSentinel)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("Run(%v) err = %q, want substring %q", tc.args, err.Error(), tc.wantSubstr)
			}
			if out.Len() != 0 {
				t.Fatalf("Run(%v) wrote %q to stdout on startup failure", tc.args, out.String())
			}
		})
	}
}

// TestMCPStandingAuthRegistrySingleSourceParity verifies that Layer 1
// evaluateMCPAccessPolicy and mcpOperationPermittedInCatalog derive 100% from
// planning.StandingAuthOpRegistryEntry with zero drift across every registered
// operation, and fail closed on unclassified ops and defensive flag combinations.
func TestMCPStandingAuthRegistrySingleSourceParity(t *testing.T) {
	// 1. Exhaustive parity check over every registered operation.
	for _, op := range operationDefinitions {
		gotCatalog := mcpOperationPermittedInCatalog(op.Name, op.HouseholdAccess, false, true, false)
		switch op.HouseholdAccess {
		case "none", "read":
			if !gotCatalog {
				t.Errorf("standing-auth catalog denied %s op %q", op.HouseholdAccess, op.Name)
			}
			if mode := evaluateMCPAccessPolicy(op, []byte(`{}`), false, true, false); mode != mcpAccessAllowReadOnly {
				t.Errorf("evaluateMCPAccessPolicy(%q) = %v, want mcpAccessAllowReadOnly", op.Name, mode)
			}
		case "write":
			entry, ok := planning.StandingAuthOpRegistryEntry(op.Name)
			if !ok {
				t.Fatalf("write op %q missing from standingAuthOpRegistry", op.Name)
			}
			var wantCatalog bool
			var wantMode mcpAccessMode
			switch entry.Disposition {
			case planning.StandingAuthDispositionAllowClass:
				wantCatalog = true
				wantMode = mcpAccessAllowStandingAuth
			case planning.StandingAuthDispositionStagingOnly:
				wantCatalog = true
				wantMode = mcpAccessAllowProposalStaging
			default:
				wantCatalog = false
				wantMode = mcpAccessDenyWrite
			}
			if gotCatalog != wantCatalog {
				t.Errorf("standing-auth catalog permitted(%q) = %v, want %v (disposition=%s)", op.Name, gotCatalog, wantCatalog, entry.Disposition)
			}
			if mode := evaluateMCPAccessPolicy(op, []byte(`{}`), false, true, false); mode != wantMode {
				t.Errorf("evaluateMCPAccessPolicy(%q, standingAuth=true) = %v, want %v (disposition=%s)", op.Name, mode, wantMode, entry.Disposition)
			}
			// Defensive: standingAuth=true MUST never escalate to mcpAccessAllowWrite even if allowWrites=true were passed.
			if mode := evaluateMCPAccessPolicy(op, []byte(`{}`), true, true, false); mode != wantMode {
				t.Errorf("evaluateMCPAccessPolicy(%q, allowWrites=true, standingAuth=true) = %v, want %v", op.Name, mode, wantMode)
			}
		case "action-dependent":
			if op.Name == "ingest-normalized-batch" {
				if !gotCatalog {
					t.Errorf("standing-auth catalog denied ingest-normalized-batch")
				}
				if mode := evaluateMCPAccessPolicy(op, []byte(`{"sourceId":"s1","dryRun":true}`), false, true, false); mode != mcpAccessAllowReadOnly {
					t.Errorf("ingest-normalized-batch dryRun:true mode = %v, want mcpAccessAllowReadOnly", mode)
				}
				if mode := evaluateMCPAccessPolicy(op, []byte(`{"sourceId":"s1","dryRun":false}`), false, true, false); mode != mcpAccessAllowStandingAuth {
					t.Errorf("ingest-normalized-batch dryRun:false mode = %v, want mcpAccessAllowStandingAuth", mode)
				}
				if mode := evaluateMCPAccessPolicy(op, []byte(`{"sourceId":"s1"}`), false, true, false); mode != mcpAccessAllowStandingAuth {
					t.Errorf("ingest-normalized-batch omitted dryRun mode = %v, want mcpAccessAllowStandingAuth", mode)
				}
			} else if op.Name == "use-budget-cash" {
				if !gotCatalog {
					t.Errorf("standing-auth catalog denied use-budget-cash (has RO status path)")
				}
				if mode := evaluateMCPAccessPolicy(op, []byte(`{"scenario":"default","action":"status"}`), false, true, false); mode != mcpAccessAllowReadOnly {
					t.Errorf("use-budget-cash status mode = %v, want mcpAccessAllowReadOnly", mode)
				}
				if mode := evaluateMCPAccessPolicy(op, []byte(`{"scenario":"default","action":"link"}`), false, true, false); mode != mcpAccessDenyWrite {
					t.Errorf("use-budget-cash link mode = %v, want mcpAccessDenyWrite", mode)
				}
			}
		}
	}

	// 2. Explicit spot checks for critical always_denied ops and unclassified ops.
	alwaysDeniedSpotChecks := []string{
		"record-sync-coverage",
		"save-standing-authorization",
		"revoke-standing-authorization",
		"save-close-policy",
		"archive-close-policy",
		"save-household-mandate",
		"save-ownership-edge",
		"save-estate-instrument",
		"save-document-ref",
		"save-evidence-ref",
		"verify-evidence-ref",
		"save-data-source",
		"finish-bank-reconciliation",
		"save-entry",
	}
	for _, opName := range alwaysDeniedSpotChecks {
		if mcpOperationPermittedInCatalog(opName, "write", false, true, false) {
			t.Errorf("expected %q to be permitted:false under standing-auth", opName)
		}
		op, ok := findOperation(opName)
		if !ok {
			t.Fatalf("expected %q to be registered", opName)
		}
		if mode := evaluateMCPAccessPolicy(op, []byte(`{}`), false, true, false); mode != mcpAccessDenyWrite {
			t.Errorf("evaluateMCPAccessPolicy(%q, standingAuth=true) = %v, want mcpAccessDenyWrite", opName, mode)
		}
	}

	// 3. Unclassified ops and unrecognized access modes fail closed.
	unclassified := operationDefinition{
		operationInfo: operationInfo{Name: "unclassified-synthetic-write", HouseholdAccess: "write"},
	}
	if mcpOperationPermittedInCatalog(unclassified.Name, "write", false, true, false) {
		t.Error("unclassified write op must be permitted:false under standing-auth")
	}
	if mode := evaluateMCPAccessPolicy(unclassified, []byte(`{}`), false, true, false); mode != mcpAccessDenyWrite {
		t.Errorf("unclassified write op mode = %v, want mcpAccessDenyWrite", mode)
	}
	unclassifiedAction := operationDefinition{
		operationInfo: operationInfo{Name: "unclassified-synthetic-action", HouseholdAccess: "action-dependent"},
	}
	if mcpOperationPermittedInCatalog(unclassifiedAction.Name, "action-dependent", false, true, false) {
		t.Error("unclassified action-dependent op must be permitted:false under standing-auth")
	}
	if mode := evaluateMCPAccessPolicy(unclassifiedAction, []byte(`{}`), false, true, false); mode != mcpAccessDenyWrite {
		t.Errorf("unclassified action-dependent op mode = %v, want mcpAccessDenyWrite", mode)
	}

	// 4. Defensive: visibility ceiling overrides standingAuth if ever combined.
	allowOp, _ := findOperation("save-quotes")
	if mcpOperationPermittedInCatalog("save-quotes", "write", false, true, true) {
		t.Error("ceiling must override standingAuth in catalog")
	}
	if mode := evaluateMCPAccessPolicy(allowOp, []byte(`{}`), false, true, true); mode != mcpAccessDenyWrite {
		t.Errorf("ceiling must override standingAuth in policy, got %v", mode)
	}
}

func TestMCPStandingAuthCatalogSchemaSampleAndInstructions(t *testing.T) {
	args := []string{"mcp", "--standing-auth", "--actor", "agent:bookkeeper", "--standing-auth-as-of", "2026-06-05"}
	resps := runMCPSession(t, args,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		mcpCallJSON(t, 3, "planfi_ops_catalog", map[string]any{}),
		mcpCallJSON(t, 4, "planfi_ops_schema", map[string]any{"operation": "record-sync-coverage"}),
		mcpCallJSON(t, 5, "planfi_ops_schema", map[string]any{"operation": "save-quotes"}),
		mcpCallJSON(t, 6, "planfi_ops_sample", map[string]any{"name": "record-sync-coverage"}),
		mcpCallJSON(t, 7, "planfi_ops_sample", map[string]any{"name": "save-standing-authorization"}),
		mcpCallJSON(t, 8, "planfi_ops_sample", map[string]any{"name": "stage-change-proposal"}),
		mcpCallJSON(t, 9, "planfi_ops_sample", map[string]any{"name": "commit-change-proposal"}),
	)
	if len(resps) != 9 {
		t.Fatalf("got %d responses, want 9", len(resps))
	}

	// 1. Initialize instructions reflect standing-auth mode and actor binding.
	initRaw, _ := json.Marshal(resps[0].Result)
	var initRes map[string]any
	if err := json.Unmarshal(initRaw, &initRes); err != nil {
		t.Fatalf("unmarshal initialize: %v", err)
	}
	instructions, _ := initRes["instructions"].(string)
	for _, want := range []string{"--standing-auth", "agent:bookkeeper", "record-sync-coverage"} {
		if !strings.Contains(instructions, want) {
			t.Fatalf("initialize instructions missing %q: %q", want, instructions)
		}
	}

	// 2. tools/list annotations: planfi_run_op is non-readOnly and non-destructive under --standing-auth.
	listRaw, _ := json.Marshal(resps[1].Result)
	var listRes struct {
		Tools []mcp.Tool `json:"tools"`
	}
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	var runOpTool *mcp.Tool
	for i := range listRes.Tools {
		if listRes.Tools[i].Name == "planfi_run_op" {
			runOpTool = &listRes.Tools[i]
			break
		}
	}
	if runOpTool == nil || runOpTool.Annotations == nil {
		t.Fatal("planfi_run_op tool missing from tools/list")
	}
	if runOpTool.Annotations.ReadOnlyHint || runOpTool.Annotations.DestructiveHint {
		t.Fatalf("planfi_run_op annotations under --standing-auth = %+v, want readOnly=false destructive=false", runOpTool.Annotations)
	}

	// 3. planfi_ops_catalog metadata & 1:1 permitted flags for every registered op.
	catCall, catObj := decodeCallToolResult(t, resps[2])
	if catCall.IsError {
		t.Fatalf("planfi_ops_catalog error: %+v", catObj)
	}
	if catObj["allowWrites"] != false || catObj["standingAuthActive"] != true || catObj["standingAuthActor"] != "agent:bookkeeper" || catObj["visibilityCeilingActive"] != false {
		t.Fatalf("unexpected catalog metadata: allowWrites=%v standingAuthActive=%v standingAuthActor=%v visibilityCeilingActive=%v",
			catObj["allowWrites"], catObj["standingAuthActive"], catObj["standingAuthActor"], catObj["visibilityCeilingActive"])
	}
	opsRaw, ok := catObj["operations"].([]any)
	if !ok || len(opsRaw) != len(operationDefinitions) {
		t.Fatalf("catalog returned %d ops, want all %d registered ops", len(opsRaw), len(operationDefinitions))
	}
	byName := make(map[string]bool, len(opsRaw))
	for _, rawItem := range opsRaw {
		item := rawItem.(map[string]any)
		name := item["name"].(string)
		access := item["householdAccess"].(string)
		permitted := item["permitted"].(bool)
		byName[name] = permitted
		want := mcpOperationPermittedInCatalog(name, access, false, true, false)
		if permitted != want {
			t.Errorf("catalog %q (access=%s) permitted=%v, want %v", name, access, permitted, want)
		}
	}
	for _, denied := range []string{"record-sync-coverage", "save-standing-authorization", "save-close-policy", "save-household-mandate", "save-entry"} {
		if byName[denied] {
			t.Errorf("catalog must report %q permitted: false under --standing-auth", denied)
		}
	}
	for _, allowed := range []string{"stage-change-proposal", "commit-change-proposal", "ingest-normalized-batch", "save-quotes", "pair-bank-transfers", "apply-merchant-rules", "reconcile-household", "close-month", "evaluate-authorization"} {
		if !byName[allowed] {
			t.Errorf("catalog must report %q permitted: true under --standing-auth", allowed)
		}
	}

	// 4. Schema and sample tools match catalog permitted flags 1:1.
	schemaCheck := []struct {
		respIdx int
		opName  string
		want    bool
	}{
		{3, "record-sync-coverage", false},
		{4, "save-quotes", true},
		{5, "record-sync-coverage", false},
		{6, "save-standing-authorization", false},
		{7, "stage-change-proposal", true},
		{8, "commit-change-proposal", true},
	}
	for _, tc := range schemaCheck {
		callRes, obj := decodeCallToolResult(t, resps[tc.respIdx])
		if callRes.IsError {
			t.Fatalf("op %s schema/sample returned error: %+v", tc.opName, obj)
		}
		if obj["permitted"] != tc.want {
			t.Errorf("op %s schema/sample permitted=%v, want %v", tc.opName, obj["permitted"], tc.want)
		}
	}
}

func TestMCPStandingAuthEndToEndAllowlistedAndDeniedOps(t *testing.T) {
	dbPath, grantID := seedMCPStandingAuthHousehold(t)
	mcpArgs := []string{
		"--db", dbPath,
		"mcp",
		"--standing-auth",
		"--actor", "agent:bookkeeper",
		"--standing-auth-as-of", "2026-06-05T15:00:00Z",
	}

	// -------------------------------------------------------------------------
	// Phase 1: Layer 1 denials run BEFORE DB write open (even on missing DB path)
	//          and leave existing SQLite bytes + StateSummary digest untouched.
	// -------------------------------------------------------------------------
	missingDB := filepath.Join(t.TempDir(), "does-not-exist.sqlite")
	preDBResps := runMCPSession(t, []string{"--db", missingDB, "mcp", "--standing-auth", "--actor", "agent:bookkeeper", "--standing-auth-as-of", "2026-06-05"},
		mcpCallJSON(t, 1, "planfi_run_op", map[string]any{
			"operation": "record-sync-coverage",
			"request": map[string]any{
				"sourceId":       "src-mcp-chk",
				"domain":         "transactions",
				"targetRef":      "bank:checking",
				"status":         "complete",
				"coveredFrom":    "2026-05-01",
				"coveredThrough": "2026-05-31",
				"lastSyncedAt":   "2026-05-31T23:00:00Z",
				"effectiveAt":    "2026-05-31",
			},
		}),
	)
	preCall, preObj := decodeCallToolResult(t, preDBResps[0])
	if !preCall.IsError || preObj["code"] != "write_not_permitted" || !slices.Contains(mcpReasonCodes(preObj), planning.StandingAuthReasonProhibitedEvidenceMinting) {
		t.Fatalf("pre-DB record-sync-coverage = (isError=%v, %+v), want write_not_permitted + %s", preCall.IsError, preObj, planning.StandingAuthReasonProhibitedEvidenceMinting)
	}
	if _, err := os.Stat(missingDB); !os.IsNotExist(err) {
		t.Fatalf("Layer 1 denial created missing DB file %s", missingDB)
	}

	// Layer 1 denials against the real seeded DB leave bytes & digest untouched.
	beforeL1Digest, beforeL1Bytes := snapshotSQLiteState(t, dbPath)
	l1DeniedCases := []struct {
		op         string
		req        map[string]any
		wantReason string
	}{
		{
			op: "record-sync-coverage",
			req: map[string]any{
				"sourceId":       "src-mcp-chk",
				"domain":         "transactions",
				"targetRef":      "bank:checking",
				"status":         "complete",
				"coveredFrom":    "2026-05-01",
				"coveredThrough": "2026-05-31",
				"lastSyncedAt":   "2026-05-31T23:00:00Z",
				"effectiveAt":    "2026-05-31",
			},
			wantReason: planning.StandingAuthReasonProhibitedEvidenceMinting,
		},
		{
			op:         "save-standing-authorization",
			req:        map[string]any{},
			wantReason: planning.StandingAuthReasonProhibitedSelfEscalation,
		},
		{
			op:         "save-close-policy",
			req:        map[string]any{},
			wantReason: planning.StandingAuthReasonProhibitedSelfEscalation,
		},
		{
			op:         "save-household-mandate",
			req:        map[string]any{},
			wantReason: planning.StandingAuthReasonProhibitedFinancialIntent,
		},
		{
			op:         "save-ownership-edge",
			req:        map[string]any{},
			wantReason: planning.StandingAuthReasonProhibitedFinancialIntent,
		},
		{
			op:         "use-budget-cash",
			req:        map[string]any{"scenario": "default", "revision": "1", "action": "link", "month": "2026-01"},
			wantReason: planning.StandingAuthReasonProhibitedFinancialIntent,
		},
		{
			op:         "save-entry",
			req:        map[string]any{"entry": map[string]any{"id": "water", "name": "Water", "kind": "expense", "frequency": "monthly", "startDate": "2026-01-01", "amount": map[string]any{"currency": "USD", "amount": "45.00"}}},
			wantReason: planning.StandingAuthReasonUnpermittedUnderStandingAuth,
		},
	}
	l1Frames := make([]string, 0, len(l1DeniedCases))
	for i, tc := range l1DeniedCases {
		l1Frames = append(l1Frames, mcpCallJSON(t, i+1, "planfi_run_op", map[string]any{
			"operation": tc.op,
			"request":   tc.req,
		}))
	}
	l1Resps := runMCPSession(t, mcpArgs, l1Frames...)
	for i, tc := range l1DeniedCases {
		callRes, obj := decodeCallToolResult(t, l1Resps[i])
		if !callRes.IsError || obj["code"] != "write_not_permitted" || !slices.Contains(mcpReasonCodes(obj), tc.wantReason) {
			t.Fatalf("Layer 1 denied op %s = (isError=%v, %+v), want write_not_permitted + %s", tc.op, callRes.IsError, obj, tc.wantReason)
		}
	}
	assertSQLiteDigestAndBytesUnchanged(t, dbPath, beforeL1Digest, beforeL1Bytes, "Layer 1 denials")

	// -------------------------------------------------------------------------
	// Phase 2: Read-only ops & RO action-dependent paths run via mode=ro
	//          (including host-scoped evaluate-authorization clock anti-replay).
	// -------------------------------------------------------------------------
	roResps := runMCPSession(t, mcpArgs,
		mcpCallJSON(t, 1, "planfi_run_op", map[string]any{
			"operation": "use-budget-cash",
			"request":   map[string]any{"scenario": "default", "action": "status"},
		}),
		mcpCallJSON(t, 2, "planfi_run_op", map[string]any{
			"operation": "ingest-normalized-batch",
			"request": map[string]any{
				"sourceId": "src-mcp-chk",
				"dryRun":   true,
				"bankTransactions": []map[string]any{{
					"externalRecordId": "mcp-dry-1",
					"targetRef":        "bank:checking",
					"status":           "posted",
					"effectiveDate":    "2026-06-04",
					"amount":           map[string]any{"currency": "USD", "amount": "-25.00"},
					"payee":            "Dry Run Cafe",
					"observedAt":       "2026-06-04T12:00:00Z",
				}},
			},
		}),
		mcpCallJSON(t, 3, "planfi_run_op", map[string]any{
			"operation": "evaluate-authorization",
			"request": map[string]any{
				"grantId":        grantID,
				"actorId":        "agent:bookkeeper",
				"operationClass": "routine_proposal_commit",
				"operationName":  "commit-change-proposal",
				"domains":        []string{"advisor-contact"},
			},
		}),
		mcpCallJSON(t, 4, "planfi_run_op", map[string]any{
			"operation": "evaluate-authorization",
			"request": map[string]any{
				"grantId":        grantID,
				"actorId":        "agent:bookkeeper",
				"operationClass": "routine_proposal_commit",
				"asOf":           "2026-05-01",
			},
		}),
		mcpCallJSON(t, 5, "planfi_run_op", map[string]any{
			"operation": "evaluate-authorization",
			"request": map[string]any{
				"grantId":        grantID,
				"actorId":        "agent:spoofed",
				"operationClass": "routine_proposal_commit",
			},
		}),
	)
	if c, obj := decodeCallToolResult(t, roResps[0]); c.IsError {
		t.Fatalf("use-budget-cash status failed: %+v", obj)
	}
	if c, obj := decodeCallToolResult(t, roResps[1]); c.IsError {
		t.Fatalf("ingest-normalized-batch dryRun:true failed: %+v", obj)
	}
	// evaluate-authorization OK resolves to pinned 2026-06-05.
	evalOKCall, evalOKObj := decodeCallToolResult(t, roResps[2])
	if evalOKCall.IsError {
		t.Fatalf("evaluate-authorization OK failed: %+v", evalOKObj)
	}
	evalOKRes := evalOKObj["result"].(map[string]any)
	if evalOKRes["decision"] != "authorized" || evalOKRes["resolvedAsOf"] != "2026-06-05" {
		t.Fatalf("evaluate-authorization OK = %+v, want authorized at 2026-06-05", evalOKRes)
	}
	// evaluate-authorization asOf override denied with evaluation_date_override_prohibited.
	evalOverrideCall, evalOverrideObj := decodeCallToolResult(t, roResps[3])
	if evalOverrideCall.IsError {
		t.Fatalf("evaluate-authorization override call failed: %+v", evalOverrideObj)
	}
	evalOverrideRes := evalOverrideObj["result"].(map[string]any)
	if evalOverrideRes["decision"] != "denied" || !slices.Contains(mcpReasonCodes(evalOverrideRes), planning.StandingAuthReasonEvaluationDateOverrideProhibited) {
		t.Fatalf("evaluate-authorization override = %+v, want denied + %s", evalOverrideRes, planning.StandingAuthReasonEvaluationDateOverrideProhibited)
	}
	// evaluate-authorization spoofed actor denied with actor_identity_mismatch.
	evalSpoofCall, evalSpoofObj := decodeCallToolResult(t, roResps[4])
	if evalSpoofCall.IsError {
		t.Fatalf("evaluate-authorization spoof call failed: %+v", evalSpoofObj)
	}
	evalSpoofRes := evalSpoofObj["result"].(map[string]any)
	if evalSpoofRes["decision"] != "denied" || !slices.Contains(mcpReasonCodes(evalSpoofRes), planning.StandingAuthReasonActorIdentityMismatch) {
		t.Fatalf("evaluate-authorization spoof = %+v, want denied + %s", evalSpoofRes, planning.StandingAuthReasonActorIdentityMismatch)
	}
	assertSQLiteDigestAndBytesUnchanged(t, dbPath, beforeL1Digest, beforeL1Bytes, "RO & dryRun calls")

	// -------------------------------------------------------------------------
	// Phase 3: Layer 2 denials (evidence-minting sub-guards, actor spoof, asOf
	//          bypass, missing standingAuth, materiality breach) fail closed
	//          with atomic rollback and ZERO DB mutations.
	// -------------------------------------------------------------------------
	// First stage a document-ref proposal (staging is permitted via ProposalStagingStore)
	// so we can verify commit-change-proposal on document-ref is denied at Layer 2.
	stageDocResps := runMCPSession(t, mcpArgs,
		mcpCallJSON(t, 1, "planfi_run_op", map[string]any{
			"operation": "stage-change-proposal",
			"request": map[string]any{
				"id":          "prop-mcp-doc",
				"title":       "Document ref must be denied under standing auth",
				"proposedBy":  "agent:bookkeeper",
				"effectiveAt": "2026-06-05",
				"operations": []map[string]any{{
					"op":        "save-document-ref",
					"targetRef": map[string]any{"domain": "document-ref", "keyParts": []string{"doc-mcp-1"}},
					"payload": map[string]any{
						"id":            "doc-mcp-1",
						"title":         "June Statement",
						"kind":          "statement",
						"uri":           "file:///vault/june.pdf",
						"sha256":        strings.Repeat("b", 64),
						"effectiveDate": "2026-06-05",
						"linkedRefs":    []any{},
					},
				}},
			},
		}),
	)
	if c, obj := decodeCallToolResult(t, stageDocResps[0]); c.IsError {
		t.Fatalf("stage-change-proposal (doc) failed: %+v", obj)
	}

	beforeL2Digest, beforeL2Bytes := snapshotSQLiteState(t, dbPath)

	l2DeniedCases := []struct {
		name         string
		op           string
		req          map[string]any
		wantCode     string
		wantDecision string
		wantReason   string
	}{
		{
			name: "ingest_normalized_batch_coverageUpdate_denied",
			op:   "ingest-normalized-batch",
			req: map[string]any{
				"sourceId":    "src-mcp-chk",
				"dryRun":      false,
				"effectiveAt": "2026-06-04",
				"bankTransactions": []map[string]any{{
					"externalRecordId": "mcp-cov-combo-1",
					"targetRef":        "bank:checking",
					"status":           "posted",
					"effectiveDate":    "2026-06-04",
					"amount":           map[string]any{"currency": "USD", "amount": "-30.00"},
					"payee":            "Should Roll Back",
					"observedAt":       "2026-06-04T12:00:00Z",
				}},
				"coverageUpdate": map[string]any{
					"sourceId":       "src-mcp-chk",
					"domain":         "transactions",
					"targetRef":      "bank:checking",
					"status":         "complete",
					"coveredFrom":    "2026-05-01",
					"coveredThrough": "2026-05-31",
					"lastSyncedAt":   "2026-05-31T23:00:00Z",
					"effectiveAt":    "2026-05-31",
				},
				"standingAuth": map[string]any{
					"grantId":        grantID,
					"actorId":        "agent:bookkeeper",
					"idempotencyKey": "mcp-cov-deny-1",
				},
			},
			wantCode:     "write_not_permitted",
			wantDecision: "denied",
			wantReason:   planning.StandingAuthReasonProhibitedEvidenceMinting,
		},
		{
			name: "commit_change_proposal_document_ref_denied",
			op:   "commit-change-proposal",
			req: map[string]any{
				"id":               "prop-mcp-doc",
				"expectedRevision": "1",
				"standingAuth": map[string]any{
					"grantId":                grantID,
					"actorId":                "agent:bookkeeper",
					"expectedSnapshotDigest": beforeL2Digest,
					"idempotencyKey":         "mcp-doc-deny-1",
				},
			},
			wantCode:     "write_not_permitted",
			wantDecision: "denied",
			wantReason:   planning.StandingAuthReasonProhibitedEvidenceMinting,
		},
		{
			name: "apply_merchant_rules_ruleIds_denied",
			op:   "apply-merchant-rules",
			req: map[string]any{
				"ruleIds": []string{"rule-grocer"},
				"standingAuth": map[string]any{
					"grantId":        grantID,
					"actorId":        "agent:bookkeeper",
					"idempotencyKey": "mcp-mr-ruleids-deny",
				},
			},
			wantCode:     "write_not_permitted",
			wantDecision: "denied",
			wantReason:   planning.StandingAuthReasonProhibitedEvidenceMinting,
		},
		{
			name: "apply_merchant_rules_scope_all_denied",
			op:   "apply-merchant-rules",
			req: map[string]any{
				"scope": "all",
				"standingAuth": map[string]any{
					"grantId":        grantID,
					"actorId":        "agent:bookkeeper",
					"idempotencyKey": "mcp-mr-all-deny",
				},
			},
			wantCode:     "write_not_permitted",
			wantDecision: "denied",
			wantReason:   planning.StandingAuthReasonProhibitedEvidenceMinting,
		},
		{
			name: "actor_spoof_denied",
			op:   "save-quotes",
			req: map[string]any{
				"items": []map[string]any{{
					"symbol": "VTI",
					"price":  map[string]any{"currency": "USD", "amount": "255.00"},
					"asOf":   "2026-06-05T14:00:00Z",
					"source": "mcp-test",
				}},
				"standingAuth": map[string]any{
					"grantId":        grantID,
					"actorId":        "agent:impostor",
					"idempotencyKey": "mcp-spoof-1",
				},
			},
			wantCode:     "write_not_permitted",
			wantDecision: "denied",
			wantReason:   planning.StandingAuthReasonActorIdentityMismatch,
		},
		{
			name: "missing_standingAuth_denied",
			op:   "save-quotes",
			req: map[string]any{
				"items": []map[string]any{{
					"symbol": "VTI",
					"price":  map[string]any{"currency": "USD", "amount": "255.00"},
					"asOf":   "2026-06-05T14:00:00Z",
					"source": "mcp-test",
				}},
			},
			wantCode:     "write_not_permitted",
			wantDecision: "denied",
			wantReason:   planning.StandingAuthReasonScopeRequired,
		},
		{
			name: "future_domain_asOf_exceeds_host_clock",
			op:   "save-quotes",
			req: map[string]any{
				"items": []map[string]any{{
					"symbol": "VTI",
					"price":  map[string]any{"currency": "USD", "amount": "255.00"},
					"asOf":   "2026-06-06T00:00:00Z",
					"source": "mcp-test",
				}},
				"standingAuth": map[string]any{
					"grantId":        grantID,
					"actorId":        "agent:bookkeeper",
					"idempotencyKey": "mcp-future-quote-1",
				},
			},
			wantCode:     "write_not_permitted",
			wantDecision: "denied",
			wantReason:   planning.StandingAuthReasonEvaluationDateExceedsHostClock,
		},
		{
			name: "standingAuth_caller_asOf_rejected_strict_json",
			op:   "save-quotes",
			req: map[string]any{
				"items": []map[string]any{{
					"symbol": "VTI",
					"price":  map[string]any{"currency": "USD", "amount": "255.00"},
					"asOf":   "2026-06-05T14:00:00Z",
					"source": "mcp-test",
				}},
				"standingAuth": map[string]any{
					"grantId":        grantID,
					"actorId":        "agent:bookkeeper",
					"asOf":           "2026-05-01",
					"idempotencyKey": "mcp-bad-sa-field",
				},
			},
			wantCode: "invalid_input",
		},
		{
			name: "quote_update_single_materiality_breach_rolls_back",
			op:   "save-quotes",
			req: map[string]any{
				// 100 shares * ($275 - $250) = $2,500 > $2,000 single cap!
				"items": []map[string]any{{
					"symbol": "VTI",
					"price":  map[string]any{"currency": "USD", "amount": "275.00"},
					"asOf":   "2026-06-05T14:00:00Z",
					"source": "mcp-test",
				}},
				"standingAuth": map[string]any{
					"grantId":        grantID,
					"actorId":        "agent:bookkeeper",
					"idempotencyKey": "mcp-quote-breach-1",
				},
			},
			wantCode:     "write_not_permitted",
			wantDecision: "requires_explicit_approval",
			wantReason:   planning.StandingAuthReasonExceedsSingleOpMateriality,
		},
		{
			name: "ingest_single_materiality_breach_rolls_back",
			op:   "ingest-normalized-batch",
			req: map[string]any{
				"sourceId":    "src-mcp-chk",
				"dryRun":      false,
				"effectiveAt": "2026-06-04",
				"bankTransactions": []map[string]any{{
					"externalRecordId": "mcp-ingest-breach-1",
					"targetRef":        "bank:checking",
					"status":           "posted",
					"effectiveDate":    "2026-06-04",
					"amount":           map[string]any{"currency": "USD", "amount": "6000.00"},
					"payee":            "Large Wire Exceeding Cap",
					"observedAt":       "2026-06-04T12:00:00Z",
				}},
				"standingAuth": map[string]any{
					"grantId":        grantID,
					"actorId":        "agent:bookkeeper",
					"idempotencyKey": "mcp-ingest-breach-1",
				},
			},
			wantCode:     "write_not_permitted",
			wantDecision: "requires_explicit_approval",
			wantReason:   planning.StandingAuthReasonExceedsSingleOpMateriality,
		},
	}

	l2Frames := make([]string, 0, len(l2DeniedCases))
	for i, tc := range l2DeniedCases {
		l2Frames = append(l2Frames, mcpCallJSON(t, i+1, "planfi_run_op", map[string]any{
			"operation": tc.op,
			"request":   tc.req,
		}))
	}
	l2Resps := runMCPSession(t, mcpArgs, l2Frames...)
	for i, tc := range l2DeniedCases {
		callRes, obj := decodeCallToolResult(t, l2Resps[i])
		if !callRes.IsError || obj["code"] != tc.wantCode {
			t.Fatalf("%s: got (isError=%v, %+v), want code=%s", tc.name, callRes.IsError, obj, tc.wantCode)
		}
		if tc.wantDecision != "" && obj["decision"] != tc.wantDecision {
			t.Fatalf("%s: decision=%v, want %s (%+v)", tc.name, obj["decision"], tc.wantDecision, obj)
		}
		if tc.wantReason != "" && !slices.Contains(mcpReasonCodes(obj), tc.wantReason) {
			t.Fatalf("%s: reasonCodes=%v, want %s (%+v)", tc.name, mcpReasonCodes(obj), tc.wantReason, obj)
		}
	}
	assertSQLiteDigestAndBytesUnchanged(t, dbPath, beforeL2Digest, beforeL2Bytes, "Layer 2 denials & rollbacks")

	// Also verify host-pinned clock past grant expiry denies allowlisted writes with grant_expired.
	expiredResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--standing-auth", "--actor", "agent:bookkeeper", "--standing-auth-as-of", "2026-07-05"},
		mcpCallJSON(t, 1, "planfi_run_op", map[string]any{
			"operation": "save-quotes",
			"request": map[string]any{
				"items": []map[string]any{{
					"symbol": "VTI",
					"price":  map[string]any{"currency": "USD", "amount": "255.00"},
					"asOf":   "2026-07-05T14:00:00Z",
					"source": "mcp-test",
				}},
				"standingAuth": map[string]any{
					"grantId":        grantID,
					"actorId":        "agent:bookkeeper",
					"idempotencyKey": "mcp-expired-1",
				},
			},
		}),
	)
	expCall, expObj := decodeCallToolResult(t, expiredResps[0])
	if !expCall.IsError || expObj["code"] != "write_not_permitted" || !slices.Contains(mcpReasonCodes(expObj), planning.StandingAuthReasonGrantExpired) {
		t.Fatalf("expired clock save-quotes = (isError=%v, %+v), want grant_expired", expCall.IsError, expObj)
	}
	assertSQLiteDigestAndBytesUnchanged(t, dbPath, beforeL2Digest, beforeL2Bytes, "expired grant denial")

	// -------------------------------------------------------------------------
	// Phase 4: Allowlisted ops succeed within per-class caps over MCP:
	//          ingest-normalized-batch, save-quotes (+ cumulative breach check),
	//          pair-bank-transfers, apply-merchant-rules, advisor-contact proposal commit.
	// -------------------------------------------------------------------------
	// Preview transfer pair first via read-only op so we have exact revisions.
	previewResps := runMCPSession(t, mcpArgs,
		mcpCallJSON(t, 1, "planfi_run_op", map[string]any{
			"operation": "preview-bank-transfer-matches",
			"request":   map[string]any{"startDate": "2026-06-01", "endDate": "2026-06-05"},
		}),
	)
	prevCall, prevObj := decodeCallToolResult(t, previewResps[0])
	if prevCall.IsError {
		t.Fatalf("preview-bank-transfer-matches failed: %+v", prevObj)
	}
	cands := prevObj["result"].(map[string]any)["candidates"].([]any)
	if len(cands) != 1 {
		t.Fatalf("expected 1 transfer candidate, got %d", len(cands))
	}
	c0 := cands[0].(map[string]any)
	debitLeg := c0["debit"].(map[string]any)
	creditLeg := c0["credit"].(map[string]any)

	okResps := runMCPSession(t, mcpArgs,
		// 1. ingest-normalized-batch ($1,200 <= $5,000 single cap)
		mcpCallJSON(t, 1, "planfi_run_op", map[string]any{
			"operation": "ingest-normalized-batch",
			"request": map[string]any{
				"sourceId":    "src-mcp-chk",
				"dryRun":      false,
				"effectiveAt": "2026-06-04",
				"bankTransactions": []map[string]any{{
					"externalRecordId": "mcp-ok-tx-1",
					"targetRef":        "bank:checking",
					"status":           "posted",
					"effectiveDate":    "2026-06-04",
					"amount":           map[string]any{"currency": "USD", "amount": "1200.00"},
					"payee":            "Consulting Deposit",
					"observedAt":       "2026-06-04T12:00:00Z",
				}},
				"standingAuth": map[string]any{
					"grantId":        grantID,
					"actorId":        "agent:bookkeeper",
					"idempotencyKey": "mcp-ok-ingest-1",
				},
			},
		}),
		// 2. save-quotes ($1,800 delta: 100 * ($268 - $250) <= $2,000 single, <= $3,000 cumulative)
		mcpCallJSON(t, 2, "planfi_run_op", map[string]any{
			"operation": "save-quotes",
			"request": map[string]any{
				"items": []map[string]any{{
					"symbol": "VTI",
					"price":  map[string]any{"currency": "USD", "amount": "268.00"},
					"asOf":   "2026-06-05T14:00:00Z",
					"source": "mcp-test",
				}},
				"standingAuth": map[string]any{
					"grantId":        grantID,
					"actorId":        "agent:bookkeeper",
					"idempotencyKey": "mcp-ok-quote-1",
				},
			},
		}),
		// 3. pair-bank-transfers ($0 residual <= $25 single cap)
		mcpCallJSON(t, 3, "planfi_run_op", map[string]any{
			"operation": "pair-bank-transfers",
			"request": map[string]any{
				"pairs": []map[string]any{{
					"transferId": "mcp-xfer-1",
					"debit": map[string]any{
						"destination": debitLeg["destination"],
						"fitId":       debitLeg["fitId"],
						"revision":    debitLeg["revision"],
					},
					"credit": map[string]any{
						"destination": creditLeg["destination"],
						"fitId":       creditLeg["fitId"],
						"revision":    creditLeg["revision"],
					},
				}},
				"standingAuth": map[string]any{
					"grantId":        grantID,
					"actorId":        "agent:bookkeeper",
					"idempotencyKey": "mcp-ok-pair-1",
				},
			},
		}),
		// 4. apply-merchant-rules (empty ruleIds, default uncategorized scope)
		mcpCallJSON(t, 4, "planfi_run_op", map[string]any{
			"operation": "apply-merchant-rules",
			"request": map[string]any{
				"standingAuth": map[string]any{
					"grantId":        grantID,
					"actorId":        "agent:bookkeeper",
					"idempotencyKey": "mcp-ok-mr-1",
				},
			},
		}),
		// 5. stage-change-proposal for advisor-contact (via ProposalStagingStore)
		mcpCallJSON(t, 5, "planfi_run_op", map[string]any{
			"operation": "stage-change-proposal",
			"request": map[string]any{
				"id":          "prop-mcp-adv",
				"title":       "Add household CPA contact",
				"proposedBy":  "agent:bookkeeper",
				"effectiveAt": "2026-06-05",
				"operations": []map[string]any{{
					"op":        "save-advisor-contact",
					"targetRef": map[string]any{"domain": "advisor-contact", "keyParts": []string{"cpa-mcp-1"}},
					"payload": map[string]any{
						"id":         "cpa-mcp-1",
						"name":       "Morgan CPA",
						"role":       "cpa",
						"linkedRefs": []any{},
					},
				}},
			},
		}),
	)
	for idx, label := range []string{"ingest-normalized-batch", "save-quotes", "pair-bank-transfers", "apply-merchant-rules", "stage-change-proposal"} {
		callRes, obj := decodeCallToolResult(t, okResps[idx])
		if callRes.IsError {
			t.Fatalf("allowlisted %s failed: %+v", label, obj)
		}
	}

	// 6. Commit staged advisor-contact proposal with current snapshot digest.
	curDigest, _ := snapshotSQLiteState(t, dbPath)
	commitResps := runMCPSession(t, mcpArgs,
		mcpCallJSON(t, 1, "planfi_run_op", map[string]any{
			"operation": "commit-change-proposal",
			"request": map[string]any{
				"id":               "prop-mcp-adv",
				"expectedRevision": "1",
				"standingAuth": map[string]any{
					"grantId":                grantID,
					"actorId":                "agent:bookkeeper",
					"expectedSnapshotDigest": curDigest,
					"idempotencyKey":         "mcp-ok-adv-commit",
				},
			},
		}),
	)
	commitCall, commitObj := decodeCallToolResult(t, commitResps[0])
	if commitCall.IsError {
		t.Fatalf("commit-change-proposal (advisor-contact) failed: %+v", commitObj)
	}

	// 7. Second save-quotes ($1,500 delta: 100 * ($283 - $268) <= $2,000 single,
	//    but $1,800 + $1,500 = $3,300 > $3,000 cumulative!) MUST roll back completely.
	beforeCumDigest, beforeCumBytes := snapshotSQLiteState(t, dbPath)
	cumBreachResps := runMCPSession(t, mcpArgs,
		mcpCallJSON(t, 1, "planfi_run_op", map[string]any{
			"operation": "save-quotes",
			"request": map[string]any{
				"items": []map[string]any{{
					"symbol": "VTI",
					"price":  map[string]any{"currency": "USD", "amount": "283.00"},
					"asOf":   "2026-06-05T14:30:00Z",
					"source": "mcp-test",
				}},
				"standingAuth": map[string]any{
					"grantId":        grantID,
					"actorId":        "agent:bookkeeper",
					"idempotencyKey": "mcp-quote-cum-breach",
				},
			},
		}),
	)
	cumCall, cumObj := decodeCallToolResult(t, cumBreachResps[0])
	if !cumCall.IsError || cumObj["code"] != "write_not_permitted" || cumObj["decision"] != "requires_explicit_approval" || !slices.Contains(mcpReasonCodes(cumObj), planning.StandingAuthReasonExceedsCumulativeMateriality) {
		t.Fatalf("cumulative breach save-quotes = (isError=%v, %+v), want exceeds_cumulative_materiality", cumCall.IsError, cumObj)
	}
	assertSQLiteDigestAndBytesUnchanged(t, dbPath, beforeCumDigest, beforeCumBytes, "cumulative materiality breach rollback")
}

func TestMCPStandingAuthHostClockDefaultWhenAsOfOmitted(t *testing.T) {
	dbPath, grantID := seedMCPStandingAuthHousehold(t)

	beforeDate := time.Now().UTC().Format(time.DateOnly)
	resps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--standing-auth", "--actor", "agent:bookkeeper"},
		mcpCallJSON(t, 1, "planfi_run_op", map[string]any{
			"operation": "evaluate-authorization",
			"request": map[string]any{
				"grantId":        grantID,
				"actorId":        "agent:bookkeeper",
				"operationClass": "routine_proposal_commit",
			},
		}),
		mcpCallJSON(t, 2, "planfi_run_op", map[string]any{
			"operation": "evaluate-authorization",
			"request": map[string]any{
				"grantId":        grantID,
				"actorId":        "agent:bookkeeper",
				"operationClass": "routine_proposal_commit",
				"asOf":           "2020-01-01",
			},
		}),
	)
	afterDate := time.Now().UTC().Format(time.DateOnly)

	// Without --standing-auth-as-of, cli/mcp.go injects host time.Now().UTC().
	c1, obj1 := decodeCallToolResult(t, resps[0])
	if c1.IsError {
		t.Fatalf("host-clock evaluate-authorization failed: %+v", obj1)
	}
	res1 := obj1["result"].(map[string]any)
	resolvedDate, _ := res1["resolvedAsOf"].(string)
	if resolvedDate != beforeDate && resolvedDate != afterDate {
		t.Fatalf("host-clock resolvedAsOf = %q, want %q or %q", resolvedDate, beforeDate, afterDate)
	}

	// Caller cannot override host-injected clock via request.asOf.
	c2, obj2 := decodeCallToolResult(t, resps[1])
	if c2.IsError {
		t.Fatalf("host-clock override evaluate-authorization failed: %+v", obj2)
	}
	res2 := obj2["result"].(map[string]any)
	if res2["decision"] != "denied" || !slices.Contains(mcpReasonCodes(res2), planning.StandingAuthReasonEvaluationDateOverrideProhibited) {
		t.Fatalf("host-clock override = %+v, want denied + %s", res2, planning.StandingAuthReasonEvaluationDateOverrideProhibited)
	}
}

func TestMCPStandingAuthPreservesDefaultROAndAllowWritesParity(t *testing.T) {
	dbPath, _ := seedMCPStandingAuthHousehold(t)
	beforeDigest, beforeBytes := snapshotSQLiteState(t, dbPath)

	// 1. Default read-only MCP remains unchanged: standingAuthActive:false, allowWrites:false,
	//    write ops hidden by default, save-quotes & record-sync-coverage denied with default message.
	roResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		mcpCallJSON(t, 1, "planfi_ops_catalog", map[string]any{}),
		mcpCallJSON(t, 2, "planfi_run_op", map[string]any{
			"operation": "save-quotes",
			"request": map[string]any{
				"items": []map[string]any{{
					"symbol": "BND",
					"price":  map[string]any{"currency": "USD", "amount": "72.00"},
					"asOf":   "2026-06-05T14:00:00Z",
					"source": "ro-test",
				}},
			},
		}),
		mcpCallJSON(t, 3, "planfi_run_op", map[string]any{
			"operation": "record-sync-coverage",
			"request":   map[string]any{},
		}),
	)
	_, roCat := decodeCallToolResult(t, roResps[0])
	if roCat["allowWrites"] != false || roCat["standingAuthActive"] != false {
		t.Fatalf("default RO catalog flags = %+v", roCat)
	}
	for _, item := range roCat["operations"].([]any) {
		if item.(map[string]any)["householdAccess"] == "write" {
			t.Fatalf("default RO catalog unexpectedly included write op: %+v", item)
		}
	}
	for _, idx := range []int{1, 2} {
		c, obj := decodeCallToolResult(t, roResps[idx])
		if !c.IsError || obj["code"] != "write_not_permitted" || obj["message"] != mcpWriteBlockedMessage {
			t.Fatalf("default RO write denial [%d] = (isError=%v, %+v), want default mcpWriteBlockedMessage", idx, c.IsError, obj)
		}
	}
	assertSQLiteDigestAndBytesUnchanged(t, dbPath, beforeDigest, beforeBytes, "default RO MCP")

	// 2. --allow-writes MCP remains unchanged: standingAuthActive:false, allowWrites:true,
	//    and manual unscoped record-sync-coverage + save-entry succeed without standingAuth.
	rwResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		mcpCallJSON(t, 1, "planfi_ops_catalog", map[string]any{"domain": "sources"}),
		mcpCallJSON(t, 2, "planfi_run_op", map[string]any{
			"operation": "record-sync-coverage",
			"request": map[string]any{
				"sourceId":       "src-mcp-chk",
				"domain":         "transactions",
				"targetRef":      "bank:checking",
				"status":         "complete",
				"coveredFrom":    "2026-05-01",
				"coveredThrough": "2026-05-31",
				"lastSyncedAt":   "2026-05-31T23:00:00Z",
				"effectiveAt":    "2026-05-31",
			},
		}),
	)
	_, rwCat := decodeCallToolResult(t, rwResps[0])
	if rwCat["allowWrites"] != true || rwCat["standingAuthActive"] != false {
		t.Fatalf("--allow-writes catalog flags = %+v", rwCat)
	}
	sawSyncPermitted := false
	for _, item := range rwCat["operations"].([]any) {
		m := item.(map[string]any)
		if m["name"] == "record-sync-coverage" && m["permitted"] == true {
			sawSyncPermitted = true
		}
	}
	if !sawSyncPermitted {
		t.Fatalf("--allow-writes catalog must report record-sync-coverage permitted:true")
	}
	rwSyncCall, rwSyncObj := decodeCallToolResult(t, rwResps[1])
	if rwSyncCall.IsError {
		t.Fatalf("--allow-writes record-sync-coverage failed: %+v", rwSyncObj)
	}
}
