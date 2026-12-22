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
	if !ScopeAllowsDocumentRef(scope, doc.Kind, doc.POAType) {
		return ProjectedDocumentRef{}, false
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
		LinkedRefs:    filterVisibleAssetRefs(doc.LinkedRefs, scope, visibleNodeRefs),
	}
	if ScopeAllowsDocumentURI(scope) {
		out.URI = doc.URI
	}
	return out, true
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
	if !ScopeAllowsAdvisorContact(scope, contact.Role) {
		return ProjectedAdvisorContact{}, false
	}
	out := ProjectedAdvisorContact{
		ID:         contact.ID,
		Role:       contact.Role,
		Name:       contact.Name,
		Firm:       contact.Firm,
		Email:      contact.Email,
		Phone:      contact.Phone,
		LinkedRefs: filterVisibleAssetRefs(contact.LinkedRefs, scope, visibleNodeRefs),
	}
	if ScopeAllowsAdvisorNotes(scope) {
		out.Notes = contact.Notes
	}
	return out, true
}

func filterVisibleAssetRefs(
	refs []AssetRef,
	scope ViewScope,
	visibleNodeRefs map[AssetRef]struct{},
) []AssetRef {
	if len(refs) == 0 {
		return []AssetRef{}
	}
	if visibleNodeRefs == nil && scope != ViewScopeFull {
		return []AssetRef{}
	}
	filtered := make([]AssetRef, 0, len(refs))
	for _, ref := range refs {
		if visibleNodeRefs != nil {
			if _, ok := visibleNodeRefs[ref]; !ok {
				continue
			}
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
	meta := failClosedScopeMeta(scope)
	switch scope {
	case ViewScopeFull:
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
	case ViewScopeSpouse:
		return RedactedForecastReceipt{
			Redacted:                true,
			ScopeMeta:               meta,
			EngineVersion:           receipt.EngineVersion,
			TaxRulesVersion:         receipt.TaxRulesVersion,
			CalculatedAt:            receipt.CalculatedAt,
			OriginalIntegrityDigest: receipt.IntegrityDigest,
			Scenario:                receipt.Scenario,
			ScenarioRevision:        receipt.ScenarioRevision,
			Months:                  receipt.Months,
			Rows:                    cloneMonthBalances(receipt.Rows),
		}
	default:
		// Fail closed to metadata-only envelope for cpa, estate_attorney,
		// insurance_broker, executor, and any unrecognized ViewScope value.
		return RedactedForecastReceipt{
			Redacted:                true,
			ScopeMeta:               meta,
			EngineVersion:           receipt.EngineVersion,
			TaxRulesVersion:         receipt.TaxRulesVersion,
			CalculatedAt:            receipt.CalculatedAt,
			OriginalIntegrityDigest: receipt.IntegrityDigest,
		}
	}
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

const maxSafeRFC6901PointerBytes = 128

func isSafeRFC6901Pointer(ptr string) bool {
	if len(ptr) < 2 || len(ptr) > maxSafeRFC6901PointerBytes || ptr[0] != '/' {
		return false
	}
	segments := strings.Split(ptr[1:], "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		for i := 0; i < len(seg); i++ {
			b := seg[i]
			ok := ('a' <= b && b <= 'z') ||
				('A' <= b && b <= 'Z') ||
				('0' <= b && b <= '9') ||
				b == '_' || b == '-' || b == '.'
			if !ok {
				return false
			}
		}
	}
	return true
}

// SanitizeErrorForScope prevents restricted-scope errors from leaking raw
// storage keys, local file URIs, account/policy numbers, FITIDs, medical POA
// titles, or advisor contact details.
//
// For ViewScopeFull, err is returned unchanged. For any restricted or invalid
// scope:
//   - context.Canceled and context.DeadlineExceeded are preserved directly.
//   - ErrUnsupportedSchemaVersion is preserved with a generic wrapper message.
//   - ErrInvalidInput is preserved along with any safe RFC 6901 JSON Pointer
//     (e.g. /asOf, /viewScope, /after) while stripping raw error text.
//   - All other storage/record-level errors are replaced with a generic
//     domain-safe message.
func SanitizeErrorForScope(scope ViewScope, err error) error {
	if err == nil {
		return nil
	}
	if scope == ViewScopeFull {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	if errors.Is(err, ErrUnsupportedSchemaVersion) {
		return fmt.Errorf("scoped read failed: %w", ErrUnsupportedSchemaVersion)
	}
	if errors.Is(err, ErrInvalidInput) {
		if ptr, ok := InputPointer(err); ok && isSafeRFC6901Pointer(ptr) {
			return &scopedInputError{
				pointer: ptr,
				msg:     "invalid input at " + ptr,
			}
		}
		return fmt.Errorf("scoped request rejected: %w", ErrInvalidInput)
	}
	return errors.New("scoped read failed: corrupt stored metadata")
}
