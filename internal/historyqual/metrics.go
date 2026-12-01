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
	available := [3]bool{true, true, true}
	values := func(c DatabaseCounters) [3]*uint64 { return [3]*uint64{c.Deadlocks, c.RowLockWaits, c.RowLockTimeMS} }
	for _, current := range observations {
		if !SameDatabaseBoot(previous, current) {
			result.Status = "RESET"
			return result
		}
		before, after := values(previous.Counters), values(current.Counters)
		for i := range available {
			if before[i] == nil || after[i] == nil {
				available[i] = false
				continue
			}
			if *after[i] < *before[i] {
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
	first, last := values(baseline.Counters), values(previous.Counters)
	outputs := [3]**uint64{&result.Deadlocks, &result.RowLockWaits, &result.RowLockTimeMS}
	count := 0
	for i, ok := range available {
		if ok {
			delta := *last[i] - *first[i]
			*outputs[i] = &delta
			count++
		}
	}
	if count == 3 {
		result.Status = "AVAILABLE"
	} else if count > 0 {
		result.Status = "PARTIAL"
	}
	return result
}
