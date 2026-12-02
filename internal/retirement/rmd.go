package retirement

// RMDStartAge returns the statutory starting age for owners
// reaching their required beginning date in the supported forecast years.
func RMDStartAge(birthYear float64) int {
	if birthYear >= 1960 {
		return 75
	}
	return 73
}

// QCDLimit2026 is the per-owner annual exclusion under IRC §408(d)(8), indexed for 2026.
const QCDLimit2026 = 111000
