package notifications

// Columns and ScanRow let source callers validate a notice in their existing
// transaction (for example atomic reminder delivery). They delegate the same
// strict action, timestamp and enum decoder; they do not open another snapshot.
func Columns() string                                             { return columns }
func ScanRow(row interface{ Scan(...any) error }) (Notice, error) { return scanNotice(row) }
