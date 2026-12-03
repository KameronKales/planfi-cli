package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func reviewedCSV(s string) planning.BankStatementRequest {
	return planning.BankStatementRequest{BankID: "110", AccountID: "0001", Destination: "checking", Statement: "Date,Payee,Amount\n" + s,
		CSVMapping: &planning.BankCSVMapping{Currency: "USD", DateFormat: "YYYY-MM-DD", DateColumn: "Date", PayeeColumn: "Payee", AmountColumn: "Amount", ReferencePolicy: "review_missing"}}
}

func reviewChoice(row planning.BankStatementRow, action, id string) planning.CSVReferenceChoice {
	return planning.CSVReferenceChoice{Action: action, FITID: id, CandidateVersion: row.ReferenceReview.CandidateVersion}
}

func applyReferences(q planning.BankStatementRequest, rows []planning.BankStatementRow, pairs ...string) planning.BankStatementRequest {
	q.CSVReferences = map[string]planning.CSVReferenceChoice{}
	for i := 0; i < len(pairs); i += 2 {
		row := rows[i/2]
		q.CSVReferences[row.ReferenceReview.RowToken] = reviewChoice(row, pairs[i], pairs[i+1])
	}
	return q
}

func TestReviewedCSVAcrossStores(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "book.sqlite"))
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			if _, err = h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(100000), ""); err != nil {
				t.Fatal(err)
			}
			cash := func(want string) {
				t.Helper()
				m, e := h.MonthlyBudget(ctx, "2026-01")
				if e != nil {
					t.Fatal(e)
				}
				got, ok := m.Closing.Value()
				if !ok || got.String() != want {
					t.Fatal("cash", got, want)
				}
			}
			preview := func(q planning.BankStatementRequest) []planning.BankStatementRow {
				t.Helper()
				r, e := h.PreviewBankStatement(ctx, q)
				if e != nil || r.Ready {
					t.Fatal(r, e)
				}
				return r.Rows
			}
			reject := func(q planning.BankStatementRequest) {
				t.Helper()
				if r, e := h.ImportBankStatement(ctx, q); e == nil {
					t.Fatalf("unexpected success %+v", r)
				}
			}
			apply := func(q planning.BankStatementRequest, want ...string) {
				t.Helper()
				r, e := h.ImportBankStatement(ctx, q)
				if e != nil || len(r.Rows) != len(want) {
					t.Fatal(r, e)
				}
				for i, w := range want {
					if r.Rows[i].Status != w {
						t.Fatal(r.Rows, w)
					}
				}
			}
			const item = "2026-01-05,Market,-10.00\n"
			original := reviewedCSV(item + item)
			rows := preview(original)
			if rows[0].ReferenceReview.RowToken == rows[1].ReferenceReview.RowToken || rows[1].CSVLine != 3 {
				t.Fatal(rows)
			}
			before := reviewedCSV(item + "2026-01-06,Refund,4.00\n")
			stale := applyReferences(before, preview(before), "new", "C", "new", "R")
			reject(original)
			reject(applyReferences(original, rows, "new", "A"))
			reject(applyReferences(original, rows, "new", "A", "new", "A"))
			reject(applyReferences(original, rows, "new", "A", "match", "MISSING"))
			q := applyReferences(original, rows, "new", "A", "new", "B")
			altered := q
			altered.Statement += "\n"
			reject(altered)
			altered = q
			altered.AccountID = "other"
			reject(altered)
			altered = q
			altered.CSVSourceID = "another file"
			reject(altered)
			cash("1000.00")
			apply(q, "new", "new")
			cash("980.00")
			reject(stale)
			cash("980.00")
			apply(original, "duplicate", "duplicate")
			rows = preview(before)
			if !slices.Equal(rows[0].ReferenceReview.CandidateFITIDs, []string{"A", "B"}) {
				t.Fatal(rows)
			}
			apply(applyReferences(before, rows, "match", "B", "new", "R"), "duplicate", "new")
			cash("984.00")
			apply(before, "duplicate", "duplicate")
			reordered := reviewedCSV("2026-01-06,Refund,4.00\n" + item)
			rows = preview(reordered)
			apply(applyReferences(reordered, rows, "match", "R", "match", "B"), "duplicate", "duplicate")
			cash("984.00")
			distinct := reviewedCSV(item)
			distinct.CSVSourceID = "receipt-3"
			rows = preview(distinct)
			apply(applyReferences(distinct, rows, "new", "C"), "new")
			distinct.CSVSourceID = "receipt-4"
			rows = preview(distinct)
			apply(applyReferences(distinct, rows, "new", "D"), "new")
			cash("964.00")
			// Independent, concurrent reviewers saw the same candidates before either committed.
			left, right := distinct, distinct
			left.CSVSourceID, right.CSVSourceID = "left", "right"
			left = applyReferences(left, preview(left), "new", "E")
			right = applyReferences(right, preview(right), "new", "F")
			results := make(chan error, 2)
			for _, q := range []planning.BankStatementRequest{left, right} {
				go func() { _, e := h.ImportBankStatement(ctx, q); results <- e }()
			}
			if (<-results == nil) == (<-results == nil) {
				t.Fatal("expected exactly one stale approval")
			}
			cash("954.00")
		})
	}
}

func identifiedOFX(id, amount, extra string) planning.BankStatementRequest {
	q := reviewedCSV("")
	q.CSVMapping = nil
	q.Statement = fmt.Sprintf("<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>110</BANKID><ACCTID>0001</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20260105</DTPOSTED><TRNAMT>%s</TRNAMT><FITID>%s</FITID>%s<NAME>Market</NAME></STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>", amount, id, extra)
	return q
}

func TestIssuerReferencesAndCorrections(t *testing.T) {
	for _, decision := range []string{"match", "new", "corroborate", "collision-new"} {
		t.Run(decision, func(t *testing.T) {
			ctx := t.Context()
			h, err := planning.WithStore(memory.New())
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			_, err = h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(100000), "")
			if err != nil {
				t.Fatal(err)
			}
			preview := func(q planning.BankStatementRequest) planning.BankStatementResult {
				t.Helper()
				r, e := h.PreviewBankStatement(ctx, q)
				if e != nil {
					t.Fatal(e)
				}
				return r
			}
			apply := func(q planning.BankStatementRequest, want string) {
				t.Helper()
				r, e := h.ImportBankStatement(ctx, q)
				if e != nil || r.Rows[0].Status != want {
					t.Fatal(r, e, want)
				}
			}
			cash := func(want string) {
				t.Helper()
				m, e := h.MonthlyBudget(ctx, "2026-01")
				if e != nil {
					t.Fatal(e)
				}
				v, _ := m.Closing.Value()
				if v.String() != want {
					t.Fatal(v, want)
				}
			}
			local := reviewedCSV("2026-01-05,Market,-10.00\n")
			id := "LOCAL"
			if decision == "corroborate" || decision == "collision-new" {
				id = "BANK-1"
			}
			apply(applyReferences(local, preview(local).Rows, "new", id), "new")
			issuer := identifiedOFX("BANK-1", "-10.00", "")
			if id == "BANK-1" {
				early := identifiedOFX("EARLY", "-10.00", "<CORRECTFITID>BANK-1</CORRECTFITID><CORRECTACTION>DELETE</CORRECTACTION>")
				if _, e := h.PreviewBankStatement(ctx, early); e == nil || !strings.Contains(e.Error(), "original issuer transaction") {
					t.Fatal(e)
				}
				cash("990.00")
			}
			if decision == "corroborate" {
				first := preview(issuer)
				if first.Ready || !first.Rows[0].ReferenceReview.RequiresNewFITID {
					t.Fatal(first)
				}
				apply(applyReferences(issuer, first.Rows, "match", "BANK-1"), "duplicate")
				apply(issuer, "duplicate")
				apply(identifiedOFX("BANK-2", "-10.00", ""), "new")
				cash("980.00")
				return
			}
			issuer.Matches = map[string]string{"BANK-1": "separate"}
			first := preview(issuer)
			if first.Ready || first.Rows[0].FITID != "BANK-1" || !slices.Equal(first.Rows[0].ReferenceReview.CandidateFITIDs, []string{id}) {
				t.Fatal(first)
			}
			if _, err = h.ImportBankStatement(ctx, issuer); err == nil {
				t.Fatal("silently imported a possible duplicate")
			}
			chosen := "LOCAL"
			status := "duplicate"
			if decision == "new" {
				chosen = "BANK-1"
				status = "new"
			}
			action := decision
			if decision == "collision-new" {
				action, chosen, status = "new", "SECOND", "new"
				if !first.Rows[0].ReferenceReview.RequiresNewFITID {
					t.Fatal(first)
				}
				changed := identifiedOFX("BANK-1", "-10.01", "")
				v := preview(changed)
				if v.Ready || len(v.Rows[0].ReferenceReview.CandidateFITIDs) != 0 {
					t.Fatal(v)
				}
				if _, err = h.ImportBankStatement(ctx, applyReferences(changed, v.Rows, "match", "BANK-1")); err == nil {
					t.Fatal("matched different amount")
				}
			}
			apply(applyReferences(issuer, first.Rows, action, chosen), status)
			apply(issuer, "duplicate")
			identifiedCSV := reviewedCSV("2026-01-05,Market,-10.00,BANK-1\n")
			identifiedCSV.CSVMapping.ReferencePolicy = ""
			identifiedCSV.CSVMapping.ReferenceColumn = "ID"
			identifiedCSV.Statement = strings.Replace(identifiedCSV.Statement, "Amount\n", "Amount,ID\n", 1)
			apply(identifiedCSV, "duplicate")
			stale := local
			stale.CSVSourceID = "recent overlap"
			stale = applyReferences(stale, preview(stale).Rows, "match", chosen)
			correction := identifiedOFX("FIX", "-10.00", "<CORRECTFITID>BANK-1</CORRECTFITID><CORRECTACTION>DELETE</CORRECTACTION>")
			report := preview(correction)
			if report.Ready || report.Rows[0].Correction.OriginalFITID != chosen {
				t.Fatal(report)
			}
			correction.ConfirmCorrections = map[string]string{"FIX": report.Rows[0].Correction.ConfirmationToken}
			apply(correction, "correction-confirmed")
			apply(correction, "duplicate")
			if _, err = h.ImportBankStatement(ctx, stale); err == nil {
				t.Fatal("stale pre-correction match accepted")
			}
			apply(issuer, "duplicate")
			apply(identifiedCSV, "duplicate")
			apply(local, "duplicate")
			history, err := h.BankCorrectionHistory(ctx, planning.BankCorrectionHistoryRequest{Destination: "checking", FITID: "BANK-1"})
			if err != nil || len(history) != 1 || history[0].OriginalFITID != chosen {
				t.Fatal(history, err)
			}
			if decision == "match" {
				cash("1000.00")
			} else {
				cash("990.00")
			}
			stale.CSVReferences = nil
			if slices.Contains(preview(stale).Rows[0].ReferenceReview.CandidateFITIDs, chosen) {
				t.Fatal("deleted match offered")
			}
		})
	}
}

func TestConfirmedXFERWithCSVReferences(t *testing.T) {
	for _, account := range []string{"card", "checking"} {
		for _, reviewed := range []bool{true, false} {
			for _, csvFirst := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/reviewed=%v/csvFirst=%v", account, reviewed, csvFirst), func(t *testing.T) {
					ctx := t.Context()
					h, err := planning.WithStore(memory.New())
					if err != nil {
						t.Fatal(err)
					}
					defer h.Close()
					card := bankFixture[cardRegisterFixture](t, "card-register")
					id, name, value := "PAY1", "Checking payment", "80.00"
					ofx := card.Card
					if account == "checking" {
						ofx = card.Checking
						id, name, value = "CP1", "Visa payment", "-80.00"
					}
					start := strings.Index(ofx.Statement, "<STMTTRN>")
					stop := strings.LastIndex(ofx.Statement, "</STMTTRN>") + len("</STMTTRN>")
					ofx.Statement = ofx.Statement[:start] + fmt.Sprintf("<STMTTRN><TRNTYPE>XFER<DTPOSTED>20240120<TRNAMT>%s<FITID>%s<NAME>%s</STMTTRN>", value, id, name) + ofx.Statement[stop:]
					ofx.Allocations = nil
					csv := ofx
					m := planning.BankCSVMapping{Currency: "USD", DateFormat: "YYYY-MM-DD", DateColumn: "Date", PayeeColumn: "Payee", AmountColumn: "Amount", ReferenceColumn: "ID"}
					if account == "card" {
						m.AccountType = "credit-card"
					}
					csv.CSVMapping = &m
					csv.Statement = "Date,Payee,Amount,ID\n2024-01-20," + name + "," + value + ","
					if reviewed {
						m.ReferencePolicy = "review_missing"
					} else {
						csv.Statement += id
					}
					apply := func(q planning.BankStatementRequest, want string) {
						t.Helper()
						r, e := h.ImportBankStatement(ctx, q)
						if e != nil || r.Rows[0].Status != want {
							t.Fatal(r, e)
						}
					}
					if !csvFirst {
						apply(ofx, "transfer-pending")
					}
					if reviewed {
						// Unresolved rows have no reference at which to attach a transfer yet.
						view := csv
						view.Transfers = nil
						r, e := h.PreviewBankStatement(ctx, view)
						if e != nil || r.Ready {
							t.Fatal(r, e)
						}
						action := "match"
						if csvFirst {
							action = "new"
						}
						csv = applyReferences(csv, r.Rows, action, id)
					}
					first, second := csv, ofx
					if !csvFirst {
						first, second = ofx, csv
					} else {
						apply(first, "transfer-pending")
					}
					if csvFirst && reviewed {
						r, e := h.PreviewBankStatement(ctx, second)
						if e != nil || r.Ready {
							t.Fatal(r, e)
						}
						second = applyReferences(second, r.Rows, "match", id)
					}
					bare := second
					bare.Transfers = nil
					if r, e := h.PreviewBankStatement(ctx, bare); e == nil && r.Ready {
						t.Fatal("bare XFER duplicate accepted", r)
					}
					bad := second
					bad.Transfers = map[string]planning.BankTransferSelection{id: {ID: "other", Counterparty: "wrong", CardPayment: true}}
					if r, e := h.PreviewBankStatement(ctx, bad); e == nil && r.Ready {
						t.Fatal("changed XFER accepted", r)
					}
					apply(second, "duplicate")
				})
			}
		}
	}
}
