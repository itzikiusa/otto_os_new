# Usage tailer

Read-only source revision: `1f2ef5417569cd885d4768c34f10deca770c4b6d`.

| Source under crates/otto-usage/src/ | SHA-256 |
| --- | --- |
| tailer/driver.rs | fcc193b738f8577d8e96d69d0a5fc09a5e863c46efadf055e174138df370b585 |
| tailer/driver/native.rs | 6fef50288e965fc9ca4903836f48fd53bb45dd86d1fd460c47101809cff3453b |
| tailer/driver/native/agy.rs | b0e6cd0bf2a430ca70de43c5ddbc8c6977f1c52c27d92d29874afa44b06948d2 |

`New(Options)` accepts the actual ingestion authority through `UsageSink`,
`SessionsReader` through the source usage-attribution projection, explicit
private/home/data roots and optional injected watcher/generation seams. Missing
ingestion or session dependencies fail initialization. The generation defaults
to the real process-wide sessionsrepo attribution generation. Root/environment
discovery delegates to the shared transcript leaf; it does not read process
environment unless the host explicitly supplies it.

`Initialize`, `ScanOnce` and `ScanPaths` serialize state transitions. `Start`
owns startup retry, watcher collection/debounce, reconciliation and idle-release
timers. `Handle.Close` cancels and joins its loop, watcher callbacks and final
held-response journal flush. The sink/store must outlive that Close. Closing
does not cancel the final flush with an already canceled caller context.

The authoritative checkpoint is the host's `usage-ingestion.sqlite3` journal,
through the sink's atomic `CommitIngestion(checkpoint, events)`. This leaf never
opens a second ingestion store. It imports the old data-directory files
`usage_tailer.json` (+ its cursor log), `usage_tailer_seen.json`, and
`usage_tailer_codex_totals.json` through transcript primitives and never advances
those legacy files. A failed commit retains owed events and blocks further
source reads until the same pending state commits. The journal owner supplies
durable event IDs and outbox delivery; this leaf never claims delivery merely
because it parsed a transcript.

Checkpoint version 1 retains native ledgers, cursors, seen FIFO, Codex cumulative
baselines, recent correction folder, held responses/attribution/providers and
Codex metadata. Missing additive native/provider fields retain old defaults.
Malformed checkpoints stop startup rather than importing legacy state over
them. Source-required fields, nullable options, tuple lengths, and accepted
struct sequences are checked. A restored held response receives a fresh idle
clock, retaining the source's provider identity and eventual correction baseline.

Claude default-root history seeds to EOF; newly supported account histories
backfill at their original event time. Codex uses exact provider session IDs,
model changes, cumulative deltas and bounded backward baseline search; a shared
cwd grants no attribution. Grok backfills at original timestamps with disjoint
cache accounting and durable per-turn deltas. AGY provider databases are opened
read-only; incremental overlap, fingerprints, late aliases and parent/root
attribution participate in the same checkpoint. Metadata existence checks before
eviction follow source `Path.exists`, including its false result on metadata
errors. Source change detection uses byte size, without an inode reset: a
same-size replacement is deliberately not re-read.

Cadences/caps retain source values: 20-second scan, 600-second reconcile,
2-second debounce, 60-second attribution reuse, 15-second held idle,
8-MiB read window (widened for a giant complete line), 100,000 seen keys,
20,000 Codex baselines and 4,096 recent responses. Missing roots can be watched
after creation. Access notifications and irrelevant extensions are ignored;
dropped/error notifications request full reconciliation. The Darwin adapter
uses the already pinned FSEvents dependency. Builds without that adapter use
the real source polling fallback.

Source driver assertion ledger:

| Rust test | Go coverage |
| --- | --- |
| codex_thread_uuid_from_rollout_filename | TestSourceCodexThreadUUIDAndSubagentParent |
| listings_carry_sizes_and_filter_names | TestSourceWatcherPathsAndListingSizes |
| subagent_transcripts_bill_to_their_parent_session | TestSourceCodexThreadUUIDAndSubagentParent |
| read_lines_window_streams_and_widens_for_a_giant_line | TestSourceWindowStreamsWidensAndLeavesPartial |
| watcher_paths_are_classified | TestSourceWatcherPathsAndListingSizes |
| unchanged_tree_pass_does_no_attribution_or_reads | TestSourceRealisticIdleTreeHasFlatWorkCounters (2,000 Claude + 1,400 Codex files) |
| streaming_passes_reuse_attribution | TestSourceStreamingPassesReuseAttribution |
| rebuild_streams_dedups_and_keeps_final_usage | TestSourceRebuildStreamsDedupsAndKeepsFinalUsage |
| fsevents_watcher_reports_new_transcripts | TestSourceFSEventsWatcherReportsNewTranscripts (opt-in OS gate) |
| read_last_codex_usage_finds_the_newest_cumulative_snapshot | TestSourceReadLastCodexUsageFindsNewestSnapshot |
| grok_history_backfills_once_with_disjoint_cache_and_original_time | TestSourceGrokHistoryBackfillsOnceWithCacheAndOriginalTime |
| custom_session_provider_survives_a_held_response_restart | TestSourceCustomSessionProviderSurvivesHeldResponseRestart |
| codex_rollouts_under_accounts_and_codex_home_are_listed | TestSourceCodexAccountsAndCodexHomeAreListed |
| custom_claude_history_is_discovered_and_keeps_provider_identity | TestSourceCustomClaudeBackfillKeepsProviderIdentity |
| codex_exact_identity_timestamp_model_and_restart_delta | TestSourceCodexExactIdentityTimestampModelAndRestartDelta |
| checkpoint_preserves_seen_fifo_and_late_claude_correction | TestSourceCheckpointPreservesSeenFIFOAndLateCorrection |

The source rebuild helpers are `cfg(test)` only; the corresponding Go helpers
also remain test-only. They establish the final-count/dedup/source-offset
assertions without activating a historical rewrite operation. The original five
native ledger groups and two AGY reader groups remain in native_test.go and
agy_test.go, with additional real private SQLite driver-level restart/growth
coverage in TestSourceAGYDriverBackfillRestartAndGrowth.

Initial missing-driver/runtime API REDs preceded implementation. Additional
observed semantic REDs included accepted corrupt held checkpoints, rejected
valid struct sequences, version-error precedence, metadata-error eviction,
UTF-8 model-reader stop behavior, missing session authority and startup-cause
reporting; their assertions remain enabled.

Latest portable complete package gate:

```
GOMAXPROCS=2 dev/go test -p 2 -race -tags otto_no_fsevents ./internal/usage/tailer
ok otto/internal/usage/tailer 2.354s
```

This includes private filesystem, process-lifetime and owned SQLite fixtures.
It excludes actual FSEvents execution. The coordinator-only private-root native
gate is:

```
GOMAXPROCS=2 dev/go test -p 2 -race -tags otto_usage_fsevents ./internal/usage/tailer -run TestSourceFSEventsWatcherReportsNewTranscripts
```

Coordinator verification subsequently passed the actual private-root native
FSEvents test (test 0.52s, package race 1.780s, exit 0):

```
GOMAXPROCS=2 dev/go test -p 2 -race -tags otto_usage_fsevents ./internal/usage/tailer -run '^TestSourceFSEventsWatcherReportsNewTranscripts$' -count=1 -v
```

That verifies native notification on the owned fixture root. No live user
transcripts, CLI profiles, actual ClickHouse, full-engine composition or HTTP
behavior were exercised by these leaf gates. Shared transcript checkpoint error text is
not certified against a new Rust error oracle by this package's synthetic tests.
