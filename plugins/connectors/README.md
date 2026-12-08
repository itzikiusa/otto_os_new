# Otto Connectors plugin

The complete Connections, Database workbench, and Brokers page sources are in `ui/`. Its build produces the three route modules and cross-page contributions for Otto’s host interface. See [the UI package](ui/README.md).

The Go worker includes database, SSH, SFTP and Kafka operations exercised through the installed runtime previews. The [migration state](state.md) records the verified operations and remaining parity work.

```sh
OTTO_SQLAST_WORKER=/absolute/path/to/otto-sql-ast go test ./...
go vet ./...
go build -trimpath ./cmd/otto-plugin-connectors
```

Use `go test -short ./...` for a quick feedback pass. The full command runs the real SFTP subprocess cases and the MongoDB translation tests against the private SQL AST worker.

Otto launches the worker on private stdin and stdout. The first-party catalog describes channel selection, package compatibility, and migration acceptance. [Catalog](https://github.com/itzikiusa/otto-plugins)
