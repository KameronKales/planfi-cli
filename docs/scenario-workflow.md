# Save, edit and compare investment scenarios

An application can keep a baseline and any number of alternatives in one household. Each scenario has its own integer revision starting at 1. Fetch a revision when opening an editor and send it with the next edit, fork or archive. A successful edit or archive returns the new revision. A failed write leaves the previous version intact.

## Try a saved alternative

The following shell session requires PlanFi and jq. It creates an isolated temporary SQLite household from the bundled example, raises the monthly stock contribution by $100.07 and compares twelve projected months. The standalone CLI can run every operation below using JSON on stdin.

```sh
export PLANFI_DB="$(mktemp -d)/household.sqlite"
ops() { planfi --json ops "$@" | jq -e 'if .ok then .result else error(.error.message) end'; }

planfi ops example | jq '{scenario:"baseline",plan}' | ops create-scenario
echo '{}' | ops list-scenarios

baseline=$(echo '{"scenario":"baseline"}' | ops get-scenario)
echo "$baseline" | jq '{source:.scenario,target:"higher-saving",revision}' | ops fork-scenario

alternative=$(echo '{"scenario":"higher-saving"}' | ops get-scenario)
echo "$alternative" | jq '{
  scenario, revision, path:"stocks.monthlyContribution",
  value:{currency:"USD",amount:"400.07"}
}' | ops edit-scenario
echo '{"baseline":"baseline","alternative":"higher-saving","months":12}' | ops compare-scenarios
echo '{"scenario":"higher-saving"}' | ops extract-scenario

echo '{"scenario":"higher-saving"}' | ops get-scenario |
  jq '{scenario,revision}' | ops archive-scenario
echo '{"includeArchived":true}' | ops list-scenarios
```

The extra $100.07 per month increases closing net worth by $1,228.12 at month 12. The comparison includes each scenario’s closing net worth, total spending required, funded and unmet, and the first unmet spending month when one occurs. Positive `alternativeMinusBaseline.closingNetWorth` means the alternative finishes ahead. Positive `alternativeMinusBaseline.unmetSpending` means it leaves more spending unfunded. Use `ops saved-forecast` with the scenario and horizon to inspect individual months.

## Call from Go

Open a household with `planning.Open` or pass a store to `planning.WithStore`. In a handler accepting a saved scenario ID, fetch the record and use its revision to create an alternative. The example below assumes the source already exists.

```go
func compareSaving(ctx context.Context, h *planning.Household, source string) (planning.ForecastComparison, error) {
    record, err := h.GetScenario(ctx, source)
    if err != nil {
        return planning.ForecastComparison{}, err
    }
    fork, err := h.ForkScenario(ctx, source, "higher-saving", record.Revision)
    if err != nil {
        return planning.ForecastComparison{}, err
    }
    _, err = h.EditScenario(ctx, fork.Scenario, fork.Revision,
        "stocks.monthlyContribution", planning.USDFromCents(40007))
    if err != nil {
        return planning.ForecastComparison{}, err
    }
    return h.CompareScenarios(ctx, source, fork.Scenario, 12)
}
```

| Operation | Go method | Result |
| --- | --- | --- |
| `list-scenarios` | `ListScenarios(ctx, includeArchived)` | ID-ordered summaries with current revisions. An empty household returns an empty list. |
| `get-scenario` | `GetScenario(ctx, id)` | Stored canonical plan, ID, name, revision, archive status and optional Budget selector. |
| `extract-scenario` | `ExtractScenario(ctx, id)` | A portable active plan with any linked Budget cash resolved to its current observed amount. |
| `fork-scenario` | `ForkScenario(ctx, source, target, revision)` | An independent scenario at revision 1. Cash linked to Budget at the source becomes a dated snapshot. |
| `edit-scenario` | `EditScenario(ctx, id, revision, path, value)` | The revised summary. The same fields, units and value validation apply as in a standalone plan. |
| `compare-scenarios` | `CompareScenarios(ctx, baseline, alternative, months)` | Funding and balance outcomes for both plans over one horizon. Both use the same household snapshot. |
| `archive-scenario` | `ArchiveScenario(ctx, id, revision)` | A read-only scenario, hidden from active lists. Fetch its original assumptions by ID or include archived entries when listing. |

Paths can name an object member or an existing array index, such as `earners.0.retirementAge`. To initialize an optional object or array, edit that whole field with its canonical value. Editing a linked scenario’s independent cash leaves the Budget link in place. The link continues to control its forecast until the user unlinks it. Exported plans contain household assumptions. A forecast receipt also captures local market inputs and verified results for exact replay. [Forecast receipts](operations-forecasts.md#keep-a-forecast-receipt)

An outdated revision returns JSON code `revision_conflict`, or a Go error matching `planning.ErrRevisionConflict`. Fetch the current record and reconcile the requested change before retrying. Writes to other scenarios and changes to underlying Budget balances leave this revision alone. A cash-source change on this scenario advances its revision. Archived IDs remain reserved. Forecasting an archived ID returns `not_found`, and attempting to create or fork onto an existing ID returns `already_exists`.
