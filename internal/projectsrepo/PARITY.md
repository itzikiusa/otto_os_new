# Common Projects repository

Pinned source: `.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d/crates/otto-state/src/projects.rs`.
The canonical identity is the existing `swarm_projects` row; `swarm_id` is
nullable. `New`, `UsesStore`, `Get`, `Context` and `ContextMarkdown` retain the
original actual SessionsRepo integration. The extension adds the complete
editable `ProjectInput`, strict model/input Serde decoding, List/Create/Update,
atomic context-version CAS, Sessions and keyset SessionPage. Source has **no
common-project delete method**.

Common writes preserve every Swarm execution field. List ordering is updated_at
DESC then ID ascending. Session pages filter workspace/project/optional owner
before LIMIT, sort activity/ID descending, and retain the original timestamp
TEXT in the cursor. They use the same neutral Session SQL codec as SessionsRepo;
its source metadata/Chrono corrections are separately reviewed shared behavior.

Curated markdown has the exact section order and UTF8-safe 64KiB cap. Saved
repository/reference/artifact strings never trigger filesystem/network reads;
paths outside a workspace remain allowed. Context lookup validates membership
against the selected workspace, without trimming an otherwise nonempty ID.
Validation counts UTF8 bytes, retains source defaults, and bounds the full saved
context rather than adding a path fence.

Six original repository cases / 36 source assertion macro sites have authored
Go property correspondences in `testdata/source.json`. The migration case applies
actual immutable pre-134 SQL and genuine ledger checksums to a private DB, seeds
legacy rows, then reopens with the actual Store; production migrations perform
the membership backfill and preserve execution fields. Additional component tests
cover concurrent CAS, exact byte caps, typed JSON and the existing context
contract. Counts describe mappings, not independent certification.

The source row adapter uses sqlx typed access. The existing Go mandatory-column
scanner behavior is retained; this port does not claim a new exhaustive corrupt
SQLite storage-class/diagnostic oracle. No migration SQL, state/profile selection,
process, scheduler, repository content or external provider is owned here.
