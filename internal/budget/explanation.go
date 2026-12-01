package budget

// CashExplanation bridges scheduled cash flows to the reported closing balance.
// A confirmed close can differ from this month's opening cash plus net flow.
type CashExplanation struct {
	PlannedClosing *int64         `json:"opening_plus_net_cents"`
	Reconciliation int64          `json:"month_end_adjustment_cents"`
	CardEstimates  []CardEstimate `json:"card_estimates"`
}

type CardEstimate struct {
	Name   string `json:"name"`
	Basis  string `json:"basis"`
	Amount int64  `json:"included_cents"`
}

func explainCash(m MonthSummary) CashExplanation {
	x := CashExplanation{CardEstimates: []CardEstimate{}}
	if m.Opening != nil && m.Closing != nil {
		planned := *m.Opening + m.Net
		x.PlannedClosing = &planned
		x.Reconciliation = *m.Closing - planned
	}
	for _, c := range m.Cards {
		if c.Entered || c.Due < m.From || c.Due > m.Through {
			continue
		}
		basis := "Unreported statement"
		if c.EstimateRemainder > 0 {
			basis = "Card spending estimate"
		} else if len(c.Recurring) > 0 {
			basis = "Scheduled card charges"
		}
		x.CardEstimates = append(x.CardEstimates, CardEstimate{c.Name, basis, c.Amount})
	}
	if m.AllowanceExpense > 0 {
		x.CardEstimates = append(x.CardEstimates, CardEstimate{"Household card allowance", "Remaining spending estimate", m.AllowanceExpense})
	}
	return x
}
