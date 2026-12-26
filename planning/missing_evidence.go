package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

var (
	missingEvidenceCalcsEstateOwnership = []string{
		"audit-ownership",
		"check-documents",
	}
	missingEvidenceCalcsInsuranceRisk = []string{
		"assess-household-risk",
		"evaluate-mandate",
		"household-opportunity-brief",
	}
	missingEvidenceCalcsRealEstateDebt = []string{
		"compare-debt-payoff",
		"compare-debt-vs-invest",
		"compare-mortgage-refinance",
		"net-worth-bridge",
		"project-real-estate",
		"property-summary",
	}
	missingEvidenceCalcsRetirementTax = []string{
		"compare-retirement-strategy",
		"compare-rmd-schedule",
		"compare-roth-conversions",
		"forecast-with-accounts",
		"household-opportunity-brief",
		"screen-tax-loss-harvesting",
	}
	missingEvidenceCalcsCashIngestion = []string{
		"budget-month",
		"investable-surplus",
		"monthly-close-status",
		"project-cash-calendar",
	}
	missingEvidenceCalcsPayrollIncome = []string{
		"check-paycheck-pace",
		"investable-surplus",
	}
)

type missingEvidenceItemKey struct {
	code      MissingEvidenceCode
	scope     EvidenceScope
	targetRef EvidenceTargetRef
	fieldPath string
}

type missingEvidenceSliceMeta struct {
	scope                 EvidenceScope
	affectedCalculations  []string
	candidateProfiles     []ExtractionDocumentProfile
	candidateDocIDs       []string
	candidateSourceIDs    []string
	requiresHumanApproval bool
}

type missingEvidenceState struct {
	asOf                string
	priorTaxYear        int
	scopeFilter         map[EvidenceScope]struct{}
	targetFilter        map[EvidenceTargetRef]struct{}
	activeEntities      map[AssetRef]HouseholdEntity
	activePersons       []HouseholdEntity
	activeInstruments   []VersionedEnvelope[EstateInstrument]
	instrumentsByID     map[string]VersionedEnvelope[EstateInstrument]
	nativeAssets        ownershipAuditNativeAssets
	activeEdges         map[AssetRef]OwnershipEdge
	activeLoans         []budget.LenderLoan
	loansByID           map[string]budget.LenderLoan
	hasActiveIncome     bool
	eligibleDocs        []evaluatedCheckDocument
	docsByID            map[string]evaluatedCheckDocument
	activeSources       []VersionedEnvelope[DataSource]
	sourcesByTarget     map[SourceTargetRef][]DataSource
	payrollSourceRecs   map[SourceTargetRef]bool
	coverageByTargetDom map[targetDomainRollupKey]TargetCoverageSummary
	coverageTargets     []TargetCoverageSummary
	assessments         []EvidenceFieldAssessment
	assessmentBySlice   map[evidenceSliceKey]EvidenceFieldAssessment
	assessmentsByTarget map[EvidenceTargetRef][]EvidenceFieldAssessment
}

func (s *missingEvidenceState) scopeEnabled(sc EvidenceScope) bool {
	if len(s.scopeFilter) == 0 {
		return true
	}
	_, ok := s.scopeFilter[sc]
	return ok
}

func (s *missingEvidenceState) targetEnabled(ref EvidenceTargetRef) bool {
	if len(s.targetFilter) == 0 {
		return true
	}
	_, ok := s.targetFilter[ref]
	return ok
}

func isGapCoverageStatus(status EffectiveCoverageStatus) bool {
	switch status {
	case EffectiveCoverageNeverSynced,
		EffectiveCoverageStale,
		EffectiveCoverageIncompleteHistory,
		EffectiveCoveragePartialFailure,
		EffectiveCoverageUnavailable:
		return true
	default:
		return false
	}
}

func isLifeInsurancePolicyKind(kind InsurancePolicyKind) bool {
	return kind == InsurancePolicyTermLife || kind == InsurancePolicyPermLife
}

func isBeneficiaryBearingAccountKind(kind string) bool {
	return isRetirementOrHSAAccountKind(kind) || kind == "403b" || kind == "457b"
}

func dedupeSortedStrings(in ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, list := range in {
		for _, v := range list {
			if v == "" {
				continue
			}
			if _, dup := seen[v]; dup {
				continue
			}
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return slices.Clip(out)
}

func dedupeSortedProfiles(in ...[]ExtractionDocumentProfile) []ExtractionDocumentProfile {
	seen := make(map[ExtractionDocumentProfile]struct{})
	var out []ExtractionDocumentProfile
	for _, list := range in {
		for _, v := range list {
			if !v.IsValid() {
				continue
			}
			if _, dup := seen[v]; dup {
				continue
			}
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return slices.Clip(out)
}

func persistedEvidenceIDs(obs []EvidenceFieldObservation) []string {
	var out []string
	seen := make(map[string]struct{}, len(obs))
	for _, o := range obs {
		if o.ProjectedFromSource || o.EvidenceID == "" {
			continue
		}
		if _, dup := seen[o.EvidenceID]; dup {
			continue
		}
		seen[o.EvidenceID] = struct{}{}
		out = append(out, o.EvidenceID)
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return slices.Clip(out)
}

func observationDocumentRefIDs(obs []EvidenceFieldObservation) []string {
	var out []string
	seen := make(map[string]struct{}, len(obs))
	for _, o := range obs {
		if o.DocumentRefID == "" {
			continue
		}
		if _, dup := seen[o.DocumentRefID]; dup {
			continue
		}
		seen[o.DocumentRefID] = struct{}{}
		out = append(out, o.DocumentRefID)
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return slices.Clip(out)
}

func observationDataSourceIDs(obs []EvidenceFieldObservation) []string {
	var out []string
	seen := make(map[string]struct{}, len(obs))
	for _, o := range obs {
		if o.DataSourceID == "" {
			continue
		}
		if _, dup := seen[o.DataSourceID]; dup {
			continue
		}
		seen[o.DataSourceID] = struct{}{}
		out = append(out, o.DataSourceID)
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return slices.Clip(out)
}

// DiscoverMissingEvidence deterministically discovers missing, unverified,
// conflicting, drifted, and stale financial facts across up to 6 household
// planning scopes as of req.AsOf inside a single strictly read-only h.db.View
// snapshot. It performs zero filesystem or network I/O, gives zero weight to
// advisory modelConfidenceBps, and strictly omits DocumentRef.URI and
// AdvisorContact PII from every returned item and diagnostic.
func (h *Household) DiscoverMissingEvidence(ctx context.Context, req DiscoverMissingEvidenceRequest) (DiscoverMissingEvidenceResult, error) {
	var zero DiscoverMissingEvidenceResult
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (DiscoverMissingEvidenceResult, error) {
		return discoverMissingEvidenceTx(ctx, tx, canonReq)
	})
}

func discoverMissingEvidenceTx(ctx context.Context, tx household.Reader, req DiscoverMissingEvidenceRequest) (DiscoverMissingEvidenceResult, error) {
	var zero DiscoverMissingEvidenceResult
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}

	st, err := loadMissingEvidenceStateTx(ctx, tx, canonReq)
	if err != nil {
		return zero, err
	}

	collector := newMissingEvidenceCollector(st)

	// 1. Evaluate all requested household scopes deterministically.
	if st.scopeEnabled(EvidenceScopeEstateOwnership) {
		if err := collectEstateOwnershipGaps(st, collector); err != nil {
			return zero, err
		}
	}
	if st.scopeEnabled(EvidenceScopeInsuranceRisk) {
		if err := collectInsuranceRiskGaps(st, collector); err != nil {
			return zero, err
		}
	}
	if st.scopeEnabled(EvidenceScopeRealEstateDebt) {
		if err := collectRealEstateDebtGaps(st, collector); err != nil {
			return zero, err
		}
	}
	if st.scopeEnabled(EvidenceScopeRetirementTax) {
		if err := collectRetirementTaxGaps(st, collector); err != nil {
			return zero, err
		}
	}
	if st.scopeEnabled(EvidenceScopeCashIngestion) {
		if err := collectCashIngestionGaps(st, collector); err != nil {
			return zero, err
		}
	}
	if st.scopeEnabled(EvidenceScopePayrollIncome) {
		if err := collectPayrollIncomeGaps(st, collector); err != nil {
			return zero, err
		}
	}

	// 2. Compose assessEvidenceConflictsTx output for cross-cutting
	// unverified_extraction, unresolved conflicts, and DocumentRef.SHA256 drift.
	collectCrossCuttingEvidenceGaps(st, collector)

	items, summary, err := collector.finalize()
	if err != nil {
		return zero, err
	}
	return DiscoverMissingEvidenceResult{
		AsOf:     canonReq.AsOf,
		Complete: len(items) == 0,
		Summary:  summary,
		Items:    items,
	}, nil
}

func loadMissingEvidenceStateTx(ctx context.Context, tx household.Reader, req DiscoverMissingEvidenceRequest) (*missingEvidenceState, error) {
	endOfAsOfDay, err := endOfCivilUTCDay(req.AsOf)
	if err != nil {
		return nil, contractjson.At("asOf", err)
	}
	asOfYear, err := strconv.Atoi(req.AsOf[:4])
	if err != nil {
		return nil, contractjson.At("asOf", err)
	}

	var scopeFilter map[EvidenceScope]struct{}
	if len(req.Scopes) > 0 {
		scopeFilter = make(map[EvidenceScope]struct{}, len(req.Scopes))
		for _, sc := range req.Scopes {
			scopeFilter[sc] = struct{}{}
		}
	}
	var targetFilter map[EvidenceTargetRef]struct{}
	if len(req.TargetRefs) > 0 {
		targetFilter = make(map[EvidenceTargetRef]struct{}, len(req.TargetRefs))
		for _, ref := range req.TargetRefs {
			targetFilter[ref] = struct{}{}
		}
	}

	// Load C1 active HouseholdEntities.
	activeEntities, err := loadAuditHouseholdEntities(tx)
	if err != nil {
		return nil, err
	}
	activePersons := make([]HouseholdEntity, 0, len(activeEntities))
	for _, ent := range activeEntities {
		if ent.Kind == HouseholdEntityPerson {
			activePersons = append(activePersons, ent)
		}
	}
	slices.SortFunc(activePersons, func(a, b HouseholdEntity) int {
		return strings.Compare(a.ID, b.ID)
	})

	// Load C1 active EstateInstruments.
	activeInstruments, err := listActiveEstateInstrumentsTx(tx)
	if err != nil {
		return nil, err
	}
	instrumentsByID := make(map[string]VersionedEnvelope[EstateInstrument], len(activeInstruments))
	for _, env := range activeInstruments {
		instrumentsByID[env.Payload.ID] = env
	}

	// Load active native ownable assets (accounts, properties, grants, other assets, policies).
	nativeAssets, err := loadAuditNativeAssets(ctx, tx)
	if err != nil {
		return nil, err
	}

	// Load C1 active OwnershipEdges.
	edgeEnvs, err := listActiveOwnershipEdgesTx(tx)
	if err != nil {
		return nil, err
	}
	activeEdges := make(map[AssetRef]OwnershipEdge, len(edgeEnvs))
	for _, env := range edgeEnvs {
		activeEdges[env.Payload.AssetRef] = env.Payload
	}

	// Load Budget records for active LenderLoans and active income entries.
	budgetPlan, err := budget.Records(ctx, tx)
	if err != nil {
		return nil, err
	}
	activeLoans := make([]budget.LenderLoan, 0, len(budgetPlan.LenderLoans))
	loansByID := make(map[string]budget.LenderLoan, len(budgetPlan.LenderLoans))
	for _, loan := range budgetPlan.LenderLoans {
		if loan.Archived {
			continue
		}
		activeLoans = append(activeLoans, loan)
		loansByID[loan.ID] = loan
	}
	slices.SortFunc(activeLoans, func(a, b budget.LenderLoan) int {
		return strings.Compare(a.ID, b.ID)
	})
	hasActiveIncome := false
	for _, entry := range budgetPlan.Entries {
		if entry.Kind != "income" {
			continue
		}
		if entry.Frequency == "once" {
			if len(entry.Start) >= 4 && entry.Start[:4] == req.AsOf[:4] && entry.Start <= req.AsOf {
				hasActiveIncome = true
				break
			}
			continue
		}
		if entry.Start <= req.AsOf && (entry.End == "" || entry.End >= req.AsOf) {
			hasActiveIncome = true
			break
		}
	}

	// Load eligible C2 DocumentRefs as of req.AsOf (strictly never exposing URI).
	eligibleDocs, err := loadEligibleCheckDocuments(ctx, tx, req.AsOf, endOfAsOfDay)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(eligibleDocs, func(a, b evaluatedCheckDocument) int {
		return strings.Compare(a.doc.ID, b.doc.ID)
	})
	docsByID := make(map[string]evaluatedCheckDocument, len(eligibleDocs))
	for _, d := range eligibleDocs {
		docsByID[d.doc.ID] = d
	}

	// Load active A1 DataSources and build per-target index.
	activeSources, err := listActiveDataSourcesTx(tx)
	if err != nil {
		return nil, err
	}
	sourcesByTarget := make(map[SourceTargetRef][]DataSource)
	for _, env := range activeSources {
		ds := env.Payload
		for _, b := range ds.Bindings {
			sourcesByTarget[b.TargetRef] = append(sourcesByTarget[b.TargetRef], ds)
		}
	}

	// Check posted/pending A1 payroll SourceRecords as of req.AsOf to identify
	// person entities with payroll ingestion records.
	activeSourceRecs, err := listSourceRecordsAsOfTx(tx, req.AsOf)
	if err != nil {
		return nil, err
	}
	payrollSourceRecs := make(map[SourceTargetRef]bool)
	for _, env := range activeSourceRecs {
		sr := env.Payload
		if sr.Domain == DataSourceDomainPayroll && !sr.TargetRef.IsEmpty() {
			payrollSourceRecs[sr.TargetRef] = true
		}
	}

	// Compose A1 assessSourceCoverageTx read-only (no unbound targets scan needed).
	includeUnbound := false
	covRes, err := assessSourceCoverageTx(ctx, tx, AssessSourceCoverageRequest{
		AsOf:                  req.AsOf,
		IncludeUnboundTargets: &includeUnbound,
	})
	if err != nil {
		return nil, err
	}
	coverageByTargetDom := make(map[targetDomainRollupKey]TargetCoverageSummary, len(covRes.Targets))
	for _, t := range covRes.Targets {
		coverageByTargetDom[targetDomainRollupKey{targetRef: t.TargetRef, domain: t.Domain}] = t
	}

	// Compose C11 assessEvidenceConflictsTx read-only across all active evidence
	// and A1 SourceRecord.FieldProvenance projections as of req.AsOf.
	includeSources := true
	conflictRes, err := assessEvidenceConflictsTx(tx, AssessEvidenceConflictsRequest{
		AsOf:                 req.AsOf,
		IncludeSourceRecords: &includeSources,
	})
	if err != nil {
		return nil, err
	}
	assessmentBySlice := make(map[evidenceSliceKey]EvidenceFieldAssessment, len(conflictRes.Fields))
	assessmentsByTarget := make(map[EvidenceTargetRef][]EvidenceFieldAssessment)
	for _, field := range conflictRes.Fields {
		key := evidenceSliceKey{targetRef: field.TargetRef, fieldPath: field.FieldPath}
		assessmentBySlice[key] = field
		assessmentsByTarget[field.TargetRef] = append(assessmentsByTarget[field.TargetRef], field)
	}

	return &missingEvidenceState{
		asOf:                req.AsOf,
		priorTaxYear:        asOfYear - 1,
		scopeFilter:         scopeFilter,
		targetFilter:        targetFilter,
		activeEntities:      activeEntities,
		activePersons:       activePersons,
		activeInstruments:   activeInstruments,
		instrumentsByID:     instrumentsByID,
		nativeAssets:        nativeAssets,
		activeEdges:         activeEdges,
		activeLoans:         activeLoans,
		loansByID:           loansByID,
		hasActiveIncome:     hasActiveIncome,
		eligibleDocs:        eligibleDocs,
		docsByID:            docsByID,
		activeSources:       activeSources,
		sourcesByTarget:     sourcesByTarget,
		payrollSourceRecs:   payrollSourceRecs,
		coverageByTargetDom: coverageByTargetDom,
		coverageTargets:     covRes.Targets,
		assessments:         conflictRes.Fields,
		assessmentBySlice:   assessmentBySlice,
		assessmentsByTarget: assessmentsByTarget,
	}, nil
}

// missingEvidenceCollector deduplicates and filters findings before final
// canonical sorting and summary aggregation.
type missingEvidenceCollector struct {
	st    *missingEvidenceState
	byKey map[missingEvidenceItemKey]MissingEvidenceItem
}

func newMissingEvidenceCollector(st *missingEvidenceState) *missingEvidenceCollector {
	return &missingEvidenceCollector{
		st:    st,
		byKey: make(map[missingEvidenceItemKey]MissingEvidenceItem),
	}
}

func (c *missingEvidenceCollector) add(item MissingEvidenceItem) {
	if !c.st.scopeEnabled(item.Scope) || !c.st.targetEnabled(item.TargetRef) {
		return
	}
	item.AffectedCalculations = dedupeSortedStrings(item.AffectedCalculations)
	if item.AffectedCalculations == nil {
		item.AffectedCalculations = []string{}
	}
	item.CandidateProfiles = dedupeSortedProfiles(item.CandidateProfiles)
	item.CandidateDocumentRefIDs = dedupeSortedStrings(item.CandidateDocumentRefIDs)
	item.CandidateDataSourceIDs = dedupeSortedStrings(item.CandidateDataSourceIDs)
	item.ExistingEvidenceIDs = dedupeSortedStrings(item.ExistingEvidenceIDs)

	key := missingEvidenceItemKey{
		code:      item.Code,
		scope:     item.Scope,
		targetRef: item.TargetRef,
		fieldPath: item.FieldPath,
	}
	if prev, exists := c.byKey[key]; exists {
		if item.Priority.Rank() < prev.Priority.Rank() {
			prev.Priority = item.Priority
		}
		prev.AffectedCalculations = dedupeSortedStrings(prev.AffectedCalculations, item.AffectedCalculations)
		prev.CandidateProfiles = dedupeSortedProfiles(prev.CandidateProfiles, item.CandidateProfiles)
		prev.CandidateDocumentRefIDs = dedupeSortedStrings(prev.CandidateDocumentRefIDs, item.CandidateDocumentRefIDs)
		prev.CandidateDataSourceIDs = dedupeSortedStrings(prev.CandidateDataSourceIDs, item.CandidateDataSourceIDs)
		prev.ExistingEvidenceIDs = dedupeSortedStrings(prev.ExistingEvidenceIDs, item.ExistingEvidenceIDs)
		prev.RequiresVerification = prev.RequiresVerification || item.RequiresVerification
		prev.RequiresHumanApproval = prev.RequiresHumanApproval || item.RequiresHumanApproval
		c.byKey[key] = prev
		return
	}
	c.byKey[key] = item
}

func (c *missingEvidenceCollector) finalize() ([]MissingEvidenceItem, MissingEvidenceSummary, error) {
	items := make([]MissingEvidenceItem, 0, len(c.byKey))
	for _, item := range c.byKey {
		if err := item.Validate(); err != nil {
			return nil, MissingEvidenceSummary{}, fmt.Errorf("discover missing evidence produced invalid item (%s %s %s): %w", item.TargetRef, item.FieldPath, item.Code, err)
		}
		items = append(items, item)
	}
	SortMissingEvidenceItems(items)

	var summary MissingEvidenceSummary
	summary.TotalItems = len(items)
	for _, item := range items {
		switch item.Code {
		case MissingEvidenceCodeMissing:
			summary.MissingCount++
		case MissingEvidenceCodeUnverifiedReview:
			summary.UnverifiedCount++
		case MissingEvidenceCodeConflictingResolve:
			summary.ConflictingCount++
		case MissingEvidenceCodeStaleSourceCoverage, MissingEvidenceCodeDocumentChanged:
			summary.StaleCount++
		}
		if item.RequiresHumanApproval {
			summary.HumanApprovalRequiredCount++
		}
	}
	return items, summary, nil
}

// --- Evidence lookup helpers ---

// fieldStatus describes whether a required (targetRef, fieldPath) slice (or
// optional child prefix for array/object fields) is verified, already handled
// by cross-cutting unverified/conflicting/drift reporting, or still missing.
type requiredFieldEval struct {
	satisfied          bool
	handledCrossCut    bool
	currentState       EffectiveEvidenceState
	existingEvidenceID []string
	extraDocIDs        []string
	extraSourceIDs     []string
}

func (s *missingEvidenceState) evalRequiredField(targetRef EvidenceTargetRef, fieldPath string, allowChildPrefix bool) requiredFieldEval {
	if a, ok := s.assessmentBySlice[evidenceSliceKey{targetRef: targetRef, fieldPath: fieldPath}]; ok {
		return evalAssessmentForRequiredField(a)
	}
	if !allowChildPrefix {
		return requiredFieldEval{currentState: EffectiveEvidenceMissing}
	}

	prefix := fieldPath + "/"
	var (
		hasVerified    bool
		hasCrossCut    bool
		hasNonVerified bool
		fallbackState  = EffectiveEvidenceMissing
		evIDs          []string
		docIDs         []string
		sourceIDs      []string
	)
	for _, a := range s.assessmentsByTarget[targetRef] {
		if !strings.HasPrefix(a.FieldPath, prefix) {
			continue
		}
		ev := evalAssessmentForRequiredField(a)
		if ev.satisfied {
			hasVerified = true
		}
		if ev.handledCrossCut {
			hasCrossCut = true
		}
		if !ev.satisfied && !ev.handledCrossCut {
			hasNonVerified = true
			if fallbackState == EffectiveEvidenceMissing && ev.currentState != "" {
				fallbackState = ev.currentState
			}
			evIDs = append(evIDs, ev.existingEvidenceID...)
			docIDs = append(docIDs, ev.extraDocIDs...)
			sourceIDs = append(sourceIDs, ev.extraSourceIDs...)
		}
	}
	if hasVerified {
		return requiredFieldEval{satisfied: true}
	}
	if hasCrossCut {
		return requiredFieldEval{handledCrossCut: true}
	}
	if hasNonVerified {
		return requiredFieldEval{
			currentState:       fallbackState,
			existingEvidenceID: dedupeSortedStrings(evIDs),
			extraDocIDs:        dedupeSortedStrings(docIDs),
			extraSourceIDs:     dedupeSortedStrings(sourceIDs),
		}
	}
	return requiredFieldEval{currentState: EffectiveEvidenceMissing}
}

func evalAssessmentForRequiredField(a EvidenceFieldAssessment) requiredFieldEval {
	switch a.EffectiveState {
	case EffectiveEvidenceAuthoritativeObserved, EffectiveEvidenceManualAttested:
		// Verified (if drifted, cross-cutting emits source_document_changed rather
		// than missing_evidence).
		return requiredFieldEval{
			satisfied:       !a.DocumentDigestDrift,
			handledCrossCut: a.DocumentDigestDrift,
			currentState:    a.EffectiveState,
		}
	case EffectiveEvidenceUnverifiedExtraction, EffectiveEvidenceConflicting:
		// Cross-cutting emits unverified_extraction_requires_review or
		// conflicting_evidence_requires_resolution for this exact slice.
		return requiredFieldEval{
			handledCrossCut: true,
			currentState:    a.EffectiveState,
		}
	default:
		// inferred, estimated, or missing: verified evidence is still required.
		return requiredFieldEval{
			satisfied:          false,
			handledCrossCut:    false,
			currentState:       a.EffectiveState,
			existingEvidenceID: persistedEvidenceIDs(a.Observations),
			extraDocIDs:        observationDocumentRefIDs(a.Observations),
			extraSourceIDs:     observationDataSourceIDs(a.Observations),
		}
	}
}

func (s *missingEvidenceState) targetDataSourceIDs(targetRef EvidenceTargetRef, domains ...DataSourceDomain) []string {
	srcTarget, ok := SourceTargetFromEvidenceTarget(targetRef)
	if !ok {
		return nil
	}
	sources := s.sourcesByTarget[srcTarget]
	if len(sources) == 0 {
		return nil
	}
	var ids []string
	for _, ds := range sources {
		if len(domains) == 0 {
			ids = append(ids, ds.ID)
			continue
		}
		for _, b := range ds.Bindings {
			if b.TargetRef != srcTarget {
				continue
			}
			for _, d := range domains {
				if slices.Contains(b.SupportedDomains, d) {
					ids = append(ids, ds.ID)
					break
				}
			}
		}
	}
	return dedupeSortedStrings(ids)
}

func (s *missingEvidenceState) docsForAssetRef(assetRef AssetRef, kinds ...DocumentKind) ([]string, bool) {
	var ids []string
	hasVerified := false
	for _, entry := range s.eligibleDocs {
		if !slices.Contains(entry.doc.LinkedRefs, assetRef) {
			continue
		}
		if len(kinds) > 0 && !slices.Contains(kinds, entry.doc.Kind) {
			continue
		}
		ids = append(ids, entry.doc.ID)
		if !entry.expired && entry.verified {
			hasVerified = true
		}
	}
	return dedupeSortedStrings(ids), hasVerified
}

func (s *missingEvidenceState) docsForInstrument(instEnv VersionedEnvelope[EstateInstrument]) ([]string, bool) {
	inst := instEnv.Payload
	var wantKind DocumentKind
	var wantPOAType POAType
	switch inst.Kind {
	case EstateInstrumentRevocableTrust, EstateInstrumentIrrevocableTrust:
		wantKind = DocumentKindTrust
	case EstateInstrumentWill:
		wantKind = DocumentKindWill
	case EstateInstrumentFinPOA:
		wantKind = DocumentKindPOA
		wantPOAType = POATypeFinancial
	case EstateInstrumentMedPOA:
		wantKind = DocumentKindPOA
		wantPOAType = POATypeMedical
	}

	var ids []string
	hasVerified := false
	for _, entry := range s.eligibleDocs {
		if entry.doc.Kind != wantKind {
			continue
		}
		if wantKind == DocumentKindPOA && entry.doc.POAType != wantPOAType {
			continue
		}
		matched := instEnv.SourceDocID != "" && entry.doc.ID == instEnv.SourceDocID
		if !matched {
			for _, subj := range inst.SubjectRefs {
				if slices.Contains(entry.doc.LinkedRefs, subj) {
					matched = true
					break
				}
			}
		}
		if !matched {
			continue
		}
		ids = append(ids, entry.doc.ID)
		if !entry.expired && entry.verified {
			hasVerified = true
		}
	}
	return dedupeSortedStrings(ids), hasVerified
}

func (s *missingEvidenceState) docsForTaxYear(taxYear int) []string {
	var ids []string
	for _, entry := range s.eligibleDocs {
		switch entry.doc.Kind {
		case DocumentKind1040, DocumentKindW2, DocumentKindK1, DocumentKind1099:
		default:
			continue
		}
		if entry.doc.TaxYear != 0 && entry.doc.TaxYear != taxYear {
			continue
		}
		ids = append(ids, entry.doc.ID)
	}
	return dedupeSortedStrings(ids)
}

func (s *missingEvidenceState) docIDsFromTargetAssessments(targetRef EvidenceTargetRef) []string {
	var ids []string
	for _, a := range s.assessmentsByTarget[targetRef] {
		ids = append(ids, observationDocumentRefIDs(a.Observations)...)
	}
	return dedupeSortedStrings(ids)
}

// --- Scope 1: estate_ownership ---

func instrumentCandidateProfiles(kind EstateInstrumentKind) []ExtractionDocumentProfile {
	switch kind {
	case EstateInstrumentRevocableTrust, EstateInstrumentIrrevocableTrust:
		return []ExtractionDocumentProfile{ExtractionProfileTrust}
	case EstateInstrumentWill:
		return []ExtractionDocumentProfile{ExtractionProfileWill}
	default:
		return nil
	}
}

func ownableAssetCandidateProfiles(kind AssetRefKind) []ExtractionDocumentProfile {
	switch kind {
	case AssetRefProperty:
		return []ExtractionDocumentProfile{ExtractionProfilePropertyDeed, ExtractionProfileTrust}
	case AssetRefAccount:
		return []ExtractionDocumentProfile{ExtractionProfileBrokerageStatement, ExtractionProfileTrust}
	case AssetRefPolicy:
		return []ExtractionDocumentProfile{ExtractionProfileInsurancePolicy, ExtractionProfileTrust}
	default:
		return []ExtractionDocumentProfile{ExtractionProfileTrust}
	}
}

func collectEstateOwnershipGaps(st *missingEvidenceState, out *missingEvidenceCollector) error {
	// 1a. Active EstateInstruments: verified DocumentRef, /effectiveDate,
	// /trusteeEntityIds (trusts), /executorEntityIds (wills).
	for _, instEnv := range st.activeInstruments {
		inst := instEnv.Payload
		targetRef, err := FormatEvidenceTargetRef(EvidenceTargetInstrument, inst.ID)
		if err != nil {
			return err
		}
		profiles := instrumentCandidateProfiles(inst.Kind)
		docIDs, hasVerifiedDoc := st.docsForInstrument(instEnv)
		allCandidateDocIDs := dedupeSortedStrings(docIDs, st.docIDsFromTargetAssessments(targetRef))

		// Verified DocumentRef check.
		if !hasVerifiedDoc {
			ev := st.evalRequiredField(targetRef, "/documentRefId", false)
			if !ev.satisfied && !ev.handledCrossCut {
				out.add(MissingEvidenceItem{
					Code:                    MissingEvidenceCodeMissing,
					Priority:                MissingEvidencePriorityHigh,
					Scope:                   EvidenceScopeEstateOwnership,
					TargetRef:               targetRef,
					FieldPath:               "/documentRefId",
					CurrentState:            ev.currentState,
					FactDescription:         fmt.Sprintf("Verified executed source document reference for estate instrument %s (%s)", inst.ID, inst.Kind),
					WhyRequired:             "Executed legal instruments require a verified source document reference for document compliance and ownership audits",
					AffectedCalculations:    missingEvidenceCalcsEstateOwnership,
					CandidateProfiles:       profiles,
					CandidateDocumentRefIDs: dedupeSortedStrings(allCandidateDocIDs, ev.extraDocIDs),
					ExistingEvidenceIDs:     ev.existingEvidenceID,
					RequiresVerification:    true,
					RequiresHumanApproval:   true,
					SuggestedAction:         "Link and verify an executed DocumentRef for this estate instrument or verify /documentRefId evidence",
				})
			}
		}

		// Verified /effectiveDate check.
		evDate := st.evalRequiredField(targetRef, "/effectiveDate", false)
		if !evDate.satisfied && !evDate.handledCrossCut {
			out.add(MissingEvidenceItem{
				Code:                    MissingEvidenceCodeMissing,
				Priority:                MissingEvidencePriorityHigh,
				Scope:                   EvidenceScopeEstateOwnership,
				TargetRef:               targetRef,
				FieldPath:               "/effectiveDate",
				CurrentState:            evDate.currentState,
				FactDescription:         fmt.Sprintf("Verified execution effectiveDate for estate instrument %s (%s)", inst.ID, inst.Kind),
				WhyRequired:             "Instrument execution date establishes governing legal precedence for estate and document checks",
				AffectedCalculations:    missingEvidenceCalcsEstateOwnership,
				CandidateProfiles:       profiles,
				CandidateDocumentRefIDs: dedupeSortedStrings(allCandidateDocIDs, evDate.extraDocIDs),
				ExistingEvidenceIDs:     evDate.existingEvidenceID,
				RequiresVerification:    true,
				RequiresHumanApproval:   true,
				SuggestedAction:         "Extract and verify /effectiveDate from the executed estate instrument",
			})
		}

		// Verified /trusteeEntityIds for trust instruments.
		if inst.Kind.IsTrust() {
			evTrustees := st.evalRequiredField(targetRef, "/trusteeEntityIds", true)
			if !evTrustees.satisfied && !evTrustees.handledCrossCut {
				out.add(MissingEvidenceItem{
					Code:                    MissingEvidenceCodeMissing,
					Priority:                MissingEvidencePriorityHigh,
					Scope:                   EvidenceScopeEstateOwnership,
					TargetRef:               targetRef,
					FieldPath:               "/trusteeEntityIds",
					CurrentState:            evTrustees.currentState,
					FactDescription:         fmt.Sprintf("Verified trustee entity appointments for trust instrument %s", inst.ID),
					WhyRequired:             "Verified trustee appointments establish fiduciary authority over trust-titled assets",
					AffectedCalculations:    missingEvidenceCalcsEstateOwnership,
					CandidateProfiles:       profiles,
					CandidateDocumentRefIDs: dedupeSortedStrings(allCandidateDocIDs, evTrustees.extraDocIDs),
					ExistingEvidenceIDs:     evTrustees.existingEvidenceID,
					RequiresVerification:    true,
					RequiresHumanApproval:   true,
					SuggestedAction:         "Extract and verify /trusteeEntityIds from the executed trust document with human approval",
				})
			}
		}

		// Verified /executorEntityIds for will instruments.
		if inst.Kind == EstateInstrumentWill {
			evExecutors := st.evalRequiredField(targetRef, "/executorEntityIds", true)
			if !evExecutors.satisfied && !evExecutors.handledCrossCut {
				out.add(MissingEvidenceItem{
					Code:                    MissingEvidenceCodeMissing,
					Priority:                MissingEvidencePriorityHigh,
					Scope:                   EvidenceScopeEstateOwnership,
					TargetRef:               targetRef,
					FieldPath:               "/executorEntityIds",
					CurrentState:            evExecutors.currentState,
					FactDescription:         fmt.Sprintf("Verified executor entity appointments for will instrument %s", inst.ID),
					WhyRequired:             "Verified executor appointments establish probate administration authority under the will",
					AffectedCalculations:    missingEvidenceCalcsEstateOwnership,
					CandidateProfiles:       profiles,
					CandidateDocumentRefIDs: dedupeSortedStrings(allCandidateDocIDs, evExecutors.extraDocIDs),
					ExistingEvidenceIDs:     evExecutors.existingEvidenceID,
					RequiresVerification:    true,
					RequiresHumanApproval:   true,
					SuggestedAction:         "Extract and verify /executorEntityIds from the executed will with human approval",
				})
			}
		}
	}

	// 1b. Active ownable assets: missing OwnershipEdge and missing beneficiary
	// evidence on retirement/HSA accounts and life insurance policies.
	assetRefs := make([]AssetRef, 0,
		len(st.nativeAssets.accounts)+
			len(st.nativeAssets.properties)+
			len(st.nativeAssets.grants)+
			len(st.nativeAssets.otherAssets)+
			len(st.nativeAssets.policies),
	)
	for ref := range st.nativeAssets.accounts {
		assetRefs = append(assetRefs, ref)
	}
	for ref := range st.nativeAssets.properties {
		assetRefs = append(assetRefs, ref)
	}
	for ref := range st.nativeAssets.grants {
		assetRefs = append(assetRefs, ref)
	}
	for ref := range st.nativeAssets.otherAssets {
		assetRefs = append(assetRefs, ref)
	}
	for ref := range st.nativeAssets.policies {
		assetRefs = append(assetRefs, ref)
	}
	SortAssetRefs(assetRefs)

	for _, assetRef := range assetRefs {
		targetRef, err := EvidenceTargetFromAssetRef(assetRef)
		if err != nil {
			return err
		}
		edge, hasEdge := st.activeEdges[assetRef]
		assetDocIDs, _ := st.docsForAssetRef(assetRef)
		allDocIDs := dedupeSortedStrings(assetDocIDs, st.docIDsFromTargetAssessments(targetRef))
		profiles := ownableAssetCandidateProfiles(assetRef.Kind())

		if !hasEdge {
			evEdge := st.evalRequiredField(targetRef, "/ownershipEdge", false)
			if !evEdge.satisfied && !evEdge.handledCrossCut {
				out.add(MissingEvidenceItem{
					Code:                    MissingEvidenceCodeMissing,
					Priority:                MissingEvidencePriorityHigh,
					Scope:                   EvidenceScopeEstateOwnership,
					TargetRef:               targetRef,
					FieldPath:               "/ownershipEdge",
					CurrentState:            evEdge.currentState,
					FactDescription:         fmt.Sprintf("Ownership titling and funding edge for active asset %s", assetRef),
					WhyRequired:             "Every active ownable asset requires an OwnershipEdge so ownership and probate audits can verify legal titling",
					AffectedCalculations:    missingEvidenceCalcsEstateOwnership,
					CandidateProfiles:       profiles,
					CandidateDocumentRefIDs: dedupeSortedStrings(allDocIDs, evEdge.extraDocIDs),
					CandidateDataSourceIDs:  dedupeSortedStrings(st.targetDataSourceIDs(targetRef), evEdge.extraSourceIDs),
					ExistingEvidenceIDs:     evEdge.existingEvidenceID,
					RequiresVerification:    true,
					RequiresHumanApproval:   true,
					SuggestedAction:         "Record a verified OwnershipEdge for this asset via save-ownership-edge or stage a C6 proposal",
				})
			}
		}

		// Beneficiary evidence on retirement/HSA accounts and life insurance policies.
		needsBeneficiary := false
		var benefProfiles []ExtractionDocumentProfile
		switch assetRef.Kind() {
		case AssetRefAccount:
			if acct, ok := st.nativeAssets.accounts[assetRef]; ok && isBeneficiaryBearingAccountKind(acct.Kind) {
				needsBeneficiary = true
				benefProfiles = []ExtractionDocumentProfile{ExtractionProfileBrokerageStatement}
			}
		case AssetRefPolicy:
			if pol, ok := st.nativeAssets.policies[assetRef]; ok && isLifeInsurancePolicyKind(pol.Kind) {
				needsBeneficiary = true
				benefProfiles = []ExtractionDocumentProfile{ExtractionProfileInsurancePolicy}
				allDocIDs = dedupeSortedStrings(allDocIDs, st.policyCandidateDocIDs(pol, assetRef))
			}
		}
		if !needsBeneficiary {
			continue
		}

		edgeHasVerifiedBeneficiaries := hasEdge &&
			edge.VerifiedAsOf != "" &&
			edge.VerifiedAsOf <= st.asOf &&
			edge.Beneficiaries.EffectiveApplicability() == BeneficiaryApplicabilityDesignated &&
			len(edge.Beneficiaries.Primary) > 0

		if edgeHasVerifiedBeneficiaries {
			continue
		}

		evBenef := st.evalBeneficiaryEvidence(assetRef, targetRef)
		if !evBenef.satisfied && !evBenef.handledCrossCut {
			out.add(MissingEvidenceItem{
				Code:                    MissingEvidenceCodeMissing,
				Priority:                MissingEvidencePriorityHigh,
				Scope:                   EvidenceScopeEstateOwnership,
				TargetRef:               targetRef,
				FieldPath:               "/beneficiaries",
				CurrentState:            evBenef.currentState,
				FactDescription:         fmt.Sprintf("Verified beneficiary designation evidence for %s", assetRef),
				WhyRequired:             "Retirement accounts and life insurance policies pass by beneficiary designation and require verified beneficiary evidence",
				AffectedCalculations:    missingEvidenceCalcsEstateOwnership,
				CandidateProfiles:       benefProfiles,
				CandidateDocumentRefIDs: dedupeSortedStrings(allDocIDs, evBenef.extraDocIDs),
				CandidateDataSourceIDs:  dedupeSortedStrings(st.targetDataSourceIDs(targetRef), evBenef.extraSourceIDs),
				ExistingEvidenceIDs:     evBenef.existingEvidenceID,
				RequiresVerification:    true,
				RequiresHumanApproval:   true,
				SuggestedAction:         "Verify beneficiary designations on the OwnershipEdge or record verified /beneficiaries evidence with human approval",
			})
		}
	}

	return nil
}

func (s *missingEvidenceState) evalBeneficiaryEvidence(assetRef AssetRef, targetRef EvidenceTargetRef) requiredFieldEval {
	targets := []EvidenceTargetRef{targetRef}
	if ownTarget, err := FormatEvidenceTargetRef(EvidenceTargetOwnership, string(assetRef)); err == nil {
		targets = append(targets, ownTarget)
	}
	paths := []string{"/beneficiaries", "/primaryBeneficiaries"}

	var (
		hasCrossCut   bool
		fallbackState = EffectiveEvidenceMissing
		evIDs         []string
		docIDs        []string
		sourceIDs     []string
	)
	for _, t := range targets {
		for _, fp := range paths {
			ev := s.evalRequiredField(t, fp, true)
			if ev.satisfied {
				return requiredFieldEval{satisfied: true}
			}
			if ev.handledCrossCut {
				hasCrossCut = true
			}
			if fallbackState == EffectiveEvidenceMissing && ev.currentState != "" && ev.currentState != EffectiveEvidenceMissing {
				fallbackState = ev.currentState
			}
			evIDs = append(evIDs, ev.existingEvidenceID...)
			docIDs = append(docIDs, ev.extraDocIDs...)
			sourceIDs = append(sourceIDs, ev.extraSourceIDs...)
		}
	}
	if hasCrossCut {
		return requiredFieldEval{handledCrossCut: true}
	}
	return requiredFieldEval{
		currentState:       fallbackState,
		existingEvidenceID: dedupeSortedStrings(evIDs),
		extraDocIDs:        dedupeSortedStrings(docIDs),
		extraSourceIDs:     dedupeSortedStrings(sourceIDs),
	}
}

// --- Scope 2: insurance_risk ---

func (s *missingEvidenceState) policyCandidateDocIDs(pol InsurancePolicy, assetRef AssetRef) []string {
	linkedIDs, _ := s.docsForAssetRef(assetRef, DocumentKindPolicyDec)
	var explicitIDs []string
	for _, docID := range pol.DocumentRefIDs {
		if _, ok := s.docsByID[docID]; ok {
			explicitIDs = append(explicitIDs, docID)
		}
	}
	return dedupeSortedStrings(linkedIDs, explicitIDs)
}

func collectInsuranceRiskGaps(st *missingEvidenceState, out *missingEvidenceCollector) error {
	policyRefs := make([]AssetRef, 0, len(st.nativeAssets.policies))
	for ref := range st.nativeAssets.policies {
		policyRefs = append(policyRefs, ref)
	}
	SortAssetRefs(policyRefs)

	requiredFields := []struct {
		path        string
		priority    MissingEvidencePriority
		description string
		why         string
	}{
		{
			path:        "/coverageAmount",
			priority:    MissingEvidencePriorityHigh,
			description: "Verified policy coverageAmount for insurance policy %s",
			why:         "Coverage amount directly governs household risk protection and liability coverage adequacy",
		},
		{
			path:        "/annualPremium",
			priority:    MissingEvidencePriorityMedium,
			description: "Verified policy annualPremium for insurance policy %s",
			why:         "Annual premium governs recurring insurance cash outlays and mandate risk-efficiency checks",
		},
		{
			path:        "/expiresOn",
			priority:    MissingEvidencePriorityHigh,
			description: "Verified policy expiration/renewal date (/expiresOn) for insurance policy %s",
			why:         "Policy expiration date identifies upcoming coverage lapse risk and renewal deadlines",
		},
	}

	profiles := []ExtractionDocumentProfile{ExtractionProfileInsurancePolicy}

	for _, assetRef := range policyRefs {
		pol := st.nativeAssets.policies[assetRef]
		targetRef, err := EvidenceTargetFromAssetRef(assetRef)
		if err != nil {
			return err
		}
		candidateDocIDs := dedupeSortedStrings(
			st.policyCandidateDocIDs(pol, assetRef),
			st.docIDsFromTargetAssessments(targetRef),
		)

		for _, reqField := range requiredFields {
			ev := st.evalRequiredField(targetRef, reqField.path, false)
			if ev.satisfied || ev.handledCrossCut {
				continue
			}
			out.add(MissingEvidenceItem{
				Code:                    MissingEvidenceCodeMissing,
				Priority:                reqField.priority,
				Scope:                   EvidenceScopeInsuranceRisk,
				TargetRef:               targetRef,
				FieldPath:               reqField.path,
				CurrentState:            ev.currentState,
				FactDescription:         fmt.Sprintf(reqField.description, pol.ID),
				WhyRequired:             reqField.why,
				AffectedCalculations:    missingEvidenceCalcsInsuranceRisk,
				CandidateProfiles:       profiles,
				CandidateDocumentRefIDs: dedupeSortedStrings(candidateDocIDs, ev.extraDocIDs),
				ExistingEvidenceIDs:     ev.existingEvidenceID,
				RequiresVerification:    true,
				RequiresHumanApproval:   true,
				SuggestedAction:         fmt.Sprintf("Extract and verify %s from the policy declarations page with human approval", reqField.path),
			})
		}
	}

	return nil
}

// --- Scope 3: real_estate_debt ---

func collectRealEstateDebtGaps(st *missingEvidenceState, out *missingEvidenceCollector) error {
	// 3a. Active RealEstateProperties: verified /purchasePrice, /currentValue, deed evidence.
	propRefs := make([]AssetRef, 0, len(st.nativeAssets.properties))
	for ref := range st.nativeAssets.properties {
		propRefs = append(propRefs, ref)
	}
	SortAssetRefs(propRefs)

	propProfiles := []ExtractionDocumentProfile{ExtractionProfilePropertyDeed}

	for _, assetRef := range propRefs {
		prop := st.nativeAssets.properties[assetRef]
		targetRef, err := EvidenceTargetFromAssetRef(assetRef)
		if err != nil {
			return err
		}
		deedDocIDs, hasVerifiedDeed := st.docsForAssetRef(assetRef, DocumentKindDeed)
		linkedDocIDs, _ := st.docsForAssetRef(assetRef, DocumentKindDeed, DocumentKindStatement, DocumentKindCapitalImprovement)
		allPropDocIDs := dedupeSortedStrings(linkedDocIDs, st.docIDsFromTargetAssessments(targetRef))
		propSourceIDs := st.targetDataSourceIDs(targetRef)

		// /purchasePrice
		evPrice := st.evalRequiredField(targetRef, "/purchasePrice", false)
		if !evPrice.satisfied && !evPrice.handledCrossCut {
			out.add(MissingEvidenceItem{
				Code:                    MissingEvidenceCodeMissing,
				Priority:                MissingEvidencePriorityHigh,
				Scope:                   EvidenceScopeRealEstateDebt,
				TargetRef:               targetRef,
				FieldPath:               "/purchasePrice",
				CurrentState:            evPrice.currentState,
				FactDescription:         fmt.Sprintf("Verified acquisition purchasePrice for real estate property %s", prop.ID),
				WhyRequired:             "Verified purchase price establishes cost basis and capital-gain accuracy in real estate projections",
				AffectedCalculations:    missingEvidenceCalcsRealEstateDebt,
				CandidateProfiles:       propProfiles,
				CandidateDocumentRefIDs: dedupeSortedStrings(allPropDocIDs, evPrice.extraDocIDs),
				CandidateDataSourceIDs:  dedupeSortedStrings(propSourceIDs, evPrice.extraSourceIDs),
				ExistingEvidenceIDs:     evPrice.existingEvidenceID,
				RequiresVerification:    true,
				RequiresHumanApproval:   false,
				SuggestedAction:         "Extract and verify /purchasePrice from the recorded property deed or closing statement",
			})
		}

		// /currentValue
		evVal := st.evalRequiredField(targetRef, "/currentValue", false)
		if !evVal.satisfied && !evVal.handledCrossCut {
			out.add(MissingEvidenceItem{
				Code:                    MissingEvidenceCodeMissing,
				Priority:                MissingEvidencePriorityMedium,
				Scope:                   EvidenceScopeRealEstateDebt,
				TargetRef:               targetRef,
				FieldPath:               "/currentValue",
				CurrentState:            evVal.currentState,
				FactDescription:         fmt.Sprintf("Verified current market valuation (/currentValue) for real estate property %s", prop.ID),
				WhyRequired:             "Current property valuation governs net worth bridge, LTV/PMI thresholds, and property summary metrics",
				AffectedCalculations:    missingEvidenceCalcsRealEstateDebt,
				CandidateProfiles:       propProfiles,
				CandidateDocumentRefIDs: dedupeSortedStrings(allPropDocIDs, evVal.extraDocIDs),
				CandidateDataSourceIDs:  dedupeSortedStrings(propSourceIDs, evVal.extraSourceIDs),
				ExistingEvidenceIDs:     evVal.existingEvidenceID,
				RequiresVerification:    true,
				RequiresHumanApproval:   false,
				SuggestedAction:         "Record and verify /currentValue from a current appraisal, tax assessment, or market valuation source",
			})
		}

		// Deed evidence
		if !hasVerifiedDeed {
			evDeed := st.evalRequiredField(targetRef, "/deedDocumentRefId", false)
			evDeedAlt := st.evalRequiredField(targetRef, "/deed", false)
			if !evDeed.satisfied && !evDeedAlt.satisfied && !evDeed.handledCrossCut && !evDeedAlt.handledCrossCut {
				state := evDeed.currentState
				if state == EffectiveEvidenceMissing && evDeedAlt.currentState != "" {
					state = evDeedAlt.currentState
				}
				out.add(MissingEvidenceItem{
					Code:                    MissingEvidenceCodeMissing,
					Priority:                MissingEvidencePriorityHigh,
					Scope:                   EvidenceScopeRealEstateDebt,
					TargetRef:               targetRef,
					FieldPath:               "/deedDocumentRefId",
					CurrentState:            state,
					FactDescription:         fmt.Sprintf("Verified recorded property deed evidence for real estate property %s", prop.ID),
					WhyRequired:             "Recorded deed evidence establishes legal property ownership, purchase terms, and title provenance",
					AffectedCalculations:    missingEvidenceCalcsRealEstateDebt,
					CandidateProfiles:       propProfiles,
					CandidateDocumentRefIDs: dedupeSortedStrings(deedDocIDs, evDeed.extraDocIDs, evDeedAlt.extraDocIDs),
					ExistingEvidenceIDs:     dedupeSortedStrings(evDeed.existingEvidenceID, evDeedAlt.existingEvidenceID),
					RequiresVerification:    true,
					RequiresHumanApproval:   false,
					SuggestedAction:         "Verify a DocumentRef of kind deed linked to this property or record verified /deedDocumentRefId evidence",
				})
			}
		}
	}

	// 3b. Active LenderLoans: verified /interestRateBps, /remainingBalance, /maturityDate.
	loanProfiles := []ExtractionDocumentProfile{ExtractionProfileLoanStatement}
	loanFields := []struct {
		path        string
		priority    MissingEvidencePriority
		description string
		why         string
	}{
		{
			path:        "/interestRateBps",
			priority:    MissingEvidencePriorityHigh,
			description: "Verified interestRateBps for lender loan %s",
			why:         "Exact interest rate governs debt payoff order, debt-vs-invest tradeoffs, and mortgage refinance break-even calculations",
		},
		{
			path:        "/remainingBalance",
			priority:    MissingEvidencePriorityHigh,
			description: "Verified remainingBalance for lender loan %s",
			why:         "Current remaining principal governs net worth bridge, LTV/PMI removal, and amortization schedules",
		},
		{
			path:        "/maturityDate",
			priority:    MissingEvidencePriorityMedium,
			description: "Verified maturityDate for lender loan %s",
			why:         "Loan maturity date determines remaining amortization horizon for payoff and refinance comparisons",
		},
	}

	for _, loan := range st.activeLoans {
		targetRef, err := FormatEvidenceTargetRef(EvidenceTargetLoan, loan.ID)
		if err != nil {
			return err
		}
		var linkedPropDocIDs []string
		if loan.PropertyID != "" {
			if propAssetRef, pErr := FormatAssetRef(AssetRefProperty, loan.PropertyID); pErr == nil {
				linkedPropDocIDs, _ = st.docsForAssetRef(propAssetRef, DocumentKindStatement)
			}
		}
		loanDocIDs := dedupeSortedStrings(linkedPropDocIDs, st.docIDsFromTargetAssessments(targetRef))
		loanSourceIDs := st.targetDataSourceIDs(targetRef, DataSourceDomainLiabilities, DataSourceDomainStatements, DataSourceDomainBalances)

		for _, reqField := range loanFields {
			ev := st.evalRequiredField(targetRef, reqField.path, false)
			if ev.satisfied || ev.handledCrossCut {
				continue
			}
			out.add(MissingEvidenceItem{
				Code:                    MissingEvidenceCodeMissing,
				Priority:                reqField.priority,
				Scope:                   EvidenceScopeRealEstateDebt,
				TargetRef:               targetRef,
				FieldPath:               reqField.path,
				CurrentState:            ev.currentState,
				FactDescription:         fmt.Sprintf(reqField.description, loan.ID),
				WhyRequired:             reqField.why,
				AffectedCalculations:    missingEvidenceCalcsRealEstateDebt,
				CandidateProfiles:       loanProfiles,
				CandidateDocumentRefIDs: dedupeSortedStrings(loanDocIDs, ev.extraDocIDs),
				CandidateDataSourceIDs:  dedupeSortedStrings(loanSourceIDs, ev.extraSourceIDs),
				ExistingEvidenceIDs:     ev.existingEvidenceID,
				RequiresVerification:    true,
				RequiresHumanApproval:   false,
				SuggestedAction:         fmt.Sprintf("Extract and verify %s from a current lender loan statement", reqField.path),
			})
		}
	}

	return nil
}

// --- Scope 4: retirement_tax ---

func coverageGapPriority(status EffectiveCoverageStatus) MissingEvidencePriority {
	switch status {
	case EffectiveCoverageUnavailable, EffectiveCoveragePartialFailure, EffectiveCoverageNeverSynced:
		return MissingEvidencePriorityHigh
	default:
		return MissingEvidencePriorityMedium
	}
}

func coverageCandidateSources(t TargetCoverageSummary) []string {
	ids := slices.Clone(t.DegradedSources)
	if t.AuthoritativeSourceID != "" {
		ids = append(ids, t.AuthoritativeSourceID)
	}
	return dedupeSortedStrings(ids)
}

func collectRetirementTaxGaps(st *missingEvidenceState, out *missingEvidenceCollector) error {
	// 4a. Active InvestmentAccounts: verified /balance or fresh A1 balances/tax_lots coverage.
	acctRefs := make([]AssetRef, 0, len(st.nativeAssets.accounts))
	for ref := range st.nativeAssets.accounts {
		acctRefs = append(acctRefs, ref)
	}
	SortAssetRefs(acctRefs)

	brokerageProfiles := []ExtractionDocumentProfile{ExtractionProfileBrokerageStatement}

	for _, assetRef := range acctRefs {
		acct := st.nativeAssets.accounts[assetRef]
		targetRef, err := EvidenceTargetFromAssetRef(assetRef)
		if err != nil {
			return err
		}
		srcTargetRef, _ := SourceTargetFromEvidenceTarget(targetRef)
		stmtDocIDs, _ := st.docsForAssetRef(assetRef, DocumentKindStatement)
		allAcctDocIDs := dedupeSortedStrings(stmtDocIDs, st.docIDsFromTargetAssessments(targetRef))

		// Balances check: if A1 balances binding exists, require fresh ready coverage;
		// otherwise require verified /balance evidence.
		balCov, hasBalCov := st.coverageByTargetDom[targetDomainRollupKey{
			targetRef: srcTargetRef,
			domain:    DataSourceDomainBalances,
		}]
		if hasBalCov {
			if !balCov.Ready && isGapCoverageStatus(balCov.EffectiveStatus) {
				curState := EffectiveEvidenceMissing
				var existingIDs []string
				if a, ok := st.assessmentBySlice[evidenceSliceKey{targetRef: targetRef, fieldPath: "/balance"}]; ok {
					curState = a.EffectiveState
					existingIDs = persistedEvidenceIDs(a.Observations)
				}
				out.add(MissingEvidenceItem{
					Code:                    MissingEvidenceCodeStaleSourceCoverage,
					Priority:                coverageGapPriority(balCov.EffectiveStatus),
					Scope:                   EvidenceScopeRetirementTax,
					TargetRef:               targetRef,
					FieldPath:               "/balance",
					CurrentState:            curState,
					FactDescription:         fmt.Sprintf("A1 balances source coverage for investment account %s is %s", acct.ID, balCov.EffectiveStatus),
					WhyRequired:             "Fresh account balance coverage is required for retirement projections, RMD/Roth comparisons, and portfolio forecasts",
					AffectedCalculations:    missingEvidenceCalcsRetirementTax,
					CandidateProfiles:       brokerageProfiles,
					CandidateDocumentRefIDs: allAcctDocIDs,
					CandidateDataSourceIDs:  dedupeSortedStrings(coverageCandidateSources(balCov), st.targetDataSourceIDs(targetRef, DataSourceDomainBalances)),
					ExistingEvidenceIDs:     existingIDs,
					RequiresVerification:    false,
					RequiresHumanApproval:   false,
					SuggestedAction:         "Sync bound balances DataSource and record fresh SyncCoverage or ingest a current brokerage statement",
				})
			}
		} else {
			evBal := st.evalRequiredField(targetRef, "/balance", false)
			if !evBal.satisfied && !evBal.handledCrossCut {
				out.add(MissingEvidenceItem{
					Code:                    MissingEvidenceCodeMissing,
					Priority:                MissingEvidencePriorityHigh,
					Scope:                   EvidenceScopeRetirementTax,
					TargetRef:               targetRef,
					FieldPath:               "/balance",
					CurrentState:            evBal.currentState,
					FactDescription:         fmt.Sprintf("Verified /balance evidence for investment account %s", acct.ID),
					WhyRequired:             "Verified account balance is required for retirement strategy, RMD, Roth conversion, and portfolio projections",
					AffectedCalculations:    missingEvidenceCalcsRetirementTax,
					CandidateProfiles:       brokerageProfiles,
					CandidateDocumentRefIDs: dedupeSortedStrings(allAcctDocIDs, evBal.extraDocIDs),
					CandidateDataSourceIDs:  dedupeSortedStrings(st.targetDataSourceIDs(targetRef, DataSourceDomainBalances, DataSourceDomainStatements), evBal.extraSourceIDs),
					ExistingEvidenceIDs:     evBal.existingEvidenceID,
					RequiresVerification:    true,
					RequiresHumanApproval:   false,
					SuggestedAction:         "Extract and verify /balance from a current brokerage statement or bind a fresh A1 balances DataSource",
				})
			}
		}

		// A1 tax_lots coverage check when bound.
		if lotCov, hasLotCov := st.coverageByTargetDom[targetDomainRollupKey{
			targetRef: srcTargetRef,
			domain:    DataSourceDomainTaxLots,
		}]; hasLotCov && !lotCov.Ready && isGapCoverageStatus(lotCov.EffectiveStatus) {
			curState := EffectiveEvidenceMissing
			var existingIDs []string
			if a, ok := st.assessmentBySlice[evidenceSliceKey{targetRef: targetRef, fieldPath: "/taxLots"}]; ok {
				curState = a.EffectiveState
				existingIDs = persistedEvidenceIDs(a.Observations)
			}
			out.add(MissingEvidenceItem{
				Code:                    MissingEvidenceCodeStaleSourceCoverage,
				Priority:                coverageGapPriority(lotCov.EffectiveStatus),
				Scope:                   EvidenceScopeRetirementTax,
				TargetRef:               targetRef,
				FieldPath:               "/taxLots",
				CurrentState:            curState,
				FactDescription:         fmt.Sprintf("A1 tax_lots source coverage for investment account %s is %s", acct.ID, lotCov.EffectiveStatus),
				WhyRequired:             "Fresh tax lot basis coverage is required for tax-loss harvesting screening and realized-gain accuracy",
				AffectedCalculations:    missingEvidenceCalcsRetirementTax,
				CandidateProfiles:       brokerageProfiles,
				CandidateDocumentRefIDs: allAcctDocIDs,
				CandidateDataSourceIDs:  dedupeSortedStrings(coverageCandidateSources(lotCov), st.targetDataSourceIDs(targetRef, DataSourceDomainTaxLots)),
				ExistingEvidenceIDs:     existingIDs,
				RequiresVerification:    false,
				RequiresHumanApproval:   false,
				SuggestedAction:         "Sync bound tax_lots DataSource and record fresh SyncCoverage for this investment account",
			})
		}
	}

	// 4b. Active person HouseholdEntities: verified prior-year tax:<year>
	// /filingStatus and /adjustedGrossIncome.
	if len(st.activePersons) > 0 && st.priorTaxYear >= EvidenceMinTaxYear {
		taxYearStr := strconv.Itoa(st.priorTaxYear)
		taxTargetRef, err := FormatEvidenceTargetRef(EvidenceTargetTax, taxYearStr)
		if err != nil {
			return err
		}
		taxDocIDs := dedupeSortedStrings(
			st.docsForTaxYear(st.priorTaxYear),
			st.docIDsFromTargetAssessments(taxTargetRef),
		)
		taxProfiles := []ExtractionDocumentProfile{ExtractionProfileTaxDocument}

		taxFields := []struct {
			path        string
			description string
			why         string
		}{
			{
				path:        "/filingStatus",
				description: fmt.Sprintf("Verified prior-year (%d) tax /filingStatus evidence", st.priorTaxYear),
				why:         "Prior-year filing status determines federal tax brackets, standard deduction, and Roth conversion headroom",
			},
			{
				path:        "/adjustedGrossIncome",
				description: fmt.Sprintf("Verified prior-year (%d) tax /adjustedGrossIncome evidence", st.priorTaxYear),
				why:         "Prior-year AGI governs safe-harbor estimated taxes, IRMAA thresholds, and retirement tax strategy modeling",
			},
		}

		for _, tf := range taxFields {
			ev := st.evalPriorYearTaxField(taxYearStr, taxTargetRef, tf.path)
			if ev.satisfied || ev.handledCrossCut {
				continue
			}
			out.add(MissingEvidenceItem{
				Code:                    MissingEvidenceCodeMissing,
				Priority:                MissingEvidencePriorityHigh,
				Scope:                   EvidenceScopeRetirementTax,
				TargetRef:               taxTargetRef,
				FieldPath:               tf.path,
				CurrentState:            ev.currentState,
				FactDescription:         tf.description,
				WhyRequired:             tf.why,
				AffectedCalculations:    missingEvidenceCalcsRetirementTax,
				CandidateProfiles:       taxProfiles,
				CandidateDocumentRefIDs: dedupeSortedStrings(taxDocIDs, ev.extraDocIDs),
				ExistingEvidenceIDs:     ev.existingEvidenceID,
				RequiresVerification:    true,
				RequiresHumanApproval:   true,
				SuggestedAction:         fmt.Sprintf("Extract and verify %s from the %d Form 1040 with human approval", tf.path, st.priorTaxYear),
			})
		}
	}

	return nil
}

func (s *missingEvidenceState) evalPriorYearTaxField(taxYearStr string, householdTaxRef EvidenceTargetRef, fieldPath string) requiredFieldEval {
	ev := s.evalRequiredField(householdTaxRef, fieldPath, false)
	if ev.satisfied || ev.handledCrossCut {
		return ev
	}
	// Also accept verified (or already cross-cut-flagged) per-person
	// tax:<year>/<entityId> coverage across every active person entity.
	allPersonsSatisfied := len(s.activePersons) > 0
	allPersonsHandled := len(s.activePersons) > 0
	for _, person := range s.activePersons {
		personTaxRef, err := FormatEvidenceTargetRef(EvidenceTargetTax, taxYearStr+"/"+person.ID)
		if err != nil {
			allPersonsSatisfied = false
			allPersonsHandled = false
			break
		}
		pev := s.evalRequiredField(personTaxRef, fieldPath, false)
		if !pev.satisfied {
			allPersonsSatisfied = false
		}
		if !pev.satisfied && !pev.handledCrossCut {
			allPersonsHandled = false
		}
	}
	if allPersonsSatisfied {
		return requiredFieldEval{satisfied: true}
	}
	if allPersonsHandled {
		return requiredFieldEval{handledCrossCut: true}
	}
	return ev
}

// --- Scope 5: cash_ingestion ---

func isCashIngestionTargetDomain(targetRef SourceTargetRef, domain DataSourceDomain) bool {
	if targetRef.IsEmpty() {
		return false
	}
	if domain == DataSourceDomainPayroll || domain == DataSourceDomainPrices {
		return false
	}
	switch targetRef.Kind() {
	case SourceTargetBank, SourceTargetCard:
		return domain == DataSourceDomainTransactions ||
			domain == DataSourceDomainBalances ||
			domain == DataSourceDomainStatements
	default:
		return domain == DataSourceDomainTransactions ||
			domain == DataSourceDomainStatements
	}
}

func cashCoverageFieldPath(domain DataSourceDomain) string {
	switch domain {
	case DataSourceDomainTransactions:
		return "/transactions"
	case DataSourceDomainBalances:
		return "/balance"
	case DataSourceDomainStatements:
		return "/statementBalance"
	default:
		return "/" + string(domain)
	}
}

func cashTargetCandidateProfiles(kind SourceTargetKind) []ExtractionDocumentProfile {
	switch kind {
	case SourceTargetAccount:
		return []ExtractionDocumentProfile{ExtractionProfileBrokerageStatement}
	case SourceTargetLoan:
		return []ExtractionDocumentProfile{ExtractionProfileLoanStatement}
	default:
		return nil
	}
}

func collectCashIngestionGaps(st *missingEvidenceState, out *missingEvidenceCollector) error {
	for _, t := range st.coverageTargets {
		if !isCashIngestionTargetDomain(t.TargetRef, t.Domain) {
			continue
		}
		if t.Ready || !isGapCoverageStatus(t.EffectiveStatus) {
			continue
		}
		evTarget, err := EvidenceTargetFromSourceTargetRef(t.TargetRef)
		if err != nil {
			return err
		}
		fieldPath := cashCoverageFieldPath(t.Domain)
		curState := EffectiveEvidenceMissing
		var existingIDs []string
		if a, ok := st.assessmentBySlice[evidenceSliceKey{targetRef: evTarget, fieldPath: fieldPath}]; ok {
			curState = a.EffectiveState
			existingIDs = persistedEvidenceIDs(a.Observations)
		}
		var docIDs []string
		if assetRef, ok := evTarget.AssetRef(); ok {
			docIDs, _ = st.docsForAssetRef(assetRef, DocumentKindStatement)
		}
		docIDs = dedupeSortedStrings(docIDs, st.docIDsFromTargetAssessments(evTarget))

		out.add(MissingEvidenceItem{
			Code:                    MissingEvidenceCodeStaleSourceCoverage,
			Priority:                coverageGapPriority(t.EffectiveStatus),
			Scope:                   EvidenceScopeCashIngestion,
			TargetRef:               evTarget,
			FieldPath:               fieldPath,
			CurrentState:            curState,
			FactDescription:         fmt.Sprintf("A1 %s coverage for %s is %s", t.Domain, t.TargetRef, t.EffectiveStatus),
			WhyRequired:             "Fresh, gap-free cash and statement ingestion coverage is required for budget balances, cash calendar, and monthly close checks",
			AffectedCalculations:    missingEvidenceCalcsCashIngestion,
			CandidateProfiles:       cashTargetCandidateProfiles(t.TargetRef.Kind()),
			CandidateDocumentRefIDs: docIDs,
			CandidateDataSourceIDs:  dedupeSortedStrings(coverageCandidateSources(t), st.targetDataSourceIDs(evTarget, t.Domain)),
			ExistingEvidenceIDs:     existingIDs,
			RequiresVerification:    false,
			RequiresHumanApproval:   false,
			SuggestedAction:         fmt.Sprintf("Sync bound %s DataSource for %s and record fresh SyncCoverage covering any missing window", t.Domain, t.TargetRef),
		})
	}
	return nil
}

// --- Scope 6: payroll_income ---

func (s *missingEvidenceState) personHasPayrollOrIncomeSource(ent HouseholdEntity, entityAssetRef AssetRef, entitySrcRef SourceTargetRef) bool {
	if s.hasActiveIncome {
		return true
	}
	if s.payrollSourceRecs[entitySrcRef] {
		return true
	}
	if _, hasPayrollCov := s.coverageByTargetDom[targetDomainRollupKey{
		targetRef: entitySrcRef,
		domain:    DataSourceDomainPayroll,
	}]; hasPayrollCov {
		return true
	}
	for _, ds := range s.sourcesByTarget[entitySrcRef] {
		for _, b := range ds.Bindings {
			if b.TargetRef == entitySrcRef && slices.Contains(b.SupportedDomains, DataSourceDomainPayroll) {
				return true
			}
		}
	}
	payrollDocs, _ := s.docsForAssetRef(entityAssetRef, DocumentKindPaystub, DocumentKindW2)
	return len(payrollDocs) > 0
}

func collectPayrollIncomeGaps(st *missingEvidenceState, out *missingEvidenceCollector) error {
	payrollProfiles := []ExtractionDocumentProfile{ExtractionProfilePayrollRecord}
	payrollFields := []struct {
		path        string
		priority    MissingEvidencePriority
		description string
		why         string
	}{
		{
			path:        "/grossPay",
			priority:    MissingEvidencePriorityHigh,
			description: "Verified /grossPay evidence for person entity %s",
			why:         "Verified gross pay anchors paycheck pace tracking, retirement contribution limits, and investable surplus projections",
		},
		{
			path:        "/ytdWithholding",
			priority:    MissingEvidencePriorityMedium,
			description: "Verified /ytdWithholding evidence for person entity %s",
			why:         "Year-to-date tax withholding is required for paycheck pace and tax withholding adequacy checks",
		},
	}

	for _, person := range st.activePersons {
		entityAssetRef, err := person.Ref()
		if err != nil {
			return err
		}
		targetRef, err := EvidenceTargetFromAssetRef(entityAssetRef)
		if err != nil {
			return err
		}
		entitySrcRef, _ := SourceTargetFromEvidenceTarget(targetRef)
		if !st.personHasPayrollOrIncomeSource(person, entityAssetRef, entitySrcRef) {
			continue
		}

		payrollDocIDs, _ := st.docsForAssetRef(entityAssetRef, DocumentKindPaystub, DocumentKindW2)
		allDocIDs := dedupeSortedStrings(payrollDocIDs, st.docIDsFromTargetAssessments(targetRef))
		payrollSourceIDs := st.targetDataSourceIDs(targetRef, DataSourceDomainPayroll)

		for _, reqField := range payrollFields {
			ev := st.evalRequiredField(targetRef, reqField.path, false)
			if ev.satisfied || ev.handledCrossCut {
				continue
			}
			out.add(MissingEvidenceItem{
				Code:                    MissingEvidenceCodeMissing,
				Priority:                reqField.priority,
				Scope:                   EvidenceScopePayrollIncome,
				TargetRef:               targetRef,
				FieldPath:               reqField.path,
				CurrentState:            ev.currentState,
				FactDescription:         fmt.Sprintf(reqField.description, person.ID),
				WhyRequired:             reqField.why,
				AffectedCalculations:    missingEvidenceCalcsPayrollIncome,
				CandidateProfiles:       payrollProfiles,
				CandidateDocumentRefIDs: dedupeSortedStrings(allDocIDs, ev.extraDocIDs),
				CandidateDataSourceIDs:  dedupeSortedStrings(payrollSourceIDs, ev.extraSourceIDs),
				ExistingEvidenceIDs:     ev.existingEvidenceID,
				RequiresVerification:    true,
				RequiresHumanApproval:   false,
				SuggestedAction:         fmt.Sprintf("Extract and verify %s from a current paystub, W-2, or payroll feed", reqField.path),
			})
		}

		// Surface stale/incomplete A1 payroll coverage when bound.
		if payCov, hasPayCov := st.coverageByTargetDom[targetDomainRollupKey{
			targetRef: entitySrcRef,
			domain:    DataSourceDomainPayroll,
		}]; hasPayCov && !payCov.Ready && isGapCoverageStatus(payCov.EffectiveStatus) {
			curState := EffectiveEvidenceMissing
			var existingIDs []string
			if a, ok := st.assessmentBySlice[evidenceSliceKey{targetRef: targetRef, fieldPath: "/payroll"}]; ok {
				curState = a.EffectiveState
				existingIDs = persistedEvidenceIDs(a.Observations)
			}
			out.add(MissingEvidenceItem{
				Code:                    MissingEvidenceCodeStaleSourceCoverage,
				Priority:                coverageGapPriority(payCov.EffectiveStatus),
				Scope:                   EvidenceScopePayrollIncome,
				TargetRef:               targetRef,
				FieldPath:               "/payroll",
				CurrentState:            curState,
				FactDescription:         fmt.Sprintf("A1 payroll source coverage for person entity %s is %s", person.ID, payCov.EffectiveStatus),
				WhyRequired:             "Fresh payroll source coverage keeps gross pay, deductions, and tax withholding pace current",
				AffectedCalculations:    missingEvidenceCalcsPayrollIncome,
				CandidateProfiles:       payrollProfiles,
				CandidateDocumentRefIDs: allDocIDs,
				CandidateDataSourceIDs:  dedupeSortedStrings(coverageCandidateSources(payCov), payrollSourceIDs),
				ExistingEvidenceIDs:     existingIDs,
				RequiresVerification:    false,
				RequiresHumanApproval:   false,
				SuggestedAction:         "Sync bound payroll DataSource and record fresh SyncCoverage",
			})
		}
	}

	return nil
}

// --- Cross-cutting evidence quality, conflict, and SHA-256 drift checks ---

func fieldPathTouchesEstateOwnership(fieldPath string) bool {
	lower := strings.ToLower(fieldPath)
	for _, term := range []string{"beneficiar", "ownership", "owner", "titling", "trustee", "executor"} {
		if strings.Contains(lower, term) {
			return true
		}
	}
	return false
}

func (s *missingEvidenceState) classifyEvidenceSlice(targetRef EvidenceTargetRef, fieldPath string) missingEvidenceSliceMeta {
	kind, rawID, _ := targetRef.Split()
	sensitiveField := fieldPathRequiresHumanApproval(fieldPath)

	switch kind {
	case EvidenceTargetInstrument:
		var profiles []ExtractionDocumentProfile
		var docIDs []string
		if instEnv, ok := s.instrumentsByID[rawID]; ok {
			profiles = instrumentCandidateProfiles(instEnv.Payload.Kind)
			docIDs, _ = s.docsForInstrument(instEnv)
		}
		return missingEvidenceSliceMeta{
			scope:                 EvidenceScopeEstateOwnership,
			affectedCalculations:  missingEvidenceCalcsEstateOwnership,
			candidateProfiles:     profiles,
			candidateDocIDs:       docIDs,
			requiresHumanApproval: true,
		}

	case EvidenceTargetOwnership:
		var profiles []ExtractionDocumentProfile
		var docIDs []string
		if assetRef, err := ParseAssetRef(rawID); err == nil {
			profiles = ownableAssetCandidateProfiles(assetRef.Kind())
			docIDs, _ = s.docsForAssetRef(assetRef)
		}
		return missingEvidenceSliceMeta{
			scope:                 EvidenceScopeEstateOwnership,
			affectedCalculations:  missingEvidenceCalcsEstateOwnership,
			candidateProfiles:     profiles,
			candidateDocIDs:       docIDs,
			requiresHumanApproval: true,
		}

	case EvidenceTargetPolicy:
		assetRef, _ := targetRef.AssetRef()
		var docIDs []string
		if pol, ok := s.nativeAssets.policies[assetRef]; ok {
			docIDs = s.policyCandidateDocIDs(pol, assetRef)
		} else if assetRef != "" {
			docIDs, _ = s.docsForAssetRef(assetRef, DocumentKindPolicyDec)
		}
		if fieldPathTouchesEstateOwnership(fieldPath) {
			return missingEvidenceSliceMeta{
				scope:                 EvidenceScopeEstateOwnership,
				affectedCalculations:  missingEvidenceCalcsEstateOwnership,
				candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfileInsurancePolicy},
				candidateDocIDs:       docIDs,
				requiresHumanApproval: true,
			}
		}
		return missingEvidenceSliceMeta{
			scope:                 EvidenceScopeInsuranceRisk,
			affectedCalculations:  missingEvidenceCalcsInsuranceRisk,
			candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfileInsurancePolicy},
			candidateDocIDs:       docIDs,
			requiresHumanApproval: true,
		}

	case EvidenceTargetProperty:
		assetRef, _ := targetRef.AssetRef()
		docIDs, _ := s.docsForAssetRef(assetRef, DocumentKindDeed, DocumentKindStatement, DocumentKindCapitalImprovement)
		sourceIDs := s.targetDataSourceIDs(targetRef)
		if fieldPathTouchesEstateOwnership(fieldPath) {
			return missingEvidenceSliceMeta{
				scope:                 EvidenceScopeEstateOwnership,
				affectedCalculations:  missingEvidenceCalcsEstateOwnership,
				candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfilePropertyDeed, ExtractionProfileTrust},
				candidateDocIDs:       docIDs,
				candidateSourceIDs:    sourceIDs,
				requiresHumanApproval: true,
			}
		}
		return missingEvidenceSliceMeta{
			scope:                 EvidenceScopeRealEstateDebt,
			affectedCalculations:  missingEvidenceCalcsRealEstateDebt,
			candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfilePropertyDeed},
			candidateDocIDs:       docIDs,
			candidateSourceIDs:    sourceIDs,
			requiresHumanApproval: sensitiveField,
		}

	case EvidenceTargetLoan:
		sourceIDs := s.targetDataSourceIDs(targetRef)
		var docIDs []string
		if loan, ok := s.loansByID[rawID]; ok && loan.PropertyID != "" {
			if propAssetRef, pErr := FormatAssetRef(AssetRefProperty, loan.PropertyID); pErr == nil {
				docIDs, _ = s.docsForAssetRef(propAssetRef, DocumentKindStatement)
			}
		}
		return missingEvidenceSliceMeta{
			scope:                 EvidenceScopeRealEstateDebt,
			affectedCalculations:  missingEvidenceCalcsRealEstateDebt,
			candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfileLoanStatement},
			candidateDocIDs:       docIDs,
			candidateSourceIDs:    sourceIDs,
			requiresHumanApproval: sensitiveField,
		}

	case EvidenceTargetAccount:
		assetRef, _ := targetRef.AssetRef()
		docIDs, _ := s.docsForAssetRef(assetRef, DocumentKindStatement)
		sourceIDs := s.targetDataSourceIDs(targetRef)
		if fieldPathTouchesEstateOwnership(fieldPath) {
			return missingEvidenceSliceMeta{
				scope:                 EvidenceScopeEstateOwnership,
				affectedCalculations:  missingEvidenceCalcsEstateOwnership,
				candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfileBrokerageStatement, ExtractionProfileTrust},
				candidateDocIDs:       docIDs,
				candidateSourceIDs:    sourceIDs,
				requiresHumanApproval: true,
			}
		}
		return missingEvidenceSliceMeta{
			scope:                 EvidenceScopeRetirementTax,
			affectedCalculations:  missingEvidenceCalcsRetirementTax,
			candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfileBrokerageStatement},
			candidateDocIDs:       docIDs,
			candidateSourceIDs:    sourceIDs,
			requiresHumanApproval: sensitiveField,
		}

	case EvidenceTargetTax:
		var docIDs []string
		if year, _, err := ParseTaxEvidenceTargetID(rawID); err == nil {
			docIDs = s.docsForTaxYear(year)
		}
		return missingEvidenceSliceMeta{
			scope:                 EvidenceScopeRetirementTax,
			affectedCalculations:  missingEvidenceCalcsRetirementTax,
			candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfileTaxDocument},
			candidateDocIDs:       docIDs,
			requiresHumanApproval: true,
		}

	case EvidenceTargetBank, EvidenceTargetCard:
		return missingEvidenceSliceMeta{
			scope:                 EvidenceScopeCashIngestion,
			affectedCalculations:  missingEvidenceCalcsCashIngestion,
			candidateSourceIDs:    s.targetDataSourceIDs(targetRef),
			requiresHumanApproval: sensitiveField,
		}

	case EvidenceTargetEntity:
		assetRef, _ := targetRef.AssetRef()
		if fieldPathTouchesEstateOwnership(fieldPath) {
			docIDs, _ := s.docsForAssetRef(assetRef, DocumentKindTrust, DocumentKindWill, DocumentKindPOA)
			return missingEvidenceSliceMeta{
				scope:                 EvidenceScopeEstateOwnership,
				affectedCalculations:  missingEvidenceCalcsEstateOwnership,
				candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfileTrust, ExtractionProfileWill},
				candidateDocIDs:       docIDs,
				requiresHumanApproval: true,
			}
		}
		docIDs, _ := s.docsForAssetRef(assetRef, DocumentKindPaystub, DocumentKindW2)
		return missingEvidenceSliceMeta{
			scope:                 EvidenceScopePayrollIncome,
			affectedCalculations:  missingEvidenceCalcsPayrollIncome,
			candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfilePayrollRecord},
			candidateDocIDs:       docIDs,
			candidateSourceIDs:    s.targetDataSourceIDs(targetRef, DataSourceDomainPayroll),
			requiresHumanApproval: sensitiveField,
		}

	case EvidenceTargetMandate:
		return missingEvidenceSliceMeta{
			scope:                 EvidenceScopeInsuranceRisk,
			affectedCalculations:  missingEvidenceCalcsInsuranceRisk,
			requiresHumanApproval: true,
		}

	case EvidenceTargetDoc:
		if doc, ok := s.docsByID[rawID]; ok {
			switch doc.doc.Kind {
			case DocumentKindTrust:
				return missingEvidenceSliceMeta{
					scope:                 EvidenceScopeEstateOwnership,
					affectedCalculations:  missingEvidenceCalcsEstateOwnership,
					candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfileTrust},
					candidateDocIDs:       []string{doc.doc.ID},
					requiresHumanApproval: true,
				}
			case DocumentKindWill:
				return missingEvidenceSliceMeta{
					scope:                 EvidenceScopeEstateOwnership,
					affectedCalculations:  missingEvidenceCalcsEstateOwnership,
					candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfileWill},
					candidateDocIDs:       []string{doc.doc.ID},
					requiresHumanApproval: true,
				}
			case DocumentKindPOA:
				return missingEvidenceSliceMeta{
					scope:                 EvidenceScopeEstateOwnership,
					affectedCalculations:  missingEvidenceCalcsEstateOwnership,
					candidateDocIDs:       []string{doc.doc.ID},
					requiresHumanApproval: true,
				}
			case DocumentKindPolicyDec:
				return missingEvidenceSliceMeta{
					scope:                 EvidenceScopeInsuranceRisk,
					affectedCalculations:  missingEvidenceCalcsInsuranceRisk,
					candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfileInsurancePolicy},
					candidateDocIDs:       []string{doc.doc.ID},
					requiresHumanApproval: true,
				}
			case DocumentKindDeed, DocumentKindCapitalImprovement:
				return missingEvidenceSliceMeta{
					scope:                 EvidenceScopeRealEstateDebt,
					affectedCalculations:  missingEvidenceCalcsRealEstateDebt,
					candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfilePropertyDeed},
					candidateDocIDs:       []string{doc.doc.ID},
					requiresHumanApproval: sensitiveField,
				}
			case DocumentKind1040, DocumentKindK1, DocumentKind1099, DocumentKindEstimatedTaxReceipt:
				return missingEvidenceSliceMeta{
					scope:                 EvidenceScopeRetirementTax,
					affectedCalculations:  missingEvidenceCalcsRetirementTax,
					candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfileTaxDocument},
					candidateDocIDs:       []string{doc.doc.ID},
					requiresHumanApproval: true,
				}
			case DocumentKindPaystub, DocumentKindW2:
				return missingEvidenceSliceMeta{
					scope:                 EvidenceScopePayrollIncome,
					affectedCalculations:  missingEvidenceCalcsPayrollIncome,
					candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfilePayrollRecord},
					candidateDocIDs:       []string{doc.doc.ID},
					requiresHumanApproval: sensitiveField,
				}
			}
		}
		return missingEvidenceSliceMeta{
			scope:                 EvidenceScopeCashIngestion,
			affectedCalculations:  missingEvidenceCalcsCashIngestion,
			candidateDocIDs:       []string{rawID},
			requiresHumanApproval: sensitiveField,
		}

	case EvidenceTargetGrant:
		assetRef, _ := targetRef.AssetRef()
		docIDs, _ := s.docsForAssetRef(assetRef)
		if fieldPathTouchesEstateOwnership(fieldPath) {
			return missingEvidenceSliceMeta{
				scope:                 EvidenceScopeEstateOwnership,
				affectedCalculations:  missingEvidenceCalcsEstateOwnership,
				candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfileTrust},
				candidateDocIDs:       docIDs,
				requiresHumanApproval: true,
			}
		}
		return missingEvidenceSliceMeta{
			scope:                 EvidenceScopeRetirementTax,
			affectedCalculations:  missingEvidenceCalcsRetirementTax,
			candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfileBrokerageStatement},
			candidateDocIDs:       docIDs,
			candidateSourceIDs:    s.targetDataSourceIDs(targetRef),
			requiresHumanApproval: sensitiveField,
		}

	case EvidenceTargetOther:
		assetRef, _ := targetRef.AssetRef()
		docIDs, _ := s.docsForAssetRef(assetRef)
		return missingEvidenceSliceMeta{
			scope:                 EvidenceScopeEstateOwnership,
			affectedCalculations:  missingEvidenceCalcsEstateOwnership,
			candidateProfiles:     []ExtractionDocumentProfile{ExtractionProfileTrust},
			candidateDocIDs:       docIDs,
			candidateSourceIDs:    s.targetDataSourceIDs(targetRef),
			requiresHumanApproval: true,
		}

	default:
		// EvidenceTargetScenario and any remaining non-legal target.
		return missingEvidenceSliceMeta{
			scope:                 EvidenceScopeRetirementTax,
			affectedCalculations:  missingEvidenceCalcsRetirementTax,
			requiresHumanApproval: sensitiveField,
		}
	}
}

func collectCrossCuttingEvidenceGaps(st *missingEvidenceState, out *missingEvidenceCollector) {
	for _, a := range st.assessments {
		cls := st.classifyEvidenceSlice(a.TargetRef, a.FieldPath)
		obsDocIDs := observationDocumentRefIDs(a.Observations)
		obsSourceIDs := observationDataSourceIDs(a.Observations)
		existingIDs := persistedEvidenceIDs(a.Observations)
		allDocIDs := dedupeSortedStrings(cls.candidateDocIDs, obsDocIDs)
		allSourceIDs := dedupeSortedStrings(cls.candidateSourceIDs, obsSourceIDs)

		switch a.EffectiveState {
		case EffectiveEvidenceConflicting:
			requiresHuman := a.RequiresHumanApproval || cls.requiresHumanApproval
			action := "Resolve conflicting evidence via resolve-evidence-conflict using authority_precedence or human_approval"
			if requiresHuman {
				action = "Resolve conflicting evidence via resolve-evidence-conflict with explicit human_approval"
			}
			out.add(MissingEvidenceItem{
				Code:                    MissingEvidenceCodeConflictingResolve,
				Priority:                MissingEvidencePriorityCritical,
				Scope:                   cls.scope,
				TargetRef:               a.TargetRef,
				FieldPath:               a.FieldPath,
				CurrentState:            EffectiveEvidenceConflicting,
				FactDescription:         fmt.Sprintf("Conflicting evidence observations on %s %s", a.TargetRef, a.FieldPath),
				WhyRequired:             "Unresolved conflicting evidence blocks deterministic financial planning until an authoritative winner is selected",
				AffectedCalculations:    cls.affectedCalculations,
				CandidateProfiles:       cls.candidateProfiles,
				CandidateDocumentRefIDs: allDocIDs,
				CandidateDataSourceIDs:  allSourceIDs,
				ExistingEvidenceIDs:     existingIDs,
				RequiresVerification:    true,
				RequiresHumanApproval:   requiresHuman,
				SuggestedAction:         action,
			})

		case EffectiveEvidenceUnverifiedExtraction:
			prio := MissingEvidencePriorityMedium
			if cls.requiresHumanApproval {
				prio = MissingEvidencePriorityHigh
			}
			out.add(MissingEvidenceItem{
				Code:                    MissingEvidenceCodeUnverifiedReview,
				Priority:                prio,
				Scope:                   cls.scope,
				TargetRef:               a.TargetRef,
				FieldPath:               a.FieldPath,
				CurrentState:            EffectiveEvidenceUnverifiedExtraction,
				FactDescription:         fmt.Sprintf("Unverified extracted evidence on %s %s requires review", a.TargetRef, a.FieldPath),
				WhyRequired:             "Extracted claims remain unverified regardless of model confidence and cannot establish canonical household truth until verified",
				AffectedCalculations:    cls.affectedCalculations,
				CandidateProfiles:       cls.candidateProfiles,
				CandidateDocumentRefIDs: allDocIDs,
				CandidateDataSourceIDs:  allSourceIDs,
				ExistingEvidenceIDs:     existingIDs,
				RequiresVerification:    true,
				RequiresHumanApproval:   cls.requiresHumanApproval,
				SuggestedAction:         "Review extracted evidence against its source document and call verify-evidence-ref to verify or reject",
			})
		}

		if a.DocumentDigestDrift {
			driftEvIDs := dedupeSortedStrings(a.DriftEvidenceIDs)
			if len(driftEvIDs) == 0 {
				driftEvIDs = existingIDs
			}
			out.add(MissingEvidenceItem{
				Code:                    MissingEvidenceCodeDocumentChanged,
				Priority:                MissingEvidencePriorityHigh,
				Scope:                   cls.scope,
				TargetRef:               a.TargetRef,
				FieldPath:               a.FieldPath,
				CurrentState:            a.EffectiveState,
				FactDescription:         fmt.Sprintf("Underlying source document SHA-256 changed for evidence on %s %s", a.TargetRef, a.FieldPath),
				WhyRequired:             "Source document digest drift invalidates prior field provenance until re-verified against the updated document",
				AffectedCalculations:    cls.affectedCalculations,
				CandidateProfiles:       cls.candidateProfiles,
				CandidateDocumentRefIDs: allDocIDs,
				CandidateDataSourceIDs:  allSourceIDs,
				ExistingEvidenceIDs:     driftEvIDs,
				RequiresVerification:    true,
				RequiresHumanApproval:   cls.requiresHumanApproval || a.RequiresHumanApproval,
				SuggestedAction:         "Re-verify or re-extract this field against the updated DocumentRef SHA-256 and supersede drifted evidence",
			})
		}
	}
}
