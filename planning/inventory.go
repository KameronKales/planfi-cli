package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// InvestmentHolding is one statement line's market value on its account's AsOf date.
type InvestmentHolding struct {
	Lot                 *BrokerageLot                     `json:"lot,omitempty"`
	Name                string                            `json:"name"`
	Symbol              string                            `json:"symbol,omitempty"`
	Value               USD                               `json:"value"`
	AssetClass          RebalancingHoldingsAssetClassKind `json:"assetClass,omitempty"`
	CostBasis           *USD                              `json:"costBasis,omitempty"`
	Term                string                            `json:"term,omitempty"` // Derived for tracked brokerage lots (using holdingPeriodStart when set); supplied for statement-only securities.
	RecentPurchaseDates []string                          `json:"recentPurchaseDates,omitempty"`
}

func (h *InvestmentHolding) UnmarshalJSON(raw []byte) error {
	type wire InvestmentHolding
	return contractjson.Object(raw, (*wire)(h))
}

// InvestmentAccount records a household's own statement observation. Holdings are
// an optional breakdown. Only the reported Balance contributes to household totals.
type InvestmentAccount struct {
	// DesignatedRothBalance is the included portion of a named 401(k) statement.
	DesignatedRothBalance *USD `json:"designatedRothBalance,omitempty"`
	// DesignatedRothBasis is the plan's recorded investment in the contract
	// on AsOf. After an investment loss it can exceed the Roth market value.
	DesignatedRothBasis *USD `json:"designatedRothBasis,omitempty"`
	// OpenedOn is the statutory account opening date (YYYY-MM-DD), e.g., for
	// IRC §529 15-year maturity checks.
	OpenedOn string `json:"openedOn,omitempty"`
	// ContributionBasis is the custodian-confirmed cumulative 529 contribution
	// basis on AsOf. After an investment loss it can exceed Balance.
	ContributionBasis *USD `json:"contributionBasis,omitempty"`
	// Beneficiary is the designated 529 beneficiary label (kind "529" only).
	Beneficiary string              `json:"beneficiary,omitempty"`
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Owners      []string            `json:"owners"`
	Institution string              `json:"institution"`
	Employer    string              `json:"employer,omitempty"`
	Kind        string              `json:"kind"`
	AsOf        string              `json:"asOf,omitempty"`
	Balance     Balance             `json:"balance"`
	Archived    bool                `json:"archived,omitempty"`
	Holdings    []InvestmentHolding `json:"holdings,omitempty"`
}

func (a *InvestmentAccount) UnmarshalJSON(raw []byte) error {
	type wire InvestmentAccount
	return contractjson.Object(raw, (*wire)(a))
}

// KnownBalance constructs an observed amount, including a known zero.
// The zero value of Balance represents a missing observation.
func KnownBalance(amount USD) Balance { return Balance{value: amount, known: true} }

// SaveInvestmentAccountRequest replaces a complete account snapshot. An empty
// revision creates an account. An edit must include the most recently read revision.
type SaveInvestmentAccountRequest struct {
	NativeStatement *NativeStatementBalance `json:"nativeStatement,omitempty"`
	Account         InvestmentAccount       `json:"account"`
	Revision        Revision                `json:"revision,omitempty"`
	ReconcileTrades bool                    `json:"reconcileTrades,omitempty"`
}

// InvestmentAccountDetail reconciles itemized values to the statement balance.
// UnitemizedBalance can be negative when holdings exceed the statement balance.
type InvestmentAccountDetail struct {
	NativeStatement   *NativeStatementBalance   `json:"nativeStatement,omitempty"`
	Transfer          *BrokerageLotMovement     `json:"transfer,omitempty"`
	Execution         *BrokerageExecution       `json:"execution,omitempty"`
	Dividend          *BrokerageDividendReceipt `json:"dividend,omitempty"`
	Interest          *BrokerageInterestReceipt `json:"interest,omitempty"`
	Split             *BrokerageSplitReceipt    `json:"split,omitempty"`
	Account           InvestmentAccount         `json:"account"`
	Revision          Revision                  `json:"revision"`
	ItemizedValue     USD                       `json:"itemizedValue"`
	UnitemizedBalance Balance                   `json:"unitemizedBalance"`
	HoldingsStatus    string                    `json:"holdingsStatus"`
}

type InvestmentAccountFilter struct {
	AsOf            string `json:"asOf,omitempty"`
	Owner           string `json:"owner,omitempty"`
	Institution     string `json:"institution,omitempty"`
	Kind            string `json:"kind,omitempty"`
	Search          string `json:"search,omitempty"`
	IncludeArchived bool   `json:"includeArchived,omitempty"`
}

type InstitutionBalance struct {
	Institution         string `json:"institution"`
	AccountCount        int    `json:"accountCount"`
	KnownBalanceTotal   USD    `json:"knownBalanceTotal"`
	UnknownBalanceCount int    `json:"unknownBalanceCount"`
}

type InvestmentInventory struct {
	Accounts            []InvestmentAccountDetail `json:"accounts"`
	ByInstitution       []InstitutionBalance      `json:"byInstitution"`
	KnownBalanceTotal   USD                       `json:"knownBalanceTotal"`
	UnknownBalanceCount int                       `json:"unknownBalanceCount"`
	EarliestAsOf        string                    `json:"earliestAsOf,omitempty"`
	LatestAsOf          string                    `json:"latestAsOf,omitempty"`
}

type inventoryRecord struct {
	Revision int64  `json:"revision"`
	Document string `json:"account_json"`
}

func inventoryLabel(value string) bool {
	return value != "" && strings.TrimSpace(value) == value && utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0
}

func investmentKind(kind string) bool {
	switch kind {
	case "401k", "403b", "457b", "traditional-ira", "roth-ira", "hsa", "529", "brokerage", "other":
		return true
	}
	return false
}

func investmentDetail(a InvestmentAccount, revision int64) (InvestmentAccountDetail, error) {
	result := InvestmentAccountDetail{Account: a, Revision: RevisionFromInt64(revision), HoldingsStatus: "unitemized"}
	for _, field := range []struct{ key, value string }{{"id", a.ID}, {"name", a.Name}, {"institution", a.Institution}} {
		if !inventoryLabel(field.value) {
			return result, contractjson.At(field.key, errors.New("supply a nonempty label without surrounding whitespace or control characters"))
		}
	}
	if !investmentKind(a.Kind) {
		return result, contractjson.At("kind", errors.New("use 401k, 403b, 457b, traditional-ira, roth-ira, hsa, 529, brokerage or other"))
	}
	if a.Employer != "" && !inventoryLabel(a.Employer) {
		return result, contractjson.At("employer", errors.New("supply a plan or employer label"))
	}
	if len(a.Owners) == 0 {
		return result, contractjson.At("owners", errors.New("supply at least one owner"))
	}
	if len(a.Owners) > 1 && a.Kind != "brokerage" && a.Kind != "other" {
		return result, contractjson.At("owners", errors.New("supply one owner for this individual account type"))
	}
	for i, owner := range a.Owners {
		if !inventoryLabel(owner) || slices.ContainsFunc(a.Owners[:i], func(o string) bool { return strings.EqualFold(owner, o) }) {
			return result, contractjson.At("owners", fmt.Errorf("owner %d needs a distinct nonempty name", i+1))
		}
	}
	balance, known := a.Balance.Value()
	if roth := a.DesignatedRothBalance; roth != nil && (a.Kind != "401k" || !known || roth.cents < 0 || roth.cents > balance.cents) {
		return result, contractjson.At("designatedRothBalance", errors.New("supply the nonnegative Roth portion of a known 401(k) balance, no greater than the plan total"))
	}
	if basis := a.DesignatedRothBasis; basis != nil && (a.DesignatedRothBalance == nil || basis.cents < 0) {
		return result, contractjson.At("designatedRothBasis", errors.New("supply nonnegative statement basis together with the designated Roth balance"))
	}
	if basis := a.ContributionBasis; basis != nil && (a.Kind != "529" || basis.cents < 0) {
		return result, contractjson.At("contributionBasis", errors.New("supply a nonnegative contributionBasis only for a 529 account"))
	}
	if a.Beneficiary != "" {
		if a.Kind != "529" {
			return result, contractjson.At("beneficiary", errors.New("supply beneficiary only for a 529 account"))
		}
		if !inventoryLabel(a.Beneficiary) {
			return result, contractjson.At("beneficiary", errors.New("supply a nonempty beneficiary label without surrounding whitespace or control characters"))
		}
	}
	if balance.cents < 0 {
		return result, contractjson.At("balance", errors.New("supply a nonnegative asset balance"))
	}
	if a.AsOf != "" || known || len(a.Holdings) > 0 || a.ContributionBasis != nil {
		date, err := time.Parse(time.DateOnly, a.AsOf)
		if err != nil || date.Year() < 1 {
			return result, contractjson.At("asOf", errors.New("supply the statement date as YYYY-MM-DD"))
		}
	}
	if a.OpenedOn != "" {
		opened, err := parseStrictISODate(a.OpenedOn)
		if err != nil || opened.Year() < 1 {
			return result, contractjson.At("openedOn", errors.New("supply the account opening date as YYYY-MM-DD"))
		}
		if a.AsOf != "" && a.OpenedOn > a.AsOf {
			return result, contractjson.At("openedOn", errors.New("account opening date cannot be after asOf"))
		}
	}
	// Keep the caller's statement intact when refreshing dated purchase lots.
	result.Account.Holdings = slices.Clone(a.Holdings)
	seenLots := map[string]bool{}
	for i, h := range a.Holdings {
		if !inventoryLabel(h.Name) {
			return result, atItem("holdings", i, contractjson.At("name", errors.New("supply a holding name")))
		}
		if h.Symbol != "" && !inventoryLabel(h.Symbol) {
			return result, atItem("holdings", i, contractjson.At("symbol", errors.New("supply a symbol without surrounding whitespace or control characters")))
		}
		if err := validateBrokerageLot(a, h); err != nil {
			return result, atItem("holdings", i, err)
		}
		if h.Lot != nil {
			if seenLots[h.Lot.ID] {
				return result, atItem("holdings", i, contractjson.At("lot", errors.New("duplicate brokerage lot ID")))
			}
			seenLots[h.Lot.ID] = true
			result.Account.Holdings[i].Term = h.Lot.holdingTerm(a.AsOf)
		}
		if err := validateStatementLot(h); err != nil {
			return result, atItem("holdings", i, err)
		}
		if h.Value.cents < 0 {
			return result, atItem("holdings", i, contractjson.At("value", errors.New("supply a nonnegative holding value")))
		}
		var err error
		result.ItemizedValue, err = addMoney(result.ItemizedValue, h.Value)
		if err != nil {
			return result, atItem("holdings", i, contractjson.At("value", err))
		}
	}
	if known {
		result.UnitemizedBalance = KnownBalance(USDFromCents(balance.cents - result.ItemizedValue.cents))
	}
	if len(a.Holdings) > 0 {
		switch {
		case !known:
			result.HoldingsStatus = "unverified"
		case result.ItemizedValue.cents < balance.cents:
			result.HoldingsStatus = "partial"
		case result.ItemizedValue.cents > balance.cents:
			result.HoldingsStatus = "over-itemized"
		default:
			result.HoldingsStatus = "reconciled"
		}
	}
	return result, nil
}

func (r inventoryRecord) detail(id string) (InvestmentAccountDetail, error) {
	var payload storedBrokerageSnapshot
	raw := []byte(r.Document)
	if err := json.Unmarshal(raw, &payload); err != nil {
		return InvestmentAccountDetail{}, err
	}
	var a InvestmentAccount
	if payload.Account != nil {
		receipts := 0
		for _, present := range []bool{payload.NativeStatement != nil, payload.Execution != nil, payload.Dividend != nil, payload.Split != nil, payload.Interest != nil, payload.Transfer != nil} {
			if present {
				receipts++
			}
		}
		if receipts != 1 {
			return InvestmentAccountDetail{}, errors.New("invalid stored account snapshot evidence")
		}
		a = *payload.Account
	} else if err := json.Unmarshal(raw, &a); err != nil {
		return InvestmentAccountDetail{}, err
	}
	if a.ID != id || r.Revision <= 0 {
		return InvestmentAccountDetail{}, errors.New("invalid stored investment account identity or revision")
	}
	d, err := investmentDetail(a, r.Revision)
	d.NativeStatement = payload.NativeStatement
	d.Execution = payload.Execution
	d.Dividend = payload.Dividend
	d.Split = payload.Split
	d.Interest = payload.Interest
	d.Transfer = payload.Transfer
	return d, err
}
func readInvestmentAccount(r household.Reader, id string) (InvestmentAccountDetail, error) {
	rec, err := storage.Get[inventoryRecord](r, storage.K("inventory", id))
	if err != nil {
		return InvestmentAccountDetail{}, err
	}
	return rec.detail(id)
}

// SaveInvestmentAccount creates or revises a household account in one transaction.
func (h *Household) SaveInvestmentAccount(ctx context.Context, q SaveInvestmentAccountRequest) (InvestmentAccountDetail, error) {
	if err := validateCreateOrEditCounterRevision("revision", q.Revision); err != nil {
		return InvestmentAccountDetail{}, err
	}
	if q.NativeStatement != nil {
		if _, err := performanceDate(q.Account.AsOf); err != nil {
			return InvestmentAccountDetail{}, contractjson.At("account", contractjson.At("asOf", err))
		}
		translated, err := q.NativeStatement.ValueUSD(q.Account.AsOf)
		if err != nil {
			return InvestmentAccountDetail{}, contractjson.At("nativeStatement", err)
		}
		if _, supplied := q.Account.Balance.Value(); supplied && q.Account.Balance != translated {
			return InvestmentAccountDetail{}, contractjson.At("account", contractjson.At("balance", errors.New("the supplied USD balance must agree with the native valuation; use unknown to derive USD from the statement")))
		}
		q.Account.Balance = translated
	}
	detail, err := investmentDetail(q.Account, 1)
	if err != nil {
		return InvestmentAccountDetail{}, contractjson.At("account", err)
	}
	detail.NativeStatement = q.NativeStatement
	return transaction(ctx, h.db.Update, func(tx household.Writer) (InvestmentAccountDetail, error) {
		if err := checkNativeDestination(tx, q.Account.ID); err != nil {
			return detail, err
		}
		if q.ReconcileTrades {
			if detail.HoldingsStatus != "reconciled" {
				return detail, contractjson.At("account", errors.New("fully itemize the observed statement balance before reconciliation"))
			}
			history, err := readValuations(tx, q.Account.ID)
			if err != nil {
				return detail, err
			}
			last := brokeragePositionBaseline(history, "")
			if last == nil {
				return detail, errors.New("this account has no posted brokerage activity to reconcile")
			}
			if q.Account.AsOf < last.Account.AsOf {
				return detail, errors.New("statement date precedes latest brokerage activity")
			}
			if err := matchTradePositions(q.Account, *last, true); err != nil {
				return detail, err
			}
		}
		return writeInvestmentSnapshot(tx, detail, q.Revision)
	})
}

func writeInvestmentSnapshot(tx household.Writer, detail InvestmentAccountDetail, revision Revision) (InvestmentAccountDetail, error) {
	a := detail.Account
	var document any = a
	if detail.isBrokerageActivity() || detail.NativeStatement != nil {
		document = storedBrokerageSnapshot{NativeStatement: detail.NativeStatement, Account: &a, Execution: detail.Execution, Dividend: detail.Dividend, Split: detail.Split, Interest: detail.Interest, Transfer: detail.Transfer}
	}
	raw, err := json.Marshal(document)
	if err != nil {
		return detail, err
	}

	key := storage.K("inventory", a.ID)
	old, err := storage.Get[inventoryRecord](tx, key)
	if err != nil && !errors.Is(err, household.ErrNotFound) {
		return InvestmentAccountDetail{}, err
	}
	nextRev, err := checkCreateOrEditCounterRevision("revision", revision, old.Revision)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			if old.Revision == 0 {
				return InvestmentAccountDetail{}, fmt.Errorf("%w: investment account %q does not exist", ErrRevisionConflict, a.ID)
			}
			return InvestmentAccountDetail{}, fmt.Errorf("%w: investment account %q is at revision %s", ErrRevisionConflict, a.ID, RevisionFromInt64(old.Revision))
		}
		return InvestmentAccountDetail{}, err
	}
	detail.Revision = RevisionFromInt64(nextRev)
	rec := inventoryRecord{Revision: nextRev, Document: string(raw)}
	current := rec
	if old.Revision > 0 {
		prior, err := old.detail(a.ID)
		if err != nil {
			return detail, err
		}
		if prior.Account.Archived {
			return InvestmentAccountDetail{}, contractjson.Invalid(fmt.Errorf("investment account %q is archived and cannot be modified", a.ID))
		}
		if prior.Account.Kind == "hsa" {
			if err := validateHSAAccountUpdateReceipts(tx, a); err != nil {
				return InvestmentAccountDetail{}, err
			}
		}
		// Earlier stores retain only their latest observation. Seed its history once.
		has, err := storage.Exists(tx, valuationKey(a.ID, old.Revision))
		if err != nil {
			return detail, err
		}
		if !has {
			if err := writeValuation(tx, a.ID, old); err != nil {
				return detail, err
			}
		}
		if a.AsOf != "" && a.AsOf < prior.Account.AsOf {
			// The revision advances, but a backdated statement must not
			// replace the more recent opening balance used by a forecast.
			current.Document = old.Document
		}
	}
	if err := writeValuation(tx, a.ID, rec); err != nil {
		return detail, err
	}
	return detail, storage.Put(tx, key, current)
}

func (q InvestmentAccountFilter) matches(a InvestmentAccount) bool {
	if q.Owner != "" && !slices.ContainsFunc(a.Owners, func(o string) bool { return strings.EqualFold(q.Owner, o) }) {
		return false
	}
	if q.Institution != "" && !strings.EqualFold(q.Institution, a.Institution) || q.Kind != "" && !strings.EqualFold(q.Kind, a.Kind) {
		return false
	}
	if q.Search == "" {
		return true
	}
	for _, text := range []string{a.ID, a.Name, a.Institution, a.Employer, a.Beneficiary} {
		if strings.Contains(strings.ToLower(text), strings.ToLower(q.Search)) {
			return true
		}
	}
	return false
}

func scanInvestmentAccounts(tx household.Reader, visit func(InvestmentAccountDetail) error) error {
	rows, err := storage.Scan(tx, "inventory")
	if err != nil {
		return err
	}
	for _, row := range rows {
		var rec inventoryRecord
		if err := json.Unmarshal(row.Value, &rec); err != nil {
			return err
		}
		detail, err := rec.detail(row.Parts[0])
		if err != nil {
			return err
		}
		if err := visit(detail); err != nil {
			return err
		}
	}
	return nil
}

// InvestmentAccount finds a stable exact ID, then an unambiguous full display
// name (case-insensitive). A duplicate display name requires a stable ID.
func (h *Household) InvestmentAccount(ctx context.Context, idOrName string) (InvestmentAccountDetail, error) {
	if !inventoryLabel(idOrName) {
		return InvestmentAccountDetail{}, contractjson.At("id", errors.New("supply an account ID or display name"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (InvestmentAccountDetail, error) {
		d, err := readInvestmentAccount(tx, idOrName)
		if !errors.Is(err, household.ErrNotFound) {
			return d, err
		}
		var found InvestmentAccountDetail
		var ids []string
		err = scanInvestmentAccounts(tx, func(detail InvestmentAccountDetail) error {
			if strings.EqualFold(detail.Account.Name, idOrName) {
				ids = append(ids, detail.Account.ID)
				found = detail
			}
			return nil
		})
		if err != nil {
			return InvestmentAccountDetail{}, err
		}
		switch len(ids) {
		case 0:
			return InvestmentAccountDetail{}, fmt.Errorf("investment account %q: %w", idOrName, household.ErrNotFound)
		case 1:
			return found, nil
		default:
			return InvestmentAccountDetail{}, contractjson.Invalid(fmt.Errorf("multiple accounts named %q; select one of these IDs: %s", idOrName, strings.Join(ids, ", ")))
		}
	})
}

// InvestmentAccounts returns matching accounts in ID order and totals each
// statement balance once. Joint ownership and holdings never multiply that balance.
func (h *Household) InvestmentAccounts(ctx context.Context, q InvestmentAccountFilter) (InvestmentInventory, error) {
	if q.AsOf != "" {
		if _, err := performanceDate(q.AsOf); err != nil {
			return InvestmentInventory{}, contractjson.At("asOf", err)
		}
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (InvestmentInventory, error) {
		out := InvestmentInventory{Accounts: []InvestmentAccountDetail{}, ByInstitution: []InstitutionBalance{}}
		byInstitution := map[string]*InstitutionBalance{}
		err := scanInvestmentAccounts(tx, func(d InvestmentAccountDetail) error {
			if q.AsOf != "" {
				if err := ctx.Err(); err != nil {
					return err
				}
				revisions, err := readValuations(tx, d.Account.ID)
				if err != nil {
					return err
				}
				var found bool
				d, found = valuationAsOf(revisions, q.AsOf)
				if !found {
					return nil // No dated evidence of ownership by this close.
				}
			}
			a := d.Account
			if a.Archived && !q.IncludeArchived {
				return nil
			}
			if !q.matches(a) {
				return nil
			}
			out.Accounts = append(out.Accounts, d)
			key := strings.ToLower(a.Institution)
			group := byInstitution[key]
			if group == nil {
				group = &InstitutionBalance{Institution: a.Institution}
				byInstitution[key] = group
			}
			group.AccountCount++
			balance, known := a.Balance.Value()
			if !known {
				group.UnknownBalanceCount++
				out.UnknownBalanceCount++
				return nil
			}
			var err error
			out.KnownBalanceTotal, err = addMoney(out.KnownBalanceTotal, balance)
			if err != nil {
				return err
			}
			group.KnownBalanceTotal, err = addMoney(group.KnownBalanceTotal, balance)
			if err != nil {
				return err
			}
			if out.EarliestAsOf == "" || a.AsOf < out.EarliestAsOf {
				out.EarliestAsOf = a.AsOf
			}
			out.LatestAsOf = max(out.LatestAsOf, a.AsOf)
			return nil
		})
		if err != nil {
			return InvestmentInventory{}, err
		}
		for _, g := range byInstitution {
			out.ByInstitution = append(out.ByInstitution, *g)
		}
		slices.SortFunc(out.ByInstitution, func(a, b InstitutionBalance) int {
			return strings.Compare(strings.ToLower(a.Institution), strings.ToLower(b.Institution))
		})
		return out, nil
	})
}
