# Resource-bound session authorization

Ports `otto-server/src/resource_sessions.rs` and its required authorization-only
helpers from `otto-k8s/src/access.rs` and `otto-aws/src/access.rs`. No cloud CLI,
network connection, or provider execution occurs here.

`Binding` and `ResourceBound` share the source precedence: present Kubernetes
metadata, present AWS metadata, connection ID, DB Assistant metadata. Malformed
higher-priority metadata prevents fallback. `Check` rejects invalid resource
bindings, reloads bound users, rejects disabled users before any root shortcut,
checks page View (legacy Edit), and then checks the actual current policy.
DB Assistant additionally requires Agents Edit; workspace-bound connections
require membership and preserve the source hidden-resource NotFound error.
Cloud authorization uses the real access repositories: discover before action,
namespace normalization/validation for Kubernetes exec, and every source k9s
operation at unrestricted cluster scope regardless of metadata namespace.

`CheckMany` preserves order/duplicates, reloads the user once, and memoizes only
within the call by kind, ID, optional child (including absent versus empty), and
operation. Unbound sessions remain visible even if the caller cannot be reloaded;
the independent session route/token/ownership checks must still be applied.

Observed tests-first undefined API RED; initial race GREEN 2.068s. A subsequent
source-backed k9s malformed-namespace regression failed with Invalid, then passed
after restoring source unrestricted checks. Latest full focused race command:
`GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/resourceaccess`
passed in 2.349s. Tests use isolated temporary SQLite stores and real access,
identity, and connection repositories. No external providers or real profiles.

The final combined focused race with the actual terminal transport passed this
package in 2.319s (websocket 8.793s), using the same bounded dev/go command.
