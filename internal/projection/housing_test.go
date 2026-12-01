package projection

import (
	"strings"
	"testing"
)

func TestSameMonthCashClosingsShareOneBalance(t *testing.T) {
	home := map[string]any{"purchaseYearsFromNow": 1.0, "initialValue": 100000.0, "mortgage": map[string]any{"principal": 75000.0, "years": 10.0}}
	properties := []any{home, home}
	_, err := NewHouseholdLoans(properties, nil).Month(12, 0, 0, 49999.99, 0, 0)
	if err == nil || !strings.Contains(err.Error(), "realEstate[1]") || !strings.Contains(err.Error(), "24999.99 USD available") {
		t.Fatal(err)
	}
	r, err := NewHouseholdLoans(properties, nil).Month(12, 0, 0, 50000, 0, 0)
	if err != nil || r.CashPaid != 50000 {
		t.Fatal(r, err)
	}
}

func TestPropertyCashRequiresFunding(t *testing.T) {
	if got, err := PropertyCash(2, 0, -150); err != nil || got != 0 {
		t.Fatal(got, err)
	}
	if _, err := PropertyCash(2, -12.34, -150); err == nil || !strings.Contains(err.Error(), "12.34 USD") {
		t.Fatal(err)
	}
}
