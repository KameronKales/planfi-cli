package cli

import (
	"bytes"
	"html"
	"strings"
	"testing"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/planning"
)

const expectedReviewHTMLCSP = "default-src 'none'; style-src 'unsafe-inline'; script-src 'none'; img-src 'none'; connect-src 'none'; font-src 'none'; base-uri 'none'; form-action 'none'"

func TestReviewHTMLSecurityCSPAndXSS(t *testing.T) {
	xssScript := `<script>alert(1)</script>`
	xssAttr := `" onmouseover="x`
	xssCombined := xssScript + ` ` + xssAttr

	funded := 1000.0
	target := 5000.0
	in := reviewDigestInput{
		Snapshot: invest.ReviewSnapshot{
			Scenario:       "family-" + xssCombined,
			AsOf:           "2026-06-15",
			EngineVersion:  "v1.0.0-test",
			RulesVersion:   "2026.1",
			TaxYear:        2026,
			CashSource:     "manual " + xssCombined,
			CashAsOf:       "2026-06-15",
			HistorySource:  "bundled",
			HistoryThrough: "2025-12",
			Previous:       "2026-05-15",
			Balances: map[string]float64{
				"totalNetWorth":  125000.50,
				"liquidNetWorth": 95000.25,
				"cashValue":      15000.00,
				"stockValue":     80000.25,
			},
			Changes:  []string{"Change note " + xssCombined},
			Warnings: []string{"Warning note " + xssCombined},
			Decision: invest.DecisionReport{
				MinimumLiquidity: invest.DecisionPoint{Month: 0, Age: 40, AmountUSD: 95000.25},
				OtherGoals: []engine.PlannedGoalFunding{
					{
						Name:      "Goal " + xssCombined,
						Status:    "underfunded",
						FundedUSD: &funded,
						TargetUSD: &target,
						Basis:     "Basis " + xssCombined,
					},
				},
			},
		},
		BudgetMonth: &planning.BudgetMonth{
			Month:         "2026-06",
			Opening:       planning.KnownBalance(planning.USDFromCents(500000)),
			Closing:       planning.KnownBalance(planning.USDFromCents(450000)),
			ClosingSource: "projected",
			Income:        planning.USDFromCents(600000),
			Expenses:      planning.USDFromCents(650000),
			Transfers:     planning.USD{},
			NetChange:     planning.USDFromCents(-50000),
		},
		CashCalendar: &planning.CashCalendar{
			Month:        "2026-06",
			ThroughMonth: "2026-07",
			Days: []planning.CashDay{
				{
					Date:    "2026-06-20",
					Closing: planning.KnownBalance(planning.USDFromCents(450000)),
					Postings: []planning.CashPosting{
						{
							ID:     "bill-" + xssCombined,
							Name:   "Electric " + xssCombined,
							Kind:   string(planning.Expense),
							Amount: planning.USDFromCents(12550),
						},
					},
				},
			},
		},
		Brief: &planning.OpportunityBriefResult{
			AsOf: "2026-06-15",
			Opportunities: []planning.OpportunityItem{
				{
					ID:           "opp-1",
					Section:      "cash_calendar",
					Kind:         "overdraft_risk",
					PriorityTier: "liquidity_risk",
					Title:        "Title " + xssCombined,
					Summary:      "Summary " + xssCombined,
					Metric: planning.OpportunityMetric{
						Kind:  "lowest_cash",
						Value: planning.KnownBalance(planning.USDFromCents(-5000)),
					},
					Date:     "2026-06-20",
					Caveats:  []string{"Caveat " + xssCombined},
					DetailOp: "budget-calendar",
				},
			},
			Sections: []planning.OpportunitySectionSummary{
				{
					Section:          "cash_calendar",
					Status:           "incomplete",
					OpportunityCount: 1,
					DetailOp:         "budget-calendar",
					Diagnostics: []planning.OpportunityDiagnostic{
						{
							Code:    "acct-" + xssAttr,
							Message: "Account " + xssCombined,
						},
					},
				},
			},
		},
	}

	var buf bytes.Buffer
	if err := writeReviewDigestHTML(&buf, in); err != nil {
		t.Fatalf("writeReviewDigestHTML: %v", err)
	}
	out := buf.String()

	if !strings.HasPrefix(out, "<!doctype html>\n<html lang=\"en\">") {
		t.Fatalf("expected UTF-8 HTML5 document prefix, got:\n%.120s", out)
	}
	if !strings.Contains(html.UnescapeString(out), expectedReviewHTMLCSP) {
		t.Fatalf("missing exact strict CSP policy %q", expectedReviewHTMLCSP)
	}
	if !strings.Contains(out, `<meta http-equiv="Content-Security-Policy" content="`+expectedReviewHTMLCSP+`">`) {
		t.Fatalf("missing exact CSP meta tag")
	}
	lower := strings.ToLower(out)
	if strings.Contains(lower, "<script") {
		t.Fatalf("HTML digest must contain zero <script> tags")
	}
	for _, forbidden := range []string{"http://", "https://", xssScript, xssAttr} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("HTML digest contains forbidden unescaped string %q", forbidden)
		}
	}
	for _, escaped := range []string{
		"&lt;script&gt;alert(1)&lt;/script&gt;",
		"&#34; onmouseover=&#34;x",
		"max-width:68rem",
		"@media (prefers-color-scheme:dark)",
		"@media print",
	} {
		if !strings.Contains(out, escaped) {
			t.Fatalf("HTML digest missing expected escaped content or CSS rule %q", escaped)
		}
	}
}

func TestReviewHTMLKnownZeroVsUnavailableFidelity(t *testing.T) {
	t.Run("known_zero_renders_literally_as_dollar_zero", func(t *testing.T) {
		in := reviewDigestInput{
			Snapshot: invest.ReviewSnapshot{
				Scenario:      "default",
				AsOf:          "2026-06-15",
				EngineVersion: "v1.0.0",
				RulesVersion:  "2026.1",
				CashSource:    "manual balance on 2026-06-15",
				Balances: map[string]float64{
					"totalNetWorth":  0,
					"liquidNetWorth": 0,
					"cashValue":      0,
					"stockValue":     0,
				},
			},
			BudgetMonth: &planning.BudgetMonth{
				Month:         "2026-06",
				Opening:       planning.KnownBalance(planning.USD{}),
				Closing:       planning.KnownBalance(planning.USD{}),
				ClosingSource: "projected",
				Income:        planning.USD{},
				Expenses:      planning.USD{},
				Transfers:     planning.USD{},
				NetChange:     planning.USD{},
			},
			CashCalendar: &planning.CashCalendar{
				Month:        "2026-06",
				ThroughMonth: "2026-07",
				Days: []planning.CashDay{
					{
						Date:    "2026-06-15",
						Closing: planning.KnownBalance(planning.USD{}),
					},
				},
			},
			Brief: &planning.OpportunityBriefResult{
				AsOf: "2026-06-15",
				Opportunities: []planning.OpportunityItem{
					{
						ID:           "zero-item",
						Section:      "rmd_qcd",
						Kind:         "rmd_due",
						PriorityTier: "statutory_deadline",
						Title:        "Zero taxable RMD",
						Summary:      "QCD covers full RMD.",
						Metric: planning.OpportunityMetric{
							Kind:  "taxable_rmd",
							Value: planning.KnownBalance(planning.USD{}),
						},
						DetailOp: "compare-rmd-schedule",
					},
				},
				Sections: []planning.OpportunitySectionSummary{
					{
						Section:          "rmd_qcd",
						Status:           "ready",
						OpportunityCount: 1,
						HeadlineMetric: &planning.OpportunityMetric{
							Kind:  "taxable_rmd",
							Value: planning.KnownBalance(planning.USD{}),
						},
						DetailOp: "compare-rmd-schedule",
					},
				},
			},
		}
		var buf bytes.Buffer
		if err := writeReviewDigestHTML(&buf, in); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		for _, want := range []string{
			`data-metric="total-net-worth">$0.00</div>`,
			`data-metric="liquid-net-worth">$0.00</div>`,
			`data-metric="cash">$0.00</div>`,
			`data-metric="investments">$0.00</div>`,
			`data-metric="budget-opening-cash">$0.00</div>`,
			`data-metric="budget-closing-cash">$0.00</div>`,
			`data-metric="reserve-lowest-cash">$0.00</div>`,
			`data-metric="reserve-lowest-date">2026-06-15</div>`,
			`<span class="opp-metric">$0.00</span>`,
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("known $0.00 missing %q in:\n%s", want, out)
			}
		}
		if strings.Contains(out, "Unavailable") {
			t.Fatalf("known $0.00 digest unexpectedly contained Unavailable")
		}
	})

	t.Run("missing_unknown_balance_renders_literally_as_unavailable", func(t *testing.T) {
		in := reviewDigestInput{
			Snapshot: invest.ReviewSnapshot{
				Scenario:      "default",
				AsOf:          "2026-06-15",
				EngineVersion: "v1.0.0",
				RulesVersion:  "2026.1",
				CashSource:    "scenario assumption",
				Balances: map[string]float64{
					"totalNetWorth":  50000,
					"liquidNetWorth": 50000,
					"stockValue":     50000,
					// cashValue intentionally omitted
				},
			},
			BudgetMonth: &planning.BudgetMonth{
				Month:         "2026-06",
				Opening:       planning.Balance{},
				Closing:       planning.Balance{},
				ClosingSource: "unknown",
				Income:        planning.USDFromCents(400000),
				Expenses:      planning.USDFromCents(200000),
				Transfers:     planning.USDFromCents(-50000),
				NetChange:     planning.USDFromCents(150000),
			},
			CashCalendar: &planning.CashCalendar{
				Month:        "2026-06",
				ThroughMonth: "2026-07",
				Days: []planning.CashDay{
					{Date: "2026-06-15", Closing: planning.Balance{}},
				},
			},
			Brief: &planning.OpportunityBriefResult{
				AsOf: "2026-06-15",
				Opportunities: []planning.OpportunityItem{
					{
						ID:           "unknown-item",
						Section:      "debt_payoff",
						Kind:         "interest_savings",
						PriorityTier: "debt_optimization",
						Title:        "Missing APR",
						Summary:      "Savings cannot be quantified without APR.",
						Metric: planning.OpportunityMetric{
							Kind:  "interest_savings",
							Value: planning.Balance{},
						},
						DetailOp: "compare-debt-payoff",
					},
				},
				Sections: []planning.OpportunitySectionSummary{
					{
						Section:          "debt_payoff",
						Status:           "incomplete",
						OpportunityCount: 0,
						HeadlineMetric: &planning.OpportunityMetric{
							Kind:  "interest_savings",
							Value: planning.Balance{},
						},
						DetailOp: "compare-debt-payoff",
						Diagnostics: []planning.OpportunityDiagnostic{
							{Code: "partial_loan_terms", Message: "car-no-apr is missing defaultApr"},
						},
					},
				},
			},
		}
		var buf bytes.Buffer
		if err := writeReviewDigestHTML(&buf, in); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		for _, want := range []string{
			`data-metric="cash">Unavailable</div>`,
			`data-metric="budget-opening-cash">Unavailable</div>`,
			`data-metric="budget-closing-cash">Unavailable</div>`,
			`data-metric="reserve-lowest-cash">Unavailable</div>`,
			`data-metric="reserve-lowest-date">Unavailable</div>`,
			`<span class="opp-metric is-unavailable">Unavailable</span>`,
			`Missing Budget opening cash`,
			`Set Budget opening cash to project 30-day cash runway`,
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing-balance digest missing %q in:\n%s", want, out)
			}
		}
		for _, forbidden := range []string{
			`data-metric="cash">$0.00`,
			`data-metric="budget-opening-cash">$0.00`,
			`data-metric="budget-closing-cash">$0.00`,
			`data-metric="reserve-lowest-cash">$0.00`,
		} {
			if strings.Contains(out, forbidden) {
				t.Fatalf("missing balance fabricated $0.00: %q", forbidden)
			}
		}
	})
}

func TestReviewHTMLAllFiveSectionsPriorityTiersAndChecklist(t *testing.T) {
	pastDueMonth := 14
	funded := 2000.0
	target := 10000.0

	in := reviewDigestInput{
		Snapshot: invest.ReviewSnapshot{
			Scenario:       "default",
			AsOf:           "2026-06-15",
			EngineVersion:  "v1.0.0",
			RulesVersion:   "2026.1",
			TaxYear:        2026,
			CashSource:     "reconciled Budget close 2026-05-31",
			CashAsOf:       "2026-05-31",
			HistorySource:  "bundled",
			HistoryThrough: "2025-12",
			Previous:       "2026-05-15",
			Changes:        []string{"Net worth +$3,070.00 since 2026-05-15."},
			Warnings:       []string{"Quote for VTI is 45 days old."},
			Balances: map[string]float64{
				"totalNetWorth":  420000,
				"liquidNetWorth": 310000,
				"cashValue":      12000,
				"stockValue":     298000,
			},
			Decision: invest.DecisionReport{
				LoanArrears: invest.LoanArrearsReport{
					FirstPastDueMonth: &pastDueMonth,
					PeakUSD:           850,
					ClosingUSD:        425,
				},
				FirstSpendingShortfall: &invest.DecisionPoint{Month: 240, Age: 65, AmountUSD: 1200},
				MinimumLiquidity:       invest.DecisionPoint{Month: 240, Age: 65, AmountUSD: 15000},
				RetirementGoalCoverage: &invest.GoalCoverage{FullyFundedMonths: 340, RetirementMonths: 360},
				OtherGoals: []engine.PlannedGoalFunding{
					{Name: "College Fund", Status: "partially_funded", FundedUSD: &funded, TargetUSD: &target, Basis: "Shortfall of $8,000.00."},
				},
				Historical: &invest.HistoricalDecision{
					FullyFundedWindows: 112,
					TotalWindows:       120,
					HardestPeriod:      engine.Scenario{StartMonth: "1966-01", EndMonth: "1996-01"},
				},
				SmallestChange: &invest.DecisionChange{ReductionUSD: 3000, NewAnnualWithdrawalUSD: 57000},
			},
		},
		BudgetMonth: &planning.BudgetMonth{
			Month:         "2026-06",
			Opening:       planning.KnownBalance(planning.USDFromCents(120000)),
			Closing:       planning.KnownBalance(planning.USDFromCents(180000)),
			ClosingSource: "reconciled",
			Income:        planning.USDFromCents(500000),
			Expenses:      planning.USDFromCents(420000),
			Transfers:     planning.USDFromCents(-20000),
			NetChange:     planning.USDFromCents(60000),
			Reconciliation: &planning.BudgetReconciliation{
				OriginalProjection: planning.USDFromCents(175000),
				Actual:             planning.USDFromCents(180000),
				Variance:           planning.USDFromCents(5000),
			},
		},
		CashCalendar: &planning.CashCalendar{
			Month:        "2026-06",
			ThroughMonth: "2026-07",
			Days: []planning.CashDay{
				{
					Date:    "2026-06-14", // Before asOf: excluded from upcoming bills & 30d runway
					Closing: planning.KnownBalance(planning.USDFromCents(-99900)),
					Postings: []planning.CashPosting{
						{ID: "old-bill", Name: "Yesterday Bill", Kind: string(planning.Expense), Amount: planning.USDFromCents(5000)},
					},
				},
				{
					Date:    "2026-06-15", // Inclusive start
					Closing: planning.KnownBalance(planning.USDFromCents(50000)),
					Postings: []planning.CashPosting{
						{ID: "rent", Name: "Rent", Kind: string(planning.Expense), Amount: planning.USDFromCents(200000)},
						{ID: "@bank/chk/1", Name: "Imported Bank Card", Kind: string(planning.Expense), Amount: planning.USDFromCents(7500)},
					},
				},
				{
					Date:    "2026-06-20", // Overdraft day inside [asOf, asOf+30d]
					Closing: planning.KnownBalance(planning.USDFromCents(-11500)),
					Postings: []planning.CashPosting{
						{ID: "tax", Name: "Estimated Tax", Kind: string(planning.Expense), Amount: planning.USDFromCents(61500)},
					},
				},
				{
					Date:    "2026-07-15", // Inclusive end (asOf + 30d)
					Closing: planning.KnownBalance(planning.USDFromCents(35000)),
					Postings: []planning.CashPosting{
						{ID: "ins", Name: "Insurance", Kind: string(planning.Expense), Amount: planning.USDFromCents(15000)},
					},
				},
				{
					Date:    "2026-07-16", // Beyond asOf + 30d: excluded
					Closing: planning.KnownBalance(planning.USDFromCents(-50000)),
					Postings: []planning.CashPosting{
						{ID: "future", Name: "Day 31 Bill", Kind: string(planning.Expense), Amount: planning.USDFromCents(9000)},
					},
				},
			},
		},
		Brief: &planning.OpportunityBriefResult{
			AsOf: "2026-06-15",
			// Intentionally supply items out of tier order to confirm canonical grouping.
			Opportunities: []planning.OpportunityItem{
				{ID: "g1", Section: "goal_feasibility", Kind: "goal_funding_shortfall", PriorityTier: "goal_planning", PriorityRank: 7, Title: "Goal funding shortfall: Maya College", Summary: "Projected $95,000.00 vs. $120,000.00 target.", Metric: planning.OpportunityMetric{Kind: "goal_expected_shortfall", Value: planning.KnownBalance(planning.USDFromCents(2500000))}, DetailOp: "evaluate-goal-feasibility"},
				{ID: "p1", Section: "household_risk", Kind: "risk_umbrella_liability_gap", PriorityTier: "risk_protection", PriorityRank: 6, Title: "Umbrella liability coverage gap", Summary: "Umbrella limit is $1,000,000.00 below recommended.", Metric: planning.OpportunityMetric{Kind: "umbrella_liability_gap", Value: planning.KnownBalance(planning.USDFromCents(100000000))}, DetailOp: "assess-household-risk"},
				{ID: "d1", Section: "debt_payoff", PriorityTier: "debt_optimization", Title: "Avalanche savings", Summary: "Save interest.", Metric: planning.OpportunityMetric{Kind: "interest_savings", Value: planning.KnownBalance(planning.USDFromCents(45000))}, DetailOp: "compare-debt-payoff"},
				{ID: "t1", Section: "tax_loss_harvesting", PriorityTier: "tax_optimization", Title: "Harvest VTI loss", Summary: "Realize $3,000 loss.", Metric: planning.OpportunityMetric{Kind: "harvestable_loss", Value: planning.KnownBalance(planning.USDFromCents(300000))}, DetailOp: "screen-tax-loss-harvesting"},
				{ID: "v1", Section: "bill_variance", PriorityTier: "cash_flow_variance", Title: "Internet over budget", Summary: "+$15.07 over schedule.", Metric: planning.OpportunityMetric{Kind: "bill_variance", Value: planning.KnownBalance(planning.USDFromCents(1507))}, DetailOp: "bill-variance"},
				{ID: "r1", Section: "rmd_qcd", PriorityTier: "statutory_deadline", Title: "Satisfy 2026 RMD", Summary: "$6,500 remaining taxable RMD.", Metric: planning.OpportunityMetric{Kind: "taxable_rmd", Value: planning.KnownBalance(planning.USDFromCents(650000))}, Date: "2026-12-31", DetailOp: "compare-rmd-schedule"},
				{ID: "l1", Section: "cash_calendar", PriorityTier: "liquidity_risk", Title: "Projected overdraft", Summary: "Cash drops to -$115.00.", Metric: planning.OpportunityMetric{Kind: "lowest_cash", Value: planning.KnownBalance(planning.USDFromCents(-11500))}, Date: "2026-06-20", DetailOp: "budget-calendar"},
			},
			Sections: []planning.OpportunitySectionSummary{
				{Section: "cash_calendar", Status: "ready", OpportunityCount: 1, DetailOp: "budget-calendar"},
				{Section: "bill_variance", Status: "ready", OpportunityCount: 1, DetailOp: "bill-variance"},
				{Section: "tax_loss_harvesting", Status: "ready", OpportunityCount: 1, DetailOp: "screen-tax-loss-harvesting"},
				{Section: "roth_conversion", Status: "insufficient_input", DetailOp: "compare-roth-conversions", Diagnostics: []planning.OpportunityDiagnostic{{Code: "not_configured", Message: "No IRA pair"}}},
				{Section: "debt_payoff", Status: "ready", OpportunityCount: 1, DetailOp: "compare-debt-payoff"},
				{Section: "mortgage_refinance", Status: "insufficient_input", DetailOp: "compare-mortgage-refinance"},
				{Section: "rmd_qcd", Status: "ready", OpportunityCount: 1, DetailOp: "compare-rmd-schedule"},
				{Section: "social_security", Status: "not_applicable", DetailOp: "compare-social-security-claiming"},
				{Section: "education_529", Status: "incomplete", DetailOp: "compare-529-funding"},
				{Section: "hsa_strategy", Status: "unsupported", DetailOp: "compare-hsa-strategy"},
				{Section: "healthcare_bridge", Status: "not_connected", DetailOp: "compare-healthcare-bridge"},
				{Section: "household_risk", Status: "ready", OpportunityCount: 1, HeadlineMetric: &planning.OpportunityMetric{Kind: "umbrella_liability_gap", Value: planning.KnownBalance(planning.USDFromCents(100000000))}, DetailOp: "assess-household-risk"},
				{Section: "goal_feasibility", Status: "ready", OpportunityCount: 1, HeadlineMetric: &planning.OpportunityMetric{Kind: "goal_expected_shortfall", Value: planning.KnownBalance(planning.USDFromCents(2500000))}, DetailOp: "evaluate-goal-feasibility"},
				{Section: "tax_year_position", Status: "not_applicable", OpportunityCount: 0, DetailOp: "project-tax-year-position"},
			},
		},
	}

	var buf bytes.Buffer
	if err := writeReviewDigestHTML(&buf, in); err != nil {
		t.Fatal(err)
	}
	out := buf.String()

	// Check 30-day reserve health computed strictly over [2026-06-15, 2026-07-15].
	for _, want := range []string{
		`data-metric="reserve-lowest-cash">-$115.00</div>`,
		`data-metric="reserve-lowest-date">2026-06-20</div>`,
		`Reserve Breach / Projected Overdraft`,
		`badge-reconciled">reconciled<`,
		`Reconciled close: actual $1,800.00 vs original projection $1,750.00 (variance &#43;$50.00).`,
		// Upcoming bills inside [2026-06-15, 2026-07-15]: Rent $2,000 + Estimated Tax $615 + Insurance $150 = $2,765.00
		`<td>Rent</td>`,
		`<td>Estimated Tax</td>`,
		`<td>Insurance</td>`,
		`Total (3 scheduled)`,
		`$2,765.00`,
		// Review decisions
		`Loan payments first past due in month 14`,
		`Review the $1,200.00 spending shortfall in month 240`,
		`Test reducing annual portfolio withdrawals by $3,000.00 to $57,000.00`,
		`Review College Fund (partially funded). Shortfall of $8,000.00.`,
		// Collapsible 13-section checklist
		`<details class="completeness" id="domain-completeness">`,
		`Domain Completeness Checklist (7 of 14 ready)`,
		`<strong>Household Risk</strong>`,
		`<strong>Risk Protection</strong>`,
		`<strong>Goal Feasibility</strong>`,
		`<strong>Goal Planning</strong>`,
		`planfi --json ops assess-household-risk`,
		`planfi --json ops evaluate-goal-feasibility`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("digest missing expected content %q", want)
		}
	}

	// Out-of-window bills and @bank postings must be excluded from Upcoming Bills.
	for _, excluded := range []string{"Yesterday Bill", "Day 31 Bill", "Imported Bank Card", "-$999.00"} {
		if strings.Contains(out, excluded) {
			t.Fatalf("digest unexpectedly included out-of-window or bank posting %q", excluded)
		}
	}

	// Verify canonical priority tier ordering.
	tiers := []string{
		`data-priority-tier="liquidity_risk"`,
		`data-priority-tier="statutory_deadline"`,
		`data-priority-tier="cash_flow_variance"`,
		`data-priority-tier="tax_optimization"`,
		`data-priority-tier="debt_optimization"`,
		`data-priority-tier="risk_protection"`,
		`data-priority-tier="goal_planning"`,
	}
	prevIdx := -1
	for _, marker := range tiers {
		idx := strings.Index(out, marker)
		if idx < 0 {
			t.Fatalf("missing priority tier group %q", marker)
		}
		if idx <= prevIdx {
			t.Fatalf("priority tier %q appeared out of canonical urgency order", marker)
		}
		prevIdx = idx
	}

	// Verify all 14 sections appear in the checklist.
	for _, sec := range []string{
		"cash_calendar", "bill_variance", "tax_loss_harvesting", "roth_conversion",
		"debt_payoff", "mortgage_refinance", "rmd_qcd", "social_security",
		"education_529", "hsa_strategy", "healthcare_bridge", "household_risk",
		"goal_feasibility", "tax_year_position",
	} {
		if !strings.Contains(out, `data-section="`+sec+`"`) {
			t.Fatalf("checklist missing domain section %q", sec)
		}
	}
}

func TestReviewHTMLArchivedAndNoBriefModes(t *testing.T) {
	t.Run("archived_show", func(t *testing.T) {
		var buf bytes.Buffer
		err := writeReviewDigestHTML(&buf, reviewDigestInput{
			Snapshot: invest.ReviewSnapshot{
				Scenario:      "default",
				AsOf:          "2024-10-31",
				EngineVersion: "v1.0.0",
				RulesVersion:  "2026.1",
				CashSource:    "manual balance on 2024-10-31",
				Balances:      map[string]float64{"totalNetWorth": 30200, "liquidNetWorth": 30200, "cashValue": 5100, "stockValue": 25100},
				Archived:      true,
				ArchivedMode:  "show",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		for _, want := range []string{
			`id="archived-banner"`,
			`Archived Snapshot View (-show 2024-10-31)`,
			`Live monthly cash flow and 30-day reserve health queries are omitted`,
			`Live 14-domain opportunity brief is omitted for archived review snapshots`,
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("archived -show missing %q", want)
			}
		}
		if strings.Contains(out, `id="domain-completeness"`) {
			t.Fatalf("archived -show must omit live opportunity brief checklist")
		}
	})

	t.Run("archived_replay", func(t *testing.T) {
		var buf bytes.Buffer
		err := writeReviewDigestHTML(&buf, reviewDigestInput{
			Snapshot: invest.ReviewSnapshot{
				Scenario:      "default",
				AsOf:          "2024-10-31",
				EngineVersion: "v1.0.0",
				RulesVersion:  "2026.1",
				CashSource:    "manual balance on 2024-10-31",
				Balances:      map[string]float64{"totalNetWorth": 30200, "liquidNetWorth": 30200, "cashValue": 5100, "stockValue": 25100},
				Archived:      true,
				ArchivedMode:  "replay",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if !strings.Contains(out, `Archived Snapshot View (-replay 2024-10-31)`) ||
			!strings.Contains(out, `Verified against the saved results using frozen inputs.`) {
			t.Fatalf("archived -replay banner unexpected")
		}
	})

	t.Run("live_no_brief_and_empty_bills", func(t *testing.T) {
		var buf bytes.Buffer
		err := writeReviewDigestHTML(&buf, reviewDigestInput{
			Snapshot: invest.ReviewSnapshot{
				Scenario:      "default",
				AsOf:          "2026-06-15",
				EngineVersion: "v1.0.0",
				RulesVersion:  "2026.1",
				CashSource:    "scenario assumption",
				Balances:      map[string]float64{"totalNetWorth": 1000, "liquidNetWorth": 1000, "cashValue": 1000, "stockValue": 0},
				NoBrief:       true,
			},
			BudgetMonth: &planning.BudgetMonth{
				Month:         "2026-06",
				Opening:       planning.KnownBalance(planning.USDFromCents(100000)),
				Closing:       planning.KnownBalance(planning.USDFromCents(100000)),
				ClosingSource: "projected",
			},
			CashCalendar: &planning.CashCalendar{
				Month:        "2026-06",
				ThroughMonth: "2026-07",
				Days:         []planning.CashDay{{Date: "2026-06-15", Closing: planning.KnownBalance(planning.USDFromCents(100000))}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if !strings.Contains(out, `id="brief-omitted"`) ||
			!strings.Contains(out, `id="bills-empty"`) ||
			!strings.Contains(out, `No scheduled Budget expenses between 2026-06-15 and 2026-07-15.`) ||
			strings.Contains(out, `id="domain-completeness"`) {
			t.Fatalf("-no-brief / empty bills output unexpected:\n%s", out)
		}
	})
}
