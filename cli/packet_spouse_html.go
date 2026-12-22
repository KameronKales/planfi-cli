package cli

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

//go:embed packet_assets/spouse.html
var spousePacketDocument string

var spousePacketTemplate = template.Must(template.New("spouse-packet").Parse(spousePacketDocument))

// spousePrintMaxHoldingRows caps the inline Key Holdings & Liabilities summary
// table so a populated household (e.g., 100 holdings) stays on a single printed
// executive briefing page alongside the Net Worth Bridge, Mandate Compliance,
// Priority Decisions, and 30-Day Deadlines sections.
const spousePrintMaxHoldingRows = 6

// spousePrintMaxFamilyPriorities caps inline family priority pills in print so
// large priority lists stay compact on a single page.
const spousePrintMaxFamilyPriorities = 4

type spouseSleeveHTMLCard struct {
	Key           string
	Label         string
	PolicyOmitted bool
	Total         reviewDigestBalance
	KnownTotal    string
	AccountCount  int
	MissingCount  int
}

type spouseBalanceItemHTMLRow struct {
	Source            string
	ID                string
	Label             string
	SleeveLabel       string
	Date              string
	SecuredPropertyID string
	Value             reviewDigestBalance
	MissingReason     string
}

type spouseBalanceSheetHTML struct {
	Currency          string
	HasPolicyOmitted  bool
	NetWorth          reviewDigestBalance
	KnownNetWorth     reviewDigestBalance
	KnownAssets       reviewDigestBalance
	KnownLiabilities  reviewDigestBalance
	Sleeves           []spouseSleeveHTMLCard
	SummaryItems      []spouseBalanceItemHTMLRow
	OverflowItems     []spouseBalanceItemHTMLRow
	TotalItemCount    int
	SummaryItemCount  int
	OverflowItemCount int
}

type spouseBridgeHTML struct {
	Available            bool
	PolicyOmitted        bool
	UnavailableReason    string
	FromDate             string
	ToDate               string
	FromCloseMonth       string
	ToCloseMonth         string
	ReconciledToCent     bool
	OpeningNetWorth      reviewDigestBalance
	ClosingNetWorth      reviewDigestBalance
	NetWorthChange       reviewDigestBalance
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

type spouseMandateRuleHTMLRow struct {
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

type spouseMandatePriorityPill struct {
	Text          string
	PrintOverflow bool
}

type spouseMandateHTML struct {
	Configured              bool
	PolicyOmitted           bool
	Status                  string
	StatusLabel             string
	StatusBadgeClass        string
	SummaryLine             string
	FamilyPriorities        []spouseMandatePriorityPill
	PrintOmittedPriorityCnt int
	Rules                   []spouseMandateRuleHTMLRow
}

type spouseDecisionHTMLCard struct {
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
	MetricValue      reviewDigestBalance
}

type spouseDeadlineHTMLRow struct {
	ID          string
	DueDate     string
	Category    string
	Severity    string
	BadgeClass  string
	Title       string
	Description string
	HasAmount   bool
	Amount      reviewDigestBalance
}

type spouseDeadlinesHTML struct {
	From             string
	Through          string
	Count            int
	OverdueCount     int
	CriticalCount    int
	CountsByCategory []planning.DeadlineCategoryCount
	Highlights       []spouseDeadlineHTMLRow
	MissingInputs    []string
}

type spousePacketHTMLDoc struct {
	AsOf                        string
	Scenario                    string
	ViewScope                   string
	PolicyOmittedDomains        []string
	AuthorizationBoundaryNotice string
	Complete                    bool
	HasPolicyOmitted            bool
	MissingInputs               []string
	BalanceSheet                spouseBalanceSheetHTML
	Bridge                      spouseBridgeHTML
	Mandate                     spouseMandateHTML
	PriorityDecisions           []spouseDecisionHTMLCard
	Deadlines                   spouseDeadlinesHTML
}

// RenderSpousePacketHTML renders a self-contained, CSP-hardened offline HTML
// 1-page Spouse Executive Briefing packet. All dynamic strings are strictly
// auto-escaped by html/template with zero inline scripts and zero external
// resources.
func RenderSpousePacketHTML(w io.Writer, packet planning.SpousePacket) error {
	if w == nil {
		return errors.New("spouse packet html writer is required")
	}
	doc := buildSpousePacketHTMLDoc(packet)
	return spousePacketTemplate.Execute(w, doc)
}

func buildSpousePacketHTMLDoc(packet planning.SpousePacket) spousePacketHTMLDoc {
	bsHTML := mapSpouseBalanceSheetHTML(packet.BalanceSheet)
	return spousePacketHTMLDoc{
		AsOf:                        packet.AsOf,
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

func mapSpouseBalanceSheetHTML(bs planning.SpouseBalanceSheet) spouseBalanceSheetHTML {
	sleeves := []spouseSleeveHTMLCard{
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

	summaryItems, overflowItems := partitionSpouseBalanceSheetItems(bs.Items, spousePrintMaxHoldingRows)
	return spouseBalanceSheetHTML{
		Currency:          bs.Currency,
		HasPolicyOmitted:  hasPolicyOmitted,
		NetWorth:          formatReviewBalance(bs.NetWorth, ""),
		KnownNetWorth:     formatReviewBalance(bs.KnownNetWorth, ""),
		KnownAssets:       formatReviewBalance(bs.KnownAssets, ""),
		KnownLiabilities:  formatReviewBalance(bs.KnownLiabilities, ""),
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
) (summary []spouseBalanceItemHTMLRow, overflow []spouseBalanceItemHTMLRow) {
	if len(items) == 0 {
		return nil, nil
	}
	toRow := func(it planning.SpouseBalanceSheetItem) spouseBalanceItemHTMLRow {
		reason := it.MissingReason
		if reason == "policy-omitted" {
			reason = "Balance omitted by scope policy"
		}
		return spouseBalanceItemHTMLRow{
			Source:            it.Source,
			ID:                it.ID,
			Label:             it.Label,
			SleeveLabel:       spouseSleeveDisplayLabel(it.Sleeve),
			Date:              it.Date,
			SecuredPropertyID: it.SecuredPropertyID,
			Value:             formatReviewBalance(it.Value, reason),
			MissingReason:     reason,
		}
	}
	if len(items) <= limit {
		summary = make([]spouseBalanceItemHTMLRow, len(items))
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

	summary = make([]spouseBalanceItemHTMLRow, 0, limit)
	overflow = make([]spouseBalanceItemHTMLRow, 0, len(items)-limit)
	for i, it := range items {
		if selected[i] {
			summary = append(summary, toRow(it))
		} else {
			overflow = append(overflow, toRow(it))
		}
	}
	return summary, overflow
}

func mapSpouseSleeveCard(key, label string, s planning.SpouseBalanceSheetSleeve) spouseSleeveHTMLCard {
	knownStr := "Unavailable"
	if v, ok := s.KnownTotal.Value(); ok {
		knownStr = formatReviewUSD(v)
	}
	return spouseSleeveHTMLCard{
		Key:           key,
		Label:         label,
		PolicyOmitted: s.PolicyOmitted,
		Total:         formatReviewBalance(s.Total, ""),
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

func mapSpouseBridgeHTML(b planning.SpouseNetWorthBridge) spouseBridgeHTML {
	if !b.Available || b.Result == nil {
		reason := b.UnavailableReason
		if reason == "" {
			reason = "Net worth bridge is unavailable under the active scope policy."
		}
		return spouseBridgeHTML{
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
		mrParts = append(mrParts, "Dividends "+formatReviewSignedUSD(res.MarketReturnBreakdown.RecordedDividends))
	}
	if res.MarketReturnBreakdown.RecordedInterest.Cents() != 0 {
		mrParts = append(mrParts, "Interest "+formatReviewSignedUSD(res.MarketReturnBreakdown.RecordedInterest))
	}
	if len(mrParts) > 0 {
		mrParts = append(mrParts, "Price/Other "+formatReviewSignedUSD(res.MarketReturnBreakdown.PriceAndOtherReturn))
	}
	return spouseBridgeHTML{
		Available:            true,
		FromDate:             res.FromDate,
		ToDate:               res.ToDate,
		FromCloseMonth:       res.FromCloseMonth,
		ToCloseMonth:         res.ToCloseMonth,
		ReconciledToCent:     res.ReconciledToCent,
		OpeningNetWorth:      formatReviewBalance(res.OpeningNetWorth, ""),
		ClosingNetWorth:      formatReviewBalance(res.ClosingNetWorth, ""),
		NetWorthChange:       formatSpouseSignedBalance(res.NetWorthChange),
		KnownOpeningNetWorth: formatReviewUSD(res.KnownOpeningNetWorth),
		KnownClosingNetWorth: formatReviewUSD(res.KnownClosingNetWorth),
		NetCashSavings:       formatReviewSignedUSD(res.NetCashSavings),
		MarketReturn:         formatReviewSignedUSD(res.MarketReturn),
		MarketReturnNote:     strings.Join(mrParts, " · "),
		DebtPrincipalPaydown: formatReviewSignedUSD(res.DebtPrincipalPaydown),
		AssetValuationDelta:  formatReviewSignedUSD(res.AssetValuationDelta),
		TaxesAndFees:         formatReviewUSD(res.TaxesAndFees),
		UnexplainedResidual:  formatReviewSignedUSD(res.UnexplainedResidual),
		MissingInputs:        res.MissingInputs,
	}
}

func formatSpouseSignedBalance(b planning.Balance) reviewDigestBalance {
	if v, ok := b.Value(); ok {
		return reviewDigestBalance{
			Display: formatReviewSignedUSD(v),
			Known:   true,
		}
	}
	return reviewDigestBalance{
		Display: "Unavailable",
		Known:   false,
	}
}

func mapSpouseMandateHTML(m planning.SpouseMandateSection) spouseMandateHTML {
	if m.PolicyOmitted {
		return spouseMandateHTML{
			Configured:       false,
			PolicyOmitted:    true,
			Status:           planning.SpouseMandateStatusPolicyOmitted,
			StatusLabel:      "Unavailable (policy)",
			StatusBadgeClass: "badge-muted",
		}
	}
	if !m.Configured {
		return spouseMandateHTML{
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
	priorities := make([]spouseMandatePriorityPill, 0, len(m.FamilyPriorities))
	omittedPriorities := 0
	for i, text := range m.FamilyPriorities {
		overflow := i >= spousePrintMaxFamilyPriorities
		if overflow {
			omittedPriorities++
		}
		priorities = append(priorities, spouseMandatePriorityPill{
			Text:          text,
			PrintOverflow: overflow,
		})
	}
	rules := make([]spouseMandateRuleHTMLRow, 0, len(m.Rules))
	for _, r := range m.Rules {
		rLabel, rBadge := spouseMandateBadge(r.Status)
		obsDisp, obsUnavail := formatSpouseMandateValue(r.ObservedUSD, r.ObservedBps)
		tgtDisp, tgtUnavail := formatSpouseMandateValue(r.TargetUSD, r.TargetBps)
		rules = append(rules, spouseMandateRuleHTMLRow{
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
	return spouseMandateHTML{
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
		return formatReviewUSD(v), false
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

func mapSpouseDecisionsHTML(decisions []planning.SpousePriorityDecision) []spouseDecisionHTMLCard {
	out := make([]spouseDecisionHTMLCard, 0, len(decisions))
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
		card := spouseDecisionHTMLCard{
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
			card.MetricValue = formatReviewBalance(*d.MetricValue, "")
		}
		out = append(out, card)
	}
	return out
}

func mapSpouseDeadlinesHTML(dl planning.SpouseDeadlinesSection) spouseDeadlinesHTML {
	highlights := make([]spouseDeadlineHTMLRow, 0, len(dl.Highlights))
	for _, h := range dl.Highlights {
		badge := "badge-info"
		switch h.Severity {
		case planning.DeadlineSeverityCritical:
			badge = "badge-danger"
		case planning.DeadlineSeverityWarning:
			badge = "badge-warn"
		}
		row := spouseDeadlineHTMLRow{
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
			row.Amount = formatReviewBalance(h.Amount, "")
		}
		highlights = append(highlights, row)
	}
	return spouseDeadlinesHTML{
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
