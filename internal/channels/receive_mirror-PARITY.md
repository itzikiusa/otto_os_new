# Channel receive Mirror, transcript and attachment leaf

This leaf implements frozen source `otto-channels/src/mirror.rs` (1,987 lines),
`transcript.rs` (1,130) and `attach_guard.rs` (387). Original source is untouched.
The machine inventory is `receive_mirror-source.json`: 53 original named cases,
174 assertion-macro candidates. All 53 cases now have authored original-vector
references, including the original fault-adapter unit vectors beside the real
private transport integrations. Individual assertion reconciliation remains
explicitly pending: neither an inventory nor a grouped authored test is
independent certification.

## Concrete host seam

```
NewMirror(MirrorOptions) (*Mirror, error)
Attach(context.Context, sessionID string, Adapter, chat string, thread *string, agentReply bool) error
BeginTurn(sessionID string)
WaitTurnDone(context.Context, sessionID string, cap time.Duration) error
Cancel(sessionID string)
Close(context.Context) error
```

`MirrorOptions` requires the actual same `*sessionmanager.Manager` and a host
lifecycle context. Manager/provider-aware `ActivityArtifact` is the sole
artifact lookup. Unsupported providers produce the source notice; no invented
transcript path or idle response exists. Claude and Codex JSONL are actual
private files in tests. Codex tool/text normalization calls the existing
`transcript.Fold(ProviderCodex,...)`; it does not duplicate the neutral parser.
The bridge borrows this Mirror and the frozen sender `Adapter` implementations.

Home/DataDir option pointers are copied and nil means absent. TempRoots nil
captures `/tmp` and the process temp directory at construction; explicit empty
means no scratch roots. Boot must supply its captured home/data authority.
`Improver` is optional as source; when present it must be the actual host
improvement engine, implementing `EvolveInteraction(ctx,id) *string`.
Mirror owns and joins every admitted tailer, typing loop and improvement task;
it borrows manager, adapters and state. Host shutdown order is receiver
supervisor, Bridge (join accepted work), Mirror, then manager/store. A timed-out
Close retains ownership and subsequent Close waits on the same completion.

## Preserved behavior

* One tracked tailer per live session; canceled entries are replaceable and an
  old teardown cannot remove its successor. Existing attach refreshes the
  destination; a new turn snapshots it for feed/replies, while old pending
  replies retain their original adapter, chat and thread.
* Provider/session artifact wait 120 seconds at 500 ms; transcript reads consume
  only complete valid UTF-8 lines, history timestamps are filtered against
  attach time, and the backward history scan uses 256 KiB chunks plus the source
  120-second margin. Truncation resets the provider parser. Active polls are
  300 ms and idle polls double to 3 seconds, waking on turn activation.
* Activity feed retains 250 lines, throttles edits at 2.5 seconds, budgets 3,500
  Unicode scalars plus the original elision note, cycles eight status phrases
  at 3.5 seconds and uses 30-second idle probes. Five consecutive failures or a
  permanent error disable that turn's feed; rate limits cool down for 60 seconds.
  Its periodic deadline survives short parks and begin-turn resets. Pinned
  Tokio 1.53.1's five-millisecond late grace and `Skip` modulo alignment are
  preserved; the idle probe is separate and causes no periodic background
  wake while parked.
* Typing is adapter-capability-dependent, every four seconds while active, and
  parked between turns. The ten-minute silent-turn watchdog parks activity;
  a later Tool re-arms it, Final and post-Final stray activity do not.
* Final text is deduplicated, optional explicit send blocks are honored with the
  source fallback to full text, file directives are stripped from chat text,
  and the exact shared channel redactor is used (emails retained in replies).
  Long replies upload investigation.md first, retaining accepted parts across
  rate-limited retries. A permanent upload failure still posts the head with
  an honest failure note. Pending queue cap is 64; transient/ambiguous send
  failures are not blindly retried. Original pending destination survives later
  turns; liveness retirement does not discard a rate-limited pending reply.
* Attachments follow symlinks before component-prefix policy checks, reject
  broad cwd roots/protected dirs/credential names/.git/multiple hardlinks,
  enforce the 20 MiB cap before and during the raw binary read, and retain the
  original upload-once retry/notice behavior. Nonexistent raw roots and `..`
  components are preserved instead of silently cleaned into wider authority.
  Outward filesystem refusals preserve Rust's errno-only display, not Go's
  path-bearing wrapper; the full path/cwd remains only in daemon warning fields.

Claude MCP summaries use the first raw input-object entry. The actual daemon
enables Serde `preserve_order` through `ottod → otto-server → otto-design`;
shared `orderedjson.Decode` preserves that order and duplicate first-position,
last-value behavior. The first non-string entry falls back to the tool name,
even when a later entry is a string. Codex still uses the unchanged neutral
transcript parser and fold. The history optimizer's 120-second margin uses
the existing leap-aware `chronotime.CheckedAdd`, matching source Chrono
arithmetic rather than retaining leap nanoseconds after a Unix subtraction.

Source quirk preserved: `WaitTurnDone` is driven by the source turn watch,
which becomes idle on Final before pending final delivery has necessarily
been accepted. The bridge must not equate that signal with provider delivery
confirmation. Source FIFO/transport behavior remains separately owned.

## Evidence and limits

Missing API REDs were observed off graph through Go overlays, before production:
`/tmp/otto-channel-attach-red.log`, `...-transcript-red.log`,
`...-mirror-format-red.log`, `...-delivery-red.log`, `...-mirror-red.log`,
`...-mirror-timing-red.log` (each prefixed `otto-channel`).

Meaningful later source regressions retained:
`/tmp/otto-channel-attach-component-red.log` (raw root and symlink-parent
resolution), `/tmp/otto-channel-transcript-truncate-red.log` (old Codex turn
leaked through truncation). Corresponding narrow correction gates passed;
combined source/lifecycle gate passed race 2.551 s before the later timing
and expanded original-vector suites. Timing helper source gate passed race
2.965 s. Expanded original-case/private runtime gate passed 8.968 s; final
same-scope gate plus all unchanged independent MCP ordering predicates and
leap-margin regression passed **race 9.207 s**, exit 0:
`/tmp/otto-channel-mirror-final-reviewed-source-race.log`.
The initial independent ordering RED is retained at
`/tmp/otto-channel-mirror-independent-order-red.log`; the source-leap optimizer
RED is `/tmp/otto-channel-history-leap-red.log` and its narrow GREEN was
1.493 s. Production hashes and log digests are in the machine inventory.
Independent MCP-order/private shutdown replay passed race 9.014 s at
`/tmp/otto-channel-mirror-independent-final-corrected.log`. The reviewer then
reproduced two additional contracts: short status resume invented a tick
(`/tmp/otto-channel-mirror-independent-status-red.log`, 0.453 s), and a real
private Telegram attachment-refusal note exposed a full local path through Go
PathError (`/tmp/otto-channel-mirror-independent-error-red.log`, 0.709 s).
Both original predicates are retained in permanent tests. Approved corrections
passed the full authored source/private gate **race 9.164 s**, exit 0,
`/tmp/otto-channel-mirror-final-fixes-source-race.log`; independent postfix
replay of these last two findings remains separate and pending. The machine
inventory preserves previous production snapshots alongside the current one.

The concrete private integration uses actual Manager + Store, captured private
home/provider transcript roots and actual Telegram adapter over an owned HTTP
peer. Reply/attachment error/retry tests use actual Slack/Telegram transports
against owned HTTP peers. No installed CLI, remote channel, native process,
user profile, Rust compiler or original daemon was invoked. Daemon mount,
actual channel credentials, actual agent child and independent complete source
assertion reconciliation remain outside this leaf's authored evidence.
