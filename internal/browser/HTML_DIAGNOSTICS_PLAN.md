# Latest CSS diagnostics compatibility proposal

Actual latest-production105row gate has exactly16 failures, all payload erasure:3UnexpectedToken,2ExpectedNamespace,11UnsupportedPseudoClassOrElement. All other observed extraction/title/readability/markdown, acceptance, tree order, match values and cap bytes passed. Original source outputs remain unchanged. This is scoped105 evidence, not proof of every possible selector.

## Where information is lost

Latest scraper0.29 uses cssparser0.38 and selectors0.41. This is not merely scraper's error conversion: cssparser0.38 BasicParseErrorKind::UnexpectedToken and ParseError remove token and source location entirely; selectors0.41 removes strings/tokens from its SelectorParseErrorKind variants. The source scraper0.27 conversion simply preserved those upstream payloads and derived Debug. Latest source comments explicitly say callers can recover tokens from source text, but public Parser methods expose no last-token accessor.

Public custom selectors::Parser hooks can preserve unsupported pseudo-class/element/function names directly, and namespace_for_prefix can record the prefix per parse. They cannot intercept built-in attribute-flags/nth parsing Basic errors. Post-error Parser.position is insufficient: cssparser::parse_nested_block and parse_until_before always consume to the block/comma delimiter while propagating the original error. Re-tokenizing at that position guesses a different token, so no input regex, nearest-token heuristic, fixture table or normalized expected message is proposed.

## Narrow diagnostics accessor on latest upstream + transparent parser hook

Proposal requiring coordinator dependency-patch approval: retain exact latest cssparser0.38 grammar/tokenizer, but expose its already-maintained cached token with a read-only method:

```rust
pub fn last_token(&self) -> &Token<'i> {
    &self.cached_token.token
}
```

No field mutation, parsing branch, grammar, state transition, tokenization or error-acceptance change. Pin official latest crate checksum plus an explicit reviewed tiny patch/provenance (coordinator owns dependency override/manifests; no registry-cache mutation). Do not access private memory via unsafe/layout tricks. An upstream public accessor release could replace the patch later after actual differential.

Why this can retain original Basic token: the public next* methods set cached_token to each returned token. Error-propagation cleanup (`parse_nested_block` lines1047–1081, `parse_until_before` lines987–1018 in cssparser0.38 parser.rs) advances raw Tokenizer, not cached_token. Fatal error returns through `?`; it does not call next* again. Thus the offending token survives those scans, even when tokenizer.position is at the closing delimiter. Forgiving-selector errors are ignored intentionally by upstream grammar; a subsequent fatal error updates the cache, while ignored earlier diagnostics must never escape.

Add a per-request SourceDiagnosticParser implementing latest selectors::parser::Parser with `Impl=scraper::selector::Simple`, same is/where/has flags and all remaining defaults as latest scraper. Custom Error records owned unsupported name from parse_non_ts_pseudo_class/functional/pseudo-element hooks; namespace_for_prefix stores the current attempted prefix in request-local RefCell and returns None exactly as upstream. Matching remains latest scraper::Selector, never a new selector interpreter. On upstream Selector::parse failure only, re-run the identical latest SelectorList grammar through this diagnostic parser and format the captured error into the source enum shape. Both grammars must agree on failure; disagreement is an infrastructure compatibility error, never acceptance/success approximation.

For basic UnexpectedToken use the cached Token's actual upstream Debug. For custom erased-token variants, preserve the source enum wrapper and actual cached Token. For ExpectedNamespace use callback-captured prefix; for unsupported pseudos use callback's actual name, including escapes/case as the upstream callback provides. Enum variants that never contained data retain exact source Debug names. InvalidAtRule and special pseudo-colon/identity wrappers use actual upstream token payloads. No diagnostics are derived by scanning arbitrary input characters.

A wrapper Selector type can Deref to latest scraper::Selector, keeping exact source copied title/select helper bodies unchanged except the imported type. `html_check_selector` must call the same diagnostic wrapper so its distinct `invalid CSS selector` wording is restored. Additive diagnostic code lies outside the copied source helper slices, with explicit new provenance.

## Required evidence before selection

1. Keep root's actual16REDs unchanged. Root observes same actual105 green after accessor+adapter; no golden edits.
2. Capture more source negative controls for every erased-token variant: nested attribute/functional cases, repeated/escaped/nonASCII names, namespace inside forgiving lists, multiple bad groups, trailing tokens after earlier ignored errors. Assert grammar outcomes and exact original diagnostics.
3. Exercise parser state after nested/comma cleanup to prove cached-token invariant, plus unsupported-name/namespace callback binding. Report any variant where upstream has performed a later next* before returning the earlier error; no guessed payload permitted.
4. Verify official latest dependency source base and full patch provenance; root alone builds native code and runs actual worker. SQL/regex/HTML protocol tests unchanged.

Fallback if a dependency patch is rejected: the public latest APIs can preserve13of16 observed diagnostics using custom hooks, but cannot faithfully recover the3Basic tokens generally. Report that remaining compatibility gap; do not downgrade dependencies, normalize source errors or claim a complete transparent public-API adapter.

No dependency patch, module implementation or build was performed during this proposal step.

Approved implementation checkpoint: copied verified official cssparser0.38.0 archive/source into `support/vendor/cssparser-0.38.0`;24upstream files matched archive bytes, only parser.rs gains the accessor, registry cache untouched. Patch/provenance is `OTTO_DIAGNOSTIC_PATCH.json`. The request-local custom parser and cached-token adapter are now in browser_html.rs, outside unchanged copied helper slices. Latest scraper remains actual matcher; the adapter replays latest grammar and returns infrastructure failure on acceptance disagreement. Root owns native compilation and actual161-row replay (original105+56expanded diagnostics); no green native result is claimed yet.
