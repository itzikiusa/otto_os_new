# Managed agent-run implementation plan

> **For agentic workers:** Execute inline with tests first and review checkpoints. No additional subagents or source-runtime delegation are authorized.

**Goal:** Drive genuine managed CLI sessions through verified final artifacts or fresh native transcript completion, preserving cancellation, recovery and ownership boundaries.

**Architecture:** `Service` holds the actual `*sessionmanager.Manager`; production creates/resumes real agent PTYs through that manager and submits with its existing prompt readiness protocol. Incremental `transcript.ClaudeTail`/`CodexTail` feed a pure source-derived oracle. Typed options govern validated results, phase events, deadlines and cleanup; no generic success callback or Rust daemon proxy.

**Tech Stack:** Go standard library, existing manager/PTY/state/workspace/identity/transcript/core packages. No dependency or daemon composition change.

## Inventory and evidence

`testdata/source-inventory.json` records each of16 Rust source paths, bytes/SHA256, all95 test names and372 assertion-macro source lines. Counts are static source obligations, not expanded assertions or passed tests. All obligations start pending. Sources total7373 lines at the recorded revision. Source folds already ported in `internal/transcript` must map to existing tests rather than duplicate a competing parser.

| Source | Required behavior | Planned package files |
|---|---|---|
| agent_run.rs | result validation/consume, last-chance artifact on exit, guarded pending children, progress/idle/stuck/grace, bounded recovery | result.go, watch.go, recovery.go |
| turn_oracle.rs | provider-authoritative native-end rules, baseline, API failure, bounded queue/bash/handoff/idle windows, phase text/log caps, subagent metadata | oracle.go, phase.go, progress.go |
| session_turn.rs +reply/resume/lifecycle | actual create/resume/input confirmation, strict reply protocol/native fallback, ownership, lease-through-cleanup, startup cancellation drain | service.go, turn.go, lifecycle.go, reply.go, resume.go |
| fence/live_file/screen/offload | first trimmed fence; stat-gated preview; source ANSI printable text; off-runtime I/O semantics | artifacts.go, screen.go; Go scheduler-aware synchronous reads inside owned runner (no unjoined tasks) |
| fanout +retry | completion-order isolated results, quorum, deterministic caller fallback, user/automatic retry budgets and closed slots | fanout.go, retry.go |
| assist | typed target job, exclusive claim,900ms preview, stop/no apply, staged failures/cap/remember | assist.go |

## Frozen typed seam proposal

`NewService(manager *sessionmanager.Manager) *Service` holds genuine manager ownership only. `RunSessionTurn(ctx context.Context, workspace workspaces.Workspace, user identity.User, request TurnRequest) (TurnResult,error)` is the DB assist-facing plain-chat protocol. `TurnRequest` contains `ExistingSessionID *string`, `Title,CWD,Provider,Prompt string`, `Meta json.RawMessage`, `StuckAfter time.Duration`, `OnReady func(string)`. Result contains `Reply,SessionID string`. `RunSessionTurnWith` additionally takes typed `TurnOptions` (DoneFile, validator, TranscriptFallback, KillOnStall, Oracle, phase/completion sinks). Context cancellation spans lease admission, startup, submission and observation. The service does not invent provider commands or bypass manager policy.

Manager APIs confirmed physical: Create/Get/EnsureLive/KillSession/Suspend/LiveHandle/LiveCount/HoldForTurn/RecordUserMessage/SubmitPrompt/TranscriptRootsFor/ProviderHome. Await owner confirmation for source `activity_artifact`, descendant CPU `tree_active` and permission policy getters before coding the consumer. Missing required progress inputs must not be approximated by PTY repaint activity when a provider transcript exists. Native roots derive from manager account/private roots, never another HOME lookup.

## Lifecycle and completion contract

- The same session admits one managed turn at a time, held through cleanup. A canceled queued waiter owns no process and cannot stop its predecessor.
- A created failed turn with retirement enabled is killed; a resumed failed turn stays alive. Explicit owner cancellation suspends a resumed session and kills a created one. Startup and teardown are joined before releasing admission.
- Successful sessions stay resumable/openable. Failed final recovery attempts stay openable except manual stop. Prior failed attempts are killed before retry; superseded is checked only before retries; a completed result wins a late stop.
- Plain chat uses a private per-turn reply.json with strict nonempty `reply` JSON and atomic-publish instructions where provider policy permits; Claude/Codex native final reply fallback remains source-compatible. Strict engine protocols never accept transcript text without their validated file.
- Native transcript baselines are captured before prompt submission. Identical prior prompts/replies cannot satisfy the new turn. Confirm user-turn growth and distinctive normalized prompt slice,45s +5s/10live capped180s, resend8s capped4.
- Source oracle windows:20s idle confirmation,90s missing handoff grace,10s nudge,15min handoff/background linger,60s undelivered queue bound. Pending child evidence comes from parent notifications, not a child's own stop field. Child artifact movement resets idle confirmation and stall clocks.
- Silence never completes a provider without a native signal. Grace expiry alone does not kill visible work. Managed turn absolute cap10h includes startup; callers may cancel sooner without redefining source constants.
- Source result watcher consumes only complete nonblank validated text, retains partial files and checks again after process exit/removal. Default lenient object/array search tries at most8 openers and must use source-compatible strict JSON values.

## Task1: Source fixture functions

Files: result_test.go/reply_test.go/artifacts_test.go; result.go/reply.go/artifacts.go.

- [ ] Write exact source cases for partial/empty/valid/wrapped JSON, first8 candidate bound, source JSON validation; reply formatting/empty/native fallback/provider permission rule and unique cleanup.
- [ ] Observe RED: `GOMAXPROCS=2 dev/go test -p 2 -tags sqlite_fts5 ./internal/agentrun -run 'TestSource(Result|Reply|Fence|Stat)'`.
- [ ] Implement pure functions and stat-gated artifact reads without altering source assertions.
- [ ] Observe GREEN and record exact source line-to-Go assertion mappings; keep unresolved obligations pending.

## Task2: Pure turn oracle

Files: oracle_test.go/phase_test.go/progress_test.go and corresponding implementations.

- [ ] Port all32 source oracle cases, reusing actual transcript folds/tails. Feed controlled timestamps to exercise windows without sleeping minutes.
- [ ] Observe RED for missing oracle APIs, then implement ordered source rules including queue-only expiry, pending-ID keyed bash clock, separate child/message anchors, API failure and Codex abort/new-turn boundaries.
- [ ] Preserve phase text, log-cap elision counts and bounded metadata cache; meaningful private file movement tests.
- [ ] Focused GREEN; reconcile any already-covered transcript assertions against existing parser tests.

## Task3: Genuine managed session lifecycle

Files: lifecycle_test.go/private_shell_test.go/service.go/turn.go/lifecycle.go/resume.go.

- [ ] Write private migrated SQLite/workspace/user fixtures with isolated HOME and actual provider registry pointing only at a temporary shell-agent script. The script receives a real submitted prompt, writes partial then atomically complete reply.json, and stays resumable. No commercial CLI/profile/network.
- [ ] RED: real create→ready→submit→result; prior-turn baseline rejection; exit/result race; no-result exit; canceled lease waiter; joined canceled startup; created kill/resumed suspend; unauthorized crossuser/workspace persisted resume.
- [ ] Implement concrete manager integration and keyed lease ownership; use actual manager SubmitPrompt and activity/descendant probes. No fake host callbacks.
- [ ] Scoped race GREEN with no leaked child/goroutine/artifact; verify second real turn resumes same ID and cleanup cannot kill successor.

## Task4: Watcher and recovery

Files: watch_test.go/recovery_test.go/watch.go/recovery.go.

- [ ] RED source status transitions, held artifact linger/stuck/grace gates, progress note rate limiting, source-only retry dispositions and result-winning-late-stop.
- [ ] Implement typed real manager-backed watcher, explicit attempt run contract and bounded retries; callbacks only convey caller-owned reporting/attempt boundaries, never fabricated result success.
- [ ] GREEN against real private shells and controlled pure clocks, preserving final failure inspectability.

## Task5: Assist and fanout

Files: assist_test.go/fanout_test.go/retry_test.go and corresponding implementation.

- [ ] Port all8 assist,8 fanout,5 retry source tests and their assertion intent. These control-flow tests may use deterministic test adapters, but production service is always concrete manager-backed.
- [ ] Observe RED, implement typed orchestration, join live preview cancellation, apply at most once and never after stop, isolate panics to failed slot, preserve completion order/quorum/retry semantics.
- [ ] GREEN then independent root-selected review, including lifecycle and authority review.

## Acceptance boundaries

Do not claim package/source complete from fixture helpers alone. Source95/372 obligations require reviewed exact mappings plus scoped race evidence. DBassist remains pending until it consumes the genuine service and exercises private PTY completion with its authorization checks. Root daemon composition, commercial agent compatibility, full application build/E2E, real usage benchmarks and feature ledger completion remain coordinator-owned gates. No commits/manifests or original source writes in this scope.
