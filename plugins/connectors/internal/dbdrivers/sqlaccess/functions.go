// Package sqlaccess ports the source AST policy. It never grants native table
// privileges or replaces an engine's server-enforced read-only boundary.
package sqlaccess

import "strings"

func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}
func unquote(s string) string { return strings.NewReplacer("\"", "", "`", "").Replace(s) }
func FunctionHasSideEffect(name string) bool {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}
	name = asciiLower(unquote(name))
	switch name {
	case "pg_terminate_backend", "pg_cancel_backend", "pg_reload_conf", "pg_rotate_logfile", "pg_switch_wal", "pg_switch_xlog", "pg_promote", "pg_create_restore_point", "pg_wal_replay_pause", "pg_wal_replay_resume", "pg_notify", "pg_logical_emit_message", "pg_sleep", "pg_sleep_for", "pg_sleep_until", "set_config", "nextval", "setval", "txid_current", "pg_current_xact_id", "pg_stat_statements_reset", "pg_start_backup", "pg_stop_backup", "pg_log_backend_memory_contexts", "ts_stat", "ts_rewrite", "get_lock", "release_lock", "release_all_locks", "sleep", "benchmark", "master_pos_wait", "source_pos_wait", "load_file":
		return true
	}
	for _, prefix := range []string{"dblink", "lo_", "pg_read_", "pg_ls_", "pg_stat_reset", "pg_file_", "pg_create_", "pg_drop_", "pg_replication_", "pg_backup_", "pg_background", "query_to_xml", "cursor_to_xml"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return strings.Contains(name, "advisory")
}
