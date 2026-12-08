# Workspace memory local service

Source: frozen 1f2ef5417569cd885d4768c34f10deca770c4b6d,
`otto-state/src/memory.rs` DTOs/content_hash/save_one/get/FTS and
`otto-memory/src/service.rs` local save/save_detailed/fts_ready/get_visible.

Physical concrete API: New(actual *state.Store), Save, SaveDetailed, SaveOne,
Get, GetVisible, WarmFTS and ReconcileFTS. The store is borrowed; no default
profile or child process is opened. Save alone starts no background worker. Memory UndoToken is excluded
from JSON. Scope, nullable fields, references, float32 confidence/salience and
source normalized Unicode-lower/whitespace body hashes are represented directly.

Save uses one actual SQLite write transaction per item. Live duplicates remain
unchanged; visibility changes and other users' private duplicate rows return the
source Conflict. Inactive duplicates revive in place, increment version, clear
supersession/forgotten/undo fields and become accepted. Different workspace reads
and other users' private reads refuse with NotFound. This is actual persistence,
not an export callback or in-memory substitute.

FTS uses the source runtime virtual table and rowid map. The first probe/map
backfill/reconcile is single flight; only absent SQLite FTS module caches permanent
unavailability. Transient probe failures retry after 30 seconds. Memory+FTS writes
share a transaction with the FTS operation savepointed: failed index writes retain
the memory and a fresh probe/reconcile repairs the gap. Existing duplicate saves
leave the index unchanged exactly as source. Reconcile repairs stale/orphan/missing
rows through the actual FTS table/map. No new migration was invented.

Actual focused default race passed1.452s. Actual tagged FTS5 fixture passed1.464s,
including real MATCH lookup, dedup no-op, forced index-table failure preserving the
memory row, and next-service repair. Latest combined race report
`reports/local/proof-memory-legacy-private-race.jsonl` SHA256
`519b01a62b3afad3f3458bfb11986d76bdf1fd3e79e8c63c3f070dc90496b2d5`:
`./dev/go test -race -p 2 -tags sqlite_fts5 -json ./internal/proof ./internal/memory ./internal/reporules ./internal/commandrun`
exit0; memory3 pass/0fail/0skip,1.606s. Missing API RED preceded implementation.
All fixtures use temporary SQLite state and synthetic records.

## Local retrieval and lifecycle milestone

The same concrete service now exposes:

- `List(ctx, ws, ListFilter) ([]Memory, error)` with Collection, Kind, StoryID,
  Tag, IncludeInactive, Limit, and host-only Viewer; source default limit is 100.
- `FindByHash(ctx, ws, collection, Scope, story *string, hash) (*Memory, error)`
  returns only active rows. Save still finds and reactivates inactive duplicates.
- `SetState(ctx, ws, id, state)`, `SoftForget(ctx, ws, id) (ForgetResponse, error)`,
  `UndoForget(ctx, ws, token)` and `UndoForgetID(ctx, ws, id, token)`.
- `Search(ctx, ws, MemoryQuery) ([]MemoryHit, error)` and
  `RecallBrief(ctx, ws, story, RecallOpts) (RecallBrief, error)`.
- `Close()` cancels and joins this service's access-accounting writer; it never
  closes the borrowed Store. Stop borrowers, close Memory, then close Store.

SetState accepts exactly suggested/accepted/stale/contradicted, case sensitively.
Forget preserves the original lifecycle and active flag through repeated forgets,
sets stale/inactive, and rotates an opaque SHA256 of three CSPRNG-backed ULIDs.
Undo is one guarded UPDATE with workspace/id/token/window checks, inclusive at
30 days. It is single use under concurrency and restores suggested without
promoting it; previously inactive accepted/contradicted rows stay inactive.
Legacy rows lacking prior-state/active fields use the source fallback. Private
clock tests pin the inclusive expiry boundary. UndoToken remains excluded from
Memory JSON even though the internal row can contain it.

List applies visibility and every filter before LIMIT. Search caps k before any
arithmetic (0→20, maximum200), SQL-filters workspace/collection/story/kinds/viewer,
and uses actual porter/unicode61 FTS5 for nonempty text. Terms are source Unicode
alphanumeric and >=2 UTF8 bytes, quoted and OR joined; an empty FTS result falls
back to LIKE. The LIKE path retains source candidate bounds/stable term-hit
ordering, then source float32 relevance/confidence/salience/access/story priors.
Recency_days is always zero in the source service. Hybrid and Semantic execute
the same keyword path. Scope/Tags/Entities query fields and RecallOpts.Kinds are
accepted but unused by the actual local source algorithm; no new filters were
invented. Viewer is trusted host-only metadata, excluded from JSON. Public strict
request extraction is still pending rather than implied by these Go structs.

Recall uses the six source groups, eight hits per group, default2000 token budget,
source whitespace estimate, skipped over-budget entries, reference concatenation,
and backtick/newline defanging. Actual refs/used IDs are returned; no synthetic
prompt evidence is added. Search accounts for accesses asynchronously: one lazy
owned writer, 128 queued batches, maximum200 IDs per search. Accounting remains
best effort and nonblocking. Queue overload/cancellation may discard an accounting
update; this is a reviewed resource/lifetime difference from source unbounded
spawned tasks, never reported as persisted evidence. Close cancels and joins even
while the borrowed database writer is held. No unbounded accounting goroutines.

Observed missing-API REDs preceded governance, List/hash, Search/Recall. Final:

```text
./dev/go test -race -p 2 -tags sqlite_fts5 -json ./internal/memory
exit 0; 12 passing test events, 0 fail, 0 skip; 5.477 s
```

`reports/local/memory-retrieval-governance-private-final-race.jsonl`, SHA256
`a261b9b8577205c295f9373ff6a5d66fe601070c6593342827cf03831ea79525`.
Tests include actual FTS stemming that LIKE alone cannot satisfy, safe punctuation,
empty-index fallback, 205-row result caps/needle/private filtering, six brief groups,
exact budget/refs/escaping, active hash lookup, all source undo states and single-use
races, token privacy, and nonblocking accounting with bounded queue/Close join.
Earlier 12-case report before extra state/token assertions remains at
`reports/local/memory-retrieval-governance-private-race.jsonl`, SHA256
`f3833f3b3c7b60a8290cf280fc220500c3c9605908320a43216b572605b4307f`.

`source-tests.json` preserves hashes for all17 source Rust files in the memory
crate plus state memory, and45 discovered test identities. These are intentionally
inventoried, not all mapped/passed: update/links/graph, merge/split/governed import,
remote shared host, vault write-through/reindex, strict DTOs and HTTP remain
pending. The constructor offers only implemented local mode; no remote/vault
configuration silently falls back. Assistant borrows this same service instead
of duplicating the DAO/index. Independent review and whole-app performance/
acceptance remain unclaimed.


Daemon warmup composition exposed a real cancellation gap after this milestone:
initial FTS DDL used a second writer connection and could remain in SQLite's busy
handler while Close joined warmup. The identical CREATE statement now enters
through Store.WithWrite, which makes pending admission cancellable. The original
one-second Close assertion remains. Three consecutive focused checks passed,
and all12 tagged Memory cases passed again in3.614s in
`reports/local/proof-memory-ownership-warmup-regression.jsonl`, SHA256
`972bfadc7dddf7b3d58f643a8e0b5beb66d6586b3ef08b217ed884be8f2a65d6`.
The failed combined helper report is preserved; see daemon/PROOF_COMPOSITION.md.
