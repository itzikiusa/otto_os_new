# Otto IDE plugin

The Go worker serves Markdown document outlines with the current IDE wire format and parser behavior.

The full-page migration covers the editor, local and SSH files, all language and runner lanes, debugging, extensions, previews, and collaboration.

```sh
go test ./...
go vet ./...
go build -trimpath ./cmd/otto-plugin-ide
```

Otto launches the worker on private stdin and stdout. The first-party catalog describes channel selection, package compatibility, and migration acceptance. [Catalog](https://github.com/itzikiusa/otto-plugins)

The [UI package](ui/README.md) builds the complete page snapshot and its host interfaces independently.
