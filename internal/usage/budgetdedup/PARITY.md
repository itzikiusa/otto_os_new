# Budget sampler deduplication leaf

Pinned source: `crates/otto-usage/src/budget_dedup.rs`, revision
`1f2ef5417569cd885d4768c34f10deca770c4b6d`, SHA-256
`c74f250ee0d1b6e4938a40a0fa88f97bbc3359b350f1be6d4a4d2c4e2fd536ad`,
matching the parent source inventory.

| Source test | Go test |
| --- | --- |
| budget_check_skips_until_usage_config_or_day_changes | TestSourceCheckSkipsUntilUsageConfigOrDayChanges |
| first_crossing_emits_exceeded_once | TestSourceFirstCrossingEmitsExceededOnce |
| recovery_emits_once_then_stops | TestSourceRecoveryEmitsOnceThenStops |
| re_crossing_after_recovery_emits_again | TestSourceRecrossingEmitsAgain |
| independent_keys_do_not_interfere | TestSourceIndependentKeys |
| no_crossing_never_emits | TestSourceNoCrossingNeverEmits |
| clear_resets_all_alerts | TestSourceClearResetsAllAlerts |

`BudgetDedup` supports its zero value and `New`. `Apply` preserves the source's
exact `scope + ":" + key` identity, including colon-composition collisions;
it emits Exceeded once, Recovered once, then permits a fresh crossing. A mutex
serializes Go callers without changing edge behavior. Clearing removes both
alerts and the completed-check stamp; applying rows does not mark a check done.

`At`/`Now` produce a comparable Stamp (also aliased as BudgetCheckStamp) from
the usage generation, exact configuration rendering and both local/UTC calendar
dates. `MarkChecked` copies the caller's pre-check snapshot. Usage arriving
during a scan therefore causes the next tick to re-check. Independent local
midnight and UTC midnight are both tested. The source's private `at` helper is
exported here to support deterministic host integration without changing clocks
or accessing a profile. Nothing persists or wakes ClickHouse in this leaf.

Missing APIs were observed RED before production. All seven source assertion
groups and two adversarial zero-value/collision/calendar-snapshot tests pass.
The focused race command is recorded in the sibling ccusage PARITY.md:
budgetdedup passed **1.234s** noncached and was cached in the final combined gate.
No engine, native server or user profile was invoked.
