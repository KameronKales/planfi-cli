package planning

import "slices"

// WorkplaceStateFunding reconciles state tax paid from selected private 401(k) payouts.
type WorkplaceStateFunding struct {
	PolicyYear int                     `json:"policyYear"`
	States     []WorkplaceStateTotal   `json:"states"`
	Payments   []WorkplaceStatePayment `json:"payments"`
}

type WorkplaceStateTotal struct {
	PolicySource  string `json:"policySource"`
	State         string `json:"state"`
	Distributions USD    `json:"distributions"`
	Taxable       USD    `json:"taxable"`
	Liability     USD    `json:"liability"`
}

type WorkplaceStatePayment struct {
	AccountID    string `json:"accountId"`
	Date         string `json:"date"`
	State        string `json:"state"`
	Distribution USD    `json:"distribution"`
	Taxable      USD    `json:"taxable"`
	Tax          USD    `json:"tax"`
}

type rawWorkplaceState struct {
	PolicyYear int
	States     []struct {
		State, PolicySource               string
		Distributions, Taxable, Liability float64
	}
	Payments []struct {
		AccountID, Date, State     string
		Distribution, Taxable, Tax float64
	}
}

func stateAmounts(a, b, c float64) (USD, USD, USD, error) {
	x, err := projectedUSD(a)
	if err != nil {
		return USD{}, USD{}, USD{}, err
	}
	y, err := projectedUSD(b)
	if err != nil {
		return USD{}, USD{}, USD{}, err
	}
	z, err := projectedUSD(c)
	return x, y, z, err
}

func (raw *rawWorkplaceState) decode() (*WorkplaceStateFunding, error) {
	if raw == nil {
		return nil, nil
	}
	out := &WorkplaceStateFunding{PolicyYear: raw.PolicyYear, Payments: make([]WorkplaceStatePayment, 0, len(raw.Payments))}
	for _, r := range raw.States {
		d, t, l, err := stateAmounts(r.Distributions, r.Taxable, r.Liability)
		if err != nil {
			return nil, err
		}
		out.States = append(out.States, WorkplaceStateTotal{r.PolicySource, r.State, d, t, l})
	}
	for _, r := range raw.Payments {
		d, t, l, err := stateAmounts(r.Distribution, r.Taxable, r.Tax)
		if err != nil {
			return nil, err
		}
		out.Payments = append(out.Payments, WorkplaceStatePayment{r.AccountID, r.Date, r.State, d, t, l})
	}
	return out, nil
}

func sameWorkplaceState(a, b *WorkplaceStateFunding) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.PolicyYear == b.PolicyYear && slices.Equal(a.States, b.States) && slices.Equal(a.Payments, b.Payments)
}
