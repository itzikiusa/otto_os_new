# otto-plugin-threads

Otto's first-party Threads plugin contains the Svelte page and shared
conversation exports, plus a Go worker for archived replay pages and compact
transcript previews.
Workflows and Personal Agents use the same conversation view and runtime store.

The Go worker reads versioned JSON frames from stdin. It selects the visible
turns, linked items, approvals and plans from a bounded batch of saved history.
It also computes patches for settled file, command, tool, reasoning and subagent
items. Otto authorizes and decodes the saved rows, applies the worker's selected
rows and patches, and uses the existing full-item route for hydration. The
worker uses the Go standard library and receives trace context from Otto
Diagnostics.

```sh
go test -race ./...
go vet ./...
go build -trimpath ./cmd/otto-plugin-threads
npm --prefix ui test
npm --prefix ui run build
```

To check the host's Threads dependency, build the Otto UI with
`VITE_OTTO_STRICT_THREADS_PLUGIN=1` and set
`OTTO_INSTALLED_THREADS_UI_ABI_MANIFEST` to the packaged UI's `manifest.json`.
Run the catalog's `verification/threads.py` against an isolated daemon for the
installed RC route, authorization, trace lineage and latency comparison.
