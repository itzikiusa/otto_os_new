# Bundled skills and Library integration

This milestone adds the actual bundled-skills family. General Library CRUD
already existed in `libraryhttp` and was mounted by `daemon/features.go`; it is
not counted again as a new port. Source `otto-context/src/http.rs` has sixteen
templates: twelve general Library templates, default soul, and three workspace
context templates. Those already use the app's shared `contextLibrary` and
`contextEngine`. The genuine Skills Lab gap was the four additional routes in
`otto-skills/src/http.rs`:

| Method | Path under `/api/v1` | Behavior |
|---|---|---|
| GET, HEAD | `/library/bundled` | Catalog with actual installed-version drift |
| GET, HEAD | `/library/bundled/{name}` | Compiled body and sorted file descriptors |
| POST | `/library/bundled/{name}/install` | Optional backup, library install, provider reconciliation |
| POST | `/library/bundled/install-all` | Category/backup/force and per-skill outcomes |

`/workspaces/{id}/skill-sources` is from `skill_eval.rs`, separately owned by the
Skills Review/Eval port. No registry route or alternate Library store is invented.

## Actual APIs and storage

`skills.ListBundled`, `BundledVersion`, `InstalledVersion`, `BundledFiles` and
read-only `BundledTree` observe the existing single compiled FS. Existing
`BundledBody`, `BundledFile` and `CopyBundledInto` remain the same consumers.
`catalog.go` implements the source line-based frontmatter scalar/major-version
parser, category fallback and sorting. It adds no YAML interpretation.

`bundledskills.New(sharedLibrary, providerDirs)` is inert and borrows that exact
Library pointer. The provider slice is copied; it never falls back to a live
process environment. `List`, `Get`, `Install` and `InstallAll` are actual service
methods. `InstallInto` is the source lower-level library-only primitive, without
backup or provider side effects. `State` distinguishes not installed, current,
update available and ahead. The source wire quirk is retained: current copies
have `installed_version:null`, while update/ahead copies include the number.
File descriptors deliberately report `binary:false`; non-UTF-8 embedded files
have size zero, matching the source bundled-file string reader.

The complete compiled package is seeded files first, then subdirectories; shell
scripts receive source mode 0755. Library-only installation cleanly removes the
old tree after bundle lookup. Explicit single install performs safe-component
validation, backup, install, then provider copies. Consequently an unknown but
safe name can have its existing directory backed up before the handler returns
404, as in source; no early existence check changes that ordering. A later
provider failure leaves a successfully installed Library copy committed.

Backups are atomically reserved as `<name>-<seconds>-<id>`, never merged merely
because two installs share a second. Pruning retains three matching directories
by descending numeric timestamp and unique suffix, ignores unrelated or
malformed names, and treats removal failure as best effort. No scheduler or
new retention policy runs automatically.

Bulk operations preserve source order and continue after per-skill failures.
Current Library copies skip rewrite/backups but retry their provider mirrors.
Ahead copies remain untouched unless force is true. User-owned provider entries
are reported without overwriting them.

## Provider ownership and captured roots

New concrete `contextengine.InstallUserSkillsIntoDirs` and
`UninstallUserSkillsFromDirs` share one process-wide manifest mutex. Existing
Library HTTP uninstall forwards to that same owner; there is no independent
install/uninstall lock. Manifests record ownership only after successful copies.
A failed newly created tree is cleaned up; a pre-existing tree is not removed by
that failure cleanup. A missing manifest means no ownership; an unreadable or
malformed manifest remains an error. A top-level live/dangling symlink, a file,
or an unowned directory is preserved even if the manifest claims that name.

`ProviderSkillDirs(capturedLookup, tempDir)` implements source order
Claude/Codex/agy, nonempty UTF-8 HOME/CODEX_HOME, Codex fallback and raw Unix join
semantics. It performs no process discovery. Daemon `libraryEnvironment` reuses
`capturedMCPLookup`: nil Environment captures the host once, an explicit list
remains authoritative, and selected Home is captured once as the authority.
Both existing context-engine and Library HTTP environment closures now use this
snapshot. No background provider file reconciliation is activated by construction.

The shared manifest primitive now rejects invalid UTF-8 before JSON with source
InvalidData semantics, categorizes malformed JSON as InvalidData, preserves raw
symlink/parent path spelling, and uses existing `fsidentity.SyncAll` before
rename. This is the existing manifest format and writer, not a second reader or
storage format.

## HTTP policy and lifecycle

`bundledskillshttp.New` requires the actual service, authentication resolver and
concrete `NewPolicy(store, managedGuard)` policy. Authentication and MCP guard
precede the managed read-only guard, share/OTP scope and actual Skills grants.
The source feature rung is GET=View and all other methods, including HEAD=Edit.
Credential read-only classification separately treats HEAD as a read. POST
handler root authority follows typed path/query extraction; nonroot Edit/Admin
grants do not authorize installation, and agent credentials cannot acquire
human root authority. Unknown bundles remain actual404 responses.

General Library HEAD was independently regressed and corrected from View to its
source Admin feature rung; its separate credential-read classification and all
old tests remain. Query parsing reuses neutral `sourceform` component decoding
and encounter-ordered pairs. Invalid percent escapes and semicolons retain
source form behavior, UTF-8 is lossy in form components, duplicates are typed
errors, and boolean errors occur at the field that is encountered first. POST
has no invented JSON/body requirement or new body/file-size cap.

The inert daemon helper is `composeBundledSkills(ctx, store, tokens, policy,
options.contextLibrary, options)`, followed by `dispatchBundledSkills` and
`Close`. It checks actual Store/Auth/Grants identity and the owned profile marker
before environment evaluation or activation. It never constructs another global
Library. The helper owns admission and cancellation callbacks, sets read AND
write deadlines on the original response transport before closing the original
body, and joins callbacks and requests before borrowed owners can close. Copy
operations are synchronous source blocking work; shutdown joins them rather
than pretending that cancellation rolls back committed filesystem changes.
The service needs no manager, SecretStore, external provider or native child.

## Source and evidence

`source-cases.json` records all 24 original source groups and 113 literal assertion
macros from pinned revision `1f2ef5417569cd885d4768c34f10deca770c4b6d`:
12 from `otto-skills/src/lib.rs`, 5 from `otto-skills/src/http.rs`, 7 from
`otto-context/src/user_skills.rs`. Macros in loops count once; this is not runtime
assertion cardinality or an independent certification. The new ledger includes
exact source hashes and Go test references.

All 278 pinned tracked bundled asset files match the existing copied tree byte
for byte, with no extra copied files. A real omission regression caught the one
tracked hidden file, `skills-reviewer/assets/.gitkeep`; only that exact path was
added to the existing embed directive. No broad `all:` inclusion, pycache,
DS_Store, source profile data, second embed store or asset rewrite was used.

Observed private gates:

- Missing userskills API RED, then seven original groups PASS1.389s.
- Missing catalog API RED; hidden support-file semantic RED0.275s; fixed explicit
  embedding plus existing Library/context tests PASS1.187/1.788/1.920s.
- Missing actual installer API RED, then source service groups PASS2.010s.
- Missing HTTP API RED, then actual private SQLite/PAT/grants/provider FS
  HTTP groups PASS2.063s.
- Mounted existing provider reader ignored captured CODEX_HOME: RED1.273s,
  corrected actual context/Library app selection PASS2.319s.
- Source general Library HEAD rung RED0.619s, corrected full leaf PASS2.261s.
- Neutral form pairs missing API RED, old Library forwarder plus sourceform
  PASS1.916/1.225s, with the existing component decoder unchanged.
- Manifest UTF-8/raw-path semantic RED0.256s; final complete leaf race
  sourceform1.224, skills1.280, contextengine1.878, libraryhttp2.025,
  bundledskills2.068, bundledskillshttp2.254 seconds in
  `/tmp/otto-bundled-library-full-scoped-race.log`.
- Daemon helper actual storage/auth/marker/Close groups PASS3.073s in
  `/tmp/otto-bundledskills-host-first-green.log` (before the final manifest
  dependency correction).
- Actual application missing bundled mount was demonstrated by true404,
  RED1.345s in `/tmp/otto-bundledskills-actual-app-missing-mount-red.log`.
  The root-owned actual mounted application gate passed in 6.392 seconds:
  `reports/local/bundled-insights-actual-app-mounted.log` (output inspected).
  It predates the additional raw-path correction below and provides no broader
  whole-family certification.

All executed fixtures used fresh private SQLite, temporary files and private
HTTP adapters. No source assertions were removed, renamed away or weakened.
No installed user Library/provider home was modified, and no provider, shell,
network/cloud write, native bridge, background activation, or full build was run.
Exact exotic OS error displays, every filesystem failure permutation and whole
Skills Lab UI/E2E parity are not certified by these bounded receipts.

An additional private source-path regression reproduced an existing provider
read mismatch: HOME containing a symlink followed by `..` returned 404 although
the source OS-resolved target exists. `/tmp/otto-library-provider-raw-root-red.log`
records RED in 0.470 seconds. The unchanged additional fixture is now retained as
`libraryhttp/provider_raw_root_test.go`; it replaces no original assertion.
The approved correction uses the existing source-shaped raw path join for
provider roots and Library file/entry reads and writes, including the atomic
writer's parent spelling. Existing path validation and source symlink behavior
remain unchanged.

The focused race output after this correction reports contextengine 1.842,
libraryhttp 2.050, bundledskills 1.905 and bundledskillshttp 1.907 seconds, all
PASS, in `/tmp/otto-library-provider-raw-root-green.log`. The shell footer then
failed because `status` is a read-only zsh variable; the captured Go output,
rather than that shell exit, is the evidence for these four package results.

The earlier final helper selection after the manifest correction passed in
3.228 seconds: `/tmp/otto-bundledskills-host-final-race.log`. It includes all
three helper groups plus actual existing Library CRUD and captured provider
environment integration, and predates the additional raw-root correction.
None of the original 24 source groups are pending. No independent review or
whole-family certification is implied by these author results.
