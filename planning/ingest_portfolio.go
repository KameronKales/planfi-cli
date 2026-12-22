package planning

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

type plannedInvestmentAccountWrite struct {
	detail       InvestmentAccountDetail
	baseRevision Revision
}

type ingestAccountSimState struct {
	current  InvestmentAccountDetail
	history  []InvestmentAccountDetail
	seenIDs  map[string]InvestmentAccountDetail
	seenLots map[string]bool
}

type ingestOtherAssetSimState struct {
	rev int64
	env VersionedEnvelope[OtherAsset]
}

func cloneInvestmentHoldings(in []InvestmentHolding) []InvestmentHolding {
	if len(in) == 0 {
		return nil
	}
	out := make([]InvestmentHolding, len(in))
	for i, h := range in {
		c := h
		if h.CostBasis != nil {
			v := *h.CostBasis
			c.CostBasis = &v
		}
		if h.Lot != nil {
			l := *h.Lot
			c.Lot = &l
		}
		if len(h.RecentPurchaseDates) > 0 {
			c.RecentPurchaseDates = slices.Clone(h.RecentPurchaseDates)
		}
		out[i] = c
	}
	return out
}

func cloneInvestmentAccountDetail(in InvestmentAccountDetail) InvestmentAccountDetail {
	out := in
	out.Account.Owners = slices.Clone(in.Account.Owners)
	out.Account.Holdings = cloneInvestmentHoldings(in.Account.Holdings)
	out.Account.DesignatedRothBalance = cloneOtherAssetUSD(in.Account.DesignatedRothBalance)
	out.Account.DesignatedRothBasis = cloneOtherAssetUSD(in.Account.DesignatedRothBasis)
	out.Account.ContributionBasis = cloneOtherAssetUSD(in.Account.ContributionBasis)
	return out
}

func compareQuoteAsOf(incoming time.Time, incomingStamp, existingStamp string) int {
	if existingTime, err := time.Parse(time.RFC3339Nano, existingStamp); err == nil {
		switch {
		case incoming.Before(existingTime):
			return -1
		case incoming.After(existingTime):
			return 1
		default:
			return 0
		}
	}
	return strings.Compare(incomingStamp, existingStamp)
}

func (e *ingestBatchEvaluation) loadAccountSim(tx household.Reader, accountID string) (*ingestAccountSimState, error) {
	if state, ok := e.acctSim[accountID]; ok {
		return state, nil
	}
	current, err := readInvestmentAccount(tx, accountID)
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return nil, fmt.Errorf("investment account %q does not exist", accountID)
		}
		return nil, err
	}
	history, err := readValuations(tx, accountID)
	if err != nil {
		return nil, err
	}
	seenIDs := make(map[string]InvestmentAccountDetail)
	seenLots := make(map[string]bool)
	for _, snap := range history {
		switch {
		case snap.Execution != nil:
			seenIDs[snap.Execution.Trade.ID] = snap
		case snap.Dividend != nil:
			seenIDs[snap.Dividend.Dividend.ID] = snap
		case snap.Interest != nil:
			seenIDs[snap.Interest.Interest.ID] = snap
		case snap.Split != nil:
			seenIDs[snap.Split.Split.ID] = snap
		case snap.Transfer != nil:
			seenIDs[snap.Transfer.Transfer.ID] = snap
		}
		for _, h := range snap.Account.Holdings {
			if h.Lot != nil {
				seenLots[h.Lot.ID] = true
			}
		}
	}
	state := &ingestAccountSimState{
		current:  current,
		history:  history,
		seenIDs:  seenIDs,
		seenLots: seenLots,
	}
	e.acctSim[accountID] = state
	return state, nil
}

func (e *ingestBatchEvaluation) loadOtherAssetSim(tx household.Reader, otherID string) (*ingestOtherAssetSimState, error) {
	if state, ok := e.otherSim[otherID]; ok {
		return state, nil
	}
	rev, env, err := readActiveOtherAsset(tx, otherID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, fmt.Errorf("other asset %q does not exist or is archived", otherID)
		}
		return nil, err
	}
	state := &ingestOtherAssetSimState{
		rev: rev,
		env: env,
	}
	e.otherSim[otherID] = state
	return state, nil
}

func (e *ingestBatchEvaluation) loadQuoteSim(tx household.Reader, symbol string) (*storage.Quote, error) {
	if q, ok := e.quoteSim[symbol]; ok {
		return q, nil
	}
	stored, err := storage.Get[storage.Quote](tx, storage.K("quote", symbol))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) || errors.Is(err, storage.ErrNotFound) {
			e.quoteSim[symbol] = nil
			return nil, nil
		}
		return nil, err
	}
	copyQ := stored
	if stored.AsOf != nil {
		s := *stored.AsOf
		copyQ.AsOf = &s
	}
	e.quoteSim[symbol] = &copyQ
	return &copyQ, nil
}

func resolveBrokerageActivityAuthority(sourceEnv VersionedEnvelope[DataSource], item NormalizedBrokerageActivity) (resolvedBindingAuthority, error) {
	auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainTransactions, item.TargetRef)
	if err == nil {
		return auth, nil
	}
	switch item.Kind {
	case NormalizedBrokerageKindBuy, NormalizedBrokerageKindSell, NormalizedBrokerageKindSplit:
		if taxAuth, taxErr := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainTaxLots, item.TargetRef); taxErr == nil {
			return taxAuth, nil
		}
	}
	return resolvedBindingAuthority{}, err
}

func resolveAccountValuationAuthority(sourceEnv VersionedEnvelope[DataSource], targetKind SourceTargetKind, item NormalizedAccountValuation) (resolvedBindingAuthority, error) {
	auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainBalances, item.TargetRef)
	if err == nil {
		return auth, nil
	}
	if targetKind == SourceTargetAccount && len(item.Holdings) > 0 {
		hasLot := false
		for _, h := range item.Holdings {
			if h.Lot != nil {
				hasLot = true
				break
			}
		}
		if hasLot {
			if lotAuth, lotErr := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainTaxLots, item.TargetRef); lotErr == nil {
				return lotAuth, nil
			}
		}
		if holdAuth, holdErr := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainHoldings, item.TargetRef); holdErr == nil {
			return holdAuth, nil
		}
	}
	return resolvedBindingAuthority{}, err
}

func brokerageActivityPayloadDigest(a NormalizedBrokerageActivity) (string, error) {
	canonRef, err := ParseSourceTargetRef(string(a.TargetRef))
	if err != nil {
		return "", err
	}
	type canonicalLotSelection struct {
		LotID  string `json:"lotId"`
		Shares string `json:"shares"`
	}
	var sels []canonicalLotSelection
	if len(a.LotSelections) > 0 {
		sels = make([]canonicalLotSelection, len(a.LotSelections))
		for i, s := range a.LotSelections {
			sels[i] = canonicalLotSelection{LotID: s.LotID, Shares: s.Shares.String()}
		}
	}
	var sharesStr string
	if a.Shares != nil {
		sharesStr = a.Shares.String()
	}
	var priceCents, commCents, amtCents *int64
	if a.Price != nil {
		c := a.Price.Cents()
		priceCents = &c
	}
	if a.Commission != nil {
		c := a.Commission.Cents()
		commCents = &c
	}
	if a.Amount != nil {
		c := a.Amount.Cents()
		amtCents = &c
	}
	taxChar := a.TaxCharacter
	if a.Kind == NormalizedBrokerageKindDividend && taxChar == "" {
		taxChar = "unknown"
	}
	type canonicalBrokerageDigest struct {
		ItemType                  string                  `json:"itemType"`
		TargetRef                 string                  `json:"targetRef"`
		Kind                      string                  `json:"kind"`
		EffectiveDate             string                  `json:"effectiveDate"`
		Symbol                    string                  `json:"symbol,omitempty"`
		Shares                    string                  `json:"shares,omitempty"`
		PriceCents                *int64                  `json:"priceCents,omitempty"`
		CommissionCents           *int64                  `json:"commissionCents,omitempty"`
		AmountCents               *int64                  `json:"amountCents,omitempty"`
		TaxCharacter              string                  `json:"taxCharacter,omitempty"`
		LotID                     string                  `json:"lotId,omitempty"`
		LotSelections             []canonicalLotSelection `json:"lotSelections,omitempty"`
		NewShares                 int64                   `json:"newShares,omitempty"`
		OldShares                 int64                   `json:"oldShares,omitempty"`
		ReplacesPendingExternalID string                  `json:"replacesPendingExternalId,omitempty"`
	}
	return canonicalPayloadDigest(canonicalBrokerageDigest{
		ItemType:                  IngestItemTypeBrokerageActivity,
		TargetRef:                 string(canonRef),
		Kind:                      a.Kind,
		EffectiveDate:             a.EffectiveDate,
		Symbol:                    a.Symbol,
		Shares:                    sharesStr,
		PriceCents:                priceCents,
		CommissionCents:           commCents,
		AmountCents:               amtCents,
		TaxCharacter:              taxChar,
		LotID:                     a.LotID,
		LotSelections:             sels,
		NewShares:                 a.NewShares,
		OldShares:                 a.OldShares,
		ReplacesPendingExternalID: a.ReplacesPendingExternalID,
	})
}

func brokerageActivityFieldProvenance(a NormalizedBrokerageActivity, auth resolvedBindingAuthority, sourceDocID string) map[string]FieldProvenanceEntry {
	fields := []string{"/kind", "/effectiveDate"}
	if a.Symbol != "" {
		fields = append(fields, "/symbol")
	}
	if a.Shares != nil {
		fields = append(fields, "/shares")
	}
	if a.Price != nil {
		fields = append(fields, "/price")
	}
	if a.Commission != nil {
		fields = append(fields, "/commission")
	}
	if a.Amount != nil {
		fields = append(fields, "/amount")
	}
	if a.TaxCharacter != "" {
		fields = append(fields, "/taxCharacter")
	}
	if a.LotID != "" {
		fields = append(fields, "/lotId")
	}
	if len(a.LotSelections) > 0 {
		fields = append(fields, "/lotSelections")
	}
	if a.Kind == NormalizedBrokerageKindSplit {
		fields = append(fields, "/newShares", "/oldShares")
	}
	return buildFieldProvenance(
		fields,
		auth.Source.Payload.ID,
		a.ExternalRecordID,
		a.ObservedAt,
		a.EffectiveDate,
		auth.ValuationPolicy,
		auth.AuthorityRank,
		sourceDocID,
	)
}

func accountValuationPayloadDigest(v NormalizedAccountValuation) (string, error) {
	canonRef, err := ParseSourceTargetRef(string(v.TargetRef))
	if err != nil {
		return "", err
	}
	type canonicalAccountValuationDigest struct {
		ItemType      string              `json:"itemType"`
		TargetRef     string              `json:"targetRef"`
		EffectiveDate string              `json:"effectiveDate"`
		BalanceCents  int64               `json:"balanceCents"`
		Holdings      []InvestmentHolding `json:"holdings,omitempty"`
	}
	return canonicalPayloadDigest(canonicalAccountValuationDigest{
		ItemType:      IngestItemTypeAccountValuation,
		TargetRef:     string(canonRef),
		EffectiveDate: v.EffectiveDate,
		BalanceCents:  v.Balance.Cents(),
		Holdings:      v.Holdings,
	})
}

func accountValuationFieldProvenance(v NormalizedAccountValuation, auth resolvedBindingAuthority, sourceDocID string) map[string]FieldProvenanceEntry {
	fields := []string{"/balance", "/effectiveDate"}
	if len(v.Holdings) > 0 {
		fields = append(fields, "/holdings")
	}
	return buildFieldProvenance(
		fields,
		auth.Source.Payload.ID,
		v.ExternalRecordID,
		v.ObservedAt,
		v.EffectiveDate,
		auth.ValuationPolicy,
		auth.AuthorityRank,
		sourceDocID,
	)
}

func quotePayloadDigest(symbol string, price UnitPrice, asOfStamp string) (string, error) {
	type canonicalQuoteDigest struct {
		ItemType string `json:"itemType"`
		Symbol   string `json:"symbol"`
		Price    string `json:"price"`
		AsOf     string `json:"asOf"`
	}
	return canonicalPayloadDigest(canonicalQuoteDigest{
		ItemType: IngestItemTypeQuote,
		Symbol:   symbol,
		Price:    price.String(),
		AsOf:     asOfStamp,
	})
}

func quoteFieldProvenance(q NormalizedQuote, effectiveDate string, auth resolvedBindingAuthority, sourceDocID string) map[string]FieldProvenanceEntry {
	return buildFieldProvenance(
		[]string{"/symbol", "/price", "/asOf"},
		auth.Source.Payload.ID,
		q.ExternalRecordID,
		q.ObservedAt,
		effectiveDate,
		auth.ValuationPolicy,
		auth.AuthorityRank,
		sourceDocID,
	)
}

func liabilityBalancePayloadDigest(l NormalizedLiabilityBalance) (string, error) {
	canonRef, err := ParseSourceTargetRef(string(l.TargetRef))
	if err != nil {
		return "", err
	}
	var escrowCents *int64
	if l.EscrowBalance != nil {
		c := l.EscrowBalance.Cents()
		escrowCents = &c
	}
	type canonicalLiabilityDigest struct {
		ItemType              string `json:"itemType"`
		TargetRef             string `json:"targetRef"`
		EffectiveDate         string `json:"effectiveDate"`
		RemainingBalanceCents int64  `json:"remainingBalanceCents"`
		EscrowBalanceCents    *int64 `json:"escrowBalanceCents,omitempty"`
	}
	return canonicalPayloadDigest(canonicalLiabilityDigest{
		ItemType:              IngestItemTypeLiabilityBalance,
		TargetRef:             string(canonRef),
		EffectiveDate:         l.EffectiveDate,
		RemainingBalanceCents: l.RemainingBalance.Cents(),
		EscrowBalanceCents:    escrowCents,
	})
}

func liabilityBalanceFieldProvenance(l NormalizedLiabilityBalance, auth resolvedBindingAuthority, sourceDocID string) map[string]FieldProvenanceEntry {
	fields := []string{"/remainingBalance", "/effectiveDate"}
	if l.EscrowBalance != nil {
		fields = append(fields, "/escrowBalance")
	}
	return buildFieldProvenance(
		fields,
		auth.Source.Payload.ID,
		l.ExternalRecordID,
		l.ObservedAt,
		l.EffectiveDate,
		auth.ValuationPolicy,
		auth.AuthorityRank,
		sourceDocID,
	)
}

func payrollObservationPayloadDigest(p NormalizedPayrollObservation, normalizedEmployer string) (string, error) {
	canonRef, err := ParseSourceTargetRef(string(p.TargetRef))
	if err != nil {
		return "", err
	}
	centsPtr := func(u *USD) *int64 {
		if u == nil {
			return nil
		}
		c := u.Cents()
		return &c
	}
	type canonicalPayrollDigest struct {
		ItemType           string `json:"itemType"`
		TargetRef          string `json:"targetRef"`
		EffectiveDate      string `json:"effectiveDate"`
		Employer           string `json:"employer"`
		GrossPayCents      int64  `json:"grossPayCents"`
		NetPayCents        int64  `json:"netPayCents"`
		FederalTaxWithheld *int64 `json:"federalTaxWithheld,omitempty"`
		StateTaxWithheld   *int64 `json:"stateTaxWithheld,omitempty"`
		SocialSecurityTax  *int64 `json:"socialSecurityTax,omitempty"`
		MedicareTax        *int64 `json:"medicareTax,omitempty"`
		PreTaxRetirement   *int64 `json:"preTaxRetirement,omitempty"`
		RothRetirement     *int64 `json:"rothRetirement,omitempty"`
		HSAContribution    *int64 `json:"hsaContribution,omitempty"`
		HealthInsurance    *int64 `json:"healthInsurance,omitempty"`
		OtherDeductions    *int64 `json:"otherDeductions,omitempty"`
	}
	return canonicalPayloadDigest(canonicalPayrollDigest{
		ItemType:           IngestItemTypePayrollObservation,
		TargetRef:          string(canonRef),
		EffectiveDate:      p.EffectiveDate,
		Employer:           normalizedEmployer,
		GrossPayCents:      p.GrossPay.Cents(),
		NetPayCents:        p.NetPay.Cents(),
		FederalTaxWithheld: centsPtr(p.FederalTaxWithheld),
		StateTaxWithheld:   centsPtr(p.StateTaxWithheld),
		SocialSecurityTax:  centsPtr(p.SocialSecurityTax),
		MedicareTax:        centsPtr(p.MedicareTax),
		PreTaxRetirement:   centsPtr(p.PreTaxRetirement),
		RothRetirement:     centsPtr(p.RothRetirement),
		HSAContribution:    centsPtr(p.HSAContribution),
		HealthInsurance:    centsPtr(p.HealthInsurance),
		OtherDeductions:    centsPtr(p.OtherDeductions),
	})
}

func payrollObservationFieldProvenance(p NormalizedPayrollObservation, auth resolvedBindingAuthority, sourceDocID string) map[string]FieldProvenanceEntry {
	fields := []string{"/employer", "/grossPay", "/netPay", "/effectiveDate"}
	for _, opt := range []struct {
		path string
		val  *USD
	}{
		{"/federalTaxWithheld", p.FederalTaxWithheld},
		{"/stateTaxWithheld", p.StateTaxWithheld},
		{"/socialSecurityTax", p.SocialSecurityTax},
		{"/medicareTax", p.MedicareTax},
		{"/preTaxRetirement", p.PreTaxRetirement},
		{"/rothRetirement", p.RothRetirement},
		{"/hsaContribution", p.HSAContribution},
		{"/healthInsurance", p.HealthInsurance},
		{"/otherDeductions", p.OtherDeductions},
	} {
		if opt.val != nil {
			fields = append(fields, opt.path)
		}
	}
	return buildFieldProvenance(
		fields,
		auth.Source.Payload.ID,
		p.ExternalRecordID,
		p.ObservedAt,
		p.EffectiveDate,
		auth.ValuationPolicy,
		auth.AuthorityRank,
		sourceDocID,
	)
}

type validatedBrokerageActivityPlan struct {
	activityID string
	opensLot   bool
	numLegs    int
	cashAmount *USD
	buyTrade   *BrokerageTrade
	sellLegs   []BrokerageTrade
	dividend   *BrokerageDividend
	interest   *BrokerageInterest
	split      *BrokerageSplit
}

func prepareNormalizedBrokerageActivity(item NormalizedBrokerageActivity) (validatedBrokerageActivityPlan, error) {
	var plan validatedBrokerageActivityPlan
	comm := USD{}
	if item.Commission != nil {
		if item.Commission.Cents() < 0 {
			return plan, contractjson.At("commission", errors.New("supply a nonnegative commission"))
		}
		comm = *item.Commission
	}

	switch item.Kind {
	case NormalizedBrokerageKindBuy:
		if len(item.LotSelections) > 0 {
			return plan, contractjson.At("lotSelections", errors.New("lotSelections is only permitted for sell activities"))
		}
		if !inventoryLabel(item.Symbol) || item.Symbol != strings.ToUpper(item.Symbol) {
			return plan, contractjson.At("symbol", errors.New("supply the uppercase equity symbol"))
		}
		if item.Shares == nil || item.Shares.cmp(ShareQuantity{}) <= 0 {
			return plan, contractjson.At("shares", errors.New("supply positive shares"))
		}
		if item.Price == nil || item.Price.Cents() <= 0 {
			return plan, contractjson.At("price", errors.New("supply a positive USD execution price"))
		}
		tradeID := item.ExternalRecordID
		if item.LotID != "" {
			if !inventoryLabel(item.LotID) {
				return plan, contractjson.At("lotId", errors.New("supply a valid lotId"))
			}
			tradeID = item.LotID
		}
		trade := BrokerageTrade{
			ID:         tradeID,
			Date:       item.EffectiveDate,
			Side:       "buy",
			Symbol:     item.Symbol,
			Price:      *item.Price,
			Commission: comm,
		}
		trade.SetQuantity(*item.Shares)
		if err := trade.validate(); err != nil {
			return plan, err
		}
		gross, err := shareValue(*item.Shares, *item.Price)
		if err != nil {
			return plan, err
		}
		cost, err := addMoney(gross, comm)
		if err != nil {
			return plan, err
		}
		cash := USDFromCents(-cost.Cents())
		plan.activityID = tradeID
		plan.opensLot = true
		plan.numLegs = 1
		plan.cashAmount = &cash
		plan.buyTrade = &trade
		return plan, nil

	case NormalizedBrokerageKindSell:
		if !inventoryLabel(item.Symbol) || item.Symbol != strings.ToUpper(item.Symbol) {
			return plan, contractjson.At("symbol", errors.New("supply the uppercase equity symbol"))
		}
		if item.Shares == nil || item.Shares.cmp(ShareQuantity{}) <= 0 {
			return plan, contractjson.At("shares", errors.New("supply positive shares"))
		}
		if item.Price == nil || item.Price.Cents() <= 0 {
			return plan, contractjson.At("price", errors.New("supply a positive USD execution price"))
		}
		if item.LotID != "" && len(item.LotSelections) > 0 {
			return plan, contractjson.At("lotSelections", errors.New("supply either lotId or lotSelections for a sale, not both"))
		}
		gross, err := shareValue(*item.Shares, *item.Price)
		if err != nil {
			return plan, err
		}
		proceeds := USDFromCents(gross.Cents() - comm.Cents())
		if proceeds.Cents() < 0 {
			return plan, contractjson.At("commission", errors.New("commission exceeds gross sale proceeds"))
		}
		var selections []BrokerageLotSelection
		switch {
		case item.LotID != "":
			if !inventoryLabel(item.LotID) {
				return plan, contractjson.At("lotId", errors.New("supply a valid lotId"))
			}
			selections = []BrokerageLotSelection{{LotID: item.LotID, Shares: *item.Shares}}
		case len(item.LotSelections) > 0:
			seenLots := make(map[string]bool, len(item.LotSelections))
			var sum ShareQuantity
			for j, sel := range item.LotSelections {
				if !inventoryLabel(sel.LotID) {
					return plan, contractjson.At("lotSelections", contractjson.At(strconv.Itoa(j), contractjson.At("lotId", errors.New("lotSelection requires a valid lotId"))))
				}
				if sel.Shares.cmp(ShareQuantity{}) <= 0 {
					return plan, contractjson.At("lotSelections", contractjson.At(strconv.Itoa(j), contractjson.At("shares", errors.New("lotSelection requires positive shares"))))
				}
				if seenLots[sel.LotID] {
					return plan, contractjson.At("lotSelections", contractjson.At(strconv.Itoa(j), contractjson.At("lotId", fmt.Errorf("duplicate lotSelection %q", sel.LotID))))
				}
				seenLots[sel.LotID] = true
				sum, err = addShares(sum, sel.Shares)
				if err != nil {
					return plan, contractjson.At("lotSelections", err)
				}
			}
			if sum != *item.Shares {
				return plan, contractjson.At("lotSelections", fmt.Errorf("lotSelections total %s shares does not equal sale quantity %s", sum, *item.Shares))
			}
			selections = item.LotSelections
		case item.Status == SourceRecordStatePosted:
			return plan, contractjson.At("lotId", errors.New("posted sell requires lotId or lotSelections"))
		}
		plan.activityID = item.ExternalRecordID
		plan.cashAmount = &proceeds
		if len(selections) > 0 {
			legComms := allocateCommissionAcrossLegs(comm, selections, *item.Shares)
			legs := make([]BrokerageTrade, len(selections))
			for li, sel := range selections {
				legID := item.ExternalRecordID
				if len(selections) > 1 {
					legID = fmt.Sprintf("%s#lot-%d", item.ExternalRecordID, li+1)
				}
				t := BrokerageTrade{
					ID:         legID,
					Date:       item.EffectiveDate,
					Side:       "sell",
					Symbol:     item.Symbol,
					LotID:      sel.LotID,
					Price:      *item.Price,
					Commission: legComms[li],
				}
				t.SetQuantity(sel.Shares)
				if err := t.validate(); err != nil {
					return plan, err
				}
				legs[li] = t
			}
			plan.sellLegs = legs
			plan.numLegs = len(legs)
		} else {
			plan.numLegs = 1
		}
		return plan, nil

	case NormalizedBrokerageKindDividend:
		if item.LotID != "" {
			return plan, contractjson.At("lotId", errors.New("lotId is not supported for dividend activities"))
		}
		if len(item.LotSelections) > 0 {
			return plan, contractjson.At("lotSelections", errors.New("lotSelections is not supported for dividend activities"))
		}
		if item.Amount == nil || item.Amount.Cents() <= 0 {
			return plan, contractjson.At("amount", errors.New("supply positive USD dividend income received"))
		}
		taxChar := item.TaxCharacter
		if taxChar == "" {
			taxChar = "unknown"
		}
		div := BrokerageDividend{
			ID:           item.ExternalRecordID,
			Date:         item.EffectiveDate,
			Symbol:       item.Symbol,
			Amount:       *item.Amount,
			TaxCharacter: taxChar,
		}
		if item.Shares != nil || item.Price != nil {
			if item.Shares == nil || item.Shares.cmp(ShareQuantity{}) <= 0 {
				return plan, contractjson.At("shares", errors.New("dividend reinvestment requires positive shares"))
			}
			if item.Price == nil || item.Price.Cents() <= 0 {
				return plan, contractjson.At("price", errors.New("dividend reinvestment requires a positive USD price"))
			}
			reinv := &BrokerageReinvestment{
				Price:      *item.Price,
				Commission: comm,
			}
			reinv.SetQuantity(*item.Shares)
			div.Reinvestment = reinv
			plan.opensLot = true
		}
		if err := div.validate(); err != nil {
			return plan, err
		}
		amt := *item.Amount
		plan.activityID = div.ID
		plan.numLegs = 1
		plan.cashAmount = &amt
		plan.dividend = &div
		return plan, nil

	case NormalizedBrokerageKindInterest:
		if item.LotID != "" {
			return plan, contractjson.At("lotId", errors.New("lotId is not supported for interest activities"))
		}
		if len(item.LotSelections) > 0 {
			return plan, contractjson.At("lotSelections", errors.New("lotSelections is not supported for interest activities"))
		}
		if item.Amount == nil || item.Amount.Cents() <= 0 {
			return plan, contractjson.At("amount", errors.New("supply positive USD interest actually credited"))
		}
		intr := BrokerageInterest{
			ID:     item.ExternalRecordID,
			Date:   item.EffectiveDate,
			Amount: *item.Amount,
		}
		amt := *item.Amount
		plan.activityID = intr.ID
		plan.numLegs = 1
		plan.cashAmount = &amt
		plan.interest = &intr
		return plan, nil

	case NormalizedBrokerageKindSplit:
		if item.LotID != "" {
			return plan, contractjson.At("lotId", errors.New("lotId is not supported for split activities"))
		}
		if len(item.LotSelections) > 0 {
			return plan, contractjson.At("lotSelections", errors.New("lotSelections is not supported for split activities"))
		}
		sp := BrokerageSplit{
			ID:        item.ExternalRecordID,
			Date:      item.EffectiveDate,
			Symbol:    item.Symbol,
			NewShares: item.NewShares,
			OldShares: item.OldShares,
		}
		if err := sp.normalize(); err != nil {
			return plan, err
		}
		plan.activityID = sp.ID
		plan.numLegs = 1
		plan.split = &sp
		return plan, nil

	default:
		return plan, contractjson.At("kind", errors.New("kind must be buy, sell, dividend, interest, or split"))
	}
}

func brokeragePlanMatchesCanonicalHistory(acctState *ingestAccountSimState, plan validatedBrokerageActivityPlan) (matched bool, conflict bool, existingRef string) {
	accountID := acctState.current.Account.ID
	switch {
	case plan.buyTrade != nil:
		existing, ok := acctState.seenIDs[plan.buyTrade.ID]
		if !ok {
			return false, false, ""
		}
		if existing.Execution != nil && existing.Execution.Trade == *plan.buyTrade {
			return true, false, "investment-valuation:" + accountID + "/" + existing.Revision.String()
		}
		return false, true, "investment-valuation:" + accountID + "/" + existing.Revision.String()
	case len(plan.sellLegs) > 0:
		allExist := true
		anyExist := false
		var lastRev Revision
		for _, leg := range plan.sellLegs {
			existing, ok := acctState.seenIDs[leg.ID]
			if !ok {
				allExist = false
				continue
			}
			anyExist = true
			lastRev = existing.Revision
			if existing.Execution == nil || existing.Execution.Trade != leg {
				return false, true, "investment-valuation:" + accountID + "/" + existing.Revision.String()
			}
		}
		if allExist {
			return true, false, "investment-valuation:" + accountID + "/" + lastRev.String()
		}
		if anyExist {
			return false, true, "investment-valuation:" + accountID + "/" + lastRev.String()
		}
		return false, false, ""
	case plan.dividend != nil:
		existing, ok := acctState.seenIDs[plan.dividend.ID]
		if !ok {
			return false, false, ""
		}
		if existing.Dividend != nil && reflect.DeepEqual(existing.Dividend.Dividend, *plan.dividend) {
			return true, false, "investment-valuation:" + accountID + "/" + existing.Revision.String()
		}
		return false, true, "investment-valuation:" + accountID + "/" + existing.Revision.String()
	case plan.interest != nil:
		existing, ok := acctState.seenIDs[plan.interest.ID]
		if !ok {
			return false, false, ""
		}
		if existing.Interest != nil && existing.Interest.Interest == *plan.interest {
			return true, false, "investment-valuation:" + accountID + "/" + existing.Revision.String()
		}
		return false, true, "investment-valuation:" + accountID + "/" + existing.Revision.String()
	case plan.split != nil:
		existing, ok := acctState.seenIDs[plan.split.ID]
		if !ok {
			return false, false, ""
		}
		if existing.Split != nil && existing.Split.Split == *plan.split {
			return true, false, "investment-valuation:" + accountID + "/" + existing.Revision.String()
		}
		return false, true, "investment-valuation:" + accountID + "/" + existing.Revision.String()
	}
	return false, false, ""
}

func evaluateNormalizedBrokerageActivities(
	ctx context.Context,
	tx household.Reader,
	sourceEnv VersionedEnvelope[DataSource],
	req IngestNormalizedBatchRequest,
	importedAt string,
	seenBatchIDs map[sourceDomainExternalKey]struct{},
	eval *ingestBatchEvaluation,
) error {
	sourceID := sourceEnv.Payload.ID
	for i, item := range req.BrokerageActivities {
		if err := ctx.Err(); err != nil {
			return err
		}
		auth, err := resolveBrokerageActivityAuthority(sourceEnv, item)
		if err != nil {
			return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), err))
		}
		_, accountID, err := auth.TargetRef.Split()
		if err != nil {
			return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		if err := checkNativeDestination(tx, accountID); err != nil {
			return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		acctState, err := eval.loadAccountSim(tx, accountID)
		if err != nil {
			return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		if acctState.current.Account.Archived {
			return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef",
				fmt.Errorf("investment account %q is archived and cannot accept brokerage activity", accountID))))
		}

		plan, err := prepareNormalizedBrokerageActivity(item)
		if err != nil {
			return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), err))
		}

		recID, err := FormatSourceRecordID(sourceID, auth.Domain, item.ExternalRecordID)
		if err != nil {
			return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), err))
		}
		prov := brokerageActivityFieldProvenance(item, auth, req.SourceDocID)

		dupKey := sourceDomainExternalKey{sourceID: sourceID, domain: auth.Domain, externalID: item.ExternalRecordID}
		if _, dup := seenBatchIDs[dupKey]; dup {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:         IngestItemTypeBrokerageActivity,
				Domain:           auth.Domain,
				TargetRef:        auth.TargetRef,
				ExternalRecordID: item.ExternalRecordID,
				Status:           IngestItemStatusConflict,
				SourceRecordID:   recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictDuplicateExternalIDBatch,
					FieldPath:             "/externalRecordId",
					ExistingSourceID:      sourceID,
					ExistingAuthorityRank: auth.AuthorityRank,
					ExistingValue:         item.ExternalRecordID,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.ExternalRecordID,
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Deduplicate externalRecordId values within a single ingest-normalized-batch request.",
				},
				FieldProvenance: prov,
			})
			continue
		}
		seenBatchIDs[dupKey] = struct{}{}

		digest, err := brokerageActivityPayloadDigest(item)
		if err != nil {
			return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), err))
		}

		// Before staging any pending-to-posted transition, check whether a posted
		// activity already exists in canonical brokerage history so conflicts fail
		// closed without polluting eval.overlay and identical canonical matches
		// point directly to their canonical revision reference.
		canonicalMatched := false
		canonicalExistingRef := ""
		existingOverlay, existsInOverlay := eval.overlay.get(recID)
		if item.Status == SourceRecordStatePosted && (!existsInOverlay || existingOverlay.LifecycleState == SourceRecordStatePending) {
			matched, conflicted, existingRef := brokeragePlanMatchesCanonicalHistory(acctState, plan)
			if conflicted {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeBrokerageActivity,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: existingRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictReconciliationMismatch,
						FieldPath:             "/externalRecordId",
						ExistingValue:         existingRef,
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         item.ExternalRecordID,
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Canonical brokerage history already contains this activity ID with different terms.",
					},
					FieldProvenance: prov,
				})
				continue
			}
			canonicalMatched = matched
			canonicalExistingRef = existingRef
		}

		finalRev := nextCounterRevision(acctState.current.Revision) + int64(plan.numLegs-1)
		predictedPostedRef := "investment-valuation:" + accountID + "/" + RevisionFromInt64(finalRev).String()
		if canonicalMatched {
			predictedPostedRef = canonicalExistingRef
		}

		decision, err := evaluatePendingPostedTransition(eval.overlay, pendingPostedInput{
			SourceID:                  sourceID,
			Domain:                    auth.Domain,
			TargetRef:                 auth.TargetRef,
			ExternalRecordID:          item.ExternalRecordID,
			IncomingStatus:            item.Status,
			ReplacesPendingExternalID: item.ReplacesPendingExternalID,
			EffectiveDate:             item.EffectiveDate,
			ObservedAt:                item.ObservedAt,
			ImportedAt:                importedAt,
			SourceDocID:               req.SourceDocID,
			ValuationPolicy:           auth.ValuationPolicy,
			AuthorityRank:             auth.AuthorityRank,
			Amount:                    plan.cashAmount,
			PostedCanonicalRef:        predictedPostedRef,
			PayloadDigest:             digest,
			FieldProvenance:           prov,
		})
		if err != nil {
			return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), err))
		}

		if decision.ShouldSettle {
			if canonicalMatched {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeBrokerageActivity,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusCorroborated,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonicalExistingRef,
					SourceRecordID:     decision.SourceRecordID,
					FieldProvenance:    prov,
				})
				continue
			}

			if prior := lastBrokerageActivity(acctState.history); prior != nil {
				if item.EffectiveDate < prior.Account.AsOf {
					return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), contractjson.At("effectiveDate",
						errors.New("activity date precedes latest execution"))))
				}
				if err := matchTradePositions(acctState.current.Account, *prior, false); err != nil {
					return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), err))
				}
			}
			if plan.opensLot && acctState.seenLots[plan.activityID] {
				return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), contractjson.At("externalRecordId",
					errors.New("purchase ID conflicts with an existing or previously observed lot"))))
			}

			switch {
			case plan.buyTrade != nil:
				baseRev := acctState.current.Revision
				next, err := applyBrokerageTrade(cloneInvestmentAccountDetail(acctState.current), *plan.buyTrade)
				if err != nil {
					return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), err))
				}
				next = cloneInvestmentAccountDetail(next)
				acctState.current = next
				acctState.history = append(acctState.history, next)
				acctState.seenIDs[plan.buyTrade.ID] = next
				acctState.seenLots[plan.buyTrade.ID] = true
				eval.plannedAccountWrites = append(eval.plannedAccountWrites, plannedInvestmentAccountWrite{
					detail:       next,
					baseRevision: baseRev,
				})

			case len(plan.sellLegs) > 0:
				var selections []BrokerageLotSelection
				if item.LotID != "" {
					selections = []BrokerageLotSelection{{LotID: item.LotID, Shares: *item.Shares}}
				} else {
					selections = item.LotSelections
				}
				if err := validateExplicitLotSelections(acctState.current.Account, item.Symbol, item.EffectiveDate, *item.Shares, selections); err != nil {
					return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), err))
				}
				simTemp := cloneInvestmentAccountDetail(acctState.current)
				legWrites := make([]plannedInvestmentAccountWrite, 0, len(plan.sellLegs))
				for _, leg := range plan.sellLegs {
					baseRev := simTemp.Revision
					next, err := applyBrokerageTrade(cloneInvestmentAccountDetail(simTemp), leg)
					if err != nil {
						return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), err))
					}
					next = cloneInvestmentAccountDetail(next)
					legWrites = append(legWrites, plannedInvestmentAccountWrite{
						detail:       next,
						baseRevision: baseRev,
					})
					simTemp = next
				}
				for li, w := range legWrites {
					acctState.history = append(acctState.history, w.detail)
					acctState.seenIDs[plan.sellLegs[li].ID] = w.detail
				}
				acctState.current = simTemp
				eval.plannedAccountWrites = append(eval.plannedAccountWrites, legWrites...)

			case plan.dividend != nil:
				baseRev := acctState.current.Revision
				next, err := applyBrokerageDividend(cloneInvestmentAccountDetail(acctState.current), *plan.dividend)
				if err != nil {
					return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), err))
				}
				next = cloneInvestmentAccountDetail(next)
				acctState.current = next
				acctState.history = append(acctState.history, next)
				acctState.seenIDs[plan.dividend.ID] = next
				if plan.opensLot {
					acctState.seenLots[plan.dividend.ID] = true
				}
				eval.plannedAccountWrites = append(eval.plannedAccountWrites, plannedInvestmentAccountWrite{
					detail:       next,
					baseRevision: baseRev,
				})

			case plan.interest != nil:
				baseRev := acctState.current.Revision
				next, err := applyBrokerageInterest(cloneInvestmentAccountDetail(acctState.current), *plan.interest)
				if err != nil {
					return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), err))
				}
				next = cloneInvestmentAccountDetail(next)
				acctState.current = next
				acctState.history = append(acctState.history, next)
				acctState.seenIDs[plan.interest.ID] = next
				eval.plannedAccountWrites = append(eval.plannedAccountWrites, plannedInvestmentAccountWrite{
					detail:       next,
					baseRevision: baseRev,
				})

			case plan.split != nil:
				baseRev := acctState.current.Revision
				next, err := applyBrokerageSplit(cloneInvestmentAccountDetail(acctState.current), *plan.split)
				if err != nil {
					return contractjson.At("brokerageActivities", contractjson.At(strconv.Itoa(i), err))
				}
				next = cloneInvestmentAccountDetail(next)
				acctState.current = next
				acctState.history = append(acctState.history, next)
				acctState.seenIDs[plan.split.ID] = next
				eval.plannedAccountWrites = append(eval.plannedAccountWrites, plannedInvestmentAccountWrite{
					detail:       next,
					baseRevision: baseRev,
				})
			}
		}

		eval.recordOutcome(IngestItemOutcome{
			ItemType:           IngestItemTypeBrokerageActivity,
			Domain:             auth.Domain,
			TargetRef:          auth.TargetRef,
			ExternalRecordID:   item.ExternalRecordID,
			Status:             decision.OutcomeStatus,
			LifecycleState:     decision.LifecycleState,
			CanonicalRecordRef: decision.CanonicalRecordRef,
			SourceRecordID:     decision.SourceRecordID,
			Conflict:           decision.Conflict,
			FieldProvenance:    prov,
		})
	}
	return nil
}

func evaluateNormalizedAccountValuations(
	ctx context.Context,
	tx household.Reader,
	sourceEnv VersionedEnvelope[DataSource],
	req IngestNormalizedBatchRequest,
	conflictPolicy IngestConflictPolicy,
	importedAt string,
	seenBatchIDs map[sourceDomainExternalKey]struct{},
	eval *ingestBatchEvaluation,
) error {
	sourceID := sourceEnv.Payload.ID
	for i, item := range req.AccountValuations {
		if err := ctx.Err(); err != nil {
			return err
		}
		canonRefTarget, err := ParseSourceTargetRef(string(item.TargetRef))
		if err != nil {
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		targetKind, targetID, err := canonRefTarget.Split()
		if err != nil {
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		auth, err := resolveAccountValuationAuthority(sourceEnv, targetKind, item)
		if err != nil {
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
		}

		var (
			acctState      *ingestAccountSimState
			otherState     *ingestOtherAssetSimState
			currentAsOf    string
			currentKnown   bool
			currentBalance USD
			currentCanon   string
		)

		switch targetKind {
		case SourceTargetAccount:
			if err := checkNativeDestination(tx, targetID); err != nil {
				return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
			}
			acctState, err = eval.loadAccountSim(tx, targetID)
			if err != nil {
				return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
			}
			if acctState.current.Account.Archived {
				return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef",
					fmt.Errorf("investment account %q is archived and cannot accept valuations", targetID))))
			}
			currentAsOf = acctState.current.Account.AsOf
			currentBalance, currentKnown = acctState.current.Account.Balance.Value()
			currentCanon = "investment-valuation:" + targetID + "/" + acctState.current.Revision.String()

		case SourceTargetOther:
			if len(item.Holdings) > 0 {
				return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("holdings",
					errors.New("holdings are not supported for other:* asset valuations"))))
			}
			if item.Balance.Cents() > OtherAssetMaxAmountCents {
				return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("balance",
					errors.New("balance exceeds maximum supported other-asset valuation of $1,000,000,000.00"))))
			}
			otherState, err = eval.loadOtherAssetSim(tx, targetID)
			if err != nil {
				return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
			}
			currentAsOf = otherState.env.Payload.ValuedAsOf
			if otherState.env.Payload.ValuationUSD != nil {
				currentKnown = true
				currentBalance = *otherState.env.Payload.ValuationUSD
			}
			currentCanon = "other-asset:" + targetID + "/" + otherState.env.Revision.String()

		default:
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef",
				errors.New("targetRef must be an account:<id> or other:<id> reference"))))
		}

		recID, err := FormatSourceRecordID(sourceID, auth.Domain, item.ExternalRecordID)
		if err != nil {
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
		}
		prov := accountValuationFieldProvenance(item, auth, req.SourceDocID)

		dupKey := sourceDomainExternalKey{sourceID: sourceID, domain: auth.Domain, externalID: item.ExternalRecordID}
		if _, dup := seenBatchIDs[dupKey]; dup {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:         IngestItemTypeAccountValuation,
				Domain:           auth.Domain,
				TargetRef:        auth.TargetRef,
				ExternalRecordID: item.ExternalRecordID,
				Status:           IngestItemStatusConflict,
				SourceRecordID:   recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictDuplicateExternalIDBatch,
					FieldPath:             "/externalRecordId",
					ExistingSourceID:      sourceID,
					ExistingAuthorityRank: auth.AuthorityRank,
					ExistingValue:         item.ExternalRecordID,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.ExternalRecordID,
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Deduplicate externalRecordId values within a single ingest-normalized-batch request.",
				},
				FieldProvenance: prov,
			})
			continue
		}
		seenBatchIDs[dupKey] = struct{}{}

		digest, err := accountValuationPayloadDigest(item)
		if err != nil {
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
		}

		// Same-source externalRecordId idempotency / mutation guard.
		if existing, exists := eval.overlay.get(recID); exists {
			if existing.LifecycleState == SourceRecordStatePosted && existing.PayloadDigest == digest && existing.TargetRef == auth.TargetRef {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeAccountValuation,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusDuplicate,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: existing.CanonicalRecordRef,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}
			if existing.LifecycleState != SourceRecordStateSuperseded || existing.PayloadDigest != digest || existing.TargetRef != auth.TargetRef {
				fieldPath := "/payload"
				existingVal := existing.PayloadDigest
				incomingVal := digest
				if existing.TargetRef != auth.TargetRef {
					fieldPath = "/targetRef"
					existingVal = string(existing.TargetRef)
					incomingVal = string(auth.TargetRef)
				} else if existing.Amount != nil && existing.Amount.Cents() != item.Balance.Cents() {
					fieldPath = "/balance"
					existingVal = existing.Amount.String()
					incomingVal = item.Balance.String()
				} else if existing.EffectiveDate != item.EffectiveDate {
					fieldPath = "/effectiveDate"
					existingVal = existing.EffectiveDate
					incomingVal = item.EffectiveDate
				}
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeAccountValuation,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     existing.LifecycleState,
					CanonicalRecordRef: existing.CanonicalRecordRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictMutatedPostedRecord,
						FieldPath:             fieldPath,
						ExistingSourceID:      existing.SourceID,
						ExistingAuthorityRank: existing.AuthorityRank,
						ExistingValue:         existingVal,
						ExistingObservedAt:    existing.ObservedAt,
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         incomingVal,
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Posted account valuation externalRecordId is immutable; use a new externalRecordId or supersede with a higher-authority source.",
					},
					FieldProvenance: prov,
				})
				continue
			}
		}

		// Out-of-order guard: older effectiveDate never regresses current balance (Financial Case 3c).
		if currentAsOf != "" && item.EffectiveDate < currentAsOf {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeAccountValuation,
				Domain:             auth.Domain,
				TargetRef:          auth.TargetRef,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusIgnoredStaleObservation,
				CanonicalRecordRef: currentCanon,
				SourceRecordID:     recID,
				FieldProvenance:    prov,
			})
			continue
		}

		// Preserve explicit $0.00 by always allocating a non-nil *USD.
		amt := USDFromCents(item.Balance.Cents())

		applyValuationWrite := func() (string, error) {
			if targetKind == SourceTargetAccount {
				nextAcct := cloneInvestmentAccountDetail(acctState.current).Account
				nextAcct.AsOf = item.EffectiveDate
				nextAcct.Balance = KnownBalance(amt)
				if len(item.Holdings) > 0 {
					nextAcct.Holdings = cloneInvestmentHoldings(item.Holdings)
				}
				nextRev := nextCounterRevision(acctState.current.Revision)
				nextDetail, err := investmentDetail(nextAcct, nextRev)
				if err != nil {
					return "", err
				}
				if acctState.current.Account.Kind == "hsa" {
					if err := validateHSAAccountUpdateReceipts(tx, nextDetail.Account); err != nil {
						return "", err
					}
				}
				nextDetail = cloneInvestmentAccountDetail(nextDetail)
				baseRev := acctState.current.Revision
				acctState.current = nextDetail
				acctState.history = append(acctState.history, nextDetail)
				eval.plannedAccountWrites = append(eval.plannedAccountWrites, plannedInvestmentAccountWrite{
					detail:       nextDetail,
					baseRevision: baseRev,
				})
				return "investment-valuation:" + targetID + "/" + nextDetail.Revision.String(), nil
			}

			nextOther := cloneNormalizedOtherAsset(otherState.env.Payload)
			valCopy := USDFromCents(amt.Cents())
			nextOther.ValuationUSD = &valCopy
			nextOther.ValuedAsOf = item.EffectiveDate
			effectiveAt := req.EffectiveAt
			if effectiveAt == "" {
				effectiveAt = item.EffectiveDate
			}
			saveReq := SaveOtherAssetRequest{
				ExpectedRevision: otherState.env.Revision,
				EffectiveAt:      effectiveAt,
				ActorEntityID:    req.ActorEntityID,
				SourceDocID:      req.SourceDocID,
				ProposalID:       req.ProposalID,
				Payload:          nextOther,
			}
			canonReq, err := saveReq.Canonical()
			if err != nil {
				return "", err
			}
			if err := resolveOtherAssetDocumentRefs(tx, nextOther.DocumentRefIDs); err != nil {
				return "", err
			}
			nextRev := otherState.rev + 1
			otherState.rev = nextRev
			otherState.env.Revision = RevisionFromInt64(nextRev)
			otherState.env.Payload = cloneNormalizedOtherAsset(canonReq.Payload)
			otherState.env.EffectiveAt = canonReq.EffectiveAt
			eval.plannedOtherAssetWrites = append(eval.plannedOtherAssetWrites, saveReq)
			return "other-asset:" + targetID + "/" + RevisionFromInt64(nextRev).String(), nil
		}

		// Same-date corroboration vs authority conflict / supersession.
		existingPosted := eval.overlay.postedValuationRecordsForTargetDate(auth.TargetRef, item.EffectiveDate)
		if len(existingPosted) > 0 {
			best := existingPosted[0]
			sameBalance := best.Amount != nil && best.Amount.Cents() == item.Balance.Cents()
			holdingsMismatch := false
			if sameBalance && targetKind == SourceTargetAccount && len(item.Holdings) > 0 && len(acctState.current.Account.Holdings) > 0 {
				probeAcct := acctState.current.Account
				probeAcct.AsOf = item.EffectiveDate
				probeAcct.Balance = KnownBalance(amt)
				probeAcct.Holdings = cloneInvestmentHoldings(item.Holdings)
				probeDetail, err := investmentDetail(probeAcct, nextCounterRevision(acctState.current.Revision))
				if err != nil {
					return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
				}
				if !reflect.DeepEqual(probeDetail.Account.Holdings, acctState.current.Account.Holdings) {
					holdingsMismatch = true
				}
			}

			if sameBalance && !holdingsMismatch {
				if targetKind == SourceTargetAccount && len(item.Holdings) > 0 && len(acctState.current.Account.Holdings) == 0 {
					nextRef, err := applyValuationWrite()
					if err != nil {
						return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
					}
					rec := SourceRecord{
						ID:                 recID,
						SourceID:           sourceID,
						ExternalRecordID:   item.ExternalRecordID,
						TargetRef:          auth.TargetRef,
						Domain:             auth.Domain,
						LifecycleState:     SourceRecordStatePosted,
						EffectiveDate:      item.EffectiveDate,
						ObservedAt:         item.ObservedAt,
						ImportedAt:         importedAt,
						SourceDocID:        req.SourceDocID,
						ValuationPolicy:    auth.ValuationPolicy,
						AuthorityRank:      auth.AuthorityRank,
						Amount:             &amt,
						CanonicalRecordRef: nextRef,
						PayloadDigest:      digest,
						FieldProvenance:    prov,
					}
					eval.overlay.stage(rec)
					eval.recordOutcome(IngestItemOutcome{
						ItemType:           IngestItemTypeAccountValuation,
						Domain:             auth.Domain,
						TargetRef:          auth.TargetRef,
						ExternalRecordID:   item.ExternalRecordID,
						Status:             IngestItemStatusApplied,
						LifecycleState:     SourceRecordStatePosted,
						CanonicalRecordRef: nextRef,
						SourceRecordID:     recID,
						FieldProvenance:    prov,
					})
					continue
				}
				rec := SourceRecord{
					ID:                 recID,
					SourceID:           sourceID,
					ExternalRecordID:   item.ExternalRecordID,
					TargetRef:          auth.TargetRef,
					Domain:             auth.Domain,
					LifecycleState:     SourceRecordStatePosted,
					EffectiveDate:      item.EffectiveDate,
					ObservedAt:         item.ObservedAt,
					ImportedAt:         importedAt,
					SourceDocID:        req.SourceDocID,
					ValuationPolicy:    auth.ValuationPolicy,
					AuthorityRank:      auth.AuthorityRank,
					Amount:             &amt,
					CanonicalRecordRef: currentCanon,
					PayloadDigest:      digest,
					FieldProvenance:    prov,
				}
				eval.overlay.stage(rec)
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeAccountValuation,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusCorroborated,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: currentCanon,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}

			fieldPath := "/balance"
			existingVal := ""
			incomingVal := item.Balance.String()
			if best.Amount != nil {
				existingVal = best.Amount.String()
			}
			if holdingsMismatch {
				fieldPath = "/holdings"
				existingVal = fmt.Sprintf("%d holdings", len(acctState.current.Account.Holdings))
				incomingVal = fmt.Sprintf("%d holdings", len(item.Holdings))
			}

			// Higher-authority incoming source (strictly lower authorityRank).
			if auth.AuthorityRank < best.AuthorityRank {
				if conflictPolicy == IngestConflictPolicyAuthoritativeSupersedes {
					for _, lower := range existingPosted {
						sup := lower
						sup.LifecycleState = SourceRecordStateSuperseded
						sup.ImportedAt = importedAt
						eval.overlay.stage(sup)
					}
					nextRef, err := applyValuationWrite()
					if err != nil {
						return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
					}
					rec := SourceRecord{
						ID:                 recID,
						SourceID:           sourceID,
						ExternalRecordID:   item.ExternalRecordID,
						TargetRef:          auth.TargetRef,
						Domain:             auth.Domain,
						LifecycleState:     SourceRecordStatePosted,
						EffectiveDate:      item.EffectiveDate,
						ObservedAt:         item.ObservedAt,
						ImportedAt:         importedAt,
						SourceDocID:        req.SourceDocID,
						ValuationPolicy:    auth.ValuationPolicy,
						AuthorityRank:      auth.AuthorityRank,
						Amount:             &amt,
						CanonicalRecordRef: nextRef,
						PayloadDigest:      digest,
						FieldProvenance:    prov,
					}
					eval.overlay.stage(rec)
					eval.recordOutcome(IngestItemOutcome{
						ItemType:           IngestItemTypeAccountValuation,
						Domain:             auth.Domain,
						TargetRef:          auth.TargetRef,
						ExternalRecordID:   item.ExternalRecordID,
						Status:             IngestItemStatusApplied,
						LifecycleState:     SourceRecordStatePosted,
						CanonicalRecordRef: nextRef,
						SourceRecordID:     recID,
						FieldProvenance:    prov,
					})
					continue
				}

				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeAccountValuation,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: currentCanon,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictAuthorityOverrideReq,
						FieldPath:             fieldPath,
						ExistingSourceID:      best.SourceID,
						ExistingAuthorityRank: best.AuthorityRank,
						ExistingValue:         existingVal,
						ExistingObservedAt:    best.ObservedAt,
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         incomingVal,
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Higher-authority source disagrees with a persisted lower-authority valuation; retry with conflictPolicy=\"authoritative_supersedes\" to supersede.",
					},
					FieldProvenance: prov,
				})
				continue
			}

			// Lower authority or same source disagreeing on the same date (Financial Case 3a).
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeAccountValuation,
				Domain:             auth.Domain,
				TargetRef:          auth.TargetRef,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusConflict,
				LifecycleState:     SourceRecordStatePosted,
				CanonicalRecordRef: currentCanon,
				SourceRecordID:     recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictAuthorityConflict,
					FieldPath:             fieldPath,
					ExistingSourceID:      best.SourceID,
					ExistingAuthorityRank: best.AuthorityRank,
					ExistingValue:         existingVal,
					ExistingObservedAt:    best.ObservedAt,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         incomingVal,
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Lower-authority source cannot overwrite an existing authoritative account valuation; reconcile the authoritative source first.",
				},
				FieldProvenance: prov,
			})
			continue
		}

		// No SourceRecord yet on this date, check existing canonical valuation on the exact same date.
		if currentKnown && currentAsOf == item.EffectiveDate {
			if currentBalance.Cents() != item.Balance.Cents() {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeAccountValuation,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: currentCanon,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictAuthorityConflict,
						FieldPath:             "/balance",
						ExistingValue:         currentBalance.String(),
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         item.Balance.String(),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Incoming valuation disagrees with an existing canonical valuation recorded for the same effectiveDate.",
					},
					FieldProvenance: prov,
				})
				continue
			}

			holdingsMismatch := false
			if targetKind == SourceTargetAccount && len(item.Holdings) > 0 && len(acctState.current.Account.Holdings) > 0 {
				probeAcct := acctState.current.Account
				probeAcct.AsOf = item.EffectiveDate
				probeAcct.Balance = KnownBalance(amt)
				probeAcct.Holdings = cloneInvestmentHoldings(item.Holdings)
				probeDetail, err := investmentDetail(probeAcct, nextCounterRevision(acctState.current.Revision))
				if err != nil {
					return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
				}
				if !reflect.DeepEqual(probeDetail.Account.Holdings, acctState.current.Account.Holdings) {
					holdingsMismatch = true
				}
			}
			if holdingsMismatch {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeAccountValuation,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: currentCanon,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictAuthorityConflict,
						FieldPath:             "/holdings",
						ExistingValue:         fmt.Sprintf("%d holdings", len(acctState.current.Account.Holdings)),
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         fmt.Sprintf("%d holdings", len(item.Holdings)),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Incoming holdings disagree with existing canonical holdings recorded for the same effectiveDate.",
					},
					FieldProvenance: prov,
				})
				continue
			}

			if targetKind != SourceTargetAccount || len(item.Holdings) == 0 || len(acctState.current.Account.Holdings) > 0 {
				rec := SourceRecord{
					ID:                 recID,
					SourceID:           sourceID,
					ExternalRecordID:   item.ExternalRecordID,
					TargetRef:          auth.TargetRef,
					Domain:             auth.Domain,
					LifecycleState:     SourceRecordStatePosted,
					EffectiveDate:      item.EffectiveDate,
					ObservedAt:         item.ObservedAt,
					ImportedAt:         importedAt,
					SourceDocID:        req.SourceDocID,
					ValuationPolicy:    auth.ValuationPolicy,
					AuthorityRank:      auth.AuthorityRank,
					Amount:             &amt,
					CanonicalRecordRef: currentCanon,
					PayloadDigest:      digest,
					FieldProvenance:    prov,
				}
				eval.overlay.stage(rec)
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeAccountValuation,
					Domain:             auth.Domain,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusCorroborated,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: currentCanon,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}
		}

		// Fresh newer (or initial) valuation (including explicit $0.00).
		nextRef, err := applyValuationWrite()
		if err != nil {
			return contractjson.At("accountValuations", contractjson.At(strconv.Itoa(i), err))
		}
		rec := SourceRecord{
			ID:                 recID,
			SourceID:           sourceID,
			ExternalRecordID:   item.ExternalRecordID,
			TargetRef:          auth.TargetRef,
			Domain:             auth.Domain,
			LifecycleState:     SourceRecordStatePosted,
			EffectiveDate:      item.EffectiveDate,
			ObservedAt:         item.ObservedAt,
			ImportedAt:         importedAt,
			SourceDocID:        req.SourceDocID,
			ValuationPolicy:    auth.ValuationPolicy,
			AuthorityRank:      auth.AuthorityRank,
			Amount:             &amt,
			CanonicalRecordRef: nextRef,
			PayloadDigest:      digest,
			FieldProvenance:    prov,
		}
		eval.overlay.stage(rec)
		eval.recordOutcome(IngestItemOutcome{
			ItemType:           IngestItemTypeAccountValuation,
			Domain:             auth.Domain,
			TargetRef:          auth.TargetRef,
			ExternalRecordID:   item.ExternalRecordID,
			Status:             IngestItemStatusApplied,
			LifecycleState:     SourceRecordStatePosted,
			CanonicalRecordRef: nextRef,
			SourceRecordID:     recID,
			FieldProvenance:    prov,
		})
	}
	return nil
}

func evaluateNormalizedQuotes(
	ctx context.Context,
	tx household.Reader,
	sourceEnv VersionedEnvelope[DataSource],
	req IngestNormalizedBatchRequest,
	conflictPolicy IngestConflictPolicy,
	importedAt string,
	seenBatchIDs map[sourceDomainExternalKey]struct{},
	eval *ingestBatchEvaluation,
) error {
	sourceID := sourceEnv.Payload.ID
	for i, item := range req.Quotes {
		if err := ctx.Err(); err != nil {
			return err
		}
		auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainPrices, "")
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), err))
		}
		symbol, err := quotes.NormalizeSymbol(item.Symbol)
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), contractjson.At("symbol", err)))
		}
		priceFloat, err := planwire.ExactNumber(item.Price.String())
		if err != nil || priceFloat <= 0 {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), contractjson.At("price", errors.New("supply a positive USD price within engine precision"))))
		}
		asOfTime, err := storage.ValidateRecordedAt(item.AsOf)
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), contractjson.At("asOf", contractjson.Invalid(err))))
		}
		if asOfTime.UTC().Year() < 1 || asOfTime.UTC().Year() > 9999 {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), contractjson.At("asOf", errors.New("supply a market observation timestamp"))))
		}
		quoteRow, err := quotes.Validate(quotes.Quote{
			Symbol: symbol,
			Price:  priceFloat,
			AsOf:   asOfTime.UTC(),
			Source: sourceID,
		})
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), err))
		}
		canonPrice, err := ParseUnitPrice(strconv.FormatFloat(quoteRow.Price, 'f', -1, 64))
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), contractjson.At("price", err)))
		}
		asOfStamp := quoteRow.AsOf.UTC().Format("2006-01-02T15:04:05.000000000Z")
		effectiveDate := quoteRow.AsOf.UTC().Format("2006-01-02")
		canonRef := "quote:" + symbol + "/" + asOfStamp

		recID, err := FormatSourceRecordID(sourceID, DataSourceDomainPrices, item.ExternalRecordID)
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), err))
		}
		prov := quoteFieldProvenance(item, effectiveDate, auth, req.SourceDocID)

		dupKey := sourceDomainExternalKey{sourceID: sourceID, domain: DataSourceDomainPrices, externalID: item.ExternalRecordID}
		if _, dup := seenBatchIDs[dupKey]; dup {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:         IngestItemTypeQuote,
				Domain:           DataSourceDomainPrices,
				ExternalRecordID: item.ExternalRecordID,
				Status:           IngestItemStatusConflict,
				SourceRecordID:   recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictDuplicateExternalIDBatch,
					FieldPath:             "/externalRecordId",
					ExistingSourceID:      sourceID,
					ExistingAuthorityRank: auth.AuthorityRank,
					ExistingValue:         item.ExternalRecordID,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.ExternalRecordID,
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Deduplicate externalRecordId values within a single ingest-normalized-batch request.",
				},
				FieldProvenance: prov,
			})
			continue
		}
		seenBatchIDs[dupKey] = struct{}{}

		digest, err := quotePayloadDigest(symbol, canonPrice, asOfStamp)
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), err))
		}

		// Same-source externalRecordId idempotency / mutation guard.
		if existing, exists := eval.overlay.get(recID); exists {
			if existing.LifecycleState == SourceRecordStatePosted && existing.PayloadDigest == digest {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeQuote,
					Domain:             DataSourceDomainPrices,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusDuplicate,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: existing.CanonicalRecordRef,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}
			if existing.LifecycleState != SourceRecordStateSuperseded || existing.PayloadDigest != digest {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeQuote,
					Domain:             DataSourceDomainPrices,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     existing.LifecycleState,
					CanonicalRecordRef: existing.CanonicalRecordRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictMutatedPostedRecord,
						FieldPath:             "/price",
						ExistingSourceID:      existing.SourceID,
						ExistingAuthorityRank: existing.AuthorityRank,
						ExistingValue:         existing.PayloadDigest,
						ExistingObservedAt:    existing.ObservedAt,
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         canonPrice.String(),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Posted quote externalRecordId is immutable; use a new externalRecordId or supersede with a higher-authority price source.",
					},
					FieldProvenance: prov,
				})
				continue
			}
		}

		existingQuote, err := eval.loadQuoteSim(tx, symbol)
		if err != nil {
			return contractjson.At("quotes", contractjson.At(strconv.Itoa(i), err))
		}

		// Out-of-order stale-quote guard (monotonicity).
		if existingQuote != nil && existingQuote.AsOf != nil && compareQuoteAsOf(quoteRow.AsOf, asOfStamp, *existingQuote.AsOf) < 0 {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeQuote,
				Domain:             DataSourceDomainPrices,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusIgnoredStaleObservation,
				CanonicalRecordRef: "quote:" + symbol + "/" + *existingQuote.AsOf,
				SourceRecordID:     recID,
				FieldProvenance:    prov,
			})
			continue
		}

		// Same-timestamp corroboration vs globalAuthorityRank conflict / supersession.
		if existingQuote != nil && existingQuote.AsOf != nil && compareQuoteAsOf(quoteRow.AsOf, asOfStamp, *existingQuote.AsOf) == 0 {
			existingPrice, priceErr := ParseUnitPrice(strconv.FormatFloat(existingQuote.Price, 'f', -1, 64))
			existingPriceStr := strconv.FormatFloat(existingQuote.Price, 'f', -1, 64)
			if priceErr == nil {
				existingPriceStr = existingPrice.String()
			}
			if existingQuote.Price == quoteRow.Price {
				rec := SourceRecord{
					ID:                 recID,
					SourceID:           sourceID,
					ExternalRecordID:   item.ExternalRecordID,
					Domain:             DataSourceDomainPrices,
					LifecycleState:     SourceRecordStatePosted,
					EffectiveDate:      effectiveDate,
					ObservedAt:         item.ObservedAt,
					ImportedAt:         importedAt,
					SourceDocID:        req.SourceDocID,
					ValuationPolicy:    auth.ValuationPolicy,
					AuthorityRank:      auth.AuthorityRank,
					CanonicalRecordRef: canonRef,
					PayloadDigest:      digest,
					FieldProvenance:    prov,
				}
				eval.overlay.stage(rec)
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeQuote,
					Domain:             DataSourceDomainPrices,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusCorroborated,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}

			existingPosted := eval.overlay.postedQuotesForCanonicalRef(canonRef)
			if len(existingPosted) > 0 {
				best := existingPosted[0]
				if auth.AuthorityRank < best.AuthorityRank {
					if conflictPolicy == IngestConflictPolicyAuthoritativeSupersedes {
						for _, lower := range existingPosted {
							sup := lower
							sup.LifecycleState = SourceRecordStateSuperseded
							sup.ImportedAt = importedAt
							eval.overlay.stage(sup)
						}
						stampCopy := asOfStamp
						eval.quoteSim[symbol] = &storage.Quote{
							Price:  quoteRow.Price,
							AsOf:   &stampCopy,
							Source: sourceID,
						}
						eval.plannedQuotes = append(eval.plannedQuotes, quoteRow)
						rec := SourceRecord{
							ID:                 recID,
							SourceID:           sourceID,
							ExternalRecordID:   item.ExternalRecordID,
							Domain:             DataSourceDomainPrices,
							LifecycleState:     SourceRecordStatePosted,
							EffectiveDate:      effectiveDate,
							ObservedAt:         item.ObservedAt,
							ImportedAt:         importedAt,
							SourceDocID:        req.SourceDocID,
							ValuationPolicy:    auth.ValuationPolicy,
							AuthorityRank:      auth.AuthorityRank,
							CanonicalRecordRef: canonRef,
							PayloadDigest:      digest,
							FieldProvenance:    prov,
						}
						eval.overlay.stage(rec)
						eval.recordOutcome(IngestItemOutcome{
							ItemType:           IngestItemTypeQuote,
							Domain:             DataSourceDomainPrices,
							ExternalRecordID:   item.ExternalRecordID,
							Status:             IngestItemStatusApplied,
							LifecycleState:     SourceRecordStatePosted,
							CanonicalRecordRef: canonRef,
							SourceRecordID:     recID,
							FieldProvenance:    prov,
						})
						continue
					}

					eval.recordOutcome(IngestItemOutcome{
						ItemType:           IngestItemTypeQuote,
						Domain:             DataSourceDomainPrices,
						ExternalRecordID:   item.ExternalRecordID,
						Status:             IngestItemStatusConflict,
						LifecycleState:     SourceRecordStatePosted,
						CanonicalRecordRef: canonRef,
						SourceRecordID:     recID,
						Conflict: &IngestItemConflict{
							Code:                  IngestConflictAuthorityOverrideReq,
							FieldPath:             "/price",
							ExistingSourceID:      best.SourceID,
							ExistingAuthorityRank: best.AuthorityRank,
							ExistingValue:         existingPriceStr,
							ExistingObservedAt:    best.ObservedAt,
							IncomingSourceID:      sourceID,
							IncomingAuthorityRank: auth.AuthorityRank,
							IncomingValue:         canonPrice.String(),
							IncomingObservedAt:    item.ObservedAt,
							ResolutionHint:        "Higher-authority price source disagrees with a lower-authority quote at the same timestamp; retry with conflictPolicy=\"authoritative_supersedes\" to supersede.",
						},
						FieldProvenance: prov,
					})
					continue
				}

				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeQuote,
					Domain:             DataSourceDomainPrices,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictAuthorityConflict,
						FieldPath:             "/price",
						ExistingSourceID:      best.SourceID,
						ExistingAuthorityRank: best.AuthorityRank,
						ExistingValue:         existingPriceStr,
						ExistingObservedAt:    best.ObservedAt,
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         canonPrice.String(),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Lower-authority price source cannot overwrite a higher-authority quote at the same timestamp.",
					},
					FieldProvenance: prov,
				})
				continue
			}

			// Quote existed from legacy SaveQuotes without a SourceRecord.
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeQuote,
				Domain:             DataSourceDomainPrices,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusConflict,
				LifecycleState:     SourceRecordStatePosted,
				CanonicalRecordRef: canonRef,
				SourceRecordID:     recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictAuthorityConflict,
					FieldPath:             "/price",
					ExistingSourceID:      existingQuote.Source,
					ExistingValue:         existingPriceStr,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         canonPrice.String(),
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Incoming quote disagrees with an existing canonical quote at the same timestamp.",
				},
				FieldProvenance: prov,
			})
			continue
		}

		// Fresh newer quote.
		stampCopy := asOfStamp
		eval.quoteSim[symbol] = &storage.Quote{
			Price:  quoteRow.Price,
			AsOf:   &stampCopy,
			Source: sourceID,
		}
		eval.plannedQuotes = append(eval.plannedQuotes, quoteRow)
		rec := SourceRecord{
			ID:                 recID,
			SourceID:           sourceID,
			ExternalRecordID:   item.ExternalRecordID,
			Domain:             DataSourceDomainPrices,
			LifecycleState:     SourceRecordStatePosted,
			EffectiveDate:      effectiveDate,
			ObservedAt:         item.ObservedAt,
			ImportedAt:         importedAt,
			SourceDocID:        req.SourceDocID,
			ValuationPolicy:    auth.ValuationPolicy,
			AuthorityRank:      auth.AuthorityRank,
			CanonicalRecordRef: canonRef,
			PayloadDigest:      digest,
			FieldProvenance:    prov,
		}
		eval.overlay.stage(rec)
		eval.recordOutcome(IngestItemOutcome{
			ItemType:           IngestItemTypeQuote,
			Domain:             DataSourceDomainPrices,
			ExternalRecordID:   item.ExternalRecordID,
			Status:             IngestItemStatusApplied,
			LifecycleState:     SourceRecordStatePosted,
			CanonicalRecordRef: canonRef,
			SourceRecordID:     recID,
			FieldProvenance:    prov,
		})
	}
	return nil
}

func evaluateNormalizedLiabilityBalances(
	ctx context.Context,
	sourceEnv VersionedEnvelope[DataSource],
	req IngestNormalizedBatchRequest,
	importedAt string,
	seenBatchIDs map[sourceDomainExternalKey]struct{},
	budgetPlan budget.Plan,
	eval *ingestBatchEvaluation,
) error {
	sourceID := sourceEnv.Payload.ID
	for i, item := range req.LiabilityBalances {
		if err := ctx.Err(); err != nil {
			return err
		}
		auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainLiabilities, item.TargetRef)
		if err != nil {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), err))
		}
		_, loanID, err := auth.TargetRef.Split()
		if err != nil {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		loan, err := findLenderLoan(budgetPlan, loanID)
		if err != nil {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef",
				fmt.Errorf("lender loan %q does not exist", loanID))))
		}
		if loan.Archived {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef",
				fmt.Errorf("lender loan %q is archived", loanID))))
		}
		if item.EffectiveDate < loan.Date {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), contractjson.At("effectiveDate",
				fmt.Errorf("effectiveDate %s precedes loan opening date %s", item.EffectiveDate, loan.Date))))
		}

		recID, err := FormatSourceRecordID(sourceID, DataSourceDomainLiabilities, item.ExternalRecordID)
		if err != nil {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), err))
		}
		prov := liabilityBalanceFieldProvenance(item, auth, req.SourceDocID)
		canonRef := "lender-loan:" + loanID + "/" + item.EffectiveDate

		dupKey := sourceDomainExternalKey{sourceID: sourceID, domain: DataSourceDomainLiabilities, externalID: item.ExternalRecordID}
		if _, dup := seenBatchIDs[dupKey]; dup {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:         IngestItemTypeLiabilityBalance,
				Domain:           DataSourceDomainLiabilities,
				TargetRef:        auth.TargetRef,
				ExternalRecordID: item.ExternalRecordID,
				Status:           IngestItemStatusConflict,
				SourceRecordID:   recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictDuplicateExternalIDBatch,
					FieldPath:             "/externalRecordId",
					ExistingSourceID:      sourceID,
					ExistingAuthorityRank: auth.AuthorityRank,
					ExistingValue:         item.ExternalRecordID,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.ExternalRecordID,
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Deduplicate externalRecordId values within a single ingest-normalized-batch request.",
				},
				FieldProvenance: prov,
			})
			continue
		}
		seenBatchIDs[dupKey] = struct{}{}

		digest, err := liabilityBalancePayloadDigest(item)
		if err != nil {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), err))
		}

		// Same-source externalRecordId idempotency / mutation guard.
		if existing, exists := eval.overlay.get(recID); exists {
			if existing.LifecycleState == SourceRecordStatePosted && existing.PayloadDigest == digest && existing.TargetRef == auth.TargetRef {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeLiabilityBalance,
					Domain:             DataSourceDomainLiabilities,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusDuplicate,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: existing.CanonicalRecordRef,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}
			fieldPath := "/payload"
			existingVal := existing.PayloadDigest
			incomingVal := digest
			if existing.TargetRef != auth.TargetRef {
				fieldPath = "/targetRef"
				existingVal = string(existing.TargetRef)
				incomingVal = string(auth.TargetRef)
			} else if existing.Amount != nil && existing.Amount.Cents() != item.RemainingBalance.Cents() {
				fieldPath = "/remainingBalance"
				existingVal = existing.Amount.String()
				incomingVal = item.RemainingBalance.String()
			} else if existing.EffectiveDate != item.EffectiveDate {
				fieldPath = "/effectiveDate"
				existingVal = existing.EffectiveDate
				incomingVal = item.EffectiveDate
			}
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeLiabilityBalance,
				Domain:             DataSourceDomainLiabilities,
				TargetRef:          auth.TargetRef,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusConflict,
				LifecycleState:     existing.LifecycleState,
				CanonicalRecordRef: existing.CanonicalRecordRef,
				SourceRecordID:     recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictMutatedPostedRecord,
					FieldPath:             fieldPath,
					ExistingSourceID:      existing.SourceID,
					ExistingAuthorityRank: existing.AuthorityRank,
					ExistingValue:         existingVal,
					ExistingObservedAt:    existing.ObservedAt,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         incomingVal,
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Posted liability balance externalRecordId is immutable; use a new externalRecordId.",
				},
				FieldProvenance: prov,
			})
			continue
		}

		// Validate against canonical LenderLoan principal and escrow register as of effectiveDate.
		_, canonicalRemaining, err := lenderPrincipalAsOf(budgetPlan, loan, item.EffectiveDate)
		if err != nil {
			return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), err))
		}
		if item.RemainingBalance.Cents() != canonicalRemaining.Cents() {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeLiabilityBalance,
				Domain:             DataSourceDomainLiabilities,
				TargetRef:          auth.TargetRef,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusConflict,
				LifecycleState:     SourceRecordStatePosted,
				CanonicalRecordRef: canonRef,
				SourceRecordID:     recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictReconciliationMismatch,
					FieldPath:             "/remainingBalance",
					ExistingValue:         canonicalRemaining.String(),
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.RemainingBalance.String(),
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Reported remainingBalance diverges from the canonical LenderLoan register as of effectiveDate; record missing loan payments or reconcile principal before retrying.",
				},
				FieldProvenance: prov,
			})
			continue
		}

		if item.EscrowBalance != nil {
			escrowRep, err := escrowReport(budgetPlan, loan, item.EffectiveDate)
			if err != nil {
				return contractjson.At("liabilityBalances", contractjson.At(strconv.Itoa(i), err))
			}
			canonicalEscrow := USDFromCents(0)
			if escrowRep != nil {
				canonicalEscrow = escrowRep.Balance
			}
			if item.EscrowBalance.Cents() != canonicalEscrow.Cents() {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeLiabilityBalance,
					Domain:             DataSourceDomainLiabilities,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictReconciliationMismatch,
						FieldPath:             "/escrowBalance",
						ExistingValue:         canonicalEscrow.String(),
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         item.EscrowBalance.String(),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Reported escrowBalance diverges from the canonical LenderLoan escrow register as of effectiveDate; record missing escrow contributions or disbursements before retrying.",
					},
					FieldProvenance: prov,
				})
				continue
			}
		}

		existingPosted := eval.overlay.postedRecordsForTargetDomainDate(DataSourceDomainLiabilities, auth.TargetRef, item.EffectiveDate)
		outcomeStatus := IngestItemStatusApplied
		if len(existingPosted) > 0 {
			outcomeStatus = IngestItemStatusCorroborated
		}

		amt := USDFromCents(item.RemainingBalance.Cents())
		rec := SourceRecord{
			ID:                 recID,
			SourceID:           sourceID,
			ExternalRecordID:   item.ExternalRecordID,
			TargetRef:          auth.TargetRef,
			Domain:             DataSourceDomainLiabilities,
			LifecycleState:     SourceRecordStatePosted,
			EffectiveDate:      item.EffectiveDate,
			ObservedAt:         item.ObservedAt,
			ImportedAt:         importedAt,
			SourceDocID:        req.SourceDocID,
			ValuationPolicy:    auth.ValuationPolicy,
			AuthorityRank:      auth.AuthorityRank,
			Amount:             &amt,
			CanonicalRecordRef: canonRef,
			PayloadDigest:      digest,
			FieldProvenance:    prov,
		}
		eval.overlay.stage(rec)
		eval.recordOutcome(IngestItemOutcome{
			ItemType:           IngestItemTypeLiabilityBalance,
			Domain:             DataSourceDomainLiabilities,
			TargetRef:          auth.TargetRef,
			ExternalRecordID:   item.ExternalRecordID,
			Status:             outcomeStatus,
			LifecycleState:     SourceRecordStatePosted,
			CanonicalRecordRef: canonRef,
			SourceRecordID:     recID,
			FieldProvenance:    prov,
		})
	}
	return nil
}

func evaluateNormalizedPayrollObservations(
	ctx context.Context,
	tx household.Reader,
	sourceEnv VersionedEnvelope[DataSource],
	req IngestNormalizedBatchRequest,
	conflictPolicy IngestConflictPolicy,
	importedAt string,
	seenBatchIDs map[sourceDomainExternalKey]struct{},
	eval *ingestBatchEvaluation,
) error {
	sourceID := sourceEnv.Payload.ID
payrollLoop:
	for i, item := range req.PayrollObservations {
		if err := ctx.Err(); err != nil {
			return err
		}
		auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainPayroll, item.TargetRef)
		if err != nil {
			return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
		}
		_, entityID, err := auth.TargetRef.Split()
		if err != nil {
			return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		if _, _, err := readActiveHouseholdEntity(tx, entityID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef",
					fmt.Errorf("household entity %q does not exist or is archived", entityID))))
			}
			return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
		}
		employer, err := normalizeBoundedSingleLine("employer", item.Employer, 160)
		if err != nil {
			return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
		}

		recID, err := FormatSourceRecordID(sourceID, DataSourceDomainPayroll, item.ExternalRecordID)
		if err != nil {
			return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
		}
		prov := payrollObservationFieldProvenance(item, auth, req.SourceDocID)
		canonRef := "source-record:" + recID

		dupKey := sourceDomainExternalKey{sourceID: sourceID, domain: DataSourceDomainPayroll, externalID: item.ExternalRecordID}
		if _, dup := seenBatchIDs[dupKey]; dup {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:         IngestItemTypePayrollObservation,
				Domain:           DataSourceDomainPayroll,
				TargetRef:        auth.TargetRef,
				ExternalRecordID: item.ExternalRecordID,
				Status:           IngestItemStatusConflict,
				SourceRecordID:   recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictDuplicateExternalIDBatch,
					FieldPath:             "/externalRecordId",
					ExistingSourceID:      sourceID,
					ExistingAuthorityRank: auth.AuthorityRank,
					ExistingValue:         item.ExternalRecordID,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.ExternalRecordID,
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Deduplicate externalRecordId values within a single ingest-normalized-batch request.",
				},
				FieldProvenance: prov,
			})
			continue
		}
		seenBatchIDs[dupKey] = struct{}{}

		digest, err := payrollObservationPayloadDigest(item, employer)
		if err != nil {
			return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
		}

		// Same-source externalRecordId idempotency / mutation guard.
		if existing, exists := eval.overlay.get(recID); exists {
			if existing.LifecycleState == SourceRecordStatePosted && existing.PayloadDigest == digest && existing.TargetRef == auth.TargetRef {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypePayrollObservation,
					Domain:             DataSourceDomainPayroll,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusDuplicate,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: existing.CanonicalRecordRef,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}
			if existing.LifecycleState != SourceRecordStateSuperseded || existing.PayloadDigest != digest || existing.TargetRef != auth.TargetRef {
				fieldPath := "/payload"
				existingVal := existing.PayloadDigest
				incomingVal := digest
				if existing.TargetRef != auth.TargetRef {
					fieldPath = "/targetRef"
					existingVal = string(existing.TargetRef)
					incomingVal = string(auth.TargetRef)
				} else if existing.Amount != nil && existing.Amount.Cents() != item.NetPay.Cents() {
					fieldPath = "/netPay"
					existingVal = existing.Amount.String()
					incomingVal = item.NetPay.String()
				} else if existing.EffectiveDate != item.EffectiveDate {
					fieldPath = "/effectiveDate"
					existingVal = existing.EffectiveDate
					incomingVal = item.EffectiveDate
				}
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypePayrollObservation,
					Domain:             DataSourceDomainPayroll,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     existing.LifecycleState,
					CanonicalRecordRef: existing.CanonicalRecordRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictMutatedPostedRecord,
						FieldPath:             fieldPath,
						ExistingSourceID:      existing.SourceID,
						ExistingAuthorityRank: existing.AuthorityRank,
						ExistingValue:         existingVal,
						ExistingObservedAt:    existing.ObservedAt,
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         incomingVal,
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Posted payroll observation externalRecordId is immutable; use a new externalRecordId or supersede with a higher-authority source.",
					},
					FieldProvenance: prov,
				})
				continue
			}
		}

		// Exact-cent payroll conservation check (Financial Case 4).
		var deductionSum USD
		anyItemized := false
		for _, d := range []*USD{
			item.FederalTaxWithheld,
			item.StateTaxWithheld,
			item.SocialSecurityTax,
			item.MedicareTax,
			item.PreTaxRetirement,
			item.RothRetirement,
			item.HSAContribution,
			item.HealthInsurance,
			item.OtherDeductions,
		} {
			if d == nil {
				continue
			}
			anyItemized = true
			deductionSum, err = addMoney(deductionSum, *d)
			if err != nil {
				return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
			}
		}
		if anyItemized {
			expectedNet, err := moneyDifference(item.GrossPay, deductionSum)
			if err != nil {
				return contractjson.At("payrollObservations", contractjson.At(strconv.Itoa(i), err))
			}
			if expectedNet.Cents() != item.NetPay.Cents() {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypePayrollObservation,
					Domain:             DataSourceDomainPayroll,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictArithmeticContradiction,
						FieldPath:             "/netPay",
						ExistingValue:         expectedNet.String(),
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         item.NetPay.String(),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Exact-cent payroll conservation violated: grossPay minus itemized deductions must equal netPay.",
					},
					FieldProvenance: prov,
				})
				continue
			}
		} else if item.NetPay.Cents() > item.GrossPay.Cents() {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypePayrollObservation,
				Domain:             DataSourceDomainPayroll,
				TargetRef:          auth.TargetRef,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusConflict,
				LifecycleState:     SourceRecordStatePosted,
				CanonicalRecordRef: canonRef,
				SourceRecordID:     recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictArithmeticContradiction,
					FieldPath:             "/netPay",
					ExistingValue:         item.GrossPay.String(),
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.NetPay.String(),
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "netPay cannot exceed grossPay.",
				},
				FieldProvenance: prov,
			})
			continue
		}

		// Multi-source corroboration vs authority conflict across distinct payroll sources on same (entity, date).
		existingPosted := eval.overlay.postedRecordsForTargetDomainDate(DataSourceDomainPayroll, auth.TargetRef, item.EffectiveDate)
		otherSourcePosted := make([]SourceRecord, 0, len(existingPosted))
		for _, r := range existingPosted {
			if r.SourceID != sourceID {
				otherSourcePosted = append(otherSourcePosted, r)
			}
		}

		amt := USDFromCents(item.NetPay.Cents())
		if len(otherSourcePosted) > 0 {
			for _, other := range otherSourcePosted {
				if other.PayloadDigest == digest {
					rec := SourceRecord{
						ID:                 recID,
						SourceID:           sourceID,
						ExternalRecordID:   item.ExternalRecordID,
						TargetRef:          auth.TargetRef,
						Domain:             DataSourceDomainPayroll,
						LifecycleState:     SourceRecordStatePosted,
						EffectiveDate:      item.EffectiveDate,
						ObservedAt:         item.ObservedAt,
						ImportedAt:         importedAt,
						SourceDocID:        req.SourceDocID,
						ValuationPolicy:    auth.ValuationPolicy,
						AuthorityRank:      auth.AuthorityRank,
						Amount:             &amt,
						CanonicalRecordRef: other.CanonicalRecordRef,
						PayloadDigest:      digest,
						FieldProvenance:    prov,
					}
					eval.overlay.stage(rec)
					eval.recordOutcome(IngestItemOutcome{
						ItemType:           IngestItemTypePayrollObservation,
						Domain:             DataSourceDomainPayroll,
						TargetRef:          auth.TargetRef,
						ExternalRecordID:   item.ExternalRecordID,
						Status:             IngestItemStatusCorroborated,
						LifecycleState:     SourceRecordStatePosted,
						CanonicalRecordRef: other.CanonicalRecordRef,
						SourceRecordID:     recID,
						FieldProvenance:    prov,
					})
					continue payrollLoop
				}
			}

			best := otherSourcePosted[0]
			existingVal := best.PayloadDigest
			if best.Amount != nil {
				existingVal = best.Amount.String()
			}
			if auth.AuthorityRank < best.AuthorityRank {
				if conflictPolicy == IngestConflictPolicyAuthoritativeSupersedes {
					for _, lower := range otherSourcePosted {
						sup := lower
						sup.LifecycleState = SourceRecordStateSuperseded
						sup.ImportedAt = importedAt
						eval.overlay.stage(sup)
					}
					rec := SourceRecord{
						ID:                 recID,
						SourceID:           sourceID,
						ExternalRecordID:   item.ExternalRecordID,
						TargetRef:          auth.TargetRef,
						Domain:             DataSourceDomainPayroll,
						LifecycleState:     SourceRecordStatePosted,
						EffectiveDate:      item.EffectiveDate,
						ObservedAt:         item.ObservedAt,
						ImportedAt:         importedAt,
						SourceDocID:        req.SourceDocID,
						ValuationPolicy:    auth.ValuationPolicy,
						AuthorityRank:      auth.AuthorityRank,
						Amount:             &amt,
						CanonicalRecordRef: canonRef,
						PayloadDigest:      digest,
						FieldProvenance:    prov,
					}
					eval.overlay.stage(rec)
					eval.recordOutcome(IngestItemOutcome{
						ItemType:           IngestItemTypePayrollObservation,
						Domain:             DataSourceDomainPayroll,
						TargetRef:          auth.TargetRef,
						ExternalRecordID:   item.ExternalRecordID,
						Status:             IngestItemStatusApplied,
						LifecycleState:     SourceRecordStatePosted,
						CanonicalRecordRef: canonRef,
						SourceRecordID:     recID,
						FieldProvenance:    prov,
					})
					continue
				}

				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypePayrollObservation,
					Domain:             DataSourceDomainPayroll,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictAuthorityOverrideReq,
						FieldPath:             "/netPay",
						ExistingSourceID:      best.SourceID,
						ExistingAuthorityRank: best.AuthorityRank,
						ExistingValue:         existingVal,
						ExistingObservedAt:    best.ObservedAt,
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         item.NetPay.String(),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Higher-authority payroll source disagrees with a lower-authority observation for the same entity and date; retry with conflictPolicy=\"authoritative_supersedes\" to supersede.",
					},
					FieldProvenance: prov,
				})
				continue
			}

			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypePayrollObservation,
				Domain:             DataSourceDomainPayroll,
				TargetRef:          auth.TargetRef,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusConflict,
				LifecycleState:     SourceRecordStatePosted,
				CanonicalRecordRef: canonRef,
				SourceRecordID:     recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictAuthorityConflict,
					FieldPath:             "/netPay",
					ExistingSourceID:      best.SourceID,
					ExistingAuthorityRank: best.AuthorityRank,
					ExistingValue:         existingVal,
					ExistingObservedAt:    best.ObservedAt,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.NetPay.String(),
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Lower-authority payroll source cannot overwrite an authoritative payroll observation for the same entity and date.",
				},
				FieldProvenance: prov,
			})
			continue
		}

		rec := SourceRecord{
			ID:                 recID,
			SourceID:           sourceID,
			ExternalRecordID:   item.ExternalRecordID,
			TargetRef:          auth.TargetRef,
			Domain:             DataSourceDomainPayroll,
			LifecycleState:     SourceRecordStatePosted,
			EffectiveDate:      item.EffectiveDate,
			ObservedAt:         item.ObservedAt,
			ImportedAt:         importedAt,
			SourceDocID:        req.SourceDocID,
			ValuationPolicy:    auth.ValuationPolicy,
			AuthorityRank:      auth.AuthorityRank,
			Amount:             &amt,
			CanonicalRecordRef: canonRef,
			PayloadDigest:      digest,
			FieldProvenance:    prov,
		}
		eval.overlay.stage(rec)
		eval.recordOutcome(IngestItemOutcome{
			ItemType:           IngestItemTypePayrollObservation,
			Domain:             DataSourceDomainPayroll,
			TargetRef:          auth.TargetRef,
			ExternalRecordID:   item.ExternalRecordID,
			Status:             IngestItemStatusApplied,
			LifecycleState:     SourceRecordStatePosted,
			CanonicalRecordRef: canonRef,
			SourceRecordID:     recID,
			FieldProvenance:    prov,
		})
	}
	return nil
}

// validateIngestCoverageUpdateTx validates an optional atomic coverageUpdate
// inside either read-only dryRun or write evaluation so invalid coverage
// updates fail closed identically in both modes without writing bytes.
func validateIngestCoverageUpdateTx(ctx context.Context, tx household.Reader, now time.Time, req IngestNormalizedBatchRequest) error {
	if req.CoverageUpdate == nil {
		return nil
	}
	if _, err := prepareSyncCoverageTx(ctx, tx, now, *req.CoverageUpdate); err != nil {
		return contractjson.At("coverageUpdate", err)
	}
	return nil
}
