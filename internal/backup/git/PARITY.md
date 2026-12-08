# Portable Git snapshot transport

This is a concrete leaf port of pinned `otto-server/src/routes/backup_git.rs` (`1f2ef5417569cd885d4768c34f10deca770c4b6d`). It borrows the actual archive engine and existing hardened `gitservice.LocalGit.RunAutomation`; it does not implement archive row selection, root/human admission, audit, daemon dispatch, or user UI. No Git command has been executed by the author worker.

`New(Host,gitservice.Options)` requires an actual lifecycle and nonnil archive host. `Host` is exactly `BuildSnapshot`, `PreviewRestore`, `RestoreSnapshot` over the shared typed archive DTOs. Seven methods implement source status/preview/export/commit/sync/restore-preview/restore. Commit and sync return the source `{status:...}` wrapper. Close cancels and joins admitted operations without closing the borrowed archive engine.

Repository paths are canonicalized through actual `rev-parse --show-toplevel`. Keyed locks are shared across transport instances, retire inactive entries and cancel blocked waiters. Mutations detach from caller cancellation only after canonicalization and lock admission, retaining the transport lifecycle and lock through the actual archive operation. HTTP root/human checks and source count-only audits remain the caller's responsibility.

`SnapshotFromArchive` uses the source ordered Value directly (`StateArchive.Value`) without reparsing materialized numbers. It clones ownership, replaces only snapshot_at with epoch, removes records and file base64 fields with source swap-remove behavior, serializes pretty per-table JSON, publishes exact decoded assets, and hashes a sorted entries map and ordered envelope. Capture time cannot change content identity. Source path/id validation, strict base64/checksums, 100000 entries, 64 MiB individual and 256 MiB total limits are retained. Read verifies every manifest entry before reconstructing records and file base64 for the shared typed archive decoder.

Preview binds canonical repo, desired manifest digest, HEAD and every current managed-file digest. It refuses preexisting unowned paths or edits/deletions to prior managed entries. Export rereads expected hashes, rechecks preview, uses shared descriptor-relative `archivefs.GitPublish/GitRemove`, and publishes manifest last. No unrelated folder walk or generic repository cleanup occurs.

Commit preserves the actual source `add -A` then `commit --only` with a sorted NUL pathspec file. It validates message bytes, expected HEAD, snapshot content and digest, and includes paths removed from the previous manifest. The earlier parent plan's phrase “temporary index” contradicts source and is superseded by this source behavior; no alternate index is introduced. Owned pathspec cleanup captures the inode while open, so closing it before Git reads it does not leak the file or authorize removing a replacement.

Sync accepts only an explicit configured non-option remote and a checked-out branch. Fetch is explicit. Push pins the caller's expected OID to the branch ref. Pull refuses dirty state, fetches into a unique private ref, rechecks HEAD/branch/dirty state, performs only fast-forward merge and cleans its captured private ref on either result. No network action is automatic.

## Observed worker evidence

- Missing snapshot API RED: `/tmp/otto-backup-git-snapshot-red.log`; pure snapshot/path/roundtrip GREEN1.320s.
- Missing repository API RED: `/tmp/otto-backup-git-repository-red.log`; compile/pure GREEN1.337s with actual Git fixtures skipped.
- Actual closed-tempfile cleanup RED: `/tmp/otto-backup-git-pathspec-red.log`; fixed captured-inode cleanup and replacement-preservation controls passed in the later full pure gate.
- Missing transport API RED: `/tmp/otto-backup-git-transport-red.log`; typed constructor/lifetime/Close gate GREEN1.355s.
- Final `GOMAXPROCS=2 dev/go test -p 2 -race ./internal/backup/git -count=1`: exit0, 1.315s, `/tmp/otto-backup-git-leaf-final-race.log`. Pure tests use isolated files only; actual Git cases skip without root opt-in.

## Root-only execution and open coverage

```
OTTO_BACKUP_TEST_GIT=1 GOMAXPROCS=2 dev/go test -p 2 -tags sqlite_fts5 -race ./internal/backup/git -run '^TestRootOnlyGit' -count=1
```

The fixtures initialize only temporary local repositories and a temporary bare remote, suppress user/system config and hooks, and supply fixture author identity. They cover stable exports and roundtrip, unrelated staging, stale/cross-repo/HEAD refusal, locally edited managed content, removed-owned/unlisted preservation, CRLF attributes, fast-forward/divergence and private-ref cleanup. This command is not author-executed evidence. Exact original per-assertion coverage and root execution results remain pending; grouped test totals do not certify ten original cases.

The original registered-vault-self-capture case is now staged in `bridge_optin_test.go` with the actual archive engine, Vault scanner and isolated Store; execution remains root-owned. Archive/HTTP restore integration, cancellation while actual Git/host work executes, independent review, route security and daemon mount remain separate obligations. Original `backup_git/files.rs` descriptor safety assertions belong to the archivefs owner and are not certified by this leaf's test results.


Root subsequently reported the first three grouped private Git fixtures passed: package4.063s, `reports/local/backup-actual-private-git.log`. That result predates six additional exact source-vector tests and the actual archive/Vault/restore bridge, so it does not certify those additions. The added tests compile with a private race gate (actual Git skipped), exit0/1.345s, `/tmp/otto-backup-git-source-cases-compile.log`. `source-assertions.json` records each of the ten original cases and 33 lexical assertion sites with a concrete destination predicate reference and ownership/hash evidence; pending root execution and independent review are explicit. Only malformed-manifest refusal has a worker-executed direct pure assertion mapping at this checkpoint. HTTP can inspect readonly `Transport.Host()` to enforce exact borrowed archive-engine identity.


Latest root execution supersedes the pending execution checkpoints above: all ten selected root-only tests passed, no selected skips, package9.159s, `reports/local/backup-actual-private-git-source-vectors.log`. This includes all six exact source-vector tests, the first three grouped controls, and the actual archive/Vault registered-root self-capture plus typed restore bridge. The bridge confirms the real restored document under the target's remapped Vault root and continued usability of the borrowed archive engine/Store after transport Close. The 33 authored assertion correspondences now record their execution scope explicitly; independent mapping/source/security review is still pending and no source ledger certification is issued here. No production edits are queued. The HTTP owner consumes the frozen seven-method API and readonly Host identity check; caller security/audit and application mounting remain separately owned.
