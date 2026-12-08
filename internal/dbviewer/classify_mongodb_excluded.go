//go:build connectors_redis_only

package dbviewer

// When mongodb is excluded at compile time, fail closed on write classification
// and defer completion resolution to the non-SQL path.
func mongoStatementIsWrite(string) bool { return true }

func mongoResolveSQLCollection(_, _ string, _ *string) (*string, bool) { return nil, false }
