# SSH saved-profile verification

Run the same installed Otto daemon in built-in and Go worker modes with disposable SQLite stores, generated Ed25519 keys, and a loopback SSH server. The fixture runs system OpenSSH with its own known-hosts file and an empty user configuration. It checks the saved-profile test and open endpoints, the session's remote PTY, the saved first command, and subsequent terminal input. The catalog relay records the Go worker's `probe`, `probe`, and `plan` replies in HTTP request order. The loopback server counts one handshake per authorized request, including the failed authentication probe.

Provide absolute paths to an already built `ottod`, the production Connectors executable, and `witness.go` from the catalog built as an executable. The host test requires system `ssh` and `lsof`.

```sh
OTTO_TEST_SSH_DAEMON="$DAEMON" \
OTTO_TEST_SSH_WORKER="$CONNECTORS_WORKER" \
OTTO_TEST_SSH_WITNESS="$CATALOG_WITNESS" \
go test ./internal/sshdriver -run '^TestSavedSSHProfileThroughDaemon$' -count=1 -v
```

## Rollout gaps

`OTTO_CONNECTORS_SSH_RUNTIME=1` opts into Go planning and probes for saved and unsaved SSH profiles. The interactive `ssh` process runs under the host's PTY with the host's existing environment. The Go probe runs OpenSSH with `PATH`, `HOME`, `USERPROFILE`, `SYSTEMROOT`, `TMPDIR`, `TEMP`, and `SSH_AUTH_SOCK` when present. User configurations that read additional environment variables in paths or `Match exec` can therefore behave differently in the probe. The fixture uses a pinned local target and explicit identity and does not cover those configurations.

The Go planner preserves the interactive OpenSSH arguments for configured bastions. The loopback daemon fixture covers a direct destination. Standalone DB, API, Kafka, and IDE forwards and their shared OpenSSH control-master lifecycle still use `otto_ssh::SshTunnel` in the host. SFTP has its own worker path and verification.
