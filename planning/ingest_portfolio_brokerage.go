package planning

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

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

			if prior := brokeragePositionBaseline(acctState.history, acctState.current.Revision); prior != nil {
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
