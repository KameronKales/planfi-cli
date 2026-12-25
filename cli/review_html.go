package cli

import (
	"context"
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

//go:embed review_assets/digest.html
var reviewDigestDocument string

var reviewDigestTemplate = template.Must(template.New("review-digest").Parse(reviewDigestDocument))

type reviewDigestInput struct {
	Snapshot     invest.ReviewSnapshot
	BudgetMonth  *planning.BudgetMonth
	CashCalendar *planning.CashCalendar
	Brief        *planning.OpportunityBriefResult
}

type reviewDigestBalance struct {
	Display string
	Known   bool
	Note    string
}

type reviewDigestBalances struct {
	TotalNetWorth  reviewDigestBalance
	LiquidNetWorth reviewDigestBalance
	Cash           reviewDigestBalance
	Investments    reviewDigestBalance
}

type reviewDigestReconciliation struct {
	Actual             string
	OriginalProjection string
	Variance           string
}

type reviewDigestCashFlow struct {
	Month              string
	Opening            reviewDigestBalance
	Income             string
	Expenses           string
	Transfers          string
	NetChange          string
	Closing            reviewDigestBalance
	ClosingSource      string
	ClosingSourceClass string
	MissingNote        string
	Reconciliation     *reviewDigestReconciliation
}

type reviewDigestReserve struct {
	From            string
	Through         string
	LowestCash      reviewDigestBalance
	LowestOn        string
	CoveredFrom     string
	CoveredThrough  string
	PartialCoverage bool
	OverdraftDays   int
	StatusLabel     string
	StatusClass     string
	HasWarning      bool
	BannerClass     string
	WarningTitle    string
	WarningText     string
	HealthyText     string
}

type reviewDigestBill struct {
	Date   string
	ID     string
	Name   string
	Amount string
}

type reviewDigestBills struct {
	From    string
	Through string
	Count   int
	Total   string
	Items   []reviewDigestBill
}

type reviewDigestGoal struct {
	Name        string
	StatusLabel string
	StatusClass string
	Funding     string
	Basis       string
}

type reviewDigestGoalOutlook struct {
	RetirementSummary       string
	MinimumLiquiditySummary string
	OtherGoals              []reviewDigestGoal
	HistoricalSummary       string
}

type reviewDigestDecision struct {
	Label      string
	BadgeClass string
	Detail     string
}

type reviewDigestOpportunity struct {
	ID              string
	Section         string
	Kind            string
	PriorityTier    string
	BadgeClass      string
	Title           string
	Summary         string
	MetricKind      string
	MetricKindLabel string
	MetricValue     reviewDigestBalance
	Date            string
	Caveats         []string
	DetailOp        string
}

type reviewDigestTierGroup struct {
	Tier       string
	Label      string
	BadgeClass string
	Items      []reviewDigestOpportunity
}

type reviewDigestDiagnostic struct {
	Code    string
	Message string
}

type reviewDigestSection struct {
	Section                 string
	SectionLabel            string
	Status                  string
	StatusClass             string
	OpportunityCount        int
	HasHeadlineMetric       bool
	HeadlineMetricKindLabel string
	HeadlineMetricValue     reviewDigestBalance
	DetailOp                string
	Diagnostics             []reviewDigestDiagnostic
}

type reviewDigestDoc struct {
	Scenario             string
	AsOf                 string
	Captured             string
	CashSource           string
	CashAsOf             string
	EngineVersion        string
	RulesVersion         string
	TaxYear              int
	HistorySource        string
	HistoryThrough       string
	Previous             string
	SnapshotStatus       string
	Archived             bool
	ArchivedBannerTitle  string
	ArchivedBannerDetail string
	NoBrief              bool
	Balances             reviewDigestBalances
	Changes              []string
	Warnings             []string
	HasCashFlow          bool
	CashFlow             reviewDigestCashFlow
	Reserve              reviewDigestReserve
	Bills                reviewDigestBills
	GoalOutlook          reviewDigestGoalOutlook
	Decisions            []reviewDigestDecision
	HasBrief             bool
	BriefAsOf            string
	BriefReadyCount      int
	BriefTierGroups      []reviewDigestTierGroup
	BriefSections        []reviewDigestSection
}

func renderReviewHTML(ctx context.Context, out io.Writer, store household.Store, snap invest.ReviewSnapshot) error {
	in := reviewDigestInput{Snapshot: snap}
	if !snap.Archived && store != nil {
		asOfDate, err := time.Parse(time.DateOnly, snap.AsOf)
		if err != nil {
			return err
		}
		month := snap.AsOf[:7]
		throughDate := asOfDate.AddDate(0, 0, 30)
		throughMonth := throughDate.Format("2006-01")

		h, err := planning.WithStore(nonClosingStore{Store: store})
		if err != nil {
			return err
		}
		bm, err := h.MonthlyBudget(ctx, month)
		if err != nil {
			return err
		}
		cal, err := h.CashCalendar(ctx, planning.CashCalendarPeriod{
			Month:        month,
			ThroughMonth: throughMonth,
			ReserveFloor: planning.USD{},
		})
		if err != nil {
			return err
		}
		in.BudgetMonth = &bm
		in.CashCalendar = &cal

		if !snap.NoBrief {
			brief, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf:     snap.AsOf,
				Scenario: snap.Scenario,
			})
			if err != nil {
				return err
			}
			in.Brief = &brief
		}
	}
	return writeReviewDigestHTML(out, in)
}

func writeReviewDigestHTML(w io.Writer, in reviewDigestInput) error {
	doc := buildReviewDigestDocument(in)
	return reviewDigestTemplate.Execute(w, doc)
}

func buildReviewDigestDocument(in reviewDigestInput) reviewDigestDoc {
	snap := in.Snapshot
	doc := reviewDigestDoc{
		Scenario:       snap.Scenario,
		AsOf:           snap.AsOf,
		Captured:       snap.Captured,
		CashSource:     snap.CashSource,
		CashAsOf:       snap.CashAsOf,
		EngineVersion:  snap.EngineVersion,
		RulesVersion:   snap.RulesVersion,
		TaxYear:        snap.TaxYear,
		HistorySource:  snap.HistorySource,
		HistoryThrough: snap.HistoryThrough,
		Previous:       snap.Previous,
		Archived:       snap.Archived,
		NoBrief:        snap.NoBrief,
		Changes:        snap.Changes,
		Warnings:       snap.Warnings,
		Balances: reviewDigestBalances{
			TotalNetWorth:  formatSnapshotBalance(snap.Balances, "totalNetWorth", "Total net worth balance is missing from this snapshot."),
			LiquidNetWorth: formatSnapshotBalance(snap.Balances, "liquidNetWorth", "Liquid net worth balance is missing from this snapshot."),
			Cash:           formatSnapshotBalance(snap.Balances, "cashValue", "Cash balance is missing from this snapshot."),
			Investments:    formatSnapshotBalance(snap.Balances, "stockValue", "Investment balance is missing from this snapshot."),
		},
	}

	switch {
	case snap.Archived && snap.ArchivedMode == "replay":
		doc.SnapshotStatus = "Archived snapshot (replayed)"
		doc.ArchivedBannerTitle = fmt.Sprintf("Archived Snapshot View (-replay %s)", snap.AsOf)
		doc.ArchivedBannerDetail = "Verified against the saved results using frozen inputs. Live monthly cash flow, upcoming 30-day bills, and live 14-domain opportunity brief are omitted."
	case snap.Archived:
		doc.SnapshotStatus = "Archived snapshot (read-only)"
		doc.ArchivedBannerTitle = fmt.Sprintf("Archived Snapshot View (-show %s)", snap.AsOf)
		doc.ArchivedBannerDetail = "Displaying frozen review balances and decisions captured for this date. Live monthly cash flow, upcoming 30-day bills, and live 14-domain opportunity brief are omitted."
	case snap.Saved:
		doc.SnapshotStatus = "Saved immutable review"
	default:
		doc.SnapshotStatus = "Live preview (use -save to archive)"
	}

	fromDate := snap.AsOf
	throughDate := snap.AsOf
	if d, err := time.Parse(time.DateOnly, snap.AsOf); err == nil {
		throughDate = d.AddDate(0, 0, 30).Format(time.DateOnly)
	}

	if !snap.Archived && in.BudgetMonth != nil {
		doc.HasCashFlow = true
		doc.CashFlow = buildDigestCashFlow(*in.BudgetMonth)
	}
	if !snap.Archived {
		doc.Reserve = buildDigestReserve(in.CashCalendar, fromDate, throughDate)
		doc.Bills = buildDigestBills(in.CashCalendar, fromDate, throughDate)
	}

	doc.GoalOutlook, doc.Decisions = buildDigestDecisions(snap)

	if !snap.Archived && !snap.NoBrief && in.Brief != nil {
		doc.HasBrief = true
		doc.BriefAsOf = in.Brief.AsOf
		doc.BriefTierGroups = buildDigestTierGroups(in.Brief.Opportunities)
		doc.BriefSections, doc.BriefReadyCount = buildDigestSections(in.Brief.Sections)
	}

	return doc
}

func buildDigestCashFlow(bm planning.BudgetMonth) reviewDigestCashFlow {
	opening := formatReviewBalance(bm.Opening, "Opening cash balance is not set for this month.")
	closing := formatReviewBalance(bm.Closing, "Closing cash balance is unavailable without full-month opening cash coverage.")

	source := bm.ClosingSource
	if source == "" {
		source = "unknown"
	}
	cf := reviewDigestCashFlow{
		Month:              bm.Month,
		Opening:            opening,
		Income:             formatReviewUSD(bm.Income),
		Expenses:           formatReviewUSD(bm.Expenses),
		Transfers:          formatReviewSignedUSD(bm.Transfers),
		NetChange:          formatReviewSignedUSD(bm.NetChange),
		Closing:            closing,
		ClosingSource:      source,
		ClosingSourceClass: closingSourceClass(source),
	}
	if !opening.Known || !closing.Known {
		cf.MissingNote = "Missing Budget opening cash: opening or closing cash balances are Unavailable because opening cash does not cover the full month. Scheduled flows above reflect configured entries."
	}
	if bm.Reconciliation != nil {
		cf.Reconciliation = &reviewDigestReconciliation{
			Actual:             formatReviewUSD(bm.Reconciliation.Actual),
			OriginalProjection: formatReviewUSD(bm.Reconciliation.OriginalProjection),
			Variance:           formatReviewSignedUSD(bm.Reconciliation.Variance),
		}
	}
	return cf
}

func buildDigestReserve(cal *planning.CashCalendar, fromDate, throughDate string) reviewDigestReserve {
	res := reviewDigestReserve{
		From:    fromDate,
		Through: throughDate,
		LowestCash: reviewDigestBalance{
			Display: "Unavailable",
			Known:   false,
			Note:    "Set Budget opening cash to project 30-day cash runway and reserve health.",
		},
		LowestOn:     "Unavailable",
		StatusLabel:  "Unavailable",
		StatusClass:  "status-unknown",
		HasWarning:   true,
		BannerClass:  "banner-warn",
		WarningTitle: "Reserve Runway Unavailable",
		WarningText:  fmt.Sprintf("No covered daily closing balances exist between %s and %s. Set Budget opening cash to evaluate 30-day cash runway and reserve breach risk.", fromDate, throughDate),
	}
	if cal == nil {
		return res
	}

	var (
		hasCovered         bool
		lowest             planning.USD
		lowestOn           string
		coveredFrom        string
		coveredThrough     string
		overdraftDays      int
		firstOverdraftDate string
	)
	for _, day := range cal.Days {
		if day.Date < fromDate || day.Date > throughDate {
			continue
		}
		closing, ok := day.Closing.Value()
		if !ok {
			continue
		}
		if !hasCovered {
			hasCovered = true
			lowest = closing
			lowestOn = day.Date
			coveredFrom = day.Date
		} else if closing.Cents() < lowest.Cents() {
			lowest = closing
			lowestOn = day.Date
		}
		coveredThrough = day.Date
		if closing.Cents() < 0 {
			overdraftDays++
			if firstOverdraftDate == "" {
				firstOverdraftDate = day.Date
			}
		}
	}
	if !hasCovered {
		return res
	}

	res.LowestCash = reviewDigestBalance{
		Display: formatReviewUSD(lowest),
		Known:   true,
	}
	res.LowestOn = lowestOn
	res.CoveredFrom = coveredFrom
	res.CoveredThrough = coveredThrough
	res.PartialCoverage = coveredFrom != fromDate || coveredThrough != throughDate
	res.OverdraftDays = overdraftDays

	if overdraftDays > 0 {
		res.StatusLabel = "Overdraft Risk"
		res.StatusClass = "status-danger"
		res.HasWarning = true
		res.BannerClass = "banner-danger"
		res.WarningTitle = "Reserve Breach / Projected Overdraft"
		res.WarningText = fmt.Sprintf("Projected cash falls below $0.00 on %d day(s) starting %s, reaching a low of %s on %s.", overdraftDays, firstOverdraftDate, res.LowestCash.Display, lowestOn)
	} else {
		res.StatusLabel = "Healthy"
		res.StatusClass = "status-healthy"
		res.HasWarning = false
		res.HealthyText = fmt.Sprintf("No projected overdrafts below $0.00 across covered days (%s through %s). Lowest projected close is %s on %s.", coveredFrom, coveredThrough, res.LowestCash.Display, lowestOn)
	}
	return res
}

func buildDigestBills(cal *planning.CashCalendar, fromDate, throughDate string) reviewDigestBills {
	out := reviewDigestBills{
		From:    fromDate,
		Through: throughDate,
		Total:   formatReviewUSD(planning.USD{}),
	}
	if cal == nil {
		return out
	}
	var totalCents int64
	for _, day := range cal.Days {
		if day.Date < fromDate || day.Date > throughDate {
			continue
		}
		for _, p := range day.Postings {
			if p.Kind != string(planning.Expense) || strings.HasPrefix(p.ID, "@bank/") {
				continue
			}
			out.Items = append(out.Items, reviewDigestBill{
				Date:   day.Date,
				ID:     p.ID,
				Name:   p.Name,
				Amount: formatReviewUSD(p.Amount),
			})
			totalCents += p.Amount.Cents()
		}
	}
	out.Count = len(out.Items)
	out.Total = formatReviewUSD(planning.USDFromCents(totalCents))
	return out
}

func buildDigestDecisions(snap invest.ReviewSnapshot) (reviewDigestGoalOutlook, []reviewDigestDecision) {
	d := snap.Decision
	var outlook reviewDigestGoalOutlook

	if g := d.RetirementGoalCoverage; g != nil {
		outlook.RetirementSummary = fmt.Sprintf("Retirement spending funded in %d of %d modeled retirement months.", g.FullyFundedMonths, g.RetirementMonths)
	} else {
		outlook.RetirementSummary = "Full retirement falls outside the modeled horizon."
	}
	outlook.MinimumLiquiditySummary = fmt.Sprintf("Lowest liquid net worth %s at age %.1f (month %d).", formatFloatUSD(d.MinimumLiquidity.AmountUSD), d.MinimumLiquidity.Age, d.MinimumLiquidity.Month)

	for _, g := range d.OtherGoals {
		funding := ""
		if g.FundedUSD != nil && g.TargetUSD != nil {
			funding = fmt.Sprintf("%s of %s", formatFloatUSD(*g.FundedUSD), formatFloatUSD(*g.TargetUSD))
		}
		outlook.OtherGoals = append(outlook.OtherGoals, reviewDigestGoal{
			Name:        g.Name,
			StatusLabel: strings.ReplaceAll(g.Status, "_", " "),
			StatusClass: goalStatusClass(g.Status),
			Funding:     funding,
			Basis:       g.Basis,
		})
	}
	if h := d.Historical; h != nil {
		outlook.HistoricalSummary = fmt.Sprintf("Historical withdrawals funded in %d of %d windows. Hardest period %s through %s.", h.FullyFundedWindows, h.TotalWindows, h.HardestPeriod.StartMonth, h.HardestPeriod.EndMonth)
	} else if d.HistoricalUnavailable != "" {
		outlook.HistoricalSummary = d.HistoricalUnavailable
	}

	var decisions []reviewDigestDecision
	if d.LoanArrears.FirstPastDueMonth != nil {
		decisions = append(decisions, reviewDigestDecision{
			Label:      "Loan Arrears",
			BadgeClass: "status-danger",
			Detail:     fmt.Sprintf("Loan payments first past due in month %d. Peak arrears %s; closing arrears %s.", *d.LoanArrears.FirstPastDueMonth, formatFloatUSD(d.LoanArrears.PeakUSD), formatFloatUSD(d.LoanArrears.ClosingUSD)),
		})
	}
	if point := d.FirstSpendingShortfall; point != nil {
		decisions = append(decisions, reviewDigestDecision{
			Label:      "Spending Shortfall",
			BadgeClass: "status-danger",
			Detail:     fmt.Sprintf("Review the %s spending shortfall in month %d (age %.1f).", formatFloatUSD(point.AmountUSD), point.Month, point.Age),
		})
	}
	if c := d.SmallestChange; c != nil && c.ReductionUSD > 0 {
		decisions = append(decisions, reviewDigestDecision{
			Label:      "Historical Withdrawal",
			BadgeClass: "status-incomplete",
			Detail:     fmt.Sprintf("Test reducing annual portfolio withdrawals by %s to %s under the historical 95%% funding criterion.", formatReviewUSD(planning.USDFromCents(c.ReductionUSD*100)), formatFloatUSD(c.NewAnnualWithdrawalUSD)),
		})
	}
	for _, g := range d.OtherGoals {
		if g.Status != "covered" {
			detail := fmt.Sprintf("Review %s (%s).", g.Name, strings.ReplaceAll(g.Status, "_", " "))
			if g.Basis != "" {
				detail = fmt.Sprintf("Review %s (%s). %s", g.Name, strings.ReplaceAll(g.Status, "_", " "), g.Basis)
			}
			decisions = append(decisions, reviewDigestDecision{
				Label:      "Uncovered Goal",
				BadgeClass: "status-incomplete",
				Detail:     detail,
			})
		}
	}
	if len(snap.Warnings) > 0 {
		decisions = append(decisions, reviewDigestDecision{
			Label:      "Data Freshness",
			BadgeClass: "status-unknown",
			Detail:     "Confirm the dated balances or prices flagged in Data Freshness & Attention Notes before acting.",
		})
	}

	return outlook, decisions
}

var canonicalPriorityTiers = []string{
	"liquidity_risk",
	"statutory_deadline",
	"cash_flow_variance",
	"tax_optimization",
	"debt_optimization",
	"risk_protection",
	"goal_planning",
}

func buildDigestTierGroups(items []planning.OpportunityItem) []reviewDigestTierGroup {
	if len(items) == 0 {
		return nil
	}
	byTier := make(map[string][]reviewDigestOpportunity)
	var extraTiers []string
	seenExtra := make(map[string]bool)

	for _, item := range items {
		tier := item.PriorityTier
		if _, ok := byTier[tier]; !ok && !isCanonicalTier(tier) && !seenExtra[tier] {
			seenExtra[tier] = true
			extraTiers = append(extraTiers, tier)
		}
		byTier[tier] = append(byTier[tier], reviewDigestOpportunity{
			ID:              item.ID,
			Section:         item.Section,
			Kind:            item.Kind,
			PriorityTier:    tier,
			BadgeClass:      priorityTierClass(tier),
			Title:           item.Title,
			Summary:         item.Summary,
			MetricKind:      item.Metric.Kind,
			MetricKindLabel: humanizeIdentifier(item.Metric.Kind),
			MetricValue:     formatReviewBalance(item.Metric.Value, "Metric value unavailable due to incomplete inputs."),
			Date:            item.Date,
			Caveats:         item.Caveats,
			DetailOp:        item.DetailOp,
		})
	}

	order := make([]string, 0, len(canonicalPriorityTiers)+len(extraTiers))
	order = append(order, canonicalPriorityTiers...)
	order = append(order, extraTiers...)

	var groups []reviewDigestTierGroup
	for _, tier := range order {
		grouped := byTier[tier]
		if len(grouped) == 0 {
			continue
		}
		groups = append(groups, reviewDigestTierGroup{
			Tier:       tier,
			Label:      priorityTierLabel(tier),
			BadgeClass: priorityTierClass(tier),
			Items:      grouped,
		})
	}
	return groups
}

func buildDigestSections(sections []planning.OpportunitySectionSummary) ([]reviewDigestSection, int) {
	out := make([]reviewDigestSection, 0, len(sections))
	ready := 0
	for _, sec := range sections {
		if sec.Status == "ready" {
			ready++
		}
		row := reviewDigestSection{
			Section:          sec.Section,
			SectionLabel:     sectionLabel(sec.Section),
			Status:           sec.Status,
			StatusClass:      sectionStatusClass(sec.Status),
			OpportunityCount: sec.OpportunityCount,
			DetailOp:         sec.DetailOp,
		}
		if sec.HeadlineMetric != nil {
			row.HasHeadlineMetric = true
			row.HeadlineMetricKindLabel = humanizeIdentifier(sec.HeadlineMetric.Kind)
			row.HeadlineMetricValue = formatReviewBalance(sec.HeadlineMetric.Value, "")
		}
		for _, diag := range sec.Diagnostics {
			row.Diagnostics = append(row.Diagnostics, reviewDigestDiagnostic{
				Code:    diag.Code,
				Message: diag.Message,
			})
		}
		out = append(out, row)
	}
	return out, ready
}

func formatReviewUSD(u planning.USD) string {
	neg := u.Cents() < 0
	s := u.String()
	if neg {
		s = strings.TrimPrefix(s, "-")
	}
	whole, frac, _ := strings.Cut(s, ".")
	var grouped strings.Builder
	for i, ch := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteRune(ch)
	}
	if neg {
		return "-$" + grouped.String() + "." + frac
	}
	return "$" + grouped.String() + "." + frac
}

func formatReviewSignedUSD(u planning.USD) string {
	if u.Cents() > 0 {
		return "+" + formatReviewUSD(u)
	}
	return formatReviewUSD(u)
}

func formatReviewBalance(b planning.Balance, missingNote string) reviewDigestBalance {
	if v, ok := b.Value(); ok {
		return reviewDigestBalance{
			Display: formatReviewUSD(v),
			Known:   true,
		}
	}
	return reviewDigestBalance{
		Display: "Unavailable",
		Known:   false,
		Note:    missingNote,
	}
}

func formatSnapshotBalance(balances map[string]float64, key, missingNote string) reviewDigestBalance {
	v, ok := balances[key]
	if !ok {
		return reviewDigestBalance{
			Display: "Unavailable",
			Known:   false,
			Note:    missingNote,
		}
	}
	cents, err := planwire.ProjectedCents(v)
	if err != nil {
		return reviewDigestBalance{
			Display: "Unavailable",
			Known:   false,
			Note:    missingNote,
		}
	}
	return reviewDigestBalance{
		Display: formatReviewUSD(planning.USDFromCents(cents)),
		Known:   true,
	}
}

func formatFloatUSD(v float64) string {
	cents, err := planwire.ProjectedCents(v)
	if err != nil {
		return "Unavailable"
	}
	return formatReviewUSD(planning.USDFromCents(cents))
}

func closingSourceClass(source string) string {
	switch source {
	case "reconciled":
		return "badge-reconciled"
	case "projected":
		return "badge-projected"
	default:
		return "badge-unknown"
	}
}

func goalStatusClass(status string) string {
	switch status {
	case "covered":
		return "status-ready"
	case "partially_funded", "underfunded", "unfunded":
		return "status-incomplete"
	default:
		return "status-not-applicable"
	}
}

func isCanonicalTier(tier string) bool {
	for _, t := range canonicalPriorityTiers {
		if t == tier {
			return true
		}
	}
	return false
}

func priorityTierClass(tier string) string {
	switch tier {
	case "liquidity_risk":
		return "tier-liquidity-risk"
	case "statutory_deadline":
		return "tier-statutory-deadline"
	case "cash_flow_variance":
		return "tier-cash-flow-variance"
	case "tax_optimization":
		return "tier-tax-optimization"
	case "debt_optimization":
		return "tier-debt-optimization"
	case "risk_protection":
		return "tier-risk-protection"
	case "goal_planning":
		return "tier-goal-planning"
	default:
		return "tier-default"
	}
}

func priorityTierLabel(tier string) string {
	switch tier {
	case "liquidity_risk":
		return "Liquidity Risk"
	case "statutory_deadline":
		return "Statutory Deadline"
	case "cash_flow_variance":
		return "Cash Flow Variance"
	case "tax_optimization":
		return "Tax Optimization"
	case "debt_optimization":
		return "Debt Optimization"
	case "risk_protection":
		return "Risk Protection"
	case "goal_planning":
		return "Goal Planning"
	default:
		return humanizeIdentifier(tier)
	}
}

func sectionStatusClass(status string) string {
	switch status {
	case "ready":
		return "status-ready"
	case "incomplete":
		return "status-incomplete"
	case "insufficient_input":
		return "status-insufficient"
	case "not_applicable":
		return "status-not-applicable"
	case "unsupported":
		return "status-unsupported"
	case "not_connected":
		return "status-not-connected"
	default:
		return "status-unknown"
	}
}

func sectionLabel(section string) string {
	switch section {
	case "cash_calendar":
		return "Cash Calendar"
	case "bill_variance":
		return "Bill Variance"
	case "tax_loss_harvesting":
		return "Tax-Loss Harvesting"
	case "roth_conversion":
		return "Roth Conversion"
	case "debt_payoff":
		return "Debt Payoff"
	case "mortgage_refinance":
		return "Mortgage Refinance"
	case "rmd_qcd":
		return "RMD & QCD"
	case "social_security":
		return "Social Security"
	case "education_529":
		return "529 Education"
	case "hsa_strategy":
		return "HSA Strategy"
	case "healthcare_bridge":
		return "Healthcare Bridge"
	case "household_risk":
		return "Household Risk"
	case "goal_feasibility":
		return "Goal Feasibility"
	case "tax_year_position":
		return "Tax-Year Position"
	default:
		return humanizeIdentifier(section)
	}
}

func humanizeIdentifier(raw string) string {
	if raw == "" {
		return "Value"
	}
	parts := strings.Split(raw, "_")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}
