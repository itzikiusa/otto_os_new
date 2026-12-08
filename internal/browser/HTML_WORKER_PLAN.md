# Pure HTML dependency worker proposal (awaiting coordinator approval)

The actual 105-row source differential rejects the Go parser candidate as the production dependency. Preserve all candidate tests and outputs; no selector allowlist or fixture-specific tree rewrites. `extract.go` remains an uncomposed candidate until the replacement is wired. Reader/service/cache/network remains Go.

Evidence: initial20 match all HTML/title/readability/markdown and accepted-query bytes; empty/`[` CSS error text differs. Expanded85 exposes source `Html::select` iteration over `ego_tree.nodes()` allocation order, not final DOM order (`html-foster`); scraper's TreeSink does not implement the annotation-xml integration-point flag (`html-math-integration`), unlike x/net/html. Cascadia also differs in source acceptance and exact debug errors (`:is`,`:where`,`:scope`,relative`:has`,namespace,forgiving strings and unsupported non-tree pseudos). Concrete candidate RED logs remain `/tmp/otto-browser-extra-candidate-red.log`. Serializer discrepancies in sorted attrs, escaped attribute angle brackets and pre newline were independently fixed from observed REDs; those do not fix parser equivalence.

## Scope and module

Add **one** pure `support/sql-ast/src/browser_html.rs` module to the existing support executable; coordinator owns main.rs/Cargo manifest/protocol changes. No original Otto daemon/crates linked, no HTTP/CDP/browser subprocess/agent/policy/auth/business callbacks. The module accepts only UTF8 HTML/CSS strings; it has no URL, file path, executable path, credential, filesystem, clock or network input and performs no I/O. It delegates actual tree construction/selection/serialization to root-pinned official scraper/ego-tree/html5ever. Copy exact source extract.rs walks + title/select/capped helpers with source/slice provenance; narrowly substitute module DTO/error wrappers. Preserve raw strings, source Unicode trimming, source Debug error text, tree allocation iteration, template fragment traversal, output-cap quirks and all105goldens. No new parser clone, cached canned output or Rust daemon proxy.

Root verifies latest stable upstream versions before manifest changes, as with SQL/regex dependencies. The source oracle is pinned to scraper0.27.0/ego-tree0.11.0/html5ever0.39.0; changing dependencies requires actual105-row differential, never an assumption that latest is behavior-equivalent.

## Four operations

Reuse protocol2 control header `{protocol:2,id:nonzero,op:...}` (exact three keys). All four operations carry a chunked UTF8 JSON body after that header; strict structs reject duplicate/unknown/missing/wrong-type fields. Selector belongs in the chunked body rather than a control field, avoiding an artificial64KiB whole-selector limit. No business URL/context crosses this boundary.

| op | body | module result |
| --- | --- | --- |
| `html_extract` | `{html:string}` | `{title:string,readability:string,markdown:string,direct_markdown:string}`; the source title + readability + markdown(cleaned) passes, direct markdown retained for golden/test consumers. Go adds URL/raw HTML/degraded/engine. |
| `html_select` | `{html:string,selector:string}` | `{matches:[{selector,outer_html,text}],error:null}` or `{matches:null,error:string}`. Error is source `bad selector {selector:?}: {e:?}` without Go's `navigation failed:` wrapper; preserve empty result `[]`. |
| `html_check_selector` | `{selector:string}` | `{error:null}` or `{error:string}`. Exactly source check_selector: empty Unicode-trimmed text -> `selector is required`; otherwise `invalid CSS selector {selector:?}: {e:?}`. Do not conflate with select's distinct error wording. |
| `html_markdown` | `{html:string}` | `{text:string}` direct source html_to_markdown. |

Version every response using an explicit `html_parser_version` object (scraper/ego_tree/html5ever and wrapper schema=1) next to typed `html` result; no SQL parser version masquerading as HTML identity. Proposed Rust module seam `handle(op:&str,body:&[u8])->Result<HtmlResult,HtmlProtocolError>` with typed serializable enum variants. Main's ResultBody gains one Html variant and delegates serialization, preserving SQL/regex response shapes unchanged.

Keep syntax errors in successful protocol envelopes as typed result error fields (ordinary invalid selector must not kill the worker). Malformed envelopes/body, bad UTF8, impossible result shape and panic remain infrastructure errors; never successful empty matches or degraded fallback. Existing main catch_unwind suppresses panic output and exits on protocol/panic errors. Browser Go maps `HTMLSelectorError` to source EngineError::Navigation; parser startup/cancel/truncation/version mismatch must retain a distinct extraction failure rather than pretend valid HTML succeeded.

## Existing framing/lifecycle reuse

Inspected `support/sql-ast/src/main.rs` read_frame/read_chunks/ChunkWriter/write_response/parse_control/main and `internal/sqlast/{protocol,chunks,client,regex}.go`:

- control frames are BEu32 length, nonzero, max64KiB; body/result are successive <=64KiB chunks with zero-length terminator. Response control carries protocol/id/status; existing chunks stream serde serialization without accumulating an extra whole response buffer in Rust.
- Go client owns bounded queue, explicit request timeout/idle timeout, lazy child start+hello, serial ID matching, context cancellation, failure kill/reap and fresh-worker recovery. Close joins. Reuse this owner; do not add a second process supervisor in Browser.
- Extend Rust parse_control/body-op match/handle and Go DecodeRequest/exchange body dispatch additively. SQL/regex protocol golden tests must remain unchanged. Root owns those shared edits; a disjoint Go HTML adapter file can be delegated after API approval.
- Proposed Go adapter methods on existing Client: `ExtractHTML(ctx,html)(HTMLExtract,error)`, `SelectHTML(ctx,html,selector)([]HTMLMatch,error)`, `CheckHTMLSelector(ctx,selector)error`, `MarkdownHTML(ctx,html)(string,error)`. HTMLExtract/HTMLMatch live in sqlast (no browser import/cycle), `HTMLSelectorError{Message string}` denotes source syntax only. Browser owns small Extractor adapter converting these values and query error wrapping.

## Resource limits: preserve source bounds explicitly

Production reader pages are source-capped2MiB; selector route is capped512Unicodechars in its Go HTTP owner. The pure source helpers themselves have no additional total input/selector limit; **do not impose route limits on all private helper calls**. Source readability can expand `<br>` to `<br></br>` and markdown reparses it; its intermediate is not capped2MiB. Query is max500matches; per-outer cap16KiB plus UTF8 marker; aggregate stops after crossing nominal1MiB and can exceed by current outer HTML/marker. Source text helper may append a whole chunk before truncation. Preserve those concrete behaviors; no JSON/result cap that clips their bytes.

Per-chunk limits, bounded queues and explicit cancellation do not establish a hard cumulative allocation bound. Current SQL worker already buffers whole chunked requests; Go readResponse similarly buffers result. Proposed HTML module should reserve input reasonably, use bounded outer serializer, no duplicated parse trees beyond the source three sequential passes, and avoid recursive serialization of the parse tree. Parent request cancellation kills/reaps runaway work. Any desired hard whole-request/allocation limit must be separately approved and proven against source-derived size expansion, not silently called parity. No per-op body cap is proposed here because it would restrict public pure helpers/source queries beyond current source; Go production fetch cap remains enforced before normal use.

## Required RED/GREEN gates before replacement

1. Root-only latest dependency check and missing-module/API protocol RED; shared framing/strict-envelope/duplicate/version/truncated/cancel/queue/restart tests.
2. Run actual105 source rows byte-for-byte against real worker (all extraction fields, exact CSS diagnostics, match order/text/outer bytes); root captures any further inputs. Original goldens unchanged.
3. Deep/degenerated HTML + 2MiB source-size/serializer expansion + caps + cancelled pending operation + follow-up worker restart tests; allocation measurement on bounded fixtures, no unreviewed new source limit.
4. Browser adapter regression with required parser dependency; no optional success no-op and no fallback to the inexact Go candidate on infrastructure error. Freeze/review before host/network composition.

No Rust module implementation, main/protocol/manifest mutation or native execution was performed by the Browser owner in this proposal step.
