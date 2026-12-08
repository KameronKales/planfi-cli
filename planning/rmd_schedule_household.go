package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// CompareRMDSchedule projects a multi-year RMD/QCD schedule using inline inputs
// and/or saved household retirement accounts, scenario assumptions, and saved
// Qualified Charitable Distributions in a single read-only transaction.
func (h *Household) CompareRMDSchedule(ctx context.Context, q RMDScheduleRequest) (RMDScheduleResult, error) {
	var empty RMDScheduleResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if q.ScenarioID == "" && len(q.AccountIDs) == 0 && q.OwnerID == "" && q.IncludeSavedQCDs == nil {
		return CompareRMDSchedule(ctx, q)
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (RMDScheduleResult, error) {
		return compareRMDScheduleWithTx(ctx, tx, q)
	})
}

func compareRMDScheduleWithTx(ctx context.Context, tx household.Reader, q RMDScheduleRequest) (RMDScheduleResult, error) {
	var empty RMDScheduleResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if q.ScenarioID == "" && len(q.AccountIDs) == 0 && q.OwnerID == "" && q.IncludeSavedQCDs == nil {
		return CompareRMDSchedule(ctx, q)
	}

	if q.IncludeSavedQCDs != nil && q.ScenarioID == "" {
		return empty, contractjson.At("includeSavedQcds", errors.New("includeSavedQcds requires scenarioId"))
	}
	if q.ScenarioID == "" && len(q.AccountIDs) == 0 && q.OwnerID != "" {
		return empty, contractjson.At("ownerId", errors.New("ownerId requires scenarioId or accountIds"))
	}
	if q.ScenarioID != "" {
		if err := validScenarioID(q.ScenarioID); err != nil {
			return empty, contractjson.At("scenarioId", err)
		}
	}
	if q.OwnerID != "" && !inventoryLabel(q.OwnerID) {
		return empty, contractjson.At("ownerId", errors.New("supply a nonempty ownerId without surrounding whitespace or control characters"))
	}
	if q.FirstCalendarYear < 2026 {
		return empty, contractjson.At("firstCalendarYear", errors.New("firstCalendarYear must be 2026 or later"))
	}
	if q.Years < 1 || q.Years > 50 {
		return empty, contractjson.At("years", errors.New("years must be an integer from 1 to 50"))
	}

	var callerBirth time.Time
	if q.OwnerBirthDate != "" {
		var ok bool
		callerBirth, ok = parseGregorianDate(q.OwnerBirthDate)
		if !ok {
			return empty, contractjson.At("ownerBirthDate", errors.New("expected Gregorian date YYYY-MM-DD"))
		}
	} else if q.ScenarioID == "" {
		return empty, contractjson.At("ownerBirthDate", errors.New("expected Gregorian date YYYY-MM-DD"))
	}

	seenAccountIDs := make(map[string]struct{}, len(q.AccountIDs))
	for i, id := range q.AccountIDs {
		if !inventoryLabel(id) {
			return empty, rmdField("accountIds", i, "", "account id must be nonblank without surrounding whitespace or control characters")
		}
		if _, dup := seenAccountIDs[id]; dup {
			return empty, rmdField("accountIds", i, "", "duplicate saved account id")
		}
		seenAccountIDs[id] = struct{}{}
	}

	resolvedInput, err := resolveHouseholdRMDSchedule(tx, q, callerBirth)
	if err != nil {
		return empty, err
	}
	return evaluateRMDSchedule(ctx, resolvedInput)
}

type rmdSavedInventoryAccount struct {
	id                string
	invKind           string
	rmdType           string
	owner             string
	priorBalanceCents int64
	reqIdx            int
}

func resolveHouseholdRMDSchedule(tx household.Reader, q RMDScheduleRequest, callerBirth time.Time) (rmdScheduleResolvedInput, error) {
	var empty rmdScheduleResolvedInput
	lastCalendarYear := q.FirstCalendarYear + q.Years - 1
	priorDec31 := fmt.Sprintf("%04d-12-31", q.FirstCalendarYear-1)

	var (
		plan        Plan
		hasScenario bool
	)
	if q.ScenarioID != "" {
		s, err := storage.Read(tx, q.ScenarioID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return empty, rmdNotFoundAt("/scenarioId", err)
			}
			return empty, err
		}
		plan, err = decodeStoredPlanForRMDSchedule(s.Input)
		if err != nil {
			return empty, contractjson.At("scenarioId", err)
		}
		hasScenario = true
	}

	resolvedOwner := ""
	savedInv := make([]rmdSavedInventoryAccount, 0, len(q.AccountIDs))
	for i, id := range q.AccountIDs {
		current, err := readInvestmentAccount(tx, id)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return empty, rmdNotFoundAt(fmt.Sprintf("/accountIds/%d", i), fmt.Errorf("investment account %q: %w", id, household.ErrNotFound))
			}
			return empty, err
		}
		if current.Account.Archived {
			return empty, rmdField("accountIds", i, "", fmt.Sprintf("investment account %q is archived", id))
		}
		rmdType, eligible := inventoryKindToRMDAccountType(current.Account.Kind)
		if !eligible {
			return empty, rmdField("accountIds", i, "", fmt.Sprintf("investment account %q has kind %q; supply traditional-ira, 401k, 403b, or 457b", id, current.Account.Kind))
		}
		if len(current.Account.Owners) != 1 {
			return empty, rmdField("accountIds", i, "", fmt.Sprintf("investment account %q must have a single owner", id))
		}
		acctOwner := current.Account.Owners[0]
		if q.OwnerID != "" && acctOwner != q.OwnerID {
			return empty, rmdField("accountIds", i, "", fmt.Sprintf("investment account %q belongs to owner %q, not %q", id, acctOwner, q.OwnerID))
		}
		if resolvedOwner != "" && acctOwner != resolvedOwner {
			return empty, rmdField("accountIds", i, "", fmt.Sprintf("investment account %q belongs to owner %q, which conflicts with owner %q", id, acctOwner, resolvedOwner))
		}
		resolvedOwner = acctOwner

		history, err := readValuations(tx, id)
		if err != nil {
			return empty, err
		}
		snap, found := valuationAsOf(history, priorDec31)
		if !found || snap.Account.AsOf != priorDec31 {
			return empty, rmdField("accountIds", i, "", fmt.Sprintf("investment account %q has no statement valuation as of %s", id, priorDec31))
		}
		bal, known := snap.Account.Balance.Value()
		if !known {
			return empty, rmdField("accountIds", i, "", fmt.Sprintf("investment account %q has an unknown balance as of %s", id, priorDec31))
		}
		if bal.Cents() < 0 {
			return empty, rmdField("accountIds", i, "", fmt.Sprintf("investment account %q has a negative balance as of %s", id, priorDec31))
		}
		pretaxCents := bal.Cents()
		if snap.Account.DesignatedRothBalance != nil {
			rothCents := snap.Account.DesignatedRothBalance.Cents()
			if rothCents < 0 || rothCents > pretaxCents {
				return empty, rmdField("accountIds", i, "", fmt.Sprintf("investment account %q has an invalid designated Roth balance as of %s", id, priorDec31))
			}
			pretaxCents -= rothCents
		}
		savedInv = append(savedInv, rmdSavedInventoryAccount{
			id:                id,
			invKind:           current.Account.Kind,
			rmdType:           rmdType,
			owner:             acctOwner,
			priorBalanceCents: pretaxCents,
			reqIdx:            i,
		})
	}

	var (
		resolvedAccounts    []rmdResolvedAccount
		scenarioUnsupported []RMDScheduleUnsupportedElection
		seenScenarioCode    = make(map[string]bool)
	)
	addScenarioUnsupported := func(code string) {
		if seenScenarioCode[code] {
			return
		}
		seenScenarioCode[code] = true
		scenarioUnsupported = append(scenarioUnsupported, RMDScheduleUnsupportedElection{
			Code:    code,
			Pointer: "/scenarioId",
			Message: rmdScheduleSpecialMessages[code],
		})
	}

	if hasScenario {
		iraByID := make(map[string]HouseholdIRA)
		rothByID := make(map[string]HouseholdRothIRA)
		benefitByID := make(map[string]BenefitAccount)
		if plan.HouseholdRMD != nil {
			for _, ira := range plan.HouseholdRMD.Accounts {
				if ira.ID != nil && strings.TrimSpace(*ira.ID) != "" {
					id := *ira.ID
					if _, dup := iraByID[id]; dup {
						return empty, contractjson.At("scenarioId", fmt.Errorf("scenario contains duplicate traditional IRA id %q", id))
					}
					iraByID[id] = ira
				}
			}
			for _, roth := range plan.HouseholdRMD.RothAccounts {
				if strings.TrimSpace(roth.ID) != "" {
					rothByID[roth.ID] = roth
				}
			}
		}
		if plan.HouseholdBenefits != nil {
			for _, ba := range plan.HouseholdBenefits.Accounts {
				if strings.TrimSpace(ba.ID) != "" {
					if _, dup := benefitByID[ba.ID]; dup {
						return empty, contractjson.At("scenarioId", fmt.Errorf("scenario contains duplicate benefit account id %q", ba.ID))
					}
					benefitByID[ba.ID] = ba
				}
			}
		}

		if len(savedInv) > 0 {
			// scenarioId + accountIds: accountIds define selected accounts & authoritative prior-Dec-31 balances.
			for _, inv := range savedInv {
				ira, hasIRA := iraByID[inv.id]
				ba, hasBenefit := benefitByID[inv.id]
				_, hasRoth := rothByID[inv.id]

				matches := 0
				if hasIRA {
					matches++
				}
				if hasBenefit {
					matches++
				}
				if hasRoth {
					matches++
				}
				if matches > 1 {
					return empty, contractjson.At("scenarioId", fmt.Errorf("scenario defines multiple account types with id %q", inv.id))
				}

				acct := rmdResolvedAccount{
					id:                inv.id,
					acctType:          inv.rmdType,
					hasBalance:        true,
					priorBalanceCents: inv.priorBalanceCents,
					inlineIdx:         -1,
					errorPointer:      fmt.Sprintf("/accountIds/%d", inv.reqIdx),
					spousePointer:     "/scenarioId",
				}
				switch {
				case hasIRA:
					if inv.invKind != "traditional-ira" {
						return empty, rmdField("accountIds", inv.reqIdx, "", fmt.Sprintf("investment account %q has kind %q, conflicting with traditional IRA in scenario %q", inv.id, inv.invKind, q.ScenarioID))
					}
					if ira.OwnerID == nil || *ira.OwnerID != inv.owner {
						return empty, rmdField("accountIds", inv.reqIdx, "", fmt.Sprintf("investment account %q owner %q conflicts with traditional IRA owner in scenario %q", inv.id, inv.owner, q.ScenarioID))
					}
					bps, err := scenarioAnnualReturnToBps(ira.AnnualReturn)
					if err != nil {
						return empty, contractjson.At("scenarioId", err)
					}
					acct.annualReturnBps = bps
					spouseDOB, err := applyScenarioIRAGuardrails(ira, lastCalendarYear, addScenarioUnsupported)
					if err != nil {
						return empty, contractjson.At("scenarioId", err)
					}
					acct.soleSpouseBirthDate = spouseDOB
					acct.deferFirstRmd = ira.DeferFirstRMD
				case hasBenefit:
					if ba.Kind != HouseholdBenefitsAccountsKindKind401K || inv.invKind != "401k" {
						return empty, rmdField("accountIds", inv.reqIdx, "", fmt.Sprintf("investment account %q has kind %q, conflicting with %q account in scenario %q", inv.id, inv.invKind, ba.Kind, q.ScenarioID))
					}
					if ba.OwnerID != inv.owner {
						return empty, rmdField("accountIds", inv.reqIdx, "", fmt.Sprintf("investment account %q owner %q conflicts with scenario account owner %q", inv.id, inv.owner, ba.OwnerID))
					}
					bps, err := scenarioAnnualReturnToBps(ba.AnnualReturn)
					if err != nil {
						return empty, contractjson.At("scenarioId", err)
					}
					acct.annualReturnBps = bps
					applyScenario401kGuardrails(ba, addScenarioUnsupported)
				case hasRoth:
					return empty, rmdField("accountIds", inv.reqIdx, "", fmt.Sprintf("investment account %q has kind %q, conflicting with Roth IRA in scenario %q", inv.id, inv.invKind, q.ScenarioID))
				}
				resolvedAccounts = append(resolvedAccounts, acct)
			}
		} else {
			// scenarioId only: resolve eligible retirement accounts from householdRmd then householdBenefits (401k).
			type scenarioEntry struct {
				fromRMD      bool
				fromBenefits bool
				ownerID      string
				ira          HouseholdIRA
				ba           BenefitAccount
			}
			var all []scenarioEntry
			if plan.HouseholdRMD != nil {
				for _, ira := range plan.HouseholdRMD.Accounts {
					owner := ""
					if ira.OwnerID != nil {
						owner = *ira.OwnerID
					}
					all = append(all, scenarioEntry{fromRMD: true, ownerID: owner, ira: ira})
				}
			}
			if plan.HouseholdBenefits != nil {
				for _, ba := range plan.HouseholdBenefits.Accounts {
					if ba.Kind != HouseholdBenefitsAccountsKindKind401K {
						continue
					}
					all = append(all, scenarioEntry{fromBenefits: true, ownerID: ba.OwnerID, ba: ba})
				}
			}
			if len(all) == 0 {
				return empty, contractjson.At("scenarioId", fmt.Errorf("scenario %q contains no eligible retirement accounts", q.ScenarioID))
			}

			var selected []scenarioEntry
			if q.OwnerID != "" {
				for _, e := range all {
					if e.ownerID == q.OwnerID {
						selected = append(selected, e)
					}
				}
				if len(selected) == 0 {
					return empty, contractjson.At("ownerId", fmt.Errorf("scenario %q contains no eligible retirement accounts for owner %q", q.ScenarioID, q.OwnerID))
				}
				resolvedOwner = q.OwnerID
			} else {
				owners := make(map[string]struct{})
				for _, e := range all {
					owners[e.ownerID] = struct{}{}
				}
				if len(owners) > 1 {
					return empty, contractjson.At("scenarioId", fmt.Errorf("scenario %q contains eligible retirement accounts for multiple owners; specify ownerId or accountIds", q.ScenarioID))
				}
				selected = all
				resolvedOwner = all[0].ownerID
			}

			usedRMD := false
			usedBenefits := false
			for _, e := range selected {
				if e.fromRMD {
					usedRMD = true
				}
				if e.fromBenefits {
					usedBenefits = true
				}
			}
			if usedRMD && int(plan.HouseholdRMD.FirstCalendarYear) != q.FirstCalendarYear {
				return empty, contractjson.At("firstCalendarYear", fmt.Errorf("firstCalendarYear %d does not match scenario householdRmd.firstCalendarYear %d", q.FirstCalendarYear, plan.HouseholdRMD.FirstCalendarYear))
			}
			if usedBenefits && int(plan.HouseholdBenefits.FirstCalendarYear) != q.FirstCalendarYear {
				return empty, contractjson.At("firstCalendarYear", fmt.Errorf("firstCalendarYear %d does not match scenario householdBenefits.firstCalendarYear %d", q.FirstCalendarYear, plan.HouseholdBenefits.FirstCalendarYear))
			}

			seenScenarioAcctID := make(map[string]struct{}, len(selected))
			for _, e := range selected {
				if e.fromRMD {
					if e.ira.ID == nil || strings.TrimSpace(*e.ira.ID) == "" {
						return empty, contractjson.At("scenarioId", errors.New("scenario traditional IRA is missing an account id"))
					}
					id := *e.ira.ID
					if _, dup := seenScenarioAcctID[id]; dup {
						return empty, contractjson.At("scenarioId", fmt.Errorf("scenario contains duplicate retirement account id %q", id))
					}
					seenScenarioAcctID[id] = struct{}{}
					bps, err := scenarioAnnualReturnToBps(e.ira.AnnualReturn)
					if err != nil {
						return empty, contractjson.At("scenarioId", err)
					}
					spouseDOB, err := applyScenarioIRAGuardrails(e.ira, lastCalendarYear, addScenarioUnsupported)
					if err != nil {
						return empty, contractjson.At("scenarioId", err)
					}
					resolvedAccounts = append(resolvedAccounts, rmdResolvedAccount{
						id:                  id,
						acctType:            RMDAccountTraditionalIRA,
						hasBalance:          true,
						priorBalanceCents:   e.ira.PriorDecemberBalance.cents,
						annualReturnBps:     bps,
						soleSpouseBirthDate: spouseDOB,
						deferFirstRmd:       e.ira.DeferFirstRMD,
						inlineIdx:           -1,
						errorPointer:        "/scenarioId",
						spousePointer:       "/scenarioId",
					})
				} else {
					id := e.ba.ID
					if strings.TrimSpace(id) == "" {
						return empty, contractjson.At("scenarioId", errors.New("scenario 401(k) account is missing an account id"))
					}
					if _, dup := seenScenarioAcctID[id]; dup {
						return empty, contractjson.At("scenarioId", fmt.Errorf("scenario contains duplicate retirement account id %q", id))
					}
					seenScenarioAcctID[id] = struct{}{}
					bps, err := scenarioAnnualReturnToBps(e.ba.AnnualReturn)
					if err != nil {
						return empty, contractjson.At("scenarioId", err)
					}
					pretaxCents := e.ba.OpeningBalance.cents
					if e.ba.DesignatedRoth != nil {
						rothCents := e.ba.DesignatedRoth.OpeningBalance.cents
						if rothCents < 0 || rothCents > pretaxCents {
							return empty, contractjson.At("scenarioId", fmt.Errorf("scenario 401(k) %q has an invalid designatedRoth openingBalance", id))
						}
						pretaxCents -= rothCents
					}
					applyScenario401kGuardrails(e.ba, addScenarioUnsupported)
					resolvedAccounts = append(resolvedAccounts, rmdResolvedAccount{
						id:                id,
						acctType:          RMDAccountWorkplacePretax,
						hasBalance:        true,
						priorBalanceCents: pretaxCents,
						annualReturnBps:   bps,
						inlineIdx:         -1,
						errorPointer:      "/scenarioId",
					})
				}
			}
		}
	} else {
		// accountIds only (no scenarioId)
		for _, inv := range savedInv {
			resolvedAccounts = append(resolvedAccounts, rmdResolvedAccount{
				id:                inv.id,
				acctType:          inv.rmdType,
				hasBalance:        true,
				priorBalanceCents: inv.priorBalanceCents,
				inlineIdx:         -1,
				errorPointer:      fmt.Sprintf("/accountIds/%d", inv.reqIdx),
			})
		}
	}

	// Resolve owner birth date.
	ownerBirth := callerBirth
	ownerBirthPointer := "/ownerBirthDate"
	if hasScenario {
		var err error
		ownerBirth, ownerBirthPointer, err = resolveScenarioOwnerBirthDate(plan, resolvedOwner, q.OwnerBirthDate, callerBirth)
		if err != nil {
			return empty, err
		}
	}

	// Append inline accounts after saved accounts.
	for j, a := range q.Accounts {
		ra := rmdResolvedAccount{
			id:                  a.ID,
			acctType:            a.Type,
			annualReturnBps:     a.AnnualReturnBps,
			soleSpouseBirthDate: a.SoleSpouseBirthDate,
			deferFirstRmd:       a.DeferFirstRMD,
			inlineIdx:           j,
		}
		if a.PriorDecemberBalance != nil {
			ra.hasBalance = true
			ra.priorBalanceCents = a.PriorDecemberBalance.cents
		}
		resolvedAccounts = append(resolvedAccounts, ra)
	}

	// Build set of resolved traditional_ira account IDs for saved QCD filtering.
	resolvedTraditionalIRA := make(map[string]bool, len(resolvedAccounts))
	for _, a := range resolvedAccounts {
		if a.acctType == RMDAccountTraditionalIRA {
			resolvedTraditionalIRA[a.id] = true
		}
	}

	// Resolve QCD elections according to includeSavedQcds truth table.
	var resolvedQCDs []rmdResolvedQCD
	if hasScenario {
		loadSaved := len(q.QCDElections) == 0
		if q.IncludeSavedQCDs != nil {
			loadSaved = *q.IncludeSavedQCDs
		}
		if loadSaved && plan.HouseholdRMD != nil {
			for _, qcd := range plan.HouseholdRMD.QualifiedCharitableDistributions {
				if qcd.OwnerID != resolvedOwner {
					continue
				}
				if !resolvedTraditionalIRA[qcd.SourceID] {
					continue
				}
				transferDate, ok := parseGregorianDate(qcd.Date)
				if !ok {
					return empty, contractjson.At("scenarioId", fmt.Errorf("saved QCD %q has invalid date %q", qcd.ID, qcd.Date))
				}
				if transferDate.Year() < q.FirstCalendarYear || transferDate.Year() > lastCalendarYear {
					continue
				}
				resolvedQCDs = append(resolvedQCDs, rmdResolvedQCD{
					accountID:     qcd.SourceID,
					date:          qcd.Date,
					hasAmount:     true,
					amountCents:   qcd.Amount.cents,
					qualification: string(qcd.Qualification),
					inlineIdx:     -1,
					errorPointer:  "/scenarioId",
				})
			}
		}
	}

	// Append inline QCD elections after saved scenario QCDs.
	for j, g := range q.QCDElections {
		rg := rmdResolvedQCD{
			accountID:     g.AccountID,
			date:          g.Date,
			qualification: g.Qualification,
			inlineIdx:     j,
		}
		if g.Amount != nil {
			rg.hasAmount = true
			rg.amountCents = g.Amount.cents
		}
		resolvedQCDs = append(resolvedQCDs, rg)
	}

	return rmdScheduleResolvedInput{
		ownerBirth:           ownerBirth,
		ownerBirthPointer:    ownerBirthPointer,
		firstCalendarYear:    q.FirstCalendarYear,
		years:                q.Years,
		accounts:             resolvedAccounts,
		qcds:                 resolvedQCDs,
		iraRmdMode:           q.IRARMDMode,
		iraFundingOrder:      q.IRAFundingOrder,
		deferFirstRmd:        q.DeferFirstRMD,
		actualDistributions:  q.ActualDistributions,
		specialCircumstances: q.SpecialCircumstances,
		scenarioUnsupported:  scenarioUnsupported,
	}, nil
}

func inventoryKindToRMDAccountType(kind string) (string, bool) {
	switch kind {
	case "traditional-ira":
		return RMDAccountTraditionalIRA, true
	case "401k", "403b", "457b":
		return RMDAccountWorkplacePretax, true
	default:
		return "", false
	}
}

func scenarioAnnualReturnToBps(r float64) (int, error) {
	if math.IsNaN(r) || math.IsInf(r, 0) {
		return 0, errors.New("scenario annualReturn must be a finite rate between -1.0 and 1.0")
	}
	scaled := r * 10000
	rounded := math.Round(scaled)
	if math.Abs(scaled-rounded) > 1e-6 {
		return 0, fmt.Errorf("scenario annualReturn %v has sub-basis-point precision; supply whole basis points", r)
	}
	bps := int(rounded)
	if bps < -10000 || bps > 10000 {
		return 0, fmt.Errorf("scenario annualReturn %v must be between -1.0 and 1.0", r)
	}
	return bps, nil
}

func applyScenarioIRAGuardrails(ira HouseholdIRA, lastCalendarYear int, addUnsupported func(string)) (string, error) {
	if ira.OpeningNondeductibleBasis != nil && ira.OpeningNondeductibleBasis.cents > 0 {
		addUnsupported("mixed_ira_basis")
	}
	var spouseDOB string
	if ira.Beneficiary != nil && ira.Beneficiary.Designation == RMDBeneficiaryDesignationSoleSpouse {
		if ira.Beneficiary.SpouseBirthDate == nil || *ira.Beneficiary.SpouseBirthDate == "" {
			return "", errors.New("scenario sole_spouse beneficiary is missing spouseBirthDate")
		}
		spouseDOB = *ira.Beneficiary.SpouseBirthDate
		if ira.Beneficiary.ThroughYear != nil && int(*ira.Beneficiary.ThroughYear) < lastCalendarYear {
			addUnsupported("beneficiary_change")
		}
	}
	return spouseDOB, nil
}

func applyScenario401kGuardrails(ba BenefitAccount, addUnsupported func(string)) {
	if ba.Employment != nil && *ba.Employment == HouseholdBenefitsAccountsEmploymentKindCurrent &&
		ba.StillWorkingDeferral != nil && *ba.StillWorkingDeferral {
		addUnsupported("still_working_deferral")
	}
}

func resolveScenarioOwnerBirthDate(plan Plan, ownerID, callerDOBStr string, callerDOB time.Time) (time.Time, string, error) {
	var (
		hasIRABirthYear bool
		iraBirthYear    int
		hasOtherOwners  bool
	)
	if plan.HouseholdRMD != nil {
		for _, ira := range plan.HouseholdRMD.Accounts {
			iraOwner := ""
			if ira.OwnerID != nil {
				iraOwner = *ira.OwnerID
			}
			if iraOwner != ownerID {
				hasOtherOwners = true
				continue
			}
			by := int(ira.BirthYear)
			if hasIRABirthYear && by != iraBirthYear {
				return time.Time{}, "", contractjson.At("scenarioId", fmt.Errorf("scenario stores contradictory birth years (%d and %d) for owner %q", iraBirthYear, by, ownerID))
			}
			hasIRABirthYear = true
			iraBirthYear = by
		}
	}

	var (
		explicitDOBStr string
		explicitDOB    time.Time
	)
	recordExplicitDOB := func(raw string) error {
		d, ok := parseGregorianDate(raw)
		if !ok {
			return contractjson.At("scenarioId", fmt.Errorf("scenario stores invalid birth date %q for owner %q", raw, ownerID))
		}
		if explicitDOBStr != "" && raw != explicitDOBStr {
			return contractjson.At("scenarioId", fmt.Errorf("scenario stores contradictory birth dates (%s and %s) for owner %q", explicitDOBStr, raw, ownerID))
		}
		if hasIRABirthYear && d.Year() != iraBirthYear {
			return contractjson.At("scenarioId", fmt.Errorf("scenario birth date %s disagrees with IRA birthYear %d for owner %q", raw, iraBirthYear, ownerID))
		}
		explicitDOBStr = raw
		explicitDOB = d
		return nil
	}

	if plan.HouseholdBenefits != nil {
		for _, ba := range plan.HouseholdBenefits.Accounts {
			if ba.OwnerID != ownerID {
				hasOtherOwners = true
				continue
			}
			if ba.BirthDate != "" {
				if err := recordExplicitDOB(ba.BirthDate); err != nil {
					return time.Time{}, "", err
				}
			}
		}
	}
	if plan.HouseholdRMD != nil {
		for _, qcd := range plan.HouseholdRMD.QualifiedCharitableDistributions {
			if qcd.OwnerID != ownerID {
				continue
			}
			if qcd.OwnerBirthDate != "" {
				if err := recordExplicitDOB(qcd.OwnerBirthDate); err != nil {
					return time.Time{}, "", err
				}
			}
		}
	}

	// Fallback: SeniorDeductions.TaxpayerBirthDates only when unambiguous.
	var (
		fallbackDOBStr string
		fallbackDOB    time.Time
	)
	if explicitDOBStr == "" && plan.HouseholdRMD != nil && plan.HouseholdRMD.SeniorDeductions != nil {
		dates := plan.HouseholdRMD.SeniorDeductions.TaxpayerBirthDates
		if len(dates) == 1 {
			if d, ok := parseGregorianDate(dates[0]); ok {
				if (hasIRABirthYear && d.Year() == iraBirthYear) || (!hasIRABirthYear && !hasOtherOwners) {
					fallbackDOBStr = dates[0]
					fallbackDOB = d
				}
			}
		} else if len(dates) > 1 && hasIRABirthYear {
			var matchedStr string
			var matched time.Time
			count := 0
			for _, raw := range dates {
				d, ok := parseGregorianDate(raw)
				if !ok {
					continue
				}
				if d.Year() == iraBirthYear {
					matchedStr = raw
					matched = d
					count++
				}
			}
			if count == 1 {
				fallbackDOBStr = matchedStr
				fallbackDOB = matched
			}
		}
	}

	if callerDOBStr != "" {
		if hasIRABirthYear && callerDOB.Year() != iraBirthYear {
			return time.Time{}, "", contractjson.At("ownerBirthDate", fmt.Errorf("ownerBirthDate year %d disagrees with scenario birthYear %d", callerDOB.Year(), iraBirthYear))
		}
		if explicitDOBStr != "" && callerDOBStr != explicitDOBStr {
			return time.Time{}, "", contractjson.At("ownerBirthDate", fmt.Errorf("ownerBirthDate %s disagrees with scenario birth date %s", callerDOBStr, explicitDOBStr))
		}
		return callerDOB, "/ownerBirthDate", nil
	}

	if explicitDOBStr != "" {
		return explicitDOB, "/scenarioId", nil
	}
	if fallbackDOBStr != "" {
		return fallbackDOB, "/scenarioId", nil
	}
	return time.Time{}, "", contractjson.At("ownerBirthDate", errors.New("ownerBirthDate is required when the scenario does not store an exact YYYY-MM-DD birth date for this owner"))
}

// decodeStoredPlanForRMDSchedule decodes a stored scenario using decodeStoredPlan.
// If the stored scenario contains saved QCD entries from a historical or future
// tax-year edition outside the Invest engine's 2026 validation window, it still
// validates the rest of the plan via decodeStoredPlan and preserves those QCD
// records so CompareRMDSchedule can skip historical years and report
// status="unsupported" (code="qcd_year_unsupported") for in-horizon non-2026 years.
func decodeStoredPlanForRMDSchedule(input json.RawMessage) (Plan, error) {
	plan, err := decodeStoredPlan(input)
	if err == nil {
		return plan, nil
	}
	if !strings.Contains(err.Error(), "qualifiedCharitableDistributions") {
		return Plan{}, err
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(input, &root) != nil {
		return Plan{}, err
	}
	rawRMD, ok := root["householdRmd"]
	if !ok {
		return Plan{}, err
	}
	var rmdObj map[string]json.RawMessage
	if json.Unmarshal(rawRMD, &rmdObj) != nil {
		return Plan{}, err
	}
	rawQCDs, ok := rmdObj["qualifiedCharitableDistributions"]
	if !ok {
		return Plan{}, err
	}
	var engineQCDs []struct {
		ID             string      `json:"id"`
		SourceID       string      `json:"sourceId"`
		OwnerID        string      `json:"ownerId"`
		OwnerBirthDate string      `json:"ownerBirthDate"`
		Date           string      `json:"date"`
		Recipient      string      `json:"recipient"`
		Amount         json.Number `json:"amount"`
		Qualification  string      `json:"qualification"`
	}
	dec := json.NewDecoder(bytes.NewReader(rawQCDs))
	dec.UseNumber()
	if dec.Decode(&engineQCDs) != nil {
		return Plan{}, err
	}
	delete(rmdObj, "qualifiedCharitableDistributions")
	strippedRMD, mErr := json.Marshal(rmdObj)
	if mErr != nil {
		return Plan{}, err
	}
	root["householdRmd"] = strippedRMD
	strippedInput, mErr := json.Marshal(root)
	if mErr != nil {
		return Plan{}, err
	}
	plan, stripErr := decodeStoredPlan(strippedInput)
	if stripErr != nil || plan.HouseholdRMD == nil {
		return Plan{}, err
	}
	parsed := make([]QualifiedCharitableDistribution, 0, len(engineQCDs))
	for _, g := range engineQCDs {
		amt, pErr := ParseUSD(g.Amount.String())
		if pErr != nil {
			return Plan{}, err
		}
		parsed = append(parsed, QualifiedCharitableDistribution{
			ID:             g.ID,
			SourceID:       g.SourceID,
			OwnerID:        g.OwnerID,
			OwnerBirthDate: g.OwnerBirthDate,
			Date:           g.Date,
			Recipient:      g.Recipient,
			Amount:         amt,
			Qualification:  HouseholdRMDQualifiedCharitableDistributionsQualificationKind(g.Qualification),
		})
	}
	plan.HouseholdRMD.QualifiedCharitableDistributions = parsed
	return plan, nil
}
