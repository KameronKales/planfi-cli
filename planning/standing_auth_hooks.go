package planning

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

// prepareStandingAuthOp enforces the host-scope invariant on mutating
// allowlisted operations and samples EvalInstant() exactly once before
// entering h.db.Update (ADR-0007 INV-0007-03).
//
// Matrix:
//   - Unscoped handle + sa == nil: manual unscoped operator mode (false, zero, nil).
//   - Unscoped handle + sa != nil: denied (standing_auth_scope_required).
//   - Scoped handle   + sa == nil: denied (standing_auth_scope_required).
//   - Scoped handle   + sa != nil: validates sa, samples EvalInstant once.
func prepareStandingAuthOp(h *Household, sa *StandingAuthContext) (bool, time.Time, error) {
	usingStandingAuth := sa != nil
	if usingStandingAuth {
		if err := sa.Validate(); err != nil {
			return false, time.Time{}, err
		}
	}
	if usingStandingAuth && !h.isStandingAuthScoped() {
		return false, time.Time{}, newStandingAuthDeniedError(StandingAuthReasonScopeRequired)
	}
	if !usingStandingAuth && h.isStandingAuthScoped() {
		return false, time.Time{}, newStandingAuthDeniedError(StandingAuthReasonScopeRequired)
	}
	if !usingStandingAuth {
		return false, time.Time{}, nil
	}
	evalNow, err := h.standingAuthScope.sampleEvalInstant()
	if err != nil {
		return false, time.Time{}, err
	}
	return true, evalNow, nil
}

func maxISOString(dates ...string) string {
	best := ""
	for _, d := range dates {
		if d != "" && d > best {
			best = d
		}
	}
	return best
}

// maxStandingAuthImpact returns max(a, b) in exact cents, failing closed to
// unknown (Balance{}) if either operand is unknown.
func maxStandingAuthImpact(a, b Balance) Balance {
	av, aOK := a.Value()
	bv, bOK := b.Value()
	if !aOK || !bOK {
		return Balance{}
	}
	if av.Cents() >= bv.Cents() {
		return a
	}
	return b
}

// addStandingAuthImpact adds two exact-cent Balances using math/big.Int,
// failing closed to unknown (Balance{}) if either operand is unknown or overflows int64.
func addStandingAuthImpact(a, b Balance) Balance {
	av, aOK := a.Value()
	bv, bOK := b.Value()
	if !aOK || !bOK {
		return Balance{}
	}
	sum := new(big.Int).Add(big.NewInt(av.Cents()), big.NewInt(bv.Cents()))
	if !sum.IsInt64() {
		return Balance{}
	}
	return KnownBalance(USDFromCents(sum.Int64()))
}

type absCentsAccumulator struct {
	total   big.Int
	unknown bool
}

func (a *absCentsAccumulator) addCents(cents int64) {
	if a.unknown {
		return
	}
	v := big.NewInt(cents)
	v.Abs(v)
	a.total.Add(&a.total, v)
}

func (a *absCentsAccumulator) addBalance(b Balance) {
	if a.unknown {
		return
	}
	v, ok := b.Value()
	if !ok {
		a.unknown = true
		return
	}
	a.addCents(v.Cents())
}

func (a *absCentsAccumulator) balance() Balance {
	if a.unknown || !a.total.IsInt64() {
		return Balance{}
	}
	return KnownBalance(USDFromCents(a.total.Int64()))
}

func standingAuthDefaultIdemKey(opName, preDigest string, parts ...string) string {
	h := sha256.New()
	h.Write([]byte(opName))
	h.Write([]byte{0})
	h.Write([]byte(preDigest))
	for _, p := range parts {
		h.Write([]byte{0})
		h.Write([]byte(p))
	}
	return opName + ":" + hex.EncodeToString(h.Sum(nil))[:24]
}

// recordStandingAuthUsageIdempotentTx writes an immutable rev-1
// StandingAuthorizationUsage receipt inside an existing h.db.Update transaction.
// When absImpact == $0.00 (idempotent no-op replay) and an immutable receipt
// for the exact same (grantId, periodKey, operationClass, idempotencyKey,
// operationName, actorId) already exists, it preserves the existing rev-1
// receipt without failing or double-counting. Any non-zero write attempting to
// reuse an existing idempotencyKey fails closed with ErrRevisionConflict.
func recordStandingAuthUsageIdempotentTx(
	tx household.Writer,
	clock resolvedStandingAuthClock,
	evalRes EvaluateAuthorizationResult,
	actorID string,
	opClass StandingAuthorizationClass,
	opName string,
	idempotencyKey string,
	absImpact USD,
	targetRefs []string,
	actorEntityID, sourceDocID, proposalID string,
) (VersionedEnvelope[StandingAuthorizationUsage], error) {
	if evalRes.Decision != StandingAuthDecisionAuthorized {
		return VersionedEnvelope[StandingAuthorizationUsage]{}, newStandingAuthErrorFromEval(evalRes)
	}
	if absImpact.Cents() == 0 {
		usageID, err := StandingAuthUsageID(evalRes.GrantID, evalRes.CumulativePeriodKey, opClass, idempotencyKey)
		if err != nil {
			return VersionedEnvelope[StandingAuthorizationUsage]{}, err
		}
		if existingRaw, getErr := tx.Get(storage.K(standingAuthUsageCollection, usageID)); getErr == nil {
			_, existingEnv, decErr := decodeStandingAuthUsageStoredEnvelope(existingRaw)
			if decErr != nil {
				return VersionedEnvelope[StandingAuthorizationUsage]{}, decErr
			}
			p := existingEnv.Payload
			if p.GrantID == evalRes.GrantID &&
				p.PeriodKey == evalRes.CumulativePeriodKey &&
				p.OperationClass == opClass &&
				p.OperationName == opName &&
				p.ActorID == actorID &&
				p.IdempotencyKey == idempotencyKey {
				return existingEnv, nil
			}
		} else if !errors.Is(getErr, household.ErrNotFound) {
			return VersionedEnvelope[StandingAuthorizationUsage]{}, getErr
		}
	}
	return recordStandingAuthUsageForEvalTx(
		tx,
		clock,
		evalRes,
		actorID,
		opClass,
		opName,
		idempotencyKey,
		absImpact,
		targetRefs,
		actorEntityID,
		sourceDocID,
		proposalID,
	)
}

// resolveBankDestinationTargetRefTx resolves a bank/card destination to its
// canonical SourceTargetRef, respecting active DataSource bindings before
// falling back to card:<dest> (for credit cards) or bank:<dest>.
func resolveBankDestinationTargetRefTx(tx household.Reader, dest string, isCreditCard bool) (SourceTargetRef, error) {
	if strings.TrimSpace(dest) == "" {
		return "", nil
	}
	sources, err := listActiveDataSourcesTx(tx)
	if err == nil {
		var bankMatch, cardMatch SourceTargetRef
		for _, env := range sources {
			for _, b := range env.Payload.Bindings {
				kind, id, splitErr := b.TargetRef.Split()
				if splitErr != nil || id != dest {
					continue
				}
				if kind == SourceTargetBank && bankMatch == "" {
					bankMatch = b.TargetRef
				} else if kind == SourceTargetCard && cardMatch == "" {
					cardMatch = b.TargetRef
				}
			}
		}
		if isCreditCard && cardMatch != "" {
			return cardMatch, nil
		}
		if !isCreditCard && bankMatch != "" {
			return bankMatch, nil
		}
		if bankMatch != "" {
			return bankMatch, nil
		}
		if cardMatch != "" {
			return cardMatch, nil
		}
	}
	if isCreditCard {
		return FormatSourceTargetRef(SourceTargetCard, dest)
	}
	return FormatSourceTargetRef(SourceTargetBank, dest)
}

func nonArchivedAccountsHoldingSymbolsTx(tx household.Reader, symbols []string) ([]SourceTargetRef, error) {
	if len(symbols) == 0 {
		return nil, nil
	}
	wanted := make(map[string]struct{}, len(symbols))
	for _, raw := range symbols {
		sym, err := quotes.NormalizeSymbol(raw)
		if err != nil {
			sym = strings.ToUpper(strings.TrimSpace(raw))
		}
		if sym != "" {
			wanted[sym] = struct{}{}
		}
	}
	seen := make(map[SourceTargetRef]struct{})
	var refs []SourceTargetRef
	err := scanInvestmentAccounts(tx, func(detail InvestmentAccountDetail) error {
		if detail.Account.Archived {
			return nil
		}
		matched := false
		for _, h := range detail.Account.Holdings {
			if h.AssetClass == RebalancingHoldingsAssetClassKindCash {
				continue
			}
			trimmed := strings.TrimSpace(h.Symbol)
			if trimmed == "" {
				continue
			}
			sym, err := quotes.NormalizeSymbol(trimmed)
			if err != nil {
				sym = strings.ToUpper(trimmed)
			}
			if _, ok := wanted[sym]; ok {
				if h.Lot != nil && h.Lot.Quantity().cmp(ShareQuantity{}) <= 0 {
					continue
				}
				if h.Lot == nil && h.Value.Cents() <= 0 {
					continue
				}
				matched = true
				break
			}
		}
		if !matched {
			return nil
		}
		ref, err := FormatSourceTargetRef(SourceTargetAccount, detail.Account.ID)
		if err != nil {
			return err
		}
		if _, dup := seen[ref]; !dup {
			seen[ref] = struct{}{}
			refs = append(refs, ref)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(refs, func(a, b SourceTargetRef) int {
		return strings.Compare(string(a), string(b))
	})
	return refs, nil
}

func balanceSheetChangedAccountRefsTx(tx household.Reader, preBS, postBS MonthlyCloseBalanceSheet) []SourceTargetRef {
	preByKey := make(map[balanceSheetAccountKey]MonthlyCloseBalanceSheetAccount, len(preBS.Accounts))
	for _, acct := range preBS.Accounts {
		preByKey[balanceSheetAccountKey{Sleeve: acct.Sleeve, Source: acct.Source, ID: acct.ID}] = acct
	}
	postByKey := make(map[balanceSheetAccountKey]MonthlyCloseBalanceSheetAccount, len(postBS.Accounts))
	for _, acct := range postBS.Accounts {
		postByKey[balanceSheetAccountKey{Sleeve: acct.Sleeve, Source: acct.Source, ID: acct.ID}] = acct
	}

	seen := make(map[SourceTargetRef]struct{})
	var refs []SourceTargetRef
	addKey := func(k balanceSheetAccountKey) {
		var (
			ref SourceTargetRef
			err error
		)
		switch k.Source {
		case "bank-register":
			if tx != nil {
				ref, err = resolveBankDestinationTargetRefTx(tx, k.ID, false)
			} else {
				ref, err = FormatSourceTargetRef(SourceTargetBank, k.ID)
			}
		case "native-budget", "bank", "native-bank":
			ref, err = FormatSourceTargetRef(SourceTargetBank, k.ID)
		case "card", "credit-card":
			ref, err = FormatSourceTargetRef(SourceTargetCard, k.ID)
		case "invest", "brokerage", "investment":
			ref, err = FormatSourceTargetRef(SourceTargetAccount, k.ID)
		case "lender-loan", "lender-escrow", "loan":
			ref, err = FormatSourceTargetRef(SourceTargetLoan, k.ID)
		case "real-estate", "property":
			ref, err = FormatSourceTargetRef(SourceTargetProperty, k.ID)
		case "other-asset", "other":
			ref, err = FormatSourceTargetRef(SourceTargetOther, k.ID)
		default:
			return
		}
		if err != nil || ref.IsEmpty() {
			return
		}
		if _, dup := seen[ref]; !dup {
			seen[ref] = struct{}{}
			refs = append(refs, ref)
		}
	}
	for k, preAcct := range preByKey {
		postAcct, inPost := postByKey[k]
		if !inPost || !balanceSheetAccountEqual(preAcct, postAcct) {
			addKey(k)
		}
	}
	for k := range postByKey {
		if _, inPre := preByKey[k]; !inPre {
			addKey(k)
		}
	}
	slices.SortFunc(refs, func(a, b SourceTargetRef) int {
		return strings.Compare(string(a), string(b))
	})
	return refs
}

func sourceTargetRefMatchesBalanceSheetAccount(ref SourceTargetRef, acct MonthlyCloseBalanceSheetAccount) bool {
	kind, id, err := ref.Split()
	if err != nil || id == "" || acct.ID != id {
		return false
	}
	switch kind {
	case SourceTargetBank, SourceTargetCard:
		return acct.Source == "bank-register" || acct.Source == "native-budget"
	case SourceTargetAccount:
		return acct.Source == "invest"
	case SourceTargetLoan:
		return acct.Source == "lender-loan" || acct.Source == "lender-escrow"
	case SourceTargetProperty:
		return acct.Source == "real-estate"
	case SourceTargetOther:
		return acct.Source == "other-asset"
	default:
		return false
	}
}

// affectedAccountsHaveUnknownBalance reports whether any account in refs appears
// in preBS or postBS with an unknown valuation (ADR-0007 INV-0007-08). This
// closes the edge case where an account was already unknown before a write and
// remains identically unknown afterward (so preAcct == postAcct would otherwise
// appear as $0.00 delta in computeGrossBalanceSheetDelta).
func affectedAccountsHaveUnknownBalance(preBS, postBS MonthlyCloseBalanceSheet, refs []SourceTargetRef) bool {
	if len(refs) == 0 {
		return false
	}
	check := func(accounts []MonthlyCloseBalanceSheetAccount) bool {
		for _, acct := range accounts {
			if _, ok := acct.Value.Value(); ok {
				continue
			}
			for _, ref := range refs {
				if sourceTargetRefMatchesBalanceSheetAccount(ref, acct) {
					return true
				}
			}
		}
		return false
	}
	return check(preBS.Accounts) || check(postBS.Accounts)
}

func sourceTargetRefsToStrings(refs []SourceTargetRef) []string {
	if len(refs) == 0 {
		return nil
	}
	out := make([]string, len(refs))
	for i, r := range refs {
		out[i] = string(r)
	}
	return out
}

func uniqueSortedSourceTargetRefs(refs []SourceTargetRef) []SourceTargetRef {
	if len(refs) == 0 {
		return nil
	}
	out := slices.Clone(refs)
	slices.SortFunc(out, func(a, b SourceTargetRef) int {
		return strings.Compare(string(a), string(b))
	})
	out = slices.Compact(out)
	return slices.Clip(out)
}
