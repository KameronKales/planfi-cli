package planning

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

// Shared Go/JSON representation covers non-round share prices, zero, absent
// defaults, dated evidence, fixed-length tax periods and every lifestyle variant.
func TestCanonicalPlanRoundTrip(t *testing.T) {
	price, err := ParseUnitPrice("15.0625")
	if err != nil {
		t.Fatal(err)
	}
	p := Plan{
		Years: 1, InflationRate: new(0.0), Debts: []Debt{},
		Stocks: Stocks{
			InitialValue:       USDFromCents(12005),
			IndividualHoldings: []Holding{{Ticker: "SYN", Shares: 2.5, Price: &price}},
			Statement: &BrokerageStatement{
				AsOf: "2024-01-31", TotalCents: 15000, HoldingsCents: 3766, UnitemizedCents: 11234,
				Positions: []StatementPosition{{Ticker: "SYN", Shares: 2.5, Price: price}},
			},
		},
		Cash: &Cash{InitialValue: USDFromCents(123), BudgetObservation: &PlanBudgetObservation{
			Selector: "2024-01", Kind: "projected", AsOf: "2024-01-31", AmountCents: 123,
		}},
		CashLadder:     &CashLadder{OtherDepositsAtBank: new(USDFromCents(6000001))},
		SocialSecurity: []SocialSecurity{{MonthlyAmount: USDFromCents(120005), StartAge: 67, BirthYear: new(Integer(1960))}},
		FamilyGoals: &FamilyGoals{LifestyleGoals: []LifestyleGoal{
			{Purchase: BoatGoal{ID: "boat"}}, {Purchase: VehicleGoal{ID: "auto"}},
			{Purchase: RenovationGoal{ID: "house"}}, {Purchase: VacationPropertyGoal{ID: "rental"}},
		}},
		EstimatedTaxAnnualized: &EstimatedTaxAnnualized{
			CumulativeIncomeByPeriod: [4]USD{USDFromCents(-105), {}, USDFromCents(420), USDFromCents(601)},
		},
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"debts":[]`, `"inflationRate":0`, `"amount":"15.0625"`, `"amount":"-1.05"`} {
		if !bytes.Contains(raw, []byte(field)) {
			t.Errorf("missing %s in %s", field, raw)
		}
	}
	if bytes.Contains(raw, []byte(`"lifeExpectancy"`)) {
		t.Fatal("omitted default was materialized")
	}
	var q Plan
	// Mathematically integral JSON numbers also appear with a decimal point.
	err = json.Unmarshal(bytes.Replace(raw, []byte(`"birthYear":1960`), []byte(`"birthYear":1.960e3`), 1), &q)
	if err != nil {
		t.Fatal(err)
	}
	again, err := json.Marshal(q)
	if err != nil || !bytes.Equal(raw, again) {
		t.Fatalf("round-trip differs: %v\n%s\n%s", err, raw, again)
	}
	engineDoc, err := p.engineDocument()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(engineDoc, []byte(`"currency"`)) || !bytes.Contains(engineDoc, []byte(`"price":15.0625`)) || !bytes.Contains(engineDoc, []byte(`"otherDepositsAtBank":60000.01`)) {
		t.Fatalf("incorrect engine conversion: %s", engineDoc)
	}
	var rejected Plan
	for _, replacement := range [][]byte{[]byte(`"typo":0,"inflationRate":0`), []byte(`"inflationRate":0,"inflationRate":0`), []byte(`"inflationRate":null`)} {
		err := json.Unmarshal(bytes.Replace(raw, []byte(`"inflationRate":0`), replacement, 1), &rejected)
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid input %s: %v", replacement, err)
		}
	}
}

func TestPlanIntegerRequiresExactWholeNumber(t *testing.T) {
	for _, tc := range []struct {
		text string
		want Integer
	}{
		{"0", 0}, {"-1.00", -1}, {"4e1", 40}, {"9007199254740991", 9007199254740991},
	} {
		var i Integer
		if err := json.Unmarshal([]byte(tc.text), &i); err != nil || i != tc.want {
			t.Errorf("%s: got %d, %v", tc.text, i, err)
		}
	}
	for _, text := range []string{"1.000000000000000001", "40.01", "9007199254740990.99", "9007199254740992", "1e-500", "null", `"20"`} {
		i := Integer(19)
		err := json.Unmarshal([]byte(text), &i)
		if !errors.Is(err, ErrInvalidInput) || i != 19 {
			t.Errorf("%s: got %d, %v", text, i, err)
		}
	}
}

func TestUnitPriceInputPointers(t *testing.T) {
	for _, tc := range []struct {
		name    string
		target  any
		raw     string
		pointer string
	}{
		{"currency", new(UnitPrice), `{"currency":"EUR","amount":"1.50"}`, "/currency"},
		{"amount", new(UnitPrice), `{"currency":"USD","amount":"bad"}`, "/amount"},
		{"nested amount", new(QuoteObservation), `{"symbol":"SYN","price":{"currency":"USD","amount":"bad"},"asOf":"2026-01-01T00:00:00Z","source":"statement"}`, "/price/amount"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := json.Unmarshal([]byte(tc.raw), tc.target)
			if pointer, ok := InputPointer(err); !errors.Is(err, ErrInvalidInput) || !ok || pointer != tc.pointer {
				t.Fatalf("got %v (pointer %q), want invalid input at %q", err, pointer, tc.pointer)
			}
		})
	}
}
