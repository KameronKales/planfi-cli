---
"planfi-cli": minor
---

Show whether an investable surplus quote is provisional. The result now includes dated cash evidence, cash coverage, and the evidence behind each due card payment. Typed clients can refresh their result schema to read the new fields.

Calculation impact: Covered dates use the existing transfer calculation. With $60,000.00 opening cash, a $4,000.00 bill and a $50,000.00 reserve, a missing card payment leaves a provisional $6,000.00. An entered $2,500.00 payment changes the quote to $3,500.00. A household-only quote that reaches past known cash coverage can report an estimate for the covered days with an explicit coverage gap.
