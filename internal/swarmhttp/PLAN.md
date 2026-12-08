# Swarm HTTP source composition

Pinned source: otto-swarm/http.rs and runtime/engine.rs, server feature_guard.rs,
policy.rs and routes/swarm_{ingest,webhook}.rs at1f2ef5417569cd885d4768c34f10deca770c4b6d.
The physical handler now implements all 57 explicit source bindings; this file
records the composition contract. Package tests do not prove daemon mounting.

Protected Handler must borrow the actual runtime Bindings snapshot (selected
Store/Repo/Service/Manager/Bus/Secrets/ProductRepo and captured paths), actual
same-store Auth/Git, and Product.Service using that exact ProductRepo. Resolve
and the original matched-route credential guard are mandatory. No constructor
starts a coordinator, scheduler, turn or receiver. Source ordering: resolved
credential, restricted MCP, original central managed-write guard, share/OTP,
Swarm global feature (GET View; implicit HEAD Edit), path/JSON/query extraction,
then handler workspace role and any creator/Admin identity gate. Presets are a
feature exemption, not anonymous access or a scoped-token exemption.

Every base CRUD/runtime literal route must be mapped; DELETE swarm/project uses
real runtime halt operations, never direct DAO CRUD. Use the existing full DTO
schemas, preserving source Option/null and positional/default behavior. Request
Float64 reconstruction is separate from fresh Value and trusted materialized
Value boundaries. Global/row guards must not add human-only restrictions.

Public routes stay outside bearer middleware. Reuse the concrete shared
channelshttp.WebhookKeyGuard. The Swarm webhook JSON extractor precedes its key
gate; goal verification commands are refused and a repository reference must
match a real registered workspace repo. The actual Host.Launch owns planner and
activation work. A202 acknowledges admission, not completed agent execution.

All four ingest routes (board/product/mockup/discovery-report) use actual Manager
per-session token verification and verified session metadata scope. JSON
extraction precedes their source silent204 gate. Product draft/tree/version,
discovery and attachment writes use the existing actual Product service/repo.
Mockup uses the shared Product DesignFormat and filename helper, real Scene3D
validator and source confined attachment joins under captured DataDir. It does
not write Design Hall rows or require an extra Design Store. Public source
errors/statuses and best-effort continuation must remain exact.

The HTTP leaf borrows lifetime. Root's eventual daemon adapter must fence
accepted handlers, cancel and unblock/join original body/deadline callbacks,
then drain Host workers before borrowed Product/Manager/Turns/Secrets/Store.
Unimplemented routes must not be mounted as placeholder successes. No existing
source assertions or E2E selection may be dropped to obtain a passing lane.
