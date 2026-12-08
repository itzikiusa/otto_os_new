# Pure Go parser path: proposed, no implementation switch

User steering: remove Rust compilation from regular app build. Freeze existing HTMLParser interface and161actual-source vectors; no additional Rust/module/helper reliance is proposed. Current161green helper path remains the behavioral reference until a Go implementation passes the unchanged corpus and independent review. Regular Go validation should eventually run the frozen vectors directly, without building or invoking a helper.

## Measured gaps, not library assumptions

The rejected x/net/html0.61.0/cascadia1.3.5 candidate and its original assertions remain test-only. It already matches initial20 extraction outputs and many85extra values; differences identify concrete work:

- scraper document.select uses ego_tree allocation order, not DOM traversal (foster parenting). Reordering only the known fixture would be false. Need an actual creation-order record including implicit elements, formatting reconstruction/adoption clones and detached nodes filtered by source parent condition.
- scraper's TreeSink ignores MathML annotation-xml integration flags, whereas x/net/html's standard HTML integration places children differently. Need an explicit source-compatible tree-builder option, not post-hoc tag-specific node moves.
- x/net/html Parse rejects open-element depth>512, while original source extractor explicitly tests5000nested divs. Its walkers stop at256, not its tree construction. This must be tested before adopting the Go base; no silent512source restriction or ignored parse error.
- Cascadia syntax, matching and diagnostics differ: source :is/:where/:scope/relative :has/namespace/forgiving lists, unsupported non-tree pseudos, token/prefix/name-carrying exact errors. A cascadia error-string replacement or selector allowlist cannot preserve this.

## Proposed disjoint Go work

1. **HTML tree builder adapter:** provenance-pin current official x/net/html source in a Browser-only package (coordinator approval required before vendoring). Keep upstream HTML5 algorithm; minimal source-compatibility extensions expose creation observer/sequence and explicit source TreeSink integration behavior. All Node construction paths, not only addChild, must participate: addElement/implied html-head-body, addChild, formatting reconstruction and adoption cloning. Latest public API has no creation observer; a tiny wrapper cannot recover this information from the final tree. Record source version/checksum/license and exact reviewed patches. No global dependency replacement or network policy change.

   The Browser-only depth behavior must match source5000test with size/cancellation/allocation measurements and source capped walkers, not globally weaken x/net users. Add context cancellation checks at parser progress points so PlainReader.Close can cancel/join parsing without a leaked goroutine. Root review required for the exact limits/patch; do not invent a new accepted-input cap.

2. **CSS syntax/matcher port:** a Go source-grounded tokenizer, typed selector AST and parser for the **full scraper-supported grammar**, using CSS Syntax algorithms and source selectors flags rather than library success assumptions. Token values preserve CSS escapes, comments, Unicode, numeric/int flags, strings and block structure so source Debug payloads are produced at the actual error site. Match tree-structural/attribute/namespace/combinators; :not/:is/:where forgiving rules; :has relative selectors; root/scope; nth family. Unsupported non-tree pseudo classes/elements reject with source payloads. No regex-based token approximation, fixture lookup or restricted selector subset. Existing cascadia may serve as a second development comparator for overlap, not source authority or production fallback.

   Keep matching in a separate package over the agreed tree Node, with pure `Parse(selector)(Selector,error)` and `Matches(node,scope)` API. Source error structs retain exact variant/token data until presentation. The161oracles already cover baseline+extra CSS; expand source-derived microcases to exercise every token/error kind and matching path before certification. Root owns any optional one-time source-oracle capture; it is not part of regular app build or release startup.

3. **Reuse working Go extraction walks/serializer:** promote only after tree/parser adapters pass. Current candidate implements source depth-limited readability/markdown/title and bounded outer/text serialization, including sorted attributes, source escaping, no extra pre newline,500matches/16KiBmarker/nominal1MiBovershoot. Query results enumerate recorded allocation order and source parent predicate. Preserve every byte-level expected value.

4. **Required interface implementation:** new `GoHTMLParser` implements current `sqlast.HTMLParser` (or later move unchanged neutral types/interface to a Go-only htmlsyntax leaf after root review). It returns the same typed extraction/matches/HTMLSelectorError, with cancellation/infrastructure identities intact. `NewParserExtractor` and PlainReader need no approximation switch. A later mechanical neutral-interface move avoids naming a Go HTML implementation sqlast, but does not justify behavior changes.

## Reviewable gates and switch criteria

- Preserve original failed candidate run plus all161unchanged actual-source rows (20+85+56). Run every field, acceptance, exact error, match order and byte cap against Go in normal tests.
- Add original7extractor source cases including5000depth; additional foster/adoption/implied/template/foreign cases and complete CSS grammar paths. Compare actual source only for newly captured development vectors, never normalize errors or drop unsupported inputs.
- Bounded race, cancellation/Close join and allocation measurements. Input limits must match caller source rules (2MiBnetwork page/512charHTTP selector only at those layers); standalone pure helpers must not silently inherit HTTP route restrictions.
- Independent review of tree observer coverage and CSS grammar/default flags, not just green counts. Only after proof should root switch the composition default and remove HTML Rust/helper build dependency; until then the current interface stays functional and no mount falsely claims pure-Go equality.

This is a substantial but isolated parser port, not a quick cascadia compatibility shim. No vendoring, new dependency, parser production change or build-system switch was made by this proposal. Root retains module/build ownership and decides disjoint owners after review. Raw state repository completion can proceed independently now.
