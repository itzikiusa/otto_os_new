# Explicit LAN/TLS configuration slice

Source revision: `1f2ef5417569cd885d4768c34f10deca770c4b6d`.

This package now represents the source's explicitly enabled **additional** IPv4 LAN/TLS lane. It does not activate that lane. Existing `Load`, environment precedence, development-isolated defaults, primary `Config.Host`/`Port`, daemon `NewWithOptions` loopback guard and all server/application/command code remain unchanged.

## Source inventory and exact behavior

| Source | Behavior | Config implementation / remaining owner |
| --- | --- | --- |
| `crates/ottod/src/config.rs:5-39` and `main.rs:345-348` | Primary port comes from `OTTO_PORT`; primary bind stays `127.0.0.1`, with optional `::1` alias | Existing `Load` retains rewrite's isolated17700 default. No `OTTO_HOST`, `ALLOW_LAN`, TLS flags or primary-host override invented. |
| `main.rs:561-584`; `otto-state/src/settings.rs:97-106` | Read Settings key `network_listener` once at boot. Missing value or anything except object `enabled: true` means disabled; malformed stored JSON is a read error | `NetworkListenerSettingKey`; `NetworkListenerFromSetting(raw, primaryPort)`. Validates complete source JSON Value, collapses duplicate object keys, keeps exact key case and bool type. nil/empty raw represents absence. |
| `main.rs:581-585` | Only source `Value.as_u64` followed by `u16::try_from` supplies port; otherwise configured primary port | Same helper. Accepts0 and65535; rejects negative, `-0`, float/exponent, string, null, overflow. It does not clamp to a new minimum or prohibit collision with the primary lane. |
| `main.rs:586-615` | TLS setup first, then bind `0.0.0.0:port`; failures log and skip optional lane rather than plaintext fallback | `NetworkListener.Address()` describes the address only. Actual TLS loading/bind is pending root integration. No claimed serving capability. |
| `main.rs:948-1001` | `<data_dir>/tls/{cert.pem,key.pem}`. If either file absent, generate and write BOTH self-signed files with rcgen's source default and SANs `localhost`, `otto.local`, `127.0.0.1`; best-effort Unix key chmod0600. Existing complete pair loads as-is; errors do not regenerate or downgrade | `Config.NetworkTLSFiles()` is an inert plan with exact paths, fresh SAN slice and key mode; `NeedsGeneration(certExists,keyExists)` reproduces source decision. Generation/persistence/load and their error contexts remain pending. No actual certificate or key generated for this slice. |
| `main.rs:1004-1021` | Lowercase colon-separated SHA256 DER fingerprint; existing PEM uses first decodable certificate item, not a parsed-X509 validity assertion | `CertificateFingerprint`, `PEMCertificateFingerprint`. Other PEM block types ignored; diagnostic metadata only. Tests use synthetic noncertificate DER bytes, not generated real certificates. |
| `main.rs:615-640`; `otto-server/src/transport.rs:42-50` | Publish actual live listener port only after successful bind/server creation; clear after serving stops. Saved settings never prove availability | Pending actual lifetime/transport owner. No global mutable live-state implementation added in config. Source publishes configured port even for0; do not silently claim source reports actual allocated port in that case. |
| `main.rs:618-630` | Forward shared shutdown into bounded graceful TLS server drain | Pending root lifetime integration, no goroutine or listener created here. |
| `otto-server/src/routes/audit.rs:43-58`, `tests/foundation_integrity.rs:115-140` | Posture distinguishes desired enabled/port from actual bound state and pending restart | Pending live-state route integration. Existing source test requires saved enabled setting alone to remain loopback-only and restart-required. Parsing config must not mark it live. |
| `otto-server/src/routes/settings.rs:93-103`, `routes/share.rs:251,344` | Settings changes audit intent; share uses live recorded listener rather than saved setting | Existing settings/share owners must consume actual transport state in later activation work. No config-time advertising. |

Malformed JSON diagnostics are exposed by the shared strict Value parser; eventual boot should retain the source `read network_listener setting: ...` wrapper around actual Settings retrieval failures. Disabled settings return before certificate planning/use or any bind. TLS material plans may be obtained independently but do no I/O.

## Root integration hooks

1. Keep the existing loopback lane and its guard. After actual Settings store opens, call `SettingsRepo.Get(ctx, config.NetworkListenerSettingKey)` and `config.NetworkListenerFromSetting(raw, cfg.Port)`.
2. If disabled, do nothing. If enabled, obtain `cfg.NetworkTLSFiles()`, perform source file-existence/generation/persistence/load semantics, then bind the additional TLS lane at `desired.Address()`. TLS failure must leave the primary lane running and must not create a plain HTTP LAN fallback.
3. Reuse the actual router and actual socket peer context. Bind before publishing live state; publish only an actually created TLS server, then clear live state on stop. Join/drain this owned lane with the shared daemon shutdown deadline.
4. Security posture/share receive actual live port separately from saved config. Do not infer a successful listener from `desired.Enabled` or allow a config helper to claim binding.

No Server/application/cmd edits are included. Real TLS generation/loading, socket behavior, source fail-soft error paths, live transport publication and graceful shutdown need root-owned tests before feature parity can be claimed.

## Tests-first evidence

The initial targeted test build failed with missing `NetworkListenerFromSetting`, `Config.NetworkTLSFiles`, `CertificateFingerprint` and `PEMCertificateFingerprint`, before implementation. The following fresh full-package race check then passed, exit0, **1.255s**:

```sh
GOMAXPROCS=2 ./dev/go test -p 2 -race ./internal/config -count=1 -timeout=30s
```

Four new tests cover exact opt-in/value kinds/duplicate collapse and invalid unknown JSON, u16 boundaries and fallback, inert TLS paths/SANs/key-mode/regeneration decision, and source fingerprint formatting/first-certificate selection. The existing config/environment/SQL-worker/transfer tests run in the same gate. No listener, native API, external process, installed profile or actual certificate file was opened/created.
