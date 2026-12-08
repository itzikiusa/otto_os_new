# Actual workflow channel trigger

NewChannelTrigger(parent, actualHandler) borrows exactly the Handler's Store,
TriggersStore, Service, Workspaces and Git location policy. It implements the
existing channels.ChannelWorkflowTrigger. Close cancels and joins callbacks and
must precede closing those borrowed owners. Accepted runs transfer to Service;
closing a trigger alone never fabricates completion or cancels accepted runs.

Source chat.rs696–1159 governs all three start paths, workspace-only lookup,
thread binding preference/dedup, nil creator/origin metadata, help/status/skip/
abort replies. A channel user is never an Otto principal. The start path calls
the existing location policy with allowRootHuman=false, preserving registered
repos in any workspace, linked worktrees and the workflow workspace root. No new
path policy, permissive root principal, sender, parser or generic executor exists.

Tests first observed only missing ChannelTrigger APIs. Focused actual SQLite
checks passed1.225s, expanded private race3.498s. The binding fixture initially
used an unsupported seconds field; the source delay uses ms, corrected to10000
without changing production. The actual two-workspace/thread/control/approval
and blocked-SQL Close tests are in channel_trigger_test.go. The immutable source
manifest and per-case reconciliation remain separate: see the retained ledger.

The actual receiving bridge/app pointer, captured-ID skip regression, linked
worktree native path tests, common progress/result delivery and automatic copied
state startup/recovery are still pending. This constructor starts no consumer or
provider and reads no user profile.

An additional actual RED0.649s showed an already canceled help invocation still
returning an acknowledgment. Admission now rejects canceled caller contexts
before SQL; the complete focused trigger race passed3.191s with this regression.
