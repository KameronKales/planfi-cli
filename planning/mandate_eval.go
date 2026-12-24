package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// EvaluateMandate deterministically evaluates all five canonical
// HouseholdMandate policy rules (cash_reserve, monthly_invest_target,
// allocation_targets, max_single_stock, umbrella_coverage) inside one read-only
// h.db.View snapshot as of req.AsOf.
//
// It resolves the active HouseholdMandate bi-temporally via readMandateAsOfTx
// (returning ErrNotFound if no active mandate existed as of req.AsOf), computes
// the household SnapshotDigest, scores exact-cent and exact-bps variances and
// materiality flags without mutating any store row, and returns all five rules
// in fixed canonical order.
func (h *Household) EvaluateMandate(
	ctx context.Context,
	req EvaluateMandateRequest,
) (EvaluateMandateResult, error) {
	canon, err := req.Canonical()
	if err != nil {
		return EvaluateMandateResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (EvaluateMandateResult, error) {
		return evaluateMandateWithPathTx(ctx, tx, h.path, canon)
	})
}

func evaluateMandateTx(
	ctx context.Context,
	tx household.Reader,
	req EvaluateMandateRequest,
) (EvaluateMandateResult, error) {
	return evaluateMandateWithPathTx(ctx, tx, "", req)
}

func evaluateMandateWithPathTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	req EvaluateMandateRequest,
) (EvaluateMandateResult, error) {
	if err := ctx.Err(); err != nil {
		return EvaluateMandateResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return EvaluateMandateResult{}, err
	}

	mandateEnv, ok, err := readMandateAsOfTx(tx, canon.AsOf)
	if err != nil {
		return EvaluateMandateResult{}, err
	}
	if !ok {
		return EvaluateMandateResult{}, errNotFound(fmt.Sprintf("household mandate not found as of %s", canon.AsOf))
	}
	mandate := mandateEnv.Payload

	state, err := stateSummaryTx(tx)
	if err != nil {
		return EvaluateMandateResult{}, err
	}

	var (
		currencyReport HouseholdCurrencyReport
		budgetPlan     budget.Plan
		activePolicies []InsurancePolicy
	)
	needCurrencyReport := canon.LiquidCashOverrideUSD == nil ||
		(mandate.MinUmbrellaCoverageRatioBps > 0 && canon.NetWorthOverrideUSD == nil)
	if needCurrencyReport {
		currencyReport, budgetPlan, err = buildRiskCurrencyReportTx(ctx, tx, canon.AsOf)
		if err != nil {
			return EvaluateMandateResult{}, err
		}
	}
	if mandate.MinUmbrellaCoverageRatioBps > 0 {
		_, activePolicies, _, err = loadRiskPoliciesAsOfTx(tx, canon.AsOf)
		if err != nil {
			return EvaluateMandateResult{}, err
		}
	}

	month := canon.EffectiveMonth()

	cashRule, err := evaluateMandateCashReserveRule(canon, mandate, currencyReport, budgetPlan)
	if err != nil {
		return EvaluateMandateResult{}, err
	}

	investRule, err := evaluateMandateMonthlyInvestRule(tx, canon, month, mandate)
	if err != nil {
		return EvaluateMandateResult{}, err
	}

	allocRule, err := evaluateMandateAllocationRule(tx, canon, mandate)
	if err != nil {
		return EvaluateMandateResult{}, err
	}

	stockRule, err := evaluateMandateMaxSingleStockRule(tx, canon, mandate)
	if err != nil {
		return EvaluateMandateResult{}, err
	}

	umbrellaRule, err := evaluateMandateUmbrellaRule(tx, canon, mandate, activePolicies, currencyReport)
	if err != nil {
		return EvaluateMandateResult{}, err
	}

	rules := []MandateRuleEvaluation{
		cashRule,
		investRule,
		allocRule,
		stockRule,
		umbrellaRule,
	}
	summary, overallStatus, complete, err := summarizeMandateRules(rules)
	if err != nil {
		return EvaluateMandateResult{}, err
	}

	taxPriority := slices.Clone(mandate.TaxPriorityOrder)
	if taxPriority == nil {
		taxPriority = []string{}
	}
	familyPriorities := slices.Clone(mandate.FamilyPriorities)
	if familyPriorities == nil {
		familyPriorities = []string{}
	}

	goalAlignment, err := evaluateMandateGoalAlignmentTx(ctx, tx, dbPath, canon, mandate)
	if err != nil {
		return EvaluateMandateResult{}, err
	}

	return EvaluateMandateResult{
		AsOf:                canon.AsOf,
		Month:               month,
		SnapshotDigest:      state.Digest,
		MandateRevision:     mandateEnv.Revision,
		MandateEffectiveAt:  mandateEnv.EffectiveAt,
		AlertMaterialityUSD: mandate.AlertMaterialityUSD,
		TaxPriorityOrder:    taxPriority,
		FamilyPriorities:    familyPriorities,
		OverallStatus:       overallStatus,
		Complete:            complete,
		Summary:             summary,
		Rules:               rules,
		GoalAlignment:       goalAlignment,
	}, nil
}

func evaluateMandateCashReserveRule(
	canon EvaluateMandateRequest,
	mandate HouseholdMandate,
	currencyReport HouseholdCurrencyReport,
	budgetPlan budget.Plan,
) (MandateRuleEvaluation, error) {
	var (
		observedCents int64
		known         bool
		missingReason string
		err           error
	)
	if canon.LiquidCashOverrideUSD != nil {
		observedCents = canon.LiquidCashOverrideUSD.Cents()
		known = true
	} else {
		observedCents, known, missingReason, err = resolveRiskLiquidDepositCash(currencyReport, budgetPlan)
		if err != nil {
			return MandateRuleEvaluation{}, err
		}
	}

	if !known {
		msg := fmt.Sprintf("liquid deposit cash is unavailable as of %s (%s)", canon.AsOf, missingReason)
		return MandateRuleEvaluation{
			RuleID:     MandateRuleCashReserve,
			Status:     MandateStatusIncomplete,
			Material:   false,
			SubjectRef: "household",
			Message:    msg,
			Diagnostics: []MandateRuleDiagnostic{{
				Code:       "missing_liquid_cash",
				SubjectRef: "household",
				Message:    msg,
			}},
		}, nil
	}

	floorCents := mandate.CashReserveFloor.Cents()
	targetCents := mandate.CashReserveTarget.Cents()
	matCents := mandate.AlertMaterialityUSD.Cents()

	switch {
	case observedCents < floorCents:
		varianceCents, err := checkedSub64(observedCents, floorCents)
		if err != nil {
			return MandateRuleEvaluation{}, err
		}
		secVarianceCents, err := checkedSub64(observedCents, targetCents)
		if err != nil {
			return MandateRuleEvaluation{}, err
		}
		secBal := KnownBalance(USDFromCents(secVarianceCents))
		return MandateRuleEvaluation{
			RuleID:               MandateRuleCashReserve,
			Status:               MandateStatusBreach,
			Material:             isMaterialMandateVariance(varianceCents, matCents),
			ObservedUSD:          KnownBalance(USDFromCents(observedCents)),
			TargetUSD:            KnownBalance(mandate.CashReserveFloor),
			VarianceUSD:          KnownBalance(USDFromCents(varianceCents)),
			SecondaryVarianceUSD: &secBal,
			SubjectRef:           "household",
			Message: fmt.Sprintf(
				"liquid deposit cash (%s) breaches reserve floor (%s) by %s (and is %s below reserve target %s)",
				USDFromCents(observedCents).String(),
				mandate.CashReserveFloor.String(),
				USDFromCents(-varianceCents).String(),
				USDFromCents(-secVarianceCents).String(),
				mandate.CashReserveTarget.String(),
			),
			Diagnostics: []MandateRuleDiagnostic{},
		}, nil

	case observedCents < targetCents:
		varianceCents, err := checkedSub64(observedCents, targetCents)
		if err != nil {
			return MandateRuleEvaluation{}, err
		}
		return MandateRuleEvaluation{
			RuleID:      MandateRuleCashReserve,
			Status:      MandateStatusWarn,
			Material:    isMaterialMandateVariance(varianceCents, matCents),
			ObservedUSD: KnownBalance(USDFromCents(observedCents)),
			TargetUSD:   KnownBalance(mandate.CashReserveTarget),
			VarianceUSD: KnownBalance(USDFromCents(varianceCents)),
			SubjectRef:  "household",
			Message: fmt.Sprintf(
				"liquid deposit cash (%s) meets reserve floor (%s) but is %s below reserve target (%s)",
				USDFromCents(observedCents).String(),
				mandate.CashReserveFloor.String(),
				USDFromCents(-varianceCents).String(),
				mandate.CashReserveTarget.String(),
			),
			Diagnostics: []MandateRuleDiagnostic{},
		}, nil

	default:
		varianceCents, err := checkedSub64(observedCents, targetCents)
		if err != nil {
			return MandateRuleEvaluation{}, err
		}
		return MandateRuleEvaluation{
			RuleID:      MandateRuleCashReserve,
			Status:      MandateStatusPass,
			Material:    false,
			ObservedUSD: KnownBalance(USDFromCents(observedCents)),
			TargetUSD:   KnownBalance(mandate.CashReserveTarget),
			VarianceUSD: KnownBalance(USDFromCents(varianceCents)),
			SubjectRef:  "household",
			Message: fmt.Sprintf(
				"liquid deposit cash (%s) meets reserve target (%s) with %s surplus",
				USDFromCents(observedCents).String(),
				mandate.CashReserveTarget.String(),
				USDFromCents(varianceCents).String(),
			),
			Diagnostics: []MandateRuleDiagnostic{},
		}, nil
	}
}

func evaluateMandateMonthlyInvestRule(
	tx household.Reader,
	canon EvaluateMandateRequest,
	month string,
	mandate HouseholdMandate,
) (MandateRuleEvaluation, error) {
	targetCents := mandate.MonthlyInvestTarget.Cents()
	if targetCents == 0 {
		return MandateRuleEvaluation{
			RuleID:      MandateRuleMonthlyInvestTarget,
			Status:      MandateStatusNotApplicable,
			Material:    false,
			ObservedUSD: KnownBalance(USDFromCents(0)),
			TargetUSD:   KnownBalance(USDFromCents(0)),
			VarianceUSD: KnownBalance(USDFromCents(0)),
			SubjectRef:  "household",
			Message:     "monthly investment target is $0.00; rule is not applicable",
			Diagnostics: []MandateRuleDiagnostic{},
		}, nil
	}

	rows, err := storage.Scan(tx, "investflow")
	if err != nil {
		return MandateRuleEvaluation{}, err
	}
	var observedCents int64
	for _, row := range rows {
		var rec investmentFlowRecord
		if err := json.Unmarshal(row.Value, &rec); err != nil {
			return MandateRuleEvaluation{}, err
		}
		var flow InvestmentFlow
		if err := json.Unmarshal([]byte(rec.Document), &flow); err != nil {
			return MandateRuleEvaluation{}, err
		}
		if len(flow.Date) < 7 || flow.Date[:7] != month || flow.Date > canon.AsOf || flow.Kind == "in-kind" {
			continue
		}
		switch {
		case flow.FromAccount == "" && flow.ToAccount != "":
			observedCents, err = checkedAdd64(observedCents, flow.Amount.Cents())
			if err != nil {
				return MandateRuleEvaluation{}, err
			}
		case flow.FromAccount != "" && flow.ToAccount == "":
			observedCents, err = checkedSub64(observedCents, flow.Amount.Cents())
			if err != nil {
				return MandateRuleEvaluation{}, err
			}
		default:
			// Internal account-to-account transfers contribute $0.00.
		}
	}

	varianceCents, err := checkedSub64(observedCents, targetCents)
	if err != nil {
		return MandateRuleEvaluation{}, err
	}
	monthEnd, err := civilMonthEndDate(month)
	if err != nil {
		return MandateRuleEvaluation{}, err
	}
	matCents := mandate.AlertMaterialityUSD.Cents()

	var (
		status   string
		material bool
		msg      string
	)
	switch {
	case observedCents >= targetCents:
		status = MandateStatusPass
		material = false
		msg = fmt.Sprintf(
			"net external investment contributions for %s through %s (%s) meet monthly target (%s)",
			month, canon.AsOf, USDFromCents(observedCents).String(), mandate.MonthlyInvestTarget.String(),
		)
	case canon.AsOf < monthEnd:
		status = MandateStatusWarn
		material = isMaterialMandateVariance(varianceCents, matCents)
		msg = fmt.Sprintf(
			"net external investment contributions for %s through %s (%s) are %s below monthly target (%s) before month end %s",
			month, canon.AsOf, USDFromCents(observedCents).String(), USDFromCents(-varianceCents).String(), mandate.MonthlyInvestTarget.String(), monthEnd,
		)
	default:
		status = MandateStatusBreach
		material = isMaterialMandateVariance(varianceCents, matCents)
		msg = fmt.Sprintf(
			"net external investment contributions for %s through %s (%s) are %s below monthly target (%s)",
			month, canon.AsOf, USDFromCents(observedCents).String(), USDFromCents(-varianceCents).String(), mandate.MonthlyInvestTarget.String(),
		)
	}

	return MandateRuleEvaluation{
		RuleID:      MandateRuleMonthlyInvestTarget,
		Status:      status,
		Material:    material,
		ObservedUSD: KnownBalance(USDFromCents(observedCents)),
		TargetUSD:   KnownBalance(mandate.MonthlyInvestTarget),
		VarianceUSD: KnownBalance(USDFromCents(varianceCents)),
		SubjectRef:  "household",
		Message:     msg,
		Diagnostics: []MandateRuleDiagnostic{},
	}, nil
}

func evaluateMandateAllocationRule(
	tx household.Reader,
	canon EvaluateMandateRequest,
	mandate HouseholdMandate,
) (MandateRuleEvaluation, error) {
	var (
		selected []InvestmentAccountDetail
		diags    = make([]MandateRuleDiagnostic, 0)
	)

	resolveAccount := func(current InvestmentAccountDetail) error {
		revisions, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}
		d, found := valuationAsOf(revisions, canon.AsOf)
		if !found {
			if !current.Account.Archived && current.Account.AsOf == "" {
				diags = append(diags, MandateRuleDiagnostic{
					Code:       "missing_balance",
					SubjectRef: "account:" + current.Account.ID,
					Message:    fmt.Sprintf("investment account %q has an unknown balance as of %s", current.Account.ID, canon.AsOf),
				})
			}
			return nil
		}
		if d.Account.Archived {
			return nil
		}
		selected = append(selected, d)
		return nil
	}

	if len(canon.AccountIDs) > 0 {
		for i, id := range canon.AccountIDs {
			current, err := readInvestmentAccount(tx, id)
			if err != nil {
				return MandateRuleEvaluation{}, atItem("accountIds", i, err)
			}
			if err := resolveAccount(current); err != nil {
				return MandateRuleEvaluation{}, err
			}
		}
	} else {
		if err := scanInvestmentAccounts(tx, resolveAccount); err != nil {
			return MandateRuleEvaluation{}, err
		}
	}

	observedByClass := make(map[string]int64)
	var totalCents int64

	for _, d := range selected {
		balance, known := d.Account.Balance.Value()
		if !known {
			diags = append(diags, MandateRuleDiagnostic{
				Code:       "missing_balance",
				SubjectRef: "account:" + d.Account.ID,
				Message:    fmt.Sprintf("investment account %q has an unknown balance as of %s", d.Account.ID, canon.AsOf),
			})
		} else if balance.Cents() > 0 && d.HoldingsStatus == "unitemized" {
			diags = append(diags, MandateRuleDiagnostic{
				Code:       "unitemized_investment_accounts",
				SubjectRef: "account:" + d.Account.ID,
				Message:    fmt.Sprintf("investment account %q has a known balance (%s) without itemized holdings", d.Account.ID, balance.String()),
			})
		} else if balance != d.ItemizedValue {
			diags = append(diags, MandateRuleDiagnostic{
				Code:       "unitemized_investment_accounts",
				SubjectRef: "account:" + d.Account.ID,
				Message:    fmt.Sprintf("investment account %q itemized holdings (%s) do not reconcile to statement balance (%s)", d.Account.ID, d.ItemizedValue.String(), balance.String()),
			})
		}

		for _, h := range d.Account.Holdings {
			if h.Value.Cents() == 0 {
				continue
			}
			if h.AssetClass == "" {
				diags = append(diags, MandateRuleDiagnostic{
					Code:       "missing_asset_class",
					SubjectRef: "account:" + d.Account.ID + "/" + h.Name,
					Message:    fmt.Sprintf("holding %q in account %q (%s) is missing an assetClass", h.Name, d.Account.ID, h.Value.String()),
				})
				continue
			}
			cls := string(h.AssetClass)
			if !validAssetClass(cls) {
				diags = append(diags, MandateRuleDiagnostic{
					Code:       "missing_asset_class",
					SubjectRef: "account:" + d.Account.ID + "/" + h.Name,
					Message:    fmt.Sprintf("holding %q in account %q has unsupported assetClass %q", h.Name, d.Account.ID, cls),
				})
				continue
			}
			var err error
			observedByClass[cls], err = checkedAdd64(observedByClass[cls], h.Value.Cents())
			if err != nil {
				return MandateRuleEvaluation{}, err
			}
			totalCents, err = checkedAdd64(totalCents, h.Value.Cents())
			if err != nil {
				return MandateRuleEvaluation{}, err
			}
		}
	}

	sortMandateRuleDiagnostics(diags)
	if len(diags) > 0 {
		return MandateRuleEvaluation{
			RuleID:      MandateRuleAllocationTargets,
			Status:      MandateStatusIncomplete,
			Material:    false,
			SubjectRef:  "household",
			Message:     fmt.Sprintf("allocation targets cannot be fully evaluated as of %s due to %d account or holding completeness gap(s)", canon.AsOf, len(diags)),
			Diagnostics: diags,
		}, nil
	}

	if len(selected) == 0 || totalCents == 0 {
		return MandateRuleEvaluation{
			RuleID:      MandateRuleAllocationTargets,
			Status:      MandateStatusNotApplicable,
			Material:    false,
			ObservedUSD: KnownBalance(USDFromCents(0)),
			TargetUSD:   KnownBalance(USDFromCents(0)),
			VarianceUSD: KnownBalance(USDFromCents(0)),
			SubjectRef:  "household",
			Message:     fmt.Sprintf("no positive itemized investment portfolio exists as of %s; allocation targets are not applicable", canon.AsOf),
			Diagnostics: []MandateRuleDiagnostic{},
		}, nil
	}

	outcome, err := evaluateMandateAllocationBands(mandate.AllocationTargets, observedByClass, mandate.AlertMaterialityUSD.Cents())
	if err != nil {
		return MandateRuleEvaluation{}, err
	}
	w := outcome.Worst
	obsBps := w.ActualBps
	tgtBps := w.TargetBps
	varBps := w.DriftBps

	var msg string
	switch outcome.Status {
	case MandateStatusBreach:
		msg = fmt.Sprintf(
			"asset class %s is at %d bps vs target %d bps (±%d bps), breaching band with variance %s",
			w.AssetClass, w.ActualBps, w.TargetBps, w.BandBps, w.VarianceUSD.String(),
		)
	case MandateStatusWarn:
		msg = fmt.Sprintf(
			"asset class %s is at %d bps vs target %d bps (±%d bps), approaching band boundary with variance %s",
			w.AssetClass, w.ActualBps, w.TargetBps, w.BandBps, w.VarianceUSD.String(),
		)
	default:
		msg = fmt.Sprintf(
			"all asset classes are within target allocation bands (largest drift: %s at %d bps vs %d bps, variance %s)",
			w.AssetClass, w.ActualBps, w.TargetBps, w.VarianceUSD.String(),
		)
	}

	return MandateRuleEvaluation{
		RuleID:            MandateRuleAllocationTargets,
		Status:            outcome.Status,
		Material:          outcome.Material,
		ObservedUSD:       KnownBalance(w.ObservedUSD),
		TargetUSD:         KnownBalance(w.TargetUSD),
		VarianceUSD:       KnownBalance(w.VarianceUSD),
		ObservedBps:       &obsBps,
		TargetBps:         &tgtBps,
		VarianceBps:       &varBps,
		SubjectRef:        w.AssetClass,
		Message:           msg,
		AllocationDetails: outcome.Details,
		Diagnostics:       []MandateRuleDiagnostic{},
	}, nil
}

func evaluateMandateMaxSingleStockRule(
	tx household.Reader,
	canon EvaluateMandateRequest,
	mandate HouseholdMandate,
) (MandateRuleEvaluation, error) {
	capBps := mandate.MaxSingleStockBps
	riskReq := AssessHouseholdRiskRequest{
		AsOf:                      canon.AsOf,
		SymbolPrices:              canon.SymbolPrices,
		EmployerSymbols:           canon.EmployerSymbols,
		ExcludeDiversifiedSymbols: canon.ExcludeDiversifiedSymbols,
		SingleStockThresholdBps:   &capBps,
	}
	conc, concDiags, err := assessHouseholdConcentration(tx, canon.AsOf, riskReq)
	if err != nil {
		return MandateRuleEvaluation{}, err
	}

	if conc.Status == RiskStatusIncomplete {
		diags := make([]MandateRuleDiagnostic, 0, len(concDiags))
		for _, d := range concDiags {
			switch d.Code {
			case "missing_investment_balances", "missing_equity_grant_quote", "unitemized_investment_accounts":
				diags = append(diags, MandateRuleDiagnostic{
					Code:       d.Code,
					SubjectRef: d.SubjectRef,
					Message:    d.Message,
				})
			}
		}
		sortMandateRuleDiagnostics(diags)
		return MandateRuleEvaluation{
			RuleID:      MandateRuleMaxSingleStock,
			Status:      MandateStatusIncomplete,
			Material:    false,
			SubjectRef:  "household",
			Message:     fmt.Sprintf("single-stock concentration cannot be fully evaluated as of %s due to missing balances or equity quotes", canon.AsOf),
			Diagnostics: diags,
		}, nil
	}

	diags := make([]MandateRuleDiagnostic, 0)
	for _, d := range concDiags {
		if d.Code == "unitemized_investment_accounts" {
			diags = append(diags, MandateRuleDiagnostic{
				Code:       d.Code,
				SubjectRef: d.SubjectRef,
				Message:    d.Message,
			})
		}
	}
	sortMandateRuleDiagnostics(diags)

	if conc.Status == RiskStatusNotApplicable {
		return MandateRuleEvaluation{
			RuleID:      MandateRuleMaxSingleStock,
			Status:      MandateStatusNotApplicable,
			Material:    false,
			ObservedUSD: KnownBalance(USDFromCents(0)),
			TargetUSD:   KnownBalance(USDFromCents(0)),
			VarianceUSD: KnownBalance(USDFromCents(0)),
			SubjectRef:  "household",
			Message:     fmt.Sprintf("no positive portfolio positions exist as of %s; single-stock cap is not applicable", canon.AsOf),
			Diagnostics: diags,
		}, nil
	}

	var (
		worst    ConcentrationPosition
		hasWorst bool
	)
	for _, pos := range conc.Positions {
		if pos.IsDiversified || pos.ConcentrationBps == nil {
			continue
		}
		if !hasWorst || compareMandateConcentrationWorst(pos, worst) < 0 {
			worst = pos
			hasWorst = true
		}
	}
	if !hasWorst {
		return MandateRuleEvaluation{
			RuleID:      MandateRuleMaxSingleStock,
			Status:      MandateStatusNotApplicable,
			Material:    false,
			ObservedUSD: KnownBalance(USDFromCents(0)),
			TargetUSD:   KnownBalance(USDFromCents(0)),
			VarianceUSD: KnownBalance(USDFromCents(0)),
			SubjectRef:  "household",
			Message:     fmt.Sprintf("no non-diversified single-stock positions exist as of %s; single-stock cap is not applicable", canon.AsOf),
			Diagnostics: diags,
		}, nil
	}

	denominator, ok := conc.TotalPortfolioDenominatorUSD.Value()
	if !ok || denominator.Cents() <= 0 {
		return MandateRuleEvaluation{}, errors.New("concentration ready status missing positive portfolio denominator")
	}
	limitCents, err := scaleByBps(denominator.Cents(), capBps)
	if err != nil {
		return MandateRuleEvaluation{}, err
	}
	observedCents := worst.CombinedValueUSD.Cents()
	varianceCents, err := checkedSub64(observedCents, limitCents)
	if err != nil {
		return MandateRuleEvaluation{}, err
	}
	obsBps := *worst.ConcentrationBps
	tgtBps := capBps
	varBps := obsBps - tgtBps
	matCents := mandate.AlertMaterialityUSD.Cents()

	var (
		status   string
		material bool
		msg      string
	)
	switch {
	case obsBps > capBps:
		status = MandateStatusBreach
		material = varianceCents >= matCents
		msg = fmt.Sprintf(
			"single-stock position %s is %d bps (%s), breaching cap of %d bps (%s) by %s",
			worst.Symbol, obsBps, worst.CombinedValueUSD.String(), capBps, USDFromCents(limitCents).String(), USDFromCents(varianceCents).String(),
		)
	case int64(5)*int64(obsBps) >= int64(4)*int64(capBps):
		status = MandateStatusWarn
		material = observedCents >= matCents
		msg = fmt.Sprintf(
			"single-stock position %s is %d bps (%s), within warning zone (>= 80%%) of cap %d bps (%s)",
			worst.Symbol, obsBps, worst.CombinedValueUSD.String(), capBps, USDFromCents(limitCents).String(),
		)
	default:
		status = MandateStatusPass
		material = false
		msg = fmt.Sprintf(
			"largest non-diversified single-stock position %s is %d bps (%s), within cap of %d bps (%s)",
			worst.Symbol, obsBps, worst.CombinedValueUSD.String(), capBps, USDFromCents(limitCents).String(),
		)
	}

	return MandateRuleEvaluation{
		RuleID:      MandateRuleMaxSingleStock,
		Status:      status,
		Material:    material,
		ObservedUSD: KnownBalance(worst.CombinedValueUSD),
		TargetUSD:   KnownBalance(USDFromCents(limitCents)),
		VarianceUSD: KnownBalance(USDFromCents(varianceCents)),
		ObservedBps: &obsBps,
		TargetBps:   &tgtBps,
		VarianceBps: &varBps,
		SubjectRef:  worst.Symbol,
		Message:     msg,
		Diagnostics: diags,
	}, nil
}

func compareMandateConcentrationWorst(a, b ConcentrationPosition) int {
	if c := cmp.Compare(*b.ConcentrationBps, *a.ConcentrationBps); c != 0 {
		return c
	}
	if c := cmp.Compare(b.CombinedValueUSD.Cents(), a.CombinedValueUSD.Cents()); c != 0 {
		return c
	}
	return cmp.Compare(a.Symbol, b.Symbol)
}

func evaluateMandateUmbrellaRule(
	tx household.Reader,
	canon EvaluateMandateRequest,
	mandate HouseholdMandate,
	activePolicies []InsurancePolicy,
	currencyReport HouseholdCurrencyReport,
) (MandateRuleEvaluation, error) {
	targetBps := mandate.MinUmbrellaCoverageRatioBps
	if targetBps == 0 {
		return MandateRuleEvaluation{
			RuleID:      MandateRuleUmbrellaCoverage,
			Status:      MandateStatusNotApplicable,
			Material:    false,
			ObservedUSD: KnownBalance(USDFromCents(0)),
			TargetUSD:   KnownBalance(USDFromCents(0)),
			VarianceUSD: KnownBalance(USDFromCents(0)),
			SubjectRef:  "household",
			Message:     "minimum umbrella coverage ratio is 0 bps; rule is not applicable",
			Diagnostics: []MandateRuleDiagnostic{},
		}, nil
	}

	riskReq := AssessHouseholdRiskRequest{
		AsOf:                   canon.AsOf,
		RealEstateMarketValues: canon.RealEstateMarketValues,
		NetWorthOverrideUSD:    canon.NetWorthOverrideUSD,
	}
	umbrella, umbrellaDiags, err := assessHouseholdUmbrella(tx, canon.AsOf, riskReq, activePolicies, currencyReport)
	if err != nil {
		return MandateRuleEvaluation{}, err
	}

	if umbrella.Status == RiskStatusIncomplete {
		diags := make([]MandateRuleDiagnostic, 0, len(umbrellaDiags))
		for _, d := range umbrellaDiags {
			switch d.Code {
			case "missing_real_estate_valuation", "missing_net_worth_inputs":
				diags = append(diags, MandateRuleDiagnostic{
					Code:       d.Code,
					SubjectRef: d.SubjectRef,
					Message:    d.Message,
				})
			}
		}
		sortMandateRuleDiagnostics(diags)
		return MandateRuleEvaluation{
			RuleID:      MandateRuleUmbrellaCoverage,
			Status:      MandateStatusIncomplete,
			Material:    false,
			SubjectRef:  "household",
			Message:     fmt.Sprintf("umbrella coverage ratio cannot be evaluated as of %s due to incomplete household net worth inputs", canon.AsOf),
			Diagnostics: diags,
		}, nil
	}

	netWorth, ok := umbrella.NetWorthUSD.Value()
	if !ok {
		return MandateRuleEvaluation{}, errors.New("umbrella evaluation missing net worth on non-incomplete status")
	}
	netWorthCents := netWorth.Cents()
	if netWorthCents <= 0 {
		return MandateRuleEvaluation{
			RuleID:      MandateRuleUmbrellaCoverage,
			Status:      MandateStatusNotApplicable,
			Material:    false,
			ObservedUSD: KnownBalance(umbrella.UmbrellaCoverageUSD),
			TargetUSD:   KnownBalance(USDFromCents(0)),
			VarianceUSD: KnownBalance(USDFromCents(0)),
			SubjectRef:  "household",
			Message:     fmt.Sprintf("observed household net worth (%s) is not positive as of %s; umbrella coverage ratio is not applicable", netWorth.String(), canon.AsOf),
			Diagnostics: []MandateRuleDiagnostic{},
		}, nil
	}

	requiredCents, err := scaleByBps(netWorthCents, targetBps)
	if err != nil {
		return MandateRuleEvaluation{}, err
	}
	totalUmbrellaCents := umbrella.UmbrellaCoverageUSD.Cents()
	portableUmbrellaCents := umbrella.PortableUmbrellaCoverageUSD.Cents()
	employerUmbrellaCents := umbrella.EmployerSponsoredUmbrellaCoverageUSD.Cents()
	matCents := mandate.AlertMaterialityUSD.Cents()

	switch {
	case totalUmbrellaCents < requiredCents:
		varianceCents, err := checkedSub64(totalUmbrellaCents, requiredCents)
		if err != nil {
			return MandateRuleEvaluation{}, err
		}
		obsBps, err := computeRiskBps(totalUmbrellaCents, netWorthCents)
		if err != nil {
			return MandateRuleEvaluation{}, err
		}
		tgtBps := targetBps
		varBps := obsBps - tgtBps
		return MandateRuleEvaluation{
			RuleID:      MandateRuleUmbrellaCoverage,
			Status:      MandateStatusBreach,
			Material:    isMaterialMandateVariance(varianceCents, matCents),
			ObservedUSD: KnownBalance(USDFromCents(totalUmbrellaCents)),
			TargetUSD:   KnownBalance(USDFromCents(requiredCents)),
			VarianceUSD: KnownBalance(USDFromCents(varianceCents)),
			ObservedBps: &obsBps,
			TargetBps:   &tgtBps,
			VarianceBps: &varBps,
			SubjectRef:  "household",
			Message: fmt.Sprintf(
				"total umbrella coverage (%s, %d bps) is %s below required coverage (%s, %d bps of %s net worth)",
				USDFromCents(totalUmbrellaCents).String(), obsBps, USDFromCents(-varianceCents).String(),
				USDFromCents(requiredCents).String(), tgtBps, netWorth.String(),
			),
			Diagnostics: []MandateRuleDiagnostic{},
		}, nil

	case portableUmbrellaCents < requiredCents:
		varianceCents, err := checkedSub64(portableUmbrellaCents, requiredCents)
		if err != nil {
			return MandateRuleEvaluation{}, err
		}
		obsBps, err := computeRiskBps(portableUmbrellaCents, netWorthCents)
		if err != nil {
			return MandateRuleEvaluation{}, err
		}
		tgtBps := targetBps
		varBps := obsBps - tgtBps
		diagMsg := fmt.Sprintf(
			"portable umbrella coverage (%s, %d bps) is %s below required %s (%d bps); compliance currently relies on %s of employer-sponsored coverage",
			USDFromCents(portableUmbrellaCents).String(), obsBps, USDFromCents(-varianceCents).String(),
			USDFromCents(requiredCents).String(), tgtBps, USDFromCents(employerUmbrellaCents).String(),
		)
		return MandateRuleEvaluation{
			RuleID:      MandateRuleUmbrellaCoverage,
			Status:      MandateStatusWarn,
			Material:    isMaterialMandateVariance(varianceCents, matCents),
			ObservedUSD: KnownBalance(USDFromCents(portableUmbrellaCents)),
			TargetUSD:   KnownBalance(USDFromCents(requiredCents)),
			VarianceUSD: KnownBalance(USDFromCents(varianceCents)),
			ObservedBps: &obsBps,
			TargetBps:   &tgtBps,
			VarianceBps: &varBps,
			SubjectRef:  "household",
			Message:     diagMsg,
			Diagnostics: []MandateRuleDiagnostic{{
				Code:       "employer_sponsored_umbrella_dependency",
				SubjectRef: "umbrella",
				Message:    diagMsg,
			}},
		}, nil

	default:
		varianceCents, err := checkedSub64(totalUmbrellaCents, requiredCents)
		if err != nil {
			return MandateRuleEvaluation{}, err
		}
		obsBps, err := computeRiskBps(totalUmbrellaCents, netWorthCents)
		if err != nil {
			return MandateRuleEvaluation{}, err
		}
		tgtBps := targetBps
		varBps := obsBps - tgtBps
		return MandateRuleEvaluation{
			RuleID:      MandateRuleUmbrellaCoverage,
			Status:      MandateStatusPass,
			Material:    false,
			ObservedUSD: KnownBalance(USDFromCents(totalUmbrellaCents)),
			TargetUSD:   KnownBalance(USDFromCents(requiredCents)),
			VarianceUSD: KnownBalance(USDFromCents(varianceCents)),
			ObservedBps: &obsBps,
			TargetBps:   &tgtBps,
			VarianceBps: &varBps,
			SubjectRef:  "household",
			Message: fmt.Sprintf(
				"portable umbrella coverage (%s) and total umbrella coverage (%s, %d bps) meet required %s (%d bps of %s net worth)",
				USDFromCents(portableUmbrellaCents).String(), USDFromCents(totalUmbrellaCents).String(), obsBps,
				USDFromCents(requiredCents).String(), tgtBps, netWorth.String(),
			),
			Diagnostics: []MandateRuleDiagnostic{},
		}, nil
	}
}

func civilMonthEndDate(ym string) (string, error) {
	t, err := time.Parse("2006-01", ym)
	if err != nil {
		return "", contractjson.At("month", errors.New("month must be a valid YYYY-MM month"))
	}
	end := time.Date(t.Year(), t.Month()+1, 0, 0, 0, 0, 0, time.UTC)
	return end.Format(time.DateOnly), nil
}

func sortMandateRuleDiagnostics(diags []MandateRuleDiagnostic) {
	slices.SortFunc(diags, func(a, b MandateRuleDiagnostic) int {
		if c := cmp.Compare(a.Code, b.Code); c != 0 {
			return c
		}
		if c := cmp.Compare(a.SubjectRef, b.SubjectRef); c != 0 {
			return c
		}
		return cmp.Compare(a.Message, b.Message)
	})
}

func evaluateMandateGoalAlignmentTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	canon EvaluateMandateRequest,
	mandate HouseholdMandate,
) (*MandateGoalAlignmentSummary, error) {
	activeEnvs, err := listHouseholdGoalsTx(tx, ListHouseholdGoalsRequest{
		AsOf:   canon.AsOf,
		Status: GoalStatusActive,
	})
	if err != nil {
		return nil, err
	}
	if len(activeEnvs) == 0 {
		return nil, nil
	}

	goals := make([]HouseholdGoal, len(activeEnvs))
	goalIDs := make([]string, len(activeEnvs))
	for i, env := range activeEnvs {
		goals[i] = env.Payload
		goalIDs[i] = env.Payload.ID
	}
	orderedGoals := SortHouseholdGoalsByPriority(goals)
	diags := make([]MandateRuleDiagnostic, 0)

	// 1. Cross-check active emergency_reserve goals against CashReserveFloor / CashReserveTarget.
	var (
		erCount       int
		erTargetCents int64
		erAllKnown    = true
		erTargetBal   Balance
		erAlign       = MandateGoalAlignmentNotApplicable
		erVarFloor    *Balance
		erVarTarget   *Balance
	)
	for _, g := range orderedGoals {
		if g.Category != GoalCategoryEmergencyReserve {
			continue
		}
		erCount++
		amt, known := g.TargetAmount.Value()
		if !known {
			erAllKnown = false
			diags = append(diags, MandateRuleDiagnostic{
				Code:       "emergency_reserve_goal_unknown_target",
				SubjectRef: "goal:" + g.ID,
				Message:    fmt.Sprintf("active emergency_reserve goal %q has an unknown targetAmount and cannot be compared against mandate cash reserve thresholds", g.ID),
			})
			continue
		}
		if erAllKnown {
			erTargetCents, err = checkedAdd64(erTargetCents, amt.Cents())
			if err != nil {
				return nil, err
			}
		}
	}
	if erCount > 0 {
		if !erAllKnown {
			erAlign = MandateGoalAlignmentIncomplete
		} else {
			erTargetBal = KnownBalance(USDFromCents(erTargetCents))
			vfCents, err := checkedSub64(erTargetCents, mandate.CashReserveFloor.Cents())
			if err != nil {
				return nil, err
			}
			vtCents, err := checkedSub64(erTargetCents, mandate.CashReserveTarget.Cents())
			if err != nil {
				return nil, err
			}
			vf := KnownBalance(USDFromCents(vfCents))
			vt := KnownBalance(USDFromCents(vtCents))
			erVarFloor = &vf
			erVarTarget = &vt
			switch {
			case erTargetCents < mandate.CashReserveFloor.Cents():
				erAlign = MandateGoalAlignmentBelowFloor
				diags = append(diags, MandateRuleDiagnostic{
					Code:       "emergency_reserve_goal_below_floor",
					SubjectRef: "household",
					Message:    fmt.Sprintf("active emergency_reserve goal target total (%s) is %s below mandate cashReserveFloor (%s) and %s below cashReserveTarget (%s)", USDFromCents(erTargetCents).String(), USDFromCents(-vfCents).String(), mandate.CashReserveFloor.String(), USDFromCents(-vtCents).String(), mandate.CashReserveTarget.String()),
				})
			case erTargetCents < mandate.CashReserveTarget.Cents():
				erAlign = MandateGoalAlignmentBelowTarget
				diags = append(diags, MandateRuleDiagnostic{
					Code:       "emergency_reserve_goal_below_target",
					SubjectRef: "household",
					Message:    fmt.Sprintf("active emergency_reserve goal target total (%s) meets mandate cashReserveFloor (%s) but is %s below cashReserveTarget (%s)", USDFromCents(erTargetCents).String(), mandate.CashReserveFloor.String(), USDFromCents(-vtCents).String(), mandate.CashReserveTarget.String()),
				})
			default:
				erAlign = MandateGoalAlignmentAligned
			}
		}
	}

	// 2. Cross-check planned monthly investment goal contributions against MonthlyInvestTarget.
	var (
		totalPlannedCents  int64
		plannedInvestCents int64
	)
	for _, g := range orderedGoals {
		for _, src := range g.FundingSources {
			if src.PlannedMonthlyContribution == nil {
				continue
			}
			c := src.PlannedMonthlyContribution.Cents()
			totalPlannedCents, err = checkedAdd64(totalPlannedCents, c)
			if err != nil {
				return nil, err
			}
			if src.SourceKind == GoalFundingSourceInvestmentAccount {
				plannedInvestCents, err = checkedAdd64(plannedInvestCents, c)
				if err != nil {
					return nil, err
				}
			}
		}
	}
	investVarCents, err := checkedSub64(plannedInvestCents, mandate.MonthlyInvestTarget.Cents())
	if err != nil {
		return nil, err
	}
	monthlyInvestAlign := MandateGoalAlignmentNotApplicable
	if mandate.MonthlyInvestTarget.Cents() > 0 {
		if plannedInvestCents >= mandate.MonthlyInvestTarget.Cents() {
			monthlyInvestAlign = MandateGoalAlignmentAligned
		} else {
			monthlyInvestAlign = MandateGoalAlignmentBelowTarget
			diags = append(diags, MandateRuleDiagnostic{
				Code:       "planned_investment_below_monthly_target",
				SubjectRef: "household",
				Message:    fmt.Sprintf("planned monthly investment goal contributions (%s) are %s below mandate monthlyInvestTarget (%s)", USDFromCents(plannedInvestCents).String(), USDFromCents(-investVarCents).String(), mandate.MonthlyInvestTarget.String()),
			})
		}
	}

	// 3. Detect active goal conflicts (reuse evaluateGoalFeasibilityTx when a single
	// active baseline plan resolves as of asOf; otherwise check direct shared-source
	// >10000-bps overallocations across active goals).
	conflictCount := 0
	plansAsOf, err := listBaselinePlansAsOfTx(tx, canon.AsOf)
	if err != nil {
		return nil, err
	}
	if _, planErr := selectDefaultOrSoleBaselinePlan(plansAsOf, canon.AsOf); planErr == nil {
		feas, feasErr := evaluateGoalFeasibilityTx(ctx, tx, dbPath, EvaluateGoalFeasibilityRequest{
			AsOf:                   canon.AsOf,
			GoalIDs:                goalIDs,
			RealEstateMarketValues: canon.RealEstateMarketValues,
			SymbolPrices:           canon.SymbolPrices,
		})
		if feasErr != nil {
			return nil, feasErr
		}
		conflictCount = len(feas.Conflicts)
		for _, c := range feas.Conflicts {
			diags = append(diags, MandateRuleDiagnostic{
				Code:       "goal_conflict_" + string(c.Kind),
				SubjectRef: c.ResourceKey,
				Message:    c.Message,
			})
		}
	} else {
		type resourceAlloc struct {
			bps     int
			goalIDs []string
		}
		byResource := make(map[string]*resourceAlloc)
		for _, g := range orderedGoals {
			for _, src := range g.FundingSources {
				key := src.ResourceKey()
				ra := byResource[key]
				if ra == nil {
					ra = &resourceAlloc{}
					byResource[key] = ra
				}
				ra.bps += src.AllocationBps
				if !slices.Contains(ra.goalIDs, g.ID) {
					ra.goalIDs = append(ra.goalIDs, g.ID)
				}
			}
		}
		keys := make([]string, 0, len(byResource))
		for k := range byResource {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, key := range keys {
			ra := byResource[key]
			if ra.bps > HouseholdGoalMaxAllocationBps {
				conflictCount++
				diags = append(diags, MandateRuleDiagnostic{
					Code:       "goal_conflict_" + string(GoalConflictOverallocatedFundingSource),
					SubjectRef: key,
					Message:    fmt.Sprintf("funding source %s is allocated %d bps across active goals (%d bps over 10000 bps cap)", key, ra.bps, ra.bps-HouseholdGoalMaxAllocationBps),
				})
			}
		}
	}

	// 4. Cross-check active goals against mandate.TaxPriorityOrder.
	invKindByID := make(map[string]string)
	if err := scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
		history, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}
		if d, ok := valuationAsOf(history, canon.AsOf); ok {
			if !d.Account.Archived {
				invKindByID[d.Account.ID] = d.Account.Kind
			}
			return nil
		}
		if !current.Account.Archived {
			invKindByID[current.Account.ID] = current.Account.Kind
		}
		return nil
	}); err != nil {
		return nil, err
	}

	orderIdx := make(map[string]int, len(mandate.TaxPriorityOrder))
	for i, tok := range mandate.TaxPriorityOrder {
		orderIdx[tok] = i
	}
	mapInvKindToTaxToken := func(kind string) string {
		switch kind {
		case "401k", "403b", "457b":
			if _, ok := orderIdx[TaxPriority401kMatch]; ok {
				return TaxPriority401kMatch
			}
			if _, ok := orderIdx[TaxPriority401kMax]; ok {
				return TaxPriority401kMax
			}
			return TaxPriority401kMatch
		case "traditional-ira":
			if _, ok := orderIdx[TaxPriority401kMax]; ok {
				return TaxPriority401kMax
			}
			if _, ok := orderIdx[TaxPriority401kMatch]; ok {
				return TaxPriority401kMatch
			}
			return TaxPriority401kMax
		case "hsa":
			return TaxPriorityHSA
		case "roth-ira":
			return TaxPriorityRothIRA
		case "529":
			return TaxPriority529
		case "brokerage":
			return TaxPriorityTaxableBrokerage
		default:
			return ""
		}
	}

	type goalTaxEntry struct {
		goal          HouseholdGoal
		earliestIdx   int
		earliestToken string
	}
	matchedTokensSet := make(map[string]struct{})
	mappedAnyToken := false
	taxMisaligned := false
	goalEntries := make([]goalTaxEntry, 0, len(orderedGoals))

	for _, g := range orderedGoals {
		tokSet := make(map[string]struct{})
		switch g.Category {
		case GoalCategoryEmergencyReserve:
			tokSet[TaxPriorityEmergencyCash] = struct{}{}
		case GoalCategoryDebtRepayment:
			tokSet[TaxPriorityHighInterestDebt] = struct{}{}
		}
		for _, src := range g.FundingSources {
			if src.SourceKind != GoalFundingSourceInvestmentAccount {
				continue
			}
			if tok := mapInvKindToTaxToken(invKindByID[src.SourceRef]); tok != "" {
				tokSet[tok] = struct{}{}
			}
		}
		if len(tokSet) == 0 {
			continue
		}
		mappedAnyToken = true

		toks := make([]string, 0, len(tokSet))
		for tok := range tokSet {
			toks = append(toks, tok)
		}
		slices.Sort(toks)

		earliestIdx := -1
		earliestToken := ""
		for _, tok := range toks {
			idx, ok := orderIdx[tok]
			if !ok {
				taxMisaligned = true
				diags = append(diags, MandateRuleDiagnostic{
					Code:       "goal_tax_priority_unlisted",
					SubjectRef: "goal:" + g.ID,
					Message:    fmt.Sprintf("active goal %q maps to tax priority bucket %q which is not listed in mandate taxPriorityOrder", g.ID, tok),
				})
				continue
			}
			matchedTokensSet[tok] = struct{}{}
			if earliestIdx < 0 || idx < earliestIdx {
				earliestIdx = idx
				earliestToken = tok
			}
		}
		if earliestIdx >= 0 {
			goalEntries = append(goalEntries, goalTaxEntry{
				goal:          g,
				earliestIdx:   earliestIdx,
				earliestToken: earliestToken,
			})
		}
	}

	for i := 0; i < len(goalEntries); i++ {
		for j := 0; j < len(goalEntries); j++ {
			a, b := goalEntries[i], goalEntries[j]
			if a.earliestIdx < b.earliestIdx && a.goal.Priority.TierRank() > b.goal.Priority.TierRank() {
				taxMisaligned = true
				diags = append(diags, MandateRuleDiagnostic{
					Code:       "goal_tax_priority_inversion",
					SubjectRef: "goal:" + a.goal.ID,
					Message:    fmt.Sprintf("active goal %q (%s, tax bucket %q) has lower priority than goal %q (%s, tax bucket %q) despite %q preceding %q in mandate taxPriorityOrder", a.goal.ID, a.goal.Priority, a.earliestToken, b.goal.ID, b.goal.Priority, b.earliestToken, a.earliestToken, b.earliestToken),
				})
			}
		}
	}

	alignedTokens := make([]string, 0, len(matchedTokensSet))
	for _, tok := range mandate.TaxPriorityOrder {
		if _, ok := matchedTokensSet[tok]; ok {
			alignedTokens = append(alignedTokens, tok)
		}
	}

	taxAlign := MandateGoalAlignmentNotApplicable
	if mappedAnyToken {
		if taxMisaligned {
			taxAlign = MandateGoalAlignmentMisaligned
		} else {
			taxAlign = MandateGoalAlignmentAligned
		}
	}

	sortMandateRuleDiagnostics(diags)

	return &MandateGoalAlignmentSummary{
		ActiveGoalCount:                len(orderedGoals),
		EmergencyReserveGoalCount:      erCount,
		ConflictCount:                  conflictCount,
		EmergencyReserveGoalTargetUSD:  erTargetBal,
		EmergencyReserveAlignment:      erAlign,
		EmergencyReserveVarianceFloor:  erVarFloor,
		EmergencyReserveVarianceTarget: erVarTarget,
		TotalPlannedMonthlyUSD:         USDFromCents(totalPlannedCents),
		PlannedMonthlyInvestmentUSD:    USDFromCents(plannedInvestCents),
		MonthlyInvestTargetUSD:         mandate.MonthlyInvestTarget,
		MonthlyInvestVarianceUSD:       USDFromCents(investVarCents),
		MonthlyInvestAlignment:         monthlyInvestAlign,
		TaxPriorityAlignment:           taxAlign,
		AlignedTaxPriorityTokens:       alignedTokens,
		Diagnostics:                    diags,
	}, nil
}
