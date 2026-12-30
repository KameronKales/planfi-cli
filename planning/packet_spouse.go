package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// SpousePacketSchemaVersion is the current schemaVersion for SpousePacket
	// payloads in PacketExport/v1.
	SpousePacketSchemaVersion = 1

	// SpousePacketMaxPriorityDecisions bounds the spouse executive briefing to
	// at most 3 prioritized decisions (open proposed/approved DecisionRecords
	// supplemented up to 3 items by top OpportunityBrief items).
	SpousePacketMaxPriorityDecisions = 3

	// SpousePacketMaxDeadlineHighlights bounds the inline highlight list for
	// the 30-day deadline preview while Count always reflects the full window.
	SpousePacketMaxDeadlineHighlights = 5

	// SpousePacketDeadlineWindowDays is the inclusive forward lookahead in
	// calendar days from AsOf for the spouse briefing deadlines section.
	SpousePacketDeadlineWindowDays = 30

	// SpouseMandateStatusNotConfigured is emitted when no active
	// HouseholdMandate exists as of AsOf under a scope permitted to read
	// household-mandate.
	SpouseMandateStatusNotConfigured = "not_configured"

	// SpouseMandateStatusPolicyOmitted is emitted when the active ViewScope
	// statically omits household-mandate.
	SpouseMandateStatusPolicyOmitted = "policy_omitted"

	// Canonical SpousePriorityDecision source tokens.
	SpouseDecisionSourceRecord      = "decision_record"
	SpouseDecisionSourceOpportunity = "opportunity_brief"

	spousePolicyOmittedReason = "policy-omitted"
)

// SpousePacketRequest configures a read-only single-snapshot SpousePacket
// executive briefing as of civil date AsOf under an optional ViewScope or
// composable VisibilityPolicy (mutually exclusive; defaulting to
// ViewScopeSpouse when both are omitted).
type SpousePacketRequest struct {
	AsOf                   string            `json:"asOf"`
	ViewScope              ViewScope         `json:"viewScope,omitempty"`
	VisibilityPolicy       *VisibilityPolicy `json:"visibilityPolicy,omitempty"`
	Scenario               string            `json:"scenario,omitempty"`
	FromDate               string            `json:"fromDate,omitempty"`
	RealEstateMarketValues map[string]USD    `json:"realEstateMarketValues,omitempty"`
}

// UnmarshalJSON strictly decodes a SpousePacketRequest JSON object, rejecting
// unknown fields, duplicate keys, missing required asOf, explicit null values,
// blank optional strings, invalid dates/ranges, invalid viewScope values, and
// simultaneous viewScope + visibilityPolicy with RFC 6901 JSON Pointer errors.
func (r *SpousePacketRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                   string            `json:"asOf"`
		ViewScope              *ViewScope        `json:"viewScope,omitempty"`
		VisibilityPolicy       *VisibilityPolicy `json:"visibilityPolicy,omitempty"`
		Scenario               *string           `json:"scenario,omitempty"`
		FromDate               *string           `json:"fromDate,omitempty"`
		RealEstateMarketValues json.RawMessage   `json:"realEstateMarketValues,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var scope ViewScope
	if wire.ViewScope != nil {
		scope = *wire.ViewScope
	}
	scenario, err := decodeOtherAssetOptionalString("scenario", wire.Scenario)
	if err != nil {
		return err
	}
	fromDate, err := decodeOtherAssetOptionalString("fromDate", wire.FromDate)
	if err != nil {
		return err
	}
	marketValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	decoded := SpousePacketRequest{
		AsOf:                   wire.AsOf,
		ViewScope:              scope,
		VisibilityPolicy:       wire.VisibilityPolicy,
		Scenario:               scenario,
		FromDate:               fromDate,
		RealEstateMarketValues: marketValues,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// EffectiveViewScope returns r.ViewScope, defaulting an omitted scope ("") to
// ViewScopeSpouse.
func (r SpousePacketRequest) EffectiveViewScope() ViewScope {
	if r.ViewScope == "" {
		return ViewScopeSpouse
	}
	return r.ViewScope
}

// Validate checks all SpousePacketRequest invariants without mutating r.
func (r SpousePacketRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a defensive copy with cloned maps and
// pointers.
func (r SpousePacketRequest) Canonical() (SpousePacketRequest, error) {
	if err := validateInsurancePolicyCivilDate("asOf", r.AsOf); err != nil {
		return SpousePacketRequest{}, contractjson.At("asOf", err)
	}
	policy, err := ResolveRequestVisibilityPolicy(r.ViewScope, r.VisibilityPolicy, ViewScopeSpouse)
	if err != nil {
		return SpousePacketRequest{}, err
	}
	if policy.HasEffectiveRange() && !policy.AllowsCivilDate(r.AsOf) {
		return SpousePacketRequest{}, contractjson.At("asOf", fmt.Errorf("asOf %q is outside visibilityPolicy effectiveRange", r.AsOf))
	}
	if r.Scenario != "" {
		if err := validScenarioID(r.Scenario); err != nil {
			return SpousePacketRequest{}, contractjson.At("scenario", err)
		}
	}
	if r.FromDate != "" {
		if err := validateInsurancePolicyCivilDate("fromDate", r.FromDate); err != nil {
			return SpousePacketRequest{}, contractjson.At("fromDate", err)
		}
		if r.FromDate >= r.AsOf {
			return SpousePacketRequest{}, contractjson.At("fromDate", fmt.Errorf("fromDate %s must be strictly before asOf %s", r.FromDate, r.AsOf))
		}
	}
	marketValues, err := validateRiskSlugUSDMap("realEstateMarketValues", r.RealEstateMarketValues)
	if err != nil {
		return SpousePacketRequest{}, err
	}
	return SpousePacketRequest{
		AsOf:                   r.AsOf,
		ViewScope:              r.ViewScope,
		VisibilityPolicy:       cloneVisibilityPolicyPtr(r.VisibilityPolicy),
		Scenario:               r.Scenario,
		FromDate:               r.FromDate,
		RealEstateMarketValues: marketValues,
	}, nil
}

// SpouseBalanceSheetSleeve summarizes one balance sheet sleeve in exact integer
// USD cents for SpousePacket. When PolicyOmitted is true, the active ViewScope
// omits this sleeve's financial balances so Complete is false and both Total
// and KnownTotal remain explicitly Unknown (Unavailable) rather than fabricating
// $0.00.
type SpouseBalanceSheetSleeve struct {
	PolicyOmitted bool    `json:"policyOmitted,omitempty"`
	KnownTotal    Balance `json:"knownTotal"`
	Total         Balance `json:"total"`
	AccountCount  int     `json:"accountCount"`
	MissingCount  int     `json:"missingCount"`
	Complete      bool    `json:"complete"`
}

// UnmarshalJSON strictly decodes a SpouseBalanceSheetSleeve JSON object and
// enforces its completeness and policy-omission invariants.
func (s *SpouseBalanceSheetSleeve) UnmarshalJSON(raw []byte) error {
	type wire SpouseBalanceSheetSleeve
	if err := contractjson.Object(raw, (*wire)(s)); err != nil {
		return err
	}
	return s.Validate()
}

// Validate verifies structural and completeness invariants on
// SpouseBalanceSheetSleeve.
func (s SpouseBalanceSheetSleeve) Validate() error {
	if s.AccountCount < 0 {
		return contractjson.At("accountCount", errors.New("accountCount must be nonnegative"))
	}
	if s.MissingCount < 0 || s.MissingCount > s.AccountCount {
		return contractjson.At("missingCount", errors.New("missingCount must be between 0 and accountCount"))
	}
	knownVal, hasKnown := s.KnownTotal.Value()
	totVal, hasTot := s.Total.Value()
	if s.PolicyOmitted {
		if s.Complete {
			return contractjson.At("complete", errors.New("policy-omitted sleeve must have complete=false"))
		}
		if hasTot {
			return contractjson.At("total", errors.New("policy-omitted sleeve must carry unknown total"))
		}
		if hasKnown && s.AccountCount == s.MissingCount {
			return contractjson.At("knownTotal", errors.New("policy-omitted sleeve with no visible valued items must carry unknown knownTotal"))
		}
		return nil
	}
	if !hasKnown {
		return contractjson.At("knownTotal", errors.New("visible sleeve must carry known knownTotal"))
	}
	wantComplete := s.MissingCount == 0
	if s.Complete != wantComplete {
		return contractjson.At("complete", fmt.Errorf("complete must be %t when missingCount is %d", wantComplete, s.MissingCount))
	}
	if s.Complete && (!hasTot || totVal.Cents() != knownVal.Cents()) {
		return contractjson.At("total", errors.New("complete sleeve must carry known total equal to knownTotal"))
	}
	if !s.Complete && hasTot {
		return contractjson.At("total", errors.New("incomplete sleeve must carry unknown total"))
	}
	return nil
}

func spouseSleeveFromCanonical(s MonthlyCloseBalanceSheetSleeve) SpouseBalanceSheetSleeve {
	return SpouseBalanceSheetSleeve{
		KnownTotal:   KnownBalance(s.KnownTotal),
		Total:        s.Total,
		AccountCount: s.AccountCount,
		MissingCount: s.MissingCount,
		Complete:     s.Complete,
	}
}

func policyOmittedSpouseSleeve(visibleIdentityCount int) SpouseBalanceSheetSleeve {
	return SpouseBalanceSheetSleeve{
		PolicyOmitted: true,
		AccountCount:  visibleIdentityCount,
		MissingCount:  0,
		Complete:      false,
	}
}

// SpouseBalanceSheetItem represents one visible household asset, cash source,
// or liability row in the SpousePacket balance sheet with a human-readable
// label, optional secured property linkage for loans, and explicit
// known/unknown exact-cent valuation.
type SpouseBalanceSheetItem struct {
	Sleeve            string          `json:"sleeve"`
	Source            string          `json:"source"`
	ID                string          `json:"id"`
	Label             string          `json:"label"`
	Date              string          `json:"date,omitempty"`
	SecuredPropertyID string          `json:"securedPropertyId,omitempty"`
	Native            *CurrencyAmount `json:"native,omitempty"`
	Value             Balance         `json:"value"`
	MissingReason     string          `json:"missingReason,omitempty"`
}

// UnmarshalJSON strictly decodes a SpouseBalanceSheetItem JSON object.
func (i *SpouseBalanceSheetItem) UnmarshalJSON(raw []byte) error {
	type wire SpouseBalanceSheetItem
	if err := contractjson.Object(raw, (*wire)(i)); err != nil {
		return err
	}
	if !IsValidBalanceSheetSleeve(i.Sleeve) {
		return contractjson.At("sleeve", errors.New("sleeve must be cash, investments, debt, realEstate, or otherAssets"))
	}
	if strings.TrimSpace(i.Source) == "" {
		return contractjson.At("source", errors.New("source must be nonblank"))
	}
	if strings.TrimSpace(i.ID) == "" {
		return contractjson.At("id", errors.New("id must be nonblank"))
	}
	if i.Date != "" {
		if err := validateInsurancePolicyCivilDate("date", i.Date); err != nil {
			return contractjson.At("date", err)
		}
	}
	if _, known := i.Value.Value(); known {
		if i.MissingReason != "" {
			return contractjson.At("missingReason", errors.New("missingReason must be omitted when value is known"))
		}
	} else if strings.TrimSpace(i.MissingReason) == "" {
		return contractjson.At("missingReason", errors.New("missingReason is required when value is unknown"))
	}
	return nil
}

// SpouseBalanceSheet projects the canonical householdBalanceSheetAsOfTx result
// in exact integer USD cents with scope-filtered sleeves and item rows. When
// any sleeve is PolicyOmitted under a restricted ViewScope, aggregate totals
// (KnownAssets, KnownLiabilities, KnownNetWorth, NetWorth) remain Unknown
// (Unavailable) and Complete is false so restricted balances can never be
// recovered or misrepresented as $0.00.
type SpouseBalanceSheet struct {
	AsOf                 string                   `json:"asOf"`
	Currency             string                   `json:"currency"`
	Complete             bool                     `json:"complete"`
	KnownAssets          Balance                  `json:"knownAssets"`
	KnownLiabilities     Balance                  `json:"knownLiabilities"`
	KnownNetWorth        Balance                  `json:"knownNetWorth"`
	NetWorth             Balance                  `json:"netWorth"`
	Cash                 SpouseBalanceSheetSleeve `json:"cash"`
	Investments          SpouseBalanceSheetSleeve `json:"investments"`
	Debt                 SpouseBalanceSheetSleeve `json:"debt"`
	RealEstate           SpouseBalanceSheetSleeve `json:"realEstate"`
	OtherAssets          SpouseBalanceSheetSleeve `json:"otherAssets"`
	Items                []SpouseBalanceSheetItem `json:"items"`
	MissingValuationRefs []string                 `json:"missingValuationRefs"`
}

// UnmarshalJSON strictly decodes a SpouseBalanceSheet JSON object and verifies
// sleeve and aggregate balance invariants.
func (b *SpouseBalanceSheet) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                 string                   `json:"asOf"`
		Currency             string                   `json:"currency"`
		Complete             bool                     `json:"complete"`
		KnownAssets          Balance                  `json:"knownAssets"`
		KnownLiabilities     Balance                  `json:"knownLiabilities"`
		KnownNetWorth        Balance                  `json:"knownNetWorth"`
		NetWorth             Balance                  `json:"netWorth"`
		Cash                 SpouseBalanceSheetSleeve `json:"cash"`
		Investments          SpouseBalanceSheetSleeve `json:"investments"`
		Debt                 SpouseBalanceSheetSleeve `json:"debt"`
		RealEstate           SpouseBalanceSheetSleeve `json:"realEstate"`
		OtherAssets          SpouseBalanceSheetSleeve `json:"otherAssets"`
		Items                json.RawMessage          `json:"items"`
		MissingValuationRefs json.RawMessage          `json:"missingValuationRefs"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	items, err := decodeStrictSlice[SpouseBalanceSheetItem](wire.Items)
	if err != nil {
		return contractjson.At("items", err)
	}
	missingRefs, err := decodeStrictStringSlice(wire.MissingValuationRefs)
	if err != nil {
		return contractjson.At("missingValuationRefs", err)
	}
	if items == nil {
		items = []SpouseBalanceSheetItem{}
	}
	if missingRefs == nil {
		missingRefs = []string{}
	}
	decoded := SpouseBalanceSheet{
		AsOf:                 wire.AsOf,
		Currency:             wire.Currency,
		Complete:             wire.Complete,
		KnownAssets:          wire.KnownAssets,
		KnownLiabilities:     wire.KnownLiabilities,
		KnownNetWorth:        wire.KnownNetWorth,
		NetWorth:             wire.NetWorth,
		Cash:                 wire.Cash,
		Investments:          wire.Investments,
		Debt:                 wire.Debt,
		RealEstate:           wire.RealEstate,
		OtherAssets:          wire.OtherAssets,
		Items:                items,
		MissingValuationRefs: missingRefs,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*b = decoded
	return nil
}

// Validate verifies structural and completeness invariants on
// SpouseBalanceSheet.
func (b SpouseBalanceSheet) Validate() error {
	if err := validateInsurancePolicyCivilDate("asOf", b.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	if b.Currency != "USD" {
		return contractjson.At("currency", errors.New("currency must be USD"))
	}
	anyOmitted := false
	for _, sc := range []struct {
		field  string
		sleeve SpouseBalanceSheetSleeve
	}{
		{"cash", b.Cash},
		{"investments", b.Investments},
		{"debt", b.Debt},
		{"realEstate", b.RealEstate},
		{"otherAssets", b.OtherAssets},
	} {
		if err := sc.sleeve.Validate(); err != nil {
			return contractjson.At(sc.field, err)
		}
		if sc.sleeve.PolicyOmitted {
			anyOmitted = true
		}
	}
	if anyOmitted {
		if b.Complete {
			return contractjson.At("complete", errors.New("balanceSheet with policy-omitted sleeves must have complete=false"))
		}
		if _, ok := b.NetWorth.Value(); ok {
			return contractjson.At("netWorth", errors.New("balanceSheet with policy-omitted sleeves must carry unknown netWorth"))
		}
		if _, ok := b.KnownAssets.Value(); ok {
			return contractjson.At("knownAssets", errors.New("balanceSheet with policy-omitted sleeves must carry unknown knownAssets"))
		}
		if _, ok := b.KnownLiabilities.Value(); ok {
			return contractjson.At("knownLiabilities", errors.New("balanceSheet with policy-omitted sleeves must carry unknown knownLiabilities"))
		}
		if _, ok := b.KnownNetWorth.Value(); ok {
			return contractjson.At("knownNetWorth", errors.New("balanceSheet with policy-omitted sleeves must carry unknown knownNetWorth"))
		}
		return nil
	}
	ka, kaOK := b.KnownAssets.Value()
	kl, klOK := b.KnownLiabilities.Value()
	knw, knwOK := b.KnownNetWorth.Value()
	if !kaOK || ka.Cents() < 0 {
		return contractjson.At("knownAssets", errors.New("knownAssets must be known and nonnegative"))
	}
	if !klOK || kl.Cents() < 0 {
		return contractjson.At("knownLiabilities", errors.New("knownLiabilities must be known and nonnegative"))
	}
	wantNW := new(big.Int).Sub(big.NewInt(ka.Cents()), big.NewInt(kl.Cents()))
	if !knwOK || !wantNW.IsInt64() || wantNW.Int64() != knw.Cents() {
		return contractjson.At("knownNetWorth", errors.New("knownNetWorth must equal knownAssets minus knownLiabilities"))
	}
	nw, nwOK := b.NetWorth.Value()
	if b.Complete && (!nwOK || nw.Cents() != knw.Cents()) {
		return contractjson.At("netWorth", errors.New("complete balanceSheet must carry known netWorth equal to knownNetWorth"))
	}
	if !b.Complete && nwOK {
		return contractjson.At("netWorth", errors.New("incomplete balanceSheet must carry unknown netWorth"))
	}
	return nil
}

// SpouseNetWorthBridge wraps the canonical 7-term NetWorthBridgeResult when
// all sleeves required for net-worth attribution are permitted by the active
// ViewScope, or marks the bridge explicitly policy-unavailable
// (Available=false, PolicyOmitted=true, Result=nil) under scopes that omit
// financial sleeves (estate_attorney, insurance_broker) so uncomputed monetary
// terms are never fabricated as $0.00 or reconciled.
type SpouseNetWorthBridge struct {
	Available         bool                  `json:"available"`
	PolicyOmitted     bool                  `json:"policyOmitted,omitempty"`
	UnavailableReason string                `json:"unavailableReason,omitempty"`
	FromDate          string                `json:"fromDate"`
	ToDate            string                `json:"toDate"`
	Currency          string                `json:"currency"`
	Result            *NetWorthBridgeResult `json:"result,omitempty"`
}

// UnmarshalJSON strictly decodes a SpouseNetWorthBridge JSON object and
// enforces availability and canonical NetWorthBridgeResult invariants.
func (b *SpouseNetWorthBridge) UnmarshalJSON(raw []byte) error {
	type wire SpouseNetWorthBridge
	if err := contractjson.Object(raw, (*wire)(b)); err != nil {
		return err
	}
	return b.Validate()
}

// Validate checks availability and canonical NetWorthBridgeResult invariants.
func (b SpouseNetWorthBridge) Validate() error {
	if err := validateInsurancePolicyCivilDate("fromDate", b.FromDate); err != nil {
		return contractjson.At("fromDate", err)
	}
	if err := validateInsurancePolicyCivilDate("toDate", b.ToDate); err != nil {
		return contractjson.At("toDate", err)
	}
	if b.FromDate >= b.ToDate {
		return contractjson.At("toDate", fmt.Errorf("toDate %s must be strictly after fromDate %s", b.ToDate, b.FromDate))
	}
	if b.Currency != "USD" {
		return contractjson.At("currency", errors.New("currency must be USD"))
	}
	if b.Available {
		if b.PolicyOmitted {
			return contractjson.At("policyOmitted", errors.New("policyOmitted must be false when bridge is available"))
		}
		if b.UnavailableReason != "" {
			return contractjson.At("unavailableReason", errors.New("unavailableReason must be omitted when bridge is available"))
		}
		if b.Result == nil {
			return contractjson.At("result", errors.New("result is required when bridge is available"))
		}
		if err := b.Result.Validate(); err != nil {
			return contractjson.At("result", err)
		}
		if b.Result.FromDate != b.FromDate || b.Result.ToDate != b.ToDate || b.Result.Currency != b.Currency {
			return contractjson.At("result", errors.New("result window and currency must match bridge envelope"))
		}
		return nil
	}
	if !b.PolicyOmitted {
		return contractjson.At("policyOmitted", errors.New("policyOmitted must be true when bridge is unavailable"))
	}
	if strings.TrimSpace(b.UnavailableReason) == "" {
		return contractjson.At("unavailableReason", errors.New("unavailableReason is required when bridge is unavailable"))
	}
	if b.Result != nil {
		return contractjson.At("result", errors.New("result must be omitted when bridge is unavailable"))
	}
	return nil
}

// SpouseMandateRule is a fail-closed allowlist projection of one canonical
// EvaluateMandate rule for SpousePacket. Under restricted scopes, raw
// bank-register destination IDs are never emitted in Message, SubjectRef, or
// Diagnostics.
type SpouseMandateRule struct {
	RuleID               string                        `json:"ruleId"`
	Status               string                        `json:"status"`
	Material             bool                          `json:"material"`
	ObservedUSD          Balance                       `json:"observedUsd"`
	TargetUSD            Balance                       `json:"targetUsd"`
	VarianceUSD          Balance                       `json:"varianceUsd"`
	SecondaryVarianceUSD *Balance                      `json:"secondaryVarianceUsd,omitempty"`
	ObservedBps          *int                          `json:"observedBps,omitempty"`
	TargetBps            *int                          `json:"targetBps,omitempty"`
	VarianceBps          *int                          `json:"varianceBps,omitempty"`
	SubjectRef           string                        `json:"subjectRef,omitempty"`
	Message              string                        `json:"message"`
	AllocationDetails    []MandateAllocationEvaluation `json:"allocationDetails,omitempty"`
	Diagnostics          []MandateRuleDiagnostic       `json:"diagnostics"`
}

// UnmarshalJSON strictly decodes a SpouseMandateRule JSON object.
func (r *SpouseMandateRule) UnmarshalJSON(raw []byte) error {
	var wire struct {
		RuleID               string          `json:"ruleId"`
		Status               string          `json:"status"`
		Material             bool            `json:"material"`
		ObservedUSD          Balance         `json:"observedUsd"`
		TargetUSD            Balance         `json:"targetUsd"`
		VarianceUSD          Balance         `json:"varianceUsd"`
		SecondaryVarianceUSD *Balance        `json:"secondaryVarianceUsd,omitempty"`
		ObservedBps          *int            `json:"observedBps,omitempty"`
		TargetBps            *int            `json:"targetBps,omitempty"`
		VarianceBps          *int            `json:"varianceBps,omitempty"`
		SubjectRef           string          `json:"subjectRef,omitempty"`
		Message              string          `json:"message"`
		AllocationDetails    json.RawMessage `json:"allocationDetails,omitempty"`
		Diagnostics          json.RawMessage `json:"diagnostics"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	details, err := decodeStrictObjectSlice[MandateAllocationEvaluation](wire.AllocationDetails)
	if err != nil {
		return contractjson.At("allocationDetails", err)
	}
	diagnostics, err := decodeStrictObjectSlice[MandateRuleDiagnostic](wire.Diagnostics)
	if err != nil {
		return contractjson.At("diagnostics", err)
	}
	if diagnostics == nil {
		diagnostics = []MandateRuleDiagnostic{}
	}
	*r = SpouseMandateRule{
		RuleID:               wire.RuleID,
		Status:               wire.Status,
		Material:             wire.Material,
		ObservedUSD:          wire.ObservedUSD,
		TargetUSD:            wire.TargetUSD,
		VarianceUSD:          wire.VarianceUSD,
		SecondaryVarianceUSD: wire.SecondaryVarianceUSD,
		ObservedBps:          wire.ObservedBps,
		TargetBps:            wire.TargetBps,
		VarianceBps:          wire.VarianceBps,
		SubjectRef:           wire.SubjectRef,
		Message:              wire.Message,
		AllocationDetails:    details,
		Diagnostics:          diagnostics,
	}
	return nil
}

// SpouseMandateSection summarizes EvaluateMandate 5-rule compliance status for
// the spouse executive briefing, emits Configured=false with Status
// "not_configured" when no active HouseholdMandate exists as of AsOf, or emits
// PolicyOmitted=true with Status "policy_omitted" when the active ViewScope
// omits household-mandate.
type SpouseMandateSection struct {
	Configured          bool                      `json:"configured"`
	PolicyOmitted       bool                      `json:"policyOmitted,omitempty"`
	Status              string                    `json:"status"`
	Complete            bool                      `json:"complete"`
	AsOf                string                    `json:"asOf"`
	Month               string                    `json:"month,omitempty"`
	MandateRevision     Revision                  `json:"mandateRevision,omitempty"`
	MandateEffectiveAt  string                    `json:"mandateEffectiveAt,omitempty"`
	AlertMaterialityUSD *USD                      `json:"alertMaterialityUsd,omitempty"`
	TaxPriorityOrder    []string                  `json:"taxPriorityOrder"`
	FamilyPriorities    []string                  `json:"familyPriorities"`
	Summary             *MandateComplianceSummary `json:"summary,omitempty"`
	Rules               []SpouseMandateRule       `json:"rules"`
}

// UnmarshalJSON strictly decodes a SpouseMandateSection JSON object.
func (m *SpouseMandateSection) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Configured          bool                      `json:"configured"`
		PolicyOmitted       bool                      `json:"policyOmitted,omitempty"`
		Status              string                    `json:"status"`
		Complete            bool                      `json:"complete"`
		AsOf                string                    `json:"asOf"`
		Month               string                    `json:"month,omitempty"`
		MandateRevision     Revision                  `json:"mandateRevision,omitempty"`
		MandateEffectiveAt  string                    `json:"mandateEffectiveAt,omitempty"`
		AlertMaterialityUSD *USD                      `json:"alertMaterialityUsd,omitempty"`
		TaxPriorityOrder    json.RawMessage           `json:"taxPriorityOrder"`
		FamilyPriorities    json.RawMessage           `json:"familyPriorities"`
		Summary             *MandateComplianceSummary `json:"summary,omitempty"`
		Rules               json.RawMessage           `json:"rules"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	taxPriority, err := decodeStrictStringSlice(wire.TaxPriorityOrder)
	if err != nil {
		return contractjson.At("taxPriorityOrder", err)
	}
	familyPriorities, err := decodeStrictStringSlice(wire.FamilyPriorities)
	if err != nil {
		return contractjson.At("familyPriorities", err)
	}
	rules, err := decodeStrictSlice[SpouseMandateRule](wire.Rules)
	if err != nil {
		return contractjson.At("rules", err)
	}
	if taxPriority == nil {
		taxPriority = []string{}
	}
	if familyPriorities == nil {
		familyPriorities = []string{}
	}
	if rules == nil {
		rules = []SpouseMandateRule{}
	}
	*m = SpouseMandateSection{
		Configured:          wire.Configured,
		PolicyOmitted:       wire.PolicyOmitted,
		Status:              wire.Status,
		Complete:            wire.Complete,
		AsOf:                wire.AsOf,
		Month:               wire.Month,
		MandateRevision:     wire.MandateRevision,
		MandateEffectiveAt:  wire.MandateEffectiveAt,
		AlertMaterialityUSD: wire.AlertMaterialityUSD,
		TaxPriorityOrder:    taxPriority,
		FamilyPriorities:    familyPriorities,
		Summary:             wire.Summary,
		Rules:               rules,
	}
	return nil
}

// SpousePriorityDecision represents one of the top 2-3 executive priority
// decisions surfaced from open proposed/approved DecisionRecords and
// supplemented up to 3 items by top OpportunityBrief recommendations.
type SpousePriorityDecision struct {
	Source       string   `json:"source"`
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Summary      string   `json:"summary"`
	Status       string   `json:"status,omitempty"`
	Category     string   `json:"category,omitempty"`
	PriorityTier string   `json:"priorityTier,omitempty"`
	Rationale    string   `json:"rationale,omitempty"`
	EffectiveAt  string   `json:"effectiveAt,omitempty"`
	DueDate      string   `json:"dueDate,omitempty"`
	MetricKind   string   `json:"metricKind,omitempty"`
	MetricValue  *Balance `json:"metricValue,omitempty"`
	DetailOp     string   `json:"detailOp,omitempty"`
}

// UnmarshalJSON strictly decodes a SpousePriorityDecision JSON object.
func (d *SpousePriorityDecision) UnmarshalJSON(raw []byte) error {
	type wire SpousePriorityDecision
	return contractjson.Object(raw, (*wire)(d))
}

// SpouseDeadlinesSection summarizes the 30-day forward HouseholdDeadlines
// window with exact total counts, category counts, top highlights, and explicit
// missing-input diagnostics without exposing local document URIs or raw bank
// postings.
type SpouseDeadlinesSection struct {
	From             string                  `json:"from"`
	Through          string                  `json:"through"`
	AsOf             string                  `json:"asOf"`
	Complete         bool                    `json:"complete"`
	Count            int                     `json:"count"`
	OverdueCount     int                     `json:"overdueCount"`
	CriticalCount    int                     `json:"criticalCount"`
	CountsByCategory []DeadlineCategoryCount `json:"countsByCategory"`
	Highlights       []HouseholdDeadlineItem `json:"highlights"`
	MissingInputs    []string                `json:"missingInputs"`
}

// UnmarshalJSON strictly decodes a SpouseDeadlinesSection JSON object.
func (s *SpouseDeadlinesSection) UnmarshalJSON(raw []byte) error {
	var wire struct {
		From             string          `json:"from"`
		Through          string          `json:"through"`
		AsOf             string          `json:"asOf"`
		Complete         bool            `json:"complete"`
		Count            int             `json:"count"`
		OverdueCount     int             `json:"overdueCount"`
		CriticalCount    int             `json:"criticalCount"`
		CountsByCategory json.RawMessage `json:"countsByCategory"`
		Highlights       json.RawMessage `json:"highlights"`
		MissingInputs    json.RawMessage `json:"missingInputs"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	countsByCategory, err := decodeStrictSlice[DeadlineCategoryCount](wire.CountsByCategory)
	if err != nil {
		return contractjson.At("countsByCategory", err)
	}
	highlights, err := decodeStrictSlice[HouseholdDeadlineItem](wire.Highlights)
	if err != nil {
		return contractjson.At("highlights", err)
	}
	missingInputs, err := decodeStrictStringSlice(wire.MissingInputs)
	if err != nil {
		return contractjson.At("missingInputs", err)
	}
	if countsByCategory == nil {
		countsByCategory = []DeadlineCategoryCount{}
	}
	if highlights == nil {
		highlights = []HouseholdDeadlineItem{}
	}
	if missingInputs == nil {
		missingInputs = []string{}
	}
	*s = SpouseDeadlinesSection{
		From:             wire.From,
		Through:          wire.Through,
		AsOf:             wire.AsOf,
		Complete:         wire.Complete,
		Count:            wire.Count,
		OverdueCount:     wire.OverdueCount,
		CriticalCount:    wire.CriticalCount,
		CountsByCategory: countsByCategory,
		Highlights:       highlights,
		MissingInputs:    missingInputs,
	}
	return nil
}

// SpousePacket is the deterministic read-only 1-page spouse executive briefing
// packet unifying exact-cent Household Balance Sheet, 7-term NetWorthBridge
// waterfall, EvaluateMandate 5-rule compliance status, top 2-3 priority
// decisions, and 30-day HouseholdDeadlines inside a single read-only snapshot.
type SpousePacket struct {
	SchemaVersion     int                      `json:"schemaVersion"`
	AsOf              string                   `json:"asOf"`
	Scenario          string                   `json:"scenario,omitempty"`
	ScopeMeta         ScopeProjectionMeta      `json:"scopeMeta"`
	Completeness      GraphCompleteness        `json:"completeness"`
	BalanceSheet      SpouseBalanceSheet       `json:"balanceSheet"`
	NetWorthBridge    SpouseNetWorthBridge     `json:"netWorthBridge"`
	Mandate           SpouseMandateSection     `json:"mandate"`
	PriorityDecisions []SpousePriorityDecision `json:"priorityDecisions"`
	Deadlines         SpouseDeadlinesSection   `json:"deadlines"`
}

// UnmarshalJSON strictly decodes a SpousePacket JSON object.
func (p *SpousePacket) UnmarshalJSON(raw []byte) error {
	var wire struct {
		SchemaVersion     int                    `json:"schemaVersion"`
		AsOf              string                 `json:"asOf"`
		Scenario          string                 `json:"scenario,omitempty"`
		ScopeMeta         ScopeProjectionMeta    `json:"scopeMeta"`
		Completeness      GraphCompleteness      `json:"completeness"`
		BalanceSheet      SpouseBalanceSheet     `json:"balanceSheet"`
		NetWorthBridge    SpouseNetWorthBridge   `json:"netWorthBridge"`
		Mandate           SpouseMandateSection   `json:"mandate"`
		PriorityDecisions json.RawMessage        `json:"priorityDecisions"`
		Deadlines         SpouseDeadlinesSection `json:"deadlines"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	decisions, err := decodeStrictSlice[SpousePriorityDecision](wire.PriorityDecisions)
	if err != nil {
		return contractjson.At("priorityDecisions", err)
	}
	if decisions == nil {
		decisions = []SpousePriorityDecision{}
	}
	*p = SpousePacket{
		SchemaVersion:     wire.SchemaVersion,
		AsOf:              wire.AsOf,
		Scenario:          wire.Scenario,
		ScopeMeta:         wire.ScopeMeta,
		Completeness:      wire.Completeness,
		BalanceSheet:      wire.BalanceSheet,
		NetWorthBridge:    wire.NetWorthBridge,
		Mandate:           wire.Mandate,
		PriorityDecisions: decisions,
		Deadlines:         wire.Deadlines,
	}
	return nil
}

// BuildSpousePacket constructs a deterministic, visibility-policy-enforced
// SpousePacket inside one read-only h.db.View snapshot, defaulting to
// ViewScopeSpouse when both ViewScope and VisibilityPolicy are omitted.
func (h *Household) BuildSpousePacket(
	ctx context.Context,
	req SpousePacketRequest,
) (SpousePacket, error) {
	canon, err := req.Canonical()
	if err != nil {
		return SpousePacket{}, err
	}
	policy, err := ResolveRequestVisibilityPolicy(canon.ViewScope, canon.VisibilityPolicy, ViewScopeSpouse)
	if err != nil {
		return SpousePacket{}, err
	}
	res, err := transaction(ctx, h.db.View, func(tx household.Reader) (SpousePacket, error) {
		return buildSpousePacketTxWithPolicy(ctx, tx, canon, policy)
	})
	if err != nil {
		return SpousePacket{}, SanitizeErrorForPolicy(policy, err)
	}
	return res, nil
}

// buildSpousePacketTx builds a SpousePacket inside an existing read-only
// household transaction so unified packet dispatchers can reuse one consistent
// snapshot without opening a second transaction.
func buildSpousePacketTx(
	ctx context.Context,
	tx household.Reader,
	req SpousePacketRequest,
) (SpousePacket, error) {
	if err := ctx.Err(); err != nil {
		return SpousePacket{}, err
	}
	if tx == nil {
		return SpousePacket{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return SpousePacket{}, err
	}
	policy, err := ResolveRequestVisibilityPolicy(canon.ViewScope, canon.VisibilityPolicy, ViewScopeSpouse)
	if err != nil {
		return SpousePacket{}, err
	}
	return buildSpousePacketTxWithPolicy(ctx, tx, canon, policy)
}

func buildSpousePacketTxWithPolicy(
	ctx context.Context,
	tx household.Reader,
	req SpousePacketRequest,
	policy *CompiledVisibilityPolicy,
) (SpousePacket, error) {
	if err := ctx.Err(); err != nil {
		return SpousePacket{}, err
	}
	if tx == nil {
		return SpousePacket{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	if policy == nil {
		return SpousePacket{}, contractjson.At("visibilityPolicy", errors.New("visibilityPolicy must not be nil"))
	}
	res, err := assembleSpousePacketTx(ctx, tx, req, policy)
	if err != nil {
		return SpousePacket{}, SanitizeErrorForPolicy(policy, err)
	}
	return res, nil
}

func policyAllowsSpouseCash(policy *CompiledVisibilityPolicy) bool {
	if policy == nil {
		return false
	}
	return policy.AllowsFieldGroup(VisibilityFieldBankRegister) ||
		(policy.AllowsDomain("lender-loan") && policy.AllowsFieldGroup(VisibilityFieldLoanFinancials))
}

func policyAllowsSpouseNetWorthBridge(policy *CompiledVisibilityPolicy) bool {
	if policy == nil || policy.HasAssetRefFilter() {
		return false
	}
	return policyAllowsSpouseCash(policy) &&
		policy.AllowsDomain("investment-account") &&
		policy.AllowsGraphNodeKind(GraphNodeAccount) &&
		policy.AllowsDomain("lender-loan") &&
		policy.AllowsGraphNodeKind(GraphNodeLoan) &&
		policy.AllowsFieldGroup(VisibilityFieldLoanFinancials) &&
		policy.AllowsDomain("real-estate-property") &&
		policy.AllowsGraphNodeKind(GraphNodeProperty) &&
		policy.AllowsDomain("other-asset") &&
		policy.AllowsGraphNodeKind(GraphNodeOtherAsset) &&
		policyAllowsAllOtherAssetKinds(policy)
}

func assembleSpousePacketTx(
	ctx context.Context,
	tx household.Reader,
	req SpousePacketRequest,
	policy *CompiledVisibilityPolicy,
) (SpousePacket, error) {
	scopeMeta, err := NewScopeProjectionMetaForPolicy(policy)
	if err != nil {
		return SpousePacket{}, err
	}
	if policy.HasEffectiveRange() && !policy.AllowsCivilDate(req.AsOf) {
		return SpousePacket{}, contractjson.At("asOf", fmt.Errorf("asOf %q is outside visibilityPolicy effectiveRange", req.AsOf))
	}

	// (a) Household Balance Sheet as of AsOf (never substituting purchase price).
	rawBS, err := householdBalanceSheetAsOfTx(ctx, tx, req.AsOf, req.RealEstateMarketValues)
	if err != nil {
		return SpousePacket{}, err
	}
	labels, err := loadSpouseBalanceSheetLabelsTx(ctx, tx, req.AsOf)
	if err != nil {
		return SpousePacket{}, err
	}
	balanceSheet := projectSpouseBalanceSheet(rawBS, labels, policy)

	// Derive completeness strictly from visible sleeve/item evidence so
	// restricted policies never leak the existence of excluded accounts.
	visibleCount := balanceSheet.Cash.AccountCount +
		balanceSheet.Investments.AccountCount +
		balanceSheet.Debt.AccountCount +
		balanceSheet.RealEstate.AccountCount +
		balanceSheet.OtherAssets.AccountCount
	completenessMissing := slices.Clone(balanceSheet.MissingValuationRefs)
	if visibleCount == 0 && len(completenessMissing) == 0 {
		completenessMissing = []string{"no-observed-accounts"}
	}
	if completenessMissing == nil {
		completenessMissing = []string{}
	}
	completeness := GraphCompleteness{
		Complete:      balanceSheet.Complete && len(completenessMissing) == 0,
		MissingInputs: completenessMissing,
	}

	// (b) NetWorthBridge 7-term waterfall (or explicit policy-unavailable
	// envelope when the active policy omits financial sleeves, subsets asset
	// refs, or excludes bridge dates via effectiveRange).
	bridgeReq, err := resolveSpouseBridgeRequestTx(tx, req, policy)
	if err != nil {
		return SpousePacket{}, err
	}
	bridgeFromDate := bridgeReq.FromDate
	bridgeToDate := bridgeReq.ToDate
	if bridgeReq.FromCloseMonth != "" {
		_, monthEnd, mErr := monthlyCloseMonthBounds(bridgeReq.FromCloseMonth)
		if mErr != nil {
			return SpousePacket{}, mErr
		}
		bridgeFromDate = monthEnd
	}
	if bridgeReq.ToCloseMonth != "" {
		_, monthEnd, mErr := monthlyCloseMonthBounds(bridgeReq.ToCloseMonth)
		if mErr != nil {
			return SpousePacket{}, mErr
		}
		bridgeToDate = monthEnd
	}
	bridgeAllowed := policyAllowsSpouseNetWorthBridge(policy)
	if bridgeAllowed && policy.HasEffectiveRange() {
		if !policy.AllowsCivilDate(bridgeFromDate) || !policy.AllowsCivilDate(bridgeToDate) {
			bridgeAllowed = false
		}
	}
	var bridge SpouseNetWorthBridge
	if !bridgeAllowed {
		reason := "net worth bridge is omitted under custom visibility policy"
		if preset, ok := policy.PresetScope(); ok {
			reason = fmt.Sprintf("net worth bridge is omitted under %s scope policy", preset)
		}
		bridge = SpouseNetWorthBridge{
			Available:         false,
			PolicyOmitted:     true,
			UnavailableReason: reason,
			FromDate:          bridgeFromDate,
			ToDate:            bridgeToDate,
			Currency:          "USD",
		}
	} else {
		rawBridge, err := netWorthBridgeTx(ctx, tx, bridgeReq)
		if err != nil {
			return SpousePacket{}, err
		}
		sanitized := sanitizeBridgeForPolicy(rawBridge, policy)
		bridge = SpouseNetWorthBridge{
			Available: true,
			FromDate:  sanitized.FromDate,
			ToDate:    sanitized.ToDate,
			Currency:  sanitized.Currency,
			Result:    &sanitized,
		}
	}

	// (c) EvaluateMandate 5-rule compliance status (or explicit not_configured
	// / policy_omitted state).
	mandate, err := buildSpouseMandateSectionTx(ctx, tx, req, policy)
	if err != nil {
		return SpousePacket{}, err
	}

	// (d) Top 2-3 Priority Decisions (open proposed/approved DecisionRecords
	// supplemented up to 3 items by top OpportunityBrief recommendations).
	decisions, err := buildSpousePriorityDecisionsTx(ctx, tx, req, policy)
	if err != nil {
		return SpousePacket{}, err
	}

	// (e) 30-day HouseholdDeadlines count and highlights.
	deadlines, err := buildSpouseDeadlinesSectionTx(ctx, tx, req, policy)
	if err != nil {
		return SpousePacket{}, err
	}

	return SpousePacket{
		SchemaVersion:     SpousePacketSchemaVersion,
		AsOf:              req.AsOf,
		Scenario:          req.Scenario,
		ScopeMeta:         scopeMeta,
		Completeness:      completeness,
		BalanceSheet:      balanceSheet,
		NetWorthBridge:    bridge,
		Mandate:           mandate,
		PriorityDecisions: decisions,
		Deadlines:         deadlines,
	}, nil
}

type spouseBalanceSheetLabels struct {
	investNames     map[string]string
	propertyNames   map[string]string
	otherNames      map[string]string
	otherKinds      map[string]OtherAssetKind
	loanPropertyIDs map[string]string
}

func loadSpouseBalanceSheetLabelsTx(
	ctx context.Context,
	tx household.Reader,
	asOf string,
) (spouseBalanceSheetLabels, error) {
	if err := ctx.Err(); err != nil {
		return spouseBalanceSheetLabels{}, err
	}
	out := spouseBalanceSheetLabels{
		investNames:     make(map[string]string),
		propertyNames:   make(map[string]string),
		otherNames:      make(map[string]string),
		otherKinds:      make(map[string]OtherAssetKind),
		loanPropertyIDs: make(map[string]string),
	}

	// Resolve each investment account name strictly from the same as-of
	// valuation detail used by householdBalanceSheetAsOfTx so post-asOf
	// renames never leak backward into historical packets.
	if err := scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
		history, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}
		if d, ok := valuationAsOf(history, asOf); ok {
			if !d.Account.Archived && d.Account.Name != "" {
				out.investNames[d.Account.ID] = d.Account.Name
			}
			return nil
		}
		if !current.Account.Archived && current.Account.AsOf == "" && current.Account.Name != "" {
			out.investNames[current.Account.ID] = current.Account.Name
		}
		return nil
	}); err != nil {
		return out, err
	}

	sq := storage.AsOfQuery{EffectiveDate: asOf}
	propRecords, err := realEstatePropertiesAsOfTx(tx, sq, nil, RealEstatePropertyFilter{IncludeArchived: true})
	if err != nil {
		return out, err
	}
	for _, rec := range propRecords {
		if rec.Property.Name != "" {
			out.propertyNames[rec.Property.ID] = rec.Property.Name
		}
		if !rec.Property.Archived && rec.Property.PurchaseDate <= asOf && rec.Property.LenderLoanID != "" {
			out.loanPropertyIDs[rec.Property.LenderLoanID] = rec.Property.ID
		}
	}

	budgetPlan, err := budget.Records(ctx, tx)
	if err != nil {
		return out, err
	}
	for _, loan := range budgetPlan.LenderLoans {
		if loan.Date > asOf {
			continue
		}
		if loan.PropertyID != "" {
			out.loanPropertyIDs[loan.ID] = loan.PropertyID
		}
	}

	otherRecords, err := ScanAsOf[OtherAsset](
		tx,
		otherAssetRevisionCollection,
		nil,
		AsOfQuery{EffectiveDate: asOf},
		OtherAssetSchemaVersion,
		nil,
	)
	if err != nil {
		return out, err
	}
	for _, rec := range otherRecords {
		if rec.Envelope.Payload.Name != "" {
			out.otherNames[rec.Envelope.Payload.ID] = rec.Envelope.Payload.Name
		}
		out.otherKinds[rec.Envelope.Payload.ID] = rec.Envelope.Payload.Kind
	}

	return out, nil
}

func buildSpouseSleeve(allowed, subsetted bool, knownCents int64, count, missing int) SpouseBalanceSheetSleeve {
	if !allowed {
		return policyOmittedSpouseSleeve(count)
	}
	if subsetted {
		s := SpouseBalanceSheetSleeve{
			PolicyOmitted: true,
			AccountCount:  count,
			MissingCount:  missing,
			Complete:      false,
		}
		if count > missing {
			s.KnownTotal = KnownBalance(USDFromCents(knownCents))
		}
		return s
	}
	knownUSD := USDFromCents(knownCents)
	s := SpouseBalanceSheetSleeve{
		KnownTotal:   KnownBalance(knownUSD),
		AccountCount: count,
		MissingCount: missing,
		Complete:     missing == 0,
	}
	if s.Complete {
		s.Total = KnownBalance(knownUSD)
	}
	return s
}

func cloneBalanceSheetItem(acct MonthlyCloseBalanceSheetAccount, labels spouseBalanceSheetLabels) SpouseBalanceSheetItem {
	var nativeCopy *CurrencyAmount
	if acct.Native != nil {
		cp := *acct.Native
		nativeCopy = &cp
	}
	item := SpouseBalanceSheetItem{
		Sleeve:        acct.Sleeve,
		Source:        acct.Source,
		ID:            acct.ID,
		Label:         spouseBalanceSheetItemLabel(acct, labels),
		Date:          acct.Date,
		Native:        nativeCopy,
		Value:         acct.Value,
		MissingReason: acct.MissingReason,
	}
	if acct.Source == "lender-loan" {
		item.SecuredPropertyID = labels.loanPropertyIDs[acct.ID]
	}
	return item
}

func projectSpouseBalanceSheet(
	bs MonthlyCloseBalanceSheet,
	labels spouseBalanceSheetLabels,
	policy *CompiledVisibilityPolicy,
) SpouseBalanceSheet {
	allowCash := policyAllowsSpouseCash(policy)
	allowBankRegister := policy.AllowsFieldGroup(VisibilityFieldBankRegister)
	allowInvestments := policy.AllowsDomain("investment-account") && policy.AllowsGraphNodeKind(GraphNodeAccount)
	allowLoanNode := policy.AllowsDomain("lender-loan") && policy.AllowsGraphNodeKind(GraphNodeLoan)
	allowLoanFinancials := allowLoanNode && policy.AllowsFieldGroup(VisibilityFieldLoanFinancials)
	allowRealEstate := policy.AllowsDomain("real-estate-property") && policy.AllowsGraphNodeKind(GraphNodeProperty)
	allowOtherAssets := policy.AllowsDomain("other-asset") && policy.AllowsGraphNodeKind(GraphNodeOtherAsset)
	allOtherKinds := policyAllowsAllOtherAssetKinds(policy)
	hasAssetFilter := policy.HasAssetRefFilter()
	hasAllowRefs := policy.HasAllowAssetRefs()
	preset, isPreset := policy.PresetScope()

	// Fast path when all 5 sleeves are fully permitted without asset-ref or
	// other-asset kind subsetting (preserves bit-for-bit parity for full,
	// spouse, executor, and cpa presets).
	if allowCash && allowInvestments && allowLoanFinancials && allowRealEstate && allowOtherAssets && allOtherKinds && !hasAssetFilter {
		items := make([]SpouseBalanceSheetItem, 0, len(bs.Accounts))
		for _, acct := range bs.Accounts {
			if acct.Source == "bank-register" && !allowBankRegister {
				continue
			}
			items = append(items, cloneBalanceSheetItem(acct, labels))
		}
		missingRefs := sanitizeMissingRefsForPolicy(bs.MissingValuationRefs, policy)
		return SpouseBalanceSheet{
			AsOf:                 bs.AsOf,
			Currency:             bs.Currency,
			Complete:             bs.Complete,
			KnownAssets:          KnownBalance(bs.KnownAssets),
			KnownLiabilities:     KnownBalance(bs.KnownLiabilities),
			KnownNetWorth:        KnownBalance(bs.KnownNetWorth),
			NetWorth:             bs.NetWorth,
			Cash:                 spouseSleeveFromCanonical(bs.Cash),
			Investments:          spouseSleeveFromCanonical(bs.Investments),
			Debt:                 spouseSleeveFromCanonical(bs.Debt),
			RealEstate:           spouseSleeveFromCanonical(bs.RealEstate),
			OtherAssets:          spouseSleeveFromCanonical(bs.OtherAssets),
			Items:                items,
			MissingValuationRefs: missingRefs,
		}
	}

	// Restricted or subsetted projection (Case F-1 anti-inference):
	// Any domain omission or asset-ref subsetting keeps top-level aggregates
	// (KnownAssets, KnownLiabilities, KnownNetWorth, NetWorth) Unknown and
	// Complete=false so hidden balances can never be recovered by subtraction
	// or fabricated as $0.00.
	loanVisible := func(loanID string) bool {
		if !allowLoanNode {
			return false
		}
		if !hasAssetFilter {
			return true
		}
		propID := labels.loanPropertyIDs[loanID]
		if propID == "" {
			return !hasAllowRefs
		}
		if !allowRealEstate {
			return false
		}
		propRef, err := FormatAssetRef(AssetRefProperty, propID)
		if err != nil {
			return false
		}
		return policy.AllowsAssetRef(propRef)
	}

	cashAllowed := allowCash && !hasAllowRefs
	cashCanonical := cashAllowed && !hasAssetFilter && allowLoanFinancials

	items := make([]SpouseBalanceSheetItem, 0, len(bs.Accounts))
	visibleInvestIDs := make(map[string]bool)
	visibleLoanIDs := make(map[string]bool)
	visibleEscrowIDs := make(map[string]bool)
	visiblePropIDs := make(map[string]bool)
	visibleOtherIDs := make(map[string]bool)

	var (
		cashKnownCents  int64
		cashCount       int
		cashMissing     int
		invKnownCents   int64
		invCount        int
		invMissing      int
		loanKnownCents  int64
		loanCount       int
		loanMissing     int
		reKnownCents    int64
		reCount         int
		reMissing       int
		otherKnownCents int64
		otherCount      int
		otherMissing    int
	)

	for _, acct := range bs.Accounts {
		switch acct.Source {
		case "invest":
			if !allowInvestments {
				continue
			}
			if hasAssetFilter {
				ref, err := FormatAssetRef(AssetRefAccount, acct.ID)
				if err != nil || !policy.AllowsAssetRef(ref) {
					continue
				}
			}
			visibleInvestIDs[acct.ID] = true
			invCount++
			if v, ok := acct.Value.Value(); ok {
				invKnownCents += v.Cents()
			} else {
				invMissing++
			}
			items = append(items, cloneBalanceSheetItem(acct, labels))

		case "lender-loan":
			if !loanVisible(acct.ID) {
				continue
			}
			visibleLoanIDs[acct.ID] = true
			loanCount++
			if !allowLoanFinancials {
				// Identity and secured property ONLY (e.g. estate_attorney).
				items = append(items, SpouseBalanceSheetItem{
					Sleeve:            acct.Sleeve,
					Source:            acct.Source,
					ID:                acct.ID,
					Label:             spouseBalanceSheetItemLabel(acct, labels),
					Date:              acct.Date,
					SecuredPropertyID: labels.loanPropertyIDs[acct.ID],
					Native:            nil,
					Value:             Balance{},
					MissingReason:     spousePolicyOmittedReason,
				})
				continue
			}
			if v, ok := acct.Value.Value(); ok {
				loanKnownCents += v.Cents()
			} else {
				loanMissing++
			}
			items = append(items, cloneBalanceSheetItem(acct, labels))

		case "real-estate":
			if !allowRealEstate {
				continue
			}
			if hasAssetFilter {
				ref, err := FormatAssetRef(AssetRefProperty, acct.ID)
				if err != nil || !policy.AllowsAssetRef(ref) {
					continue
				}
			}
			visiblePropIDs[acct.ID] = true
			reCount++
			if v, ok := acct.Value.Value(); ok {
				reKnownCents += v.Cents()
			} else {
				reMissing++
			}
			items = append(items, cloneBalanceSheetItem(acct, labels))

		case "other-asset":
			if !allowOtherAssets {
				continue
			}
			kind, hasKind := labels.otherKinds[acct.ID]
			if !hasKind || !policy.AllowsOtherAsset(kind) {
				continue
			}
			if hasAssetFilter {
				ref, err := FormatAssetRef(AssetRefOther, acct.ID)
				if err != nil || !policy.AllowsAssetRef(ref) {
					continue
				}
			}
			visibleOtherIDs[acct.ID] = true
			otherCount++
			if v, ok := acct.Value.Value(); ok {
				otherKnownCents += v.Cents()
			} else {
				otherMissing++
			}
			items = append(items, cloneBalanceSheetItem(acct, labels))

		default:
			// Cash sleeve items: budget-opening, bank-register, native-budget,
			// transfer-in-transit, lender-escrow.
			if !cashAllowed {
				continue
			}
			if acct.Source == "bank-register" && !allowBankRegister {
				continue
			}
			if acct.Source == "lender-escrow" {
				if !allowLoanFinancials || !loanVisible(acct.ID) {
					continue
				}
				visibleEscrowIDs[acct.ID] = true
			}
			cashCount++
			if v, ok := acct.Value.Value(); ok {
				cashKnownCents += v.Cents()
			} else {
				cashMissing++
			}
			items = append(items, cloneBalanceSheetItem(acct, labels))
		}
	}

	var cashSleeve SpouseBalanceSheetSleeve
	if cashCanonical {
		cashSleeve = spouseSleeveFromCanonical(bs.Cash)
	} else {
		cashSleeve = buildSpouseSleeve(cashAllowed, hasAssetFilter || !allowLoanFinancials, cashKnownCents, cashCount, cashMissing)
	}
	invSleeve := buildSpouseSleeve(allowInvestments, hasAssetFilter, invKnownCents, invCount, invMissing)
	debtSleeve := buildSpouseSleeve(allowLoanFinancials, hasAssetFilter, loanKnownCents, loanCount, loanMissing)
	reSleeve := buildSpouseSleeve(allowRealEstate, hasAssetFilter, reKnownCents, reCount, reMissing)
	otherSubsetted := hasAssetFilter || (!allOtherKinds && !(isPreset && preset == ViewScopeInsuranceBroker))
	otherSleeve := buildSpouseSleeve(allowOtherAssets, otherSubsetted, otherKnownCents, otherCount, otherMissing)

	missingRefs := make([]string, 0)
	for _, ref := range bs.MissingValuationRefs {
		switch {
		case strings.HasPrefix(ref, "property:"):
			if id, ok := strings.CutPrefix(ref, "property:"); ok && visiblePropIDs[id] {
				missingRefs = append(missingRefs, ref)
			}
		case strings.HasPrefix(ref, "invest:"):
			if id, ok := strings.CutPrefix(ref, "invest:"); ok && visibleInvestIDs[id] {
				missingRefs = append(missingRefs, ref)
			}
		case strings.HasPrefix(ref, "other:"):
			if id, ok := strings.CutPrefix(ref, "other:"); ok && visibleOtherIDs[id] {
				missingRefs = append(missingRefs, ref)
			}
		case strings.HasPrefix(ref, "other-asset:"):
			if id, ok := strings.CutPrefix(ref, "other-asset:"); ok && visibleOtherIDs[id] {
				missingRefs = append(missingRefs, ref)
			}
		case strings.HasPrefix(ref, "lender-loan:"):
			if id, ok := strings.CutPrefix(ref, "lender-loan:"); ok && allowLoanFinancials && visibleLoanIDs[id] {
				missingRefs = append(missingRefs, ref)
			}
		case strings.HasPrefix(ref, "lender-escrow:"):
			if id, ok := strings.CutPrefix(ref, "lender-escrow:"); ok && cashAllowed && visibleEscrowIDs[id] {
				missingRefs = append(missingRefs, ref)
			}
		case strings.HasPrefix(ref, "bank-register:"):
			if cashAllowed {
				if allowBankRegister {
					missingRefs = append(missingRefs, ref)
				} else {
					missingRefs = append(missingRefs, sanitizeBankRegisterToken(ref))
				}
			}
		default:
			if cashAllowed {
				missingRefs = append(missingRefs, ref)
			}
		}
	}
	if len(missingRefs) > 1 {
		slices.Sort(missingRefs)
		missingRefs = slices.Compact(missingRefs)
	}

	return SpouseBalanceSheet{
		AsOf:                 bs.AsOf,
		Currency:             bs.Currency,
		Complete:             false,
		KnownAssets:          Balance{},
		KnownLiabilities:     Balance{},
		KnownNetWorth:        Balance{},
		NetWorth:             Balance{},
		Cash:                 cashSleeve,
		Investments:          invSleeve,
		Debt:                 debtSleeve,
		RealEstate:           reSleeve,
		OtherAssets:          otherSleeve,
		Items:                items,
		MissingValuationRefs: missingRefs,
	}
}

func spouseBalanceSheetItemLabel(acct MonthlyCloseBalanceSheetAccount, labels spouseBalanceSheetLabels) string {
	switch acct.Source {
	case "budget-opening":
		if acct.ID == "household-cash" {
			return "Household Cash"
		}
	case "invest":
		if name := labels.investNames[acct.ID]; name != "" {
			return name
		}
	case "lender-loan":
		return acct.ID
	case "lender-escrow":
		return acct.ID + " Escrow"
	case "real-estate":
		if name := labels.propertyNames[acct.ID]; name != "" {
			return name
		}
	case "other-asset":
		if name := labels.otherNames[acct.ID]; name != "" {
			return name
		}
	}
	return acct.ID
}

func sanitizeMissingRefsForPolicy(refs []string, policy *CompiledVisibilityPolicy) []string {
	if len(refs) == 0 {
		return []string{}
	}
	if policy != nil && policy.AllowsFieldGroup(VisibilityFieldBankRegister) {
		return slices.Clone(refs)
	}
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		out = append(out, sanitizeBankRegisterToken(ref))
	}
	slices.Sort(out)
	out = slices.Compact(out)
	return out
}

func sanitizeBankRegisterToken(token string) string {
	const prefix = "bank-register:"
	if strings.HasPrefix(token, prefix) {
		return "bank-register"
	}
	if idx := strings.Index(token, ":"+prefix); idx >= 0 {
		return token[:idx+1] + "bank-register"
	}
	return token
}

func sanitizeBridgeForPolicy(bridge NetWorthBridgeResult, policy *CompiledVisibilityPolicy) NetWorthBridgeResult {
	if policy != nil && policy.AllowsFieldGroup(VisibilityFieldBankRegister) {
		return bridge
	}
	bridge.MissingInputs = sanitizeMissingRefsForPolicy(bridge.MissingInputs, policy)
	return bridge
}

func resolveSpouseBridgeRequestTx(
	tx household.Reader,
	req SpousePacketRequest,
	policy *CompiledVisibilityPolicy,
) (NetWorthBridgeRequest, error) {
	if req.FromDate != "" {
		// Never backdate as-of RealEstateMarketValues onto the opening endpoint:
		// the opening endpoint stays unavailable unless an independent opening
		// observation (such as a persisted MonthlyClose) exists.
		return NetWorthBridgeRequest{
			FromDate:                 req.FromDate,
			ToDate:                   req.AsOf,
			ToRealEstateMarketValues: req.RealEstateMarketValues,
		}, nil
	}

	// Prefer the latest two active MonthlyClose records whose monthEnd <= AsOf
	// when the bridge and monthly-close records are permitted under policy.
	if policyAllowsSpouseNetWorthBridge(policy) && policy.AllowsAuditDomain("monthly-close") {
		closedMonths, err := listRecentClosedMonthsTx(tx)
		if err != nil {
			return NetWorthBridgeRequest{}, err
		}
		eligible := make([]string, 0, 2)
		for _, month := range closedMonths {
			_, monthEnd, err := monthlyCloseMonthBounds(month)
			if err != nil {
				return NetWorthBridgeRequest{}, err
			}
			if policy.HasEffectiveRange() && !policy.AllowsCivilDate(monthEnd) {
				continue
			}
			if monthEnd <= req.AsOf {
				eligible = append(eligible, month)
				if len(eligible) == 2 {
					break
				}
			}
		}
		if len(eligible) == 2 {
			return NetWorthBridgeRequest{
				FromCloseMonth: eligible[1],
				ToCloseMonth:   eligible[0],
			}, nil
		}
	}

	fromDate, err := spouseDefaultBridgeFromDate(req.AsOf)
	if err != nil {
		return NetWorthBridgeRequest{}, err
	}
	// Never backdate as-of RealEstateMarketValues onto priorMonthEnd.
	return NetWorthBridgeRequest{
		FromDate:                 fromDate,
		ToDate:                   req.AsOf,
		ToRealEstateMarketValues: req.RealEstateMarketValues,
	}, nil
}

func spouseDefaultBridgeFromDate(asOf string) (string, error) {
	asOfTime, ok := parseGregorianDate(asOf)
	if !ok {
		return "", contractjson.At("asOf", errors.New("expected Gregorian date YYYY-MM-DD for asOf"))
	}
	firstOfMonth := time.Date(asOfTime.Year(), asOfTime.Month(), 1, 0, 0, 0, 0, time.UTC)
	priorMonthEnd := firstOfMonth.AddDate(0, 0, -1)
	if priorMonthEnd.Year() < monthlyCloseMinCivilYear {
		if asOf > "1900-01-01" {
			return "1900-01-01", nil
		}
		return "", contractjson.At("asOf", errors.New("asOf must be after 1900-01-01 when fromDate is omitted"))
	}
	return priorMonthEnd.Format(time.DateOnly), nil
}

func buildSpouseMandateSectionTx(
	ctx context.Context,
	tx household.Reader,
	req SpousePacketRequest,
	policy *CompiledVisibilityPolicy,
) (SpouseMandateSection, error) {
	if !policy.AllowsAuditDomain("household-mandate") || policy.HasAssetRefFilter() || !policyAllowsSpouseNetWorthBridge(policy) {
		return SpouseMandateSection{
			Configured:       false,
			PolicyOmitted:    true,
			Status:           SpouseMandateStatusPolicyOmitted,
			Complete:         false,
			AsOf:             req.AsOf,
			TaxPriorityOrder: []string{},
			FamilyPriorities: []string{},
			Rules:            []SpouseMandateRule{},
		}, nil
	}
	unconfigured := SpouseMandateSection{
		Configured:       false,
		Status:           SpouseMandateStatusNotConfigured,
		Complete:         false,
		AsOf:             req.AsOf,
		TaxPriorityOrder: []string{},
		FamilyPriorities: []string{},
		Rules:            []SpouseMandateRule{},
	}
	evalRes, err := evaluateMandateTx(ctx, tx, EvaluateMandateRequest{
		AsOf:                   req.AsOf,
		RealEstateMarketValues: req.RealEstateMarketValues,
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return unconfigured, nil
		}
		return SpouseMandateSection{}, err
	}
	mat := evalRes.AlertMaterialityUSD
	summary := evalRes.Summary
	taxPriority := slices.Clone(evalRes.TaxPriorityOrder)
	if taxPriority == nil {
		taxPriority = []string{}
	}
	familyPriorities := slices.Clone(evalRes.FamilyPriorities)
	if familyPriorities == nil {
		familyPriorities = []string{}
	}
	rules := make([]SpouseMandateRule, 0, len(evalRes.Rules))
	for _, r := range evalRes.Rules {
		rules = append(rules, projectSpouseMandateRule(r, evalRes.AsOf, policy))
	}
	return SpouseMandateSection{
		Configured:          true,
		Status:              evalRes.OverallStatus,
		Complete:            evalRes.Complete,
		AsOf:                evalRes.AsOf,
		Month:               evalRes.Month,
		MandateRevision:     evalRes.MandateRevision,
		MandateEffectiveAt:  evalRes.MandateEffectiveAt,
		AlertMaterialityUSD: &mat,
		TaxPriorityOrder:    taxPriority,
		FamilyPriorities:    familyPriorities,
		Summary:             &summary,
		Rules:               rules,
	}, nil
}

// projectSpouseMandateRule builds a fresh allowlisted SpouseMandateRule from a
// canonical MandateRuleEvaluation, preventing raw bank-register destination IDs
// from leaking into messages or diagnostics under restricted policies.
func projectSpouseMandateRule(r MandateRuleEvaluation, asOf string, policy *CompiledVisibilityPolicy) SpouseMandateRule {
	var secVar *Balance
	if r.SecondaryVarianceUSD != nil {
		cp := *r.SecondaryVarianceUSD
		secVar = &cp
	}
	out := SpouseMandateRule{
		RuleID:               r.RuleID,
		Status:               r.Status,
		Material:             r.Material,
		ObservedUSD:          r.ObservedUSD,
		TargetUSD:            r.TargetUSD,
		VarianceUSD:          r.VarianceUSD,
		SecondaryVarianceUSD: secVar,
		ObservedBps:          cloneIntPtr(r.ObservedBps),
		TargetBps:            cloneIntPtr(r.TargetBps),
		VarianceBps:          cloneIntPtr(r.VarianceBps),
		SubjectRef:           r.SubjectRef,
		Message:              r.Message,
		AllocationDetails:    slices.Clone(r.AllocationDetails),
		Diagnostics:          make([]MandateRuleDiagnostic, 0, len(r.Diagnostics)),
	}
	if policy != nil && policy.AllowsFieldGroup(VisibilityFieldBankRegister) {
		out.Diagnostics = append(out.Diagnostics, r.Diagnostics...)
		return out
	}

	out.SubjectRef = sanitizeBankRegisterToken(out.SubjectRef)

	// Policy-safe missing-cash summary: never disclose raw bank destination IDs.
	safeMissingCashMsg := fmt.Sprintf("liquid deposit cash is unavailable as of %s (deposit cash valuation unavailable)", asOf)
	if r.RuleID == MandateRuleCashReserve && r.Status == MandateStatusIncomplete {
		out.Message = safeMissingCashMsg
	} else if strings.Contains(out.Message, "bank-register:") || strings.Contains(out.Message, "bank-register ") {
		out.Message = fmt.Sprintf("mandate rule %s cannot be fully evaluated as of %s due to unavailable deposit cash valuation", r.RuleID, asOf)
	}

	seenDiag := make(map[MandateRuleDiagnostic]struct{}, len(r.Diagnostics))
	for _, d := range r.Diagnostics {
		proj := MandateRuleDiagnostic{
			Code:       d.Code,
			SubjectRef: sanitizeBankRegisterToken(d.SubjectRef),
			Message:    d.Message,
		}
		switch {
		case r.RuleID == MandateRuleCashReserve && d.Code == "missing_liquid_cash":
			proj.SubjectRef = "household"
			proj.Message = safeMissingCashMsg
		case strings.HasPrefix(d.SubjectRef, "bank-register:") ||
			strings.Contains(d.Message, "bank-register:") ||
			strings.Contains(d.Message, "bank-register "):
			proj.SubjectRef = "bank-register"
			proj.Message = fmt.Sprintf("deposit cash input is unavailable as of %s", asOf)
		}
		if _, dup := seenDiag[proj]; dup {
			continue
		}
		seenDiag[proj] = struct{}{}
		out.Diagnostics = append(out.Diagnostics, proj)
	}
	return out
}

func spouseDecisionStatusRank(status DecisionStatus) int {
	switch status {
	case DecisionStatusProposed:
		return 0
	case DecisionStatusApproved:
		return 1
	default:
		return 2
	}
}

func decisionRecordAllowedByAssetRefs(env VersionedEnvelope[DecisionRecord], policy *CompiledVisibilityPolicy) bool {
	if policy == nil || !policy.HasAssetRefFilter() {
		return true
	}
	rec := env.Payload
	if env.SourceDocID != "" {
		if docRef, err := FormatAssetRef(AssetRefDoc, env.SourceDocID); err == nil {
			if policy.IsDocumentRefExplicitlyDenied(docRef) {
				return false
			}
			if policy.HasAllowAssetRefs() && policy.IsAssetRefExplicitlyAllowed(docRef) {
				return true
			}
		}
	}
	if policy.HasAllowAssetRefs() {
		if env.ActorEntityID != "" {
			if entRef, err := FormatAssetRef(AssetRefEntity, env.ActorEntityID); err == nil && policy.AllowsAssetRef(entRef) {
				return true
			}
		}
		for _, approver := range rec.ApprovedBy {
			if entRef, err := FormatAssetRef(AssetRefEntity, approver); err == nil && policy.AllowsAssetRef(entRef) {
				return true
			}
		}
		if rec.VerificationRule != nil && rec.VerificationRule.EarnerID != "" {
			if entRef, err := FormatAssetRef(AssetRefEntity, rec.VerificationRule.EarnerID); err == nil && policy.AllowsAssetRef(entRef) {
				return true
			}
		}
		return false
	}
	if env.ActorEntityID != "" {
		if entRef, err := FormatAssetRef(AssetRefEntity, env.ActorEntityID); err == nil && !policy.AllowsAssetRef(entRef) {
			return false
		}
	}
	if rec.VerificationRule != nil && rec.VerificationRule.EarnerID != "" {
		if entRef, err := FormatAssetRef(AssetRefEntity, rec.VerificationRule.EarnerID); err == nil && !policy.AllowsAssetRef(entRef) {
			return false
		}
	}
	return true
}

func buildSpousePriorityDecisionsTx(
	ctx context.Context,
	tx household.Reader,
	req SpousePacketRequest,
	policy *CompiledVisibilityPolicy,
) ([]SpousePriorityDecision, error) {
	out := make([]SpousePriorityDecision, 0, SpousePacketMaxPriorityDecisions)
	seenIDs := make(map[string]struct{}, SpousePacketMaxPriorityDecisions)

	if policy.AllowsAuditDomain("decision-record") {
		records, err := listDecisionRecordsAsOfTx(tx, req.AsOf)
		if err != nil {
			return nil, err
		}
		open := make([]VersionedEnvelope[DecisionRecord], 0, len(records))
		for _, env := range records {
			if env.Status != EnvelopeStatusActive {
				continue
			}
			rec := env.Payload
			if rec.Status != DecisionStatusProposed && rec.Status != DecisionStatusApproved {
				continue
			}
			if !policy.AllowsDecisionRecord(rec.Category) {
				continue
			}
			if policy.HasEffectiveRange() && !policy.AllowsCivilDate(env.EffectiveAt) {
				continue
			}
			if !decisionRecordAllowedByAssetRefs(env, policy) {
				continue
			}
			open = append(open, env)
		}
		slices.SortFunc(open, func(a, b VersionedEnvelope[DecisionRecord]) int {
			if c := cmp.Compare(spouseDecisionStatusRank(a.Payload.Status), spouseDecisionStatusRank(b.Payload.Status)); c != 0 {
				return c
			}
			// Most recently effective open decision first, then deterministic ID ascending.
			if c := strings.Compare(b.EffectiveAt, a.EffectiveAt); c != 0 {
				return c
			}
			return strings.Compare(a.Payload.ID, b.Payload.ID)
		})
		allowRationale := policy.AllowsFieldGroup(VisibilityFieldDecisionRationale)
		for _, env := range open {
			if len(out) >= SpousePacketMaxPriorityDecisions {
				break
			}
			rec := env.Payload
			item := SpousePriorityDecision{
				Source:      SpouseDecisionSourceRecord,
				ID:          rec.ID,
				Title:       rec.Title,
				Summary:     rec.Summary,
				Status:      string(rec.Status),
				Category:    string(rec.Category),
				EffectiveAt: env.EffectiveAt,
			}
			if allowRationale {
				item.Rationale = rec.Rationale
			}
			out = append(out, item)
			seenIDs[rec.ID] = struct{}{}
		}
	}

	if len(out) < SpousePacketMaxPriorityDecisions &&
		!policy.HasAssetRefFilter() &&
		!policy.HasEffectiveRange() &&
		!policy.HasTaxYearFilter() &&
		policy.AllowsAuditDomain("scenario") &&
		policy.AllowsAuditDomain("household-mandate") &&
		policyAllowsSpouseNetWorthBridge(policy) {
		brief, err := opportunityBriefTx(ctx, tx, OpportunityBriefRequest{
			AsOf:     req.AsOf,
			Scenario: req.Scenario,
		})
		if err != nil {
			return nil, err
		}
		for _, opp := range brief.Opportunities {
			if len(out) >= SpousePacketMaxPriorityDecisions {
				break
			}
			if _, dup := seenIDs[opp.ID]; dup {
				continue
			}
			metricVal := opp.Metric.Value
			out = append(out, SpousePriorityDecision{
				Source:       SpouseDecisionSourceOpportunity,
				ID:           opp.ID,
				Title:        opp.Title,
				Summary:      opp.Summary,
				Category:     opp.Section,
				PriorityTier: opp.PriorityTier,
				DueDate:      opp.Date,
				MetricKind:   opp.Metric.Kind,
				MetricValue:  &metricVal,
				DetailOp:     opp.DetailOp,
			})
			seenIDs[opp.ID] = struct{}{}
		}
	}

	return out, nil
}

func spouseDeadlineThroughDate(asOf string) (string, error) {
	asOfTime, ok := parseGregorianDate(asOf)
	if !ok {
		return "", contractjson.At("asOf", errors.New("expected Gregorian date YYYY-MM-DD for asOf"))
	}
	through := asOfTime.AddDate(0, 0, SpousePacketDeadlineWindowDays)
	if through.Year() > householdDeadlinesMaxCivilYear {
		return "2199-12-31", nil
	}
	return through.Format(time.DateOnly), nil
}

func policyAllowsSpouseDeadlineCategory(policy *CompiledVisibilityPolicy, category string) bool {
	if policy == nil {
		return false
	}
	switch category {
	case DeadlineCategoryBudgetBill:
		return policy.AllowsFieldGroup(VisibilityFieldPropertyUtilities)
	case DeadlineCategoryEstimatedTax:
		return policy.AllowsAuditDomain("tax-year-position") || policy.AllowsFieldGroup(VisibilityFieldPropertyUtilities)
	case DeadlineCategoryRMD:
		return policy.AllowsDomain("investment-account") &&
			policy.AllowsGraphNodeKind(GraphNodeAccount) &&
			(policy.AllowsDecisionRecord(DecisionCategoryRetirement) || policy.AllowsFieldGroup(VisibilityFieldPropertyUtilities))
	case DeadlineCategoryEquityVesting:
		return policy.AllowsAuditDomain("equity-grant") &&
			policy.AllowsGraphNodeKind(GraphNodeGrant) &&
			policy.AllowsFieldGroup(VisibilityFieldGrantShareDetails)
	case DeadlineCategoryOpenEnrollment:
		return policy.AllowsAuditDomain("insurance-policy") &&
			policy.AllowsGraphNodeKind(GraphNodePolicy) &&
			policy.AllowsHealthFlagCategory(GraphFlagCategoryCoverage)
	case DeadlineCategoryInsuranceRenewal:
		return policy.AllowsAuditDomain("insurance-policy") &&
			policy.AllowsGraphNodeKind(GraphNodePolicy)
	case DeadlineCategoryPropertyTax:
		return policy.AllowsAuditDomain("real-estate-property") &&
			policy.AllowsGraphNodeKind(GraphNodeProperty) &&
			policy.AllowsFieldGroup(VisibilityFieldPropertyCostBasis)
	case DeadlineCategoryLLCFiling:
		return policy.AllowsAuditDomain("other-asset") &&
			policy.AllowsGraphNodeKind(GraphNodeOtherAsset) &&
			policy.AllowsOtherAsset(OtherAssetPrivateBusiness)
	case DeadlineCategoryDocumentExpiration:
		return policy.AllowsAuditDomain("document-ref") &&
			policy.AllowsGraphNodeKind(GraphNodeDocument) &&
			policy.AllowsHealthFlagCategory(GraphFlagCategoryOwnership)
	case DeadlineCategoryEstateReview:
		return policy.AllowsAuditDomain("estate-instrument") && policy.AllowsHealthFlagCategory(GraphFlagCategoryOwnership)
	default:
		return false
	}
}

func buildSpouseDeadlinesSectionTx(
	ctx context.Context,
	tx household.Reader,
	req SpousePacketRequest,
	policy *CompiledVisibilityPolicy,
) (SpouseDeadlinesSection, error) {
	through, err := spouseDeadlineThroughDate(req.AsOf)
	if err != nil {
		return SpouseDeadlinesSection{}, err
	}

	allowedCats := make([]string, 0, len(CanonicalDeadlineCategories()))
	for _, cat := range CanonicalDeadlineCategories() {
		if policyAllowsSpouseDeadlineCategory(policy, cat) {
			allowedCats = append(allowedCats, cat)
		}
	}
	if len(allowedCats) == 0 {
		return SpouseDeadlinesSection{
			From:             req.AsOf,
			Through:          through,
			AsOf:             req.AsOf,
			Complete:         true,
			CountsByCategory: []DeadlineCategoryCount{},
			Highlights:       []HouseholdDeadlineItem{},
			MissingInputs:    []string{},
		}, nil
	}

	deadlineScenario := ""
	if policy.AllowsAuditDomain("scenario") {
		deadlineScenario = req.Scenario
	}
	dlRes, err := householdDeadlinesTx(ctx, tx, HouseholdDeadlinesRequest{
		From:       req.AsOf,
		Through:    through,
		AsOf:       req.AsOf,
		Categories: allowedCats,
		Scenario:   deadlineScenario,
	})
	if err != nil {
		return SpouseDeadlinesSection{}, err
	}

	filtered := dlRes.Deadlines
	if policy.IsRestricted() && len(filtered) > 0 {
		filtered, err = filterDeadlinesForPolicyTx(ctx, tx, req.AsOf, policy, filtered)
		if err != nil {
			return SpouseDeadlinesSection{}, err
		}
	}

	overdueCount := 0
	criticalCount := 0
	catCounts := make(map[string]int)
	for _, item := range filtered {
		if item.Status == DeadlineStatusOverdue {
			overdueCount++
		}
		if item.Severity == DeadlineSeverityCritical {
			criticalCount++
		}
		catCounts[item.Category]++
	}
	countsCopy := make([]DeadlineCategoryCount, 0, len(catCounts))
	for _, cat := range CanonicalDeadlineCategories() {
		if n := catCounts[cat]; n > 0 {
			countsCopy = append(countsCopy, DeadlineCategoryCount{Category: cat, Count: n})
		}
	}

	highlights := filtered
	if len(highlights) > SpousePacketMaxDeadlineHighlights {
		highlights = highlights[:SpousePacketMaxDeadlineHighlights]
	}
	highlightsCopy := make([]HouseholdDeadlineItem, len(highlights))
	copy(highlightsCopy, highlights)

	var missingCopy []string
	dlComplete := dlRes.Complete
	if policy.HasAssetRefFilter() {
		missingCopy, err = filterDeadlineMissingInputsForPolicyTx(ctx, tx, req.AsOf, policy, dlRes.MissingInputs)
		if err != nil {
			return SpouseDeadlinesSection{}, err
		}
		dlComplete = len(missingCopy) == 0
	} else {
		missingCopy = slices.Clone(dlRes.MissingInputs)
		if missingCopy == nil {
			missingCopy = []string{}
		}
	}

	return SpouseDeadlinesSection{
		From:             dlRes.From,
		Through:          dlRes.Through,
		AsOf:             dlRes.AsOf,
		Complete:         dlComplete && len(missingCopy) == 0,
		Count:            len(filtered),
		OverdueCount:     overdueCount,
		CriticalCount:    criticalCount,
		CountsByCategory: countsCopy,
		Highlights:       highlightsCopy,
		MissingInputs:    missingCopy,
	}, nil
}

func filterDeadlineMissingInputsForPolicyTx(
	ctx context.Context,
	tx household.Reader,
	asOf string,
	policy *CompiledVisibilityPolicy,
	missing []string,
) ([]string, error) {
	out := make([]string, 0, len(missing))
	if len(missing) == 0 {
		return out, nil
	}

	needRMDOwners := false
	for _, token := range missing {
		if strings.HasPrefix(token, "rmd_owner_birth_date:") {
			needRMDOwners = true
			break
		}
	}
	var visibleRMDOwners map[string]bool
	if needRMDOwners {
		visibleRMDOwners = make(map[string]bool)
		if err := scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			history, err := readValuations(tx, current.Account.ID)
			if err != nil {
				return err
			}
			snap, found := valuationAsOf(history, asOf)
			var acct InvestmentAccount
			if found {
				if snap.Account.Archived {
					return nil
				}
				acct = snap.Account
			} else {
				if current.Account.Archived || (current.Account.AsOf != "" && current.Account.AsOf > asOf) {
					return nil
				}
				acct = current.Account
			}
			if _, ok := inventoryKindToRMDAccountType(acct.Kind); !ok {
				return nil
			}
			acctRef, refErr := FormatAssetRef(AssetRefAccount, acct.ID)
			if refErr != nil || !policy.AllowsAssetRef(acctRef) {
				return nil
			}
			tokenOwner := acct.ID
			if len(acct.Owners) > 0 && acct.Owners[0] != "" {
				tokenOwner = acct.Owners[0]
			}
			visibleRMDOwners[tokenOwner] = true
			return nil
		}); err != nil {
			return nil, err
		}
	}

	for _, token := range missing {
		switch {
		case strings.HasPrefix(token, "property_tax_schedule:"):
			rawRef := strings.TrimPrefix(token, "property_tax_schedule:")
			if ref, err := ParseAssetRef(rawRef); err == nil && policy.AllowsAssetRef(ref) {
				out = append(out, token)
			}
		case strings.HasPrefix(token, "llc_filing_schedule:"):
			rawRef := strings.TrimPrefix(token, "llc_filing_schedule:")
			if ref, err := ParseAssetRef(rawRef); err == nil && policy.AllowsAssetRef(ref) {
				out = append(out, token)
			}
		case strings.HasPrefix(token, "rmd_owner_birth_date:"):
			ownerToken := strings.TrimPrefix(token, "rmd_owner_birth_date:")
			if visibleRMDOwners[ownerToken] {
				out = append(out, token)
			}
		default:
			if idx := strings.IndexByte(token, ':'); idx >= 0 {
				if ref, err := ParseAssetRef(token[idx+1:]); err == nil {
					if policy.AllowsAssetRef(ref) {
						out = append(out, token)
					}
					continue
				}
			}
			if !policy.HasAllowAssetRefs() {
				out = append(out, token)
			}
		}
	}
	return out, nil
}

func filterDeadlinesForPolicyTx(
	ctx context.Context,
	tx household.Reader,
	asOf string,
	policy *CompiledVisibilityPolicy,
	items []HouseholdDeadlineItem,
) ([]HouseholdDeadlineItem, error) {
	hasAssetFilter := policy.HasAssetRefFilter()
	hasAllowRefs := policy.HasAllowAssetRefs()
	needDocs := false
	needInstruments := false
	needBudgetPropLinks := false
	for _, item := range items {
		switch item.Source {
		case "document_ref":
			needDocs = true
		case "estate_instrument":
			if hasAssetFilter {
				needInstruments = true
			}
		case "budget":
			if hasAssetFilter && item.Category == DeadlineCategoryPropertyTax {
				needBudgetPropLinks = true
			}
		}
	}
	var allowedDocs map[string]bool
	if needDocs && policy.AllowsDomain("document-ref") && policy.AllowsGraphNodeKind(GraphNodeDocument) {
		docs, err := loadActiveDocumentsForDeadlines(ctx, tx, asOf)
		if err != nil {
			return nil, err
		}
		allowedDocs = make(map[string]bool, len(docs))
		for _, doc := range docs {
			docRef, refErr := FormatAssetRef(AssetRefDoc, doc.ID)
			if refErr != nil {
				continue
			}
			if !policyAllowsDocumentCandidate(policy, doc, docRef) {
				continue
			}
			if hasAllowRefs && !policy.IsAssetRefExplicitlyAllowed(docRef) {
				hasAllowedLink := false
				for _, lref := range doc.LinkedRefs {
					if policy.AllowsAssetRef(lref) {
						hasAllowedLink = true
						break
					}
				}
				if !hasAllowedLink {
					continue
				}
			}
			allowedDocs[doc.ID] = true
		}
	}
	var allowedInstruments map[string]bool
	if needInstruments {
		insts, err := loadEstateInstrumentsAsOf(ctx, tx, asOf)
		if err != nil {
			return nil, err
		}
		allowedInstruments = make(map[string]bool, len(insts))
		for _, inst := range insts {
			if len(inst.SubjectRefs) == 0 {
				if !hasAllowRefs {
					allowedInstruments[inst.ID] = true
				}
				continue
			}
			for _, subRef := range inst.SubjectRefs {
				if policy.AllowsAssetRef(subRef) {
					allowedInstruments[inst.ID] = true
					break
				}
			}
		}
	}
	var budgetEntryPropertyID map[string]string
	if needBudgetPropLinks {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return nil, err
		}
		budgetEntryPropertyID = make(map[string]string)
		for _, entry := range plan.Entries {
			if entry.ObligationMeta != nil && entry.ObligationMeta.LinkedPropertyID != "" {
				budgetEntryPropertyID[entry.ID] = entry.ObligationMeta.LinkedPropertyID
			}
		}
	}

	allowEscrowDeadlines := policy.AllowsDomain("lender-loan") &&
		policy.AllowsGraphNodeKind(GraphNodeLoan) &&
		policy.AllowsFieldGroup(VisibilityFieldLoanFinancials)

	out := make([]HouseholdDeadlineItem, 0, len(items))
	for _, item := range items {
		if policy.HasTaxYearFilter() && item.TaxYear > 0 && !policy.AllowsTaxYear(item.TaxYear) {
			continue
		}
		if policy.HasEffectiveRange() && !policy.AllowsCivilDate(item.DueDate) {
			continue
		}
		switch item.Source {
		case "document_ref":
			if !allowedDocs[item.SourceID] {
				continue
			}
		case "estate_instrument":
			if !policy.AllowsGraphNodeKind(GraphNodeEstateInstrument) || !policy.AllowsEstateInstrument(EstateInstrumentKind(item.Subtype)) {
				continue
			}
			if hasAssetFilter && !allowedInstruments[item.SourceID] {
				continue
			}
		case "investment", "investment_account", "rmd":
			if hasAssetFilter {
				ref, err := FormatAssetRef(AssetRefAccount, item.SourceID)
				if err != nil || !policy.AllowsAssetRef(ref) {
					continue
				}
			}
		case "mortgage_escrow":
			if !allowEscrowDeadlines {
				continue
			}
			if hasAssetFilter {
				ref, err := FormatAssetRef(AssetRefProperty, item.SourceID)
				if err != nil || !policy.AllowsAssetRef(ref) {
					continue
				}
			}
		case "real_estate_property":
			if hasAssetFilter {
				ref, err := FormatAssetRef(AssetRefProperty, item.SourceID)
				if err != nil || !policy.AllowsAssetRef(ref) {
					continue
				}
			}
		case "budget":
			if hasAssetFilter {
				if item.Category == DeadlineCategoryPropertyTax {
					if propID := budgetEntryPropertyID[item.SourceID]; propID != "" {
						ref, err := FormatAssetRef(AssetRefProperty, propID)
						if err != nil || !policy.AllowsAssetRef(ref) {
							continue
						}
					} else if hasAllowRefs {
						continue
					}
				} else if hasAllowRefs {
					continue
				}
			}
		case "insurance_policy":
			if hasAssetFilter {
				ref, err := FormatAssetRef(AssetRefPolicy, item.SourceID)
				if err != nil || !policy.AllowsAssetRef(ref) {
					continue
				}
			}
		case "equity_grant":
			if hasAssetFilter {
				ref, err := FormatAssetRef(AssetRefGrant, item.SourceID)
				if err != nil || !policy.AllowsAssetRef(ref) {
					continue
				}
			}
		case "other_asset":
			if hasAssetFilter {
				ref, err := FormatAssetRef(AssetRefOther, item.SourceID)
				if err != nil || !policy.AllowsAssetRef(ref) {
					continue
				}
			}
		default:
			if hasAllowRefs {
				continue
			}
		}
		out = append(out, item)
	}
	return out, nil
}
