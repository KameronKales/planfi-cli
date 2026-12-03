package planning

import "slices"

// BenefitFunding reconciles employer-plan and HSA balances with household cash.
type BenefitFunding struct {
	Accounts            []BenefitAccountMonth `json:"accounts"`
	HSAContributionRoom []HSAContributionRoom `json:"hsaContributionRoom,omitempty"`
}

// HSAContributionRoom gives one spouse's annual ceiling and all dated deposits through this row.
type HSAContributionRoom struct {
	OwnerID     string `json:"ownerId"`
	Year        int    `json:"year"`
	Limit       USD    `json:"limit"`
	Contributed USD    `json:"contributed"`
	Remaining   USD    `json:"remaining"`
}

type rawHSAContributionRoom struct {
	OwnerID                       string
	Year                          int
	Limit, Contributed, Remaining float64
}

// BenefitAccountMonth reports closing principal and this period's cash flows.
type BenefitAccountMonth struct {
	// DesignatedRoth is a breakdown within Balance for one workplace plan.
	DesignatedRoth *DesignatedRothMonth `json:"designatedRoth,omitempty"`
	ID             string               `json:"id"`
	Kind           string               `json:"kind"`
	Balance        USD                  `json:"balance"`
	Employee       USD                  `json:"employee"`
	Employer       USD                  `json:"employer"`
	Required       USD                  `json:"required"`
	Qualified      USD                  `json:"qualified"`
	Other          USD                  `json:"other"`
	Taxable        USD                  `json:"taxable"`
	Tax            USD                  `json:"tax"`
	Penalty        USD                  `json:"penalty"`
	CashChange     USD                  `json:"cashChange"`
}

// DesignatedRothMonth reconciles the Roth and pre-tax portions of an employer plan.
type DesignatedRothMonth struct {
	Balance       USD `json:"balance"`
	PreTaxBalance USD `json:"preTaxBalance"`
	Employee      USD `json:"employee"`
	Withdrawal    USD `json:"withdrawal"`
}

type rawBenefitAccount struct {
	DesignatedRoth                                                                             *struct{ Balance, PreTaxBalance, Employee, Withdrawal float64 }
	ID, Kind                                                                                   string
	Balance, Employee, Employer, Required, Qualified, Other, Taxable, Tax, Penalty, CashChange float64
}

func decodeBenefitFunding(raw []rawBenefitAccount, rooms []rawHSAContributionRoom) (*BenefitFunding, error) {
	funding := &BenefitFunding{Accounts: make([]BenefitAccountMonth, len(raw))}
	for i, a := range raw {
		r := &funding.Accounts[i]
		r.ID, r.Kind = a.ID, a.Kind
		if roth := a.DesignatedRoth; roth != nil {
			out := DesignatedRothMonth{}
			for _, field := range []struct {
				dst *USD
				n   float64
			}{{&out.Balance, roth.Balance}, {&out.PreTaxBalance, roth.PreTaxBalance}, {&out.Employee, roth.Employee}, {&out.Withdrawal, roth.Withdrawal}} {
				var err error
				*field.dst, err = projectedUSD(field.n)
				if err != nil {
					return nil, err
				}
			}
			r.DesignatedRoth = &out
		}
		for _, field := range []struct {
			out    *USD
			amount float64
		}{
			{&r.Balance, a.Balance}, {&r.Employee, a.Employee}, {&r.Employer, a.Employer},
			{&r.Required, a.Required}, {&r.Qualified, a.Qualified}, {&r.Other, a.Other},
			{&r.Taxable, a.Taxable}, {&r.Tax, a.Tax}, {&r.Penalty, a.Penalty}, {&r.CashChange, a.CashChange},
		} {
			var err error
			*field.out, err = projectedUSD(field.amount)
			if err != nil {
				return nil, err
			}
		}
	}
	for _, raw := range rooms {
		room := HSAContributionRoom{OwnerID: raw.OwnerID, Year: raw.Year}
		var err error
		if room.Limit, err = projectedUSD(raw.Limit); err != nil {
			return nil, err
		}
		if room.Contributed, err = projectedUSD(raw.Contributed); err != nil {
			return nil, err
		}
		if room.Remaining, err = projectedUSD(raw.Remaining); err != nil {
			return nil, err
		}
		funding.HSAContributionRoom = append(funding.HSAContributionRoom, room)
	}
	return funding, nil
}

func sameBenefitFunding(a, b *BenefitFunding) bool {
	if a == nil || b == nil {
		return a == b
	}
	return slices.EqualFunc(a.Accounts, b.Accounts, func(left, right BenefitAccountMonth) bool {
		l, r := left.DesignatedRoth, right.DesignatedRoth
		if (l == nil) != (r == nil) || (l != nil && *l != *r) {
			return false
		}
		left.DesignatedRoth, right.DesignatedRoth = nil, nil
		return left == right
	}) && slices.Equal(a.HSAContributionRoom, b.HSAContributionRoom)
}
