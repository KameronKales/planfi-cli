package planning

import (
	"encoding/json"
	"fmt"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// Pension is a monthly benefit starting at StartAge with an annual fractional COLA.
type Pension struct {
	Monthly    USD     `json:"monthly"`
	StartAge   float64 `json:"startAge"`
	AnnualCOLA float64 `json:"annualCOLA"`
}

// Debt is an existing liability. APR is a fraction and payments are monthly USD.
type Debt struct {
	Name           string  `json:"name"`
	Balance        USD     `json:"balance"`
	APR            float64 `json:"apr"`
	MinimumPayment USD     `json:"minimumPayment"`
	ExtraPayment   USD     `json:"extraPayment,omitempty"`
}

// Property is an already-owned, owner-occupied home. Omit Mortgage for a paid-off home.
type Property struct {
	Name             string    `json:"name"`
	Value            USD       `json:"value"`
	AnnualGrowthRate float64   `json:"annualGrowthRate"`
	Mortgage         *Mortgage `json:"mortgage,omitempty"`
}

// Mortgage describes the outstanding loan on the projection's opening date.
type Mortgage struct {
	Principal      USD     `json:"principal"`
	APR            float64 `json:"apr"`
	RemainingYears int     `json:"remainingYears"`
	ExtraPayment   USD     `json:"extraPayment,omitempty"`
}

func (v *Pension) UnmarshalJSON(b []byte) error {
	type fields Pension
	return contractjson.Object(b, (*fields)(v))
}
func (v *Debt) UnmarshalJSON(b []byte) error {
	type fields Debt
	return contractjson.Object(b, (*fields)(v))
}
func (v *Property) UnmarshalJSON(b []byte) error {
	type fields Property
	return contractjson.Object(b, (*fields)(v))
}
func (v *Mortgage) UnmarshalJSON(b []byte) error {
	type fields Mortgage
	return contractjson.Object(b, (*fields)(v))
}

// documentUSD converts typed inputs to the numeric dollars consumed by the forecast engine.
type documentUSD USD

func (d documentUSD) MarshalJSON() ([]byte, error) {
	m := USD(d)
	n := json.Number(m.String())
	f, err := n.Float64()
	if err != nil {
		return nil, err
	}
	back, err := projectedUSD(f)
	if err != nil || back != m {
		return nil, fmt.Errorf("engine cannot represent USD amount %s to the cent", m)
	}
	return []byte(n.String()), nil
}

func (p Plan) addAssets(doc map[string]any) {
	if a := p.Pension; a != nil {
		doc["guaranteedIncome"] = map[string]any{"mode": "pension", "pensionMonthly": documentUSD(a.Monthly), "pensionStartAge": a.StartAge, "pensionCola": a.AnnualCOLA}
	}
	if len(p.Debts) != 0 {
		debts := make([]map[string]any, 0, len(p.Debts))
		for _, a := range p.Debts {
			debts = append(debts, map[string]any{
				"name": a.Name, "balance": documentUSD(a.Balance), "rate": a.APR,
				"minPayment": documentUSD(a.MinimumPayment), "extraPayment": documentUSD(a.ExtraPayment),
			})
		}
		doc["debts"] = debts
	}
	if len(p.Properties) != 0 {
		properties := make([]map[string]any, 0, len(p.Properties))
		for _, a := range p.Properties {
			// The full plan format requires a mortgage even when its principal is zero.
			mortgage := Mortgage{RemainingYears: 1}
			if a.Mortgage != nil {
				mortgage = *a.Mortgage
			}
			properties = append(properties, map[string]any{
				"name": a.Name, "initialValue": documentUSD(a.Value),
				"annualAppreciationRate": a.AnnualGrowthRate, "rentalIncome": 0,
				"mortgage": map[string]any{
					"principal": documentUSD(mortgage.Principal), "annualInterestRate": mortgage.APR,
					"years": mortgage.RemainingYears, "extraMonthlyPayment": documentUSD(mortgage.ExtraPayment),
				},
			})
		}
		doc["realEstate"] = properties
	}
}
