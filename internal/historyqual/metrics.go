package historyqual

// DatabaseCounters are global supporting observations, not attribution to this
// run. Null means unavailable and must never be treated as zero.
type DatabaseCounters struct {
	Deadlocks           *uint64 `json:"deadlocks"`
	RowLockWaits        *uint64 `json:"rowLockWaits"`
	RowLockTimeMS       *uint64 `json:"rowLockTimeMs"`
	CurrentRowLockWaits *uint64 `json:"currentRowLockWaits"`
}
type DatabaseMeasurement struct {
	Status        string  `json:"status"`
	Seconds       float64 `json:"seconds"`
	Deadlocks     *uint64 `json:"deadlocksDelta"`
	RowLockWaits  *uint64 `json:"rowLockWaitsDelta"`
	RowLockTimeMS *uint64 `json:"rowLockTimeMsDelta"`
}

func MeasureDatabase(baseline DatabaseInfo, observations []DatabaseInfo) DatabaseMeasurement {
	result := DatabaseMeasurement{Status: "UNAVAILABLE"}
	if len(observations) == 0 {
		return result
	}
	previous := baseline
	for _, current := range observations {
		if !SameDatabaseBoot(previous, current) {
			result.Status = "RESET"
			return result
		}
		pairs := [][2]*uint64{{previous.Counters.Deadlocks, current.Counters.Deadlocks}, {previous.Counters.RowLockWaits, current.Counters.RowLockWaits}, {previous.Counters.RowLockTimeMS, current.Counters.RowLockTimeMS}}
		for _, pair := range pairs {
			if pair[0] == nil || pair[1] == nil {
				return result
			}
			if *pair[1] < *pair[0] {
				result.Status = "RESET"
				return result
			}
		}
		previous = current
	}
	result.Seconds = previous.ServerTime.Sub(baseline.ServerTime).Seconds()
	if result.Seconds <= 0 {
		return result
	}
	difference := func(a, b *uint64) *uint64 { n := *b - *a; return &n }
	result.Deadlocks = difference(baseline.Counters.Deadlocks, previous.Counters.Deadlocks)
	result.RowLockWaits = difference(baseline.Counters.RowLockWaits, previous.Counters.RowLockWaits)
	result.RowLockTimeMS = difference(baseline.Counters.RowLockTimeMS, previous.Counters.RowLockTimeMS)
	result.Status = "AVAILABLE"
	return result
}
