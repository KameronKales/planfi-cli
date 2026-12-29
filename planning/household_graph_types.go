package planning

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// HouseholdGraphSchemaVersion is the current schemaVersion for HouseholdGraph/v1.
const HouseholdGraphSchemaVersion = 1

// GraphNodeKind identifies the canonical type of a node in HouseholdGraph/v1.
type GraphNodeKind string

const (
	GraphNodeEntity           GraphNodeKind = "entity"
	GraphNodeEstateInstrument GraphNodeKind = "estate_instrument"
	GraphNodeAccount          GraphNodeKind = "account"
	GraphNodeProperty         GraphNodeKind = "property"
	GraphNodeLoan             GraphNodeKind = "loan"
	GraphNodePolicy           GraphNodeKind = "policy"
	GraphNodeGrant            GraphNodeKind = "grant"
	GraphNodeOtherAsset       GraphNodeKind = "other_asset"
	GraphNodeDocument         GraphNodeKind = "document"
	GraphNodeContact          GraphNodeKind = "contact"
	GraphNodeObligation       GraphNodeKind = "obligation"
)

// IsValid reports whether k is one of the 11 canonical GraphNodeKind values.
func (k GraphNodeKind) IsValid() bool {
	switch k {
	case GraphNodeEntity,
		GraphNodeEstateInstrument,
		GraphNodeAccount,
		GraphNodeProperty,
		GraphNodeLoan,
		GraphNodePolicy,
		GraphNodeGrant,
		GraphNodeOtherAsset,
		GraphNodeDocument,
		GraphNodeContact,
		GraphNodeObligation:
		return true
	default:
		return false
	}
}

// IDPrefix returns the canonical node ID prefix for k (e.g., "entity",
// "instrument", "account", "property", "loan", "policy", "grant", "other",
// "doc", "contact", "obligation"), or "" if k is invalid.
func (k GraphNodeKind) IDPrefix() string {
	switch k {
	case GraphNodeEntity:
		return string(AssetRefEntity)
	case GraphNodeEstateInstrument:
		return "instrument"
	case GraphNodeAccount:
		return string(AssetRefAccount)
	case GraphNodeProperty:
		return string(AssetRefProperty)
	case GraphNodeLoan:
		return "loan"
	case GraphNodePolicy:
		return string(AssetRefPolicy)
	case GraphNodeGrant:
		return string(AssetRefGrant)
	case GraphNodeOtherAsset:
		return string(AssetRefOther)
	case GraphNodeDocument:
		return string(AssetRefDoc)
	case GraphNodeContact:
		return "contact"
	case GraphNodeObligation:
		return "obligation"
	default:
		return ""
	}
}

// String returns the canonical wire string for k.
func (k GraphNodeKind) String() string { return string(k) }

// MarshalJSON encodes k as a JSON string, rejecting invalid kinds.
func (k GraphNodeKind) MarshalJSON() ([]byte, error) {
	if !k.IsValid() {
		return nil, contractjson.Invalid(fmt.Errorf("unknown graph node kind %q", k))
	}
	return json.Marshal(string(k))
}

// UnmarshalJSON strictly decodes a canonical GraphNodeKind string.
func (k *GraphNodeKind) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return contractjson.Invalid(errors.New("graph node kind must be a JSON string"))
	}
	var raw string
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return contractjson.Invalid(err)
	}
	v := GraphNodeKind(raw)
	if !v.IsValid() {
		return contractjson.Invalid(fmt.Errorf("unknown graph node kind %q", raw))
	}
	*k = v
	return nil
}

// FormatGraphNodeID constructs a canonical lossless graph node ID encoded as
// "<prefix>:<encoded-id>" using the exact AssetRef percent-encoding rules from
// planning/asset_ref.go (ASCII [A-Za-z0-9._~-] literal, all other UTF-8 bytes
// encoded as uppercase %HH).
func FormatGraphNodeID(kind GraphNodeKind, id string) (string, error) {
	prefix := kind.IDPrefix()
	if prefix == "" {
		return "", contractjson.Invalid(fmt.Errorf("unknown graph node kind %q", kind))
	}
	if err := validateAssetRefID(id); err != nil {
		return "", contractjson.Invalid(err)
	}
	var b strings.Builder
	b.Grow(len(prefix) + 1 + len(id))
	b.WriteString(prefix)
	b.WriteByte(':')
	for i := 0; i < len(id); i++ {
		c := id[i]
		if isAssetRefUnreserved(c) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(upperHexDigits[c>>4])
			b.WriteByte(upperHexDigits[c&0x0F])
		}
	}
	return b.String(), nil
}

// GraphEdgeKind identifies the canonical relationship kind of an edge in
// HouseholdGraph/v1.
type GraphEdgeKind string

const (
	GraphEdgeOwnership            GraphEdgeKind = "ownership"
	GraphEdgeTrustFunding         GraphEdgeKind = "trust_funding"
	GraphEdgeFiduciaryAppointment GraphEdgeKind = "fiduciary_appointment"
	GraphEdgeBeneficiary          GraphEdgeKind = "beneficiary"
	GraphEdgeInsuredBy            GraphEdgeKind = "insured_by"
	GraphEdgeInsuresAsset         GraphEdgeKind = "insures_asset"
	GraphEdgeSecuredBy            GraphEdgeKind = "secured_by"
	GraphEdgePaymentAutopay       GraphEdgeKind = "payment_autopay"
	GraphEdgeDocumentProvenance   GraphEdgeKind = "document_provenance"
	GraphEdgeAdvisorLink          GraphEdgeKind = "advisor_link"
)

// IsValid reports whether k is one of the 10 canonical GraphEdgeKind values.
func (k GraphEdgeKind) IsValid() bool {
	switch k {
	case GraphEdgeOwnership,
		GraphEdgeTrustFunding,
		GraphEdgeFiduciaryAppointment,
		GraphEdgeBeneficiary,
		GraphEdgeInsuredBy,
		GraphEdgeInsuresAsset,
		GraphEdgeSecuredBy,
		GraphEdgePaymentAutopay,
		GraphEdgeDocumentProvenance,
		GraphEdgeAdvisorLink:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for k.
func (k GraphEdgeKind) String() string { return string(k) }

// MarshalJSON encodes k as a JSON string, rejecting invalid edge kinds.
func (k GraphEdgeKind) MarshalJSON() ([]byte, error) {
	if !k.IsValid() {
		return nil, contractjson.Invalid(fmt.Errorf("unknown graph edge kind %q", k))
	}
	return json.Marshal(string(k))
}

// UnmarshalJSON strictly decodes a canonical GraphEdgeKind string.
func (k *GraphEdgeKind) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return contractjson.Invalid(errors.New("graph edge kind must be a JSON string"))
	}
	var raw string
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return contractjson.Invalid(err)
	}
	v := GraphEdgeKind(raw)
	if !v.IsValid() {
		return contractjson.Invalid(fmt.Errorf("unknown graph edge kind %q", raw))
	}
	*k = v
	return nil
}

// GraphHealthFlagSeverity classifies the urgency of a GraphHealthFlag.
type GraphHealthFlagSeverity string

const (
	GraphFlagSeverityAction  GraphHealthFlagSeverity = "action"
	GraphFlagSeverityWarning GraphHealthFlagSeverity = "warning"
	GraphFlagSeverityInfo    GraphHealthFlagSeverity = "info"
)

// IsValid reports whether s is action, warning, or info.
func (s GraphHealthFlagSeverity) IsValid() bool {
	switch s {
	case GraphFlagSeverityAction, GraphFlagSeverityWarning, GraphFlagSeverityInfo:
		return true
	default:
		return false
	}
}

// Rank returns the canonical sort priority (action=0 < warning=1 < info=2).
func (s GraphHealthFlagSeverity) Rank() int {
	switch s {
	case GraphFlagSeverityAction:
		return 0
	case GraphFlagSeverityWarning:
		return 1
	case GraphFlagSeverityInfo:
		return 2
	default:
		return 3
	}
}

// String returns the canonical wire string for s.
func (s GraphHealthFlagSeverity) String() string { return string(s) }

// MarshalJSON encodes s as a JSON string, rejecting invalid severities.
func (s GraphHealthFlagSeverity) MarshalJSON() ([]byte, error) {
	if !s.IsValid() {
		return nil, contractjson.Invalid(fmt.Errorf("unknown graph health flag severity %q", s))
	}
	return json.Marshal(string(s))
}

// UnmarshalJSON strictly decodes a canonical GraphHealthFlagSeverity string.
func (s *GraphHealthFlagSeverity) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return contractjson.Invalid(errors.New("graph health flag severity must be a JSON string"))
	}
	var raw string
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return contractjson.Invalid(err)
	}
	v := GraphHealthFlagSeverity(raw)
	if !v.IsValid() {
		return contractjson.Invalid(fmt.Errorf("unknown graph health flag severity %q", raw))
	}
	*s = v
	return nil
}

// GraphHealthFlagCategory identifies the policy-scoped domain of a GraphHealthFlag.
type GraphHealthFlagCategory string

const (
	GraphFlagCategoryOwnership  GraphHealthFlagCategory = "ownership"
	GraphFlagCategoryDocuments  GraphHealthFlagCategory = "documents"
	GraphFlagCategoryCoverage   GraphHealthFlagCategory = "coverage"
	GraphFlagCategoryContinuity GraphHealthFlagCategory = "continuity"
)

// IsValid reports whether c is ownership, documents, coverage, or continuity.
func (c GraphHealthFlagCategory) IsValid() bool {
	switch c {
	case GraphFlagCategoryOwnership,
		GraphFlagCategoryDocuments,
		GraphFlagCategoryCoverage,
		GraphFlagCategoryContinuity:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for c.
func (c GraphHealthFlagCategory) String() string { return string(c) }

// MarshalJSON encodes c as a JSON string, rejecting invalid categories.
func (c GraphHealthFlagCategory) MarshalJSON() ([]byte, error) {
	if !c.IsValid() {
		return nil, contractjson.Invalid(fmt.Errorf("unknown graph health flag category %q", c))
	}
	return json.Marshal(string(c))
}

// UnmarshalJSON strictly decodes a canonical GraphHealthFlagCategory string.
func (c *GraphHealthFlagCategory) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return contractjson.Invalid(errors.New("graph health flag category must be a JSON string"))
	}
	var raw string
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return contractjson.Invalid(err)
	}
	v := GraphHealthFlagCategory(raw)
	if !v.IsValid() {
		return contractjson.Invalid(fmt.Errorf("unknown graph health flag category %q", raw))
	}
	*c = v
	return nil
}

// HouseholdGraphRequest configures a read-only single-snapshot HouseholdGraph/v1
// projection as of civil date AsOf under an optional ViewScope or composable
// VisibilityPolicy (mutually exclusive; defaulting to ViewScopeFull when both
// are omitted).
type HouseholdGraphRequest struct {
	AsOf                   string            `json:"asOf"`
	ViewScope              ViewScope         `json:"viewScope,omitempty"`
	VisibilityPolicy       *VisibilityPolicy `json:"visibilityPolicy,omitempty"`
	RealEstateMarketValues map[string]USD    `json:"realEstateMarketValues,omitempty"`
	IncludeHealthFlags     *bool             `json:"includeHealthFlags,omitempty"`
}

// UnmarshalJSON strictly decodes a HouseholdGraphRequest JSON object, rejecting
// unknown fields, duplicate keys (including inside realEstateMarketValues),
// missing required asOf, explicit null values, blank/invalid viewScope values,
// and simultaneous viewScope + visibilityPolicy with RFC 6901 JSON Pointer errors.
func (r *HouseholdGraphRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                   string            `json:"asOf"`
		ViewScope              *ViewScope        `json:"viewScope,omitempty"`
		VisibilityPolicy       *VisibilityPolicy `json:"visibilityPolicy,omitempty"`
		RealEstateMarketValues json.RawMessage   `json:"realEstateMarketValues,omitempty"`
		IncludeHealthFlags     *bool             `json:"includeHealthFlags,omitempty"`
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
	decoded := HouseholdGraphRequest{
		AsOf:                   wire.AsOf,
		ViewScope:              scope,
		VisibilityPolicy:       wire.VisibilityPolicy,
		RealEstateMarketValues: marketValues,
		IncludeHealthFlags:     wire.IncludeHealthFlags,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// EffectiveViewScope returns r.ViewScope, defaulting an omitted scope ("") to
// ViewScopeFull.
func (r HouseholdGraphRequest) EffectiveViewScope() ViewScope {
	if r.ViewScope == "" {
		return ViewScopeFull
	}
	return r.ViewScope
}

// EffectiveIncludeHealthFlags returns true unless IncludeHealthFlags is
// explicitly set to false.
func (r HouseholdGraphRequest) EffectiveIncludeHealthFlags() bool {
	if r.IncludeHealthFlags == nil {
		return true
	}
	return *r.IncludeHealthFlags
}

// Validate checks all HouseholdGraphRequest invariants without mutating r.
func (r HouseholdGraphRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a defensive copy with cloned maps and
// pointers.
func (r HouseholdGraphRequest) Canonical() (HouseholdGraphRequest, error) {
	if err := validateInsurancePolicyCivilDate("asOf", r.AsOf); err != nil {
		return HouseholdGraphRequest{}, contractjson.At("asOf", err)
	}
	policy, err := ResolveRequestVisibilityPolicy(r.ViewScope, r.VisibilityPolicy, ViewScopeFull)
	if err != nil {
		return HouseholdGraphRequest{}, err
	}
	if policy.HasEffectiveRange() && !policy.AllowsCivilDate(r.AsOf) {
		return HouseholdGraphRequest{}, contractjson.At("asOf", fmt.Errorf("asOf %q is outside visibilityPolicy effectiveRange", r.AsOf))
	}
	marketValues, err := validateRiskSlugUSDMap("realEstateMarketValues", r.RealEstateMarketValues)
	if err != nil {
		return HouseholdGraphRequest{}, err
	}
	return HouseholdGraphRequest{
		AsOf:                   r.AsOf,
		ViewScope:              r.ViewScope,
		VisibilityPolicy:       cloneVisibilityPolicyPtr(r.VisibilityPolicy),
		RealEstateMarketValues: marketValues,
		IncludeHealthFlags:     cloneBoolPtr(r.IncludeHealthFlags),
	}, nil
}

func cloneVisibilityPolicyPtr(p *VisibilityPolicy) *VisibilityPolicy {
	if p == nil {
		return nil
	}
	cp := VisibilityPolicy{
		SchemaVersion:              p.SchemaVersion,
		BaseScope:                  p.BaseScope,
		AllowDomains:               slices.Clone(p.AllowDomains),
		DenyDomains:                slices.Clone(p.DenyDomains),
		AllowFieldGroups:           slices.Clone(p.AllowFieldGroups),
		DenyFieldGroups:            slices.Clone(p.DenyFieldGroups),
		AllowGraphNodeKinds:        slices.Clone(p.AllowGraphNodeKinds),
		DenyGraphNodeKinds:         slices.Clone(p.DenyGraphNodeKinds),
		AllowGraphEdgeKinds:        slices.Clone(p.AllowGraphEdgeKinds),
		DenyGraphEdgeKinds:         slices.Clone(p.DenyGraphEdgeKinds),
		AllowHealthFlagCategories:  slices.Clone(p.AllowHealthFlagCategories),
		DenyHealthFlagCategories:   slices.Clone(p.DenyHealthFlagCategories),
		AllowDocumentKinds:         slices.Clone(p.AllowDocumentKinds),
		DenyDocumentKinds:          slices.Clone(p.DenyDocumentKinds),
		AllowEstateInstrumentKinds: slices.Clone(p.AllowEstateInstrumentKinds),
		DenyEstateInstrumentKinds:  slices.Clone(p.DenyEstateInstrumentKinds),
		AllowAdvisorRoles:          slices.Clone(p.AllowAdvisorRoles),
		DenyAdvisorRoles:           slices.Clone(p.DenyAdvisorRoles),
		AllowDecisionCategories:    slices.Clone(p.AllowDecisionCategories),
		DenyDecisionCategories:     slices.Clone(p.DenyDecisionCategories),
		AllowOtherAssetKinds:       slices.Clone(p.AllowOtherAssetKinds),
		DenyOtherAssetKinds:        slices.Clone(p.DenyOtherAssetKinds),
		AllowAssetRefs:             slices.Clone(p.AllowAssetRefs),
		DenyAssetRefs:              slices.Clone(p.DenyAssetRefs),
		TaxYears:                   slices.Clone(p.TaxYears),
	}
	if p.EffectiveRange != nil {
		rng := *p.EffectiveRange
		cp.EffectiveRange = &rng
	}
	return &cp
}

// GraphNode represents one canonically addressed, scope-filtered household node
// in HouseholdGraph/v1.
type GraphNode struct {
	ID        string            `json:"id"`
	Kind      GraphNodeKind     `json:"kind"`
	Subtype   string            `json:"subtype,omitempty"`
	Label     string            `json:"label"`
	Valuation *Balance          `json:"valuation,omitempty"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

func (n *GraphNode) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID        string          `json:"id"`
		Kind      GraphNodeKind   `json:"kind"`
		Subtype   *string         `json:"subtype,omitempty"`
		Label     string          `json:"label"`
		Valuation *Balance        `json:"valuation,omitempty"`
		Metadata  json.RawMessage `json:"metadata,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	subtype, err := decodeOptionalNonblankString("subtype", wire.Subtype)
	if err != nil {
		return err
	}
	metadata, err := decodeStrictMap[string](wire.Metadata)
	if err != nil {
		return contractjson.At("metadata", err)
	}
	*n = GraphNode{
		ID:        wire.ID,
		Kind:      wire.Kind,
		Subtype:   subtype,
		Label:     wire.Label,
		Valuation: wire.Valuation,
		Metadata:  metadata,
	}
	return nil
}

// GraphEdge represents one referentially intact directed relationship between
// two visible GraphNodes in HouseholdGraph/v1.
type GraphEdge struct {
	Kind       GraphEdgeKind     `json:"kind"`
	FromNodeID string            `json:"fromNodeId"`
	ToNodeID   string            `json:"toNodeId"`
	Label      string            `json:"label,omitempty"`
	Bps        *int              `json:"bps,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
}

func (e *GraphEdge) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Kind       GraphEdgeKind   `json:"kind"`
		FromNodeID string          `json:"fromNodeId"`
		ToNodeID   string          `json:"toNodeId"`
		Label      *string         `json:"label,omitempty"`
		Bps        *int            `json:"bps,omitempty"`
		Metadata   json.RawMessage `json:"metadata,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	label, err := decodeOptionalNonblankString("label", wire.Label)
	if err != nil {
		return err
	}
	if wire.Bps != nil && (*wire.Bps < MinOwnershipShareBps || *wire.Bps > MaxOwnershipBps) {
		return contractjson.At("bps", fmt.Errorf("bps must be between %d and %d", MinOwnershipShareBps, MaxOwnershipBps))
	}
	metadata, err := decodeStrictMap[string](wire.Metadata)
	if err != nil {
		return contractjson.At("metadata", err)
	}
	*e = GraphEdge{
		Kind:       wire.Kind,
		FromNodeID: wire.FromNodeID,
		ToNodeID:   wire.ToNodeID,
		Label:      label,
		Bps:        wire.Bps,
		Metadata:   metadata,
	}
	return nil
}

// GraphHealthFlag represents one deterministic, scope-permitted diagnostic flag
// derived directly from PlanFi's canonical ownership, document, coverage, or
// property-continuity engines.
type GraphHealthFlag struct {
	Code     string                  `json:"code"`
	Severity GraphHealthFlagSeverity `json:"severity"`
	Category GraphHealthFlagCategory `json:"category"`
	NodeID   string                  `json:"nodeId,omitempty"`
	Message  string                  `json:"message"`
}

func (f *GraphHealthFlag) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Code     string                  `json:"code"`
		Severity GraphHealthFlagSeverity `json:"severity"`
		Category GraphHealthFlagCategory `json:"category"`
		NodeID   *string                 `json:"nodeId,omitempty"`
		Message  string                  `json:"message"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	nodeID, err := decodeOptionalNonblankString("nodeId", wire.NodeID)
	if err != nil {
		return err
	}
	*f = GraphHealthFlag{
		Code:     wire.Code,
		Severity: wire.Severity,
		Category: wire.Category,
		NodeID:   nodeID,
		Message:  wire.Message,
	}
	return nil
}

// GraphCompleteness reports whether all visible valued domains have complete
// valuation evidence as of AsOf. MissingInputs lists only genuine missing
// household inputs for domains visible to the active ViewScope.
type GraphCompleteness struct {
	Complete      bool     `json:"complete"`
	MissingInputs []string `json:"missingInputs"`
}

func (c *GraphCompleteness) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Complete      bool            `json:"complete"`
		MissingInputs json.RawMessage `json:"missingInputs"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	missingInputs, err := decodeStrictStringSlice(wire.MissingInputs)
	if err != nil {
		return contractjson.At("missingInputs", err)
	}
	if missingInputs == nil {
		missingInputs = []string{}
	}
	*c = GraphCompleteness{
		Complete:      wire.Complete,
		MissingInputs: missingInputs,
	}
	return nil
}

// GraphSummary reports strictly post-redaction counts over visible nodes,
// edges, and health flags without leaking redacted-record counts.
type GraphSummary struct {
	NodeCount        int                   `json:"nodeCount"`
	EdgeCount        int                   `json:"edgeCount"`
	HealthFlagCount  int                   `json:"healthFlagCount"`
	NodeCountsByKind map[GraphNodeKind]int `json:"nodeCountsByKind"`
	EdgeCountsByKind map[GraphEdgeKind]int `json:"edgeCountsByKind"`
	ActionFlagCount  int                   `json:"actionFlagCount"`
	WarningFlagCount int                   `json:"warningFlagCount"`
	InfoFlagCount    int                   `json:"infoFlagCount"`
}

func (s *GraphSummary) UnmarshalJSON(raw []byte) error {
	var wire struct {
		NodeCount        int             `json:"nodeCount"`
		EdgeCount        int             `json:"edgeCount"`
		HealthFlagCount  int             `json:"healthFlagCount"`
		NodeCountsByKind json.RawMessage `json:"nodeCountsByKind"`
		EdgeCountsByKind json.RawMessage `json:"edgeCountsByKind"`
		ActionFlagCount  int             `json:"actionFlagCount"`
		WarningFlagCount int             `json:"warningFlagCount"`
		InfoFlagCount    int             `json:"infoFlagCount"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	rawNodes, err := decodeStrictMap[int](wire.NodeCountsByKind)
	if err != nil {
		return contractjson.At("nodeCountsByKind", err)
	}
	nodeCounts := make(map[GraphNodeKind]int, len(rawNodes))
	for k, v := range rawNodes {
		nk := GraphNodeKind(k)
		if !nk.IsValid() {
			return contractjson.At("nodeCountsByKind", contractjson.At(k, fmt.Errorf("unknown graph node kind %q", k)))
		}
		if v < 0 {
			return contractjson.At("nodeCountsByKind", contractjson.At(k, errors.New("count must be nonnegative")))
		}
		nodeCounts[nk] = v
	}
	rawEdges, err := decodeStrictMap[int](wire.EdgeCountsByKind)
	if err != nil {
		return contractjson.At("edgeCountsByKind", err)
	}
	edgeCounts := make(map[GraphEdgeKind]int, len(rawEdges))
	for k, v := range rawEdges {
		ek := GraphEdgeKind(k)
		if !ek.IsValid() {
			return contractjson.At("edgeCountsByKind", contractjson.At(k, fmt.Errorf("unknown graph edge kind %q", k)))
		}
		if v < 0 {
			return contractjson.At("edgeCountsByKind", contractjson.At(k, errors.New("count must be nonnegative")))
		}
		edgeCounts[ek] = v
	}
	*s = GraphSummary{
		NodeCount:        wire.NodeCount,
		EdgeCount:        wire.EdgeCount,
		HealthFlagCount:  wire.HealthFlagCount,
		NodeCountsByKind: nodeCounts,
		EdgeCountsByKind: edgeCounts,
		ActionFlagCount:  wire.ActionFlagCount,
		WarningFlagCount: wire.WarningFlagCount,
		InfoFlagCount:    wire.InfoFlagCount,
	}
	return nil
}

// HouseholdGraphResult is the deterministic, insertion-order-invariant output
// of HouseholdGraph/v1 inside one read-only snapshot.
type HouseholdGraphResult struct {
	SchemaVersion int                 `json:"schemaVersion"`
	AsOf          string              `json:"asOf"`
	GraphDigest   string              `json:"graphDigest"`
	ScopeMeta     ScopeProjectionMeta `json:"scopeMeta"`
	Completeness  GraphCompleteness   `json:"completeness"`
	Nodes         []GraphNode         `json:"nodes"`
	Edges         []GraphEdge         `json:"edges"`
	HealthFlags   []GraphHealthFlag   `json:"healthFlags"`
	Summary       GraphSummary        `json:"summary"`
}

func (r *HouseholdGraphResult) UnmarshalJSON(raw []byte) error {
	type wire HouseholdGraphResult
	return contractjson.Object(raw, (*wire)(r))
}

// Validate checks structural, sorting, scope, and referential-integrity
// invariants on HouseholdGraphResult.
func (r HouseholdGraphResult) Validate() error {
	if r.SchemaVersion != HouseholdGraphSchemaVersion {
		return contractjson.At("schemaVersion", fmt.Errorf("schemaVersion must be %d", HouseholdGraphSchemaVersion))
	}
	if err := validateInsurancePolicyCivilDate("asOf", r.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	if err := ValidateDocumentSHA256(r.GraphDigest); err != nil {
		return contractjson.At("graphDigest", err)
	}
	if err := r.ScopeMeta.Validate(); err != nil {
		return contractjson.At("scopeMeta", err)
	}
	if r.Completeness.MissingInputs == nil {
		return contractjson.At("completeness", contractjson.At("missingInputs", errors.New("missingInputs must be a non-nil array")))
	}
	if r.Nodes == nil {
		return contractjson.At("nodes", errors.New("nodes must be a non-nil array"))
	}
	if r.Edges == nil {
		return contractjson.At("edges", errors.New("edges must be a non-nil array"))
	}
	if r.HealthFlags == nil {
		return contractjson.At("healthFlags", errors.New("healthFlags must be a non-nil array"))
	}
	nodeIDs := make(map[string]struct{}, len(r.Nodes))
	isPresetScope := r.ScopeMeta.ViewScope != ViewScopeCustom
	for i, node := range r.Nodes {
		idx := strconv.Itoa(i)
		if !node.Kind.IsValid() {
			return contractjson.At("nodes", contractjson.At(idx, contractjson.At("kind", fmt.Errorf("unknown graph node kind %q", node.Kind))))
		}
		if isPresetScope && !ScopeAllowsGraphNodeKind(r.ScopeMeta.ViewScope, string(node.Kind)) {
			return contractjson.At("nodes", contractjson.At(idx, contractjson.At("kind", fmt.Errorf("node kind %q is not permitted under scope %q", node.Kind, r.ScopeMeta.ViewScope))))
		}
		if node.ID == "" {
			return contractjson.At("nodes", contractjson.At(idx, contractjson.At("id", errors.New("node id must be nonempty"))))
		}
		if _, dup := nodeIDs[node.ID]; dup {
			return contractjson.At("nodes", contractjson.At(idx, contractjson.At("id", fmt.Errorf("duplicate node id %q", node.ID))))
		}
		nodeIDs[node.ID] = struct{}{}
	}
	for i, edge := range r.Edges {
		idx := strconv.Itoa(i)
		if !edge.Kind.IsValid() {
			return contractjson.At("edges", contractjson.At(idx, contractjson.At("kind", fmt.Errorf("unknown graph edge kind %q", edge.Kind))))
		}
		if isPresetScope && !ScopeAllowsGraphEdgeKind(r.ScopeMeta.ViewScope, string(edge.Kind)) {
			return contractjson.At("edges", contractjson.At(idx, contractjson.At("kind", fmt.Errorf("edge kind %q is not permitted under scope %q", edge.Kind, r.ScopeMeta.ViewScope))))
		}
		if _, ok := nodeIDs[edge.FromNodeID]; !ok {
			return contractjson.At("edges", contractjson.At(idx, contractjson.At("fromNodeId", fmt.Errorf("edge references missing node %q", edge.FromNodeID))))
		}
		if _, ok := nodeIDs[edge.ToNodeID]; !ok {
			return contractjson.At("edges", contractjson.At(idx, contractjson.At("toNodeId", fmt.Errorf("edge references missing node %q", edge.ToNodeID))))
		}
	}
	for i, flag := range r.HealthFlags {
		idx := strconv.Itoa(i)
		if !flag.Severity.IsValid() {
			return contractjson.At("healthFlags", contractjson.At(idx, contractjson.At("severity", fmt.Errorf("unknown severity %q", flag.Severity))))
		}
		if !flag.Category.IsValid() {
			return contractjson.At("healthFlags", contractjson.At(idx, contractjson.At("category", fmt.Errorf("unknown category %q", flag.Category))))
		}
		if isPresetScope && !ScopeAllowsHealthFlagCategory(r.ScopeMeta.ViewScope, string(flag.Category)) {
			return contractjson.At("healthFlags", contractjson.At(idx, contractjson.At("category", fmt.Errorf("category %q is not permitted under scope %q", flag.Category, r.ScopeMeta.ViewScope))))
		}
		if flag.NodeID != "" {
			if _, ok := nodeIDs[flag.NodeID]; !ok {
				return contractjson.At("healthFlags", contractjson.At(idx, contractjson.At("nodeId", fmt.Errorf("health flag references missing node %q", flag.NodeID))))
			}
		}
	}
	if r.Summary.NodeCount != len(r.Nodes) {
		return contractjson.At("summary", contractjson.At("nodeCount", fmt.Errorf("nodeCount %d does not match nodes length %d", r.Summary.NodeCount, len(r.Nodes))))
	}
	if r.Summary.EdgeCount != len(r.Edges) {
		return contractjson.At("summary", contractjson.At("edgeCount", fmt.Errorf("edgeCount %d does not match edges length %d", r.Summary.EdgeCount, len(r.Edges))))
	}
	if r.Summary.HealthFlagCount != len(r.HealthFlags) {
		return contractjson.At("summary", contractjson.At("healthFlagCount", fmt.Errorf("healthFlagCount %d does not match healthFlags length %d", r.Summary.HealthFlagCount, len(r.HealthFlags))))
	}
	return nil
}

func compareGraphNode(a, b GraphNode) int {
	return cmp.Or(
		strings.Compare(string(a.Kind), string(b.Kind)),
		strings.Compare(a.ID, b.ID),
	)
}

func compareGraphEdge(a, b GraphEdge) int {
	if c := cmp.Or(
		strings.Compare(string(a.Kind), string(b.Kind)),
		strings.Compare(a.FromNodeID, b.FromNodeID),
		strings.Compare(a.ToNodeID, b.ToNodeID),
		strings.Compare(a.Label, b.Label),
	); c != 0 {
		return c
	}
	aBps, bBps := -1, -1
	if a.Bps != nil {
		aBps = *a.Bps
	}
	if b.Bps != nil {
		bBps = *b.Bps
	}
	if c := cmp.Compare(aBps, bBps); c != 0 {
		return c
	}
	return compareStringMaps(a.Metadata, b.Metadata)
}

func compareStringMaps(a, b map[string]string) int {
	if len(a) == 0 && len(b) == 0 {
		return 0
	}
	ak := make([]string, 0, len(a))
	for k := range a {
		ak = append(ak, k)
	}
	slices.Sort(ak)
	bk := make([]string, 0, len(b))
	for k := range b {
		bk = append(bk, k)
	}
	slices.Sort(bk)
	n := min(len(ak), len(bk))
	for i := 0; i < n; i++ {
		if c := strings.Compare(ak[i], bk[i]); c != 0 {
			return c
		}
		if c := strings.Compare(a[ak[i]], b[bk[i]]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(ak), len(bk))
}

func compareGraphHealthFlag(a, b GraphHealthFlag) int {
	return cmp.Or(
		cmp.Compare(a.Severity.Rank(), b.Severity.Rank()),
		strings.Compare(a.Code, b.Code),
		strings.Compare(a.NodeID, b.NodeID),
		strings.Compare(string(a.Category), string(b.Category)),
		strings.Compare(a.Message, b.Message),
	)
}

func formatGraphBpsPercent(bps int) string {
	return fmt.Sprintf("%d.%02d%%", bps/100, bps%100)
}

func graphEdgesEqual(a, b GraphEdge) bool {
	if a.Kind != b.Kind || a.FromNodeID != b.FromNodeID || a.ToNodeID != b.ToNodeID || a.Label != b.Label {
		return false
	}
	if (a.Bps == nil) != (b.Bps == nil) {
		return false
	}
	if a.Bps != nil && *a.Bps != *b.Bps {
		return false
	}
	if len(a.Metadata) != len(b.Metadata) {
		return false
	}
	for k, v := range a.Metadata {
		if bv, ok := b.Metadata[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

func canonicalizeGraphEdges(edges []GraphEdge) []GraphEdge {
	if len(edges) == 0 {
		return []GraphEdge{}
	}
	out := slices.Clone(edges)
	slices.SortFunc(out, compareGraphEdge)
	out = slices.CompactFunc(out, graphEdgesEqual)
	return slices.Clip(out)
}

func canonicalizeGraphHealthFlags(flags []GraphHealthFlag) []GraphHealthFlag {
	if len(flags) == 0 {
		return []GraphHealthFlag{}
	}
	out := slices.Clone(flags)
	slices.SortFunc(out, compareGraphHealthFlag)
	out = slices.Compact(out)
	return slices.Clip(out)
}
