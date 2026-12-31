package planning

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// ViewScope selects a deterministic, fail-closed, read-only least-privilege
// output redaction projection over a household snapshot.
//
// Security boundary (redaction vs. authorization):
//   - ViewScope is output redaction ONLY. It is NEVER caller authentication,
//     actor identity, household database isolation, or write authorization.
//   - ViewScope must NEVER be accepted on write operations and must NEVER
//     weaken read-only process defaults (such as `planfi mcp` without
//     `--allow-writes`), C6 proposal staging fences, or A3 write-policy
//     authorization.
//   - Embedding applications are responsible for authenticating callers,
//     isolating each household store, and binding the caller's role to the
//     requested ViewScope.
//   - Restricted scopes (ViewScope != ViewScopeFull) enforce the
//     zero-existence-oracle invariant: they never emit per-record redacted
//     counts, redacted ID placeholder stubs, or unscoped raw household digests.
type ViewScope string

const (
	// ViewScopeFull emits the complete household projection without role redaction.
	ViewScopeFull ViewScope = "full"
	// ViewScopeSpouse emits the household-partner projection, omitting local
	// document URIs and raw daily bank/card registers/FITIDs from secondary views.
	ViewScopeSpouse ViewScope = "spouse"
	// ViewScopeCPA emits the tax-preparer projection, omitting medical/financial
	// POAs, wills, insurance policies, daily bank/card swipes, utility metadata,
	// advisor notes, custody notes, and local document URIs.
	ViewScopeCPA ViewScope = "cpa"
	// ViewScopeEstateAttorney emits the estate-counsel projection, retaining
	// estate instruments, titling/beneficiaries, and estate docs while omitting
	// checking/card registers, utility portals/last-4s, policy numbers, tax
	// returns, advisor notes, custody notes, and local document URIs.
	ViewScopeEstateAttorney ViewScope = "estate_attorney"
	// ViewScopeInsuranceBroker emits the insurance-broker projection, retaining
	// policy schedules/beneficiaries and insurable assets while omitting policy
	// numbers, financial account IDs/balances/holdings, loans, estate
	// instruments, tax returns, advisor notes, custody notes, and local URIs.
	ViewScopeInsuranceBroker ViewScope = "insurance_broker"
	// ViewScopeExecutor emits the continuity/executor binder projection,
	// retaining accounts, property utilities/autopay, insurance policies
	// (including policyNumber), fiduciaries, and custody notes while omitting
	// daily bank/card swipes, FITIDs, advisor notes, and local document URIs.
	ViewScopeExecutor ViewScope = "executor"
	// ViewScopeCustom is the output-only marker emitted on ScopeProjectionMeta
	// when a non-preset VisibilityPolicy/v1 is active. ParseViewScope("custom")
	// and ViewScope.UnmarshalJSON always fail closed; ViewScopeCustom.IsRestricted()
	// is always true.
	ViewScopeCustom ViewScope = "custom"
)

// ViewScopeAuthorizationBoundaryNotice is the canonical machine-readable notice
// embedded in ScopeProjectionMeta to separate output redaction from caller
// authentication and write authorization.
const ViewScopeAuthorizationBoundaryNotice = "ViewScope is a deterministic read-only output redaction projection, not caller authentication, household isolation, or write authorization."

var allViewScopes = []ViewScope{
	ViewScopeFull,
	ViewScopeSpouse,
	ViewScopeCPA,
	ViewScopeEstateAttorney,
	ViewScopeInsuranceBroker,
	ViewScopeExecutor,
}

// AllViewScopes returns a freshly allocated slice of all six canonical
// ViewScope/v1 values.
func AllViewScopes() []ViewScope {
	return slices.Clone(allViewScopes)
}

// IsValid reports whether s is one of the six canonical ViewScope/v1 values.
func (s ViewScope) IsValid() bool {
	switch s {
	case ViewScopeFull,
		ViewScopeSpouse,
		ViewScopeCPA,
		ViewScopeEstateAttorney,
		ViewScopeInsuranceBroker,
		ViewScopeExecutor:
		return true
	default:
		return false
	}
}

// IsRestricted reports whether s is a non-full scope (including invalid values,
// which fail closed as restricted).
func (s ViewScope) IsRestricted() bool {
	return s != ViewScopeFull
}

// String returns the canonical wire value of s.
func (s ViewScope) String() string { return string(s) }

// ParseViewScope strictly validates an explicit ViewScope string, accepting
// only the exact lowercase tokens full, spouse, cpa, estate_attorney,
// insurance_broker, and executor. Unknown, uppercase, whitespace-padded,
// literal "null", or blank values are rejected with ErrInvalidInput at
// RFC 6901 pointer /viewScope.
func ParseViewScope(raw string) (ViewScope, error) {
	v := ViewScope(raw)
	if err := validateViewScopeValue(v); err != nil {
		return "", contractjson.At("viewScope", err)
	}
	return v, nil
}

// ResolveViewScope returns defaultScope when scope is omitted (""), or strictly
// validates an explicit scope via ParseViewScope.
func ResolveViewScope(scope, defaultScope ViewScope) (ViewScope, error) {
	if scope == "" {
		if err := validateViewScopeValue(defaultScope); err != nil {
			return "", contractjson.At("viewScope", err)
		}
		return defaultScope, nil
	}
	return ParseViewScope(string(scope))
}

// MarshalJSON encodes s as a JSON string, rejecting invalid ViewScope values.
func (s ViewScope) MarshalJSON() ([]byte, error) {
	if err := validateViewScopeValue(s); err != nil {
		return nil, contractjson.Invalid(err)
	}
	return json.Marshal(string(s))
}

// UnmarshalJSON strictly decodes a JSON string into a canonical ViewScope,
// rejecting null, non-strings, blank, uppercase, padded, and unknown values.
func (s *ViewScope) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return contractjson.Invalid(validateViewScopeValue(""))
	}
	var raw string
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return contractjson.Invalid(err)
	}
	v := ViewScope(raw)
	if err := validateViewScopeValue(v); err != nil {
		return contractjson.Invalid(err)
	}
	*s = v
	return nil
}

// ScopeProjectionMeta/v1 accompanies scoped read outputs, reporting the active
// ViewScope (one of the 6 presets, or output-only "custom" for custom policies),
// the canonical 64-hex PolicyDigest (populated only for custom policies and
// omitted for pure 6 presets), the static policy-omitted domain list
// (independent of database contents to preserve the zero-existence-oracle
// invariant), and the mandatory redaction-vs-authorization boundary notice.
type ScopeProjectionMeta struct {
	ViewScope                   ViewScope `json:"viewScope"`
	PolicyDigest                string    `json:"policyDigest,omitempty"`
	PolicyOmittedDomains        []string  `json:"policyOmittedDomains"`
	AuthorizationBoundaryNotice string    `json:"authorizationBoundaryNotice"`
}

func (m ScopeProjectionMeta) MarshalJSON() ([]byte, error) {
	if m.ViewScope != ViewScopeCustom {
		if err := validateViewScopeValue(m.ViewScope); err != nil {
			return nil, contractjson.Invalid(err)
		}
	}
	type wire struct {
		ViewScope                   string   `json:"viewScope"`
		PolicyDigest                string   `json:"policyDigest,omitempty"`
		PolicyOmittedDomains        []string `json:"policyOmittedDomains"`
		AuthorizationBoundaryNotice string   `json:"authorizationBoundaryNotice"`
	}
	return json.Marshal(wire{
		ViewScope:                   string(m.ViewScope),
		PolicyDigest:                m.PolicyDigest,
		PolicyOmittedDomains:        m.PolicyOmittedDomains,
		AuthorizationBoundaryNotice: m.AuthorizationBoundaryNotice,
	})
}

func (m *ScopeProjectionMeta) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ViewScope                   string   `json:"viewScope"`
		PolicyDigest                string   `json:"policyDigest,omitempty"`
		PolicyOmittedDomains        []string `json:"policyOmittedDomains"`
		AuthorizationBoundaryNotice string   `json:"authorizationBoundaryNotice"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	vs := ViewScope(wire.ViewScope)
	if vs != ViewScopeCustom {
		if err := validateViewScopeValue(vs); err != nil {
			return contractjson.At("viewScope", err)
		}
	}
	*m = ScopeProjectionMeta{
		ViewScope:                   vs,
		PolicyDigest:                wire.PolicyDigest,
		PolicyOmittedDomains:        wire.PolicyOmittedDomains,
		AuthorizationBoundaryNotice: wire.AuthorizationBoundaryNotice,
	}
	return nil
}

// Validate checks that m carries a valid preset ViewScope (with empty
// PolicyDigest) or ViewScopeCustom (with a valid 64-hex lowercase SHA-256
// PolicyDigest), a non-nil sorted PolicyOmittedDomains slice, and the exact
// ViewScopeAuthorizationBoundaryNotice.
func (m ScopeProjectionMeta) Validate() error {
	if m.ViewScope == ViewScopeCustom {
		if !isLowerHexSHA256(m.PolicyDigest) {
			return contractjson.At("policyDigest", errors.New("policyDigest must be a 64-character lowercase hex SHA-256 digest when viewScope is custom"))
		}
	} else {
		if _, err := ParseViewScope(string(m.ViewScope)); err != nil {
			return err
		}
		if m.PolicyDigest != "" {
			return contractjson.At("policyDigest", errors.New("policyDigest must be omitted for preset viewScope"))
		}
	}
	if m.PolicyOmittedDomains == nil {
		return contractjson.At("policyOmittedDomains", errors.New("policyOmittedDomains must be a non-nil array"))
	}
	for i, d := range m.PolicyOmittedDomains {
		if err := ValidateDocumentID(d); err != nil {
			return contractjson.At("policyOmittedDomains", contractjson.At(strconv.Itoa(i), err))
		}
		if i > 0 && m.PolicyOmittedDomains[i-1] >= d {
			return contractjson.At("policyOmittedDomains", contractjson.At(strconv.Itoa(i), errors.New("policyOmittedDomains must be strictly sorted ascending without duplicates")))
		}
	}
	if m.AuthorizationBoundaryNotice != ViewScopeAuthorizationBoundaryNotice {
		return contractjson.At("authorizationBoundaryNotice", errors.New("authorizationBoundaryNotice must match ViewScopeAuthorizationBoundaryNotice"))
	}
	return nil
}

// Static, database-independent policyOmittedDomains lists per ViewScope,
// sorted strictly ascending in byte order.
var viewScopePolicyOmittedDomains = map[ViewScope][]string{
	ViewScopeFull: {},
	ViewScopeSpouse: {
		"bank-register",
		"close-policy",
		"data-source",
		"document-uri",
		"evidence-ref",
		"extraction-intake",
		"household-currency-record",
		"source-record",
		"standing-authorization",
		"standing-authorization-usage",
		"sync-coverage",
	},
	ViewScopeExecutor: {
		"advisor-notes",
		"bank-register",
		"baseline-plan",
		"brokerage-trades",
		"change-proposal",
		"close-policy",
		"data-source",
		"document-uri",
		"evidence-ref",
		"exception-state",
		"extraction-intake",
		"household-currency-record",
		"household-goal",
		"household-life-event",
		"household-mandate",
		"hsa-receipt",
		"monthly-close",
		"private-business-k1",
		"quote",
		"scenario",
		"source-record",
		"standing-authorization",
		"standing-authorization-usage",
		"sync-coverage",
		"tax-year-position",
	},
	ViewScopeEstateAttorney: {
		"advisor-notes",
		"bank-register",
		"baseline-plan",
		"brokerage-lots",
		"change-proposal",
		"close-policy",
		"data-source",
		"document-uri",
		"evidence-ref",
		"exception-state",
		"extraction-intake",
		"household-currency-record",
		"household-goal",
		"household-life-event",
		"household-mandate",
		"hsa-receipt",
		"monthly-close",
		"other-asset-custody-note",
		"policy-number",
		"private-business-k1",
		"property-cost-basis",
		"property-utilities",
		"quote",
		"scenario",
		"source-record",
		"standing-authorization",
		"standing-authorization-usage",
		"sync-coverage",
		"tax-documents",
		"tax-year-position",
	},
	ViewScopeCPA: {
		"advisor-notes",
		"bank-register",
		"baseline-plan",
		"change-proposal",
		"close-policy",
		"data-source",
		"document-uri",
		"estate-appointments",
		"estate-will-and-poa",
		"evidence-ref",
		"exception-state",
		"extraction-intake",
		"household-currency-record",
		"household-goal",
		"household-life-event",
		"household-mandate",
		"insurance-policy",
		"monthly-close",
		"other-asset-custody-note",
		"ownership-beneficiaries",
		"property-utilities",
		"quote",
		"scenario",
		"source-record",
		"standing-authorization",
		"standing-authorization-usage",
		"sync-coverage",
	},
	ViewScopeInsuranceBroker: {
		"advisor-notes",
		"bank-register",
		"baseline-plan",
		"brokerage-lots",
		"change-proposal",
		"close-policy",
		"data-source",
		"document-uri",
		"equity-grant",
		"estate-instrument",
		"evidence-ref",
		"exception-state",
		"extraction-intake",
		"household-currency-record",
		"household-goal",
		"household-life-event",
		"household-mandate",
		"hsa-receipt",
		"investment-account",
		"lender-loan",
		"monthly-close",
		"non-insurable-other-assets",
		"other-asset-custody-note",
		"ownership-edge",
		"policy-number",
		"private-business-k1",
		"property-cost-basis",
		"property-utilities",
		"quote",
		"scenario",
		"source-record",
		"standing-authorization",
		"standing-authorization-usage",
		"sync-coverage",
		"tax-documents",
		"tax-year-position",
	},
}

// ScopePolicyOmittedDomains returns a freshly allocated, non-nil, sorted slice
// of domains statically omitted by scope's policy (empty [] for ViewScopeFull).
// Unknown scopes fail closed by returning []string{"all"}.
func ScopePolicyOmittedDomains(scope ViewScope) []string {
	domains, ok := viewScopePolicyOmittedDomains[scope]
	if !ok {
		return []string{"all"}
	}
	if len(domains) == 0 {
		return []string{}
	}
	return slices.Clone(domains)
}

// NewScopeProjectionMeta constructs the canonical ScopeProjectionMeta/v1 for
// scope, failing closed with ErrInvalidInput at /viewScope if scope is invalid.
func NewScopeProjectionMeta(scope ViewScope) (ScopeProjectionMeta, error) {
	valid, err := ParseViewScope(string(scope))
	if err != nil {
		return ScopeProjectionMeta{}, err
	}
	return ScopeProjectionMeta{
		ViewScope:                   valid,
		PolicyOmittedDomains:        ScopePolicyOmittedDomains(valid),
		AuthorizationBoundaryNotice: ViewScopeAuthorizationBoundaryNotice,
	}, nil
}

// NewScopeProjectionMetaForPolicy constructs the canonical ScopeProjectionMeta/v1
// for a CompiledVisibilityPolicy. Pure 6-preset policies return byte-identical
// preset metadata (with PolicyDigest omitted); custom policies emit
// ViewScopeCustom, the 64-hex PolicyDigest, and static database-independent
// PolicyOmittedDomains without echoing raw denyAssetRefs IDs.
func NewScopeProjectionMetaForPolicy(policy *CompiledVisibilityPolicy) (ScopeProjectionMeta, error) {
	if policy == nil || !isLowerHexSHA256(policy.digest) {
		return ScopeProjectionMeta{}, contractjson.At("visibilityPolicy", errors.New("visibilityPolicy must not be nil"))
	}
	if preset, ok := policy.PresetScope(); ok {
		return NewScopeProjectionMeta(preset)
	}
	return ScopeProjectionMeta{
		ViewScope:                   ViewScopeCustom,
		PolicyDigest:                policy.Digest(),
		PolicyOmittedDomains:        policy.PolicyOmittedDomains(),
		AuthorizationBoundaryNotice: ViewScopeAuthorizationBoundaryNotice,
	}, nil
}

// auditDomainScopeDisposition records whether a registered C0 AuditLog domain
// is allowed under a restricted ViewScope, and when denied, the exact
// disclosure token expected in viewScopePolicyOmittedDomains[scope].
// When allow is false and omittedToken is empty, the disclosure token defaults
// to the domain ID itself.
type auditDomainScopeDisposition struct {
	defined      bool
	allow        bool
	omittedToken string
}

var (
	auditDomainAllow = auditDomainScopeDisposition{defined: true, allow: true}
	auditDomainDeny  = auditDomainScopeDisposition{defined: true, allow: false}
)

func auditDomainDenyAs(omittedToken string) auditDomainScopeDisposition {
	return auditDomainScopeDisposition{defined: true, allow: false, omittedToken: omittedToken}
}

func (d auditDomainScopeDisposition) effectiveOmittedToken(domain string) string {
	if d.omittedToken != "" {
		return d.omittedToken
	}
	return domain
}

// auditDomainScopePolicy declares the explicit disposition of one registered
// C0 AuditLog domain across all five non-full ViewScope presets.
type auditDomainScopePolicy struct {
	spouse          auditDomainScopeDisposition
	executor        auditDomainScopeDisposition
	estateAttorney  auditDomainScopeDisposition
	cpa             auditDomainScopeDisposition
	insuranceBroker auditDomainScopeDisposition
}

func (p auditDomainScopePolicy) forScope(scope ViewScope) (auditDomainScopeDisposition, bool) {
	switch scope {
	case ViewScopeSpouse:
		return p.spouse, true
	case ViewScopeExecutor:
		return p.executor, true
	case ViewScopeEstateAttorney:
		return p.estateAttorney, true
	case ViewScopeCPA:
		return p.cpa, true
	case ViewScopeInsuranceBroker:
		return p.insuranceBroker, true
	default:
		return auditDomainScopeDisposition{}, false
	}
}

// auditDomainScopeDispositions is the single declarative policy table mapping
// every registered C0 auditLogSources domain ID to its explicit disposition
// across all five non-full ViewScope presets (spouse, executor,
// estate_attorney, cpa, insurance_broker).
//
// ViewScopeFull allows every domain registered in auditLogSourceByDomain.
// Unknown scopes and unknown domains always fail closed (false).
// TestViewScopeAuditDomainRegistryExhaustiveness enforces 1:1 coverage with
// auditLogSources and disclosure consistency with viewScopePolicyOmittedDomains.
var auditDomainScopeDispositions = map[string]auditDomainScopePolicy{
	"advisor-contact": {
		spouse:          auditDomainAllow,
		executor:        auditDomainAllow,
		estateAttorney:  auditDomainAllow,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainAllow,
	},
	"baseline-plan": {
		spouse:          auditDomainAllow,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"change-proposal": {
		spouse:          auditDomainAllow,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"close-policy": {
		spouse:          auditDomainDeny,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"data-source": {
		spouse:          auditDomainDeny,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"decision-record": {
		spouse:          auditDomainAllow,
		executor:        auditDomainAllow,
		estateAttorney:  auditDomainAllow,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainAllow,
	},
	"document-ref": {
		spouse:          auditDomainAllow,
		executor:        auditDomainAllow,
		estateAttorney:  auditDomainAllow,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainAllow,
	},
	"equity-grant": {
		spouse:          auditDomainAllow,
		executor:        auditDomainAllow,
		estateAttorney:  auditDomainAllow,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainDeny,
	},
	"estate-instrument": {
		spouse:          auditDomainAllow,
		executor:        auditDomainAllow,
		estateAttorney:  auditDomainAllow,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainDeny,
	},
	"evidence-ref": {
		spouse:          auditDomainDeny,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"exception-state": {
		spouse:          auditDomainAllow,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"extraction-intake": {
		spouse:          auditDomainDeny,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"household-currency-record": {
		spouse:          auditDomainDeny,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"household-entity": {
		spouse:          auditDomainAllow,
		executor:        auditDomainAllow,
		estateAttorney:  auditDomainAllow,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainAllow,
	},
	"household-goal": {
		spouse:          auditDomainAllow,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"household-life-event": {
		spouse:          auditDomainAllow,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"household-mandate": {
		spouse:          auditDomainAllow,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"hsa-receipt": {
		spouse:          auditDomainAllow,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainDeny,
	},
	"insurance-policy": {
		spouse:          auditDomainAllow,
		executor:        auditDomainAllow,
		estateAttorney:  auditDomainAllow,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainAllow,
	},
	"monthly-close": {
		spouse:          auditDomainAllow,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"other-asset": {
		spouse:          auditDomainAllow,
		executor:        auditDomainAllow,
		estateAttorney:  auditDomainAllow,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainAllow,
	},
	"ownership-edge": {
		spouse:          auditDomainAllow,
		executor:        auditDomainAllow,
		estateAttorney:  auditDomainAllow,
		cpa:             auditDomainDenyAs("ownership-beneficiaries"),
		insuranceBroker: auditDomainDeny,
	},
	"private-business-k1": {
		spouse:          auditDomainAllow,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainDeny,
	},
	"quote": {
		spouse:          auditDomainAllow,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"real-estate-property": {
		spouse:          auditDomainAllow,
		executor:        auditDomainAllow,
		estateAttorney:  auditDomainAllow,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainAllow,
	},
	"scenario": {
		spouse:          auditDomainAllow,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"source-record": {
		spouse:          auditDomainDeny,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"standing-authorization": {
		spouse:          auditDomainDeny,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"standing-authorization-usage": {
		spouse:          auditDomainDeny,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"sync-coverage": {
		spouse:          auditDomainDeny,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainDeny,
		insuranceBroker: auditDomainDeny,
	},
	"tax-year-position": {
		spouse:          auditDomainAllow,
		executor:        auditDomainDeny,
		estateAttorney:  auditDomainDeny,
		cpa:             auditDomainAllow,
		insuranceBroker: auditDomainDeny,
	},
}

// ScopeAllowsAuditDomain reports whether C0 AuditLog domain is permitted to be
// scanned and emitted under scope. Unknown scopes and unknown domains fail
// closed (false).
func ScopeAllowsAuditDomain(scope ViewScope, domain string) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsAuditDomain(domain)
}

// ScopeAllowsAuditProposalID reports whether AuditLogEntry.ProposalID is
// permitted under scope. External advisor scopes (cpa, estate_attorney,
// insurance_broker) and unknown scopes omit proposalId.
func ScopeAllowsAuditProposalID(scope ViewScope) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsFieldGroup(VisibilityFieldAuditProposalID)
}

// ScopeAllowsEstateInstrument reports whether an EstateInstrument of kind is
// permitted under scope according to the canonical 6-Scope Policy Matrix.
func ScopeAllowsEstateInstrument(scope ViewScope, kind EstateInstrumentKind) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsEstateInstrument(kind)
}

// ScopeAllowsEstateAppointments reports whether EstateInstrument fiduciary
// appointments (trustees, executors, guardians, POA agents) are permitted
// under scope. CPA sees trust entity/title only (no appointments).
func ScopeAllowsEstateAppointments(scope ViewScope) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsFieldGroup(VisibilityFieldEstateAppointments)
}

// ScopeAllowsDocumentRef reports whether a DocumentRef with kind and poaType
// is permitted under scope according to the canonical 6-Scope Policy Matrix.
// Invalid kind/poaType combinations fail closed (false).
func ScopeAllowsDocumentRef(scope ViewScope, kind DocumentKind, poaType POAType) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsDocumentRef(kind, poaType)
}

// ScopeAllowsDocumentURI reports whether local filesystem/vault DocumentRef.URI
// paths may be emitted under scope. Only ViewScopeFull permits URI emission.
func ScopeAllowsDocumentURI(scope ViewScope) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsFieldGroup(VisibilityFieldDocumentURI)
}

// ScopeAllowsAdvisorContact reports whether an AdvisorContact with role is
// permitted under scope according to the canonical 6-Scope Policy Matrix.
func ScopeAllowsAdvisorContact(scope ViewScope, role AdvisorRole) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsAdvisorContact(role)
}

// ScopeAllowsAdvisorNotes reports whether AdvisorContact.Notes may be emitted
// under scope (full and spouse only; omitted for executor and external advisors).
func ScopeAllowsAdvisorNotes(scope ViewScope) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsFieldGroup(VisibilityFieldAdvisorNotes)
}

// ScopeAllowsDecisionRecord reports whether a DecisionRecord in category is
// permitted under scope according to the canonical 6-Scope Policy Matrix.
func ScopeAllowsDecisionRecord(scope ViewScope, category DecisionCategory) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsDecisionRecord(category)
}

// ScopeAllowsDecisionRationale reports whether DecisionRecord.Rationale may be
// emitted under scope (omitted for external advisor scopes).
func ScopeAllowsDecisionRationale(scope ViewScope) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsFieldGroup(VisibilityFieldDecisionRationale)
}

// ScopeAllowsOtherAsset reports whether an OtherAsset of kind is permitted
// under scope. Insurance brokers see only insurable tangible kinds (vehicle,
// boat, collectible).
func ScopeAllowsOtherAsset(scope ViewScope, kind OtherAssetKind) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsOtherAsset(kind)
}

// ScopeAllowsOtherAssetCustodyNote reports whether OtherAsset.CustodyNote may
// be emitted under scope (full, spouse, executor only).
func ScopeAllowsOtherAssetCustodyNote(scope ViewScope) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsFieldGroup(VisibilityFieldOtherAssetCustodyNote)
}

// ScopeAllowsOtherAssetCostBasis reports whether OtherAsset.CostBasisUSD may be
// emitted under scope (full, spouse, executor, cpa).
func ScopeAllowsOtherAssetCostBasis(scope ViewScope) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsFieldGroup(VisibilityFieldOtherAssetCostBasis)
}

// ScopeAllowsInsurancePolicyNumber reports whether InsurancePolicy.PolicyNumber
// may be emitted under scope (full, spouse, executor only).
func ScopeAllowsInsurancePolicyNumber(scope ViewScope) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsFieldGroup(VisibilityFieldInsurancePolicyNumber)
}

// ScopeAllowsPropertyUtilities reports whether per-property utility and
// RecurringObligationMeta records (provider, autopay, accountNumberLast4,
// paymentMethodRef, portalUrl) are permitted under scope.
func ScopeAllowsPropertyUtilities(scope ViewScope) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsFieldGroup(VisibilityFieldPropertyUtilities)
}

// ScopeAllowsPropertyCostBasis reports whether real estate cost basis / IRC
// §121/§1016 adjustment figures are permitted under scope.
func ScopeAllowsPropertyCostBasis(scope ViewScope) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsFieldGroup(VisibilityFieldPropertyCostBasis)
}

// ScopeAllowsBankRegister reports whether raw daily bank/card register details
// (BankPosting, card swipes, FITID, raw Bank/Account, MerchantRule) are
// permitted under scope. Only ViewScopeFull permits raw daily bank registers.
func ScopeAllowsBankRegister(scope ViewScope) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsFieldGroup(VisibilityFieldBankRegister)
}

// ScopeAllowsHealthFlagCategory reports whether a HouseholdGraph health flag
// category (ownership, documents, coverage, continuity) is permitted under
// scope. Unknown scopes and unknown categories fail closed (false).
func ScopeAllowsHealthFlagCategory(scope ViewScope, category string) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsHealthFlagCategory(GraphHealthFlagCategory(category))
}

// ScopeAllowsGraphNodeKind reports whether a HouseholdGraph node kind
// (entity, estate_instrument, account, property, loan, policy, grant,
// other_asset, document, contact, obligation) is permitted under scope.
// Mixed-sensitivity node kinds (estate_instrument, other_asset, document,
// contact) must additionally pass their record-level policy helper.
func ScopeAllowsGraphNodeKind(scope ViewScope, kind string) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsGraphNodeKind(GraphNodeKind(kind))
}

// ScopeAllowsGraphEdgeKind reports whether a HouseholdGraph edge kind
// (ownership, trust_funding, fiduciary_appointment, beneficiary, insured_by,
// insures_asset, secured_by, payment_autopay, document_provenance,
// advisor_link) is permitted under scope.
func ScopeAllowsGraphEdgeKind(scope ViewScope, kind string) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsGraphEdgeKind(GraphEdgeKind(kind))
}

// AuditLogCoveredDomainsForScope returns the deterministic sorted list of C0
// audit-log domains permitted under scope. For ViewScopeFull it matches
// AuditLogCoveredDomains(). Unknown scopes return a non-nil empty slice.
func AuditLogCoveredDomainsForScope(scope ViewScope) []string {
	p, err := CompileViewScope(scope)
	if err != nil {
		return []string{}
	}
	return p.AuditLogCoveredDomains()
}

func scopeAllowsAllDocumentKinds(scope ViewScope) bool {
	p, err := CompileViewScope(scope)
	if err != nil {
		return false
	}
	return p.AllowsAllDocumentKinds()
}

func failClosedScopeMeta(scope ViewScope) ScopeProjectionMeta {
	if meta, err := NewScopeProjectionMeta(scope); err == nil {
		return meta
	}
	return ScopeProjectionMeta{
		ViewScope:                   scope,
		PolicyOmittedDomains:        []string{"all"},
		AuthorizationBoundaryNotice: ViewScopeAuthorizationBoundaryNotice,
	}
}

// validateViewScopeString is used internally where an explicit non-empty scope
// string must be validated without re-wrapping /viewScope.
func validateViewScopeValue(v ViewScope) error {
	if !v.IsValid() {
		return fmt.Errorf("viewScope must be full, spouse, cpa, estate_attorney, insurance_broker, or executor")
	}
	return nil
}
