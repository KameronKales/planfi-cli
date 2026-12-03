---
"planfi-cli": minor
---

Record brokerage buys, sales and reinvestment lots with up to six decimal places of shares. Existing whole-share JSON and keyed Go inputs retain their prior meaning.

**Breaking for Go callers using positional struct literals:** switch `BrokerageLot`, `BrokerageTrade` and `BrokerageReinvestment` literals to keyed fields before upgrading. See the fractional brokerage lot example in the Invest guide.

Calculation impact: a $12.50 dividend reinvested at $50 buys exactly 0.25 share and adds $12.50 basis without an external deposit. Selling 0.0625 of the lot allocates $3.13 basis. Selling the remaining 0.1875 allocates $9.37.
