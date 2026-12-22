package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// OwnershipEstatePacketSchemaVersion is the current schemaVersion for
// OwnershipPacket and EstatePacket payloads in PacketExport/v1.
const OwnershipEstatePacketSchemaVersion = 1

// OwnershipPacketRequest configures a read-only single-snapshot OwnershipPacket
// build as of civil date AsOf under an optional ViewScope (defaulting to
// ViewScopeEstateAttorney when omitted).
type OwnershipPacketRequest struct {
	AsOf                   string         `json:"asOf"`
	ViewScope              ViewScope      `json:"viewScope,omitempty"`
	RealEstateMarketValues map[string]USD `json:"realEstateMarketValues,omitempty"`
}

// UnmarshalJSON strictly decodes an OwnershipPacketRequest JSON object,
// rejecting unknown fields, duplicate keys, missing required asOf, explicit
// null values, and blank/invalid viewScope values with RFC 6901 pointers.
func (r *OwnershipPacketRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                   string          `json:"asOf"`
		ViewScope              *ViewScope      `json:"viewScope,omitempty"`
		RealEstateMarketValues json.RawMessage `json:"realEstateMarketValues,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	marketValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	var scope ViewScope
	if wire.ViewScope != nil {
		scope = *wire.ViewScope
	}
	decoded := OwnershipPacketRequest{
		AsOf:                   wire.AsOf,
		ViewScope:              scope,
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
// ViewScopeEstateAttorney.
func (r OwnershipPacketRequest) EffectiveViewScope() ViewScope {
	if r.ViewScope == "" {
		return ViewScopeEstateAttorney
	}
	return r.ViewScope
}

// Validate checks all OwnershipPacketRequest invariants without mutating r.
func (r OwnershipPacketRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a defensive copy with cloned maps.
func (r OwnershipPacketRequest) Canonical() (OwnershipPacketRequest, error) {
	if err := validateInsurancePolicyCivilDate("asOf", r.AsOf); err != nil {
		return OwnershipPacketRequest{}, contractjson.At("asOf", err)
	}
	if r.ViewScope != "" {
		if _, err := ParseViewScope(string(r.ViewScope)); err != nil {
			return OwnershipPacketRequest{}, err
		}
	}
	marketValues, err := validateRiskSlugUSDMap("realEstateMarketValues", r.RealEstateMarketValues)
	if err != nil {
		return OwnershipPacketRequest{}, err
	}
	return OwnershipPacketRequest{
		AsOf:                   r.AsOf,
		ViewScope:              r.ViewScope,
		RealEstateMarketValues: marketValues,
	}, nil
}

// EstatePacketRequest configures a read-only single-snapshot EstatePacket build
// as of civil date AsOf under an optional ViewScope (defaulting to
// ViewScopeEstateAttorney when omitted).
type EstatePacketRequest struct {
	AsOf                   string         `json:"asOf"`
	ViewScope              ViewScope      `json:"viewScope,omitempty"`
	RealEstateMarketValues map[string]USD `json:"realEstateMarketValues,omitempty"`
}

// UnmarshalJSON strictly decodes an EstatePacketRequest JSON object, rejecting
// unknown fields, duplicate keys, missing required asOf, explicit null values,
// and blank/invalid viewScope values with RFC 6901 pointers.
func (r *EstatePacketRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                   string          `json:"asOf"`
		ViewScope              *ViewScope      `json:"viewScope,omitempty"`
		RealEstateMarketValues json.RawMessage `json:"realEstateMarketValues,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	marketValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	var scope ViewScope
	if wire.ViewScope != nil {
		scope = *wire.ViewScope
	}
	decoded := EstatePacketRequest{
		AsOf:                   wire.AsOf,
		ViewScope:              scope,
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
// ViewScopeEstateAttorney.
func (r EstatePacketRequest) EffectiveViewScope() ViewScope {
	if r.ViewScope == "" {
		return ViewScopeEstateAttorney
	}
	return r.ViewScope
}

// Validate checks all EstatePacketRequest invariants without mutating r.
func (r EstatePacketRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a defensive copy with cloned maps.
func (r EstatePacketRequest) Canonical() (EstatePacketRequest, error) {
	if err := validateInsurancePolicyCivilDate("asOf", r.AsOf); err != nil {
		return EstatePacketRequest{}, contractjson.At("asOf", err)
	}
	if r.ViewScope != "" {
		if _, err := ParseViewScope(string(r.ViewScope)); err != nil {
			return EstatePacketRequest{}, err
		}
	}
	marketValues, err := validateRiskSlugUSDMap("realEstateMarketValues", r.RealEstateMarketValues)
	if err != nil {
		return EstatePacketRequest{}, err
	}
	return EstatePacketRequest{
		AsOf:                   r.AsOf,
		ViewScope:              r.ViewScope,
		RealEstateMarketValues: marketValues,
	}, nil
}

// PacketEntityRow describes one visible household entity in ownership and
// estate packets.
type PacketEntityRow struct {
	ID          string              `json:"id"`
	Ref         AssetRef            `json:"ref"`
	Kind        HouseholdEntityKind `json:"kind"`
	DisplayName string              `json:"displayName"`
}

func (r *PacketEntityRow) UnmarshalJSON(raw []byte) error {
	type wire PacketEntityRow
	return contractjson.Object(raw, (*wire)(r))
}

// PacketShareRow pairs an entity reference and display name with an exact
// integer basis-point share and its exact formatted percentage (e.g., 5000 bps
// -> "50.00%").
type PacketShareRow struct {
	EntityRef  AssetRef            `json:"entityRef"`
	EntityName string              `json:"entityName"`
	EntityKind HouseholdEntityKind `json:"entityKind,omitempty"`
	Bps        int                 `json:"bps"`
	Percent    string              `json:"percent"`
}

func (r *PacketShareRow) UnmarshalJSON(raw []byte) error {
	type wire PacketShareRow
	return contractjson.Object(raw, (*wire)(r))
}

// PacketTitlingSummary summarizes an OwnershipTitle with resolved display names
// in canonical AssetRef order.
type PacketTitlingSummary struct {
	Kind          OwnershipTitleKind `json:"kind"`
	HolderRefs    []AssetRef         `json:"holderRefs"`
	HolderNames   []string           `json:"holderNames"`
	CustodianRef  AssetRef           `json:"custodianRef,omitempty"`
	CustodianName string             `json:"custodianName,omitempty"`
}

func (s *PacketTitlingSummary) UnmarshalJSON(raw []byte) error {
	type wire PacketTitlingSummary
	return contractjson.Object(raw, (*wire)(s))
}

// PacketAppointmentRow represents one fiduciary appointment on an
// EstateInstrument ordered by role and integer priority.
type PacketAppointmentRow struct {
	Role       EstateAppointmentRole `json:"role"`
	Priority   int                   `json:"priority"`
	EntityRef  AssetRef              `json:"entityRef"`
	EntityName string                `json:"entityName"`
	WardRef    AssetRef              `json:"wardRef,omitempty"`
	WardName   string                `json:"wardName,omitempty"`
}

func (r *PacketAppointmentRow) UnmarshalJSON(raw []byte) error {
	type wire PacketAppointmentRow
	return contractjson.Object(raw, (*wire)(r))
}

// PacketInstrumentRow summarizes one scope-permitted EstateInstrument and its
// priority-ordered fiduciary succession schedule.
type PacketInstrumentRow struct {
	ID           string                 `json:"id"`
	Kind         EstateInstrumentKind   `json:"kind"`
	SubjectRefs  []AssetRef             `json:"subjectRefs"`
	SubjectNames []string               `json:"subjectNames"`
	Appointments []PacketAppointmentRow `json:"appointments"`
}

func (r *PacketInstrumentRow) UnmarshalJSON(raw []byte) error {
	type wire PacketInstrumentRow
	return contractjson.Object(raw, (*wire)(r))
}

// PacketAssetTitlingRow records an asset's current vs. target titling,
// trust-funding status, exact-bps owners, transfer evidence, verification date,
// and matching OwnershipAudit finding codes.
type PacketAssetTitlingRow struct {
	AssetRef                 AssetRef                    `json:"assetRef"`
	AssetKind                string                      `json:"assetKind"`
	AssetLabel               string                      `json:"assetLabel"`
	Valuation                *Balance                    `json:"valuation,omitempty"`
	CurrentTitling           PacketTitlingSummary        `json:"currentTitling"`
	TargetTitling            PacketTitlingSummary        `json:"targetTitling"`
	FundingStatus            OwnershipFundingStatus      `json:"fundingStatus"`
	Owners                   []PacketShareRow            `json:"owners"`
	BeneficiaryApplicability BeneficiaryApplicability    `json:"beneficiaryApplicability"`
	TransferEvidence         TransferEvidence            `json:"transferEvidence"`
	VerifiedAsOf             string                      `json:"verifiedAsOf,omitempty"`
	FindingCodes             []OwnershipAuditFindingCode `json:"findingCodes"`
}

func (r *PacketAssetTitlingRow) UnmarshalJSON(raw []byte) error {
	type wire PacketAssetTitlingRow
	return contractjson.Object(raw, (*wire)(r))
}

// PacketBeneficiaryRow records exact-bps primary and contingent beneficiary
// designations from either an OwnershipEdge or an InsurancePolicy.
type PacketBeneficiaryRow struct {
	AssetRef      AssetRef                 `json:"assetRef"`
	AssetKind     string                   `json:"assetKind"`
	AssetLabel    string                   `json:"assetLabel"`
	Source        string                   `json:"source"`
	Applicability BeneficiaryApplicability `json:"applicability"`
	Primary       []PacketShareRow         `json:"primary"`
	Contingent    []PacketShareRow         `json:"contingent"`
}

func (r *PacketBeneficiaryRow) UnmarshalJSON(raw []byte) error {
	type wire PacketBeneficiaryRow
	return contractjson.Object(raw, (*wire)(r))
}

// PacketDocumentRow pairs a ViewScope-redacted ProjectedDocumentRef (with local
// URI stripped on all restricted scopes) with its evaluated freshness status
// ("current", "unverified", or "expired").
type PacketDocumentRow struct {
	Document ProjectedDocumentRef `json:"document"`
	Status   string               `json:"status"`
}

func (r *PacketDocumentRow) UnmarshalJSON(raw []byte) error {
	type wire PacketDocumentRow
	return contractjson.Object(raw, (*wire)(r))
}

// PacketPropertyDeedRow summarizes one real estate property's titling status
// and linked deed documents without utility, autopay, checking, or cost-basis
// details.
type PacketPropertyDeedRow struct {
	PropertyID       string                 `json:"propertyId"`
	PropertyRef      AssetRef               `json:"propertyRef"`
	Name             string                 `json:"name"`
	Kind             string                 `json:"kind"`
	PurchaseDate     string                 `json:"purchaseDate"`
	Valuation        Balance                `json:"valuation"`
	HasOwnershipEdge bool                   `json:"hasOwnershipEdge"`
	CurrentTitling   *PacketTitlingSummary  `json:"currentTitling,omitempty"`
	TargetTitling    *PacketTitlingSummary  `json:"targetTitling,omitempty"`
	FundingStatus    OwnershipFundingStatus `json:"fundingStatus,omitempty"`
	TransferEvidence TransferEvidence       `json:"transferEvidence,omitempty"`
	VerifiedAsOf     string                 `json:"verifiedAsOf,omitempty"`
	DeedDocuments    []PacketDocumentRow    `json:"deedDocuments"`
	HasActiveDeed    bool                   `json:"hasActiveDeed"`
}

func (r *PacketPropertyDeedRow) UnmarshalJSON(raw []byte) error {
	type wire PacketPropertyDeedRow
	return contractjson.Object(raw, (*wire)(r))
}

// PacketInsuranceRow summarizes an insurance policy's ownership, insured
// entity, coverage amounts, and exact-bps beneficiaries for estate review.
// PolicyNumber is emitted only when ScopeAllowsInsurancePolicyNumber(scope) is
// true (omitted under estate_attorney and insurance_broker).
type PacketInsuranceRow struct {
	PolicyID                string              `json:"policyId"`
	PolicyRef               AssetRef            `json:"policyRef"`
	Kind                    InsurancePolicyKind `json:"kind"`
	Carrier                 string              `json:"carrier"`
	PolicyNumber            string              `json:"policyNumber,omitempty"`
	EmployerSponsored       bool                `json:"employerSponsored"`
	InsuredEntityRef        AssetRef            `json:"insuredEntityRef"`
	InsuredEntityName       string              `json:"insuredEntityName"`
	OwnerEntityRef          AssetRef            `json:"ownerEntityRef"`
	OwnerEntityName         string              `json:"ownerEntityName"`
	LinkedAssetRef          string              `json:"linkedAssetRef,omitempty"`
	CoverageAmount          USD                 `json:"coverageAmount"`
	Deductible              USD                 `json:"deductible"`
	AnnualPremium           USD                 `json:"annualPremium"`
	RenewalDate             string              `json:"renewalDate"`
	TermEndDate             string              `json:"termEndDate,omitempty"`
	Status                  string              `json:"status"`
	PrimaryBeneficiaries    []PacketShareRow    `json:"primaryBeneficiaries"`
	ContingentBeneficiaries []PacketShareRow    `json:"contingentBeneficiaries"`
}

func (r *PacketInsuranceRow) UnmarshalJSON(raw []byte) error {
	type wire PacketInsuranceRow
	return contractjson.Object(raw, (*wire)(r))
}

// OwnershipPacket is the deterministic read-only ownership topology packet
// containing the scoped HouseholdGraph, pure-Go SVG diagram, exact-bps
// entity/instrument/asset-titling/beneficiary tables, and OwnershipAudit
// findings.
type OwnershipPacket struct {
	SchemaVersion     int                     `json:"schemaVersion"`
	AsOf              string                  `json:"asOf"`
	ScopeMeta         ScopeProjectionMeta     `json:"scopeMeta"`
	Completeness      GraphCompleteness       `json:"completeness"`
	Graph             HouseholdGraphResult    `json:"graph"`
	SVG               string                  `json:"svg"`
	Entities          []PacketEntityRow       `json:"entities"`
	EstateInstruments []PacketInstrumentRow   `json:"estateInstruments"`
	AssetTitling      []PacketAssetTitlingRow `json:"assetTitling"`
	Beneficiaries     []PacketBeneficiaryRow  `json:"beneficiaries"`
	OwnershipAudit    OwnershipAuditResult    `json:"ownershipAudit"`
}

func (p *OwnershipPacket) UnmarshalJSON(raw []byte) error {
	type wire OwnershipPacket
	return contractjson.Object(raw, (*wire)(p))
}

// EstatePacket is the deterministic read-only estate-attorney review packet
// containing the scoped HouseholdGraph + SVG, trust-funding audit table,
// OwnershipAudit findings, full fiduciary succession schedule, real estate
// deeds and property titling status, insurance policy ownership and
// beneficiaries (without policyNumber under estate_attorney), estate document
// checklist (URI stripped), and estate_attorney advisor contacts (notes
// stripped).
type EstatePacket struct {
	SchemaVersion     int                       `json:"schemaVersion"`
	AsOf              string                    `json:"asOf"`
	ScopeMeta         ScopeProjectionMeta       `json:"scopeMeta"`
	Completeness      GraphCompleteness         `json:"completeness"`
	Graph             HouseholdGraphResult      `json:"graph"`
	SVG               string                    `json:"svg"`
	TrustFundingAudit []PacketAssetTitlingRow   `json:"trustFundingAudit"`
	OwnershipAudit    OwnershipAuditResult      `json:"ownershipAudit"`
	EstateInstruments []PacketInstrumentRow     `json:"estateInstruments"`
	PropertyDeeds     []PacketPropertyDeedRow   `json:"propertyDeeds"`
	InsurancePolicies []PacketInsuranceRow      `json:"insurancePolicies"`
	DocumentChecklist []PacketDocumentRow       `json:"documentChecklist"`
	AdvisorContacts   []ProjectedAdvisorContact `json:"advisorContacts"`
}

func (p *EstatePacket) UnmarshalJSON(raw []byte) error {
	type wire EstatePacket
	return contractjson.Object(raw, (*wire)(p))
}

// BuildOwnershipPacket constructs a deterministic, scope-enforced
// OwnershipPacket inside one read-only h.db.View snapshot, defaulting
// ViewScope to ViewScopeEstateAttorney when omitted.
func (h *Household) BuildOwnershipPacket(
	ctx context.Context,
	req OwnershipPacketRequest,
) (OwnershipPacket, error) {
	canon, err := req.Canonical()
	if err != nil {
		return OwnershipPacket{}, err
	}
	scope := canon.EffectiveViewScope()
	res, err := transaction(ctx, h.db.View, func(tx household.Reader) (OwnershipPacket, error) {
		return buildOwnershipPacketTx(ctx, tx, canon)
	})
	if err != nil {
		return OwnershipPacket{}, SanitizeErrorForScope(scope, err)
	}
	return res, nil
}

// buildOwnershipPacketTx builds an OwnershipPacket inside an existing read-only
// household transaction so unified packet dispatchers can reuse one consistent
// snapshot without opening a second transaction.
func buildOwnershipPacketTx(
	ctx context.Context,
	tx household.Reader,
	req OwnershipPacketRequest,
) (OwnershipPacket, error) {
	if err := ctx.Err(); err != nil {
		return OwnershipPacket{}, err
	}
	if tx == nil {
		return OwnershipPacket{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return OwnershipPacket{}, err
	}
	scope, err := ResolveViewScope(canon.ViewScope, ViewScopeEstateAttorney)
	if err != nil {
		return OwnershipPacket{}, err
	}
	res, err := assembleOwnershipPacketTx(ctx, tx, canon, scope)
	if err != nil {
		return OwnershipPacket{}, SanitizeErrorForScope(scope, err)
	}
	return res, nil
}

// BuildEstatePacket constructs a deterministic, scope-enforced EstatePacket
// inside one read-only h.db.View snapshot, defaulting ViewScope to
// ViewScopeEstateAttorney when omitted.
func (h *Household) BuildEstatePacket(
	ctx context.Context,
	req EstatePacketRequest,
) (EstatePacket, error) {
	canon, err := req.Canonical()
	if err != nil {
		return EstatePacket{}, err
	}
	scope := canon.EffectiveViewScope()
	res, err := transaction(ctx, h.db.View, func(tx household.Reader) (EstatePacket, error) {
		return buildEstatePacketTx(ctx, tx, canon)
	})
	if err != nil {
		return EstatePacket{}, SanitizeErrorForScope(scope, err)
	}
	return res, nil
}

// buildEstatePacketTx builds an EstatePacket inside an existing read-only
// household transaction so unified packet dispatchers can reuse one consistent
// snapshot without opening a second transaction.
func buildEstatePacketTx(
	ctx context.Context,
	tx household.Reader,
	req EstatePacketRequest,
) (EstatePacket, error) {
	if err := ctx.Err(); err != nil {
		return EstatePacket{}, err
	}
	if tx == nil {
		return EstatePacket{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return EstatePacket{}, err
	}
	scope, err := ResolveViewScope(canon.ViewScope, ViewScopeEstateAttorney)
	if err != nil {
		return EstatePacket{}, err
	}
	res, err := assembleEstatePacketTx(ctx, tx, canon, scope)
	if err != nil {
		return EstatePacket{}, SanitizeErrorForScope(scope, err)
	}
	return res, nil
}

type ownershipEstateBase struct {
	graph            HouseholdGraphResult
	svg              string
	entities         map[AssetRef]HouseholdEntity
	entityRows       []PacketEntityRow
	instrumentRows   []PacketInstrumentRow
	visibleNodesByID map[string]GraphNode
	visibleRefs      map[AssetRef]struct{}
	edgesByAssetRef  map[AssetRef]OwnershipEdge
	policiesAsOf     []InsurancePolicy
	ownershipAudit   OwnershipAuditResult
	findingsByRef    map[AssetRef][]OwnershipAuditFindingCode
	assetTitlingRows []PacketAssetTitlingRow
	beneficiaryRows  []PacketBeneficiaryRow
}

func assembleOwnershipEstateBaseTx(
	ctx context.Context,
	tx household.Reader,
	asOf string,
	scope ViewScope,
	realEstateMarketValues map[string]USD,
) (ownershipEstateBase, error) {
	graph, err := householdGraphTx(ctx, tx, HouseholdGraphRequest{
		AsOf:                   asOf,
		ViewScope:              scope,
		RealEstateMarketValues: realEstateMarketValues,
	})
	if err != nil {
		return ownershipEstateBase{}, err
	}
	svg, err := RenderHouseholdGraphSVG(graph)
	if err != nil {
		return ownershipEstateBase{}, err
	}

	visibleNodesByID := make(map[string]GraphNode, len(graph.Nodes))
	visibleRefs := make(map[AssetRef]struct{}, len(graph.Nodes))
	for _, node := range graph.Nodes {
		visibleNodesByID[node.ID] = node
		if ref, err := ParseAssetRef(node.ID); err == nil {
			visibleRefs[ref] = struct{}{}
		}
	}

	entities, err := loadHouseholdEntitiesAsOf(ctx, tx, asOf)
	if err != nil {
		return ownershipEstateBase{}, err
	}
	entityRows := buildPacketEntityRows(entities)

	var instrumentRows []PacketInstrumentRow
	if ScopeAllowsGraphNodeKind(scope, string(GraphNodeEstateInstrument)) {
		instruments, err := loadEstateInstrumentsAsOf(ctx, tx, asOf)
		if err != nil {
			return ownershipEstateBase{}, err
		}
		instrumentRows = buildPacketInstrumentRows(instruments, entities, scope)
	} else {
		instrumentRows = []PacketInstrumentRow{}
	}

	edgesByAssetRef := make(map[AssetRef]OwnershipEdge)
	if scope != ViewScopeInsuranceBroker {
		allEdges, err := loadOwnershipEdgesAsOf(ctx, tx, asOf)
		if err != nil {
			return ownershipEstateBase{}, err
		}
		for ref, edge := range allEdges {
			if !scopeAllowsPacketOwnershipEdge(scope, ref, edge, visibleNodesByID) {
				continue
			}
			edgesByAssetRef[ref] = edge
		}
	}

	var policiesAsOf []InsurancePolicy
	if ScopeAllowsGraphNodeKind(scope, string(GraphNodePolicy)) {
		policiesAsOf, _, _, err = loadRiskPoliciesAsOfTx(tx, asOf)
		if err != nil {
			return ownershipEstateBase{}, err
		}
	}

	ownershipAudit, findingsByRef, err := buildScopedOwnershipAuditTx(
		ctx, tx, scope, visibleNodesByID, edgesByAssetRef,
	)
	if err != nil {
		return ownershipEstateBase{}, err
	}

	assetTitlingRows := buildPacketAssetTitlingRows(
		edgesByAssetRef, entities, visibleNodesByID, findingsByRef,
	)
	beneficiaryRows := buildPacketBeneficiaryRows(
		scope, edgesByAssetRef, policiesAsOf, entities, visibleNodesByID,
	)

	return ownershipEstateBase{
		graph:            graph,
		svg:              svg,
		entities:         entities,
		entityRows:       entityRows,
		instrumentRows:   instrumentRows,
		visibleNodesByID: visibleNodesByID,
		visibleRefs:      visibleRefs,
		edgesByAssetRef:  edgesByAssetRef,
		policiesAsOf:     policiesAsOf,
		ownershipAudit:   ownershipAudit,
		findingsByRef:    findingsByRef,
		assetTitlingRows: assetTitlingRows,
		beneficiaryRows:  beneficiaryRows,
	}, nil
}

func assembleOwnershipPacketTx(
	ctx context.Context,
	tx household.Reader,
	req OwnershipPacketRequest,
	scope ViewScope,
) (OwnershipPacket, error) {
	base, err := assembleOwnershipEstateBaseTx(ctx, tx, req.AsOf, scope, req.RealEstateMarketValues)
	if err != nil {
		return OwnershipPacket{}, err
	}
	return OwnershipPacket{
		SchemaVersion:     OwnershipEstatePacketSchemaVersion,
		AsOf:              req.AsOf,
		ScopeMeta:         base.graph.ScopeMeta,
		Completeness:      base.graph.Completeness,
		Graph:             base.graph,
		SVG:               base.svg,
		Entities:          base.entityRows,
		EstateInstruments: base.instrumentRows,
		AssetTitling:      base.assetTitlingRows,
		Beneficiaries:     base.beneficiaryRows,
		OwnershipAudit:    base.ownershipAudit,
	}, nil
}

func assembleEstatePacketTx(
	ctx context.Context,
	tx household.Reader,
	req EstatePacketRequest,
	scope ViewScope,
) (EstatePacket, error) {
	base, err := assembleOwnershipEstateBaseTx(ctx, tx, req.AsOf, scope, req.RealEstateMarketValues)
	if err != nil {
		return EstatePacket{}, err
	}
	endOfAsOfDay, err := endOfCivilUTCDay(req.AsOf)
	if err != nil {
		return EstatePacket{}, contractjson.At("asOf", err)
	}

	eligibleDocs, err := loadEligibleCheckDocuments(ctx, tx, req.AsOf, endOfAsOfDay)
	if err != nil {
		return EstatePacket{}, err
	}
	documentChecklist := buildEstateDocumentChecklist(eligibleDocs, scope, base.visibleRefs)

	sq := storage.AsOfQuery{EffectiveDate: req.AsOf}
	activeProperties, err := loadActiveRealEstatePropertiesAsOf(tx, sq, req.AsOf, req.RealEstateMarketValues)
	if err != nil {
		return EstatePacket{}, err
	}
	propertyDeeds, err := buildEstatePropertyDeedRows(
		activeProperties,
		req.RealEstateMarketValues,
		base.edgesByAssetRef,
		base.entities,
		documentChecklist,
	)
	if err != nil {
		return EstatePacket{}, err
	}

	insurancePolicies, err := buildEstateInsuranceRows(
		scope,
		req.AsOf,
		base.policiesAsOf,
		base.entities,
		base.visibleNodesByID,
	)
	if err != nil {
		return EstatePacket{}, err
	}

	contacts, err := loadAdvisorContactsAsOf(ctx, tx, req.AsOf)
	if err != nil {
		return EstatePacket{}, err
	}
	advisorContacts := buildEstateAdvisorContacts(contacts, scope, base.visibleRefs)

	return EstatePacket{
		SchemaVersion:     OwnershipEstatePacketSchemaVersion,
		AsOf:              req.AsOf,
		ScopeMeta:         base.graph.ScopeMeta,
		Completeness:      base.graph.Completeness,
		Graph:             base.graph,
		SVG:               base.svg,
		TrustFundingAudit: base.assetTitlingRows,
		OwnershipAudit:    base.ownershipAudit,
		EstateInstruments: base.instrumentRows,
		PropertyDeeds:     propertyDeeds,
		InsurancePolicies: insurancePolicies,
		DocumentChecklist: documentChecklist,
		AdvisorContacts:   advisorContacts,
	}, nil
}

func buildPacketEntityRows(entities map[AssetRef]HouseholdEntity) []PacketEntityRow {
	rows := make([]PacketEntityRow, 0, len(entities))
	for ref, ent := range entities {
		rows = append(rows, PacketEntityRow{
			ID:          ent.ID,
			Ref:         ref,
			Kind:        ent.Kind,
			DisplayName: ent.DisplayName,
		})
	}
	slices.SortFunc(rows, func(a, b PacketEntityRow) int {
		return CompareAssetRef(a.Ref, b.Ref)
	})
	return rows
}

func buildPacketInstrumentRows(
	instruments []EstateInstrument,
	entities map[AssetRef]HouseholdEntity,
	scope ViewScope,
) []PacketInstrumentRow {
	rows := make([]PacketInstrumentRow, 0, len(instruments))
	allowAppointments := ScopeAllowsEstateAppointments(scope)
	for _, inst := range instruments {
		if !ScopeAllowsEstateInstrument(scope, inst.Kind) {
			continue
		}
		subjectRefs := slices.Clone(inst.SubjectRefs)
		SortAssetRefs(subjectRefs)
		subjectNames := make([]string, 0, len(subjectRefs))
		for _, ref := range subjectRefs {
			subjectNames = append(subjectNames, resolveEntityDisplayName(ref, entities))
		}
		appts := make([]PacketAppointmentRow, 0, len(inst.Appointments))
		if allowAppointments {
			for _, appt := range inst.Appointments {
				row := PacketAppointmentRow{
					Role:       appt.Role,
					Priority:   appt.Priority,
					EntityRef:  appt.EntityRef,
					EntityName: resolveEntityDisplayName(appt.EntityRef, entities),
					WardRef:    appt.WardRef,
				}
				if appt.WardRef != "" {
					row.WardName = resolveEntityDisplayName(appt.WardRef, entities)
				}
				appts = append(appts, row)
			}
			slices.SortFunc(appts, func(a, b PacketAppointmentRow) int {
				return cmp.Or(
					strings.Compare(string(a.Role), string(b.Role)),
					cmp.Compare(a.Priority, b.Priority),
					CompareAssetRef(a.EntityRef, b.EntityRef),
					CompareAssetRef(a.WardRef, b.WardRef),
				)
			})
		}
		rows = append(rows, PacketInstrumentRow{
			ID:           inst.ID,
			Kind:         inst.Kind,
			SubjectRefs:  subjectRefs,
			SubjectNames: subjectNames,
			Appointments: appts,
		})
	}
	slices.SortFunc(rows, func(a, b PacketInstrumentRow) int {
		return cmp.Or(
			cmp.Compare(estateInstrumentSortRank(a.Kind), estateInstrumentSortRank(b.Kind)),
			strings.Compare(a.ID, b.ID),
		)
	})
	return rows
}

func estateInstrumentSortRank(kind EstateInstrumentKind) int {
	switch kind {
	case EstateInstrumentRevocableTrust:
		return 0
	case EstateInstrumentIrrevocableTrust:
		return 1
	case EstateInstrumentWill:
		return 2
	case EstateInstrumentFinPOA:
		return 3
	case EstateInstrumentMedPOA:
		return 4
	default:
		return 5
	}
}

func scopeAllowsPacketOwnershipEdge(
	scope ViewScope,
	ref AssetRef,
	edge OwnershipEdge,
	visibleNodesByID map[string]GraphNode,
) bool {
	if scope == ViewScopeInsuranceBroker {
		return false
	}
	if scope == ViewScopeCPA && ref.Kind() != AssetRefProperty && !edge.CurrentTitling.IsTrust() {
		return false
	}
	if _, ok := visibleNodesByID[ref.String()]; ok {
		return true
	}
	nodeKind, ok := assetRefKindToGraphNodeKind(ref.Kind())
	if !ok {
		return false
	}
	return ScopeAllowsGraphNodeKind(scope, string(nodeKind))
}

func assetRefKindToGraphNodeKind(kind AssetRefKind) (GraphNodeKind, bool) {
	switch kind {
	case AssetRefAccount:
		return GraphNodeAccount, true
	case AssetRefProperty:
		return GraphNodeProperty, true
	case AssetRefPolicy:
		return GraphNodePolicy, true
	case AssetRefGrant:
		return GraphNodeGrant, true
	case AssetRefOther:
		return GraphNodeOtherAsset, true
	default:
		return "", false
	}
}

func buildScopedOwnershipAuditTx(
	ctx context.Context,
	tx household.Reader,
	scope ViewScope,
	visibleNodesByID map[string]GraphNode,
	edgesByAssetRef map[AssetRef]OwnershipEdge,
) (OwnershipAuditResult, map[AssetRef][]OwnershipAuditFindingCode, error) {
	findingsByRef := make(map[AssetRef][]OwnershipAuditFindingCode)
	if !ScopeAllowsHealthFlagCategory(scope, string(GraphFlagCategoryOwnership)) {
		return OwnershipAuditResult{
			Complete:       false,
			AssetsReviewed: 0,
			Findings:       []OwnershipAuditFinding{},
		}, findingsByRef, nil
	}

	rawAudit, err := auditHouseholdOwnershipTx(ctx, tx)
	if err != nil {
		return OwnershipAuditResult{}, nil, err
	}

	reviewedSet := make(map[AssetRef]struct{})
	for id, node := range visibleNodesByID {
		switch node.Kind {
		case GraphNodeAccount, GraphNodeProperty, GraphNodePolicy, GraphNodeGrant, GraphNodeOtherAsset:
			if ref, err := ParseAssetRef(id); err == nil && ref.Kind().IsAsset() {
				reviewedSet[ref] = struct{}{}
			}
		}
	}
	for ref := range edgesByAssetRef {
		reviewedSet[ref] = struct{}{}
	}

	scopedFindings := make([]OwnershipAuditFinding, 0, len(rawAudit.Findings))
	incomplete := false
	for _, f := range rawAudit.Findings {
		if _, ok := reviewedSet[f.Ref]; !ok {
			continue
		}
		scopedFindings = append(scopedFindings, f)
		if ownershipFindingMakesAuditIncomplete(f.Code) {
			incomplete = true
		}
	}
	scopedFindings = CanonicalizeOwnershipAuditFindings(scopedFindings)

	for _, f := range scopedFindings {
		codes := findingsByRef[f.Ref]
		if !slices.Contains(codes, f.Code) {
			findingsByRef[f.Ref] = append(codes, f.Code)
		}
	}

	return OwnershipAuditResult{
		Complete:       len(reviewedSet) > 0 && !incomplete,
		AssetsReviewed: len(reviewedSet),
		Findings:       scopedFindings,
	}, findingsByRef, nil
}

func ownershipFindingMakesAuditIncomplete(code OwnershipAuditFindingCode) bool {
	switch code {
	case OwnershipFindingMissingEdge,
		OwnershipFindingUnresolvedAsset,
		OwnershipFindingUnverifiedTitle,
		OwnershipFindingMissingPrimary,
		OwnershipFindingMissingContingent,
		OwnershipFindingDesignationUnverified,
		OwnershipFindingTransferUnknown:
		return true
	default:
		return false
	}
}

func buildPacketAssetTitlingRows(
	edgesByAssetRef map[AssetRef]OwnershipEdge,
	entities map[AssetRef]HouseholdEntity,
	visibleNodesByID map[string]GraphNode,
	findingsByRef map[AssetRef][]OwnershipAuditFindingCode,
) []PacketAssetTitlingRow {
	rows := make([]PacketAssetTitlingRow, 0, len(edgesByAssetRef))
	for ref, edge := range edgesByAssetRef {
		label := ref.String()
		var valPtr *Balance
		if node, ok := visibleNodesByID[ref.String()]; ok {
			if node.Label != "" {
				label = node.Label
			}
			if node.Valuation != nil {
				v := *node.Valuation
				valPtr = &v
			}
		}
		findingCodes := slices.Clone(findingsByRef[ref])
		if findingCodes == nil {
			findingCodes = []OwnershipAuditFindingCode{}
		}
		rows = append(rows, PacketAssetTitlingRow{
			AssetRef:                 ref,
			AssetKind:                string(ref.Kind()),
			AssetLabel:               label,
			Valuation:                valPtr,
			CurrentTitling:           buildPacketTitlingSummary(edge.CurrentTitling, entities),
			TargetTitling:            buildPacketTitlingSummary(edge.TargetTitling, entities),
			FundingStatus:            edge.FundingStatus,
			Owners:                   buildPacketShareRowsFromOwnership(edge.Owners, entities),
			BeneficiaryApplicability: edge.Beneficiaries.EffectiveApplicability(),
			TransferEvidence:         edge.EffectiveTransferEvidence(),
			VerifiedAsOf:             edge.VerifiedAsOf,
			FindingCodes:             findingCodes,
		})
	}
	slices.SortFunc(rows, func(a, b PacketAssetTitlingRow) int {
		return CompareAssetRef(a.AssetRef, b.AssetRef)
	})
	return rows
}

func buildPacketBeneficiaryRows(
	scope ViewScope,
	edgesByAssetRef map[AssetRef]OwnershipEdge,
	policiesAsOf []InsurancePolicy,
	entities map[AssetRef]HouseholdEntity,
	visibleNodesByID map[string]GraphNode,
) []PacketBeneficiaryRow {
	if !ScopeAllowsGraphEdgeKind(scope, string(GraphEdgeBeneficiary)) {
		return []PacketBeneficiaryRow{}
	}
	rows := make([]PacketBeneficiaryRow, 0)

	for ref, edge := range edgesByAssetRef {
		eff := edge.Beneficiaries.EffectiveApplicability()
		if eff != BeneficiaryApplicabilityDesignated && len(edge.Beneficiaries.Primary) == 0 && len(edge.Beneficiaries.Contingent) == 0 {
			continue
		}
		label := ref.String()
		if node, ok := visibleNodesByID[ref.String()]; ok && node.Label != "" {
			label = node.Label
		}
		rows = append(rows, PacketBeneficiaryRow{
			AssetRef:      ref,
			AssetKind:     string(ref.Kind()),
			AssetLabel:    label,
			Source:        "ownership_edge",
			Applicability: eff,
			Primary:       buildPacketShareRowsFromOwnership(edge.Beneficiaries.Primary, entities),
			Contingent:    buildPacketShareRowsFromOwnership(edge.Beneficiaries.Contingent, entities),
		})
	}

	for _, policy := range policiesAsOf {
		if policy.Beneficiaries == nil {
			continue
		}
		ref, err := policy.Ref()
		if err != nil {
			continue
		}
		node, ok := visibleNodesByID[ref.String()]
		if !ok {
			continue
		}
		label := node.Label
		if label == "" {
			label = ref.String()
		}
		rows = append(rows, PacketBeneficiaryRow{
			AssetRef:      ref,
			AssetKind:     string(AssetRefPolicy),
			AssetLabel:    label,
			Source:        "insurance_policy",
			Applicability: BeneficiaryApplicabilityDesignated,
			Primary:       buildPacketShareRowsFromPolicy(policy.Beneficiaries.Primary, entities),
			Contingent:    buildPacketShareRowsFromPolicy(policy.Beneficiaries.Contingent, entities),
		})
	}

	slices.SortFunc(rows, func(a, b PacketBeneficiaryRow) int {
		return cmp.Or(
			CompareAssetRef(a.AssetRef, b.AssetRef),
			strings.Compare(a.Source, b.Source),
		)
	})
	return rows
}

func isEstateChecklistDocumentKind(kind DocumentKind) bool {
	switch kind {
	case DocumentKindTrust,
		DocumentKindWill,
		DocumentKindPOA,
		DocumentKindDeed,
		DocumentKindPolicyDec:
		return true
	default:
		return false
	}
}

func buildEstateDocumentChecklist(
	eligibleDocs []evaluatedCheckDocument,
	scope ViewScope,
	visibleRefs map[AssetRef]struct{},
) []PacketDocumentRow {
	rows := make([]PacketDocumentRow, 0)
	seen := make(map[string]struct{})
	for _, entry := range eligibleDocs {
		if !isEstateChecklistDocumentKind(entry.doc.Kind) {
			continue
		}
		if _, dup := seen[entry.doc.ID]; dup {
			continue
		}
		proj, ok := RedactDocumentRef(entry.doc, scope, visibleRefs)
		if !ok {
			continue
		}
		seen[entry.doc.ID] = struct{}{}
		rows = append(rows, PacketDocumentRow{
			Document: proj,
			Status:   classifyEvaluatedDocStatus(entry),
		})
	}
	slices.SortFunc(rows, func(a, b PacketDocumentRow) int {
		return cmp.Or(
			strings.Compare(string(a.Document.Kind), string(b.Document.Kind)),
			strings.Compare(a.Document.ID, b.Document.ID),
		)
	})
	return rows
}

func buildEstatePropertyDeedRows(
	activeProperties []RealEstateProperty,
	marketValues map[string]USD,
	edgesByAssetRef map[AssetRef]OwnershipEdge,
	entities map[AssetRef]HouseholdEntity,
	checklist []PacketDocumentRow,
) ([]PacketPropertyDeedRow, error) {
	deedsByPropRef := make(map[AssetRef][]PacketDocumentRow)
	for _, item := range checklist {
		if item.Document.Kind != DocumentKindDeed {
			continue
		}
		for _, linked := range item.Document.LinkedRefs {
			if linked.Kind() == AssetRefProperty {
				deedsByPropRef[linked] = append(deedsByPropRef[linked], item)
			}
		}
	}

	rows := make([]PacketPropertyDeedRow, 0, len(activeProperties))
	for _, prop := range activeProperties {
		propRef, err := FormatAssetRef(AssetRefProperty, prop.ID)
		if err != nil {
			return nil, err
		}
		var val Balance
		if mv, ok := marketValues[prop.ID]; ok {
			val = KnownBalance(mv)
		}
		deeds := slices.Clone(deedsByPropRef[propRef])
		if deeds == nil {
			deeds = []PacketDocumentRow{}
		}
		slices.SortFunc(deeds, func(a, b PacketDocumentRow) int {
			return strings.Compare(a.Document.ID, b.Document.ID)
		})
		hasActiveDeed := false
		for _, d := range deeds {
			if d.Status != "expired" {
				hasActiveDeed = true
				break
			}
		}

		row := PacketPropertyDeedRow{
			PropertyID:    prop.ID,
			PropertyRef:   propRef,
			Name:          prop.Name,
			Kind:          prop.Kind,
			PurchaseDate:  prop.PurchaseDate,
			Valuation:     val,
			DeedDocuments: deeds,
			HasActiveDeed: hasActiveDeed,
		}
		if edge, ok := edgesByAssetRef[propRef]; ok {
			cur := buildPacketTitlingSummary(edge.CurrentTitling, entities)
			tgt := buildPacketTitlingSummary(edge.TargetTitling, entities)
			row.HasOwnershipEdge = true
			row.CurrentTitling = &cur
			row.TargetTitling = &tgt
			row.FundingStatus = edge.FundingStatus
			row.TransferEvidence = edge.EffectiveTransferEvidence()
			row.VerifiedAsOf = edge.VerifiedAsOf
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b PacketPropertyDeedRow) int {
		return strings.Compare(a.PropertyID, b.PropertyID)
	})
	return rows, nil
}

func buildEstateInsuranceRows(
	scope ViewScope,
	asOf string,
	policies []InsurancePolicy,
	entities map[AssetRef]HouseholdEntity,
	visibleNodesByID map[string]GraphNode,
) ([]PacketInsuranceRow, error) {
	if !ScopeAllowsGraphNodeKind(scope, string(GraphNodePolicy)) {
		return []PacketInsuranceRow{}, nil
	}
	allowPolicyNumber := ScopeAllowsInsurancePolicyNumber(scope)
	allowBeneficiaries := ScopeAllowsGraphEdgeKind(scope, string(GraphEdgeBeneficiary))

	rows := make([]PacketInsuranceRow, 0, len(policies))
	for _, policy := range policies {
		policyRef, err := policy.Ref()
		if err != nil {
			return nil, err
		}
		if _, ok := visibleNodesByID[policyRef.String()]; !ok {
			continue
		}
		insuredRef, err := FormatAssetRef(AssetRefEntity, policy.InsuredEntityID)
		if err != nil {
			return nil, err
		}
		ownerRef, err := FormatAssetRef(AssetRefEntity, policy.OwnerEntityID)
		if err != nil {
			return nil, err
		}
		status := "active"
		if isInsurancePolicyExpired(policy, asOf) {
			status = "expired"
		}
		linkedAsset := ""
		if policy.LinkedAssetRef != "" {
			if _, ok := visibleNodesByID[policy.LinkedAssetRef]; ok {
				linkedAsset = policy.LinkedAssetRef
			}
		}
		primary := []PacketShareRow{}
		contingent := []PacketShareRow{}
		if allowBeneficiaries && policy.Beneficiaries != nil {
			primary = buildPacketShareRowsFromPolicy(policy.Beneficiaries.Primary, entities)
			contingent = buildPacketShareRowsFromPolicy(policy.Beneficiaries.Contingent, entities)
		}
		row := PacketInsuranceRow{
			PolicyID:                policy.ID,
			PolicyRef:               policyRef,
			Kind:                    policy.Kind,
			Carrier:                 policy.Carrier,
			EmployerSponsored:       policy.EmployerSponsored,
			InsuredEntityRef:        insuredRef,
			InsuredEntityName:       resolveEntityDisplayName(insuredRef, entities),
			OwnerEntityRef:          ownerRef,
			OwnerEntityName:         resolveEntityDisplayName(ownerRef, entities),
			LinkedAssetRef:          linkedAsset,
			CoverageAmount:          policy.CoverageAmount,
			Deductible:              policy.Deductible,
			AnnualPremium:           policy.AnnualPremium,
			RenewalDate:             policy.RenewalDate,
			TermEndDate:             policy.TermEndDate,
			Status:                  status,
			PrimaryBeneficiaries:    primary,
			ContingentBeneficiaries: contingent,
		}
		if allowPolicyNumber {
			row.PolicyNumber = policy.PolicyNumber
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b PacketInsuranceRow) int {
		return cmp.Or(
			strings.Compare(string(a.Kind), string(b.Kind)),
			strings.Compare(a.PolicyID, b.PolicyID),
		)
	})
	return rows, nil
}

func buildEstateAdvisorContacts(
	contacts []AdvisorContact,
	scope ViewScope,
	visibleRefs map[AssetRef]struct{},
) []ProjectedAdvisorContact {
	rows := make([]ProjectedAdvisorContact, 0)
	for _, contact := range contacts {
		if contact.Role != AdvisorRoleEstateAttorney {
			continue
		}
		proj, ok := RedactAdvisorContact(contact, scope, visibleRefs)
		if !ok {
			continue
		}
		rows = append(rows, proj)
	}
	slices.SortFunc(rows, func(a, b ProjectedAdvisorContact) int {
		return strings.Compare(a.ID, b.ID)
	})
	return rows
}

func buildPacketTitlingSummary(
	title OwnershipTitle,
	entities map[AssetRef]HouseholdEntity,
) PacketTitlingSummary {
	canon := title.Canonical()
	holderRefs := slices.Clone(canon.HolderRefs)
	if holderRefs == nil {
		holderRefs = []AssetRef{}
	}
	holderNames := make([]string, 0, len(holderRefs))
	for _, ref := range holderRefs {
		holderNames = append(holderNames, resolveEntityDisplayName(ref, entities))
	}
	summary := PacketTitlingSummary{
		Kind:         canon.Kind,
		HolderRefs:   holderRefs,
		HolderNames:  holderNames,
		CustodianRef: canon.CustodianRef,
	}
	if canon.CustodianRef != "" {
		summary.CustodianName = resolveEntityDisplayName(canon.CustodianRef, entities)
	}
	return summary
}

func buildPacketShareRowsFromOwnership(
	shares []OwnershipShare,
	entities map[AssetRef]HouseholdEntity,
) []PacketShareRow {
	rows := make([]PacketShareRow, 0, len(shares))
	for _, share := range shares {
		var kind HouseholdEntityKind
		if ent, ok := entities[share.EntityRef]; ok {
			kind = ent.Kind
		}
		rows = append(rows, PacketShareRow{
			EntityRef:  share.EntityRef,
			EntityName: resolveEntityDisplayName(share.EntityRef, entities),
			EntityKind: kind,
			Bps:        share.Bps,
			Percent:    formatGraphBpsPercent(share.Bps),
		})
	}
	slices.SortFunc(rows, func(a, b PacketShareRow) int {
		return CompareAssetRef(a.EntityRef, b.EntityRef)
	})
	return rows
}

func buildPacketShareRowsFromPolicy(
	shares []PolicyBeneficiaryShare,
	entities map[AssetRef]HouseholdEntity,
) []PacketShareRow {
	rows := make([]PacketShareRow, 0, len(shares))
	for _, share := range shares {
		ref, err := FormatAssetRef(AssetRefEntity, share.EntityID)
		if err != nil {
			continue
		}
		var kind HouseholdEntityKind
		if ent, ok := entities[ref]; ok {
			kind = ent.Kind
		}
		rows = append(rows, PacketShareRow{
			EntityRef:  ref,
			EntityName: resolveEntityDisplayName(ref, entities),
			EntityKind: kind,
			Bps:        share.Bps,
			Percent:    formatGraphBpsPercent(share.Bps),
		})
	}
	slices.SortFunc(rows, func(a, b PacketShareRow) int {
		return CompareAssetRef(a.EntityRef, b.EntityRef)
	})
	return rows
}

func resolveEntityDisplayName(ref AssetRef, entities map[AssetRef]HouseholdEntity) string {
	if ent, ok := entities[ref]; ok && ent.DisplayName != "" {
		return ent.DisplayName
	}
	return ref.String()
}
