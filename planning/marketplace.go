package planning

// MarketplacePremiumFunding reports the federal-only coverage cash ledger.
// GrossPremium includes premiums already budgeted in spending; CashCharge only
// includes additional bills. Unpaid bills carry into DebtBalance.
type MarketplacePremiumFunding struct {
	CoveredMonths  int                `json:"coveredMonths"`
	GrossPremium   USD                `json:"grossPremium"`
	CashCharge     USD                `json:"cashCharge"`
	Paid           USD                `json:"paid"`
	Unpaid         USD                `json:"unpaid"`
	CreditReceived USD                `json:"creditReceived"`
	Annual         *MarketplaceCredit `json:"annual,omitempty"`
}

// MarketplaceCredit reconciles the entire coverage year in December.
type MarketplaceCredit struct {
	FederalIncomeTax USD `json:"federalIncomeTax"`
	Year             int `json:"year"`
	CoveredMonths    int `json:"coveredMonths"`
	MAGI             USD `json:"magi"`
	GrossPremium     USD `json:"grossPremium"`
	BenchmarkPremium USD `json:"benchmarkPremium"`
	FederalCredit    USD `json:"federalCredit"`
	NetPremium       USD `json:"netPremium"`
}

type rawMarketplace struct {
	CoveredMonths                                          int
	GrossPremium, CashCharge, Paid, Unpaid, CreditReceived float64
	Annual                                                 *struct {
		Year, CoveredMonths                                                               int
		MAGI, GrossPremium, BenchmarkPremium, FederalCredit, NetPremium, FederalIncomeTax float64
	}
}

func (v *rawMarketplace) decode() (*MarketplacePremiumFunding, error) {
	if v == nil {
		return nil, nil
	}
	r := &MarketplacePremiumFunding{CoveredMonths: v.CoveredMonths}
	type conversion struct {
		dst    *USD
		amount float64
	}
	fields := []conversion{{&r.GrossPremium, v.GrossPremium}, {&r.CashCharge, v.CashCharge}, {&r.Paid, v.Paid}, {&r.Unpaid, v.Unpaid}, {&r.CreditReceived, v.CreditReceived}}
	if a := v.Annual; a != nil {
		r.Annual = &MarketplaceCredit{Year: a.Year, CoveredMonths: a.CoveredMonths}
		fields = append(fields, conversion{&r.Annual.MAGI, a.MAGI}, conversion{&r.Annual.GrossPremium, a.GrossPremium}, conversion{&r.Annual.BenchmarkPremium, a.BenchmarkPremium}, conversion{&r.Annual.FederalCredit, a.FederalCredit}, conversion{&r.Annual.NetPremium, a.NetPremium}, conversion{&r.Annual.FederalIncomeTax, a.FederalIncomeTax})
	}
	for _, f := range fields {
		n, err := projectedUSD(f.amount)
		if err != nil {
			return nil, err
		}
		*f.dst = n
	}
	return r, nil
}

func sameMarketplace(a, b *MarketplacePremiumFunding) bool {
	if a == nil || b == nil {
		return a == b
	}
	left, right := *a, *b
	left.Annual, right.Annual = nil, nil
	if left != right {
		return false
	}
	if a.Annual == nil || b.Annual == nil {
		return a.Annual == b.Annual
	}
	return *a.Annual == *b.Annual
}
