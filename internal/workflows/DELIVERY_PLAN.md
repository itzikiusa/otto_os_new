# Source workflow progress and result delivery

Pinned source: workflow_engine.rs367–552 and2198–2417; run/admission.rs561–607,
run/schedule.rs211–238,615–750, run/finalize.rs. The ledger pins full source SHA
and the four original pure cases with every source assertion reference. No Rust
oracle rebuild is needed or claimed.

Phase1 ports exact source target/summary/reportable/brief functions. Original
four cases and additional strict case/empty-string/signed-int score tests were
staged first and observed undefined APIs RED. Reuse orderedjson/valueWire and
textutil; no new JSON scanner. Foreign origin never changes the workflow
workspace bot authority. Empty strings are absent; whitespace is retained.
result_chat overrides chat/thread.

Phase2 adds one typed owned progress pump per resolved chat run. Source uses an
unbounded ordered queue, so preserve it and report that resource limit honestly;
no invented drops or caps. Build one actual adapter/secret read per run. Missing
integration drains the queue. Redact text and files before actual SendFormatted
or Upload. Blank-chat text is skipped but file behavior remains source exact.
Step text clips at1MiB on a UTF-8 boundary, adding the exact source suffix.
Close fences posts and joins the pump. Ordinary run cancellation stops agent and
Review children before draining; Service.Close cancels outbound calls and joins
all pumps before borrowed stores/secrets/transports close. No detached sender.

Phase3 driver start/step/attachment/final messages and final delivery: drain
progress before terminal CAS. Normal terminal write failure emits no final result. Source canceled finalization
continues delivery/event with revision0 on write failure; a canceled CAS no-op
leaves a newer retry untouched. Cancel winning normal CAS retains canceled semantics. On success prefer actual
WriteFinalOutput bytes, otherwise source generated summary.md. Borrow the same
actual root-owned reportdelivery.Service for guarded webhook delivery; require
UsesStore/UsesSecrets/UsesTransports identity to match the real Channel host.
Use existing adapters for chat, no second sender or guard. Best-effort delivery
never changes a successful node into synthetic failure or marks a failed send
as delivered. Final event comes after actual delivery attempts.

Proof assembly must borrow the actual Proof service before claiming source
pack creation/link completeness. Existing persisted ProofPackID can be rendered;
no fabricated pack is created. Node-specific rich Review/Improve
messages require exact source call mapping after the generic pump is stable.

Tests: actual migrated SQLite, actual transports and private encoded HTTP peers;
assert ordering/redaction/one secret read/1MiB boundary/drain-before-terminal/
partial upload failure/no cross-workspace tokens/cancel and Close joins. Never
use commercial endpoints, provider CLIs, user profiles or installed channels.
Application pointers/boot recovery and automatic producers remain root-owned.

Verified checkpoints: pure source assertions race1.728s; actual queue peer2.142s;
actual final sender2.232s; source Proof assembly2.299s; actual top-level driver
queue/CAS/proof/result/event ordering1.961s. All use private migrated SQLite and
allocated HTTP peers; no installed channel or provider state. Shared metadata
identity1.920s, sender identity1.670s, Workflow borrowing2.242s and optional
Automation borrowing2.259s preserve actual pointer authority and close order.
Root must wire one actual shared sender and Proof; helpers alone are not mounted
application proof. Inner loop generic posts and richer node-specific posts remain
pending and are not covered by the top-level driver test.

Source human_approval has no direct ProgressSink messages; common reportable
start/done/handoff delivery covers its chat progress. Preview exposure is the
separate Product publication gate, not an additional sender. The latest full
ordinary gate including later loops/Product/Swarm/verifier is workflows40.515s
and workflowhttp8.861s; actual host lifetime helpers2.659s. Native and mounted
shared Proof/Delivery gates remain separate coordinator evidence.
