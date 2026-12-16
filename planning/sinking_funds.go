package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// SinkingFundTargetsRequest configures a read-only sinking-fund reserve and
// cash-flow shock check for non-monthly (quarterly and annual) bills.
type SinkingFundTargetsRequest struct {
	Date          string `json:"date"`
	HorizonMonths *int   `json:"horizonMonths,omitempty"`
}

// SinkingFundItem reports steady-state accrual, allocated envelope reserve,
// catch-up installment, and status for one upcoming non-monthly expense bill.
type SinkingFundItem struct {
	BillID             string  `json:"billId"`
	Name               string  `json:"name"`
	Category           string  `json:"category,omitempty"`
	Frequency          string  `json:"frequency"`
	CycleMonths        int     `json:"cycleMonths"`
	NextDueDate        string  `json:"nextDueDate"`
	UsualAmount        USD     `json:"usualAmount"`
	NextAmount         USD     `json:"nextAmount"`
	Overridden         bool    `json:"overridden"`
	Opportunities      int     `json:"opportunities"`
	SteadyStateMonthly USD     `json:"steadyStateMonthly"`
	Reserved           Balance `json:"reserved"`
	CommittedNet       Balance `json:"committedNet"`
	Remaining          Balance `json:"remaining"`
	RequiredThisMonth  Balance `json:"requiredThisMonth"`
	CatchUpDelta       Balance `json:"catchUpDelta"`
	Status             string  `json:"status"`
}

// SinkingFundAlert surfaces a bill-level or household-level sinking-fund shock
// or configuration issue.
type SinkingFundAlert struct {
	Kind     string  `json:"kind"`
	Severity string  `json:"severity"`
	BillID   string  `json:"billId,omitempty"`
	Category string  `json:"category,omitempty"`
	DueDate  string  `json:"dueDate,omitempty"`
	Amount   Balance `json:"amount"`
	Message  string  `json:"message"`
}

// SinkingFundTargetsResult summarizes non-monthly bill sinking-fund accrual
// targets, shared-category reserve allocation, and cash-flow shock alerts.
type SinkingFundTargetsResult struct {
	Date                    string             `json:"date"`
	HorizonMonths           int                `json:"horizonMonths"`
	HorizonThrough          string             `json:"horizonThrough"`
	Completeness            string             `json:"completeness"`
	MissingInputs           []string           `json:"missingInputs"`
	Cash                    Balance            `json:"cash"`
	CardPaymentReserve      Balance            `json:"cardPaymentReserve"`
	Unassigned              Balance            `json:"unassigned"`
	AvailableToAssign       Balance            `json:"availableToAssign"`
	TotalSteadyStateMonthly USD                `json:"totalSteadyStateMonthly"`
	TotalReserved           Balance            `json:"totalReserved"`
	TotalRemaining          Balance            `json:"totalRemaining"`
	TotalRequiredThisMonth  Balance            `json:"totalRequiredThisMonth"`
	TotalShortfallNow       Balance            `json:"totalShortfallNow"`
	Items                   []SinkingFundItem  `json:"items"`
	Alerts                  []SinkingFundAlert `json:"alerts"`
}

// SinkingFundTargets computes monthly steady-state and catch-up sinking-fund
// reserve targets for upcoming quarterly and annual expense bills against
// dated category envelope balances without mutating household state.
func (h *Household) SinkingFundTargets(ctx context.Context, req SinkingFundTargetsRequest) (SinkingFundTargetsResult, error) {
	var empty SinkingFundTargetsResult
	date, err := time.Parse(time.DateOnly, req.Date)
	if err != nil || len(req.Date) != 10 || date.Format(time.DateOnly) != req.Date || date.Year() < 1900 || date.Year() > 2199 {
		return empty, contractjson.At("date", errors.New("supply YYYY-MM-DD from 1900 through 2199"))
	}
	horizonMonths := 12
	if req.HorizonMonths != nil {
		if *req.HorizonMonths < 1 || *req.HorizonMonths > 36 {
			return empty, contractjson.At("horizonMonths", errors.New("horizonMonths must be between 1 and 36"))
		}
		horizonMonths = *req.HorizonMonths
	}

	lo := date.AddDate(0, 0, 1)
	hi := shiftMonthClamped(date, horizonMonths)
	horizonThrough := hi.Format(time.DateOnly)

	return transaction(ctx, h.db.View, func(tx household.Reader) (SinkingFundTargetsResult, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}

		items := []SinkingFundItem{}
		var totalSteadyCents int64
		for _, e := range p.Entries {
			if e.Kind != "expense" || e.CardID != "" || e.Statement != nil {
				continue
			}
			var cycleMonths int
			switch e.Frequency {
			case "quarterly":
				cycleMonths = 3
			case "annual":
				cycleMonths = 12
			default:
				continue
			}

			events := budget.ScheduledEvents(e, lo, hi)
			var next *budget.Event
			for i := range events {
				if events[i].Amount > 0 {
					next = &events[i]
					break
				}
			}
			if next == nil {
				continue
			}

			due, err := time.Parse(time.DateOnly, next.Date)
			if err != nil {
				return empty, err
			}
			opportunities := (due.Year()-date.Year())*12 + int(due.Month()-date.Month())
			if due.Day() > 1 {
				opportunities++
			}
			steadyCents := (e.Amount + int64(cycleMonths) - 1) / int64(cycleMonths)
			totalSteadyCents += steadyCents

			items = append(items, SinkingFundItem{
				BillID:             e.ID,
				Name:               e.Name,
				Category:           e.Category,
				Frequency:          e.Frequency,
				CycleMonths:        cycleMonths,
				NextDueDate:        next.Date,
				UsualAmount:        USDFromCents(e.Amount),
				NextAmount:         USDFromCents(next.Amount),
				Overridden:         next.Adjustment != nil,
				Opportunities:      opportunities,
				SteadyStateMonthly: USDFromCents(steadyCents),
			})
		}

		slices.SortFunc(items, func(a, b SinkingFundItem) int {
			return cmp.Or(
				cmp.Compare(a.NextDueDate, b.NextDueDate),
				cmp.Compare(a.BillID, b.BillID),
			)
		})

		res := SinkingFundTargetsResult{
			Date:                    req.Date,
			HorizonMonths:           horizonMonths,
			HorizonThrough:          horizonThrough,
			Completeness:            "complete",
			MissingInputs:           []string{},
			Cash:                    Balance{},
			CardPaymentReserve:      Balance{},
			Unassigned:              Balance{},
			AvailableToAssign:       Balance{},
			TotalSteadyStateMonthly: USDFromCents(totalSteadyCents),
			TotalReserved:           Balance{},
			TotalRemaining:          Balance{},
			TotalRequiredThisMonth:  Balance{},
			TotalShortfallNow:       Balance{},
			Items:                   items,
			Alerts:                  []SinkingFundAlert{},
		}

		var report EnvelopeReport
		var free int64
		if p.Balance == nil || req.Date < p.Balance.Date {
			res.Completeness = "partial"
			res.MissingInputs = []string{"opening_cash"}
		} else if !p.CashCovers(req.Date) {
			res.Completeness = "partial"
			res.MissingInputs = []string{"cash_coverage"}
		} else {
			report, err = envelopeReport(ctx, p, req.Date)
			if err != nil {
				if strings.Contains(err.Error(), "covered household cash is unavailable") {
					res.Completeness = "partial"
					res.MissingInputs = []string{"cash_coverage"}
				} else {
					return empty, err
				}
			} else {
				free, _, err = laterAssignmentLimit(ctx, p, req.Date, "", report.AvailableToAssign.Cents())
				if err != nil {
					return empty, err
				}
			}
		}

		if res.Completeness == "partial" {
			for i := range res.Items {
				res.Items[i].Reserved = Balance{}
				res.Items[i].CommittedNet = Balance{}
				res.Items[i].Remaining = Balance{}
				res.Items[i].RequiredThisMonth = Balance{}
				res.Items[i].CatchUpDelta = Balance{}
				res.Items[i].Status = "cash_unavailable"
				if res.Items[i].Category == "" {
					res.Alerts = append(res.Alerts, SinkingFundAlert{
						Kind:     "uncategorized_bill",
						Severity: "info",
						BillID:   res.Items[i].BillID,
						DueDate:  res.Items[i].NextDueDate,
						Amount:   Balance{},
						Message:  fmt.Sprintf("%s has no category; assign a category to track its sinking-fund reserve.", res.Items[i].Name),
					})
				}
			}
			sortSinkingFundAlerts(res.Alerts)
			return res, nil
		}

		res.Cash = KnownBalance(report.Cash)
		res.CardPaymentReserve = KnownBalance(report.CardPaymentReserve)
		res.Unassigned = KnownBalance(report.Unassigned)
		res.AvailableToAssign = KnownBalance(USDFromCents(free))

		pool := map[string]int64{}
		prevCutoff := map[string]string{}

		var totalReservedCents, totalRemainingCents, totalRequiredCents int64
		for i := range res.Items {
			item := &res.Items[i]
			var allocated, committedNet, remaining int64

			if item.Category == "" {
				remaining = item.NextAmount.Cents()
				res.Alerts = append(res.Alerts, SinkingFundAlert{
					Kind:     "uncategorized_bill",
					Severity: "info",
					BillID:   item.BillID,
					DueDate:  item.NextDueDate,
					Amount:   KnownBalance(item.NextAmount),
					Message:  fmt.Sprintf("%s has no category; assign a category to track its sinking-fund reserve.", item.Name),
				})
			} else {
				cat := item.Category
				if _, ok := pool[cat]; !ok {
					pool[cat] = report.categoryBalance(cat).Cents()
					prevCutoff[cat] = req.Date
				}
				cutoff := prevCutoff[cat]
				for _, move := range p.EnvelopeMoves {
					if move.Date <= cutoff || move.Date >= item.NextDueDate {
						continue
					}
					switch cat {
					case move.To:
						committedNet += move.Cents
					case move.From:
						committedNet -= move.Cents
					}
				}
				prevCutoff[cat] = item.NextDueDate

				if pool[cat] <= 0 {
					allocated = pool[cat]
					pool[cat] = 0
				} else {
					allocated = min(pool[cat], item.NextAmount.Cents())
					pool[cat] -= allocated
				}
				remaining = max(int64(0), item.NextAmount.Cents()-(allocated+committedNet))
			}

			item.Reserved = KnownBalance(USDFromCents(allocated))
			item.CommittedNet = KnownBalance(USDFromCents(committedNet))
			item.Remaining = KnownBalance(USDFromCents(remaining))

			var requiredThisMonth int64
			if remaining == 0 {
				item.RequiredThisMonth = KnownBalance(USD{})
				item.CatchUpDelta = KnownBalance(USD{})
				if allocated >= item.NextAmount.Cents() {
					item.Status = "funded"
				} else {
					item.Status = "covered_by_commitments"
				}
			} else {
				count := int64(item.Opportunities)
				regular := remaining / count
				extra := remaining % count
				first := regular
				if extra > 0 {
					first++
				}
				requiredThisMonth = first
				catchUpDelta := max(int64(0), first-item.SteadyStateMonthly.Cents())
				item.RequiredThisMonth = KnownBalance(USDFromCents(first))
				item.CatchUpDelta = KnownBalance(USDFromCents(catchUpDelta))

				if item.Opportunities == 1 {
					item.Status = "imminent_shortfall"
					res.Alerts = append(res.Alerts, SinkingFundAlert{
						Kind:     "imminent_shortfall",
						Severity: "high",
						BillID:   item.BillID,
						Category: item.Category,
						DueDate:  item.NextDueDate,
						Amount:   KnownBalance(USDFromCents(remaining)),
						Message:  fmt.Sprintf("%s is due on %s with $%s remaining and 1 funding opportunity left.", item.Name, item.NextDueDate, USDFromCents(remaining).String()),
					})
				} else if first > item.SteadyStateMonthly.Cents() {
					item.Status = "catch_up_needed"
					res.Alerts = append(res.Alerts, SinkingFundAlert{
						Kind:     "catch_up_spike",
						Severity: "warning",
						BillID:   item.BillID,
						Category: item.Category,
						DueDate:  item.NextDueDate,
						Amount:   KnownBalance(USDFromCents(catchUpDelta)),
						Message:  fmt.Sprintf("%s requires $%s this month ($%s above $%s steady-state accrual).", item.Name, USDFromCents(first).String(), USDFromCents(catchUpDelta).String(), item.SteadyStateMonthly.String()),
					})
				} else {
					item.Status = "on_track"
				}
			}

			totalReservedCents += allocated
			totalRemainingCents += remaining
			totalRequiredCents += requiredThisMonth
		}

		res.TotalReserved = KnownBalance(USDFromCents(totalReservedCents))
		res.TotalRemaining = KnownBalance(USDFromCents(totalRemainingCents))
		res.TotalRequiredThisMonth = KnownBalance(USDFromCents(totalRequiredCents))
		shortfallNow := max(int64(0), totalRequiredCents-free)
		res.TotalShortfallNow = KnownBalance(USDFromCents(shortfallNow))

		if shortfallNow > 0 {
			res.Alerts = append(res.Alerts, SinkingFundAlert{
				Kind:     "unassigned_shortfall",
				Severity: "high",
				Amount:   KnownBalance(USDFromCents(shortfallNow)),
				Message:  fmt.Sprintf("Required sinking-fund funding this month ($%s) exceeds available cash to assign ($%s) by $%s.", USDFromCents(totalRequiredCents).String(), USDFromCents(free).String(), USDFromCents(shortfallNow).String()),
			})
		}

		sortSinkingFundAlerts(res.Alerts)
		return res, nil
	})
}

func shiftMonthClamped(d time.Time, n int) time.Time {
	first := time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, n, 0)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(d.Day(), last)-1)
}

func sinkingFundSeverityRank(severity string) int {
	switch severity {
	case "high":
		return 0
	case "warning":
		return 1
	default:
		return 2
	}
}

func sortSinkingFundAlerts(alerts []SinkingFundAlert) {
	slices.SortFunc(alerts, func(a, b SinkingFundAlert) int {
		return cmp.Or(
			cmp.Compare(sinkingFundSeverityRank(a.Severity), sinkingFundSeverityRank(b.Severity)),
			cmp.Compare(a.DueDate, b.DueDate),
			cmp.Compare(a.BillID, b.BillID),
			cmp.Compare(a.Kind, b.Kind),
		)
	})
}
