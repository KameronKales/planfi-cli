package retirement

import "time"

// WorkplaceDisability tests the documented §72(m)(7) period, including its start.
// The optional ending date is the first date the participant no longer qualifies.
func WorkplaceDisability(payment time.Time, start, end string) bool {
	date := payment.Format(time.DateOnly)
	return start != "" && date >= start && (end == "" || date < end)
}
