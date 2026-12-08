# Backup/export implementation plan

Source routes are `backup.rs`, `backup_git.rs`, `connection_export.rs`; their
required implementations are `state_archive{,/schema,/files}.rs`,
`backup_git/files.rs`, and `otto-connections/conn_export.rs`. The pinned inventory
and original named cases are in SOURCE_INVENTORY.json. This is an implementation
plan, not a completion declaration. Application dispatch remains coordinator-owned.

1. Implement ordinary non-secret settings/state backup service with actual
   SettingsRepo/Store, structured redaction, active-workspace manifest, actual
   migration level and audit. Import/restore writes each accepted setting in source
   order and applies real provider/disabled-provider/kubeconfig/skip-permission
   updates through required host bindings. No default no-op mutation hook.
2. Port connection export's seven actual formats and source sanitization/URI/CSV/
   XML semantics under `backup/connectionexport`. Credential-bearing profiles
   remain response-only. Wire a narrow existing-connection-service export method
   using the same credential mutex as CRUD and fresh persisted root/disabled
   checks. Do not independently race a profile read with credential rotation.
3. Port full archive/schema/file engine under `backup/archive`: read transaction,
   schema introspection/primary-key ordering, portable exclusions and structural
   secret scrubbing, inert restored runtime/security rows, user identity remap,
   built-in MCP profile merge, deferred FKs, exact preview binding to affected
   target rows/files, additive transactional restore and rollback. Export files
   from source-defined managed roots plus explicitly registered vaults; external
   repositories remain references. Bound archive/file sizes at 256/64 MiB. Design
   blobs are referenced-only and best effort with source envelope headroom.
   Descriptor-relative no-follow/exclusive publication and hash-matching rollback
   preserve unrelated files. No blanket outside-folder prohibition is introduced.
4. Port Git snapshot engine under `backup/git`: stable per-table/assets manifest,
   time-independent hashes, exact preview token, managed-file edit detection,
   safe descriptor publication, per-repo locking, expected HEAD/digest checks,
   source normal-index `add -A` and `commit --only` with a sorted NUL pathspec,
   preserving unrelated staging, explicit remote/action
   sync and divergence refusal. Reuse hardened gitcmd; user credentials/hooks and
   working trees are never exercised by worker tests. Coordinator executes private
   Git fixture checks. No outward Git command runs automatically.
5. Add `backuphttp` all 16 exact source bindings: settings export/import, state
   backup/restore, archive export/preview/restore, seven Git operations, and
   connection export formats/export. Shared decoder preserves JSON extraction
   before handler root checks; actual root authority, human-only mutations,
   fresh-root export rechecks, source body limits, HEAD/no-store behavior and
   count-only audits remain distinct. Accepted restore/export jobs retain source
   cancellation/ownership semantics and a Close join; borrowed Store/manager are
   never closed. Require actual host authorization; no permissive policy fallback.
6. Only after actual operations and tests exist, update settingsSections binding
   to real backuphttp root-guard operations. Keep Site Studio's independent missing
   exporter failure unchanged. Root mounts actual handlers in a separate step.

Test each phase first against source named cases and adversarial private fixtures.
Carry a per-case/per-assertion map rather than equating case totals with parity.
Settings/archive tests use disposable current-schema SQLite and private files,
including constraint rollback, existing users/permissions/secrets preservation,
stale-preview conflicts, symlink/racing leaf publication and inert restore.
Export tests assert exact vendor output plus secret omission and explicit opt-in;
HTTP tests verify credential/extraction/root/human/fresh-root order and no leaked
credentials in audit/error/disk. Git executions are opt-in coordinator-only; pure
snapshot/manifest/path tests are worker-safe. No live profile/Keychain/user files,
new migrations, Rust compilation, installs, network or actual remote operations.
