package planning

const earningsTestScope = "2026 annual reconciliation for one previously entitled worker. Actual check timing can differ. No special monthly rule, family benefits, future-year test or FRA benefit recomputation."

// RetirementEarningsTestLedger reconciles the selected worker's benefit before
// federal income-tax withholding. Dollar amounts use the elected calendar year.
type RetirementEarningsTestLedger struct {
	EarnerIndex         int    `json:"earnerIndex"`
	FullRetirementMonth string `json:"fullRetirementMonth"`
	CountableEarnings   USD    `json:"countableEarnings"`
	ExemptAmount        USD    `json:"exemptAmount"`
	AnnualAssessed      USD    `json:"annualAssessed"`
	GrossEntitlement    USD    `json:"grossEntitlement"`
	WorkWithholding     USD    `json:"workWithholding"`
	BenefitsPaid        USD    `json:"benefitsPaid"`
	Scope               string `json:"scope"`
}

type rawRetirementEarningsTest struct {
	EarnerIndex                                                                                      int
	FullRetirementMonth                                                                              string
	CountableEarnings, ExemptAmount, AnnualAssessed, GrossEntitlement, WorkWithholding, BenefitsPaid float64
}

func (r *rawRetirementEarningsTest) decode() (*RetirementEarningsTestLedger, error) {
	if r == nil {
		return nil, nil
	}
	result := RetirementEarningsTestLedger{EarnerIndex: r.EarnerIndex, FullRetirementMonth: r.FullRetirementMonth, Scope: earningsTestScope}
	for _, field := range []struct {
		amount float64
		dst    *USD
	}{{r.CountableEarnings, &result.CountableEarnings}, {r.ExemptAmount, &result.ExemptAmount}, {r.AnnualAssessed, &result.AnnualAssessed}, {r.GrossEntitlement, &result.GrossEntitlement}, {r.WorkWithholding, &result.WorkWithholding}, {r.BenefitsPaid, &result.BenefitsPaid}} {
		amount, err := projectedUSD(field.amount)
		if err != nil {
			return nil, err
		}
		*field.dst = amount
	}
	return &result, nil
}
