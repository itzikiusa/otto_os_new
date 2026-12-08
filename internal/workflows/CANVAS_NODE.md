# Source workflow Canvas node

This ports `otto-server/src/workflow_engine/nodes/canvas.rs`, not the whole Canvas
feature. The source node does not call Canvas scene CRUD: it asks the actual
managed agent for a diagram, parses its reply and writes a workflow artifact.

The node borrows the same real AgentHost/default-provider snapshot/captured cwd
as other agent-backed nodes. Its managed turn has no handoff file. Provider,
model and workflow metadata use the existing shared turn builder and owned
runner; cancellation and session teardown use those actual services. No fake
agent reply, print-mode replacement or diagram-generator fallback is installed.

Mode and prompt preserve source string/default precedence. Compact input keeps
unsigned values and source 4000-byte truncation. Fence extraction prefers the
requested language, then the first bare fence, and accepts an empty block.
The existing agentrun fence helper has different exact-language/nonempty rules,
so this small source helper preserves the node's fallback quirk explicitly.

Artifacts are real files under `workflow-canvas/<run>/<node>.<extension>` in the
owned data directory. Excalidraw uses `json`, D2 uses `d2`, all other modes use
`mmd`. Source-safe node components retain their names; traversal/dot-prefixed IDs
fall back to the existing workflow slug. Source does not validate the generated
payload as JSON/diagram syntax. Write failure is reported truthfully as
`written:false` in the output, with the actual diagram/path/mode/session ID.
No Canvas scene creation or successful file write is fabricated.

The source's seven extension/path assertions are mapped in
`testdata/canvas-node-coverage.json`. Missing helper APIs failed before
implementation; focused private race passed (workflows 1.737s, downstream
workflowhttp compilation 1.559s with no selected HTTP behavior tests). Extra
checks cover fence priority/empty/fallback, actual artifact bytes, failed writes,
unsigned prompt data, source turn options and unavailable-host refusal.
The opt-in private PTY artifact fixture passed in the coordinator run;
full source assertion parity, app/UI/native/resource certification remain pending.

Coordinator actual managed artifact fixture passed in 3.249s; evidence:
`reports/local/workflow-canvas-actual-managed-artifact.log`. This verifies the
private managed transcript, actual diagram file and owned-session teardown.
