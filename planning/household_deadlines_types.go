package planning

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	// Canonical HouseholdDeadlines/v1 deadline categories (10 total).
	DeadlineCategoryBudgetBill         = "budget_bill"
	DeadlineCategoryEstimatedTax       = "estimated_tax"
	DeadlineCategoryRMD                = "rmd"
	DeadlineCategoryEquityVesting      = "equity_vesting"
	DeadlineCategoryOpenEnrollment     = "open_enrollment"
	DeadlineCategoryInsuranceRenewal   = "insurance_renewal"
	DeadlineCategoryPropertyTax        = "property_tax"
	DeadlineCategoryLLCFiling          = "llc_filing"
	DeadlineCategoryDocumentExpiration = "document_expiration"
	DeadlineCategoryEstateReview       = "estate_review"

	// Canonical HouseholdDeadlines/v1 status tokens relative to asOf.
	DeadlineStatusOverdue  = "overdue"
	DeadlineStatusDueToday = "due_today"
	DeadlineStatusUpcoming = "upcoming"

	// Canonical HouseholdDeadlines/v1 severity tokens (critical < warning < info).
	DeadlineSeverityCritical = "critical"
	DeadlineSeverityWarning  = "warning"
	DeadlineSeverityInfo     = "info"

	// Canonical HouseholdDeadlineItem.PaymentStatus tokens (optional, emitted
	// for federal estimated-tax installments when an active TaxYearPosition
	// exists for the deadline's taxYear).
	DeadlinePaymentStatusUnpaid                = "unpaid"
	DeadlinePaymentStatusPartial               = "partial"
	DeadlinePaymentStatusPaid                  = "paid"
	DeadlinePaymentStatusRecordedTargetUnknown = "recorded_target_unknown"

	// Canonical statutory and household deadline subtypes.
	DeadlineSubtypeEstimatedTaxQ1        = "estimated_tax_q1"
	DeadlineSubtypeEstimatedTaxQ2        = "estimated_tax_q2"
	DeadlineSubtypeEstimatedTaxQ3        = "estimated_tax_q3"
	DeadlineSubtypeEstimatedTaxQ4        = "estimated_tax_q4"
	DeadlineSubtypeFirstYearRBD          = "first_year_rbd"
	DeadlineSubtypeAnnualRMD             = "annual_rmd"
	DeadlineSubtypeACAJan1CoverageCutoff = "aca_jan1_coverage_cutoff"
	DeadlineSubtypeACAFinalClose         = "aca_final_close"
	DeadlineSubtypeMedicareAEP           = "medicare_aep"
	DeadlineSubtypeOptionExpiration      = "option_expiration"
	DeadlineSubtypeTermExpiry            = "term_expiry"

	// Bounds and defaults for HouseholdDeadlinesRequest.
	HouseholdDeadlinesMaxWindowDays  = 1827
	DefaultEstateReviewIntervalYears = 3
	MinEstateReviewIntervalYears     = 1
	MaxEstateReviewIntervalYears     = 10
	DefaultIncludeStatutoryDefaults  = true

	householdDeadlinesMinCivilYear = 1900
	householdDeadlinesMaxCivilYear = 2199
)

// CanonicalDeadlineCategories returns a copy of the 10 canonical
// HouseholdDeadlines/v1 category identifiers in canonical order.
func CanonicalDeadlineCategories() []string {
	return []string{
		DeadlineCategoryBudgetBill,
		DeadlineCategoryEstimatedTax,
		DeadlineCategoryRMD,
		DeadlineCategoryEquityVesting,
		DeadlineCategoryOpenEnrollment,
		DeadlineCategoryInsuranceRenewal,
		DeadlineCategoryPropertyTax,
		DeadlineCategoryLLCFiling,
		DeadlineCategoryDocumentExpiration,
		DeadlineCategoryEstateReview,
	}
}

// IsValidDeadlineCategory reports whether category is one of the 10 canonical
// HouseholdDeadlines/v1 category identifiers.
func IsValidDeadlineCategory(category string) bool {
	switch category {
	case DeadlineCategoryBudgetBill,
		DeadlineCategoryEstimatedTax,
		DeadlineCategoryRMD,
		DeadlineCategoryEquityVesting,
		DeadlineCategoryOpenEnrollment,
		DeadlineCategoryInsuranceRenewal,
		DeadlineCategoryPropertyTax,
		DeadlineCategoryLLCFiling,
		DeadlineCategoryDocumentExpiration,
		DeadlineCategoryEstateReview:
		return true
	default:
		return false
	}
}

// IsValidDeadlineStatus reports whether status is one of the 3 canonical
// deadline timing status tokens (overdue, due_today, upcoming).
func IsValidDeadlineStatus(status string) bool {
	switch status {
	case DeadlineStatusOverdue,
		DeadlineStatusDueToday,
		DeadlineStatusUpcoming:
		return true
	default:
		return false
	}
}

// IsValidDeadlineSeverity reports whether severity is one of the 3 canonical
// deadline severity tokens (critical, warning, info).
func IsValidDeadlineSeverity(severity string) bool {
	switch severity {
	case DeadlineSeverityCritical,
		DeadlineSeverityWarning,
		DeadlineSeverityInfo:
		return true
	default:
		return false
	}
}

// IsValidDeadlinePaymentStatus reports whether status is one of the 4
// canonical estimated-tax payment reconciliation status tokens.
func IsValidDeadlinePaymentStatus(status string) bool {
	switch status {
	case DeadlinePaymentStatusUnpaid,
		DeadlinePaymentStatusPartial,
		DeadlinePaymentStatusPaid,
		DeadlinePaymentStatusRecordedTargetUnknown:
		return true
	default:
		return false
	}
}

func deadlineSeverityRank(severity string) int {
	switch severity {
	case DeadlineSeverityCritical:
		return 0
	case DeadlineSeverityWarning:
		return 1
	case DeadlineSeverityInfo:
		return 2
	default:
		return 3
	}
}

func deadlineStatusForDate(dueDate, asOf string) string {
	switch {
	case dueDate < asOf:
		return DeadlineStatusOverdue
	case dueDate == asOf:
		return DeadlineStatusDueToday
	default:
		return DeadlineStatusUpcoming
	}
}

func deadlineSeverityWithStatus(baseSeverity, status string) string {
	if status == DeadlineStatusOverdue {
		return DeadlineSeverityCritical
	}
	return baseSeverity
}

func validateHouseholdDeadlineCivilDate(field, date string) (time.Time, error) {
	t, ok := parseGregorianDate(date)
	if !ok {
		return time.Time{}, fmt.Errorf("expected Gregorian date YYYY-MM-DD for %s", field)
	}
	if t.Year() < householdDeadlinesMinCivilYear || t.Year() > householdDeadlinesMaxCivilYear {
		return time.Time{}, fmt.Errorf("%s year must be between %d and %d", field, householdDeadlinesMinCivilYear, householdDeadlinesMaxCivilYear)
	}
	return t.UTC(), nil
}

// civilDaySpan returns the exact number of calendar days between two UTC
// midnight dates without risking time.Duration overflow on multi-century spans.
func civilDaySpan(from, through time.Time) int64 {
	return (through.UTC().Unix() - from.UTC().Unix()) / 86400
}

// RMDOwnerInput supplies an explicit household member birth date for statutory
// RMD (IRC §401(a)(9), SECURE 2.0 §107) and Medicare AEP (42 CFR §422.62(a)(2))
// applicability.
type RMDOwnerInput struct {
	ID        string `json:"id"`
	BirthDate string `json:"birthDate"`
}

// UnmarshalJSON strictly decodes an RMDOwnerInput JSON object, rejecting
// unknown fields, duplicate keys, missing required fields, nulls, and invalid
// identifiers or dates with RFC 6901 JSON Pointer errors.
func (o *RMDOwnerInput) UnmarshalJSON(raw []byte) error {
	type wire RMDOwnerInput
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	decoded := RMDOwnerInput(w)
	if err := decoded.Validate(); err != nil {
		return err
	}
	*o = decoded
	return nil
}

// Validate checks all RMDOwnerInput structural and date invariants.
func (o RMDOwnerInput) Validate() error {
	if !inventoryLabel(o.ID) {
		return contractjson.At("id", errors.New("supply a nonempty owner id without surrounding whitespace or control characters"))
	}
	if _, err := validateHouseholdDeadlineCivilDate("birthDate", o.BirthDate); err != nil {
		return contractjson.At("birthDate", err)
	}
	return nil
}

// HouseholdDeadlinesRequest configures a read-only single-snapshot aggregation
// of statutory and household compliance deadlines within [From, Through].
type HouseholdDeadlinesRequest struct {
	From                      string          `json:"from"`
	Through                   string          `json:"through"`
	AsOf                      string          `json:"asOf,omitempty"`
	Categories                []string        `json:"categories,omitempty"`
	Scenario                  string          `json:"scenario,omitempty"`
	Owners                    []RMDOwnerInput `json:"owners,omitempty"`
	IncludeStatutoryDefaults  *bool           `json:"includeStatutoryDefaults,omitempty"`
	EstateReviewIntervalYears *int            `json:"estateReviewIntervalYears,omitempty"`
}

// UnmarshalJSON strictly decodes a HouseholdDeadlinesRequest JSON object,
// rejecting unknown fields, duplicate keys, missing required fields, nulls
// (including null slice elements), explicit blank optional strings, invalid
// dates/spans, unknown category enums, and out-of-range intervals with RFC 6901
// JSON Pointer errors.
func (r *HouseholdDeadlinesRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		From                      string          `json:"from"`
		Through                   string          `json:"through"`
		AsOf                      *string         `json:"asOf,omitempty"`
		Categories                json.RawMessage `json:"categories,omitempty"`
		Scenario                  *string         `json:"scenario,omitempty"`
		Owners                    json.RawMessage `json:"owners,omitempty"`
		IncludeStatutoryDefaults  *bool           `json:"includeStatutoryDefaults,omitempty"`
		EstateReviewIntervalYears *int            `json:"estateReviewIntervalYears,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf, err := decodeOtherAssetOptionalString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	scenario, err := decodeOtherAssetOptionalString("scenario", wire.Scenario)
	if err != nil {
		return err
	}
	categories, err := decodeStrictStringSlice(wire.Categories)
	if err != nil {
		return contractjson.At("categories", err)
	}
	owners, err := decodeStrictSlice[RMDOwnerInput](wire.Owners)
	if err != nil {
		return contractjson.At("owners", err)
	}

	decoded := HouseholdDeadlinesRequest{
		From:                      wire.From,
		Through:                   wire.Through,
		AsOf:                      asOf,
		Categories:                categories,
		Scenario:                  scenario,
		Owners:                    owners,
		IncludeStatutoryDefaults:  wire.IncludeStatutoryDefaults,
		EstateReviewIntervalYears: wire.EstateReviewIntervalYears,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks all HouseholdDeadlinesRequest invariants without mutating r.
func (r HouseholdDeadlinesRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a cloned copy with normalized pointers and
// slices.
func (r HouseholdDeadlinesRequest) Canonical() (HouseholdDeadlinesRequest, error) {
	fromTime, err := validateHouseholdDeadlineCivilDate("from", r.From)
	if err != nil {
		return HouseholdDeadlinesRequest{}, contractjson.At("from", err)
	}
	throughTime, err := validateHouseholdDeadlineCivilDate("through", r.Through)
	if err != nil {
		return HouseholdDeadlinesRequest{}, contractjson.At("through", err)
	}
	span := civilDaySpan(fromTime, throughTime)
	if span < 0 {
		return HouseholdDeadlinesRequest{}, contractjson.At("through", errors.New("through must be on or after from"))
	}
	if span > HouseholdDeadlinesMaxWindowDays {
		return HouseholdDeadlinesRequest{}, contractjson.At("through", fmt.Errorf("window from %s through %s is %d days; maximum allowed is %d days", r.From, r.Through, span, HouseholdDeadlinesMaxWindowDays))
	}
	if r.AsOf != "" {
		if _, err := validateHouseholdDeadlineCivilDate("asOf", r.AsOf); err != nil {
			return HouseholdDeadlinesRequest{}, contractjson.At("asOf", err)
		}
	}
	var categories []string
	if r.Categories != nil {
		categories = make([]string, len(r.Categories))
		seenCat := make(map[string]struct{}, len(r.Categories))
		for i, cat := range r.Categories {
			if !IsValidDeadlineCategory(cat) {
				return HouseholdDeadlinesRequest{}, contractjson.At("categories", contractjson.At(strconv.Itoa(i), fmt.Errorf("unknown deadline category %q", cat)))
			}
			if _, dup := seenCat[cat]; dup {
				return HouseholdDeadlinesRequest{}, contractjson.At("categories", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate deadline category %q", cat)))
			}
			seenCat[cat] = struct{}{}
			categories[i] = cat
		}
	}
	if r.Scenario != "" {
		if err := validScenarioID(r.Scenario); err != nil {
			return HouseholdDeadlinesRequest{}, contractjson.At("scenario", err)
		}
	}
	var owners []RMDOwnerInput
	if r.Owners != nil {
		owners = make([]RMDOwnerInput, len(r.Owners))
		seenOwners := make(map[string]struct{}, len(r.Owners))
		for i, owner := range r.Owners {
			if err := owner.Validate(); err != nil {
				return HouseholdDeadlinesRequest{}, contractjson.At("owners", contractjson.At(strconv.Itoa(i), err))
			}
			if _, dup := seenOwners[owner.ID]; dup {
				return HouseholdDeadlinesRequest{}, contractjson.At("owners", contractjson.At(strconv.Itoa(i), contractjson.At("id", fmt.Errorf("duplicate owner id %q", owner.ID))))
			}
			seenOwners[owner.ID] = struct{}{}
			owners[i] = owner
		}
	}
	if err := validateOptionalIntRange("estateReviewIntervalYears", r.EstateReviewIntervalYears, MinEstateReviewIntervalYears, MaxEstateReviewIntervalYears); err != nil {
		return HouseholdDeadlinesRequest{}, err
	}

	return HouseholdDeadlinesRequest{
		From:                      r.From,
		Through:                   r.Through,
		AsOf:                      r.AsOf,
		Categories:                categories,
		Scenario:                  r.Scenario,
		Owners:                    owners,
		IncludeStatutoryDefaults:  cloneBoolPtr(r.IncludeStatutoryDefaults),
		EstateReviewIntervalYears: cloneIntPtr(r.EstateReviewIntervalYears),
	}, nil
}

// EffectiveAsOf returns AsOf when supplied, or defaults to From.
func (r HouseholdDeadlinesRequest) EffectiveAsOf() string {
	if r.AsOf != "" {
		return r.AsOf
	}
	return r.From
}

// EffectiveIncludeStatutoryDefaults returns IncludeStatutoryDefaults when
// supplied, or defaults to true.
func (r HouseholdDeadlinesRequest) EffectiveIncludeStatutoryDefaults() bool {
	if r.IncludeStatutoryDefaults != nil {
		return *r.IncludeStatutoryDefaults
	}
	return DefaultIncludeStatutoryDefaults
}

// EffectiveEstateReviewIntervalYears returns EstateReviewIntervalYears when
// supplied, or defaults to 3.
func (r HouseholdDeadlinesRequest) EffectiveEstateReviewIntervalYears() int {
	if r.EstateReviewIntervalYears != nil {
		return *r.EstateReviewIntervalYears
	}
	return DefaultEstateReviewIntervalYears
}

// IncludesCategory reports whether category is selected by r.Categories
// (all 10 canonical categories are selected when r.Categories is empty).
func (r HouseholdDeadlinesRequest) IncludesCategory(category string) bool {
	if !IsValidDeadlineCategory(category) {
		return false
	}
	if len(r.Categories) == 0 {
		return true
	}
	return slices.Contains(r.Categories, category)
}

// HouseholdDeadlineItem represents one deterministic statutory or household
// compliance deadline in HouseholdDeadlines/v1.
type HouseholdDeadlineItem struct {
	ID              string  `json:"id"`
	Category        string  `json:"category"`
	Subtype         string  `json:"subtype,omitempty"`
	DueDate         string  `json:"dueDate"`
	StatutoryDate   string  `json:"statutoryDate,omitempty"`
	Status          string  `json:"status"`
	Severity        string  `json:"severity"`
	Title           string  `json:"title"`
	Description     string  `json:"description,omitempty"`
	Amount          Balance `json:"amount"`
	PaidAmount      *USD    `json:"paidAmount,omitempty"`
	RemainingAmount *USD    `json:"remainingAmount,omitempty"`
	PaymentStatus   string  `json:"paymentStatus,omitempty"`
	Projected       bool    `json:"projected,omitempty"`
	Source          string  `json:"source,omitempty"`
	SourceID        string  `json:"sourceId,omitempty"`
	Owner           string  `json:"owner,omitempty"`
	Authority       string  `json:"authority,omitempty"`
	TaxYear         int     `json:"taxYear,omitempty"`
}

// UnmarshalJSON strictly decodes a HouseholdDeadlineItem JSON object.
func (item *HouseholdDeadlineItem) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID              string  `json:"id"`
		Category        string  `json:"category"`
		Subtype         *string `json:"subtype,omitempty"`
		DueDate         string  `json:"dueDate"`
		StatutoryDate   *string `json:"statutoryDate,omitempty"`
		Status          string  `json:"status"`
		Severity        string  `json:"severity"`
		Title           string  `json:"title"`
		Description     *string `json:"description,omitempty"`
		Amount          Balance `json:"amount"`
		PaidAmount      *USD    `json:"paidAmount,omitempty"`
		RemainingAmount *USD    `json:"remainingAmount,omitempty"`
		PaymentStatus   *string `json:"paymentStatus,omitempty"`
		Projected       bool    `json:"projected,omitempty"`
		Source          *string `json:"source,omitempty"`
		SourceID        *string `json:"sourceId,omitempty"`
		Owner           *string `json:"owner,omitempty"`
		Authority       *string `json:"authority,omitempty"`
		TaxYear         int     `json:"taxYear,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	subtype, err := decodeOtherAssetOptionalString("subtype", wire.Subtype)
	if err != nil {
		return err
	}
	statutoryDate, err := decodeOtherAssetOptionalString("statutoryDate", wire.StatutoryDate)
	if err != nil {
		return err
	}
	description, err := decodeOtherAssetOptionalString("description", wire.Description)
	if err != nil {
		return err
	}
	paymentStatus, err := decodeOtherAssetOptionalString("paymentStatus", wire.PaymentStatus)
	if err != nil {
		return err
	}
	source, err := decodeOtherAssetOptionalString("source", wire.Source)
	if err != nil {
		return err
	}
	sourceID, err := decodeOtherAssetOptionalString("sourceId", wire.SourceID)
	if err != nil {
		return err
	}
	owner, err := decodeOtherAssetOptionalString("owner", wire.Owner)
	if err != nil {
		return err
	}
	authority, err := decodeOtherAssetOptionalString("authority", wire.Authority)
	if err != nil {
		return err
	}
	decoded := HouseholdDeadlineItem{
		ID:              wire.ID,
		Category:        wire.Category,
		Subtype:         subtype,
		DueDate:         wire.DueDate,
		StatutoryDate:   statutoryDate,
		Status:          wire.Status,
		Severity:        wire.Severity,
		Title:           wire.Title,
		Description:     description,
		Amount:          wire.Amount,
		PaidAmount:      wire.PaidAmount,
		RemainingAmount: wire.RemainingAmount,
		PaymentStatus:   paymentStatus,
		Projected:       wire.Projected,
		Source:          source,
		SourceID:        sourceID,
		Owner:           owner,
		Authority:       authority,
		TaxYear:         wire.TaxYear,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*item = decoded
	return nil
}

// Validate checks all structural invariants on a HouseholdDeadlineItem.
func (item HouseholdDeadlineItem) Validate() error {
	if strings.TrimSpace(item.ID) == "" {
		return contractjson.At("id", errors.New("id must be nonblank"))
	}
	if !IsValidDeadlineCategory(item.Category) {
		return contractjson.At("category", fmt.Errorf("unknown deadline category %q", item.Category))
	}
	if _, err := validateHouseholdDeadlineCivilDate("dueDate", item.DueDate); err != nil {
		return contractjson.At("dueDate", err)
	}
	if item.StatutoryDate != "" {
		if _, err := validateHouseholdDeadlineCivilDate("statutoryDate", item.StatutoryDate); err != nil {
			return contractjson.At("statutoryDate", err)
		}
	}
	if !IsValidDeadlineStatus(item.Status) {
		return contractjson.At("status", errors.New("status must be overdue, due_today, or upcoming"))
	}
	if !IsValidDeadlineSeverity(item.Severity) {
		return contractjson.At("severity", errors.New("severity must be critical, warning, or info"))
	}
	if strings.TrimSpace(item.Title) == "" {
		return contractjson.At("title", errors.New("title must be nonblank"))
	}
	if item.PaidAmount != nil && item.PaidAmount.Cents() < 0 {
		return contractjson.At("paidAmount", errors.New("paidAmount must be nonnegative"))
	}
	if item.RemainingAmount != nil && item.RemainingAmount.Cents() < 0 {
		return contractjson.At("remainingAmount", errors.New("remainingAmount must be nonnegative"))
	}
	if item.PaymentStatus != "" {
		if !IsValidDeadlinePaymentStatus(item.PaymentStatus) {
			return contractjson.At("paymentStatus", errors.New("paymentStatus must be unpaid, partial, paid, or recorded_target_unknown"))
		}
		if item.PaidAmount == nil {
			return contractjson.At("paidAmount", errors.New("paidAmount is required when paymentStatus is set"))
		}
		switch item.PaymentStatus {
		case DeadlinePaymentStatusRecordedTargetUnknown:
			if item.RemainingAmount != nil {
				return contractjson.At("remainingAmount", errors.New("remainingAmount must be omitted when paymentStatus is recorded_target_unknown"))
			}
			if item.PaidAmount.Cents() <= 0 {
				return contractjson.At("paidAmount", errors.New("paidAmount must be positive when paymentStatus is recorded_target_unknown"))
			}
		case DeadlinePaymentStatusPaid:
			if item.RemainingAmount == nil {
				return contractjson.At("remainingAmount", errors.New("remainingAmount is required when paymentStatus is paid"))
			}
			if item.RemainingAmount.Cents() != 0 {
				return contractjson.At("remainingAmount", errors.New("remainingAmount must be $0.00 when paymentStatus is paid"))
			}
		case DeadlinePaymentStatusPartial:
			if item.RemainingAmount == nil {
				return contractjson.At("remainingAmount", errors.New("remainingAmount is required when paymentStatus is partial"))
			}
			if item.PaidAmount.Cents() <= 0 {
				return contractjson.At("paidAmount", errors.New("paidAmount must be positive when paymentStatus is partial"))
			}
			if item.RemainingAmount.Cents() <= 0 {
				return contractjson.At("remainingAmount", errors.New("remainingAmount must be positive when paymentStatus is partial"))
			}
		case DeadlinePaymentStatusUnpaid:
			if item.RemainingAmount == nil {
				return contractjson.At("remainingAmount", errors.New("remainingAmount is required when paymentStatus is unpaid"))
			}
			if item.PaidAmount.Cents() != 0 {
				return contractjson.At("paidAmount", errors.New("paidAmount must be $0.00 when paymentStatus is unpaid"))
			}
		}
	} else {
		if item.PaidAmount != nil {
			return contractjson.At("paidAmount", errors.New("paidAmount requires paymentStatus"))
		}
		if item.RemainingAmount != nil {
			return contractjson.At("remainingAmount", errors.New("remainingAmount requires paymentStatus"))
		}
	}
	if item.TaxYear != 0 && (item.TaxYear < householdDeadlinesMinCivilYear-1 || item.TaxYear > householdDeadlinesMaxCivilYear+1) {
		return contractjson.At("taxYear", fmt.Errorf("taxYear must be between %d and %d", householdDeadlinesMinCivilYear-1, householdDeadlinesMaxCivilYear+1))
	}
	return nil
}

// DeadlineCategoryCount reports the number of emitted deadlines for one
// canonical category.
type DeadlineCategoryCount struct {
	Category string `json:"category"`
	Count    int    `json:"count"`
}

// UnmarshalJSON strictly decodes a DeadlineCategoryCount JSON object.
func (c *DeadlineCategoryCount) UnmarshalJSON(raw []byte) error {
	type wire DeadlineCategoryCount
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	decoded := DeadlineCategoryCount(w)
	if err := decoded.Validate(); err != nil {
		return err
	}
	*c = decoded
	return nil
}

// Validate checks structural invariants on a DeadlineCategoryCount.
func (c DeadlineCategoryCount) Validate() error {
	if !IsValidDeadlineCategory(c.Category) {
		return contractjson.At("category", fmt.Errorf("unknown deadline category %q", c.Category))
	}
	if c.Count < 0 {
		return contractjson.At("count", errors.New("count must be nonnegative"))
	}
	return nil
}

// HouseholdDeadlinesResult holds the deterministic sorted compliance calendar
// and explicit completeness diagnostics for a HouseholdDeadlines/v1 query.
type HouseholdDeadlinesResult struct {
	From             string                  `json:"from"`
	Through          string                  `json:"through"`
	AsOf             string                  `json:"asOf"`
	Complete         bool                    `json:"complete"`
	Count            int                     `json:"count"`
	OverdueCount     int                     `json:"overdueCount"`
	CriticalCount    int                     `json:"criticalCount"`
	CountsByCategory []DeadlineCategoryCount `json:"countsByCategory"`
	Deadlines        []HouseholdDeadlineItem `json:"deadlines"`
	MissingInputs    []string                `json:"missingInputs"`
}

// UnmarshalJSON strictly decodes a HouseholdDeadlinesResult JSON object and
// verifies all count, sort, and completeness invariants.
func (r *HouseholdDeadlinesResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		From             string          `json:"from"`
		Through          string          `json:"through"`
		AsOf             string          `json:"asOf"`
		Complete         bool            `json:"complete"`
		Count            int             `json:"count"`
		OverdueCount     int             `json:"overdueCount"`
		CriticalCount    int             `json:"criticalCount"`
		CountsByCategory json.RawMessage `json:"countsByCategory"`
		Deadlines        json.RawMessage `json:"deadlines"`
		MissingInputs    json.RawMessage `json:"missingInputs"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	countsByCategory, err := decodeStrictSlice[DeadlineCategoryCount](wire.CountsByCategory)
	if err != nil {
		return contractjson.At("countsByCategory", err)
	}
	deadlines, err := decodeStrictSlice[HouseholdDeadlineItem](wire.Deadlines)
	if err != nil {
		return contractjson.At("deadlines", err)
	}
	missingInputs, err := decodeStrictStringSlice(wire.MissingInputs)
	if err != nil {
		return contractjson.At("missingInputs", err)
	}
	decoded := HouseholdDeadlinesResult{
		From:             wire.From,
		Through:          wire.Through,
		AsOf:             wire.AsOf,
		Complete:         wire.Complete,
		Count:            wire.Count,
		OverdueCount:     wire.OverdueCount,
		CriticalCount:    wire.CriticalCount,
		CountsByCategory: countsByCategory,
		Deadlines:        deadlines,
		MissingInputs:    missingInputs,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks structural, count, and completeness invariants on r.
func (r HouseholdDeadlinesResult) Validate() error {
	fromTime, err := validateHouseholdDeadlineCivilDate("from", r.From)
	if err != nil {
		return contractjson.At("from", err)
	}
	throughTime, err := validateHouseholdDeadlineCivilDate("through", r.Through)
	if err != nil {
		return contractjson.At("through", err)
	}
	span := civilDaySpan(fromTime, throughTime)
	if span < 0 {
		return contractjson.At("through", errors.New("through must be on or after from"))
	}
	if span > HouseholdDeadlinesMaxWindowDays {
		return contractjson.At("through", fmt.Errorf("window exceeds %d days", HouseholdDeadlinesMaxWindowDays))
	}
	if _, err := validateHouseholdDeadlineCivilDate("asOf", r.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	if r.Deadlines == nil {
		return contractjson.At("deadlines", errors.New("deadlines must be non-nil"))
	}
	if r.CountsByCategory == nil {
		return contractjson.At("countsByCategory", errors.New("countsByCategory must be non-nil"))
	}
	if r.MissingInputs == nil {
		return contractjson.At("missingInputs", errors.New("missingInputs must be non-nil"))
	}

	wantComplete := len(r.MissingInputs) == 0
	if r.Complete != wantComplete {
		return contractjson.At("complete", fmt.Errorf("complete must be %t when missingInputs has %d entries", wantComplete, len(r.MissingInputs)))
	}
	if r.Count != len(r.Deadlines) {
		return contractjson.At("count", fmt.Errorf("count %d does not match deadlines length %d", r.Count, len(r.Deadlines)))
	}

	var overdue, critical int
	actualByCategory := make(map[string]int)
	for i, item := range r.Deadlines {
		if err := item.Validate(); err != nil {
			return contractjson.At("deadlines", contractjson.At(strconv.Itoa(i), err))
		}
		if item.DueDate < r.From || item.DueDate > r.Through {
			return contractjson.At("deadlines", contractjson.At(strconv.Itoa(i), contractjson.At("dueDate", fmt.Errorf("dueDate %s falls outside [%s, %s]", item.DueDate, r.From, r.Through))))
		}
		if wantStatus := deadlineStatusForDate(item.DueDate, r.AsOf); item.Status != wantStatus {
			return contractjson.At("deadlines", contractjson.At(strconv.Itoa(i), contractjson.At("status", fmt.Errorf("status %q does not match expected %q for dueDate %s as of %s", item.Status, wantStatus, item.DueDate, r.AsOf))))
		}
		if i > 0 && CompareHouseholdDeadlineItem(r.Deadlines[i-1], item) > 0 {
			return contractjson.At("deadlines", contractjson.At(strconv.Itoa(i), errors.New("deadlines must be sorted by (dueDate, severityRank, category, id)")))
		}
		if item.Status == DeadlineStatusOverdue {
			overdue++
		}
		if item.Severity == DeadlineSeverityCritical {
			critical++
		}
		actualByCategory[item.Category]++
	}
	for i, missing := range r.MissingInputs {
		if strings.TrimSpace(missing) == "" {
			return contractjson.At("missingInputs", contractjson.At(strconv.Itoa(i), errors.New("missing input token must be nonblank")))
		}
		if i > 0 && missing <= r.MissingInputs[i-1] {
			return contractjson.At("missingInputs", contractjson.At(strconv.Itoa(i), errors.New("missingInputs must be strictly sorted ascending and deduplicated")))
		}
	}
	if r.OverdueCount != overdue {
		return contractjson.At("overdueCount", fmt.Errorf("overdueCount %d does not match actual overdue count %d", r.OverdueCount, overdue))
	}
	if r.CriticalCount != critical {
		return contractjson.At("criticalCount", fmt.Errorf("criticalCount %d does not match actual critical count %d", r.CriticalCount, critical))
	}

	seenCat := make(map[string]struct{}, len(r.CountsByCategory))
	totalCatCount := 0
	for i, entry := range r.CountsByCategory {
		if err := entry.Validate(); err != nil {
			return contractjson.At("countsByCategory", contractjson.At(strconv.Itoa(i), err))
		}
		if i > 0 && entry.Category <= r.CountsByCategory[i-1].Category {
			return contractjson.At("countsByCategory", contractjson.At(strconv.Itoa(i), errors.New("countsByCategory must be strictly sorted ascending by category")))
		}
		if _, dup := seenCat[entry.Category]; dup {
			return contractjson.At("countsByCategory", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate category %q", entry.Category)))
		}
		seenCat[entry.Category] = struct{}{}
		if actualByCategory[entry.Category] != entry.Count {
			return contractjson.At("countsByCategory", contractjson.At(strconv.Itoa(i), fmt.Errorf("count %d for %q does not match deadlines count %d", entry.Count, entry.Category, actualByCategory[entry.Category])))
		}
		totalCatCount += entry.Count
	}
	if totalCatCount != len(r.Deadlines) {
		return contractjson.At("countsByCategory", fmt.Errorf("category counts total %d does not match deadlines length %d", totalCatCount, len(r.Deadlines)))
	}
	return nil
}

// CompareHouseholdDeadlineItem defines the canonical ascending sort order for
// HouseholdDeadlines/v1: (dueDate, severityRank [critical < warning < info],
// category, id).
func CompareHouseholdDeadlineItem(a, b HouseholdDeadlineItem) int {
	if c := strings.Compare(a.DueDate, b.DueDate); c != 0 {
		return c
	}
	if c := cmp.Compare(deadlineSeverityRank(a.Severity), deadlineSeverityRank(b.Severity)); c != 0 {
		return c
	}
	if c := strings.Compare(a.Category, b.Category); c != 0 {
		return c
	}
	return strings.Compare(a.ID, b.ID)
}

// SortHouseholdDeadlines sorts items in place by CompareHouseholdDeadlineItem.
func SortHouseholdDeadlines(items []HouseholdDeadlineItem) {
	slices.SortStableFunc(items, CompareHouseholdDeadlineItem)
}

func buildHouseholdDeadlinesResult(
	from, through, asOf string,
	deadlines []HouseholdDeadlineItem,
	missingInputs []string,
) HouseholdDeadlinesResult {
	sortedDeadlines := make([]HouseholdDeadlineItem, len(deadlines))
	copy(sortedDeadlines, deadlines)
	SortHouseholdDeadlines(sortedDeadlines)

	var overdueCount, criticalCount int
	catCounts := make(map[string]int)
	for _, item := range sortedDeadlines {
		if item.Status == DeadlineStatusOverdue {
			overdueCount++
		}
		if item.Severity == DeadlineSeverityCritical {
			criticalCount++
		}
		catCounts[item.Category]++
	}

	categories := make([]string, 0, len(catCounts))
	for cat := range catCounts {
		categories = append(categories, cat)
	}
	slices.Sort(categories)
	countsByCategory := make([]DeadlineCategoryCount, 0, len(categories))
	for _, cat := range categories {
		countsByCategory = append(countsByCategory, DeadlineCategoryCount{
			Category: cat,
			Count:    catCounts[cat],
		})
	}

	dedupMissing := make([]string, 0, len(missingInputs))
	if len(missingInputs) > 0 {
		tmp := slices.Clone(missingInputs)
		slices.Sort(tmp)
		dedupMissing = slices.Compact(tmp)
	}

	return HouseholdDeadlinesResult{
		From:             from,
		Through:          through,
		AsOf:             asOf,
		Complete:         len(dedupMissing) == 0,
		Count:            len(sortedDeadlines),
		OverdueCount:     overdueCount,
		CriticalCount:    criticalCount,
		CountsByCategory: countsByCategory,
		Deadlines:        sortedDeadlines,
		MissingInputs:    dedupMissing,
	}
}
