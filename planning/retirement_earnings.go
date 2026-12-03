package planning

const earningsTestScope = "2026 annual reconciliation for one previously entitled worker. Actual check timing can differ. No special monthly rule, family benefits, future-year test or FRA benefit recomputation."

const graceYearScope = "2026 initial grace year for one worker. Nonservice months protect the full retirement benefit. Deductions in other pre-FRA entitlement months are limited to annual excess earnings. Actual payment timing and FRA recomputation require a separate estimate."

// RetirementGraceMonth explains the protection decision for this entitlement month.
type RetirementGraceMonth struct {
	Established               bool   `json:"established"`
	EntitlementMonth          string `json:"entitlementMonth"`
	MonthlyExemptAmount       USD    `json:"monthlyExemptAmount"`
	MonthlyWages              USD    `json:"monthlyWages"`
	SubstantialSelfEmployment bool   `json:"substantialSelfEmployment"`
	Status                    string `json:"status"`
}

// RetirementEarningsTestLedger reconciles the selected worker's benefit before
// federal income-tax withholding. Dollar amounts use the elected calendar year.
type RetirementEarningsTestLedger struct {
	EarnerIndex         int                   `json:"earnerIndex"`
	FullRetirementMonth string                `json:"fullRetirementMonth"`
	CountableEarnings   USD                   `json:"countableEarnings"`
	ExemptAmount        USD                   `json:"exemptAmount"`
	AnnualAssessed      USD                   `json:"annualAssessed"`
	GrossEntitlement    USD                   `json:"grossEntitlement"`
	WorkWithholding     USD                   `json:"workWithholding"`
	BenefitsPaid        USD                   `json:"benefitsPaid"`
	Scope               string                `json:"scope"`
	GraceYear           *RetirementGraceMonth `json:"graceYear,omitempty"`
}

type rawRetirementEarningsTest struct {
	GraceYear *struct {
		Established                       bool
		EntitlementMonth, Status          string
		MonthlyExemptAmount, MonthlyWages float64
		SubstantialSelfEmployment         bool
	}
	EarnerIndex                                                                                      int
	FullRetirementMonth                                                                              string
	CountableEarnings, ExemptAmount, AnnualAssessed, GrossEntitlement, WorkWithholding, BenefitsPaid float64
}

func (r *rawRetirementEarningsTest) decode() (*RetirementEarningsTestLedger, error) {
	if r == nil {
		return nil, nil
	}
	result := RetirementEarningsTestLedger{EarnerIndex: r.EarnerIndex, FullRetirementMonth: r.FullRetirementMonth, Scope: earningsTestScope}
	if g := r.GraceYear; g != nil {
		limit, err := projectedUSD(g.MonthlyExemptAmount)
		if err != nil {
			return nil, err
		}
		wages, err := projectedUSD(g.MonthlyWages)
		if err != nil {
			return nil, err
		}
		result.GraceYear = &RetirementGraceMonth{Established: g.Established, EntitlementMonth: g.EntitlementMonth, MonthlyExemptAmount: limit, MonthlyWages: wages, SubstantialSelfEmployment: g.SubstantialSelfEmployment, Status: g.Status}
		result.Scope = graceYearScope
	}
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
