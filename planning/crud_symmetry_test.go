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
			if _, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
				Account:   "old-broker",
				Revision:  archivedAcct.Revision,
				Statement: "Date,Type,Ref,Amount\n2026-01-20,INTEREST,int-csv-1,5.00\n",
				CSVMapping: &planning.BrokerageCSVMapping{
					Currency:        "USD",
					DateFormat:      "YYYY-MM-DD",
					DateColumn:      "Date",
					ActionColumn:    "Type",
					ReferenceColumn: "Ref",
					AmountColumn:    "Amount",
				},
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput importing brokerage statement to archived account, got %v", err)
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

			// Archived loan cannot be saved/unarchived (stale revision checked first), double-archived, paid, reassigned away from, or disbursed.
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID: "zeta-loan", Date: "2026-01-01", Principal: planning.USDFromCents(1000000), OpeningEscrow: &openingEscrow, Revision: loan.Revision,
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale SaveLenderLoan for archived loan, got %v", err)
			}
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

			// 5. OFX bank corrections (DELETE and REPLACE with loanCorrections) cannot mutate payments on an archived loan.
			ofxInit := `OFXHEADER:100
DATA:OFXSGML
VERSION:102
SECURITY:NONE
ENCODING:USASCII
CHARSET:1252
COMPRESSION:NONE
OLDFILEUID:NONE
NEWFILEUID:NONE
<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>111000025<ACCTID>5551<ACCTTYPE>CHECKING</BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20260112<TRNAMT>-300.00<FITID>OFXLOAN1<NAME>Mortgage Servicer</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>`
			if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
				BankID: "111000025", AccountID: "5551", Destination: "ofx-checking", Statement: ofxInit,
			}); err != nil {
				t.Fatal(err)
			}
			ofxLoan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID: "ofx-loan", Date: "2026-01-01", Principal: planning.USDFromCents(500000),
			})
			if err != nil {
				t.Fatal(err)
			}
			spending, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
			if err != nil {
				t.Fatal(err)
			}
			var ofxRev planning.Revision
			for _, p := range spending.Postings {
				if p.Destination == "ofx-checking" && p.FITID == "OFXLOAN1" {
					ofxRev = p.Revision
					break
				}
			}
			if ofxRev == "" {
				t.Fatal("missing imported OFXLOAN1 posting")
			}
			linkedOfx, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				LoanID: "ofx-loan", Destination: "ofx-checking", FITID: "OFXLOAN1", Revision: ofxRev,
				Principal: planning.USDFromCents(25000), Interest: planning.USDFromCents(5000),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveLenderLoan(ctx, "ofx-loan", ofxLoan.Revision); err != nil {
				t.Fatal(err)
			}

			ofxDelete := `OFXHEADER:100
DATA:OFXSGML
VERSION:102
SECURITY:NONE
ENCODING:USASCII
CHARSET:1252
COMPRESSION:NONE
OLDFILEUID:NONE
NEWFILEUID:NONE
<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>111000025<ACCTID>5551<ACCTTYPE>CHECKING</BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20260112<TRNAMT>-300.00<FITID>OFXLOAN1-DEL<CORRECTFITID>OFXLOAN1<CORRECTACTION>DELETE<NAME>Mortgage Servicer</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>`
			prevDel, err := h.PreviewBankStatement(ctx, planning.BankStatementRequest{
				BankID: "111000025", AccountID: "5551", Destination: "ofx-checking", Statement: ofxDelete, ConfirmCorrections: map[string]string{"OFXLOAN1-DEL": linkedOfx.Revision.String()},
			})
			if err != nil || prevDel.Ready || len(prevDel.Rows) != 1 || prevDel.Rows[0].Status != "conflict" {
				t.Fatalf("expected conflict previewing OFX DELETE against archived loan, got %+v %v", prevDel, err)
			}
			if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
				BankID: "111000025", AccountID: "5551", Destination: "ofx-checking", Statement: ofxDelete, ConfirmCorrections: map[string]string{"OFXLOAN1-DEL": linkedOfx.Revision.String()},
			}); err == nil {
				t.Fatal("expected error importing OFX DELETE against archived loan")
			}

			ofxReplace := `OFXHEADER:100
DATA:OFXSGML
VERSION:102
SECURITY:NONE
ENCODING:USASCII
CHARSET:1252
COMPRESSION:NONE
OLDFILEUID:NONE
NEWFILEUID:NONE
<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>111000025<ACCTID>5551<ACCTTYPE>CHECKING</BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20260112<TRNAMT>-310.00<FITID>OFXLOAN1-REP<CORRECTFITID>OFXLOAN1<CORRECTACTION>REPLACE<NAME>Mortgage Servicer</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>`
			replaceReq := planning.BankStatementRequest{
				BankID: "111000025", AccountID: "5551", Destination: "ofx-checking", Statement: ofxReplace,
				ConfirmCorrections: map[string]string{"OFXLOAN1-REP": linkedOfx.Revision.String()},
				LoanCorrections: map[string]planning.LoanPaymentSplit{
					"OFXLOAN1-REP": {LoanID: "ofx-loan", Principal: planning.USDFromCents(26000), Interest: planning.USDFromCents(5000)},
				},
			}
			prevRep, err := h.PreviewBankStatement(ctx, replaceReq)
			if err != nil || prevRep.Ready || len(prevRep.Rows) != 1 || prevRep.Rows[0].Status != "conflict" {
				t.Fatalf("expected conflict previewing OFX REPLACE against archived loan, got %+v %v", prevRep, err)
			}
			if _, err := h.ImportBankStatement(ctx, replaceReq); err == nil {
				t.Fatal("expected error importing OFX REPLACE against archived loan")
			}
			ofxReg, err := h.LoanRegister(ctx, planning.LoanRegisterRequest{LoanID: "ofx-loan", Date: "2026-01-31"})
			if err != nil || !ofxReg.Loan.Archived || ofxReg.RemainingDebt.Cents() != 475000 || len(ofxReg.Payments) != 1 {
				t.Fatalf("archived ofx-loan mutated after rejected bank corrections: %+v %v", ofxReg, err)
			}

			// 6. Archive equity grant (hidden by default, visible with IncludeArchived, immutable after archive).
			emptyGrants, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{})
			if err != nil {
				t.Fatal(err)
			}
			if rawEmptyGrants, err := json.Marshal(emptyGrants); err != nil || string(rawEmptyGrants) != "[]" {
				t.Fatalf("expected empty ListEquityGrants to marshal as [], got %s (%v)", string(rawEmptyGrants), err)
			}
			savedGrant, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant: planning.EquityGrant{
					ID: "rsu-symmetry", Kind: "rsu", Symbol: "ACME", Owner: "Alex",
					GrantDate: "2025-02-15", TotalShares: planning.WholeShares(500),
					VestingSchedule: []planning.EquityVestTranche{
						{ID: "t1", VestDate: "2026-02-15", Shares: planning.WholeShares(500)},
					},
				},
			})
			if err != nil || savedGrant.Revision != 1 {
				t.Fatalf("save equity grant failed: %+v %v", savedGrant, err)
			}
			if _, err := h.ArchiveEquityGrant(ctx, "rsu-symmetry", savedGrant.Revision+9); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected revision conflict archiving grant, got %v", err)
			}
			archivedGrant, err := h.ArchiveEquityGrant(ctx, "rsu-symmetry", savedGrant.Revision)
			if err != nil || !archivedGrant.Grant.Archived || archivedGrant.Revision != savedGrant.Revision+1 {
				t.Fatalf("archive equity grant failed: %+v %v", archivedGrant, err)
			}
			activeGrants, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{})
			if err != nil || len(activeGrants) != 0 {
				t.Fatalf("expected archived equity grant hidden by default, got %+v %v", activeGrants, err)
			}
			allGrants, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{IncludeArchived: true})
			if err != nil || len(allGrants) != 1 || !allGrants[0].Grant.Archived {
				t.Fatalf("expected archived equity grant with IncludeArchived, got %+v %v", allGrants, err)
			}
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Revision: archivedGrant.Revision + 9,
				Grant:    savedGrant.Grant,
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale save to archived grant, got %v", err)
			}
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Revision: archivedGrant.Revision,
				Grant:    savedGrant.Grant,
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput mutating archived grant, got %v", err)
			}
			if _, err := h.ArchiveEquityGrant(ctx, "rsu-symmetry", archivedGrant.Revision); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput double-archiving grant, got %v", err)
			}
			afterGrant, err := h.GetEquityGrant(ctx, "rsu-symmetry")
			if err != nil || !afterGrant.Grant.Archived || afterGrant.Revision != archivedGrant.Revision {
				t.Fatalf("archived equity grant mutated unexpectedly: %+v %v", afterGrant, err)
			}

			// 7. Archive real estate property (hidden by default, visible with IncludeArchived, immutable after archive).
			emptyProps, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{})
			if err != nil {
				t.Fatal(err)
			}
			if rawEmptyProps, err := json.Marshal(emptyProps); err != nil || string(rawEmptyProps) != "[]" {
				t.Fatalf("expected empty ListRealEstateProperties to marshal as [], got %s (%v)", string(rawEmptyProps), err)
			}
			savedProp, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID:                        "home-symmetry",
					Name:                      "Symmetry Residence",
					Kind:                      "primary_residence",
					Owner:                     "Alex",
					PurchaseDate:              "2019-06-01",
					PurchasePrice:             planning.USDFromCents(40000000),
					ClosingCosts:              planning.USDFromCents(1000000),
					PrimaryResidenceStartDate: "2019-06-01",
					PrimaryResidenceEndDate:   "2026-07-15",
				},
			})
			if err != nil || savedProp.Revision != 1 {
				t.Fatalf("save real estate property failed: %+v %v", savedProp, err)
			}
			if _, err := h.ArchiveRealEstateProperty(ctx, "home-symmetry", savedProp.Revision+9); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected revision conflict archiving property, got %v", err)
			}
			archivedProp, err := h.ArchiveRealEstateProperty(ctx, "home-symmetry", savedProp.Revision)
			if err != nil || !archivedProp.Property.Archived || archivedProp.Revision != savedProp.Revision+1 {
				t.Fatalf("archive real estate property failed: %+v %v", archivedProp, err)
			}
			activeProps, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{})
			if err != nil || len(activeProps) != 0 {
				t.Fatalf("expected archived real estate property hidden by default, got %+v %v", activeProps, err)
			}
			allProps, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{IncludeArchived: true})
			if err != nil || len(allProps) != 1 || !allProps[0].Property.Archived {
				t.Fatalf("expected archived real estate property with IncludeArchived, got %+v %v", allProps, err)
			}
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Revision: archivedProp.Revision + 9,
				Property: savedProp.Property,
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale save to archived property, got %v", err)
			}
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Revision: archivedProp.Revision,
				Property: savedProp.Property,
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput mutating archived property, got %v", err)
			}
			if _, err := h.ArchiveRealEstateProperty(ctx, "home-symmetry", archivedProp.Revision); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput double-archiving property, got %v", err)
			}
			afterProp, err := h.GetRealEstateProperty(ctx, "home-symmetry")
			if err != nil || !afterProp.Property.Archived || afterProp.Revision != archivedProp.Revision {
				t.Fatalf("archived real estate property mutated unexpectedly: %+v %v", afterProp, err)
			}

			// 8. Archive HSA receipt (hidden by default, visible with IncludeArchived, immutable after archive).
			emptyReceipts, err := h.ListHSAReceipts(ctx, planning.HSAReceiptFilter{})
			if err != nil {
				t.Fatal(err)
			}
			if rawEmptyReceipts, err := json.Marshal(emptyReceipts); err != nil || string(rawEmptyReceipts) != "[]" {
				t.Fatalf("expected empty ListHSAReceipts to marshal as [], got %s (%v)", string(rawEmptyReceipts), err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "hsa-symmetry", Name: "Symmetry HSA", Kind: "hsa", Institution: "Example HSA",
					Owners: []string{"Alex"}, OpenedOn: "2020-01-01", AsOf: "2026-01-15",
					Balance: planning.KnownBalance(planning.USDFromCents(1000000)),
				},
			}); err != nil {
				t.Fatal(err)
			}
			savedReceipt, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt: planning.HSAReceipt{
					ID:               "rx-symmetry",
					HSAAccountID:     "hsa-symmetry",
					ServiceDate:      "2026-01-10",
					Provider:         "Example Clinic",
					Amount:           planning.USDFromCents(50000),
					ReimbursedAmount: planning.USDFromCents(10000),
					ReimbursedOn:     "2026-01-20",
				},
			})
			if err != nil || savedReceipt.Revision != 1 || savedReceipt.UnreimbursedAmount.Cents() != 40000 {
				t.Fatalf("save HSA receipt failed: %+v %v", savedReceipt, err)
			}
			if _, err := h.ArchiveHSAReceipt(ctx, "rx-symmetry", savedReceipt.Revision+9); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected revision conflict archiving HSA receipt, got %v", err)
			}
			archivedReceipt, err := h.ArchiveHSAReceipt(ctx, "rx-symmetry", savedReceipt.Revision)
			if err != nil || !archivedReceipt.Receipt.Archived || archivedReceipt.Revision != savedReceipt.Revision+1 {
				t.Fatalf("archive HSA receipt failed: %+v %v", archivedReceipt, err)
			}
			activeReceipts, err := h.ListHSAReceipts(ctx, planning.HSAReceiptFilter{})
			if err != nil || len(activeReceipts) != 0 {
				t.Fatalf("expected archived HSA receipt hidden by default, got %+v %v", activeReceipts, err)
			}
			allReceipts, err := h.ListHSAReceipts(ctx, planning.HSAReceiptFilter{IncludeArchived: true})
			if err != nil || len(allReceipts) != 1 || !allReceipts[0].Receipt.Archived {
				t.Fatalf("expected archived HSA receipt with IncludeArchived, got %+v %v", allReceipts, err)
			}
			if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Revision: archivedReceipt.Revision + 9,
				Receipt:  savedReceipt.Receipt,
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale save to archived HSA receipt, got %v", err)
			}
			if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Revision: archivedReceipt.Revision,
				Receipt:  savedReceipt.Receipt,
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput mutating archived HSA receipt, got %v", err)
			}
			if _, err := h.ArchiveHSAReceipt(ctx, "rx-symmetry", archivedReceipt.Revision); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput double-archiving HSA receipt, got %v", err)
			}
		})
	}
}
