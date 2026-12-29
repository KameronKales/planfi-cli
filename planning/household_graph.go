package planning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// HouseholdGraph projects the household as of civil date req.AsOf under the
// requested ViewScope or VisibilityPolicy (defaulting to ViewScopeFull) inside
// a single read-only h.db.View snapshot.
//
// The result contains insertion-order-invariant, canonically sorted typed nodes,
// referentially intact edges, scoped health flags derived directly from
// PlanFi's canonical audit/risk/document/property engines, visibility-scoped
// completeness metadata, and a post-redaction SHA-256 GraphDigest.
//
// Security invariant: ViewScope and VisibilityPolicy are output redaction only
// (never authentication or write authorization). Restricted policies construct
// fresh allowlisted outputs, never leak excluded canary fields or redacted
// counts, and sanitize unexpected storage errors via SanitizeErrorForPolicy.
func (h *Household) HouseholdGraph(
	ctx context.Context,
	req HouseholdGraphRequest,
) (HouseholdGraphResult, error) {
	canon, err := req.Canonical()
	if err != nil {
		return HouseholdGraphResult{}, err
	}
	policy, err := ResolveRequestVisibilityPolicy(canon.ViewScope, canon.VisibilityPolicy, ViewScopeFull)
	if err != nil {
		return HouseholdGraphResult{}, err
	}
	res, err := transaction(ctx, h.db.View, func(tx household.Reader) (HouseholdGraphResult, error) {
		return householdGraphTxWithPolicy(ctx, tx, canon, policy)
	})
	if err != nil {
		return HouseholdGraphResult{}, SanitizeErrorForPolicy(policy, err)
	}
	return res, nil
}

// householdGraphTx builds a HouseholdGraphResult inside an existing read-only
// household transaction so packet builders (such as continuity, ownership, and
// estate packets) can reuse one consistent store snapshot without opening a
// second transaction.
func householdGraphTx(
	ctx context.Context,
	tx household.Reader,
	req HouseholdGraphRequest,
) (HouseholdGraphResult, error) {
	if err := ctx.Err(); err != nil {
		return HouseholdGraphResult{}, err
	}
	if tx == nil {
		return HouseholdGraphResult{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return HouseholdGraphResult{}, err
	}
	policy, err := ResolveRequestVisibilityPolicy(canon.ViewScope, canon.VisibilityPolicy, ViewScopeFull)
	if err != nil {
		return HouseholdGraphResult{}, err
	}
	return householdGraphTxWithPolicy(ctx, tx, canon, policy)
}

func householdGraphTxWithPolicy(
	ctx context.Context,
	tx household.Reader,
	req HouseholdGraphRequest,
	policy *CompiledVisibilityPolicy,
) (HouseholdGraphResult, error) {
	if err := ctx.Err(); err != nil {
		return HouseholdGraphResult{}, err
	}
	if tx == nil {
		return HouseholdGraphResult{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	if policy == nil {
		return HouseholdGraphResult{}, contractjson.At("visibilityPolicy", errors.New("visibilityPolicy must not be nil"))
	}
	res, err := buildHouseholdGraphTx(ctx, tx, req, policy)
	if err != nil {
		return HouseholdGraphResult{}, SanitizeErrorForPolicy(policy, err)
	}
	return res, nil
}

type graphBuilder struct {
	policy         *CompiledVisibilityPolicy
	asOf           string
	endOfAsOfDay   time.Time
	nodes          []GraphNode
	visibleNodeIDs map[string]GraphNodeKind
	edges          []GraphEdge
	healthFlags    []GraphHealthFlag
	missingInputs  []string
}

func newGraphBuilder(policy *CompiledVisibilityPolicy, asOf string, endOfAsOfDay time.Time) *graphBuilder {
	return &graphBuilder{
		policy:         policy,
		asOf:           asOf,
		endOfAsOfDay:   endOfAsOfDay,
		nodes:          []GraphNode{},
		visibleNodeIDs: make(map[string]GraphNodeKind),
		edges:          []GraphEdge{},
		healthFlags:    []GraphHealthFlag{},
		missingInputs:  []string{},
	}
}

func (g *graphBuilder) addNode(node GraphNode) {
	if !g.policy.AllowsGraphNodeKind(node.Kind) {
		return
	}
	if _, exists := g.visibleNodeIDs[node.ID]; exists {
		return
	}
	g.visibleNodeIDs[node.ID] = node.Kind
	g.nodes = append(g.nodes, node)
}

func (g *graphBuilder) addEdge(edge GraphEdge) {
	if !g.policy.AllowsGraphEdgeKind(edge.Kind) {
		return
	}
	if _, ok := g.visibleNodeIDs[edge.FromNodeID]; !ok {
		return
	}
	if _, ok := g.visibleNodeIDs[edge.ToNodeID]; !ok {
		return
	}
	g.edges = append(g.edges, edge)
}

func (g *graphBuilder) addHealthFlag(flag GraphHealthFlag) {
	if !g.policy.AllowsHealthFlagCategory(flag.Category) {
		return
	}
	if flag.NodeID != "" {
		if _, ok := g.visibleNodeIDs[flag.NodeID]; !ok {
			return
		}
	}
	g.healthFlags = append(g.healthFlags, flag)
}

func (g *graphBuilder) visibleAssetRefSet() map[AssetRef]struct{} {
	out := make(map[AssetRef]struct{}, len(g.visibleNodeIDs))
	for id := range g.visibleNodeIDs {
		if ref, err := ParseAssetRef(id); err == nil {
			out[ref] = struct{}{}
		}
	}
	return out
}

func policyAllowsDocumentCandidate(policy *CompiledVisibilityPolicy, doc DocumentRef, docRef AssetRef) bool {
	if policy == nil || !policy.AllowsDomain("document-ref") || !policy.AllowsDocumentRef(doc.Kind, doc.POAType) {
		return false
	}
	if policy.IsDocumentRefExplicitlyDenied(docRef) {
		return false
	}
	if policy.HasTaxYearFilter() {
		if isTaxSpecificDocumentKind(doc.Kind) {
			if doc.TaxYear <= 0 || !policy.AllowsTaxYear(doc.TaxYear) {
				return false
			}
		} else if doc.TaxYear > 0 && !policy.AllowsTaxYear(doc.TaxYear) {
			return false
		}
	}
	if policy.HasEffectiveRange() {
		if !policy.AllowsCivilDate(doc.EffectiveDate) {
			return false
		}
	}
	return true
}

func allowUmbrellaGapAmount(policy *CompiledVisibilityPolicy) bool {
	if policy == nil {
		return false
	}
	return policy.AllowsFieldGroup(VisibilityFieldUmbrellaGapAmount) &&
		policy.AllowsGraphNodeKind(GraphNodeAccount) &&
		policy.AllowsDomain("investment-account") &&
		policy.AllowsGraphNodeKind(GraphNodeLoan) &&
		policy.AllowsDomain("lender-loan") &&
		policy.AllowsGraphNodeKind(GraphNodeProperty) &&
		policy.AllowsDomain("real-estate-property") &&
		policy.AllowsGraphNodeKind(GraphNodeOtherAsset) &&
		policy.AllowsDomain("other-asset") &&
		!policy.HasAssetRefFilter()
}

func buildHouseholdGraphTx(
	ctx context.Context,
	tx household.Reader,
	req HouseholdGraphRequest,
	policy *CompiledVisibilityPolicy,
) (HouseholdGraphResult, error) {
	scopeMeta, err := NewScopeProjectionMetaForPolicy(policy)
	if err != nil {
		return HouseholdGraphResult{}, err
	}
	if policy.HasEffectiveRange() && !policy.AllowsCivilDate(req.AsOf) {
		return HouseholdGraphResult{}, contractjson.At("asOf", fmt.Errorf("asOf %q is outside visibilityPolicy effectiveRange", req.AsOf))
	}
	endOfAsOfDay, err := endOfCivilUTCDay(req.AsOf)
	if err != nil {
		return HouseholdGraphResult{}, contractjson.At("asOf", err)
	}

	g := newGraphBuilder(policy, req.AsOf, endOfAsOfDay)
	sq := storage.AsOfQuery{EffectiveDate: req.AsOf}

	// 1. Entities.
	visibleEntities := make(map[AssetRef]HouseholdEntity)
	if policy.AllowsGraphNodeKind(GraphNodeEntity) && policy.AllowsDomain("household-entity") {
		entities, err := loadHouseholdEntitiesAsOf(ctx, tx, req.AsOf)
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		for ref, ent := range entities {
			if policy.HasAssetRefFilter() && !policy.AllowsAssetRef(ref) {
				continue
			}
			visibleEntities[ref] = ent
			g.addNode(GraphNode{
				ID:      ref.String(),
				Kind:    GraphNodeEntity,
				Subtype: string(ent.Kind),
				Label:   ent.DisplayName,
			})
		}
	}

	// 2. Estate instruments (filtered by policy domain, kind, and subject attachment).
	var visibleInstruments []EstateInstrument
	trustInstrumentsByEntity := make(map[AssetRef][]string)
	if policy.AllowsGraphNodeKind(GraphNodeEstateInstrument) && policy.AllowsDomain("estate-instrument") {
		instruments, err := loadEstateInstrumentsAsOf(ctx, tx, req.AsOf)
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		for _, inst := range instruments {
			if !policy.AllowsEstateInstrument(inst.Kind) {
				continue
			}
			visibleSubjects := make([]string, 0, len(inst.SubjectRefs))
			for _, subRef := range inst.SubjectRefs {
				if _, ok := g.visibleNodeIDs[subRef.String()]; ok {
					visibleSubjects = append(visibleSubjects, subRef.String())
				}
			}
			if policy.HasAllowAssetRefs() && len(visibleSubjects) == 0 {
				continue
			}
			slices.Sort(visibleSubjects)

			nodeID, err := FormatGraphNodeID(GraphNodeEstateInstrument, inst.ID)
			if err != nil {
				return HouseholdGraphResult{}, err
			}
			var meta map[string]string
			if len(visibleSubjects) > 0 {
				meta = map[string]string{
					"subjectRefs": strings.Join(visibleSubjects, ","),
				}
			}
			g.addNode(GraphNode{
				ID:       nodeID,
				Kind:     GraphNodeEstateInstrument,
				Subtype:  string(inst.Kind),
				Label:    formatEstateInstrumentNodeLabel(inst, visibleEntities),
				Metadata: meta,
			})
			visibleInstruments = append(visibleInstruments, inst)
			if inst.Kind.IsTrust() && len(inst.SubjectRefs) == 1 {
				if _, ok := g.visibleNodeIDs[inst.SubjectRefs[0].String()]; ok {
					trustInstrumentsByEntity[inst.SubjectRefs[0]] = append(trustInstrumentsByEntity[inst.SubjectRefs[0]], nodeID)
				}
			}
		}
		for ref := range trustInstrumentsByEntity {
			slices.Sort(trustInstrumentsByEntity[ref])
		}
	}

	// 3. Real estate properties.
	propertyByID := make(map[string]RealEstateProperty)
	propertyLinkedLoanIDs := make(map[string]string)
	if policy.AllowsGraphNodeKind(GraphNodeProperty) && policy.AllowsDomain("real-estate-property") {
		activeProperties, err := loadActiveRealEstatePropertiesAsOf(tx, sq, req.AsOf, req.RealEstateMarketValues)
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		for _, prop := range activeProperties {
			propRef, err := FormatAssetRef(AssetRefProperty, prop.ID)
			if err != nil {
				return HouseholdGraphResult{}, err
			}
			if policy.HasAssetRefFilter() && !policy.AllowsAssetRef(propRef) {
				continue
			}
			propertyByID[prop.ID] = prop
			var val Balance
			if mv, ok := req.RealEstateMarketValues[prop.ID]; ok {
				val = KnownBalance(mv)
			} else {
				g.missingInputs = append(g.missingInputs, propRef.String())
			}
			meta := map[string]string{
				"purchaseDate": prop.PurchaseDate,
			}
			if prop.Owner != "" {
				meta["owner"] = prop.Owner
			}
			if policy.AllowsFieldGroup(VisibilityFieldPropertyCostBasis) {
				basisCents, err := propertyAdjustedBasisCents(prop)
				if err != nil {
					return HouseholdGraphResult{}, err
				}
				meta["purchasePriceUsd"] = prop.PurchasePrice.String()
				meta["closingCostsUsd"] = prop.ClosingCosts.String()
				meta["capitalImprovementsUsd"] = prop.CapitalImprovements.String()
				meta["adjustedBasisUsd"] = USDFromCents(basisCents).String()
			}
			g.addNode(GraphNode{
				ID:        propRef.String(),
				Kind:      GraphNodeProperty,
				Subtype:   prop.Kind,
				Label:     prop.Name,
				Valuation: &val,
				Metadata:  meta,
			})
			if prop.LenderLoanID != "" {
				propertyLinkedLoanIDs[prop.LenderLoanID] = prop.ID
			}
		}
	}

	// 4. Investment accounts.
	if policy.AllowsGraphNodeKind(GraphNodeAccount) && policy.AllowsDomain("investment-account") {
		bs, err := householdBalanceSheetAsOfTx(ctx, tx, req.AsOf, req.RealEstateMarketValues)
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		investBalByID := make(map[string]Balance)
		for _, acct := range bs.Accounts {
			if acct.Source == "invest" {
				investBalByID[acct.ID] = acct.Value
			}
		}
		if err := addInvestmentAccountNodes(ctx, tx, g, investBalByID); err != nil {
			return HouseholdGraphResult{}, err
		}
	}

	// 5. Budget plan for loans and property obligations.
	var (
		budgetPlan    budget.Plan
		hasBudgetPlan bool
		knownAccounts map[string]bool
		cardsByID     map[string]budget.SavedCard
		activeLoans   []budget.LenderLoan
	)
	wantLoans := policy.AllowsGraphNodeKind(GraphNodeLoan) && policy.AllowsDomain("lender-loan")
	wantObligations := policy.AllowsGraphNodeKind(GraphNodeObligation) && policy.AllowsFieldGroup(VisibilityFieldPropertyUtilities)
	if wantLoans || wantObligations {
		budgetPlan, err = budget.Records(ctx, tx)
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		hasBudgetPlan = true
		if policy.AllowsFieldGroup(VisibilityFieldPropertyUtilities) {
			knownAccounts, err = loadKnownPaymentAccounts(ctx, tx, budgetPlan)
			if err != nil {
				return HouseholdGraphResult{}, err
			}
		}
		cardsByID = make(map[string]budget.SavedCard, len(budgetPlan.Cards))
		for _, c := range budgetPlan.Cards {
			cardsByID[c.ID] = c
		}
	}

	if hasBudgetPlan && wantLoans {
		for _, loan := range budgetPlan.LenderLoans {
			if loan.Archived || loan.Date > req.AsOf {
				continue
			}
			propID := loan.PropertyID
			if propID == "" {
				propID = propertyLinkedLoanIDs[loan.ID]
			}
			_, propVisible := propertyByID[propID]
			if policy.HasAllowAssetRefs() && !propVisible {
				continue
			}
			activeLoans = append(activeLoans, loan)
			loanNodeID, err := FormatGraphNodeID(GraphNodeLoan, loan.ID)
			if err != nil {
				return HouseholdGraphResult{}, err
			}
			subtype := "lender_loan"
			if propID != "" {
				subtype = "mortgage"
			}
			meta := map[string]string{
				"date": loan.Date,
			}
			if propID != "" && propVisible {
				meta["propertyId"] = propID
			}
			if policy.AllowsFieldGroup(VisibilityFieldPropertyUtilities) {
				meta["autopayStatus"] = classifyAutopayAccountStatus(loan.AutopayAccountID, knownAccounts)
				if loan.AutopayAccountID != "" &&
					policy.AllowsGraphNodeKind(GraphNodeAccount) &&
					policy.AllowsDomain("investment-account") {
					if acctRef, err := FormatAssetRef(AssetRefAccount, loan.AutopayAccountID); err == nil {
						if !policy.HasAssetRefFilter() || policy.AllowsAssetRef(acctRef) {
							meta["autopayAccountId"] = loan.AutopayAccountID
						}
					}
				}
			}
			var valPtr *Balance
			if policy.AllowsFieldGroup(VisibilityFieldLoanFinancials) {
				rep, err := lenderReport(ctx, budgetPlan, LoanRegisterRequest{LoanID: loan.ID, Date: req.AsOf})
				if err != nil {
					return HouseholdGraphResult{}, err
				}
				val := KnownBalance(rep.RemainingDebt)
				valPtr = &val
				meta["principalUsd"] = USDFromCents(loan.Principal).String()
				if rep.Escrow != nil {
					meta["escrowBalanceUsd"] = rep.Escrow.Balance.String()
				}
				if loan.MonthlyPI != nil {
					meta["monthlyPIUsd"] = USDFromCents(*loan.MonthlyPI).String()
				}
			}
			g.addNode(GraphNode{
				ID:        loanNodeID,
				Kind:      GraphNodeLoan,
				Subtype:   subtype,
				Label:     loan.ID,
				Valuation: valPtr,
				Metadata:  meta,
			})
		}
	}

	// 6. Insurance policies.
	var visiblePoliciesAsOf []InsurancePolicy
	if policy.AllowsGraphNodeKind(GraphNodePolicy) && policy.AllowsDomain("insurance-policy") {
		policiesAsOf, _, _, err := loadRiskPoliciesAsOfTx(tx, req.AsOf)
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		for _, pol := range policiesAsOf {
			ref, err := pol.Ref()
			if err != nil {
				return HouseholdGraphResult{}, err
			}
			if policy.HasAssetRefFilter() && !policy.AllowsAssetRef(ref) {
				continue
			}
			status := "active"
			if isInsurancePolicyExpired(pol, req.AsOf) {
				status = "expired"
			}
			meta := map[string]string{
				"carrier":           pol.Carrier,
				"coverageAmountUsd": pol.CoverageAmount.String(),
				"deductibleUsd":     pol.Deductible.String(),
				"annualPremiumUsd":  pol.AnnualPremium.String(),
				"renewalDate":       pol.RenewalDate,
				"employerSponsored": strconv.FormatBool(pol.EmployerSponsored),
				"status":            status,
			}
			if pol.TermEndDate != "" {
				meta["termEndDate"] = pol.TermEndDate
			}
			if policy.AllowsFieldGroup(VisibilityFieldInsurancePolicyNumber) && pol.PolicyNumber != "" {
				meta["policyNumber"] = pol.PolicyNumber
			}
			g.addNode(GraphNode{
				ID:       ref.String(),
				Kind:     GraphNodePolicy,
				Subtype:  string(pol.Kind),
				Label:    fmt.Sprintf("%s (%s)", pol.Carrier, pol.Kind),
				Metadata: meta,
			})
			visiblePoliciesAsOf = append(visiblePoliciesAsOf, pol)
		}
	}

	// 7. Equity grants.
	if policy.AllowsGraphNodeKind(GraphNodeGrant) && policy.AllowsDomain("equity-grant") {
		grants, err := equityGrantsAsOfTx(tx, sq, nil, EquityGrantFilter{IncludeArchived: true})
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		for _, rec := range grants {
			grant := rec.Grant
			if grant.Archived || grant.GrantDate > req.AsOf {
				continue
			}
			ref, err := FormatAssetRef(AssetRefGrant, grant.ID)
			if err != nil {
				return HouseholdGraphResult{}, err
			}
			if policy.HasAssetRefFilter() && !policy.AllowsAssetRef(ref) {
				continue
			}
			meta := map[string]string{
				"symbol":    grant.Symbol,
				"owner":     grant.Owner,
				"grantDate": grant.GrantDate,
			}
			if grant.Employer != "" {
				meta["employer"] = grant.Employer
			}
			if policy.AllowsFieldGroup(VisibilityFieldGrantShareDetails) {
				meta["totalShares"] = grant.TotalShares.String()
			}
			g.addNode(GraphNode{
				ID:       ref.String(),
				Kind:     GraphNodeGrant,
				Subtype:  grant.Kind,
				Label:    fmt.Sprintf("%s %s (%s)", grant.Symbol, strings.ToUpper(grant.Kind), grant.ID),
				Metadata: meta,
			})
		}
	}

	// 8. Other assets (filtered by policy domain, kind, and asset-ref rules; preserves known $0.00 vs unknown).
	var visibleOtherAssets []OtherAsset
	if policy.AllowsGraphNodeKind(GraphNodeOtherAsset) && policy.AllowsDomain("other-asset") {
		otherAssets, err := loadOtherAssetsAsOf(ctx, tx, req.AsOf)
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		for _, asset := range otherAssets {
			if !policy.AllowsOtherAsset(asset.Kind) {
				continue
			}
			ref, err := asset.Ref()
			if err != nil {
				return HouseholdGraphResult{}, err
			}
			if policy.HasAssetRefFilter() && !policy.AllowsAssetRef(ref) {
				continue
			}
			var val Balance
			meta := map[string]string{}
			if asset.ValuationUSD != nil && asset.ValuedAsOf != "" && asset.ValuedAsOf <= req.AsOf {
				val = KnownBalance(*asset.ValuationUSD)
				meta["valuedAsOf"] = asset.ValuedAsOf
			} else {
				g.missingInputs = append(g.missingInputs, ref.String())
			}
			if asset.CostBasisUSD != nil && policy.AllowsFieldGroup(VisibilityFieldOtherAssetCostBasis) {
				meta["costBasisUsd"] = asset.CostBasisUSD.String()
			}
			if asset.CustodyNote != "" && policy.AllowsFieldGroup(VisibilityFieldOtherAssetCustodyNote) {
				meta["custodyNote"] = asset.CustodyNote
			}
			if len(meta) == 0 {
				meta = nil
			}
			g.addNode(GraphNode{
				ID:        ref.String(),
				Kind:      GraphNodeOtherAsset,
				Subtype:   string(asset.Kind),
				Label:     asset.Name,
				Valuation: &val,
				Metadata:  meta,
			})
			visibleOtherAssets = append(visibleOtherAssets, asset)
		}
	}

	// 9. Recurring property/continuity obligations.
	type resolvedBillLink struct {
		entry           budget.SavedEntry
		nodeID          string
		resolvedAccount *PropertyPaymentAccountRef
	}
	var visibleBills []resolvedBillLink
	if hasBudgetPlan && wantObligations {
		for _, e := range budgetPlan.Entries {
			if e.ObligationMeta == nil {
				continue
			}
			if e.Start > req.AsOf || (e.End != "" && e.End < req.AsOf) {
				continue
			}
			om := e.ObligationMeta
			_, propVisible := propertyByID[om.LinkedPropertyID]
			if policy.HasAllowAssetRefs() && !propVisible {
				continue
			}
			nodeID, err := FormatGraphNodeID(GraphNodeObligation, e.ID)
			if err != nil {
				return HouseholdGraphResult{}, err
			}
			meta := map[string]string{
				"frequency": e.Frequency,
				"amountUsd": USDFromCents(e.Amount).String(),
			}
			if om.Provider != "" {
				meta["provider"] = om.Provider
			}
			if om.AccountNumberLast4 != "" {
				meta["accountNumberLast4"] = om.AccountNumberLast4
			}
			if om.Autopay != nil {
				meta["autopay"] = strconv.FormatBool(*om.Autopay)
			}
			if om.PaymentMethodRef != "" {
				if acctID, ok := strings.CutPrefix(om.PaymentMethodRef, "account:"); ok && acctID != "" {
					if policy.AllowsGraphNodeKind(GraphNodeAccount) && policy.AllowsDomain("investment-account") {
						if acctRef, err := FormatAssetRef(AssetRefAccount, acctID); err == nil {
							if !policy.HasAssetRefFilter() || policy.AllowsAssetRef(acctRef) {
								meta["paymentMethodRef"] = om.PaymentMethodRef
							}
						}
					}
				} else {
					meta["paymentMethodRef"] = om.PaymentMethodRef
				}
			}
			if om.PortalURL != "" {
				meta["portalUrl"] = om.PortalURL
			}
			if om.LinkedPropertyID != "" && propVisible {
				meta["linkedPropertyId"] = om.LinkedPropertyID
			}
			if om.Notes != "" && policy.AllowsFieldGroup(VisibilityFieldObligationNotes) {
				meta["notes"] = om.Notes
			}
			subtype := e.Category
			if subtype == "" {
				subtype = e.Kind
			}
			g.addNode(GraphNode{
				ID:       nodeID,
				Kind:     GraphNodeObligation,
				Subtype:  subtype,
				Label:    e.Name,
				Metadata: meta,
			})
			resolvedAcct, _, _ := resolveBillPaymentPlumbing(e, cardsByID, knownAccounts)
			visibleBills = append(visibleBills, resolvedBillLink{
				entry:           e,
				nodeID:          nodeID,
				resolvedAccount: resolvedAcct,
			})
		}

		// Ensure explicitly referenced mortgage/bill autopay funding accounts
		// exist as deposit account nodes when permitted by policy (never
		// emitting unrelated daily bank/card register destinations or hidden
		// accounts).
		ensureAutopayAccountNode := func(acctID string) error {
			if acctID == "" {
				return nil
			}
			if !policy.AllowsGraphNodeKind(GraphNodeAccount) || !policy.AllowsDomain("investment-account") {
				return nil
			}
			acctRef, err := FormatAssetRef(AssetRefAccount, acctID)
			if err != nil {
				return nil
			}
			if policy.HasAssetRefFilter() && !policy.AllowsAssetRef(acctRef) {
				return nil
			}
			if _, exists := g.visibleNodeIDs[acctRef.String()]; exists {
				return nil
			}
			g.addNode(GraphNode{
				ID:      acctRef.String(),
				Kind:    GraphNodeAccount,
				Subtype: "deposit",
				Label:   acctID,
			})
			return nil
		}
		for _, loan := range activeLoans {
			if err := ensureAutopayAccountNode(loan.AutopayAccountID); err != nil {
				return HouseholdGraphResult{}, err
			}
		}
		for _, bill := range visibleBills {
			if bill.resolvedAccount != nil {
				if err := ensureAutopayAccountNode(bill.resolvedAccount.AccountID); err != nil {
					return HouseholdGraphResult{}, err
				}
			}
		}
	}

	// 10. Documents (via loadEligibleCheckDocuments + RedactDocumentRefWithPolicy).
	var visibleDocs []evaluatedCheckDocument
	var projectedDocs []ProjectedDocumentRef
	if policy.AllowsGraphNodeKind(GraphNodeDocument) && policy.AllowsDomain("document-ref") {
		eligibleDocs, err := loadEligibleCheckDocuments(ctx, tx, req.AsOf, endOfAsOfDay)
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		type docCandidate struct {
			entry evaluatedCheckDocument
			ref   AssetRef
		}
		candidates := make([]docCandidate, 0, len(eligibleDocs))
		seenDocIDs := make(map[string]struct{}, len(eligibleDocs))
		for _, entry := range eligibleDocs {
			ref, err := entry.doc.Ref()
			if err != nil {
				return HouseholdGraphResult{}, err
			}
			if !policyAllowsDocumentCandidate(policy, entry.doc, ref) {
				continue
			}
			if _, dup := seenDocIDs[ref.String()]; dup {
				continue
			}
			seenDocIDs[ref.String()] = struct{}{}
			candidates = append(candidates, docCandidate{entry: entry, ref: ref})
		}

		surviving := make([]docCandidate, 0, len(candidates))
		if !policy.HasAllowAssetRefs() {
			surviving = candidates
		} else {
			provisionalVisible := g.visibleAssetRefSet()
			for _, c := range candidates {
				if policy.IsAssetRefExplicitlyAllowed(c.ref) {
					provisionalVisible[c.ref] = struct{}{}
				}
			}
			for _, c := range candidates {
				if policy.IsAssetRefExplicitlyAllowed(c.ref) ||
					len(filterVisibleAssetRefsForPolicy(c.entry.doc.LinkedRefs, policy, provisionalVisible)) > 0 {
					surviving = append(surviving, c)
				}
			}
		}

		for _, c := range surviving {
			g.visibleNodeIDs[c.ref.String()] = GraphNodeDocument
		}
		visibleRefs := g.visibleAssetRefSet()
		for _, c := range surviving {
			proj, ok := RedactDocumentRefWithPolicy(c.entry.doc, policy, visibleRefs)
			if !ok {
				delete(g.visibleNodeIDs, c.ref.String())
				continue
			}
			meta := map[string]string{
				"sha256":        proj.SHA256,
				"effectiveDate": proj.EffectiveDate,
				"status":        classifyEvaluatedDocStatus(c.entry),
			}
			if proj.ExpiresOn != "" {
				meta["expiresOn"] = proj.ExpiresOn
			}
			if proj.VerifiedAt != "" {
				meta["verifiedAt"] = proj.VerifiedAt
			}
			if proj.POAType != "" {
				meta["poaType"] = string(proj.POAType)
			}
			if proj.TaxYear > 0 {
				meta["taxYear"] = strconv.Itoa(proj.TaxYear)
			}
			if proj.URI != "" {
				meta["uri"] = proj.URI
			}
			g.nodes = append(g.nodes, GraphNode{
				ID:       c.ref.String(),
				Kind:     GraphNodeDocument,
				Subtype:  string(proj.Kind),
				Label:    proj.Title,
				Metadata: meta,
			})
			visibleDocs = append(visibleDocs, c.entry)
			projectedDocs = append(projectedDocs, proj)
		}
	}

	// 11. Advisor contacts (via ScanAsOf + RedactAdvisorContactWithPolicy).
	var projectedContacts []ProjectedAdvisorContact
	if policy.AllowsGraphNodeKind(GraphNodeContact) && policy.AllowsDomain("advisor-contact") {
		contacts, err := loadAdvisorContactsAsOf(ctx, tx, req.AsOf)
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		visibleRefs := g.visibleAssetRefSet()
		for _, contact := range contacts {
			proj, ok := RedactAdvisorContactWithPolicy(contact, policy, visibleRefs)
			if !ok {
				continue
			}
			nodeID, err := FormatGraphNodeID(GraphNodeContact, proj.ID)
			if err != nil {
				return HouseholdGraphResult{}, err
			}
			meta := map[string]string{}
			if proj.Firm != "" {
				meta["firm"] = proj.Firm
			}
			if proj.Email != "" {
				meta["email"] = proj.Email
			}
			if proj.Phone != "" {
				meta["phone"] = proj.Phone
			}
			if proj.Notes != "" {
				meta["notes"] = proj.Notes
			}
			if len(meta) == 0 {
				meta = nil
			}
			g.addNode(GraphNode{
				ID:       nodeID,
				Kind:     GraphNodeContact,
				Subtype:  string(proj.Role),
				Label:    proj.Name,
				Metadata: meta,
			})
			projectedContacts = append(projectedContacts, proj)
		}
	}

	// === Edges (referentially intact & policy-gated) ===

	// A. Fiduciary appointments (entity -> estate_instrument).
	if policy.AllowsGraphEdgeKind(GraphEdgeFiduciaryAppointment) && policy.AllowsFieldGroup(VisibilityFieldEstateAppointments) {
		for _, inst := range visibleInstruments {
			instNodeID, err := FormatGraphNodeID(GraphNodeEstateInstrument, inst.ID)
			if err != nil {
				return HouseholdGraphResult{}, err
			}
			for _, appt := range inst.Appointments {
				meta := map[string]string{
					"role":     string(appt.Role),
					"priority": strconv.Itoa(appt.Priority),
				}
				if appt.WardRef != "" {
					if _, ok := g.visibleNodeIDs[appt.WardRef.String()]; ok {
						meta["wardRef"] = appt.WardRef.String()
					}
				}
				g.addEdge(GraphEdge{
					Kind:       GraphEdgeFiduciaryAppointment,
					FromNodeID: appt.EntityRef.String(),
					ToNodeID:   instNodeID,
					Label:      fmt.Sprintf("%s #%d", appt.Role, appt.Priority),
					Metadata:   meta,
				})
			}
		}
	}

	// B. Ownership, trust_funding, and ownership-edge beneficiary edges.
	wantOwnership := policy.AllowsGraphEdgeKind(GraphEdgeOwnership)
	wantTrustFunding := policy.AllowsDomain("ownership-edge") && policy.AllowsGraphEdgeKind(GraphEdgeTrustFunding)
	wantOwnershipBeneficiaries := policy.AllowsDomain("ownership-edge") && policy.AllowsGraphEdgeKind(GraphEdgeBeneficiary)
	if wantOwnership || wantTrustFunding || wantOwnershipBeneficiaries {
		ownershipEdges, err := loadOwnershipEdgesAsOf(ctx, tx, req.AsOf)
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		for assetRef, edge := range ownershipEdges {
			assetNodeID := assetRef.String()
			if _, ok := g.visibleNodeIDs[assetNodeID]; !ok {
				continue
			}

			// Ownership edges (when ownership_non_tax_title is denied, emit property and trust tax title only).
			allowOwnership := wantOwnership
			if !policy.AllowsFieldGroup(VisibilityFieldOwnershipNonTaxTitle) &&
				assetRef.Kind() != AssetRefProperty && !edge.CurrentTitling.IsTrust() {
				allowOwnership = false
			}
			if allowOwnership {
				for _, owner := range edge.Owners {
					bps := owner.Bps
					meta := map[string]string{
						"titlingKind": string(edge.CurrentTitling.Kind),
						"bps":         strconv.Itoa(owner.Bps),
					}
					if edge.CurrentTitling.CustodianRef != "" {
						if _, ok := g.visibleNodeIDs[edge.CurrentTitling.CustodianRef.String()]; ok {
							meta["custodianRef"] = edge.CurrentTitling.CustodianRef.String()
						}
					}
					g.addEdge(GraphEdge{
						Kind:       GraphEdgeOwnership,
						FromNodeID: owner.EntityRef.String(),
						ToNodeID:   assetNodeID,
						Label:      fmt.Sprintf("%s (%s)", formatGraphBpsPercent(owner.Bps), edge.CurrentTitling.Kind),
						Bps:        &bps,
						Metadata:   meta,
					})
				}
			}

			// Trust funding edges (funded or pending).
			if wantTrustFunding &&
				(edge.FundingStatus == OwnershipFundingFunded || edge.FundingStatus == OwnershipFundingPending) {
				var trustEntityRef AssetRef
				if edge.FundingStatus == OwnershipFundingFunded && len(edge.CurrentTitling.HolderRefs) == 1 {
					trustEntityRef = edge.CurrentTitling.HolderRefs[0]
				} else if edge.FundingStatus == OwnershipFundingPending && len(edge.TargetTitling.HolderRefs) == 1 {
					trustEntityRef = edge.TargetTitling.HolderRefs[0]
				}
				if trustEntityRef != "" {
					meta := map[string]string{
						"fundingStatus": string(edge.FundingStatus),
					}
					if _, ok := g.visibleNodeIDs[trustEntityRef.String()]; ok {
						meta["trustEntityRef"] = trustEntityRef.String()
					}
					instIDs := trustInstrumentsByEntity[trustEntityRef]
					if len(instIDs) > 0 {
						for _, instID := range instIDs {
							g.addEdge(GraphEdge{
								Kind:       GraphEdgeTrustFunding,
								FromNodeID: instID,
								ToNodeID:   assetNodeID,
								Label:      string(edge.FundingStatus),
								Metadata:   cloneStringMap(meta),
							})
						}
					} else {
						g.addEdge(GraphEdge{
							Kind:       GraphEdgeTrustFunding,
							FromNodeID: trustEntityRef.String(),
							ToNodeID:   assetNodeID,
							Label:      string(edge.FundingStatus),
							Metadata:   meta,
						})
					}
				}
			}

			// Ownership-edge beneficiary edges.
			if wantOwnershipBeneficiaries &&
				edge.Beneficiaries.EffectiveApplicability() == BeneficiaryApplicabilityDesignated {
				addBeneficiaryEdges(g, assetNodeID, "primary", edge.Beneficiaries.Primary)
				addBeneficiaryEdges(g, assetNodeID, "contingent", edge.Beneficiaries.Contingent)
			}
		}
	}

	// C. Insurance policy edges (insured_by, insures_asset, beneficiary, document_provenance, payment_autopay).
	for _, pol := range visiblePoliciesAsOf {
		policyRef, err := pol.Ref()
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		policyNodeID := policyRef.String()
		if _, ok := g.visibleNodeIDs[policyNodeID]; !ok {
			continue
		}
		if insuredRef, err := FormatAssetRef(AssetRefEntity, pol.InsuredEntityID); err == nil {
			g.addEdge(GraphEdge{
				Kind:       GraphEdgeInsuredBy,
				FromNodeID: insuredRef.String(),
				ToNodeID:   policyNodeID,
				Label:      "insured",
				Metadata: map[string]string{
					"policyKind": string(pol.Kind),
				},
			})
		}
		if pol.LinkedAssetRef != "" {
			g.addEdge(GraphEdge{
				Kind:       GraphEdgeInsuresAsset,
				FromNodeID: policyNodeID,
				ToNodeID:   pol.LinkedAssetRef,
				Label:      string(pol.Kind),
			})
		}
		if pol.Beneficiaries != nil && policy.AllowsGraphEdgeKind(GraphEdgeBeneficiary) {
			for _, share := range pol.Beneficiaries.Primary {
				if benRef, err := FormatAssetRef(AssetRefEntity, share.EntityID); err == nil {
					bps := share.Bps
					g.addEdge(GraphEdge{
						Kind:       GraphEdgeBeneficiary,
						FromNodeID: policyNodeID,
						ToNodeID:   benRef.String(),
						Label:      fmt.Sprintf("primary %s", formatGraphBpsPercent(share.Bps)),
						Bps:        &bps,
						Metadata: map[string]string{
							"tier": "primary",
							"bps":  strconv.Itoa(share.Bps),
						},
					})
				}
			}
			for _, share := range pol.Beneficiaries.Contingent {
				if benRef, err := FormatAssetRef(AssetRefEntity, share.EntityID); err == nil {
					bps := share.Bps
					g.addEdge(GraphEdge{
						Kind:       GraphEdgeBeneficiary,
						FromNodeID: policyNodeID,
						ToNodeID:   benRef.String(),
						Label:      fmt.Sprintf("contingent %s", formatGraphBpsPercent(share.Bps)),
						Bps:        &bps,
						Metadata: map[string]string{
							"tier": "contingent",
							"bps":  strconv.Itoa(share.Bps),
						},
					})
				}
			}
		}
		if pol.LinkedExpenseID != "" {
			if obNodeID, err := FormatGraphNodeID(GraphNodeObligation, pol.LinkedExpenseID); err == nil {
				g.addEdge(GraphEdge{
					Kind:       GraphEdgePaymentAutopay,
					FromNodeID: obNodeID,
					ToNodeID:   policyNodeID,
					Label:      "premium_payment",
				})
			}
		}
		for _, docID := range pol.DocumentRefIDs {
			if docRef, err := FormatAssetRef(AssetRefDoc, docID); err == nil {
				g.addEdge(GraphEdge{
					Kind:       GraphEdgeDocumentProvenance,
					FromNodeID: docRef.String(),
					ToNodeID:   policyNodeID,
					Label:      "policy_document",
				})
			}
		}
	}

	// D. Secured-by and payment-autopay edges for loans and obligations.
	for _, loan := range activeLoans {
		loanNodeID, err := FormatGraphNodeID(GraphNodeLoan, loan.ID)
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		propID := loan.PropertyID
		if propID == "" {
			propID = propertyLinkedLoanIDs[loan.ID]
		}
		if propID != "" {
			if propRef, err := FormatAssetRef(AssetRefProperty, propID); err == nil {
				g.addEdge(GraphEdge{
					Kind:       GraphEdgeSecuredBy,
					FromNodeID: loanNodeID,
					ToNodeID:   propRef.String(),
					Label:      "secured_by",
				})
			}
		}
		if loan.AutopayAccountID != "" {
			if acctRef, err := FormatAssetRef(AssetRefAccount, loan.AutopayAccountID); err == nil {
				g.addEdge(GraphEdge{
					Kind:       GraphEdgePaymentAutopay,
					FromNodeID: acctRef.String(),
					ToNodeID:   loanNodeID,
					Label:      "mortgage_autopay",
					Metadata:   map[string]string{"method": "direct"},
				})
			}
		}
	}

	for _, bill := range visibleBills {
		if bill.entry.ObligationMeta.LinkedPropertyID != "" {
			if propRef, err := FormatAssetRef(AssetRefProperty, bill.entry.ObligationMeta.LinkedPropertyID); err == nil {
				label := "property_obligation"
				if bill.entry.ObligationMeta.Autopay != nil && *bill.entry.ObligationMeta.Autopay {
					label = "property_autopay"
				}
				g.addEdge(GraphEdge{
					Kind:       GraphEdgePaymentAutopay,
					FromNodeID: bill.nodeID,
					ToNodeID:   propRef.String(),
					Label:      label,
				})
			}
		}
		if bill.resolvedAccount != nil {
			if acctRef, err := FormatAssetRef(AssetRefAccount, bill.resolvedAccount.AccountID); err == nil {
				meta := map[string]string{"method": "direct"}
				if bill.resolvedAccount.ViaCardID != "" {
					meta["method"] = "card"
					meta["viaCardId"] = bill.resolvedAccount.ViaCardID
				}
				g.addEdge(GraphEdge{
					Kind:       GraphEdgePaymentAutopay,
					FromNodeID: acctRef.String(),
					ToNodeID:   bill.nodeID,
					Label:      "bill_payment",
					Metadata:   meta,
				})
			}
		}
	}

	// E. Document provenance edges (from DocumentRef.LinkedRefs and OtherAsset.DocumentRefIDs).
	for _, doc := range projectedDocs {
		docRef, err := FormatAssetRef(AssetRefDoc, doc.ID)
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		for _, targetRef := range doc.LinkedRefs {
			g.addEdge(GraphEdge{
				Kind:       GraphEdgeDocumentProvenance,
				FromNodeID: docRef.String(),
				ToNodeID:   targetRef.String(),
				Label:      string(doc.Kind),
			})
		}
	}
	for _, asset := range visibleOtherAssets {
		assetRef, err := asset.Ref()
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		for _, docID := range asset.DocumentRefIDs {
			if docRef, err := FormatAssetRef(AssetRefDoc, docID); err == nil {
				g.addEdge(GraphEdge{
					Kind:       GraphEdgeDocumentProvenance,
					FromNodeID: docRef.String(),
					ToNodeID:   assetRef.String(),
					Label:      "asset_document",
				})
			}
		}
	}

	// F. Advisor link edges (from ProjectedAdvisorContact.LinkedRefs).
	for _, contact := range projectedContacts {
		contactNodeID, err := FormatGraphNodeID(GraphNodeContact, contact.ID)
		if err != nil {
			return HouseholdGraphResult{}, err
		}
		for _, targetRef := range contact.LinkedRefs {
			g.addEdge(GraphEdge{
				Kind:       GraphEdgeAdvisorLink,
				FromNodeID: contactNodeID,
				ToNodeID:   targetRef.String(),
				Label:      string(contact.Role),
			})
		}
	}

	// === Scoped Health Flags (reusing existing engines directly) ===
	if req.EffectiveIncludeHealthFlags() {
		if err := collectGraphHealthFlags(ctx, tx, g, req, visibleDocs, visiblePoliciesAsOf); err != nil {
			return HouseholdGraphResult{}, err
		}
	}

	// === Canonical Sorting, Completeness, Summary, and Post-Redaction Digest ===
	slices.SortFunc(g.nodes, compareGraphNode)
	edges := canonicalizeGraphEdges(g.edges)
	healthFlags := canonicalizeGraphHealthFlags(g.healthFlags)

	slices.Sort(g.missingInputs)
	missingInputs := slices.Compact(g.missingInputs)
	if missingInputs == nil {
		missingInputs = []string{}
	}

	completeness := GraphCompleteness{
		Complete:      len(missingInputs) == 0,
		MissingInputs: missingInputs,
	}

	summary := buildGraphSummary(g.nodes, edges, healthFlags)

	digest, err := computeGraphDigest(HouseholdGraphSchemaVersion, req.AsOf, scopeMeta, completeness, g.nodes, edges, healthFlags)
	if err != nil {
		return HouseholdGraphResult{}, err
	}

	return HouseholdGraphResult{
		SchemaVersion: HouseholdGraphSchemaVersion,
		AsOf:          req.AsOf,
		GraphDigest:   digest,
		ScopeMeta:     scopeMeta,
		Completeness:  completeness,
		Nodes:         g.nodes,
		Edges:         edges,
		HealthFlags:   healthFlags,
		Summary:       summary,
	}, nil
}

func loadEstateInstrumentsAsOf(
	ctx context.Context,
	tx household.Reader,
	asOf string,
) ([]EstateInstrument, error) {
	rows, err := ScanAsOf[EstateInstrument](
		tx,
		estateInstrumentRevisionCollection,
		nil,
		AsOfQuery{
			EffectiveDate:     asOf,
			IncludeTombstoned: false,
		},
		ownershipSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, wrapCorruptStoredRecord("estate_instrument", asOf, err)
	}
	out := make([]EstateInstrument, 0, len(rows))
	for _, rec := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(rec.EntityParts) != 1 || rec.EntityParts[0] == "" {
			return nil, fmt.Errorf("corrupt estate_instrument key %v", rec.EntityParts)
		}
		if rec.Envelope.Status != EnvelopeStatusActive {
			continue
		}
		key := rec.EntityParts[0]
		if rec.Envelope.Payload.ID != key {
			return nil, fmt.Errorf("corrupt estate_instrument %q (/id): payload id %q does not match key", key, rec.Envelope.Payload.ID)
		}
		inst := cloneNormalizedEstateInstrument(rec.Envelope.Payload)
		if err := inst.Validate(); err != nil {
			return nil, wrapCorruptStoredRecord("estate_instrument", key, err)
		}
		out = append(out, inst)
	}
	return out, nil
}

func loadOtherAssetsAsOf(
	ctx context.Context,
	tx household.Reader,
	asOf string,
) ([]OtherAsset, error) {
	rows, err := ScanAsOf[OtherAsset](
		tx,
		otherAssetRevisionCollection,
		nil,
		AsOfQuery{
			EffectiveDate:     asOf,
			IncludeTombstoned: false,
		},
		OtherAssetSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, wrapCorruptStoredRecord("other_asset", asOf, err)
	}
	out := make([]OtherAsset, 0, len(rows))
	for _, rec := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(rec.EntityParts) != 1 || rec.EntityParts[0] == "" {
			return nil, fmt.Errorf("corrupt other_asset key %v", rec.EntityParts)
		}
		if rec.Envelope.Status != EnvelopeStatusActive {
			continue
		}
		key := rec.EntityParts[0]
		if rec.Envelope.Payload.ID != key {
			return nil, fmt.Errorf("corrupt other_asset %q (/id): payload id %q does not match key", key, rec.Envelope.Payload.ID)
		}
		canon, err := rec.Envelope.Payload.Canonical()
		if err != nil {
			return nil, wrapCorruptStoredRecord("other_asset", key, err)
		}
		out = append(out, canon)
	}
	return out, nil
}

func loadAdvisorContactsAsOf(
	ctx context.Context,
	tx household.Reader,
	asOf string,
) ([]AdvisorContact, error) {
	rows, err := ScanAsOf[AdvisorContact](
		tx,
		advisorContactRevisionCollection,
		nil,
		AsOfQuery{
			EffectiveDate:     asOf,
			IncludeTombstoned: false,
		},
		documentSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, wrapCorruptStoredRecord("advisor_contact", asOf, err)
	}
	out := make([]AdvisorContact, 0, len(rows))
	for _, rec := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(rec.EntityParts) != 1 || rec.EntityParts[0] == "" {
			return nil, fmt.Errorf("corrupt advisor_contact key %v", rec.EntityParts)
		}
		if rec.Envelope.Status != EnvelopeStatusActive {
			continue
		}
		key := rec.EntityParts[0]
		if rec.Envelope.Payload.ID != key {
			return nil, fmt.Errorf("corrupt advisor_contact %q (/id): payload id %q does not match key", key, rec.Envelope.Payload.ID)
		}
		canon, err := rec.Envelope.Payload.Canonical()
		if err != nil {
			return nil, wrapCorruptStoredRecord("advisor_contact", key, err)
		}
		out = append(out, canon)
	}
	return out, nil
}

func loadActiveRealEstatePropertiesAsOf(
	tx household.Reader,
	sq storage.AsOfQuery,
	asOf string,
	marketValues map[string]USD,
) ([]RealEstateProperty, error) {
	propRecords, err := realEstatePropertiesAsOfTx(tx, sq, nil, RealEstatePropertyFilter{IncludeArchived: true})
	if err != nil {
		return nil, err
	}
	activeList := make([]RealEstateProperty, 0, len(propRecords))
	activeByID := make(map[string]RealEstateProperty, len(propRecords))
	inactiveByID := make(map[string]RealEstateProperty)

	for _, rec := range propRecords {
		prop := rec.Property
		if prop.Archived || prop.PurchaseDate > asOf {
			inactiveByID[prop.ID] = prop
			continue
		}
		activeList = append(activeList, prop)
		activeByID[prop.ID] = prop
	}

	if len(marketValues) > 0 {
		ids := make([]string, 0, len(marketValues))
		for id := range marketValues {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			if _, ok := activeByID[id]; ok {
				continue
			}
			if inactive, existed := inactiveByID[id]; existed {
				if inactive.Archived {
					return nil, contractjson.At("realEstateMarketValues", contractjson.At(id, fmt.Errorf("real estate property %q is archived as of %s", id, asOf)))
				}
				return nil, contractjson.At("realEstateMarketValues", contractjson.At(id, fmt.Errorf("real estate property %q is not yet purchased as of %s", id, asOf)))
			}
			return nil, contractjson.At("realEstateMarketValues", contractjson.At(id, fmt.Errorf("unknown real estate property %q", id)))
		}
	}
	return activeList, nil
}

func propertyAdjustedBasisCents(prop RealEstateProperty) (int64, error) {
	sum, err := checkedAdd64(prop.PurchasePrice.Cents(), prop.ClosingCosts.Cents())
	if err != nil {
		return 0, wrapCorruptStoredRecord("real_estate_property", prop.ID, err)
	}
	sum, err = checkedAdd64(sum, prop.CapitalImprovements.Cents())
	if err != nil {
		return 0, wrapCorruptStoredRecord("real_estate_property", prop.ID, err)
	}
	if prop.CostBasisAdjustmentUSD != nil {
		sum, err = checkedAdd64(sum, prop.CostBasisAdjustmentUSD.Cents())
		if err != nil {
			return 0, wrapCorruptStoredRecord("real_estate_property", prop.ID, err)
		}
	}
	return sum, nil
}

func addInvestmentAccountNodes(
	ctx context.Context,
	tx household.Reader,
	g *graphBuilder,
	investBalByID map[string]Balance,
) error {
	return scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		history, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}
		d, ok := valuationAsOf(history, g.asOf)
		if !ok {
			if !current.Account.Archived && current.Account.AsOf == "" {
				d = current
			} else {
				return nil
			}
		}
		if d.Account.Archived {
			return nil
		}
		ref, err := FormatAssetRef(AssetRefAccount, d.Account.ID)
		if err != nil {
			return err
		}
		if g.policy.HasAssetRefFilter() && !g.policy.AllowsAssetRef(ref) {
			return nil
		}
		bal := investBalByID[d.Account.ID]
		if _, known := bal.Value(); !known {
			g.missingInputs = append(g.missingInputs, ref.String())
		}

		label := d.Account.Name
		if label == "" {
			label = d.Account.ID
		}
		meta := map[string]string{}
		if d.Account.Institution != "" {
			meta["institution"] = d.Account.Institution
		}
		if len(d.Account.Owners) > 0 {
			owners := slices.Clone(d.Account.Owners)
			slices.Sort(owners)
			meta["owners"] = strings.Join(owners, ",")
		}
		if d.Account.AsOf != "" {
			meta["asOf"] = d.Account.AsOf
		}
		if g.policy.AllowsFieldGroup(VisibilityFieldAccountTaxBasis) {
			if d.Account.OpenedOn != "" {
				meta["openedOn"] = d.Account.OpenedOn
			}
			if len(d.Account.Holdings) > 0 {
				meta["holdingCount"] = strconv.Itoa(len(d.Account.Holdings))
			}
			if d.Account.ContributionBasis != nil {
				meta["contributionBasisUsd"] = d.Account.ContributionBasis.String()
			}
			if d.Account.DesignatedRothBalance != nil {
				meta["designatedRothBalanceUsd"] = d.Account.DesignatedRothBalance.String()
			}
			if d.Account.DesignatedRothBasis != nil {
				meta["designatedRothBasisUsd"] = d.Account.DesignatedRothBasis.String()
			}
		}
		if len(meta) == 0 {
			meta = nil
		}
		g.addNode(GraphNode{
			ID:        ref.String(),
			Kind:      GraphNodeAccount,
			Subtype:   d.Account.Kind,
			Label:     label,
			Valuation: &bal,
			Metadata:  meta,
		})
		return nil
	})
}

func formatEstateInstrumentNodeLabel(inst EstateInstrument, entities map[AssetRef]HouseholdEntity) string {
	if len(inst.SubjectRefs) == 1 {
		if ent, ok := entities[inst.SubjectRefs[0]]; ok && ent.DisplayName != "" {
			return fmt.Sprintf("%s (%s)", ent.DisplayName, inst.Kind)
		}
	}
	return fmt.Sprintf("%s (%s)", inst.ID, inst.Kind)
}

func addBeneficiaryEdges(g *graphBuilder, fromNodeID, tier string, shares []OwnershipShare) {
	for _, share := range shares {
		bps := share.Bps
		g.addEdge(GraphEdge{
			Kind:       GraphEdgeBeneficiary,
			FromNodeID: fromNodeID,
			ToNodeID:   share.EntityRef.String(),
			Label:      fmt.Sprintf("%s %s", tier, formatGraphBpsPercent(share.Bps)),
			Bps:        &bps,
			Metadata: map[string]string{
				"tier": tier,
				"bps":  strconv.Itoa(share.Bps),
			},
		})
	}
}

func collectGraphHealthFlags(
	ctx context.Context,
	tx household.Reader,
	g *graphBuilder,
	req HouseholdGraphRequest,
	visibleDocs []evaluatedCheckDocument,
	visiblePoliciesAsOf []InsurancePolicy,
) error {
	// 1. Ownership flags directly from auditHouseholdOwnershipTx.
	if g.policy.AllowsHealthFlagCategory(GraphFlagCategoryOwnership) && g.policy.AllowsDomain("ownership-edge") {
		auditRes, err := auditHouseholdOwnershipTx(ctx, tx)
		if err != nil {
			return err
		}
		for _, finding := range auditRes.Findings {
			if flag, ok := mapOwnershipFindingToGraphFlag(finding); ok {
				g.addHealthFlag(flag)
			}
		}
	}

	// 2. Document flags directly from visible policy-filtered documents.
	if g.policy.AllowsHealthFlagCategory(GraphFlagCategoryDocuments) && g.policy.AllowsDomain("document-ref") {
		for _, entry := range visibleDocs {
			docRef, err := entry.doc.Ref()
			if err != nil {
				return err
			}
			if entry.expired {
				g.addHealthFlag(GraphHealthFlag{
					Code:     "document_expired",
					Severity: GraphFlagSeverityAction,
					Category: GraphFlagCategoryDocuments,
					NodeID:   docRef.String(),
					Message:  fmt.Sprintf("document %q expired on %s", entry.doc.ID, entry.doc.ExpiresOn),
				})
			} else if !entry.verified {
				g.addHealthFlag(GraphHealthFlag{
					Code:     "document_unverified",
					Severity: GraphFlagSeverityWarning,
					Category: GraphFlagCategoryDocuments,
					NodeID:   docRef.String(),
					Message:  fmt.Sprintf("document %q is not verified on or before %s", entry.doc.ID, g.asOf),
				})
			}
		}
	}

	// 3. Coverage flags directly from assessHouseholdRiskTx.
	if g.policy.AllowsHealthFlagCategory(GraphFlagCategoryCoverage) &&
		g.policy.AllowsDomain("insurance-policy") &&
		g.policy.AllowsGraphNodeKind(GraphNodePolicy) {
		riskRes, err := assessHouseholdRiskTx(ctx, tx, AssessHouseholdRiskRequest{
			AsOf:                   req.AsOf,
			RealEstateMarketValues: req.RealEstateMarketValues,
		})
		if err != nil {
			return err
		}
		collectCoverageHealthFlags(g, riskRes, visiblePoliciesAsOf)
	}

	// 4. Continuity and missing_property_deed flags directly from propertySummaryTx.
	needContinuity := g.policy.AllowsHealthFlagCategory(GraphFlagCategoryContinuity)
	needDeedGaps := g.policy.AllowsHealthFlagCategory(GraphFlagCategoryDocuments) &&
		g.policy.AllowsDomain("document-ref") &&
		g.policy.AllowsDocumentRef(DocumentKindDeed, "")
	if (needContinuity || needDeedGaps) &&
		g.policy.AllowsGraphNodeKind(GraphNodeProperty) &&
		g.policy.AllowsDomain("real-estate-property") {
		propSummary, err := propertySummaryTx(ctx, tx, PropertySummaryRequest{AsOf: req.AsOf}, g.endOfAsOfDay)
		if err != nil {
			return err
		}
		for _, item := range propSummary.Properties {
			propRef, err := FormatAssetRef(AssetRefProperty, item.Property.ID)
			if err != nil {
				return err
			}
			propNodeID := propRef.String()
			if _, ok := g.visibleNodeIDs[propNodeID]; !ok {
				continue
			}
			for _, gap := range item.Completeness.Gaps {
				switch gap.Code {
				case PropertyGapMissingDeed:
					if needDeedGaps {
						g.addHealthFlag(GraphHealthFlag{
							Code:     "missing_property_deed",
							Severity: GraphFlagSeverityWarning,
							Category: GraphFlagCategoryDocuments,
							NodeID:   propNodeID,
							Message:  fmt.Sprintf("property %q has no active deed document linked", item.Property.ID),
						})
					}
				case PropertyGapMissingMortgageAutopay:
					if needContinuity {
						loanID := strings.TrimPrefix(gap.SubjectRef, "loan:")
						if loanNodeID, err := FormatGraphNodeID(GraphNodeLoan, loanID); err == nil {
							g.addHealthFlag(GraphHealthFlag{
								Code:     "missing_mortgage_autopay",
								Severity: GraphFlagSeverityWarning,
								Category: GraphFlagCategoryContinuity,
								NodeID:   loanNodeID,
								Message:  fmt.Sprintf("mortgage %q has no autopay account configured", loanID),
							})
						}
					}
				case PropertyGapUnconfiguredBillAutopay:
					if needContinuity {
						billID := strings.TrimPrefix(gap.SubjectRef, "bill:")
						if obNodeID, err := FormatGraphNodeID(GraphNodeObligation, billID); err == nil {
							g.addHealthFlag(GraphHealthFlag{
								Code:     "unconfigured_bill_autopay",
								Severity: GraphFlagSeverityWarning,
								Category: GraphFlagCategoryContinuity,
								NodeID:   obNodeID,
								Message:  fmt.Sprintf("recurring bill %q has incomplete autopay configuration", billID),
							})
						}
					}
				case PropertyGapMissingCardAutopay:
					if needContinuity {
						cardID := strings.TrimPrefix(gap.SubjectRef, "card:")
						g.addHealthFlag(GraphHealthFlag{
							Code:     "missing_card_autopay",
							Severity: GraphFlagSeverityWarning,
							Category: GraphFlagCategoryContinuity,
							NodeID:   propNodeID,
							Message:  fmt.Sprintf("card %q paying bill for property %q has no autopay account configured", cardID, item.Property.ID),
						})
					}
				}
			}
		}
	}

	return nil
}

func mapOwnershipFindingToGraphFlag(finding OwnershipAuditFinding) (GraphHealthFlag, bool) {
	nodeID := finding.Ref.String()
	switch finding.Code {
	case OwnershipFindingPendingTrustRetitling:
		return GraphHealthFlag{
			Code:     "pending_trust_retitling",
			Severity: GraphFlagSeverityAction,
			Category: GraphFlagCategoryOwnership,
			NodeID:   nodeID,
			Message:  fmt.Sprintf("asset %s has pending trust retitling", nodeID),
		}, true
	case OwnershipFindingMissingEdge:
		return GraphHealthFlag{
			Code:     "missing_ownership_edge",
			Severity: GraphFlagSeverityAction,
			Category: GraphFlagCategoryOwnership,
			NodeID:   nodeID,
			Message:  fmt.Sprintf("asset %s has no recorded ownership edge", nodeID),
		}, true
	case OwnershipFindingMissingPrimary:
		return GraphHealthFlag{
			Code:     "missing_primary_beneficiary",
			Severity: GraphFlagSeverityAction,
			Category: GraphFlagCategoryOwnership,
			NodeID:   nodeID,
			Message:  fmt.Sprintf("asset %s has no primary beneficiary designated", nodeID),
		}, true
	case OwnershipFindingMissingContingent:
		return GraphHealthFlag{
			Code:     "missing_contingent_beneficiary",
			Severity: GraphFlagSeverityWarning,
			Category: GraphFlagCategoryOwnership,
			NodeID:   nodeID,
			Message:  fmt.Sprintf("asset %s has no contingent beneficiary designated", nodeID),
		}, true
	case OwnershipFindingUnverifiedTitle:
		return GraphHealthFlag{
			Code:     "unverified_title",
			Severity: GraphFlagSeverityWarning,
			Category: GraphFlagCategoryOwnership,
			NodeID:   nodeID,
			Message:  fmt.Sprintf("asset %s titling has not been affirmatively verified", nodeID),
		}, true
	case OwnershipFindingDesignationUnverified:
		return GraphHealthFlag{
			Code:     "designation_unverified",
			Severity: GraphFlagSeverityWarning,
			Category: GraphFlagCategoryOwnership,
			NodeID:   nodeID,
			Message:  fmt.Sprintf("asset %s beneficiary designation status is unverified", nodeID),
		}, true
	case OwnershipFindingPotentialProbate:
		return GraphHealthFlag{
			Code:     "potential_probate_review",
			Severity: GraphFlagSeverityWarning,
			Category: GraphFlagCategoryOwnership,
			NodeID:   nodeID,
			Message:  fmt.Sprintf("asset %s may require probate transfer review", nodeID),
		}, true
	default:
		return GraphHealthFlag{}, false
	}
}

func collectCoverageHealthFlags(
	g *graphBuilder,
	riskRes AssessHouseholdRiskResult,
	policiesAsOf []InsurancePolicy,
) {
	// Expired policies (from all policies as of AsOf and LifeAndExpiry.TermPolicies).
	expiredPolicies := make(map[string]string)
	for _, tp := range riskRes.LifeAndExpiry.TermPolicies {
		if tp.Status == lifePolicyStatusExpired {
			expiredPolicies[tp.PolicyID] = tp.TermEndDate
		}
	}
	for _, p := range policiesAsOf {
		if isInsurancePolicyExpired(p, g.asOf) {
			expiredPolicies[p.ID] = p.TermEndDate
		}
	}
	for policyID, termEnd := range expiredPolicies {
		if ref, err := FormatAssetRef(AssetRefPolicy, policyID); err == nil {
			g.addHealthFlag(GraphHealthFlag{
				Code:     "policy_expired",
				Severity: GraphFlagSeverityAction,
				Category: GraphFlagCategoryCoverage,
				NodeID:   ref.String(),
				Message:  fmt.Sprintf("insurance policy %q expired on %s", policyID, termEnd),
			})
		}
	}

	var (
		hasUmbrellaGap    bool
		hasEmployerLife   bool
		termEndByPolicyID = make(map[string]string, len(riskRes.LifeAndExpiry.TermPolicies))
	)
	for _, tp := range riskRes.LifeAndExpiry.TermPolicies {
		termEndByPolicyID[tp.PolicyID] = tp.TermEndDate
	}

	for _, diag := range riskRes.Diagnostics {
		switch diag.Code {
		case "term_life_expiring_soon":
			policyID := strings.TrimPrefix(diag.SubjectRef, "policy:")
			if ref, err := FormatAssetRef(AssetRefPolicy, policyID); err == nil {
				termEnd := termEndByPolicyID[policyID]
				msg := fmt.Sprintf("term life policy %q is approaching expiration", policyID)
				if termEnd != "" {
					msg = fmt.Sprintf("term life policy %q expires on %s", policyID, termEnd)
				}
				g.addHealthFlag(GraphHealthFlag{
					Code:     "policy_term_expiring",
					Severity: GraphFlagSeverityAction,
					Category: GraphFlagCategoryCoverage,
					NodeID:   ref.String(),
					Message:  msg,
				})
			}
		case "missing_life_beneficiaries":
			policyID := strings.TrimPrefix(diag.SubjectRef, "policy:")
			if ref, err := FormatAssetRef(AssetRefPolicy, policyID); err == nil {
				g.addHealthFlag(GraphHealthFlag{
					Code:     "missing_policy_beneficiary",
					Severity: GraphFlagSeverityWarning,
					Category: GraphFlagCategoryCoverage,
					NodeID:   ref.String(),
					Message:  fmt.Sprintf("active policy %q has no primary beneficiaries designated", policyID),
				})
			}
		case "employer_dependent_life_coverage":
			hasEmployerLife = true
		case "umbrella_liability_gap", "missing_umbrella_policy":
			hasUmbrellaGap = true
		}
	}

	emitEmployerOnlyLife := false
	if g.policy.HasAssetRefFilter() {
		var visibleEmployerCents, visiblePortableCents int64
		for _, pol := range policiesAsOf {
			if (pol.Kind != InsurancePolicyTermLife && pol.Kind != InsurancePolicyPermLife) || isInsurancePolicyExpired(pol, g.asOf) {
				continue
			}
			if pol.EmployerSponsored {
				visibleEmployerCents += pol.CoverageAmount.Cents()
			} else {
				visiblePortableCents += pol.CoverageAmount.Cents()
			}
		}
		emitEmployerOnlyLife = visibleEmployerCents > 0 && visiblePortableCents == 0
	} else {
		emitEmployerOnlyLife = hasEmployerLife ||
			(riskRes.LifeAndExpiry.EmployerSponsoredLifeCoverageUSD.Cents() > 0 &&
				riskRes.LifeAndExpiry.PortableLifeCoverageUSD.Cents() == 0)
	}
	if emitEmployerOnlyLife {
		g.addHealthFlag(GraphHealthFlag{
			Code:     "employer_only_life_coverage",
			Severity: GraphFlagSeverityWarning,
			Category: GraphFlagCategoryCoverage,
			Message:  "active life insurance coverage depends on employer-sponsored policies that lapse on job change",
		})
	}

	if hasUmbrellaGap {
		msg := "active umbrella liability coverage is below recommended household target"
		if allowUmbrellaGapAmount(g.policy) {
			if gap, known := riskRes.Umbrella.RecommendedGapUSD.Value(); known && gap.Cents() > 0 {
				msg = fmt.Sprintf("active umbrella liability coverage is $%s below recommended household target", gap.String())
			}
		}
		g.addHealthFlag(GraphHealthFlag{
			Code:     "umbrella_coverage_gap",
			Severity: GraphFlagSeverityAction,
			Category: GraphFlagCategoryCoverage,
			Message:  msg,
		})
	}
}

func buildGraphSummary(
	nodes []GraphNode,
	edges []GraphEdge,
	flags []GraphHealthFlag,
) GraphSummary {
	nodeCounts := make(map[GraphNodeKind]int)
	for _, n := range nodes {
		nodeCounts[n.Kind]++
	}
	edgeCounts := make(map[GraphEdgeKind]int)
	for _, e := range edges {
		edgeCounts[e.Kind]++
	}
	var actionCount, warningCount, infoCount int
	for _, f := range flags {
		switch f.Severity {
		case GraphFlagSeverityAction:
			actionCount++
		case GraphFlagSeverityWarning:
			warningCount++
		case GraphFlagSeverityInfo:
			infoCount++
		}
	}
	return GraphSummary{
		NodeCount:        len(nodes),
		EdgeCount:        len(edges),
		HealthFlagCount:  len(flags),
		NodeCountsByKind: nodeCounts,
		EdgeCountsByKind: edgeCounts,
		ActionFlagCount:  actionCount,
		WarningFlagCount: warningCount,
		InfoFlagCount:    infoCount,
	}
}

type graphDigestPayload struct {
	SchemaVersion int                 `json:"schemaVersion"`
	AsOf          string              `json:"asOf"`
	ScopeMeta     ScopeProjectionMeta `json:"scopeMeta"`
	Completeness  GraphCompleteness   `json:"completeness"`
	Nodes         []GraphNode         `json:"nodes"`
	Edges         []GraphEdge         `json:"edges"`
	HealthFlags   []GraphHealthFlag   `json:"healthFlags"`
}

func computeGraphDigest(
	schemaVersion int,
	asOf string,
	scopeMeta ScopeProjectionMeta,
	completeness GraphCompleteness,
	nodes []GraphNode,
	edges []GraphEdge,
	healthFlags []GraphHealthFlag,
) (string, error) {
	raw, err := json.Marshal(graphDigestPayload{
		SchemaVersion: schemaVersion,
		AsOf:          asOf,
		ScopeMeta:     scopeMeta,
		Completeness:  completeness,
		Nodes:         nodes,
		Edges:         edges,
		HealthFlags:   healthFlags,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
