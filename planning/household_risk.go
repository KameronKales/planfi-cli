package planning

import (
	"context"

	"github.com/KameronKales/planfi-cli/household"
)

// AssessHouseholdRisk executes all four deterministic household risk
// diagnostics (umbrella liability gap, term-life expiry and employer-portability
// coverage gap, single-stock and employer-equity concentration, and job-loss
// emergency runway) in one read-only household store snapshot as of req.AsOf.
func (h *Household) AssessHouseholdRisk(
	ctx context.Context,
	req AssessHouseholdRiskRequest,
) (AssessHouseholdRiskResult, error) {
	canon, err := req.Canonical()
	if err != nil {
		return AssessHouseholdRiskResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (AssessHouseholdRiskResult, error) {
		return assessHouseholdRiskTx(ctx, tx, canon)
	})
}

// assessHouseholdRiskTx evaluates the complete AssessHouseholdRiskResult inside
// an existing read-only household transaction so callers such as
// OpportunityBrief can reuse one consistent store snapshot without opening a
// second transaction.
func assessHouseholdRiskTx(
	ctx context.Context,
	tx household.Reader,
	req AssessHouseholdRiskRequest,
) (AssessHouseholdRiskResult, error) {
	if err := ctx.Err(); err != nil {
		return AssessHouseholdRiskResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return AssessHouseholdRiskResult{}, err
	}

	allPoliciesAsOf, activePolicies, policySummary, err := loadRiskPoliciesAsOfTx(tx, canon.AsOf)
	if err != nil {
		return AssessHouseholdRiskResult{}, err
	}

	currencyReport, budgetPlan, err := buildRiskCurrencyReportTx(ctx, tx, canon.AsOf)
	if err != nil {
		return AssessHouseholdRiskResult{}, err
	}

	umbrella, umbrellaDiags, err := assessHouseholdUmbrella(tx, canon.AsOf, canon, activePolicies, currencyReport)
	if err != nil {
		return AssessHouseholdRiskResult{}, err
	}

	lifeAndExpiry, lifeDiags, err := assessHouseholdLifeAndExpiry(canon.AsOf, canon, allPoliciesAsOf, budgetPlan)
	if err != nil {
		return AssessHouseholdRiskResult{}, err
	}

	concentration, concDiags, err := assessHouseholdConcentration(tx, canon.AsOf, canon)
	if err != nil {
		return AssessHouseholdRiskResult{}, err
	}

	jobLossRunway, runwayDiags, err := assessHouseholdJobLossRunwayPlan(canon.AsOf, canon, activePolicies, currencyReport, budgetPlan)
	if err != nil {
		return AssessHouseholdRiskResult{}, err
	}

	diagnostics := make([]RiskDiagnostic, 0, len(umbrellaDiags)+len(lifeDiags)+len(concDiags)+len(runwayDiags))
	diagnostics = append(diagnostics, umbrellaDiags...)
	diagnostics = append(diagnostics, lifeDiags...)
	diagnostics = append(diagnostics, concDiags...)
	diagnostics = append(diagnostics, runwayDiags...)
	sortRiskDiagnostics(diagnostics)

	complete := !riskSubDiagnosticIncomplete(umbrella.Status) &&
		!riskSubDiagnosticIncomplete(lifeAndExpiry.Status) &&
		!riskSubDiagnosticIncomplete(concentration.Status) &&
		!riskSubDiagnosticIncomplete(jobLossRunway.Status)

	return AssessHouseholdRiskResult{
		AsOf:          canon.AsOf,
		Complete:      complete,
		PolicySummary: policySummary,
		Umbrella:      umbrella,
		LifeAndExpiry: lifeAndExpiry,
		Concentration: concentration,
		JobLossRunway: jobLossRunway,
		Diagnostics:   diagnostics,
	}, nil
}

func riskSubDiagnosticIncomplete(status string) bool {
	return status == RiskStatusIncomplete || status == RiskStatusInsufficientInput
}
