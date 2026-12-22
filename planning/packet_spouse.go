package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// SpousePacketSchemaVersion is the current schemaVersion for SpousePacket
	// payloads in PacketExport/v1.
	SpousePacketSchemaVersion = 1

	// SpousePacketMaxPriorityDecisions bounds the spouse executive briefing to
	// at most 3 prioritized decisions (open proposed/approved DecisionRecords
	// supplemented up to 3 items by top OpportunityBrief items).
	SpousePacketMaxPriorityDecisions = 3

	// SpousePacketMaxDeadlineHighlights bounds the inline highlight list for
	// the 30-day deadline preview while Count always reflects the full window.
	SpousePacketMaxDeadlineHighlights = 5

	// SpousePacketDeadlineWindowDays is the inclusive forward lookahead in
	// calendar days from AsOf for the spouse briefing deadlines section.
	SpousePacketDeadlineWindowDays = 30

	// SpouseMandateStatusNotConfigured is emitted when no active
	// HouseholdMandate exists as of AsOf (or when the active ViewScope omits
	// household-mandate).
	SpouseMandateStatusNotConfigured = "not_configured"

	// Canonical SpousePriorityDecision source tokens.
	SpouseDecisionSourceRecord      = "decision_record"
	SpouseDecisionSourceOpportunity = "opportunity_brief"
)

// SpousePacketRequest configures a read-only single-snapshot SpousePacket
// executive briefing as of civil date AsOf under an optional ViewScope
// (defaulting to ViewScopeSpouse when omitted).
type SpousePacketRequest struct {
	AsOf                   string         `json:"asOf"`
	ViewScope              ViewScope      `json:"viewScope,omitempty"`
	Scenario               string         `json:"scenario,omitempty"`
	FromDate               string         `json:"fromDate,omitempty"`
	RealEstateMarketValues map[string]USD `json:"realEstateMarketValues,omitempty"`
}

// UnmarshalJSON strictly decodes a SpousePacketRequest JSON object, rejecting
// unknown fields, duplicate keys, missing required asOf, explicit null values,
// blank optional strings, invalid dates/ranges, and invalid viewScope values
// with RFC 6901 JSON Pointer errors.
func (r *SpousePacketRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                   string          `json:"asOf"`
		ViewScope              *ViewScope      `json:"viewScope,omitempty"`
		Scenario               *string         `json:"scenario,omitempty"`
		FromDate               *string         `json:"fromDate,omitempty"`
		RealEstateMarketValues json.RawMessage `json:"realEstateMarketValues,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var scope ViewScope
	if wire.ViewScope != nil {
		scope = *wire.ViewScope
	}
	scenario, err := decodeOtherAssetOptionalString("scenario", wire.Scenario)
	if err != nil {
		return err
	}
	fromDate, err := decodeOtherAssetOptionalString("fromDate", wire.FromDate)
	if err != nil {
		return err
	}
	marketValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	decoded := SpousePacketRequest{
		AsOf:                   wire.AsOf,
		ViewScope:              scope,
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

// EffectiveViewScope returns r.ViewScope, defaulting an omitted scope ("") to
// ViewScopeSpouse.
func (r SpousePacketRequest) EffectiveViewScope() ViewScope {
	if r.ViewScope == "" {
		return ViewScopeSpouse
	}
	return r.ViewScope
}

// Validate checks all SpousePacketRequest invariants without mutating r.
func (r SpousePacketRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a defensive copy with cloned maps.
func (r SpousePacketRequest) Canonical() (SpousePacketRequest, error) {
	if err := validateInsurancePolicyCivilDate("asOf", r.AsOf); err != nil {
		return SpousePacketRequest{}, contractjson.At("asOf", err)
	}
	if r.ViewScope != "" {
		if _, err := ParseViewScope(string(r.ViewScope)); err != nil {
			return SpousePacketRequest{}, err
		}
	}
	if r.Scenario != "" {
		if err := validScenarioID(r.Scenario); err != nil {
			return SpousePacketRequest{}, contractjson.At("scenario", err)
		}
	}
	if r.FromDate != "" {
		if err := validateInsurancePolicyCivilDate("fromDate", r.FromDate); err != nil {
			return SpousePacketRequest{}, contractjson.At("fromDate", err)
		}
		if r.FromDate >= r.AsOf {
			return SpousePacketRequest{}, contractjson.At("fromDate", fmt.Errorf("fromDate %s must be strictly before asOf %s", r.FromDate, r.AsOf))
		}
	}
	marketValues, err := validateRiskSlugUSDMap("realEstateMarketValues", r.RealEstateMarketValues)
	if err != nil {
		return SpousePacketRequest{}, err
	}
	return SpousePacketRequest{
		AsOf:                   r.AsOf,
		ViewScope:              r.ViewScope,
		Scenario:               r.Scenario,
		FromDate:               r.FromDate,
		RealEstateMarketValues: marketValues,
	}, nil
}

// SpouseBalanceSheetItem represents one visible household asset, cash source,
// or liability row in the SpousePacket balance sheet with a human-readable
// label and explicit known/unknown exact-cent valuation.
type SpouseBalanceSheetItem struct {
	Sleeve        string          `json:"sleeve"`
	Source        string          `json:"source"`
	ID            string          `json:"id"`
	Label         string          `json:"label"`
	Date          string          `json:"date,omitempty"`
	Native        *CurrencyAmount `json:"native,omitempty"`
	Value         Balance         `json:"value"`
	MissingReason string          `json:"missingReason,omitempty"`
}

// UnmarshalJSON strictly decodes a SpouseBalanceSheetItem JSON object.
func (i *SpouseBalanceSheetItem) UnmarshalJSON(raw []byte) error {
	type wire SpouseBalanceSheetItem
	return contractjson.Object(raw, (*wire)(i))
}

// SpouseBalanceSheet projects the canonical householdBalanceSheetAsOfTx result
// in exact integer USD cents with scope-filtered item rows (omitting raw
// bank-register destination IDs on restricted scopes while preserving exact-cent
// sleeve and net-worth parity).
type SpouseBalanceSheet struct {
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
	Items                []SpouseBalanceSheetItem       `json:"items"`
	MissingValuationRefs []string                       `json:"missingValuationRefs"`
}

// UnmarshalJSON strictly decodes a SpouseBalanceSheet JSON object.
func (b *SpouseBalanceSheet) UnmarshalJSON(raw []byte) error {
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
		Items                json.RawMessage                `json:"items"`
		MissingValuationRefs json.RawMessage                `json:"missingValuationRefs"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	items, err := decodeStrictSlice[SpouseBalanceSheetItem](wire.Items)
	if err != nil {
		return contractjson.At("items", err)
	}
	missingRefs, err := decodeStrictStringSlice(wire.MissingValuationRefs)
	if err != nil {
		return contractjson.At("missingValuationRefs", err)
	}
	if items == nil {
		items = []SpouseBalanceSheetItem{}
	}
	if missingRefs == nil {
		missingRefs = []string{}
	}
	*b = SpouseBalanceSheet{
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
		Items:                items,
		MissingValuationRefs: missingRefs,
	}
	return nil
}

// SpouseMandateSection summarizes EvaluateMandate 5-rule compliance status for
// the spouse executive briefing, or emits Configured=false with Status
// "not_configured" when no active HouseholdMandate exists as of AsOf.
type SpouseMandateSection struct {
	Configured          bool                      `json:"configured"`
	Status              string                    `json:"status"`
	Complete            bool                      `json:"complete"`
	AsOf                string                    `json:"asOf"`
	Month               string                    `json:"month,omitempty"`
	MandateRevision     Revision                  `json:"mandateRevision,omitempty"`
	MandateEffectiveAt  string                    `json:"mandateEffectiveAt,omitempty"`
	AlertMaterialityUSD *USD                      `json:"alertMaterialityUsd,omitempty"`
	TaxPriorityOrder    []string                  `json:"taxPriorityOrder"`
	FamilyPriorities    []string                  `json:"familyPriorities"`
	Summary             *MandateComplianceSummary `json:"summary,omitempty"`
	Rules               []MandateRuleEvaluation   `json:"rules"`
}

// UnmarshalJSON strictly decodes a SpouseMandateSection JSON object.
func (m *SpouseMandateSection) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Configured          bool                      `json:"configured"`
		Status              string                    `json:"status"`
		Complete            bool                      `json:"complete"`
		AsOf                string                    `json:"asOf"`
		Month               string                    `json:"month,omitempty"`
		MandateRevision     Revision                  `json:"mandateRevision,omitempty"`
		MandateEffectiveAt  string                    `json:"mandateEffectiveAt,omitempty"`
		AlertMaterialityUSD *USD                      `json:"alertMaterialityUsd,omitempty"`
		TaxPriorityOrder    json.RawMessage           `json:"taxPriorityOrder"`
		FamilyPriorities    json.RawMessage           `json:"familyPriorities"`
		Summary             *MandateComplianceSummary `json:"summary,omitempty"`
		Rules               json.RawMessage           `json:"rules"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	taxPriority, err := decodeStrictStringSlice(wire.TaxPriorityOrder)
	if err != nil {
		return contractjson.At("taxPriorityOrder", err)
	}
	familyPriorities, err := decodeStrictStringSlice(wire.FamilyPriorities)
	if err != nil {
		return contractjson.At("familyPriorities", err)
	}
	rules, err := decodeStrictSlice[MandateRuleEvaluation](wire.Rules)
	if err != nil {
		return contractjson.At("rules", err)
	}
	if taxPriority == nil {
		taxPriority = []string{}
	}
	if familyPriorities == nil {
		familyPriorities = []string{}
	}
	if rules == nil {
		rules = []MandateRuleEvaluation{}
	}
	*m = SpouseMandateSection{
		Configured:          wire.Configured,
		Status:              wire.Status,
		Complete:            wire.Complete,
		AsOf:                wire.AsOf,
		Month:               wire.Month,
		MandateRevision:     wire.MandateRevision,
		MandateEffectiveAt:  wire.MandateEffectiveAt,
		AlertMaterialityUSD: wire.AlertMaterialityUSD,
		TaxPriorityOrder:    taxPriority,
		FamilyPriorities:    familyPriorities,
		Summary:             wire.Summary,
		Rules:               rules,
	}
	return nil
}

// SpousePriorityDecision represents one of the top 2-3 executive priority
// decisions surfaced from open proposed/approved DecisionRecords and
// supplemented up to 3 items by top OpportunityBrief recommendations.
type SpousePriorityDecision struct {
	Source       string   `json:"source"`
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Summary      string   `json:"summary"`
	Status       string   `json:"status,omitempty"`
	Category     string   `json:"category,omitempty"`
	PriorityTier string   `json:"priorityTier,omitempty"`
	Rationale    string   `json:"rationale,omitempty"`
	EffectiveAt  string   `json:"effectiveAt,omitempty"`
	DueDate      string   `json:"dueDate,omitempty"`
	MetricKind   string   `json:"metricKind,omitempty"`
	MetricValue  *Balance `json:"metricValue,omitempty"`
	DetailOp     string   `json:"detailOp,omitempty"`
}

// UnmarshalJSON strictly decodes a SpousePriorityDecision JSON object.
func (d *SpousePriorityDecision) UnmarshalJSON(raw []byte) error {
	type wire SpousePriorityDecision
	return contractjson.Object(raw, (*wire)(d))
}

// SpouseDeadlinesSection summarizes the 30-day forward HouseholdDeadlines
// window with exact total counts, category counts, top highlights, and explicit
// missing-input diagnostics without exposing local document URIs or raw bank
// postings.
type SpouseDeadlinesSection struct {
	From             string                  `json:"from"`
	Through          string                  `json:"through"`
	AsOf             string                  `json:"asOf"`
	Complete         bool                    `json:"complete"`
	Count            int                     `json:"count"`
	OverdueCount     int                     `json:"overdueCount"`
	CriticalCount    int                     `json:"criticalCount"`
	CountsByCategory []DeadlineCategoryCount `json:"countsByCategory"`
	Highlights       []HouseholdDeadlineItem `json:"highlights"`
	MissingInputs    []string                `json:"missingInputs"`
}

// UnmarshalJSON strictly decodes a SpouseDeadlinesSection JSON object.
func (s *SpouseDeadlinesSection) UnmarshalJSON(raw []byte) error {
	var wire struct {
		From             string          `json:"from"`
		Through          string          `json:"through"`
		AsOf             string          `json:"asOf"`
		Complete         bool            `json:"complete"`
		Count            int             `json:"count"`
		OverdueCount     int             `json:"overdueCount"`
		CriticalCount    int             `json:"criticalCount"`
		CountsByCategory json.RawMessage `json:"countsByCategory"`
		Highlights       json.RawMessage `json:"highlights"`
		MissingInputs    json.RawMessage `json:"missingInputs"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	countsByCategory, err := decodeStrictSlice[DeadlineCategoryCount](wire.CountsByCategory)
	if err != nil {
		return contractjson.At("countsByCategory", err)
	}
	highlights, err := decodeStrictSlice[HouseholdDeadlineItem](wire.Highlights)
	if err != nil {
		return contractjson.At("highlights", err)
	}
	missingInputs, err := decodeStrictStringSlice(wire.MissingInputs)
	if err != nil {
		return contractjson.At("missingInputs", err)
	}
	if countsByCategory == nil {
		countsByCategory = []DeadlineCategoryCount{}
	}
	if highlights == nil {
		highlights = []HouseholdDeadlineItem{}
	}
	if missingInputs == nil {
		missingInputs = []string{}
	}
	*s = SpouseDeadlinesSection{
		From:             wire.From,
		Through:          wire.Through,
		AsOf:             wire.AsOf,
		Complete:         wire.Complete,
		Count:            wire.Count,
		OverdueCount:     wire.OverdueCount,
		CriticalCount:    wire.CriticalCount,
		CountsByCategory: countsByCategory,
		Highlights:       highlights,
		MissingInputs:    missingInputs,
	}
	return nil
}

// SpousePacket is the deterministic read-only 1-page spouse executive briefing
// packet unifying exact-cent Household Balance Sheet, 7-term NetWorthBridge
// waterfall, EvaluateMandate 5-rule compliance status, top 2-3 priority
// decisions, and 30-day HouseholdDeadlines inside a single read-only snapshot.
type SpousePacket struct {
	SchemaVersion     int                      `json:"schemaVersion"`
	AsOf              string                   `json:"asOf"`
	Scenario          string                   `json:"scenario,omitempty"`
	ScopeMeta         ScopeProjectionMeta      `json:"scopeMeta"`
	Completeness      GraphCompleteness        `json:"completeness"`
	BalanceSheet      SpouseBalanceSheet       `json:"balanceSheet"`
	NetWorthBridge    NetWorthBridgeResult     `json:"netWorthBridge"`
	Mandate           SpouseMandateSection     `json:"mandate"`
	PriorityDecisions []SpousePriorityDecision `json:"priorityDecisions"`
	Deadlines         SpouseDeadlinesSection   `json:"deadlines"`
}

// UnmarshalJSON strictly decodes a SpousePacket JSON object.
func (p *SpousePacket) UnmarshalJSON(raw []byte) error {
	var wire struct {
		SchemaVersion     int                    `json:"schemaVersion"`
		AsOf              string                 `json:"asOf"`
		Scenario          string                 `json:"scenario,omitempty"`
		ScopeMeta         ScopeProjectionMeta    `json:"scopeMeta"`
		Completeness      GraphCompleteness      `json:"completeness"`
		BalanceSheet      SpouseBalanceSheet     `json:"balanceSheet"`
		NetWorthBridge    NetWorthBridgeResult   `json:"netWorthBridge"`
		Mandate           SpouseMandateSection   `json:"mandate"`
		PriorityDecisions json.RawMessage        `json:"priorityDecisions"`
		Deadlines         SpouseDeadlinesSection `json:"deadlines"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	decisions, err := decodeStrictSlice[SpousePriorityDecision](wire.PriorityDecisions)
	if err != nil {
		return contractjson.At("priorityDecisions", err)
	}
	if decisions == nil {
		decisions = []SpousePriorityDecision{}
	}
	*p = SpousePacket{
		SchemaVersion:     wire.SchemaVersion,
		AsOf:              wire.AsOf,
		Scenario:          wire.Scenario,
		ScopeMeta:         wire.ScopeMeta,
		Completeness:      wire.Completeness,
		BalanceSheet:      wire.BalanceSheet,
		NetWorthBridge:    wire.NetWorthBridge,
		Mandate:           wire.Mandate,
		PriorityDecisions: decisions,
		Deadlines:         wire.Deadlines,
	}
	return nil
}

// BuildSpousePacket constructs a deterministic, scope-enforced SpousePacket
// inside one read-only h.db.View snapshot, defaulting ViewScope to
// ViewScopeSpouse when omitted.
func (h *Household) BuildSpousePacket(
	ctx context.Context,
	req SpousePacketRequest,
) (SpousePacket, error) {
	canon, err := req.Canonical()
	if err != nil {
		return SpousePacket{}, err
	}
	scope := canon.EffectiveViewScope()
	res, err := transaction(ctx, h.db.View, func(tx household.Reader) (SpousePacket, error) {
		return buildSpousePacketTx(ctx, tx, canon)
	})
	if err != nil {
		return SpousePacket{}, SanitizeErrorForScope(scope, err)
	}
	return res, nil
}

// buildSpousePacketTx builds a SpousePacket inside an existing read-only
// household transaction so unified packet dispatchers can reuse one consistent
// snapshot without opening a second transaction.
func buildSpousePacketTx(
	ctx context.Context,
	tx household.Reader,
	req SpousePacketRequest,
) (SpousePacket, error) {
	if err := ctx.Err(); err != nil {
		return SpousePacket{}, err
	}
	if tx == nil {
		return SpousePacket{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return SpousePacket{}, err
	}
	scope, err := ResolveViewScope(canon.ViewScope, ViewScopeSpouse)
	if err != nil {
		return SpousePacket{}, err
	}
	res, err := assembleSpousePacketTx(ctx, tx, canon, scope)
	if err != nil {
		return SpousePacket{}, SanitizeErrorForScope(scope, err)
	}
	return res, nil
}

func assembleSpousePacketTx(
	ctx context.Context,
	tx household.Reader,
	req SpousePacketRequest,
	scope ViewScope,
) (SpousePacket, error) {
	scopeMeta, err := NewScopeProjectionMeta(scope)
	if err != nil {
		return SpousePacket{}, err
	}

	// (a) Household Balance Sheet as of AsOf (never substituting purchase price).
	rawBS, err := householdBalanceSheetAsOfTx(ctx, tx, req.AsOf, req.RealEstateMarketValues)
	if err != nil {
		return SpousePacket{}, err
	}
	labels, err := loadSpouseBalanceSheetLabelsTx(ctx, tx, req.AsOf)
	if err != nil {
		return SpousePacket{}, err
	}
	balanceSheet := projectSpouseBalanceSheet(rawBS, labels, scope)

	completenessMissing := slices.Clone(balanceSheet.MissingValuationRefs)
	if len(rawBS.Accounts) == 0 && len(completenessMissing) == 0 {
		completenessMissing = []string{"no-observed-accounts"}
	}
	if completenessMissing == nil {
		completenessMissing = []string{}
	}
	completeness := GraphCompleteness{
		Complete:      balanceSheet.Complete && len(completenessMissing) == 0,
		MissingInputs: completenessMissing,
	}

	// (b) NetWorthBridge 7-term waterfall.
	bridgeReq, err := resolveSpouseBridgeRequestTx(tx, req, scope)
	if err != nil {
		return SpousePacket{}, err
	}
	var bridge NetWorthBridgeResult
	if scope == ViewScopeInsuranceBroker {
		bridge = redactedInsuranceBrokerBridge(bridgeReq, balanceSheet.MissingValuationRefs)
	} else {
		bridge, err = netWorthBridgeTx(ctx, tx, bridgeReq)
		if err != nil {
			return SpousePacket{}, err
		}
		bridge = sanitizeBridgeForScope(bridge, scope)
	}

	// (c) EvaluateMandate 5-rule compliance status (or explicit not_configured).
	mandate, err := buildSpouseMandateSectionTx(ctx, tx, req, scope)
	if err != nil {
		return SpousePacket{}, err
	}

	// (d) Top 2-3 Priority Decisions (open proposed/approved DecisionRecords
	// supplemented up to 3 items by top OpportunityBrief recommendations).
	decisions, err := buildSpousePriorityDecisionsTx(ctx, tx, req, scope)
	if err != nil {
		return SpousePacket{}, err
	}

	// (e) 30-day HouseholdDeadlines count and highlights.
	deadlines, err := buildSpouseDeadlinesSectionTx(ctx, tx, req, scope)
	if err != nil {
		return SpousePacket{}, err
	}

	return SpousePacket{
		SchemaVersion:     SpousePacketSchemaVersion,
		AsOf:              req.AsOf,
		Scenario:          req.Scenario,
		ScopeMeta:         scopeMeta,
		Completeness:      completeness,
		BalanceSheet:      balanceSheet,
		NetWorthBridge:    bridge,
		Mandate:           mandate,
		PriorityDecisions: decisions,
		Deadlines:         deadlines,
	}, nil
}

type spouseBalanceSheetLabels struct {
	investNames   map[string]string
	propertyNames map[string]string
	otherNames    map[string]string
	otherKinds    map[string]OtherAssetKind
}

func loadSpouseBalanceSheetLabelsTx(
	ctx context.Context,
	tx household.Reader,
	asOf string,
) (spouseBalanceSheetLabels, error) {
	if err := ctx.Err(); err != nil {
		return spouseBalanceSheetLabels{}, err
	}
	out := spouseBalanceSheetLabels{
		investNames:   make(map[string]string),
		propertyNames: make(map[string]string),
		otherNames:    make(map[string]string),
		otherKinds:    make(map[string]OtherAssetKind),
	}

	if err := scanInvestmentAccounts(tx, func(d InvestmentAccountDetail) error {
		if d.Account.Name != "" {
			out.investNames[d.Account.ID] = d.Account.Name
		}
		return nil
	}); err != nil {
		return out, err
	}

	sq := storage.AsOfQuery{EffectiveDate: asOf}
	propRecords, err := realEstatePropertiesAsOfTx(tx, sq, nil, RealEstatePropertyFilter{IncludeArchived: true})
	if err != nil {
		return out, err
	}
	for _, rec := range propRecords {
		if rec.Property.Name != "" {
			out.propertyNames[rec.Property.ID] = rec.Property.Name
		}
	}

	otherRecords, err := ScanAsOf[OtherAsset](
		tx,
		otherAssetRevisionCollection,
		nil,
		AsOfQuery{EffectiveDate: asOf},
		OtherAssetSchemaVersion,
		nil,
	)
	if err != nil {
		return out, err
	}
	for _, rec := range otherRecords {
		if rec.Envelope.Payload.Name != "" {
			out.otherNames[rec.Envelope.Payload.ID] = rec.Envelope.Payload.Name
		}
		out.otherKinds[rec.Envelope.Payload.ID] = rec.Envelope.Payload.Kind
	}

	return out, nil
}

func projectSpouseBalanceSheet(
	bs MonthlyCloseBalanceSheet,
	labels spouseBalanceSheetLabels,
	scope ViewScope,
) SpouseBalanceSheet {
	if scope == ViewScopeInsuranceBroker {
		return projectInsuranceBrokerBalanceSheet(bs, labels)
	}
	allowBankRegister := ScopeAllowsBankRegister(scope)
	items := make([]SpouseBalanceSheetItem, 0, len(bs.Accounts))
	for _, acct := range bs.Accounts {
		if acct.Source == "bank-register" && !allowBankRegister {
			continue
		}
		var nativeCopy *CurrencyAmount
		if acct.Native != nil {
			cp := *acct.Native
			nativeCopy = &cp
		}
		items = append(items, SpouseBalanceSheetItem{
			Sleeve:        acct.Sleeve,
			Source:        acct.Source,
			ID:            acct.ID,
			Label:         spouseBalanceSheetItemLabel(acct, labels),
			Date:          acct.Date,
			Native:        nativeCopy,
			Value:         acct.Value,
			MissingReason: acct.MissingReason,
		})
	}

	missingRefs := sanitizeMissingRefsForScope(bs.MissingValuationRefs, scope)

	return SpouseBalanceSheet{
		AsOf:                 bs.AsOf,
		Currency:             bs.Currency,
		Complete:             bs.Complete,
		KnownAssets:          bs.KnownAssets,
		KnownLiabilities:     bs.KnownLiabilities,
		KnownNetWorth:        bs.KnownNetWorth,
		NetWorth:             bs.NetWorth,
		Cash:                 bs.Cash,
		Investments:          bs.Investments,
		Debt:                 bs.Debt,
		RealEstate:           bs.RealEstate,
		OtherAssets:          bs.OtherAssets,
		Items:                items,
		MissingValuationRefs: missingRefs,
	}
}

func projectInsuranceBrokerBalanceSheet(
	bs MonthlyCloseBalanceSheet,
	labels spouseBalanceSheetLabels,
) SpouseBalanceSheet {
	items := make([]SpouseBalanceSheetItem, 0)
	visibleOtherIDs := make(map[string]bool)
	var (
		knownAssetsCents int64
		reKnownCents     int64
		reCount          int
		reMissing        int
		otherKnownCents  int64
		otherCount       int
		otherMissing     int
	)
	for _, acct := range bs.Accounts {
		switch acct.Source {
		case "real-estate":
			reCount++
			if v, ok := acct.Value.Value(); ok {
				reKnownCents += v.Cents()
				knownAssetsCents += v.Cents()
			} else {
				reMissing++
			}
		case "other-asset":
			kind, hasKind := labels.otherKinds[acct.ID]
			if !hasKind || !ScopeAllowsOtherAsset(ViewScopeInsuranceBroker, kind) {
				continue
			}
			visibleOtherIDs[acct.ID] = true
			otherCount++
			if v, ok := acct.Value.Value(); ok {
				otherKnownCents += v.Cents()
				knownAssetsCents += v.Cents()
			} else {
				otherMissing++
			}
		default:
			continue
		}
		var nativeCopy *CurrencyAmount
		if acct.Native != nil {
			cp := *acct.Native
			nativeCopy = &cp
		}
		items = append(items, SpouseBalanceSheetItem{
			Sleeve:        acct.Sleeve,
			Source:        acct.Source,
			ID:            acct.ID,
			Label:         spouseBalanceSheetItemLabel(acct, labels),
			Date:          acct.Date,
			Native:        nativeCopy,
			Value:         acct.Value,
			MissingReason: acct.MissingReason,
		})
	}

	reSleeve := MonthlyCloseBalanceSheetSleeve{
		KnownTotal:   USDFromCents(reKnownCents),
		AccountCount: reCount,
		MissingCount: reMissing,
		Complete:     reMissing == 0,
	}
	if reMissing == 0 {
		reSleeve.Total = KnownBalance(USDFromCents(reKnownCents))
	}

	otherSleeve := MonthlyCloseBalanceSheetSleeve{
		KnownTotal:   USDFromCents(otherKnownCents),
		AccountCount: otherCount,
		MissingCount: otherMissing,
		Complete:     otherMissing == 0,
	}
	if otherMissing == 0 {
		otherSleeve.Total = KnownBalance(USDFromCents(otherKnownCents))
	}

	missingRefs := make([]string, 0)
	for _, ref := range bs.MissingValuationRefs {
		if strings.HasPrefix(ref, "property:") {
			missingRefs = append(missingRefs, ref)
		} else if id, ok := strings.CutPrefix(ref, "other-asset:"); ok && visibleOtherIDs[id] {
			missingRefs = append(missingRefs, ref)
		}
	}

	// Omitted financial domains (cash, investments, debt) must never be reported
	// as $0.00 or complete=true under insurance_broker scope.
	omittedSleeve := MonthlyCloseBalanceSheetSleeve{
		Complete: false,
	}
	return SpouseBalanceSheet{
		AsOf:                 bs.AsOf,
		Currency:             bs.Currency,
		Complete:             false,
		KnownAssets:          USDFromCents(knownAssetsCents),
		KnownLiabilities:     USD{},
		KnownNetWorth:        USDFromCents(knownAssetsCents),
		NetWorth:             Balance{},
		Cash:                 omittedSleeve,
		Investments:          omittedSleeve,
		Debt:                 omittedSleeve,
		RealEstate:           reSleeve,
		OtherAssets:          otherSleeve,
		Items:                items,
		MissingValuationRefs: missingRefs,
	}
}

func redactedInsuranceBrokerBridge(req NetWorthBridgeRequest, visibleMissing []string) NetWorthBridgeResult {
	missing := make([]string, 0, len(visibleMissing))
	for _, ref := range visibleMissing {
		missing = append(missing, "closing:"+ref)
	}
	return NetWorthBridgeResult{
		FromDate:         req.FromDate,
		ToDate:           req.ToDate,
		Currency:         "USD",
		ReconciledToCent: true,
		MissingInputs:    missing,
	}
}

func spouseBalanceSheetItemLabel(acct MonthlyCloseBalanceSheetAccount, labels spouseBalanceSheetLabels) string {
	switch acct.Source {
	case "budget-opening":
		if acct.ID == "household-cash" {
			return "Household Cash"
		}
	case "invest":
		if name := labels.investNames[acct.ID]; name != "" {
			return name
		}
	case "lender-loan":
		return acct.ID
	case "lender-escrow":
		return acct.ID + " Escrow"
	case "real-estate":
		if name := labels.propertyNames[acct.ID]; name != "" {
			return name
		}
	case "other-asset":
		if name := labels.otherNames[acct.ID]; name != "" {
			return name
		}
	}
	return acct.ID
}

func sanitizeMissingRefsForScope(refs []string, scope ViewScope) []string {
	if len(refs) == 0 {
		return []string{}
	}
	if ScopeAllowsBankRegister(scope) {
		return slices.Clone(refs)
	}
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		out = append(out, sanitizeBankRegisterToken(ref))
	}
	slices.Sort(out)
	out = slices.Compact(out)
	return out
}

func sanitizeBankRegisterToken(token string) string {
	const prefix = "bank-register:"
	if strings.HasPrefix(token, prefix) {
		return "bank-register"
	}
	if idx := strings.Index(token, ":"+prefix); idx >= 0 {
		return token[:idx+1] + "bank-register"
	}
	return token
}

func sanitizeBridgeForScope(bridge NetWorthBridgeResult, scope ViewScope) NetWorthBridgeResult {
	if ScopeAllowsBankRegister(scope) {
		return bridge
	}
	bridge.MissingInputs = sanitizeMissingRefsForScope(bridge.MissingInputs, scope)
	return bridge
}

func resolveSpouseBridgeRequestTx(
	tx household.Reader,
	req SpousePacketRequest,
	scope ViewScope,
) (NetWorthBridgeRequest, error) {
	if req.FromDate != "" {
		fromMarketValues, err := filterActiveRealEstateMarketValuesTx(tx, req.FromDate, req.RealEstateMarketValues)
		if err != nil {
			return NetWorthBridgeRequest{}, err
		}
		return NetWorthBridgeRequest{
			FromDate:                   req.FromDate,
			ToDate:                     req.AsOf,
			FromRealEstateMarketValues: fromMarketValues,
			ToRealEstateMarketValues:   req.RealEstateMarketValues,
		}, nil
	}

	// Prefer the latest two active MonthlyClose records whose monthEnd <= AsOf
	// when monthly-close records are permitted under scope.
	if ScopeAllowsAuditDomain(scope, "monthly-close") {
		closedMonths, err := listRecentClosedMonthsTx(tx)
		if err != nil {
			return NetWorthBridgeRequest{}, err
		}
		eligible := make([]string, 0, 2)
		for _, month := range closedMonths {
			_, monthEnd, err := monthlyCloseMonthBounds(month)
			if err != nil {
				return NetWorthBridgeRequest{}, err
			}
			if monthEnd <= req.AsOf {
				eligible = append(eligible, month)
				if len(eligible) == 2 {
					break
				}
			}
		}
		if len(eligible) == 2 {
			return NetWorthBridgeRequest{
				FromCloseMonth: eligible[1],
				ToCloseMonth:   eligible[0],
			}, nil
		}
	}

	fromDate, err := spouseDefaultBridgeFromDate(req.AsOf)
	if err != nil {
		return NetWorthBridgeRequest{}, err
	}
	fromMarketValues, err := filterActiveRealEstateMarketValuesTx(tx, fromDate, req.RealEstateMarketValues)
	if err != nil {
		return NetWorthBridgeRequest{}, err
	}
	return NetWorthBridgeRequest{
		FromDate:                   fromDate,
		ToDate:                     req.AsOf,
		FromRealEstateMarketValues: fromMarketValues,
		ToRealEstateMarketValues:   req.RealEstateMarketValues,
	}, nil
}

func spouseDefaultBridgeFromDate(asOf string) (string, error) {
	asOfTime, ok := parseGregorianDate(asOf)
	if !ok {
		return "", contractjson.At("asOf", errors.New("expected Gregorian date YYYY-MM-DD for asOf"))
	}
	firstOfMonth := time.Date(asOfTime.Year(), asOfTime.Month(), 1, 0, 0, 0, 0, time.UTC)
	priorMonthEnd := firstOfMonth.AddDate(0, 0, -1)
	if priorMonthEnd.Year() < monthlyCloseMinCivilYear {
		if asOf > "1900-01-01" {
			return "1900-01-01", nil
		}
		return "", contractjson.At("asOf", errors.New("asOf must be after 1900-01-01 when fromDate is omitted"))
	}
	return priorMonthEnd.Format(time.DateOnly), nil
}

func filterActiveRealEstateMarketValuesTx(
	tx household.Reader,
	asOf string,
	marketValues map[string]USD,
) (map[string]USD, error) {
	if len(marketValues) == 0 {
		return nil, nil
	}
	sq := storage.AsOfQuery{EffectiveDate: asOf}
	propRecords, err := realEstatePropertiesAsOfTx(tx, sq, nil, RealEstatePropertyFilter{IncludeArchived: true})
	if err != nil {
		return nil, err
	}
	activeIDs := make(map[string]bool, len(propRecords))
	for _, rec := range propRecords {
		prop := rec.Property
		if prop.Archived || prop.PurchaseDate > asOf {
			continue
		}
		activeIDs[prop.ID] = true
	}
	filtered := make(map[string]USD, len(marketValues))
	for id, val := range marketValues {
		if activeIDs[id] {
			filtered[id] = val
		}
	}
	if len(filtered) == 0 {
		return nil, nil
	}
	return filtered, nil
}

func buildSpouseMandateSectionTx(
	ctx context.Context,
	tx household.Reader,
	req SpousePacketRequest,
	scope ViewScope,
) (SpouseMandateSection, error) {
	unconfigured := SpouseMandateSection{
		Configured:       false,
		Status:           SpouseMandateStatusNotConfigured,
		Complete:         false,
		AsOf:             req.AsOf,
		TaxPriorityOrder: []string{},
		FamilyPriorities: []string{},
		Rules:            []MandateRuleEvaluation{},
	}
	if !ScopeAllowsAuditDomain(scope, "household-mandate") {
		return unconfigured, nil
	}
	evalRes, err := evaluateMandateTx(ctx, tx, EvaluateMandateRequest{
		AsOf:                   req.AsOf,
		RealEstateMarketValues: req.RealEstateMarketValues,
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return unconfigured, nil
		}
		return SpouseMandateSection{}, err
	}
	mat := evalRes.AlertMaterialityUSD
	summary := evalRes.Summary
	taxPriority := slices.Clone(evalRes.TaxPriorityOrder)
	if taxPriority == nil {
		taxPriority = []string{}
	}
	familyPriorities := slices.Clone(evalRes.FamilyPriorities)
	if familyPriorities == nil {
		familyPriorities = []string{}
	}
	rules := slices.Clone(evalRes.Rules)
	if rules == nil {
		rules = []MandateRuleEvaluation{}
	}
	return SpouseMandateSection{
		Configured:          true,
		Status:              evalRes.OverallStatus,
		Complete:            evalRes.Complete,
		AsOf:                evalRes.AsOf,
		Month:               evalRes.Month,
		MandateRevision:     evalRes.MandateRevision,
		MandateEffectiveAt:  evalRes.MandateEffectiveAt,
		AlertMaterialityUSD: &mat,
		TaxPriorityOrder:    taxPriority,
		FamilyPriorities:    familyPriorities,
		Summary:             &summary,
		Rules:               rules,
	}, nil
}

func spouseDecisionStatusRank(status DecisionStatus) int {
	switch status {
	case DecisionStatusProposed:
		return 0
	case DecisionStatusApproved:
		return 1
	default:
		return 2
	}
}

func buildSpousePriorityDecisionsTx(
	ctx context.Context,
	tx household.Reader,
	req SpousePacketRequest,
	scope ViewScope,
) ([]SpousePriorityDecision, error) {
	out := make([]SpousePriorityDecision, 0, SpousePacketMaxPriorityDecisions)
	seenIDs := make(map[string]struct{}, SpousePacketMaxPriorityDecisions)

	if ScopeAllowsAuditDomain(scope, "decision-record") {
		records, err := listDecisionRecordsAsOfTx(tx, req.AsOf)
		if err != nil {
			return nil, err
		}
		open := make([]VersionedEnvelope[DecisionRecord], 0, len(records))
		for _, env := range records {
			if env.Status != EnvelopeStatusActive {
				continue
			}
			rec := env.Payload
			if rec.Status != DecisionStatusProposed && rec.Status != DecisionStatusApproved {
				continue
			}
			if !ScopeAllowsDecisionRecord(scope, rec.Category) {
				continue
			}
			open = append(open, env)
		}
		slices.SortFunc(open, func(a, b VersionedEnvelope[DecisionRecord]) int {
			if c := cmp.Compare(spouseDecisionStatusRank(a.Payload.Status), spouseDecisionStatusRank(b.Payload.Status)); c != 0 {
				return c
			}
			// Most recently effective open decision first, then deterministic ID ascending.
			if c := strings.Compare(b.EffectiveAt, a.EffectiveAt); c != 0 {
				return c
			}
			return strings.Compare(a.Payload.ID, b.Payload.ID)
		})
		allowRationale := ScopeAllowsDecisionRationale(scope)
		for _, env := range open {
			if len(out) >= SpousePacketMaxPriorityDecisions {
				break
			}
			rec := env.Payload
			item := SpousePriorityDecision{
				Source:      SpouseDecisionSourceRecord,
				ID:          rec.ID,
				Title:       rec.Title,
				Summary:     rec.Summary,
				Status:      string(rec.Status),
				Category:    string(rec.Category),
				EffectiveAt: env.EffectiveAt,
			}
			if allowRationale {
				item.Rationale = rec.Rationale
			}
			out = append(out, item)
			seenIDs[rec.ID] = struct{}{}
		}
	}

	if len(out) < SpousePacketMaxPriorityDecisions && (scope == ViewScopeFull || scope == ViewScopeSpouse) {
		brief, err := opportunityBriefTx(ctx, tx, OpportunityBriefRequest{
			AsOf:     req.AsOf,
			Scenario: req.Scenario,
		})
		if err != nil {
			return nil, err
		}
		for _, opp := range brief.Opportunities {
			if len(out) >= SpousePacketMaxPriorityDecisions {
				break
			}
			if _, dup := seenIDs[opp.ID]; dup {
				continue
			}
			metricVal := opp.Metric.Value
			out = append(out, SpousePriorityDecision{
				Source:       SpouseDecisionSourceOpportunity,
				ID:           opp.ID,
				Title:        opp.Title,
				Summary:      opp.Summary,
				Category:     opp.Section,
				PriorityTier: opp.PriorityTier,
				DueDate:      opp.Date,
				MetricKind:   opp.Metric.Kind,
				MetricValue:  &metricVal,
				DetailOp:     opp.DetailOp,
			})
			seenIDs[opp.ID] = struct{}{}
		}
	}

	return out, nil
}

func spouseDeadlineThroughDate(asOf string) (string, error) {
	asOfTime, ok := parseGregorianDate(asOf)
	if !ok {
		return "", contractjson.At("asOf", errors.New("expected Gregorian date YYYY-MM-DD for asOf"))
	}
	through := asOfTime.AddDate(0, 0, SpousePacketDeadlineWindowDays)
	if through.Year() > householdDeadlinesMaxCivilYear {
		return "2199-12-31", nil
	}
	return through.Format(time.DateOnly), nil
}

func scopeAllowsSpouseDeadlineCategory(scope ViewScope, category string) bool {
	switch scope {
	case ViewScopeFull, ViewScopeSpouse, ViewScopeExecutor:
		return true
	case ViewScopeCPA:
		switch category {
		case DeadlineCategoryEstimatedTax,
			DeadlineCategoryRMD,
			DeadlineCategoryEquityVesting,
			DeadlineCategoryPropertyTax,
			DeadlineCategoryLLCFiling:
			return true
		default:
			return false
		}
	case ViewScopeEstateAttorney:
		switch category {
		case DeadlineCategoryDocumentExpiration,
			DeadlineCategoryEstateReview,
			DeadlineCategoryInsuranceRenewal,
			DeadlineCategoryPropertyTax,
			DeadlineCategoryLLCFiling:
			return true
		default:
			return false
		}
	case ViewScopeInsuranceBroker:
		return category == DeadlineCategoryInsuranceRenewal || category == DeadlineCategoryOpenEnrollment
	default:
		return false
	}
}

func buildSpouseDeadlinesSectionTx(
	ctx context.Context,
	tx household.Reader,
	req SpousePacketRequest,
	scope ViewScope,
) (SpouseDeadlinesSection, error) {
	through, err := spouseDeadlineThroughDate(req.AsOf)
	if err != nil {
		return SpouseDeadlinesSection{}, err
	}

	allowedCats := make([]string, 0, len(CanonicalDeadlineCategories()))
	for _, cat := range CanonicalDeadlineCategories() {
		if scopeAllowsSpouseDeadlineCategory(scope, cat) {
			allowedCats = append(allowedCats, cat)
		}
	}

	dlRes, err := householdDeadlinesTx(ctx, tx, HouseholdDeadlinesRequest{
		From:       req.AsOf,
		Through:    through,
		AsOf:       req.AsOf,
		Categories: allowedCats,
		Scenario:   req.Scenario,
	})
	if err != nil {
		return SpouseDeadlinesSection{}, err
	}

	filtered := dlRes.Deadlines
	if scope.IsRestricted() && len(filtered) > 0 {
		filtered, err = filterDeadlinesForScopeTx(ctx, tx, req.AsOf, scope, filtered)
		if err != nil {
			return SpouseDeadlinesSection{}, err
		}
	}

	overdueCount := 0
	criticalCount := 0
	catCounts := make(map[string]int)
	for _, item := range filtered {
		if item.Status == DeadlineStatusOverdue {
			overdueCount++
		}
		if item.Severity == DeadlineSeverityCritical {
			criticalCount++
		}
		catCounts[item.Category]++
	}
	countsCopy := make([]DeadlineCategoryCount, 0, len(catCounts))
	for _, cat := range CanonicalDeadlineCategories() {
		if n := catCounts[cat]; n > 0 {
			countsCopy = append(countsCopy, DeadlineCategoryCount{Category: cat, Count: n})
		}
	}

	highlights := filtered
	if len(highlights) > SpousePacketMaxDeadlineHighlights {
		highlights = highlights[:SpousePacketMaxDeadlineHighlights]
	}
	highlightsCopy := make([]HouseholdDeadlineItem, len(highlights))
	copy(highlightsCopy, highlights)

	missingCopy := slices.Clone(dlRes.MissingInputs)
	if missingCopy == nil {
		missingCopy = []string{}
	}

	return SpouseDeadlinesSection{
		From:             dlRes.From,
		Through:          dlRes.Through,
		AsOf:             dlRes.AsOf,
		Complete:         dlRes.Complete,
		Count:            len(filtered),
		OverdueCount:     overdueCount,
		CriticalCount:    criticalCount,
		CountsByCategory: countsCopy,
		Highlights:       highlightsCopy,
		MissingInputs:    missingCopy,
	}, nil
}

func filterDeadlinesForScopeTx(
	ctx context.Context,
	tx household.Reader,
	asOf string,
	scope ViewScope,
	items []HouseholdDeadlineItem,
) ([]HouseholdDeadlineItem, error) {
	needDocs := false
	for _, item := range items {
		if item.Source == "document_ref" {
			needDocs = true
			break
		}
	}
	var allowedDocs map[string]bool
	if needDocs {
		docs, err := loadActiveDocumentsForDeadlines(ctx, tx, asOf)
		if err != nil {
			return nil, err
		}
		allowedDocs = make(map[string]bool, len(docs))
		for _, doc := range docs {
			if ScopeAllowsDocumentRef(scope, doc.Kind, doc.POAType) {
				allowedDocs[doc.ID] = true
			}
		}
	}
	out := make([]HouseholdDeadlineItem, 0, len(items))
	for _, item := range items {
		switch item.Source {
		case "document_ref":
			if !allowedDocs[item.SourceID] {
				continue
			}
		case "estate_instrument":
			if !ScopeAllowsEstateInstrument(scope, EstateInstrumentKind(item.Subtype)) {
				continue
			}
		}
		out = append(out, item)
	}
	return out, nil
}
