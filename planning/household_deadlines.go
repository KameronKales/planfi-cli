package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// HouseholdDeadlines aggregates overdue and upcoming household and statutory
// compliance deadlines across all 10 canonical HouseholdDeadlines/v1 categories
// within [req.From, req.Through] inside a single read-only snapshot transaction.
//
// Missing owner birth dates (for active RMD-eligible retirement accounts),
// unscheduled property tax on active RealEstateProperty records, and unscheduled
// LLC filings on active llc HouseholdEntity records are reported explicitly in
// MissingInputs with Complete=false rather than fabricating county or state due
// dates. Local DocumentRef URIs and advisor contact details are never exposed.
func (h *Household) HouseholdDeadlines(ctx context.Context, req HouseholdDeadlinesRequest) (HouseholdDeadlinesResult, error) {
	if err := ctx.Err(); err != nil {
		return HouseholdDeadlinesResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return HouseholdDeadlinesResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (HouseholdDeadlinesResult, error) {
		return householdDeadlinesTx(ctx, tx, canon)
	})
}

func householdDeadlinesTx(
	ctx context.Context,
	tx household.Reader,
	req HouseholdDeadlinesRequest,
) (HouseholdDeadlinesResult, error) {
	if err := ctx.Err(); err != nil {
		return HouseholdDeadlinesResult{}, err
	}
	from := req.From
	through := req.Through
	asOf := req.EffectiveAsOf()
	includeStatutory := req.EffectiveIncludeStatutoryDefaults()
	estateInterval := req.EffectiveEstateReviewIntervalYears()

	fromTime, err := validateHouseholdDeadlineCivilDate("from", from)
	if err != nil {
		return HouseholdDeadlinesResult{}, err
	}
	throughTime, err := validateHouseholdDeadlineCivilDate("through", through)
	if err != nil {
		return HouseholdDeadlinesResult{}, err
	}
	asOfTime, err := validateHouseholdDeadlineCivilDate("asOf", asOf)
	if err != nil {
		return HouseholdDeadlinesResult{}, err
	}
	endOfAsOfDay, err := endOfCivilUTCDay(asOf)
	if err != nil {
		return HouseholdDeadlinesResult{}, err
	}

	sq := storage.AsOfQuery{EffectiveDate: asOf}
	asOfQuery := AsOfQuery{EffectiveDate: asOf}

	// Optional scenario supplies RMD/Medicare owner birth dates and estimated-tax inputs.
	var (
		scenarioPlan Plan
		hasScenario  bool
	)
	if req.Scenario != "" {
		s, err := storage.Read(tx, req.Scenario)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) || errors.Is(err, storage.ErrScenarioArchived) {
				return HouseholdDeadlinesResult{}, &locatedError{pointer: "/scenario", cause: err}
			}
			return HouseholdDeadlinesResult{}, err
		}
		plan, err := decodeStoredPlanForRMDSchedule(s.Input)
		if err != nil {
			return HouseholdDeadlinesResult{}, &locatedError{pointer: "/scenario", cause: err}
		}
		scenarioPlan = plan
		hasScenario = true
	}

	wantBudgetBill := req.IncludesCategory(DeadlineCategoryBudgetBill)
	wantEstimatedTax := req.IncludesCategory(DeadlineCategoryEstimatedTax)
	wantRMD := req.IncludesCategory(DeadlineCategoryRMD)
	wantEquity := req.IncludesCategory(DeadlineCategoryEquityVesting)
	wantOpenEnroll := req.IncludesCategory(DeadlineCategoryOpenEnrollment)
	wantInsurance := req.IncludesCategory(DeadlineCategoryInsuranceRenewal)
	wantPropertyTax := req.IncludesCategory(DeadlineCategoryPropertyTax)
	wantLLCFiling := req.IncludesCategory(DeadlineCategoryLLCFiling)
	wantDocExpiry := req.IncludesCategory(DeadlineCategoryDocumentExpiration)
	wantEstateReview := req.IncludesCategory(DeadlineCategoryEstateReview)

	// Shared cross-category reads loaded once inside this snapshot transaction.
	var (
		budgetPlan         budget.Plan
		hasBudgetPlan      bool
		activeProperties   []RealEstateProperty
		activePropertyIDs  map[string]bool
		activeLLCs         []HouseholdEntity
		activeDocs         []DocumentRef
		activeTaxPositions map[int]TaxYearPosition
	)

	if wantBudgetBill || wantPropertyTax || wantLLCFiling {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return HouseholdDeadlinesResult{}, err
		}
		budgetPlan = p
		hasBudgetPlan = true
	}

	if wantBudgetBill || wantPropertyTax {
		props, propIDs, err := loadActiveRealEstatePropertiesForDeadlines(tx, sq, asOf)
		if err != nil {
			return HouseholdDeadlinesResult{}, err
		}
		activeProperties = props
		activePropertyIDs = propIDs
	}

	if wantEstimatedTax || wantLLCFiling {
		llcs, err := loadActiveLLCEntitiesForDeadlines(tx, asOfQuery)
		if err != nil {
			return HouseholdDeadlinesResult{}, err
		}
		activeLLCs = llcs
	}

	if wantEstimatedTax {
		minTY := max(TaxYearPositionMinTaxYear, fromTime.Year()-1)
		maxTY := min(TaxYearPositionMaxTaxYear, throughTime.Year())
		if minTY <= maxTY {
			posEnvs, err := listActiveTaxYearPositionsTx(tx, ListTaxYearPositionsRequest{
				FromTaxYear:    minTY,
				ThroughTaxYear: maxTY,
			})
			if err != nil {
				return HouseholdDeadlinesResult{}, err
			}
			if len(posEnvs) > 0 {
				activeTaxPositions = make(map[int]TaxYearPosition, len(posEnvs))
				for _, env := range posEnvs {
					activeTaxPositions[env.Payload.TaxYear] = env.Payload
				}
			}
		}
	}

	if wantDocExpiry || wantEstateReview {
		docs, err := loadActiveDocumentsForDeadlines(ctx, tx, asOf)
		if err != nil {
			return HouseholdDeadlinesResult{}, err
		}
		activeDocs = docs
	}

	ownerBirthDates := resolveDeadlineOwnerBirthDates(hasScenario, scenarioPlan, req.Owners)

	deadlines := make([]HouseholdDeadlineItem, 0)
	missingInputs := make([]string, 0)

	// Categories 1, 7 (budget half), and 8 (budget half): partition calendarFor
	// scheduled expense postings once so property_tax and llc_filing entries are
	// never duplicated inside budget_bill.
	if hasBudgetPlan {
		budgetItems, propTaxBudgetItems, llcBudgetItems, err := collectBudgetDeadlineItems(
			ctx, budgetPlan, from, through, fromTime, throughTime, asOf, activePropertyIDs,
			wantBudgetBill, wantPropertyTax, wantLLCFiling,
		)
		if err != nil {
			return HouseholdDeadlinesResult{}, err
		}
		if wantBudgetBill {
			deadlines = append(deadlines, budgetItems...)
		}
		if wantPropertyTax {
			deadlines = append(deadlines, propTaxBudgetItems...)
		}
		if wantLLCFiling {
			deadlines = append(deadlines, llcBudgetItems...)
		}
	}

	// Category 2: estimated_tax (IRC §6654(c)(2) & §7503).
	if wantEstimatedTax && (includeStatutory || (hasScenario && scenarioHasEstimatedTax(scenarioPlan)) || len(activeLLCs) > 0 || len(activeTaxPositions) > 0) {
		var amountFn func(taxYear, quarter int) Balance
		if hasScenario && scenarioHasEstimatedTax(scenarioPlan) {
			amountFn = buildScenarioEstimatedTaxAmountLookup(scenarioPlan)
		}
		estItems, err := statutoryEstimatedTaxDeadlines(from, through, asOf, amountFn)
		if err != nil {
			return HouseholdDeadlinesResult{}, err
		}
		if !includeStatutory && !(hasScenario && scenarioHasEstimatedTax(scenarioPlan)) && len(activeLLCs) == 0 {
			filtered := estItems[:0]
			for _, item := range estItems {
				if _, ok := activeTaxPositions[item.TaxYear]; ok {
					filtered = append(filtered, item)
				}
			}
			estItems = filtered
		}
		if len(activeTaxPositions) > 0 {
			estItems, err = reconcileEstimatedTaxDeadlinesTx(tx, asOf, estItems, activeTaxPositions)
			if err != nil {
				return HouseholdDeadlinesResult{}, err
			}
		}
		deadlines = append(deadlines, estItems...)
	}

	// Category 3: rmd (IRC §401(a)(9) & SECURE 2.0 §107).
	if wantRMD {
		rmdItems, rmdMissing, err := collectRMDDeadlineItems(tx, from, through, fromTime, throughTime, asOf, ownerBirthDates)
		if err != nil {
			return HouseholdDeadlinesResult{}, err
		}
		deadlines = append(deadlines, rmdItems...)
		missingInputs = append(missingInputs, rmdMissing...)
	}

	// Category 4: equity_vesting (vesting tranches + ISO option_expiration).
	if wantEquity {
		equityItems, err := collectEquityDeadlineItems(tx, sq, from, through, asOf)
		if err != nil {
			return HouseholdDeadlinesResult{}, err
		}
		deadlines = append(deadlines, equityItems...)
	}

	// Category 5: open_enrollment (45 CFR §155.410(e)(4) ACA + 42 CFR §422.62(a)(2) Medicare AEP).
	if wantOpenEnroll && includeStatutory {
		owners := sortedRMDOwnerInputs(ownerBirthDates)
		oeItems, err := statutoryOpenEnrollmentDeadlines(from, through, asOf, owners)
		if err != nil {
			return HouseholdDeadlinesResult{}, err
		}
		deadlines = append(deadlines, oeItems...)
	}

	// Category 6: insurance_renewal (RenewalDate / annual anniversary + critical TermEndDate).
	if wantInsurance {
		insItems, err := collectInsuranceDeadlineItems(tx, asOfQuery, from, through, fromTime, throughTime, asOf)
		if err != nil {
			return HouseholdDeadlinesResult{}, err
		}
		deadlines = append(deadlines, insItems...)
	}

	// Category 7 (escrow & non-fabrication half): property_tax.
	if wantPropertyTax {
		escrowItems, propMissing := collectPropertyTaxEscrowAndMissing(
			budgetPlan, activeProperties, activePropertyIDs,
			from, through, fromTime, throughTime, asOf, asOfTime,
		)
		deadlines = append(deadlines, escrowItems...)
		missingInputs = append(missingInputs, propMissing...)
	}

	// Category 8 (non-fabrication half): llc_filing.
	if wantLLCFiling {
		llcMissing := collectLLCFilingMissing(budgetPlan, activeLLCs, from)
		missingInputs = append(missingInputs, llcMissing...)
	}

	// Category 9: document_expiration (strictly omitting DocumentRef.URI & advisor contacts).
	if wantDocExpiry {
		deadlines = append(deadlines, collectDocumentExpirationItems(activeDocs, from, through, asOf)...)
	}

	// Category 10: estate_review (active EstateInstrument + trust/will/poa DocumentRef periodic review).
	if wantEstateReview {
		estateItems, err := collectEstateReviewItems(tx, asOfQuery, activeDocs, from, through, fromTime, throughTime, asOf, endOfAsOfDay, estateInterval)
		if err != nil {
			return HouseholdDeadlinesResult{}, err
		}
		deadlines = append(deadlines, estateItems...)
	}

	return buildHouseholdDeadlinesResult(from, through, asOf, deadlines, missingInputs), nil
}

func civilDateInYear(year int, month time.Month, day int) time.Time {
	lastDay := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if day > lastDay {
		day = lastDay
	}
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func normalizeDeadlineBudgetCategory(category string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(category)), "_", "-")
}

func isTaxLikeBudgetCategory(category string) bool {
	switch normalizeDeadlineBudgetCategory(category) {
	case "property-tax", "real-estate-tax", "taxes", "tax", "local-tax":
		return true
	default:
		return false
	}
}

func isPropertyTaxBudgetEntry(entry budget.SavedEntry, activePropertyIDs map[string]bool) bool {
	cat := normalizeDeadlineBudgetCategory(entry.Category)
	if cat == "property-tax" || cat == "real-estate-tax" {
		return true
	}
	if entry.ObligationMeta != nil &&
		activePropertyIDs[entry.ObligationMeta.LinkedPropertyID] &&
		isTaxLikeBudgetCategory(cat) {
		return true
	}
	return false
}

func isLLCFilingBudgetEntry(entry budget.SavedEntry) bool {
	switch normalizeDeadlineBudgetCategory(entry.Category) {
	case "llc-filing", "entity-filing", "franchise-tax":
		return true
	default:
		return false
	}
}

func isActiveBudgetScheduleForWindow(entry budget.SavedEntry, from string) bool {
	if entry.Kind != "expense" || entry.Statement != nil || entry.CardID != "" {
		return false
	}
	if entry.End != "" && entry.End < from {
		return false
	}
	if entry.Frequency == "once" && entry.Start < from {
		return false
	}
	return true
}

func collectBudgetDeadlineItems(
	ctx context.Context,
	p budget.Plan,
	from, through string,
	fromTime, throughTime time.Time,
	asOf string,
	activePropertyIDs map[string]bool,
	wantBudgetBill, wantPropertyTax, wantLLCFiling bool,
) (budgetBills, propTaxBills, llcBills []HouseholdDeadlineItem, err error) {
	if len(p.Entries) > 0 {
		cal, err := calendarFor(ctx, p, from[:7], through[:7], USD{})
		if err != nil {
			return nil, nil, nil, err
		}

		entryByID := make(map[string]budget.SavedEntry, len(p.Entries))
		for _, e := range p.Entries {
			entryByID[e.ID] = e
		}

		for _, day := range cal.Days {
			if day.Date < from || day.Date > through {
				continue
			}
			for _, posting := range day.Postings {
				if posting.Kind != "expense" {
					continue
				}
				// Exclude already-posted bank ledger rows, card statements (emitted once
				// via CardPayments below), and synthetic card allowance remainders.
				if strings.HasPrefix(posting.ID, "@bank/") ||
					strings.HasPrefix(posting.ID, "@statement/") ||
					posting.ID == "@ordinary-card-estimate" {
					continue
				}
				entry, hasEntry := entryByID[posting.ID]
				status := deadlineStatusForDate(day.Date, asOf)
				severity := deadlineSeverityWithStatus(DeadlineSeverityWarning, status)
				title := strings.TrimSpace(posting.Name)
				if title == "" {
					title = posting.ID
				}

				switch {
				case hasEntry && isPropertyTaxBudgetEntry(entry, activePropertyIDs):
					if !wantPropertyTax {
						continue
					}
					desc := "Scheduled property tax payment."
					sourceID := posting.ID
					if entry.ObligationMeta != nil && activePropertyIDs[entry.ObligationMeta.LinkedPropertyID] {
						desc = fmt.Sprintf("Scheduled property tax payment for property %s.", entry.ObligationMeta.LinkedPropertyID)
					}
					propTaxBills = append(propTaxBills, HouseholdDeadlineItem{
						ID:          fmt.Sprintf("property-tax:budget:%s:%s", posting.ID, day.Date),
						Category:    DeadlineCategoryPropertyTax,
						Subtype:     "scheduled_property_tax",
						DueDate:     day.Date,
						Status:      status,
						Severity:    severity,
						Title:       title,
						Description: desc,
						Amount:      KnownBalance(posting.Amount),
						Source:      "budget",
						SourceID:    sourceID,
					})
				case hasEntry && isLLCFilingBudgetEntry(entry):
					if !wantLLCFiling {
						continue
					}
					subtype := normalizeDeadlineBudgetCategory(entry.Category)
					llcBills = append(llcBills, HouseholdDeadlineItem{
						ID:          fmt.Sprintf("llc-filing:budget:%s:%s", posting.ID, day.Date),
						Category:    DeadlineCategoryLLCFiling,
						Subtype:     subtype,
						DueDate:     day.Date,
						Status:      status,
						Severity:    severity,
						Title:       title,
						Description: fmt.Sprintf("Scheduled %s compliance filing (%s).", subtype, entry.Frequency),
						Amount:      KnownBalance(posting.Amount),
						Source:      "budget",
						SourceID:    posting.ID,
					})
				default:
					if !wantBudgetBill {
						continue
					}
					desc := "Scheduled budget bill."
					if hasEntry && entry.Frequency != "" {
						desc = fmt.Sprintf("Scheduled %s budget expense.", entry.Frequency)
					}
					budgetBills = append(budgetBills, HouseholdDeadlineItem{
						ID:          fmt.Sprintf("budget-bill:%s:%s", posting.ID, day.Date),
						Category:    DeadlineCategoryBudgetBill,
						Subtype:     "scheduled_bill",
						DueDate:     day.Date,
						Status:      status,
						Severity:    severity,
						Title:       title,
						Description: desc,
						Amount:      KnownBalance(posting.Amount),
						Source:      "budget",
						SourceID:    posting.ID,
					})
				}
			}
		}
	}

	// Saved card payment due dates (same resolution logic as UpcomingCardStatements).
	if wantBudgetBill && len(p.Cards) > 0 {
		firstMonth := time.Date(fromTime.Year(), fromTime.Month(), 1, 0, 0, 0, 0, time.UTC)
		lastMonth := time.Date(throughTime.Year(), throughTime.Month(), 1, 0, 0, 0, 0, time.UTC)
		for m := firstMonth; !m.After(lastMonth); m = m.AddDate(0, 1, 0) {
			if err := ctx.Err(); err != nil {
				return nil, nil, nil, err
			}
			for _, pay := range p.CardPayments(m) {
				if pay.Due < from || pay.Due > through {
					continue
				}
				status := deadlineStatusForDate(pay.Due, asOf)
				severity := deadlineSeverityWithStatus(DeadlineSeverityWarning, status)

				var amount Balance
				projected := false
				desc := fmt.Sprintf("Credit card statement payment due (statement closed %s).", pay.Close)
				if pay.Entered {
					amount = KnownBalance(USDFromCents(pay.Amount))
				} else {
					projected = true
					desc = fmt.Sprintf("Credit card statement payment due (statement closes %s; statement not yet entered).", pay.Close)
					if pay.Amount > 0 {
						amount = KnownBalance(USDFromCents(pay.Amount))
					}
				}

				name := strings.TrimSpace(pay.Name)
				if name == "" {
					name = pay.CardID
				}
				budgetBills = append(budgetBills, HouseholdDeadlineItem{
					ID:          fmt.Sprintf("card-payment:%s:%s", pay.CardID, pay.Due),
					Category:    DeadlineCategoryBudgetBill,
					Subtype:     "card_payment",
					DueDate:     pay.Due,
					Status:      status,
					Severity:    severity,
					Title:       fmt.Sprintf("%s Payment Due", name),
					Description: desc,
					Amount:      amount,
					Projected:   projected,
					Source:      "budget_card",
					SourceID:    pay.CardID,
				})
			}
		}
	}

	return budgetBills, propTaxBills, llcBills, nil
}

func scenarioHasEstimatedTax(plan Plan) bool {
	if plan.EstimatedTax != nil && (plan.EstimatedTax.Enabled == nil || *plan.EstimatedTax.Enabled) {
		return true
	}
	if plan.EstimatedTaxAnnualized != nil && (plan.EstimatedTaxAnnualized.Enabled == nil || *plan.EstimatedTaxAnnualized.Enabled) {
		return true
	}
	return false
}

func buildScenarioEstimatedTaxAmountLookup(plan Plan) func(taxYear, quarter int) Balance {
	type qKey struct {
		taxYear int
		quarter int
	}
	amounts := make(map[qKey]int64)
	hasAmount := make(map[qKey]bool)

	if plan.EstimatedTax != nil && (plan.EstimatedTax.Enabled == nil || *plan.EstimatedTax.Enabled) {
		for _, pmt := range plan.EstimatedTax.EstimatedPayments {
			d, ok := parseGregorianDate(pmt.Date)
			if !ok {
				continue
			}
			ty, q, matched := matchEstimatedTaxQuarterForDate(d)
			if !matched {
				continue
			}
			k := qKey{taxYear: ty, quarter: q}
			sum, err := checkedAdd64(amounts[k], pmt.Amount.Cents())
			if err != nil {
				continue
			}
			amounts[k] = sum
			hasAmount[k] = true
		}
	}

	if plan.EstimatedTaxAnnualized != nil &&
		(plan.EstimatedTaxAnnualized.Enabled == nil || *plan.EstimatedTaxAnnualized.Enabled) &&
		plan.EstimatedTaxAnnualized.PaymentsByPeriod != nil {
		ty := specialist.TaxRulesInfo().DefaultTaxYear
		if plan.EstimatedTaxAnnualized.TaxYear != nil {
			ty = int(*plan.EstimatedTaxAnnualized.TaxYear)
		}
		for i, amt := range *plan.EstimatedTaxAnnualized.PaymentsByPeriod {
			k := qKey{taxYear: ty, quarter: i + 1}
			if !hasAmount[k] {
				amounts[k] = amt.Cents()
				hasAmount[k] = true
			}
		}
	}

	if len(hasAmount) == 0 {
		return nil
	}
	return func(taxYear, quarter int) Balance {
		k := qKey{taxYear: taxYear, quarter: quarter}
		if !hasAmount[k] {
			return Balance{}
		}
		return KnownBalance(USDFromCents(amounts[k]))
	}
}

func matchEstimatedTaxQuarterForDate(d time.Time) (taxYear, quarter int, ok bool) {
	type qSpec struct {
		quarter   int
		yearDelta int
		month     time.Month
		day       int
	}
	specs := []qSpec{
		{1, 0, time.April, 15},
		{2, 0, time.June, 15},
		{3, 0, time.September, 15},
		{4, 1, time.January, 15},
	}
	for ty := d.Year() - 1; ty <= d.Year(); ty++ {
		for _, spec := range specs {
			nominal := time.Date(ty+spec.yearDelta, spec.month, spec.day, 0, 0, 0, 0, time.UTC)
			effective, _, _ := rollForwardIRC7503(nominal)
			if sameUTCDate(d, nominal) || sameUTCDate(d, effective) {
				return ty, spec.quarter, true
			}
		}
	}
	return 0, 0, false
}

func estimatedTaxQuarterFromSubtype(subtype string) (int, bool) {
	switch subtype {
	case DeadlineSubtypeEstimatedTaxQ1:
		return 1, true
	case DeadlineSubtypeEstimatedTaxQ2:
		return 2, true
	case DeadlineSubtypeEstimatedTaxQ3:
		return 3, true
	case DeadlineSubtypeEstimatedTaxQ4:
		return 4, true
	default:
		return 0, false
	}
}

func ceilDivPositiveInt64(n, d int64) int64 {
	if n <= 0 || d <= 0 {
		return 0
	}
	q := n / d
	if n%d != 0 {
		q++
	}
	return q
}

func reconcileEstimatedTaxDeadlinesTx(
	tx household.Reader,
	asOf string,
	items []HouseholdDeadlineItem,
	positions map[int]TaxYearPosition,
) ([]HouseholdDeadlineItem, error) {
	type taxYearReconcileCache struct {
		payments               TaxYearPaymentsSummary
		derivedQuarterlyTarget *USD
	}
	cache := make(map[int]taxYearReconcileCache, len(positions))
	loadYear := func(taxYear int, pos TaxYearPosition) (taxYearReconcileCache, error) {
		if entry, ok := cache[taxYear]; ok {
			return entry, nil
		}
		k1Envs, err := listActivePrivateBusinessK1sTx(tx, ListPrivateBusinessK1sRequest{TaxYear: taxYear})
		if err != nil {
			return taxYearReconcileCache{}, err
		}
		currentK1s := make([]PrivateBusinessK1, 0, len(k1Envs))
		for _, env := range k1Envs {
			currentK1s = append(currentK1s, env.Payload)
		}
		payments, _, err := projectTaxYearPayments(taxYear, asOf, true, pos, currentK1s)
		if err != nil {
			return taxYearReconcileCache{}, err
		}
		safeHarbor, _, _, err := evaluateTaxYearSafeHarbor(true, pos, payments)
		if err != nil {
			return taxYearReconcileCache{}, err
		}

		var derived *USD
		var annualTarget *USD
		switch {
		case safeHarbor.RequiredAnnualPayment != nil:
			annualTarget = safeHarbor.RequiredAnnualPayment
		case safeHarbor.PriorYearTarget != nil:
			annualTarget = safeHarbor.PriorYearTarget
		}
		if annualTarget != nil {
			residualCents := annualTarget.Cents() - payments.FederalWithholdingTotal.Cents()
			if residualCents < 0 {
				residualCents = 0
			}
			qUSD := USDFromCents(ceilDivPositiveInt64(residualCents, 4))
			derived = &qUSD
		}

		entry := taxYearReconcileCache{
			payments:               payments,
			derivedQuarterlyTarget: derived,
		}
		cache[taxYear] = entry
		return entry, nil
	}

	out := make([]HouseholdDeadlineItem, len(items))
	copy(out, items)
	for i := range out {
		item := &out[i]
		pos, hasPos := positions[item.TaxYear]
		if !hasPos {
			continue
		}
		quarter, ok := estimatedTaxQuarterFromSubtype(item.Subtype)
		if !ok {
			continue
		}
		yearData, err := loadYear(item.TaxYear, pos)
		if err != nil {
			return nil, err
		}

		paidUSD := yearData.payments.FederalEstimatedByQuarter[quarter-1].AmountPaid
		paidCents := paidUSD.Cents()

		targetUSD, hasTarget := item.Amount.Value()
		if !hasTarget && yearData.derivedQuarterlyTarget != nil {
			targetUSD = *yearData.derivedQuarterlyTarget
			hasTarget = true
			item.Amount = KnownBalance(targetUSD)
		}

		if hasTarget {
			remCents := targetUSD.Cents() - paidCents
			if remCents < 0 {
				remCents = 0
			}
			paidCopy := paidUSD
			remCopy := USDFromCents(remCents)
			item.PaidAmount = &paidCopy
			item.RemainingAmount = &remCopy
			switch {
			case paidCents >= targetUSD.Cents():
				item.PaymentStatus = DeadlinePaymentStatusPaid
				item.Severity = DeadlineSeverityInfo
			case paidCents > 0:
				item.PaymentStatus = DeadlinePaymentStatusPartial
			default:
				item.PaymentStatus = DeadlinePaymentStatusUnpaid
			}
		} else if paidCents > 0 {
			paidCopy := paidUSD
			item.PaidAmount = &paidCopy
			item.RemainingAmount = nil
			item.PaymentStatus = DeadlinePaymentStatusRecordedTargetUnknown
		}
	}
	return out, nil
}

func resolveDeadlineOwnerBirthDates(hasScenario bool, plan Plan, reqOwners []RMDOwnerInput) map[string]string {
	out := make(map[string]string)

	if hasScenario {
		exactDOB := make(map[string]string)
		exactConflict := make(map[string]bool)
		recordExact := func(ownerID, raw string) {
			if ownerID == "" || raw == "" {
				return
			}
			if _, err := validateHouseholdDeadlineCivilDate("birthDate", raw); err != nil {
				return
			}
			if prev, exists := exactDOB[ownerID]; exists && prev != raw {
				exactConflict[ownerID] = true
				return
			}
			exactDOB[ownerID] = raw
		}

		if plan.HouseholdBenefits != nil {
			for _, ba := range plan.HouseholdBenefits.Accounts {
				recordExact(ba.OwnerID, ba.BirthDate)
			}
		}
		if plan.HouseholdRMD != nil {
			for _, qcd := range plan.HouseholdRMD.QualifiedCharitableDistributions {
				recordExact(qcd.OwnerID, qcd.OwnerBirthDate)
			}
		}

		iraBirthYears := make(map[string]int)
		iraYearConflict := make(map[string]bool)
		if plan.HouseholdRMD != nil {
			for _, ira := range plan.HouseholdRMD.Accounts {
				if ira.OwnerID == nil || *ira.OwnerID == "" {
					continue
				}
				ownerID := *ira.OwnerID
				by := int(ira.BirthYear)
				if by < householdDeadlinesMinCivilYear || by > householdDeadlinesMaxCivilYear {
					continue
				}
				if prev, exists := iraBirthYears[ownerID]; exists && prev != by {
					iraYearConflict[ownerID] = true
					continue
				}
				iraBirthYears[ownerID] = by
			}
		}

		for ownerID, dob := range exactDOB {
			if !exactConflict[ownerID] {
				out[ownerID] = dob
			}
		}

		// Match unambiguous SeniorDeductions.TaxpayerBirthDates or IRA BirthYear fallback.
		for ownerID, by := range iraBirthYears {
			if iraYearConflict[ownerID] {
				continue
			}
			if _, already := out[ownerID]; already {
				continue
			}
			matchedDOB := ""
			if plan.HouseholdRMD != nil && plan.HouseholdRMD.SeniorDeductions != nil {
				matches := 0
				for _, raw := range plan.HouseholdRMD.SeniorDeductions.TaxpayerBirthDates {
					d, err := validateHouseholdDeadlineCivilDate("birthDate", raw)
					if err != nil {
						continue
					}
					if d.Year() == by {
						matchedDOB = raw
						matches++
					}
				}
				if matches != 1 {
					matchedDOB = ""
				}
			}
			if matchedDOB != "" {
				out[ownerID] = matchedDOB
			} else {
				out[ownerID] = fmt.Sprintf("%04d-01-01", by)
			}
		}
	}

	// Explicit caller-supplied owners override or supplement scenario birth dates.
	for _, owner := range reqOwners {
		out[owner.ID] = owner.BirthDate
	}
	return out
}

func sortedRMDOwnerInputs(ownerBirthDates map[string]string) []RMDOwnerInput {
	if len(ownerBirthDates) == 0 {
		return nil
	}
	ids := make([]string, 0, len(ownerBirthDates))
	for id := range ownerBirthDates {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]RMDOwnerInput, 0, len(ids))
	for _, id := range ids {
		out = append(out, RMDOwnerInput{ID: id, BirthDate: ownerBirthDates[id]})
	}
	return out
}

func collectRMDDeadlineItems(
	tx household.Reader,
	from, through string,
	fromTime, throughTime time.Time,
	asOf string,
	ownerBirthDates map[string]string,
) ([]HouseholdDeadlineItem, []string, error) {
	type activeRMDAccount struct {
		acct    InvestmentAccount
		history []InvestmentAccountDetail
	}
	var eligible []activeRMDAccount
	if err := scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
		history, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}
		snap, found := valuationAsOf(history, asOf)
		var acct InvestmentAccount
		if found {
			if snap.Account.Archived {
				return nil
			}
			acct = snap.Account
		} else {
			if current.Account.Archived || (current.Account.AsOf != "" && current.Account.AsOf > asOf) {
				return nil
			}
			acct = current.Account
		}
		if _, ok := inventoryKindToRMDAccountType(acct.Kind); !ok {
			return nil
		}
		eligible = append(eligible, activeRMDAccount{acct: acct, history: history})
		return nil
	}); err != nil {
		return nil, nil, err
	}

	slices.SortFunc(eligible, func(a, b activeRMDAccount) int {
		return strings.Compare(a.acct.ID, b.acct.ID)
	})

	minPriorYear := fromTime.Year() - 2
	maxPriorYear := throughTime.Year() - 1

	rmdInputs := make([]statutoryRMDAccountInput, 0, len(eligible))
	missing := make([]string, 0)
	for _, entry := range eligible {
		ownerID := ""
		if len(entry.acct.Owners) > 0 {
			ownerID = entry.acct.Owners[0]
		}
		birthDate, hasDOB := ownerBirthDates[ownerID]
		if !hasDOB {
			tokenOwner := ownerID
			if tokenOwner == "" {
				tokenOwner = entry.acct.ID
			}
			missing = append(missing, "rmd_owner_birth_date:"+tokenOwner)
			continue
		}

		priorBalances := make(map[int]Balance)
		for priorYear := minPriorYear; priorYear <= maxPriorYear; priorYear++ {
			priorDec31 := fmt.Sprintf("%04d-12-31", priorYear)
			if priorDec31 > asOf {
				continue
			}
			snap, found := valuationAsOf(entry.history, priorDec31)
			if !found || snap.Account.AsOf != priorDec31 || snap.Account.Archived {
				continue
			}
			bal, known := snap.Account.Balance.Value()
			if !known || bal.Cents() < 0 {
				continue
			}
			pretaxCents := bal.Cents()
			if snap.Account.DesignatedRothBalance != nil {
				rothCents := snap.Account.DesignatedRothBalance.Cents()
				if rothCents < 0 || rothCents > pretaxCents {
					continue
				}
				pretaxCents -= rothCents
			}
			priorBalances[priorYear] = KnownBalance(USDFromCents(pretaxCents))
		}

		rmdInputs = append(rmdInputs, statutoryRMDAccountInput{
			AccountID:          entry.acct.ID,
			AccountName:        entry.acct.Name,
			OwnerID:            ownerID,
			OwnerBirthDate:     birthDate,
			PriorDec31Balances: priorBalances,
		})
	}

	if len(rmdInputs) == 0 {
		return nil, missing, nil
	}
	items, err := statutoryRMDDeadlines(from, through, asOf, rmdInputs)
	if err != nil {
		return nil, nil, err
	}
	return items, missing, nil
}

func collectEquityDeadlineItems(
	tx household.Reader,
	sq storage.AsOfQuery,
	from, through, asOf string,
) ([]HouseholdDeadlineItem, error) {
	grants, err := equityGrantsAsOfTx(tx, sq, nil, EquityGrantFilter{})
	if err != nil {
		return nil, err
	}
	if len(grants) == 0 {
		return nil, nil
	}

	quoteObs, err := quotesAsOfTx(tx, sq, nil, nil)
	if err != nil {
		return nil, err
	}
	quoteBySymbol := make(map[string]UnitPrice, len(quoteObs))
	for _, obs := range quoteObs {
		sym := strings.ToUpper(strings.TrimSpace(obs.Symbol))
		if sym != "" {
			quoteBySymbol[sym] = obs.Price
		}
	}

	items := make([]HouseholdDeadlineItem, 0)
	for _, rec := range grants {
		g := rec.Grant
		if g.Archived || g.GrantDate > asOf {
			continue
		}
		sym := strings.ToUpper(strings.TrimSpace(g.Symbol))
		price, hasQuote := quoteBySymbol[sym]

		for _, tr := range g.VestingSchedule {
			if tr.VestDate < from || tr.VestDate > through {
				continue
			}
			var amount Balance
			if hasQuote {
				switch g.Kind {
				case "iso":
					if g.StrikePrice != nil {
						if cents, err := isoIntrinsicSpreadCents(tr.Shares, price, *g.StrikePrice); err == nil {
							amount = KnownBalance(USDFromCents(cents))
						}
					}
				default:
					if cents, err := shareRatTimesPriceCents(tr.Shares, price); err == nil {
						amount = KnownBalance(USDFromCents(cents))
					}
				}
			}

			status := deadlineStatusForDate(tr.VestDate, asOf)
			items = append(items, HouseholdDeadlineItem{
				ID:          fmt.Sprintf("equity-vesting:%s:%s", g.ID, tr.ID),
				Category:    DeadlineCategoryEquityVesting,
				Subtype:     g.Kind + "_vesting",
				DueDate:     tr.VestDate,
				Status:      status,
				Severity:    deadlineSeverityWithStatus(DeadlineSeverityInfo, status),
				Title:       fmt.Sprintf("%s %s Vesting (%s shares)", sym, strings.ToUpper(g.Kind), tr.Shares.String()),
				Description: fmt.Sprintf("Equity grant %s tranche %s vests %s shares of %s.", g.ID, tr.ID, tr.Shares.String(), sym),
				Amount:      amount,
				Source:      "equity_grant",
				SourceID:    g.ID,
				Owner:       g.Owner,
			})
		}

		if g.Kind == "iso" && g.ExpirationDate != "" && g.ExpirationDate >= from && g.ExpirationDate <= through {
			var amount Balance
			if hasQuote && g.StrikePrice != nil {
				if cents, err := isoIntrinsicSpreadCents(g.TotalShares, price, *g.StrikePrice); err == nil {
					amount = KnownBalance(USDFromCents(cents))
				}
			}
			status := deadlineStatusForDate(g.ExpirationDate, asOf)
			items = append(items, HouseholdDeadlineItem{
				ID:          fmt.Sprintf("equity-option-expiration:%s:%s", g.ID, g.ExpirationDate),
				Category:    DeadlineCategoryEquityVesting,
				Subtype:     DeadlineSubtypeOptionExpiration,
				DueDate:     g.ExpirationDate,
				Status:      status,
				Severity:    deadlineSeverityWithStatus(DeadlineSeverityCritical, status),
				Title:       fmt.Sprintf("%s ISO Option Expiration (%s)", sym, g.ID),
				Description: fmt.Sprintf("ISO grant %s (%s shares of %s) expires on %s.", g.ID, g.TotalShares.String(), sym, g.ExpirationDate),
				Amount:      amount,
				Source:      "equity_grant",
				SourceID:    g.ID,
				Owner:       g.Owner,
			})
		}
	}
	return items, nil
}

func collectInsuranceDeadlineItems(
	tx household.Reader,
	asOfQuery AsOfQuery,
	from, through string,
	fromTime, throughTime time.Time,
	asOf string,
) ([]HouseholdDeadlineItem, error) {
	records, err := ScanAsOf[InsurancePolicy](
		tx,
		insurancePolicyRevisionCollection,
		nil,
		asOfQuery,
		InsurancePolicySchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}

	items := make([]HouseholdDeadlineItem, 0)
	for _, rec := range records {
		if rec.Envelope.Status != EnvelopeStatusActive {
			continue
		}
		p := rec.Envelope.Payload
		if baseTime, ok := parseGregorianDate(p.RenewalDate); ok {
			startYear := max(baseTime.Year(), fromTime.Year())
			for year := startYear; year <= throughTime.Year(); year++ {
				occDate := civilDateInYear(year, baseTime.Month(), baseTime.Day()).Format(time.DateOnly)
				if occDate < p.RenewalDate {
					continue
				}
				projected := occDate != p.RenewalDate
				if p.TermEndDate != "" && ((projected && occDate >= p.TermEndDate) || (!projected && occDate > p.TermEndDate)) {
					continue
				}
				if occDate < from || occDate > through {
					continue
				}
				status := deadlineStatusForDate(occDate, asOf)
				desc := fmt.Sprintf("Scheduled renewal for %s policy %s.", p.Kind, p.ID)
				if projected {
					desc = fmt.Sprintf("Projected annual renewal for %s policy %s.", p.Kind, p.ID)
				}
				items = append(items, HouseholdDeadlineItem{
					ID:          fmt.Sprintf("insurance-renewal:%s:%s", p.ID, occDate),
					Category:    DeadlineCategoryInsuranceRenewal,
					Subtype:     "policy_renewal",
					DueDate:     occDate,
					Status:      status,
					Severity:    deadlineSeverityWithStatus(DeadlineSeverityWarning, status),
					Title:       fmt.Sprintf("%s Insurance Renewal (%s)", p.Carrier, p.Kind),
					Description: desc,
					Amount:      KnownBalance(p.AnnualPremium),
					Projected:   projected,
					Source:      "insurance_policy",
					SourceID:    p.ID,
					Owner:       p.OwnerEntityID,
				})
			}
		}

		if p.TermEndDate != "" && p.TermEndDate >= from && p.TermEndDate <= through {
			status := deadlineStatusForDate(p.TermEndDate, asOf)
			items = append(items, HouseholdDeadlineItem{
				ID:          fmt.Sprintf("insurance-term-expiry:%s:%s", p.ID, p.TermEndDate),
				Category:    DeadlineCategoryInsuranceRenewal,
				Subtype:     DeadlineSubtypeTermExpiry,
				DueDate:     p.TermEndDate,
				Status:      status,
				Severity:    deadlineSeverityWithStatus(DeadlineSeverityCritical, status),
				Title:       fmt.Sprintf("%s Term Policy Expiration (%s)", p.Carrier, p.Kind),
				Description: fmt.Sprintf("Coverage term ends for %s policy %s.", p.Kind, p.ID),
				Amount:      KnownBalance(p.CoverageAmount),
				Source:      "insurance_policy",
				SourceID:    p.ID,
				Owner:       p.OwnerEntityID,
			})
		}
	}
	return items, nil
}

func loadActiveRealEstatePropertiesForDeadlines(
	tx household.Reader,
	sq storage.AsOfQuery,
	asOf string,
) ([]RealEstateProperty, map[string]bool, error) {
	records, err := realEstatePropertiesAsOfTx(tx, sq, nil, RealEstatePropertyFilter{})
	if err != nil {
		return nil, nil, err
	}
	props := make([]RealEstateProperty, 0, len(records))
	ids := make(map[string]bool, len(records))
	for _, rec := range records {
		p := rec.Property
		if p.Archived || p.PurchaseDate > asOf {
			continue
		}
		props = append(props, p)
		ids[p.ID] = true
	}
	slices.SortFunc(props, func(a, b RealEstateProperty) int {
		return strings.Compare(a.ID, b.ID)
	})
	return props, ids, nil
}

func collectPropertyTaxEscrowAndMissing(
	p budget.Plan,
	activeProperties []RealEstateProperty,
	activePropertyIDs map[string]bool,
	from, through string,
	fromTime, throughTime time.Time,
	asOf string,
	asOfTime time.Time,
) ([]HouseholdDeadlineItem, []string) {
	coveredByBudget := make(map[string]bool, len(activeProperties))
	for _, entry := range p.Entries {
		if !isActiveBudgetScheduleForWindow(entry, from) {
			continue
		}
		if !isPropertyTaxBudgetEntry(entry, activePropertyIDs) {
			continue
		}
		if entry.ObligationMeta != nil && activePropertyIDs[entry.ObligationMeta.LinkedPropertyID] {
			coveredByBudget[entry.ObligationMeta.LinkedPropertyID] = true
		} else if len(activeProperties) == 1 {
			coveredByBudget[activeProperties[0].ID] = true
		}
	}

	twelveMonthsAgo := civilDateInYear(asOfTime.Year()-1, asOfTime.Month(), asOfTime.Day()).Format(time.DateOnly)
	escrowByLoan := make(map[string][]budget.EscrowDisbursement)
	for _, d := range p.EscrowDisbursements {
		if normalizeDeadlineBudgetCategory(d.Category) != "property-tax" {
			continue
		}
		if d.Date < twelveMonthsAgo || d.Date > asOf {
			continue
		}
		escrowByLoan[d.LoanID] = append(escrowByLoan[d.LoanID], d)
	}
	for loanID := range escrowByLoan {
		slices.SortFunc(escrowByLoan[loanID], func(a, b budget.EscrowDisbursement) int {
			if c := strings.Compare(a.Date, b.Date); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})
	}

	items := make([]HouseholdDeadlineItem, 0)
	missing := make([]string, 0)
	for _, prop := range activeProperties {
		if coveredByBudget[prop.ID] {
			continue
		}
		disbs := escrowByLoan[prop.LenderLoanID]
		if prop.LenderLoanID == "" || len(disbs) == 0 {
			missing = append(missing, "property_tax_schedule:property:"+prop.ID)
			continue
		}

		emittedDates := make(map[string]bool)
		for _, d := range disbs {
			disbTime, ok := parseGregorianDate(d.Date)
			if !ok {
				continue
			}
			startYear := max(disbTime.Year()+1, fromTime.Year())
			for year := startYear; year <= throughTime.Year(); year++ {
				projDate := civilDateInYear(year, disbTime.Month(), disbTime.Day()).Format(time.DateOnly)
				if projDate < from || projDate > through || emittedDates[projDate] {
					continue
				}
				emittedDates[projDate] = true
				status := deadlineStatusForDate(projDate, asOf)
				items = append(items, HouseholdDeadlineItem{
					ID:          fmt.Sprintf("property-tax:escrow:%s:%s:%s", prop.ID, d.ID, projDate),
					Category:    DeadlineCategoryPropertyTax,
					Subtype:     "escrow_projected",
					DueDate:     projDate,
					Status:      status,
					Severity:    deadlineSeverityWithStatus(DeadlineSeverityWarning, status),
					Title:       fmt.Sprintf("%s Property Tax (Projected from Escrow)", prop.Name),
					Description: fmt.Sprintf("Projected annual property tax recurrence based on %s escrow disbursement %s (loan %s); amount unknown until assessed.", d.Date, d.ID, d.LoanID),
					Amount:      Balance{},
					Projected:   true,
					Source:      "mortgage_escrow",
					SourceID:    prop.ID,
					Owner:       prop.Owner,
				})
			}
		}
	}
	return items, missing
}

func loadActiveLLCEntitiesForDeadlines(tx household.Reader, asOfQuery AsOfQuery) ([]HouseholdEntity, error) {
	records, err := ScanAsOf[HouseholdEntity](
		tx,
		householdEntityRevisionCollection,
		nil,
		asOfQuery,
		ownershipSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	llcs := make([]HouseholdEntity, 0)
	for _, rec := range records {
		if rec.Envelope.Status != EnvelopeStatusActive {
			continue
		}
		if rec.Envelope.Payload.Kind == HouseholdEntityLLC {
			llcs = append(llcs, rec.Envelope.Payload)
		}
	}
	slices.SortFunc(llcs, func(a, b HouseholdEntity) int {
		return strings.Compare(a.ID, b.ID)
	})
	return llcs, nil
}

func collectLLCFilingMissing(p budget.Plan, activeLLCs []HouseholdEntity, from string) []string {
	if len(activeLLCs) == 0 {
		return nil
	}
	llcEntries := make([]budget.SavedEntry, 0)
	for _, entry := range p.Entries {
		if !isActiveBudgetScheduleForWindow(entry, from) {
			continue
		}
		if isLLCFilingBudgetEntry(entry) {
			llcEntries = append(llcEntries, entry)
		}
	}

	missing := make([]string, 0)
	for _, ent := range activeLLCs {
		if len(llcEntries) == 0 {
			missing = append(missing, "llc_filing_schedule:entity:"+ent.ID)
			continue
		}
		if len(activeLLCs) == 1 {
			continue
		}
		idLower := strings.ToLower(ent.ID)
		nameLower := strings.ToLower(ent.DisplayName)
		matched := false
		for _, entry := range llcEntries {
			entryID := strings.ToLower(entry.ID)
			entryName := strings.ToLower(entry.Name)
			if strings.Contains(entryID, idLower) ||
				strings.Contains(entryName, idLower) ||
				(nameLower != "" && strings.Contains(entryName, nameLower)) {
				matched = true
				break
			}
		}
		if !matched {
			missing = append(missing, "llc_filing_schedule:entity:"+ent.ID)
		}
	}
	return missing
}

func loadActiveDocumentsForDeadlines(ctx context.Context, tx household.Reader, asOf string) ([]DocumentRef, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	records, err := ScanAsOf[DocumentRef](
		tx,
		documentRefRevisionCollection,
		nil,
		AsOfQuery{EffectiveDate: asOf},
		documentSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, wrapCheckDocumentsStorageError("household deadlines document scan", err)
	}
	docs := make([]DocumentRef, 0, len(records))
	for _, rec := range records {
		if rec.Envelope.Status != EnvelopeStatusActive {
			continue
		}
		doc, err := rec.Envelope.Payload.Canonical()
		if err != nil {
			return nil, wrapCheckDocumentsStorageError(fmt.Sprintf("household deadlines document %q", rec.Envelope.Payload.ID), err)
		}
		if doc.EffectiveDate > asOf {
			continue
		}
		docs = append(docs, doc)
	}
	slices.SortFunc(docs, func(a, b DocumentRef) int {
		return strings.Compare(a.ID, b.ID)
	})
	return docs, nil
}

func collectDocumentExpirationItems(docs []DocumentRef, from, through, asOf string) []HouseholdDeadlineItem {
	items := make([]HouseholdDeadlineItem, 0)
	for _, doc := range docs {
		if doc.ExpiresOn == "" || doc.ExpiresOn < from || doc.ExpiresOn > through {
			continue
		}
		status := deadlineStatusForDate(doc.ExpiresOn, asOf)
		// Privacy invariant: strictly omit doc.URI, doc.SHA256, and advisor contacts.
		items = append(items, HouseholdDeadlineItem{
			ID:          fmt.Sprintf("document-expiration:%s:%s", doc.ID, doc.ExpiresOn),
			Category:    DeadlineCategoryDocumentExpiration,
			Subtype:     string(doc.Kind),
			DueDate:     doc.ExpiresOn,
			Status:      status,
			Severity:    deadlineSeverityWithStatus(DeadlineSeverityWarning, status),
			Title:       fmt.Sprintf("%s Expiration", doc.Title),
			Description: fmt.Sprintf("Document %s (%s) expires on %s.", doc.ID, doc.Kind, doc.ExpiresOn),
			Amount:      Balance{},
			Source:      "document_ref",
			SourceID:    doc.ID,
		})
	}
	return items
}

func collectEstateReviewItems(
	tx household.Reader,
	asOfQuery AsOfQuery,
	docs []DocumentRef,
	from, through string,
	fromTime, throughTime time.Time,
	asOf string,
	endOfAsOfDay time.Time,
	intervalYears int,
) ([]HouseholdDeadlineItem, error) {
	instruments, err := ScanAsOf[EstateInstrument](
		tx,
		estateInstrumentRevisionCollection,
		nil,
		asOfQuery,
		ownershipSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}

	items := make([]HouseholdDeadlineItem, 0)

	emitReviews := func(idPrefix, subtype, title, descSubject, source, sourceID, anchorDate, expiresOn string) {
		anchorTime, ok := parseGregorianDate(anchorDate)
		if !ok {
			return
		}
		k := 1
		if deltaYears := fromTime.Year() - anchorTime.Year(); deltaYears > intervalYears {
			k = deltaYears / intervalYears
			if k < 1 {
				k = 1
			}
		}
		for ; ; k++ {
			targetYear := anchorTime.Year() + k*intervalYears
			if targetYear > throughTime.Year() {
				break
			}
			reviewDate := civilDateInYear(targetYear, anchorTime.Month(), anchorTime.Day()).Format(time.DateOnly)
			if expiresOn != "" && reviewDate > expiresOn {
				break
			}
			if reviewDate < from {
				continue
			}
			if reviewDate > through {
				break
			}
			status := deadlineStatusForDate(reviewDate, asOf)
			items = append(items, HouseholdDeadlineItem{
				ID:          fmt.Sprintf("%s:%s:%s", idPrefix, sourceID, reviewDate),
				Category:    DeadlineCategoryEstateReview,
				Subtype:     subtype,
				DueDate:     reviewDate,
				Status:      status,
				Severity:    deadlineSeverityWithStatus(DeadlineSeverityInfo, status),
				Title:       title,
				Description: fmt.Sprintf("Periodic %d-year estate review for %s (anchor %s).", intervalYears, descSubject, anchorDate),
				Amount:      Balance{},
				Source:      source,
				SourceID:    sourceID,
			})
		}
	}

	for _, rec := range instruments {
		if rec.Envelope.Status != EnvelopeStatusActive {
			continue
		}
		inst := rec.Envelope.Payload
		anchorDate := rec.Envelope.EffectiveAt
		emitReviews(
			"estate-review:instrument",
			string(inst.Kind),
			fmt.Sprintf("Estate Instrument Review (%s)", inst.ID),
			fmt.Sprintf("%s instrument %s", inst.Kind, inst.ID),
			"estate_instrument",
			inst.ID,
			anchorDate,
			"",
		)
	}

	for _, doc := range docs {
		switch doc.Kind {
		case DocumentKindTrust, DocumentKindWill, DocumentKindPOA:
		default:
			continue
		}
		anchorDate := doc.EffectiveDate
		if doc.VerifiedAt != "" {
			if verifiedTime, err := ValidateDocumentUTCInstant(doc.VerifiedAt); err == nil && !verifiedTime.After(endOfAsOfDay) {
				verifiedDate := verifiedTime.UTC().Format(time.DateOnly)
				if verifiedDate > anchorDate {
					anchorDate = verifiedDate
				}
			}
		}
		// Privacy invariant: strictly omit doc.URI, doc.SHA256, and advisor contacts.
		emitReviews(
			"estate-review:document",
			string(doc.Kind),
			fmt.Sprintf("Estate Document Review — %s", doc.Title),
			fmt.Sprintf("%s document %s", doc.Kind, doc.ID),
			"document_ref",
			doc.ID,
			anchorDate,
			doc.ExpiresOn,
		)
	}

	return items, nil
}
