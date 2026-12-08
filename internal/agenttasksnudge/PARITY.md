# Board-task nudge owner

Reference: pinned `crates/otto-server/src/agent_tasks_nudge.rs` at
`1f2ef5417569cd885d4768c34f10deca770c4b6d`.

`New(parent, manager, activity, events)` requires the actual manager, shared
ActivityRepo and event bus. It subscribes before starting the owned event loop.
HTTP task creation calls `ScheduleSession(id)` for source request-independent
immediate delivery, then `Wake()`. `SweepSession(ctx,id)` and `SweepAll(ctx)`
return the source conservative pending result, including query failure. A
successful delivery may therefore retain one extra fast safety tick.

Close nudger admission and join it before closing manager/state. Direct sweeps,
HTTP async kicks and process checks are admitted before work starts. Close cancels
and joins them and the event reader/loop. A claimed task whose submit fails is
unclaimed using an uncancelled cleanup context before the worker releases state.
There is no fake sender, alternate task DAO or detached HTTP-owned goroutine.

## Source behavior

- Only Agent rows with effective Claude/Codex provider are eligible. First-class
  Claude/Codex require a live handle. Captured nested agents must still appear
  under the actual PTY root in a process snapshot; bare shells are refused.
- Effective provider, descendant traversal/oldest matching CLI, process parsing
  and runtime snapshot are shared in `sessionnested`. No process is signalled or
  adopted by this detection leaf. The source recognition rules distinguish native
  launchers/known JS runtimes from unrelated commands mentioning an agent name.
- A real handle must not have exited, must have lived10s, drawn nonempty history
  and remained quiet600ms. Current screen text is ANSI-stripped and Unicode
  lowercased. The shared pure promptguard table and all10 permission phrases
  block delivery; this package never auto-answers a prompt.
- Approval detection receives the row's own provider, preserving source behavior
  for captured shells. The promptguard automatic output-scanner runtime is a
  separate pending source port, not provided by this pure detection leaf.
- Idle delivers immediately after other gates. Running/Working require both task
  age and first-working observation age to reach120s. The working clock persists
  through Idle and is removed on Exited/Reconnectable/SessionRemoved, as source.
- Titles/descriptions remove Unicode controls, replace CR/LF/TAB with spaces and
  collapse whitespace. The exact source sentence is passed through the actual
  Manager.SubmitText bracketed-paste+Enter path. No shell command is evaluated.
- The atomic ActivityRepo claim chooses one winning sweep. Submit failure
  unclaims and stops the batch. Successful submission appends the clipped/trimmed
  original title to an Otto/Task/Info trail, broadcasts TrailAppended, waits400ms
  and eventually broadcasts TasksUpdated from the actual persisted task list.
- Working/Idle/Running events trigger sweeps. Lag is tolerated; closed bus stops
  the loop. A fixed deadline prevents unrelated bus traffic from postponing
  safety ticks. Start at15s; pending work uses15s, no work300s; coalesced Wake
  shortens the next deadline to at most15s without immediate duplicate delivery.

## Verification

Tests were written first. Observed REDs include missing pure/service symbols,
missing async ScheduleSession, missing TrailAppended broadcast, a process probe
admitted after Close, invalid UTF8 collapsed into one replacement, and valid
wide unsigned elapsed seconds incorrectly rejected as Go time.Duration.

Source pure assertions map to TestSourcePureContracts and
TestSourceProviderSafetyAndNestedLifetime; timing, exact prompt text/control
sanitization, all permission phrases, direct/captured/bare-shell provider gates
and nested CLI lifetime are retained. Promptguard table tests cover provider
keys, source exclusions and caller mutation isolation. Sessionnested tests cover
source elapsed/PID parsing, argv normalization, native/JS recognition, false
mentions, oldest descendant selection, cycles and unrelated processes.

Actual private SQLite and explicit owned PTY fixtures verify10s startup/quiet
and permission gates, exact literal bytes, eight concurrent sweeps delivering
once, persisted nudged_at, trail/task broadcasts, empty-pending return and bare
shell refusal. Deadline/wake tests use shorter private test clock periods while
retaining real PTY/DB/manager behavior. They await genuine manager Idle after
screen output; forcing SQL Idle before its next Working tick was an invalid
fixture premise and was corrected. Production timing constants are asserted.

An actual Manager.HumanSubmitTextChecked callback holds the submit queue while
ScheduleSession commits its claim. Close must wait for admitted work; after the
queue is released, canceled submit restores nudge_pending and clears nudged_at,
without inventing a delivery trail. No manager production files were changed.

The process command test sets PATH to a private ps fixture executable. All other
nested tests use supplied pure snapshots. No system-wide process listing, real
CLI, user workspace, real transcript or production state is accessed by tests.
Production daemon scheduler/HTTP mounting and native agent acceptance remain
coordinator-owned and are not established by this package gate.

Final evidence: `GOMAXPROCS=2 dev/go test -p 2 -race
./internal/sessionnested ./internal/promptguard ./internal/agenttasksnudge`
reported nudger PASS30.333s and promptguard PASS (cached), but detector failed
one old fixture comparing time.Time location identity after integer-second
subtraction. Its two absolute-instant assertions now use Time.Equal; no timestamp
expectation was weakened. The subsequent focused shared-leaf race gate passed
sessionnested1.321s and promptguard cached. Nudger production was unchanged after
its30.333s pass. No single all-three green run is claimed for that earlier batch.
Production files are frozen for coordinator composition after these passes.
