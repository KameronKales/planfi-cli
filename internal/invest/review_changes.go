package invest

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	engine "github.com/KameronKales/planfi-cli"
)

type reviewTransfer struct {
	ID    string `json:"id"`
	Date  string `json:"date"`
	From  string `json:"from"`
	To    string `json:"to"`
	Cents int64  `json:"amountCents"`
}

// A scenario stores current balances. Subsequent posted transfers or statement
// reconciliations cannot safely be unwound to invent a historical balance.
func reviewLedger(tx *sql.Tx, r *review) error {
	var latest sql.NullString
	if err := tx.QueryRow(`SELECT max(d) FROM (SELECT max(posted_on) d FROM account_transfer WHERE scenario_id=? UNION ALL SELECT max(as_of) FROM brokerage_statement WHERE scenario_id=?)`, r.Scenario, r.Scenario).Scan(&latest); err != nil {
		return err
	}
	if latest.Valid && latest.String > r.AsOf {
		return fmt.Errorf("the scenario includes an account posting dated %s after the review date; reopen a saved review with -show", latest.String)
	}
	var data string
	err := tx.QueryRow("SELECT statement_json FROM brokerage_statement WHERE scenario_id=? AND as_of<=? ORDER BY as_of DESC LIMIT 1", r.Scenario, r.AsOf).Scan(&data)
	if err == nil {
		r.Statement = json.RawMessage(data)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	rows, err := tx.Query("SELECT id,posted_on,from_account,to_account,amount_cents FROM account_transfer WHERE scenario_id=? AND posted_on>? AND posted_on<=? ORDER BY posted_on,id", r.Scenario, r.Previous, r.AsOf)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var t reviewTransfer
		if err := rows.Scan(&t.ID, &t.Date, &t.From, &t.To, &t.Cents); err != nil {
			return err
		}
		r.Transfers = append(r.Transfers, t)
	}
	return rows.Err()
}

func signedUSD(n float64) string {
	if n < 0 {
		return fmt.Sprintf("-$%.2f", -n)
	}
	return fmt.Sprintf("+$%.2f", n)
}

func reviewChanges(p, r review) []string {
	out := []string{}
	for _, b := range []struct{ key, name string }{{"totalNetWorth", "Net worth"}, {"cashValue", "Cash"}, {"stockValue", "Investments"}, {"realEstateEquity", "Property equity"}, {"debtBalance", "Debt outstanding"}, {"debtAssetValue", "Assets securing debt"}, {"educationBalance", "Education savings"}, {"speculativeValue", "Other investments"}, {"lifestyleGoalValue", "Lifestyle assets"}} {
		if delta := r.Balances[b.key] - p.Balances[b.key]; math.Abs(delta) >= 0.005 {
			out = append(out, fmt.Sprintf("%s %s.", b.name, signedUSD(delta)))
		}
	}
	var attributed float64
	for _, k := range []string{"cashValue", "stockValue", "realEstateEquity", "debtAssetValue", "educationBalance", "speculativeValue", "lifestyleGoalValue"} {
		attributed += r.Balances[k] - p.Balances[k]
	}
	attributed -= r.Balances["debtBalance"] - p.Balances["debtBalance"]
	if residual := r.Balances["totalNetWorth"] - p.Balances["totalNetWorth"] - attributed; math.Abs(residual) >= 0.005 {
		out = append(out, "Other modeled balances "+signedUSD(residual)+".")
	}
	// Attribute price movement on the opening shares. Trades, changes to the
	// unitemized balance and asset categories stay distinct from that movement.
	var oldPlan struct {
		Stocks struct {
			IndividualHoldings []struct {
				Ticker string
				Shares float64
			}
		}
	}
	if err := json.Unmarshal(p.Input, &oldPlan); err == nil {
		oldPx, newPx := map[string]float64{}, map[string]float64{}
		for _, q := range p.Quotes {
			oldPx[q.Symbol] = q.Price
		}
		for _, q := range r.Quotes {
			newPx[q.Symbol] = q.Price
		}
		var priceMove float64
		for _, pos := range oldPlan.Stocks.IndividualHoldings {
			s := strings.ToUpper(strings.TrimSpace(pos.Ticker))
			a, b := oldPx[s], newPx[s]
			if a > 0 && b > 0 {
				priceMove += pos.Shares * (b - a)
			}
		}
		if math.Abs(priceMove) >= .005 {
			out = append(out, "Price changes on previously held shares account for "+signedUSD(priceMove)+" of the investment change.")
		}
	}
	if p.CashSource != r.CashSource {
		out = append(out, "Cash source changed from "+p.CashSource+" to "+r.CashSource+".")
	}
	qBySymbol := map[string]quoteObservation{}
	for _, q := range p.Quotes {
		qBySymbol[q.Symbol] = q
	}
	for _, q := range r.Quotes {
		old, ok := qBySymbol[q.Symbol]
		if !ok || old.Price != q.Price {
			out = append(out, fmt.Sprintf("%s price now $%.2f per share (%s).", q.Symbol, q.Price, q.Source))
		} else if old.Source != q.Source {
			out = append(out, fmt.Sprintf("%s price source changed to %s.", q.Symbol, q.Source))
		}
	}
	if p.HistoryDigest != r.HistoryDigest {
		out = append(out, "Historical sample now ends "+r.HistoryThrough+" ("+r.HistorySource+").")
	}
	if p.RulesVersion != r.RulesVersion || p.EngineVersion != r.EngineVersion {
		out = append(out, fmt.Sprintf("Using PlanFi %s and tax rules %s.", r.EngineVersion, r.RulesVersion))
	}
	var oldDoc, newDoc map[string]any
	json.Unmarshal(p.Input, &oldDoc)
	json.Unmarshal(r.Input, &newDoc)
	var changes []string
	changedPaths("", oldDoc, newDoc, &changes)
	if len(changes) > 0 {
		out = append(out, "Plan inputs changed: "+strings.Join(changes, ", ")+".")
	}
	for _, t := range r.Transfers {
		out = append(out, fmt.Sprintf("Transfer %s on %s moved $%.2f from %s to %s.", t.ID, t.Date, float64(t.Cents)/100, t.From, t.To))
	}
	var progress []string
	oldPoint, newPoint := p.Decision.FirstSpendingShortfall, r.Decision.FirstSpendingShortfall
	if oldPoint != nil && newPoint != nil && (oldPoint.Month != newPoint.Month || math.Abs(oldPoint.AmountUSD-newPoint.AmountUSD) >= .005) {
		progress = append(progress, fmt.Sprintf("First retirement shortfall changed from $%.2f in month %d to $%.2f in month %d.", oldPoint.AmountUSD, oldPoint.Month, newPoint.AmountUSD, newPoint.Month))
	}
	oldCoverage, newCoverage := p.Decision.RetirementGoalCoverage, r.Decision.RetirementGoalCoverage
	if oldCoverage != nil && newCoverage != nil {
		if oldCoverage.FullyFundedMonths != newCoverage.FullyFundedMonths || oldCoverage.RetirementMonths != newCoverage.RetirementMonths {
			progress = append(progress, fmt.Sprintf("Retirement spending funded for %d of %d months (previously %d of %d).", newCoverage.FullyFundedMonths, newCoverage.RetirementMonths, oldCoverage.FullyFundedMonths, oldCoverage.RetirementMonths))
		}
		if oldCoverage.CoveragePercent != nil && newCoverage.CoveragePercent != nil && math.Abs(*newCoverage.CoveragePercent-*oldCoverage.CoveragePercent) >= .1 {
			progress = append(progress, fmt.Sprintf("Annual retirement spending capacity covers %.1f%% of target (previously %.1f%%).", *newCoverage.CoveragePercent, *oldCoverage.CoveragePercent))
		}
	}
	out = append(progress, out...)
	if p.Decision.FirstSpendingShortfall == nil && r.Decision.FirstSpendingShortfall != nil {
		out = append(out, fmt.Sprintf("Retirement spending now has a shortfall in month %d.", r.Decision.FirstSpendingShortfall.Month))
	} else if p.Decision.FirstSpendingShortfall != nil && r.Decision.FirstSpendingShortfall == nil {
		out = append(out, "The prior retirement spending shortfall is now funded over the modeled horizon.")
	}
	oldGoals := map[string]string{}
	for _, g := range p.Decision.OtherGoals {
		oldGoals[g.Kind+"/"+g.Name] = g.Status
	}
	for _, g := range r.Decision.OtherGoals {
		if old, ok := oldGoals[g.Kind+"/"+g.Name]; ok && old != g.Status {
			out = append(out, fmt.Sprintf("%s changed from %s to %s.", g.Name, strings.ReplaceAll(old, "_", " "), strings.ReplaceAll(g.Status, "_", " ")))
		}
	}
	if len(out) == 0 {
		out = append(out, "Opening balances, plan inputs and valuation prices are unchanged.")
	}
	return out
}

func changedPaths(path string, a, b any, out *[]string) {
	if reflect.DeepEqual(a, b) {
		return
	}
	left, ok := a.(map[string]any)
	right, ok2 := b.(map[string]any)
	if ok && ok2 {
		keys := map[string]bool{}
		for k := range left {
			keys[k] = true
		}
		for k := range right {
			keys[k] = true
		}
		var sorted []string
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		for _, k := range sorted {
			next := k
			if path != "" {
				next = path + "." + k
			}
			changedPaths(next, left[k], right[k], out)
		}
		return
	}
	leftArray, la := a.([]any)
	rightArray, ra := b.([]any)
	if la && ra && len(leftArray) == len(rightArray) {
		for i := range leftArray {
			changedPaths(fmt.Sprintf("%s[%d]", path, i), leftArray[i], rightArray[i], out)
		}
		return
	}
	if old, ok := a.(float64); ok {
		if next, ok := b.(float64); ok {
			*out = append(*out, fmt.Sprintf("%s (%s → %s)", path, strconv.FormatFloat(old, 'f', -1, 64), strconv.FormatFloat(next, 'f', -1, 64)))
			return
		}
	}
	*out = append(*out, path)
}

// Compare actual opening values with the projection stored at the last review.
// Only complete model months are compared; dates at two month ends align.
func compareExpected(tx *sql.Tx, p review, r *review) error {
	then, _ := time.Parse(time.DateOnly, p.AsOf)
	now, _ := time.Parse(time.DateOnly, r.AsOf)
	m := (now.Year()-then.Year())*12 + int(now.Month()-then.Month())
	if now.Day() < then.Day() && now.AddDate(0, 0, 1).Month() == now.Month() {
		m--
	}
	if m <= 0 || p.EngineVersion != r.EngineVersion || p.RulesVersion != r.RulesVersion {
		return nil
	}
	var horizon struct{ Years int }
	if err := json.Unmarshal(p.Input, &horizon); err != nil {
		return err
	}
	if m > horizon.Years*12 {
		return nil
	}
	var raw []byte
	if err := tx.QueryRow("SELECT payload FROM review_dataset WHERE digest=?", p.HistoryDigest).Scan(&raw); err != nil {
		return err
	}
	if digest(raw) != p.HistoryDigest {
		return errors.New("previous review dataset checksum differs")
	}
	h, err := decodeReviewMarket(raw, p.Quotes, p.AsOf)
	if err != nil {
		return err
	}
	forecast, err := engine.Forecast(p.Input, true, m, false, h)
	if err != nil {
		return err
	}
	b, err := json.Marshal(forecast)
	if err != nil {
		return err
	}
	var result struct {
		Data struct {
			Summary []struct {
				Values map[string]float64 `json:"_num"`
			}
		}
	}
	if err := json.Unmarshal(b, &result); err != nil {
		return err
	}
	if len(result.Data.Summary) != m+1 {
		return fmt.Errorf("previous projection is missing month %d", m)
	}
	expected := result.Data.Summary[m].Values["totalNetWorth"]
	variance := fmt.Sprintf("Net worth is %s versus month %d of the %s projection ($%.2f expected).", signedUSD(r.Balances["totalNetWorth"]-expected), m, p.AsOf, expected)
	r.Changes = append([]string{variance}, r.Changes...)
	return nil
}

// Statement and cash balances are normally checked monthly. After 90 days
// the report calls out the old observation next to the affected balance.
func reviewFreshness(r *review, date time.Time) error {
	var input struct {
		Stocks struct {
			InitialValue       float64
			Statement          json.RawMessage
			BudgetTransferAsOf string
		}
	}
	if err := json.Unmarshal(r.Input, &input); err != nil {
		return err
	}
	if input.Stocks.BudgetTransferAsOf > r.AsOf {
		return fmt.Errorf("brokerage includes a Budget transfer on %s after the review date", input.Stocks.BudgetTransferAsOf)
	}
	check := func(label, asOf string) error {
		if asOf == "" {
			r.Warnings = append(r.Warnings, label+" uses an undated opening assumption.")
			return nil
		}
		stamp, err := time.Parse(time.DateOnly, asOf)
		if err != nil {
			return err
		}
		days := int(date.Sub(stamp).Hours() / 24)
		if days > 90 {
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s uses a %d-day-old observation from %s.", label, days, asOf))
		}
		return nil
	}
	if r.Balances["cashValue"] > 0 {
		if err := check("Cash", r.CashAsOf); err != nil {
			return err
		}
	}
	if r.Statement == nil && len(input.Stocks.Statement) > 0 && string(input.Stocks.Statement) != "null" {
		r.Statement = input.Stocks.Statement
	}
	if input.Stocks.InitialValue > 0 || r.Statement != nil {
		var item struct{ AsOf string }
		if len(r.Statement) > 0 {
			if err := json.Unmarshal(r.Statement, &item); err != nil {
				return err
			}
		}
		if item.AsOf > r.AsOf {
			return fmt.Errorf("brokerage statement %s follows the review date", item.AsOf)
		}
		if err := check("Brokerage statement balance", item.AsOf); err != nil {
			return err
		}
	}
	return nil
}
