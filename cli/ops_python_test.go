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

func TestOperationPython(t *testing.T) {
	db := filepath.Join(t.TempDir(), "unopened.sqlite")
	var catalog []struct{ Name string }
	if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog"), &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog) == 0 {
		t.Fatal("expected non-empty operation catalog")
	}

	for _, op := range catalog {
		var text string
		raw := mustCommand(t, cli.Config{}, db, "", "ops", "python", op.Name)
		if err := json.Unmarshal(raw, &text); err != nil {
			t.Fatal(op.Name, err)
		}
		for _, want := range []string{
			"# PlanFi operation " + op.Name + ". Generated from the installed CLI.",
			"from __future__ import annotations",
			"from typing import Literal, Never, NotRequired, TypeAlias, TypedDict",
			"apiVersion: Literal[1]",
			"ok: Literal[True]",
			"ok: Literal[False]",
			"Response: TypeAlias = SuccessResponse | ErrorResponse",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("%s: missing %q", op.Name, want)
			}
		}
		if !containsTopLevelSymbol(text, "Request") {
			t.Fatalf("%s: missing top-level Request declaration", op.Name)
		}
		if !containsTopLevelSymbol(text, "Result") {
			t.Fatalf("%s: missing top-level Result declaration", op.Name)
		}

		switch op.Name {
		case "set-opening-cash":
			for _, want := range []string{
				"class USD(TypedDict):",
				`currency: Literal["USD"]`,
				"amount: str",
				"amount: USD",
				"revision: NotRequired[str]",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("set-opening-cash: missing %q\n%s", want, text)
				}
			}
		case "budget-records":
			for _, want := range []string{
				"class Request(TypedDict):\n    pass",
				`status: Literal["known"]`,
				`status: Literal["unknown"]`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("budget-records: missing %q\n%s", want, text)
				}
			}
		case "household-currency-report":
			for _, want := range []string{
				"class CurrencyAmount(TypedDict):",
				`status: Literal["known"]`,
				`status: Literal["unknown"]`,
				"value: CurrencyAmount",
				"reason: str",
				"knownNetWorth: CurrencyAmount",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("household-currency-report: missing %q\n%s", want, text)
				}
			}
		case "forecast":
			planIdx := strings.Index(text, "RequestPlan")
			reqIdx := strings.Index(text, "class Request(TypedDict):")
			if reqIdx < 0 {
				reqIdx = strings.Index(text, "Request: TypeAlias =")
			}
			if planIdx < 0 || reqIdx < 0 || planIdx > reqIdx {
				t.Fatalf("forecast: expected RequestPlan emitted before Request")
			}
			if strings.Contains(text, "Literal[0.15]") {
				t.Fatalf("forecast: invalid float Literal[0.15] emitted")
			}
			if !strings.Contains(text, `"from":`) {
				t.Fatalf("forecast: expected functional TypedDict quoting keyword 'from'")
			}
		case "portfolio-performance":
			for _, want := range []string{`"from":`, `"return":`} {
				if !strings.Contains(text, want) {
					t.Fatalf("portfolio-performance: missing functional key %q", want)
				}
			}
		case "post-brokerage-interest":
			if !strings.Contains(text, "class USD(TypedDict):") || !strings.Contains(text, "amount: USD") {
				t.Fatalf("post-brokerage-interest: expected allOf USD refinement to resolve to USD\n%s", text)
			}
			if strings.Contains(text, " & ") {
				t.Fatalf("post-brokerage-interest: unexpected '&' intersection in Python output")
			}
		case "save-hsa-receipt":
			for _, want := range []string{
				`hsaAccountId: str`,
				`serviceDate: str`,
				`unreimbursedAmount: USD`,
				`archived: NotRequired[Literal[False]]`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-hsa-receipt: missing %q\n%s", want, text)
				}
			}
		case "save-real-estate-property":
			for _, want := range []string{
				`kind: Literal["primary_residence"]`,
				`kind: Literal["rental"]`,
				`kind: Literal["converted_residence"]`,
				`archived: NotRequired[Literal[False]]`,
				`inServiceDate: NotRequired[Never]`,
				`primaryResidenceStartDate: NotRequired[Never]`,
				`primaryResidenceEndDate: NotRequired[Never]`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-real-estate-property: missing %q\n%s", want, text)
				}
			}
		case "compare-inherited-ira":
			for _, want := range []string{
				`accountId: NotRequired[Never]`,
				`priorDecemberBalance: NotRequired[Never]`,
				`status: Literal["complete"]`,
				`status: Literal["unsupported"]`,
				`ruleSummary: NotRequired[Never]`,
				`strategy: Literal["minimum_only", "level_10_year", "lump_sum_year_10"]`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("compare-inherited-ira: missing %q\n%s", want, text)
				}
			}
		case "project-real-estate":
			for _, want := range []string{
				`propertyId: NotRequired[Never]`,
				`property: NotRequired[Never]`,
				`status: Literal["complete"]`,
				`status: Literal["unsupported", "insufficient_input"]`,
				`projection: NotRequired[Never]`,
				`propertyKind: Literal["primary_residence", "rental", "converted_residence"]`,
				`capitalGainTerm: Literal["long_term", "short_term"]`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("project-real-estate: missing %q\n%s", want, text)
				}
			}
		case "save-equity-grant":
			for _, want := range []string{
				`kind: Literal["rsu"]`,
				`kind: Literal["iso"]`,
				`kind: Literal["espp"]`,
				`archived: NotRequired[Literal[False]]`,
				`strikePrice: NotRequired[Never]`,
				`vestingSchedule: NotRequired[Never]`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-equity-grant: missing %q\n%s", want, text)
				}
			}
		case "project-equity-comp":
			for _, want := range []string{
				`grantId: NotRequired[Never]`,
				`grant: NotRequired[Never]`,
				`status: Literal["complete"]`,
				`status: Literal["unsupported", "insufficient_input"]`,
				`eventKind: Literal["rsu_vest"]`,
				`eventKind: Literal["iso_exercise_hold"]`,
				`eventKind: Literal["iso_qualifying_sale"]`,
				`eventKind: Literal["espp_sale"]`,
				`withholdingMethod: Literal["statutory_supplemental", "caller_override"]`,
				`disposition: Literal["qualifying", "disqualifying"]`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("project-equity-comp: missing %q\n%s", want, text)
				}
			}
		case "compare-debt-payoff":
			for _, want := range []string{
				`status: Literal["paid_off"]`,
				"monthsToDebtFree: int",
				"totalInterestPaid: USD",
				`status: Literal["insufficient_payment", "horizon_exceeded"]`,
				"monthsToDebtFree: None",
				"totalInterestPaid: None",
				"debtFreeMonth: None",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("compare-debt-payoff: missing %q", want)
				}
			}
		case "compare-debt-vs-invest":
			for _, want := range []string{
				`status: Literal["complete"]`,
				`winner: Literal["pay_debt_first", "invest_extra", "tie"]`,
				"netWorthDelta: USD",
				`status: Literal["insufficient_payment", "horizon_exceeded"]`,
				"horizonMonths: None",
				"winner: None",
				"netWorthDelta: None",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("compare-debt-vs-invest: missing %q\n%s", want, text)
				}
			}
		case "compare-roth-conversions":
			for _, want := range []string{
				`status: Literal["evaluated"]`,
				"ordinaryTaxableIncome: USD",
				"federalIncomeTax: USD",
				"deltaFederalIncomeTax: USD",
				"cashAtMonth12: USD",
				"cashAtHorizon: USD",
				"marketplaceNetPremium: NotRequired[Never]",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("compare-roth-conversions: missing %q", want)
				}
			}
		case "compare-retirement-strategy":
			for _, want := range []string{
				"scenario: NotRequired[Never]",
				"household: NotRequired[Never]",
				`status: Literal["complete"]`,
				`status: Literal["insufficient_input", "unsupported"]`,
				`withdrawalOrder: Literal["taxable_first", "pretax_first", "pro_rata"]`,
				`rothConversionCapReason: Literal["none", "bracket", "irmaa", "aca", "annual_cap", "affordability", "pretax_exhausted"]`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("compare-retirement-strategy: missing %q", want)
				}
			}
		case "compare-mortgage-refinance":
			for _, want := range []string{
				"loanId: str",
				"currentBalance: NotRequired[Never]",
				"currentBalance: USD",
				"loanId: NotRequired[Never]",
				`status: Literal["complete"]`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("compare-mortgage-refinance: missing %q", want)
				}
			}
		case "use-budget-cash":
			for _, want := range []string{
				`action: Literal["link", "copy"]`,
				`action: Literal["unlink"]`,
				`action: Literal["status"]`,
				"revision: str",
				`revision: NotRequired[Literal[""]]`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("use-budget-cash: missing %q", want)
				}
			}
		case "save-evidence-ref":
			for _, want := range []string{
				"targetRef: str",
				"fieldPath: str",
				"evidenceDigest: str",
				"class USD(TypedDict):",
				"class CurrencyAmount(TypedDict):",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-evidence-ref: missing %q\n%s", want, text)
				}
			}
		case "discover-missing-evidence":
			for _, want := range []string{
				"affectedCalculations:",
				"requiresVerification: bool",
				"requiresHumanApproval: bool",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("discover-missing-evidence: missing %q\n%s", want, text)
				}
			}
		case "household-state":
			for _, want := range []string{
				"accountRevisions: dict[str, str]",
				"scenarioRevisions: dict[str, str]",
				"budgetCursor: int",
				"reportingCurrency: str",
				"latestQuoteAsOf: NotRequired[str]",
				"bank: ",
				"envelopes: ",
				"loans: ",
				"reviews: ",
				"householdEntities: ",
				"estateInstruments: ",
				"ownershipEdges: ",
				"documents: ",
				"advisors: ",
				"otherAssets: ",
				"insurancePolicies: ",
				"householdMandate: ",
				"changeProposals: ",
				"decisionRecords: ",
				"exceptionStates: ",
				"monthlyCloses: ",
				"dataSources: ",
				"syncCoverages: ",
				"sourceRecords: ",
				"householdGoals: ",
				"householdLifeEvents: ",
				"baselinePlans: ",
				"taxYearPositions: ",
				"privateBusinessK1s: ",
				"evidenceRefs: ",
				"extractionIntakes: ",
				"closePolicy: ",
				"standingAuthorizations: ",
				"standingAuthUsages: ",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("household-state: missing %q", want)
				}
			}
		case "household-changes":
			for _, want := range []string{
				"fullResyncRequired: bool",
				"changedDomains: list[str]",
				"changedScenarioIds: list[str]",
				"removedScenarioIds: list[str]",
				"changedAccountIds: list[str]",
				"removedAccountIds: list[str]",
				"changedBudgetKeys: list[str]",
				"removedBudgetKeys: list[str]",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("household-changes: missing %q", want)
				}
			}
		case "verify-household":
			for _, want := range []string{
				"valid: bool",
				"schemaVersion: int",
				"records: dict[str, int]",
				`Literal["invalid_json", "invalid_key", "orphan_reference", "tombstone_current_mismatch"]`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("verify-household: missing %q\n%s", want, text)
				}
			}
		case "calculate":
			if !strings.Contains(text, "NonNullJson") {
				t.Fatalf("calculate: missing NonNullJson")
			}
		case "audit-log":
			for _, want := range []string{
				"proposalId: NotRequired[str]",
				`RequestViewScope: TypeAlias = Literal["full", "spouse", "cpa", "estate_attorney", "insurance_broker", "executor"]`,
				`RequestVisibilityEffectiveRange = TypedDict("RequestVisibilityEffectiveRange", {`,
				"class RequestVisibilityPolicy(TypedDict):",
				"class ResultScopeProjectionMeta(TypedDict):",
				"viewScope: NotRequired[RequestViewScope]",
				"visibilityPolicy: NotRequired[RequestVisibilityPolicy]",
				"scopeMeta: NotRequired[ResultScopeProjectionMeta]",
				"policyDigest: NotRequired[str]",
				`"change-proposal"`,
				`"close-policy"`,
				`"decision-record"`,
				`"exception-state"`,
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
		case "household-opportunity-brief":
			for _, want := range []string{
				"quietMode: NotRequired[bool]",
				"suppressedCount: int",
				`"exception_snoozed"`,
				`"below_materiality"`,
				`"tax_year_position"`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("household-opportunity-brief: missing %q", want)
				}
			}
		case "stage-change-proposal":
			for _, want := range []string{
				"diffPreview:",
				"sourceDocumentRefId: NotRequired[str]",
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
				"proposalId: str",
				"draft: ",
				"validationErrors: ",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("preview-change-proposal: missing %q\n%s", want, text)
				}
			}
		case "save-decision-record":
			for _, want := range []string{
				"snapshotDigest: str",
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
				"snoozedUntil:",
				`"acknowledged"`,
				`"snoozed"`,
				`"resolved"`,
				"financial: NotRequired[",
				"evidenceSummary: str",
				"autoResolved: NotRequired[bool]",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-exception-state: missing %q\n%s", want, text)
				}
			}
		case "verify-decision-execution":
			for _, want := range []string{
				"paycheckObservations:",
				`"verified"`,
				`"partial"`,
				`"variance_exceeded"`,
				`"overdue"`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("verify-decision-execution: missing %q\n%s", want, text)
				}
			}
		case "monthly-close-status":
			for _, want := range []string{
				`"needs_reconciliation"`,
				`"budget_close"`,
				`"financial_completeness"`,
				"includeCompleteness: NotRequired[bool]",
				"requireFinancialCompleteness: NotRequired[bool]",
				"completenessSummary: NotRequired[",
				"balanceSheet:",
				"changedDomainsSinceClose:",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("monthly-close-status: missing %q\n%s", want, text)
				}
			}
		case "close-month":
			for _, want := range []string{
				"actorEntityId: NotRequired[str]",
				"includeCompleteness: NotRequired[bool]",
				"requireFinancialCompleteness: NotRequired[bool]",
				`"financial_completeness"`,
				"completenessSummary: NotRequired[",
				"snapshotDigest: str",
				"domainDigests:",
				"balanceSheet:",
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
				"missingCoverageRefs:",
				"unexplainedDifference:",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("assess-financial-completeness: missing %q\n%s", want, text)
				}
			}
		case "preview-household-reconciliation":
			for _, want := range []string{
				"dryRun: Literal[True]",
				"applied: Literal[False]",
				"bankTransfersPaired:",
				"crossAccountMatches:",
				"exceptionActions:",
				`"preserved_authorized"`,
				`"auto_resolved"`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("preview-household-reconciliation: missing %q\n%s", want, text)
				}
			}
		case "reconcile-household":
			for _, want := range []string{
				"dryRun: Literal[False]",
				"applied: Literal[True]",
				"closedMonthsProtected: NotRequired[",
				"bankTransfersPaired:",
				"crossAccountMatches:",
				"exceptionActions:",
				"completeness:",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("reconcile-household: missing %q\n%s", want, text)
				}
			}
		case "net-worth-bridge":
			for _, want := range []string{
				"fromDate: str",
				"fromCloseMonth: str",
				"reconciledToCent: Literal[True]",
				"residualBreakdown:",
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
				`paymentStatus: NotRequired[Literal["unpaid", "partial", "paid", "recorded_target_unknown"]]`,
				`paidAmount: NotRequired[USD]`,
				`remainingAmount: NotRequired[USD]`,
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("household-deadlines: missing %q\n%s", want, text)
				}
			}
		case "check-paycheck-pace":
			for _, want := range []string{
				"useTaxYearPosition: NotRequired[bool]",
				"taxYearPositionApplied:",
				"hydratedFields:",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("check-paycheck-pace: missing %q\n%s", want, text)
				}
			}
		case "evaluate-tax-loss-harvesting":
			for _, want := range []string{
				"useTaxYearPosition: NotRequired[bool]",
				"taxYearPositionApplied:",
				"hydratedFields:",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("evaluate-tax-loss-harvesting: missing %q\n%s", want, text)
				}
			}
		case "household-graph":
			for _, want := range []string{
				`RequestViewScope: TypeAlias = Literal["full", "spouse", "cpa", "estate_attorney", "insurance_broker", "executor"]`,
				`RequestVisibilityEffectiveRange = TypedDict("RequestVisibilityEffectiveRange", {`,
				"class RequestVisibilityPolicy(TypedDict):",
				`class ResultScopeProjectionMeta(TypedDict):`,
				"visibilityPolicy: NotRequired[RequestVisibilityPolicy]",
				"policyDigest: NotRequired[str]",
				`ResultViewScope | Literal["custom"]`,
				"graphDigest: str",
				"scopeMeta: ResultScopeProjectionMeta",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("household-graph: missing %q\n%s", want, text)
				}
			}
		case "export-packet":
			for _, want := range []string{
				`RequestViewScope: TypeAlias = Literal["full", "spouse", "cpa", "estate_attorney", "insurance_broker", "executor"]`,
				`RequestVisibilityEffectiveRange = TypedDict("RequestVisibilityEffectiveRange", {`,
				"class RequestVisibilityPolicy(TypedDict):",
				`class ResultScopeProjectionMeta(TypedDict):`,
				"visibilityPolicy: NotRequired[RequestVisibilityPolicy]",
				"policyDigest: NotRequired[str]",
				`ResultViewScope | Literal["custom"]`,
				"packetDigest: str",
				`kind: Literal["spouse"]`,
				`kind: Literal["cpa"]`,
				"taxYear: NotRequired[Never]",
				"scenario: NotRequired[Never]",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("export-packet: missing %q\n%s", want, text)
				}
			}
		case "save-baseline-plan":
			for _, want := range []string{
				`budgetCashMode: Literal["live_budget_cash", "latest_monthly_close", "none"]`,
				`incomeSource: Literal["budget_recurring", "assumption_only"]`,
				"assumptionsReviewedAt: str",
				"horizonMonths: int",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-baseline-plan: missing %q\n%s", want, text)
				}
			}
		case "evaluate-baseline-plan":
			for _, want := range []string{
				"assumptionsStale: bool",
				"observedBalanceSheet:",
				"assumptionsDigest: str",
				"observationsDigest: str",
				"integrityDigest: str",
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
				"baselineSummary:",
				"sourceProjections:",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("evaluate-goal-feasibility: missing %q\n%s", want, text)
				}
			}
		case "save-tax-year-position":
			for _, want := range []string{
				"priorYearSafeHarbor:",
				"carryforwards:",
				"estimatedTaxPayments:",
				"withholdingSnapshots:",
				"estimatedCurrentYearFederalTax:",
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
				"capitalAccount:",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("save-private-business-k1: missing %q\n%s", want, text)
				}
			}
		case "project-tax-year-position":
			for _, want := range []string{
				`"before_wash_sale_adjustments"`,
				"privateBusinesses:",
				"capitalGains:",
				"safeHarbor:",
				"unsupportedBoundaries:",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("project-tax-year-position: missing %q\n%s", want, text)
				}
			}
			if strings.Contains(text, "uri:") || strings.Contains(text, `"uri"`) {
				t.Fatalf("project-tax-year-position Python output must be URI-free:\n%s", text)
			}
		}
	}

	// AC-4: No database side effects.
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("ops python opened or created a household database", err)
	}

	// AC-5: Byte-for-byte determinism across repeated runs.
	for _, opName := range []string{"forecast", "set-opening-cash"} {
		var first, again bytes.Buffer
		args := []string{"--db", db, "ops", "python", opName}
		for _, buf := range []*bytes.Buffer{&first, &again} {
			if err := (cli.Config{}).Run(t.Context(), args, nil, buf); err != nil {
				t.Fatal(opName, err)
			}
		}
		if !bytes.Equal(first.Bytes(), again.Bytes()) {
			t.Fatalf("%s: expected byte-for-byte deterministic output", opName)
		}
		if !strings.HasPrefix(first.String(), "# PlanFi operation "+opName+". Generated from the installed CLI.\n") {
			t.Fatalf("%s: unexpected header: %q", opName, first.String()[:min(80, first.Len())])
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("direct ops python opened or created a household database", err)
	}

	// AC-4: Error handling in --json mode.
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
		res, err := command(t, cli.Config{}, db, "", append([]string{"ops", "python"}, tail...)...)
		if err == nil || res.Error == nil || res.Error.Code != "invalid_input" {
			t.Fatalf("ops python %v: got res=%+v err=%v", tail, res, err)
		}
	}

	// AC-4: Help commands.
	for _, helpArgs := range [][]string{
		{"help", "ops", "python"},
		{"ops", "help", "python"},
		{"ops", "python", "--help"},
		{"ops", "python", "-h"},
		{"ops", "help"},
	} {
		var out bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), helpArgs, nil, &out); err != nil {
			t.Fatalf("help %v failed: %v", helpArgs, err)
		}
		if !strings.Contains(out.String(), "python NAME | -all | -domain DOMAIN") {
			t.Fatalf("help %v missing 'python NAME | -all | -domain DOMAIN': %s", helpArgs, out.String())
		}
	}

	// AC-1: Bundled -all mode.
	t.Run("bundled-all", func(t *testing.T) {
		var first, again bytes.Buffer
		args := []string{"--db", db, "ops", "python", "-all"}
		for _, buf := range []*bytes.Buffer{&first, &again} {
			if err := (cli.Config{}).Run(t.Context(), args, nil, buf); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(first.Bytes(), again.Bytes()) {
			t.Fatal("expected byte-for-byte deterministic -all output")
		}
		text := first.String()
		if !strings.HasPrefix(text, "# PlanFi operations (all). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected -all header: %q", text[:min(120, len(text))])
		}
		for _, want := range []string{
			"from __future__ import annotations",
			"from typing import Generic, Literal, Never, NotRequired, TypeAlias, TypedDict, TypeVar",
			`TRequest = TypeVar("TRequest")`,
			`TResult = TypeVar("TResult")`,
			"class USD(TypedDict):",
			"class CurrencyAmount(TypedDict):",
			`ErrorDetail = TypedDict("ErrorDetail", {`,
			"class SuccessResponse(TypedDict, Generic[TResult]):",
			"class ErrorResponse(TypedDict):",
			"OperationResponse: TypeAlias = SuccessResponse[TResult] | ErrorResponse",
			"class OperationSpec(TypedDict, Generic[TRequest, TResult]):",
			`OperationMap = TypedDict("OperationMap", {`,
			"OperationName: TypeAlias = Literal[",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("-all output missing %q", want)
			}
		}
		if count := strings.Count(text, `Plan = TypedDict("Plan", {`); count != 1 {
			t.Fatalf("expected deduplicated Plan once, got %d", count)
		}
		if count := strings.Count(text, "class USD(TypedDict):"); count != 1 {
			t.Fatalf("expected deduplicated class USD(TypedDict): once, got %d", count)
		}
		if count := strings.Count(text, "class CurrencyAmount(TypedDict):"); count != 1 {
			t.Fatalf("expected deduplicated class CurrencyAmount(TypedDict): once, got %d", count)
		}
		if strings.Contains(text, "ForecastRequestPlan") {
			t.Fatal("expected shared Plan to be deduplicated instead of ForecastRequestPlan")
		}
		for _, op := range catalog {
			entry := `    "` + op.Name + `": OperationSpec[`
			if !strings.Contains(text, entry) {
				t.Fatalf("-all OperationMap missing entry for %s", op.Name)
			}
			if !strings.Contains(text, `"`+op.Name+`"`) {
				t.Fatalf("-all OperationName missing %s", op.Name)
			}
		}
		var jsonText string
		raw := mustCommand(t, cli.Config{}, db, "", "ops", "python", "-all")
		if err := json.Unmarshal(raw, &jsonText); err != nil {
			t.Fatal(err)
		}
		if jsonText != strings.TrimSuffix(text, "\n") {
			t.Fatal("--json ops python -all should wrap the exact trimmed raw text")
		}
		if _, err := os.Stat(db); !os.IsNotExist(err) {
			t.Fatal("ops python -all opened or created a household database", err)
		}
	})

	// AC-2: Bundled -domain mode.
	t.Run("bundled-domains", func(t *testing.T) {
		var forecastCatalog []struct{ Name string }
		if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog", "-domain", "forecast"), &forecastCatalog); err != nil {
			t.Fatal(err)
		}
		var forecastOut bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "python", "-domain", "forecast"}, nil, &forecastOut); err != nil {
			t.Fatal(err)
		}
		forecastText := forecastOut.String()
		if !strings.HasPrefix(forecastText, "# PlanFi operations (domain: forecast). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected forecast domain header: %q", forecastText[:min(120, len(forecastText))])
		}
		if count := strings.Count(forecastText, `Plan = TypedDict("Plan", {`); count != 1 {
			t.Fatalf("expected forecast domain bundle to emit Plan once, got %d", count)
		}
		for _, op := range forecastCatalog {
			if !strings.Contains(forecastText, `    "`+op.Name+`": OperationSpec[`) {
				t.Fatalf("forecast bundle missing %s", op.Name)
			}
		}
		if strings.Contains(forecastText, `"budget-records"`) {
			t.Fatal("forecast bundle should not include budget-records")
		}

		var quotesCatalog []struct{ Name string }
		if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog", "-domain", "quotes"), &quotesCatalog); err != nil {
			t.Fatal(err)
		}
		var quotesOut bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "python", "-domain", "quotes"}, nil, &quotesOut); err != nil {
			t.Fatal(err)
		}
		quotesText := quotesOut.String()
		if !strings.HasPrefix(quotesText, "# PlanFi operations (domain: quotes). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected quotes domain header: %q", quotesText[:min(120, len(quotesText))])
		}
		if containsTopLevelSymbol(quotesText, "Plan") {
			t.Fatal("quotes domain bundle must not emit unused Plan type")
		}
		if containsTopLevelSymbol(quotesText, "CurrencyAmount") {
			t.Fatal("quotes domain bundle must not emit unused CurrencyAmount type")
		}
		for _, op := range quotesCatalog {
			if !strings.Contains(quotesText, `    "`+op.Name+`": OperationSpec[`) {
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
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "python", "-domain", "governance"}, nil, &govOut); err != nil {
			t.Fatal(err)
		}
		govText := govOut.String()
		if !strings.HasPrefix(govText, "# PlanFi operations (domain: governance). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected governance domain header: %q", govText[:min(120, len(govText))])
		}
		if containsTopLevelSymbol(govText, "Plan") {
			t.Fatal("governance domain bundle must not emit unused Plan type")
		}
		if containsTopLevelSymbol(govText, "CurrencyAmount") {
			t.Fatal("governance domain bundle must not emit unused CurrencyAmount type")
		}
		for _, op := range govCatalog {
			if !strings.Contains(govText, `    "`+op.Name+`": OperationSpec[`) {
				t.Fatalf("governance bundle missing %s", op.Name)
			}
		}
		if strings.Contains(govText, `"budget-records"`) {
			t.Fatal("governance bundle should not include budget-records")
		}

		var closeCatalog []struct{ Name string }
		if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog", "-domain", "close"), &closeCatalog); err != nil {
			t.Fatal(err)
		}
		if len(closeCatalog) != 12 {
			t.Fatalf("close catalog len = %d, want 12", len(closeCatalog))
		}
		var closeOut bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "python", "-domain", "close"}, nil, &closeOut); err != nil {
			t.Fatal(err)
		}
		closeText := closeOut.String()
		if !strings.HasPrefix(closeText, "# PlanFi operations (domain: close). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected close domain header: %q", closeText[:min(120, len(closeText))])
		}
		if containsTopLevelSymbol(closeText, "Plan") {
			t.Fatal("close domain bundle must not emit unused Plan type")
		}
		for _, op := range closeCatalog {
			if !strings.Contains(closeText, `    "`+op.Name+`": OperationSpec[`) {
				t.Fatalf("close bundle missing %s", op.Name)
			}
		}
		if strings.Contains(closeText, `"budget-records"`) {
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
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "python", "-domain", "sources"}, nil, &sourcesOut); err != nil {
			t.Fatal(err)
		}
		sourcesText := sourcesOut.String()
		if !strings.HasPrefix(sourcesText, "# PlanFi operations (domain: sources). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected sources domain header: %q", sourcesText[:min(120, len(sourcesText))])
		}
		if containsTopLevelSymbol(sourcesText, "Plan") {
			t.Fatal("sources domain bundle must not emit unused Plan type")
		}
		for _, op := range sourcesCatalog {
			if !strings.Contains(sourcesText, `    "`+op.Name+`": OperationSpec[`) {
				t.Fatalf("sources bundle missing %s", op.Name)
			}
		}
		if strings.Contains(sourcesText, `"budget-records"`) {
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
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "python", "-domain", "goals"}, nil, &goalsOut); err != nil {
			t.Fatal(err)
		}
		goalsText := goalsOut.String()
		if !strings.HasPrefix(goalsText, "# PlanFi operations (domain: goals). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected goals domain header: %q", goalsText[:min(120, len(goalsText))])
		}
		if !containsTopLevelSymbol(goalsText, "Plan") {
			t.Fatal("goals domain bundle must emit Plan once")
		}
		for _, op := range goalsCatalog {
			if !strings.Contains(goalsText, `    "`+op.Name+`": OperationSpec[`) {
				t.Fatalf("goals bundle missing %s", op.Name)
			}
		}
		if strings.Contains(goalsText, `"budget-records"`) {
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
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "python", "-domain", "tax"}, nil, &taxOut); err != nil {
			t.Fatal(err)
		}
		taxText := taxOut.String()
		if !strings.HasPrefix(taxText, "# PlanFi operations (domain: tax). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected tax domain header: %q", taxText[:min(120, len(taxText))])
		}
		if containsTopLevelSymbol(taxText, "Plan") {
			t.Fatal("tax domain bundle must not emit unused Plan type")
		}
		for _, op := range taxCatalog {
			if !strings.Contains(taxText, `    "`+op.Name+`": OperationSpec[`) {
				t.Fatalf("tax bundle missing %s", op.Name)
			}
		}
		if strings.Contains(taxText, `"budget-records"`) {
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
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "python", "-domain", "evidence"}, nil, &evidenceOut); err != nil {
			t.Fatal(err)
		}
		evidenceText := evidenceOut.String()
		if !strings.HasPrefix(evidenceText, "# PlanFi operations (domain: evidence). Generated from the installed CLI.\n") {
			t.Fatalf("unexpected evidence domain header: %q", evidenceText[:min(120, len(evidenceText))])
		}
		if containsTopLevelSymbol(evidenceText, "Plan") {
			t.Fatal("evidence domain bundle must not emit unused Plan type")
		}
		for _, op := range evidenceCatalog {
			if !strings.Contains(evidenceText, `    "`+op.Name+`": OperationSpec[`) {
				t.Fatalf("evidence bundle missing %s", op.Name)
			}
		}
		if strings.Contains(evidenceText, `"budget-records"`) {
			t.Fatal("evidence bundle should not include budget-records")
		}
		if _, err := os.Stat(db); !os.IsNotExist(err) {
			t.Fatal("ops python -domain opened or created a household database", err)
		}
	})
}

func containsTopLevelSymbol(src, name string) bool {
	return strings.Contains(src, "class "+name+"(TypedDict):") ||
		strings.Contains(src, name+" = TypedDict(") ||
		strings.Contains(src, name+": TypeAlias =")
}

func TestPythonSyntaxAndRuntime(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	// Require Python 3.11+ for typing.Never and typing.NotRequired.
	if out, err := exec.CommandContext(t.Context(), python, "-c", "import sys; sys.exit(0 if sys.version_info >= (3, 11) else 1)").CombinedOutput(); err != nil {
		t.Skipf("python3 < 3.11 (%s): %v", strings.TrimSpace(string(out)), err)
	}

	db := filepath.Join(t.TempDir(), "unopened.sqlite")
	var catalog []struct{ Name string }
	if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog"), &catalog); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	for _, op := range catalog {
		var buf bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), []string{"--db", db, "ops", "python", op.Name}, nil, &buf); err != nil {
			t.Fatalf("%s: %v", op.Name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, op.Name+".py"), buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// Also emit bundled outputs (-all, -domain forecast, -domain quotes) and expected catalog JSON.
	bundleDir := t.TempDir()
	bundles := []struct {
		file    string
		args    []string
		catArgs []string
	}{
		{"all.py", []string{"--db", db, "ops", "python", "-all"}, []string{"ops", "catalog"}},
		{"forecast.py", []string{"--db", db, "ops", "python", "-domain", "forecast"}, []string{"ops", "catalog", "-domain", "forecast"}},
		{"quotes.py", []string{"--db", db, "ops", "python", "-domain", "quotes"}, []string{"ops", "catalog", "-domain", "quotes"}},
		{"governance.py", []string{"--db", db, "ops", "python", "-domain", "governance"}, []string{"ops", "catalog", "-domain", "governance"}},
		{"close.py", []string{"--db", db, "ops", "python", "-domain", "close"}, []string{"ops", "catalog", "-domain", "close"}},
		{"sources.py", []string{"--db", db, "ops", "python", "-domain", "sources"}, []string{"ops", "catalog", "-domain", "sources"}},
		{"goals.py", []string{"--db", db, "ops", "python", "-domain", "goals"}, []string{"ops", "catalog", "-domain", "goals"}},
		{"tax.py", []string{"--db", db, "ops", "python", "-domain", "tax"}, []string{"ops", "catalog", "-domain", "tax"}},
		{"evidence.py", []string{"--db", db, "ops", "python", "-domain", "evidence"}, []string{"ops", "catalog", "-domain", "evidence"}},
		{"packets.py", []string{"--db", db, "ops", "python", "-domain", "packets"}, []string{"ops", "catalog", "-domain", "packets"}},
		{"documents.py", []string{"--db", db, "ops", "python", "-domain", "documents"}, []string{"ops", "catalog", "-domain", "documents"}},
	}
	expectedOps := make(map[string][]string, len(bundles))
	for _, b := range bundles {
		var buf bytes.Buffer
		if err := (cli.Config{}).Run(t.Context(), b.args, nil, &buf); err != nil {
			t.Fatalf("%s: %v", b.file, err)
		}
		if err := os.WriteFile(filepath.Join(bundleDir, b.file), buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		var subCatalog []struct{ Name string }
		if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", b.catArgs...), &subCatalog); err != nil {
			t.Fatal(err)
		}
		names := make([]string, len(subCatalog))
		for i, op := range subCatalog {
			names[i] = op.Name
		}
		expectedOps[b.file] = names
	}
	expectedJSON, err := json.Marshal(expectedOps)
	if err != nil {
		t.Fatal(err)
	}
	expectedPath := filepath.Join(bundleDir, "expected.json")
	if err := os.WriteFile(expectedPath, expectedJSON, 0600); err != nil {
		t.Fatal(err)
	}

	script := `
import ast, json, pathlib, sys, typing
root = pathlib.Path(sys.argv[1])
bundle_root = pathlib.Path(sys.argv[2])
expected_ops = json.loads((bundle_root / "expected.json").read_text(encoding="utf-8"))

files = sorted(root.glob("*.py"))
assert files, "no generated python files"
for path in files:
    src = path.read_text(encoding="utf-8")
    ast.parse(src, filename=path.name)
    ns = {}
    exec(compile(src, path.name, "exec"), ns)
    for sym in ("Request", "Result", "Response", "ErrorDetail", "SuccessResponse", "ErrorResponse"):
        assert sym in ns, f"{path.name}: missing {sym}"

# Spot-check TypedDict runtime keys and NotRequired hints.
soc = {}
exec(compile((root / "set-opening-cash.py").read_text(encoding="utf-8"), "set-opening-cash.py", "exec"), soc)
assert soc["USD"].__required_keys__ == frozenset({"currency", "amount"}), soc["USD"].__required_keys__
hints = typing.get_type_hints(soc["Request"], globalns=soc, localns=soc, include_extras=True)
assert set(hints.keys()) == {"amount", "date", "revision"}, hints
assert typing.get_origin(hints["revision"]) is typing.NotRequired, hints["revision"]
assert typing.get_origin(hints["amount"]) is None and hints["amount"] is soc["USD"], hints["amount"]

hcr = {}
exec(compile((root / "household-currency-report.py").read_text(encoding="utf-8"), "household-currency-report.py", "exec"), hcr)
assert hcr["CurrencyAmount"].__required_keys__ == frozenset({"currency", "amount"})

# Validate bundled -all, -domain forecast, and -domain quotes modules.
for bundle_name, ops_list in expected_ops.items():
    path = bundle_root / bundle_name
    src = path.read_text(encoding="utf-8")
    tree = ast.parse(src, filename=bundle_name)
    seen = set()
    for node in tree.body:
        if isinstance(node, ast.ClassDef):
            assert node.name not in seen, f"{bundle_name}: duplicate top-level symbol {node.name}"
            seen.add(node.name)
        elif isinstance(node, ast.AnnAssign) and isinstance(node.target, ast.Name):
            assert node.target.id not in seen, f"{bundle_name}: duplicate top-level symbol {node.target.id}"
            seen.add(node.target.id)
        elif isinstance(node, ast.Assign):
            for tgt in node.targets:
                if isinstance(tgt, ast.Name):
                    assert tgt.id not in seen, f"{bundle_name}: duplicate top-level symbol {tgt.id}"
                    seen.add(tgt.id)
    ns = {}
    exec(compile(src, bundle_name, "exec"), ns)
    for sym in ("ErrorDetail", "SuccessResponse", "ErrorResponse", "OperationResponse", "OperationSpec", "OperationMap", "OperationName"):
        assert sym in ns, f"{bundle_name}: missing {sym}"
    assert ns["ErrorDetail"].__required_keys__ == frozenset({"code", "message"}), bundle_name
    assert ns["ErrorDetail"].__optional_keys__ == frozenset({"path", "pointer", "source", "line", "column"}), bundle_name
    if "list-quotes" in ops_list:
        assert ns["ListQuotesRequest"].__optional_keys__ == frozenset({"symbols"}), bundle_name
        assert ns["ListQuotesRequest"].__required_keys__ == frozenset(), bundle_name
    for sym_name, sym_obj in ns.items():
        if typing.is_typeddict(sym_obj):
            td_hints = typing.get_type_hints(sym_obj, globalns=ns, localns=ns, include_extras=True)
            expected_opt = frozenset(k for k, h in td_hints.items() if typing.get_origin(h) is typing.NotRequired)
            expected_req = frozenset(td_hints.keys()) - expected_opt
            assert sym_obj.__optional_keys__ == expected_opt, (bundle_name, sym_name, sym_obj.__optional_keys__, expected_opt)
            assert sym_obj.__required_keys__ == expected_req, (bundle_name, sym_name, sym_obj.__required_keys__, expected_req)
    op_hints = typing.get_type_hints(ns["OperationMap"], globalns=ns, localns=ns, include_extras=True)
    assert set(op_hints.keys()) == set(ops_list), (bundle_name, set(op_hints.keys()) ^ set(ops_list))
    assert ns["OperationMap"].__required_keys__ == frozenset(ops_list), bundle_name
    assert set(typing.get_args(ns["OperationName"])) == set(ops_list), bundle_name
    if "USD" in ns:
        assert ns["USD"].__required_keys__ == frozenset({"currency", "amount"}), bundle_name
        assert ns["USD"].__optional_keys__ == frozenset(), bundle_name
    if "CurrencyAmount" in ns:
        assert ns["CurrencyAmount"].__required_keys__ == frozenset({"currency", "amount"}), bundle_name
        assert ns["CurrencyAmount"].__optional_keys__ == frozenset(), bundle_name
    if bundle_name == "all.py":
        assert "Plan" in ns and "USD" in ns and "CurrencyAmount" in ns, bundle_name
    elif bundle_name == "forecast.py":
        assert "Plan" in ns and "USD" in ns, bundle_name
    elif bundle_name == "quotes.py":
        assert "Plan" not in ns and "CurrencyAmount" not in ns, bundle_name
    elif bundle_name == "governance.py":
        assert "Plan" not in ns and "CurrencyAmount" not in ns and "USD" in ns, bundle_name
        assert {"StageChangeProposalRequest", "CommitChangeProposalResult", "SaveDecisionRecordRequest", "SaveExceptionStateRequest", "VerifyDecisionExecutionResult"}.issubset(ns), bundle_name
    elif bundle_name == "packets.py":
        assert ns["ScopeProjectionMeta"].__optional_keys__ == frozenset({"policyDigest"}), bundle_name
        assert ns["ScopeProjectionMeta"].__required_keys__ == frozenset({"viewScope", "policyOmittedDomains", "authorizationBoundaryNotice"}), bundle_name
        assert {"ViewScope", "ScopeProjectionMeta", "VisibilityPolicy", "VisibilityEffectiveRange"}.issubset(ns), bundle_name
    elif bundle_name == "documents.py":
        assert ns["ScopeProjectionMeta"].__optional_keys__ == frozenset({"policyDigest"}), bundle_name
        assert ns["ScopeProjectionMeta"].__required_keys__ == frozenset({"viewScope", "policyOmittedDomains", "authorizationBoundaryNotice"}), bundle_name
        assert {"ViewScope", "ScopeProjectionMeta", "VisibilityPolicy", "VisibilityEffectiveRange"}.issubset(ns), bundle_name
`
	if out, err := exec.CommandContext(t.Context(), python, "-c", script, dir, bundleDir).CombinedOutput(); err != nil {
		t.Fatalf("python3 validation failed:\n%s\n%v", string(out), err)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("ops python opened or created a household database", err)
	}
}

func TestOpsPythonCompareRetirementStrategy(t *testing.T) {
	db := filepath.Join(t.TempDir(), "unopened.sqlite")
	var text string
	raw := mustCommand(t, cli.Config{}, db, "", "ops", "python", "compare-retirement-strategy")
	if err := json.Unmarshal(raw, &text); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# PlanFi operation compare-retirement-strategy. Generated from the installed CLI.",
		"scenario: NotRequired[Never]",
		"household: NotRequired[Never]",
		`status: Literal["complete"]`,
		`status: Literal["insufficient_input", "unsupported"]`,
		"Response: TypeAlias = SuccessResponse | ErrorResponse",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("compare-retirement-strategy python missing %q", want)
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("ops python opened household database", err)
	}
	if python, err := exec.LookPath("python3"); err == nil {
		if err := exec.CommandContext(t.Context(), python, "-c", "import sys; sys.exit(0 if sys.version_info >= (3, 11) else 1)").Run(); err == nil {
			target := filepath.Join(t.TempDir(), "compare_retirement_strategy.py")
			if err := os.WriteFile(target, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
			check := `import ast, pathlib, sys
src = pathlib.Path(sys.argv[1]).read_text(encoding="utf-8")
ast.parse(src, filename="compare_retirement_strategy.py")
ns = {}
exec(compile(src, "compare_retirement_strategy.py", "exec"), ns)
for sym in ("Request", "Result", "Response", "USD"):
    assert sym in ns, sym
`
			if out, err := exec.CommandContext(t.Context(), python, "-c", check, target).CombinedOutput(); err != nil {
				t.Fatalf("python3 check failed:\n%s\n%v", out, err)
			}
		}
	}
}
