package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/retirement"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// Canonical fail-closed missingInputs tokens for statutory buckets and tax stacking.
	strategyMissingPriorYearFICAWagesPrefix = "prior_year_fica_wages:"
	strategyMissingEmployer401kYTDPrefix    = "employer_401k_ytd:"
	strategyMissingIRASubtypePrefix         = "ira_contribution_subtype:"
	strategyMissingHSACoverageTierPrefix    = "hsa_coverage_tier:"
	strategyMissingHSAEmployerYTDPrefix     = "hsa_employer_ytd:"
	strategyMissingTaxpayerBirthDatePrefix  = "taxpayer_birth_date:"
	strategyMissingTaxFilingStatus          = "tax_filing_status"
	strategyMissingBaselineTaxableOrdinary  = "baseline_taxable_ordinary_income"
	strategyMissingTaxpayerBirthDateBare    = "taxpayer_birth_date"
	strategyMissingHSACoverageTierBare      = "hsa_coverage_tier"
	strategyMissingHSAEmployerYTDBare       = "hsa_employer_ytd"
	strategyMissingEmployer401kYTDBare      = "employer_401k_ytd"
	strategyMissingPriorYearFICAWagesBare   = "prior_year_fica_wages"

	// Canonical fail-closed unsupportedElections tokens.
	strategyUnsupportedRothIRAMAGIPhaseout  = "roth_ira_magi_phaseout_unsupported"
	strategyUnsupportedTradIRADeductibility = "traditional_ira_deductibility_phaseout_unsupported"
	strategyUnsupportedFederalLTCGStacking  = "federal_ltcg_stacking_unsupported"
	strategyUnsupportedTaxYearPrefix        = "unsupported_tax_year:"
	strategyUnsupportedRequiredTaxPrefix    = "required_tax_treatment_unsupported:"

	// Canonical tax-stacking caveats.
	strategyCaveatOrdinaryIncomeFlooredAtZero  = "taxable_ordinary_income_floored_at_zero"
	strategyCaveatCashTaxSufficiencyIncomplete = "cash_tax_sufficiency_incomplete"

	// Filing status provenance tags on TaxInteractionSummary.
	strategyFilingStatusSourceRequest         = "request"
	strategyFilingStatusSourceTaxYearPosition = "tax_year_position"

	// Payroll-to-InvestmentFlow settlement deduplication window in calendar days.
	strategyPayrollFlowMatchWindowDays = 7
)

type strategyStatutoryBucketKey struct {
	ruleID        string
	taxYear       int
	subjectID     string
	beneficiaryID string
}

type strategyObservedContribution struct {
	date        string
	amountCents int64
}

// strategyTaxBucketSnapshot holds read-only household state hydrated once
// inside a single h.db.View transaction for statutory contribution caps,
// caller time-bounded bucketLimits, and non-additive federal ordinary tax
// stacking.
type strategyTaxBucketSnapshot struct {
	asOf                     string
	asOfYear                 int
	taxRulesVersion          string
	taxYearPositions         map[int]VersionedEnvelope[TaxYearPosition]
	observedEmployeeYTDCents map[strategyStatutoryBucketKey]int64
	boundRevisions           []BaselineBoundRevision
}

// strategyTaxBucketEvalInput supplies one CompositeStrategy, its resolved
// action catalog, caller tax/eligibility overrides, YTD bucket inputs, custom
// bucketLimits, and requested tax treatments.
type strategyTaxBucketEvalInput struct {
	Strategy                      CompositeStrategy
	ActionByID                    map[string]CandidateFinancialAction
	FilingStatus                  string
	BaselineTaxableOrdinaryIncome *USD
	TaxpayerBirthDates            map[string]string
	PriorYearEmployerFICAWages    map[string]USD
	HSACoverageTier               map[string]string
	YTDBuckets                    []StrategyYTDBucketInput
	BucketLimits                  []StrategyBucketLimit
	RequiredTaxTreatments         []string
}

// strategyTaxBucketEvalOutput returns deterministic violations, fail-closed
// missingInputs and unsupportedElections tokens, statutory + caller bucket
// ledgers, non-additive federal ordinary tax summary, and exact cash-tax
// resource debits to feed into the generic resource ledger.
type strategyTaxBucketEvalOutput struct {
	Violations                   []ConstraintViolation
	MissingInputs                []string
	UnsupportedElections         []string
	BucketLedgers                []BucketLedgerEntry
	TaxSummary                   TaxInteractionSummary
	CashTaxDebits                []strategyExtraResourceDebit
	CashTaxSufficiencyIncomplete bool
}

// hydrateStrategyTaxBucketSnapshotTx hydrates active TaxYearPositions and
// observed YTD employee contributions from InvestmentFlows and posted A1
// payroll SourceRecords inside one read-only household.Reader transaction.
func hydrateStrategyTaxBucketSnapshotTx(
	ctx context.Context,
	tx household.Reader,
	asOf string,
) (*strategyTaxBucketSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	asOfDate, err := parseStrictISODate(asOf)
	if err != nil {
		return nil, contractjson.At("asOf", err)
	}

	snap := &strategyTaxBucketSnapshot{
		asOf:                     asOf,
		asOfYear:                 asOfDate.Year(),
		taxRulesVersion:          specialist.TaxRulesInfo().RulesVersion,
		taxYearPositions:         make(map[int]VersionedEnvelope[TaxYearPosition]),
		observedEmployeeYTDCents: make(map[strategyStatutoryBucketKey]int64),
		boundRevisions:           []BaselineBoundRevision{},
	}

	// 1. Active TaxYearPositions for filingStatus hydration and receipt revision binding.
	positions, err := listActiveTaxYearPositionsTx(tx, ListTaxYearPositionsRequest{})
	if err != nil {
		return nil, err
	}
	for _, pos := range positions {
		snap.taxYearPositions[pos.Payload.TaxYear] = pos
		snap.boundRevisions = append(snap.boundRevisions, BaselineBoundRevision{
			Domain:   "tax_year_position",
			ID:       formatTaxYearKey(pos.Payload.TaxYear),
			Revision: pos.Revision,
			AsOf:     pos.EffectiveAt,
		})
	}

	// 2. Map active C1 person entities so InvestmentAccount owner display names
	// can resolve cleanly to stable entity IDs when unambiguous.
	entityIDSet := make(map[string]struct{})
	entityByName := make(map[string]string)
	ambiguousName := make(map[string]bool)
	entities, err := listHouseholdEntitiesAsOfTx(tx, asOf)
	if err != nil {
		return nil, err
	}
	for _, env := range entities {
		if env.Status != EnvelopeStatusActive {
			continue
		}
		entityIDSet[env.Payload.ID] = struct{}{}
		nameKey := strings.ToLower(strings.TrimSpace(env.Payload.DisplayName))
		if nameKey == "" {
			continue
		}
		if prev, exists := entityByName[nameKey]; exists && prev != env.Payload.ID {
			ambiguousName[nameKey] = true
			delete(entityByName, nameKey)
		} else if !ambiguousName[nameKey] {
			entityByName[nameKey] = env.Payload.ID
		}
	}

	resolveOwnerEntityID := func(owners []string) string {
		if len(owners) != 1 {
			return ""
		}
		raw := strings.TrimSpace(owners[0])
		if raw == "" {
			return ""
		}
		if _, ok := entityIDSet[raw]; ok {
			return raw
		}
		if mapped, ok := entityByName[strings.ToLower(raw)]; ok {
			return mapped
		}
		if ValidateStrategyID(raw) == nil {
			return raw
		}
		return ""
	}

	// 3. Index active InvestmentAccounts by ID for InvestmentFlow attribution.
	type acctInfo struct {
		kind          string
		ownerEntityID string
	}
	activeAccounts := make(map[string]acctInfo)
	if err := scanInvestmentAccounts(tx, func(d InvestmentAccountDetail) error {
		if d.Account.Archived {
			return nil
		}
		activeAccounts[d.Account.ID] = acctInfo{
			kind:          d.Account.Kind,
			ownerEntityID: resolveOwnerEntityID(d.Account.Owners),
		}
		return nil
	}); err != nil {
		return nil, err
	}

	// 4. Collect observed external InvestmentFlow deposits through asOf.
	flowsByKey := make(map[strategyStatutoryBucketKey][]strategyObservedContribution)
	flowRows, err := storage.Scan(tx, "investflow")
	if err != nil {
		return nil, err
	}
	for _, row := range flowRows {
		var rec investmentFlowRecord
		if err := json.Unmarshal(row.Value, &rec); err != nil {
			return nil, err
		}
		var flow InvestmentFlow
		if err := json.Unmarshal([]byte(rec.Document), &flow); err != nil {
			return nil, err
		}
		if flow.Kind != "" || flow.FromAccount != "" || flow.ToAccount == "" || flow.Amount.Cents() <= 0 {
			continue
		}
		if flow.Date == "" || flow.Date > asOf {
			continue
		}
		flowDate, err := parseStrictISODate(flow.Date)
		if err != nil {
			continue
		}
		info, ok := activeAccounts[flow.ToAccount]
		if !ok || info.ownerEntityID == "" {
			continue
		}
		year := flowDate.Year()
		obs := strategyObservedContribution{date: flow.Date, amountCents: flow.Amount.Cents()}
		switch info.kind {
		case "traditional-ira", "roth-ira":
			k := strategyStatutoryBucketKey{
				ruleID:    StatutoryRuleIRAContributionLimit,
				taxYear:   year,
				subjectID: info.ownerEntityID,
			}
			flowsByKey[k] = append(flowsByKey[k], obs)
		case "hsa":
			k := strategyStatutoryBucketKey{
				ruleID:    StatutoryRuleHSAContributionLimit,
				taxYear:   year,
				subjectID: info.ownerEntityID,
			}
			flowsByKey[k] = append(flowsByKey[k], obs)
		case "401k", "403b":
			k402g := strategyStatutoryBucketKey{
				ruleID:    StatutoryRuleElectiveDeferral401k,
				taxYear:   year,
				subjectID: info.ownerEntityID,
			}
			flowsByKey[k402g] = append(flowsByKey[k402g], obs)
			k415c := strategyStatutoryBucketKey{
				ruleID:    StatutoryRuleDefinedContributionAnnualAdditions,
				taxYear:   year,
				subjectID: info.ownerEntityID,
			}
			flowsByKey[k415c] = append(flowsByKey[k415c], obs)
		}
	}

	// 5. Collect observed posted A1 payroll SourceRecords through asOf.
	payrollByKey := make(map[strategyStatutoryBucketKey][]strategyObservedContribution)
	sourceRecords, err := listActiveSourceRecordsTx(tx)
	if err != nil {
		return nil, err
	}
	for _, env := range sourceRecords {
		rec := env.Payload
		if rec.Domain != DataSourceDomainPayroll || rec.LifecycleState != SourceRecordStatePosted || rec.PayrollBreakdown == nil {
			continue
		}
		if rec.EffectiveDate == "" || rec.EffectiveDate > asOf {
			continue
		}
		effDate, err := parseStrictISODate(rec.EffectiveDate)
		if err != nil {
			continue
		}
		if rec.TargetRef.IsEmpty() {
			continue
		}
		parsedRef, err := ParseAssetRef(string(rec.TargetRef))
		if err != nil || parsedRef.Kind() != AssetRefEntity {
			continue
		}
		subjectEntityID, err := parsedRef.ID()
		if err != nil || subjectEntityID == "" {
			continue
		}
		year := effDate.Year()
		pb := rec.PayrollBreakdown
		var k401Cents int64
		if pb.PreTaxRetirement != nil {
			k401Cents, err = checkedAdd64(k401Cents, pb.PreTaxRetirement.Cents())
			if err != nil {
				return nil, err
			}
		}
		if pb.RothRetirement != nil {
			k401Cents, err = checkedAdd64(k401Cents, pb.RothRetirement.Cents())
			if err != nil {
				return nil, err
			}
		}
		if k401Cents > 0 {
			obs := strategyObservedContribution{date: rec.EffectiveDate, amountCents: k401Cents}
			k402g := strategyStatutoryBucketKey{
				ruleID:    StatutoryRuleElectiveDeferral401k,
				taxYear:   year,
				subjectID: subjectEntityID,
			}
			payrollByKey[k402g] = append(payrollByKey[k402g], obs)
			k415c := strategyStatutoryBucketKey{
				ruleID:    StatutoryRuleDefinedContributionAnnualAdditions,
				taxYear:   year,
				subjectID: subjectEntityID,
			}
			payrollByKey[k415c] = append(payrollByKey[k415c], obs)
		}
		if pb.HSAContribution != nil && pb.HSAContribution.Cents() > 0 {
			kHSA := strategyStatutoryBucketKey{
				ruleID:    StatutoryRuleHSAContributionLimit,
				taxYear:   year,
				subjectID: subjectEntityID,
			}
			payrollByKey[kHSA] = append(payrollByKey[kHSA], strategyObservedContribution{
				date:        rec.EffectiveDate,
				amountCents: pb.HSAContribution.Cents(),
			})
		}
	}

	// 6. Merge observed InvestmentFlows and payroll records cleanly without
	// double-counting paired payroll-to-account deposits.
	allObservedKeys := make(map[strategyStatutoryBucketKey]struct{}, len(flowsByKey)+len(payrollByKey))
	for k := range flowsByKey {
		allObservedKeys[k] = struct{}{}
	}
	for k := range payrollByKey {
		allObservedKeys[k] = struct{}{}
	}
	for k := range allObservedKeys {
		merged, err := mergeObservedFlowAndPayrollCents(flowsByKey[k], payrollByKey[k])
		if err != nil {
			return nil, err
		}
		if merged > 0 {
			snap.observedEmployeeYTDCents[k] = merged
		}
	}

	slices.SortFunc(snap.boundRevisions, func(a, b BaselineBoundRevision) int {
		if c := cmp.Compare(a.Domain, b.Domain); c != 0 {
			return c
		}
		if c := cmp.Compare(a.ID, b.ID); c != 0 {
			return c
		}
		return cmp.Compare(string(a.Revision), string(b.Revision))
	})

	return snap, nil
}

// mergeObservedFlowAndPayrollCents sums observed InvestmentFlow deposits and
// posted payroll deductions for the same statutory bucket while deduplicating
// 1-to-1 pairs with identical cent amounts within the 7-day settlement window.
func mergeObservedFlowAndPayrollCents(flows, payrolls []strategyObservedContribution) (int64, error) {
	if len(flows) == 0 && len(payrolls) == 0 {
		return 0, nil
	}
	sortedFlows := slices.Clone(flows)
	sortedPayrolls := slices.Clone(payrolls)
	cmpObs := func(a, b strategyObservedContribution) int {
		if c := cmp.Compare(a.date, b.date); c != 0 {
			return c
		}
		return cmp.Compare(a.amountCents, b.amountCents)
	}
	slices.SortFunc(sortedFlows, cmpObs)
	slices.SortFunc(sortedPayrolls, cmpObs)

	matchedPayroll := make([]bool, len(sortedPayrolls))
	var total int64
	for _, f := range sortedFlows {
		var err error
		total, err = checkedAdd64(total, f.amountCents)
		if err != nil {
			return 0, err
		}
		fDate, fErr := parseStrictISODate(f.date)
		if fErr != nil {
			continue
		}
		for i, p := range sortedPayrolls {
			if matchedPayroll[i] || p.amountCents != f.amountCents {
				continue
			}
			pDate, pErr := parseStrictISODate(p.date)
			if pErr != nil {
				continue
			}
			days := int(fDate.Sub(pDate).Hours() / 24)
			if days < 0 {
				days = -days
			}
			if days <= strategyPayrollFlowMatchWindowDays {
				matchedPayroll[i] = true
				break
			}
		}
	}
	for i, p := range sortedPayrolls {
		if matchedPayroll[i] {
			continue
		}
		var err error
		total, err = checkedAdd64(total, p.amountCents)
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}

// resolveFilingStatus returns the effective filing status and provenance for
// taxYear, preferring an explicit caller override and falling back to an
// active TaxYearPosition for taxYear (or asOfYear when taxYear == 0).
func (s *strategyTaxBucketSnapshot) resolveFilingStatus(reqStatus string, taxYear int) (status, source string) {
	if reqStatus != "" {
		return reqStatus, strategyFilingStatusSourceRequest
	}
	if s == nil {
		return "", ""
	}
	if taxYear == 0 {
		taxYear = s.asOfYear
	}
	if pos, ok := s.taxYearPositions[taxYear]; ok && pos.Payload.FilingStatus != "" {
		return pos.Payload.FilingStatus, strategyFilingStatusSourceTaxYearPosition
	}
	return "", ""
}

// baselineFederalOrdinaryTax computes baseline federal ordinary income tax for
// asOfYear when both filingStatus and baselineTaxableOrdinaryIncome are known
// and asOfYear is a supported tax year.
func (s *strategyTaxBucketSnapshot) baselineFederalOrdinaryTax(reqStatus string, baselineIncome *USD) (Balance, error) {
	if s == nil || baselineIncome == nil {
		return Balance{}, nil
	}
	status, _ := s.resolveFilingStatus(reqStatus, s.asOfYear)
	if status == "" || !slices.Contains(specialist.SupportedTaxYears(), s.asOfYear) {
		return Balance{}, nil
	}
	rules, err := specialist.ResolveTaxRulesYear(s.asOfYear, status, 0)
	if err != nil {
		return Balance{}, err
	}
	taxCents, err := rules.OrdinaryTaxCents(baselineIncome.Cents())
	if err != nil {
		return Balance{}, err
	}
	return KnownBalance(USDFromCents(taxCents)), nil
}

// evaluateStrategyTaxAndBuckets evaluates statutory contribution/exclusion
// caps, independent caller time-bounded bucketLimits, and non-additive federal
// ordinary tax stacking for one CompositeStrategy purely from generic
// bucketEffects and taxEffects (never branching on action.Kind, INV-0009-01).
func evaluateStrategyTaxAndBuckets(
	snap *strategyTaxBucketSnapshot,
	in strategyTaxBucketEvalInput,
) (strategyTaxBucketEvalOutput, error) {
	if snap == nil {
		return strategyTaxBucketEvalOutput{}, contractjson.Invalid(errors.New("strategy tax/bucket snapshot is required"))
	}

	resolved := make([]CandidateFinancialAction, 0, len(in.Strategy.ActionIDs))
	for _, id := range in.Strategy.ActionIDs {
		act, ok := in.ActionByID[id]
		if !ok {
			return strategyTaxBucketEvalOutput{}, contractjson.Invalid(fmt.Errorf("strategy %q references unknown action %q", in.Strategy.ID, id))
		}
		resolved = append(resolved, act)
	}

	out := strategyTaxBucketEvalOutput{
		Violations:           []ConstraintViolation{},
		MissingInputs:        []string{},
		UnsupportedElections: []string{},
		BucketLedgers:        []BucketLedgerEntry{},
		CashTaxDebits:        []strategyExtraResourceDebit{},
	}

	if err := evaluateStrategyBuckets(snap, resolved, in, &out); err != nil {
		return strategyTaxBucketEvalOutput{}, err
	}
	if err := evaluateStrategyTaxStacking(snap, resolved, in, &out); err != nil {
		return strategyTaxBucketEvalOutput{}, err
	}

	sortConstraintViolations(out.Violations)
	slices.SortFunc(out.BucketLedgers, compareBucketLedgerEntries)
	slices.SortFunc(out.CashTaxDebits, compareStrategyExtraResourceDebits)
	out.MissingInputs = nonNilSortedStrings(out.MissingInputs)
	out.UnsupportedElections = nonNilSortedStrings(out.UnsupportedElections)
	return out, nil
}

type strategyDatedBucketEvent struct {
	effect        ActionBucketEffect
	effectiveDate string
	actionID      string
	subjectID     string
	action        CandidateFinancialAction
}

func resolveBucketSubjectEntityID(eff ActionBucketEffect, act CandidateFinancialAction) string {
	if eff.SubjectEntityID != "" {
		return eff.SubjectEntityID
	}
	if len(act.AffectedEntities) == 1 {
		return act.AffectedEntities[0]
	}
	return ""
}

func resolveBucketEffectiveDate(eff ActionBucketEffect, act CandidateFinancialAction, asOf string) string {
	if eff.EffectiveDate != "" {
		return eff.EffectiveDate
	}
	if act.Horizon.StartDate != "" {
		return act.Horizon.StartDate
	}
	return asOf
}

func evaluateStrategyBuckets(
	snap *strategyTaxBucketSnapshot,
	actions []CandidateFinancialAction,
	in strategyTaxBucketEvalInput,
	out *strategyTaxBucketEvalOutput,
) error {
	events := make([]strategyDatedBucketEvent, 0, len(actions))
	for _, act := range actions {
		for _, eff := range act.BucketEffects {
			events = append(events, strategyDatedBucketEvent{
				effect:        eff,
				effectiveDate: resolveBucketEffectiveDate(eff, act, snap.asOf),
				actionID:      act.ID,
				subjectID:     resolveBucketSubjectEntityID(eff, act),
				action:        act,
			})
		}
	}

	limits2026, err := specialist.ResolvePaycheckLimits2026()
	if err != nil {
		return fmt.Errorf("resolve 2026 paycheck statutory limits: %w", err)
	}
	supportedYears := specialist.SupportedTaxYears()

	// (a) Statutory bucket aggregation grouped by (statutoryRuleId, taxYear, subjectEntityId, beneficiaryEntityId).
	type statGroup struct {
		key         strategyStatutoryBucketKey
		events      []strategyDatedBucketEvent
		bucketRefs  map[string]struct{}
		actionIDSet map[string]struct{}
	}
	statGroups := make(map[strategyStatutoryBucketKey]*statGroup)
	statKeys := make([]strategyStatutoryBucketKey, 0)
	for _, ev := range events {
		if ev.effect.StatutoryRuleID == "" {
			continue
		}
		k := strategyStatutoryBucketKey{
			ruleID:        ev.effect.StatutoryRuleID,
			taxYear:       ev.effect.TaxYear,
			subjectID:     ev.subjectID,
			beneficiaryID: ev.effect.BeneficiaryEntityID,
		}
		g, ok := statGroups[k]
		if !ok {
			g = &statGroup{
				key:         k,
				bucketRefs:  make(map[string]struct{}),
				actionIDSet: make(map[string]struct{}),
			}
			statGroups[k] = g
			statKeys = append(statKeys, k)
		}
		g.events = append(g.events, ev)
		g.bucketRefs[ev.effect.BucketRef] = struct{}{}
		g.actionIDSet[ev.actionID] = struct{}{}
	}
	slices.SortFunc(statKeys, compareStatutoryBucketKeys)

	for _, k := range statKeys {
		g := statGroups[k]
		ledger, violation, err := evaluateStatutoryBucketGroup(snap, g.key, g.events, g.bucketRefs, g.actionIDSet, in, limits2026, supportedYears)
		if err != nil {
			return err
		}
		out.BucketLedgers = append(out.BucketLedgers, ledger)
		out.MissingInputs = append(out.MissingInputs, ledger.MissingInputs...)
		out.UnsupportedElections = append(out.UnsupportedElections, ledger.UnsupportedElections...)
		if violation != nil {
			out.Violations = append(out.Violations, *violation)
		}
	}

	// (b) Independent caller time-bounded bucketLimits (evaluated regardless of
	// statutoryRuleId or action.Kind, with inclusive [startDate, endDate] windows).
	type customKey struct {
		bucketRef string
		taxYear   int
	}
	coveredCustom := make(map[customKey]bool)

	sortedLimits := slices.Clone(in.BucketLimits)
	slices.SortFunc(sortedLimits, compareStrategyBucketLimits)
	for _, lim := range sortedLimits {
		coveredCustom[customKey{lim.BucketRef, lim.TaxYear}] = true
		var (
			addedCents  int64
			actionIDSet = make(map[string]struct{})
		)
		for _, ev := range events {
			if ev.effect.BucketRef != lim.BucketRef || ev.effect.TaxYear != lim.TaxYear {
				continue
			}
			if lim.StartDate != "" && ev.effectiveDate < lim.StartDate {
				continue
			}
			if lim.EndDate != "" && ev.effectiveDate > lim.EndDate {
				continue
			}
			addedCents, err = checkedAdd64(addedCents, ev.effect.Amount.Cents())
			if err != nil {
				return err
			}
			actionIDSet[ev.actionID] = struct{}{}
		}

		ytdCents, err := resolveCallerBucketLimitYTD(lim, in.YTDBuckets)
		if err != nil {
			return err
		}
		projectedCents, err := checkedAdd64(ytdCents, addedCents)
		if err != nil {
			return err
		}
		remainingCents, err := checkedSub64(lim.MaxTotal.Cents(), projectedCents)
		if err != nil {
			return err
		}
		exceeded := projectedCents > lim.MaxTotal.Cents()
		actionIDs := sortedStringSetKeys(actionIDSet)

		ledger := BucketLedgerEntry{
			BucketRef:         lim.BucketRef,
			TaxYear:           lim.TaxYear,
			WindowStart:       lim.StartDate,
			WindowEnd:         lim.EndDate,
			Limit:             KnownBalance(lim.MaxTotal),
			YTDUsed:           KnownBalance(USDFromCents(ytdCents)),
			StrategyAdded:     USDFromCents(addedCents),
			ProjectedTotal:    KnownBalance(USDFromCents(projectedCents)),
			RemainingHeadroom: KnownBalance(USDFromCents(remainingCents)),
			Exceeded:          exceeded,
			Completeness:      StrategySubCompletenessComplete,
			ActionIDs:         actionIDs,
		}
		out.BucketLedgers = append(out.BucketLedgers, ledger)

		if exceeded {
			excessCents, err := checkedSub64(projectedCents, lim.MaxTotal.Cents())
			if err != nil {
				return err
			}
			excessUSD := USDFromCents(excessCents)
			limitUSD := lim.MaxTotal
			reqUSD := USDFromCents(projectedCents)
			windowDesc := ""
			if lim.StartDate != "" || lim.EndDate != "" {
				windowDesc = fmt.Sprintf(" in window [%s..%s]", lim.StartDate, lim.EndDate)
			}
			out.Violations = append(out.Violations, ConstraintViolation{
				Code:            StrategyViolationBucketLimitExceeded,
				Severity:        StrategyViolationSeverityBlocking,
				Constraint:      "bucket_limit",
				BucketRef:       lim.BucketRef,
				ActionIDs:       actionIDs,
				ExcessAmount:    &excessUSD,
				LimitAmount:     &limitUSD,
				RequestedAmount: &reqUSD,
				Message: fmt.Sprintf(
					"bucket %q (%d)%s total (%s) exceeds caller bucketLimit (%s) by %s",
					lim.BucketRef, lim.TaxYear, windowDesc, reqUSD.String(), limitUSD.String(), excessUSD.String(),
				),
			})
		}
	}

	// (c) Surface any remaining custom (non-statutory, uncapped) bucketEffects
	// transparently in BucketLedgers without fabricating limits.
	uncappedEvents := make(map[customKey][]strategyDatedBucketEvent)
	uncappedKeys := make([]customKey, 0)
	for _, ev := range events {
		if ev.effect.StatutoryRuleID != "" {
			continue
		}
		ck := customKey{ev.effect.BucketRef, ev.effect.TaxYear}
		if coveredCustom[ck] {
			continue
		}
		if _, exists := uncappedEvents[ck]; !exists {
			uncappedKeys = append(uncappedKeys, ck)
		}
		uncappedEvents[ck] = append(uncappedEvents[ck], ev)
	}
	slices.SortFunc(uncappedKeys, func(a, b customKey) int {
		if c := cmp.Compare(a.bucketRef, b.bucketRef); c != 0 {
			return c
		}
		return cmp.Compare(a.taxYear, b.taxYear)
	})
	for _, ck := range uncappedKeys {
		evs := uncappedEvents[ck]
		var addedCents int64
		actSet := make(map[string]struct{}, len(evs))
		for _, ev := range evs {
			addedCents, err = checkedAdd64(addedCents, ev.effect.Amount.Cents())
			if err != nil {
				return err
			}
			actSet[ev.actionID] = struct{}{}
		}
		out.BucketLedgers = append(out.BucketLedgers, BucketLedgerEntry{
			BucketRef:         ck.bucketRef,
			TaxYear:           ck.taxYear,
			Limit:             Balance{},
			YTDUsed:           Balance{},
			StrategyAdded:     USDFromCents(addedCents),
			ProjectedTotal:    Balance{},
			RemainingHeadroom: Balance{},
			Exceeded:          false,
			Completeness:      StrategySubCompletenessNotApplicable,
			ActionIDs:         sortedStringSetKeys(actSet),
		})
	}

	return nil
}

type resolvedStatutoryYTD struct {
	employeeCents      int64
	priorEmployerCents int64
	employerKnown      bool
	employerCents      int64
}

func resolveStatutoryYTD(
	snap *strategyTaxBucketSnapshot,
	key strategyStatutoryBucketKey,
	bucketRefs map[string]struct{},
	callerYTD []StrategyYTDBucketInput,
) (resolvedStatutoryYTD, error) {
	var (
		res             resolvedStatutoryYTD
		matchedCaller   bool
		allEmployerSet  = true
		anyEmployerSeen bool
	)
	for _, y := range callerYTD {
		if y.TaxYear != key.taxYear {
			continue
		}
		matchesByRule := y.StatutoryRuleID == key.ruleID &&
			y.SubjectEntityID == key.subjectID &&
			y.BeneficiaryEntityID == key.beneficiaryID
		matchesByRef := y.StatutoryRuleID == "" && func() bool {
			_, ok := bucketRefs[y.BucketRef]
			return ok
		}()
		if !matchesByRule && !matchesByRef {
			continue
		}
		matchedCaller = true
		var err error
		res.employeeCents, err = checkedAdd64(res.employeeCents, y.EmployeeYTD.Cents())
		if err != nil {
			return resolvedStatutoryYTD{}, err
		}
		res.priorEmployerCents, err = checkedAdd64(res.priorEmployerCents, y.PriorEmployerYTD.Cents())
		if err != nil {
			return resolvedStatutoryYTD{}, err
		}
		if y.EmployerYTD != nil {
			anyEmployerSeen = true
			res.employerCents, err = checkedAdd64(res.employerCents, y.EmployerYTD.Cents())
			if err != nil {
				return resolvedStatutoryYTD{}, err
			}
		} else {
			allEmployerSet = false
		}
	}
	if matchedCaller {
		res.employerKnown = anyEmployerSeen && allEmployerSet
		return res, nil
	}

	// No caller override for this bucket: hydrate observed employee YTD from
	// InvestmentFlows / posted A1 payroll SourceRecords. Employer YTD remains
	// unknown (nil) unless verified employer-contribution records exist.
	if snap != nil {
		if obs, ok := snap.observedEmployeeYTDCents[key]; ok {
			res.employeeCents = obs
		}
	}
	return res, nil
}

func resolveCallerBucketLimitYTD(lim StrategyBucketLimit, callerYTD []StrategyYTDBucketInput) (int64, error) {
	if lim.YTDUsed != nil {
		return lim.YTDUsed.Cents(), nil
	}
	var total int64
	for _, y := range callerYTD {
		if y.BucketRef != lim.BucketRef || y.TaxYear != lim.TaxYear {
			continue
		}
		var err error
		total, err = checkedAdd64(total, y.EmployeeYTD.Cents())
		if err != nil {
			return 0, err
		}
		total, err = checkedAdd64(total, y.PriorEmployerYTD.Cents())
		if err != nil {
			return 0, err
		}
		if y.EmployerYTD != nil {
			total, err = checkedAdd64(total, y.EmployerYTD.Cents())
			if err != nil {
				return 0, err
			}
		}
	}
	return total, nil
}

func canonicalStatutoryBucketRef(key strategyStatutoryBucketKey, bucketRefs map[string]struct{}) string {
	if len(bucketRefs) == 1 {
		for ref := range bucketRefs {
			return ref
		}
	}
	if key.beneficiaryID != "" {
		return fmt.Sprintf("%s:%d:%s:%s", key.ruleID, key.taxYear, key.subjectID, key.beneficiaryID)
	}
	if key.subjectID != "" {
		return fmt.Sprintf("%s:%d:%s", key.ruleID, key.taxYear, key.subjectID)
	}
	refs := sortedStringSetKeys(bucketRefs)
	if len(refs) > 0 {
		return refs[0]
	}
	return fmt.Sprintf("%s:%d", key.ruleID, key.taxYear)
}

func tokenWithEntity(prefix, bare, entityID string) string {
	if entityID == "" {
		return bare
	}
	return prefix + entityID
}

func lookupTaxpayerBirthDate(birthDates map[string]string, subjectID string) (time.Time, bool, error) {
	if subjectID == "" || len(birthDates) == 0 {
		return time.Time{}, false, nil
	}
	raw, ok := birthDates[subjectID]
	if !ok || raw == "" {
		return time.Time{}, false, nil
	}
	parsed, err := parseStrictISODate(raw)
	if err != nil {
		return time.Time{}, false, contractjson.At("taxpayerBirthDates", contractjson.At(subjectID, err))
	}
	return parsed, true, nil
}

func attainedAgeAtYearEnd(birth time.Time, taxYear int) int {
	age := taxYear - birth.Year()
	if age < 0 {
		return 0
	}
	return age
}

func evaluateStatutoryBucketGroup(
	snap *strategyTaxBucketSnapshot,
	key strategyStatutoryBucketKey,
	events []strategyDatedBucketEvent,
	bucketRefs map[string]struct{},
	actionIDSet map[string]struct{},
	in strategyTaxBucketEvalInput,
	limits2026 specialist.PaycheckLimits2026,
	supportedYears []int,
) (BucketLedgerEntry, *ConstraintViolation, error) {
	bucketRef := canonicalStatutoryBucketRef(key, bucketRefs)
	actionIDs := sortedStringSetKeys(actionIDSet)

	var strategyAddedCents int64
	for _, ev := range events {
		var err error
		strategyAddedCents, err = checkedAdd64(strategyAddedCents, ev.effect.Amount.Cents())
		if err != nil {
			return BucketLedgerEntry{}, nil, err
		}
	}

	var (
		missingInputs        []string
		unsupportedElections []string
		limitKnown           bool
		limitCents           int64
		ytdKnown             bool
		ytdCents             int64
		knownLowerBoundYTD   int64
		exceeded             bool
		violation            *ConstraintViolation
	)

	ytd, err := resolveStatutoryYTD(snap, key, bucketRefs, in.YTDBuckets)
	if err != nil {
		return BucketLedgerEntry{}, nil, err
	}

	if !slices.Contains(supportedYears, key.taxYear) {
		unsupportedElections = append(unsupportedElections, strategyUnsupportedTaxYearPrefix+strconv.Itoa(key.taxYear))
		ledger := BucketLedgerEntry{
			BucketRef:            bucketRef,
			TaxYear:              key.taxYear,
			StatutoryRuleID:      key.ruleID,
			SubjectEntityID:      key.subjectID,
			BeneficiaryEntityID:  key.beneficiaryID,
			Limit:                Balance{},
			YTDUsed:              Balance{},
			StrategyAdded:        USDFromCents(strategyAddedCents),
			ProjectedTotal:       Balance{},
			RemainingHeadroom:    Balance{},
			Exceeded:             false,
			Completeness:         StrategySubCompletenessIncomplete,
			UnsupportedElections: nonNilSortedStrings(unsupportedElections),
			ActionIDs:            actionIDs,
		}
		return ledger, nil, nil
	}

	switch key.ruleID {
	case StatutoryRuleElectiveDeferral401k:
		ytdTotal, err := checkedAdd64(ytd.employeeCents, ytd.priorEmployerCents)
		if err != nil {
			return BucketLedgerEntry{}, nil, err
		}
		ytdKnown = true
		ytdCents = ytdTotal
		knownLowerBoundYTD = ytdTotal

		birth, hasBirth, err := lookupTaxpayerBirthDate(in.TaxpayerBirthDates, key.subjectID)
		if err != nil {
			return BucketLedgerEntry{}, nil, err
		}
		if !hasBirth {
			missingInputs = append(missingInputs, tokenWithEntity(strategyMissingTaxpayerBirthDatePrefix, strategyMissingTaxpayerBirthDateBare, key.subjectID))
		} else {
			age := attainedAgeAtYearEnd(birth, key.taxYear)
			baseLimit, catchupLimit := paycheck401kLimitsForAge(age, limits2026)
			totalLimit, err := checkedAdd64(baseLimit, catchupLimit)
			if err != nil {
				return BucketLedgerEntry{}, nil, err
			}
			limitKnown = true
			limitCents = totalLimit

			// SECURE 2.0 §603 prior-year employer FICA wages check when an action
			// designates pre-tax 401(k) catch-up for age >= 50.
			hasPretaxCatchup := false
			for _, ev := range events {
				if ev.action.TaxEffects != nil && slices.Contains(ev.action.TaxEffects.EligibilityFlags, TaxEligibilityFlagPretax401kCatchup) {
					hasPretaxCatchup = true
					break
				}
			}
			if hasPretaxCatchup && age >= 50 {
				priorFICA, hasPriorFICA := in.PriorYearEmployerFICAWages[key.subjectID]
				if !hasPriorFICA {
					missingInputs = append(missingInputs, tokenWithEntity(strategyMissingPriorYearFICAWagesPrefix, strategyMissingPriorYearFICAWagesBare, key.subjectID))
				} else if priorFICA.Cents() > limits2026.RothCatchupFICAWageThresholdCents {
					// Pre-tax catch-up is disallowed under IRC §414(v)(7);
					// effective pre-tax cap drops to baseLimit ($24,500).
					limitCents = baseLimit
				}
			}
		}

	case StatutoryRuleDefinedContributionAnnualAdditions:
		limitKnown = true
		limitCents = limits2026.DefinedContributionAnnualAdditionsCents

		empPlusPrior, err := checkedAdd64(ytd.employeeCents, ytd.priorEmployerCents)
		if err != nil {
			return BucketLedgerEntry{}, nil, err
		}
		knownLowerBoundYTD = empPlusPrior
		if !ytd.employerKnown {
			missingInputs = append(missingInputs, tokenWithEntity(strategyMissingEmployer401kYTDPrefix, strategyMissingEmployer401kYTDBare, key.subjectID))
		} else {
			ytdTotal, err := checkedAdd64(empPlusPrior, ytd.employerCents)
			if err != nil {
				return BucketLedgerEntry{}, nil, err
			}
			ytdKnown = true
			ytdCents = ytdTotal
			knownLowerBoundYTD = ytdTotal
		}

	case StatutoryRuleIRAContributionLimit:
		ytdTotal, err := checkedAdd64(ytd.employeeCents, ytd.priorEmployerCents)
		if err != nil {
			return BucketLedgerEntry{}, nil, err
		}
		ytdKnown = true
		ytdCents = ytdTotal
		knownLowerBoundYTD = ytdTotal

		// Mandatory IRA contribution subtype check per contributing action.
		checkedAction := make(map[string]bool, len(events))
		for _, ev := range events {
			if checkedAction[ev.actionID] {
				continue
			}
			checkedAction[ev.actionID] = true
			var flags []string
			if ev.action.TaxEffects != nil {
				flags = ev.action.TaxEffects.EligibilityFlags
			}
			hasRoth := slices.Contains(flags, TaxEligibilityFlagRothIRAContribution)
			hasTradDed := slices.Contains(flags, TaxEligibilityFlagTraditionalIRADeductible)
			hasTradNonDed := slices.Contains(flags, TaxEligibilityFlagTraditionalIRANondeductible)
			if !hasRoth && !hasTradDed && !hasTradNonDed {
				missingInputs = append(missingInputs, strategyMissingIRASubtypePrefix+ev.actionID)
			}
			if hasRoth {
				unsupportedElections = append(unsupportedElections, strategyUnsupportedRothIRAMAGIPhaseout)
			}
			if hasTradDed {
				unsupportedElections = append(unsupportedElections, strategyUnsupportedTradIRADeductibility)
			}
		}

		birth, hasBirth, err := lookupTaxpayerBirthDate(in.TaxpayerBirthDates, key.subjectID)
		if err != nil {
			return BucketLedgerEntry{}, nil, err
		}
		if !hasBirth {
			missingInputs = append(missingInputs, tokenWithEntity(strategyMissingTaxpayerBirthDatePrefix, strategyMissingTaxpayerBirthDateBare, key.subjectID))
		} else {
			age := attainedAgeAtYearEnd(birth, key.taxYear)
			iraCap, ok := specialist.IRAContributionLimitCents(key.taxYear, age)
			if !ok {
				unsupportedElections = append(unsupportedElections, strategyUnsupportedTaxYearPrefix+strconv.Itoa(key.taxYear))
			} else {
				limitKnown = true
				limitCents = iraCap
			}
		}

	case StatutoryRuleHSAContributionLimit:
		empPlusPrior, err := checkedAdd64(ytd.employeeCents, ytd.priorEmployerCents)
		if err != nil {
			return BucketLedgerEntry{}, nil, err
		}
		knownLowerBoundYTD = empPlusPrior

		tier := ""
		if key.subjectID != "" {
			tier = in.HSACoverageTier[key.subjectID]
		}
		hasTier := IsValidStrategyHSACoverageTier(tier)
		if !hasTier {
			missingInputs = append(missingInputs, tokenWithEntity(strategyMissingHSACoverageTierPrefix, strategyMissingHSACoverageTierBare, key.subjectID))
		}

		birth, hasBirth, err := lookupTaxpayerBirthDate(in.TaxpayerBirthDates, key.subjectID)
		if err != nil {
			return BucketLedgerEntry{}, nil, err
		}
		if !hasBirth {
			missingInputs = append(missingInputs, tokenWithEntity(strategyMissingTaxpayerBirthDatePrefix, strategyMissingTaxpayerBirthDateBare, key.subjectID))
		}

		if hasTier && hasBirth {
			baseLimit := limits2026.HSASelfOnlyLimitCents
			if tier == StrategyHSACoverageFamily {
				baseLimit = limits2026.HSAFamilyLimitCents
			}
			var catchup int64
			if attainedAgeAtYearEnd(birth, key.taxYear) >= 55 {
				catchup = limits2026.HSACatchup55PlusCents
			}
			totalLimit, err := checkedAdd64(baseLimit, catchup)
			if err != nil {
				return BucketLedgerEntry{}, nil, err
			}
			limitKnown = true
			limitCents = totalLimit
		}

		if !ytd.employerKnown {
			missingInputs = append(missingInputs, tokenWithEntity(strategyMissingHSAEmployerYTDPrefix, strategyMissingHSAEmployerYTDBare, key.subjectID))
		} else {
			ytdTotal, err := checkedAdd64(empPlusPrior, ytd.employerCents)
			if err != nil {
				return BucketLedgerEntry{}, nil, err
			}
			ytdKnown = true
			ytdCents = ytdTotal
			knownLowerBoundYTD = ytdTotal
		}

	case StatutoryRuleAnnualGiftExclusion:
		ytdTotal, err := checkedAdd64(ytd.employeeCents, ytd.priorEmployerCents)
		if err != nil {
			return BucketLedgerEntry{}, nil, err
		}
		ytdKnown = true
		ytdCents = ytdTotal
		knownLowerBoundYTD = ytdTotal

		giftCap, ok := specialist.AnnualGiftExclusionCents(key.taxYear)
		if !ok {
			unsupportedElections = append(unsupportedElections, strategyUnsupportedTaxYearPrefix+strconv.Itoa(key.taxYear))
		} else {
			limitKnown = true
			limitCents = giftCap
		}

	case StatutoryRuleQCDAnnualLimit:
		ytdTotal, err := checkedAdd64(ytd.employeeCents, ytd.priorEmployerCents)
		if err != nil {
			return BucketLedgerEntry{}, nil, err
		}
		ytdKnown = true
		ytdCents = ytdTotal
		knownLowerBoundYTD = ytdTotal

		birth, hasBirth, err := lookupTaxpayerBirthDate(in.TaxpayerBirthDates, key.subjectID)
		if err != nil {
			return BucketLedgerEntry{}, nil, err
		}
		if !hasBirth {
			missingInputs = append(missingInputs, tokenWithEntity(strategyMissingTaxpayerBirthDatePrefix, strategyMissingTaxpayerBirthDateBare, key.subjectID))
		} else {
			age70HalfISO := retirement.Age70AndHalf(birth).Format(time.DateOnly)
			ageEligible := true
			for _, ev := range events {
				if ev.effectiveDate < age70HalfISO {
					ageEligible = false
					break
				}
			}
			if !ageEligible {
				// IRC §408(d)(8)(B)(ii): taxpayer must have attained age 70.5
				// on or before the QCD distribution date.
				limitKnown = true
				limitCents = 0
			} else {
				rules, err := specialist.ResolveTaxRulesYear(key.taxYear, "single", 0)
				if err != nil {
					return BucketLedgerEntry{}, nil, err
				}
				qcdCap, err := rules.QCDAnnualLimitCents()
				if err != nil {
					return BucketLedgerEntry{}, nil, err
				}
				limitKnown = true
				limitCents = qcdCap
			}
		}

	default:
		return BucketLedgerEntry{}, nil, contractjson.Invalid(fmt.Errorf("unsupported statutoryRuleId %q", key.ruleID))
	}

	var (
		limitBal     Balance
		ytdBal       Balance
		projectedBal Balance
		remainingBal Balance
	)
	if limitKnown {
		limitBal = KnownBalance(USDFromCents(limitCents))
	}
	if ytdKnown {
		ytdBal = KnownBalance(USDFromCents(ytdCents))
		projectedCents, err := checkedAdd64(ytdCents, strategyAddedCents)
		if err != nil {
			return BucketLedgerEntry{}, nil, err
		}
		projectedBal = KnownBalance(USDFromCents(projectedCents))
		if limitKnown {
			remainingCents, err := checkedSub64(limitCents, projectedCents)
			if err != nil {
				return BucketLedgerEntry{}, nil, err
			}
			remainingBal = KnownBalance(USDFromCents(remainingCents))
			if projectedCents > limitCents {
				exceeded = true
				excessCents, err := checkedSub64(projectedCents, limitCents)
				if err != nil {
					return BucketLedgerEntry{}, nil, err
				}
				excessUSD := USDFromCents(excessCents)
				limitUSD := USDFromCents(limitCents)
				reqUSD := USDFromCents(projectedCents)
				violation = &ConstraintViolation{
					Code:            StrategyViolationContributionLimitExceeded,
					Severity:        StrategyViolationSeverityBlocking,
					Constraint:      "statutory_bucket",
					BucketRef:       bucketRef,
					ActionIDs:       actionIDs,
					ExcessAmount:    &excessUSD,
					LimitAmount:     &limitUSD,
					RequestedAmount: &reqUSD,
					Message: fmt.Sprintf(
						"statutory bucket %q (%s, %d) projected total (%s) exceeds cap (%s) by %s",
						bucketRef, key.ruleID, key.taxYear, reqUSD.String(), limitUSD.String(), excessUSD.String(),
					),
				}
			}
		}
	} else if limitKnown {
		// Even when employerYtd is missing, employer YTD is nonnegative; if
		// known employee/prior YTD + strategy additions already exceed the cap,
		// fail closed with a blocking violation while preserving incomplete status.
		lowerBoundTotal, err := checkedAdd64(knownLowerBoundYTD, strategyAddedCents)
		if err != nil {
			return BucketLedgerEntry{}, nil, err
		}
		if lowerBoundTotal > limitCents {
			exceeded = true
			excessCents, err := checkedSub64(lowerBoundTotal, limitCents)
			if err != nil {
				return BucketLedgerEntry{}, nil, err
			}
			excessUSD := USDFromCents(excessCents)
			limitUSD := USDFromCents(limitCents)
			reqUSD := USDFromCents(lowerBoundTotal)
			violation = &ConstraintViolation{
				Code:            StrategyViolationContributionLimitExceeded,
				Severity:        StrategyViolationSeverityBlocking,
				Constraint:      "statutory_bucket",
				BucketRef:       bucketRef,
				ActionIDs:       actionIDs,
				ExcessAmount:    &excessUSD,
				LimitAmount:     &limitUSD,
				RequestedAmount: &reqUSD,
				Message: fmt.Sprintf(
					"statutory bucket %q (%s, %d) known total (%s) already exceeds cap (%s) by %s (employer YTD unknown)",
					bucketRef, key.ruleID, key.taxYear, reqUSD.String(), limitUSD.String(), excessUSD.String(),
				),
			}
		}
	}

	missingSorted := nonNilSortedStrings(missingInputs)
	unsupportedSorted := nonNilSortedStrings(unsupportedElections)
	completeness := StrategySubCompletenessComplete
	if len(missingSorted) > 0 || len(unsupportedSorted) > 0 {
		completeness = StrategySubCompletenessIncomplete
	}

	ledger := BucketLedgerEntry{
		BucketRef:           bucketRef,
		TaxYear:             key.taxYear,
		StatutoryRuleID:     key.ruleID,
		SubjectEntityID:     key.subjectID,
		BeneficiaryEntityID: key.beneficiaryID,
		Limit:               limitBal,
		YTDUsed:             ytdBal,
		StrategyAdded:       USDFromCents(strategyAddedCents),
		ProjectedTotal:      projectedBal,
		RemainingHeadroom:   remainingBal,
		Exceeded:            exceeded,
		Completeness:        completeness,
		ActionIDs:           actionIDs,
	}
	if len(missingSorted) > 0 {
		ledger.MissingInputs = missingSorted
	}
	if len(unsupportedSorted) > 0 {
		ledger.UnsupportedElections = unsupportedSorted
	}
	return ledger, violation, nil
}

type strategyTaxActionItem struct {
	actionID      string
	taxYear       int
	ordDeltaCents int64
	hasOrdDelta   bool
	ltcgCents     int64
	hasLTCGDelta  bool
	paidFromRef   string
	effectiveDate string
}

func evaluateStrategyTaxStacking(
	snap *strategyTaxBucketSnapshot,
	actions []CandidateFinancialAction,
	in strategyTaxBucketEvalInput,
	out *strategyTaxBucketEvalOutput,
) error {
	summary := TaxInteractionSummary{
		TaxYear:            snap.asOfYear,
		TaxRulesVersion:    snap.taxRulesVersion,
		Completeness:       StrategySubCompletenessNotApplicable,
		ExcludedTaxRegimes: DefaultExcludedTaxRegimes(),
	}

	var (
		taxMissing     []string
		taxUnsupported []string
		taxCaveats     []string
	)

	// Unconditionally reject requested excluded tax treatments.
	for _, tok := range in.RequiredTaxTreatments {
		taxUnsupported = append(taxUnsupported, strategyUnsupportedRequiredTaxPrefix+tok)
	}

	// Collect tax effects across all strategy actions without inspecting action.Kind.
	itemsByYear := make(map[int][]strategyTaxActionItem)
	yearSet := make(map[int]struct{})
	var (
		hasNonZeroOrdinary bool
		hasNonZeroLTCG     bool
		ltcgTotalCents     int64
		ltcgHasCashTaxRef  bool
		ordTotalCents      int64
	)

	for _, act := range actions {
		if act.TaxEffects == nil {
			continue
		}
		te := act.TaxEffects
		// Surface unsupported IRA subtype flags even if no bucketEffect accompanied taxEffects.
		for _, flag := range te.EligibilityFlags {
			switch flag {
			case TaxEligibilityFlagRothIRAContribution:
				out.UnsupportedElections = append(out.UnsupportedElections, strategyUnsupportedRothIRAMAGIPhaseout)
			case TaxEligibilityFlagTraditionalIRADeductible:
				out.UnsupportedElections = append(out.UnsupportedElections, strategyUnsupportedTradIRADeductibility)
			}
		}

		ty := te.TaxYear
		if ty == 0 {
			ty = snap.asOfYear
		}
		item := strategyTaxActionItem{
			actionID:      act.ID,
			taxYear:       ty,
			paidFromRef:   te.TaxPaidFromResourceRef,
			effectiveDate: act.Horizon.StartDate,
		}
		if item.effectiveDate == "" {
			item.effectiveDate = snap.asOf
		}
		if ordVal, ok := te.OrdinaryIncomeDelta.Value(); ok && ordVal.Cents() != 0 {
			item.hasOrdDelta = true
			item.ordDeltaCents = ordVal.Cents()
			hasNonZeroOrdinary = true
			var err error
			ordTotalCents, err = checkedAdd64(ordTotalCents, ordVal.Cents())
			if err != nil {
				return err
			}
		}
		if ltcgVal, ok := te.LTCGDelta.Value(); ok && ltcgVal.Cents() != 0 {
			item.hasLTCGDelta = true
			item.ltcgCents = ltcgVal.Cents()
			hasNonZeroLTCG = true
			var err error
			ltcgTotalCents, err = checkedAdd64(ltcgTotalCents, ltcgVal.Cents())
			if err != nil {
				return err
			}
			if te.TaxPaidFromResourceRef != "" {
				ltcgHasCashTaxRef = true
			}
		}
		if item.hasOrdDelta || item.hasLTCGDelta {
			itemsByYear[ty] = append(itemsByYear[ty], item)
			yearSet[ty] = struct{}{}
		}
	}

	years := make([]int, 0, len(yearSet))
	for y := range yearSet {
		years = append(years, y)
	}
	slices.Sort(years)
	if len(years) > 0 {
		summary.TaxYear = years[0]
	}

	filingStatus, filingStatusSource := snap.resolveFilingStatus(in.FilingStatus, summary.TaxYear)
	summary.FilingStatus = filingStatus
	summary.FilingStatusSource = filingStatusSource

	if in.BaselineTaxableOrdinaryIncome != nil {
		summary.BaselineTaxableOrdinaryIncome = KnownBalance(*in.BaselineTaxableOrdinaryIncome)
	}
	summary.LTCGDeltaTotal = KnownBalance(USDFromCents(ltcgTotalCents))
	summary.OrdinaryIncomeDeltaTotal = KnownBalance(USDFromCents(ordTotalCents))

	if hasNonZeroLTCG {
		taxUnsupported = append(taxUnsupported, strategyUnsupportedFederalLTCGStacking)
		if ltcgHasCashTaxRef {
			out.CashTaxSufficiencyIncomplete = true
			taxCaveats = append(taxCaveats, strategyCaveatCashTaxSufficiencyIncomplete)
		}
	}

	if hasNonZeroOrdinary {
		supportedYears := specialist.SupportedTaxYears()
		var (
			allYearsComputable = true
			anyOrdHasCashRef   = false
		)
		for _, y := range years {
			hasOrdInYear := false
			for _, it := range itemsByYear[y] {
				if it.hasOrdDelta {
					hasOrdInYear = true
					if it.paidFromRef != "" {
						anyOrdHasCashRef = true
					}
				}
			}
			if !hasOrdInYear {
				continue
			}
			if !slices.Contains(supportedYears, y) {
				taxUnsupported = append(taxUnsupported, strategyUnsupportedTaxYearPrefix+strconv.Itoa(y))
				allYearsComputable = false
			}
		}
		if filingStatus == "" {
			taxMissing = append(taxMissing, strategyMissingTaxFilingStatus)
			allYearsComputable = false
		}
		if in.BaselineTaxableOrdinaryIncome == nil {
			taxMissing = append(taxMissing, strategyMissingBaselineTaxableOrdinary)
			allYearsComputable = false
		}

		if !allYearsComputable {
			if anyOrdHasCashRef {
				out.CashTaxSufficiencyIncomplete = true
				taxCaveats = append(taxCaveats, strategyCaveatCashTaxSufficiencyIncomplete)
			}
		} else {
			baseCents := in.BaselineTaxableOrdinaryIncome.Cents()
			var (
				totalBaseTaxCents       int64
				totalPostTaxCents       int64
				totalStandaloneSumCents int64
				totalJointIncrCents     int64
				cashDebitsByRef         = make(map[string]int64)
				cashDebitMetaByRef      = make(map[string]struct {
					actionIDs    map[string]struct{}
					earliestDate string
				})
			)

			for _, y := range years {
				yItems := itemsByYear[y]
				var ordItems []strategyTaxActionItem
				for _, it := range yItems {
					if it.hasOrdDelta {
						ordItems = append(ordItems, it)
					}
				}
				if len(ordItems) == 0 {
					continue
				}

				yStatus, _ := snap.resolveFilingStatus(in.FilingStatus, y)
				if yStatus == "" {
					yStatus = filingStatus
				}
				rules, err := specialist.ResolveTaxRulesYear(y, yStatus, 0)
				if err != nil {
					return fmt.Errorf("resolve %d federal tax rules: %w", y, err)
				}
				baseTaxCents, err := rules.OrdinaryTaxCents(baseCents)
				if err != nil {
					return err
				}

				var (
					yearDeltaSum   int64
					yearStandalone int64
					unfundedDelta  int64
					fundedDeltaByR = make(map[string]int64)
				)
				for _, it := range ordItems {
					yearDeltaSum, err = checkedAdd64(yearDeltaSum, it.ordDeltaCents)
					if err != nil {
						return err
					}
					rawSingle, err := checkedAdd64(baseCents, it.ordDeltaCents)
					if err != nil {
						return err
					}
					clampedSingle := max(int64(0), rawSingle)
					singlePostTax, err := rules.OrdinaryTaxCents(clampedSingle)
					if err != nil {
						return err
					}
					singleIncr, err := checkedSub64(singlePostTax, baseTaxCents)
					if err != nil {
						return err
					}
					yearStandalone, err = checkedAdd64(yearStandalone, singleIncr)
					if err != nil {
						return err
					}

					if it.paidFromRef == "" {
						unfundedDelta, err = checkedAdd64(unfundedDelta, it.ordDeltaCents)
						if err != nil {
							return err
						}
					} else {
						fundedDeltaByR[it.paidFromRef], err = checkedAdd64(fundedDeltaByR[it.paidFromRef], it.ordDeltaCents)
						if err != nil {
							return err
						}
						meta := cashDebitMetaByRef[it.paidFromRef]
						if meta.actionIDs == nil {
							meta.actionIDs = make(map[string]struct{})
						}
						meta.actionIDs[it.actionID] = struct{}{}
						if meta.earliestDate == "" || it.effectiveDate < meta.earliestDate {
							meta.earliestDate = it.effectiveDate
						}
						cashDebitMetaByRef[it.paidFromRef] = meta
					}
				}

				rawPostCents, err := checkedAdd64(baseCents, yearDeltaSum)
				if err != nil {
					return err
				}
				clampedPostCents := rawPostCents
				if clampedPostCents < 0 {
					clampedPostCents = 0
					taxCaveats = append(taxCaveats, strategyCaveatOrdinaryIncomeFlooredAtZero)
				}
				postTaxCents, err := rules.OrdinaryTaxCents(clampedPostCents)
				if err != nil {
					return err
				}
				jointIncrCents, err := checkedSub64(postTaxCents, baseTaxCents)
				if err != nil {
					return err
				}

				totalBaseTaxCents, err = checkedAdd64(totalBaseTaxCents, baseTaxCents)
				if err != nil {
					return err
				}
				totalPostTaxCents, err = checkedAdd64(totalPostTaxCents, postTaxCents)
				if err != nil {
					return err
				}
				totalStandaloneSumCents, err = checkedAdd64(totalStandaloneSumCents, yearStandalone)
				if err != nil {
					return err
				}
				totalJointIncrCents, err = checkedAdd64(totalJointIncrCents, jointIncrCents)
				if err != nil {
					return err
				}

				if len(years) == 1 {
					summary.PostStrategyTaxableOrdinaryIncome = KnownBalance(USDFromCents(clampedPostCents))
				}

				// Allocate positive joint incremental tax owed to taxPaidFromResourceRef
				// debits so single-dollar resource conservation catches tax-induced
				// cash shortfalls (Worked Case 3).
				if jointIncrCents > 0 && len(fundedDeltaByR) > 0 {
					rawUnfundedPost, err := checkedAdd64(baseCents, unfundedDelta)
					if err != nil {
						return err
					}
					unfundedTaxCents, err := rules.OrdinaryTaxCents(max(int64(0), rawUnfundedPost))
					if err != nil {
						return err
					}
					fundedTaxCents, err := checkedSub64(postTaxCents, unfundedTaxCents)
					if err != nil {
						return err
					}
					if fundedTaxCents > jointIncrCents {
						fundedTaxCents = jointIncrCents
					}
					if fundedTaxCents > 0 {
						allocated, err := allocateCashTaxByResource(fundedTaxCents, fundedDeltaByR)
						if err != nil {
							return err
						}
						for ref, cents := range allocated {
							if cents <= 0 {
								continue
							}
							cashDebitsByRef[ref], err = checkedAdd64(cashDebitsByRef[ref], cents)
							if err != nil {
								return err
							}
						}
					}
				}
			}

			interactionDeltaCents, err := checkedSub64(totalJointIncrCents, totalStandaloneSumCents)
			if err != nil {
				return err
			}
			summary.BaselineFederalOrdinaryTax = KnownBalance(USDFromCents(totalBaseTaxCents))
			summary.PostStrategyFederalOrdinaryTax = KnownBalance(USDFromCents(totalPostTaxCents))
			summary.StandaloneTaxSum = KnownBalance(USDFromCents(totalStandaloneSumCents))
			summary.JointIncrementalTax = KnownBalance(USDFromCents(totalJointIncrCents))
			summary.TaxInteractionDelta = KnownBalance(USDFromCents(interactionDeltaCents))

			if len(cashDebitsByRef) > 0 {
				summary.CashTaxDebitsByResource = make(map[string]USD, len(cashDebitsByRef))
				refs := make([]string, 0, len(cashDebitsByRef))
				for ref := range cashDebitsByRef {
					refs = append(refs, ref)
				}
				slices.Sort(refs)
				for _, ref := range refs {
					cents := cashDebitsByRef[ref]
					if cents <= 0 {
						continue
					}
					usd := USDFromCents(cents)
					summary.CashTaxDebitsByResource[ref] = usd
					meta := cashDebitMetaByRef[ref]
					actID := "tax-stacking"
					if len(meta.actionIDs) == 1 {
						for id := range meta.actionIDs {
							actID = id
						}
					}
					effDate := meta.earliestDate
					if effDate == "" {
						effDate = snap.asOf
					}
					out.CashTaxDebits = append(out.CashTaxDebits, strategyExtraResourceDebit{
						ResourceRef:   ref,
						Timing:        StrategyTimingUpfront,
						Amount:        usd,
						EffectiveDate: effDate,
						ActionID:      actID,
						Source:        strategySourceCashTaxFeedback,
					})
				}
			}
		}
	}

	missingSorted := nonNilSortedStrings(taxMissing)
	unsupportedSorted := nonNilSortedStrings(taxUnsupported)
	caveatsSorted := nonNilSortedStrings(taxCaveats)

	if len(missingSorted) > 0 {
		summary.MissingInputs = missingSorted
		out.MissingInputs = append(out.MissingInputs, missingSorted...)
	}
	if len(unsupportedSorted) > 0 {
		summary.UnsupportedElections = unsupportedSorted
		out.UnsupportedElections = append(out.UnsupportedElections, unsupportedSorted...)
	}
	if len(caveatsSorted) > 0 {
		summary.Caveats = caveatsSorted
	}

	switch {
	case len(missingSorted) > 0 || len(unsupportedSorted) > 0:
		summary.Completeness = StrategySubCompletenessIncomplete
	case hasNonZeroOrdinary:
		summary.Completeness = StrategySubCompletenessComplete
	default:
		summary.Completeness = StrategySubCompletenessNotApplicable
	}

	out.TaxSummary = summary
	return nil
}

// allocateCashTaxByResource distributes totalTaxCents across resourceRefs with
// positive ordinaryIncomeDelta contributions using exact math/big half-away
// rounding while conserving exact totalTaxCents (sum(result) == totalTaxCents).
func allocateCashTaxByResource(totalTaxCents int64, deltaByRef map[string]int64) (map[string]int64, error) {
	if totalTaxCents <= 0 || len(deltaByRef) == 0 {
		return nil, nil
	}
	positiveRefs := make([]string, 0, len(deltaByRef))
	var positiveWeight int64
	for ref, delta := range deltaByRef {
		if delta > 0 {
			positiveRefs = append(positiveRefs, ref)
			var err error
			positiveWeight, err = checkedAdd64(positiveWeight, delta)
			if err != nil {
				return nil, err
			}
		}
	}
	slices.Sort(positiveRefs)
	if len(positiveRefs) == 0 {
		return nil, nil
	}
	out := make(map[string]int64, len(positiveRefs))
	if len(positiveRefs) == 1 {
		out[positiveRefs[0]] = totalTaxCents
		return out, nil
	}

	remaining := totalTaxCents
	den := big.NewInt(positiveWeight)
	for i, ref := range positiveRefs {
		if i == len(positiveRefs)-1 {
			out[ref] = remaining
			break
		}
		num := new(big.Int).Mul(big.NewInt(totalTaxCents), big.NewInt(deltaByRef[ref]))
		q, r := new(big.Int).QuoRem(num, den, new(big.Int))
		// Half-away-from-zero: round up if 2*r >= den.
		twoR := new(big.Int).Lsh(r, 1)
		if twoR.Cmp(den) >= 0 {
			q.Add(q, big.NewInt(1))
		}
		share := q.Int64()
		if share > remaining {
			share = remaining
		}
		out[ref] = share
		remaining -= share
	}
	return out, nil
}

func compareStatutoryBucketKeys(a, b strategyStatutoryBucketKey) int {
	if c := cmp.Compare(a.ruleID, b.ruleID); c != 0 {
		return c
	}
	if c := cmp.Compare(a.taxYear, b.taxYear); c != 0 {
		return c
	}
	if c := cmp.Compare(a.subjectID, b.subjectID); c != 0 {
		return c
	}
	return cmp.Compare(a.beneficiaryID, b.beneficiaryID)
}

func compareStrategyBucketLimits(a, b StrategyBucketLimit) int {
	if c := cmp.Compare(a.BucketRef, b.BucketRef); c != 0 {
		return c
	}
	if c := cmp.Compare(a.TaxYear, b.TaxYear); c != 0 {
		return c
	}
	if c := cmp.Compare(a.StartDate, b.StartDate); c != 0 {
		return c
	}
	if c := cmp.Compare(a.EndDate, b.EndDate); c != 0 {
		return c
	}
	return cmp.Compare(a.MaxTotal.Cents(), b.MaxTotal.Cents())
}

func compareBucketLedgerEntries(a, b BucketLedgerEntry) int {
	if c := cmp.Compare(a.BucketRef, b.BucketRef); c != 0 {
		return c
	}
	if c := cmp.Compare(a.TaxYear, b.TaxYear); c != 0 {
		return c
	}
	if c := cmp.Compare(a.StatutoryRuleID, b.StatutoryRuleID); c != 0 {
		return c
	}
	if c := cmp.Compare(a.SubjectEntityID, b.SubjectEntityID); c != 0 {
		return c
	}
	if c := cmp.Compare(a.BeneficiaryEntityID, b.BeneficiaryEntityID); c != 0 {
		return c
	}
	if c := cmp.Compare(a.WindowStart, b.WindowStart); c != 0 {
		return c
	}
	return cmp.Compare(a.WindowEnd, b.WindowEnd)
}

func compareStrategyExtraResourceDebits(a, b strategyExtraResourceDebit) int {
	if c := cmp.Compare(a.ResourceRef, b.ResourceRef); c != 0 {
		return c
	}
	if c := cmp.Compare(string(a.Timing), string(b.Timing)); c != 0 {
		return c
	}
	if c := cmp.Compare(a.EffectiveDate, b.EffectiveDate); c != 0 {
		return c
	}
	if c := cmp.Compare(a.ActionID, b.ActionID); c != 0 {
		return c
	}
	return cmp.Compare(a.Amount.Cents(), b.Amount.Cents())
}
