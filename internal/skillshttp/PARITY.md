# Skills HTTP typed adapter checkpoint

This NEW package inventories the pinned source 24 templates / 33 explicit methods, with 14 source GET→HEAD bindings. With actual same-store/same-events Review and Eval runtimes, it registers **all33 explicit methods plus14 HEAD**. With Eval absent it preserves the initial14 methods plus6 HEAD when Review exists; with both runtimes absent only7 repository-backed methods plus4 HEAD register. Eval-only composition registers26 methods. No daemon/application mount or whole Skills Lab certificate is claimed.

`route-inventory.json` records each source method/template/handler/coordinate, source hash and availability. Inventory is distinct from implementation. Original source is read-only revision `1f2ef5417569cd885d4768c34f10deca770c4b6d`; source material was obtained with read-only git show, not Rust execution. `source-cases.json` records the one completed original pure golden-tag case; original matrix shape/cancellation cases link to the concrete runtime owner tests; their assertions are not counted twice as HTTP completion. Original Review/Eval runtime cases stay in that owner's ledger, without duplicated completion claims here.

## Concrete dependencies and registration

`New(Options)` requires actual same-store state, RoleChecker, GrantsRepo, GoldenTasksRepo, MatricesRepo, EvalsRepo and host Resolve/Guard. Optional `Review *skillreview.Runtime` must use that same Store. Optional `Eval *skilleval.Runtime` requires the exact same Store and explicit same `Events *events.Bus`; configured Review must also match those Events. No request effect is implemented by an injected callback. Resolve is the host's actual credential resolver; Guard is its actual managed/read-only policy. Review routes delegate to the existing real Runtime's Start/List/Get/Cancel/Delete/Retry/Apply. Concrete Eval routes delegate to actual Runtime methods for run/cancel/promote/scoring/settings/source enumeration/matrix writes; absence leaves them unregistered, with no placeholder success.

`HTTPBindings()` returns the whole immutable source inventory. `ActiveBindings()` and `Handles()` include only concrete operations. HEAD suppresses bodies while retaining length/status. Source method mismatch yields405/Allow; pending distinct paths yield404 and Handles=false. An unavailable method on an already registered path, such as matrix POST while GET exists, yields405 with only the available methods.

Golden routes use the actual repository and source role/lookup order, trim only the request name, retain prompt/repository bytes, dedupe exact tags in first-seen order, and default repo_key to workspace only when absent/blank. Create rejects blank name/prompt, while source Update permits them. Golden query uses shared sourceform decoding: last repo_key wins, semicolon/invalid percent remain literal, invalid UTF8 uses source lossy grouping. A real semantic regression exposed net/url.ParseQuery's stricter semicolon rejection before the shared decoder correction.

Matrix GET assembles actual cell rows, requires the exact expected nonzero cell count and no running cell before lazy settlement, propagates dimensions/composite/best/proof, and settles all-done→done, otherwise error. It preserves source read-view-only best effort: failed cell reads become empty cells, and failed status writes still produce the derived response status without pretending the DB changed. Matrix cancellation is deliberately not substituted with this permissive read path; source cancellation propagates real cell read and cancellation-write failures through the actual Eval Runtime.

## Extraction and authorization

The adapter consumes `skillmodel.SchemaFor[T]` through shared httpjson extraction, then `DecodeJSON[T]`. It does not run a standard JSON syntax precheck. Early typed duplicate errors survive malformed later input. Existing source DTO default/null/number handling and model Marshal preserve typed output order and floating-point kinds.

Authentication/MCP restriction and known source Admin credential classes precede managed policy, scope and feature admission. Host managed policy precedes scope errors. All current families use SkillEval:View for reads and Edit for writes, with promote always Admin and settings PUT Admin / other methods View, matching the source policy. Typed body/path extraction follows central admission and precedes source workspace role checks. Source u64-sized macOS usize retry indices accept the full width; overflow produces a typed path rejection. Root must supply the existing real managed policy in a future host adapter; a no-op Guard in a private root-only fixture is not production authorization proof.

## Verification

Tests first: missing goldenInput/Options/New/HTTPBindings compile RED was observed with the test outside the normal graph. First private Golden CRUD gate passed1.650s. A supplemental source-form semicolon test then failed semantically in1.227s before correction. Fixture-only construction mistakes (wrong PreSpawnHook type and wrong private Library path) were corrected; those are not product regression evidence. No provider/process was launched.

Final bounded command:

```
GOMAXPROCS=2 ./dev/go test -p 2 -race -tags sqlite_fts5 \
  -coverprofile=reports/local/skillshttp-private.cover \
  ./internal/skillshttp -count=1 -timeout=30s
```

PASS, **3.036s /83.6% statement coverage**. Includes source inventory reconciliation, actual private SQLite golden CRUD/repo/tag/default semantics, extraction-vs-role and central-guard-vs-scope precedence, source form controls, matrix exact-cardinality/running/terminal/read-error/status-write-error behavior, foreign-store rejection and immutable inventory copies. The actual typed Review Runtime handles a private SKILL.md static review through HTTP with real repository/events; its runner is already closed and a PreSpawn hook panics on any attempted provider, while the test verifies zero session rows. It checks completion/Get/Delete, source full-width retry lookup versus overflow, and Admin credential denial before malformed Apply JSON. It does not execute an agent/fixer success path.

The source hash inventory and Go snapshot accompany this checkpoint. No external CLI/provider/native/Git operation was executed by the tests; read-only git show was used only for source inventory. No global command/API completion count advances from this leaf checkpoint.

## Root integration seam

A later daemon helper must construct these options from its actual shared owners, resolve auth through the current app, apply actual managed credential policy, and own HTTP admission/cancellation/join before Store/session/runtime teardown. The leaf borrows dependencies and does not close them. Use only ActiveBindings for mounting. The host may pass the actual shared Eval Runtime and Events. Close/join HTTP first, then Eval, before borrowed scorer/Proof/manager/Turns/Events/Store. The stateless scorer has no Close method. No generic effect callbacks or unavailable200 are permitted.

## Method-router layer correction

Independent review found that unsupported methods on an active path returned405 before source protected route layers authenticated them. Exact private daemon overlay RED1.272s (reviewer receipt) showed unauthenticated PUT on the active golden collection yielded405 instead of401. The fallback now invokes the same actual authentication/credential/scope/feature path with the **original request method and matched template**, then returns405 only when authorized. It does not classify a PUT using a neighboring GET, decode its body, execute a nonexistent operation or run a workspace handler. A new normal leaf control proves View-only→403 SkillEval:Edit, Edit→405, and unauthenticated→401. The unchanged independent daemon overlay plus that control passed in the focused gate: skillshttp1.642s /daemon2.571s. The preceding83.6% measurement belongs to the earlier complete private package gate; it was not remeasured by this targeted correction. Inventory/availability and pending Eval methods are unchanged.

## Concrete Eval HTTP extension

The remaining19 inventoried methods now delegate to the real Eval runtime. Query extraction precedes workspace roles, including malformed/duplicate u32 limits even on the legacy full-list path. Summary mode uses actual keyset repository rows; promote-gate preserves last-wins map-query semantics. Settings JSON extraction precedes root/human gates, while central Admin credential policy still precedes extraction. Proof objects retain their ordered source JSON representation. Matrix reads forward to the shared runtime `MatrixView`, avoiding divergent settlement logic.

Tests first observed missing Eval/Events options. A later semantic path regression proved two invalid captured segments reported the second field; the matcher now retains the first error, preserving source ordered capture extraction. Initial test assumptions about retry ordering and malformed JSON were corrected against source: running evaluation conflict precedes index lookup; malformed syntax is400 while typed null is422. Both additional distinctions remain asserted.

Private fixtures use real SQLite, Eval/Review runtimes, Proof, resolver/library, event bus, and manager/turn owners. The orchestrator is closed, Git points to a private nonexistent binary, and any provider spawn panics. Tests exercise actual invalid-target worker settlement, rating/approval/regression persistence, proof values, retry width, matrix cells/cancel failures, auth/extractor order and conditional route availability. No provider, Git, native process or daemon mount is exercised. Full overlay package race passed4.691s. After promotion and formatting, the normal-graph command `GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/skillshttp -count=1 -timeout=90s` passed4.657s, exit0 (`/tmp/otto-skillshttp-eval-normal-final.log`). This does not certify the runtime owner's96-group/413-assertion ledger or successful provider execution.
