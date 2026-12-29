package statetax

import (
	"errors"
	"math"
	"testing"
)

func TestLookupAndImmutability(t *testing.T) {
	for _, status := range []string{"single", "married_joint"} {
		ma, err := Lookup(2026, "MA", status)
		if err != nil {
			t.Fatalf("Lookup(2026, MA, %s): %v", status, err)
		}
		if ma.RulesVersion != RulesVersion2026 {
			t.Fatalf("MA RulesVersion = %q, want %q", ma.RulesVersion, RulesVersion2026)
		}
		if ma.SupportedElection != ElectionFullYearMAOrdinaryFullyTaxable || !ma.RequiresBaselineTaxableIncome {
			t.Fatalf("unexpected MA metadata: %+v", ma)
		}
		if len(ma.Sources) < 5 {
			t.Fatalf("expected MA primary sources, got %d", len(ma.Sources))
		}
		// Mutating returned slices must not mutate registry.
		ma.Brackets[0].RateBps = 9999
		ma.Surcharges[0].ThresholdCents = 0
		ma.Sources[0].URL = "mutated"

		maAgain, err := Lookup(2026, "MA", status)
		if err != nil {
			t.Fatal(err)
		}
		if maAgain.Brackets[0].RateBps != 500 || maAgain.Surcharges[0].ThresholdCents != MA2026SurtaxThresholdCents || maAgain.Sources[0].URL == "mutated" {
			t.Fatalf("Lookup did not return an immutable clone: %+v", maAgain)
		}

		fl, err := Lookup(2026, "FL", status)
		if err != nil {
			t.Fatalf("Lookup(2026, FL, %s): %v", status, err)
		}
		if fl.RulesVersion != RulesVersion2026 || fl.SupportedElection != ElectionFullYearFL || fl.RequiresBaselineTaxableIncome {
			t.Fatalf("unexpected FL metadata: %+v", fl)
		}
		if len(fl.Sources) < 1 {
			t.Fatalf("expected FL primary source, got %d", len(fl.Sources))
		}
	}

	if _, err := Lookup(2026, "ma", "single"); !errors.Is(err, ErrMalformedStateCode) {
		t.Fatalf("expected ErrMalformedStateCode for lowercase ma, got %v", err)
	}
	if _, err := Lookup(2026, "MASS", "single"); !errors.Is(err, ErrMalformedStateCode) {
		t.Fatalf("expected ErrMalformedStateCode for MASS, got %v", err)
	}
	if _, err := Lookup(2026, "CA", "single"); !errors.Is(err, ErrUnsupportedState) {
		t.Fatalf("expected ErrUnsupportedState for CA, got %v", err)
	}
	if _, err := Lookup(2027, "MA", "single"); !errors.Is(err, ErrUnsupportedYear) {
		t.Fatalf("expected ErrUnsupportedYear for 2027, got %v", err)
	}
	if _, err := Lookup(2026, "MA", "head_of_household"); !errors.Is(err, ErrUnsupportedStatus) {
		t.Fatalf("expected ErrUnsupportedStatus for head_of_household, got %v", err)
	}
}

func TestMA2026SurtaxAndRounding(t *testing.T) {
	const H = MA2026SurtaxThresholdCents // $1,107,750.00 = 110,775,000 cents

	for _, status := range []string{"single", "married_joint"} {
		sched, err := Lookup(2026, "MA", status)
		if err != nil {
			t.Fatal(err)
		}

		// AC1: B = $50,000.00, C = $0 and $100.00
		if annual, delta, err := sched.ConversionTaxCents(5_000_000, 0); err != nil || annual != 250_000 || delta != 0 {
			t.Fatalf("[%s] B=$50k C=$0: got (%d, %d, %v), want (250000, 0, nil)", status, annual, delta, err)
		}
		if annual, delta, err := sched.ConversionTaxCents(5_000_000, 10_000); err != nil || annual != 250_500 || delta != 500 {
			t.Fatalf("[%s] B=$50k C=$100: got (%d, %d, %v), want (250500, 500, nil)", status, annual, delta, err)
		}

		// AC3: B = H - $100.00 = $1,107,650.00
		baseBelow := H - 10_000
		cases := []struct {
			convCents  int64
			wantDelta  int64
			wantAnnual int64
		}{
			{9_999, 500, 5_538_750},
			{10_000, 500, 5_538_750},
			{10_001, 500, 5_538_750},
			{10_025, 502, 5_538_752},
			{20_000, 1_400, 5_539_650},
		}
		for _, tc := range cases {
			annual, delta, err := sched.ConversionTaxCents(baseBelow, tc.convCents)
			if err != nil {
				t.Fatalf("[%s] B=H-$100 C=%d: unexpected err %v", status, tc.convCents, err)
			}
			if annual != tc.wantAnnual || delta != tc.wantDelta {
				t.Fatalf("[%s] B=H-$100 C=%d: got annual=%d delta=%d, want annual=%d delta=%d",
					status, tc.convCents, annual, delta, tc.wantAnnual, tc.wantDelta)
			}
		}

		// AC3: B = H, C = $200.00 -> delta $18.00
		if annual, delta, err := sched.ConversionTaxCents(H, 20_000); err != nil || annual != 5_540_550 || delta != 1_800 {
			t.Fatalf("[%s] B=H C=$200: got (%d, %d, %v), want (5540550, 1800, nil)", status, annual, delta, err)
		}

		// AC3: Half-cent tie rounding at B = $50,000.09, C = $0.01
		// T($50,000.09) = 250000.45 -> $2,500.00; T($50,000.10) = 250000.50 -> $2,500.01; delta = $0.01.
		baseHalf, err := sched.AnnualTaxCents(5_000_009)
		if err != nil || baseHalf != 250_000 {
			t.Fatalf("[%s] T($50,000.09) = (%d, %v), want (250000, nil)", status, baseHalf, err)
		}
		annualHalf, deltaHalf, err := sched.ConversionTaxCents(5_000_009, 1)
		if err != nil || annualHalf != 250_001 || deltaHalf != 1 {
			t.Fatalf("[%s] B=$50,000.09 C=$0.01: got (%d, %d, %v), want (250001, 1, nil)", status, annualHalf, deltaHalf, err)
		}
	}
}

func TestFL2026ZeroTax(t *testing.T) {
	for _, status := range []string{"single", "married_joint"} {
		sched, err := Lookup(2026, "FL", status)
		if err != nil {
			t.Fatal(err)
		}
		for _, conv := range []int64{0, 10_000, 1_000_000_000} {
			annual, delta, err := sched.ConversionTaxCents(0, conv)
			if err != nil || annual != 0 || delta != 0 {
				t.Fatalf("[%s] FL conv=%d: got (%d, %d, %v), want (0, 0, nil)", status, conv, annual, delta, err)
			}
		}
	}
}

func TestCheckedOverflowAndNegativeBounds(t *testing.T) {
	ma, err := Lookup(2026, "MA", "single")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ma.AnnualTaxCents(-1); !errors.Is(err, ErrNegativeAmount) {
		t.Fatalf("expected ErrNegativeAmount for negative taxable income, got %v", err)
	}
	if _, _, err := ma.ConversionTaxCents(-1, 100); !errors.Is(err, ErrNegativeAmount) {
		t.Fatalf("expected ErrNegativeAmount for negative baseline, got %v", err)
	}
	if _, _, err := ma.ConversionTaxCents(100, -1); !errors.Is(err, ErrNegativeAmount) {
		t.Fatalf("expected ErrNegativeAmount for negative conversion, got %v", err)
	}
	// Checked upper bound: B + C > math.MaxInt64 must fail with ErrOverflow, never wrap.
	if _, _, err := ma.ConversionTaxCents(math.MaxInt64, 1); !errors.Is(err, ErrOverflow) {
		t.Fatalf("expected ErrOverflow for MaxInt64 + 1, got %v", err)
	}
	if _, _, err := ma.ConversionTaxCents(math.MaxInt64-50, 51); !errors.Is(err, ErrOverflow) {
		t.Fatalf("expected ErrOverflow for (MaxInt64-50) + 51, got %v", err)
	}
	// Exact MaxInt64 without overflow must compute via big.Int without int64 multiplication wraparound.
	annual, delta, err := ma.ConversionTaxCents(math.MaxInt64-100, 100)
	if err != nil {
		t.Fatalf("unexpected error at exact MaxInt64 boundary: %v", err)
	}
	if annual <= 0 || delta != 9 {
		t.Fatalf("unexpected result at MaxInt64 boundary: annual=%d delta=%d (want positive annual, delta=9)", annual, delta)
	}
}
