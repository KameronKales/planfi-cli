package planning

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// HouseholdMandateSchemaVersion is the current VersionedEnvelope schemaVersion
	// for HouseholdMandate payloads.
	HouseholdMandateSchemaVersion = 1

	// HouseholdMandateDefaultID is the singleton C0 record identifier for the
	// household's persisted Financial Constitution.
	HouseholdMandateDefaultID = "default"

	// HouseholdMandateMaxUSDCents is the inclusive upper bound ($1,000,000,000.00)
	// for exact-cent USD policy thresholds on HouseholdMandate.
	HouseholdMandateMaxUSDCents int64 = 100_000_000_000

	// HouseholdMandateMaxRatioBps is the inclusive upper bound (10.00x net worth)
	// for minUmbrellaCoverageRatioBps on HouseholdMandate.
	HouseholdMandateMaxRatioBps = 100000

	// HouseholdMandateMaxPriorities is the maximum number of entries in
	// HouseholdMandate.FamilyPriorities.
	HouseholdMandateMaxPriorities = 20

	// HouseholdMandateMaxPriorityBytes is the maximum UTF-8 byte length of each
	// trimmed entry in HouseholdMandate.FamilyPriorities.
	HouseholdMandateMaxPriorityBytes = 160

	householdMandateCollection         = "householdmandate"
	householdMandateCurrentCollection  = "v1/householdmandate"
	householdMandateRevisionCollection = "v1/householdmandaterev"

	householdMandateTotalAllocationBps = 10000
	householdMandateMaxAllocationCount = 6
	householdMandateMinSingleStockBps  = 1
	householdMandateMaxSingleStockBps  = 10000
	householdMandateMaxTaxPriorityLen  = 8
	householdMandateSecretScanMaxBytes = 2048
)

// Canonical TaxPriorityOrder tokens representing household tax-advantaged and
// reserve funding priorities.
const (
	TaxPriorityEmergencyCash    = "emergency_cash"
	TaxPriorityHighInterestDebt = "high_interest_debt"
	TaxPriority401kMatch        = "401k_match"
	TaxPriorityHSA              = "hsa"
	TaxPriorityRothIRA          = "roth_ira"
	TaxPriority401kMax          = "401k_max"
	TaxPriority529              = "529"
	TaxPriorityTaxableBrokerage = "taxable_brokerage"
)

// IsValidTaxPriorityToken reports whether token is one of the eight canonical
// HouseholdMandate TaxPriorityOrder tokens.
func IsValidTaxPriorityToken(token string) bool {
	switch token {
	case TaxPriorityEmergencyCash,
		TaxPriorityHighInterestDebt,
		TaxPriority401kMatch,
		TaxPriorityHSA,
		TaxPriorityRothIRA,
		TaxPriority401kMax,
		TaxPriority529,
		TaxPriorityTaxableBrokerage:
		return true
	default:
		return false
	}
}

// MandateAllocationTarget defines one target asset-class allocation and absolute
// drift tolerance band in exact integer basis points.
type MandateAllocationTarget struct {
	AssetClass string `json:"assetClass"`
	TargetBps  int    `json:"targetBps"`
	BandBps    int    `json:"bandBps"`
}

// UnmarshalJSON strictly decodes a MandateAllocationTarget JSON object,
// rejecting unknown fields, duplicate keys, missing required fields, and nulls
// with RFC 6901 JSON Pointer errors.
func (t *MandateAllocationTarget) UnmarshalJSON(raw []byte) error {
	type wire MandateAllocationTarget
	return contractjson.Object(raw, (*wire)(t))
}

// HouseholdMandate is the v1 domain payload for the household's Financial
// Constitution persisted inside a C0 VersionedEnvelope under singleton ID
// "default".
type HouseholdMandate struct {
	CashReserveFloor            USD                       `json:"cashReserveFloor"`
	CashReserveTarget           USD                       `json:"cashReserveTarget"`
	MonthlyInvestTarget         USD                       `json:"monthlyInvestTarget"`
	AllocationTargets           []MandateAllocationTarget `json:"allocationTargets"`
	MaxSingleStockBps           int                       `json:"maxSingleStockBps"`
	MinUmbrellaCoverageRatioBps int                       `json:"minUmbrellaCoverageRatioBps"`
	TaxPriorityOrder            []string                  `json:"taxPriorityOrder"`
	AlertMaterialityUSD         USD                       `json:"alertMaterialityUsd"`
	FamilyPriorities            []string                  `json:"familyPriorities"`
}

// UnmarshalJSON strictly decodes a HouseholdMandate JSON object, rejecting
// unknown fields, duplicate keys, missing required fields, and null values
// (including null slice elements) with RFC 6901 JSON Pointer errors.
func (m *HouseholdMandate) UnmarshalJSON(raw []byte) error {
	var wire struct {
		CashReserveFloor            USD               `json:"cashReserveFloor"`
		CashReserveTarget           USD               `json:"cashReserveTarget"`
		MonthlyInvestTarget         USD               `json:"monthlyInvestTarget"`
		AllocationTargets           []json.RawMessage `json:"allocationTargets"`
		MaxSingleStockBps           int               `json:"maxSingleStockBps"`
		MinUmbrellaCoverageRatioBps int               `json:"minUmbrellaCoverageRatioBps"`
		TaxPriorityOrder            json.RawMessage   `json:"taxPriorityOrder"`
		AlertMaterialityUSD         USD               `json:"alertMaterialityUsd"`
		FamilyPriorities            json.RawMessage   `json:"familyPriorities"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	targets := make([]MandateAllocationTarget, len(wire.AllocationTargets))
	for i, elem := range wire.AllocationTargets {
		idx := strconv.Itoa(i)
		if bytes.Equal(bytes.TrimSpace(elem), []byte("null")) {
			return contractjson.At("allocationTargets", contractjson.At(idx, errors.New("allocationTargets element cannot be null")))
		}
		if err := json.Unmarshal(elem, &targets[i]); err != nil {
			return contractjson.At("allocationTargets", contractjson.At(idx, err))
		}
	}
	taxOrder, err := decodeStrictStringSlice(wire.TaxPriorityOrder)
	if err != nil {
		return contractjson.At("taxPriorityOrder", err)
	}
	priorities, err := decodeStrictStringSlice(wire.FamilyPriorities)
	if err != nil {
		return contractjson.At("familyPriorities", err)
	}
	*m = HouseholdMandate{
		CashReserveFloor:            wire.CashReserveFloor,
		CashReserveTarget:           wire.CashReserveTarget,
		MonthlyInvestTarget:         wire.MonthlyInvestTarget,
		AllocationTargets:           targets,
		MaxSingleStockBps:           wire.MaxSingleStockBps,
		MinUmbrellaCoverageRatioBps: wire.MinUmbrellaCoverageRatioBps,
		TaxPriorityOrder:            taxOrder,
		AlertMaterialityUSD:         wire.AlertMaterialityUSD,
		FamilyPriorities:            priorities,
	}
	return nil
}

// Validate checks all HouseholdMandate domain invariants and offline
// secret-rejection rules without mutating m.
func (m HouseholdMandate) Validate() error {
	_, err := m.Canonical()
	return err
}

// Canonical validates m and returns a cloned copy with AllocationTargets sorted
// ascending by assetClass, caller order preserved for TaxPriorityOrder and
// trimmed FamilyPriorities, and FamilyPriorities normalized to a non-nil empty
// slice when empty so JSON serialization always emits [] rather than null.
func (m HouseholdMandate) Canonical() (HouseholdMandate, error) {
	if err := validateMandateUSD("cashReserveFloor", m.CashReserveFloor); err != nil {
		return HouseholdMandate{}, err
	}
	if err := validateMandateUSD("cashReserveTarget", m.CashReserveTarget); err != nil {
		return HouseholdMandate{}, err
	}
	if m.CashReserveTarget.Cents() < m.CashReserveFloor.Cents() {
		return HouseholdMandate{}, contractjson.At("cashReserveTarget", errors.New("cashReserveTarget must be greater than or equal to cashReserveFloor"))
	}
	if err := validateMandateUSD("monthlyInvestTarget", m.MonthlyInvestTarget); err != nil {
		return HouseholdMandate{}, err
	}

	targets, err := canonicalizeMandateAllocationTargets(m.AllocationTargets)
	if err != nil {
		return HouseholdMandate{}, err
	}

	if m.MaxSingleStockBps < householdMandateMinSingleStockBps || m.MaxSingleStockBps > householdMandateMaxSingleStockBps {
		return HouseholdMandate{}, contractjson.At("maxSingleStockBps", fmt.Errorf("maxSingleStockBps must be an integer between %d and %d", householdMandateMinSingleStockBps, householdMandateMaxSingleStockBps))
	}
	if m.MinUmbrellaCoverageRatioBps < 0 || m.MinUmbrellaCoverageRatioBps > HouseholdMandateMaxRatioBps {
		return HouseholdMandate{}, contractjson.At("minUmbrellaCoverageRatioBps", fmt.Errorf("minUmbrellaCoverageRatioBps must be an integer between 0 and %d", HouseholdMandateMaxRatioBps))
	}

	taxOrder, err := canonicalizeTaxPriorityOrder("taxPriorityOrder", m.TaxPriorityOrder)
	if err != nil {
		return HouseholdMandate{}, err
	}

	if err := validateMandateUSD("alertMaterialityUsd", m.AlertMaterialityUSD); err != nil {
		return HouseholdMandate{}, err
	}

	priorities, err := canonicalizeMandateFamilyPriorities(m.FamilyPriorities)
	if err != nil {
		return HouseholdMandate{}, err
	}

	return HouseholdMandate{
		CashReserveFloor:            m.CashReserveFloor,
		CashReserveTarget:           m.CashReserveTarget,
		MonthlyInvestTarget:         m.MonthlyInvestTarget,
		AllocationTargets:           targets,
		MaxSingleStockBps:           m.MaxSingleStockBps,
		MinUmbrellaCoverageRatioBps: m.MinUmbrellaCoverageRatioBps,
		TaxPriorityOrder:            taxOrder,
		AlertMaterialityUSD:         m.AlertMaterialityUSD,
		FamilyPriorities:            priorities,
	}, nil
}

// MandateHydrationInfo records provenance when an advisor operation hydrates
// one or more omitted policy fields from a saved HouseholdMandate.
type MandateHydrationInfo struct {
	Revision       Revision `json:"revision"`
	EffectiveAt    string   `json:"effectiveAt"`
	HydratedFields []string `json:"hydratedFields"`
}

// UnmarshalJSON strictly decodes a MandateHydrationInfo JSON object, rejecting
// unknown fields, duplicate keys, missing required fields, and nulls (including
// null slice elements) with RFC 6901 JSON Pointer errors.
func (h *MandateHydrationInfo) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Revision       Revision        `json:"revision"`
		EffectiveAt    string          `json:"effectiveAt"`
		HydratedFields json.RawMessage `json:"hydratedFields"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	fields, err := decodeStrictStringSlice(wire.HydratedFields)
	if err != nil {
		return contractjson.At("hydratedFields", err)
	}
	*h = MandateHydrationInfo{
		Revision:       wire.Revision,
		EffectiveAt:    wire.EffectiveAt,
		HydratedFields: fields,
	}
	return nil
}

// Validate checks MandateHydrationInfo fields without mutating h.
func (h MandateHydrationInfo) Validate() error {
	_, err := h.Canonical()
	return err
}

// Canonical validates h and returns a cloned copy with HydratedFields sorted
// in canonical ascending byte order.
func (h MandateHydrationInfo) Canonical() (MandateHydrationInfo, error) {
	if _, err := storage.ParseCanonicalRevision(h.Revision.String()); err != nil {
		return MandateHydrationInfo{}, contractjson.At("revision", err)
	}
	if err := validateOtherAssetEffectiveAt(h.EffectiveAt); err != nil {
		return MandateHydrationInfo{}, contractjson.At("effectiveAt", err)
	}
	if len(h.HydratedFields) == 0 {
		return MandateHydrationInfo{}, contractjson.At("hydratedFields", errors.New("hydratedFields must contain at least one field name"))
	}
	seen := make(map[string]struct{}, len(h.HydratedFields))
	out := make([]string, 0, len(h.HydratedFields))
	for i, field := range h.HydratedFields {
		idx := strconv.Itoa(i)
		if field == "" || !utf8.ValidString(field) || strings.TrimSpace(field) != field || strings.IndexFunc(field, unicode.IsControl) >= 0 {
			return MandateHydrationInfo{}, contractjson.At("hydratedFields", contractjson.At(idx, errors.New("hydratedFields entry must be a nonempty field name without surrounding whitespace or control characters")))
		}
		if _, dup := seen[field]; dup {
			return MandateHydrationInfo{}, contractjson.At("hydratedFields", contractjson.At(idx, fmt.Errorf("duplicate hydratedFields entry %q", field)))
		}
		seen[field] = struct{}{}
		out = append(out, field)
	}
	slices.Sort(out)
	return MandateHydrationInfo{
		Revision:       h.Revision,
		EffectiveAt:    h.EffectiveAt,
		HydratedFields: slices.Clip(out),
	}, nil
}

// SaveHouseholdMandateRequest creates (expectedRevision omitted) or replaces
// (expectedRevision set to the observed C0 revision) the singleton versioned
// HouseholdMandate.
type SaveHouseholdMandateRequest struct {
	Payload          HouseholdMandate `json:"payload"`
	EffectiveAt      string           `json:"effectiveAt"`
	ExpectedRevision Revision         `json:"expectedRevision,omitempty"`
	ActorEntityID    string           `json:"actorEntityId,omitempty"`
	SourceDocID      string           `json:"sourceDocId,omitempty"`
	ProposalID       string           `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes SaveHouseholdMandateRequest, rejecting unknown
// fields, duplicate keys, missing required fields, nulls, and explicit blank
// optional fields with RFC 6901 JSON Pointer errors.
func (r *SaveHouseholdMandateRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          HouseholdMandate `json:"payload"`
		EffectiveAt      string           `json:"effectiveAt"`
		ExpectedRevision *Revision        `json:"expectedRevision,omitempty"`
		ActorEntityID    *string          `json:"actorEntityId,omitempty"`
		SourceDocID      *string          `json:"sourceDocId,omitempty"`
		ProposalID       *string          `json:"proposalId,omitempty"`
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
	*r = SaveHouseholdMandateRequest{
		Payload:          wire.Payload,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: expectedRev,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks SaveHouseholdMandateRequest fields without mutating r.
func (r SaveHouseholdMandateRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveHouseholdMandateRequest) Canonical() (SaveHouseholdMandateRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveHouseholdMandateRequest{}, contractjson.At("payload", err)
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return SaveHouseholdMandateRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveHouseholdMandateRequest{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return SaveHouseholdMandateRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return SaveHouseholdMandateRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
		return SaveHouseholdMandateRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// GetHouseholdMandateRequest reads the active singleton HouseholdMandate (when
// AsOf is omitted) or resolves the mandate effective on AsOf (YYYY-MM-DD)
// bi-temporally from the C0 revision log.
type GetHouseholdMandateRequest struct {
	AsOf string `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes GetHouseholdMandateRequest, rejecting unknown
// fields, duplicate keys, nulls, and explicit blank asOf strings with RFC 6901
// JSON Pointer errors.
func (r *GetHouseholdMandateRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf *string `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf := ""
	if wire.AsOf != nil {
		if strings.TrimSpace(*wire.AsOf) == "" {
			return contractjson.At("asOf", errors.New("asOf must be a valid YYYY-MM-DD date when supplied"))
		}
		asOf = *wire.AsOf
	}
	*r = GetHouseholdMandateRequest{AsOf: asOf}
	return nil
}

// Validate checks the optional AsOf date on GetHouseholdMandateRequest.
func (r GetHouseholdMandateRequest) Validate() error {
	if r.AsOf != "" {
		if err := validateOtherAssetEffectiveAt(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// ArchiveHouseholdMandateRequest tombstones the active singleton
// HouseholdMandate using C0 optimistic concurrency and optional provenance
// metadata.
type ArchiveHouseholdMandateRequest struct {
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes ArchiveHouseholdMandateRequest, rejecting
// unknown fields, duplicate keys, missing required fields, nulls, and explicit
// blank optional fields with RFC 6901 JSON Pointer errors.
func (r *ArchiveHouseholdMandateRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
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
	*r = ArchiveHouseholdMandateRequest{
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: wire.ExpectedRevision,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks ArchiveHouseholdMandateRequest fields without mutating r.
func (r ArchiveHouseholdMandateRequest) Validate() error {
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return contractjson.At("expectedRevision", err)
	}
	if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
		return err
	}
	return nil
}

func validateMandateUSD(field string, amount USD) error {
	cents := amount.Cents()
	if cents < 0 || cents > HouseholdMandateMaxUSDCents {
		return contractjson.At(field, fmt.Errorf("%s must be between $0.00 and $1,000,000,000.00", field))
	}
	return nil
}

func canonicalizeMandateAllocationTargets(targets []MandateAllocationTarget) ([]MandateAllocationTarget, error) {
	if len(targets) == 0 {
		return nil, contractjson.At("allocationTargets", errors.New("allocationTargets must contain between 1 and 6 asset classes"))
	}
	if len(targets) > householdMandateMaxAllocationCount {
		return nil, contractjson.At("allocationTargets", fmt.Errorf("allocationTargets exceeds maximum of %d asset classes", householdMandateMaxAllocationCount))
	}
	seen := make(map[string]struct{}, len(targets))
	out := make([]MandateAllocationTarget, 0, len(targets))
	var totalBps int64
	for i, target := range targets {
		idx := strconv.Itoa(i)
		if !validAssetClass(target.AssetClass) {
			return nil, contractjson.At("allocationTargets", contractjson.At(idx, contractjson.At("assetClass", errors.New("assetClass must be us_equity, intl_equity, bonds, reit, cash, or other"))))
		}
		if _, dup := seen[target.AssetClass]; dup {
			return nil, contractjson.At("allocationTargets", contractjson.At(idx, contractjson.At("assetClass", fmt.Errorf("duplicate assetClass %q", target.AssetClass))))
		}
		seen[target.AssetClass] = struct{}{}
		if target.TargetBps < 0 || target.TargetBps > householdMandateTotalAllocationBps {
			return nil, contractjson.At("allocationTargets", contractjson.At(idx, contractjson.At("targetBps", fmt.Errorf("targetBps must be an integer between 0 and %d", householdMandateTotalAllocationBps))))
		}
		if target.BandBps < 0 || target.BandBps > householdMandateTotalAllocationBps {
			return nil, contractjson.At("allocationTargets", contractjson.At(idx, contractjson.At("bandBps", fmt.Errorf("bandBps must be an integer between 0 and %d", householdMandateTotalAllocationBps))))
		}
		next, err := checkedAdd64(totalBps, int64(target.TargetBps))
		if err != nil {
			return nil, contractjson.At("allocationTargets", err)
		}
		totalBps = next
		out = append(out, target)
	}
	if totalBps != householdMandateTotalAllocationBps {
		return nil, contractjson.At("allocationTargets", fmt.Errorf("allocationTargets targetBps must sum to exactly %d, got %d", householdMandateTotalAllocationBps, totalBps))
	}
	slices.SortFunc(out, func(a, b MandateAllocationTarget) int {
		return strings.Compare(a.AssetClass, b.AssetClass)
	})
	return slices.Clip(out), nil
}

func canonicalizeTaxPriorityOrder(field string, tokens []string) ([]string, error) {
	if len(tokens) == 0 {
		return nil, contractjson.At(field, fmt.Errorf("%s must contain between 1 and %d canonical tokens", field, householdMandateMaxTaxPriorityLen))
	}
	if len(tokens) > householdMandateMaxTaxPriorityLen {
		return nil, contractjson.At(field, fmt.Errorf("%s exceeds maximum of %d tokens", field, householdMandateMaxTaxPriorityLen))
	}
	seen := make(map[string]struct{}, len(tokens))
	out := make([]string, 0, len(tokens))
	for i, tok := range tokens {
		idx := strconv.Itoa(i)
		if !IsValidTaxPriorityToken(tok) {
			return nil, contractjson.At(field, contractjson.At(idx, errors.New("taxPriorityOrder token must be emergency_cash, high_interest_debt, 401k_match, hsa, roth_ira, 401k_max, 529, or taxable_brokerage")))
		}
		if _, dup := seen[tok]; dup {
			return nil, contractjson.At(field, contractjson.At(idx, fmt.Errorf("duplicate taxPriorityOrder token %q", tok)))
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}
	return slices.Clip(out), nil
}

func canonicalizeMandateFamilyPriorities(priorities []string) ([]string, error) {
	if len(priorities) > HouseholdMandateMaxPriorities {
		return nil, contractjson.At("familyPriorities", fmt.Errorf("familyPriorities exceeds maximum of %d entries", HouseholdMandateMaxPriorities))
	}
	if len(priorities) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]struct{}, len(priorities))
	out := make([]string, 0, len(priorities))
	for i, raw := range priorities {
		idx := strconv.Itoa(i)
		if !utf8.ValidString(raw) {
			return nil, contractjson.At("familyPriorities", contractjson.At(idx, errors.New("familyPriorities entry must be valid UTF-8")))
		}
		trimmed := strings.TrimSpace(raw)
		if len(trimmed) <= householdMandateSecretScanMaxBytes {
			if err := ValidateNoSecretMaterial("", trimmed); err != nil {
				return nil, contractjson.At("familyPriorities", contractjson.At(idx, err))
			}
		}
		if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
			return nil, contractjson.At("familyPriorities", contractjson.At(idx, errors.New("familyPriorities entry must not contain control characters")))
		}
		if len(trimmed) == 0 {
			return nil, contractjson.At("familyPriorities", contractjson.At(idx, errors.New("familyPriorities entry must be nonblank")))
		}
		if len(trimmed) > HouseholdMandateMaxPriorityBytes {
			return nil, contractjson.At("familyPriorities", contractjson.At(idx, fmt.Errorf("familyPriorities entry must be at most %d UTF-8 bytes", HouseholdMandateMaxPriorityBytes)))
		}
		if _, dup := seen[trimmed]; dup {
			return nil, contractjson.At("familyPriorities", contractjson.At(idx, errors.New("duplicate familyPriorities entry")))
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return slices.Clip(out), nil
}
