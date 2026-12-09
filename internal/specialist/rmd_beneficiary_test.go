package specialist

import (
	"fmt"
	"math"
	"testing"
)

func TestRMDLifetimeDivisorTenthsMatchesDetermineRMD(t *testing.T) {
	ctx := &evaluation{}
	for ownerAge := 73; ownerAge <= 120; ownerAge++ {
		table, tenths, ok := RMDLifetimeDivisorTenths(ownerAge, false, 0)
		if !ok || table != "III" || tenths <= 0 {
			t.Fatalf("age %d without spouse: got (%q, %d, %v)", ownerAge, table, tenths, ok)
		}
		det := ctx.determineRMD(ownerAge, 2026, nil)
		if det.table != table || int64(math.Round(det.divisor*10)) != tenths {
			t.Fatalf("age %d Table III mismatch: determineRMD=(%q, %.1f), helper=(%q, %d)", ownerAge, det.table, det.divisor, table, tenths)
		}
		for spouseAge := 0; spouseAge <= 120; spouseAge++ {
			st, stTenths, ok := RMDLifetimeDivisorTenths(ownerAge, true, spouseAge)
			if !ok || stTenths <= 0 {
				t.Fatalf("age %d spouse %d: got (%q, %d, %v)", ownerAge, spouseAge, st, stTenths, ok)
			}
			beneficiary := objectOf(
				entry{"designation", "sole_spouse"},
				entry{"spouseBirthDate", fmt.Sprintf("%04d-06-15", 2026-spouseAge)},
			)
			detSpouse := ctx.determineRMD(ownerAge, 2026, beneficiary)
			if detSpouse.table != st || int64(math.Round(detSpouse.divisor*10)) != stTenths {
				t.Fatalf("age %d spouse %d mismatch: determineRMD=(%q, %.1f), helper=(%q, %d)",
					ownerAge, spouseAge, detSpouse.table, detSpouse.divisor, st, stTenths)
			}
			if ownerAge-spouseAge > 10 && st != "II" {
				t.Fatalf("age %d spouse %d: expected Table II, got %q", ownerAge, spouseAge, st)
			}
			if ownerAge-spouseAge <= 10 && st != "III" {
				t.Fatalf("age %d spouse %d: expected Table III, got %q", ownerAge, spouseAge, st)
			}
		}
	}
	for _, bad := range []struct {
		ownerAge   int
		soleSpouse bool
		spouseAge  int
	}{
		{72, false, 0},
		{121, false, 0},
		{75, true, -1},
		{75, true, 121},
	} {
		if _, _, ok := RMDLifetimeDivisorTenths(bad.ownerAge, bad.soleSpouse, bad.spouseAge); ok {
			t.Fatalf("expected out-of-range failure for %+v", bad)
		}
	}
}

func TestRMDSingleLifeDivisorTenths(t *testing.T) {
	// Spot-check IRS Pub. 590-B Appendix B Table I (26 CFR §1.401(a)(9)-9(b)) anchors.
	anchors := map[int]int64{
		0:   846,
		15:  699,
		16:  690,
		21:  641,
		30:  553,
		50:  362,
		55:  316,
		56:  306,
		57:  298,
		70:  188,
		71:  180,
		72:  172,
		73:  164,
		75:  148,
		85:  81,
		95:  40,
		119: 11,
		120: 10,
	}
	for age := 0; age <= 120; age++ {
		table, tenths, ok := RMDSingleLifeDivisorTenths(age)
		if !ok || table != "I" || tenths < 10 {
			t.Fatalf("age %d: got (%q, %d, %v)", age, table, tenths, ok)
		}
		if want, exists := anchors[age]; exists && tenths != want {
			t.Fatalf("age %d: got %d tenths, want %d", age, tenths, want)
		}
		if age > 0 {
			_, prev, _ := RMDSingleLifeDivisorTenths(age - 1)
			if tenths > prev {
				t.Fatalf("Table I not non-increasing at age %d: %d > %d", age, tenths, prev)
			}
		}
	}
	for _, badAge := range []int{-1, 121} {
		if _, _, ok := RMDSingleLifeDivisorTenths(badAge); ok {
			t.Fatalf("expected out-of-range failure for age %d", badAge)
		}
	}
}
