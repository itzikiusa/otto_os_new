# MCP helper consumers

`RunServer(ctx, reader, writer, Options)` implements the frozen external
`ottod mcp-server` source consumer. It uses an owned HTTP client and the actual
daemon HTTP authority; it has no Store, daemon or native dependency. It does
not implement command dispatch or session `mcp-tools` merely by existing.

The caller supplies environment/file access, lazy base fallback, version,
owned HTTP factory/cleanup and diagnostics. Protocol IO remains borrowed.
This sequential actor cannot cancel an arbitrary blocked reader: its owner
must unblock that reader. It spawns no reader goroutine that can outlive return.
Every successfully constructed client is cleaned up on read/write/profile/
request completion paths. The client factory must clean partial construction
on an error return and must return both client and cleanup on success.

`NewHTTPClient` creates the source-style plain host client: fresh90s pool,
no global/connect timeout, TCP keepalive15s/15s/3, environment proxies and source
redirect policy. The pinned source reqwest build has no compression features;
this client disables automatic gzip. Default Accept is `*/*`; no Go user-agent
is added. Request-scoped deadlines are35s for external introspection and actual
shared per-tool budget+15s for invocation. This client deliberately permits
the source host loopback endpoint. Destination grants belong to actual daemon
endpoints and credential authority, not an invented SSRF barrier on self-calls.

Source: `.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d/crates/ottod/src/mcp_server.rs`.

| Source assertion/behavior | Retained Go evidence |
|---|---|
| `notifications_are_never_answered_or_executed` | `TestServerNotificationsProtocolAndOwnedCleanup`: no-id call never contacts HTTP; explicit null ID answered; initialized silence |
| `a_connection_profile_is_named_by_flag_and_resolved_by_the_daemon` | `TestServerSourceProfileFlagNormalizationAndInvalidID`, `TestServerActualProfileNarrowingAndFreshAuthority` |
| `a_profile_value_is_trimmed_per_id_and_a_bad_id_fails_closed` | `TestServerSourceProfileFlagNormalizationAndInvalidID`: comma blanks, max16, invalid ID, flag/env precedence |
| `long_tools_get_their_daemon_budget` | `TestServerSourceBudgets`: prefix/bare tool shared timeout+15s, long automation not clipped |
| Source enabled→status→all-specs fallback and projection | `TestServerActualListingFallbackSourceCases`: success missing shape never reads status; empty enables none; errors list compiled233 specs |
| Source whole envelope, errors and original Value semantics | `TestServerActualGovernedHTTPDefaultsOrderAndEnvelope`: real private HTTP bodies, explicit null vs default object, u64/f64/order, pretty whole pending/denied/error envelope |
| Source typed filter defaults/required/positional fields | `TestServerResolvedFilterSourceTypedDefaultsAndPositionalShape`: shared policy only; invalid filter is absent as source best-effort decode |
| Source unbounded external line vs session cap | `TestServerNoArtificialLineCap`: accepted ping line above8MiB; source session actor will have its separate8MiB drain/recover boundary |
| Source private IO/resource lifecycle | `TestServerOwnedCleanupOnSourceIOAndProfileFailures`, `TestServerFallbackLazinessAndIncompleteClientOwnership`, `TestServerActualHTTPStatusUnicodeAndCancellation` |
| Real pool/default wire/owned close | `TestServerActualSourceDefaultHeadersAndPoolOwnership`: two POSTs share one actual TCP connection; no gzip/Go user-agent; connection closes at actor return |

Initial expected missing-API RED preceded production. First focused race passed
1.767s. A real default-header wire regression then failed on absent Accept and
implicit Go user-agent, followed by corrected focused race1.698s. Expanded whole
new-package race passed2.229s. No Rust/helper/native executable or installed
profile was run. Private HTTP peers exercise the consumer's protocol and wire
behavior; they do not certify execution of an actual mounted backend feature.

The session consumer now has the explicit `RunTools` entry point described below.
Its independently verified building blocks include explicit
source env/file credentials (missing-API RED then package race2.258s),8MiB
byte framing with drain/recovery (RED then package race2.259s), and native catalog
construction (RED then focused race3.212s). Static source json! bodies are
translated by `testdata/extract_literals.py`; unknown expressions fail and exact
source byte/line/full-file hashes are recorded. `--check` is reproducible without
compiling Rust. Base32, console25, assistant8 and46 generated native twins yield
111 native specs. Every default-visible native schema matches the unchanged
original source characterization snapshot, with no fields or numeric kinds
removed. The original collector canonicalizes object keys: source execution of
new-runtime schema byte order is not claimed. Generated source removal follows
serde_json preserve_order swap_remove rather than silently shifting keys.

Session HTTP building-block focused race passed1.428s after missing-API RED.
Private peers verify all JSON verbs, bearer/session identity, original Values,
empty-success semantics, message/error precedence, response header/actual byte
checks and source text tails. DELETE keeps the source distinct successful-body
ignore behavior. A new test originally expected a late newline to trim the tail;
source checks only the first512 bytes of the retained window. The corrected
fixture retains that late newline and adds explicit511/512-byte boundary checks;
production was unchanged for this correction. No source golden was rewritten.

Session source-scoped listing, caches, native dispatch and concurrent actor now
have the scoped proof recorded below. Root
approved `ToolsIO` with explicit idempotent InterruptRead/InterruptWrite callbacks
that unblock owned IO. Ordinary success cannot implicitly close borrowed handles;
cancel/drain/error interruption must be followed by joining every owned task.

Session domain dispatch is now separately exercised by actual private HTTP
peers. `data_tools_test.go` maps all seven `run_data_tool` arms (frozen
`dispatch.rs:1163–1320`), including slim connection projection, empty-kind
filtering, source DB read-only endpoint, no new `max_rows` clamp, signed PR
numbers and best-effort secondary reads (RED→race1.340s).
`canvas_tools_test.go` maps all seven `run_canvas_tool` arms
(`dispatch.rs:1322–1592`): empty content/checkpoint writes, exact-name lookup,
create scope null, preserve-order swap removal, strict history paging and
source task-drop for indexing an unexpected scalar/array. Unicode context and
multi-codepoint lowercase tests exposed plain Go lowercase drift, corrected
using the already-pinned `x/text` implementation (no new dependency).
`browser_tools_test.go` maps all six `run_browser_tool` arms
(`dispatch.rs:1593–1774`): navigation rollback, summary projection, query/login
bindings, 1000-Unicode-scalar excerpts and 15-minute summarize budget
(RED→race1.340s). These are source consumer calls to owned peers, not live browser
or backend feature execution.

`api_values_test.go` retains the source named tests
`merge_upsert_overlays_args_on_curl_and_omits_auth_when_absent`,
`merge_upsert_on_update_keeps_every_omitted_stored_field`, and
`pick_by_name_is_case_insensitive_and_reports_ambiguity`, adding source ASCII-only
case matching, raw order and absent/null distinctions (RED→race1.325s).
`api_tools_test.go` exercises saved request/history lookup, source environment
precedence, stored/curl/explicit overlays, missing collection creation, masked
agent-shape re-read and actual governed invoke HTTP. Stored credentials never
become the tool reply. Native governed envelope tests retain executed precedence,
pending/dry-run envelopes, denial reason and ordered fallback error text.
API missing-dispatch RED→race1.342s; follow-up validation-order and Unicode
behavior REDs were fixed without changing expected assertions. Full package race
passed2.588s after all of these changes. Later checkpoints below cover central dispatch and the concurrent actor. Actual
CLI/session composition still requires coordinator-owned proof.

Central native dispatch (`native_dispatch.go`) now preserves repository lookup
before friendly-reference resolution, all concrete domain branches, assistant
session overwrite, source twin reply shaping/DELETE semantics, governed native
writers and separate text-log row counts. Private source dispatch race passed
1.382s after missing-function RED. One authored sessions-path expectation had an
extra trailing `?`; frozen `exec.rs:1451` and the existing actual routes oracle
both emit no question mark. Only that new fixture was corrected; production and
all original source snapshots were unchanged.

Listing policy RED→race1.421s covers native/alias exclusion, assistant/reviewer/
narrow listing scope, UI request stub and distinct session profile sanitization
(no added profile limit/validation). Live cache/governed private-peer tests cover
source5s successful enable cache, fresh failure retaining unexpired old data,
404-only legacy status fallback,30s gateway empty/failure caching, one refresh on
unknown gateway names, exact invoke credentials and UI-grant notification/cache
synchronization. A test initially counted both parallel gateway and enable GETs
as enable reads; its new private server now distinguishes those routes, retaining
the no-refetch assertion. Production was unchanged for that correction. The actor checkpoint below composes these helpers over actual private pipes.


`tools_handle_test.go` retains actual source call/audit ordering: profile denials
are audited before dispatch; reviewer mutations cause neither HTTP nor audit;
reviewer reads bind the trusted workspace through the governed route; native
calls audit asynchronously through `/mcp/tool-calls` with pre-send redaction,
while gateway/governed calls retain their daemon-owned audit. Initial missing
handler/audit RED→race1.421s. A required-workspace wire regression additionally
failed on the internal map wrapper around the catalog schema; direct access to
that schema fixes absent-only defaulting without replacing explicit null or
injecting optional workspace fields. Expanded context race passed1.632s.

`RunTools(ctx, ToolsIO, Options)` is now physical. Source actor missing-API RED
preceded implementation. `tools_actor_test.go` then passed race9.528s with real
allocated HTTP peers and `io.Pipe`: at most eight active tool calls, permit
release for the ninth, inline ping during a slow call, cancellation that joins
reader/HTTP work, six-second EOF call drain followed by actual cancellation and
join, and two-second blocked-writer drain using the explicit owner's callback.
Ordinary EOF never invokes interruption callbacks. The malformed repository
array case emits no reply/audit, releases its call slot and leaves later ping and
native calls healthy. Oversized/invalid UTF8/invalid JSON lines recover before
subsequent initialization/ping frames. No daemon state is opened by the helper.

A subsequent real partial-writer regression failed because the shared external
writer performed only one Write. The session actor now implements source
`write_all` followed by Flush with exact `encode response`, `write stdout` and
`flush stdout` diagnostics. No external server behavior or source golden changed.
Final bounded combined race exit0: mcpstdio10.751s, mcphttp12.225s,
ottoserver7.414s, selfcall5.249s. No Rust/native/helper executable was executed by
this worker. Actual command dispatch, trusted same-build ToolsBinary and manager
activation remain coordinator-owned gates. Existing original fixture snapshots
remain immutable; their canonical object-key collection does not establish new
runtime schema byte order. Other outward helper body order beyond the separately
reviewed Git/misc files remains an explicit review obligation.
