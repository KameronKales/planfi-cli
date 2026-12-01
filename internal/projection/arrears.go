package projection

// Arrears records the largest and final month-end past-due balances.
// Amounts are whole cents. Each balance is a snapshot, not a new installment.
type Arrears struct {
	FirstPastDueMonth       *int
	PeakCents, ClosingCents int64
}

func (a *Arrears) Observe(month int, cents int64) {
	if a.FirstPastDueMonth == nil && cents > 0 {
		a.FirstPastDueMonth = &month
	}
	a.PeakCents = max(a.PeakCents, cents)
	a.ClosingCents = cents
}
