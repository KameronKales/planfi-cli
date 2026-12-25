package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

// AssessFinancialCompleteness evaluates evidence-backed whole-household
// financial completeness across all 8 canonical domains and 10 canonical states
// inside a single read-only snapshot transaction with bi-temporal asOf
// historical reproducibility.
func (h *Household) AssessFinancialCompleteness(
	ctx context.Context,
	req FinancialCompletenessRequest,
) (FinancialCompletenessReport, error) {
	if err := ctx.Err(); err != nil {
		return FinancialCompletenessReport{}, err
	}
	canonReq, err := req.Canonical()
	if err != nil {
		return FinancialCompletenessReport{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (FinancialCompletenessReport, error) {
		return assessFinancialCompletenessTx(ctx, tx, canonReq)
	})
}

func assessFinancialCompletenessTx(
	ctx context.Context,
	tx household.Reader,
	req FinancialCompletenessRequest,
) (FinancialCompletenessReport, error) {
	if err := ctx.Err(); err != nil {
		return FinancialCompletenessReport{}, err
	}
	if tx == nil {
		return FinancialCompletenessReport{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	canonReq, err := req.Canonical()
	if err != nil {
		return FinancialCompletenessReport{}, err
	}

	// 1. Bi-temporal snapshot loading across all household domains as of canonReq.AsOf.
	fullPlan, err := budget.Records(ctx, tx)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}
	asOfPlan := filterBudgetPlanAsOf(fullPlan, canonReq.AsOf)

	asOfSources, err := listDataSourcesAsOfTx(tx, canonReq.AsOf)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}
	asOfCoverages, err := listSyncCoveragesAsOfTx(tx, canonReq.AsOf)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}
	asOfSourceRecords, err := listSourceRecordsAsOfTx(tx, canonReq.AsOf)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}
	asOfExceptions, err := listExceptionStatesAsOfTx(tx, canonReq.AsOf)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}
	exceptionsByFP := make(map[string]ExceptionState, len(asOfExceptions))
	for _, env := range asOfExceptions {
		exceptionsByFP[env.Payload.Fingerprint] = env.Payload
	}

	asOfEntities, err := listHouseholdEntitiesAsOfTx(tx, canonReq.AsOf)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}
	entityNameByID := make(map[string]string, len(asOfEntities))
	for _, env := range asOfEntities {
		entityNameByID[env.Payload.ID] = env.Payload.DisplayName
	}

	// Investment accounts & historical valuations as of canonReq.AsOf.
	invHistories, asOfAccountsByID, asOfAccountList, err := loadInvestmentAccountsAsOfTx(ctx, tx, canonReq.AsOf)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}

	// External & internal investment flows (dated <= canonReq.AsOf).
	allFlows, err := scanAllInvestmentFlowsTx(tx)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}

	// Non-USD native currency bank accounts (dated <= canonReq.AsOf).
	currencyAccounts, err := currencyRecords[CurrencyAccount](tx, "account")
	if err != nil {
		return FinancialCompletenessReport{}, err
	}

	// Quotes as of canonReq.AsOf.
	datedQuotes, err := quotesAsOfTx(tx, storage.AsOfQuery{EffectiveDate: canonReq.AsOf}, nil, nil)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}
	quoteBySymbol := make(map[string]QuoteObservation, len(datedQuotes))
	for _, obs := range datedQuotes {
		quoteBySymbol[obs.Symbol] = obs
	}

	// 2. Evaluate cross-account & payroll matching + transit diagnostics on the bi-temporal snapshot.
	crossOpts, err := validateCrossAccountMatchOptions(crossAccountMatchOptions{
		Period:                     canonReq.Period,
		AsOf:                       canonReq.AsOf,
		MaxTransferDayDelta:        canonReq.MaxTransferDayDelta,
		MaxPayrollContributionDays: canonReq.MaxPayrollContributionDays,
		MaxTransferFee:             canonReq.MaxTransferFee,
	})
	if err != nil {
		return FinancialCompletenessReport{}, err
	}
	crossEval, err := evaluateCrossAccountMatchesFromState(
		crossOpts,
		asOfPlan,
		asOfAccountsByID,
		asOfAccountList,
		allFlows,
		asOfSourceRecords,
	)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}

	// 3. Build bi-temporal A1 coverage & pending SourceRecord indices.
	covIndex, err := buildCompletenessCoverageIndex(
		asOfSources,
		asOfCoverages,
		asOfSourceRecords,
		canonReq.Period,
		canonReq.AsOf,
	)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}

	// 4. Identify filters and policy exclusions.
	includedDomainSet := make(map[string]bool, len(canonicalCompletenessDomains))
	activeDomains := canonicalCompletenessDomains
	if len(canonReq.Domains) > 0 {
		activeDomains = canonReq.Domains
	}
	for _, d := range activeDomains {
		includedDomainSet[d] = true
	}

	targetFilterSet := make(map[SourceTargetRef]bool, len(canonReq.Targets))
	for _, ref := range canonReq.Targets {
		targetFilterSet[ref] = true
	}

	excludedDomainSet := make(map[string]bool, len(canonReq.ExcludedDomains))
	for _, d := range canonReq.ExcludedDomains {
		excludedDomainSet[d] = true
	}

	excludedTargetSet := make(map[SourceTargetRef]bool, len(canonReq.ExcludedTargets))
	for _, ref := range canonReq.ExcludedTargets {
		excludedTargetSet[ref] = true
	}

	// 5. Discover canonical targets across all 8 domains and normalize destination->targetRef mapping.
	cardDestSet := discoverCardBankDestinations(asOfPlan, asOfSources)
	bankDestTargetRef := make(map[string]SourceTargetRef)

	// Build cross-account ambiguity findings and transit diagnostic findings indexed by targetRef.
	targetDomainByRef := make(map[SourceTargetRef]string)
	for _, acct := range asOfAccountList {
		if ref, refErr := FormatSourceTargetRef(SourceTargetAccount, acct.ID); refErr == nil {
			targetDomainByRef[ref] = completenessDomainForInvestmentKind(acct.Kind)
		}
	}
	for _, loan := range asOfPlan.LenderLoans {
		if loan.Archived {
			continue
		}
		if ref, refErr := FormatSourceTargetRef(SourceTargetLoan, loan.ID); refErr == nil {
			targetDomainByRef[ref] = CompletenessDomainLoans
		}
	}

	// Discover bank & card targets up front so bankDestTargetRef and targetDomainByRef are complete.
	checkingTargets, cardTargets, err := discoverBankAndCardTargets(asOfPlan, asOfSources, currencyAccounts, cardDestSet, covIndex, canonReq.AsOf)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}
	for _, ct := range checkingTargets {
		targetDomainByRef[ct.targetRef] = CompletenessDomainCheckingSavings
		if ct.bankDest != "" {
			bankDestTargetRef[ct.bankDest] = ct.targetRef
		}
	}
	for _, ct := range cardTargets {
		targetDomainByRef[ct.targetRef] = CompletenessDomainCreditCards
		if ct.bankDest != "" {
			if _, exists := bankDestTargetRef[ct.bankDest]; !exists {
				bankDestTargetRef[ct.bankDest] = ct.targetRef
			}
		}
	}

	payrollSourceRecordsByID := make(map[string]SourceRecord)
	for _, env := range asOfSourceRecords {
		if env.Payload.Domain == DataSourceDomainPayroll {
			payrollSourceRecordsByID[env.Payload.ID] = env.Payload
		}
	}

	crossFindingsByTarget, transitPendingFingerprints, err := buildCrossAccountCompletenessFindings(
		canonReq.Period,
		crossEval,
		cardDestSet,
		bankDestTargetRef,
		targetDomainByRef,
		payrollSourceRecordsByID,
	)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}

	// 6. Evaluate each domain's targets into TargetCompletenessItems.
	items := make([]TargetCompletenessItem, 0)

	matchesFilters := func(domain string, ref SourceTargetRef) bool {
		if !includedDomainSet[domain] {
			return false
		}
		if len(targetFilterSet) > 0 {
			if ref.IsEmpty() || !targetFilterSet[ref] {
				return false
			}
		}
		return true
	}

	isPolicyExcluded := func(domain string, ref SourceTargetRef) bool {
		if excludedDomainSet[domain] {
			return true
		}
		if !ref.IsEmpty() && excludedTargetSet[ref] {
			return true
		}
		return false
	}

	// Domain 1: checking_savings
	for _, ct := range checkingTargets {
		if !matchesFilters(CompletenessDomainCheckingSavings, ct.targetRef) {
			continue
		}
		item, err := evaluateCheckingTarget(
			ct,
			canonReq,
			asOfPlan,
			asOfSourceRecords,
			covIndex,
			crossFindingsByTarget[ct.targetRef],
			exceptionsByFP,
			isPolicyExcluded(CompletenessDomainCheckingSavings, ct.targetRef),
		)
		if err != nil {
			return FinancialCompletenessReport{}, err
		}
		items = append(items, item)
	}

	// Domain 2: credit_cards
	for _, ct := range cardTargets {
		if !matchesFilters(CompletenessDomainCreditCards, ct.targetRef) {
			continue
		}
		item, err := evaluateCardTarget(
			ct,
			canonReq,
			asOfPlan,
			asOfSourceRecords,
			covIndex,
			crossFindingsByTarget[ct.targetRef],
			exceptionsByFP,
			isPolicyExcluded(CompletenessDomainCreditCards, ct.targetRef),
		)
		if err != nil {
			return FinancialCompletenessReport{}, err
		}
		items = append(items, item)
	}

	// Domains 3, 4, 5: brokerage, retirement, hsa
	for _, acct := range asOfAccountList {
		domain := completenessDomainForInvestmentKind(acct.Kind)
		ref, err := FormatSourceTargetRef(SourceTargetAccount, acct.ID)
		if err != nil {
			return FinancialCompletenessReport{}, err
		}
		if !matchesFilters(domain, ref) {
			continue
		}
		item, err := evaluateInvestmentTarget(
			domain,
			ref,
			acct,
			invHistories[acct.ID],
			allFlows,
			quoteBySymbol,
			canonReq,
			covIndex,
			crossFindingsByTarget[ref],
			exceptionsByFP,
			isPolicyExcluded(domain, ref),
		)
		if err != nil {
			return FinancialCompletenessReport{}, err
		}
		items = append(items, item)
	}

	// Domain 6: payroll
	payrollTargets, err := discoverPayrollTargets(asOfPlan, asOfSources, asOfSourceRecords, entityNameByID, canonReq.Targets)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}
	for _, pt := range payrollTargets {
		if !matchesFilters(CompletenessDomainPayroll, pt.targetRef) {
			continue
		}
		item, err := evaluatePayrollTarget(
			pt,
			canonReq,
			asOfPlan,
			asOfSourceRecords,
			crossEval,
			covIndex,
			crossFindingsByTarget[pt.targetRef],
			exceptionsByFP,
			isPolicyExcluded(CompletenessDomainPayroll, pt.targetRef),
		)
		if err != nil {
			return FinancialCompletenessReport{}, err
		}
		items = append(items, item)
	}

	// Domain 7: loans
	loanTargets, err := discoverLoanTargets(asOfPlan, asOfSources)
	if err != nil {
		return FinancialCompletenessReport{}, err
	}
	for _, lt := range loanTargets {
		if !matchesFilters(CompletenessDomainLoans, lt.targetRef) {
			continue
		}
		item, err := evaluateLoanTarget(
			lt,
			canonReq,
			asOfPlan,
			asOfSourceRecords,
			covIndex,
			crossFindingsByTarget[lt.targetRef],
			exceptionsByFP,
			isPolicyExcluded(CompletenessDomainLoans, lt.targetRef),
		)
		if err != nil {
			return FinancialCompletenessReport{}, err
		}
		items = append(items, item)
	}

	// Domain 8: budget (household-level summary, TargetRef omitted)
	if shouldIncludeBudgetDomainItem(asOfPlan, canonReq) && matchesFilters(CompletenessDomainBudget, "") {
		item, err := evaluateBudgetDomainItem(
			ctx,
			canonReq,
			asOfPlan,
			exceptionsByFP,
			isPolicyExcluded(CompletenessDomainBudget, ""),
		)
		if err != nil {
			return FinancialCompletenessReport{}, err
		}
		items = append(items, item)
	}

	// 7. Sort items deterministically by (Domain canonical order, TargetRef, Name).
	slices.SortFunc(items, func(a, b TargetCompletenessItem) int {
		if c := cmp.Compare(completenessDomainOrderIndex(a.Domain), completenessDomainOrderIndex(b.Domain)); c != 0 {
			return c
		}
		if c := CompareSourceTargetRef(a.TargetRef, b.TargetRef); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})

	// 8. Build domain rollups, flattened deduplicated findings, and report-level counters.
	itemsByDomain := make(map[string][]TargetCompletenessItem, len(activeDomains))
	for _, item := range items {
		itemsByDomain[item.Domain] = append(itemsByDomain[item.Domain], item)
	}

	domainSummaries := make([]DomainCompletenessSummary, 0, len(activeDomains))
	for _, d := range activeDomains {
		dItems := itemsByDomain[d]
		statusCounts := make(map[string]int)
		readyCount := 0
		blockedCount := 0
		rollupStatus := CompletenessStatusPolicyExcluded
		hasItems := len(dItems) > 0
		for i, item := range dItems {
			statusCounts[item.Status]++
			if item.CloseReady {
				readyCount++
			} else {
				blockedCount++
			}
			if i == 0 {
				rollupStatus = item.Status
			} else {
				rollupStatus = worseRollupStatus(rollupStatus, item.Status)
			}
		}
		if !hasItems {
			rollupStatus = CompletenessStatusPolicyExcluded
		}
		domainSummaries = append(domainSummaries, DomainCompletenessSummary{
			Domain:       d,
			Status:       rollupStatus,
			TargetCount:  len(dItems),
			ReadyCount:   readyCount,
			BlockedCount: blockedCount,
			StatusCounts: statusCounts,
		})
	}

	overallStatus := CompletenessStatusPolicyExcluded
	if len(items) > 0 {
		overallStatus = items[0].Status
		for _, item := range items[1:] {
			overallStatus = worseRollupStatus(overallStatus, item.Status)
		}
	}

	findingByFP := make(map[string]CompletenessFinding)
	missingCovSet := make(map[SourceTargetRef]struct{})
	pendingRecordTotal := 0
	transitPendingSeen := make(map[string]struct{})

	for _, item := range items {
		if item.Status == CompletenessStatusPolicyExcluded {
			continue
		}
		pendingRecordTotal += item.Evidence.PendingCount
		if !item.TargetRef.IsEmpty() {
			if item.Status == CompletenessStatusMissingCoverage {
				missingCovSet[item.TargetRef] = struct{}{}
			}
			for _, f := range item.Findings {
				if f.Category == FinancialExceptionCategoryMissingSyncCoverage {
					missingCovSet[item.TargetRef] = struct{}{}
				}
			}
		}
		for _, f := range item.Findings {
			if _, exists := findingByFP[f.Fingerprint]; !exists {
				findingByFP[f.Fingerprint] = cloneCompletenessFinding(f)
			}
			if transitPendingFingerprints[f.Fingerprint] {
				transitPendingSeen[f.Fingerprint] = struct{}{}
			}
		}
	}

	findings := make([]CompletenessFinding, 0, len(findingByFP))
	openBlocking := 0
	authorizedCount := 0
	for _, f := range findingByFP {
		findings = append(findings, f)
		if f.Authorized {
			authorizedCount++
		} else if f.CloseBlocking {
			openBlocking++
		}
	}
	slices.SortFunc(findings, func(a, b CompletenessFinding) int {
		return strings.Compare(a.Fingerprint, b.Fingerprint)
	})

	missingCoverageRefs := make([]SourceTargetRef, 0, len(missingCovSet))
	for ref := range missingCovSet {
		missingCoverageRefs = append(missingCoverageRefs, ref)
	}
	SortSourceTargetRefs(missingCoverageRefs)

	return FinancialCompletenessReport{
		Period:              canonReq.Period,
		AsOf:                canonReq.AsOf,
		Status:              overallStatus,
		CloseReady:          IsCompletenessStatusCloseReady(overallStatus),
		StrictReconciled:    overallStatus == CompletenessStatusCompleteReconciled,
		Domains:             domainSummaries,
		Items:               items,
		Findings:            findings,
		OpenBlockingCount:   openBlocking,
		AuthorizedCount:     authorizedCount,
		PendingSettlements:  pendingRecordTotal + len(transitPendingSeen),
		MissingCoverageRefs: missingCoverageRefs,
	}, nil
}

// ---------------------------------------------------------------------------
// Bi-temporal Snapshot Loaders
// ---------------------------------------------------------------------------

func filterBudgetPlanAsOf(full budget.Plan, asOf string) budget.Plan {
	out := full
	if full.Balance != nil && full.Balance.Date > asOf {
		out.Balance = nil
	}

	postings := make([]budget.BankPosting, 0, len(full.BankPostings))
	for _, p := range full.BankPostings {
		if p.Date <= asOf {
			postings = append(postings, p)
		}
	}
	out.BankPostings = postings

	ledgerBalances := make([]budget.BankLedgerBalance, 0, len(full.BankLedgerBalances))
	for _, b := range full.BankLedgerBalances {
		if b.Date <= asOf {
			ledgerBalances = append(ledgerBalances, b)
		}
	}
	out.BankLedgerBalances = ledgerBalances

	bankCloses := make([]budget.BankClose, 0, len(full.BankCloses))
	for _, c := range full.BankCloses {
		if c.Date <= asOf {
			bankCloses = append(bankCloses, c)
		}
	}
	out.BankCloses = bankCloses

	closes := make([]budget.MonthClose, 0, len(full.Closes))
	for _, c := range full.Closes {
		_, monthEnd, err := monthlyCloseMonthBounds(c.Month)
		if err != nil || monthEnd <= asOf {
			closes = append(closes, c)
		}
	}
	out.Closes = closes

	entries := make([]budget.SavedEntry, 0, len(full.Entries))
	for _, e := range full.Entries {
		if e.Statement != nil && e.Statement.Close != "" && e.Statement.Close > asOf {
			continue
		}
		entries = append(entries, e)
	}
	out.Entries = entries

	loans := make([]budget.LenderLoan, 0, len(full.LenderLoans))
	for _, l := range full.LenderLoans {
		if l.Date <= asOf {
			loans = append(loans, l)
		}
	}
	out.LenderLoans = loans

	escrows := make([]budget.EscrowDisbursement, 0, len(full.EscrowDisbursements))
	for _, e := range full.EscrowDisbursements {
		if e.Date <= asOf {
			escrows = append(escrows, e)
		}
	}
	out.EscrowDisbursements = escrows

	return out
}

func listDataSourcesAsOfTx(tx household.Reader, asOf string) ([]VersionedEnvelope[DataSource], error) {
	records, err := storage.ScanAsOf[DataSource](
		tx,
		dataSourceRevisionCollection,
		nil,
		storage.AsOfQuery{EffectiveDate: asOf},
		DataSourceSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[DataSource], 0, len(records))
	for _, rec := range records {
		env := fromStorageEnvelope(rec.Envelope)
		if len(rec.EntityParts) != 1 || env.Payload.ID != rec.EntityParts[0] {
			return nil, fmt.Errorf("stored data source payload id %q does not match key %v", env.Payload.ID, rec.EntityParts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored data source payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[DataSource]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func listSyncCoveragesAsOfTx(tx household.Reader, asOf string) ([]VersionedEnvelope[SyncCoverage], error) {
	records, err := storage.ScanAsOf[SyncCoverage](
		tx,
		syncCoverageRevisionCollection,
		nil,
		storage.AsOfQuery{EffectiveDate: asOf},
		SyncCoverageSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[SyncCoverage], 0, len(records))
	for _, rec := range records {
		env := fromStorageEnvelope(rec.Envelope)
		if len(rec.EntityParts) != 1 || env.Payload.ID != rec.EntityParts[0] {
			return nil, fmt.Errorf("stored sync coverage payload id %q does not match key %v", env.Payload.ID, rec.EntityParts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored sync coverage payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[SyncCoverage]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func listSourceRecordsAsOfTx(tx household.Reader, asOf string) ([]VersionedEnvelope[SourceRecord], error) {
	records, err := storage.ScanAsOf[SourceRecord](
		tx,
		sourceRecordRevisionCollection,
		nil,
		storage.AsOfQuery{EffectiveDate: asOf},
		SourceRecordSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[SourceRecord], 0, len(records))
	for _, rec := range records {
		env := fromStorageEnvelope(rec.Envelope)
		if len(rec.EntityParts) != 1 || env.Payload.ID != rec.EntityParts[0] {
			return nil, fmt.Errorf("stored source record payload id %q does not match key %v", env.Payload.ID, rec.EntityParts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored source record payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[SourceRecord]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func listHouseholdEntitiesAsOfTx(tx household.Reader, asOf string) ([]VersionedEnvelope[HouseholdEntity], error) {
	records, err := storage.ScanAsOf[HouseholdEntity](
		tx,
		householdEntityRevisionCollection,
		nil,
		storage.AsOfQuery{EffectiveDate: asOf},
		ownershipSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[HouseholdEntity], 0, len(records))
	for _, rec := range records {
		env := fromStorageEnvelope(rec.Envelope)
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[HouseholdEntity]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func loadInvestmentAccountsAsOfTx(
	ctx context.Context,
	tx household.Reader,
	asOf string,
) (map[string][]InvestmentAccountDetail, map[string]InvestmentAccount, []InvestmentAccount, error) {
	histories := make(map[string][]InvestmentAccountDetail)
	accountsByID := make(map[string]InvestmentAccount)
	accountList := make([]InvestmentAccount, 0)

	if err := scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		history, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}
		asOfDetail, ok := valuationAsOf(history, asOf)
		if !ok {
			if current.Account.AsOf != "" || current.Account.Archived {
				return nil
			}
			asOfDetail = current
		}
		if asOfDetail.Account.Archived {
			return nil
		}
		// Keep only valuations on or before asOf for bi-temporal isolation.
		filteredHist := make([]InvestmentAccountDetail, 0, len(history))
		for _, h := range history {
			if h.Account.AsOf == "" || h.Account.AsOf <= asOf {
				filteredHist = append(filteredHist, h)
			}
		}
		histories[asOfDetail.Account.ID] = filteredHist
		accountsByID[asOfDetail.Account.ID] = asOfDetail.Account
		accountList = append(accountList, asOfDetail.Account)
		return nil
	}); err != nil {
		return nil, nil, nil, err
	}

	slices.SortFunc(accountList, func(a, b InvestmentAccount) int {
		return strings.Compare(a.ID, b.ID)
	})
	return histories, accountsByID, accountList, nil
}

// ---------------------------------------------------------------------------
// Bi-temporal A1 Coverage & Pending Index (reusing evaluateSourceDomainCoverage
// and buildTargetCoverageSummary from sync_coverage.go)
// ---------------------------------------------------------------------------

type completenessCoverageIndex struct {
	period             DateRange
	asOf               string
	sourcesByID        map[string]DataSource
	sourceCovByTuple   map[targetDomainRollupKey][]SourceDomainCoverage
	targetSummaryByKey map[targetDomainRollupKey]TargetCoverageSummary
	boundDomainsByRef  map[SourceTargetRef][]DataSourceDomain
	pendingByRefDomain map[targetDomainRollupKey]pendingTargetSummary
}

func buildCompletenessCoverageIndex(
	activeSources []VersionedEnvelope[DataSource],
	activeCoverages []VersionedEnvelope[SyncCoverage],
	activeRecords []VersionedEnvelope[SourceRecord],
	period DateRange,
	asOf string,
) (*completenessCoverageIndex, error) {
	idx := &completenessCoverageIndex{
		period:             period,
		asOf:               asOf,
		sourcesByID:        make(map[string]DataSource, len(activeSources)),
		sourceCovByTuple:   make(map[targetDomainRollupKey][]SourceDomainCoverage),
		targetSummaryByKey: make(map[targetDomainRollupKey]TargetCoverageSummary),
		boundDomainsByRef:  make(map[SourceTargetRef][]DataSourceDomain),
		pendingByRefDomain: make(map[targetDomainRollupKey]pendingTargetSummary),
	}

	for _, env := range activeSources {
		idx.sourcesByID[env.Payload.ID] = env.Payload
	}

	coverageByTuple := make(map[coverageEvalTupleKey]SyncCoverage, len(activeCoverages))
	for _, env := range activeCoverages {
		c := env.Payload
		coverageByTuple[coverageEvalTupleKey{
			sourceID:  c.SourceID,
			domain:    c.Domain,
			targetRef: c.TargetRef,
		}] = c
	}

	// Count active pending SourceRecords inside [period.From, period.Through] (dated <= asOf).
	for _, env := range activeRecords {
		rec := env.Payload
		if rec.LifecycleState != SourceRecordStatePending {
			continue
		}
		if rec.EffectiveDate < period.From || rec.EffectiveDate > period.Through || rec.EffectiveDate > asOf {
			continue
		}
		k := targetDomainRollupKey{targetRef: rec.TargetRef, domain: rec.Domain}
		s := idx.pendingByRefDomain[k]
		s.count++
		if rec.Amount != nil {
			s.netCents += rec.Amount.Cents()
		}
		idx.pendingByRefDomain[k] = s
	}

	// Enumerate (sourceID, domain, targetRef) tuples matching assessSourceCoverageTx semantics.
	evalTuples := make(map[coverageEvalTupleKey]struct{})
	boundDomainSet := make(map[SourceTargetRef]map[DataSourceDomain]struct{})

	addBoundDomain := func(ref SourceTargetRef, d DataSourceDomain) {
		if ref.IsEmpty() {
			return
		}
		if boundDomainSet[ref] == nil {
			boundDomainSet[ref] = make(map[DataSourceDomain]struct{})
		}
		boundDomainSet[ref][d] = struct{}{}
	}

	for _, env := range activeSources {
		ds := env.Payload
		for _, b := range ds.Bindings {
			for _, d := range b.SupportedDomains {
				evalTuples[coverageEvalTupleKey{
					sourceID:  ds.ID,
					domain:    d,
					targetRef: b.TargetRef,
				}] = struct{}{}
				addBoundDomain(b.TargetRef, d)
			}
		}
	}
	for _, env := range activeCoverages {
		c := env.Payload
		ds, ok := idx.sourcesByID[c.SourceID]
		if !ok || c.TargetRef.IsEmpty() {
			continue
		}
		_ = ds
		evalTuples[coverageEvalTupleKey{
			sourceID:  c.SourceID,
			domain:    c.Domain,
			targetRef: c.TargetRef,
		}] = struct{}{}
		addBoundDomain(c.TargetRef, c.Domain)
	}

	for ref, domSet := range boundDomainSet {
		doms := make([]DataSourceDomain, 0, len(domSet))
		for d := range domSet {
			doms = append(doms, d)
		}
		slices.Sort(doms)
		idx.boundDomainsByRef[ref] = doms
	}

	sortedTuples := make([]coverageEvalTupleKey, 0, len(evalTuples))
	for k := range evalTuples {
		sortedTuples = append(sortedTuples, k)
	}
	slices.SortFunc(sortedTuples, func(a, b coverageEvalTupleKey) int {
		if c := strings.Compare(a.sourceID, b.sourceID); c != 0 {
			return c
		}
		if c := strings.Compare(string(a.domain), string(b.domain)); c != 0 {
			return c
		}
		return CompareSourceTargetRef(a.targetRef, b.targetRef)
	})

	for _, tuple := range sortedTuples {
		ds := idx.sourcesByID[tuple.sourceID]
		cov, hasCov := coverageByTuple[tuple]
		if !hasCov && !tuple.targetRef.IsEmpty() {
			if wideCov, ok := coverageByTuple[coverageEvalTupleKey{
				sourceID:  tuple.sourceID,
				domain:    tuple.domain,
				targetRef: "",
			}]; ok {
				cov = wideCov
				hasCov = true
			}
		}
		sc, err := evaluateSourceDomainCoverage(ds, tuple.domain, tuple.targetRef, cov, hasCov, asOf, period.From, period.Through)
		if err != nil {
			return nil, err
		}
		k := targetDomainRollupKey{targetRef: tuple.targetRef, domain: tuple.domain}
		idx.sourceCovByTuple[k] = append(idx.sourceCovByTuple[k], sc)
	}

	for k, list := range idx.sourceCovByTuple {
		idx.targetSummaryByKey[k] = buildTargetCoverageSummary(k.targetRef, k.domain, list, idx.pendingByRefDomain[k])
	}

	return idx, nil
}

func applicableA1DomainsForCompletenessDomain(domain string) []DataSourceDomain {
	switch domain {
	case CompletenessDomainCheckingSavings, CompletenessDomainCreditCards:
		return []DataSourceDomain{
			DataSourceDomainTransactions,
			DataSourceDomainBalances,
			DataSourceDomainStatements,
		}
	case CompletenessDomainBrokerage:
		return []DataSourceDomain{
			DataSourceDomainHoldings,
			DataSourceDomainBalances,
			DataSourceDomainTransactions,
			DataSourceDomainTaxLots,
			DataSourceDomainStatements,
		}
	case CompletenessDomainRetirement, CompletenessDomainHSA:
		return []DataSourceDomain{
			DataSourceDomainHoldings,
			DataSourceDomainBalances,
			DataSourceDomainTransactions,
			DataSourceDomainStatements,
		}
	case CompletenessDomainPayroll:
		return []DataSourceDomain{DataSourceDomainPayroll}
	case CompletenessDomainLoans:
		return []DataSourceDomain{
			DataSourceDomainLiabilities,
			DataSourceDomainBalances,
			DataSourceDomainStatements,
		}
	default:
		return nil
	}
}

type targetA1CoverageEval struct {
	evidence        ReconciliationEvidence
	findings        []CompletenessFinding
	isUnsupported   bool
	coverageReady   bool
	pendingCount    int
	pendingNetCents int64
}

func (idx *completenessCoverageIndex) evaluateTargetCoverage(
	completenessDomain string,
	targetRef SourceTargetRef,
) (targetA1CoverageEval, error) {
	var out targetA1CoverageEval
	applicable := applicableA1DomainsForCompletenessDomain(completenessDomain)
	if len(applicable) == 0 || targetRef.IsEmpty() {
		out.coverageReady = true
		return out, nil
	}

	// Count pending SourceRecords across all applicable A1 domains for this target.
	for _, d := range applicable {
		p := idx.pendingByRefDomain[targetDomainRollupKey{targetRef: targetRef, domain: d}]
		out.pendingCount += p.count
		out.pendingNetCents += p.netCents
	}
	out.evidence.PendingCount = out.pendingCount
	if out.pendingCount > 0 {
		net := USDFromCents(out.pendingNetCents)
		out.evidence.PendingNetAmount = &net
	}

	// Collect evaluated summaries for applicable A1 domains bound to targetRef.
	var matchedDomains []DataSourceDomain
	for _, d := range applicable {
		k := targetDomainRollupKey{targetRef: targetRef, domain: d}
		if _, ok := idx.targetSummaryByKey[k]; ok {
			matchedDomains = append(matchedDomains, d)
		}
	}

	if len(matchedDomains) == 0 {
		// Zero active A1 DataSource bindings for required domain(s) -> missing_coverage.
		out.evidence.SyncCoverageStatus = EffectiveCoverageNeverSynced
		fp, err := FormatReconciliationExceptionFingerprint(
			FinancialExceptionCategoryMissingSyncCoverage,
			idx.period,
			[]SourceTargetRef{targetRef},
		)
		if err != nil {
			return out, err
		}
		out.findings = append(out.findings, CompletenessFinding{
			Fingerprint:     fp,
			Category:        FinancialExceptionCategoryMissingSyncCoverage,
			Domain:          completenessDomain,
			Severity:        FinancialExceptionSeverityBlocking,
			CloseBlocking:   true,
			AffectedTargets: []SourceTargetRef{targetRef},
			Summary:         sanitizeCompletenessSummary(fmt.Sprintf("%s has no active A1 DataSource binding covering %s..%s", targetRef, idx.period.From, idx.period.Through)),
		})
		return out, nil
	}

	sourceIDSet := make(map[string]struct{})
	var allGaps []CoverageGap
	var worstEffectiveStatus EffectiveCoverageStatus
	earliestCoveredThrough := ""
	var maxStaleObserved *int

	var unsupportedDomains []string
	var missingDomains []string
	var staleDomains []string
	var awaitingSyncDomains []string
	allReady := true

	for _, d := range matchedDomains {
		k := targetDomainRollupKey{targetRef: targetRef, domain: d}
		summary := idx.targetSummaryByKey[k]
		scs := idx.sourceCovByTuple[k]

		for _, sc := range scs {
			sourceIDSet[sc.SourceID] = struct{}{}
		}
		allGaps = append(allGaps, summary.Gaps...)

		// Pick the representative SourceDomainCoverage (satisfiedBy if ready, else highest-authority supported, else first).
		rep := pickRepresentativeSourceCoverage(summary, scs)
		if rep != nil {
			if rep.CoveredThrough != "" && (earliestCoveredThrough == "" || rep.CoveredThrough < earliestCoveredThrough) {
				earliestCoveredThrough = rep.CoveredThrough
			}
			if rep.StalenessDays != nil {
				v := *rep.StalenessDays
				if maxStaleObserved == nil || v > *maxStaleObserved {
					maxStaleObserved = &v
				}
			}
		}

		if worstEffectiveStatus == "" || effectiveCoverageSeverityRank(summary.EffectiveStatus) < effectiveCoverageSeverityRank(worstEffectiveStatus) {
			worstEffectiveStatus = summary.EffectiveStatus
		}

		// Classify this A1 domain against the strict A2 precedence rules.
		state, reason, err := classifyA1DomainCoverage(summary, rep, scs, idx.period, idx.asOf)
		if err != nil {
			return out, err
		}
		switch state {
		case CompletenessStatusUnsupported:
			allReady = false
			unsupportedDomains = append(unsupportedDomains, fmt.Sprintf("%s (%s)", d, reason))
		case CompletenessStatusMissingCoverage:
			allReady = false
			missingDomains = append(missingDomains, fmt.Sprintf("%s (%s)", d, reason))
		case CompletenessStatusStale:
			allReady = false
			staleDomains = append(staleDomains, fmt.Sprintf("%s (%s)", d, reason))
		case CompletenessStatusAwaitingSync:
			allReady = false
			awaitingSyncDomains = append(awaitingSyncDomains, fmt.Sprintf("%s (%s)", d, reason))
		case CompletenessStatusCompleteReconciled:
			// Ready and fresh!
		}
	}

	if len(sourceIDSet) > 0 {
		sids := make([]string, 0, len(sourceIDSet))
		for id := range sourceIDSet {
			sids = append(sids, id)
		}
		slices.Sort(sids)
		out.evidence.SourceIDs = sids
	}
	if len(allGaps) > 0 {
		coalesced, err := coalesceCoverageGaps(allGaps)
		if err != nil {
			return out, err
		}
		out.evidence.CoverageGaps = coalesced
	}
	out.evidence.SyncCoverageStatus = worstEffectiveStatus
	out.evidence.CoveredThrough = earliestCoveredThrough
	out.evidence.StalenessDays = maxStaleObserved
	out.coverageReady = allReady

	if len(unsupportedDomains) > 0 {
		out.isUnsupported = true
		fp, err := FormatReconciliationExceptionFingerprint(
			FinancialExceptionCategoryUnsupportedDomain,
			idx.period,
			[]SourceTargetRef{targetRef},
		)
		if err != nil {
			return out, err
		}
		out.findings = append(out.findings, CompletenessFinding{
			Fingerprint:     fp,
			Category:        FinancialExceptionCategoryUnsupportedDomain,
			Domain:          completenessDomain,
			Severity:        FinancialExceptionSeverityBlocking,
			CloseBlocking:   true,
			AffectedTargets: []SourceTargetRef{targetRef},
			Summary:         sanitizeCompletenessSummary(fmt.Sprintf("%s has unsupported A1 source domain(s): %s", targetRef, strings.Join(unsupportedDomains, "; "))),
		})
	}
	if len(missingDomains) > 0 {
		fp, err := FormatReconciliationExceptionFingerprint(
			FinancialExceptionCategoryMissingSyncCoverage,
			idx.period,
			[]SourceTargetRef{targetRef},
		)
		if err != nil {
			return out, err
		}
		out.findings = append(out.findings, CompletenessFinding{
			Fingerprint:     fp,
			Category:        FinancialExceptionCategoryMissingSyncCoverage,
			Domain:          completenessDomain,
			Severity:        FinancialExceptionSeverityBlocking,
			CloseBlocking:   true,
			AffectedTargets: []SourceTargetRef{targetRef},
			Summary:         sanitizeCompletenessSummary(fmt.Sprintf("%s has missing A1 sync coverage: %s", targetRef, strings.Join(missingDomains, "; "))),
		})
	}
	if len(staleDomains) > 0 {
		fp, err := FormatReconciliationExceptionFingerprint(
			FinancialExceptionCategoryStaleSyncCoverage,
			idx.period,
			[]SourceTargetRef{targetRef},
		)
		if err != nil {
			return out, err
		}
		out.findings = append(out.findings, CompletenessFinding{
			Fingerprint:     fp,
			Category:        FinancialExceptionCategoryStaleSyncCoverage,
			Domain:          completenessDomain,
			Severity:        FinancialExceptionSeverityBlocking,
			CloseBlocking:   true,
			AffectedTargets: []SourceTargetRef{targetRef},
			Summary:         sanitizeCompletenessSummary(fmt.Sprintf("%s has stale A1 sync coverage as of %s: %s", targetRef, idx.asOf, strings.Join(staleDomains, "; "))),
		})
	}
	if len(awaitingSyncDomains) > 0 {
		fp, err := FormatReconciliationExceptionFingerprint(
			FinancialExceptionCategoryAwaitingSync,
			idx.period,
			[]SourceTargetRef{targetRef},
		)
		if err != nil {
			return out, err
		}
		out.findings = append(out.findings, CompletenessFinding{
			Fingerprint:     fp,
			Category:        FinancialExceptionCategoryAwaitingSync,
			Domain:          completenessDomain,
			Severity:        FinancialExceptionSeverityBlocking,
			CloseBlocking:   true,
			AffectedTargets: []SourceTargetRef{targetRef},
			Summary:         sanitizeCompletenessSummary(fmt.Sprintf("%s is awaiting A1 sync for %s..%s as of %s: %s", targetRef, idx.period.From, idx.period.Through, idx.asOf, strings.Join(awaitingSyncDomains, "; "))),
		})
	}

	// Emit pending A1 SourceRecord settlement finding when coverage is ready (or alongside pending records).
	if out.pendingCount > 0 {
		fp, err := FormatReconciliationExceptionFingerprint(
			FinancialExceptionCategoryAwaitingSettlement,
			idx.period,
			[]SourceTargetRef{targetRef},
			"pending_records",
		)
		if err != nil {
			return out, err
		}
		impact := USDFromCents(absInt64(out.pendingNetCents))
		var impactPtr *USD
		if impact.Cents() > 0 {
			impactPtr = &impact
		}
		out.findings = append(out.findings, CompletenessFinding{
			Fingerprint:     fp,
			Category:        FinancialExceptionCategoryAwaitingSettlement,
			Domain:          completenessDomain,
			Severity:        FinancialExceptionSeverityBlocking,
			CloseBlocking:   true,
			FinancialImpact: impactPtr,
			AffectedTargets: []SourceTargetRef{targetRef},
			Summary:         sanitizeCompletenessSummary(fmt.Sprintf("%s has %d pending A1 source record(s) totaling %s in %s..%s", targetRef, out.pendingCount, USDFromCents(out.pendingNetCents), idx.period.From, idx.period.Through)),
		})
	}

	return out, nil
}

func pickRepresentativeSourceCoverage(summary TargetCoverageSummary, scs []SourceDomainCoverage) *SourceDomainCoverage {
	if summary.SatisfiedBySourceID != "" {
		for i := range scs {
			if scs[i].SourceID == summary.SatisfiedBySourceID {
				return &scs[i]
			}
		}
	}
	if summary.AuthoritativeSourceID != "" {
		for i := range scs {
			if scs[i].SourceID == summary.AuthoritativeSourceID {
				return &scs[i]
			}
		}
	}
	if len(scs) > 0 {
		return &scs[0]
	}
	return nil
}

func effectiveCoverageSeverityRank(status EffectiveCoverageStatus) int {
	switch status {
	case EffectiveCoverageUnsupported:
		return 1
	case EffectiveCoverageUnavailable:
		return 2
	case EffectiveCoveragePartialFailure:
		return 3
	case EffectiveCoverageIncompleteHistory:
		return 4
	case EffectiveCoverageStale:
		return 5
	case EffectiveCoverageNeverSynced:
		return 6
	case EffectiveCoverageNoActivity:
		return 7
	case EffectiveCoverageComplete:
		return 8
	default:
		return 9
	}
}

func classifyA1DomainCoverage(
	summary TargetCoverageSummary,
	rep *SourceDomainCoverage,
	scs []SourceDomainCoverage,
	period DateRange,
	asOf string,
) (string, string, error) {
	// 1. All sources unsupported -> unsupported.
	if summary.EffectiveStatus == EffectiveCoverageUnsupported {
		return CompletenessStatusUnsupported, "unsupported by source", nil
	}

	// 2. If satisfied by an active non-paused source (complete or no_activity):
	if summary.Ready {
		if asOf < period.Through {
			return CompletenessStatusAwaitingSync, fmt.Sprintf("asOf %s precedes period end %s", asOf, period.Through), nil
		}
		return CompletenessStatusCompleteReconciled, "", nil
	}

	// 3. Check if all supported sources are paused (without policy_excluded -> missing_coverage).
	anySupportedNonPaused := false
	for _, sc := range scs {
		if sc.EffectiveStatus != EffectiveCoverageUnsupported && !sc.Paused {
			anySupportedNonPaused = true
			break
		}
	}
	if !anySupportedNonPaused {
		return CompletenessStatusMissingCoverage, "all bound sources are paused", nil
	}

	// 4. Hard failure statuses -> missing_coverage.
	switch summary.EffectiveStatus {
	case EffectiveCoverageUnavailable:
		return CompletenessStatusMissingCoverage, "source unavailable", nil
	case EffectiveCoveragePartialFailure:
		return CompletenessStatusMissingCoverage, "partial failure", nil
	case EffectiveCoverageNeverSynced:
		return CompletenessStatusAwaitingSync, "never synced", nil
	case EffectiveCoverageStale:
		if rep != nil && rep.StalenessDays != nil {
			return CompletenessStatusStale, fmt.Sprintf("%dd since %s exceeds maxStaleDays %d", *rep.StalenessDays, rep.CoveredThrough, rep.MaxStaleDays), nil
		}
		return CompletenessStatusStale, "sync coverage is stale", nil
	case EffectiveCoverageIncompleteHistory:
		return classifyIncompleteHistoryCoverage(summary, rep, period, asOf)
	default:
		return CompletenessStatusMissingCoverage, string(summary.EffectiveStatus), nil
	}
}

func classifyIncompleteHistoryCoverage(
	summary TargetCoverageSummary,
	rep *SourceDomainCoverage,
	period DateRange,
	asOf string,
) (string, string, error) {
	// Any failure gap (partial_failure / unavailable) is missing_coverage.
	for _, g := range summary.Gaps {
		if isFailureGapReason(g.Reason) {
			return CompletenessStatusMissingCoverage, fmt.Sprintf("failure gap %s..%s (%s)", g.From, g.Through, g.Reason), nil
		}
	}

	maxStaleDays := DefaultMaxStaleDaysDaily
	coveredThrough := ""
	stalenessDays := 0
	hasStaleness := false
	if rep != nil {
		maxStaleDays = rep.MaxStaleDays
		coveredThrough = rep.CoveredThrough
		if rep.StalenessDays != nil {
			stalenessDays = *rep.StalenessDays
			hasStaleness = true
		}
	}

	// Check whether gaps represent ONLY a trailing tail after coveredThrough up to period.Through
	// (no internal gap strictly before coveredThrough).
	isOnlyTrailingTail := false
	if len(summary.Gaps) == 1 && summary.Gaps[0].Through == period.Through {
		gap := summary.Gaps[0]
		if coveredThrough != "" {
			nextDay, err := addSyncCivilDays(coveredThrough, 1)
			if err != nil {
				return "", "", err
			}
			// Either contiguous from <= period.From up to coveredThrough (gap.From == coveredThrough+1),
			// or coveredThrough < period.From (entire period is after coveredThrough).
			if gap.From == nextDay || (coveredThrough < period.From && gap.From == period.From) {
				isOnlyTrailingTail = true
			}
		}
	}

	if !isOnlyTrailingTail {
		return CompletenessStatusMissingCoverage, fmt.Sprintf("internal coverage gap in %s..%s", period.From, period.Through), nil
	}

	// Check grace window relative to period.Through and staleness relative to coveredThrough.
	daysPastPeriodEnd, err := syncCalendarDaysBetween(period.Through, asOf)
	if err != nil {
		return "", "", err
	}
	if daysPastPeriodEnd > maxStaleDays {
		return CompletenessStatusMissingCoverage, fmt.Sprintf("coveredThrough %s leaves gap past %dd grace window", coveredThrough, maxStaleDays), nil
	}
	if hasStaleness && stalenessDays > maxStaleDays {
		return CompletenessStatusStale, fmt.Sprintf("coveredThrough %s is %dd stale (maxStaleDays %d)", coveredThrough, stalenessDays, maxStaleDays), nil
	}
	return CompletenessStatusAwaitingSync, fmt.Sprintf("coveredThrough %s awaiting sync through %s", coveredThrough, period.Through), nil
}

// ---------------------------------------------------------------------------
// Target Discovery Across Domains
// ---------------------------------------------------------------------------

type discoveredBankTarget struct {
	targetRef         SourceTargetRef
	name              string
	bankDest          string
	nonUSDCurrency    string
	hasBankRegister   bool
	savedCard         *budget.SavedCard
	hasCardStatements bool
}

func discoverCardBankDestinations(plan budget.Plan, sources []VersionedEnvelope[DataSource]) map[string]bool {
	cards := make(map[string]bool)
	for _, p := range plan.BankPostings {
		if p.CreditCard && !p.Deleted {
			cards[p.Destination] = true
		}
	}
	for _, env := range sources {
		for _, b := range env.Payload.Bindings {
			if b.TargetRef.Kind() == SourceTargetBank && b.BankAccountKind == BankAccountKindCreditCard {
				if _, id, err := b.TargetRef.Split(); err == nil {
					cards[id] = true
				}
			}
		}
	}
	return cards
}

func discoverBankAndCardTargets(
	plan budget.Plan,
	sources []VersionedEnvelope[DataSource],
	currencyAccounts []CurrencyAccount,
	cardDestSet map[string]bool,
	covIndex *completenessCoverageIndex,
	asOf string,
) (checking []discoveredBankTarget, cards []discoveredBankTarget, err error) {
	bankDestSeen := make(map[string]bool)
	for _, p := range plan.BankPostings {
		if !p.Deleted && budget.ValidEnvelopeID(p.Destination) {
			bankDestSeen[p.Destination] = true
		}
	}
	for _, b := range plan.BankLedgerBalances {
		if budget.ValidEnvelopeID(b.Destination) {
			bankDestSeen[b.Destination] = true
		}
	}
	for _, c := range plan.BankCloses {
		if budget.ValidEnvelopeID(c.Destination) {
			bankDestSeen[c.Destination] = true
		}
	}

	// Track A1-bound bank:* and card:* targets.
	boundBankDests := make(map[string]bool)
	boundCardIDs := make(map[string]bool)
	for _, env := range sources {
		for _, b := range env.Payload.Bindings {
			kind, id, splitErr := b.TargetRef.Split()
			if splitErr != nil {
				continue
			}
			switch kind {
			case SourceTargetBank:
				boundBankDests[id] = true
			case SourceTargetCard:
				boundCardIDs[id] = true
			}
		}
	}

	// Non-USD currency bank accounts (asOf-filtered).
	nonUSDBanks := make(map[string]CurrencyAccount)
	for _, ca := range currencyAccounts {
		if ca.Date > asOf || ca.Opening.Currency == "USD" {
			continue
		}
		nonUSDBanks[ca.ID] = ca
	}

	// Checking / savings USD destinations (from plan + A1 deposit bindings).
	allCheckingDests := make(map[string]bool)
	for dest := range bankDestSeen {
		if !cardDestSet[dest] {
			allCheckingDests[dest] = true
		}
	}
	for dest := range boundBankDests {
		if !cardDestSet[dest] {
			allCheckingDests[dest] = true
		}
	}
	for id := range nonUSDBanks {
		delete(allCheckingDests, id)
	}

	checkingList := make([]string, 0, len(allCheckingDests))
	for dest := range allCheckingDests {
		checkingList = append(checkingList, dest)
	}
	slices.Sort(checkingList)
	for _, dest := range checkingList {
		ref, refErr := FormatSourceTargetRef(SourceTargetBank, dest)
		if refErr != nil {
			return nil, nil, refErr
		}
		checking = append(checking, discoveredBankTarget{
			targetRef:       ref,
			name:            dest,
			bankDest:        dest,
			hasBankRegister: bankDestSeen[dest],
		})
	}

	// Append non-USD bank registers (always classified as unsupported unless policy_excluded).
	nonUSDIDs := make([]string, 0, len(nonUSDBanks))
	for id := range nonUSDBanks {
		nonUSDIDs = append(nonUSDIDs, id)
	}
	slices.Sort(nonUSDIDs)
	for _, id := range nonUSDIDs {
		ca := nonUSDBanks[id]
		ref, refErr := FormatSourceTargetRef(SourceTargetBank, id)
		if refErr != nil {
			return nil, nil, refErr
		}
		checking = append(checking, discoveredBankTarget{
			targetRef:      ref,
			name:           id,
			nonUSDCurrency: ca.Opening.Currency,
		})
	}

	// Credit cards: reconcile saved cards (card:<id>) and credit-card bank registers (bank:<dest>).
	savedCardsByID := make(map[string]budget.SavedCard, len(plan.Cards))
	for _, c := range plan.Cards {
		savedCardsByID[c.ID] = c
	}

	allCardDests := make(map[string]bool)
	for dest := range cardDestSet {
		allCardDests[dest] = true
	}

	handledCardIDs := make(map[string]bool)
	handledCardDests := make(map[string]bool)

	// First pair IDs that appear as both a saved card and a credit-card bank destination.
	cardDestList := make([]string, 0, len(allCardDests))
	for dest := range allCardDests {
		cardDestList = append(cardDestList, dest)
	}
	slices.Sort(cardDestList)
	for _, dest := range cardDestList {
		bankRef, refErr := FormatSourceTargetRef(SourceTargetBank, dest)
		if refErr != nil {
			return nil, nil, refErr
		}
		sc, hasSaved := savedCardsByID[dest]
		if !hasSaved {
			handledCardDests[dest] = true
			cards = append(cards, discoveredBankTarget{
				targetRef:       bankRef,
				name:            dest,
				bankDest:        dest,
				hasBankRegister: bankDestSeen[dest],
			})
			continue
		}
		cardRef, refErr := FormatSourceTargetRef(SourceTargetCard, dest)
		if refErr != nil {
			return nil, nil, refErr
		}
		bankBound := len(covIndex.boundDomainsByRef[bankRef]) > 0
		cardBound := len(covIndex.boundDomainsByRef[cardRef]) > 0
		scCopy := sc
		cardName := sc.Name
		if cardName == "" {
			cardName = sc.ID
		}
		switch {
		case bankBound && cardBound:
			handledCardDests[dest] = true
			handledCardIDs[dest] = true
			cards = append(cards, discoveredBankTarget{
				targetRef:       bankRef,
				name:            dest,
				bankDest:        dest,
				hasBankRegister: bankDestSeen[dest],
			})
			cards = append(cards, discoveredBankTarget{
				targetRef:         cardRef,
				name:              cardName,
				savedCard:         &scCopy,
				hasCardStatements: true,
			})
		case bankBound:
			handledCardDests[dest] = true
			handledCardIDs[dest] = true
			cards = append(cards, discoveredBankTarget{
				targetRef:         bankRef,
				name:              cardName,
				bankDest:          dest,
				hasBankRegister:   bankDestSeen[dest],
				savedCard:         &scCopy,
				hasCardStatements: true,
			})
		default:
			handledCardDests[dest] = true
			handledCardIDs[dest] = true
			cards = append(cards, discoveredBankTarget{
				targetRef:         cardRef,
				name:              cardName,
				bankDest:          dest,
				hasBankRegister:   bankDestSeen[dest],
				savedCard:         &scCopy,
				hasCardStatements: true,
			})
		}
	}

	// Remaining saved cards without a credit-card bank register, plus A1-bound card:* targets.
	remainingCardIDs := make(map[string]bool)
	for id := range savedCardsByID {
		if !handledCardIDs[id] {
			remainingCardIDs[id] = true
		}
	}
	for id := range boundCardIDs {
		if !handledCardIDs[id] {
			remainingCardIDs[id] = true
		}
	}
	remCardList := make([]string, 0, len(remainingCardIDs))
	for id := range remainingCardIDs {
		remCardList = append(remCardList, id)
	}
	slices.Sort(remCardList)
	for _, id := range remCardList {
		cardRef, refErr := FormatSourceTargetRef(SourceTargetCard, id)
		if refErr != nil {
			return nil, nil, refErr
		}
		var scPtr *budget.SavedCard
		name := id
		hasStatements := false
		if sc, ok := savedCardsByID[id]; ok {
			scCopy := sc
			scPtr = &scCopy
			if sc.Name != "" {
				name = sc.Name
			}
			hasStatements = true
		}
		cards = append(cards, discoveredBankTarget{
			targetRef:         cardRef,
			name:              name,
			savedCard:         scPtr,
			hasCardStatements: hasStatements,
		})
	}

	_ = handledCardDests
	return checking, cards, nil
}

type discoveredPayrollTarget struct {
	targetRef SourceTargetRef
	entityID  string
	name      string
}

func discoverPayrollTargets(
	plan budget.Plan,
	sources []VersionedEnvelope[DataSource],
	sourceRecords []VersionedEnvelope[SourceRecord],
	entityNameByID map[string]string,
	requestedTargets []SourceTargetRef,
) ([]discoveredPayrollTarget, error) {
	refs := make(map[SourceTargetRef]struct{})

	for _, env := range sources {
		for _, b := range env.Payload.Bindings {
			if b.TargetRef.Kind() == SourceTargetEntity && slices.Contains(b.SupportedDomains, DataSourceDomainPayroll) {
				refs[b.TargetRef] = struct{}{}
			}
		}
	}
	for _, env := range sourceRecords {
		if env.Payload.Domain == DataSourceDomainPayroll && env.Payload.TargetRef.Kind() == SourceTargetEntity {
			refs[env.Payload.TargetRef] = struct{}{}
		}
	}
	for _, p := range plan.BankPostings {
		if !p.Deleted && p.CrossAccountLink != nil && p.CrossAccountLink.Kind == budget.CrossAccountLinkPayrollNetDeposit {
			if ref, err := ParseSourceTargetRef(p.CrossAccountLink.TargetRef); err == nil && ref.Kind() == SourceTargetEntity {
				refs[ref] = struct{}{}
			}
		}
	}
	for _, ref := range requestedTargets {
		if ref.Kind() == SourceTargetEntity {
			refs[ref] = struct{}{}
		}
	}

	sortedRefs := make([]SourceTargetRef, 0, len(refs))
	for ref := range refs {
		sortedRefs = append(sortedRefs, ref)
	}
	SortSourceTargetRefs(sortedRefs)

	out := make([]discoveredPayrollTarget, 0, len(sortedRefs))
	for _, ref := range sortedRefs {
		_, id, err := ref.Split()
		if err != nil {
			return nil, err
		}
		name := entityNameByID[id]
		if name == "" {
			name = id
		}
		out = append(out, discoveredPayrollTarget{
			targetRef: ref,
			entityID:  id,
			name:      name,
		})
	}
	return out, nil
}

type discoveredLoanTarget struct {
	targetRef SourceTargetRef
	loanID    string
	loan      *budget.LenderLoan
}

func discoverLoanTargets(
	plan budget.Plan,
	sources []VersionedEnvelope[DataSource],
) ([]discoveredLoanTarget, error) {
	loansByID := make(map[string]budget.LenderLoan)
	for _, l := range plan.LenderLoans {
		if l.Archived {
			continue
		}
		loansByID[l.ID] = l
	}

	loanIDs := make(map[string]struct{}, len(loansByID))
	for id := range loansByID {
		loanIDs[id] = struct{}{}
	}
	for _, env := range sources {
		for _, b := range env.Payload.Bindings {
			if b.TargetRef.Kind() == SourceTargetLoan {
				if _, id, err := b.TargetRef.Split(); err == nil {
					loanIDs[id] = struct{}{}
				}
			}
		}
	}

	sortedIDs := make([]string, 0, len(loanIDs))
	for id := range loanIDs {
		sortedIDs = append(sortedIDs, id)
	}
	slices.Sort(sortedIDs)

	out := make([]discoveredLoanTarget, 0, len(sortedIDs))
	for _, id := range sortedIDs {
		ref, err := FormatSourceTargetRef(SourceTargetLoan, id)
		if err != nil {
			return nil, err
		}
		var loanPtr *budget.LenderLoan
		if l, ok := loansByID[id]; ok {
			lCopy := l
			loanPtr = &lCopy
		}
		out = append(out, discoveredLoanTarget{
			targetRef: ref,
			loanID:    id,
			loan:      loanPtr,
		})
	}
	return out, nil
}

func completenessDomainForInvestmentKind(kind string) string {
	switch kind {
	case "401k", "403b", "457b", "traditional-ira", "roth-ira":
		return CompletenessDomainRetirement
	case "hsa":
		return CompletenessDomainHSA
	default:
		return CompletenessDomainBrokerage
	}
}

func shouldIncludeBudgetDomainItem(plan budget.Plan, req FinancialCompletenessRequest) bool {
	if slices.Contains(req.Domains, CompletenessDomainBudget) {
		return true
	}
	return plan.Balance != nil || len(plan.Entries) > 0 || len(plan.Closes) > 0 || len(plan.BankPostings) > 0
}

// ---------------------------------------------------------------------------
// Cross-Account Ambiguity & Transit Diagnostic Finding Builder
// ---------------------------------------------------------------------------

func buildCrossAccountCompletenessFindings(
	period DateRange,
	eval crossAccountMatchEvaluation,
	cardDestSet map[string]bool,
	bankDestTargetRef map[string]SourceTargetRef,
	targetDomainByRef map[SourceTargetRef]string,
	payrollRecordsByID map[string]SourceRecord,
) (map[SourceTargetRef][]CompletenessFinding, map[string]bool, error) {
	byTarget := make(map[SourceTargetRef][]CompletenessFinding)
	transitPendingFPs := make(map[string]bool)

	resolveBankRef := func(dest string) (SourceTargetRef, error) {
		if ref, ok := bankDestTargetRef[dest]; ok {
			return ref, nil
		}
		if cardDestSet[dest] {
			return FormatSourceTargetRef(SourceTargetCard, dest)
		}
		return FormatSourceTargetRef(SourceTargetBank, dest)
	}

	resolveNormalizedRef := func(ref SourceTargetRef) SourceTargetRef {
		if ref.IsEmpty() {
			return ref
		}
		kind, id, err := ref.Split()
		if err != nil {
			return ref
		}
		if kind == SourceTargetBank || kind == SourceTargetCard {
			if mapped, ok := bankDestTargetRef[id]; ok {
				return mapped
			}
		}
		return ref
	}

	domainForRef := func(ref SourceTargetRef) string {
		if d, ok := targetDomainByRef[ref]; ok {
			return d
		}
		switch ref.Kind() {
		case SourceTargetBank:
			return CompletenessDomainCheckingSavings
		case SourceTargetCard:
			return CompletenessDomainCreditCards
		case SourceTargetAccount:
			return CompletenessDomainBrokerage
		case SourceTargetEntity:
			return CompletenessDomainPayroll
		case SourceTargetLoan:
			return CompletenessDomainLoans
		default:
			return CompletenessDomainCheckingSavings
		}
	}

	// 1. Group ambiguous candidates into connected components by shared graph legs
	//    so competing matches on the same leg emit one clean finding per conflict cluster.
	var ambigCands []CrossAccountMatchCandidate
	for _, c := range eval.Candidates {
		if c.Status == CrossAccountMatchStatusAmbiguous {
			ambigCands = append(ambigCands, c)
		}
	}

	if len(ambigCands) > 0 {
		parent := make([]int, len(ambigCands))
		for i := range parent {
			parent[i] = i
		}
		var find func(int) int
		find = func(x int) int {
			for parent[x] != x {
				parent[x] = parent[parent[x]]
				x = parent[x]
			}
			return x
		}
		union := func(a, b int) {
			ra, rb := find(a), find(b)
			if ra != rb {
				if ra < rb {
					parent[rb] = ra
				} else {
					parent[ra] = rb
				}
			}
		}

		nodeOwner := make(map[string]int)
		candNodes := make([][]string, len(ambigCands))
		for i, c := range ambigCands {
			var nodes []string
			for _, leg := range c.BankLegs {
				nodes = append(nodes, "bank:"+leg.Destination+":"+leg.FITID)
			}
			if c.InvestmentFlowID != "" {
				nodes = append(nodes, "flow:"+c.InvestmentFlowID)
			}
			if c.SourceRecordID != "" {
				nodes = append(nodes, "payroll:"+c.SourceRecordID+":"+c.Kind)
			}
			slices.Sort(nodes)
			nodes = slices.Compact(nodes)
			candNodes[i] = nodes
			for _, n := range nodes {
				if prev, ok := nodeOwner[n]; ok {
					union(prev, i)
				} else {
					nodeOwner[n] = i
				}
			}
		}

		clusters := make(map[int][]int)
		for i := range ambigCands {
			r := find(i)
			clusters[r] = append(clusters[r], i)
		}

		clusterRoots := make([]int, 0, len(clusters))
		for r := range clusters {
			clusterRoots = append(clusterRoots, r)
		}
		slices.Sort(clusterRoots)

		for _, root := range clusterRoots {
			idxs := clusters[root]
			targetSet := make(map[SourceTargetRef]struct{})
			nodeSet := make(map[string]struct{})
			var maxImpactCents int64
			var reasons []string
			for _, i := range idxs {
				c := ambigCands[i]
				for _, leg := range c.BankLegs {
					ref, err := resolveBankRef(leg.Destination)
					if err != nil {
						return nil, nil, err
					}
					targetSet[ref] = struct{}{}
				}
				if !c.TargetRef.IsEmpty() {
					targetSet[resolveNormalizedRef(c.TargetRef)] = struct{}{}
				}
				if c.SourceRecordID != "" {
					if rec, ok := payrollRecordsByID[c.SourceRecordID]; ok && !rec.TargetRef.IsEmpty() {
						targetSet[rec.TargetRef] = struct{}{}
					}
				}
				for _, n := range candNodes[i] {
					nodeSet[n] = struct{}{}
				}
				impactCents := c.Principal.Cents() + c.Fee.Cents()
				if impactCents > maxImpactCents {
					maxImpactCents = impactCents
				}
				if c.AmbiguityReason != "" && !slices.Contains(reasons, c.AmbiguityReason) {
					reasons = append(reasons, c.AmbiguityReason)
				}
			}

			affected := make([]SourceTargetRef, 0, len(targetSet))
			for ref := range targetSet {
				affected = append(affected, ref)
			}
			SortSourceTargetRefs(affected)

			qualifiers := make([]string, 0, len(nodeSet))
			for n := range nodeSet {
				qualifiers = append(qualifiers, n)
			}
			slices.Sort(qualifiers)

			fp, err := FormatReconciliationExceptionFingerprint(
				FinancialExceptionCategoryAmbiguousTransfer,
				period,
				affected,
				qualifiers...,
			)
			if err != nil {
				return nil, nil, err
			}

			var impactPtr *USD
			if maxImpactCents > 0 {
				v := USDFromCents(maxImpactCents)
				impactPtr = &v
			}
			primaryDomain := CompletenessDomainCheckingSavings
			if len(affected) > 0 {
				primaryDomain = domainForRef(affected[0])
			}
			slices.Sort(reasons)
			summary := fmt.Sprintf("Ambiguous cross-account transfer cluster (%d competing candidates, %s)", len(idxs), USDFromCents(maxImpactCents))
			if len(reasons) > 0 {
				summary += ": " + reasons[0]
			}
			finding := CompletenessFinding{
				Fingerprint:     fp,
				Category:        FinancialExceptionCategoryAmbiguousTransfer,
				Domain:          primaryDomain,
				Severity:        FinancialExceptionSeverityBlocking,
				CloseBlocking:   true,
				FinancialImpact: impactPtr,
				AffectedTargets: affected,
				Summary:         sanitizeCompletenessSummary(summary),
			}
			for _, ref := range affected {
				byTarget[ref] = append(byTarget[ref], cloneCompletenessFinding(finding))
			}
		}
	}

	// 2. Transit-window diagnostics (awaiting_settlement vs overdue unreconciled).
	for _, diag := range eval.Diagnostics {
		affectedSet := make(map[SourceTargetRef]struct{}, len(diag.AffectedTargets)+1)
		if !diag.TargetRef.IsEmpty() {
			affectedSet[resolveNormalizedRef(diag.TargetRef)] = struct{}{}
		}
		for _, ref := range diag.AffectedTargets {
			if !ref.IsEmpty() {
				affectedSet[resolveNormalizedRef(ref)] = struct{}{}
			}
		}
		affected := make([]SourceTargetRef, 0, len(affectedSet))
		for ref := range affectedSet {
			affected = append(affected, ref)
		}
		SortSourceTargetRefs(affected)
		if len(affected) == 0 {
			continue
		}

		qualifier := diag.Kind + ":" + diag.LegDate
		switch {
		case diag.BankLeg != nil:
			qualifier = "leg:" + diag.BankLeg.Destination + ":" + diag.BankLeg.FITID
		case diag.InvestmentFlowID != "":
			qualifier = "flow:" + diag.InvestmentFlowID
		case diag.SourceRecordID != "":
			qualifier = "payroll:" + diag.SourceRecordID + ":" + diag.Kind
		}

		fp, err := FormatReconciliationExceptionFingerprint(
			diag.Category,
			period,
			affected,
			qualifier,
		)
		if err != nil {
			return nil, nil, err
		}

		var impactPtr *USD
		if diag.FinancialImpact.Cents() > 0 {
			v := USDFromCents(diag.FinancialImpact.Cents())
			impactPtr = &v
		}
		primaryRef := resolveNormalizedRef(diag.TargetRef)
		if primaryRef.IsEmpty() {
			primaryRef = affected[0]
		}
		finding := CompletenessFinding{
			Fingerprint:     fp,
			Category:        diag.Category,
			Domain:          domainForRef(primaryRef),
			Severity:        FinancialExceptionSeverityBlocking,
			CloseBlocking:   true,
			FinancialImpact: impactPtr,
			AffectedTargets: affected,
			Summary:         sanitizeCompletenessSummary(diag.Summary),
		}
		if diag.Category == FinancialExceptionCategoryAwaitingSettlement {
			transitPendingFPs[fp] = true
		}
		for _, ref := range affected {
			byTarget[ref] = append(byTarget[ref], cloneCompletenessFinding(finding))
		}
	}

	return byTarget, transitPendingFPs, nil
}

// ---------------------------------------------------------------------------
// Per-Domain Evaluators
// ---------------------------------------------------------------------------

func evaluateCheckingTarget(
	ct discoveredBankTarget,
	req FinancialCompletenessRequest,
	plan budget.Plan,
	sourceRecords []VersionedEnvelope[SourceRecord],
	covIndex *completenessCoverageIndex,
	crossFindings []CompletenessFinding,
	exceptionsByFP map[string]ExceptionState,
	policyExcluded bool,
) (TargetCompletenessItem, error) {
	if policyExcluded {
		return TargetCompletenessItem{
			Domain:     CompletenessDomainCheckingSavings,
			TargetRef:  ct.targetRef,
			Name:       ct.name,
			Status:     CompletenessStatusPolicyExcluded,
			CloseReady: true,
			Findings:   []CompletenessFinding{},
		}, nil
	}

	// Non-USD native currency bank register -> unsupported in v1.
	if ct.nonUSDCurrency != "" {
		fp, err := FormatReconciliationExceptionFingerprint(
			FinancialExceptionCategoryUnsupportedDomain,
			req.Period,
			[]SourceTargetRef{ct.targetRef},
		)
		if err != nil {
			return TargetCompletenessItem{}, err
		}
		finding := CompletenessFinding{
			Fingerprint:     fp,
			Category:        FinancialExceptionCategoryUnsupportedDomain,
			Domain:          CompletenessDomainCheckingSavings,
			Severity:        FinancialExceptionSeverityBlocking,
			CloseBlocking:   true,
			AffectedTargets: []SourceTargetRef{ct.targetRef},
			Summary:         sanitizeCompletenessSummary(fmt.Sprintf("Non-USD bank register %s (%s) is unsupported for automated reconciliation in v1", ct.targetRef, ct.nonUSDCurrency)),
		}
		return finalizeTargetItem(
			CompletenessDomainCheckingSavings,
			ct.targetRef,
			ct.name,
			ReconciliationEvidence{},
			[]CompletenessFinding{finding},
			true, // unsupported
			exceptionsByFP,
			req.AsOf,
		), nil
	}

	covEval, err := covIndex.evaluateTargetCoverage(CompletenessDomainCheckingSavings, ct.targetRef)
	if err != nil {
		return TargetCompletenessItem{}, err
	}
	evidence := covEval.evidence
	findings := make([]CompletenessFinding, 0, len(covEval.findings)+len(crossFindings)+2)
	findings = append(findings, covEval.findings...)
	findings = append(findings, crossFindings...)

	// Bank register reconciliation evidence & drift checks.
	if ct.hasBankRegister {
		regEvidence, regFindings, err := evaluateBankRegisterReconciliation(
			CompletenessDomainCheckingSavings,
			ct.targetRef,
			ct.bankDest,
			req.Period,
			req.AsOf,
			plan,
			sourceRecords,
		)
		if err != nil {
			return TargetCompletenessItem{}, err
		}
		mergeBalanceEvidence(&evidence, regEvidence)
		findings = append(findings, regFindings...)

		// Merchant rule conflict checks inside [period.From, period.Through].
		mrFindings, err := evaluateMerchantRuleConflictFindings(
			CompletenessDomainCheckingSavings,
			ct.targetRef,
			ct.bankDest,
			req.Period,
			plan,
		)
		if err != nil {
			return TargetCompletenessItem{}, err
		}
		findings = append(findings, mrFindings...)
	}

	return finalizeTargetItem(
		CompletenessDomainCheckingSavings,
		ct.targetRef,
		ct.name,
		evidence,
		findings,
		covEval.isUnsupported,
		exceptionsByFP,
		req.AsOf,
	), nil
}

func evaluateCardTarget(
	ct discoveredBankTarget,
	req FinancialCompletenessRequest,
	plan budget.Plan,
	sourceRecords []VersionedEnvelope[SourceRecord],
	covIndex *completenessCoverageIndex,
	crossFindings []CompletenessFinding,
	exceptionsByFP map[string]ExceptionState,
	policyExcluded bool,
) (TargetCompletenessItem, error) {
	if policyExcluded {
		return TargetCompletenessItem{
			Domain:     CompletenessDomainCreditCards,
			TargetRef:  ct.targetRef,
			Name:       ct.name,
			Status:     CompletenessStatusPolicyExcluded,
			CloseReady: true,
			Findings:   []CompletenessFinding{},
		}, nil
	}

	covEval, err := covIndex.evaluateTargetCoverage(CompletenessDomainCreditCards, ct.targetRef)
	if err != nil {
		return TargetCompletenessItem{}, err
	}
	evidence := covEval.evidence
	findings := make([]CompletenessFinding, 0, len(covEval.findings)+len(crossFindings)+2)
	findings = append(findings, covEval.findings...)
	findings = append(findings, crossFindings...)

	if ct.hasBankRegister && ct.bankDest != "" {
		regEvidence, regFindings, err := evaluateBankRegisterReconciliation(
			CompletenessDomainCreditCards,
			ct.targetRef,
			ct.bankDest,
			req.Period,
			req.AsOf,
			plan,
			sourceRecords,
		)
		if err != nil {
			return TargetCompletenessItem{}, err
		}
		mergeBalanceEvidence(&evidence, regEvidence)
		findings = append(findings, regFindings...)

		mrFindings, err := evaluateMerchantRuleConflictFindings(
			CompletenessDomainCreditCards,
			ct.targetRef,
			ct.bankDest,
			req.Period,
			plan,
		)
		if err != nil {
			return TargetCompletenessItem{}, err
		}
		findings = append(findings, mrFindings...)
	}

	if ct.hasCardStatements && ct.savedCard != nil {
		cardFindings, err := evaluateSavedCardStatementFindings(ct.targetRef, *ct.savedCard, req.Period, req.AsOf, plan)
		if err != nil {
			return TargetCompletenessItem{}, err
		}
		findings = append(findings, cardFindings...)
	}

	return finalizeTargetItem(
		CompletenessDomainCreditCards,
		ct.targetRef,
		ct.name,
		evidence,
		findings,
		covEval.isUnsupported,
		exceptionsByFP,
		req.AsOf,
	), nil
}

func evaluateBankRegisterReconciliation(
	domain string,
	targetRef SourceTargetRef,
	dest string,
	period DateRange,
	asOf string,
	plan budget.Plan,
	sourceRecords []VersionedEnvelope[SourceRecord],
) (ReconciliationEvidence, []CompletenessFinding, error) {
	var ev ReconciliationEvidence
	history, err := bankCloseHistory(plan, dest)
	if err != nil {
		return ev, nil, err
	}

	// Track cumulative recognized postings and find any receipt covering [period.From, period.Through].
	firstStart := ""
	if len(history) > 0 && history[0].Opening != nil {
		firstStart = history[0].Opening.Date
	}

	recognized := map[string]USD{}
	tips := map[string]string{}
	var (
		priorReceipt    *BankReconciliation
		coverReceipt    *BankReconciliation
		coverCurrent    BankReconciliation
		coverRecognized map[string]USD
		coverIsExact    bool
	)

	for _, old := range history {
		for _, item := range old.Selected {
			root := item.OriginalFITID
			if root == "" {
				root = item.FITID
			}
			recognized[root], err = addMoney(recognized[root], item.Amount)
			if err != nil {
				return ev, nil, err
			}
			tips[root] = item.FITID
		}
		if old.Status != "reconciled" {
			continue
		}
		if old.Date < period.From {
			rCopy := old
			priorReceipt = &rCopy
		}
		if old.Date >= period.Through && !coverIsExact {
			cur, err := currentBankClose(old, plan, recognized, tips, firstStart)
			if err != nil {
				return ev, nil, err
			}
			rCopy := old
			coverReceipt = &rCopy
			coverCurrent = cur
			coverRecognized = maps.Clone(recognized)
			coverIsExact = true
		} else if !coverIsExact && old.Date >= period.From && old.Date < period.Through {
			cur, err := currentBankClose(old, plan, recognized, tips, firstStart)
			if err != nil {
				return ev, nil, err
			}
			rCopy := old
			coverReceipt = &rCopy
			coverCurrent = cur
			coverRecognized = maps.Clone(recognized)
		}
	}

	// Compute Opening balance entering period.From.
	var openingKnown bool
	var openingCents int64
	var openingDate string

	switch {
	case priorReceipt != nil:
		if v, ok := priorReceipt.BankClose.Value(); ok {
			openingKnown = true
			openingCents = v.Cents()
			openingDate = period.From
			for _, p := range plan.BankPostings {
				if p.Deleted || p.Destination != dest {
					continue
				}
				if p.Date > priorReceipt.Date && p.Date < period.From {
					openingCents += p.Cents
				}
			}
		}
	case coverReceipt != nil && coverReceipt.Opening != nil && coverReceipt.Opening.Date <= period.From:
		openingKnown = true
		openingCents = coverReceipt.Opening.Amount.Cents()
		openingDate = period.From
		for _, p := range plan.BankPostings {
			if p.Deleted || p.Destination != dest {
				continue
			}
			if p.Date >= coverReceipt.Opening.Date && p.Date < period.From {
				openingCents += p.Cents
			}
		}
	default:
		// Fallback to latest BankLedgerBalance strictly before period.From.
		var latestLedger *budget.BankLedgerBalance
		for i := range plan.BankLedgerBalances {
			b := &plan.BankLedgerBalances[i]
			if b.Destination != dest || b.Date >= period.From {
				continue
			}
			if latestLedger == nil || b.Date > latestLedger.Date {
				latestLedger = b
			}
		}
		if latestLedger != nil {
			openingKnown = true
			openingCents = latestLedger.Cents
			openingDate = period.From
			for _, p := range plan.BankPostings {
				if p.Deleted || p.Destination != dest {
					continue
				}
				if p.Date > latestLedger.Date && p.Date < period.From {
					openingCents += p.Cents
				}
			}
		}
	}

	// Compute Activity over [period.From, period.Through] (non-deleted postings dated <= asOf).
	var activityCents int64
	for _, p := range plan.BankPostings {
		if p.Deleted || p.Destination != dest {
			continue
		}
		if p.Date >= period.From && p.Date <= period.Through {
			activityCents += p.Cents
		}
	}
	ev.Activity = KnownBalance(USDFromCents(activityCents))

	if openingKnown {
		ev.OpeningDate = openingDate
		ev.Opening = KnownBalance(USDFromCents(openingCents))
		ev.ExpectedClosing = KnownBalance(USDFromCents(openingCents + activityCents))
	}

	// Determine ObservedClosing on period.Through.
	var observedKnown bool
	var observedCents int64

	if coverReceipt != nil && coverReceipt.Date == period.Through {
		if v, ok := coverReceipt.BankClose.Value(); ok {
			observedKnown = true
			observedCents = v.Cents()
		}
	}
	if !observedKnown {
		closes := map[int64]bool{}
		for _, b := range plan.BankLedgerBalances {
			if b.Destination == dest && b.Date == period.Through {
				closes[b.Cents] = true
			}
		}
		for _, p := range plan.BankPostings {
			if !p.Deleted && p.Destination == dest && p.CloseDate == period.Through {
				closes[p.CloseCents] = true
			}
		}
		if len(closes) == 1 {
			for c := range closes {
				observedKnown = true
				observedCents = c
			}
		}
	}
	if !observedKnown {
		// Fallback to highest-authority posted A1 balances SourceRecord on period.Through.
		if rec, ok := bestPostedSourceRecordOnDate(sourceRecords, DataSourceDomainBalances, targetRef, period.Through, asOf); ok && rec.Amount != nil {
			observedKnown = true
			observedCents = rec.Amount.Cents()
		}
	}

	// Evaluate bank reconciliation status and post-close drift using bankCloseHistory / currentBankClose.
	var failureReason string
	var driftCents int64
	hasDrift := false

	if coverReceipt == nil {
		if asOf >= period.Through {
			if len(history) == 0 {
				failureReason = fmt.Sprintf("%s has no completed bank reconciliation through %s", dest, period.Through)
			} else {
				latest := history[len(history)-1].Date
				failureReason = fmt.Sprintf("%s latest bank reconciliation %s precedes %s", dest, latest, period.From)
			}
		}
	} else {
		if !coverIsExact {
			for _, row := range plan.BankPostings {
				if row.Deleted || row.Destination != dest {
					continue
				}
				if row.Date > coverReceipt.Date && row.Date <= period.Through {
					failureReason = fmt.Sprintf("%s has unreconciled postings between %s and %s", dest, coverReceipt.Date, period.Through)
					break
				}
			}
		}
		if failureReason == "" {
			if coverCurrent.CurrentDifference != nil && coverCurrent.CurrentDifference.Cents() != 0 {
				hasDrift = true
				driftCents = coverCurrent.CurrentDifference.Cents()
				failureReason = fmt.Sprintf("%s has post-close correction drift %s on reconciliation %s", dest, coverCurrent.CurrentDifference.String(), coverReceipt.Date)
			} else {
				var manualDrift USD
				for _, row := range plan.BankPostings {
					prior, selected := coverRecognized[row.FITID]
					if row.Destination != dest || !selected || row.LastCorrectionID != "" {
						continue
					}
					delta, diffErr := moneyDifference(effectiveBankAmount(row, firstStart, coverReceipt.Date), prior)
					if diffErr != nil {
						return ev, nil, diffErr
					}
					manualDrift, diffErr = addMoney(manualDrift, delta)
					if diffErr != nil {
						return ev, nil, diffErr
					}
				}
				if manualDrift.Cents() != 0 {
					hasDrift = true
					driftCents = -manualDrift.Cents()
					failureReason = fmt.Sprintf("%s has post-close register drift %s on reconciliation %s", dest, USDFromCents(driftCents).String(), coverReceipt.Date)
				}
			}
		}
		// If reconciled with zero drift on a later statement covering period.Through, observed == expected.
		if failureReason == "" && !observedKnown && openingKnown {
			observedKnown = true
			observedCents = openingCents + activityCents
		}
	}

	if observedKnown {
		ev.ObservedClosing = KnownBalance(USDFromCents(observedCents))
	}

	if hasDrift {
		ev.UnexplainedDifference = KnownBalance(USDFromCents(driftCents))
	} else if expected, expOK := ev.ExpectedClosing.Value(); expOK {
		if observed, obsOK := ev.ObservedClosing.Value(); obsOK {
			ev.UnexplainedDifference = KnownBalance(USDFromCents(observed.Cents() - expected.Cents()))
		}
	}

	var diffImpactCents int64
	if diffVal, ok := ev.UnexplainedDifference.Value(); ok && diffVal.Cents() != 0 {
		diffImpactCents = absInt64(diffVal.Cents())
		if failureReason == "" {
			failureReason = fmt.Sprintf("%s closing balance differs from expected by %s", dest, diffVal.String())
		}
	}

	if failureReason != "" {
		fp, err := FormatReconciliationExceptionFingerprint(
			FinancialExceptionCategoryUnreconciledBalance,
			period,
			[]SourceTargetRef{targetRef},
		)
		if err != nil {
			return ev, nil, err
		}
		var impactPtr *USD
		if diffImpactCents > 0 {
			v := USDFromCents(diffImpactCents)
			impactPtr = &v
		}
		return ev, []CompletenessFinding{{
			Fingerprint:     fp,
			Category:        FinancialExceptionCategoryUnreconciledBalance,
			Domain:          domain,
			Severity:        FinancialExceptionSeverityBlocking,
			CloseBlocking:   true,
			FinancialImpact: impactPtr,
			AffectedTargets: []SourceTargetRef{targetRef},
			Summary:         sanitizeCompletenessSummary(failureReason),
		}}, nil
	}

	return ev, nil, nil
}

func evaluateMerchantRuleConflictFindings(
	domain string,
	targetRef SourceTargetRef,
	dest string,
	period DateRange,
	plan budget.Plan,
) ([]CompletenessFinding, error) {
	eval, err := evaluateMerchantRules(plan, MerchantRuleApplyRequest{
		Destination: dest,
		FromDate:    period.From,
		ThroughDate: period.Through,
		Scope:       merchantRuleScopeUncategorized,
	})
	if err != nil {
		return nil, err
	}
	if eval.result.ConflictCount == 0 {
		return nil, nil
	}
	var findings []CompletenessFinding
	for _, row := range eval.result.Rows {
		if row.Status != "conflict" {
			continue
		}
		fp, err := FormatReconciliationExceptionFingerprint(
			FinancialExceptionCategoryMerchantRuleConflict,
			period,
			[]SourceTargetRef{targetRef},
			"fitid:"+row.FITID,
		)
		if err != nil {
			return nil, err
		}
		impact := USDFromCents(absInt64(row.Amount.Cents()))
		var impactPtr *USD
		if impact.Cents() > 0 {
			impactPtr = &impact
		}
		findings = append(findings, CompletenessFinding{
			Fingerprint:     fp,
			Category:        FinancialExceptionCategoryMerchantRuleConflict,
			Domain:          domain,
			Severity:        FinancialExceptionSeverityBlocking,
			CloseBlocking:   true,
			FinancialImpact: impactPtr,
			AffectedTargets: []SourceTargetRef{targetRef},
			Summary: sanitizeCompletenessSummary(fmt.Sprintf(
				"Multiple enabled merchant rules (%s) match posting %s (%s, %s)",
				strings.Join(row.ConflictingRules, ", "),
				row.FITID,
				row.Payee,
				impact.String(),
			)),
		})
	}
	return findings, nil
}

func evaluateSavedCardStatementFindings(
	targetRef SourceTargetRef,
	card budget.SavedCard,
	period DateRange,
	asOf string,
	plan budget.Plan,
) ([]CompletenessFinding, error) {
	months, err := enumerateCalendarMonthsInRange(period)
	if err != nil {
		return nil, err
	}
	// Include one month past period.Through because late-month statement closes pay in the next month.
	lastTime, err := time.Parse("2006-01", months[len(months)-1])
	if err != nil {
		return nil, err
	}
	paymentMonths := make([]time.Time, 0, len(months)+1)
	for _, m := range months {
		t, parseErr := time.Parse("2006-01", m)
		if parseErr != nil {
			return nil, parseErr
		}
		paymentMonths = append(paymentMonths, t)
	}
	if nextMonth := lastTime.AddDate(0, 1, 0); nextMonth.Year() <= monthlyCloseMaxCivilYear {
		paymentMonths = append(paymentMonths, nextMonth)
	}

	type cycleKey struct {
		close string
		due   string
	}
	seen := make(map[cycleKey]bool)
	var unentered []budget.CardPayment
	for _, pm := range paymentMonths {
		for _, pay := range plan.CardPayments(pm) {
			if pay.CardID != card.ID {
				continue
			}
			if pay.Close < period.From || pay.Close > period.Through || pay.Close > asOf {
				continue
			}
			k := cycleKey{close: pay.Close, due: pay.Due}
			if seen[k] {
				continue
			}
			seen[k] = true
			if !pay.Entered {
				unentered = append(unentered, pay)
			}
		}
	}
	if len(unentered) == 0 {
		return nil, nil
	}
	slices.SortFunc(unentered, func(a, b budget.CardPayment) int {
		return cmp.Or(cmp.Compare(a.Close, b.Close), cmp.Compare(a.Due, b.Due))
	})

	fp, err := FormatReconciliationExceptionFingerprint(
		FinancialExceptionCategoryUnreconciledBalance,
		period,
		[]SourceTargetRef{targetRef},
		"card_statement",
	)
	if err != nil {
		return nil, err
	}
	parts := make([]string, len(unentered))
	for i, pay := range unentered {
		parts[i] = fmt.Sprintf("statement closing %s (payment %s)", pay.Close, pay.Due)
	}
	return []CompletenessFinding{{
		Fingerprint:     fp,
		Category:        FinancialExceptionCategoryUnreconciledBalance,
		Domain:          CompletenessDomainCreditCards,
		Severity:        FinancialExceptionSeverityBlocking,
		CloseBlocking:   true,
		AffectedTargets: []SourceTargetRef{targetRef},
		Summary:         sanitizeCompletenessSummary(fmt.Sprintf("%s has unentered card statement(s): %s", targetRef, strings.Join(parts, "; "))),
	}}, nil
}

func evaluateInvestmentTarget(
	domain string,
	targetRef SourceTargetRef,
	acct InvestmentAccount,
	history []InvestmentAccountDetail,
	allFlows []InvestmentFlow,
	quoteBySymbol map[string]QuoteObservation,
	req FinancialCompletenessRequest,
	covIndex *completenessCoverageIndex,
	crossFindings []CompletenessFinding,
	exceptionsByFP map[string]ExceptionState,
	policyExcluded bool,
) (TargetCompletenessItem, error) {
	if policyExcluded {
		return TargetCompletenessItem{
			Domain:     domain,
			TargetRef:  targetRef,
			Name:       acct.Name,
			Status:     CompletenessStatusPolicyExcluded,
			CloseReady: true,
			Findings:   []CompletenessFinding{},
		}, nil
	}

	covEval, err := covIndex.evaluateTargetCoverage(domain, targetRef)
	if err != nil {
		return TargetCompletenessItem{}, err
	}
	evidence := covEval.evidence
	findings := make([]CompletenessFinding, 0, len(covEval.findings)+len(crossFindings)+2)
	findings = append(findings, covEval.findings...)
	findings = append(findings, crossFindings...)

	// Opening valuation: latest <= day before period.From, fallback to valuation on period.From.
	prevDay, err := addSyncCivilDays(req.Period.From, -1)
	if err != nil {
		return TargetCompletenessItem{}, err
	}
	openDetail, hasOpen := valuationAsOf(history, prevDay)
	if !hasOpen {
		if d0, ok0 := valuationAsOf(history, req.Period.From); ok0 && d0.Account.AsOf == req.Period.From {
			openDetail = d0
			hasOpen = true
		}
	}
	if hasOpen && !openDetail.Account.Archived {
		if v, ok := openDetail.Account.Balance.Value(); ok {
			evidence.OpeningDate = openDetail.Account.AsOf
			evidence.Opening = KnownBalance(v)
		}
	}

	// Net investment cash flows during [period.From, period.Through] (dated <= asOf).
	var netFlowCents int64
	for _, f := range allFlows {
		if f.Date > req.AsOf || f.Date < req.Period.From || f.Date > req.Period.Through {
			continue
		}
		if f.Kind != "" {
			continue
		}
		if f.ToAccount == acct.ID {
			netFlowCents += f.Amount.Cents()
		}
		if f.FromAccount == acct.ID {
			netFlowCents -= f.Amount.Cents()
		}
	}
	evidence.Activity = KnownBalance(USDFromCents(netFlowCents))

	// Closing valuation as of period.Through.
	closeDetail, hasClose := valuationAsOf(history, req.Period.Through)
	if !hasClose || closeDetail.Account.Archived {
		if req.AsOf >= req.Period.Through {
			fp, err := FormatReconciliationExceptionFingerprint(
				FinancialExceptionCategoryUnreconciledBalance,
				req.Period,
				[]SourceTargetRef{targetRef},
			)
			if err != nil {
				return TargetCompletenessItem{}, err
			}
			findings = append(findings, CompletenessFinding{
				Fingerprint:     fp,
				Category:        FinancialExceptionCategoryUnreconciledBalance,
				Domain:          domain,
				Severity:        FinancialExceptionSeverityBlocking,
				CloseBlocking:   true,
				AffectedTargets: []SourceTargetRef{targetRef},
				Summary:         sanitizeCompletenessSummary(fmt.Sprintf("%s has no valuation on or before %s", targetRef, req.Period.Through)),
			})
		}
	} else {
		obsBal, obsKnown := closeDetail.Account.Balance.Value()
		if !obsKnown {
			fp, err := FormatReconciliationExceptionFingerprint(
				FinancialExceptionCategoryUnreconciledBalance,
				req.Period,
				[]SourceTargetRef{targetRef},
			)
			if err != nil {
				return TargetCompletenessItem{}, err
			}
			findings = append(findings, CompletenessFinding{
				Fingerprint:     fp,
				Category:        FinancialExceptionCategoryUnreconciledBalance,
				Domain:          domain,
				Severity:        FinancialExceptionSeverityBlocking,
				CloseBlocking:   true,
				AffectedTargets: []SourceTargetRef{targetRef},
				Summary:         sanitizeCompletenessSummary(fmt.Sprintf("%s balance is unknown as of %s", targetRef, closeDetail.Account.AsOf)),
			})
		} else {
			evidence.ObservedClosing = KnownBalance(obsBal)
			if len(closeDetail.Account.Holdings) > 0 {
				evidence.ExpectedClosing = KnownBalance(closeDetail.ItemizedValue)
				diffCents := obsBal.Cents() - closeDetail.ItemizedValue.Cents()
				evidence.UnexplainedDifference = KnownBalance(USDFromCents(diffCents))
				if closeDetail.HoldingsStatus != "reconciled" || diffCents != 0 {
					fp, err := FormatReconciliationExceptionFingerprint(
						FinancialExceptionCategoryPositionMismatch,
						req.Period,
						[]SourceTargetRef{targetRef},
					)
					if err != nil {
						return TargetCompletenessItem{}, err
					}
					impact := USDFromCents(absInt64(diffCents))
					var impactPtr *USD
					if impact.Cents() > 0 {
						impactPtr = &impact
					}
					findings = append(findings, CompletenessFinding{
						Fingerprint:     fp,
						Category:        FinancialExceptionCategoryPositionMismatch,
						Domain:          domain,
						Severity:        FinancialExceptionSeverityBlocking,
						CloseBlocking:   true,
						FinancialImpact: impactPtr,
						AffectedTargets: []SourceTargetRef{targetRef},
						Summary: sanitizeCompletenessSummary(fmt.Sprintf(
							"%s holdings status is %s (statement %s vs itemized %s, difference %s)",
							targetRef,
							closeDetail.HoldingsStatus,
							obsBal.String(),
							closeDetail.ItemizedValue.String(),
							USDFromCents(diffCents).String(),
						)),
					})
				}
			} else {
				// Balance-only valuation (e.g., 401k / HSA statement without itemized holdings).
				evidence.ExpectedClosing = KnownBalance(obsBal)
				evidence.UnexplainedDifference = KnownBalance(USDFromCents(0))
			}

			// Quote freshness check for non-cash security holdings.
			quoteAnchor := minISOString(req.Period.Through, req.AsOf)
			quoteFailures, err := checkInvestmentAccountQuotes(closeDetail, quoteBySymbol, quoteAnchor, req.AsOf, req.EffectiveQuoteMaxAgeDays())
			if err != nil {
				return TargetCompletenessItem{}, err
			}
			if len(quoteFailures) > 0 {
				fp, err := FormatReconciliationExceptionFingerprint(
					FinancialExceptionCategoryPositionMismatch,
					req.Period,
					[]SourceTargetRef{targetRef},
					"quotes",
				)
				if err != nil {
					return TargetCompletenessItem{}, err
				}
				findings = append(findings, CompletenessFinding{
					Fingerprint:     fp,
					Category:        FinancialExceptionCategoryPositionMismatch,
					Domain:          domain,
					Severity:        FinancialExceptionSeverityBlocking,
					CloseBlocking:   true,
					AffectedTargets: []SourceTargetRef{targetRef},
					Summary:         sanitizeCompletenessSummary(fmt.Sprintf("%s has missing or stale security quotes: %s", targetRef, strings.Join(quoteFailures, "; "))),
				})
			}
		}
	}

	return finalizeTargetItem(
		domain,
		targetRef,
		acct.Name,
		evidence,
		findings,
		covEval.isUnsupported,
		exceptionsByFP,
		req.AsOf,
	), nil
}

func checkInvestmentAccountQuotes(
	detail InvestmentAccountDetail,
	quoteBySymbol map[string]QuoteObservation,
	periodThrough string,
	asOf string,
	maxAgeDays int,
) ([]string, error) {
	seen := make(map[string]struct{})
	for _, h := range detail.Account.Holdings {
		if h.AssetClass == RebalancingHoldingsAssetClassKindCash || h.Value.Cents() <= 0 {
			continue
		}
		trimmed := strings.TrimSpace(h.Symbol)
		if trimmed == "" {
			continue
		}
		if norm, err := quotes.NormalizeSymbol(trimmed); err == nil {
			seen[norm] = struct{}{}
		} else {
			seen[strings.ToUpper(trimmed)] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return nil, nil
	}
	symbols := make([]string, 0, len(seen))
	for sym := range seen {
		symbols = append(symbols, sym)
	}
	slices.Sort(symbols)

	var failures []string
	for _, sym := range symbols {
		obs, ok := quoteBySymbol[sym]
		if !ok {
			failures = append(failures, fmt.Sprintf("%s missing quote on or before %s", sym, asOf))
			continue
		}
		quoteDate := obs.AsOf.UTC().Format(time.DateOnly)
		ageDays, err := monthlyCloseDaysBetween(quoteDate, periodThrough)
		if err != nil {
			return nil, err
		}
		if ageDays > maxAgeDays {
			failures = append(failures, fmt.Sprintf("%s quote %s is %dd before %s (max %dd)", sym, quoteDate, ageDays, periodThrough, maxAgeDays))
		}
	}
	return failures, nil
}

func evaluatePayrollTarget(
	pt discoveredPayrollTarget,
	req FinancialCompletenessRequest,
	plan budget.Plan,
	sourceRecords []VersionedEnvelope[SourceRecord],
	crossEval crossAccountMatchEvaluation,
	covIndex *completenessCoverageIndex,
	crossFindings []CompletenessFinding,
	exceptionsByFP map[string]ExceptionState,
	policyExcluded bool,
) (TargetCompletenessItem, error) {
	if policyExcluded {
		return TargetCompletenessItem{
			Domain:     CompletenessDomainPayroll,
			TargetRef:  pt.targetRef,
			Name:       pt.name,
			Status:     CompletenessStatusPolicyExcluded,
			CloseReady: true,
			Findings:   []CompletenessFinding{},
		}, nil
	}

	covEval, err := covIndex.evaluateTargetCoverage(CompletenessDomainPayroll, pt.targetRef)
	if err != nil {
		return TargetCompletenessItem{}, err
	}
	evidence := covEval.evidence
	findings := make([]CompletenessFinding, 0, len(covEval.findings)+len(crossFindings))
	findings = append(findings, covEval.findings...)
	findings = append(findings, crossFindings...)

	// Collect canonical posted payroll records for this entity inside [period.From, period.Through].
	canonicalPayrolls := collectCanonicalPayrollEntries(sourceRecords, req.AsOf)

	linkedPayrollCents := make(map[string]int64)
	for _, p := range plan.BankPostings {
		if p.Deleted || p.CrossAccountLink == nil {
			continue
		}
		if p.CrossAccountLink.Kind == budget.CrossAccountLinkPayrollNetDeposit && p.CrossAccountLink.SourceRecordID != "" {
			linkedPayrollCents[p.CrossAccountLink.SourceRecordID] += p.CrossAccountLink.PrincipalCents
		}
	}

	unambigNetBySource := make(map[string]int64)
	unambigContribBySource := make(map[string]int64)
	for _, c := range crossEval.Candidates {
		if c.Status != CrossAccountMatchStatusUnambiguous || c.SourceRecordID == "" {
			continue
		}
		switch c.Kind {
		case CrossAccountMatchKindPayrollNetDeposit:
			unambigNetBySource[c.SourceRecordID] += c.Principal.Cents()
		case CrossAccountMatchKindPayrollRetirementContribution, CrossAccountMatchKindPayrollHSAContribution:
			unambigContribBySource[c.SourceRecordID] += c.Principal.Cents()
		}
	}

	var expectedTotal int64
	var observedTotal int64
	payrollCount := 0
	for _, pe := range canonicalPayrolls {
		if pe.record.TargetRef != pt.targetRef {
			continue
		}
		if !dateInRange(pe.record.EffectiveDate, req.Period) || pe.record.EffectiveDate > req.AsOf {
			continue
		}
		payrollCount++
		expectedTotal += pe.netPayCents
		var linked int64
		for id := range pe.memberIDs {
			linked += linkedPayrollCents[id]
		}
		if linked > 0 {
			observedTotal += linked
		} else {
			observedTotal += unambigNetBySource[pe.record.ID]
		}
		if pb := pe.record.PayrollBreakdown; pb != nil {
			if pb.PreTaxRetirement != nil {
				expectedTotal += pb.PreTaxRetirement.Cents()
			}
			if pb.RothRetirement != nil {
				expectedTotal += pb.RothRetirement.Cents()
			}
			if pb.HSAContribution != nil {
				expectedTotal += pb.HSAContribution.Cents()
			}
		}
		observedTotal += unambigContribBySource[pe.record.ID]
	}

	if payrollCount > 0 {
		evidence.OpeningDate = req.Period.From
		evidence.Opening = KnownBalance(USDFromCents(0))
		evidence.Activity = KnownBalance(USDFromCents(expectedTotal))
		evidence.ExpectedClosing = KnownBalance(USDFromCents(expectedTotal))
		evidence.ObservedClosing = KnownBalance(USDFromCents(observedTotal))
		evidence.UnexplainedDifference = KnownBalance(USDFromCents(observedTotal - expectedTotal))
	} else if covEval.coverageReady {
		evidence.OpeningDate = req.Period.From
		evidence.Opening = KnownBalance(USDFromCents(0))
		evidence.Activity = KnownBalance(USDFromCents(0))
		evidence.ExpectedClosing = KnownBalance(USDFromCents(0))
		evidence.ObservedClosing = KnownBalance(USDFromCents(0))
		evidence.UnexplainedDifference = KnownBalance(USDFromCents(0))
	}

	return finalizeTargetItem(
		CompletenessDomainPayroll,
		pt.targetRef,
		pt.name,
		evidence,
		findings,
		covEval.isUnsupported,
		exceptionsByFP,
		req.AsOf,
	), nil
}

func evaluateLoanTarget(
	lt discoveredLoanTarget,
	req FinancialCompletenessRequest,
	plan budget.Plan,
	sourceRecords []VersionedEnvelope[SourceRecord],
	covIndex *completenessCoverageIndex,
	crossFindings []CompletenessFinding,
	exceptionsByFP map[string]ExceptionState,
	policyExcluded bool,
) (TargetCompletenessItem, error) {
	if policyExcluded {
		return TargetCompletenessItem{
			Domain:     CompletenessDomainLoans,
			TargetRef:  lt.targetRef,
			Name:       lt.loanID,
			Status:     CompletenessStatusPolicyExcluded,
			CloseReady: true,
			Findings:   []CompletenessFinding{},
		}, nil
	}

	covEval, err := covIndex.evaluateTargetCoverage(CompletenessDomainLoans, lt.targetRef)
	if err != nil {
		return TargetCompletenessItem{}, err
	}
	evidence := covEval.evidence
	findings := make([]CompletenessFinding, 0, len(covEval.findings)+len(crossFindings)+1)
	findings = append(findings, covEval.findings...)
	findings = append(findings, crossFindings...)

	if lt.loan != nil && lt.loan.Date <= req.Period.Through {
		loan := *lt.loan
		var openBal USD
		var openDate string
		if loan.Date >= req.Period.From {
			openBal = USDFromCents(loan.Principal)
			openDate = loan.Date
		} else {
			prevDay, err := addSyncCivilDays(req.Period.From, -1)
			if err != nil {
				return TargetCompletenessItem{}, err
			}
			_, openBal, err = lenderPrincipalAsOf(plan, loan, prevDay)
			if err != nil {
				return TargetCompletenessItem{}, err
			}
			openDate = req.Period.From
		}
		_, closeBal, err := lenderPrincipalAsOf(plan, loan, req.Period.Through)
		if err != nil {
			return TargetCompletenessItem{}, err
		}
		evidence.OpeningDate = openDate
		evidence.Opening = KnownBalance(openBal)
		evidence.Activity = KnownBalance(USDFromCents(closeBal.Cents() - openBal.Cents()))
		evidence.ExpectedClosing = KnownBalance(closeBal)

		// Compare canonical lender register against latest posted A1 liabilities record in [period.From, period.Through].
		if rec, ok := bestPostedSourceRecordInRange(sourceRecords, DataSourceDomainLiabilities, lt.targetRef, req.Period, req.AsOf); ok && rec.Amount != nil {
			_, canonAtRecDate, err := lenderPrincipalAsOf(plan, loan, rec.EffectiveDate)
			if err != nil {
				return TargetCompletenessItem{}, err
			}
			diffCents := rec.Amount.Cents() - canonAtRecDate.Cents()
			if rec.EffectiveDate == req.Period.Through {
				evidence.ObservedClosing = KnownBalance(*rec.Amount)
			} else {
				evidence.ObservedClosing = KnownBalance(USDFromCents(closeBal.Cents() + diffCents))
			}
			evidence.UnexplainedDifference = KnownBalance(USDFromCents(diffCents))

			if diffCents != 0 {
				fp, err := FormatReconciliationExceptionFingerprint(
					FinancialExceptionCategoryLoanPaymentDiscrepancy,
					req.Period,
					[]SourceTargetRef{lt.targetRef},
				)
				if err != nil {
					return TargetCompletenessItem{}, err
				}
				impact := USDFromCents(absInt64(diffCents))
				findings = append(findings, CompletenessFinding{
					Fingerprint:     fp,
					Category:        FinancialExceptionCategoryLoanPaymentDiscrepancy,
					Domain:          CompletenessDomainLoans,
					Severity:        FinancialExceptionSeverityBlocking,
					CloseBlocking:   true,
					FinancialImpact: &impact,
					AffectedTargets: []SourceTargetRef{lt.targetRef},
					Summary: sanitizeCompletenessSummary(fmt.Sprintf(
						"%s reported balance %s on %s diverges from lender register %s by %s",
						lt.targetRef,
						rec.Amount.String(),
						rec.EffectiveDate,
						canonAtRecDate.String(),
						USDFromCents(diffCents).String(),
					)),
				})
			}
		} else if covEval.coverageReady {
			evidence.ObservedClosing = KnownBalance(closeBal)
			evidence.UnexplainedDifference = KnownBalance(USDFromCents(0))
		}
	}

	return finalizeTargetItem(
		CompletenessDomainLoans,
		lt.targetRef,
		lt.loanID,
		evidence,
		findings,
		covEval.isUnsupported,
		exceptionsByFP,
		req.AsOf,
	), nil
}

func evaluateBudgetDomainItem(
	ctx context.Context,
	req FinancialCompletenessRequest,
	plan budget.Plan,
	exceptionsByFP map[string]ExceptionState,
	policyExcluded bool,
) (TargetCompletenessItem, error) {
	const budgetItemName = "Household Budget"
	if policyExcluded {
		return TargetCompletenessItem{
			Domain:     CompletenessDomainBudget,
			Name:       budgetItemName,
			Status:     CompletenessStatusPolicyExcluded,
			CloseReady: true,
			Findings:   []CompletenessFinding{},
		}, nil
	}

	months, err := enumerateCalendarMonthsInRange(req.Period)
	if err != nil {
		return TargetCompletenessItem{}, err
	}
	closesByMonth := make(map[string]budget.MonthClose, len(plan.Closes))
	for _, c := range plan.Closes {
		closesByMonth[c.Month] = c
	}

	var awaitingMonths []string
	var unreconciledMonths []string
	for _, m := range months {
		if _, ok := closesByMonth[m]; ok {
			continue
		}
		_, monthEnd, err := monthlyCloseMonthBounds(m)
		if err != nil {
			return TargetCompletenessItem{}, err
		}
		if req.AsOf < monthEnd {
			awaitingMonths = append(awaitingMonths, m)
		} else {
			unreconciledMonths = append(unreconciledMonths, m)
		}
	}

	var evidence ReconciliationEvidence
	firstMonth := months[0]
	lastMonth := months[len(months)-1]
	cal, err := calendarFor(ctx, plan, firstMonth, lastMonth, USD{})
	if err != nil {
		return TargetCompletenessItem{}, err
	}
	if len(cal.Days) > 0 {
		firstDay := cal.Days[0]
		lastDay := cal.Days[len(cal.Days)-1]
		if firstClose, ok := firstDay.Closing.Value(); ok {
			openCents := firstClose.Cents() - firstDay.NetChange.Cents()
			evidence.OpeningDate = firstDay.Date
			evidence.Opening = KnownBalance(USDFromCents(openCents))
		}
		var netActivityCents int64
		for _, d := range cal.Days {
			netActivityCents += d.NetChange.Cents()
		}
		evidence.Activity = KnownBalance(USDFromCents(netActivityCents))
		if projClose, ok := lastDay.Closing.Value(); ok {
			evidence.ExpectedClosing = KnownBalance(projClose)
		}
	}
	if closeRec, ok := closesByMonth[lastMonth]; ok {
		actual := USDFromCents(closeRec.Actual)
		evidence.ObservedClosing = KnownBalance(actual)
		if len(unreconciledMonths) == 0 && len(awaitingMonths) == 0 {
			if _, expKnown := evidence.ExpectedClosing.Value(); !expKnown {
				evidence.ExpectedClosing = KnownBalance(actual)
			}
			evidence.UnexplainedDifference = KnownBalance(USDFromCents(0))
		}
	}

	var findings []CompletenessFinding
	if len(awaitingMonths) > 0 {
		fp, err := FormatReconciliationExceptionFingerprint(
			FinancialExceptionCategoryAwaitingSync,
			req.Period,
			nil,
			"budget",
		)
		if err != nil {
			return TargetCompletenessItem{}, err
		}
		findings = append(findings, CompletenessFinding{
			Fingerprint:     fp,
			Category:        FinancialExceptionCategoryAwaitingSync,
			Domain:          CompletenessDomainBudget,
			Severity:        FinancialExceptionSeverityBlocking,
			CloseBlocking:   true,
			AffectedTargets: []SourceTargetRef{},
			Summary:         sanitizeCompletenessSummary(fmt.Sprintf("Budget month(s) %s have not ended as of %s", strings.Join(awaitingMonths, ", "), req.AsOf)),
		})
	}
	if len(unreconciledMonths) > 0 {
		fp, err := FormatReconciliationExceptionFingerprint(
			FinancialExceptionCategoryBudgetUnreconciled,
			req.Period,
			nil,
			"budget",
		)
		if err != nil {
			return TargetCompletenessItem{}, err
		}
		findings = append(findings, CompletenessFinding{
			Fingerprint:     fp,
			Category:        FinancialExceptionCategoryBudgetUnreconciled,
			Domain:          CompletenessDomainBudget,
			Severity:        FinancialExceptionSeverityBlocking,
			CloseBlocking:   true,
			AffectedTargets: []SourceTargetRef{},
			Summary:         sanitizeCompletenessSummary(fmt.Sprintf("Budget month(s) %s are not reconciled", strings.Join(unreconciledMonths, ", "))),
		})
	}

	return finalizeTargetItem(
		CompletenessDomainBudget,
		"",
		budgetItemName,
		evidence,
		findings,
		false,
		exceptionsByFP,
		req.AsOf,
	), nil
}

// ---------------------------------------------------------------------------
// Finalization, C6 Authorization & Precedence
// ---------------------------------------------------------------------------

func isExceptionAuthorizedAsOf(st ExceptionState, asOf string) bool {
	switch st.Status {
	case ExceptionStatusAcknowledged:
		return true
	case ExceptionStatusSnoozed:
		// Strict inequality: asOf < snoozedUntil authorizes; asOf >= snoozedUntil is expired.
		return st.SnoozedUntil != "" && asOf < st.SnoozedUntil
	default:
		return false
	}
}

func targetStateForFindingCategory(category string) string {
	switch category {
	case FinancialExceptionCategoryUnsupportedDomain:
		return CompletenessStatusUnsupported
	case FinancialExceptionCategoryMissingSyncCoverage:
		return CompletenessStatusMissingCoverage
	case FinancialExceptionCategoryStaleSyncCoverage:
		return CompletenessStatusStale
	case FinancialExceptionCategoryAwaitingSync:
		return CompletenessStatusAwaitingSync
	case FinancialExceptionCategoryAwaitingSettlement:
		return CompletenessStatusAwaitingSettlement
	case FinancialExceptionCategoryAmbiguousTransfer,
		FinancialExceptionCategoryMerchantRuleConflict:
		return CompletenessStatusAmbiguous
	default:
		return CompletenessStatusUnreconciled
	}
}

func finalizeTargetItem(
	domain string,
	targetRef SourceTargetRef,
	name string,
	evidence ReconciliationEvidence,
	rawFindings []CompletenessFinding,
	isUnsupported bool,
	exceptionsByFP map[string]ExceptionState,
	asOf string,
) TargetCompletenessItem {
	// Deduplicate findings by Fingerprint within the target item.
	byFP := make(map[string]CompletenessFinding, len(rawFindings))
	for _, f := range rawFindings {
		if f.AffectedTargets == nil {
			f.AffectedTargets = []SourceTargetRef{}
		}
		if st, exists := exceptionsByFP[f.Fingerprint]; exists {
			f.ExceptionStatus = st.Status
			if targetStateForFindingCategory(f.Category) != CompletenessStatusUnsupported {
				f.Authorized = isExceptionAuthorizedAsOf(st, asOf)
			}
		}
		if _, dup := byFP[f.Fingerprint]; !dup {
			byFP[f.Fingerprint] = f
		}
	}

	findings := make([]CompletenessFinding, 0, len(byFP))
	var authorizedFPs []string
	var worstUnauthorizedState string
	hasAuthorized := false

	for _, f := range byFP {
		findings = append(findings, f)
		state := targetStateForFindingCategory(f.Category)
		if state == CompletenessStatusUnsupported {
			isUnsupported = true
			continue
		}
		if f.Authorized {
			hasAuthorized = true
			authorizedFPs = append(authorizedFPs, f.Fingerprint)
		} else if f.CloseBlocking {
			worstUnauthorizedState = higherPerTargetStatus(worstUnauthorizedState, state)
		}
	}

	slices.SortFunc(findings, func(a, b CompletenessFinding) int {
		return strings.Compare(a.Fingerprint, b.Fingerprint)
	})
	slices.Sort(authorizedFPs)

	var status string
	switch {
	case isUnsupported:
		status = CompletenessStatusUnsupported
	case worstUnauthorizedState != "":
		status = worstUnauthorizedState
	case hasAuthorized:
		status = CompletenessStatusCompleteWithAuthorizedExceptions
	default:
		status = CompletenessStatusCompleteReconciled
	}

	return TargetCompletenessItem{
		Domain:              domain,
		TargetRef:           targetRef,
		Name:                name,
		Status:              status,
		CloseReady:          IsCompletenessStatusCloseReady(status),
		Evidence:            evidence,
		Findings:            findings,
		AuthorizedException: authorizedFPs,
	}
}

// ---------------------------------------------------------------------------
// Small Deterministic Helpers
// ---------------------------------------------------------------------------

func mergeBalanceEvidence(dst *ReconciliationEvidence, src ReconciliationEvidence) {
	dst.OpeningDate = src.OpeningDate
	dst.Opening = src.Opening
	dst.Activity = src.Activity
	dst.ExpectedClosing = src.ExpectedClosing
	dst.ObservedClosing = src.ObservedClosing
	dst.UnexplainedDifference = src.UnexplainedDifference
}

func bestPostedSourceRecordOnDate(
	records []VersionedEnvelope[SourceRecord],
	domain DataSourceDomain,
	targetRef SourceTargetRef,
	date string,
	asOf string,
) (SourceRecord, bool) {
	var best SourceRecord
	found := false
	for _, env := range records {
		rec := env.Payload
		if rec.Domain != domain || rec.TargetRef != targetRef {
			continue
		}
		if rec.LifecycleState != SourceRecordStatePosted || rec.EffectiveDate != date || rec.EffectiveDate > asOf {
			continue
		}
		if !found || rec.AuthorityRank < best.AuthorityRank || (rec.AuthorityRank == best.AuthorityRank && rec.ID < best.ID) {
			best = rec
			found = true
		}
	}
	return best, found
}

func bestPostedSourceRecordInRange(
	records []VersionedEnvelope[SourceRecord],
	domain DataSourceDomain,
	targetRef SourceTargetRef,
	period DateRange,
	asOf string,
) (SourceRecord, bool) {
	var best SourceRecord
	found := false
	for _, env := range records {
		rec := env.Payload
		if rec.Domain != domain || rec.TargetRef != targetRef {
			continue
		}
		if rec.LifecycleState != SourceRecordStatePosted {
			continue
		}
		if rec.EffectiveDate < period.From || rec.EffectiveDate > period.Through || rec.EffectiveDate > asOf {
			continue
		}
		if !found ||
			rec.EffectiveDate > best.EffectiveDate ||
			(rec.EffectiveDate == best.EffectiveDate && rec.AuthorityRank < best.AuthorityRank) ||
			(rec.EffectiveDate == best.EffectiveDate && rec.AuthorityRank == best.AuthorityRank && rec.ID < best.ID) {
			best = rec
			found = true
		}
	}
	return best, found
}

func enumerateCalendarMonthsInRange(period DateRange) ([]string, error) {
	start, err := time.Parse("2006-01", period.From[:7])
	if err != nil {
		return nil, err
	}
	end, err := time.Parse("2006-01", period.Through[:7])
	if err != nil {
		return nil, err
	}
	var out []string
	for cur := start; !cur.After(end); cur = cur.AddDate(0, 1, 0) {
		out = append(out, cur.Format("2006-01"))
	}
	return out, nil
}

func cloneCompletenessFinding(f CompletenessFinding) CompletenessFinding {
	cp := f
	cp.FinancialImpact = cloneOtherAssetUSD(f.FinancialImpact)
	if f.AffectedTargets != nil {
		cp.AffectedTargets = slices.Clone(f.AffectedTargets)
	} else {
		cp.AffectedTargets = []SourceTargetRef{}
	}
	return cp
}

func sanitizeCompletenessSummary(raw string) string {
	var b strings.Builder
	b.Grow(min(len(raw), FinancialExceptionMaxEvidenceSummaryBytes))
	for _, r := range raw {
		if unicode.IsControl(r) {
			r = ' '
		}
		if b.Len()+utf8.RuneLen(r) > FinancialExceptionMaxEvidenceSummaryBytes {
			break
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "completeness finding"
	}
	return out
}
