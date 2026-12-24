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
	registerOperationContractSuite("sources", runSourcesOperationContracts)
}

func runSourcesOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// 1. save-data-source
	saved := h.run("save-data-source", h.examples["save-data-source"]).(object)
	if saved["status"] != "active" || saved["revision"] != "1" {
		t.Fatalf("unexpected save-data-source result: %+v", saved)
	}

	// 2. get-data-source
	got := h.run("get-data-source", h.examples["get-data-source"]).(object)
	if got["status"] != "active" || got["revision"] != "1" {
		t.Fatalf("unexpected get-data-source result: %+v", got)
	}

	// 3. list-data-sources
	listed := h.run("list-data-sources", h.examples["list-data-sources"]).([]any)
	if len(listed) != 1 {
		t.Fatalf("unexpected list-data-sources count = %d, want 1", len(listed))
	}

	// 4. record-sync-coverage
	cov := h.run("record-sync-coverage", h.examples["record-sync-coverage"]).(object)
	if cov["status"] != "active" || cov["revision"] != "1" {
		t.Fatalf("unexpected record-sync-coverage result: %+v", cov)
	}

	// 5. ingest-normalized-batch
	ingested := h.run("ingest-normalized-batch", h.examples["ingest-normalized-batch"]).(object)
	if ingested["applied"] != true || ingested["ready"] != true || ingested["appliedCount"] != float64(2) {
		t.Fatalf("unexpected ingest-normalized-batch result: %+v", ingested)
	}

	// 6. assess-source-coverage
	assessed := h.run("assess-source-coverage", h.examples["assess-source-coverage"]).(object)
	if assessed["asOf"] != "2026-06-15" {
		t.Fatalf("unexpected assess-source-coverage result: %+v", assessed)
	}

	// 7. archive-data-source
	archived := h.run("archive-data-source", h.examples["archive-data-source"]).(object)
	if archived["status"] != "tombstoned" || archived["revision"] != "2" {
		t.Fatalf("unexpected archive-data-source result: %+v", archived)
	}
}

func TestSourcesOpsCatalogSchemaAndErrors(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	// 1. Verify catalog counts include sources operations (at least 205 canonical ops via -exclude-deprecated,
	//    and +7 deprecated aliases in full catalog across at least 16 domains).
	var canonicalCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-exclude-deprecated"), &canonicalCatalog); err != nil {
		t.Fatal(err)
	}
	if len(canonicalCatalog) < 205 {
		t.Fatalf("canonical catalog (-exclude-deprecated) len = %d, want >= 205", len(canonicalCatalog))
	}
	domainSet := map[string]bool{}
	for _, op := range canonicalCatalog {
		domainSet[op.Domain] = true
	}
	if len(domainSet) < 16 || !domainSet["sources"] {
		t.Fatalf("canonical catalog domains = %d (%v), want >= 16 including sources", len(domainSet), domainSet)
	}

	var fullCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog"), &fullCatalog); err != nil {
		t.Fatal(err)
	}
	if len(fullCatalog) != len(canonicalCatalog)+7 {
		t.Fatalf("full catalog len = %d, want %d (%d canonical + 7 deprecated aliases)", len(fullCatalog), len(canonicalCatalog)+7, len(canonicalCatalog))
	}

	// 2. Verify all 7 sources operations in exact alphabetical order with read/write/action-dependent householdAccess.
	wantOps := []struct {
		name   string
		access string
	}{
		{"archive-data-source", "write"},
		{"assess-source-coverage", "read"},
		{"get-data-source", "read"},
		{"ingest-normalized-batch", "action-dependent"},
		{"list-data-sources", "read"},
		{"record-sync-coverage", "write"},
		{"save-data-source", "write"},
	}
	var sourcesCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "sources"), &sourcesCatalog); err != nil {
		t.Fatal(err)
	}
	if len(sourcesCatalog) != len(wantOps) {
		t.Fatalf("sources catalog len = %d, want %d: %+v", len(sourcesCatalog), len(wantOps), sourcesCatalog)
	}
	for i, want := range wantOps {
		got := sourcesCatalog[i]
		if got.Name != want.name || got.Domain != "sources" || got.HouseholdAccess != want.access {
			t.Errorf("sources catalog[%d] = %+v, want {Name:%s Domain:sources HouseholdAccess:%s}", i, got, want.name, want.access)
		}
	}

	// 3. Validate Draft 2020-12 full and compact schemas, compact byte ceiling, and published samples.
	loadSchema := func(name string) (*jsonschema.Resolved, *jsonschema.Resolved) {
		t.Helper()
		var contract struct {
			RequestSchema json.RawMessage `json:"requestSchema"`
			ResultSchema  json.RawMessage `json:"resultSchema"`
		}
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", name), &contract); err != nil {
			t.Fatalf("ops schema %s: %v", name, err)
		}
		var compact struct {
			RequestSchema json.RawMessage `json:"requestSchema"`
			ResultSchema  json.RawMessage `json:"resultSchema"`
		}
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "-compact", name), &compact); err != nil {
			t.Fatalf("ops schema -compact %s: %v", name, err)
		}
		var compReq, compRes bytes.Buffer
		if err := json.Compact(&compReq, compact.RequestSchema); err != nil {
			t.Fatalf("compact requestSchema %s: %v", name, err)
		}
		if err := json.Compact(&compRes, compact.ResultSchema); err != nil {
			t.Fatalf("compact resultSchema %s: %v", name, err)
		}
		if total := compReq.Len() + compRes.Len(); total > 25000 {
			t.Fatalf("%s compact schema size = %d bytes (req=%d, res=%d), exceeds 25000 ceiling", name, total, compReq.Len(), compRes.Len())
		}

		var reqS, resS jsonschema.Schema
		if err := json.Unmarshal(contract.RequestSchema, &reqS); err != nil {
			t.Fatalf("parse request schema %s: %v", name, err)
		}
		if err := json.Unmarshal(contract.ResultSchema, &resS); err != nil {
			t.Fatalf("parse result schema %s: %v", name, err)
		}
		reqR, err := reqS.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve request schema %s: %v", name, err)
		}
		resR, err := resS.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve result schema %s: %v", name, err)
		}
		return reqR, resR
	}

	reqSchemas := map[string]*jsonschema.Resolved{}
	for _, op := range wantOps {
		reqR, _ := loadSchema(op.name)
		reqSchemas[op.name] = reqR
		sample := mustCommand(t, cfg, "", "", "ops", "sample", op.name)
		var val any
		if err := json.Unmarshal(sample, &val); err != nil {
			t.Fatalf("parse sample %s: %v", op.name, err)
		}
		if err := reqR.Validate(val); err != nil {
			t.Fatalf("sample %s failed request schema validation: %v", op.name, err)
		}
	}

	// 4. Verify Draft 2020-12 request schema rejects malformed payloads.
	invalidCases := []struct {
		op   string
		body string
	}{
		{"save-data-source", `{"effectiveAt":"2026-06-01","payload":{"id":"INVALID_UPPER","name":"Bad","kind":"aggregator","supportedDomains":["transactions"],"valuationPolicy":"observed"}}`},
		{"save-data-source", `{"effectiveAt":"2026-06-01","payload":{"id":"s1","name":"Bad","kind":"aggregator","supportedDomains":["transactions"],"valuationPolicy":"observed","bindings":[{"targetRef":"bank:checking","externalAccountId":"e1","supportedDomains":["transactions"],"domainAuthority":{"transactions":10}}]}}`},
		{"save-data-source", `{"effectiveAt":"2026-06-01","payload":{"id":"s1","name":"Bad","kind":"aggregator","supportedDomains":["holdings"],"valuationPolicy":"observed","bindings":[{"targetRef":"account:ira","externalAccountId":"e1","bankAccountKind":"deposit","supportedDomains":["holdings"],"domainAuthority":{"holdings":10}}]}}`},
		{"get-data-source", `{"id":"BAD ID"}`},
		{"list-data-sources", `{"domain":"unknown_domain"}`},
		{"archive-data-source", `{"id":"s1","effectiveAt":"2026-06-30"}`},
		{"record-sync-coverage", `{"sourceId":"s1","domain":"transactions","targetRef":"bank:checking","status":"partial_failure","lastSyncedAt":"2026-06-15T12:00:00Z"}`},
		{"record-sync-coverage", `{"sourceId":"s1","domain":"transactions","targetRef":"bank:checking","status":"no_activity","newRecordCount":3,"lastSyncedAt":"2026-06-15T12:00:00Z"}`},
		{"record-sync-coverage", `{"sourceId":"s1","domain":"transactions","targetRef":"bank:checking","status":"complete","coveredFrom":"2026-06-01","lastSyncedAt":"2026-06-15T12:00:00Z"}`},
		{"assess-source-coverage", `{"asOf":"2026-06-15","windowFrom":"2026-06-01"}`},
		{"ingest-normalized-batch", `{"sourceId":"s1","bankTransactions":[{"externalRecordId":"tx-1","targetRef":"bank:checking","status":"posted","effectiveDate":"2026-06-14","amount":{"currency":"USD","amount":"0.00"},"payee":"Zero","observedAt":"2026-06-15T12:00:00Z"}]}`},
		{"ingest-normalized-batch", `{"sourceId":"s1","cardStatements":[{"externalRecordId":"cs-1","targetRef":"bank:checking","statementCloseDate":"2026-06-10","paymentDate":"2026-06-25","statementBalance":{"currency":"USD","amount":"100.00"},"observedAt":"2026-06-15T12:00:00Z"}]}`},
	}
	for _, tc := range invalidCases {
		var val any
		if err := json.Unmarshal([]byte(tc.body), &val); err != nil {
			t.Fatalf("parse invalid case %s: %v", tc.op, err)
		}
		if err := reqSchemas[tc.op].Validate(val); err == nil {
			t.Errorf("request schema for %s unexpectedly accepted invalid payload: %s", tc.op, tc.body)
		}
	}
}

func TestSourcesOpsGoCLIParityDryRunRollbackSecretsAndCloseDrift(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	cfg := cli.Config{}

	dir := t.TempDir()
	goDB := filepath.Join(dir, "go.sqlite")
	cliDB := filepath.Join(dir, "cli.sqlite")

	// Seed identical baseline household state in both SQLite databases (for C7 MonthlyClose drift test too).
	seed := func(dbPath string) {
		h, err := planning.Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("open %s: %v", dbPath, err)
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
		if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(15000_00), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID:        "rent",
			Kind:      planning.Expense,
			Name:      "Rent",
			Amount:    planning.USDFromCents(2000_00),
			Frequency: planning.Monthly,
			StartDate: "2026-05-01",
		}, ""); err != nil {
			t.Fatalf("SaveEntry: %v", err)
		}
		if _, err := h.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(13000_00), ""); err != nil {
			t.Fatalf("ReconcileMonth(2026-05): %v", err)
		}
		if _, err := h.ReconcileMonth(ctx, "2026-06", planning.USDFromCents(11000_00), ""); err != nil {
			t.Fatalf("ReconcileMonth(2026-06): %v", err)
		}
	}
	seed(goDB)
	seed(cliDB)

	normalizeJSON := func(raw []byte) any {
		t.Helper()
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		// Strip wall-clock recordedAt/importedAt timestamps when comparing two separate runs.
		var scrub func(any)
		scrub = func(node any) {
			switch x := node.(type) {
			case map[string]any:
				delete(x, "recordedAt")
				for _, val := range x {
					scrub(val)
				}
			case []any:
				for _, val := range x {
					scrub(val)
				}
			}
		}
		scrub(v)
		return v
	}

	assertParity := func(label string, goVal any, cliRaw []byte) {
		t.Helper()
		goRaw, err := json.Marshal(goVal)
		if err != nil {
			t.Fatalf("%s marshal go: %v", label, err)
		}
		a := normalizeJSON(goRaw)
		b := normalizeJSON(cliRaw)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("%s Go/CLI JSON mismatch!\ngo = %s\ncli= %s", label, goRaw, cliRaw)
		}
	}

	hGo, err := planning.Open(ctx, goDB)
	if err != nil {
		t.Fatalf("open goDB: %v", err)
	}
	defer hGo.Close()

	// 1. save-data-source (create rev 1)
	saveReq1 := planning.SaveDataSourceRequest{
		EffectiveAt:   "2026-06-01",
		ActorEntityID: "alex",
		Payload: planning.DataSource{
			ID:                  "agg-checking",
			Name:                "Synthetic Checking Aggregator",
			Kind:                planning.DataSourceKindAggregator,
			ProviderLabel:       "synthetic-agg",
			SupportedDomains:    []planning.DataSourceDomain{planning.DataSourceDomainBalances, planning.DataSourceDomainTransactions},
			ValuationPolicy:     planning.ValuationPolicyObserved,
			DefaultMaxStaleDays: 7,
			Bindings: []planning.AccountSourceBinding{
				{
					TargetRef:         "bank:checking",
					ExternalAccountID: "ext-chk-100",
					BankAccountKind:   planning.BankAccountKindDeposit,
					BankID:            "synth-bank",
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainBalances, planning.DataSourceDomainTransactions},
					DomainAuthority: map[planning.DataSourceDomain]int{
						planning.DataSourceDomainBalances:     20,
						planning.DataSourceDomainTransactions: 20,
					},
				},
			},
		},
	}
	saveReq1JSON, _ := json.Marshal(saveReq1)
	goDS1, err := hGo.SaveDataSource(ctx, saveReq1)
	if err != nil {
		t.Fatalf("go SaveDataSource(1): %v", err)
	}
	cliDS1Raw := mustCommand(t, cfg, cliDB, string(saveReq1JSON), "ops", "save-data-source")
	assertParity("save-data-source(rev1)", goDS1, cliDS1Raw)

	// 1b. Secret rejection on save-data-source leaves zero mutation.
	secretReq := `{"effectiveAt":"2026-06-02","payload":{"id":"bad-secret-src","name":"Authorization: Bearer synthetic-secret-token-value-123456","kind":"aggregator","supportedDomains":["transactions"],"valuationPolicy":"observed"}}`
	rep, err := command(t, cfg, cliDB, secretReq, "ops", "save-data-source")
	if err == nil || rep.Error == nil || rep.Error.Code != "invalid_input" {
		t.Fatalf("expected invalid_input for credential material on save-data-source, got err=%v rep=%+v", err, rep)
	}

	// 2. save-data-source update (rev 2) + stale revision conflict check.
	saveReq2 := saveReq1
	saveReq2.EffectiveAt = "2026-06-10"
	saveReq2.ExpectedRevision = "1"
	saveReq2.Payload.Name = "Synthetic Checking Aggregator v2"
	saveReq2JSON, _ := json.Marshal(saveReq2)
	goDS2, err := hGo.SaveDataSource(ctx, saveReq2)
	if err != nil {
		t.Fatalf("go SaveDataSource(2): %v", err)
	}
	cliDS2Raw := mustCommand(t, cfg, cliDB, string(saveReq2JSON), "ops", "save-data-source")
	assertParity("save-data-source(rev2)", goDS2, cliDS2Raw)

	// Stale revision 1 must fail with revision_conflict.
	staleRep, staleErr := command(t, cfg, cliDB, string(saveReq2JSON), "ops", "save-data-source")
	if staleErr == nil || staleRep.Error == nil || staleRep.Error.Code != "revision_conflict" {
		t.Fatalf("expected revision_conflict on stale save-data-source, got err=%v rep=%+v", staleErr, staleRep)
	}

	// 3. get-data-source (current and bi-temporal asOf=2026-06-05 -> rev 1).
	for _, getReq := range []planning.GetDataSourceRequest{
		{ID: "agg-checking"},
		{ID: "agg-checking", AsOf: "2026-06-05"},
	} {
		rawReq, _ := json.Marshal(getReq)
		goGot, err := hGo.GetDataSource(ctx, getReq)
		if err != nil {
			t.Fatalf("go GetDataSource(%+v): %v", getReq, err)
		}
		cliGotRaw := mustCommand(t, cfg, cliDB, string(rawReq), "ops", "get-data-source")
		assertParity("get-data-source("+getReq.AsOf+")", goGot, cliGotRaw)
	}

	// 4. list-data-sources
	listReq := planning.ListDataSourcesRequest{
		TargetRef: "bank:checking",
		Domain:    planning.DataSourceDomainTransactions,
		Kind:      planning.DataSourceKindAggregator,
	}
	listReqJSON, _ := json.Marshal(listReq)
	goListed, err := hGo.ListDataSources(ctx, listReq)
	if err != nil {
		t.Fatalf("go ListDataSources: %v", err)
	}
	cliListedRaw := mustCommand(t, cfg, cliDB, string(listReqJSON), "ops", "list-data-sources")
	assertParity("list-data-sources", goListed, cliListedRaw)

	// 5. record-sync-coverage
	covReq := planning.RecordSyncCoverageRequest{
		SourceID:             "agg-checking",
		Domain:               planning.DataSourceDomainTransactions,
		TargetRef:            "bank:checking",
		Status:               planning.SyncCoverageStatusComplete,
		CoveredFrom:          "2026-06-01",
		CoveredThrough:       "2026-06-15",
		LastSyncedAt:         "2026-06-15T12:00:00Z",
		NewRecordCount:       2,
		UnchangedRecordCount: 1,
		EffectiveAt:          "2026-06-15",
		ActorEntityID:        "alex",
	}
	covReqJSON, _ := json.Marshal(covReq)
	goCov, err := hGo.RecordSyncCoverage(ctx, covReq)
	if err != nil {
		t.Fatalf("go RecordSyncCoverage: %v", err)
	}
	cliCovRaw := mustCommand(t, cfg, cliDB, string(covReqJSON), "ops", "record-sync-coverage")
	assertParity("record-sync-coverage", goCov, cliCovRaw)

	// 6. ingest-normalized-batch: dryRun parity (zero mutation under SQLite mode=ro) -> pending -> promoted + balance + coverageUpdate.
	var stateBeforeDry planning.HouseholdState
	if err := json.Unmarshal(mustCommand(t, cfg, cliDB, "{}", "ops", "household-state"), &stateBeforeDry); err != nil {
		t.Fatal(err)
	}
	beforeDryBytes, err := os.ReadFile(cliDB)
	if err != nil {
		t.Fatalf("read cliDB before dryRun: %v", err)
	}
	dryBatchReq := planning.IngestNormalizedBatchRequest{
		SourceID:       "agg-checking",
		DryRun:         true,
		ConflictPolicy: planning.IngestConflictPolicyFailClosed,
		ImportedAt:     "2026-06-15T12:05:00Z",
		EffectiveAt:    "2026-06-15",
		BankTransactions: []planning.NormalizedBankTransaction{
			{
				ExternalRecordID: "tx-pend-1",
				TargetRef:        "bank:checking",
				Status:           planning.SourceRecordStatePending,
				EffectiveDate:    "2026-06-14",
				Amount:           planning.USDFromCents(-10_07),
				Payee:            "Corner Coffee",
				ObservedAt:       "2026-06-15T12:00:00Z",
			},
		},
	}
	dryBatchJSON, _ := json.Marshal(dryBatchReq)
	goDry, err := hGo.IngestNormalizedBatch(ctx, dryBatchReq)
	if err != nil {
		t.Fatalf("go IngestNormalizedBatch(dryRun): %v", err)
	}
	cliDryRaw := mustCommand(t, cfg, cliDB, string(dryBatchJSON), "ops", "ingest-normalized-batch")
	assertParity("ingest-normalized-batch(dryRun)", goDry, cliDryRaw)
	if goDry.Applied || !goDry.DryRun || goDry.AppliedCount != 0 {
		t.Fatalf("unexpected dryRun result: %+v", goDry)
	}
	// Verify direct CLI dryRun ran under SQLite mode=ro with zero file mutations and identical digest.
	afterDryBytes, err := os.ReadFile(cliDB)
	if err != nil {
		t.Fatalf("read cliDB after dryRun: %v", err)
	}
	if !bytes.Equal(beforeDryBytes, afterDryBytes) {
		t.Fatal("direct CLI ingest-normalized-batch(dryRun:true) modified SQLite file bytes")
	}
	var stateAfterDry planning.HouseholdState
	if err := json.Unmarshal(mustCommand(t, cfg, cliDB, "{}", "ops", "household-state"), &stateAfterDry); err != nil {
		t.Fatal(err)
	}
	if stateAfterDry.Digest != stateBeforeDry.Digest || stateAfterDry.SourceRecords.Count != 0 {
		t.Fatalf("dryRun mutated household state: before=%+v after=%+v", stateBeforeDry, stateAfterDry)
	}
	// Direct CLI dryRun:true against a non-existent SQLite file must fail under mode=ro without creating it.
	missingDryDB := filepath.Join(dir, "missing-dryrun.sqlite")
	if _, dryMissingErr := command(t, cfg, missingDryDB, string(dryBatchJSON), "ops", "ingest-normalized-batch"); dryMissingErr == nil {
		t.Fatal("expected direct CLI ingest-normalized-batch(dryRun:true) to fail on missing DB under mode=ro")
	}
	if _, statErr := os.Stat(missingDryDB); !os.IsNotExist(statErr) {
		t.Fatalf("direct CLI ingest-normalized-batch(dryRun:true) created missing SQLite file: statErr=%v", statErr)
	}

	// Commit pending tx, then promote it to posted with exact non-round cents (-$10.07) + bank balance + atomic coverageUpdate.
	pendBatchReq := dryBatchReq
	pendBatchReq.DryRun = false
	pendBatchJSON, _ := json.Marshal(pendBatchReq)
	goPend, err := hGo.IngestNormalizedBatch(ctx, pendBatchReq)
	if err != nil {
		t.Fatalf("go IngestNormalizedBatch(pending): %v", err)
	}
	cliPendRaw := mustCommand(t, cfg, cliDB, string(pendBatchJSON), "ops", "ingest-normalized-batch")
	assertParity("ingest-normalized-batch(pending)", goPend, cliPendRaw)

	promoteBatchReq := planning.IngestNormalizedBatchRequest{
		SourceID:       "agg-checking",
		DryRun:         false,
		ConflictPolicy: planning.IngestConflictPolicyFailClosed,
		ImportedAt:     "2026-06-16T08:00:00Z",
		EffectiveAt:    "2026-06-16",
		BankTransactions: []planning.NormalizedBankTransaction{
			{
				ExternalRecordID:          "tx-post-1",
				TargetRef:                 "bank:checking",
				Status:                    planning.SourceRecordStatePosted,
				ReplacesPendingExternalID: "tx-pend-1",
				EffectiveDate:             "2026-06-15",
				AuthorizedDate:            "2026-06-14",
				Amount:                    planning.USDFromCents(-10_07),
				Payee:                     "Corner Coffee",
				ObservedAt:                "2026-06-16T07:55:00Z",
			},
		},
		BankBalances: []planning.NormalizedBankBalance{
			{
				ExternalRecordID: "bal-2026-06-16",
				TargetRef:        "bank:checking",
				EffectiveDate:    "2026-06-16",
				Balance:          planning.USDFromCents(10989_93),
				ObservedAt:       "2026-06-16T07:55:00Z",
			},
		},
		CoverageUpdate: &planning.RecordSyncCoverageRequest{
			SourceID:       "agg-checking",
			Domain:         planning.DataSourceDomainBalances,
			TargetRef:      "bank:checking",
			Status:         planning.SyncCoverageStatusComplete,
			CoveredFrom:    "2026-06-16",
			CoveredThrough: "2026-06-16",
			LastSyncedAt:   "2026-06-16T08:00:00Z",
			NewRecordCount: 1,
		},
	}
	promoteBatchJSON, _ := json.Marshal(promoteBatchReq)
	goPromoted, err := hGo.IngestNormalizedBatch(ctx, promoteBatchReq)
	if err != nil {
		t.Fatalf("go IngestNormalizedBatch(promote): %v", err)
	}
	cliPromotedRaw := mustCommand(t, cfg, cliDB, string(promoteBatchJSON), "ops", "ingest-normalized-batch")
	assertParity("ingest-normalized-batch(promote)", goPromoted, cliPromotedRaw)

	// 6b. Conflict rollback: mutate already-posted tx-post-1 amount alongside a valid new tx-rollback-victim -> atomic rollback!
	var stateBeforeConflict planning.HouseholdState
	if err := json.Unmarshal(mustCommand(t, cfg, cliDB, "{}", "ops", "household-state"), &stateBeforeConflict); err != nil {
		t.Fatal(err)
	}
	conflictBatchReq := planning.IngestNormalizedBatchRequest{
		SourceID:       "agg-checking",
		DryRun:         false,
		ConflictPolicy: planning.IngestConflictPolicyFailClosed,
		ImportedAt:     "2026-06-17T08:00:00Z",
		EffectiveAt:    "2026-06-17",
		BankTransactions: []planning.NormalizedBankTransaction{
			{
				ExternalRecordID: "tx-rollback-victim",
				TargetRef:        "bank:checking",
				Status:           planning.SourceRecordStatePosted,
				EffectiveDate:    "2026-06-16",
				Amount:           planning.USDFromCents(-19_99),
				Payee:            "Should Roll Back",
				ObservedAt:       "2026-06-17T07:55:00Z",
			},
			{
				ExternalRecordID: "tx-post-1",
				TargetRef:        "bank:checking",
				Status:           planning.SourceRecordStatePosted,
				EffectiveDate:    "2026-06-15",
				Amount:           planning.USDFromCents(-99_99),
				Payee:            "Corner Coffee",
				ObservedAt:       "2026-06-17T07:55:00Z",
			},
		},
	}
	conflictBatchJSON, _ := json.Marshal(conflictBatchReq)
	goConflict, err := hGo.IngestNormalizedBatch(ctx, conflictBatchReq)
	if err != nil {
		t.Fatalf("go IngestNormalizedBatch(conflict): %v", err)
	}
	cliConflictRaw := mustCommand(t, cfg, cliDB, string(conflictBatchJSON), "ops", "ingest-normalized-batch")
	assertParity("ingest-normalized-batch(conflict)", goConflict, cliConflictRaw)
	if goConflict.Ready || goConflict.Applied || goConflict.ConflictCount == 0 {
		t.Fatalf("expected fail-closed conflict rollback result, got %+v", goConflict)
	}
	var stateAfterConflict planning.HouseholdState
	if err := json.Unmarshal(mustCommand(t, cfg, cliDB, "{}", "ops", "household-state"), &stateAfterConflict); err != nil {
		t.Fatal(err)
	}
	if stateAfterConflict.SourceRecords != stateBeforeConflict.SourceRecords || stateAfterConflict.Budget != stateBeforeConflict.Budget {
		t.Fatalf("conflict batch leaked mutations!\nbefore=%+v\nafter =%+v", stateBeforeConflict, stateAfterConflict)
	}

	// 6c. Secret rejection on ingest-normalized-batch leaves zero mutation.
	secretIngest := `{"sourceId":"agg-checking","bankTransactions":[{"externalRecordId":"tx-sec-1","targetRef":"bank:checking","status":"pending","effectiveDate":"2026-06-16","amount":{"currency":"USD","amount":"-5.00"},"payee":"https://user:pass@bridge.example/simplefin","observedAt":"2026-06-17T07:55:00Z"}]}`
	secRep, secErr := command(t, cfg, cliDB, secretIngest, "ops", "ingest-normalized-batch")
	if secErr == nil || secRep.Error == nil || secRep.Error.Code != "invalid_input" {
		t.Fatalf("expected invalid_input for credential URL in ingest-normalized-batch, got err=%v rep=%+v", secErr, secRep)
	}

	// 7. assess-source-coverage parity
	includeUnbound := true
	assessReq := planning.AssessSourceCoverageRequest{
		AsOf:                  "2026-06-16",
		EvaluatedAt:           "2026-06-16T12:00:00Z",
		WindowFrom:            "2026-06-01",
		WindowThrough:         "2026-06-15",
		SourceIDs:             []string{"agg-checking"},
		TargetRefs:            []planning.SourceTargetRef{"bank:checking"},
		Domains:               []planning.DataSourceDomain{planning.DataSourceDomainBalances, planning.DataSourceDomainTransactions},
		IncludeUnboundTargets: &includeUnbound,
	}
	assessReqJSON, _ := json.Marshal(assessReq)
	goAssess, err := hGo.AssessSourceCoverage(ctx, assessReq)
	if err != nil {
		t.Fatalf("go AssessSourceCoverage: %v", err)
	}
	cliAssessRaw := mustCommand(t, cfg, cliDB, string(assessReqJSON), "ops", "assess-source-coverage")
	assertParity("assess-source-coverage", goAssess, cliAssessRaw)

	// 8. C7 MonthlyClose drift isolation: reconcile bank:checking for 2026-06, close 2026-06 via CLI,
	//    then mutate DataSource, SyncCoverage, and pending SourceRecord in July.
	//    Verify monthly-close-status for 2026-06 reports changedSinceClose == false and zero changedDomainsSinceClose.
	mustCommand(t, cfg, cliDB, `{"destination":"checking","date":"2026-06-30","opening":{"date":"2026-06-01","amount":{"currency":"USD","amount":"11000.00"}},"bankClose":{"currency":"USD","amount":"10989.93"}}`, "ops", "finish-bank-reconciliation")
	mustCommand(t, cfg, cliDB, `{"month":"2026-06","asOf":"2026-07-02","actorEntityId":"alex"}`, "ops", "close-month")

	// Mutate DataSource (rev 3), SyncCoverage (July), and pending July SourceRecord via CLI ops.
	saveReq3 := saveReq2
	saveReq3.EffectiveAt = "2026-07-05"
	saveReq3.ExpectedRevision = "2"
	saveReq3.Payload.Notes = "Post-close July metadata update"
	saveReq3JSON, _ := json.Marshal(saveReq3)
	mustCommand(t, cfg, cliDB, string(saveReq3JSON), "ops", "save-data-source")

	mustCommand(t, cfg, cliDB, `{"sourceId":"agg-checking","domain":"transactions","targetRef":"bank:checking","status":"no_activity","coveredFrom":"2026-07-01","coveredThrough":"2026-07-05","lastSyncedAt":"2026-07-05T12:00:00Z","newRecordCount":0,"effectiveAt":"2026-07-05"}`, "ops", "record-sync-coverage")
	mustCommand(t, cfg, cliDB, `{"sourceId":"agg-checking","importedAt":"2026-07-05T12:05:00Z","effectiveAt":"2026-07-05","bankTransactions":[{"externalRecordId":"tx-july-pend-1","targetRef":"bank:checking","status":"pending","effectiveDate":"2026-07-05","amount":{"currency":"USD","amount":"-15.25"},"payee":"July Coffee","observedAt":"2026-07-05T12:00:00Z"}]}`, "ops", "ingest-normalized-batch")

	var closeStatus planning.MonthlyCloseStatusResult
	if err := json.Unmarshal(mustCommand(t, cfg, cliDB, `{"month":"2026-06","asOf":"2026-07-06"}`, "ops", "monthly-close-status"), &closeStatus); err != nil {
		t.Fatal(err)
	}
	if closeStatus.Status != planning.MonthlyCloseStatusClosed {
		t.Fatalf("monthly-close-status = %q, want closed", closeStatus.Status)
	}
	if closeStatus.ChangedSinceClose || len(closeStatus.ChangedDomainsSinceClose) != 0 {
		t.Fatalf("C7 MonthlyClose drift isolation violated by A1 sources ops! changedSinceClose=%v domains=%v", closeStatus.ChangedSinceClose, closeStatus.ChangedDomainsSinceClose)
	}

	// 9. archive-data-source parity + list-data-sources(includeArchived:true)
	// Advance goDB to rev 3 first to match cliDB before archiving.
	if _, err := hGo.SaveDataSource(ctx, saveReq3); err != nil {
		t.Fatalf("go SaveDataSource(3): %v", err)
	}
	archiveReq := planning.ArchiveDataSourceRequest{
		ID:               "agg-checking",
		EffectiveAt:      "2026-07-10",
		ExpectedRevision: "3",
		ActorEntityID:    "alex",
	}
	archiveReqJSON, _ := json.Marshal(archiveReq)
	goArch, err := hGo.ArchiveDataSource(ctx, archiveReq)
	if err != nil {
		t.Fatalf("go ArchiveDataSource: %v", err)
	}
	cliArchRaw := mustCommand(t, cfg, cliDB, string(archiveReqJSON), "ops", "archive-data-source")
	assertParity("archive-data-source", goArch, cliArchRaw)

	// Active list should now be empty; includeArchived should return tombstoned rev 4.
	var activeAfterArchive []planning.VersionedEnvelope[planning.DataSource]
	if err := json.Unmarshal(mustCommand(t, cfg, cliDB, `{}`, "ops", "list-data-sources"), &activeAfterArchive); err != nil {
		t.Fatal(err)
	}
	if len(activeAfterArchive) != 0 {
		t.Fatalf("active list-data-sources after archive len = %d, want 0", len(activeAfterArchive))
	}
	goIncArch, err := hGo.ListDataSources(ctx, planning.ListDataSourcesRequest{IncludeArchived: true})
	if err != nil {
		t.Fatalf("go ListDataSources(includeArchived): %v", err)
	}
	cliIncArchRaw := mustCommand(t, cfg, cliDB, `{"includeArchived":true}`, "ops", "list-data-sources")
	assertParity("list-data-sources(includeArchived)", goIncArch, cliIncArchRaw)
	if len(goIncArch) != 1 || goIncArch[0].Status != planning.EnvelopeStatusTombstoned || goIncArch[0].Revision != "4" {
		t.Fatalf("unexpected includeArchived result: %+v", goIncArch)
	}
}

func TestSourcesOpsSDKCodegenDomainAndUsage(t *testing.T) {
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "unopened.sqlite")

	// Verify TypeScript and Python generation for domain sources and all ops without touching DB.
	var tsOut bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"--db", db, "ops", "typescript", "-domain", "sources"}, nil, &tsOut); err != nil {
		t.Fatalf("ops typescript -domain sources: %v", err)
	}
	for _, op := range []string{
		"archive-data-source",
		"assess-source-coverage",
		"get-data-source",
		"ingest-normalized-batch",
		"list-data-sources",
		"record-sync-coverage",
		"save-data-source",
	} {
		if !strings.Contains(tsOut.String(), `"`+op+`"`) {
			t.Errorf("typescript -domain sources missing %q", op)
		}
	}

	var pyOut bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"--db", db, "ops", "python", "-domain", "sources"}, nil, &pyOut); err != nil {
		t.Fatalf("ops python -domain sources: %v", err)
	}
	for _, op := range []string{
		"archive-data-source",
		"assess-source-coverage",
		"get-data-source",
		"ingest-normalized-batch",
		"list-data-sources",
		"record-sync-coverage",
		"save-data-source",
	} {
		if !strings.Contains(pyOut.String(), `"`+op+`"`) {
			t.Errorf("python -domain sources missing %q", op)
		}
	}
}
