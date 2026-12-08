# Coordinator-owned backup composition

Construct only after the existing validation-only profile activation barrier.
Use the application's existing Store, data directory, package version, actual
Vault engine and existing connection handler; do not open another profile or
create a second credential lock.

The concrete composition is now `internal/daemon/backup.go`:

```
composeBackup(parent, store, tokens, policy, providers, vaultEngine, profiles,
  backupHostOptions{Home, Version, Environment, GitBinary, InvalidateGrants})
```

It requires every actual borrowed dependency, captured HOME/version and real
grants invalidation. The coordinator mounted this helper after Vault with the
same existing profile handler. The helper's five private tests passed race2.829s after the missing
API RED. They verify live provider/disabled-provider/skip/kubeconfig updates,
original profile/Vault identities, real auth/root/extraction/HEAD behavior,
stalled-body shutdown and borrowed owners, required inputs and validation marker.

Mounted application regressions were initially offgraph for coordinator composition.
The unchanged tests are now `internal/daemon/backup_mount_test.go` after the
coordinator actual mounted race gate passed2.188s,
`reports/local/backup-actual-mounted-green-attempt.log`. Historical overlay:
`/tmp/otto-backup-mount-overlay.json`.
The actual pre-mount run exited 1 in package1.108s, with all sixteen routes
returning404 instead of authentication401 plus the real settings/archive paths
returning404 instead of200 (`/tmp/otto-backup-mount-red.log`). No Git command was
executed. The tests require explicit private FileStore and the existing handler.

1. `backup.New(backup.Options{Store, DataDir, Version, Effects})` binds live
   provider reload, disabled-provider registry, kubeconfig execution plugin
   allowlist and session skip-permission/provider config updates. No dummy Effects
   are permitted in production. `Service.State()` must be the application Store.
2. `archive.New(archive.Options{Lifecycle, Store, DataDir, Version, Vault})` borrows
   the actual same-profile Vault scanner. It does not own the scanner or Store.
3. `backupgit.New(archiveEngine, gitservice.Options{Lifecycle, captured Home,
   captured Environment, existing Git binary policy})` owns its accepted Git jobs
   and per-repository locks. It must use the existing hardened Git execution seam.
4. `backuphttp.New(backuphttp.Options{Lifecycle, Store, Service, Archive, Git,
   Profiles: actualConnectionsHandler.(connectionshttp.ProfileExporter), Resolve:
   existing authentication resolver, Policy: backuphttp.NewPolicy(Store),
   InvalidateGrants: actual grants-cache invalidation})` validates exact Store and
   Host identity. The HTTP policy owns source credential classification, agent
   read-only/share/MCP gates and Settings Admin; handlers own JSON-before-root
   extraction and operation-specific human/fresh-root checks.

Dispatch only `backuphttp.HandlesHTTP(path)` to this handler after host-level
admission and existing authentication setup. Its sixteen bindings are the seven
settings/state/archive routes, seven Git POST operations, and connection export
formats GET/export POST; unrelated methods/routes must retain their source
405/404 behavior. HEAD executes source GET behavior with an empty response body.

Shutdown: stop HTTP admission, cancel/join the handler's accepted requests and
body-close callbacks, close/join Git transport, close/join archive engine, then
close the borrowed Vault and Store in their existing owning components. Accepted
restore/Git mutations retain source ownership after caller cancellation; do not
close Store while those owned jobs are still running. Backup services never close
the manager, Vault, connection handler or Store.

Fixture constructors must bind private Store/data/Home/environment, a real private
Vault with watching disabled, existing private FileStore/profile adapter, and an
explicit nonexistent Git binary/empty PATH unless the coordinator opts into its
private actual-Git gate. No default fixture may discover installed Git credentials,
Keychain, user repositories or the original data profile.

Before mounting, retain the resolved canonical Git audit identity/order correction,
fresh scoped private race evidence and unchanged independent overlay. Root
mount tests must first observe the current 404, then exercise actual settings,
archive/export and source guard behavior. This plan does not authorize automatic
backup, restore, Git sync, credential migration or any remote operation.

## Read-only composition checkpoint

The author inspected the coordinator mount: application retains the original
ProfileExporter from mountFeatures, passes the actual Registry/Vault and grants
cache invalidator, and closes HTTP/Git/Archive before borrowed Vault and Store.
Server retention and direct construction clone BackupAdapters environment slices;
validation-only refusal precedes constructors. No concrete lifetime defect was
found in that bounded inspection. This is not independent review of the helper
written by the same author. Private desktop-probe/external engine-integration
constructors also need explicit nonexistent Git/empty-PATH adapters before any
backup route can be exercised; lazy construction alone does not execute Git.
