package specialist

import (
	"fmt"
	"math"
)

type spouseHSARoom struct {
	owner              string
	year               int
	limit, contributed int64 // USD cents
}

func hsaEligible(coverage string) bool {
	return coverage == "self" || coverage == "family"
}

// Form 8889 lines 3, 6 and 7. Use 24ths of cents through allocation: each
// eligible month is 1/12 and the default share of a jointly eligible family
// month is 1/2. Round down only the final whole-cent cap for each spouse.
func spousalHSALimits(election value, limits benefitLimits, births map[string]int) []spouseHSARoom {
	if nullish(election) {
		return nil
	}
	year := int(number(get(election, "year")))
	self, family, extra := int64(math.Round(limits.selfHSA*100)), int64(math.Round(limits.familyHSA*100)), int64(math.Round(limits.extraHSA*100))
	var coverage [2][12]string
	rooms := make([]spouseHSARoom, 2)
	for i, s := range elements(get(election, "spouses")) {
		rooms[i] = spouseHSARoom{owner: text(get(s, "ownerId")), year: year}
		for _, period := range elements(get(s, "coverage")) {
			for m := int(number(get(period, "startMonth"))); m <= int(number(get(period, "endMonth"))); m++ {
				coverage[i][m-1] = text(get(period, "coverage"))
			}
		}
	}
	var personal [2]int64
	var shared int64
	for month := 0; month < 12; month++ {
		a, b := coverage[0][month], coverage[1][month]
		joint := hsaEligible(a) && hsaEligible(b) && (a == "family" || b == "family")
		if joint {
			shared += 2 * family
		}
		for i, c := range []string{a, b} {
			if !hsaEligible(c) {
				continue
			}
			if year-births[rooms[i].owner] >= 55 {
				personal[i] += 2 * extra
			}
			if !joint {
				if c == "family" {
					personal[i] += 2 * family
				} else {
					personal[i] += 2 * self
				}
			}
		}
	}
	first := shared / 2
	if agreed := get(election, "firstSpouseFamilyShare"); !nullish(agreed) {
		cents := math.Round(number(agreed) * 100)
		if cents > float64(shared/24) {
			panic(failure{fmt.Sprintf("householdBenefits.spousalHsaAllocation.firstSpouseFamilyShare: agreed split exceeds the $%.2f jointly allocable family limit for %d", float64(shared/24)/100, year)})
		}
		first = int64(cents) * 24
	}
	rooms[0].limit = (personal[0] + first) / 24
	rooms[1].limit = (personal[1] + shared - first) / 24
	return rooms
}
