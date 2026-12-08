# Goal Loops HTTP host composition

`NewGoalHTTP(GoalHTTPOptions{Service:*GoalService,Budget:*budget.Service,Resolve,Policy})` returns an actual http.Handler. Dependencies must be initialized, concrete and same selected Store; typed-nil policies are rejected. `NewGoalHTTPPolicy(store,guard)` delegates the real workspace RoleChecker and the host's credential/read-only guard. It applies the credential context, host guard then share scope. Source `policy.rs899–908` expressly exempts Goal Loops from feature capability grants: there is no invented GoalLoops or ScheduledTasks grant. Every source handler still checks workspace Viewer/Editor.

Exact source inventory is11 templates and14 explicit method bindings:3 GET,9 POST,1 PATCH,1 DELETE; Axum supplies3 HEAD. Earlier planning text counted15 explicit methods; that was a counting error, not an additional source endpoint. Scheduled Tasks12 plus Goal Loops14 gives26 explicit bindings across both routers.

Templates under `/api/v1`:

* `/workspaces/{id}/goal-loops`: GET/HEAD/POST
* `/workspaces/{id}/goal-loops/define`: POST
* `/goal-loops/{id}`: GET/HEAD/PATCH/DELETE
* `/goal-loops/{id}/start`, `/pause`, `/resume`, `/stop`: POST each
* `/goal-loops/{id}/criteria/{criterion}/verify`: POST
* `/goal-loops/{id}/questions/{question}/answer`: POST
* `/goal-loops/{id}/iterations/{idx}/agents/{agent}/retry`: POST
* `/goal-loops/{id}/iterations/{idx}`: GET/HEAD

Create uses actual SQLite and optional real autostart; it persists the row before the source budget check, so an autostart budget error leaves a Draft. Define uses the real owned managed definer turn and parses a typed draft without creating a loop. Start/Resume/Define consult the actual shared budget.Service, including source malformed-settings fail closed. No BudgetChecker callback can fake production success. Research creation replaces the reserved report criterion with exact `test -s findings.md`. Definition/config/limit validation and source error order are retained.

All mutating row decisions share the service's per-loop operation lock with retry/approval/controller retirement; private Locked delegates prevent acquiring that same nonrecursive lock twice. Config changes belong to the creator/admin/root; unchanged full-form config is not a change. Entire candidates are validated before writing any setting. Human verification/answers reject managed credentials, require an idle registry and store the authenticated person's identity, exact criterion revision, trimmed evidence and current Chrono timestamp. Question answers reset repeated-failure tracking atomically through the existing DAO.

Source quirks retained: no general repo path confinement is added; autostart failures preserve created Draft rows; Delete stops best-effort and keeps working files; exhausted Resume is allowed by the route but actual core terminal logic refuses revival (it may provision the work directory first); bodyless lifecycle/retry/delete accepts no JSON extractor. HTTP extractor order, raw typed DTOs,2MiB limit,400 syntax vs422 data failures, tuple u32/usize diagnostics, source form bool parsing/duplicates, strict trailing slash/method behavior and HEAD lengths reuse shared existing mechanisms. There is no additional JSON parser.

The handler's accepted state operation uses its admitted context all the way through PATCH; an actual controlled writer-pool regression proved that the original request context let a waiting write commit after Close. That semantic RED was fixed and retained. Root's daemon wrapper must still fence/cancel/join HTTP requests before extraction (including blocked body reads/policy calls) before closing GoalService/GoalRoles and borrowed dependencies. This leaf does not mutate application.go or activate background tasks.

Focused HTTP+ownership tests passed automation3.450s/budget1.681s after missing-API RED and the two semantic repairs. Root complete controller private PTY/actual Proof gate passed9.809s before the private Locked delegation extraction. Subsequent unchanged original fixtures plus actual HTTP Define/autostart/research verification passed the root three-fixture gate16.672s (`reports/local/goal-controller-http-actual-private-pty-proof.log`), after the biased cancellation selection repair. Full default automation27.622s/budget1.958s preceded that narrow repair; selected service/retry/HTTP/selection tests afterward passed6.128s, and the separate production build exited0. No external agent, user profile, real channel or root daemon was executed by the worker. Independent review, root daemon composition, all remaining source runtime/scale and UI/browser gates remain pending; no whole-feature parity rating is claimed.
