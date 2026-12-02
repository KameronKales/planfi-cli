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
	BankID      string `json:"bankId"`
	AccountID   string `json:"accountId"`
	Destination string `json:"destination"`
	Statement   string `json:"statement"`
	// Matches selects a schedule occurrence by entry ID, or "separate" to post independently.
	Matches map[string]string `json:"matches,omitempty"`
}
type BankStatementRow struct {
	FITID      string   `json:"fitId"`
	Date       string   `json:"date"`
	Payee      string   `json:"payee"`
	Amount     USD      `json:"amount"`
	Status     string   `json:"status"`
	Candidates []string `json:"candidates,omitempty"`
	Schedule   string   `json:"schedule,omitempty"`
}
type BankStatementResult struct {
	StatementClose *DatedCash         `json:"statementClose,omitempty"`
	Destination    string             `json:"destination"`
	Rows           []BankStatementRow `json:"rows"`
	Ready          bool               `json:"ready"`
}

func (h *Household) PreviewBankStatement(ctx context.Context, q BankStatementRequest) (BankStatementResult, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) (BankStatementResult, error) {
		report, _, err := reviewStatement(ctx, tx, q)
		return report, err
	})
}
func (h *Household) ImportBankStatement(ctx context.Context, q BankStatementRequest) (BankStatementResult, error) {
	return transaction(ctx, h.db.Update, func(tx household.Writer) (BankStatementResult, error) {
		report, postings, err := reviewStatement(ctx, tx, q)
		if err != nil {
			return report, err
		}
		if !report.Ready {
			return report, errors.New("statement has unresolved conflicts; preview before importing")
		}
		for _, p := range postings {
			if err := budget.SaveBankPosting(ctx, tx, p); err != nil {
				return report, err
			}
		}
		return report, nil
	})
}
func reviewStatement(ctx context.Context, tx household.Reader, q BankStatementRequest) (BankStatementResult, []budget.BankPosting, error) {
	report := BankStatementResult{Destination: q.Destination, Ready: true}
	statement, err := parseStatement(q.Statement)
	if err != nil {
		return report, nil, err
	}
	if statement.bank != q.BankID || statement.account != q.AccountID || strings.TrimSpace(q.Destination) == "" {
		return report, nil, errors.New("provide the bankId and accountId from the statement and a named destination")
	}
	report.StatementClose = statement.closing
	plan, err := budget.Records(ctx, tx)
	if err != nil {
		return report, nil, err
	}
	known := map[string]budget.BankPosting{}
	claimed := map[[2]string]bool{}
	for _, p := range plan.BankPostings {
		same := p.Bank == q.BankID && p.Account == q.AccountID
		if same != (q.Destination == p.Destination) {
			return report, nil, errors.New("bank account and destination conflict with a saved mapping")
		}
		if same {
			known[p.FITID] = p
		}
		if p.Schedule != "" {
			claimed[[2]string{p.Date, p.Schedule}] = true
		}
	}
	// Build each required month lazily. Bank observations already in the
	// calendar are excluded from possible schedule matches.
	months := map[string][]budget.Event{}
	seen := map[string]bool{}
	var postings []budget.BankPosting
	for _, r := range statement.rows {
		if err := ctx.Err(); err != nil {
			return report, nil, err
		}
		seen[r.id] = true
		row := BankStatementRow{FITID: r.id, Date: r.date, Payee: r.name, Amount: r.amount, Status: "new"}
		if p, ok := known[r.id]; ok {
			row.Status, row.Schedule = "duplicate", p.Schedule
			if p.Date != r.date || p.Cents != r.amount.cents || p.Name != r.name {
				row.Status = "conflict"
				report.Ready = false
			}
			report.Rows = append(report.Rows, row)
			continue
		}
		month := r.date[:7]
		if _, ok := months[month]; !ok {
			window, err := budget.ProjectCalendarWindow(ctx, plan, month, month)
			if err != nil {
				return report, nil, err
			}
			months[month] = window.Events
		}
		for _, event := range months[month] {
			if event.Date != r.date || strings.HasPrefix(event.ID, "@") || !strings.EqualFold(strings.TrimSpace(event.Name), r.name) {
				continue
			}
			cents := event.Amount
			if event.Kind == "expense" {
				cents = -cents
			}
			if cents == r.amount.cents && !claimed[[2]string{r.date, event.ID}] {
				row.Candidates = append(row.Candidates, event.ID)
			}
		}
		choice, selected := q.Matches[r.id]
		switch {
		case selected && choice == "separate":
		case selected && slices.Contains(row.Candidates, choice):
			row.Schedule = choice
		case selected || len(row.Candidates) > 1:
			row.Status = "conflict"
			report.Ready = false
		case len(row.Candidates) == 1:
			row.Schedule = row.Candidates[0]
		}
		if row.Schedule != "" {
			row.Status = "matched"
			claimed[[2]string{r.date, row.Schedule}] = true
		}
		key := fmt.Sprintf("%x", sha256.Sum256([]byte(q.BankID+"\x00"+q.AccountID+"\x00"+r.id)))
		p := budget.BankPosting{Bank: q.BankID, Account: q.AccountID, Destination: q.Destination, FITID: r.id, Date: r.date, Name: r.name, Cents: r.amount.cents, Schedule: row.Schedule, Key: key}
		known[r.id] = p
		postings = append(postings, p)
		report.Rows = append(report.Rows, row)
	}
	for id := range q.Matches {
		if !seen[id] {
			return report, nil, errors.New("match selection references an unknown FITID")
		}
	}
	return report, postings, nil
}
