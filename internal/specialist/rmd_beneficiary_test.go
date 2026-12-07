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
