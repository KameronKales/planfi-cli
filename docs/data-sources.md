# Planning data sources

The binary includes historical investment returns, tax rules and short-term rental estimates. Run `planfi data sources` for the available commands. Ordinary calculations use local data. An explicit refresh retrieves a feed once. With `-watch`, the refresh command stays in the foreground until you stop it.

| Data | Original planner | CLI |
| --- | --- | --- |
| Index and bond history | The browser planner processed Robert Shiller’s historical price, dividend, inflation and interest-rate series. | Real monthly equity returns and estimated real bond interest income are embedded. You can replace the history using a file or refresh it through a supported provider. See the [market-data guide](market-data.md) and [data notices](../THIRD-PARTY-NOTICES). |
| Individual securities | The browser build fetched stock data through Alpaca. | Enter a USD quote, load a file, or explicitly refresh through a provider. The CLI shows saved observations and their sources. See the [market-data guide](market-data.md). |
| US tax and related statutory figures | PlanFi maintained a year-indexed, cited registry alongside federal and state formulas, plus independent numerical conformance tests. | Reviewed tax tables ship with the executable and work offline. Run `planfi data tax` to see supported calculation years and the available figures. |
| Short-term rental markets | PlanFi curated 108 US markets from published reports including AirROI, AirDNA, Rabbu and Airbtics. Some records combine several sources or use estimates. The browser input form looked up a location and applied its nightly rate and occupancy. | The binary contains those dated records. A local snapshot or an explicitly selected HTTPS feed can add cities or replace individual market estimates. |

## Use a rental market in a calculation

Start with an example property, then apply a city’s market assumptions for one calculation.

```sh
planfi invest example str-calculator > property.json
planfi invest calculate -rental-location "Wilmington, NC" str-calculator property.json
```

The result contains `metrics` and `marketInputs`. The latter shows the nightly rate in USD, occupied fraction, any suggested property type, the matching method, source and observation date. Your property file remains available for manual scenarios. Unknown or ambiguous locations return an error. Add a state abbreviation to distinguish cities with the same name. To inspect a record before calculating, run the lookup routine.

```sh
echo '["Wilmington, NC"]' | planfi invest routine str-market-data.lookupSTRMarket -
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

Each import replaces the previous imported snapshot as one transaction. Imported records take precedence over bundled records for the same city and state. Other bundled cities remain available. Optional fields include `aliases`, `sourceUrl` (an HTTPS citation), `seasonalityNote`, `confidence` (`low`, `medium`, `high`) and `propertyTypeHint` (`beach`, `mountain`, `city`, `suburban`). The calculator keeps the property’s own type when the market supplies no hint. Zero occupancy is an observation and must be written explicitly.

To change rental vendors, have your vendor or adapter produce this JSON format. Use your own HTTPS endpoint in place of the example address. The record-level `source`, `sourceUrl` and `asOf` describe each observation. The retrieval timestamp describes the latest successful import.

```sh
planfi data rentals -provider json -url https://example.org/planfi/rentals.json -watch 24h
```

The bundled records retain their original report attribution, dates and confidence labels. Publicly accessible report pages and commercial feeds have their own terms. Review the source-specific terms before redistributing third-party observations. The project’s code license covers its code.

## Inspect tax coverage and citations

```sh
planfi data tax
planfi data tax standard_deduction 2026 single
planfi data tax rmd_uniform_lifetime 2025 75
planfi data tax savers_credit 2026 single 30000
```

The release reports rules version `2026.0` and calculation year 2026. Some individual statutory figures also have entries for 2024, 2025, 2030 or 2033. Check the specific parameter and year you intend to use. Each lookup returns the value, its statutory status, the citation and a source locator. Bracket lookups also return the selected range. Their lower bound is inclusive, their upper bound exclusive, and a null upper bound means unbounded.

The federal registry traces figures to IRS revenue procedures and notices, statutes, SSA and CMS publications. For example, federal ordinary-income brackets and deductions use the IRS annual inflation adjustment, retirement contributions use the applicable IRS notice, and the Uniform Lifetime Table comes from IRS Publication 590-B. The original PlanFi implementation kept source locators and separately verified numerical fixtures in `tax-figures-sources.ts` and `tax-figures-conformance.test.ts`. [IRS Revenue Procedure 2025-32](https://www.irs.gov/pub/irs-drop/rp-25-32.pdf) · [IRS Notice 2025-67](https://www.irs.gov/pub/irs-drop/n-25-67.pdf) · [IRS Publication 590-B, Appendix B](https://www.irs.gov/publications/p590b)

State income-tax calculations have separate filing-status brackets and surcharge rules from the original PlanFi `state-tax.ts` module, whose source comments cite state tax departments and the Tax Foundation. The public tax lookup above exposes the statutory registry. Use `planfi invest fields state-tax` and the state calculator for state planning estimates.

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
