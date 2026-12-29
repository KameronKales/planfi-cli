package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// ProjectTaxYearPosition runs in a single read-only h.db.View snapshot to
// project an exact-cent, URI-free TaxYearPositionProjection uniting persisted
// TaxYearPosition, PrivateBusinessK1 (with prior-year capital-account
// continuity), brokerage realized lots/dividends/interest (preserving IRC
// §1223(9) inherited long-term and before_wash_sale_adjustments), HSA shoebox
// receipts, equity comp vests/ESPP purchases, real-estate property-tax escrow
// disbursements (propertySummaryTx), tax-advantaged account flows, verified
// paycheck_actuals DecisionRecords, and active tax-year DocumentRefs.
func (h *Household) ProjectTaxYearPosition(
	ctx context.Context,
	req ProjectTaxYearPositionRequest,
) (TaxYearPositionProjection, error) {
	if err := ctx.Err(); err != nil {
		return TaxYearPositionProjection{}, err
	}
	if err := req.Validate(); err != nil {
		return TaxYearPositionProjection{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (TaxYearPositionProjection, error) {
		return projectTaxYearPositionTx(ctx, tx, req.TaxYear, req.AsOf)
	})
}

// projectTaxYearPositionTx is the reusable single-snapshot projection engine
// shared by (*Household).ProjectTaxYearPosition and downstream read-only
// hydration callers inside an already-open household.Reader transaction.
func projectTaxYearPositionTx(
	ctx context.Context,
	tx household.Reader,
	taxYear int,
	asOf string,
) (TaxYearPositionProjection, error) {
	if err := ctx.Err(); err != nil {
		return TaxYearPositionProjection{}, err
	}
	if tx == nil {
		return TaxYearPositionProjection{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := (ProjectTaxYearPositionRequest{TaxYear: taxYear, AsOf: asOf}).Validate(); err != nil {
		return TaxYearPositionProjection{}, err
	}

	windowStart := fmt.Sprintf("%04d-01-01", taxYear)
	yearEnd := fmt.Sprintf("%04d-12-31", taxYear)
	activityThrough := asOf
	if activityThrough > yearEnd {
		activityThrough = yearEnd
	}
	endOfAsOfDay, err := endOfCivilUTCDay(asOf)
	if err != nil {
		return TaxYearPositionProjection{}, contractjson.At("asOf", err)
	}
	endOfActivityDay, err := endOfCivilUTCDay(activityThrough)
	if err != nil {
		return TaxYearPositionProjection{}, contractjson.At("asOf", err)
	}

	var (
		diagnostics          = make([]TaxYearDiagnostic, 0)
		missingInputs        = make([]string, 0)
		unsupported          = make([]string, 0)
		hasIntegrityMismatch bool
	)
	addDiag := func(code, severity, subjectRef, msg string) {
		diagnostics = append(diagnostics, TaxYearDiagnostic{
			Code:       code,
			Severity:   severity,
			SubjectRef: subjectRef,
			Message:    msg,
		})
	}
	addMissing := func(token string) {
		missingInputs = append(missingInputs, token)
	}
	addUnsupported := func(token string) {
		unsupported = append(unsupported, token)
	}

	// 1. Persisted TaxYearPosition for taxYear (active row; dated sub-records
	// filtered below by <= asOf to support cross-year Q4 Jan 15 cutoffs).
	var (
		positionFound bool
		posEnv        VersionedEnvelope[TaxYearPosition]
		pos           TaxYearPosition
	)
	_, activePos, err := readActiveTaxYearPosition(tx, taxYear)
	switch {
	case err == nil:
		positionFound = true
		posEnv = activePos
		pos = activePos.Payload
	case errors.Is(err, ErrNotFound):
		positionFound = false
		addDiag(
			TaxYearDiagPositionNotFound,
			TaxYearDiagnosticSeverityWarning,
			fmt.Sprintf("tax-year:%04d", taxYear),
			fmt.Sprintf("No active TaxYearPosition persisted for tax year %d.", taxYear),
		)
		addMissing("tax_year_position")
	default:
		return TaxYearPositionProjection{}, err
	}

	// 2. Calendar-year brokerage executions, dividends, and interest over
	// [YYYY-01-01, ActivityThrough].
	brokerageSummary, accountsByID, hasUnknownTermLots, err := projectTaxYearBrokerageTx(ctx, tx, windowStart, activityThrough)
	if err != nil {
		return TaxYearPositionProjection{}, err
	}
	if brokerageSummary.LotSaleCount > 0 {
		addUnsupported(TaxYearUnsupportedWashSales)
	}
	if hasUnknownTermLots {
		addDiag(
			TaxYearDiagBrokerageUnknownTermLots,
			TaxYearDiagnosticSeverityWarning,
			"brokerage",
			"One or more realized brokerage lot sales lack holding-period term metadata.",
		)
		addMissing("brokerage:unknown_term_lots")
	}
	if brokerageSummary.UnknownDividends.Cents() > 0 {
		addDiag(
			TaxYearDiagBrokerageUnknownDividends,
			TaxYearDiagnosticSeverityWarning,
			"brokerage",
			"One or more brokerage dividend receipts have unclassified taxCharacter (\"unknown\").",
		)
		addMissing("brokerage:unknown_dividends")
	}

	// 3. Private businesses (active OtherAssetPrivateBusiness as of asOf) and
	// Schedule K-1 aggregation with taxYear-1 final/amended capital-account
	// continuity checks.
	privSummary, currentK1s, k1Diags, k1Missing, k1Unsupported, k1ContinuityMismatch, err := projectTaxYearPrivateBusinessesTx(ctx, tx, taxYear, asOf)
	if err != nil {
		return TaxYearPositionProjection{}, err
	}
	diagnostics = append(diagnostics, k1Diags...)
	missingInputs = append(missingInputs, k1Missing...)
	unsupported = append(unsupported, k1Unsupported...)
	if k1ContinuityMismatch {
		hasIntegrityMismatch = true
	}

	// 4. IRC §1222 combined capital gains & prior-year IRC §1212(b) carryforward
	// netting, strictly preserving known $0.00 vs nil/unknown carryforwards.
	capitalGains, cgDiags, cgMissing, cgUnsupported, err := computeTaxYearCapitalGains(
		brokerageSummary,
		privSummary.Totals,
		positionFound,
		pos.Carryforwards,
	)
	if err != nil {
		return TaxYearPositionProjection{}, err
	}
	diagnostics = append(diagnostics, cgDiags...)
	missingInputs = append(missingInputs, cgMissing...)
	unsupported = append(unsupported, cgUnsupported...)

	// 5. Federal and state payments (date <= asOf cutoff, Q1-Q4 IRC §7503 due
	// dates via rollForwardIRC7503, and state payment evidence).
	paymentsSummary, hasStatePayments, err := projectTaxYearPayments(taxYear, asOf, positionFound, pos, currentK1s)
	if err != nil {
		return TaxYearPositionProjection{}, err
	}
	if hasStatePayments {
		addUnsupported(TaxYearUnsupportedStateTaxLiability)
	}

	// 6. IRC §6654 safe-harbor evaluation across all 4 modes delegating directly
	// to specialist.EvaluateSafeHarborCents and specialist.MulBpsHalfUp.
	safeHarborSummary, shDiags, shMissing, err := evaluateTaxYearSafeHarbor(positionFound, pos, paymentsSummary)
	if err != nil {
		return TaxYearPositionProjection{}, err
	}
	diagnostics = append(diagnostics, shDiags...)
	missingInputs = append(missingInputs, shMissing...)

	// 7. Cross-domain evidence over [YYYY-01-01, ActivityThrough]: HSA, equity
	// comp, real estate property-tax escrow (propertySummaryTx), Roth/529
	// InvestmentFlows, and verified paycheck_actuals DecisionRecords.
	evidence, err := projectTaxYearEvidenceTx(ctx, tx, windowStart, activityThrough, asOf, endOfActivityDay, accountsByID)
	if err != nil {
		return TaxYearPositionProjection{}, err
	}

	// 8. Strictly URI-free active tax-year DocumentRef summaries (date <= asOf).
	docs, err := projectTaxYearDocumentsTx(ctx, tx, taxYear, asOf, endOfAsOfDay, positionFound, pos, currentK1s)
	if err != nil {
		return TaxYearPositionProjection{}, err
	}

	// 9. Deterministic sorting and completeness classification.
	diagnostics = sortAndDedupeTaxYearDiagnostics(diagnostics)
	slices.Sort(missingInputs)
	missingInputs = slices.Clip(slices.Compact(missingInputs))
	slices.Sort(unsupported)
	unsupported = slices.Clip(slices.Compact(unsupported))

	completeness := TaxYearCompletenessComplete
	if len(missingInputs) > 0 || hasIntegrityMismatch {
		completeness = TaxYearCompletenessIncomplete
	}

	var deductionsCopy *TaxYearDeductionsAndCredits
	if positionFound && pos.DeductionsAndCredits != nil {
		deductionsCopy, err = canonicalizeTaxYearDeductionsAndCredits(pos.DeductionsAndCredits)
		if err != nil {
			return TaxYearPositionProjection{}, err
		}
	}

	proj := TaxYearPositionProjection{
		TaxYear:               taxYear,
		AsOf:                  asOf,
		ActivityThrough:       activityThrough,
		RulesVersion:          specialist.TaxRulesInfo().RulesVersion,
		Completeness:          completeness,
		PositionFound:         positionFound,
		PositionRevision:      posEnv.Revision,
		FilingStatus:          pos.FilingStatus,
		Brokerage:             brokerageSummary,
		PrivateBusinesses:     privSummary,
		CapitalGains:          capitalGains,
		Payments:              paymentsSummary,
		SafeHarbor:            safeHarborSummary,
		DeductionsAndCredits:  deductionsCopy,
		Evidence:              evidence,
		Documents:             docs,
		Diagnostics:           diagnostics,
		MissingInputs:         missingInputs,
		UnsupportedBoundaries: unsupported,
	}
	return proj, nil
}

func projectTaxYearBrokerageTx(
	ctx context.Context,
	tx household.Reader,
	windowStart, windowEnd string,
) (TaxYearBrokerageSummary, map[string]InvestmentAccount, bool, error) {
	accountsByID := make(map[string]InvestmentAccount)
	var (
		shortTermCents     int64
		longTermCents      int64
		unknownTermCents   int64
		hasUnknownTermLots bool
		netProceedsCents   int64
		allocBasisCents    int64
		realizedGainCents  int64
		lotSaleCount       int

		qualDivCents  int64
		ordDivCents   int64
		unkDivCents   int64
		totalIntCents int64

		seenTrades    = make(map[string]struct{})
		seenDividends = make(map[string]struct{})
		seenInterest  = make(map[string]struct{})
	)

	err := scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		history, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}

		acctAsOf := current.Account
		if snap, ok := valuationAsOf(history, windowEnd); ok {
			acctAsOf = snap.Account
		}
		accountsByID[current.Account.ID] = acctAsOf

		for _, d := range history {
			if d.Execution != nil && d.Execution.Trade.Side == "sell" {
				tr := d.Execution.Trade
				if !dateInClosedWindow(tr.Date, windowStart, windowEnd) {
					continue
				}
				dedupeKey := current.Account.ID + "\x00" + tr.ID
				if _, dup := seenTrades[dedupeKey]; dup {
					continue
				}
				seenTrades[dedupeKey] = struct{}{}
				lotSaleCount++

				// Preserve IRC §1223(9) inherited long-term holding period.
				term := d.Execution.Term
				if d.Execution.AcquisitionType == BrokerageInherited {
					term = "long"
				} else if term == "" {
					if d.Execution.HoldingPeriodStart != "" {
						term = specialist.HoldingTerm(d.Execution.HoldingPeriodStart, tr.Date)
					} else if d.Execution.Acquired != "" {
						term = specialist.HoldingTerm(d.Execution.Acquired, tr.Date)
					} else {
						term = "unknown"
					}
				}

				netProceedsCents, err = checkedAdd64(netProceedsCents, d.Execution.CashChange.Cents())
				if err != nil {
					return err
				}
				allocBasisCents, err = checkedAdd64(allocBasisCents, d.Execution.AllocatedBasis.Cents())
				if err != nil {
					return err
				}
				realizedGainCents, err = checkedAdd64(realizedGainCents, d.Execution.RealizedGain.Cents())
				if err != nil {
					return err
				}
				switch term {
				case "short":
					shortTermCents, err = checkedAdd64(shortTermCents, d.Execution.RealizedGain.Cents())
				case "long":
					longTermCents, err = checkedAdd64(longTermCents, d.Execution.RealizedGain.Cents())
				default:
					hasUnknownTermLots = true
					unknownTermCents, err = checkedAdd64(unknownTermCents, d.Execution.RealizedGain.Cents())
				}
				if err != nil {
					return err
				}
			}

			if d.Dividend != nil {
				div := d.Dividend.Dividend
				if !dateInClosedWindow(div.Date, windowStart, windowEnd) {
					continue
				}
				dedupeKey := current.Account.ID + "\x00" + div.ID
				if _, dup := seenDividends[dedupeKey]; dup {
					continue
				}
				seenDividends[dedupeKey] = struct{}{}

				switch div.TaxCharacter {
				case "qualified":
					qualDivCents, err = checkedAdd64(qualDivCents, div.Amount.Cents())
				case "ordinary":
					ordDivCents, err = checkedAdd64(ordDivCents, div.Amount.Cents())
				default:
					unkDivCents, err = checkedAdd64(unkDivCents, div.Amount.Cents())
				}
				if err != nil {
					return err
				}
			}

			if d.Interest != nil {
				intr := d.Interest.Interest
				if !dateInClosedWindow(intr.Date, windowStart, windowEnd) {
					continue
				}
				dedupeKey := current.Account.ID + "\x00" + intr.ID
				if _, dup := seenInterest[dedupeKey]; dup {
					continue
				}
				seenInterest[dedupeKey] = struct{}{}

				totalIntCents, err = checkedAdd64(totalIntCents, intr.Amount.Cents())
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return TaxYearBrokerageSummary{}, nil, false, err
	}

	summary := TaxYearBrokerageSummary{
		ShortTermNetGain:     USDFromCents(shortTermCents),
		LongTermNetGain:      USDFromCents(longTermCents),
		TotalNetProceeds:     USDFromCents(netProceedsCents),
		TotalAllocatedBasis:  USDFromCents(allocBasisCents),
		TotalNetRealizedGain: USDFromCents(realizedGainCents),
		LotSaleCount:         lotSaleCount,
		QualifiedDividends:   USDFromCents(qualDivCents),
		OrdinaryDividends:    USDFromCents(ordDivCents),
		UnknownDividends:     USDFromCents(unkDivCents),
		BrokerageInterest:    USDFromCents(totalIntCents),
		WashSaleStatus:       TaxYearWashSaleBeforeAdjustments,
	}
	if hasUnknownTermLots {
		u := USDFromCents(unknownTermCents)
		summary.UnknownTermNetGain = &u
	}
	return summary, accountsByID, hasUnknownTermLots, nil
}

func projectTaxYearPrivateBusinessesTx(
	ctx context.Context,
	tx household.Reader,
	taxYear int,
	asOf string,
) (
	TaxYearPrivateBusinessesSummary,
	[]PrivateBusinessK1,
	[]TaxYearDiagnostic,
	[]string,
	[]string,
	bool,
	error,
) {
	otherAssets, err := loadOtherAssetsAsOf(ctx, tx, asOf)
	if err != nil {
		return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
	}
	assetsByID := make(map[string]OtherAsset)
	for _, oa := range otherAssets {
		if oa.Kind == OtherAssetPrivateBusiness {
			assetsByID[oa.ID] = oa
		}
	}

	currentEnvs, err := listActivePrivateBusinessK1sTx(tx, ListPrivateBusinessK1sRequest{TaxYear: taxYear})
	if err != nil {
		return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
	}
	currentByAsset := make(map[string]PrivateBusinessK1, len(currentEnvs))
	currentK1s := make([]PrivateBusinessK1, 0, len(currentEnvs))
	for _, env := range currentEnvs {
		k1 := env.Payload
		currentByAsset[k1.AssetID] = k1
		currentK1s = append(currentK1s, k1)
		if _, ok := assetsByID[k1.AssetID]; !ok {
			if fallback, found, lookupErr := lookupLatestOtherAssetMetadataTx(tx, k1.AssetID); lookupErr != nil {
				return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, lookupErr
			} else if found {
				assetsByID[k1.AssetID] = fallback
			} else {
				assetsByID[k1.AssetID] = OtherAsset{ID: k1.AssetID, Kind: OtherAssetPrivateBusiness, Name: k1.AssetID}
			}
		}
	}

	priorByAsset := make(map[string]PrivateBusinessK1)
	if taxYear > PrivateBusinessK1MinTaxYear {
		priorEnvs, err := listActivePrivateBusinessK1sTx(tx, ListPrivateBusinessK1sRequest{TaxYear: taxYear - 1})
		if err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		for _, env := range priorEnvs {
			priorByAsset[env.Payload.AssetID] = env.Payload
		}
	}

	assetIDs := make([]string, 0, len(assetsByID))
	for id := range assetsByID {
		assetIDs = append(assetIDs, id)
	}
	slices.Sort(assetIDs)

	var (
		entries               = make([]TaxYearPrivateBusinessEntry, 0, len(assetIDs))
		diags                 = make([]TaxYearDiagnostic, 0)
		missing               = make([]string, 0)
		unsupported           = make([]string, 0)
		hasContinuityMismatch bool

		ordBizCents        int64
		nonPassOrdBizCents int64
		rentalRECents      int64
		otherRentalCents   int64
		guaranteedCents    int64
		interestCents      int64
		ordDivCents        int64
		qualDivCents       int64
		stGainCents        int64
		ltGainCents        int64
		sec1231Cents       int64
		sec179Cents        int64
		qbiCents           int64
		distCents          int64
		fedWithheldCents   int64
		stateWithheldCents int64
		k1Count            int
		missingCount       int
		estimatedCount     int
	)

	for _, assetID := range assetIDs {
		asset := assetsByID[assetID]
		assetRef, err := FormatAssetRef(AssetRefOther, assetID)
		if err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		entry := TaxYearPrivateBusinessEntry{
			AssetID:   assetID,
			AssetRef:  assetRef,
			AssetName: asset.Name,
		}

		if priorK1, hasPrior := priorByAsset[assetID]; hasPrior &&
			(priorK1.Status == PrivateBusinessK1StatusFinal || priorK1.Status == PrivateBusinessK1StatusAmended) &&
			priorK1.CapitalAccount != nil {
			ending := priorK1.CapitalAccount.EndingCapital
			entry.PriorYearEndingCapital = &ending
		}

		k1, hasCurrent := currentByAsset[assetID]
		if !hasCurrent {
			entry.Status = TaxYearK1StatusMissing
			missingCount++
			diags = append(diags, TaxYearDiagnostic{
				Code:       TaxYearDiagK1Missing,
				Severity:   TaxYearDiagnosticSeverityWarning,
				SubjectRef: assetRef.String(),
				Message:    fmt.Sprintf("No active %d Schedule K-1 recorded for private business %q (%s).", taxYear, asset.Name, assetRef),
			})
			missing = append(missing, "k1:missing:"+assetRef.String())
			entries = append(entries, entry)
			continue
		}

		k1Count++
		itemsCopy := k1.Items
		itemsCopy.QBISection199AIncome = cloneOtherAssetUSD(k1.Items.QBISection199AIncome)
		var capCopy *PrivateBusinessCapitalAccount
		if k1.CapitalAccount != nil {
			cp := *k1.CapitalAccount
			capCopy = &cp
		}

		entry.K1ID = k1.ID
		entry.EntityForm = k1.EntityForm
		entry.Status = k1.Status
		entry.ActivityType = k1.ActivityType
		entry.Items = &itemsCopy
		entry.CapitalAccount = capCopy

		if k1.Status == PrivateBusinessK1StatusEstimated {
			estimatedCount++
			diags = append(diags, TaxYearDiagnostic{
				Code:       TaxYearDiagK1Estimated,
				Severity:   TaxYearDiagnosticSeverityWarning,
				SubjectRef: assetRef.String(),
				Message:    fmt.Sprintf("Schedule K-1 %q for %q (%s) is still estimated; await final or amended K-1.", k1.ID, asset.Name, assetRef),
			})
			missing = append(missing, "k1:estimated:"+assetRef.String())
		}

		if entry.PriorYearEndingCapital != nil && k1.CapitalAccount != nil {
			deltaCents, err := checkedSub64(k1.CapitalAccount.BeginningCapital.Cents(), entry.PriorYearEndingCapital.Cents())
			if err != nil {
				return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
			}
			delta := USDFromCents(deltaCents)
			entry.CapitalContinuityDelta = &delta
			if deltaCents != 0 {
				hasContinuityMismatch = true
				diags = append(diags, TaxYearDiagnostic{
					Code:       TaxYearDiagK1CapitalContinuityMismatch,
					Severity:   TaxYearDiagnosticSeverityWarning,
					SubjectRef: assetRef.String(),
					Message: fmt.Sprintf(
						"Schedule K-1 %q beginning capital (%s) differs from %d ending capital (%s) by %s.",
						k1.ID, k1.CapitalAccount.BeginningCapital, taxYear-1, *entry.PriorYearEndingCapital, delta,
					),
				})
			}
		}

		if ordBizCents, err = checkedAdd64(ordBizCents, k1.Items.OrdinaryBusinessIncome.Cents()); err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		if k1.ActivityType == PrivateBusinessK1ActivityNonPassive {
			if nonPassOrdBizCents, err = checkedAdd64(nonPassOrdBizCents, k1.Items.OrdinaryBusinessIncome.Cents()); err != nil {
				return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
			}
		}
		if rentalRECents, err = checkedAdd64(rentalRECents, k1.Items.NetRentalRealEstateIncome.Cents()); err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		if otherRentalCents, err = checkedAdd64(otherRentalCents, k1.Items.OtherNetRentalIncome.Cents()); err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		if guaranteedCents, err = checkedAdd64(guaranteedCents, k1.Items.GuaranteedPayments.Cents()); err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		if interestCents, err = checkedAdd64(interestCents, k1.Items.InterestIncome.Cents()); err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		if ordDivCents, err = checkedAdd64(ordDivCents, k1.Items.OrdinaryDividends.Cents()); err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		if qualDivCents, err = checkedAdd64(qualDivCents, k1.Items.QualifiedDividends.Cents()); err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		if stGainCents, err = checkedAdd64(stGainCents, k1.Items.NetShortTermCapitalGain.Cents()); err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		if ltGainCents, err = checkedAdd64(ltGainCents, k1.Items.NetLongTermCapitalGain.Cents()); err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		if sec1231Cents, err = checkedAdd64(sec1231Cents, k1.Items.Section1231Gain.Cents()); err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		if sec179Cents, err = checkedAdd64(sec179Cents, k1.Items.Section179Deduction.Cents()); err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		if k1.Items.QBISection199AIncome != nil {
			if qbiCents, err = checkedAdd64(qbiCents, k1.Items.QBISection199AIncome.Cents()); err != nil {
				return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
			}
		}
		if distCents, err = checkedAdd64(distCents, k1.Items.Distributions.Cents()); err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		if fedWithheldCents, err = checkedAdd64(fedWithheldCents, k1.Items.FederalTaxWithheld.Cents()); err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}
		if stateWithheldCents, err = checkedAdd64(stateWithheldCents, k1.Items.StateTaxWithheld.Cents()); err != nil {
			return TaxYearPrivateBusinessesSummary{}, nil, nil, nil, nil, false, err
		}

		if k1.ActivityType == PrivateBusinessK1ActivityPassive {
			unsupported = append(unsupported, TaxYearUnsupportedPassiveActivityLimits)
		}
		if k1.Items.QBISection199AIncome != nil && k1.Items.QBISection199AIncome.Cents() != 0 {
			unsupported = append(unsupported, TaxYearUnsupportedSection199AQBI)
		}
		if k1.Items.Section1231Gain.Cents() != 0 || k1.Items.Section179Deduction.Cents() > 0 {
			unsupported = append(unsupported, TaxYearUnsupportedSection1231And179)
		}

		entries = append(entries, entry)
	}

	summary := TaxYearPrivateBusinessesSummary{
		Assets: entries,
		Totals: TaxYearPrivateBusinessTotals{
			AssetCount:                       len(entries),
			K1Count:                          k1Count,
			MissingK1Count:                   missingCount,
			EstimatedK1Count:                 estimatedCount,
			OrdinaryBusinessIncome:           USDFromCents(ordBizCents),
			NonPassiveOrdinaryBusinessIncome: USDFromCents(nonPassOrdBizCents),
			NetRentalRealEstateIncome:        USDFromCents(rentalRECents),
			OtherNetRentalIncome:             USDFromCents(otherRentalCents),
			GuaranteedPayments:               USDFromCents(guaranteedCents),
			InterestIncome:                   USDFromCents(interestCents),
			OrdinaryDividends:                USDFromCents(ordDivCents),
			QualifiedDividends:               USDFromCents(qualDivCents),
			NetShortTermCapitalGain:          USDFromCents(stGainCents),
			NetLongTermCapitalGain:           USDFromCents(ltGainCents),
			Section1231Gain:                  USDFromCents(sec1231Cents),
			Section179Deduction:              USDFromCents(sec179Cents),
			QBISection199AIncome:             USDFromCents(qbiCents),
			Distributions:                    USDFromCents(distCents),
			FederalTaxWithheld:               USDFromCents(fedWithheldCents),
			StateTaxWithheld:                 USDFromCents(stateWithheldCents),
		},
	}
	return summary, currentK1s, diags, missing, unsupported, hasContinuityMismatch, nil
}

func lookupLatestOtherAssetMetadataTx(tx household.Reader, assetID string) (OtherAsset, bool, error) {
	if _, env, err := readActiveOtherAsset(tx, assetID); err == nil {
		return env.Payload, true, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OtherAsset{}, false, err
	}
	latestRev, err := storage.LatestRevision(tx, otherAssetRevisionCollection, []string{assetID})
	if err != nil {
		return OtherAsset{}, false, err
	}
	if latestRev == 0 {
		return OtherAsset{}, false, nil
	}
	raw, err := tx.Get(household.Key{
		Collection: otherAssetRevisionCollection,
		Parts:      []string{assetID, storage.FormatRevisionKey(latestRev)},
	})
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return OtherAsset{}, false, nil
		}
		return OtherAsset{}, false, err
	}
	_, env, err := decodeOtherAssetStoredEnvelope(raw)
	if err != nil {
		return OtherAsset{}, false, err
	}
	return env.Payload, true, nil
}

func computeTaxYearCapitalGains(
	brokerage TaxYearBrokerageSummary,
	k1Totals TaxYearPrivateBusinessTotals,
	positionFound bool,
	carryforwards *TaxYearCarryforwards,
) (TaxYearCapitalGainsSummary, []TaxYearDiagnostic, []string, []string, error) {
	combinedST, err := checkedAdd64(brokerage.ShortTermNetGain.Cents(), k1Totals.NetShortTermCapitalGain.Cents())
	if err != nil {
		return TaxYearCapitalGainsSummary{}, nil, nil, nil, err
	}
	combinedLT, err := checkedAdd64(brokerage.LongTermNetGain.Cents(), k1Totals.NetLongTermCapitalGain.Cents())
	if err != nil {
		return TaxYearCapitalGainsSummary{}, nil, nil, nil, err
	}

	var (
		priorST     Balance
		priorLT     Balance
		diags       []TaxYearDiagnostic
		missing     []string
		unsupported []string
	)
	if positionFound && carryforwards != nil {
		if carryforwards.ShortTermCapitalLoss != nil {
			priorST = KnownBalance(*carryforwards.ShortTermCapitalLoss)
		}
		if carryforwards.LongTermCapitalLoss != nil {
			priorLT = KnownBalance(*carryforwards.LongTermCapitalLoss)
		}
		if carryforwards.PassiveActivityLoss != nil && carryforwards.PassiveActivityLoss.Cents() > 0 {
			unsupported = append(unsupported, TaxYearUnsupportedPassiveActivityLimits)
		}
	}

	summary := TaxYearCapitalGainsSummary{
		BrokerageShortTermNetGain:      brokerage.ShortTermNetGain,
		K1ShortTermNetGain:             k1Totals.NetShortTermCapitalGain,
		CombinedShortTermNetGain:       USDFromCents(combinedST),
		BrokerageLongTermNetGain:       brokerage.LongTermNetGain,
		K1LongTermNetGain:              k1Totals.NetLongTermCapitalGain,
		CombinedLongTermNetGain:        USDFromCents(combinedLT),
		PriorShortTermLossCarryforward: priorST,
		PriorLongTermLossCarryforward:  priorLT,
	}

	priorSTVal, stKnown := priorST.Value()
	priorLTVal, ltKnown := priorLT.Value()
	if stKnown && ltKnown {
		netST, netLT, err := netCapitalGainsIRC1222Cents(combinedST, combinedLT, priorSTVal.Cents(), priorLTVal.Cents())
		if err != nil {
			return TaxYearCapitalGainsSummary{}, nil, nil, nil, err
		}
		stUSD := USDFromCents(netST)
		ltUSD := USDFromCents(netLT)
		summary.NetShortTermAfterCarryforward = &stUSD
		summary.NetLongTermAfterCarryforward = &ltUSD
	} else {
		diags = append(diags, TaxYearDiagnostic{
			Code:       TaxYearDiagMissingCapitalLossCarryforward,
			Severity:   TaxYearDiagnosticSeverityWarning,
			SubjectRef: "carryforwards",
			Message:    "Prior-year short-term and/or long-term capital loss carryforward is omitted; supply explicit $0.00 when none exists.",
		})
		missing = append(missing, "carryforwards:capital_loss")
	}
	return summary, diags, missing, unsupported, nil
}

// netCapitalGainsIRC1222Cents performs exact-cent IRC §1212(b) within-term
// carryforward netting followed by IRC §1222 opposite-sign cross-term netting.
func netCapitalGainsIRC1222Cents(combinedST, combinedLT, priorSTLoss, priorLTLoss int64) (netST, netLT int64, err error) {
	stWithin, err := checkedSub64(combinedST, priorSTLoss)
	if err != nil {
		return 0, 0, err
	}
	ltWithin, err := checkedSub64(combinedLT, priorLTLoss)
	if err != nil {
		return 0, 0, err
	}
	switch {
	case stWithin < 0 && ltWithin > 0:
		cross, err := checkedAdd64(stWithin, ltWithin)
		if err != nil {
			return 0, 0, err
		}
		if cross >= 0 {
			return 0, cross, nil
		}
		return cross, 0, nil
	case stWithin > 0 && ltWithin < 0:
		cross, err := checkedAdd64(stWithin, ltWithin)
		if err != nil {
			return 0, 0, err
		}
		if cross >= 0 {
			return cross, 0, nil
		}
		return 0, cross, nil
	default:
		return stWithin, ltWithin, nil
	}
}

func projectTaxYearPayments(
	taxYear int,
	asOf string,
	positionFound bool,
	pos TaxYearPosition,
	currentK1s []PrivateBusinessK1,
) (TaxYearPaymentsSummary, bool, error) {
	type quarterSpec struct {
		quarter   int
		yearDelta int
		month     time.Month
		day       int
	}
	specs := []quarterSpec{
		{1, 0, time.April, 15},
		{2, 0, time.June, 15},
		{3, 0, time.September, 15},
		{4, 1, time.January, 15},
	}

	quarters := make([]TaxYearQuarterEstimatedPayments, 4)
	quarterPaidCents := make([]int64, 4)
	for i, spec := range specs {
		nominal := time.Date(taxYear+spec.yearDelta, spec.month, spec.day, 0, 0, 0, 0, time.UTC)
		effective, shifted, _ := rollForwardIRC7503(nominal)
		statutoryDate := ""
		if shifted {
			statutoryDate = nominal.Format(time.DateOnly)
		}
		quarters[i] = TaxYearQuarterEstimatedPayments{
			Quarter:       spec.quarter,
			DueDate:       effective.Format(time.DateOnly),
			StatutoryDate: statutoryDate,
			Payments:      []EstimatedTaxPaymentRecord{},
		}
	}

	type stateAccum struct {
		withholdingCents int64
		estimatedCents   int64
		count            int
	}
	var (
		fedWithholdingTotalCents int64
		fedWithholdingBySource   = make(map[string]int64)
		fedEstimatedTotalCents   int64
		stateAccums              = make(map[string]*stateAccum)
	)
	getState := func(code string) *stateAccum {
		acc := stateAccums[code]
		if acc == nil {
			acc = &stateAccum{}
			stateAccums[code] = acc
		}
		return acc
	}

	if positionFound {
		for _, snap := range pos.WithholdingSnapshots {
			if snap.AsOf > asOf {
				continue
			}
			switch snap.Jurisdiction {
			case TaxJurisdictionFederal:
				amt := snap.TaxWithheld.Cents()
				if snap.AdditionalMedicareWithheld != nil {
					var err error
					amt, err = checkedAdd64(amt, snap.AdditionalMedicareWithheld.Cents())
					if err != nil {
						return TaxYearPaymentsSummary{}, false, err
					}
				}
				var err error
				fedWithholdingTotalCents, err = checkedAdd64(fedWithholdingTotalCents, amt)
				if err != nil {
					return TaxYearPaymentsSummary{}, false, err
				}
				fedWithholdingBySource[snap.Source], err = checkedAdd64(fedWithholdingBySource[snap.Source], amt)
				if err != nil {
					return TaxYearPaymentsSummary{}, false, err
				}
			case TaxJurisdictionState:
				acc := getState(snap.StateCode)
				var err error
				acc.withholdingCents, err = checkedAdd64(acc.withholdingCents, snap.TaxWithheld.Cents())
				if err != nil {
					return TaxYearPaymentsSummary{}, false, err
				}
				acc.count++
			}
		}

		for _, pay := range pos.EstimatedTaxPayments {
			if pay.PaymentDate > asOf {
				continue
			}
			switch pay.Jurisdiction {
			case TaxJurisdictionFederal:
				idx := pay.Quarter - 1
				var err error
				quarterPaidCents[idx], err = checkedAdd64(quarterPaidCents[idx], pay.Amount.Cents())
				if err != nil {
					return TaxYearPaymentsSummary{}, false, err
				}
				fedEstimatedTotalCents, err = checkedAdd64(fedEstimatedTotalCents, pay.Amount.Cents())
				if err != nil {
					return TaxYearPaymentsSummary{}, false, err
				}
				quarters[idx].Payments = append(quarters[idx].Payments, pay)
			case TaxJurisdictionState:
				acc := getState(pay.StateCode)
				var err error
				acc.estimatedCents, err = checkedAdd64(acc.estimatedCents, pay.Amount.Cents())
				if err != nil {
					return TaxYearPaymentsSummary{}, false, err
				}
				acc.count++
			}
		}
	}

	for _, k1 := range currentK1s {
		if k1.Items.FederalTaxWithheld.Cents() > 0 {
			var err error
			fedWithholdingTotalCents, err = checkedAdd64(fedWithholdingTotalCents, k1.Items.FederalTaxWithheld.Cents())
			if err != nil {
				return TaxYearPaymentsSummary{}, false, err
			}
			fedWithholdingBySource[TaxWithholdingSourceK1], err = checkedAdd64(
				fedWithholdingBySource[TaxWithholdingSourceK1],
				k1.Items.FederalTaxWithheld.Cents(),
			)
			if err != nil {
				return TaxYearPaymentsSummary{}, false, err
			}
		}
		if k1.Items.StateTaxWithheld.Cents() > 0 {
			acc := getState(k1.Items.StateCode)
			var err error
			acc.withholdingCents, err = checkedAdd64(acc.withholdingCents, k1.Items.StateTaxWithheld.Cents())
			if err != nil {
				return TaxYearPaymentsSummary{}, false, err
			}
			acc.count++
		}
	}

	for i := range quarters {
		slices.SortFunc(quarters[i].Payments, func(a, b EstimatedTaxPaymentRecord) int {
			return cmp.Or(strings.Compare(a.PaymentDate, b.PaymentDate), strings.Compare(a.ID, b.ID))
		})
		quarters[i].PaymentCount = len(quarters[i].Payments)
		quarters[i].AmountPaid = USDFromCents(quarterPaidCents[i])
	}

	fedBySourceUSD := make(map[string]USD, len(fedWithholdingBySource))
	for src, cents := range fedWithholdingBySource {
		fedBySourceUSD[src] = USDFromCents(cents)
	}

	stateByCode := make(map[string]TaxYearStatePaymentSummary, len(stateAccums))
	for code, acc := range stateAccums {
		totalCents, err := checkedAdd64(acc.withholdingCents, acc.estimatedCents)
		if err != nil {
			return TaxYearPaymentsSummary{}, false, err
		}
		stateByCode[code] = TaxYearStatePaymentSummary{
			StateCode:         code,
			Withholding:       USDFromCents(acc.withholdingCents),
			EstimatedPayments: USDFromCents(acc.estimatedCents),
			Total:             USDFromCents(totalCents),
			PaymentCount:      acc.count,
		}
	}

	totalFedCents, err := checkedAdd64(fedWithholdingTotalCents, fedEstimatedTotalCents)
	if err != nil {
		return TaxYearPaymentsSummary{}, false, err
	}

	summary := TaxYearPaymentsSummary{
		FederalWithholdingTotal:    USDFromCents(fedWithholdingTotalCents),
		FederalWithholdingBySource: fedBySourceUSD,
		FederalEstimatedTotal:      USDFromCents(fedEstimatedTotalCents),
		FederalEstimatedByQuarter:  quarters,
		TotalFederalPayments:       USDFromCents(totalFedCents),
		StatePaymentsByState:       stateByCode,
	}
	return summary, len(stateByCode) > 0, nil
}

func evaluateTaxYearSafeHarbor(
	positionFound bool,
	pos TaxYearPosition,
	payments TaxYearPaymentsSummary,
) (TaxYearSafeHarborSummary, []TaxYearDiagnostic, []string, error) {
	var (
		diags   []TaxYearDiagnostic
		missing []string
	)
	summary := TaxYearSafeHarborSummary{
		Status: TaxYearSafeHarborStatusInsufficientInput,
	}
	if !positionFound {
		return summary, diags, missing, nil
	}

	summary.FilingStatus = pos.FilingStatus
	if pos.EstimatedCurrentYearFederalTax != nil {
		summary.EstimatedCurrentYearFederalTax = cloneOtherAssetUSD(pos.EstimatedCurrentYearFederalTax)
	}
	if pos.PriorYearSafeHarbor != nil {
		cp := *pos.PriorYearSafeHarbor
		summary.PriorYearSafeHarbor = &cp
	}

	hasFilingStatus := pos.FilingStatus != ""
	hasCurrentTax := pos.EstimatedCurrentYearFederalTax != nil
	hasPriorAnchor := pos.PriorYearSafeHarbor != nil && pos.PriorYearSafeHarbor.ReturnFiled

	if !hasFilingStatus {
		diags = append(diags, TaxYearDiagnostic{
			Code:       TaxYearDiagMissingFilingStatus,
			Severity:   TaxYearDiagnosticSeverityWarning,
			SubjectRef: "safeHarbor",
			Message:    "filingStatus is required to evaluate IRC §6654 safe-harbor thresholds.",
		})
		missing = append(missing, "safeHarbor:filing_status")
	}
	if pos.PriorYearSafeHarbor == nil {
		diags = append(diags, TaxYearDiagnostic{
			Code:       TaxYearDiagMissingPriorYearSafeHarbor,
			Severity:   TaxYearDiagnosticSeverityWarning,
			SubjectRef: "safeHarbor",
			Message:    "priorYearSafeHarbor is omitted; prior-year 100%/110% IRC §6654 target cannot be evaluated.",
		})
		missing = append(missing, "safeHarbor:prior_year_anchor")
	} else if !pos.PriorYearSafeHarbor.ReturnFiled {
		diags = append(diags, TaxYearDiagnostic{
			Code:       TaxYearDiagPriorYearReturnNotFiled,
			Severity:   TaxYearDiagnosticSeverityInfo,
			SubjectRef: "safeHarbor",
			Message:    "Prior-year return was not filed (returnFiled=false); prior-year safe harbor is unavailable under IRC §6654(d)(1)(B)(ii).",
		})
	}
	if !hasCurrentTax {
		diags = append(diags, TaxYearDiagnostic{
			Code:       TaxYearDiagMissingEstimatedCurrentYearTax,
			Severity:   TaxYearDiagnosticSeverityWarning,
			SubjectRef: "safeHarbor",
			Message:    "estimatedCurrentYearFederalTax is omitted; 90% current-year target and IRC §6654(e)(1) < $1,000 exception cannot be evaluated.",
		})
		missing = append(missing, "safeHarbor:estimated_current_year_federal_tax")
	}

	if !hasFilingStatus || (!hasCurrentTax && !hasPriorAnchor) {
		summary.Status = TaxYearSafeHarborStatusInsufficientInput
		return summary, diags, missing, nil
	}

	// Modes 1 & 2: complete (both anchors) or current_year_only (current tax only).
	// Delegate directly to specialist.EvaluateSafeHarborCents.
	if hasCurrentTax {
		shIn := specialist.SafeHarborInputCents{
			FilingStatus:                   pos.FilingStatus,
			ProjectedTotalFederalTaxCents:  pos.EstimatedCurrentYearFederalTax.Cents(),
			ProjectedTotalWithholdingCents: payments.FederalWithholdingTotal.Cents(),
			EstimatedTaxPaymentsMadeCents:  payments.FederalEstimatedTotal.Cents(),
			PriorYearReturnFiled:           hasPriorAnchor,
		}
		if hasPriorAnchor {
			shIn.PriorYearTotalTaxCents = pos.PriorYearSafeHarbor.TotalTax.Cents()
			shIn.PriorYearAGICents = pos.PriorYearSafeHarbor.AGI.Cents()
		}
		shRes, err := specialist.EvaluateSafeHarborCents(shIn)
		if err != nil {
			return TaxYearSafeHarborSummary{}, nil, nil, err
		}

		if hasPriorAnchor {
			summary.Status = TaxYearSafeHarborStatusComplete
		} else {
			summary.Status = TaxYearSafeHarborStatusCurrentYearOnly
		}

		cur90 := USDFromCents(shRes.CurrentYear90TargetCents)
		reqAnnual := USDFromCents(shRes.RequiredAnnualPaymentCents)
		taxMinusW := USDFromCents(shRes.TaxMinusWithholdingCents)
		shortfall := USDFromCents(shRes.SafeHarborShortfallCents)
		surplus := USDFromCents(shRes.SafeHarborSurplusCents)
		met := shRes.SafeHarborMet

		summary.CurrentYear90Target = &cur90
		summary.RequiredAnnualPayment = &reqAnnual
		summary.BindingMethod = shRes.BindingMethod
		summary.SafeHarborMet = &met
		summary.TaxMinusWithholding = &taxMinusW
		summary.SafeHarborShortfall = &shortfall
		summary.SafeHarborSurplus = &surplus

		if shRes.HasPriorYearTarget {
			priorTarget := USDFromCents(shRes.PriorYearTargetCents)
			highIncomeThresh := USDFromCents(shRes.PriorYearHighIncomeThresholdCents)
			pctBps := shRes.PriorYearPctBps
			summary.PriorYearTarget = &priorTarget
			summary.PriorYearHighIncomeThreshold = &highIncomeThresh
			summary.PriorYearPctBps = &pctBps
		}
		return summary, diags, missing, nil
	}

	// Mode 3: prior_year_only (filingStatus + priorYearSafeHarbor.returnFiled,
	// without estimatedCurrentYearFederalTax). Delegate percentage math directly
	// to specialist.MulBpsHalfUp and specialist.SafeHarbor* constants.
	highIncomeThresholdCents := specialist.SafeHarborHighIncomeThresholdOtherCents
	if pos.FilingStatus == TaxYearFilingStatusMarriedSeparate {
		highIncomeThresholdCents = specialist.SafeHarborHighIncomeThresholdMFSCents
	}
	priorPctBps := specialist.SafeHarborPriorYearBaseRateBps
	bindingMethod := specialist.SafeHarborMethodPriorYear100
	if pos.PriorYearSafeHarbor.AGI.Cents() > highIncomeThresholdCents {
		priorPctBps = specialist.SafeHarborPriorYearHighIncomeRateBps
		bindingMethod = specialist.SafeHarborMethodPriorYear110
	}
	priorTargetCents, err := specialist.MulBpsHalfUp(pos.PriorYearSafeHarbor.TotalTax.Cents(), priorPctBps)
	if err != nil {
		return TaxYearSafeHarborSummary{}, nil, nil, err
	}

	totalPaymentsCents := payments.TotalFederalPayments.Cents()
	met := totalPaymentsCents >= priorTargetCents
	var shortfallCents, surplusCents int64
	if met {
		surplusCents, err = checkedSub64(totalPaymentsCents, priorTargetCents)
	} else {
		shortfallCents, err = checkedSub64(priorTargetCents, totalPaymentsCents)
	}
	if err != nil {
		return TaxYearSafeHarborSummary{}, nil, nil, err
	}

	priorTarget := USDFromCents(priorTargetCents)
	highIncomeThresh := USDFromCents(highIncomeThresholdCents)
	shortfall := USDFromCents(shortfallCents)
	surplus := USDFromCents(surplusCents)

	summary.Status = TaxYearSafeHarborStatusPriorYearOnly
	summary.PriorYearTarget = &priorTarget
	summary.PriorYearHighIncomeThreshold = &highIncomeThresh
	summary.PriorYearPctBps = &priorPctBps
	summary.BindingMethod = bindingMethod
	summary.SafeHarborMet = &met
	summary.SafeHarborShortfall = &shortfall
	summary.SafeHarborSurplus = &surplus
	return summary, diags, missing, nil
}

func projectTaxYearEvidenceTx(
	ctx context.Context,
	tx household.Reader,
	windowStart, activityThrough, asOf string,
	endOfActivityDay time.Time,
	accountsByID map[string]InvestmentAccount,
) (TaxYearCrossDomainEvidence, error) {
	sq := storage.AsOfQuery{EffectiveDate: activityThrough}

	// (a) HSA shoebox receipts as of activityThrough (IRC §223(d)(2)).
	hsaRecs, err := hsaReceiptsAsOfTx(tx, sq, nil, HSAReceiptFilter{})
	if err != nil {
		return TaxYearCrossDomainEvidence{}, err
	}
	var (
		hsaIncurredCents     int64
		hsaReimbursedCents   int64
		hsaUnreimbursedCents int64
		hsaCount             int
	)
	for _, rec := range hsaRecs {
		r := rec.Receipt
		if r.Archived || r.ServiceDate > activityThrough {
			continue
		}
		reimbAmt := r.ReimbursedAmount
		reimbOn := r.ReimbursedOn
		if reimbOn != "" && reimbOn > activityThrough {
			reimbAmt = USD{}
			reimbOn = ""
		}
		unreimbCents, err := checkedSub64(r.Amount.Cents(), reimbAmt.Cents())
		if err != nil {
			return TaxYearCrossDomainEvidence{}, err
		}
		if dateInClosedWindow(r.ServiceDate, windowStart, activityThrough) {
			hsaIncurredCents, err = checkedAdd64(hsaIncurredCents, r.Amount.Cents())
			if err != nil {
				return TaxYearCrossDomainEvidence{}, err
			}
		}
		if dateInClosedWindow(reimbOn, windowStart, activityThrough) {
			hsaReimbursedCents, err = checkedAdd64(hsaReimbursedCents, reimbAmt.Cents())
			if err != nil {
				return TaxYearCrossDomainEvidence{}, err
			}
		}
		hsaUnreimbursedCents, err = checkedAdd64(hsaUnreimbursedCents, unreimbCents)
		if err != nil {
			return TaxYearCrossDomainEvidence{}, err
		}
		hsaCount++
	}

	// (b) Equity comp vesting events and ESPP purchases inside [windowStart, activityThrough].
	grants, err := equityGrantsAsOfTx(tx, sq, nil, EquityGrantFilter{})
	if err != nil {
		return TaxYearCrossDomainEvidence{}, err
	}
	var (
		vestCount int
		esppCount int
		grantSet  = make(map[string]struct{})
	)
	for _, rec := range grants {
		g := rec.Grant
		if g.Archived || g.GrantDate > activityThrough {
			continue
		}
		switch g.Kind {
		case "rsu", "iso":
			for _, tr := range g.VestingSchedule {
				if dateInClosedWindow(tr.VestDate, windowStart, activityThrough) {
					vestCount++
					grantSet[g.ID] = struct{}{}
				}
			}
		case "espp":
			if dateInClosedWindow(g.PurchaseDate, windowStart, activityThrough) {
				esppCount++
				grantSet[g.ID] = struct{}{}
			}
		}
	}
	grantIDs := make([]string, 0, len(grantSet))
	for id := range grantSet {
		grantIDs = append(grantIDs, id)
	}
	slices.Sort(grantIDs)

	// (c) Real estate properties and YTD property-tax escrow via propertySummaryTx.
	propSummary, err := propertySummaryTx(ctx, tx, PropertySummaryRequest{AsOf: activityThrough}, endOfActivityDay)
	if err != nil {
		return TaxYearCrossDomainEvidence{}, err
	}
	var (
		propCount         int
		propTaxEscrowCent int64
	)
	for _, item := range propSummary.Properties {
		if item.Property.PurchaseDate > activityThrough {
			continue
		}
		propCount++
		for _, m := range item.Mortgages {
			for _, esc := range m.EscrowDisbursementsYTD {
				if esc.Category != "property-tax" {
					continue
				}
				propTaxEscrowCent, err = checkedAdd64(propTaxEscrowCent, esc.TotalUSD.Cents())
				if err != nil {
					return TaxYearCrossDomainEvidence{}, err
				}
			}
		}
	}

	// (d) Tax-advantaged InvestmentFlows (Roth conversions, 529 deposits) inside
	// [windowStart, activityThrough].
	flowRows, err := storage.Scan(tx, "investflow")
	if err != nil {
		return TaxYearCrossDomainEvidence{}, err
	}
	var (
		rothConvCents   int64
		deposit529Cents int64
	)
	for _, row := range flowRows {
		if err := ctx.Err(); err != nil {
			return TaxYearCrossDomainEvidence{}, err
		}
		var stored investmentFlowRecord
		if err := json.Unmarshal(row.Value, &stored); err != nil {
			return TaxYearCrossDomainEvidence{}, err
		}
		var f InvestmentFlow
		if err := json.Unmarshal([]byte(stored.Document), &f); err != nil {
			return TaxYearCrossDomainEvidence{}, err
		}
		if !dateInClosedWindow(f.Date, windowStart, activityThrough) {
			continue
		}
		fromAcct, hasFrom := accountsByID[f.FromAccount]
		toAcct, hasTo := accountsByID[f.ToAccount]
		if hasFrom && hasTo && isRothConversionSourceKind(fromAcct.Kind) && toAcct.Kind == "roth-ira" {
			rothConvCents, err = checkedAdd64(rothConvCents, f.Amount.Cents())
			if err != nil {
				return TaxYearCrossDomainEvidence{}, err
			}
		}
		if hasTo && toAcct.Kind == "529" && (!hasFrom || fromAcct.Kind != "529") {
			deposit529Cents, err = checkedAdd64(deposit529Cents, f.Amount.Cents())
			if err != nil {
				return TaxYearCrossDomainEvidence{}, err
			}
		}
	}

	// (e) Verified paycheck_actuals DecisionRecords overlapping [windowStart, activityThrough].
	decisions, err := listDecisionRecordsAsOfTx(tx, asOf)
	if err != nil {
		return TaxYearCrossDomainEvidence{}, err
	}
	verifiedPaycheckCount := 0
	for _, env := range decisions {
		rec := env.Payload
		if rec.Status != DecisionStatusVerified {
			continue
		}
		if rec.VerificationRule == nil || rec.VerificationRule.Kind != DecisionVerificationRulePaycheckActuals {
			continue
		}
		rule := rec.VerificationRule
		if rule.WindowStart <= activityThrough && rule.WindowEnd >= windowStart {
			verifiedPaycheckCount++
		}
	}

	return TaxYearCrossDomainEvidence{
		HSA: TaxYearHSAEvidence{
			TaxYearIncurred:            USDFromCents(hsaIncurredCents),
			TaxYearReimbursed:          USDFromCents(hsaReimbursedCents),
			CumulativeUnreimbursedAsOf: USDFromCents(hsaUnreimbursedCents),
			ReceiptCount:               hsaCount,
		},
		EquityComp: TaxYearEquityCompEvidence{
			VestingEventCount: vestCount,
			ESPPPurchaseCount: esppCount,
			GrantIDs:          grantIDs,
		},
		RealEstate: TaxYearRealEstateEvidence{
			PropertyCount:                 propCount,
			YTDPropertyTaxEscrowDisbursed: USDFromCents(propTaxEscrowCent),
		},
		AccountFlows: TaxYearAccountFlowsEvidence{
			RothConversionTotal:          USDFromCents(rothConvCents),
			Plan529DepositTotal:          USDFromCents(deposit529Cents),
			VerifiedPaycheckActualsCount: verifiedPaycheckCount,
		},
	}, nil
}

func projectTaxYearDocumentsTx(
	ctx context.Context,
	tx household.Reader,
	taxYear int,
	asOf string,
	endOfAsOfDay time.Time,
	positionFound bool,
	pos TaxYearPosition,
	currentK1s []PrivateBusinessK1,
) ([]TaxYearDocumentSummary, error) {
	eligibleDocs, err := loadEligibleCheckDocuments(ctx, tx, asOf, endOfAsOfDay)
	if err != nil {
		return nil, err
	}

	linkedDocIDs := make(map[string]struct{})
	if positionFound {
		for _, id := range pos.DocumentRefIDs {
			linkedDocIDs[id] = struct{}{}
		}
		if pos.PriorYearSafeHarbor != nil && pos.PriorYearSafeHarbor.SourceDocumentRefID != "" {
			linkedDocIDs[pos.PriorYearSafeHarbor.SourceDocumentRefID] = struct{}{}
		}
		if pos.Carryforwards != nil && pos.Carryforwards.SourceDocumentRefID != "" {
			linkedDocIDs[pos.Carryforwards.SourceDocumentRefID] = struct{}{}
		}
		for _, pay := range pos.EstimatedTaxPayments {
			if pay.PaymentDate <= asOf && pay.DocumentRefID != "" {
				linkedDocIDs[pay.DocumentRefID] = struct{}{}
			}
		}
		for _, snap := range pos.WithholdingSnapshots {
			if snap.AsOf <= asOf && snap.DocumentRefID != "" {
				linkedDocIDs[snap.DocumentRefID] = struct{}{}
			}
		}
	}
	for _, k1 := range currentK1s {
		for _, id := range k1.DocumentRefIDs {
			linkedDocIDs[id] = struct{}{}
		}
	}

	out := make([]TaxYearDocumentSummary, 0)
	for _, entry := range eligibleDocs {
		doc := entry.doc
		_, explicitlyLinked := linkedDocIDs[doc.ID]
		if doc.TaxYear != taxYear && !(doc.TaxYear == 0 && explicitlyLinked) {
			continue
		}
		linkedRefs := []AssetRef{}
		if len(doc.LinkedRefs) > 0 {
			linkedRefs = slices.Clone(doc.LinkedRefs)
			SortAssetRefs(linkedRefs)
		}
		out = append(out, TaxYearDocumentSummary{
			ID:            doc.ID,
			Kind:          doc.Kind,
			Title:         doc.Title,
			EffectiveDate: doc.EffectiveDate,
			SHA256:        doc.SHA256,
			TaxYear:       doc.TaxYear,
			LinkedRefs:    linkedRefs,
		})
	}
	slices.SortFunc(out, func(a, b TaxYearDocumentSummary) int {
		return cmp.Or(
			strings.Compare(string(a.Kind), string(b.Kind)),
			strings.Compare(a.EffectiveDate, b.EffectiveDate),
			strings.Compare(a.ID, b.ID),
		)
	})
	return out, nil
}

func sortAndDedupeTaxYearDiagnostics(in []TaxYearDiagnostic) []TaxYearDiagnostic {
	if len(in) == 0 {
		return []TaxYearDiagnostic{}
	}
	out := slices.Clone(in)
	slices.SortFunc(out, func(a, b TaxYearDiagnostic) int {
		return cmp.Or(
			strings.Compare(a.Code, b.Code),
			strings.Compare(a.SubjectRef, b.SubjectRef),
			strings.Compare(a.Severity, b.Severity),
			strings.Compare(a.Message, b.Message),
		)
	})
	out = slices.Compact(out)
	return slices.Clip(out)
}
