package planning

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
)

func repeatedUSD(amount USD, months int) []USD {
	out := make([]USD, months)
	for i := range out {
		out[i] = amount
	}
	return out
}

func zeroReturns(months int) RealReturns {
	return make(RealReturns, months)
}

func TestSpendingPolicyOmittedPreservesFixedScheduleByteForByte(t *testing.T) {
	m := USDFromCents
	q := PathSeverityRequest{
		StartingBalance: m(20000),
		Withdrawals:     []USD{m(9000), m(9000)},
		Paths: []SpendingReturnPath{
			{ID: "LH", EquityReturns: RealReturns{-0.2, 0.25}},
			{ID: "HL", EquityReturns: RealReturns{0.25, -0.2}},
		},
	}
	res, err := AssessSpendingPaths(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"minMonthlySpending", "totalSpendingDelivered", "maxSpendingCutPct"} {
		if bytes.Contains(raw, []byte(field)) {
			t.Fatalf("omitted spendingPolicy unexpectedly emitted %q in JSON: %s", field, raw)
		}
	}
	for _, o := range res.Outcomes {
		if o.MinMonthlySpending != nil || o.TotalSpendingDelivered != nil || o.MaxSpendingCutPct != nil {
			t.Fatalf("omitted spendingPolicy should leave dynamic fields nil: %+v", o)
		}
	}
}

func TestSpendingPolicyNeutralSmileMatchesFixedSchedule(t *testing.T) {
	m := USDFromCents
	base := PathSeverityRequest{
		StartingBalance:      m(20000),
		Withdrawals:          []USD{m(9000), m(9000)},
		EquityAllocation:     new(0.6),
		CashFraction:         0.1,
		CashAnnualRealReturn: 0.02,
		AnnualFee:            0.005,
		Paths: []SpendingReturnPath{
			{ID: "LH", EquityReturns: RealReturns{-0.2, 0.25}, BondReturns: RealReturns{0.02, 0.01}},
			{ID: "HL", EquityReturns: RealReturns{0.25, -0.2}, BondReturns: RealReturns{0.01, 0.02}},
			{ID: "LL", EquityReturns: RealReturns{-0.2, -0.2}, BondReturns: RealReturns{-0.05, -0.05}},
			{ID: "HH", EquityReturns: RealReturns{0.25, 0.25}, BondReturns: RealReturns{0.03, 0.03}},
		},
	}
	fixed, err := AssessSpendingPaths(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	dynReq := base
	dynReq.SpendingPolicy = &SpendingPolicy{
		Kind:       SpendingPolicySmile,
		StartAge:   new(65),
		SmileBands: []SmileAgeBand{{MinAge: 0, Multiplier: 1.0}},
	}
	dyn, err := AssessSpendingPaths(t.Context(), dynReq)
	if err != nil {
		t.Fatal(err)
	}
	if dyn.FundedCount != fixed.FundedCount || dyn.FailedCount != fixed.FailedCount ||
		dyn.MeanUnpaidAll != fixed.MeanUnpaidAll || dyn.WorstUnpaid != fixed.WorstUnpaid ||
		dyn.UnpaidPercentiles != fixed.UnpaidPercentiles || dyn.EndingBalancePercentiles != fixed.EndingBalancePercentiles {
		t.Fatalf("neutral smile diverged from fixed schedule:\nfixed=%+v\ndyn=%+v", fixed, dyn)
	}
	for i := range fixed.Outcomes {
		fo, do := fixed.Outcomes[i], dyn.Outcomes[i]
		if fo.Funded != do.Funded || fo.MonthsFunded != do.MonthsFunded ||
			fo.FirstShortfall != do.FirstShortfall || fo.TotalUnpaid != do.TotalUnpaid ||
			fo.EndingBalance != do.EndingBalance || math.Abs(fo.MaxMarketDrawdown-do.MaxMarketDrawdown) > 1e-12 {
			t.Fatalf("path %s diverged:\nfixed=%+v\ndyn=%+v", fo.ID, fo, do)
		}
		if do.MinMonthlySpending == nil || do.TotalSpendingDelivered == nil || do.MaxSpendingCutPct == nil {
			t.Fatalf("path %s missing dynamic metrics: %+v", do.ID, do)
		}
	}
}

func TestSpendingPolicyGuardrailsTwoAndThreeYearDerivations(t *testing.T) {
	m := USDFromCents
	// Hand-derived 2-year crash (-25% month 1) and boom (+40% month 1) paths.
	// Start $100,000, baseline $500/mo ($6,000/yr => r0 = 6.0%).
	// Lower guardrail +20% => cut if rate > 7.2%; upper guardrail -20% => raise if rate < 4.8%.
	crash2Y := zeroReturns(24)
	crash2Y[0] = -0.25
	boom2Y := zeroReturns(24)
	boom2Y[0] = 0.40
	mildDown2Y := zeroReturns(24)
	mildDown2Y[0] = -0.10

	t.Run("2y-cut-and-raise", func(t *testing.T) {
		res, err := AssessSpendingPaths(t.Context(), PathSeverityRequest{
			StartingBalance: m(10000000),
			Withdrawals:     repeatedUSD(m(50000), 24),
			Paths: []SpendingReturnPath{
				{ID: "crash", EquityReturns: crash2Y},
				{ID: "boom", EquityReturns: boom2Y},
			},
			SpendingPolicy: &SpendingPolicy{Kind: SpendingPolicyGuardrails},
		})
		if err != nil {
			t.Fatal(err)
		}
		// Crash: Y1 end = $75,000 - $6,000 = $69,000. Rate 6000/69000 = 8.6957% > 7.2% => cut 10% to $450/mo.
		// Y2 total = $5,400, ending = $63,600, totalDelivered = $11,400, minMonthly = $450, maxCut = 0.10.
		c := res.Outcomes[0]
		if !c.Funded || c.EndingBalance != m(6360000) || *c.MinMonthlySpending != m(45000) ||
			*c.TotalSpendingDelivered != m(1140000) || math.Abs(*c.MaxSpendingCutPct-0.10) > 1e-12 {
			t.Fatalf("crash outcome mismatch: %+v", c)
		}
		// Boom: Y1 end = $140,000 - $6,000 = $134,000. Rate 6000/134000 = 4.4776% < 4.8% => raise 10% to $550/mo.
		// Y2 total = $6,600, ending = $127,400, totalDelivered = $12,600, minMonthly = $500, maxCut = 0.
		b := res.Outcomes[1]
		if !b.Funded || b.EndingBalance != m(12740000) || *b.MinMonthlySpending != m(50000) ||
			*b.TotalSpendingDelivered != m(1260000) || *b.MaxSpendingCutPct != 0 {
			t.Fatalf("boom outcome mismatch: %+v", b)
		}
	})

	t.Run("2y-inflation-freeze-moderate-and-severe", func(t *testing.T) {
		res, err := AssessSpendingPaths(t.Context(), PathSeverityRequest{
			StartingBalance: m(10000000),
			Withdrawals:     repeatedUSD(m(50000), 24),
			Paths: []SpendingReturnPath{
				{ID: "mild", EquityReturns: mildDown2Y},
				{ID: "severe", EquityReturns: crash2Y},
			},
			SpendingPolicy: &SpendingPolicy{
				Kind:            SpendingPolicyGuardrails,
				AnnualInflation: new(0.03),
				InflationFreeze: new(true),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		// Mild (-10%): Y1 end = $84,000. Rate = 6000/84000 = 7.1429% > 6.0% (and prior return < 0) =>
		// inflation freeze: round($500 / 1.03) = $485.44/mo ($5,825.28/yr).
		// Post-freeze rate = 5825.28/84000 = 6.9349% <= 7.2% => no capital-preservation cut.
		// Ending = $84,000 - $5,825.28 = $78,174.72; delivered = $11,825.28; maxCut = (50000-48544)/50000 = 0.02912.
		mild := res.Outcomes[0]
		if !mild.Funded || mild.EndingBalance != m(7817472) || *mild.MinMonthlySpending != m(48544) ||
			*mild.TotalSpendingDelivered != m(1182528) || math.Abs(*mild.MaxSpendingCutPct-0.02912) > 1e-12 {
			t.Fatalf("mild freeze outcome mismatch: %+v", mild)
		}
		// Severe (-25%): Y1 end = $69,000. Freeze -> $485.44/mo ($5,825.28/yr).
		// Rate 5825.28/69000 = 8.4424% > 7.2% => 10% cut: round($485.44 * 0.90) = $436.90/mo ($5,242.80/yr).
		// Ending = $69,000 - $5,242.80 = $63,757.20; delivered = $11,242.80; maxCut = 6310/50000 = 0.1262.
		sev := res.Outcomes[1]
		if !sev.Funded || sev.EndingBalance != m(6375720) || *sev.MinMonthlySpending != m(43690) ||
			*sev.TotalSpendingDelivered != m(1124280) || math.Abs(*sev.MaxSpendingCutPct-0.1262) > 1e-12 {
			t.Fatalf("severe freeze+cut outcome mismatch: %+v", sev)
		}

		// With inflationFreeze=false on mild down year: no freeze and no cut ($500/mo throughout).
		noFreeze, err := AssessSpendingPaths(t.Context(), PathSeverityRequest{
			StartingBalance: m(10000000),
			Withdrawals:     repeatedUSD(m(50000), 24),
			Paths:           []SpendingReturnPath{{ID: "mild", EquityReturns: mildDown2Y}},
			SpendingPolicy: &SpendingPolicy{
				Kind:            SpendingPolicyGuardrails,
				AnnualInflation: new(0.03),
				InflationFreeze: new(false),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		nf := noFreeze.Outcomes[0]
		if nf.EndingBalance != m(7800000) || *nf.MinMonthlySpending != m(50000) || *nf.MaxSpendingCutPct != 0 {
			t.Fatalf("inflationFreeze=false mismatch: %+v", nf)
		}
	})

	t.Run("3y-double-cut-floor-ceiling-and-horizon-gate", func(t *testing.T) {
		crash3Y := zeroReturns(36)
		crash3Y[0] = -0.25
		crash3Y[12] = -0.25
		boom3Y := zeroReturns(36)
		boom3Y[0] = 0.40

		// Unclamped 3-year double cut:
		// Y1: $100,000*0.75 - $6,000 = $69,000.
		// Y2: cut to $450/mo; $69,000*0.75 - $5,400 = $51,750 - $5,400 = $46,350.
		// Y3: 5400/46350 = 11.65% > 7.2% => cut to $405/mo; $46,350 - $4,860 = $41,490.
		// Delivered = $6,000 + $5,400 + $4,860 = $16,260; min = $405; maxCut = 0.19.
		res, err := AssessSpendingPaths(t.Context(), PathSeverityRequest{
			StartingBalance: m(10000000),
			Withdrawals:     repeatedUSD(m(50000), 36),
			Paths:           []SpendingReturnPath{{ID: "crash3y", EquityReturns: crash3Y}},
			SpendingPolicy:  &SpendingPolicy{Kind: SpendingPolicyGuardrails},
		})
		if err != nil {
			t.Fatal(err)
		}
		o := res.Outcomes[0]
		if o.EndingBalance != m(4149000) || *o.MinMonthlySpending != m(40500) ||
			*o.TotalSpendingDelivered != m(1626000) || math.Abs(*o.MaxSpendingCutPct-0.19) > 1e-12 {
			t.Fatalf("3y double cut mismatch: %+v", o)
		}

		// With floorMonthly=$420 and ceilingMonthly=$525:
		clamped, err := AssessSpendingPaths(t.Context(), PathSeverityRequest{
			StartingBalance: m(10000000),
			Withdrawals:     repeatedUSD(m(50000), 36),
			Paths: []SpendingReturnPath{
				{ID: "crash3y", EquityReturns: crash3Y},
				{ID: "boom3y", EquityReturns: boom3Y},
			},
			SpendingPolicy: &SpendingPolicy{
				Kind:           SpendingPolicyGuardrails,
				FloorMonthly:   new(m(42000)),
				CeilingMonthly: new(m(52500)),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		// Crash clamped: Y3 $405 -> $420 ($5,040), ending = $46,350 - $5,040 = $41,310, delivered = $16,440, maxCut = 0.16.
		cc := clamped.Outcomes[0]
		if cc.EndingBalance != m(4131000) || *cc.MinMonthlySpending != m(42000) ||
			*cc.TotalSpendingDelivered != m(1644000) || math.Abs(*cc.MaxSpendingCutPct-0.16) > 1e-12 {
			t.Fatalf("clamped crash mismatch: %+v", cc)
		}
		// Boom clamped: Y1 $500 ($6,000, end $134,000); Y2 raise $550 -> $525 ($6,300, end $127,700);
		// Y3 rate 6300/127700 = 4.93% (inside [4.8%, 7.2%]) => stays $525 ($6,300, end $121,400); delivered = $18,600.
		bc := clamped.Outcomes[1]
		if bc.EndingBalance != m(12140000) || *bc.MinMonthlySpending != m(50000) ||
			*bc.TotalSpendingDelivered != m(1860000) || *bc.MaxSpendingCutPct != 0 {
			t.Fatalf("clamped boom mismatch: %+v", bc)
		}

		// With horizonGateYears=1: Y2 (24 months left > 12) cuts to $450, Y3 (12 months left <= 12) skips cut ($450).
		gated, err := AssessSpendingPaths(t.Context(), PathSeverityRequest{
			StartingBalance: m(10000000),
			Withdrawals:     repeatedUSD(m(50000), 36),
			Paths:           []SpendingReturnPath{{ID: "crash3y", EquityReturns: crash3Y}},
			SpendingPolicy: &SpendingPolicy{
				Kind:             SpendingPolicyGuardrails,
				HorizonGateYears: new(1),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		g := gated.Outcomes[0]
		// Y3 stays $450 ($5,400): ending = $46,350 - $5,400 = $40,950, delivered = $16,800, min = $450, maxCut = 0.10.
		if g.EndingBalance != m(4095000) || *g.MinMonthlySpending != m(45000) ||
			*g.TotalSpendingDelivered != m(1680000) || math.Abs(*g.MaxSpendingCutPct-0.10) > 1e-12 {
			t.Fatalf("horizonGateYears=1 mismatch: %+v", g)
		}
	})
}

func TestSpendingPolicyVPWDerivations(t *testing.T) {
	m := USDFromCents
	// 3-year VPW at 5% expected real return, 0% actual returns, $120,000 start:
	// Y1 (n=3): rate = 441/1261 => monthly = round(120000*441/1261/12) = $3,497.22 ($41,966.64), end = $78,033.36
	// Y2 (n=2): rate = 21/41   => monthly = round(78033.36*21/41/12) = $3,330.69 ($39,968.28), end = $38,065.08
	// Y3 (n=1): rate = 1       => monthly = 38065.08/12 = $3,172.09 ($38,065.08), end = $0.00.
	res3Y, err := AssessSpendingPaths(t.Context(), PathSeverityRequest{
		StartingBalance: m(12000000),
		Withdrawals:     repeatedUSD(m(350000), 36),
		Paths:           []SpendingReturnPath{{ID: "flat3y", EquityReturns: zeroReturns(36)}},
		SpendingPolicy:  &SpendingPolicy{Kind: SpendingPolicyVPW, VPWReturn: new(0.05)},
	})
	if err != nil {
		t.Fatal(err)
	}
	o := res3Y.Outcomes[0]
	wantCut := float64(350000-317209) / float64(350000)
	if !o.Funded || o.EndingBalance != m(0) || *o.MinMonthlySpending != m(317209) ||
		*o.TotalSpendingDelivered != m(12000000) || math.Abs(*o.MaxSpendingCutPct-wantCut) > 1e-12 {
		t.Fatalf("3y VPW mismatch: %+v", o)
	}

	// 2-year VPW crash (-20% month 1, 0% rest): avoids ruin by cutting Year 2 to $2,878.05/mo.
	// Y1 (n=2, 5%): $5,121.95/mo ($61,463.40), end = $96,000 - $61,463.40 = $34,536.60.
	// Y2 (n=1): $34,536.60/12 = $2,878.05/mo ($34,536.60), end = $0.00.
	crash2Y := zeroReturns(24)
	crash2Y[0] = -0.20
	res2Y, err := AssessSpendingPaths(t.Context(), PathSeverityRequest{
		StartingBalance: m(12000000),
		Withdrawals:     repeatedUSD(m(500000), 24),
		Paths:           []SpendingReturnPath{{ID: "crash2y", EquityReturns: crash2Y}},
		SpendingPolicy:  &SpendingPolicy{Kind: SpendingPolicyVPW}, // defaults to vpwReturn=0.05
	})
	if err != nil {
		t.Fatal(err)
	}
	c := res2Y.Outcomes[0]
	if !c.Funded || c.EndingBalance != m(0) || *c.MinMonthlySpending != m(287805) ||
		*c.TotalSpendingDelivered != m(9600000) || math.Abs(*c.MaxSpendingCutPct-0.42439) > 1e-12 {
		t.Fatalf("2y VPW crash mismatch: %+v", c)
	}

	// Same 2-year VPW crash with $4,000/mo floor: demonstrates lifestyle-floor vs ruin tradeoff.
	// Y2 has $34,536.60 against $4,000/mo: funds 8 months ($32,000), month 21 pays $2,536.60 (shortfall $1,463.40),
	// months 22-24 unpaid ($12,000) => TotalUnpaid = $13,463.40, FirstUnfundedMonth = 21, delivered = $96,000.00.
	floored, err := AssessSpendingPaths(t.Context(), PathSeverityRequest{
		StartingBalance: m(12000000),
		Withdrawals:     repeatedUSD(m(500000), 24),
		Paths:           []SpendingReturnPath{{ID: "crash2y", EquityReturns: crash2Y}},
		SpendingPolicy:  &SpendingPolicy{Kind: SpendingPolicyVPW, FloorMonthly: new(m(400000))},
	})
	if err != nil {
		t.Fatal(err)
	}
	f := floored.Outcomes[0]
	if f.Funded || f.MonthsFunded != 20 || f.FirstUnfundedMonth == nil || *f.FirstUnfundedMonth != 21 ||
		f.FirstShortfall != m(146340) || f.TotalUnpaid != m(1346340) || f.EndingBalance != m(0) ||
		*f.MinMonthlySpending != m(0) || *f.TotalSpendingDelivered != m(9600000) || *f.MaxSpendingCutPct != 1.0 {
		t.Fatalf("floored VPW crash mismatch: %+v", f)
	}

	// Zero-return VPW check (3-year $120,000, vpwReturn=0):
	// Y1: $3,333.33 ($39,999.96, end $80,000.04); Y2: $3,333.34 ($40,000.08, end $39,999.96); Y3: $3,333.33 ($39,999.96, end $0).
	zeroVPW, err := AssessSpendingPaths(t.Context(), PathSeverityRequest{
		StartingBalance: m(12000000),
		Withdrawals:     repeatedUSD(m(350000), 36),
		Paths:           []SpendingReturnPath{{ID: "flat", EquityReturns: zeroReturns(36)}},
		SpendingPolicy:  &SpendingPolicy{Kind: SpendingPolicyVPW, VPWReturn: new(0.0)},
	})
	if err != nil {
		t.Fatal(err)
	}
	z := zeroVPW.Outcomes[0]
	if !z.Funded || z.EndingBalance != m(0) || *z.MinMonthlySpending != m(333333) || *z.TotalSpendingDelivered != m(12000000) {
		t.Fatalf("zero-return VPW mismatch: %+v", z)
	}
}

func TestSpendingPolicyPercentOfPortfolioAndSmileDerivations(t *testing.T) {
	m := USDFromCents
	// Percent-of-portfolio: $120,000 start, 4%/yr, baseline $400/mo, -25% in month 1, 0% rest (24 months).
	// Y1: $400/mo ($4,800), end = $90,000 - $4,800 = $85,200.
	// Y2: $85,200 * 0.04 / 12 = $284.00/mo ($3,408), end = $81,792.
	// Delivered = $8,208, min = $284, maxCut = (400-284)/400 = 0.29.
	crash2Y := zeroReturns(24)
	crash2Y[0] = -0.25
	pctRes, err := AssessSpendingPaths(t.Context(), PathSeverityRequest{
		StartingBalance: m(12000000),
		Withdrawals:     repeatedUSD(m(40000), 24),
		Paths:           []SpendingReturnPath{{ID: "crash", EquityReturns: crash2Y}},
		SpendingPolicy:  &SpendingPolicy{Kind: SpendingPolicyPercentOfPortfolio, WithdrawalRate: new(0.04)},
	})
	if err != nil {
		t.Fatal(err)
	}
	po := pctRes.Outcomes[0]
	if !po.Funded || po.EndingBalance != m(8179200) || *po.MinMonthlySpending != m(28400) ||
		*po.TotalSpendingDelivered != m(820800) || math.Abs(*po.MaxSpendingCutPct-0.29) > 1e-12 {
		t.Fatalf("percent_of_portfolio mismatch: %+v", po)
	}

	// Default age-banded smile (<75: 1.00, 75-84: 0.90, 85+: 0.95) at startAge=74 over 24 months:
	// Y1 (age 74): $1,000/mo ($12,000); Y2 (age 75): $900/mo ($10,800); end = $30,000 - $22,800 = $7,200.
	defaultSmile, err := AssessSpendingPaths(t.Context(), PathSeverityRequest{
		StartingBalance: m(3000000),
		Withdrawals:     repeatedUSD(m(100000), 24),
		Paths:           []SpendingReturnPath{{ID: "flat", EquityReturns: zeroReturns(24)}},
		SpendingPolicy:  &SpendingPolicy{Kind: SpendingPolicySmile, StartAge: new(74)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ds := defaultSmile.Outcomes[0]
	if !ds.Funded || ds.EndingBalance != m(720000) || *ds.MinMonthlySpending != m(90000) ||
		*ds.TotalSpendingDelivered != m(2280000) || math.Abs(*ds.MaxSpendingCutPct-0.10) > 1e-12 {
		t.Fatalf("default smile mismatch: %+v", ds)
	}

	// Custom 3-year age-banded smile: age 74 -> 1.00 ($1,000), age 75 -> 0.85 ($850), age 76 -> 0.95 ($950).
	// Total = $12,000 + $10,200 + $11,400 = $33,600; end = $40,000 - $33,600 = $6,400; maxCut = 0.15.
	customSmile, err := AssessSpendingPaths(t.Context(), PathSeverityRequest{
		StartingBalance: m(4000000),
		Withdrawals:     repeatedUSD(m(100000), 36),
		Paths:           []SpendingReturnPath{{ID: "flat3y", EquityReturns: zeroReturns(36)}},
		SpendingPolicy: &SpendingPolicy{
			Kind:     SpendingPolicySmile,
			StartAge: new(74),
			SmileBands: []SmileAgeBand{
				{MinAge: 65, Multiplier: 1.00},
				{MinAge: 75, Multiplier: 0.85},
				{MinAge: 76, Multiplier: 0.95},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cs := customSmile.Outcomes[0]
	if !cs.Funded || cs.EndingBalance != m(640000) || *cs.MinMonthlySpending != m(85000) ||
		*cs.TotalSpendingDelivered != m(3360000) || math.Abs(*cs.MaxSpendingCutPct-0.15) > 1e-12 {
		t.Fatalf("custom 3y smile mismatch: %+v", cs)
	}
}

func TestSpendingPolicyValidationAndJSONPointers(t *testing.T) {
	m := USDFromCents
	cases := []struct {
		name        string
		policy      *SpendingPolicy
		wantPointer string
	}{
		{"invalid-kind", &SpendingPolicy{Kind: "bucket"}, "/spendingPolicy/kind"},
		{"floor-exceeds-ceiling", &SpendingPolicy{Kind: SpendingPolicyGuardrails, FloorMonthly: new(m(60000)), CeilingMonthly: new(m(50000))}, "/spendingPolicy/floorMonthly"},
		{"negative-floor", &SpendingPolicy{Kind: SpendingPolicyGuardrails, FloorMonthly: new(m(-1))}, "/spendingPolicy/floorMonthly"},
		{"upper-guardrail-out-of-range", &SpendingPolicy{Kind: SpendingPolicyGuardrails, UpperGuardrail: new(1.0)}, "/spendingPolicy/upperGuardrail"},
		{"lower-guardrail-zero", &SpendingPolicy{Kind: SpendingPolicyGuardrails, LowerGuardrail: new(0.0)}, "/spendingPolicy/lowerGuardrail"},
		{"cut-pct-one", &SpendingPolicy{Kind: SpendingPolicyGuardrails, CutPct: new(1.0)}, "/spendingPolicy/cutPct"},
		{"raise-pct-negative", &SpendingPolicy{Kind: SpendingPolicyGuardrails, RaisePct: new(-0.1)}, "/spendingPolicy/raisePct"},
		{"annual-inflation-one", &SpendingPolicy{Kind: SpendingPolicyGuardrails, AnnualInflation: new(1.0)}, "/spendingPolicy/annualInflation"},
		{"horizon-gate-negative", &SpendingPolicy{Kind: SpendingPolicyGuardrails, HorizonGateYears: new(-1)}, "/spendingPolicy/horizonGateYears"},
		{"vpw-return-on-guardrails", &SpendingPolicy{Kind: SpendingPolicyGuardrails, VPWReturn: new(0.05)}, "/spendingPolicy/vpwReturn"},
		{"vpw-return-minus-one", &SpendingPolicy{Kind: SpendingPolicyVPW, VPWReturn: new(-1.0)}, "/spendingPolicy/vpwReturn"},
		{"missing-withdrawal-rate", &SpendingPolicy{Kind: SpendingPolicyPercentOfPortfolio}, "/spendingPolicy/withdrawalRate"},
		{"withdrawal-rate-zero", &SpendingPolicy{Kind: SpendingPolicyPercentOfPortfolio, WithdrawalRate: new(0.0)}, "/spendingPolicy/withdrawalRate"},
		{"withdrawal-rate-on-vpw", &SpendingPolicy{Kind: SpendingPolicyVPW, WithdrawalRate: new(0.04)}, "/spendingPolicy/withdrawalRate"},
		{"smile-missing-start-age", &SpendingPolicy{Kind: SpendingPolicySmile}, "/spendingPolicy/startAge"},
		{"smile-unsorted-bands", &SpendingPolicy{Kind: SpendingPolicySmile, StartAge: new(65), SmileBands: []SmileAgeBand{{MinAge: 75, Multiplier: 0.9}, {MinAge: 75, Multiplier: 0.85}}}, "/spendingPolicy/smileBands/1/minAge"},
		{"smile-negative-multiplier", &SpendingPolicy{Kind: SpendingPolicySmile, StartAge: new(65), SmileBands: []SmileAgeBand{{MinAge: 75, Multiplier: -0.1}}}, "/spendingPolicy/smileBands/0/multiplier"},
		{"guardrails-field-on-smile", &SpendingPolicy{Kind: SpendingPolicySmile, StartAge: new(65), CutPct: new(0.1)}, "/spendingPolicy/cutPct"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := AssessSpendingPaths(t.Context(), PathSeverityRequest{
				StartingBalance: m(1000000),
				Withdrawals:     []USD{m(10000)},
				Paths:           []SpendingReturnPath{{ID: "p", EquityReturns: RealReturns{0}}},
				SpendingPolicy:  tc.policy,
			})
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			ptr, ok := InputPointer(err)
			if !ok || ptr != tc.wantPointer {
				t.Fatalf("pointer = (%q, %v), want %q (err=%v)", ptr, ok, tc.wantPointer, err)
			}
		})
	}

	// Unknown JSON keys and missing SmileAgeBand multiplier must be rejected.
	var p SpendingPolicy
	if err := json.Unmarshal([]byte(`{"kind":"guardrails","unknownKey":1}`), &p); err == nil {
		t.Fatal("expected unknownKey to fail UnmarshalJSON")
	}
	var b SmileAgeBand
	if err := json.Unmarshal([]byte(`{"minAge":75}`), &b); err == nil || !strings.Contains(err.Error(), "multiplier") {
		t.Fatalf("expected missing multiplier error, got %v", err)
	}
}

func TestSeededAndSavedSpendingPathsWithSpendingPolicy(t *testing.T) {
	m := USDFromCents
	// Seeded simulation passes spendingPolicy through and stays deterministic.
	simReq := SeededSpendingRequest{
		StartingBalance: m(10000000),
		Withdrawals:     repeatedUSD(m(50000), 24),
		Seed:            47,
		PathCount:       4,
		History: &MonthlyReturnHistory{
			Source:        "Synthetic 2-month",
			FirstMonth:    "2000-01",
			EquityReturns: RealReturns{-0.05, 0.04},
		},
		SpendingPolicy: &SpendingPolicy{Kind: SpendingPolicyVPW, VPWReturn: new(0.05)},
	}
	sim1, err := SimulateSpendingPaths(t.Context(), simReq)
	if err != nil {
		t.Fatal(err)
	}
	sim2, err := SimulateSpendingPaths(t.Context(), simReq)
	if err != nil {
		t.Fatal(err)
	}
	if len(sim1.Assessment.Outcomes) != 4 || sim1.Assessment.Outcomes[0].TotalSpendingDelivered == nil {
		t.Fatalf("expected dynamic outcomes on seeded simulation: %+v", sim1.Assessment)
	}
	b1, _ := json.Marshal(sim1)
	b2, _ := json.Marshal(sim2)
	if !bytes.Equal(b1, b2) {
		t.Fatalf("seeded dynamic simulation not deterministic")
	}

	// Saved household scenario auto-resolves startAge for smile when omitted.
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	desired := m(1200000) // $12,000/yr = $1,000/mo
	plan := Plan{
		Age:                new(74.0),
		RetirementAge:      new(65.0),
		LifeExpectancy:     new(90.0),
		Years:              16,
		DesiredAnnualSpend: &desired,
		SafeWithdrawalRate: new(0.04),
		InflationRate:      new(0.02),
		Stocks:             Stocks{InitialValue: m(3000000), AnnualAppreciationRate: 0.05},
		Cash:               &Cash{InitialValue: m(0), AnnualAppreciationRate: 0.0},
	}
	if _, err := h.CreateScenario(t.Context(), "smile-retire", plan); err != nil {
		t.Fatal(err)
	}
	savedSmile, err := h.SimulateSpendingPaths(t.Context(), SavedSpendingPathsRequest{
		Scenario:       "smile-retire",
		Months:         24,
		Seed:           7,
		PathCount:      2,
		SpendingPolicy: &SpendingPolicy{Kind: SpendingPolicySmile}, // StartAge omitted -> resolved from plan.Age (74)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range savedSmile.Simulation.Assessment.Outcomes {
		if out.MinMonthlySpending == nil || out.TotalSpendingDelivered == nil || out.MaxSpendingCutPct == nil {
			t.Fatalf("saved-spending-paths smile missing dynamic fields: %+v", out)
		}
		if out.MinMonthlySpending.Cents() > m(90000).Cents() {
			t.Fatalf("expected age-75 smile band (<= $900.00/mo) from auto-resolved age 74, got %s", out.MinMonthlySpending)
		}
	}
}
