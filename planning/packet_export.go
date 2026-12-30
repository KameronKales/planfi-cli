package planning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// PacketExportSchemaVersion is the current schemaVersion for PacketExport/v1
// results returned by (*Household).ExportPacket and planfi packet.
const PacketExportSchemaVersion = 1

// PacketKind selects one of the five canonical C8 household & advisor packets.
type PacketKind string

const (
	// PacketKindSpouse exports the 1-page spouse executive briefing packet.
	PacketKindSpouse PacketKind = "spouse"
	// PacketKindContinuity exports the "Hit-by-a-Bus" continuity binder packet.
	PacketKindContinuity PacketKind = "continuity"
	// PacketKindOwnership exports the visual entity/trust/beneficiary graph packet.
	PacketKindOwnership PacketKind = "ownership"
	// PacketKindCPA exports the CPA tax-year organizer packet.
	PacketKindCPA PacketKind = "cpa"
	// PacketKindEstate exports the estate attorney titling & trust-funding packet.
	PacketKindEstate PacketKind = "estate"
)

var allPacketKinds = []PacketKind{
	PacketKindSpouse,
	PacketKindContinuity,
	PacketKindOwnership,
	PacketKindCPA,
	PacketKindEstate,
}

// AllPacketKinds returns a freshly allocated slice of all five canonical
// PacketKind values.
func AllPacketKinds() []PacketKind {
	return slices.Clone(allPacketKinds)
}

// IsValid reports whether k is one of the five canonical PacketKind values.
func (k PacketKind) IsValid() bool {
	switch k {
	case PacketKindSpouse,
		PacketKindContinuity,
		PacketKindOwnership,
		PacketKindCPA,
		PacketKindEstate:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value of k.
func (k PacketKind) String() string { return string(k) }

// DefaultViewScope returns the canonical least-privilege ViewScope for k.
func (k PacketKind) DefaultViewScope() ViewScope {
	switch k {
	case PacketKindSpouse:
		return ViewScopeSpouse
	case PacketKindContinuity:
		return ViewScopeExecutor
	case PacketKindOwnership:
		return ViewScopeEstateAttorney
	case PacketKindCPA:
		return ViewScopeCPA
	case PacketKindEstate:
		return ViewScopeEstateAttorney
	default:
		return ""
	}
}

// SupportsSVG reports whether standalone SVG export is supported for k.
func (k PacketKind) SupportsSVG() bool {
	return k == PacketKindOwnership || k == PacketKindEstate
}

func validatePacketKindValue(k PacketKind) error {
	if !k.IsValid() {
		return fmt.Errorf("kind must be one of spouse, continuity, ownership, cpa, or estate; got %q", string(k))
	}
	return nil
}

// ParsePacketKind strictly validates an explicit PacketKind string, returning
// ErrInvalidInput at RFC 6901 pointer /kind when invalid.
func ParsePacketKind(raw string) (PacketKind, error) {
	k := PacketKind(raw)
	if err := validatePacketKindValue(k); err != nil {
		return "", contractjson.At("kind", err)
	}
	return k, nil
}

// MarshalJSON encodes k as a JSON string, rejecting invalid values.
func (k PacketKind) MarshalJSON() ([]byte, error) {
	if err := validatePacketKindValue(k); err != nil {
		return nil, contractjson.Invalid(err)
	}
	return json.Marshal(string(k))
}

// UnmarshalJSON strictly decodes a JSON string into a canonical PacketKind.
func (k *PacketKind) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return contractjson.Invalid(validatePacketKindValue(""))
	}
	var raw string
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return contractjson.Invalid(err)
	}
	v := PacketKind(raw)
	if err := validatePacketKindValue(v); err != nil {
		return contractjson.Invalid(err)
	}
	*k = v
	return nil
}

// PacketFormat selects the output encoding for PacketExport/v1.
type PacketFormat string

const (
	// PacketFormatJSON emits the structured PacketExport/v1 JSON result.
	PacketFormatJSON PacketFormat = "json"
	// PacketFormatHTML emits a self-contained CSP-hardened offline HTML document.
	PacketFormatHTML PacketFormat = "html"
	// PacketFormatSVG emits a standalone pure-Go SVG diagram (ownership and estate only).
	PacketFormatSVG PacketFormat = "svg"
)

var allPacketFormats = []PacketFormat{
	PacketFormatJSON,
	PacketFormatHTML,
	PacketFormatSVG,
}

// AllPacketFormats returns a freshly allocated slice of all three canonical
// PacketFormat values.
func AllPacketFormats() []PacketFormat {
	return slices.Clone(allPacketFormats)
}

// IsValid reports whether f is one of json, html, or svg.
func (f PacketFormat) IsValid() bool {
	switch f {
	case PacketFormatJSON, PacketFormatHTML, PacketFormatSVG:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value of f.
func (f PacketFormat) String() string { return string(f) }

func validatePacketFormatValue(f PacketFormat) error {
	if !f.IsValid() {
		return fmt.Errorf("format must be one of json, html, or svg; got %q", string(f))
	}
	return nil
}

// ParsePacketFormat strictly validates an explicit PacketFormat string,
// returning ErrInvalidInput at RFC 6901 pointer /format when invalid.
func ParsePacketFormat(raw string) (PacketFormat, error) {
	f := PacketFormat(raw)
	if err := validatePacketFormatValue(f); err != nil {
		return "", contractjson.At("format", err)
	}
	return f, nil
}

// MarshalJSON encodes f as a JSON string, rejecting invalid values.
func (f PacketFormat) MarshalJSON() ([]byte, error) {
	if err := validatePacketFormatValue(f); err != nil {
		return nil, contractjson.Invalid(err)
	}
	return json.Marshal(string(f))
}

// UnmarshalJSON strictly decodes a JSON string into a canonical PacketFormat.
func (f *PacketFormat) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return contractjson.Invalid(validatePacketFormatValue(""))
	}
	var raw string
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return contractjson.Invalid(err)
	}
	v := PacketFormat(raw)
	if err := validatePacketFormatValue(v); err != nil {
		return contractjson.Invalid(err)
	}
	*f = v
	return nil
}

// PacketCompleteness summarizes whether all visible valued inputs in an
// exported packet are complete as of AsOf. MissingInputs contains only genuine
// missing inputs for domains visible under the effective ViewScope.
type PacketCompleteness struct {
	Complete      bool     `json:"complete"`
	MissingInputs []string `json:"missingInputs"`
}

// UnmarshalJSON strictly decodes a PacketCompleteness object.
func (c *PacketCompleteness) UnmarshalJSON(raw []byte) error {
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
	*c = PacketCompleteness{
		Complete:      wire.Complete,
		MissingInputs: missingInputs,
	}
	return nil
}

// ExportPacketRequest configures a unified read-only PacketExport/v1 export
// across all five packet kinds (spouse, continuity, ownership, cpa, estate)
// under an optional ViewScope or composable VisibilityPolicy (mutually
// exclusive; defaulting to each packet kind's least-privilege ViewScope when
// both are omitted).
type ExportPacketRequest struct {
	Kind                   PacketKind        `json:"kind"`
	AsOf                   string            `json:"asOf"`
	Format                 PacketFormat      `json:"format,omitempty"`
	ViewScope              ViewScope         `json:"viewScope,omitempty"`
	VisibilityPolicy       *VisibilityPolicy `json:"visibilityPolicy,omitempty"`
	TaxYear                int               `json:"taxYear,omitempty"`
	Scenario               string            `json:"scenario,omitempty"`
	FromDate               string            `json:"fromDate,omitempty"`
	RealEstateMarketValues map[string]USD    `json:"realEstateMarketValues,omitempty"`
}

// UnmarshalJSON strictly decodes an ExportPacketRequest JSON object, rejecting
// unknown fields, duplicate keys, missing required kind/asOf, explicit null
// values, blank/invalid optional enums or strings, simultaneous viewScope +
// visibilityPolicy, cross-kind parameter violations, and unsupported format
// combinations with RFC 6901 JSON Pointers.
func (r *ExportPacketRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Kind                   PacketKind        `json:"kind"`
		AsOf                   string            `json:"asOf"`
		Format                 *PacketFormat     `json:"format,omitempty"`
		ViewScope              *ViewScope        `json:"viewScope,omitempty"`
		VisibilityPolicy       *VisibilityPolicy `json:"visibilityPolicy,omitempty"`
		TaxYear                *int              `json:"taxYear,omitempty"`
		Scenario               *string           `json:"scenario,omitempty"`
		FromDate               *string           `json:"fromDate,omitempty"`
		RealEstateMarketValues json.RawMessage   `json:"realEstateMarketValues,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var format PacketFormat
	if wire.Format != nil {
		format = *wire.Format
	}
	var scope ViewScope
	if wire.ViewScope != nil {
		scope = *wire.ViewScope
	}
	taxYear := 0
	if wire.TaxYear != nil {
		if wire.Kind != PacketKindCPA {
			return contractjson.At("taxYear", fmt.Errorf("taxYear is only supported for cpa packets, not %q", wire.Kind))
		}
		if *wire.TaxYear == 0 {
			return contractjson.At("taxYear", errors.New("taxYear must be a four-digit year from 1900 through 2199"))
		}
		taxYear = *wire.TaxYear
	}
	if wire.Scenario != nil && wire.Kind != PacketKindSpouse {
		return contractjson.At("scenario", fmt.Errorf("scenario is only supported for spouse packets, not %q", wire.Kind))
	}
	scenario, err := decodeOtherAssetOptionalString("scenario", wire.Scenario)
	if err != nil {
		return err
	}
	if wire.FromDate != nil && wire.Kind != PacketKindSpouse {
		return contractjson.At("fromDate", fmt.Errorf("fromDate is only supported for spouse packets, not %q", wire.Kind))
	}
	fromDate, err := decodeOtherAssetOptionalString("fromDate", wire.FromDate)
	if err != nil {
		return err
	}
	marketValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	decoded := ExportPacketRequest{
		Kind:                   wire.Kind,
		AsOf:                   wire.AsOf,
		Format:                 format,
		ViewScope:              scope,
		VisibilityPolicy:       wire.VisibilityPolicy,
		TaxYear:                taxYear,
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

// EffectiveFormat returns r.Format, defaulting an omitted format ("") to
// PacketFormatJSON for Go and typed-op callers.
func (r ExportPacketRequest) EffectiveFormat() PacketFormat {
	if r.Format == "" {
		return PacketFormatJSON
	}
	return r.Format
}

// EffectiveViewScope returns r.ViewScope, defaulting an omitted scope ("") to
// the canonical least-privilege scope for r.Kind.
func (r ExportPacketRequest) EffectiveViewScope() ViewScope {
	if r.ViewScope != "" {
		return r.ViewScope
	}
	return r.Kind.DefaultViewScope()
}

// Validate checks all ExportPacketRequest invariants without mutating r.
func (r ExportPacketRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a defensive copy with cloned maps and
// pointers.
func (r ExportPacketRequest) Canonical() (ExportPacketRequest, error) {
	if err := validatePacketKindValue(r.Kind); err != nil {
		return ExportPacketRequest{}, contractjson.At("kind", err)
	}
	if err := validateInsurancePolicyCivilDate("asOf", r.AsOf); err != nil {
		return ExportPacketRequest{}, contractjson.At("asOf", err)
	}
	if r.Format != "" {
		if err := validatePacketFormatValue(r.Format); err != nil {
			return ExportPacketRequest{}, contractjson.At("format", err)
		}
	}
	effectiveFormat := r.EffectiveFormat()
	if effectiveFormat == PacketFormatSVG && !r.Kind.SupportsSVG() {
		return ExportPacketRequest{}, contractjson.At("format", fmt.Errorf("format %q is only supported for ownership and estate packets, not %q", PacketFormatSVG, r.Kind))
	}
	policy, err := ResolveRequestVisibilityPolicy(r.ViewScope, r.VisibilityPolicy, r.Kind.DefaultViewScope())
	if err != nil {
		return ExportPacketRequest{}, err
	}
	if policy.HasEffectiveRange() && !policy.AllowsCivilDate(r.AsOf) {
		return ExportPacketRequest{}, contractjson.At("asOf", fmt.Errorf("asOf %q is outside visibilityPolicy effectiveRange", r.AsOf))
	}
	if r.TaxYear != 0 {
		if r.Kind != PacketKindCPA {
			return ExportPacketRequest{}, contractjson.At("taxYear", fmt.Errorf("taxYear is only supported for cpa packets, not %q", r.Kind))
		}
		if _, err := (CPAPacketRequest{AsOf: r.AsOf, TaxYear: r.TaxYear}).EffectiveTaxYear(); err != nil {
			return ExportPacketRequest{}, err
		}
	}
	if r.Kind == PacketKindCPA && policy.HasTaxYearFilter() {
		effectiveTaxYear, err := (CPAPacketRequest{AsOf: r.AsOf, TaxYear: r.TaxYear}).EffectiveTaxYear()
		if err != nil {
			return ExportPacketRequest{}, err
		}
		if !policy.AllowsTaxYear(effectiveTaxYear) {
			return ExportPacketRequest{}, contractjson.At("taxYear", fmt.Errorf("taxYear %d is not permitted by visibilityPolicy taxYears", effectiveTaxYear))
		}
	}
	if r.Scenario != "" {
		if r.Kind != PacketKindSpouse {
			return ExportPacketRequest{}, contractjson.At("scenario", fmt.Errorf("scenario is only supported for spouse packets, not %q", r.Kind))
		}
		if err := validScenarioID(r.Scenario); err != nil {
			return ExportPacketRequest{}, contractjson.At("scenario", err)
		}
	}
	if r.FromDate != "" {
		if r.Kind != PacketKindSpouse {
			return ExportPacketRequest{}, contractjson.At("fromDate", fmt.Errorf("fromDate is only supported for spouse packets, not %q", r.Kind))
		}
		if err := validateInsurancePolicyCivilDate("fromDate", r.FromDate); err != nil {
			return ExportPacketRequest{}, contractjson.At("fromDate", err)
		}
		if r.FromDate >= r.AsOf {
			return ExportPacketRequest{}, contractjson.At("fromDate", fmt.Errorf("fromDate %s must be strictly before asOf %s", r.FromDate, r.AsOf))
		}
	}
	marketValues, err := validateRiskSlugUSDMap("realEstateMarketValues", r.RealEstateMarketValues)
	if err != nil {
		return ExportPacketRequest{}, err
	}
	return ExportPacketRequest{
		Kind:                   r.Kind,
		AsOf:                   r.AsOf,
		Format:                 r.Format,
		ViewScope:              r.ViewScope,
		VisibilityPolicy:       cloneVisibilityPolicyPtr(r.VisibilityPolicy),
		TaxYear:                r.TaxYear,
		Scenario:               r.Scenario,
		FromDate:               r.FromDate,
		RealEstateMarketValues: marketValues,
	}, nil
}

// ExportPacketResult is the unified PacketExport/v1 envelope returned by
// (*Household).ExportPacket and the planfi packet CLI command.
type ExportPacketResult struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Kind          PacketKind          `json:"kind"`
	Format        PacketFormat        `json:"format"`
	AsOf          string              `json:"asOf"`
	EngineVersion string              `json:"engineVersion"`
	PacketDigest  string              `json:"packetDigest"`
	ScopeMeta     ScopeProjectionMeta `json:"scopeMeta"`
	Completeness  PacketCompleteness  `json:"completeness"`
	Spouse        *SpousePacket       `json:"spouse,omitempty"`
	Continuity    *ContinuityPacket   `json:"continuity,omitempty"`
	Ownership     *OwnershipPacket    `json:"ownership,omitempty"`
	CPA           *CPAPacket          `json:"cpa,omitempty"`
	Estate        *EstatePacket       `json:"estate,omitempty"`
	HTML          string              `json:"html,omitempty"`
	SVG           string              `json:"svg,omitempty"`
}

// UnmarshalJSON strictly decodes an ExportPacketResult JSON object.
func (r *ExportPacketResult) UnmarshalJSON(raw []byte) error {
	type wire ExportPacketResult
	var decoded wire
	if err := contractjson.Object(raw, &decoded); err != nil {
		return err
	}
	out := ExportPacketResult(decoded)
	if err := out.Validate(); err != nil {
		return err
	}
	*r = out
	return nil
}

// Validate checks structural invariants on r without mutating it.
func (r ExportPacketResult) Validate() error {
	if r.SchemaVersion != PacketExportSchemaVersion {
		return contractjson.At("schemaVersion", fmt.Errorf("schemaVersion must be %d", PacketExportSchemaVersion))
	}
	if err := validatePacketKindValue(r.Kind); err != nil {
		return contractjson.At("kind", err)
	}
	if err := validatePacketFormatValue(r.Format); err != nil {
		return contractjson.At("format", err)
	}
	if r.Format == PacketFormatSVG && !r.Kind.SupportsSVG() {
		return contractjson.At("format", fmt.Errorf("format %q is only supported for ownership and estate packets, not %q", PacketFormatSVG, r.Kind))
	}
	if err := validateInsurancePolicyCivilDate("asOf", r.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	if strings.TrimSpace(r.EngineVersion) == "" {
		return contractjson.At("engineVersion", errors.New("engineVersion is required"))
	}
	if !isLowerSHA256Hex(r.PacketDigest) {
		return contractjson.At("packetDigest", errors.New("packetDigest must be 64 lowercase hexadecimal characters"))
	}
	if err := r.ScopeMeta.Validate(); err != nil {
		return contractjson.At("scopeMeta", err)
	}
	if r.Completeness.MissingInputs == nil {
		return contractjson.At("completeness", contractjson.At("missingInputs", errors.New("missingInputs must be a non-nil slice")))
	}
	payloadCount := 0
	if r.Spouse != nil {
		payloadCount++
	}
	if r.Continuity != nil {
		payloadCount++
	}
	if r.Ownership != nil {
		payloadCount++
	}
	if r.CPA != nil {
		payloadCount++
	}
	if r.Estate != nil {
		payloadCount++
	}
	if payloadCount != 1 {
		return contractjson.Invalid(fmt.Errorf("expected exactly one typed packet payload, got %d", payloadCount))
	}
	switch r.Kind {
	case PacketKindSpouse:
		if r.Spouse == nil {
			return contractjson.At("spouse", errors.New("spouse payload is required for kind spouse"))
		}
	case PacketKindContinuity:
		if r.Continuity == nil {
			return contractjson.At("continuity", errors.New("continuity payload is required for kind continuity"))
		}
	case PacketKindOwnership:
		if r.Ownership == nil {
			return contractjson.At("ownership", errors.New("ownership payload is required for kind ownership"))
		}
	case PacketKindCPA:
		if r.CPA == nil {
			return contractjson.At("cpa", errors.New("cpa payload is required for kind cpa"))
		}
	case PacketKindEstate:
		if r.Estate == nil {
			return contractjson.At("estate", errors.New("estate payload is required for kind estate"))
		}
	}
	switch r.Format {
	case PacketFormatJSON:
		if r.HTML != "" {
			return contractjson.At("html", errors.New("html must be empty when format is json"))
		}
		if r.SVG != "" {
			return contractjson.At("svg", errors.New("svg must be empty when format is json"))
		}
	case PacketFormatHTML:
		if r.SVG != "" {
			return contractjson.At("svg", errors.New("svg must be empty when format is html"))
		}
	case PacketFormatSVG:
		if r.HTML != "" {
			return contractjson.At("html", errors.New("html must be empty when format is svg"))
		}
		if r.SVG == "" {
			return contractjson.At("svg", errors.New("svg payload is required when format is svg"))
		}
	}
	return nil
}

// ComputePacketPayloadDigest returns the deterministic lowercase SHA-256 hex
// digest of a rendered packet payload (such as rendered HTML or SVG bytes).
func ComputePacketPayloadDigest(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// ComputeExportPacketDigest computes the deterministic SHA-256 hex PacketDigest
// for res:
//   - For format == svg, SHA-256 of []byte(res.SVG).
//   - For format == html with non-empty res.HTML, SHA-256 of []byte(res.HTML).
//   - Otherwise (format == json, or format == html prior to CLI template
//     rendering), SHA-256 of the canonical JSON serialization of res with
//     PacketDigest cleared.
func ComputeExportPacketDigest(res ExportPacketResult) (string, error) {
	switch res.Format {
	case PacketFormatSVG:
		return ComputePacketPayloadDigest([]byte(res.SVG)), nil
	case PacketFormatHTML:
		if res.HTML != "" {
			return ComputePacketPayloadDigest([]byte(res.HTML)), nil
		}
	}
	res.PacketDigest = ""
	raw, err := json.Marshal(res)
	if err != nil {
		return "", err
	}
	return ComputePacketPayloadDigest(raw), nil
}

// ExportPacketFromReader dispatches to the requested C8 packet builder using an
// active read-only household.Reader without opening a new transaction. It
// canonicalizes req, enforces canonical least-privilege ViewScope defaults or
// custom VisibilityPolicy/v1 rules and policy error sanitization, populates SVG
// for ownership/estate when format == svg, and computes the deterministic
// SHA-256 PacketDigest.
//
// When req.Format == PacketFormatHTML, ExportPacketFromReader builds and
// validates the structured packet payload with Format == html; callers render
// the embedded CSP-hardened HTML template and update HTML and PacketDigest to
// SHA-256 of the rendered HTML.
func ExportPacketFromReader(
	ctx context.Context,
	reader household.Reader,
	req ExportPacketRequest,
) (ExportPacketResult, error) {
	if reader == nil {
		return ExportPacketResult{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return ExportPacketResult{}, err
	}
	policy, err := ResolveRequestVisibilityPolicy(canon.ViewScope, canon.VisibilityPolicy, canon.Kind.DefaultViewScope())
	if err != nil {
		return ExportPacketResult{}, err
	}
	res, err := exportPacketTx(ctx, reader, canon, policy)
	if err != nil {
		return ExportPacketResult{}, SanitizeErrorForPolicy(policy, err)
	}
	return res, nil
}

// ExportPacket dispatches to the requested C8 packet builder inside one
// read-only h.db.View snapshot, enforcing canonical least-privilege role
// defaults or custom VisibilityPolicy/v1 rules, strict cross-kind/format
// validation, SVG population for ownership/estate when format == svg, and
// deterministic SHA-256 PacketDigest computation.
//
// When req.Format == PacketFormatHTML, ExportPacket builds and validates the
// structured packet payload with Format == html; callers in package cli render
// the embedded CSP-hardened HTML template and update HTML and PacketDigest to
// SHA-256 of the rendered HTML.
func (h *Household) ExportPacket(
	ctx context.Context,
	req ExportPacketRequest,
) (ExportPacketResult, error) {
	if h == nil || h.db == nil {
		return ExportPacketResult{}, contractjson.Invalid(errors.New("household store is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return ExportPacketResult{}, err
	}
	policy, err := ResolveRequestVisibilityPolicy(canon.ViewScope, canon.VisibilityPolicy, canon.Kind.DefaultViewScope())
	if err != nil {
		return ExportPacketResult{}, err
	}
	res, err := transaction(ctx, h.db.View, func(tx household.Reader) (ExportPacketResult, error) {
		return exportPacketTx(ctx, tx, canon, policy)
	})
	if err != nil {
		return ExportPacketResult{}, SanitizeErrorForPolicy(policy, err)
	}
	return res, nil
}

func exportPacketTx(
	ctx context.Context,
	tx household.Reader,
	req ExportPacketRequest,
	policy *CompiledVisibilityPolicy,
) (ExportPacketResult, error) {
	if err := ctx.Err(); err != nil {
		return ExportPacketResult{}, err
	}
	if tx == nil {
		return ExportPacketResult{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	if policy == nil {
		return ExportPacketResult{}, contractjson.At("visibilityPolicy", errors.New("visibilityPolicy must not be nil"))
	}
	format := req.EffectiveFormat()
	res := ExportPacketResult{
		SchemaVersion: PacketExportSchemaVersion,
		Kind:          req.Kind,
		Format:        format,
		AsOf:          req.AsOf,
		EngineVersion: engine.Version(),
	}

	switch req.Kind {
	case PacketKindSpouse:
		pkt, err := buildSpousePacketTxWithPolicy(ctx, tx, SpousePacketRequest{
			AsOf:                   req.AsOf,
			ViewScope:              req.ViewScope,
			VisibilityPolicy:       req.VisibilityPolicy,
			Scenario:               req.Scenario,
			FromDate:               req.FromDate,
			RealEstateMarketValues: req.RealEstateMarketValues,
		}, policy)
		if err != nil {
			return ExportPacketResult{}, err
		}
		res.ScopeMeta = pkt.ScopeMeta
		res.Completeness = packetCompletenessFrom(pkt.Completeness.Complete, pkt.Completeness.MissingInputs)
		res.Spouse = &pkt

	case PacketKindContinuity:
		pkt, err := buildContinuityPacketTxWithPolicy(ctx, tx, ContinuityPacketRequest{
			AsOf:                   req.AsOf,
			ViewScope:              req.ViewScope,
			VisibilityPolicy:       req.VisibilityPolicy,
			RealEstateMarketValues: req.RealEstateMarketValues,
		}, policy)
		if err != nil {
			return ExportPacketResult{}, err
		}
		res.ScopeMeta = pkt.ScopeMeta
		res.Completeness = packetCompletenessFrom(pkt.Completeness.Complete, pkt.Completeness.MissingInputs)
		res.Continuity = &pkt

	case PacketKindOwnership:
		pkt, err := buildOwnershipPacketTxWithPolicy(ctx, tx, OwnershipPacketRequest{
			AsOf:                   req.AsOf,
			ViewScope:              req.ViewScope,
			VisibilityPolicy:       req.VisibilityPolicy,
			RealEstateMarketValues: req.RealEstateMarketValues,
		}, policy)
		if err != nil {
			return ExportPacketResult{}, err
		}
		res.ScopeMeta = pkt.ScopeMeta
		res.Completeness = packetCompletenessFrom(pkt.Completeness.Complete, pkt.Completeness.MissingInputs)
		res.Ownership = &pkt
		if format == PacketFormatSVG {
			res.SVG = pkt.SVG
		}

	case PacketKindCPA:
		pkt, err := buildCPAPacketTxWithPolicy(ctx, tx, CPAPacketRequest{
			AsOf:             req.AsOf,
			TaxYear:          req.TaxYear,
			ViewScope:        req.ViewScope,
			VisibilityPolicy: req.VisibilityPolicy,
		}, policy)
		if err != nil {
			return ExportPacketResult{}, err
		}
		res.ScopeMeta = pkt.ScopeMeta
		res.Completeness = packetCompletenessFrom(pkt.Complete, pkt.MissingInputs)
		res.CPA = &pkt

	case PacketKindEstate:
		pkt, err := buildEstatePacketTxWithPolicy(ctx, tx, EstatePacketRequest{
			AsOf:                   req.AsOf,
			ViewScope:              req.ViewScope,
			VisibilityPolicy:       req.VisibilityPolicy,
			RealEstateMarketValues: req.RealEstateMarketValues,
		}, policy)
		if err != nil {
			return ExportPacketResult{}, err
		}
		res.ScopeMeta = pkt.ScopeMeta
		res.Completeness = packetCompletenessFrom(pkt.Completeness.Complete, pkt.Completeness.MissingInputs)
		res.Estate = &pkt
		if format == PacketFormatSVG {
			res.SVG = pkt.SVG
		}

	default:
		return ExportPacketResult{}, contractjson.At("kind", validatePacketKindValue(req.Kind))
	}

	digest, err := ComputeExportPacketDigest(res)
	if err != nil {
		return ExportPacketResult{}, err
	}
	res.PacketDigest = digest
	return res, nil
}

func packetCompletenessFrom(complete bool, missing []string) PacketCompleteness {
	cloned := slices.Clone(missing)
	if cloned == nil {
		cloned = []string{}
	}
	return PacketCompleteness{
		Complete:      complete,
		MissingInputs: cloned,
	}
}

func isLowerSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
