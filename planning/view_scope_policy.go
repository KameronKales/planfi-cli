package planning

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// VisibilityPolicySchemaVersion is the current schemaVersion for VisibilityPolicy/v1.
	VisibilityPolicySchemaVersion = 1
	// MaxVisibilityPolicyFileBytes caps CLI/MCP --visibility-policy policy files at 64 KiB.
	MaxVisibilityPolicyFileBytes = 64 << 10

	visibilityPolicyMinTaxYear = 1900
	visibilityPolicyMaxTaxYear = 2199

	policyOmittedTokenAssetRefSubset      = "asset-ref-subset"
	policyOmittedTokenTaxYearWindow       = "tax-year-window"
	policyOmittedTokenEffectiveDateWindow = "effective-date-window"
)

// ErrScopeWideningDenied is returned when a caller requests a ViewScope or
// VisibilityPolicy that widens beyond a host-pinned visibility ceiling.
var ErrScopeWideningDenied = errors.New("scope widening denied")

// VisibilityFieldGroup identifies one of the 21 finite C8 sensitive field toggles
// controlled by VisibilityPolicy/v1.
type VisibilityFieldGroup string

const (
	VisibilityFieldDocumentURI           VisibilityFieldGroup = "document_uri"
	VisibilityFieldAdvisorNotes          VisibilityFieldGroup = "advisor_notes"
	VisibilityFieldDecisionRationale     VisibilityFieldGroup = "decision_rationale"
	VisibilityFieldAuditProposalID       VisibilityFieldGroup = "audit_proposal_id"
	VisibilityFieldEstateAppointments    VisibilityFieldGroup = "estate_appointments"
	VisibilityFieldOtherAssetCustodyNote VisibilityFieldGroup = "other_asset_custody_note"
	VisibilityFieldOtherAssetCostBasis   VisibilityFieldGroup = "other_asset_cost_basis"
	VisibilityFieldInsurancePolicyNumber VisibilityFieldGroup = "insurance_policy_number"
	VisibilityFieldPropertyUtilities     VisibilityFieldGroup = "property_utilities"
	VisibilityFieldPropertyCostBasis     VisibilityFieldGroup = "property_cost_basis"
	VisibilityFieldBankRegister          VisibilityFieldGroup = "bank_register"
	VisibilityFieldLoanFinancials        VisibilityFieldGroup = "loan_financials"
	VisibilityFieldGrantShareDetails     VisibilityFieldGroup = "grant_share_details"
	VisibilityFieldAccountTaxBasis       VisibilityFieldGroup = "account_tax_basis"
	VisibilityFieldObligationNotes       VisibilityFieldGroup = "obligation_notes"
	VisibilityFieldUmbrellaGapAmount     VisibilityFieldGroup = "umbrella_gap_amount"
	VisibilityFieldReceiptInputs         VisibilityFieldGroup = "receipt_inputs"
	VisibilityFieldReceiptRows           VisibilityFieldGroup = "receipt_rows"
	VisibilityFieldBrokerageLots         VisibilityFieldGroup = "brokerage_lots"
	VisibilityFieldBrokerageTrades       VisibilityFieldGroup = "brokerage_trades"
	VisibilityFieldOwnershipNonTaxTitle  VisibilityFieldGroup = "ownership_non_tax_title"
)

var allVisibilityFieldGroups = []VisibilityFieldGroup{
	VisibilityFieldAccountTaxBasis,
	VisibilityFieldAdvisorNotes,
	VisibilityFieldAuditProposalID,
	VisibilityFieldBankRegister,
	VisibilityFieldBrokerageLots,
	VisibilityFieldBrokerageTrades,
	VisibilityFieldDecisionRationale,
	VisibilityFieldDocumentURI,
	VisibilityFieldEstateAppointments,
	VisibilityFieldGrantShareDetails,
	VisibilityFieldInsurancePolicyNumber,
	VisibilityFieldLoanFinancials,
	VisibilityFieldObligationNotes,
	VisibilityFieldOtherAssetCostBasis,
	VisibilityFieldOtherAssetCustodyNote,
	VisibilityFieldOwnershipNonTaxTitle,
	VisibilityFieldPropertyCostBasis,
	VisibilityFieldPropertyUtilities,
	VisibilityFieldReceiptInputs,
	VisibilityFieldReceiptRows,
	VisibilityFieldUmbrellaGapAmount,
}

// AllVisibilityFieldGroups returns a freshly allocated sorted slice of all 21
// canonical VisibilityFieldGroup values.
func AllVisibilityFieldGroups() []VisibilityFieldGroup {
	return slices.Clone(allVisibilityFieldGroups)
}

// IsValid reports whether g is one of the 21 canonical VisibilityFieldGroup values.
func (g VisibilityFieldGroup) IsValid() bool {
	_, ok := fieldGroupScopeDispositions[g]
	return ok
}

// String returns the canonical wire string for g.
func (g VisibilityFieldGroup) String() string { return string(g) }

// MarshalJSON encodes g as a JSON string, rejecting invalid field groups.
func (g VisibilityFieldGroup) MarshalJSON() ([]byte, error) {
	if !g.IsValid() {
		return nil, contractjson.Invalid(fmt.Errorf("unknown visibility field group %q", g))
	}
	return json.Marshal(string(g))
}

// UnmarshalJSON strictly decodes a canonical VisibilityFieldGroup string.
func (g *VisibilityFieldGroup) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return contractjson.Invalid(errors.New("visibility field group must be a JSON string"))
	}
	var raw string
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return contractjson.Invalid(err)
	}
	v := VisibilityFieldGroup(raw)
	if !v.IsValid() {
		return contractjson.Invalid(fmt.Errorf("unknown visibility field group %q", raw))
	}
	*g = v
	return nil
}

// fieldGroupScopePolicy declares the explicit disposition of one
// VisibilityFieldGroup across all five non-full ViewScope presets, plus its
// canonical kebab-case omission token for custom ScopeProjectionMeta.
type fieldGroupScopePolicy struct {
	omittedToken    string
	spouse          bool
	executor        bool
	estateAttorney  bool
	cpa             bool
	insuranceBroker bool
}

func (p fieldGroupScopePolicy) allowsPreset(scope ViewScope) bool {
	switch scope {
	case ViewScopeFull:
		return true
	case ViewScopeSpouse:
		return p.spouse
	case ViewScopeExecutor:
		return p.executor
	case ViewScopeEstateAttorney:
		return p.estateAttorney
	case ViewScopeCPA:
		return p.cpa
	case ViewScopeInsuranceBroker:
		return p.insuranceBroker
	default:
		return false
	}
}

// fieldGroupScopeDispositions is the single declarative policy table mapping
// every VisibilityFieldGroup to its explicit disposition across all five
// non-full ViewScope presets (ViewScopeFull allows all 21).
var fieldGroupScopeDispositions = map[VisibilityFieldGroup]fieldGroupScopePolicy{
	VisibilityFieldDocumentURI: {
		omittedToken: "document-uri",
	},
	VisibilityFieldAdvisorNotes: {
		omittedToken: "advisor-notes",
		spouse:       true,
	},
	VisibilityFieldDecisionRationale: {
		omittedToken: "decision-rationale",
		spouse:       true,
		executor:     true,
	},
	VisibilityFieldAuditProposalID: {
		omittedToken: "audit-proposal-id",
		spouse:       true,
		executor:     true,
	},
	VisibilityFieldEstateAppointments: {
		omittedToken:   "estate-appointments",
		spouse:         true,
		executor:       true,
		estateAttorney: true,
	},
	VisibilityFieldOtherAssetCustodyNote: {
		omittedToken: "other-asset-custody-note",
		spouse:       true,
		executor:     true,
	},
	VisibilityFieldOtherAssetCostBasis: {
		omittedToken: "other-asset-cost-basis",
		spouse:       true,
		executor:     true,
		cpa:          true,
	},
	VisibilityFieldInsurancePolicyNumber: {
		omittedToken: "policy-number",
		spouse:       true,
		executor:     true,
	},
	VisibilityFieldPropertyUtilities: {
		omittedToken: "property-utilities",
		spouse:       true,
		executor:     true,
	},
	VisibilityFieldPropertyCostBasis: {
		omittedToken: "property-cost-basis",
		spouse:       true,
		executor:     true,
		cpa:          true,
	},
	VisibilityFieldBankRegister: {
		omittedToken: "bank-register",
	},
	VisibilityFieldLoanFinancials: {
		omittedToken: "loan-financials",
		spouse:       true,
		executor:     true,
		cpa:          true,
	},
	VisibilityFieldGrantShareDetails: {
		omittedToken: "grant-share-details",
		spouse:       true,
		executor:     true,
		cpa:          true,
	},
	VisibilityFieldAccountTaxBasis: {
		omittedToken: "account-tax-basis",
		cpa:          true,
	},
	VisibilityFieldObligationNotes: {
		omittedToken: "obligation-notes",
		spouse:       true,
	},
	VisibilityFieldUmbrellaGapAmount: {
		omittedToken:   "umbrella-gap-amount",
		spouse:         true,
		executor:       true,
		estateAttorney: true,
		cpa:            true,
	},
	VisibilityFieldReceiptInputs: {
		omittedToken: "receipt-inputs",
	},
	VisibilityFieldReceiptRows: {
		omittedToken: "receipt-rows",
		spouse:       true,
	},
	VisibilityFieldBrokerageLots: {
		omittedToken: "brokerage-lots",
		spouse:       true,
		executor:     true,
		cpa:          true,
	},
	VisibilityFieldBrokerageTrades: {
		omittedToken: "brokerage-trades",
		spouse:       true,
		cpa:          true,
	},
	VisibilityFieldOwnershipNonTaxTitle: {
		omittedToken:   "ownership-non-tax-title",
		spouse:         true,
		executor:       true,
		estateAttorney: true,
	},
}

// nonAuditDomainScopeDispositions declares the 4 canonical non-C0 graph/packet
// domains supported by VisibilityPolicy/v1 across the five non-full presets.
var nonAuditDomainScopeDispositions = map[string]auditDomainScopePolicy{
	"brokerage-lots": {
		spouse:          auditDomainAllow,
		executor:        auditDomainAllow,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainDeny,
	},
	"brokerage-trades": {
		spouse:          auditDomainAllow,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainDeny,
	},
	"investment-account": {
		spouse:          auditDomainAllow,
		executor:        auditDomainAllow,
		estateAttorney:  auditDomainAllow,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainDeny,
	},
	"lender-loan": {
		spouse:          auditDomainAllow,
		executor:        auditDomainAllow,
		estateAttorney:  auditDomainAllow,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainDeny,
	},
}

var (
	allVisibilityDomains    []string
	allVisibilityDomainSet  map[string]struct{}
	allGraphNodeKinds       = []GraphNodeKind{GraphNodeAccount, GraphNodeContact, GraphNodeDocument, GraphNodeEntity, GraphNodeEstateInstrument, GraphNodeGrant, GraphNodeLoan, GraphNodeObligation, GraphNodeOtherAsset, GraphNodePolicy, GraphNodeProperty}
	allGraphEdgeKinds       = []GraphEdgeKind{GraphEdgeAdvisorLink, GraphEdgeBeneficiary, GraphEdgeDocumentProvenance, GraphEdgeFiduciaryAppointment, GraphEdgeInsuredBy, GraphEdgeInsuresAsset, GraphEdgeOwnership, GraphEdgePaymentAutopay, GraphEdgeSecuredBy, GraphEdgeTrustFunding}
	allHealthFlagCategories = []GraphHealthFlagCategory{GraphFlagCategoryContinuity, GraphFlagCategoryCoverage, GraphFlagCategoryDocuments, GraphFlagCategoryOwnership}
	allDocumentKinds        = []DocumentKind{DocumentKind1040, DocumentKind1099, DocumentKindCapitalImprovement, DocumentKindDeed, DocumentKindEstimatedTaxReceipt, DocumentKindK1, DocumentKindPOA, DocumentKindPaystub, DocumentKindPolicyDec, DocumentKindStatement, DocumentKindTrust, DocumentKindW2, DocumentKindWill}
	allEstateInstrKinds     = []EstateInstrumentKind{EstateInstrumentFinPOA, EstateInstrumentIrrevocableTrust, EstateInstrumentMedPOA, EstateInstrumentRevocableTrust, EstateInstrumentWill}
	allAdvisorRoles         = []AdvisorRole{AdvisorRoleAdvisor, AdvisorRoleCPA, AdvisorRoleEstateAttorney, AdvisorRoleHR, AdvisorRoleInsurance}
	allDecisionCategories   = []DecisionCategory{DecisionCategoryBudget, DecisionCategoryCashReserve, DecisionCategoryDebt, DecisionCategoryEducation, DecisionCategoryEstate, DecisionCategoryHealthcare, DecisionCategoryInsurance, DecisionCategoryInvesting, DecisionCategoryOther, DecisionCategoryRealEstate, DecisionCategoryRebalancing, DecisionCategoryRetirement, DecisionCategoryTax}
	allOtherAssetKinds      = []OtherAssetKind{OtherAssetBoat, OtherAssetCollectible, OtherAssetCryptoCustody, OtherAssetNote, OtherAssetPrivateBusiness, OtherAssetVehicle}

	compiledViewScopePresets map[ViewScope]*CompiledVisibilityPolicy
	presetScopeByDigest      map[string]ViewScope
	fullPresetDigest         string
)

func init() {
	domains := make([]string, 0, len(auditLogSources)+len(nonAuditDomainScopeDispositions))
	domainSet := make(map[string]struct{}, len(auditLogSources)+len(nonAuditDomainScopeDispositions))
	for _, src := range auditLogSources {
		domains = append(domains, src.domain)
		domainSet[src.domain] = struct{}{}
	}
	for domain := range nonAuditDomainScopeDispositions {
		domains = append(domains, domain)
		domainSet[domain] = struct{}{}
	}
	slices.Sort(domains)
	allVisibilityDomains = domains
	allVisibilityDomainSet = domainSet

	compiledViewScopePresets = make(map[ViewScope]*CompiledVisibilityPolicy, len(allViewScopes))
	presetScopeByDigest = make(map[string]ViewScope, len(allViewScopes))
	for _, scope := range allViewScopes {
		cp := buildPresetCompiledPolicy(scope)
		compiledViewScopePresets[scope] = cp
		presetScopeByDigest[cp.digest] = scope
		if scope == ViewScopeFull {
			fullPresetDigest = cp.digest
		}
	}
}

// AllVisibilityDomains returns a freshly allocated sorted slice of all 35
// canonical domains accepted by VisibilityPolicy/v1 (31 C0 auditLogSources
// domains plus 4 non-C0 graph/packet domains).
func AllVisibilityDomains() []string {
	return slices.Clone(allVisibilityDomains)
}

// VisibilityEffectiveRange constrains dated projections and audit-log windows.
// At least one of From or Until must be set. Each value must be a civil date
// YYYY-MM-DD or an RFC3339/RFC3339Nano timestamp. Civil dates normalize to
// inclusive day boundaries [YYYY-MM-DDT00:00:00Z, nextDayT00:00:00Z).
type VisibilityEffectiveRange struct {
	From  string `json:"from,omitempty"`
	Until string `json:"until,omitempty"`
}

func (r *VisibilityEffectiveRange) UnmarshalJSON(raw []byte) error {
	var wire struct {
		From  *string `json:"from,omitempty"`
		Until *string `json:"until,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var out VisibilityEffectiveRange
	if wire.From != nil {
		if *wire.From == "" {
			return contractjson.At("from", errors.New("from must be nonempty when specified"))
		}
		out.From = *wire.From
	}
	if wire.Until != nil {
		if *wire.Until == "" {
			return contractjson.At("until", errors.New("until must be nonempty when specified"))
		}
		out.Until = *wire.Until
	}
	if _, err := compileEffectiveRange(&out); err != nil {
		return err
	}
	*r = out
	return nil
}

// Validate checks that r specifies at least one bound, parses cleanly as civil
// dates or RFC3339 timestamps, and satisfies from <= until.
func (r VisibilityEffectiveRange) Validate() error {
	_, err := compileEffectiveRange(&r)
	return err
}

type normalizedEffectiveRange struct {
	hasFrom      bool
	fromUTC      time.Time
	hasUntil     bool
	untilExclUTC time.Time
	empty        bool
}

func (r normalizedEffectiveRange) active() bool {
	return r.empty || r.hasFrom || r.hasUntil
}

func parseEffectiveRangeBound(raw string, isUpper bool) (time.Time, bool, error) {
	if len(raw) == 10 {
		if err := storage.ValidateEffectiveAt(raw); err != nil {
			return time.Time{}, false, err
		}
		d, err := time.Parse("2006-01-02", raw)
		if err != nil {
			return time.Time{}, false, err
		}
		d = d.UTC()
		if isUpper {
			return d.AddDate(0, 0, 1), true, nil
		}
		return d, true, nil
	}
	t, err := storage.ValidateRecordedAt(raw)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("must be a civil date YYYY-MM-DD or RFC3339 timestamp: %w", err)
	}
	if isUpper {
		return t.Add(time.Nanosecond), false, nil
	}
	return t, false, nil
}

func compileEffectiveRange(r *VisibilityEffectiveRange) (normalizedEffectiveRange, error) {
	if r == nil {
		return normalizedEffectiveRange{}, nil
	}
	if r.From == "" && r.Until == "" {
		return normalizedEffectiveRange{}, contractjson.Invalid(errors.New("effectiveRange requires at least one of from or until"))
	}
	var out normalizedEffectiveRange
	if r.From != "" {
		fromUTC, _, err := parseEffectiveRangeBound(r.From, false)
		if err != nil {
			return normalizedEffectiveRange{}, contractjson.At("from", err)
		}
		out.hasFrom = true
		out.fromUTC = fromUTC
	}
	if r.Until != "" {
		untilExclUTC, _, err := parseEffectiveRangeBound(r.Until, true)
		if err != nil {
			return normalizedEffectiveRange{}, contractjson.At("until", err)
		}
		out.hasUntil = true
		out.untilExclUTC = untilExclUTC
	}
	if out.hasFrom && out.hasUntil && !out.fromUTC.Before(out.untilExclUTC) {
		return normalizedEffectiveRange{}, contractjson.Invalid(errors.New("effectiveRange from must be less than or equal to until"))
	}
	return out, nil
}

func (r normalizedEffectiveRange) isSubsetOf(ceiling normalizedEffectiveRange) bool {
	if r.empty {
		return true
	}
	if ceiling.empty {
		return false
	}
	if ceiling.hasFrom {
		if !r.hasFrom || r.fromUTC.Before(ceiling.fromUTC) {
			return false
		}
	}
	if ceiling.hasUntil {
		if !r.hasUntil || r.untilExclUTC.After(ceiling.untilExclUTC) {
			return false
		}
	}
	return true
}

func intersectEffectiveRanges(a, b normalizedEffectiveRange) normalizedEffectiveRange {
	if a.empty || b.empty {
		return normalizedEffectiveRange{empty: true}
	}
	var out normalizedEffectiveRange
	switch {
	case a.hasFrom && b.hasFrom:
		out.hasFrom = true
		if a.fromUTC.After(b.fromUTC) {
			out.fromUTC = a.fromUTC
		} else {
			out.fromUTC = b.fromUTC
		}
	case a.hasFrom:
		out.hasFrom = true
		out.fromUTC = a.fromUTC
	case b.hasFrom:
		out.hasFrom = true
		out.fromUTC = b.fromUTC
	}
	switch {
	case a.hasUntil && b.hasUntil:
		out.hasUntil = true
		if a.untilExclUTC.Before(b.untilExclUTC) {
			out.untilExclUTC = a.untilExclUTC
		} else {
			out.untilExclUTC = b.untilExclUTC
		}
	case a.hasUntil:
		out.hasUntil = true
		out.untilExclUTC = a.untilExclUTC
	case b.hasUntil:
		out.hasUntil = true
		out.untilExclUTC = b.untilExclUTC
	}
	if out.hasFrom && out.hasUntil && !out.fromUTC.Before(out.untilExclUTC) {
		return normalizedEffectiveRange{empty: true}
	}
	return out
}

// VisibilityPolicy defines a declarative, composable, read-only household
// projection policy (VisibilityPolicy/v1).
//
// Precedence:
//  1. If BaseScope is set, initialize effective sets from that preset; if
//     BaseScope is omitted (""), start deny-all (never full).
//  2. Union explicit allow* lists.
//  3. Subtract explicit deny* lists (deny* strictly overrides allow* and BaseScope).
type VisibilityPolicy struct {
	SchemaVersion              int                       `json:"schemaVersion"`
	BaseScope                  ViewScope                 `json:"baseScope,omitempty"`
	AllowDomains               []string                  `json:"allowDomains,omitempty"`
	DenyDomains                []string                  `json:"denyDomains,omitempty"`
	AllowFieldGroups           []VisibilityFieldGroup    `json:"allowFieldGroups,omitempty"`
	DenyFieldGroups            []VisibilityFieldGroup    `json:"denyFieldGroups,omitempty"`
	AllowGraphNodeKinds        []GraphNodeKind           `json:"allowGraphNodeKinds,omitempty"`
	DenyGraphNodeKinds         []GraphNodeKind           `json:"denyGraphNodeKinds,omitempty"`
	AllowGraphEdgeKinds        []GraphEdgeKind           `json:"allowGraphEdgeKinds,omitempty"`
	DenyGraphEdgeKinds         []GraphEdgeKind           `json:"denyGraphEdgeKinds,omitempty"`
	AllowHealthFlagCategories  []GraphHealthFlagCategory `json:"allowHealthFlagCategories,omitempty"`
	DenyHealthFlagCategories   []GraphHealthFlagCategory `json:"denyHealthFlagCategories,omitempty"`
	AllowDocumentKinds         []DocumentKind            `json:"allowDocumentKinds,omitempty"`
	DenyDocumentKinds          []DocumentKind            `json:"denyDocumentKinds,omitempty"`
	AllowEstateInstrumentKinds []EstateInstrumentKind    `json:"allowEstateInstrumentKinds,omitempty"`
	DenyEstateInstrumentKinds  []EstateInstrumentKind    `json:"denyEstateInstrumentKinds,omitempty"`
	AllowAdvisorRoles          []AdvisorRole             `json:"allowAdvisorRoles,omitempty"`
	DenyAdvisorRoles           []AdvisorRole             `json:"denyAdvisorRoles,omitempty"`
	AllowDecisionCategories    []DecisionCategory        `json:"allowDecisionCategories,omitempty"`
	DenyDecisionCategories     []DecisionCategory        `json:"denyDecisionCategories,omitempty"`
	AllowOtherAssetKinds       []OtherAssetKind          `json:"allowOtherAssetKinds,omitempty"`
	DenyOtherAssetKinds        []OtherAssetKind          `json:"denyOtherAssetKinds,omitempty"`
	AllowAssetRefs             []AssetRef                `json:"allowAssetRefs,omitempty"`
	DenyAssetRefs              []AssetRef                `json:"denyAssetRefs,omitempty"`
	TaxYears                   []int                     `json:"taxYears,omitzero"`
	EffectiveRange             *VisibilityEffectiveRange `json:"effectiveRange,omitempty"`
}

func decodeStrictStringList[T ~string](field string, rawItems *[]json.RawMessage, parse func(string) (T, error)) ([]T, error) {
	if rawItems == nil {
		return nil, nil
	}
	items := *rawItems
	out := make([]T, 0, len(items))
	seen := make(map[T]struct{}, len(items))
	for i, elem := range items {
		trimmed := bytes.Trim(elem, " \t\r\n")
		if len(trimmed) == 0 || trimmed[0] != '"' {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), errors.New("expected a JSON string")))
		}
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), err))
		}
		v, err := parse(s)
		if err != nil {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), err))
		}
		if _, dup := seen[v]; dup {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate value %q", v)))
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out, nil
}

func decodeStrictTaxYears(rawItems *[]json.RawMessage) ([]int, error) {
	if rawItems == nil {
		return nil, nil
	}
	items := *rawItems
	if len(items) == 0 {
		return nil, contractjson.At("taxYears", errors.New("taxYears must not be empty when specified"))
	}
	out := make([]int, 0, len(items))
	for i, elem := range items {
		trimmed := bytes.Trim(elem, " \t\r\n")
		if len(trimmed) == 0 || string(trimmed) == "null" {
			return nil, contractjson.At("taxYears", contractjson.At(strconv.Itoa(i), errors.New("taxYear must be an integer in 1900..2199")))
		}
		// Reject booleans, strings, floats, scientific notation, and objects/arrays.
		for j := 0; j < len(trimmed); j++ {
			b := trimmed[j]
			if j == 0 && b == '-' {
				continue
			}
			if b < '0' || b > '9' {
				return nil, contractjson.At("taxYears", contractjson.At(strconv.Itoa(i), errors.New("taxYear must be an integer in 1900..2199")))
			}
		}
		y, err := strconv.Atoi(string(trimmed))
		if err != nil || y < visibilityPolicyMinTaxYear || y > visibilityPolicyMaxTaxYear {
			return nil, contractjson.At("taxYears", contractjson.At(strconv.Itoa(i), fmt.Errorf("taxYear must be between %d and %d", visibilityPolicyMinTaxYear, visibilityPolicyMaxTaxYear)))
		}
		out = append(out, y)
	}
	return out, nil
}

func (p *VisibilityPolicy) UnmarshalJSON(raw []byte) error {
	var wire struct {
		SchemaVersion              int                       `json:"schemaVersion"`
		BaseScope                  *ViewScope                `json:"baseScope,omitempty"`
		AllowDomains               *[]json.RawMessage        `json:"allowDomains,omitempty"`
		DenyDomains                *[]json.RawMessage        `json:"denyDomains,omitempty"`
		AllowFieldGroups           *[]json.RawMessage        `json:"allowFieldGroups,omitempty"`
		DenyFieldGroups            *[]json.RawMessage        `json:"denyFieldGroups,omitempty"`
		AllowGraphNodeKinds        *[]json.RawMessage        `json:"allowGraphNodeKinds,omitempty"`
		DenyGraphNodeKinds         *[]json.RawMessage        `json:"denyGraphNodeKinds,omitempty"`
		AllowGraphEdgeKinds        *[]json.RawMessage        `json:"allowGraphEdgeKinds,omitempty"`
		DenyGraphEdgeKinds         *[]json.RawMessage        `json:"denyGraphEdgeKinds,omitempty"`
		AllowHealthFlagCategories  *[]json.RawMessage        `json:"allowHealthFlagCategories,omitempty"`
		DenyHealthFlagCategories   *[]json.RawMessage        `json:"denyHealthFlagCategories,omitempty"`
		AllowDocumentKinds         *[]json.RawMessage        `json:"allowDocumentKinds,omitempty"`
		DenyDocumentKinds          *[]json.RawMessage        `json:"denyDocumentKinds,omitempty"`
		AllowEstateInstrumentKinds *[]json.RawMessage        `json:"allowEstateInstrumentKinds,omitempty"`
		DenyEstateInstrumentKinds  *[]json.RawMessage        `json:"denyEstateInstrumentKinds,omitempty"`
		AllowAdvisorRoles          *[]json.RawMessage        `json:"allowAdvisorRoles,omitempty"`
		DenyAdvisorRoles           *[]json.RawMessage        `json:"denyAdvisorRoles,omitempty"`
		AllowDecisionCategories    *[]json.RawMessage        `json:"allowDecisionCategories,omitempty"`
		DenyDecisionCategories     *[]json.RawMessage        `json:"denyDecisionCategories,omitempty"`
		AllowOtherAssetKinds       *[]json.RawMessage        `json:"allowOtherAssetKinds,omitempty"`
		DenyOtherAssetKinds        *[]json.RawMessage        `json:"denyOtherAssetKinds,omitempty"`
		AllowAssetRefs             *[]json.RawMessage        `json:"allowAssetRefs,omitempty"`
		DenyAssetRefs              *[]json.RawMessage        `json:"denyAssetRefs,omitempty"`
		TaxYears                   *[]json.RawMessage        `json:"taxYears,omitempty"`
		EffectiveRange             *VisibilityEffectiveRange `json:"effectiveRange,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	if wire.SchemaVersion != VisibilityPolicySchemaVersion {
		return contractjson.At("schemaVersion", fmt.Errorf("unsupported visibilityPolicy schemaVersion %d (want %d)", wire.SchemaVersion, VisibilityPolicySchemaVersion))
	}
	var out VisibilityPolicy
	out.SchemaVersion = wire.SchemaVersion
	if wire.BaseScope != nil {
		out.BaseScope = *wire.BaseScope
	}
	var err error
	if out.AllowDomains, err = decodeStrictStringList("allowDomains", wire.AllowDomains, parseVisibilityDomain); err != nil {
		return err
	}
	if out.DenyDomains, err = decodeStrictStringList("denyDomains", wire.DenyDomains, parseVisibilityDomain); err != nil {
		return err
	}
	if out.AllowFieldGroups, err = decodeStrictStringList("allowFieldGroups", wire.AllowFieldGroups, parseVisibilityFieldGroup); err != nil {
		return err
	}
	if out.DenyFieldGroups, err = decodeStrictStringList("denyFieldGroups", wire.DenyFieldGroups, parseVisibilityFieldGroup); err != nil {
		return err
	}
	if out.AllowGraphNodeKinds, err = decodeStrictStringList("allowGraphNodeKinds", wire.AllowGraphNodeKinds, parseGraphNodeKind); err != nil {
		return err
	}
	if out.DenyGraphNodeKinds, err = decodeStrictStringList("denyGraphNodeKinds", wire.DenyGraphNodeKinds, parseGraphNodeKind); err != nil {
		return err
	}
	if out.AllowGraphEdgeKinds, err = decodeStrictStringList("allowGraphEdgeKinds", wire.AllowGraphEdgeKinds, parseGraphEdgeKind); err != nil {
		return err
	}
	if out.DenyGraphEdgeKinds, err = decodeStrictStringList("denyGraphEdgeKinds", wire.DenyGraphEdgeKinds, parseGraphEdgeKind); err != nil {
		return err
	}
	if out.AllowHealthFlagCategories, err = decodeStrictStringList("allowHealthFlagCategories", wire.AllowHealthFlagCategories, parseHealthFlagCategory); err != nil {
		return err
	}
	if out.DenyHealthFlagCategories, err = decodeStrictStringList("denyHealthFlagCategories", wire.DenyHealthFlagCategories, parseHealthFlagCategory); err != nil {
		return err
	}
	if out.AllowDocumentKinds, err = decodeStrictStringList("allowDocumentKinds", wire.AllowDocumentKinds, parseDocumentKind); err != nil {
		return err
	}
	if out.DenyDocumentKinds, err = decodeStrictStringList("denyDocumentKinds", wire.DenyDocumentKinds, parseDocumentKind); err != nil {
		return err
	}
	if out.AllowEstateInstrumentKinds, err = decodeStrictStringList("allowEstateInstrumentKinds", wire.AllowEstateInstrumentKinds, parseEstateInstrumentKind); err != nil {
		return err
	}
	if out.DenyEstateInstrumentKinds, err = decodeStrictStringList("denyEstateInstrumentKinds", wire.DenyEstateInstrumentKinds, parseEstateInstrumentKind); err != nil {
		return err
	}
	if out.AllowAdvisorRoles, err = decodeStrictStringList("allowAdvisorRoles", wire.AllowAdvisorRoles, parseAdvisorRole); err != nil {
		return err
	}
	if out.DenyAdvisorRoles, err = decodeStrictStringList("denyAdvisorRoles", wire.DenyAdvisorRoles, parseAdvisorRole); err != nil {
		return err
	}
	if out.AllowDecisionCategories, err = decodeStrictStringList("allowDecisionCategories", wire.AllowDecisionCategories, parseDecisionCategory); err != nil {
		return err
	}
	if out.DenyDecisionCategories, err = decodeStrictStringList("denyDecisionCategories", wire.DenyDecisionCategories, parseDecisionCategory); err != nil {
		return err
	}
	if out.AllowOtherAssetKinds, err = decodeStrictStringList("allowOtherAssetKinds", wire.AllowOtherAssetKinds, parseOtherAssetKind); err != nil {
		return err
	}
	if out.DenyOtherAssetKinds, err = decodeStrictStringList("denyOtherAssetKinds", wire.DenyOtherAssetKinds, parseOtherAssetKind); err != nil {
		return err
	}
	if out.AllowAssetRefs, err = decodeStrictStringList("allowAssetRefs", wire.AllowAssetRefs, ParseAssetRef); err != nil {
		return err
	}
	if out.DenyAssetRefs, err = decodeStrictStringList("denyAssetRefs", wire.DenyAssetRefs, ParseAssetRef); err != nil {
		return err
	}
	if out.TaxYears, err = decodeStrictTaxYears(wire.TaxYears); err != nil {
		return err
	}
	out.EffectiveRange = wire.EffectiveRange
	*p = out
	return nil
}

// Validate checks all VisibilityPolicy/v1 fields and returns ErrInvalidInput
// with exact RFC 6901 pointers on any violation.
func (p VisibilityPolicy) Validate() error {
	_, err := CompileVisibilityPolicy(p)
	return err
}

// ParseVisibilityPolicyJSON strictly decodes and validates a VisibilityPolicy/v1
// JSON document, enforcing MaxVisibilityPolicyFileBytes and returning
// ErrInvalidInput with exact RFC 6901 pointers on any error.
func ParseVisibilityPolicyJSON(raw []byte) (VisibilityPolicy, error) {
	if len(raw) == 0 {
		return VisibilityPolicy{}, contractjson.Invalid(errors.New("visibility policy JSON must not be empty"))
	}
	if len(raw) > MaxVisibilityPolicyFileBytes {
		return VisibilityPolicy{}, contractjson.Invalid(fmt.Errorf("visibility policy exceeds maximum size of %d bytes", MaxVisibilityPolicyFileBytes))
	}
	var p VisibilityPolicy
	if err := json.Unmarshal(raw, &p); err != nil {
		return VisibilityPolicy{}, contractjson.Invalid(err)
	}
	if err := p.Validate(); err != nil {
		return VisibilityPolicy{}, err
	}
	return p, nil
}

// ParseVisibilityPolicyFile reads and strictly parses a local VisibilityPolicy/v1
// JSON file, enforcing MaxVisibilityPolicyFileBytes (64 KiB), rejecting missing
// files, directories, oversized files, and malformed JSON without ever falling
// back to ViewScopeFull.
func ParseVisibilityPolicyFile(path string) (VisibilityPolicy, error) {
	if strings.TrimSpace(path) == "" {
		return VisibilityPolicy{}, contractjson.Invalid(errors.New("visibility policy file path must be nonempty"))
	}
	f, err := os.Open(path)
	if err != nil {
		return VisibilityPolicy{}, contractjson.Invalid(fmt.Errorf("open visibility policy file: %w", err))
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return VisibilityPolicy{}, contractjson.Invalid(fmt.Errorf("stat visibility policy file: %w", err))
	}
	if info.IsDir() {
		return VisibilityPolicy{}, contractjson.Invalid(errors.New("visibility policy path must be a regular file, not a directory"))
	}
	if info.Mode().IsRegular() && info.Size() > MaxVisibilityPolicyFileBytes {
		return VisibilityPolicy{}, contractjson.Invalid(fmt.Errorf("visibility policy file exceeds maximum size of %d bytes", MaxVisibilityPolicyFileBytes))
	}

	raw, err := io.ReadAll(io.LimitReader(f, MaxVisibilityPolicyFileBytes+1))
	if err != nil {
		return VisibilityPolicy{}, contractjson.Invalid(fmt.Errorf("read visibility policy file: %w", err))
	}
	if len(raw) > MaxVisibilityPolicyFileBytes {
		return VisibilityPolicy{}, contractjson.Invalid(fmt.Errorf("visibility policy file exceeds maximum size of %d bytes", MaxVisibilityPolicyFileBytes))
	}
	return ParseVisibilityPolicyJSON(raw)
}

func parseVisibilityDomain(raw string) (string, error) {
	if _, ok := allVisibilityDomainSet[raw]; !ok {
		return "", fmt.Errorf("unknown visibility domain %q", raw)
	}
	return raw, nil
}

func parseVisibilityFieldGroup(raw string) (VisibilityFieldGroup, error) {
	v := VisibilityFieldGroup(raw)
	if !v.IsValid() {
		return "", fmt.Errorf("unknown visibility field group %q", raw)
	}
	return v, nil
}

func parseGraphNodeKind(raw string) (GraphNodeKind, error) {
	v := GraphNodeKind(raw)
	if !v.IsValid() {
		return "", fmt.Errorf("unknown graph node kind %q", raw)
	}
	return v, nil
}

func parseGraphEdgeKind(raw string) (GraphEdgeKind, error) {
	v := GraphEdgeKind(raw)
	if !v.IsValid() {
		return "", fmt.Errorf("unknown graph edge kind %q", raw)
	}
	return v, nil
}

func parseHealthFlagCategory(raw string) (GraphHealthFlagCategory, error) {
	v := GraphHealthFlagCategory(raw)
	if !v.IsValid() {
		return "", fmt.Errorf("unknown health flag category %q", raw)
	}
	return v, nil
}

func parseDocumentKind(raw string) (DocumentKind, error) {
	v := DocumentKind(raw)
	if !v.IsValid() {
		return "", fmt.Errorf("unknown document kind %q", raw)
	}
	return v, nil
}

func parseEstateInstrumentKind(raw string) (EstateInstrumentKind, error) {
	v := EstateInstrumentKind(raw)
	if !v.IsValid() {
		return "", fmt.Errorf("unknown estate instrument kind %q", raw)
	}
	return v, nil
}

func parseAdvisorRole(raw string) (AdvisorRole, error) {
	v := AdvisorRole(raw)
	if !v.IsValid() {
		return "", fmt.Errorf("unknown advisor role %q", raw)
	}
	return v, nil
}

func parseDecisionCategory(raw string) (DecisionCategory, error) {
	v := DecisionCategory(raw)
	if !v.IsValid() {
		return "", fmt.Errorf("unknown decision category %q", raw)
	}
	return v, nil
}

func parseOtherAssetKind(raw string) (OtherAssetKind, error) {
	v := OtherAssetKind(raw)
	if !v.IsValid() {
		return "", fmt.Errorf("unknown other asset kind %q", raw)
	}
	return v, nil
}

// CompiledVisibilityPolicy is an immutable, normalized evaluator for
// VisibilityPolicy/v1 and the 6 canonical ViewScope presets.
type CompiledVisibilityPolicy struct {
	domains               map[string]struct{}
	fieldGroups           map[VisibilityFieldGroup]struct{}
	graphNodeKinds        map[GraphNodeKind]struct{}
	graphEdgeKinds        map[GraphEdgeKind]struct{}
	healthFlagCategories  map[GraphHealthFlagCategory]struct{}
	documentKinds         map[DocumentKind]struct{}
	estateInstrumentKinds map[EstateInstrumentKind]struct{}
	advisorRoles          map[AdvisorRole]struct{}
	decisionCategories    map[DecisionCategory]struct{}
	otherAssetKinds       map[OtherAssetKind]struct{}

	// AssetRef filter state:
	// - assetRefAllowlistMode == false (denylist mode): all valid refs allowed
	//   except denyAssetRefs.
	// - assetRefAllowlistMode == true (allowlist mode): primary AssetRefs allowed
	//   iff in allowAssetRefs (already minus denyAssetRefs); deniedDocRefs retains
	//   explicitly denied doc:* refs so linked-document rules cannot bypass them.
	assetRefAllowlistMode bool
	allowAssetRefs        map[AssetRef]struct{}
	denyAssetRefs         map[AssetRef]struct{}
	deniedDocRefs         map[AssetRef]struct{}

	taxYearRestricted bool
	taxYears          []int
	taxYearSet        map[int]struct{}

	effectiveRange normalizedEffectiveRange

	digest string
}

func newEmptyCompiledPolicy() *CompiledVisibilityPolicy {
	return &CompiledVisibilityPolicy{
		domains:               make(map[string]struct{}),
		fieldGroups:           make(map[VisibilityFieldGroup]struct{}),
		graphNodeKinds:        make(map[GraphNodeKind]struct{}),
		graphEdgeKinds:        make(map[GraphEdgeKind]struct{}),
		healthFlagCategories:  make(map[GraphHealthFlagCategory]struct{}),
		documentKinds:         make(map[DocumentKind]struct{}),
		estateInstrumentKinds: make(map[EstateInstrumentKind]struct{}),
		advisorRoles:          make(map[AdvisorRole]struct{}),
		decisionCategories:    make(map[DecisionCategory]struct{}),
		otherAssetKinds:       make(map[OtherAssetKind]struct{}),
		allowAssetRefs:        make(map[AssetRef]struct{}),
		denyAssetRefs:         make(map[AssetRef]struct{}),
		deniedDocRefs:         make(map[AssetRef]struct{}),
		taxYearSet:            make(map[int]struct{}),
	}
}

func cloneMap[K comparable](in map[K]struct{}) map[K]struct{} {
	out := make(map[K]struct{}, len(in))
	for k := range in {
		out[k] = struct{}{}
	}
	return out
}

func (p *CompiledVisibilityPolicy) clone() *CompiledVisibilityPolicy {
	if p == nil {
		cp := newEmptyCompiledPolicy()
		cp.finalizeDigest()
		return cp
	}
	cp := &CompiledVisibilityPolicy{
		domains:               cloneMap(p.domains),
		fieldGroups:           cloneMap(p.fieldGroups),
		graphNodeKinds:        cloneMap(p.graphNodeKinds),
		graphEdgeKinds:        cloneMap(p.graphEdgeKinds),
		healthFlagCategories:  cloneMap(p.healthFlagCategories),
		documentKinds:         cloneMap(p.documentKinds),
		estateInstrumentKinds: cloneMap(p.estateInstrumentKinds),
		advisorRoles:          cloneMap(p.advisorRoles),
		decisionCategories:    cloneMap(p.decisionCategories),
		otherAssetKinds:       cloneMap(p.otherAssetKinds),
		assetRefAllowlistMode: p.assetRefAllowlistMode,
		allowAssetRefs:        cloneMap(p.allowAssetRefs),
		denyAssetRefs:         cloneMap(p.denyAssetRefs),
		deniedDocRefs:         cloneMap(p.deniedDocRefs),
		taxYearRestricted:     p.taxYearRestricted,
		taxYears:              slices.Clone(p.taxYears),
		taxYearSet:            cloneMap(p.taxYearSet),
		effectiveRange:        p.effectiveRange,
		digest:                p.digest,
	}
	return cp
}

func buildPresetCompiledPolicy(scope ViewScope) *CompiledVisibilityPolicy {
	cp := newEmptyCompiledPolicy()

	// 1. Domains (30 C0 + 4 non-C0).
	for _, domain := range allVisibilityDomains {
		if scope == ViewScopeFull {
			cp.domains[domain] = struct{}{}
			continue
		}
		if policy, ok := auditDomainScopeDispositions[domain]; ok {
			if disp, ok := policy.forScope(scope); ok && disp.allow {
				cp.domains[domain] = struct{}{}
			}
			continue
		}
		if policy, ok := nonAuditDomainScopeDispositions[domain]; ok {
			if disp, ok := policy.forScope(scope); ok && disp.allow {
				cp.domains[domain] = struct{}{}
			}
		}
	}

	// 2. Field groups (21).
	for fg, disp := range fieldGroupScopeDispositions {
		if disp.allowsPreset(scope) {
			cp.fieldGroups[fg] = struct{}{}
		}
	}

	// 3. GraphNodeKind (11).
	for _, nk := range allGraphNodeKinds {
		var allow bool
		switch nk {
		case GraphNodeEntity, GraphNodeProperty, GraphNodeOtherAsset, GraphNodeDocument, GraphNodeContact:
			allow = true
		case GraphNodeEstateInstrument, GraphNodeAccount, GraphNodeLoan, GraphNodeGrant:
			allow = scope != ViewScopeInsuranceBroker
		case GraphNodePolicy:
			allow = scope != ViewScopeCPA
		case GraphNodeObligation:
			allow = scope == ViewScopeFull || scope == ViewScopeSpouse || scope == ViewScopeExecutor
		}
		if allow {
			cp.graphNodeKinds[nk] = struct{}{}
		}
	}

	// 4. GraphEdgeKind (10).
	for _, ek := range allGraphEdgeKinds {
		var allow bool
		switch ek {
		case GraphEdgeDocumentProvenance, GraphEdgeAdvisorLink:
			allow = true
		case GraphEdgeOwnership, GraphEdgeSecuredBy:
			allow = scope != ViewScopeInsuranceBroker
		case GraphEdgeTrustFunding, GraphEdgeFiduciaryAppointment:
			allow = scope == ViewScopeFull || scope == ViewScopeSpouse || scope == ViewScopeExecutor || scope == ViewScopeEstateAttorney
		case GraphEdgeBeneficiary, GraphEdgeInsuredBy, GraphEdgeInsuresAsset:
			allow = scope != ViewScopeCPA
		case GraphEdgePaymentAutopay:
			allow = scope == ViewScopeFull || scope == ViewScopeSpouse || scope == ViewScopeExecutor
		}
		if allow {
			cp.graphEdgeKinds[ek] = struct{}{}
		}
	}

	// 5. GraphHealthFlagCategory (4).
	for _, cat := range allHealthFlagCategories {
		var allow bool
		switch cat {
		case GraphFlagCategoryOwnership:
			allow = scope == ViewScopeFull || scope == ViewScopeSpouse || scope == ViewScopeExecutor || scope == ViewScopeEstateAttorney
		case GraphFlagCategoryDocuments:
			allow = true
		case GraphFlagCategoryCoverage:
			allow = scope == ViewScopeFull || scope == ViewScopeSpouse || scope == ViewScopeExecutor || scope == ViewScopeInsuranceBroker
		case GraphFlagCategoryContinuity:
			allow = scope == ViewScopeFull || scope == ViewScopeSpouse || scope == ViewScopeExecutor
		}
		if allow {
			cp.healthFlagCategories[cat] = struct{}{}
		}
	}

	// 6. DocumentKind (13).
	for _, dk := range allDocumentKinds {
		var allow bool
		switch scope {
		case ViewScopeFull, ViewScopeSpouse, ViewScopeExecutor:
			allow = true
		case ViewScopeEstateAttorney:
			switch dk {
			case DocumentKindTrust, DocumentKindWill, DocumentKindPOA, DocumentKindDeed, DocumentKindPolicyDec:
				allow = true
			}
		case ViewScopeCPA:
			switch dk {
			case DocumentKind1040, DocumentKindW2, DocumentKindPaystub, DocumentKindCapitalImprovement,
				DocumentKindStatement, DocumentKindTrust, DocumentKindDeed, DocumentKindK1,
				DocumentKind1099, DocumentKindEstimatedTaxReceipt:
				allow = true
			}
		case ViewScopeInsuranceBroker:
			allow = dk == DocumentKindPolicyDec
		}
		if allow {
			cp.documentKinds[dk] = struct{}{}
		}
	}

	// 7. EstateInstrumentKind (5).
	for _, ik := range allEstateInstrKinds {
		var allow bool
		switch scope {
		case ViewScopeFull, ViewScopeSpouse, ViewScopeExecutor, ViewScopeEstateAttorney:
			allow = true
		case ViewScopeCPA:
			allow = ik == EstateInstrumentRevocableTrust || ik == EstateInstrumentIrrevocableTrust
		case ViewScopeInsuranceBroker:
			allow = false
		}
		if allow {
			cp.estateInstrumentKinds[ik] = struct{}{}
		}
	}

	// 8. AdvisorRole (5).
	for _, role := range allAdvisorRoles {
		var allow bool
		switch scope {
		case ViewScopeFull, ViewScopeSpouse, ViewScopeExecutor:
			allow = true
		case ViewScopeEstateAttorney:
			allow = role == AdvisorRoleEstateAttorney
		case ViewScopeCPA:
			allow = role == AdvisorRoleCPA
		case ViewScopeInsuranceBroker:
			allow = role == AdvisorRoleInsurance
		}
		if allow {
			cp.advisorRoles[role] = struct{}{}
		}
	}

	// 9. DecisionCategory (13).
	for _, cat := range allDecisionCategories {
		var allow bool
		switch scope {
		case ViewScopeFull, ViewScopeSpouse:
			allow = true
		case ViewScopeExecutor:
			switch cat {
			case DecisionCategoryEstate, DecisionCategoryInsurance, DecisionCategoryRealEstate, DecisionCategoryCashReserve:
				allow = true
			}
		case ViewScopeEstateAttorney:
			allow = cat == DecisionCategoryEstate
		case ViewScopeCPA:
			allow = cat == DecisionCategoryTax || cat == DecisionCategoryRetirement
		case ViewScopeInsuranceBroker:
			allow = cat == DecisionCategoryInsurance
		}
		if allow {
			cp.decisionCategories[cat] = struct{}{}
		}
	}

	// 10. OtherAssetKind (6).
	for _, okind := range allOtherAssetKinds {
		allow := true
		if scope == ViewScopeInsuranceBroker {
			allow = okind == OtherAssetVehicle || okind == OtherAssetBoat || okind == OtherAssetCollectible
		}
		if allow {
			cp.otherAssetKinds[okind] = struct{}{}
		}
	}

	cp.finalizeDigest()
	return cp
}

// CompileViewScope returns a caller-owned compiled profile for one of the 6
// canonical ViewScope presets, failing closed with ErrInvalidInput at /viewScope
// for unknown or output-only ("custom") scopes.
func CompileViewScope(scope ViewScope) (*CompiledVisibilityPolicy, error) {
	valid, err := ParseViewScope(string(scope))
	if err != nil {
		return nil, err
	}
	cp := *compiledViewScopePresets[valid]
	return &cp, nil
}

func newDenyAllCompiledPolicy() *CompiledVisibilityPolicy {
	cp := newEmptyCompiledPolicy()
	cp.assetRefAllowlistMode = true
	cp.taxYearRestricted = true
	cp.effectiveRange = normalizedEffectiveRange{empty: true}
	cp.finalizeDigest()
	return cp
}

func validateUniqueList[T ~string](field string, list []T, parse func(string) (T, error)) ([]T, error) {
	if len(list) == 0 {
		return nil, nil
	}
	out := make([]T, 0, len(list))
	seen := make(map[T]struct{}, len(list))
	for i, item := range list {
		parsed, err := parse(string(item))
		if err != nil {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), err))
		}
		if _, dup := seen[parsed]; dup {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate value %q", parsed)))
		}
		seen[parsed] = struct{}{}
		out = append(out, parsed)
	}
	return out, nil
}

func applyAllowDeny[T comparable](target map[T]struct{}, allow, deny []T) {
	for _, v := range allow {
		target[v] = struct{}{}
	}
	for _, v := range deny {
		delete(target, v)
	}
}

// CompileVisibilityPolicy strictly validates p and compiles it into an
// immutable CompiledVisibilityPolicy.
//
// Omitted BaseScope ("") starts deny-all (never ViewScopeFull). Explicit deny*
// rules strictly override both allow* and BaseScope.
func CompileVisibilityPolicy(p VisibilityPolicy) (*CompiledVisibilityPolicy, error) {
	if p.SchemaVersion != VisibilityPolicySchemaVersion {
		return nil, contractjson.At("schemaVersion", fmt.Errorf("unsupported visibilityPolicy schemaVersion %d (want %d)", p.SchemaVersion, VisibilityPolicySchemaVersion))
	}

	var cp *CompiledVisibilityPolicy
	if p.BaseScope != "" {
		if err := validateViewScopeValue(p.BaseScope); err != nil {
			return nil, contractjson.At("baseScope", err)
		}
		cp = compiledViewScopePresets[p.BaseScope].clone()
	} else {
		cp = newEmptyCompiledPolicy()
	}

	allowDomains, err := validateUniqueList("allowDomains", p.AllowDomains, parseVisibilityDomain)
	if err != nil {
		return nil, err
	}
	denyDomains, err := validateUniqueList("denyDomains", p.DenyDomains, parseVisibilityDomain)
	if err != nil {
		return nil, err
	}
	applyAllowDeny(cp.domains, allowDomains, denyDomains)

	allowFG, err := validateUniqueList("allowFieldGroups", p.AllowFieldGroups, parseVisibilityFieldGroup)
	if err != nil {
		return nil, err
	}
	denyFG, err := validateUniqueList("denyFieldGroups", p.DenyFieldGroups, parseVisibilityFieldGroup)
	if err != nil {
		return nil, err
	}
	applyAllowDeny(cp.fieldGroups, allowFG, denyFG)

	allowNK, err := validateUniqueList("allowGraphNodeKinds", p.AllowGraphNodeKinds, parseGraphNodeKind)
	if err != nil {
		return nil, err
	}
	denyNK, err := validateUniqueList("denyGraphNodeKinds", p.DenyGraphNodeKinds, parseGraphNodeKind)
	if err != nil {
		return nil, err
	}
	applyAllowDeny(cp.graphNodeKinds, allowNK, denyNK)

	allowEK, err := validateUniqueList("allowGraphEdgeKinds", p.AllowGraphEdgeKinds, parseGraphEdgeKind)
	if err != nil {
		return nil, err
	}
	denyEK, err := validateUniqueList("denyGraphEdgeKinds", p.DenyGraphEdgeKinds, parseGraphEdgeKind)
	if err != nil {
		return nil, err
	}
	applyAllowDeny(cp.graphEdgeKinds, allowEK, denyEK)

	allowHF, err := validateUniqueList("allowHealthFlagCategories", p.AllowHealthFlagCategories, parseHealthFlagCategory)
	if err != nil {
		return nil, err
	}
	denyHF, err := validateUniqueList("denyHealthFlagCategories", p.DenyHealthFlagCategories, parseHealthFlagCategory)
	if err != nil {
		return nil, err
	}
	applyAllowDeny(cp.healthFlagCategories, allowHF, denyHF)

	allowDK, err := validateUniqueList("allowDocumentKinds", p.AllowDocumentKinds, parseDocumentKind)
	if err != nil {
		return nil, err
	}
	denyDK, err := validateUniqueList("denyDocumentKinds", p.DenyDocumentKinds, parseDocumentKind)
	if err != nil {
		return nil, err
	}
	applyAllowDeny(cp.documentKinds, allowDK, denyDK)

	allowIK, err := validateUniqueList("allowEstateInstrumentKinds", p.AllowEstateInstrumentKinds, parseEstateInstrumentKind)
	if err != nil {
		return nil, err
	}
	denyIK, err := validateUniqueList("denyEstateInstrumentKinds", p.DenyEstateInstrumentKinds, parseEstateInstrumentKind)
	if err != nil {
		return nil, err
	}
	applyAllowDeny(cp.estateInstrumentKinds, allowIK, denyIK)

	allowAR, err := validateUniqueList("allowAdvisorRoles", p.AllowAdvisorRoles, parseAdvisorRole)
	if err != nil {
		return nil, err
	}
	denyAR, err := validateUniqueList("denyAdvisorRoles", p.DenyAdvisorRoles, parseAdvisorRole)
	if err != nil {
		return nil, err
	}
	applyAllowDeny(cp.advisorRoles, allowAR, denyAR)

	allowDC, err := validateUniqueList("allowDecisionCategories", p.AllowDecisionCategories, parseDecisionCategory)
	if err != nil {
		return nil, err
	}
	denyDC, err := validateUniqueList("denyDecisionCategories", p.DenyDecisionCategories, parseDecisionCategory)
	if err != nil {
		return nil, err
	}
	applyAllowDeny(cp.decisionCategories, allowDC, denyDC)

	allowOA, err := validateUniqueList("allowOtherAssetKinds", p.AllowOtherAssetKinds, parseOtherAssetKind)
	if err != nil {
		return nil, err
	}
	denyOA, err := validateUniqueList("denyOtherAssetKinds", p.DenyOtherAssetKinds, parseOtherAssetKind)
	if err != nil {
		return nil, err
	}
	applyAllowDeny(cp.otherAssetKinds, allowOA, denyOA)

	allowRefs, err := validateUniqueList("allowAssetRefs", p.AllowAssetRefs, ParseAssetRef)
	if err != nil {
		return nil, err
	}
	denyRefs, err := validateUniqueList("denyAssetRefs", p.DenyAssetRefs, ParseAssetRef)
	if err != nil {
		return nil, err
	}
	if len(allowRefs) > 0 {
		cp.assetRefAllowlistMode = true
		for _, ref := range allowRefs {
			cp.allowAssetRefs[ref] = struct{}{}
		}
		for _, ref := range denyRefs {
			delete(cp.allowAssetRefs, ref)
			if ref.Kind() == AssetRefDoc {
				cp.deniedDocRefs[ref] = struct{}{}
			}
		}
		if len(cp.allowAssetRefs) == 0 {
			cp.deniedDocRefs = make(map[AssetRef]struct{})
		}
	} else {
		for _, ref := range denyRefs {
			cp.denyAssetRefs[ref] = struct{}{}
		}
	}

	if p.TaxYears != nil {
		if len(p.TaxYears) == 0 {
			return nil, contractjson.At("taxYears", errors.New("taxYears must not be empty when specified"))
		}
		cp.taxYearRestricted = true
		years := make([]int, 0, len(p.TaxYears))
		for i, y := range p.TaxYears {
			if y < visibilityPolicyMinTaxYear || y > visibilityPolicyMaxTaxYear {
				return nil, contractjson.At("taxYears", contractjson.At(strconv.Itoa(i), fmt.Errorf("taxYear must be between %d and %d", visibilityPolicyMinTaxYear, visibilityPolicyMaxTaxYear)))
			}
			if _, ok := cp.taxYearSet[y]; !ok {
				cp.taxYearSet[y] = struct{}{}
				years = append(years, y)
			}
		}
		slices.Sort(years)
		cp.taxYears = years
	}

	if p.EffectiveRange != nil {
		rng, err := compileEffectiveRange(p.EffectiveRange)
		if err != nil {
			return nil, contractjson.At("effectiveRange", err)
		}
		cp.effectiveRange = rng
	}

	cp.finalizeDigest()
	return cp, nil
}

// ResolveRequestVisibilityPolicy resolves mutually exclusive request viewScope
// and visibilityPolicy fields against defaultScope. Supplying both fails closed
// with ErrInvalidInput at /visibilityPolicy.
func ResolveRequestVisibilityPolicy(
	scope ViewScope,
	policy *VisibilityPolicy,
	defaultScope ViewScope,
) (*CompiledVisibilityPolicy, error) {
	if scope != "" && policy != nil {
		return nil, contractjson.At("visibilityPolicy", errors.New("visibilityPolicy cannot be specified together with viewScope"))
	}
	if policy != nil {
		compiled, err := CompileVisibilityPolicy(*policy)
		if err != nil {
			return nil, contractjson.At("visibilityPolicy", err)
		}
		return compiled, nil
	}
	resolved, err := ResolveViewScope(scope, defaultScope)
	if err != nil {
		return nil, err
	}
	return CompileViewScope(resolved)
}

func sortedStrings[T ~string](set map[T]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, string(k))
	}
	slices.Sort(out)
	return out
}

func (p *CompiledVisibilityPolicy) effectiveDeniedDocs() map[AssetRef]struct{} {
	if p == nil {
		return nil
	}
	if p.assetRefAllowlistMode {
		return p.deniedDocRefs
	}
	out := make(map[AssetRef]struct{})
	for ref := range p.denyAssetRefs {
		if ref.Kind() == AssetRefDoc {
			out[ref] = struct{}{}
		}
	}
	return out
}

type canonicalVisibilityDigestDoc struct {
	Schema                string   `json:"schema"`
	Domains               []string `json:"domains"`
	FieldGroups           []string `json:"fieldGroups"`
	GraphNodeKinds        []string `json:"graphNodeKinds"`
	GraphEdgeKinds        []string `json:"graphEdgeKinds"`
	HealthFlagCategories  []string `json:"healthFlagCategories"`
	DocumentKinds         []string `json:"documentKinds"`
	EstateInstrumentKinds []string `json:"estateInstrumentKinds"`
	AdvisorRoles          []string `json:"advisorRoles"`
	DecisionCategories    []string `json:"decisionCategories"`
	OtherAssetKinds       []string `json:"otherAssetKinds"`
	AssetRefMode          string   `json:"assetRefMode"`
	AllowAssetRefs        []string `json:"allowAssetRefs"`
	DenyAssetRefs         []string `json:"denyAssetRefs"`
	DeniedDocRefs         []string `json:"deniedDocRefs"`
	TaxYearRestricted     bool     `json:"taxYearRestricted"`
	TaxYears              []int    `json:"taxYears"`
	EffectiveRangeEmpty   bool     `json:"effectiveRangeEmpty"`
	EffectiveFromUTC      string   `json:"effectiveFromUtc,omitempty"`
	EffectiveUntilExclUTC string   `json:"effectiveUntilExclUtc,omitempty"`
}

func (p *CompiledVisibilityPolicy) finalizeDigest() {
	mode := "denylist"
	var allowRefs, denyRefs, deniedDocs []string
	if p.assetRefAllowlistMode {
		mode = "allowlist"
		allowRefs = sortedStrings(p.allowAssetRefs)
		denyRefs = []string{}
		deniedDocs = sortedStrings(p.deniedDocRefs)
	} else {
		allowRefs = []string{}
		denyRefs = sortedStrings(p.denyAssetRefs)
		deniedDocs = []string{}
	}
	taxYears := slices.Clone(p.taxYears)
	if taxYears == nil {
		taxYears = []int{}
	}
	doc := canonicalVisibilityDigestDoc{
		Schema:                "planfi-visibility-policy-v1",
		Domains:               sortedStrings(p.domains),
		FieldGroups:           sortedStrings(p.fieldGroups),
		GraphNodeKinds:        sortedStrings(p.graphNodeKinds),
		GraphEdgeKinds:        sortedStrings(p.graphEdgeKinds),
		HealthFlagCategories:  sortedStrings(p.healthFlagCategories),
		DocumentKinds:         sortedStrings(p.documentKinds),
		EstateInstrumentKinds: sortedStrings(p.estateInstrumentKinds),
		AdvisorRoles:          sortedStrings(p.advisorRoles),
		DecisionCategories:    sortedStrings(p.decisionCategories),
		OtherAssetKinds:       sortedStrings(p.otherAssetKinds),
		AssetRefMode:          mode,
		AllowAssetRefs:        allowRefs,
		DenyAssetRefs:         denyRefs,
		DeniedDocRefs:         deniedDocs,
		TaxYearRestricted:     p.taxYearRestricted,
		TaxYears:              taxYears,
		EffectiveRangeEmpty:   p.effectiveRange.empty,
	}
	if !p.effectiveRange.empty {
		if p.effectiveRange.hasFrom {
			doc.EffectiveFromUTC = p.effectiveRange.fromUTC.UTC().Format(time.RFC3339Nano)
		}
		if p.effectiveRange.hasUntil {
			doc.EffectiveUntilExclUTC = p.effectiveRange.untilExclUTC.UTC().Format(time.RFC3339Nano)
		}
	}
	raw, _ := json.Marshal(doc)
	h := sha256.New()
	h.Write([]byte("planfi-visibility-policy-v1\x00"))
	h.Write(raw)
	p.digest = hex.EncodeToString(h.Sum(nil))
}

// Digest returns the canonical lowercase 64-character hex SHA-256 digest of p's
// normalized effective visibility policy. Returns "" if p is nil.
func (p *CompiledVisibilityPolicy) Digest() string {
	if p == nil {
		return ""
	}
	return p.digest
}

// PresetScope reports whether p is semantically identical to one of the 6
// canonical ViewScope presets, returning that preset and true if so.
func (p *CompiledVisibilityPolicy) PresetScope() (ViewScope, bool) {
	if p == nil {
		return "", false
	}
	scope, ok := presetScopeByDigest[p.digest]
	return scope, ok
}

// IsFull reports whether p is unrestricted ViewScopeFull.
func (p *CompiledVisibilityPolicy) IsFull() bool {
	return p != nil && p.digest == fullPresetDigest
}

// IsRestricted reports whether p is anything other than unrestricted ViewScopeFull.
// A nil policy fails closed as restricted.
func (p *CompiledVisibilityPolicy) IsRestricted() bool {
	return !p.IsFull()
}

// PolicyOmittedDomains returns a freshly allocated, strictly sorted,
// database-independent slice of omission tokens for p. Pure presets return the
// exact C8 ScopePolicyOmittedDomains(preset) slice; custom policies emit denied
// domains, denied field-group tokens, and static policy-shape tokens
// ("asset-ref-subset", "tax-year-window", "effective-date-window") without ever
// echoing raw denyAssetRefs IDs.
func (p *CompiledVisibilityPolicy) PolicyOmittedDomains() []string {
	if p == nil {
		return []string{"all"}
	}
	if preset, ok := p.PresetScope(); ok {
		return ScopePolicyOmittedDomains(preset)
	}
	tokens := make([]string, 0, len(allVisibilityDomains)+len(allVisibilityFieldGroups)+3)
	for _, domain := range allVisibilityDomains {
		if _, ok := p.domains[domain]; !ok {
			tokens = append(tokens, domain)
		}
	}
	for _, fg := range allVisibilityFieldGroups {
		if _, ok := p.fieldGroups[fg]; !ok {
			if disp, ok := fieldGroupScopeDispositions[fg]; ok && disp.omittedToken != "" {
				tokens = append(tokens, disp.omittedToken)
			}
		}
	}
	if p.HasAssetRefFilter() {
		tokens = append(tokens, policyOmittedTokenAssetRefSubset)
	}
	if p.HasTaxYearFilter() {
		tokens = append(tokens, policyOmittedTokenTaxYearWindow)
	}
	if p.HasEffectiveRange() {
		tokens = append(tokens, policyOmittedTokenEffectiveDateWindow)
	}
	if len(tokens) == 0 {
		return []string{}
	}
	slices.Sort(tokens)
	tokens = slices.Compact(tokens)
	return slices.Clip(tokens)
}

func isMapSubset[K comparable](sub, sup map[K]struct{}) bool {
	if len(sub) > len(sup) {
		return false
	}
	for k := range sub {
		if _, ok := sup[k]; !ok {
			return false
		}
	}
	return true
}

func intersectMaps[K comparable](a, b map[K]struct{}) map[K]struct{} {
	if len(a) > len(b) {
		a, b = b, a
	}
	out := make(map[K]struct{}, len(a))
	for k := range a {
		if _, ok := b[k]; ok {
			out[k] = struct{}{}
		}
	}
	return out
}

func unionMaps[K comparable](a, b map[K]struct{}) map[K]struct{} {
	out := make(map[K]struct{}, len(a)+len(b))
	for k := range a {
		out[k] = struct{}{}
	}
	for k := range b {
		out[k] = struct{}{}
	}
	return out
}

// IsSubsetOf reports whether p is at least as restrictive as ceiling across
// every visibility dimension (domains, field groups, node/edge/health/document/
// estate-instrument/advisor/decision/other-asset kinds, asset-ref rules,
// taxYears, and effectiveRange). Returns false if either policy is nil.
func (p *CompiledVisibilityPolicy) IsSubsetOf(ceiling *CompiledVisibilityPolicy) bool {
	if p == nil || ceiling == nil {
		return false
	}
	if !isMapSubset(p.domains, ceiling.domains) ||
		!isMapSubset(p.fieldGroups, ceiling.fieldGroups) ||
		!isMapSubset(p.graphNodeKinds, ceiling.graphNodeKinds) ||
		!isMapSubset(p.graphEdgeKinds, ceiling.graphEdgeKinds) ||
		!isMapSubset(p.healthFlagCategories, ceiling.healthFlagCategories) ||
		!isMapSubset(p.documentKinds, ceiling.documentKinds) ||
		!isMapSubset(p.estateInstrumentKinds, ceiling.estateInstrumentKinds) ||
		!isMapSubset(p.advisorRoles, ceiling.advisorRoles) ||
		!isMapSubset(p.decisionCategories, ceiling.decisionCategories) ||
		!isMapSubset(p.otherAssetKinds, ceiling.otherAssetKinds) {
		return false
	}

	// AssetRef subset check (primary refs + explicit doc:* denials).
	// An empty allowlist denies every primary AssetRef and every document
	// (neither directly allowed nor linked to any allowed primary ref), so it
	// is automatically a subset of any ceiling's AssetRef and doc:* denials.
	if !(p.assetRefAllowlistMode && len(p.allowAssetRefs) == 0) {
		switch {
		case ceiling.assetRefAllowlistMode && p.assetRefAllowlistMode:
			if !isMapSubset(p.allowAssetRefs, ceiling.allowAssetRefs) {
				return false
			}
		case ceiling.assetRefAllowlistMode && !p.assetRefAllowlistMode:
			return false
		case !ceiling.assetRefAllowlistMode && p.assetRefAllowlistMode:
			for ref := range p.allowAssetRefs {
				if _, denied := ceiling.denyAssetRefs[ref]; denied {
					return false
				}
			}
		default:
			if !isMapSubset(ceiling.denyAssetRefs, p.denyAssetRefs) {
				return false
			}
		}
		if !isMapSubset(ceiling.effectiveDeniedDocs(), p.effectiveDeniedDocs()) {
			return false
		}
	}

	// TaxYears subset check.
	if ceiling.taxYearRestricted {
		if !p.taxYearRestricted {
			return false
		}
		if !isMapSubset(p.taxYearSet, ceiling.taxYearSet) {
			return false
		}
	}

	// EffectiveRange subset check.
	if !p.effectiveRange.isSubsetOf(ceiling.effectiveRange) {
		return false
	}

	return true
}

// IntersectVisibilityPolicies computes the monotonic lattice meet a ∩ b,
// returning an immutable policy satisfying Intersect(a,b).IsSubsetOf(a) and
// Intersect(a,b).IsSubsetOf(b) (commutative, associative, idempotent).
// If either input is nil, fails closed to a deny-all policy.
func IntersectVisibilityPolicies(a, b *CompiledVisibilityPolicy) *CompiledVisibilityPolicy {
	if a == nil || b == nil {
		return newDenyAllCompiledPolicy()
	}
	cp := &CompiledVisibilityPolicy{
		domains:               intersectMaps(a.domains, b.domains),
		fieldGroups:           intersectMaps(a.fieldGroups, b.fieldGroups),
		graphNodeKinds:        intersectMaps(a.graphNodeKinds, b.graphNodeKinds),
		graphEdgeKinds:        intersectMaps(a.graphEdgeKinds, b.graphEdgeKinds),
		healthFlagCategories:  intersectMaps(a.healthFlagCategories, b.healthFlagCategories),
		documentKinds:         intersectMaps(a.documentKinds, b.documentKinds),
		estateInstrumentKinds: intersectMaps(a.estateInstrumentKinds, b.estateInstrumentKinds),
		advisorRoles:          intersectMaps(a.advisorRoles, b.advisorRoles),
		decisionCategories:    intersectMaps(a.decisionCategories, b.decisionCategories),
		otherAssetKinds:       intersectMaps(a.otherAssetKinds, b.otherAssetKinds),
		allowAssetRefs:        make(map[AssetRef]struct{}),
		denyAssetRefs:         make(map[AssetRef]struct{}),
		deniedDocRefs:         make(map[AssetRef]struct{}),
		taxYearSet:            make(map[int]struct{}),
	}

	// AssetRef lattice meet.
	switch {
	case a.assetRefAllowlistMode && b.assetRefAllowlistMode:
		cp.assetRefAllowlistMode = true
		cp.allowAssetRefs = intersectMaps(a.allowAssetRefs, b.allowAssetRefs)
		cp.deniedDocRefs = unionMaps(a.deniedDocRefs, b.deniedDocRefs)
	case a.assetRefAllowlistMode && !b.assetRefAllowlistMode:
		cp.assetRefAllowlistMode = true
		for ref := range a.allowAssetRefs {
			if _, denied := b.denyAssetRefs[ref]; !denied {
				cp.allowAssetRefs[ref] = struct{}{}
			}
		}
		cp.deniedDocRefs = unionMaps(a.deniedDocRefs, b.effectiveDeniedDocs())
	case !a.assetRefAllowlistMode && b.assetRefAllowlistMode:
		cp.assetRefAllowlistMode = true
		for ref := range b.allowAssetRefs {
			if _, denied := a.denyAssetRefs[ref]; !denied {
				cp.allowAssetRefs[ref] = struct{}{}
			}
		}
		cp.deniedDocRefs = unionMaps(a.effectiveDeniedDocs(), b.deniedDocRefs)
	default:
		cp.assetRefAllowlistMode = false
		cp.denyAssetRefs = unionMaps(a.denyAssetRefs, b.denyAssetRefs)
	}
	if cp.assetRefAllowlistMode && len(cp.allowAssetRefs) == 0 {
		cp.deniedDocRefs = make(map[AssetRef]struct{})
	}

	// TaxYears lattice meet.
	switch {
	case a.taxYearRestricted && b.taxYearRestricted:
		cp.taxYearRestricted = true
		cp.taxYearSet = intersectMaps(a.taxYearSet, b.taxYearSet)
		cp.taxYears = make([]int, 0, len(cp.taxYearSet))
		for y := range cp.taxYearSet {
			cp.taxYears = append(cp.taxYears, y)
		}
		slices.Sort(cp.taxYears)
	case a.taxYearRestricted:
		cp.taxYearRestricted = true
		cp.taxYearSet = cloneMap(a.taxYearSet)
		cp.taxYears = slices.Clone(a.taxYears)
	case b.taxYearRestricted:
		cp.taxYearRestricted = true
		cp.taxYearSet = cloneMap(b.taxYearSet)
		cp.taxYears = slices.Clone(b.taxYears)
	}

	// EffectiveRange lattice meet.
	cp.effectiveRange = intersectEffectiveRanges(a.effectiveRange, b.effectiveRange)

	cp.finalizeDigest()
	return cp
}

// EnforceVisibilityCeiling returns requested iff requested.IsSubsetOf(ceiling),
// failing closed with ErrScopeWideningDenied on any widening or nil input.
func EnforceVisibilityCeiling(ceiling, requested *CompiledVisibilityPolicy) (*CompiledVisibilityPolicy, error) {
	if ceiling == nil || requested == nil || !requested.IsSubsetOf(ceiling) {
		return nil, ErrScopeWideningDenied
	}
	return requested, nil
}

// AllowsDomain reports whether canonical domain (one of the 32 C0 or non-C0
// VisibilityPolicy/v1 domains) is permitted under p. Unknown domains fail closed.
func (p *CompiledVisibilityPolicy) AllowsDomain(domain string) bool {
	if p == nil {
		return false
	}
	if _, known := allVisibilityDomainSet[domain]; !known {
		return false
	}
	_, ok := p.domains[domain]
	return ok
}

// AllowsAuditDomain reports whether C0 AuditLog domain is permitted under p.
// Unknown domains and non-C0 domains fail closed.
func (p *CompiledVisibilityPolicy) AllowsAuditDomain(domain string) bool {
	if p == nil {
		return false
	}
	if _, known := auditLogSourceByDomain[domain]; !known {
		return false
	}
	_, ok := p.domains[domain]
	return ok
}

// AuditLogCoveredDomains returns the deterministic sorted slice of C0
// auditLogSources domains permitted under p (non-nil empty slice when nil or
// none are permitted).
func (p *CompiledVisibilityPolicy) AuditLogCoveredDomains() []string {
	if p == nil {
		return []string{}
	}
	out := make([]string, 0, len(auditLogSources))
	for _, src := range auditLogSources {
		if _, ok := p.domains[src.domain]; ok {
			out = append(out, src.domain)
		}
	}
	return out
}

// AllowsFieldGroup reports whether VisibilityFieldGroup g is permitted under p.
func (p *CompiledVisibilityPolicy) AllowsFieldGroup(g VisibilityFieldGroup) bool {
	if p == nil || !g.IsValid() {
		return false
	}
	_, ok := p.fieldGroups[g]
	return ok
}

// AllowsGraphNodeKind reports whether GraphNodeKind k is permitted under p.
func (p *CompiledVisibilityPolicy) AllowsGraphNodeKind(k GraphNodeKind) bool {
	if p == nil || !k.IsValid() {
		return false
	}
	_, ok := p.graphNodeKinds[k]
	return ok
}

// AllowsGraphEdgeKind reports whether GraphEdgeKind k is permitted under p.
func (p *CompiledVisibilityPolicy) AllowsGraphEdgeKind(k GraphEdgeKind) bool {
	if p == nil || !k.IsValid() {
		return false
	}
	_, ok := p.graphEdgeKinds[k]
	return ok
}

// AllowsHealthFlagCategory reports whether GraphHealthFlagCategory c is permitted under p.
func (p *CompiledVisibilityPolicy) AllowsHealthFlagCategory(c GraphHealthFlagCategory) bool {
	if p == nil || !c.IsValid() {
		return false
	}
	_, ok := p.healthFlagCategories[c]
	return ok
}

// AllowsDocumentKind reports whether DocumentKind k is permitted under p.
func (p *CompiledVisibilityPolicy) AllowsDocumentKind(k DocumentKind) bool {
	if p == nil || !k.IsValid() {
		return false
	}
	_, ok := p.documentKinds[k]
	return ok
}

// AllowsDocumentRef reports whether a DocumentRef with kind and poaType is
// permitted under p, failing closed on invalid kind/poaType pairings.
func (p *CompiledVisibilityPolicy) AllowsDocumentRef(kind DocumentKind, poaType POAType) bool {
	if p == nil || !kind.IsValid() {
		return false
	}
	if kind == DocumentKindPOA {
		if !poaType.IsValid() {
			return false
		}
	} else if poaType != "" {
		return false
	}
	_, ok := p.documentKinds[kind]
	return ok
}

// AllowsAllDocumentKinds reports whether p permits every canonical DocumentKind.
func (p *CompiledVisibilityPolicy) AllowsAllDocumentKinds() bool {
	if p == nil {
		return false
	}
	return len(p.documentKinds) == len(allDocumentKinds)
}

// AllowsEstateInstrument reports whether EstateInstrumentKind k is permitted under p.
func (p *CompiledVisibilityPolicy) AllowsEstateInstrument(k EstateInstrumentKind) bool {
	if p == nil || !k.IsValid() {
		return false
	}
	_, ok := p.estateInstrumentKinds[k]
	return ok
}

// AllowsAdvisorContact reports whether AdvisorRole r is permitted under p.
func (p *CompiledVisibilityPolicy) AllowsAdvisorContact(r AdvisorRole) bool {
	if p == nil || !r.IsValid() {
		return false
	}
	_, ok := p.advisorRoles[r]
	return ok
}

// AllowsDecisionRecord reports whether DecisionCategory c is permitted under p.
func (p *CompiledVisibilityPolicy) AllowsDecisionRecord(c DecisionCategory) bool {
	if p == nil || !c.IsValid() {
		return false
	}
	_, ok := p.decisionCategories[c]
	return ok
}

// AllowsOtherAsset reports whether OtherAssetKind k is permitted under p.
func (p *CompiledVisibilityPolicy) AllowsOtherAsset(k OtherAssetKind) bool {
	if p == nil || !k.IsValid() {
		return false
	}
	_, ok := p.otherAssetKinds[k]
	return ok
}

// AllowsAssetRef reports whether canonical AssetRef ref is permitted under p's
// allowAssetRefs/denyAssetRefs filter. Invalid AssetRefs fail closed (false).
func (p *CompiledVisibilityPolicy) AllowsAssetRef(ref AssetRef) bool {
	if p == nil {
		return false
	}
	canon, err := ParseAssetRef(string(ref))
	if err != nil {
		return false
	}
	if p.assetRefAllowlistMode {
		_, ok := p.allowAssetRefs[canon]
		return ok
	}
	_, denied := p.denyAssetRefs[canon]
	return !denied
}

// HasAssetRefFilter reports whether p constrains visibility via allowAssetRefs
// or denyAssetRefs.
func (p *CompiledVisibilityPolicy) HasAssetRefFilter() bool {
	if p == nil {
		return false
	}
	return p.assetRefAllowlistMode || len(p.denyAssetRefs) > 0
}

// HasAllowAssetRefs reports whether p operates in explicit allowAssetRefs mode.
func (p *CompiledVisibilityPolicy) HasAllowAssetRefs() bool {
	return p != nil && p.assetRefAllowlistMode
}

// IsAssetRefExplicitlyAllowed reports whether p is in allowlist mode and canon
// is present in effective allowAssetRefs.
func (p *CompiledVisibilityPolicy) IsAssetRefExplicitlyAllowed(ref AssetRef) bool {
	if p == nil || !p.assetRefAllowlistMode {
		return false
	}
	canon, err := ParseAssetRef(string(ref))
	if err != nil {
		return false
	}
	_, ok := p.allowAssetRefs[canon]
	return ok
}

// IsDocumentRefExplicitlyDenied reports whether docRef (doc:<id>) is explicitly
// denied via denyAssetRefs under either allowlist or denylist mode.
func (p *CompiledVisibilityPolicy) IsDocumentRefExplicitlyDenied(docRef AssetRef) bool {
	if p == nil {
		return true
	}
	canon, err := ParseAssetRef(string(docRef))
	if err != nil {
		return true
	}
	if p.assetRefAllowlistMode {
		if len(p.allowAssetRefs) == 0 {
			return true
		}
		_, denied := p.deniedDocRefs[canon]
		return denied
	}
	_, denied := p.denyAssetRefs[canon]
	return denied
}

// HasTaxYearFilter reports whether p restricts tax years.
func (p *CompiledVisibilityPolicy) HasTaxYearFilter() bool {
	return p != nil && p.taxYearRestricted
}

// TaxYears returns a freshly allocated sorted copy of p's allowed tax years
// (nil when unrestricted, non-nil empty slice for an empty intersection).
func (p *CompiledVisibilityPolicy) TaxYears() []int {
	if p == nil || !p.taxYearRestricted {
		return nil
	}
	if len(p.taxYears) == 0 {
		return []int{}
	}
	return slices.Clone(p.taxYears)
}

// AllowsTaxYear reports whether civil tax year (1900..2199) is permitted under p.
func (p *CompiledVisibilityPolicy) AllowsTaxYear(year int) bool {
	if p == nil || year < visibilityPolicyMinTaxYear || year > visibilityPolicyMaxTaxYear {
		return false
	}
	if !p.taxYearRestricted {
		return true
	}
	_, ok := p.taxYearSet[year]
	return ok
}

// HasEffectiveRange reports whether p constrains timestamps/civil dates via effectiveRange.
func (p *CompiledVisibilityPolicy) HasEffectiveRange() bool {
	return p != nil && p.effectiveRange.active()
}

// EffectiveRangeBounds returns p's normalized half-open UTC interval
// [from, untilExcl) along with presence flags and whether an intersection
// collapsed the range to empty.
func (p *CompiledVisibilityPolicy) EffectiveRangeBounds() (from time.Time, hasFrom bool, untilExcl time.Time, hasUntil bool, empty bool) {
	if p == nil {
		return time.Time{}, false, time.Time{}, false, true
	}
	r := p.effectiveRange
	return r.fromUTC, r.hasFrom, r.untilExclUTC, r.hasUntil, r.empty
}

// AllowsTimestamp reports whether instant t falls within p's effectiveRange.
func (p *CompiledVisibilityPolicy) AllowsTimestamp(t time.Time) bool {
	if p == nil || t.IsZero() {
		return false
	}
	r := p.effectiveRange
	if r.empty {
		return false
	}
	utc := t.UTC()
	if r.hasFrom && utc.Before(r.fromUTC) {
		return false
	}
	if r.hasUntil && !utc.Before(r.untilExclUTC) {
		return false
	}
	return true
}

// AllowsCivilDate reports whether strict civil date YYYY-MM-DD falls wholly
// within p's effectiveRange.
func (p *CompiledVisibilityPolicy) AllowsCivilDate(date string) bool {
	if p == nil {
		return false
	}
	if err := storage.ValidateEffectiveAt(date); err != nil {
		return false
	}
	r := p.effectiveRange
	if !r.active() {
		return true
	}
	if r.empty {
		return false
	}
	d, err := time.Parse("2006-01-02", date)
	if err != nil {
		return false
	}
	dayStart := d.UTC()
	dayEndExcl := dayStart.AddDate(0, 0, 1)
	if r.hasFrom && dayStart.Before(r.fromUTC) {
		return false
	}
	if r.hasUntil && dayEndExcl.After(r.untilExclUTC) {
		return false
	}
	return true
}

func isTaxSpecificDocumentKind(kind DocumentKind) bool {
	switch kind {
	case DocumentKind1040,
		DocumentKindW2,
		DocumentKindPaystub,
		DocumentKindK1,
		DocumentKind1099,
		DocumentKindEstimatedTaxReceipt:
		return true
	default:
		return false
	}
}

func isLowerHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')) {
			return false
		}
	}
	return true
}
