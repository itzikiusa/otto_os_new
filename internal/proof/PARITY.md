# Shared Proof service evidence

Pinned source: `1f2ef5417569cd885d4768c34f10deca770c4b6d`.
`source-tests.json` preserves source file hashes and all 63 discovered case names.
All 63 cases now have implementation mappings; the final four RunWithOtto
cases have coordinator-executed private behavior evidence below. The original
46-case pure mapping milestone is retained below; additional process and legacy
evidence is recorded in the later milestone section. These mappings
are awaiting independent review and do not assert identical assertion ASTs or
complete HTTP, assembly, PR-opening, or legacy export parity.

## Verified implementation

`models.go`, `derive.go`, `contract.go`, `evidence.go`, `report.go` and
`assembly_pure.go` implement source enums and nullable wire models, intrinsic
status/risk/badges, recognized/current-tree passing evidence, strengthening-only
repository policy, weighted done checklist, PR consistency, canonical evidence
hashing, reports and pure assembly classifications. The risky-file matcher follows
the source word list: its comment mentions oauth, but the actual algorithm does
not classify `oauth_config.ts` as risky. No Git state is fabricated.

`repository*.go`, `scoped.go`, `snapshot.go` and `media.go` use the actual migrated
SQLite schema and private filesystem fixtures. They cover pack/artifact CRUD,
global `(work_item_kind,work_item_id)` ensure identity, title-based rerun upserts,
keyset pagination, archive opt-in and self-healing triggers, preview/metadata-only
projections, workspace-scoped index lookup, repository policy, waiver persistence,
snapshot sequence/content/hash, and content-addressed media/deduplication/GC.
Corrupt legacy inline media is retained instead of erased. Media directories are
explicit host configuration; no existing profile is discovered or copied.

`service.go` is a concrete borrowed `state.Store` + `events.Bus` service. Gate
creates or reads a real row, content preparation redacts and caps UTF8 content at
2 MiB before hashing, and recompute serializes per pack, reads real artifact
metadata/policy, persists status/risk/done and emits the existing typed
`ProofPackUpdated` event with count and badges. Evidence reruns replace failed
rows without changing their identity. Waiver overrides status as source does.
`capture.go` records supplied CI/API/DB/Kafka evidence with source status rules;
it does not pretend to execute a network capture.

The Review integration fixture proves unresolved findings produce Failed and
resolved reruns produce Passed/100 done using the same artifact row and a real
event. A Scheduled Task log alone remains Partial under code-change requirements.
Constructors reject missing real state/events, own neither lifetime, and start no
background worker. Review and Automation borrow the service.

## Actual checks

The latest command was:

```text
./dev/go test -race -p 2 -json ./internal/proof
exit 0; 46 passing test/subtest events, 0 fail, 0 skip; package 6.073 s
```

Report: `reports/local/proof-shared-service-race.jsonl`, SHA256
`751946c68db0cc464c84a236fc64e4a843a52676d9636c1a1825a1218a6d422b`.
Fixtures open fresh temporary SQLite databases and filesystem directories. The
source 5,000-pack fixture retains both original <50 ms page/scoped-query budgets,
checks the actual unique-index query plan and cross-workspace isolation. Timings
were 0.586 ms for the page and 3.868 ms for the 200-item scoped summary in that
run. These are private fixture observations, not whole-app performance acceptance.

Observed missing-API REDs preceded domain, service, repository, evidence/report,
snapshot, media and scoped-query implementations. The latest helper RED failed
on undefined `IsRiskyFile`, `ClassifyTestKind`, `PRShouldBlock`; the focused race
then passed in 1.253 s. Existing content/lock implementations were tested with
the additional source assertions without changing production behavior.

Earlier retained report `reports/local/proof-private-race.jsonl` had 24 passing
events/0 fail/0 skip, package 4.757 s, SHA256
`fdf6e83ee0956f22753790cdccec0c7ae4960acee840ea3bdf11ce371ed9af8d`.
Subsequent additions are included in the latest report above.

## Deliberate implementation differences requiring review

Ensure and snapshot sequence allocation use actual SQLite write transactions;
the source performs separate read/insert operations. This closes same-process
races without changing valid row/wire behavior. The actual concurrent ensure
fixture verifies one row/ID for 16 callers. No extra item limits, evidence status
shortcuts, permission bypasses, or successful no-op gates were introduced.

## Host permission requirements — not yet implemented here

Source `otto-server/src/routes/proof.rs` checks actual workspace roles, and the
separate source `policy.rs` feature gate checks ProofPack View/Edit. Internal
`Service.Gate` is a trusted host ensure operation; it is not an HTTP auth gate.
No Proof routes from this package are mounted yet.

| Operation | Source host requirement |
| --- | --- |
| Workspace list/summary, detail, content/blob, reports, snapshots, repository config read | Viewer plus feature View |
| Create/update/delete pack or artifact, attach media/evidence, assemble, snapshot, CI refresh, repository config write | Editor plus feature Edit |
| Archive stale session packs | Admin plus feature Edit; retain source dry-run default |
| Waive | Configured Editor/Admin, feature Edit, authenticated principal attribution, trimmed reason at least 10 UTF8 bytes |
| Assemble with commands | Person-only before role resolution; nonempty commands require human; canonical cwd constrained to permitted workspace/repositories/session roots except the source human-root exception |

Source waiver also writes best-effort approval evidence and recomputes. Low-level
repository waiver persistence does not implement those route permissions or
reason validation. Assembly must not allow agents to escape their sandbox via
an unconfined daemon shell. Route DTO strictness, cursor parsing, work-item query
validation, preview flags, media MIME/size validation, feature/share precedence,
and actual scoped assembly denial remain unmapped host work.

## Remaining real feature work

- Additional live PR gate/route integration must consume the physical hardened
  Git identity and shared command runner described below; workers have not run
  external Git/shell/native commands themselves.
- Live PR-opening gates must re-read current evidence/tree/commit and repository
  policy without mutating them; the four `run_pr_proof` source cases are now
  implemented in `internal/runwithotto`, pending independent review.
- HTTP authorization, route handlers, app composition, actual CI fetching and
  scoped command assembly, plus original UI/E2E feature flows.
- Legacy HTTP authorization/routes still need mounting; its concrete snapshot,
  assembly/render/export/memory/event service is implemented below as a separate
  domain from shared `WorkItemReview` packs.

No full Proof/API parity, app build/RSS, native execution or end-to-end acceptance
is claimed by these private package checks.


## Actual Git, shared commands and legacy export milestone

`identity_unix.go` reads concrete hardened gitservice.LocalGit status/HEAD, sorts
source-shaped change JSON and hashes full Unix mode + regular/binary bytes or
symlink target; missing files contribute the source marker. Truncated/unresolved
status, directory/submodule/read failure and moved HEAD remain inconclusive.
Private filesystem tests verify an independently calculated source byte/hash
vector, exact HTML/U+2028 JSON encoding, binary/mode/symlink/missing distinctions,
and directory/cancellation refusal. `assembly_git.go` uses actual summary diff
counts plus bounded patch capture, source outcomes, second HEAD check, and writes
real artifacts; command evidence compares before/after identities.

`internal/commandrun` extracts the actual scheduled shell mechanism once.
Automation delegates through its existing private wrapper; its original tests
remain unchanged. Verification uses PATH `sh`, source stdout/stderr delimiter,
source failure strings and always-group cleanup; scheduled normal cleanup remains
unchanged. The owned unreaped-child observer reserves the leader PID until every
possible group signal completes before the sole Wait. Source u64 seconds park in
representable timer chunks without shortening or wrapping the interval.

Coordinator actual gates (worker did not execute these children):

- Proof's two concrete Git/command assembly cases passed2.494s (0.75/0.42s),
  `reports/local/proof-actual-private-git-command-assembly.log`, SHA256
  `ec1e7c2d68185f5556e7a30f6d758a14b8ef3e1e3104568eaeadb9a5de3bae2c`.
  They cover commits A/B, stale test invalidation/rerun, dirty binary revisions,
  mutating command null identity, waiver, not-a-repo/clean/assembled/bad-base.
- Four shared verification process fixtures passed6.082s,
  `reports/local/commandrun-verification-actual-private-runtime.log`, SHA256
  `7e46c6eb071afc7cca71ff9670bf369c71d498a423d1afe1279e08b6613aa16e`.
  Extra exact original true/exit3/echohello assertions were subsequently staged
  in the success fixture and await a focused coordinator rerun.
- Five unchanged scheduled runtime fixtures passed5.984s after extraction,
  `reports/local/automation-shared-commandrun-actual-regression.log`, SHA256
  `be7baa76d05686719b89dd7f9dcb07526db19a824f76e65a62287b12b0d29a59`.

Legacy `legacy_*.go` now implements separate review export rows, opt-in pruning
(default keeps everything), source markdown/summary/memory references, actual
batched finding audit/rule assembly, required concrete memory ingest for VERIFIED
findings, and the real typed ProofPackExported event. Prune/ingest failures retain
the source best-effort warning behavior; they are always attempted, not skipped
behind a fake provider. Actual private integration checks audit timeline, stored
export, refs/kind/actor, replay dedup and emitted event.

Latest combined in-process race with real FTS5:
`./dev/go test -race -p 2 -tags sqlite_fts5 -json ./internal/proof ./internal/memory ./internal/reporules ./internal/commandrun`
exit0; Proof51 pass/6.650s, Memory3/1.606s, RepoRules1/1.480s,
CommandRun3/1.407s; all0fail0skip. Report
`reports/local/proof-memory-legacy-private-race.jsonl`, SHA256
`519b01a62b3afad3f3458bfb11986d76bdf1fd3e79e8c63c3f070dc90496b2d5`.
Source5k timings0.601ms page/4.232ms200-item scoped summary. No HTTP or whole-family
Memory parity follows from these package checks.

## Proof HTTP and concrete Git PR host milestone

`internal/proofhttp` registers the 27 source method/path pairs, including legacy
Review export, against the same actual Store, Proof/Legacy services, required
host authentication/feature policy, actual workspace RoleChecker, and a real
secret reader. There is no optional allow-all authorizer or provider substitute.
It implements list/detail/scoped summaries, evidence CRUD, immutable snapshots,
reports, waiver/archive, media/strong validators, API/DB/Kafka captures, canonical
assembly scope, repository policy, PR consistency and concrete provider CI capture.
Legacy export uses actual findings/events/RepoRules and neutral Memory.Save.
Media tests exercise exactly 25 MiB and +1 byte, and the 40 MiB envelope and +1.
Invalid blob response headers return the source Internal error rather than a
200 with a silently dropped header. Empty-string metadata retains source Option
semantics, and If-None-Match uses source ASCII HeaderValue.to_str behavior.
Query extraction rejects duplicate known fields in request order, validates
scalars before workspace lookup, preserves malformed percent escapes/UTF8 loss,
and ignores unknown fields. This does not certify every malformed wire input.

`pr_host.go` makes the concrete borrowed Service satisfy Git's PRProofHost.
`internal/githttp/proof_host.go` rejects mixed-store composition and returns the
same service pointer, so Git/Workflow bindings do not create alternate caches or
proof authority. Source generic PR policy is deliberately preserved: the workspace
argument is unused; unknown/read-error packs are allowed; status is cached and
not recomputed during admission; only passed/waived or an explicit override is
allowed when the default-on gate is enabled. Only literal `0` or ASCII-case
`false` disables it. An override appends actual Approval audit evidence and
recomputes/emits best effort. Post-create independently links repo/PR, records CI,
and runs the concrete local-Git PR description check best effort. This generic
gate is distinct from the RunWithOtto provisioning/live-proof gate now in
`internal/runwithotto`; the latter performs its own stronger source revalidation.

Latest bounded private gate:

```text
./dev/go test -race -p 2 -tags sqlite_fts5 -json ./internal/proof ./internal/proofhttp ./internal/memory ./internal/reporules ./internal/commandrun
exit 0; 84 pass events, 0 fail, 0 skip
proof 55 / 9.314 s; proofhttp 22 / 6.522 s; memory 3 / 1.725 s;
reporules 1 / 1.591 s; commandrun 3 / 1.391 s
```

Report `reports/local/proof-http-legacy-pr-private-final-race.jsonl`, SHA256
`954a412f924cb0038321f46b929c4825fdd32bfbada870b6298347db8e4a64bd`.
The focused real-store Git proof binding test passed in 1.875 s after observed
missing-API RED. Missing gate methods, duplicate query acceptance, invalid NUL
header acceptance, non-ASCII validator matching, and empty ref-kind preview
regressions were observed failing before their fixes. No assertion was removed.

Coordinator-only actual HTTP→private Git/shell: 2 fixtures passed, package 2.294 s,
`reports/local/proof-http-actual-git-command.log`, SHA256
`f4b5d1ee1b5d27b872dd64d6ab4c9e766daa02ed3d5e2df18708ce2b8f5dbce6`.
The concrete shipped GitLab CI provider fixture also passed (1.745 s package,
0.39 s fixture), with a fresh private Git repo and owned HTTP peer, no real remote:
`reports/local/proof-http-actual-ci-private-gitlab.log`, SHA256
`1fcb0b03422f3bda19cc9570e8a1fd882e3da1b7d3073ffd3720c2be96afe1ac`.
The coordinator executed the post-create real-Git PR host fixture successfully
(package 1.797 s, fixture 0.37 s), including real CI/check evidence, events and
the owned SQLite capture-failure continuation:
`reports/local/proof-after-pr-actual-private-git.log`, SHA256
`d368b9349e90227c5e03fd4b42cb7cd0f92109d0b72ea0a051c33cf2a8ec309c`. No mounted-app or whole-Proof parity
certificate is asserted here; independent review remains required.


## RunWithOtto source-case closure checkpoint

The coordinator executed all four original `run_pr_proof.rs` cases successfully
against concrete Run/Proof persistence and LocalGit, preserving their27 source
assertion sites. The source detached-add cancellation fixture also passed.
Mapping and source-function hashes: `internal/runwithotto/source-tests.json`.
Report `reports/local/run-with-otto-actual-private-git-publication.log`, SHA256
`5ab44e3cab1eaf6594fee8bd609adc5a60047a299b6285948de176c976479906`:
9 passing tests and1 failing additional publication setup test, exit1/package4.705s.
The original four all passed; the report is not a passing package gate. The
additional test's missing-user FK setup was corrected with actual identity
repository creation, and its actual rerun is pending. No actual provider
publication success is claimed from that failed fixture. Full Run engine/HTTP,
application mounts and independent feature review remain separate requirements.

Corrected additional publication fixture actual PASS: package2.060s/test0.61s,
`reports/local/run-with-otto-actual-private-publication-corrected.log` SHA256
`5bf7545182a5c2f6fde6d84e2985557618fa314294354cc507e1490ef6e469dc`. The real bound GitLab client and private bare Git
destination established push-before-POST, concurrency guard, durable PR URL and
note, and rejection of a second publication. Original failed setup log remains
retained; no whole engine/HTTP or independent-review claim follows.
