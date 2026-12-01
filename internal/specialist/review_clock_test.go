package specialist

import (
	"testing"
	"time"
)

func TestReviewUsesFrozenCalendarAndLiveSolverDeadline(t *testing.T) {
	instant := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := int64(100)
	env := withMarket(MarketData{AsOf: instant, NowMillis: func() int64 { clock++; return clock }})
	day := env.date()
	if got := number(method(day, "getFullYear")); got != 2025 {
		t.Fatal("review date moved across the year boundary", got)
	}
	if env.now() != float64(instant.UnixMilli()) {
		t.Fatal("calendar advanced")
	}
	if env.wallNow() != float64(101) || env.wallNow() != float64(102) {
		t.Fatal("solver deadline frozen")
	}
	stamp := env.date(float64(2025), float64(0), float64(1))
	if number(method(stamp, "getTime")) != float64(instant.UnixMilli()) {
		t.Fatal("review date constructor used the host time zone")
	}
}
