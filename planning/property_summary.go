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

// PropertyBasisAuditStatus classifies §121/§1016 cost-basis receipt coverage for a property.
type PropertyBasisAuditStatus string

const (
	PropertyBasisAuditDocumented         PropertyBasisAuditStatus = "documented"
	PropertyBasisAuditUnverifiedReceipts PropertyBasisAuditStatus = "unverified_receipts"
	PropertyBasisAuditMissingReceipts    PropertyBasisAuditStatus = "missing_receipts"
)

// PropertyGapCode identifies a deterministic continuity or documentation gap on a property.
type PropertyGapCode string

const (
	PropertyGapMissingDeed                   PropertyGapCode = "missing_deed"
	PropertyGapUnverifiedDeed                PropertyGapCode = "unverified_deed"
	PropertyGapMissingOwnershipEdge          PropertyGapCode = "missing_ownership_edge"
	PropertyGapPendingTrustRetitling         PropertyGapCode = "pending_trust_retitling"
	PropertyGapUnverifiedTitle               PropertyGapCode = "unverified_title"
	PropertyGapMissingImprovementReceipts    PropertyGapCode = "missing_improvement_receipts"
	PropertyGapUnverifiedImprovementReceipts PropertyGapCode = "unverified_improvement_receipts"
	PropertyGapMissingMortgageAutopay        PropertyGapCode = "missing_mortgage_autopay"
	PropertyGapUnconfiguredBillAutopay       PropertyGapCode = "unconfigured_bill_autopay"
	PropertyGapMissingCardAutopay            PropertyGapCode = "missing_card_autopay"
	PropertyGapArchivedLinkedLoan            PropertyGapCode = "archived_linked_loan"
	PropertyGapLoanNotOpenAsOf               PropertyGapCode = "loan_not_open_as_of"
)

// PropertySummaryRequest requests a read-only single-snapshot property dossier as of AsOf.
// Supply PropertyID to inspect one property (including archived properties), or omit it
// to list all active properties (plus archived properties when IncludeArchived is true).
type PropertySummaryRequest struct {
	AsOf            string `json:"asOf"`
	PropertyID      string `json:"propertyId,omitempty"`
	IncludeArchived bool   `json:"includeArchived,omitempty"`
}

func (r *PropertySummaryRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf            string  `json:"asOf"`
		PropertyID      *string `json:"propertyId,omitempty"`
		IncludeArchived bool    `json:"includeArchived,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	propertyID := ""
	if wire.PropertyID != nil {
		if strings.TrimSpace(*wire.PropertyID) == "" {
			return contractjson.At("propertyId", errors.New("propertyId must be nonblank when supplied"))
		}
		propertyID = *wire.PropertyID
	}
	*r = PropertySummaryRequest{
		AsOf:            wire.AsOf,
		PropertyID:      propertyID,
		IncludeArchived: wire.IncludeArchived,
	}
	return nil
}

// Validate checks PropertySummaryRequest dates and optional property ID format.
func (r PropertySummaryRequest) Validate() error {
	if err := validatePropertySummaryAsOf(r.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	if r.PropertyID != "" && !equitySlugRe.MatchString(r.PropertyID) {
		return contractjson.At("propertyId", errors.New("propertyId must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	return nil
}

func validatePropertySummaryAsOf(date string) error {
	if err := storage.ValidateEffectiveAt(date); err != nil {
		return contractjson.Invalid(err)
	}
	if !validBankDate(date) {
		return contractjson.Invalid(errors.New("asOf must be a calendar date YYYY-MM-DD from 1900 through 2199"))
	}
	return nil
}

// PropertySummaryResult holds the single-snapshot rollup for one or more properties as of AsOf.
type PropertySummaryResult struct {
	AsOf       string                `json:"asOf"`
	Properties []PropertySummaryItem `json:"properties"`
}

func (r *PropertySummaryResult) UnmarshalJSON(raw []byte) error {
	type wire PropertySummaryResult
	return contractjson.Object(raw, (*wire)(r))
}

// PropertyIdentitySummary identifies a saved real estate property record.
type PropertyIdentitySummary struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	Owner        string   `json:"owner"`
	PurchaseDate string   `json:"purchaseDate"`
	Archived     bool     `json:"archived"`
	Revision     Revision `json:"revision"`
}

func (p *PropertyIdentitySummary) UnmarshalJSON(raw []byte) error {
	type wire PropertyIdentitySummary
	return contractjson.Object(raw, (*wire)(p))
}

// PropertyDocumentSummary exposes redacted C2 DocumentRef metadata and freshness
// status without raw local URI paths.
type PropertyDocumentSummary struct {
	ID            string       `json:"id"`
	Kind          DocumentKind `json:"kind"`
	Title         string       `json:"title"`
	EffectiveDate string       `json:"effectiveDate"`
	ExpiresOn     string       `json:"expiresOn,omitempty"`
	VerifiedAt    string       `json:"verifiedAt,omitempty"`
	Status        string       `json:"status"`
}

func (d *PropertyDocumentSummary) UnmarshalJSON(raw []byte) error {
	type wire PropertyDocumentSummary
	return contractjson.Object(raw, (*wire)(d))
}

// PropertyCostBasisSummary summarizes exact-cent §121/§1016 cost basis and linked
// capital_improvement receipt provenance for one property.
type PropertyCostBasisSummary struct {
	PurchasePriceUSD       USD                       `json:"purchasePriceUsd"`
	ClosingCostsUSD        USD                       `json:"closingCostsUsd"`
	CapitalImprovementsUSD USD                       `json:"capitalImprovementsUsd"`
	CostBasisAdjustmentUSD *USD                      `json:"costBasisAdjustmentUsd,omitempty"`
	AdjustedBasisUSD       USD                       `json:"adjustedBasisUsd"`
	CapitalImprovementDocs []PropertyDocumentSummary `json:"capitalImprovementDocs"`
	BasisAuditStatus       PropertyBasisAuditStatus  `json:"basisAuditStatus"`
}

func (c *PropertyCostBasisSummary) UnmarshalJSON(raw []byte) error {
	type wire PropertyCostBasisSummary
	return contractjson.Object(raw, (*wire)(c))
}

// PropertyTitlingSummary summarizes C1 OwnershipEdge titling and resolved
// HouseholdEntity display details for a property as of the query date.
type PropertyTitlingSummary struct {
	CurrentTitling OwnershipTitle          `json:"currentTitling"`
	TargetTitling  OwnershipTitle          `json:"targetTitling"`
	FundingStatus  OwnershipFundingStatus  `json:"fundingStatus"`
	Owners         []OwnershipShare        `json:"owners"`
	Beneficiaries  BeneficiaryDesignations `json:"beneficiaries,omitempty"`
	VerifiedAsOf   string                  `json:"verifiedAsOf,omitempty"`
	Entities       []HouseholdEntity       `json:"entities"`
}

func (t *PropertyTitlingSummary) UnmarshalJSON(raw []byte) error {
	type wire PropertyTitlingSummary
	return contractjson.Object(raw, (*wire)(t))
}

// PropertyEscrowCategoryTotal sums YTD escrow disbursements for one category.
type PropertyEscrowCategoryTotal struct {
	Category string `json:"category"`
	Count    int    `json:"count"`
	TotalUSD USD    `json:"totalUsd"`
}

func (e *PropertyEscrowCategoryTotal) UnmarshalJSON(raw []byte) error {
	type wire PropertyEscrowCategoryTotal
	return contractjson.Object(raw, (*wire)(e))
}

// PropertyMortgageSummary summarizes one deduplicated lender loan linked to a property.
type PropertyMortgageSummary struct {
	LoanID                 string                        `json:"loanId"`
	Date                   string                        `json:"date"`
	Archived               bool                          `json:"archived"`
	Status                 string                        `json:"status"`
	RemainingDebtUSD       *USD                          `json:"remainingDebtUsd,omitempty"`
	EscrowBalanceUSD       *USD                          `json:"escrowBalanceUsd,omitempty"`
	MonthlyPIUSD           *USD                          `json:"monthlyPIUsd,omitempty"`
	ActiveMonthlyPMIUSD    *USD                          `json:"activeMonthlyPMIUsd,omitempty"`
	AutopayAccountID       string                        `json:"autopayAccountId,omitempty"`
	AutopayAccountStatus   string                        `json:"autopayAccountStatus"`
	EscrowDisbursementsYTD []PropertyEscrowCategoryTotal `json:"escrowDisbursementsYtd"`
}

func (m *PropertyMortgageSummary) UnmarshalJSON(raw []byte) error {
	type wire PropertyMortgageSummary
	return contractjson.Object(raw, (*wire)(m))
}

// PropertyPaymentAccountRef identifies a funding account referenced directly or via a card.
type PropertyPaymentAccountRef struct {
	AccountID string `json:"accountId"`
	Status    string `json:"status"`
	ViaCardID string `json:"viaCardId,omitempty"`
}

func (a *PropertyPaymentAccountRef) UnmarshalJSON(raw []byte) error {
	type wire PropertyPaymentAccountRef
	return contractjson.Object(raw, (*wire)(a))
}

// PropertyPaymentCardRef identifies a saved credit card paying one or more property bills.
type PropertyPaymentCardRef struct {
	CardID                   string   `json:"cardId"`
	Name                     string   `json:"name"`
	AutopayAccountID         string   `json:"autopayAccountId,omitempty"`
	PrimaryHolderEntityRef   string   `json:"primaryHolderEntityRef,omitempty"`
	AuthorizedUserEntityRefs []string `json:"authorizedUserEntityRefs,omitempty"`
}

func (c *PropertyPaymentCardRef) UnmarshalJSON(raw []byte) error {
	type wire PropertyPaymentCardRef
	return contractjson.Object(raw, (*wire)(c))
}

// PropertyBillSummary summarizes one Budget recurring bill linked to a property.
type PropertyBillSummary struct {
	ID                     string                     `json:"id"`
	Name                   string                     `json:"name"`
	Category               string                     `json:"category,omitempty"`
	Frequency              Frequency                  `json:"frequency"`
	AmountUSD              USD                        `json:"amountUsd"`
	StartDate              string                     `json:"startDate"`
	EndDate                string                     `json:"endDate,omitempty"`
	Status                 string                     `json:"status"`
	AnnualizedUSD          USD                        `json:"annualizedUsd"`
	Provider               string                     `json:"provider,omitempty"`
	AccountNumberLast4     string                     `json:"accountNumberLast4,omitempty"`
	Autopay                *bool                      `json:"autopay,omitempty"`
	PaymentMethodRef       string                     `json:"paymentMethodRef,omitempty"`
	PortalURL              string                     `json:"portalUrl,omitempty"`
	Notes                  string                     `json:"notes,omitempty"`
	ResolvedPaymentAccount *PropertyPaymentAccountRef `json:"resolvedPaymentAccount,omitempty"`
	ResolvedCard           *PropertyPaymentCardRef    `json:"resolvedCard,omitempty"`
}

func (b *PropertyBillSummary) UnmarshalJSON(raw []byte) error {
	type wire PropertyBillSummary
	return contractjson.Object(raw, (*wire)(b))
}

// PropertyBillCategorySummary aggregates active linked bills for one spending category.
type PropertyBillCategorySummary struct {
	Category             string `json:"category"`
	BillCount            int    `json:"billCount"`
	AnnualizedUSD        USD    `json:"annualizedUsd"`
	MonthlyEquivalentUSD USD    `json:"monthlyEquivalentUsd"`
}

func (c *PropertyBillCategorySummary) UnmarshalJSON(raw []byte) error {
	type wire PropertyBillCategorySummary
	return contractjson.Object(raw, (*wire)(c))
}

// PropertyRecurringCostSummary aggregates active recurring bill costs using exact integer-cent
// annualization and sum-then-divide monthly equivalents.
type PropertyRecurringCostSummary struct {
	ActiveBillCount                    int                           `json:"activeBillCount"`
	AnnualizedRecurringBillsUSD        USD                           `json:"annualizedRecurringBillsUsd"`
	MonthlyEquivalentRecurringBillsUSD USD                           `json:"monthlyEquivalentRecurringBillsUsd"`
	CategoryBreakdown                  []PropertyBillCategorySummary `json:"categoryBreakdown"`
}

func (s *PropertyRecurringCostSummary) UnmarshalJSON(raw []byte) error {
	type wire PropertyRecurringCostSummary
	return contractjson.Object(raw, (*wire)(s))
}

// PropertyPaymentPlumbing lists deduplicated funding accounts and cards across active
// mortgages and active bills for one property.
type PropertyPaymentPlumbing struct {
	Accounts []PropertyPaymentAccountRef `json:"accounts"`
	Cards    []PropertyPaymentCardRef    `json:"cards"`
}

func (p *PropertyPaymentPlumbing) UnmarshalJSON(raw []byte) error {
	type wire PropertyPaymentPlumbing
	return contractjson.Object(raw, (*wire)(p))
}

// PropertyGap records one deterministic continuity or audit gap on a property.
type PropertyGap struct {
	Code       PropertyGapCode `json:"code"`
	SubjectRef string          `json:"subjectRef"`
	Message    string          `json:"message"`
}

func (g *PropertyGap) UnmarshalJSON(raw []byte) error {
	type wire PropertyGap
	return contractjson.Object(raw, (*wire)(g))
}

// PropertyCompleteness reports whether a property dossier has zero continuity gaps.
type PropertyCompleteness struct {
	Complete bool          `json:"complete"`
	Gaps     []PropertyGap `json:"gaps"`
}

func (c *PropertyCompleteness) UnmarshalJSON(raw []byte) error {
	type wire PropertyCompleteness
	return contractjson.Object(raw, (*wire)(c))
}

// PropertySummaryItem is the complete per-property continuity dossier as of AsOf.
type PropertySummaryItem struct {
	Property              PropertyIdentitySummary      `json:"property"`
	CostBasis             PropertyCostBasisSummary     `json:"costBasis"`
	DeedDocs              []PropertyDocumentSummary    `json:"deedDocs"`
	OtherLinkedDocs       []PropertyDocumentSummary    `json:"otherLinkedDocs"`
	Titling               *PropertyTitlingSummary      `json:"titling,omitempty"`
	Mortgages             []PropertyMortgageSummary    `json:"mortgages"`
	TotalMortgageDebtUSD  USD                          `json:"totalMortgageDebtUsd"`
	TotalEscrowBalanceUSD *USD                         `json:"totalEscrowBalanceUsd,omitempty"`
	RecurringBills        []PropertyBillSummary        `json:"recurringBills"`
	RecurringCostSummary  PropertyRecurringCostSummary `json:"recurringCostSummary"`
	PaymentPlumbing       PropertyPaymentPlumbing      `json:"paymentPlumbing"`
	Completeness          PropertyCompleteness         `json:"completeness"`
}

func (i *PropertySummaryItem) UnmarshalJSON(raw []byte) error {
	type wire PropertySummaryItem
	return contractjson.Object(raw, (*wire)(i))
}

// PropertySummary executes in one read-only snapshot transaction to return an exact-cent,
// gap-audited per-house continuity dossier uniting §121 cost basis, redacted C2 documents,
// C1 titling, deduplicated mortgages/escrow/PMI, recurring bill run-rates, transitive
// payment plumbing, and sorted completeness gaps.
func (h *Household) PropertySummary(ctx context.Context, req PropertySummaryRequest) (PropertySummaryResult, error) {
	if err := ctx.Err(); err != nil {
		return PropertySummaryResult{}, err
	}
	if err := req.Validate(); err != nil {
		return PropertySummaryResult{}, err
	}
	endOfAsOfDay, err := endOfCivilUTCDay(req.AsOf)
	if err != nil {
		return PropertySummaryResult{}, contractjson.At("asOf", err)
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (PropertySummaryResult, error) {
		return propertySummaryTx(ctx, tx, req, endOfAsOfDay)
	})
}

type propertySummarySnapshot struct {
	asOf            string
	plan            budget.Plan
	loansByID       map[string]budget.LenderLoan
	cardsByID       map[string]budget.SavedCard
	knownAccounts   map[string]bool
	docs            []evaluatedCheckDocument
	edges           map[AssetRef]OwnershipEdge
	entities        map[AssetRef]HouseholdEntity
	currentEntities map[AssetRef]HouseholdEntity
}

func propertySummaryTx(
	ctx context.Context,
	tx household.Reader,
	req PropertySummaryRequest,
	endOfAsOfDay time.Time,
) (PropertySummaryResult, error) {
	if err := ctx.Err(); err != nil {
		return PropertySummaryResult{}, err
	}

	props, err := loadPropertySummaryTargets(ctx, tx, req)
	if err != nil {
		return PropertySummaryResult{}, err
	}
	if len(props) == 0 {
		return PropertySummaryResult{
			AsOf:       req.AsOf,
			Properties: []PropertySummaryItem{},
		}, nil
	}

	snap, err := loadPropertySummarySnapshot(ctx, tx, req.AsOf, endOfAsOfDay)
	if err != nil {
		return PropertySummaryResult{}, err
	}

	items := make([]PropertySummaryItem, 0, len(props))
	for _, rec := range props {
		if err := ctx.Err(); err != nil {
			return PropertySummaryResult{}, err
		}
		item, err := buildPropertySummaryItem(ctx, snap, rec)
		if err != nil {
			return PropertySummaryResult{}, err
		}
		items = append(items, item)
	}

	return PropertySummaryResult{
		AsOf:       req.AsOf,
		Properties: items,
	}, nil
}

func loadPropertySummaryTargets(ctx context.Context, tx household.Reader, req PropertySummaryRequest) ([]RealEstatePropertyRecord, error) {
	if req.PropertyID != "" {
		rec, err := readRealEstateProperty(tx, req.PropertyID)
		if err != nil {
			return nil, err
		}
		return []RealEstatePropertyRecord{rec}, nil
	}
	rows, err := storage.Scan(tx, realEstateCollection)
	if err != nil {
		return nil, err
	}
	out := make([]RealEstatePropertyRecord, 0, len(rows))
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(row.Parts) != 1 || row.Parts[0] == "" {
			return nil, fmt.Errorf("corrupt real_estate_property key %v", row.Parts)
		}
		var stored realEstateStoredRecord
		if err := json.Unmarshal(row.Value, &stored); err != nil {
			return nil, wrapCorruptStoredRecord("real_estate_property", row.Parts[0], err)
		}
		rec, err := stored.decode(row.Parts[0])
		if err != nil {
			return nil, wrapCorruptStoredRecord("real_estate_property", row.Parts[0], err)
		}
		if rec.Property.Archived && !req.IncludeArchived {
			continue
		}
		out = append(out, rec)
	}
	slices.SortFunc(out, func(a, b RealEstatePropertyRecord) int {
		return strings.Compare(a.Property.ID, b.Property.ID)
	})
	return out, nil
}

func loadPropertySummarySnapshot(
	ctx context.Context,
	tx household.Reader,
	asOf string,
	endOfAsOfDay time.Time,
) (*propertySummarySnapshot, error) {
	plan, err := budget.Records(ctx, tx)
	if err != nil {
		return nil, err
	}
	loansByID := make(map[string]budget.LenderLoan, len(plan.LenderLoans))
	for _, l := range plan.LenderLoans {
		loansByID[l.ID] = l
	}
	cardsByID := make(map[string]budget.SavedCard, len(plan.Cards))
	for _, c := range plan.Cards {
		cardsByID[c.ID] = c
	}
	knownAccounts, err := loadKnownPaymentAccounts(ctx, tx, plan)
	if err != nil {
		return nil, err
	}
	docs, err := loadEligibleCheckDocuments(ctx, tx, asOf, endOfAsOfDay)
	if err != nil {
		return nil, err
	}
	edges, err := loadOwnershipEdgesAsOf(ctx, tx, asOf)
	if err != nil {
		return nil, err
	}
	entities, err := loadHouseholdEntitiesAsOf(ctx, tx, asOf)
	if err != nil {
		return nil, err
	}
	currentEntities, err := loadAuditHouseholdEntities(tx)
	if err != nil {
		return nil, err
	}

	return &propertySummarySnapshot{
		asOf:            asOf,
		plan:            plan,
		loansByID:       loansByID,
		cardsByID:       cardsByID,
		knownAccounts:   knownAccounts,
		docs:            docs,
		edges:           edges,
		entities:        entities,
		currentEntities: currentEntities,
	}, nil
}

func loadKnownPaymentAccounts(ctx context.Context, tx household.Reader, plan budget.Plan) (map[string]bool, error) {
	known := make(map[string]bool)
	cardOnly := make(map[string]bool)
	depositSeen := make(map[string]bool)
	for _, p := range plan.BankPostings {
		if p.Deleted || p.Destination == "" {
			continue
		}
		if p.CreditCard {
			cardOnly[p.Destination] = true
			continue
		}
		depositSeen[p.Destination] = true
		known[p.Destination] = true
	}
	for _, b := range plan.BankLedgerBalances {
		if b.Destination == "" {
			continue
		}
		if cardOnly[b.Destination] && !depositSeen[b.Destination] {
			continue
		}
		known[b.Destination] = true
	}
	for _, c := range plan.BankCloses {
		if c.Destination == "" {
			continue
		}
		if cardOnly[c.Destination] && !depositSeen[c.Destination] {
			continue
		}
		known[c.Destination] = true
	}
	nativeAccounts, err := currencyRecords[CurrencyAccount](tx, "account")
	if err != nil {
		return nil, err
	}
	for _, a := range nativeAccounts {
		if a.ID != "" {
			known[a.ID] = true
		}
	}
	if err := scanInvestmentAccounts(tx, func(detail InvestmentAccountDetail) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !detail.Account.Archived && detail.Account.ID != "" {
			known[detail.Account.ID] = true
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return known, nil
}

func loadOwnershipEdgesAsOf(ctx context.Context, tx household.Reader, asOf string) (map[AssetRef]OwnershipEdge, error) {
	rows, err := ScanAsOf[OwnershipEdge](
		tx,
		ownershipEdgeRevisionCollection,
		nil,
		AsOfQuery{
			EffectiveDate:     asOf,
			RecordedCutoff:    nil,
			IncludeTombstoned: false,
		},
		ownershipSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, wrapCorruptStoredRecord("ownership_edge", asOf, err)
	}
	out := make(map[AssetRef]OwnershipEdge, len(rows))
	for _, rec := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(rec.EntityParts) != 1 || rec.EntityParts[0] == "" {
			return nil, fmt.Errorf("corrupt ownership_edge key %v", rec.EntityParts)
		}
		if rec.Envelope.Status != EnvelopeStatusActive {
			continue
		}
		key := rec.EntityParts[0]
		if string(rec.Envelope.Payload.AssetRef) != key {
			return nil, fmt.Errorf("corrupt ownership_edge %q (/assetRef): payload assetRef %q does not match key", key, rec.Envelope.Payload.AssetRef)
		}
		edge := cloneNormalizedOwnershipEdge(rec.Envelope.Payload)
		if err := edge.Validate(); err != nil {
			return nil, wrapCorruptStoredRecord("ownership_edge", key, err)
		}
		out[edge.AssetRef] = edge
	}
	return out, nil
}

func loadHouseholdEntitiesAsOf(ctx context.Context, tx household.Reader, asOf string) (map[AssetRef]HouseholdEntity, error) {
	rows, err := ScanAsOf[HouseholdEntity](
		tx,
		householdEntityRevisionCollection,
		nil,
		AsOfQuery{
			EffectiveDate:     asOf,
			RecordedCutoff:    nil,
			IncludeTombstoned: false,
		},
		ownershipSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, wrapCorruptStoredRecord("household_entity", asOf, err)
	}
	out := make(map[AssetRef]HouseholdEntity, len(rows))
	for _, rec := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(rec.EntityParts) != 1 || rec.EntityParts[0] == "" {
			return nil, fmt.Errorf("corrupt household_entity key %v", rec.EntityParts)
		}
		if rec.Envelope.Status != EnvelopeStatusActive {
			continue
		}
		key := rec.EntityParts[0]
		if rec.Envelope.Payload.ID != key {
			return nil, fmt.Errorf("corrupt household_entity %q (/id): payload id %q does not match key", key, rec.Envelope.Payload.ID)
		}
		if err := rec.Envelope.Payload.Validate(); err != nil {
			return nil, wrapCorruptStoredRecord("household_entity", key, err)
		}
		ref, err := rec.Envelope.Payload.Ref()
		if err != nil {
			return nil, wrapCorruptStoredRecord("household_entity", key, err)
		}
		out[ref] = rec.Envelope.Payload
	}
	return out, nil
}

func buildPropertySummaryItem(
	ctx context.Context,
	snap *propertySummarySnapshot,
	rec RealEstatePropertyRecord,
) (PropertySummaryItem, error) {
	prop := rec.Property
	propRef, err := FormatAssetRef(AssetRefProperty, prop.ID)
	if err != nil {
		return PropertySummaryItem{}, wrapCorruptStoredRecord("real_estate_property", prop.ID, err)
	}

	gaps := make([]PropertyGap, 0)

	// 1-4. Cost basis and redacted C2 documents partitioned into deed, capital_improvement, and other.
	capDocs, deedDocs, otherDocs := partitionPropertyDocuments(snap.docs, propRef)
	costBasis, basisGaps, err := buildPropertyCostBasis(prop, propRef, capDocs)
	if err != nil {
		return PropertySummaryItem{}, err
	}
	gaps = append(gaps, basisGaps...)
	gaps = append(gaps, evaluatePropertyDeedGaps(propRef, deedDocs)...)

	// 5. C1 OwnershipEdge titling and resolved entity display details.
	titling, titlingGaps := buildPropertyTitling(snap, propRef)
	gaps = append(gaps, titlingGaps...)

	// 6-7. Deduplicated mortgages, escrow, elapsed-month PMI, YTD disbursements, and totals.
	mortgages, totalDebt, totalEscrow, mortgageGaps, mortgageAccountIDs, err := buildPropertyMortgages(ctx, snap, prop)
	if err != nil {
		return PropertySummaryItem{}, err
	}
	gaps = append(gaps, mortgageGaps...)

	// 8-9. Linked recurring bills, sum-then-divide run-rates, and category breakdown.
	bills, costSummary, billGaps, billAccounts, billCards, err := buildPropertyBills(snap, prop.ID)
	if err != nil {
		return PropertySummaryItem{}, err
	}
	gaps = append(gaps, billGaps...)

	// 10. Deduplicated payment plumbing across active mortgages and active bills.
	plumbing := buildPropertyPaymentPlumbing(snap.knownAccounts, mortgageAccountIDs, billAccounts, billCards)

	// 11. Deterministic completeness gaps sorted by (code, subjectRef).
	slices.SortFunc(gaps, func(a, b PropertyGap) int {
		return cmp.Or(
			strings.Compare(string(a.Code), string(b.Code)),
			strings.Compare(a.SubjectRef, b.SubjectRef),
			strings.Compare(a.Message, b.Message),
		)
	})

	return PropertySummaryItem{
		Property: PropertyIdentitySummary{
			ID:           prop.ID,
			Name:         prop.Name,
			Kind:         prop.Kind,
			Owner:        prop.Owner,
			PurchaseDate: prop.PurchaseDate,
			Archived:     prop.Archived,
			Revision:     rec.Revision,
		},
		CostBasis:             costBasis,
		DeedDocs:              deedDocs,
		OtherLinkedDocs:       otherDocs,
		Titling:               titling,
		Mortgages:             mortgages,
		TotalMortgageDebtUSD:  totalDebt,
		TotalEscrowBalanceUSD: totalEscrow,
		RecurringBills:        bills,
		RecurringCostSummary:  costSummary,
		PaymentPlumbing:       plumbing,
		Completeness: PropertyCompleteness{
			Complete: len(gaps) == 0,
			Gaps:     gaps,
		},
	}, nil
}

func classifyEvaluatedDocStatus(entry evaluatedCheckDocument) string {
	switch {
	case entry.expired:
		return string(CheckDocumentStatusExpired)
	case entry.verified:
		return string(CheckDocumentStatusCurrent)
	default:
		return string(CheckDocumentStatusUnverified)
	}
}

func sortPropertyDocumentSummaries(docs []PropertyDocumentSummary) {
	slices.SortFunc(docs, func(a, b PropertyDocumentSummary) int {
		return cmp.Or(
			strings.Compare(a.EffectiveDate, b.EffectiveDate),
			strings.Compare(a.ID, b.ID),
		)
	})
}

func partitionPropertyDocuments(
	eligible []evaluatedCheckDocument,
	propRef AssetRef,
) (capDocs, deedDocs, otherDocs []PropertyDocumentSummary) {
	capDocs = []PropertyDocumentSummary{}
	deedDocs = []PropertyDocumentSummary{}
	otherDocs = []PropertyDocumentSummary{}
	for _, entry := range eligible {
		if !slices.Contains(entry.doc.LinkedRefs, propRef) {
			continue
		}
		summary := PropertyDocumentSummary{
			ID:            entry.doc.ID,
			Kind:          entry.doc.Kind,
			Title:         entry.doc.Title,
			EffectiveDate: entry.doc.EffectiveDate,
			ExpiresOn:     entry.doc.ExpiresOn,
			VerifiedAt:    entry.doc.VerifiedAt,
			Status:        classifyEvaluatedDocStatus(entry),
		}
		switch entry.doc.Kind {
		case DocumentKindCapitalImprovement:
			capDocs = append(capDocs, summary)
		case DocumentKindDeed:
			deedDocs = append(deedDocs, summary)
		default:
			otherDocs = append(otherDocs, summary)
		}
	}
	sortPropertyDocumentSummaries(capDocs)
	sortPropertyDocumentSummaries(deedDocs)
	sortPropertyDocumentSummaries(otherDocs)
	return capDocs, deedDocs, otherDocs
}

func buildPropertyCostBasis(
	prop RealEstateProperty,
	propRef AssetRef,
	capDocs []PropertyDocumentSummary,
) (PropertyCostBasisSummary, []PropertyGap, error) {
	sum, err := checkedAdd64(prop.PurchasePrice.Cents(), prop.ClosingCosts.Cents())
	if err != nil {
		return PropertyCostBasisSummary{}, nil, wrapCorruptStoredRecord("real_estate_property", prop.ID, err)
	}
	sum, err = checkedAdd64(sum, prop.CapitalImprovements.Cents())
	if err != nil {
		return PropertyCostBasisSummary{}, nil, wrapCorruptStoredRecord("real_estate_property", prop.ID, err)
	}
	var adjPtr *USD
	if prop.CostBasisAdjustmentUSD != nil {
		v := *prop.CostBasisAdjustmentUSD
		adjPtr = &v
		sum, err = checkedAdd64(sum, v.Cents())
		if err != nil {
			return PropertyCostBasisSummary{}, nil, wrapCorruptStoredRecord("real_estate_property", prop.ID, err)
		}
	}

	needsReceipts := prop.CapitalImprovements.Cents() > 0 ||
		(prop.CostBasisAdjustmentUSD != nil && prop.CostBasisAdjustmentUSD.Cents() != 0)

	var hasCurrent bool
	unverifiedDocIDs := make([]string, 0)
	for _, doc := range capDocs {
		switch doc.Status {
		case string(CheckDocumentStatusCurrent):
			hasCurrent = true
		case string(CheckDocumentStatusUnverified):
			unverifiedDocIDs = append(unverifiedDocIDs, doc.ID)
		}
	}

	var auditStatus PropertyBasisAuditStatus
	gaps := make([]PropertyGap, 0)
	switch {
	case needsReceipts && !hasCurrent && len(unverifiedDocIDs) == 0:
		auditStatus = PropertyBasisAuditMissingReceipts
		gaps = append(gaps, PropertyGap{
			Code:       PropertyGapMissingImprovementReceipts,
			SubjectRef: propRef.String(),
			Message:    "property records capital improvements or cost-basis adjustments without an active capital_improvement document",
		})
	case len(unverifiedDocIDs) > 0:
		auditStatus = PropertyBasisAuditUnverifiedReceipts
		for _, id := range unverifiedDocIDs {
			ref := "doc:" + id
			if formatted, err := FormatAssetRef(AssetRefDoc, id); err == nil {
				ref = formatted.String()
			}
			gaps = append(gaps, PropertyGap{
				Code:       PropertyGapUnverifiedImprovementReceipts,
				SubjectRef: ref,
				Message:    fmt.Sprintf("capital_improvement document %q is not verified as of query date", id),
			})
		}
	default:
		auditStatus = PropertyBasisAuditDocumented
	}

	return PropertyCostBasisSummary{
		PurchasePriceUSD:       prop.PurchasePrice,
		ClosingCostsUSD:        prop.ClosingCosts,
		CapitalImprovementsUSD: prop.CapitalImprovements,
		CostBasisAdjustmentUSD: adjPtr,
		AdjustedBasisUSD:       USDFromCents(sum),
		CapitalImprovementDocs: capDocs,
		BasisAuditStatus:       auditStatus,
	}, gaps, nil
}

func evaluatePropertyDeedGaps(propRef AssetRef, deedDocs []PropertyDocumentSummary) []PropertyGap {
	unverifiedIDs := make([]string, 0)
	for _, doc := range deedDocs {
		if doc.Status == string(CheckDocumentStatusCurrent) {
			return nil
		}
		if doc.Status == string(CheckDocumentStatusUnverified) {
			unverifiedIDs = append(unverifiedIDs, doc.ID)
		}
	}
	if len(unverifiedIDs) > 0 {
		gaps := make([]PropertyGap, 0, len(unverifiedIDs))
		for _, id := range unverifiedIDs {
			ref := "doc:" + id
			if formatted, err := FormatAssetRef(AssetRefDoc, id); err == nil {
				ref = formatted.String()
			}
			gaps = append(gaps, PropertyGap{
				Code:       PropertyGapUnverifiedDeed,
				SubjectRef: ref,
				Message:    fmt.Sprintf("deed document %q is not verified as of query date", id),
			})
		}
		return gaps
	}
	return []PropertyGap{{
		Code:       PropertyGapMissingDeed,
		SubjectRef: propRef.String(),
		Message:    "no unexpired deed document linked to property",
	}}
}

func collectOwnershipEdgeEntityRefs(edge OwnershipEdge) []AssetRef {
	seen := make(map[AssetRef]struct{})
	add := func(ref AssetRef) {
		if ref != "" {
			seen[ref] = struct{}{}
		}
	}
	for _, ref := range edge.CurrentTitling.HolderRefs {
		add(ref)
	}
	add(edge.CurrentTitling.CustodianRef)
	for _, ref := range edge.TargetTitling.HolderRefs {
		add(ref)
	}
	add(edge.TargetTitling.CustodianRef)
	for _, owner := range edge.Owners {
		add(owner.EntityRef)
	}
	for _, ben := range edge.Beneficiaries.Primary {
		add(ben.EntityRef)
	}
	for _, ben := range edge.Beneficiaries.Contingent {
		add(ben.EntityRef)
	}
	refs := make([]AssetRef, 0, len(seen))
	for ref := range seen {
		refs = append(refs, ref)
	}
	SortAssetRefs(refs)
	return refs
}

func buildPropertyTitling(snap *propertySummarySnapshot, propRef AssetRef) (*PropertyTitlingSummary, []PropertyGap) {
	edge, ok := snap.edges[propRef]
	if !ok {
		return nil, []PropertyGap{{
			Code:       PropertyGapMissingOwnershipEdge,
			SubjectRef: propRef.String(),
			Message:    "no active ownership edge recorded for property",
		}}
	}

	refs := collectOwnershipEdgeEntityRefs(edge)
	resolved := make([]HouseholdEntity, 0, len(refs))
	for _, ref := range refs {
		if ent, found := snap.entities[ref]; found {
			resolved = append(resolved, ent)
		} else if ent, found := snap.currentEntities[ref]; found {
			resolved = append(resolved, ent)
		}
	}
	slices.SortFunc(resolved, func(a, b HouseholdEntity) int {
		return strings.Compare(a.ID, b.ID)
	})

	titling := &PropertyTitlingSummary{
		CurrentTitling: edge.CurrentTitling,
		TargetTitling:  edge.TargetTitling,
		FundingStatus:  edge.FundingStatus,
		Owners:         edge.Owners,
		Beneficiaries:  edge.Beneficiaries,
		VerifiedAsOf:   edge.VerifiedAsOf,
		Entities:       resolved,
	}

	gaps := make([]PropertyGap, 0, 2)
	if edge.FundingStatus == OwnershipFundingPending {
		gaps = append(gaps, PropertyGap{
			Code:       PropertyGapPendingTrustRetitling,
			SubjectRef: propRef.String(),
			Message:    "property ownership edge has pending trust retitling",
		})
	}
	if edge.VerifiedAsOf == "" || edge.VerifiedAsOf > snap.asOf {
		gaps = append(gaps, PropertyGap{
			Code:       PropertyGapUnverifiedTitle,
			SubjectRef: propRef.String(),
			Message:    "property ownership edge title is not verified as of query date",
		})
	}
	return titling, gaps
}

func buildPropertyMortgages(
	ctx context.Context,
	snap *propertySummarySnapshot,
	prop RealEstateProperty,
) (
	mortgages []PropertyMortgageSummary,
	totalDebt USD,
	totalEscrow *USD,
	gaps []PropertyGap,
	activeAutopayAccounts []string,
	err error,
) {
	loanSet := make(map[string]budget.LenderLoan)
	for _, loan := range snap.plan.LenderLoans {
		if loan.PropertyID == prop.ID {
			loanSet[loan.ID] = loan
		}
	}
	if prop.LenderLoanID != "" {
		loan, ok := snap.loansByID[prop.LenderLoanID]
		if !ok {
			return nil, USD{}, nil, nil, nil, fmt.Errorf("corrupt real_estate_property %q (/lenderLoanId): linked lender loan %q not found", prop.ID, prop.LenderLoanID)
		}
		loanSet[loan.ID] = loan
	}

	loanIDs := make([]string, 0, len(loanSet))
	for id := range loanSet {
		loanIDs = append(loanIDs, id)
	}
	slices.Sort(loanIDs)

	mortgages = make([]PropertyMortgageSummary, 0, len(loanIDs))
	gaps = make([]PropertyGap, 0)
	activeAutopayAccounts = make([]string, 0)

	var (
		totalDebtCents   int64
		totalEscrowCents int64
		hasAnyOpenEscrow bool
	)
	asOfYear := snap.asOf[:4]

	for _, loanID := range loanIDs {
		loan := loanSet[loanID]
		summary := PropertyMortgageSummary{
			LoanID:                 loan.ID,
			Date:                   loan.Date,
			Archived:               loan.Archived,
			AutopayAccountID:       loan.AutopayAccountID,
			AutopayAccountStatus:   classifyAutopayAccountStatus(loan.AutopayAccountID, snap.knownAccounts),
			EscrowDisbursementsYTD: []PropertyEscrowCategoryTotal{},
		}
		if loan.MonthlyPI != nil {
			pi := USDFromCents(*loan.MonthlyPI)
			summary.MonthlyPIUSD = &pi
		}

		loanRef := "loan:" + loan.ID
		switch {
		case loan.Archived:
			summary.Status = "archived"
			gaps = append(gaps, PropertyGap{
				Code:       PropertyGapArchivedLinkedLoan,
				SubjectRef: loanRef,
				Message:    fmt.Sprintf("linked lender loan %q is archived", loan.ID),
			})
		case loan.Date > snap.asOf:
			summary.Status = "not_open_as_of"
			gaps = append(gaps, PropertyGap{
				Code:       PropertyGapLoanNotOpenAsOf,
				SubjectRef: loanRef,
				Message:    fmt.Sprintf("linked lender loan %q opens on %s, after %s", loan.ID, loan.Date, snap.asOf),
			})
		default:
			summary.Status = "open"
		}

		if loan.Date <= snap.asOf {
			rep, err := lenderReport(ctx, snap.plan, LoanRegisterRequest{LoanID: loan.ID, Date: snap.asOf})
			if err != nil {
				return nil, USD{}, nil, nil, nil, err
			}
			rem := rep.RemainingDebt
			summary.RemainingDebtUSD = &rem
			if rep.Escrow != nil {
				bal := rep.Escrow.Balance
				summary.EscrowBalanceUSD = &bal
				summary.EscrowDisbursementsYTD, err = summarizeEscrowDisbursementsYTD(rep.Escrow.Disbursements, asOfYear, snap.asOf)
				if err != nil {
					return nil, USD{}, nil, nil, nil, err
				}
			}
			if loan.PMI != nil {
				elapsed := calendarMonthsBetween(loan.Date, snap.asOf)
				var pmiUSD USD
				if elapsed < loan.PMI.Months && loan.PMI.Monthly > 0 {
					pmiUSD = USDFromCents(loan.PMI.Monthly)
				}
				summary.ActiveMonthlyPMIUSD = &pmiUSD
			}

			if summary.Status == "open" {
				totalDebtCents, err = checkedAdd64(totalDebtCents, rem.Cents())
				if err != nil {
					return nil, USD{}, nil, nil, nil, err
				}
				if rep.Escrow != nil {
					totalEscrowCents, err = checkedAdd64(totalEscrowCents, rep.Escrow.Balance.Cents())
					if err != nil {
						return nil, USD{}, nil, nil, nil, err
					}
					hasAnyOpenEscrow = true
				}
				if loan.AutopayAccountID == "" {
					gaps = append(gaps, PropertyGap{
						Code:       PropertyGapMissingMortgageAutopay,
						SubjectRef: loanRef,
						Message:    fmt.Sprintf("open linked mortgage %q has no autopayAccountId configured", loan.ID),
					})
				} else {
					activeAutopayAccounts = append(activeAutopayAccounts, loan.AutopayAccountID)
				}
			}
		}

		mortgages = append(mortgages, summary)
	}

	totalDebt = USDFromCents(totalDebtCents)
	if hasAnyOpenEscrow {
		esc := USDFromCents(totalEscrowCents)
		totalEscrow = &esc
	}
	return mortgages, totalDebt, totalEscrow, gaps, activeAutopayAccounts, nil
}

func classifyAutopayAccountStatus(accountID string, knownAccounts map[string]bool) string {
	if accountID == "" {
		return "unconfigured"
	}
	if knownAccounts[accountID] {
		return "known"
	}
	return "declared_only"
}

func classifyResolvedAccountStatus(accountID string, knownAccounts map[string]bool) string {
	if knownAccounts[accountID] {
		return "known"
	}
	return "declared_only"
}

func summarizeEscrowDisbursementsYTD(
	disbursements []EscrowDisbursement,
	asOfYear, asOf string,
) ([]PropertyEscrowCategoryTotal, error) {
	type catAccum struct {
		count int
		cents int64
	}
	byCat := make(map[string]*catAccum)
	for _, d := range disbursements {
		if len(d.Date) < 4 || d.Date[:4] != asOfYear || d.Date > asOf {
			continue
		}
		acc := byCat[d.Category]
		if acc == nil {
			acc = &catAccum{}
			byCat[d.Category] = acc
		}
		next, err := checkedAdd64(acc.cents, d.Amount.Cents())
		if err != nil {
			return nil, err
		}
		acc.cents = next
		acc.count++
	}
	if len(byCat) == 0 {
		return []PropertyEscrowCategoryTotal{}, nil
	}
	cats := make([]string, 0, len(byCat))
	for c := range byCat {
		cats = append(cats, c)
	}
	slices.Sort(cats)
	out := make([]PropertyEscrowCategoryTotal, 0, len(cats))
	for _, c := range cats {
		acc := byCat[c]
		out = append(out, PropertyEscrowCategoryTotal{
			Category: c,
			Count:    acc.count,
			TotalUSD: USDFromCents(acc.cents),
		})
	}
	return out, nil
}

func annualizeRecurringBillCents(amountCents int64, freq string) (int64, error) {
	var mult int64
	switch Frequency(freq) {
	case Weekly:
		mult = 52
	case Monthly:
		mult = 12
	case Quarterly:
		mult = 4
	case Annual:
		mult = 1
	default:
		return 0, fmt.Errorf("unsupported recurring bill frequency %q", freq)
	}
	return checkedMul64(amountCents, mult)
}

func monthlyEquivalentFromAnnualized(annualizedCents int64) (USD, error) {
	if annualizedCents == 0 {
		return USD{}, nil
	}
	monthlyCents, err := roundHalfAwayFromZero(big.NewInt(annualizedCents), big.NewInt(12))
	if err != nil {
		return USD{}, err
	}
	return USDFromCents(monthlyCents), nil
}

func buildPropertyBills(
	snap *propertySummarySnapshot,
	propertyID string,
) (
	bills []PropertyBillSummary,
	costSummary PropertyRecurringCostSummary,
	gaps []PropertyGap,
	activeBillAccounts []PropertyPaymentAccountRef,
	activeBillCards []PropertyPaymentCardRef,
	err error,
) {
	matched := make([]budget.SavedEntry, 0)
	for _, e := range snap.plan.Entries {
		if e.ObligationMeta == nil || e.ObligationMeta.LinkedPropertyID != propertyID {
			continue
		}
		matched = append(matched, e)
	}
	slices.SortFunc(matched, func(a, b budget.SavedEntry) int {
		return strings.Compare(a.ID, b.ID)
	})

	bills = make([]PropertyBillSummary, 0, len(matched))
	gaps = make([]PropertyGap, 0)
	activeBillAccounts = make([]PropertyPaymentAccountRef, 0)
	activeBillCards = make([]PropertyPaymentCardRef, 0)
	missingCardAutopaySeen := make(map[string]struct{})

	type catAccum struct {
		count           int
		annualizedCents int64
	}
	catSums := make(map[string]*catAccum)
	var totalAnnualizedCents int64
	activeCount := 0

	for _, e := range matched {
		meta := e.ObligationMeta
		annualizedCents, err := annualizeRecurringBillCents(e.Amount, e.Frequency)
		if err != nil {
			return nil, PropertyRecurringCostSummary{}, nil, nil, nil, fmt.Errorf("corrupt budget entry %q: %w", e.ID, err)
		}

		var status string
		switch {
		case e.Start > snap.asOf:
			status = "upcoming"
		case e.End != "" && e.End < snap.asOf:
			status = "ended"
		default:
			status = "active"
		}

		var autopay *bool
		if meta.Autopay != nil {
			v := *meta.Autopay
			autopay = &v
		}

		resolvedAccount, resolvedCard, missingCardID := resolveBillPaymentPlumbing(e, snap.cardsByID, snap.knownAccounts)

		bill := PropertyBillSummary{
			ID:                     e.ID,
			Name:                   e.Name,
			Category:               e.Category,
			Frequency:              Frequency(e.Frequency),
			AmountUSD:              USDFromCents(e.Amount),
			StartDate:              e.Start,
			EndDate:                e.End,
			Status:                 status,
			AnnualizedUSD:          USDFromCents(annualizedCents),
			Provider:               meta.Provider,
			AccountNumberLast4:     meta.AccountNumberLast4,
			Autopay:                autopay,
			PaymentMethodRef:       meta.PaymentMethodRef,
			PortalURL:              meta.PortalURL,
			Notes:                  meta.Notes,
			ResolvedPaymentAccount: resolvedAccount,
			ResolvedCard:           resolvedCard,
		}
		bills = append(bills, bill)

		if status != "active" {
			continue
		}

		activeCount++
		totalAnnualizedCents, err = checkedAdd64(totalAnnualizedCents, annualizedCents)
		if err != nil {
			return nil, PropertyRecurringCostSummary{}, nil, nil, nil, err
		}
		acc := catSums[e.Category]
		if acc == nil {
			acc = &catAccum{}
			catSums[e.Category] = acc
		}
		acc.annualizedCents, err = checkedAdd64(acc.annualizedCents, annualizedCents)
		if err != nil {
			return nil, PropertyRecurringCostSummary{}, nil, nil, nil, err
		}
		acc.count++

		if resolvedAccount != nil {
			activeBillAccounts = append(activeBillAccounts, *resolvedAccount)
		}
		if resolvedCard != nil {
			activeBillCards = append(activeBillCards, *resolvedCard)
		}

		if autopay == nil {
			gaps = append(gaps, PropertyGap{
				Code:       PropertyGapUnconfiguredBillAutopay,
				SubjectRef: "bill:" + e.ID,
				Message:    fmt.Sprintf("active recurring bill %q has no autopay status recorded", e.ID),
			})
		} else if *autopay && resolvedAccount == nil && resolvedCard == nil {
			gaps = append(gaps, PropertyGap{
				Code:       PropertyGapUnconfiguredBillAutopay,
				SubjectRef: "bill:" + e.ID,
				Message:    fmt.Sprintf("active recurring bill %q has autopay enabled without a paymentMethodRef", e.ID),
			})
		}

		if missingCardID != "" {
			if _, seen := missingCardAutopaySeen[missingCardID]; !seen {
				missingCardAutopaySeen[missingCardID] = struct{}{}
				gaps = append(gaps, PropertyGap{
					Code:       PropertyGapMissingCardAutopay,
					SubjectRef: "card:" + missingCardID,
					Message:    fmt.Sprintf("card %q paying active property bill has no autopayAccountId configured", missingCardID),
				})
			}
		}
	}

	monthlyEq, err := monthlyEquivalentFromAnnualized(totalAnnualizedCents)
	if err != nil {
		return nil, PropertyRecurringCostSummary{}, nil, nil, nil, err
	}

	cats := make([]string, 0, len(catSums))
	for c := range catSums {
		cats = append(cats, c)
	}
	slices.Sort(cats)
	breakdown := make([]PropertyBillCategorySummary, 0, len(cats))
	for _, c := range cats {
		acc := catSums[c]
		catMonthly, err := monthlyEquivalentFromAnnualized(acc.annualizedCents)
		if err != nil {
			return nil, PropertyRecurringCostSummary{}, nil, nil, nil, err
		}
		breakdown = append(breakdown, PropertyBillCategorySummary{
			Category:             c,
			BillCount:            acc.count,
			AnnualizedUSD:        USDFromCents(acc.annualizedCents),
			MonthlyEquivalentUSD: catMonthly,
		})
	}

	costSummary = PropertyRecurringCostSummary{
		ActiveBillCount:                    activeCount,
		AnnualizedRecurringBillsUSD:        USDFromCents(totalAnnualizedCents),
		MonthlyEquivalentRecurringBillsUSD: monthlyEq,
		CategoryBreakdown:                  breakdown,
	}
	return bills, costSummary, gaps, activeBillAccounts, activeBillCards, nil
}

func resolveBillPaymentPlumbing(
	e budget.SavedEntry,
	cardsByID map[string]budget.SavedCard,
	knownAccounts map[string]bool,
) (*PropertyPaymentAccountRef, *PropertyPaymentCardRef, string) {
	methodRef := ""
	if e.ObligationMeta != nil {
		methodRef = e.ObligationMeta.PaymentMethodRef
	}
	if methodRef == "" && e.CardID != "" {
		methodRef = "card:" + e.CardID
	}
	if methodRef == "" {
		return nil, nil, ""
	}
	if acctID, ok := strings.CutPrefix(methodRef, "account:"); ok && acctID != "" {
		return &PropertyPaymentAccountRef{
			AccountID: acctID,
			Status:    classifyResolvedAccountStatus(acctID, knownAccounts),
		}, nil, ""
	}
	if cardID, ok := strings.CutPrefix(methodRef, "card:"); ok && cardID != "" {
		card, found := cardsByID[cardID]
		if !found {
			return nil, nil, cardID
		}
		var authUsers []string
		if len(card.AuthorizedUserEntityRefs) > 0 {
			authUsers = slices.Clone(card.AuthorizedUserEntityRefs)
			slices.Sort(authUsers)
		}
		cardRef := &PropertyPaymentCardRef{
			CardID:                   card.ID,
			Name:                     card.Name,
			AutopayAccountID:         card.AutopayAccountID,
			PrimaryHolderEntityRef:   card.PrimaryHolderEntityRef,
			AuthorizedUserEntityRefs: authUsers,
		}
		if card.AutopayAccountID == "" {
			return nil, cardRef, card.ID
		}
		acctRef := &PropertyPaymentAccountRef{
			AccountID: card.AutopayAccountID,
			Status:    classifyResolvedAccountStatus(card.AutopayAccountID, knownAccounts),
			ViaCardID: card.ID,
		}
		return acctRef, cardRef, ""
	}
	return nil, nil, ""
}

func buildPropertyPaymentPlumbing(
	knownAccounts map[string]bool,
	mortgageAccountIDs []string,
	billAccounts []PropertyPaymentAccountRef,
	billCards []PropertyPaymentCardRef,
) PropertyPaymentPlumbing {
	type acctMerge struct {
		direct   bool
		viaCards map[string]struct{}
	}
	byAcct := make(map[string]*acctMerge)
	ensureAcct := func(id string) *acctMerge {
		m := byAcct[id]
		if m == nil {
			m = &acctMerge{viaCards: make(map[string]struct{})}
			byAcct[id] = m
		}
		return m
	}
	for _, id := range mortgageAccountIDs {
		if id == "" {
			continue
		}
		ensureAcct(id).direct = true
	}
	for _, ref := range billAccounts {
		if ref.AccountID == "" {
			continue
		}
		m := ensureAcct(ref.AccountID)
		if ref.ViaCardID == "" {
			m.direct = true
		} else {
			m.viaCards[ref.ViaCardID] = struct{}{}
		}
	}

	acctIDs := make([]string, 0, len(byAcct))
	for id := range byAcct {
		acctIDs = append(acctIDs, id)
	}
	slices.Sort(acctIDs)

	accounts := make([]PropertyPaymentAccountRef, 0, len(acctIDs))
	for _, id := range acctIDs {
		m := byAcct[id]
		viaCard := ""
		if !m.direct && len(m.viaCards) == 1 {
			for c := range m.viaCards {
				viaCard = c
			}
		}
		accounts = append(accounts, PropertyPaymentAccountRef{
			AccountID: id,
			Status:    classifyResolvedAccountStatus(id, knownAccounts),
			ViaCardID: viaCard,
		})
	}

	byCard := make(map[string]PropertyPaymentCardRef, len(billCards))
	for _, c := range billCards {
		byCard[c.CardID] = c
	}
	cardIDs := make([]string, 0, len(byCard))
	for id := range byCard {
		cardIDs = append(cardIDs, id)
	}
	slices.Sort(cardIDs)
	cards := make([]PropertyPaymentCardRef, 0, len(cardIDs))
	for _, id := range cardIDs {
		cards = append(cards, byCard[id])
	}

	return PropertyPaymentPlumbing{
		Accounts: accounts,
		Cards:    cards,
	}
}
