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
				"revision: int",
				"revision: NotRequired[Literal[0]]",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("use-budget-cash: missing %q", want)
				}
			}
		case "household-state":
			for _, want := range []string{
				"accountRevisions: dict[str, int]",
				"scenarioRevisions: dict[str, int]",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("household-state: missing %q", want)
				}
			}
		case "calculate":
			if !strings.Contains(text, "NonNullJson") {
				t.Fatalf("calculate: missing NonNullJson")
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

	// AC-3: Error handling in --json mode.
	for _, tail := range [][]string{{}, {"typo"}, {"budget-month", "extra"}} {
		res, err := command(t, cli.Config{}, db, "", append([]string{"ops", "python"}, tail...)...)
		if err == nil || res.Error == nil || res.Error.Code != "invalid_input" {
			t.Fatalf("ops python %v: got res=%+v err=%v", tail, res, err)
		}
	}

	// AC-3: Help commands.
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
		if !strings.Contains(out.String(), "python NAME") {
			t.Fatalf("help %v missing 'python NAME': %s", helpArgs, out.String())
		}
	}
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

	script := `
import ast, pathlib, sys
root = pathlib.Path(sys.argv[1])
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
import typing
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
`
	if out, err := exec.CommandContext(t.Context(), python, "-c", script, dir).CombinedOutput(); err != nil {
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
