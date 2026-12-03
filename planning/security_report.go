package planning

import (
	"cmp"
	"context"
	"errors"
	"math/big"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// SecurityReportView selects the rows to disclose and their initial order.
type SecurityReportView struct {
	SymbolContains string `json:"symbolContains,omitempty"`
	Outcome        string `json:"outcome,omitempty"`
	ClosingValue   string `json:"closingValue,omitempty"`
	SortBy         string `json:"sortBy,omitempty"`
	Direction      string `json:"direction,omitempty"`
}

// SecurityReportRequest requires fully identified statements and intervening activity.
type SecurityReportRequest struct {
	AccountIDs      []string           `json:"accountIds"`
	From            string             `json:"from"`
	Through         string             `json:"through"`
	CompleteRecords bool               `json:"completeRecords"`
	View            SecurityReportView `json:"view,omitempty"`
}

// SecurityReportResult keeps the filtered subtotal separate from the whole selection.
type SecurityReportResult struct {
	From          string                 `json:"from"`
	Through       string                 `json:"through"`
	View          SecurityReportView     `json:"view"`
	SecurityCount int                    `json:"securityCount"`
	Rows          []SecurityContribution `json:"rows"`
	FilteredGain  Balance                `json:"filteredGain"`
	HouseholdGain Balance                `json:"householdGain"`
	RemainingGain Balance                `json:"remainingGain"`
	Unavailable   string                 `json:"unavailable,omitempty"`
}

func (v *SecurityReportView) normalize() error {
	v.SortBy = cmp.Or(v.SortBy, "gain")
	v.Direction = cmp.Or(v.Direction, "descending")
	v.Outcome = cmp.Or(v.Outcome, "all")
	v.ClosingValue = cmp.Or(v.ClosingValue, "all")
	v.SymbolContains = strings.TrimSpace(v.SymbolContains)
	for _, field := range []struct {
		key, value string
		allowed    []string
	}{
		{"sortBy", v.SortBy, []string{"symbol", "opening", "closing", "gain", "personalReturn"}},
		{"direction", v.Direction, []string{"ascending", "descending"}},
		{"outcome", v.Outcome, []string{"all", "gain", "loss", "flat"}},
		{"closingValue", v.ClosingValue, []string{"all", "positive", "zero"}},
	} {
		if !slices.Contains(field.allowed, field.value) {
			return contractjson.At("view", contractjson.At(field.key, errors.New("use one of "+strings.Join(field.allowed, ", "))))
		}
	}
	return nil
}

func (v SecurityReportView) includes(r SecurityContribution) bool {
	if !strings.Contains(strings.ToLower(r.Symbol), strings.ToLower(v.SymbolContains)) {
		return false
	}
	if v.ClosingValue == "positive" && r.Closing.Cents() == 0 || v.ClosingValue == "zero" && r.Closing.Cents() != 0 {
		return false
	}
	switch v.Outcome {
	case "gain":
		return r.Gain.Cents() > 0
	case "loss":
		return r.Gain.Cents() < 0
	case "flat":
		return r.Gain.Cents() == 0
	}
	return true
}

func (v SecurityReportView) compare(a, b SecurityContribution) int {
	var order int
	switch v.SortBy {
	case "symbol":
		order = strings.Compare(a.Symbol, b.Symbol)
	case "opening":
		order = cmp.Compare(a.Opening.Cents(), b.Opening.Cents())
	case "closing":
		order = cmp.Compare(a.Closing.Cents(), b.Closing.Cents())
	case "gain":
		order = cmp.Compare(a.Gain.Cents(), b.Gain.Cents())
	case "personalReturn":
		x, y := a.AnnualizedMoneyWeightedReturn, b.AnnualizedMoneyWeightedReturn
		switch {
		case x == nil && y != nil:
			return 1
		case y == nil && x != nil:
			return -1
		case x != nil:
			order = cmp.Compare(*x, *y)
		}
	}
	if v.Direction == "descending" {
		order = -order
	}
	return cmp.Or(order, strings.Compare(a.Symbol, b.Symbol))
}

// SecurityReport reads stored statement performance and filters its observed security gains.
func (h *Household) SecurityReport(ctx context.Context, q SecurityReportRequest) (SecurityReportResult, error) {
	r := SecurityReportResult{From: q.From, Through: q.Through, View: q.View, Rows: []SecurityContribution{}}
	if !q.CompleteRecords {
		return r, contractjson.At("completeRecords", errors.New("set true only for fully identified statements and complete intervening activity"))
	}
	if err := r.View.normalize(); err != nil {
		return r, err
	}
	performance, err := h.PortfolioPerformance(ctx, PortfolioPerformanceRequest{AccountIDs: q.AccountIDs, From: q.From, Through: q.Through, SecurityAttribution: "complete-records"})
	if err != nil {
		return r, err
	}
	return filterSecurityReport(r, performance)
}

func filterSecurityReport(r SecurityReportResult, performance PortfolioPerformanceResult) (SecurityReportResult, error) {
	data := performance.SecurityAttribution
	r.HouseholdGain = performance.Household.InvestmentGain
	r.RemainingGain = data.RemainingGain
	r.Unavailable = data.Unavailable
	if r.Unavailable != "" {
		return r, nil
	}
	r.SecurityCount = len(data.Securities)
	var subtotal big.Int
	for _, position := range data.Securities {
		if r.View.includes(position) {
			r.Rows = append(r.Rows, position)
			subtotal.Add(&subtotal, big.NewInt(position.Gain.Cents()))
		}
	}
	if !subtotal.IsInt64() {
		return r, errors.New("filtered security gain exceeds the supported minor-unit range")
	}
	r.FilteredGain = KnownBalance(USDFromCents(subtotal.Int64()))
	slices.SortFunc(r.Rows, r.View.compare)
	return r, nil
}
