package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/planwire"
)

// MonthBalance uses month 0 for opening balances and month N for the Nth projection.
type MonthBalance struct {
	// ReimbursementReceivable is an outstanding noncash asset, held at face value.
	ReimbursementReceivable *USD `json:"reimbursementReceivable,omitempty"`
	// BrokerageCash is included in brokerage assets. It is separate from Cash.
	BrokerageCash       *USD                       `json:"brokerageCash,omitempty"`
	RestrictedEscrow    *USD                       `json:"restrictedEscrow,omitempty"`
	MarketplacePremiums *MarketplacePremiumFunding `json:"marketplacePremiums,omitempty"`
	WorkplaceStateTax   *WorkplaceStateFunding     `json:"workplaceStateTax,omitempty"`
	MedicarePremiums    *MedicarePremiumFunding    `json:"medicarePremiums,omitempty"`
	Benefits            *BenefitFunding            `json:"benefits,omitempty"`
	RMD                 *DistributionFunding       `json:"rmd,omitempty"`
	Month               int                        `json:"month"`
	NetWorth            USD                        `json:"netWorth"`
	LiquidNetWorth      USD                        `json:"liquidNetWorth"`
	Cash                USD                        `json:"cash"`
	// DebtBalance includes property mortgages, other modeled debts and unpaid move tax.
	DebtBalance USD `json:"debtBalance"`
	// MortgageArrears is the past-due portion already included in DebtBalance.
	MortgageArrears          USD                        `json:"mortgageArrears"`
	PrivateMortgageInsurance []MortgageInsurancePayment `json:"privateMortgageInsurance,omitempty"`
	// DebtService records this period’s funding of modeled installment and revolving debts.
	DebtService DebtService `json:"debtService"`
	// PurchaseLoans lists financed purchases from closing onward, including paid-off loans.
	PurchaseLoans      []PurchaseLoan  `json:"purchaseLoans"`
	RetirementSpending SpendingFunding `json:"retirementSpending"`
	// WorkingCareSpending is the working share of explicitly modeled care costs and policy premiums.
	WorkingCareSpending SpendingFunding `json:"workingCareSpending"`
}

// DistributionFunding reconciles a month of separately modeled traditional IRA assets.
// OwnerIRABasis reconciles projected Form 8606 amounts for one owner.
type OwnerIRABasis struct {
	OwnerID    string `json:"ownerId"`
	Taxable    USD    `json:"taxable"`
	Nontaxable USD    `json:"nontaxable"`
	Remaining  USD    `json:"remaining"`
}
type RothAccountMonth struct {
	ID       string `json:"id"`
	Balance  USD    `json:"balance"`
	Credited USD    `json:"credited"`
}

// SocialSecurityTaxLedger reports current-month cash and full-year tax assumptions.
type SocialSecurityTaxLedger struct {
	ReductionFactorAdjustment *ReductionFactorAdjustmentLedger `json:"reductionFactorAdjustment,omitempty"`
	EarningsTest              *RetirementEarningsTestLedger    `json:"earningsTest,omitempty"`
	GrossBenefits             USD                              `json:"grossBenefits"`
	Withholding               USD                              `json:"withholding"`
	AnnualBenefits            USD                              `json:"annualBenefits"`
	ProvisionalIncome         USD                              `json:"provisionalIncome"`
	TaxableBenefits           USD                              `json:"taxableBenefits"`
}

// OrdinaryIncomeTax reports the opted-in income stream. Liability is recognized
// in December; TotalLiability includes the incremental ordinary tax on IRA and workplace/HSA distributions.
// UnpaidBalance is included in household DebtBalance.
type OrdinaryIncomeTax struct {
	SocialSecurity    *SocialSecurityTaxLedger `json:"socialSecurity,omitempty"`
	IncomeBasis       string                   `json:"incomeBasis"`
	Gross             USD                      `json:"gross"`
	Withholding       USD                      `json:"withholding"`
	NetIncome         USD                      `json:"netIncome"`
	BaselineLiability USD                      `json:"baselineLiability"`
	TotalLiability    USD                      `json:"totalLiability"`
	SettlementPaid    USD                      `json:"settlementPaid"`
	Refund            USD                      `json:"refund"`
	UnpaidBalance     USD                      `json:"unpaidBalance"`
}

// AccountSpendingDraw reconciles a selected account's gross, tax and cash used for spending.
// RothDrawTaxation reports the regular contribution and federal tax components of a
// named Roth IRA withdrawal. RemainingOwnerBasis is measured after this source draws.
type RothDrawTaxation struct {
	Exceptions            []RothExceptionApplication `json:"exceptions,omitempty"`
	FirstHomeLifetimeUsed *USD                       `json:"firstHomeLifetimeUsed,omitempty"`
	ConversionLayers      []RothConversionDraw       `json:"conversionLayers,omitempty"`
	RegularContributions  USD                        `json:"regularContributions"`
	TaxableEarnings       USD                        `json:"taxableEarnings"`
	OrdinaryTax           USD                        `json:"ordinaryTax"`
	AdditionalTax         USD                        `json:"additionalTax"`
	RemainingOwnerBasis   USD                        `json:"remainingOwnerBasis"`
}

// RothExceptionApplication identifies qualified-distribution dollars separately
// from otherwise penalized dollars covered by a documented exception.
type RothExceptionApplication struct {
	Code                  string `json:"code"`
	Year                  int    `json:"year"`
	Month                 int    `json:"month"`
	EventID               string `json:"eventId,omitempty"`
	QualifiedDistribution USD    `json:"qualifiedDistribution"`
	PenaltyExempt         USD    `json:"penaltyExempt"`
	RemainingEligible     USD    `json:"remainingEligible"`
}

// RothConversionDraw reports principal classified by its original conversion
// tax year. RecapturePrincipal is included in PreviouslyTaxable.
type RothConversionDraw struct {
	Year                 int `json:"year"`
	PreviouslyTaxable    USD `json:"previouslyTaxable"`
	PreviouslyNontaxable USD `json:"previouslyNontaxable"`
	RecapturePrincipal   USD `json:"recapturePrincipal"`
	RemainingTaxable     USD `json:"remainingTaxable"`
	RemainingNontaxable  USD `json:"remainingNontaxable"`
}

type AccountSpendingDraw struct {
	RothTaxation *RothDrawTaxation `json:"rothTaxation,omitempty"`
	AccountID    string            `json:"accountId"`
	OwnerID      string            `json:"ownerId"`
	Kind         string            `json:"kind"`
	Gross        USD               `json:"gross"`
	FederalTax   USD               `json:"federalTax"`
	Net          USD               `json:"net"`
}

type DistributionFunding struct {
	QualifiedCharitablePayments []CharitablePayment   `json:"qualifiedCharitablePayments,omitempty"`
	QualifiedCharitableYearMAGI *USD                  `json:"qualifiedCharitableYearMagi,omitempty"`
	OrderedDraws                []AccountSpendingDraw `json:"orderedDraws,omitempty"`
	IncomeTax                   *OrdinaryIncomeTax    `json:"incomeTax,omitempty"`
	RothAccounts                []RothAccountMonth    `json:"rothAccounts,omitempty"`
	Converted                   USD                   `json:"converted,omitzero"`
	Unconverted                 USD                   `json:"unconverted,omitzero"`
	ConversionTaxFromCash       USD                   `json:"conversionTaxFromCash,omitzero"`
	Basis                       []OwnerIRABasis       `json:"basis,omitempty"`
	// TaxTreatment identifies the fixed federal assumptions used in the payment year.
	TaxTreatment string `json:"taxTreatment"`
	// Obligations reports each elected account's amounts by distribution year.
	// Applied includes withdrawals already counted in Gross or VoluntaryWithdrawal.
	Obligations           []RMDObligation          `json:"obligations,omitempty"`
	CalendarYear          int                      `json:"calendarYear"`
	Accounts              []RetirementAccountMonth `json:"accounts"`
	GrossToday            USD                      `json:"grossToday"`
	VoluntaryWithdrawal   USD                      `json:"voluntaryWithdrawal"`
	UnmetWithdrawalTarget USD                      `json:"unmetWithdrawalTarget"`
	EmployeeContribution  USD                      `json:"employeeContribution"`
	EmployerContribution  USD                      `json:"employerContribution"`
	AccountBalance        USD                      `json:"accountBalance"`
	Gross                 USD                      `json:"gross"`
	FederalTax            USD                      `json:"federalTax"`
	Spending              USD                      `json:"spending"`
	CashDeposit           USD                      `json:"cashDeposit"`
}

// RMDObligation reconciles the annual requirement with actual distributions.
type RMDObligation struct {
	AccountIndex     int    `json:"accountIndex"`
	DistributionYear int    `json:"distributionYear"`
	DueDate          string `json:"dueDate"`   // Federal deadline (YYYY-MM-DD).
	Amount           USD    `json:"amount"`    // Fixed from the prior December balance.
	Applied          USD    `json:"applied"`   // Withdrawals credited during the reported period.
	Remaining        USD    `json:"remaining"` // Unpaid at period end, including overdue amounts.
}

// RMDDetermination records the annual living-owner calculation separately from when it is paid.
type RMDDetermination struct {
	Table                 string  `json:"table"` // IRS Publication 590-B, Appendix B, II or III.
	Divisor               float64 `json:"divisor"`
	BeneficiaryAssumption string  `json:"beneficiaryAssumption"`
	RequiredGross         USD     `json:"requiredGross"`
}

// RetirementAccountMonth reports end-of-month traditional balances and gross flows.
type RetirementAccountMonth struct {
	Determination        *RMDDetermination `json:"determination,omitempty"`
	AccountIndex         int               `json:"accountIndex"`
	ID                   string            `json:"id,omitempty"`
	BirthYear            int               `json:"birthYear"`
	Age                  int               `json:"age"`
	AccountBalance       USD               `json:"accountBalance"`
	EmployeeContribution USD               `json:"employeeContribution"`
	EmployerContribution USD               `json:"employerContribution"`
	Gross                USD               `json:"gross"`
	GrossToday           USD               `json:"grossToday"`
	VoluntaryWithdrawal  USD               `json:"voluntaryWithdrawal"`
}

func equalIncomeTax(a, b *OrdinaryIncomeTax) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, y := *a, *b
	xs, ys := x.SocialSecurity, y.SocialSecurity
	x.SocialSecurity, y.SocialSecurity = nil, nil
	if x != y || xs == nil || ys == nil {
		return x == y && xs == ys
	}
	s, t := *xs, *ys
	xarf, yarf := s.ReductionFactorAdjustment, t.ReductionFactorAdjustment
	if xarf != yarf && (xarf == nil || yarf == nil || *xarf != *yarf) {
		return false
	}
	s.ReductionFactorAdjustment, t.ReductionFactorAdjustment = nil, nil
	u, v := s.EarningsTest, t.EarningsTest
	s.EarningsTest, t.EarningsTest = nil, nil
	if s != t || u == nil || v == nil {
		return s == t && u == v
	}
	aWork, bWork := *u, *v
	g, h := aWork.GraceYear, bWork.GraceYear
	aWork.GraceYear, bWork.GraceYear = nil, nil
	return aWork == bWork && (g == h || g != nil && h != nil && *g == *h)
}

func sameRetirementAccount(a, b RetirementAccountMonth) bool {
	x, y := a.Determination, b.Determination
	a.Determination, b.Determination = nil, nil
	return a == b && (x == y || x != nil && y != nil && *x == *y)
}

func sameSpendingDraw(a, b AccountSpendingDraw) bool {
	x, y := a.RothTaxation, b.RothTaxation
	a.RothTaxation, b.RothTaxation = nil, nil
	if a != b || x == nil || y == nil {
		return a == b && x == y
	}
	sameHome := x.FirstHomeLifetimeUsed == y.FirstHomeLifetimeUsed ||
		x.FirstHomeLifetimeUsed != nil && y.FirstHomeLifetimeUsed != nil && *x.FirstHomeLifetimeUsed == *y.FirstHomeLifetimeUsed
	return sameHome && x.RegularContributions == y.RegularContributions && x.TaxableEarnings == y.TaxableEarnings && x.OrdinaryTax == y.OrdinaryTax && x.AdditionalTax == y.AdditionalTax && x.RemainingOwnerBasis == y.RemainingOwnerBasis && slices.Equal(x.ConversionLayers, y.ConversionLayers) && slices.Equal(x.Exceptions, y.Exceptions)
}

func sameDistribution(a, b *DistributionFunding) bool {
	if a == nil || b == nil {
		return a == b
	}
	if !slices.Equal(a.QualifiedCharitablePayments, b.QualifiedCharitablePayments) || !sameGiftMAGI(a.QualifiedCharitableYearMAGI, b.QualifiedCharitableYearMAGI) || !equalIncomeTax(a.IncomeTax, b.IncomeTax) {
		return false
	}
	return slices.EqualFunc(a.OrderedDraws, b.OrderedDraws, sameSpendingDraw) && slices.Equal(a.RothAccounts, b.RothAccounts) && a.Converted == b.Converted && a.Unconverted == b.Unconverted && a.ConversionTaxFromCash == b.ConversionTaxFromCash && slices.Equal(a.Basis, b.Basis) && a.TaxTreatment == b.TaxTreatment && a.CalendarYear == b.CalendarYear && a.AccountBalance == b.AccountBalance &&
		a.Gross == b.Gross && a.GrossToday == b.GrossToday && a.VoluntaryWithdrawal == b.VoluntaryWithdrawal &&
		a.UnmetWithdrawalTarget == b.UnmetWithdrawalTarget && a.EmployeeContribution == b.EmployeeContribution &&
		a.EmployerContribution == b.EmployerContribution && a.FederalTax == b.FederalTax &&
		a.Spending == b.Spending && a.CashDeposit == b.CashDeposit && slices.EqualFunc(a.Accounts, b.Accounts, sameRetirementAccount) && slices.Equal(a.Obligations, b.Obligations)
}

// DebtService reports end-of-period balances and cash flows for modeled consumer debts.
// Paid includes ExtraPaid. Arrears are already included in Balance, and Balance in DebtBalance.
type DebtService struct {
	Balance   USD `json:"balance"`
	Paid      USD `json:"paid"`
	ExtraPaid USD `json:"extraPaid"`
	Interest  USD `json:"interest"`
	Arrears   USD `json:"arrears"`
}

// PurchaseLoan identifies a financed lifestyle goal in the plan.
type PurchaseLoan struct {
	GoalID  string `json:"goalId"`
	Name    string `json:"name"`
	Balance USD    `json:"balance"`
	Arrears USD    `json:"arrears"`
}

// Equal compares the reported balances and each purchase loan in plan order.
func (r MonthBalance) Equal(other MonthBalance) bool {
	return slices.Equal(r.PrivateMortgageInsurance, other.PrivateMortgageInsurance) && sameMarketplace(r.MarketplacePremiums, other.MarketplacePremiums) && sameWorkplaceState(r.WorkplaceStateTax, other.WorkplaceStateTax) && sameMedicare(r.MedicarePremiums, other.MedicarePremiums) && sameBenefitFunding(r.Benefits, other.Benefits) && sameDistribution(r.RMD, other.RMD) && r.Month == other.Month && r.NetWorth == other.NetWorth &&
		r.LiquidNetWorth == other.LiquidNetWorth && r.Cash == other.Cash &&
		(r.ReimbursementReceivable == nil) == (other.ReimbursementReceivable == nil) && escrowCents(r.ReimbursementReceivable) == escrowCents(other.ReimbursementReceivable) &&
		(r.BrokerageCash == nil) == (other.BrokerageCash == nil) && escrowCents(r.BrokerageCash) == escrowCents(other.BrokerageCash) &&
		(r.RestrictedEscrow == nil) == (other.RestrictedEscrow == nil) && escrowCents(r.RestrictedEscrow) == escrowCents(other.RestrictedEscrow) && r.DebtService == other.DebtService && r.DebtBalance == other.DebtBalance && r.MortgageArrears == other.MortgageArrears && r.RetirementSpending == other.RetirementSpending && r.WorkingCareSpending == other.WorkingCareSpending && slices.Equal(r.PurchaseLoans, other.PurchaseLoans)
}

type forecastReportRow struct {
	MortgageInsurance         []rawMortgageInsurance        `json:"privateMortgageInsurance"`
	ReductionFactorAdjustment *rawReductionFactorAdjustment `json:"reductionFactorAdjustment"`
	EarningsTest              *rawRetirementEarningsTest    `json:"retirementEarningsTest"`
	MarketplacePremiums       *rawMarketplace               `json:"marketplacePremiums"`
	Gifts                     []charitablePaymentRow        `json:"rmdCharitablePayments"`
	GiftYearMAGI              *float64                      `json:"rmdCharitableYearMagi"`
	WorkplaceStateTax         *rawWorkplaceState            `json:"workplaceStateTax"`
	MedicarePremiums          *rawMedicarePremiums          `json:"medicarePremiums"`
	OrderedDraws              []struct {
		AccountID, OwnerID, Kind string
		Gross, FederalTax, Net   float64
		RothTaxation             *struct {
			FirstHomeLifetimeUsed *float64
			Exceptions            []struct {
				Code, EventID                                           string
				Year, Month                                             int
				QualifiedDistribution, PenaltyExempt, RemainingEligible float64
			}
			RegularContributions, TaxableEarnings, OrdinaryTax, AdditionalTax, RemainingOwnerBasis float64
			ConversionLayers                                                                       []struct {
				Year                                                                                               int
				PreviouslyTaxable, PreviouslyNontaxable, RecapturePrincipal, RemainingTaxable, RemainingNontaxable float64
			}
		}
	} `json:"rmdOrderedDraws"`
	Benefits     []rawBenefitAccount      `json:"benefitAccounts"`
	HSARoom      []rawHSAContributionRoom `json:"hsaContributionRoom"`
	RothAccounts []struct {
		ID                string
		Balance, Credited float64
	} `json:"rmdRothAccounts"`
	RMDBasis []struct {
		OwnerID                        string
		Taxable, Nontaxable, Remaining float64
	} `json:"rmdBasis"`
	RMDIncomeBasis  string              `json:"rmdIncomeBasis"`
	RMDTaxTreatment string              `json:"rmdTaxTreatment"`
	Numeric         map[string]*float64 `json:"_num"`
	RMDObligations  []struct {
		AccountIndex, DistributionYear int
		DueDate                        string
		Amount, Applied, Remaining     float64
	} `json:"rmdObligations"`
	RMDAccounts []struct {
		Determination *struct {
			Table, BeneficiaryAssumption string
			Divisor, RequiredGross       float64
		}
		AccountIndex, BirthYear, Age                                                                       int
		ID                                                                                                 string
		AccountBalance, EmployeeContribution, EmployerContribution, Gross, GrossToday, VoluntaryWithdrawal float64
	} `json:"rmdAccounts"`
	Properties []struct {
		Mortgage *float64 `json:"mortgageBalance"`
		Arrears  float64  `json:"mortgageArrears"`
	} `json:"propertyDetails"`
	Goals []struct {
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		Outstanding *float64 `json:"outstandingLoan"`
		Arrears     float64  `json:"loanArrears"`
	} `json:"lifestyleGoalDetails"`
}

func (row forecastReportRow) monthBalance(index int) (MonthBalance, error) {
	result, err := balances(row.Numeric, index)
	if err != nil {
		return MonthBalance{}, err
	}
	result.MarketplacePremiums, err = row.MarketplacePremiums.decode()
	if err != nil {
		return MonthBalance{}, err
	}
	if n := row.Numeric["reimbursementReceivable"]; n != nil {
		a, e := projectedUSD(*n)
		if e != nil {
			return MonthBalance{}, e
		}
		result.ReimbursementReceivable = &a
	}
	if n := row.Numeric["brokerageCash"]; n != nil {
		a, err := projectedUSD(*n)
		if err != nil {
			return MonthBalance{}, err
		}
		result.BrokerageCash = &a
	}
	if n := row.Numeric["restrictedEscrow"]; n != nil {
		a, e := projectedUSD(*n)
		if e != nil {
			return MonthBalance{}, e
		}
		result.RestrictedEscrow = &a
	}
	result.MedicarePremiums, err = row.MedicarePremiums.decode()
	if err != nil {
		return MonthBalance{}, err
	}
	result.WorkplaceStateTax, err = row.WorkplaceStateTax.decode()
	if err != nil {
		return MonthBalance{}, err
	}
	if len(row.Benefits) > 0 {
		result.Benefits, err = decodeBenefitFunding(row.Benefits, row.HSARoom)
		if err != nil {
			return MonthBalance{}, err
		}
	}
	if row.Numeric["rmdAccountBalance"] != nil {
		flow := &DistributionFunding{TaxTreatment: row.RMDTaxTreatment}
		if year := row.Numeric["rmdCalendarYear"]; year != nil {
			flow.CalendarYear = int(*year)
		} else {
			return MonthBalance{}, errors.New("missing RMD calendar year")
		}
		for key, dst := range map[string]*USD{"rmdAccountBalance": &flow.AccountBalance, "rmdGrossToday": &flow.GrossToday,
			"rmdVoluntaryWithdrawal": &flow.VoluntaryWithdrawal, "rmdUnmetWithdrawalTarget": &flow.UnmetWithdrawalTarget,
			"rmdEmployeeContribution": &flow.EmployeeContribution, "rmdEmployerContribution": &flow.EmployerContribution, "rmdGross": &flow.Gross, "rmdFederalTax": &flow.FederalTax, "rmdSpending": &flow.Spending, "rmdCashDeposit": &flow.CashDeposit} {
			*dst, err = rowMoney(row.Numeric, key)
			if err != nil {
				return MonthBalance{}, err
			}
		}
		if row.Numeric["incomeGross"] != nil {
			funding := OrdinaryIncomeTax{IncomeBasis: row.RMDIncomeBasis}
			for key, dst := range map[string]*USD{
				"incomeGross": &funding.Gross, "incomeWithheld": &funding.Withholding, "incomeNet": &funding.NetIncome,
				"incomeBaselineLiability": &funding.BaselineLiability, "incomeTotalLiability": &funding.TotalLiability,
				"incomeSettlementPaid": &funding.SettlementPaid, "incomeRefund": &funding.Refund, "incomeTaxUnpaid": &funding.UnpaidBalance,
			} {
				*dst, err = rowMoney(row.Numeric, key)
				if err != nil {
					return MonthBalance{}, err
				}
			}
			if row.Numeric["ssGrossBenefits"] != nil {
				var ss SocialSecurityTaxLedger
				for key, dst := range map[string]*USD{"ssGrossBenefits": &ss.GrossBenefits, "ssWithholding": &ss.Withholding, "ssAnnualBenefits": &ss.AnnualBenefits, "ssProvisionalIncome": &ss.ProvisionalIncome, "ssTaxableBenefits": &ss.TaxableBenefits} {
					if *dst, err = rowMoney(row.Numeric, key); err != nil {
						return MonthBalance{}, err
					}
				}
				if ss.EarningsTest, err = row.EarningsTest.decode(); err != nil {
					return MonthBalance{}, err
				}
				funding.SocialSecurity = &ss
				if ss.ReductionFactorAdjustment, err = row.ReductionFactorAdjustment.decode(); err != nil {
					return MonthBalance{}, err
				}
				if ss.ReductionFactorAdjustment != nil && ss.EarningsTest != nil {
					ss.EarningsTest.Scope = reductionFactorScope
				}
			}
			flow.IncomeTax = &funding
		}
		if err := row.decodeCharitablePayments(flow); err != nil {
			return MonthBalance{}, err
		}
		for _, raw := range row.OrderedDraws {
			o := AccountSpendingDraw{AccountID: raw.AccountID, OwnerID: raw.OwnerID, Kind: raw.Kind}
			if o.Gross, err = projectedUSD(raw.Gross); err != nil {
				return MonthBalance{}, err
			}
			if o.FederalTax, err = projectedUSD(raw.FederalTax); err != nil {
				return MonthBalance{}, err
			}
			if o.Net, err = projectedUSD(raw.Net); err != nil {
				return MonthBalance{}, err
			}
			if values := raw.RothTaxation; values != nil {
				tax := RothDrawTaxation{}
				for _, item := range []struct {
					out     *USD
					dollars float64
				}{
					{&tax.RegularContributions, values.RegularContributions}, {&tax.TaxableEarnings, values.TaxableEarnings},
					{&tax.OrdinaryTax, values.OrdinaryTax}, {&tax.AdditionalTax, values.AdditionalTax}, {&tax.RemainingOwnerBasis, values.RemainingOwnerBasis},
				} {
					if *item.out, err = projectedUSD(item.dollars); err != nil {
						return MonthBalance{}, err
					}
				}
				if values.FirstHomeLifetimeUsed != nil {
					amount, err := projectedUSD(*values.FirstHomeLifetimeUsed)
					if err != nil {
						return MonthBalance{}, err
					}
					tax.FirstHomeLifetimeUsed = &amount
				}
				for _, e := range values.Exceptions {
					use := RothExceptionApplication{Code: e.Code, Year: e.Year, Month: e.Month, EventID: e.EventID}
					for _, pair := range []struct {
						out     *USD
						dollars float64
					}{{&use.QualifiedDistribution, e.QualifiedDistribution}, {&use.PenaltyExempt, e.PenaltyExempt}, {&use.RemainingEligible, e.RemainingEligible}} {
						if *pair.out, err = projectedUSD(pair.dollars); err != nil {
							return MonthBalance{}, err
						}
					}
					tax.Exceptions = append(tax.Exceptions, use)
				}
				for _, rawLayer := range values.ConversionLayers {
					layer := RothConversionDraw{Year: rawLayer.Year}
					for _, v := range []struct {
						out    *USD
						amount float64
					}{{&layer.PreviouslyTaxable, rawLayer.PreviouslyTaxable}, {&layer.PreviouslyNontaxable, rawLayer.PreviouslyNontaxable}, {&layer.RecapturePrincipal, rawLayer.RecapturePrincipal}, {&layer.RemainingTaxable, rawLayer.RemainingTaxable}, {&layer.RemainingNontaxable, rawLayer.RemainingNontaxable}} {
						if *v.out, err = projectedUSD(v.amount); err != nil {
							return MonthBalance{}, err
						}
					}
					tax.ConversionLayers = append(tax.ConversionLayers, layer)
				}
				o.RothTaxation = &tax
			}
			flow.OrderedDraws = append(flow.OrderedDraws, o)
		}
		for _, raw := range row.RothAccounts {
			item := RothAccountMonth{ID: raw.ID}
			if item.Balance, err = projectedUSD(raw.Balance); err != nil {
				return MonthBalance{}, err
			}
			if item.Credited, err = projectedUSD(raw.Credited); err != nil {
				return MonthBalance{}, err
			}
			flow.RothAccounts = append(flow.RothAccounts, item)
		}
		if len(flow.RothAccounts) > 0 {
			for key, dst := range map[string]*USD{"rothConverted": &flow.Converted, "rothUnconverted": &flow.Unconverted, "rothTaxFromCash": &flow.ConversionTaxFromCash} {
				*dst, err = rowMoney(row.Numeric, key)
				if err != nil {
					return MonthBalance{}, err
				}
			}
		}
		for _, raw := range row.RMDBasis {
			o := OwnerIRABasis{OwnerID: raw.OwnerID}
			for _, field := range []struct {
				dst    *USD
				amount float64
			}{{&o.Taxable, raw.Taxable}, {&o.Nontaxable, raw.Nontaxable}, {&o.Remaining, raw.Remaining}} {
				*field.dst, err = projectedUSD(field.amount)
				if err != nil {
					return MonthBalance{}, err
				}
			}
			flow.Basis = append(flow.Basis, o)
		}
		flow.Accounts = make([]RetirementAccountMonth, len(row.RMDAccounts))
		for i, raw := range row.RMDAccounts {
			owner := &flow.Accounts[i]
			if d := raw.Determination; d != nil {
				gross, err := projectedUSD(d.RequiredGross)
				if err != nil {
					return MonthBalance{}, err
				}
				owner.Determination = &RMDDetermination{Table: d.Table, Divisor: d.Divisor, BeneficiaryAssumption: d.BeneficiaryAssumption, RequiredGross: gross}
			}
			owner.AccountIndex, owner.ID, owner.BirthYear, owner.Age = raw.AccountIndex, raw.ID, raw.BirthYear, raw.Age
			for _, field := range []struct {
				dst    *USD
				amount float64
			}{
				{&owner.AccountBalance, raw.AccountBalance}, {&owner.Gross, raw.Gross}, {&owner.GrossToday, raw.GrossToday},
				{&owner.EmployeeContribution, raw.EmployeeContribution}, {&owner.EmployerContribution, raw.EmployerContribution},
				{&owner.VoluntaryWithdrawal, raw.VoluntaryWithdrawal},
			} {
				*field.dst, err = projectedUSD(field.amount)
				if err != nil {
					return MonthBalance{}, fmt.Errorf("rmd account %d: %w", i, err)
				}
			}
		}
		for _, raw := range row.RMDObligations {
			o := RMDObligation{AccountIndex: raw.AccountIndex, DistributionYear: raw.DistributionYear, DueDate: raw.DueDate}
			for _, v := range []struct {
				dst    *USD
				amount float64
			}{{&o.Amount, raw.Amount}, {&o.Applied, raw.Applied}, {&o.Remaining, raw.Remaining}} {
				*v.dst, err = projectedUSD(v.amount)
				if err != nil {
					return MonthBalance{}, fmt.Errorf("rmd obligation %d: %w", o.DistributionYear, err)
				}
			}
			flow.Obligations = append(flow.Obligations, o)
		}
		result.RMD = flow
	}
	debt := row.Numeric["debtBalance"]
	if debt == nil {
		return MonthBalance{}, errors.New("missing debt balance")
	}
	total := *debt
	arrears := 0.0
	for _, premium := range row.MortgageInsurance {
		v, err := premium.typed()
		if err != nil {
			return MonthBalance{}, err
		}
		result.PrivateMortgageInsurance = append(result.PrivateMortgageInsurance, v)
		arrears += premium.UnpaidPremium
	}
	for _, property := range row.Properties {
		if property.Mortgage == nil {
			return MonthBalance{}, errors.New("missing property mortgage balance")
		}
		total += *property.Mortgage
		arrears += property.Arrears
	}
	result.MortgageArrears, err = projectedUSD(arrears)
	if err != nil {
		return MonthBalance{}, fmt.Errorf("mortgage arrears: %w", err)
	}
	result.DebtBalance, err = projectedUSD(total)
	if err != nil {
		return MonthBalance{}, fmt.Errorf("debt balance: %w", err)
	}
	for _, field := range []struct {
		key    string
		output *USD
	}{
		{"installmentDebtBalance", &result.DebtService.Balance},
		{"debtPayments", &result.DebtService.Paid},
		{"debtExtraPayments", &result.DebtService.ExtraPaid},
		{"installmentDebtInterest", &result.DebtService.Interest},
		{"installmentDebtArrears", &result.DebtService.Arrears},
	} {
		if value := row.Numeric[field.key]; value != nil {
			*field.output, err = projectedUSD(*value)
			if err != nil {
				return MonthBalance{}, fmt.Errorf("%s: %w", field.key, err)
			}
		}
	}
	result.PurchaseLoans = make([]PurchaseLoan, 0, len(row.Goals))
	for _, goal := range row.Goals {
		if goal.Outstanding == nil {
			continue
		}
		balance, err := projectedUSD(*goal.Outstanding)
		if err != nil {
			return MonthBalance{}, fmt.Errorf("purchase %q: %w", goal.ID, err)
		}
		arrears, err := projectedUSD(goal.Arrears)
		if err != nil {
			return MonthBalance{}, fmt.Errorf("purchase %q arrears: %w", goal.ID, err)
		}
		result.PurchaseLoans = append(result.PurchaseLoans, PurchaseLoan{GoalID: goal.ID, Name: goal.Name, Balance: balance, Arrears: arrears})
	}
	result.RetirementSpending, err = row.spending("requiredRetirementSpending", "unfundedRetirementSpending", "retirementCashDraw")
	if err != nil {
		return MonthBalance{}, err
	}
	result.WorkingCareSpending, err = row.spending("requiredWorkingCareSpending", "unfundedWorkingCareSpending", "workingCareCashDraw")
	if err != nil {
		return MonthBalance{}, err
	}
	return result, nil
}

func (row forecastReportRow) spending(required, unmet, cashDrawKey string) (SpendingFunding, error) {
	var funding SpendingFunding
	var err error
	funding.Required, err = rowMoney(row.Numeric, required)
	if err != nil {
		return SpendingFunding{}, err
	}
	if short := row.Numeric[unmet]; short != nil {
		funding.Unmet, err = projectedUSD(*short)
		if err != nil {
			return SpendingFunding{}, err
		}
	}
	funding.Funded = USDFromCents(funding.Required.cents - funding.Unmet.cents)
	if draw := row.Numeric[cashDrawKey]; draw != nil {
		cashDraw, err := projectedUSD(*draw)
		if err != nil {
			return SpendingFunding{}, err
		}
		// Required and unmet are rounded independently. Allocate the display
		// cent to unmet first, so cash never exceeds funded spending.
		funding.CashDraw = USDFromCents(min(funding.Funded.cents, cashDraw.cents))
	}
	return funding, nil
}

func rowMoney(row map[string]*float64, key string) (USD, error) {
	n := row[key]
	if n == nil {
		return USD{}, fmt.Errorf("missing monetary balance %q", key)
	}
	m, err := projectedUSD(*n)
	if err != nil {
		return USD{}, fmt.Errorf("%s: %w", key, err)
	}
	return m, nil
}
func balances(row map[string]*float64, index int) (MonthBalance, error) {
	r := MonthBalance{Month: index}
	var err error
	if r.NetWorth, err = rowMoney(row, "totalNetWorth"); err != nil {
		return MonthBalance{}, err
	}
	if r.LiquidNetWorth, err = rowMoney(row, "liquidNetWorth"); err != nil {
		return MonthBalance{}, err
	}
	r.Cash, err = rowMoney(row, "cashValue")
	return r, err
}

// Forecast returns opening balances and one row per requested month, using only
// the supplied plan and bundled data. It never opens the user's database.
func Forecast(ctx context.Context, plan Plan, months int) ([]MonthBalance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := plan.engineDocument()
	if err != nil {
		return nil, err
	}
	return forecastEnginePlan(ctx, raw, months)
}

// ForecastDocument accepts canonical plan JSON and uses bundled reference data.
// Use Household.Forecast for saved quotes, custom history and Budget links.
func ForecastDocument(ctx context.Context, plan json.RawMessage, months int) ([]MonthBalance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	enginePlan, err := planwire.ToEngine(plan)
	if err != nil {
		return nil, err
	}
	return forecastEnginePlan(ctx, enginePlan, months)
}

func forecastEnginePlan(ctx context.Context, plan json.RawMessage, months int) ([]MonthBalance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateMonths(months); err != nil {
		return nil, err
	}
	history, err := invest.BundledHistory()
	if err != nil {
		return nil, err
	}
	return project(ctx, plan, months, history)
}

func project(ctx context.Context, plan json.RawMessage, months int, history engine.History) ([]MonthBalance, error) {
	return projectMonthly(ctx, plan, months, history, nil)
}

// observe reads supplemental engine evidence without changing persisted forecast receipts.
func projectMonthly(ctx context.Context, plan json.RawMessage, months int, history engine.History, observe func(forecastReportRow) error) ([]MonthBalance, error) {
	// The typed monthly forecast excludes historical windows, which do not
	// contribute to balances and can dominate runtime for a retired household.
	report, err := engine.ProjectContext(ctx, planwire.Projection{Numeric: plan, Reported: plan}, true, months, false, history)
	if err != nil {
		return nil, err
	}
	return decodeMonthlyReport(ctx, report, months, observe)
}

func decodeMonthlyReport(ctx context.Context, report any, months int, observe func(forecastReportRow) error) ([]MonthBalance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows, err := engine.DecodeMonthlyRows[forecastReportRow](ctx, report, months)
	if err != nil {
		return nil, err
	}
	result := make([]MonthBalance, len(rows))
	for i, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if observe != nil {
			if err := observe(row); err != nil {
				return nil, fmt.Errorf("month %d: %w", i, err)
			}
		}
		result[i], err = row.monthBalance(i)
		if err != nil {
			return nil, fmt.Errorf("month %d: %w", i, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func validateMonths(months int) error {
	if months < 1 || months > 1440 {
		return contractjson.At("months", errors.New("months must be between 1 and 1440"))
	}
	return nil
}
