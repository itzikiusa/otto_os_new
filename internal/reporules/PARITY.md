# Source workspace repo rules

Ports frozen1f2ef5417569cd885d4768c34f10deca770c4b6d
`crates/otto-state/src/repo_rules.rs` create/get/list/list_enabled/set_enabled/delete
against the existing migrated table and findingmodel.RepoRule. All-workspace rules
are newest first, enabled rules oldest first; disabled rules remain in List. The
repository borrows state.Store. No HTTP/session instruction publication or new
migration is claimed by this leaf.

Missing New/NewRule test RED preceded implementation. Actual private SQLite race
focused1.476s; latest combined report
`reports/local/proof-memory-legacy-private-race.jsonl`, SHA256
`519b01a62b3afad3f3458bfb11986d76bdf1fd3e79e8c63c3f070dc90496b2d5`,
1pass/0fail/0skip,1.480s. Source create_list_toggle_delete behavior plus reenable
and workspace isolation are verified. Independent review pending.
