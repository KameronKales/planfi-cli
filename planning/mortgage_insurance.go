package planning

// MortgageInsurancePayment reconciles one property during an opted-in US
// conventional mortgage. Payment 0 opens the loan. FirstEligiblePayment and
// Scheduled78Payment are omitted until the threshold is observed.
type MortgageInsurancePayment struct {
	PropertyIndex            int    `json:"propertyIndex"`
	Payment                  int    `json:"payment"`
	Status                   string `json:"status"`
	ScheduledPrincipal       USD    `json:"scheduledPrincipal"`
	ActualPrincipal          USD    `json:"actualPrincipal"`
	PrincipalAndInterestPaid USD    `json:"principalAndInterestPaid"`
	ExtraPrincipalPaid       USD    `json:"extraPrincipalPaid"`
	PremiumDue               USD    `json:"premiumDue"`
	PremiumPaid              USD    `json:"premiumPaid"`
	UnpaidPremium            USD    `json:"unpaidPremium"`
	FirstEligiblePayment     int    `json:"firstEligiblePayment,omitempty"`
	Scheduled78Payment       int    `json:"scheduled78Payment,omitempty"`
}

type rawMortgageInsurance struct {
	PropertyIndex, Payment, FirstEligiblePayment, Scheduled78Payment                                                          int
	Status                                                                                                                    string
	ScheduledPrincipal, ActualPrincipal, PrincipalAndInterestPaid, ExtraPrincipalPaid, PremiumDue, PremiumPaid, UnpaidPremium float64
}

func (r rawMortgageInsurance) typed() (MortgageInsurancePayment, error) {
	v := MortgageInsurancePayment{PropertyIndex: r.PropertyIndex, Payment: r.Payment, Status: r.Status, FirstEligiblePayment: r.FirstEligiblePayment, Scheduled78Payment: r.Scheduled78Payment}
	for _, field := range []struct {
		in  float64
		out *USD
	}{
		{r.ScheduledPrincipal, &v.ScheduledPrincipal}, {r.ActualPrincipal, &v.ActualPrincipal}, {r.PrincipalAndInterestPaid, &v.PrincipalAndInterestPaid},
		{r.ExtraPrincipalPaid, &v.ExtraPrincipalPaid}, {r.PremiumDue, &v.PremiumDue}, {r.PremiumPaid, &v.PremiumPaid}, {r.UnpaidPremium, &v.UnpaidPremium},
	} {
		value, err := projectedUSD(field.in)
		if err != nil {
			return MortgageInsurancePayment{}, err
		}
		*field.out = value
	}
	return v, nil
}
