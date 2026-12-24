package planning

import (
	"cmp"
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
	// HouseholdLifeEventSchemaVersion is the current VersionedEnvelope
	// schemaVersion for HouseholdLifeEvent payloads.
	HouseholdLifeEventSchemaVersion = 1

	// HouseholdLifeEventMaxNameBytes is the maximum trimmed UTF-8 byte length
	// of HouseholdLifeEvent.Name.
	HouseholdLifeEventMaxNameBytes = 160

	// HouseholdLifeEventMaxNotesBytes is the maximum trimmed UTF-8 byte length
	// of HouseholdLifeEvent.Notes.
	HouseholdLifeEventMaxNotesBytes = 1024

	// HouseholdLifeEventMaxSurvivorFactorBps is the inclusive upper bound
	// (200.00%) for LifeEventInvestMapping.SurvivorSpendingFactorBps.
	HouseholdLifeEventMaxSurvivorFactorBps = 20000

	// HouseholdLifeEventDefaultHorizonMonths is the default composition horizon
	// (10 years) when ComposeLifeEventsRequest.HorizonMonths is omitted.
	HouseholdLifeEventDefaultHorizonMonths = 120

	// HouseholdLifeEventMaxHorizonMonths is the inclusive upper bound (60 years)
	// for ComposeLifeEventsRequest.HorizonMonths.
	HouseholdLifeEventMaxHorizonMonths = 720

	householdLifeEventCollection         = "householdlifeevent"
	householdLifeEventCurrentCollection  = "v1/householdlifeevent"
	householdLifeEventRevisionCollection = "v1/householdlifeeventrev"
)

// ValidateHouseholdLifeEventID checks that id is 1..64 ASCII bytes matching
// ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$.
func ValidateHouseholdLifeEventID(id string) error {
	if !householdGoalIDRe.MatchString(id) {
		return contractjson.Invalid(errors.New("id must match ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$"))
	}
	return nil
}

// HouseholdLifeEventKind identifies one of the 11 canonical structured
// household life-event categories.
type HouseholdLifeEventKind string

const (
	LifeEventKindBirthAdoption      HouseholdLifeEventKind = "birth_adoption"
	LifeEventKindEmploymentChange   HouseholdLifeEventKind = "employment_change"
	LifeEventKindParentalLeave      HouseholdLifeEventKind = "parental_leave"
	LifeEventKindRelocation         HouseholdLifeEventKind = "relocation"
	LifeEventKindPropertyPurchase   HouseholdLifeEventKind = "property_purchase"
	LifeEventKindPropertySale       HouseholdLifeEventKind = "property_sale"
	LifeEventKindRetirement         HouseholdLifeEventKind = "retirement"
	LifeEventKindMarriageSeparation HouseholdLifeEventKind = "marriage_separation"
	LifeEventKindInheritance        HouseholdLifeEventKind = "inheritance"
	LifeEventKindMemberDeath        HouseholdLifeEventKind = "member_death"
	LifeEventKindDisabilityLTCShock HouseholdLifeEventKind = "disability_ltc_shock"
)

// IsValid reports whether k is one of the 11 canonical HouseholdLifeEventKind values.
func (k HouseholdLifeEventKind) IsValid() bool {
	switch k {
	case LifeEventKindBirthAdoption,
		LifeEventKindEmploymentChange,
		LifeEventKindParentalLeave,
		LifeEventKindRelocation,
		LifeEventKindPropertyPurchase,
		LifeEventKindPropertySale,
		LifeEventKindRetirement,
		LifeEventKindMarriageSeparation,
		LifeEventKindInheritance,
		LifeEventKindMemberDeath,
		LifeEventKindDisabilityLTCShock:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for k.
func (k HouseholdLifeEventKind) String() string { return string(k) }

// HouseholdLifeEventStatus identifies the lifecycle state of a HouseholdLifeEvent.
type HouseholdLifeEventStatus string

const (
	LifeEventStatusPlanned      HouseholdLifeEventStatus = "planned"
	LifeEventStatusHypothetical HouseholdLifeEventStatus = "hypothetical"
	LifeEventStatusOccurred     HouseholdLifeEventStatus = "occurred"
	LifeEventStatusCanceled     HouseholdLifeEventStatus = "canceled"
)

// IsValid reports whether s is one of the 4 canonical HouseholdLifeEventStatus values.
func (s HouseholdLifeEventStatus) IsValid() bool {
	switch s {
	case LifeEventStatusPlanned,
		LifeEventStatusHypothetical,
		LifeEventStatusOccurred,
		LifeEventStatusCanceled:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for s.
func (s HouseholdLifeEventStatus) String() string { return string(s) }

// LifeEventTaxTreatment explicitly classifies how a life event's one-time tax
// impact is handled without inferring tax rules or fabricating tax amounts.
type LifeEventTaxTreatment string

const (
	LifeEventTaxNotApplicable  LifeEventTaxTreatment = "not_applicable"
	LifeEventTaxExempt         LifeEventTaxTreatment = "tax_exempt"
	LifeEventTaxOrdinaryIncome LifeEventTaxTreatment = "ordinary_income"
	LifeEventTaxCapitalGain    LifeEventTaxTreatment = "capital_gain"
	LifeEventTaxUnknown        LifeEventTaxTreatment = "unknown"
)

// IsValid reports whether t is one of the 5 canonical LifeEventTaxTreatment values.
func (t LifeEventTaxTreatment) IsValid() bool {
	switch t {
	case LifeEventTaxNotApplicable,
		LifeEventTaxExempt,
		LifeEventTaxOrdinaryIncome,
		LifeEventTaxCapitalGain,
		LifeEventTaxUnknown:
		return true
	default:
		return false
	}
}

// RequiresExplicitTaxImpact reports whether an event with treatment t requires
// a known OneTimeTaxImpact before composition can be considered complete.
func (t LifeEventTaxTreatment) RequiresExplicitTaxImpact() bool {
	switch t {
	case LifeEventTaxOrdinaryIncome, LifeEventTaxCapitalGain, LifeEventTaxUnknown:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for t.
func (t LifeEventTaxTreatment) String() string { return string(t) }

// Canonical post-event tax filing status overrides.
const (
	LifeEventFilingStatusSingle                    = "single"
	LifeEventFilingStatusMarriedJoint              = "married_joint"
	LifeEventFilingStatusMarriedSeparate           = "married_separate"
	LifeEventFilingStatusHeadOfHousehold           = "head_of_household"
	LifeEventFilingStatusQualifyingSurvivingSpouse = "qualifying_surviving_spouse"
)

// IsValidLifeEventFilingStatus reports whether s is empty or one of the 5
// canonical federal filing status tokens accepted on HouseholdLifeEvent.
func IsValidLifeEventFilingStatus(s string) bool {
	switch s {
	case "",
		LifeEventFilingStatusSingle,
		LifeEventFilingStatusMarriedJoint,
		LifeEventFilingStatusMarriedSeparate,
		LifeEventFilingStatusHeadOfHousehold,
		LifeEventFilingStatusQualifyingSurvivingSpouse:
		return true
	default:
		return false
	}
}

// LifeEventFinancialImpacts holds explicit caller-supplied signed exact-cent
// cash-flow, tax, and balance-sheet deltas for a HouseholdLifeEvent.
type LifeEventFinancialImpacts struct {
	MonthlyIncomeDelta           *Balance              `json:"monthlyIncomeDelta,omitempty"`
	MonthlyExpenseDelta          *Balance              `json:"monthlyExpenseDelta,omitempty"`
	OneTimeCashFlow              *Balance              `json:"oneTimeCashFlow,omitempty"`
	OneTimeTaxImpact             *Balance              `json:"oneTimeTaxImpact,omitempty"`
	TaxTreatment                 LifeEventTaxTreatment `json:"taxTreatment"`
	AssetValuationDelta          *Balance              `json:"assetValuationDelta,omitempty"`
	LiabilityPrincipalDelta      *Balance              `json:"liabilityPrincipalDelta,omitempty"`
	LiabilityMonthlyPaymentDelta *Balance              `json:"liabilityMonthlyPaymentDelta,omitempty"`
	TaxFilingStatusAfter         string                `json:"taxFilingStatusAfter,omitempty"`
}

// UnmarshalJSON strictly decodes and validates LifeEventFinancialImpacts.
func (imp *LifeEventFinancialImpacts) UnmarshalJSON(raw []byte) error {
	var wire struct {
		MonthlyIncomeDelta           *Balance              `json:"monthlyIncomeDelta,omitempty"`
		MonthlyExpenseDelta          *Balance              `json:"monthlyExpenseDelta,omitempty"`
		OneTimeCashFlow              *Balance              `json:"oneTimeCashFlow,omitempty"`
		OneTimeTaxImpact             *Balance              `json:"oneTimeTaxImpact,omitempty"`
		TaxTreatment                 LifeEventTaxTreatment `json:"taxTreatment"`
		AssetValuationDelta          *Balance              `json:"assetValuationDelta,omitempty"`
		LiabilityPrincipalDelta      *Balance              `json:"liabilityPrincipalDelta,omitempty"`
		LiabilityMonthlyPaymentDelta *Balance              `json:"liabilityMonthlyPaymentDelta,omitempty"`
		TaxFilingStatusAfter         *string               `json:"taxFilingStatusAfter,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	filingStatus, err := decodeOtherAssetOptionalString("taxFilingStatusAfter", wire.TaxFilingStatusAfter)
	if err != nil {
		return err
	}
	decoded := LifeEventFinancialImpacts{
		MonthlyIncomeDelta:           wire.MonthlyIncomeDelta,
		MonthlyExpenseDelta:          wire.MonthlyExpenseDelta,
		OneTimeCashFlow:              wire.OneTimeCashFlow,
		OneTimeTaxImpact:             wire.OneTimeTaxImpact,
		TaxTreatment:                 wire.TaxTreatment,
		AssetValuationDelta:          wire.AssetValuationDelta,
		LiabilityPrincipalDelta:      wire.LiabilityPrincipalDelta,
		LiabilityMonthlyPaymentDelta: wire.LiabilityMonthlyPaymentDelta,
		TaxFilingStatusAfter:         filingStatus,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*imp = canon
	return nil
}

// Validate checks LifeEventFinancialImpacts invariants without mutating imp.
func (imp LifeEventFinancialImpacts) Validate() error {
	_, err := imp.Canonical()
	return err
}

// Canonical validates imp and returns a deep-cloned copy.
func (imp LifeEventFinancialImpacts) Canonical() (LifeEventFinancialImpacts, error) {
	if !imp.TaxTreatment.IsValid() {
		return LifeEventFinancialImpacts{}, contractjson.At("taxTreatment", errors.New("taxTreatment must be not_applicable, tax_exempt, ordinary_income, capital_gain, or unknown"))
	}
	if !IsValidLifeEventFilingStatus(imp.TaxFilingStatusAfter) {
		return LifeEventFinancialImpacts{}, contractjson.At("taxFilingStatusAfter", errors.New("taxFilingStatusAfter must be single, married_joint, married_separate, head_of_household, or qualifying_surviving_spouse"))
	}
	return LifeEventFinancialImpacts{
		MonthlyIncomeDelta:           cloneLifeEventBalance(imp.MonthlyIncomeDelta),
		MonthlyExpenseDelta:          cloneLifeEventBalance(imp.MonthlyExpenseDelta),
		OneTimeCashFlow:              cloneLifeEventBalance(imp.OneTimeCashFlow),
		OneTimeTaxImpact:             cloneLifeEventBalance(imp.OneTimeTaxImpact),
		TaxTreatment:                 imp.TaxTreatment,
		AssetValuationDelta:          cloneLifeEventBalance(imp.AssetValuationDelta),
		LiabilityPrincipalDelta:      cloneLifeEventBalance(imp.LiabilityPrincipalDelta),
		LiabilityMonthlyPaymentDelta: cloneLifeEventBalance(imp.LiabilityMonthlyPaymentDelta),
		TaxFilingStatusAfter:         imp.TaxFilingStatusAfter,
	}, nil
}

// LifeEventInvestMapping supplies optional explicit hints used by
// ComposeLifeEvents to map eligible household life events into
// planning.Plan.LifeEvents without inferring earner indices or policy elections.
type LifeEventInvestMapping struct {
	EarnerIndex               *int  `json:"earnerIndex,omitempty"`
	NewAnnualSalary           *USD  `json:"newAnnualSalary,omitempty"`
	SurvivorSpendingFactorBps *int  `json:"survivorSpendingFactorBps,omitempty"`
	LifeInsuranceLumpSum      *USD  `json:"lifeInsuranceLumpSum,omitempty"`
	SSSurvivorAnnualBenefit   *USD  `json:"ssSurvivorAnnualBenefit,omitempty"`
	LTDAnnualBenefit          *USD  `json:"ltdAnnualBenefit,omitempty"`
	LTDIsTaxable              *bool `json:"ltdIsTaxable,omitempty"`
}

// UnmarshalJSON strictly decodes and validates LifeEventInvestMapping.
func (m *LifeEventInvestMapping) UnmarshalJSON(raw []byte) error {
	type wire LifeEventInvestMapping
	var decoded wire
	if err := contractjson.Object(raw, &decoded); err != nil {
		return err
	}
	canon, err := LifeEventInvestMapping(decoded).Canonical()
	if err != nil {
		return err
	}
	*m = canon
	return nil
}

// Validate checks LifeEventInvestMapping invariants without mutating m.
func (m LifeEventInvestMapping) Validate() error {
	_, err := m.Canonical()
	return err
}

// Canonical validates m and returns a deep-cloned copy.
func (m LifeEventInvestMapping) Canonical() (LifeEventInvestMapping, error) {
	if m.EarnerIndex != nil && (*m.EarnerIndex < 0 || *m.EarnerIndex > 1) {
		return LifeEventInvestMapping{}, contractjson.At("earnerIndex", errors.New("earnerIndex must be 0 or 1"))
	}
	if m.NewAnnualSalary != nil {
		if err := validateGoalNonNegativeUSD("newAnnualSalary", *m.NewAnnualSalary); err != nil {
			return LifeEventInvestMapping{}, err
		}
	}
	if m.SurvivorSpendingFactorBps != nil && (*m.SurvivorSpendingFactorBps < 0 || *m.SurvivorSpendingFactorBps > HouseholdLifeEventMaxSurvivorFactorBps) {
		return LifeEventInvestMapping{}, contractjson.At("survivorSpendingFactorBps", fmt.Errorf("survivorSpendingFactorBps must be between 0 and %d", HouseholdLifeEventMaxSurvivorFactorBps))
	}
	if m.LifeInsuranceLumpSum != nil {
		if err := validateGoalNonNegativeUSD("lifeInsuranceLumpSum", *m.LifeInsuranceLumpSum); err != nil {
			return LifeEventInvestMapping{}, err
		}
	}
	if m.SSSurvivorAnnualBenefit != nil {
		if err := validateGoalNonNegativeUSD("ssSurvivorAnnualBenefit", *m.SSSurvivorAnnualBenefit); err != nil {
			return LifeEventInvestMapping{}, err
		}
	}
	if m.LTDAnnualBenefit != nil {
		if err := validateGoalNonNegativeUSD("ltdAnnualBenefit", *m.LTDAnnualBenefit); err != nil {
			return LifeEventInvestMapping{}, err
		}
	}
	return LifeEventInvestMapping{
		EarnerIndex:               cloneLifeEventInt(m.EarnerIndex),
		NewAnnualSalary:           cloneOtherAssetUSD(m.NewAnnualSalary),
		SurvivorSpendingFactorBps: cloneLifeEventInt(m.SurvivorSpendingFactorBps),
		LifeInsuranceLumpSum:      cloneOtherAssetUSD(m.LifeInsuranceLumpSum),
		SSSurvivorAnnualBenefit:   cloneOtherAssetUSD(m.SSSurvivorAnnualBenefit),
		LTDAnnualBenefit:          cloneOtherAssetUSD(m.LTDAnnualBenefit),
		LTDIsTaxable:              cloneLifeEventBool(m.LTDIsTaxable),
	}, nil
}

// HouseholdLifeEvent is the v1 domain payload for a structured dated household
// life event persisted inside a C0 VersionedEnvelope.
type HouseholdLifeEvent struct {
	ID                string                    `json:"id"`
	Name              string                    `json:"name"`
	Kind              HouseholdLifeEventKind    `json:"kind"`
	Status            HouseholdLifeEventStatus  `json:"status"`
	EventDate         string                    `json:"eventDate"`
	EndDate           string                    `json:"endDate,omitempty"`
	AffectedEntityIDs []string                  `json:"affectedEntityIds"`
	AffectedGoalIDs   []string                  `json:"affectedGoalIds"`
	Impacts           LifeEventFinancialImpacts `json:"impacts"`
	InvestMapping     *LifeEventInvestMapping   `json:"investMapping,omitempty"`
	Notes             string                    `json:"notes,omitempty"`
}

// MarshalJSON encodes HouseholdLifeEvent as JSON, normalizing nil list fields
// (affectedEntityIds, affectedGoalIds) to empty JSON arrays ([]) so valid
// Go-constructed events round-trip through strict JSON decoding cleanly.
func (e HouseholdLifeEvent) MarshalJSON() ([]byte, error) {
	type wire HouseholdLifeEvent
	w := wire(e)
	if w.AffectedEntityIDs == nil {
		w.AffectedEntityIDs = []string{}
	}
	if w.AffectedGoalIDs == nil {
		w.AffectedGoalIDs = []string{}
	}
	return json.Marshal(w)
}

// UnmarshalJSON strictly decodes and validates a HouseholdLifeEvent JSON
// object, rejecting unknown fields, duplicate keys, nulls, blank optional
// strings, invalid enums/dates, and secret material with RFC 6901 JSON Pointer
// errors without mutating e on error.
func (e *HouseholdLifeEvent) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                string                    `json:"id"`
		Name              string                    `json:"name"`
		Kind              HouseholdLifeEventKind    `json:"kind"`
		Status            HouseholdLifeEventStatus  `json:"status"`
		EventDate         string                    `json:"eventDate"`
		EndDate           *string                   `json:"endDate,omitempty"`
		AffectedEntityIDs json.RawMessage           `json:"affectedEntityIds,omitempty"`
		AffectedGoalIDs   json.RawMessage           `json:"affectedGoalIds,omitempty"`
		Impacts           LifeEventFinancialImpacts `json:"impacts"`
		InvestMapping     *LifeEventInvestMapping   `json:"investMapping,omitempty"`
		Notes             string                    `json:"notes,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	endDate, err := decodeOtherAssetOptionalString("endDate", wire.EndDate)
	if err != nil {
		return err
	}
	affectedEntityIDs, err := decodeGoalStringSlice("affectedEntityIds", wire.AffectedEntityIDs)
	if err != nil {
		return err
	}
	affectedGoalIDs, err := decodeGoalStringSlice("affectedGoalIds", wire.AffectedGoalIDs)
	if err != nil {
		return err
	}
	decoded := HouseholdLifeEvent{
		ID:                wire.ID,
		Name:              wire.Name,
		Kind:              wire.Kind,
		Status:            wire.Status,
		EventDate:         wire.EventDate,
		EndDate:           endDate,
		AffectedEntityIDs: affectedEntityIDs,
		AffectedGoalIDs:   affectedGoalIDs,
		Impacts:           wire.Impacts,
		InvestMapping:     wire.InvestMapping,
		Notes:             wire.Notes,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*e = canon
	return nil
}

// Validate checks all HouseholdLifeEvent domain invariants and offline
// secret-scan rules without mutating e.
func (e HouseholdLifeEvent) Validate() error {
	_, err := e.Canonical()
	return err
}

// Canonical validates e and returns a cloned copy with trimmed name/notes,
// non-nil sorted unique affectedEntityIds and affectedGoalIds, and deep-cloned
// impacts and optional investMapping.
func (e HouseholdLifeEvent) Canonical() (HouseholdLifeEvent, error) {
	if err := ValidateHouseholdLifeEventID(e.ID); err != nil {
		return HouseholdLifeEvent{}, contractjson.At("id", err)
	}
	name, err := normalizeGoalName(e.Name)
	if err != nil {
		return HouseholdLifeEvent{}, contractjson.At("name", err)
	}
	if err := ValidateNoSecretMaterial("name", name); err != nil {
		return HouseholdLifeEvent{}, err
	}
	if !e.Kind.IsValid() {
		return HouseholdLifeEvent{}, contractjson.At("kind", errors.New("kind must be birth_adoption, employment_change, parental_leave, relocation, property_purchase, property_sale, retirement, marriage_separation, inheritance, member_death, or disability_ltc_shock"))
	}
	if !e.Status.IsValid() {
		return HouseholdLifeEvent{}, contractjson.At("status", errors.New("status must be planned, hypothetical, occurred, or canceled"))
	}
	if err := validateGoalCivilDate(e.EventDate); err != nil {
		return HouseholdLifeEvent{}, contractjson.At("eventDate", err)
	}
	if e.EndDate != "" {
		if err := validateGoalCivilDate(e.EndDate); err != nil {
			return HouseholdLifeEvent{}, contractjson.At("endDate", err)
		}
		if e.EndDate < e.EventDate {
			return HouseholdLifeEvent{}, contractjson.At("endDate", fmt.Errorf("endDate %s must be on or after eventDate %s", e.EndDate, e.EventDate))
		}
	}
	entityIDs, err := canonicalizeGoalEntityIDs("affectedEntityIds", e.AffectedEntityIDs)
	if err != nil {
		return HouseholdLifeEvent{}, err
	}
	goalIDs, err := canonicalizeLifeEventGoalIDs("affectedGoalIds", e.AffectedGoalIDs)
	if err != nil {
		return HouseholdLifeEvent{}, err
	}
	impacts, err := e.Impacts.Canonical()
	if err != nil {
		return HouseholdLifeEvent{}, contractjson.At("impacts", err)
	}
	var investMapping *LifeEventInvestMapping
	if e.InvestMapping != nil {
		canonMap, err := e.InvestMapping.Canonical()
		if err != nil {
			return HouseholdLifeEvent{}, contractjson.At("investMapping", err)
		}
		investMapping = &canonMap
	}
	notes, err := normalizeGoalNotes(e.Notes)
	if err != nil {
		return HouseholdLifeEvent{}, err
	}
	return HouseholdLifeEvent{
		ID:                e.ID,
		Name:              name,
		Kind:              e.Kind,
		Status:            e.Status,
		EventDate:         e.EventDate,
		EndDate:           e.EndDate,
		AffectedEntityIDs: entityIDs,
		AffectedGoalIDs:   goalIDs,
		Impacts:           impacts,
		InvestMapping:     investMapping,
		Notes:             notes,
	}, nil
}

// SaveLifeEventRequest creates (expectedRevision omitted) or replaces
// (expectedRevision set to the observed C0 revision) a versioned
// HouseholdLifeEvent.
type SaveLifeEventRequest struct {
	Payload          HouseholdLifeEvent `json:"payload"`
	EffectiveAt      string             `json:"effectiveAt"`
	ExpectedRevision Revision           `json:"expectedRevision,omitempty"`
	ActorEntityID    string             `json:"actorEntityId,omitempty"`
	SourceDocID      string             `json:"sourceDocId,omitempty"`
	ProposalID       string             `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes SaveLifeEventRequest.
func (r *SaveLifeEventRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          HouseholdLifeEvent `json:"payload"`
		EffectiveAt      string             `json:"effectiveAt"`
		ExpectedRevision *Revision          `json:"expectedRevision,omitempty"`
		ActorEntityID    *string            `json:"actorEntityId,omitempty"`
		SourceDocID      *string            `json:"sourceDocId,omitempty"`
		ProposalID       *string            `json:"proposalId,omitempty"`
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
	decoded := SaveLifeEventRequest{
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

// Validate checks SaveLifeEventRequest fields without mutating r.
func (r SaveLifeEventRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveLifeEventRequest) Canonical() (SaveLifeEventRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveLifeEventRequest{}, contractjson.At("payload", err)
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return SaveLifeEventRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveLifeEventRequest{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return SaveLifeEventRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return SaveLifeEventRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
		return SaveLifeEventRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// GetLifeEventRequest retrieves a HouseholdLifeEvent by ID, either the current
// active revision (when AsOf is omitted) or the bi-temporal revision effective
// on AsOf.
type GetLifeEventRequest struct {
	ID   string `json:"id"`
	AsOf string `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes GetLifeEventRequest.
func (r *GetLifeEventRequest) UnmarshalJSON(raw []byte) error {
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
	decoded := GetLifeEventRequest{
		ID:   wire.ID,
		AsOf: asOf,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks ID and optional AsOf on GetLifeEventRequest.
func (r GetLifeEventRequest) Validate() error {
	if err := ValidateHouseholdLifeEventID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if r.AsOf != "" {
		if err := validateOtherAssetEffectiveAt(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// ListLifeEventsRequest lists HouseholdLifeEvent envelopes optionally filtered
// by bi-temporal asOf, kind, status, entityId, goalId, and includeArchived.
type ListLifeEventsRequest struct {
	AsOf            string                   `json:"asOf,omitempty"`
	Kind            HouseholdLifeEventKind   `json:"kind,omitempty"`
	Status          HouseholdLifeEventStatus `json:"status,omitempty"`
	EntityID        string                   `json:"entityId,omitempty"`
	GoalID          string                   `json:"goalId,omitempty"`
	IncludeArchived bool                     `json:"includeArchived,omitempty"`
}

// UnmarshalJSON strictly decodes ListLifeEventsRequest.
func (r *ListLifeEventsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf            *string                   `json:"asOf,omitempty"`
		Kind            *HouseholdLifeEventKind   `json:"kind,omitempty"`
		Status          *HouseholdLifeEventStatus `json:"status,omitempty"`
		EntityID        *string                   `json:"entityId,omitempty"`
		GoalID          *string                   `json:"goalId,omitempty"`
		IncludeArchived *bool                     `json:"includeArchived,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf, err := decodeOtherAssetOptionalString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	var kind HouseholdLifeEventKind
	if wire.Kind != nil {
		if strings.TrimSpace(string(*wire.Kind)) == "" {
			return contractjson.At("kind", errors.New("kind must be nonblank when supplied"))
		}
		kind = *wire.Kind
	}
	var status HouseholdLifeEventStatus
	if wire.Status != nil {
		if strings.TrimSpace(string(*wire.Status)) == "" {
			return contractjson.At("status", errors.New("status must be nonblank when supplied"))
		}
		status = *wire.Status
	}
	entityID, err := decodeOtherAssetOptionalString("entityId", wire.EntityID)
	if err != nil {
		return err
	}
	goalID, err := decodeOtherAssetOptionalString("goalId", wire.GoalID)
	if err != nil {
		return err
	}
	includeArchived := false
	if wire.IncludeArchived != nil {
		includeArchived = *wire.IncludeArchived
	}
	decoded := ListLifeEventsRequest{
		AsOf:            asOf,
		Kind:            kind,
		Status:          status,
		EntityID:        entityID,
		GoalID:          goalID,
		IncludeArchived: includeArchived,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks optional filter fields on ListLifeEventsRequest.
func (r ListLifeEventsRequest) Validate() error {
	if r.AsOf != "" {
		if err := validateOtherAssetEffectiveAt(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	if r.Kind != "" && !r.Kind.IsValid() {
		return contractjson.At("kind", errors.New("kind must be birth_adoption, employment_change, parental_leave, relocation, property_purchase, property_sale, retirement, marriage_separation, inheritance, member_death, or disability_ltc_shock"))
	}
	if r.Status != "" && !r.Status.IsValid() {
		return contractjson.At("status", errors.New("status must be planned, hypothetical, occurred, or canceled"))
	}
	if r.EntityID != "" && !inventoryLabel(r.EntityID) {
		return contractjson.At("entityId", errors.New("entityId must be a nonempty label without surrounding whitespace or control characters"))
	}
	if r.GoalID != "" {
		if err := ValidateHouseholdGoalID(r.GoalID); err != nil {
			return contractjson.At("goalId", err)
		}
	}
	return nil
}

// ArchiveLifeEventRequest tombstones an active HouseholdLifeEvent using C0
// optimistic concurrency and optional provenance metadata.
type ArchiveLifeEventRequest struct {
	ID               string   `json:"id"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes ArchiveLifeEventRequest.
func (r *ArchiveLifeEventRequest) UnmarshalJSON(raw []byte) error {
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
	decoded := ArchiveLifeEventRequest{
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

// Validate checks ArchiveLifeEventRequest fields without mutating r.
func (r ArchiveLifeEventRequest) Validate() error {
	if err := ValidateHouseholdLifeEventID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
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

// ComposeLifeEventsRequest specifies the bi-temporal evaluation date, optional
// saved scenario overlay target, event selection, and projection horizon for
// deterministic life-event composition.
type ComposeLifeEventsRequest struct {
	AsOf            string                     `json:"asOf"`
	ScenarioID      string                     `json:"scenarioId,omitempty"`
	EventIDs        []string                   `json:"eventIds,omitempty"`
	IncludeStatuses []HouseholdLifeEventStatus `json:"includeStatuses,omitempty"`
	HorizonMonths   int                        `json:"horizonMonths,omitempty"`
}

// UnmarshalJSON strictly decodes ComposeLifeEventsRequest.
func (r *ComposeLifeEventsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf            string          `json:"asOf"`
		ScenarioID      *string         `json:"scenarioId,omitempty"`
		EventIDs        json.RawMessage `json:"eventIds,omitempty"`
		IncludeStatuses json.RawMessage `json:"includeStatuses,omitempty"`
		HorizonMonths   *int            `json:"horizonMonths,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	scenarioID, err := decodeOtherAssetOptionalString("scenarioId", wire.ScenarioID)
	if err != nil {
		return err
	}
	var eventIDs []string
	if len(wire.EventIDs) > 0 {
		eventIDs, err = decodeGoalStringSlice("eventIds", wire.EventIDs)
		if err != nil {
			return err
		}
	}
	var includeStatuses []HouseholdLifeEventStatus
	if len(wire.IncludeStatuses) > 0 {
		rawStatuses, err := decodeGoalStringSlice("includeStatuses", wire.IncludeStatuses)
		if err != nil {
			return err
		}
		includeStatuses = make([]HouseholdLifeEventStatus, len(rawStatuses))
		for i, s := range rawStatuses {
			includeStatuses[i] = HouseholdLifeEventStatus(s)
		}
	}
	horizonMonths := HouseholdLifeEventDefaultHorizonMonths
	if wire.HorizonMonths != nil {
		if *wire.HorizonMonths < 1 || *wire.HorizonMonths > HouseholdLifeEventMaxHorizonMonths {
			return contractjson.At("horizonMonths", fmt.Errorf("horizonMonths must be an integer between 1 and %d", HouseholdLifeEventMaxHorizonMonths))
		}
		horizonMonths = *wire.HorizonMonths
	}
	decoded := ComposeLifeEventsRequest{
		AsOf:            wire.AsOf,
		ScenarioID:      scenarioID,
		EventIDs:        eventIDs,
		IncludeStatuses: includeStatuses,
		HorizonMonths:   horizonMonths,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks ComposeLifeEventsRequest fields without mutating r.
func (r ComposeLifeEventsRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r, applies the default horizon when HorizonMonths == 0,
// and returns a cloned copy with sorted unique EventIDs and IncludeStatuses.
func (r ComposeLifeEventsRequest) Canonical() (ComposeLifeEventsRequest, error) {
	if err := validateGoalCivilDate(r.AsOf); err != nil {
		return ComposeLifeEventsRequest{}, contractjson.At("asOf", err)
	}
	if r.ScenarioID != "" {
		if err := validScenarioID(r.ScenarioID); err != nil {
			return ComposeLifeEventsRequest{}, contractjson.At("scenarioId", err)
		}
	}
	var eventIDs []string
	if len(r.EventIDs) > 0 {
		seen := make(map[string]struct{}, len(r.EventIDs))
		eventIDs = make([]string, 0, len(r.EventIDs))
		for i, id := range r.EventIDs {
			idx := strconv.Itoa(i)
			if err := ValidateHouseholdLifeEventID(id); err != nil {
				return ComposeLifeEventsRequest{}, contractjson.At("eventIds", contractjson.At(idx, err))
			}
			if _, dup := seen[id]; dup {
				return ComposeLifeEventsRequest{}, contractjson.At("eventIds", contractjson.At(idx, fmt.Errorf("duplicate eventId %q", id)))
			}
			seen[id] = struct{}{}
			eventIDs = append(eventIDs, id)
		}
		slices.Sort(eventIDs)
	}
	var includeStatuses []HouseholdLifeEventStatus
	if len(r.IncludeStatuses) > 0 {
		seen := make(map[HouseholdLifeEventStatus]struct{}, len(r.IncludeStatuses))
		includeStatuses = make([]HouseholdLifeEventStatus, 0, len(r.IncludeStatuses))
		for i, status := range r.IncludeStatuses {
			idx := strconv.Itoa(i)
			if !status.IsValid() {
				return ComposeLifeEventsRequest{}, contractjson.At("includeStatuses", contractjson.At(idx, errors.New("status must be planned, hypothetical, occurred, or canceled")))
			}
			if _, dup := seen[status]; dup {
				return ComposeLifeEventsRequest{}, contractjson.At("includeStatuses", contractjson.At(idx, fmt.Errorf("duplicate status %q", status)))
			}
			seen[status] = struct{}{}
			includeStatuses = append(includeStatuses, status)
		}
		slices.SortFunc(includeStatuses, cmp.Compare)
	}
	horizon := r.HorizonMonths
	if horizon == 0 {
		horizon = HouseholdLifeEventDefaultHorizonMonths
	}
	if horizon < 1 || horizon > HouseholdLifeEventMaxHorizonMonths {
		return ComposeLifeEventsRequest{}, contractjson.At("horizonMonths", fmt.Errorf("horizonMonths must be an integer between 1 and %d", HouseholdLifeEventMaxHorizonMonths))
	}
	return ComposeLifeEventsRequest{
		AsOf:            r.AsOf,
		ScenarioID:      r.ScenarioID,
		EventIDs:        eventIDs,
		IncludeStatuses: includeStatuses,
		HorizonMonths:   horizon,
	}, nil
}

// LifeEventMonthlyImpact records exact-cent aggregated cash-flow and savings
// capacity impacts for one calendar month offset relative to asOf.
type LifeEventMonthlyImpact struct {
	MonthOffset             int      `json:"monthOffset"`
	Month                   string   `json:"month"`
	IncomeDelta             USD      `json:"incomeDelta"`
	ExpenseDelta            USD      `json:"expenseDelta"`
	DebtPaymentDelta        USD      `json:"debtPaymentDelta"`
	OneTimeCashFlow         USD      `json:"oneTimeCashFlow"`
	OneTimeTaxImpact        USD      `json:"oneTimeTaxImpact"`
	NetMonthlyCapacityDelta USD      `json:"netMonthlyCapacityDelta"`
	EventIDs                []string `json:"eventIds"`
}

// UnmappedLifeEventDiagnostic explains why a selected HouseholdLifeEvent was
// applied at the household cash/goal layer or omitted from Plan.LifeEvents so
// zero events are silently dropped.
type UnmappedLifeEventDiagnostic struct {
	EventID string                 `json:"eventId"`
	Kind    HouseholdLifeEventKind `json:"kind"`
	Reason  string                 `json:"reason"`
	Message string                 `json:"message"`
}

// Canonical diagnostic reason tokens for UnmappedLifeEventDiagnostic.
const (
	LifeEventUnmappedHouseholdLayerOnly = "household_layer_only"
	LifeEventUnmappedMissingEarnerIndex = "missing_earner_index"
	LifeEventUnmappedAlreadyStarted     = "already_started"
	LifeEventUnmappedOutsideHorizon     = "outside_horizon"
)

// ComposeLifeEventsResult holds the deterministic exact-cent monthly impact
// schedule, mapped Invest Plan.LifeEvents entries, optional non-mutating
// scenario composition overlay, unmapped event diagnostics, and explicit
// missingInputs tokens.
type ComposeLifeEventsResult struct {
	AsOf                     string                        `json:"asOf"`
	HorizonMonths            int                           `json:"horizonMonths"`
	ScenarioID               string                        `json:"scenarioId,omitempty"`
	ScenarioRevision         Revision                      `json:"scenarioRevision,omitempty"`
	Completeness             string                        `json:"completeness"`
	AppliedEventIDs          []string                      `json:"appliedEventIds"`
	MonthlyImpacts           []LifeEventMonthlyImpact      `json:"monthlyImpacts"`
	InvestLifeEvents         []LifeEvent                   `json:"investLifeEvents"`
	ComposedPlan             *Plan                         `json:"composedPlan,omitempty"`
	UnmappedEventDiagnostics []UnmappedLifeEventDiagnostic `json:"unmappedEventDiagnostics"`
	MissingInputs            []string                      `json:"missingInputs"`
}

func cloneLifeEventBalance(b *Balance) *Balance {
	if b == nil {
		return nil
	}
	cp := *b
	return &cp
}

func cloneLifeEventInt(p *int) *int {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func cloneLifeEventBool(p *bool) *bool {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func canonicalizeLifeEventGoalIDs(field string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for i, id := range ids {
		idx := strconv.Itoa(i)
		if err := ValidateHouseholdGoalID(id); err != nil {
			return nil, contractjson.At(field, contractjson.At(idx, err))
		}
		if _, dup := seen[id]; dup {
			return nil, contractjson.At(field, contractjson.At(idx, fmt.Errorf("duplicate goalId %q", id)))
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}
