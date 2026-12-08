# API-client streaming checkpoint

This is the concrete source `/ws/api-client/stream` surface, not browser mocks,
a generic HTTP proxy or a source-daemon bridge. Application mounting remains the
coordinator's responsibility after independent review.

## Source and ownership

Authoritative behavior: `otto-server/src/routes/api_stream.rs`,
`otto-apiclient/src/engine/send.rs::prepare_stream` and `prepare_request`,
`engine/auth.rs`, and `feature_guard.rs::root_route_gate`. The preserved source
reference is under `.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d`;
the original six SSE predicates were also checked against coordinator-authoritative
`02a64019`. An initial Go split-CRLF expected vector was transcribed as one string;
it was corrected to the source's TWO entries, preserving both premature-empty
assertions. The first failing report is retained as a transcription failure, not
a claimed source contradiction.

`New(Options)` borrows the same actual Executor, selected Store, authenticator,
RoleChecker and GrantsRepo. It refuses a foreign executor/role/grants Store.
There is no default allow policy. `Handler.Close` fences admission, cancels
admitted handlers, closes hijacked sockets and joins request/read/connect work.
It closes none of the borrowed authorities. Call it before Executor/Tunnels/Store
shutdown. Executor admission, context and retained tunnel/client/cookie leases
remain alive until each PreparedStream closes; no second tunnel manager/cache,
script supervisor, cookie jar or credential store is introduced.

## Source behavior

- Upgrade extraction precedes required form-decoded workspace query and auth.
  Bearer comes only from the existing `otto-bearer` subprotocol parser; no URL
  token or Authorization-header fallback is introduced. Share/MCP credentials
  and unreadable/read-only agent sessions fail before upgrade. Actual workspace
  Editor and API-client Edit checks precede it as well.
- Managed-session confirmation is trusted token metadata. A managed credential
  cannot confirm a stored secret's new host by setting a request field. The
  actual Executor resolves workspace environment/overrides/auth markers and
  shared SOCKS leases in source order. Stream preparation intentionally runs
  NO request scripts and writes NO request history: the source does neither.
- First TEXT frame must decode OpenSpec `{action,kind,request}`; other initial
  frame kinds are ignored. Kinds are `sse`, `websocket`, `ws`; other kinds and
  non-open initial actions get the source error. A receive of ANY frame while
  connecting cancels preparation, including Ping/Pong consumed internally by
  Gorilla unless explicitly forwarded.
- SSE appends Accept `text/event-stream` after explicit rows, permits request settings/SSH exactly
  through the actual executor, times only the response HEAD, and permits any
  upstream status. Body can remain open until closed. Raw bytes are framed
  before Rust-compatible lossy UTF-8 conversion. CRLF/split UTF-8, multiline
  data, default event/message, comment/empty handling and unfinished tail match
  source. Pending plus new chunk exceeding1MiB errors; no final tail flush.
- WS rejects TLS opt-out, SSH ID presence, nonempty body and non-GET original
  method before preparation. Its effective timeout covers the entire connect
  including preparation and DNS. It resolves/vets the destination then dials
  ONLY those addresses; local/private opt-in remains the real workspace setting.
  No environment proxy is added to source WS's direct connection. Source's
  tungstenite webpki-only TLS mode uses existing frozen Mozilla roots with
  verified identity/SNI; no custom trust/verification bypass is exposed.
- WS relays text and base64 binary inbound; send actions are text outbound,
  including empty/default data. It preserves source open/message/error/closed
  outcomes. Invalid UTF-8 text is rejected, not changed into a successful
  replacement-character message. Each frame and aggregate message are1MiB.

## Public handshake adaptation

Gorilla rejects explicit reserved headers accepted by the source. The private
owned `streamHandshakeConn` uses only net.Conn and public HTTP/Gorilla interfaces:
it emits the prepared source headers, validates the peer against the actual
source key, then substitutes the already-validated Accept for Gorilla's internal
random challenge. Wrong Accept is never normalized into success. Destination,
authority and TLS stay unchanged. Repeated prepared header names leave the LAST
value, matching source inserts. Source-required header capitalization is retained;
no implicit Go User-Agent is added. Source response status/Upgrade/Connection/
subprotocol and attack bounds are checked before Gorilla consumes normalized
headers. Compression extensions are accepted as the source TODO permits but
never enable a decompressor absent from the source. Prefetched frame bytes keep
per-frame bounds. Cancellation closes a pending raw handshake and its callback
is joined; the callback uses the outer owned context, not Gorilla's temporary
internal context which cancels after a successful handshake.

Source tungstenite0.29 limits used:124 raw response headers;65,536 incoming
handshake bytes;512 successful4096-byte reads; after64 reads an average below128
bytes is rejected. These read-count limits depend on actual transport read
boundaries, as they do in the source. The outgoing normalization buffer4MiB covers
an admitted1MiB open frame's worst-case URI percent expansion plus default fields.
No private library API, reflection, stdlib fork or vendored library change exists.

Independent review reproduced R1–R4 with unchanged actual private-peer controls:
response HTTP version/folding/leading empties/opaque CL+TE, HTAB and subprotocol
visibility, source URI65534 bound, and close/error diagnostics. The corrected
bounded header parser follows source httparse grammar instead of stdlib body
semantics. All valid received public CloseError codes are orderly; synthetic1006
EOF uses the source reset diagnostic, and malformed UTF-8 carries the source
byte index/error length. The author unchanged-overlay replay passed API7.308s/
stream6.471s; subsequent independent final replay is recorded below. URI length is checked
before WS dial. No reviewed/activated/full-parity claim is made.

## Source six-case mapping

| Source identity | Go retained test |
|---|---|
| parses_named_event_with_multiline_data | TestSourceParsesNamedEventWithMultilineData |
| defaults_event_name_to_message_and_skips_comments | TestSourceDefaultsEventNameAndSkipsComments |
| framer_keeps_utf8_split_across_chunks | TestSourceFramerKeepsSplitUTF8 |
| framer_folds_crlf_even_when_split | TestSourceFramerFoldsSplitCRLF |
| framer_is_chunking_invariant | TestSourceFramerChunkingInvariant |
| empty_block_yields_nothing | TestSourceEmptyBlockYieldsNothing |

All original predicate groups, including5 chunk sizes and1024 unfinished-event
pushes, remain. Additional private peers cover SSE/WS/real sent headers, binary,
source subprotocol/credential ceilings, timeout/body continuity, cookies/no
history, cancellation and successful established-socket survival. Reports use
`api-stream-*` names under `reports/local`; failures stay retained. Machine-readable file/hash/evidence snapshot: `source-map.json`. The final selected
three-package race gate passed175cases/0fail/0skip: API20.292s, HTTP6.580s,
stream5.668s, `reports/local/api-stream-shared-regression.jsonl` SHA256
22a7dd6853f190b2717a1caf5bed7382f9b334303e7d14ada1d31f1f5583ce0e.
The actual shared builder now rejects malformed method/header/auth at preparation,
retains empty-token-type OAuth default, uses full Unicode uppercase and existing
WHATWG canonicalization, and sends compact source-ordered text frames without
Go HTML escaping/newline. Earlier source-backed RED reports are retained.
No external provider, real SSH/login, VM/helper, native application or browser
was executed by this worker. The selected stream gates do not replace the full
API-client regression gate or whole-app resource/distribution acceptance.

Root-only candidate `internal/apiclient/stream_ssh_actual_test.go` (tag
`apiclientssh`) stages actual OSStarter/shared-cache SSE lease continuity across
600s expiry with the existing mandatory-SHA private SSH fixture. It is code-only,
not executed by this worker; artifact and test identity are in source-map.json.

R1–R4 independent unchanged predicates subsequently passed. Independent R5/R6
controls exposed implicit gzip decoding and the Go default SSE user agent. API
clients now disable implicit compression in both local and guarded paths, using
the existing guarded option. SSE sends `Otto-ApiClient/1.0` only when the header
key is absent; explicit empty/nonempty values remain. WS build-only has no
default user agent. Author replay of all original review overlays plus selected
stream/source cases passed API7.805s/stream6.342s (exit0), recorded in
`reports/local/api-stream-r5-r6-author-corrected.log`; independent final replay
subsequently passed as recorded below. The earlier175-case gate describes its earlier checkpoint.

Updated selected three-package race after R5/R6 correction: 175passed/0failed/0skipped, API19.570s; exact package timings and report hash are in source-map.json. This is selected regression coverage, not full API parity.

Independent final replay passed unchanged R1–R6 controls plus explicit blank-UA
positive control and selected stream/source SSE controls: API7.827s/stream6.224s,
exit0. All14 production,10 author-test and5 source hashes matched; original four
review fixtures remained byte-identical. Durable log
`reports/local/api-stream-independent-final-green.log`; independent receipt
`docs/reviews/api-stream-review.md`. This closes reproduced findings at tested
boundaries. Application mounting and root-only actual SSH gate remain separate.

## Daemon mounting checkpoint

`internal/daemon/apiclient.go` now constructs the reviewed handler with the same
selected Store/executor/token repository/roles/grants, and dispatches the exact
stream path before REST bearer resolution under the existing admission/body/
original-writer cancellation and outer host/CORS layers. Shutdown fences and
cancels, then closes and joins hijacked stream work BEFORE requests.Wait and
Executor/Tunnels/Store teardown. Postman dispatch and write deadlines remain.

Actual NewApp/private WebSocket tests cover URL-token refusal, real subprotocol
auth, actual shared-executor SSE data/no-history, an idle hijacked socket, active
SSE upstream cancellation, closed admission and preserved borrowed Store. New
and existing selected host controls pass13/0/0 (daemon2.736s); the original
independent Postman blocked-write predicate also passes unchanged separately.
Exact hashes/reports are in source-map.json. No application.go edits, real
provider, child process, SSH, native helper or browser execution occurred.
