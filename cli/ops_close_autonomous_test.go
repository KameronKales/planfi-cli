package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("close-autonomous", runCloseAutonomousOperationContracts)
}

func runCloseAutonomousOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// 1. save-close-policy (creates singleton revision 1)
	saved := h.run("save-close-policy", h.examples["save-close-policy"]).(object)
	if saved["status"] != "active" || saved["revision"] != "1" || saved["effectiveAt"] != "2026-06-01" {
		t.Fatalf("unexpected save-close-policy result: %+v", saved)
	}

	// 2. get-close-policy (bi-temporal read)
	got := h.run("get-close-policy", h.examples["get-close-policy"]).(object)
	if got["status"] != "active" || got["revision"] != "1" {
		t.Fatalf("unexpected get-close-policy result: %+v", got)
	}

	// 3. archive-close-policy (tombstones revision 1 -> revision 2)
	archived := h.run("archive-close-policy", h.examples["archive-close-policy"]).(object)
	if archived["status"] != "tombstoned" || archived["revision"] != "2" {
		t.Fatalf("unexpected archive-close-policy result: %+v", archived)
	}

	// 4. preview-restatement & restate-month (seed 2026-04 closed rev 1, post late fee, preview & restate rev 2).
	h.run("save-household-entity", object{
		"effectiveAt": "2026-01-01",
		"payload": object{
			"id":          "entity-alex",
			"kind":        "person",
			"displayName": "Alex Rivera",
		},
	})
	h.run("set-opening-cash", object{
		"date":   "2026-04-01",
		"amount": object{"currency": "USD", "amount": "60000.00"},
	})
	bm := h.run("reconcile-month", object{
		"month":  "2026-04",
		"actual": object{"currency": "USD", "amount": "60000.00"},
	}).(object)
	h.run("close-month", object{
		"month": "2026-04",
		"asOf":  "2026-05-02",
	})
	// Post late -$40.00 adjustment on 2026-04-28 via budget reconciliation update.
	rec := bm["reconciliation"].(object)
	h.run("reconcile-month", object{
		"month":    "2026-04",
		"actual":   object{"currency": "USD", "amount": "59960.00"},
		"revision": rec["revision"],
	})

	preview := h.run("preview-restatement", h.examples["preview-restatement"]).(object)
	if preview["month"] != "2026-04" || preview["needsRestatement"] != true || preview["canRestate"] != true {
		t.Fatalf("unexpected preview-restatement result: %+v", preview)
	}
	restated := h.run("restate-month", h.examples["restate-month"]).(object)
	targetEnv := restated["target"].(object)
	if restated["month"] != "2026-04" || targetEnv["revision"] != "2" {
		t.Fatalf("unexpected restate-month result: %+v", restated)
	}
}

func loadAutonomousOpSchemas(t *testing.T, cfg cli.Config, op string) (*jsonschema.Resolved, *jsonschema.Resolved) {
	t.Helper()
	var contract struct {
		RequestSchema json.RawMessage `json:"requestSchema"`
		ResultSchema  json.RawMessage `json:"resultSchema"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", op), &contract); err != nil {
		t.Fatalf("ops schema %s: %v", op, err)
	}
	mustCommand(t, cfg, "", "", "ops", "schema", "-compact", op)

	var reqS, resS jsonschema.Schema
	if err := json.Unmarshal(contract.RequestSchema, &reqS); err != nil {
		t.Fatalf("%s requestSchema unmarshal: %v", op, err)
	}
	if err := json.Unmarshal(contract.ResultSchema, &resS); err != nil {
		t.Fatalf("%s resultSchema unmarshal: %v", op, err)
	}
	reqResolved, err := reqS.Resolve(nil)
	if err != nil {
		t.Fatalf("%s requestSchema resolve: %v", op, err)
	}
	resResolved, err := resS.Resolve(nil)
	if err != nil {
		t.Fatalf("%s resultSchema resolve: %v", op, err)
	}
	return reqResolved, resResolved
}

func TestClosePolicyCLIOpsSchemasRegistryAndParity(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "close-policy-cli.sqlite")
	ctx := context.Background()

	// 1. Validate Draft 2020-12 schemas and reject malformed ClosePolicy requests
	//    (including any materiality limit field forbidden by ADR-0007 INV-0007-05).
	saveReqS, saveResS := loadAutonomousOpSchemas(t, cfg, "save-close-policy")
	getReqS, getResS := loadAutonomousOpSchemas(t, cfg, "get-close-policy")
	archReqS, archResS := loadAutonomousOpSchemas(t, cfg, "archive-close-policy")

	badSavePayloads := []string{
		`{"effectiveAt":"2026-06-01","payload":{"reportingTimezone":"America/New_York","earliestEligibleDay":0,"targetCloseDay":5,"escalationDay":10}}`,
		`{"effectiveAt":"2026-06-01","payload":{"reportingTimezone":"America/New_York","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":29}}`,
		`{"effectiveAt":"2026-06-01","payload":{"reportingTimezone":"America/New_York","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"restatementSingleMaterialityLimit":{"currency":"USD","amount":"50.00"}}}`,
		`{"effectiveAt":"2026-06-01","payload":{"reportingTimezone":"America/New_York","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"quoteMaxAgeDays":91}}`,
	}
	for _, raw := range badSavePayloads {
		var val any
		if err := json.Unmarshal([]byte(raw), &val); err != nil {
			t.Fatalf("bad JSON %s: %v", raw, err)
		}
		if err := saveReqS.Validate(val); err == nil {
			t.Errorf("save-close-policy requestSchema unexpectedly accepted %s", raw)
		}
	}

	// 2. Read-only get-close-policy must not auto-create a missing SQLite file.
	missingDB := filepath.Join(t.TempDir(), "missing-close-policy.sqlite")
	if _, err := command(t, cfg, missingDB, `{}`, "ops", "get-close-policy"); err == nil {
		t.Fatal("get-close-policy on missing DB unexpectedly succeeded")
	}
	if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
		t.Fatalf("get-close-policy created missing DB file %s", missingDB)
	}

	// 3. Create (defaulted boolean/int fields), read active & bi-temporal, update, stale revision, archive.
	createReq := `{"effectiveAt":"2026-05-01","payload":{"reportingTimezone":"America/New_York","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10}}`
	var createAny any
	_ = json.Unmarshal([]byte(createReq), &createAny)
	if err := saveReqS.Validate(createAny); err != nil {
		t.Fatalf("createReq failed requestSchema: %v", err)
	}
	createRaw := mustCommand(t, cfg, db, createReq, "ops", "save-close-policy")
	var createResAny any
	_ = json.Unmarshal(createRaw, &createResAny)
	if err := saveResS.Validate(createResAny); err != nil {
		t.Fatalf("save-close-policy response failed resultSchema: %v\n%s", err, createRaw)
	}
	var savedEnv planning.VersionedEnvelope[planning.ClosePolicy]
	if err := json.Unmarshal(createRaw, &savedEnv); err != nil {
		t.Fatal(err)
	}
	if savedEnv.Revision != "1" || savedEnv.Payload.ReportingTimezone != "America/New_York" ||
		!savedEnv.Payload.RequireFinancialCompleteness || !savedEnv.Payload.AllowAuthorizedExceptions || savedEnv.Payload.QuoteMaxAgeDays != 7 {
		t.Fatalf("unexpected saved close policy defaults: %+v", savedEnv)
	}

	// get-close-policy active & Go/CLI JSON parity.
	var getReqAny any
	_ = json.Unmarshal([]byte(`{}`), &getReqAny)
	if err := getReqS.Validate(getReqAny); err != nil {
		t.Fatalf("get-close-policy empty request failed schema: %v", err)
	}
	getRaw := mustCommand(t, cfg, db, `{}`, "ops", "get-close-policy")
	var getResAny any
	_ = json.Unmarshal(getRaw, &getResAny)
	if err := getResS.Validate(getResAny); err != nil {
		t.Fatalf("get-close-policy response failed resultSchema: %v", err)
	}
	hRead, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	goPolicy, err := hRead.GetClosePolicy(ctx, planning.GetClosePolicyRequest{})
	_ = hRead.Close()
	if err != nil {
		t.Fatalf("Go GetClosePolicy: %v", err)
	}
	assertCloseJSONParity(t, "get-close-policy", getRaw, goPolicy)

	// Update to revision 2 + stale revision conflict check.
	updateReq := `{"effectiveAt":"2026-06-01","expectedRevision":"1","payload":{"reportingTimezone":"America/Chicago","earliestEligibleDay":3,"targetCloseDay":6,"escalationDay":12,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":false,"quoteMaxAgeDays":5}}`
	updRaw := mustCommand(t, cfg, db, updateReq, "ops", "save-close-policy")
	var updEnv planning.VersionedEnvelope[planning.ClosePolicy]
	if err := json.Unmarshal(updRaw, &updEnv); err != nil {
		t.Fatal(err)
	}
	if updEnv.Revision != "2" || updEnv.Payload.ReportingTimezone != "America/Chicago" {
		t.Fatalf("unexpected updated close policy: %+v", updEnv)
	}
	staleEnv, staleErr := command(t, cfg, db, updateReq, "ops", "save-close-policy")
	if !errors.Is(staleErr, planning.ErrRevisionConflict) || staleEnv.Error == nil || staleEnv.Error.Code != "revision_conflict" {
		t.Fatalf("stale save-close-policy = env:%+v err:%v, want revision_conflict", staleEnv, staleErr)
	}

	// Bi-temporal get-close-policy asOf 2026-05-15 returns Rev 1 (America/New_York).
	bitempRaw := mustCommand(t, cfg, db, `{"asOf":"2026-05-15"}`, "ops", "get-close-policy")
	var bitempEnv planning.VersionedEnvelope[planning.ClosePolicy]
	if err := json.Unmarshal(bitempRaw, &bitempEnv); err != nil {
		t.Fatal(err)
	}
	if bitempEnv.Revision != "1" || bitempEnv.Payload.ReportingTimezone != "America/New_York" {
		t.Fatalf("bi-temporal get-close-policy = %+v, want rev 1 America/New_York", bitempEnv)
	}

	// Scoped CLI denies save-close-policy and archive-close-policy with prohibited_self_escalation.
	for _, tc := range []struct {
		op   string
		body string
	}{
		{"save-close-policy", updateReq},
		{"archive-close-policy", `{"effectiveAt":"2026-06-30","expectedRevision":"2"}`},
	} {
		deniedEnv, deniedErr := command(
			t,
			cfg,
			db,
			tc.body,
			"--standing-auth-actor", "agent:closer",
			"--standing-auth-as-of", "2026-06-15",
			"ops", tc.op,
		)
		if deniedErr == nil || deniedEnv.Error == nil || deniedEnv.Error.Code != "write_not_permitted" || !strings.Contains(deniedEnv.Error.Message, planning.StandingAuthReasonProhibitedSelfEscalation) {
			t.Fatalf("scoped %s = env:%+v err:%v, want write_not_permitted + %s", tc.op, deniedEnv, deniedErr, planning.StandingAuthReasonProhibitedSelfEscalation)
		}
	}

	// Archive at revision 2 -> revision 3 tombstoned.
	archReq := `{"effectiveAt":"2026-06-30","expectedRevision":"2"}`
	var archReqAny any
	_ = json.Unmarshal([]byte(archReq), &archReqAny)
	if err := archReqS.Validate(archReqAny); err != nil {
		t.Fatalf("archReq failed schema: %v", err)
	}
	archRaw := mustCommand(t, cfg, db, archReq, "ops", "archive-close-policy")
	var archResAny any
	_ = json.Unmarshal(archRaw, &archResAny)
	if err := archResS.Validate(archResAny); err != nil {
		t.Fatalf("archive-close-policy response failed resultSchema: %v", err)
	}
	var archEnv planning.VersionedEnvelope[planning.ClosePolicy]
	if err := json.Unmarshal(archRaw, &archEnv); err != nil {
		t.Fatal(err)
	}
	if archEnv.Revision != "3" || archEnv.Status != planning.EnvelopeStatusTombstoned {
		t.Fatalf("unexpected archived close policy: %+v", archEnv)
	}

	// Active get-close-policy returns not_found after archive.
	notFoundEnv, notFoundErr := command(t, cfg, db, `{}`, "ops", "get-close-policy")
	if !errors.Is(notFoundErr, planning.ErrNotFound) || notFoundEnv.Error == nil || notFoundEnv.Error.Code != "not_found" {
		t.Fatalf("get-close-policy after archive = env:%+v err:%v, want not_found", notFoundEnv, notFoundErr)
	}
}

func TestCloseAutonomousCaseF1CLIEndToEndAndSchemas(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "case-f1-cli.sqlite")
	ctx := context.Background()

	// Seed Case F1 household ($12,345.67 checking + $87,654.33 brokerage - $1,234.56 card = $98,765.44)
	// via Go API into SQLite, then exercise monthly-close-status and close-month via CLI!
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-01-01",
		Payload:     planning.HouseholdEntity{ID: "entity-alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(12345_67), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(12345_67), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		BankID:      "100",
		AccountID:   "chk-001",
		Destination: "checking",
		CSVMapping: &planning.BankCSVMapping{
			Currency:        "USD",
			DateFormat:      "YYYY-MM-DD",
			DateColumn:      "Date",
			PayeeColumn:     "Payee",
			AmountColumn:    "Amount",
			ReferenceColumn: "Ref",
		},
		Statement: "Date,Payee,Amount,Ref\n2026-05-15,Payroll Deposit,12345.67,PAY-202605\n",
	}); err != nil {
		t.Fatal(err)
	}
	chkClose := planning.USDFromCents(12345_67)
	if _, err := h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{
		Destination: "checking",
		Date:        "2026-05-31",
		Opening:     &planning.DatedCash{Date: "2026-05-01", Amount: planning.USDFromCents(0)},
		BankClose:   &chkClose,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
		ID:         "visa",
		Name:       "Primary Visa",
		ClosingDay: 25,
		PaymentDay: 20,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveCardStatement(ctx, planning.SaveCardStatementRequest{
		CardID:       "visa",
		PaymentMonth: "2026-06",
		Amount:       planning.USDFromCents(1234_56),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		BankID:      "200",
		AccountID:   "visa-001",
		Destination: "visa",
		CSVMapping: &planning.BankCSVMapping{
			AccountType:     "credit-card",
			Currency:        "USD",
			DateFormat:      "YYYY-MM-DD",
			DateColumn:      "Date",
			PayeeColumn:     "Payee",
			AmountColumn:    "Amount",
			ReferenceColumn: "Ref",
		},
		Statement: "Date,Payee,Amount,Ref\n2026-05-20,Grocery Market,-1234.56,VISA-202605\n",
	}); err != nil {
		t.Fatal(err)
	}
	visaClose := planning.USDFromCents(-1234_56)
	if _, err := h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{
		Destination: "visa",
		Date:        "2026-05-31",
		Opening:     &planning.DatedCash{Date: "2026-05-01", Amount: planning.USDFromCents(0)},
		BankClose:   &visaClose,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "brok-1",
			Name:        "Primary Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-05-31",
			Balance:     planning.KnownBalance(planning.USDFromCents(87654_33)),
			Holdings: []planning.InvestmentHolding{{
				Name:       "Settlement Cash",
				Value:      planning.USDFromCents(87654_33),
				AssetClass: planning.RebalancingHoldingsAssetClassKindCash,
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveDataSource(ctx, planning.SaveDataSourceRequest{
		EffectiveAt: "2026-05-01",
		Payload: planning.DataSource{
			ID:               "src-f1",
			Name:             "F1 All Feed",
			Kind:             planning.DataSourceKindAggregator,
			SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainTransactions, planning.DataSourceDomainHoldings},
			ValuationPolicy:  planning.ValuationPolicyObserved,
			Bindings: []planning.AccountSourceBinding{
				{TargetRef: "bank:checking", BankAccountKind: "deposit", ExternalAccountID: "chk", SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainTransactions}, DomainAuthority: map[planning.DataSourceDomain]int{planning.DataSourceDomainTransactions: 10}},
				{TargetRef: "card:visa", ExternalAccountID: "visa", SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainTransactions}, DomainAuthority: map[planning.DataSourceDomain]int{planning.DataSourceDomainTransactions: 10}},
				{TargetRef: "account:brok-1", ExternalAccountID: "brok", SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainHoldings}, DomainAuthority: map[planning.DataSourceDomain]int{planning.DataSourceDomainHoldings: 10}},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	for _, cov := range []planning.RecordSyncCoverageRequest{
		{SourceID: "src-f1", Domain: planning.DataSourceDomainTransactions, TargetRef: "bank:checking", Status: planning.SyncCoverageStatusComplete, CoveredFrom: "2026-05-01", CoveredThrough: "2026-05-31", LastSyncedAt: "2026-05-31T23:00:00Z", EffectiveAt: "2026-05-31"},
		{SourceID: "src-f1", Domain: planning.DataSourceDomainTransactions, TargetRef: "card:visa", Status: planning.SyncCoverageStatusComplete, CoveredFrom: "2026-05-01", CoveredThrough: "2026-05-31", LastSyncedAt: "2026-05-31T23:00:00Z", EffectiveAt: "2026-05-31"},
		{SourceID: "src-f1", Domain: planning.DataSourceDomainHoldings, TargetRef: "account:brok-1", Status: planning.SyncCoverageStatusComplete, CoveredFrom: "2026-05-01", CoveredThrough: "2026-05-31", LastSyncedAt: "2026-05-31T23:00:00Z", EffectiveAt: "2026-05-31"},
	} {
		if _, err := h.RecordSyncCoverage(ctx, cov); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.SaveStandingAuthorization(ctx, planning.SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload: planning.StandingAuthorization{
			ID:               "grant-cli-f1",
			Title:            "CLI Case F1 Close Grant",
			AuthorizedActors: []string{"agent:closer"},
			Limits: map[planning.StandingAuthorizationClass]planning.StandingAuthorizationClassLimit{
				planning.StandingAuthClassMonthlyClose: {},
			},
			CumulativePeriod:  planning.StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-06-30",
			ProhibitedActions: planning.StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveClosePolicy(ctx, time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC), planning.SaveClosePolicyRequest{
		EffectiveAt: "2026-05-01",
		Payload: planning.ClosePolicy{
			ReportingTimezone:            "America/New_York",
			EarliestEligibleDay:          2,
			TargetCloseDay:               5,
			EscalationDay:                10,
			RequireFinancialCompleteness: true,
			AllowAuthorizedExceptions:    true,
			QuoteMaxAgeDays:              7,
		},
	}); err != nil {
		t.Fatal(err)
	}
	_ = h.Close()

	statusReqS, statusResS := loadAutonomousOpSchemas(t, cfg, "monthly-close-status")
	closeReqS, closeResS := loadAutonomousOpSchemas(t, cfg, "close-month")

	// 1. 2026-06-02T01:30:00Z -> America/New_York = 2026-06-01 -> not_yet_eligible.
	earlyReq := `{"month":"2026-05","asOfInstant":"2026-06-02T01:30:00Z","applyClosePolicy":true}`
	var reqAny any
	_ = json.Unmarshal([]byte(earlyReq), &reqAny)
	if err := statusReqS.Validate(reqAny); err != nil {
		t.Fatalf("early monthly-close-status req schema: %v", err)
	}
	earlyRaw := mustCommand(t, cfg, db, earlyReq, "ops", "monthly-close-status")
	var earlyResAny any
	_ = json.Unmarshal(earlyRaw, &earlyResAny)
	if err := statusResS.Validate(earlyResAny); err != nil {
		t.Fatalf("early monthly-close-status res schema: %v\n%s", err, earlyRaw)
	}
	var earlyStatus planning.MonthlyCloseStatusResult
	_ = json.Unmarshal(earlyRaw, &earlyStatus)
	if earlyStatus.ResolvedAsOf != "2026-06-01" || earlyStatus.SLOStatus != planning.MonthlyCloseSLOStatusNotYetEligible || earlyStatus.CanClose {
		t.Fatalf("CLI early status = (%s, %s, canClose=%t)", earlyStatus.ResolvedAsOf, earlyStatus.SLOStatus, earlyStatus.CanClose)
	}

	// Scoped CLI close-month at 2026-06-02T01:30:00Z is blocked on earliestEligibleDate.
	earlyCloseReq := `{"month":"2026-05","idempotent":true,"standingAuth":{"grantId":"grant-cli-f1","actorId":"agent:closer","idempotencyKey":"cli-f1-early"}}`
	var closeReqAny any
	_ = json.Unmarshal([]byte(earlyCloseReq), &closeReqAny)
	if err := closeReqS.Validate(closeReqAny); err != nil {
		t.Fatalf("close-month standingAuth req schema: %v", err)
	}
	earlyCloseEnv, earlyCloseErr := command(
		t, cfg, db, earlyCloseReq,
		"--standing-auth-actor", "agent:closer",
		"--standing-auth-as-of", "2026-06-02T01:30:00Z",
		"ops", "close-month",
	)
	if earlyCloseErr == nil || earlyCloseEnv.Error == nil || earlyCloseEnv.Error.Code != "invalid_input" || earlyCloseEnv.Error.Pointer != "/asOf" {
		t.Fatalf("CLI early close-month = env:%+v err:%v, want invalid_input at /asOf", earlyCloseEnv, earlyCloseErr)
	}

	// 2. 2026-06-02T04:00:00Z -> America/New_York = 2026-06-02 -> closes Rev 1 at exact $98,765.44!
	var state planning.HouseholdState
	_ = json.Unmarshal(mustCommand(t, cfg, db, `{}`, "ops", "household-state"), &state)
	closeReq := `{"month":"2026-05","idempotent":true,"standingAuth":{"grantId":"grant-cli-f1","actorId":"agent:closer","expectedSnapshotDigest":"` + state.Digest + `","idempotencyKey":"cli-f1-close"}}`
	closedRaw := mustCommand(
		t, cfg, db, closeReq,
		"--standing-auth-actor", "agent:closer",
		"--standing-auth-as-of", "2026-06-02T04:00:00Z",
		"ops", "close-month",
	)
	var closedResAny any
	_ = json.Unmarshal(closedRaw, &closedResAny)
	if err := closeResS.Validate(closedResAny); err != nil {
		t.Fatalf("close-month res schema: %v\n%s", err, closedRaw)
	}
	var closedEnv planning.VersionedEnvelope[planning.MonthlyClose]
	_ = json.Unmarshal(closedRaw, &closedEnv)
	nw, ok := closedEnv.Payload.BalanceSheet.NetWorth.Value()
	if closedEnv.Revision != "1" || closedEnv.Payload.ClosedAsOf != "2026-06-02" || !ok || nw.Cents() != 98765_44 {
		t.Fatalf("CLI closed envelope = (rev=%s closedAsOf=%s nw=%v ok=%t), want rev=1 2026-06-02 $98,765.44", closedEnv.Revision, closedEnv.Payload.ClosedAsOf, nw, ok)
	}

	// Post-close monthly-close-status validates against Draft 2020-12 and reports sloStatus == "met".
	metRaw := mustCommand(
		t, cfg, db, `{"month":"2026-05","applyClosePolicy":true}`,
		"--standing-auth-actor", "agent:closer",
		"--standing-auth-as-of", "2026-06-02T04:00:00Z",
		"ops", "monthly-close-status",
	)
	var metResAny any
	_ = json.Unmarshal(metRaw, &metResAny)
	if err := statusResS.Validate(metResAny); err != nil {
		t.Fatalf("met monthly-close-status res schema: %v\n%s", err, metRaw)
	}
	var metStatus planning.MonthlyCloseStatusResult
	_ = json.Unmarshal(metRaw, &metStatus)
	if metStatus.Status != planning.MonthlyCloseStatusClosed || metStatus.SLOStatus != planning.MonthlyCloseSLOStatusMet {
		t.Fatalf("CLI met status = (%s, %s), want closed / met", metStatus.Status, metStatus.SLOStatus)
	}

	// Idempotent re-run via CLI returns identical Rev 1 without changing household-state digest.
	var stateAfterClose planning.HouseholdState
	_ = json.Unmarshal(mustCommand(t, cfg, db, `{}`, "ops", "household-state"), &stateAfterClose)
	rerunRaw := mustCommand(
		t, cfg, db, `{"month":"2026-05","idempotent":true,"standingAuth":{"grantId":"grant-cli-f1","actorId":"agent:closer","idempotencyKey":"cli-f1-rerun"}}`,
		"--standing-auth-actor", "agent:closer",
		"--standing-auth-as-of", "2026-06-02T04:00:00Z",
		"ops", "close-month",
	)
	var rerunEnv planning.VersionedEnvelope[planning.MonthlyClose]
	_ = json.Unmarshal(rerunRaw, &rerunEnv)
	if rerunEnv.Revision != "1" || rerunEnv.Payload.SnapshotDigest != closedEnv.Payload.SnapshotDigest {
		t.Fatalf("CLI idempotent re-run mismatch: %+v", rerunEnv)
	}
	var stateAfterRerun planning.HouseholdState
	_ = json.Unmarshal(mustCommand(t, cfg, db, `{}`, "ops", "household-state"), &stateAfterRerun)
	if stateAfterRerun.Digest != stateAfterClose.Digest {
		t.Fatalf("CLI idempotent re-run mutated household state: %s -> %s", stateAfterClose.Digest, stateAfterRerun.Digest)
	}
}

func TestCloseAutonomousRestatementCLIEndToEndAndSchemas(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "restatement-cli.sqlite")
	ctx := context.Background()

	// 1. Validate Draft 2020-12 schemas and read-only missing DB safety.
	prevReqS, prevResS := loadAutonomousOpSchemas(t, cfg, "preview-restatement")
	restReqS, restResS := loadAutonomousOpSchemas(t, cfg, "restate-month")

	missingDB := filepath.Join(t.TempDir(), "missing-restatement.sqlite")
	if _, err := command(t, cfg, missingDB, `{"month":"2026-04"}`, "ops", "preview-restatement"); err == nil {
		t.Fatal("preview-restatement on missing DB unexpectedly succeeded")
	}
	if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
		t.Fatalf("preview-restatement created missing DB file %s", missingDB)
	}

	// 2. Seed two closed months (2026-04 @ $60,000.00, 2026-05 @ $62,200.00) + grant-f4.
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-01-01",
		Payload:     planning.HouseholdEntity{ID: "entity-alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-04-01", planning.USDFromCents(60000_00), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-04", planning.USDFromCents(60000_00), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(62200_00), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.CloseMonth(ctx, planning.CloseMonthRequest{Month: "2026-04", AsOf: "2026-05-02"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.CloseMonth(ctx, planning.CloseMonthRequest{Month: "2026-05", AsOf: "2026-06-02"}); err != nil {
		t.Fatal(err)
	}
	single50 := planning.USDFromCents(50_00)
	cum75 := planning.USDFromCents(75_00)
	if _, err := h.SaveStandingAuthorization(ctx, planning.SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload: planning.StandingAuthorization{
			ID:               "grant-cli-restate",
			Title:            "CLI Restatement Grant",
			AuthorizedActors: []string{"agent:closer"},
			Limits: map[planning.StandingAuthorizationClass]planning.StandingAuthorizationClassLimit{
				planning.StandingAuthClassImmaterialRestatement: {Single: &single50, Cumulative: &cum75},
			},
			CumulativePeriod:  planning.StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-12-31",
			ProhibitedActions: planning.StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Apply -$40.00 shift to April ($59,960.00) and May ($62,160.00).
	for _, mc := range []struct {
		m string
		c int64
	}{{"2026-04", 59960_00}, {"2026-05", 62160_00}} {
		bm, err := h.MonthlyBudget(ctx, mc.m)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.ReconcileMonth(ctx, mc.m, planning.USDFromCents(mc.c), bm.Reconciliation.Revision); err != nil {
			t.Fatal(err)
		}
	}
	_ = h.Close()

	// 3. preview-restatement via CLI validates against Draft 2020-12 and single-counts $40.00.
	prevReq := `{"month":"2026-04","standingAuth":{"grantId":"grant-cli-restate","actorId":"agent:closer"}}`
	var prevReqAny any
	_ = json.Unmarshal([]byte(prevReq), &prevReqAny)
	if err := prevReqS.Validate(prevReqAny); err != nil {
		t.Fatalf("preview-restatement req schema: %v", err)
	}
	prevRaw := mustCommand(
		t, cfg, db, prevReq,
		"--standing-auth-actor", "agent:closer",
		"--standing-auth-as-of", "2026-06-03T15:00:00Z",
		"ops", "preview-restatement",
	)
	var prevResAny any
	_ = json.Unmarshal(prevRaw, &prevResAny)
	if err := prevResS.Validate(prevResAny); err != nil {
		t.Fatalf("preview-restatement res schema: %v\n%s", err, prevRaw)
	}
	var preview planning.PreviewRestatementResult
	if err := json.Unmarshal(prevRaw, &preview); err != nil {
		t.Fatal(err)
	}
	aggVal, aggOK := preview.AggregateMaterialityImpact.Value()
	if !aggOK || aggVal.Cents() != 40_00 || len(preview.AffectedSubsequent) != 1 {
		t.Fatalf("unexpected CLI preview: agg=%v sub=%d", preview.AggregateMaterialityImpact, len(preview.AffectedSubsequent))
	}

	// 4. restate-month via scoped CLI atomically writes rev 2 for 2026-04 & 2026-05.
	restReq := `{"month":"2026-04","expectedRevision":"1","reason":"Late $40 fee","standingAuth":{"grantId":"grant-cli-restate","actorId":"agent:closer","expectedSnapshotDigest":"` + preview.HouseholdStateDigest + `","idempotencyKey":"cli-restate-1"}}`
	var restReqAny any
	_ = json.Unmarshal([]byte(restReq), &restReqAny)
	if err := restReqS.Validate(restReqAny); err != nil {
		t.Fatalf("restate-month req schema: %v", err)
	}
	restRaw := mustCommand(
		t, cfg, db, restReq,
		"--standing-auth-actor", "agent:closer",
		"--standing-auth-as-of", "2026-06-03T15:00:00Z",
		"ops", "restate-month",
	)
	var restResAny any
	_ = json.Unmarshal(restRaw, &restResAny)
	if err := restResS.Validate(restResAny); err != nil {
		t.Fatalf("restate-month res schema: %v\n%s", err, restRaw)
	}
	var restated planning.RestateMonthResult
	if err := json.Unmarshal(restRaw, &restated); err != nil {
		t.Fatal(err)
	}
	if restated.Target.Revision != "2" || len(restated.Cascaded) != 1 || restated.Cascaded[0].Revision != "2" || restated.StandingAuthUsage == nil {
		t.Fatalf("unexpected CLI restate-month result: %+v", restated)
	}
}
