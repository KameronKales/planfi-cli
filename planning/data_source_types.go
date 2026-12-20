package planning

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// DataSourceSchemaVersion is the current VersionedEnvelope schemaVersion for DataSource payloads.
	DataSourceSchemaVersion = 1
	// SyncCoverageSchemaVersion is the current VersionedEnvelope schemaVersion for SyncCoverage payloads.
	SyncCoverageSchemaVersion = 1
	// SourceRecordSchemaVersion is the current VersionedEnvelope schemaVersion for SourceRecord payloads.
	SourceRecordSchemaVersion = 1

	dataSourceCollection           = "v1/datasource"
	dataSourceRevisionCollection   = "v1/datasourcerev"
	syncCoverageCollection         = "v1/synccoverage"
	syncCoverageRevisionCollection = "v1/synccoveragerev"
	sourceRecordCollection         = "v1/sourcerecord"
	sourceRecordRevisionCollection = "v1/sourcerecordrev"

	// Authority rank bounds (1 = highest authority, 1000 = lowest authority).
	DataSourceMinAuthorityRank = 1
	DataSourceMaxAuthorityRank = 1000

	// Field byte limits for DataSource, AccountSourceBinding, SyncCoverage, and SourceRecord.
	DataSourceMaxNameBytes           = 120
	DataSourceMaxProviderLabelBytes  = 80
	DataSourceMaxNotesBytes          = 500
	AccountBindingMaxExternalIDBytes = 128
	AccountBindingMaxBankIDBytes     = 64
	SyncCoverageMaxErrorCodeBytes    = 64
	SyncCoverageMaxErrorMessageBytes = 240
	SyncCoverageMaxResumeCursorBytes = 256
	SourceRecordMaxExternalIDBytes   = 256
	SourceRecordMaxCanonicalRefBytes = 256

	// IngestNormalizedBatchMaxItems bounds the total number of items accepted in
	// a single IngestNormalizedBatchRequest.
	IngestNormalizedBatchMaxItems = 2000

	// BankAccountKind canonical values for bank:* bindings.
	BankAccountKindDeposit    = "deposit"
	BankAccountKindCreditCard = "credit-card"

	// CoverageGapReason canonical values.
	CoverageGapReasonMissingWindow  = "missing_window"
	CoverageGapReasonPartialFailure = "partial_failure"
	CoverageGapReasonUnavailable    = "unavailable"

	// Canonical C11-compatible IngestItemConflict codes.
	IngestConflictMutatedPostedRecord      = "mutated_posted_record"
	IngestConflictAuthorityConflict        = "authority_conflict"
	IngestConflictAuthorityOverrideReq     = "authority_override_required"
	IngestConflictInvalidPendingTransition = "invalid_pending_transition"
	IngestConflictReconciliationMismatch   = "reconciliation_mismatch"
	IngestConflictDuplicateExternalIDBatch = "duplicate_external_id_in_batch"
	IngestConflictArithmeticContradiction  = "arithmetic_contradiction"

	// Canonical IngestItemOutcome status tokens.
	IngestItemStatusApplied                 = "applied"
	IngestItemStatusPendingRecorded         = "pending_recorded"
	IngestItemStatusPromoted                = "promoted"
	IngestItemStatusExpired                 = "expired"
	IngestItemStatusDuplicate               = "duplicate"
	IngestItemStatusCorroborated            = "corroborated"
	IngestItemStatusIgnoredStalePending     = "ignored_stale_pending"
	IngestItemStatusIgnoredStaleObservation = "ignored_stale_observation"
	IngestItemStatusConflict                = "conflict"
	IngestItemStatusInvalid                 = "invalid"

	// Canonical NormalizedBrokerageActivity kinds.
	NormalizedBrokerageKindBuy      = "buy"
	NormalizedBrokerageKindSell     = "sell"
	NormalizedBrokerageKindDividend = "dividend"
	NormalizedBrokerageKindInterest = "interest"
	NormalizedBrokerageKindSplit    = "split"

	// Default domain maxStaleDays thresholds when neither binding nor source specifies one.
	DefaultMaxStaleDaysDaily   = 7
	DefaultMaxStaleDaysMonthly = 31
	DefaultMaxStaleDaysBilling = 35
)

// SourceTargetKind identifies the canonical lowercase prefix of a SourceTargetRef.
// It covers all 8 canonical household data-source binding targets without
// mutating AssetRefKind's 7 invariants.
type SourceTargetKind string

const (
	SourceTargetBank     SourceTargetKind = "bank"
	SourceTargetCard     SourceTargetKind = "card"
	SourceTargetAccount  SourceTargetKind = "account"
	SourceTargetLoan     SourceTargetKind = "loan"
	SourceTargetProperty SourceTargetKind = "property"
	SourceTargetOther    SourceTargetKind = "other"
	SourceTargetGrant    SourceTargetKind = "grant"
	SourceTargetEntity   SourceTargetKind = "entity"
)

// IsValid reports whether k is one of the 8 canonical SourceTargetKind values.
func (k SourceTargetKind) IsValid() bool {
	switch k {
	case SourceTargetBank,
		SourceTargetCard,
		SourceTargetAccount,
		SourceTargetLoan,
		SourceTargetProperty,
		SourceTargetOther,
		SourceTargetGrant,
		SourceTargetEntity:
		return true
	default:
		return false
	}
}

// String returns the canonical lowercase prefix string.
func (k SourceTargetKind) String() string { return string(k) }

// ToAssetRefKind returns the byte-identical AssetRefKind for the 5 kinds shared
// with C1 AssetRef (account, property, other, grant, entity), or ("", false)
// for bank, card, and loan.
func (k SourceTargetKind) ToAssetRefKind() (AssetRefKind, bool) {
	switch k {
	case SourceTargetAccount:
		return AssetRefAccount, true
	case SourceTargetProperty:
		return AssetRefProperty, true
	case SourceTargetOther:
		return AssetRefOther, true
	case SourceTargetGrant:
		return AssetRefGrant, true
	case SourceTargetEntity:
		return AssetRefEntity, true
	default:
		return "", false
	}
}

// SourceTargetRef is a canonical lossless typed household binding reference
// encoded as "<kind>:<encoded-id>". ASCII unreserved bytes ([A-Za-z0-9._~-])
// are emitted literally and every other UTF-8 byte is percent-encoded as
// uppercase %HH, matching AssetRef percent-encoding conventions.
type SourceTargetRef string

func validateSourceTargetRefID(id string) error {
	if id == "" {
		return errors.New("source target reference ID must be nonempty")
	}
	if !utf8.ValidString(id) {
		return errors.New("source target reference ID must be valid UTF-8")
	}
	if strings.TrimSpace(id) != id {
		return errors.New("source target reference ID must not have surrounding whitespace")
	}
	if strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return errors.New("source target reference ID must not contain control characters")
	}
	return nil
}

func encodePercentUnreserved(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if isAssetRefUnreserved(c) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(upperHexDigits[c>>4])
			b.WriteByte(upperHexDigits[c&0x0F])
		}
	}
	return b.String()
}

// FormatSourceTargetRef constructs a canonical SourceTargetRef from a kind
// prefix and raw ID. It emits ASCII [A-Za-z0-9._~-] literally and every other
// UTF-8 byte as uppercase %HH, rejecting unknown kinds, empty IDs, malformed
// UTF-8, control characters, and surrounding whitespace.
func FormatSourceTargetRef(kind SourceTargetKind, id string) (SourceTargetRef, error) {
	if !kind.IsValid() {
		return "", contractjson.Invalid(fmt.Errorf("source target kind %q must be bank, card, account, loan, property, other, grant, or entity", kind))
	}
	if err := validateSourceTargetRefID(id); err != nil {
		return "", contractjson.Invalid(err)
	}
	return SourceTargetRef(string(kind) + ":" + encodePercentUnreserved(id)), nil
}

// ParseSourceTargetRef validates and returns a canonical SourceTargetRef
// string. It decodes percent-escapes exactly once and rejects malformed UTF-8,
// control characters, surrounding ID whitespace, empty IDs, unknown or
// non-lowercase prefixes, extra raw colons, escaped unreserved bytes, lowercase
// hex escapes, and any other noncanonical spelling.
func ParseSourceTargetRef(raw string) (SourceTargetRef, error) {
	ref, _, _, err := parseSourceTargetRefParts(raw)
	if err != nil {
		return "", err
	}
	return ref, nil
}

func parseSourceTargetRefParts(raw string) (SourceTargetRef, SourceTargetKind, string, error) {
	if !utf8.ValidString(raw) {
		return "", "", "", contractjson.Invalid(errors.New("source target reference must be valid UTF-8"))
	}
	prefix, encoded, ok := strings.Cut(raw, ":")
	if !ok {
		return "", "", "", contractjson.Invalid(errors.New("source target reference must have format <kind>:<encoded-id>"))
	}
	kind := SourceTargetKind(prefix)
	if !kind.IsValid() {
		return "", "", "", contractjson.Invalid(fmt.Errorf("source target reference prefix %q must be bank, card, account, loan, property, other, grant, or entity", prefix))
	}
	if encoded == "" {
		return "", "", "", contractjson.Invalid(errors.New("source target reference ID must be nonempty"))
	}
	decoded := make([]byte, 0, len(encoded))
	for i := 0; i < len(encoded); i++ {
		c := encoded[i]
		switch {
		case c == ':':
			return "", "", "", contractjson.Invalid(errors.New("source target reference must not contain extra raw colons; encode ':' as %3A"))
		case isAssetRefUnreserved(c):
			decoded = append(decoded, c)
		case c == '%':
			if i+2 >= len(encoded) {
				return "", "", "", contractjson.Invalid(errors.New("source target reference has truncated percent-encoding"))
			}
			hi, okHi := fromUpperHex(encoded[i+1])
			lo, okLo := fromUpperHex(encoded[i+2])
			if !okHi || !okLo {
				return "", "", "", contractjson.Invalid(errors.New("source target reference percent-encoding must use uppercase hexadecimal %HH"))
			}
			val := (hi << 4) | lo
			if isAssetRefUnreserved(val) {
				return "", "", "", contractjson.Invalid(fmt.Errorf("source target reference must not percent-encode unreserved byte %%%c%c", encoded[i+1], encoded[i+2]))
			}
			decoded = append(decoded, val)
			i += 2
		default:
			return "", "", "", contractjson.Invalid(fmt.Errorf("source target reference contains unencoded non-unreserved byte 0x%02X", c))
		}
	}
	if !utf8.Valid(decoded) {
		return "", "", "", contractjson.Invalid(errors.New("source target reference decoded ID must be valid UTF-8"))
	}
	id := string(decoded)
	if err := validateSourceTargetRefID(id); err != nil {
		return "", "", "", contractjson.Invalid(err)
	}
	return SourceTargetRef(raw), kind, id, nil
}

// Split validates r and returns its canonical kind prefix and single-decoded ID.
func (r SourceTargetRef) Split() (SourceTargetKind, string, error) {
	_, kind, id, err := parseSourceTargetRefParts(string(r))
	return kind, id, err
}

// Kind returns the validated SourceTargetKind prefix, or "" if r is invalid.
func (r SourceTargetRef) Kind() SourceTargetKind {
	_, kind, _, err := parseSourceTargetRefParts(string(r))
	if err != nil {
		return ""
	}
	return kind
}

// ID validates r and returns its single-decoded raw identifier.
func (r SourceTargetRef) ID() (string, error) {
	_, _, id, err := parseSourceTargetRefParts(string(r))
	return id, err
}

// IsValid reports whether r is a valid canonical SourceTargetRef.
func (r SourceTargetRef) IsValid() bool {
	_, _, _, err := parseSourceTargetRefParts(string(r))
	return err == nil
}

// IsEmpty reports whether r is the empty string.
func (r SourceTargetRef) IsEmpty() bool { return r == "" }

// String returns the raw canonical reference string.
func (r SourceTargetRef) String() string { return string(r) }

// Equal reports whether r and other are both valid canonical SourceTargetRefs
// referring to the exact same canonical reference.
func (r SourceTargetRef) Equal(other SourceTargetRef) bool {
	a, err := ParseSourceTargetRef(string(r))
	if err != nil {
		return false
	}
	b, err := ParseSourceTargetRef(string(other))
	if err != nil {
		return false
	}
	return a == b
}

// AssetRef converts r into a byte-identical C1 AssetRef when r is valid and
// uses one of the 5 shared kinds (account, property, other, grant, entity).
func (r SourceTargetRef) AssetRef() (AssetRef, bool) {
	canon, kind, _, err := parseSourceTargetRefParts(string(r))
	if err != nil {
		return "", false
	}
	if _, ok := kind.ToAssetRefKind(); !ok {
		return "", false
	}
	return AssetRef(canon), true
}

// CompareSourceTargetRef orders two SourceTargetRefs by canonical
// lexicographical byte order.
func CompareSourceTargetRef(a, b SourceTargetRef) int {
	return strings.Compare(string(a), string(b))
}

// SortSourceTargetRefs sorts refs in ascending canonical SourceTargetRef order.
func SortSourceTargetRefs(refs []SourceTargetRef) {
	slices.SortFunc(refs, CompareSourceTargetRef)
}

// MarshalJSON validates r as a canonical SourceTargetRef and encodes it as a JSON string.
func (r SourceTargetRef) MarshalJSON() ([]byte, error) {
	canonical, err := ParseSourceTargetRef(string(r))
	if err != nil {
		return nil, err
	}
	return json.Marshal(string(canonical))
}

// UnmarshalJSON decodes a JSON string and validates that it is a canonical SourceTargetRef.
func (r *SourceTargetRef) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return contractjson.Invalid(errors.New("source target reference must be a canonical JSON string"))
	}
	var raw string
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return contractjson.Invalid(fmt.Errorf("invalid source target reference string: %w", err))
	}
	canonical, err := ParseSourceTargetRef(raw)
	if err != nil {
		return err
	}
	*r = canonical
	return nil
}

// DataSourceDomain is the closed enum of 8 financial ingestion domains.
type DataSourceDomain string

const (
	DataSourceDomainBalances     DataSourceDomain = "balances"
	DataSourceDomainTransactions DataSourceDomain = "transactions"
	DataSourceDomainHoldings     DataSourceDomain = "holdings"
	DataSourceDomainTaxLots      DataSourceDomain = "tax_lots"
	DataSourceDomainStatements   DataSourceDomain = "statements"
	DataSourceDomainLiabilities  DataSourceDomain = "liabilities"
	DataSourceDomainPayroll      DataSourceDomain = "payroll"
	DataSourceDomainPrices       DataSourceDomain = "prices"
)

// IsValid reports whether d is one of the 8 canonical DataSourceDomain values.
func (d DataSourceDomain) IsValid() bool {
	switch d {
	case DataSourceDomainBalances,
		DataSourceDomainTransactions,
		DataSourceDomainHoldings,
		DataSourceDomainTaxLots,
		DataSourceDomainStatements,
		DataSourceDomainLiabilities,
		DataSourceDomainPayroll,
		DataSourceDomainPrices:
		return true
	default:
		return false
	}
}

// IsGlobal reports whether d is a household-wide domain not bound to a single account target.
func (d DataSourceDomain) IsGlobal() bool {
	return d == DataSourceDomainPrices
}

// DefaultMaxStaleDays returns the domain default staleness threshold in calendar days.
func (d DataSourceDomain) DefaultMaxStaleDays() int {
	switch d {
	case DataSourceDomainBalances, DataSourceDomainTransactions, DataSourceDomainPrices:
		return DefaultMaxStaleDaysDaily
	case DataSourceDomainHoldings, DataSourceDomainTaxLots:
		return DefaultMaxStaleDaysMonthly
	case DataSourceDomainStatements, DataSourceDomainLiabilities, DataSourceDomainPayroll:
		return DefaultMaxStaleDaysBilling
	default:
		return 0
	}
}

// String returns the canonical wire string for d.
func (d DataSourceDomain) String() string { return string(d) }

// ValuationPolicy is the closed enum of 4 data valuation/provenance policies.
type ValuationPolicy string

const (
	ValuationPolicyObserved       ValuationPolicy = "observed"
	ValuationPolicyDerived        ValuationPolicy = "derived"
	ValuationPolicyEstimated      ValuationPolicy = "estimated"
	ValuationPolicyManualAttested ValuationPolicy = "manual_attested"
)

// IsValid reports whether p is one of the 4 canonical ValuationPolicy values.
func (p ValuationPolicy) IsValid() bool {
	switch p {
	case ValuationPolicyObserved,
		ValuationPolicyDerived,
		ValuationPolicyEstimated,
		ValuationPolicyManualAttested:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for p.
func (p ValuationPolicy) String() string { return string(p) }

// DataSourceKind is the closed enum of 7 financial data source kinds.
type DataSourceKind string

const (
	DataSourceKindAggregator    DataSourceKind = "aggregator"
	DataSourceKindStatementFile DataSourceKind = "statement_file"
	DataSourceKindBrokerExport  DataSourceKind = "broker_export"
	DataSourceKindPayrollExport DataSourceKind = "payroll_export"
	DataSourceKindMarketFeed    DataSourceKind = "market_feed"
	DataSourceKindManual        DataSourceKind = "manual"
	DataSourceKindCustom        DataSourceKind = "custom"
)

// IsValid reports whether k is one of the 7 canonical DataSourceKind values.
func (k DataSourceKind) IsValid() bool {
	switch k {
	case DataSourceKindAggregator,
		DataSourceKindStatementFile,
		DataSourceKindBrokerExport,
		DataSourceKindPayrollExport,
		DataSourceKindMarketFeed,
		DataSourceKindManual,
		DataSourceKindCustom:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for k.
func (k DataSourceKind) String() string { return string(k) }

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

// SourceRecordLifecycleState is the closed enum of 5 external source record
// lifecycle states.
type SourceRecordLifecycleState string

const (
	SourceRecordStatePending    SourceRecordLifecycleState = "pending"
	SourceRecordStatePosted     SourceRecordLifecycleState = "posted"
	SourceRecordStatePromoted   SourceRecordLifecycleState = "promoted"
	SourceRecordStateExpired    SourceRecordLifecycleState = "expired"
	SourceRecordStateSuperseded SourceRecordLifecycleState = "superseded"
)

// IsValid reports whether s is one of the 5 canonical SourceRecordLifecycleState values.
func (s SourceRecordLifecycleState) IsValid() bool {
	switch s {
	case SourceRecordStatePending,
		SourceRecordStatePosted,
		SourceRecordStatePromoted,
		SourceRecordStateExpired,
		SourceRecordStateSuperseded:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for s.
func (s SourceRecordLifecycleState) String() string { return string(s) }

// IngestConflictPolicy selects how IngestNormalizedBatch handles a higher-authority
// source disagreeing with an already-persisted lower-authority observation.
type IngestConflictPolicy string

const (
	IngestConflictPolicyFailClosed              IngestConflictPolicy = "fail_closed"
	IngestConflictPolicyAuthoritativeSupersedes IngestConflictPolicy = "authoritative_supersedes"
)

// IsValid reports whether p is a canonical IngestConflictPolicy value.
func (p IngestConflictPolicy) IsValid() bool {
	return p == IngestConflictPolicyFailClosed || p == IngestConflictPolicyAuthoritativeSupersedes
}

// String returns the canonical wire string for p.
func (p IngestConflictPolicy) String() string { return string(p) }

// IsValidBankAccountKind reports whether kind is "deposit" or "credit-card".
func IsValidBankAccountKind(kind string) bool {
	return kind == BankAccountKindDeposit || kind == BankAccountKindCreditCard
}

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

// IsValidIngestConflictCode reports whether code is one of the 7 canonical IngestItemConflict codes.
func IsValidIngestConflictCode(code string) bool {
	switch code {
	case IngestConflictMutatedPostedRecord,
		IngestConflictAuthorityConflict,
		IngestConflictAuthorityOverrideReq,
		IngestConflictInvalidPendingTransition,
		IngestConflictReconciliationMismatch,
		IngestConflictDuplicateExternalIDBatch,
		IngestConflictArithmeticContradiction:
		return true
	default:
		return false
	}
}

// IsValidIngestItemStatus reports whether status is a canonical IngestItemOutcome status.
func IsValidIngestItemStatus(status string) bool {
	switch status {
	case IngestItemStatusApplied,
		IngestItemStatusPendingRecorded,
		IngestItemStatusPromoted,
		IngestItemStatusExpired,
		IngestItemStatusDuplicate,
		IngestItemStatusCorroborated,
		IngestItemStatusIgnoredStalePending,
		IngestItemStatusIgnoredStaleObservation,
		IngestItemStatusConflict,
		IngestItemStatusInvalid:
		return true
	default:
		return false
	}
}

// IsValidNormalizedBrokerageActivityKind reports whether kind is buy, sell, dividend, interest, or split.
func IsValidNormalizedBrokerageActivityKind(kind string) bool {
	switch kind {
	case NormalizedBrokerageKindBuy,
		NormalizedBrokerageKindSell,
		NormalizedBrokerageKindDividend,
		NormalizedBrokerageKindInterest,
		NormalizedBrokerageKindSplit:
		return true
	default:
		return false
	}
}

// ValidateDataSourceID checks that id matches ^[a-z0-9][a-z0-9._-]{0,63}$ and
// contains no credential/secret material.
func ValidateDataSourceID(id string) error {
	if !equitySlugRe.MatchString(id) {
		return contractjson.Invalid(errors.New("id must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	if err := ValidateNoCredentialMaterial("", id); err != nil {
		return err
	}
	return nil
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

// FormatSourceRecordID constructs the canonical collision-free composite key
// "<sourceId>|<domain>|<encodedExternalRecordId>" using RFC 3986 unreserved
// literal bytes and uppercase %HH encoding for externalRecordId.
func FormatSourceRecordID(sourceID string, domain DataSourceDomain, externalRecordID string) (string, error) {
	if err := ValidateDataSourceID(sourceID); err != nil {
		return "", contractjson.At("sourceId", err)
	}
	if !domain.IsValid() {
		return "", contractjson.At("domain", errors.New("domain must be a canonical data source domain"))
	}
	if err := validateExternalRecordID(externalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return "", contractjson.At("externalRecordId", err)
	}
	return sourceID + "|" + string(domain) + "|" + encodePercentUnreserved(externalRecordID), nil
}

// DomainFreshnessPolicy configures optional per-domain freshness, valuation
// policy, and global authority rank (for global domains such as prices) on a
// DataSource.
type DomainFreshnessPolicy struct {
	MaxStaleDays        *int            `json:"maxStaleDays,omitempty"`
	ValuationPolicy     ValuationPolicy `json:"valuationPolicy,omitempty"`
	GlobalAuthorityRank *int            `json:"globalAuthorityRank,omitempty"`
}

// UnmarshalJSON strictly decodes a DomainFreshnessPolicy JSON object.
func (p *DomainFreshnessPolicy) UnmarshalJSON(raw []byte) error {
	var wire struct {
		MaxStaleDays        *int             `json:"maxStaleDays,omitempty"`
		ValuationPolicy     *ValuationPolicy `json:"valuationPolicy,omitempty"`
		GlobalAuthorityRank *int             `json:"globalAuthorityRank,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var vp ValuationPolicy
	if wire.ValuationPolicy != nil {
		if strings.TrimSpace(string(*wire.ValuationPolicy)) == "" {
			return contractjson.At("valuationPolicy", errors.New("valuationPolicy must be observed, derived, estimated, or manual_attested"))
		}
		vp = *wire.ValuationPolicy
	}
	decoded := DomainFreshnessPolicy{
		MaxStaleDays:        wire.MaxStaleDays,
		ValuationPolicy:     vp,
		GlobalAuthorityRank: wire.GlobalAuthorityRank,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*p = canon
	return nil
}

// Validate checks DomainFreshnessPolicy invariants without mutating p.
func (p DomainFreshnessPolicy) Validate() error {
	_, err := p.Canonical()
	return err
}

// Canonical validates p and returns a cloned copy.
func (p DomainFreshnessPolicy) Canonical() (DomainFreshnessPolicy, error) {
	if p.MaxStaleDays != nil && *p.MaxStaleDays < 0 {
		return DomainFreshnessPolicy{}, contractjson.At("maxStaleDays", errors.New("maxStaleDays must be nonnegative"))
	}
	if p.ValuationPolicy != "" && !p.ValuationPolicy.IsValid() {
		return DomainFreshnessPolicy{}, contractjson.At("valuationPolicy", errors.New("valuationPolicy must be observed, derived, estimated, or manual_attested"))
	}
	if p.GlobalAuthorityRank != nil && (*p.GlobalAuthorityRank < DataSourceMinAuthorityRank || *p.GlobalAuthorityRank > DataSourceMaxAuthorityRank) {
		return DomainFreshnessPolicy{}, contractjson.At("globalAuthorityRank", fmt.Errorf("globalAuthorityRank must be between %d and %d", DataSourceMinAuthorityRank, DataSourceMaxAuthorityRank))
	}
	return DomainFreshnessPolicy{
		MaxStaleDays:        cloneIntPtr(p.MaxStaleDays),
		ValuationPolicy:     p.ValuationPolicy,
		GlobalAuthorityRank: cloneIntPtr(p.GlobalAuthorityRank),
	}, nil
}

// AccountSourceBinding binds one external financial source account to one
// canonical household target with per-domain authority precedence.
type AccountSourceBinding struct {
	TargetRef         SourceTargetRef          `json:"targetRef"`
	ExternalAccountID string                   `json:"externalAccountId"`
	BankAccountKind   string                   `json:"bankAccountKind,omitempty"`
	BankID            string                   `json:"bankId,omitempty"`
	SupportedDomains  []DataSourceDomain       `json:"supportedDomains"`
	DomainAuthority   map[DataSourceDomain]int `json:"domainAuthority"`
	ValuationPolicy   ValuationPolicy          `json:"valuationPolicy,omitempty"`
	MaxStaleDays      *int                     `json:"maxStaleDays,omitempty"`
}

// UnmarshalJSON strictly decodes an AccountSourceBinding JSON object.
func (b *AccountSourceBinding) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef         SourceTargetRef  `json:"targetRef"`
		ExternalAccountID string           `json:"externalAccountId"`
		BankAccountKind   *string          `json:"bankAccountKind,omitempty"`
		BankID            *string          `json:"bankId,omitempty"`
		SupportedDomains  json.RawMessage  `json:"supportedDomains"`
		DomainAuthority   json.RawMessage  `json:"domainAuthority"`
		ValuationPolicy   *ValuationPolicy `json:"valuationPolicy,omitempty"`
		MaxStaleDays      *int             `json:"maxStaleDays,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	bankKind, err := decodeOtherAssetOptionalString("bankAccountKind", wire.BankAccountKind)
	if err != nil {
		return err
	}
	bankID, err := decodeOtherAssetOptionalString("bankId", wire.BankID)
	if err != nil {
		return err
	}
	domains, err := decodeStrictDomainSlice(wire.SupportedDomains)
	if err != nil {
		return contractjson.At("supportedDomains", err)
	}
	rawAuth, err := decodeStrictMap[int](wire.DomainAuthority)
	if err != nil {
		return contractjson.At("domainAuthority", err)
	}
	authMap := make(map[DataSourceDomain]int, len(rawAuth))
	for k, v := range rawAuth {
		authMap[DataSourceDomain(k)] = v
	}
	var vp ValuationPolicy
	if wire.ValuationPolicy != nil {
		if strings.TrimSpace(string(*wire.ValuationPolicy)) == "" {
			return contractjson.At("valuationPolicy", errors.New("valuationPolicy must be observed, derived, estimated, or manual_attested"))
		}
		vp = *wire.ValuationPolicy
	}
	decoded := AccountSourceBinding{
		TargetRef:         wire.TargetRef,
		ExternalAccountID: wire.ExternalAccountID,
		BankAccountKind:   bankKind,
		BankID:            bankID,
		SupportedDomains:  domains,
		DomainAuthority:   authMap,
		ValuationPolicy:   vp,
		MaxStaleDays:      wire.MaxStaleDays,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*b = canon
	return nil
}

// Validate checks AccountSourceBinding invariants without mutating b.
func (b AccountSourceBinding) Validate() error {
	_, err := b.Canonical()
	return err
}

// Canonical validates b and returns a cloned copy with supportedDomains sorted
// in ascending order and maps/pointers deep-cloned.
func (b AccountSourceBinding) Canonical() (AccountSourceBinding, error) {
	canonRef, kind, id, err := parseSourceTargetRefParts(string(b.TargetRef))
	if err != nil {
		return AccountSourceBinding{}, contractjson.At("targetRef", err)
	}
	if err := validateExternalRecordID(b.ExternalAccountID, AccountBindingMaxExternalIDBytes); err != nil {
		return AccountSourceBinding{}, contractjson.At("externalAccountId", err)
	}
	if err := ValidateNoCredentialMaterial("externalAccountId", b.ExternalAccountID); err != nil {
		return AccountSourceBinding{}, err
	}
	if kind == SourceTargetBank {
		if !budget.ValidEnvelopeID(id) {
			return AccountSourceBinding{}, contractjson.At("targetRef", errors.New("bank target destination must be a valid budget destination slug"))
		}
		if !IsValidBankAccountKind(b.BankAccountKind) {
			return AccountSourceBinding{}, contractjson.At("bankAccountKind", errors.New("bankAccountKind must be deposit or credit-card for bank:* bindings"))
		}
		if b.BankID != "" {
			if err := validateBoundedSingleLine("bankId", b.BankID, AccountBindingMaxBankIDBytes); err != nil {
				return AccountSourceBinding{}, err
			}
			if err := ValidateNoCredentialMaterial("bankId", b.BankID); err != nil {
				return AccountSourceBinding{}, err
			}
		}
	} else {
		if b.BankAccountKind != "" {
			return AccountSourceBinding{}, contractjson.At("bankAccountKind", errors.New("bankAccountKind is only permitted for bank:* bindings"))
		}
		if b.BankID != "" {
			return AccountSourceBinding{}, contractjson.At("bankId", errors.New("bankId is only permitted for bank:* bindings"))
		}
	}

	domains, domainSet, err := canonicalizeDataSourceDomains("supportedDomains", b.SupportedDomains, false)
	if err != nil {
		return AccountSourceBinding{}, err
	}
	if len(b.DomainAuthority) == 0 {
		return AccountSourceBinding{}, contractjson.At("domainAuthority", errors.New("domainAuthority must declare an authority rank for every binding domain"))
	}
	authKeys := make([]DataSourceDomain, 0, len(b.DomainAuthority))
	for k := range b.DomainAuthority {
		authKeys = append(authKeys, k)
	}
	slices.Sort(authKeys)
	authOut := make(map[DataSourceDomain]int, len(b.DomainAuthority))
	for _, k := range authKeys {
		if !k.IsValid() {
			return AccountSourceBinding{}, contractjson.At("domainAuthority", contractjson.At(string(k), errors.New("invalid data source domain")))
		}
		if _, ok := domainSet[k]; !ok {
			return AccountSourceBinding{}, contractjson.At("domainAuthority", contractjson.At(string(k), errors.New("domainAuthority key must be declared in binding supportedDomains")))
		}
		rank := b.DomainAuthority[k]
		if rank < DataSourceMinAuthorityRank || rank > DataSourceMaxAuthorityRank {
			return AccountSourceBinding{}, contractjson.At("domainAuthority", contractjson.At(string(k), fmt.Errorf("authority rank must be between %d and %d", DataSourceMinAuthorityRank, DataSourceMaxAuthorityRank)))
		}
		authOut[k] = rank
	}
	for _, d := range domains {
		if _, ok := authOut[d]; !ok {
			return AccountSourceBinding{}, contractjson.At("domainAuthority", contractjson.At(string(d), errors.New("missing authority rank for declared binding domain")))
		}
	}
	if b.ValuationPolicy != "" && !b.ValuationPolicy.IsValid() {
		return AccountSourceBinding{}, contractjson.At("valuationPolicy", errors.New("valuationPolicy must be observed, derived, estimated, or manual_attested"))
	}
	if b.MaxStaleDays != nil && *b.MaxStaleDays < 0 {
		return AccountSourceBinding{}, contractjson.At("maxStaleDays", errors.New("maxStaleDays must be nonnegative"))
	}

	return AccountSourceBinding{
		TargetRef:         canonRef,
		ExternalAccountID: b.ExternalAccountID,
		BankAccountKind:   b.BankAccountKind,
		BankID:            b.BankID,
		SupportedDomains:  domains,
		DomainAuthority:   authOut,
		ValuationPolicy:   b.ValuationPolicy,
		MaxStaleDays:      cloneIntPtr(b.MaxStaleDays),
	}, nil
}

// DataSource is the v1 domain payload persisted inside a C0
// VersionedEnvelope[DataSource] under v1/datasource and v1/datasourcerev.
type DataSource struct {
	ID                  string                                     `json:"id"`
	Name                string                                     `json:"name"`
	Kind                DataSourceKind                             `json:"kind"`
	ProviderLabel       string                                     `json:"providerLabel,omitempty"`
	SupportedDomains    []DataSourceDomain                         `json:"supportedDomains"`
	ValuationPolicy     ValuationPolicy                            `json:"valuationPolicy"`
	DomainPolicies      map[DataSourceDomain]DomainFreshnessPolicy `json:"domainPolicies,omitempty"`
	Bindings            []AccountSourceBinding                     `json:"bindings,omitempty"`
	DefaultMaxStaleDays int                                        `json:"defaultMaxStaleDays,omitempty"`
	Paused              bool                                       `json:"paused,omitempty"`
	Notes               string                                     `json:"notes,omitempty"`
}

// UnmarshalJSON strictly decodes a DataSource JSON object.
func (s *DataSource) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                  string          `json:"id"`
		Name                string          `json:"name"`
		Kind                DataSourceKind  `json:"kind"`
		ProviderLabel       *string         `json:"providerLabel,omitempty"`
		SupportedDomains    json.RawMessage `json:"supportedDomains"`
		ValuationPolicy     ValuationPolicy `json:"valuationPolicy"`
		DomainPolicies      json.RawMessage `json:"domainPolicies,omitempty"`
		Bindings            json.RawMessage `json:"bindings,omitempty"`
		DefaultMaxStaleDays int             `json:"defaultMaxStaleDays,omitempty"`
		Paused              bool            `json:"paused,omitempty"`
		Notes               string          `json:"notes,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	providerLabel, err := decodeOtherAssetOptionalString("providerLabel", wire.ProviderLabel)
	if err != nil {
		return err
	}
	domains, err := decodeStrictDomainSlice(wire.SupportedDomains)
	if err != nil {
		return contractjson.At("supportedDomains", err)
	}
	var policies map[DataSourceDomain]DomainFreshnessPolicy
	if len(wire.DomainPolicies) > 0 {
		rawPolicies, err := decodeStrictMap[DomainFreshnessPolicy](wire.DomainPolicies)
		if err != nil {
			return contractjson.At("domainPolicies", err)
		}
		policies = make(map[DataSourceDomain]DomainFreshnessPolicy, len(rawPolicies))
		for k, v := range rawPolicies {
			policies[DataSourceDomain(k)] = v
		}
	}
	bindings, err := decodeStrictSlice[AccountSourceBinding](wire.Bindings)
	if err != nil {
		return contractjson.At("bindings", err)
	}
	decoded := DataSource{
		ID:                  wire.ID,
		Name:                wire.Name,
		Kind:                wire.Kind,
		ProviderLabel:       providerLabel,
		SupportedDomains:    domains,
		ValuationPolicy:     wire.ValuationPolicy,
		DomainPolicies:      policies,
		Bindings:            bindings,
		DefaultMaxStaleDays: wire.DefaultMaxStaleDays,
		Paused:              wire.Paused,
		Notes:               wire.Notes,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*s = canon
	return nil
}

// Validate checks all DataSource invariants and credential hygiene rules without mutating s.
func (s DataSource) Validate() error {
	_, err := s.Canonical()
	return err
}

// Canonical validates s and returns a cloned copy with trimmed name/providerLabel,
// sorted supportedDomains, and bindings sorted by (TargetRef, ExternalAccountID).
func (s DataSource) Canonical() (DataSource, error) {
	if err := ValidateDataSourceID(s.ID); err != nil {
		return DataSource{}, contractjson.At("id", err)
	}
	name, err := normalizeBoundedSingleLine("name", s.Name, DataSourceMaxNameBytes)
	if err != nil {
		return DataSource{}, err
	}
	if err := ValidateNoCredentialMaterial("name", name); err != nil {
		return DataSource{}, err
	}
	if !s.Kind.IsValid() {
		return DataSource{}, contractjson.At("kind", errors.New("kind must be aggregator, statement_file, broker_export, payroll_export, market_feed, manual, or custom"))
	}
	providerLabel := ""
	if s.ProviderLabel != "" {
		providerLabel, err = normalizeBoundedSingleLine("providerLabel", s.ProviderLabel, DataSourceMaxProviderLabelBytes)
		if err != nil {
			return DataSource{}, err
		}
		if err := ValidateNoCredentialMaterial("providerLabel", providerLabel); err != nil {
			return DataSource{}, err
		}
	}
	domains, domainSet, err := canonicalizeDataSourceDomains("supportedDomains", s.SupportedDomains, true)
	if err != nil {
		return DataSource{}, err
	}
	if !s.ValuationPolicy.IsValid() {
		return DataSource{}, contractjson.At("valuationPolicy", errors.New("valuationPolicy must be observed, derived, estimated, or manual_attested"))
	}
	var policiesOut map[DataSourceDomain]DomainFreshnessPolicy
	if len(s.DomainPolicies) > 0 {
		keys := make([]DataSourceDomain, 0, len(s.DomainPolicies))
		for k := range s.DomainPolicies {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		policiesOut = make(map[DataSourceDomain]DomainFreshnessPolicy, len(s.DomainPolicies))
		for _, k := range keys {
			if !k.IsValid() {
				return DataSource{}, contractjson.At("domainPolicies", contractjson.At(string(k), errors.New("invalid data source domain")))
			}
			if _, ok := domainSet[k]; !ok {
				return DataSource{}, contractjson.At("domainPolicies", contractjson.At(string(k), errors.New("domain policy key must be declared in supportedDomains")))
			}
			pol, err := s.DomainPolicies[k].Canonical()
			if err != nil {
				return DataSource{}, contractjson.At("domainPolicies", contractjson.At(string(k), err))
			}
			if pol.GlobalAuthorityRank != nil && !k.IsGlobal() {
				return DataSource{}, contractjson.At("domainPolicies", contractjson.At(string(k), contractjson.At("globalAuthorityRank", fmt.Errorf("globalAuthorityRank is only permitted for global domain prices, not %q", k))))
			}
			policiesOut[k] = pol
		}
	}

	var bindingsOut []AccountSourceBinding
	if len(s.Bindings) > 0 {
		bindingsOut = make([]AccountSourceBinding, 0, len(s.Bindings))
		seenTargets := make(map[SourceTargetRef]struct{}, len(s.Bindings))
		seenExtIDs := make(map[string]struct{}, len(s.Bindings))
		for i, b := range s.Bindings {
			cb, err := b.Canonical()
			if err != nil {
				return DataSource{}, contractjson.At("bindings", contractjson.At(strconv.Itoa(i), err))
			}
			for j, d := range cb.SupportedDomains {
				if _, ok := domainSet[d]; !ok {
					return DataSource{}, contractjson.At("bindings", contractjson.At(strconv.Itoa(i), contractjson.At("supportedDomains", contractjson.At(strconv.Itoa(j), fmt.Errorf("binding domain %q must be declared in parent supportedDomains", d)))))
				}
			}
			if _, dup := seenTargets[cb.TargetRef]; dup {
				return DataSource{}, contractjson.At("bindings", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", fmt.Errorf("duplicate targetRef %q within data source", cb.TargetRef))))
			}
			seenTargets[cb.TargetRef] = struct{}{}
			if _, dup := seenExtIDs[cb.ExternalAccountID]; dup {
				return DataSource{}, contractjson.At("bindings", contractjson.At(strconv.Itoa(i), contractjson.At("externalAccountId", fmt.Errorf("duplicate externalAccountId %q within data source", cb.ExternalAccountID))))
			}
			seenExtIDs[cb.ExternalAccountID] = struct{}{}
			bindingsOut = append(bindingsOut, cb)
		}
		slices.SortFunc(bindingsOut, func(a, b AccountSourceBinding) int {
			if c := CompareSourceTargetRef(a.TargetRef, b.TargetRef); c != 0 {
				return c
			}
			return strings.Compare(a.ExternalAccountID, b.ExternalAccountID)
		})
	}

	if s.DefaultMaxStaleDays < 0 {
		return DataSource{}, contractjson.At("defaultMaxStaleDays", errors.New("defaultMaxStaleDays must be nonnegative"))
	}
	if err := validateBoundedMultilineNote("notes", s.Notes, DataSourceMaxNotesBytes); err != nil {
		return DataSource{}, err
	}

	return DataSource{
		ID:                  s.ID,
		Name:                name,
		Kind:                s.Kind,
		ProviderLabel:       providerLabel,
		SupportedDomains:    domains,
		ValuationPolicy:     s.ValuationPolicy,
		DomainPolicies:      policiesOut,
		Bindings:            bindingsOut,
		DefaultMaxStaleDays: s.DefaultMaxStaleDays,
		Paused:              s.Paused,
		Notes:               s.Notes,
	}, nil
}

// SaveDataSourceRequest creates (expectedRevision omitted) or updates
// (expectedRevision set to the observed C0 revision) a versioned DataSource.
type SaveDataSourceRequest struct {
	Payload          DataSource `json:"payload"`
	EffectiveAt      string     `json:"effectiveAt"`
	ExpectedRevision Revision   `json:"expectedRevision,omitempty"`
	ActorEntityID    string     `json:"actorEntityId,omitempty"`
	SourceDocID      string     `json:"sourceDocId,omitempty"`
	ProposalID       string     `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes SaveDataSourceRequest.
func (r *SaveDataSourceRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          DataSource `json:"payload"`
		EffectiveAt      string     `json:"effectiveAt"`
		ExpectedRevision *Revision  `json:"expectedRevision,omitempty"`
		ActorEntityID    *string    `json:"actorEntityId,omitempty"`
		SourceDocID      *string    `json:"sourceDocId,omitempty"`
		ProposalID       *string    `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	expectedRev, err := decodeOtherAssetOptionalRevision("expectedRevision", wire.ExpectedRevision)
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
	decoded := SaveDataSourceRequest{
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

// Validate checks SaveDataSourceRequest invariants without mutating r.
func (r SaveDataSourceRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveDataSourceRequest) Canonical() (SaveDataSourceRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveDataSourceRequest{}, contractjson.At("payload", err)
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return SaveDataSourceRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveDataSourceRequest{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return SaveDataSourceRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return SaveDataSourceRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return SaveDataSourceRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// GetDataSourceRequest retrieves one DataSource envelope by ID, optionally as of a civil date.
type GetDataSourceRequest struct {
	ID   string `json:"id"`
	AsOf string `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes GetDataSourceRequest.
func (r *GetDataSourceRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID   string  `json:"id"`
		AsOf *string `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf, err := decodeOtherAssetOptionalString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	decoded := GetDataSourceRequest{ID: wire.ID, AsOf: asOf}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks GetDataSourceRequest fields.
func (r GetDataSourceRequest) Validate() error {
	if err := ValidateDataSourceID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if r.AsOf != "" {
		if err := validateOtherAssetEffectiveAt(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// ListDataSourcesRequest filters DataSource envelopes by targetRef, domain,
// kind, and archive inclusion.
type ListDataSourcesRequest struct {
	TargetRef       SourceTargetRef  `json:"targetRef,omitempty"`
	Domain          DataSourceDomain `json:"domain,omitempty"`
	Kind            DataSourceKind   `json:"kind,omitempty"`
	IncludeArchived bool             `json:"includeArchived,omitempty"`
}

// UnmarshalJSON strictly decodes ListDataSourcesRequest.
func (r *ListDataSourcesRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef       *SourceTargetRef  `json:"targetRef,omitempty"`
		Domain          *DataSourceDomain `json:"domain,omitempty"`
		Kind            *DataSourceKind   `json:"kind,omitempty"`
		IncludeArchived bool              `json:"includeArchived,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var targetRef SourceTargetRef
	if wire.TargetRef != nil {
		targetRef = *wire.TargetRef
	}
	var domain DataSourceDomain
	if wire.Domain != nil {
		if strings.TrimSpace(string(*wire.Domain)) == "" {
			return contractjson.At("domain", errors.New("domain must be a canonical data source domain when supplied"))
		}
		domain = *wire.Domain
	}
	var kind DataSourceKind
	if wire.Kind != nil {
		if strings.TrimSpace(string(*wire.Kind)) == "" {
			return contractjson.At("kind", errors.New("kind must be a canonical data source kind when supplied"))
		}
		kind = *wire.Kind
	}
	decoded := ListDataSourcesRequest{
		TargetRef:       targetRef,
		Domain:          domain,
		Kind:            kind,
		IncludeArchived: wire.IncludeArchived,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks ListDataSourcesRequest filters.
func (r ListDataSourcesRequest) Validate() error {
	if !r.TargetRef.IsEmpty() {
		if _, err := ParseSourceTargetRef(string(r.TargetRef)); err != nil {
			return contractjson.At("targetRef", err)
		}
	}
	if r.Domain != "" && !r.Domain.IsValid() {
		return contractjson.At("domain", errors.New("domain must be a canonical data source domain"))
	}
	if r.Kind != "" && !r.Kind.IsValid() {
		return contractjson.At("kind", errors.New("kind must be a canonical data source kind"))
	}
	return nil
}

// ArchiveDataSourceRequest tombstones an active DataSource at expectedRevision.
type ArchiveDataSourceRequest struct {
	ID               string   `json:"id"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes ArchiveDataSourceRequest.
func (r *ArchiveDataSourceRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID               string   `json:"id"`
		EffectiveAt      string   `json:"effectiveAt"`
		ExpectedRevision Revision `json:"expectedRevision"`
		ActorEntityID    *string  `json:"actorEntityId,omitempty"`
		SourceDocID      *string  `json:"sourceDocId,omitempty"`
		ProposalID       *string  `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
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
	decoded := ArchiveDataSourceRequest{
		ID:               wire.ID,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: wire.ExpectedRevision,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks ArchiveDataSourceRequest invariants.
func (r ArchiveDataSourceRequest) Validate() error {
	if err := ValidateDataSourceID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return contractjson.At("expectedRevision", err)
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

// FieldProvenanceEntry captures C11-compatible field-level evidence provenance
// for one canonical normalized field path.
type FieldProvenanceEntry struct {
	SourceID         string          `json:"sourceId"`
	ExternalRecordID string          `json:"externalRecordId"`
	ObservedAt       string          `json:"observedAt"`
	EffectiveDate    string          `json:"effectiveDate"`
	ValuationPolicy  ValuationPolicy `json:"valuationPolicy"`
	AuthorityRank    int             `json:"authorityRank"`
	SourceDocID      string          `json:"sourceDocId,omitempty"`
}

// UnmarshalJSON strictly decodes FieldProvenanceEntry.
func (e *FieldProvenanceEntry) UnmarshalJSON(raw []byte) error {
	var wire struct {
		SourceID         string          `json:"sourceId"`
		ExternalRecordID string          `json:"externalRecordId"`
		ObservedAt       string          `json:"observedAt"`
		EffectiveDate    string          `json:"effectiveDate"`
		ValuationPolicy  ValuationPolicy `json:"valuationPolicy"`
		AuthorityRank    int             `json:"authorityRank"`
		SourceDocID      *string         `json:"sourceDocId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	decoded := FieldProvenanceEntry{
		SourceID:         wire.SourceID,
		ExternalRecordID: wire.ExternalRecordID,
		ObservedAt:       wire.ObservedAt,
		EffectiveDate:    wire.EffectiveDate,
		ValuationPolicy:  wire.ValuationPolicy,
		AuthorityRank:    wire.AuthorityRank,
		SourceDocID:      sourceDocID,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*e = decoded
	return nil
}

// Validate checks FieldProvenanceEntry invariants.
func (e FieldProvenanceEntry) Validate() error {
	if err := ValidateDataSourceID(e.SourceID); err != nil {
		return contractjson.At("sourceId", err)
	}
	if err := validateExternalRecordID(e.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if _, err := storage.ValidateRecordedAt(e.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	if err := validateOtherAssetEffectiveAt(e.EffectiveDate); err != nil {
		return contractjson.At("effectiveDate", err)
	}
	if !e.ValuationPolicy.IsValid() {
		return contractjson.At("valuationPolicy", errors.New("valuationPolicy must be observed, derived, estimated, or manual_attested"))
	}
	if e.AuthorityRank < DataSourceMinAuthorityRank || e.AuthorityRank > DataSourceMaxAuthorityRank {
		return contractjson.At("authorityRank", fmt.Errorf("authorityRank must be between %d and %d", DataSourceMinAuthorityRank, DataSourceMaxAuthorityRank))
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", e.SourceDocID); err != nil {
		return err
	}
	return nil
}

// SourceRecord is the v1 domain payload persisted inside a C0
// VersionedEnvelope[SourceRecord] under v1/sourcerecord and v1/sourcerecordrev
// keyed by "<sourceId>|<domain>|<encodedExternalRecordId>".
type SourceRecord struct {
	ID                        string                          `json:"id"`
	SourceID                  string                          `json:"sourceId"`
	ExternalRecordID          string                          `json:"externalRecordId"`
	TargetRef                 SourceTargetRef                 `json:"targetRef,omitempty"`
	Domain                    DataSourceDomain                `json:"domain"`
	LifecycleState            SourceRecordLifecycleState      `json:"lifecycleState"`
	ReplacesPendingExternalID string                          `json:"replacesPendingExternalId,omitempty"`
	PromotedToExternalID      string                          `json:"promotedToExternalId,omitempty"`
	EffectiveDate             string                          `json:"effectiveDate"`
	AuthorizedDate            string                          `json:"authorizedDate,omitempty"`
	ObservedAt                string                          `json:"observedAt"`
	ImportedAt                string                          `json:"importedAt"`
	SourceDocID               string                          `json:"sourceDocId,omitempty"`
	ValuationPolicy           ValuationPolicy                 `json:"valuationPolicy"`
	AuthorityRank             int                             `json:"authorityRank"`
	Amount                    *USD                            `json:"amount,omitempty"`
	CanonicalRecordRef        string                          `json:"canonicalRecordRef,omitempty"`
	PayloadDigest             string                          `json:"payloadDigest"`
	FieldProvenance           map[string]FieldProvenanceEntry `json:"fieldProvenance,omitempty"`
}

// UnmarshalJSON strictly decodes SourceRecord.
func (r *SourceRecord) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                        string                     `json:"id"`
		SourceID                  string                     `json:"sourceId"`
		ExternalRecordID          string                     `json:"externalRecordId"`
		TargetRef                 *SourceTargetRef           `json:"targetRef,omitempty"`
		Domain                    DataSourceDomain           `json:"domain"`
		LifecycleState            SourceRecordLifecycleState `json:"lifecycleState"`
		ReplacesPendingExternalID *string                    `json:"replacesPendingExternalId,omitempty"`
		PromotedToExternalID      *string                    `json:"promotedToExternalId,omitempty"`
		EffectiveDate             string                     `json:"effectiveDate"`
		AuthorizedDate            *string                    `json:"authorizedDate,omitempty"`
		ObservedAt                string                     `json:"observedAt"`
		ImportedAt                string                     `json:"importedAt"`
		SourceDocID               *string                    `json:"sourceDocId,omitempty"`
		ValuationPolicy           ValuationPolicy            `json:"valuationPolicy"`
		AuthorityRank             int                        `json:"authorityRank"`
		Amount                    *USD                       `json:"amount,omitempty"`
		CanonicalRecordRef        *string                    `json:"canonicalRecordRef,omitempty"`
		PayloadDigest             string                     `json:"payloadDigest"`
		FieldProvenance           json.RawMessage            `json:"fieldProvenance,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var targetRef SourceTargetRef
	if wire.TargetRef != nil {
		targetRef = *wire.TargetRef
	}
	replacesID, err := decodeOtherAssetOptionalString("replacesPendingExternalId", wire.ReplacesPendingExternalID)
	if err != nil {
		return err
	}
	promotedID, err := decodeOtherAssetOptionalString("promotedToExternalId", wire.PromotedToExternalID)
	if err != nil {
		return err
	}
	authDate, err := decodeOtherAssetOptionalString("authorizedDate", wire.AuthorizedDate)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	canonRecordRef, err := decodeOtherAssetOptionalString("canonicalRecordRef", wire.CanonicalRecordRef)
	if err != nil {
		return err
	}
	fieldProv, err := decodeStrictMap[FieldProvenanceEntry](wire.FieldProvenance)
	if err != nil {
		return contractjson.At("fieldProvenance", err)
	}
	decoded := SourceRecord{
		ID:                        wire.ID,
		SourceID:                  wire.SourceID,
		ExternalRecordID:          wire.ExternalRecordID,
		TargetRef:                 targetRef,
		Domain:                    wire.Domain,
		LifecycleState:            wire.LifecycleState,
		ReplacesPendingExternalID: replacesID,
		PromotedToExternalID:      promotedID,
		EffectiveDate:             wire.EffectiveDate,
		AuthorizedDate:            authDate,
		ObservedAt:                wire.ObservedAt,
		ImportedAt:                wire.ImportedAt,
		SourceDocID:               sourceDocID,
		ValuationPolicy:           wire.ValuationPolicy,
		AuthorityRank:             wire.AuthorityRank,
		Amount:                    wire.Amount,
		CanonicalRecordRef:        canonRecordRef,
		PayloadDigest:             wire.PayloadDigest,
		FieldProvenance:           fieldProv,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks SourceRecord invariants without mutating r.
func (r SourceRecord) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a cloned copy.
func (r SourceRecord) Canonical() (SourceRecord, error) {
	wantID, err := FormatSourceRecordID(r.SourceID, r.Domain, r.ExternalRecordID)
	if err != nil {
		return SourceRecord{}, err
	}
	if r.ID != wantID {
		return SourceRecord{}, contractjson.At("id", fmt.Errorf("id must equal canonical composite key %q", wantID))
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", r.ExternalRecordID); err != nil {
		return SourceRecord{}, err
	}
	var canonRef SourceTargetRef
	if !r.TargetRef.IsEmpty() {
		if r.Domain.IsGlobal() {
			return SourceRecord{}, contractjson.At("targetRef", fmt.Errorf("targetRef must be omitted for global domain %q", r.Domain))
		}
		canonRef, err = ParseSourceTargetRef(string(r.TargetRef))
		if err != nil {
			return SourceRecord{}, contractjson.At("targetRef", err)
		}
	}
	if !r.LifecycleState.IsValid() {
		return SourceRecord{}, contractjson.At("lifecycleState", errors.New("lifecycleState must be pending, posted, promoted, expired, or superseded"))
	}
	if r.ReplacesPendingExternalID != "" {
		if err := validateExternalRecordID(r.ReplacesPendingExternalID, SourceRecordMaxExternalIDBytes); err != nil {
			return SourceRecord{}, contractjson.At("replacesPendingExternalId", err)
		}
		if err := ValidateNoCredentialMaterial("replacesPendingExternalId", r.ReplacesPendingExternalID); err != nil {
			return SourceRecord{}, err
		}
	}
	if r.PromotedToExternalID != "" {
		if err := validateExternalRecordID(r.PromotedToExternalID, SourceRecordMaxExternalIDBytes); err != nil {
			return SourceRecord{}, contractjson.At("promotedToExternalId", err)
		}
		if err := ValidateNoCredentialMaterial("promotedToExternalId", r.PromotedToExternalID); err != nil {
			return SourceRecord{}, err
		}
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveDate); err != nil {
		return SourceRecord{}, contractjson.At("effectiveDate", err)
	}
	if r.AuthorizedDate != "" {
		if err := validateOtherAssetEffectiveAt(r.AuthorizedDate); err != nil {
			return SourceRecord{}, contractjson.At("authorizedDate", err)
		}
	}
	if _, err := storage.ValidateRecordedAt(r.ObservedAt); err != nil {
		return SourceRecord{}, contractjson.At("observedAt", contractjson.Invalid(err))
	}
	if _, err := storage.ValidateRecordedAt(r.ImportedAt); err != nil {
		return SourceRecord{}, contractjson.At("importedAt", contractjson.Invalid(err))
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return SourceRecord{}, err
	}
	if !r.ValuationPolicy.IsValid() {
		return SourceRecord{}, contractjson.At("valuationPolicy", errors.New("valuationPolicy must be observed, derived, estimated, or manual_attested"))
	}
	if r.AuthorityRank < DataSourceMinAuthorityRank || r.AuthorityRank > DataSourceMaxAuthorityRank {
		return SourceRecord{}, contractjson.At("authorityRank", fmt.Errorf("authorityRank must be between %d and %d", DataSourceMinAuthorityRank, DataSourceMaxAuthorityRank))
	}
	if r.CanonicalRecordRef != "" {
		if err := validateBoundedSingleLine("canonicalRecordRef", r.CanonicalRecordRef, SourceRecordMaxCanonicalRefBytes); err != nil {
			return SourceRecord{}, err
		}
		if !isCanonicalBankPostingSHA256Ref(r.CanonicalRecordRef) {
			if err := ValidateNoCredentialMaterial("canonicalRecordRef", r.CanonicalRecordRef); err != nil {
				return SourceRecord{}, err
			}
		}
	}
	if !isLowerHex64(r.PayloadDigest) {
		return SourceRecord{}, contractjson.At("payloadDigest", errors.New("payloadDigest must be a 64-character lowercase hexadecimal SHA-256 digest"))
	}
	var provOut map[string]FieldProvenanceEntry
	if len(r.FieldProvenance) > 0 {
		keys := make([]string, 0, len(r.FieldProvenance))
		for k := range r.FieldProvenance {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		provOut = make(map[string]FieldProvenanceEntry, len(r.FieldProvenance))
		for _, k := range keys {
			if strings.TrimSpace(k) == "" || strings.TrimSpace(k) != k || strings.IndexFunc(k, unicode.IsControl) >= 0 {
				return SourceRecord{}, contractjson.At("fieldProvenance", contractjson.At(k, errors.New("field provenance path must be nonblank without surrounding whitespace or control characters")))
			}
			entry := r.FieldProvenance[k]
			if err := entry.Validate(); err != nil {
				return SourceRecord{}, contractjson.At("fieldProvenance", contractjson.At(k, err))
			}
			provOut[k] = entry
		}
	}

	out := r
	out.TargetRef = canonRef
	out.Amount = cloneOtherAssetUSD(r.Amount)
	out.FieldProvenance = provOut
	return out, nil
}

// IngestItemConflict is the deterministic, C11-compatible conflict structure
// surfaced when an ingested observation disagrees with canonical or higher-
// authority evidence.
type IngestItemConflict struct {
	Code                  string `json:"code"`
	FieldPath             string `json:"fieldPath,omitempty"`
	ExistingSourceID      string `json:"existingSourceId,omitempty"`
	ExistingAuthorityRank int    `json:"existingAuthorityRank,omitempty"`
	ExistingValue         string `json:"existingValue,omitempty"`
	ExistingObservedAt    string `json:"existingObservedAt,omitempty"`
	IncomingSourceID      string `json:"incomingSourceId"`
	IncomingAuthorityRank int    `json:"incomingAuthorityRank"`
	IncomingValue         string `json:"incomingValue,omitempty"`
	IncomingObservedAt    string `json:"incomingObservedAt,omitempty"`
	ResolutionHint        string `json:"resolutionHint"`
}

// UnmarshalJSON strictly decodes IngestItemConflict.
func (c *IngestItemConflict) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Code                  string  `json:"code"`
		FieldPath             *string `json:"fieldPath,omitempty"`
		ExistingSourceID      *string `json:"existingSourceId,omitempty"`
		ExistingAuthorityRank int     `json:"existingAuthorityRank,omitempty"`
		ExistingValue         *string `json:"existingValue,omitempty"`
		ExistingObservedAt    *string `json:"existingObservedAt,omitempty"`
		IncomingSourceID      string  `json:"incomingSourceId"`
		IncomingAuthorityRank int     `json:"incomingAuthorityRank"`
		IncomingValue         *string `json:"incomingValue,omitempty"`
		IncomingObservedAt    *string `json:"incomingObservedAt,omitempty"`
		ResolutionHint        string  `json:"resolutionHint"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	fieldPath, err := decodeOtherAssetOptionalString("fieldPath", wire.FieldPath)
	if err != nil {
		return err
	}
	existingSourceID, err := decodeOtherAssetOptionalString("existingSourceId", wire.ExistingSourceID)
	if err != nil {
		return err
	}
	existingValue, err := decodeOtherAssetOptionalString("existingValue", wire.ExistingValue)
	if err != nil {
		return err
	}
	existingObservedAt, err := decodeOtherAssetOptionalString("existingObservedAt", wire.ExistingObservedAt)
	if err != nil {
		return err
	}
	incomingValue, err := decodeOtherAssetOptionalString("incomingValue", wire.IncomingValue)
	if err != nil {
		return err
	}
	incomingObservedAt, err := decodeOtherAssetOptionalString("incomingObservedAt", wire.IncomingObservedAt)
	if err != nil {
		return err
	}
	decoded := IngestItemConflict{
		Code:                  wire.Code,
		FieldPath:             fieldPath,
		ExistingSourceID:      existingSourceID,
		ExistingAuthorityRank: wire.ExistingAuthorityRank,
		ExistingValue:         existingValue,
		ExistingObservedAt:    existingObservedAt,
		IncomingSourceID:      wire.IncomingSourceID,
		IncomingAuthorityRank: wire.IncomingAuthorityRank,
		IncomingValue:         incomingValue,
		IncomingObservedAt:    incomingObservedAt,
		ResolutionHint:        wire.ResolutionHint,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*c = decoded
	return nil
}

// Validate checks IngestItemConflict invariants.
func (c IngestItemConflict) Validate() error {
	if !IsValidIngestConflictCode(c.Code) {
		return contractjson.At("code", errors.New("code must be a canonical ingest conflict code"))
	}
	if c.ExistingSourceID != "" {
		if err := ValidateDataSourceID(c.ExistingSourceID); err != nil {
			return contractjson.At("existingSourceId", err)
		}
	}
	if c.ExistingAuthorityRank != 0 && (c.ExistingAuthorityRank < DataSourceMinAuthorityRank || c.ExistingAuthorityRank > DataSourceMaxAuthorityRank) {
		return contractjson.At("existingAuthorityRank", fmt.Errorf("existingAuthorityRank must be between %d and %d", DataSourceMinAuthorityRank, DataSourceMaxAuthorityRank))
	}
	if c.ExistingObservedAt != "" {
		if _, err := storage.ValidateRecordedAt(c.ExistingObservedAt); err != nil {
			return contractjson.At("existingObservedAt", contractjson.Invalid(err))
		}
	}
	if err := ValidateDataSourceID(c.IncomingSourceID); err != nil {
		return contractjson.At("incomingSourceId", err)
	}
	if c.IncomingAuthorityRank < DataSourceMinAuthorityRank || c.IncomingAuthorityRank > DataSourceMaxAuthorityRank {
		return contractjson.At("incomingAuthorityRank", fmt.Errorf("incomingAuthorityRank must be between %d and %d", DataSourceMinAuthorityRank, DataSourceMaxAuthorityRank))
	}
	if c.IncomingObservedAt != "" {
		if _, err := storage.ValidateRecordedAt(c.IncomingObservedAt); err != nil {
			return contractjson.At("incomingObservedAt", contractjson.Invalid(err))
		}
	}
	if strings.TrimSpace(c.ResolutionHint) == "" {
		return contractjson.At("resolutionHint", errors.New("resolutionHint must be nonblank"))
	}
	return nil
}

// NormalizedBankTransaction represents one normalized bank/card register
// transaction (pending, posted, or expired) targeting bank:<destination>.
type NormalizedBankTransaction struct {
	ExternalRecordID          string                     `json:"externalRecordId"`
	TargetRef                 SourceTargetRef            `json:"targetRef"`
	Status                    SourceRecordLifecycleState `json:"status"`
	ReplacesPendingExternalID string                     `json:"replacesPendingExternalId,omitempty"`
	EffectiveDate             string                     `json:"effectiveDate"`
	AuthorizedDate            string                     `json:"authorizedDate,omitempty"`
	Amount                    USD                        `json:"amount"`
	Payee                     string                     `json:"payee"`
	BankKind                  string                     `json:"bankKind,omitempty"`
	Memo                      string                     `json:"memo,omitempty"`
	ObservedAt                string                     `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedBankTransaction.
func (t *NormalizedBankTransaction) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ExternalRecordID          string                     `json:"externalRecordId"`
		TargetRef                 SourceTargetRef            `json:"targetRef"`
		Status                    SourceRecordLifecycleState `json:"status"`
		ReplacesPendingExternalID *string                    `json:"replacesPendingExternalId,omitempty"`
		EffectiveDate             string                     `json:"effectiveDate"`
		AuthorizedDate            *string                    `json:"authorizedDate,omitempty"`
		Amount                    USD                        `json:"amount"`
		Payee                     string                     `json:"payee"`
		BankKind                  *string                    `json:"bankKind,omitempty"`
		Memo                      string                     `json:"memo,omitempty"`
		ObservedAt                string                     `json:"observedAt"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	replacesID, err := decodeOtherAssetOptionalString("replacesPendingExternalId", wire.ReplacesPendingExternalID)
	if err != nil {
		return err
	}
	authDate, err := decodeOtherAssetOptionalString("authorizedDate", wire.AuthorizedDate)
	if err != nil {
		return err
	}
	bankKind, err := decodeOtherAssetOptionalString("bankKind", wire.BankKind)
	if err != nil {
		return err
	}
	decoded := NormalizedBankTransaction{
		ExternalRecordID:          wire.ExternalRecordID,
		TargetRef:                 wire.TargetRef,
		Status:                    wire.Status,
		ReplacesPendingExternalID: replacesID,
		EffectiveDate:             wire.EffectiveDate,
		AuthorizedDate:            authDate,
		Amount:                    wire.Amount,
		Payee:                     wire.Payee,
		BankKind:                  bankKind,
		Memo:                      wire.Memo,
		ObservedAt:                wire.ObservedAt,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*t = decoded
	return nil
}

// Validate checks NormalizedBankTransaction invariants and credential hygiene.
func (t NormalizedBankTransaction) Validate() error {
	if err := validateExternalRecordID(t.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", t.ExternalRecordID); err != nil {
		return err
	}
	_, kind, id, err := parseSourceTargetRefParts(string(t.TargetRef))
	if err != nil {
		return contractjson.At("targetRef", err)
	}
	if kind != SourceTargetBank || !budget.ValidEnvelopeID(id) {
		return contractjson.At("targetRef", errors.New("targetRef must be a valid bank:<destination> reference"))
	}
	switch t.Status {
	case SourceRecordStatePending, SourceRecordStatePosted, SourceRecordStateExpired:
	default:
		return contractjson.At("status", errors.New("status must be pending, posted, or expired"))
	}
	if t.ReplacesPendingExternalID != "" {
		if t.Status != SourceRecordStatePosted {
			return contractjson.At("replacesPendingExternalId", errors.New("replacesPendingExternalId is only permitted when status is posted"))
		}
		if err := validateExternalRecordID(t.ReplacesPendingExternalID, SourceRecordMaxExternalIDBytes); err != nil {
			return contractjson.At("replacesPendingExternalId", err)
		}
		if err := ValidateNoCredentialMaterial("replacesPendingExternalId", t.ReplacesPendingExternalID); err != nil {
			return err
		}
	}
	if err := validateOtherAssetEffectiveAt(t.EffectiveDate); err != nil {
		return contractjson.At("effectiveDate", err)
	}
	if t.AuthorizedDate != "" {
		if err := validateOtherAssetEffectiveAt(t.AuthorizedDate); err != nil {
			return contractjson.At("authorizedDate", err)
		}
	}
	if t.Amount.Cents() == 0 {
		return contractjson.At("amount", errors.New("amount must be non-zero"))
	}
	if _, err := normalizeBoundedSingleLine("payee", t.Payee, 200); err != nil {
		return err
	}
	if err := ValidateNoCredentialMaterial("payee", t.Payee); err != nil {
		return err
	}
	if t.BankKind != "" {
		if err := validateBoundedSingleLine("bankKind", t.BankKind, 64); err != nil {
			return err
		}
		if err := ValidateNoCredentialMaterial("bankKind", t.BankKind); err != nil {
			return err
		}
	}
	if err := validateBoundedMultilineNote("memo", t.Memo, DataSourceMaxNotesBytes); err != nil {
		return err
	}
	if _, err := storage.ValidateRecordedAt(t.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// NormalizedBankBalance represents one dated bank/card register balance
// observation targeting bank:<destination>.
type NormalizedBankBalance struct {
	ExternalRecordID string          `json:"externalRecordId"`
	TargetRef        SourceTargetRef `json:"targetRef"`
	EffectiveDate    string          `json:"effectiveDate"`
	Balance          USD             `json:"balance"`
	ObservedAt       string          `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedBankBalance.
func (b *NormalizedBankBalance) UnmarshalJSON(raw []byte) error {
	type wire NormalizedBankBalance
	if err := contractjson.Object(raw, (*wire)(b)); err != nil {
		return err
	}
	return b.Validate()
}

// Validate checks NormalizedBankBalance invariants and credential hygiene.
func (b NormalizedBankBalance) Validate() error {
	if err := validateExternalRecordID(b.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", b.ExternalRecordID); err != nil {
		return err
	}
	_, kind, id, err := parseSourceTargetRefParts(string(b.TargetRef))
	if err != nil {
		return contractjson.At("targetRef", err)
	}
	if kind != SourceTargetBank || !budget.ValidEnvelopeID(id) {
		return contractjson.At("targetRef", errors.New("targetRef must be a valid bank:<destination> reference"))
	}
	if err := validateOtherAssetEffectiveAt(b.EffectiveDate); err != nil {
		return contractjson.At("effectiveDate", err)
	}
	if _, err := storage.ValidateRecordedAt(b.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// NormalizedCardStatement represents one normalized credit card statement
// targeting card:<cardId>.
type NormalizedCardStatement struct {
	ExternalRecordID   string          `json:"externalRecordId"`
	TargetRef          SourceTargetRef `json:"targetRef"`
	StatementCloseDate string          `json:"statementCloseDate"`
	PaymentDate        string          `json:"paymentDate"`
	StatementBalance   USD             `json:"statementBalance"`
	ObservedAt         string          `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedCardStatement.
func (s *NormalizedCardStatement) UnmarshalJSON(raw []byte) error {
	type wire NormalizedCardStatement
	if err := contractjson.Object(raw, (*wire)(s)); err != nil {
		return err
	}
	return s.Validate()
}

// Validate checks NormalizedCardStatement invariants (preserving explicit $0.00).
func (s NormalizedCardStatement) Validate() error {
	if err := validateExternalRecordID(s.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", s.ExternalRecordID); err != nil {
		return err
	}
	_, kind, _, err := parseSourceTargetRefParts(string(s.TargetRef))
	if err != nil {
		return contractjson.At("targetRef", err)
	}
	if kind != SourceTargetCard {
		return contractjson.At("targetRef", errors.New("targetRef must be a card:<cardId> reference"))
	}
	if err := validateOtherAssetEffectiveAt(s.StatementCloseDate); err != nil {
		return contractjson.At("statementCloseDate", err)
	}
	if err := validateOtherAssetEffectiveAt(s.PaymentDate); err != nil {
		return contractjson.At("paymentDate", err)
	}
	if s.PaymentDate < s.StatementCloseDate {
		return contractjson.At("paymentDate", errors.New("paymentDate cannot precede statementCloseDate"))
	}
	if s.StatementBalance.Cents() < 0 {
		return contractjson.At("statementBalance", errors.New("statementBalance must be nonnegative"))
	}
	if _, err := storage.ValidateRecordedAt(s.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// NormalizedBrokerageActivity represents one normalized brokerage trade,
// dividend, interest, or split activity targeting account:<accountId>.
type NormalizedBrokerageActivity struct {
	ExternalRecordID          string                     `json:"externalRecordId"`
	TargetRef                 SourceTargetRef            `json:"targetRef"`
	Status                    SourceRecordLifecycleState `json:"status"`
	ReplacesPendingExternalID string                     `json:"replacesPendingExternalId,omitempty"`
	Kind                      string                     `json:"kind"`
	EffectiveDate             string                     `json:"effectiveDate"`
	Symbol                    string                     `json:"symbol,omitempty"`
	Shares                    *ShareQuantity             `json:"shares,omitempty"`
	Price                     *USD                       `json:"price,omitempty"`
	Commission                *USD                       `json:"commission,omitempty"`
	Amount                    *USD                       `json:"amount,omitempty"`
	TaxCharacter              string                     `json:"taxCharacter,omitempty"`
	LotID                     string                     `json:"lotId,omitempty"`
	LotSelections             []BrokerageLotSelection    `json:"lotSelections,omitempty"`
	NewShares                 int64                      `json:"newShares,omitempty"`
	OldShares                 int64                      `json:"oldShares,omitempty"`
	ObservedAt                string                     `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedBrokerageActivity.
func (a *NormalizedBrokerageActivity) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ExternalRecordID          string                     `json:"externalRecordId"`
		TargetRef                 SourceTargetRef            `json:"targetRef"`
		Status                    SourceRecordLifecycleState `json:"status"`
		ReplacesPendingExternalID *string                    `json:"replacesPendingExternalId,omitempty"`
		Kind                      string                     `json:"kind"`
		EffectiveDate             string                     `json:"effectiveDate"`
		Symbol                    *string                    `json:"symbol,omitempty"`
		Shares                    *ShareQuantity             `json:"shares,omitempty"`
		Price                     *USD                       `json:"price,omitempty"`
		Commission                *USD                       `json:"commission,omitempty"`
		Amount                    *USD                       `json:"amount,omitempty"`
		TaxCharacter              *string                    `json:"taxCharacter,omitempty"`
		LotID                     *string                    `json:"lotId,omitempty"`
		LotSelections             json.RawMessage            `json:"lotSelections,omitempty"`
		NewShares                 int64                      `json:"newShares,omitempty"`
		OldShares                 int64                      `json:"oldShares,omitempty"`
		ObservedAt                string                     `json:"observedAt"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	replacesID, err := decodeOtherAssetOptionalString("replacesPendingExternalId", wire.ReplacesPendingExternalID)
	if err != nil {
		return err
	}
	symbol, err := decodeOtherAssetOptionalString("symbol", wire.Symbol)
	if err != nil {
		return err
	}
	taxChar, err := decodeOtherAssetOptionalString("taxCharacter", wire.TaxCharacter)
	if err != nil {
		return err
	}
	lotID, err := decodeOtherAssetOptionalString("lotId", wire.LotID)
	if err != nil {
		return err
	}
	lotSelections, err := decodeStrictSlice[BrokerageLotSelection](wire.LotSelections)
	if err != nil {
		return contractjson.At("lotSelections", err)
	}
	decoded := NormalizedBrokerageActivity{
		ExternalRecordID:          wire.ExternalRecordID,
		TargetRef:                 wire.TargetRef,
		Status:                    wire.Status,
		ReplacesPendingExternalID: replacesID,
		Kind:                      wire.Kind,
		EffectiveDate:             wire.EffectiveDate,
		Symbol:                    symbol,
		Shares:                    wire.Shares,
		Price:                     wire.Price,
		Commission:                wire.Commission,
		Amount:                    wire.Amount,
		TaxCharacter:              taxChar,
		LotID:                     lotID,
		LotSelections:             lotSelections,
		NewShares:                 wire.NewShares,
		OldShares:                 wire.OldShares,
		ObservedAt:                wire.ObservedAt,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*a = decoded
	return nil
}

// Validate checks NormalizedBrokerageActivity structural invariants.
func (a NormalizedBrokerageActivity) Validate() error {
	if err := validateExternalRecordID(a.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", a.ExternalRecordID); err != nil {
		return err
	}
	_, kind, _, err := parseSourceTargetRefParts(string(a.TargetRef))
	if err != nil {
		return contractjson.At("targetRef", err)
	}
	if kind != SourceTargetAccount {
		return contractjson.At("targetRef", errors.New("targetRef must be an account:<accountId> reference"))
	}
	switch a.Status {
	case SourceRecordStatePending, SourceRecordStatePosted, SourceRecordStateExpired:
	default:
		return contractjson.At("status", errors.New("status must be pending, posted, or expired"))
	}
	if a.ReplacesPendingExternalID != "" {
		if a.Status != SourceRecordStatePosted {
			return contractjson.At("replacesPendingExternalId", errors.New("replacesPendingExternalId is only permitted when status is posted"))
		}
		if err := validateExternalRecordID(a.ReplacesPendingExternalID, SourceRecordMaxExternalIDBytes); err != nil {
			return contractjson.At("replacesPendingExternalId", err)
		}
		if err := ValidateNoCredentialMaterial("replacesPendingExternalId", a.ReplacesPendingExternalID); err != nil {
			return err
		}
	}
	if !IsValidNormalizedBrokerageActivityKind(a.Kind) {
		return contractjson.At("kind", errors.New("kind must be buy, sell, dividend, interest, or split"))
	}
	if err := validateOtherAssetEffectiveAt(a.EffectiveDate); err != nil {
		return contractjson.At("effectiveDate", err)
	}
	if a.Symbol != "" {
		if err := ValidateNoCredentialMaterial("symbol", a.Symbol); err != nil {
			return err
		}
	}
	if a.LotID != "" {
		if err := ValidateNoCredentialMaterial("lotId", a.LotID); err != nil {
			return err
		}
	}
	if _, err := storage.ValidateRecordedAt(a.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// NormalizedAccountValuation represents one dated account or other-asset
// balance/holdings observation targeting account:<id> or other:<id>.
type NormalizedAccountValuation struct {
	ExternalRecordID string              `json:"externalRecordId"`
	TargetRef        SourceTargetRef     `json:"targetRef"`
	EffectiveDate    string              `json:"effectiveDate"`
	Balance          USD                 `json:"balance"`
	Holdings         []InvestmentHolding `json:"holdings,omitempty"`
	ObservedAt       string              `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedAccountValuation.
func (v *NormalizedAccountValuation) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ExternalRecordID string          `json:"externalRecordId"`
		TargetRef        SourceTargetRef `json:"targetRef"`
		EffectiveDate    string          `json:"effectiveDate"`
		Balance          USD             `json:"balance"`
		Holdings         json.RawMessage `json:"holdings,omitempty"`
		ObservedAt       string          `json:"observedAt"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	holdings, err := decodeStrictSlice[InvestmentHolding](wire.Holdings)
	if err != nil {
		return contractjson.At("holdings", err)
	}
	decoded := NormalizedAccountValuation{
		ExternalRecordID: wire.ExternalRecordID,
		TargetRef:        wire.TargetRef,
		EffectiveDate:    wire.EffectiveDate,
		Balance:          wire.Balance,
		Holdings:         holdings,
		ObservedAt:       wire.ObservedAt,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*v = decoded
	return nil
}

// Validate checks NormalizedAccountValuation invariants (preserving explicit $0.00).
func (v NormalizedAccountValuation) Validate() error {
	if err := validateExternalRecordID(v.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", v.ExternalRecordID); err != nil {
		return err
	}
	_, kind, _, err := parseSourceTargetRefParts(string(v.TargetRef))
	if err != nil {
		return contractjson.At("targetRef", err)
	}
	if kind != SourceTargetAccount && kind != SourceTargetOther {
		return contractjson.At("targetRef", errors.New("targetRef must be an account:<id> or other:<id> reference"))
	}
	if err := validateOtherAssetEffectiveAt(v.EffectiveDate); err != nil {
		return contractjson.At("effectiveDate", err)
	}
	if v.Balance.Cents() < 0 {
		return contractjson.At("balance", errors.New("balance must be nonnegative"))
	}
	if _, err := storage.ValidateRecordedAt(v.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// NormalizedQuote represents one dated market price observation in the global
// prices domain.
type NormalizedQuote struct {
	ExternalRecordID string    `json:"externalRecordId"`
	Symbol           string    `json:"symbol"`
	Price            UnitPrice `json:"price"`
	AsOf             string    `json:"asOf"`
	ObservedAt       string    `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedQuote.
func (q *NormalizedQuote) UnmarshalJSON(raw []byte) error {
	type wire NormalizedQuote
	if err := contractjson.Object(raw, (*wire)(q)); err != nil {
		return err
	}
	return q.Validate()
}

// Validate checks NormalizedQuote invariants.
func (q NormalizedQuote) Validate() error {
	if err := validateExternalRecordID(q.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", q.ExternalRecordID); err != nil {
		return err
	}
	if strings.TrimSpace(q.Symbol) == "" {
		return contractjson.At("symbol", errors.New("symbol must be nonblank"))
	}
	if err := ValidateNoCredentialMaterial("symbol", q.Symbol); err != nil {
		return err
	}
	if _, err := storage.ValidateRecordedAt(q.AsOf); err != nil {
		return contractjson.At("asOf", contractjson.Invalid(err))
	}
	if _, err := storage.ValidateRecordedAt(q.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// NormalizedLiabilityBalance represents one dated liability balance observation
// targeting loan:<loanId>.
type NormalizedLiabilityBalance struct {
	ExternalRecordID string          `json:"externalRecordId"`
	TargetRef        SourceTargetRef `json:"targetRef"`
	EffectiveDate    string          `json:"effectiveDate"`
	RemainingBalance USD             `json:"remainingBalance"`
	EscrowBalance    *USD            `json:"escrowBalance,omitempty"`
	ObservedAt       string          `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedLiabilityBalance.
func (l *NormalizedLiabilityBalance) UnmarshalJSON(raw []byte) error {
	type wire NormalizedLiabilityBalance
	if err := contractjson.Object(raw, (*wire)(l)); err != nil {
		return err
	}
	return l.Validate()
}

// Validate checks NormalizedLiabilityBalance invariants.
func (l NormalizedLiabilityBalance) Validate() error {
	if err := validateExternalRecordID(l.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", l.ExternalRecordID); err != nil {
		return err
	}
	_, kind, _, err := parseSourceTargetRefParts(string(l.TargetRef))
	if err != nil {
		return contractjson.At("targetRef", err)
	}
	if kind != SourceTargetLoan {
		return contractjson.At("targetRef", errors.New("targetRef must be a loan:<loanId> reference"))
	}
	if err := validateOtherAssetEffectiveAt(l.EffectiveDate); err != nil {
		return contractjson.At("effectiveDate", err)
	}
	if l.RemainingBalance.Cents() < 0 {
		return contractjson.At("remainingBalance", errors.New("remainingBalance must be nonnegative"))
	}
	if _, err := storage.ValidateRecordedAt(l.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// NormalizedPayrollObservation represents one dated payroll observation
// targeting entity:<entityId> with exact-cent deduction fields.
type NormalizedPayrollObservation struct {
	ExternalRecordID   string          `json:"externalRecordId"`
	TargetRef          SourceTargetRef `json:"targetRef"`
	EffectiveDate      string          `json:"effectiveDate"`
	Employer           string          `json:"employer"`
	GrossPay           USD             `json:"grossPay"`
	NetPay             USD             `json:"netPay"`
	FederalTaxWithheld *USD            `json:"federalTaxWithheld,omitempty"`
	StateTaxWithheld   *USD            `json:"stateTaxWithheld,omitempty"`
	SocialSecurityTax  *USD            `json:"socialSecurityTax,omitempty"`
	MedicareTax        *USD            `json:"medicareTax,omitempty"`
	PreTaxRetirement   *USD            `json:"preTaxRetirement,omitempty"`
	RothRetirement     *USD            `json:"rothRetirement,omitempty"`
	HSAContribution    *USD            `json:"hsaContribution,omitempty"`
	HealthInsurance    *USD            `json:"healthInsurance,omitempty"`
	OtherDeductions    *USD            `json:"otherDeductions,omitempty"`
	ObservedAt         string          `json:"observedAt"`
}

// UnmarshalJSON strictly decodes NormalizedPayrollObservation.
func (p *NormalizedPayrollObservation) UnmarshalJSON(raw []byte) error {
	type wire NormalizedPayrollObservation
	if err := contractjson.Object(raw, (*wire)(p)); err != nil {
		return err
	}
	return p.Validate()
}

// Validate checks NormalizedPayrollObservation structural invariants and hygiene.
func (p NormalizedPayrollObservation) Validate() error {
	if err := validateExternalRecordID(p.ExternalRecordID, SourceRecordMaxExternalIDBytes); err != nil {
		return contractjson.At("externalRecordId", err)
	}
	if err := ValidateNoCredentialMaterial("externalRecordId", p.ExternalRecordID); err != nil {
		return err
	}
	_, kind, _, err := parseSourceTargetRefParts(string(p.TargetRef))
	if err != nil {
		return contractjson.At("targetRef", err)
	}
	if kind != SourceTargetEntity {
		return contractjson.At("targetRef", errors.New("targetRef must be an entity:<entityId> reference"))
	}
	if err := validateOtherAssetEffectiveAt(p.EffectiveDate); err != nil {
		return contractjson.At("effectiveDate", err)
	}
	if _, err := normalizeBoundedSingleLine("employer", p.Employer, 160); err != nil {
		return err
	}
	if err := ValidateNoCredentialMaterial("employer", p.Employer); err != nil {
		return err
	}
	if p.GrossPay.Cents() < 0 {
		return contractjson.At("grossPay", errors.New("grossPay must be nonnegative"))
	}
	if p.NetPay.Cents() < 0 {
		return contractjson.At("netPay", errors.New("netPay must be nonnegative"))
	}
	for _, d := range []struct {
		field string
		val   *USD
	}{
		{"federalTaxWithheld", p.FederalTaxWithheld},
		{"stateTaxWithheld", p.StateTaxWithheld},
		{"socialSecurityTax", p.SocialSecurityTax},
		{"medicareTax", p.MedicareTax},
		{"preTaxRetirement", p.PreTaxRetirement},
		{"rothRetirement", p.RothRetirement},
		{"hsaContribution", p.HSAContribution},
		{"healthInsurance", p.HealthInsurance},
		{"otherDeductions", p.OtherDeductions},
	} {
		if d.val != nil && d.val.Cents() < 0 {
			return contractjson.At(d.field, fmt.Errorf("%s must be nonnegative", d.field))
		}
	}
	if _, err := storage.ValidateRecordedAt(p.ObservedAt); err != nil {
		return contractjson.At("observedAt", contractjson.Invalid(err))
	}
	return nil
}

// IngestNormalizedBatchRequest is the provider-independent normalized batch
// intake request supporting dryRun validation and atomic commit.
type IngestNormalizedBatchRequest struct {
	SourceID            string                         `json:"sourceId"`
	DryRun              bool                           `json:"dryRun,omitempty"`
	ConflictPolicy      IngestConflictPolicy           `json:"conflictPolicy,omitempty"`
	ImportedAt          string                         `json:"importedAt,omitempty"`
	EffectiveAt         string                         `json:"effectiveAt,omitempty"`
	ActorEntityID       string                         `json:"actorEntityId,omitempty"`
	SourceDocID         string                         `json:"sourceDocId,omitempty"`
	ProposalID          string                         `json:"proposalId,omitempty"`
	BankTransactions    []NormalizedBankTransaction    `json:"bankTransactions,omitempty"`
	BankBalances        []NormalizedBankBalance        `json:"bankBalances,omitempty"`
	CardStatements      []NormalizedCardStatement      `json:"cardStatements,omitempty"`
	BrokerageActivities []NormalizedBrokerageActivity  `json:"brokerageActivities,omitempty"`
	AccountValuations   []NormalizedAccountValuation   `json:"accountValuations,omitempty"`
	Quotes              []NormalizedQuote              `json:"quotes,omitempty"`
	LiabilityBalances   []NormalizedLiabilityBalance   `json:"liabilityBalances,omitempty"`
	PayrollObservations []NormalizedPayrollObservation `json:"payrollObservations,omitempty"`
	CoverageUpdate      *RecordSyncCoverageRequest     `json:"coverageUpdate,omitempty"`
}

// ItemCount returns the total number of normalized items across all 8 item slices.
func (r IngestNormalizedBatchRequest) ItemCount() int {
	return len(r.BankTransactions) +
		len(r.BankBalances) +
		len(r.CardStatements) +
		len(r.BrokerageActivities) +
		len(r.AccountValuations) +
		len(r.Quotes) +
		len(r.LiabilityBalances) +
		len(r.PayrollObservations)
}

// UnmarshalJSON strictly decodes IngestNormalizedBatchRequest.
func (r *IngestNormalizedBatchRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		SourceID            string                     `json:"sourceId"`
		DryRun              bool                       `json:"dryRun,omitempty"`
		ConflictPolicy      *IngestConflictPolicy      `json:"conflictPolicy,omitempty"`
		ImportedAt          *string                    `json:"importedAt,omitempty"`
		EffectiveAt         *string                    `json:"effectiveAt,omitempty"`
		ActorEntityID       *string                    `json:"actorEntityId,omitempty"`
		SourceDocID         *string                    `json:"sourceDocId,omitempty"`
		ProposalID          *string                    `json:"proposalId,omitempty"`
		BankTransactions    json.RawMessage            `json:"bankTransactions,omitempty"`
		BankBalances        json.RawMessage            `json:"bankBalances,omitempty"`
		CardStatements      json.RawMessage            `json:"cardStatements,omitempty"`
		BrokerageActivities json.RawMessage            `json:"brokerageActivities,omitempty"`
		AccountValuations   json.RawMessage            `json:"accountValuations,omitempty"`
		Quotes              json.RawMessage            `json:"quotes,omitempty"`
		LiabilityBalances   json.RawMessage            `json:"liabilityBalances,omitempty"`
		PayrollObservations json.RawMessage            `json:"payrollObservations,omitempty"`
		CoverageUpdate      *RecordSyncCoverageRequest `json:"coverageUpdate,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var conflictPolicy IngestConflictPolicy
	if wire.ConflictPolicy != nil {
		if strings.TrimSpace(string(*wire.ConflictPolicy)) == "" {
			return contractjson.At("conflictPolicy", errors.New("conflictPolicy must be fail_closed or authoritative_supersedes"))
		}
		conflictPolicy = *wire.ConflictPolicy
	}
	importedAt, err := decodeOtherAssetOptionalString("importedAt", wire.ImportedAt)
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
	bankTx, err := decodeStrictSlice[NormalizedBankTransaction](wire.BankTransactions)
	if err != nil {
		return contractjson.At("bankTransactions", err)
	}
	bankBal, err := decodeStrictSlice[NormalizedBankBalance](wire.BankBalances)
	if err != nil {
		return contractjson.At("bankBalances", err)
	}
	cardStmts, err := decodeStrictSlice[NormalizedCardStatement](wire.CardStatements)
	if err != nil {
		return contractjson.At("cardStatements", err)
	}
	brokActs, err := decodeStrictSlice[NormalizedBrokerageActivity](wire.BrokerageActivities)
	if err != nil {
		return contractjson.At("brokerageActivities", err)
	}
	acctVals, err := decodeStrictSlice[NormalizedAccountValuation](wire.AccountValuations)
	if err != nil {
		return contractjson.At("accountValuations", err)
	}
	quotesList, err := decodeStrictSlice[NormalizedQuote](wire.Quotes)
	if err != nil {
		return contractjson.At("quotes", err)
	}
	liabBals, err := decodeStrictSlice[NormalizedLiabilityBalance](wire.LiabilityBalances)
	if err != nil {
		return contractjson.At("liabilityBalances", err)
	}
	payrolls, err := decodeStrictSlice[NormalizedPayrollObservation](wire.PayrollObservations)
	if err != nil {
		return contractjson.At("payrollObservations", err)
	}
	decoded := IngestNormalizedBatchRequest{
		SourceID:            wire.SourceID,
		DryRun:              wire.DryRun,
		ConflictPolicy:      conflictPolicy,
		ImportedAt:          importedAt,
		EffectiveAt:         effectiveAt,
		ActorEntityID:       actorID,
		SourceDocID:         sourceDocID,
		ProposalID:          proposalID,
		BankTransactions:    bankTx,
		BankBalances:        bankBal,
		CardStatements:      cardStmts,
		BrokerageActivities: brokActs,
		AccountValuations:   acctVals,
		Quotes:              quotesList,
		LiabilityBalances:   liabBals,
		PayrollObservations: payrolls,
		CoverageUpdate:      wire.CoverageUpdate,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks IngestNormalizedBatchRequest invariants, batch size cap, and
// credential hygiene.
func (r IngestNormalizedBatchRequest) Validate() error {
	if err := ValidateDataSourceID(r.SourceID); err != nil {
		return contractjson.At("sourceId", err)
	}
	if r.ConflictPolicy != "" && !r.ConflictPolicy.IsValid() {
		return contractjson.At("conflictPolicy", errors.New("conflictPolicy must be fail_closed or authoritative_supersedes"))
	}
	if r.ImportedAt != "" {
		if _, err := storage.ValidateRecordedAt(r.ImportedAt); err != nil {
			return contractjson.At("importedAt", contractjson.Invalid(err))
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
	total := r.ItemCount()
	if total == 0 && r.CoverageUpdate == nil {
		return contractjson.Invalid(errors.New("batch must contain at least one normalized item or coverageUpdate"))
	}
	if total > IngestNormalizedBatchMaxItems {
		return contractjson.Invalid(fmt.Errorf("batch item count %d exceeds maximum of %d items", total, IngestNormalizedBatchMaxItems))
	}
	for i, item := range r.BankTransactions {
		if err := item.Validate(); err != nil {
			return contractjson.At("bankTransactions", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, item := range r.BankBalances {
		if err := item.Validate(); err != nil {
			return contractjson.At("bankBalances", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, item := range r.CardStatements {
		if err := item.Validate(); err != nil {
			return contractjson.At("cardStatements", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, item := range r.BrokerageActivities {
		if err := item.Validate(); err != nil {
			return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, item := range r.AccountValuations {
		if err := item.Validate(); err != nil {
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, item := range r.Quotes {
		if err := item.Validate(); err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, item := range r.LiabilityBalances {
		if err := item.Validate(); err != nil {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, item := range r.PayrollObservations {
		if err := item.Validate(); err != nil {
			return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
		}
	}
	if r.CoverageUpdate != nil {
		if err := r.CoverageUpdate.Validate(); err != nil {
			return contractjson.At("coverageUpdate", err)
		}
		if r.CoverageUpdate.SourceID != r.SourceID {
			return contractjson.At("coverageUpdate", contractjson.At("sourceId", fmt.Errorf("coverageUpdate.sourceId %q must match batch sourceId %q", r.CoverageUpdate.SourceID, r.SourceID)))
		}
	}
	return nil
}

// IngestItemOutcome reports the deterministic per-item outcome of an
// IngestNormalizedBatch evaluation or commit.
type IngestItemOutcome struct {
	ItemType           string                          `json:"itemType"`
	Domain             DataSourceDomain                `json:"domain"`
	TargetRef          SourceTargetRef                 `json:"targetRef,omitempty"`
	ExternalRecordID   string                          `json:"externalRecordId"`
	Status             string                          `json:"status"`
	LifecycleState     SourceRecordLifecycleState      `json:"lifecycleState,omitempty"`
	CanonicalRecordRef string                          `json:"canonicalRecordRef,omitempty"`
	SourceRecordID     string                          `json:"sourceRecordId,omitempty"`
	Conflict           *IngestItemConflict             `json:"conflict,omitempty"`
	FieldProvenance    map[string]FieldProvenanceEntry `json:"fieldProvenance,omitempty"`
}

// IngestNormalizedBatchResult is the deterministic outcome returned by
// IngestNormalizedBatch in both dryRun and commit modes.
type IngestNormalizedBatchResult struct {
	SourceID          string                           `json:"sourceId"`
	DryRun            bool                             `json:"dryRun"`
	Ready             bool                             `json:"ready"`
	Applied           bool                             `json:"applied"`
	TotalItems        int                              `json:"totalItems"`
	AppliedCount      int                              `json:"appliedCount"`
	PendingCount      int                              `json:"pendingCount"`
	PromotedCount     int                              `json:"promotedCount"`
	ExpiredCount      int                              `json:"expiredCount"`
	DuplicateCount    int                              `json:"duplicateCount"`
	CorroboratedCount int                              `json:"corroboratedCount"`
	IgnoredStaleCount int                              `json:"ignoredStaleCount"`
	ConflictCount     int                              `json:"conflictCount"`
	Items             []IngestItemOutcome              `json:"items"`
	Conflicts         []IngestItemConflict             `json:"conflicts,omitempty"`
	Coverage          *VersionedEnvelope[SyncCoverage] `json:"coverage,omitempty"`
}

// Package-internal helpers for strict decoding and validation of A1 types.

func decodeStrictDomainSlice(raw json.RawMessage) ([]DataSourceDomain, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	stringsOut, err := decodeStrictStringSlice(raw)
	if err != nil {
		return nil, err
	}
	out := make([]DataSourceDomain, len(stringsOut))
	for i, s := range stringsOut {
		out[i] = DataSourceDomain(s)
	}
	return out, nil
}

func canonicalizeDataSourceDomains(field string, domains []DataSourceDomain, allowGlobal bool) ([]DataSourceDomain, map[DataSourceDomain]struct{}, error) {
	if len(domains) == 0 {
		return nil, nil, contractjson.At(field, fmt.Errorf("%s must contain at least one domain", field))
	}
	seen := make(map[DataSourceDomain]struct{}, len(domains))
	out := make([]DataSourceDomain, 0, len(domains))
	for i, d := range domains {
		if !d.IsValid() {
			return nil, nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), errors.New("domain must be balances, transactions, holdings, tax_lots, statements, liabilities, payroll, or prices")))
		}
		if !allowGlobal && d.IsGlobal() {
			return nil, nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), fmt.Errorf("global domain %q is not permitted in per-account binding %s", d, field)))
		}
		if _, dup := seen[d]; dup {
			return nil, nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate domain %q", d)))
		}
		seen[d] = struct{}{}
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b DataSourceDomain) int {
		return cmp.Compare(string(a), string(b))
	})
	return slices.Clip(out), seen, nil
}

func validateExternalRecordID(id string, maxBytes int) error {
	if id == "" {
		return contractjson.Invalid(errors.New("must be nonempty"))
	}
	if !utf8.ValidString(id) {
		return contractjson.Invalid(errors.New("must be valid UTF-8"))
	}
	if strings.TrimSpace(id) != id {
		return contractjson.Invalid(errors.New("must not have surrounding whitespace"))
	}
	if strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return contractjson.Invalid(errors.New("must not contain control characters"))
	}
	if len(id) > maxBytes {
		return contractjson.Invalid(fmt.Errorf("must be at most %d UTF-8 bytes", maxBytes))
	}
	return nil
}

func normalizeBoundedSingleLine(field, raw string, maxBytes int) (string, error) {
	if !utf8.ValidString(raw) {
		return "", contractjson.At(field, fmt.Errorf("%s must be valid UTF-8", field))
	}
	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", contractjson.At(field, fmt.Errorf("%s must not contain control characters", field))
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", contractjson.At(field, fmt.Errorf("%s must be nonblank", field))
	}
	if len(trimmed) > maxBytes {
		return "", contractjson.At(field, fmt.Errorf("%s must be at most %d UTF-8 bytes", field, maxBytes))
	}
	return trimmed, nil
}

func validateBoundedSingleLine(field, val string, maxBytes int) error {
	if !utf8.ValidString(val) {
		return contractjson.At(field, fmt.Errorf("%s must be valid UTF-8", field))
	}
	if strings.TrimSpace(val) != val {
		return contractjson.At(field, fmt.Errorf("%s must not have surrounding whitespace", field))
	}
	if strings.IndexFunc(val, unicode.IsControl) >= 0 {
		return contractjson.At(field, fmt.Errorf("%s must not contain control characters", field))
	}
	if len(val) > maxBytes {
		return contractjson.At(field, fmt.Errorf("%s must be at most %d UTF-8 bytes", field, maxBytes))
	}
	return nil
}

func validateBoundedMultilineNote(field, val string, maxBytes int) error {
	if val == "" {
		return nil
	}
	if !utf8.ValidString(val) {
		return contractjson.At(field, fmt.Errorf("%s must be valid UTF-8", field))
	}
	if len(val) > maxBytes {
		return contractjson.At(field, fmt.Errorf("%s must be at most %d UTF-8 bytes", field, maxBytes))
	}
	for _, r := range val {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return contractjson.At(field, fmt.Errorf("%s must not contain control characters other than newline and tab", field))
		}
	}
	return ValidateNoCredentialMaterial(field, val)
}

func validateProvenanceIDWithHygiene(field, val string) error {
	if err := validateOtherAssetProvenanceID(field, val); err != nil {
		return err
	}
	return ValidateNoCredentialMaterial(field, val)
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

// cloneFieldProvenanceMap deep-clones a FieldProvenance map.
func cloneFieldProvenanceMap(m map[string]FieldProvenanceEntry) map[string]FieldProvenanceEntry {
	if len(m) == 0 {
		return nil
	}
	return maps.Clone(m)
}
