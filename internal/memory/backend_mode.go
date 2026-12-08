package memory

import "strings"

type BackendMode string

const (
	BackendLocal  BackendMode = "local"
	BackendRemote BackendMode = "remote"
	BackendVault  BackendMode = "vault"
)

// BackendSelection contains secrets and must never be logged as a whole.
type BackendSelection struct {
	Mode                              BackendMode
	RemoteURL, RemoteToken, VaultPath string
}

// SelectBackendEnv follows boot/build.rs, including the deliberately distinct
// missing and present-but-empty remote variable. Stored paths/URLs are untrimmed.
func SelectBackendEnv(lookup func(string) (string, bool)) BackendSelection {
	remote, present := lookup("OTTO_MEMORY_REMOTE_URL")
	token, _ := lookup("OTTO_MEMORY_REMOTE_TOKEN")
	if present && strings.TrimSpace(remote) != "" {
		return BackendSelection{Mode: BackendRemote, RemoteURL: remote, RemoteToken: token}
	}
	if vault, ok := lookup("OTTO_MEMORY_VAULT_DIR"); ok && !present && strings.TrimSpace(vault) != "" {
		return BackendSelection{Mode: BackendVault, VaultPath: vault}
	}
	return BackendSelection{Mode: BackendLocal}
}
