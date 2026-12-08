# Source RunWithOtto publication/provisioning slice

Pinned source `1f2ef5417569cd885d4768c34f10deca770c4b6d`:
`otto-core/src/run.rs`, `otto-state/src/runs.rs`,
`otto-server/src/run_service.rs:439-622`, `run_workspace.rs`, and
`tests/unit/run_pr_proof.rs` (all four original cases/assertions).

The concrete service borrows the actual state, Proof service and SecretReader.
It uses shipped LocalGit and provider clients, never callbacks that synthesize
proof, push or publication success. New Run DTOs/repository read/write the existing
`otto_runs`/`otto_run_events` schema. No migrations or dependency changes.

Live PR admission must repair historical pack repo linkage, recompute actual
policy and require exact task/run/workspace identity, approval, proven/waived
evidence, draft and repo. It then checks actual clean HEAD/branch against captured
diff metadata; untracked source launcher/env/DS_Store exceptions remain exact.
Draft branch substitution fails. PushRevision publishes the proved object before
bound-provider creation, then stores the actual PR URL and best-effort note.
One claim per run prevents concurrent duplicate publication.

Provision rereads the durable run, preserves its original base, persists
base/branch/path before worktree creation, and refuses legacy existing work with
no recorded base. The guarded actual add remains owned after caller cancellation;
AwaitProvisioning and Close join it before dependent cleanup.

Tests are staged/overlaid for observed RED until symbols are physical, keeping
other daemon gates compilable. Private SQLite tests run here; actual Git/CLI
fixtures are opt-in and coordinator-only. A private bare push URL plus the real
shipped GitLab HTTP client/owned peer can establish publication without remote
user data. The full Run engine, source resolvers, agent/PTY stages and HTTP remain
explicit gaps; none is replaced by a successful placeholder.
