package planning_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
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

func TestDetectRecurringChargesCardEntryMatchingAndSyntheticEventExclusion(t *testing.T) {
	ctx := t.Context()

	t.Run("card_entry_matches_card_purchase_dates_and_not_checking", func(t *testing.T) {
		requireSQLite(t)
		h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "card-match.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
			ID:         "visa",
			Name:       "Visa",
			ClosingDay: 25,
			PaymentDay: 20,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID:        "music",
			Name:      "Music Plus",
			Kind:      planning.Expense,
			Frequency: planning.Monthly,
			StartDate: "2026-01-05",
			CardID:    "visa",
			Amount:    planning.USDFromCents(1000),
		}, ""); err != nil {
			t.Fatal(err)
		}

		// Import Visa debits on Jan 6, Feb 6, Mar 6 (within ±5 days of 5th purchase dates).
		visaCSV := strings.Join([]string{
			"Date,Payee,Ref,Amount",
			"2026-01-06,Music Plus,v-1,-10.00",
			"2026-02-06,Music Plus,v-2,-10.00",
			"2026-03-06,Music Plus,v-3,-10.00",
		}, "\n") + "\n"
		importRecurringCSV(t, h, "visa", "bank-visa", "cc-visa", "credit-card", visaCSV, nil, nil)

		// Default: all 3 Visa postings suppressed; $0 annual cost.
		defReport, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
			AsOf: "2026-03-31",
		})
		if err != nil {
			t.Fatal(err)
		}
		if defReport.SuppressedScheduled != 3 || len(defReport.Candidates) != 0 || defReport.TotalAnnualizedCost.Cents() != 0 {
			t.Fatalf("expected 3 suppressed Visa postings and $0 annual cost, got %+v", defReport)
		}

		// Opt-in: Music Plus reported with scheduledEntryId="music".
		optIn, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
			AsOf:             "2026-03-31",
			IncludeScheduled: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if optIn.SuppressedScheduled != 0 || len(optIn.Candidates) != 1 ||
			optIn.Candidates[0].ScheduledEntryID != "music" || optIn.Candidates[0].Destination != "visa" {
			t.Fatalf("expected Visa Music Plus with scheduledEntryId=music, got %+v", optIn)
		}

		// A separate unscheduled Music Plus stream on checking must NOT be suppressed by the Visa-only card entry.
		checkingCSV := strings.Join([]string{
			"Date,Payee,Ref,Amount",
			"2026-01-06,Music Plus,c-1,-12.00",
			"2026-02-06,Music Plus,c-2,-12.00",
			"2026-03-06,Music Plus,c-3,-12.00",
		}, "\n") + "\n"
		importRecurringCSV(t, h, "checking", "bank-chk", "chk-1", "deposit", checkingCSV, nil, nil)

		bothReport, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
			AsOf: "2026-03-31",
		})
		if err != nil {
			t.Fatal(err)
		}
		if bothReport.SuppressedScheduled != 3 || len(bothReport.Candidates) != 1 ||
			bothReport.Candidates[0].Destination != "checking" || bothReport.Candidates[0].EstimatedAnnualCost.Cents() != 14400 {
			t.Fatalf("expected checking Music Plus ($144/yr) unsuppressed while Visa is suppressed, got %+v", bothReport)
		}
	})

	t.Run("synthetic_card_payment_and_estimate_events_do_not_suppress_genuine_charges", func(t *testing.T) {
		requireSQLite(t)
		h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "card-synthetic.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		// Card named "Music" due on the 20th with only a "Fuel Plan" scheduled on it.
		if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
			ID:         "music-card",
			Name:       "Music",
			ClosingDay: 25,
			PaymentDay: 20,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID:        "fuel",
			Name:      "Fuel Plan",
			Kind:      planning.Expense,
			Frequency: planning.Monthly,
			StartDate: "2026-01-05",
			CardID:    "music-card",
			Amount:    planning.USDFromCents(5000),
		}, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveCardStatement(ctx, planning.SaveCardStatementRequest{
			CardID:       "music-card",
			PaymentMonth: "2026-02",
			Amount:       planning.USDFromCents(15000),
		}); err != nil {
			t.Fatal(err)
		}

		// Three unscheduled Music Plus checking debits on the 20th.
		checkingCSV := strings.Join([]string{
			"Date,Payee,Ref,Amount",
			"2026-01-20,Music Plus,mp-1,-10.00",
			"2026-02-20,Music Plus,mp-2,-10.00",
			"2026-03-20,Music Plus,mp-3,-10.00",
		}, "\n") + "\n"
		importRecurringCSV(t, h, "checking", "bank-chk", "chk-1", "deposit", checkingCSV, nil, nil)

		report, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
			AsOf: "2026-03-31",
		})
		if err != nil {
			t.Fatal(err)
		}
		if report.SuppressedScheduled != 0 || len(report.Candidates) != 1 ||
			report.Candidates[0].Merchant != "Music Plus" || report.Candidates[0].EstimatedAnnualCost.Cents() != 12000 {
			t.Fatalf("expected unscheduled Music Plus ($120/yr) not suppressed by synthetic card payment, got %+v", report)
		}

		optIn, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
			AsOf:             "2026-03-31",
			IncludeScheduled: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(optIn.Candidates) != 1 || optIn.Candidates[0].ScheduledEntryID != "" {
			t.Fatalf("expected empty scheduledEntryId for unscheduled Music Plus, got %+v", optIn.Candidates)
		}
	})
}

func TestDetectRecurringChargesDestinationFilterPreservesHouseholdClaimedOccurrences(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "two-account.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Direct-cash Music Plus bill ($10 on the 5th).
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "music",
		Name:      "Music Plus",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2026-01-05",
		Amount:    planning.USDFromCents(1000),
	}, ""); err != nil {
		t.Fatal(err)
	}

	// Checking debits explicitly linked to the 3 scheduled occurrences.
	checkingCSV := strings.Join([]string{
		"Date,Payee,Ref,Amount",
		"2026-01-05,Music Plus,chk-1,-10.00",
		"2026-02-05,Music Plus,chk-2,-10.00",
		"2026-03-05,Music Plus,chk-3,-10.00",
	}, "\n") + "\n"
	importRecurringCSV(t, h, "checking", "bank-chk", "chk-1", "deposit", checkingCSV, map[string]string{
		"chk-1": "music",
		"chk-2": "music",
		"chk-3": "music",
	}, nil)

	// Separate $12 Visa debits from the same merchant on the 6th.
	visaCSV := strings.Join([]string{
		"Date,Payee,Ref,Amount",
		"2026-01-06,Music Plus,visa-1,-12.00",
		"2026-02-06,Music Plus,visa-2,-12.00",
		"2026-03-06,Music Plus,visa-3,-12.00",
	}, "\n") + "\n"
	importRecurringCSV(t, h, "visa", "bank-visa", "cc-1", "credit-card", visaCSV, nil, nil)

	// Unfiltered report shows Visa at $144/year and 3 suppressed checking postings.
	unfiltered, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if unfiltered.ScannedPostingCount != 6 || unfiltered.SuppressedScheduled != 3 ||
		len(unfiltered.Candidates) != 1 || unfiltered.Candidates[0].Destination != "visa" ||
		unfiltered.Candidates[0].EstimatedAnnualCost.Cents() != 14400 {
		t.Fatalf("unexpected unfiltered report: %+v", unfiltered)
	}

	// Filtered to destination="visa" MUST still show Visa at $144/year with scan count 3 and 0 suppressed.
	visaOnly, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
		Destination: "visa",
	})
	if err != nil {
		t.Fatal(err)
	}
	if visaOnly.ScannedPostingCount != 3 || visaOnly.SuppressedScheduled != 0 ||
		len(visaOnly.Candidates) != 1 || visaOnly.Candidates[0].Destination != "visa" ||
		visaOnly.Candidates[0].EstimatedAnnualCost.Cents() != 14400 ||
		visaOnly.TotalAnnualizedCost.Cents() != 14400 {
		t.Fatalf("unexpected visa-filtered report: %+v", visaOnly)
	}

	// Opting in with destination="visa" MUST NOT assign checking's bill ID to Visa.
	visaOptIn, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
		Destination:      "visa",
		IncludeScheduled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(visaOptIn.Candidates) != 1 || visaOptIn.Candidates[0].ScheduledEntryID != "" {
		t.Fatalf("expected Visa candidate to remain unlinked on opt-in, got %+v", visaOptIn.Candidates)
	}

	// Filtered to destination="checking" suppresses all 3 checking postings.
	checkingOnly, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
		Destination: "checking",
	})
	if err != nil {
		t.Fatal(err)
	}
	if checkingOnly.ScannedPostingCount != 3 || checkingOnly.SuppressedScheduled != 3 || len(checkingOnly.Candidates) != 0 {
		t.Fatalf("unexpected checking-filtered report: %+v", checkingOnly)
	}
}

func TestDetectRecurringChargesOverflowSafeArithmeticAndBoundsErrors(t *testing.T) {
	ctx := t.Context()

	t.Run("large_representable_price_increase_exact_bps", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		// $40,000,000,000,000.00 -> $50,000,000,000,000.00 (+25% = +2500 bps).
		// Intermediate delta * 10000 = 1e19 overflows int64, but all final USD values fit.
		firstAmt, err := planning.ParseUSD("-40000000000000.00")
		if err != nil {
			t.Fatal(err)
		}
		secondAmt, err := planning.ParseUSD("-50000000000000.00")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
			ID: "huge-1", Destination: "checking", Date: "2026-01-10", Payee: "Mega Cloud", Amount: firstAmt,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
			ID: "huge-2", Destination: "checking", Date: "2026-02-10", Payee: "Mega Cloud", Amount: secondAmt,
		}); err != nil {
			t.Fatal(err)
		}

		report, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{AsOf: "2026-02-28"})
		if err != nil {
			t.Fatalf("expected large representable amounts to succeed, got %v", err)
		}
		if len(report.Candidates) != 1 {
			t.Fatalf("expected 1 candidate, got %+v", report.Candidates)
		}
		c := report.Candidates[0]
		if c.PriceDeltaBps != 2500 {
			t.Fatalf("priceDeltaBps = %d, want 2500", c.PriceDeltaBps)
		}
		if c.PriceStatus != "increased" || c.PriceDelta.String() != "10000000000000.00" ||
			c.AverageAmount.String() != "45000000000000.00" ||
			c.EstimatedAnnualCost.String() != "600000000000000.00" ||
			c.AnnualizedPriceDelta.String() != "120000000000000.00" ||
			report.TotalAnnualizedCost.String() != "600000000000000.00" ||
			report.TotalAnnualizedCreep.String() != "120000000000000.00" {
			t.Fatalf("unexpected large-amount candidate/report: cand=%+v report=%+v", c, report)
		}
	})

	t.Run("unrepresentable_candidate_annual_cost_returns_error", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		// $10,000,000,000,000,000.00/mo (1e18 cents) * 12 = 1.2e19 > MaxInt64.
		amt, err := planning.ParseUSD("-10000000000000000.00")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
			ID: "ovf-1", Destination: "checking", Date: "2026-01-10", Payee: "Overflow Inc", Amount: amt,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
			ID: "ovf-2", Destination: "checking", Date: "2026-02-10", Payee: "Overflow Inc", Amount: amt,
		}); err != nil {
			t.Fatal(err)
		}

		if _, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{AsOf: "2026-02-28"}); err == nil {
			t.Fatal("expected explicit error when estimatedAnnualCost exceeds signed 64-bit USD cents")
		}
	})

	t.Run("unrepresentable_report_total_returns_error", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		// Two annual subscriptions of $50,000,000,000,000,000.00 (5e18 cents) each:
		// each fits individually, but combined total (1e19 cents) exceeds MaxInt64.
		amt, err := planning.ParseUSD("-50000000000000000.00")
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []struct {
			id, date, payee string
		}{
			{"a-1", "2025-02-10", "Annual Alpha"},
			{"a-2", "2026-02-10", "Annual Alpha"},
			{"b-1", "2025-02-12", "Annual Beta"},
			{"b-2", "2026-02-12", "Annual Beta"},
		} {
			if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID: p.id, Destination: "checking", Date: p.date, Payee: p.payee, Amount: amt,
			}); err != nil {
				t.Fatal(err)
			}
		}

		if _, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{AsOf: "2026-02-28"}); err == nil {
			t.Fatal("expected explicit error when totalAnnualizedCost exceeds signed 64-bit USD cents")
		}
	})
}

func TestDetectRecurringChargesMultiPolicySameDay(t *testing.T) {
	ctx := t.Context()

	t.Run("two_same_day_insurance_policies_with_rate_hike", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		// Two State Farm policies billed on the exact same day every month:
		// Policy A: $110.49/mo unchanged ($1,325.88/yr)
		// Policy B: $206.04 -> $248.24/mo increased (+$42.20/mo, +$506.40/yr, $2,978.88/yr)
		// Plus a variable grocery merchant with occasional same-day visits that MUST stay suppressed.
		importRecurringCSV(t, h, "card-1005", "amex", "1005", "credit-card", strings.Join([]string{
			"Date,Payee,Ref,Amount",
			"2026-09-06,STATE FARM INSURANCEBLOOMINGTON,sf-a1,-110.49",
			"2026-09-06,STATE FARM INSURANCEBLOOMINGTON,sf-b1,-206.04",
			"2026-10-06,STATE FARM INSURANCEBLOOMINGTON,sf-a2,-110.49",
			"2026-10-06,STATE FARM INSURANCEBLOOMINGTON,sf-b2,-206.04",
			"2026-11-06,STATE FARM INSURANCEBLOOMINGTON,sf-a3,-110.49",
			"2026-11-06,STATE FARM INSURANCEBLOOMINGTON,sf-b3,-248.24",
			"2026-12-08,STATE FARM INSURANCEBLOOMINGTON,sf-a4,-110.49",
			"2026-12-08,STATE FARM INSURANCEBLOOMINGTON,sf-b4,-248.24",
			// Irregular grocery store with same-day double visits — must NOT trigger false positives.
			"2026-09-02,Whole Foods Market,wf-1,-42.10",
			"2026-09-02,Whole Foods Market,wf-2,-18.50",
			"2026-09-14,Whole Foods Market,wf-3,-119.30",
			"2026-10-01,Whole Foods Market,wf-4,-65.20",
			"2026-10-19,Whole Foods Market,wf-5,-91.00",
			"2026-10-19,Whole Foods Market,wf-6,-14.80",
			"2026-11-05,Whole Foods Market,wf-7,-138.45",
		}, "\n")+"\n", nil, nil)

		report, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
			AsOf: "2026-12-23",
		})
		if err != nil {
			t.Fatalf("DetectRecurringCharges: %v", err)
		}
		if len(report.Candidates) != 2 {
			t.Fatalf("expected 2 multi-policy State Farm candidates (and 0 Whole Foods), got %d: %+v", len(report.Candidates), report.Candidates)
		}

		// Candidate 0: Policy B ($248.24/mo, $2,978.88/yr, increased +$42.20/mo, +$506.40/yr).
		c0 := report.Candidates[0]
		if c0.Cadence != "monthly" || c0.LatestAmount.Cents() != 24824 || c0.PriceStatus != "increased" ||
			c0.PriceDelta.Cents() != 4220 || c0.EstimatedAnnualCost.Cents() != 297888 || c0.AnnualizedPriceDelta.Cents() != 50640 {
			t.Fatalf("unexpected Policy B candidate: %+v", c0)
		}

		// Candidate 1: Policy A ($110.49/mo, $1,325.88/yr, unchanged).
		c1 := report.Candidates[1]
		if c1.Cadence != "monthly" || c1.LatestAmount.Cents() != 11049 || c1.PriceStatus != "unchanged" ||
			c1.EstimatedAnnualCost.Cents() != 132588 || c1.AnnualizedPriceDelta.Cents() != 0 {
			t.Fatalf("unexpected Policy A candidate: %+v", c1)
		}

		// Totals: $2,978.88 + $1,325.88 = $4,304.76 (430476 cents); creep = +$506.40 (50640 cents).
		if report.TotalAnnualizedCost.Cents() != 430476 {
			t.Fatalf("expected TotalAnnualizedCost=$4304.76 (430476 cents), got %s", report.TotalAnnualizedCost.String())
		}
		if report.TotalAnnualizedCreep.Cents() != 50640 {
			t.Fatalf("expected TotalAnnualizedCreep=$506.40 (50640 cents), got %s", report.TotalAnnualizedCreep.String())
		}
	})

	t.Run("two_identical_amount_same_day_policies", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		importRecurringCSV(t, h, "checking", "bank-1", "chk-1", "deposit", strings.Join([]string{
			"Date,Payee,Ref,Amount",
			"2026-01-05,Mobile Carrier,mc-1a,-50.00",
			"2026-01-05,Mobile Carrier,mc-1b,-50.00",
			"2026-02-05,Mobile Carrier,mc-2a,-50.00",
			"2026-02-05,Mobile Carrier,mc-2b,-50.00",
			"2026-03-05,Mobile Carrier,mc-3a,-50.00",
			"2026-03-05,Mobile Carrier,mc-3b,-50.00",
		}, "\n")+"\n", nil, nil)

		report, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{AsOf: "2026-03-20"})
		if err != nil {
			t.Fatalf("DetectRecurringCharges: %v", err)
		}
		if len(report.Candidates) != 2 {
			t.Fatalf("expected 2 identical-amount monthly streams, got %d: %+v", len(report.Candidates), report.Candidates)
		}
		if report.TotalAnnualizedCost.Cents() != 120000 {
			t.Fatalf("expected TotalAnnualizedCost=$1200.00, got %s", report.TotalAnnualizedCost.String())
		}
	})
}

func TestDetectRecurringChargesActiveVsStaleAndMerchantPunctuation(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	importRecurringCSV(t, h, "card-1005", "amex", "1005", "credit-card", strings.Join([]string{
		"Date,Payee,Ref,Amount",
		// Canceled monthly subscription: last charged 2026-02-28 (>65d before 2026-12-23) -> stale_or_canceled, excluded from totals.
		"2026-01-29,GOOGLE YOUTUBE TV,yt-1,-89.00",
		"2026-02-28,GOOGLE YOUTUBE TV,yt-2,-89.00",
		// Active seasonal/monthly subscription: $70.35 x 12 = $844.20/yr.
		"2026-10-05,GOOGLE YOUTUBETV SP,ytsp-1,-70.35",
		"2026-11-05,GOOGLE YOUTUBETV SP,ytsp-2,-70.35",
		"2026-12-05,GOOGLE YOUTUBETV SP,ytsp-3,-70.35",
		// Punctuation variant merchant: "CLASSPASS MONTHLY" and "CLASSPASS* MONTHLY" MUST merge into 1 active candidate ($35.00 x 12 = $420.00/yr).
		"2026-11-10,CLASSPASS MONTHLY MISSOULA MT,cp-1,-35.00",
		"2026-12-10,CLASSPASS* MONTHLY MISSOULA MT,cp-2,-35.00",
	}, "\n")+"\n", nil, nil)

	report, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
		AsOf: "2026-12-23",
	})
	if err != nil {
		t.Fatalf("DetectRecurringCharges: %v", err)
	}
	if len(report.Candidates) != 3 {
		t.Fatalf("expected 3 candidates (2 active + 1 stale_or_canceled), got %d: %+v", len(report.Candidates), report.Candidates)
	}
	// Active candidates sort before stale_or_canceled.
	if report.Candidates[0].ActivityStatus != "active" || report.Candidates[1].ActivityStatus != "active" || report.Candidates[2].ActivityStatus != "stale_or_canceled" {
		t.Fatalf("expected [active, active, stale_or_canceled] ordering, got: %+v", report.Candidates)
	}
	// TotalAnnualizedCost must include ONLY active charges: $844.20 + $420.00 = $1,264.20 (126420 cents).
	// Canceled $89.00/mo ($1,068.00/yr) MUST NOT inflate TotalAnnualizedCost.
	if report.TotalAnnualizedCost.Cents() != 126420 {
		t.Fatalf("expected active-only TotalAnnualizedCost=$1264.20 (126420 cents), got %s", report.TotalAnnualizedCost.String())
	}

	t.Run("exact_staleness_threshold_boundaries", func(t *testing.T) {
		lookback30 := 30
		cases := []struct {
			name           string
			rows           []string
			activeAsOf     string // exact threshold days after latest -> active
			staleAsOf      string // threshold + 1 days after latest -> stale_or_canceled
			lookbackMonths *int
			wantCad        string
		}{
			{
				name: "monthly_65d_vs_66d",
				rows: []string{
					"2026-01-10,CloudBackup,cb-1,-10.00",
					"2026-02-10,CloudBackup,cb-2,-10.00",
				},
				activeAsOf: "2026-04-16", // 2026-02-10 + 65d = 2026-04-16
				staleAsOf:  "2026-04-17", // 2026-02-10 + 66d = 2026-04-17
				wantCad:    "monthly",
			},
			{
				name: "biweekly_35d_vs_36d",
				rows: []string{
					"2026-01-01,LawnCare,lc-1,-45.00",
					"2026-01-15,LawnCare,lc-2,-45.00",
					"2026-01-29,LawnCare,lc-3,-45.00",
				},
				activeAsOf: "2026-03-05", // 2026-01-29 + 35d = 2026-03-05
				staleAsOf:  "2026-03-06", // 2026-01-29 + 36d = 2026-03-06
				wantCad:    "biweekly",
			},
			{
				name: "quarterly_130d_vs_131d",
				rows: []string{
					"2026-01-05,WaterUtility,wu-1,-90.00",
					"2026-04-05,WaterUtility,wu-2,-90.00",
				},
				activeAsOf: "2026-08-13", // 2026-04-05 + 130d = 2026-08-13
				staleAsOf:  "2026-08-14", // 2026-04-05 + 131d = 2026-08-14
				wantCad:    "quarterly",
			},
			{
				name: "annual_400d_vs_401d",
				rows: []string{
					"2024-03-01,DomainRegistrar,dr-1,-120.00",
					"2025-03-01,DomainRegistrar,dr-2,-120.00",
				},
				activeAsOf:     "2026-04-05", // 2025-03-01 + 400d = 2026-04-05
				staleAsOf:      "2026-04-06", // 2025-03-01 + 401d = 2026-04-06
				lookbackMonths: &lookback30,
				wantCad:        "annual",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				bh, err := planning.WithStore(memory.New())
				if err != nil {
					t.Fatal(err)
				}
				defer bh.Close()

				csv := "Date,Payee,Ref,Amount\n" + strings.Join(tc.rows, "\n") + "\n"
				importRecurringCSV(t, bh, "checking", "bank-b", "acct-b", "deposit", csv, nil, nil)

				activeRep, err := bh.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
					AsOf:           tc.activeAsOf,
					LookbackMonths: tc.lookbackMonths,
				})
				if err != nil {
					t.Fatalf("activeAsOf=%s: %v", tc.activeAsOf, err)
				}
				if len(activeRep.Candidates) != 1 || activeRep.Candidates[0].Cadence != tc.wantCad || activeRep.Candidates[0].ActivityStatus != "active" {
					t.Fatalf("expected 1 active %s candidate at %s, got %+v", tc.wantCad, tc.activeAsOf, activeRep.Candidates)
				}
				if activeRep.TotalAnnualizedCost.Cents() <= 0 {
					t.Fatalf("expected active candidate included in TotalAnnualizedCost, got %s", activeRep.TotalAnnualizedCost.String())
				}

				staleRep, err := bh.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
					AsOf:           tc.staleAsOf,
					LookbackMonths: tc.lookbackMonths,
				})
				if err != nil {
					t.Fatalf("staleAsOf=%s: %v", tc.staleAsOf, err)
				}
				if len(staleRep.Candidates) != 1 || staleRep.Candidates[0].Cadence != tc.wantCad || staleRep.Candidates[0].ActivityStatus != "stale_or_canceled" {
					t.Fatalf("expected 1 stale_or_canceled %s candidate at %s, got %+v", tc.wantCad, tc.staleAsOf, staleRep.Candidates)
				}
				if staleRep.TotalAnnualizedCost.Cents() != 0 {
					t.Fatalf("expected stale candidate excluded from TotalAnnualizedCost, got %s", staleRep.TotalAnnualizedCost.String())
				}
			})
		}
	})

	t.Run("non_ascii_and_distinct_punctuation_merchants_preserved", func(t *testing.T) {
		uh, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer uh.Close()

		importRecurringCSV(t, uh, "checking", "bank-u", "acct-u", "deposit", strings.Join([]string{
			"Date,Payee,Ref,Amount",
			// Non-ASCII-only merchant (Japanese) MUST be preserved and detected ($20.00/mo = $240.00/yr).
			"2026-10-05,株式会社クラウド,jp-1,-20.00",
			"2026-11-05,株式会社クラウド,jp-2,-20.00",
			"2026-12-05,株式会社クラウド,jp-3,-20.00",
			// Accented vs unaccented names ("Café Rio" vs "Caf Rio") MUST stay distinct streams.
			"2026-10-10,Café Rio,cafe-1,-15.00",
			"2026-11-10,Café Rio,cafe-2,-15.00",
			"2026-12-10,Café Rio,cafe-3,-15.00",
			"2026-10-12,Caf Rio,caf-1,-16.00",
			"2026-11-12,Caf Rio,caf-2,-16.00",
			"2026-12-12,Caf Rio,caf-3,-16.00",
			// Undocumented punctuation ("&") MUST NOT collapse distinct merchants ("AT&T" vs "AT T").
			"2026-10-15,AT&T Wireless,att-1,-60.00",
			"2026-11-15,AT&T Wireless,att-2,-60.00",
			"2026-12-15,AT&T Wireless,att-3,-60.00",
			"2026-10-16,AT T Wireless,at-1,-65.00",
			"2026-11-16,AT T Wireless,at-2,-65.00",
			"2026-12-16,AT T Wireless,at-3,-65.00",
			// Documented separators (-, /, #) merge with spaces ($10.00/mo = $120.00/yr).
			"2026-10-20,ACME-CLOUD/PRO #VIP,acme-1,-10.00",
			"2026-11-20,ACME CLOUD PRO VIP,acme-2,-10.00",
			"2026-12-20,ACME*CLOUD-PRO/VIP,acme-3,-10.00",
		}, "\n")+"\n", nil, nil)

		rep, err := uh.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{AsOf: "2026-12-23"})
		if err != nil {
			t.Fatalf("DetectRecurringCharges: %v", err)
		}
		if len(rep.Candidates) != 6 {
			t.Fatalf("expected 6 distinct active candidates (non-ASCII + Café Rio + Caf Rio + AT&T + AT T + ACME), got %d: %+v", len(rep.Candidates), rep.Candidates)
		}
		// Total annualized cost: ($20 + $15 + $16 + $60 + $65 + $10) * 12 = $186 * 12 = $2,232.00 (223200 cents).
		if rep.TotalAnnualizedCost.Cents() != 223200 {
			t.Fatalf("expected TotalAnnualizedCost=$2232.00 (223200 cents), got %s", rep.TotalAnnualizedCost.String())
		}
	})

	t.Run("stale_price_creep_and_multi_policy_stale_substream_excluded_from_totals", func(t *testing.T) {
		sh, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer sh.Close()

		importRecurringCSV(t, sh, "checking", "bank-s", "acct-s", "deposit", strings.Join([]string{
			"Date,Payee,Ref,Amount",
			// Stale subscription that had a price hike (+$10/mo = +$120/yr creep) before canceling in Feb.
			"2026-01-10,OldStream,os-1,-40.00",
			"2026-02-10,OldStream,os-2,-50.00",
			// Multi-policy merchant: Policy A ($100/mo) active through Dec; Policy B ($200 -> $220/mo) canceled after Oct 05 (>65d before Dec 23).
			"2026-09-05,DualPolicy Ins,dp-a1,-100.00",
			"2026-09-05,DualPolicy Ins,dp-b1,-200.00",
			"2026-10-05,DualPolicy Ins,dp-a2,-100.00",
			"2026-10-05,DualPolicy Ins,dp-b2,-220.00",
			"2026-11-05,DualPolicy Ins,dp-a3,-100.00",
			"2026-12-05,DualPolicy Ins,dp-a4,-100.00",
		}, "\n")+"\n", nil, nil)

		rep, err := sh.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{AsOf: "2026-12-23"})
		if err != nil {
			t.Fatalf("DetectRecurringCharges: %v", err)
		}
		if len(rep.Candidates) != 3 {
			t.Fatalf("expected 3 candidates (1 active + 2 stale_or_canceled), got %d: %+v", len(rep.Candidates), rep.Candidates)
		}
		if rep.Candidates[0].ActivityStatus != "active" || rep.Candidates[0].EstimatedAnnualCost.Cents() != 120000 {
			t.Fatalf("expected active $1,200/yr DualPolicy A first, got %+v", rep.Candidates[0])
		}
		if rep.Candidates[1].ActivityStatus != "stale_or_canceled" || rep.Candidates[2].ActivityStatus != "stale_or_canceled" {
			t.Fatalf("expected remaining 2 candidates stale_or_canceled, got %+v", rep.Candidates)
		}
		// Only active Policy A ($1,200/yr, $0 creep) should count toward totals; stale hikes must not inflate TotalAnnualizedCreep.
		if rep.TotalAnnualizedCost.Cents() != 120000 {
			t.Fatalf("expected active-only TotalAnnualizedCost=$1200.00 (120000 cents), got %s", rep.TotalAnnualizedCost.String())
		}
		if rep.TotalAnnualizedCreep.Cents() != 0 {
			t.Fatalf("expected active-only TotalAnnualizedCreep=$0.00, got %s", rep.TotalAnnualizedCreep.String())
		}
	})
}

func TestDetectRecurringChargesMultiSeriesSamePayee(t *testing.T) {
	ctx := t.Context()

	// AC-1 / F-1 & F-2: Exact #1065 reproduction (same-day multi-policy + subsequent rate hike).
	t.Run("F1_exact_1065_same_day_multi_policy", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		importRecurringCSV(t, h, "card-1001", "bank-1", "1001", "credit-card", strings.Join([]string{
			"Date,Payee,Ref,Amount",
			"2026-10-06,ACME INSURANCE BLOOMINGTON,acme-a1,-110.49",
			"2026-10-06,ACME INSURANCE BLOOMINGTON,acme-b1,-248.26",
			"2026-11-06,ACME INSURANCE BLOOMINGTON,acme-a2,-110.49",
			"2026-11-06,ACME INSURANCE BLOOMINGTON,acme-b2,-248.24",
			"2026-12-08,ACME INSURANCE BLOOMINGTON,acme-a3,-110.49",
			"2026-12-08,ACME INSURANCE BLOOMINGTON,acme-b3,-248.24",
		}, "\n")+"\n", nil, nil)

		lookback12 := 12
		for _, asOf := range []string{"", "2026-12-20"} {
			report, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
				Destination:    "card-1001",
				AsOf:           asOf,
				LookbackMonths: &lookback12,
			})
			if err != nil {
				t.Fatalf("DetectRecurringCharges(asOf=%q): %v", asOf, err)
			}
			if report.EvidenceStatus != "complete" || len(report.Candidates) != 2 {
				t.Fatalf("asOf=%q: expected 2 complete candidates, got status=%s count=%d: %+v", asOf, report.EvidenceStatus, len(report.Candidates), report.Candidates)
			}
			// Candidate 0: Policy B ($248.26 -> $248.24, avg $248.25, -1 bps, $2,978.88/yr, -$0.24/yr).
			b := report.Candidates[0]
			if b.Cadence != "monthly" || b.MedianIntervalDays != 31 || b.Occurrences != 3 ||
				b.FirstAmount.Cents() != 24826 || b.LatestAmount.Cents() != 24824 || b.AverageAmount.Cents() != 24825 ||
				b.PriceStatus != "decreased" || b.PriceDelta.Cents() != -2 || b.PriceDeltaBps != -1 ||
				b.EstimatedAnnualCost.Cents() != 297888 || b.AnnualizedPriceDelta.Cents() != -24 ||
				b.NextExpectedDate != "2027-01-08" {
				t.Fatalf("asOf=%q: unexpected Policy B: %+v", asOf, b)
			}
			// Candidate 1: Policy A ($110.49 unchanged, $1,325.88/yr).
			a := report.Candidates[1]
			if a.Cadence != "monthly" || a.MedianIntervalDays != 31 || a.Occurrences != 3 ||
				a.FirstAmount.Cents() != 11049 || a.LatestAmount.Cents() != 11049 || a.AverageAmount.Cents() != 11049 ||
				a.PriceStatus != "unchanged" || a.PriceDelta.Cents() != 0 || a.PriceDeltaBps != 0 ||
				a.EstimatedAnnualCost.Cents() != 132588 || a.AnnualizedPriceDelta.Cents() != 0 ||
				a.NextExpectedDate != "2027-01-08" {
				t.Fatalf("asOf=%q: unexpected Policy A: %+v", asOf, a)
			}
			if report.TotalAnnualizedCost.Cents() != 430476 || report.TotalAnnualizedCreep.Cents() != -24 {
				t.Fatalf("asOf=%q: unexpected totals: cost=%s creep=%s", asOf, report.TotalAnnualizedCost.String(), report.TotalAnnualizedCreep.String())
			}
		}
	})

	t.Run("F2_same_day_multi_policy_rate_hike", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		importRecurringCSV(t, h, "card-1001", "bank-1", "1001", "credit-card", strings.Join([]string{
			"Date,Payee,Ref,Amount",
			"2026-10-06,ACME INSURANCE BLOOMINGTON,acme-a1,-110.49",
			"2026-10-06,ACME INSURANCE BLOOMINGTON,acme-b1,-248.26",
			"2026-11-06,ACME INSURANCE BLOOMINGTON,acme-a2,-110.49",
			"2026-11-06,ACME INSURANCE BLOOMINGTON,acme-b2,-248.24",
			"2026-12-08,ACME INSURANCE BLOOMINGTON,acme-a3,-110.49",
			"2026-12-08,ACME INSURANCE BLOOMINGTON,acme-b3,-248.24",
			"2027-01-06,ACME INSURANCE BLOOMINGTON,acme-a4,-110.49",
			"2027-01-06,ACME INSURANCE BLOOMINGTON,acme-b4,-279.00",
		}, "\n")+"\n", nil, nil)

		lookback12 := 12
		report, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
			Destination:    "card-1001",
			LookbackMonths: &lookback12,
		})
		if err != nil {
			t.Fatalf("DetectRecurringCharges: %v", err)
		}
		if len(report.Candidates) != 2 {
			t.Fatalf("expected 2 candidates, got %d: %+v", len(report.Candidates), report.Candidates)
		}
		b := report.Candidates[0]
		if b.Cadence != "monthly" || b.MedianIntervalDays != 31 || b.Occurrences != 4 ||
			b.FirstAmount.Cents() != 24826 || b.LatestAmount.Cents() != 27900 || b.AverageAmount.Cents() != 25594 ||
			b.PriceStatus != "increased" || b.PriceDelta.Cents() != 3074 || b.PriceDeltaBps != 1238 ||
			b.EstimatedAnnualCost.Cents() != 334800 || b.AnnualizedPriceDelta.Cents() != 36888 ||
			b.NextExpectedDate != "2027-02-06" {
			t.Fatalf("unexpected Policy B with hike: %+v", b)
		}
		a := report.Candidates[1]
		if a.EstimatedAnnualCost.Cents() != 132588 || a.AnnualizedPriceDelta.Cents() != 0 || a.PriceStatus != "unchanged" || a.NextExpectedDate != "2027-02-06" {
			t.Fatalf("unexpected Policy A: %+v", a)
		}
		if report.TotalAnnualizedCost.Cents() != 467388 || report.TotalAnnualizedCreep.Cents() != 36888 {
			t.Fatalf("unexpected totals: cost=%s creep=%s", report.TotalAnnualizedCost.String(), report.TotalAnnualizedCreep.String())
		}
	})

	// AC-2 / F-3, F-4, and 10-day offset: Different-day multi-subscriptions under same payee.
	t.Run("F3_different_day_multi_subscription_with_price_hike", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		importRecurringCSV(t, h, "card-1001", "bank-1", "1001", "credit-card", strings.Join([]string{
			"Date,Payee,Ref,Amount",
			"2026-01-03,APPLE.COM/BILL,ap-a1,-9.99",
			"2026-01-18,APPLE.COM/BILL,ap-b1,-14.99",
			"2026-02-03,APPLE.COM/BILL,ap-a2,-9.99",
			"2026-02-18,APPLE.COM/BILL,ap-b2,-14.99",
			"2026-03-03,APPLE.COM/BILL,ap-a3,-9.99",
			"2026-03-18,APPLE.COM/BILL,ap-b3,-17.99",
		}, "\n")+"\n", nil, nil)

		lookback12 := 12
		report, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
			Destination:    "card-1001",
			AsOf:           "2026-03-31",
			LookbackMonths: &lookback12,
		})
		if err != nil {
			t.Fatalf("DetectRecurringCharges: %v", err)
		}
		if len(report.Candidates) != 2 {
			t.Fatalf("expected 2 different-day APPLE.COM/BILL candidates, got %d: %+v", len(report.Candidates), report.Candidates)
		}
		b := report.Candidates[0]
		if b.Cadence != "monthly" || b.MedianIntervalDays != 29 ||
			b.FirstAmount.Cents() != 1499 || b.LatestAmount.Cents() != 1799 || b.AverageAmount.Cents() != 1599 ||
			b.PriceStatus != "increased" || b.PriceDelta.Cents() != 300 || b.PriceDeltaBps != 2001 ||
			b.EstimatedAnnualCost.Cents() != 21588 || b.AnnualizedPriceDelta.Cents() != 3600 ||
			b.NextExpectedDate != "2026-04-18" {
			t.Fatalf("unexpected Sub B (18th): %+v", b)
		}
		a := report.Candidates[1]
		if a.Cadence != "monthly" || a.MedianIntervalDays != 29 ||
			a.FirstAmount.Cents() != 999 || a.LatestAmount.Cents() != 999 || a.AverageAmount.Cents() != 999 ||
			a.PriceStatus != "unchanged" || a.PriceDelta.Cents() != 0 || a.PriceDeltaBps != 0 ||
			a.EstimatedAnnualCost.Cents() != 11988 || a.AnnualizedPriceDelta.Cents() != 0 ||
			a.NextExpectedDate != "2026-04-03" {
			t.Fatalf("unexpected Sub A (3rd): %+v", a)
		}
		if report.TotalAnnualizedCost.Cents() != 33576 || report.TotalAnnualizedCreep.Cents() != 3600 {
			t.Fatalf("unexpected totals: cost=%s creep=%s", report.TotalAnnualizedCost.String(), report.TotalAnnualizedCreep.String())
		}
	})

	t.Run("F4_different_day_multi_subscription_with_one_off_noise", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		importRecurringCSV(t, h, "card-1001", "bank-1", "1001", "credit-card", strings.Join([]string{
			"Date,Payee,Ref,Amount",
			"2026-01-03,APPLE.COM/BILL,ap-a1,-9.99",
			"2026-01-18,APPLE.COM/BILL,ap-b1,-14.99",
			"2026-02-03,APPLE.COM/BILL,ap-a2,-9.99",
			"2026-02-10,APPLE.COM/BILL,ap-oneoff,-4.99",
			"2026-02-18,APPLE.COM/BILL,ap-b2,-14.99",
			"2026-03-03,APPLE.COM/BILL,ap-a3,-9.99",
			"2026-03-18,APPLE.COM/BILL,ap-b3,-17.99",
		}, "\n")+"\n", nil, nil)

		lookback12 := 12
		report, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
			Destination:    "card-1001",
			AsOf:           "2026-03-31",
			LookbackMonths: &lookback12,
		})
		if err != nil {
			t.Fatalf("DetectRecurringCharges: %v", err)
		}
		if len(report.Candidates) != 2 {
			t.Fatalf("expected 2 candidates (one-off $4.99 dropped), got %d: %+v", len(report.Candidates), report.Candidates)
		}
		if report.TotalAnnualizedCost.Cents() != 33576 || report.TotalAnnualizedCreep.Cents() != 3600 {
			t.Fatalf("unexpected totals with one-off noise: cost=%s creep=%s", report.TotalAnnualizedCost.String(), report.TotalAnnualizedCreep.String())
		}
	})

	t.Run("different_day_10_day_offset_google_services", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		importRecurringCSV(t, h, "card-1001", "bank-1", "1001", "credit-card", strings.Join([]string{
			"Date,Payee,Ref,Amount",
			"2026-01-05,GOOGLE *SERVICES,g-a1,-9.99",
			"2026-01-15,GOOGLE *SERVICES,g-b1,-14.99",
			"2026-02-05,GOOGLE *SERVICES,g-a2,-9.99",
			"2026-02-15,GOOGLE *SERVICES,g-b2,-14.99",
			"2026-03-05,GOOGLE *SERVICES,g-a3,-9.99",
			"2026-03-15,GOOGLE *SERVICES,g-b3,-14.99",
		}, "\n")+"\n", nil, nil)

		lookback12 := 12
		report, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
			Destination:    "card-1001",
			AsOf:           "2026-03-31",
			LookbackMonths: &lookback12,
		})
		if err != nil {
			t.Fatalf("DetectRecurringCharges: %v", err)
		}
		if len(report.Candidates) != 2 {
			t.Fatalf("expected 2 GOOGLE *SERVICES monthly candidates, got %d: %+v", len(report.Candidates), report.Candidates)
		}
		if report.TotalAnnualizedCost.Cents() != 29976 || report.TotalAnnualizedCreep.Cents() != 0 {
			t.Fatalf("unexpected GOOGLE *SERVICES totals: cost=%s creep=%s", report.TotalAnnualizedCost.String(), report.TotalAnnualizedCreep.String())
		}
	})

	// AC-3 / F-6: Negative controls — irregular retail, weekly coffee, 8-visit coffee, Whole Foods, and twice-weekly with skipped fortnight.
	t.Run("F6_negative_controls_irregular_and_weekly_retail", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		importRecurringCSV(t, h, "card-1001", "bank-1", "1001", "credit-card", strings.Join([]string{
			"Date,Payee,Ref,Amount",
			// (a) Corner Coffee: 15 irregular visits over 3 months ($4.75-$7.25, including coincidental ~30d pairs).
			"2026-01-03,Corner Coffee,cc-01,-5.50",
			"2026-01-09,Corner Coffee,cc-02,-6.15",
			"2026-01-14,Corner Coffee,cc-03,-4.75",
			"2026-01-21,Corner Coffee,cc-04,-7.25",
			"2026-01-28,Corner Coffee,cc-05,-5.80",
			"2026-02-02,Corner Coffee,cc-06,-5.50",
			"2026-02-08,Corner Coffee,cc-07,-6.40",
			"2026-02-13,Corner Coffee,cc-08,-4.90",
			"2026-02-19,Corner Coffee,cc-09,-6.95",
			"2026-02-26,Corner Coffee,cc-10,-5.25",
			"2026-03-04,Corner Coffee,cc-11,-5.50",
			"2026-03-11,Corner Coffee,cc-12,-6.10",
			"2026-03-16,Corner Coffee,cc-13,-7.10",
			"2026-03-22,Corner Coffee,cc-14,-4.85",
			"2026-03-29,Corner Coffee,cc-15,-6.00",
			// (a2) Neighborhood Espresso: 8 irregular visits over 2 months ($5.50-$6.25).
			"2026-01-05,Neighborhood Espresso,ne-1,-5.50",
			"2026-01-12,Neighborhood Espresso,ne-2,-6.00",
			"2026-01-19,Neighborhood Espresso,ne-3,-5.75",
			"2026-01-27,Neighborhood Espresso,ne-4,-6.25",
			"2026-02-04,Neighborhood Espresso,ne-5,-5.55",
			"2026-02-11,Neighborhood Espresso,ne-6,-6.10",
			"2026-02-18,Neighborhood Espresso,ne-7,-5.80",
			"2026-02-26,Neighborhood Espresso,ne-8,-6.20",
			// (b) Daily Drip: exact -$5.50 every Monday for 12 consecutive weeks (7-day weekly cadence).
			"2026-01-05,Daily Drip,dd-01,-5.50",
			"2026-01-12,Daily Drip,dd-02,-5.50",
			"2026-01-19,Daily Drip,dd-03,-5.50",
			"2026-01-26,Daily Drip,dd-04,-5.50",
			"2026-02-02,Daily Drip,dd-05,-5.50",
			"2026-02-09,Daily Drip,dd-06,-5.50",
			"2026-02-16,Daily Drip,dd-07,-5.50",
			"2026-02-23,Daily Drip,dd-08,-5.50",
			"2026-03-02,Daily Drip,dd-09,-5.50",
			"2026-03-09,Daily Drip,dd-10,-5.50",
			"2026-03-16,Daily Drip,dd-11,-5.50",
			"2026-03-23,Daily Drip,dd-12,-5.50",
			// (b2) Twice-weekly constant-amount coffee with one skipped fortnight (14-day gap) — must still be rejected.
			"2026-01-05,Twice Weekly Brew,tw-01,-5.50",
			"2026-01-08,Twice Weekly Brew,tw-02,-5.50",
			"2026-01-12,Twice Weekly Brew,tw-03,-5.50",
			"2026-01-15,Twice Weekly Brew,tw-04,-5.50",
			"2026-01-19,Twice Weekly Brew,tw-05,-5.50",
			"2026-01-22,Twice Weekly Brew,tw-06,-5.50",
			"2026-01-26,Twice Weekly Brew,tw-07,-5.50",
			"2026-01-29,Twice Weekly Brew,tw-08,-5.50",
			"2026-02-02,Twice Weekly Brew,tw-09,-5.50",
			"2026-02-05,Twice Weekly Brew,tw-10,-5.50",
			"2026-02-09,Twice Weekly Brew,tw-11,-5.50",
			"2026-02-12,Twice Weekly Brew,tw-12,-5.50",
			// Skipped fortnight (14-day gap from 2026-02-12 to 2026-02-26).
			"2026-02-26,Twice Weekly Brew,tw-13,-5.50",
			"2026-03-01,Twice Weekly Brew,tw-14,-5.50",
			// (c) Whole Foods Market: irregular groceries with occasional same-day double visits.
			"2026-01-02,Whole Foods Market,wf-1,-42.10",
			"2026-01-02,Whole Foods Market,wf-2,-18.50",
			"2026-01-14,Whole Foods Market,wf-3,-119.30",
			"2026-02-01,Whole Foods Market,wf-4,-65.20",
			"2026-02-19,Whole Foods Market,wf-5,-91.00",
			"2026-02-19,Whole Foods Market,wf-6,-14.80",
			"2026-03-05,Whole Foods Market,wf-7,-138.45",
		}, "\n")+"\n", nil, nil)

		report, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
			Destination: "card-1001",
			AsOf:        "2026-03-31",
		})
		if err != nil {
			t.Fatalf("DetectRecurringCharges: %v", err)
		}
		if report.EvidenceStatus != "complete" || len(report.Candidates) != 0 ||
			report.TotalAnnualizedCost.Cents() != 0 || report.TotalAnnualizedCreep.Cents() != 0 {
			t.Fatalf("expected 0 false-positive candidates, got status=%s cost=%s creep=%s candidates=%+v",
				report.EvidenceStatus, report.TotalAnnualizedCost.String(), report.TotalAnnualizedCreep.String(), report.Candidates)
		}
	})

	// AC-4 / F-7: Scheduled-entry interaction with multi-series same-payee.
	t.Run("F7_scheduled_policy_suppressed_unscheduled_policy_detected", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID:        "auto-ins",
			Kind:      planning.Expense,
			Name:      "ACME INSURANCE BLOOMINGTON",
			StartDate: "2026-10-06",
			Frequency: planning.Monthly,
			Category:  "insurance",
			Amount:    planning.USDFromCents(11049),
		}, ""); err != nil {
			t.Fatalf("SaveEntry: %v", err)
		}

		// Import 6 ACME INSURANCE postings on checking; Policy A (-110.49) matches auto-ins explicitly on import,
		// while same-day Policy B (-248.24) remains unscheduled.
		importRecurringCSV(t, h, "checking", "bank-1", "chk-1", "deposit", strings.Join([]string{
			"Date,Payee,Ref,Amount",
			"2026-10-06,ACME INSURANCE BLOOMINGTON,acme-a1,-110.49",
			"2026-10-06,ACME INSURANCE BLOOMINGTON,acme-b1,-248.24",
			"2026-11-06,ACME INSURANCE BLOOMINGTON,acme-a2,-110.49",
			"2026-11-06,ACME INSURANCE BLOOMINGTON,acme-b2,-248.24",
			"2026-12-06,ACME INSURANCE BLOOMINGTON,acme-a3,-110.49",
			"2026-12-06,ACME INSURANCE BLOOMINGTON,acme-b3,-248.24",
		}, "\n")+"\n", map[string]string{
			"acme-a1": "auto-ins",
			"acme-a2": "auto-ins",
			"acme-a3": "auto-ins",
		}, nil)

		// Default (includeScheduled: false): Policy A suppressed (3 postings), Policy B detected.
		defRep, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
			Destination: "checking",
			AsOf:        "2026-12-20",
		})
		if err != nil {
			t.Fatalf("DetectRecurringCharges(default): %v", err)
		}
		if defRep.SuppressedScheduled != 3 || len(defRep.Candidates) != 1 ||
			defRep.Candidates[0].EstimatedAnnualCost.Cents() != 297888 || defRep.Candidates[0].ScheduledEntryID != "" {
			t.Fatalf("unexpected default report: suppressed=%d candidates=%+v", defRep.SuppressedScheduled, defRep.Candidates)
		}

		// Opt-in (includeScheduled: true): both policies detected; scheduledEntryId populated only on Policy A.
		optRep, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
			Destination:      "checking",
			AsOf:             "2026-12-20",
			IncludeScheduled: true,
		})
		if err != nil {
			t.Fatalf("DetectRecurringCharges(includeScheduled): %v", err)
		}
		if optRep.SuppressedScheduled != 0 || len(optRep.Candidates) != 2 || optRep.TotalAnnualizedCost.Cents() != 430476 {
			t.Fatalf("unexpected opt-in report: suppressed=%d cost=%s candidates=%+v", optRep.SuppressedScheduled, optRep.TotalAnnualizedCost.String(), optRep.Candidates)
		}
		if optRep.Candidates[0].ScheduledEntryID != "" || optRep.Candidates[1].ScheduledEntryID != "auto-ins" {
			t.Fatalf("expected scheduledEntryId on Policy A only, got [0]=%q [1]=%q", optRep.Candidates[0].ScheduledEntryID, optRep.Candidates[1].ScheduledEntryID)
		}
	})

	// AC-6: Permutation determinism across memory and SQLite, plus cluster cap (>64 clusters).
	t.Run("AC6_permutation_determinism_and_cluster_cap", func(t *testing.T) {
		rows := []string{
			"2026-01-03,APPLE.COM/BILL,ap-a1,-9.99",
			"2026-01-18,APPLE.COM/BILL,ap-b1,-14.99",
			"2026-02-03,APPLE.COM/BILL,ap-a2,-9.99",
			"2026-02-18,APPLE.COM/BILL,ap-b2,-14.99",
			"2026-03-03,APPLE.COM/BILL,ap-a3,-9.99",
			"2026-03-18,APPLE.COM/BILL,ap-b3,-17.99",
			"2026-01-06,ACME INSURANCE,ac-a1,-110.49",
			"2026-01-06,ACME INSURANCE,ac-b1,-248.24",
			"2026-02-06,ACME INSURANCE,ac-a2,-110.49",
			"2026-02-06,ACME INSURANCE,ac-b2,-248.24",
			"2026-03-06,ACME INSURANCE,ac-a3,-110.49",
			"2026-03-06,ACME INSURANCE,ac-b3,-248.24",
		}
		reversed := slices.Clone(rows)
		slices.Reverse(reversed)

		runStore := func(t *testing.T, useSQLite bool, input []string) planning.DetectRecurringChargesReport {
			t.Helper()
			var h *planning.Household
			var err error
			if useSQLite {
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "det.sqlite"))
			} else {
				h, err = planning.WithStore(memory.New())
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// Add >70 high-frequency distinct-amount postings for one noisy merchant to exercise the 64-cluster cap.
			allRows := append(slices.Clone(input), func() []string {
				noisy := make([]string, 0, 75)
				for i := 0; i < 75; i++ {
					day := (i % 28) + 1
					month := (i / 28) + 1
					amt := fmt.Sprintf("-%d.%02d", 10+i*7, (i*13)%100)
					noisy = append(noisy, fmt.Sprintf("2026-%02d-%02d,MegaMart Random,mm-%03d,%s", month, day, i+1, amt))
				}
				return noisy
			}()...)
			csv := "Date,Payee,Ref,Amount\n" + strings.Join(allRows, "\n") + "\n"
			importRecurringCSV(t, h, "card-1001", "bank-1", "1001", "credit-card", csv, nil, nil)

			rep, err := h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{
				Destination: "card-1001",
				AsOf:        "2026-03-31",
			})
			if err != nil {
				t.Fatalf("DetectRecurringCharges: %v", err)
			}
			return rep
		}

		memFwd := runStore(t, false, rows)
		memRev := runStore(t, false, reversed)

		if len(memFwd.Candidates) != 4 {
			t.Fatalf("expected 4 candidates (2 ACME + 2 APPLE, 0 MegaMart), got %d: %+v", len(memFwd.Candidates), memFwd.Candidates)
		}
		if !reflect.DeepEqual(memFwd, memRev) {
			t.Fatalf("determinism mismatch vs memRev:\nwant=%+v\ngot =%+v", memFwd, memRev)
		}

		t.Run("sqlite", func(t *testing.T) {
			requireSQLite(t)
			sqlFwd := runStore(t, true, rows)
			sqlRev := runStore(t, true, reversed)
			for _, other := range []struct {
				name string
				rep  planning.DetectRecurringChargesReport
			}{
				{"sqlFwd", sqlFwd},
				{"sqlRev", sqlRev},
			} {
				if !reflect.DeepEqual(memFwd, other.rep) {
					t.Fatalf("determinism mismatch vs %s:\nwant=%+v\ngot =%+v", other.name, memFwd, other.rep)
				}
			}
		})
	})
}
