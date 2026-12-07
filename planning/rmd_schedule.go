package planning

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/retirement"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const (
	// RMDAccountTraditionalIRA is a fully pretax traditional IRA eligible for both RMDs and QCDs.
	RMDAccountTraditionalIRA = "traditional_ira"
	// RMDAccountWorkplacePretax is a former-employer, fully pretax defined-contribution plan
	// subject to RMDs and ineligible for QCDs.
	RMDAccountWorkplacePretax = "workplace_pretax"
	// QCDQualificationDirectNoOffset confirms a direct trustee transfer to an eligible charity
	// with zero post-70½ deductible traditional IRA contribution offset under IRC §408(d)(8).
	QCDQualificationDirectNoOffset = "direct_eligible_charity_no_offset"
)

// RMDScheduleRequest compares multi-year required minimum distributions with and
// without dated Qualified Charitable Distributions for one living original owner.
type RMDScheduleRequest struct {
	OwnerBirthDate       string                   `json:"ownerBirthDate"`
	FirstCalendarYear    int                      `json:"firstCalendarYear"`
	Years                int                      `json:"years"`
	Accounts             []RMDScheduleAccount     `json:"accounts"`
	QCDElections         []RMDScheduleQCDElection `json:"qcdElections,omitempty"`
	SpecialCircumstances []string                 `json:"specialCircumstances,omitempty"`
}

// RMDScheduleAccount describes one fully pretax retirement account owned by the
// living original owner. Each account funds its own RMD in the distribution year.
type RMDScheduleAccount struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	PriorDecemberBalance *USD   `json:"priorDecemberBalance"`
	AnnualReturnBps      int    `json:"annualReturnBps,omitempty"`
	SoleSpouseBirthDate  string `json:"soleSpouseBirthDate,omitempty"`
}

// RMDScheduleQCDElection represents one direct IRA trustee transfer to a qualifying charity.
type RMDScheduleQCDElection struct {
	AccountID     string `json:"accountId"`
	Date          string `json:"date"`
	Amount        *USD   `json:"amount"`
	Qualification string `json:"qualification"`
}

func (q *RMDScheduleRequest) UnmarshalJSON(raw []byte) error {
	type wire RMDScheduleRequest
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	*q = RMDScheduleRequest(w)
	return nil
}

func (a *RMDScheduleAccount) UnmarshalJSON(raw []byte) error {
	type wire struct {
		ID                   string  `json:"id"`
		Type                 string  `json:"type"`
		PriorDecemberBalance *USD    `json:"priorDecemberBalance"`
		AnnualReturnBps      int     `json:"annualReturnBps,omitempty"`
		SoleSpouseBirthDate  *string `json:"soleSpouseBirthDate,omitempty"`
	}
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	if w.SoleSpouseBirthDate != nil && *w.SoleSpouseBirthDate == "" {
		return contractjson.At("soleSpouseBirthDate", errors.New("expected Gregorian date YYYY-MM-DD"))
	}
	*a = RMDScheduleAccount{
		ID:                   w.ID,
		Type:                 w.Type,
		PriorDecemberBalance: w.PriorDecemberBalance,
		AnnualReturnBps:      w.AnnualReturnBps,
	}
	if w.SoleSpouseBirthDate != nil {
		a.SoleSpouseBirthDate = *w.SoleSpouseBirthDate
	}
	return nil
}

func (g *RMDScheduleQCDElection) UnmarshalJSON(raw []byte) error {
	type wire RMDScheduleQCDElection
	return contractjson.Object(raw, (*wire)(g))
}

// RMDScheduleResult compares baseline and QCD-elected distribution schedules.
// Unsupported elections return status "unsupported" with empty rows, omitted totals,
// and structured reasons in request order.
type RMDScheduleResult struct {
	Status               string                           `json:"status"`
	Rows                 []RMDScheduleRow                 `json:"rows"`
	Totals               *RMDScheduleTotals               `json:"totals,omitempty"`
	UnsupportedElections []RMDScheduleUnsupportedElection `json:"unsupportedElections"`
}

// RMDScheduleRow reports one calendar year for one account under both paths.
type RMDScheduleRow struct {
	CalendarYear int                   `json:"calendarYear"`
	OwnerAge     int                   `json:"ownerAge"`
	AccountID    string                `json:"accountId"`
	Table        string                `json:"table,omitempty"`
	Divisor      *float64              `json:"divisor,omitempty"` // allow-float64: IRS Pub 590-B life-expectancy divisor in tenths (non-monetary)
	Baseline     RMDSchedulePathRecord `json:"baseline"`
	WithQCD      RMDSchedulePathRecord `json:"withQcd"`
}

// RMDSchedulePathRecord holds one year's distribution ledger for one account and path.
type RMDSchedulePathRecord struct {
	PriorDecemberBalance USD `json:"priorDecemberBalance"`
	GrossRMD             USD `json:"grossRmd"`
	PaidToCharity        USD `json:"paidToCharity"`
	AppliedQCD           USD `json:"appliedQcd"`
	ExcessQCD            USD `json:"excessQcd"`
	TaxableRMD           USD `json:"taxableRmd"`
	EndingBalance        USD `json:"endingBalance"`
}

// RMDScheduleTotals aggregates distribution cash flows across all years and accounts,
// and final-year closing balances across accounts.
type RMDScheduleTotals struct {
	Baseline RMDSchedulePathTotals `json:"baseline"`
	WithQCD  RMDSchedulePathTotals `json:"withQcd"`
}

// RMDSchedulePathTotals summarizes one comparison path across the horizon.
type RMDSchedulePathTotals struct {
	GrossRMD      USD `json:"grossRmd"`
	PaidToCharity USD `json:"paidToCharity"`
	AppliedQCD    USD `json:"appliedQcd"`
	ExcessQCD     USD `json:"excessQcd"`
	TaxableRMD    USD `json:"taxableRmd"`
	EndingBalance USD `json:"endingBalance"`
}

// RMDScheduleUnsupportedElection identifies one declared or statutory boundary
// that prevents a complete RMD/QCD schedule projection.
type RMDScheduleUnsupportedElection struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

var rmdScheduleSpecialMessages = map[string]string{
	"inherited_account":          "Inherited retirement accounts use beneficiary distribution rules outside this living-owner comparison.",
	"still_working_deferral":     "The still-working workplace plan RMD deferral requires employment and ownership verification outside this comparison.",
	"first_year_april_deferral":  "First-year April 1 RMD deferral shifts two distributions into the second calendar year and requires a separate schedule.",
	"mixed_ira_basis":            "Nondeductible IRA basis requires Form 8606 pro-rata allocation and cannot be evaluated as fully pretax.",
	"post_70_5_deduction_offset": "Post-70½ deductible IRA contributions reduce excludable QCD amounts under IRC §408(d)(8)(A) and require a separate offset calculation.",
	"split_interest_qcd":         "One-time split-interest entity QCD elections have separate statutory caps and qualification rules.",
	"ongoing_sep_simple":         "Ongoing SEP or SIMPLE IRAs receiving employer contributions are ineligible for QCDs and require separate review.",
	"cross_account_rmd_funding":  "Satisfying one IRA's RMD from another IRA changes per-account balances and requires a separate funding schedule.",
	"beneficiary_change":         "Mid-horizon beneficiary changes alter IRS table selection across years and require a separate projection.",
}

func rmdField(group string, i int, field, message string) error {
	err := errors.New(message)
	if field != "" {
		err = contractjson.At(field, err)
	}
	return contractjson.At(group, contractjson.At(strconv.Itoa(i), err))
}

func parseGregorianDate(s string) (time.Time, bool) {
	if len(s) != len(time.DateOnly) {
		return time.Time{}, false
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil || t.Year() < 1 {
		return time.Time{}, false
	}
	return t, true
}

func addCheckedInt64(a, b int64) (int64, bool) {
	if b > 0 && a > math.MaxInt64-b {
		return 0, false
	}
	if b < 0 && a < math.MinInt64-b {
		return 0, false
	}
	return a + b, true
}

// roundDivTenths computes roundHalfAwayFromZero(cents / (divisorTenths / 10))
// = roundHalfAwayFromZero((cents * 10) / divisorTenths) in exact integer arithmetic.
// Preconditions: cents >= 0, divisorTenths >= 10.
func roundDivTenths(cents, divisorTenths int64) int64 {
	if cents == 0 {
		return 0
	}
	hi, lo := bits.Mul64(uint64(cents), 10)
	d := uint64(divisorTenths)
	q, r := bits.Div64(hi, lo, d)
	if 2*r >= d {
		q++
	}
	return int64(q)
}

// roundApplyBps computes roundHalfAwayFromZero(residual * (10000 + bps) / 10000)
// with signed 64-bit overflow checking.
// Preconditions: residual >= 0, -10000 <= bps <= 10000.
func roundApplyBps(residual int64, bps int) (int64, bool) {
	if residual == 0 || bps == -10000 {
		return 0, true
	}
	if bps == 0 {
		return residual, true
	}
	factor := uint64(10000 + bps)
	hi, lo := bits.Mul64(uint64(residual), factor)
	if hi >= 10000 {
		return 0, false
	}
	q, r := bits.Div64(hi, lo, 10000)
	if r >= 5000 {
		if q == math.MaxUint64 {
			return 0, false
		}
		q++
	}
	if q > math.MaxInt64 {
		return 0, false
	}
	return int64(q), true
}

type rmdParsedAccount struct {
	id              string
	acctType        string
	openingCents    int64
	annualReturnBps int
	hasSoleSpouse   bool
	spouseBirthYear int
	baselineBalance int64
	withQCDBalance  int64
}

type rmdParsedGift struct {
	origIdx     int
	accountIdx  int
	year        int
	date        string
	amountCents int64
}

// CompareRMDSchedule projects a standalone multi-year RMD schedule for one living
// original owner, comparing baseline RMDs against dated Qualified Charitable
// Distributions under IRS Pub. 590-B lifetime tables and the 2026 QCD rule edition.
func CompareRMDSchedule(ctx context.Context, req RMDScheduleRequest) (RMDScheduleResult, error) {
	var empty RMDScheduleResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}

	ownerBirth, ok := parseGregorianDate(req.OwnerBirthDate)
	if !ok {
		return empty, contractjson.At("ownerBirthDate", errors.New("expected Gregorian date YYYY-MM-DD"))
	}
	if req.FirstCalendarYear < 2026 {
		return empty, contractjson.At("firstCalendarYear", errors.New("firstCalendarYear must be 2026 or later"))
	}
	if req.Years < 1 || req.Years > 50 {
		return empty, contractjson.At("years", errors.New("years must be an integer from 1 to 50"))
	}
	firstAge := int64(req.FirstCalendarYear) - int64(ownerBirth.Year())
	if firstAge < 0 || firstAge > 120 {
		return empty, contractjson.At("ownerBirthDate", errors.New("owner attained age must be between 0 and 120 throughout the projection horizon"))
	}
	lastAge := firstAge + int64(req.Years) - 1
	if lastAge > 120 {
		return empty, contractjson.At("years", errors.New("owner attained age must remain at most 120 throughout the projection horizon"))
	}
	lastCalendarYear := req.FirstCalendarYear + req.Years - 1

	if len(req.Accounts) == 0 {
		return empty, contractjson.At("accounts", errors.New("supply at least one retirement account"))
	}
	accounts := make([]rmdParsedAccount, len(req.Accounts))
	accountIndex := make(map[string]int, len(req.Accounts))
	for i, a := range req.Accounts {
		if strings.TrimSpace(a.ID) == "" {
			return empty, rmdField("accounts", i, "id", "account id must be nonblank")
		}
		if _, dup := accountIndex[a.ID]; dup {
			return empty, rmdField("accounts", i, "id", "duplicate account id")
		}
		if a.Type != RMDAccountTraditionalIRA && a.Type != RMDAccountWorkplacePretax {
			return empty, rmdField("accounts", i, "type", "account type must be traditional_ira or workplace_pretax")
		}
		if a.PriorDecemberBalance == nil {
			return empty, rmdField("accounts", i, "priorDecemberBalance", "supply a nonnegative prior December 31 balance")
		}
		if a.PriorDecemberBalance.cents < 0 {
			return empty, rmdField("accounts", i, "priorDecemberBalance", "prior December 31 balance cannot be negative")
		}
		if a.AnnualReturnBps < -10000 || a.AnnualReturnBps > 10000 {
			return empty, rmdField("accounts", i, "annualReturnBps", "annualReturnBps must be between -10000 and 10000")
		}
		parsed := rmdParsedAccount{
			id:              a.ID,
			acctType:        a.Type,
			openingCents:    a.PriorDecemberBalance.cents,
			annualReturnBps: a.AnnualReturnBps,
			baselineBalance: a.PriorDecemberBalance.cents,
			withQCDBalance:  a.PriorDecemberBalance.cents,
		}
		if a.SoleSpouseBirthDate != "" {
			spouseBirth, ok := parseGregorianDate(a.SoleSpouseBirthDate)
			if !ok {
				return empty, rmdField("accounts", i, "soleSpouseBirthDate", "expected Gregorian date YYYY-MM-DD")
			}
			spouseFirstAge := int64(req.FirstCalendarYear) - int64(spouseBirth.Year())
			spouseLastAge := spouseFirstAge + int64(req.Years) - 1
			if spouseFirstAge < 0 || spouseLastAge > 120 {
				return empty, rmdField("accounts", i, "soleSpouseBirthDate", "spouse attained age must be between 0 and 120 throughout the projection horizon")
			}
			parsed.hasSoleSpouse = true
			parsed.spouseBirthYear = spouseBirth.Year()
		}
		accountIndex[a.ID] = i
		accounts[i] = parsed
	}

	unsupported := []RMDScheduleUnsupportedElection{}
	for i, code := range req.SpecialCircumstances {
		msg, ok := rmdScheduleSpecialMessages[code]
		if !ok {
			return empty, rmdField("specialCircumstances", i, "", "unknown special circumstance")
		}
		unsupported = append(unsupported, RMDScheduleUnsupportedElection{
			Code:    code,
			Pointer: fmt.Sprintf("/specialCircumstances/%d", i),
			Message: msg,
		})
	}

	age70Half := retirement.Age70AndHalf(ownerBirth)
	const maxQCD2026Cents = int64(retirement.QCDLimit2026) * 100
	var qcdTotal2026 int64
	type yearAccountKey struct {
		year       int
		accountIdx int
	}
	giftsByYearAccount := map[yearAccountKey][]rmdParsedGift{}
	for i, g := range req.QCDElections {
		acctIdx, exists := accountIndex[g.AccountID]
		if !exists {
			return empty, rmdField("qcdElections", i, "accountId", "accountId must match a declared account")
		}
		if accounts[acctIdx].acctType != RMDAccountTraditionalIRA {
			return empty, rmdField("qcdElections", i, "accountId", "QCD elections are eligible only from a traditional_ira account")
		}
		transferDate, ok := parseGregorianDate(g.Date)
		if !ok {
			return empty, rmdField("qcdElections", i, "date", "expected Gregorian date YYYY-MM-DD")
		}
		if transferDate.Year() < req.FirstCalendarYear || transferDate.Year() > lastCalendarYear {
			return empty, rmdField("qcdElections", i, "date", "QCD transfer date must fall within the projection horizon")
		}
		if transferDate.Before(age70Half) {
			return empty, rmdField("qcdElections", i, "date", "the owner must have reached age 70½ on the transfer date")
		}
		if g.Amount == nil || g.Amount.cents <= 0 {
			return empty, rmdField("qcdElections", i, "amount", "QCD amount must be positive")
		}
		if g.Qualification != QCDQualificationDirectNoOffset {
			return empty, rmdField("qcdElections", i, "qualification", "qualification must be direct_eligible_charity_no_offset")
		}
		if transferDate.Year() == 2026 {
			if g.Amount.cents > maxQCD2026Cents-qcdTotal2026 {
				return empty, rmdField("qcdElections", i, "amount", "total 2026 QCD elections exceed the $111,000.00 annual per-owner limit")
			}
			qcdTotal2026 += g.Amount.cents
		} else {
			unsupported = append(unsupported, RMDScheduleUnsupportedElection{
				Code:    "qcd_year_unsupported",
				Pointer: fmt.Sprintf("/qcdElections/%d/date", i),
				Message: fmt.Sprintf("Bundled QCD statutory limits cover tax year 2026 only; tax year %d requires a future tax-year rule edition.", transferDate.Year()),
			})
		}
		key := yearAccountKey{year: transferDate.Year(), accountIdx: acctIdx}
		giftsByYearAccount[key] = append(giftsByYearAccount[key], rmdParsedGift{
			origIdx:     i,
			accountIdx:  acctIdx,
			year:        transferDate.Year(),
			date:        g.Date,
			amountCents: g.Amount.cents,
		})
	}

	if len(unsupported) > 0 {
		return RMDScheduleResult{
			Status:               "unsupported",
			Rows:                 []RMDScheduleRow{},
			UnsupportedElections: unsupported,
		}, nil
	}

	startAge := retirement.RMDStartAge(float64(ownerBirth.Year()))
	rows := make([]RMDScheduleRow, 0, req.Years*len(accounts))

	type pathAccum struct {
		grossRMD      int64
		paidToCharity int64
		appliedQCD    int64
		excessQCD     int64
		taxableRMD    int64
		endingBalance int64
	}
	var baseTot, qcdTot pathAccum
	addTotal := func(dst *int64, delta int64, acctIdx int) error {
		sum, ok := addCheckedInt64(*dst, delta)
		if !ok {
			return rmdField("accounts", acctIdx, "priorDecemberBalance", "projected total exceeds signed 64-bit cents")
		}
		*dst = sum
		return nil
	}

	for y := 0; y < req.Years; y++ {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		year := req.FirstCalendarYear + y
		ownerAge := year - ownerBirth.Year()
		isFinalYear := y == req.Years-1

		for i := range accounts {
			a := &accounts[i]
			var table string
			var divisorTenths int64
			var divisorPtr *float64
			if ownerAge >= startAge {
				spouseAge := 0
				if a.hasSoleSpouse {
					spouseAge = year - a.spouseBirthYear
				}
				var ok bool
				table, divisorTenths, ok = specialist.RMDLifetimeDivisorTenths(ownerAge, a.hasSoleSpouse, spouseAge)
				if !ok {
					return empty, rmdField("accounts", i, "soleSpouseBirthDate", "owner or spouse age is outside IRS lifetime table bounds")
				}
				d := float64(divisorTenths) / 10
				divisorPtr = &d
			}

			// Baseline path (zero gifts).
			basePrior := a.baselineBalance
			var baseGross int64
			if divisorTenths > 0 {
				baseGross = roundDivTenths(basePrior, divisorTenths)
			}
			baseResidual := basePrior - baseGross
			baseEnd, ok := roundApplyBps(baseResidual, a.annualReturnBps)
			if !ok {
				return empty, rmdField("accounts", i, "priorDecemberBalance", "projected balance exceeds signed 64-bit cents")
			}
			a.baselineBalance = baseEnd

			// With-QCD path: process gifts in date order (input order for ties),
			// rejecting the first gift exceeding available source funds.
			qcdPrior := a.withQCDBalance
			var qcdGross int64
			if divisorTenths > 0 {
				qcdGross = roundDivTenths(qcdPrior, divisorTenths)
			}
			gifts := giftsByYearAccount[yearAccountKey{year: year, accountIdx: i}]
			slices.SortStableFunc(gifts, func(x, y rmdParsedGift) int {
				return strings.Compare(x.date, y.date)
			})
			remaining := qcdPrior
			var paidToCharity int64
			for _, g := range gifts {
				if g.amountCents > remaining {
					return empty, rmdField("qcdElections", g.origIdx, "amount", "QCD amount exceeds available account funds")
				}
				remaining -= g.amountCents
				paidToCharity += g.amountCents
			}
			appliedQCD := min(paidToCharity, qcdGross)
			excessQCD := paidToCharity - appliedQCD
			taxableRMD := qcdGross - appliedQCD
			qcdResidual := qcdPrior - paidToCharity - taxableRMD
			qcdEnd, ok := roundApplyBps(qcdResidual, a.annualReturnBps)
			if !ok {
				return empty, rmdField("accounts", i, "priorDecemberBalance", "projected balance exceeds signed 64-bit cents")
			}
			a.withQCDBalance = qcdEnd

			rows = append(rows, RMDScheduleRow{
				CalendarYear: year,
				OwnerAge:     ownerAge,
				AccountID:    a.id,
				Table:        table,
				Divisor:      divisorPtr,
				Baseline: RMDSchedulePathRecord{
					PriorDecemberBalance: USDFromCents(basePrior),
					GrossRMD:             USDFromCents(baseGross),
					PaidToCharity:        USDFromCents(0),
					AppliedQCD:           USDFromCents(0),
					ExcessQCD:            USDFromCents(0),
					TaxableRMD:           USDFromCents(baseGross),
					EndingBalance:        USDFromCents(baseEnd),
				},
				WithQCD: RMDSchedulePathRecord{
					PriorDecemberBalance: USDFromCents(qcdPrior),
					GrossRMD:             USDFromCents(qcdGross),
					PaidToCharity:        USDFromCents(paidToCharity),
					AppliedQCD:           USDFromCents(appliedQCD),
					ExcessQCD:            USDFromCents(excessQCD),
					TaxableRMD:           USDFromCents(taxableRMD),
					EndingBalance:        USDFromCents(qcdEnd),
				},
			})

			if err := addTotal(&baseTot.grossRMD, baseGross, i); err != nil {
				return empty, err
			}
			if err := addTotal(&baseTot.taxableRMD, baseGross, i); err != nil {
				return empty, err
			}
			if err := addTotal(&qcdTot.grossRMD, qcdGross, i); err != nil {
				return empty, err
			}
			if err := addTotal(&qcdTot.paidToCharity, paidToCharity, i); err != nil {
				return empty, err
			}
			if err := addTotal(&qcdTot.appliedQCD, appliedQCD, i); err != nil {
				return empty, err
			}
			if err := addTotal(&qcdTot.excessQCD, excessQCD, i); err != nil {
				return empty, err
			}
			if err := addTotal(&qcdTot.taxableRMD, taxableRMD, i); err != nil {
				return empty, err
			}
			if isFinalYear {
				if err := addTotal(&baseTot.endingBalance, baseEnd, i); err != nil {
					return empty, err
				}
				if err := addTotal(&qcdTot.endingBalance, qcdEnd, i); err != nil {
					return empty, err
				}
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return empty, err
	}

	return RMDScheduleResult{
		Status: "complete",
		Rows:   rows,
		Totals: &RMDScheduleTotals{
			Baseline: RMDSchedulePathTotals{
				GrossRMD:      USDFromCents(baseTot.grossRMD),
				PaidToCharity: USDFromCents(baseTot.paidToCharity),
				AppliedQCD:    USDFromCents(baseTot.appliedQCD),
				ExcessQCD:     USDFromCents(baseTot.excessQCD),
				TaxableRMD:    USDFromCents(baseTot.taxableRMD),
				EndingBalance: USDFromCents(baseTot.endingBalance),
			},
			WithQCD: RMDSchedulePathTotals{
				GrossRMD:      USDFromCents(qcdTot.grossRMD),
				PaidToCharity: USDFromCents(qcdTot.paidToCharity),
				AppliedQCD:    USDFromCents(qcdTot.appliedQCD),
				ExcessQCD:     USDFromCents(qcdTot.excessQCD),
				TaxableRMD:    USDFromCents(qcdTot.taxableRMD),
				EndingBalance: USDFromCents(qcdTot.endingBalance),
			},
		},
		UnsupportedElections: []RMDScheduleUnsupportedElection{},
	}, nil
}
