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
	// RMDIRAModePerAccount requires each Traditional IRA to fund its own RMD (default).
	RMDIRAModePerAccount = "per_account"
	// RMDIRAModeAggregate aggregates Traditional IRA RMDs under 26 CFR §1.408-8 Q&A-9 while
	// keeping workplace_pretax accounts strictly isolated under 26 CFR §1.401(a)(9)-8.
	RMDIRAModeAggregate = "aggregate"
)

// RMDScheduleOwner identifies one living original account owner in a
// multi-owner (e.g., married household) RMD/QCD schedule request.
type RMDScheduleOwner struct {
	ID        string `json:"id"`
	BirthDate string `json:"birthDate"`
}

func (o *RMDScheduleOwner) UnmarshalJSON(raw []byte) error {
	type wire RMDScheduleOwner
	return contractjson.Object(raw, (*wire)(o))
}

// RMDScheduleRequest compares multi-year required minimum distributions with and
// without dated Qualified Charitable Distributions for one or more living
// original owners.
type RMDScheduleRequest struct {
	ScenarioID           string                          `json:"scenarioId,omitempty"`
	OwnerID              string                          `json:"ownerId,omitempty"`
	AccountIDs           []string                        `json:"accountIds,omitempty"`
	OwnerBirthDate       string                          `json:"ownerBirthDate,omitempty"`
	Owners               []RMDScheduleOwner              `json:"owners,omitempty"`
	FirstCalendarYear    int                             `json:"firstCalendarYear"`
	Years                int                             `json:"years"`
	Accounts             []RMDScheduleAccount            `json:"accounts,omitempty"`
	QCDElections         []RMDScheduleQCDElection        `json:"qcdElections,omitempty"`
	IncludeSavedQCDs     *bool                           `json:"includeSavedQcds,omitempty"`
	IRARMDMode           string                          `json:"iraRmdMode,omitempty"`
	IRAFundingOrder      []string                        `json:"iraFundingOrder,omitempty"`
	DeferFirstRMD        *bool                           `json:"deferFirstRmd,omitempty"`
	ActualDistributions  []RMDScheduleActualDistribution `json:"actualDistributions,omitempty"`
	SpecialCircumstances []string                        `json:"specialCircumstances,omitempty"`
}

// RMDScheduleAccount describes one fully pretax retirement account owned by one
// living original owner. Each account funds its own RMD in the distribution year.
type RMDScheduleAccount struct {
	ID                   string `json:"id"`
	OwnerID              string `json:"ownerId,omitempty"`
	Type                 string `json:"type"`
	PriorDecemberBalance *USD   `json:"priorDecemberBalance"`
	AnnualReturnBps      int    `json:"annualReturnBps,omitempty"`
	SoleSpouseBirthDate  string `json:"soleSpouseBirthDate,omitempty"`
	DeferFirstRMD        *bool  `json:"deferFirstRmd,omitempty"`
}

// RMDScheduleActualDistribution reports an actual cash RMD distribution taken
// from one account in one calendar year to quantify IRC §4974 shortfall penalties.
type RMDScheduleActualDistribution struct {
	AccountID    string `json:"accountId"`
	CalendarYear int    `json:"calendarYear"`
	Amount       *USD   `json:"amount"`
}

func (d *RMDScheduleActualDistribution) UnmarshalJSON(raw []byte) error {
	type wire RMDScheduleActualDistribution
	return contractjson.Object(raw, (*wire)(d))
}

// RMDScheduleQCDElection represents one direct IRA trustee transfer to a qualifying charity.
type RMDScheduleQCDElection struct {
	AccountID     string `json:"accountId"`
	Date          string `json:"date"`
	Amount        *USD   `json:"amount"`
	Qualification string `json:"qualification"`
}

func (q *RMDScheduleRequest) UnmarshalJSON(raw []byte) error {
	type wire struct {
		ScenarioID           *string                         `json:"scenarioId,omitempty"`
		OwnerID              *string                         `json:"ownerId,omitempty"`
		AccountIDs           []string                        `json:"accountIds,omitempty"`
		OwnerBirthDate       *string                         `json:"ownerBirthDate,omitempty"`
		Owners               []RMDScheduleOwner              `json:"owners,omitempty"`
		FirstCalendarYear    int                             `json:"firstCalendarYear"`
		Years                int                             `json:"years"`
		Accounts             []RMDScheduleAccount            `json:"accounts,omitempty"`
		QCDElections         []RMDScheduleQCDElection        `json:"qcdElections,omitempty"`
		IncludeSavedQCDs     *bool                           `json:"includeSavedQcds,omitempty"`
		IRARMDMode           *string                         `json:"iraRmdMode,omitempty"`
		IRAFundingOrder      []string                        `json:"iraFundingOrder,omitempty"`
		DeferFirstRMD        *bool                           `json:"deferFirstRmd,omitempty"`
		ActualDistributions  []RMDScheduleActualDistribution `json:"actualDistributions,omitempty"`
		SpecialCircumstances []string                        `json:"specialCircumstances,omitempty"`
	}
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	if w.ScenarioID != nil && *w.ScenarioID == "" {
		return contractjson.At("scenarioId", errors.New("scenarioId must be nonblank"))
	}
	if w.OwnerID != nil && *w.OwnerID == "" {
		return contractjson.At("ownerId", errors.New("ownerId must be nonblank"))
	}
	if w.OwnerBirthDate != nil && *w.OwnerBirthDate == "" {
		return contractjson.At("ownerBirthDate", errors.New("expected Gregorian date YYYY-MM-DD"))
	}
	if w.Owners != nil && len(w.Owners) == 0 {
		return contractjson.At("owners", errors.New("supply at least one owner"))
	}
	if w.AccountIDs != nil && len(w.AccountIDs) == 0 {
		return contractjson.At("accountIds", errors.New("supply at least one saved account id"))
	}
	if w.Accounts != nil && len(w.Accounts) == 0 {
		return contractjson.At("accounts", errors.New("supply at least one retirement account"))
	}
	if w.IRARMDMode != nil && strings.TrimSpace(*w.IRARMDMode) == "" {
		return contractjson.At("iraRmdMode", errors.New("iraRmdMode must be per_account or aggregate"))
	}
	if w.IRAFundingOrder != nil && len(w.IRAFundingOrder) == 0 {
		return contractjson.At("iraFundingOrder", errors.New("supply at least one traditional_ira account id"))
	}
	out := RMDScheduleRequest{
		AccountIDs:           w.AccountIDs,
		Owners:               w.Owners,
		FirstCalendarYear:    w.FirstCalendarYear,
		Years:                w.Years,
		Accounts:             w.Accounts,
		QCDElections:         w.QCDElections,
		IncludeSavedQCDs:     w.IncludeSavedQCDs,
		IRAFundingOrder:      w.IRAFundingOrder,
		DeferFirstRMD:        w.DeferFirstRMD,
		ActualDistributions:  w.ActualDistributions,
		SpecialCircumstances: w.SpecialCircumstances,
	}
	if w.ScenarioID != nil {
		out.ScenarioID = *w.ScenarioID
	}
	if w.OwnerID != nil {
		out.OwnerID = *w.OwnerID
	}
	if w.OwnerBirthDate != nil {
		out.OwnerBirthDate = *w.OwnerBirthDate
	}
	if w.IRARMDMode != nil {
		out.IRARMDMode = *w.IRARMDMode
	}
	*q = out
	return nil
}

func (a *RMDScheduleAccount) UnmarshalJSON(raw []byte) error {
	type wire struct {
		ID                   string  `json:"id"`
		OwnerID              *string `json:"ownerId,omitempty"`
		Type                 string  `json:"type"`
		PriorDecemberBalance *USD    `json:"priorDecemberBalance"`
		AnnualReturnBps      int     `json:"annualReturnBps,omitempty"`
		SoleSpouseBirthDate  *string `json:"soleSpouseBirthDate,omitempty"`
		DeferFirstRMD        *bool   `json:"deferFirstRmd,omitempty"`
	}
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	if w.OwnerID != nil && !inventoryLabel(*w.OwnerID) {
		return contractjson.At("ownerId", errors.New("supply a nonempty ownerId without surrounding whitespace or control characters"))
	}
	if w.SoleSpouseBirthDate != nil && *w.SoleSpouseBirthDate == "" {
		return contractjson.At("soleSpouseBirthDate", errors.New("expected Gregorian date YYYY-MM-DD"))
	}
	*a = RMDScheduleAccount{
		ID:                   w.ID,
		Type:                 w.Type,
		PriorDecemberBalance: w.PriorDecemberBalance,
		AnnualReturnBps:      w.AnnualReturnBps,
		DeferFirstRMD:        w.DeferFirstRMD,
	}
	if w.OwnerID != nil {
		a.OwnerID = *w.OwnerID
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
	OwnerID      string                `json:"ownerId,omitempty"`
	OwnerAge     int                   `json:"ownerAge"`
	AccountID    string                `json:"accountId"`
	Table        string                `json:"table,omitempty"`
	Divisor      *float64              `json:"divisor,omitempty"` // allow-float64: IRS Pub 590-B life-expectancy divisor in tenths (non-monetary)
	Baseline     RMDSchedulePathRecord `json:"baseline"`
	WithQCD      RMDSchedulePathRecord `json:"withQcd"`
}

// RMDScheduleShortfallPenalty quantifies IRC §4974(a) (25%) and §4974(e) (10%
// timely corrected) excise penalties on any undistributed RMD shortfall.
type RMDScheduleShortfallPenalty struct {
	ActualDistribution     USD `json:"actualDistribution"`
	Shortfall              USD `json:"shortfall"`
	StandardPenalty25      USD `json:"standardPenalty25"`
	TimelyCorrectedPenalty USD `json:"timelyCorrectedPenalty"`
}

// RMDSchedulePathRecord holds one year's distribution ledger for one account and path.
type RMDSchedulePathRecord struct {
	PriorDecemberBalance USD                          `json:"priorDecemberBalance"`
	GrossRMD             USD                          `json:"grossRmd"`
	PaidToCharity        USD                          `json:"paidToCharity"`
	AppliedQCD           USD                          `json:"appliedQcd"`
	ExcessQCD            USD                          `json:"excessQcd"`
	TaxableRMD           USD                          `json:"taxableRmd"`
	EndingBalance        USD                          `json:"endingBalance"`
	Shortfall            *RMDScheduleShortfallPenalty `json:"shortfall,omitempty"`
}

// RMDScheduleTotals aggregates distribution cash flows across all years and accounts,
// and final-year closing balances across accounts.
type RMDScheduleTotals struct {
	Baseline RMDSchedulePathTotals `json:"baseline"`
	WithQCD  RMDSchedulePathTotals `json:"withQcd"`
}

// RMDSchedulePathTotals summarizes one comparison path across the horizon.
type RMDSchedulePathTotals struct {
	GrossRMD      USD                          `json:"grossRmd"`
	PaidToCharity USD                          `json:"paidToCharity"`
	AppliedQCD    USD                          `json:"appliedQcd"`
	ExcessQCD     USD                          `json:"excessQcd"`
	TaxableRMD    USD                          `json:"taxableRmd"`
	EndingBalance USD                          `json:"endingBalance"`
	Shortfall     *RMDScheduleShortfallPenalty `json:"shortfall,omitempty"`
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

// roundPercentBps computes roundHalfAwayFromZero(cents * bps / 10000) in exact
// integer arithmetic for nonnegative cents and bps.
func roundPercentBps(cents, bps int64) (int64, bool) {
	if cents <= 0 || bps <= 0 {
		return 0, true
	}
	hi, lo := bits.Mul64(uint64(cents), uint64(bps))
	lo, carry := bits.Add64(lo, 5000, 0)
	hi += carry
	if hi >= 10000 {
		return 0, false
	}
	q, _ := bits.Div64(hi, lo, 10000)
	if q > math.MaxInt64 {
		return 0, false
	}
	return int64(q), true
}

func rmdInvalidAt(pointer, message string) error {
	return &locatedError{
		pointer: pointer,
		cause:   contractjson.Invalid(errors.New(message)),
	}
}

func rmdNotFoundAt(pointer string, cause error) error {
	return &locatedError{
		pointer: pointer,
		cause:   cause,
	}
}

type rmdResolvedOwner struct {
	id           string
	birth        time.Time
	birthStr     string
	birthPointer string
}

func parseDeclaredRMDOwners(owners []RMDScheduleOwner) ([]rmdResolvedOwner, error) {
	out := make([]rmdResolvedOwner, len(owners))
	seen := make(map[string]struct{}, len(owners))
	for i, o := range owners {
		if !inventoryLabel(o.ID) {
			return nil, rmdField("owners", i, "id", "supply a nonempty owner id without surrounding whitespace or control characters")
		}
		if _, dup := seen[o.ID]; dup {
			return nil, rmdField("owners", i, "id", "duplicate owner id")
		}
		seen[o.ID] = struct{}{}
		birth, ok := parseGregorianDate(o.BirthDate)
		if !ok {
			return nil, rmdField("owners", i, "birthDate", "expected Gregorian date YYYY-MM-DD")
		}
		out[i] = rmdResolvedOwner{
			id:           o.ID,
			birth:        birth,
			birthStr:     o.BirthDate,
			birthPointer: fmt.Sprintf("/owners/%d/birthDate", i),
		}
	}
	return out, nil
}

type rmdResolvedAccount struct {
	id                  string
	ownerID             string
	acctType            string
	hasBalance          bool
	priorBalanceCents   int64
	annualReturnBps     int
	soleSpouseBirthDate string
	deferFirstRmd       *bool
	inlineIdx           int // >= 0 for inline accounts[inlineIdx], < 0 for saved accounts
	errorPointer        string
	spousePointer       string
}

func (a rmdResolvedAccount) errAt(field, message string) error {
	if a.inlineIdx >= 0 {
		return rmdField("accounts", a.inlineIdx, field, message)
	}
	if field == "soleSpouseBirthDate" && a.spousePointer != "" {
		return rmdInvalidAt(a.spousePointer, message)
	}
	return rmdInvalidAt(a.errorPointer, message)
}

type rmdResolvedQCD struct {
	accountID     string
	date          string
	hasAmount     bool
	amountCents   int64
	qualification string
	inlineIdx     int // >= 0 for inline qcdElections[inlineIdx], < 0 for saved scenario QCDs
	errorPointer  string
}

func (g rmdResolvedQCD) errAt(field, message string) error {
	if g.inlineIdx >= 0 {
		return rmdField("qcdElections", g.inlineIdx, field, message)
	}
	return rmdInvalidAt(g.errorPointer, message)
}

func (g rmdResolvedQCD) pointerFor(field string) string {
	if g.inlineIdx >= 0 {
		return fmt.Sprintf("/qcdElections/%d/%s", g.inlineIdx, field)
	}
	return g.errorPointer
}

type rmdScheduleResolvedInput struct {
	owners               []rmdResolvedOwner
	emitOwnerID          bool
	firstCalendarYear    int
	years                int
	accounts             []rmdResolvedAccount
	qcds                 []rmdResolvedQCD
	iraRmdMode           string
	iraFundingOrder      []string
	deferFirstRmd        *bool
	actualDistributions  []RMDScheduleActualDistribution
	specialCircumstances []string
	scenarioUnsupported  []RMDScheduleUnsupportedElection
}

type rmdParsedOwner struct {
	id        string
	birth     time.Time
	birthYear int
	startAge  int
	age70Half time.Time
}

type rmdParsedAccount struct {
	id              string
	ownerIdx        int
	acctType        string
	annualReturnBps int
	hasSoleSpouse   bool
	spouseBirthYear int
	deferFirstRmd   bool
	deferredBaseRMD int64
	deferredQCDRMD  int64
	baselineBalance int64
	withQCDBalance  int64
	source          rmdResolvedAccount
}

type rmdParsedGift struct {
	accountIdx  int
	date        string
	amountCents int64
	source      rmdResolvedQCD
}

// CompareRMDSchedule projects a standalone multi-year RMD schedule for one or
// more living original owners, comparing baseline RMDs against dated Qualified
// Charitable Distributions under IRS Pub. 590-B lifetime tables and the 2026
// per-owner QCD rule edition.
func CompareRMDSchedule(ctx context.Context, req RMDScheduleRequest) (RMDScheduleResult, error) {
	var empty RMDScheduleResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if req.ScenarioID != "" {
		return empty, contractjson.At("scenarioId", errors.New("saved scenario references require a household; use (*Household).CompareRMDSchedule"))
	}
	if len(req.AccountIDs) > 0 {
		return empty, contractjson.At("accountIds", errors.New("saved account references require a household; use (*Household).CompareRMDSchedule"))
	}
	if req.OwnerID != "" {
		return empty, contractjson.At("ownerId", errors.New("ownerId requires scenarioId or accountIds with a household"))
	}
	if req.IncludeSavedQCDs != nil {
		return empty, contractjson.At("includeSavedQcds", errors.New("includeSavedQcds requires scenarioId with a household"))
	}

	var (
		resolvedOwners []rmdResolvedOwner
		emitOwnerID    bool
	)
	if len(req.Owners) > 0 {
		if req.OwnerBirthDate != "" {
			return empty, contractjson.At("owners", errors.New("owners cannot be combined with ownerBirthDate"))
		}
		var err error
		resolvedOwners, err = parseDeclaredRMDOwners(req.Owners)
		if err != nil {
			return empty, err
		}
		emitOwnerID = true
	} else {
		ownerBirth, ok := parseGregorianDate(req.OwnerBirthDate)
		if !ok {
			return empty, contractjson.At("ownerBirthDate", errors.New("expected Gregorian date YYYY-MM-DD"))
		}
		resolvedOwners = []rmdResolvedOwner{{
			id:           "",
			birth:        ownerBirth,
			birthStr:     req.OwnerBirthDate,
			birthPointer: "/ownerBirthDate",
		}}
	}
	if req.FirstCalendarYear < 2026 {
		return empty, contractjson.At("firstCalendarYear", errors.New("firstCalendarYear must be 2026 or later"))
	}
	if req.Years < 1 || req.Years > 50 {
		return empty, contractjson.At("years", errors.New("years must be an integer from 1 to 50"))
	}
	if len(req.Accounts) == 0 {
		return empty, contractjson.At("accounts", errors.New("supply at least one retirement account"))
	}

	resolvedAccounts := make([]rmdResolvedAccount, len(req.Accounts))
	for i, a := range req.Accounts {
		ra := rmdResolvedAccount{
			id:                  a.ID,
			ownerID:             a.OwnerID,
			acctType:            a.Type,
			annualReturnBps:     a.AnnualReturnBps,
			soleSpouseBirthDate: a.SoleSpouseBirthDate,
			deferFirstRmd:       a.DeferFirstRMD,
			inlineIdx:           i,
		}
		if len(req.Owners) == 1 && ra.ownerID == "" {
			ra.ownerID = req.Owners[0].ID
		}
		if a.PriorDecemberBalance != nil {
			ra.hasBalance = true
			ra.priorBalanceCents = a.PriorDecemberBalance.cents
		}
		resolvedAccounts[i] = ra
	}

	resolvedQCDs := make([]rmdResolvedQCD, len(req.QCDElections))
	for i, g := range req.QCDElections {
		rg := rmdResolvedQCD{
			accountID:     g.AccountID,
			date:          g.Date,
			qualification: g.Qualification,
			inlineIdx:     i,
		}
		if g.Amount != nil {
			rg.hasAmount = true
			rg.amountCents = g.Amount.cents
		}
		resolvedQCDs[i] = rg
	}

	return evaluateRMDSchedule(ctx, rmdScheduleResolvedInput{
		owners:               resolvedOwners,
		emitOwnerID:          emitOwnerID,
		firstCalendarYear:    req.FirstCalendarYear,
		years:                req.Years,
		accounts:             resolvedAccounts,
		qcds:                 resolvedQCDs,
		iraRmdMode:           req.IRARMDMode,
		iraFundingOrder:      req.IRAFundingOrder,
		deferFirstRmd:        req.DeferFirstRMD,
		actualDistributions:  req.ActualDistributions,
		specialCircumstances: req.SpecialCircumstances,
	})
}

func evaluateRMDSchedule(ctx context.Context, in rmdScheduleResolvedInput) (RMDScheduleResult, error) {
	var empty RMDScheduleResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}

	if in.firstCalendarYear < 2026 {
		return empty, contractjson.At("firstCalendarYear", errors.New("firstCalendarYear must be 2026 or later"))
	}
	if in.years < 1 || in.years > 50 {
		return empty, contractjson.At("years", errors.New("years must be an integer from 1 to 50"))
	}
	if len(in.owners) == 0 {
		return empty, contractjson.At("ownerBirthDate", errors.New("expected Gregorian date YYYY-MM-DD"))
	}
	parsedOwners := make([]rmdParsedOwner, len(in.owners))
	ownerIndex := make(map[string]int, len(in.owners))
	for i, o := range in.owners {
		firstAge := int64(in.firstCalendarYear) - int64(o.birth.Year())
		if firstAge < 0 || firstAge > 120 {
			ptr := o.birthPointer
			if ptr == "" {
				ptr = "/ownerBirthDate"
			}
			return empty, rmdInvalidAt(ptr, "owner attained age must be between 0 and 120 throughout the projection horizon")
		}
		lastAge := firstAge + int64(in.years) - 1
		if lastAge > 120 {
			return empty, contractjson.At("years", errors.New("owner attained age must remain at most 120 throughout the projection horizon"))
		}
		ownerIndex[o.id] = i
		parsedOwners[i] = rmdParsedOwner{
			id:        o.id,
			birth:     o.birth,
			birthYear: o.birth.Year(),
			startAge:  retirement.RMDStartAge(float64(o.birth.Year())),
			age70Half: retirement.Age70AndHalf(o.birth),
		}
	}
	lastCalendarYear := in.firstCalendarYear + in.years - 1

	if len(in.accounts) == 0 {
		return empty, contractjson.At("accounts", errors.New("supply at least one retirement account"))
	}
	accounts := make([]rmdParsedAccount, len(in.accounts))
	accountIndex := make(map[string]int, len(in.accounts))
	for i, a := range in.accounts {
		if strings.TrimSpace(a.id) == "" {
			return empty, a.errAt("id", "account id must be nonblank")
		}
		if _, dup := accountIndex[a.id]; dup {
			return empty, a.errAt("id", "duplicate account id")
		}
		ownerIdx, ownerOK := ownerIndex[a.ownerID]
		if !ownerOK {
			if len(in.owners) == 1 && !in.emitOwnerID && a.ownerID != "" {
				return empty, a.errAt("ownerId", "account ownerId requires owners to be declared")
			}
			if len(in.owners) > 1 && strings.TrimSpace(a.ownerID) == "" {
				return empty, a.errAt("ownerId", "ownerId is required when multiple owners are present")
			}
			return empty, a.errAt("ownerId", "account ownerId must match a declared owner")
		}
		if a.acctType != RMDAccountTraditionalIRA && a.acctType != RMDAccountWorkplacePretax {
			return empty, a.errAt("type", "account type must be traditional_ira or workplace_pretax")
		}
		if !a.hasBalance {
			return empty, a.errAt("priorDecemberBalance", "supply a nonnegative prior December 31 balance")
		}
		if a.priorBalanceCents < 0 {
			return empty, a.errAt("priorDecemberBalance", "prior December 31 balance cannot be negative")
		}
		if a.annualReturnBps < -10000 || a.annualReturnBps > 10000 {
			return empty, a.errAt("annualReturnBps", "annualReturnBps must be between -10000 and 10000")
		}
		deferFirst := in.deferFirstRmd != nil && *in.deferFirstRmd
		if a.deferFirstRmd != nil {
			deferFirst = *a.deferFirstRmd
		}
		parsed := rmdParsedAccount{
			id:              a.id,
			ownerIdx:        ownerIdx,
			acctType:        a.acctType,
			annualReturnBps: a.annualReturnBps,
			deferFirstRmd:   deferFirst,
			baselineBalance: a.priorBalanceCents,
			withQCDBalance:  a.priorBalanceCents,
			source:          a,
		}
		if a.soleSpouseBirthDate != "" {
			spouseBirth, ok := parseGregorianDate(a.soleSpouseBirthDate)
			if !ok {
				return empty, a.errAt("soleSpouseBirthDate", "expected Gregorian date YYYY-MM-DD")
			}
			spouseFirstAge := int64(in.firstCalendarYear) - int64(spouseBirth.Year())
			spouseLastAge := spouseFirstAge + int64(in.years) - 1
			if spouseFirstAge < 0 || spouseLastAge > 120 {
				return empty, a.errAt("soleSpouseBirthDate", "spouse attained age must be between 0 and 120 throughout the projection horizon")
			}
			parsed.hasSoleSpouse = true
			parsed.spouseBirthYear = spouseBirth.Year()
		}
		accountIndex[a.id] = i
		accounts[i] = parsed
	}

	iraMode := in.iraRmdMode
	if iraMode == "" {
		iraMode = RMDIRAModePerAccount
	}
	if iraMode != RMDIRAModePerAccount && iraMode != RMDIRAModeAggregate {
		return empty, contractjson.At("iraRmdMode", errors.New("iraRmdMode must be per_account or aggregate"))
	}
	var iraOrderByOwner [][]int
	if len(in.iraFundingOrder) > 0 && iraMode != RMDIRAModeAggregate {
		return empty, contractjson.At("iraFundingOrder", errors.New("iraFundingOrder requires iraRmdMode \"aggregate\""))
	}
	if iraMode == RMDIRAModeAggregate {
		var iraOrder []int
		seenOrder := make(map[int]bool, len(in.iraFundingOrder))
		for k, id := range in.iraFundingOrder {
			if strings.TrimSpace(id) == "" {
				return empty, rmdField("iraFundingOrder", k, "", "account id must be nonblank")
			}
			idx, exists := accountIndex[id]
			if !exists {
				return empty, rmdField("iraFundingOrder", k, "", "iraFundingOrder id must match a declared account")
			}
			if accounts[idx].acctType != RMDAccountTraditionalIRA {
				return empty, rmdField("iraFundingOrder", k, "", "workplace_pretax accounts cannot be aggregated with Traditional IRAs under 26 CFR 1.401(a)(9)-8")
			}
			if seenOrder[idx] {
				return empty, rmdField("iraFundingOrder", k, "", "duplicate account id in iraFundingOrder")
			}
			seenOrder[idx] = true
			iraOrder = append(iraOrder, idx)
		}
		for i := range accounts {
			if accounts[i].acctType == RMDAccountTraditionalIRA && !seenOrder[i] {
				iraOrder = append(iraOrder, i)
			}
		}
		// Partition Traditional IRA aggregation strictly per owner under 26 CFR §1.408-8 Q&A-9.
		iraOrderByOwner = make([][]int, len(parsedOwners))
		for _, idx := range iraOrder {
			oIdx := accounts[idx].ownerIdx
			iraOrderByOwner[oIdx] = append(iraOrderByOwner[oIdx], idx)
		}
	}

	unsupported := []RMDScheduleUnsupportedElection{}
	for i, code := range in.specialCircumstances {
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
	unsupported = append(unsupported, in.scenarioUnsupported...)

	const maxQCD2026Cents = int64(retirement.QCDLimit2026) * 100
	qcdTotal2026ByOwner := make([]int64, len(parsedOwners))
	giftsByYear := make(map[int][]rmdParsedGift)
	firstUnsupportedYear := lastCalendarYear + 1
	if len(unsupported) > 0 {
		firstUnsupportedYear = in.firstCalendarYear
	}
	seenSavedQCDYearUnsupported := false
	for _, g := range in.qcds {
		acctIdx, exists := accountIndex[g.accountID]
		if !exists {
			return empty, g.errAt("accountId", "accountId must match a declared account")
		}
		if accounts[acctIdx].acctType != RMDAccountTraditionalIRA {
			return empty, g.errAt("accountId", "QCD elections are eligible only from a traditional_ira account")
		}
		oIdx := accounts[acctIdx].ownerIdx
		transferDate, ok := parseGregorianDate(g.date)
		if !ok {
			return empty, g.errAt("date", "expected Gregorian date YYYY-MM-DD")
		}
		if transferDate.Year() < in.firstCalendarYear || transferDate.Year() > lastCalendarYear {
			return empty, g.errAt("date", "QCD transfer date must fall within the projection horizon")
		}
		if transferDate.Before(parsedOwners[oIdx].age70Half) {
			return empty, g.errAt("date", "the owner must have reached age 70½ on the transfer date")
		}
		if !g.hasAmount || g.amountCents <= 0 {
			return empty, g.errAt("amount", "QCD amount must be positive")
		}
		if g.qualification != QCDQualificationDirectNoOffset {
			return empty, g.errAt("qualification", "qualification must be direct_eligible_charity_no_offset")
		}
		if transferDate.Year() == 2026 {
			if g.amountCents > maxQCD2026Cents-qcdTotal2026ByOwner[oIdx] {
				return empty, g.errAt("amount", "total 2026 QCD elections exceed the $111,000.00 annual per-owner limit")
			}
			qcdTotal2026ByOwner[oIdx] += g.amountCents
		} else {
			firstUnsupportedYear = min(firstUnsupportedYear, transferDate.Year())
			if g.inlineIdx >= 0 || !seenSavedQCDYearUnsupported {
				if g.inlineIdx < 0 {
					seenSavedQCDYearUnsupported = true
				}
				unsupported = append(unsupported, RMDScheduleUnsupportedElection{
					Code:    "qcd_year_unsupported",
					Pointer: g.pointerFor("date"),
					Message: fmt.Sprintf("Bundled QCD statutory limits cover tax year 2026 only; tax year %d requires a future tax-year rule edition.", transferDate.Year()),
				})
			}
		}
		year := transferDate.Year()
		giftsByYear[year] = append(giftsByYear[year], rmdParsedGift{
			accountIdx: acctIdx, date: g.date, amountCents: g.amountCents, source: g,
		})
	}

	type actualDistKey struct {
		accountIdx int
		year       int
	}
	actualDistMap := make(map[actualDistKey]int64, len(in.actualDistributions))
	var standardPenaltyBps, timelyPenaltyBps int64
	if len(in.actualDistributions) > 0 {
		var err error
		standardPenaltyBps, timelyPenaltyBps, err = specialist.RMDExcisePenaltyRatesBps()
		if err != nil {
			return empty, err
		}
		for i, d := range in.actualDistributions {
			acctIdx, exists := accountIndex[d.AccountID]
			if !exists {
				return empty, rmdField("actualDistributions", i, "accountId", "accountId must match a declared account")
			}
			if d.CalendarYear < in.firstCalendarYear || d.CalendarYear > lastCalendarYear {
				return empty, rmdField("actualDistributions", i, "calendarYear", "calendarYear must fall within the projection horizon")
			}
			if d.Amount == nil {
				return empty, rmdField("actualDistributions", i, "amount", "supply a nonnegative actual distribution amount")
			}
			if d.Amount.cents < 0 {
				return empty, rmdField("actualDistributions", i, "amount", "actual distribution amount cannot be negative")
			}
			key := actualDistKey{accountIdx: acctIdx, year: d.CalendarYear}
			if _, dup := actualDistMap[key]; dup {
				return empty, rmdField("actualDistributions", i, "calendarYear", "duplicate actualDistributions entry for account and calendarYear")
			}
			actualDistMap[key] = d.Amount.cents
		}
	}

	rows := make([]RMDScheduleRow, 0, in.years*len(accounts))

	type pathAccum struct {
		grossRMD      int64
		paidToCharity int64
		appliedQCD    int64
		excessQCD     int64
		taxableRMD    int64
		endingBalance int64
		hasShortfall  bool
		actualDist    int64
		shortfall     int64
		standardPen   int64
		timelyPen     int64
	}
	var baseTot, qcdTot pathAccum
	addTotal := func(dst *int64, delta int64, acctIdx int) error {
		sum, ok := addCheckedInt64(*dst, delta)
		if !ok {
			return accounts[acctIdx].source.errAt("priorDecemberBalance", "projected total exceeds signed 64-bit cents")
		}
		*dst = sum
		return nil
	}

	for y := 0; y < in.years; y++ {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		year := in.firstCalendarYear + y
		isFinalYear := y == in.years-1

		// Gifts precede settlement and growth. Even in the first unsupported
		// year, each source's opening balance is known from the covered prefix.
		gifts := giftsByYear[year]
		slices.SortStableFunc(gifts, func(a, b rmdParsedGift) int {
			return strings.Compare(a.date, b.date)
		})
		paid := make([]int64, len(accounts))
		for _, gift := range gifts {
			i := gift.accountIdx
			if gift.amountCents > accounts[i].withQCDBalance-paid[i] {
				return empty, gift.source.errAt("amount", "QCD amount exceeds available account funds")
			}
			paid[i] += gift.amountCents
		}
		if year == firstUnsupportedYear {
			return RMDScheduleResult{
				Status: "unsupported", Rows: []RMDScheduleRow{}, UnsupportedElections: unsupported,
			}, nil
		}

		tables := make([]string, len(accounts))
		divisors := make([]*float64, len(accounts))
		basePriors := make([]int64, len(accounts))
		baseGrosses := make([]int64, len(accounts))
		baseTaxables := make([]int64, len(accounts))
		baseEnds := make([]int64, len(accounts))
		qcdPriors := make([]int64, len(accounts))
		qcdGrosses := make([]int64, len(accounts))
		appliedQCDs := make([]int64, len(accounts))
		excessQCDs := make([]int64, len(accounts))
		taxableRMDs := make([]int64, len(accounts))
		qcdEnds := make([]int64, len(accounts))

		for i := range accounts {
			a := &accounts[i]
			owner := parsedOwners[a.ownerIdx]
			ownerAge := year - owner.birthYear
			var divisorTenths int64
			if ownerAge >= owner.startAge {
				spouseAge := 0
				if a.hasSoleSpouse {
					spouseAge = year - a.spouseBirthYear
				}
				var ok bool
				tables[i], divisorTenths, ok = specialist.RMDLifetimeDivisorTenths(ownerAge, a.hasSoleSpouse, spouseAge)
				if !ok {
					return empty, a.source.errAt("soleSpouseBirthDate", "owner or spouse age is outside IRS lifetime table bounds")
				}
				d := float64(divisorTenths) / 10
				divisors[i] = &d
			}
			basePriors[i] = a.baselineBalance
			qcdPriors[i] = a.withQCDBalance
			if divisorTenths > 0 {
				yearBase := roundDivTenths(basePriors[i], divisorTenths)
				yearQCD := roundDivTenths(qcdPriors[i], divisorTenths)
				if a.deferFirstRmd && ownerAge == owner.startAge {
					// IRC §401(a)(9)(C)(i) & Notice 2007-7 Q&A-42: April 1 RBD deferral shifts
					// any unsatisfied Year-1 RMD into Year 2 while leaving the Dec 31 Year-1
					// balance unreduced by deferred distributions. In per_account mode, any
					// Year-1 QCD satisfies Year-1 RMD first and only the remainder defers.
					a.deferredBaseRMD = yearBase
					if iraMode == RMDIRAModePerAccount {
						satisfiedY1 := min(paid[i], yearQCD)
						qcdGrosses[i] = satisfiedY1
						a.deferredQCDRMD = yearQCD - satisfiedY1
					} else {
						a.deferredQCDRMD = yearQCD
					}
				} else {
					baseSum, ok := addCheckedInt64(yearBase, a.deferredBaseRMD)
					if !ok {
						return empty, a.source.errAt("priorDecemberBalance", "projected RMD exceeds signed 64-bit cents")
					}
					qcdSum, ok := addCheckedInt64(yearQCD, a.deferredQCDRMD)
					if !ok {
						return empty, a.source.errAt("priorDecemberBalance", "projected RMD exceeds signed 64-bit cents")
					}
					baseGrosses[i] = min(baseSum, basePriors[i])
					qcdGrosses[i] = min(qcdSum, qcdPriors[i])
					a.deferredBaseRMD = 0
					a.deferredQCDRMD = 0
				}
			}
		}

		if iraMode == RMDIRAModePerAccount {
			for i := range accounts {
				a := &accounts[i]
				baseTaxables[i] = baseGrosses[i]
				baseEnd, ok := roundApplyBps(basePriors[i]-baseTaxables[i], a.annualReturnBps)
				if !ok {
					return empty, a.source.errAt("priorDecemberBalance", "projected balance exceeds signed 64-bit cents")
				}
				baseEnds[i] = baseEnd
				a.baselineBalance = baseEnd

				paidToCharity := paid[i]
				appliedQCDs[i] = min(paidToCharity, qcdGrosses[i])
				excessQCDs[i] = paidToCharity - appliedQCDs[i]
				taxableRMDs[i] = qcdGrosses[i] - appliedQCDs[i]
				qcdEnd, ok := roundApplyBps(qcdPriors[i]-paidToCharity-taxableRMDs[i], a.annualReturnBps)
				if !ok {
					return empty, a.source.errAt("priorDecemberBalance", "projected balance exceeds signed 64-bit cents")
				}
				qcdEnds[i] = qcdEnd
				a.withQCDBalance = qcdEnd
			}
		} else {
			// Workplace plans (401(k)/403(b)) remain strictly isolated per 26 CFR §1.401(a)(9)-8.
			for i := range accounts {
				a := &accounts[i]
				if a.acctType == RMDAccountTraditionalIRA {
					continue
				}
				baseTaxables[i] = baseGrosses[i]
				baseEnd, ok := roundApplyBps(basePriors[i]-baseTaxables[i], a.annualReturnBps)
				if !ok {
					return empty, a.source.errAt("priorDecemberBalance", "projected balance exceeds signed 64-bit cents")
				}
				baseEnds[i] = baseEnd
				a.baselineBalance = baseEnd

				taxableRMDs[i] = qcdGrosses[i]
				qcdEnd, ok := roundApplyBps(qcdPriors[i]-taxableRMDs[i], a.annualReturnBps)
				if !ok {
					return empty, a.source.errAt("priorDecemberBalance", "projected balance exceeds signed 64-bit cents")
				}
				qcdEnds[i] = qcdEnd
				a.withQCDBalance = qcdEnd
			}

			// Traditional IRAs aggregate RMD and QCD offset strictly per owner under 26 CFR §1.408-8 Q&A-9 & IRC §408(d)(8).
			for oIdx, ownerIRAOrder := range iraOrderByOwner {
				if len(ownerIRAOrder) == 0 {
					continue
				}
				owner := parsedOwners[oIdx]
				ownerAge := year - owner.birthYear
				var aggBaseGross, aggQCDGross int64
				for _, idx := range ownerIRAOrder {
					var ok bool
					aggBaseGross, ok = addCheckedInt64(aggBaseGross, baseGrosses[idx])
					if !ok {
						return empty, accounts[idx].source.errAt("priorDecemberBalance", "projected total exceeds signed 64-bit cents")
					}
					aggQCDGross, ok = addCheckedInt64(aggQCDGross, qcdGrosses[idx])
					if !ok {
						return empty, accounts[idx].source.errAt("priorDecemberBalance", "projected total exceeds signed 64-bit cents")
					}
				}
				remBase := aggBaseGross
				for _, idx := range ownerIRAOrder {
					draw := min(remBase, basePriors[idx])
					baseTaxables[idx] = draw
					remBase -= draw
					baseEnd, ok := roundApplyBps(basePriors[idx]-draw, accounts[idx].annualReturnBps)
					if !ok {
						return empty, accounts[idx].source.errAt("priorDecemberBalance", "projected balance exceeds signed 64-bit cents")
					}
					baseEnds[idx] = baseEnd
					accounts[idx].baselineBalance = baseEnd
				}

				remAggGross := aggQCDGross
				for _, idx := range ownerIRAOrder {
					if paid[idx] > 0 {
						applied := min(paid[idx], remAggGross)
						appliedQCDs[idx] = applied
						excessQCDs[idx] = paid[idx] - applied
						remAggGross -= applied
					}
				}
				// In Year 1 (ownerAge == owner.startAge), any remaining aggregate Traditional IRA QCDs
				// satisfy deferred Year-1 Traditional IRA RMDs first under Notice 2007-7 Q&A-42,
				// reducing the deferred carryover to Year 2 without creating taxable Year-1 draws.
				if ownerAge == owner.startAge {
					var totalDefQCD int64
					for _, idx := range ownerIRAOrder {
						totalDefQCD += accounts[idx].deferredQCDRMD
					}
					remDef := totalDefQCD
					var satisfiedDef int64
					for _, idx := range ownerIRAOrder {
						if excessQCDs[idx] > 0 && remDef > 0 {
							applyDef := min(excessQCDs[idx], remDef)
							appliedQCDs[idx] += applyDef
							excessQCDs[idx] -= applyDef
							remDef -= applyDef
							satisfiedDef += applyDef
						}
					}
					for _, idx := range ownerIRAOrder {
						if satisfiedDef == 0 {
							break
						}
						if accounts[idx].deferredQCDRMD > 0 {
							take := min(accounts[idx].deferredQCDRMD, satisfiedDef)
							accounts[idx].deferredQCDRMD -= take
							qcdGrosses[idx] += take
							satisfiedDef -= take
						}
					}
				}
				remTaxable := remAggGross
				for _, idx := range ownerIRAOrder {
					avail := qcdPriors[idx] - paid[idx]
					draw := min(remTaxable, avail)
					taxableRMDs[idx] = draw
					remTaxable -= draw
					qcdEnd, ok := roundApplyBps(avail-draw, accounts[idx].annualReturnBps)
					if !ok {
						return empty, accounts[idx].source.errAt("priorDecemberBalance", "projected balance exceeds signed 64-bit cents")
					}
					qcdEnds[idx] = qcdEnd
					accounts[idx].withQCDBalance = qcdEnd
				}
			}
		}

		baseShortfalls := make([]*RMDScheduleShortfallPenalty, len(accounts))
		qcdShortfalls := make([]*RMDScheduleShortfallPenalty, len(accounts))

		// In aggregate mode, Traditional IRA actual distributions are evaluated at the
		// per-owner aggregate Traditional IRA pool level (26 CFR §1.408-8 Q&A-9), while
		// workplace_pretax accounts remain strictly isolated per-account (26 CFR §1.401(a)(9)-8).
		if iraMode == RMDIRAModeAggregate {
			for _, ownerIRAOrder := range iraOrderByOwner {
				if len(ownerIRAOrder) == 0 {
					continue
				}
				hasAnyIRAActual := false
				var aggActualCash, aggReqBase, aggReqQCD int64
				for _, idx := range ownerIRAOrder {
					if c, ok := actualDistMap[actualDistKey{accountIdx: idx, year: year}]; ok {
						hasAnyIRAActual = true
						var addOK bool
						aggActualCash, addOK = addCheckedInt64(aggActualCash, c)
						if !addOK {
							return empty, accounts[idx].source.errAt("priorDecemberBalance", "projected total exceeds signed 64-bit cents")
						}
					}
					var addOK bool
					aggReqBase, addOK = addCheckedInt64(aggReqBase, baseTaxables[idx])
					if !addOK {
						return empty, accounts[idx].source.errAt("priorDecemberBalance", "projected total exceeds signed 64-bit cents")
					}
					aggReqQCD, addOK = addCheckedInt64(aggReqQCD, taxableRMDs[idx])
					if !addOK {
						return empty, accounts[idx].source.errAt("priorDecemberBalance", "projected total exceeds signed 64-bit cents")
					}
				}
				if hasAnyIRAActual {
					aggBaseGap := max(int64(0), aggReqBase-aggActualCash)
					aggBaseStd, ok := roundPercentBps(aggBaseGap, standardPenaltyBps)
					if !ok {
						return empty, accounts[ownerIRAOrder[0]].source.errAt("priorDecemberBalance", "projected penalty exceeds signed 64-bit cents")
					}
					aggBaseTimely, ok := roundPercentBps(aggBaseGap, timelyPenaltyBps)
					if !ok {
						return empty, accounts[ownerIRAOrder[0]].source.errAt("priorDecemberBalance", "projected penalty exceeds signed 64-bit cents")
					}
					aggQCDGap := max(int64(0), aggReqQCD-aggActualCash)
					aggQCDStd, ok := roundPercentBps(aggQCDGap, standardPenaltyBps)
					if !ok {
						return empty, accounts[ownerIRAOrder[0]].source.errAt("priorDecemberBalance", "projected penalty exceeds signed 64-bit cents")
					}
					aggQCDTimely, ok := roundPercentBps(aggQCDGap, timelyPenaltyBps)
					if !ok {
						return empty, accounts[ownerIRAOrder[0]].source.errAt("priorDecemberBalance", "projected penalty exceeds signed 64-bit cents")
					}
					for k, idx := range ownerIRAOrder {
						actualCash := actualDistMap[actualDistKey{accountIdx: idx, year: year}]
						var bGap, bStd, bTimely, qGap, qStd, qTimely int64
						if k == 0 {
							bGap, bStd, bTimely = aggBaseGap, aggBaseStd, aggBaseTimely
							qGap, qStd, qTimely = aggQCDGap, aggQCDStd, aggQCDTimely
						}
						baseShortfalls[idx] = &RMDScheduleShortfallPenalty{
							ActualDistribution:     USDFromCents(actualCash),
							Shortfall:              USDFromCents(bGap),
							StandardPenalty25:      USDFromCents(bStd),
							TimelyCorrectedPenalty: USDFromCents(bTimely),
						}
						qcdShortfalls[idx] = &RMDScheduleShortfallPenalty{
							ActualDistribution:     USDFromCents(actualCash),
							Shortfall:              USDFromCents(qGap),
							StandardPenalty25:      USDFromCents(qStd),
							TimelyCorrectedPenalty: USDFromCents(qTimely),
						}
					}
					baseTot.hasShortfall = true
					if err := addTotal(&baseTot.actualDist, aggActualCash, ownerIRAOrder[0]); err != nil {
						return empty, err
					}
					if err := addTotal(&baseTot.shortfall, aggBaseGap, ownerIRAOrder[0]); err != nil {
						return empty, err
					}
					if err := addTotal(&baseTot.standardPen, aggBaseStd, ownerIRAOrder[0]); err != nil {
						return empty, err
					}
					if err := addTotal(&baseTot.timelyPen, aggBaseTimely, ownerIRAOrder[0]); err != nil {
						return empty, err
					}
					qcdTot.hasShortfall = true
					if err := addTotal(&qcdTot.actualDist, aggActualCash, ownerIRAOrder[0]); err != nil {
						return empty, err
					}
					if err := addTotal(&qcdTot.shortfall, aggQCDGap, ownerIRAOrder[0]); err != nil {
						return empty, err
					}
					if err := addTotal(&qcdTot.standardPen, aggQCDStd, ownerIRAOrder[0]); err != nil {
						return empty, err
					}
					if err := addTotal(&qcdTot.timelyPen, aggQCDTimely, ownerIRAOrder[0]); err != nil {
						return empty, err
					}
				}
			}
		}

		for i := range accounts {
			a := &accounts[i]
			if !(iraMode == RMDIRAModeAggregate && a.acctType == RMDAccountTraditionalIRA) {
				if actualCash, hasActual := actualDistMap[actualDistKey{accountIdx: i, year: year}]; hasActual {
					baseGap := max(int64(0), baseTaxables[i]-actualCash)
					baseStd, ok := roundPercentBps(baseGap, standardPenaltyBps)
					if !ok {
						return empty, a.source.errAt("priorDecemberBalance", "projected penalty exceeds signed 64-bit cents")
					}
					baseTimely, ok := roundPercentBps(baseGap, timelyPenaltyBps)
					if !ok {
						return empty, a.source.errAt("priorDecemberBalance", "projected penalty exceeds signed 64-bit cents")
					}
					baseShortfalls[i] = &RMDScheduleShortfallPenalty{
						ActualDistribution:     USDFromCents(actualCash),
						Shortfall:              USDFromCents(baseGap),
						StandardPenalty25:      USDFromCents(baseStd),
						TimelyCorrectedPenalty: USDFromCents(baseTimely),
					}
					baseTot.hasShortfall = true
					if err := addTotal(&baseTot.actualDist, actualCash, i); err != nil {
						return empty, err
					}
					if err := addTotal(&baseTot.shortfall, baseGap, i); err != nil {
						return empty, err
					}
					if err := addTotal(&baseTot.standardPen, baseStd, i); err != nil {
						return empty, err
					}
					if err := addTotal(&baseTot.timelyPen, baseTimely, i); err != nil {
						return empty, err
					}

					qcdGap := max(int64(0), taxableRMDs[i]-actualCash)
					qcdStd, ok := roundPercentBps(qcdGap, standardPenaltyBps)
					if !ok {
						return empty, a.source.errAt("priorDecemberBalance", "projected penalty exceeds signed 64-bit cents")
					}
					qcdTimely, ok := roundPercentBps(qcdGap, timelyPenaltyBps)
					if !ok {
						return empty, a.source.errAt("priorDecemberBalance", "projected penalty exceeds signed 64-bit cents")
					}
					qcdShortfalls[i] = &RMDScheduleShortfallPenalty{
						ActualDistribution:     USDFromCents(actualCash),
						Shortfall:              USDFromCents(qcdGap),
						StandardPenalty25:      USDFromCents(qcdStd),
						TimelyCorrectedPenalty: USDFromCents(qcdTimely),
					}
					qcdTot.hasShortfall = true
					if err := addTotal(&qcdTot.actualDist, actualCash, i); err != nil {
						return empty, err
					}
					if err := addTotal(&qcdTot.shortfall, qcdGap, i); err != nil {
						return empty, err
					}
					if err := addTotal(&qcdTot.standardPen, qcdStd, i); err != nil {
						return empty, err
					}
					if err := addTotal(&qcdTot.timelyPen, qcdTimely, i); err != nil {
						return empty, err
					}
				}
			}

			var rowOwnerID string
			if in.emitOwnerID {
				rowOwnerID = parsedOwners[a.ownerIdx].id
			}
			rows = append(rows, RMDScheduleRow{
				CalendarYear: year,
				OwnerID:      rowOwnerID,
				OwnerAge:     year - parsedOwners[a.ownerIdx].birthYear,
				AccountID:    a.id,
				Table:        tables[i],
				Divisor:      divisors[i],
				Baseline: RMDSchedulePathRecord{
					PriorDecemberBalance: USDFromCents(basePriors[i]),
					GrossRMD:             USDFromCents(baseGrosses[i]),
					PaidToCharity:        USDFromCents(0),
					AppliedQCD:           USDFromCents(0),
					ExcessQCD:            USDFromCents(0),
					TaxableRMD:           USDFromCents(baseTaxables[i]),
					EndingBalance:        USDFromCents(baseEnds[i]),
					Shortfall:            baseShortfalls[i],
				},
				WithQCD: RMDSchedulePathRecord{
					PriorDecemberBalance: USDFromCents(qcdPriors[i]),
					GrossRMD:             USDFromCents(qcdGrosses[i]),
					PaidToCharity:        USDFromCents(paid[i]),
					AppliedQCD:           USDFromCents(appliedQCDs[i]),
					ExcessQCD:            USDFromCents(excessQCDs[i]),
					TaxableRMD:           USDFromCents(taxableRMDs[i]),
					EndingBalance:        USDFromCents(qcdEnds[i]),
					Shortfall:            qcdShortfalls[i],
				},
			})

			if err := addTotal(&baseTot.grossRMD, baseGrosses[i], i); err != nil {
				return empty, err
			}
			if err := addTotal(&baseTot.taxableRMD, baseTaxables[i], i); err != nil {
				return empty, err
			}
			if err := addTotal(&qcdTot.grossRMD, qcdGrosses[i], i); err != nil {
				return empty, err
			}
			if err := addTotal(&qcdTot.paidToCharity, paid[i], i); err != nil {
				return empty, err
			}
			if err := addTotal(&qcdTot.appliedQCD, appliedQCDs[i], i); err != nil {
				return empty, err
			}
			if err := addTotal(&qcdTot.excessQCD, excessQCDs[i], i); err != nil {
				return empty, err
			}
			if err := addTotal(&qcdTot.taxableRMD, taxableRMDs[i], i); err != nil {
				return empty, err
			}
			if isFinalYear {
				if err := addTotal(&baseTot.endingBalance, baseEnds[i], i); err != nil {
					return empty, err
				}
				if err := addTotal(&qcdTot.endingBalance, qcdEnds[i], i); err != nil {
					return empty, err
				}
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return empty, err
	}

	baseTotals := RMDSchedulePathTotals{
		GrossRMD:      USDFromCents(baseTot.grossRMD),
		PaidToCharity: USDFromCents(baseTot.paidToCharity),
		AppliedQCD:    USDFromCents(baseTot.appliedQCD),
		ExcessQCD:     USDFromCents(baseTot.excessQCD),
		TaxableRMD:    USDFromCents(baseTot.taxableRMD),
		EndingBalance: USDFromCents(baseTot.endingBalance),
	}
	if baseTot.hasShortfall {
		baseTotals.Shortfall = &RMDScheduleShortfallPenalty{
			ActualDistribution:     USDFromCents(baseTot.actualDist),
			Shortfall:              USDFromCents(baseTot.shortfall),
			StandardPenalty25:      USDFromCents(baseTot.standardPen),
			TimelyCorrectedPenalty: USDFromCents(baseTot.timelyPen),
		}
	}
	qcdTotals := RMDSchedulePathTotals{
		GrossRMD:      USDFromCents(qcdTot.grossRMD),
		PaidToCharity: USDFromCents(qcdTot.paidToCharity),
		AppliedQCD:    USDFromCents(qcdTot.appliedQCD),
		ExcessQCD:     USDFromCents(qcdTot.excessQCD),
		TaxableRMD:    USDFromCents(qcdTot.taxableRMD),
		EndingBalance: USDFromCents(qcdTot.endingBalance),
	}
	if qcdTot.hasShortfall {
		qcdTotals.Shortfall = &RMDScheduleShortfallPenalty{
			ActualDistribution:     USDFromCents(qcdTot.actualDist),
			Shortfall:              USDFromCents(qcdTot.shortfall),
			StandardPenalty25:      USDFromCents(qcdTot.standardPen),
			TimelyCorrectedPenalty: USDFromCents(qcdTot.timelyPen),
		}
	}

	return RMDScheduleResult{
		Status: "complete",
		Rows:   rows,
		Totals: &RMDScheduleTotals{
			Baseline: baseTotals,
			WithQCD:  qcdTotals,
		},
		UnsupportedElections: []RMDScheduleUnsupportedElection{},
	}, nil
}
