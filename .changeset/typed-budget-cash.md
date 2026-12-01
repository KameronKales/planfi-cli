---
"planfi-cli": minor
---

Select Budget cash on any household store with Go's Household.UseBudgetCash or the use-budget-cash JSON operation. Both support linking, copying, unlinking and inspecting dated cash evidence. The integration guide and runnable Go example demonstrate selecting a month before capturing a forecast.

Calculation impact: The new interfaces use the same cash-selection logic as Invest. A February closing balance of $1,100.07 supplies exactly $1,100.07 to the saved forecast. Independent scenarios retain their cash assumption until their caller selects Budget cash.
