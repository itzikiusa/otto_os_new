# Provider subscription accounts

Source: fixed reference `1f2ef5417569cd885d4768c34f10deca770c4b6d`,
`crates/otto-server/src/routes/provider_accounts.rs`, `policy.rs`,
`feature_guard.rs`, `otto-state/src/provider_accounts.rs`, and
`otto-sessions/src/accounts.rs`. This preserves these source operations; it is
not a generic provider credential API or an account deletion API.

| Template (under `/api/v1`) | Methods | Actual operation |
|---|---|---|
| `/auth/provider-accounts` | GET, HEAD | Effective owner's sorted metadata list |
| `/auth/provider-accounts` | POST | Insert owner metadata, then prepare native home |
| `/auth/provider-accounts/{id}/login` | POST | Editor workspace gate, real connection PTY sign-in |
| `/auth/provider-accounts/{id}/status` | GET, HEAD | Owner lookup, real native status process |

The existing strict account schemas are used with shared Axum/Serde extraction:
case-sensitive known fields, duplicate rejection, positional structs, unknown
fields, media type and 2 MiB source body limit. Paths decode once after global
authorization. HEAD performs the same handler operation and suppresses its body.
Method mismatch is rejected before auth, matching Axum MethodRouter's
`route_layer` (it does not wrap the method-not-allowed fallback).

The source policy exempts this family from feature grants. It still applies
restricted MCP denial, actual managed-session read-only admission, and scoped
share/OTP denial before extraction. It does not add a person-only credential
rule. Create/login refuse real/effective identity mismatch after JSON extraction;
list/status remain effective-owner scoped. Login checks account ownership before
workspace Editor membership and workspace lookup.

`provideraccountservice` uses the actual AccountsRepo, RoleChecker, WorkspacesRepo,
and Manager. Its provider program accessor delegates the manager's existing live
registry. Login is a Connection/shell session with exact source title, cwd,
`source: provider-login` and `login_account_id` metadata. The account command uses
existing subscription routing-conflict checks and argv-based environment cleanup;
Codex retains its ChatGPT/keyring policy. Source-native credentials are neither
returned nor read by these account handlers. There is no SecretStore substitute.

Status retains existing owner/account single flight, 15-second TTL, 10-second
process timeout, login invalidation, exit-success handling and Claude's strict
`loggedIn` boolean. Provider output and spawn errors are not exposed. The real
runner inherits the process environment, applies captured owned HOME and ordered
source command overrides, and owns/reaps its direct process on cancellation.
Descriptor copying is joined with a one-second WaitDelay; this is not a claim
that arbitrary provider-created background grandchildren are owned by Otto.

Lifecycle strengthening: the existing status Runtime now tracks late workers
and exposes `Close(ctx)`. The daemon adapter first fences/cancels/joins accepted
HTTP requests, original body-close callbacks and response-controller interruption,
then joins status workers before borrowed manager/store teardown. A join deadline
returns an error and can be retried. Login PTYs belong to the actual Manager and
are intentionally not killed when this HTTP adapter closes. Construction starts
no provider process and reads no provider credentials or transcript files.

Private test entrypoints are in `internal/daemon/provider_accounts_test.go` and
`provider_accounts_mount_test.go`. Actual private status/sign-in/cancel processes
require explicit root-owned `OTTO_PROVIDER_ACCOUNTS_TEST_PROCESS=1`; they execute
only temporary scripts and owned PTYs, never an installed provider CLI or a real
account home. The nonprocess policy/body tests and pure runtime worker test run
separately. Root owns app wiring and the full opt-in process/mount gate. A skipped
opt-in fixture is an outstanding acceptance obligation, not process parity proof.
