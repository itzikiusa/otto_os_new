# Otto OS Go rewrite

Source snapshot for continuing the Otto Go rewrite and first-party plugin migration.

| Location | Contents |
| --- | --- |
| `cmd/`, `internal/`, `ui/` | Go rewrite and its existing UI source |
| `host-ui/` | Staged Wails host UI source for the combined build |
| `plugins/` | Source trees for all 21 first-party plugins |
| `staged-ui/` | Separately staged 79d UI inputs for 19 plugins |
| `plugin-catalog/` | Catalog, packager, and installation tooling |
| `examples/plugins/` | Example plugin sources |

The separate UI inputs preserve the staged host bindings. CI and Containers use their regular plugin source trees here. The combined host and plugin build and full migration signoff were still pending when this snapshot was taken.

The original Go candidate compiled before export. This public snapshot omits local diagnostic output, runtime data, draft files, credential files, and build products. Machine-specific home paths and credential-shaped constants in test fixtures were replaced with illustrative values. Vendor and component license files are retained.
