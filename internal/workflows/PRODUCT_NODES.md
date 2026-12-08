# Source Product workflow nodes

Pinned otto-server/src/workflow_engine/nodes/product.rs and nodes/mod.rs dispatch
three agent-backed nodes: product_analyze, product_rewrite, product_plan. The
fourth product_publish is a separate real publication executor; its actual preview → persisted human approval → live Jira/RFC private-peer gate is recorded in PUBLICATION_PLAN.md. Root binding and exact stale same-run HTTP replay remain pending.
No product_tests dispatch exists. Reuse actual Product.BuildAgentContext and
Product repository AddVersion with the existing owned Workflow NodeAgent turn;
full Product Runtime accepted jobs have different cancellation and are not used.

Source parameter story_id string wins even empty, otherwise input story_id.
BuildAgentContext errors fall back to compact input clipped6000 bytes, then prompt
context clips8000 bytes. Source skills grill/jira-story-writer/story-task-breakdown
resolve through the existing inline library. Keep exact instructions/extra text,
file preamble, iteration suffixes, cwd/provider/model/stall/owned session policy.
Analyze emits analysis; rewrite body_md; plan plan_md. Default persist=false;
only rewrite/plan with a story write actual suggested/plan version. Preserve the
source Internal error when a completed reply cannot be persisted. No fake agent
results, generic executor, new authority defaults or publication is introduced.

Private pure/persistence tests precede code. Actual managed PTY turn and mounted
Product authority remain root-gated and cannot be certified by those tests.

Private source prompt/real SQLite persistence gate passed1.908s; strengthened
original disk-full propagation and identity gate2.290s. Three managed PTY cases
are staged in product_node_native_test.go.pending, compiled with opt-in absent
(1.704s); actual execution remains coordinator-owned and pending. The private
provider has ResumeArgs, so its source cleanup status is Reconnectable and live
process count must be zero. No Product application mount is claimed.

The exact original same-run publication HTTP retry now passed 2.626s against the
actual mounted application, for Jira and RFC. P1 rejection, real draft edit,
supported same-run/downstream retry, changed detail version, stale/missing
approval409 with gate still waiting and no remote request, then P2 approval and
exact P2 ADF/storage/destination are verified. The same real publication gate
rejects a managed session token403 without changing waiting state. Product and
Workflow borrow the root's exact service/repository via UsesProduct; the root
mounted binding tests are separate retained evidence. Earlier pending statements
about this boundary are historical; publication-coverage.json is the current
7-case/45-assertion map. Whole Workflow parity is still not certified.
