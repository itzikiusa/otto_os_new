# gRPC API-client engine plan (before implementation)

Status: source inventory and proposed design only. No engine success or parity certification. Ownership is restricted to this directory. Source is read only; the coordinator owns manifests, parent HTTP composition and broad/native checks.

## Evidence and scope

Read all 1,393 lines of `crates/otto-apiclient/src/grpc.rs`, all of `crates/otto-server/src/routes/grpc.rs`, source route mounts/policy, API contract lines 2688–2690 and 2814, and the UI proto-upload/reflection boundary. `source-assertions.json` records exact source file/function/assertion text hashes: 14 engine cases and three host cases, 61 lexical assertion sites, all initially unmapped. Full source bodies retain loop inputs and implicit unwrap/helper requirements. The function inventory includes codec/cache methods, test helpers and nested host substitution visitor; it is not a production function count.

The three editor-only POST routes are `/workspaces/{wid}/api-client/grpc/{describe,reflect,invoke}`. The uploaded proto is one inline string, compiled as `service.proto`; there is no server file upload/path traversal, directory search, client-certificate selection, TLS-disable toggle, proxy field, SSH transport or live endpoint discovery beyond gRPC reflection in this source surface. Metadata supplies authentication. Do not infer HTTP executor proxy/SSH options into gRPC. The UI reads a selected file into the existing proto string; no UI edits are needed here.

## Approaches

Recommended: official grpc-go transports/reflection v1alpha messages, official protobuf descriptors/dynamic messages/JSON, and bufbuild/protocompile for in-memory compilation with standard imports. This supplies actual HTTP/2 gRPC unary/server-stream execution without protoc, subprocesses or Rust delegation. Compatibility adapters remain responsible for source JSON defaults/error names/order and transport policy.

A handwritten HTTP/2 gRPC implementation would duplicate framing, flow control, TLS and status handling, increasing parity risk. Shelling out to grpcurl/protoc adds runtime prerequisites and weakens cancellation/resource ownership. Neither is proposed.

Dependency proposals, observed on official release pages and awaiting coordinator verification/pinning: `google.golang.org/grpc v1.84.0` (https://github.com/grpc/grpc-go/releases), `google.golang.org/protobuf v1.36.12` (https://github.com/protocolbuffers/protobuf-go/releases; exclude v1.37.0-rc.1), `github.com/bufbuild/protocompile v0.14.1` (https://github.com/bufbuild/protocompile/releases). No manifest edit belongs to this worker.

## Public boundary to freeze with parent owner

Package name `grpcclient` under `internal/apiclient/grpc`. It never imports parent apiclient/apiclienthttp (avoids cycles), reads database/workspace settings, resolves profiles or fetches credentials.

Proposed API:

```go
New(Options) (*Engine, error)
(*Engine).Describe(context.Context, DescribeRequest) (DescribeResponse, error)
(*Engine).Reflect(context.Context, ReflectRequest, Policy) (DescribeResponse, error)
(*Engine).Invoke(context.Context, InvokeRequest, Policy) (Response, error)
(*Engine).Close() error
```

`Policy{AllowLocal bool}` is a trusted execution parameter derived from actual workspace settings, never a decoded request flag. Options supply a netguard guard/root-store provider only as trusted host capabilities; production defaults use real resolver/network/system roots. Test-only timing/dial hooks stay private. Response/TraceStep reproduce the parent wire shape without importing it; parent explicitly adapts the fields. Engine errors are `core.Error` Invalid/Upstream. No fake success on a missing engine/closed lifecycle.

Exact DTOs: DescribeRequest `{proto:""}`; InvokeRequest `{url,method,proto:"",body:"",headers:[]}`; ReflectRequest `{url,headers:[]}`; KV `{key:"",value:""}`. Required URL/method, defaulted strings/vectors, null/sequence/case semantics must use the shared source-compatible serde schema. Response services are `{name,methods:[{name,full,input_type,output_type,input_schema,client_streaming,server_streaming}]}`. Empty arrays remain arrays. Invocation Response preserves status/status_text, metadata headers, UTF-8 body, empty body_base64, omitted body_id, truncated/too_large, duration_ms/size_bytes, application/grpc+json and trace entries.

The parent owner retains real editor/policy authorization, workspace allow-local lookup, environment ID workspace checks, active environment/default merging, runtime vars, recursive JSON string substitution, unbound secret-host human confirmation, agent projections and secret scrubbing. The parent has no existing gRPC DTO/route implementation. The three host test cases remain separate integration obligations until that owner binds the real engine.

## Descriptor compilation and skeletons

Compile only supplied `service.proto` plus standard protobuf imports through an in-memory resolver; do not read arbitrary user paths or fetch imports. Empty source errors `empty .proto`; compilation and descriptor errors retain source Invalid prefixes. Preserve descriptor declaration order, fully qualified service names and call paths; omit services whose name begins `grpc.reflection`. Skeletons include every field using JSON field names: repeated `[]`, maps `{}`, numeric/enum `0`, bool false, strings/bytes empty, nested messages recursive through depth three then `{}`. Pretty JSON source key ordering/UTF-8 behavior is an explicit adapter obligation.

Use dynamicpb for wire encode/decode and protojson with a method descriptor and pool-local type resolver, including well-known types/Any. Before claiming fidelity, compare source vectors for int64/uint64, enum names/numbers, bytes, maps, oneofs, unknown/duplicate fields, nonfinite floats, timestamps and formatting/errors. A standard-library implementation is not by itself evidence of prost-reflect equivalence. Method lookup trims leading slashes then splits the final slash; actual RPC method-path validation is retained. All client-streaming/bidirectional methods reject with the exact source unsupported message.

## Actual transport and TLS

Resolve/vet once for guarded channels with shared netguard; reject any blocked resolution answer, select first IPv4 or first answer, dial exactly that numeric address. Preserve original authority and hostname for virtual hosting, SNI and certificate identity. Normalize grpc/http to cleartext and grpcs/https to TLS; source default ports are 80/443 in guarded mode. Local opt-in permits actual private fixtures and follows source endpoint validation. A cached channel must not redial a newly resolved unchecked hostname.

Use grpc-go custom context dialer and explicit authority/credentials. Disable grpc-go's automatic environment proxy routing: source tonic endpoint has no proxy support, and automatic CONNECT would bypass the source pinning route. No environment client certificate/profile reads. TLS trusts OS roots plus the existing pinned Mozilla bundle, verifies server identity and ALPN h2; only unreadable/empty OS store falls back to bundled roots. Existing tlsroots.Pool supplies Mozilla but cannot append its constrained anchors to a system pool; propose a coordinator-owned small append helper, or explicitly reviewed union verifier, before production TLS code. No InsecureSkipVerify-only path. Private CA fixtures inject trusted roots without touching a user store.

Connect is bounded at 20 seconds. Request cancellation closes/aborts only its RPC, not a replacement/other cached connection. Engine shutdown retires cache ownership and cancels active operations explicitly; pool eviction must not interrupt already leased calls. Cache cleanup must close native Go channel ownership (Rust Channel drop semantics) without leaking connections.

## Invocation, metadata, deadlines and errors

One 60-second absolute budget starts before proto/reflection. Descriptor budget expiry is an Upstream error. After valid descriptor/body and channel readiness, trace starts with Request/Connected, then Response/Completed on success. Unary RPC timeout is a normal gRPC DEADLINE_EXCEEDED result; a stream cut during reads returns collected messages with truncated=true. An actual stream status error returns the source gRPC error result rather than falsely reporting partial success.

Outgoing metadata skips blank/pseudo/invalid ASCII names/values, lowercases keys, and uses last-value-wins insertion; binary-key handling must match tonic's ASCII conversion rather than blindly passing arbitrary grpc-go metadata. Incoming response metadata is projected to key/value headers only when source-visible; terminal trailers always determine RPC status. The source has no separate trailers response field; preserve actual success/header semantics and do not invent one. Non-OK status produces Response status500, status_text `gRPC <source Code debug name>`, grpc-status header and compact JSON `{grpc_status,grpc_status_name,message}`, empty base64 and source trace. Map Cancelled explicitly (Go's Canceled differs).

Server-stream collection retains at most 1,000 messages and 5MiB of compact serialized message JSON. Count the message before appending; exactly-full then clean EOF is not truncated, one extra is. Output is a pretty JSON array and size_bytes is final UTF-8 body length, not the sum used by the cap. Keep source tonic receive-message limit semantics separately from aggregate JSON caps.

## Reflection and caches

Use real reflection v1alpha bidi RPCs only, matching source: first list_services `*`, consume to completion; filter empty/reflection names and dedupe, then a second RPC with one file_containing_symbol per service, close the send side and consume all responses. Metadata is attached to both RPCs. Decode actual descriptor bytes, dedupe by filename, skip malformed individual FileDescriptorProto entries as source does, then build/validate the complete pool. No canned descriptors or partial schema on an upstream stream failure.

One 20-second total reflection budget includes connect and both RPCs. Count every encoded response, including duplicates and irrelevant/reflection-only names, against 2,048 messages/8MiB. Service cap1,024, descriptor file cap4,096. Empty listing, empty files, malformed complete graph and listing/fetch status errors retain source categories/messages. Explicit Reflect always refreshes the descriptor cache; Invoke without proto uses cached reflection.

Two bounded idle caches: pools5min/32, channels2min/32, oldest-out insertion and idle timestamp refresh. Proto key is source SHA256 length-prefixed input; reflected key also binds URL, ordered metadata and allow-local. Channel key binds URL+allow-local (no cross-policy reuse). Keep compiled-success-only entries and source channel forget behavior on transport readiness failure; tests count actual private TCP accepts, not just a map hit. Do not silently strengthen cache single-flight or retry remote side effects beyond source behavior.

## Files and staged verification

Planned owned files: wire.go, descriptors.go, skeleton.go, cache.go, transport.go, reflection.go, invoke.go and focused corresponding tests. PLAN/source-assertions remain here. Parent route/environment adapter, daemon integration, UI and manifests are excluded.

1. Coordinator verifies dependencies/API plan. Author failing exact DTO/descriptor/skeleton/cache tests, observe RED before production.
2. Implement compilation/dynamic wire JSON, reconcile original pure cases and adversarial inputs.
3. Failing real private h2c/TLS/authority/pinning/cancel/channel-reuse fixtures, then transport implementation; private trust material only.
4. Failing reflection fixtures for both RPCs, auth, stream errors, all source caps/deadline/cache-refresh, then implementation.
5. Failing unary/stream success/error/metadata/trailers/60s-budget/message-byte-cap tests, then Invoke. Private internal timing controls may accelerate unit deadline checks; retain at least actual bounded public-path integration evidence.
6. Map every source assertion to actual Go predicates and observed scoped evidence; retain host obligations unmapped until real parent composition. Parent/root owns final auth/environment/scrub route checks and broad verification.

Only authorized bounded commands: `GOMAXPROCS=2 dev/go test -p 2 ... ./internal/apiclient/grpc`; race gates once required checks pass. No real endpoint, user profile/certificate, external compiler/daemon or ambient cloud service is invoked. No claims from static descriptors or skipped reflection/network tests.
