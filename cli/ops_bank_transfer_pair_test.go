package cli_test

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestBankTransferPairCLIAndGoParity(t *testing.T) {
	// Verify Memory store preview & pair transfer behavior (always runs, including -tags planfi_nosqlite).
	hMem, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer hMem.Close()
	if _, err := hMem.SaveManualPosting(t.Context(), planning.ManualPostingRequest{
		ID: "chk-1", Destination: "checking", Date: "2026-01-10", Payee: "Transfer to Savings", Amount: planning.USDFromCents(-31245),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := hMem.SaveManualPosting(t.Context(), planning.ManualPostingRequest{
		ID: "sav-1", Destination: "savings", Date: "2026-01-12", Payee: "Transfer from Checking", Amount: planning.USDFromCents(31245),
	}); err != nil {
		t.Fatal(err)
	}
	memPreview, err := hMem.PreviewBankTransferMatches(t.Context(), planning.BankTransferMatchPreviewRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if memPreview.MaxDayDelta != 5 || memPreview.UnambiguousCount != 1 || memPreview.AmbiguousCount != 0 || len(memPreview.Candidates) != 1 {
		t.Fatalf("unexpected memory preview: %+v", memPreview)
	}
	memPair, err := hMem.PairBankTransfers(t.Context(), planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID: memPreview.Candidates[0].SuggestedTransferID,
			Debit:      planning.BankTransferPairLegRef{Destination: "checking", FITID: memPreview.Candidates[0].Debit.FITID, Revision: memPreview.Candidates[0].Debit.Revision},
			Credit:     planning.BankTransferPairLegRef{Destination: "savings", FITID: memPreview.Candidates[0].Credit.FITID, Revision: memPreview.Candidates[0].Credit.Revision},
		}},
	})
	if err != nil || memPair.PairedCount != 1 || len(memPair.Transfers) != 1 || memPair.Transfers[0].Transfer.Status != "paired" {
		t.Fatalf("unexpected memory pair result: mem=%+v err=%v", memPair, err)
	}

	t.Run("sqlite_cli_parity", func(t *testing.T) {
		requireSQLite(t)
		cfg := cli.Config{}
		db := filepath.Join(t.TempDir(), "house.sqlite")

		// Seed two opposite-sign postings via CLI ops.
		mustCommand(t, cfg, db, `{"id":"chk-1","destination":"checking","date":"2026-01-10","payee":"Transfer to Savings","amount":{"currency":"USD","amount":"-312.45"}}`, "ops", "save-manual-posting")
		mustCommand(t, cfg, db, `{"id":"sav-1","destination":"savings","date":"2026-01-12","payee":"Transfer from Checking","amount":{"currency":"USD","amount":"312.45"}}`, "ops", "save-manual-posting")

		// Preview via CLI --json.
		previewRaw := mustCommand(t, cfg, db, `{}`, "ops", "preview-bank-transfer-matches")
		var cliPreview planning.BankTransferMatchPreviewResult
		if err := json.Unmarshal(previewRaw, &cliPreview); err != nil {
			t.Fatal(err)
		}
		if cliPreview.MaxDayDelta != 5 || cliPreview.UnambiguousCount != 1 || cliPreview.AmbiguousCount != 0 || len(cliPreview.Candidates) != 1 {
			t.Fatalf("unexpected CLI preview: %+v", cliPreview)
		}

		// Verify exact parity with Go API on the same SQLite store.
		hSQL, err := planning.Open(t.Context(), db)
		if err != nil {
			t.Fatal(err)
		}
		defer hSQL.Close()
		goPreview, err := hSQL.PreviewBankTransferMatches(t.Context(), planning.BankTransferMatchPreviewRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(cliPreview, goPreview) {
			t.Fatalf("CLI/Go preview mismatch:\ncli: %+v\ngo:  %+v", cliPreview, goPreview)
		}

		// Pair via CLI --json.
		cand := cliPreview.Candidates[0]
		pairReq := planning.PairBankTransfersRequest{
			Pairs: []planning.BankTransferPairInstruction{{
				TransferID:  cand.SuggestedTransferID,
				CardPayment: cand.CardPayment,
				Debit:       planning.BankTransferPairLegRef{Destination: cand.Debit.Destination, FITID: cand.Debit.FITID, Revision: cand.Debit.Revision},
				Credit:      planning.BankTransferPairLegRef{Destination: cand.Credit.Destination, FITID: cand.Credit.FITID, Revision: cand.Credit.Revision},
			}},
		}
		pairReqBytes, err := json.Marshal(pairReq)
		if err != nil {
			t.Fatal(err)
		}
		pairRaw := mustCommand(t, cfg, db, string(pairReqBytes), "ops", "pair-bank-transfers")
		var cliPair planning.PairBankTransfersResult
		if err := json.Unmarshal(pairRaw, &cliPair); err != nil {
			t.Fatal(err)
		}
		if cliPair.PairedCount != 1 || len(cliPair.Transfers) != 1 || cliPair.Transfers[0].Transfer.Status != "paired" {
			t.Fatalf("unexpected CLI pair result: %+v", cliPair)
		}

		if memPreview.Candidates[0].SuggestedTransferID != cand.SuggestedTransferID || memPreview.Candidates[0].Amount != cand.Amount || memPreview.Candidates[0].DayDelta != cand.DayDelta {
			t.Fatalf("memory preview mismatch: %+v vs %+v", memPreview, cliPreview)
		}
		if !reflect.DeepEqual(memPair.Transfers[0].Transfer, cliPair.Transfers[0].Transfer) {
			t.Fatalf("memory/CLI paired transfer mismatch: mem=%+v cli=%+v", memPair, cliPair)
		}

		// Verify stale revision returns revision_conflict via CLI --json.
		r, err := command(t, cfg, db, string(pairReqBytes), "ops", "pair-bank-transfers")
		if err == nil || r.Error == nil || r.Error.Code != "revision_conflict" {
			t.Fatalf("expected revision_conflict on stale CLI pair, got r=%+v err=%v", r, err)
		}
	})
}
