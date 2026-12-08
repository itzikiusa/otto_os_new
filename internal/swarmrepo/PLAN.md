# Swarm neutral repository expansion

Scope: the existing neutral repository and all 87 public async source methods
in frozen `crates/otto-state/src/swarm.rs` (2,962 lines), plus its 34 original
repository cases / 171 assertion candidates (1,683 lines). Counts describe
inventory, not completed assertions. Source DTOs/New*/Patch*/RunFilter/Spend are
shared here; API request/preset/recruiter/runtime/HTTP ownership stays with the
Swarm service owner. Existing Mission Control four-reader contracts remain.

Context-first PascalCase methods preserve source SQL predicates, ordering,
nullable results, error labels, lifetime-budget rollups/refunds, editor stamps,
transaction boundaries, compare-and-set and scheduled-occurrence reservations.
No generic CRUD facade, runtime callbacks, duplicate DAO or schema change.
Same actual selected state.Store is borrowed; writes use its writer gate and
transactions only where source owns an atomic multi-statement operation.

Source Value fields use json.RawMessage, optional Values *json.RawMessage,
tri-state patches **T (including **json.RawMessage to distinguish SQL NULL from
JSON null). Source i64/f64/bool and rich Chrono timestamps remain exact.
PromptScope is a typed enum with PromptTask/PromptProject/PromptSwarm. Optional
prompt provenance returns *PromptEdit{UserID,At}; tuple board clear returns
(taskCount,messageCount,error). Lists retain nonnil empty slices.

Tests first: full-interface and concrete phase cases stay off graph as .pending
or private overlays until coherent real methods exist. First publish the full
DTO surface, then actual swarm/agent/project mutations, task/editor/CAS and
readiness, runs/reservations/recovery/budgets/routing, board/goals/triggers.
Every published method executes real SQLite against existing migrations.
Original repository and added concurrency/rollback/privacy/source-wire cases
use owned private state only; no agents, CLIs, installed tools or user state.
Source testcase/individual assertion mapping stays explicit as implementation
and verification proceeds. Independent review remains separate.
