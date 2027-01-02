package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// MonthlyCloseSchemaVersion is the current VersionedEnvelope schemaVersion for MonthlyClose payloads.
	MonthlyCloseSchemaVersion = 1

	monthlyCloseCollection         = "v1/monthlyclose"
	monthlyCloseRevisionCollection = "v1/monthlycloserev"

	// Canonical MonthlyClose readiness state tokens.
	MonthlyCloseStatusOpen                = "open"
	MonthlyCloseStatusNeedsReconciliation = "needs_reconciliation"
	MonthlyCloseStatusReady               = "ready"
	MonthlyCloseStatusClosed              = "closed"

	// Canonical closed 6-state MonthlyClose SLO status tokens (ADR-0007 INV-0007-05).
	MonthlyCloseSLOStatusNotYetEligible = "not_yet_eligible"
	MonthlyCloseSLOStatusOnTrack        = "on_track"
	MonthlyCloseSLOStatusPastTarget     = "past_target"
	MonthlyCloseSLOStatusEscalated      = "escalated"
	MonthlyCloseSLOStatusMet            = "met"
	MonthlyCloseSLOStatusMetLate        = "met_late"

	// Canonical MonthlyClose checklist gate codes (fixed 6-element legacy order,
	// plus opt-in 7th financial_completeness gate at index 6).
	MonthlyCloseGateBudgetClose           = "budget_close"
	MonthlyCloseGateBankReconciliation    = "bank_reconciliation"
	MonthlyCloseGateCardStatements        = "card_statements"
	MonthlyCloseGateQuoteFreshness        = "quote_freshness"
	MonthlyCloseGateSweepReview           = "sweep_review"
	MonthlyCloseGateMandateCompliance     = "mandate_compliance"
	MonthlyCloseGateFinancialCompleteness = "financial_completeness"

	// MonthlyCloseGateCount is the fixed number of canonical legacy checklist gates.
	MonthlyCloseGateCount = 6

	// MonthlyCloseGateCountWithCompleteness is the canonical checklist gate count
	// when opt-in financial_completeness is included at index 6.
	MonthlyCloseGateCountWithCompleteness = 7

	// Canonical MonthlyClose checklist gate status tokens.
	MonthlyCloseGateStatusPass          = "pass"
	MonthlyCloseGateStatusFail          = "fail"
	MonthlyCloseGateStatusWarn          = "warn"
	MonthlyCloseGateStatusNotApplicable = "not_applicable"

	// Canonical balance sheet sleeve identifiers.
	BalanceSheetSleeveCash        = "cash"
	BalanceSheetSleeveInvestments = "investments"
	BalanceSheetSleeveDebt        = "debt"
	BalanceSheetSleeveRealEstate  = "realEstate"
	BalanceSheetSleeveOtherAssets = "otherAssets"

	// Default and valid bounds for MonthlyClose request fields.
	DefaultMonthlyCloseQuoteMaxAgeDays = 7
	MinMonthlyCloseQuoteMaxAgeDays     = 0
	MaxMonthlyCloseQuoteMaxAgeDays     = 90

	DefaultMonthlyCloseSweepShareBps = 10000
	MinMonthlyCloseSweepShareBps     = 0
	MaxMonthlyCloseSweepShareBps     = 10000

	MonthlyCloseMaxNotesBytes = 2048

	monthlyCloseMinCivilYear = 1900
	monthlyCloseMaxCivilYear = 2199

	// Canonical MonthlyClose restatement authorization mode tokens.
	MonthlyCloseRestatementAuthExplicitApproval = "explicit_approval"
	MonthlyCloseRestatementAuthStandingAuth     = "standing_auth"
)

// IsValidMonthlyCloseStatus reports whether status is one of the 4 canonical
// MonthlyClose readiness state tokens.
func IsValidMonthlyCloseStatus(status string) bool {
	switch status {
	case MonthlyCloseStatusOpen,
		MonthlyCloseStatusNeedsReconciliation,
		MonthlyCloseStatusReady,
		MonthlyCloseStatusClosed:
		return true
	default:
		return false
	}
}

// IsValidMonthlyCloseSLOStatus reports whether status is one of the 6
// canonical closed-enum MonthlyClose SLO status tokens (ADR-0007 INV-0007-05).
func IsValidMonthlyCloseSLOStatus(status string) bool {
	switch status {
	case MonthlyCloseSLOStatusNotYetEligible,
		MonthlyCloseSLOStatusOnTrack,
		MonthlyCloseSLOStatusPastTarget,
		MonthlyCloseSLOStatusEscalated,
		MonthlyCloseSLOStatusMet,
		MonthlyCloseSLOStatusMetLate:
		return true
	default:
		return false
	}
}

// CanonicalMonthlyCloseSLOStatuses returns a freshly allocated slice of the 6
// canonical MonthlyClose SLO status tokens.
func CanonicalMonthlyCloseSLOStatuses() []string {
	return []string{
		MonthlyCloseSLOStatusNotYetEligible,
		MonthlyCloseSLOStatusOnTrack,
		MonthlyCloseSLOStatusPastTarget,
		MonthlyCloseSLOStatusEscalated,
		MonthlyCloseSLOStatusMet,
		MonthlyCloseSLOStatusMetLate,
	}
}

// IsValidMonthlyCloseGateCode reports whether code is one of the 7 canonical
// MonthlyClose checklist gate codes (6 legacy gates plus opt-in
// financial_completeness).
func IsValidMonthlyCloseGateCode(code string) bool {
	switch code {
	case MonthlyCloseGateBudgetClose,
		MonthlyCloseGateBankReconciliation,
		MonthlyCloseGateCardStatements,
		MonthlyCloseGateQuoteFreshness,
		MonthlyCloseGateSweepReview,
		MonthlyCloseGateMandateCompliance,
		MonthlyCloseGateFinancialCompleteness:
		return true
	default:
		return false
	}
}

// IsValidMonthlyCloseGateStatus reports whether status is one of the 4
// canonical MonthlyClose checklist gate status tokens.
func IsValidMonthlyCloseGateStatus(status string) bool {
	switch status {
	case MonthlyCloseGateStatusPass,
		MonthlyCloseGateStatusFail,
		MonthlyCloseGateStatusWarn,
		MonthlyCloseGateStatusNotApplicable:
		return true
	default:
		return false
	}
}

// IsValidBalanceSheetSleeve reports whether sleeve is one of the 5 canonical
// household balance sheet sleeve identifiers.
func IsValidBalanceSheetSleeve(sleeve string) bool {
	switch sleeve {
	case BalanceSheetSleeveCash,
		BalanceSheetSleeveInvestments,
		BalanceSheetSleeveDebt,
		BalanceSheetSleeveRealEstate,
		BalanceSheetSleeveOtherAssets:
		return true
	default:
		return false
	}
}

func monthlyCloseCanonicalGateOrder() [MonthlyCloseGateCount]string {
	return [MonthlyCloseGateCount]string{
		MonthlyCloseGateBudgetClose,
		MonthlyCloseGateBankReconciliation,
		MonthlyCloseGateCardStatements,
		MonthlyCloseGateQuoteFreshness,
		MonthlyCloseGateSweepReview,
		MonthlyCloseGateMandateCompliance,
	}
}

func monthlyCloseMonthBounds(month string) (monthStart, monthEnd string, err error) {
	start, err := parseBillVarianceMonth(month, "month")
	if err != nil {
		return "", "", err
	}
	return start.Format(time.DateOnly), start.AddDate(0, 1, -1).Format(time.DateOnly), nil
}

func monthlyCloseNextMonthEnd(month string) (string, error) {
	start, err := parseBillVarianceMonth(month, "month")
	if err != nil {
		return "", err
	}
	nextEnd := start.AddDate(0, 2, -1)
	if nextEnd.Year() > monthlyCloseMaxCivilYear {
		return "", contractjson.At("month", fmt.Errorf("next month after %s exceeds %d", month, monthlyCloseMaxCivilYear))
	}
	return nextEnd.Format(time.DateOnly), nil
}

// MonthlyCloseBalanceSheetAccount records one valued (or explicitly unknown)
// account, register, loan, property, or other asset in a USD balance sheet
// snapshot. For debt sleeve accounts, Value carries positive RemainingDebt
// magnitude (contributing -RemainingDebt to net worth). For cash sleeve credit
// card registers, Value is signed negative for card debt.
type MonthlyCloseBalanceSheetAccount struct {
	Sleeve        string          `json:"sleeve"`
	Source        string          `json:"source"`
	ID            string          `json:"id"`
	Date          string          `json:"date,omitempty"`
	Native        *CurrencyAmount `json:"native,omitempty"`
	Value         Balance         `json:"value"`
	MissingReason string          `json:"missingReason,omitempty"`
}

// UnmarshalJSON strictly decodes a MonthlyCloseBalanceSheetAccount JSON object.
func (a *MonthlyCloseBalanceSheetAccount) UnmarshalJSON(raw []byte) error {
	type wire MonthlyCloseBalanceSheetAccount
	if err := contractjson.Object(raw, (*wire)(a)); err != nil {
		return err
	}
	if !IsValidBalanceSheetSleeve(a.Sleeve) {
		return contractjson.At("sleeve", errors.New("sleeve must be cash, investments, debt, realEstate, or otherAssets"))
	}
	if strings.TrimSpace(a.Source) == "" {
		return contractjson.At("source", errors.New("source must be nonblank"))
	}
	if strings.TrimSpace(a.ID) == "" {
		return contractjson.At("id", errors.New("id must be nonblank"))
	}
	if a.Date != "" {
		if err := validateInsurancePolicyCivilDate("date", a.Date); err != nil {
			return contractjson.At("date", err)
		}
	}
	if _, known := a.Value.Value(); known {
		if a.MissingReason != "" {
			return contractjson.At("missingReason", errors.New("missingReason must be omitted when value is known"))
		}
	} else if strings.TrimSpace(a.MissingReason) == "" {
		return contractjson.At("missingReason", errors.New("missingReason is required when value is unknown"))
	}
	return nil
}

// MonthlyCloseBalanceSheetSleeve summarizes one balance sheet sleeve in exact
// integer USD cents.
type MonthlyCloseBalanceSheetSleeve struct {
	KnownTotal   USD     `json:"knownTotal"`
	Total        Balance `json:"total"`
	AccountCount int     `json:"accountCount"`
	MissingCount int     `json:"missingCount"`
	Complete     bool    `json:"complete"`
}

// UnmarshalJSON strictly decodes a MonthlyCloseBalanceSheetSleeve JSON object.
func (s *MonthlyCloseBalanceSheetSleeve) UnmarshalJSON(raw []byte) error {
	type wire MonthlyCloseBalanceSheetSleeve
	if err := contractjson.Object(raw, (*wire)(s)); err != nil {
		return err
	}
	return s.Validate()
}

// Validate verifies structural invariants on MonthlyCloseBalanceSheetSleeve.
func (s MonthlyCloseBalanceSheetSleeve) Validate() error {
	if s.AccountCount < 0 {
		return contractjson.At("accountCount", errors.New("accountCount must be nonnegative"))
	}
	if s.MissingCount < 0 || s.MissingCount > s.AccountCount {
		return contractjson.At("missingCount", errors.New("missingCount must be between 0 and accountCount"))
	}
	wantComplete := s.MissingCount == 0
	if s.Complete != wantComplete {
		return contractjson.At("complete", fmt.Errorf("complete must be %t when missingCount is %d", wantComplete, s.MissingCount))
	}
	totVal, totKnown := s.Total.Value()
	if s.Complete && (!totKnown || totVal.Cents() != s.KnownTotal.Cents()) {
		return contractjson.At("total", errors.New("complete sleeve must carry known total equal to knownTotal"))
	}
	if !s.Complete && totKnown {
		return contractjson.At("total", errors.New("incomplete sleeve must carry unknown total"))
	}
	return nil
}

// MonthlyCloseBalanceSheet is a point-in-time USD exact-cent balance sheet
// across all five household sleeves (cash, investments, debt, realEstate,
// otherAssets) with explicit completeness semantics.
type MonthlyCloseBalanceSheet struct {
	AsOf                 string                            `json:"asOf"`
	Currency             string                            `json:"currency"`
	Complete             bool                              `json:"complete"`
	KnownAssets          USD                               `json:"knownAssets"`
	KnownLiabilities     USD                               `json:"knownLiabilities"`
	KnownNetWorth        USD                               `json:"knownNetWorth"`
	NetWorth             Balance                           `json:"netWorth"`
	Cash                 MonthlyCloseBalanceSheetSleeve    `json:"cash"`
	Investments          MonthlyCloseBalanceSheetSleeve    `json:"investments"`
	Debt                 MonthlyCloseBalanceSheetSleeve    `json:"debt"`
	RealEstate           MonthlyCloseBalanceSheetSleeve    `json:"realEstate"`
	OtherAssets          MonthlyCloseBalanceSheetSleeve    `json:"otherAssets"`
	Accounts             []MonthlyCloseBalanceSheetAccount `json:"accounts"`
	MissingValuationRefs []string                          `json:"missingValuationRefs"`
}

// UnmarshalJSON strictly decodes a MonthlyCloseBalanceSheet JSON object.
func (b *MonthlyCloseBalanceSheet) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                 string                         `json:"asOf"`
		Currency             string                         `json:"currency"`
		Complete             bool                           `json:"complete"`
		KnownAssets          USD                            `json:"knownAssets"`
		KnownLiabilities     USD                            `json:"knownLiabilities"`
		KnownNetWorth        USD                            `json:"knownNetWorth"`
		NetWorth             Balance                        `json:"netWorth"`
		Cash                 MonthlyCloseBalanceSheetSleeve `json:"cash"`
		Investments          MonthlyCloseBalanceSheetSleeve `json:"investments"`
		Debt                 MonthlyCloseBalanceSheetSleeve `json:"debt"`
		RealEstate           MonthlyCloseBalanceSheetSleeve `json:"realEstate"`
		OtherAssets          MonthlyCloseBalanceSheetSleeve `json:"otherAssets"`
		Accounts             json.RawMessage                `json:"accounts"`
		MissingValuationRefs json.RawMessage                `json:"missingValuationRefs"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	accounts, err := decodeStrictSlice[MonthlyCloseBalanceSheetAccount](wire.Accounts)
	if err != nil {
		return contractjson.At("accounts", err)
	}
	missingRefs, err := decodeStrictStringSlice(wire.MissingValuationRefs)
	if err != nil {
		return contractjson.At("missingValuationRefs", err)
	}
	decoded := MonthlyCloseBalanceSheet{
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
		Accounts:             accounts,
		MissingValuationRefs: missingRefs,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*b = decoded
	return nil
}

// Validate verifies structural invariants on MonthlyCloseBalanceSheet.
func (b MonthlyCloseBalanceSheet) Validate() error {
	if err := validateInsurancePolicyCivilDate("asOf", b.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	if b.Currency != "USD" {
		return contractjson.At("currency", errors.New("currency must be USD"))
	}
	if b.KnownAssets.Cents() < 0 {
		return contractjson.At("knownAssets", errors.New("knownAssets must be nonnegative"))
	}
	if b.KnownLiabilities.Cents() < 0 {
		return contractjson.At("knownLiabilities", errors.New("knownLiabilities must be nonnegative"))
	}
	wantNetWorth := new(big.Int).Sub(big.NewInt(b.KnownAssets.Cents()), big.NewInt(b.KnownLiabilities.Cents()))
	if !wantNetWorth.IsInt64() || wantNetWorth.Int64() != b.KnownNetWorth.Cents() {
		return contractjson.At("knownNetWorth", errors.New("knownNetWorth must equal knownAssets minus knownLiabilities"))
	}
	for _, sleeveCheck := range []struct {
		field  string
		sleeve MonthlyCloseBalanceSheetSleeve
	}{
		{"cash", b.Cash},
		{"investments", b.Investments},
		{"debt", b.Debt},
		{"realEstate", b.RealEstate},
		{"otherAssets", b.OtherAssets},
	} {
		if err := sleeveCheck.sleeve.Validate(); err != nil {
			return contractjson.At(sleeveCheck.field, err)
		}
	}
	if b.Accounts == nil {
		return contractjson.At("accounts", errors.New("accounts must be non-nil"))
	}
	if b.MissingValuationRefs == nil {
		return contractjson.At("missingValuationRefs", errors.New("missingValuationRefs must be non-nil"))
	}
	wantComplete := len(b.MissingValuationRefs) == 0 && len(b.Accounts) > 0
	if b.Complete != wantComplete {
		return contractjson.At("complete", fmt.Errorf("complete must be %t for %d accounts and %d missing valuation refs", wantComplete, len(b.Accounts), len(b.MissingValuationRefs)))
	}
	nwVal, nwKnown := b.NetWorth.Value()
	if b.Complete && (!nwKnown || nwVal.Cents() != b.KnownNetWorth.Cents()) {
		return contractjson.At("netWorth", errors.New("complete balance sheet must carry known netWorth equal to knownNetWorth"))
	}
	if !b.Complete && nwKnown {
		return contractjson.At("netWorth", errors.New("incomplete balance sheet must carry unknown netWorth"))
	}
	return nil
}

// MonthlyCloseGateResult reports the outcome of one canonical MonthlyClose
// readiness checklist gate.
type MonthlyCloseGateResult struct {
	Code     string   `json:"code"`
	Blocking bool     `json:"blocking"`
	Status   string   `json:"status"`
	Message  string   `json:"message"`
	Details  []string `json:"details,omitempty"`
}

// UnmarshalJSON strictly decodes a MonthlyCloseGateResult JSON object.
func (g *MonthlyCloseGateResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Code     string          `json:"code"`
		Blocking bool            `json:"blocking"`
		Status   string          `json:"status"`
		Message  string          `json:"message"`
		Details  json.RawMessage `json:"details,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	details, err := decodeStrictStringSlice(wire.Details)
	if err != nil {
		return contractjson.At("details", err)
	}
	if !IsValidMonthlyCloseGateCode(wire.Code) {
		return contractjson.At("code", errors.New("code must be a canonical monthly close gate code"))
	}
	if !IsValidMonthlyCloseGateStatus(wire.Status) {
		return contractjson.At("status", errors.New("status must be pass, fail, warn, or not_applicable"))
	}
	if strings.TrimSpace(wire.Message) == "" {
		return contractjson.At("message", errors.New("message must be nonblank"))
	}
	*g = MonthlyCloseGateResult{
		Code:     wire.Code,
		Blocking: wire.Blocking,
		Status:   wire.Status,
		Message:  wire.Message,
		Details:  details,
	}
	return nil
}

// MonthlyCloseSweepSummary captures the key month-end sweep review findings
// embedded inside MonthlyCloseStatusResult and persisted MonthlyClose records.
type MonthlyCloseSweepSummary struct {
	Readiness            string   `json:"readiness"`
	QuoteDate            string   `json:"quoteDate"`
	ThroughDate          string   `json:"throughDate"`
	DestinationAccountID string   `json:"destinationAccountId,omitempty"`
	ReserveFloor         USD      `json:"reserveFloor"`
	ShareBps             int      `json:"shareBps"`
	Surplus              Balance  `json:"surplus"`
	ProposedTransfer     Balance  `json:"proposedTransfer"`
	LimitingConstraint   string   `json:"limitingConstraint,omitempty"`
	MissingInputs        []string `json:"missingInputs"`
}

// UnmarshalJSON strictly decodes a MonthlyCloseSweepSummary JSON object.
func (s *MonthlyCloseSweepSummary) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Readiness            string          `json:"readiness"`
		QuoteDate            string          `json:"quoteDate"`
		ThroughDate          string          `json:"throughDate"`
		DestinationAccountID string          `json:"destinationAccountId,omitempty"`
		ReserveFloor         USD             `json:"reserveFloor"`
		ShareBps             int             `json:"shareBps"`
		Surplus              Balance         `json:"surplus"`
		ProposedTransfer     Balance         `json:"proposedTransfer"`
		LimitingConstraint   string          `json:"limitingConstraint,omitempty"`
		MissingInputs        json.RawMessage `json:"missingInputs"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	missingInputs, err := decodeStrictStringSlice(wire.MissingInputs)
	if err != nil {
		return contractjson.At("missingInputs", err)
	}
	if err := validateInsurancePolicyCivilDate("quoteDate", wire.QuoteDate); err != nil {
		return contractjson.At("quoteDate", err)
	}
	if err := validateInsurancePolicyCivilDate("throughDate", wire.ThroughDate); err != nil {
		return contractjson.At("throughDate", err)
	}
	if wire.ReserveFloor.Cents() < 0 {
		return contractjson.At("reserveFloor", errors.New("reserveFloor must be nonnegative"))
	}
	if wire.ShareBps < MinMonthlyCloseSweepShareBps || wire.ShareBps > MaxMonthlyCloseSweepShareBps {
		return contractjson.At("shareBps", fmt.Errorf("shareBps must be between %d and %d", MinMonthlyCloseSweepShareBps, MaxMonthlyCloseSweepShareBps))
	}
	*s = MonthlyCloseSweepSummary{
		Readiness:            wire.Readiness,
		QuoteDate:            wire.QuoteDate,
		ThroughDate:          wire.ThroughDate,
		DestinationAccountID: wire.DestinationAccountID,
		ReserveFloor:         wire.ReserveFloor,
		ShareBps:             wire.ShareBps,
		Surplus:              wire.Surplus,
		ProposedTransfer:     wire.ProposedTransfer,
		LimitingConstraint:   wire.LimitingConstraint,
		MissingInputs:        missingInputs,
	}
	return nil
}

// MonthlyCloseMandateSummary captures the HouseholdMandate compliance snapshot
// embedded inside MonthlyCloseStatusResult and persisted MonthlyClose records.
type MonthlyCloseMandateSummary struct {
	AsOf            string                   `json:"asOf"`
	MandateRevision Revision                 `json:"mandateRevision"`
	OverallStatus   string                   `json:"overallStatus"`
	Complete        bool                     `json:"complete"`
	Summary         MandateComplianceSummary `json:"summary"`
}

// UnmarshalJSON strictly decodes a MonthlyCloseMandateSummary JSON object.
func (s *MonthlyCloseMandateSummary) UnmarshalJSON(raw []byte) error {
	type wire MonthlyCloseMandateSummary
	if err := contractjson.Object(raw, (*wire)(s)); err != nil {
		return err
	}
	if err := validateInsurancePolicyCivilDate("asOf", s.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	if !IsValidMandateStatus(s.OverallStatus) {
		return contractjson.At("overallStatus", errors.New("overallStatus must be pass, warn, breach, incomplete, or not_applicable"))
	}
	return nil
}

// MonthlyCloseReviewSummary captures the optional dated scenario review
// embedded inside MonthlyCloseStatusResult and persisted MonthlyClose records.
type MonthlyCloseReviewSummary struct {
	Scenario       string   `json:"scenario"`
	AsOf           string   `json:"asOf"`
	CashSource     string   `json:"cashSource"`
	EngineVersion  string   `json:"engineVersion"`
	NetWorth       USD      `json:"netWorth"`
	LiquidNetWorth USD      `json:"liquidNetWorth"`
	Cash           USD      `json:"cash"`
	Stocks         USD      `json:"stocks"`
	Warnings       []string `json:"warnings"`
}

// UnmarshalJSON strictly decodes a MonthlyCloseReviewSummary JSON object.
func (s *MonthlyCloseReviewSummary) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Scenario       string          `json:"scenario"`
		AsOf           string          `json:"asOf"`
		CashSource     string          `json:"cashSource"`
		EngineVersion  string          `json:"engineVersion"`
		NetWorth       USD             `json:"netWorth"`
		LiquidNetWorth USD             `json:"liquidNetWorth"`
		Cash           USD             `json:"cash"`
		Stocks         USD             `json:"stocks"`
		Warnings       json.RawMessage `json:"warnings"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	warnings, err := decodeStrictStringSlice(wire.Warnings)
	if err != nil {
		return contractjson.At("warnings", err)
	}
	if err := validateInsurancePolicyCivilDate("asOf", wire.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	*s = MonthlyCloseReviewSummary{
		Scenario:       wire.Scenario,
		AsOf:           wire.AsOf,
		CashSource:     wire.CashSource,
		EngineVersion:  wire.EngineVersion,
		NetWorth:       wire.NetWorth,
		LiquidNetWorth: wire.LiquidNetWorth,
		Cash:           wire.Cash,
		Stocks:         wire.Stocks,
		Warnings:       warnings,
	}
	return nil
}

// MonthlyCloseCompletenessSummary captures the compact whole-household
// financial completeness snapshot embedded inside MonthlyCloseStatusResult
// and persisted MonthlyClose records when opted in via includeCompleteness
// or requireFinancialCompleteness.
type MonthlyCloseCompletenessSummary struct {
	Period              DateRange         `json:"period"`
	AsOf                string            `json:"asOf"`
	Status              string            `json:"status"`
	CloseReady          bool              `json:"closeReady"`
	StrictReconciled    bool              `json:"strictReconciled"`
	OpenBlockingCount   int               `json:"openBlockingCount"`
	AuthorizedCount     int               `json:"authorizedCount"`
	PendingSettlements  int               `json:"pendingSettlements"`
	MissingCoverageRefs []SourceTargetRef `json:"missingCoverageRefs"`
}

// UnmarshalJSON strictly decodes a MonthlyCloseCompletenessSummary JSON object.
func (s *MonthlyCloseCompletenessSummary) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Period              DateRange       `json:"period"`
		AsOf                string          `json:"asOf"`
		Status              string          `json:"status"`
		CloseReady          bool            `json:"closeReady"`
		StrictReconciled    bool            `json:"strictReconciled"`
		OpenBlockingCount   int             `json:"openBlockingCount"`
		AuthorizedCount     int             `json:"authorizedCount"`
		PendingSettlements  int             `json:"pendingSettlements"`
		MissingCoverageRefs json.RawMessage `json:"missingCoverageRefs"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	missingRefs, err := decodeStrictSlice[SourceTargetRef](wire.MissingCoverageRefs)
	if err != nil {
		return contractjson.At("missingCoverageRefs", err)
	}
	decoded := MonthlyCloseCompletenessSummary{
		Period:              wire.Period,
		AsOf:                wire.AsOf,
		Status:              wire.Status,
		CloseReady:          wire.CloseReady,
		StrictReconciled:    wire.StrictReconciled,
		OpenBlockingCount:   wire.OpenBlockingCount,
		AuthorizedCount:     wire.AuthorizedCount,
		PendingSettlements:  wire.PendingSettlements,
		MissingCoverageRefs: missingRefs,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*s = decoded
	return nil
}

// Validate verifies structural invariants on MonthlyCloseCompletenessSummary.
func (s MonthlyCloseCompletenessSummary) Validate() error {
	if err := s.Period.Validate(); err != nil {
		return contractjson.At("period", err)
	}
	if err := validateInsurancePolicyCivilDate("asOf", s.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	if !IsValidCompletenessStatus(s.Status) {
		return contractjson.At("status", errors.New("status must be a canonical completeness status"))
	}
	wantCloseReady := IsCompletenessStatusCloseReady(s.Status)
	if s.CloseReady != wantCloseReady {
		return contractjson.At("closeReady", fmt.Errorf("closeReady must be %t when status is %q", wantCloseReady, s.Status))
	}
	wantStrict := s.Status == CompletenessStatusCompleteReconciled
	if s.StrictReconciled != wantStrict {
		return contractjson.At("strictReconciled", fmt.Errorf("strictReconciled must be %t when status is %q", wantStrict, s.Status))
	}
	if s.OpenBlockingCount < 0 {
		return contractjson.At("openBlockingCount", errors.New("openBlockingCount must be nonnegative"))
	}
	if s.AuthorizedCount < 0 {
		return contractjson.At("authorizedCount", errors.New("authorizedCount must be nonnegative"))
	}
	if s.PendingSettlements < 0 {
		return contractjson.At("pendingSettlements", errors.New("pendingSettlements must be nonnegative"))
	}
	if s.MissingCoverageRefs == nil {
		return contractjson.At("missingCoverageRefs", errors.New("missingCoverageRefs must be non-nil"))
	}
	for i, ref := range s.MissingCoverageRefs {
		if _, err := ParseSourceTargetRef(string(ref)); err != nil {
			return contractjson.At("missingCoverageRefs", contractjson.At(strconv.Itoa(i), err))
		}
	}
	return nil
}

func cloneMonthlyCloseCompletenessSummary(s *MonthlyCloseCompletenessSummary) *MonthlyCloseCompletenessSummary {
	if s == nil {
		return nil
	}
	cp := *s
	cp.MissingCoverageRefs = slices.Clone(s.MissingCoverageRefs)
	if cp.MissingCoverageRefs == nil {
		cp.MissingCoverageRefs = []SourceTargetRef{}
	}
	return &cp
}

// MonthlyCloseSLOSummary reports deterministic close-calendar eligibility,
// target, escalation dates, and closed 6-state SLO status derived from the
// active ClosePolicy and resolved evaluation date (ADR-0007 INV-0007-05).
type MonthlyCloseSLOSummary struct {
	PolicyRevision       Revision `json:"policyRevision"`
	ReportingTimezone    string   `json:"reportingTimezone"`
	EarliestEligibleDate string   `json:"earliestEligibleDate"`
	TargetCloseDate      string   `json:"targetCloseDate"`
	EscalationDate       string   `json:"escalationDate"`
	SLOStatus            string   `json:"sloStatus"`
	EligibleToClose      bool     `json:"eligibleToClose"`
	ClosedAsOf           string   `json:"closedAsOf,omitempty"`
}

// UnmarshalJSON strictly decodes a MonthlyCloseSLOSummary JSON object.
func (s *MonthlyCloseSLOSummary) UnmarshalJSON(raw []byte) error {
	var wire struct {
		PolicyRevision       Revision `json:"policyRevision"`
		ReportingTimezone    string   `json:"reportingTimezone"`
		EarliestEligibleDate string   `json:"earliestEligibleDate"`
		TargetCloseDate      string   `json:"targetCloseDate"`
		EscalationDate       string   `json:"escalationDate"`
		SLOStatus            string   `json:"sloStatus"`
		EligibleToClose      bool     `json:"eligibleToClose"`
		ClosedAsOf           *string  `json:"closedAsOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	closedAsOf, err := decodeOtherAssetOptionalString("closedAsOf", wire.ClosedAsOf)
	if err != nil {
		return err
	}
	decoded := MonthlyCloseSLOSummary{
		PolicyRevision:       wire.PolicyRevision,
		ReportingTimezone:    wire.ReportingTimezone,
		EarliestEligibleDate: wire.EarliestEligibleDate,
		TargetCloseDate:      wire.TargetCloseDate,
		EscalationDate:       wire.EscalationDate,
		SLOStatus:            wire.SLOStatus,
		EligibleToClose:      wire.EligibleToClose,
		ClosedAsOf:           closedAsOf,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*s = decoded
	return nil
}

// Validate verifies structural invariants on MonthlyCloseSLOSummary.
func (s MonthlyCloseSLOSummary) Validate() error {
	if _, err := storage.ParseCanonicalRevision(s.PolicyRevision.String()); err != nil {
		return contractjson.At("policyRevision", err)
	}
	if _, err := LoadClosePolicyLocation(s.ReportingTimezone); err != nil {
		return contractjson.At("reportingTimezone", err)
	}
	if err := validateInsurancePolicyCivilDate("earliestEligibleDate", s.EarliestEligibleDate); err != nil {
		return contractjson.At("earliestEligibleDate", err)
	}
	if err := validateInsurancePolicyCivilDate("targetCloseDate", s.TargetCloseDate); err != nil {
		return contractjson.At("targetCloseDate", err)
	}
	if s.TargetCloseDate < s.EarliestEligibleDate {
		return contractjson.At("targetCloseDate", errors.New("targetCloseDate must be on or after earliestEligibleDate"))
	}
	if err := validateInsurancePolicyCivilDate("escalationDate", s.EscalationDate); err != nil {
		return contractjson.At("escalationDate", err)
	}
	if s.EscalationDate < s.TargetCloseDate {
		return contractjson.At("escalationDate", errors.New("escalationDate must be on or after targetCloseDate"))
	}
	if !IsValidMonthlyCloseSLOStatus(s.SLOStatus) {
		return contractjson.At("sloStatus", errors.New("sloStatus must be not_yet_eligible, on_track, past_target, escalated, met, or met_late"))
	}
	wantEligible := s.SLOStatus != MonthlyCloseSLOStatusNotYetEligible
	if s.EligibleToClose != wantEligible {
		return contractjson.At("eligibleToClose", fmt.Errorf("eligibleToClose must be %t when sloStatus is %q", wantEligible, s.SLOStatus))
	}
	isMet := s.SLOStatus == MonthlyCloseSLOStatusMet || s.SLOStatus == MonthlyCloseSLOStatusMetLate
	if isMet {
		if err := validateInsurancePolicyCivilDate("closedAsOf", s.ClosedAsOf); err != nil {
			return contractjson.At("closedAsOf", err)
		}
	} else if s.ClosedAsOf != "" {
		return contractjson.At("closedAsOf", errors.New("closedAsOf must be omitted unless sloStatus is met or met_late"))
	}
	return nil
}

func cloneMonthlyCloseSLOSummary(s *MonthlyCloseSLOSummary) *MonthlyCloseSLOSummary {
	if s == nil {
		return nil
	}
	cp := *s
	return &cp
}

// MonthlyClose is the immutable v1 domain payload persisted inside a C0
// VersionedEnvelope[MonthlyClose] under v1/monthlyclose and v1/monthlycloserev
// keyed by canonical Month ("YYYY-MM").
type MonthlyClose struct {
	Month               string                           `json:"month"`
	MonthStart          string                           `json:"monthStart"`
	MonthEnd            string                           `json:"monthEnd"`
	ClosedAsOf          string                           `json:"closedAsOf"`
	SnapshotDigest      string                           `json:"snapshotDigest"`
	DomainDigests       map[string]string                `json:"domainDigests"`
	Gates               []MonthlyCloseGateResult         `json:"gates"`
	BalanceSheet        MonthlyCloseBalanceSheet         `json:"balanceSheet"`
	SweepSummary        *MonthlyCloseSweepSummary        `json:"sweepSummary,omitempty"`
	MandateSummary      *MonthlyCloseMandateSummary      `json:"mandateSummary,omitempty"`
	ReviewSummary       *MonthlyCloseReviewSummary       `json:"reviewSummary,omitempty"`
	CompletenessSummary *MonthlyCloseCompletenessSummary `json:"completenessSummary,omitempty"`
	Restatement         *MonthlyCloseRestatementMeta     `json:"restatement,omitempty"`
	Notes               string                           `json:"notes,omitempty"`
}

// UnmarshalJSON strictly decodes a MonthlyClose JSON object, rejecting unknown
// fields, duplicate keys, null values/elements, and invalid invariants with
// RFC 6901 JSON Pointer errors.
func (m *MonthlyClose) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Month               string                           `json:"month"`
		MonthStart          string                           `json:"monthStart"`
		MonthEnd            string                           `json:"monthEnd"`
		ClosedAsOf          string                           `json:"closedAsOf"`
		SnapshotDigest      string                           `json:"snapshotDigest"`
		DomainDigests       json.RawMessage                  `json:"domainDigests"`
		Gates               json.RawMessage                  `json:"gates"`
		BalanceSheet        MonthlyCloseBalanceSheet         `json:"balanceSheet"`
		SweepSummary        *MonthlyCloseSweepSummary        `json:"sweepSummary,omitempty"`
		MandateSummary      *MonthlyCloseMandateSummary      `json:"mandateSummary,omitempty"`
		ReviewSummary       *MonthlyCloseReviewSummary       `json:"reviewSummary,omitempty"`
		CompletenessSummary *MonthlyCloseCompletenessSummary `json:"completenessSummary,omitempty"`
		Restatement         *MonthlyCloseRestatementMeta     `json:"restatement,omitempty"`
		Notes               string                           `json:"notes,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	domainDigests, err := decodeStrictMap[string](wire.DomainDigests)
	if err != nil {
		return contractjson.At("domainDigests", err)
	}
	gates, err := decodeStrictSlice[MonthlyCloseGateResult](wire.Gates)
	if err != nil {
		return contractjson.At("gates", err)
	}
	decoded := MonthlyClose{
		Month:               wire.Month,
		MonthStart:          wire.MonthStart,
		MonthEnd:            wire.MonthEnd,
		ClosedAsOf:          wire.ClosedAsOf,
		SnapshotDigest:      wire.SnapshotDigest,
		DomainDigests:       domainDigests,
		Gates:               gates,
		BalanceSheet:        wire.BalanceSheet,
		SweepSummary:        wire.SweepSummary,
		MandateSummary:      wire.MandateSummary,
		ReviewSummary:       wire.ReviewSummary,
		CompletenessSummary: wire.CompletenessSummary,
		Restatement:         wire.Restatement,
		Notes:               wire.Notes,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*m = canon
	return nil
}

// Validate checks all MonthlyClose payload invariants without mutating m.
func (m MonthlyClose) Validate() error {
	_, err := m.Canonical()
	return err
}

// Canonical validates m and returns a cloned canonical copy with trimmed notes.
func (m MonthlyClose) Canonical() (MonthlyClose, error) {
	wantStart, wantEnd, err := monthlyCloseMonthBounds(m.Month)
	if err != nil {
		return MonthlyClose{}, err
	}
	if m.MonthStart != wantStart {
		return MonthlyClose{}, contractjson.At("monthStart", fmt.Errorf("monthStart must be %s for month %s", wantStart, m.Month))
	}
	if m.MonthEnd != wantEnd {
		return MonthlyClose{}, contractjson.At("monthEnd", fmt.Errorf("monthEnd must be %s for month %s", wantEnd, m.Month))
	}
	if err := validateInsurancePolicyCivilDate("closedAsOf", m.ClosedAsOf); err != nil {
		return MonthlyClose{}, contractjson.At("closedAsOf", err)
	}
	if m.ClosedAsOf < m.MonthEnd {
		return MonthlyClose{}, contractjson.At("closedAsOf", fmt.Errorf("closedAsOf %s cannot precede monthEnd %s", m.ClosedAsOf, m.MonthEnd))
	}
	if !isLowerHex64(m.SnapshotDigest) {
		return MonthlyClose{}, contractjson.At("snapshotDigest", errors.New("snapshotDigest must be a 64-character lowercase hexadecimal SHA-256 digest"))
	}
	if len(m.DomainDigests) == 0 {
		return MonthlyClose{}, contractjson.At("domainDigests", errors.New("domainDigests must be non-empty"))
	}
	digestKeys := make([]string, 0, len(m.DomainDigests))
	for k := range m.DomainDigests {
		digestKeys = append(digestKeys, k)
	}
	slices.Sort(digestKeys)
	for _, k := range digestKeys {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(k) != k {
			return MonthlyClose{}, contractjson.At("domainDigests", contractjson.At(k, errors.New("domain key must be nonblank without surrounding whitespace")))
		}
		if !isLowerHex64(m.DomainDigests[k]) {
			return MonthlyClose{}, contractjson.At("domainDigests", contractjson.At(k, errors.New("domain digest must be a 64-character lowercase hexadecimal SHA-256 digest")))
		}
	}
	if err := validateMonthlyCloseGates(m.Gates); err != nil {
		return MonthlyClose{}, err
	}
	if err := m.BalanceSheet.Validate(); err != nil {
		return MonthlyClose{}, contractjson.At("balanceSheet", err)
	}
	if m.BalanceSheet.AsOf != m.MonthEnd {
		return MonthlyClose{}, contractjson.At("balanceSheet", contractjson.At("asOf", fmt.Errorf("balanceSheet.asOf must match monthEnd %s", m.MonthEnd)))
	}
	if m.CompletenessSummary != nil {
		if err := m.CompletenessSummary.Validate(); err != nil {
			return MonthlyClose{}, contractjson.At("completenessSummary", err)
		}
	}
	var restatement *MonthlyCloseRestatementMeta
	if m.Restatement != nil {
		canonRest, err := m.Restatement.CanonicalForMonth(m.Month)
		if err != nil {
			return MonthlyClose{}, contractjson.At("restatement", err)
		}
		restatement = &canonRest
	}
	notes, err := normalizeMonthlyCloseNotes(m.Notes)
	if err != nil {
		return MonthlyClose{}, err
	}

	out := m
	out.DomainDigests = maps.Clone(m.DomainDigests)
	out.Gates = slices.Clone(m.Gates)
	out.CompletenessSummary = cloneMonthlyCloseCompletenessSummary(m.CompletenessSummary)
	out.Restatement = restatement
	out.Notes = notes
	return out, nil
}

// MonthlyCloseStatusRequest configures a read-only single-snapshot MonthlyClose
// readiness evaluation as of AsOf or mutually exclusive RFC 3339 AsOfInstant
// (resolved via ClosePolicy.ReportingTimezone, defaulting to UTC; scoped
// callers omitting both default to the host-bound authEvalDate).
type MonthlyCloseStatusRequest struct {
	Month                        string                `json:"month"`
	AsOf                         string                `json:"asOf,omitempty"`
	AsOfInstant                  string                `json:"asOfInstant,omitempty"`
	ApplyClosePolicy             bool                  `json:"applyClosePolicy,omitempty"`
	QuoteMaxAgeDays              *int                  `json:"quoteMaxAgeDays,omitempty"`
	Scenario                     string                `json:"scenario,omitempty"`
	RealEstateMarketValues       map[string]USD        `json:"realEstateMarketValues,omitempty"`
	SweepThroughDate             string                `json:"sweepThroughDate,omitempty"`
	SweepAccountID               string                `json:"sweepAccountId,omitempty"`
	SweepReserveFloor            *USD                  `json:"sweepReserveFloor,omitempty"`
	SweepShareBps                *int                  `json:"sweepShareBps,omitempty"`
	SweepFundingSource           *SurplusFundingSource `json:"sweepFundingSource,omitempty"`
	SymbolPrices                 map[string]UnitPrice  `json:"symbolPrices,omitempty"`
	EmployerSymbols              []string              `json:"employerSymbols,omitempty"`
	ExcludeDiversifiedSymbols    []string              `json:"excludeDiversifiedSymbols,omitempty"`
	IncludeCompleteness          bool                  `json:"includeCompleteness,omitempty"`
	RequireFinancialCompleteness bool                  `json:"requireFinancialCompleteness,omitempty"`
	AllowAuthorizedExceptions    *bool                 `json:"allowAuthorizedExceptions,omitempty"`
	CompletenessExcludedTargets  []SourceTargetRef     `json:"completenessExcludedTargets,omitempty"`
	CompletenessExcludedDomains  []string              `json:"completenessExcludedDomains,omitempty"`
}

// UnmarshalJSON strictly decodes a MonthlyCloseStatusRequest JSON object,
// rejecting unknown fields, duplicate keys (including within maps), missing
// required fields, nulls (including null slice elements), explicit blank
// optional identifiers/dates, and out-of-range values with RFC 6901 pointers.
func (r *MonthlyCloseStatusRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Month                        string                `json:"month"`
		AsOf                         *string               `json:"asOf,omitempty"`
		AsOfInstant                  *string               `json:"asOfInstant,omitempty"`
		ApplyClosePolicy             bool                  `json:"applyClosePolicy,omitempty"`
		QuoteMaxAgeDays              *int                  `json:"quoteMaxAgeDays,omitempty"`
		Scenario                     *string               `json:"scenario,omitempty"`
		RealEstateMarketValues       json.RawMessage       `json:"realEstateMarketValues,omitempty"`
		SweepThroughDate             *string               `json:"sweepThroughDate,omitempty"`
		SweepAccountID               *string               `json:"sweepAccountId,omitempty"`
		SweepReserveFloor            *USD                  `json:"sweepReserveFloor,omitempty"`
		SweepShareBps                *int                  `json:"sweepShareBps,omitempty"`
		SweepFundingSource           *SurplusFundingSource `json:"sweepFundingSource,omitempty"`
		SymbolPrices                 json.RawMessage       `json:"symbolPrices,omitempty"`
		EmployerSymbols              json.RawMessage       `json:"employerSymbols,omitempty"`
		ExcludeDiversifiedSymbols    json.RawMessage       `json:"excludeDiversifiedSymbols,omitempty"`
		IncludeCompleteness          bool                  `json:"includeCompleteness,omitempty"`
		RequireFinancialCompleteness bool                  `json:"requireFinancialCompleteness,omitempty"`
		AllowAuthorizedExceptions    *bool                 `json:"allowAuthorizedExceptions,omitempty"`
		CompletenessExcludedTargets  json.RawMessage       `json:"completenessExcludedTargets,omitempty"`
		CompletenessExcludedDomains  json.RawMessage       `json:"completenessExcludedDomains,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}

	asOf, err := decodeOtherAssetOptionalString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	asOfInstant, err := decodeOtherAssetOptionalString("asOfInstant", wire.AsOfInstant)
	if err != nil {
		return err
	}
	scenario, err := decodeOtherAssetOptionalString("scenario", wire.Scenario)
	if err != nil {
		return err
	}
	sweepThroughDate, err := decodeOtherAssetOptionalString("sweepThroughDate", wire.SweepThroughDate)
	if err != nil {
		return err
	}
	sweepAccountID, err := decodeOtherAssetOptionalString("sweepAccountId", wire.SweepAccountID)
	if err != nil {
		return err
	}
	realEstateMarketValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	symbolPrices, err := decodeStrictMap[UnitPrice](wire.SymbolPrices)
	if err != nil {
		return contractjson.At("symbolPrices", err)
	}
	employerSymbols, err := decodeStrictStringSlice(wire.EmployerSymbols)
	if err != nil {
		return contractjson.At("employerSymbols", err)
	}
	excludeDiversifiedSymbols, err := decodeStrictStringSlice(wire.ExcludeDiversifiedSymbols)
	if err != nil {
		return contractjson.At("excludeDiversifiedSymbols", err)
	}
	completenessExcludedTargets, err := decodeStrictSlice[SourceTargetRef](wire.CompletenessExcludedTargets)
	if err != nil {
		return contractjson.At("completenessExcludedTargets", err)
	}
	completenessExcludedDomains, err := decodeStrictStringSlice(wire.CompletenessExcludedDomains)
	if err != nil {
		return contractjson.At("completenessExcludedDomains", err)
	}

	decoded := MonthlyCloseStatusRequest{
		Month:                        wire.Month,
		AsOf:                         asOf,
		AsOfInstant:                  asOfInstant,
		ApplyClosePolicy:             wire.ApplyClosePolicy,
		QuoteMaxAgeDays:              wire.QuoteMaxAgeDays,
		Scenario:                     scenario,
		RealEstateMarketValues:       realEstateMarketValues,
		SweepThroughDate:             sweepThroughDate,
		SweepAccountID:               sweepAccountID,
		SweepReserveFloor:            wire.SweepReserveFloor,
		SweepShareBps:                wire.SweepShareBps,
		SweepFundingSource:           wire.SweepFundingSource,
		SymbolPrices:                 symbolPrices,
		EmployerSymbols:              employerSymbols,
		ExcludeDiversifiedSymbols:    excludeDiversifiedSymbols,
		IncludeCompleteness:          wire.IncludeCompleteness,
		RequireFinancialCompleteness: wire.RequireFinancialCompleteness,
		AllowAuthorizedExceptions:    wire.AllowAuthorizedExceptions,
		CompletenessExcludedTargets:  completenessExcludedTargets,
		CompletenessExcludedDomains:  completenessExcludedDomains,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks all MonthlyCloseStatusRequest invariants without mutating r.
func (r MonthlyCloseStatusRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a cloned copy with normalized symbols,
// maps, and pointers.
func (r MonthlyCloseStatusRequest) Canonical() (MonthlyCloseStatusRequest, error) {
	if _, _, err := monthlyCloseMonthBounds(r.Month); err != nil {
		return MonthlyCloseStatusRequest{}, err
	}
	if r.AsOf != "" && r.AsOfInstant != "" {
		return MonthlyCloseStatusRequest{}, contractjson.At("asOfInstant", errors.New("asOf and asOfInstant are mutually exclusive; supply at most one"))
	}
	if r.AsOf != "" {
		if err := validateInsurancePolicyCivilDate("asOf", r.AsOf); err != nil {
			return MonthlyCloseStatusRequest{}, contractjson.At("asOf", err)
		}
	}
	if r.AsOfInstant != "" {
		if err := ValidateNoSecretMaterial("", r.AsOfInstant); err != nil {
			return MonthlyCloseStatusRequest{}, contractjson.At("asOfInstant", err)
		}
		if _, err := storage.ValidateRecordedAt(r.AsOfInstant); err != nil {
			return MonthlyCloseStatusRequest{}, contractjson.At("asOfInstant", errors.New("asOfInstant must be a valid RFC 3339 timestamp with explicit timezone offset"))
		}
	}
	if err := validateOptionalIntRange("quoteMaxAgeDays", r.QuoteMaxAgeDays, MinMonthlyCloseQuoteMaxAgeDays, MaxMonthlyCloseQuoteMaxAgeDays); err != nil {
		return MonthlyCloseStatusRequest{}, err
	}
	if r.Scenario != "" {
		if err := validScenarioID(r.Scenario); err != nil {
			return MonthlyCloseStatusRequest{}, contractjson.At("scenario", err)
		}
	}
	realEstateValues, err := validateRiskSlugUSDMap("realEstateMarketValues", r.RealEstateMarketValues)
	if err != nil {
		return MonthlyCloseStatusRequest{}, err
	}
	if r.SweepThroughDate != "" {
		if err := validateInsurancePolicyCivilDate("sweepThroughDate", r.SweepThroughDate); err != nil {
			return MonthlyCloseStatusRequest{}, contractjson.At("sweepThroughDate", err)
		}
	}
	if r.SweepAccountID != "" && !inventoryLabel(r.SweepAccountID) {
		return MonthlyCloseStatusRequest{}, contractjson.At("sweepAccountId", errors.New("sweepAccountId must be a nonempty account ID without surrounding whitespace or control characters"))
	}
	if r.SweepReserveFloor != nil && r.SweepReserveFloor.Cents() < 0 {
		return MonthlyCloseStatusRequest{}, contractjson.At("sweepReserveFloor", errors.New("sweepReserveFloor must be greater than or equal to $0.00"))
	}
	if err := validateOptionalIntRange("sweepShareBps", r.SweepShareBps, MinMonthlyCloseSweepShareBps, MaxMonthlyCloseSweepShareBps); err != nil {
		return MonthlyCloseStatusRequest{}, err
	}
	symbolPrices, err := validateRiskSymbolPrices(r.SymbolPrices)
	if err != nil {
		return MonthlyCloseStatusRequest{}, err
	}
	employerSymbols, err := validateRiskSymbolList("employerSymbols", r.EmployerSymbols)
	if err != nil {
		return MonthlyCloseStatusRequest{}, err
	}
	excludeDiversifiedSymbols, err := validateRiskSymbolList("excludeDiversifiedSymbols", r.ExcludeDiversifiedSymbols)
	if err != nil {
		return MonthlyCloseStatusRequest{}, err
	}
	completenessExcludedTargets, err := canonicalizeCompletenessTargetRefs("completenessExcludedTargets", r.CompletenessExcludedTargets)
	if err != nil {
		return MonthlyCloseStatusRequest{}, err
	}
	completenessExcludedDomains, err := canonicalizeCompletenessDomains("completenessExcludedDomains", r.CompletenessExcludedDomains)
	if err != nil {
		return MonthlyCloseStatusRequest{}, err
	}

	return MonthlyCloseStatusRequest{
		Month:                        r.Month,
		AsOf:                         r.AsOf,
		AsOfInstant:                  r.AsOfInstant,
		ApplyClosePolicy:             r.ApplyClosePolicy,
		QuoteMaxAgeDays:              cloneIntPtr(r.QuoteMaxAgeDays),
		Scenario:                     r.Scenario,
		RealEstateMarketValues:       realEstateValues,
		SweepThroughDate:             r.SweepThroughDate,
		SweepAccountID:               r.SweepAccountID,
		SweepReserveFloor:            cloneUSDPtr(r.SweepReserveFloor),
		SweepShareBps:                cloneIntPtr(r.SweepShareBps),
		SweepFundingSource:           cloneSurplusFundingSource(r.SweepFundingSource),
		SymbolPrices:                 symbolPrices,
		EmployerSymbols:              employerSymbols,
		ExcludeDiversifiedSymbols:    excludeDiversifiedSymbols,
		IncludeCompleteness:          r.IncludeCompleteness,
		RequireFinancialCompleteness: r.RequireFinancialCompleteness,
		AllowAuthorizedExceptions:    cloneBoolPtr(r.AllowAuthorizedExceptions),
		CompletenessExcludedTargets:  completenessExcludedTargets,
		CompletenessExcludedDomains:  completenessExcludedDomains,
	}, nil
}

// EffectiveAllowAuthorizedExceptions returns AllowAuthorizedExceptions when
// supplied or true by default.
func (r MonthlyCloseStatusRequest) EffectiveAllowAuthorizedExceptions() bool {
	if r.AllowAuthorizedExceptions != nil {
		return *r.AllowAuthorizedExceptions
	}
	return true
}

// EffectiveQuoteMaxAgeDays returns QuoteMaxAgeDays when supplied or DefaultMonthlyCloseQuoteMaxAgeDays (7).
func (r MonthlyCloseStatusRequest) EffectiveQuoteMaxAgeDays() int {
	if r.QuoteMaxAgeDays != nil {
		return *r.QuoteMaxAgeDays
	}
	return DefaultMonthlyCloseQuoteMaxAgeDays
}

// EffectiveSweepShareBps returns SweepShareBps when supplied or DefaultMonthlyCloseSweepShareBps (10000).
func (r MonthlyCloseStatusRequest) EffectiveSweepShareBps() int {
	if r.SweepShareBps != nil {
		return *r.SweepShareBps
	}
	return DefaultMonthlyCloseSweepShareBps
}

// EffectiveSweepThroughDate returns SweepThroughDate when supplied or the last
// civil day of the month following Month.
func (r MonthlyCloseStatusRequest) EffectiveSweepThroughDate() (string, error) {
	if r.SweepThroughDate != "" {
		return r.SweepThroughDate, nil
	}
	return monthlyCloseNextMonthEnd(r.Month)
}

// CloseMonthRequest atomically verifies MonthlyClose readiness and writes an
// immutable revision-1 VersionedEnvelope[MonthlyClose] record.
type CloseMonthRequest struct {
	Month                        string                `json:"month"`
	AsOf                         string                `json:"asOf,omitempty"`
	AsOfInstant                  string                `json:"asOfInstant,omitempty"`
	ApplyClosePolicy             bool                  `json:"applyClosePolicy,omitempty"`
	Idempotent                   bool                  `json:"idempotent,omitempty"`
	StandingAuth                 *StandingAuthContext  `json:"standingAuth,omitempty"`
	QuoteMaxAgeDays              *int                  `json:"quoteMaxAgeDays,omitempty"`
	Scenario                     string                `json:"scenario,omitempty"`
	RealEstateMarketValues       map[string]USD        `json:"realEstateMarketValues,omitempty"`
	SweepThroughDate             string                `json:"sweepThroughDate,omitempty"`
	SweepAccountID               string                `json:"sweepAccountId,omitempty"`
	SweepReserveFloor            *USD                  `json:"sweepReserveFloor,omitempty"`
	SweepShareBps                *int                  `json:"sweepShareBps,omitempty"`
	SweepFundingSource           *SurplusFundingSource `json:"sweepFundingSource,omitempty"`
	SymbolPrices                 map[string]UnitPrice  `json:"symbolPrices,omitempty"`
	EmployerSymbols              []string              `json:"employerSymbols,omitempty"`
	ExcludeDiversifiedSymbols    []string              `json:"excludeDiversifiedSymbols,omitempty"`
	IncludeCompleteness          bool                  `json:"includeCompleteness,omitempty"`
	RequireFinancialCompleteness bool                  `json:"requireFinancialCompleteness,omitempty"`
	AllowAuthorizedExceptions    *bool                 `json:"allowAuthorizedExceptions,omitempty"`
	CompletenessExcludedTargets  []SourceTargetRef     `json:"completenessExcludedTargets,omitempty"`
	CompletenessExcludedDomains  []string              `json:"completenessExcludedDomains,omitempty"`
	Notes                        string                `json:"notes,omitempty"`
	ActorEntityID                string                `json:"actorEntityId,omitempty"`
	SourceDocID                  string                `json:"sourceDocId,omitempty"`
	ProposalID                   string                `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes a CloseMonthRequest JSON object, rejecting
// unknown fields, duplicate keys, missing required fields, nulls, invalid
// bounds/dates, oversized notes, and secret material with RFC 6901 pointers.
func (r *CloseMonthRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Month                        string                `json:"month"`
		AsOf                         *string               `json:"asOf,omitempty"`
		AsOfInstant                  *string               `json:"asOfInstant,omitempty"`
		ApplyClosePolicy             bool                  `json:"applyClosePolicy,omitempty"`
		Idempotent                   bool                  `json:"idempotent,omitempty"`
		StandingAuth                 json.RawMessage       `json:"standingAuth,omitempty"`
		QuoteMaxAgeDays              *int                  `json:"quoteMaxAgeDays,omitempty"`
		Scenario                     *string               `json:"scenario,omitempty"`
		RealEstateMarketValues       json.RawMessage       `json:"realEstateMarketValues,omitempty"`
		SweepThroughDate             *string               `json:"sweepThroughDate,omitempty"`
		SweepAccountID               *string               `json:"sweepAccountId,omitempty"`
		SweepReserveFloor            *USD                  `json:"sweepReserveFloor,omitempty"`
		SweepShareBps                *int                  `json:"sweepShareBps,omitempty"`
		SweepFundingSource           *SurplusFundingSource `json:"sweepFundingSource,omitempty"`
		SymbolPrices                 json.RawMessage       `json:"symbolPrices,omitempty"`
		EmployerSymbols              json.RawMessage       `json:"employerSymbols,omitempty"`
		ExcludeDiversifiedSymbols    json.RawMessage       `json:"excludeDiversifiedSymbols,omitempty"`
		IncludeCompleteness          bool                  `json:"includeCompleteness,omitempty"`
		RequireFinancialCompleteness bool                  `json:"requireFinancialCompleteness,omitempty"`
		AllowAuthorizedExceptions    *bool                 `json:"allowAuthorizedExceptions,omitempty"`
		CompletenessExcludedTargets  json.RawMessage       `json:"completenessExcludedTargets,omitempty"`
		CompletenessExcludedDomains  json.RawMessage       `json:"completenessExcludedDomains,omitempty"`
		Notes                        string                `json:"notes,omitempty"`
		ActorEntityID                *string               `json:"actorEntityId,omitempty"`
		SourceDocID                  *string               `json:"sourceDocId,omitempty"`
		ProposalID                   *string               `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}

	asOf, err := decodeOtherAssetOptionalString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	asOfInstant, err := decodeOtherAssetOptionalString("asOfInstant", wire.AsOfInstant)
	if err != nil {
		return err
	}
	standingAuth, err := decodeOptionalStandingAuthContext("standingAuth", wire.StandingAuth)
	if err != nil {
		return err
	}
	scenario, err := decodeOtherAssetOptionalString("scenario", wire.Scenario)
	if err != nil {
		return err
	}
	sweepThroughDate, err := decodeOtherAssetOptionalString("sweepThroughDate", wire.SweepThroughDate)
	if err != nil {
		return err
	}
	sweepAccountID, err := decodeOtherAssetOptionalString("sweepAccountId", wire.SweepAccountID)
	if err != nil {
		return err
	}
	actorEntityID, err := decodeOtherAssetOptionalString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOtherAssetOptionalString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	realEstateMarketValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	symbolPrices, err := decodeStrictMap[UnitPrice](wire.SymbolPrices)
	if err != nil {
		return contractjson.At("symbolPrices", err)
	}
	employerSymbols, err := decodeStrictStringSlice(wire.EmployerSymbols)
	if err != nil {
		return contractjson.At("employerSymbols", err)
	}
	excludeDiversifiedSymbols, err := decodeStrictStringSlice(wire.ExcludeDiversifiedSymbols)
	if err != nil {
		return contractjson.At("excludeDiversifiedSymbols", err)
	}
	completenessExcludedTargets, err := decodeStrictSlice[SourceTargetRef](wire.CompletenessExcludedTargets)
	if err != nil {
		return contractjson.At("completenessExcludedTargets", err)
	}
	completenessExcludedDomains, err := decodeStrictStringSlice(wire.CompletenessExcludedDomains)
	if err != nil {
		return contractjson.At("completenessExcludedDomains", err)
	}

	decoded := CloseMonthRequest{
		Month:                        wire.Month,
		AsOf:                         asOf,
		AsOfInstant:                  asOfInstant,
		ApplyClosePolicy:             wire.ApplyClosePolicy,
		Idempotent:                   wire.Idempotent,
		StandingAuth:                 standingAuth,
		QuoteMaxAgeDays:              wire.QuoteMaxAgeDays,
		Scenario:                     scenario,
		RealEstateMarketValues:       realEstateMarketValues,
		SweepThroughDate:             sweepThroughDate,
		SweepAccountID:               sweepAccountID,
		SweepReserveFloor:            wire.SweepReserveFloor,
		SweepShareBps:                wire.SweepShareBps,
		SweepFundingSource:           wire.SweepFundingSource,
		SymbolPrices:                 symbolPrices,
		EmployerSymbols:              employerSymbols,
		ExcludeDiversifiedSymbols:    excludeDiversifiedSymbols,
		IncludeCompleteness:          wire.IncludeCompleteness,
		RequireFinancialCompleteness: wire.RequireFinancialCompleteness,
		AllowAuthorizedExceptions:    wire.AllowAuthorizedExceptions,
		CompletenessExcludedTargets:  completenessExcludedTargets,
		CompletenessExcludedDomains:  completenessExcludedDomains,
		Notes:                        wire.Notes,
		ActorEntityID:                actorEntityID,
		SourceDocID:                  sourceDocID,
		ProposalID:                   proposalID,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// EffectiveApplyClosePolicy reports whether ClosePolicy rules apply to this
// CloseMonth request. It is false by default for raw C7 callers and defaults
// true whenever StandingAuth is supplied (ADR-0007 INV-0007-05).
func (r CloseMonthRequest) EffectiveApplyClosePolicy() bool {
	return r.ApplyClosePolicy || r.StandingAuth != nil
}

// EffectiveAllowAuthorizedExceptions returns AllowAuthorizedExceptions when
// supplied or true by default.
func (r CloseMonthRequest) EffectiveAllowAuthorizedExceptions() bool {
	if r.AllowAuthorizedExceptions != nil {
		return *r.AllowAuthorizedExceptions
	}
	return true
}

// StatusRequest projects the shared evaluation parameters onto a
// MonthlyCloseStatusRequest.
func (r CloseMonthRequest) StatusRequest() MonthlyCloseStatusRequest {
	return MonthlyCloseStatusRequest{
		Month:                        r.Month,
		AsOf:                         r.AsOf,
		AsOfInstant:                  r.AsOfInstant,
		ApplyClosePolicy:             r.EffectiveApplyClosePolicy(),
		QuoteMaxAgeDays:              cloneIntPtr(r.QuoteMaxAgeDays),
		Scenario:                     r.Scenario,
		RealEstateMarketValues:       maps.Clone(r.RealEstateMarketValues),
		SweepThroughDate:             r.SweepThroughDate,
		SweepAccountID:               r.SweepAccountID,
		SweepReserveFloor:            cloneUSDPtr(r.SweepReserveFloor),
		SweepShareBps:                cloneIntPtr(r.SweepShareBps),
		SweepFundingSource:           cloneSurplusFundingSource(r.SweepFundingSource),
		SymbolPrices:                 maps.Clone(r.SymbolPrices),
		EmployerSymbols:              slices.Clone(r.EmployerSymbols),
		ExcludeDiversifiedSymbols:    slices.Clone(r.ExcludeDiversifiedSymbols),
		IncludeCompleteness:          r.IncludeCompleteness,
		RequireFinancialCompleteness: r.RequireFinancialCompleteness,
		AllowAuthorizedExceptions:    cloneBoolPtr(r.AllowAuthorizedExceptions),
		CompletenessExcludedTargets:  slices.Clone(r.CompletenessExcludedTargets),
		CompletenessExcludedDomains:  slices.Clone(r.CompletenessExcludedDomains),
	}
}

// Validate checks all CloseMonthRequest invariants without mutating r.
func (r CloseMonthRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a cloned copy with trimmed notes and
// normalized status parameters.
func (r CloseMonthRequest) Canonical() (CloseMonthRequest, error) {
	statusReq, err := r.StatusRequest().Canonical()
	if err != nil {
		return CloseMonthRequest{}, err
	}
	var standingAuth *StandingAuthContext
	if r.StandingAuth != nil {
		canonSA, err := r.StandingAuth.Canonical()
		if err != nil {
			return CloseMonthRequest{}, contractjson.At("standingAuth", err)
		}
		standingAuth = &canonSA
	}
	notes, err := normalizeMonthlyCloseNotes(r.Notes)
	if err != nil {
		return CloseMonthRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return CloseMonthRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return CloseMonthRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
		return CloseMonthRequest{}, err
	}
	return CloseMonthRequest{
		Month:                        statusReq.Month,
		AsOf:                         statusReq.AsOf,
		AsOfInstant:                  statusReq.AsOfInstant,
		ApplyClosePolicy:             r.ApplyClosePolicy,
		Idempotent:                   r.Idempotent,
		StandingAuth:                 standingAuth,
		QuoteMaxAgeDays:              statusReq.QuoteMaxAgeDays,
		Scenario:                     statusReq.Scenario,
		RealEstateMarketValues:       statusReq.RealEstateMarketValues,
		SweepThroughDate:             statusReq.SweepThroughDate,
		SweepAccountID:               statusReq.SweepAccountID,
		SweepReserveFloor:            statusReq.SweepReserveFloor,
		SweepShareBps:                statusReq.SweepShareBps,
		SweepFundingSource:           statusReq.SweepFundingSource,
		SymbolPrices:                 statusReq.SymbolPrices,
		EmployerSymbols:              statusReq.EmployerSymbols,
		ExcludeDiversifiedSymbols:    statusReq.ExcludeDiversifiedSymbols,
		IncludeCompleteness:          statusReq.IncludeCompleteness,
		RequireFinancialCompleteness: statusReq.RequireFinancialCompleteness,
		AllowAuthorizedExceptions:    statusReq.AllowAuthorizedExceptions,
		CompletenessExcludedTargets:  statusReq.CompletenessExcludedTargets,
		CompletenessExcludedDomains:  statusReq.CompletenessExcludedDomains,
		Notes:                        notes,
		ActorEntityID:                r.ActorEntityID,
		SourceDocID:                  r.SourceDocID,
		ProposalID:                   r.ProposalID,
	}, nil
}

// MonthlyCloseStatusResult reports deterministic MonthlyClose readiness across
// all 4 states, the canonical 6-gate (or opt-in 7-gate) checklist, exact-cent
// balance sheet, optional sweep/mandate/review/completeness/SLO summaries,
// persisted close record, and post-close drift.
type MonthlyCloseStatusResult struct {
	Month                     string                           `json:"month"`
	MonthStart                string                           `json:"monthStart"`
	MonthEnd                  string                           `json:"monthEnd"`
	AsOf                      string                           `json:"asOf"`
	ResolvedAsOf              string                           `json:"resolvedAsOf,omitempty"`
	ResolvedReportingTimezone string                           `json:"resolvedReportingTimezone,omitempty"`
	Status                    string                           `json:"status"`
	CanClose                  bool                             `json:"canClose"`
	Blockers                  []string                         `json:"blockers"`
	Gates                     []MonthlyCloseGateResult         `json:"gates"`
	BalanceSheet              MonthlyCloseBalanceSheet         `json:"balanceSheet"`
	SweepSummary              *MonthlyCloseSweepSummary        `json:"sweepSummary,omitempty"`
	MandateSummary            *MonthlyCloseMandateSummary      `json:"mandateSummary,omitempty"`
	ReviewSummary             *MonthlyCloseReviewSummary       `json:"reviewSummary,omitempty"`
	CompletenessSummary       *MonthlyCloseCompletenessSummary `json:"completenessSummary,omitempty"`
	CloseSLO                  *MonthlyCloseSLOSummary          `json:"closeSlo,omitempty"`
	SLOStatus                 string                           `json:"sloStatus,omitempty"`
	ClosedRecord              *VersionedEnvelope[MonthlyClose] `json:"closedRecord,omitempty"`
	RecentClosedMonths        []string                         `json:"recentClosedMonths"`
	CurrentSnapshotDigest     string                           `json:"currentSnapshotDigest"`
	ChangedSinceClose         bool                             `json:"changedSinceClose"`
	ChangedDomainsSinceClose  []string                         `json:"changedDomainsSinceClose"`
}

// UnmarshalJSON strictly decodes a MonthlyCloseStatusResult JSON object.
func (r *MonthlyCloseStatusResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Month                     string                           `json:"month"`
		MonthStart                string                           `json:"monthStart"`
		MonthEnd                  string                           `json:"monthEnd"`
		AsOf                      string                           `json:"asOf"`
		ResolvedAsOf              *string                          `json:"resolvedAsOf,omitempty"`
		ResolvedReportingTimezone *string                          `json:"resolvedReportingTimezone,omitempty"`
		Status                    string                           `json:"status"`
		CanClose                  bool                             `json:"canClose"`
		Blockers                  json.RawMessage                  `json:"blockers"`
		Gates                     json.RawMessage                  `json:"gates"`
		BalanceSheet              MonthlyCloseBalanceSheet         `json:"balanceSheet"`
		SweepSummary              *MonthlyCloseSweepSummary        `json:"sweepSummary,omitempty"`
		MandateSummary            *MonthlyCloseMandateSummary      `json:"mandateSummary,omitempty"`
		ReviewSummary             *MonthlyCloseReviewSummary       `json:"reviewSummary,omitempty"`
		CompletenessSummary       *MonthlyCloseCompletenessSummary `json:"completenessSummary,omitempty"`
		CloseSLO                  *MonthlyCloseSLOSummary          `json:"closeSlo,omitempty"`
		SLOStatus                 *string                          `json:"sloStatus,omitempty"`
		ClosedRecord              *VersionedEnvelope[MonthlyClose] `json:"closedRecord,omitempty"`
		RecentClosedMonths        json.RawMessage                  `json:"recentClosedMonths"`
		CurrentSnapshotDigest     string                           `json:"currentSnapshotDigest"`
		ChangedSinceClose         bool                             `json:"changedSinceClose"`
		ChangedDomainsSinceClose  json.RawMessage                  `json:"changedDomainsSinceClose"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	resolvedAsOf, err := decodeOtherAssetOptionalString("resolvedAsOf", wire.ResolvedAsOf)
	if err != nil {
		return err
	}
	resolvedReportingTZ, err := decodeOtherAssetOptionalString("resolvedReportingTimezone", wire.ResolvedReportingTimezone)
	if err != nil {
		return err
	}
	sloStatus, err := decodeOtherAssetOptionalString("sloStatus", wire.SLOStatus)
	if err != nil {
		return err
	}
	blockers, err := decodeStrictStringSlice(wire.Blockers)
	if err != nil {
		return contractjson.At("blockers", err)
	}
	gates, err := decodeStrictSlice[MonthlyCloseGateResult](wire.Gates)
	if err != nil {
		return contractjson.At("gates", err)
	}
	recentClosedMonths, err := decodeStrictStringSlice(wire.RecentClosedMonths)
	if err != nil {
		return contractjson.At("recentClosedMonths", err)
	}
	changedDomains, err := decodeStrictStringSlice(wire.ChangedDomainsSinceClose)
	if err != nil {
		return contractjson.At("changedDomainsSinceClose", err)
	}

	wantStart, wantEnd, err := monthlyCloseMonthBounds(wire.Month)
	if err != nil {
		return err
	}
	if wire.MonthStart != wantStart {
		return contractjson.At("monthStart", fmt.Errorf("monthStart must be %s for month %s", wantStart, wire.Month))
	}
	if wire.MonthEnd != wantEnd {
		return contractjson.At("monthEnd", fmt.Errorf("monthEnd must be %s for month %s", wantEnd, wire.Month))
	}
	if err := validateInsurancePolicyCivilDate("asOf", wire.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	if resolvedAsOf != "" {
		if err := validateInsurancePolicyCivilDate("resolvedAsOf", resolvedAsOf); err != nil {
			return contractjson.At("resolvedAsOf", err)
		}
		if resolvedAsOf != wire.AsOf {
			return contractjson.At("resolvedAsOf", fmt.Errorf("resolvedAsOf %s must match asOf %s", resolvedAsOf, wire.AsOf))
		}
	}
	if resolvedReportingTZ != "" {
		if _, err := LoadClosePolicyLocation(resolvedReportingTZ); err != nil {
			return contractjson.At("resolvedReportingTimezone", err)
		}
	}
	if !IsValidMonthlyCloseStatus(wire.Status) {
		return contractjson.At("status", errors.New("status must be open, needs_reconciliation, ready, or closed"))
	}
	wantCanClose := wire.Status == MonthlyCloseStatusReady
	if wire.CanClose != wantCanClose {
		return contractjson.At("canClose", fmt.Errorf("canClose must be %t when status is %q", wantCanClose, wire.Status))
	}
	if wire.Status == MonthlyCloseStatusClosed && wire.ClosedRecord == nil {
		return contractjson.At("closedRecord", errors.New("closedRecord is required when status is closed"))
	}
	if wire.Status != MonthlyCloseStatusClosed && wire.ClosedRecord != nil {
		return contractjson.At("closedRecord", errors.New("closedRecord must be omitted when status is not closed"))
	}
	if wire.CloseSLO != nil {
		if err := wire.CloseSLO.Validate(); err != nil {
			return contractjson.At("closeSlo", err)
		}
	}
	if sloStatus != "" {
		if !IsValidMonthlyCloseSLOStatus(sloStatus) {
			return contractjson.At("sloStatus", errors.New("sloStatus must be not_yet_eligible, on_track, past_target, escalated, met, or met_late"))
		}
		if wire.CloseSLO != nil && sloStatus != wire.CloseSLO.SLOStatus {
			return contractjson.At("sloStatus", fmt.Errorf("sloStatus %q must match closeSlo.sloStatus %q", sloStatus, wire.CloseSLO.SLOStatus))
		}
	}
	if err := validateMonthlyCloseGates(gates); err != nil {
		return err
	}
	if !isLowerHex64(wire.CurrentSnapshotDigest) {
		return contractjson.At("currentSnapshotDigest", errors.New("currentSnapshotDigest must be a 64-character lowercase hexadecimal SHA-256 digest"))
	}

	*r = MonthlyCloseStatusResult{
		Month:                     wire.Month,
		MonthStart:                wire.MonthStart,
		MonthEnd:                  wire.MonthEnd,
		AsOf:                      wire.AsOf,
		ResolvedAsOf:              resolvedAsOf,
		ResolvedReportingTimezone: resolvedReportingTZ,
		Status:                    wire.Status,
		CanClose:                  wire.CanClose,
		Blockers:                  blockers,
		Gates:                     gates,
		BalanceSheet:              wire.BalanceSheet,
		SweepSummary:              wire.SweepSummary,
		MandateSummary:            wire.MandateSummary,
		ReviewSummary:             wire.ReviewSummary,
		CompletenessSummary:       wire.CompletenessSummary,
		CloseSLO:                  cloneMonthlyCloseSLOSummary(wire.CloseSLO),
		SLOStatus:                 sloStatus,
		ClosedRecord:              wire.ClosedRecord,
		RecentClosedMonths:        recentClosedMonths,
		CurrentSnapshotDigest:     wire.CurrentSnapshotDigest,
		ChangedSinceClose:         wire.ChangedSinceClose,
		ChangedDomainsSinceClose:  changedDomains,
	}
	return nil
}

func validateMonthlyCloseGates(gates []MonthlyCloseGateResult) error {
	if len(gates) != MonthlyCloseGateCount && len(gates) != MonthlyCloseGateCountWithCompleteness {
		return contractjson.At("gates", fmt.Errorf("gates must contain either %d or %d canonical entries", MonthlyCloseGateCount, MonthlyCloseGateCountWithCompleteness))
	}
	order := monthlyCloseCanonicalGateOrder()
	for i, gate := range gates {
		idx := strconv.Itoa(i)
		if i < MonthlyCloseGateCount {
			if gate.Code != order[i] {
				return contractjson.At("gates", contractjson.At(idx, contractjson.At("code", fmt.Errorf("expected canonical gate %q at index %d", order[i], i))))
			}
			wantBlocking := i < 4
			if gate.Blocking != wantBlocking {
				return contractjson.At("gates", contractjson.At(idx, contractjson.At("blocking", fmt.Errorf("gate %q must have blocking=%t", gate.Code, wantBlocking))))
			}
		} else if gate.Code != MonthlyCloseGateFinancialCompleteness {
			return contractjson.At("gates", contractjson.At(idx, contractjson.At("code", fmt.Errorf("expected canonical gate %q at index %d", MonthlyCloseGateFinancialCompleteness, i))))
		}
		if !IsValidMonthlyCloseGateStatus(gate.Status) {
			return contractjson.At("gates", contractjson.At(idx, contractjson.At("status", errors.New("status must be pass, fail, warn, or not_applicable"))))
		}
		if strings.TrimSpace(gate.Message) == "" {
			return contractjson.At("gates", contractjson.At(idx, contractjson.At("message", errors.New("message must be nonblank"))))
		}
	}
	return nil
}

func normalizeMonthlyCloseNotes(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if !utf8.ValidString(raw) {
		return "", contractjson.At("notes", errors.New("notes must be valid UTF-8"))
	}
	if len(raw) > MonthlyCloseMaxNotesBytes {
		return "", contractjson.At("notes", fmt.Errorf("notes must be at most %d UTF-8 bytes", MonthlyCloseMaxNotesBytes))
	}
	for _, r := range raw {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return "", contractjson.At("notes", errors.New("notes must not contain control characters other than newline and tab"))
		}
	}
	trimmed := strings.TrimSpace(raw)
	if err := ValidateNoSecretMaterial("notes", trimmed); err != nil {
		return "", err
	}
	return trimmed, nil
}

func isLowerHex64(s string) bool {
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

func cloneSurplusFundingSource(s *SurplusFundingSource) *SurplusFundingSource {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Accounts = slices.Clone(s.Accounts)
	cp.Transfers = slices.Clone(s.Transfers)
	cp.TargetTransfer = cloneUSDPtr(s.TargetTransfer)
	return &cp
}

func decodeStrictSlice[T any](raw json.RawMessage) ([]T, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, contractjson.Invalid(errors.New("expected a JSON array"))
	}
	out := make([]T, len(items))
	for i, item := range items {
		if strings.TrimSpace(string(item)) == "null" {
			return nil, contractjson.At(strconv.Itoa(i), errors.New("element cannot be null"))
		}
		var v T
		if err := json.Unmarshal(item, &v); err != nil {
			return nil, contractjson.At(strconv.Itoa(i), err)
		}
		out[i] = v
	}
	return out, nil
}
