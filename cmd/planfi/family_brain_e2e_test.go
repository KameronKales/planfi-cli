package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/mcp"
	"github.com/KameronKales/planfi-cli/planning"
)

const familyBrainAsOf = "2026-06-15"

var (
	familyBrainMemOnce sync.Once
	familyBrainMemMu   sync.RWMutex
	familyBrainMemMap  = map[string]household.Store{}
)

type nonClosingStore struct {
	household.Store
}

func (nonClosingStore) Close() error { return nil }

func registerFamilyBrainMemoryStore(t *testing.T, key string) (string, household.Store) {
	t.Helper()
	familyBrainMemOnce.Do(func() {
		if err := planning.RegisterStore("familybrainmem", func(_ context.Context, target string) (household.Store, error) {
			id := strings.TrimPrefix(target, "familybrainmem://")
			familyBrainMemMu.RLock()
			s, ok := familyBrainMemMap[id]
			familyBrainMemMu.RUnlock()
			if !ok {
				return nil, fmt.Errorf("unknown test memory store %q", id)
			}
			return nonClosingStore{Store: s}, nil
		}); err != nil {
			panic(fmt.Sprintf("register familybrainmem store: %v", err))
		}
	})

	store := memory.New()
	familyBrainMemMu.Lock()
	familyBrainMemMap[key] = store
	familyBrainMemMu.Unlock()
	t.Cleanup(func() {
		familyBrainMemMu.Lock()
		delete(familyBrainMemMap, key)
		familyBrainMemMu.Unlock()
		_ = store.Close()
	})
	return "familybrainmem://" + key, store
}

func familyBrainUSD(t *testing.T, amount string) planning.USD {
	t.Helper()
	u, err := planning.ParseUSD(amount)
	if err != nil {
		t.Fatalf("ParseUSD(%q): %v", amount, err)
	}
	return u
}

func formatFamilyBrainUSD(u planning.USD) string {
	cents := u.Cents()
	neg := cents < 0
	if neg {
		cents = -cents
	}
	whole := cents / 100
	frac := cents % 100
	raw := fmt.Sprintf("%d", whole)
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	b.WriteByte('$')
	for i := 0; i < len(raw); i++ {
		if i > 0 && (len(raw)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteByte(raw[i])
	}
	fmt.Fprintf(&b, ".%02d", frac)
	return b.String()
}

func buildFamilyBrainScenarioPlan(t *testing.T) planning.Plan {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "examples", "marketplace-household.json"))
	if err != nil {
		t.Fatalf("read marketplace-household.json: %v", err)
	}
	var doc struct {
		Plan planning.Plan `json:"plan"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal marketplace-household.json: %v", err)
	}
	plan := doc.Plan
	plan.Age = new(62.0)
	plan.RetirementAge = new(62.0)
	plan.Years = 30
	plan.LifeExpectancy = new(90.0)
	plan.Stocks.InitialValue = familyBrainUSD(t, "120000.00")
	plan.Stocks.MonthlyContribution = familyBrainUSD(t, "0.00")
	plan.Stocks.AnnualAppreciationRate = 0.07
	plan.Cash = &planning.Cash{
		InitialValue:           familyBrainUSD(t, "100000.00"),
		MonthlyContribution:    familyBrainUSD(t, "0.00"),
		AnnualAppreciationRate: 0,
	}

	// HouseholdRMD: Traditional + Roth IRA pair + 2026 Marketplace ACA near 400% FPL ($62,500 vs $62,600).
	magi := familyBrainUSD(t, "62500.00")
	plan.DesiredAnnualSpend = &magi
	plan.HouseholdRMD.FirstCalendarYear = 2026
	plan.HouseholdRMD.FilingStatus = planning.FilingStatusSingle
	plan.HouseholdRMD.OtherOrdinaryIncome = magi
	plan.HouseholdRMD.Conversions = nil
	owner := "Alex"
	tradID := "trad-1"
	zeroBasis := familyBrainUSD(t, "0.00")
	plan.HouseholdRMD.Accounts = []planning.HouseholdIRA{{
		ID:                        &tradID,
		OwnerID:                   &owner,
		BirthYear:                 1964,
		PriorDecemberBalance:      familyBrainUSD(t, "180000.00"),
		AnnualReturn:              0,
		OpeningNondeductibleBasis: &zeroBasis,
	}}
	plan.HouseholdRMD.RothAccounts = []planning.HouseholdRothIRA{{
		ID:             "roth-1",
		OwnerID:        owner,
		OpeningBalance: familyBrainUSD(t, "35000.00"),
		AnnualReturn:   0,
	}}
	plan.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
		TaxpayerBirthDates: []string{"1964-06-15"},
	}
	plan.HouseholdRMD.IncomeTaxFunding.SocialSecurityTax = &planning.SocialSecurityTaxElection{
		AnnualTaxExemptInterest: familyBrainUSD(t, "0.00"),
		WithholdingRate:         0,
	}
	plan.HouseholdRMD.MarketplaceCoverage.StartMonth = "2026-01"
	plan.HouseholdRMD.MarketplaceCoverage.EndMonth = "2026-12"

	// SocialSecurity: 1964 earner, PIA $2,500.00 at FRA 67, earner_death at age 90.
	age62 := 62.0
	zero := familyBrainUSD(t, "0.00")
	notWorking := planning.EarnersWorkStatusKindNotWorking
	plan.Earners = []planning.Earner{{
		Name:          &owner,
		Age:           age62,
		RetirementAge: &age62,
		AnnualSalary:  &zero,
		WorkStatus:    &notWorking,
	}}
	earnerIdx := planning.Integer(0)
	fra := 67.0
	plan.SocialSecurity = []planning.SocialSecurity{{
		EarnerIndex:   &earnerIdx,
		StartAge:      67,
		FRA:           &fra,
		MonthlyAmount: familyBrainUSD(t, "2500.00"),
	}}
	plan.LifeEvents = []planning.LifeEvent{{
		Type:        planning.LifeEventsTypeKindEarnerDeath,
		Year:        28.0 + 5.0/12.0,
		EarnerIndex: 0,
	}}

	// HSARetirement: individual single household paired with saved HSA account and unreimbursed receipt.
	cov := planning.EarnersTaxAdvantagedAccountsHSACoverageTypeKindIndividual
	filing := planning.FilingStatusSingle
	hsaBal := familyBrainUSD(t, "14000.00")
	hsaContrib := familyBrainUSD(t, "0.00")
	hsaRet := 0.07
	medSpend := familyBrainUSD(t, "2500.00")
	margRate := 0.22
	taxableInc := familyBrainUSD(t, "62500.00")
	mode := planning.HSARetirementDrawdownModeKindMedicalFirst
	plan.HSARetirement = &planning.HSARetirement{
		CurrentAge:                  62,
		RetirementAge:               65,
		CoverageType:                &cov,
		FilingStatus:                &filing,
		CurrentHSABalance:           &hsaBal,
		AnnualContribution:          &hsaContrib,
		ExpectedReturn:              &hsaRet,
		AnnualQualifiedMedicalSpend: &medSpend,
		MarginalRateOverride:        &margRate,
		CurrentTaxableIncome:        &taxableInc,
		DrawdownMode:                &mode,
	}
	return plan
}

func seedFamilyCentralBrainHousehold(t *testing.T, ctx context.Context, h *planning.Household) {
	t.Helper()

	// 1. Budget: opening cash, monthly income, upcoming 30-day bills, and imported bank posting triggering bill variance.
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", familyBrainUSD(t, "12500.00"), ""); err != nil {
		t.Fatalf("set opening cash: %v", err)
	}
	entries := []planning.Entry{
		{
			ID:        "paycheck",
			Name:      "Monthly Paycheck",
			Kind:      "income",
			Frequency: "monthly",
			StartDate: "2026-06-01",
			Amount:    familyBrainUSD(t, "6200.00"),
		},
		{
			ID:        "internet",
			Name:      "Fiber Internet",
			Kind:      "expense",
			Frequency: "monthly",
			StartDate: "2026-06-05",
			Amount:    familyBrainUSD(t, "80.00"),
		},
		{
			ID:        "rent",
			Name:      "Home HOA & Tax Reserve",
			Kind:      "expense",
			Frequency: "monthly",
			StartDate: "2026-06-20",
			Amount:    familyBrainUSD(t, "2400.00"),
		},
		{
			ID:        "insurance",
			Name:      "Auto & Umbrella Insurance",
			Kind:      "expense",
			Frequency: "monthly",
			StartDate: "2026-07-05",
			Amount:    familyBrainUSD(t, "185.50"),
		},
		{
			ID:        "far-bill",
			Name:      "Day 35 Annual Membership",
			Kind:      "expense",
			Frequency: "once",
			StartDate: "2026-07-20",
			Amount:    familyBrainUSD(t, "310.00"),
		},
	}
	for _, entry := range entries {
		if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
			t.Fatalf("save entry %s: %v", entry.ID, err)
		}
	}
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "checking",
		BankID:      "bank-1",
		AccountID:   "acct-1",
		Statement:   "Date,Payee,Ref,Amount\n2026-06-05,Fiber Internet Autopay,fit-internet-1,-95.43\n",
		CSVMapping: &planning.BankCSVMapping{
			AccountType:     "deposit",
			Currency:        "USD",
			DateFormat:      "YYYY-MM-DD",
			DateColumn:      "Date",
			PayeeColumn:     "Payee",
			ReferenceColumn: "Ref",
			AmountColumn:    "Amount",
		},
	}); err != nil {
		t.Fatalf("import bank statement: %v", err)
	}

	// 2. Taxable brokerage account with unrealized-loss lot + saved market quote (TLH).
	vtiBasis := familyBrainUSD(t, "30000.00")
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "taxable-1",
			Name:        "Joint Taxable Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Example Brokerage",
			Kind:        "brokerage",
			AsOf:        familyBrainAsOf,
			Balance:     planning.KnownBalance(familyBrainUSD(t, "24000.00")),
			Holdings: []planning.InvestmentHolding{{
				Name:       "Vanguard Total Stock Market ETF",
				Symbol:     "VTI",
				AssetClass: planning.RebalancingHoldingsAssetClassKindUsEquity,
				Value:      familyBrainUSD(t, "24000.00"),
				CostBasis:  &vtiBasis,
				Lot: &planning.BrokerageLot{
					ID:       "lot-vti-1",
					Acquired: "2025-01-10",
					Shares:   100,
				},
			}},
		},
	}); err != nil {
		t.Fatalf("save taxable account: %v", err)
	}
	vtiPrice, err := planning.ParseUnitPrice("240.00")
	if err != nil {
		t.Fatalf("ParseUnitPrice: %v", err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
		Symbol: "VTI",
		AsOf:   time.Date(2026, 6, 15, 20, 0, 0, 0, time.UTC),
		Price:  vtiPrice,
		Source: "synthetic-e2e",
	}}); err != nil {
		t.Fatalf("save quotes: %v", err)
	}

	// 3. Active LenderLoans: mortgage originated 24 months before asOf with PMI + high-APR & small-balance debts.
	mortAPR := 0.06875
	mortMin := familyBrainUSD(t, "2365.00")
	mortTerm := 360
	cardAPR := 0.2299
	cardMin := familyBrainUSD(t, "140.00")
	autoAPR := 0.059
	autoMin := familyBrainUSD(t, "110.00")
	loans := []planning.LenderLoan{
		{
			ID:                 "mortgage-home",
			Date:               "2024-06-15",
			Principal:          familyBrainUSD(t, "360000.00"),
			DefaultAPR:         &mortAPR,
			DefaultMinPayment:  &mortMin,
			OriginalTermMonths: &mortTerm,
			PMI: &planning.MortgagePMIQuote{
				Monthly: familyBrainUSD(t, "180.00"),
				Months:  60,
			},
		},
		{
			ID:                "card-high-apr",
			Date:              "2025-01-15",
			Principal:         familyBrainUSD(t, "4200.00"),
			DefaultAPR:        &cardAPR,
			DefaultMinPayment: &cardMin,
		},
		{
			ID:                "auto-small",
			Date:              "2025-03-15",
			Principal:         familyBrainUSD(t, "1850.00"),
			DefaultAPR:        &autoAPR,
			DefaultMinPayment: &autoMin,
		},
	}
	for _, loan := range loans {
		if _, err := h.SaveLenderLoan(ctx, loan); err != nil {
			t.Fatalf("save lender loan %s: %v", loan.ID, err)
		}
	}

	// 4. Saved 529 account (openedOn tested) and saved HSA account + unreimbursed HSA receipt.
	basis529 := familyBrainUSD(t, "17000.00")
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:                "kid-529",
			Name:              "College 529",
			Owners:            []string{"Alex"},
			Institution:       "Example 529",
			Kind:              "529",
			OpenedOn:          "2018-09-01",
			AsOf:              familyBrainAsOf,
			Balance:           planning.KnownBalance(familyBrainUSD(t, "24500.00")),
			ContributionBasis: &basis529,
		},
	}); err != nil {
		t.Fatalf("save 529 account: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "hsa-family",
			Name:        "Family HSA",
			Owners:      []string{"Alex"},
			Institution: "Example HSA",
			Kind:        "hsa",
			OpenedOn:    "2020-01-01",
			AsOf:        familyBrainAsOf,
			Balance:     planning.KnownBalance(familyBrainUSD(t, "14000.00")),
		},
	}); err != nil {
		t.Fatalf("save HSA account: %v", err)
	}
	if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
		Receipt: planning.HSAReceipt{
			ID:           "rx-dental-1",
			HSAAccountID: "hsa-family",
			ServiceDate:  "2025-05-10",
			Provider:     "Example Dental",
			Amount:       familyBrainUSD(t, "1250.50"),
		},
	}); err != nil {
		t.Fatalf("save HSA receipt: %v", err)
	}

	// 5. Saved scenario with HouseholdRMD (Trad + Roth IRA + Marketplace ACA), SocialSecurity, and HSARetirement.
	if _, err := h.CreateScenario(ctx, "default", buildFamilyBrainScenarioPlan(t)); err != nil {
		t.Fatalf("create default scenario: %v", err)
	}
}

func runCLIWithTarget(t *testing.T, ctx context.Context, target string, stdin string, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	fullArgs := append([]string{"--db", target}, args...)
	if err := cli.Run(ctx, fullArgs, strings.NewReader(stdin), &out); err != nil {
		t.Fatalf("cli.Run(%v) failed: %v\nstdout:\n%s", fullArgs, err, out.String())
	}
	return out.String()
}

func findSectionByName(t *testing.T, res planning.OpportunityBriefResult, name string) planning.OpportunitySectionSummary {
	t.Helper()
	for _, sec := range res.Sections {
		if sec.Section == name {
			return sec
		}
	}
	t.Fatalf("section %q not found in %+v", name, res.Sections)
	return planning.OpportunitySectionSummary{}
}

func decodeMCPToolText[T any](t *testing.T, resp mcp.Response) (T, bool) {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("unexpected JSON-RPC error: %+v", resp.Error)
	}
	rawResult, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatalf("marshal mcp result: %v", err)
	}
	var toolRes struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(rawResult, &toolRes); err != nil {
		t.Fatalf("unmarshal CallToolResult: %v (%s)", err, rawResult)
	}
	if len(toolRes.Content) != 1 || toolRes.Content[0].Type != "text" {
		t.Fatalf("expected single text content block, got %s", rawResult)
	}
	var payload T
	if err := json.Unmarshal([]byte(toolRes.Content[0].Text), &payload); err != nil {
		t.Fatalf("unmarshal tool text payload: %v (%s)", err, toolRes.Content[0].Text)
	}
	return payload, toolRes.IsError
}

func TestFamilyCentralBrainEndToEndCrossStoreAndSurfaces(t *testing.T) {
	ctx := context.Background()

	memTarget, _ := registerFamilyBrainMemoryStore(t, t.Name())
	sqlitePath := filepath.Join(t.TempDir(), "family-central-brain.sqlite")

	type storeSpec struct {
		name       string
		target     string
		sqlitePath string
	}
	stores := []storeSpec{
		{name: "memory", target: memTarget},
		{name: "sqlite", target: sqlitePath, sqlitePath: sqlitePath},
	}

	var (
		refBriefJSON  []byte
		refHTML       string
		refReviewJSON []byte
	)

	for _, st := range stores {
		t.Run(st.name, func(t *testing.T) {
			h, err := planning.Open(ctx, st.target)
			if err != nil {
				t.Fatalf("open %s store: %v", st.name, err)
			}
			seedFamilyCentralBrainHousehold(t, ctx, h)
			beforeState, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("state summary before: %v", err)
			}
			if err := h.Close(); err != nil {
				t.Fatalf("close after seed: %v", err)
			}

			var sqliteBeforeBytes []byte
			if st.sqlitePath != "" {
				sqliteBeforeBytes, err = os.ReadFile(st.sqlitePath)
				if err != nil {
					t.Fatalf("read sqlite bytes before: %v", err)
				}
			}

			// -----------------------------------------------------------------
			// Surface 1: household-opportunity-brief (Go planning API + CLI JSON)
			// -----------------------------------------------------------------
			hRead, err := planning.OpenReadOnly(ctx, st.target)
			if err != nil {
				t.Fatalf("open read-only %s: %v", st.name, err)
			}
			goBrief, err := hRead.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: familyBrainAsOf})
			if err != nil {
				t.Fatalf("Go OpportunityBrief: %v", err)
			}
			goReview, err := hRead.HouseholdReview(ctx, planning.HouseholdReviewRequest{AsOf: familyBrainAsOf})
			if err != nil {
				t.Fatalf("Go HouseholdReview: %v", err)
			}
			goBriefWithRefi, err := hRead.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf: familyBrainAsOf,
				MortgageRefinance: &planning.MortgageRefinanceBriefInput{
					LoanID:          "mortgage-home",
					NewAnnualRate:   0.055,
					NewTermMonths:   360,
					ClosingCostMode: "upfront_cash",
					ClosingCosts:    familyBrainUSD(t, "4500.00"),
					NewPMI:          &planning.MortgagePMIQuote{Monthly: familyBrainUSD(t, "0.00"), Months: 0},
					HorizonMonths:   60,
				},
			})
			if err != nil {
				t.Fatalf("Go OpportunityBrief with refinance override: %v", err)
			}
			if err := hRead.Close(); err != nil {
				t.Fatalf("close read-only: %v", err)
			}

			cliBriefOut := runCLIWithTarget(t, ctx, st.target, `{"asOf":"`+familyBrainAsOf+`"}`, "--json", "ops", "household-opportunity-brief")
			var cliBriefEnv struct {
				OK     bool                            `json:"ok"`
				Result planning.OpportunityBriefResult `json:"result"`
			}
			if err := json.Unmarshal([]byte(cliBriefOut), &cliBriefEnv); err != nil {
				t.Fatalf("decode CLI brief envelope: %v\n%s", err, cliBriefOut)
			}
			if !cliBriefEnv.OK {
				t.Fatalf("CLI household-opportunity-brief not ok: %s", cliBriefOut)
			}

			goBriefJSON, err := json.Marshal(goBrief)
			if err != nil {
				t.Fatalf("marshal goBrief: %v", err)
			}
			cliBriefJSON, err := json.Marshal(cliBriefEnv.Result)
			if err != nil {
				t.Fatalf("marshal cliBrief: %v", err)
			}
			if !bytes.Equal(goBriefJSON, cliBriefJSON) {
				t.Fatalf("Go API vs CLI JSON opportunity brief mismatch:\nGo:  %s\nCLI: %s", goBriefJSON, cliBriefJSON)
			}
			if len(goBrief.Sections) != 14 {
				t.Fatalf("expected 14 canonical sections, got %d", len(goBrief.Sections))
			}

			// Verify every domain's expected auto-hydration status and key numerical invariants.
			wantStatuses := map[string]string{
				"cash_calendar":       "ready",
				"bill_variance":       "ready",
				"tax_loss_harvesting": "ready",
				"roth_conversion":     "ready",
				"debt_payoff":         "ready",
				"mortgage_refinance":  "insufficient_input",
				"rmd_qcd":             "ready",
				"social_security":     "ready",
				"education_529":       "not_applicable",
				"hsa_strategy":        "ready",
				"healthcare_bridge":   "ready",
				"household_risk":      "insufficient_input",
				"goal_feasibility":    "insufficient_input",
				"tax_year_position":   "not_applicable",
			}
			for secName, wantStatus := range wantStatuses {
				sec := findSectionByName(t, goBrief, secName)
				if sec.Status != wantStatus {
					t.Fatalf("section %s status = %q, want %q (diagnostics: %+v)", secName, sec.Status, wantStatus, sec.Diagnostics)
				}
			}

			// Verify elapsed-month loan/PMI adjustment (24 months elapsed: 360->336 remaining, 60->36 PMI remaining).
			mortSec := findSectionByName(t, goBrief, "mortgage_refinance")
			if len(mortSec.Diagnostics) != 1 || mortSec.Diagnostics[0].Code != "missing_refinance_offer" ||
				!strings.Contains(mortSec.Diagnostics[0].Message, "336 months remaining") ||
				!strings.Contains(mortSec.Diagnostics[0].Message, "36 PMI months remaining") {
				t.Fatalf("mortgage_refinance auto diagnostic = %+v, want elapsed-month adjusted 336/36 months", mortSec.Diagnostics)
			}
			if secRefi := findSectionByName(t, goBriefWithRefi, "mortgage_refinance"); secRefi.Status != "ready" || secRefi.OpportunityCount != 1 {
				t.Fatalf("mortgage_refinance inline override = %+v, want ready with 1 opportunity", secRefi)
			}

			// Verify 529 openedOn 15-year seasoning check cites 2033-09-01 maturity.
			edSec := findSectionByName(t, goBrief, "education_529")
			if len(edSec.Diagnostics) != 1 || edSec.Diagnostics[0].Code != "account_under_15_years" ||
				!strings.Contains(edSec.Diagnostics[0].Message, "2033-09-01") {
				t.Fatalf("education_529 diagnostic = %+v, want account_under_15_years citing 2033-09-01", edSec.Diagnostics)
			}

			// Verify TLH gross loss ($6,000.00), bill variance ($15.43), debt payoff (> $0), and ACA 400% FPL cliff.
			tlhSec := findSectionByName(t, goBrief, "tax_loss_harvesting")
			if tlhSec.HeadlineMetric == nil {
				t.Fatalf("TLH headline metric is nil: %+v", tlhSec)
			}
			if tlhVal, ok := tlhSec.HeadlineMetric.Value.Value(); !ok || tlhVal != familyBrainUSD(t, "6000.00") {
				t.Fatalf("TLH headline = (%s, %v), want $6,000.00", tlhVal, ok)
			}
			bvSec := findSectionByName(t, goBrief, "bill_variance")
			if bvSec.OpportunityCount != 1 {
				t.Fatalf("bill_variance opportunityCount = %d, want 1 (%+v)", bvSec.OpportunityCount, bvSec)
			}
			foundBV := false
			for _, opp := range goBrief.Opportunities {
				if opp.ID == "bill_variance:changed:internet:2026-06-05" {
					if v, ok := opp.Metric.Value.Value(); !ok || v != familyBrainUSD(t, "15.43") {
						t.Fatalf("bill_variance item metric = (%s, %v), want $15.43", v, ok)
					}
					foundBV = true
					break
				}
			}
			if !foundBV {
				t.Fatalf("expected bill_variance:changed:internet:2026-06-05 in %+v", goBrief.Opportunities)
			}
			debtSec := findSectionByName(t, goBrief, "debt_payoff")
			if debtSec.HeadlineMetric == nil {
				t.Fatalf("debt_payoff headline metric is nil: %+v", debtSec)
			}
			if debtVal, ok := debtSec.HeadlineMetric.Value.Value(); !ok || debtVal.Cents() <= 0 {
				t.Fatalf("debt_payoff headline = (%s, %v), want > $0.00", debtVal, ok)
			}
			foundFPLCliff := false
			for _, opp := range goBrief.Opportunities {
				if opp.ID == "healthcare_bridge:fpl_cliff_400" {
					foundFPLCliff = true
					break
				}
			}
			if !foundFPLCliff {
				t.Fatalf("expected healthcare_bridge:fpl_cliff_400 opportunity in %+v", goBrief.Opportunities)
			}

			// -----------------------------------------------------------------
			// Surface 2: planfi review --html (cross-surface numerical consistency & CSP)
			// -----------------------------------------------------------------
			htmlDigest := runCLIWithTarget(t, ctx, st.target, "", "review", "--html", "-as-of", familyBrainAsOf)
			if strings.Contains(strings.ToLower(htmlDigest), "<script") ||
				strings.Contains(htmlDigest, "http://") ||
				strings.Contains(htmlDigest, "https://") {
				t.Fatalf("HTML digest violated zero-script / zero-external-URL security posture")
			}

			openCash, ok := goReview.BudgetMonth.Opening.Value()
			if !ok {
				t.Fatalf("expected known budget opening cash")
			}
			closeCash, ok := goReview.BudgetMonth.Closing.Value()
			if !ok {
				t.Fatalf("expected known budget closing cash")
			}
			if goReview.UpcomingBills.Count != 3 || goReview.UpcomingBills.Total != familyBrainUSD(t, "2665.50") {
				t.Fatalf("HouseholdReview upcomingBills = (%d, %s), want (3, $2,665.50)", goReview.UpcomingBills.Count, goReview.UpcomingBills.Total)
			}
			for _, want := range []string{
				"<!doctype html>",
				reviewHTMLStrictCSP,
				`data-metric="total-net-worth">` + formatFamilyBrainUSD(goReview.Review.NetWorth) + `</div>`,
				`data-metric="liquid-net-worth">` + formatFamilyBrainUSD(goReview.Review.LiquidNetWorth) + `</div>`,
				`data-metric="budget-opening-cash">` + formatFamilyBrainUSD(openCash) + `</div>`,
				`data-metric="budget-closing-cash">` + formatFamilyBrainUSD(closeCash) + `</div>`,
				`<td>Home HOA &amp; Tax Reserve</td>`,
				`<td>Fiber Internet</td>`,
				`<td>Auto &amp; Umbrella Insurance</td>`,
				fmt.Sprintf("Total (%d scheduled)", goReview.UpcomingBills.Count),
				formatFamilyBrainUSD(goReview.UpcomingBills.Total),
				`&#43;$15.43`,
				`$6,000.00`,
				`<details class="completeness" id="domain-completeness">`,
				`data-section="cash_calendar"`,
				`data-section="healthcare_bridge"`,
				`data-section="household_risk"`,
				`data-section="goal_feasibility"`,
			} {
				if !strings.Contains(htmlDigest, want) {
					t.Fatalf("HTML digest missing %q", want)
				}
			}
			if strings.Contains(htmlDigest, "Day 35 Annual Membership") {
				t.Fatalf("HTML digest unexpectedly included bill beyond asOf+30d")
			}

			// -----------------------------------------------------------------
			// Surface 3: planfi mcp (5 curated tools in read-only mode, then --allow-writes)
			// -----------------------------------------------------------------
			inR, inW := io.Pipe()
			outR, outW := io.Pipe()
			serveCtx, cancel := context.WithCancel(ctx)
			defer cancel()

			done := make(chan error, 1)
			go func() {
				done <- cli.Run(serveCtx, []string{"--db", st.target, "mcp"}, inR, outW)
				_ = outW.Close()
			}()

			reader := bufio.NewReader(outR)
			sendAndRecv := func(frame string) mcp.Response {
				t.Helper()
				if _, err := io.WriteString(inW, frame+"\n"); err != nil {
					t.Fatalf("write mcp frame: %v", err)
				}
				line, err := reader.ReadString('\n')
				if err != nil {
					t.Fatalf("read mcp response: %v", err)
				}
				var resp mcp.Response
				if err := json.Unmarshal([]byte(line), &resp); err != nil {
					t.Fatalf("non-JSON-RPC line %q: %v", line, err)
				}
				if resp.JSONRPC != mcp.JSONRPCVersion {
					t.Fatalf("unexpected jsonrpc %q", resp.JSONRPC)
				}
				return resp
			}

			// Initialize + notifications/initialized.
			initResp := sendAndRecv(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
			if initResp.Error != nil {
				t.Fatalf("mcp initialize error: %+v", initResp.Error)
			}
			if _, err := io.WriteString(inW, "{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n"); err != nil {
				t.Fatalf("write initialized notification: %v", err)
			}

			// Verify exact 5 curated tools.
			listResp := sendAndRecv(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
			listBytes, _ := json.Marshal(listResp.Result)
			var listResult struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			}
			if err := json.Unmarshal(listBytes, &listResult); err != nil {
				t.Fatalf("unmarshal tools/list: %v", err)
			}
			gotTools := make([]string, 0, len(listResult.Tools))
			for _, tool := range listResult.Tools {
				gotTools = append(gotTools, tool.Name)
			}
			slices.Sort(gotTools)
			wantTools := []string{
				"planfi_guide",
				"planfi_household_review",
				"planfi_opportunity_brief",
				"planfi_ops_catalog",
				"planfi_ops_sample",
				"planfi_ops_schema",
				"planfi_run_op",
			}
			if !reflect.DeepEqual(gotTools, wantTools) {
				t.Fatalf("tools/list = %v, want %v", gotTools, wantTools)
			}

			// Tool 1: planfi_household_review
			revResp := sendAndRecv(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"` + familyBrainAsOf + `"}}}`)
			mcpReview, isErr := decodeMCPToolText[planning.HouseholdReviewResult](t, revResp)
			if isErr {
				t.Fatalf("planfi_household_review returned isError=true")
			}
			goReviewJSON, _ := json.Marshal(goReview)
			mcpReviewJSON, _ := json.Marshal(mcpReview)
			if !bytes.Equal(goReviewJSON, mcpReviewJSON) {
				t.Fatalf("MCP planfi_household_review mismatch:\nGo:  %s\nMCP: %s", goReviewJSON, mcpReviewJSON)
			}

			// Tool 2: planfi_opportunity_brief
			briefResp := sendAndRecv(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_opportunity_brief","arguments":{"asOf":"` + familyBrainAsOf + `"}}}`)
			mcpBrief, isErr := decodeMCPToolText[planning.OpportunityBriefResult](t, briefResp)
			if isErr {
				t.Fatalf("planfi_opportunity_brief returned isError=true")
			}
			mcpBriefJSON, _ := json.Marshal(mcpBrief)
			if !bytes.Equal(goBriefJSON, mcpBriefJSON) {
				t.Fatalf("MCP planfi_opportunity_brief mismatch:\nGo:  %s\nMCP: %s", goBriefJSON, mcpBriefJSON)
			}

			// Tool 3: planfi_ops_catalog
			catResp := sendAndRecv(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"scenarios"}}}`)
			catPayload, isErr := decodeMCPToolText[struct {
				AllowWrites bool `json:"allowWrites"`
				Count       int  `json:"count"`
				Operations  []struct {
					Name      string `json:"name"`
					Permitted bool   `json:"permitted"`
				} `json:"operations"`
			}](t, catResp)
			if isErr || catPayload.AllowWrites || catPayload.Count == 0 {
				t.Fatalf("unexpected planfi_ops_catalog payload: %+v (isErr=%v)", catPayload, isErr)
			}
			foundBriefOp := false
			for _, op := range catPayload.Operations {
				if op.Name == "household-opportunity-brief" && op.Permitted {
					foundBriefOp = true
				}
			}
			if !foundBriefOp {
				t.Fatalf("planfi_ops_catalog missing permitted household-opportunity-brief")
			}

			// Tool 4: planfi_ops_schema
			schemaResp := sendAndRecv(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_ops_schema","arguments":{"operation":"household-opportunity-brief","includeExample":true}}}`)
			schemaPayload, isErr := decodeMCPToolText[struct {
				Name          string         `json:"name"`
				Permitted     bool           `json:"permitted"`
				RequestSchema map[string]any `json:"requestSchema"`
			}](t, schemaResp)
			if isErr || schemaPayload.Name != "household-opportunity-brief" || !schemaPayload.Permitted {
				t.Fatalf("unexpected planfi_ops_schema payload: %+v (isErr=%v)", schemaPayload, isErr)
			}

			// Tool 5: planfi_run_op (read-only succeeds, write blocked)
			stateResp := sendAndRecv(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-state","request":{}}}}`)
			statePayload, isErr := decodeMCPToolText[struct {
				Operation string                  `json:"operation"`
				Result    planning.HouseholdState `json:"result"`
			}](t, stateResp)
			if isErr || statePayload.Operation != "household-state" || statePayload.Result.Digest != beforeState.Digest {
				t.Fatalf("planfi_run_op household-state = (%+v, isErr=%v), want digest %q", statePayload, isErr, beforeState.Digest)
			}

			blockedResp := sendAndRecv(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-entry","request":{"entry":{"id":"water","name":"Water Utility","kind":"expense","frequency":"monthly","startDate":"2026-06-01","amount":{"currency":"USD","amount":"42.25"}}}}}}`)
			blockedPayload, isErr := decodeMCPToolText[struct {
				Code string `json:"code"`
			}](t, blockedResp)
			if !isErr || blockedPayload.Code != "write_not_permitted" {
				t.Fatalf("expected write_not_permitted in read-only mode, got (%+v, isErr=%v)", blockedPayload, isErr)
			}

			// Clean EOF shutdown.
			_ = inW.Close()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("mcp server error on EOF: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("mcp server did not exit on EOF")
			}

			// Verify zero mutation during read-only session (SQLite bytes & StateSummary digest).
			if st.sqlitePath != "" {
				sqliteAfterBytes, err := os.ReadFile(st.sqlitePath)
				if err != nil {
					t.Fatalf("read sqlite bytes after: %v", err)
				}
				if !bytes.Equal(sqliteBeforeBytes, sqliteAfterBytes) {
					t.Fatal("SQLite file bytes changed during read-only MCP session")
				}
			}
			hAfterRO, err := planning.OpenReadOnly(ctx, st.target)
			if err != nil {
				t.Fatalf("reopen read-only: %v", err)
			}
			afterROState, err := hAfterRO.StateSummary(ctx)
			_ = hAfterRO.Close()
			if err != nil {
				t.Fatalf("state summary after RO: %v", err)
			}
			if afterROState.Digest != beforeState.Digest {
				t.Fatalf("StateSummary digest changed during read-only session: %q != %q", afterROState.Digest, beforeState.Digest)
			}

			// Cross-store parity assertions (memory == sqlite across all three surfaces,
			// normalizing wall-clock SnapshotDigest from separate seeding timestamps).
			normBrief := goBrief
			if normBrief.SnapshotDigest == "" {
				t.Fatalf("expected non-empty OpportunityBrief.SnapshotDigest")
			}
			normBrief.SnapshotDigest = ""
			normBriefJSON, _ := json.Marshal(normBrief)

			normReview := goReview
			if normReview.SnapshotDigest == "" {
				t.Fatalf("expected non-empty HouseholdReview.SnapshotDigest")
			}
			normReview.SnapshotDigest = ""
			normReviewJSON, _ := json.Marshal(normReview)

			if refBriefJSON == nil {
				refBriefJSON = normBriefJSON
				refHTML = htmlDigest
				refReviewJSON = normReviewJSON
			} else {
				if !bytes.Equal(refBriefJSON, normBriefJSON) {
					t.Fatalf("memory vs sqlite OpportunityBrief mismatch:\nmemory: %s\nsqlite: %s", refBriefJSON, normBriefJSON)
				}
				if refHTML != htmlDigest {
					t.Fatalf("memory vs sqlite review --html digest mismatch")
				}
				if !bytes.Equal(refReviewJSON, normReviewJSON) {
					t.Fatalf("memory vs sqlite HouseholdReview mismatch:\nmemory: %s\nsqlite: %s", refReviewJSON, normReviewJSON)
				}
			}

			// --allow-writes persists mutation and updates StateSummary digest.
			var writeOut bytes.Buffer
			writeFrame := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-entry","request":{"entry":{"id":"water","name":"Water Utility","kind":"expense","frequency":"monthly","startDate":"2026-06-01","amount":{"currency":"USD","amount":"42.25"}}}}}}` + "\n"
			if err := cli.Run(ctx, []string{"--db", st.target, "mcp", "--allow-writes"}, strings.NewReader(writeFrame), &writeOut); err != nil {
				t.Fatalf("mcp --allow-writes failed: %v", err)
			}
			var writeResp mcp.Response
			if err := json.Unmarshal(bytes.TrimSpace(writeOut.Bytes()), &writeResp); err != nil {
				t.Fatalf("unmarshal write response: %v (%s)", err, writeOut.String())
			}
			_, writeIsErr := decodeMCPToolText[map[string]any](t, writeResp)
			if writeIsErr {
				t.Fatalf("expected save-entry to succeed with --allow-writes: %s", writeOut.String())
			}

			hAfterWrite, err := planning.OpenReadOnly(ctx, st.target)
			if err != nil {
				t.Fatalf("open read-only after write: %v", err)
			}
			afterWriteState, err := hAfterWrite.StateSummary(ctx)
			records, recErr := hAfterWrite.BudgetRecords(ctx)
			_ = hAfterWrite.Close()
			if err != nil || recErr != nil {
				t.Fatalf("read after write failed: state=%v records=%v", err, recErr)
			}
			if afterWriteState.Digest == beforeState.Digest {
				t.Fatalf("expected StateSummary digest to change after --allow-writes save-entry")
			}
			foundWater := false
			for _, rec := range records.Entries {
				if rec.Entry.ID == "water" && rec.Entry.Amount == familyBrainUSD(t, "42.25") {
					foundWater = true
					break
				}
			}
			if !foundWater {
				t.Fatalf("persisted entry 'water' ($42.25) not found in budget records: %+v", records.Entries)
			}
		})
	}
}

func TestFamilyCentralBrainReviewHTMLKnownZeroUnavailableAndXSSAcrossStores(t *testing.T) {
	ctx := context.Background()

	for _, kind := range []string{"memory", "sqlite"} {
		t.Run(kind, func(t *testing.T) {
			openTarget := func(suffix string) string {
				if kind == "memory" {
					target, _ := registerFamilyBrainMemoryStore(t, t.Name()+"-"+suffix)
					return target
				}
				return filepath.Join(t.TempDir(), suffix+".sqlite")
			}

			// 1. Missing opening cash -> Unavailable, plus XSS payload escaping.
			missingTarget := openTarget("missing")
			hMissing, err := planning.Open(ctx, missingTarget)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := hMissing.CreateScenarioDocument(ctx, "default", []byte(example(t))); err != nil {
				t.Fatal(err)
			}
			if _, err := hMissing.SaveEntry(ctx, planning.Entry{
				ID:        "xss-bill",
				Name:      `Utility <script>alert(1)</script>" onmouseover="x`,
				Kind:      "expense",
				Frequency: "once",
				StartDate: "2026-06-20",
				Amount:    familyBrainUSD(t, "55.00"),
			}, ""); err != nil {
				t.Fatal(err)
			}
			_ = hMissing.Close()

			htmlMissing := runCLIWithTarget(t, ctx, missingTarget, "", "review", "--html", "-as-of", familyBrainAsOf)
			if strings.Contains(strings.ToLower(htmlMissing), "<script") || strings.Contains(htmlMissing, `" onmouseover="x`) {
				t.Fatalf("HTML digest failed to escape XSS payload")
			}
			for _, want := range []string{
				reviewHTMLStrictCSP,
				`data-metric="budget-opening-cash">Unavailable</div>`,
				`data-metric="budget-closing-cash">Unavailable</div>`,
				`Utility &lt;script&gt;alert(1)&lt;/script&gt;&#34; onmouseover=&#34;x`,
			} {
				if !strings.Contains(htmlMissing, want) {
					t.Fatalf("missing-cash HTML missing %q", want)
				}
			}

			// 2. Known $0.00 opening cash -> literally $0.00.
			zeroTarget := openTarget("zero")
			hZero, err := planning.Open(ctx, zeroTarget)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := hZero.CreateScenarioDocument(ctx, "default", []byte(example(t))); err != nil {
				t.Fatal(err)
			}
			if _, err := hZero.SetOpeningCash(ctx, "2026-06-01", familyBrainUSD(t, "0.00"), ""); err != nil {
				t.Fatal(err)
			}
			_ = hZero.Close()

			htmlZero := runCLIWithTarget(t, ctx, zeroTarget, "", "review", "--html", "-as-of", familyBrainAsOf)
			for _, want := range []string{
				reviewHTMLStrictCSP,
				`data-metric="budget-opening-cash">$0.00</div>`,
				`data-metric="budget-closing-cash">$0.00</div>`,
				`data-metric="reserve-lowest-cash">$0.00</div>`,
			} {
				if !strings.Contains(htmlZero, want) {
					t.Fatalf("known-$0.00 HTML missing %q", want)
				}
			}
		})
	}
}
