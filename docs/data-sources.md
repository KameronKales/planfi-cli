# Planning data sources

The binary includes historical investment returns, tax rules and short-term rental estimates. Run `planfi data sources` for the available commands. Ordinary calculations use local data. An explicit refresh retrieves a feed once. With `-watch`, the refresh command stays in the foreground until you stop it.

| Data | Original planner | CLI |
| --- | --- | --- |
| Index and bond history | The browser planner processed Robert Shiller’s historical price, dividend, inflation and interest-rate series. | Real monthly equity returns and estimated real bond interest income are embedded. You can replace the history using a file or refresh it through a supported provider. See the [market-data guide](market-data.md) and [data notices](../THIRD-PARTY-NOTICES). |
| Individual securities | The browser build fetched stock data through Alpaca. | Enter a USD quote, load a file, or explicitly refresh through a provider. The CLI shows saved observations and their sources. See the [market-data guide](market-data.md). |
| US tax and related statutory figures | PlanFi maintained a year-indexed, cited registry alongside federal and state formulas, plus independent numerical conformance tests. | Reviewed tax tables ship with the executable and work offline. Run `planfi data tax` to see supported calculation years and the available figures. |
| Short-term rental markets | The earlier browser app used a commercial-source market catalog. | The release includes one fictional Sample Harbor example, authored by PlanFi. Supply nightly rates and occupancy directly or import a dataset you have permission to use. |

## Use a rental market in a calculation

Start with an example property, then apply a city’s market assumptions for one calculation.

```sh
planfi invest example str-calculator > property.json
planfi invest calculate -rental-location "Sample Harbor, NC" str-calculator property.json
```

The result contains `metrics` and `marketInputs`. The latter shows the nightly rate in USD, occupied fraction, any suggested property type, the matching method, source and observation date. Your property file remains available for manual scenarios. Unknown or ambiguous locations return an error. Add a state abbreviation to distinguish cities with the same name. To inspect a record before calculating, run the lookup routine.

```sh
echo '["Sample Harbor, NC"]' | planfi invest routine str-market-data.lookupSTRMarket -
```

### Supply your own rental data

Save the following synthetic example as `rentals.json`. The `schemaVersion` applies to the rental feed format. Required fields for each US city are `city`, `state`, `adr` (USD per occupied night), `occupancy` (0 to 1), `source` and `asOf` (year, year-month or date).

```json
{
  "schemaVersion": 1,
  "markets": [
    {
      "city": "Sample Harbor",
      "state": "NC",
      "adr": 120,
      "occupancy": 0.5,
      "source": "Example property survey",
      "asOf": "2026-11",
      "category": "beach",
      "confidence": "medium"
    }
  ]
}
```

```sh
planfi data rentals -file rentals.json
planfi data rentals
planfi invest calculate -rental-location "Sample Harbor, NC" str-calculator property.json
planfi data rentals -reset
```

Each import replaces the previous imported snapshot as one transaction. Imported records take precedence over bundled records for the same city and state. The bundled Sample Harbor example remains available unless you override it. Optional fields include `aliases`, `sourceUrl` (an HTTPS citation), `seasonalityNote`, `confidence` (`low`, `medium`, `high`) and `propertyTypeHint` (`beach`, `mountain`, `city`, `suburban`). The calculator keeps the property’s own type when the market supplies no hint. Zero occupancy is an observation and must be written explicitly.

To change rental vendors, have your vendor or adapter produce this JSON format. Use your own HTTPS endpoint in place of the example address. The record-level `source`, `sourceUrl` and `asOf` describe each observation. The retrieval timestamp describes the latest successful import.

```sh
planfi data rentals -provider json -url https://example.org/planfi/rentals.json -watch 24h
```

PlanFi licenses its fictional example under the project MIT license. For real observations, retain the source and date and check your provider’s redistribution terms.

## Inspect tax coverage and citations

```sh
planfi data tax
planfi data tax standard_deduction 2026 single
planfi data tax amt_phaseout_start 2026 mfj
planfi data tax mortgage_acquisition_debt_limit 2026 single
planfi data tax charitable_agi_floor_rate 2026
planfi data tax rmd_uniform_lifetime 2025 75
planfi data tax savers_credit 2026 single 30000
```

The 2026 statutory registry also exposes the enacted federal AMT, real-estate, mortgage, and supplemental-withholding parameters through `planfi data tax` (alongside the existing `amt_exemption`, `salt_cap`, `salt_phaseout_*`, `niit_*`, `ltcg_*`, and `capital_loss_ordinary_limit` figures):

- **Alternative Minimum Tax (`2026`):** `amt_phaseout_start` (`single`, `mfj`, `mfs`, `hoh`), `amt_phaseout_rate` (50%), `amt_28_breakpoint` (`single`, `mfj`, `mfs`, `hoh`), `amt_rate_low` (26%), and `amt_rate_high` (28%) per Pub. L. 119-21 §70107, IRC §55, and IRS Rev. Proc. 2025-32 §2.11.
- **Mortgage & real estate (`2026`, statutorily unindexed):** `mortgage_acquisition_debt_limit` (`single`, `mfj`, `mfs`, `hoh`; $750,000 / $375,000 MFS per IRC §163(h)(3)(F)(i)(II) and Pub. L. 119-21 §70108), `section_121_exclusion_cap` (`single`, `mfj`, `mfs`, `hoh`; $250,000 / $500,000 MFJ per IRC §121(b)(1)-(2)), and `unrecaptured_1250_max_rate` (25% per IRC §1(h)(1)(E)).
- **Supplemental wage withholding (`2026`, statutorily unindexed):** `supplemental_withholding_threshold` ($1,000,000), `supplemental_withholding_rate_low` (22%), and `supplemental_withholding_rate_high` (37%) per Treas. Reg. §31.3402(g)-1(a)(7) and IRS Pub. 15.
- **Charitable giving & itemized deduction cap (`2026`, OBBBA / IRC §170 & §68, statutorily unindexed):** `charitable_non_itemizer_cash_limit` (`single`, `mfj`, `mfs`, `hoh`; $1,000 / $2,000 MFJ for direct cash gifts to public charities only, excluding DAFs, per Pub. L. 119-21 §70424 and IRC §170(p)), `charitable_agi_floor_rate` (0.5% AGI floor on itemized charitable contributions per Pub. L. 119-21 §70425 and IRC §170(b)(1)(I)), `charitable_cash_agi_limit` (60% AGI cash ceiling per Pub. L. 119-21 §70425 and IRC §170(b)(1)(G)), `charitable_ltcg_property_agi_limit` (30% AGI appreciated LTCG property ceiling per IRC §170(b)(1)(C)), `charitable_carryforward_years` (5-year carryforward window per IRC §170(d)(1)), and `itemized_deduction_cap_numerator` / `itemized_deduction_cap_denominator` (`2`/`37` top-bracket itemized reduction capping tax benefit at 35% per Pub. L. 119-21 §70111 and IRC §68(a)).
- **Aged & enhanced senior deductions (`2026`, all four filing statuses):** `additional_aged_standard_deduction` (`single` and `hoh` $2,050; `mfj` and `mfs` $1,650 per IRS Rev. Proc. 2025-32) and `senior_deduction_phaseout_start` (`single` and `hoh` $75,000; `mfj` $150,000; `mfs` statutorily ineligible per Pub. L. 119-21 §70103).
- **Paycheck, 401(k) catch-up & Additional Medicare Tax (`2026`):** `super_catchup_401k_60_63` ($11,250 for ages 60–63 per SECURE 2.0 Act §109 / IRC §414(v)(2)(E) and IRS Notice 2025-67), `roth_catchup_fica_wage_threshold` ($150,000 prior-year FICA wage threshold for mandatory Roth catch-up per SECURE 2.0 Act §603 / IRC §414(v)(7) and IRS Notice 2025-67), `qualified_plan_compensation_limit` ($360,000 per IRC §401(a)(17) and IRS Notice 2025-67), `additional_medicare_tax_rate` (0.9% per IRC §3101(b)(2)), and `additional_medicare_tax_threshold` (`single` $200,000; `mfj` $250,000; `mfs` $125,000; `hoh` $200,000; statutorily unindexed per IRC §3101(b)(2)).

The monthly initial grace-year limits are one twelfth of the applicable annual limit, $2,040 or $5,430 in 2026. [SSA monthly rule](https://www.ssa.gov/benefits/retirement/planner/rule.html)

The 2026 `ss_earnings_test_exempt` record exposes the existing published limits as numeric fields. `value` is the below-FRA annual amount and `attainmentYearLimit` is the annual limit for earnings before the FRA month in the attainment year. [SSA annual exempt amounts](https://www.ssa.gov/oact/cola/rtea.html)

This source revision reports rules version `2026.7` and calculation year 2026. Some individual statutory figures also have entries for 2024, 2025, 2027, 2030 or 2033. Check the specific parameter and year you intend to use. Each lookup returns the value, its statutory status, the citation and a source locator. Bracket lookups also return the selected range. Their lower bound is inclusive, their upper bound exclusive, and a null upper bound means unbounded.

The federal registry traces figures to IRS revenue procedures and notices, statutes, SSA and CMS publications. For example, federal ordinary-income brackets and deductions use the IRS annual inflation adjustment, retirement contributions use the applicable IRS notice, and the Uniform Lifetime Table comes from IRS Publication 590-B. The original PlanFi implementation kept source locators and separately verified numerical fixtures in `tax-figures-sources.ts` and `tax-figures-conformance.test.ts`. [IRS Revenue Procedure 2025-32](https://www.irs.gov/pub/irs-drop/rp-25-32.pdf) · [IRS Notice 2025-67](https://www.irs.gov/pub/irs-drop/n-25-67.pdf) · [IRS Publication 590-B, Appendix B](https://www.irs.gov/publications/p590b)

Year-selectable calculators report `meta.tax_year` and `meta.rules_version`. A year outside `supportedTaxYears` produces `invalid_input`. For `state-tax`, omit the tax year. Its result identifies `meta.year_basis` as `fixed_schedule` and `meta.state_rules_version` as `state-estimates-v1`. For example, its California single-filer thresholds follow the 2024 Schedule X. Multi-state, relocation and cash-flow estimates can use both federal and state rules, and identify the state edition separately. The healthcare edition pins 2026 coverage to the 2025 HHS poverty guidelines. The federal subsidy uses Rev. Proc. 2025-25. Those rules stay fixed in later projected years. [IRS](https://www.irs.gov/irb/2025-32_IRB) · [HHS](https://www.govinfo.gov/content/pkg/FR-2025-01-17/pdf/2025-01218.pdf) [California Franchise Tax Board, 2024 Schedule X](https://www.ftb.ca.gov/forms/2024/2024-540-booklet.html)

State income-tax calculations have separate filing-status brackets and surcharge rules from the original PlanFi `state-tax.ts` module, whose source comments cite state tax departments and the Tax Foundation. The public tax lookup above exposes the statutory registry. Use `planfi invest fields state-tax` and the state calculator for state planning estimates.

### Versioned 2026 state income tax schedules (`us-state-income-2026.1`)

`internal/statetax` ships compiled-in, immutable 2026 state income tax schedules (edition `us-state-income-2026.1`) evaluated offline with checked integer-cent `math/big` arithmetic for opt-in `compare-roth-conversions` (`single` and `married_joint`):

- **Florida (`FL`, election `full_year_fl`):** `$0.00` individual state personal income tax (`stateBaselineTaxableIncome` is not accepted). [Florida Department of Revenue FAQ 1466](https://floridarevenue.com/faq/Pages/FAQDetails.aspx?FAQID=1466)
- **Massachusetts (`MA`, election `full_year_ma_ordinary_fully_taxable`):** `5%` Part B ordinary income tax plus `4%` surtax on taxable income above `$1,107,750` for 2026 (`T(x) = 5% × x + 4% × max(0, x - $1,107,750)`, each annual liability rounded once half away from zero before taking `T(B + C) - T(B)`). Callers supply annual MA taxable income before conversion (`stateBaselineTaxableIncome`, including explicit `$0.00`) and confirm full-year sole-state residency, zero unrecovered MA-taxed IRA contributions, dollar-for-dollar conversion inclusion, no unused deductions/credits/low-income relief, and separately funded baseline MA tax. [Massachusetts DOR Tax Rates](https://www.mass.gov/info-details/tax-rates) · [M.G.L. c. 62 §4(d)](https://malegislature.gov/Laws/GeneralLaws/PartI/TitleIX/Chapter62/Section4) · [MA 2026 4% Surtax Threshold](https://www.mass.gov/info-details/massachusetts-4-surtax-on-taxable-income) · [MA DOR IRA Conversions](https://www.mass.gov/info-details/tax-treatment-of-non-government-pensions) · [MA No Tax Status & Limited Income Credit](https://www.mass.gov/info-details/no-tax-status-and-limited-income-credit)
- **Fail-closed scope boundary:** Unmodeled states, years outside 2026, legacy plan-level state fields, and inapplicable situations declared via `stateTaxElection: "other"` (such as part-year residency, unrecovered MA IRA basis, or local income taxes) return `status: "unsupported"` (`state_tax` or `unsupported_tax_year`) and keep `"state_tax"` in `exclusions[]`.

For living-owner IRA distributions, the Joint and Last Survivor Table comes from 26 CFR §1.401(a)(9)-9(d), effective for distribution calendar years beginning in 2022. The bundled rows cover all supported owner distribution ages and spouse ages 0 through 120 and over. Publication 590-B specifies the January 1 and sole-beneficiary tests. One published discrepancy matters: for owner 90 and spouse 76, the federal regulation lists 14.7 while Publication 590-B’s HTML lists 14.8. PlanFi uses the regulation’s 14.7. The pinned Owl 2026.11.19 benchmark assumes a married couple has reciprocal sole-beneficiary designations. PlanFi requires an explicit account election. [Federal table](https://www.govinfo.gov/content/pkg/CFR-2025-title26-vol6/xhtml/CFR-2025-title26-vol6-sec1-401a9-9.html) · [IRS Publication 590-B](https://www.irs.gov/publications/p590b)

## Maintain a tax rules release

1. Start from the applicable primary publication. Locate the effective year, filing status, table or section, units and any sunset provision. Record a source locator and statutory status for each changed figure.
2. Update the [versioned tax table](../internal/specialist/tax-rules-2026.json). It contains the scalar and bracketed statutory figures, the Uniform Lifetime Table, the federal ordinary-income brackets, a source directory, and engine coverage metadata. A null `high` or `upTo` is an open-ended bracket. Preserve prior populated years when adding a figure.
3. Review the consuming formulas and the `federal_tax_*`, `state_tax_*` and `tax_limits_*` sections of `internal/specialist/calculations_gen.go`. State tables, special tax treatments and year-specific consumers have their own logic. Raise the calculation year only after those paths implement that year. Update the rules version and any user-facing coverage information.
4. Record independent expected amounts in [the conformance fixture](../testdata/tax-conformance.json) after checking the publication. Cover affected filing statuses, boundary transitions, the highest bracket and unpopulated inputs. The tests compare scalar figures, Uniform Lifetime ages and bracket samples and check that every registry entry has coverage and a source locator.
5. Run the tests, inspect the public lookup and run an affected calculator on either side of each changed boundary. Ship the reviewed data in a versioned binary.

```sh
go test ./internal/specialist -run 'TestReviewedTaxRules|TestFederalOrdinaryBracketBoundary'
go test ./...
planfi data tax
```

An installed CLI receives revised tax rules with a release upgrade. Quote, history and rental feeds supply observations through their respective adapters.

The `fdic_standard_deposit_insurance_amount` figure supplies the 2026 cash ladder's principal coverage limit for one depositor at one insured bank in a single ownership category. [12 USC § 1821(a)(1)](https://www.govinfo.gov/link/uscode/12/1821)

The single-life SEPP calculator uses the Table 4 mortality probabilities for ages 0 through 120. The registry exposes each age under `sepp_mortality_probability`. The decision bench checks the published age-50 annuity example. [IRS Table 4](https://www.irs.gov/irb/2020-49_IRB) · [IRS worked example](https://www.irs.gov/retirement-plans/substantially-equal-periodic-payments)

Medicare 2026 uses the Part B premium and Part D adjustment tables in the registry. [SSA 2026 tables](https://secure.ssa.gov/poms.nsf/lnx/0601101020)

### Workplace and HSA forecast rules (2026.6)

The U.S. household projection models direct pretax 401(k) and HSA balances from the previous December 31. Contribution limits stay at their 2026 edition for later projection years. Employee contributions move household cash into the account. Employer deposits add outside assets. Supply payroll cash and ordinary income after applicable exclusions or deductions. An HSA qualified reimbursement returns cash for an expense the household already paid after establishing the HSA. A separate cash expense belongs in the household only when the modeled period includes its payment.

| Modeled decision | Rule and scope | Primary source |
| --- | --- | --- |
| Payroll contributions to a current 401(k) | Regular deferrals across an owner's plans have a $24,500 annual cap. Employee plus employer additions at the same employer are limited to the lesser of eligible compensation and $72,000. The supported plan is a standard pretax plan. Roth elections, SIMPLE plans, controlled groups, catch-ups, after-tax basis and special post-separation compensation require separate treatment. | [IRS Notice 2025-67](https://www.irs.gov/pub/irs-drop/n-25-67.pdf) · [IRS 401(k) contribution limits](https://www.irs.gov/retirement-plans/plan-participant-employee/retirement-topics-401k-and-profit-sharing-plan-contribution-limits) |
| Current versus former employer withdrawals | A former plan can distribute pretax money after separation. Before 59½ the additional tax is 10% unless separation occurred in or after the calendar year the employee reached age 55. Current-plan voluntary withdrawals require age 59½ and explicit plan permission. Disability, public safety, hardship, rollover and other special elections require separate evaluation. | [IRS general 401(k) distribution rules](https://www.irs.gov/retirement-plans/plan-participant-employee/401k-resource-guide-plan-participants-general-distribution-rules) |
| Required workplace distributions | Each 401(k) computes its own obligation from its prior December balance and the IRS Uniform Lifetime Table. Ordinary withdrawals from that plan count toward its obligation. The model pays the remainder in December. An eligible current employer plan may permit a still-working deferral until the year of the supplied retirement date. The projection includes final payroll in the separation month and treats distributions at that month end as post-separation. The applicable beginning age is 73 for a person born in 1951–1959 and 75 for a person born in 1960 or later. A former employer's plan or a more-than-5% owner must begin payments at the statutory age. The projection assumes ordinary lifetime RMDs, excluding inherited plans, younger-spouse joint tables and first-year April deferral. | [IRS RMD FAQs](https://www.irs.gov/retirement-plans/retirement-plan-and-ira-required-minimum-distributions-faqs) · [IRS Uniform Lifetime Table, Pub. 590-B Appendix B](https://www.irs.gov/publications/p590b) |
| HSA contribution room | Self-only coverage allows $4,400 for 2026 and family coverage $8,750. Age 55 by year end adds $1,000. Count eligible months and aggregate employee and employer deposits across all the owner's HSAs. Eligibility requires qualifying coverage and absence of disqualifying coverage including Medicare enrollment. Supply the eligible month count using first-day-of-month status. Two married owners can elect a 2026 spousal allocation and declare first-day monthly coverage. Jointly eligible family months are shared equally or by agreement. Each spouse’s prorated age-55 catch-up stays with that owner. The regular monthly method excludes the last-month rule and its testing period. Without this election, a family-coverage contributor must supply the household’s only modeled HSA contributions. The read-only `compare-hsa-strategy` operation reuses these same 2026 `hsa_contribution_limit` and `hsa_catchup` figures with floor monthly proration. | [IRS Rev. Proc. 2025-19, section 2.01](https://www.irs.gov/pub/irs-drop/rp-25-19.pdf) · [IRS Publication 969, Health Savings Accounts](https://www.irs.gov/publications/p969) |
| HSA distributions | The caller identifies qualified expenses after HSA establishment, including eligible spouse/dependent expenses, without prior reimbursement or deduction. Other distributions produce ordinary income and an additional 20% tax before age 65. Age 65 removes the additional tax only. The supported accounts belong to living owners and exclude disability and death exceptions. | [IRS Publication 969, distributions from an HSA](https://www.irs.gov/publications/p969) |

When the plan supplies a household IRA federal filing unit, taxable workplace and HSA amounts use its progressive brackets and elected deductions. A standalone benefit account projection uses the caller's assumed marginal rate. In the shared 2026 test, $48,900 of taxable base income and a $1,000 IRA distribution leave $500 of headroom at 12%. A further $4,000 nonqualified HSA distribution incurs $830 of ordinary tax. Reimbursing $4,000 of qualified costs from the same account incurs $0. [2026 IRS ordinary brackets, section 4.01](https://www.irs.gov/pub/irs-drop/rp-25-32.pdf)

The 2026.7 edition adds published 2027 CMS Part B and D premium tables. Medicare premium years have their own lookback and edition in the household forecast. Federal income tax calculations continue to use the reviewed 2026 brackets. [CMS 2027 Medicare premiums](https://www.cms.gov/newsroom/fact-sheets/2027-medicare-parts-b-premiums-deductibles)

## Currency precision for foreign statements

The built-in currency codes and decimal places use ISO 4217 List One from the maintenance agency SIX, edition published September 17, 2026. PlanFi uses entries with a numeric minor unit (0, 2, 3 or 4). Examples include whole JPY, two EUR decimals and three KWD decimals. Precious-metal codes and other entries without numeric minor units are outside this edition’s valuation contract. Use the ordinary USD account balance for US dollars. When updating this reference, compare the currency and minor-unit fields in the official edition and keep historical valuation receipts available. [SIX List One](https://www.six-group.com/dam/download/financial-information/data-center/iso-currrency/lists/list-one.xml)

The application supplies each exchange rate and its source directly. The reported rate always means quote-currency units per one base-currency unit. A USD-base rate is divided into the native quantity using exact rational arithmetic before rounding the resulting USD amount. PlanFi stores the original strings and quote date; it makes no external rate request. The rate accepts up to 20 integer digits and 12 fractional digits. The resulting reported USD amount must fit signed 64-bit cents. [Foreign statement valuation](invest-brokerage.md#show-a-foreign-statement-in-usd)

## Get exchange rates for a household

With a CLI built from this revision, choose the currencies your household uses. The European Central Bank publishes currency units per euro on working days. Refresh the latest published observations once:

```sh
planfi --db household.sqlite data exchange-rates -currencies USD,GBP
```

For spending dated earlier in the month, use an inclusive range. A weekend has no new publication. To use a previously downloaded ECB XML document offline, supply its filename or use `-file -` for stdin. The first command below contacts the ECB. The second uses the [fictional two-day feed](../examples/ecb-household-rates.xml) and its own example household.

```sh
planfi --db household.sqlite data exchange-rates -currencies USD,GBP -from 2026-01-02 -through 2026-01-30
planfi --db example.sqlite data exchange-rates -file ecb-household-rates.xml -currencies USD,GBP -from 2026-01-08 -through 2026-01-09
```

The example imports four observations. On January 8, USD 120 ÷ 1.20 USD/EUR × 0.80 GBP/EUR gives GBP 80.00. On January 9 the GBP rate is 0.75 and the same balance is GBP 75.00. Repeating the same import leaves the stored rates intact. The ECB rates are indicative reference rates. For a purchase or settlement at a bank’s actual rate, record that separately with its source. The command fetches public reference data and uses the household database locally. [ECB reference rates and XML downloads](https://www.ecb.europa.eu/stats/policy_and_exchange_rates/euro_reference_exchange_rates/html/index.en.html) · [ECB copyright and reuse](https://www.ecb.europa.eu/services/disclaimer/html/index.en.html)

## Household financial data sources and normalized ingestion

For continuous multi-source household maintenance (aggregators, brokerage/bank statement exports, payroll feeds, and valuation observers) without coupling PlanFi to any provider or storing credentials, use the seven typed `sources` operations (`save-data-source`, `get-data-source`, `list-data-sources`, `archive-data-source`, `record-sync-coverage`, `ingest-normalized-batch`, and `assess-source-coverage`):

- **Canonical account binding without duplication:** Register one or more `DataSource` records binding external accounts to canonical `SourceTargetRef` IDs (`bank:*`, `card:*`, `account:*`, `loan:*`, `property:*`, `other:*`, `grant:*`, `entity:*`) with declared domains (`balances`, `transactions`, `holdings`, `tax_lots`, `statements`, `liabilities`, `payroll`, `prices`), strict per-domain `authorityRank` precedence (`1` = highest), `valuationPolicy` (`observed`, `derived`, `estimated`, `manual_attested`), and freshness thresholds (`maxStaleDays`).
- **Distinguishing verified no-activity from staleness and gaps:** Record per-source, per-domain watermarks with `ops record-sync-coverage` and evaluate readiness with `ops assess-source-coverage`. A clean `no_activity` sync (`newRecordCount: 0`) within `stalenessDays <= maxStaleDays` stays `fresh: true, ready: true`; one day past the cutoff turns `stale`. A `partial_failure` preserves prior `coveredThrough` and `lastSuccessfulSyncAt`, and disjoint sync windows surface exact uncovered calendar-day gaps (`incomplete_history`) until an overlapping backfill (`allowBackfill: true`) coalesces them.
- **Pending-to-posted segregation, `PayrollSourceBreakdown`, and fail-closed intake:** `ops ingest-normalized-batch` is registered with `householdAccess: "action-dependent"`: strict boolean `dryRun: true` executes read-only under SQLite `mode=ro` (permitted in both direct CLI and default read-only `planfi mcp` with zero database mutation), while `dryRun: false`, omitted, non-boolean, or malformed requests fail closed with `write_not_permitted` under default read-only `planfi mcp` and require `--allow-writes` to commit. Pending bank authorizations and pending brokerage orders stay strictly outside settled balances, reconciliations, tax lots, and net worth bridges until promoted to `posted` or `expired`. Payroll observations retain an additive `payrollBreakdown` (`PayrollSourceBreakdown`, still `SourceRecordSchemaVersion = 1`) preserving itemized `grossPay`, `netPay`, taxes, `preTaxRetirement`, `rothRetirement`, `hsaContribution`, `healthInsurance`, and `otherDeductions` so whole-household reconciliation can match direct-from-payroll 401(k)/HSA `InvestmentFlow`s and net bank deposits without double-counting. Mutated posted records, lower-authority balance disagreements, liability mismatches, and exact-cent payroll deduction contradictions fail closed and roll back the entire batch atomically.
- **Feeding whole-household completeness and reconciliation:** Persisted A1 `SyncCoverage` watermarks, pending `SourceRecord` counts/amounts, and `PayrollSourceBreakdown` records feed directly into `ops assess-financial-completeness`, `ops preview-household-reconciliation`, `ops reconcile-household`, and the opt-in C7 `financial_completeness` monthly-close gate (`monthly-close-status` / `close-month`). Unbound accounts, internal gaps, failed syncs, stale watermarks (`stalenessDays > maxStaleDays`), and pending settlements classify explicitly as `missing_coverage`, `stale`, `awaiting_sync`, or `awaiting_settlement` rather than silently passing as `complete_reconciled`. See the [whole-household reconciliation walkthrough](walkthroughs/household-reconciliation.md) (`planfi guide example household-reconciliation`) and [close operations reference](operations.md#close).
- **Composing A1 authority ranks with C11 field-level evidence and document intake:** Registered A1 `DataSource` `authorityRank` bindings and `SourceRecord.FieldProvenance` entries compose directly with the 11 `evidence`-domain operations (`save-evidence-ref`, `verify-evidence-ref`, `assess-evidence-conflicts`, `resolve-evidence-conflict`, `intake-document-extraction`, `discover-missing-evidence`, and read/archive counterparts). Quantitative non-legal disagreements between active A1 `observed` sources resolve deterministically by strictly lowest `authorityRank` (`authority_resolvable`), while legal/insurance/tax/beneficiary, `manual_attested`, and unverified OCR/LLM conflicts enforce explicit human approval with zero weight given to advisory `modelConfidenceBps`. External document-extraction agents submit normalized payloads across 8 profiles via `ops intake-document-extraction` (forcing any attached A1 `previewNormalizedBatch` to read-only `dryRun: true` and staging C1–C5 mutations strictly through C6 `ChangeProposal`), and `ops discover-missing-evidence` composes A1 `AssessSourceCoverage` read-only across `cash_ingestion` and `retirement_tax` without leaking local URIs or advisor PII. See the [field-level evidence walkthrough](walkthroughs/field-level-evidence-intake.md) (`planfi guide example field-level-evidence-intake`) and [evidence operations reference](operations.md#evidence).
- **Zero credentials in household files & offline adapter verification:** Every A1 write enforces `planning.ValidateNoCredentialMaterial` to reject credential URLs (`https://user:pass@...`), Bearer/API tokens, private keys, and BIP-39 seed phrases without echoing them. External Go adapters stay outside `planfi-cli` and validate their normalized payloads offline via `planning.ValidateNormalizedBatchOffline` and the 8-check `planning.VerifyAdapterContract` suite. See the [sources operation reference](operations.md#sources), [integration guide](integration.md#validate-external-go-adapters-offline-planningverifyadaptercontract), [storage schema v21](storage.md#a1-financial-data-sources-sync-coverage-and-source-records-schema-v21), and the [worked offline walkthrough](walkthroughs/data-source-ingestion.md) (`planfi guide example data-source-ingestion`).
