package improve

import "otto/internal/chronotime"

func IsDue(cfg Config, now chronotime.Time) bool {
	return cfg.Enabled && (cfg.NextRunAt == nil || !cfg.NextRunAt.After(now))
}

// Keep the complete source u32 cadence range; time.Duration would wrap valid
// multi-century values. A source out-of-calendar addition is an explicit error.
func NextRun(cfg Config, now chronotime.Time) (chronotime.Time, error) {
	minutes := cfg.CadenceMinutes
	if minutes < 1 {
		minutes = 1
	}
	delta, x := chronotime.DeltaSeconds(int64(minutes) * 60)
	if x != nil {
		return chronotime.Time{}, x
	}
	return now.CheckedAdd(delta)
}
