package sqlaccess

import "testing"

func TestSourceSideEffectFunctionFamilies(t *testing.T) {
	for _, name := range []string{"pg_terminate_backend", "pg_catalog.\"pg_terminate_backend\"", "`GET_LOCK`", "release_all_locks", "sleep", "benchmark", "load_file", "nextval", "setval", "pg_reload_conf", "pg_rotate_logfile", "pg_switch_wal", "pg_switch_xlog", "pg_promote", "pg_create_restore_point", "pg_wal_replay_pause", "pg_wal_replay_resume", "pg_notify", "pg_logical_emit_message", "pg_sleep", "pg_sleep_for", "pg_sleep_until", "set_config", "txid_current", "pg_current_xact_id", "pg_stat_statements_reset", "pg_start_backup", "pg_stop_backup", "pg_log_backend_memory_contexts", "ts_stat", "ts_rewrite", "release_lock", "master_pos_wait", "source_pos_wait", "dblink_exec", "lo_unlink", "pg_read_file", "pg_ls_dir", "pg_stat_reset_single_table_counters", "pg_file_rename", "pg_create_logical_replication_slot", "pg_drop_replication_slot", "pg_replication_origin_create", "pg_backup_start", "pg_background_launch", "query_to_xmlschema", "cursor_to_xml", "pg_try_advisory_xact_lock"} {
		if !FunctionHasSideEffect(name) {
			t.Fatal("accepted", name)
		}
	}
	for _, name := range []string{"count", "concat", "coalesce", "lower", "now", "my_ext.run_sql", "table_to_xml"} {
		if FunctionHasSideEffect(name) {
			t.Fatal("false positive", name)
		}
	}
}
