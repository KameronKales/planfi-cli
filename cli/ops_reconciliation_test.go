package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("reconciliation", runReconciliationOperationContracts)
}

func runReconciliationOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// Seed synthetic household state so all 3 published reconciliation samples
	// execute cleanly and validate against Draft 2020-12 request/result schemas.
	h.run("save-household-entity", object{
		"effectiveAt": "2026-05-01",
		"payload": object{
			"id":          "alex",
			"kind":        "person",
			"displayName": "Alex Rivera",
		},
	})
	h.run("set-opening-cash", object{
		"date":   "2026-05-01",
		"amount": object{"currency": "USD", "amount": "15000.00"},
	})
	h.run("reconcile-month", object{
		"month":  "2026-06",
		"actual": object{"currency": "USD", "amount": "15000.00"},
	})

	// 1. assess-financial-completeness (read-only)
	comp := h.run("assess-financial-completeness", h.examples["assess-financial-completeness"]).(object)
	if comp["asOf"] != "2026-07-02" {
		t.Fatalf("unexpected assess-financial-completeness result: %+v", comp)
	}

	// 2. preview-household-reconciliation (read-only dry-run)
	preview := h.run("preview-household-reconciliation", h.examples["preview-household-reconciliation"]).(object)
	if preview["dryRun"] != true || preview["applied"] != false {
		t.Fatalf("unexpected preview-household-reconciliation result: %+v", preview)
	}

	// 3. reconcile-household (atomic write)
	applied := h.run("reconcile-household", h.examples["reconcile-household"]).(object)
	if applied["dryRun"] != false || applied["applied"] != true {
		t.Fatalf("unexpected reconcile-household result: %+v", applied)
	}
}

func seedReconciliationTestHousehold(t *testing.T, dbPath string) {
	t.Helper()
	ctx := context.Background()
	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer h.Close()

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-05-01",
		Payload: planning.HouseholdEntity{
			ID:          "alex",
			Kind:        planning.HouseholdEntityPerson,
			DisplayName: "Alex Rivera",
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(20000_00), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(20000_00), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-05): %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-06", planning.USDFromCents(20000_00), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-06): %v", err)
	}

	// Import checking & savings bank statements with an opposite-sign transfer pair
	// and an uncategorized merchant purchase so reconciliation exercises pairing,
	// merchant rules, and C6 financial exception sync.
	csvMap := &planning.BankCSVMapping{
		DateColumn:      "Date",
		DateFormat:      "YYYY-MM-DD",
		PayeeColumn:     "Merchant",
		AmountColumn:    "Amount",
		ReferenceColumn: "Reference",
		Currency:        "USD",
	}
	checkingCSV := "Date,Merchant,Amount,Reference\r\n2026-06-05,Internal Savings Transfer,-500.00,chk-xfer-1\r\n2026-06-10,Corner Coffee Roasters,-12.50,chk-coffee-1\r\n"
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		BankID:      "110",
		AccountID:   "0001",
		Destination: "checking",
		CSVMapping:  csvMap,
		Statement:   checkingCSV,
	}); err != nil {
		t.Fatalf("ImportBankStatement(checking): %v", err)
	}

	savingsCSV := "Date,Merchant,Amount,Reference\r\n2026-06-06,Internal Checking Transfer,500.00,sav-xfer-1\r\n"
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		BankID:      "110",
		AccountID:   "0002",
		Destination: "savings",
		CSVMapping:  csvMap,
		Statement:   savingsCSV,
	}); err != nil {
		t.Fatalf("ImportBankStatement(savings): %v", err)
	}

	if _, err := h.SaveMerchantRule(ctx, planning.MerchantRule{
		ID:            "rule-coffee",
		Destination:   "checking",
		PayeeContains: "Corner Coffee",
		Category:      "dining",
	}); err != nil {
		t.Fatalf("SaveMerchantRule: %v", err)
	}

	// Register an A1 DataSource bound to checking so checking has explicit coverage
	// while savings has missing coverage (creating a real C6 financial exception).
	if _, err := h.SaveDataSource(ctx, planning.SaveDataSourceRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.DataSource{
			ID:                  "synth-checking-feed",
			Name:                "Synthetic Checking Feed",
			Kind:                planning.DataSourceKindStatementFile,
			ProviderLabel:       "synthetic-bank",
			SupportedDomains:    []planning.DataSourceDomain{planning.DataSourceDomainBalances, planning.DataSourceDomainTransactions, planning.DataSourceDomainStatements},
			ValuationPolicy:     planning.ValuationPolicyObserved,
			DefaultMaxStaleDays: 7,
			Bindings: []planning.AccountSourceBinding{
				{
					TargetRef:         "bank:checking",
					ExternalAccountID: "ext-chk-001",
					BankAccountKind:   planning.BankAccountKindDeposit,
					BankID:            "synth-bank",
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainBalances, planning.DataSourceDomainTransactions, planning.DataSourceDomainStatements},
					DomainAuthority: map[planning.DataSourceDomain]int{
						planning.DataSourceDomainBalances:     10,
						planning.DataSourceDomainTransactions: 10,
						planning.DataSourceDomainStatements:   10,
					},
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveDataSource: %v", err)
	}
	for _, dom := range []planning.DataSourceDomain{
		planning.DataSourceDomainBalances,
		planning.DataSourceDomainTransactions,
		planning.DataSourceDomainStatements,
	} {
		if _, err := h.RecordSyncCoverage(ctx, planning.RecordSyncCoverageRequest{
			SourceID:       "synth-checking-feed",
			Domain:         dom,
			TargetRef:      "bank:checking",
			Status:         planning.SyncCoverageStatusComplete,
			CoveredFrom:    "2026-06-01",
			CoveredThrough: "2026-06-30",
			LastSyncedAt:   "2026-07-01T12:00:00Z",
			NewRecordCount: 2,
			EffectiveAt:    "2026-07-01",
		}); err != nil {
			t.Fatalf("RecordSyncCoverage(%s): %v", dom, err)
		}
	}
}

func TestReconciliationOpsCatalogSchemasWireAndAdditiveContracts(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	// 1. Verify catalog counts (249 canonical ops via -exclude-deprecated + 7 deprecated aliases = 256 total ops across 20 domains, 7 ops in close domain).
	var canonicalCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-exclude-deprecated"), &canonicalCatalog); err != nil {
		t.Fatal(err)
	}
	if len(canonicalCatalog) != 261 {
		t.Fatalf("canonical catalog (-exclude-deprecated) len = %d, want 261", len(canonicalCatalog))
	}
	var fullCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog"), &fullCatalog); err != nil {
		t.Fatal(err)
	}
	if len(fullCatalog) != 268 {
		t.Fatalf("full catalog len = %d, want 268 (261 canonical + 7 deprecated aliases)", len(fullCatalog))
	}

	var closeCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "close"), &closeCatalog); err != nil {
		t.Fatal(err)
	}
	wantClose := []struct {
		name   string
		access string
	}{
		{"archive-close-policy", "write"},
		{"assess-financial-completeness", "read"},
		{"close-month", "write"},
		{"get-close-policy", "read"},
		{"household-deadlines", "read"},
		{"monthly-close-status", "read"},
		{"monthly-close-summary", "read"},
		{"net-worth-bridge", "read"},
		{"preview-household-reconciliation", "read"},
		{"preview-restatement", "read"},
		{"reconcile-household", "write"},
		{"restate-month", "write"},
		{"run-autonomous-cycle", "action-dependent"},
		{"save-close-policy", "write"},
	}
	if len(closeCatalog) != len(wantClose) {
		t.Fatalf("close catalog len = %d, want %d: %+v", len(closeCatalog), len(wantClose), closeCatalog)
	}
	for i, want := range wantClose {
		if closeCatalog[i].Name != want.name || closeCatalog[i].Domain != "close" || closeCatalog[i].HouseholdAccess != want.access {
			t.Errorf("close[%d] = %+v, want {%s close %s}", i, closeCatalog[i], want.name, want.access)
		}
	}

	// 2. Load Draft 2020-12 schemas for the 3 reconciliation ops plus close/governance additive schemas.
	loadSchema := func(name string) (*jsonschema.Resolved, *jsonschema.Resolved) {
		t.Helper()
		var spec struct {
			RequestSchema jsonschema.Schema `json:"requestSchema"`
			ResultSchema  jsonschema.Schema `json:"resultSchema"`
		}
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", name), &spec); err != nil {
			t.Fatalf("ops schema %s: %v", name, err)
		}
		mustCommand(t, cfg, "", "", "ops", "schema", "-compact", name)
		reqS, err := spec.RequestSchema.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve %s requestSchema: %v", name, err)
		}
		resS, err := spec.ResultSchema.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve %s resultSchema: %v", name, err)
		}
		return reqS, resS
	}

	reconOps := []string{
		"assess-financial-completeness",
		"preview-household-reconciliation",
		"reconcile-household",
	}
	reqSchemas := map[string]*jsonschema.Resolved{}
	resSchemas := map[string]*jsonschema.Resolved{}
	for _, op := range append([]string{}, append(reconOps, "monthly-close-status", "close-month", "save-exception-state", "get-exception-state", "list-exception-states")...) {
		reqSchemas[op], resSchemas[op] = loadSchema(op)
	}

	for _, op := range reconOps {
		rawSample := mustCommand(t, cfg, "", "", "ops", "sample", op)
		for _, forbidden := range []string{"/Users/", "/home/", `C:\Users\`, "@gmail.com", "https://", "http://"} {
			if strings.Contains(string(rawSample), forbidden) {
				t.Errorf("sample %q contains forbidden pattern %q: %s", op, forbidden, string(rawSample))
			}
		}
		var sampleVal any
		if err := json.Unmarshal(rawSample, &sampleVal); err != nil {
			t.Fatalf("unmarshal sample %q: %v", op, err)
		}
		if err := reqSchemas[op].Validate(sampleVal); err != nil {
			t.Fatalf("requestSchema(%s) rejected published sample: %v", op, err)
		}
	}

	// 3. Schema-level rejection of malformed requests across the 3 reconciliation ops.
	badSchemaCases := []struct {
		op   string
		body string
	}{
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01"},"asOf":"2026-07-02"}`},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"bad-date"}`},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","domains":["bogus_domain"]}`},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","targets":["badref"]}`},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","maxTransferDayDelta":31}`},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","maxPayrollContributionDays":-1}`},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","maxTransferFee":{"currency":"USD","amount":"-1.00"}}`},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","quoteMaxAgeDays":91}`},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","unknownField":true}`},
		{"preview-household-reconciliation", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","applyMerchantRules":"yes"}`},
		{"preview-household-reconciliation", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","actorEntityId":""}`},
		{"reconcile-household", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","syncExceptions":"true"}`},
		{"reconcile-household", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","unknownField":1}`},
	}
	for _, tc := range badSchemaCases {
		var val any
		if err := json.Unmarshal([]byte(tc.body), &val); err != nil {
			t.Fatalf("bad JSON %s: %v", tc.body, err)
		}
		if err := reqSchemas[tc.op].Validate(val); err == nil {
			t.Errorf("%s requestSchema unexpectedly accepted %s", tc.op, tc.body)
		}
	}

	// 4. Additive C6 ExceptionState.financial schema validation (legacy + new + negative rules).
	legacyExc := map[string]any{
		"effectiveAt": "2026-06-01",
		"payload": map[string]any{
			"fingerprint": "mandate:cash_reserve:warn",
			"status":      "acknowledged",
			"note":        "Legacy non-financial exception still validates.",
		},
	}
	if err := reqSchemas["save-exception-state"].Validate(legacyExc); err != nil {
		t.Fatalf("save-exception-state rejected legacy non-financial payload: %v", err)
	}
	finExcValid := map[string]any{
		"effectiveAt": "2026-07-02",
		"payload": map[string]any{
			"fingerprint": "recon:unreconciled_balance:2026-06-01_2026-06-30:bank_checking-0123456789ab",
			"status":      "resolved",
			"financial": map[string]any{
				"category":        "unreconciled_balance",
				"domain":          "checking_savings",
				"severity":        "blocking",
				"closeBlocking":   true,
				"financialImpact": map[string]any{"currency": "USD", "amount": "25.50"},
				"period":          map[string]any{"from": "2026-06-01", "through": "2026-06-30"},
				"affectedTargets": []any{"bank:checking"},
				"evidenceSummary": "Observed statement balance differed from ledger by $25.50.",
				"sourceRule":      "reconcile-household",
				"autoResolved":    true,
				"resolvedReason":  "Target checking is now complete_reconciled.",
			},
		},
	}
	if err := reqSchemas["save-exception-state"].Validate(finExcValid); err != nil {
		t.Fatalf("save-exception-state rejected valid FinancialExceptionDetail payload: %v", err)
	}
	// Missing resolvedReason when autoResolved=true must fail schema validation.
	finExcMissingReason := map[string]any{
		"effectiveAt": "2026-07-02",
		"payload": map[string]any{
			"fingerprint": "recon:unreconciled_balance:2026-06-01_2026-06-30:bank_checking-0123456789ab",
			"status":      "resolved",
			"financial": map[string]any{
				"category":        "unreconciled_balance",
				"domain":          "checking_savings",
				"severity":        "blocking",
				"closeBlocking":   true,
				"period":          map[string]any{"from": "2026-06-01", "through": "2026-06-30"},
				"affectedTargets": []any{"bank:checking"},
				"evidenceSummary": "Observed statement balance differed.",
				"sourceRule":      "reconcile-household",
				"autoResolved":    true,
			},
		},
	}
	if err := reqSchemas["save-exception-state"].Validate(finExcMissingReason); err == nil {
		t.Errorf("save-exception-state unexpectedly accepted autoResolved=true without resolvedReason")
	}
	// autoResolved=true when status != resolved must fail schema validation.
	finExcOpenAutoResolved := map[string]any{
		"effectiveAt": "2026-07-02",
		"payload": map[string]any{
			"fingerprint": "recon:unreconciled_balance:2026-06-01_2026-06-30:bank_checking-0123456789ab",
			"status":      "open",
			"financial": map[string]any{
				"category":        "unreconciled_balance",
				"domain":          "checking_savings",
				"severity":        "blocking",
				"closeBlocking":   true,
				"period":          map[string]any{"from": "2026-06-01", "through": "2026-06-30"},
				"affectedTargets": []any{"bank:checking"},
				"evidenceSummary": "Observed statement balance differed.",
				"sourceRule":      "reconcile-household",
				"autoResolved":    true,
				"resolvedReason":  "Cannot be autoResolved while open.",
			},
		},
	}
	if err := reqSchemas["save-exception-state"].Validate(finExcOpenAutoResolved); err == nil {
		t.Errorf("save-exception-state unexpectedly accepted autoResolved=true with status=open")
	}

	// 5. Seed synthetic household and verify end-to-end live execution, Draft 2020-12
	//    validation, zero-mutation preview, idempotent reconcile-household, Go/CLI JSON
	//    parity, and additive C7 6-gate vs 7-gate MonthlyClose validation.
	db := filepath.Join(t.TempDir(), "reconciliation-ops.sqlite")
	seedReconciliationTestHousehold(t, db)
	ctx := context.Background()

	validateLive := func(op, reqJSON string) json.RawMessage {
		t.Helper()
		var reqVal any
		if err := json.Unmarshal([]byte(reqJSON), &reqVal); err != nil {
			t.Fatalf("%s req JSON: %v", op, err)
		}
		if err := reqSchemas[op].Validate(reqVal); err != nil {
			t.Fatalf("%s requestSchema rejected valid request: %v", op, err)
		}
		raw := mustCommand(t, cfg, db, reqJSON, "ops", op)
		var resVal any
		if err := json.Unmarshal(raw, &resVal); err != nil {
			t.Fatalf("%s res JSON: %v", op, err)
		}
		if err := resSchemas[op].Validate(resVal); err != nil {
			t.Fatalf("%s resultSchema rejected live response: %v\nresponse=%s", op, err, string(raw))
		}
		return raw
	}

	beforeBytes, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	hBefore, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	beforeState, err := hBefore.StateSummary(ctx)
	_ = hBefore.Close()
	if err != nil {
		t.Fatal(err)
	}

	// 5a. assess-financial-completeness live + Go/CLI parity.
	compReqJSON := `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","quoteMaxAgeDays":7}`
	compRaw := validateLive("assess-financial-completeness", compReqJSON)
	var compReq planning.FinancialCompletenessRequest
	if err := json.Unmarshal([]byte(compReqJSON), &compReq); err != nil {
		t.Fatal(err)
	}
	hRO1, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	goComp, err := hRO1.AssessFinancialCompleteness(ctx, compReq)
	_ = hRO1.Close()
	if err != nil {
		t.Fatalf("Go AssessFinancialCompleteness: %v", err)
	}
	assertCloseJSONParity(t, "assess-financial-completeness", compRaw, goComp)

	// 5b. preview-household-reconciliation live + Go/CLI parity + zero DB mutation.
	reconReqJSON := `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","applyMerchantRules":true,"applyTransferPairing":true,"syncExceptions":true,"actorEntityId":"alex"}`
	previewRaw := validateLive("preview-household-reconciliation", reconReqJSON)
	var previewRes planning.HouseholdReconciliationResult
	if err := json.Unmarshal(previewRaw, &previewRes); err != nil {
		t.Fatal(err)
	}
	if !previewRes.DryRun || previewRes.Applied {
		t.Fatalf("preview dryRun=%v applied=%v, want true/false", previewRes.DryRun, previewRes.Applied)
	}
	if len(previewRes.BankTransfersPaired) != 1 || previewRes.MerchantRulesApplied != 1 || previewRes.ExceptionsOpened == 0 {
		t.Fatalf("preview expected 1 paired transfer, 1 merchant rule, and >=1 opened exception, got paired=%d rules=%d opened=%d",
			len(previewRes.BankTransfersPaired), previewRes.MerchantRulesApplied, previewRes.ExceptionsOpened)
	}

	var reconReq planning.HouseholdReconciliationRequest
	if err := json.Unmarshal([]byte(reconReqJSON), &reconReq); err != nil {
		t.Fatal(err)
	}
	hRO2, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	goPreview, err := hRO2.PreviewHouseholdReconciliation(ctx, reconReq)
	_ = hRO2.Close()
	if err != nil {
		t.Fatalf("Go PreviewHouseholdReconciliation: %v", err)
	}
	assertCloseJSONParity(t, "preview-household-reconciliation", previewRaw, goPreview)

	afterPreviewBytes, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeBytes, afterPreviewBytes) {
		t.Fatal("read-only assess-financial-completeness / preview-household-reconciliation mutated SQLite file")
	}

	// 5c. reconcile-household live apply + idempotency + C6 exception round-trip.
	applyRaw := validateLive("reconcile-household", reconReqJSON)
	var applyRes planning.HouseholdReconciliationResult
	if err := json.Unmarshal(applyRaw, &applyRes); err != nil {
		t.Fatal(err)
	}
	if applyRes.DryRun || !applyRes.Applied {
		t.Fatalf("reconcile-household dryRun=%v applied=%v, want false/true", applyRes.DryRun, applyRes.Applied)
	}
	if len(applyRes.BankTransfersPaired) != 1 || applyRes.MerchantRulesApplied != 1 || applyRes.ExceptionsOpened == 0 {
		t.Fatalf("reconcile-household unexpected counts: paired=%d rules=%d opened=%d",
			len(applyRes.BankTransfersPaired), applyRes.MerchantRulesApplied, applyRes.ExceptionsOpened)
	}

	// Verify synced C6 ExceptionState with FinancialExceptionDetail validates under governance schemas.
	listedExcRaw := validateLive("list-exception-states", `{"prefix":"recon:"}`)
	var listedExc []planning.VersionedEnvelope[planning.ExceptionState]
	if err := json.Unmarshal(listedExcRaw, &listedExc); err != nil {
		t.Fatal(err)
	}
	if len(listedExc) == 0 || listedExc[0].Payload.Financial == nil {
		t.Fatalf("expected >=1 recon:* ExceptionState with Financial payload, got %+v", listedExc)
	}

	// Repeat reconcile-household must be strictly idempotent (zero writes, identical OverallDigest).
	hAfterFirst, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	stateAfterFirst, err := hAfterFirst.StateSummary(ctx)
	_ = hAfterFirst.Close()
	if err != nil {
		t.Fatal(err)
	}
	if stateAfterFirst.Digest == beforeState.Digest {
		t.Fatal("expected reconcile-household to mutate state digest on first pass")
	}

	repeatRaw := validateLive("reconcile-household", reconReqJSON)
	var repeatRes planning.HouseholdReconciliationResult
	if err := json.Unmarshal(repeatRaw, &repeatRes); err != nil {
		t.Fatal(err)
	}
	if repeatRes.ExceptionsOpened != 0 || repeatRes.ExceptionsUpdated != 0 || repeatRes.MerchantRulesApplied != 0 || len(repeatRes.BankTransfersPaired) != 0 {
		t.Fatalf("repeat reconcile-household was not idempotent: %+v", repeatRes)
	}
	hAfterSecond, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	stateAfterSecond, err := hAfterSecond.StateSummary(ctx)
	_ = hAfterSecond.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(stateAfterFirst, stateAfterSecond) {
		t.Fatalf("repeat reconcile-household mutated HouseholdState!\nfirst =%+v\nsecond=%+v", stateAfterFirst, stateAfterSecond)
	}

	// 5d. Verify additive C7 monthly-close-status & close-month schemas validate BOTH
	//     legacy 6-gate responses and opt-in 7-gate responses with completenessSummary.
	legacyCloseRaw := validateLive("monthly-close-status", `{"month":"2026-06","asOf":"2026-07-02"}`)
	var legacyClose planning.MonthlyCloseStatusResult
	if err := json.Unmarshal(legacyCloseRaw, &legacyClose); err != nil {
		t.Fatal(err)
	}
	if len(legacyClose.Gates) != planning.MonthlyCloseGateCount || legacyClose.CompletenessSummary != nil {
		t.Fatalf("legacy monthly-close-status gates=%d summary=%+v, want 6/nil", len(legacyClose.Gates), legacyClose.CompletenessSummary)
	}

	sevenGateRaw := validateLive("monthly-close-status", `{"month":"2026-06","asOf":"2026-07-02","includeCompleteness":true,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"completenessExcludedTargets":["bank:savings"],"completenessExcludedDomains":["loans"]}`)
	var sevenGate planning.MonthlyCloseStatusResult
	if err := json.Unmarshal(sevenGateRaw, &sevenGate); err != nil {
		t.Fatal(err)
	}
	if len(sevenGate.Gates) != planning.MonthlyCloseGateCountWithCompleteness ||
		sevenGate.Gates[6].Code != planning.MonthlyCloseGateFinancialCompleteness ||
		sevenGate.CompletenessSummary == nil {
		t.Fatalf("7-gate monthly-close-status unexpected: gates=%d last=%+v summary=%+v",
			len(sevenGate.Gates), sevenGate.Gates[len(sevenGate.Gates)-1], sevenGate.CompletenessSummary)
	}

	// Verify 7-gate close-month persists completenessSummary and validates cleanly
	// against Draft 2020-12 on a clean budget-only household.
	close7DB := filepath.Join(t.TempDir(), "close-7gate.sqlite")
	mustCommand(t, cfg, close7DB, `{"effectiveAt":"2026-05-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}`, "ops", "save-household-entity")
	mustCommand(t, cfg, close7DB, `{"date":"2026-05-01","amount":{"currency":"USD","amount":"15000.00"}}`, "ops", "set-opening-cash")
	mustCommand(t, cfg, close7DB, `{"month":"2026-06","actual":{"currency":"USD","amount":"15000.00"}}`, "ops", "reconcile-month")
	close7ReqJSON := `{"month":"2026-06","asOf":"2026-07-02","includeCompleteness":true,"requireFinancialCompleteness":true,"actorEntityId":"alex"}`
	var close7ReqVal any
	if err := json.Unmarshal([]byte(close7ReqJSON), &close7ReqVal); err != nil {
		t.Fatal(err)
	}
	if err := reqSchemas["close-month"].Validate(close7ReqVal); err != nil {
		t.Fatalf("close-month requestSchema rejected 7-gate request: %v", err)
	}
	close7Raw := mustCommand(t, cfg, close7DB, close7ReqJSON, "ops", "close-month")
	var close7Val any
	if err := json.Unmarshal(close7Raw, &close7Val); err != nil {
		t.Fatal(err)
	}
	if err := resSchemas["close-month"].Validate(close7Val); err != nil {
		t.Fatalf("close-month resultSchema rejected 7-gate response: %v\n%s", err, string(close7Raw))
	}
	var close7Env planning.VersionedEnvelope[planning.MonthlyClose]
	if err := json.Unmarshal(close7Raw, &close7Env); err != nil {
		t.Fatal(err)
	}
	if len(close7Env.Payload.Gates) != planning.MonthlyCloseGateCountWithCompleteness ||
		close7Env.Payload.Gates[6].Code != planning.MonthlyCloseGateFinancialCompleteness ||
		close7Env.Payload.CompletenessSummary == nil {
		t.Fatalf("7-gate close-month payload unexpected: gates=%d summary=%+v", len(close7Env.Payload.Gates), close7Env.Payload.CompletenessSummary)
	}

	// 6. Negative-input live CLI RFC 6901 pointer tests across all 3 reconciliation ops.
	invalidLiveCases := []struct {
		op      string
		body    string
		code    string
		pointer string
	}{
		{"assess-financial-completeness", `{"period":{"from":"2026-06-30","through":"2026-06-01"},"asOf":"2026-07-02"}`, "invalid_input", "/period/through"},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-02-30"}`, "invalid_input", "/asOf"},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","domains":["invalid"]}`, "invalid_input", "/domains/0"},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","targets":["badref"]}`, "invalid_input", "/targets/0"},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","maxTransferDayDelta":31}`, "invalid_input", "/maxTransferDayDelta"},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","maxPayrollContributionDays":31}`, "invalid_input", "/maxPayrollContributionDays"},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","maxTransferFee":{"currency":"USD","amount":"-5.00"}}`, "invalid_input", "/maxTransferFee"},
		{"assess-financial-completeness", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","quoteMaxAgeDays":91}`, "invalid_input", "/quoteMaxAgeDays"},
		{"preview-household-reconciliation", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","actorEntityId":"missing-entity"}`, "invalid_input", "/actorEntityId"},
		{"reconcile-household", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","actorEntityId":"missing-entity"}`, "invalid_input", "/actorEntityId"},
		{"reconcile-household", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","sourceDocId":"missing-doc"}`, "invalid_input", "/sourceDocId"},
	}
	for _, tc := range invalidLiveCases {
		env, err := command(t, cfg, db, tc.body, "ops", tc.op)
		if err == nil || env.Error == nil || env.Error.Code != tc.code {
			t.Errorf("%s(%s): got env=%+v err=%v, want code=%s", tc.op, tc.body, env, err, tc.code)
			continue
		}
		if tc.pointer != "" && env.Error.Pointer != tc.pointer {
			t.Errorf("%s(%s): got pointer=%q, want %q (msg=%s)", tc.op, tc.body, env.Error.Pointer, tc.pointer, env.Error.Message)
		}
	}

	// 7. Read ops open via OpenReadOnly and never auto-create a missing SQLite DB file.
	missingDB := filepath.Join(t.TempDir(), "never-created-recon.sqlite")
	for _, op := range []string{"assess-financial-completeness", "preview-household-reconciliation"} {
		if _, err := command(t, cfg, missingDB, `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02"}`, "ops", op); err == nil {
			t.Fatalf("%s on missing DB unexpectedly succeeded", op)
		}
		if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
			t.Fatalf("%s created missing SQLite file %s", op, missingDB)
		}
	}
}
