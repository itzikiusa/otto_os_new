package mcprepo

import (
	"context"
	"errors"
	"otto/internal/mcp"
	"otto/internal/sessionmcp"
	"strings"
	"testing"
)

func TestSourceLegacyRepositoryInteropAndEnforcedExclusion(t *testing.T) {
	s := fixture(t)
	r := NewLegacy(s)
	a, err := r.Create(bg, mcp.NewLegacyServer{WorkspaceID: "ws", Name: "outside", Command: "/outside/workspace/tool", Args: []string{"a"}, Env: map[string]string{"K": "v"}, Enabled: true, CreatedBy: "u"})
	if err != nil {
		t.Fatal(err)
	}
	// New rows have source enforced-policy triggers; native export excludes them.
	if all, err := r.ListEnabled(bg, "ws"); err != nil || len(all) != 0 {
		t.Fatal(all, err)
	}
	if _, err = s.Writer.Exec(`UPDATE resource_access_policies SET mode='legacy' WHERE resource_kind='mcp_server' AND resource_id=?`, a.ID); err != nil {
		t.Fatal(err)
	}
	if all, err := r.ListEnabled(bg, "ws"); err != nil || len(all) != 1 || all[0].Command != "/outside/workspace/tool" {
		t.Fatal(all, err)
	}
	detail, err := NewRegistry(s).Get(bg, a.ID)
	if err != nil || !detail.Managed || detail.Transport != "stdio" {
		t.Fatal(detail, err)
	}
	if err = NewRegistry(s).SetSecretMeta(bg, a.ID, ptr("opaque"), []string{"TOKEN"}, []string{"X-Key"}); err != nil {
		t.Fatal(err)
	}
	a, err = r.SetSecretMeta(bg, a.ID, ptr("changed"), []string{"OTHER"})
	if err != nil || a.SecretRef == nil || *a.SecretRef != "changed" {
		t.Fatal(a, err)
	}
	detail, err = NewRegistry(s).Get(bg, a.ID)
	if err != nil || len(detail.SecretHeaderKeys) != 1 || detail.SecretHeaderKeys[0] != "X-Key" {
		t.Fatal(detail, err)
	}
	a, err = r.Update(bg, a.ID, LegacyPatch{Enabled: ptr(false)})
	if err != nil || a.Enabled || a.Name != "outside" || a.Env["K"] != "v" || len(a.Args) != 1 {
		t.Fatal(a, err)
	}
	if _, err = r.Create(bg, mcp.NewLegacyServer{WorkspaceID: "ws", Name: "outside", CreatedBy: "u"}); err == nil {
		t.Fatal("duplicate accepted")
	}
	if err = r.Delete(bg, "nonexistent"); err != nil {
		t.Fatal(err)
	}
}

func TestSourceLegacyMappingStrictSyntaxButTypedFallback(t *testing.T) {
	s := fixture(t)
	r := NewLegacy(s)
	a, err := r.Create(bg, mcp.NewLegacyServer{WorkspaceID: "ws", Name: "a", CreatedBy: "u"})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`null`, `["ok",null]`, `{"not":"array"}`} {
		if _, err = s.Writer.Exec(`UPDATE mcp_servers SET args_json=? WHERE id=?`, raw, a.ID); err != nil {
			t.Fatal(err)
		}
		got, err := r.Get(bg, a.ID)
		if err != nil || got.Args == nil || len(got.Args) != 0 {
			t.Fatal(got, err)
		}
	}
	if _, err = s.Writer.Exec(`UPDATE mcp_servers SET args_json='[',env_json='{}' WHERE id=?`, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Get(bg, a.ID); err == nil {
		t.Fatal("malformed JSON silently defaulted")
	}
	if _, err = s.Writer.Exec(`UPDATE mcp_servers SET args_json='[]',created_at='not-a-timestamp' WHERE id=?`, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Get(bg, a.ID); err == nil {
		t.Fatal("invalid timestamp silently accepted")
	}
}

type secretFixture struct {
	raw   string
	found bool
	err   error
	reads []string
}

func (s *secretFixture) Get(key string) (string, bool, error) {
	s.reads = append(s.reads, key)
	return s.raw, s.found, s.err
}
func TestSourceEnabledProviderSecretsAndFailureNotEmpty(t *testing.T) {
	s := fixture(t)
	r := NewLegacy(s)
	a, err := r.Create(bg, mcp.NewLegacyServer{WorkspaceID: "ws", Name: "a", Command: "/anywhere/bin", Env: map[string]string{"TOKEN": "plain", "KEEP": "yes"}, Enabled: true, CreatedBy: "u"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Writer.Exec(`UPDATE resource_access_policies SET mode='legacy' WHERE resource_id=?`, a.ID); err != nil {
		t.Fatal(err)
	}
	secrets := &secretFixture{err: errors.New("locked")}
	provider := NewEnabledProvider(r, secrets)
	var _ sessionmcp.ServerSource = provider
	rows, err := provider.EnabledServers(context.Background(), "ws")
	if err != nil || len(rows) != 1 || len(secrets.reads) != 0 {
		t.Fatal(rows, err, secrets.reads)
	}
	if _, err = r.SetSecretMeta(bg, a.ID, ptr("opaque-ignored"), []string{"TOKEN", "MISSING", "WRONG"}); err != nil {
		t.Fatal(err)
	}
	if rows, err = provider.EnabledServers(bg, "ws"); err == nil || rows != nil || !strings.Contains(err.Error(), "Keychain read") {
		t.Fatal("failed lookup looked empty/successful", rows, err)
	}
	secrets.err = nil
	secrets.found = true
	secrets.raw = `{"env":{"TOKEN":"synthetic-secret","UNDECLARED":"ignored","WRONG":4},"headers":{"X":"untouched"}}`
	rows, err = provider.EnabledServers(bg, "ws")
	if err != nil || len(rows) != 1 || rows[0].Env["TOKEN"] != "synthetic-secret" || rows[0].Env["KEEP"] != "yes" || len(rows[0].Env) != 2 || secrets.reads[len(secrets.reads)-1] != "mcp-"+a.ID {
		t.Fatal("declared-key merge changed", err)
	}
	secrets.found = false
	rows, err = provider.EnabledServers(bg, "ws")
	if err != nil || rows[0].Env["TOKEN"] != "plain" {
		t.Fatal("missing entry should preserve plain env", err)
	}
	for _, raw := range []string{`[]`, `{`, `{"env":"wrong"`, `{"env":{"TOKEN":"\ud800"}}`} {
		secrets.found = true
		secrets.raw = raw
		if rows, err = provider.EnabledServers(bg, "ws"); err == nil || rows != nil {
			t.Fatal("invalid blob accepted", err)
		}
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if rows, err = provider.EnabledServers(bg, "ws"); err == nil || rows != nil {
		t.Fatal("database failure looked empty/successful", err)
	}
}
