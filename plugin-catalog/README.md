# Otto first-party plugin catalog

This installer uses your GitHub CLI session to fetch a first-party plugin's tagged source and builds its Go worker for the local machine. Use a current `gh` CLI authenticated to `github.com` with read access to the repository. The installer selects the newest stable compiler already available on `PATH` or in Go's toolchain cache. Plugin modules declare `go 1.27`.

From this checkout, select the latest compatible stable release of a plugin with:

```sh
go run . install --root "$HOME/Library/Application Support/Otto/first-party-plugins" git
```

Use the same absolute root for the installer and the pilot daemon. Set `OTTO_FIRST_PARTY_PLUGIN_DIR` in the daemon's launch environment, and either pass `--root` to the installer or export that variable before running it. Flags come before the plugin slug. Use `--channel rc` for the latest release candidate or `--tag v0.0.1-rc.1` for an exact published release.

Stable selects the highest published `vMAJOR.MINOR.PATCH` with a verified UI asset. RC selects the highest published `vMAJOR.MINOR.PATCH-rc.N` marked as a prerelease. The installer resolves the exact Git tag to a commit, fetches that source, and builds `./cmd/otto-plugin-<slug>` for the target OS and architecture with CGO disabled and debug symbols stripped. It downloads the platform-independent `otto-plugin-<slug>-ui.tar.gz` asset and verifies its GitHub SHA-256 plus the listed asset hashes. Build and verification finish before activation. A failed install preserves the current selection.

Locally built versions live under `<root>/<slug>/versions/<tag>+source.<identity-prefix>/`. The identity covers the full source commit, verified UI archive digest and catalog package policy. Earlier commit-prefix builds stay available and can be reused when their verified package policy still matches. Before activation the installer verifies the package and attempts one bounded startup of the staged executable with an empty input stream and private temporary home. The installer atomically writes `<root>/<slug>/active.json` with the selected artifact and its source, toolchain and digest receipt. Earlier versions remain in place. Workflows and Personal Agents require Threads. If Threads is already active and verified, installation keeps its selected channel. If it is absent, installation attempts to provision a compatible Stable release. You can select Threads RC independently before installing either dependent plugin.

Otto Settings passes the compiled UI compatibility receipt to the catalog over stdin. The installer checks the candidate against that receipt before changing the selected version, including when using a cached build or provisioning Threads for a dependency. An incompatible candidate leaves the active version in place. Direct catalog commands can supply a receipt with `--host-ui-abi-stdin`. Ordinary hosts emit receipt schema 1. A strict host emits schema 2 when a compiled scope declares `requiredEmbeds`, keyed by embed name with the required source path and export. Use the catalog helper shipped with that host. Older helpers refuse schema 2 before changing the active selection.

## Build the UI release asset

Run this after building the Svelte UI against the intended Otto host ABI. `--ui` points to the directory containing the compiled `manifest.json`.

```sh
go run . pack-ui --ui /tmp/connectors-ui-build --out /tmp/otto-release-assets connectors
```

The output is the platform-independent release asset. Publish it alongside the corresponding source tag. Build and activation use each plugin's own repository and tag.

## Build a compatibility preview archive

Run the packer with a compiled Go worker for this platform and its compiled UI artifact directory. `--ui` points to the directory containing the UI build’s `manifest.json`.

```sh
go run . pack --version v0.0.1-rc.1 \
  --worker /tmp/otto-plugin-connectors \
  --ui /tmp/connectors-ui-build \
  --out /tmp/otto-release-archives connectors
```

The command verifies the worker platform and the UI manifest and assets, writes the deterministic release archive, and prints the archive’s SHA-256 and path. `install --prebuilt-preview` selects these archives in compatibility tests. An existing archive stays in place. The Connectors package declares `db_schema`, `db_children` and `db_object`, which still run under Otto’s MCP governance.

### Connectors worker modes

List the supported modes as a JSON array in `connector-modes.json` at the tagged source root for a locally compiled Connectors worker. For a preview archive use `pack --connector-modes redis,mongodb,postgres,mysql,clickhouse,ssh,sftp,kafka`, or pass the supported subset. The installer records the list as `connector_modes` in `otto-plugin.json`. Packages without the declaration keep the original query-plan worker path.

Select a verified package with `install`, then start a compatible daemon with `OTTO_FIRST_PARTY_PLUGIN_DIR` pointing at that installation and `OTTO_ENABLE_INSTALLED_CONNECTORS=1`. The daemon uses the declared modes of that package. MySQL and ClickHouse also require a verified SQL parser, configured with absolute `OTTO_CONNECTORS_SQLAST_WORKER` and its `OTTO_CONNECTORS_SQLAST_WORKER_SHA256`. PostgreSQL can use that parser through the same settings. Existing `OTTO_CONNECTORS_<MODE>_RUNTIME` preview overrides still take precedence. Use `MONGO` for the MongoDB override. Setting an override to `1` keeps the corresponding explicit worker path and SHA-256 requirements.

After packing Connectors, Git and IDE at the same version, run the offline install fixture with a compiled catalog CLI. `--out` is a new temporary directory created by the fixture.

```sh
python3 verification/pack_install.py --catalog /tmp/otto-plugins \
  --archives /tmp/otto-release-archives --out /tmp/otto-release-check \
  --version v0.0.1-rc.1 --platform darwin-arm64
```

The fixture uses a local GitHub CLI stub, verifies the selected versions and installed digests, and probes each installed worker. For a package that declares modes, pass the same `--connector-modes` list to the fixture. It records the exact archive, UI manifest, mode declaration, and worker response in `receipt.json`.

## Package format

The archive has one regular worker executable named `otto-plugin-<slug>-<goos>-<goarch>` (`.exe` on Windows), a root `otto-plugin.json`, and a `ui/` directory containing the existing schema-1 UI build `manifest.json` and its assets. The tar has relative paths rooted directly at those entries. Each package gets its own SemVer tag. Existing binary-only versions keep their original layout.

The root descriptor for a Git package on Apple Silicon has this structure. Replace the placeholder digests with lowercase SHA-256 hex strings computed from the indicated files.

```json
{
  "schema": 1,
  "plugin": "git",
  "version": "v1.2.3",
  "os": "darwin",
  "arch": "arm64",
  "host_abi": 1,
  "worker_protocol": 1,
  "executable": {
    "file": "otto-plugin-git-darwin-arm64",
    "sha256": "<executable SHA-256>"
  },
  "ui": {
    "manifest": "ui/manifest.json",
    "sha256": "<UI manifest SHA-256>"
  },
  "tools": []
}
```

`tools` lists tool IDs for the host to evaluate under its own registration and approval policy. The installer checks descriptor identity and ABI compatibility, the executable and UI manifest digests, and each listed UI file. Package and UI archives allow up to 192 MiB compressed, 256 MiB expanded and 4,096 entries. A package activation records the descriptor digest and the SHA-256 of the assembled archive. A source activation also records the tagged commit, GitHub UI archive digest and compiler. The cached version carries the same receipt under `.otto-release.json`.

## Catalog

The [migration design](docs/2026-12-05-first-party-plugins-design.md) records the full page inventory and release gates. Installation becomes available when the repository publishes a compatible UI asset alongside a buildable source tag and the authenticated account can read the release.

| Slug | Release repository |
| --- | --- |
| `agents` | [Agents](https://github.com/itzikiusa/otto-plugin-agents/releases) |
| `api` | [API](https://github.com/itzikiusa/otto-plugin-api/releases) |
| `aws` | [AWS](https://github.com/itzikiusa/otto-plugin-aws/releases) |
| `browser` | [Browser](https://github.com/itzikiusa/otto-plugin-browser/releases) |
| `ci` | [CI](https://github.com/itzikiusa/otto-plugin-ci/releases) |
| `connectors` | [Connectors](https://github.com/itzikiusa/otto-plugin-connectors/releases) |
| `containers` | [Containers](https://github.com/itzikiusa/otto-plugin-containers/releases) |
| `git` | [Git](https://github.com/itzikiusa/otto-plugin-git/releases) |
| `home` | [Home](https://github.com/itzikiusa/otto-plugin-home/releases) |
| `ide` | [IDE](https://github.com/itzikiusa/otto-plugin-ide/releases) |
| `insights` | [Insights](https://github.com/itzikiusa/otto-plugin-insights/releases) |
| `kubernetes` | [Kubernetes](https://github.com/itzikiusa/otto-plugin-kubernetes/releases) |
| `mcp` | [MCP Control Plane](https://github.com/itzikiusa/otto-plugin-mcp/releases) |
| `personal-agents` | [Personal agents](https://github.com/itzikiusa/otto-plugin-personal-agents/releases) |
| `product` | [Product and Design Hall](https://github.com/itzikiusa/otto-plugin-product/releases) |
| `rooms` | [Rooms](https://github.com/itzikiusa/otto-plugin-rooms/releases) |
| `skills-lab` | [Skills Lab](https://github.com/itzikiusa/otto-plugin-skills-lab/releases) |
| `threads` | [Threads](https://github.com/itzikiusa/otto-plugin-threads/releases) |
| `usage` | [Usage](https://github.com/itzikiusa/otto-plugin-usage/releases) |
| `vault` | [Vault](https://github.com/itzikiusa/otto-plugin-vault/releases) |
| `workflows` | [Workflows](https://github.com/itzikiusa/otto-plugin-workflows/releases) |

## UI-only releases

Home has a browser UI and uses Otto's existing services. Build its normal UI
archive with `pack-ui`, publish it with the tagged release, and install it with
the same `install --channel stable|rc home` command. The catalog pins the tag
to its exact commit and verifies the published archive digest, the UI manifest,
and the listed assets. It does not fetch a source archive, compile a worker,
or launch one for Home.

The immutable version contains the extracted UI, its schema-2
`otto-plugin.json` descriptor, and the matching `.otto-release.json` receipt.
The descriptor names its `ui_only` kind, plugin, version, host ABI and UI
manifest digest. The active selection also records the tag, commit and archive
digest. Repeat installs verify the retained files, and a failed replacement
preserves the active selection. The downloaded archive is discarded.

Run `go test ./...` to exercise release selection and installation with a local fake `gh` command.
