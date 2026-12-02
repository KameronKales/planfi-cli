---
"planfi-cli": patch
---

Apply inclusive allocation bands to the entered decimal portfolio weights before and after contributions.

Calculation impact: A $55,000 stock and $45,000 bond portfolio targeting equal weights with a five-percentage-point band now stays invested. Previously it could recommend a $5,000 stock sale at the endpoint. A $55,001 stock position in a $100,000 portfolio still crosses the band.
