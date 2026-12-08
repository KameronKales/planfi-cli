package planning_test

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestSecondaryDomainDeleteAndArchiveSymmetry(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "crud.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// 0. Empty ListLenderLoans returns non-nil empty slice ([] in JSON).
			emptyLoans, err := h.ListLenderLoans(ctx, planning.ListLenderLoansRequest{})
			if err != nil {
				t.Fatal(err)
			}
			rawEmptyLoans, err := json.Marshal(emptyLoans)
			if err != nil || string(rawEmptyLoans) != "[]" {
				t.Fatalf("expected empty ListLenderLoans to marshal as [], got %s (%v)", string(rawEmptyLoans), err)
			}

			// 1. Delete merchant rule (stale rev, valid rev, missing).
			rule, err := h.SaveMerchantRule(ctx, planning.MerchantRule{ID: "coffee", PayeeContains: "Coffee", Category: "dining"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.DeleteMerchantRule(ctx, "coffee", "stale"); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected revision conflict, got %v", err)
			}
			delRule, err := h.DeleteMerchantRule(ctx, "coffee", rule.Revision)
			if err != nil || delRule.ID != "coffee" {
				t.Fatalf("delete merchant rule failed: %+v %v", delRule, err)
			}
			if _, err := h.DeleteMerchantRule(ctx, "coffee", rule.Revision); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound after delete, got %v", err)
			}

			// 2. Delete category spending target.
			target := planning.USDFromCents(40000)
			savedPlan, err := h.SaveCategorySpendingTarget(ctx, planning.SaveCategorySpendingTargetRequest{Month: "2026-01", Category: "groceries", Target: &target})
			if err != nil || savedPlan.Revision == "" {
				t.Fatalf("save target failed: %+v %v", savedPlan, err)
			}
			rev := savedPlan.Revision
			if _, err := h.DeleteCategorySpendingTarget(ctx, planning.DeleteCategorySpendingTargetRequest{Month: "2026-01", Category: "groceries", Revision: "stale"}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected revision conflict, got %v", err)
			}
			cleared, err := h.DeleteCategorySpendingTarget(ctx, planning.DeleteCategorySpendingTargetRequest{Month: "2026-01", Category: "groceries", Revision: rev})
			if err != nil {
				t.Fatalf("delete target failed: %v", err)
			}
			if _, known := cleared.Target.Value(); known {
				t.Fatalf("expected cleared target, got %+v", cleared)
			}

			// 3. Archive investment account (hidden by default, visible with IncludeArchived, valuations preserved).
			acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "old-broker", Name: "Old Broker", Kind: "brokerage", Institution: "Example",
					Owners: []string{"Alex"}, AsOf: "2026-01-15", Balance: planning.KnownBalance(planning.USDFromCents(500000)),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveInvestmentAccount(ctx, "old-broker", acct.Revision+9); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected revision conflict, got %v", err)
			}
			archivedAcct, err := h.ArchiveInvestmentAccount(ctx, "old-broker", acct.Revision)
			if err != nil || !archivedAcct.Account.Archived || archivedAcct.Revision != acct.Revision+1 {
				t.Fatalf("archive account failed: %+v %v", archivedAcct, err)
			}
			activeList, err := h.InvestmentAccounts(ctx, planning.InvestmentAccountFilter{})
			if err != nil || len(activeList.Accounts) != 0 {
				t.Fatalf("expected archived account hidden by default, got %+v %v", activeList.Accounts, err)
			}
			allList, err := h.InvestmentAccounts(ctx, planning.InvestmentAccountFilter{IncludeArchived: true})
			if err != nil || len(allList.Accounts) != 1 || !allList.Accounts[0].Account.Archived {
				t.Fatalf("expected archived account with IncludeArchived, got %+v %v", allList.Accounts, err)
			}
			// Archived investment account cannot be mutated, re-archived, or receive brokerage activity.
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Revision: archivedAcct.Revision + 9,
				Account: planning.InvestmentAccount{
					ID: "old-broker", Name: "Old Broker", Kind: "brokerage", Institution: "Example",
					Owners: []string{"Alex"}, AsOf: "2026-01-20", Balance: planning.KnownBalance(planning.USDFromCents(600000)),
				},
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale save to archived account, got %v", err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Revision: archivedAcct.Revision,
				Account: planning.InvestmentAccount{
					ID: "old-broker", Name: "Old Broker", Kind: "brokerage", Institution: "Example",
					Owners: []string{"Alex"}, AsOf: "2026-01-20", Balance: planning.KnownBalance(planning.USDFromCents(600000)),
				},
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput mutating archived account, got %v", err)
			}
			if _, err := h.ArchiveInvestmentAccount(ctx, "old-broker", archivedAcct.Revision); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput double-archiving account, got %v", err)
			}
			if _, err := h.PostBrokerageInterest(ctx, planning.PostBrokerageInterestRequest{
				Account:  "old-broker",
				Revision: archivedAcct.Revision,
				Interest: planning.BrokerageInterest{
					ID: "int-1", Date: "2026-01-20", Amount: planning.USDFromCents(500),
				},
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput posting interest to archived account, got %v", err)
			}
			if _, err := h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
				Account:  "old-broker",
				Revision: archivedAcct.Revision,
				Trade: planning.BrokerageTrade{
					ID: "buy-1", Date: "2026-01-20", Side: "buy", Symbol: "VTI", Shares: 1, Price: planning.USDFromCents(20000),
				},
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput posting trade to archived account, got %v", err)
			}
			if _, err := h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
				Account:  "old-broker",
				Revision: archivedAcct.Revision,
				Dividend: planning.BrokerageDividend{
					ID: "div-1", Date: "2026-01-20", Symbol: "VTI", Amount: planning.USDFromCents(1000), TaxCharacter: "qualified",
				},
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput posting dividend to archived account, got %v", err)
			}
			if _, err := h.PostBrokerageSplit(ctx, planning.PostBrokerageSplitRequest{
				Account:  "old-broker",
				Revision: archivedAcct.Revision,
				Split: planning.BrokerageSplit{
					ID: "split-1", Date: "2026-01-20", Symbol: "VTI", NewShares: 2, OldShares: 1,
				},
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput posting split to archived account, got %v", err)
			}
			activeBroker, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "active-broker", Name: "Active Broker", Kind: "brokerage", Institution: "Example",
					Owners: []string{"Alex"}, AsOf: "2026-01-15", Balance: planning.KnownBalance(planning.USDFromCents(500000)),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.TransferBrokerageLot(ctx, planning.BrokerageLotTransferRequest{
				ID: "xfer-1", Date: "2026-01-20", FromAccount: "old-broker", FromRevision: archivedAcct.Revision,
				ToAccount: "active-broker", ToRevision: activeBroker.Revision, LotID: "lot-1", Shares: planning.WholeShares(1), Price: planning.USDFromCents(20000),
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput transferring lot from archived account, got %v", err)
			}
			if _, err := h.TransferBrokerageLot(ctx, planning.BrokerageLotTransferRequest{
				ID: "xfer-2", Date: "2026-01-20", FromAccount: "active-broker", FromRevision: activeBroker.Revision,
				ToAccount: "old-broker", ToRevision: archivedAcct.Revision, LotID: "lot-1", Shares: planning.WholeShares(1), Price: planning.USDFromCents(20000),
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput transferring lot to archived account, got %v", err)
			}
			afterAcct, err := h.InvestmentAccount(ctx, "old-broker")
			if err != nil || !afterAcct.Account.Archived || afterAcct.Revision != archivedAcct.Revision {
				t.Fatalf("archived investment account mutated unexpectedly: %+v %v", afterAcct, err)
			}

			// 4. Archive lender loan (preserves loan register + archived:true, guards mutations, list-lender-loans sorting/filtering).
			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(500000), ""); err != nil {
				t.Fatal(err)
			}
			openingEscrow := planning.USDFromCents(100000)
			loan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID: "zeta-loan", Date: "2026-01-01", Principal: planning.USDFromCents(1000000), OpeningEscrow: &openingEscrow,
			})
			if err != nil {
				t.Fatal(err)
			}
			activeLoan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID: "alpha-loan", Date: "2026-01-01", Principal: planning.USDFromCents(500000),
			})
			if err != nil {
				t.Fatal(err)
			}
			priorPay, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID: "loan-pay-prior", Destination: "checking", Date: "2026-01-10", Payee: "Lender", Amount: planning.USDFromCents(-25000),
			})
			if err != nil {
				t.Fatal(err)
			}
			linkedPriorPay, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				LoanID: "zeta-loan", Destination: "checking", FITID: priorPay.FITID, Revision: priorPay.Revision,
				Principal: planning.USDFromCents(20000), Interest: planning.USDFromCents(5000),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveLenderLoan(ctx, "zeta-loan", "stale"); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected revision conflict, got %v", err)
			}
			archivedLoan, err := h.ArchiveLenderLoan(ctx, "zeta-loan", loan.Revision)
			if err != nil || !archivedLoan.Archived || archivedLoan.Revision == loan.Revision {
				t.Fatalf("archive loan failed: %+v %v", archivedLoan, err)
			}
			reg, err := h.LoanRegister(ctx, planning.LoanRegisterRequest{LoanID: "zeta-loan", Date: "2026-01-31"})
			if err != nil || !reg.Loan.Archived || reg.RemainingDebt.Cents() != 980000 || len(reg.Payments) != 1 {
				t.Fatalf("expected preserved archived loan register, got %+v %v", reg, err)
			}

			// ListLenderLoans hides archived by default and sorts by ascending ID.
			activeOnly, err := h.ListLenderLoans(ctx, planning.ListLenderLoansRequest{})
			if err != nil || len(activeOnly) != 1 || activeOnly[0].ID != activeLoan.ID || activeOnly[0].Archived {
				t.Fatalf("expected only active alpha-loan, got %+v %v", activeOnly, err)
			}
			allLoans, err := h.ListLenderLoans(ctx, planning.ListLenderLoansRequest{IncludeArchived: true})
			if err != nil || len(allLoans) != 2 || allLoans[0].ID != "alpha-loan" || allLoans[1].ID != "zeta-loan" || !allLoans[1].Archived {
				t.Fatalf("expected [alpha-loan, zeta-loan(archived)] sorted by id, got %+v %v", allLoans, err)
			}

			// Archived loan cannot be saved/unarchived, double-archived, paid, reassigned away from, or disbursed.
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID: "zeta-loan", Date: "2026-01-01", Principal: planning.USDFromCents(1000000), OpeningEscrow: &openingEscrow, Revision: archivedLoan.Revision,
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput saving archived loan, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/id" {
				t.Fatalf("expected /id pointer saving archived loan, got %q (%v)", ptr, ok)
			}
			if _, err := h.ArchiveLenderLoan(ctx, "zeta-loan", archivedLoan.Revision); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput double-archiving loan, got %v", err)
			}
			newPay, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID: "loan-pay-after", Destination: "checking", Date: "2026-01-20", Payee: "Lender", Amount: planning.USDFromCents(-10000),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				LoanID: "zeta-loan", Destination: "checking", FITID: newPay.FITID, Revision: newPay.Revision,
				Principal: planning.USDFromCents(8000), Interest: planning.USDFromCents(2000),
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput paying archived loan, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/loanId" {
				t.Fatalf("expected /loanId pointer paying archived loan, got %q (%v)", ptr, ok)
			}
			if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				LoanID: "alpha-loan", Destination: "checking", FITID: linkedPriorPay.FITID, Revision: linkedPriorPay.Revision,
				Principal: planning.USDFromCents(20000), Interest: planning.USDFromCents(5000),
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput reassigning payment away from archived loan, got %v", err)
			}
			if _, err := h.RecordEscrowDisbursement(ctx, planning.EscrowDisbursement{
				LoanID: "zeta-loan", ID: "tax-1", Date: "2026-01-25", Category: "property-tax", Amount: planning.USDFromCents(5000),
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput disbursing escrow on archived loan, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/loanId" {
				t.Fatalf("expected /loanId pointer disbursing archived loan escrow, got %q (%v)", ptr, ok)
			}
			regAfter, err := h.LoanRegister(ctx, planning.LoanRegisterRequest{LoanID: "zeta-loan", Date: "2026-01-31"})
			if err != nil || !regAfter.Loan.Archived || regAfter.Loan.Revision != archivedLoan.Revision || regAfter.RemainingDebt.Cents() != 980000 {
				t.Fatalf("archived loan mutated unexpectedly: %+v %v", regAfter, err)
			}
		})
	}
}
