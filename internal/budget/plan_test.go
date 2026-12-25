package budget

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func TestHouseholdForecast(t *testing.T) {
	p := Plan{Balance: &SavedBalance{Balance: Balance{"2028-01-10", 100000}}, Entries: []SavedEntry{
		{Entry: Entry{ID: "pay", Kind: "income", Amount: 10000, Frequency: "biweekly", Start: "2027-12-31"}},
		{Entry: Entry{ID: "daycare", Kind: "expense", Amount: 2500, Frequency: "monthly", Start: "2028-02-29", End: "2028-03-29"}},
		{Entry: Entry{ID: "bill", Kind: "expense", Amount: 100, Frequency: "monthly", Start: "2027-10-31"}},
		{Entry: Entry{ID: "one", Kind: "expense", Amount: 500, Frequency: "once", Start: "2028-01-10"}},
		{Entry: Entry{ID: "old", Kind: "expense", Amount: 999, Frequency: "once", Start: "2028-01-09"}},
	}}
	until, _ := date("2028-03-31")
	f, err := forecast(p, until)
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{119400, 136800, 154200}
	for i, m := range f.Months {
		if m.Closing != want[i] {
			t.Fatalf("%s got %+v want closing %d", m.Month, m, want[i])
		}
	}
	if f.Ending != 154200 || len(f.Months) != 3 {
		t.Fatal(f)
	}
	partial, _ := date("2028-02-28")
	f, err = forecast(p, partial)
	if err != nil || f.Ending != 139400 {
		t.Fatalf("partial forecast: %+v %v", f, err)
	}
}
func TestInvalidPlan(t *testing.T) {
	if _, err := forecast(Plan{}, time.Time{}); err == nil {
		t.Fatal("missing starting cash accepted")
	}
	e := Entry{ID: "bill", Name: "test", Kind: "expense", Amount: 5, Frequency: "biweekly", Start: "2026-01-01"}
	if e.validate() == nil {
		t.Fatal("invalid bill frequency")
	}
	e.Frequency = "monthly"
	e.End = "2025-12-31"
	if e.validate() == nil {
		t.Fatal("reversed dates")
	}
	if _, err := date("2026-02-29"); err == nil {
		t.Fatal("invalid leap day")
	}
}

func TestThreePaychecks(t *testing.T) {
	lo, _ := date("2028-06-01")
	hi, _ := date("2028-06-30")
	if n := len(dueDates(Entry{Frequency: "biweekly", Start: "2027-12-31"}, lo, hi)); n != 3 {
		t.Fatalf("got %d paychecks", n)
	}
}

func TestScheduledEvents(t *testing.T) {
	lo, _ := date("2026-04-02")
	hi, _ := date("2027-04-01")
	e := SavedEntry{
		Entry: Entry{
			ID:          "hoa",
			Name:        "HOA Dues",
			Kind:        "expense",
			Category:    "hoa",
			Amount:      30000,
			Frequency:   "quarterly",
			Start:       "2026-07-04",
			NextWeekday: true,
		},
		Overrides: map[string]int64{
			"2026-07": 0,
			"2026-10": 36000,
		},
	}
	events := ScheduledEvents(e, lo, hi)
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d: %+v", len(events), events)
	}
	if events[0].Date != "2026-07-06" || events[0].Amount != 0 || events[0].Adjustment == nil {
		t.Fatalf("unexpected first event: %+v", events[0])
	}
	if events[1].Date != "2026-10-05" || events[1].Amount != 36000 || events[1].Adjustment == nil {
		t.Fatalf("unexpected second event: %+v", events[1])
	}
	if events[2].Date != "2027-01-04" || events[2].Amount != 30000 || events[2].Adjustment != nil {
		t.Fatalf("unexpected third event: %+v", events[2])
	}
}

func overviewPlan() Plan {
	p := Plan{Balance: &SavedBalance{Balance: Balance{"2030-06-10", 120000}}, Cards: []SavedCard{{Card: Card{ID: "travel", Name: "Travel", CloseDay: 16, DueDay: 12}}, {Card: Card{ID: "store", Name: "Store", CloseDay: 3, DueDay: 7}}}, Entries: []SavedEntry{
		{Entry: Entry{ID: "pay", Name: "Pay", Kind: "income", Frequency: "biweekly", Start: "2030-06-05", Amount: 42000}},
		{Entry: Entry{ID: "bill", Name: "Utilities", Kind: "expense", Frequency: "monthly", Start: "2030-06-01", Amount: 2800}},
		{Entry: Entry{ID: "one", Name: "Supplies", Kind: "expense", Frequency: "once", Start: "2030-06-10", Amount: 1300}},
	}}
	entry, err := (statementInput{CardID: "travel", Month: "2030-06", Amount: 2200}).booked(p)
	if err != nil {
		panic(err)
	}
	p.Entries = append(p.Entries, entry)
	return p
}

func TestCrossAccountLinkValidationAndRoundTrip(t *testing.T) {
	ctx := t.Context()

	// 1. Backward compatibility: legacy BankPosting JSON omits CrossAccountLink
	// and unmarshals cleanly with CrossAccountLink == nil.
	legacy := BankPosting{
		Bank:        "chk-bank",
		Account:     "chk-acct",
		Destination: "checking",
		FITID:       "legacy-1",
		Date:        "2026-06-01",
		Name:        "Groceries",
		Key:         "checking/legacy-1",
		Cents:       -12500,
	}
	rawLegacy, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("Marshal legacy: %v", err)
	}
	if strings.Contains(string(rawLegacy), "CrossAccountLink") {
		t.Fatalf("expected legacy posting JSON to omit CrossAccountLink, got %s", rawLegacy)
	}
	var decodedLegacy BankPosting
	if err := json.Unmarshal(rawLegacy, &decodedLegacy); err != nil {
		t.Fatalf("Unmarshal legacy: %v", err)
	}
	if decodedLegacy.CrossAccountLink != nil {
		t.Fatalf("expected nil CrossAccountLink for legacy posting, got %+v", decodedLegacy.CrossAccountLink)
	}
	if err := decodedLegacy.ValidateCrossAccountLink(); err != nil {
		t.Fatalf("ValidateCrossAccountLink(nil): %v", err)
	}

	// 2. Round-trip all 3 valid CrossAccountLink kinds through @bank/ storage (zero migration).
	contrib := BankPosting{
		Bank:        "chk-bank",
		Account:     "chk-acct",
		Destination: "checking",
		FITID:       "wire-out",
		Date:        "2026-06-12",
		Name:        "Vanguard Wire",
		Key:         "checking/wire-out",
		Cents:       -502500,
		CrossAccountLink: &CrossAccountLink{
			Kind:             CrossAccountLinkInvestmentContribution,
			LinkID:           "xlink-11111111",
			TargetRef:        "account:vanguard-taxable",
			InvestmentFlowID: "flow-out",
			PrincipalCents:   500000,
			FeeCents:         2500,
		},
	}
	withdrawal := BankPosting{
		Bank:        "chk-bank",
		Account:     "chk-acct",
		Destination: "checking",
		FITID:       "wire-in",
		Date:        "2026-06-22",
		Name:        "Vanguard Wire",
		Key:         "checking/wire-in",
		Cents:       198000,
		CrossAccountLink: &CrossAccountLink{
			Kind:             CrossAccountLinkInvestmentWithdrawal,
			LinkID:           "xlink-22222222",
			TargetRef:        "account:brokerage%20one",
			InvestmentFlowID: "flow-in",
			PrincipalCents:   200000,
			FeeCents:         2000,
		},
	}
	payroll := BankPosting{
		Bank:        "chk-bank",
		Account:     "chk-acct",
		Destination: "checking",
		FITID:       "pay-1",
		Date:        "2026-06-15",
		Name:        "Employer Payroll",
		Key:         "checking/pay-1",
		Cents:       350000,
		CrossAccountLink: &CrossAccountLink{
			Kind:           CrossAccountLinkPayrollNetDeposit,
			LinkID:         "xlink-33333333",
			TargetRef:      "entity:primary",
			SourceRecordID: "src-pay-20260615",
			PrincipalCents: 350000,
		},
	}

	db := memory.New()
	if err := db.Update(ctx, func(tx storage.Writer) error {
		if err := SaveBankPosting(ctx, tx, legacy); err != nil {
			return err
		}
		if err := SaveBankPosting(ctx, tx, contrib); err != nil {
			return err
		}
		if _, err := SaveBankPostingRevision(ctx, tx, withdrawal, ""); err != nil {
			return err
		}
		batch := NewBankBatch(tx)
		return batch.SavePosting(ctx, payroll)
	}); err != nil {
		t.Fatalf("save postings: %v", err)
	}

	var loaded Plan
	if err := db.View(ctx, func(tx storage.Reader) error {
		var err error
		loaded, err = Records(ctx, tx)
		return err
	}); err != nil {
		t.Fatalf("Records: %v", err)
	}
	byKey := make(map[string]BankPosting, len(loaded.BankPostings))
	for _, bp := range loaded.BankPostings {
		byKey[bp.Key] = bp
	}
	if byKey[legacy.Key].CrossAccountLink != nil {
		t.Fatalf("legacy posting gained CrossAccountLink: %+v", byKey[legacy.Key].CrossAccountLink)
	}
	for _, want := range []BankPosting{contrib, withdrawal, payroll} {
		got, ok := byKey[want.Key]
		if !ok {
			t.Fatalf("missing saved posting %q", want.Key)
		}
		if got.CrossAccountLink == nil || *got.CrossAccountLink != *want.CrossAccountLink {
			t.Fatalf("posting %q CrossAccountLink = %+v, want %+v", want.Key, got.CrossAccountLink, want.CrossAccountLink)
		}
	}

	// 3. Exact-cent conservation & schema invariant rejections.
	invalidCases := []struct {
		name    string
		posting BankPosting
	}{
		{
			name: "unsupported-kind",
			posting: BankPosting{Key: "bad", Cents: -100, CrossAccountLink: &CrossAccountLink{
				Kind: "unknown", LinkID: "xlink-bad", TargetRef: "account:a", InvestmentFlowID: "f", PrincipalCents: 100,
			}},
		},
		{
			name: "empty-link-id",
			posting: BankPosting{Key: "bad", Cents: -100, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentContribution, LinkID: "", TargetRef: "account:a", InvestmentFlowID: "f", PrincipalCents: 100,
			}},
		},
		{
			name: "whitespace-link-id",
			posting: BankPosting{Key: "bad", Cents: -100, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentContribution, LinkID: " xlink-1 ", TargetRef: "account:a", InvestmentFlowID: "f", PrincipalCents: 100,
			}},
		},
		{
			name: "nonpositive-principal",
			posting: BankPosting{Key: "bad", Cents: -100, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:a", InvestmentFlowID: "f", PrincipalCents: 0, FeeCents: 100,
			}},
		},
		{
			name: "negative-fee",
			posting: BankPosting{Key: "bad", Cents: -100, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:a", InvestmentFlowID: "f", PrincipalCents: 101, FeeCents: -1,
			}},
		},
		{
			name: "contrib-off-by-1-cent",
			posting: BankPosting{Key: "bad", Cents: -502500, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:vanguard", InvestmentFlowID: "f", PrincipalCents: 500000, FeeCents: 2499,
			}},
		},
		{
			name: "contrib-positive-posting",
			posting: BankPosting{Key: "bad", Cents: 500000, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:vanguard", InvestmentFlowID: "f", PrincipalCents: 500000,
			}},
		},
		{
			name: "contrib-min-int64",
			posting: BankPosting{Key: "bad", Cents: math.MinInt64, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:vanguard", InvestmentFlowID: "f", PrincipalCents: math.MaxInt64, FeeCents: 1,
			}},
		},
		{
			name: "contrib-missing-flow-id",
			posting: BankPosting{Key: "bad", Cents: -500000, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:vanguard", PrincipalCents: 500000,
			}},
		},
		{
			name: "contrib-unexpected-source-record-id",
			posting: BankPosting{Key: "bad", Cents: -500000, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:vanguard", InvestmentFlowID: "f", SourceRecordID: "src-1", PrincipalCents: 500000,
			}},
		},
		{
			name: "contrib-wrong-target-kind",
			posting: BankPosting{Key: "bad", Cents: -500000, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "entity:primary", InvestmentFlowID: "f", PrincipalCents: 500000,
			}},
		},
		{
			name: "withdrawal-off-by-1-cent",
			posting: BankPosting{Key: "bad", Cents: 198000, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentWithdrawal, LinkID: "xlink-2", TargetRef: "account:vanguard", InvestmentFlowID: "f", PrincipalCents: 200000, FeeCents: 2001,
			}},
		},
		{
			name: "withdrawal-negative-posting",
			posting: BankPosting{Key: "bad", Cents: -198000, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentWithdrawal, LinkID: "xlink-2", TargetRef: "account:vanguard", InvestmentFlowID: "f", PrincipalCents: 200000, FeeCents: 2000,
			}},
		},
		{
			name: "withdrawal-overflow",
			posting: BankPosting{Key: "bad", Cents: math.MaxInt64, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentWithdrawal, LinkID: "xlink-2", TargetRef: "account:vanguard", InvestmentFlowID: "f", PrincipalCents: math.MaxInt64, FeeCents: 1,
			}},
		},
		{
			name: "payroll-nonzero-fee",
			posting: BankPosting{Key: "bad", Cents: 350000, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkPayrollNetDeposit, LinkID: "xlink-3", TargetRef: "entity:primary", SourceRecordID: "src-1", PrincipalCents: 350000, FeeCents: 1,
			}},
		},
		{
			name: "payroll-amount-mismatch",
			posting: BankPosting{Key: "bad", Cents: 350000, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkPayrollNetDeposit, LinkID: "xlink-3", TargetRef: "entity:primary", SourceRecordID: "src-1", PrincipalCents: 350001,
			}},
		},
		{
			name: "payroll-missing-source-record-id",
			posting: BankPosting{Key: "bad", Cents: 350000, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkPayrollNetDeposit, LinkID: "xlink-3", TargetRef: "entity:primary", PrincipalCents: 350000,
			}},
		},
		{
			name: "payroll-wrong-target-kind",
			posting: BankPosting{Key: "bad", Cents: 350000, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkPayrollNetDeposit, LinkID: "xlink-3", TargetRef: "account:vanguard", SourceRecordID: "src-1", PrincipalCents: 350000,
			}},
		},
		{
			name: "payroll-unexpected-flow-id",
			posting: BankPosting{Key: "bad", Cents: 350000, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkPayrollNetDeposit, LinkID: "xlink-3", TargetRef: "entity:primary", SourceRecordID: "src-1", InvestmentFlowID: "flow-1", PrincipalCents: 350000,
			}},
		},
		{
			name: "noncanonical-target-ref-lowercase-hex",
			posting: BankPosting{Key: "bad", Cents: -500000, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:foo%2fbar", InvestmentFlowID: "f", PrincipalCents: 500000,
			}},
		},
		{
			name: "noncanonical-target-ref-extra-colon",
			posting: BankPosting{Key: "bad", Cents: -500000, CrossAccountLink: &CrossAccountLink{
				Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:foo:bar", InvestmentFlowID: "f", PrincipalCents: 500000,
			}},
		},
		{
			name: "mutual-exclusivity-transfer-id",
			posting: BankPosting{
				Key: "bad", Cents: -500000, TransferID: "tr-1",
				CrossAccountLink: &CrossAccountLink{
					Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:vanguard", InvestmentFlowID: "f", PrincipalCents: 500000,
				},
			},
		},
		{
			name: "mutual-exclusivity-native-transfer-id",
			posting: BankPosting{
				Key: "bad", Cents: -500000, NativeTransferID: "fx-1",
				CrossAccountLink: &CrossAccountLink{
					Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:vanguard", InvestmentFlowID: "f", PrincipalCents: 500000,
				},
			},
		},
		{
			name: "mutual-exclusivity-card-payment",
			posting: BankPosting{
				Key: "bad", Cents: -500000, CardPayment: true,
				CrossAccountLink: &CrossAccountLink{
					Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:vanguard", InvestmentFlowID: "f", PrincipalCents: 500000,
				},
			},
		},
		{
			name: "mutual-exclusivity-loan-payment",
			posting: BankPosting{
				Key: "bad", Cents: -500000, LoanPayment: &LoanPayment{LoanID: "mortgage-1", Principal: 500000},
				CrossAccountLink: &CrossAccountLink{
					Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:vanguard", InvestmentFlowID: "f", PrincipalCents: 500000,
				},
			},
		},
		{
			name: "mutual-exclusivity-schedule",
			posting: BankPosting{
				Key: "bad", Cents: -500000, Schedule: "rent",
				CrossAccountLink: &CrossAccountLink{
					Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:vanguard", InvestmentFlowID: "f", PrincipalCents: 500000,
				},
			},
		},
		{
			name: "mutual-exclusivity-credit-card",
			posting: BankPosting{
				Key: "bad", Cents: -500000, CreditCard: true,
				CrossAccountLink: &CrossAccountLink{
					Kind: CrossAccountLinkInvestmentContribution, LinkID: "xlink-1", TargetRef: "account:vanguard", InvestmentFlowID: "f", PrincipalCents: 500000,
				},
			},
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.posting.ValidateCrossAccountLink()
			if !errors.Is(err, contractjson.ErrInvalidInput) {
				t.Fatalf("ValidateCrossAccountLink() = %v, want ErrInvalidInput", err)
			}
			saveErr := db.Update(ctx, func(tx storage.Writer) error {
				return SaveBankPosting(ctx, tx, tc.posting)
			})
			if !errors.Is(saveErr, contractjson.ErrInvalidInput) {
				t.Fatalf("SaveBankPosting() = %v, want ErrInvalidInput", saveErr)
			}
		})
	}
}

func TestCrossAccountLinkBudgetConservation(t *testing.T) {
	ctx := t.Context()

	// Financial Case 3:
	// Opening checking cash: $20,000.00
	// Outbound wire 2026-06-12: -$5,025.00 = $5,000.00 principal + $25.00 fee
	// Inbound wire 2026-06-22: +$1,980.00 = $2,000.00 principal - $20.00 fee
	// Expected Budget: Income=$0.00, Expenses=$45.00, Transfers=-$3,000.00, Net=-$3,045.00, Closing=$16,955.00.
	p := Plan{
		Balance: &SavedBalance{Balance: Balance{Date: "2026-06-01", Cents: 2000000}},
		BankPostings: []BankPosting{
			{
				Key:         "checking/wire-out",
				Destination: "checking",
				FITID:       "wire-out",
				Date:        "2026-06-12",
				Name:        "Vanguard Wire",
				Cents:       -502500,
				CrossAccountLink: &CrossAccountLink{
					Kind:             CrossAccountLinkInvestmentContribution,
					LinkID:           "xlink-out",
					TargetRef:        "account:vanguard-taxable",
					InvestmentFlowID: "flow-out",
					PrincipalCents:   500000,
					FeeCents:         2500,
				},
			},
			{
				Key:         "checking/wire-in",
				Destination: "checking",
				FITID:       "wire-in",
				Date:        "2026-06-22",
				Name:        "Vanguard Wire",
				Cents:       198000,
				CrossAccountLink: &CrossAccountLink{
					Kind:             CrossAccountLinkInvestmentWithdrawal,
					LinkID:           "xlink-in",
					TargetRef:        "account:vanguard-taxable",
					InvestmentFlowID: "flow-in",
					PrincipalCents:   200000,
					FeeCents:         2000,
				},
			},
		},
	}

	cal, err := calendar(p, "2026-06")
	if err != nil {
		t.Fatalf("calendar: %v", err)
	}
	if cal.Income != 0 || cal.Expenses != 4500 || cal.Transfers != -300000 || cal.Net != -304500 {
		t.Fatalf("Case 3 calendar CashFlow = %+v, want Income=0 Expenses=4500 Transfers=-300000 Net=-304500", cal.CashFlow)
	}

	// Verify emitted Calendar events conserve exact cash impact.
	var evNet int64
	for _, ev := range cal.Events {
		if ev.Kind == "expense" {
			evNet -= ev.Amount
		} else {
			evNet += ev.Amount
		}
	}
	if evNet != -304500 || len(cal.Events) != 4 {
		t.Fatalf("Case 3 calendar events = %+v (signed net=%d), want 4 events summing to -304500", cal.Events, evNet)
	}

	through, _ := date("2026-06-30")
	fc, err := forecast(p, through)
	if err != nil {
		t.Fatalf("forecast: %v", err)
	}
	if fc.Ending != 1695500 || len(fc.Months) != 1 || fc.Months[0].Closing != 1695500 {
		t.Fatalf("Case 3 forecast = %+v, want closing 1695500", fc)
	}
	if fc.Months[0].Income != 0 || fc.Months[0].Expenses != 4500 || fc.Months[0].Transfers != -300000 || fc.Months[0].Net != -304500 {
		t.Fatalf("Case 3 forecast month CashFlow = %+v", fc.Months[0].CashFlow)
	}

	win, err := ProjectCalendarWindow(ctx, p, "2026-06", "2026-06")
	if err != nil {
		t.Fatalf("ProjectCalendarWindow: %v", err)
	}
	if len(win.Events) != 4 {
		t.Fatalf("ProjectCalendarWindow events = %+v, want 4", win.Events)
	}

	// Zero-fee investment transfer emits no fee expense event; payroll_net_deposit adds Income once.
	p2 := Plan{
		Balance: &SavedBalance{Balance: Balance{Date: "2026-06-01", Cents: 1000000}},
		BankPostings: []BankPosting{
			{
				Key:         "checking/ach-out",
				Destination: "checking",
				FITID:       "ach-out",
				Date:        "2026-06-10",
				Name:        "Vanguard ACH",
				Cents:       -100000,
				CrossAccountLink: &CrossAccountLink{
					Kind:             CrossAccountLinkInvestmentContribution,
					LinkID:           "xlink-ach",
					TargetRef:        "account:vanguard-taxable",
					InvestmentFlowID: "flow-ach",
					PrincipalCents:   100000,
				},
			},
			{
				Key:         "checking/payroll-1",
				Destination: "checking",
				FITID:       "payroll-1",
				Date:        "2026-06-15",
				Name:        "Employer Direct Deposit",
				Cents:       350000,
				Allocations: []PostingAllocation{{Category: "stale", Cents: 350000}}, // must still count as Income, never refund
				CrossAccountLink: &CrossAccountLink{
					Kind:           CrossAccountLinkPayrollNetDeposit,
					LinkID:         "xlink-pay-1",
					TargetRef:      "entity:primary",
					SourceRecordID: "src-pay-1",
					PrincipalCents: 350000,
				},
			},
		},
	}
	cal2, err := calendar(p2, "2026-06")
	if err != nil {
		t.Fatalf("calendar(p2): %v", err)
	}
	if cal2.Income != 350000 || cal2.Expenses != 0 || cal2.Transfers != -100000 || cal2.Net != 250000 {
		t.Fatalf("zero-fee + payroll CashFlow = %+v, want Income=350000 Expenses=0 Transfers=-100000 Net=250000", cal2.CashFlow)
	}
	if len(cal2.Events) != 2 {
		t.Fatalf("expected 2 events (no fee event), got %+v", cal2.Events)
	}
}
