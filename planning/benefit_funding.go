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
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Balance    USD    `json:"balance"`
	Employee   USD    `json:"employee"`
	Employer   USD    `json:"employer"`
	Required   USD    `json:"required"`
	Qualified  USD    `json:"qualified"`
	Other      USD    `json:"other"`
	Taxable    USD    `json:"taxable"`
	Tax        USD    `json:"tax"`
	Penalty    USD    `json:"penalty"`
	CashChange USD    `json:"cashChange"`
}

type rawBenefitAccount struct {
	ID, Kind                                                                                   string
	Balance, Employee, Employer, Required, Qualified, Other, Taxable, Tax, Penalty, CashChange float64
}

func decodeBenefitFunding(raw []rawBenefitAccount, rooms []rawHSAContributionRoom) (*BenefitFunding, error) {
	funding := &BenefitFunding{Accounts: make([]BenefitAccountMonth, len(raw))}
	for i, a := range raw {
		r := &funding.Accounts[i]
		r.ID, r.Kind = a.ID, a.Kind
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
	return slices.Equal(a.Accounts, b.Accounts) && slices.Equal(a.HSAContributionRoom, b.HSAContributionRoom)
}
