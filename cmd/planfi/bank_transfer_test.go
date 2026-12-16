package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func bankTransferFixture(t *testing.T, side string) planning.BankStatementRequest {
	t.Helper()
	data, err := os.ReadFile("../../examples/owned-transfer-" + side + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var q planning.BankStatementRequest
	if err = json.Unmarshal(data, &q); err != nil {
		t.Fatal(err)
	}
	return q
}

func TestOwnedTransferCashAcrossStores(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres", "memory"} {
		for _, first := range []string{"checking", "savings"} {
			t.Run(backend+"/"+first, func(t *testing.T) {
				ctx := t.Context()
				var h *planning.Household
				var err error
				switch backend {
				case "sqlite":
					h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "house.sqlite"))
				case "postgres":
					h, err = planning.Open(ctx, disposablePostgres(t))
				case "memory":
					h, err = planning.WithStore(memory.New())
				}
				if err != nil {
					t.Fatal(err)
				}
				defer h.Close()
				if _, err = h.SetOpeningCash(ctx, "2024-02-01", planning.USDFromCents(125000), ""); err != nil {
					t.Fatal(err)
				}
				created, err := h.CreateScenario(ctx, "plan", testPlan())
				if err != nil {
					t.Fatal(err)
				}
				if _, err = h.UseBudgetCash(ctx, planning.BudgetCashRequest{Action: planning.LinkBudgetCash, Scenario: "plan", Month: "2024-02", Revision: created.Revision}); err != nil {
					t.Fatal(err)
				}
				check := func() {
					t.Helper()
					month, err := h.MonthlyBudget(ctx, "2024-02")
					if err != nil {
						t.Fatal(err)
					}
					if closing, ok := month.Closing.Value(); !ok || closing.Cents() != 125000 || month.Income.Cents() != 0 || month.Expenses.Cents() != 0 || month.Transfers.Cents() != 0 {
						t.Fatal(month)
					}
					rows, err := h.Forecast(ctx, "plan", 1)
					if err != nil || rows[0].Cash.Cents() != 125000 {
						t.Fatal(rows, err)
					}
				}
				other := "savings"
				if first == other {
					other = "checking"
				}
				for i, side := range []string{first, other} {
					q := bankTransferFixture(t, side)
					preview, err := h.PreviewBankStatement(ctx, q)
					if err != nil || !preview.Ready {
						t.Fatal(preview, err)
					}
					want := []string{"transfer-pending", "transfer-paired"}[i]
					if preview.Rows[0].Status != want {
						t.Fatal(preview)
					}
					result, err := h.ImportBankStatement(ctx, q)
					if err != nil || !reflect.DeepEqual(result, preview) {
						t.Fatal(result, err)
					}
					check()
					repeat, err := h.ImportBankStatement(ctx, q)
					if err != nil || repeat.Rows[0].Status != "duplicate" {
						t.Fatal(repeat, err)
					}
					transfers, err := h.BankTransfers(ctx)
					if err != nil || len(transfers) != 1 {
						t.Fatal(transfers, err)
					}
					tr := transfers[0]
					if tr.From != "checking" || tr.To != "savings" || tr.Status != strings.TrimPrefix(want, "transfer-") {
						t.Fatal(tr)
					}
					if i == 0 && (side == "checking" && tr.Credit != nil || side == "savings" && tr.Debit != nil) {
						t.Fatal(tr)
					}
					if i == 1 && (tr.Debit.Change.Cents() != -30000 || tr.Credit.Change.Cents() != 30000 || tr.Debit.StatementClose.Amount.Cents() != 70000 || tr.Credit.StatementClose.Amount.Cents() != 55000) {
						t.Fatal(tr)
					}
				}
				cal, err := h.CashCalendar(ctx, planning.CashCalendarPeriod{Month: "2024-02"})
				if err != nil {
					t.Fatal(err)
				}
				for _, day := range []int{5, 7} {
					d := cal.Days[day]
					want := int64(-30000)
					if day == 7 {
						want = 30000
					}
					if len(d.Postings) != 1 || d.Postings[0].Kind != "owned-transfer" || d.Postings[0].Amount.Cents() != want || d.NetChange.Cents() != 0 {
						t.Fatal(d)
					}
				}
			})
		}
	}
}

func TestOwnedTransferResolutionAndRollback(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	checking := bankTransferFixture(t, "checking")
	savings := bankTransferFixture(t, "savings")
	reject := func(q planning.BankStatementRequest) {
		t.Helper()
		report, err := h.PreviewBankStatement(ctx, q)
		if err != nil || report.Ready || report.Rows[len(report.Rows)-1].Reason == "" {
			t.Fatal(report, err)
		}
		if _, err = h.ImportBankStatement(ctx, q); err == nil {
			t.Fatal("unresolved transfer committed")
		}
	}
	for _, selection := range []planning.BankTransferSelection{{ID: "padded ", Counterparty: "savings"}, {ID: "x", Counterparty: "checking "}, {ID: "x", Counterparty: "Checking"}} {
		bad := checking
		bad.Transfers = map[string]planning.BankTransferSelection{"CHK-17": selection}
		reject(bad)
	}
	unmapped := checking
	unmapped.Transfers = nil
	reject(unmapped)
	collision := checking
	collision.Matches = map[string]string{"CHK-17": "separate"}
	reject(collision)
	// An explicitly confirmed transfer can arrive labeled as an ordinary
	// signed debit or credit by the bank.
	checking.Statement = strings.Replace(checking.Statement, "<TRNTYPE>XFER", "<TRNTYPE>DEBIT", 1)
	if _, err = h.ImportBankStatement(ctx, checking); err != nil {
		t.Fatal(err)
	}
	savings.Statement = strings.Replace(savings.Statement, "<TRNTYPE>XFER", "<TRNTYPE>CREDIT", 1)
	wrong := savings
	wrong.Transfers = map[string]planning.BankTransferSelection{"SVG-33": {ID: "february-savings", Counterparty: "another-account"}}
	reject(wrong)
	wrong = savings
	wrong.Statement = strings.Replace(wrong.Statement, "<TRNAMT>300.00", "<TRNAMT>300.01", 1)
	ordinary := "<STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20240208<TRNAMT>1.23<FITID>ADDITIONAL<NAME>Bonus</STMTTRN>"
	wrong.Statement = strings.Replace(wrong.Statement, "<STMTTRN>", ordinary+"<STMTTRN>", 1)
	reject(wrong)
	month, err := h.MonthlyBudget(ctx, "2024-02")
	if err != nil || month.Income.Cents() != 0 {
		t.Fatal(month, err)
	}
	tr, err := h.BankTransfers(ctx)
	if err != nil || len(tr) != 1 || tr[0].Credit != nil {
		t.Fatal(tr, err)
	}
	overlap := savings
	overlap.Statement = strings.Replace(savings.Statement, "<STMTTRN>", ordinary+"<STMTTRN>", 1)
	got, err := h.ImportBankStatement(ctx, overlap)
	if err != nil || got.Rows[0].Status != "new" || got.Rows[1].Status != "transfer-paired" {
		t.Fatal(got, err)
	}
	got, err = h.ImportBankStatement(ctx, savings)
	if err != nil || got.Rows[0].Status != "duplicate" {
		t.Fatal(got, err)
	}
	wrong = savings
	wrong.Statement = strings.ReplaceAll(savings.Statement, "SVG-33", "SECOND")
	wrong.Transfers = map[string]planning.BankTransferSelection{"SECOND": {ID: "february-savings", Counterparty: "checking"}}
	reject(wrong)
	wrong = savings
	wrong.Transfers = map[string]planning.BankTransferSelection{"SVG-33": {ID: "other-id", Counterparty: "checking"}}
	reject(wrong)
	month, err = h.MonthlyBudget(ctx, "2024-02")
	if err != nil || month.Income.Cents() != 123 || month.Expenses.Cents() != 0 {
		t.Fatal(month, err)
	}
}

func TestPendingTransferNeedsOrdinaryCashDecision(t *testing.T) {
	ctx := t.Context()
	for _, separate := range []bool{false, true} {
		h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "house.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		for i, id := range []string{"first", "second"} {
			q := bankTransferFixture(t, "checking")
			fit := []string{"A", "B"}[i]
			q.Statement = strings.ReplaceAll(q.Statement, "CHK-17", fit)
			q.Transfers = map[string]planning.BankTransferSelection{fit: {ID: id, Counterparty: "savings"}}
			if _, err = h.ImportBankStatement(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		in := bankTransferFixture(t, "savings")
		in.Statement = strings.Replace(in.Statement, "<TRNTYPE>XFER", "<TRNTYPE>CREDIT", 1)
		in.Transfers = nil
		preview, err := h.PreviewBankStatement(ctx, in)
		if err != nil || preview.Ready || !reflect.DeepEqual(preview.Rows[0].TransferCandidates, []string{"first", "second"}) {
			t.Fatal(preview, err)
		}
		if _, err = h.ImportBankStatement(ctx, in); err == nil {
			t.Fatal("possible transfer counted as income")
		}
		if separate {
			in.Matches = map[string]string{"SVG-33": "separate"}
		} else {
			in.Transfers = map[string]planning.BankTransferSelection{"SVG-33": {ID: "second", Counterparty: "checking"}}
		}
		if _, err = h.ImportBankStatement(ctx, in); err != nil {
			t.Fatal(err)
		}
		month, err := h.MonthlyBudget(ctx, "2024-02")
		if err != nil || separate && month.Income.Cents() != 30000 || !separate && month.Income.Cents() != 0 {
			t.Fatal(month, err)
		}
		h.Close()
	}
}
func TestReclassifyEarlierOrdinaryBankPostingAsTransfer(t *testing.T) {
	ctx := t.Context()
	h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "house.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	q := bankTransferFixture(t, "savings")
	q.Statement = strings.Replace(q.Statement, "<TRNTYPE>XFER", "<TRNTYPE>CREDIT", 1)
	election := q.Transfers
	q.Transfers = nil
	if _, err = h.ImportBankStatement(ctx, q); err != nil {
		t.Fatal(err)
	}
	m, err := h.MonthlyBudget(ctx, "2024-02")
	if err != nil || m.Income.Cents() != 30000 {
		t.Fatal(m, err)
	}
	if _, err = h.ImportBankStatement(ctx, bankTransferFixture(t, "checking")); err != nil {
		t.Fatal(err)
	}
	q.Transfers = election
	preview, err := h.PreviewBankStatement(ctx, q)
	if err != nil || !preview.Ready || !preview.Rows[0].Reclassified || preview.Rows[0].Status != "transfer-paired" {
		t.Fatal(preview, err)
	}
	imported, err := h.ImportBankStatement(ctx, q)
	if err != nil || !reflect.DeepEqual(preview, imported) {
		t.Fatal(imported, err)
	}
	imported, err = h.ImportBankStatement(ctx, q)
	if err != nil || imported.Rows[0].Reclassified || imported.Rows[0].Status != "duplicate" {
		t.Fatal(imported, err)
	}
	m, err = h.MonthlyBudget(ctx, "2024-02")
	if err != nil || m.Income.Cents() != 0 || m.Expenses.Cents() != 0 {
		t.Fatal(m, err)
	}
}

func TestConcurrentTransferLegImport(t *testing.T) {
	ctx := t.Context()
	h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "house.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	checking, savings := bankTransferFixture(t, "checking"), bankTransferFixture(t, "savings")
	if _, err = h.ImportBankStatement(ctx, checking); err != nil {
		t.Fatal(err)
	}
	type observation struct {
		status string
		err    error
	}
	start := make(chan struct{})
	done := make(chan observation, 2)
	for range 2 {
		go func() {
			<-start
			result, err := h.ImportBankStatement(ctx, savings)
			if err != nil {
				done <- observation{err: err}
				return
			}
			done <- observation{status: result.Rows[0].Status}
		}()
	}
	close(start)
	first, second := <-done, <-done
	if first.err != nil || second.err != nil || !(first.status == "transfer-paired" && second.status == "duplicate" || first.status == "duplicate" && second.status == "transfer-paired") {
		t.Fatal(first, second)
	}
	transfers, err := h.BankTransfers(ctx)
	if err != nil || len(transfers) != 1 || transfers[0].Credit.Change.Cents() != 30000 {
		t.Fatal(transfers, err)
	}
}

func TestBankTransferPairingAcrossStores(t *testing.T) {
	var baselineTransfer *planning.BankTransfer
	var baselineSuggestedID string
	for _, backend := range []string{"sqlite", "postgres", "memory"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var (
				h      *planning.Household
				target string
				err    error
			)
			switch backend {
			case "sqlite":
				target = filepath.Join(t.TempDir(), "house.sqlite")
				h, err = planning.Open(ctx, target)
			case "postgres":
				target = disposablePostgres(t)
				h, err = planning.Open(ctx, target)
			case "memory":
				h, err = planning.WithStore(memory.New())
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          "chk-pair-1",
				Destination: "checking",
				Date:        "2026-01-10",
				Payee:       "Transfer to Savings",
				Amount:      planning.USDFromCents(-31245),
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          "sav-pair-1",
				Destination: "savings",
				Date:        "2026-01-12",
				Payee:       "Transfer from Checking",
				Amount:      planning.USDFromCents(31245),
			}); err != nil {
				t.Fatal(err)
			}

			preview, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if preview.MaxDayDelta != 5 || preview.UnambiguousCount != 1 || preview.AmbiguousCount != 0 || len(preview.Candidates) != 1 {
				t.Fatalf("%s: unexpected preview: %+v", backend, preview)
			}
			cand := preview.Candidates[0]
			if cand.MatchKind != "unmatched-pair" || cand.Status != "unambiguous" || cand.DayDelta != 2 || cand.Amount.Cents() != 31245 {
				t.Fatalf("%s: unexpected candidate: %+v", backend, cand)
			}

			// Verify CLI --json preview parity on file/network stores (SQLite and PostgreSQL).
			if target != "" {
				c := isolatedCLI(t)
				t.Setenv("PLANFI_DB", target)
				cliPreviewRaw := operationResult(t, c, `{}`, "ops", "preview-bank-transfer-matches")
				var cliPreview planning.BankTransferMatchPreviewResult
				if err := json.Unmarshal(cliPreviewRaw, &cliPreview); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(cliPreview, preview) {
					t.Fatalf("%s: CLI/Go preview mismatch:\ncli: %+v\ngo:  %+v", backend, cliPreview, preview)
				}
			}

			pairReq := planning.PairBankTransfersRequest{
				Pairs: []planning.BankTransferPairInstruction{{
					TransferID: cand.SuggestedTransferID,
					Debit:      planning.BankTransferPairLegRef{Destination: cand.Debit.Destination, FITID: cand.Debit.FITID, Revision: cand.Debit.Revision},
					Credit:     planning.BankTransferPairLegRef{Destination: cand.Credit.Destination, FITID: cand.Credit.FITID, Revision: cand.Credit.Revision},
				}},
			}
			var paired planning.PairBankTransfersResult
			if target != "" {
				c := isolatedCLI(t)
				t.Setenv("PLANFI_DB", target)
				reqBytes, err := json.Marshal(pairReq)
				if err != nil {
					t.Fatal(err)
				}
				cliPairRaw := operationResult(t, c, string(reqBytes), "ops", "pair-bank-transfers")
				if err := json.Unmarshal(cliPairRaw, &paired); err != nil {
					t.Fatal(err)
				}
			} else {
				paired, err = h.PairBankTransfers(ctx, pairReq)
				if err != nil {
					t.Fatal(err)
				}
			}
			if paired.PairedCount != 1 || len(paired.Transfers) != 1 || paired.Transfers[0].Transfer.Status != "paired" {
				t.Fatalf("%s: unexpected pair result: %+v", backend, paired)
			}

			// Stale revisions must fail with ErrRevisionConflict.
			if _, err := h.PairBankTransfers(ctx, pairReq); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("%s: expected ErrRevisionConflict on stale pair, got %v", backend, err)
			}

			// Subsequent preview is empty and BankTransfers matches paired transfer.
			afterPreview, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
			if err != nil || len(afterPreview.Candidates) != 0 {
				t.Fatalf("%s: expected 0 candidates after pair, got %+v err=%v", backend, afterPreview, err)
			}
			transfers, err := h.BankTransfers(ctx)
			if err != nil || len(transfers) != 1 || !reflect.DeepEqual(transfers[0], paired.Transfers[0].Transfer) {
				t.Fatalf("%s: BankTransfers mismatch: got=%+v want=%+v err=%v", backend, transfers, paired.Transfers[0].Transfer, err)
			}

			if baselineTransfer == nil {
				cp := transfers[0]
				baselineTransfer = &cp
				baselineSuggestedID = cand.SuggestedTransferID
			} else {
				if cand.SuggestedTransferID != baselineSuggestedID || !reflect.DeepEqual(transfers[0], *baselineTransfer) {
					t.Fatalf("%s: cross-store parity mismatch:\ngot:  id=%s tr=%+v\nwant: id=%s tr=%+v", backend, cand.SuggestedTransferID, transfers[0], baselineSuggestedID, *baselineTransfer)
				}
			}
		})
	}
}
