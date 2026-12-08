# Automation storage and scheduled runtime

The real selected `*state.Store` is borrowed by both repositories; constructors do not discover profiles, run tasks, read users' agents or launch recovery. No migration, dependency, daemon or UI file was changed. Private test databases use the ordinary production migration opener. Foreign-key triggers, injected SQLite failures, actual cancellation CAS and shared workflow inserts exercise transaction boundaries.

Implemented APIs and next integrations are in `PLAN.md`. Source evidence and every lexical test/assertion obligation are in `testdata/source-map.json`. Current inventory records134 source cases/453 assertion macros.102 cases/364 macro locations have author mappings;136 Go test functions include default and explicit root-only tagged fixtures. This is a navigational author map, **not independent assertion equivalence or complete runtime coverage**.32 remaining source cases are explicitly pending, along with other daemon/UI consumers. Exact source file/slice hashes and byte offsets allow independent extraction review. No Rust oracle execution is claimed for this slice.

Observed tests-first progression:

* Initial scheduled foundation: undefined repository/DTO API RED; two author test compile/vet mistakes corrected before actual tests. First private SQLite race GREEN 3.632 s.
* Five workflow handoff tests: missing-method RED, then actual delegated transaction race GREEN 4.802 s combined. Rollback, cancel before/after admission, admission/cancel race and busy/failed cancellation use real workflow rows.
* Goal Loop API RED, then source domain/DAO/policy race GREEN 2.993 s after fixing test `chronotime.FromTime` arity.
* Actual semantic REDs retained in `source_edges_test.go`: nonzero SQL booleans 2/-1, integral/nonfinite f64 wire, Serde unit-map enums; fixed using source integer truthiness and shared source serializer/enum visitor. Subsequent full race GREEN 6.974 s.
* Actual semantic REDs: direct typed error incorrectly included a field-path prefix; nil Raw Value patch incorrectly advanced occurrence generation. Fixed plain source diagnostics and null normalization. Source one-query tick test first failed on missing observable reader seam, then delegates the real SQLite reader and observes exactly one query for 8 tasks. Combined race GREEN 8.174 s/cadence 1.392s.
* Pure report policy API RED then full race GREEN 7.376 s (cadence cached).
* Actual canceled-transaction RED exposed wrong begin label. The transaction adapter now distinguishes begin/callback/commit failures without changing state ownership. Final complete focused command:

```sh
GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/automation ./internal/cadence
```

PASS automation 8.478s, cadence cached. The 43 Go test functions ran with no skips/retries. This evidence covers private pure/SQLite behavior, not actual scheduler/provider/shell/PTY execution, destination IO, full application build, UI or scale gates.

Source quirks retained: malformed schedule/destination columns become JSON null; any nonzero stored boolean is true although enabled-task selection uses `enabled=1`; unknown persisted phases become done; malformed iteration agent/evaluation columns fall back to empty/none while malformed definitions/config/ledger fail; source delete steps are separate statements; bump-counter update/read are separate operations; boot sweep commits separately per loop; source destination type empty string stays empty; report summary prefers the first `---` marker over a preceding `***`; stopped/paused/blocked and exhausted status distinctions follow source.

The generated typed Goal Loop schemas retain Serde defaults, required fields, Option/null, known duplicate rejection and unknown IgnoredAny. Criterion revision uses source string escaping and declaration order. f64 serializers reuse existing orderedjson/serdejson; no new JSON parser or Value materializer was introduced. Chrono values keep leap identity/extended years through the existing adapter.

## Subsequent runtime checkpoint

`SCHEDULED_HANDOFF.md` documents actual service/recovery/report IO/proof evidence/notifications,12 source scheduled HTTP bindings, real worktree policy and concrete shared report delivery. Explicit immediate/60-second supervisor scans are now implemented with cancellation gates around list/commit, shared manual/scheduled claims and no automatic activation. Source Goal registry/flag/operation/budget primitives and worktree provisioning are physical. The real managed roles, controller, executor recovery/retry, command verification and proof assembly are physical; `GOAL_HANDOFF.md` records source limits, dependencies and pending actual full-controller gate. Goal HTTP is physical; `GOAL_HTTP_HANDOFF.md` records its actual source14 explicit bindings. No synthetic success replaces these effects.

Latest full default private race exit0: automation27.622s and budget1.958s, including actual SQLite Goal service/retry/HTTP/cancellation guards. The preceding combined private gate passed automation21.512s/reportdelivery2.992s/channels1.332s/channelsrepo2.004s/channelmodel1.257s. Root observed five actual scheduled process fixtures PASS6.019s before neutral commandrun extraction, scheduled worktree fixtures2.470s, report canonical-case1.708s, and ordinary-report umask1.556s. Root Goal worktree1.891s, actual managed roles4.877s and all four Git capture fixtures2.231s passed. Two complete controller private PTY/actual Proof fixtures passed root9.809s; updated three-fixture suite including real HTTP compiles1.672s, actual root rerun pending. No actual external Slack/Telegram/Gmail account or user agent was used. Shared outbound protocols use real owned loopback HTTP/STARTTLS fixtures; byte-exact entire third-party MIME/parser equivalence is explicitly not certified.

Goal budget/role/prompt/temporary-file/continuation source cases now have bounded author mappings, with assertion counts still navigation rather than certification. A production-only build separately passed after replacing an accidental test-only helper reference, which ordinary package tests had masked. Native capture retained an actual truncated-metadata RED before the8MiB metadata refusal; this bounded metadata safety deviation is explicit in `GOAL_HANDOFF.md`. The original source metadata reader was unbounded.

Remaining whole-family obligations include updated actual Goal HTTP/controller gate and independent lifecycle/policy review, daemon composition/recovery/background activation, preserved UI/browser cases, independent per-assertion source review, source scale and idle resource gates. Selected passing tests do not establish full Automation parity or a9.8 quality rating.
