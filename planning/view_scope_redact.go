package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	engine "github.com/KameronKales/planfi-cli"
)

// ProjectedDocumentRef is the fail-closed ViewScope allowlist projection of a
// DocumentRef. URI is emitted only for ViewScopeFull and omitted for every
// restricted scope; LinkedRefs contains only visible node references sorted
// in canonical AssetRef order.
type ProjectedDocumentRef struct {
	ID            string       `json:"id"`
	Kind          DocumentKind `json:"kind"`
	Title         string       `json:"title"`
	URI           string       `json:"uri,omitempty"`
	SHA256        string       `json:"sha256"`
	EffectiveDate string       `json:"effectiveDate"`
	ExpiresOn     string       `json:"expiresOn,omitempty"`
	VerifiedAt    string       `json:"verifiedAt,omitempty"`
	TaxYear       int          `json:"taxYear,omitempty"`
	POAType       POAType      `json:"poaType,omitempty"`
	LinkedRefs    []AssetRef   `json:"linkedRefs"`
}

// RedactDocumentRefWithPolicy constructs a fresh allowlisted ProjectedDocumentRef
// for doc under policy. It fails closed (returns _, false) when policy is nil,
// the "document-ref" domain is disallowed, the document's kind/poaType is
// disallowed, its doc:<id> AssetRef is explicitly denied, its
// taxYear/effectiveDate falls outside policy bounds, or (in allowAssetRefs
// mode) neither doc:<id> is explicitly allowed nor any of its LinkedRefs
// survives visibility filtering. URI is emitted only when policy allows
// VisibilityFieldDocumentURI.
func RedactDocumentRefWithPolicy(
	doc DocumentRef,
	policy *CompiledVisibilityPolicy,
	visibleNodeRefs map[AssetRef]struct{},
) (ProjectedDocumentRef, bool) {
	if policy == nil || !policy.AllowsDomain("document-ref") || !policy.AllowsDocumentRef(doc.Kind, doc.POAType) {
		return ProjectedDocumentRef{}, false
	}
	docRef, refErr := FormatAssetRef(AssetRefDoc, doc.ID)
	if refErr == nil && policy.IsDocumentRefExplicitlyDenied(docRef) {
		return ProjectedDocumentRef{}, false
	}
	if policy.HasTaxYearFilter() {
		if isTaxSpecificDocumentKind(doc.Kind) {
			if doc.TaxYear <= 0 || !policy.AllowsTaxYear(doc.TaxYear) {
				return ProjectedDocumentRef{}, false
			}
		} else if doc.TaxYear > 0 && !policy.AllowsTaxYear(doc.TaxYear) {
			return ProjectedDocumentRef{}, false
		}
	}
	if policy.HasEffectiveRange() {
		if !policy.AllowsCivilDate(doc.EffectiveDate) {
			return ProjectedDocumentRef{}, false
		}
	}
	linked := filterVisibleAssetRefsForPolicy(doc.LinkedRefs, policy, visibleNodeRefs)
	if policy.HasAllowAssetRefs() {
		explicitlyAllowed := refErr == nil && policy.IsAssetRefExplicitlyAllowed(docRef)
		if !explicitlyAllowed && len(linked) == 0 {
			return ProjectedDocumentRef{}, false
		}
	}
	out := ProjectedDocumentRef{
		ID:            doc.ID,
		Kind:          doc.Kind,
		Title:         doc.Title,
		SHA256:        doc.SHA256,
		EffectiveDate: doc.EffectiveDate,
		ExpiresOn:     doc.ExpiresOn,
		VerifiedAt:    doc.VerifiedAt,
		TaxYear:       doc.TaxYear,
		POAType:       doc.POAType,
		LinkedRefs:    linked,
	}
	if policy.AllowsFieldGroup(VisibilityFieldDocumentURI) {
		out.URI = doc.URI
	}
	return out, true
}

// RedactDocumentRef constructs a fresh allowlisted ProjectedDocumentRef for
// doc under scope. It fails closed (returns _, false) when scope or the
// document's kind/poaType is not permitted, strips URI whenever scope != full,
// and filters LinkedRefs strictly to visibleNodeRefs without mutating doc.
//
// When visibleNodeRefs is nil: ViewScopeFull retains all doc.LinkedRefs (sorted
// and deduplicated), while restricted scopes fail closed with an empty
// non-nil LinkedRefs slice so hidden references can never leak.
func RedactDocumentRef(
	doc DocumentRef,
	scope ViewScope,
	visibleNodeRefs map[AssetRef]struct{},
) (ProjectedDocumentRef, bool) {
	policy, err := CompileViewScope(scope)
	if err != nil {
		return ProjectedDocumentRef{}, false
	}
	return RedactDocumentRefWithPolicy(doc, policy, visibleNodeRefs)
}

// ProjectedAdvisorContact is the fail-closed ViewScope allowlist projection of
// an AdvisorContact. Notes are stripped for restricted advisor/executor scopes,
// and LinkedRefs contains only visible node references sorted in canonical
// AssetRef order.
type ProjectedAdvisorContact struct {
	ID         string      `json:"id"`
	Role       AdvisorRole `json:"role"`
	Name       string      `json:"name"`
	Firm       string      `json:"firm,omitempty"`
	Email      string      `json:"email,omitempty"`
	Phone      string      `json:"phone,omitempty"`
	Notes      string      `json:"notes,omitempty"`
	LinkedRefs []AssetRef  `json:"linkedRefs"`
}

// RedactAdvisorContactWithPolicy constructs a fresh allowlisted
// ProjectedAdvisorContact for contact under policy. It fails closed (returns _,
// false) when policy is nil, the "advisor-contact" domain is disallowed,
// contact.Role is disallowed, or (in allowAssetRefs mode) no LinkedRef survives
// visibility filtering. Notes are emitted only when policy allows
// VisibilityFieldAdvisorNotes.
func RedactAdvisorContactWithPolicy(
	contact AdvisorContact,
	policy *CompiledVisibilityPolicy,
	visibleNodeRefs map[AssetRef]struct{},
) (ProjectedAdvisorContact, bool) {
	if policy == nil || !policy.AllowsDomain("advisor-contact") || !policy.AllowsAdvisorContact(contact.Role) {
		return ProjectedAdvisorContact{}, false
	}
	linked := filterVisibleAssetRefsForPolicy(contact.LinkedRefs, policy, visibleNodeRefs)
	if policy.HasAllowAssetRefs() && len(linked) == 0 {
		return ProjectedAdvisorContact{}, false
	}
	out := ProjectedAdvisorContact{
		ID:         contact.ID,
		Role:       contact.Role,
		Name:       contact.Name,
		Firm:       contact.Firm,
		Email:      contact.Email,
		Phone:      contact.Phone,
		LinkedRefs: linked,
	}
	if policy.AllowsFieldGroup(VisibilityFieldAdvisorNotes) {
		out.Notes = contact.Notes
	}
	return out, true
}

// RedactAdvisorContact constructs a fresh allowlisted ProjectedAdvisorContact
// for contact under scope. It fails closed (returns _, false) when scope or
// contact.Role is not permitted, strips Notes on restricted advisor/executor
// scopes, and filters LinkedRefs strictly to visibleNodeRefs without mutating
// contact.
func RedactAdvisorContact(
	contact AdvisorContact,
	scope ViewScope,
	visibleNodeRefs map[AssetRef]struct{},
) (ProjectedAdvisorContact, bool) {
	policy, err := CompileViewScope(scope)
	if err != nil {
		return ProjectedAdvisorContact{}, false
	}
	return RedactAdvisorContactWithPolicy(contact, policy, visibleNodeRefs)
}

func filterVisibleAssetRefsForPolicy(
	refs []AssetRef,
	policy *CompiledVisibilityPolicy,
	visibleNodeRefs map[AssetRef]struct{},
) []AssetRef {
	if len(refs) == 0 || policy == nil {
		return []AssetRef{}
	}
	if visibleNodeRefs == nil && policy.IsRestricted() {
		return []AssetRef{}
	}
	hasAssetFilter := policy.HasAssetRefFilter()
	filtered := make([]AssetRef, 0, len(refs))
	for _, ref := range refs {
		if visibleNodeRefs != nil {
			if _, ok := visibleNodeRefs[ref]; !ok {
				continue
			}
		}
		if hasAssetFilter && !policy.AllowsAssetRef(ref) {
			continue
		}
		filtered = append(filtered, ref)
	}
	if len(filtered) == 0 {
		return []AssetRef{}
	}
	SortAssetRefs(filtered)
	filtered = slices.Compact(filtered)
	return slices.Clip(filtered)
}

func filterVisibleAssetRefs(
	refs []AssetRef,
	scope ViewScope,
	visibleNodeRefs map[AssetRef]struct{},
) []AssetRef {
	policy, err := CompileViewScope(scope)
	if err != nil {
		return []AssetRef{}
	}
	return filterVisibleAssetRefsForPolicy(refs, policy, visibleNodeRefs)
}

// RedactedForecastReceipt is the fail-closed ViewScope projection of a
// ForecastReceipt. For any scope != ViewScopeFull, IntegrityDigest is cleared
// and recorded under OriginalIntegrityDigest with Redacted=true so a redacted
// receipt can never masquerade as a replayable replay-forecast input.
type RedactedForecastReceipt struct {
	Redacted                bool                      `json:"redacted"`
	ScopeMeta               ScopeProjectionMeta       `json:"scopeMeta"`
	ReceiptVersion          int                       `json:"receiptVersion,omitempty"`
	EngineVersion           string                    `json:"engineVersion"`
	TaxRulesVersion         string                    `json:"taxRulesVersion"`
	CalculatedAt            time.Time                 `json:"calculatedAt"`
	IntegrityDigest         string                    `json:"integrityDigest,omitempty"`
	OriginalIntegrityDigest string                    `json:"originalIntegrityDigest,omitempty"`
	Scenario                string                    `json:"scenario,omitempty"`
	ScenarioRevision        Revision                  `json:"scenarioRevision,omitempty"`
	Months                  int                       `json:"months,omitempty"`
	EffectivePlan           json.RawMessage           `json:"effectivePlan,omitempty"`
	HistorySource           string                    `json:"historySource,omitempty"`
	History                 json.RawMessage           `json:"history,omitempty"`
	Quotes                  map[string]ForecastQuote  `json:"quotes,omitempty"`
	RentalMarkets           []engine.RentalMarket     `json:"rentalMarkets,omitempty"`
	AccountSources          []InventoryForecastSource `json:"accountSources,omitempty"`
	BudgetCashSource        *ForecastBudgetSource     `json:"budgetCashSource,omitempty"`
	Rows                    []MonthBalance            `json:"rows,omitempty"`
}

// RedactForecastReceiptWithPolicy constructs a fresh, deep-copied
// RedactedForecastReceipt for receipt under policy without mutating receipt
// (Financial Case F-4):
//   - Unrestricted ViewScopeFull preserves all receipt fields with Redacted=false.
//   - Any non-full policy (including custom policies derived from baseScope: full
//     with any restriction, or a nil policy) MUST set Redacted=true, clear
//     IntegrityDigest, record OriginalIntegrityDigest, include EffectivePlan /
//     History / Quotes / RentalMarkets / AccountSources / BudgetCashSource ONLY
//     when VisibilityFieldReceiptInputs is allowed, and include Scenario /
//     ScenarioRevision / Months / Rows ONLY when VisibilityFieldReceiptRows is
//     allowed.
func RedactForecastReceiptWithPolicy(receipt ForecastReceipt, policy *CompiledVisibilityPolicy) RedactedForecastReceipt {
	if policy == nil {
		policy = newDenyAllCompiledPolicy()
	}
	meta, err := NewScopeProjectionMetaForPolicy(policy)
	if err != nil {
		policy = newDenyAllCompiledPolicy()
		meta, _ = NewScopeProjectionMetaForPolicy(policy)
	}
	if policy.IsFull() {
		return RedactedForecastReceipt{
			Redacted:         false,
			ScopeMeta:        meta,
			ReceiptVersion:   receipt.ReceiptVersion,
			EngineVersion:    receipt.EngineVersion,
			TaxRulesVersion:  receipt.TaxRulesVersion,
			CalculatedAt:     receipt.CalculatedAt,
			IntegrityDigest:  receipt.IntegrityDigest,
			Scenario:         receipt.Scenario,
			ScenarioRevision: receipt.ScenarioRevision,
			Months:           receipt.Months,
			EffectivePlan:    bytes.Clone(receipt.EffectivePlan),
			HistorySource:    receipt.HistorySource,
			History:          bytes.Clone(receipt.History),
			Quotes:           cloneForecastQuotes(receipt.Quotes),
			RentalMarkets:    cloneRentalMarkets(receipt.RentalMarkets),
			AccountSources:   cloneInventoryForecastSources(receipt.AccountSources),
			BudgetCashSource: cloneForecastBudgetSource(receipt.BudgetCashSource),
			Rows:             cloneMonthBalances(receipt.Rows),
		}
	}
	out := RedactedForecastReceipt{
		Redacted:                true,
		ScopeMeta:               meta,
		EngineVersion:           receipt.EngineVersion,
		TaxRulesVersion:         receipt.TaxRulesVersion,
		CalculatedAt:            receipt.CalculatedAt,
		OriginalIntegrityDigest: receipt.IntegrityDigest,
	}
	if policy.AllowsFieldGroup(VisibilityFieldReceiptInputs) {
		out.EffectivePlan = bytes.Clone(receipt.EffectivePlan)
		out.HistorySource = receipt.HistorySource
		out.History = bytes.Clone(receipt.History)
		out.Quotes = cloneForecastQuotes(receipt.Quotes)
		out.RentalMarkets = cloneRentalMarkets(receipt.RentalMarkets)
		out.AccountSources = cloneInventoryForecastSources(receipt.AccountSources)
		out.BudgetCashSource = cloneForecastBudgetSource(receipt.BudgetCashSource)
	}
	if policy.AllowsFieldGroup(VisibilityFieldReceiptRows) {
		out.Scenario = receipt.Scenario
		out.ScenarioRevision = receipt.ScenarioRevision
		out.Months = receipt.Months
		out.Rows = cloneMonthBalances(receipt.Rows)
	}
	return out
}

// RedactForecastReceipt constructs a fresh, deep-copied RedactedForecastReceipt
// for receipt under scope without mutating receipt:
//   - ViewScopeFull preserves all receipt fields with Redacted=false.
//   - ViewScopeSpouse preserves envelope metadata, Scenario/ScenarioRevision,
//     Months, and projected Rows while stripping EffectivePlan, History,
//     Quotes, RentalMarkets, AccountSources, and BudgetCashSource and clearing
//     IntegrityDigest (recording OriginalIntegrityDigest and Redacted=true).
//   - External/executor scopes (cpa, estate_attorney, insurance_broker,
//     executor) and any unknown scope emit only non-sensitive envelope metadata
//     (EngineVersion, TaxRulesVersion, CalculatedAt, OriginalIntegrityDigest,
//     Redacted=true, ScopeMeta).
func RedactForecastReceipt(receipt ForecastReceipt, scope ViewScope) RedactedForecastReceipt {
	policy, err := CompileViewScope(scope)
	if err != nil {
		return RedactedForecastReceipt{
			Redacted:                true,
			ScopeMeta:               failClosedScopeMeta(scope),
			EngineVersion:           receipt.EngineVersion,
			TaxRulesVersion:         receipt.TaxRulesVersion,
			CalculatedAt:            receipt.CalculatedAt,
			OriginalIntegrityDigest: receipt.IntegrityDigest,
		}
	}
	return RedactForecastReceiptWithPolicy(receipt, policy)
}

func cloneForecastQuotes(in map[string]ForecastQuote) map[string]ForecastQuote {
	if in == nil {
		return nil
	}
	out := make(map[string]ForecastQuote, len(in))
	for k, q := range in {
		cp := ForecastQuote{
			PriceUSD: q.PriceUSD,
			Source:   q.Source,
		}
		if q.AsOf != nil {
			s := *q.AsOf
			cp.AsOf = &s
		}
		out[k] = cp
	}
	return out
}

func cloneRentalMarkets(in []engine.RentalMarket) []engine.RentalMarket {
	if in == nil {
		return nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return slices.Clone(in)
	}
	var out []engine.RentalMarket
	if err := json.Unmarshal(raw, &out); err != nil {
		return slices.Clone(in)
	}
	return out
}

func cloneInventoryForecastSources(in []InventoryForecastSource) []InventoryForecastSource {
	if in == nil {
		return nil
	}
	out := make([]InventoryForecastSource, len(in))
	for i, src := range in {
		cp := src
		if src.DesignatedRothBasis != nil {
			v := *src.DesignatedRothBasis
			cp.DesignatedRothBasis = &v
		}
		if src.DesignatedRothBalance != nil {
			v := *src.DesignatedRothBalance
			cp.DesignatedRothBalance = &v
		}
		if src.BrokerageAllocation != nil {
			v := *src.BrokerageAllocation
			cp.BrokerageAllocation = &v
		}
		out[i] = cp
	}
	return out
}

func cloneForecastBudgetSource(in *ForecastBudgetSource) *ForecastBudgetSource {
	if in == nil {
		return nil
	}
	cp := *in
	return &cp
}

func cloneMonthBalances(in []MonthBalance) []MonthBalance {
	if in == nil {
		return nil
	}
	type plainMonthBalance MonthBalance
	plainIn := make([]plainMonthBalance, len(in))
	for i, row := range in {
		plainIn[i] = plainMonthBalance(row)
	}
	raw, err := json.Marshal(plainIn)
	if err == nil {
		var plainOut []plainMonthBalance
		if err := json.Unmarshal(raw, &plainOut); err == nil {
			out := make([]MonthBalance, len(plainOut))
			for i, row := range plainOut {
				out[i] = MonthBalance(row)
			}
			return out
		}
	}
	out := make([]MonthBalance, len(in))
	for i, row := range in {
		cp := row
		cp.PrivateMortgageInsurance = slices.Clone(row.PrivateMortgageInsurance)
		cp.PurchaseLoans = slices.Clone(row.PurchaseLoans)
		out[i] = cp
	}
	return out
}

type scopedInputError struct {
	pointer string
	msg     string
}

func (e *scopedInputError) Error() string        { return e.msg }
func (e *scopedInputError) Unwrap() error        { return ErrInvalidInput }
func (e *scopedInputError) InputPointer() string { return e.pointer }

const maxSafeArrayIndexDigits = 6

type safePointerNode struct {
	children map[string]*safePointerNode
	arrayEl  *safePointerNode
}

var (
	safePointerLeaf  = &safePointerNode{}
	safePointerArray = &safePointerNode{arrayEl: safePointerLeaf}

	safeVisibilityPolicyPointerNode = &safePointerNode{
		children: map[string]*safePointerNode{
			"schemaVersion":              safePointerLeaf,
			"baseScope":                  safePointerLeaf,
			"allowDomains":               safePointerArray,
			"denyDomains":                safePointerArray,
			"allowFieldGroups":           safePointerArray,
			"denyFieldGroups":            safePointerArray,
			"allowGraphNodeKinds":        safePointerArray,
			"denyGraphNodeKinds":         safePointerArray,
			"allowGraphEdgeKinds":        safePointerArray,
			"denyGraphEdgeKinds":         safePointerArray,
			"allowHealthFlagCategories":  safePointerArray,
			"denyHealthFlagCategories":   safePointerArray,
			"allowDocumentKinds":         safePointerArray,
			"denyDocumentKinds":          safePointerArray,
			"allowEstateInstrumentKinds": safePointerArray,
			"denyEstateInstrumentKinds":  safePointerArray,
			"allowAdvisorRoles":          safePointerArray,
			"denyAdvisorRoles":           safePointerArray,
			"allowDecisionCategories":    safePointerArray,
			"denyDecisionCategories":     safePointerArray,
			"allowOtherAssetKinds":       safePointerArray,
			"denyOtherAssetKinds":        safePointerArray,
			"allowAssetRefs":             safePointerArray,
			"denyAssetRefs":              safePointerArray,
			"taxYears":                   safePointerArray,
			"effectiveRange": {
				children: map[string]*safePointerNode{
					"from":  safePointerLeaf,
					"until": safePointerLeaf,
				},
			},
		},
	}

	safeScopeMetaPointerNode = &safePointerNode{
		children: map[string]*safePointerNode{
			"viewScope":                   safePointerLeaf,
			"policyDigest":                safePointerLeaf,
			"policyOmittedDomains":        safePointerArray,
			"authorizationBoundaryNotice": safePointerLeaf,
		},
	}

	safeRequestPointerRoot = func() *safePointerNode {
		children := map[string]*safePointerNode{
			// Common scoped request fields (HouseholdGraph, AuditLog, Packets).
			"asOf":                   safePointerLeaf,
			"viewScope":              safePointerLeaf,
			"visibilityPolicy":       safeVisibilityPolicyPointerNode,
			"realEstateMarketValues": safePointerLeaf, // dynamic map: truncate <property-id> keys here
			"includeHealthFlags":     safePointerLeaf,
			"kind":                   safePointerLeaf,
			"format":                 safePointerLeaf,
			"taxYear":                safePointerLeaf,
			"scenario":               safePointerLeaf,
			"fromDate":               safePointerLeaf,
			"targetRef": {
				children: map[string]*safePointerNode{
					"domain":   safePointerLeaf,
					"keyParts": safePointerArray,
				},
			},
			"actorEntityId":               safePointerLeaf,
			"sourceDocId":                 safePointerLeaf,
			"proposalId":                  safePointerLeaf,
			"recordedFrom":                safePointerLeaf,
			"recordedUntil":               safePointerLeaf,
			"limit":                       safePointerLeaf,
			"after":                       safePointerLeaf,
			"scopeMeta":                   safeScopeMetaPointerNode,
			"policyDigest":                safePointerLeaf,
			"policyOmittedDomains":        safePointerArray,
			"authorizationBoundaryNotice": safePointerLeaf,
		}
		// Allow direct VisibilityPolicy/v1 root pointers when validating standalone policies.
		for k, v := range safeVisibilityPolicyPointerNode.children {
			if _, exists := children[k]; !exists {
				children[k] = v
			}
		}
		return &safePointerNode{children: children}
	}()
)

func isCanonicalArrayIndex(seg string) bool {
	if len(seg) == 0 || len(seg) > maxSafeArrayIndexDigits {
		return false
	}
	if seg == "0" {
		return true
	}
	if seg[0] < '1' || seg[0] > '9' {
		return false
	}
	for i := 1; i < len(seg); i++ {
		if seg[i] < '0' || seg[i] > '9' {
			return false
		}
	}
	return true
}

// sanitizeRFC6901Pointer preserves only schema-defined request-field paths and
// canonical array indices, truncating dynamic map keys (such as property IDs
// under /realEstateMarketValues) and unknown fields to their deepest safe
// parent. Returns ("", false) when the root segment itself is unknown or unsafe.
func sanitizeRFC6901Pointer(ptr string) (string, bool) {
	if len(ptr) < 2 || ptr[0] != '/' {
		return "", false
	}
	node := safeRequestPointerRoot
	var safeSegments []string
	rest := ptr[1:]
	for rest != "" {
		var seg string
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			seg = rest[:idx]
			rest = rest[idx+1:]
		} else {
			seg = rest
			rest = ""
		}
		if seg == "" {
			break
		}
		if node.children != nil {
			if next, ok := node.children[seg]; ok {
				safeSegments = append(safeSegments, seg)
				node = next
				continue
			}
		}
		if node.arrayEl != nil && isCanonicalArrayIndex(seg) {
			safeSegments = append(safeSegments, seg)
			node = node.arrayEl
			continue
		}
		break
	}
	if len(safeSegments) == 0 {
		return "", false
	}
	return "/" + strings.Join(safeSegments, "/"), true
}

// SanitizeErrorForPolicy prevents restricted-policy errors from leaking raw
// storage keys, local file URIs, account/policy numbers, FITIDs, medical POA
// titles, advisor contact details, or record IDs in JSON pointers.
//
// For unrestricted ViewScopeFull, err is returned unchanged. For any restricted
// or nil policy:
//   - context.Canceled and context.DeadlineExceeded are preserved directly.
//   - ErrScopeWideningDenied is preserved directly (stripping any wrapped text).
//   - ErrUnsupportedSchemaVersion is preserved with a generic wrapper message.
//   - ErrInvalidInput is preserved along with any schema-defined request-field
//     RFC 6901 JSON Pointer and array index (e.g. /asOf, /viewScope,
//     /visibilityPolicy/taxYears/0, /after), truncating dynamic map keys (such
//     as /realEstateMarketValues/<id> -> /realEstateMarketValues) and unknown
//     fields to a safe parent while stripping raw error text.
//   - All other storage/record-level errors are replaced with a generic
//     domain-safe message.
func SanitizeErrorForPolicy(policy *CompiledVisibilityPolicy, err error) error {
	if err == nil {
		return nil
	}
	if policy != nil && policy.IsFull() {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	if errors.Is(err, ErrScopeWideningDenied) {
		return ErrScopeWideningDenied
	}
	if errors.Is(err, ErrUnsupportedSchemaVersion) {
		return fmt.Errorf("scoped read failed: %w", ErrUnsupportedSchemaVersion)
	}
	if errors.Is(err, ErrInvalidInput) {
		if ptr, ok := InputPointer(err); ok {
			if safePtr, ok := sanitizeRFC6901Pointer(ptr); ok {
				return &scopedInputError{
					pointer: safePtr,
					msg:     "invalid input at " + safePtr,
				}
			}
		}
		return fmt.Errorf("scoped request rejected: %w", ErrInvalidInput)
	}
	return errors.New("scoped read failed: corrupt stored metadata")
}

// SanitizeErrorForScope prevents restricted-scope errors from leaking raw
// storage keys, local file URIs, account/policy numbers, FITIDs, medical POA
// titles, or advisor contact details.
func SanitizeErrorForScope(scope ViewScope, err error) error {
	if err == nil {
		return nil
	}
	policy, compileErr := CompileViewScope(scope)
	if compileErr != nil {
		return SanitizeErrorForPolicy(nil, err)
	}
	return SanitizeErrorForPolicy(policy, err)
}
