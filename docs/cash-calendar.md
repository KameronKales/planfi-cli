# Build a daily cash forecast

A month can close at $1,300 even if rent sends cash to −$200 for ten days. Use the daily cash calendar to show the dates, the bills and income that post, and the amount needed to stay above a chosen reserve. The calendar models the household’s total cash in USD and compares closing cash after all postings on each civil date.

## Try the same household with two paydays

From an extracted ZIP on macOS or Linux, run the following. In PowerShell use `.\planfi.exe` for each invocation.

```sh
./planfi budget example cash-calendar | ./planfi --json ops project-cash-calendar
```

The fictional household opens January 2030 with $1,000. Rent posts on January 5 and payday is January 15. The household chooses a $500 floor.

| Date | Posting | Closing cash | Reserve result |
| --- | --- | ---: | --- |
| Jan 1 | Opening cash | $1,000 | Above floor |
| Jan 5 | $1,200 rent | −$200 | $700 below floor |
| Jan 6–14 | No cash movement | −$200 | Remains below floor |
| Jan 15 | $1,500 paycheck | $1,300 | Recovered |
| Jan 31 | No cash movement | $1,300 | Above floor |

Edit the paycheck’s `startDate` to `2030-01-03` in the bundled `examples/cash-calendar.json` and run it again. The $1,300 closing balance stays the same. The number of days below the reserve falls from ten to zero. [Run either schedule on the website](https://planfi.app/#daily-cash)

## Choose your inputs

- **Supplied schedule.** Send `month`, `reserveFloor` and `entries` to `project-cash-calendar`. Optionally supply `openingCash` with its date and amount. This operation runs offline without a database. Use `entries: []` for an empty schedule. Add an optional inclusive `throughMonth` to follow a shortfall across months.
- **Saved household.** Send `month`, optional `throughMonth` and `reserveFloor` to `budget-calendar`. One read uses the saved opening cash, recurring schedules, bill overrides, card payments and allowances, brokerage transfers, and confirmed month-end balances. Individual operating-account balances and intraday settlement order are outside this model.
- **Precision and dates.** Every amount is a typed USD object, for example `{"currency":"USD","amount":"500.00"}`. The reserve floor can be zero. Income and expense postings have positive amounts and a separate kind. Transfers use their signed change to household cash. The interval covers up to 121 calendar months, allowing both partial endpoint months of a ten-year balance forecast. The opening observation applies before that date’s postings.

```sh
./planfi --json ops schema project-cash-calendar
echo '{"month":"2030-01","throughMonth":"2030-03","reserveFloor":{"currency":"USD","amount":"500.00"}}' | ./planfi --json --db household.sqlite ops budget-calendar
```

## Read results in your app

Use each day’s `postings` for explanation and `netChange` for the signed total of scheduled cash movements. Days with no postings carry an empty list. A reconciled day uses the confirmed amount for its closing cash. Its reconciliation preserves the original forecast, actual and variance. The actual close carries into the next day.

The `reserve` section covers only dates with known closing cash. It gives the lowest closing cash, the first date attaining that low, the total count of days below the floor and each continuous breach. A breach’s `from` and `through` are inclusive. Its `peakGap` is the largest difference between the floor and closing cash during that episode. Equality with the floor counts as recovery. `recoveredOn` is absent if the calendar ends before a recovery is observed. Starting below the floor before the first known close can leave the actual start of an episode outside the reported interval.

If the opening observation is missing or outside coverage, the day still lists scheduled postings. Its balance has `{"status":"unknown"}`. A known zero has `{"status":"known","value":{"currency":"USD","amount":"0.00"}}`. A calendar with zero covered days omits `reserve`. A fully observed calendar with zero breaches returns an empty `breaches` list.

In Go, decode the request into `planning.CashCalendarRequest` and call the engine directly.

```go
var request planning.CashCalendarRequest
if err := json.Unmarshal(input, &request); err != nil {
    return err
}
calendar, err := planning.ProjectCashCalendar(ctx, request)
if err != nil {
    return err
}
if r := calendar.Reserve; r != nil {
    fmt.Printf("%d days below reserve, lowest cash %s on %s\n",
        r.DaysBelow, r.LowestCash, r.LowestOn)
}
```

A saved household offers `h.CashCalendar(ctx, planning.CashCalendarPeriod{Month: request.Month, ThroughMonth: request.ThroughMonth, ReserveFloor: request.ReserveFloor})`. Both interfaces return the same calendar type. [Cash scheduling and reconciliation](budget.md) · [JSON operations](operations.md)
