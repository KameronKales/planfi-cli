package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// SourceRecordSchemaVersion is the current VersionedEnvelope schemaVersion for SourceRecord payloads.
	SourceRecordSchemaVersion = 1

	sourceRecordCollection         = "v1/sourcerecord"
	sourceRecordRevisionCollection = "v1/sourcerecordrev"

	SourceRecordMaxExternalIDBytes   = 256
	SourceRecordMaxCanonicalRefBytes = 256

	// Canonical C11-compatible IngestItemConflict codes.
	IngestConflictMutatedPostedRecord      = "mutated_posted_record"
	IngestConflictAuthorityConflict        = "authority_conflict"
	IngestConflictAuthorityOverrideReq     = "authority_override_required"
	IngestConflictInvalidPendingTransition = "invalid_pending_transition"
	IngestConflictReconciliationMismatch   = "reconciliation_mismatch"
	IngestConflictDuplicateExternalIDBatch = "duplicate_external_id_in_batch"
	IngestConflictArithmeticContradiction  = "arithmetic_contradiction"
)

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

// PayrollSourceBreakdown retains itemized exact-cent payroll observation fields
// on an A1 SourceRecord (domain == "payroll") so downstream reconciliation can
// deterministically match net deposits and direct-from-payroll 401(k)/HSA flows.
type PayrollSourceBreakdown struct {
	Employer           string `json:"employer"`
	GrossPay           USD    `json:"grossPay"`
	NetPay             USD    `json:"netPay"`
	FederalTaxWithheld *USD   `json:"federalTaxWithheld,omitempty"`
	StateTaxWithheld   *USD   `json:"stateTaxWithheld,omitempty"`
	SocialSecurityTax  *USD   `json:"socialSecurityTax,omitempty"`
	MedicareTax        *USD   `json:"medicareTax,omitempty"`
	PreTaxRetirement   *USD   `json:"preTaxRetirement,omitempty"`
	RothRetirement     *USD   `json:"rothRetirement,omitempty"`
	HSAContribution    *USD   `json:"hsaContribution,omitempty"`
	HealthInsurance    *USD   `json:"healthInsurance,omitempty"`
	OtherDeductions    *USD   `json:"otherDeductions,omitempty"`
}

// UnmarshalJSON strictly decodes PayrollSourceBreakdown.
func (p *PayrollSourceBreakdown) UnmarshalJSON(raw []byte) error {
	type wire PayrollSourceBreakdown
	var decoded wire
	if err := contractjson.Object(raw, &decoded); err != nil {
		return err
	}
	canon, err := PayrollSourceBreakdown(decoded).Canonical()
	if err != nil {
		return err
	}
	*p = canon
	return nil
}

// Validate checks PayrollSourceBreakdown invariants without mutating p.
func (p PayrollSourceBreakdown) Validate() error {
	_, err := p.Canonical()
	return err
}

// Canonical validates p and returns a cloned copy with trimmed Employer.
func (p PayrollSourceBreakdown) Canonical() (PayrollSourceBreakdown, error) {
	employer, err := normalizeBoundedSingleLine("employer", p.Employer, 160)
	if err != nil {
		return PayrollSourceBreakdown{}, err
	}
	if err := ValidateNoCredentialMaterial("employer", employer); err != nil {
		return PayrollSourceBreakdown{}, err
	}
	if p.GrossPay.Cents() < 0 {
		return PayrollSourceBreakdown{}, contractjson.At("grossPay", errors.New("grossPay must be nonnegative"))
	}
	if p.NetPay.Cents() < 0 {
		return PayrollSourceBreakdown{}, contractjson.At("netPay", errors.New("netPay must be nonnegative"))
	}
	var deductionSum USD
	anyItemized := false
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
		if d.val == nil {
			continue
		}
		if d.val.Cents() < 0 {
			return PayrollSourceBreakdown{}, contractjson.At(d.field, fmt.Errorf("%s must be nonnegative", d.field))
		}
		anyItemized = true
		deductionSum, err = addMoney(deductionSum, *d.val)
		if err != nil {
			return PayrollSourceBreakdown{}, contractjson.At(d.field, err)
		}
	}
	if anyItemized {
		expectedNet, err := moneyDifference(p.GrossPay, deductionSum)
		if err != nil {
			return PayrollSourceBreakdown{}, contractjson.At("netPay", err)
		}
		if expectedNet.Cents() != p.NetPay.Cents() {
			return PayrollSourceBreakdown{}, contractjson.At("netPay", fmt.Errorf("netPay %s must equal grossPay %s minus itemized deductions %s (%s)", p.NetPay, p.GrossPay, deductionSum, expectedNet))
		}
	} else if p.NetPay.Cents() > p.GrossPay.Cents() {
		return PayrollSourceBreakdown{}, contractjson.At("netPay", fmt.Errorf("netPay %s cannot exceed grossPay %s", p.NetPay, p.GrossPay))
	}
	return PayrollSourceBreakdown{
		Employer:           employer,
		GrossPay:           p.GrossPay,
		NetPay:             p.NetPay,
		FederalTaxWithheld: cloneOtherAssetUSD(p.FederalTaxWithheld),
		StateTaxWithheld:   cloneOtherAssetUSD(p.StateTaxWithheld),
		SocialSecurityTax:  cloneOtherAssetUSD(p.SocialSecurityTax),
		MedicareTax:        cloneOtherAssetUSD(p.MedicareTax),
		PreTaxRetirement:   cloneOtherAssetUSD(p.PreTaxRetirement),
		RothRetirement:     cloneOtherAssetUSD(p.RothRetirement),
		HSAContribution:    cloneOtherAssetUSD(p.HSAContribution),
		HealthInsurance:    cloneOtherAssetUSD(p.HealthInsurance),
		OtherDeductions:    cloneOtherAssetUSD(p.OtherDeductions),
	}, nil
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
	PayrollBreakdown          *PayrollSourceBreakdown         `json:"payrollBreakdown,omitempty"`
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
		PayrollBreakdown          *PayrollSourceBreakdown    `json:"payrollBreakdown,omitempty"`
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
		PayrollBreakdown:          wire.PayrollBreakdown,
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

	var payrollBreakdownOut *PayrollSourceBreakdown
	if r.PayrollBreakdown != nil {
		if r.Domain != DataSourceDomainPayroll {
			return SourceRecord{}, contractjson.At("payrollBreakdown", fmt.Errorf("payrollBreakdown is only permitted when domain is %q", DataSourceDomainPayroll))
		}
		canonPayroll, err := r.PayrollBreakdown.Canonical()
		if err != nil {
			return SourceRecord{}, contractjson.At("payrollBreakdown", err)
		}
		if r.Amount == nil {
			return SourceRecord{}, contractjson.At("payrollBreakdown", contractjson.At("netPay", errors.New("payrollBreakdown requires SourceRecord amount to equal netPay")))
		}
		if canonPayroll.NetPay.Cents() != r.Amount.Cents() {
			return SourceRecord{}, contractjson.At("payrollBreakdown", contractjson.At("netPay", fmt.Errorf("netPay %s must equal SourceRecord amount %s", canonPayroll.NetPay, *r.Amount)))
		}
		payrollBreakdownOut = &canonPayroll
	}

	out := r
	out.TargetRef = canonRef
	out.Amount = cloneOtherAssetUSD(r.Amount)
	out.FieldProvenance = provOut
	out.PayrollBreakdown = payrollBreakdownOut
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

// cloneFieldProvenanceMap deep-clones a FieldProvenance map.
func cloneFieldProvenanceMap(m map[string]FieldProvenanceEntry) map[string]FieldProvenanceEntry {
	if len(m) == 0 {
		return nil
	}
	return maps.Clone(m)
}
