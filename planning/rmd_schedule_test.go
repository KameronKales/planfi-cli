package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
)

func usdPtr(cents int64) *USD {
	v := USDFromCents(cents)
	return &v
}

func sampleRMDScheduleRequest() RMDScheduleRequest {
	return RMDScheduleRequest{
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             2,
		Accounts: []RMDScheduleAccount{{
			ID:                   "ira",
			Type:                 RMDAccountTraditionalIRA,
			PriorDecemberBalance: usdPtr(26500000),
			AnnualReturnBps:      0,
		}},
		QCDElections: []RMDScheduleQCDElection{{
			AccountID:     "ira",
			Date:          "2026-01-01",
			Amount:        usdPtr(400000),
			Qualification: QCDQualificationDirectNoOffset,
		}},
	}
}

func TestCompareRMDScheduleAC1SampleAndParity(t *testing.T) {
	res, err := CompareRMDSchedule(t.Context(), sampleRMDScheduleRequest())
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "complete" || len(res.UnsupportedElections) != 0 || res.Totals == nil {
		t.Fatalf("unexpected status/totals: %+v", res)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("want 2 rows, got %d", len(res.Rows))
	}

	r0 := res.Rows[0]
	if r0.CalendarYear != 2026 || r0.OwnerAge != 73 || r0.AccountID != "ira" || r0.Table != "III" || r0.Divisor == nil || *r0.Divisor != 26.5 {
		t.Fatalf("unexpected 2026 row metadata: %+v", r0)
	}
	wantBase0 := RMDSchedulePathRecord{
		PriorDecemberBalance: USDFromCents(26500000),
		GrossRMD:             USDFromCents(1000000),
		PaidToCharity:        USDFromCents(0),
		AppliedQCD:           USDFromCents(0),
		ExcessQCD:            USDFromCents(0),
		TaxableRMD:           USDFromCents(1000000),
		EndingBalance:        USDFromCents(25500000),
	}
	wantQCD0 := RMDSchedulePathRecord{
		PriorDecemberBalance: USDFromCents(26500000),
		GrossRMD:             USDFromCents(1000000),
		PaidToCharity:        USDFromCents(400000),
		AppliedQCD:           USDFromCents(400000),
		ExcessQCD:            USDFromCents(0),
		TaxableRMD:           USDFromCents(600000),
		EndingBalance:        USDFromCents(25500000),
	}
	if r0.Baseline != wantBase0 || r0.WithQCD != wantQCD0 {
		t.Fatalf("2026 mismatch:\nbase=%+v want=%+v\nqcd=%+v want=%+v", r0.Baseline, wantBase0, r0.WithQCD, wantQCD0)
	}

	r1 := res.Rows[1]
	if r1.CalendarYear != 2027 || r1.OwnerAge != 74 || r1.Table != "III" || r1.Divisor == nil || *r1.Divisor != 25.5 {
		t.Fatalf("unexpected 2027 row metadata: %+v", r1)
	}
	wantBoth1 := RMDSchedulePathRecord{
		PriorDecemberBalance: USDFromCents(25500000),
		GrossRMD:             USDFromCents(1000000),
		PaidToCharity:        USDFromCents(0),
		AppliedQCD:           USDFromCents(0),
		ExcessQCD:            USDFromCents(0),
		TaxableRMD:           USDFromCents(1000000),
		EndingBalance:        USDFromCents(24500000),
	}
	if r1.Baseline != wantBoth1 || r1.WithQCD != wantBoth1 {
		t.Fatalf("2027 mismatch:\nbase=%+v\nqcd=%+v\nwant=%+v", r1.Baseline, r1.WithQCD, wantBoth1)
	}

	wantBaseTotals := RMDSchedulePathTotals{
		GrossRMD:      USDFromCents(2000000),
		PaidToCharity: USDFromCents(0),
		AppliedQCD:    USDFromCents(0),
		ExcessQCD:     USDFromCents(0),
		TaxableRMD:    USDFromCents(2000000),
		EndingBalance: USDFromCents(24500000),
	}
	wantQCDTotals := RMDSchedulePathTotals{
		GrossRMD:      USDFromCents(2000000),
		PaidToCharity: USDFromCents(400000),
		AppliedQCD:    USDFromCents(400000),
		ExcessQCD:     USDFromCents(0),
		TaxableRMD:    USDFromCents(1600000),
		EndingBalance: USDFromCents(24500000),
	}
	if res.Totals.Baseline != wantBaseTotals || res.Totals.WithQCD != wantQCDTotals {
		t.Fatalf("totals mismatch:\nbase=%+v want=%+v\nqcd=%+v want=%+v", res.Totals.Baseline, wantBaseTotals, res.Totals.WithQCD, wantQCDTotals)
	}
}

func TestCompareRMDScheduleAC2ExcessCarryForwardGrowthAndRounding(t *testing.T) {
	// Excess QCD ($12,000) reduces 2026 closing to $253,000, lowering 2027 RMD to $9,921.57.
	req := sampleRMDScheduleRequest()
	req.QCDElections[0].Amount = usdPtr(1200000)
	res, err := CompareRMDSchedule(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Rows[0].WithQCD; got.AppliedQCD.Cents() != 1000000 || got.ExcessQCD.Cents() != 200000 || got.TaxableRMD.Cents() != 0 || got.EndingBalance.Cents() != 25300000 {
		t.Fatalf("2026 excess QCD mismatch: %+v", got)
	}
	if got := res.Rows[1].WithQCD; got.PriorDecemberBalance.Cents() != 25300000 || got.GrossRMD.Cents() != 992157 || got.TaxableRMD.Cents() != 992157 || got.EndingBalance.Cents() != 24307843 {
		t.Fatalf("2027 carry-forward mismatch: %+v", got)
	}
	if got := res.Rows[1].Baseline; got.GrossRMD.Cents() != 1000000 || got.EndingBalance.Cents() != 24500000 {
		t.Fatalf("2027 baseline should remain $10,000 / $245,000: %+v", got)
	}

	// One-cent residual RMD ($9,999.99 gift -> $0.01 taxable RMD).
	reqPenny := sampleRMDScheduleRequest()
	reqPenny.Years = 1
	reqPenny.QCDElections[0].Amount = usdPtr(999999)
	resPenny, err := CompareRMDSchedule(t.Context(), reqPenny)
	if err != nil {
		t.Fatal(err)
	}
	if got := resPenny.Rows[0].WithQCD; got.AppliedQCD.Cents() != 999999 || got.ExcessQCD.Cents() != 0 || got.TaxableRMD.Cents() != 1 || got.EndingBalance.Cents() != 25500000 {
		t.Fatalf("penny residual mismatch: %+v", got)
	}

	// +500 bps annual growth on residual after both cash flows: both 2026 closes = $267,750.00.
	reqGrowth := sampleRMDScheduleRequest()
	reqGrowth.Years = 1
	reqGrowth.Accounts[0].AnnualReturnBps = 500
	resGrowth, err := CompareRMDSchedule(t.Context(), reqGrowth)
	if err != nil {
		t.Fatal(err)
	}
	if resGrowth.Rows[0].Baseline.EndingBalance.Cents() != 26775000 || resGrowth.Rows[0].WithQCD.EndingBalance.Cents() != 26775000 {
		t.Fatalf("growth close mismatch: base=%s qcd=%s", resGrowth.Rows[0].Baseline.EndingBalance, resGrowth.Rows[0].WithQCD.EndingBalance)
	}

	// Half-away-from-zero growth rounding before RMD age: $1.00 at +50 bps -> $1.01.
	resRound, err := CompareRMDSchedule(t.Context(), RMDScheduleRequest{
		OwnerBirthDate:    "1956-06-15",
		FirstCalendarYear: 2026,
		Years:             1,
		Accounts: []RMDScheduleAccount{{
			ID:                   "ira",
			Type:                 RMDAccountTraditionalIRA,
			PriorDecemberBalance: usdPtr(100),
			AnnualReturnBps:      50,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resRound.Rows[0].Table != "" || resRound.Rows[0].Divisor != nil {
		t.Fatalf("expected omitted table/divisor before RMD age: %+v", resRound.Rows[0])
	}
	if resRound.Rows[0].Baseline.EndingBalance.Cents() != 101 || resRound.Rows[0].WithQCD.EndingBalance.Cents() != 101 {
		t.Fatalf("half-away-from-zero rounding mismatch: %+v", resRound.Rows[0])
	}
}

func TestCompareRMDScheduleAC3JointLifeAndCohortStartAge(t *testing.T) {
	// Age 75 (1951 DOB), $283,000 IRA with sole spouse aged 60, 64, and 65.
	for _, tc := range []struct {
		spouseDOB   string
		wantTable   string
		wantDivisor float64
		wantGross   int64
	}{
		{"1966-06-15", "II", 28.3, 1000000},
		{"1962-06-15", "II", 25.3, 1118577},
		{"1961-06-15", "III", 24.6, 1150407},
	} {
		res, err := CompareRMDSchedule(t.Context(), RMDScheduleRequest{
			OwnerBirthDate:    "1951-06-15",
			FirstCalendarYear: 2026,
			Years:             1,
			Accounts: []RMDScheduleAccount{{
				ID:                   "ira",
				Type:                 RMDAccountTraditionalIRA,
				PriorDecemberBalance: usdPtr(28300000),
				SoleSpouseBirthDate:  tc.spouseDOB,
			}},
		})
		if err != nil {
			t.Fatalf("spouseDOB %s: %v", tc.spouseDOB, err)
		}
		row := res.Rows[0]
		if row.Table != tc.wantTable || row.Divisor == nil || *row.Divisor != tc.wantDivisor || row.Baseline.GrossRMD.Cents() != tc.wantGross {
			t.Fatalf("spouseDOB %s: got table=%q divisor=%v gross=%d, want (%q, %.1f, %d)",
				tc.spouseDOB, row.Table, row.Divisor, row.Baseline.GrossRMD.Cents(), tc.wantTable, tc.wantDivisor, tc.wantGross)
		}
	}

	// SECURE 2.0 cohort boundary: 1959 DOB first owes in 2032 at 73; 1960 DOB first owes in 2035 at 75.
	for _, tc := range []struct {
		dob       string
		startYear int
		firstDue  int
		firstAge  int
		firstDiv  float64
	}{
		{"1959-12-31", 2031, 2032, 73, 26.5},
		{"1960-01-01", 2034, 2035, 75, 24.6},
	} {
		res, err := CompareRMDSchedule(t.Context(), RMDScheduleRequest{
			OwnerBirthDate:    tc.dob,
			FirstCalendarYear: tc.startYear,
			Years:             2,
			Accounts: []RMDScheduleAccount{{
				ID:                   "ira",
				Type:                 RMDAccountTraditionalIRA,
				PriorDecemberBalance: usdPtr(26500000),
			}},
		})
		if err != nil {
			t.Fatalf("dob %s: %v", tc.dob, err)
		}
		pre, due := res.Rows[0], res.Rows[1]
		if pre.Table != "" || pre.Divisor != nil || pre.Baseline.GrossRMD.Cents() != 0 {
			t.Fatalf("dob %s preceding year should omit divisor and owe 0: %+v", tc.dob, pre)
		}
		if due.CalendarYear != tc.firstDue || due.OwnerAge != tc.firstAge || due.Table != "III" || due.Divisor == nil || *due.Divisor != tc.firstDiv || due.Baseline.GrossRMD.Cents() <= 0 {
			t.Fatalf("dob %s first due year mismatch: %+v", tc.dob, due)
		}
	}
}

func TestCompareRMDScheduleAC4EligibilityCapAndAccountIsolation(t *testing.T) {
	// DOB 1955-08-31 reaches 70½ on 2026-02-28 (month-end clamp).
	feb27 := RMDScheduleRequest{
		OwnerBirthDate:    "1955-08-31",
		FirstCalendarYear: 2026,
		Years:             1,
		Accounts: []RMDScheduleAccount{{
			ID:                   "ira",
			Type:                 RMDAccountTraditionalIRA,
			PriorDecemberBalance: usdPtr(100000),
		}},
		QCDElections: []RMDScheduleQCDElection{{
			AccountID:     "ira",
			Date:          "2026-02-27",
			Amount:        usdPtr(10000),
			Qualification: QCDQualificationDirectNoOffset,
		}},
	}
	if _, err := CompareRMDSchedule(t.Context(), feb27); err == nil {
		t.Fatal("expected Feb 27 gift before 70½ to fail")
	} else if ptr, _ := InputPointer(err); ptr != "/qcdElections/0/date" {
		t.Fatalf("want pointer /qcdElections/0/date, got %q (%v)", ptr, err)
	}

	feb28 := feb27
	feb28.QCDElections = []RMDScheduleQCDElection{{
		AccountID:     "ira",
		Date:          "2026-02-28",
		Amount:        usdPtr(10000),
		Qualification: QCDQualificationDirectNoOffset,
	}}
	res28, err := CompareRMDSchedule(t.Context(), feb28)
	if err != nil {
		t.Fatal(err)
	}
	if row := res28.Rows[0]; row.Table != "" || row.Divisor != nil ||
		row.WithQCD.GrossRMD.Cents() != 0 || row.WithQCD.AppliedQCD.Cents() != 0 ||
		row.WithQCD.TaxableRMD.Cents() != 0 || row.WithQCD.ExcessQCD.Cents() != 10000 ||
		row.WithQCD.EndingBalance.Cents() != 90000 {
		t.Fatalf("Feb 28 pre-RMD QCD mismatch: %+v", row)
	}

	// Owner aggregate 2026 QCD limit: $60,000 + $51,000 = $111,000 succeeds; +$0.01 fails at second gift amount.
	twoIRAs := RMDScheduleRequest{
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             1,
		Accounts: []RMDScheduleAccount{
			{ID: "ira1", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(20000000)},
			{ID: "ira2", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(20000000)},
		},
		QCDElections: []RMDScheduleQCDElection{
			{AccountID: "ira1", Date: "2026-03-01", Amount: usdPtr(6000000), Qualification: QCDQualificationDirectNoOffset},
			{AccountID: "ira2", Date: "2026-04-01", Amount: usdPtr(5100000), Qualification: QCDQualificationDirectNoOffset},
		},
	}
	if resCap, err := CompareRMDSchedule(t.Context(), twoIRAs); err != nil {
		t.Fatalf("exact $111,000 aggregate cap should succeed: %v", err)
	} else if resCap.Totals.WithQCD.PaidToCharity.Cents() != 11100000 {
		t.Fatalf("want $111,000 paid to charity, got %s", resCap.Totals.WithQCD.PaidToCharity)
	}
	twoIRAs.QCDElections[1].Amount = usdPtr(5100001)
	if _, err := CompareRMDSchedule(t.Context(), twoIRAs); err == nil {
		t.Fatal("expected $111,000.01 aggregate QCD to fail")
	} else if ptr, _ := InputPointer(err); ptr != "/qcdElections/1/amount" {
		t.Fatalf("want pointer /qcdElections/1/amount, got %q (%v)", ptr, err)
	}

	// Workplace-only gift fails at accountId.
	workplaceGift := RMDScheduleRequest{
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             1,
		Accounts: []RMDScheduleAccount{{
			ID:                   "plan401k",
			Type:                 RMDAccountWorkplacePretax,
			PriorDecemberBalance: usdPtr(26500000),
		}},
		QCDElections: []RMDScheduleQCDElection{{
			AccountID:     "plan401k",
			Date:          "2026-01-01",
			Amount:        usdPtr(400000),
			Qualification: QCDQualificationDirectNoOffset,
		}},
	}
	if _, err := CompareRMDSchedule(t.Context(), workplaceGift); err == nil {
		t.Fatal("expected workplace QCD to fail")
	} else if ptr, _ := InputPointer(err); ptr != "/qcdElections/0/accountId" {
		t.Fatalf("want pointer /qcdElections/0/accountId, got %q (%v)", ptr, err)
	}

	// Adding a $265,000 workplace account to AC1 adds its own $10,000 taxable RMD to both paths.
	mixed := sampleRMDScheduleRequest()
	mixed.Years = 1
	mixed.Accounts = append(mixed.Accounts, RMDScheduleAccount{
		ID:                   "plan401k",
		Type:                 RMDAccountWorkplacePretax,
		PriorDecemberBalance: usdPtr(26500000),
	})
	resMixed, err := CompareRMDSchedule(t.Context(), mixed)
	if err != nil {
		t.Fatal(err)
	}
	if len(resMixed.Rows) != 2 || resMixed.Rows[0].AccountID != "ira" || resMixed.Rows[1].AccountID != "plan401k" {
		t.Fatalf("expected request account order: %+v", resMixed.Rows)
	}
	if wp := resMixed.Rows[1]; wp.Baseline.TaxableRMD.Cents() != 1000000 || wp.WithQCD.TaxableRMD.Cents() != 1000000 || wp.WithQCD.PaidToCharity.Cents() != 0 {
		t.Fatalf("workplace isolation mismatch: %+v", wp)
	}
	if resMixed.Totals.Baseline.TaxableRMD.Cents() != 2000000 || resMixed.Totals.WithQCD.TaxableRMD.Cents() != 1600000 ||
		resMixed.Totals.Baseline.EndingBalance.Cents() != 51000000 || resMixed.Totals.WithQCD.EndingBalance.Cents() != 51000000 {
		t.Fatalf("mixed account totals mismatch: %+v", resMixed.Totals)
	}
}

func TestCompareRMDScheduleFundingBeforeUnsupported(t *testing.T) {
	for _, reason := range []string{"qcd_year_unsupported", "first_year_april_deferral"} {
		t.Run(reason, func(t *testing.T) {
			req := sampleRMDScheduleRequest()
			req.Accounts[0].PriorDecemberBalance = usdPtr(10000)
			gift := req.QCDElections[0]
			gift.Date, gift.Amount = "2026-06-01", usdPtr(6001)
			earlier := gift
			earlier.Date, earlier.Amount = "2026-03-15", usdPtr(4000)
			req.QCDElections = []RMDScheduleQCDElection{gift, earlier}
			if reason == "qcd_year_unsupported" {
				later := gift
				later.Date, later.Amount = "2027-06-01", usdPtr(1)
				req.QCDElections = append(req.QCDElections, later)
			} else {
				req.SpecialCircumstances = []string{reason}
			}
			_, err := CompareRMDSchedule(t.Context(), req)
			if ptr, _ := InputPointer(err); err == nil || ptr != "/qcdElections/0/amount" {
				t.Fatalf("want the June gift's amount pointer, got %q (%v)", ptr, err)
			}

			req.Accounts[0].PriorDecemberBalance = usdPtr(10002)
			res, err := CompareRMDSchedule(t.Context(), req)
			if err != nil || res.Status != "unsupported" || len(res.Rows) != 0 || res.Totals != nil ||
				len(res.UnsupportedElections) != 1 || res.UnsupportedElections[0].Code != reason {
				t.Fatalf("funded gifts: got %+v (%v)", res, err)
			}
		})
	}
}

func TestCompareRMDScheduleFundingAfterCoveredYear(t *testing.T) {
	req := sampleRMDScheduleRequest()
	req.QCDElections[0].Date = "2027-01-01"
	req.QCDElections[0].Amount = usdPtr(25500001)
	if _, err := CompareRMDSchedule(t.Context(), req); err == nil {
		t.Fatal("accepted gift exceeding the 2027 opening balance")
	} else if ptr, _ := InputPointer(err); ptr != "/qcdElections/0/amount" {
		t.Fatalf("unexpected pointer %q for %v", ptr, err)
	}
	req.QCDElections[0].Amount = usdPtr(25500000)
	res, err := CompareRMDSchedule(t.Context(), req)
	if err != nil || res.Status != "unsupported" || res.Totals != nil || len(res.Rows) != 0 {
		t.Fatalf("fully funded gift: %+v (%v)", res, err)
	}
}

func TestCompareRMDScheduleAC5UnsupportedAndValidationErrors(t *testing.T) {
	// 2027 gift yields qcd_year_unsupported at its date and omits totals.
	req2027 := sampleRMDScheduleRequest()
	req2027.QCDElections = append(req2027.QCDElections, RMDScheduleQCDElection{
		AccountID:     "ira",
		Date:          "2027-01-15",
		Amount:        usdPtr(400000),
		Qualification: QCDQualificationDirectNoOffset,
	})
	res2027, err := CompareRMDSchedule(t.Context(), req2027)
	if err != nil {
		t.Fatal(err)
	}
	if res2027.Status != "unsupported" || res2027.Totals != nil || len(res2027.Rows) != 0 ||
		len(res2027.UnsupportedElections) != 1 ||
		res2027.UnsupportedElections[0].Code != "qcd_year_unsupported" ||
		res2027.UnsupportedElections[0].Pointer != "/qcdElections/1/date" {
		t.Fatalf("unexpected 2027 unsupported result: %+v", res2027)
	}

	// Declared April deferral + 2027 gift appear in request-array order (circumstances first, gifts second).
	reqBoth := req2027
	reqBoth.SpecialCircumstances = []string{"first_year_april_deferral", "mixed_ira_basis"}
	resBoth, err := CompareRMDSchedule(t.Context(), reqBoth)
	if err != nil {
		t.Fatal(err)
	}
	if resBoth.Status != "unsupported" || resBoth.Totals != nil || len(resBoth.Rows) != 0 || len(resBoth.UnsupportedElections) != 3 {
		t.Fatalf("unexpected combined unsupported result: %+v", resBoth)
	}
	wantCodes := [][2]string{
		{"first_year_april_deferral", "/specialCircumstances/0"},
		{"mixed_ira_basis", "/specialCircumstances/1"},
		{"qcd_year_unsupported", "/qcdElections/1/date"},
	}
	for i, w := range wantCodes {
		if got := resBoth.UnsupportedElections[i]; got.Code != w[0] || got.Pointer != w[1] {
			t.Fatalf("unsupported[%d] = %+v, want %v", i, got, w)
		}
	}

	// Explicit $0.00 opening balance with no gift yields complete zero amounts.
	resZero, err := CompareRMDSchedule(t.Context(), RMDScheduleRequest{
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             2,
		Accounts: []RMDScheduleAccount{{
			ID:                   "ira",
			Type:                 RMDAccountTraditionalIRA,
			PriorDecemberBalance: usdPtr(0),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resZero.Status != "complete" || resZero.Totals == nil ||
		resZero.Totals.Baseline.GrossRMD.Cents() != 0 || resZero.Totals.WithQCD.EndingBalance.Cents() != 0 {
		t.Fatalf("unexpected zero balance result: %+v", resZero)
	}

	// Date ordering & input tie-breaking for insufficient source funds.
	reqDateOrder := RMDScheduleRequest{
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             1,
		Accounts: []RMDScheduleAccount{{
			ID:                   "ira",
			Type:                 RMDAccountTraditionalIRA,
			PriorDecemberBalance: usdPtr(100000),
		}},
		QCDElections: []RMDScheduleQCDElection{
			{AccountID: "ira", Date: "2026-06-01", Amount: usdPtr(60000), Qualification: QCDQualificationDirectNoOffset},
			{AccountID: "ira", Date: "2026-03-01", Amount: usdPtr(60000), Qualification: QCDQualificationDirectNoOffset},
		},
	}
	if _, err := CompareRMDSchedule(t.Context(), reqDateOrder); err == nil {
		t.Fatal("expected insufficient funds error")
	} else if ptr, _ := InputPointer(err); ptr != "/qcdElections/0/amount" {
		t.Fatalf("date-ordered insufficient funds should point to later-dated /qcdElections/0/amount, got %q", ptr)
	}
	reqDateOrder.QCDElections[1].Date = "2026-06-01"
	if _, err := CompareRMDSchedule(t.Context(), reqDateOrder); err == nil {
		t.Fatal("expected insufficient funds error on same-date tie")
	} else if ptr, _ := InputPointer(err); ptr != "/qcdElections/1/amount" {
		t.Fatalf("same-date tie should point to second /qcdElections/1/amount, got %q", ptr)
	}

	// Table of Go-level validation errors and exact pointers.
	cases := []struct {
		name    string
		req     RMDScheduleRequest
		pointer string
	}{
		{
			name: "missing priorDecemberBalance",
			req: RMDScheduleRequest{
				OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1,
				Accounts: []RMDScheduleAccount{{ID: "ira", Type: RMDAccountTraditionalIRA}},
			},
			pointer: "/accounts/0/priorDecemberBalance",
		},
		{
			name: "negative priorDecemberBalance",
			req: RMDScheduleRequest{
				OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1,
				Accounts: []RMDScheduleAccount{{ID: "ira", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(-1)}},
			},
			pointer: "/accounts/0/priorDecemberBalance",
		},
		{
			name:    "empty accounts",
			req:     RMDScheduleRequest{OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1},
			pointer: "/accounts",
		},
		{
			name: "duplicate account ID",
			req: RMDScheduleRequest{
				OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1,
				Accounts: []RMDScheduleAccount{
					{ID: "ira", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(100)},
					{ID: "ira", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(100)},
				},
			},
			pointer: "/accounts/1/id",
		},
		{
			name: "bad owner DOB",
			req: RMDScheduleRequest{
				OwnerBirthDate: "1953-02-29", FirstCalendarYear: 2026, Years: 1,
				Accounts: []RMDScheduleAccount{{ID: "ira", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(100)}},
			},
			pointer: "/ownerBirthDate",
		},
		{
			name: "owner exceeds age 120 in horizon",
			req: RMDScheduleRequest{
				OwnerBirthDate: "1910-01-01", FirstCalendarYear: 2026, Years: 6,
				Accounts: []RMDScheduleAccount{{ID: "ira", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(100)}},
			},
			pointer: "/years",
		},
		{
			name: "spouse age out of table bounds",
			req: RMDScheduleRequest{
				OwnerBirthDate: "1951-01-01", FirstCalendarYear: 2026, Years: 1,
				Accounts: []RMDScheduleAccount{{ID: "ira", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(100), SoleSpouseBirthDate: "2027-01-01"}},
			},
			pointer: "/accounts/0/soleSpouseBirthDate",
		},
		{
			name: "unknown special circumstance",
			req: RMDScheduleRequest{
				OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1,
				Accounts:             []RMDScheduleAccount{{ID: "ira", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(100)}},
				SpecialCircumstances: []string{"unknown_code"},
			},
			pointer: "/specialCircumstances/0",
		},
		{
			name: "out-of-horizon gift",
			req: RMDScheduleRequest{
				OwnerBirthDate: "1953-01-02", FirstCalendarYear: 2026, Years: 1,
				Accounts:     []RMDScheduleAccount{{ID: "ira", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(100000)}},
				QCDElections: []RMDScheduleQCDElection{{AccountID: "ira", Date: "2027-01-01", Amount: usdPtr(100), Qualification: QCDQualificationDirectNoOffset}},
			},
			pointer: "/qcdElections/0/date",
		},
		{
			name: "growth overflow",
			req: RMDScheduleRequest{
				OwnerBirthDate: "1960-01-01", FirstCalendarYear: 2026, Years: 1,
				Accounts: []RMDScheduleAccount{{ID: "ira", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(math.MaxInt64), AnnualReturnBps: 10000}},
			},
			pointer: "/accounts/0/priorDecemberBalance",
		},
		{
			name: "totals sum overflow",
			req: RMDScheduleRequest{
				OwnerBirthDate: "1960-01-01", FirstCalendarYear: 2026, Years: 1,
				Accounts: []RMDScheduleAccount{
					{ID: "ira1", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(math.MaxInt64)},
					{ID: "ira2", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(1)},
				},
			},
			pointer: "/accounts/1/priorDecemberBalance",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := CompareRMDSchedule(t.Context(), tc.req); err == nil {
				t.Fatalf("expected error at %s", tc.pointer)
			} else if ptr, _ := InputPointer(err); ptr != tc.pointer {
				t.Fatalf("want pointer %q, got %q (%v)", tc.pointer, ptr, err)
			}
		})
	}

	// JSON strictness: unknown fields, excess precision, empty soleSpouseBirthDate.
	for _, tc := range []struct {
		raw     string
		pointer string
	}{
		{`{"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1,"accounts":[],"extra":1}`, "/extra"},
		{`{"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1,"accounts":[{"id":"ira","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"100.001"}}]}`, "/accounts/0/priorDecemberBalance/amount"},
		{`{"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1,"accounts":[{"id":"ira","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"100.00"},"soleSpouseBirthDate":""}]}`, "/accounts/0/soleSpouseBirthDate"},
	} {
		var q RMDScheduleRequest
		err := json.Unmarshal([]byte(tc.raw), &q)
		if err == nil {
			t.Fatalf("expected unmarshal error for %s", tc.raw)
		}
		if ptr, _ := InputPointer(err); ptr != tc.pointer {
			t.Fatalf("raw %s: want pointer %q, got %q (%v)", tc.raw, tc.pointer, ptr, err)
		}
	}

	// Context cancellation.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := CompareRMDSchedule(ctx, sampleRMDScheduleRequest()); err == nil {
		t.Fatal("expected cancelled context error")
	}
}

func TestCompareRMDScheduleIRAAggregationAndWorkplaceIsolation(t *testing.T) {
	ctx := t.Context()
	bal265k := USDFromCents(26500000)
	qcd15k := USDFromCents(1500000)

	// AC-2: Two $265,000 Traditional IRAs ($20,000 aggregate RMD at age 73, divisor 26.5)
	// + $15,000 QCD from IRA-1 + $265,000 workplace_pretax 401(k) ($10,000 isolated RMD).
	req := RMDScheduleRequest{
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             1,
		IRARMDMode:        RMDIRAModeAggregate,
		Accounts: []RMDScheduleAccount{
			{ID: "ira-1", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: &bal265k},
			{ID: "ira-2", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: &bal265k},
			{ID: "work-401k", Type: RMDAccountWorkplacePretax, PriorDecemberBalance: &bal265k},
		},
		QCDElections: []RMDScheduleQCDElection{{
			AccountID:     "ira-1",
			Date:          "2026-03-01",
			Amount:        &qcd15k,
			Qualification: QCDQualificationDirectNoOffset,
		}},
	}
	res, err := CompareRMDSchedule(ctx, req)
	if err != nil || res.Status != "complete" || len(res.Rows) != 3 {
		t.Fatalf("aggregate RMD failed: %+v (%v)", res, err)
	}
	// Totals: WithQCD gross $30k, appliedQCD $15k, excessQCD $0, taxableRMD $15k ($5k IRA + $10k 401k).
	if res.Totals.WithQCD.GrossRMD.Cents() != 3000000 ||
		res.Totals.WithQCD.AppliedQCD.Cents() != 1500000 ||
		res.Totals.WithQCD.ExcessQCD.Cents() != 0 ||
		res.Totals.WithQCD.TaxableRMD.Cents() != 1500000 {
		t.Fatalf("unexpected aggregate totals: %+v", res.Totals.WithQCD)
	}
	// Default funding order [ira-1, ira-2]: ira-1 funds remaining $5k taxable RMD (ending $245k), ira-2 keeps $265k.
	if res.Rows[0].WithQCD.AppliedQCD.Cents() != 1500000 || res.Rows[0].WithQCD.TaxableRMD.Cents() != 500000 || res.Rows[0].WithQCD.EndingBalance.Cents() != 24500000 {
		t.Fatalf("unexpected ira-1 row: %+v", res.Rows[0].WithQCD)
	}
	if res.Rows[1].WithQCD.TaxableRMD.Cents() != 0 || res.Rows[1].WithQCD.EndingBalance.Cents() != 26500000 {
		t.Fatalf("unexpected ira-2 row: %+v", res.Rows[1].WithQCD)
	}
	// 401(k) strictly isolated: full $10,000 taxable RMD, $255,000 ending balance.
	if res.Rows[2].WithQCD.GrossRMD.Cents() != 1000000 || res.Rows[2].WithQCD.TaxableRMD.Cents() != 1000000 || res.Rows[2].WithQCD.EndingBalance.Cents() != 25500000 {
		t.Fatalf("unexpected 401(k) row: %+v", res.Rows[2].WithQCD)
	}

	// Custom iraFundingOrder ["ira-2", "ira-1"] draws the $5,000 remaining taxable RMD from ira-2 ($260k) while ira-1 keeps $250k.
	orderedReq := req
	orderedReq.IRAFundingOrder = []string{"ira-2", "ira-1"}
	orderedRes, err := CompareRMDSchedule(ctx, orderedReq)
	if err != nil || orderedRes.Status != "complete" {
		t.Fatalf("custom iraFundingOrder failed: %+v (%v)", orderedRes, err)
	}
	if orderedRes.Rows[0].WithQCD.TaxableRMD.Cents() != 0 || orderedRes.Rows[0].WithQCD.EndingBalance.Cents() != 25000000 ||
		orderedRes.Rows[1].WithQCD.TaxableRMD.Cents() != 500000 || orderedRes.Rows[1].WithQCD.EndingBalance.Cents() != 26000000 {
		t.Fatalf("unexpected custom funding order rows: ira1=%+v ira2=%+v", orderedRes.Rows[0].WithQCD, orderedRes.Rows[1].WithQCD)
	}

	// Invalid pointers: workplace_pretax in iraFundingOrder, iraFundingOrder under per_account, unknown iraRmdMode.
	for _, tc := range []struct {
		name    string
		mutate  func(r *RMDScheduleRequest)
		pointer string
	}{
		{"workplace_pretax in iraFundingOrder", func(r *RMDScheduleRequest) { r.IRAFundingOrder = []string{"ira-1", "work-401k"} }, "/iraFundingOrder/1"},
		{"iraFundingOrder under per_account", func(r *RMDScheduleRequest) {
			r.IRARMDMode = RMDIRAModePerAccount
			r.IRAFundingOrder = []string{"ira-1"}
		}, "/iraFundingOrder"},
		{"invalid iraRmdMode", func(r *RMDScheduleRequest) { r.IRARMDMode = "pooled" }, "/iraRmdMode"},
		{"duplicate iraFundingOrder", func(r *RMDScheduleRequest) { r.IRAFundingOrder = []string{"ira-1", "ira-1"} }, "/iraFundingOrder/1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := req
			tc.mutate(&r)
			_, err := CompareRMDSchedule(ctx, r)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if ptr, ok := InputPointer(err); !ok || ptr != tc.pointer {
				t.Fatalf("pointer = %q (ok=%v), want %q (%v)", ptr, ok, tc.pointer, err)
			}
		})
	}
}

func TestCompareRMDScheduleDeferralAndShortfallPenalties(t *testing.T) {
	ctx := t.Context()
	bal265 := USDFromCents(26500000)
	deferTrue := true

	// 1. IRC §401(a)(9)(C)(i) first-year April 1 deferral: Year 1 $0.00 ($265k close),
	// Year 2 = round($265,000 / 25.5) ($10,392.16) + deferred Year 1 ($10,000.00) = $20,392.16.
	deferRes, err := CompareRMDSchedule(ctx, RMDScheduleRequest{
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             2,
		DeferFirstRMD:     &deferTrue,
		Accounts: []RMDScheduleAccount{
			{ID: "ira-1", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: &bal265},
		},
	})
	if err != nil || deferRes.Status != "complete" || len(deferRes.Rows) != 2 {
		t.Fatalf("deferFirstRmd failed: %+v (%v)", deferRes, err)
	}
	if deferRes.Rows[0].Baseline.GrossRMD.Cents() != 0 || deferRes.Rows[0].Baseline.EndingBalance.Cents() != 26500000 {
		t.Fatalf("Year 1 deferred row = %+v, want gross=0 end=265000.00", deferRes.Rows[0].Baseline)
	}
	if deferRes.Rows[1].Baseline.GrossRMD.Cents() != 2039216 || deferRes.Rows[1].Baseline.EndingBalance.Cents() != 24460784 {
		t.Fatalf("Year 2 double-RMD row = %+v, want gross=20392.16 end=244607.84", deferRes.Rows[1].Baseline)
	}
	if deferRes.Totals.Baseline.GrossRMD.Cents() != 2039216 || deferRes.Totals.Baseline.Shortfall != nil {
		t.Fatalf("unexpected deferred totals: %+v", deferRes.Totals.Baseline)
	}

	// 2. IRC §4974 shortfall excise penalty: $10,000 RMD with $6,000 actual cash ($4,000 shortfall)
	// => 25% standard = $1,000.00, 10% timely corrected = $400.00.
	// With $3,000 QCD: total qualifying = $9,000 ($1,000 shortfall) => 25% = $250.00, 10% = $100.00.
	actual6000 := USDFromCents(600000)
	qcd3000 := USDFromCents(300000)
	penRes, err := CompareRMDSchedule(ctx, RMDScheduleRequest{
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             1,
		Accounts: []RMDScheduleAccount{
			{ID: "ira-1", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: &bal265},
		},
		QCDElections: []RMDScheduleQCDElection{
			{AccountID: "ira-1", Date: "2026-06-15", Amount: &qcd3000, Qualification: QCDQualificationDirectNoOffset},
		},
		ActualDistributions: []RMDScheduleActualDistribution{
			{AccountID: "ira-1", CalendarYear: 2026, Amount: &actual6000},
		},
	})
	if err != nil || penRes.Status != "complete" {
		t.Fatalf("shortfall penalty failed: %+v (%v)", penRes, err)
	}
	bs := penRes.Rows[0].Baseline.Shortfall
	if bs == nil || bs.ActualDistribution.Cents() != 600000 || bs.Shortfall.Cents() != 400000 ||
		bs.StandardPenalty25.Cents() != 100000 || bs.TimelyCorrectedPenalty.Cents() != 40000 {
		t.Fatalf("unexpected baseline shortfall: %+v", bs)
	}
	qs := penRes.Rows[0].WithQCD.Shortfall
	if qs == nil || qs.ActualDistribution.Cents() != 600000 || qs.Shortfall.Cents() != 100000 ||
		qs.StandardPenalty25.Cents() != 25000 || qs.TimelyCorrectedPenalty.Cents() != 10000 {
		t.Fatalf("unexpected withQcd shortfall: %+v", qs)
	}
	if penRes.Totals.Baseline.Shortfall == nil || penRes.Totals.Baseline.Shortfall.StandardPenalty25.Cents() != 100000 ||
		penRes.Totals.WithQCD.Shortfall == nil || penRes.Totals.WithQCD.Shortfall.TimelyCorrectedPenalty.Cents() != 10000 {
		t.Fatalf("unexpected shortfall totals: base=%+v qcd=%+v", penRes.Totals.Baseline.Shortfall, penRes.Totals.WithQCD.Shortfall)
	}

	// 3. Invalid actualDistributions pointers.
	neg := USDFromCents(-100)
	for _, tc := range []struct {
		name    string
		actuals []RMDScheduleActualDistribution
		pointer string
	}{
		{"unknown account", []RMDScheduleActualDistribution{{AccountID: "missing", CalendarYear: 2026, Amount: &actual6000}}, "/actualDistributions/0/accountId"},
		{"out-of-horizon year", []RMDScheduleActualDistribution{{AccountID: "ira-1", CalendarYear: 2027, Amount: &actual6000}}, "/actualDistributions/0/calendarYear"},
		{"missing amount", []RMDScheduleActualDistribution{{AccountID: "ira-1", CalendarYear: 2026}}, "/actualDistributions/0/amount"},
		{"negative amount", []RMDScheduleActualDistribution{{AccountID: "ira-1", CalendarYear: 2026, Amount: &neg}}, "/actualDistributions/0/amount"},
		{"duplicate entry", []RMDScheduleActualDistribution{
			{AccountID: "ira-1", CalendarYear: 2026, Amount: &actual6000},
			{AccountID: "ira-1", CalendarYear: 2026, Amount: &actual6000},
		}, "/actualDistributions/1/calendarYear"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CompareRMDSchedule(ctx, RMDScheduleRequest{
				OwnerBirthDate:      "1953-01-02",
				FirstCalendarYear:   2026,
				Years:               1,
				Accounts:            []RMDScheduleAccount{{ID: "ira-1", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: &bal265}},
				ActualDistributions: tc.actuals,
			})
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if ptr, ok := InputPointer(err); !ok || ptr != tc.pointer {
				t.Fatalf("pointer = %q (ok=%v), want %q (%v)", ptr, ok, tc.pointer, err)
			}
		})
	}

	// 4. Year-1 QCDs satisfy deferred Year-1 RMD first under Notice 2007-7 Q&A-42 (per_account).
	// Partial Year-1 QCD ($4,000): Year 1 applies $4,000 (gross=$4,000, excess=$0, end=$261,000),
	// deferring only $6,000 to Year 2 (Year 2 gross = round($261,000 / 25.5) = $10,235.29 + $6,000 = $16,235.29).
	qcd4000 := USDFromCents(400000)
	partialDefRes, err := CompareRMDSchedule(ctx, RMDScheduleRequest{
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             2,
		DeferFirstRMD:     &deferTrue,
		Accounts: []RMDScheduleAccount{
			{ID: "ira-1", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: &bal265},
		},
		QCDElections: []RMDScheduleQCDElection{
			{AccountID: "ira-1", Date: "2026-06-15", Amount: &qcd4000, Qualification: QCDQualificationDirectNoOffset},
		},
	})
	if err != nil || partialDefRes.Status != "complete" {
		t.Fatalf("partial Year-1 QCD with deferFirstRmd failed: %+v (%v)", partialDefRes, err)
	}
	if partialDefRes.Rows[0].WithQCD.GrossRMD.Cents() != 400000 ||
		partialDefRes.Rows[0].WithQCD.AppliedQCD.Cents() != 400000 ||
		partialDefRes.Rows[0].WithQCD.ExcessQCD.Cents() != 0 ||
		partialDefRes.Rows[0].WithQCD.TaxableRMD.Cents() != 0 ||
		partialDefRes.Rows[0].WithQCD.EndingBalance.Cents() != 26100000 {
		t.Fatalf("unexpected Year-1 partial-QCD deferred row: %+v", partialDefRes.Rows[0].WithQCD)
	}
	if partialDefRes.Rows[1].WithQCD.GrossRMD.Cents() != 1623529 ||
		partialDefRes.Rows[1].WithQCD.TaxableRMD.Cents() != 1623529 {
		t.Fatalf("unexpected Year-2 partial-QCD deferred row: %+v", partialDefRes.Rows[1].WithQCD)
	}

	// Full Year-1 QCD ($10,000): completely satisfies Year-1 RMD so nothing defers to Year 2 ($10,000.00 in Year 2).
	qcd10000 := USDFromCents(1000000)
	fullDefRes, err := CompareRMDSchedule(ctx, RMDScheduleRequest{
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             2,
		DeferFirstRMD:     &deferTrue,
		Accounts: []RMDScheduleAccount{
			{ID: "ira-1", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: &bal265},
		},
		QCDElections: []RMDScheduleQCDElection{
			{AccountID: "ira-1", Date: "2026-06-15", Amount: &qcd10000, Qualification: QCDQualificationDirectNoOffset},
		},
	})
	if err != nil || fullDefRes.Status != "complete" {
		t.Fatalf("full Year-1 QCD with deferFirstRmd failed: %+v (%v)", fullDefRes, err)
	}
	if fullDefRes.Rows[0].WithQCD.AppliedQCD.Cents() != 1000000 || fullDefRes.Rows[1].WithQCD.GrossRMD.Cents() != 1000000 {
		t.Fatalf("full Year-1 QCD should defer $0 to Year 2: y1=%+v y2=%+v", fullDefRes.Rows[0].WithQCD, fullDefRes.Rows[1].WithQCD)
	}

	// 5. Aggregate Traditional IRA shortfall evaluation (26 CFR §1.408-8 Q&A-9) + isolated 401(k).
	// Two $265k IRAs ($20,000 aggregate IRA RMD) + one $265k 401(k) ($10,000 isolated RMD).
	// Split $10k + $10k across both IRAs => $0 IRA shortfall (no false penalty); $6k on 401(k) => $4,000 shortfall ($1,000 / $400).
	actual10000 := USDFromCents(1000000)
	aggSplitRes, err := CompareRMDSchedule(ctx, RMDScheduleRequest{
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             1,
		IRARMDMode:        RMDIRAModeAggregate,
		Accounts: []RMDScheduleAccount{
			{ID: "ira-1", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: &bal265},
			{ID: "ira-2", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: &bal265},
			{ID: "work-401k", Type: RMDAccountWorkplacePretax, PriorDecemberBalance: &bal265},
		},
		ActualDistributions: []RMDScheduleActualDistribution{
			{AccountID: "ira-1", CalendarYear: 2026, Amount: &actual10000},
			{AccountID: "ira-2", CalendarYear: 2026, Amount: &actual10000},
			{AccountID: "work-401k", CalendarYear: 2026, Amount: &actual6000},
		},
	})
	if err != nil || aggSplitRes.Status != "complete" {
		t.Fatalf("aggregate split actualDistributions failed: %+v (%v)", aggSplitRes, err)
	}
	if aggSplitRes.Rows[0].Baseline.Shortfall.Shortfall.Cents() != 0 ||
		aggSplitRes.Rows[1].Baseline.Shortfall.Shortfall.Cents() != 0 ||
		aggSplitRes.Rows[2].Baseline.Shortfall.Shortfall.Cents() != 400000 ||
		aggSplitRes.Totals.Baseline.Shortfall.Shortfall.Cents() != 400000 ||
		aggSplitRes.Totals.Baseline.Shortfall.StandardPenalty25.Cents() != 100000 {
		t.Fatalf("unexpected aggregate split shortfalls: ira1=%+v ira2=%+v 401k=%+v tot=%+v",
			aggSplitRes.Rows[0].Baseline.Shortfall, aggSplitRes.Rows[1].Baseline.Shortfall,
			aggSplitRes.Rows[2].Baseline.Shortfall, aggSplitRes.Totals.Baseline.Shortfall)
	}

	// Alternate-IRA only actual ($10k from ira-2 only, $0 from ira-1) => $10,000 aggregate IRA shortfall ($2,500 / $1,000).
	aggPartialRes, err := CompareRMDSchedule(ctx, RMDScheduleRequest{
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             1,
		IRARMDMode:        RMDIRAModeAggregate,
		Accounts: []RMDScheduleAccount{
			{ID: "ira-1", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: &bal265},
			{ID: "ira-2", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: &bal265},
		},
		ActualDistributions: []RMDScheduleActualDistribution{
			{AccountID: "ira-2", CalendarYear: 2026, Amount: &actual10000},
		},
	})
	if err != nil || aggPartialRes.Status != "complete" {
		t.Fatalf("aggregate alternate-IRA actualDistributions failed: %+v (%v)", aggPartialRes, err)
	}
	if aggPartialRes.Totals.Baseline.Shortfall == nil ||
		aggPartialRes.Totals.Baseline.Shortfall.ActualDistribution.Cents() != 1000000 ||
		aggPartialRes.Totals.Baseline.Shortfall.Shortfall.Cents() != 1000000 ||
		aggPartialRes.Totals.Baseline.Shortfall.StandardPenalty25.Cents() != 250000 ||
		aggPartialRes.Totals.Baseline.Shortfall.TimelyCorrectedPenalty.Cents() != 100000 {
		t.Fatalf("unexpected aggregate alternate-IRA shortfall: %+v", aggPartialRes.Totals.Baseline.Shortfall)
	}

	// 6. Per-account deferFirstRmd overrides top-level deferFirstRmd.
	deferFalse := false
	overrideRes, err := CompareRMDSchedule(ctx, RMDScheduleRequest{
		OwnerBirthDate:    "1953-01-02",
		FirstCalendarYear: 2026,
		Years:             1,
		DeferFirstRMD:     &deferTrue,
		Accounts: []RMDScheduleAccount{
			{ID: "ira-def", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: &bal265},
			{ID: "ira-now", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: &bal265, DeferFirstRMD: &deferFalse},
		},
	})
	if err != nil || overrideRes.Status != "complete" {
		t.Fatalf("per-account deferFirstRmd override failed: %+v (%v)", overrideRes, err)
	}
	if overrideRes.Rows[0].Baseline.GrossRMD.Cents() != 0 || overrideRes.Rows[1].Baseline.GrossRMD.Cents() != 1000000 {
		t.Fatalf("per-account override mismatch: def=%+v now=%+v", overrideRes.Rows[0].Baseline, overrideRes.Rows[1].Baseline)
	}

	// 7. roundPercentBps half-away-from-zero cent rounding boundaries.
	if got, ok := roundPercentBps(2, 2500); !ok || got != 1 { // $0.02 * 25% = $0.005 -> $0.01
		t.Fatalf("roundPercentBps(2, 2500) = %d (%v), want 1", got, ok)
	}
	if got, ok := roundPercentBps(5, 1000); !ok || got != 1 { // $0.05 * 10% = $0.005 -> $0.01
		t.Fatalf("roundPercentBps(5, 1000) = %d (%v), want 1", got, ok)
	}
}

func TestCompareRMDScheduleDualSpouse(t *testing.T) {
	ctx := t.Context()

	// 1. Single-owner JSON stays 100% unchanged (no ownerId emitted).
	singleRes, err := CompareRMDSchedule(ctx, sampleRMDScheduleRequest())
	if err != nil {
		t.Fatal(err)
	}
	singleRaw, err := json.Marshal(singleRes)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(singleRaw, []byte(`"ownerId"`)) {
		t.Fatalf("single-owner result must omit ownerId: %s", singleRaw)
	}

	// 2. Mixed 1959 (start age 73) & 1960 (start age 75) cohorts over 2032-2035.
	mixedRes, err := CompareRMDSchedule(ctx, RMDScheduleRequest{
		Owners: []RMDScheduleOwner{
			{ID: "spouse-a", BirthDate: "1959-12-31"},
			{ID: "spouse-b", BirthDate: "1960-01-01"},
		},
		FirstCalendarYear: 2032,
		Years:             4,
		Accounts: []RMDScheduleAccount{
			{ID: "ira-a", OwnerID: "spouse-a", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(26500000)},
			{ID: "ira-b", OwnerID: "spouse-b", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(24600000)},
		},
	})
	if err != nil || mixedRes.Status != "complete" || len(mixedRes.Rows) != 8 {
		t.Fatalf("mixed 1959/1960 dual-spouse failed: %+v (%v)", mixedRes, err)
	}
	// 2032: spouse-a age 73 -> $10,000.00; spouse-b age 72 -> $0.00 (no table/divisor).
	if r := mixedRes.Rows[0]; r.CalendarYear != 2032 || r.OwnerID != "spouse-a" || r.OwnerAge != 73 || r.Table != "III" || r.Divisor == nil || *r.Divisor != 26.5 || r.Baseline.GrossRMD.Cents() != 1000000 {
		t.Fatalf("unexpected 2032 spouse-a row: %+v", r)
	}
	if r := mixedRes.Rows[1]; r.CalendarYear != 2032 || r.OwnerID != "spouse-b" || r.OwnerAge != 72 || r.Table != "" || r.Divisor != nil || r.Baseline.GrossRMD.Cents() != 0 {
		t.Fatalf("unexpected 2032 spouse-b row: %+v", r)
	}
	// 2033: spouse-b age 73 still below start age 75.
	if r := mixedRes.Rows[3]; r.CalendarYear != 2033 || r.OwnerID != "spouse-b" || r.OwnerAge != 73 || r.Table != "" || r.Divisor != nil || r.Baseline.GrossRMD.Cents() != 0 {
		t.Fatalf("unexpected 2033 spouse-b row: %+v", r)
	}
	// 2035: spouse-a age 76 ($9,917.33, close $225,123.32) and spouse-b age 75 ($10,000.00, close $236,000.00).
	if r := mixedRes.Rows[6]; r.CalendarYear != 2035 || r.OwnerID != "spouse-a" || r.OwnerAge != 76 || r.Baseline.GrossRMD.Cents() != 991733 || r.Baseline.EndingBalance.Cents() != 22512332 {
		t.Fatalf("unexpected 2035 spouse-a row: %+v", r)
	}
	if r := mixedRes.Rows[7]; r.CalendarYear != 2035 || r.OwnerID != "spouse-b" || r.OwnerAge != 75 || r.Table != "III" || r.Divisor == nil || *r.Divisor != 24.6 || r.Baseline.GrossRMD.Cents() != 1000000 || r.Baseline.EndingBalance.Cents() != 23600000 {
		t.Fatalf("unexpected 2035 spouse-b row: %+v", r)
	}
	if mixedRes.Totals.Baseline.GrossRMD.Cents() != 4987668 ||
		mixedRes.Totals.Baseline.TaxableRMD.Cents() != 4987668 ||
		mixedRes.Totals.Baseline.EndingBalance.Cents() != 46112332 {
		t.Fatalf("unexpected mixed cohort combined totals: %+v", mixedRes.Totals.Baseline)
	}

	// 3. Independent $111,000.00 2026 QCD caps ($222,000.00 combined) vs $111,000.01 rejection per spouse.
	capReq := RMDScheduleRequest{
		Owners: []RMDScheduleOwner{
			{ID: "spouse-a", BirthDate: "1953-01-02"},
			{ID: "spouse-b", BirthDate: "1952-06-15"},
		},
		FirstCalendarYear: 2026,
		Years:             1,
		Accounts: []RMDScheduleAccount{
			{ID: "ira-a", OwnerID: "spouse-a", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(265000000)},
			{ID: "ira-b", OwnerID: "spouse-b", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(255000000)},
		},
		QCDElections: []RMDScheduleQCDElection{
			{AccountID: "ira-a", Date: "2026-03-01", Amount: usdPtr(11100000), Qualification: QCDQualificationDirectNoOffset},
			{AccountID: "ira-b", Date: "2026-03-01", Amount: usdPtr(11100000), Qualification: QCDQualificationDirectNoOffset},
		},
	}
	capRes, err := CompareRMDSchedule(ctx, capReq)
	if err != nil || capRes.Status != "complete" {
		t.Fatalf("dual $111k QCD cap failed: %+v (%v)", capRes, err)
	}
	if capRes.Totals.Baseline.GrossRMD.Cents() != 20000000 ||
		capRes.Totals.WithQCD.PaidToCharity.Cents() != 22200000 ||
		capRes.Totals.WithQCD.AppliedQCD.Cents() != 20000000 ||
		capRes.Totals.WithQCD.ExcessQCD.Cents() != 2200000 ||
		capRes.Totals.WithQCD.TaxableRMD.Cents() != 0 ||
		capRes.Totals.WithQCD.EndingBalance.Cents() != 497800000 {
		t.Fatalf("unexpected $222k combined totals: %+v", capRes.Totals)
	}

	// Spouse A $111,000.01 rejected even with $0 for Spouse B.
	capOverA := capReq
	capOverA.QCDElections = []RMDScheduleQCDElection{
		{AccountID: "ira-a", Date: "2026-03-01", Amount: usdPtr(11100001), Qualification: QCDQualificationDirectNoOffset},
	}
	if _, err := CompareRMDSchedule(ctx, capOverA); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected invalid_input for spouse-a $111,000.01, got %v", err)
	} else if ptr, ok := InputPointer(err); !ok || ptr != "/qcdElections/0/amount" {
		t.Fatalf("want pointer /qcdElections/0/amount, got %q (%v)", ptr, err)
	}

	// Spouse B $111,000.01 rejected when Spouse A is at $111,000.00.
	capOverB := capReq
	capOverB.QCDElections = []RMDScheduleQCDElection{
		{AccountID: "ira-a", Date: "2026-03-01", Amount: usdPtr(11100000), Qualification: QCDQualificationDirectNoOffset},
		{AccountID: "ira-b", Date: "2026-03-01", Amount: usdPtr(11100001), Qualification: QCDQualificationDirectNoOffset},
	}
	if _, err := CompareRMDSchedule(ctx, capOverB); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected invalid_input for spouse-b $111,000.01, got %v", err)
	} else if ptr, ok := InputPointer(err); !ok || ptr != "/qcdElections/1/amount" {
		t.Fatalf("want pointer /qcdElections/1/amount, got %q (%v)", ptr, err)
	}

	// Per-owner age-70.5 check: spouse-a (1953) eligible, spouse-b (1960) rejected at /qcdElections/1/date.
	pre70HalfReq := RMDScheduleRequest{
		Owners: []RMDScheduleOwner{
			{ID: "spouse-a", BirthDate: "1953-01-02"},
			{ID: "spouse-b", BirthDate: "1960-01-01"},
		},
		FirstCalendarYear: 2026,
		Years:             1,
		Accounts: []RMDScheduleAccount{
			{ID: "ira-a", OwnerID: "spouse-a", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(26501007)},
			{ID: "ira-b", OwnerID: "spouse-b", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(20001007)},
		},
		QCDElections: []RMDScheduleQCDElection{
			{AccountID: "ira-a", Date: "2026-04-01", Amount: usdPtr(401007), Qualification: QCDQualificationDirectNoOffset},
		},
	}
	pre70Res, err := CompareRMDSchedule(ctx, pre70HalfReq)
	if err != nil || pre70Res.Status != "complete" {
		t.Fatalf("mixed 1953/1960 2026 QCD failed: %+v (%v)", pre70Res, err)
	}
	if pre70Res.Totals.Baseline.GrossRMD.Cents() != 1000038 ||
		pre70Res.Totals.WithQCD.TaxableRMD.Cents() != 599031 ||
		pre70Res.Totals.WithQCD.EndingBalance.Cents() != 45501976 {
		t.Fatalf("unexpected mixed 1953/1960 totals: %+v", pre70Res.Totals)
	}
	pre70HalfReq.QCDElections = append(pre70HalfReq.QCDElections, RMDScheduleQCDElection{
		AccountID: "ira-b", Date: "2026-04-01", Amount: usdPtr(10000), Qualification: QCDQualificationDirectNoOffset,
	})
	if _, err := CompareRMDSchedule(ctx, pre70HalfReq); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected invalid_input for pre-70.5 spouse-b QCD, got %v", err)
	} else if ptr, ok := InputPointer(err); !ok || ptr != "/qcdElections/1/date" {
		t.Fatalf("want pointer /qcdElections/1/date, got %q (%v)", ptr, err)
	}

	// 4. Per-owner Traditional IRA aggregation isolation under 26 CFR §1.408-8 Q&A-9:
	// spouse-a's $25,000 QCD covers spouse-a's $20,000 aggregate IRA RMD ($5,000 excess)
	// and must NOT offset spouse-b's $10,000 IRA RMD.
	aggIsoRes, err := CompareRMDSchedule(ctx, RMDScheduleRequest{
		Owners: []RMDScheduleOwner{
			{ID: "spouse-a", BirthDate: "1953-01-02"},
			{ID: "spouse-b", BirthDate: "1953-01-02"},
		},
		FirstCalendarYear: 2026,
		Years:             1,
		IRARMDMode:        RMDIRAModeAggregate,
		Accounts: []RMDScheduleAccount{
			{ID: "ira-a1", OwnerID: "spouse-a", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(26500000)},
			{ID: "ira-a2", OwnerID: "spouse-a", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(26500000)},
			{ID: "ira-b1", OwnerID: "spouse-b", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(26500000)},
		},
		QCDElections: []RMDScheduleQCDElection{
			{AccountID: "ira-a1", Date: "2026-03-01", Amount: usdPtr(2500000), Qualification: QCDQualificationDirectNoOffset},
		},
		ActualDistributions: []RMDScheduleActualDistribution{
			{AccountID: "ira-a1", CalendarYear: 2026, Amount: usdPtr(2000000)},
		},
	})
	if err != nil || aggIsoRes.Status != "complete" {
		t.Fatalf("per-owner aggregate isolation failed: %+v (%v)", aggIsoRes, err)
	}
	if aggIsoRes.Rows[0].WithQCD.AppliedQCD.Cents() != 2000000 ||
		aggIsoRes.Rows[0].WithQCD.ExcessQCD.Cents() != 500000 ||
		aggIsoRes.Rows[1].WithQCD.TaxableRMD.Cents() != 0 ||
		aggIsoRes.Rows[2].WithQCD.TaxableRMD.Cents() != 1000000 ||
		aggIsoRes.Rows[2].Baseline.Shortfall != nil ||
		aggIsoRes.Totals.WithQCD.AppliedQCD.Cents() != 2000000 ||
		aggIsoRes.Totals.WithQCD.ExcessQCD.Cents() != 500000 ||
		aggIsoRes.Totals.WithQCD.TaxableRMD.Cents() != 1000000 {
		t.Fatalf("aggregate mode leaked across spouses: rows=%+v totals=%+v", aggIsoRes.Rows, aggIsoRes.Totals)
	}

	// 5. Ambiguous and invalid owner-to-account mappings fail with exact RFC 6901 pointers.
	for _, tc := range []struct {
		name    string
		req     RMDScheduleRequest
		pointer string
	}{
		{
			name: "owners combined with ownerBirthDate",
			req: RMDScheduleRequest{
				OwnerBirthDate:    "1953-01-02",
				Owners:            []RMDScheduleOwner{{ID: "spouse-a", BirthDate: "1953-01-02"}},
				FirstCalendarYear: 2026,
				Years:             1,
				Accounts:          []RMDScheduleAccount{{ID: "ira-a", OwnerID: "spouse-a", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(1000000)}},
			},
			pointer: "/owners",
		},
		{
			name: "duplicate owner id",
			req: RMDScheduleRequest{
				Owners: []RMDScheduleOwner{
					{ID: "spouse-a", BirthDate: "1953-01-02"},
					{ID: "spouse-a", BirthDate: "1954-01-02"},
				},
				FirstCalendarYear: 2026,
				Years:             1,
				Accounts:          []RMDScheduleAccount{{ID: "ira-a", OwnerID: "spouse-a", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(1000000)}},
			},
			pointer: "/owners/1/id",
		},
		{
			name: "blank owner id",
			req: RMDScheduleRequest{
				Owners:            []RMDScheduleOwner{{ID: " ", BirthDate: "1953-01-02"}},
				FirstCalendarYear: 2026,
				Years:             1,
				Accounts:          []RMDScheduleAccount{{ID: "ira-a", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(1000000)}},
			},
			pointer: "/owners/0/id",
		},
		{
			name: "bad owner birthDate",
			req: RMDScheduleRequest{
				Owners:            []RMDScheduleOwner{{ID: "spouse-a", BirthDate: "1953-02-30"}},
				FirstCalendarYear: 2026,
				Years:             1,
				Accounts:          []RMDScheduleAccount{{ID: "ira-a", OwnerID: "spouse-a", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(1000000)}},
			},
			pointer: "/owners/0/birthDate",
		},
		{
			name: "ambiguous missing account ownerId with multiple owners",
			req: RMDScheduleRequest{
				Owners: []RMDScheduleOwner{
					{ID: "spouse-a", BirthDate: "1953-01-02"},
					{ID: "spouse-b", BirthDate: "1960-01-01"},
				},
				FirstCalendarYear: 2026,
				Years:             1,
				Accounts: []RMDScheduleAccount{
					{ID: "ira-a", OwnerID: "spouse-a", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(1000000)},
					{ID: "ira-b", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(1000000)},
				},
			},
			pointer: "/accounts/1/ownerId",
		},
		{
			name: "unknown account ownerId",
			req: RMDScheduleRequest{
				Owners: []RMDScheduleOwner{
					{ID: "spouse-a", BirthDate: "1953-01-02"},
					{ID: "spouse-b", BirthDate: "1960-01-01"},
				},
				FirstCalendarYear: 2026,
				Years:             1,
				Accounts: []RMDScheduleAccount{
					{ID: "ira-a", OwnerID: "spouse-c", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(1000000)},
				},
			},
			pointer: "/accounts/0/ownerId",
		},
		{
			name: "single-owner ownerBirthDate with account ownerId",
			req: RMDScheduleRequest{
				OwnerBirthDate:    "1953-01-02",
				FirstCalendarYear: 2026,
				Years:             1,
				Accounts: []RMDScheduleAccount{
					{ID: "ira-a", OwnerID: "spouse-a", Type: RMDAccountTraditionalIRA, PriorDecemberBalance: usdPtr(1000000)},
				},
			},
			pointer: "/accounts/0/ownerId",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := CompareRMDSchedule(ctx, tc.req); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("got %v, want ErrInvalidInput", err)
			} else if ptr, ok := InputPointer(err); !ok || ptr != tc.pointer {
				t.Fatalf("got pointer %q, want %q (%v)", ptr, tc.pointer, err)
			}
		})
	}
}
