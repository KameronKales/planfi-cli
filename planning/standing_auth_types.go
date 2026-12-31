package planning

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// StandingAuthorizationSchemaVersion is the current VersionedEnvelope
	// schemaVersion for StandingAuthorization payloads.
	StandingAuthorizationSchemaVersion = 1

	// StandingAuthorizationUsageSchemaVersion is the current VersionedEnvelope
	// schemaVersion for immutable rev-1 StandingAuthorizationUsage payloads.
	StandingAuthorizationUsageSchemaVersion = 1

	standingAuthorizationCollection         = "standingauthorization"
	standingAuthorizationCurrentCollection  = "v1/standingauthorization"
	standingAuthorizationRevisionCollection = "v1/standingauthorizationrev"

	standingAuthUsageCollection         = "standingauthusage"
	standingAuthUsageCurrentCollection  = "v1/standingauthusage"
	standingAuthUsageRevisionCollection = "v1/standingauthusagerev"

	// StandingAuthorizationRevisionCollection is the canonical append-only C0
	// revision collection backing StandingAuthorization audit history.
	StandingAuthorizationRevisionCollection = standingAuthorizationRevisionCollection
	// StandingAuthUsageRevisionCollection is the canonical append-only C0
	// revision collection backing immutable StandingAuthorizationUsage history.
	StandingAuthUsageRevisionCollection = standingAuthUsageRevisionCollection

	StandingAuthMaxGrantIDBytes          = 64
	StandingAuthMaxUsageIDBytes          = 96
	StandingAuthMaxTitleBytes            = 200
	StandingAuthMaxActorIDBytes          = 128
	StandingAuthMaxDomainBytes           = 64
	StandingAuthMaxProhibitedBytes       = 128
	StandingAuthMaxRevocationReasonBytes = 512
	StandingAuthMaxOpNameBytes           = 128
	StandingAuthMaxIdempotencyKeyBytes   = 128
	StandingAuthMaxTargetRefBytes        = 256
	StandingAuthMinAuthorityRank         = 1
	StandingAuthMaxAuthorityRank         = 1000
	StandingAuthMinApprovedBy            = 1
	StandingAuthMaxApprovedBy            = 10

	// StandingAuthReasonGrantWideningRequiresNewGrantID is the canonical
	// diagnostic reason code emitted when an active StandingAuthorization
	// update attempts to widen any grant attribute in place.
	StandingAuthReasonGrantWideningRequiresNewGrantID = "grant_widening_requires_new_grant_id"

	standingAuthUsageIDDomain = "planfi-standing-auth-usage-id-v1"
)

// StandingAuthorizationClass is the closed 8-value enum of routine-maintenance
// operation classes governable by StandingAuthorization (ADR-0007).
type StandingAuthorizationClass string

const (
	StandingAuthClassStatementIngestion          StandingAuthorizationClass = "statement_ingestion"
	StandingAuthClassMerchantRuleApplication     StandingAuthorizationClass = "merchant_rule_application"
	StandingAuthClassTransferPairing             StandingAuthorizationClass = "transfer_pairing"
	StandingAuthClassQuoteUpdate                 StandingAuthorizationClass = "quote_update"
	StandingAuthClassReconciliationExceptionSync StandingAuthorizationClass = "reconciliation_exception_sync"
	StandingAuthClassMonthlyClose                StandingAuthorizationClass = "monthly_close"
	StandingAuthClassImmaterialRestatement       StandingAuthorizationClass = "immaterial_restatement"
	StandingAuthClassRoutineProposalCommit       StandingAuthorizationClass = "routine_proposal_commit"
)

var allStandingAuthorizationClasses = []StandingAuthorizationClass{
	StandingAuthClassImmaterialRestatement,
	StandingAuthClassMerchantRuleApplication,
	StandingAuthClassMonthlyClose,
	StandingAuthClassQuoteUpdate,
	StandingAuthClassReconciliationExceptionSync,
	StandingAuthClassRoutineProposalCommit,
	StandingAuthClassStatementIngestion,
	StandingAuthClassTransferPairing,
}

// AllStandingAuthorizationClasses returns a freshly allocated sorted slice of
// all 8 canonical StandingAuthorizationClass values.
func AllStandingAuthorizationClasses() []StandingAuthorizationClass {
	return slices.Clone(allStandingAuthorizationClasses)
}

// IsValid reports whether c is one of the 8 canonical StandingAuthorizationClass values.
func (c StandingAuthorizationClass) IsValid() bool {
	switch c {
	case StandingAuthClassStatementIngestion,
		StandingAuthClassMerchantRuleApplication,
		StandingAuthClassTransferPairing,
		StandingAuthClassQuoteUpdate,
		StandingAuthClassReconciliationExceptionSync,
		StandingAuthClassMonthlyClose,
		StandingAuthClassImmaterialRestatement,
		StandingAuthClassRoutineProposalCommit:
		return true
	default:
		return false
	}
}

// ImpactRequired reports whether c is one of the 4 monetary operation classes
// that require {single, cumulative} exact-cent materiality caps in Limits.
// The 4 ungated classes return false and forbid numeric caps in Limits.
func (c StandingAuthorizationClass) ImpactRequired() bool {
	switch c {
	case StandingAuthClassStatementIngestion,
		StandingAuthClassQuoteUpdate,
		StandingAuthClassTransferPairing,
		StandingAuthClassImmaterialRestatement:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for c.
func (c StandingAuthorizationClass) String() string { return string(c) }

// Canonical cumulative period values for StandingAuthorization.CumulativePeriod.
const (
	StandingAuthPeriodMonthly   = "monthly"
	StandingAuthPeriodQuarterly = "quarterly"
	StandingAuthPeriodAnnual    = "annual"
)

// IsValidStandingAuthCumulativePeriod reports whether period is "monthly",
// "quarterly", or "annual".
func IsValidStandingAuthCumulativePeriod(period string) bool {
	switch period {
	case StandingAuthPeriodMonthly, StandingAuthPeriodQuarterly, StandingAuthPeriodAnnual:
		return true
	default:
		return false
	}
}

// StandingAuthPeriodKey derives the canonical cumulative materiality bucket key
// ("YYYY-MM", "YYYY-Q[1-4]", or "YYYY") from period and a civil date (YYYY-MM-DD).
func StandingAuthPeriodKey(period, civilDate string) (string, error) {
	if !IsValidStandingAuthCumulativePeriod(period) {
		return "", contractjson.At("cumulativePeriod", errors.New("cumulativePeriod must be monthly, quarterly, or annual"))
	}
	if err := storage.ValidateEffectiveAt(civilDate); err != nil {
		return "", contractjson.At("recordedAsOf", err)
	}
	d, err := time.Parse(time.DateOnly, civilDate)
	if err != nil {
		return "", contractjson.At("recordedAsOf", err)
	}
	switch period {
	case StandingAuthPeriodMonthly:
		return d.Format("2006-01"), nil
	case StandingAuthPeriodQuarterly:
		return fmt.Sprintf("%04d-Q%d", d.Year(), (d.Month()-1)/3+1), nil
	case StandingAuthPeriodAnnual:
		return d.Format("2006"), nil
	default:
		return "", contractjson.At("cumulativePeriod", errors.New("cumulativePeriod must be monthly, quarterly, or annual"))
	}
}

// Permanent non-overridable prohibited action probes required as a subset of
// every StandingAuthorization.ProhibitedActions (ADR-0007 INV-0007-02 / INV-0007-04).
var standingAuthPermanentProhibitedActions = []string{
	"external_money_movement",
	"institution_beneficiary_change",
	"legal_arrangement_change",
	"mutate_beneficiaries",
	"mutate_close_policy",
	"mutate_estate_instrument",
	"mutate_household_entity",
	"mutate_household_mandate",
	"mutate_ownership_edge",
	"mutate_standing_authorization",
	"mutate_strategic_plan",
	"securities_trade_execution",
}

// StandingAuthPermanentProhibitedActions returns a freshly allocated sorted
// slice of all 12 permanent non-overridable prohibited action probes.
func StandingAuthPermanentProhibitedActions() []string {
	return slices.Clone(standingAuthPermanentProhibitedActions)
}

func isASCIIAlnumByte(b byte) bool {
	return ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z') || ('0' <= b && b <= '9')
}

func isValidStandingAuthToken(s string, maxBytes int) bool {
	if len(s) == 0 || len(s) > maxBytes || !isASCIIAlnumByte(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		b := s[i]
		if !isASCIIAlnumByte(b) && b != '.' && b != '_' && b != ':' && b != '-' {
			return false
		}
	}
	return true
}

// ValidateStandingAuthGrantID validates a StandingAuthorization grant ID
// (1..64 ASCII bytes matching ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$ without
// embedded secret or credential material).
func ValidateStandingAuthGrantID(id string) error {
	if !isValidStandingAuthToken(id, StandingAuthMaxGrantIDBytes) {
		return contractjson.Invalid(fmt.Errorf("id must be 1..%d ASCII characters matching ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$", StandingAuthMaxGrantIDBytes))
	}
	if err := ValidateNoCredentialMaterial("", id); err != nil {
		return err
	}
	return nil
}

// ValidateStandingAuthUsageID validates a StandingAuthorizationUsage ID
// (1..96 ASCII bytes matching ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,95}$ without
// embedded secret or credential material).
func ValidateStandingAuthUsageID(id string) error {
	if !isValidStandingAuthToken(id, StandingAuthMaxUsageIDBytes) {
		return contractjson.Invalid(fmt.Errorf("id must be 1..%d ASCII characters matching ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,95}$", StandingAuthMaxUsageIDBytes))
	}
	if err := ValidateNoCredentialMaterial("", id); err != nil {
		return err
	}
	return nil
}

// ValidateStandingAuthActorID validates an actor identifier (1..128 visible
// ASCII bytes 0x21..0x7e without whitespace, control chars, or credentials).
func ValidateStandingAuthActorID(id string) error {
	if len(id) == 0 || len(id) > StandingAuthMaxActorIDBytes {
		return contractjson.Invalid(fmt.Errorf("actorId must be 1..%d visible ASCII characters", StandingAuthMaxActorIDBytes))
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x21 || id[i] > 0x7e {
			return contractjson.Invalid(errors.New("actorId must contain only printable non-whitespace ASCII characters"))
		}
	}
	if err := ValidateNoCredentialMaterial("", id); err != nil {
		return err
	}
	return nil
}

func validateStandingAuthPeriodKey(key string) error {
	switch len(key) {
	case 4:
		for i := 0; i < 4; i++ {
			if key[i] < '0' || key[i] > '9' {
				return contractjson.Invalid(errors.New("periodKey must be YYYY-MM, YYYY-Q[1-4], or YYYY"))
			}
		}
		year, err := strconv.Atoi(key)
		if err != nil || year < 1 || year > 9999 {
			return contractjson.Invalid(errors.New("periodKey year out of range"))
		}
		return nil
	case 7:
		for i := 0; i < 4; i++ {
			if key[i] < '0' || key[i] > '9' {
				return contractjson.Invalid(errors.New("periodKey must be YYYY-MM, YYYY-Q[1-4], or YYYY"))
			}
		}
		year, err := strconv.Atoi(key[:4])
		if err != nil || year < 1 || year > 9999 || key[4] != '-' {
			return contractjson.Invalid(errors.New("periodKey must be YYYY-MM, YYYY-Q[1-4], or YYYY"))
		}
		if key[5] == 'Q' {
			if key[6] >= '1' && key[6] <= '4' {
				return nil
			}
			return contractjson.Invalid(errors.New("periodKey quarter must be Q1..Q4"))
		}
		if key[5] < '0' || key[5] > '9' || key[6] < '0' || key[6] > '9' {
			return contractjson.Invalid(errors.New("periodKey must be YYYY-MM, YYYY-Q[1-4], or YYYY"))
		}
		month, err := strconv.Atoi(key[5:7])
		if err != nil || month < 1 || month <= 0 || month > 12 {
			return contractjson.Invalid(errors.New("periodKey month must be 01..12"))
		}
		return nil
	default:
		return contractjson.Invalid(errors.New("periodKey must be YYYY-MM, YYYY-Q[1-4], or YYYY"))
	}
}

func validateStandingAuthUTCInstant(field, ts string) error {
	if !strings.HasSuffix(ts, "Z") {
		return contractjson.At(field, fmt.Errorf("%s must be a UTC RFC3339 timestamp ending in Z", field))
	}
	if _, err := storage.ValidateRecordedAt(ts); err != nil {
		return contractjson.At(field, err)
	}
	return nil
}

// StandingAuthUsageID deterministically derives the canonical rev-1 usage ID
// from (grantId, periodKey, operationClass, idempotencyKey). The returned ID
// uses a domain-separated 128-bit SHA-256 prefix ("sau-" + 32 lowercase hex)
// so it is collision-resistant, fits within StandingAuthMaxUsageIDBytes (96),
// satisfies storage key validation, and never collides with 256-bit raw hex
// private-key secret heuristics.
func StandingAuthUsageID(grantID, periodKey string, opClass StandingAuthorizationClass, idempotencyKey string) (string, error) {
	if err := ValidateStandingAuthGrantID(grantID); err != nil {
		return "", contractjson.At("grantId", err)
	}
	if err := validateStandingAuthPeriodKey(periodKey); err != nil {
		return "", contractjson.At("periodKey", err)
	}
	if !opClass.IsValid() {
		return "", contractjson.At("operationClass", errors.New("unknown standing authorization operation class"))
	}
	if _, err := normalizeBoundedSingleLine("idempotencyKey", idempotencyKey, StandingAuthMaxIdempotencyKeyBytes); err != nil {
		return "", err
	}
	if strings.TrimSpace(idempotencyKey) != idempotencyKey {
		return "", contractjson.At("idempotencyKey", errors.New("idempotencyKey must not have leading or trailing whitespace"))
	}
	if err := ValidateNoCredentialMaterial("idempotencyKey", idempotencyKey); err != nil {
		return "", err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%d:%s\x00%d:%s\x00%d:%s\x00%d:%s",
		standingAuthUsageIDDomain,
		len(grantID), grantID,
		len(periodKey), periodKey,
		len(opClass), string(opClass),
		len(idempotencyKey), idempotencyKey,
	)
	sum := hex.EncodeToString(h.Sum(nil))
	return "sau-" + sum[:32], nil
}

// StandingAuthorizationClassLimit configures the materiality bounds for one
// operation class in StandingAuthorization.Limits. Monetary classes require
// both Single (>= $0.00) and Cumulative (>= Single); ungated classes forbid
// both fields ({}).
type StandingAuthorizationClassLimit struct {
	Single     *USD `json:"single,omitempty"`
	Cumulative *USD `json:"cumulative,omitempty"`
}

// UnmarshalJSON strictly decodes a StandingAuthorizationClassLimit JSON object,
// rejecting unknown fields, duplicate keys, and explicit nulls.
func (l *StandingAuthorizationClassLimit) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Single     json.RawMessage `json:"single,omitempty"`
		Cumulative json.RawMessage `json:"cumulative,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var out StandingAuthorizationClassLimit
	if len(wire.Single) > 0 {
		if bytes.Equal(bytes.TrimSpace(wire.Single), []byte("null")) {
			return contractjson.At("single", errors.New("single cannot be null"))
		}
		var u USD
		if err := json.Unmarshal(wire.Single, &u); err != nil {
			return contractjson.At("single", err)
		}
		out.Single = &u
	}
	if len(wire.Cumulative) > 0 {
		if bytes.Equal(bytes.TrimSpace(wire.Cumulative), []byte("null")) {
			return contractjson.At("cumulative", errors.New("cumulative cannot be null"))
		}
		var u USD
		if err := json.Unmarshal(wire.Cumulative, &u); err != nil {
			return contractjson.At("cumulative", err)
		}
		out.Cumulative = &u
	}
	if err := out.Validate(); err != nil {
		return err
	}
	*l = out
	return nil
}

// Validate checks class-independent StandingAuthorizationClassLimit invariants
// (non-negative caps, both present or both absent, cumulative >= single).
func (l StandingAuthorizationClassLimit) Validate() error {
	if (l.Single == nil) != (l.Cumulative == nil) {
		if l.Single == nil {
			return contractjson.At("single", errors.New("single is required when cumulative is set"))
		}
		return contractjson.At("cumulative", errors.New("cumulative is required when single is set"))
	}
	if l.Single != nil {
		if l.Single.Cents() < 0 {
			return contractjson.At("single", errors.New("single must be nonnegative"))
		}
		if l.Cumulative.Cents() < 0 {
			return contractjson.At("cumulative", errors.New("cumulative must be nonnegative"))
		}
		if l.Cumulative.Cents() < l.Single.Cents() {
			return contractjson.At("cumulative", errors.New("cumulative must be >= single"))
		}
	}
	return nil
}

func (l StandingAuthorizationClassLimit) canonicalForClass(cls StandingAuthorizationClass) (StandingAuthorizationClassLimit, error) {
	if !cls.ImpactRequired() {
		if l.Single != nil {
			return StandingAuthorizationClassLimit{}, contractjson.At("single", fmt.Errorf("ungated class %q forbids single materiality limit", cls))
		}
		if l.Cumulative != nil {
			return StandingAuthorizationClassLimit{}, contractjson.At("cumulative", fmt.Errorf("ungated class %q forbids cumulative materiality limit", cls))
		}
		return StandingAuthorizationClassLimit{}, nil
	}
	if l.Single == nil {
		return StandingAuthorizationClassLimit{}, contractjson.At("single", fmt.Errorf("monetary class %q requires single materiality limit", cls))
	}
	if l.Cumulative == nil {
		return StandingAuthorizationClassLimit{}, contractjson.At("cumulative", fmt.Errorf("monetary class %q requires cumulative materiality limit", cls))
	}
	if err := l.Validate(); err != nil {
		return StandingAuthorizationClassLimit{}, err
	}
	return StandingAuthorizationClassLimit{
		Single:     cloneUSDPtr(l.Single),
		Cumulative: cloneUSDPtr(l.Cumulative),
	}, nil
}

// StandingAuthorizationEvidence configures evidence and completeness
// preconditions required before a grant authorizes an operation.
type StandingAuthorizationEvidence struct {
	RequireSourceDocID            bool               `json:"requireSourceDocId,omitempty"`
	RequireCompletenessCloseReady bool               `json:"requireCompletenessCloseReady,omitempty"`
	RequireVerifiedEvidenceRefs   bool               `json:"requireVerifiedEvidenceRefs,omitempty"`
	MinAuthorityRank              *int               `json:"minAuthorityRank,omitempty"`
	RequiredSourceDomains         []DataSourceDomain `json:"requiredSourceDomains,omitempty"`
}

// UnmarshalJSON strictly decodes a StandingAuthorizationEvidence JSON object.
func (e *StandingAuthorizationEvidence) UnmarshalJSON(raw []byte) error {
	var wire struct {
		RequireSourceDocID            json.RawMessage `json:"requireSourceDocId,omitempty"`
		RequireCompletenessCloseReady json.RawMessage `json:"requireCompletenessCloseReady,omitempty"`
		RequireVerifiedEvidenceRefs   json.RawMessage `json:"requireVerifiedEvidenceRefs,omitempty"`
		MinAuthorityRank              json.RawMessage `json:"minAuthorityRank,omitempty"`
		RequiredSourceDomains         json.RawMessage `json:"requiredSourceDomains,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	decodeOptBool := func(field string, rawVal json.RawMessage) (bool, error) {
		if len(rawVal) == 0 {
			return false, nil
		}
		if bytes.Equal(bytes.TrimSpace(rawVal), []byte("null")) {
			return false, contractjson.At(field, fmt.Errorf("%s cannot be null", field))
		}
		var b bool
		if err := json.Unmarshal(rawVal, &b); err != nil {
			return false, contractjson.At(field, err)
		}
		return b, nil
	}
	reqDoc, err := decodeOptBool("requireSourceDocId", wire.RequireSourceDocID)
	if err != nil {
		return err
	}
	reqClose, err := decodeOptBool("requireCompletenessCloseReady", wire.RequireCompletenessCloseReady)
	if err != nil {
		return err
	}
	reqVer, err := decodeOptBool("requireVerifiedEvidenceRefs", wire.RequireVerifiedEvidenceRefs)
	if err != nil {
		return err
	}
	var minRank *int
	if len(wire.MinAuthorityRank) > 0 {
		if bytes.Equal(bytes.TrimSpace(wire.MinAuthorityRank), []byte("null")) {
			return contractjson.At("minAuthorityRank", errors.New("minAuthorityRank cannot be null"))
		}
		var rank int
		if err := json.Unmarshal(wire.MinAuthorityRank, &rank); err != nil {
			return contractjson.At("minAuthorityRank", err)
		}
		minRank = &rank
	}
	var domains []DataSourceDomain
	if len(wire.RequiredSourceDomains) > 0 {
		domains, err = decodeStrictDomainSlice(wire.RequiredSourceDomains)
		if err != nil {
			return contractjson.At("requiredSourceDomains", err)
		}
	}
	decoded := StandingAuthorizationEvidence{
		RequireSourceDocID:            reqDoc,
		RequireCompletenessCloseReady: reqClose,
		RequireVerifiedEvidenceRefs:   reqVer,
		MinAuthorityRank:              minRank,
		RequiredSourceDomains:         domains,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*e = canon
	return nil
}

// Validate checks StandingAuthorizationEvidence invariants without mutating e.
func (e StandingAuthorizationEvidence) Validate() error {
	_, err := e.Canonical()
	return err
}

// Canonical validates e and returns a cloned copy with RequiredSourceDomains
// sorted in ascending lexicographic order.
func (e StandingAuthorizationEvidence) Canonical() (StandingAuthorizationEvidence, error) {
	if e.MinAuthorityRank != nil && (*e.MinAuthorityRank < StandingAuthMinAuthorityRank || *e.MinAuthorityRank > StandingAuthMaxAuthorityRank) {
		return StandingAuthorizationEvidence{}, contractjson.At("minAuthorityRank", fmt.Errorf("minAuthorityRank must be between %d and %d", StandingAuthMinAuthorityRank, StandingAuthMaxAuthorityRank))
	}
	var domainsOut []DataSourceDomain
	if len(e.RequiredSourceDomains) > 0 {
		seen := make(map[DataSourceDomain]struct{}, len(e.RequiredSourceDomains))
		domainsOut = make([]DataSourceDomain, 0, len(e.RequiredSourceDomains))
		for i, d := range e.RequiredSourceDomains {
			if !d.IsValid() {
				return StandingAuthorizationEvidence{}, contractjson.At("requiredSourceDomains", contractjson.At(strconv.Itoa(i), errors.New("invalid data source domain")))
			}
			if _, dup := seen[d]; dup {
				return StandingAuthorizationEvidence{}, contractjson.At("requiredSourceDomains", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate requiredSourceDomains entry %q", d)))
			}
			seen[d] = struct{}{}
			domainsOut = append(domainsOut, d)
		}
		slices.Sort(domainsOut)
		domainsOut = slices.Clip(domainsOut)
	}
	return StandingAuthorizationEvidence{
		RequireSourceDocID:            e.RequireSourceDocID,
		RequireCompletenessCloseReady: e.RequireCompletenessCloseReady,
		RequireVerifiedEvidenceRefs:   e.RequireVerifiedEvidenceRefs,
		MinAuthorityRank:              cloneIntPtr(e.MinAuthorityRank),
		RequiredSourceDomains:         domainsOut,
	}, nil
}

// StandingAuthorization is the v1 domain payload persisted inside a C0
// VersionedEnvelope[StandingAuthorization] under v1/standingauthorization and
// v1/standingauthorizationrev (ADR-0007, migration 026.sql).
type StandingAuthorization struct {
	ID                string                                                         `json:"id"`
	Title             string                                                         `json:"title"`
	Limits            map[StandingAuthorizationClass]StandingAuthorizationClassLimit `json:"limits"`
	AuthorizedActors  []string                                                       `json:"authorizedActors"`
	PermittedDomains  []string                                                       `json:"permittedDomains,omitempty"`
	PermittedAccounts []SourceTargetRef                                              `json:"permittedAccounts,omitempty"`
	RequiredEvidence  StandingAuthorizationEvidence                                  `json:"requiredEvidence"`
	CumulativePeriod  string                                                         `json:"cumulativePeriod"`
	EffectiveFrom     string                                                         `json:"effectiveFrom"`
	ExpiresAt         string                                                         `json:"expiresAt"`
	RevokedAt         string                                                         `json:"revokedAt,omitempty"`
	RevokedBy         string                                                         `json:"revokedBy,omitempty"`
	RevocationReason  string                                                         `json:"revocationReason,omitempty"`
	ProhibitedActions []string                                                       `json:"prohibitedActions"`
	ApprovedBy        []string                                                       `json:"approvedBy"`
	SnapshotDigest    string                                                         `json:"snapshotDigest,omitempty"`
}

func decodeStandingAuthLimitsMap(raw json.RawMessage) (map[StandingAuthorizationClass]StandingAuthorizationClassLimit, error) {
	if len(raw) == 0 {
		return nil, contractjson.Invalid(errors.New("limits is required"))
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, contractjson.Invalid(errors.New("limits cannot be null"))
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, contractjson.Invalid(errors.New("limits must be a JSON object"))
	}
	out := make(map[StandingAuthorizationClass]StandingAuthorizationClassLimit)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, contractjson.Invalid(errors.New("limits contains invalid key"))
		}
		keyStr, ok := keyTok.(string)
		if !ok {
			return nil, contractjson.Invalid(errors.New("limits keys must be strings"))
		}
		cls := StandingAuthorizationClass(keyStr)
		// Validate class key BEFORE emitting any error referencing keyStr so
		// adversarial keys carrying secrets are never echoed in diagnostics.
		if !cls.IsValid() {
			return nil, contractjson.Invalid(errors.New("limits contains an unknown operation class"))
		}
		if _, dup := out[cls]; dup {
			return nil, contractjson.At(keyStr, fmt.Errorf("duplicate limits key %q", keyStr))
		}
		var valRaw json.RawMessage
		if err := dec.Decode(&valRaw); err != nil {
			return nil, contractjson.At(keyStr, err)
		}
		if bytes.Equal(bytes.TrimSpace(valRaw), []byte("null")) {
			return nil, contractjson.At(keyStr, fmt.Errorf("%s cannot be null", keyStr))
		}
		var lim StandingAuthorizationClassLimit
		if err := json.Unmarshal(valRaw, &lim); err != nil {
			return nil, contractjson.At(keyStr, err)
		}
		out[cls] = lim
	}
	if _, err := dec.Token(); err != nil {
		return nil, contractjson.Invalid(errors.New("limits must be a valid JSON object"))
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, contractjson.Invalid(errors.New("limits must be a single JSON object"))
	}
	return out, nil
}

func decodeStrictStringSliceField(raw json.RawMessage, required bool) ([]string, error) {
	if len(raw) == 0 {
		if required {
			return nil, contractjson.Invalid(errors.New("field is required"))
		}
		return nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, contractjson.Invalid(errors.New("field cannot be null"))
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, contractjson.Invalid(errors.New("expected a JSON array of strings"))
	}
	out := make([]string, 0, len(items))
	for i, itemRaw := range items {
		if bytes.Equal(bytes.TrimSpace(itemRaw), []byte("null")) {
			return nil, contractjson.At(strconv.Itoa(i), errors.New("array element cannot be null"))
		}
		var s string
		if err := json.Unmarshal(itemRaw, &s); err != nil {
			return nil, contractjson.At(strconv.Itoa(i), errors.New("expected a string"))
		}
		out = append(out, s)
	}
	return out, nil
}

func decodeStandingAuthOptionalString(field string, raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return "", contractjson.At(field, fmt.Errorf("%s cannot be null", field))
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", contractjson.At(field, err)
	}
	if strings.TrimSpace(s) == "" {
		return "", contractjson.At(field, fmt.Errorf("%s must be nonblank when supplied", field))
	}
	return s, nil
}

func decodeStandingAuthOptionalRevision(field string, raw json.RawMessage) (Revision, error) {
	if len(raw) == 0 {
		return "", nil
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return "", contractjson.At(field, fmt.Errorf("%s cannot be null", field))
	}
	var rev Revision
	if err := json.Unmarshal(trimmed, &rev); err != nil {
		return "", contractjson.At(field, err)
	}
	if rev.IsEmpty() {
		return "", contractjson.At(field, fmt.Errorf("%s must be nonblank when supplied", field))
	}
	return rev, nil
}

// UnmarshalJSON strictly decodes a StandingAuthorization JSON object.
func (g *StandingAuthorization) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                string          `json:"id"`
		Title             string          `json:"title"`
		Limits            json.RawMessage `json:"limits"`
		AuthorizedActors  json.RawMessage `json:"authorizedActors"`
		PermittedDomains  json.RawMessage `json:"permittedDomains,omitempty"`
		PermittedAccounts json.RawMessage `json:"permittedAccounts,omitempty"`
		RequiredEvidence  json.RawMessage `json:"requiredEvidence"`
		CumulativePeriod  string          `json:"cumulativePeriod"`
		EffectiveFrom     string          `json:"effectiveFrom"`
		ExpiresAt         string          `json:"expiresAt"`
		RevokedAt         json.RawMessage `json:"revokedAt,omitempty"`
		RevokedBy         json.RawMessage `json:"revokedBy,omitempty"`
		RevocationReason  json.RawMessage `json:"revocationReason,omitempty"`
		ProhibitedActions json.RawMessage `json:"prohibitedActions"`
		ApprovedBy        json.RawMessage `json:"approvedBy"`
		SnapshotDigest    json.RawMessage `json:"snapshotDigest,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	limits, err := decodeStandingAuthLimitsMap(wire.Limits)
	if err != nil {
		return contractjson.At("limits", err)
	}
	actors, err := decodeStrictStringSliceField(wire.AuthorizedActors, true)
	if err != nil {
		return contractjson.At("authorizedActors", err)
	}
	domains, err := decodeStrictStringSliceField(wire.PermittedDomains, false)
	if err != nil {
		return contractjson.At("permittedDomains", err)
	}
	rawAccounts, err := decodeStrictStringSliceField(wire.PermittedAccounts, false)
	if err != nil {
		return contractjson.At("permittedAccounts", err)
	}
	var accounts []SourceTargetRef
	if len(rawAccounts) > 0 {
		accounts = make([]SourceTargetRef, len(rawAccounts))
		for i, a := range rawAccounts {
			accounts[i] = SourceTargetRef(a)
		}
	}
	var reqEvidence StandingAuthorizationEvidence
	if len(wire.RequiredEvidence) > 0 {
		if bytes.Equal(bytes.TrimSpace(wire.RequiredEvidence), []byte("null")) {
			return contractjson.At("requiredEvidence", errors.New("requiredEvidence cannot be null"))
		}
		if err := json.Unmarshal(wire.RequiredEvidence, &reqEvidence); err != nil {
			return contractjson.At("requiredEvidence", err)
		}
	}
	revokedAt, err := decodeStandingAuthOptionalString("revokedAt", wire.RevokedAt)
	if err != nil {
		return err
	}
	revokedBy, err := decodeStandingAuthOptionalString("revokedBy", wire.RevokedBy)
	if err != nil {
		return err
	}
	revocationReason, err := decodeStandingAuthOptionalString("revocationReason", wire.RevocationReason)
	if err != nil {
		return err
	}
	prohibited, err := decodeStrictStringSliceField(wire.ProhibitedActions, true)
	if err != nil {
		return contractjson.At("prohibitedActions", err)
	}
	approvedBy, err := decodeStrictStringSliceField(wire.ApprovedBy, true)
	if err != nil {
		return contractjson.At("approvedBy", err)
	}
	snapshotDigest, err := decodeStandingAuthOptionalString("snapshotDigest", wire.SnapshotDigest)
	if err != nil {
		return err
	}
	decoded := StandingAuthorization{
		ID:                wire.ID,
		Title:             wire.Title,
		Limits:            limits,
		AuthorizedActors:  actors,
		PermittedDomains:  domains,
		PermittedAccounts: accounts,
		RequiredEvidence:  reqEvidence,
		CumulativePeriod:  wire.CumulativePeriod,
		EffectiveFrom:     wire.EffectiveFrom,
		ExpiresAt:         wire.ExpiresAt,
		RevokedAt:         revokedAt,
		RevokedBy:         revokedBy,
		RevocationReason:  revocationReason,
		ProhibitedActions: prohibited,
		ApprovedBy:        approvedBy,
		SnapshotDigest:    snapshotDigest,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*g = canon
	return nil
}

// Validate checks all StandingAuthorization invariants without mutating g.
func (g StandingAuthorization) Validate() error {
	_, err := g.Canonical()
	return err
}

// Canonical validates g and returns a deep-cloned copy with sorted unique
// string/account/domain/prohibited/approvedBy slices and normalized title.
func (g StandingAuthorization) Canonical() (StandingAuthorization, error) {
	if err := ValidateStandingAuthGrantID(g.ID); err != nil {
		return StandingAuthorization{}, contractjson.At("id", err)
	}
	title, err := normalizeBoundedSingleLine("title", g.Title, StandingAuthMaxTitleBytes)
	if err != nil {
		return StandingAuthorization{}, err
	}
	if err := ValidateNoCredentialMaterial("title", title); err != nil {
		return StandingAuthorization{}, err
	}

	// limits: required non-empty closed 8-class map.
	if len(g.Limits) == 0 {
		return StandingAuthorization{}, contractjson.At("limits", errors.New("limits must grant at least one operation class"))
	}
	limitKeys := make([]StandingAuthorizationClass, 0, len(g.Limits))
	for cls := range g.Limits {
		if !cls.IsValid() {
			return StandingAuthorization{}, contractjson.At("limits", errors.New("limits contains an unknown operation class"))
		}
		limitKeys = append(limitKeys, cls)
	}
	slices.Sort(limitKeys)
	limitsOut := make(map[StandingAuthorizationClass]StandingAuthorizationClassLimit, len(limitKeys))
	for _, cls := range limitKeys {
		canonLim, err := g.Limits[cls].canonicalForClass(cls)
		if err != nil {
			return StandingAuthorization{}, contractjson.At("limits", contractjson.At(string(cls), err))
		}
		limitsOut[cls] = canonLim
	}

	// authorizedActors: required non-empty sorted unique visible ASCII IDs.
	if len(g.AuthorizedActors) == 0 {
		return StandingAuthorization{}, contractjson.At("authorizedActors", errors.New("authorizedActors must contain at least one actor"))
	}
	actorsOut, err := canonicalizeStandingAuthStrings("authorizedActors", g.AuthorizedActors, func(s string) error {
		return ValidateStandingAuthActorID(s)
	})
	if err != nil {
		return StandingAuthorization{}, err
	}

	// permittedDomains: optional sorted unique tokens.
	var domainsOut []string
	if len(g.PermittedDomains) > 0 {
		domainsOut, err = canonicalizeStandingAuthStrings("permittedDomains", g.PermittedDomains, func(s string) error {
			if !isValidStandingAuthToken(s, StandingAuthMaxDomainBytes) {
				return contractjson.Invalid(fmt.Errorf("domain must be 1..%d ASCII token characters", StandingAuthMaxDomainBytes))
			}
			return ValidateNoCredentialMaterial("", s)
		})
		if err != nil {
			return StandingAuthorization{}, err
		}
	}

	// permittedAccounts: optional sorted unique canonical SourceTargetRefs
	// ordered in ascending lexicographic byte order (matching storage verify).
	var accountsOut []SourceTargetRef
	if len(g.PermittedAccounts) > 0 {
		seen := make(map[SourceTargetRef]struct{}, len(g.PermittedAccounts))
		accountsOut = make([]SourceTargetRef, 0, len(g.PermittedAccounts))
		for i, rawRef := range g.PermittedAccounts {
			canonRef, _, _, err := parseSourceTargetRefParts(string(rawRef))
			if err != nil {
				return StandingAuthorization{}, contractjson.At("permittedAccounts", contractjson.At(strconv.Itoa(i), err))
			}
			if err := ValidateNoCredentialMaterial("", string(canonRef)); err != nil {
				return StandingAuthorization{}, contractjson.At("permittedAccounts", contractjson.At(strconv.Itoa(i), err))
			}
			if _, dup := seen[canonRef]; dup {
				return StandingAuthorization{}, contractjson.At("permittedAccounts", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate permittedAccounts entry %q", canonRef)))
			}
			seen[canonRef] = struct{}{}
			accountsOut = append(accountsOut, canonRef)
		}
		slices.SortFunc(accountsOut, func(a, b SourceTargetRef) int {
			return strings.Compare(string(a), string(b))
		})
		accountsOut = slices.Clip(accountsOut)
	}

	// requiredEvidence
	reqEv, err := g.RequiredEvidence.Canonical()
	if err != nil {
		return StandingAuthorization{}, contractjson.At("requiredEvidence", err)
	}

	// cumulativePeriod
	if !IsValidStandingAuthCumulativePeriod(g.CumulativePeriod) {
		return StandingAuthorization{}, contractjson.At("cumulativePeriod", errors.New("cumulativePeriod must be monthly, quarterly, or annual"))
	}

	// effectiveFrom / expiresAt
	if err := storage.ValidateEffectiveAt(g.EffectiveFrom); err != nil {
		return StandingAuthorization{}, contractjson.At("effectiveFrom", err)
	}
	if err := storage.ValidateEffectiveAt(g.ExpiresAt); err != nil {
		return StandingAuthorization{}, contractjson.At("expiresAt", err)
	}
	if g.ExpiresAt < g.EffectiveFrom {
		return StandingAuthorization{}, contractjson.At("expiresAt", errors.New("expiresAt must be on or after effectiveFrom"))
	}

	// revokedAt / revokedBy / revocationReason
	if g.RevokedAt != "" {
		if err := validateStandingAuthUTCInstant("revokedAt", g.RevokedAt); err != nil {
			return StandingAuthorization{}, err
		}
		if g.RevokedBy == "" {
			return StandingAuthorization{}, contractjson.At("revokedBy", errors.New("revokedBy is required when revokedAt is set"))
		}
		if err := ValidateDocumentID(g.RevokedBy); err != nil {
			return StandingAuthorization{}, contractjson.At("revokedBy", err)
		}
		if err := ValidateNoCredentialMaterial("revokedBy", g.RevokedBy); err != nil {
			return StandingAuthorization{}, err
		}
		if g.RevocationReason != "" {
			if err := validateBoundedMultilineNote("revocationReason", g.RevocationReason, StandingAuthMaxRevocationReasonBytes); err != nil {
				return StandingAuthorization{}, err
			}
		}
	} else {
		if g.RevokedBy != "" {
			return StandingAuthorization{}, contractjson.At("revokedBy", errors.New("revokedBy is forbidden when revokedAt is unset"))
		}
		if g.RevocationReason != "" {
			return StandingAuthorization{}, contractjson.At("revocationReason", errors.New("revocationReason is forbidden when revokedAt is unset"))
		}
	}

	// prohibitedActions: required sorted unique superset of all 12 permanent probes.
	if len(g.ProhibitedActions) == 0 {
		return StandingAuthorization{}, contractjson.At("prohibitedActions", errors.New("prohibitedActions must include all 12 permanent prohibited action probes"))
	}
	prohibitedOut, err := canonicalizeStandingAuthStrings("prohibitedActions", g.ProhibitedActions, func(s string) error {
		if !isValidStandingAuthToken(s, StandingAuthMaxProhibitedBytes) {
			return contractjson.Invalid(fmt.Errorf("prohibited action must be 1..%d ASCII token characters", StandingAuthMaxProhibitedBytes))
		}
		return ValidateNoCredentialMaterial("", s)
	})
	if err != nil {
		return StandingAuthorization{}, err
	}
	presentProhibited := make(map[string]struct{}, len(prohibitedOut))
	for _, p := range prohibitedOut {
		presentProhibited[p] = struct{}{}
	}
	for _, reqProbe := range standingAuthPermanentProhibitedActions {
		if _, ok := presentProhibited[reqProbe]; !ok {
			return StandingAuthorization{}, contractjson.At("prohibitedActions", fmt.Errorf("prohibitedActions missing permanent prohibited probe %q", reqProbe))
		}
	}

	// approvedBy: 1..10 unique valid entity IDs without secrets.
	if len(g.ApprovedBy) < StandingAuthMinApprovedBy || len(g.ApprovedBy) > StandingAuthMaxApprovedBy {
		return StandingAuthorization{}, contractjson.At("approvedBy", fmt.Errorf("approvedBy must contain between %d and %d entity IDs", StandingAuthMinApprovedBy, StandingAuthMaxApprovedBy))
	}
	approvedOut, err := canonicalizeStandingAuthStrings("approvedBy", g.ApprovedBy, func(s string) error {
		if err := ValidateDocumentID(s); err != nil {
			return err
		}
		return ValidateNoCredentialMaterial("", s)
	})
	if err != nil {
		return StandingAuthorization{}, err
	}

	// snapshotDigest: optional 64 lowercase hex SHA-256.
	if g.SnapshotDigest != "" {
		if err := ValidateDocumentSHA256(g.SnapshotDigest); err != nil {
			return StandingAuthorization{}, contractjson.At("snapshotDigest", fmt.Errorf("snapshotDigest must be exactly %d lowercase hexadecimal characters [0-9a-f]", DocumentSHA256HexLen))
		}
	}

	return StandingAuthorization{
		ID:                g.ID,
		Title:             title,
		Limits:            limitsOut,
		AuthorizedActors:  actorsOut,
		PermittedDomains:  domainsOut,
		PermittedAccounts: accountsOut,
		RequiredEvidence:  reqEv,
		CumulativePeriod:  g.CumulativePeriod,
		EffectiveFrom:     g.EffectiveFrom,
		ExpiresAt:         g.ExpiresAt,
		RevokedAt:         g.RevokedAt,
		RevokedBy:         g.RevokedBy,
		RevocationReason:  g.RevocationReason,
		ProhibitedActions: prohibitedOut,
		ApprovedBy:        approvedOut,
		SnapshotDigest:    g.SnapshotDigest,
	}, nil
}

func canonicalizeStandingAuthStrings(field string, items []string, check func(string) error) ([]string, error) {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for i, item := range items {
		idx := strconv.Itoa(i)
		if err := check(item); err != nil {
			return nil, contractjson.At(field, contractjson.At(idx, err))
		}
		if _, dup := seen[item]; dup {
			return nil, contractjson.At(field, contractjson.At(idx, fmt.Errorf("duplicate %s entry", field)))
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}

// StandingAuthorizationUsage is the immutable rev-1 consumption receipt
// persisted inside VersionedEnvelope[StandingAuthorizationUsage] under
// v1/standingauthusage and v1/standingauthusagerev (ADR-0007, migration 026.sql).
type StandingAuthorizationUsage struct {
	ID             string                     `json:"id"`
	GrantID        string                     `json:"grantId"`
	GrantRevision  Revision                   `json:"grantRevision"`
	PeriodKey      string                     `json:"periodKey"`
	ActorID        string                     `json:"actorId"`
	OperationClass StandingAuthorizationClass `json:"operationClass"`
	OperationName  string                     `json:"operationName"`
	IdempotencyKey string                     `json:"idempotencyKey"`
	AbsImpact      USD                        `json:"absImpact"`
	EvidenceDigest string                     `json:"evidenceDigest"`
	TargetRefs     []string                   `json:"targetRefs,omitempty"`
	RecordedAsOf   string                     `json:"recordedAsOf"`
}

// UnmarshalJSON strictly decodes a StandingAuthorizationUsage JSON object.
func (u *StandingAuthorizationUsage) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID             json.RawMessage            `json:"id"`
		GrantID        string                     `json:"grantId"`
		GrantRevision  Revision                   `json:"grantRevision"`
		PeriodKey      string                     `json:"periodKey"`
		ActorID        string                     `json:"actorId"`
		OperationClass StandingAuthorizationClass `json:"operationClass"`
		OperationName  string                     `json:"operationName"`
		IdempotencyKey string                     `json:"idempotencyKey"`
		AbsImpact      json.RawMessage            `json:"absImpact"`
		EvidenceDigest string                     `json:"evidenceDigest"`
		TargetRefs     json.RawMessage            `json:"targetRefs,omitempty"`
		RecordedAsOf   string                     `json:"recordedAsOf"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	usageID, err := decodeStandingAuthOptionalString("id", wire.ID)
	if err != nil {
		return err
	}
	if len(wire.AbsImpact) == 0 {
		return contractjson.At("absImpact", errors.New("absImpact is required"))
	}
	if bytes.Equal(bytes.TrimSpace(wire.AbsImpact), []byte("null")) {
		return contractjson.At("absImpact", errors.New("absImpact cannot be null"))
	}
	var absImpact USD
	if err := json.Unmarshal(wire.AbsImpact, &absImpact); err != nil {
		return contractjson.At("absImpact", err)
	}
	targetRefs, err := decodeStrictStringSliceField(wire.TargetRefs, false)
	if err != nil {
		return contractjson.At("targetRefs", err)
	}
	decoded := StandingAuthorizationUsage{
		ID:             usageID,
		GrantID:        wire.GrantID,
		GrantRevision:  wire.GrantRevision,
		PeriodKey:      wire.PeriodKey,
		ActorID:        wire.ActorID,
		OperationClass: wire.OperationClass,
		OperationName:  wire.OperationName,
		IdempotencyKey: wire.IdempotencyKey,
		AbsImpact:      absImpact,
		EvidenceDigest: wire.EvidenceDigest,
		TargetRefs:     targetRefs,
		RecordedAsOf:   wire.RecordedAsOf,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*u = canon
	return nil
}

// Validate checks all StandingAuthorizationUsage invariants without mutating u.
func (u StandingAuthorizationUsage) Validate() error {
	_, err := u.Canonical()
	return err
}

// Canonical validates u and returns a cloned copy. When u.ID is empty, it is
// deterministically derived via StandingAuthUsageID; when non-empty, it must
// satisfy ValidateStandingAuthUsageID.
func (u StandingAuthorizationUsage) Canonical() (StandingAuthorizationUsage, error) {
	if err := ValidateStandingAuthGrantID(u.GrantID); err != nil {
		return StandingAuthorizationUsage{}, contractjson.At("grantId", err)
	}
	if u.GrantRevision.IsEmpty() {
		return StandingAuthorizationUsage{}, contractjson.At("grantRevision", errors.New("grantRevision is required"))
	}
	if _, err := storage.ParseCanonicalRevision(u.GrantRevision.String()); err != nil {
		return StandingAuthorizationUsage{}, contractjson.At("grantRevision", err)
	}
	if err := validateStandingAuthPeriodKey(u.PeriodKey); err != nil {
		return StandingAuthorizationUsage{}, contractjson.At("periodKey", err)
	}
	if err := ValidateStandingAuthActorID(u.ActorID); err != nil {
		return StandingAuthorizationUsage{}, contractjson.At("actorId", err)
	}
	if !u.OperationClass.IsValid() {
		return StandingAuthorizationUsage{}, contractjson.At("operationClass", errors.New("unknown standing authorization operation class"))
	}
	if !isValidStandingAuthToken(u.OperationName, StandingAuthMaxOpNameBytes) {
		return StandingAuthorizationUsage{}, contractjson.At("operationName", fmt.Errorf("operationName must be 1..%d ASCII token characters", StandingAuthMaxOpNameBytes))
	}
	if err := ValidateNoCredentialMaterial("operationName", u.OperationName); err != nil {
		return StandingAuthorizationUsage{}, err
	}
	if !utf8.ValidString(u.IdempotencyKey) || u.IdempotencyKey == "" || strings.TrimSpace(u.IdempotencyKey) != u.IdempotencyKey ||
		len(u.IdempotencyKey) > StandingAuthMaxIdempotencyKeyBytes || strings.IndexFunc(u.IdempotencyKey, unicode.IsControl) >= 0 {
		return StandingAuthorizationUsage{}, contractjson.At("idempotencyKey", fmt.Errorf("idempotencyKey must be a trimmed single-line UTF-8 string of 1..%d bytes", StandingAuthMaxIdempotencyKeyBytes))
	}
	if err := ValidateNoCredentialMaterial("idempotencyKey", u.IdempotencyKey); err != nil {
		return StandingAuthorizationUsage{}, err
	}
	id := u.ID
	if id == "" {
		derived, err := StandingAuthUsageID(u.GrantID, u.PeriodKey, u.OperationClass, u.IdempotencyKey)
		if err != nil {
			return StandingAuthorizationUsage{}, err
		}
		id = derived
	} else if err := ValidateStandingAuthUsageID(id); err != nil {
		return StandingAuthorizationUsage{}, contractjson.At("id", err)
	}
	if u.AbsImpact.Cents() < 0 {
		return StandingAuthorizationUsage{}, contractjson.At("absImpact", errors.New("absImpact must be nonnegative"))
	}
	if !u.OperationClass.ImpactRequired() && u.AbsImpact.Cents() != 0 {
		return StandingAuthorizationUsage{}, contractjson.At("absImpact", fmt.Errorf("absImpact must be zero for ungated operation class %q", u.OperationClass))
	}
	if err := ValidateDocumentSHA256(u.EvidenceDigest); err != nil {
		return StandingAuthorizationUsage{}, contractjson.At("evidenceDigest", fmt.Errorf("evidenceDigest must be exactly %d lowercase hexadecimal characters [0-9a-f]", DocumentSHA256HexLen))
	}
	var refsOut []string
	if len(u.TargetRefs) > 0 {
		seen := make(map[string]struct{}, len(u.TargetRefs))
		refsOut = make([]string, 0, len(u.TargetRefs))
		for i, ref := range u.TargetRefs {
			idx := strconv.Itoa(i)
			if !utf8.ValidString(ref) || ref == "" || strings.TrimSpace(ref) != ref ||
				len(ref) > StandingAuthMaxTargetRefBytes || strings.IndexFunc(ref, unicode.IsControl) >= 0 {
				return StandingAuthorizationUsage{}, contractjson.At("targetRefs", contractjson.At(idx, fmt.Errorf("targetRef must be a trimmed single-line UTF-8 string of 1..%d bytes", StandingAuthMaxTargetRefBytes)))
			}
			if err := ValidateNoCredentialMaterial("", ref); err != nil {
				return StandingAuthorizationUsage{}, contractjson.At("targetRefs", contractjson.At(idx, err))
			}
			if _, dup := seen[ref]; dup {
				return StandingAuthorizationUsage{}, contractjson.At("targetRefs", contractjson.At(idx, errors.New("duplicate targetRefs entry")))
			}
			seen[ref] = struct{}{}
			refsOut = append(refsOut, ref)
		}
		refsOut = slices.Clip(refsOut)
	}
	if err := storage.ValidateEffectiveAt(u.RecordedAsOf); err != nil {
		return StandingAuthorizationUsage{}, contractjson.At("recordedAsOf", err)
	}
	// PeriodKey must match RecordedAsOf for the period granularity implied by PeriodKey.
	d, err := time.Parse(time.DateOnly, u.RecordedAsOf)
	if err != nil {
		return StandingAuthorizationUsage{}, contractjson.At("recordedAsOf", err)
	}
	var expectedPeriodKey string
	switch {
	case len(u.PeriodKey) == 4:
		expectedPeriodKey = d.Format("2006")
	case len(u.PeriodKey) == 7 && u.PeriodKey[5] == 'Q':
		expectedPeriodKey = fmt.Sprintf("%04d-Q%d", d.Year(), (d.Month()-1)/3+1)
	default:
		expectedPeriodKey = d.Format("2006-01")
	}
	if u.PeriodKey != expectedPeriodKey {
		return StandingAuthorizationUsage{}, contractjson.At("periodKey", errors.New("periodKey must match recordedAsOf"))
	}

	return StandingAuthorizationUsage{
		ID:             id,
		GrantID:        u.GrantID,
		GrantRevision:  u.GrantRevision,
		PeriodKey:      u.PeriodKey,
		ActorID:        u.ActorID,
		OperationClass: u.OperationClass,
		OperationName:  u.OperationName,
		IdempotencyKey: u.IdempotencyKey,
		AbsImpact:      u.AbsImpact,
		EvidenceDigest: u.EvidenceDigest,
		TargetRefs:     refsOut,
		RecordedAsOf:   u.RecordedAsOf,
	}, nil
}

// SaveStandingAuthorizationRequest creates (expectedRevision omitted) or
// monotonically narrows (expectedRevision set to the observed C0 revision) a
// StandingAuthorization grant. Revocation fields must never be set through
// SaveStandingAuthorization; use RevokeStandingAuthorization instead.
type SaveStandingAuthorizationRequest struct {
	Payload          StandingAuthorization `json:"payload"`
	EffectiveAt      string                `json:"effectiveAt"`
	ExpectedRevision Revision              `json:"expectedRevision,omitempty"`
	ActorEntityID    string                `json:"actorEntityId,omitempty"`
	SourceDocID      string                `json:"sourceDocId,omitempty"`
	ProposalID       string                `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes SaveStandingAuthorizationRequest.
func (r *SaveStandingAuthorizationRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          StandingAuthorization `json:"payload"`
		EffectiveAt      string                `json:"effectiveAt"`
		ExpectedRevision json.RawMessage       `json:"expectedRevision,omitempty"`
		ActorEntityID    json.RawMessage       `json:"actorEntityId,omitempty"`
		SourceDocID      json.RawMessage       `json:"sourceDocId,omitempty"`
		ProposalID       json.RawMessage       `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	expectedRev, err := decodeStandingAuthOptionalRevision("expectedRevision", wire.ExpectedRevision)
	if err != nil {
		return err
	}
	actorID, err := decodeStandingAuthOptionalString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeStandingAuthOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeStandingAuthOptionalString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	decoded := SaveStandingAuthorizationRequest{
		Payload:          wire.Payload,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: expectedRev,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks SaveStandingAuthorizationRequest invariants without mutating r.
func (r SaveStandingAuthorizationRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveStandingAuthorizationRequest) Canonical() (SaveStandingAuthorizationRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveStandingAuthorizationRequest{}, contractjson.At("payload", err)
	}
	if payload.RevokedAt != "" {
		return SaveStandingAuthorizationRequest{}, contractjson.At("payload", contractjson.At("revokedAt", errors.New("revokedAt can only be set by revoke-standing-authorization")))
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return SaveStandingAuthorizationRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveStandingAuthorizationRequest{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return SaveStandingAuthorizationRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return SaveStandingAuthorizationRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return SaveStandingAuthorizationRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// GetStandingAuthorizationRequest retrieves one StandingAuthorization envelope
// by ID, optionally resolved bi-temporally as of a YYYY-MM-DD civil date.
type GetStandingAuthorizationRequest struct {
	ID   string `json:"id"`
	AsOf string `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes GetStandingAuthorizationRequest.
func (r *GetStandingAuthorizationRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID   string          `json:"id"`
		AsOf json.RawMessage `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf, err := decodeStandingAuthOptionalString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	decoded := GetStandingAuthorizationRequest{ID: wire.ID, AsOf: asOf}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks GetStandingAuthorizationRequest fields.
func (r GetStandingAuthorizationRequest) Validate() error {
	if err := ValidateStandingAuthGrantID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if r.AsOf != "" {
		if err := validateOtherAssetEffectiveAt(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// ListStandingAuthorizationsRequest filters StandingAuthorization envelopes
// by actorId, operationClass, revocation inclusion, and optional bi-temporal asOf.
type ListStandingAuthorizationsRequest struct {
	ActorID        string                     `json:"actorId,omitempty"`
	OperationClass StandingAuthorizationClass `json:"operationClass,omitempty"`
	IncludeRevoked bool                       `json:"includeRevoked,omitempty"`
	AsOf           string                     `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes ListStandingAuthorizationsRequest.
func (r *ListStandingAuthorizationsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ActorID        json.RawMessage `json:"actorId,omitempty"`
		OperationClass json.RawMessage `json:"operationClass,omitempty"`
		IncludeRevoked json.RawMessage `json:"includeRevoked,omitempty"`
		AsOf           json.RawMessage `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	actorID, err := decodeStandingAuthOptionalString("actorId", wire.ActorID)
	if err != nil {
		return err
	}
	opClassStr, err := decodeStandingAuthOptionalString("operationClass", wire.OperationClass)
	if err != nil {
		return err
	}
	opClass := StandingAuthorizationClass(opClassStr)
	var includeRevoked bool
	if len(wire.IncludeRevoked) > 0 {
		if bytes.Equal(bytes.TrimSpace(wire.IncludeRevoked), []byte("null")) {
			return contractjson.At("includeRevoked", errors.New("includeRevoked cannot be null"))
		}
		if err := json.Unmarshal(wire.IncludeRevoked, &includeRevoked); err != nil {
			return contractjson.At("includeRevoked", err)
		}
	}
	asOf, err := decodeStandingAuthOptionalString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	decoded := ListStandingAuthorizationsRequest{
		ActorID:        actorID,
		OperationClass: opClass,
		IncludeRevoked: includeRevoked,
		AsOf:           asOf,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks ListStandingAuthorizationsRequest fields.
func (r ListStandingAuthorizationsRequest) Validate() error {
	if r.ActorID != "" {
		if err := ValidateStandingAuthActorID(r.ActorID); err != nil {
			return contractjson.At("actorId", err)
		}
	}
	if r.OperationClass != "" && !r.OperationClass.IsValid() {
		return contractjson.At("operationClass", errors.New("unknown standing authorization operation class"))
	}
	if r.AsOf != "" {
		if err := validateOtherAssetEffectiveAt(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// RevokeStandingAuthorizationRequest permanently and terminally revokes an
// active StandingAuthorization at ExpectedRevision == N by writing revision N+1
// with RevokedAt, RevokedBy, and optional RevocationReason.
type RevokeStandingAuthorizationRequest struct {
	ID               string   `json:"id"`
	ExpectedRevision Revision `json:"expectedRevision"`
	RevokedAt        string   `json:"revokedAt"`
	RevokedBy        string   `json:"revokedBy"`
	RevocationReason string   `json:"revocationReason,omitempty"`
	EffectiveAt      string   `json:"effectiveAt,omitempty"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes RevokeStandingAuthorizationRequest.
func (r *RevokeStandingAuthorizationRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID               string          `json:"id"`
		ExpectedRevision Revision        `json:"expectedRevision"`
		RevokedAt        string          `json:"revokedAt"`
		RevokedBy        string          `json:"revokedBy"`
		RevocationReason json.RawMessage `json:"revocationReason,omitempty"`
		EffectiveAt      json.RawMessage `json:"effectiveAt,omitempty"`
		ActorEntityID    json.RawMessage `json:"actorEntityId,omitempty"`
		SourceDocID      json.RawMessage `json:"sourceDocId,omitempty"`
		ProposalID       json.RawMessage `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	revocationReason, err := decodeStandingAuthOptionalString("revocationReason", wire.RevocationReason)
	if err != nil {
		return err
	}
	effectiveAt, err := decodeStandingAuthOptionalString("effectiveAt", wire.EffectiveAt)
	if err != nil {
		return err
	}
	actorID, err := decodeStandingAuthOptionalString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeStandingAuthOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeStandingAuthOptionalString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	decoded := RevokeStandingAuthorizationRequest{
		ID:               wire.ID,
		ExpectedRevision: wire.ExpectedRevision,
		RevokedAt:        wire.RevokedAt,
		RevokedBy:        wire.RevokedBy,
		RevocationReason: revocationReason,
		EffectiveAt:      effectiveAt,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks RevokeStandingAuthorizationRequest fields without mutating r.
func (r RevokeStandingAuthorizationRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and defaults EffectiveAt to the UTC civil date of
// RevokedAt when omitted.
func (r RevokeStandingAuthorizationRequest) Canonical() (RevokeStandingAuthorizationRequest, error) {
	if err := ValidateStandingAuthGrantID(r.ID); err != nil {
		return RevokeStandingAuthorizationRequest{}, contractjson.At("id", err)
	}
	if r.ExpectedRevision.IsEmpty() {
		return RevokeStandingAuthorizationRequest{}, contractjson.At("expectedRevision", errors.New("expectedRevision is required"))
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return RevokeStandingAuthorizationRequest{}, contractjson.At("expectedRevision", err)
	}
	if err := validateStandingAuthUTCInstant("revokedAt", r.RevokedAt); err != nil {
		return RevokeStandingAuthorizationRequest{}, err
	}
	if r.RevokedBy == "" {
		return RevokeStandingAuthorizationRequest{}, contractjson.At("revokedBy", errors.New("revokedBy is required"))
	}
	if err := ValidateDocumentID(r.RevokedBy); err != nil {
		return RevokeStandingAuthorizationRequest{}, contractjson.At("revokedBy", err)
	}
	if err := ValidateNoCredentialMaterial("revokedBy", r.RevokedBy); err != nil {
		return RevokeStandingAuthorizationRequest{}, err
	}
	if r.RevocationReason != "" {
		if err := validateBoundedMultilineNote("revocationReason", r.RevocationReason, StandingAuthMaxRevocationReasonBytes); err != nil {
			return RevokeStandingAuthorizationRequest{}, err
		}
	}
	effectiveAt := r.EffectiveAt
	if effectiveAt == "" {
		effectiveAt = r.RevokedAt[:10]
	}
	if err := validateOtherAssetEffectiveAt(effectiveAt); err != nil {
		return RevokeStandingAuthorizationRequest{}, contractjson.At("effectiveAt", err)
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return RevokeStandingAuthorizationRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return RevokeStandingAuthorizationRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return RevokeStandingAuthorizationRequest{}, err
	}
	out := r
	out.EffectiveAt = effectiveAt
	return out, nil
}
