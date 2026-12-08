# Proof HTTP implementation plan

> Execute sequentially in the existing coordinator-owned rewrite checkout. No new
> worktree, subagents, manifests or app composition edits. Root owns actual Git,
> shell, native and installed-engine execution; worker may run private SQLite/HTTP
> peer/pure tests. Use tests-first for each behavior and preserve source cases.

Goal: source routes/proof.rs and routes/proof_pack.rs with actual concrete shared
Proof, legacy export, Memory, RepoRules, workspace roles, source wire extraction
and source command/path confinement; no fake gate/capture/provider callbacks.

Architecture: new internal/proofhttp borrows state.Store, concrete proof.Service
and proof.LegacyService plus concrete access.RoleChecker/gitservice.Store. Required
Resolve/Guard host credential/feature boundary follows other feature HTTP packages;
there is no unauthenticated/no-op default. Provider resolution uses the existing
real gitservice.ResolveProviderContext and required secret reader, concrete local
remote refresh and role checks. Registered handlers are implemented method/path
pairs; unimplemented behavior is not registered or counted as route parity.

Tech: standard net/http adapter (Gin root mounting remains coordinator-owned),
existing httpjson/serdejson for Axum extraction, orderedjson for Value metadata,
chronotime for source RFC3339, base64 standard strict decoder, existing source
SQLite schema and actual typed event bus.

Files: internal/proofhttp/{http,schemas,models,query,read,mutate,snapshot,media,
evidence,assemble,legacy,config}.go and focused tests. New methods in proof only
where genuine source repository/service operation is missing (repo configuration,
PR check assembly), not a parallel DAO. Tests use fresh auth/member/workspace,
actual records and fake only the required host transport credential input; role
and feature behavior must be real, never a policy-always-success feature claim.

- [ ] Port pure source artifact_view SQL-trim flag, cursor split-on-first-pipe,
  scoped work_items validation (1000 max, known kinds, blank-entry skip). Observe
  missing API RED then implement; preserve all original source assertions.
- [ ] Constructor and exact path/method matching, auth/feature/role ordering,
  HEAD/405/unknown/percent-decoded ID behavior, default2MiB strict JSON schema.
  Test actual synthetic auth token and workspace membership; no optional bypass.
- [ ] Real page+scoped/legacy summary, detail bounded SQL preview, child metadata
  batching, live policy/done and snapshots; create/update/delete/artifact/content.
- [ ] Real waiver attribution/reason-byte-limit/dynamic role and best-effort
  approval record; opt-in archive30day/defaultdryrun/min7; source datetime shape.
- [ ] Snapshot create/list/get and report content types/bundle/body shapes, actual
  Viewer/Editor checks via owning pack or snapshot workspace as source.
- [ ] Raw or legacy base64 media40MiB envelope, exact MIME/kind/nonempty/25MiB
  cap, content-addressed actual storage, ETag before blob read, cache headers and
  sanitized inline filename. Private exact/beyond cap fixtures; no native UI.
- [ ] API/DB/Kafka supplied evidence through real service; PR check from actual
  Git summary +current test evidence and redacted inputs; CI refresh resolves real
  provider/account/remote, checks both workspaces, preserves link/error sequencing.
- [ ] Assemble commands person-only before pack roles; canonical cwd root/repo/
  permitted session containment, source human-root exception, actual LocalGit and
  commandrun, source outcome/error-per-command and recompute. Pure path/auth tests
  locally; source outside-workspace and real Git/shell opt-in gates executed root.
- [ ] Repo proof configuration actual get/put with roles, no stale policy copy.
- [ ] Legacy review proof GET/POST export with real review→repo workspace lookup,
  Viewer/Editor role +existing host /reviews feature rule, optional JSON source
  extraction, always markdown (source ignores requested format), optional positive
  keep_last, concrete source-best-effort verified memory ingest+typed event.
- [ ] Full private race/JSON evidence, source-tests mappings and root independent
  real process/HTTP review. Do not claim remaining live PR-opening integration,
  Memory full family, UI/E2E or wholeapp resource acceptance from leaf tests.

Important source distinctions: generic pack ensure is globally keyed kind/item,
not workspace-filtered; source create returns an existing item even if another
workspace was supplied after checking requested workspace. Do not silently alter
that behavior. Waiver uses authenticated ID, not request approver. Summary has
legacy fullworkspace fallback. A stored status never substitutes for current
revision proof. Legacy export memory failures are logged/best-effort but the
actual Save call is mandatory for each VERIFIED finding.
