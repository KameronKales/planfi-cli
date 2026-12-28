package packethtml

import (
	"strings"

	"github.com/KameronKales/planfi-cli/planning"
)

// BalanceDisplay holds the formatted presentation of a planning.Balance value
// for offline HTML packet templates, keeping known $0.00 distinct from
// unavailable values.
type BalanceDisplay struct {
	Display string
	Known   bool
	Note    string
}

func formatUSD(u planning.USD) string {
	neg := u.Cents() < 0
	s := u.String()
	if neg {
		s = strings.TrimPrefix(s, "-")
	}
	whole, frac, _ := strings.Cut(s, ".")
	var grouped strings.Builder
	for i, ch := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteRune(ch)
	}
	if neg {
		return "-$" + grouped.String() + "." + frac
	}
	return "$" + grouped.String() + "." + frac
}

func formatSignedUSD(u planning.USD) string {
	if u.Cents() > 0 {
		return "+" + formatUSD(u)
	}
	return formatUSD(u)
}

func formatBalance(b planning.Balance, missingNote string) BalanceDisplay {
	if v, ok := b.Value(); ok {
		return BalanceDisplay{
			Display: formatUSD(v),
			Known:   true,
		}
	}
	return BalanceDisplay{
		Display: "Unavailable",
		Known:   false,
		Note:    missingNote,
	}
}
