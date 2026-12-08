# Self Improve node next actual host

Source: `crates/otto-server/src/workflow_engine/nodes/self_improve.rs`.
It creates a real Manual improvement run, then calls the same engine's
`execute_run_with_autonomy_providers` with forced `Autonomy::Propose`. Node input
cannot choose Auto/Tiered. Source providers array wins when it is an array,
including an empty array; otherwise the single provider string is used. Nonstring
and blank entries are omitted, but retained strings keep original whitespace at
this boundary. An empty override delegates fallback to the engine's configured
provider set. There is no comma-splitting convention for this node.

The actual shared Go Improve Engine now exposes CreateRun, GetRun,
ListEditsByRun and ExecuteRunWithAutonomyProviders, plus immutable UsesStore and
UsesEvents. Workflow must borrow that engine/Feedback/Orchestrator authority,
never construct another producer or generic executor. The concrete driver now borrows this engine through ServiceOptions.Improve,
checking actual Store/Events identity. Nil authority remains explicitly unsupported.

Source create errors are Internal `self_improve: create run: …`; execution errors
are Upstream `self_improve: …`. After execution, read failures fall back to empty
summary/edits. Output offers only id/target/target_ref/kind/risk/rationale, run_id,
summary and offered count. Source log rationale clips160 UTF-8 bytes via shared
textutil.ClipBytes. Offers remain pending: the workflow node never applies them.
Chat progress uses actual shared channel delivery (pending common progress pump),
with up to8 offers/rationale140 and summary280 byte clips.

Tests-first scope: exact provider selection/projected output; nil/foreign/closed
actual engine rejection; private migrated SQLite and actual no-evidence engine
path (real skipped run, no provider invoked). Coordinator-only genuine private
provider executable then exercises real ProposalProducer/engine/persisted offers,
forced Propose despite auto graph fields, unchanged owned skill/memory files and
cancel/join. No installed provider, user profile or external network. Application
mount must pass the same actual Improve owner and close workflow calls first.

Focused tests observed undefined providers/reply/Improve APIs before implementation;
then the promoted private race passed2.425s. Actual migrated SQLite and actual
Engine/RealProposalProducer record the source no-session skipped run without
starting a provider; closed and foreign authority are rejected. Provider-generated
pending offers, cancellation under an active provider, application borrowing, and
common chat progress remain pending. These checks do not certify the full engine.

Coordinator actual private-provider gate passed3.322s in
`reports/local/workflow-improve-actual-provider-approval.log`. A genuine separate
provider process emits a proposal through the source shared headless helper;
actual Engine/DAO record one pending offer and no applied edits despite auto
workspace and node settings. The original private skill remains byte-identical.
The retained ledger records the unchanged overlay fixture hash before promotion.
Application borrowing and active-provider cancellation remain separate pending
obligations.
