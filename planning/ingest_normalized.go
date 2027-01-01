package planning

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

const (
	// Canonical IngestItemOutcome.ItemType tokens for all 8 normalized intake
	// item categories.
	IngestItemTypeBankTransaction    = "bank_transaction"
	IngestItemTypeBankBalance        = "bank_balance"
	IngestItemTypeCardStatement      = "card_statement"
	IngestItemTypeBrokerageActivity  = "brokerage_activity"
	IngestItemTypeAccountValuation   = "account_valuation"
	IngestItemTypeQuote              = "quote"
	IngestItemTypeLiabilityBalance   = "liability_balance"
	IngestItemTypePayrollObservation = "payroll_observation"
)

// errIngestBatchRollback is an internal sentinel returned from h.db.Update when
// any batch item produces a conflict, forcing the storage transaction to roll
// back atomically while returning the structured IngestNormalizedBatchResult.
var errIngestBatchRollback = errors.New("ingest normalized batch rollback due to item conflicts")

// normalizedBankPostingKey computes the deterministic Budget bank posting key
// "norm/" + sha256(sourceId + "\x00" + dest + "\x00" + externalRecordId).
func normalizedBankPostingKey(sourceID, dest, externalRecordID string) string {
	sum := sha256.Sum256([]byte(sourceID + "\x00" + dest + "\x00" + externalRecordID))
	return fmt.Sprintf("norm/%x", sum)
}

type destDateKey struct {
	dest string
	date string
}

type plannedCardStatementWrite struct {
	cardID       string
	paymentMonth string
	amountCents  int64
}

type ingestBatchEvaluation struct {
	result                  IngestNormalizedBatchResult
	overlay                 *sourceRecordOverlay
	bankPostings            []budget.BankPosting
	deletedBankBalances     []budget.BankLedgerBalance
	savedBankBalances       []budget.BankLedgerBalance
	savedCardStatements     []plannedCardStatementWrite
	initialCardEntryRevs    map[string]string
	plannedAccountWrites    []plannedInvestmentAccountWrite
	plannedOtherAssetWrites []SaveOtherAssetRequest
	plannedQuotes           []quotes.Quote
	acctSim                 map[string]*ingestAccountSimState
	otherSim                map[string]*ingestOtherAssetSimState
	quoteSim                map[string]*storage.Quote
}

// IngestNormalizedBatch validates, dry-runs, or atomically ingests a provider-
// independent normalized batch from a registered active DataSource.
//
// Pre-transaction validation enforces the 2,000-item batch cap, strict field
// contracts, and ValidateNoCredentialMaterial scanning across all fields.
//
// When req.DryRun is true, evaluation runs strictly inside a read-only
// h.db.View transaction, writing zero bytes and returning applied=false and
// appliedCount=0.
//
// When req.DryRun is false, evaluation and writes run inside one atomic
// h.db.Update transaction: if any item conflicts or fails validation, the
// entire transaction rolls back atomically with zero canonical or SourceRecord
// mutations.
func (h *Household) IngestNormalizedBatch(ctx context.Context, req IngestNormalizedBatchRequest) (IngestNormalizedBatchResult, error) {
	if err := req.Validate(); err != nil {
		return IngestNormalizedBatchResult{}, err
	}

	if req.DryRun {
		now := normalizeTxNow(time.Now().UTC())
		var res IngestNormalizedBatchResult
		err := h.db.View(ctx, func(tx household.Reader) error {
			eval, evalErr := evaluateIngestNormalizedBatchTx(ctx, tx, now, req)
			if evalErr != nil {
				return evalErr
			}
			res = eval.result
			res.DryRun = true
			res.Applied = false
			res.AppliedCount = 0
			return nil
		})
		if err != nil {
			return IngestNormalizedBatchResult{}, err
		}
		return res, nil
	}

	usingStandingAuth, evalNow, err := prepareStandingAuthOp(h, req.StandingAuth)
	if err != nil {
		return IngestNormalizedBatchResult{}, err
	}

	var res IngestNormalizedBatchResult
	err = h.db.Update(ctx, func(tx household.Writer) error {
		var (
			now       time.Time
			clock     resolvedStandingAuthClock
			preDigest string
		)
		if usingStandingAuth {
			clock, err = resolveStandingAuthClockTx(tx, evalNow)
			if err != nil {
				return err
			}
			now = normalizeTxNow(clock.EvalNow)
			preState, stateErr := stateSummaryTx(tx)
			if stateErr != nil {
				return stateErr
			}
			preDigest = preState.Digest
			// Level 1 evidence-minting sub-guard: under standing authorization,
			// coverageUpdate != nil is strictly prohibited (even if coverage-only
			// or combined with valid/conflicting postings) with zero writes.
			if req.CoverageUpdate != nil {
				_, saErr := evaluateStandingAuthForOpTx(tx, h.standingAuthScope, &clock, standingAuthOpEvalParams{
					StandingAuth:              req.StandingAuth,
					OperationClass:            StandingAuthClassStatementIngestion,
					OperationName:             "ingest-normalized-batch",
					ProhibitedSubGuardCode:    StandingAuthReasonProhibitedEvidenceMinting,
					PreMutationSnapshotDigest: preDigest,
				})
				if saErr != nil {
					return saErr
				}
				return newStandingAuthDeniedError(StandingAuthReasonProhibitedEvidenceMinting)
			}
			if req.StandingAuth.ActorID != h.standingAuthScope.ActorID {
				return newStandingAuthDeniedError(StandingAuthReasonActorIdentityMismatch)
			}
		} else {
			now = normalizeTxNow(time.Now().UTC())
		}

		eval, evalErr := evaluateIngestNormalizedBatchTx(ctx, tx, now, req)
		if evalErr != nil {
			return evalErr
		}
		if !eval.result.Ready {
			res = eval.result
			res.DryRun = false
			res.Applied = false
			res.AppliedCount = 0
			res.PendingCount = 0
			res.PromotedCount = 0
			res.ExpiredCount = 0
			res.Coverage = nil
			return errIngestBatchRollback
		}

		var (
			maxEffectiveDate string
			bsAsOf           string
			preBS            MonthlyCloseBalanceSheet
			quoteDelta       Balance
			hasQuoteDelta    bool
		)
		if usingStandingAuth {
			maxEffectiveDate = req.EffectiveAt
			for _, rec := range eval.overlay.staged {
				maxEffectiveDate = maxISOString(maxEffectiveDate, rec.EffectiveDate)
			}
			for _, q := range eval.plannedQuotes {
				maxEffectiveDate = maxISOString(maxEffectiveDate, q.AsOf.UTC().Format(time.DateOnly))
			}
			bsAsOf = maxISOString(clock.AuthEvalDate, maxEffectiveDate)
			preBS, err = householdBalanceSheetAsOfTx(ctx, tx, bsAsOf, nil)
			if err != nil {
				return err
			}
			if len(eval.plannedQuotes) > 0 {
				// Keep the final planned quote per symbol because applyIngestNormalizedBatchTx
				// overwrites each symbol's dated quote sequentially.
				quoteIdxBySym := make(map[string]int, len(eval.plannedQuotes))
				quoteObs := make([]QuoteObservation, 0, len(eval.plannedQuotes))
				for _, q := range eval.plannedQuotes {
					price, pErr := ParseUnitPrice(strconv.FormatFloat(q.Price, 'f', -1, 64))
					if pErr != nil {
						quoteDelta = Balance{}
						hasQuoteDelta = true
						quoteObs = nil
						break
					}
					obs := QuoteObservation{
						Symbol: q.Symbol,
						Price:  price,
						AsOf:   q.AsOf.UTC(),
						Source: q.Source,
					}
					if idx, exists := quoteIdxBySym[q.Symbol]; exists {
						quoteObs[idx] = obs
					} else {
						quoteIdxBySym[q.Symbol] = len(quoteObs)
						quoteObs = append(quoteObs, obs)
					}
				}
				if len(quoteObs) > 0 {
					quoteDelta, err = computeQuoteUpdateMaterialityTx(tx, quoteObs)
					if err != nil {
						return err
					}
					hasQuoteDelta = true
				}
			}
		}

		if applyErr := applyIngestNormalizedBatchTx(ctx, tx, now, req, eval); applyErr != nil {
			return applyErr
		}

		if usingStandingAuth {
			postBS, bsErr := householdBalanceSheetAsOfTx(ctx, tx, bsAsOf, nil)
			if bsErr != nil {
				return bsErr
			}
			bsDelta := computeGrossBalanceSheetDelta(preBS, postBS)
			payloadImpact := computeIngestBatchPayloadImpact(req, eval, quoteDelta, hasQuoteDelta)
			impact := maxStandingAuthImpact(bsDelta, payloadImpact)

			domainSet := make(map[string]struct{})
			var domains []string
			var acctRefs []SourceTargetRef
			var appliedAcctRefs []SourceTargetRef
			targetSet := make(map[string]struct{})
			var targets []string
			targetSet["source:"+req.SourceID] = struct{}{}
			targets = append(targets, "source:"+req.SourceID)
			for _, item := range eval.result.Items {
				if item.Domain != "" {
					d := string(item.Domain)
					if _, ok := domainSet[d]; !ok {
						domainSet[d] = struct{}{}
						domains = append(domains, d)
					}
				}
				if !item.TargetRef.IsEmpty() {
					acctRefs = append(acctRefs, item.TargetRef)
					if item.Status == IngestItemStatusApplied || item.Status == IngestItemStatusPromoted {
						appliedAcctRefs = append(appliedAcctRefs, item.TargetRef)
					}
					t := string(item.TargetRef)
					if _, ok := targetSet[t]; !ok {
						targetSet[t] = struct{}{}
						targets = append(targets, t)
					}
				}
			}
			if len(eval.plannedQuotes) > 0 {
				syms := make([]string, 0, len(eval.plannedQuotes))
				for _, q := range eval.plannedQuotes {
					syms = append(syms, q.Symbol)
					t := "quote:" + q.Symbol
					if _, ok := targetSet[t]; !ok {
						targetSet[t] = struct{}{}
						targets = append(targets, t)
					}
				}
				heldRefs, heldErr := nonArchivedAccountsHoldingSymbolsTx(tx, syms)
				if heldErr != nil {
					return heldErr
				}
				acctRefs = append(acctRefs, heldRefs...)
			}
			acctRefs = uniqueSortedSourceTargetRefs(acctRefs)
			appliedAcctRefs = uniqueSortedSourceTargetRefs(appliedAcctRefs)
			if len(appliedAcctRefs) > 0 && affectedAccountsHaveUnknownBalance(preBS, postBS, appliedAcctRefs) {
				impact = Balance{}
			}
			domains = sortUniqueStrings(domains)
			if len(domains) == 0 {
				domains = []string{"sources"}
			}
			idemKey := req.StandingAuth.IdempotencyKey
			if idemKey == "" {
				idemParts := make([]string, 0, len(eval.result.Items)+1)
				idemParts = append(idemParts, req.SourceID)
				for _, item := range eval.result.Items {
					idemParts = append(idemParts, item.ItemType+":"+item.ExternalRecordID+":"+item.Status)
				}
				idemKey = standingAuthDefaultIdemKey("ingest-normalized-batch", preDigest, idemParts...)
			}
			evalRes, evalErr := evaluateStandingAuthForOpTx(tx, h.standingAuthScope, &clock, standingAuthOpEvalParams{
				StandingAuth:              req.StandingAuth,
				OperationClass:            StandingAuthClassStatementIngestion,
				OperationName:             "ingest-normalized-batch",
				DomainAsOf:                maxEffectiveDate,
				Domains:                   domains,
				Accounts:                  acctRefs,
				Impact:                    &impact,
				SourceDocID:               req.SourceDocID,
				IdempotencyKey:            idemKey,
				PreMutationSnapshotDigest: preDigest,
			})
			if evalErr != nil {
				return evalErr
			}
			impactVal, _ := evalRes.SingleOpImpact.Value()
			if _, useErr := recordStandingAuthUsageIdempotentTx(
				tx,
				clock,
				evalRes,
				h.standingAuthScope.ActorID,
				StandingAuthClassStatementIngestion,
				"ingest-normalized-batch",
				idemKey,
				impactVal,
				targets,
				req.ActorEntityID,
				req.SourceDocID,
				req.ProposalID,
			); useErr != nil {
				return useErr
			}
		}

		res = eval.result
		res.DryRun = false
		res.Applied = true
		return nil
	})
	if errors.Is(err, errIngestBatchRollback) {
		return res, nil
	}
	if err != nil {
		return IngestNormalizedBatchResult{}, err
	}
	return res, nil
}

func computeIngestBatchPayloadImpact(
	req IngestNormalizedBatchRequest,
	eval *ingestBatchEvaluation,
	quoteDelta Balance,
	hasQuoteDelta bool,
) Balance {
	var acc absCentsAccumulator
	for _, p := range eval.bankPostings {
		acc.addCents(p.Cents)
	}
	for _, stmt := range eval.savedCardStatements {
		acc.addCents(stmt.amountCents)
	}

	appliedBrokerage := make(map[string]struct{})
	appliedPayroll := make(map[string]struct{})
	for _, item := range eval.result.Items {
		if item.Status != IngestItemStatusApplied && item.Status != IngestItemStatusPromoted {
			continue
		}
		switch item.ItemType {
		case IngestItemTypeBrokerageActivity:
			appliedBrokerage[item.ExternalRecordID] = struct{}{}
		case IngestItemTypePayrollObservation:
			appliedPayroll[item.ExternalRecordID] = struct{}{}
		}
	}
	if len(appliedBrokerage) > 0 {
		for _, act := range req.BrokerageActivities {
			if _, ok := appliedBrokerage[act.ExternalRecordID]; !ok {
				continue
			}
			switch {
			case act.Amount != nil:
				acc.addCents(act.Amount.Cents())
			case act.Shares != nil && act.Price != nil:
				gross, err := shareValue(*act.Shares, *act.Price)
				if err != nil {
					acc.unknown = true
				} else {
					acc.addCents(gross.Cents())
				}
			}
			if act.Commission != nil {
				acc.addCents(act.Commission.Cents())
			}
		}
	}
	if len(appliedPayroll) > 0 {
		for _, pay := range req.PayrollObservations {
			if _, ok := appliedPayroll[pay.ExternalRecordID]; !ok {
				continue
			}
			acc.addCents(pay.GrossPay.Cents())
		}
	}
	if hasQuoteDelta {
		acc.addBalance(quoteDelta)
	}
	return acc.balance()
}

func evaluateIngestNormalizedBatchTx(ctx context.Context, tx household.Reader, now time.Time, req IngestNormalizedBatchRequest) (*ingestBatchEvaluation, error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	_, sourceEnv, err := loadActiveDataSourceTx(tx, req.SourceID)
	if err != nil {
		return nil, err
	}
	if err := validateDataSourceProvenanceRefsTx(tx, req.ActorEntityID, req.SourceDocID); err != nil {
		return nil, err
	}

	conflictPolicy := req.ConflictPolicy
	if conflictPolicy == "" {
		conflictPolicy = IngestConflictPolicyFailClosed
	}
	importedAt := req.ImportedAt
	if importedAt == "" {
		importedAt = now.Format(time.RFC3339Nano)
	}

	overlay, err := newSourceRecordOverlayTx(tx)
	if err != nil {
		return nil, err
	}

	budgetPlan, err := budget.Records(ctx, tx)
	if err != nil {
		return nil, err
	}

	eval := &ingestBatchEvaluation{
		result: IngestNormalizedBatchResult{
			SourceID:   req.SourceID,
			DryRun:     req.DryRun,
			Ready:      true,
			Applied:    false,
			TotalItems: req.ItemCount(),
			Items:      make([]IngestItemOutcome, 0, req.ItemCount()),
		},
		overlay:              overlay,
		initialCardEntryRevs: make(map[string]string),
		acctSim:              make(map[string]*ingestAccountSimState),
		otherSim:             make(map[string]*ingestOtherAssetSimState),
		quoteSim:             make(map[string]*storage.Quote),
	}

	seenBatchIDs := make(map[sourceDomainExternalKey]struct{}, req.ItemCount())

	bankAccountKinds := make(map[string]bool)
	for _, p := range budgetPlan.BankPostings {
		bankAccountKinds[p.Destination] = p.CreditCard
	}
	bankBalancesByDestDate := make(map[destDateKey][]int64)
	for _, b := range budgetPlan.BankLedgerBalances {
		k := destDateKey{dest: b.Destination, date: b.Date}
		bankBalancesByDestDate[k] = append(bankBalancesByDestDate[k], b.Cents)
	}
	cardsByID := make(map[string]budget.SavedCard, len(budgetPlan.Cards))
	for _, c := range budgetPlan.Cards {
		cardsByID[c.ID] = c
	}
	cardEntriesByID := make(map[string]budget.SavedEntry)
	for _, e := range budgetPlan.Entries {
		if strings.HasPrefix(e.ID, "@statement/") {
			cardEntriesByID[e.ID] = e
			eval.initialCardEntryRevs[e.ID] = e.Revision
		}
	}

	if err := evaluateNormalizedBankTransactions(ctx, tx, sourceEnv, req, importedAt, seenBatchIDs, bankAccountKinds, eval); err != nil {
		return nil, err
	}
	if err := evaluateNormalizedBankBalances(ctx, tx, sourceEnv, req, conflictPolicy, importedAt, seenBatchIDs, bankBalancesByDestDate, eval); err != nil {
		return nil, err
	}
	if err := evaluateNormalizedCardStatements(ctx, sourceEnv, req, conflictPolicy, importedAt, seenBatchIDs, budgetPlan, cardsByID, cardEntriesByID, eval); err != nil {
		return nil, err
	}
	if err := evaluateNormalizedBrokerageActivities(ctx, tx, sourceEnv, req, importedAt, seenBatchIDs, eval); err != nil {
		return nil, err
	}
	if err := evaluateNormalizedAccountValuations(ctx, tx, sourceEnv, req, conflictPolicy, importedAt, seenBatchIDs, eval); err != nil {
		return nil, err
	}
	if err := evaluateNormalizedQuotes(ctx, tx, sourceEnv, req, conflictPolicy, importedAt, seenBatchIDs, eval); err != nil {
		return nil, err
	}
	if err := evaluateNormalizedLiabilityBalances(ctx, sourceEnv, req, importedAt, seenBatchIDs, budgetPlan, eval); err != nil {
		return nil, err
	}
	if err := evaluateNormalizedPayrollObservations(ctx, tx, sourceEnv, req, conflictPolicy, importedAt, seenBatchIDs, eval); err != nil {
		return nil, err
	}
	if err := validateIngestCoverageUpdateTx(ctx, tx, now, req); err != nil {
		return nil, err
	}

	return eval, nil
}

func (e *ingestBatchEvaluation) recordOutcome(outcome IngestItemOutcome) {
	e.result.Items = append(e.result.Items, outcome)
	switch outcome.Status {
	case IngestItemStatusApplied:
		e.result.AppliedCount++
	case IngestItemStatusPendingRecorded:
		e.result.PendingCount++
	case IngestItemStatusPromoted:
		e.result.PromotedCount++
	case IngestItemStatusExpired:
		e.result.ExpiredCount++
	case IngestItemStatusDuplicate:
		e.result.DuplicateCount++
	case IngestItemStatusCorroborated:
		e.result.CorroboratedCount++
	case IngestItemStatusIgnoredStalePending, IngestItemStatusIgnoredStaleObservation:
		e.result.IgnoredStaleCount++
	case IngestItemStatusConflict:
		e.result.ConflictCount++
		e.result.Ready = false
		if outcome.Conflict != nil {
			e.result.Conflicts = append(e.result.Conflicts, *outcome.Conflict)
		}
	case IngestItemStatusInvalid:
		e.result.Ready = false
	}
}

func evaluateNormalizedBankTransactions(
	ctx context.Context,
	tx household.Reader,
	sourceEnv VersionedEnvelope[DataSource],
	req IngestNormalizedBatchRequest,
	importedAt string,
	seenBatchIDs map[sourceDomainExternalKey]struct{},
	bankAccountKinds map[string]bool,
	eval *ingestBatchEvaluation,
) error {
	sourceID := sourceEnv.Payload.ID
	for i, item := range req.BankTransactions {
		if err := ctx.Err(); err != nil {
			return err
		}
		auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainTransactions, item.TargetRef)
		if err != nil {
			return contractjson.At("bankTransactions", contractjson.At(strconv.Itoa(i), err))
		}
		_, dest, err := auth.TargetRef.Split()
		if err != nil {
			return contractjson.At("bankTransactions", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		if err := checkNativeDestination(tx, dest); err != nil {
			return contractjson.At("bankTransactions", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		wantCreditCard := auth.Binding != nil && auth.Binding.BankAccountKind == BankAccountKindCreditCard
		if existingCreditCard, knownKind := bankAccountKinds[dest]; knownKind && existingCreditCard != wantCreditCard {
			return contractjson.At("bankTransactions", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef",
				fmt.Errorf("bank destination %q account kind conflicts with existing postings on this register", dest))))
		}

		recID, err := FormatSourceRecordID(sourceID, DataSourceDomainTransactions, item.ExternalRecordID)
		if err != nil {
			return contractjson.At("bankTransactions", contractjson.At(strconv.Itoa(i), err))
		}
		prov := bankTransactionFieldProvenance(item, auth, req.SourceDocID)

		dupKey := sourceDomainExternalKey{sourceID: sourceID, domain: DataSourceDomainTransactions, externalID: item.ExternalRecordID}
		if _, dup := seenBatchIDs[dupKey]; dup {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:         IngestItemTypeBankTransaction,
				Domain:           DataSourceDomainTransactions,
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

		digest, err := bankTransactionPayloadDigest(item)
		if err != nil {
			return contractjson.At("bankTransactions", contractjson.At(strconv.Itoa(i), err))
		}
		payee, err := normalizeBoundedSingleLine("payee", item.Payee, 200)
		if err != nil {
			return contractjson.At("bankTransactions", contractjson.At(strconv.Itoa(i), err))
		}
		postingKey := normalizedBankPostingKey(sourceID, dest, item.ExternalRecordID)
		postedRef := "bank-posting:" + postingKey
		amt := item.Amount

		decision, err := evaluatePendingPostedTransition(eval.overlay, pendingPostedInput{
			SourceID:                  sourceID,
			Domain:                    DataSourceDomainTransactions,
			TargetRef:                 auth.TargetRef,
			ExternalRecordID:          item.ExternalRecordID,
			IncomingStatus:            item.Status,
			ReplacesPendingExternalID: item.ReplacesPendingExternalID,
			EffectiveDate:             item.EffectiveDate,
			AuthorizedDate:            item.AuthorizedDate,
			ObservedAt:                item.ObservedAt,
			ImportedAt:                importedAt,
			SourceDocID:               req.SourceDocID,
			ValuationPolicy:           auth.ValuationPolicy,
			AuthorityRank:             auth.AuthorityRank,
			Amount:                    &amt,
			PostedCanonicalRef:        postedRef,
			PayloadDigest:             digest,
			FieldProvenance:           prov,
		})
		if err != nil {
			return contractjson.At("bankTransactions", contractjson.At(strconv.Itoa(i), err))
		}

		if decision.ShouldSettle {
			bankID := sourceID
			externalAccountID := dest
			if auth.Binding != nil {
				if auth.Binding.BankID != "" {
					bankID = auth.Binding.BankID
				}
				if auth.Binding.ExternalAccountID != "" {
					externalAccountID = auth.Binding.ExternalAccountID
				}
			}
			bankKind := item.BankKind
			if bankKind == "" {
				if item.Amount.Cents() < 0 {
					bankKind = "DEBIT"
				} else {
					bankKind = "CREDIT"
				}
			}
			eval.bankPostings = append(eval.bankPostings, budget.BankPosting{
				CreditCard:       wantCreditCard,
				Bank:             bankID,
				Account:          externalAccountID,
				Destination:      dest,
				FITID:            item.ExternalRecordID,
				Date:             item.EffectiveDate,
				Name:             payee,
				Key:              postingKey,
				Cents:            item.Amount.Cents(),
				BankKind:         bankKind,
				SourceID:         sourceID,
				ExternalRecordID: item.ExternalRecordID,
				ObservedAt:       item.ObservedAt,
				ImportedAt:       importedAt,
				SourceDocID:      req.SourceDocID,
			})
			bankAccountKinds[dest] = wantCreditCard
		}

		eval.recordOutcome(IngestItemOutcome{
			ItemType:           IngestItemTypeBankTransaction,
			Domain:             DataSourceDomainTransactions,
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

func evaluateNormalizedBankBalances(
	ctx context.Context,
	tx household.Reader,
	sourceEnv VersionedEnvelope[DataSource],
	req IngestNormalizedBatchRequest,
	conflictPolicy IngestConflictPolicy,
	importedAt string,
	seenBatchIDs map[sourceDomainExternalKey]struct{},
	bankBalancesByDestDate map[destDateKey][]int64,
	eval *ingestBatchEvaluation,
) error {
	sourceID := sourceEnv.Payload.ID
	for i, item := range req.BankBalances {
		if err := ctx.Err(); err != nil {
			return err
		}
		auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainBalances, item.TargetRef)
		if err != nil {
			return contractjson.At("bankBalances", contractjson.At(strconv.Itoa(i), err))
		}
		_, dest, err := auth.TargetRef.Split()
		if err != nil {
			return contractjson.At("bankBalances", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		if err := checkNativeDestination(tx, dest); err != nil {
			return contractjson.At("bankBalances", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}

		recID, err := FormatSourceRecordID(sourceID, DataSourceDomainBalances, item.ExternalRecordID)
		if err != nil {
			return contractjson.At("bankBalances", contractjson.At(strconv.Itoa(i), err))
		}
		prov := bankBalanceFieldProvenance(item, auth, req.SourceDocID)
		canonRef := "bank-balance:" + dest + "/" + item.EffectiveDate

		dupKey := sourceDomainExternalKey{sourceID: sourceID, domain: DataSourceDomainBalances, externalID: item.ExternalRecordID}
		if _, dup := seenBatchIDs[dupKey]; dup {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:         IngestItemTypeBankBalance,
				Domain:           DataSourceDomainBalances,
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

		digest, err := bankBalancePayloadDigest(item)
		if err != nil {
			return contractjson.At("bankBalances", contractjson.At(strconv.Itoa(i), err))
		}

		// Same-source externalRecordId idempotency / mutation guard.
		if existing, exists := eval.overlay.get(recID); exists {
			if existing.LifecycleState == SourceRecordStatePosted && existing.PayloadDigest == digest && existing.TargetRef == auth.TargetRef {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeBankBalance,
					Domain:             DataSourceDomainBalances,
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
				existingVal := existing.PayloadDigest
				fieldPath := "/payload"
				if existing.TargetRef != auth.TargetRef {
					fieldPath = "/targetRef"
					existingVal = string(existing.TargetRef)
				} else if existing.Amount != nil && existing.Amount.Cents() != item.Balance.Cents() {
					fieldPath = "/balance"
					existingVal = existing.Amount.String()
				} else if existing.EffectiveDate != item.EffectiveDate {
					fieldPath = "/effectiveDate"
					existingVal = existing.EffectiveDate
				}
				incomingVal := item.Balance.String()
				if fieldPath == "/targetRef" {
					incomingVal = string(auth.TargetRef)
				} else if fieldPath == "/effectiveDate" {
					incomingVal = item.EffectiveDate
				} else if fieldPath == "/payload" {
					incomingVal = digest
				}
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeBankBalance,
					Domain:             DataSourceDomainBalances,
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
						ResolutionHint:        "Posted bank balance externalRecordId is immutable; use a new externalRecordId or supersede with a higher-authority source.",
					},
					FieldProvenance: prov,
				})
				continue
			}
		}

		ddKey := destDateKey{dest: dest, date: item.EffectiveDate}
		existingPosted := eval.overlay.postedRecordsForTargetDomainDate(DataSourceDomainBalances, auth.TargetRef, item.EffectiveDate)
		existingLedgerCents := bankBalancesByDestDate[ddKey]
		amt := item.Balance

		if len(existingPosted) > 0 {
			best := existingPosted[0]
			if best.Amount != nil && best.Amount.Cents() == item.Balance.Cents() {
				rec := SourceRecord{
					ID:                 recID,
					SourceID:           sourceID,
					ExternalRecordID:   item.ExternalRecordID,
					TargetRef:          auth.TargetRef,
					Domain:             DataSourceDomainBalances,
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
				eval.savedBankBalances = append(eval.savedBankBalances, budget.BankLedgerBalance{
					Destination: dest,
					Date:        item.EffectiveDate,
					Cents:       item.Balance.Cents(),
				})
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeBankBalance,
					Domain:             DataSourceDomainBalances,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusCorroborated,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}

			existingVal := ""
			if best.Amount != nil {
				existingVal = best.Amount.String()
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
					for _, oldCents := range existingLedgerCents {
						if oldCents != item.Balance.Cents() {
							eval.deletedBankBalances = append(eval.deletedBankBalances, budget.BankLedgerBalance{
								Destination: dest,
								Date:        item.EffectiveDate,
								Cents:       oldCents,
							})
						}
					}
					bankBalancesByDestDate[ddKey] = []int64{item.Balance.Cents()}
					rec := SourceRecord{
						ID:                 recID,
						SourceID:           sourceID,
						ExternalRecordID:   item.ExternalRecordID,
						TargetRef:          auth.TargetRef,
						Domain:             DataSourceDomainBalances,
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
					eval.savedBankBalances = append(eval.savedBankBalances, budget.BankLedgerBalance{
						Destination: dest,
						Date:        item.EffectiveDate,
						Cents:       item.Balance.Cents(),
					})
					eval.recordOutcome(IngestItemOutcome{
						ItemType:           IngestItemTypeBankBalance,
						Domain:             DataSourceDomainBalances,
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
					ItemType:           IngestItemTypeBankBalance,
					Domain:             DataSourceDomainBalances,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictAuthorityOverrideReq,
						FieldPath:             "/balance",
						ExistingSourceID:      best.SourceID,
						ExistingAuthorityRank: best.AuthorityRank,
						ExistingValue:         existingVal,
						ExistingObservedAt:    best.ObservedAt,
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         item.Balance.String(),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Higher-authority source disagrees with a persisted lower-authority balance; retry with conflictPolicy=\"authoritative_supersedes\" to supersede.",
					},
					FieldProvenance: prov,
				})
				continue
			}

			// Lower authority or same source disagreeing on the same date.
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeBankBalance,
				Domain:             DataSourceDomainBalances,
				TargetRef:          auth.TargetRef,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusConflict,
				LifecycleState:     SourceRecordStatePosted,
				CanonicalRecordRef: canonRef,
				SourceRecordID:     recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictAuthorityConflict,
					FieldPath:             "/balance",
					ExistingSourceID:      best.SourceID,
					ExistingAuthorityRank: best.AuthorityRank,
					ExistingValue:         existingVal,
					ExistingObservedAt:    best.ObservedAt,
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.Balance.String(),
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Lower-authority source cannot overwrite an existing authoritative bank balance; reconcile the authoritative source first.",
				},
				FieldProvenance: prov,
			})
			continue
		}

		// No SourceRecord yet on (dest, date), check legacy OFX/CSV BankLedgerBalances.
		if len(existingLedgerCents) > 0 {
			allMatch := true
			firstMismatch := existingLedgerCents[0]
			for _, c := range existingLedgerCents {
				if c != item.Balance.Cents() {
					allMatch = false
					firstMismatch = c
					break
				}
			}
			if allMatch {
				rec := SourceRecord{
					ID:                 recID,
					SourceID:           sourceID,
					ExternalRecordID:   item.ExternalRecordID,
					TargetRef:          auth.TargetRef,
					Domain:             DataSourceDomainBalances,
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
					ItemType:           IngestItemTypeBankBalance,
					Domain:             DataSourceDomainBalances,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusCorroborated,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}

			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeBankBalance,
				Domain:             DataSourceDomainBalances,
				TargetRef:          auth.TargetRef,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusConflict,
				LifecycleState:     SourceRecordStatePosted,
				CanonicalRecordRef: canonRef,
				SourceRecordID:     recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictAuthorityConflict,
					FieldPath:             "/balance",
					ExistingValue:         USDFromCents(firstMismatch).String(),
					IncomingSourceID:      sourceID,
					IncomingAuthorityRank: auth.AuthorityRank,
					IncomingValue:         item.Balance.String(),
					IncomingObservedAt:    item.ObservedAt,
					ResolutionHint:        "Incoming bank balance disagrees with an existing statement ledger balance on this date.",
				},
				FieldProvenance: prov,
			})
			continue
		}

		// Fresh dated bank balance observation.
		rec := SourceRecord{
			ID:                 recID,
			SourceID:           sourceID,
			ExternalRecordID:   item.ExternalRecordID,
			TargetRef:          auth.TargetRef,
			Domain:             DataSourceDomainBalances,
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
		eval.savedBankBalances = append(eval.savedBankBalances, budget.BankLedgerBalance{
			Destination: dest,
			Date:        item.EffectiveDate,
			Cents:       item.Balance.Cents(),
		})
		bankBalancesByDestDate[ddKey] = append(bankBalancesByDestDate[ddKey], item.Balance.Cents())
		eval.recordOutcome(IngestItemOutcome{
			ItemType:           IngestItemTypeBankBalance,
			Domain:             DataSourceDomainBalances,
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

func evaluateNormalizedCardStatements(
	ctx context.Context,
	sourceEnv VersionedEnvelope[DataSource],
	req IngestNormalizedBatchRequest,
	conflictPolicy IngestConflictPolicy,
	importedAt string,
	seenBatchIDs map[sourceDomainExternalKey]struct{},
	budgetPlan budget.Plan,
	cardsByID map[string]budget.SavedCard,
	cardEntriesByID map[string]budget.SavedEntry,
	eval *ingestBatchEvaluation,
) error {
	sourceID := sourceEnv.Payload.ID
	for i, item := range req.CardStatements {
		if err := ctx.Err(); err != nil {
			return err
		}
		auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainStatements, item.TargetRef)
		if err != nil {
			return contractjson.At("cardStatements", contractjson.At(strconv.Itoa(i), err))
		}
		_, cardID, err := auth.TargetRef.Split()
		if err != nil {
			return contractjson.At("cardStatements", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef", err)))
		}
		if _, ok := cardsByID[cardID]; !ok {
			return contractjson.At("cardStatements", contractjson.At(strconv.Itoa(i), contractjson.At("targetRef",
				fmt.Errorf("saved card %q does not exist", cardID))))
		}

		paymentMonth := item.PaymentDate[:7]
		stmtEntryID := "@statement/" + cardID + "/" + paymentMonth
		if err := budget.ValidateCardStatement(budgetPlan, budget.CardStatementInput{
			CardID:   cardID,
			Month:    paymentMonth,
			Amount:   item.StatementBalance.Cents(),
			Revision: eval.initialCardEntryRevs[stmtEntryID],
		}); err != nil {
			return contractjson.At("cardStatements", contractjson.At(strconv.Itoa(i), err))
		}
		recID, err := FormatSourceRecordID(sourceID, DataSourceDomainStatements, item.ExternalRecordID)
		if err != nil {
			return contractjson.At("cardStatements", contractjson.At(strconv.Itoa(i), err))
		}
		prov := cardStatementFieldProvenance(item, auth, req.SourceDocID)
		canonRef := "card-statement:" + cardID + "/" + item.StatementCloseDate

		dupKey := sourceDomainExternalKey{sourceID: sourceID, domain: DataSourceDomainStatements, externalID: item.ExternalRecordID}
		if _, dup := seenBatchIDs[dupKey]; dup {
			eval.recordOutcome(IngestItemOutcome{
				ItemType:         IngestItemTypeCardStatement,
				Domain:           DataSourceDomainStatements,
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

		digest, err := cardStatementPayloadDigest(item)
		if err != nil {
			return contractjson.At("cardStatements", contractjson.At(strconv.Itoa(i), err))
		}

		// Same-source externalRecordId idempotency / mutation guard.
		if existing, exists := eval.overlay.get(recID); exists {
			if existing.LifecycleState == SourceRecordStatePosted && existing.PayloadDigest == digest && existing.TargetRef == auth.TargetRef {
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeCardStatement,
					Domain:             DataSourceDomainStatements,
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
				} else if existing.Amount != nil && existing.Amount.Cents() != item.StatementBalance.Cents() {
					fieldPath = "/statementBalance"
					existingVal = existing.Amount.String()
					incomingVal = item.StatementBalance.String()
				} else if existing.EffectiveDate != item.StatementCloseDate {
					fieldPath = "/statementCloseDate"
					existingVal = existing.EffectiveDate
					incomingVal = item.StatementCloseDate
				}
				eval.recordOutcome(IngestItemOutcome{
					ItemType:           IngestItemTypeCardStatement,
					Domain:             DataSourceDomainStatements,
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
						ResolutionHint:        "Posted card statement externalRecordId is immutable; use a new externalRecordId or supersede with a higher-authority source.",
					},
					FieldProvenance: prov,
				})
				continue
			}
		}

		// Find any existing posted SourceRecords for this card statement cycle.
		existingStmt, hasExistingStmt := cardEntriesByID[stmtEntryID]
		allCardRecords := eval.overlay.postedCardStatementsForTarget(auth.TargetRef)
		matchingRecords := make([]SourceRecord, 0)
		for _, r := range allCardRecords {
			rPayMonth := ""
			if fp, ok := r.FieldProvenance["/paymentDate"]; ok && len(fp.EffectiveDate) >= 7 {
				rPayMonth = fp.EffectiveDate[:7]
			}
			if rPayMonth == paymentMonth || r.EffectiveDate == item.StatementCloseDate || r.CanonicalRecordRef == canonRef ||
				(hasExistingStmt && existingStmt.Statement != nil && r.EffectiveDate == existingStmt.Statement.Close) {
				matchingRecords = append(matchingRecords, r)
			}
		}

		// Preserve explicit $0.00 by always allocating a non-nil *USD.
		amt := USDFromCents(item.StatementBalance.Cents())

		if len(matchingRecords) > 0 || hasExistingStmt {
			existingCents := existingStmt.Amount
			if len(matchingRecords) > 0 && matchingRecords[0].Amount != nil {
				existingCents = matchingRecords[0].Amount.Cents()
			}
			if existingCents == item.StatementBalance.Cents() {
				rec := SourceRecord{
					ID:                 recID,
					SourceID:           sourceID,
					ExternalRecordID:   item.ExternalRecordID,
					TargetRef:          auth.TargetRef,
					Domain:             DataSourceDomainStatements,
					LifecycleState:     SourceRecordStatePosted,
					EffectiveDate:      item.StatementCloseDate,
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
					ItemType:           IngestItemTypeCardStatement,
					Domain:             DataSourceDomainStatements,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusCorroborated,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					FieldProvenance:    prov,
				})
				continue
			}

			if len(matchingRecords) > 0 && auth.AuthorityRank < matchingRecords[0].AuthorityRank {
				best := matchingRecords[0]
				if conflictPolicy == IngestConflictPolicyAuthoritativeSupersedes {
					for _, lower := range matchingRecords {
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
						Domain:             DataSourceDomainStatements,
						LifecycleState:     SourceRecordStatePosted,
						EffectiveDate:      item.StatementCloseDate,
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
					eval.savedCardStatements = append(eval.savedCardStatements, plannedCardStatementWrite{
						cardID:       cardID,
						paymentMonth: paymentMonth,
						amountCents:  item.StatementBalance.Cents(),
					})
					updatedEntry := existingStmt
					updatedEntry.ID = stmtEntryID
					updatedEntry.Amount = item.StatementBalance.Cents()
					if updatedEntry.Statement == nil {
						updatedEntry.Statement = &budget.Statement{CardID: cardID, Close: item.StatementCloseDate}
					}
					cardEntriesByID[stmtEntryID] = updatedEntry
					eval.recordOutcome(IngestItemOutcome{
						ItemType:           IngestItemTypeCardStatement,
						Domain:             DataSourceDomainStatements,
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
					ItemType:           IngestItemTypeCardStatement,
					Domain:             DataSourceDomainStatements,
					TargetRef:          auth.TargetRef,
					ExternalRecordID:   item.ExternalRecordID,
					Status:             IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					CanonicalRecordRef: canonRef,
					SourceRecordID:     recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictAuthorityOverrideReq,
						FieldPath:             "/statementBalance",
						ExistingSourceID:      best.SourceID,
						ExistingAuthorityRank: best.AuthorityRank,
						ExistingValue:         USDFromCents(existingCents).String(),
						ExistingObservedAt:    best.ObservedAt,
						IncomingSourceID:      sourceID,
						IncomingAuthorityRank: auth.AuthorityRank,
						IncomingValue:         item.StatementBalance.String(),
						IncomingObservedAt:    item.ObservedAt,
						ResolutionHint:        "Higher-authority source disagrees with a persisted lower-authority card statement; retry with conflictPolicy=\"authoritative_supersedes\" to supersede.",
					},
					FieldProvenance: prov,
				})
				continue
			}

			conflict := &IngestItemConflict{
				Code:                  IngestConflictAuthorityConflict,
				FieldPath:             "/statementBalance",
				ExistingValue:         USDFromCents(existingCents).String(),
				IncomingSourceID:      sourceID,
				IncomingAuthorityRank: auth.AuthorityRank,
				IncomingValue:         item.StatementBalance.String(),
				IncomingObservedAt:    item.ObservedAt,
				ResolutionHint:        "Card statement balance disagrees with an already-booked statement for this payment month.",
			}
			if len(matchingRecords) > 0 {
				conflict.ExistingSourceID = matchingRecords[0].SourceID
				conflict.ExistingAuthorityRank = matchingRecords[0].AuthorityRank
				conflict.ExistingObservedAt = matchingRecords[0].ObservedAt
			}
			eval.recordOutcome(IngestItemOutcome{
				ItemType:           IngestItemTypeCardStatement,
				Domain:             DataSourceDomainStatements,
				TargetRef:          auth.TargetRef,
				ExternalRecordID:   item.ExternalRecordID,
				Status:             IngestItemStatusConflict,
				LifecycleState:     SourceRecordStatePosted,
				CanonicalRecordRef: canonRef,
				SourceRecordID:     recID,
				Conflict:           conflict,
				FieldProvenance:    prov,
			})
			continue
		}

		// Fresh card statement (including explicit $0.00).
		rec := SourceRecord{
			ID:                 recID,
			SourceID:           sourceID,
			ExternalRecordID:   item.ExternalRecordID,
			TargetRef:          auth.TargetRef,
			Domain:             DataSourceDomainStatements,
			LifecycleState:     SourceRecordStatePosted,
			EffectiveDate:      item.StatementCloseDate,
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
		eval.savedCardStatements = append(eval.savedCardStatements, plannedCardStatementWrite{
			cardID:       cardID,
			paymentMonth: paymentMonth,
			amountCents:  item.StatementBalance.Cents(),
		})
		cardEntriesByID[stmtEntryID] = budget.SavedEntry{
			Entry: budget.Entry{
				ID:     stmtEntryID,
				Amount: item.StatementBalance.Cents(),
				Start:  item.PaymentDate,
			},
			Statement: &budget.Statement{
				CardID: cardID,
				Close:  item.StatementCloseDate,
			},
		}
		eval.recordOutcome(IngestItemOutcome{
			ItemType:           IngestItemTypeCardStatement,
			Domain:             DataSourceDomainStatements,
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

func applyIngestNormalizedBatchTx(
	ctx context.Context,
	tx household.Writer,
	now time.Time,
	req IngestNormalizedBatchRequest,
	eval *ingestBatchEvaluation,
) error {
	meta := sourceRecordWriteMeta{
		EffectiveAt:   req.EffectiveAt,
		ActorEntityID: req.ActorEntityID,
		SourceDocID:   req.SourceDocID,
		ProposalID:    req.ProposalID,
	}
	for _, rec := range eval.overlay.staged {
		if _, err := writeSourceRecordTx(tx, now, rec, meta); err != nil {
			return err
		}
	}

	if len(eval.bankPostings) > 0 || len(eval.deletedBankBalances) > 0 || len(eval.savedBankBalances) > 0 {
		batch := budget.NewBankBatch(tx)
		for _, p := range eval.bankPostings {
			if err := batch.SavePosting(ctx, p); err != nil {
				return err
			}
		}
		for _, bal := range eval.deletedBankBalances {
			if err := batch.DeleteLedgerBalance(ctx, bal); err != nil {
				return err
			}
		}
		for _, bal := range eval.savedBankBalances {
			if err := batch.SaveLedgerBalance(ctx, bal); err != nil {
				return err
			}
		}
	}

	if len(eval.savedCardStatements) > 0 {
		liveRevs := make(map[string]string, len(eval.initialCardEntryRevs))
		for k, v := range eval.initialCardEntryRevs {
			liveRevs[k] = v
		}
		for _, stmt := range eval.savedCardStatements {
			entryID := "@statement/" + stmt.cardID + "/" + stmt.paymentMonth
			saved, err := budget.SaveCardStatement(ctx, tx, budget.CardStatementInput{
				CardID:   stmt.cardID,
				Month:    stmt.paymentMonth,
				Amount:   stmt.amountCents,
				Revision: liveRevs[entryID],
			})
			if err != nil {
				return err
			}
			liveRevs[entryID] = saved.Revision
		}
	}

	for _, w := range eval.plannedAccountWrites {
		if _, err := writeInvestmentSnapshot(tx, w.detail, w.baseRevision); err != nil {
			return err
		}
	}

	for _, w := range eval.plannedOtherAssetWrites {
		if _, err := saveOtherAssetTx(tx, now, w); err != nil {
			return err
		}
	}

	for _, q := range eval.plannedQuotes {
		if err := invest.SaveDatedQuote(tx, q); err != nil {
			return err
		}
	}

	if req.CoverageUpdate != nil {
		covEnv, err := recordSyncCoverageAtTx(ctx, tx, now, *req.CoverageUpdate)
		if err != nil {
			return contractjson.At("coverageUpdate", err)
		}
		eval.result.Coverage = &covEnv
	}

	return nil
}
