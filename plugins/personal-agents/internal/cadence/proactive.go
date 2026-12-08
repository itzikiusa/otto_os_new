package cadence

// NextProactiveGoal returns the position of the next eligible standing goal.
// Nil timestamps have never run. The caller retains budget accounting and
// the actual admission transaction.
func NextProactiveGoal(now Instant, runsPerDay uint32, used int64, eligibleLast []*Instant) *int {
	daily := int64(min(24, max(1, runsPerDay)))
	if used >= daily || len(eligibleLast) == 0 {
		return nil
	}
	chosen := 0
	var latest *Instant
	for index, last := range eligibleLast {
		oldest := eligibleLast[chosen]
		if oldest != nil && (last == nil || last.Before(*oldest)) {
			chosen = index
		}
		if last != nil && (latest == nil || last.After(*latest)) {
			latest = last
		}
	}
	// The source rounds to whole minutes before converting to seconds.
	if latest != nil && now.Sub(*latest).NumSeconds() < (24*60/daily)*60 {
		return nil
	}
	return &chosen
}
