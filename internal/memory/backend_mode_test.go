package memory

import (
	"testing"
)

func TestBackendEnvironmentPresenceSuppressesVault(t *testing.T) {
	for _, tt := range []struct {
		env        map[string]string
		mode       BackendMode
		url, vault string
	}{
		{map[string]string{}, BackendLocal, "", ""}, {map[string]string{"OTTO_MEMORY_VAULT_DIR": " /raw/vault "}, BackendVault, "", " /raw/vault "}, {map[string]string{"OTTO_MEMORY_REMOTE_URL": "", "OTTO_MEMORY_VAULT_DIR": "v"}, BackendLocal, "", ""}, {map[string]string{"OTTO_MEMORY_REMOTE_URL": "  ", "OTTO_MEMORY_VAULT_DIR": "v"}, BackendLocal, "", ""}, {map[string]string{"OTTO_MEMORY_REMOTE_URL": " https://host/// ", "OTTO_MEMORY_REMOTE_TOKEN": " raw token ", "OTTO_MEMORY_VAULT_DIR": "v"}, BackendRemote, " https://host/// ", ""},
	} {
		got := SelectBackendEnv(func(k string) (string, bool) { v, ok := tt.env[k]; return v, ok })
		if got.Mode != tt.mode || got.RemoteURL != tt.url || got.VaultPath != tt.vault {
			t.Fatalf("selection mode=%v url=%q vault=%q", got.Mode, got.RemoteURL, got.VaultPath)
		}
		if got.Mode == BackendRemote && got.RemoteToken != " raw token " {
			t.Fatal("trimmed token")
		}
	}
}
