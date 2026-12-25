# Tax-year financial position and private-business K-1 evidence

PlanFi tracks a household's persistent tax-year financial position (`TaxYearPosition/v1`, SQLite migration `023.sql`, `storage.Version = 23`) and private-business pass-through Schedule K-1 / capital-account evidence (`PrivateBusinessK1/v1`, SQLite migration `024.sql`, `storage.Version = 24`, sequenced after A1 `021.sql` and C10 `022.sql`). A single read-only snapshot projection (`ops project-tax-year-position`) unites persisted tax-year anchors, Schedule K-1s, brokerage realized gains/dividends/interest, IRC §6654 safe-harbor targets, HSA/equity/real-estate/account-flow evidence, and strictly URI-free tax-year `DocumentRef/v1.1` summaries.

Run `planfi guide tax-year-position` to read this guide offline from the installed binary.

## Store tax-year anchors, estimated payments, and Schedule K-1s

Start with a fresh temporary database so you never touch a real household file. The sequence below records a tax-year `DocumentRef/v1.1` (`kind: "k1"`, `taxYear: 2026`), an active `private_business` `OtherAsset` (`cedar-lp`), 2025 and 2026 final Form 1065 Schedule K-1s with exact-cent Item L capital-account rollforwards (`$125,000.00` -> `$155,750.00`), and a 2026 `TaxYearPosition` anchored at the `$150,000.01` MFJ IRC §6654 110% boundary.

```sh
db="$(mktemp -d)/household.sqlite"

# 1. Record an active private-business asset and a tax-year K-1 document reference.
printf '%s\n' '{"effectiveAt":"2025-01-01","payload":{"id":"cedar-lp","kind":"private_business","name":"Cedar Operating LP","valuationUsd":{"currency":"USD","amount":"500000.00"},"valuedAsOf":"2025-12-31"}}' \
  | planfi --db "$db" --json ops save-other-asset

printf '%s\n' '{"effectiveAt":"2027-03-15","payload":{"id":"doc-k1-cedar-2026","kind":"k1","title":"Cedar Operating LP 2026 Schedule K-1","uri":"file:///vault/cedar-2026-k1.pdf","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","effectiveDate":"2027-03-15","taxYear":2026,"linkedRefs":["other:cedar-lp"]}}' \
  | planfi --db "$db" --json ops save-document-ref

# 2. Persist 2025 and 2026 final Form 1065 Schedule K-1s with exact-cent Item L rollforward:
#    $125,000.00 + $10,000.00 + $56,200.75 - $450.75 - $35,000.00 = $155,750.00.
printf '%s\n' '{"effectiveAt":"2026-03-15","payload":{"id":"k1-cedar-2025","assetId":"cedar-lp","taxYear":2025,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{"ordinaryBusinessIncome":{"currency":"USD","amount":"30000.00"},"distributions":{"currency":"USD","amount":"15000.00"}},"capitalAccount":{"method":"tax_basis","beginningCapital":{"currency":"USD","amount":"110000.00"},"contributions":{"currency":"USD","amount":"0.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"30000.00"},"distributions":{"currency":"USD","amount":"15000.00"},"endingCapital":{"currency":"USD","amount":"125000.00"}}}}' \
  | planfi --db "$db" --json ops save-private-business-k1

printf '%s\n' '{"effectiveAt":"2027-03-15","payload":{"id":"k1-cedar-2026","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{"ordinaryBusinessIncome":{"currency":"USD","amount":"48250.50"},"guaranteedPayments":{"currency":"USD","amount":"12000.00"},"interestIncome":{"currency":"USD","amount":"410.25"},"ordinaryDividends":{"currency":"USD","amount":"1200.00"},"qualifiedDividends":{"currency":"USD","amount":"950.00"},"netLongTermCapitalGain":{"currency":"USD","amount":"6340.00"},"distributions":{"currency":"USD","amount":"35000.00"},"federalTaxWithheld":{"currency":"USD","amount":"1500.00"},"stateTaxWithheld":{"currency":"USD","amount":"800.00"},"stateCode":"CA"},"capitalAccount":{"method":"tax_basis","beginningCapital":{"currency":"USD","amount":"125000.00"},"contributions":{"currency":"USD","amount":"10000.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"56200.75"},"otherIncreaseDecrease":{"currency":"USD","amount":"-450.75"},"distributions":{"currency":"USD","amount":"35000.00"},"endingCapital":{"currency":"USD","amount":"155750.00"}},"documentRefIds":["doc-k1-cedar-2026"]}}' \
  | planfi --db "$db" --json ops save-private-business-k1

# 3. Persist the 2026 TaxYearPosition (prior-year AGI $150,000.01 -> 110% = $44,000.00 target).
printf '%s\n' '{"effectiveAt":"2027-01-15","payload":{"taxYear":2026,"filingStatus":"married_joint","priorYearSafeHarbor":{"returnFiled":true,"agi":{"currency":"USD","amount":"150000.01"},"totalTax":{"currency":"USD","amount":"40000.00"}},"carryforwards":{"shortTermCapitalLoss":{"currency":"USD","amount":"0.00"},"longTermCapitalLoss":{"currency":"USD","amount":"0.00"}},"estimatedCurrentYearFederalTax":{"currency":"USD","amount":"52000.00"},"withholdingSnapshots":[{"id":"w2-2026-dec","source":"w2","jurisdiction":"federal","asOf":"2026-12-31","taxWithheld":{"currency":"USD","amount":"32500.00"}}],"estimatedTaxPayments":[{"id":"fed-q1","jurisdiction":"federal","quarter":1,"paymentDate":"2026-04-15","amount":{"currency":"USD","amount":"3000.00"}},{"id":"fed-q2","jurisdiction":"federal","quarter":2,"paymentDate":"2026-06-15","amount":{"currency":"USD","amount":"3000.00"}},{"id":"fed-q3","jurisdiction":"federal","quarter":3,"paymentDate":"2026-09-15","amount":{"currency":"USD","amount":"3000.00"}},{"id":"fed-q4","jurisdiction":"federal","quarter":4,"paymentDate":"2027-01-15","amount":{"currency":"USD","amount":"1000.00"}}],"documentRefIds":["doc-k1-cedar-2026"]}}' \
  | planfi --db "$db" --json ops save-tax-year-position

# 4. Project before vs. on the cross-year Q4 2027-01-15 cutoff.
#    At 2026-12-31: federal withholding $34,000.00 ($32,500 W-2 + $1,500 K-1) + Q1-Q3 $9,000.00
#    = $43,000.00 -> safeHarborMet: false, safeHarborShortfall: $1,000.00.
printf '%s\n' '{"taxYear":2026,"asOf":"2026-12-31"}' \
  | planfi --db "$db" --json ops project-tax-year-position

#    At 2027-01-15: Q4 $1,000.00 is included -> totalFederalPayments: $44,000.00,
#    safeHarborMet: true, capitalContinuityDelta: $0.00, CA state evidence $800.00,
#    unsupportedBoundaries includes state_tax_liability_unsupported, and documents omit file:/// URIs.
printf '%s\n' '{"taxYear":2026,"asOf":"2027-01-15"}' \
  | planfi --db "$db" --json ops project-tax-year-position
```

Every write enforces optimistic concurrency (`expectedRevision`), active `DocumentRef` / `OtherAsset` references, exact-cent rollforward identity (`beginning + contributions + currentYearNetIncomeLoss + otherIncreaseDecrease - distributions == ending`), entity-form rules (`s_corp_1120s` enforces a `$0.00` IRC §1367 stock-basis floor and rejects `guaranteedPayments > $0.00`; `trust_estate_1041` rejects `capitalAccount`, `guaranteedPayments`, `section1231Gain`, and `section179Deduction`; `qualifiedDividends <= ordinaryDividends` under IRC §1(h)(11)), and offline secret-material rejection.

## Opt-in hydration for paycheck pace and tax-loss harvesting

Existing callers remain byte-identical by default (`useTaxYearPosition` omitted or `false`). Passing `useTaxYearPosition: true` alongside `asOf` hydrates omitted or zero caller fields from one consistent read snapshot while preserving explicit caller overrides:

```sh
db="$(mktemp -d)/household.sqlite"

printf '%s\n' '{"effectiveAt":"2026-07-01","payload":{"taxYear":2026,"filingStatus":"married_joint","priorYearSafeHarbor":{"returnFiled":true,"agi":{"currency":"USD","amount":"300000.00"},"totalTax":{"currency":"USD","amount":"55000.00"}},"carryforwards":{"shortTermCapitalLoss":{"currency":"USD","amount":"0.00"},"longTermCapitalLoss":{"currency":"USD","amount":"0.00"}},"estimatedCurrentYearFederalTax":{"currency":"USD","amount":"65000.00"},"estimatedTaxPayments":[{"id":"fed-q1","jurisdiction":"federal","quarter":1,"paymentDate":"2026-04-15","amount":{"currency":"USD","amount":"4000.00"}},{"id":"fed-q2","jurisdiction":"federal","quarter":2,"paymentDate":"2026-06-15","amount":{"currency":"USD","amount":"4000.00"}},{"id":"fed-q3","jurisdiction":"federal","quarter":3,"paymentDate":"2026-09-15","amount":{"currency":"USD","amount":"4000.00"}}]}}' \
  | planfi --db "$db" --json ops save-tax-year-position

# Hydrates priorYear ($55,000.00 -> 110% = $60,500.00) and Q1+Q2 ($8,000.00; Q3 2026-09-15 excluded).
printf '%s\n' '{"taxYear":2026,"filingStatus":"married_joint","useTaxYearPosition":true,"asOf":"2026-07-01","earners":[{"id":"primary","age":42,"remainingPayPeriods":10,"grossPerPaycheck":{"currency":"USD","amount":"15000.00"},"ytdGross":{"currency":"USD","amount":"150000.00"},"ytdFederalWithholding":{"currency":"USD","amount":"24000.00"},"currentFederalWithholdingPerPaycheck":{"currency":"USD","amount":"2400.00"}}]}' \
  | planfi --db "$db" --json ops check-paycheck-pace
```

- **`check-paycheck-pace` NIIT rule:** Hydrated `longTermCapitalGains` sums net positive long-term gains plus qualified dividends; `otherNetInvestmentIncome` sums only non-qualified ordinary dividends, brokerage/K-1 interest, and net positive short-term gains—never double-counting qualified dividends or long-term capital gains into the 3.8% IRC §1411 NIIT base. Attested `deductionsAndCredits` hydrate SALT and itemized deductions without double-counting real-estate property-tax escrow disbursements.
- **`evaluate-tax-loss-harvesting` netting:** Hydrates combined brokerage + K-1 realized short-term/long-term gains or losses (`realizedShortTermGains`, `realizedShortTermLosses`, `realizedLongTermGains`, `realizedLongTermLosses`) and known prior-year capital-loss carryforwards (`priorShortTermLossCarryforward`, `priorLongTermLossCarryforward`) while keeping omitted carryforwards explicitly unknown (`missing_capital_loss_carryforward`) rather than fabricating `$0.00`.

## Reconcile deadlines, opportunity briefs, and CPA packets

When an active `TaxYearPosition` exists for a tax year, downstream household reviews automatically surface payment reconciliation and tax-year diagnostics without mutating historical records:

```sh
db="$(mktemp -d)/household.sqlite"

printf '%s\n' '{"effectiveAt":"2026-01-15","payload":{"taxYear":2026,"filingStatus":"single","priorYearSafeHarbor":{"returnFiled":true,"agi":{"currency":"USD","amount":"120000.00"},"totalTax":{"currency":"USD","amount":"20000.00"}},"estimatedTaxPayments":[{"id":"fed-q1","jurisdiction":"federal","quarter":1,"paymentDate":"2026-04-14","amount":{"currency":"USD","amount":"5000.00"}},{"id":"fed-q2","jurisdiction":"federal","quarter":2,"paymentDate":"2026-06-15","amount":{"currency":"USD","amount":"3250.00"}}]}}' \
  | planfi --db "$db" --json ops save-tax-year-position

# Q1 -> overdue/paid/info ($0.00 remaining), Q2 -> overdue/partial/critical ($1,750.00 remaining),
# Q3 & Q4 -> upcoming/unpaid/warning ($5,000.00 remaining).
printf '%s\n' '{"from":"2026-01-01","through":"2027-01-31","asOf":"2026-06-20","categories":["estimated_tax"]}' \
  | planfi --db "$db" --json ops household-deadlines

# Section 14 (sections[13]) surfaces tax_year_position safe-harbor shortfalls, K-1 gaps, and missing anchors.
printf '%s\n' '{"asOf":"2026-06-20"}' \
  | planfi --db "$db" --json ops household-opportunity-brief

# Export a URI-free CPA tax-year packet containing the embedded TaxYearPositionProjection.
printf '%s\n' '{"kind":"cpa","asOf":"2026-06-20","taxYear":2026,"format":"json"}' \
  | planfi --db "$db" --json ops export-packet
```

When an active `TaxYearPosition` records payments without a known quarterly target (no `priorYearSafeHarbor`, no `estimatedCurrentYearFederalTax`, and no scenario `estimatedTax`), `household-deadlines` emits `paymentStatus: "recorded_target_unknown"`, preserves `amount.status: "unknown"`, and omits `remainingAmount` instead of fabricating a balance.

## Security, MCP controls, and explicit scope boundaries

- **URI-free projections & `ViewScope`:** `project-tax-year-position` and `export-packet` (`kind: "cpa"`) never emit local `file:///` document URIs. In `audit-log` and `ViewScope`, `full`, `spouse`, and `cpa` scopes may inspect tax-year metadata (`tax-year-position`, `private-business-k1`), while `executor`, `estate_attorney`, and `insurance_broker` omit both domains statically with zero existence oracles.
- **Read-only MCP defaults:** Default read-only `planfi mcp` permits all 5 read operations in domain `tax` (`get-tax-year-position`, `list-tax-year-positions`, `get-private-business-k1`, `list-private-business-k1s`, `project-tax-year-position`) via `OpenReadOnly` (`mode=ro`) while blocking all 4 write operations (`save-tax-year-position`, `archive-tax-year-position`, `save-private-business-k1`, `archive-private-business-k1`) with `write_not_permitted` unless `--allow-writes` is passed. `storage.ProposalStagingStore` denies writes to `v1/taxyearposition*` and `v1/privatebusinessk1*`.
- **Explicit non-goals & unsupported boundaries:** PlanFi does not e-file Form 1040, export TXF, OCR PDF tax forms, compute 50-state income-tax liability or state safe harbors (`state_tax_liability_unsupported`), reconstruct external cross-account wash sales (`washSaleStatus: "before_wash_sale_adjustments"`, `external_wash_sales_unsupported`), or compute automated IRC §469 Form 8582, §199A Form 8995, §55 AMT, or §1401 Schedule SE schedules (`irc_469_passive_activity_unsupported`, `irc_199a_qbi_unsupported`, `irc_1231_section_179_unsupported`).

See the [tax operation reference](operations.md#tax), [C11 storage schema v23 and v24](storage.md#c11-tax-year-financial-position-and-private-business-k-1-schema-v23-and-v24), [household sync guide](household-sync.md), and [MCP integration guide](integration.md#connect-an-ai-assistant-over-mcp-planfi-mcp).
