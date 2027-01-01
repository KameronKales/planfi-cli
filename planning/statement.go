package planning

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"slices"
	"strings"
)

type BankStatementRequest struct {
	// CSVSourceID distinguishes independent files with identical original bytes.
	CSVSourceID string `json:"csvSourceId,omitempty"`
	// CSVReferences maps a preview token to an explicit source identity decision.
	CSVReferences map[string]CSVReferenceChoice `json:"csvReferences,omitempty"`
	// CSVMapping selects mapped CSV input. Omit for OFX/QFX or when using CSVPreset.
	CSVMapping *BankCSVMapping `json:"csvMapping,omitempty"`
	// CSVPreset selects a built-in USD institution CSV profile
	// ("chase-checking", "chase-card", "amex-card", "capital-one-card")
	// or "auto" for unambiguous header detection. Mutually exclusive with CSVMapping.
	CSVPreset string `json:"csvPreset,omitempty"`
	// CSVRunningBalanceOpening supplies the opening USD balance before the earliest row
	// when verifying running balances on a deposit CSV preset that includes a balance
	// column (such as "chase-checking"). Requires CSVPreset; omit for credit cards.
	CSVRunningBalanceOpening *USD                        `json:"csvRunningBalanceOpening,omitempty"`
	LoanCorrections          map[string]LoanPaymentSplit `json:"loanCorrections,omitempty"`
	// RuleSetRevision pins the rule snapshot returned by preview; omit to use the latest rules.
	RuleSetRevision Revision `json:"ruleSetRevision,omitempty"`
	// ConfirmCorrections maps each correction FITID to its exact preview token.
	ConfirmCorrections map[string]string `json:"confirmCorrections,omitempty"`
	BankID             string            `json:"bankId"`
	AccountID          string            `json:"accountId"`
	Destination        string            `json:"destination"`
	Statement          string            `json:"statement"`
	// Matches selects a schedule occurrence by entry ID, or "separate" to post independently.
	Matches map[string]string `json:"matches,omitempty"`
	// Allocations distributes a debit among categories or explicitly attributes a credit as a refund.
	Allocations map[string][]PostingAllocation `json:"allocations,omitempty"`
	// Transfers confirms the opposing household account and a shared ID for both bank legs.
	Transfers map[string]BankTransferSelection `json:"transfers,omitempty"`
	// StandingAuth optionally binds this statement import to a host-scoped StandingAuthorization grant.
	StandingAuth *StandingAuthContext `json:"standingAuth,omitempty"`
}
type BankStatementRow struct {
	ReferenceReview    *CSVReferenceReview     `json:"referenceReview,omitempty"`
	CSVLine            int                     `json:"csvLine,omitempty"`
	MerchantRule       *MerchantRuleMatch      `json:"merchantRule,omitempty"`
	ConflictingRules   []string                `json:"conflictingRules,omitempty"`
	Allocations        []PostingAllocation     `json:"allocations,omitempty"`
	TransferCandidates []string                `json:"transferCandidates,omitempty"`
	Reclassified       bool                    `json:"reclassified,omitempty"`
	Transfer           *BankTransferSelection  `json:"transfer,omitempty"`
	Reason             string                  `json:"reason,omitempty"`
	FITID              string                  `json:"fitId"`
	Date               string                  `json:"date"`
	Payee              string                  `json:"payee"`
	Amount             USD                     `json:"amount"`
	Status             string                  `json:"status"`
	Candidates         []string                `json:"candidates,omitempty"`
	Schedule           string                  `json:"schedule,omitempty"`
	Correction         *BankCorrectionEvidence `json:"correction,omitempty"`
}
type BankStatementResult struct {
	RuleSetRevision Revision   `json:"ruleSetRevision"`
	StatementClose  *DatedCash `json:"statementClose,omitempty"`
	Destination     string     `json:"destination"`
	// CSVPreset reports the resolved built-in preset ID (e.g., "amex-card") when the
	// request supplied csvPreset (including "auto"). Omitted for OFX and manual csvMapping.
	CSVPreset string             `json:"csvPreset,omitempty"`
	Rows      []BankStatementRow `json:"rows"`
	Ready     bool               `json:"ready"`
}

func (h *Household) PreviewBankStatement(ctx context.Context, q BankStatementRequest) (BankStatementResult, error) {
	if q.StandingAuth != nil {
		if err := q.StandingAuth.Validate(); err != nil {
			return BankStatementResult{}, err
		}
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (BankStatementResult, error) {
		report, _, err := reviewStatement(ctx, tx, q)
		return report, err
	})
}
func (h *Household) ImportBankStatement(ctx context.Context, q BankStatementRequest) (BankStatementResult, error) {
	usingStandingAuth, evalNow, err := prepareStandingAuthOp(h, q.StandingAuth)
	if err != nil {
		return BankStatementResult{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (BankStatementResult, error) {
		var (
			clock     resolvedStandingAuthClock
			preDigest string
		)
		if usingStandingAuth {
			clock, err = resolveStandingAuthClockTx(tx, evalNow)
			if err != nil {
				return BankStatementResult{}, err
			}
			preState, stateErr := stateSummaryTx(tx)
			if stateErr != nil {
				return BankStatementResult{}, stateErr
			}
			preDigest = preState.Digest
		}

		report, postings, err := reviewStatement(ctx, tx, q)
		if err != nil {
			return report, err
		}
		if !report.Ready {
			return report, errors.New("statement has unresolved conflicts; preview before importing")
		}

		var (
			maxEffectiveDate string
			bsAsOf           string
			preBS            MonthlyCloseBalanceSheet
			payloadAcc       absCentsAccumulator
			isCreditCard     bool
		)
		if usingStandingAuth {
			for _, p := range postings {
				maxEffectiveDate = maxISOString(maxEffectiveDate, p.Date)
				payloadAcc.addCents(p.Cents)
				if p.CreditCard {
					isCreditCard = true
				}
			}
			if report.StatementClose != nil {
				maxEffectiveDate = maxISOString(maxEffectiveDate, report.StatementClose.Date)
			}
			bsAsOf = maxISOString(clock.AuthEvalDate, maxEffectiveDate)
			preBS, err = householdBalanceSheetAsOfTx(ctx, tx, bsAsOf, nil)
			if err != nil {
				return BankStatementResult{}, err
			}
		}

		batch := budget.NewBankBatch(tx)
		for _, p := range postings {
			if p.Correction != nil {
				if err := batch.SaveCorrection(ctx, *p.Correction); err != nil {
					return report, err
				}
			}
			if err := batch.SavePosting(ctx, p); err != nil {
				return report, err
			}
		}
		for _, row := range report.Rows {
			if v := row.ReferenceReview; v != nil && v.SavedFITID == "" {
				if err := batch.SaveCSVReference(ctx, v.RowToken, v.resolution); err != nil {
					return report, err
				}
			}
		}
		if b := report.StatementClose; b != nil {
			err := batch.SaveLedgerBalance(ctx, budget.BankLedgerBalance{Destination: q.Destination, Date: b.Date, Cents: b.Amount.Cents()})
			if err != nil {
				return report, err
			}
		}

		if usingStandingAuth {
			postBS, bsErr := householdBalanceSheetAsOfTx(ctx, tx, bsAsOf, nil)
			if bsErr != nil {
				return BankStatementResult{}, bsErr
			}
			acctRef, refErr := resolveBankDestinationTargetRefTx(tx, q.Destination, isCreditCard)
			if refErr != nil {
				return BankStatementResult{}, refErr
			}
			var accounts []SourceTargetRef
			if !acctRef.IsEmpty() {
				accounts = []SourceTargetRef{acctRef}
			}
			bsDelta := computeGrossBalanceSheetDelta(preBS, postBS)
			impact := maxStandingAuthImpact(bsDelta, payloadAcc.balance())
			if len(postings) > 0 && affectedAccountsHaveUnknownBalance(preBS, postBS, accounts) {
				impact = Balance{}
			}
			idemKey := q.StandingAuth.IdempotencyKey
			if idemKey == "" {
				idemKey = standingAuthDefaultIdemKey("import-bank-statement", preDigest, q.BankID, q.AccountID, q.Destination, q.Statement)
			}
			evalRes, evalErr := evaluateStandingAuthForOpTx(tx, h.standingAuthScope, &clock, standingAuthOpEvalParams{
				StandingAuth:              q.StandingAuth,
				OperationClass:            StandingAuthClassStatementIngestion,
				OperationName:             "import-bank-statement",
				DomainAsOf:                maxEffectiveDate,
				Domains:                   []string{"bank"},
				Accounts:                  accounts,
				Impact:                    &impact,
				IdempotencyKey:            idemKey,
				PreMutationSnapshotDigest: preDigest,
			})
			if evalErr != nil {
				return BankStatementResult{}, evalErr
			}
			impactVal, _ := evalRes.SingleOpImpact.Value()
			if _, useErr := recordStandingAuthUsageIdempotentTx(
				tx,
				clock,
				evalRes,
				h.standingAuthScope.ActorID,
				StandingAuthClassStatementIngestion,
				"import-bank-statement",
				idemKey,
				impactVal,
				sourceTargetRefsToStrings(accounts),
				"",
				"",
				"",
			); useErr != nil {
				return BankStatementResult{}, useErr
			}
		}

		return report, nil
	})
}
func reviewStatement(ctx context.Context, tx household.Reader, q BankStatementRequest) (BankStatementResult, []budget.BankPosting, error) {
	report := BankStatementResult{Destination: q.Destination, Ready: true}
	if err := checkNativeDestination(tx, q.Destination); err != nil {
		return report, nil, err
	}
	statement, err := q.parse()
	if err != nil {
		return report, nil, err
	}
	if strings.TrimSpace(q.BankID) == "" || (!statement.creditCard && statement.bank != q.BankID) || statement.account != q.AccountID || strings.TrimSpace(q.Destination) == "" {
		return report, nil, errors.New("provide the bankId and accountId from the statement and a named destination")
	}
	report.StatementClose = statement.closing
	report.CSVPreset = statement.csvPreset
	plan, err := budget.Records(ctx, tx)
	if err != nil {
		return report, nil, err
	}
	report.RuleSetRevision = merchantRuleSetRevision(plan.MerchantRules)
	if q.RuleSetRevision != "" && q.RuleSetRevision != report.RuleSetRevision {
		return report, nil, fmt.Errorf("merchant rules changed; preview the statement again: %w", ErrRevisionConflict)
	}
	known := map[string]budget.BankPosting{}
	claimed := map[[2]string]int{}
	transfers := map[string][]budget.BankPosting{}
	accountKinds := map[string]bool{}
	for _, p := range plan.BankPostings {
		accountKinds[p.Destination] = p.CreditCard
		if p.TransferID != "" {
			transfers[p.TransferID] = append(transfers[p.TransferID], p)
		}
		same := p.Bank == q.BankID && p.Account == q.AccountID
		if (same || (p.SourceID != "" && q.Destination == p.Destination)) && p.CreditCard != statement.creditCard {
			return report, nil, errors.New("account type conflicts with a saved mapping: restore a pre-import backup or rebuild in a fresh household if the earlier type was incorrect; see docs/card-register.md")
		}
		if p.SourceID != "" {
			if same && q.Destination != p.Destination {
				return report, nil, errors.New("bank account and destination conflict with a saved mapping")
			}
			continue
		}
		if same != (q.Destination == p.Destination) {
			return report, nil, errors.New("bank account and destination conflict with a saved mapping")
		}
		if same {
			known[p.FITID] = p
		}

	}
	// Build each required month lazily. Bank observations already in the
	// calendar are excluded from possible schedule matches.
	months := map[string][]budget.Event{}
	seen := map[string]bool{}
	var postings []budget.BankPosting
	corrections := map[string]budget.BankCorrection{}
	for _, c := range plan.BankCorrections {
		if q.BankID == c.Bank && q.AccountID == c.Account {
			corrections[c.ID] = c
		}
	}
	if err := reviewCSVReferences(q, statement.csvMapping, statement.rows, known, corrections, plan.CSVReferences); err != nil {
		return report, nil, err
	}
	changed := map[string]bool{}
	correctionRows := map[string]bool{}
	for _, r := range statement.rows {
		if err := ctx.Err(); err != nil {
			return report, nil, err
		}
		row := BankStatementRow{ReferenceReview: r.review, CSVLine: r.line, FITID: r.id, Date: r.date, Payee: r.name, Amount: r.amount, Status: "new"}
		if r.id != "" {
			seen[r.id] = true
		}
		if r.id == "" || r.review != nil && r.review.resolution == "" {
			row.Status = "needs-reference"
			row.Reason = "review this source row and match a candidate or assign a new durable reference"
			report.Rows = append(report.Rows, row)
			report.Ready = false
			continue
		}
		if r.action != "" && statement.creditCard {
			return report, nil, errors.New("issuer correction records require separate review; ordinary card purchases, refunds and payments are supported")
		}
		if r.action != "" {
			correctionRows[r.id] = true
			p, edit := reviewBankCorrection(plan, q, r, known, corrections, changed, &row)
			if row.Status == "conflict" || row.Status == "needs-confirmation" {
				report.Ready = false
			}
			if edit {
				postings = append(postings, p)
				known[p.FITID] = p
				corrections[r.id] = *p.Correction
				changed[p.FITID] = true
			}
			report.Rows = append(report.Rows, row)
			continue
		}
		selection, selectedTransfer := q.Transfers[r.id]
		matchSelection, selectedSchedule := q.Matches[r.id]
		canonicalID := r.id
		if r.review != nil {
			canonicalID = r.review.resolution
		}
		key := fmt.Sprintf("%x", sha256.Sum256([]byte(q.BankID+"\x00"+q.AccountID+"\x00"+canonicalID)))
		p := budget.BankPosting{LocallyNamed: r.review != nil && r.review.nativeID == "", FromCSV: r.line != 0, CreditCard: statement.creditCard, Bank: q.BankID, Account: q.AccountID, Destination: q.Destination, FITID: canonicalID, Date: r.date, Name: r.name, Cents: r.amount.cents, Key: key, BankKind: r.kind}
		if statement.closing != nil {
			p.CloseDate = statement.closing.Date
			p.CloseCents = statement.closing.Amount.Cents()
		}
		allocations, attributed := q.Allocations[r.id]
		if attributed {
			p.Allocations, err = bankAllocations(allocations, p.Cents)
			if err != nil {
				return report, nil, fmt.Errorf("FITID %q: %w", r.id, err)
			}
			if selectedTransfer || r.kind == "XFER" || statement.creditCard && r.kind == "PAYMENT" || (p.Cents > 0 && selectedSchedule && q.Matches[r.id] != "separate") {
				return report, nil, fmt.Errorf("FITID %q: select a spending allocation or transfer/income match", r.id)
			}
			row.Allocations = allocations
		}
		if previous, ok := corrections[canonicalID]; ok {
			row.Status = "conflict"
			row.Reason = "this FITID identifies an existing bank correction"
			if previous.Action == "REPLACE" && r.date == previous.Date && r.name == previous.Name && r.amount.Cents() == previous.Cents && r.matchesKind(previous.Kind, false) && !selectedTransfer && !selectedSchedule && (!attributed || slices.Equal(p.Allocations, previous.Allocations)) {
				row.Status = "duplicate"
				row.Reason = ""
			} else {
				report.Ready = false
			}
			report.Rows = append(report.Rows, row)
			continue
		}
		if old, ok := known[canonicalID]; ok {
			if old.LastCorrectionID != "" {
				row.Status = "conflict"
				row.Reason = "this bank FITID has a recorded correction"
				for _, c := range corrections {
					if c.Target == canonicalID && c.Original == canonicalID && c.BeforeDate == r.date && c.BeforeName == r.name && c.BeforeCents == r.amount.Cents() && (c.BeforeKind == "" || r.matchesKind(c.BeforeKind, c.BeforeCSV)) && !selectedTransfer && (!selectedSchedule || q.Matches[r.id] == old.Schedule || old.Schedule == "" && q.Matches[r.id] == "separate") && (!attributed || slices.Equal(p.Allocations, c.BeforeAllocations)) {
						row.Status = "duplicate"
						row.Reason = "the original posting has a recorded correction"
						break
					}
				}
				if row.Status == "conflict" {
					report.Ready = false
				}
				report.Rows = append(report.Rows, row)
				continue
			}
			same := old.Date == p.Date && old.Cents == p.Cents && old.Name == p.Name && (r.matchesPostingKind(old) || r.matchesConfirmedTransfer(old, selection))
			// A confirmed correction can promote one previously unmatched ordinary
			// posting. The same bank record and its audit history are retained.
			if same && selectedTransfer && old.LoanPayment == nil && old.TransferID == "" && old.NativeTransferID == "" && old.Schedule == "" && (len(old.Allocations) == 0 || old.MerchantRuleID != "") && !selectedSchedule {
				p.Revision = old.Revision
				p.LocallyNamed = old.LocallyNamed
				if p.CloseDate == "" && old.CloseDate != "" {
					p.CloseDate = old.CloseDate
					p.CloseCents = old.CloseCents
				}
				row.Reclassified = true
			} else {
				row.Schedule = old.Schedule
				row.Status = "duplicate"
				if old.TransferID != "" {
					row.Transfer = &BankTransferSelection{ID: old.TransferID, Counterparty: old.Counterparty, CardPayment: old.CardPayment}
				}
				changedSelection := selectedTransfer && (old.TransferID == "" || selection.ID != old.TransferID || selection.Counterparty != old.Counterparty || selection.CardPayment != old.CardPayment)
				row.MerchantRule = postingMerchantRule(old)
				row.Allocations = presentAllocations(old.Allocations)
				if attributed && !slices.Equal(old.Allocations, p.Allocations) || attributed && (old.TransferID != "" || old.NativeTransferID != "") {
					row.Status = "conflict"
					row.Reason = "use attribute-bank-posting with the saved revision to change allocations"
					report.Ready = false
				}
				conflictingMatch := selectedSchedule && (selectedTransfer || matchSelection != "separate")
				if !same || changedSelection || conflictingMatch && (old.TransferID != "" || old.NativeTransferID != "") {
					row.Status = "conflict"
					row.Reason = "the stored transaction has different details or transfer instructions"
					report.Ready = false
				}
				// Keep the issuer's more specific charge type when CSV supplied the first observation.
				if row.Status == "duplicate" && old.CreditCard && old.FromCSV && old.BankKind == "DEBIT" && cardFinanceCharge(r.kind) {
					old.BankKind = r.kind
					postings = append(postings, old)
					known[canonicalID] = old
				}
				report.Rows = append(report.Rows, row)
				continue
			}
		}
		if !selectedTransfer {
			row.TransferCandidates = pendingBankTransfers(transfers, p)
		}
		if selectedTransfer || r.kind == "XFER" || statement.creditCard && r.kind == "PAYMENT" {
			row.Reason = reviewTransferLeg(selection, selectedSchedule, p, transfers[selection.ID])
			if card, known := accountKinds[selection.Counterparty]; known && row.Reason == "" && ((p.CreditCard || card) != selection.CardPayment || p.CreditCard && card) {
				row.Reason = "a card payment must link one deposit account and one credit card"
			}
			if row.Reason != "" {
				row.Status = "conflict"
			} else {
				p.TransferID, p.Counterparty, p.CardPayment = selection.ID, selection.Counterparty, selection.CardPayment
				row.Transfer = &selection
				row.Status = "transfer-pending"
				if len(transfers[selection.ID]) == 1 {
					row.Status = "transfer-paired"
				}
				transfers[selection.ID] = append(transfers[selection.ID], p)
			}
		} else if len(row.TransferCandidates) > 0 && !selectedSchedule && !(statement.creditCard && attributed) {
			row.Status = "conflict"
			row.Reason = "choose the matching transfer ID and counterparty, or use matches for this FITID to confirm a schedule or separate cash flow"
		} else if statement.creditCard {
			if selectedSchedule && q.Matches[r.id] != "separate" || (p.Cents > 0 && !attributed) {
				row.Status = "conflict"
				row.Reason = "classify a card credit as an allocated merchant refund or a confirmed payment; card register rows cannot match scheduled cash expenses"
			}
		} else if !(attributed && p.Cents > 0) {
			if err := reviewSchedule(ctx, plan, months, claimed, q, r, &row); err != nil {
				return report, nil, err
			}
			p.Schedule = row.Schedule
		}
		if row.Status == "new" && !attributed && p.Cents < 0 {
			applyMerchantRules(plan.MerchantRules, &p, &row)
		}
		if row.Status == "conflict" {
			row.Reclassified = false
			report.Ready = false
		}
		known[canonicalID] = p
		postings = append(postings, p)
		report.Rows = append(report.Rows, row)
	}
	for id := range q.Allocations {
		if !seen[id] {
			return report, nil, fmt.Errorf("allocations reference unknown FITID %q", id)

		}
	}
	for id := range q.LoanCorrections {
		if !correctionRows[id] {
			return report, nil, errors.New("loanCorrections references an unknown correction FITID")
		}
	}
	if report.Ready && len(changed) > 0 {
		for i, p := range plan.BankPostings {
			if active, ok := known[p.FITID]; ok && active.Key == p.Key {
				plan.BankPostings[i] = active
			}
		}
		for _, loan := range plan.LenderLoans {
			if err := validateLoanRegister(plan, loan); err != nil {
				return report, nil, err
			}
		}
	}
	for id := range q.ConfirmCorrections {
		if !correctionRows[id] {
			return report, nil, errors.New("correction confirmation references an unknown correction FITID")
		}
	}
	for id := range q.Transfers {
		if !seen[id] {
			return report, nil, errors.New("transfer selection references an unknown FITID")
		}
	}
	for id := range q.Matches {
		if !seen[id] {
			return report, nil, errors.New("match selection references an unknown FITID")
		}
	}
	return report, postings, nil
}

func reviewSchedule(ctx context.Context, plan budget.Plan, months map[string][]budget.Event, claimed map[[2]string]int, q BankStatementRequest, r bankTransaction, row *BankStatementRow) error {
	month := r.date[:7]
	if _, ok := months[month]; !ok {
		window, err := budget.ProjectCalendarWindow(ctx, plan, month, month)
		if err != nil {
			return err
		}
		months[month] = window.Events
	}
	// The calendar already excludes persisted matches. Multiple paydays of one
	// schedule can land on the same weekday, so count in-flight matches individually.
	seenOccurrences := map[string]int{}
	for _, event := range months[month] {
		if event.Date != r.date || strings.HasPrefix(event.ID, "@") || !strings.EqualFold(strings.TrimSpace(event.Name), r.name) {
			continue
		}
		cents := event.Amount
		if event.Kind == "expense" {
			cents = -cents
		}
		if cents == r.amount.cents {
			if seenOccurrences[event.ID] == claimed[[2]string{r.date, event.ID}] {
				row.Candidates = append(row.Candidates, event.ID)
			}
			seenOccurrences[event.ID]++
		}
	}
	choice, selected := q.Matches[r.id]
	switch {
	case selected && choice == "separate":
	case selected && slices.Contains(row.Candidates, choice):
		row.Schedule = choice
	case selected || len(row.Candidates) > 1:
		row.Status = "conflict"
		row.Reason = "choose one matching schedule or separate"
	case len(row.Candidates) == 1:
		row.Schedule = row.Candidates[0]
	}
	if row.Schedule != "" {
		row.Status = "matched"
		claimed[[2]string{r.date, row.Schedule}]++
	}
	return nil
}
