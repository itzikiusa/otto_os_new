# Backup/export implementation checkpoint

The source inventory is pinned in `SOURCE_INVENTORY.json`. This is a port of the
actual operations. Application construction and mounting were performed by the
coordinator; this document does not certify every source assertion.

## Implemented paths

`settings.go` reads the actual settings/state repositories, omits secret settings,
redacts nested values, exports active workspace/migration metadata, imports settings
in source order, and requires live provider/kubeconfig/skip-permission effects.
Restores are additive and explicitly confirmed. Audit details contain accepted or
rejected keys/counts, never imported credentials.

`connectionexport` renders all seven source formats. Its tests cover the eleven
original named cases, including credential omission/opt-in, native format limits,
TLS, topology, URI precedence, CSV quoting and opaque reference omission. The
Workbench test now uses the actual neutral `connectionimport.ParseMySQLWorkbench`
parser, preserving original warnings/count/name/TLS assertions as well as its
prior generated XML checks. The full neutral importer now retains all 25 original parser cases and 104
source assertion sites, including DBeaver, DataGrip, NoSQLBooster and JDBC. The profile adapter
in `connectionshttp/export.go` shares CRUD's credential mutex and re-reads the
persisted actor before accessing saved credentials.

`archive` performs real SQL schema introspection, dynamic SQLite value decoding,
primary-key ordering, table/column exclusions, structural redaction, inert runtime
restoration, existing-user identity remapping, MCP preset/default merging,
constraint validation, preview target binding and additive transactional restore.
Staged files are fsynced before the writer lock; publication is exclusive, and
failure rollback removes only a matching owned file. Actual borrowed Vault scanning
rebuilds the restored note index after commit. Preview rolls back its SQL work.

`archivefs` uses descriptor-relative parent traversal without following symlinks.
It preserves unrelated files, rejects unsafe assets, bounds per-file/archive size,
walks the source managed roots/registered vaults, excludes Git snapshot output,
and includes only referenced valid Design blobs on a best-effort budget.
Registered external roots are supported; no workspace-folder restriction was
added. Config YAML has structured credential scrubbing, but exhaustive
serde_yaml parse/serialization equivalence has not been independently proven.

`git` is a separately owned typed transport and repository/snapshot implementation;
see its `PARITY.md` and per-assertion map. Source commits use normal-index `add -A`
then `commit --only` with a sorted NUL pathspec; they do not use a temporary index.

`backuphttp` exposes the sixteen source bindings, with actual settings/admin
policy, root authority, human-only operations, fresh persisted root rechecks,
shared Serde extraction, route-local 257 MiB archive body limits, HEAD responses,
no-store connection exports and owned request shutdown. It requires the same
Store/Archive/Git identities and the existing connection profile adapter. The
shared decoder's global 2 MiB default remains unchanged.

## Evidence and open checks

Private scoped race evidence observed by the author:

- Latest full private family: `GOMAXPROCS=2 dev/go test -p 2 -race -tags
  sqlite_fts5 ./internal/backup/... ./internal/backuphttp
  ./internal/connectionshttp ./internal/httpjson ./internal/connectionimport
  -count=1`, exit 0. Package times: settings1.680s, archive5.783s,
  archivefs1.312s, render1.261s, Git(non-opt-in)1.225s, HTTP3.345s,
  connections6.273s, shared extractor1.274s and importer1.238s. Root-only actual
  Git tests remain opt-in and were not executed by this worker.

- `./internal/backup/archive ./internal/backuphttp`: 5.125s / 2.786s, exit 0,
  `/tmp/otto-backup-source-edges-green.log`. This includes empty-ID mapping/default
  regressions and dynamic SQLite type/invalid UTF-8 checks.
- Original export-secrets and full MCP default/session narrowing cases, added
  afterward as tests only: selected archive race 2.052s, exit 0.
- Original selected-workspace/explicit-password HTTP cases and Design reference
  discovery: selected race HTTP1.739s / archive1.283s, exit 0. The omitted password
  option is tested against an actual saved profile with a private stored password.
- Actual Workbench parser and renderer round-trip: race 1.155s / 1.270s, exit 0.
- Earlier renderers: 1.251s; descriptor file tests: 1.280s; settings/profile adapter
  family: 1.469s / 5.625s; shared HTTP limit extractor: 1.282s. These earlier runs
  are historical scoped evidence, not a fresh full-family gate.

The coordinator executed ten opt-in actual private Git vectors, including a real
registered Vault/archive restore bridge, with no selected skips: 9.159s, exit 0,
`reports/local/backup-actual-private-git-source-vectors.log`. Workers did not run
Git, Keychain, user-profile operations or remote systems.

Independent review reproduced an HTTP Git audit issue: the initial audit used the
input path after releasing the lock. The correction retains the canonical operated
repository and executes the authenticated audit callback under that lock. Private
tests verify owned callback context, successful-only auditing and Close joining;
the coordinator's unchanged actual alias/subdirectory HTTP regression then passed
2.761s, `reports/local/backup-independent-actual-git-audit-corrected.log`.
The coordinator mounted the actual helper after Vault with the same existing
profile handler, registry and grant-cache invalidator. The unchanged mounted
regression passed race2.188s (`reports/local/backup-actual-mounted-green-attempt.log`):
all sixteen unauthenticated bindings, persisted settings, HEAD, actual archive
preview/confirmed restore and same-handler credential export. Its tests are now
`internal/daemon/backup_mount_test.go`. No live migration, complete assertion
certification or whole-feature performance/quality result is claimed.

The original seven-case Settings UI binding now uses the real root/fresh-root
handler and operation dispatch. The focused seven original UI files plus scanner
tests historically reported 45 cases, 44 pass and one Site consumer failure
(341.772ms). After another owner implemented the actual Site exporter and binding,
the coordinator/owner recorded 45/45 with no skips (437.0145ms),
`reports/local/ui-go-bindings-site-closure.log`. Unit-only TypeScript checking exits 0. All 41 original identities and
232 original static assertion mappings remain; current sites are 242. This does
not certify the whole UI or application integration.
