package planning

import (
	"reflect"
	"slices"
)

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
	RemainingBasis *USD                           `json:"remainingBasis,omitempty"`
	Payout         *WorkplaceRothPayoutMonth      `json:"payout,omitempty"`
	Beneficiary    *WorkplaceRothBeneficiaryMonth `json:"beneficiary,omitempty"`
	Balance        USD                            `json:"balance"`
	PreTaxBalance  USD                            `json:"preTaxBalance"`
	Employee       USD                            `json:"employee"`
	Withdrawal     USD                            `json:"withdrawal"`
}

// WorkplaceRothPayoutMonth shows the taxable and tax-free cash paid from one plan.
// RecaptureAmount can increase the additional-tax base without increasing ordinary income.
type WorkplaceRothPayoutMonth struct {
	Gross           USD `json:"gross"`
	BasisReturned   USD `json:"basisReturned"`
	TaxableEarnings USD `json:"taxableEarnings"`
	QualifiedAmount USD `json:"qualifiedAmount"`
	RecaptureAmount USD `json:"recaptureAmount"`
	PenaltyExempt   USD `json:"penaltyExempt"`
	AdditionalTax   USD `json:"additionalTax"`
	PaidToIRS       USD `json:"paidToIRS"`
	PaidToRecipient USD `json:"paidToRecipient"`
}

// WorkplaceRothBeneficiaryMonth records the inherited plan's separate distribution obligation.
type WorkplaceRothBeneficiaryMonth struct {
	TaxRecipient       string `json:"taxRecipient,omitempty"`
	RecipientID        string `json:"recipientId,omitempty"`
	ReceivedValue      *USD   `json:"receivedValue,omitempty"`
	ReceivedBasis      *USD   `json:"receivedBasis,omitempty"`
	DeathYearRequired  *USD   `json:"deathYearRequired,omitempty"`
	DeathYearSatisfied *USD   `json:"deathYearSatisfied,omitempty"`
	AnnualRequired     USD    `json:"annualRequired"`
	Satisfied          USD    `json:"satisfied"`
	DeadlineYear       int    `json:"deadlineYear,omitempty"`
}

type rawBenefitRoth struct {
	Balance, PreTaxBalance, Employee, Withdrawal float64
	RemainingBasis                               *float64
	Payout                                       *struct{ Gross, BasisReturned, TaxableEarnings, QualifiedAmount, RecaptureAmount, PenaltyExempt, AdditionalTax, PaidToIRS, PaidToRecipient float64 }
	Beneficiary                                  *struct {
		TaxRecipient, RecipientID                                           string
		ReceivedValue, ReceivedBasis, DeathYearRequired, DeathYearSatisfied *float64
		AnnualRequired, Satisfied                                           float64
		DeadlineYear                                                        int
	}
}
type rawBenefitAccount struct {
	DesignatedRoth                                                                             *rawBenefitRoth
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
			if roth.RemainingBasis != nil {
				u, err := projectedUSD(*roth.RemainingBasis)
				if err != nil {
					return nil, err
				}
				out.RemainingBasis = &u
			}
			if p := roth.Payout; p != nil {
				v := &WorkplaceRothPayoutMonth{}
				for _, f := range []struct {
					out   *USD
					input float64
				}{{&v.Gross, p.Gross}, {&v.BasisReturned, p.BasisReturned}, {&v.TaxableEarnings, p.TaxableEarnings}, {&v.QualifiedAmount, p.QualifiedAmount}, {&v.RecaptureAmount, p.RecaptureAmount}, {&v.PenaltyExempt, p.PenaltyExempt}, {&v.AdditionalTax, p.AdditionalTax}, {&v.PaidToIRS, p.PaidToIRS}, {&v.PaidToRecipient, p.PaidToRecipient}} {
					amount, err := projectedUSD(f.input)
					if err != nil {
						return nil, err
					}
					*f.out = amount
				}
				out.Payout = v
			}
			if b := roth.Beneficiary; b != nil {
				required, err := projectedUSD(b.AnnualRequired)
				if err != nil {
					return nil, err
				}
				satisfied, err := projectedUSD(b.Satisfied)
				if err != nil {
					return nil, err
				}
				out.Beneficiary = &WorkplaceRothBeneficiaryMonth{AnnualRequired: required, Satisfied: satisfied, DeadlineYear: b.DeadlineYear, TaxRecipient: b.TaxRecipient, RecipientID: b.RecipientID}
				for _, f := range []struct {
					dst    **USD
					amount *float64
				}{{&out.Beneficiary.ReceivedValue, b.ReceivedValue}, {&out.Beneficiary.ReceivedBasis, b.ReceivedBasis}, {&out.Beneficiary.DeathYearRequired, b.DeathYearRequired}, {&out.Beneficiary.DeathYearSatisfied, b.DeathYearSatisfied}} {
					if f.amount != nil {
						u, err := projectedUSD(*f.amount)
						if err != nil {
							return nil, err
						}
						*f.dst = &u
					}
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
		if !reflect.DeepEqual(l, r) {
			return false
		}
		left.DesignatedRoth, right.DesignatedRoth = nil, nil
		return left == right
	}) && slices.Equal(a.HSAContributionRoom, b.HSAContributionRoom)
}
