package retirement

import "time"

// Age59AndHalf returns the corresponding day six calendar months after the
// 59th birthday, using the last day when that month has no corresponding day.
func Age59AndHalf(birth time.Time) time.Time {
	first := time.Date(birth.Year()+59, birth.Month()+6, 1, 0, 0, 0, 0, time.UTC)
	lastDay := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(birth.Day(), lastDay)-1)
}
