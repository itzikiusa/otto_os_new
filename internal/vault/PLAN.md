# Vault implementation plan

Goal: reproduce the source file-backed Markdown/OKF Vault engine, durable recovery and derived SQLite/FTS graph without changing existing migrations, booting original vaults or substituting generic CRUD.

Architecture: `internal/vault` owns a concrete `Engine`, typed domain models, source-specific `Store`, pure parser/resolver, bounded preparation, per-root mutations, per-vault publication/index state, recovery and owned filesystem watcher tasks. Files are authoritative; SQLite is a derived rebuildable index. HTTP is a later adapter within this family, with actual auth/workspace policies supplied at composition. No daemon/UI/manifests are changed here. Execute inline with tests first, observed RED, minimal implementation, focused race GREEN and source mapping updates; parent owns cross-feature/native gates.

Source pin: `.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d/crates/otto-vault`. Crate 12,668 lines including tests. `SOURCE_TESTS.md` inventories original assertions; source `docs/contracts/api.md` and `types.rs` govern wire shapes. This plan preserves the original phased checklist, not a current completion certificate. Implemented surfaces and measured gates are summarized in `PARITY.md`; exact host composition is in `COMPOSITION.md`; source assertion mapping remains in `SOURCE_TESTS.md`.

## Contract inventory and dependencies

- `types.rs`: registration/status/directory/note/link/backlink/text-write/rename/search/switcher/tag/compact graph/OKF/revision/trash DTOs; source status `tracked_recovery` omitted only empty; note content status full|size_limited; graph uses parallel numeric arrays, not generic node objects.
- `parse.rs`: fail-soft YAML frontmatter, permissive Obsidian links/anchors/embeds/comments/code exclusion, Unicode tags, headings, body word count, byte-preserving rename rewrite and title fallback. Generic Markdown AST rendering must not rewrite untouched content.
- `resolve.rs`: source folder then root then unique case-insensitive basename; ambiguous unresolved; dotted notes vs attachment candidates; insertion/removal case collision behavior and contextual Unicode lowercase.
- `scan.rs`/`prepare.rs`: hidden/node_modules and protected subtree exclusions, no symlink/FIFO traversal, exact filename component checks, incomplete walk never prunes; 4MiB metadata-only threshold and streaming hash; admission4/running2; file mutation/identity verification.
- `store.rs`: exact source SQL against installed0105_vault_docs/0131_vault_content_indexing; global root uniqueness serialized in writer transaction despite historical UNIQUE(ws_id,root_path); transactional derived note/link/tag/FTS mutations, indexed neighborhood/filter-before-limit reads and source chunk bounds. Runtime FTS creation/probe/backfill, not a migration.
- `engine.rs`/`index.rs`: 30s freshness, watched600s fallback; scan coalescing/rerun epochs; publication locks and mutation fencing; per-physical-root serialization across legacy duplicate registrations; warm lazy directory index, status-count and graph caches; content generation distinct graph generation; graph cache6; scan batches200notes/16MiB/500files.
- `recovery.rs`: openat/NOFOLLOW guarded descriptor mutations, history before source replacement, committed state, content-addressed bodies/hardlinks, 300s autosave coalescing and expired-entry pruning above4096 (not a hard live-entry cap), append-only path index repaired from directories, legacy formats, private `.gitignore`, tracked-recovery warning. Trash/restore refuse overwrite; no retention cleanup.
- `okf.rs`: exact findings/order, optionalv0.2 metadata, version-preserving generated indexes, compare-and-set snapshot guards and recovery before generated writes.
- `watch.rs`: actual recursive macOS FSEvents, filter hidden paths before queue; debounce300ms/maxburst1s/queue16/path256, overflow forces scan, unchanged lstat signatures ignore self-events; unhealthy fallback to30s; retiring watcher during startup must not leak.
- `http.rs`: source route templates/method handlers (exact count verified during phase8); global library even across workspaces, workspaceviewer/editor roles still gate access; non-root registration secret-root restrictions, human root privileged quirks, exact body/query/asset media contracts and text decoded4MiB limit+larger JSON envelope.
- Consumers: server boot/context/modules, outward MCP vaulttools, browser clipping, unified search, vault docs-agent. They must consume real Engine methods; managed docs-agent orchestration is outside this crate and stays pending until separately authorized.
- Existing dependencies: stdlib crypto/sha256, x/sys Unix descriptors, shared serdejson/chronotime/rusthash/gitcmd; go-yaml1.19.2 and fsnotify/fsevents0.2.0 are already in go.mod. Root owns stable-version evidence/module edits. YAML library compatibility requires source corpus (duplicates/nonstringkeys/anchors/numbers/tags), not assumed equivalence.
- Missing shared dependency: full source `otto-core/src/secret_paths.rs` currently exists only as separate HTTP-private ports. Parent approved new `internal/secretpaths` leaf instead of importing an HTTP package or silently diverging. Guards need explicit private HOME/data/log injection for tests plus production source defaults, device/inode and firmlink comparisons.

## Phase1 — pure model, parsing and resolution

Files: `types.go`, `parse.go`, `rewrite.go`, `resolve.go`, corresponding `_test.go`; no store/engine placeholder.

- [ ] Translate all21 parser and7 resolver source assertions first, adding exact CRLF/frontmatter/noop bytes, Unicode contextual case, case collisions, fence lengths, aliases/tags and malformed YAML cases.
- [ ] Run `GOMAXPROCS=2 dev/go test -p 2 -race ./internal/vault` and capture undefined API RED.
- [ ] Port exact source tokenizer/rewriter and resolver branches; use typed DTOs with null-vs-empty explicit shape and source number serialization where required. Parse YAML through source-compatible mapping conversion, fail-soft invalid documents.
- [ ] Verify focused race and any root-provided Rust parser corpus; update each test mapping. No parser parity claim solely from a Go library match.

## Phase2 — real source store and FTS

Files: `store.go`, `store_notes.go`, `store_links.go`, `store_graph.go`, `store_fts.go`, tests.

- [ ] Write real private migrated-state tests for global registration race, exact errors/no file mutation, metadata-vs-count reads, notes/files batches, atomic rollback with failing triggers, links/tag queries, filtered search limit, direct-neighbor graph queries and FTS unavailable/retry states.
- [ ] Observe RED; implement source public and engine-required private Store methods using actual state transactions. Preserve source SQL nullability, errors, source time strings, mutation boundaries and idempotence.
- [ ] Use actual SQLite driver query counters to prove warm/count/neighborhood bounds; run sqlite_fts5 focused gate as required. No full-scan in-memory search substitute.

## Phase3 — protected scanning, bounded preparation and index state

Files: `scan.go`, `prepare.go`, `index.go`, source-specific security adapter; tests.

- [ ] Write private trees with empty folders, mixed-case Markdown, invalidUTF8, symlinks/FIFO, protecteddescendants, inaccessible/incomplete listing and oversize/shrinking notes; hash/size/source never truncated.
- [ ] Observe RED then implement real streaming preparation, permits and cancellation; file descriptor identity and before/after stats; source exact-name checks and signature diff.
- [ ] Implement in-memory resolver/directory indexes, publication epoch fences, active/retired state and dirty-link markers under race tests. Do not publish partially prepared rows on error.

## Phase4 — actual Engine reads/scans/graph

Files: `engine.go`, `scan_engine.go`, `read.go`, `graph.go`, tests.

- [ ] Source end-to-end fixture first: register existing/private-new root, globalvisibility/provenance, full notes/links/tags, FTS search/switcher/backlinks, compact full/local graph/ghosts/tags/attachments/typecase/edge budgets.
- [ ] Observe RED then implement bounded scan batches and transactional publication, source eager-vs-background freshness/coalescing, re-resolving only structural candidates, status and graph generations/cache.
- [ ] Port all source performance/cancellation assertions: warm save no unrelated scans, directories20k avoidreload, unchangedscan quiet, bodyonlysave keepsgraphcache, mutationduringcoldhydrate/scan, incompletewalk/removalreappearance, retirepausedscan, SQLcommit cancellation invalidatescache. Parent owns ignored1k/10k benchmarks when authorized; source budgets remain pending until measured.

## Phase5 — guarded file mutations and durable recovery

Files: `files_unix.go`, `mutations.go`, `recovery.go`, `history.go`, `trash.go`, tests.

- [ ] Source assertions first for compare-and-set exactlyonewinner, createonlyunreadableexisting refusal, parent-swaps cannot redirect, case-onlyrename behavior, source-byte metadata consistency, linksrewrite no retarget, midrename failure/cancellation completion, duplicatephysicalroot lock and indexfailure repair.
- [ ] Observe RED then descriptor-relative source mutation protocol with nofollow/rename-exclusive (Darwin/Linux source-equivalent flags), pre-image history before replacement, fsync/source failure ordering, committed recovery records and idempotent cache repair. Explicit unsupported platforms instead of unsafe pathname fallback.
- [ ] Port restoreconflicts, trashuniqueness/legacyformats, recoveryhidden-symlink guards, restartpersistence, dedupedblobs/autosavecoalescing, per-path revision index; source write counters and50k ignored scale gate remain honest until exercised.
- [ ] Unregister removes derived rows only and joins watcher/tasks; it never deletes the vault directory.

## Phase6 — OKF validation and generated index writes

Files: `okf.go`, tests.

- [ ] Port source fixture findings, reservedindex/log/title behavior, optionalv0.2 metadata/version preservation, indexes before-image recovery, concurrentedit guard, unwritablehistory leavesoriginalbytes.
- [ ] Observe RED then implement exact validation and generated content ordering/format; generated index updates use same guarded mutation pipeline and realderivedindex.

## Phase7 — real watcher and owned lifecycle

Files: `watch.go`, `watch_darwin.go`, platform adapters as source capabilities require, tests.

- [ ] Pure deterministic event queue and actual private macOS FSEvents tests first for hidden/selfevents, signatureequivalence, sustainedburstdeadline, path/queueoverflow, healthfailurefallback, startupunregisterrace, Close cancellation/join.
- [ ] Observe RED then concrete recursiveFSEvents integration using existing dependency; tests do not fabricate production eventsuccess. Healthy600s source freshness plus30s degraded pollingfallback retained. No globalfilesystemwatch; only actualregisteredprivatefixtures in tests.

## Phase8 — exact HTTP adapter and consumer handoff

Files: `http.go`, `http_policy.go`, `http_test.go` (or parent-approved adjacent package if avoiding core->auth dependency is preferable).

- [ ] Inventory exact source route/method count and contract DTOs; test actual auth/tokenclasses/grants/rolechecks before extraction, sharedglobalvaultquirks, strictmethods/slashes, limits/path/assetmime/errors/recoveryreads/restoreeditor.
- [ ] Observe RED then implement only concreteEngine-backed routes, never genericrows/fakewatcher/emptygraph/pretendscan.
- [ ] Parent composes owned Engine lifetime before storeclose and real HTTP/MCP/browser/search adapters; no daemonmount in this task without explicit assignment.

## Completion ledger

Every phase records exact RED/GREEN output and `SOURCE_TESTS.md` mapping. Full suite: `GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/vault/...` when phase implementations exist. Native FSEvents/platform races and ignoredscale benchmarks are independent explicit gates. Source YAML oracles, all consumerintegration, securityidentity behavior and durable failure/cancellation assertions must pass before claiming Vault full parity. Never relabel a pending phase as complete because a smaller test batch passed.
