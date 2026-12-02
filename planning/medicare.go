package planning

import "slices"

// MedicarePremiumFunding separates the income-related adjustments from base premiums and tax.
// Paid may pay down a prior shortfall. Unpaid is included in DebtBalance.
type MedicarePremiumFunding struct {
	Beneficiaries []MedicarePremium `json:"beneficiaries"`
	Due           USD               `json:"due"`
	Paid          USD               `json:"paid"`
	Unpaid        USD               `json:"unpaid"`
}

// MedicarePremium records only the beneficiary's enrolled parts during this period.
type MedicarePremium struct {
	PersonID     string `json:"personId"`
	FilingStatus string `json:"filingStatus"`
	TableEdition string `json:"tableEdition"`
	PremiumYear  int    `json:"premiumYear"`
	IncomeYear   int    `json:"incomeYear"`
	MAGI         USD    `json:"magi"`
	PartBMonths  int    `json:"partBMonths"`
	PartDMonths  int    `json:"partDMonths"`
	PartB        USD    `json:"partB"`
	PartD        USD    `json:"partD"`
}

type rawMedicarePremiums struct {
	Beneficiaries []struct {
		PersonID, FilingStatus, TableEdition              string
		PremiumYear, IncomeYear, PartBMonths, PartDMonths int
		MAGI, PartB, PartD                                float64
	}
	Due, Paid, Unpaid float64
}

func (raw *rawMedicarePremiums) decode() (*MedicarePremiumFunding, error) {
	if raw == nil {
		return nil, nil
	}
	r := &MedicarePremiumFunding{Beneficiaries: make([]MedicarePremium, 0, len(raw.Beneficiaries))}
	var err error
	for _, v := range []struct {
		dst *USD
		n   float64
	}{{&r.Due, raw.Due}, {&r.Paid, raw.Paid}, {&r.Unpaid, raw.Unpaid}} {
		*v.dst, err = projectedUSD(v.n)
		if err != nil {
			return nil, err
		}
	}
	for _, b := range raw.Beneficiaries {
		v := MedicarePremium{PersonID: b.PersonID, FilingStatus: b.FilingStatus, TableEdition: b.TableEdition, PremiumYear: b.PremiumYear, IncomeYear: b.IncomeYear, PartBMonths: b.PartBMonths, PartDMonths: b.PartDMonths}
		for _, item := range []struct {
			dst *USD
			n   float64
		}{{&v.MAGI, b.MAGI}, {&v.PartB, b.PartB}, {&v.PartD, b.PartD}} {
			*item.dst, err = projectedUSD(item.n)
			if err != nil {
				return nil, err
			}
		}
		r.Beneficiaries = append(r.Beneficiaries, v)
	}
	return r, nil
}

func sameMedicare(a, b *MedicarePremiumFunding) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Due == b.Due && a.Paid == b.Paid && a.Unpaid == b.Unpaid && slices.Equal(a.Beneficiaries, b.Beneficiaries)
}
