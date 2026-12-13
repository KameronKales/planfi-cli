package planning_test

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func openHSAReceiptTestHousehold(t *testing.T, backend string) *planning.Household {
	t.Helper()
	var (
		h   *planning.Household
		err error
	)
	if backend == "memory" {
		h, err = planning.WithStore(memory.New())
	} else {
		requireSQLite(t)
		h, err = planning.Open(t.Context(), filepath.Join(t.TempDir(), "hsa-receipts.sqlite"))
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func saveTestHSAAccount(t *testing.T, h *planning.Household, id, kind, openedOn string, balCents int64) planning.InvestmentAccountDetail {
	t.Helper()
	d, err := h.SaveInvestmentAccount(t.Context(), planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          id,
			Name:        "Account " + id,
			Owners:      []string{"Alex"},
			Institution: "Fidelity",
			Kind:        kind,
			OpenedOn:    openedOn,
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(balCents)),
		},
	})
	if err != nil {
		t.Fatalf("save account %s failed: %v", id, err)
	}
	return d
}

func TestHSAReceiptEstablishmentDateCliffAndValidation(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openHSAReceiptTestHousehold(t, backend)

			hsaDated := saveTestHSAAccount(t, h, "hsa-dated", "hsa", "2020-03-15", 1000000)
			saveTestHSAAccount(t, h, "hsa-no-open", "hsa", "", 1000000)
			saveTestHSAAccount(t, h, "broker-1", "brokerage", "2020-01-01", 1000000)
			archHSA := saveTestHSAAccount(t, h, "hsa-arch", "hsa", "2020-01-01", 1000000)
			if _, err := h.ArchiveInvestmentAccount(ctx, archHSA.Account.ID, archHSA.Revision); err != nil {
				t.Fatal(err)
			}

			// 1. Missing account -> ErrNotFound at /receipt/hsaAccountId.
			if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt: planning.HSAReceipt{
					ID:           "rx-missing",
					HSAAccountID: "no-such-hsa",
					ServiceDate:  "2026-01-10",
					Provider:     "Clinic",
					Amount:       planning.USDFromCents(15000),
				},
			}); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound for missing account, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/receipt/hsaAccountId" {
				t.Fatalf("expected /receipt/hsaAccountId pointer, got %q (%v)", ptr, ok)
			}

			// 2. Non-HSA account, archived HSA account, and HSA missing openedOn all rejected cleanly.
			for _, tc := range []struct {
				name      string
				acctID    string
				svcDate   string
				wantPtr   string
				wantInval bool
			}{
				{"non-hsa kind", "broker-1", "2026-01-10", "/receipt/hsaAccountId", true},
				{"archived hsa", "hsa-arch", "2026-01-10", "/receipt/hsaAccountId", true},
				{"missing openedOn", "hsa-no-open", "2026-01-10", "/receipt/hsaAccountId", true},
				{"openedOn minus 1 day cliff", "hsa-dated", "2020-03-14", "/receipt/serviceDate", true},
			} {
				_, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
					Receipt: planning.HSAReceipt{
						ID:           "rx-check",
						HSAAccountID: tc.acctID,
						ServiceDate:  tc.svcDate,
						Provider:     "Clinic",
						Amount:       planning.USDFromCents(15000),
					},
				})
				if !errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("%s: expected ErrInvalidInput, got %v", tc.name, err)
				}
				if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.wantPtr {
					t.Fatalf("%s: expected pointer %q, got %q (%v)", tc.name, tc.wantPtr, ptr, ok)
				}
			}

			// 3. Exact boundary cliff: serviceDate == account.openedOn succeeds!
			rec, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt: planning.HSAReceipt{
					ID:           "rx-open-day",
					HSAAccountID: "hsa-dated",
					ServiceDate:  "2020-03-15",
					Provider:     "  First Day Clinic  ",
					Description:  "  Initial lab panel  ",
					Amount:       planning.USDFromCents(42550),
				},
			})
			if err != nil {
				t.Fatalf("expected serviceDate == openedOn to succeed, got %v", err)
			}
			if rec.Revision != "1" || rec.Receipt.Provider != "First Day Clinic" || rec.Receipt.Description != "Initial lab panel" ||
				rec.UnreimbursedAmount.Cents() != 42550 {
				t.Fatalf("unexpected saved receipt: %+v", rec)
			}

			// 4. Updating HSA account cannot clear openedOn, move openedOn after active receipt, or change kind.
			badUpdates := []struct {
				name    string
				mutate  func(*planning.InvestmentAccount)
				wantPtr string
			}{
				{"clear openedOn", func(a *planning.InvestmentAccount) { a.OpenedOn = "" }, "/account/openedOn"},
				{"move openedOn past receipt", func(a *planning.InvestmentAccount) { a.OpenedOn = "2020-03-16" }, "/account/openedOn"},
				{"change kind from hsa", func(a *planning.InvestmentAccount) { a.Kind = "brokerage" }, "/account/kind"},
			}
			for _, tc := range badUpdates {
				acct := hsaDated.Account
				tc.mutate(&acct)
				_, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
					Account:  acct,
					Revision: hsaDated.Revision,
				})
				if !errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("%s: expected ErrInvalidInput, got %v", tc.name, err)
				}
				if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.wantPtr {
					t.Fatalf("%s: expected pointer %q, got %q (%v)", tc.name, tc.wantPtr, ptr, ok)
				}
			}

			// 5. Partial and full reimbursement validation & edge cases.
			badFields := []struct {
				name    string
				req     planning.SaveHSAReceiptRequest
				wantPtr string
			}{
				{
					name: "invalid id",
					req: planning.SaveHSAReceiptRequest{Receipt: planning.HSAReceipt{
						ID: "BAD_ID", HSAAccountID: "hsa-dated", ServiceDate: "2021-01-01", Provider: "Clinic", Amount: planning.USDFromCents(10000),
					}},
					wantPtr: "/receipt/id",
				},
				{
					name: "zero amount",
					req: planning.SaveHSAReceiptRequest{Receipt: planning.HSAReceipt{
						ID: "rx-zero", HSAAccountID: "hsa-dated", ServiceDate: "2021-01-01", Provider: "Clinic", Amount: planning.USDFromCents(0),
					}},
					wantPtr: "/receipt/amount",
				},
				{
					name: "negative reimbursedAmount",
					req: planning.SaveHSAReceiptRequest{Receipt: planning.HSAReceipt{
						ID: "rx-neg-reimb", HSAAccountID: "hsa-dated", ServiceDate: "2021-01-01", Provider: "Clinic", Amount: planning.USDFromCents(10000), ReimbursedAmount: planning.USDFromCents(-1),
					}},
					wantPtr: "/receipt/reimbursedAmount",
				},
				{
					name: "reimbursedAmount exceeds amount",
					req: planning.SaveHSAReceiptRequest{Receipt: planning.HSAReceipt{
						ID: "rx-over-reimb", HSAAccountID: "hsa-dated", ServiceDate: "2021-01-01", Provider: "Clinic", Amount: planning.USDFromCents(10000), ReimbursedAmount: planning.USDFromCents(10001),
					}},
					wantPtr: "/receipt/reimbursedAmount",
				},
				{
					name: "reimbursedOn without reimbursedAmount",
					req: planning.SaveHSAReceiptRequest{Receipt: planning.HSAReceipt{
						ID: "rx-date-no-reimb", HSAAccountID: "hsa-dated", ServiceDate: "2021-01-01", Provider: "Clinic", Amount: planning.USDFromCents(10000), ReimbursedOn: "2021-01-05",
					}},
					wantPtr: "/receipt/reimbursedOn",
				},
				{
					name: "reimbursedOn precedes serviceDate",
					req: planning.SaveHSAReceiptRequest{Receipt: planning.HSAReceipt{
						ID: "rx-early-reimb", HSAAccountID: "hsa-dated", ServiceDate: "2021-01-10", Provider: "Clinic", Amount: planning.USDFromCents(10000), ReimbursedAmount: planning.USDFromCents(5000), ReimbursedOn: "2021-01-09",
					}},
					wantPtr: "/receipt/reimbursedOn",
				},
				{
					name: "archived true on save",
					req: planning.SaveHSAReceiptRequest{Receipt: planning.HSAReceipt{
						ID: "rx-arch", HSAAccountID: "hsa-dated", ServiceDate: "2021-01-10", Provider: "Clinic", Amount: planning.USDFromCents(10000), Archived: true,
					}},
					wantPtr: "/receipt/archived",
				},
			}
			for _, tc := range badFields {
				_, err := h.SaveHSAReceipt(ctx, tc.req)
				if !errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("%s: expected ErrInvalidInput, got %v", tc.name, err)
				}
				if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.wantPtr {
					t.Fatalf("%s: expected pointer %q, got %q (%v)", tc.name, tc.wantPtr, ptr, ok)
				}
			}

			// 6. Partial reimbursement update (rev 1 -> 2), then full reimbursement (rev 2 -> 3), plus filtering.
			partial, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Revision: rec.Revision,
				Receipt: planning.HSAReceipt{
					ID:               rec.Receipt.ID,
					HSAAccountID:     "hsa-dated",
					ServiceDate:      "2020-03-15",
					Provider:         "First Day Clinic",
					Amount:           planning.USDFromCents(42550),
					ReimbursedAmount: planning.USDFromCents(12550),
					ReimbursedOn:     "2020-04-01",
				},
			})
			if err != nil || partial.Revision != "2" || partial.UnreimbursedAmount.Cents() != 30000 {
				t.Fatalf("partial reimbursement update failed: %+v (%v)", partial, err)
			}
			unreimbList, err := h.ListHSAReceipts(ctx, planning.HSAReceiptFilter{HSAAccountID: "hsa-dated", UnreimbursedOnly: true})
			if err != nil || len(unreimbList) != 1 || unreimbList[0].UnreimbursedAmount.Cents() != 30000 {
				t.Fatalf("expected 1 partially unreimbursed receipt, got %+v (%v)", unreimbList, err)
			}

			full, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Revision: partial.Revision,
				Receipt: planning.HSAReceipt{
					ID:               rec.Receipt.ID,
					HSAAccountID:     "hsa-dated",
					ServiceDate:      "2020-03-15",
					Provider:         "First Day Clinic",
					Amount:           planning.USDFromCents(42550),
					ReimbursedAmount: planning.USDFromCents(42550),
					ReimbursedOn:     "2020-05-01",
				},
			})
			if err != nil || full.Revision != "3" || full.UnreimbursedAmount.Cents() != 0 {
				t.Fatalf("full reimbursement update failed: %+v (%v)", full, err)
			}
			unreimbAfterFull, err := h.ListHSAReceipts(ctx, planning.HSAReceiptFilter{HSAAccountID: "hsa-dated", UnreimbursedOnly: true})
			if err != nil || len(unreimbAfterFull) != 0 {
				t.Fatalf("expected 0 unreimbursed receipts after full reimbursement, got %+v (%v)", unreimbAfterFull, err)
			}
			rawEmpty, err := json.Marshal(unreimbAfterFull)
			if err != nil || string(rawEmpty) != "[]" {
				t.Fatalf("expected empty list to marshal as [], got %s (%v)", rawEmpty, err)
			}
		})
	}
}

func TestCompareHSAStrategyShoeboxSummationAndZeroOverridePrecedence(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openHSAReceiptTestHousehold(t, backend)

			saveTestHSAAccount(t, h, "main-hsa", "hsa", "2020-01-01", 2000000)
			saveTestHSAAccount(t, h, "other-hsa", "hsa", "2020-01-01", 500000)

			// Active partial receipt on main-hsa: $1,500.00 - $250.00 = $1,250.00 unreimbursed.
			if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt: planning.HSAReceipt{
					ID:               "rx-main-partial",
					HSAAccountID:     "main-hsa",
					ServiceDate:      "2021-06-15",
					Provider:         "Dental Studio",
					Amount:           planning.USDFromCents(150000),
					ReimbursedAmount: planning.USDFromCents(25000),
					ReimbursedOn:     "2021-07-01",
				},
			}); err != nil {
				t.Fatal(err)
			}
			// Active full unreimbursed receipt on main-hsa: $500.55.
			if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt: planning.HSAReceipt{
					ID:           "rx-main-open",
					HSAAccountID: "main-hsa",
					ServiceDate:  "2023-02-20",
					Provider:     "Vision Center",
					Amount:       planning.USDFromCents(50055),
				},
			}); err != nil {
				t.Fatal(err)
			}
			// Fully reimbursed active receipt on main-hsa: $300.00 - $300.00 = $0.00.
			if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt: planning.HSAReceipt{
					ID:               "rx-main-reimbursed",
					HSAAccountID:     "main-hsa",
					ServiceDate:      "2022-03-10",
					Provider:         "Pharmacy",
					Amount:           planning.USDFromCents(30000),
					ReimbursedAmount: planning.USDFromCents(30000),
					ReimbursedOn:     "2022-03-20",
				},
			}); err != nil {
				t.Fatal(err)
			}
			// Archived receipt on main-hsa: $800.00 -> must be excluded from summation.
			archRec, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt: planning.HSAReceipt{
					ID:           "rx-main-archived",
					HSAAccountID: "main-hsa",
					ServiceDate:  "2024-01-10",
					Provider:     "Duplicate Invoice",
					Amount:       planning.USDFromCents(80000),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveHSAReceipt(ctx, archRec.Receipt.ID, archRec.Revision); err != nil {
				t.Fatal(err)
			}
			// Active receipt on other-hsa: $900.00 -> must not bleed into main-hsa.
			if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt: planning.HSAReceipt{
					ID:           "rx-other-hsa",
					HSAAccountID: "other-hsa",
					ServiceDate:  "2024-05-01",
					Provider:     "Other Clinic",
					Amount:       planning.USDFromCents(90000),
				},
			}); err != nil {
				t.Fatal(err)
			}

			// Base request using shoebox_then_nonqualified at age 60 + 5y (age 64, 20% penalty cliff)
			// so existingUnreimbursedReceipts directly changes qualified vs. non-qualified terminal tax & penalty.
			makeReq := func(useSaved bool, receipts *planning.USD) planning.HSAStrategyComparisonRequest {
				startYear := 2026
				ownerAge := 60
				zero := planning.USDFromCents(0)
				qme := planning.USDFromCents(200000)
				hsaRet := 0.07
				ordRate := 0.22
				horRate := 0.22
				req := planning.HSAStrategyComparisonRequest{
					StartYear:                      &startYear,
					OwnerAge:                       &ownerAge,
					HorizonYears:                   5,
					ExistingUnreimbursedReceipts:   receipts,
					AnnualEmployerContribution:     &zero,
					AnnualEmployeeContribution:     &zero,
					AnnualQualifiedMedicalExpenses: &qme,
					HSAAnnualReturn:                &hsaRet,
					AlternativeAnnualReturn:        0.07,
					AlternativeAnnualYieldRate:     0.02,
					AlternativeYieldTaxKind:        "qualified_dividend",
					CurrentOrdinaryMarginalRate:    &ordRate,
					LongTermCapitalGainsRate:       0.15,
					HorizonOrdinaryMarginalRate:    &horRate,
					TerminalWithdrawalKind:         "shoebox_then_nonqualified",
				}
				if useSaved {
					req.HSAAccountID = "main-hsa"
				} else {
					bal := planning.USDFromCents(2000000)
					req.OpeningHSABalance = &bal
				}
				return req
			}

			// 1. Omitted existingUnreimbursedReceipts auto-sums unarchived unreimbursed receipts ($1,250.00 + $500.55 = $1,750.55).
			autoRes, err := h.CompareHSAStrategy(ctx, makeReq(true, nil))
			if err != nil || autoRes.Status != "complete" {
				t.Fatalf("auto-sum CompareHSAStrategy failed: %+v (%v)", autoRes, err)
			}
			wantSum := planning.USDFromCents(175055)
			inlineSumRes, err := planning.CompareHSAStrategy(ctx, makeReq(false, &wantSum))
			if err != nil || inlineSumRes.Status != "complete" {
				t.Fatalf("inline $1,750.55 CompareHSAStrategy failed: %+v (%v)", inlineSumRes, err)
			}
			if !reflect.DeepEqual(autoRes, inlineSumRes) {
				t.Fatalf("saved auto-sum result differs from inline $1,750.55:\nsaved:  %+v\ninline: %+v", autoRes, inlineSumRes)
			}
			// Confirm shoebox reflects $1,750.55 + 5*$2,000.00 = $11,750.55.
			if autoRes.InvestAndDefer.UnreimbursedReceipts.Cents() != 1175055 {
				t.Fatalf("expected InvestAndDefer.UnreimbursedReceipts=$11,750.55, got %s", autoRes.InvestAndDefer.UnreimbursedReceipts)
			}

			// 2. Explicit $0.00 override takes precedence over the $1,750.55 saved shoebox ledger.
			zeroOverride := planning.USDFromCents(0)
			overrideZeroRes, err := h.CompareHSAStrategy(ctx, makeReq(true, &zeroOverride))
			if err != nil || overrideZeroRes.Status != "complete" {
				t.Fatalf("$0.00 override CompareHSAStrategy failed: %+v (%v)", overrideZeroRes, err)
			}
			inlineZeroRes, err := planning.CompareHSAStrategy(ctx, makeReq(false, &zeroOverride))
			if err != nil || inlineZeroRes.Status != "complete" {
				t.Fatalf("inline $0.00 CompareHSAStrategy failed: %+v (%v)", inlineZeroRes, err)
			}
			if !reflect.DeepEqual(overrideZeroRes, inlineZeroRes) {
				t.Fatalf("explicit $0.00 override differs from inline $0.00:\noverride: %+v\ninline:   %+v", overrideZeroRes, inlineZeroRes)
			}
			if overrideZeroRes.InvestAndDefer.UnreimbursedReceipts.Cents() != 1000000 {
				t.Fatalf("expected $0.00 override InvestAndDefer.UnreimbursedReceipts=$10,000.00, got %s", overrideZeroRes.InvestAndDefer.UnreimbursedReceipts)
			}
			if overrideZeroRes.InvestAndDefer.HSAQualifiedPortion.Cents() == autoRes.InvestAndDefer.HSAQualifiedPortion.Cents() {
				t.Fatalf("expected $0.00 override to yield different qualified terminal portion than $1,750.55 shoebox")
			}

			// 3. Explicit non-zero override ($333.33) also takes precedence over the saved ledger.
			explicitOverride := planning.USDFromCents(33333)
			overrideNonZeroRes, err := h.CompareHSAStrategy(ctx, makeReq(true, &explicitOverride))
			if err != nil || overrideNonZeroRes.Status != "complete" {
				t.Fatalf("explicit $333.33 override failed: %+v (%v)", overrideNonZeroRes, err)
			}
			inlineExplicitRes, err := planning.CompareHSAStrategy(ctx, makeReq(false, &explicitOverride))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(overrideNonZeroRes, inlineExplicitRes) {
				t.Fatalf("explicit $333.33 override differs from inline:\noverride: %+v\ninline:   %+v", overrideNonZeroRes, inlineExplicitRes)
			}
		})
	}
}
