package retirement

// RMDStartAge returns the statutory starting age for owners
// reaching their required beginning date in the supported forecast years.
func RMDStartAge(birthYear float64) int {
	if birthYear >= 1960 {
		return 75
	}
	return 73
}
