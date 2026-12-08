# Phase 2 reader/query and raw repositories (API proposal before production)

Current prerequisite: coordinator's actual latest worker161-row source differential PASS4.133s, unchanged goldens, reports/local/html-worker-161-source-diff.jsonl. Go reader/cache remains separate from pure HTML dependencies. No native/Lightpanda/live/HTTP mount is implied. The309-original-case ledger is still unmapped; differential vectors are additional concrete evidence, not blanket equivalents of original test inputs.

## Reader composition

Proposed owned `PlainReader` composes the **actual** `NewParserExtractor(required sqlast.HTMLParser)`, `NewFallback(guard,extractor)` and current `Service(fallback,fallback,sharedCache)`. Constructor:

```go
type PlainReaderOptions struct {
    Parser sqlast.HTMLParser // required, externally owned supervised worker
    Guard *netguard.Guard    // nil = actual default guard, never unguarded
    Cache *PageCache         // nil = new cache; caller may retain across lifetimes
}
func NewPlainReader(PlainReaderOptions) (*PlainReader,error)
func (*PlainReader) Page(ctx context.Context,url string)(Page,error)
func (*PlainReader) PageShared(ctx context.Context,workspace,url string,fresh bool)(Page,error)
func (*PlainReader) Query(ctx context.Context,url,selector string)([]MatchedNode,error)
func (*PlainReader) QueryShared(ctx context.Context,workspace,url,selector string,fresh bool)([]MatchedNode,error)
func (*PlainReader) Close() error
```

`PlainReader` explicitly reports fallback/degraded; it does not pretend Lightpanda discovery exists. It owns its guarded HTTP client's idle connections and an operation context/waitgroup: Close cancels/joins current requests then closes idle connections. Parser and sharedCache are borrowed and never closed/reset. Already closed operations fail explicitly. Context cancellation/worker errors never trigger a guessed HTML parser fallback.

The HTTP host will still own auth/workspace/capability and initial netguard preflight as in source. Leaf Page/Query assume caller preflight, and actual guarded transport protects dial/redirect hops. Tests must show an actual default guard blocks local peers and a private public-DNS/dial fixture performs HTTP -> Rust parser -> Page/Query; no fake fetch success. PlainReader therefore retains the same trusted-caller preflight contract as Service; default guarded actual transport independently rejects private initial addresses. No allow_local DTO.

Source Service.Query/QueryShared validates selector **before** any navigation, but uses parse_selector's `bad selector` wording rather than route check_selector's `selector is required`/`invalid CSS selector` wording. Keep that distinction: use the actual parser `SelectHTML(ctx,"",selector)` solely for exact pure grammar validation before fetch, then use current page/render cache and select actual settled HTML. This does an inexpensive extra empty-tree parse; it adds no network and imposes no unreviewed selector length limit. Future HTTP query route independently applies512Unicodechar source cap/check helper first. No fifth helper operation is needed.

Proposed required-dependency query facade (current Service constructor remains stable):

```go
func NewQueryService(service *Service, parser *ParserExtractor) (*QueryService,error)
func (q *QueryService) Query(ctx context.Context,url,selector string)([]MatchedNode,error)
func (q *QueryService) QueryShared(ctx context.Context,scope,url,selector string,fresh bool)([]MatchedNode,error)
```

The facade requires both dependencies once. PageShared caches rendering; different selectors share the same settled page, fresh uses source put/completion timestamp behavior. Only navigation performs HTTP; invalid selectors fail first. Existing policy/cache tests remain intact.

Source Engine query trait and Lightpanda/raw backend query remain for a later phase; daemon routes use Service QueryShared. Current Engine interface can stay unchanged until actual primary port. PlainReader is a concrete Phase2-only fallback composition, **not** the eventual autodetect lifecycle facade.

## State DTOs and DAO signatures

Own additive `internal/browser/{repository_types,tabs_repo,annotations_repo,credentials_repo}.go` and corresponding private SQLite tests. Reuse existing `state.Store` Reader/WithWrite; no migration edits, table invention or default profile discovery. Constructors require nonnil store and borrow it. IDs source-compatible generated through shared core ULID. All DB error contexts mirror source; unique credential constraint maps core.Conflict (including primary-ID uniqueness), other errors core.Internal and source missing-row behavior preserved.

Timestamps in these source DTOs are **String**, unlike Session Chrono fields: scan persisted created_at/last_used_at strings verbatim without an RFC3339 validation migration; new writes format Chrono UTC now through shared chronotime.RFC3339 (offset+00:00, AutoSi). `last_used_at` nullable. No passwords exist in Credential DTO or DAO.

```go
type Tab struct{ ID,WorkspaceID,URL,Title,Mode,CreatedAt string } // exact snake_case JSON
// Annotation includes nullable *string TabID, string URL/selector/excerpt/text/comment/color/created_at.
// Credential includes ID/workspace/domain/username/keychain_ref, bool allow_agent_use,
// string notes/created_at and *string last_used_at; explicit null, no omitempty.
func NewTabsRepo(*state.Store)(*TabsRepo,error)
func (*TabsRepo) Create(ctx context.Context,newTab NewTab)(Tab,error)
func (*TabsRepo) List(ctx context.Context,workspace string)([]Tab,error)
func (*TabsRepo) Get(ctx context.Context,id string)(Tab,bool,error)
func (*TabsRepo) UpdateNav(ctx context.Context,id,url,title string)error
func (*TabsRepo) SetMode(ctx context.Context,id,mode string)error
func (*TabsRepo) Delete(ctx context.Context,id string)error
func NewAnnotationsRepo(*state.Store)(*AnnotationsRepo,error)
func (*AnnotationsRepo) Create(ctx context.Context,newAnnotation NewAnnotation)(Annotation,error)
func (*AnnotationsRepo) Get(ctx context.Context,id string)(Annotation,bool,error)
func (*AnnotationsRepo) List(ctx context.Context,workspace string)([]Annotation,error)
func (*AnnotationsRepo) ListForURL(ctx context.Context,workspace,url string)([]Annotation,error)
func (*AnnotationsRepo) UpdateComment(ctx context.Context,id,comment string)error
func (*AnnotationsRepo) Delete(ctx context.Context,id string)error
func NewCredentialsRepo(*state.Store)(*CredentialsRepo,error)
func (*CredentialsRepo) Create(ctx context.Context,newCredential NewCredential)(Credential,error) // ID/ref caller supplied
func (*CredentialsRepo) Get(ctx context.Context,id string)(Credential,bool,error)
func (*CredentialsRepo) List(ctx context.Context,workspace string)([]Credential,error)
func (*CredentialsRepo) Update(ctx context.Context,id string,patch CredentialPatch)(Credential,error)
func (*CredentialsRepo) TouchLastUsed(ctx context.Context,id string)error
func (*CredentialsRepo) Delete(ctx context.Context,id string)error
func NormalizeDomain(raw string)string
func MatchDomain(host,domain string)bool
```

Tab Create defaults title empty/mode reader. Tab/annotation lists ORDER BY created_at only (do not invent tie-break ordering); credential list domain,username. Missing update/delete generally no-op as source SQL UPDATE/DELETE; credential Update first Get -> explicit NotFound. Annotation origin tab is optional hint; DAO does not assert ownership (host route does), marks remain keyed by workspace+URL and survive tab delete. No FK cascade added. DTO values preserve source null/default fields. Credential bool scan must preserve SQLite nonzero bool semantics (not assume database/sql Bool permits arbitrary integer). Credential normalization is Unicode trim + all trailing dot removal +ASCII lowercase; matching exact or dot-delimited subdomain, never PSL guessing.

Secrets/reveal/login throttling are **not** raw DAO responsibilities. Later host credential service must preserve secret-first create/cleanup, rotation in place, best-effort secret deletion, human reveal confirmation and per-domain throttle/allow_agent_use. No SecretStore fake is needed in this DAO phase.

## Concrete tests and assertion mapping

1. Tests first actual HTTP -> parser -> fallback extraction + query cache reuse; malformed selector request must result in zero HTTP hits. Query caps/UTF8 marker/aggregate overshoot remain actual worker outputs. Close cancels/joins actual trickle request and leaves borrowed parser/cache alive; no borrowed store/worker closure.
2. Port exact two source browser-state tests and credential CRUD/unique/workspace/domain cases with source inputs/assertions, plus persisted strings/NULL/bool/no-password projection. Private temporary state.Store only, never user DB. Validate source schema109/110 already present, no writes to immutable source/migrations.
3. Original pure extractor cases use their exact HTML/conditions in an actual-worker test, not inferred from differently shaped161vectors. Update per-assertion ledger entries only after actual result and exact destination condition/slice hashes; status authored-mapped awaiting independent review. Keep remaining source cases unmapped and report exact count, never broad feature score.

Later separate approval required: Lightpanda binary discovery/supervision/CDP/login/15minidle/leases; reader host HTTP/auth/events/session/vault/credentials; proxy root-ticket/CSP isolation; full remote Chromium/live; Wails native child ownership/IPC. Root mounts only once actual primary/fallback ownership and host auth are real. This proposal changes no production code.
