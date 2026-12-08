# Experimental pinned HTTP/2 leaf

This private, coordinator-reviewed leaf is selected explicitly by the API-client Executor. The general netguard NativeHTTP2 default remains unchanged. It keeps the Go 1.27 public `http.ClientConn` adapter while exposing peer-owned, per-stream GOAWAY proof unavailable through the default transport. It introduces no process, global build tag, module replacement, private error classification, or mutable guard transport capability.

The exact official `golang.org/x/net` v0.61.0 archive is retained under `upstream/`. `provenance.json` records its URL, module h1, archive SHA-256, every selected original file and hash, mechanical result, and excluded files with reasons. LICENSE and PATENTS are preserved. Applicable upstream assertions are retained; the original upstream suite contains its own opt-in/compatibility skips, so selected zero-skip gates are not a full-suite certification.

`patches/0001-private-legacy.patch` isolates imports and selects the original implementation under Go 1.27 without a global tag. Public x/net hpack/httpguts/idna remain shared dependencies. `patches/0002-unprocessed-peer-goaway.patch` adds a typed error only in the existing proven `streamID > LastStreamID` branch and preserves the original cause/error behavior. Its effective code/debug fields follow upstream repeated-GOAWAY merging. It also updates the upstream internal equality check to `errors.Is` so the typed wrapper does not change the leaf transport's own retry behavior. Four alignment-only lines in transport.go are gofmt output, not behavior changes.

Applications must reject non-NO_ERROR codes, included streams, cancellation and exhausted budgets. The leaf's own general Transport retry policy is not Otto's source policy: Otto's candidate uses the single-attempt public ClientConn and its existing two-retry pool. REFUSED_STREAM uses the supported public stream error. No caller parses the preserved error text or private cause.

Reproduce and verify all selected original bytes, both patches, and the actual applied files in disposable scratch:

```sh
python3 third_party/http2-v0.61.0/verify.py
```

`applied-files.json` records the provenance/patch hashes and every applied file. The verifier requires only Python and the system patch utility, performs no network access, and writes only a temporary directory.

The guard-owned experimental enum configures this leaf only after its private transport clone, preserving vetted DNS, TLS verification, actual proxy decisions, cancellation, metering and caller configuration. Default NativeHTTP2 remains unchanged. Coordinator approved API-client selection after the recorded candidate/guard gates. Whole-build/RAM/distribution measurements remain coordinator-owned and are not claimed by the scoped gates. This copy is supported upstream only for critical/security fixes; each x/net security advisory/release requires explicit review, backport/update of the private copy, regeneration/replay of provenance/patches, original upstream transport checks, and Otto retry/guard/lifecycle regressions. Do not silently leave the copy behind while updating only go.mod.

`patches/0003-opt-in-empty-user-agent.patch` adds a default-off encoder option
for the API-client source profile: a supplied empty first User-Agent value is
emitted as an empty field. Default omission, nil suppression, first-value
selection and header-size validation are unchanged. API-client H1 uses a
protocol-selected request clone with a valid lowercase field; no protocol
downgrade, invalid field, redirect or guard change is involved. Original
upstream license/patent and archived bytes remain unchanged.
