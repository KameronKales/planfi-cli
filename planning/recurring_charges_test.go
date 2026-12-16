package planning_test

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func importRecurringCSV(
	t *testing.T,
	h *planning.Household,
	destination, bankID, accountID, accountType, csv string,
	matches map[string]string,
	transfers map[string]planning.BankTransferSelection,
) {
	t.Helper()
	if _, err := h.ImportBankStatement(t.Context(), planning.BankStatementRequest{
		Destination: destination,
		BankID:      bankID,
		AccountID:   accountID,
		Statement:   csv,
		Matches:     matches,
		Transfers:   transfers,
		CSVMapping: &planning.BankCSVMapping{
			AccountType:     accountType,
			Currency:        "USD",
			DateFormat:      "YYYY-MM-DD",
			DateColumn:      "Date",
			PayeeColumn:     "Payee",
			ReferenceColumn: "Ref",
			AmountColumn:    "Amount",
		},
	}); err != nil {
		t.Fatalf("import %s: %v", destination, err)
	}
}

func TestDetectRecurringChargesAllCadencesPriceCreepAndNoiseSuppression(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "recurring.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// AC-1 + AC-2: 4 recurring cadences + variable groceries/gas + transfer + card payment + credit + 2-occ biweekly coincidence.
			checkingCSV := strings.Join([]string{
				"Date,Payee,Ref,Amount",
				// Annual: CloudBackup ($99.00 -> $119.00)
				"2025-03-10,CloudBackup,cb-1,-99.00",
				"2026-03-10,CloudBackup,cb-2,-119.00",
				// Quarterly: City Trash ($85.00, $85.00, $92.50)
				"2025-09-05,City Trash,tr-1,-85.00",
				"2025-12-05,City Trash,tr-2,-85.00",
				"2026-03-05,City Trash,tr-3,-92.50",
				// Monthly: StreamBox #101/#102/#103 ($14.99, $14.99, $17.99)
				"2026-01-15,StreamBox #101,sb-1,-14.99",
				"2026-02-15,StreamBox #102,sb-2,-14.99",
				"2026-03-15,StreamBox #103,sb-3,-17.99",
				// Biweekly: Lawn Care ($45.00 x 3)
				"2026-02-15,Lawn Care,lc-1,-45.00",
				"2026-03-01,Lawn Care,lc-2,-45.00",
				"2026-03-15,Lawn Care,lc-3,-45.00",
				// Noise (AC-2): Trader Joe's (variable groceries)
				"2026-01-04,Trader Joe's,tj-1,-112.40",
				"2026-01-18,Trader Joe's,tj-2,-64.15",
				"2026-02-02,Trader Joe's,tj-3,-88.90",
				"2026-02-20,Trader Joe's,tj-4,-145.30",
				// Noise (AC-2): Corner Gas (monthly intervals but erratic amounts > 20% and 2 step changes)
				"2026-01-10,Corner Gas,cg-1,-38.00",
				"2026-02-10,Corner Gas,cg-2,-62.50",
				"2026-03-11,Corner Gas,cg-3,-41.00",
				// Noise (AC-2): 2-occurrence biweekly coincidence (n == 2 < 3)
				"2026-02-10,Coffee Shop,cs-1,-6.50",
				"2026-02-24,Coffee Shop,cs-2,-6.50",
				// Noise (AC-2): monthly credit (+25.00)
				"2026-01-20,Cashback Credit,cc-1,25.00",
				"2026-02-20,Cashback Credit,cc-2,25.00",
				"2026-03-20,Cashback Credit,cc-3,25.00",
				// Noise (AC-2): monthly internal transfer paired with savings below
				"2026-01-12,Savings Transfer,tx-out-1,-500.00",
				"2026-02-12,Savings Transfer,tx-out-2,-500.00",
				"2026-03-12,Savings Transfer,tx-out-3,-500.00",
				// Noise (AC-2): monthly card autopay marked as card payment
				"2026-01-22,Card Autopay,cp-1,-250.00",
				"2026-02-22,Card Autopay,cp-2,-250.00",
				"2026-03-22,Card Autopay,cp-3,-250.00",
			}, "\n") + "\n"
			importRecurringCSV(t, h, "checking", "bank-1", "chk-1", "deposit", checkingCSV, nil, map[string]planning.BankTransferSelection{
				"tx-out-1": {ID: "xfer-1", Counterparty: "savings"},
				"tx-out-2": {ID: "xfer-2", Counterparty: "savings"},
				"tx-out-3": {ID: "xfer-3", Counterparty: "savings"},
				"cp-1":     {ID: "cardpay-1", Counterparty: "visa", CardPayment: true},
				"cp-2":     {ID: "cardpay-2", Counterparty: "visa", CardPayment: true},
				"cp-3":     {ID: "cardpay-3", Counterparty: "visa", CardPayment: true},
			})

			// Matching inflows in savings so Savings Transfer legs are paired.
			savingsCSV := strings.Join([]string{
				"Date,Payee,Ref,Amount",
				"2026-01-12,Savings Transfer,tx-in-1,500.00",
				"2026-02-12,Savings Transfer,tx-in-2,500.00",
				"2026-03-12,Savings Transfer,tx-in-3,500.00",
			}, "\n") + "\n"
			importRecurringCSV(t, h, "savings", "bank-1", "sav-1", "deposit", savingsCSV, nil, map[string]planning.BankTransferSelection{
				"tx-in-1": {ID: "xfer-1", Counterparty: "checking"},
				"tx-in-2": {ID: "xfer-2", Counterparty: "checking"},
				"tx-in-3": {ID: "xfer-3", Counterparty: "checking"},
			})

			lookback := 15
			report, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
				AsOf:           "2026-03-31",
				LookbackMonths: &lookback,
			})
			if err != nil {
				t.Fatal(err)
			}

			if report.EvidenceStatus != "complete" {
				t.Fatalf("expected evidenceStatus=complete, got %q", report.EvidenceStatus)
			}
			if report.FromDate != "2024-12-31" || report.AsOf != "2026-03-31" || report.LookbackMonths != 15 {
				t.Fatalf("unexpected window: %+v", report)
			}
			if report.SuppressedScheduled != 0 {
				t.Fatalf("expected suppressedScheduled=0, got %d", report.SuppressedScheduled)
			}
			if len(report.Candidates) != 4 {
				t.Fatalf("expected 4 candidates, got %d: %+v", len(report.Candidates), report.Candidates)
			}

			// Verify deterministic sort order: Lawn Care ($1,170.00), City Trash ($370.00), StreamBox ($215.88), CloudBackup ($119.00).
			wantOrder := []string{"Lawn Care", "City Trash", "StreamBox", "CloudBackup"}
			for i, want := range wantOrder {
				if report.Candidates[i].Merchant != want {
					t.Fatalf("candidate[%d].Merchant = %q, want %q (all=%+v)", i, report.Candidates[i].Merchant, want, report.Candidates)
				}
			}

			// Verify Lawn Care (biweekly, unchanged)
			lc := report.Candidates[0]
			if lc.Cadence != "biweekly" || lc.MedianIntervalDays != 14 || lc.Occurrences != 3 ||
				lc.FirstDate != "2026-02-15" || lc.FirstAmount.Cents() != 4500 ||
				lc.LatestDate != "2026-03-15" || lc.LatestAmount.Cents() != 4500 ||
				lc.AverageAmount.Cents() != 4500 || lc.PriceStatus != "unchanged" ||
				lc.PriceDelta.Cents() != 0 || lc.PriceDeltaBps != 0 ||
				lc.EstimatedAnnualCost.Cents() != 117000 || lc.AnnualizedPriceDelta.Cents() != 0 ||
				lc.NextExpectedDate != "2026-03-29" || !slices.Equal(lc.FITIDs, []string{"lc-1", "lc-2", "lc-3"}) {
				t.Fatalf("unexpected Lawn Care candidate: %+v", lc)
			}

			// Verify City Trash (quarterly, +$7.50, +882 bps)
			ct := report.Candidates[1]
			if ct.Cadence != "quarterly" || ct.MedianIntervalDays != 90 || ct.Occurrences != 3 ||
				ct.FirstDate != "2025-09-05" || ct.FirstAmount.Cents() != 8500 ||
				ct.LatestDate != "2026-03-05" || ct.LatestAmount.Cents() != 9250 ||
				ct.AverageAmount.Cents() != 8750 || ct.PriceStatus != "increased" ||
				ct.PriceDelta.Cents() != 750 || ct.PriceDeltaBps != 882 ||
				ct.EstimatedAnnualCost.Cents() != 37000 || ct.AnnualizedPriceDelta.Cents() != 3000 ||
				ct.NextExpectedDate != "2026-06-05" || !slices.Equal(ct.FITIDs, []string{"tr-1", "tr-2", "tr-3"}) {
				t.Fatalf("unexpected City Trash candidate: %+v", ct)
			}

			// Verify StreamBox (monthly, +$3.00, +2001 bps)
			sb := report.Candidates[2]
			if sb.Cadence != "monthly" || sb.MedianIntervalDays != 29 || sb.Occurrences != 3 ||
				sb.FirstDate != "2026-01-15" || sb.FirstAmount.Cents() != 1499 ||
				sb.LatestDate != "2026-03-15" || sb.LatestAmount.Cents() != 1799 ||
				sb.AverageAmount.Cents() != 1599 || sb.PriceStatus != "increased" ||
				sb.PriceDelta.Cents() != 300 || sb.PriceDeltaBps != 2001 ||
				sb.EstimatedAnnualCost.Cents() != 21588 || sb.AnnualizedPriceDelta.Cents() != 3600 ||
				sb.NextExpectedDate != "2026-04-15" || !slices.Equal(sb.FITIDs, []string{"sb-1", "sb-2", "sb-3"}) {
				t.Fatalf("unexpected StreamBox candidate: %+v", sb)
			}

			// Verify CloudBackup (annual, +$20.00, +2020 bps)
			cb := report.Candidates[3]
			if cb.Cadence != "annual" || cb.MedianIntervalDays != 365 || cb.Occurrences != 2 ||
				cb.FirstDate != "2025-03-10" || cb.FirstAmount.Cents() != 9900 ||
				cb.LatestDate != "2026-03-10" || cb.LatestAmount.Cents() != 11900 ||
				cb.AverageAmount.Cents() != 10900 || cb.PriceStatus != "increased" ||
				cb.PriceDelta.Cents() != 2000 || cb.PriceDeltaBps != 2020 ||
				cb.EstimatedAnnualCost.Cents() != 11900 || cb.AnnualizedPriceDelta.Cents() != 2000 ||
				cb.NextExpectedDate != "2027-03-10" || !slices.Equal(cb.FITIDs, []string{"cb-1", "cb-2"}) {
				t.Fatalf("unexpected CloudBackup candidate: %+v", cb)
			}

			// Verify totals: $1,874.88 annual cost, +$86.00 annual creep.
			if report.TotalAnnualizedCost.Cents() != 187488 || report.TotalAnnualizedCreep.Cents() != 8600 {
				t.Fatalf("unexpected totals: cost=%s creep=%s", report.TotalAnnualizedCost, report.TotalAnnualizedCreep)
			}
		})
	}
}

func TestDetectRecurringChargesScheduledSuppressionAndOptIn(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Import fi-2 and fi-3 (different date/amount from schedule, so they stay unlinked and exercise Pass 2 ±5d payee fallback),
	// and fi-1 (exact date/name/amount, so ImportBankStatement explicitly links it via Schedule: "internet" exercising Pass 1).
	csv := strings.Join([]string{
		"Date,Payee,Ref,Amount",
		"2026-01-05,Fiber Internet,fi-1,-65.00",
		"2026-02-06,Fiber Internet,fi-2,-65.00",
		"2026-03-04,Fiber Internet,fi-3,-70.00",
		// Unscheduled recurring charge alongside it.
		"2026-01-15,MusicPlus,mp-1,-10.99",
		"2026-02-15,MusicPlus,mp-2,-10.99",
		"2026-03-15,MusicPlus,mp-3,-10.99",
	}, "\n") + "\n"

	// AC-3: Scheduled monthly expense Fiber Internet ($65.00 on 5th).
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "internet",
		Name:      "Fiber Internet",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2026-01-05",
		Category:  "utilities",
		Amount:    planning.USDFromCents(6500),
	}, ""); err != nil {
		t.Fatal(err)
	}

	importRecurringCSV(t, h, "checking", "bank-1", "chk-1", "deposit", csv, map[string]string{
		"fi-1": "internet",
	}, nil)

	// Default includeScheduled=false: Fiber Internet suppressed (suppressedScheduled == 3).
	excluded, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
		AsOf: "2026-03-31",
	})
	if err != nil {
		t.Fatal(err)
	}
	if excluded.SuppressedScheduled != 3 {
		t.Fatalf("expected suppressedScheduled=3, got %d", excluded.SuppressedScheduled)
	}
	if len(excluded.Candidates) != 1 || excluded.Candidates[0].Merchant != "MusicPlus" {
		t.Fatalf("expected only MusicPlus when includeScheduled=false, got %+v", excluded.Candidates)
	}

	// Opt-in includeScheduled=true: Fiber Internet included with scheduledEntryId="internet" and suppressedScheduled=0.
	included, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
		AsOf:             "2026-03-31",
		IncludeScheduled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if included.SuppressedScheduled != 0 {
		t.Fatalf("expected suppressedScheduled=0, got %d", included.SuppressedScheduled)
	}
	if len(included.Candidates) != 2 {
		t.Fatalf("expected 2 candidates when includeScheduled=true, got %+v", included.Candidates)
	}
	if included.Candidates[0].Merchant != "Fiber Internet" || included.Candidates[0].ScheduledEntryID != "internet" {
		t.Fatalf("expected Fiber Internet with scheduledEntryId=internet, got %+v", included.Candidates[0])
	}
	if included.Candidates[1].Merchant != "MusicPlus" || included.Candidates[1].ScheduledEntryID != "" {
		t.Fatalf("expected MusicPlus without scheduledEntryId, got %+v", included.Candidates[1])
	}
}

func TestDetectRecurringChargesDestinationEvidenceStatusAndValidation(t *testing.T) {
	ctx := t.Context()

	// 1. Empty household -> no_bank_postings.
	emptyHH, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer emptyHH.Close()

	emptyReport, err := emptyHH.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if emptyReport.EvidenceStatus != "no_bank_postings" || emptyReport.FromDate != "" || emptyReport.AsOf != "" ||
		emptyReport.LookbackMonths != 15 || len(emptyReport.Candidates) != 0 ||
		emptyReport.TotalAnnualizedCost.Cents() != 0 || emptyReport.TotalAnnualizedCreep.Cents() != 0 {
		t.Fatalf("unexpected empty household report: %+v", emptyReport)
	}

	// 2. 10-day history -> insufficient_history.
	shortHH, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer shortHH.Close()
	importRecurringCSV(t, shortHH, "checking", "bank-1", "chk-1", "deposit", strings.Join([]string{
		"Date,Payee,Ref,Amount",
		"2026-03-01,Bakery,b-1,-12.00",
		"2026-03-11,Hardware,h-1,-35.00",
	}, "\n")+"\n", nil, nil)

	shortReport, err := shortHH.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if shortReport.EvidenceStatus != "insufficient_history" || shortReport.AsOf != "2026-03-11" || shortReport.ScannedPostingCount != 2 {
		t.Fatalf("expected insufficient_history with asOf=2026-03-11, got %+v", shortReport)
	}

	// 3. Destination isolation ("checking" vs "visa") + omitted asOf + price decrease + modest utility variance (Rule 3).
	multiHH, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer multiHH.Close()
	importRecurringCSV(t, multiHH, "checking", "bank-1", "chk-1", "deposit", strings.Join([]string{
		"Date,Payee,Ref,Amount",
		// Modestly variable electric utility (Rule 3: spread <= 20%)
		"2026-01-10,Metro Electric,el-1,-100.00",
		"2026-02-10,Metro Electric,el-2,-115.00",
		"2026-03-10,Metro Electric,el-3,-105.00",
	}, "\n")+"\n", nil, nil)
	importRecurringCSV(t, multiHH, "visa", "bank-2", "cc-1", "credit-card", strings.Join([]string{
		"Date,Payee,Ref,Amount",
		// Price decrease ($20.00 -> $15.00)
		"2026-01-12,NewsDaily,nd-1,-20.00",
		"2026-02-12,NewsDaily,nd-2,-20.00",
		"2026-03-12,NewsDaily,nd-3,-15.00",
	}, "\n")+"\n", nil, nil)

	visaReport, err := multiHH.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
		Destination: "visa",
	})
	if err != nil {
		t.Fatal(err)
	}
	if visaReport.Destination != "visa" || visaReport.AsOf != "2026-03-12" || visaReport.EvidenceStatus != "complete" {
		t.Fatalf("unexpected visa report header: %+v", visaReport)
	}
	if len(visaReport.Candidates) != 1 || visaReport.Candidates[0].Merchant != "NewsDaily" ||
		visaReport.Candidates[0].Destination != "visa" || visaReport.Candidates[0].PriceStatus != "decreased" ||
		visaReport.Candidates[0].PriceDelta.Cents() != -500 || visaReport.Candidates[0].PriceDeltaBps != -2500 ||
		visaReport.Candidates[0].AnnualizedPriceDelta.Cents() != -6000 {
		t.Fatalf("unexpected visa candidate: %+v", visaReport.Candidates)
	}

	checkingReport, err := multiHH.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
		Destination: "checking",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(checkingReport.Candidates) != 1 || checkingReport.Candidates[0].Merchant != "Metro Electric" {
		t.Fatalf("expected Metro Electric in checking, got %+v", checkingReport.Candidates)
	}

	// 4. Strict input validation with exact JSON pointers.
	lowLookback := 1
	highLookback := 37
	cases := []struct {
		name    string
		req     planning.DetectRecurringChargesRequest
		pointer string
	}{
		{"invalid asOf", planning.DetectRecurringChargesRequest{AsOf: "bad"}, "/asOf"},
		{"asOf out of range", planning.DetectRecurringChargesRequest{AsOf: "1899-12-31"}, "/asOf"},
		{"lookback too small", planning.DetectRecurringChargesRequest{LookbackMonths: &lowLookback}, "/lookbackMonths"},
		{"lookback too large", planning.DetectRecurringChargesRequest{LookbackMonths: &highLookback}, "/lookbackMonths"},
		{"destination whitespace", planning.DetectRecurringChargesRequest{Destination: " checking "}, "/destination"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := emptyHH.DetectRecurringCharges(ctx, tc.req)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.pointer {
				t.Fatalf("expected pointer %q, got (%q, %v) (err=%v)", tc.pointer, ptr, ok, err)
			}
		})
	}

	// Unknown JSON field rejected by UnmarshalJSON.
	var q planning.DetectRecurringChargesRequest
	if err := json.Unmarshal([]byte(`{"unknownField":true}`), &q); err == nil {
		t.Fatal("expected unknown JSON field to be rejected")
	}
}
