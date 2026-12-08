# Shared session input authority

Pinned source `1f2ef5417569cd885d4768c34f10deca770c4b6d`,
`crates/otto-server/src/modules/session_input.rs`: `input_user`,
`InputAuthority::{load,owner_or_admin}`, `delay_session_input`.

`CheckUser` reloads the actual SQLite user, disabled flag and workspace role;
requires Editor/Admin; requires session owner/root/workspace Admin; delegates
resource-bound operations to the actual shared resourceaccess checker. Owning
an old session does not bypass current workspace authority.

`DelayInput` waits, reauthenticates the actual bearer, checks effective actor,
MCP-only/scope, loads the real manager row, calls CheckUser and sends
`text + "\n"` through actual `Manager.HumanInput`. It does not spawn or own the
session. The function blocks and starts no detached task: its host owns task
admission, cancellation and joining before borrowed manager/Store close. This
makes the source detached helper's host lifetime explicit in Go. Review uses
the source 1,500 ms delay. Existing DB/connection private source equivalents
remain unchanged pending separate consumer forwarding/regression.

Private SQLite/source policy tests and Review canceled-delay/invalid-bearer/
wrong-actor tests pass. This does not certify actual PTY delivery or live users.
