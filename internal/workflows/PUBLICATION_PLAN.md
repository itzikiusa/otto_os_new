# Source Product publication workflow

Inventory pins the entire workflow_product_publish.rs and seven original source
cases plus every assertion site in helper/fixture code, including exact outbound
Jira/RFC payload/property assertions. Each case and assertion now maps to the privately verified tests in the companion ledger.

Borrow the actual WorkflowProductHost service/repository. Use approved stateless
access.RoleChecker and Issues repository on the already selected Store. No new
policy, credentials, clients, runtime, callback executor or privileged user is
created. Product owns typed Value-flavor request parsers and real publication
transport; Workflow owns the frozen Preview and exact human gate policy.

Dry run defaults true. Source parameter presence (not truthiness/type fallback)
controls story selection. Require own workspace, Editor role and actual account
owner authority before reading destination and PublicationSnapshot. Freeze body,
reviewed content/hash, account URL/label, request and source mode. Validate exact
Jira/RFC destination exclusion and content identity before exposing the preview.

Human approval parses any publication_preview then persists that exact preview
in its current node output before opening the gate. Existing atomic approval DAO
retains it in the success output. Do not fabricate approval metadata.

Live execution requires the same graph human node, successful recorded state,
not waiting, persisted approved_at/by/current approval_node_id, true approved,
matching run ID/by and Value-equal recorded frozen preview/output. Reject every
non-null/nonempty configured destination override that differs from the frozen
request. Recheck actual story workspace, Editor and account ownership, then call
Product.PublishAsStoryOwned or PublishAsRFCOwned. Those share the real transport
and synchronously join this accepted irreversible create/record operation even
if Workflow cancellation arrives; normal run-cancel authority still wins after
that owned call joins. Never close Product or wait on unrelated publication jobs.

Tests start offgraph with actual migrated SQLite, actual role/account authority,
private real publication peers and original source side-effect assertions. Root
owns application binding and native lanes. No external publication is performed.

## Current evidence

The actual private Jira/RFC node and full persisted-human-decision driver passed
race3.484s. Tests verify frozen body/hash, source destination override and stale
or tampered preview refusal, actual role/account authorization, one create and
precisely two RFC full-width property writes. A blocked private peer proves
Workflow.Cancel/Close joins this accepted Product-owned commit while the run
remains canceled after the real result is recorded. Workflow never closes Product.

The original same-run retry HTTP scenario passed2.626s against the actual mounted
application for Jira and RFC: reject P1; edit the real draft; retry preview and
its downstream nodes in the same run; reject stale or missing review version409
with no HTTP action and gate still waiting; approve P2 and verify exact P2 ADF or
storage payload and destination. A managed session token403 preserves this real
publication gate. Original legacy approval200 maps to the shared real human
HTTP control. All7 source cases and45 assertion sites, including helper outbound
assertions, map individually in testdata/publication-coverage.json.

Root Product binding borrows the exact service/repository, observed by the
nil-safe UsesProduct method. The full ordinary Workflow/HTTP race previously
passed39.344s/9.030s; the promoted publication and mounted controls have separate
focused receipts. Root Product managed turns, complete Workflow assertion/UI/boot
and resource gates remain separate pending obligations. Physical26-arm dispatch
does not certify the complete family or a real game engine.
