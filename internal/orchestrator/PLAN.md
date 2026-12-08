# Claude PTY and plan orchestration port

> Execute inline with tests first and coordinator review checkpoints. Source is read only; no subagents, manifests, daemon composition, user profiles, commercial CLI execution or remote calls in this scope.

**Goal:** Supply the actual fresh Claude PTY runner needed by plugin ClaudeRunner and feature hosts, plus the source plan/parser/executor primitives. Every successful live reply must come from the pinned transcript of a real owned PTY process.

**Architecture:** Reuse the physical leaf `internal/pty`, `internal/sandbox` and shared `internal/transcript` folds. This package owns fresh one-shot processes; `internal/agentrun` owns managed session turns, result-file completion, turn oracle, recovery and resume. They are separate source contracts. Source `otto-orchestrator` never substitutes a result file for fresh Claude transcript completion. Root composes existing plugin ClaudeRunner through a small typed delegate after the runner passes actual private PTY tests.

## Source inventory

`testdata/source-inventory.json` records five Rust files,2396 lines,31 source test names and92 assertion-macro source lines, including all four crate source files and core wire types. These are static obligations, all pending until individually mapped; counts do not imply expanded assertion coverage or passing tests. Full-file SHA256 and source line anchors are included. Source Cargo dependencies have been inspected; no new Go dependency is needed.

| Source anchor | Contract | Planned files |
|---|---|---|
| crates/otto-orchestrator/src/claude_pty.rs:31–53,168–355 | genuine PTY startup, paste, pinned reply, progress deadlines, fresh retries, teardown | runner.go, runner_test.go, fixture_test.go |
| claude_pty.rs:379–457,500–684 | incremental strict partial UTF-8, shrink reset, latest parent end_turn text, first API error, user text and count | reply_tail.go, reply_tail_test.go; shared transcript event fold |
| claude_pty.rs:94–145,462–493 | exact full/untrusted argv, macOS confinement, control filtering, canonical cwd and transcript roots | command.go, command_test.go |
| crates/otto-orchestrator/src/parse.rs:12–176 | JSON-fence-first array extraction, exact tagged action schema, live-reference validation | plan.go, parse.go, parse_test.go |
| crates/otto-orchestrator/src/lib.rs:26–269 | live provider list/default, exact planner/optimizer prompts, optional optimize fallback and focused-session fallback | planner.go, planner_test.go |
| lib.rs:275–360 | non-Claude headless argument placement, process failure and wall timeout | exec.go, exec_test.go |
| lib.rs:367–486 | sequential typed host executor, partial spawn failures, continue after action failure | execute.go, execute_test.go |
| lib.rs:586–699 | owned scratch lifetime, UUID data fence, denied tools/strict MCP and native sandbox | untrusted.go, untrusted_test.go |
| crates/otto-core/src/api/orchestrator.rs | request/response/tagged action wire types, u8 count and defaults | plan.go; shared serdejson parser |
| crates/otto-server/src/modules.rs:292–390 | workspace Editor check, Claude trust, user/workspace-scoped sessions/connections, execution revalidation and real host effects | coordinator-owned integration, no placeholder handler |
| crates/otto-orchestrator/src/e2e_stub.rs | explicit isolated E2E fixture sentinels, safe vault artifact publishing, named design formats | inventory retained; fixture-only integration deferred to root approval |

## Typed seams proposed before implementation

`NewRunner(options RunnerOptions) (*Runner,error)` owns a server lifecycle context and tracked turns. Options contain binary, prefix arguments for private test reexec, explicit environment pairs, transcript roots and HOME resolved by host, and an owned scratch root. No injected reply callback or fabricated PTY handle. Source process defaults may be exposed through an explicit production constructor; tests always supply private roots and cwd. No public timing override via HTTP/JSON.

`Runner.RunPrompt(ctx context.Context,prompt,cwd string,model *string,noProgress time.Duration) (string,error)` runs FullTools. `RunPromptMode(...,mode TurnMode)` supports Untrusted. `Close()` cancels and joins all owned turns. A closed runner refuses admission. Source constants remain production defaults; private package tests can shorten timing gates without weakening their ordering assertions.

`Context` contains typed session fields ID/Provider/Title/Status, connection fields ID/Name/Kind, CWD, DefaultProvider and AvailableProviders. `Action` has one tagged source variant (spawn_sessions, broadcast, open_connection, run_command); source count is uint8, validated runtime range1..8. `ParsePlan`, `FindJSONArray`, `ValidatePlan` are pure. `OrchestrateRequest/Response` preserve source fields/defaults, using existing shared serdejson Uint8 for accurate source extraction errors. A detailed strict source error matrix precedes choosing an internal tagged-union representation.

`Orchestrator` holds the concrete runner. Planner uses model haiku and120s no-progress; plugin adapter passes its physical180s constant. `PlanSpawner` and `PlanIO` are narrow source host boundaries, returning real created IDs/results; source executor records failures per action and continues. Production adapters remain root-owned. Validation is mandatory again at the HTTP host before side effects.

`ReplyTail` is local incremental I/O state, calling shared `transcript.ClaudeScanState` rather than adding an event parser. Source completed lines use Rust-lossy UTF-8; an unterminated partial line must pass strict UTF-8 before JSON. Existing ClaudeTail differs on partial decoding and inode replacement, so cannot silently replace this contract. Coordinate a tiny shared lossy-decoder export, or explicitly approve a local byte decoder before implementation. File poll progress is actual bytes read; missing/unreadable files do not advance progress. Poll reads only the current stat snapshot. Reset on shrink as source; no most-recent-file discovery.

## Lifecycle and timeout assertions

- Canonicalize cwd when possible, use the same value for child and transcript encoding. Fresh UUIDv4 and pinned transcript path on every attempt; resolve across host-selected Claude roots, never a user's unrelated most-recent session.
- Wait for nonempty PTY output plus600ms quiet, at most20s; exit before input is a startup failure. Paste sanitized text inside ESC[200~/ESC[201~, wait200ms, then CR. Both writes have120s bound and cannot park unrelated Go work.
- Poll every250ms. Any newly read transcript bytes or newer PTY output resets no-progress. Reply wins before API error, exit and deadline checks. On exit make a final transcript poll before reporting incomplete reply.
- The one-hour cap starts after spawn and includes startup, input writes and observation. Source checks this cap during observation; preserve ordering rather than changing it into a distinct spawn timeout. A continuously progressing but never completing process eventually reaches it. Caller no-progress is a resettable stall window, never a wall timeout.
- Up to three attempts with3s backoff and fresh session IDs. A spawn error returns immediately. A drive error retries; first terminal `agent error:` stops. Cancellation interrupts startup, writes, poll and backoff and never starts another attempt.
- Always kill/close/reap the owned PTY after success or failure. Cancellation racing spawn must drain the spawn result and tear it down before the turn joins. Close cannot leave a process running or release admission before teardown. No managed-session DB row is created by a fresh turn.
- Untrusted uses empty tool allowlist, exact source denied list, strict MCP config and supported macOS Seatbelt around the actual binary. FullTools retains source argv. Caller fences third-party text. Remove only the UUID child scratch directory created by that invocation; never its parent or supplied existing directories.
- Managed result files, native completion oracle, ten-hour managed turn cap, pending children, recovery and resume are agentrun's explicit separate obligations. No claim that the fresh runner completes those by itself.

## Phase1: Pure source behavior, tests first

Files: command_test.go, reply_tail_test.go, parse_test.go and corresponding implementations.

- [ ] Add source-derived tests for every test in claude_pty.rs/parse.rs, model trimming and exact denied argv. Split reply input at1/3/7/64/1000 bytes including invalid UTF-8, valid unterminated JSON, API errors, sidechain, nontext, latest nonempty final, shrink and idle reads.
- [ ] Add all action variants, u8 schema boundaries, missing/null/wrong/duplicate fields, JSON fences before prose arrays, escaped brackets/strings, unrelated and nested arrays, first schema error and exact provider/reference/count/text validation.
- [ ] Observe meaningful RED with `GOMAXPROCS=2 dev/go test -p 2 ./internal/orchestrator -run 'TestSource(Command|Reply|Plan)'`. Request root observation/authorization before the first native package lane.
- [ ] Implement only enough source behavior to pass, preserving shared parser/folds. Map each source test/assertion to the actual Go test before changing inventory status.

## Phase2: Real private PTY lifecycle

Files: fixture_test.go, runner_test.go, runner.go.

- [ ] A test-binary reexec fixture runs as an actual PTY CLI, reads bracketed paste/CR, and publishes native Claude JSONL under explicit private roots. Use existing unix termios to emulate the real input boundary; no commercial agent/profile/network access.
- [ ] RED actual prompt roundtrip and argument capture; canonical path/root precedence; asynchronous large blocked input; partial transcript progress resetting stall; PTY-only progress resetting stall; unchanged transcript causing stall; progressing process reaching one-hour test clock; terminal API stops; recoverable failure retries exactly3 with unique IDs; spawn failure once; final result on exit; wrong-session reply rejected.
- [ ] RED cancellation before spawn/during startup/paste/poll/backoff, concurrent turns, Close cancellation/join and idempotent Close; verify child reaped and private scratch ownership. Use bounded waits and deterministic event synchronization, not test retries hiding races.
- [ ] Implement concrete actual PTY runner, then scoped race gate. Private timings shorten waits but assert production constants independently. Preserve failure text/source classification.

## Phase3: Planner, safe host executor and utilities

Files: planner_test.go, execute_test.go, exec_test.go, untrusted_test.go and implementations.

- [ ] RED exact source prompt text including provider registry/fallback/default steering and escaped debug titles; optimize trim/empty/failure fallback; ai_fallback only with focused ID; direct RunAgent uses actual runner.
- [ ] RED ordered host execution, partial spawn IDs, continuation after each failure, exact result detail and action indices. Test adapters model host failures only; no production success stub.
- [ ] RED private executable argument capture for positional `--` and inline flag, nonzero stderr first200 Unicode characters, lossy output, cancellation and timeout process cleanup. This helper is for non-Claude CLI calls only.
- [ ] RED source scratch cleanup/fence uniqueness and exact macOS wrap arguments; actual sandbox fixture lane root-owned if native integration requires it.
- [ ] GREEN all31 inventoried source tests' intent plus added lifecycle tests; retain isolated E2E fixture obligations separately pending until actual E2E integration.

## Phase4: Coordinator handoff

- [ ] Send frozen real runner seam and exact scoped race evidence to root for plugin ClaudeRunner composition; no plugin/daemon edits in this ownership.
- [ ] Root exercises a real private PTY through plugin host authorization/lease/API path and eventually planner routes with actual user/workspace permission scoping and execution revalidation. A nil adapter must remain explicit unavailable until composition is real.
- [ ] Coordinate agentrun completion/result-file/recovery integration without replacing either source contract or importing plugin protocol into leaf runner.
- [ ] Record source-to-Go assertion map, exact commands/logs and remaining E2E/native/UI/integration gaps. No complete feature claim from parser or fixture helpers alone.

## Verification boundaries

No Go or native compiler was run while authoring this inventory/plan. Production implementation is pending coordinator checkpoint. Pure read inventory and source hashes were generated with Python standard library only. Root owns full application gates, commercial CLI compatibility, distribution/build/resource claims, real account setup and route registration. No old daemon delegation, fake Claude response, shell print-mode substitute or generic CRUD endpoint qualifies as this feature.

## Implementation checkpoint

Concrete runner, local shared-scanner ReplyTail, source command modes/confinement/fence/scratch, native private fixture tests, plan extraction/validation/wire types, planner/optimizer, ordered executor and non-Claude CLI helper are physical. Shared owners supplied Content/Identifier/StrictUnknown/typed-prefix/array/custom error composition and plain formatting; only the approved new-file lossy UTF-8 export was authored outside this package. Actual350 Rust vectors pass. Current full scoped race passes orchestrator12.333s/transcript3.101s; see EVIDENCE.md for exact commands and prior failures.

Phase4 daemon/plugin composition remains coordinator-owned. Source31 exact assertion review and5 isolated E2E sentinel fixtures remain pending; no live canned agent branch was introduced. Direct raw HTTP parser entry points may be needed at coordinator gateway composition to preserve malformed whole-document error precedence, as documented in EVIDENCE.md. Do not mark the whole orchestrator feature complete from this scoped checkpoint.

## Current source-case closure

Raw parser entry points now preserve original-byte streaming extraction. Forty further actual Rust vectors pass (390 total). Exact31-case/92-assertion mapping is physical with no missing Go assertion references. Current race passes orchestrator16.831s/transcript3.128s; per-assertion proof records91 executed lines plus the sole original unsupported-Seatbelt alternative. All five isolated source E2E cases now pass through actual private fixture PTYs using15 coordinator-captured source responses, with no production canned branch. See SOURCE_PARITY.md and the machine-readable assertion map for explicit remaining host/browser/artifact/platform references. Source case parity does not imply these integration references are complete.
