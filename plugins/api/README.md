# Otto API plugin

The UI snapshot contains the API Client page and its shell right-panel embed. The host supplies the existing API client, workspace, authentication, router, and Svelte runtime. [UI build and integration](ui/README.md)

The Go worker generates the complete OpenAPI document for the existing collection-export operation. It implements the conversion in `crates/otto-apiclient/src/rest.rs`. The host continues to authorize workspace access and read saved collections and requests. Send `{ "collection": {"name": "Example"}, "requests": [...] }` in the private version-1 worker input. Only fields used by the converter are needed. The export excludes request authentication, Authorization headers, and scripts.

The worker also parses cURL imports. A compatible daemon can opt in with `OTTO_FIRST_PARTY_PLUGIN_DIR` pointing to a selected release with the new worker and `OTTO_API_GO_CURL_IMPORT=1`. The private input is `{ "op": "curl-import", "curl": "curl https://example.invalid/" }`. It returns `{ "parsed": ... }` in the existing request-draft shape, or `{ "parsed": null }` to let the daemon produce its built-in result. The command is parsed in memory. It can contain a pasted credential and is sent only to the local worker after authentication. No shell commands, `@` file contents, or network requests are executed during import.

```sh
go test ./...
go vet ./...
go build ./cmd/otto-plugin-api
```

The compatible daemon can also opt in to Go HEAD requests with `OTTO_API_GO_HTTP_HEAD=1`. This mode uses `--api-head` for approved numeric-address HTTP/1.1 requests with redirect following disabled. Otto keeps request preparation, authorization, scoped cookies and history. The Go worker sends once and returns the response status and headers. It can reuse eligible connections within the approved address and scope on macOS and Linux. Other requests and cold starts retain the built-in path.

Sampled worker invocations return duration and outcome when the host supplies valid private telemetry metadata. The daemon owns collection storage and routing. [Operation inventory and verification](state.md)
