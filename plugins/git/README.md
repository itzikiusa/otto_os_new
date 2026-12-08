# Otto Git plugin

The Go worker serves working-tree status, commit history, file history, refs, blame, file contents, and diffs over Otto's private stdin and stdout protocol. The unfiltered all-ref history request can select native graph ordering with `native_graph: true`. It preserves ref decorations and pagination on supported SHA-1 repositories and signals fallback for unsupported layouts or reads that exceed its budget.

Launching the worker with `--mutations` enables the separate host-authorized protocol for stage, unstage, and commit. Send `operation: "capabilities"` to check availability before dispatch. Mutation responses distinguish an applied write, a completed Git exit, and an unknown outcome. Only an applied commit includes a verified HEAD SHA.

```sh
go test ./...
go vet ./...
go build -trimpath ./cmd/otto-plugin-git
```

The first-party catalog describes channel selection, package compatibility, and migration acceptance. [Catalog](https://github.com/itzikiusa/otto-plugins)

The [UI package](ui/README.md) builds the complete page snapshot and its host interfaces independently.
