package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// InventoryRebalanceRequest selects an explicit household policy and statement revisions.
// Percentages are fractions. Only the selected accounts participate. When Targets
// and/or RebalanceBandPct are omitted, RebalanceWithAccounts inherits defaults from
// the active HouseholdMandate if one is saved.
type InventoryRebalanceRequest struct {
	AccountIDs            []string             `json:"accountIds"`
	ExpectedRevisions     map[string]Revision  `json:"expectedRevisions,omitempty"`
	Targets               []RebalancingTargets `json:"targets,omitempty"`
	FilingStatus          FilingStatus         `json:"filingStatus"`
	OrdinaryTaxableIncome USD                  `json:"ordinaryTaxableIncome"`
	MAGI                  *USD                 `json:"magi,omitempty"`
	RebalanceBandPct      *float64             `json:"rebalanceBandPct,omitempty"`
	TaxYear               *int                 `json:"taxYear,omitempty"`
}

type InventoryRebalanceResult struct {
	Sources        []InvestmentAccountDetail   `json:"sources"`
	Missing        []string                    `json:"missing,omitempty"`
	Proposal       *InventoryRebalanceProposal `json:"proposal,omitempty"`
	MandateApplied *MandateHydrationInfo       `json:"mandateApplied,omitempty"`
}

type InventoryRebalanceProposal struct {
	Allocation   []InventoryAllocation `json:"allocation"`
	Trades       []InventoryTrade      `json:"trades"`
	EstimatedTax USD                   `json:"estimatedTax"`
	TaxYear      int                   `json:"taxYear"`
	Assumptions  []string              `json:"assumptions"`
}

type InventoryAllocation struct {
	AssetClass string  `json:"assetClass"`
	CurrentPct float64 `json:"currentPct"`
	TargetPct  float64 `json:"targetPct"`
	DollarsOff USD     `json:"dollarsOff"`
	BeyondBand bool    `json:"beyondBand"`
}

type InventoryTrade struct {
	AccountID         string `json:"accountId"`
	Action            string `json:"action"`
	AssetClass        string `json:"assetClass"`
	Holding           string `json:"holding,omitempty"`
	Symbol            string `json:"symbol,omitempty"`
	Amount            USD    `json:"amount"`
	RealizedGain      USD    `json:"realizedGain"`
	EstimatedTax      USD    `json:"estimatedTax"`
	WashSaleDeferred  bool   `json:"washSaleDeferred,omitempty"`
	WashSaleTreatment string `json:"washSaleTreatment,omitempty"`
}

var rebalanceKinds = map[string]string{"brokerage": "taxable", "traditional-ira": "traditional_ira", "roth-ira": "roth_ira", "401k": "401k"}

func validateStatementLot(h InvestmentHolding) error {
	if h.AssetClass != "" && !validAssetClass(string(h.AssetClass)) {
		return contractjson.At("assetClass", errors.New("use us_equity, intl_equity, bonds, reit, cash or other"))
	}
	if h.CostBasis != nil && h.CostBasis.cents < 0 {
		return contractjson.At("costBasis", errors.New("supply a nonnegative cost basis"))
	}
	if h.Term != "" && h.Term != "short" && h.Term != "long" {
		return contractjson.At("term", errors.New("use short or long"))
	}
	for i, date := range h.RecentPurchaseDates {
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			return atItem("recentPurchaseDates", i, errors.New("supply YYYY-MM-DD"))
		}
	}
	return nil
}

// settledUSD identifies a plain USD cash line carried at par, distinct from
// money-market securities marked as cash equivalents.
func settledUSD(h InvestmentHolding) bool {
	return h.AssetClass == "cash" && h.Symbol == "" && (h.CostBasis == nil || *h.CostBasis == h.Value)
}

func validAssetClass(class string) bool {
	switch class {
	case "us_equity", "intl_equity", "bonds", "reit", "cash", "other":
		return true
	}
	return false
}

func (q InventoryRebalanceRequest) validate() error {
	if len(q.AccountIDs) == 0 {
		return contractjson.At("accountIds", errors.New("select at least one account"))
	}
	if q.FilingStatus != "single" && q.FilingStatus != "married_joint" {
		return contractjson.At("filingStatus", errors.New("use single or married_joint"))
	}
	if q.OrdinaryTaxableIncome.cents < 0 {
		return contractjson.At("ordinaryTaxableIncome", errors.New("supply nonnegative income"))
	}
	if q.Targets != nil {
		total := 0.
		seen := map[string]bool{}
		for i, t := range q.Targets {
			if !validAssetClass(t.AssetClass) || seen[t.AssetClass] || math.IsNaN(t.TargetPct) || t.TargetPct < 0 || t.TargetPct > 1 {
				return atItem("targets", i, errors.New("supply a distinct asset class and a target fraction between zero and one"))
			}
			seen[t.AssetClass] = true
			total += t.TargetPct
		}
		if math.Abs(total-1) > 1e-9 {
			return contractjson.At("targets", errors.New("target fractions must sum to one"))
		}
	}
	if err := validateExpectedRevisions("expectedRevisions", q.ExpectedRevisions); err != nil {
		return err
	}
	for id := range q.ExpectedRevisions {
		if !slices.Contains(q.AccountIDs, id) {
			return contractjson.At("expectedRevisions", fmt.Errorf("%q is not selected", id))
		}
	}
	return nil
}

// RebalanceWithAccounts reads all selected statements in one snapshot; a preview never writes trades.
func (h *Household) RebalanceWithAccounts(ctx context.Context, q InventoryRebalanceRequest) (InventoryRebalanceResult, error) {
	if err := q.validate(); err != nil {
		return InventoryRebalanceResult{}, err
	}
	var (
		washEvidence          *householdWashEvidence
		effective             InventoryRebalanceRequest
		heterogeneousBandNote string
	)
	needTargets := q.Targets == nil
	needBand := q.RebalanceBandPct == nil
	result, err := transaction(ctx, h.db.View, func(r household.Reader) (InventoryRebalanceResult, error) {
		var out InventoryRebalanceResult
		effective = q
		heterogeneousBandNote = ""
		if needTargets || needBand {
			mandateEnv, ok, err := readActiveMandateTx(r)
			if err != nil {
				return out, err
			}
			if ok {
				mandate := mandateEnv.Payload
				var hydratedFields []string
				if needTargets {
					targets := make([]RebalancingTargets, len(mandate.AllocationTargets))
					for i, t := range mandate.AllocationTargets {
						targets[i] = RebalancingTargets{
							AssetClass: t.AssetClass,
							TargetPct:  float64(t.TargetBps) / 10000.0,
						}
					}
					effective.Targets = targets
					hydratedFields = append(hydratedFields, "targets")
				}
				if needBand {
					minBandBps := mandate.AllocationTargets[0].BandBps
					maxBandBps := minBandBps
					for _, t := range mandate.AllocationTargets[1:] {
						if t.BandBps < minBandBps {
							minBandBps = t.BandBps
						}
						if t.BandBps > maxBandBps {
							maxBandBps = t.BandBps
						}
					}
					band := float64(minBandBps) / 10000.0
					effective.RebalanceBandPct = &band
					hydratedFields = append(hydratedFields, "rebalanceBandPct")
					if minBandBps != maxBandBps {
						heterogeneousBandNote = fmt.Sprintf(
							"HouseholdMandate allocationTargets specify per-asset-class bands from %d bps to %d bps; applied the strictest band (%d bps / %.2f%%) uniformly to portfolio-rebalance.",
							minBandBps, maxBandBps, minBandBps, float64(minBandBps)/100.0,
						)
					}
				}
				slices.Sort(hydratedFields)
				out.MandateApplied = &MandateHydrationInfo{
					Revision:       mandateEnv.Revision,
					EffectiveAt:    mandateEnv.EffectiveAt,
					HydratedFields: hydratedFields,
				}
			} else if needTargets {
				return out, contractjson.At("targets", errors.New("target fractions must sum to one"))
			}
		}
		var asOf string
		for i, id := range q.AccountIDs {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			if slices.Contains(q.AccountIDs[:i], id) {
				return out, atItem("accountIds", i, errors.New("account selected twice"))
			}
			d, err := readInvestmentAccount(r, id)
			if err != nil {
				return out, atItem("accountIds", i, err)
			}
			if rev, ok := q.ExpectedRevisions[id]; ok && rev != d.Revision {
				return out, contractjson.At("expectedRevisions", fmt.Errorf("%w: %q is revision %s", ErrRevisionConflict, id, d.Revision))
			}
			if d.Account.AsOf != "" {
				if asOf != "" && asOf != d.Account.AsOf {
					return out, atItem("accountIds", i, errors.New("choose statements with the same date"))
				}
				asOf = d.Account.AsOf
			}
			out.Sources = append(out.Sources, d)
		}
		var err error
		washEvidence, err = collectHouseholdWashEvidence(ctx, r, asOf)
		if err != nil {
			return out, err
		}
		return out, nil
	})
	if err != nil {
		return InventoryRebalanceResult{}, err
	}
	res, err := effective.propose(result, washEvidence)
	if err != nil {
		return InventoryRebalanceResult{}, err
	}
	if res.Proposal != nil && heterogeneousBandNote != "" {
		res.Proposal.Assumptions = append(res.Proposal.Assumptions, heterogeneousBandNote)
	}
	return res, nil
}

type statementLot struct {
	id            string
	holding       InvestmentHolding
	washTreatment string
}

func (q InventoryRebalanceRequest) propose(result InventoryRebalanceResult, washEvidence *householdWashEvidence) (InventoryRebalanceResult, error) {
	var holdings []map[string]any
	var lots []statementLot
	for _, d := range result.Sources {
		a := d.Account
		kind := rebalanceKinds[a.Kind]
		if kind == "" {
			result.Missing = append(result.Missing, a.ID+": unsupported account tax treatment")
			continue
		}
		balance, known := a.Balance.Value()
		if !known {
			result.Missing = append(result.Missing, a.ID+": statement balance unknown")
		}
		if known && balance != d.ItemizedValue {
			result.Missing = append(result.Missing, fmt.Sprintf("%s: reconcile %s of itemized holdings to the %s statement", a.ID, d.ItemizedValue, balance))
		}
		for _, h := range a.Holdings {
			if h.Value.cents == 0 {
				continue
			}
			if h.AssetClass == "" {
				result.Missing = append(result.Missing, a.ID+"/"+h.Name+": enter assetClass")
				continue
			}
			// Plain settled USD is already denominated in the unit of account.
			// A security reported as a cash equivalent can carry its own tax data.
			if kind == "taxable" && !settledUSD(h) && (h.CostBasis == nil || h.Term == "") {
				result.Missing = append(result.Missing, a.ID+"/"+h.Name+": enter taxable costBasis and holding term")
				continue
			}
			basis := h.Value
			if h.CostBasis != nil {
				basis = *h.CostBasis
			}
			// The specialist echoes the lot label on its sales. Use a per-call key:
			// two owners can hold the very same symbol and even the same tax class.
			lot := map[string]any{"symbol": strconv.Itoa(len(lots)), "assetClass": h.AssetClass, "account": kind, "marketValue": float64(h.Value.cents) / 100, "costBasis": float64(basis.cents) / 100}
			if h.Term != "" {
				lot["term"] = h.Term
			}
			var washTreatment string
			if kind == "taxable" {
				dates, treatment := washEvidence.conflictsForHolding(a.ID, a.Owners, h)
				if len(dates) > 0 {
					lot["recentPurchaseDates"] = dates
					washTreatment = treatment
				}
			} else if len(h.RecentPurchaseDates) > 0 {
				lot["recentPurchaseDates"] = h.RecentPurchaseDates
			}
			holdings = append(holdings, lot)
			lots = append(lots, statementLot{a.ID, h, washTreatment})
		}
	}
	if len(holdings) == 0 && len(result.Missing) == 0 {
		result.Missing = append(result.Missing, "selected accounts have no positive holdings")
	}
	if len(result.Missing) > 0 {
		return result, nil
	}
	input := map[string]any{"holdings": holdings, "targets": q.Targets, "filingStatus": q.FilingStatus, "ordinaryTaxableIncome": float64(q.OrdinaryTaxableIncome.cents) / 100, "rebalanceDate": result.Sources[0].Account.AsOf}
	if q.MAGI != nil {
		input["magi"] = float64(q.MAGI.cents) / 100
	}
	if q.RebalanceBandPct != nil {
		input["rebalanceBandPct"] = *q.RebalanceBandPct
	}
	if q.TaxYear != nil {
		input["taxYear"] = *q.TaxYear
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return result, err
	}
	calculated, err := (engine.History{}).Calculate("portfolio-rebalance", raw)
	if err != nil {
		return result, err
	}
	result.Proposal, err = statementProposal(calculated, lots, result.Sources)
	return result, err
}

// Specialist monetary outputs are whole dollars. Decode via decimal text so the
// typed operation retains the planning package's exact signed-cent contract.
type rebalanceDollars struct{ USD }

func (d *rebalanceDollars) UnmarshalJSON(raw []byte) error {
	v, err := ParseUSD(string(raw))
	d.USD = v
	return err
}

func statementProposal(calculated any, lots []statementLot, sources []InvestmentAccountDetail) (*InventoryRebalanceProposal, error) {
	var report struct {
		Drift []struct {
			AssetClass            string
			CurrentPct, TargetPct float64
			DollarsOff            rebalanceDollars
			BeyondBand            bool
		}
		Trades []struct {
			Action, AssetClass, Account, Symbol string
			Amount, RealizedGain, RealizedTax   rebalanceDollars
			WashSaleDeferred                    bool
		}
		Tax         rebalanceDollars `json:"estimated_tax_cost"`
		TaxYear     int              `json:"tax_year"`
		Assumptions []string
	}
	raw, err := json.Marshal(calculated)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, &report); err != nil {
		return nil, err
	}
	out := &InventoryRebalanceProposal{EstimatedTax: report.Tax.USD, TaxYear: report.TaxYear, Assumptions: report.Assumptions, Trades: []InventoryTrade{}}
	for _, d := range report.Drift {
		out.Allocation = append(out.Allocation, InventoryAllocation{d.AssetClass, d.CurrentPct, d.TargetPct, d.DollarsOff.USD, d.BeyondBand})
	}
	cash := map[string]int64{}
	for _, t := range report.Trades {
		trade := InventoryTrade{Action: t.Action, AssetClass: t.AssetClass, Amount: t.Amount.USD, RealizedGain: t.RealizedGain.USD, EstimatedTax: t.RealizedTax.USD, WashSaleDeferred: t.WashSaleDeferred}
		if t.Action == "sell" {
			index, err := strconv.Atoi(t.Symbol)
			if err != nil || index < 0 || index >= len(lots) {
				return nil, errors.New("rebalance sale has no matching source holding")
			}
			lot := lots[index]
			trade.AccountID = lot.id
			trade.Holding = lot.holding.Name
			trade.Symbol = lot.holding.Symbol
			if trade.WashSaleDeferred && lot.washTreatment != "" {
				trade.WashSaleTreatment = lot.washTreatment
			}
			cash[lot.id] += trade.Amount.cents
			out.Trades = append(out.Trades, trade)
			continue
		}
		if t.Action != "buy" {
			return nil, fmt.Errorf("unsupported rebalance action %q", t.Action)
		}
		remaining := trade.Amount.cents
		// The specialist funds this purchase from a tax class. Assign each dollar
		// to an actual account with proceeds, preserving the supplied account order.
		for _, d := range sources {
			id := d.Account.ID
			if rebalanceKinds[d.Account.Kind] != t.Account {
				continue
			}
			used := min(remaining, cash[id])
			if used == 0 {
				continue
			}
			trade.AccountID = id
			trade.Amount = USDFromCents(used)
			out.Trades = append(out.Trades, trade)
			cash[id] -= used
			remaining -= used
		}
		if remaining != 0 {
			return nil, errors.New("rebalance purchase exceeds statement account proceeds")
		}
	}
	return out, nil
}
