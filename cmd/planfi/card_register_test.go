package main

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

type cardRegisterFixture struct {
	Checking, Card planning.BankStatementRequest
	Reconciliation struct {
		Checking, Card planning.BankReconciliationRequest
	}
}

func TestCardRegisterAcrossStores(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		for _, fixture := range []string{"card-register", "card-register-60", "card-register-csv"} {
			t.Run(backend+"/"+fixture, func(t *testing.T) {
				ctx := t.Context()
				var h *planning.Household
				var err error
				switch backend {
				case "memory":
					h, err = planning.WithStore(memory.New())
				case "sqlite":
					h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "home.sqlite"))
				case "postgres":
					h, err = planning.Open(ctx, disposablePostgres(t))
				}
				if err != nil {
					t.Fatal(err)
				}
				defer h.Close()
				q := bankFixture[cardRegisterFixture](t, fixture)
				if _, err = h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(100000), ""); err != nil {
					t.Fatal(err)
				}
				if _, err = h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: "food", Date: "2024-01-01", To: "groceries", Amount: planning.USDFromCents(20000)}); err != nil {
					t.Fatal(err)
				}
				plan := testPlan()
				plan.Stocks.InitialValue = planning.USD{}
				plan.Debts = []planning.Debt{{Name: "visa", Balance: planning.USDFromCents(7), MinPayment: planning.USDFromCents(100)}}
				created, err := h.CreateScenario(ctx, "home", plan)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "home", Action: planning.LinkBudgetCash, Revision: created.Revision, Month: "2024-01"}); err != nil {
					t.Fatal(err)
				}
				selectCard := planning.InventoryForecastRequest{Scenario: "home", Months: 1, CardLiabilities: []planning.CardLiabilitySelection{{Destination: "visa", Date: "2024-01-31"}}}
				check := q.Checking
				card := q.Card
				unclassified := card
				unclassified.Allocations = map[string][]planning.PostingAllocation{"P1": card.Allocations["P1"]}
				if report, err := h.PreviewBankStatement(ctx, unclassified); err != nil || report.Ready {
					t.Fatal(report, err)
				}
				if _, err := h.ImportBankStatement(ctx, unclassified); err == nil {
					t.Fatal("unclassified positive refund accepted")
				}
				first, second := check, card
				cash, debt := int64(92000), int64(2000)
				if fixture == "card-register-60" {
					first, second = card, check
					cash, debt = 94000, 4000
				}
				if _, err = h.ImportBankStatement(ctx, first); err != nil {
					t.Fatal(err)
				}
				if tr, err := h.BankTransfers(ctx); err != nil || len(tr) != 1 || tr[0].Status != "pending" {
					t.Fatal(tr, err)
				}
				if _, err = h.ForecastWithAccounts(ctx, selectCard); err == nil {
					t.Fatal("included one-sided transfer")
				}
				if _, err = h.ImportBankStatement(ctx, second); err != nil {
					t.Fatal(err)
				}
				for _, statement := range []planning.BankStatementRequest{first, second} {
					actual, err := h.ImportBankStatement(ctx, statement)
					if err != nil {
						t.Fatal(err)
					}
					for _, row := range actual.Rows {
						if row.Status != "duplicate" {
							t.Fatal(row)
						}
					}
				}
				tr, err := h.BankTransfers(ctx)
				if err != nil || len(tr) != 1 || tr[0].Status != "paired" || tr[0].Debit.FITID != "CP1" || tr[0].Credit.FITID != "PAY1" {
					t.Fatal(tr, err)
				}
				for _, close := range []planning.BankReconciliationRequest{q.Reconciliation.Card, q.Reconciliation.Checking} {
					bad := close
					open := *close.Opening
					open.Amount = planning.USDFromCents(open.Amount.Cents() + 100)
					bad.Opening = &open
					if r, err := h.PreviewBankReconciliation(ctx, bad); err != nil || r.Status != "difference" {
						t.Fatal(r, err)
					}
					if _, err := h.FinishBankReconciliation(ctx, bad); err == nil {
						t.Fatal("closed discrepant statement")
					}
					if _, err := h.FinishBankReconciliation(ctx, close); err != nil {
						t.Fatal(err)
					}
				}
				spending, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
				if err != nil || spending.Purchases.Cents() != 12000 || spending.Refunds.Cents() != 2000 || spending.Net.Cents() != 10000 || len(spending.Categories) != 1 || spending.Categories[0].Category != "groceries" {
					t.Fatal(spending, err)
				}
				env, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2024-01-31"})
				if err != nil || env.Cash.Cents() != cash || env.CardPaymentReserve.Cents() != debt || env.AvailableToAssign.Cents() != 80000 || env.Unassigned.Cents() != 80000 || len(env.Categories) != 1 || env.Categories[0].Balance.Cents() != 10000 {
					t.Fatal(env, err)
				}
				preview, err := h.ForecastWithAccounts(ctx, selectCard)
				if err != nil {
					t.Fatal(err)
				}
				if len(preview.Sources) != 1 || preview.Sources[0].ReconciliationRevision == "" {
					t.Fatal(preview.Sources)
				}
				selectCard.ExpectedSourceVersion = &preview.SourceVersion
				_, err = h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: "emergency-reserve", Date: "2024-01-31", To: "repairs", Amount: planning.USDFromCents(1000)})
				if err != nil {
					t.Fatal(err)
				}
				receipt, err := h.ForecastWithAccountsReceipt(ctx, selectCard)
				if err != nil {
					t.Fatal(err)
				}
				if row := receipt.Rows[0]; row.Cash.Cents() != cash || row.DebtBalance.Cents() != debt || row.NetWorth.Cents() != 90000 {
					t.Fatal(row)
				}
				replay, err := planning.ReplayForecast(ctx, receipt)
				if err != nil || !reflect.DeepEqual(replay, receipt.Rows) {
					t.Fatal(err, replay)
				}
				mixed := selectCard
				mixed.CardLiabilities = []planning.CardLiabilitySelection{{Destination: "visa", Date: "2024-02-29"}}
				if _, err = h.ForecastWithAccounts(ctx, mixed); err == nil {
					t.Fatal("accepted mixed statement dates")
				}
				late := q.Card
				late.Statement = strings.Replace(late.Statement, "P1", "LATE", 1)
				late.Statement = strings.Replace(late.Statement, "-120.00", "-12.34", 1)
				late.Allocations = map[string][]planning.PostingAllocation{"LATE": {{Category: "groceries", Amount: planning.USDFromCents(1234)}}, "R1": q.Card.Allocations["R1"]}
				if _, err = h.ImportBankStatement(ctx, late); err != nil {
					t.Fatal(err)
				}
				if _, err = h.ForecastWithAccounts(ctx, selectCard); !errors.Is(err, planning.ErrRevisionConflict) {
					t.Fatalf("expected stale card source after late posting: %v", err)
				}
				if _, err = h.ForecastWithAccountsReceipt(ctx, selectCard); !errors.Is(err, planning.ErrRevisionConflict) {
					t.Fatalf("stale card capture: %v", err)
				}
				replay, err = planning.ReplayForecast(ctx, receipt)
				if err != nil || !reflect.DeepEqual(receipt.Rows, replay) {
					t.Fatal("original receipt changed", err)
				}

			})
		}
	}
}

func TestCardPaymentRequiresExplicitMatching(t *testing.T) {
	ctx := context.Background()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	q := bankFixture[cardRegisterFixture](t, "card-register")
	check := q.Checking
	if _, err = h.ImportBankStatement(ctx, check); err != nil {
		t.Fatal(err)
	}
	alternative := check
	alternative.Statement = strings.ReplaceAll(check.Statement, "CP1", "CP2")
	alternative.Transfers = map[string]planning.BankTransferSelection{"CP2": {ID: "payment-other", Counterparty: "visa", CardPayment: true}}
	if _, err = h.ImportBankStatement(ctx, alternative); err != nil {
		t.Fatal(err)
	}
	card := q.Card
	card.Transfers = nil
	r, err := h.PreviewBankStatement(ctx, card)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range r.Rows {
		if row.FITID == "PAY1" && (!reflect.DeepEqual(row.TransferCandidates, []string{"payment-jan", "payment-other"}) || r.Ready) {
			t.Fatal(r)
		}
	}
	if _, err = h.ImportBankStatement(ctx, card); err == nil {
		t.Fatal("ambiguous import wrote records")
	}
	if _, err = h.ImportBankStatement(ctx, q.Card); err != nil {
		t.Fatal(err)
	}
}

func TestUnfundedCardSpendingAndLateRefund(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	q := bankFixture[cardRegisterFixture](t, "card-register")
	if _, err = h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err = h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: "food", Date: "2024-01-01", To: "groceries", Amount: planning.USDFromCents(5000)}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []planning.BankStatementRequest{q.Card, q.Checking} {
		if _, err = h.ImportBankStatement(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	verify := func(date string, reserve, balance, unassigned, available int64) {
		t.Helper()
		r, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: date})
		if err != nil || len(r.Categories) != 1 || r.Cash.Cents() != 92000 || r.CardPaymentReserve.Cents() != reserve || r.Categories[0].Balance.Cents() != balance || r.Unassigned.Cents() != unassigned || r.AvailableToAssign.Cents() != available || unassigned+balance+reserve != 92000 {
			t.Fatal(r, err)
		}
	}
	verify("2024-01-31", 2000, -5000, 95000, 90000)
	late := q.Card
	// Keep only the posted refund; give it a new bank ID and February date.
	start, end := strings.Index(late.Statement, "<STMTTRN>"), strings.Index(late.Statement, "</BANKTRANLIST>")
	late.Statement = late.Statement[:start] + "<STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20240203120000<TRNAMT>30.00<FITID>FEB-REFUND<NAME>Grocery refund</STMTTRN>" + late.Statement[end:]
	late.Statement = strings.NewReplacer("20240131120000", "20240229120000", "<BALAMT>-20.00", "<BALAMT>10.00").Replace(late.Statement)
	late.Transfers = nil
	late.Allocations = map[string][]planning.PostingAllocation{"FEB-REFUND": {{Category: "groceries", Amount: planning.USDFromCents(3000)}}}
	if _, err = h.ImportBankStatement(ctx, late); err != nil {
		t.Fatal(err)
	}
	verify("2024-01-31", 2000, -5000, 95000, 90000)
	verify("2024-02-29", 0, -2000, 94000, 92000)
}

func TestIssuerFinanceChargesAndSettlement(t *testing.T) {
	for _, payment := range []string{"80", "60"} {
		ctx := t.Context()
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		q := bankFixture[cardRegisterFixture](t, "card-finance-charges")
		if payment == "60" {
			other := bankFixture[cardRegisterFixture](t, "card-register-60")
			q.Checking = other.Checking
			q.Card.Statement = strings.ReplaceAll(strings.ReplaceAll(q.Card.Statement, ">80.00<", ">60.00<"), ">-38.09<", ">-58.09<")
		}
		if _, err = h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(100000), ""); err != nil {
			t.Fatal(err)
		}
		poison := q.Card
		poison.Statement = strings.Replace(poison.Statement, ">-1.25<", ">1.25<", 1)
		if _, err = h.ImportBankStatement(ctx, poison); err == nil {
			t.Fatal("positive issuer charge imported")
		}
		r, err := h.PreviewBankStatement(ctx, q.Card)
		if err != nil || !r.Ready || len(r.Rows) != 6 || r.Rows[0].Status != "new" {
			t.Fatal(r, err)
		}
		if _, err = h.ImportBankStatement(ctx, q.Card); err != nil {
			t.Fatal(err)
		}
		if _, err = h.ImportBankStatement(ctx, q.Checking); err != nil {
			t.Fatal(err)
		}
		spend, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
		if err != nil || spend.Net.Cents() != 11809 || len(spend.Categories) != 2 || spend.Categories[0].Category != "card-charges" || spend.Categories[0].Net.Cents() != 1809 {
			t.Fatal(spend, err)
		}
		for _, close := range []planning.BankReconciliationRequest{q.Reconciliation.Card, q.Reconciliation.Checking} {
			if _, err = h.FinishBankReconciliation(ctx, close); err != nil {
				t.Fatal(err)
			}
		}
		cash, owed := int64(92000), int64(3809)
		if payment == "60" {
			cash, owed = 94000, 5809
		}
		// The debt selection requires a named liability in the scenario. Its own opening amounts and other assets are immaterial here.
		pl := testPlan()
		pl.Debts = []planning.Debt{{Name: "visa", MinPayment: planning.USDFromCents(100)}}
		created, err := h.CreateScenario(ctx, "linked", pl)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "linked", Month: "2024-01", Action: planning.LinkBudgetCash, Revision: created.Revision}); err != nil {
			t.Fatal(err)
		}
		f, err := h.ForecastWithAccounts(ctx, planning.InventoryForecastRequest{Scenario: "linked", Months: 1, CardLiabilities: []planning.CardLiabilitySelection{{Destination: "visa", Date: "2024-01-31"}}})
		if err != nil || f.Rows[0].Cash.Cents() != cash || f.Rows[0].DebtBalance.Cents() != owed {
			t.Fatal(f, err)
		}
		h.Close()
	}
}

func TestIssuerChargeNativeTypeSurvivesCSVReplay(t *testing.T) {
	csv := bankFixture[cardRegisterFixture](t, "card-register-csv").Card
	native := bankFixture[cardRegisterFixture](t, "card-finance-charges").Card
	csv.Statement += "2024-01-15,Issuer interest,-12.34,I1\r\n2024-01-15,Annual fee,-4.50,F1\r\n2024-01-15,Service charge,-1.25,S1\r\n"
	csv.Allocations = native.Allocations
	for _, pair := range [][2]planning.BankStatementRequest{{csv, native}, {native, csv}} {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.ImportBankStatement(t.Context(), pair[0]); err != nil {
			t.Fatal(err)
		}
		result, err := h.ImportBankStatement(t.Context(), pair[1])
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range result.Rows {
			if row.Status != "duplicate" {
				t.Fatal(result)
			}
		}
		changed := native
		changed.Statement = strings.Replace(changed.Statement, "<TRNTYPE>INT<", "<TRNTYPE>FEE<", 1)
		r, err := h.PreviewBankStatement(t.Context(), changed)
		if err != nil || r.Ready || r.Rows[3].Status != "conflict" {
			t.Fatal(r, err)
		}
		h.Close()
	}
}

func TestIssuerCostsRequireNegativeCardAmount(t *testing.T) {
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	q := bankFixture[cardRegisterFixture](t, "card-register")
	for _, kind := range []string{"INT", "FEE", "SRVCHG"} {
		deposit := q.Checking
		deposit.Statement = strings.Replace(deposit.Statement, "<TRNTYPE>DEBIT<", "<TRNTYPE>"+kind+"<", 1)
		if _, err = h.PreviewBankStatement(t.Context(), deposit); err == nil {
			t.Fatal("issuer-only type accepted in deposit account", kind)
		}
		issuer := q.Card
		issuer.Statement = strings.Replace(issuer.Statement, "<TRNTYPE>CREDIT<", "<TRNTYPE>"+kind+"<", 1)
		if _, err = h.PreviewBankStatement(t.Context(), issuer); err == nil {
			t.Fatal("positive card charge accepted", kind)
		}
	}
}
