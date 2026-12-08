# Browser host/service and primary lifecycle plan

Planning only; tree adapter frozen, CSS deferred, production HTMLParser unchanged. No app mount, root files, dependencies, source rows/oracles or assertion certification change. Source revision1f2ef5417569cd885d4768c34f10deca770c4b6d. Exact source files/cases/assertion hashes and proposed phase ownership are in `docs/plans/browser-host-plan.json`, derived from the existing309-case inventory without changing it.

## Order and boundaries

1. Real credential service + source login throttle, route validation and pure prompt/note helpers; tests first with actual temporary Store and private SecretStore fixtures.
2. Reader/tabs/annotations/credentials HTTP adapter using actual repositories, events, actor resolver, central guard/workspace roles, netguard and existing HTMLParser/PlainReader. Actual page/query requires the existing prebuilt parser dependency; no Rust compilation during regular tests and no inexact Go fallback. Root alone runs explicit prebuilt-parser gates. Fallback login returns the source Unavailable error, never logged_in success.
3. Lazy engine handle and actual Lightpanda discovery/process/CDP implementation. Private process/WS fixtures prove behavior; actual Lightpanda/native checks remain root-owned. Reader fallback remains functional when discovery or startup fails. This phase is necessary before claiming real primary/login parity.
4. Actual session input/summary/vault host bridges, then independently scoped remote live Chromium/WS/proxy/native work. Do not register pretend live/proxy/summary endpoints to make the module look complete. All twenty reader/credential API bindings remain obligations, even when implementation is staged.

Suggested ownership: `internal/browser/{credentials_service,login_throttle,host_service,validation,prompts,engine_handle,lightpanda,cdp}.go` and tests, and new `internal/browserhttp/**`. Existing raw repositories/fetch/cache/parser remain actual dependencies; do not duplicate SQL/auth/secret storage. Root retains daemon mount/application/manifests. No primary process is spawned by constructing the HTTP adapter.

## Required typed seams

```go
// Existing Page/MatchedNode fields remain source wire compatible.
type Reader interface {
    PageShared(context.Context, string, string, bool) (Page, error)
    QueryShared(context.Context, string, string, string, bool) ([]MatchedNode,error)
    Login(context.Context,string,string,string) (LoginResult,error)
}
type LoginResult struct { LoggedIn bool `json:"logged_in"`; Engine string `json:"engine"` }

// Secret store and DAO are real, required, borrowed dependencies.
NewCredentialService(*CredentialsRepo, secrets.SecretStore) (*CredentialService,error)
Create(ctx, workspace string, req CreateCredentialRequest) (Credential,error)
Update(ctx, id string, req PatchCredentialRequest) (Credential,error)
Delete(ctx, id string) error
Reveal(ctx, id string, confirm bool) (string,error)
// Caller must have performed human + loaded-row workspace authorization before Reveal.
// Login orchestration additionally requires Guard, Reader, throttle and workspace.

// HTTP actor/central admission mirrors existing feature adapters.
type Policy interface {
    Authorize(*http.Request, auth.Context, string) error
    Workspace(context.Context, auth.Context, string, auth.Role) error
}
type HTTPOptions struct {
    Store *state.Store
    Secrets secrets.SecretStore
    Events *events.Bus
    Resolve func(*http.Request)(auth.Context,error)
    Policy Policy
    Reader Reader
    Parser sqlast.HTMLParser
    Guard *netguard.Guard
    // Real later bridges, required before their route group is registered.
    Sessions SessionBridge
    Summary SummaryBridge
    Vault VaultBridge
    Live TabLiveCloser
}
```

These are proposed APIs, not physical implementations. Separate route-group constructors permit an honest staged adapter; absent bridge groups remain explicit pending bindings, not success/error stubs masquerading as implemented routes. New HTTP construction must reject nil required dependencies. Root must approve any final signature adjustment before composition. Actor and policy are trusted host inputs, never body booleans. Policy.Authorize must invoke actual shared feature/managed admission; adapter additionally enforces resource workspace/ownership in source order. Credential service cannot authorize by itself, and its cleartext API must stay internal to the human-reveal/login adapter.

`SessionBridge` must expose actual session Get plus owner/admin check and `HumanInput(session,user,false,true,bytes)` preserving source submitted newline and attribution, not generic command execution. Summary bridge must expose real one-turn session runner with cancellation-arm/kill ownership and actual provider/workspace resolution. Vault bridge must expose actual WriteNote(workspace,vaultID,path,content,nil); no filesystem substitute. A real TabLiveCloser closes an already-started session on tab deletion; absence before live is implemented is tracked as a missing cross-feature effect, never falsely acknowledged closed.

## Exact twenty reader/credential bindings

Every path below is under `/api/v1`. JSON successes default200 (not invented201); delete successes204; send/ask200 with no invented JSON response. Tabs/annotations list GET require Browser View + workspace Viewer; every other binding requires Browser Edit + workspace Editor. Flat IDs load first, then authorize the loaded workspace. Failure to load is source NotFound, not generic workspace denial.

| Method | Path | Behavior / dependency |
|---|---|---|
| GET,POST | `/workspaces/{wid}/browser/tabs` | list rows; create trimmed validated URL, default reader/emptytitle, BrowserTabUpdated event |
| PATCH,DELETE | `/browser/tabs/{id}` | loaded-row IDOR; patch validation/render completes before writes; delete row then close existing live session,204 |
| GET | `/workspaces/{wid}/browser/page` | role, URL netguard, shared scoped reader; six fields url/title/markdown/html/engine/degraded |
| GET | `/workspaces/{wid}/browser/query` | role,512-Unicode-character selector check/parser BEFORE URL guard/navigation, then shared reader; `{matches:[{selector,outer_html,text}]}` |
| GET,POST | `/workspaces/{wid}/browser/annotations` | optional exact URL filter; create validates nonblank URL/selector and selector length only, same-workspace optional tab, defaultyellow, BrowserAnnotationAdded |
| PATCH,DELETE | `/browser/annotations/{id}` | loaded-row role; comment-only patch, no invented updated event; delete204 |
| POST | `/workspaces/{wid}/browser/annotations/{id}/send` | annotation+session same workspace, session owner/admin, fenced context+newline through actual HumanInput |
| POST | `/workspaces/{wid}/browser/ask` | text trim/max8000, marks max20, URL parse but no fetch/netguard; all marks/session same workspace; actual HumanInput |
| POST | `/workspaces/{wid}/browser/summarize` | actual page, workspace provider,30000char markdown cap, nonce fence, ephemeral owned dir/real turn, cancel kills armed session, trimmed summary+engine/degraded |
| POST | `/workspaces/{wid}/browser/vault-save` | real WriteNote; supplied summary bypasses fetch but URL parses; otherwise guarded page capped30000chars; source frontmatter/neutralization/note path |
| GET,POST | `/workspaces/{wid}/browser/credentials` | Editor even list; list never reads secrets; create secret-first then row |
| PATCH,DELETE | `/browser/credentials/{id}` | loaded workspace; rotate same ref before row update, no rollback; delete secret best effort then DB |
| POST | `/browser/credentials/{id}/reveal` | human credential floor before row lookup, Editor+confirmtrue, secret only here, best-effort last_used |
| POST | `/workspaces/{wid}/browser/login` | Editor, normalize domain/rate-limit, first enabled exact-domain credential, secret resolution, netguard, primary-only login; response no password/username |

HEAD/405/404/Allow, source Axum path UTF-8/query/form/Serde duplicate/unknown/sequence semantics need actual HTTP tests using existing httpjson/serdejson helpers. Do not use encoding/json permissiveness or guessed route normalization. Shared central auth rejects MCP-only and share/OTP tokens; managed credentials cannot use Secret-class reveal even when owner is root. Browser Edit and workspace role are additional axes. Root-withheld writes/actual request context must follow existing central policy rather than trusting root actor flags. Live root WS/proxy self-authentication is separate, not passed through the ordinary API actor assumptions.

Source route quirks: include_html suppresses only literal `0`/`false`, fresh only literal `1`/`true`; case/empty alternatives keep source defaults. Tab URL accepts about:blank plus http(s), max8192Unicode characters; reader navigation still netguard-checks about:blank and may reject it. Title whitespace collapses then caps300Unicode chars. New URL reader navigation always checks netguard even when a nonblank supplied title avoids fetch; live mode stores shape-valid URL without reader fetch. Blank supplied title becomes absent. Validation/render finishes before SetMode/UpdateNav, but the two DB writes are not transactionally merged in source—do not invent atomicity. Annotation creation does not parse CSS or URL syntax beyond blank/length checks and keeps original strings.

## Credential and throttle contracts

Source `routes/browser.rs:1647..1928` / state browser_credentials.rs:

- Create normalize_domain (Unicode trim, all trailingdots, ASCII lowercase), username trim, require domain/username/password nonempty. Whitespace password is valid. Generate ID/ref `browser-cred-{id}`; Put secret first; on row failure best-effort Delete this new ref and return original row error. Never reveal cleanup error or secret.
- Patch loads row/role first. Optional nonempty password Put replaces SAME ref before raw DAO update. Username patch is not trimmed/revalidated. If row conflicts after Put, rotated secret remains; source does not rollback. All list/ordinary patch responses omit password; patch without password performs no secret read/write.
- Delete loads/role; Delete secret warning-only; raw row delete determines result. Reveal enforces human before lookup, Editor then confirmtrue; missing secret NotFound; TouchLastUsed best-effort only after actual Get success. Logging only credential ID, never secret/user/domain for reveal. Do not add a new persistent audit event source did not emit.
- Login executable order differs from its prose comment: workspaceEditor -> normalize/nonblank -> throttle -> List -> exact domain equality -> first agent-enabled row in domain/username ordered list -> Get secret -> `https://{domain}/` netguard -> primary Login. Disabled is403; absent404; missing secret404. Touch only successful engine result including logged_infalse. Source logs domain/result/engine, never resolved username/password.
- Process-global throttle3attempts/domain/60s; prune timestamps with age>=60s; rejected attempts not recorded; max10000live domains fails closed for new domain. Rejected response429 `{code:"too_many_requests",message:"too many browser_login attempts for this domain; try again shortly"}` + Retry-After60. Domain normalization precedes charging; nonexistent/disabled/missing-secret requests consume attempt once past throttle. Use injected monotonic clock in tests, not sleep.
- Service.Login always invalidates cached host after outcome, primary only, no read retry/denylist fallback. Plain fallback returns exact source unsupported login Unavailable. It cannot claim persisted login cookies: source CDP login uses a disposable isolated context which is disposed immediately.

## Primary process/CDP and engine handle

`NewEngineHandle(EngineHandleOptions{ConfiguredBinary,DataDir,Parser,Guard,Cache,...})` is cheap and owns neither borrowed Parser nor Store. Default production factory performs actual locate/start. Private injected executable/WS transport and clock seams are allowed only for real fixtures, not canned engine success. `PageShared/QueryShared/Login` acquire an engine lease under the slot mutex; increment in-flight/touch while lock held, release touch/decrement. First use or after idle constructs actual primary+fallback sharing the same PageCache. No Lightpanda binary/start failure produces fallback primary+fallback. Fallback-only handles have no idle timer. Sidecar handles check idle every60s; stop at>=15min only in-flight0, disarm under slot mutex; racing start re-arms. Cache survives stop/restart, parser is borrowed; Close cancels/joins owned operations/timers/processes and does not close replacements by key or borrowed parser/cache/store. Close waits leases safely; no stop during render/login. Test pinned fixture services are not idle-stopped.

Discovery source: explicit trimmed nonblank path authoritative and is_file-only (not executable proof); bad explicit path prevents PATH fallback. Otherwise `which lightpanda`, then `/usr/local/bin`, `/opt/homebrew/bin`, home `.local/bin`, home `Library/Application Support/Otto/bin`. Environment/home/path must be injectable so private tests never inspect/start user's binary. Spawn `lightpanda serve --host 127.0.0.1 --port <allocated>` append stdout/stderr to owned data-dir lightpanda.log. Bind0/drop accepted source port race is explicit; readiness requires TCP plus real WS handshake,20s total/200ms polling/2s handshake. Failed startup kills/reaps child, source error Unavailable then autodetect fallback. Supervisor unexpectedexit restart500ms exponential cap30s/resethealthy, same port; failed-ready restart kill/reap. Source lock-await lifecycle must not be blindly copied into Go deadlocks; ownership and shutdown cancellation must be tested. Log cap4MiB: rotate-onspawn .log.1; every600s copy-truncate same inode while appending, preserving source log behavior only within owned directory. Close terminates child, waits5s then kill/reap, joins supervisor/rotator; no process group or unrelated PID killing.

CDP uses correlated numeric request IDs, pending call cancellation/removal, WS reader/event dispatcher;30s connect/call budgets plus one absolute30s navigate/snapshot/login flow. Per read create fresh browser context, target about:blank, attach(flatten), Page.enable, guard Fetch.enable, navigate and event pump concurrently, settled location.href recheck, evaluate outerHTML,2MiB cap; cleanup target/context/client on every path. Source read only may fall back to default context on protocol refusal of createBrowserContext; login NEVER does. Fetch.enable protocol refusal latches unusable primary and returns Unavailable -> existing guarded fallback; transport failures do not masquerade as unsupported. Every paused request checks netguard (origin cache per navigation), then continue/fail; no interceptor-free production mode. Residual source DNS behavior is check-time validation, engine resolves independently, not DNS-pinned. Non-http(s) source request handling remains exact source `request_allowed`, not invented blanket denial.

Login JS must preserve exact source origin/form-action HTTPS guard, safe JSON-string interpolation, username/password fill/input/change/submit behavior and heuristic. Wrong settled site/form action/no password field produce exact Nav strings; engine protocol JS errors are sanitized so secrets cannot escape. After submit pump best-effort5s but blockeddocument is hard failure; password field absence yields logged_in heuristic. Dispose isolated context even on failure/cancel and invalidate cache host regardless outcome. No fake shared-cookie persistence/login success.

## Deferred exact surfaces and gates

Remote live is a separate real Chromium runtime:10REST method bindings plus root `/ws/browser/{tab_id}/live`; source owner/admin/root404 privacy, five-second grant rechecks, bearer subprotocol/no querytoken, share/MCP refusal, managed/capability floors, controllers/approvals/input/network isolation/screenshots/installation/log/process burst safeguards. Native childwebview source apps/desktop/src-tauri/browser.rs remains desktop owner responsibility; reader/HTTP must not emulate it. Root `/browser/proxy` plus API proxy-ticket needs one-use32randombyte ticket,60s/1024cap URLbinding, CSP opaque sandbox and guarded bounded actual fetch/picker; not included in ordinary reader HTTP readiness. Summary/session/vault are real bridge obligations, not optional parity exclusions.

Tests close exact case/assertion IDs, preserving original inputs/predicates and adding source-derived failure-order side-effect tests. Existing309-case ledger stays conservative until each destination assertion/evidence is recorded. Gate groups in JSON: raw DAO/domain; reader/cache/fallback; primaryCDP/process; HTTP/security/prompts/throttle; proxy; remote live; native; UI/E2E. None is certified by grouped test totals. Required next REDs: secret-first rollback/rotation-conflict/best-effort delete/reveal no read without consent; missing/disabled/rate-limit order; loaded-row crossworkspace; failed nav leaves row unchanged; selector failure zeroHTTP; feature/share/managed guard no secret side effects; actual private HTTP->existing prebuilt parser outputs; leased idle stop/restart/cache/Close races; WS interception/context disposal/cancel/secret error hygiene. Root runs actual engine fixtures and integration mount only after independent review, without recompiling source helpers for routine gates.
