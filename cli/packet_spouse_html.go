package cli

import (
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"strings"

	"github.com/KameronKales/planfi-cli/planning"
)

//go:embed packet_assets/spouse.html
var spousePacketDocument string

var spousePacketTemplate = template.Must(template.New("spouse-packet").Parse(spousePacketDocument))

type spouseSleeveHTMLCard struct {
	Key          string
	Label        string
	Total        reviewDigestBalance
	KnownTotal   string
	AccountCount int
	MissingCount int
}

type spouseBalanceItemHTMLRow struct {
	Source        string
	ID            string
	Label         string
	SleeveLabel   string
	Date          string
	Value         reviewDigestBalance
	MissingReason string
}

type spouseBalanceSheetHTML struct {
	Currency         string
	NetWorth         reviewDigestBalance
	KnownNetWorth    string
	KnownAssets      string
	KnownLiabilities string
	Sleeves          []spouseSleeveHTMLCard
	Items            []spouseBalanceItemHTMLRow
}

type spouseBridgeHTML struct {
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

type spouseMandateHTML struct {
	Configured       bool
	Status           string
	StatusLabel      string
	StatusBadgeClass string
	SummaryLine      string
	FamilyPriorities []string
	Rules            []spouseMandateRuleHTMLRow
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
	return spousePacketHTMLDoc{
		AsOf:                        packet.AsOf,
		Scenario:                    packet.Scenario,
		ViewScope:                   string(packet.ScopeMeta.ViewScope),
		PolicyOmittedDomains:        packet.ScopeMeta.PolicyOmittedDomains,
		AuthorizationBoundaryNotice: packet.ScopeMeta.AuthorizationBoundaryNotice,
		Complete:                    packet.Completeness.Complete,
		MissingInputs:               packet.Completeness.MissingInputs,
		BalanceSheet:                mapSpouseBalanceSheetHTML(packet.BalanceSheet),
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
	items := make([]spouseBalanceItemHTMLRow, 0, len(bs.Items))
	for _, it := range bs.Items {
		items = append(items, spouseBalanceItemHTMLRow{
			Source:        it.Source,
			ID:            it.ID,
			Label:         it.Label,
			SleeveLabel:   spouseSleeveDisplayLabel(it.Sleeve),
			Date:          it.Date,
			Value:         formatReviewBalance(it.Value, it.MissingReason),
			MissingReason: it.MissingReason,
		})
	}
	return spouseBalanceSheetHTML{
		Currency:         bs.Currency,
		NetWorth:         formatReviewBalance(bs.NetWorth, ""),
		KnownNetWorth:    formatReviewUSD(bs.KnownNetWorth),
		KnownAssets:      formatReviewUSD(bs.KnownAssets),
		KnownLiabilities: formatReviewUSD(bs.KnownLiabilities),
		Sleeves:          sleeves,
		Items:            items,
	}
}

func mapSpouseSleeveCard(key, label string, s planning.MonthlyCloseBalanceSheetSleeve) spouseSleeveHTMLCard {
	return spouseSleeveHTMLCard{
		Key:          key,
		Label:        label,
		Total:        formatReviewBalance(s.Total, ""),
		KnownTotal:   formatReviewUSD(s.KnownTotal),
		AccountCount: s.AccountCount,
		MissingCount: s.MissingCount,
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

func mapSpouseBridgeHTML(b planning.NetWorthBridgeResult) spouseBridgeHTML {
	var mrParts []string
	if b.MarketReturnBreakdown.RecordedDividends.Cents() != 0 {
		mrParts = append(mrParts, "Dividends "+formatReviewSignedUSD(b.MarketReturnBreakdown.RecordedDividends))
	}
	if b.MarketReturnBreakdown.RecordedInterest.Cents() != 0 {
		mrParts = append(mrParts, "Interest "+formatReviewSignedUSD(b.MarketReturnBreakdown.RecordedInterest))
	}
	if len(mrParts) > 0 {
		mrParts = append(mrParts, "Price/Other "+formatReviewSignedUSD(b.MarketReturnBreakdown.PriceAndOtherReturn))
	}
	return spouseBridgeHTML{
		FromDate:             b.FromDate,
		ToDate:               b.ToDate,
		FromCloseMonth:       b.FromCloseMonth,
		ToCloseMonth:         b.ToCloseMonth,
		ReconciledToCent:     b.ReconciledToCent,
		OpeningNetWorth:      formatReviewBalance(b.OpeningNetWorth, ""),
		ClosingNetWorth:      formatReviewBalance(b.ClosingNetWorth, ""),
		NetWorthChange:       formatSpouseSignedBalance(b.NetWorthChange),
		KnownOpeningNetWorth: formatReviewUSD(b.KnownOpeningNetWorth),
		KnownClosingNetWorth: formatReviewUSD(b.KnownClosingNetWorth),
		NetCashSavings:       formatReviewSignedUSD(b.NetCashSavings),
		MarketReturn:         formatReviewSignedUSD(b.MarketReturn),
		MarketReturnNote:     strings.Join(mrParts, " · "),
		DebtPrincipalPaydown: formatReviewSignedUSD(b.DebtPrincipalPaydown),
		AssetValuationDelta:  formatReviewSignedUSD(b.AssetValuationDelta),
		TaxesAndFees:         formatReviewUSD(b.TaxesAndFees),
		UnexplainedResidual:  formatReviewSignedUSD(b.UnexplainedResidual),
		MissingInputs:        b.MissingInputs,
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
		Configured:       true,
		Status:           m.Status,
		StatusLabel:      statusLabel,
		StatusBadgeClass: badgeClass,
		SummaryLine:      summaryLine,
		FamilyPriorities: m.FamilyPriorities,
		Rules:            rules,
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
