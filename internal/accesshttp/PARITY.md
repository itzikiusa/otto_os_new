# Resource Access HTTP adapter

This package ports `otto-server/src/routes/resource_access.rs` and
`access_groups.rs` over the existing actual Go access evaluator, revisioned
repositories, feature grants, workspace roles and resource repositories.
It never opens a connection, runs a provider or owns borrowed SQLite state.
The UI caller is `ui/src/lib/api/access.ts`; in particular its connection
capabilities request with `?child=DB` now has a concrete handler.

`New(Options)` requires Store, Resolve and Guard. Resolve must authenticate the
actual credential. Guard receives the source template **without `/api/v1`** and
must enforce the host's credential-class and managed-session policy. The leaf
enforces MCP restriction first, stamps request credential authority, calls Guard,
then enforces share/OTP restrictions, feature grants and typed extraction.
Group/role paths require Users:Admin before extraction; their handlers also
require RootAuthority and, for writes, a human credential after extraction.
The host guard must classify writes to groups/roles and the exact resource
policy template as Admin; preview and capabilities/batch are separate routes.
Resource evaluation retains the actual effective user's IsRoot value.

Grants may supply the host's actual shared repository/cache; otherwise the
actual Store-backed repository is used. DB is the source optional native-policy
validator, with `ValidateAccessPolicy(ctx,policy,actorID)`. Production daemon
composition supplies its real DB service. RetireMCP is the actual host launcher
retirement hook. If unavailable, enforcement preview reports an explicit issue
and activation cannot succeed. No successful retirement fallback exists.
The apply=true callback runs while the leaf holds the global activation writer;
the host must not try to acquire that same writer recursively. Preview invokes
apply=false without a mutation lease, as source does.

The synchronous handler implements Handles and ServeHTTP. Its host owns
admission, cancellation, interruption/join of accepted body reads and eventual
Store close. The leaf starts no tasks and closes no borrowed dependency.

| Path after `/api/v1` | Explicit methods | Source behavior |
|---|---|---|
| `/access/groups` | GET, POST | Root list; human-root create, 200 |
| `/access/groups/{id}` | PUT, DELETE | Human-root update 200 / delete 204 |
| `/access/groups/{id}/members` | GET | Root member IDs, 200 |
| `/access/groups/{id}/members/{uid}` | PUT, DELETE | Human-root membership update, 204 |
| `/access/roles` | GET, POST | Root list; human-root typed create, 200 |
| `/access/roles/{id}` | PUT, DELETE | Human-root update 200 / delete 204 |
| `/access/{kind}/{id}` | GET, PUT | Actual management authority; typed preview-protected CAS save |
| `/access/{kind}/{id}/subjects` | GET | Management-only enabled public users, groups and roles |
| `/access/{kind}/{id}/capabilities` | GET | Self decisions; user_id ignored; matched rule IDs redacted |
| `/access/{kind}/{id}/capabilities/batch` | POST | Ordered self decisions including duplicates; redacted IDs |
| `/access/{kind}/{id}/effective` | GET | Management-only target-user decisions with administrative IDs |
| `/access/{kind}/{id}/preview` | POST | Typed proposed policy, current revision/delegation, impact and token |

There are 12 templates, 18 explicit methods and seven implicit HEAD methods.
HEAD suppresses all response bodies including authentication/guard/extraction
errors; unsupported methods receive 405/Allow. Paths decode their escaped
segments once and reject invalid UTF-8. Source form query decoding preserves
malformed percent escapes and Rust's lossy UTF-8 groups, ignores unknown keys
and rejects the first encountered duplicate recognized field. JSON extraction
uses shared source-compatible typed schemas with the normal Axum 2 MiB limit.
Core errors retain the shared problem envelope; extraction errors are text.

Actual resource existence/workspace resolution precedes page authorization.
Disabled users fail before root bypass. Missing workspace Viewer access is
hidden as resource 404. Role ordering uses the actual capability rank, not the
lexical order of Go role strings. Connection db_/change_ operations use Database;
other connection operations use Connections. AWS per-service View and Aws View,
Kubernetes and MCP feature checks retain the source ceilings. Legacy per-op
View/Edit/Admin requirements supplement pure EvaluatePolicy decisions.

Single capabilities loads stored policy and independently evaluates live parent
discovery before child decisions. Batch checks 1000 children / 4096 **bytes**
per child before resource lookup, loads live policy/groups once, evaluates
parent discovery and preserves child order/duplicates. Root capabilities still
resolve actual resources and evaluate policy; there is no fabricated root map.

Management is private: nonroot legacy management is forbidden, enforced
management requires parent discover and manage_access. Delegation compares
complete changed rules against the persisted old ceiling; it cannot grant to
self/groups, manufacture delegation, remove a deny, widen child scope or swap
execution credentials. PUT checks policy kind/id/revision before semantic
validation and uses the actual repository CAS/audit actor (real/effective IDs).
Credential connection IDs are resolved even for already-enforced policies.

Preview uses all users including disabled users, full administrative decision
maps and the sorted union of old/new child scopes. SHA-256 covers the source
JSON tuple `(old,new,changes)`; issues are excluded. Ordered change/child structs,
lexically ordered operation maps and the source Unicode renderer preserve the
full-server preserve_order serialization behavior. Mode changes require the
current preview token and no issues. AWS/K8s actual child validators apply;
root enforced connection proposals invoke the actual configured DB validator.
MCP PUT holds the process-wide activation writer through retirement and commit;
failed retirement leaves the old mode/revision intact and releases the gate.

## Original source assertion mapping

| Original test | Go assertion |
|---|---|
| delegated_admin_cannot_grant_schema_changes_beyond_ceiling | TestSourceDelegationSixCases/schema_ceiling |
| delegated_admin_cannot_grant_self_through_group_membership | TestSourceDelegationSixCases/self_group |
| delegated_admin_can_grant_query_to_other_user | TestSourceDelegationSixCases/other_query |
| delegated_admin_cannot_remove_an_existing_restriction | TestSourceDelegationSixCases/deny_removal |
| child_scoped_delegation_cannot_grant_all_databases | TestSourceDelegationSixCases/child_scoped |
| delegated_admin_cannot_disable_enforcement | TestSourceDelegationSixCases/disable_enforcement |
| resource_management_is_private_and_effective_access_is_scoped | TestPolicyManagementPreviewCASAndEffectivePrivacy; TestCapabilitiesBatchPreservesScopeOrderAndRedactsRuleIDs; TestRootGroupsRolesAndMembers; TestCapabilitiesRootStillResolvesResourceAndDisabledIdentity |
| activation_requires_current_preview_and_stale_saves_conflict | TestPolicyManagementPreviewCASAndEffectivePrivacy |
| failed_direct_launcher_retirement_does_not_activate_policy | TestSourceFailedMCPRetirementPreservesPolicyAndReleasesActivationGate |
| capabilities_batch_preserves_child_denials_and_bounds | TestCapabilitiesBatchPreservesScopeOrderAndRedactsRuleIDs; TestSourceCapabilitiesBatchThousandBoundaryMatchesSingle; TestDisabledRootCannotUseCapabilitiesAsBypass |

Tests use private SQLite, actual users/PAT authentication and actual resource
repositories. Provider launch/remote credentials are never used. Native DB and
MCP callback tests verify invocation/failure ordering, not external connectivity
or unavailable daemon MCP retirement. Additional regressions cover feature
ceilings, ignored self user_id, UTF-8 byte bounds before lookup, role ranks,
HEAD early errors, credential/share precedence, typed extraction before handler
management/root checks, source form lossiness/duplicate order and DB validation
failure leaving persisted policy unchanged.

Missing APIs were observed RED before implementation. Subsequent actual REDs
retained and repaired workspace Editor/Admin/root 404s, early HEAD error bodies,
managed-guard/share precedence and strict Go query decoding. Full package race:

```
GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/accesshttp -count=1
```

PASS 5.065s, `/tmp/otto-accesshttp-full-contracts-first.log`. Independent selected
reviewer race PASS 4.118s after formatting, covering the repaired cases and
capability/privacy/preview/validator checks. Final complete race PASS 4.847s,
`/tmp/otto-accesshttp-final-race.log`, also retaining exact source-reader
Database:View with enforced db_query allowance, enforced management privacy,
missing root management lookup and full unchanged policy after failed MCP
retirement. Host notification middleware and
daemon wiring are separate ownership: source emits ResourceAccessChanged after
successful policy/group/role writes, excluding preview; that host integration
must not be inferred from leaf tests. Actual daemon MCP retirement remains an
explicit composition boundary.

Source SHA-256:

| Read-only source | SHA-256 |
|---|---|
| routes/resource_access.rs | b38ab7dc22f4846815d4aec2f1d9b3b7ace165e4e6c6033e14a26bcc642790eb |
| routes/access_groups.rs | 599b1c497abe5ceeddb8cd0f505e0ecd795469486bb25695cc5fec71873f05cc |
| routes/resource_access_tests.rs | 5b8522a6be9e2a5ebfb61c4b42e58c746a7553f4ffb585132a3db3ac4c377b6f |
| ui/src/lib/api/access.ts | 6ea7f2cbcad1d94386f3fbcb28260bb5ef633f457aaff474ac2fbe022e774fd5 |
