package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// Default and valid bounds for MonthlyCloseSummaryRequest.DeadlineWindowDays.
	DefaultMonthlyCloseSummaryDeadlineWindowDays = 30
	MinMonthlyCloseSummaryDeadlineWindowDays     = 1
	MaxMonthlyCloseSummaryDeadlineWindowDays     = 365

	// Canonical MonthlyCloseSummaryResult.ActionReasons tokens (ADR-0007 / PRD v5 §4.6).
	MonthlyCloseActionCloseSLOEscalated        = "close_slo_escalated"
	MonthlyCloseActionOpenBlockingExceptions   = "open_blocking_exceptions"
	MonthlyCloseActionRestatementPending       = "restatement_pending"
	MonthlyCloseActionOverdueCriticalDeadlines = "overdue_critical_deadlines"
	MonthlyCloseActionMandateBreach            = "mandate_breach"
)

// CanonicalMonthlyCloseActionReasons returns a freshly allocated sorted slice
// of the 5 canonical MonthlyCloseSummary action reason codes.
func CanonicalMonthlyCloseActionReasons() []string {
	return []string{
		MonthlyCloseActionCloseSLOEscalated,
		MonthlyCloseActionMandateBreach,
		MonthlyCloseActionOpenBlockingExceptions,
		MonthlyCloseActionOverdueCriticalDeadlines,
		MonthlyCloseActionRestatementPending,
	}
}

// IsValidMonthlyCloseActionReason reports whether reason is one of the 5
// canonical MonthlyCloseSummary action reason codes.
func IsValidMonthlyCloseActionReason(reason string) bool {
	switch reason {
	case MonthlyCloseActionCloseSLOEscalated,
		MonthlyCloseActionOpenBlockingExceptions,
		MonthlyCloseActionRestatementPending,
		MonthlyCloseActionOverdueCriticalDeadlines,
		MonthlyCloseActionMandateBreach:
		return true
	default:
		return false
	}
}

// MonthlyCloseSummaryRequest configures a deterministic, grounded, read-only
// single-snapshot household monthly close summary (ADR-0007 / PRD v5 §4.6).
type MonthlyCloseSummaryRequest struct {
	Month                         string               `json:"month"`
	AsOf                          string               `json:"asOf,omitempty"`
	AsOfInstant                   string               `json:"asOfInstant,omitempty"`
	Scenario                      string               `json:"scenario,omitempty"`
	DeadlineWindowDays            *int                 `json:"deadlineWindowDays,omitempty"`
	QuoteMaxAgeDays               *int                 `json:"quoteMaxAgeDays,omitempty"`
	RealEstateMarketValues        map[string]USD       `json:"realEstateMarketValues,omitempty"`
	OpeningRealEstateMarketValues map[string]USD       `json:"openingRealEstateMarketValues,omitempty"`
	SymbolPrices                  map[string]UnitPrice `json:"symbolPrices,omitempty"`
	EmployerSymbols               []string             `json:"employerSymbols,omitempty"`
	ExcludeDiversifiedSymbols     []string             `json:"excludeDiversifiedSymbols,omitempty"`
	ExtraTaxAndFeeCategories      []string             `json:"extraTaxAndFeeCategories,omitempty"`
	Owners                        []RMDOwnerInput      `json:"owners,omitempty"`
	IncludeStatutoryDefaults      *bool                `json:"includeStatutoryDefaults,omitempty"`
}

// UnmarshalJSON strictly decodes a MonthlyCloseSummaryRequest JSON object.
func (r *MonthlyCloseSummaryRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Month                         string          `json:"month"`
		AsOf                          *string         `json:"asOf,omitempty"`
		AsOfInstant                   *string         `json:"asOfInstant,omitempty"`
		Scenario                      *string         `json:"scenario,omitempty"`
		DeadlineWindowDays            *int            `json:"deadlineWindowDays,omitempty"`
		QuoteMaxAgeDays               *int            `json:"quoteMaxAgeDays,omitempty"`
		RealEstateMarketValues        json.RawMessage `json:"realEstateMarketValues,omitempty"`
		OpeningRealEstateMarketValues json.RawMessage `json:"openingRealEstateMarketValues,omitempty"`
		SymbolPrices                  json.RawMessage `json:"symbolPrices,omitempty"`
		EmployerSymbols               json.RawMessage `json:"employerSymbols,omitempty"`
		ExcludeDiversifiedSymbols     json.RawMessage `json:"excludeDiversifiedSymbols,omitempty"`
		ExtraTaxAndFeeCategories      json.RawMessage `json:"extraTaxAndFeeCategories,omitempty"`
		Owners                        json.RawMessage `json:"owners,omitempty"`
		IncludeStatutoryDefaults      *bool           `json:"includeStatutoryDefaults,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf, err := decodeOtherAssetOptionalString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	asOfInstant, err := decodeOtherAssetOptionalString("asOfInstant", wire.AsOfInstant)
	if err != nil {
		return err
	}
	scenario, err := decodeOtherAssetOptionalString("scenario", wire.Scenario)
	if err != nil {
		return err
	}
	realEstateValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	openingREValues, err := decodeStrictMap[USD](wire.OpeningRealEstateMarketValues)
	if err != nil {
		return contractjson.At("openingRealEstateMarketValues", err)
	}
	symbolPrices, err := decodeStrictMap[UnitPrice](wire.SymbolPrices)
	if err != nil {
		return contractjson.At("symbolPrices", err)
	}
	employerSymbols, err := decodeStrictStringSlice(wire.EmployerSymbols)
	if err != nil {
		return contractjson.At("employerSymbols", err)
	}
	excludeDiversifiedSymbols, err := decodeStrictStringSlice(wire.ExcludeDiversifiedSymbols)
	if err != nil {
		return contractjson.At("excludeDiversifiedSymbols", err)
	}
	extraTaxCats, err := decodeStrictStringSlice(wire.ExtraTaxAndFeeCategories)
	if err != nil {
		return contractjson.At("extraTaxAndFeeCategories", err)
	}
	owners, err := decodeStrictSlice[RMDOwnerInput](wire.Owners)
	if err != nil {
		return contractjson.At("owners", err)
	}

	decoded := MonthlyCloseSummaryRequest{
		Month:                         wire.Month,
		AsOf:                          asOf,
		AsOfInstant:                   asOfInstant,
		Scenario:                      scenario,
		DeadlineWindowDays:            wire.DeadlineWindowDays,
		QuoteMaxAgeDays:               wire.QuoteMaxAgeDays,
		RealEstateMarketValues:        realEstateValues,
		OpeningRealEstateMarketValues: openingREValues,
		SymbolPrices:                  symbolPrices,
		EmployerSymbols:               employerSymbols,
		ExcludeDiversifiedSymbols:     excludeDiversifiedSymbols,
		ExtraTaxAndFeeCategories:      extraTaxCats,
		Owners:                        owners,
		IncludeStatutoryDefaults:      wire.IncludeStatutoryDefaults,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks all MonthlyCloseSummaryRequest invariants without mutating r.
func (r MonthlyCloseSummaryRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// EffectiveDeadlineWindowDays returns DeadlineWindowDays when supplied or 30 by default.
func (r MonthlyCloseSummaryRequest) EffectiveDeadlineWindowDays() int {
	if r.DeadlineWindowDays != nil {
		return *r.DeadlineWindowDays
	}
	return DefaultMonthlyCloseSummaryDeadlineWindowDays
}

// EffectiveIncludeStatutoryDefaults returns IncludeStatutoryDefaults when
// supplied, or false by default so summary deadlines surface household-specific
// obligations without fabricating overdue statutory defaults for households
// without matching tax/entity positions.
func (r MonthlyCloseSummaryRequest) EffectiveIncludeStatutoryDefaults() bool {
	if r.IncludeStatutoryDefaults != nil {
		return *r.IncludeStatutoryDefaults
	}
	return false
}

// Canonical validates r and returns a deep-cloned normalized copy.
func (r MonthlyCloseSummaryRequest) Canonical() (MonthlyCloseSummaryRequest, error) {
	if _, _, err := monthlyCloseMonthBounds(r.Month); err != nil {
		return MonthlyCloseSummaryRequest{}, err
	}
	if r.AsOf != "" && r.AsOfInstant != "" {
		return MonthlyCloseSummaryRequest{}, contractjson.At("asOfInstant", errors.New("asOf and asOfInstant are mutually exclusive; supply at most one"))
	}
	if r.AsOf != "" {
		if err := validateInsurancePolicyCivilDate("asOf", r.AsOf); err != nil {
			return MonthlyCloseSummaryRequest{}, contractjson.At("asOf", err)
		}
	}
	if r.AsOfInstant != "" {
		if err := ValidateNoSecretMaterial("", r.AsOfInstant); err != nil {
			return MonthlyCloseSummaryRequest{}, contractjson.At("asOfInstant", err)
		}
		if _, err := storage.ValidateRecordedAt(r.AsOfInstant); err != nil {
			return MonthlyCloseSummaryRequest{}, contractjson.At("asOfInstant", errors.New("asOfInstant must be a valid RFC 3339 timestamp with explicit timezone offset"))
		}
	}
	if r.Scenario != "" {
		if err := validScenarioID(r.Scenario); err != nil {
			return MonthlyCloseSummaryRequest{}, contractjson.At("scenario", err)
		}
	}
	if err := validateOptionalIntRange("deadlineWindowDays", r.DeadlineWindowDays, MinMonthlyCloseSummaryDeadlineWindowDays, MaxMonthlyCloseSummaryDeadlineWindowDays); err != nil {
		return MonthlyCloseSummaryRequest{}, err
	}
	if err := validateOptionalIntRange("quoteMaxAgeDays", r.QuoteMaxAgeDays, MinMonthlyCloseQuoteMaxAgeDays, MaxMonthlyCloseQuoteMaxAgeDays); err != nil {
		return MonthlyCloseSummaryRequest{}, err
	}
	realEstateValues, err := validateRiskSlugUSDMap("realEstateMarketValues", r.RealEstateMarketValues)
	if err != nil {
		return MonthlyCloseSummaryRequest{}, err
	}
	openingREValues, err := validateRiskSlugUSDMap("openingRealEstateMarketValues", r.OpeningRealEstateMarketValues)
	if err != nil {
		return MonthlyCloseSummaryRequest{}, err
	}
	symbolPrices, err := validateRiskSymbolPrices(r.SymbolPrices)
	if err != nil {
		return MonthlyCloseSummaryRequest{}, err
	}
	employerSymbols, err := validateRiskSymbolList("employerSymbols", r.EmployerSymbols)
	if err != nil {
		return MonthlyCloseSummaryRequest{}, err
	}
	excludeDiversifiedSymbols, err := validateRiskSymbolList("excludeDiversifiedSymbols", r.ExcludeDiversifiedSymbols)
	if err != nil {
		return MonthlyCloseSummaryRequest{}, err
	}
	var extraCats []string
	if len(r.ExtraTaxAndFeeCategories) > 0 {
		seen := make(map[string]bool, len(r.ExtraTaxAndFeeCategories))
		extraCats = make([]string, 0, len(r.ExtraTaxAndFeeCategories))
		for i, rawCat := range r.ExtraTaxAndFeeCategories {
			norm := strings.ToLower(strings.TrimSpace(rawCat))
			if norm == "" || !budget.ValidEnvelopeID(norm) {
				return MonthlyCloseSummaryRequest{}, contractjson.At("extraTaxAndFeeCategories", contractjson.At(strconv.Itoa(i), fmt.Errorf("supply a lowercase spending category slug: %q", rawCat)))
			}
			if seen[norm] {
				continue
			}
			seen[norm] = true
			extraCats = append(extraCats, norm)
		}
		slices.Sort(extraCats)
	}
	var owners []RMDOwnerInput
	if r.Owners != nil {
		owners = make([]RMDOwnerInput, len(r.Owners))
		seenOwners := make(map[string]struct{}, len(r.Owners))
		for i, owner := range r.Owners {
			if err := owner.Validate(); err != nil {
				return MonthlyCloseSummaryRequest{}, contractjson.At("owners", contractjson.At(strconv.Itoa(i), err))
			}
			if _, dup := seenOwners[owner.ID]; dup {
				return MonthlyCloseSummaryRequest{}, contractjson.At("owners", contractjson.At(strconv.Itoa(i), contractjson.At("id", fmt.Errorf("duplicate owner id %q", owner.ID))))
			}
			seenOwners[owner.ID] = struct{}{}
			owners[i] = owner
		}
	}

	return MonthlyCloseSummaryRequest{
		Month:                         r.Month,
		AsOf:                          r.AsOf,
		AsOfInstant:                   r.AsOfInstant,
		Scenario:                      r.Scenario,
		DeadlineWindowDays:            cloneIntPtr(r.DeadlineWindowDays),
		QuoteMaxAgeDays:               cloneIntPtr(r.QuoteMaxAgeDays),
		RealEstateMarketValues:        realEstateValues,
		OpeningRealEstateMarketValues: openingREValues,
		SymbolPrices:                  symbolPrices,
		EmployerSymbols:               employerSymbols,
		ExcludeDiversifiedSymbols:     excludeDiversifiedSymbols,
		ExtraTaxAndFeeCategories:      extraCats,
		Owners:                        owners,
		IncludeStatutoryDefaults:      cloneBoolPtr(r.IncludeStatutoryDefaults),
	}, nil
}

// MonthlyCloseSummaryResult is the deterministic grounded household close
// summary returned by MonthlyCloseSummary and embedded in
// RunAutonomousCycleResult (MonthlyCloseSummary/v1, ADR-0007).
type MonthlyCloseSummaryResult struct {
	Month                     string                           `json:"month"`
	MonthStart                string                           `json:"monthStart"`
	MonthEnd                  string                           `json:"monthEnd"`
	ResolvedAsOf              string                           `json:"resolvedAsOf"`
	ResolvedReportingTimezone string                           `json:"resolvedReportingTimezone"`
	SnapshotDigest            string                           `json:"snapshotDigest"`
	CloseStatus               string                           `json:"closeStatus"`
	CloseRevision             Revision                         `json:"closeRevision,omitempty"`
	ChangedSinceClose         bool                             `json:"changedSinceClose"`
	ChangedDomainsSinceClose  []string                         `json:"changedDomainsSinceClose"`
	CloseSLO                  *MonthlyCloseSLOSummary          `json:"closeSlo,omitempty"`
	OpeningNetWorth           Balance                          `json:"openingNetWorth"`
	ClosingNetWorth           Balance                          `json:"closingNetWorth"`
	NetWorthBridge            NetWorthBridgeResult             `json:"netWorthBridge"`
	BudgetStatus              BudgetMonth                      `json:"budgetStatus"`
	MandateSummary            *MonthlyCloseMandateSummary      `json:"mandateSummary,omitempty"`
	CompletenessSummary       *MonthlyCloseCompletenessSummary `json:"completenessSummary,omitempty"`
	Deadlines                 HouseholdDeadlinesResult         `json:"deadlines"`
	OpenExceptions            []ExceptionState                 `json:"openExceptions"`
	RestatementPreview        *PreviewRestatementResult        `json:"restatementPreview,omitempty"`
	ActionRequired            bool                             `json:"actionRequired"`
	ActionReasons             []string                         `json:"actionReasons"`
}

// MonthlyCloseSummary deterministically aggregates a grounded household close
// summary inside a single read-only snapshot transaction (h.db.View), reusing
// C7 MonthlyCloseStatus, C7 NetWorthBridge, budget status, C5 EvaluateMandate
// summary, A2 financial completeness summary, C7 HouseholdDeadlines, sorted
// open C6 ExceptionState records, optional PreviewRestatement when drifted,
// closed 6-state CloseSLO, and exact actionRequired + sorted actionReasons.
func (h *Household) MonthlyCloseSummary(
	ctx context.Context,
	req MonthlyCloseSummaryRequest,
) (MonthlyCloseSummaryResult, error) {
	if err := ctx.Err(); err != nil {
		return MonthlyCloseSummaryResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return MonthlyCloseSummaryResult{}, err
	}
	var (
		scoped  bool
		evalNow time.Time
	)
	if h.isStandingAuthScoped() {
		scoped = true
		evalNow, err = h.standingAuthScope.sampleEvalInstant()
		if err != nil {
			return MonthlyCloseSummaryResult{}, err
		}
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (MonthlyCloseSummaryResult, error) {
		var clockPtr *resolvedStandingAuthClock
		if scoped {
			clock, clockErr := resolveStandingAuthClockTx(tx, evalNow)
			if clockErr != nil {
				return MonthlyCloseSummaryResult{}, clockErr
			}
			clockPtr = &clock
		}
		return monthlyCloseSummaryTx(ctx, tx, h.path, canon, h.standingAuthScope, clockPtr)
	})
}

func monthlyCloseSummaryTx(
	ctx context.Context,
	tx household.Reader,
	path string,
	canon MonthlyCloseSummaryRequest,
	scope *StandingAuthorizationScope,
	clock *resolvedStandingAuthClock,
) (MonthlyCloseSummaryResult, error) {
	var zero MonthlyCloseSummaryResult
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household reader is required"))
	}

	monthStart, monthEnd, err := monthlyCloseMonthBounds(canon.Month)
	if err != nil {
		return zero, err
	}
	startTime, err := parseBillVarianceMonth(canon.Month, "month")
	if err != nil {
		return zero, err
	}

	resolvedAsOf, resolvedTZ, policyEnv, hasPolicy, err := resolveMonthlyCloseDateTx(tx, canon.AsOf, canon.AsOfInstant, clock)
	if err != nil {
		return zero, err
	}

	// Build status request applying active ClosePolicy and always including A2 completeness.
	statusReq := MonthlyCloseStatusRequest{
		Month:                     canon.Month,
		AsOf:                      resolvedAsOf,
		ApplyClosePolicy:          hasPolicy,
		QuoteMaxAgeDays:           cloneIntPtr(canon.QuoteMaxAgeDays),
		Scenario:                  canon.Scenario,
		RealEstateMarketValues:    cloneUSDMap(canon.RealEstateMarketValues),
		SymbolPrices:              cloneUnitPriceMap(canon.SymbolPrices),
		EmployerSymbols:           slices.Clone(canon.EmployerSymbols),
		ExcludeDiversifiedSymbols: slices.Clone(canon.ExcludeDiversifiedSymbols),
		IncludeCompleteness:       true,
	}
	statusRes, _, _, err := monthlyCloseStatusTx(ctx, tx, path, statusReq, clock, false)
	if err != nil {
		return zero, err
	}

	var closeRevision Revision
	if statusRes.ClosedRecord != nil {
		closeRevision = statusRes.ClosedRecord.Revision
	}

	// Budget month status for canon.Month.
	budgetStatus, err := monthlyBudget(ctx, tx, canon.Month)
	if err != nil {
		return zero, err
	}

	// Mandate & completeness summaries: reuse persisted close summaries when
	// present, or evaluate live against the same snapshot when absent.
	effectiveStatusReq := statusReq
	if hasPolicy {
		effectiveStatusReq, err = applyClosePolicyToStatusRequest(statusReq, policyEnv.Payload, false)
		if err != nil {
			return zero, err
		}
	}
	mandateSummary := cloneMonthlyCloseMandateSummary(statusRes.MandateSummary)
	if mandateSummary == nil {
		_, liveMandate, mErr := evaluateMonthlyCloseMandateGate(ctx, tx, effectiveStatusReq, monthEnd)
		if mErr != nil {
			return zero, mErr
		}
		mandateSummary = liveMandate
	}
	completenessSummary := cloneMonthlyCloseCompletenessSummary(statusRes.CompletenessSummary)
	if completenessSummary == nil {
		_, liveComp, cErr := evaluateMonthlyCloseCompletenessGate(ctx, tx, effectiveStatusReq, monthStart, monthEnd)
		if cErr != nil {
			return zero, cErr
		}
		completenessSummary = liveComp
	}

	// C7 NetWorthBridge: use saved-close mode when both prior month and target
	// month are closed; otherwise use exact date mode (prevMonthEnd, monthEnd].
	prevMonth := startTime.AddDate(0, -1, 0).Format("2006-01")
	prevMonthEnd := startTime.AddDate(0, 0, -1).Format(time.DateOnly)
	var bridgeReq NetWorthBridgeRequest
	useSavedCloseBridge := false
	if statusRes.Status == MonthlyCloseStatusClosed && prevMonth >= "1900-01" {
		_, prevClosed, pErr := readActiveMonthlyCloseTx(tx, prevMonth)
		if pErr != nil {
			return zero, pErr
		}
		if prevClosed {
			useSavedCloseBridge = true
			bridgeReq = NetWorthBridgeRequest{
				FromCloseMonth:           prevMonth,
				ToCloseMonth:             canon.Month,
				ExtraTaxAndFeeCategories: slices.Clone(canon.ExtraTaxAndFeeCategories),
			}
		}
	}
	if !useSavedCloseBridge {
		fromDate := prevMonthEnd
		if startTime.Year() == monthlyCloseMinCivilYear && startTime.Month() == time.January {
			fromDate = monthStart
		}
		fromRE := canon.OpeningRealEstateMarketValues
		if fromRE == nil {
			fromRE = canon.RealEstateMarketValues
		}
		bridgeReq = NetWorthBridgeRequest{
			FromDate:                   fromDate,
			ToDate:                     monthEnd,
			FromRealEstateMarketValues: cloneUSDMap(fromRE),
			ToRealEstateMarketValues:   cloneUSDMap(canon.RealEstateMarketValues),
			ExtraTaxAndFeeCategories:   slices.Clone(canon.ExtraTaxAndFeeCategories),
		}
	}
	bridgeCanon, err := bridgeReq.Canonical()
	if err != nil {
		return zero, err
	}
	bridgeRes, err := netWorthBridgeTx(ctx, tx, bridgeCanon)
	if err != nil {
		return zero, err
	}

	// C7 HouseholdDeadlines covering overdue compliance deadlines from
	// min(monthStart, resolvedAsOf) through resolvedAsOf + deadlineWindowDays.
	// Scheduled recurring budget_bill templates prior to resolvedAsOf are
	// excluded because budget entries do not track individual payment status.
	deadlinesRes, err := monthlyCloseSummaryDeadlinesTx(ctx, tx, canon, monthStart, resolvedAsOf)
	if err != nil {
		return zero, err
	}

	// Sorted active open C6 ExceptionState records as of resolvedAsOf.
	excEnvs, err := listExceptionStatesAsOfTx(tx, resolvedAsOf)
	if err != nil {
		return zero, err
	}
	openExceptions := make([]ExceptionState, 0)
	for _, env := range excEnvs {
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if env.Payload.Status == ExceptionStatusOpen {
			openExceptions = append(openExceptions, env.Payload)
		}
	}
	slices.SortFunc(openExceptions, func(a, b ExceptionState) int {
		return strings.Compare(a.Fingerprint, b.Fingerprint)
	})

	// Optional PreviewRestatement when closed and drifted since close.
	var restatementPreview *PreviewRestatementResult
	if statusRes.Status == MonthlyCloseStatusClosed && statusRes.ChangedSinceClose {
		cascadeTrue := true
		previewReq, pErr := (PreviewRestatementRequest{
			Month:                     canon.Month,
			AsOf:                      resolvedAsOf,
			ApplyClosePolicy:          hasPolicy,
			QuoteMaxAgeDays:           cloneIntPtr(canon.QuoteMaxAgeDays),
			Scenario:                  canon.Scenario,
			RealEstateMarketValues:    cloneUSDMap(canon.RealEstateMarketValues),
			SymbolPrices:              cloneUnitPriceMap(canon.SymbolPrices),
			EmployerSymbols:           slices.Clone(canon.EmployerSymbols),
			ExcludeDiversifiedSymbols: slices.Clone(canon.ExcludeDiversifiedSymbols),
			IncludeCompleteness:       true,
			CascadeSubsequent:         &cascadeTrue,
		}).Canonical()
		if pErr != nil {
			return zero, pErr
		}
		plan, rErr := buildRestatementPlanTx(ctx, tx, path, previewReq, scope, clock, false)
		if rErr != nil {
			return zero, rErr
		}
		prevCopy := plan.preview
		restatementPreview = &prevCopy
	}

	// Exact actionRequired + sorted actionReasons (PRD v5 §4.6).
	actionReasons := computeMonthlyCloseActionReasons(
		statusRes.Status,
		statusRes.ChangedSinceClose,
		statusRes.CloseSLO,
		openExceptions,
		completenessSummary,
		deadlinesRes,
		mandateSummary,
	)

	changedDomains := slices.Clone(statusRes.ChangedDomainsSinceClose)
	if changedDomains == nil {
		changedDomains = []string{}
	}

	return MonthlyCloseSummaryResult{
		Month:                     canon.Month,
		MonthStart:                monthStart,
		MonthEnd:                  monthEnd,
		ResolvedAsOf:              resolvedAsOf,
		ResolvedReportingTimezone: resolvedTZ,
		SnapshotDigest:            statusRes.CurrentSnapshotDigest,
		CloseStatus:               statusRes.Status,
		CloseRevision:             closeRevision,
		ChangedSinceClose:         statusRes.ChangedSinceClose,
		ChangedDomainsSinceClose:  changedDomains,
		CloseSLO:                  cloneMonthlyCloseSLOSummary(statusRes.CloseSLO),
		OpeningNetWorth:           bridgeRes.OpeningNetWorth,
		ClosingNetWorth:           bridgeRes.ClosingNetWorth,
		NetWorthBridge:            bridgeRes,
		BudgetStatus:              budgetStatus,
		MandateSummary:            mandateSummary,
		CompletenessSummary:       completenessSummary,
		Deadlines:                 deadlinesRes,
		OpenExceptions:            openExceptions,
		RestatementPreview:        restatementPreview,
		ActionRequired:            len(actionReasons) > 0,
		ActionReasons:             actionReasons,
	}, nil
}

func monthlyCloseSummaryDeadlinesTx(
	ctx context.Context,
	tx household.Reader,
	canon MonthlyCloseSummaryRequest,
	monthStart string,
	resolvedAsOf string,
) (HouseholdDeadlinesResult, error) {
	asOfTime, err := validateHouseholdDeadlineCivilDate("asOf", resolvedAsOf)
	if err != nil {
		return HouseholdDeadlinesResult{}, err
	}
	windowDays := canon.EffectiveDeadlineWindowDays()
	throughTime := asOfTime.AddDate(0, 0, windowDays)
	if throughTime.Year() > householdDeadlinesMaxCivilYear {
		throughTime = time.Date(householdDeadlinesMaxCivilYear, time.December, 31, 0, 0, 0, 0, time.UTC)
	}
	through := throughTime.Format(time.DateOnly)

	from := monthStart
	if resolvedAsOf < from {
		from = resolvedAsOf
	}
	fromTime, err := validateHouseholdDeadlineCivilDate("from", from)
	if err != nil {
		return HouseholdDeadlinesResult{}, err
	}
	if civilDaySpan(fromTime, throughTime) > HouseholdDeadlinesMaxWindowDays {
		fromTime = throughTime.AddDate(0, 0, -HouseholdDeadlinesMaxWindowDays)
		from = fromTime.Format(time.DateOnly)
	}

	includeStatutory := canon.EffectiveIncludeStatutoryDefaults()
	dlReq, err := (HouseholdDeadlinesRequest{
		From:                     from,
		Through:                  through,
		AsOf:                     resolvedAsOf,
		Scenario:                 canon.Scenario,
		Owners:                   slices.Clone(canon.Owners),
		IncludeStatutoryDefaults: &includeStatutory,
	}).Canonical()
	if err != nil {
		return HouseholdDeadlinesResult{}, err
	}
	rawRes, err := householdDeadlinesTx(ctx, tx, dlReq)
	if err != nil {
		return HouseholdDeadlinesResult{}, err
	}

	// Recurring budget_bill templates do not carry payment state; exclude
	// historical budget_bill items prior to resolvedAsOf so closing a month
	// never produces false-positive overdue_critical_deadlines from regular
	// monthly budget bills while preserving all overdue compliance deadlines
	// and all upcoming budget bills in [resolvedAsOf, through].
	filtered := make([]HouseholdDeadlineItem, 0, len(rawRes.Deadlines))
	for _, item := range rawRes.Deadlines {
		if item.Category == DeadlineCategoryBudgetBill && item.DueDate < resolvedAsOf {
			continue
		}
		filtered = append(filtered, item)
	}
	return buildHouseholdDeadlinesResult(rawRes.From, rawRes.Through, rawRes.AsOf, filtered, rawRes.MissingInputs), nil
}

func computeMonthlyCloseActionReasons(
	closeStatus string,
	changedSinceClose bool,
	closeSLO *MonthlyCloseSLOSummary,
	openExceptions []ExceptionState,
	completenessSummary *MonthlyCloseCompletenessSummary,
	deadlines HouseholdDeadlinesResult,
	mandateSummary *MonthlyCloseMandateSummary,
) []string {
	reasons := make([]string, 0, 5)
	if closeSLO != nil && closeSLO.SLOStatus == MonthlyCloseSLOStatusEscalated {
		reasons = append(reasons, MonthlyCloseActionCloseSLOEscalated)
	}
	if hasOpenBlockingMonthlyCloseExceptions(openExceptions, completenessSummary) {
		reasons = append(reasons, MonthlyCloseActionOpenBlockingExceptions)
	}
	if closeStatus == MonthlyCloseStatusClosed && changedSinceClose {
		reasons = append(reasons, MonthlyCloseActionRestatementPending)
	}
	if hasOverdueCriticalMonthlyCloseDeadlines(deadlines) {
		reasons = append(reasons, MonthlyCloseActionOverdueCriticalDeadlines)
	}
	if mandateSummary != nil && mandateSummary.OverallStatus == MandateStatusBreach {
		reasons = append(reasons, MonthlyCloseActionMandateBreach)
	}
	slices.Sort(reasons)
	return reasons
}

func hasOpenBlockingMonthlyCloseExceptions(
	openExceptions []ExceptionState,
	completenessSummary *MonthlyCloseCompletenessSummary,
) bool {
	if completenessSummary != nil && completenessSummary.OpenBlockingCount > 0 {
		return true
	}
	for _, ex := range openExceptions {
		if ex.Status != ExceptionStatusOpen {
			continue
		}
		if ex.Financial == nil || ex.Financial.CloseBlocking || ex.Financial.Severity == "blocking" {
			return true
		}
	}
	return false
}

func hasOverdueCriticalMonthlyCloseDeadlines(deadlines HouseholdDeadlinesResult) bool {
	for _, item := range deadlines.Deadlines {
		if item.Status == DeadlineStatusOverdue && item.Severity == DeadlineSeverityCritical {
			return true
		}
	}
	return false
}

func cloneUSDMap(m map[string]USD) map[string]USD {
	if m == nil {
		return nil
	}
	out := make(map[string]USD, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneUnitPriceMap(m map[string]UnitPrice) map[string]UnitPrice {
	if m == nil {
		return nil
	}
	out := make(map[string]UnitPrice, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
