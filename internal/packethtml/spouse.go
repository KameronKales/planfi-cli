package packethtml

import (
	"cmp"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/planning"
)

//go:embed assets/spouse.html
var spousePacketDocument string

var spousePacketTemplate = template.Must(template.New("spouse-packet").Parse(spousePacketDocument))

// SpousePrintMaxHoldingRows caps the inline Key Holdings & Liabilities summary
// table so a populated household (e.g., 100 holdings) stays on a single printed
// executive briefing page alongside the Net Worth Bridge, Mandate Compliance,
// Priority Decisions, and 30-Day Deadlines sections.
const SpousePrintMaxHoldingRows = 6

// spousePrintMaxFamilyPriorities caps inline family priority pills in print so
// large priority lists stay compact on a single page.
const spousePrintMaxFamilyPriorities = 4

// SpouseSleeveCard holds one sleeve summary card in the Spouse HTML template.
type SpouseSleeveCard struct {
	Key           string
	Label         string
	PolicyOmitted bool
	Total         BalanceDisplay
	KnownTotal    string
	AccountCount  int
	MissingCount  int
}

// SpouseBalanceItemRow holds one holding or liability row in the Spouse HTML template.
type SpouseBalanceItemRow struct {
	Source            string
	ID                string
	Label             string
	SleeveLabel       string
	Date              string
	SecuredPropertyID string
	Value             BalanceDisplay
	MissingReason     string
}

// SpouseBalanceSheetDoc holds the Balance Sheet view model for the Spouse HTML template.
type SpouseBalanceSheetDoc struct {
	Currency          string
	HasPolicyOmitted  bool
	NetWorth          BalanceDisplay
	KnownNetWorth     BalanceDisplay
	KnownAssets       BalanceDisplay
	KnownLiabilities  BalanceDisplay
	Sleeves           []SpouseSleeveCard
	SummaryItems      []SpouseBalanceItemRow
	OverflowItems     []SpouseBalanceItemRow
	TotalItemCount    int
	SummaryItemCount  int
	OverflowItemCount int
}

// SpouseBridgeDoc holds the Net Worth Bridge view model for the Spouse HTML template.
type SpouseBridgeDoc struct {
	Available            bool
	PolicyOmitted        bool
	UnavailableReason    string
	FromDate             string
	ToDate               string
	FromCloseMonth       string
	ToCloseMonth         string
	ReconciledToCent     bool
	OpeningNetWorth      BalanceDisplay
	ClosingNetWorth      BalanceDisplay
	NetWorthChange       BalanceDisplay
	KnownOpeningNetWorth string
	KnownClosingNetWorth string
	NetCashSavings       string
	MarketReturn         string
	MarketReturnNote     string
	DebtPrincipalPaydown string
	AssetValuationDelta  string
	TaxesAndFees         string
	UnexplainedResidual  string
	MissingInputs        []string
}

// SpouseMandateRuleRow holds one mandate rule evaluation row in the Spouse HTML template.
type SpouseMandateRuleRow struct {
	RuleID              string
	Label               string
	StatusLabel         string
	BadgeClass          string
	ObservedDisplay     string
	ObservedUnavailable bool
	TargetDisplay       string
	TargetUnavailable   bool
	Message             string
}

// SpouseMandatePriorityPill holds one family priority pill in the Spouse HTML template.
type SpouseMandatePriorityPill struct {
	Text          string
	PrintOverflow bool
}

// SpouseMandateDoc holds the Mandate section view model for the Spouse HTML template.
type SpouseMandateDoc struct {
	Configured              bool
	PolicyOmitted           bool
	Status                  string
	StatusLabel             string
	StatusBadgeClass        string
	SummaryLine             string
	FamilyPriorities        []SpouseMandatePriorityPill
	PrintOmittedPriorityCnt int
	Rules                   []SpouseMandateRuleRow
}

// SpouseDecisionCard holds one priority decision card in the Spouse HTML template.
type SpouseDecisionCard struct {
	Source           string
	SourceLabel      string
	SourceBadgeClass string
	ID               string
	Title            string
	Summary          string
	StatusLabel      string
	StatusBadgeClass string
	Category         string
	Rationale        string
	DueDate          string
	HasMetric        bool
	MetricLabel      string
	MetricValue      BalanceDisplay
}

// SpouseDeadlineRow holds one upcoming deadline row in the Spouse HTML template.
type SpouseDeadlineRow struct {
	ID          string
	DueDate     string
	Category    string
	Severity    string
	BadgeClass  string
	Title       string
	Description string
	HasAmount   bool
	Amount      BalanceDisplay
}

// SpouseDeadlinesDoc holds the 30-day deadlines view model for the Spouse HTML template.
type SpouseDeadlinesDoc struct {
	From             string
	Through          string
	Count            int
	OverdueCount     int
	CriticalCount    int
	CountsByCategory []planning.DeadlineCategoryCount
	Highlights       []SpouseDeadlineRow
	MissingInputs    []string
}

// SpouseDoc is the deterministic template view model for spouse.html.
type SpouseDoc struct {
	AsOf                        string
	EngineVersion               string
	Scenario                    string
	ViewScope                   string
	PolicyOmittedDomains        []string
	AuthorizationBoundaryNotice string
	Complete                    bool
	HasPolicyOmitted            bool
	MissingInputs               []string
	BalanceSheet                SpouseBalanceSheetDoc
	Bridge                      SpouseBridgeDoc
	Mandate                     SpouseMandateDoc
	PriorityDecisions           []SpouseDecisionCard
	Deadlines                   SpouseDeadlinesDoc
}

// RenderSpouse renders a self-contained, CSP-hardened offline HTML 1-page
// Spouse Executive Briefing packet into w. All dynamic strings are strictly
// auto-escaped by html/template with zero inline scripts and zero external
// resources. Identical packet and engineVersion inputs always produce
// byte-identical HTML.
func RenderSpouse(w io.Writer, packet planning.SpousePacket, engineVersion string) error {
	if w == nil {
		return errors.New("spouse packet html writer is required")
	}
	doc := BuildSpouseDoc(packet, engineVersion)
	return spousePacketTemplate.Execute(w, doc)
}

// BuildSpouseDoc constructs the deterministic template model for spouse.html.
func BuildSpouseDoc(packet planning.SpousePacket, engineVersion string) SpouseDoc {
	bsHTML := mapSpouseBalanceSheetHTML(packet.BalanceSheet)
	return SpouseDoc{
		AsOf:                        packet.AsOf,
		EngineVersion:               strings.TrimSpace(engineVersion),
		Scenario:                    packet.Scenario,
		ViewScope:                   string(packet.ScopeMeta.ViewScope),
		PolicyOmittedDomains:        packet.ScopeMeta.PolicyOmittedDomains,
		AuthorizationBoundaryNotice: packet.ScopeMeta.AuthorizationBoundaryNotice,
		Complete:                    packet.Completeness.Complete,
		HasPolicyOmitted:            bsHTML.HasPolicyOmitted || packet.NetWorthBridge.PolicyOmitted,
		MissingInputs:               packet.Completeness.MissingInputs,
		BalanceSheet:                bsHTML,
		Bridge:                      mapSpouseBridgeHTML(packet.NetWorthBridge),
		Mandate:                     mapSpouseMandateHTML(packet.Mandate),
		PriorityDecisions:           mapSpouseDecisionsHTML(packet.PriorityDecisions),
		Deadlines:                   mapSpouseDeadlinesHTML(packet.Deadlines),
	}
}

func mapSpouseBalanceSheetHTML(bs planning.SpouseBalanceSheet) SpouseBalanceSheetDoc {
	sleeves := []SpouseSleeveCard{
		mapSpouseSleeveCard(planning.BalanceSheetSleeveCash, "Cash", bs.Cash),
		mapSpouseSleeveCard(planning.BalanceSheetSleeveInvestments, "Investments", bs.Investments),
		mapSpouseSleeveCard(planning.BalanceSheetSleeveDebt, "Debt", bs.Debt),
		mapSpouseSleeveCard(planning.BalanceSheetSleeveRealEstate, "Real Estate", bs.RealEstate),
		mapSpouseSleeveCard(planning.BalanceSheetSleeveOtherAssets, "Other Assets", bs.OtherAssets),
	}
	hasPolicyOmitted := bs.Cash.PolicyOmitted ||
		bs.Investments.PolicyOmitted ||
		bs.Debt.PolicyOmitted ||
		bs.RealEstate.PolicyOmitted ||
		bs.OtherAssets.PolicyOmitted

	summaryItems, overflowItems := partitionSpouseBalanceSheetItems(bs.Items, SpousePrintMaxHoldingRows)
	return SpouseBalanceSheetDoc{
		Currency:          bs.Currency,
		HasPolicyOmitted:  hasPolicyOmitted,
		NetWorth:          formatBalance(bs.NetWorth, ""),
		KnownNetWorth:     formatBalance(bs.KnownNetWorth, ""),
		KnownAssets:       formatBalance(bs.KnownAssets, ""),
		KnownLiabilities:  formatBalance(bs.KnownLiabilities, ""),
		Sleeves:           sleeves,
		SummaryItems:      summaryItems,
		OverflowItems:     overflowItems,
		TotalItemCount:    len(bs.Items),
		SummaryItemCount:  len(summaryItems),
		OverflowItemCount: len(overflowItems),
	}
}

func partitionSpouseBalanceSheetItems(
	items []planning.SpouseBalanceSheetItem,
	limit int,
) (summary []SpouseBalanceItemRow, overflow []SpouseBalanceItemRow) {
	if len(items) == 0 {
		return nil, nil
	}
	toRow := func(it planning.SpouseBalanceSheetItem) SpouseBalanceItemRow {
		reason := it.MissingReason
		if reason == "policy-omitted" {
			reason = "Balance omitted by scope policy"
		}
		return SpouseBalanceItemRow{
			Source:            it.Source,
			ID:                it.ID,
			Label:             it.Label,
			SleeveLabel:       spouseSleeveDisplayLabel(it.Sleeve),
			Date:              it.Date,
			SecuredPropertyID: it.SecuredPropertyID,
			Value:             formatBalance(it.Value, reason),
			MissingReason:     reason,
		}
	}
	if len(items) <= limit {
		summary = make([]SpouseBalanceItemRow, len(items))
		for i, it := range items {
			summary[i] = toRow(it)
		}
		return summary, nil
	}

	// Deterministic representative selection:
	// 1. Always surface unvalued items first so missing valuations remain visible.
	// 2. Fill remaining slots by largest absolute exact-cent magnitude descending,
	//    tie-broken by original canonical order.
	type rankedItem struct {
		idx      int
		unvalued bool
		absCents uint64
	}
	ranked := make([]rankedItem, len(items))
	for i, it := range items {
		v, known := it.Value.Value()
		var abs uint64
		if known {
			c := v.Cents()
			if c < 0 {
				abs = uint64(-c)
			} else {
				abs = uint64(c)
			}
		}
		ranked[i] = rankedItem{
			idx:      i,
			unvalued: !known,
			absCents: abs,
		}
	}
	slices.SortFunc(ranked, func(a, b rankedItem) int {
		if a.unvalued != b.unvalued {
			if a.unvalued {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(b.absCents, a.absCents); c != 0 {
			return c
		}
		return cmp.Compare(a.idx, b.idx)
	})
	selected := make([]bool, len(items))
	for i := 0; i < limit && i < len(ranked); i++ {
		selected[ranked[i].idx] = true
	}

	summary = make([]SpouseBalanceItemRow, 0, limit)
	overflow = make([]SpouseBalanceItemRow, 0, len(items)-limit)
	for i, it := range items {
		if selected[i] {
			summary = append(summary, toRow(it))
		} else {
			overflow = append(overflow, toRow(it))
		}
	}
	return summary, overflow
}

func mapSpouseSleeveCard(key, label string, s planning.SpouseBalanceSheetSleeve) SpouseSleeveCard {
	knownStr := "Unavailable"
	if v, ok := s.KnownTotal.Value(); ok {
		knownStr = formatUSD(v)
	}
	return SpouseSleeveCard{
		Key:           key,
		Label:         label,
		PolicyOmitted: s.PolicyOmitted,
		Total:         formatBalance(s.Total, ""),
		KnownTotal:    knownStr,
		AccountCount:  s.AccountCount,
		MissingCount:  s.MissingCount,
	}
}

func spouseSleeveDisplayLabel(sleeve string) string {
	switch sleeve {
	case planning.BalanceSheetSleeveCash:
		return "Cash"
	case planning.BalanceSheetSleeveInvestments:
		return "Investments"
	case planning.BalanceSheetSleeveDebt:
		return "Debt"
	case planning.BalanceSheetSleeveRealEstate:
		return "Real Estate"
	case planning.BalanceSheetSleeveOtherAssets:
		return "Other Assets"
	default:
		return sleeve
	}
}

func mapSpouseBridgeHTML(b planning.SpouseNetWorthBridge) SpouseBridgeDoc {
	if !b.Available || b.Result == nil {
		reason := b.UnavailableReason
		if reason == "" {
			reason = "Net worth bridge is unavailable under the active scope policy."
		}
		return SpouseBridgeDoc{
			Available:         false,
			PolicyOmitted:     b.PolicyOmitted,
			UnavailableReason: reason,
			FromDate:          b.FromDate,
			ToDate:            b.ToDate,
		}
	}
	res := b.Result
	var mrParts []string
	if res.MarketReturnBreakdown.RecordedDividends.Cents() != 0 {
		mrParts = append(mrParts, "Dividends "+formatSignedUSD(res.MarketReturnBreakdown.RecordedDividends))
	}
	if res.MarketReturnBreakdown.RecordedInterest.Cents() != 0 {
		mrParts = append(mrParts, "Interest "+formatSignedUSD(res.MarketReturnBreakdown.RecordedInterest))
	}
	if len(mrParts) > 0 {
		mrParts = append(mrParts, "Price/Other "+formatSignedUSD(res.MarketReturnBreakdown.PriceAndOtherReturn))
	}
	return SpouseBridgeDoc{
		Available:            true,
		FromDate:             res.FromDate,
		ToDate:               res.ToDate,
		FromCloseMonth:       res.FromCloseMonth,
		ToCloseMonth:         res.ToCloseMonth,
		ReconciledToCent:     res.ReconciledToCent,
		OpeningNetWorth:      formatBalance(res.OpeningNetWorth, ""),
		ClosingNetWorth:      formatBalance(res.ClosingNetWorth, ""),
		NetWorthChange:       formatSpouseSignedBalance(res.NetWorthChange),
		KnownOpeningNetWorth: formatUSD(res.KnownOpeningNetWorth),
		KnownClosingNetWorth: formatUSD(res.KnownClosingNetWorth),
		NetCashSavings:       formatSignedUSD(res.NetCashSavings),
		MarketReturn:         formatSignedUSD(res.MarketReturn),
		MarketReturnNote:     strings.Join(mrParts, " · "),
		DebtPrincipalPaydown: formatSignedUSD(res.DebtPrincipalPaydown),
		AssetValuationDelta:  formatSignedUSD(res.AssetValuationDelta),
		TaxesAndFees:         formatUSD(res.TaxesAndFees),
		UnexplainedResidual:  formatSignedUSD(res.UnexplainedResidual),
		MissingInputs:        res.MissingInputs,
	}
}

func formatSpouseSignedBalance(b planning.Balance) BalanceDisplay {
	if v, ok := b.Value(); ok {
		return BalanceDisplay{
			Display: formatSignedUSD(v),
			Known:   true,
		}
	}
	return BalanceDisplay{
		Display: "Unavailable",
		Known:   false,
	}
}

func mapSpouseMandateHTML(m planning.SpouseMandateSection) SpouseMandateDoc {
	if m.PolicyOmitted {
		return SpouseMandateDoc{
			Configured:       false,
			PolicyOmitted:    true,
			Status:           planning.SpouseMandateStatusPolicyOmitted,
			StatusLabel:      "Unavailable (policy)",
			StatusBadgeClass: "badge-muted",
		}
	}
	if !m.Configured {
		return SpouseMandateDoc{
			Configured:       false,
			Status:           planning.SpouseMandateStatusNotConfigured,
			StatusLabel:      "Not configured",
			StatusBadgeClass: "badge-muted",
		}
	}
	statusLabel, badgeClass := spouseMandateBadge(m.Status)
	summaryLine := fmt.Sprintf("Evaluated as of %s (month %s)", m.AsOf, m.Month)
	if m.Summary != nil {
		summaryLine = fmt.Sprintf(
			"%d pass · %d warn · %d breach · %d incomplete · %d N/A (month %s)",
			m.Summary.PassCount,
			m.Summary.WarnCount,
			m.Summary.BreachCount,
			m.Summary.IncompleteCount,
			m.Summary.NotApplicableCount,
			m.Month,
		)
	}
	priorities := make([]SpouseMandatePriorityPill, 0, len(m.FamilyPriorities))
	omittedPriorities := 0
	for i, text := range m.FamilyPriorities {
		overflow := i >= spousePrintMaxFamilyPriorities
		if overflow {
			omittedPriorities++
		}
		priorities = append(priorities, SpouseMandatePriorityPill{
			Text:          text,
			PrintOverflow: overflow,
		})
	}
	rules := make([]SpouseMandateRuleRow, 0, len(m.Rules))
	for _, r := range m.Rules {
		rLabel, rBadge := spouseMandateBadge(r.Status)
		obsDisp, obsUnavail := formatSpouseMandateValue(r.ObservedUSD, r.ObservedBps)
		tgtDisp, tgtUnavail := formatSpouseMandateValue(r.TargetUSD, r.TargetBps)
		rules = append(rules, SpouseMandateRuleRow{
			RuleID:              r.RuleID,
			Label:               spouseMandateRuleLabel(r.RuleID),
			StatusLabel:         rLabel,
			BadgeClass:          rBadge,
			ObservedDisplay:     obsDisp,
			ObservedUnavailable: obsUnavail,
			TargetDisplay:       tgtDisp,
			TargetUnavailable:   tgtUnavail,
			Message:             r.Message,
		})
	}
	return SpouseMandateDoc{
		Configured:              true,
		Status:                  m.Status,
		StatusLabel:             statusLabel,
		StatusBadgeClass:        badgeClass,
		SummaryLine:             summaryLine,
		FamilyPriorities:        priorities,
		PrintOmittedPriorityCnt: omittedPriorities,
		Rules:                   rules,
	}
}

func formatSpouseMandateValue(bal planning.Balance, bps *int) (string, bool) {
	if v, ok := bal.Value(); ok {
		return formatUSD(v), false
	}
	if bps != nil {
		return formatSpouseBpsPercent(*bps), false
	}
	return "Unavailable", true
}

func formatSpouseBpsPercent(bps int) string {
	sign := ""
	if bps < 0 {
		sign = "-"
		bps = -bps
	}
	return fmt.Sprintf("%s%d.%02d%%", sign, bps/100, bps%100)
}

func spouseMandateRuleLabel(ruleID string) string {
	switch ruleID {
	case planning.MandateRuleCashReserve:
		return "Cash Reserve"
	case planning.MandateRuleMonthlyInvestTarget:
		return "Monthly Invest Target"
	case planning.MandateRuleAllocationTargets:
		return "Allocation Targets"
	case planning.MandateRuleMaxSingleStock:
		return "Max Single Stock"
	case planning.MandateRuleUmbrellaCoverage:
		return "Umbrella Coverage"
	default:
		return ruleID
	}
}

func spouseMandateBadge(status string) (string, string) {
	switch status {
	case planning.MandateStatusPass:
		return "Pass", "badge-ok"
	case planning.MandateStatusWarn:
		return "Warn", "badge-warn"
	case planning.MandateStatusBreach:
		return "Breach", "badge-danger"
	case planning.MandateStatusIncomplete:
		return "Incomplete", "badge-warn"
	case planning.MandateStatusNotApplicable:
		return "N/A", "badge-muted"
	case planning.SpouseMandateStatusNotConfigured:
		return "Not configured", "badge-muted"
	case planning.SpouseMandateStatusPolicyOmitted:
		return "Unavailable (policy)", "badge-muted"
	default:
		return status, "badge-muted"
	}
}

func mapSpouseDecisionsHTML(decisions []planning.SpousePriorityDecision) []SpouseDecisionCard {
	out := make([]SpouseDecisionCard, 0, len(decisions))
	for _, d := range decisions {
		srcLabel := "Decision"
		srcClass := "badge-accent"
		statusLabel := d.Status
		statusClass := "badge-info"
		if d.Source == planning.SpouseDecisionSourceOpportunity {
			srcLabel = "Opportunity"
			srcClass = "badge-info"
			statusLabel = d.PriorityTier
			statusClass = "badge-warn"
		} else if d.Status == string(planning.DecisionStatusProposed) {
			statusClass = "badge-warn"
		} else if d.Status == string(planning.DecisionStatusApproved) {
			statusClass = "badge-ok"
		}
		card := SpouseDecisionCard{
			Source:           d.Source,
			SourceLabel:      srcLabel,
			SourceBadgeClass: srcClass,
			ID:               d.ID,
			Title:            d.Title,
			Summary:          d.Summary,
			StatusLabel:      statusLabel,
			StatusBadgeClass: statusClass,
			Category:         d.Category,
			Rationale:        d.Rationale,
			DueDate:          d.DueDate,
		}
		if d.MetricValue != nil {
			card.HasMetric = true
			card.MetricLabel = d.MetricKind
			if card.MetricLabel == "" {
				card.MetricLabel = "Impact"
			}
			card.MetricValue = formatBalance(*d.MetricValue, "")
		}
		out = append(out, card)
	}
	return out
}

func mapSpouseDeadlinesHTML(dl planning.SpouseDeadlinesSection) SpouseDeadlinesDoc {
	highlights := make([]SpouseDeadlineRow, 0, len(dl.Highlights))
	for _, h := range dl.Highlights {
		badge := "badge-info"
		switch h.Severity {
		case planning.DeadlineSeverityCritical:
			badge = "badge-danger"
		case planning.DeadlineSeverityWarning:
			badge = "badge-warn"
		}
		row := SpouseDeadlineRow{
			ID:          h.ID,
			DueDate:     h.DueDate,
			Category:    h.Category,
			Severity:    h.Severity,
			BadgeClass:  badge,
			Title:       h.Title,
			Description: h.Description,
		}
		if _, known := h.Amount.Value(); known {
			row.HasAmount = true
			row.Amount = formatBalance(h.Amount, "")
		}
		highlights = append(highlights, row)
	}
	return SpouseDeadlinesDoc{
		From:             dl.From,
		Through:          dl.Through,
		Count:            dl.Count,
		OverdueCount:     dl.OverdueCount,
		CriticalCount:    dl.CriticalCount,
		CountsByCategory: dl.CountsByCategory,
		Highlights:       highlights,
		MissingInputs:    dl.MissingInputs,
	}
}
