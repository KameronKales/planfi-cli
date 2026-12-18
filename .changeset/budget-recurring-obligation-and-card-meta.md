---
"planfi-cli": minor
---

Extend Budget recurring expense `Entry` with strictly optional, validated `RecurringObligationMeta` (`linkedPropertyId`, `provider`, `accountNumberLast4`, `autopay`, `paymentMethodRef`, `portalUrl`, and `notes` guarded by `planning.ValidateNoSecretMaterial`), extend Budget credit `Card` (`SaveCardRequest`/`SavedCard`) with strictly optional `autopayAccountId`, `primaryHolderEntityRef`, and sorted deduplicated `authorizedUserEntityRefs` validated against active C1 `person` `HouseholdEntity` records, and add read-only `(*planning.Household).ListCards` returning saved cards in ascending ID order without altering `BudgetRecords` wire shape (slice of capability `#774`, `#807`).

Calculation impact: None. Adds strictly optional additive operational metadata and a read-only card listing method with exact 0-cent replay delta across existing `BudgetMonth`, `CashCalendar`, `BillVariance`, `UpcomingCardStatements`, `BudgetRecords`, and `Review` outputs; no cash-flow, schedule, tax, or forecast calculation formulas changed.
