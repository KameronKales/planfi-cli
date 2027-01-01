package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/internal/mcp"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestMCPStandingAuthStdioEndToEndIntegration(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "e2e-mcp-standing-auth.sqlite")

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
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
	if _, err := h.SaveDataSource(ctx, planning.SaveDataSourceRequest{
		EffectiveAt: "2026-05-01",
		Payload: planning.DataSource{
			ID:               "src-e2e-chk",
			Name:             "E2E Checking Feed",
			Kind:             planning.DataSourceKindAggregator,
			SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
			ValuationPolicy:  planning.ValuationPolicyObserved,
			Bindings: []planning.AccountSourceBinding{{
				TargetRef:         "bank:checking",
				BankAccountKind:   "deposit",
				ExternalAccountID: "ext-e2e-chk",
				SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
				DomainAuthority:   map[planning.DataSourceDomain]int{planning.DataSourceDomainTransactions: 10},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveDataSource: %v", err)
	}
	vtiPrice, err := planning.ParseUnitPrice("250.00")
	if err != nil {
		t.Fatalf("ParseUnitPrice: %v", err)
	}
	vtiCost := planning.USDFromCents(20000_00)
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "taxable-e2e",
			Name:        "Taxable E2E",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-05-31",
			Balance:     planning.KnownBalance(planning.USDFromCents(26000_00)),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", Value: planning.USDFromCents(1000_00), AssetClass: planning.RebalancingHoldingsAssetClassKindCash},
				{
					Name:       "VTI",
					Symbol:     "VTI",
					Value:      planning.USDFromCents(25000_00),
					AssetClass: planning.RebalancingHoldingsAssetClassKindUsEquity,
					CostBasis:  &vtiCost,
					Lot:        &planning.BrokerageLot{ID: "lot-vti-e2e", Acquired: "2025-01-10", Shares: 100},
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
		t.Fatalf("SaveQuotesBatch: %v", err)
	}
	singleCap := planning.USDFromCents(2000_00)
	cumCap := planning.USDFromCents(3000_00)
	if _, err := h.SaveStandingAuthorization(ctx, planning.SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload: planning.StandingAuthorization{
			ID:               "grant-e2e-mcp",
			Title:            "E2E MCP Bookkeeper",
			AuthorizedActors: []string{"agent:bookkeeper"},
			Limits: map[planning.StandingAuthorizationClass]planning.StandingAuthorizationClassLimit{
				planning.StandingAuthClassQuoteUpdate:        {Single: &singleCap, Cumulative: &cumCap},
				planning.StandingAuthClassStatementIngestion: {Single: &singleCap, Cumulative: &cumCap},
			},
			CumulativePeriod:  planning.StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-06-30",
			ProhibitedActions: planning.StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		},
	}); err != nil {
		t.Fatalf("SaveStandingAuthorization: %v", err)
	}
	beforeState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	beforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes: %v", err)
	}

	t.Setenv("PLANFI_DB", dbPath)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- cli.Run(serveCtx, []string{
			"mcp",
			"--standing-auth",
			"--actor", "agent:bookkeeper",
			"--standing-auth-as-of", "2026-06-05T15:00:00Z",
		}, inR, outW)
		_ = outW.Close()
	}()

	reader := bufio.NewReader(outR)
	sendAndRecv := func(frame string) mcp.Response {
		t.Helper()
		if _, err := io.WriteString(inW, frame+"\n"); err != nil {
			t.Fatalf("write frame: %v", err)
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		var resp mcp.Response
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("non-JSON-RPC line %q: %v", line, err)
		}
		if resp.JSONRPC != mcp.JSONRPCVersion {
			t.Fatalf("unexpected jsonrpc %q", resp.JSONRPC)
		}
		return resp
	}

	// 1. Initialize + catalog verifies record-sync-coverage permitted:false.
	_ = sendAndRecv(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if _, err := io.WriteString(inW, "{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n"); err != nil {
		t.Fatalf("write notification: %v", err)
	}
	catResp := sendAndRecv(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"sources"}}}`)
	catBytes, _ := json.Marshal(catResp.Result)
	if !strings.Contains(string(catBytes), `"standingAuthActive":true`) || !strings.Contains(string(catBytes), `"name":"record-sync-coverage"`) {
		t.Fatalf("unexpected sources catalog response: %s", catBytes)
	}
	var catCall mcp.CallToolResult
	if err := json.Unmarshal(catBytes, &catCall); err != nil {
		t.Fatalf("unmarshal catalog result: %v", err)
	}
	catMap := catCall.StructuredContent.(map[string]any)
	for _, rawOp := range catMap["operations"].([]any) {
		m := rawOp.(map[string]any)
		if m["name"] == "record-sync-coverage" && m["permitted"] != false {
			t.Fatalf("expected record-sync-coverage permitted:false, got %+v", m)
		}
		if m["name"] == "ingest-normalized-batch" && m["permitted"] != true {
			t.Fatalf("expected ingest-normalized-batch permitted:true, got %+v", m)
		}
	}

	// 2. Denied Layer 1 (record-sync-coverage) and denied Layer 2 (coverageUpdate,
	//    actor spoof, single-op materiality breach) leave SQLite bytes untouched.
	denySync := sendAndRecv(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"record-sync-coverage","request":{"sourceId":"src-e2e-chk","domain":"transactions","targetRef":"bank:checking","status":"complete","coveredFrom":"2026-05-01","coveredThrough":"2026-05-31","lastSyncedAt":"2026-05-31T23:00:00Z","effectiveAt":"2026-05-31"}}}}`)
	denySyncBytes, _ := json.Marshal(denySync.Result)
	if !strings.Contains(string(denySyncBytes), `"isError":true`) || !strings.Contains(string(denySyncBytes), `"code":"write_not_permitted"`) || !strings.Contains(string(denySyncBytes), `prohibited_evidence_minting`) {
		t.Fatalf("expected Layer 1 record-sync-coverage denial, got %s", denySyncBytes)
	}

	denyCov := sendAndRecv(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"src-e2e-chk","dryRun":false,"coverageUpdate":{"sourceId":"src-e2e-chk","domain":"transactions","targetRef":"bank:checking","status":"complete","coveredFrom":"2026-05-01","coveredThrough":"2026-05-31","lastSyncedAt":"2026-05-31T23:00:00Z","effectiveAt":"2026-05-31"},"standingAuth":{"grantId":"grant-e2e-mcp","actorId":"agent:bookkeeper","idempotencyKey":"e2e-cov-deny"}}}}}`)
	denyCovBytes, _ := json.Marshal(denyCov.Result)
	if !strings.Contains(string(denyCovBytes), `"isError":true`) || !strings.Contains(string(denyCovBytes), `"code":"write_not_permitted"`) || !strings.Contains(string(denyCovBytes), `prohibited_evidence_minting`) {
		t.Fatalf("expected Layer 2 coverageUpdate denial, got %s", denyCovBytes)
	}

	denyBreach := sendAndRecv(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-quotes","request":{"items":[{"symbol":"VTI","price":{"currency":"USD","amount":"275.00"},"asOf":"2026-06-05T14:00:00Z","source":"e2e"}],"standingAuth":{"grantId":"grant-e2e-mcp","actorId":"agent:bookkeeper","idempotencyKey":"e2e-breach"}}}}}`)
	denyBreachBytes, _ := json.Marshal(denyBreach.Result)
	if !strings.Contains(string(denyBreachBytes), `"isError":true`) || !strings.Contains(string(denyBreachBytes), `exceeds_single_op_materiality`) {
		t.Fatalf("expected Layer 2 materiality breach denial, got %s", denyBreachBytes)
	}

	// Confirm zero DB mutations across all 3 denials before allowing a valid write.
	midBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes: %v", err)
	}
	if !bytes.Equal(beforeBytes, midBytes) {
		t.Fatal("SQLite bytes changed during denied standing-auth MCP calls")
	}
	hMid, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("open read-only: %v", err)
	}
	midState, err := hMid.StateSummary(ctx)
	_ = hMid.Close()
	if err != nil || midState.Digest != beforeState.Digest {
		t.Fatalf("StateSummary changed during denials: got %q (err=%v), want %q", midState.Digest, err, beforeState.Digest)
	}

	// 3. Allowlisted save-quotes within single cap ($1,025.00 <= $2,000.00) succeeds & persists!
	okQuote := sendAndRecv(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-quotes","request":{"items":[{"symbol":"VTI","price":{"currency":"USD","amount":"260.25"},"asOf":"2026-06-05T14:00:00Z","source":"e2e"}],"standingAuth":{"grantId":"grant-e2e-mcp","actorId":"agent:bookkeeper","idempotencyKey":"e2e-ok-quote"}}}}}`)
	okQuoteBytes, _ := json.Marshal(okQuote.Result)
	if !strings.Contains(string(okQuoteBytes), `"isError":false`) || !strings.Contains(string(okQuoteBytes), `"260.25"`) {
		t.Fatalf("expected allowlisted save-quotes success, got %s", okQuoteBytes)
	}

	// Clean EOF shutdown.
	_ = inW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("mcp standing-auth server returned error on EOF: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("mcp standing-auth server did not exit on EOF")
	}

	// Verify persisted quote survived cleanly.
	hAfter, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("open read-only after shutdown: %v", err)
	}
	afterState, err := hAfter.StateSummary(ctx)
	_ = hAfter.Close()
	if err != nil {
		t.Fatalf("StateSummary after write: %v", err)
	}
	if afterState.Digest == beforeState.Digest {
		t.Fatal("expected StateSummary digest to advance after allowlisted standing-auth write")
	}
}
