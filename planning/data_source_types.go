package planning

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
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

	dataSourceCollection         = "v1/datasource"
	dataSourceRevisionCollection = "v1/datasourcerev"

	// Authority rank bounds (1 = highest authority, 1000 = lowest authority).
	DataSourceMinAuthorityRank = 1
	DataSourceMaxAuthorityRank = 1000

	// Field byte limits for DataSource, AccountSourceBinding, SyncCoverage, and SourceRecord.
	DataSourceMaxNameBytes           = 120
	DataSourceMaxProviderLabelBytes  = 80
	DataSourceMaxNotesBytes          = 500
	AccountBindingMaxExternalIDBytes = 128
	AccountBindingMaxBankIDBytes     = 64

	// BankAccountKind canonical values for bank:* bindings.
	BankAccountKindDeposit    = "deposit"
	BankAccountKindCreditCard = "credit-card"

	// Default domain maxStaleDays thresholds when neither binding nor source specifies one.
	DefaultMaxStaleDaysDaily   = 7
	DefaultMaxStaleDaysMonthly = 31
	DefaultMaxStaleDaysBilling = 35
)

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

// IsValidBankAccountKind reports whether kind is "deposit" or "credit-card".
func IsValidBankAccountKind(kind string) bool {
	return kind == BankAccountKindDeposit || kind == BankAccountKindCreditCard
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
