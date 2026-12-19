package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

const (
	// DecisionRecordSchemaVersion is the current VersionedEnvelope schemaVersion
	// for DecisionRecord payloads.
	DecisionRecordSchemaVersion = 1

	// DecisionRecordMaxIDBytes is the inclusive maximum ASCII byte length for
	// canonical DecisionRecord identifiers.
	DecisionRecordMaxIDBytes = 64

	// DecisionRecordMaxTitleBytes is the inclusive maximum UTF-8 byte length for
	// trimmed DecisionRecord and DecisionAlternative titles.
	DecisionRecordMaxTitleBytes = 160

	// DecisionRecordMaxSummaryBytes is the inclusive maximum UTF-8 byte length
	// for trimmed DecisionRecord summaries and DecisionAlternative summaries /
	// rejected reasons.
	DecisionRecordMaxSummaryBytes = 1024

	// DecisionRecordMaxRationaleBytes is the inclusive maximum UTF-8 byte length
	// for trimmed DecisionRecord rationales.
	DecisionRecordMaxRationaleBytes = 4096

	// DecisionRecordMaxReceiptIDBytes is the inclusive maximum UTF-8 byte length
	// for optional DecisionRecord.ReceiptID provenance links.
	DecisionRecordMaxReceiptIDBytes = 128

	// DecisionRecordMaxAlternatives is the inclusive maximum number of
	// alternatives recorded on a DecisionRecord.
	DecisionRecordMaxAlternatives = 10

	// DecisionRecordMaxApprovedBy is the inclusive maximum number of entity IDs
	// recorded in DecisionRecord.ApprovedBy.
	DecisionRecordMaxApprovedBy = 10

	// DecisionVerificationMaxSelectorBytes is the inclusive maximum UTF-8 byte
	// length for rule selector fields (destination, payeeContains, category,
	// fromAccount, toAccount, accountId, earnerId).
	DecisionVerificationMaxSelectorBytes = 128

	// DecisionVerificationMaxEvidenceDescriptionBytes is the inclusive maximum
	// UTF-8 byte length for DecisionVerificationEvidence.Description.
	DecisionVerificationMaxEvidenceDescriptionBytes = 256

	decisionRecordCollection         = "decisionrecord"
	decisionRecordCurrentCollection  = "v1/decisionrecord"
	decisionRecordRevisionCollection = "v1/decisionrecordrev"

	decisionSecretScanMaxBytes = 8192
)

var canonicalDecisionRecordIDRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$`)

// ValidateDecisionRecordID validates a canonical DecisionRecord identifier
// (1..64 ASCII bytes matching ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$).
func ValidateDecisionRecordID(id string) error {
	if err := ValidateDocumentID(id); err != nil {
		return err
	}
	if len(id) > DecisionRecordMaxIDBytes || !canonicalDecisionRecordIDRe.MatchString(id) {
		return contractjson.Invalid(fmt.Errorf("id must be 1..%d ASCII characters matching ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$", DecisionRecordMaxIDBytes))
	}
	return nil
}

// DecisionStatus represents the lifecycle state of a household DecisionRecord.
type DecisionStatus string

const (
	DecisionStatusProposed DecisionStatus = "proposed"
	DecisionStatusApproved DecisionStatus = "approved"
	DecisionStatusDeferred DecisionStatus = "deferred"
	DecisionStatusRejected DecisionStatus = "rejected"
	DecisionStatusExecuted DecisionStatus = "executed"
	DecisionStatusVerified DecisionStatus = "verified"
)

// IsValid reports whether s is one of the six canonical DecisionStatus values.
func (s DecisionStatus) IsValid() bool {
	switch s {
	case DecisionStatusProposed,
		DecisionStatusApproved,
		DecisionStatusDeferred,
		DecisionStatusRejected,
		DecisionStatusExecuted,
		DecisionStatusVerified:
		return true
	default:
		return false
	}
}

// String returns the canonical DecisionStatus wire value.
func (s DecisionStatus) String() string { return string(s) }

// DecisionCategory classifies the financial planning domain of a DecisionRecord.
type DecisionCategory string

const (
	DecisionCategoryCashReserve DecisionCategory = "cash_reserve"
	DecisionCategoryInvesting   DecisionCategory = "investing"
	DecisionCategoryRebalancing DecisionCategory = "rebalancing"
	DecisionCategoryTax         DecisionCategory = "tax"
	DecisionCategoryRetirement  DecisionCategory = "retirement"
	DecisionCategoryDebt        DecisionCategory = "debt"
	DecisionCategoryRealEstate  DecisionCategory = "real_estate"
	DecisionCategoryInsurance   DecisionCategory = "insurance"
	DecisionCategoryEstate      DecisionCategory = "estate"
	DecisionCategoryEducation   DecisionCategory = "education"
	DecisionCategoryHealthcare  DecisionCategory = "healthcare"
	DecisionCategoryBudget      DecisionCategory = "budget"
	DecisionCategoryOther       DecisionCategory = "other"
)

// IsValid reports whether c is one of the thirteen canonical DecisionCategory values.
func (c DecisionCategory) IsValid() bool {
	switch c {
	case DecisionCategoryCashReserve,
		DecisionCategoryInvesting,
		DecisionCategoryRebalancing,
		DecisionCategoryTax,
		DecisionCategoryRetirement,
		DecisionCategoryDebt,
		DecisionCategoryRealEstate,
		DecisionCategoryInsurance,
		DecisionCategoryEstate,
		DecisionCategoryEducation,
		DecisionCategoryHealthcare,
		DecisionCategoryBudget,
		DecisionCategoryOther:
		return true
	default:
		return false
	}
}

// String returns the canonical DecisionCategory wire value.
func (c DecisionCategory) String() string { return string(c) }

// DecisionAlternative records one considered alternative option on a DecisionRecord.
type DecisionAlternative struct {
	Title          string `json:"title"`
	Summary        string `json:"summary"`
	RejectedReason string `json:"rejectedReason,omitempty"`
}

// UnmarshalJSON strictly decodes DecisionAlternative, rejecting unknown fields,
// duplicate keys, missing required fields, nulls, and explicit blank
// rejectedReason strings with RFC 6901 JSON Pointer errors.
func (a *DecisionAlternative) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Title          string  `json:"title"`
		Summary        string  `json:"summary"`
		RejectedReason *string `json:"rejectedReason,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	rejectedReason, err := decodeOptionalNonblankString("rejectedReason", wire.RejectedReason)
	if err != nil {
		return err
	}
	*a = DecisionAlternative{
		Title:          wire.Title,
		Summary:        wire.Summary,
		RejectedReason: rejectedReason,
	}
	return nil
}

// Validate checks all DecisionAlternative invariants without mutating a.
func (a DecisionAlternative) Validate() error {
	_, err := a.Canonical()
	return err
}

// Canonical validates a and returns a copy with trimmed text fields.
func (a DecisionAlternative) Canonical() (DecisionAlternative, error) {
	title, err := validateDecisionTextField("title", a.Title, true, DecisionRecordMaxTitleBytes)
	if err != nil {
		return DecisionAlternative{}, err
	}
	summary, err := validateDecisionTextField("summary", a.Summary, true, DecisionRecordMaxSummaryBytes)
	if err != nil {
		return DecisionAlternative{}, err
	}
	rejectedReason, err := validateDecisionTextField("rejectedReason", a.RejectedReason, false, DecisionRecordMaxSummaryBytes)
	if err != nil {
		return DecisionAlternative{}, err
	}
	return DecisionAlternative{
		Title:          title,
		Summary:        summary,
		RejectedReason: rejectedReason,
	}, nil
}

// DecisionVerificationRuleKind discriminates the 4 tagged-union variants of
// DecisionVerificationRule.
type DecisionVerificationRuleKind string

const (
	DecisionVerificationRuleBankPosting     DecisionVerificationRuleKind = "bank_posting"
	DecisionVerificationRuleBrokerageFlow   DecisionVerificationRuleKind = "brokerage_flow"
	DecisionVerificationRuleBrokerageTrade  DecisionVerificationRuleKind = "brokerage_trade"
	DecisionVerificationRulePaycheckActuals DecisionVerificationRuleKind = "paycheck_actuals"
)

// IsValid reports whether k is one of the four canonical verification rule kinds.
func (k DecisionVerificationRuleKind) IsValid() bool {
	switch k {
	case DecisionVerificationRuleBankPosting,
		DecisionVerificationRuleBrokerageFlow,
		DecisionVerificationRuleBrokerageTrade,
		DecisionVerificationRulePaycheckActuals:
		return true
	default:
		return false
	}
}

// String returns the canonical DecisionVerificationRuleKind wire value.
func (k DecisionVerificationRuleKind) String() string { return string(k) }

// DecisionVerificationMatchMode controls whether VerifyDecisionExecution matches
// a single qualifying record or aggregates exact cents across all matching
// records in the verification window.
type DecisionVerificationMatchMode string

const (
	DecisionVerificationMatchSingle    DecisionVerificationMatchMode = "single"
	DecisionVerificationMatchAggregate DecisionVerificationMatchMode = "aggregate"
)

// IsValid reports whether m is "single" or "aggregate".
func (m DecisionVerificationMatchMode) IsValid() bool {
	return m == DecisionVerificationMatchSingle || m == DecisionVerificationMatchAggregate
}

// String returns the canonical DecisionVerificationMatchMode wire value.
func (m DecisionVerificationMatchMode) String() string { return string(m) }

// Canonical bank_posting direction, brokerage_trade side, paycheck_actuals
// metric, and diagnostic code constants for DecisionVerificationRule and
// VerifyDecisionExecution.
const (
	DecisionVerificationDirectionOutflow = "outflow"
	DecisionVerificationDirectionInflow  = "inflow"
	DecisionVerificationDirectionAny     = "any"

	DecisionVerificationTradeSideBuy  = "buy"
	DecisionVerificationTradeSideSell = "sell"

	DecisionVerificationMetricFederalWithholdingPerPaycheck = "federal_withholding_per_paycheck"
	DecisionVerificationMetricK401EmployeePerPaycheck       = "k401_employee_per_paycheck"
	DecisionVerificationMetricHSAEmployeePerPaycheck        = "hsa_employee_per_paycheck"
	DecisionVerificationMetricYTDFederalWithholding         = "ytd_federal_withholding"
	DecisionVerificationMetricYTDK401Employee               = "ytd_k401_employee"
	DecisionVerificationMetricYTDHSAEmployee                = "ytd_hsa_employee"

	DecisionVerificationDiagMissingPaycheckObservation = "missing_paycheck_observation"
	DecisionVerificationDiagMissingInvestmentAccount   = "missing_investment_account"
)

// IsValidDecisionVerificationBankDirection reports whether direction is
// outflow, inflow, or any.
func IsValidDecisionVerificationBankDirection(direction string) bool {
	switch direction {
	case DecisionVerificationDirectionOutflow,
		DecisionVerificationDirectionInflow,
		DecisionVerificationDirectionAny:
		return true
	default:
		return false
	}
}

// IsValidDecisionVerificationTradeSide reports whether side is buy or sell.
func IsValidDecisionVerificationTradeSide(side string) bool {
	return side == DecisionVerificationTradeSideBuy || side == DecisionVerificationTradeSideSell
}

// IsValidDecisionVerificationPaycheckMetric reports whether metric is one of
// the six canonical paycheck_actuals metrics.
func IsValidDecisionVerificationPaycheckMetric(metric string) bool {
	switch metric {
	case DecisionVerificationMetricFederalWithholdingPerPaycheck,
		DecisionVerificationMetricK401EmployeePerPaycheck,
		DecisionVerificationMetricHSAEmployeePerPaycheck,
		DecisionVerificationMetricYTDFederalWithholding,
		DecisionVerificationMetricYTDK401Employee,
		DecisionVerificationMetricYTDHSAEmployee:
		return true
	default:
		return false
	}
}

// DecisionVerificationRule is a strictly validated tagged union on Kind
// defining how VerifyDecisionExecution checks whether an approved household
// decision was executed within [windowStart, windowEnd] in exact integer cents.
type DecisionVerificationRule struct {
	Kind           DecisionVerificationRuleKind  `json:"kind"`
	WindowStart    string                        `json:"windowStart"`
	WindowEnd      string                        `json:"windowEnd"`
	ExpectedAmount USD                           `json:"expectedAmount"`
	Tolerance      USD                           `json:"tolerance,omitempty"`
	MatchMode      DecisionVerificationMatchMode `json:"matchMode,omitempty"`
	AllowExceed    bool                          `json:"allowExceed,omitempty"`

	// bank_posting selectors
	Direction     string `json:"direction,omitempty"`
	Destination   string `json:"destination,omitempty"`
	PayeeContains string `json:"payeeContains,omitempty"`
	Category      string `json:"category,omitempty"`

	// brokerage_flow selectors
	FromAccount string `json:"fromAccount,omitempty"`
	ToAccount   string `json:"toAccount,omitempty"`

	// brokerage_trade selectors
	AccountID string `json:"accountId,omitempty"`
	Side      string `json:"side,omitempty"`
	Symbol    string `json:"symbol,omitempty"`

	// paycheck_actuals selectors
	EarnerID string `json:"earnerId,omitempty"`
	Metric   string `json:"metric,omitempty"`
}

// UnmarshalJSON strictly decodes DecisionVerificationRule, rejecting unknown
// fields, duplicate keys, missing required shared fields, nulls, and explicit
// blank optional strings with RFC 6901 JSON Pointer errors.
func (r *DecisionVerificationRule) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Kind           DecisionVerificationRuleKind   `json:"kind"`
		WindowStart    string                         `json:"windowStart"`
		WindowEnd      string                         `json:"windowEnd"`
		ExpectedAmount USD                            `json:"expectedAmount"`
		Tolerance      USD                            `json:"tolerance,omitempty"`
		MatchMode      *DecisionVerificationMatchMode `json:"matchMode,omitempty"`
		AllowExceed    bool                           `json:"allowExceed,omitempty"`
		Direction      *string                        `json:"direction,omitempty"`
		Destination    *string                        `json:"destination,omitempty"`
		PayeeContains  *string                        `json:"payeeContains,omitempty"`
		Category       *string                        `json:"category,omitempty"`
		FromAccount    *string                        `json:"fromAccount,omitempty"`
		ToAccount      *string                        `json:"toAccount,omitempty"`
		AccountID      *string                        `json:"accountId,omitempty"`
		Side           *string                        `json:"side,omitempty"`
		Symbol         *string                        `json:"symbol,omitempty"`
		EarnerID       *string                        `json:"earnerId,omitempty"`
		Metric         *string                        `json:"metric,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var matchMode DecisionVerificationMatchMode
	if wire.MatchMode != nil {
		if strings.TrimSpace(string(*wire.MatchMode)) == "" {
			return contractjson.At("matchMode", errors.New("matchMode must be nonblank when supplied"))
		}
		matchMode = *wire.MatchMode
	}
	direction, err := decodeOptionalNonblankString("direction", wire.Direction)
	if err != nil {
		return err
	}
	destination, err := decodeOptionalNonblankString("destination", wire.Destination)
	if err != nil {
		return err
	}
	payeeContains, err := decodeOptionalNonblankString("payeeContains", wire.PayeeContains)
	if err != nil {
		return err
	}
	category, err := decodeOptionalNonblankString("category", wire.Category)
	if err != nil {
		return err
	}
	fromAccount, err := decodeOptionalNonblankString("fromAccount", wire.FromAccount)
	if err != nil {
		return err
	}
	toAccount, err := decodeOptionalNonblankString("toAccount", wire.ToAccount)
	if err != nil {
		return err
	}
	accountID, err := decodeOptionalNonblankString("accountId", wire.AccountID)
	if err != nil {
		return err
	}
	side, err := decodeOptionalNonblankString("side", wire.Side)
	if err != nil {
		return err
	}
	symbol, err := decodeOptionalNonblankString("symbol", wire.Symbol)
	if err != nil {
		return err
	}
	earnerID, err := decodeOptionalNonblankString("earnerId", wire.EarnerID)
	if err != nil {
		return err
	}
	metric, err := decodeOptionalNonblankString("metric", wire.Metric)
	if err != nil {
		return err
	}
	*r = DecisionVerificationRule{
		Kind:           wire.Kind,
		WindowStart:    wire.WindowStart,
		WindowEnd:      wire.WindowEnd,
		ExpectedAmount: wire.ExpectedAmount,
		Tolerance:      wire.Tolerance,
		MatchMode:      matchMode,
		AllowExceed:    wire.AllowExceed,
		Direction:      direction,
		Destination:    destination,
		PayeeContains:  payeeContains,
		Category:       category,
		FromAccount:    fromAccount,
		ToAccount:      toAccount,
		AccountID:      accountID,
		Side:           side,
		Symbol:         symbol,
		EarnerID:       earnerID,
		Metric:         metric,
	}
	return nil
}

// Validate checks all tagged-union and exact-cent bounds on r without mutating r.
func (r DecisionVerificationRule) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a canonicalized copy (defaulting matchMode
// to "single", trimming payeeContains, and normalizing brokerage_trade symbol to
// uppercase).
func (r DecisionVerificationRule) Canonical() (DecisionVerificationRule, error) {
	if !r.Kind.IsValid() {
		return DecisionVerificationRule{}, contractjson.At("kind", errors.New("kind must be bank_posting, brokerage_flow, brokerage_trade, or paycheck_actuals"))
	}
	if err := validateDocumentCivilDate(r.WindowStart); err != nil {
		return DecisionVerificationRule{}, contractjson.At("windowStart", err)
	}
	if err := validateDocumentCivilDate(r.WindowEnd); err != nil {
		return DecisionVerificationRule{}, contractjson.At("windowEnd", err)
	}
	if r.WindowEnd < r.WindowStart {
		return DecisionVerificationRule{}, contractjson.At("windowEnd", errors.New("windowEnd must be on or after windowStart"))
	}

	expCents := r.ExpectedAmount.Cents()
	if r.Kind == DecisionVerificationRulePaycheckActuals {
		if expCents < 0 {
			return DecisionVerificationRule{}, contractjson.At("expectedAmount", errors.New("expectedAmount must be greater than or equal to $0.00"))
		}
	} else {
		if expCents <= 0 {
			return DecisionVerificationRule{}, contractjson.At("expectedAmount", errors.New("expectedAmount must be strictly greater than $0.00"))
		}
	}

	tolCents := r.Tolerance.Cents()
	if tolCents < 0 {
		return DecisionVerificationRule{}, contractjson.At("tolerance", errors.New("tolerance must be greater than or equal to $0.00"))
	}
	if expCents > 0 && tolCents >= expCents {
		return DecisionVerificationRule{}, contractjson.At("tolerance", errors.New("tolerance must be strictly less than expectedAmount"))
	}
	if _, err := checkedAdd64(expCents, tolCents); err != nil {
		return DecisionVerificationRule{}, contractjson.At("tolerance", errors.New("expectedAmount plus tolerance overflows exact integer cents"))
	}

	matchMode := r.MatchMode
	if matchMode == "" {
		matchMode = DecisionVerificationMatchSingle
	} else if !matchMode.IsValid() {
		return DecisionVerificationRule{}, contractjson.At("matchMode", errors.New("matchMode must be single or aggregate"))
	}
	if r.Kind == DecisionVerificationRulePaycheckActuals && matchMode != DecisionVerificationMatchSingle {
		return DecisionVerificationRule{}, contractjson.At("matchMode", errors.New("paycheck_actuals rules only support matchMode single"))
	}

	out := DecisionVerificationRule{
		Kind:           r.Kind,
		WindowStart:    r.WindowStart,
		WindowEnd:      r.WindowEnd,
		ExpectedAmount: r.ExpectedAmount,
		Tolerance:      r.Tolerance,
		MatchMode:      matchMode,
		AllowExceed:    r.AllowExceed,
	}

	switch r.Kind {
	case DecisionVerificationRuleBankPosting:
		if err := forbidRuleFields(r.Kind,
			ruleFieldCheck{"fromAccount", r.FromAccount},
			ruleFieldCheck{"toAccount", r.ToAccount},
			ruleFieldCheck{"accountId", r.AccountID},
			ruleFieldCheck{"side", r.Side},
			ruleFieldCheck{"symbol", r.Symbol},
			ruleFieldCheck{"earnerId", r.EarnerID},
			ruleFieldCheck{"metric", r.Metric},
		); err != nil {
			return DecisionVerificationRule{}, err
		}
		if !IsValidDecisionVerificationBankDirection(r.Direction) {
			return DecisionVerificationRule{}, contractjson.At("direction", errors.New("direction must be outflow, inflow, or any"))
		}
		out.Direction = r.Direction
		if r.Destination != "" {
			if err := validateDecisionSelectorID("destination", r.Destination); err != nil {
				return DecisionVerificationRule{}, err
			}
			out.Destination = r.Destination
		}
		if r.PayeeContains != "" {
			payee, err := validateDecisionTextField("payeeContains", r.PayeeContains, true, DecisionVerificationMaxSelectorBytes)
			if err != nil {
				return DecisionVerificationRule{}, err
			}
			out.PayeeContains = payee
		}
		if r.Category != "" {
			if err := validateDecisionSelectorID("category", r.Category); err != nil {
				return DecisionVerificationRule{}, err
			}
			out.Category = r.Category
		}

	case DecisionVerificationRuleBrokerageFlow:
		if err := forbidRuleFields(r.Kind,
			ruleFieldCheck{"direction", r.Direction},
			ruleFieldCheck{"destination", r.Destination},
			ruleFieldCheck{"payeeContains", r.PayeeContains},
			ruleFieldCheck{"category", r.Category},
			ruleFieldCheck{"accountId", r.AccountID},
			ruleFieldCheck{"side", r.Side},
			ruleFieldCheck{"symbol", r.Symbol},
			ruleFieldCheck{"earnerId", r.EarnerID},
			ruleFieldCheck{"metric", r.Metric},
		); err != nil {
			return DecisionVerificationRule{}, err
		}
		if r.FromAccount == "" && r.ToAccount == "" {
			return DecisionVerificationRule{}, contractjson.At("fromAccount", errors.New("brokerage_flow rule requires at least one of fromAccount or toAccount"))
		}
		if r.FromAccount != "" {
			if err := validateDecisionSelectorID("fromAccount", r.FromAccount); err != nil {
				return DecisionVerificationRule{}, err
			}
			out.FromAccount = r.FromAccount
		}
		if r.ToAccount != "" {
			if err := validateDecisionSelectorID("toAccount", r.ToAccount); err != nil {
				return DecisionVerificationRule{}, err
			}
			out.ToAccount = r.ToAccount
		}

	case DecisionVerificationRuleBrokerageTrade:
		if err := forbidRuleFields(r.Kind,
			ruleFieldCheck{"direction", r.Direction},
			ruleFieldCheck{"destination", r.Destination},
			ruleFieldCheck{"payeeContains", r.PayeeContains},
			ruleFieldCheck{"category", r.Category},
			ruleFieldCheck{"fromAccount", r.FromAccount},
			ruleFieldCheck{"toAccount", r.ToAccount},
			ruleFieldCheck{"earnerId", r.EarnerID},
			ruleFieldCheck{"metric", r.Metric},
		); err != nil {
			return DecisionVerificationRule{}, err
		}
		if err := validateDecisionSelectorID("accountId", r.AccountID); err != nil {
			return DecisionVerificationRule{}, err
		}
		if !IsValidDecisionVerificationTradeSide(r.Side) {
			return DecisionVerificationRule{}, contractjson.At("side", errors.New("side must be buy or sell"))
		}
		if strings.TrimSpace(r.Symbol) == "" {
			return DecisionVerificationRule{}, contractjson.At("symbol", errors.New("symbol is required for brokerage_trade rules"))
		}
		sym, err := quotes.NormalizeSymbol(r.Symbol)
		if err != nil {
			return DecisionVerificationRule{}, contractjson.At("symbol", err)
		}
		out.AccountID = r.AccountID
		out.Side = r.Side
		out.Symbol = sym

	case DecisionVerificationRulePaycheckActuals:
		if err := forbidRuleFields(r.Kind,
			ruleFieldCheck{"direction", r.Direction},
			ruleFieldCheck{"destination", r.Destination},
			ruleFieldCheck{"payeeContains", r.PayeeContains},
			ruleFieldCheck{"category", r.Category},
			ruleFieldCheck{"fromAccount", r.FromAccount},
			ruleFieldCheck{"toAccount", r.ToAccount},
			ruleFieldCheck{"accountId", r.AccountID},
			ruleFieldCheck{"side", r.Side},
			ruleFieldCheck{"symbol", r.Symbol},
		); err != nil {
			return DecisionVerificationRule{}, err
		}
		if err := validateDecisionSelectorID("earnerId", r.EarnerID); err != nil {
			return DecisionVerificationRule{}, err
		}
		if !IsValidDecisionVerificationPaycheckMetric(r.Metric) {
			return DecisionVerificationRule{}, contractjson.At("metric", errors.New("metric must be federal_withholding_per_paycheck, k401_employee_per_paycheck, hsa_employee_per_paycheck, ytd_federal_withholding, ytd_k401_employee, or ytd_hsa_employee"))
		}
		out.EarnerID = r.EarnerID
		out.Metric = r.Metric
	}

	return out, nil
}

type ruleFieldCheck struct {
	name  string
	value string
}

func forbidRuleFields(kind DecisionVerificationRuleKind, checks ...ruleFieldCheck) error {
	for _, c := range checks {
		if c.value != "" {
			return contractjson.At(c.name, fmt.Errorf("%s is not allowed for %s verification rules", c.name, kind))
		}
	}
	return nil
}

// DecisionRecord is the v1 domain payload for a persisted household decision
// capturing rationale, alternatives considered, approving entities, snapshot
// provenance, and optional execution verification rule.
type DecisionRecord struct {
	ID               string                    `json:"id"`
	Title            string                    `json:"title"`
	Status           DecisionStatus            `json:"status"`
	Category         DecisionCategory          `json:"category"`
	SnapshotDigest   string                    `json:"snapshotDigest"`
	ReceiptID        string                    `json:"receiptId,omitempty"`
	Summary          string                    `json:"summary"`
	Rationale        string                    `json:"rationale"`
	Alternatives     []DecisionAlternative     `json:"alternatives"`
	ApprovedBy       []string                  `json:"approvedBy"`
	DecidedAt        string                    `json:"decidedAt,omitempty"`
	VerificationRule *DecisionVerificationRule `json:"verificationRule,omitempty"`
	VerifiedAt       string                    `json:"verifiedAt,omitempty"`
}

// UnmarshalJSON strictly decodes DecisionRecord, rejecting unknown fields,
// duplicate keys, missing required fields, nulls (including null slice
// elements), and explicit blank optional fields with RFC 6901 JSON Pointer
// errors.
func (d *DecisionRecord) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID               string                    `json:"id"`
		Title            string                    `json:"title"`
		Status           DecisionStatus            `json:"status"`
		Category         DecisionCategory          `json:"category"`
		SnapshotDigest   string                    `json:"snapshotDigest"`
		ReceiptID        *string                   `json:"receiptId,omitempty"`
		Summary          string                    `json:"summary"`
		Rationale        string                    `json:"rationale"`
		Alternatives     json.RawMessage           `json:"alternatives"`
		ApprovedBy       json.RawMessage           `json:"approvedBy"`
		DecidedAt        *string                   `json:"decidedAt,omitempty"`
		VerificationRule *DecisionVerificationRule `json:"verificationRule,omitempty"`
		VerifiedAt       *string                   `json:"verifiedAt,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	receiptID, err := decodeOptionalNonblankString("receiptId", wire.ReceiptID)
	if err != nil {
		return err
	}
	alternatives, err := decodeStrictObjectSlice[DecisionAlternative](wire.Alternatives)
	if err != nil {
		return contractjson.At("alternatives", err)
	}
	approvedBy, err := decodeStrictStringSlice(wire.ApprovedBy)
	if err != nil {
		return contractjson.At("approvedBy", err)
	}
	decidedAt, err := decodeOptionalNonblankString("decidedAt", wire.DecidedAt)
	if err != nil {
		return err
	}
	verifiedAt, err := decodeOptionalNonblankString("verifiedAt", wire.VerifiedAt)
	if err != nil {
		return err
	}
	*d = DecisionRecord{
		ID:               wire.ID,
		Title:            wire.Title,
		Status:           wire.Status,
		Category:         wire.Category,
		SnapshotDigest:   wire.SnapshotDigest,
		ReceiptID:        receiptID,
		Summary:          wire.Summary,
		Rationale:        wire.Rationale,
		Alternatives:     alternatives,
		ApprovedBy:       approvedBy,
		DecidedAt:        decidedAt,
		VerificationRule: wire.VerificationRule,
		VerifiedAt:       verifiedAt,
	}
	return nil
}

// Validate checks all DecisionRecord/v1 domain invariants, lifecycle rules,
// verification rule constraints, and offline secret scanning without mutating d.
func (d DecisionRecord) Validate() error {
	_, err := d.Canonical()
	return err
}

// Canonical validates d and returns a cloned copy with trimmed text fields,
// non-nil Alternatives and ApprovedBy slices, ApprovedBy sorted ascending, and
// VerificationRule canonicalized when present.
func (d DecisionRecord) Canonical() (DecisionRecord, error) {
	if err := ValidateDecisionRecordID(d.ID); err != nil {
		return DecisionRecord{}, contractjson.At("id", err)
	}
	title, err := validateDecisionTextField("title", d.Title, true, DecisionRecordMaxTitleBytes)
	if err != nil {
		return DecisionRecord{}, err
	}
	if !d.Status.IsValid() {
		return DecisionRecord{}, contractjson.At("status", errors.New("status must be proposed, approved, deferred, rejected, executed, or verified"))
	}
	if !d.Category.IsValid() {
		return DecisionRecord{}, contractjson.At("category", errors.New("category must be cash_reserve, investing, rebalancing, tax, retirement, debt, real_estate, insurance, estate, education, healthcare, budget, or other"))
	}
	if err := validateDecisionSnapshotDigest(d.SnapshotDigest); err != nil {
		return DecisionRecord{}, err
	}
	if err := validateDecisionReceiptID(d.ReceiptID); err != nil {
		return DecisionRecord{}, err
	}
	summary, err := validateDecisionTextField("summary", d.Summary, true, DecisionRecordMaxSummaryBytes)
	if err != nil {
		return DecisionRecord{}, err
	}
	rationale, err := validateDecisionTextField("rationale", d.Rationale, true, DecisionRecordMaxRationaleBytes)
	if err != nil {
		return DecisionRecord{}, err
	}

	alternatives, err := canonicalizeDecisionAlternatives(d.Alternatives)
	if err != nil {
		return DecisionRecord{}, err
	}
	approvedBy, err := canonicalizeDecisionApprovedBy(d.ApprovedBy)
	if err != nil {
		return DecisionRecord{}, err
	}

	if d.DecidedAt != "" {
		if err := validateDocumentCivilDate(d.DecidedAt); err != nil {
			return DecisionRecord{}, contractjson.At("decidedAt", err)
		}
	}
	switch d.Status {
	case DecisionStatusApproved, DecisionStatusExecuted, DecisionStatusVerified:
		if len(approvedBy) == 0 {
			return DecisionRecord{}, contractjson.At("approvedBy", errors.New("approvedBy must contain at least one entityId when status is approved, executed, or verified"))
		}
		if d.DecidedAt == "" {
			return DecisionRecord{}, contractjson.At("decidedAt", errors.New("decidedAt is required when status is approved, executed, or verified"))
		}
	case DecisionStatusDeferred, DecisionStatusRejected:
		if d.DecidedAt == "" {
			return DecisionRecord{}, contractjson.At("decidedAt", errors.New("decidedAt is required when status is deferred or rejected"))
		}
	}

	if d.Status == DecisionStatusVerified {
		if d.VerifiedAt == "" {
			return DecisionRecord{}, contractjson.At("verifiedAt", errors.New("verifiedAt is required when status is verified"))
		}
		if err := validateDocumentCivilDate(d.VerifiedAt); err != nil {
			return DecisionRecord{}, contractjson.At("verifiedAt", err)
		}
		if d.VerifiedAt < d.DecidedAt {
			return DecisionRecord{}, contractjson.At("verifiedAt", errors.New("verifiedAt must be on or after decidedAt"))
		}
	} else if d.VerifiedAt != "" {
		return DecisionRecord{}, contractjson.At("verifiedAt", errors.New("verifiedAt is only allowed when status is verified"))
	}

	var rule *DecisionVerificationRule
	if d.VerificationRule != nil {
		canonRule, err := d.VerificationRule.Canonical()
		if err != nil {
			return DecisionRecord{}, contractjson.At("verificationRule", err)
		}
		rule = &canonRule
	}

	return DecisionRecord{
		ID:               d.ID,
		Title:            title,
		Status:           d.Status,
		Category:         d.Category,
		SnapshotDigest:   d.SnapshotDigest,
		ReceiptID:        d.ReceiptID,
		Summary:          summary,
		Rationale:        rationale,
		Alternatives:     alternatives,
		ApprovedBy:       approvedBy,
		DecidedAt:        d.DecidedAt,
		VerificationRule: rule,
		VerifiedAt:       d.VerifiedAt,
	}, nil
}

// SaveDecisionRecordRequest creates (expectedRevision omitted) or replaces
// (expectedRevision set to the observed C0 revision) a versioned DecisionRecord.
type SaveDecisionRecordRequest struct {
	Payload          DecisionRecord `json:"payload"`
	EffectiveAt      string         `json:"effectiveAt"`
	ExpectedRevision Revision       `json:"expectedRevision,omitempty"`
	ActorEntityID    string         `json:"actorEntityId,omitempty"`
	SourceDocID      string         `json:"sourceDocId,omitempty"`
	ProposalID       string         `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes SaveDecisionRecordRequest.
func (r *SaveDecisionRecordRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          DecisionRecord `json:"payload"`
		EffectiveAt      string         `json:"effectiveAt"`
		ExpectedRevision *Revision      `json:"expectedRevision,omitempty"`
		ActorEntityID    *string        `json:"actorEntityId,omitempty"`
		SourceDocID      *string        `json:"sourceDocId,omitempty"`
		ProposalID       *string        `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	expectedRev, err := decodeOptionalRevision("expectedRevision", wire.ExpectedRevision)
	if err != nil {
		return err
	}
	actorID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOptionalNonblankString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOptionalNonblankString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	*r = SaveDecisionRecordRequest{
		Payload:          wire.Payload,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: expectedRev,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks SaveDecisionRecordRequest without mutating r.
func (r SaveDecisionRecordRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveDecisionRecordRequest) Canonical() (SaveDecisionRecordRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveDecisionRecordRequest{}, contractjson.At("payload", err)
	}
	if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
		return SaveDecisionRecordRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveDecisionRecordRequest{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateOptionalProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return SaveDecisionRecordRequest{}, err
	}
	if err := validateOptionalProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return SaveDecisionRecordRequest{}, err
	}
	if err := validateOptionalProvenanceID("proposalId", r.ProposalID); err != nil {
		return SaveDecisionRecordRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// GetDecisionRecordRequest fetches the current active DecisionRecord envelope
// by ID, or resolves the bi-temporal revision effective on AsOf (YYYY-MM-DD).
type GetDecisionRecordRequest struct {
	ID   string `json:"id"`
	AsOf string `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes GetDecisionRecordRequest.
func (r *GetDecisionRecordRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID   string  `json:"id"`
		AsOf *string `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf, err := decodeOptionalNonblankString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	*r = GetDecisionRecordRequest{
		ID:   wire.ID,
		AsOf: asOf,
	}
	return nil
}

// Validate checks ID and optional AsOf on GetDecisionRecordRequest.
func (r GetDecisionRecordRequest) Validate() error {
	if err := ValidateDecisionRecordID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if r.AsOf != "" {
		if err := validateDocumentCivilDate(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// ListDecisionRecordsRequest lists active DecisionRecord envelopes optionally
// filtered by status, category, and bi-temporal asOf civil date.
type ListDecisionRecordsRequest struct {
	Status   DecisionStatus   `json:"status,omitempty"`
	Category DecisionCategory `json:"category,omitempty"`
	AsOf     string           `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes ListDecisionRecordsRequest.
func (r *ListDecisionRecordsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Status   *DecisionStatus   `json:"status,omitempty"`
		Category *DecisionCategory `json:"category,omitempty"`
		AsOf     *string           `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var status DecisionStatus
	if wire.Status != nil {
		if strings.TrimSpace(string(*wire.Status)) == "" {
			return contractjson.At("status", errors.New("status must be nonblank when supplied"))
		}
		status = *wire.Status
	}
	var category DecisionCategory
	if wire.Category != nil {
		if strings.TrimSpace(string(*wire.Category)) == "" {
			return contractjson.At("category", errors.New("category must be nonblank when supplied"))
		}
		category = *wire.Category
	}
	asOf, err := decodeOptionalNonblankString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	*r = ListDecisionRecordsRequest{
		Status:   status,
		Category: category,
		AsOf:     asOf,
	}
	return nil
}

// Validate checks optional status, category, and asOf filters on ListDecisionRecordsRequest.
func (r ListDecisionRecordsRequest) Validate() error {
	if r.Status != "" && !r.Status.IsValid() {
		return contractjson.At("status", errors.New("status must be proposed, approved, deferred, rejected, executed, or verified"))
	}
	if r.Category != "" && !r.Category.IsValid() {
		return contractjson.At("category", errors.New("category must be cash_reserve, investing, rebalancing, tax, retirement, debt, real_estate, insurance, estate, education, healthcare, budget, or other"))
	}
	if r.AsOf != "" {
		if err := validateDocumentCivilDate(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// ArchiveDecisionRecordRequest tombstones an active DecisionRecord using C0
// optimistic concurrency and optional provenance metadata.
type ArchiveDecisionRecordRequest struct {
	ID               string   `json:"id"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes ArchiveDecisionRecordRequest.
func (r *ArchiveDecisionRecordRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID               string   `json:"id"`
		EffectiveAt      string   `json:"effectiveAt"`
		ExpectedRevision Revision `json:"expectedRevision"`
		ActorEntityID    *string  `json:"actorEntityId,omitempty"`
		SourceDocID      *string  `json:"sourceDocId,omitempty"`
		ProposalID       *string  `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	actorID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOptionalNonblankString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOptionalNonblankString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	*r = ArchiveDecisionRecordRequest{
		ID:               wire.ID,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: wire.ExpectedRevision,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks ArchiveDecisionRecordRequest fields without mutating r.
func (r ArchiveDecisionRecordRequest) Validate() error {
	if err := ValidateDecisionRecordID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return contractjson.At("expectedRevision", err)
	}
	if err := validateOptionalProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateOptionalProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateOptionalProvenanceID("proposalId", r.ProposalID); err != nil {
		return err
	}
	return nil
}

// PaycheckVerificationObservation supplies one caller-observed payroll figure
// for evaluating paycheck_actuals DecisionVerificationRules.
type PaycheckVerificationObservation struct {
	EarnerID     string `json:"earnerId"`
	ObservedDate string `json:"observedDate"`
	Metric       string `json:"metric"`
	Amount       USD    `json:"amount"`
}

// UnmarshalJSON strictly decodes PaycheckVerificationObservation.
func (o *PaycheckVerificationObservation) UnmarshalJSON(raw []byte) error {
	type wire PaycheckVerificationObservation
	return contractjson.Object(raw, (*wire)(o))
}

// Validate checks PaycheckVerificationObservation without mutating o.
func (o PaycheckVerificationObservation) Validate() error {
	_, err := o.Canonical()
	return err
}

// Canonical validates o and returns a canonical copy.
func (o PaycheckVerificationObservation) Canonical() (PaycheckVerificationObservation, error) {
	if err := validateDecisionSelectorID("earnerId", o.EarnerID); err != nil {
		return PaycheckVerificationObservation{}, err
	}
	if err := validateDocumentCivilDate(o.ObservedDate); err != nil {
		return PaycheckVerificationObservation{}, contractjson.At("observedDate", err)
	}
	if !IsValidDecisionVerificationPaycheckMetric(o.Metric) {
		return PaycheckVerificationObservation{}, contractjson.At("metric", errors.New("metric must be federal_withholding_per_paycheck, k401_employee_per_paycheck, hsa_employee_per_paycheck, ytd_federal_withholding, ytd_k401_employee, or ytd_hsa_employee"))
	}
	if o.Amount.Cents() < 0 {
		return PaycheckVerificationObservation{}, contractjson.At("amount", errors.New("amount must be greater than or equal to $0.00"))
	}
	return o, nil
}

// VerifyDecisionExecutionRequest configures a read-only single-snapshot
// execution verification pass across saved DecisionRecords as of AsOf.
type VerifyDecisionExecutionRequest struct {
	AsOf                 string                            `json:"asOf"`
	DecisionID           string                            `json:"decisionId,omitempty"`
	Statuses             []DecisionStatus                  `json:"statuses,omitempty"`
	PaycheckObservations []PaycheckVerificationObservation `json:"paycheckObservations,omitempty"`
}

// UnmarshalJSON strictly decodes VerifyDecisionExecutionRequest, rejecting
// unknown fields, duplicate keys, nulls (including null slice elements),
// explicit blank decisionId, and empty explicit statuses arrays.
func (r *VerifyDecisionExecutionRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                 string          `json:"asOf"`
		DecisionID           *string         `json:"decisionId,omitempty"`
		Statuses             json.RawMessage `json:"statuses,omitempty"`
		PaycheckObservations json.RawMessage `json:"paycheckObservations,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	decisionID, err := decodeOptionalNonblankString("decisionId", wire.DecisionID)
	if err != nil {
		return err
	}
	var statuses []DecisionStatus
	if len(wire.Statuses) > 0 {
		rawStatuses, err := decodeStrictStringSlice(wire.Statuses)
		if err != nil {
			return contractjson.At("statuses", err)
		}
		if len(rawStatuses) == 0 {
			return contractjson.At("statuses", errors.New("statuses must contain at least one decision status when supplied"))
		}
		statuses = make([]DecisionStatus, len(rawStatuses))
		for i, s := range rawStatuses {
			statuses[i] = DecisionStatus(s)
		}
	}
	var observations []PaycheckVerificationObservation
	if len(wire.PaycheckObservations) > 0 {
		observations, err = decodeStrictObjectSlice[PaycheckVerificationObservation](wire.PaycheckObservations)
		if err != nil {
			return contractjson.At("paycheckObservations", err)
		}
	}
	*r = VerifyDecisionExecutionRequest{
		AsOf:                 wire.AsOf,
		DecisionID:           decisionID,
		Statuses:             statuses,
		PaycheckObservations: observations,
	}
	return nil
}

// EffectiveStatuses returns r.Statuses when explicitly supplied, or the
// canonical default ["approved", "executed"] when omitted.
func (r VerifyDecisionExecutionRequest) EffectiveStatuses() []DecisionStatus {
	if len(r.Statuses) == 0 {
		return []DecisionStatus{DecisionStatusApproved, DecisionStatusExecuted}
	}
	out := make([]DecisionStatus, len(r.Statuses))
	copy(out, r.Statuses)
	return out
}

// Validate checks VerifyDecisionExecutionRequest without mutating r.
func (r VerifyDecisionExecutionRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a cloned copy with unique sorted statuses
// (when supplied) and canonicalized paycheck observations.
func (r VerifyDecisionExecutionRequest) Canonical() (VerifyDecisionExecutionRequest, error) {
	if err := validateDocumentCivilDate(r.AsOf); err != nil {
		return VerifyDecisionExecutionRequest{}, contractjson.At("asOf", err)
	}
	if r.DecisionID != "" {
		if err := ValidateDecisionRecordID(r.DecisionID); err != nil {
			return VerifyDecisionExecutionRequest{}, contractjson.At("decisionId", err)
		}
	}
	var statuses []DecisionStatus
	if len(r.Statuses) > 0 {
		seen := make(map[DecisionStatus]struct{}, len(r.Statuses))
		statuses = make([]DecisionStatus, 0, len(r.Statuses))
		for i, st := range r.Statuses {
			idx := strconv.Itoa(i)
			if !st.IsValid() {
				return VerifyDecisionExecutionRequest{}, contractjson.At("statuses", contractjson.At(idx, errors.New("status must be proposed, approved, deferred, rejected, executed, or verified")))
			}
			if _, dup := seen[st]; dup {
				return VerifyDecisionExecutionRequest{}, contractjson.At("statuses", contractjson.At(idx, fmt.Errorf("duplicate status %q", st)))
			}
			seen[st] = struct{}{}
			statuses = append(statuses, st)
		}
		slices.Sort(statuses)
		statuses = slices.Clip(statuses)
	}
	var observations []PaycheckVerificationObservation
	if len(r.PaycheckObservations) > 0 {
		observations = make([]PaycheckVerificationObservation, 0, len(r.PaycheckObservations))
		for i, obs := range r.PaycheckObservations {
			canonObs, err := obs.Canonical()
			if err != nil {
				return VerifyDecisionExecutionRequest{}, contractjson.At("paycheckObservations", contractjson.At(strconv.Itoa(i), err))
			}
			observations = append(observations, canonObs)
		}
		observations = slices.Clip(observations)
	}
	return VerifyDecisionExecutionRequest{
		AsOf:                 r.AsOf,
		DecisionID:           r.DecisionID,
		Statuses:             statuses,
		PaycheckObservations: observations,
	}, nil
}

// DecisionVerificationStatus classifies the exact-cent execution verification
// outcome for one DecisionRecord.
type DecisionVerificationStatus string

const (
	DecisionVerificationVerified          DecisionVerificationStatus = "verified"
	DecisionVerificationPartial           DecisionVerificationStatus = "partial"
	DecisionVerificationVarianceExceeded  DecisionVerificationStatus = "variance_exceeded"
	DecisionVerificationPending           DecisionVerificationStatus = "pending"
	DecisionVerificationOverdue           DecisionVerificationStatus = "overdue"
	DecisionVerificationInsufficientInput DecisionVerificationStatus = "insufficient_input"
	DecisionVerificationNotApplicable     DecisionVerificationStatus = "not_applicable"
)

// IsValid reports whether s is one of the seven canonical verification statuses.
func (s DecisionVerificationStatus) IsValid() bool {
	switch s {
	case DecisionVerificationVerified,
		DecisionVerificationPartial,
		DecisionVerificationVarianceExceeded,
		DecisionVerificationPending,
		DecisionVerificationOverdue,
		DecisionVerificationInsufficientInput,
		DecisionVerificationNotApplicable:
		return true
	default:
		return false
	}
}

// String returns the canonical DecisionVerificationStatus wire value.
func (s DecisionVerificationStatus) String() string { return string(s) }

// DecisionVerificationEvidence identifies one underlying ledger record or
// paycheck observation matched during VerifyDecisionExecution.
type DecisionVerificationEvidence struct {
	RecordID    string `json:"recordId"`
	Date        string `json:"date"`
	Amount      USD    `json:"amount"`
	Description string `json:"description,omitempty"`
}

// UnmarshalJSON strictly decodes DecisionVerificationEvidence.
func (e *DecisionVerificationEvidence) UnmarshalJSON(raw []byte) error {
	var wire struct {
		RecordID    string  `json:"recordId"`
		Date        string  `json:"date"`
		Amount      USD     `json:"amount"`
		Description *string `json:"description,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	desc, err := decodeOptionalNonblankString("description", wire.Description)
	if err != nil {
		return err
	}
	*e = DecisionVerificationEvidence{
		RecordID:    wire.RecordID,
		Date:        wire.Date,
		Amount:      wire.Amount,
		Description: desc,
	}
	return nil
}

// Validate checks DecisionVerificationEvidence without mutating e.
func (e DecisionVerificationEvidence) Validate() error {
	if err := ValidateDocumentID(e.RecordID); err != nil {
		return contractjson.At("recordId", err)
	}
	if err := validateDocumentCivilDate(e.Date); err != nil {
		return contractjson.At("date", err)
	}
	if e.Amount.Cents() < 0 {
		return contractjson.At("amount", errors.New("amount must be greater than or equal to $0.00"))
	}
	if _, err := validateDecisionTextField("description", e.Description, false, DecisionVerificationMaxEvidenceDescriptionBytes); err != nil {
		return err
	}
	return nil
}

// DecisionVerificationItem reports the deterministic verification outcome,
// exact-cent expected/observed/variance balances, matched evidence, and
// diagnostic metadata for one DecisionRecord.
type DecisionVerificationItem struct {
	DecisionID     string                         `json:"decisionId"`
	Title          string                         `json:"title"`
	DecisionStatus DecisionStatus                 `json:"decisionStatus"`
	Status         DecisionVerificationStatus     `json:"status"`
	RuleKind       DecisionVerificationRuleKind   `json:"ruleKind,omitempty"`
	MatchMode      DecisionVerificationMatchMode  `json:"matchMode,omitempty"`
	WindowStart    string                         `json:"windowStart,omitempty"`
	WindowEnd      string                         `json:"windowEnd,omitempty"`
	ExpectedAmount Balance                        `json:"expectedAmount"`
	ObservedAmount Balance                        `json:"observedAmount"`
	Variance       Balance                        `json:"variance"`
	Evidence       []DecisionVerificationEvidence `json:"evidence"`
	DiagnosticCode string                         `json:"diagnosticCode,omitempty"`
	Message        string                         `json:"message"`
}

// UnmarshalJSON strictly decodes DecisionVerificationItem, rejecting unknown
// fields, duplicate keys, missing required fields, and nulls (including null
// evidence elements).
func (item *DecisionVerificationItem) UnmarshalJSON(raw []byte) error {
	var wire struct {
		DecisionID     string                         `json:"decisionId"`
		Title          string                         `json:"title"`
		DecisionStatus DecisionStatus                 `json:"decisionStatus"`
		Status         DecisionVerificationStatus     `json:"status"`
		RuleKind       *DecisionVerificationRuleKind  `json:"ruleKind,omitempty"`
		MatchMode      *DecisionVerificationMatchMode `json:"matchMode,omitempty"`
		WindowStart    *string                        `json:"windowStart,omitempty"`
		WindowEnd      *string                        `json:"windowEnd,omitempty"`
		ExpectedAmount Balance                        `json:"expectedAmount"`
		ObservedAmount Balance                        `json:"observedAmount"`
		Variance       Balance                        `json:"variance"`
		Evidence       json.RawMessage                `json:"evidence"`
		DiagnosticCode *string                        `json:"diagnosticCode,omitempty"`
		Message        string                         `json:"message"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var ruleKind DecisionVerificationRuleKind
	if wire.RuleKind != nil {
		if strings.TrimSpace(string(*wire.RuleKind)) == "" {
			return contractjson.At("ruleKind", errors.New("ruleKind must be nonblank when supplied"))
		}
		ruleKind = *wire.RuleKind
	}
	var matchMode DecisionVerificationMatchMode
	if wire.MatchMode != nil {
		if strings.TrimSpace(string(*wire.MatchMode)) == "" {
			return contractjson.At("matchMode", errors.New("matchMode must be nonblank when supplied"))
		}
		matchMode = *wire.MatchMode
	}
	windowStart, err := decodeOptionalNonblankString("windowStart", wire.WindowStart)
	if err != nil {
		return err
	}
	windowEnd, err := decodeOptionalNonblankString("windowEnd", wire.WindowEnd)
	if err != nil {
		return err
	}
	evidence, err := decodeStrictObjectSlice[DecisionVerificationEvidence](wire.Evidence)
	if err != nil {
		return contractjson.At("evidence", err)
	}
	diagCode, err := decodeOptionalNonblankString("diagnosticCode", wire.DiagnosticCode)
	if err != nil {
		return err
	}
	*item = DecisionVerificationItem{
		DecisionID:     wire.DecisionID,
		Title:          wire.Title,
		DecisionStatus: wire.DecisionStatus,
		Status:         wire.Status,
		RuleKind:       ruleKind,
		MatchMode:      matchMode,
		WindowStart:    windowStart,
		WindowEnd:      windowEnd,
		ExpectedAmount: wire.ExpectedAmount,
		ObservedAmount: wire.ObservedAmount,
		Variance:       wire.Variance,
		Evidence:       evidence,
		DiagnosticCode: diagCode,
		Message:        wire.Message,
	}
	return nil
}

// Validate checks DecisionVerificationItem invariants without mutating item.
func (item DecisionVerificationItem) Validate() error {
	if err := ValidateDecisionRecordID(item.DecisionID); err != nil {
		return contractjson.At("decisionId", err)
	}
	if _, err := validateDecisionTextField("title", item.Title, true, DecisionRecordMaxTitleBytes); err != nil {
		return err
	}
	if !item.DecisionStatus.IsValid() {
		return contractjson.At("decisionStatus", errors.New("decisionStatus must be proposed, approved, deferred, rejected, executed, or verified"))
	}
	if !item.Status.IsValid() {
		return contractjson.At("status", errors.New("status must be verified, partial, variance_exceeded, pending, overdue, insufficient_input, or not_applicable"))
	}
	if item.RuleKind != "" && !item.RuleKind.IsValid() {
		return contractjson.At("ruleKind", errors.New("ruleKind must be bank_posting, brokerage_flow, brokerage_trade, or paycheck_actuals"))
	}
	if item.MatchMode != "" && !item.MatchMode.IsValid() {
		return contractjson.At("matchMode", errors.New("matchMode must be single or aggregate"))
	}
	if item.WindowStart != "" {
		if err := validateDocumentCivilDate(item.WindowStart); err != nil {
			return contractjson.At("windowStart", err)
		}
	}
	if item.WindowEnd != "" {
		if err := validateDocumentCivilDate(item.WindowEnd); err != nil {
			return contractjson.At("windowEnd", err)
		}
		if item.WindowStart != "" && item.WindowEnd < item.WindowStart {
			return contractjson.At("windowEnd", errors.New("windowEnd must be on or after windowStart"))
		}
	}
	for i, ev := range item.Evidence {
		if err := ev.Validate(); err != nil {
			return contractjson.At("evidence", contractjson.At(strconv.Itoa(i), err))
		}
	}
	if item.DiagnosticCode != "" {
		if err := ValidateDocumentID(item.DiagnosticCode); err != nil {
			return contractjson.At("diagnosticCode", err)
		}
	}
	if _, err := validateDecisionTextField("message", item.Message, true, DecisionRecordMaxSummaryBytes); err != nil {
		return err
	}
	return nil
}

// DecisionVerificationSummary aggregates deterministic verification status
// counts across VerifyDecisionExecutionResult.Items.
type DecisionVerificationSummary struct {
	Total             int `json:"total"`
	Verified          int `json:"verified"`
	Partial           int `json:"partial"`
	VarianceExceeded  int `json:"varianceExceeded"`
	Pending           int `json:"pending"`
	Overdue           int `json:"overdue"`
	InsufficientInput int `json:"insufficientInput"`
	NotApplicable     int `json:"notApplicable"`
}

// UnmarshalJSON strictly decodes DecisionVerificationSummary.
func (s *DecisionVerificationSummary) UnmarshalJSON(raw []byte) error {
	type wire DecisionVerificationSummary
	return contractjson.Object(raw, (*wire)(s))
}

// Validate checks non-negative counts and exact total reconciliation on s.
func (s DecisionVerificationSummary) Validate() error {
	if s.Total < 0 {
		return contractjson.At("total", errors.New("total must be non-negative"))
	}
	if s.Verified < 0 {
		return contractjson.At("verified", errors.New("verified must be non-negative"))
	}
	if s.Partial < 0 {
		return contractjson.At("partial", errors.New("partial must be non-negative"))
	}
	if s.VarianceExceeded < 0 {
		return contractjson.At("varianceExceeded", errors.New("varianceExceeded must be non-negative"))
	}
	if s.Pending < 0 {
		return contractjson.At("pending", errors.New("pending must be non-negative"))
	}
	if s.Overdue < 0 {
		return contractjson.At("overdue", errors.New("overdue must be non-negative"))
	}
	if s.InsufficientInput < 0 {
		return contractjson.At("insufficientInput", errors.New("insufficientInput must be non-negative"))
	}
	if s.NotApplicable < 0 {
		return contractjson.At("notApplicable", errors.New("notApplicable must be non-negative"))
	}
	sum := s.Verified + s.Partial + s.VarianceExceeded + s.Pending + s.Overdue + s.InsufficientInput + s.NotApplicable
	if s.Total != sum {
		return contractjson.At("total", fmt.Errorf("total (%d) must equal sum of status counts (%d)", s.Total, sum))
	}
	return nil
}

// VerifyDecisionExecutionResult is the deterministic single-snapshot output of
// VerifyDecisionExecution.
type VerifyDecisionExecutionResult struct {
	AsOf           string                      `json:"asOf"`
	SnapshotDigest string                      `json:"snapshotDigest"`
	Items          []DecisionVerificationItem  `json:"items"`
	Summary        DecisionVerificationSummary `json:"summary"`
}

// UnmarshalJSON strictly decodes VerifyDecisionExecutionResult.
func (res *VerifyDecisionExecutionResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf           string                      `json:"asOf"`
		SnapshotDigest string                      `json:"snapshotDigest"`
		Items          json.RawMessage             `json:"items"`
		Summary        DecisionVerificationSummary `json:"summary"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	items, err := decodeStrictObjectSlice[DecisionVerificationItem](wire.Items)
	if err != nil {
		return contractjson.At("items", err)
	}
	*res = VerifyDecisionExecutionResult{
		AsOf:           wire.AsOf,
		SnapshotDigest: wire.SnapshotDigest,
		Items:          items,
		Summary:        wire.Summary,
	}
	return nil
}

// Validate checks VerifyDecisionExecutionResult invariants and reconciles
// Summary counts against Items.
func (res VerifyDecisionExecutionResult) Validate() error {
	if err := validateDocumentCivilDate(res.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	if err := validateDecisionSnapshotDigest(res.SnapshotDigest); err != nil {
		return err
	}
	var expected DecisionVerificationSummary
	for i, item := range res.Items {
		if err := item.Validate(); err != nil {
			return contractjson.At("items", contractjson.At(strconv.Itoa(i), err))
		}
		expected.Total++
		switch item.Status {
		case DecisionVerificationVerified:
			expected.Verified++
		case DecisionVerificationPartial:
			expected.Partial++
		case DecisionVerificationVarianceExceeded:
			expected.VarianceExceeded++
		case DecisionVerificationPending:
			expected.Pending++
		case DecisionVerificationOverdue:
			expected.Overdue++
		case DecisionVerificationInsufficientInput:
			expected.InsufficientInput++
		case DecisionVerificationNotApplicable:
			expected.NotApplicable++
		}
	}
	if err := res.Summary.Validate(); err != nil {
		return contractjson.At("summary", err)
	}
	if res.Summary != expected {
		return contractjson.At("summary", errors.New("summary counts must match items status distribution"))
	}
	return nil
}

func validateDecisionSnapshotDigest(digest string) error {
	if err := ValidateDocumentSHA256(digest); err != nil {
		return contractjson.At("snapshotDigest", fmt.Errorf("snapshotDigest must be exactly %d lowercase hexadecimal characters [0-9a-f]", DocumentSHA256HexLen))
	}
	return nil
}

func validateDecisionReceiptID(receiptID string) error {
	if receiptID == "" {
		return nil
	}
	if err := ValidateDocumentID(receiptID); err != nil {
		return contractjson.At("receiptId", err)
	}
	if len(receiptID) > DecisionRecordMaxReceiptIDBytes {
		return contractjson.At("receiptId", fmt.Errorf("receiptId must be at most %d UTF-8 bytes", DecisionRecordMaxReceiptIDBytes))
	}
	// ForecastReceipt.IntegrityDigest uses canonical "sha256:<64 lowercase hex>".
	// Allow that exact digest format without tripping the 256-bit raw hex key rule,
	// while still scanning every other receiptId value for secret material.
	if suffix, ok := strings.CutPrefix(receiptID, "sha256:"); ok && ValidateDocumentSHA256(suffix) == nil {
		return nil
	}
	if err := ValidateNoSecretMaterial("receiptId", receiptID); err != nil {
		return err
	}
	return nil
}

func validateDecisionSelectorID(field, value string) error {
	if err := ValidateDocumentID(value); err != nil {
		return contractjson.At(field, err)
	}
	if len(value) > DecisionVerificationMaxSelectorBytes {
		return contractjson.At(field, fmt.Errorf("%s must be at most %d UTF-8 bytes", field, DecisionVerificationMaxSelectorBytes))
	}
	if err := ValidateNoSecretMaterial(field, value); err != nil {
		return err
	}
	return nil
}

func validateDecisionTextField(field, raw string, required bool, maxBytes int) (string, error) {
	if raw == "" {
		if required {
			return "", contractjson.At(field, fmt.Errorf("%s must be nonblank", field))
		}
		return "", nil
	}
	if !utf8.ValidString(raw) {
		return "", contractjson.At(field, fmt.Errorf("%s must be valid UTF-8", field))
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) <= decisionSecretScanMaxBytes {
		if err := ValidateNoSecretMaterial(field, trimmed); err != nil {
			return "", err
		}
	}
	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", contractjson.At(field, fmt.Errorf("%s must not contain control characters", field))
	}
	if len(trimmed) == 0 {
		return "", contractjson.At(field, fmt.Errorf("%s must be nonblank", field))
	}
	if len(trimmed) > maxBytes {
		return "", contractjson.At(field, fmt.Errorf("%s must be at most %d UTF-8 bytes", field, maxBytes))
	}
	return trimmed, nil
}

func canonicalizeDecisionAlternatives(alternatives []DecisionAlternative) ([]DecisionAlternative, error) {
	if len(alternatives) > DecisionRecordMaxAlternatives {
		return nil, contractjson.At("alternatives", fmt.Errorf("alternatives exceeds maximum of %d entries", DecisionRecordMaxAlternatives))
	}
	if len(alternatives) == 0 {
		return []DecisionAlternative{}, nil
	}
	out := make([]DecisionAlternative, 0, len(alternatives))
	for i, alt := range alternatives {
		canon, err := alt.Canonical()
		if err != nil {
			return nil, contractjson.At("alternatives", contractjson.At(strconv.Itoa(i), err))
		}
		out = append(out, canon)
	}
	return slices.Clip(out), nil
}

func canonicalizeDecisionApprovedBy(approvedBy []string) ([]string, error) {
	if len(approvedBy) > DecisionRecordMaxApprovedBy {
		return nil, contractjson.At("approvedBy", fmt.Errorf("approvedBy exceeds maximum of %d entries", DecisionRecordMaxApprovedBy))
	}
	if len(approvedBy) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]struct{}, len(approvedBy))
	out := make([]string, 0, len(approvedBy))
	for i, entityID := range approvedBy {
		idx := strconv.Itoa(i)
		if err := ValidateDocumentID(entityID); err != nil {
			return nil, contractjson.At("approvedBy", contractjson.At(idx, err))
		}
		if err := ValidateNoSecretMaterial("", entityID); err != nil {
			return nil, contractjson.At("approvedBy", contractjson.At(idx, err))
		}
		if _, dup := seen[entityID]; dup {
			return nil, contractjson.At("approvedBy", contractjson.At(idx, fmt.Errorf("duplicate approvedBy entityId %q", entityID)))
		}
		seen[entityID] = struct{}{}
		out = append(out, entityID)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}
