package planning_test

import (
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

			// 4. Archive lender loan (preserves loan register).
			loan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{ID: "auto", Date: "2026-01-01", Principal: planning.USDFromCents(1000000)})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveLenderLoan(ctx, "auto", "stale"); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected revision conflict, got %v", err)
			}
			archivedLoan, err := h.ArchiveLenderLoan(ctx, "auto", loan.Revision)
			if err != nil || !archivedLoan.Archived || archivedLoan.Revision == loan.Revision {
				t.Fatalf("archive loan failed: %+v %v", archivedLoan, err)
			}
			reg, err := h.LoanRegister(ctx, planning.LoanRegisterRequest{LoanID: "auto", Date: "2026-01-31"})
			if err != nil || reg.RemainingDebt.Cents() != 1000000 {
				t.Fatalf("expected preserved loan register after archive, got %+v %v", reg, err)
			}
		})
	}
}
