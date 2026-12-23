package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// SyncCoverageSchemaVersion is the current VersionedEnvelope schemaVersion for SyncCoverage payloads.
	SyncCoverageSchemaVersion = 1

	syncCoverageCollection         = "v1/synccoverage"
	syncCoverageRevisionCollection = "v1/synccoveragerev"

	SyncCoverageMaxErrorCodeBytes    = 64
	SyncCoverageMaxErrorMessageBytes = 240
	SyncCoverageMaxResumeCursorBytes = 256

	// CoverageGapReason canonical values.
	CoverageGapReasonMissingWindow  = "missing_window"
	CoverageGapReasonPartialFailure = "partial_failure"
	CoverageGapReasonUnavailable    = "unavailable"
)

// SyncCoverageStatus is the closed enum of 6 persisted SyncCoverage statuses.
type SyncCoverageStatus string

const (
	SyncCoverageStatusComplete       SyncCoverageStatus = "complete"
	SyncCoverageStatusNoActivity     SyncCoverageStatus = "no_activity"
	SyncCoverageStatusPartialFailure SyncCoverageStatus = "partial_failure"
	SyncCoverageStatusStale          SyncCoverageStatus = "stale"
	SyncCoverageStatusUnavailable    SyncCoverageStatus = "unavailable"
	SyncCoverageStatusUnsupported    SyncCoverageStatus = "unsupported"
)

// IsValid reports whether s is one of the 6 canonical SyncCoverageStatus values.
func (s SyncCoverageStatus) IsValid() bool {
	switch s {
	case SyncCoverageStatusComplete,
		SyncCoverageStatusNoActivity,
		SyncCoverageStatusPartialFailure,
		SyncCoverageStatusStale,
		SyncCoverageStatusUnavailable,
		SyncCoverageStatusUnsupported:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for s.
func (s SyncCoverageStatus) String() string { return string(s) }

// EffectiveCoverageStatus is the closed enum of 8 evaluated coverage statuses
// returned by AssessSourceCoverage.
type EffectiveCoverageStatus string

const (
	EffectiveCoverageComplete          EffectiveCoverageStatus = "complete"
	EffectiveCoverageNoActivity        EffectiveCoverageStatus = "no_activity"
	EffectiveCoverageIncompleteHistory EffectiveCoverageStatus = "incomplete_history"
	EffectiveCoveragePartialFailure    EffectiveCoverageStatus = "partial_failure"
	EffectiveCoverageStale             EffectiveCoverageStatus = "stale"
	EffectiveCoverageUnavailable       EffectiveCoverageStatus = "unavailable"
	EffectiveCoverageNeverSynced       EffectiveCoverageStatus = "never_synced"
	EffectiveCoverageUnsupported       EffectiveCoverageStatus = "unsupported"
)

// IsValid reports whether s is one of the 8 canonical EffectiveCoverageStatus values.
func (s EffectiveCoverageStatus) IsValid() bool {
	switch s {
	case EffectiveCoverageComplete,
		EffectiveCoverageNoActivity,
		EffectiveCoverageIncompleteHistory,
		EffectiveCoveragePartialFailure,
		EffectiveCoverageStale,
		EffectiveCoverageUnavailable,
		EffectiveCoverageNeverSynced,
		EffectiveCoverageUnsupported:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for s.
func (s EffectiveCoverageStatus) String() string { return string(s) }

// IsValidCoverageGapReason reports whether reason is one of the 3 canonical CoverageGap reasons.
func IsValidCoverageGapReason(reason string) bool {
	switch reason {
	case CoverageGapReasonMissingWindow,
		CoverageGapReasonPartialFailure,
		CoverageGapReasonUnavailable:
		return true
	default:
		return false
	}
}

// FormatSyncCoverageID constructs the canonical composite key
// "<sourceId>|<domain>|<scope>" where scope is "*" when targetRef is empty or
// the canonical SourceTargetRef otherwise.
func FormatSyncCoverageID(sourceID string, domain DataSourceDomain, targetRef SourceTargetRef) (string, error) {
	if err := ValidateDataSourceID(sourceID); err != nil {
		return "", contractjson.At("sourceId", err)
	}
	if !domain.IsValid() {
		return "", contractjson.At("domain", errors.New("domain must be a canonical data source domain"))
	}
	scope := "*"
	if !targetRef.IsEmpty() {
		if domain.IsGlobal() {
			return "", contractjson.At("targetRef", fmt.Errorf("targetRef must be omitted for global domain %q", domain))
		}
		canonRef, err := ParseSourceTargetRef(string(targetRef))
		if err != nil {
			return "", contractjson.At("targetRef", err)
		}
		scope = string(canonRef)
	}
	return sourceID + "|" + string(domain) + "|" + scope, nil
}

// DateRange represents an inclusive civil-date interval [From, Through] (YYYY-MM-DD).
type DateRange struct {
	From    string `json:"from"`
	Through string `json:"through"`
}

// UnmarshalJSON strictly decodes DateRange.
func (r *DateRange) UnmarshalJSON(raw []byte) error {
	type wire DateRange
	if err := contractjson.Object(raw, (*wire)(r)); err != nil {
		return err
	}
	return r.Validate()
}

// Validate checks that From and Through are valid civil dates with From <= Through.
func (r DateRange) Validate() error {
	if err := validateOtherAssetEffectiveAt(r.From); err != nil {
		return contractjson.At("from", err)
	}
	if err := validateOtherAssetEffectiveAt(r.Through); err != nil {
		return contractjson.At("through", err)
	}
	if r.From > r.Through {
		return contractjson.At("through", fmt.Errorf("through %s cannot precede from %s", r.Through, r.From))
	}
	return nil
}

// CompareDateRange orders DateRanges canonically by (From, Through).
func CompareDateRange(a, b DateRange) int {
	if c := strings.Compare(a.From, b.From); c != 0 {
		return c
	}
	return strings.Compare(a.Through, b.Through)
}

// CoverageGap records one uncovered or failed civil-date interval.
type CoverageGap struct {
	From    string `json:"from"`
	Through string `json:"through"`
	Reason  string `json:"reason"`
}

// UnmarshalJSON strictly decodes CoverageGap.
func (g *CoverageGap) UnmarshalJSON(raw []byte) error {
	type wire CoverageGap
	if err := contractjson.Object(raw, (*wire)(g)); err != nil {
		return err
	}
	return g.Validate()
}

// Validate checks CoverageGap date bounds and canonical reason.
func (g CoverageGap) Validate() error {
	if err := validateOtherAssetEffectiveAt(g.From); err != nil {
		return contractjson.At("from", err)
	}
	if err := validateOtherAssetEffectiveAt(g.Through); err != nil {
		return contractjson.At("through", err)
	}
	if g.From > g.Through {
		return contractjson.At("through", fmt.Errorf("through %s cannot precede from %s", g.Through, g.From))
	}
	if !IsValidCoverageGapReason(g.Reason) {
		return contractjson.At("reason", errors.New("reason must be missing_window, partial_failure, or unavailable"))
	}
	return nil
}

// CompareCoverageGap orders CoverageGaps canonically by (From, Through, Reason).
func CompareCoverageGap(a, b CoverageGap) int {
	if c := strings.Compare(a.From, b.From); c != 0 {
		return c
	}
	if c := strings.Compare(a.Through, b.Through); c != 0 {
		return c
	}
	return strings.Compare(a.Reason, b.Reason)
}

// SyncCoverage is the v1 domain payload persisted inside a C0
// VersionedEnvelope[SyncCoverage] under v1/synccoverage and v1/synccoveragerev
// keyed by "<sourceId>|<domain>|<scope>".
type SyncCoverage struct {
	ID                   string             `json:"id"`
	SourceID             string             `json:"sourceId"`
	Domain               DataSourceDomain   `json:"domain"`
	TargetRef            SourceTargetRef    `json:"targetRef,omitempty"`
	Status               SyncCoverageStatus `json:"status"`
	CoveredFrom          string             `json:"coveredFrom,omitempty"`
	CoveredThrough       string             `json:"coveredThrough,omitempty"`
	CoveredWindows       []DateRange        `json:"coveredWindows,omitempty"`
	Gaps                 []CoverageGap      `json:"gaps,omitempty"`
	LastSyncedAt         string             `json:"lastSyncedAt"`
	LastSuccessfulSyncAt string             `json:"lastSuccessfulSyncAt,omitempty"`
	NewRecordCount       int                `json:"newRecordCount"`
	UnchangedRecordCount int                `json:"unchangedRecordCount,omitempty"`
	ErrorCode            string             `json:"errorCode,omitempty"`
	ErrorMessage         string             `json:"errorMessage,omitempty"`
	ResumeCursor         string             `json:"resumeCursor,omitempty"`
	SourceDocID          string             `json:"sourceDocId,omitempty"`
}

// UnmarshalJSON strictly decodes a SyncCoverage JSON object.
func (c *SyncCoverage) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                   string             `json:"id"`
		SourceID             string             `json:"sourceId"`
		Domain               DataSourceDomain   `json:"domain"`
		TargetRef            *SourceTargetRef   `json:"targetRef,omitempty"`
		Status               SyncCoverageStatus `json:"status"`
		CoveredFrom          *string            `json:"coveredFrom,omitempty"`
		CoveredThrough       *string            `json:"coveredThrough,omitempty"`
		CoveredWindows       json.RawMessage    `json:"coveredWindows,omitempty"`
		Gaps                 json.RawMessage    `json:"gaps,omitempty"`
		LastSyncedAt         string             `json:"lastSyncedAt"`
		LastSuccessfulSyncAt *string            `json:"lastSuccessfulSyncAt,omitempty"`
		NewRecordCount       int                `json:"newRecordCount"`
		UnchangedRecordCount int                `json:"unchangedRecordCount,omitempty"`
		ErrorCode            *string            `json:"errorCode,omitempty"`
		ErrorMessage         string             `json:"errorMessage,omitempty"`
		ResumeCursor         *string            `json:"resumeCursor,omitempty"`
		SourceDocID          *string            `json:"sourceDocId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var targetRef SourceTargetRef
	if wire.TargetRef != nil {
		targetRef = *wire.TargetRef
	}
	coveredFrom, err := decodeOtherAssetOptionalString("coveredFrom", wire.CoveredFrom)
	if err != nil {
		return err
	}
	coveredThrough, err := decodeOtherAssetOptionalString("coveredThrough", wire.CoveredThrough)
	if err != nil {
		return err
	}
	coveredWindows, err := decodeStrictSlice[DateRange](wire.CoveredWindows)
	if err != nil {
		return contractjson.At("coveredWindows", err)
	}
	gaps, err := decodeStrictSlice[CoverageGap](wire.Gaps)
	if err != nil {
		return contractjson.At("gaps", err)
	}
	lastSuccess, err := decodeOtherAssetOptionalString("lastSuccessfulSyncAt", wire.LastSuccessfulSyncAt)
	if err != nil {
		return err
	}
	errorCode, err := decodeOtherAssetOptionalString("errorCode", wire.ErrorCode)
	if err != nil {
		return err
	}
	resumeCursor, err := decodeOtherAssetOptionalString("resumeCursor", wire.ResumeCursor)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	decoded := SyncCoverage{
		ID:                   wire.ID,
		SourceID:             wire.SourceID,
		Domain:               wire.Domain,
		TargetRef:            targetRef,
		Status:               wire.Status,
		CoveredFrom:          coveredFrom,
		CoveredThrough:       coveredThrough,
		CoveredWindows:       coveredWindows,
		Gaps:                 gaps,
		LastSyncedAt:         wire.LastSyncedAt,
		LastSuccessfulSyncAt: lastSuccess,
		NewRecordCount:       wire.NewRecordCount,
		UnchangedRecordCount: wire.UnchangedRecordCount,
		ErrorCode:            errorCode,
		ErrorMessage:         wire.ErrorMessage,
		ResumeCursor:         resumeCursor,
		SourceDocID:          sourceDocID,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*c = canon
	return nil
}

// Validate checks SyncCoverage invariants without mutating c.
func (c SyncCoverage) Validate() error {
	_, err := c.Canonical()
	return err
}

// Canonical validates c and returns a cloned copy with coveredWindows and gaps
// in deterministic canonical order.
func (c SyncCoverage) Canonical() (SyncCoverage, error) {
	wantID, err := FormatSyncCoverageID(c.SourceID, c.Domain, c.TargetRef)
	if err != nil {
		return SyncCoverage{}, err
	}
	if c.ID != wantID {
		return SyncCoverage{}, contractjson.At("id", fmt.Errorf("id must equal canonical composite key %q", wantID))
	}
	if !c.Status.IsValid() {
		return SyncCoverage{}, contractjson.At("status", errors.New("status must be complete, no_activity, partial_failure, stale, unavailable, or unsupported"))
	}
	if err := validateOptionalDateRangePair("coveredFrom", c.CoveredFrom, "coveredThrough", c.CoveredThrough); err != nil {
		return SyncCoverage{}, err
	}
	var windowsOut []DateRange
	if len(c.CoveredWindows) > 0 {
		windowsOut = make([]DateRange, len(c.CoveredWindows))
		for i, w := range c.CoveredWindows {
			if err := w.Validate(); err != nil {
				return SyncCoverage{}, contractjson.At("coveredWindows", contractjson.At(strconv.Itoa(i), err))
			}
			windowsOut[i] = w
		}
		slices.SortFunc(windowsOut, CompareDateRange)
		for i := 1; i < len(windowsOut); i++ {
			if windowsOut[i].From <= windowsOut[i-1].Through {
				return SyncCoverage{}, contractjson.At("coveredWindows", contractjson.At(strconv.Itoa(i), errors.New("coveredWindows must be disjoint and coalesced")))
			}
		}
		if c.CoveredFrom != windowsOut[0].From {
			return SyncCoverage{}, contractjson.At("coveredFrom", fmt.Errorf("coveredFrom must match earliest covered window %s", windowsOut[0].From))
		}
		if c.CoveredThrough != windowsOut[len(windowsOut)-1].Through {
			return SyncCoverage{}, contractjson.At("coveredThrough", fmt.Errorf("coveredThrough must match latest covered window %s", windowsOut[len(windowsOut)-1].Through))
		}
	}
	var gapsOut []CoverageGap
	if len(c.Gaps) > 0 {
		gapsOut = make([]CoverageGap, len(c.Gaps))
		for i, g := range c.Gaps {
			if err := g.Validate(); err != nil {
				return SyncCoverage{}, contractjson.At("gaps", contractjson.At(strconv.Itoa(i), err))
			}
			gapsOut[i] = g
		}
		slices.SortFunc(gapsOut, CompareCoverageGap)
	}
	if _, err := storage.ValidateRecordedAt(c.LastSyncedAt); err != nil {
		return SyncCoverage{}, contractjson.At("lastSyncedAt", contractjson.Invalid(err))
	}
	if c.LastSuccessfulSyncAt != "" {
		if _, err := storage.ValidateRecordedAt(c.LastSuccessfulSyncAt); err != nil {
			return SyncCoverage{}, contractjson.At("lastSuccessfulSyncAt", contractjson.Invalid(err))
		}
	}
	if c.NewRecordCount < 0 {
		return SyncCoverage{}, contractjson.At("newRecordCount", errors.New("newRecordCount must be nonnegative"))
	}
	if c.UnchangedRecordCount < 0 {
		return SyncCoverage{}, contractjson.At("unchangedRecordCount", errors.New("unchangedRecordCount must be nonnegative"))
	}
	if c.Status == SyncCoverageStatusNoActivity {
		if c.NewRecordCount != 0 {
			return SyncCoverage{}, contractjson.At("newRecordCount", errors.New("newRecordCount must be 0 when status is no_activity"))
		}
		if c.ErrorCode != "" {
			return SyncCoverage{}, contractjson.At("errorCode", errors.New("errorCode must be omitted when status is no_activity"))
		}
	}
	if (c.Status == SyncCoverageStatusPartialFailure || c.Status == SyncCoverageStatusUnavailable) && c.ErrorCode == "" {
		return SyncCoverage{}, contractjson.At("errorCode", fmt.Errorf("errorCode is required when status is %s", c.Status))
	}
	if c.ErrorCode != "" {
		if err := validateBoundedSingleLine("errorCode", c.ErrorCode, SyncCoverageMaxErrorCodeBytes); err != nil {
			return SyncCoverage{}, err
		}
		if err := ValidateNoCredentialMaterial("errorCode", c.ErrorCode); err != nil {
			return SyncCoverage{}, err
		}
	}
	if err := validateBoundedMultilineNote("errorMessage", c.ErrorMessage, SyncCoverageMaxErrorMessageBytes); err != nil {
		return SyncCoverage{}, err
	}
	if c.ResumeCursor != "" {
		if err := validateBoundedSingleLine("resumeCursor", c.ResumeCursor, SyncCoverageMaxResumeCursorBytes); err != nil {
			return SyncCoverage{}, err
		}
		if err := ValidateNoCredentialMaterial("resumeCursor", c.ResumeCursor); err != nil {
			return SyncCoverage{}, err
		}
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", c.SourceDocID); err != nil {
		return SyncCoverage{}, err
	}

	out := c
	out.CoveredWindows = windowsOut
	out.Gaps = gapsOut
	return out, nil
}

// RecordSyncCoverageRequest records one sync attempt watermark/status update.
type RecordSyncCoverageRequest struct {
	SourceID             string             `json:"sourceId"`
	Domain               DataSourceDomain   `json:"domain"`
	TargetRef            SourceTargetRef    `json:"targetRef,omitempty"`
	Status               SyncCoverageStatus `json:"status"`
	CoveredFrom          string             `json:"coveredFrom,omitempty"`
	CoveredThrough       string             `json:"coveredThrough,omitempty"`
	FailedWindowFrom     string             `json:"failedWindowFrom,omitempty"`
	FailedWindowThrough  string             `json:"failedWindowThrough,omitempty"`
	LastSyncedAt         string             `json:"lastSyncedAt"`
	NewRecordCount       int                `json:"newRecordCount,omitempty"`
	UnchangedRecordCount int                `json:"unchangedRecordCount,omitempty"`
	ErrorCode            string             `json:"errorCode,omitempty"`
	ErrorMessage         string             `json:"errorMessage,omitempty"`
	ResumeCursor         string             `json:"resumeCursor,omitempty"`
	AllowBackfill        bool               `json:"allowBackfill,omitempty"`
	EffectiveAt          string             `json:"effectiveAt,omitempty"`
	ActorEntityID        string             `json:"actorEntityId,omitempty"`
	SourceDocID          string             `json:"sourceDocId,omitempty"`
	ProposalID           string             `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes RecordSyncCoverageRequest.
func (r *RecordSyncCoverageRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		SourceID             string             `json:"sourceId"`
		Domain               DataSourceDomain   `json:"domain"`
		TargetRef            *SourceTargetRef   `json:"targetRef,omitempty"`
		Status               SyncCoverageStatus `json:"status"`
		CoveredFrom          *string            `json:"coveredFrom,omitempty"`
		CoveredThrough       *string            `json:"coveredThrough,omitempty"`
		FailedWindowFrom     *string            `json:"failedWindowFrom,omitempty"`
		FailedWindowThrough  *string            `json:"failedWindowThrough,omitempty"`
		LastSyncedAt         string             `json:"lastSyncedAt"`
		NewRecordCount       int                `json:"newRecordCount,omitempty"`
		UnchangedRecordCount int                `json:"unchangedRecordCount,omitempty"`
		ErrorCode            *string            `json:"errorCode,omitempty"`
		ErrorMessage         string             `json:"errorMessage,omitempty"`
		ResumeCursor         *string            `json:"resumeCursor,omitempty"`
		AllowBackfill        bool               `json:"allowBackfill,omitempty"`
		EffectiveAt          *string            `json:"effectiveAt,omitempty"`
		ActorEntityID        *string            `json:"actorEntityId,omitempty"`
		SourceDocID          *string            `json:"sourceDocId,omitempty"`
		ProposalID           *string            `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var targetRef SourceTargetRef
	if wire.TargetRef != nil {
		targetRef = *wire.TargetRef
	}
	coveredFrom, err := decodeOtherAssetOptionalString("coveredFrom", wire.CoveredFrom)
	if err != nil {
		return err
	}
	coveredThrough, err := decodeOtherAssetOptionalString("coveredThrough", wire.CoveredThrough)
	if err != nil {
		return err
	}
	failedFrom, err := decodeOtherAssetOptionalString("failedWindowFrom", wire.FailedWindowFrom)
	if err != nil {
		return err
	}
	failedThrough, err := decodeOtherAssetOptionalString("failedWindowThrough", wire.FailedWindowThrough)
	if err != nil {
		return err
	}
	errorCode, err := decodeOtherAssetOptionalString("errorCode", wire.ErrorCode)
	if err != nil {
		return err
	}
	resumeCursor, err := decodeOtherAssetOptionalString("resumeCursor", wire.ResumeCursor)
	if err != nil {
		return err
	}
	effectiveAt, err := decodeOtherAssetOptionalString("effectiveAt", wire.EffectiveAt)
	if err != nil {
		return err
	}
	actorID, err := decodeOtherAssetOptionalString("actorEntityId", wire.ActorEntityID)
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
	decoded := RecordSyncCoverageRequest{
		SourceID:             wire.SourceID,
		Domain:               wire.Domain,
		TargetRef:            targetRef,
		Status:               wire.Status,
		CoveredFrom:          coveredFrom,
		CoveredThrough:       coveredThrough,
		FailedWindowFrom:     failedFrom,
		FailedWindowThrough:  failedThrough,
		LastSyncedAt:         wire.LastSyncedAt,
		NewRecordCount:       wire.NewRecordCount,
		UnchangedRecordCount: wire.UnchangedRecordCount,
		ErrorCode:            errorCode,
		ErrorMessage:         wire.ErrorMessage,
		ResumeCursor:         resumeCursor,
		AllowBackfill:        wire.AllowBackfill,
		EffectiveAt:          effectiveAt,
		ActorEntityID:        actorID,
		SourceDocID:          sourceDocID,
		ProposalID:           proposalID,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks RecordSyncCoverageRequest invariants.
func (r RecordSyncCoverageRequest) Validate() error {
	if _, err := FormatSyncCoverageID(r.SourceID, r.Domain, r.TargetRef); err != nil {
		return err
	}
	if !r.Status.IsValid() {
		return contractjson.At("status", errors.New("status must be complete, no_activity, partial_failure, stale, unavailable, or unsupported"))
	}
	if err := validateOptionalDateRangePair("coveredFrom", r.CoveredFrom, "coveredThrough", r.CoveredThrough); err != nil {
		return err
	}
	if err := validateOptionalDateRangePair("failedWindowFrom", r.FailedWindowFrom, "failedWindowThrough", r.FailedWindowThrough); err != nil {
		return err
	}
	if (r.FailedWindowFrom != "" || r.FailedWindowThrough != "") && r.Status != SyncCoverageStatusPartialFailure && r.Status != SyncCoverageStatusUnavailable {
		return contractjson.At("failedWindowFrom", errors.New("failed window is only permitted for partial_failure or unavailable status"))
	}
	if _, err := storage.ValidateRecordedAt(r.LastSyncedAt); err != nil {
		return contractjson.At("lastSyncedAt", contractjson.Invalid(err))
	}
	if r.NewRecordCount < 0 {
		return contractjson.At("newRecordCount", errors.New("newRecordCount must be nonnegative"))
	}
	if r.UnchangedRecordCount < 0 {
		return contractjson.At("unchangedRecordCount", errors.New("unchangedRecordCount must be nonnegative"))
	}
	if r.Status == SyncCoverageStatusNoActivity {
		if r.NewRecordCount != 0 {
			return contractjson.At("newRecordCount", errors.New("newRecordCount must be 0 when status is no_activity"))
		}
		if r.ErrorCode != "" {
			return contractjson.At("errorCode", errors.New("errorCode must be omitted when status is no_activity"))
		}
	}
	if (r.Status == SyncCoverageStatusPartialFailure || r.Status == SyncCoverageStatusUnavailable) && r.ErrorCode == "" {
		return contractjson.At("errorCode", fmt.Errorf("errorCode is required when status is %s", r.Status))
	}
	if r.ErrorCode != "" {
		if err := validateBoundedSingleLine("errorCode", r.ErrorCode, SyncCoverageMaxErrorCodeBytes); err != nil {
			return err
		}
		if err := ValidateNoCredentialMaterial("errorCode", r.ErrorCode); err != nil {
			return err
		}
	}
	if err := validateBoundedMultilineNote("errorMessage", r.ErrorMessage, SyncCoverageMaxErrorMessageBytes); err != nil {
		return err
	}
	if r.ResumeCursor != "" {
		if err := validateBoundedSingleLine("resumeCursor", r.ResumeCursor, SyncCoverageMaxResumeCursorBytes); err != nil {
			return err
		}
		if err := ValidateNoCredentialMaterial("resumeCursor", r.ResumeCursor); err != nil {
			return err
		}
	}
	if r.EffectiveAt != "" {
		if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
			return contractjson.At("effectiveAt", err)
		}
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return err
	}
	return nil
}

// AssessSourceCoverageRequest configures a read-only freshness, gap, and
// multi-source coverage rollup evaluation as of AsOf.
type AssessSourceCoverageRequest struct {
	AsOf                  string             `json:"asOf"`
	EvaluatedAt           string             `json:"evaluatedAt,omitempty"`
	WindowFrom            string             `json:"windowFrom,omitempty"`
	WindowThrough         string             `json:"windowThrough,omitempty"`
	SourceIDs             []string           `json:"sourceIds,omitempty"`
	TargetRefs            []SourceTargetRef  `json:"targetRefs,omitempty"`
	Domains               []DataSourceDomain `json:"domains,omitempty"`
	IncludeUnboundTargets *bool              `json:"includeUnboundTargets,omitempty"`
}

// UnmarshalJSON strictly decodes AssessSourceCoverageRequest.
func (r *AssessSourceCoverageRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                  string          `json:"asOf"`
		EvaluatedAt           *string         `json:"evaluatedAt,omitempty"`
		WindowFrom            *string         `json:"windowFrom,omitempty"`
		WindowThrough         *string         `json:"windowThrough,omitempty"`
		SourceIDs             json.RawMessage `json:"sourceIds,omitempty"`
		TargetRefs            json.RawMessage `json:"targetRefs,omitempty"`
		Domains               json.RawMessage `json:"domains,omitempty"`
		IncludeUnboundTargets *bool           `json:"includeUnboundTargets,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	evaluatedAt, err := decodeOtherAssetOptionalString("evaluatedAt", wire.EvaluatedAt)
	if err != nil {
		return err
	}
	windowFrom, err := decodeOtherAssetOptionalString("windowFrom", wire.WindowFrom)
	if err != nil {
		return err
	}
	windowThrough, err := decodeOtherAssetOptionalString("windowThrough", wire.WindowThrough)
	if err != nil {
		return err
	}
	sourceIDs, err := decodeStrictStringSlice(wire.SourceIDs)
	if err != nil {
		return contractjson.At("sourceIds", err)
	}
	targetRefs, err := decodeStrictSlice[SourceTargetRef](wire.TargetRefs)
	if err != nil {
		return contractjson.At("targetRefs", err)
	}
	domains, err := decodeStrictDomainSlice(wire.Domains)
	if err != nil {
		return contractjson.At("domains", err)
	}
	decoded := AssessSourceCoverageRequest{
		AsOf:                  wire.AsOf,
		EvaluatedAt:           evaluatedAt,
		WindowFrom:            windowFrom,
		WindowThrough:         windowThrough,
		SourceIDs:             sourceIDs,
		TargetRefs:            targetRefs,
		Domains:               domains,
		IncludeUnboundTargets: wire.IncludeUnboundTargets,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks AssessSourceCoverageRequest invariants without mutating r.
func (r AssessSourceCoverageRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a cloned copy with filter slices sorted and
// deduplicated.
func (r AssessSourceCoverageRequest) Canonical() (AssessSourceCoverageRequest, error) {
	if err := validateOtherAssetEffectiveAt(r.AsOf); err != nil {
		return AssessSourceCoverageRequest{}, contractjson.At("asOf", err)
	}
	if r.EvaluatedAt != "" {
		if _, err := storage.ValidateRecordedAt(r.EvaluatedAt); err != nil {
			return AssessSourceCoverageRequest{}, contractjson.At("evaluatedAt", contractjson.Invalid(err))
		}
	}
	if err := validateOptionalDateRangePair("windowFrom", r.WindowFrom, "windowThrough", r.WindowThrough); err != nil {
		return AssessSourceCoverageRequest{}, err
	}
	var sourceIDsOut []string
	if len(r.SourceIDs) > 0 {
		seen := make(map[string]struct{}, len(r.SourceIDs))
		sourceIDsOut = make([]string, 0, len(r.SourceIDs))
		for i, id := range r.SourceIDs {
			if err := ValidateDataSourceID(id); err != nil {
				return AssessSourceCoverageRequest{}, contractjson.At("sourceIds", contractjson.At(strconv.Itoa(i), err))
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			sourceIDsOut = append(sourceIDsOut, id)
		}
		slices.Sort(sourceIDsOut)
	}
	var targetRefsOut []SourceTargetRef
	if len(r.TargetRefs) > 0 {
		seen := make(map[SourceTargetRef]struct{}, len(r.TargetRefs))
		targetRefsOut = make([]SourceTargetRef, 0, len(r.TargetRefs))
		for i, ref := range r.TargetRefs {
			canonRef, err := ParseSourceTargetRef(string(ref))
			if err != nil {
				return AssessSourceCoverageRequest{}, contractjson.At("targetRefs", contractjson.At(strconv.Itoa(i), err))
			}
			if _, dup := seen[canonRef]; dup {
				continue
			}
			seen[canonRef] = struct{}{}
			targetRefsOut = append(targetRefsOut, canonRef)
		}
		SortSourceTargetRefs(targetRefsOut)
	}
	var domainsOut []DataSourceDomain
	if len(r.Domains) > 0 {
		seen := make(map[DataSourceDomain]struct{}, len(r.Domains))
		domainsOut = make([]DataSourceDomain, 0, len(r.Domains))
		for i, d := range r.Domains {
			if !d.IsValid() {
				return AssessSourceCoverageRequest{}, contractjson.At("domains", contractjson.At(strconv.Itoa(i), errors.New("invalid data source domain")))
			}
			if _, dup := seen[d]; dup {
				continue
			}
			seen[d] = struct{}{}
			domainsOut = append(domainsOut, d)
		}
		slices.Sort(domainsOut)
	}
	var includeUnbound *bool
	if r.IncludeUnboundTargets != nil {
		v := *r.IncludeUnboundTargets
		includeUnbound = &v
	}
	return AssessSourceCoverageRequest{
		AsOf:                  r.AsOf,
		EvaluatedAt:           r.EvaluatedAt,
		WindowFrom:            r.WindowFrom,
		WindowThrough:         r.WindowThrough,
		SourceIDs:             sourceIDsOut,
		TargetRefs:            targetRefsOut,
		Domains:               domainsOut,
		IncludeUnboundTargets: includeUnbound,
	}, nil
}

// SourceDomainCoverage reports the evaluated freshness and coverage state of
// one (sourceId, targetRef, domain) tuple.
type SourceDomainCoverage struct {
	SourceID             string                  `json:"sourceId"`
	SourceName           string                  `json:"sourceName"`
	Domain               DataSourceDomain        `json:"domain"`
	TargetRef            SourceTargetRef         `json:"targetRef,omitempty"`
	AuthorityRank        int                     `json:"authorityRank,omitempty"`
	ValuationPolicy      ValuationPolicy         `json:"valuationPolicy"`
	Paused               bool                    `json:"paused,omitempty"`
	StoredStatus         SyncCoverageStatus      `json:"storedStatus,omitempty"`
	EffectiveStatus      EffectiveCoverageStatus `json:"effectiveStatus"`
	Fresh                bool                    `json:"fresh"`
	Ready                bool                    `json:"ready"`
	RequiresAttention    bool                    `json:"requiresAttention"`
	MaxStaleDays         int                     `json:"maxStaleDays"`
	StalenessDays        *int                    `json:"stalenessDays,omitempty"`
	CoveredFrom          string                  `json:"coveredFrom,omitempty"`
	CoveredThrough       string                  `json:"coveredThrough,omitempty"`
	CoveredWindows       []DateRange             `json:"coveredWindows,omitempty"`
	Gaps                 []CoverageGap           `json:"gaps,omitempty"`
	LastSyncedAt         string                  `json:"lastSyncedAt,omitempty"`
	LastSuccessfulSyncAt string                  `json:"lastSuccessfulSyncAt,omitempty"`
	ErrorCode            string                  `json:"errorCode,omitempty"`
	ErrorMessage         string                  `json:"errorMessage,omitempty"`
	ResumeCursor         string                  `json:"resumeCursor,omitempty"`
	SourceDocID          string                  `json:"sourceDocId,omitempty"`
}

// TargetCoverageSummary rolls up multi-source readiness per (targetRef, domain).
type TargetCoverageSummary struct {
	TargetRef                SourceTargetRef         `json:"targetRef,omitempty"`
	Domain                   DataSourceDomain        `json:"domain"`
	EffectiveStatus          EffectiveCoverageStatus `json:"effectiveStatus"`
	Ready                    bool                    `json:"ready"`
	Fresh                    bool                    `json:"fresh"`
	SatisfiedBySourceID      string                  `json:"satisfiedBySourceId,omitempty"`
	AuthoritativeSourceID    string                  `json:"authoritativeSourceId,omitempty"`
	AuthoritativeSourceFresh bool                    `json:"authoritativeSourceFresh"`
	DegradedSources          []string                `json:"degradedSources,omitempty"`
	PendingCount             int                     `json:"pendingCount"`
	PendingNetAmount         *USD                    `json:"pendingNetAmount,omitempty"`
	Gaps                     []CoverageGap           `json:"gaps,omitempty"`
	Warnings                 []string                `json:"warnings,omitempty"`
}

// UnboundTargetSummary identifies an active canonical household target with
// zero active DataSource bindings.
type UnboundTargetSummary struct {
	TargetRef SourceTargetRef `json:"targetRef"`
	Name      string          `json:"name,omitempty"`
}

// AssessSourceCoverageResult is the deterministic coverage and freshness report
// returned by AssessSourceCoverage.
type AssessSourceCoverageResult struct {
	AsOf           string                  `json:"asOf"`
	EvaluatedAt    string                  `json:"evaluatedAt"`
	WindowFrom     string                  `json:"windowFrom,omitempty"`
	WindowThrough  string                  `json:"windowThrough,omitempty"`
	Ready          bool                    `json:"ready"`
	Sources        []SourceDomainCoverage  `json:"sources"`
	Targets        []TargetCoverageSummary `json:"targets"`
	UnboundTargets []UnboundTargetSummary  `json:"unboundTargets,omitempty"`
	Warnings       []string                `json:"warnings,omitempty"`
}

func validateOptionalDateRangePair(fromField, fromVal, throughField, throughVal string) error {
	switch {
	case fromVal == "" && throughVal == "":
		return nil
	case fromVal != "" && throughVal == "":
		return contractjson.At(throughField, fmt.Errorf("%s is required when %s is supplied", throughField, fromField))
	case fromVal == "" && throughVal != "":
		return contractjson.At(fromField, fmt.Errorf("%s is required when %s is supplied", fromField, throughField))
	default:
		if err := validateOtherAssetEffectiveAt(fromVal); err != nil {
			return contractjson.At(fromField, err)
		}
		if err := validateOtherAssetEffectiveAt(throughVal); err != nil {
			return contractjson.At(throughField, err)
		}
		if fromVal > throughVal {
			return contractjson.At(throughField, fmt.Errorf("%s %s cannot precede %s %s", throughField, throughVal, fromField, fromVal))
		}
		return nil
	}
}
