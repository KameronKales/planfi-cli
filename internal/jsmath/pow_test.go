package jsmath

import (
	"runtime"
	"testing"
)

func TestV8DebtGrowthFactor(t *testing.T) {
	// A monthly debt projection uses this exact factor. ARM Node 22's
	// contracted polynomial differs by one ulp from its x86-64 build.
	want := 1.461078117978492
	if runtime.GOARCH == "arm64" {
		want = 1.4610781179784917
	}
	if got := Pow(1+.047/12, 97); got != want {
		t.Fatalf("Pow(1+.047/12, 97) = %.17g, want %.17g", got, want)
	}
}
