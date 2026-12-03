package specialist

import "testing"

// Brute force every potential gross draw, independent of the funding solver.
// The 12% and 10% components round separately. Vary prior taxable cents to
// exercise rounding at different points within the owner's annual assessment.
func TestRothGrossSpendingExhaustiveCents(t *testing.T) {
	for prior := 0; prior < 10; prior++ {
		for basis := 0; basis <= 5; basis++ {
			net := func(gross int) int {
				taxable := max(0, gross-basis)
				ordinary := (12*(prior+taxable)+50)/100 - (12*prior+50)/100
				additional := (10*(prior+taxable)+50)/100 - (10*prior+50)/100
				return gross - ordinary - additional
			}
			for balance := 0; balance <= 55; balance++ {
				for target := 0; target <= 60; target++ {
					best, bestFunded := 0, 0
					for candidate := 1; candidate <= balance; candidate++ {
						funded := min(target, net(candidate))
						if funded > bestFunded {
							best, bestFunded = candidate, funded
						}
					}
					got := grossForRothSpending(target, balance, net)
					if got != best {
						t.Fatalf("prior=%d basis=%d target=%d balance=%d got=%d want=%d funded=%d", prior, basis, target, balance, got, best, bestFunded)
					}
				}
			}
		}
	}
}
