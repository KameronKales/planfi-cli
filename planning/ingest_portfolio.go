package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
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
			l.WashSaleBasisAdjustment = cloneUSD(h.Lot.WashSaleBasisAdjustment)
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
