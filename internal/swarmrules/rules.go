// Package swarmrules contains the shared, source-literal lifetime-budget
// predicate used by Swarm admission and retention's rollup/delete transaction.
package swarmrules

const UnstartedScheduledStop = "stopped before the turn started"

// NotUnstartedScheduledStop excludes only the exact never-started scheduled
// marker. IS deliberately includes SQL NULL errors in the spent lifetime count.
// Alias is an internal SQL identifier supplied by the calling repository.
func NotUnstartedScheduledStop(alias string) string {
	prefix := alias
	if prefix != "" {
		prefix += "."
	}
	return "NOT (" + prefix + "status = 'stopped' AND " + prefix + "session_id IS NULL AND " + prefix + "kind = 'scheduled' AND " + prefix + "trigger = 'scheduled' AND " + prefix + "error IS '" + UnstartedScheduledStop + "')"
}
