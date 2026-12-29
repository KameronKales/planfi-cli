package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// Diagnostic scope and code constants for CharitableHouseholdDiagnostic.
const (
	CharitableDiagnosticScopeAccount  = "account"
	CharitableDiagnosticScopeLot      = "lot"
	CharitableDiagnosticScopeQuote    = "quote"
	CharitableDiagnosticScopeScenario = "scenario"

	CharitableDiagnosticArchivedAccount   = "archived_account"
	CharitableDiagnosticUndatedAccount    = "undated_account"
	CharitableDiagnosticShortTermExcluded = "short_term_lot_excluded"
	CharitableDiagnosticLossLotExcluded   = "loss_lot_excluded"
	CharitableDiagnosticMissingCostBasis  = "missing_cost_basis"
	CharitableDiagnosticUntrackedHolding  = "untracked_holding"
	CharitableDiagnosticMissingQuote      = "missing_quote"
	CharitableDiagnosticStaleQuote        = "stale_quote"
	CharitableDiagnosticFutureQuote       = "future_quote"
)

// CompareCharitableGiving evaluates equal-horizon (1-10 calendar year)
// charitable giving strategies in a single read-only h.db.View transaction,
// optionally hydrating open long-term appreciated taxable brokerage lots at
// same-day asOf saved quotes and/or saved Traditional IRA balances and
// scenario filing/birth-date context without mutating the store.
func (h *Household) CompareCharitableGiving(ctx context.Context, req CharitableGivingComparisonRequest) (CharitableGivingComparisonResult, error) {
	var empty CharitableGivingComparisonResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if err := validateCharitableHydrationExclusivity(req); err != nil {
		return empty, err
	}

	wantsBrokerageLots := (req.IncludeHouseholdBrokerageLots != nil && *req.IncludeHouseholdBrokerageLots) || len(req.BrokerageAccountIDs) > 0
	wantsIRAs := len(req.IRAAccountIDs) > 0
	wantsScenario := req.ScenarioID != ""
	if !wantsBrokerageLots && !wantsIRAs && !wantsScenario {
		return CompareCharitableGiving(ctx, req)
	}

	return transaction(ctx, h.db.View, func(tx household.Reader) (CharitableGivingComparisonResult, error) {
		return compareCharitableGivingWithTx(ctx, tx, req, wantsBrokerageLots, wantsIRAs, wantsScenario)
	})
}

type charitableSavedIRAAccount struct {
	id                string
	owner             string
	priorBalanceCents int64
	reqIdx            int
}

func compareCharitableGivingWithTx(
	ctx context.Context,
	tx household.Reader,
	req CharitableGivingComparisonRequest,
	wantsBrokerageLots, wantsIRAs, wantsScenario bool,
) (CharitableGivingComparisonResult, error) {
	var empty CharitableGivingComparisonResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}

	if req.FirstCalendarYear < charitableMinCalendarYear {
		return empty, contractjson.At("firstCalendarYear", fmt.Errorf("firstCalendarYear must be >= %d", charitableMinCalendarYear))
	}
	if req.Years < charitableMinYears || req.Years > charitableMaxYears {
		return empty, contractjson.At("years", fmt.Errorf("years must be between %d and %d", charitableMinYears, charitableMaxYears))
	}

	if wantsBrokerageLots {
		if req.AsOf == "" {
			return empty, contractjson.At("asOf", errors.New("asOf (YYYY-MM-DD) is required for household brokerage lot hydration"))
		}
		if _, valid := parseGregorianDate(req.AsOf); !valid {
			return empty, contractjson.At("asOf", errors.New("asOf must be a valid YYYY-MM-DD date"))
		}
	} else if req.AsOf != "" {
		if _, valid := parseGregorianDate(req.AsOf); !valid {
			return empty, contractjson.At("asOf", errors.New("asOf must be a valid YYYY-MM-DD date"))
		}
	}

	seenBrokerageIDs := make(map[string]struct{}, len(req.BrokerageAccountIDs))
	for i, id := range req.BrokerageAccountIDs {
		if !inventoryLabel(id) {
			return empty, contractjson.At("brokerageAccountIds", contractjson.At(strconv.Itoa(i), errors.New("brokerage account id must be nonblank without surrounding whitespace or control characters")))
		}
		if _, dup := seenBrokerageIDs[id]; dup {
			return empty, contractjson.At("brokerageAccountIds", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate brokerage account id %q", id)))
		}
		seenBrokerageIDs[id] = struct{}{}
	}

	seenIRAIDs := make(map[string]struct{}, len(req.IRAAccountIDs))
	for i, id := range req.IRAAccountIDs {
		if !inventoryLabel(id) {
			return empty, contractjson.At("iraAccountIds", contractjson.At(strconv.Itoa(i), errors.New("IRA account id must be nonblank without surrounding whitespace or control characters")))
		}
		if _, dup := seenIRAIDs[id]; dup {
			return empty, contractjson.At("iraAccountIds", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate IRA account id %q", id)))
		}
		seenIRAIDs[id] = struct{}{}
	}

	if wantsScenario {
		if err := validScenarioID(req.ScenarioID); err != nil {
			return empty, contractjson.At("scenarioId", err)
		}
	}

	valuation := &CharitableHouseholdValuation{
		AsOf:            req.AsOf,
		ValuationStatus: "not_requested",
		Diagnostics:     []CharitableHouseholdDiagnostic{},
	}

	// 1. Hydrate brokerage lots or build inline lots.
	var (
		lots []charitableLotCandidate
		err  error
	)
	if wantsBrokerageLots {
		var (
			brokerageDiags      []CharitableHouseholdDiagnostic
			valuationIncomplete bool
			totalEligibleFMV    int64
		)
		lots, totalEligibleFMV, valuationIncomplete, brokerageDiags, err = hydrateCharitableBrokerageLots(ctx, tx, req.AsOf, req.BrokerageAccountIDs)
		if err != nil {
			return empty, err
		}
		valuation.Diagnostics = append(valuation.Diagnostics, brokerageDiags...)
		if valuationIncomplete {
			valuation.ValuationStatus = "incomplete"
			valuation.EligibleAppreciatedFMV = Balance{}
		} else {
			valuation.ValuationStatus = "complete"
			valuation.EligibleAppreciatedFMV = KnownBalance(USDFromCents(totalEligibleFMV))
		}
	} else if len(req.AppreciatedLots) > 0 {
		lots, err = buildInlineCharitableLots(req.AppreciatedLots)
		if err != nil {
			return empty, err
		}
	}

	// 2. Hydrate optional scenario context and saved Traditional IRAs.
	resolvedReq := req
	if wantsScenario || wantsIRAs {
		var hydratedIRACount int
		resolvedReq, hydratedIRACount, err = hydrateCharitableScenarioAndIRAs(tx, req, wantsIRAs, wantsScenario)
		if err != nil {
			return empty, err
		}
		valuation.HydratedIRACount = hydratedIRACount
	}

	sortCharitableDiagnostics(valuation.Diagnostics)
	return compareCharitableGivingCore(ctx, resolvedReq, lots, valuation)
}

func hydrateCharitableBrokerageLots(
	ctx context.Context,
	tx household.Reader,
	asOf string,
	brokerageAccountIDs []string,
) (lots []charitableLotCandidate, totalEligibleFMVCents int64, valuationIncomplete bool, diags []CharitableHouseholdDiagnostic, err error) {
	quotesBySymbol, err := readDatedQuotes(ctx, tx)
	if err != nil {
		return nil, 0, false, nil, err
	}

	type brokerageTarget struct {
		current InvestmentAccountDetail
	}
	var targets []brokerageTarget
	if len(brokerageAccountIDs) > 0 {
		targets = make([]brokerageTarget, 0, len(brokerageAccountIDs))
		for i, id := range brokerageAccountIDs {
			if err := ctx.Err(); err != nil {
				return nil, 0, false, nil, err
			}
			current, readErr := readInvestmentAccount(tx, id)
			if readErr != nil {
				if errors.Is(readErr, household.ErrNotFound) {
					return nil, 0, false, nil, rmdNotFoundAt(fmt.Sprintf("/brokerageAccountIds/%d", i), fmt.Errorf("investment account %q: %w", id, household.ErrNotFound))
				}
				return nil, 0, false, nil, readErr
			}
			if current.Account.Kind != "brokerage" {
				return nil, 0, false, nil, contractjson.At("brokerageAccountIds", contractjson.At(strconv.Itoa(i), fmt.Errorf("investment account %q has kind %q; supply a taxable brokerage account", id, current.Account.Kind)))
			}
			targets = append(targets, brokerageTarget{current: current})
		}
	} else {
		if err := scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if current.Account.Kind != "brokerage" {
				return nil
			}
			targets = append(targets, brokerageTarget{current: current})
			return nil
		}); err != nil {
			return nil, 0, false, nil, err
		}
	}

	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return nil, 0, false, nil, err
		}
		acctID := target.current.Account.ID
		history, readErr := readValuations(tx, acctID)
		if readErr != nil {
			return nil, 0, false, nil, readErr
		}
		snap, hasSnap := valuationAsOf(history, asOf)

		if target.current.Account.Archived || (hasSnap && snap.Account.Archived) {
			diags = append(diags, CharitableHouseholdDiagnostic{
				Scope:     CharitableDiagnosticScopeAccount,
				Code:      CharitableDiagnosticArchivedAccount,
				AccountID: acctID,
				Message:   fmt.Sprintf("taxable brokerage account %q is archived and excluded from charitable lot selection", acctID),
			})
			continue
		}

		if !hasSnap {
			var (
				hasUndated bool
				undated    InvestmentAccountDetail
			)
			for _, d := range history {
				if d.Account.AsOf == "" && (!hasUndated || parseCanonicalCounterRevision(d.Revision) > parseCanonicalCounterRevision(undated.Revision)) {
					hasUndated = true
					undated = d
				}
			}
			if hasUndated && !undated.Account.Archived {
				valuationIncomplete = true
				diags = append(diags, CharitableHouseholdDiagnostic{
					Scope:     CharitableDiagnosticScopeAccount,
					Code:      CharitableDiagnosticUndatedAccount,
					AccountID: acctID,
					Message:   fmt.Sprintf("taxable brokerage account %q has no dated statement on or before %s", acctID, asOf),
				})
			}
			continue
		}

		for _, holding := range snap.Account.Holdings {
			sym := normalizeScreenSymbol(holding.Symbol)
			if holding.Lot == nil {
				if settledUSD(holding) || holding.AssetClass == "cash" {
					continue
				}
				valuationIncomplete = true
				if holding.CostBasis == nil {
					diags = append(diags, CharitableHouseholdDiagnostic{
						Scope:     CharitableDiagnosticScopeLot,
						Code:      CharitableDiagnosticMissingCostBasis,
						AccountID: acctID,
						Symbol:    sym,
						Message:   fmt.Sprintf("holding %q in account %q is missing cost basis", holdingDisplayName(holding, sym), acctID),
					})
				} else {
					diags = append(diags, CharitableHouseholdDiagnostic{
						Scope:     CharitableDiagnosticScopeLot,
						Code:      CharitableDiagnosticUntrackedHolding,
						AccountID: acctID,
						Symbol:    sym,
						Message:   fmt.Sprintf("holding %q in account %q is not tracked as a specific dated lot", holdingDisplayName(holding, sym), acctID),
					})
				}
				continue
			}

			qty := holding.Lot.Quantity()
			if qty.cmp(ShareQuantity{}) <= 0 {
				continue
			}

			// IRC §1222(3) / §1223(3) / §1223(9): holding period must be strictly > 1 year (except inherited lots).
			if holding.Lot.AcquisitionType != BrokerageInherited {
				effectiveStart := holding.Lot.Acquired
				if holding.Lot.HoldingPeriodStart != "" {
					effectiveStart = holding.Lot.HoldingPeriodStart
				}
				_, validStart := parseGregorianDate(effectiveStart)
				if !validStart || holding.Lot.holdingTerm(asOf) != "long" {
					msg := fmt.Sprintf("lot %q (%s) acquired %s is not held strictly more than 1 year on %s", holding.Lot.ID, sym, holding.Lot.Acquired, asOf)
					if holding.Lot.HoldingPeriodStart != "" {
						msg = fmt.Sprintf("lot %q (%s) acquired %s (holding period start %s) is not held strictly more than 1 year on %s", holding.Lot.ID, sym, holding.Lot.Acquired, holding.Lot.HoldingPeriodStart, asOf)
					}
					diags = append(diags, CharitableHouseholdDiagnostic{
						Scope:     CharitableDiagnosticScopeLot,
						Code:      CharitableDiagnosticShortTermExcluded,
						AccountID: acctID,
						LotID:     holding.Lot.ID,
						Symbol:    sym,
						Message:   msg,
					})
					continue
				}
			}

			if holding.CostBasis == nil {
				valuationIncomplete = true
				diags = append(diags, CharitableHouseholdDiagnostic{
					Scope:     CharitableDiagnosticScopeLot,
					Code:      CharitableDiagnosticMissingCostBasis,
					AccountID: acctID,
					LotID:     holding.Lot.ID,
					Symbol:    sym,
					Message:   fmt.Sprintf("lot %q (%s) in account %q is missing cost basis", holding.Lot.ID, sym, acctID),
				})
				continue
			}

			quote, hasQuote := quotesBySymbol[sym]
			if !hasQuote {
				valuationIncomplete = true
				diags = append(diags, CharitableHouseholdDiagnostic{
					Scope:     CharitableDiagnosticScopeQuote,
					Code:      CharitableDiagnosticMissingQuote,
					AccountID: acctID,
					LotID:     holding.Lot.ID,
					Symbol:    sym,
					Message:   fmt.Sprintf("no saved dated quote for %s on %s", sym, asOf),
				})
				continue
			}
			quoteDate := quote.AsOf.UTC().Format(time.DateOnly)
			if quoteDate < asOf {
				valuationIncomplete = true
				diags = append(diags, CharitableHouseholdDiagnostic{
					Scope:     CharitableDiagnosticScopeQuote,
					Code:      CharitableDiagnosticStaleQuote,
					AccountID: acctID,
					LotID:     holding.Lot.ID,
					Symbol:    sym,
					Message:   fmt.Sprintf("saved quote for %s is dated %s, before asOf %s", sym, quoteDate, asOf),
				})
				continue
			}
			if quoteDate > asOf {
				valuationIncomplete = true
				diags = append(diags, CharitableHouseholdDiagnostic{
					Scope:     CharitableDiagnosticScopeQuote,
					Code:      CharitableDiagnosticFutureQuote,
					AccountID: acctID,
					LotID:     holding.Lot.ID,
					Symbol:    sym,
					Message:   fmt.Sprintf("saved quote for %s is dated %s, after asOf %s", sym, quoteDate, asOf),
				})
				continue
			}

			marketValue, valErr := shareValueAtUnitPrice(qty, quote.Price)
			if valErr != nil {
				return nil, 0, false, nil, valErr
			}
			basis := *holding.CostBasis
			if marketValue.Cents() <= basis.Cents() {
				diags = append(diags, CharitableHouseholdDiagnostic{
					Scope:     CharitableDiagnosticScopeLot,
					Code:      CharitableDiagnosticLossLotExcluded,
					AccountID: acctID,
					LotID:     holding.Lot.ID,
					Symbol:    sym,
					Message:   fmt.Sprintf("lot %q (%s) has no unrealized long-term gain at %s quote (market value %s <= cost basis %s)", holding.Lot.ID, sym, asOf, marketValue, basis),
				})
				continue
			}

			var ok bool
			totalEligibleFMVCents, ok = addCheckedInt64(totalEligibleFMVCents, marketValue.Cents())
			if !ok {
				return nil, 0, false, nil, errors.New("eligible appreciated lot market value exceeds supported USD range")
			}
			sharesCopy := qty
			lots = append(lots, charitableLotCandidate{
				accountID:          acctID,
				id:                 holding.Lot.ID,
				symbol:             sym,
				acquired:           holding.Lot.Acquired,
				holdingPeriodStart: holding.Lot.HoldingPeriodStart,
				acquisitionType:    holding.Lot.AcquisitionType,
				shares:             &sharesCopy,
				basisCents:         basis.Cents(),
				fmvCents:           marketValue.Cents(),
			})
		}
	}

	return lots, totalEligibleFMVCents, valuationIncomplete, diags, nil
}

func holdingDisplayName(h InvestmentHolding, sym string) string {
	if sym != "" {
		return sym
	}
	return h.Name
}

func hydrateCharitableScenarioAndIRAs(
	tx household.Reader,
	req CharitableGivingComparisonRequest,
	wantsIRAs, wantsScenario bool,
) (resolved CharitableGivingComparisonRequest, hydratedIRACount int, err error) {
	resolved = req
	priorDec31 := fmt.Sprintf("%04d-12-31", req.FirstCalendarYear-1)

	var (
		plan        Plan
		hasScenario bool
	)
	if wantsScenario {
		s, readErr := storage.Read(tx, req.ScenarioID)
		if readErr != nil {
			if errors.Is(readErr, household.ErrNotFound) {
				return resolved, 0, rmdNotFoundAt("/scenarioId", readErr)
			}
			return resolved, 0, readErr
		}
		plan, err = decodeStoredPlanForRMDSchedule(s.Input)
		if err != nil {
			return resolved, 0, contractjson.At("scenarioId", err)
		}
		hasScenario = true

		if resolved.FilingStatus == "" {
			if plan.HouseholdRMD != nil && plan.HouseholdRMD.FilingStatus != "" {
				resolved.FilingStatus = string(plan.HouseholdRMD.FilingStatus)
			} else if plan.CharitableGiving != nil && plan.CharitableGiving.FilingStatus != nil && *plan.CharitableGiving.FilingStatus != "" {
				resolved.FilingStatus = string(*plan.CharitableGiving.FilingStatus)
			}
		}
		if len(resolved.TaxpayerBirthDates) == 0 && plan.HouseholdRMD != nil && plan.HouseholdRMD.SeniorDeductions != nil && len(plan.HouseholdRMD.SeniorDeductions.TaxpayerBirthDates) > 0 {
			resolved.TaxpayerBirthDates = slices.Clone(plan.HouseholdRMD.SeniorDeductions.TaxpayerBirthDates)
		}
	}

	iraByID := make(map[string]HouseholdIRA)
	if hasScenario && plan.HouseholdRMD != nil {
		for _, ira := range plan.HouseholdRMD.Accounts {
			if ira.ID != nil && strings.TrimSpace(*ira.ID) != "" {
				id := *ira.ID
				if _, dup := iraByID[id]; dup {
					return resolved, 0, contractjson.At("scenarioId", fmt.Errorf("scenario contains duplicate traditional IRA id %q", id))
				}
				iraByID[id] = ira
			}
		}
	}

	var (
		hydratedIRAs       []CharitableTraditionalIRA
		hydratedOwnerDOB   = make(map[string]string)
		hydratedOwnerOrder []string
	)
	recordHydratedOwner := func(ownerID, dob string) {
		if _, exists := hydratedOwnerDOB[ownerID]; !exists {
			hydratedOwnerDOB[ownerID] = dob
			hydratedOwnerOrder = append(hydratedOwnerOrder, ownerID)
		}
	}

	inlineIRAIDs := make(map[string]struct{}, len(req.TraditionalIRAs))
	for _, inlineIRA := range req.TraditionalIRAs {
		if trimmed := strings.TrimSpace(inlineIRA.ID); trimmed != "" {
			inlineIRAIDs[trimmed] = struct{}{}
		}
	}

	if wantsIRAs {
		savedIRAs := make([]charitableSavedIRAAccount, 0, len(req.IRAAccountIDs))
		distinctOwners := make(map[string]struct{}, len(req.IRAAccountIDs))
		for i, id := range req.IRAAccountIDs {
			if _, dup := inlineIRAIDs[id]; dup {
				return resolved, 0, contractjson.At("iraAccountIds", contractjson.At(strconv.Itoa(i), fmt.Errorf("IRA account id %q duplicates an inline traditionalIras entry", id)))
			}
			current, readErr := readInvestmentAccount(tx, id)
			if readErr != nil {
				if errors.Is(readErr, household.ErrNotFound) {
					return resolved, 0, rmdNotFoundAt(fmt.Sprintf("/iraAccountIds/%d", i), fmt.Errorf("investment account %q: %w", id, household.ErrNotFound))
				}
				return resolved, 0, readErr
			}
			if current.Account.Archived {
				return resolved, 0, contractjson.At("iraAccountIds", contractjson.At(strconv.Itoa(i), fmt.Errorf("investment account %q is archived", id)))
			}
			if current.Account.Kind != "traditional-ira" {
				return resolved, 0, contractjson.At("iraAccountIds", contractjson.At(strconv.Itoa(i), fmt.Errorf("investment account %q has kind %q; supply a traditional-ira account", id, current.Account.Kind)))
			}
			if len(current.Account.Owners) != 1 {
				return resolved, 0, contractjson.At("iraAccountIds", contractjson.At(strconv.Itoa(i), fmt.Errorf("investment account %q must have a single owner", id)))
			}
			history, readErr := readValuations(tx, id)
			if readErr != nil {
				return resolved, 0, readErr
			}
			snap, found := valuationAsOf(history, priorDec31)
			if !found || snap.Account.AsOf != priorDec31 {
				return resolved, 0, contractjson.At("iraAccountIds", contractjson.At(strconv.Itoa(i), fmt.Errorf("investment account %q has no statement valuation as of %s", id, priorDec31)))
			}
			bal, known := snap.Account.Balance.Value()
			if !known {
				return resolved, 0, contractjson.At("iraAccountIds", contractjson.At(strconv.Itoa(i), fmt.Errorf("investment account %q has an unknown balance as of %s", id, priorDec31)))
			}
			if bal.Cents() < 0 {
				return resolved, 0, contractjson.At("iraAccountIds", contractjson.At(strconv.Itoa(i), fmt.Errorf("investment account %q has a negative balance as of %s", id, priorDec31)))
			}
			acctOwner := current.Account.Owners[0]
			distinctOwners[acctOwner] = struct{}{}
			savedIRAs = append(savedIRAs, charitableSavedIRAAccount{
				id:                id,
				owner:             acctOwner,
				priorBalanceCents: bal.Cents(),
				reqIdx:            i,
			})
		}

		for _, inv := range savedIRAs {
			var (
				annualReturnBps     int
				soleSpouseBirthDate string
			)
			if hasScenario {
				if scenIRA, ok := iraByID[inv.id]; ok {
					if scenIRA.OwnerID != nil && *scenIRA.OwnerID != inv.owner {
						return resolved, 0, contractjson.At("iraAccountIds", contractjson.At(strconv.Itoa(inv.reqIdx), fmt.Errorf("investment account %q owner %q conflicts with traditional IRA owner in scenario %q", inv.id, inv.owner, req.ScenarioID)))
					}
					bps, bpsErr := scenarioAnnualReturnToBps(scenIRA.AnnualReturn)
					if bpsErr != nil {
						return resolved, 0, contractjson.At("scenarioId", bpsErr)
					}
					annualReturnBps = bps
					spouseDOB, spouseErr := extractScenarioSoleSpouseBirthDate(scenIRA)
					if spouseErr != nil {
						return resolved, 0, contractjson.At("scenarioId", spouseErr)
					}
					soleSpouseBirthDate = spouseDOB
				}
			}

			ownerDOB, dobErr := resolveCharitableIRAOwnerBirthDate(plan, hasScenario, inv.owner, len(distinctOwners), resolved.TaxpayerBirthDates)
			if dobErr != nil {
				return resolved, 0, dobErr
			}
			recordHydratedOwner(inv.owner, ownerDOB)
			hydratedIRAs = append(hydratedIRAs, CharitableTraditionalIRA{
				ID:                   inv.id,
				OwnerBirthDate:       ownerDOB,
				PriorDecemberBalance: USDFromCents(inv.priorBalanceCents),
				AnnualReturnBps:      annualReturnBps,
				SoleSpouseBirthDate:  soleSpouseBirthDate,
			})
		}
	} else if hasScenario && len(req.TraditionalIRAs) == 0 && plan.HouseholdRMD != nil && len(plan.HouseholdRMD.Accounts) > 0 {
		if int(plan.HouseholdRMD.FirstCalendarYear) != req.FirstCalendarYear {
			return resolved, 0, contractjson.At("firstCalendarYear", fmt.Errorf("firstCalendarYear %d does not match scenario householdRmd.firstCalendarYear %d", req.FirstCalendarYear, plan.HouseholdRMD.FirstCalendarYear))
		}
		distinctOwners := make(map[string]struct{}, len(plan.HouseholdRMD.Accounts))
		for _, ira := range plan.HouseholdRMD.Accounts {
			owner := ""
			if ira.OwnerID != nil {
				owner = *ira.OwnerID
			}
			distinctOwners[owner] = struct{}{}
		}
		seenIDs := make(map[string]struct{}, len(plan.HouseholdRMD.Accounts))
		for _, ira := range plan.HouseholdRMD.Accounts {
			if ira.ID == nil || strings.TrimSpace(*ira.ID) == "" {
				return resolved, 0, contractjson.At("scenarioId", errors.New("scenario traditional IRA is missing an account id"))
			}
			id := *ira.ID
			if _, dup := seenIDs[id]; dup {
				return resolved, 0, contractjson.At("scenarioId", fmt.Errorf("scenario contains duplicate traditional IRA id %q", id))
			}
			seenIDs[id] = struct{}{}
			owner := ""
			if ira.OwnerID != nil {
				owner = *ira.OwnerID
			}
			bps, bpsErr := scenarioAnnualReturnToBps(ira.AnnualReturn)
			if bpsErr != nil {
				return resolved, 0, contractjson.At("scenarioId", bpsErr)
			}
			spouseDOB, spouseErr := extractScenarioSoleSpouseBirthDate(ira)
			if spouseErr != nil {
				return resolved, 0, contractjson.At("scenarioId", spouseErr)
			}
			ownerDOB, dobErr := resolveCharitableIRAOwnerBirthDate(plan, true, owner, len(distinctOwners), resolved.TaxpayerBirthDates)
			if dobErr != nil {
				return resolved, 0, dobErr
			}
			recordHydratedOwner(owner, ownerDOB)
			hydratedIRAs = append(hydratedIRAs, CharitableTraditionalIRA{
				ID:                   id,
				OwnerBirthDate:       ownerDOB,
				PriorDecemberBalance: ira.PriorDecemberBalance,
				AnnualReturnBps:      bps,
				SoleSpouseBirthDate:  spouseDOB,
			})
		}
	}

	// If scenario lacked seniorDeductions.taxpayerBirthDates but resolved exact owner DOBs,
	// populate taxpayerBirthDates from distinct hydrated owners (bounded by filing status).
	if len(resolved.TaxpayerBirthDates) == 0 && len(hydratedOwnerOrder) > 0 {
		maxFilers, ok := charitableMaxFilersForStatus(resolved.FilingStatus)
		if !ok {
			maxFilers = len(hydratedOwnerOrder)
		}
		limit := min(len(hydratedOwnerOrder), maxFilers)
		resolved.TaxpayerBirthDates = make([]string, 0, limit)
		for i := 0; i < limit; i++ {
			resolved.TaxpayerBirthDates = append(resolved.TaxpayerBirthDates, hydratedOwnerDOB[hydratedOwnerOrder[i]])
		}
	}

	if len(hydratedIRAs) > 0 {
		combined := make([]CharitableTraditionalIRA, 0, len(req.TraditionalIRAs)+len(hydratedIRAs))
		combined = append(combined, req.TraditionalIRAs...)
		combined = append(combined, hydratedIRAs...)
		resolved.TraditionalIRAs = combined
	}

	return resolved, len(hydratedIRAs), nil
}

func extractScenarioSoleSpouseBirthDate(ira HouseholdIRA) (string, error) {
	if ira.Beneficiary == nil || ira.Beneficiary.Designation != RMDBeneficiaryDesignationSoleSpouse {
		return "", nil
	}
	if ira.Beneficiary.SpouseBirthDate == nil || strings.TrimSpace(*ira.Beneficiary.SpouseBirthDate) == "" {
		return "", errors.New("scenario sole_spouse beneficiary is missing spouseBirthDate")
	}
	return *ira.Beneficiary.SpouseBirthDate, nil
}

func resolveCharitableIRAOwnerBirthDate(
	plan Plan,
	hasScenario bool,
	ownerID string,
	distinctOwnerCount int,
	taxpayerBirthDates []string,
) (string, error) {
	if hasScenario {
		callerStr, callerDate, hasCaller := matchCallerBirthDateForScenarioOwner(plan, ownerID, taxpayerBirthDates, distinctOwnerCount)
		callerPtr := ""
		if hasCaller {
			callerPtr = "/taxpayerBirthDates"
		}
		dob, _, err := resolveScenarioOwnerBirthDate(plan, ownerID, callerStr, callerDate, callerPtr, "/taxpayerBirthDates")
		if err == nil {
			return dob.Format(time.DateOnly), nil
		}
		if ptr, ok := InputPointer(err); ok && ptr == "/ownerBirthDate" {
			return "", contractjson.At("taxpayerBirthDates", fmt.Errorf("taxpayerBirthDates is required when the scenario does not store an exact YYYY-MM-DD birth date for owner %q", ownerID))
		}
		return "", err
	}

	if len(taxpayerBirthDates) == 0 {
		return "", contractjson.At("taxpayerBirthDates", errors.New("taxpayerBirthDates or scenarioId is required to determine owner birth date for iraAccountIds"))
	}
	for i, raw := range taxpayerBirthDates {
		if _, valid := parseGregorianDate(raw); !valid {
			return "", contractjson.At("taxpayerBirthDates", contractjson.At(strconv.Itoa(i), errors.New("birth date must be a valid YYYY-MM-DD date")))
		}
	}
	if singleDate, _, ok := unambiguousBirthDate(taxpayerBirthDates, distinctOwnerCount); ok {
		return singleDate, nil
	}
	return "", contractjson.At("iraAccountIds", errors.New("multiple distinct IRA owners or taxpayerBirthDates require scenarioId or inline traditionalIras to map each IRA to its owner birth date"))
}

func matchCallerBirthDateForScenarioOwner(plan Plan, ownerID string, dates []string, distinctOwnerCount int) (string, time.Time, bool) {
	if singleDate, parsed, ok := unambiguousBirthDate(dates, distinctOwnerCount); ok {
		return singleDate, parsed, true
	}
	if len(dates) == 0 || plan.HouseholdRMD == nil {
		return "", time.Time{}, false
	}
	var (
		hasYear  bool
		wantYear int
	)
	for _, ira := range plan.HouseholdRMD.Accounts {
		iraOwner := ""
		if ira.OwnerID != nil {
			iraOwner = *ira.OwnerID
		}
		if iraOwner != ownerID {
			continue
		}
		by := int(ira.BirthYear)
		if hasYear && by != wantYear {
			return "", time.Time{}, false
		}
		hasYear = true
		wantYear = by
	}
	if !hasYear {
		return "", time.Time{}, false
	}
	var (
		matchedStr string
		matched    time.Time
	)
	for _, raw := range dates {
		d, ok := parseGregorianDate(raw)
		if !ok || d.Year() != wantYear {
			continue
		}
		if matchedStr != "" && matchedStr != raw {
			return "", time.Time{}, false
		}
		matchedStr = raw
		matched = d
	}
	if matchedStr == "" {
		return "", time.Time{}, false
	}
	return matchedStr, matched, true
}

func unambiguousBirthDate(dates []string, distinctOwnerCount int) (string, time.Time, bool) {
	if len(dates) == 0 {
		return "", time.Time{}, false
	}
	first, ok := parseGregorianDate(dates[0])
	if !ok {
		return "", time.Time{}, false
	}
	if len(dates) == 1 {
		if distinctOwnerCount <= 1 {
			return dates[0], first, true
		}
		return "", time.Time{}, false
	}
	for _, raw := range dates[1:] {
		if raw != dates[0] {
			return "", time.Time{}, false
		}
	}
	return dates[0], first, true
}

func sortCharitableDiagnostics(diags []CharitableHouseholdDiagnostic) {
	slices.SortFunc(diags, func(a, b CharitableHouseholdDiagnostic) int {
		if n := cmp.Compare(a.Scope, b.Scope); n != 0 {
			return n
		}
		if n := cmp.Compare(a.Code, b.Code); n != 0 {
			return n
		}
		if n := cmp.Compare(a.AccountID, b.AccountID); n != 0 {
			return n
		}
		if n := cmp.Compare(a.LotID, b.LotID); n != 0 {
			return n
		}
		if n := cmp.Compare(a.Symbol, b.Symbol); n != 0 {
			return n
		}
		return cmp.Compare(a.Message, b.Message)
	})
}
