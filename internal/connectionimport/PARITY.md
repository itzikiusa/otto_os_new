# Provided-content connection import parsers

The neutral package ports supplied-content parsing from the pinned source
`crates/otto-connections/src/conn_import.rs`: MySQL Workbench XML, DBeaver JSON,
DataGrip XML/local UUID joins, NoSQLBooster JSON, JDBC/engine/port helpers and
source deduplication. The pure parser entry points perform no file discovery,
credential read, network request or runtime creation.

All 25 original cases and 104 lexical assertion sites have authored property
correspondences in `source-assertions.json`; original public synthetic fixtures
are byte-preserved and hash-pinned. Source assertions inside loops are not runtime
assertion counts. The pure-parser checkpoint has 35 top-level tests including additional private
boundary regressions; five captured-home scanner cases were added separately. This ledger is not an independent certification.

The source quirks are preserved: DBeaver explicit-host fallback precedence,
DataGrip local user/SSL joins and empty-user presence, NoSQL raw URI preservation
and structured URI placeholders, numeric-versus-string port saturation, Mongo
first-host reconstruction, and literal JDBC parsing. Ordered JSON preserves
source materialized values and duplicate-key behavior. XML handles source local
attribute names, adjacent text/CDATA, a leading BOM and checked integer bounds;
DTD/external entities are rejected without resolving referenced paths.

Tests first observed undefined family APIs. Subsequent regressions reproduced
namespace-attribute and BOM differences before their corrections. Final author
run: `GOMAXPROCS=2 dev/go test -p 2 -race ./internal/connectionimport
./internal/backup/connectionexport -count=1`, exit 0, importer 1.255s and renderer
1.253s; `/tmp/otto-connectionimport-family-final.log`. The renderer uses the real
Workbench parser for its source round-trip assertions.

Go's XML tokenizer plus explicit structural checks is used; exact roxmltree
wording for every malformed XML diagnostic is unproven. The locator/HTTP increment below is separately recorded; no real vendor
configuration, user files or credentials were read.

Handoff recheck of the same focused race command also exited 0: importer1.253s,
renderer1.264s, `/tmp/otto-connectionimport-handoff-recheck.log`.

## Captured-home discovery and actual service integration

`NewScanner(home)` now implements source macOS locations, DBeaver workspace/project
merges, DataGrip global/local joins followed by the bounded project BFS (depth4,
50 files, source skip/hidden-directory behavior), and absent/present status/count
semantics. It does not select ambient HOME. Directory symlinks retain source
stat behavior; no arbitrary workspace-root restriction was added. Invalid UTF-8
config bytes follow source read_to_string failure. Filesystem enumeration retains
underlying order where source does; version/workspace glob directories are sorted.

`connectionshttp.ImportProvider` is implemented by the original saved-profile
handler. `ImportHTTP(home)` borrows its resolver, policy, validator, repository,
secret store and existing credential lock. Its three routes provide source tool
status, scan and best-effort create/update/skip, with actual native credential
normalization and normal service authorization. Update merges parameters and
preserves existing credentials, first command, fallback section, environment and
read-only defaults. Import does not accept a separate secret field.

The authored `host-source-assertions.json` separately maps two original HTTP cases
(12 lexical assertions, including one loop over three denied routes), plus three
original global policy assertions. It does not alter the frozen pure25/104 map.
Additional tests cover typed tuples/enums, duplicate known fields, nulls, Unicode
path extraction, same-lock blocking, stale persisted actor and method/HEAD behavior.

The new daemon helper validates the original handler's Store identity and refuses
validation-only profiles before constructing discovery. It owns HTTP admission,
cancellation/deadline/body-close callbacks and joins those callbacks before Close
returns; Store/profile service are borrowed. The coordinator owns application
mount and will reuse the existing mountFeatures closure: generic auth, scratch
rejection, cached auth context, original connection resolver/managed-write guard
and feature policy. The standalone API handler does not duplicate those host guards.

Tests first observed missing scanner, ImportProvider and helper APIs. Full leaf
race run `GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5
./internal/connectionimport ./internal/connectionshttp -count=1` exited0,
importer1.194s/connections7.097s, `/tmp/otto-import-leaves-full-green.log`.
Focused combined locator/HTTP/host race exited0, importer1.291s/HTTP2.781s/host2.930s,
`/tmp/otto-import-family-private-green.log`, including a blocking original Body.Close
callback proving request/Close joins. No actual user home, vendor configs,
Keychain, installed CLI or remote systems were inspected or executed.

Before mounting, the private application overlay reproduced all three routes
returning404 instead of401 and authenticated sources404 instead of200, exit1,
package1.160s; `/tmp/otto-import-mounted-red.log`. Its later scan/batch/export
assertions have not yet executed through the application in this checkpoint.

The coordinator subsequently mounted the helper through the original feature
mount closure (same profile/secret handler and source middleware order). The
unchanged private application overlay passed race2.275s/test0.29s,
`reports/local/connection-import-actual-mounted-attempt.log`; all three route
auth checks, private Workbench discovery/scan, source batch reconciliation,
retained credentials via the original export handler and scratch404 execute.
The unchanged test is now `internal/daemon/connection_import_mount_test.go`.
This is not user-profile migration, real credential copying or a browser UI gate.
