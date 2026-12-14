package planning

import (
	"cmp"
	"slices"
	"time"

	"github.com/KameronKales/planfi-cli/internal/budget"
)

// SurplusCashCoverage is the inclusive period with known projected operating cash.
type SurplusCashCoverage struct {
	Status             string `json:"status"`
	From               string `json:"from"`
	Through            string `json:"through"`
	FirstUncoveredDate string `json:"firstUncoveredDate,omitempty"`
}

// SurplusCardInput reports the evidence for one scheduled payment. A missing
// statement amount is unknown even if Budget projected no cash debit.
type SurplusCardInput struct {
	CardID             string  `json:"cardId"`
	Name               string  `json:"name"`
	PaymentDate        string  `json:"paymentDate"`
	StatementCloseDate string  `json:"statementCloseDate"`
	Status             string  `json:"status"`
	Amount             Balance `json:"amount"`
}

func surplusCashObservation(p budget.Plan) BudgetCashEvidence {
	evidence := BudgetCashEvidence{
		Selector: "opening", Kind: "opening", AsOf: p.Balance.Date, Amount: USDFromCents(p.Balance.Cents),
	}
	for _, close := range p.Closes {
		month, err := time.Parse("2006-01", close.Month)
		if err != nil {
			continue
		}
		end := month.AddDate(0, 1, -1).Format(time.DateOnly)
		if end >= evidence.AsOf {
			evidence = BudgetCashEvidence{
				Selector: close.Month, Kind: "reconciled", AsOf: end, Amount: USDFromCents(close.Actual),
			}
		}
	}
	return evidence
}

func surplusCardInputs(p budget.Plan, from, through string) []SurplusCardInput {
	first, _ := time.Parse("2006-01", from[:7])
	last, _ := time.Parse("2006-01", through[:7])
	rows := []SurplusCardInput{}
	for month := first; !month.After(last); month = month.AddDate(0, 1, 0) {
		for _, pay := range p.CardPayments(month) {
			if pay.Due < from || pay.Due > through {
				continue
			}
			row := SurplusCardInput{
				CardID: pay.CardID, Name: pay.Name, PaymentDate: pay.Due,
				StatementCloseDate: pay.Close, Status: "missing",
			}
			switch {
			case pay.Entered && pay.Amount == 0:
				row.Status = "entered_zero"
			case pay.Entered:
				row.Status = "entered"
			case pay.Amount > 0:
				row.Status = "estimated"
			}
			if row.Status != "missing" {
				row.Amount = observed(&pay.Amount)
			}
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, func(a, b SurplusCardInput) int {
		return cmp.Or(cmp.Compare(a.PaymentDate, b.PaymentDate), cmp.Compare(a.CardID, b.CardID))
	})
	return rows
}

func surplusReadiness(coverage SurplusCashCoverage, cards []SurplusCardInput) string {
	if coverage.Status != "complete" {
		return "provisional"
	}
	for _, row := range cards {
		if row.Status == "missing" || row.Status == "estimated" {
			return "provisional"
		}
	}
	return "ready"
}
