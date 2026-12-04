package planning

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
)

func readTransitStatement[T any](t *testing.T, name string) T {
	t.Helper()
	input, err := os.ReadFile("../examples/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var result T
	if err := json.Unmarshal(input, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestCurrencyTransferInTransit(t *testing.T) {
	for _, tc := range []struct {
		name              string
		card, creditFirst bool
	}{
		{"interbank debit first", false, false},
		{"interbank credit first", false, true},
		{"card payment debit first", true, false},
		{"card payment credit first", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, err := WithStore(memory.New())
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			ctx := t.Context()
			checking := readTransitStatement[BankStatementRequest](t, "owned-transfer-checking")
			counterparty := readTransitStatement[BankStatementRequest](t, "owned-transfer-savings")
			start, debitDate, middle, settle := "2024-02-01", "2024-02-06", "2024-02-07", "2024-02-08"
			debitStamp, creditStamp := "20240206", "20240208"
			openChecking, openOther, net, bridge := int64(100000), int64(25000), "1250.00", "300.00"
			if tc.card {
				fixture := readTransitStatement[struct{ Checking, Card BankStatementRequest }](t, "card-register")
				checking, counterparty = fixture.Checking, fixture.Card
				// The $120 purchase and $20 refund precede the payment; the card owes $100.
				start, debitDate, middle, settle = "2024-01-15", "2024-01-20", "2024-01-21", "2024-01-22"
				debitStamp, creditStamp = "20240120", "20240122"
				counterparty.Statement = strings.Replace(counterparty.Statement, debitStamp, creditStamp, 1)
				openOther, net, bridge = -10000, "900.00", "80.00"
			}
			if tc.creditFirst {
				checking.Statement = strings.Replace(checking.Statement, debitStamp, creditStamp, 1)
				counterparty.Statement = strings.Replace(counterparty.Statement, creditStamp, debitStamp, 1)
				bridge = "-" + bridge
			}
			for _, input := range []BankStatementRequest{checking, counterparty} {
				if _, err := h.ImportBankStatement(ctx, input); err != nil {
					t.Fatal(err)
				}
			}
			// Independently confirmed balances before either side of the transfer posted.
			for _, account := range []struct {
				id    string
				cents int64
			}{{checking.Destination, openChecking}, {counterparty.Destination, openOther}} {
				balance := USDFromCents(account.cents)
				query := BankReconciliationRequest{Destination: account.id, Date: start, BankClose: &balance, Opening: &DatedCash{Date: start, Amount: balance}}
				if _, err := h.FinishBankReconciliation(ctx, query); err != nil {
					t.Fatal(err)
				}
			}
			for _, day := range []string{start, debitDate, middle, settle} {
				report, err := h.HouseholdCurrencyReport(ctx, HouseholdCurrencyReportRequest{AsOf: day})
				if err != nil || report.NetWorth.Value == nil || report.NetWorth.Value.Amount != net {
					t.Fatalf("%s: got net %+v, want %s, error %v", day, report.NetWorth, net, err)
				}
				var clearing []CurrencyAccountValue
				for _, a := range report.Accounts {
					if a.Source == "transfer-in-transit" {
						clearing = append(clearing, a)
					}
				}
				if day == debitDate || day == middle {
					if len(clearing) != 1 || clearing[0].Native.Amount != bridge || clearing[0].Date != debitDate {
						t.Fatalf("%s: got clearing %+v, want %s", day, clearing, bridge)
					}
				} else if len(clearing) != 0 {
					t.Fatalf("%s: unexpected clearing %+v", day, clearing)
				}
				for _, a := range report.Postings {
					if a.ID == "CP1" || a.ID == "PAY1" || a.ID == "CHK-17" || a.ID == "SVG-33" {
						t.Fatalf("%s: transfer contributed to category spending: %+v", day, a)
					}
				}
			}
		})
	}
}

func TestCurrencyAggregateOpeningDuringTransfer(t *testing.T) {
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := t.Context()
	if _, err := h.SetOpeningCash(ctx, "2024-02-07", USDFromCents(125000), ""); err != nil {
		t.Fatal(err)
	}
	for _, account := range []string{"checking", "savings"} {
		input := readTransitStatement[BankStatementRequest](t, "owned-transfer-"+account)
		if _, err := h.ImportBankStatement(ctx, input); err != nil {
			t.Fatal(err)
		}
	}
	for _, date := range []string{"2024-02-07", "2024-02-08", "2024-02-29"} {
		r, err := h.HouseholdCurrencyReport(ctx, HouseholdCurrencyReportRequest{AsOf: date})
		if err != nil || r.NetWorth.Value == nil || r.NetWorth.Value.Amount != "1250.00" || len(r.Postings) != 0 {
			t.Fatalf("%s: got %+v, expected $1,250 and no spending: %v", date, r, err)
		}
	}
}
