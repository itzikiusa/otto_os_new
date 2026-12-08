# Canvas typed DAO handoff

`NewRepo(store *state.Store) *Repo` now exposes all21 source repository methods. It borrows the actual migrated store; it does not own a database, discover a profile, start tasks, access scene scratch files or close shared state. Models are in `models.go`: Scene, SceneSummary, SceneVersion, NewScene, SceneUpdate, FileStats and FileWithWorkspaces. Timestamps use chronotime.Time and the source SQL RFC3339 parser/storage format; nullable fields remain pointers. Source default user-snapshot throttle is600s and retained version count30.

| API (context first) | Result |
|---|---|
| Create(NewScene) | Scene,error |
| Get(id), PortableScene(id) | *Scene,error; nil absent |
| ListForWorkspace(ws), ListForStory(story), ListForUser(user), ListRefsForSession(session) | []SceneSummary,error |
| WorkspaceOf(id) | *string,error; nil absent |
| Summary(id), UpdateSummary(id,SceneUpdate) | SceneSummary,error |
| Update(id,SceneUpdate) | Scene,error |
| Delete(id), AddRef(scene,session,workspace,user), RemoveRef(scene,session), SetSession(scene,session) | error |
| Snapshot(scene,origin string,creator *string,throttle *int64) | *string,error; nil missing/deduped/throttled |
| ListVersions(scene) | []SceneVersion,error |
| VersionDoc(scene,version) | *string,error; nil absent or wrong scene |
| RehydrateLive(Scene) | Scene,error |
| FileWithWorkspaces(sha) | *FileWithWorkspaces,error; nil absent |
| FileStoreStats() | FileStats{Count,Bytes},error |

Scene is the **stored** row: DocJSON may contain image refs. Get/Create/Update do not implicitly produce a portable copy. RehydrateLive follows actual live references and retains missing markers as source does. PortableScene is stricter: it reads the row and all scanned image IDs in one writer-owned SQLite snapshot, refuses missing images with source NotFound, commits before CPU rehydration when refs exist, and rolls back source read-only/no-row fast paths. Later HTTP chooses rehydration versus `files=ref`; the DAO does not choose it for callers.

Access checks remain outside the DAO. ListForUser filters created_by across workspaces, not every visible scene; AddRef does not itself enforce the manager session/workspace relationship. Caller handlers must apply real Canvas feature and source workspace gates and emit source ref events. SetSession updates updated_at; this may deliberately conflict with a stale assist commit stamp.

Raw no-inline saves use a byte scan/ref scan with no Value materialization/re-stringification; source inline externalization uses orderedjson and SHA256 of the data-URL text. Files, scene mutation and live reference set are one actual transaction. A missing/CAS-failed update rolls back newly prepared files. Metadata reads omit opaque docs; update_summary performs the same mutation then reads only summary columns.

Source failure boundaries are intentional. Delete is one child+row transaction, then file GC. Update commits before GC. A GC error returns an error while the scene mutation remains landed. Snapshot inserts/commits before pruning; pruning ref deletion, version deletion and optional GC are separate source autocommits. Controlled failure proves a blocked version prune can leave31 versions after its old file refs were already removed. Retrying prune can then leave the orphan file because source only invokes GC when this invocation drops refs; explicit later GC collects it. This is documented source behavior, not a blanket atomic-prune/automatic-repair claim.

Latest full private Canvas scoped race: `GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/canvas` PASS6.893s. It retains all61 actual pure-source comparisons and covers all12 normal state source cases (11 DAO plus pure scan), with original per-assertion mappings tracked separately. Additional actual SQL/transaction cases cover complete metadata scopes, explicit blank versus nil updates, raw invalid-Value fast path, portable missing-image refusal and coherent concurrent GC read, real update/create/CAS rollback, source post-commit GC and partial-prune errors, leap timestamps, no-doc metadata queries, unchanged refs avoiding writes, queued cancellation and one-winner concurrent CAS. The portable/GC barrier is SQLite's real authorizer on the private writer connection, not a simulated successful reader or a production hook.

Original ignored source5MiB/30-cycle scale budget is staged in `repo_scale_test.go` behind `canvas_scale`, **not executed by this worker**. Root command when scheduled: `GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5,canvas_scale ./internal/canvas -run '^TestSourceCanvasLargeSceneBudget$' -v`. Preserve list<100ms/save+snapshot<300ms/store<6MiB thresholds; normal tests do not certify this gate. Independent assertion reconciliation, HTTP/assist/browser/native/consumer gates remain pending. No migrations/dependencies/root files changed.
