package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
)

func TestOperationTypescript(t *testing.T) {
	db := filepath.Join(t.TempDir(), "unopened.sqlite")
	var catalog []struct{ Name string }
	if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog"), &catalog); err != nil {
		t.Fatal(err)
	}
	for _, op := range catalog {
		var text string
		raw := mustCommand(t, cli.Config{}, db, "", "ops", "typescript", op.Name)
		if err := json.Unmarshal(raw, &text); err != nil {
			t.Fatal(op.Name, err)
		}
		for _, header := range []string{"export type Request =", "export type Result =", "export type Response =", "ok: false", "ok: true"} {
			if !strings.Contains(text, header) {
				t.Fatalf("%s: missing %s", op.Name, header)
			}
		}
		switch op.Name {
		case "set-opening-cash":
			for _, field := range []string{`"amount": string`, `"currency": "USD"`, `"revision"?: string`} {
				if !strings.Contains(text, field) {
					t.Fatal(field, text)
				}
			}
		case "budget-records":
			if !strings.Contains(text, `"status": "known"`) || !strings.Contains(text, `"status": "unknown"`) {
				t.Fatal("missing observation states")
			}
		case "forecast":
			if !strings.Contains(text, "type RequestPlan = ") || !strings.Contains(text, `"plan": RequestPlan`) {
				t.Fatal("missing named plan")
			}
		case "save-hsa-receipt":
			for _, want := range []string{
				`"hsaAccountId": string`,
				`"serviceDate": string`,
				`"unreimbursedAmount":`,
				`"archived"?: false`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-hsa-receipt: missing %q\n%s", want, text)
				}
			}
		case "save-real-estate-property":
			for _, want := range []string{
				`"kind": "primary_residence"`,
				`"kind": "rental"`,
				`"kind": "converted_residence"`,
				`"archived"?: false`,
				`"inServiceDate"?: never`,
				`"primaryResidenceStartDate"?: never`,
				`"primaryResidenceEndDate"?: never`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-real-estate-property: missing %q\n%s", want, text)
				}
			}
		case "project-real-estate":
			for _, want := range []string{
				`"propertyId"?: never`,
				`"property"?: never`,
				`"status": "complete"`,
				`"status": ("unsupported" | "insufficient_input")`,
				`"projection"?: never`,
				`"propertyKind": ("primary_residence" | "rental" | "converted_residence")`,
				`"capitalGainTerm": ("long_term" | "short_term")`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("project-real-estate: missing %q\n%s", want, text)
				}
			}
		case "save-equity-grant":
			for _, want := range []string{
				`"kind": "rsu"`,
				`"kind": "iso"`,
				`"kind": "espp"`,
				`"archived"?: false`,
				`"strikePrice"?: never`,
				`"vestingSchedule"?: never`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-equity-grant: missing %q\n%s", want, text)
				}
			}
		case "project-equity-comp":
			for _, want := range []string{
				`"grantId"?: never`,
				`"grant"?: never`,
				`"status": "complete"`,
				`"status": ("unsupported" | "insufficient_input")`,
				`"eventKind": "rsu_vest"`,
				`"eventKind": "iso_exercise_hold"`,
				`"eventKind": "iso_qualifying_sale"`,
				`"eventKind": "espp_sale"`,
				`"withholdingMethod": ("statutory_supplemental" | "caller_override")`,
				`"disposition": ("qualifying" | "disqualifying")`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("project-equity-comp: missing %q\n%s", want, text)
				}
			}
		case "compare-retirement-strategy":
			for _, want := range []string{
				`"scenario"?: never`,
				`"household"?: never`,
				`"status": "complete"`,
				`"status": ("insufficient_input" | "unsupported")`,
				`"rothConversionCapReason": ("none" | "bracket" | "irmaa" | "aca" | "annual_cap" | "affordability" | "pretax_exhausted")`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("compare-retirement-strategy: missing %q\n%s", want, text)
				}
			}
		case "stage-change-proposal":
			for _, want := range []string{
				`"diffPreview":`,
				`"sourceDocumentRefId"?: string`,
				`"save-household-entity"`,
				`"archive-household-mandate"`,
				`"save-household-goal"`,
				`"archive-household-goal"`,
				`"save-life-event"`,
				`"archive-life-event"`,
				`"save-baseline-plan"`,
				`"archive-baseline-plan"`,
				`"household-goal"`,
				`"household-life-event"`,
				`"baseline-plan"`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("stage-change-proposal: missing %q\n%s", want, text)
				}
			}
		case "preview-change-proposal":
			for _, want := range []string{
				`"proposalId"`,
				`"draft"`,
				`"validationErrors"`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("preview-change-proposal: missing %q\n%s", want, text)
				}
			}
		case "save-decision-record":
			for _, want := range []string{
				`"snapshotDigest": string`,
				`"bank_posting"`,
				`"brokerage_flow"`,
				`"brokerage_trade"`,
				`"paycheck_actuals"`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-decision-record: missing %q\n%s", want, text)
				}
			}
		case "save-exception-state":
			for _, want := range []string{
				`"snoozedUntil"`,
				`"acknowledged"`,
				`"snoozed"`,
				`"resolved"`,
				`"financial"?:`,
				`"evidenceSummary": string`,
				`"autoResolved"?: boolean`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-exception-state: missing %q\n%s", want, text)
				}
			}
		case "verify-decision-execution":
			for _, want := range []string{
				`"paycheckObservations"`,
				`"verified"`,
				`"partial"`,
				`"variance_exceeded"`,
				`"overdue"`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("verify-decision-execution: missing %q\n%s", want, text)
				}
			}
		case "household-state":
			for _, want := range []string{
				`"changeProposals":`,
				`"decisionRecords":`,
				`"exceptionStates":`,
				`"monthlyCloses":`,
				`"dataSources":`,
				`"syncCoverages":`,
				`"sourceRecords":`,
				`"householdGoals":`,
				`"householdLifeEvents":`,
				`"baselinePlans":`,
				`"taxYearPositions":`,
				`"privateBusinessK1s":`,
				`"evidenceRefs":`,
				`"extractionIntakes":`,
				`"closePolicy":`,
				`"standingAuthorizations":`,
				`"standingAuthUsages":`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("household-state: missing %q\n%s", want, text)
				}
			}
		case "audit-log":
			for _, want := range []string{
				`"proposalId"?: string`,
				`type RequestViewScope = ("full" | "spouse" | "cpa" | "estate_attorney" | "insurance_broker" | "executor")`,
				`type RequestVisibilityPolicy =`,
				`type RequestVisibilityEffectiveRange =`,
				`type ResultScopeProjectionMeta =`,
				`"viewScope"?: RequestViewScope`,
				`"visibilityPolicy"?: RequestVisibilityPolicy`,
				`"scopeMeta"?: ResultScopeProjectionMeta`,
				`"policyDigest"?: string`,
				`"estate_attorney"`,
				`"insurance_broker"`,
				`"change-proposal"`,
				`"close-policy"`,
				`"decision-record"`,
				`"exception-state"`,
				`"monthly-close"`,
				`"data-source"`,
				`"source-record"`,
				`"sync-coverage"`,
				`"baseline-plan"`,
				`"household-goal"`,
				`"household-life-event"`,
				`"private-business-k1"`,
				`"tax-year-position"`,
				`"evidence-ref"`,
				`"extraction-intake"`,
				`"standing-authorization"`,
				`"standing-authorization-usage"`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("audit-log: missing %q\n%s", want, text)
				}
			}
		case "household-graph":
			for _, want := range []string{
				`type RequestViewScope = ("full" | "spouse" | "cpa" | "estate_attorney" | "insurance_broker" | "executor")`,
				`type RequestVisibilityPolicy =`,
				`type RequestVisibilityEffectiveRange =`,
				`type ResultScopeProjectionMeta =`,
				`"visibilityPolicy"?: RequestVisibilityPolicy`,
				`"policyDigest"?: string`,
				`(ResultViewScope | "custom")`,
				`"graphDigest": string`,
				`"scopeMeta": ResultScopeProjectionMeta`,
				`"healthFlags":`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("household-graph: missing %q\n%s", want, text)
				}
			}
		case "export-packet":
			for _, want := range []string{
				`type RequestViewScope = ("full" | "spouse" | "cpa" | "estate_attorney" | "insurance_broker" | "executor")`,
				`type RequestVisibilityPolicy =`,
				`type RequestVisibilityEffectiveRange =`,
				`type ResultScopeProjectionMeta =`,
				`"visibilityPolicy"?: RequestVisibilityPolicy`,
				`"policyDigest"?: string`,
				`(ResultViewScope | "custom")`,
				`"packetDigest": string`,
				`"kind": "spouse"`,
				`"kind": "cpa"`,
				`"taxYear"?: never`,
				`"scenario"?: never`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("export-packet: missing %q\n%s", want, text)
				}
			}
		case "household-opportunity-brief":
			for _, want := range []string{
				`"quietMode"?: boolean`,
				`"suppressedCount": number`,
				`"exception_snoozed"`,
				`"below_materiality"`,
				`"tax_year_position"`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("household-opportunity-brief: missing %q\n%s", want, text)
				}
			}
		case "monthly-close-status":
			for _, want := range []string{
				`"needs_reconciliation"`,
				`"budget_close"`,
				`"financial_completeness"`,
				`"includeCompleteness"?: boolean`,
				`"requireFinancialCompleteness"?: boolean`,
				`"completenessSummary"?:`,
				`"balanceSheet":`,
				`"changedDomainsSinceClose":`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("monthly-close-status: missing %q\n%s", want, text)
				}
			}
		case "save-evidence-ref":
			for _, want := range []string{
				`"targetRef": string`,
				`"fieldPath": string`,
				`"extractionMethod":`,
				`"qualityState":`,
				`"verificationStatus":`,
				`"evidenceDigest": string`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-evidence-ref: missing %q\n%s", want, text)
				}
			}
		case "assess-evidence-conflicts":
			for _, want := range []string{
				`"effectiveState":`,
				`"conflictStatus":`,
				`"requiresHumanApproval": boolean`,
				`"disagreementDeltaUsd"?:`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("assess-evidence-conflicts: missing %q\n%s", want, text)
				}
			}
		case "discover-missing-evidence":
			for _, want := range []string{
				`"affectedCalculations":`,
				`"candidateProfiles"?:`,
				`"requiresVerification": boolean`,
				`"requiresHumanApproval": boolean`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("discover-missing-evidence: missing %q\n%s", want, text)
				}
			}
		case "close-month":
			for _, want := range []string{
				`"actorEntityId"?: string`,
				`"includeCompleteness"?: boolean`,
				`"requireFinancialCompleteness"?: boolean`,
				`"financial_completeness"`,
				`"completenessSummary"?:`,
				`"snapshotDigest": string`,
				`"domainDigests":`,
				`"balanceSheet":`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("close-month: missing %q\n%s", want, text)
				}
			}
		case "assess-financial-completeness":
			for _, want := range []string{
				`"complete_reconciled"`,
				`"complete_with_authorized_exceptions"`,
				`"awaiting_settlement"`,
				`"missing_coverage"`,
				`"checking_savings"`,
				`"missingCoverageRefs":`,
				`"unexplainedDifference":`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("assess-financial-completeness: missing %q\n%s", want, text)
				}
			}
		case "preview-household-reconciliation":
			for _, want := range []string{
				`"dryRun": true`,
				`"applied": false`,
				`"bankTransfersPaired":`,
				`"crossAccountMatches":`,
				`"exceptionActions":`,
				`"preserved_authorized"`,
				`"auto_resolved"`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("preview-household-reconciliation: missing %q\n%s", want, text)
				}
			}
		case "reconcile-household":
			for _, want := range []string{
				`"dryRun": false`,
				`"applied": true`,
				`"closedMonthsProtected"?:`,
				`"bankTransfersPaired":`,
				`"crossAccountMatches":`,
				`"exceptionActions":`,
				`"completeness":`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("reconcile-household: missing %q\n%s", want, text)
				}
			}
		case "net-worth-bridge":
			for _, want := range []string{
				`"fromDate": string`,
				`"fromCloseMonth": string`,
				`"reconciledToCent": true`,
				`"residualBreakdown":`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("net-worth-bridge: missing %q\n%s", want, text)
				}
			}
		case "household-deadlines":
			for _, want := range []string{
				`"estimated_tax"`,
				`"estate_review"`,
				`"countsByCategory":`,
				`"missingInputs":`,
				`"paymentStatus"?:`,
				`"paidAmount"?:`,
				`"remainingAmount"?:`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("household-deadlines: missing %q\n%s", want, text)
				}
			}
		case "check-paycheck-pace":
			for _, want := range []string{
				`"useTaxYearPosition"?: boolean`,
				`"taxYearPositionApplied"?:`,
				`"hydratedFields":`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("check-paycheck-pace: missing %q\n%s", want, text)
				}
			}
		case "evaluate-tax-loss-harvesting":
			for _, want := range []string{
				`"useTaxYearPosition"?: boolean`,
				`"taxYearPositionApplied"?:`,
				`"hydratedFields":`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("evaluate-tax-loss-harvesting: missing %q\n%s", want, text)
				}
			}
		case "save-baseline-plan":
			for _, want := range []string{
				`"budgetCashMode": ("live_budget_cash" | "latest_monthly_close" | "none")`,
				`"incomeSource": ("budget_recurring" | "assumption_only")`,
				`"assumptionsReviewedAt": string`,
				`"horizonMonths": number`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-baseline-plan: missing %q\n%s", want, text)
				}
			}
		case "evaluate-baseline-plan":
			for _, want := range []string{
				`"assumptionsStale": boolean`,
				`"observedBalanceSheet":`,
				`"assumptionsDigest": string`,
				`"observationsDigest": string`,
				`"integrityDigest": string`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("evaluate-baseline-plan: missing %q\n%s", want, text)
				}
			}
		case "evaluate-goal-feasibility":
			for _, want := range []string{
				`"overallocated_funding_source"`,
				`"savings_capacity_deficit"`,
				`"dependency_shortfall"`,
				`"baselineSummary":`,
				`"sourceProjections":`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("evaluate-goal-feasibility: missing %q\n%s", want, text)
				}
			}
		case "save-tax-year-position":
			for _, want := range []string{
				`"priorYearSafeHarbor"?:`,
				`"carryforwards"?:`,
				`"estimatedTaxPayments"?:`,
				`"withholdingSnapshots"?:`,
				`"estimatedCurrentYearFederalTax"?:`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-tax-year-position: missing %q\n%s", want, text)
				}
			}
		case "save-private-business-k1":
			for _, want := range []string{
				`"partnership_1065"`,
				`"s_corp_1120s"`,
				`"trust_estate_1041"`,
				`"tax_basis"`,
				`"scorp_stock_basis"`,
				`"capitalAccount"?:`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-private-business-k1: missing %q\n%s", want, text)
				}
			}
		case "project-tax-year-position":
			for _, want := range []string{
				`"before_wash_sale_adjustments"`,
				`"privateBusinesses":`,
				`"capitalGains":`,
				`"safeHarbor":`,
				`"unsupportedBoundaries":`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("project-tax-year-position: missing %q\n%s", want, text)
				}
			}
			if strings.Contains(text, `"uri"`) {
				t.Fatalf("project-tax-year-position TypeScript output must be URI-free:\n%s", text)
			}
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("type discovery opened a household", err)
	}
	var first, again bytes.Buffer
	args := []string{"--db", db, "ops", "typescript", "set-opening-cash"}
	for _, buffer := range []*bytes.Buffer{&first, &again} {
		if err := (cli.Config{}).Run(t.Context(), args, nil, buffer); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(first.Bytes(), again.Bytes()) || !strings.HasPrefix(first.String(), "// PlanFi operation set-opening-cash") {
		t.Fatal("expected repeatable declaration text")
	}
	for _, tail := range [][]string{
		{},
		{"typo"},
		{"budget-month", "extra"},
		{"-all", "-domain", "forecast"},
		{"-all", "forecast"},
		{"-domain", "forecast", "forecast"},
		{"-domain", ""},
		{"-domain", "bogus"},
		{"-unknown-flag"},
	} {
		res, err := command(t, cli.Config{}, db, "", append([]string{"ops", "typescript"}, tail...)...)
		if err == nil || res.Error == nil || res.Error.Code != "invalid_input" {
			t.Fatal(tail, res, err)
		}
	}

	t.Run("bundled-all", func(t *testing.T) {
		var first, again bytes.Buffer
		args := []string{"--db", db, "ops", "typescript", "-all"}
		for _, buffer := range []*bytes.Buffer{&first, &again} {
			if err := (cli.Config{}).Run(t.Context(), args, nil, buffer); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(first.Bytes(), again.Bytes()) {
			t.Fatal("expected deterministic -all output")
		}
		text := first.String()
		for _, want := range []string{
			"// PlanFi operations (all). Generated from the installed CLI.\n",
			"export type PlanFiErrorResponse =",
			"export type OperationResponse<TResult> =",
			"export type Plan = ",
			"export type ViewScope = ",
			"export type VisibilityEffectiveRange = ",
			"export type VisibilityPolicy = ",
			"export type ScopeProjectionMeta = ",
			"export interface OperationMap {",
			"export type OperationName = keyof OperationMap;",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("-all output missing %q", want)
			}
		}
		if count := strings.Count(text, "export type Plan = "); count != 1 {
			t.Fatalf("expected deduplicated export type Plan once, got %d", count)
		}
		if strings.Contains(text, "type ForecastRequestPlan = ") {
			t.Fatal("expected shared Plan to be deduplicated instead of scoped")
		}
		for _, op := range catalog {
			entry := `  "` + op.Name + `": { request: `
			if !strings.Contains(text, entry) {
				t.Fatalf("-all OperationMap missing entry for %s", op.Name)
			}
		}
		var jsonText string
		raw := mustCommand(t, cli.Config{}, db, "", "ops", "typescript", "-all")
		if err := json.Unmarshal(raw, &jsonText); err != nil {
			t.Fatal(err)
		}
		if jsonText != strings.TrimSuffix(text, "\n") {
			t.Fatal("--json ops typescript -all should wrap the exact raw text")
		}
	})

	t.Run("bundled-domains", func(t *testing.T) {
		var forecastCatalog []struct{ Name string }
		if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog", "-domain", "forecast"), &forecastCatalog); err != nil {
			t.Fatal(err)
		}
		var forecastOut bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "typescript", "-domain", "forecast"}, nil, &forecastOut); err != nil {
			t.Fatal(err)
		}
		forecastText := forecastOut.String()
		if !strings.HasPrefix(forecastText, "// PlanFi operations (domain: forecast). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected forecast domain header: %q", forecastText[:min(120, len(forecastText))])
		}
		if count := strings.Count(forecastText, "export type Plan = "); count != 1 {
			t.Fatalf("expected forecast domain bundle to export Plan once, got %d", count)
		}
		for _, op := range forecastCatalog {
			if !strings.Contains(forecastText, `  "`+op.Name+`": { request: `) {
				t.Fatalf("forecast bundle missing %s", op.Name)
			}
		}
		if strings.Contains(forecastText, `  "budget-records": { request: `) {
			t.Fatal("forecast bundle should not include budget-records")
		}

		var quotesCatalog []struct{ Name string }
		if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog", "-domain", "quotes"), &quotesCatalog); err != nil {
			t.Fatal(err)
		}
		var quotesOut bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "typescript", "-domain", "quotes"}, nil, &quotesOut); err != nil {
			t.Fatal(err)
		}
		quotesText := quotesOut.String()
		if !strings.HasPrefix(quotesText, "// PlanFi operations (domain: quotes). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected quotes domain header")
		}
		if strings.Contains(quotesText, "export type Plan = ") {
			t.Fatal("quotes domain bundle must not emit unused Plan type")
		}
		for _, op := range quotesCatalog {
			if !strings.Contains(quotesText, `  "`+op.Name+`": { request: `) {
				t.Fatalf("quotes bundle missing %s", op.Name)
			}
		}

		var govCatalog []struct{ Name string }
		if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog", "-domain", "governance"), &govCatalog); err != nil {
			t.Fatal(err)
		}
		if len(govCatalog) != 20 {
			t.Fatalf("governance catalog len = %d, want 20", len(govCatalog))
		}
		var govOut bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "typescript", "-domain", "governance"}, nil, &govOut); err != nil {
			t.Fatal(err)
		}
		govText := govOut.String()
		if !strings.HasPrefix(govText, "// PlanFi operations (domain: governance). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected governance domain header")
		}
		if strings.Contains(govText, "export type Plan = ") {
			t.Fatal("governance domain bundle must not emit unused Plan type")
		}
		for _, op := range govCatalog {
			if !strings.Contains(govText, `  "`+op.Name+`": { request: `) {
				t.Fatalf("governance bundle missing %s", op.Name)
			}
		}
		if strings.Contains(govText, `  "budget-records": { request: `) {
			t.Fatal("governance bundle should not include budget-records")
		}

		var closeCatalog []struct{ Name string }
		if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog", "-domain", "close"), &closeCatalog); err != nil {
			t.Fatal(err)
		}
		if len(closeCatalog) != 10 {
			t.Fatalf("close catalog len = %d, want 10", len(closeCatalog))
		}
		var closeOut bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "typescript", "-domain", "close"}, nil, &closeOut); err != nil {
			t.Fatal(err)
		}
		closeText := closeOut.String()
		if !strings.HasPrefix(closeText, "// PlanFi operations (domain: close). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected close domain header")
		}
		if strings.Contains(closeText, "export type Plan = ") {
			t.Fatal("close domain bundle must not emit unused Plan type")
		}
		for _, op := range closeCatalog {
			if !strings.Contains(closeText, `  "`+op.Name+`": { request: `) {
				t.Fatalf("close bundle missing %s", op.Name)
			}
		}
		if strings.Contains(closeText, `  "budget-records": { request: `) {
			t.Fatal("close bundle should not include budget-records")
		}

		var sourcesCatalog []struct{ Name string }
		if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog", "-domain", "sources"), &sourcesCatalog); err != nil {
			t.Fatal(err)
		}
		if len(sourcesCatalog) != 7 {
			t.Fatalf("sources catalog len = %d, want 7", len(sourcesCatalog))
		}
		var sourcesOut bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "typescript", "-domain", "sources"}, nil, &sourcesOut); err != nil {
			t.Fatal(err)
		}
		sourcesText := sourcesOut.String()
		if !strings.HasPrefix(sourcesText, "// PlanFi operations (domain: sources). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected sources domain header")
		}
		if strings.Contains(sourcesText, "export type Plan = ") {
			t.Fatal("sources domain bundle must not emit unused Plan type")
		}
		for _, op := range sourcesCatalog {
			if !strings.Contains(sourcesText, `  "`+op.Name+`": { request: `) {
				t.Fatalf("sources bundle missing %s", op.Name)
			}
		}
		if strings.Contains(sourcesText, `  "budget-records": { request: `) {
			t.Fatal("sources bundle should not include budget-records")
		}

		var goalsCatalog []struct{ Name string }
		if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog", "-domain", "goals"), &goalsCatalog); err != nil {
			t.Fatal(err)
		}
		if len(goalsCatalog) != 15 {
			t.Fatalf("goals catalog len = %d, want 15", len(goalsCatalog))
		}
		var goalsOut bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "typescript", "-domain", "goals"}, nil, &goalsOut); err != nil {
			t.Fatal(err)
		}
		goalsText := goalsOut.String()
		if !strings.HasPrefix(goalsText, "// PlanFi operations (domain: goals). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected goals domain header")
		}
		if count := strings.Count(goalsText, "export type Plan = "); count != 1 {
			t.Fatalf("expected goals domain bundle to export Plan once, got %d", count)
		}
		for _, op := range goalsCatalog {
			if !strings.Contains(goalsText, `  "`+op.Name+`": { request: `) {
				t.Fatalf("goals bundle missing %s", op.Name)
			}
		}
		if strings.Contains(goalsText, `  "budget-records": { request: `) {
			t.Fatal("goals bundle should not include budget-records")
		}

		var taxCatalog []struct{ Name string }
		if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog", "-domain", "tax"), &taxCatalog); err != nil {
			t.Fatal(err)
		}
		if len(taxCatalog) != 9 {
			t.Fatalf("tax catalog len = %d, want 9", len(taxCatalog))
		}
		var taxOut bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "typescript", "-domain", "tax"}, nil, &taxOut); err != nil {
			t.Fatal(err)
		}
		taxText := taxOut.String()
		if !strings.HasPrefix(taxText, "// PlanFi operations (domain: tax). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected tax domain header")
		}
		if strings.Contains(taxText, "export type Plan = ") {
			t.Fatal("tax domain bundle must not emit unused Plan type")
		}
		for _, op := range taxCatalog {
			if !strings.Contains(taxText, `  "`+op.Name+`": { request: `) {
				t.Fatalf("tax bundle missing %s", op.Name)
			}
		}
		if strings.Contains(taxText, `  "budget-records": { request: `) {
			t.Fatal("tax bundle should not include budget-records")
		}

		var evidenceCatalog []struct{ Name string }
		if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog", "-domain", "evidence"), &evidenceCatalog); err != nil {
			t.Fatal(err)
		}
		if len(evidenceCatalog) != 11 {
			t.Fatalf("evidence catalog len = %d, want 11", len(evidenceCatalog))
		}
		var evidenceOut bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "typescript", "-domain", "evidence"}, nil, &evidenceOut); err != nil {
			t.Fatal(err)
		}
		evidenceText := evidenceOut.String()
		if !strings.HasPrefix(evidenceText, "// PlanFi operations (domain: evidence). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected evidence domain header")
		}
		if strings.Contains(evidenceText, "export type Plan = ") {
			t.Fatal("evidence domain bundle must not emit unused Plan type")
		}
		for _, op := range evidenceCatalog {
			if !strings.Contains(evidenceText, `  "`+op.Name+`": { request: `) {
				t.Fatalf("evidence bundle missing %s", op.Name)
			}
		}
		if strings.Contains(evidenceText, `  "budget-records": { request: `) {
			t.Fatal("evidence bundle should not include budget-records")
		}
	})

	t.Run("help", func(t *testing.T) {
		for _, args := range [][]string{
			{"ops", "help"},
			{"ops", "help", "typescript"},
			{"ops", "typescript", "--help"},
		} {
			var out bytes.Buffer
			if err := (cli.Config{}).Run(t.Context(), args, nil, &out); err != nil {
				t.Fatal(args, err)
			}
			if !strings.Contains(out.String(), "typescript NAME | -all | -domain DOMAIN") {
				t.Fatalf("%v missing updated typescript usage: %s", args, out.String())
			}
		}
	})

	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("bundled type discovery opened a household", err)
	}
}

// Hosted contributor checks make tsc available for this external consumer. The
// structural tests above still run on a Go-only installation.
func TestTypeScriptCompiler(t *testing.T) {
	compiler, err := exec.LookPath("tsc")
	if err != nil {
		if os.Getenv("PLANFI_REQUIRE_TYPESCRIPT") != "" {
			t.Fatal("the required TypeScript compiler is unavailable")
		}
		t.Skip("TypeScript compiler unavailable")
	}
	dir := t.TempDir()
	for _, name := range []string{"set-opening-cash", "budget-records", "use-budget-cash", "forecast", "saved-forecast-receipt", "replay-forecast", "post-brokerage-interest", "household-currency-report", "currency-security-report", "compare-social-security-claiming", "compare-rmd-schedule", "compare-inherited-ira", "compare-debt-payoff", "compare-debt-vs-invest", "compare-mortgage-refinance", "compare-hsa-strategy", "compare-healthcare-bridge", "compare-retirement-strategy", "plan-529-superfunding", "project-equity-comp", "project-real-estate"} {
		var output bytes.Buffer
		err := (cli.Config{}).Run(t.Context(), []string{"ops", "typescript", name}, nil, &output)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".d.ts"), output.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	consumer, err := os.ReadFile("testdata/operation-consumer.ts")
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "consumer.ts")
	if err := os.WriteFile(target, consumer, 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.CommandContext(t.Context(), compiler, "--strict", "--noEmit", target).CombinedOutput(); err != nil {
		t.Fatalf("tsc (single-op): %s: %v", output, err)
	}

	for _, bundle := range []struct {
		file string
		args []string
	}{
		{"planfi-all.d.ts", []string{"ops", "typescript", "-all"}},
		{"planfi-forecast.d.ts", []string{"ops", "typescript", "-domain", "forecast"}},
		{"planfi-governance.d.ts", []string{"ops", "typescript", "-domain", "governance"}},
		{"planfi-close.d.ts", []string{"ops", "typescript", "-domain", "close"}},
		{"planfi-sources.d.ts", []string{"ops", "typescript", "-domain", "sources"}},
		{"planfi-goals.d.ts", []string{"ops", "typescript", "-domain", "goals"}},
		{"planfi-tax.d.ts", []string{"ops", "typescript", "-domain", "tax"}},
		{"planfi-evidence.d.ts", []string{"ops", "typescript", "-domain", "evidence"}},
	} {
		var output bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), bundle.args, nil, &output); err != nil {
			t.Fatal(bundle.args, err)
		}
		if err := os.WriteFile(filepath.Join(dir, bundle.file), output.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	clientSrc, err := os.ReadFile("../sdk/typescript/client.ts")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "client.ts"), clientSrc, 0600); err != nil {
		t.Fatal(err)
	}
	nodeStubs := `declare module "node:child_process" {
  export function execFile(
    file: string,
    args: readonly string[],
    options: { encoding: "utf8"; timeout?: number; killSignal?: string | number; maxBuffer?: number; signal?: AbortSignal },
    callback: (error: Error | null, stdout: string, stderr: string) => void,
  ): { stdin?: { on(event: string, listener: () => void): void; write(chunk: string): void; end(): void } };
}
declare module "node:process" {
  const process: { env: Record<string, string | undefined> };
  export default process;
}
declare module "node:util" {
  export function promisify(fn: unknown): (
    file: string,
    args: readonly string[],
    options: { encoding: "utf8"; timeout?: number; killSignal?: string | number; maxBuffer?: number; signal?: AbortSignal },
  ) => Promise<{ stdout: string; stderr: string }> & {
    child: { stdin?: { on(event: string, listener: () => void): void; write(chunk: string): void; end(): void } };
  };
}
`
	if err := os.WriteFile(filepath.Join(dir, "node-stubs.d.ts"), []byte(nodeStubs), 0600); err != nil {
		t.Fatal(err)
	}
	bundledConsumer, err := os.ReadFile("testdata/bundled-consumer.ts")
	if err != nil {
		t.Fatal(err)
	}
	bundledTarget := filepath.Join(dir, "bundled-consumer.ts")
	if err := os.WriteFile(bundledTarget, bundledConsumer, 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.CommandContext(t.Context(), compiler, "--strict", "--noEmit", "--target", "ES2022", "--module", "ESNext", "--moduleResolution", "bundler", filepath.Join(dir, "node-stubs.d.ts"), filepath.Join(dir, "planfi-governance.d.ts"), filepath.Join(dir, "planfi-close.d.ts"), bundledTarget).CombinedOutput(); err != nil {
		t.Fatalf("tsc (bundled): %s: %v", output, err)
	}

	sdkDir := filepath.Join(dir, "sdk-typescript")
	if err := os.MkdirAll(sdkDir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"package.json", "tsconfig.json", "client.ts", "test_client.ts"} {
		src, err := os.ReadFile(filepath.Join("..", "sdk", "typescript", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sdkDir, name), src, 0600); err != nil {
			t.Fatal(err)
		}
	}
	sdkNodeStubs := `declare module "node:assert/strict" {
  interface AssertStrict {
    (value: unknown, message?: string): asserts value;
    equal<T>(actual: unknown, expected: T, message?: string): asserts actual is T;
    notEqual(actual: unknown, expected: unknown, message?: string): void;
    deepEqual(actual: unknown, expected: unknown, message?: string): void;
    ok(value: unknown, message?: string): asserts value;
    fail(message?: string): never;
    rejects(
      block: Promise<unknown> | (() => Promise<unknown>),
      error?: RegExp | ((err: unknown) => boolean),
      message?: string,
    ): Promise<void>;
  }
  const assert: AssertStrict;
  export default assert;
}
declare module "node:child_process" {
  export function execFile(
    file: string,
    args: readonly string[],
    options: { encoding: "utf8"; timeout?: number; killSignal?: string | number; maxBuffer?: number; signal?: AbortSignal },
    callback: (error: Error | null, stdout: string, stderr: string) => void,
  ): { stdin?: { on(event: string, listener: () => void): void; write(chunk: string): void; end(): void } };
  export function execFileSync(
    file: string,
    args: readonly string[],
    options?: { encoding?: string; maxBuffer?: number },
  ): string;
}
declare module "node:fs" {
  export function chmodSync(path: string, mode: number): void;
  export function existsSync(path: string): boolean;
  export function mkdtempSync(prefix: string): string;
  export function readFileSync(path: string, encoding: "utf8"): string;
  export function rmSync(path: string, options?: { recursive?: boolean; force?: boolean }): void;
  export function writeFileSync(path: string, data: string, encoding?: string): void;
}
declare module "node:os" {
  export function tmpdir(): string;
}
declare module "node:path" {
  const path: {
    join(...paths: string[]): string;
  };
  export default path;
}
declare module "node:process" {
  interface ProcessLike {
    argv: string[];
    env: Record<string, string | undefined>;
    execPath: string;
    platform: string;
    kill(pid: number, signal?: string | number): boolean;
  }
  const process: ProcessLike;
  export default process;
}
declare module "node:util" {
  export function promisify(fn: unknown): (
    file: string,
    args: readonly string[],
    options: { encoding: "utf8"; timeout?: number; killSignal?: string | number; maxBuffer?: number; signal?: AbortSignal },
  ) => Promise<{ stdout: string; stderr: string }> & {
    child: { stdin?: { on(event: string, listener: () => void): void; write(chunk: string): void; end(): void } };
  };
}
declare function setTimeout(callback: () => void, ms?: number): unknown;
declare const console: { log(...args: unknown[]): void; error(...args: unknown[]): void };
`
	if err := os.WriteFile(filepath.Join(sdkDir, "node-stubs.d.ts"), []byte(sdkNodeStubs), 0600); err != nil {
		t.Fatal(err)
	}
	sdkTsConfigPath := filepath.Join(sdkDir, "tsconfig.json")
	sdkTsConfigRaw, err := os.ReadFile(sdkTsConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	var sdkTsConfig map[string]any
	if err := json.Unmarshal(sdkTsConfigRaw, &sdkTsConfig); err != nil {
		t.Fatal(err)
	}
	sdkTsConfig["include"] = []string{"client.ts", "test_client.ts", "node-stubs.d.ts"}
	sdkTsConfigBytes, err := json.MarshalIndent(sdkTsConfig, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sdkTsConfigPath, sdkTsConfigBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.CommandContext(t.Context(), compiler, "--project", sdkTsConfigPath).CombinedOutput(); err != nil {
		t.Fatalf("tsc (sdk/typescript/tsconfig.json): %s: %v", output, err)
	}
}

func TestOpsTypeScriptCompareRetirementStrategy(t *testing.T) {
	db := filepath.Join(t.TempDir(), "unopened.sqlite")
	var text string
	raw := mustCommand(t, cli.Config{}, db, "", "ops", "typescript", "compare-retirement-strategy")
	if err := json.Unmarshal(raw, &text); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"// PlanFi operation compare-retirement-strategy",
		"export type Request =",
		"export type Result =",
		"export type Response =",
		`"scenario"?: never`,
		`"household"?: never`,
		`"status": "complete"`,
		`"status": ("insufficient_input" | "unsupported")`,
		`"withdrawalOrder": ("taxable_first" | "pretax_first" | "pro_rata")`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("compare-retirement-strategy typescript missing %q", want)
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("ops typescript opened household database", err)
	}
}
