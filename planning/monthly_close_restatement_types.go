package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// IsValidMonthlyCloseRestatementAuthMode reports whether mode is one of the
// two canonical restatement authorization mode tokens.
func IsValidMonthlyCloseRestatementAuthMode(mode string) bool {
	return mode == MonthlyCloseRestatementAuthExplicitApproval ||
		mode == MonthlyCloseRestatementAuthStandingAuth
}

// MonthlyCloseRestatementMeta records immutable linkage, materiality, and
// authorization provenance on every restated MonthlyClose (Revision >= 2).
// Revision 1 MonthlyClose payloads MUST omit Restatement (nil) so original
// rev-1 close bytes remain byte-for-byte identical (ADR-0007 INV-0007-06).
type MonthlyCloseRestatementMeta struct {
	PriorRevision              Revision `json:"priorRevision"`
	PriorSnapshotDigest        string   `json:"priorSnapshotDigest"`
	TriggerMonth               string   `json:"triggerMonth"`
	Cascaded                   bool     `json:"cascaded,omitempty"`
	Reason                     string   `json:"reason"`
	GrossAccountDelta          Balance  `json:"grossAccountDelta"`
	NetWorthDelta              Balance  `json:"netWorthDelta"`
	AggregateMaterialityImpact Balance  `json:"aggregateMaterialityImpact"`
	AuthorizationMode          string   `json:"authorizationMode"`
	ApprovedBy                 []string `json:"approvedBy,omitempty"`
	StandingAuthGrantID        string   `json:"standingAuthGrantId,omitempty"`
	StandingAuthActorID        string   `json:"standingAuthActorId,omitempty"`
	StandingAuthUsageID        string   `json:"standingAuthUsageId,omitempty"`
	SupportingEvidenceRefs     []string `json:"supportingEvidenceRefs,omitempty"`
}

// UnmarshalJSON strictly decodes a MonthlyCloseRestatementMeta JSON object.
func (m *MonthlyCloseRestatementMeta) UnmarshalJSON(raw []byte) error {
	var wire struct {
		PriorRevision              Revision        `json:"priorRevision"`
		PriorSnapshotDigest        string          `json:"priorSnapshotDigest"`
		TriggerMonth               string          `json:"triggerMonth"`
		Cascaded                   bool            `json:"cascaded,omitempty"`
		Reason                     string          `json:"reason"`
		GrossAccountDelta          Balance         `json:"grossAccountDelta"`
		NetWorthDelta              Balance         `json:"netWorthDelta"`
		AggregateMaterialityImpact Balance         `json:"aggregateMaterialityImpact"`
		AuthorizationMode          string          `json:"authorizationMode"`
		ApprovedBy                 json.RawMessage `json:"approvedBy,omitempty"`
		StandingAuthGrantID        *string         `json:"standingAuthGrantId,omitempty"`
		StandingAuthActorID        *string         `json:"standingAuthActorId,omitempty"`
		StandingAuthUsageID        *string         `json:"standingAuthUsageId,omitempty"`
		SupportingEvidenceRefs     json.RawMessage `json:"supportingEvidenceRefs,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	approvedBy, err := decodeStrictStringSlice(wire.ApprovedBy)
	if err != nil {
		return contractjson.At("approvedBy", err)
	}
	supportingRefs, err := decodeStrictStringSlice(wire.SupportingEvidenceRefs)
	if err != nil {
		return contractjson.At("supportingEvidenceRefs", err)
	}
	grantID, err := decodeOtherAssetOptionalString("standingAuthGrantId", wire.StandingAuthGrantID)
	if err != nil {
		return err
	}
	actorID, err := decodeOtherAssetOptionalString("standingAuthActorId", wire.StandingAuthActorID)
	if err != nil {
		return err
	}
	usageID, err := decodeOtherAssetOptionalString("standingAuthUsageId", wire.StandingAuthUsageID)
	if err != nil {
		return err
	}
	decoded := MonthlyCloseRestatementMeta{
		PriorRevision:              wire.PriorRevision,
		PriorSnapshotDigest:        wire.PriorSnapshotDigest,
		TriggerMonth:               wire.TriggerMonth,
		Cascaded:                   wire.Cascaded,
		Reason:                     wire.Reason,
		GrossAccountDelta:          wire.GrossAccountDelta,
		NetWorthDelta:              wire.NetWorthDelta,
		AggregateMaterialityImpact: wire.AggregateMaterialityImpact,
		AuthorizationMode:          wire.AuthorizationMode,
		ApprovedBy:                 approvedBy,
		StandingAuthGrantID:        grantID,
		StandingAuthActorID:        actorID,
		StandingAuthUsageID:        usageID,
		SupportingEvidenceRefs:     supportingRefs,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*m = canon
	return nil
}

// Validate checks all MonthlyCloseRestatementMeta invariants without mutating m.
func (m MonthlyCloseRestatementMeta) Validate() error {
	_, err := m.Canonical()
	return err
}

// Canonical validates m and returns a normalized cloned copy.
func (m MonthlyCloseRestatementMeta) Canonical() (MonthlyCloseRestatementMeta, error) {
	if _, err := storage.ParseCanonicalRevision(m.PriorRevision.String()); err != nil {
		return MonthlyCloseRestatementMeta{}, contractjson.At("priorRevision", err)
	}
	if !isLowerHex64(m.PriorSnapshotDigest) {
		return MonthlyCloseRestatementMeta{}, contractjson.At("priorSnapshotDigest", errors.New("priorSnapshotDigest must be a 64-character lowercase hexadecimal SHA-256 digest"))
	}
	if _, _, err := monthlyCloseMonthBounds(m.TriggerMonth); err != nil {
		return MonthlyCloseRestatementMeta{}, contractjson.At("triggerMonth", err)
	}
	reason, err := normalizeMonthlyCloseRestatementReason("reason", m.Reason)
	if err != nil {
		return MonthlyCloseRestatementMeta{}, err
	}
	if v, ok := m.GrossAccountDelta.Value(); ok && v.Cents() < 0 {
		return MonthlyCloseRestatementMeta{}, contractjson.At("grossAccountDelta", errors.New("grossAccountDelta must be nonnegative"))
	}
	if v, ok := m.AggregateMaterialityImpact.Value(); ok && v.Cents() < 0 {
		return MonthlyCloseRestatementMeta{}, contractjson.At("aggregateMaterialityImpact", errors.New("aggregateMaterialityImpact must be nonnegative"))
	}
	if !IsValidMonthlyCloseRestatementAuthMode(m.AuthorizationMode) {
		return MonthlyCloseRestatementMeta{}, contractjson.At("authorizationMode", errors.New("authorizationMode must be explicit_approval or standing_auth"))
	}

	var approvedBy []string
	switch m.AuthorizationMode {
	case MonthlyCloseRestatementAuthExplicitApproval:
		if len(m.ApprovedBy) == 0 {
			return MonthlyCloseRestatementMeta{}, contractjson.At("approvedBy", errors.New("approvedBy must be non-empty when authorizationMode is explicit_approval"))
		}
		approvedBy, err = canonicalizeRestatementApprovedBy("approvedBy", m.ApprovedBy)
		if err != nil {
			return MonthlyCloseRestatementMeta{}, err
		}
		if m.StandingAuthGrantID != "" {
			return MonthlyCloseRestatementMeta{}, contractjson.At("standingAuthGrantId", errors.New("standingAuthGrantId must be omitted when authorizationMode is explicit_approval"))
		}
		if m.StandingAuthActorID != "" {
			return MonthlyCloseRestatementMeta{}, contractjson.At("standingAuthActorId", errors.New("standingAuthActorId must be omitted when authorizationMode is explicit_approval"))
		}
		if m.StandingAuthUsageID != "" {
			return MonthlyCloseRestatementMeta{}, contractjson.At("standingAuthUsageId", errors.New("standingAuthUsageId must be omitted when authorizationMode is explicit_approval"))
		}
	case MonthlyCloseRestatementAuthStandingAuth:
		if len(m.ApprovedBy) > 0 {
			return MonthlyCloseRestatementMeta{}, contractjson.At("approvedBy", errors.New("approvedBy must be omitted when authorizationMode is standing_auth"))
		}
		if err := ValidateStandingAuthGrantID(m.StandingAuthGrantID); err != nil {
			return MonthlyCloseRestatementMeta{}, contractjson.At("standingAuthGrantId", err)
		}
		if err := ValidateStandingAuthActorID(m.StandingAuthActorID); err != nil {
			return MonthlyCloseRestatementMeta{}, contractjson.At("standingAuthActorId", err)
		}
		if strings.TrimSpace(m.StandingAuthUsageID) == "" || strings.TrimSpace(m.StandingAuthUsageID) != m.StandingAuthUsageID {
			return MonthlyCloseRestatementMeta{}, contractjson.At("standingAuthUsageId", errors.New("standingAuthUsageId must be a nonblank identifier without surrounding whitespace"))
		}
	}

	supportingRefs, err := canonicalizeRestatementSupportingRefs("supportingEvidenceRefs", m.SupportingEvidenceRefs)
	if err != nil {
		return MonthlyCloseRestatementMeta{}, err
	}

	return MonthlyCloseRestatementMeta{
		PriorRevision:              m.PriorRevision,
		PriorSnapshotDigest:        m.PriorSnapshotDigest,
		TriggerMonth:               m.TriggerMonth,
		Cascaded:                   m.Cascaded,
		Reason:                     reason,
		GrossAccountDelta:          m.GrossAccountDelta,
		NetWorthDelta:              m.NetWorthDelta,
		AggregateMaterialityImpact: m.AggregateMaterialityImpact,
		AuthorizationMode:          m.AuthorizationMode,
		ApprovedBy:                 approvedBy,
		StandingAuthGrantID:        m.StandingAuthGrantID,
		StandingAuthActorID:        m.StandingAuthActorID,
		StandingAuthUsageID:        m.StandingAuthUsageID,
		SupportingEvidenceRefs:     supportingRefs,
	}, nil
}

// CanonicalForMonth validates m and checks TriggerMonth/Cascaded consistency
// against the parent MonthlyClose Month.
func (m MonthlyCloseRestatementMeta) CanonicalForMonth(month string) (MonthlyCloseRestatementMeta, error) {
	canon, err := m.Canonical()
	if err != nil {
		return MonthlyCloseRestatementMeta{}, err
	}
	if canon.TriggerMonth > month {
		return MonthlyCloseRestatementMeta{}, contractjson.At("triggerMonth", fmt.Errorf("triggerMonth %s cannot exceed close month %s", canon.TriggerMonth, month))
	}
	wantCascaded := canon.TriggerMonth < month
	if canon.Cascaded != wantCascaded {
		return MonthlyCloseRestatementMeta{}, contractjson.At("cascaded", fmt.Errorf("cascaded must be %t when triggerMonth is %s and month is %s", wantCascaded, canon.TriggerMonth, month))
	}
	return canon, nil
}

func cloneMonthlyCloseRestatementMeta(m *MonthlyCloseRestatementMeta) *MonthlyCloseRestatementMeta {
	if m == nil {
		return nil
	}
	cp := *m
	cp.ApprovedBy = slices.Clone(m.ApprovedBy)
	cp.SupportingEvidenceRefs = slices.Clone(m.SupportingEvidenceRefs)
	return &cp
}

func normalizeMonthlyCloseRestatementReason(field, raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", contractjson.At(field, errors.New("must be valid UTF-8"))
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", contractjson.At(field, errors.New("must be nonblank"))
	}
	if len(trimmed) > MonthlyCloseMaxNotesBytes {
		return "", contractjson.At(field, fmt.Errorf("must be at most %d bytes", MonthlyCloseMaxNotesBytes))
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return "", contractjson.At(field, errors.New("must not contain control characters other than newline and tab"))
		}
	}
	if err := ValidateNoSecretMaterial("", trimmed); err != nil {
		return "", contractjson.At(field, err)
	}
	return trimmed, nil
}

func canonicalizeRestatementApprovedBy(field string, raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	for i, id := range raw {
		if strings.TrimSpace(id) == "" || strings.TrimSpace(id) != id {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), errors.New("approver entity ID must be nonblank without surrounding whitespace")))
		}
		if err := validateOtherAssetProvenanceID(field, id); err != nil {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), err))
		}
		out = append(out, id)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	return slices.Clip(out), nil
}

func canonicalizeRestatementSupportingRefs(field string, raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	for i, ref := range raw {
		if !utf8.ValidString(ref) {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), errors.New("must be valid UTF-8")))
		}
		trimmed := strings.TrimSpace(ref)
		if trimmed == "" || trimmed != ref {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), errors.New("must be nonblank without surrounding whitespace")))
		}
		if len(trimmed) > 256 {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), errors.New("must be at most 256 bytes")))
		}
		for _, r := range trimmed {
			if unicode.IsControl(r) {
				return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), errors.New("must not contain control characters")))
			}
		}
		if err := ValidateNoSecretMaterial("", trimmed); err != nil {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), err))
		}
		out = append(out, trimmed)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	return slices.Clip(out), nil
}

// MonthlyCloseRestatementAccountDelta reports one account whose valuation
// changed, was added, or was removed between the prior persisted MonthlyClose
// and the recomputed balance sheet for a month.
type MonthlyCloseRestatementAccountDelta struct {
	Sleeve          string  `json:"sleeve"`
	Source          string  `json:"source"`
	ID              string  `json:"id"`
	PriorValue      Balance `json:"priorValue"`
	RecomputedValue Balance `json:"recomputedValue"`
	Delta           Balance `json:"delta"`
}

// MonthlyCloseRestatementMonthImpact summarizes exact-cent restatement impact
// and readiness for one closed month (either the target month or an affected
// subsequent closed month).
type MonthlyCloseRestatementMonthImpact struct {
	Month                    string                                `json:"month"`
	PriorRevision            Revision                              `json:"priorRevision"`
	NextRevision             Revision                              `json:"nextRevision"`
	PriorSnapshotDigest      string                                `json:"priorSnapshotDigest"`
	ChangedSinceClose        bool                                  `json:"changedSinceClose"`
	ChangedDomainsSinceClose []string                              `json:"changedDomainsSinceClose"`
	PriorNetWorth            Balance                               `json:"priorNetWorth"`
	RecomputedNetWorth       Balance                               `json:"recomputedNetWorth"`
	NetWorthDelta            Balance                               `json:"netWorthDelta"`
	GrossAccountDelta        Balance                               `json:"grossAccountDelta"`
	AccountDeltas            []MonthlyCloseRestatementAccountDelta `json:"accountDeltas"`
	CanRestate               bool                                  `json:"canRestate"`
	Blockers                 []string                              `json:"blockers"`
	Gates                    []MonthlyCloseGateResult              `json:"gates"`
	PriorBalanceSheet        MonthlyCloseBalanceSheet              `json:"priorBalanceSheet"`
	RecomputedBalanceSheet   MonthlyCloseBalanceSheet              `json:"recomputedBalanceSheet"`
}

// PreviewRestatementRequest configures a read-only restatement impact preview
// across closed month Month and any affected subsequent closed months M' > M.
type PreviewRestatementRequest struct {
	Month                        string                `json:"month"`
	AsOf                         string                `json:"asOf,omitempty"`
	AsOfInstant                  string                `json:"asOfInstant,omitempty"`
	ApplyClosePolicy             bool                  `json:"applyClosePolicy,omitempty"`
	CascadeSubsequent            *bool                 `json:"cascadeSubsequent,omitempty"`
	StandingAuth                 *StandingAuthContext  `json:"standingAuth,omitempty"`
	QuoteMaxAgeDays              *int                  `json:"quoteMaxAgeDays,omitempty"`
	Scenario                     string                `json:"scenario,omitempty"`
	RealEstateMarketValues       map[string]USD        `json:"realEstateMarketValues,omitempty"`
	SweepThroughDate             string                `json:"sweepThroughDate,omitempty"`
	SweepAccountID               string                `json:"sweepAccountId,omitempty"`
	SweepReserveFloor            *USD                  `json:"sweepReserveFloor,omitempty"`
	SweepShareBps                *int                  `json:"sweepShareBps,omitempty"`
	SweepFundingSource           *SurplusFundingSource `json:"sweepFundingSource,omitempty"`
	SymbolPrices                 map[string]UnitPrice  `json:"symbolPrices,omitempty"`
	EmployerSymbols              []string              `json:"employerSymbols,omitempty"`
	ExcludeDiversifiedSymbols    []string              `json:"excludeDiversifiedSymbols,omitempty"`
	IncludeCompleteness          bool                  `json:"includeCompleteness,omitempty"`
	RequireFinancialCompleteness bool                  `json:"requireFinancialCompleteness,omitempty"`
	AllowAuthorizedExceptions    *bool                 `json:"allowAuthorizedExceptions,omitempty"`
	CompletenessExcludedTargets  []SourceTargetRef     `json:"completenessExcludedTargets,omitempty"`
	CompletenessExcludedDomains  []string              `json:"completenessExcludedDomains,omitempty"`
	SourceDocID                  string                `json:"sourceDocId,omitempty"`
	EvidenceRefIDs               []string              `json:"evidenceRefIds,omitempty"`
	SourceAuthorityRank          *int                  `json:"sourceAuthorityRank,omitempty"`
}

// UnmarshalJSON strictly decodes a PreviewRestatementRequest JSON object.
func (r *PreviewRestatementRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Month                        string                `json:"month"`
		AsOf                         *string               `json:"asOf,omitempty"`
		AsOfInstant                  *string               `json:"asOfInstant,omitempty"`
		ApplyClosePolicy             bool                  `json:"applyClosePolicy,omitempty"`
		CascadeSubsequent            *bool                 `json:"cascadeSubsequent,omitempty"`
		StandingAuth                 json.RawMessage       `json:"standingAuth,omitempty"`
		QuoteMaxAgeDays              *int                  `json:"quoteMaxAgeDays,omitempty"`
		Scenario                     *string               `json:"scenario,omitempty"`
		RealEstateMarketValues       json.RawMessage       `json:"realEstateMarketValues,omitempty"`
		SweepThroughDate             *string               `json:"sweepThroughDate,omitempty"`
		SweepAccountID               *string               `json:"sweepAccountId,omitempty"`
		SweepReserveFloor            *USD                  `json:"sweepReserveFloor,omitempty"`
		SweepShareBps                *int                  `json:"sweepShareBps,omitempty"`
		SweepFundingSource           *SurplusFundingSource `json:"sweepFundingSource,omitempty"`
		SymbolPrices                 json.RawMessage       `json:"symbolPrices,omitempty"`
		EmployerSymbols              json.RawMessage       `json:"employerSymbols,omitempty"`
		ExcludeDiversifiedSymbols    json.RawMessage       `json:"excludeDiversifiedSymbols,omitempty"`
		IncludeCompleteness          bool                  `json:"includeCompleteness,omitempty"`
		RequireFinancialCompleteness bool                  `json:"requireFinancialCompleteness,omitempty"`
		AllowAuthorizedExceptions    *bool                 `json:"allowAuthorizedExceptions,omitempty"`
		CompletenessExcludedTargets  json.RawMessage       `json:"completenessExcludedTargets,omitempty"`
		CompletenessExcludedDomains  json.RawMessage       `json:"completenessExcludedDomains,omitempty"`
		SourceDocID                  *string               `json:"sourceDocId,omitempty"`
		EvidenceRefIDs               json.RawMessage       `json:"evidenceRefIds,omitempty"`
		SourceAuthorityRank          *int                  `json:"sourceAuthorityRank,omitempty"`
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
	standingAuth, err := decodeOptionalStandingAuthContext("standingAuth", wire.StandingAuth)
	if err != nil {
		return err
	}
	scenario, err := decodeOtherAssetOptionalString("scenario", wire.Scenario)
	if err != nil {
		return err
	}
	sweepThroughDate, err := decodeOtherAssetOptionalString("sweepThroughDate", wire.SweepThroughDate)
	if err != nil {
		return err
	}
	sweepAccountID, err := decodeOtherAssetOptionalString("sweepAccountId", wire.SweepAccountID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	realEstateMarketValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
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
	completenessExcludedTargets, err := decodeStrictSlice[SourceTargetRef](wire.CompletenessExcludedTargets)
	if err != nil {
		return contractjson.At("completenessExcludedTargets", err)
	}
	completenessExcludedDomains, err := decodeStrictStringSlice(wire.CompletenessExcludedDomains)
	if err != nil {
		return contractjson.At("completenessExcludedDomains", err)
	}
	evidenceRefIDs, err := decodeStrictStringSlice(wire.EvidenceRefIDs)
	if err != nil {
		return contractjson.At("evidenceRefIds", err)
	}

	decoded := PreviewRestatementRequest{
		Month:                        wire.Month,
		AsOf:                         asOf,
		AsOfInstant:                  asOfInstant,
		ApplyClosePolicy:             wire.ApplyClosePolicy,
		CascadeSubsequent:            wire.CascadeSubsequent,
		StandingAuth:                 standingAuth,
		QuoteMaxAgeDays:              wire.QuoteMaxAgeDays,
		Scenario:                     scenario,
		RealEstateMarketValues:       realEstateMarketValues,
		SweepThroughDate:             sweepThroughDate,
		SweepAccountID:               sweepAccountID,
		SweepReserveFloor:            wire.SweepReserveFloor,
		SweepShareBps:                wire.SweepShareBps,
		SweepFundingSource:           wire.SweepFundingSource,
		SymbolPrices:                 symbolPrices,
		EmployerSymbols:              employerSymbols,
		ExcludeDiversifiedSymbols:    excludeDiversifiedSymbols,
		IncludeCompleteness:          wire.IncludeCompleteness,
		RequireFinancialCompleteness: wire.RequireFinancialCompleteness,
		AllowAuthorizedExceptions:    wire.AllowAuthorizedExceptions,
		CompletenessExcludedTargets:  completenessExcludedTargets,
		CompletenessExcludedDomains:  completenessExcludedDomains,
		SourceDocID:                  sourceDocID,
		EvidenceRefIDs:               evidenceRefIDs,
		SourceAuthorityRank:          wire.SourceAuthorityRank,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// EffectiveCascadeSubsequent reports whether downstream affected closed months
// are cascaded (defaults to true when omitted).
func (r PreviewRestatementRequest) EffectiveCascadeSubsequent() bool {
	if r.CascadeSubsequent != nil {
		return *r.CascadeSubsequent
	}
	return true
}

// EffectiveApplyClosePolicy reports whether ClosePolicy rules apply.
func (r PreviewRestatementRequest) EffectiveApplyClosePolicy() bool {
	return r.ApplyClosePolicy || r.StandingAuth != nil
}

// StatusRequestForMonth projects the shared evaluation parameters onto a
// MonthlyCloseStatusRequest for month.
func (r PreviewRestatementRequest) StatusRequestForMonth(month string) MonthlyCloseStatusRequest {
	return MonthlyCloseStatusRequest{
		Month:                        month,
		AsOf:                         r.AsOf,
		AsOfInstant:                  r.AsOfInstant,
		ApplyClosePolicy:             r.EffectiveApplyClosePolicy(),
		QuoteMaxAgeDays:              cloneIntPtr(r.QuoteMaxAgeDays),
		Scenario:                     r.Scenario,
		RealEstateMarketValues:       maps.Clone(r.RealEstateMarketValues),
		SweepThroughDate:             r.SweepThroughDate,
		SweepAccountID:               r.SweepAccountID,
		SweepReserveFloor:            cloneUSDPtr(r.SweepReserveFloor),
		SweepShareBps:                cloneIntPtr(r.SweepShareBps),
		SweepFundingSource:           cloneSurplusFundingSource(r.SweepFundingSource),
		SymbolPrices:                 maps.Clone(r.SymbolPrices),
		EmployerSymbols:              slices.Clone(r.EmployerSymbols),
		ExcludeDiversifiedSymbols:    slices.Clone(r.ExcludeDiversifiedSymbols),
		IncludeCompleteness:          r.IncludeCompleteness,
		RequireFinancialCompleteness: r.RequireFinancialCompleteness,
		AllowAuthorizedExceptions:    cloneBoolPtr(r.AllowAuthorizedExceptions),
		CompletenessExcludedTargets:  slices.Clone(r.CompletenessExcludedTargets),
		CompletenessExcludedDomains:  slices.Clone(r.CompletenessExcludedDomains),
	}
}

// Validate checks all PreviewRestatementRequest invariants without mutating r.
func (r PreviewRestatementRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a normalized cloned copy.
func (r PreviewRestatementRequest) Canonical() (PreviewRestatementRequest, error) {
	statusReq, err := r.StatusRequestForMonth(r.Month).Canonical()
	if err != nil {
		return PreviewRestatementRequest{}, err
	}
	var standingAuth *StandingAuthContext
	if r.StandingAuth != nil {
		canonSA, err := r.StandingAuth.Canonical()
		if err != nil {
			return PreviewRestatementRequest{}, contractjson.At("standingAuth", err)
		}
		standingAuth = &canonSA
	}
	if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return PreviewRestatementRequest{}, err
	}
	evidenceRefs, err := canonicalizeRestatementSupportingRefs("evidenceRefIds", r.EvidenceRefIDs)
	if err != nil {
		return PreviewRestatementRequest{}, err
	}
	if r.SourceAuthorityRank != nil && *r.SourceAuthorityRank < 1 {
		return PreviewRestatementRequest{}, contractjson.At("sourceAuthorityRank", errors.New("sourceAuthorityRank must be >= 1"))
	}
	return PreviewRestatementRequest{
		Month:                        statusReq.Month,
		AsOf:                         statusReq.AsOf,
		AsOfInstant:                  statusReq.AsOfInstant,
		ApplyClosePolicy:             r.ApplyClosePolicy,
		CascadeSubsequent:            cloneBoolPtr(r.CascadeSubsequent),
		StandingAuth:                 standingAuth,
		QuoteMaxAgeDays:              statusReq.QuoteMaxAgeDays,
		Scenario:                     statusReq.Scenario,
		RealEstateMarketValues:       statusReq.RealEstateMarketValues,
		SweepThroughDate:             statusReq.SweepThroughDate,
		SweepAccountID:               statusReq.SweepAccountID,
		SweepReserveFloor:            statusReq.SweepReserveFloor,
		SweepShareBps:                statusReq.SweepShareBps,
		SweepFundingSource:           statusReq.SweepFundingSource,
		SymbolPrices:                 statusReq.SymbolPrices,
		EmployerSymbols:              statusReq.EmployerSymbols,
		ExcludeDiversifiedSymbols:    statusReq.ExcludeDiversifiedSymbols,
		IncludeCompleteness:          statusReq.IncludeCompleteness,
		RequireFinancialCompleteness: statusReq.RequireFinancialCompleteness,
		AllowAuthorizedExceptions:    statusReq.AllowAuthorizedExceptions,
		CompletenessExcludedTargets:  statusReq.CompletenessExcludedTargets,
		CompletenessExcludedDomains:  statusReq.CompletenessExcludedDomains,
		SourceDocID:                  r.SourceDocID,
		EvidenceRefIDs:               evidenceRefs,
		SourceAuthorityRank:          cloneIntPtr(r.SourceAuthorityRank),
	}, nil
}

// PreviewRestatementResult reports the deterministic exact-cent restatement
// impact across target month Month and all affected subsequent closed months.
type PreviewRestatementResult struct {
	Month                      string                               `json:"month"`
	ResolvedAsOf               string                               `json:"resolvedAsOf"`
	ResolvedReportingTimezone  string                               `json:"resolvedReportingTimezone"`
	CurrentSnapshotDigest      string                               `json:"currentSnapshotDigest"`
	HouseholdStateDigest       string                               `json:"householdStateDigest"`
	NeedsRestatement           bool                                 `json:"needsRestatement"`
	CanRestate                 bool                                 `json:"canRestate"`
	CascadeSubsequent          bool                                 `json:"cascadeSubsequent"`
	Blockers                   []string                             `json:"blockers"`
	Target                     MonthlyCloseRestatementMonthImpact   `json:"target"`
	AffectedSubsequent         []MonthlyCloseRestatementMonthImpact `json:"affectedSubsequent"`
	AggregateMaterialityImpact Balance                              `json:"aggregateMaterialityImpact"`
	Authorization              *EvaluateAuthorizationResult         `json:"authorization,omitempty"`
}

// RestateMonthRequest atomically persists a linked N+1 MonthlyClose for closed
// month Month (and all affected subsequent closed months M' > M when
// CascadeSubsequent is true, the default) while preserving revisions 1..N
// byte-for-byte identically.
type RestateMonthRequest struct {
	Month                        string                `json:"month"`
	ExpectedRevision             Revision              `json:"expectedRevision"`
	Reason                       string                `json:"reason"`
	ApprovedBy                   []string              `json:"approvedBy,omitempty"`
	StandingAuth                 *StandingAuthContext  `json:"standingAuth,omitempty"`
	CascadeSubsequent            *bool                 `json:"cascadeSubsequent,omitempty"`
	SupportingEvidenceRefs       []string              `json:"supportingEvidenceRefs,omitempty"`
	AsOf                         string                `json:"asOf,omitempty"`
	AsOfInstant                  string                `json:"asOfInstant,omitempty"`
	ApplyClosePolicy             bool                  `json:"applyClosePolicy,omitempty"`
	QuoteMaxAgeDays              *int                  `json:"quoteMaxAgeDays,omitempty"`
	Scenario                     string                `json:"scenario,omitempty"`
	RealEstateMarketValues       map[string]USD        `json:"realEstateMarketValues,omitempty"`
	SweepThroughDate             string                `json:"sweepThroughDate,omitempty"`
	SweepAccountID               string                `json:"sweepAccountId,omitempty"`
	SweepReserveFloor            *USD                  `json:"sweepReserveFloor,omitempty"`
	SweepShareBps                *int                  `json:"sweepShareBps,omitempty"`
	SweepFundingSource           *SurplusFundingSource `json:"sweepFundingSource,omitempty"`
	SymbolPrices                 map[string]UnitPrice  `json:"symbolPrices,omitempty"`
	EmployerSymbols              []string              `json:"employerSymbols,omitempty"`
	ExcludeDiversifiedSymbols    []string              `json:"excludeDiversifiedSymbols,omitempty"`
	IncludeCompleteness          bool                  `json:"includeCompleteness,omitempty"`
	RequireFinancialCompleteness bool                  `json:"requireFinancialCompleteness,omitempty"`
	AllowAuthorizedExceptions    *bool                 `json:"allowAuthorizedExceptions,omitempty"`
	CompletenessExcludedTargets  []SourceTargetRef     `json:"completenessExcludedTargets,omitempty"`
	CompletenessExcludedDomains  []string              `json:"completenessExcludedDomains,omitempty"`
	Notes                        string                `json:"notes,omitempty"`
	ActorEntityID                string                `json:"actorEntityId,omitempty"`
	SourceDocID                  string                `json:"sourceDocId,omitempty"`
	ProposalID                   string                `json:"proposalId,omitempty"`
	EvidenceRefIDs               []string              `json:"evidenceRefIds,omitempty"`
	SourceAuthorityRank          *int                  `json:"sourceAuthorityRank,omitempty"`
}

// UnmarshalJSON strictly decodes a RestateMonthRequest JSON object.
func (r *RestateMonthRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Month                        string                `json:"month"`
		ExpectedRevision             Revision              `json:"expectedRevision"`
		Reason                       string                `json:"reason"`
		ApprovedBy                   json.RawMessage       `json:"approvedBy,omitempty"`
		StandingAuth                 json.RawMessage       `json:"standingAuth,omitempty"`
		CascadeSubsequent            *bool                 `json:"cascadeSubsequent,omitempty"`
		SupportingEvidenceRefs       json.RawMessage       `json:"supportingEvidenceRefs,omitempty"`
		AsOf                         *string               `json:"asOf,omitempty"`
		AsOfInstant                  *string               `json:"asOfInstant,omitempty"`
		ApplyClosePolicy             bool                  `json:"applyClosePolicy,omitempty"`
		QuoteMaxAgeDays              *int                  `json:"quoteMaxAgeDays,omitempty"`
		Scenario                     *string               `json:"scenario,omitempty"`
		RealEstateMarketValues       json.RawMessage       `json:"realEstateMarketValues,omitempty"`
		SweepThroughDate             *string               `json:"sweepThroughDate,omitempty"`
		SweepAccountID               *string               `json:"sweepAccountId,omitempty"`
		SweepReserveFloor            *USD                  `json:"sweepReserveFloor,omitempty"`
		SweepShareBps                *int                  `json:"sweepShareBps,omitempty"`
		SweepFundingSource           *SurplusFundingSource `json:"sweepFundingSource,omitempty"`
		SymbolPrices                 json.RawMessage       `json:"symbolPrices,omitempty"`
		EmployerSymbols              json.RawMessage       `json:"employerSymbols,omitempty"`
		ExcludeDiversifiedSymbols    json.RawMessage       `json:"excludeDiversifiedSymbols,omitempty"`
		IncludeCompleteness          bool                  `json:"includeCompleteness,omitempty"`
		RequireFinancialCompleteness bool                  `json:"requireFinancialCompleteness,omitempty"`
		AllowAuthorizedExceptions    *bool                 `json:"allowAuthorizedExceptions,omitempty"`
		CompletenessExcludedTargets  json.RawMessage       `json:"completenessExcludedTargets,omitempty"`
		CompletenessExcludedDomains  json.RawMessage       `json:"completenessExcludedDomains,omitempty"`
		Notes                        string                `json:"notes,omitempty"`
		ActorEntityID                *string               `json:"actorEntityId,omitempty"`
		SourceDocID                  *string               `json:"sourceDocId,omitempty"`
		ProposalID                   *string               `json:"proposalId,omitempty"`
		EvidenceRefIDs               json.RawMessage       `json:"evidenceRefIds,omitempty"`
		SourceAuthorityRank          *int                  `json:"sourceAuthorityRank,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	approvedBy, err := decodeStrictStringSlice(wire.ApprovedBy)
	if err != nil {
		return contractjson.At("approvedBy", err)
	}
	standingAuth, err := decodeOptionalStandingAuthContext("standingAuth", wire.StandingAuth)
	if err != nil {
		return err
	}
	supportingRefs, err := decodeStrictStringSlice(wire.SupportingEvidenceRefs)
	if err != nil {
		return contractjson.At("supportingEvidenceRefs", err)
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
	sweepThroughDate, err := decodeOtherAssetOptionalString("sweepThroughDate", wire.SweepThroughDate)
	if err != nil {
		return err
	}
	sweepAccountID, err := decodeOtherAssetOptionalString("sweepAccountId", wire.SweepAccountID)
	if err != nil {
		return err
	}
	actorEntityID, err := decodeOtherAssetOptionalString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOtherAssetOptionalString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	realEstateMarketValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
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
	completenessExcludedTargets, err := decodeStrictSlice[SourceTargetRef](wire.CompletenessExcludedTargets)
	if err != nil {
		return contractjson.At("completenessExcludedTargets", err)
	}
	completenessExcludedDomains, err := decodeStrictStringSlice(wire.CompletenessExcludedDomains)
	if err != nil {
		return contractjson.At("completenessExcludedDomains", err)
	}
	evidenceRefIDs, err := decodeStrictStringSlice(wire.EvidenceRefIDs)
	if err != nil {
		return contractjson.At("evidenceRefIds", err)
	}

	decoded := RestateMonthRequest{
		Month:                        wire.Month,
		ExpectedRevision:             wire.ExpectedRevision,
		Reason:                       wire.Reason,
		ApprovedBy:                   approvedBy,
		StandingAuth:                 standingAuth,
		CascadeSubsequent:            wire.CascadeSubsequent,
		SupportingEvidenceRefs:       supportingRefs,
		AsOf:                         asOf,
		AsOfInstant:                  asOfInstant,
		ApplyClosePolicy:             wire.ApplyClosePolicy,
		QuoteMaxAgeDays:              wire.QuoteMaxAgeDays,
		Scenario:                     scenario,
		RealEstateMarketValues:       realEstateMarketValues,
		SweepThroughDate:             sweepThroughDate,
		SweepAccountID:               sweepAccountID,
		SweepReserveFloor:            wire.SweepReserveFloor,
		SweepShareBps:                wire.SweepShareBps,
		SweepFundingSource:           wire.SweepFundingSource,
		SymbolPrices:                 symbolPrices,
		EmployerSymbols:              employerSymbols,
		ExcludeDiversifiedSymbols:    excludeDiversifiedSymbols,
		IncludeCompleteness:          wire.IncludeCompleteness,
		RequireFinancialCompleteness: wire.RequireFinancialCompleteness,
		AllowAuthorizedExceptions:    wire.AllowAuthorizedExceptions,
		CompletenessExcludedTargets:  completenessExcludedTargets,
		CompletenessExcludedDomains:  completenessExcludedDomains,
		Notes:                        wire.Notes,
		ActorEntityID:                actorEntityID,
		SourceDocID:                  sourceDocID,
		ProposalID:                   proposalID,
		EvidenceRefIDs:               evidenceRefIDs,
		SourceAuthorityRank:          wire.SourceAuthorityRank,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// EffectiveCascadeSubsequent reports whether downstream affected closed months
// are cascaded (defaults to true when omitted).
func (r RestateMonthRequest) EffectiveCascadeSubsequent() bool {
	if r.CascadeSubsequent != nil {
		return *r.CascadeSubsequent
	}
	return true
}

// EffectiveApplyClosePolicy reports whether ClosePolicy rules apply.
func (r RestateMonthRequest) EffectiveApplyClosePolicy() bool {
	return r.ApplyClosePolicy || r.StandingAuth != nil
}

// PreviewRequest projects r onto a PreviewRestatementRequest.
func (r RestateMonthRequest) PreviewRequest() PreviewRestatementRequest {
	return PreviewRestatementRequest{
		Month:                        r.Month,
		AsOf:                         r.AsOf,
		AsOfInstant:                  r.AsOfInstant,
		ApplyClosePolicy:             r.ApplyClosePolicy,
		CascadeSubsequent:            cloneBoolPtr(r.CascadeSubsequent),
		StandingAuth:                 cloneStandingAuthContext(r.StandingAuth),
		QuoteMaxAgeDays:              cloneIntPtr(r.QuoteMaxAgeDays),
		Scenario:                     r.Scenario,
		RealEstateMarketValues:       maps.Clone(r.RealEstateMarketValues),
		SweepThroughDate:             r.SweepThroughDate,
		SweepAccountID:               r.SweepAccountID,
		SweepReserveFloor:            cloneUSDPtr(r.SweepReserveFloor),
		SweepShareBps:                cloneIntPtr(r.SweepShareBps),
		SweepFundingSource:           cloneSurplusFundingSource(r.SweepFundingSource),
		SymbolPrices:                 maps.Clone(r.SymbolPrices),
		EmployerSymbols:              slices.Clone(r.EmployerSymbols),
		ExcludeDiversifiedSymbols:    slices.Clone(r.ExcludeDiversifiedSymbols),
		IncludeCompleteness:          r.IncludeCompleteness,
		RequireFinancialCompleteness: r.RequireFinancialCompleteness,
		AllowAuthorizedExceptions:    cloneBoolPtr(r.AllowAuthorizedExceptions),
		CompletenessExcludedTargets:  slices.Clone(r.CompletenessExcludedTargets),
		CompletenessExcludedDomains:  slices.Clone(r.CompletenessExcludedDomains),
		SourceDocID:                  r.SourceDocID,
		EvidenceRefIDs:               slices.Clone(r.EvidenceRefIDs),
		SourceAuthorityRank:          cloneIntPtr(r.SourceAuthorityRank),
	}
}

// Validate checks all RestateMonthRequest invariants without mutating r.
func (r RestateMonthRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a normalized cloned copy.
func (r RestateMonthRequest) Canonical() (RestateMonthRequest, error) {
	previewReq, err := r.PreviewRequest().Canonical()
	if err != nil {
		return RestateMonthRequest{}, err
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return RestateMonthRequest{}, contractjson.At("expectedRevision", err)
	}
	reason, err := normalizeMonthlyCloseRestatementReason("reason", r.Reason)
	if err != nil {
		return RestateMonthRequest{}, err
	}
	hasApprovedBy := len(r.ApprovedBy) > 0
	hasStandingAuth := previewReq.StandingAuth != nil
	if hasApprovedBy && hasStandingAuth {
		return RestateMonthRequest{}, contractjson.At("standingAuth", errors.New("approvedBy and standingAuth are mutually exclusive; supply exactly one"))
	}
	if !hasApprovedBy && !hasStandingAuth {
		return RestateMonthRequest{}, contractjson.At("approvedBy", errors.New("either approvedBy or standingAuth is required"))
	}
	var approvedBy []string
	if hasApprovedBy {
		approvedBy, err = canonicalizeRestatementApprovedBy("approvedBy", r.ApprovedBy)
		if err != nil {
			return RestateMonthRequest{}, err
		}
	}
	if hasStandingAuth && previewReq.StandingAuth.ExpectedSnapshotDigest == "" {
		return RestateMonthRequest{}, contractjson.At("standingAuth", contractjson.At("expectedSnapshotDigest", errors.New("expectedSnapshotDigest is required for standing-authorized restate-month")))
	}
	supportingRefs, err := canonicalizeRestatementSupportingRefs("supportingEvidenceRefs", r.SupportingEvidenceRefs)
	if err != nil {
		return RestateMonthRequest{}, err
	}
	notes, err := normalizeMonthlyCloseNotes(r.Notes)
	if err != nil {
		return RestateMonthRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return RestateMonthRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
		return RestateMonthRequest{}, err
	}

	return RestateMonthRequest{
		Month:                        previewReq.Month,
		ExpectedRevision:             r.ExpectedRevision,
		Reason:                       reason,
		ApprovedBy:                   approvedBy,
		StandingAuth:                 previewReq.StandingAuth,
		CascadeSubsequent:            previewReq.CascadeSubsequent,
		SupportingEvidenceRefs:       supportingRefs,
		AsOf:                         previewReq.AsOf,
		AsOfInstant:                  previewReq.AsOfInstant,
		ApplyClosePolicy:             r.ApplyClosePolicy,
		QuoteMaxAgeDays:              previewReq.QuoteMaxAgeDays,
		Scenario:                     previewReq.Scenario,
		RealEstateMarketValues:       previewReq.RealEstateMarketValues,
		SweepThroughDate:             previewReq.SweepThroughDate,
		SweepAccountID:               previewReq.SweepAccountID,
		SweepReserveFloor:            previewReq.SweepReserveFloor,
		SweepShareBps:                previewReq.SweepShareBps,
		SweepFundingSource:           previewReq.SweepFundingSource,
		SymbolPrices:                 previewReq.SymbolPrices,
		EmployerSymbols:              previewReq.EmployerSymbols,
		ExcludeDiversifiedSymbols:    previewReq.ExcludeDiversifiedSymbols,
		IncludeCompleteness:          previewReq.IncludeCompleteness,
		RequireFinancialCompleteness: previewReq.RequireFinancialCompleteness,
		AllowAuthorizedExceptions:    previewReq.AllowAuthorizedExceptions,
		CompletenessExcludedTargets:  previewReq.CompletenessExcludedTargets,
		CompletenessExcludedDomains:  previewReq.CompletenessExcludedDomains,
		Notes:                        notes,
		ActorEntityID:                r.ActorEntityID,
		SourceDocID:                  previewReq.SourceDocID,
		ProposalID:                   r.ProposalID,
		EvidenceRefIDs:               previewReq.EvidenceRefIDs,
		SourceAuthorityRank:          previewReq.SourceAuthorityRank,
	}, nil
}

// RestateMonthResult returns the atomically persisted linked N+1 MonthlyClose
// for the target month, any cascaded subsequent closed months, and the
// StandingAuthorizationUsage receipt when standing-authorized.
type RestateMonthResult struct {
	Month                      string                                         `json:"month"`
	ResolvedAsOf               string                                         `json:"resolvedAsOf"`
	ResolvedReportingTimezone  string                                         `json:"resolvedReportingTimezone"`
	CascadeSubsequent          bool                                           `json:"cascadeSubsequent"`
	AggregateMaterialityImpact Balance                                        `json:"aggregateMaterialityImpact"`
	Target                     VersionedEnvelope[MonthlyClose]                `json:"target"`
	Cascaded                   []VersionedEnvelope[MonthlyClose]              `json:"cascaded"`
	StandingAuthUsage          *VersionedEnvelope[StandingAuthorizationUsage] `json:"standingAuthUsage,omitempty"`
}
