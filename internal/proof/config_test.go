package proof

import (
	"context"
	"testing"
)

func TestSourceRepoConfigDefaultAndSerdeStrictStoredShape(t *testing.T) {
	s, store, _ := proofFixture(t)
	ctx := context.Background()
	if _, err := store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','private','/private','2026-10-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Writer.Exec(`INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('repo','ws','private','/private','2026-10-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"null", `{"require_ci":true,"require_ci":false}`, `{"require_ci":null}`} {
		if _, err := decodeRepoConfig([]byte(raw)); err == nil {
			t.Fatal("invalid stored config accepted", raw)
		}
	}
	for _, raw := range []string{"", "  "} {
		if _, err := store.Writer.Exec(`UPDATE repos SET proof_config_json=? WHERE id='repo'`, raw); err != nil {
			t.Fatal(err)
		}
		cfg, err := s.Repository().RepoProofConfig(ctx, "repo")
		if err != nil || cfg.RequireCI {
			t.Fatal(cfg, err)
		}
	}
	cfg, err := s.Repository().RepoProofConfig(ctx, "missing")
	if err != nil || cfg.RequireCI {
		t.Fatal("source direct DAO missing defaults", cfg, err)
	}
	want := RepoProofConfig{RequireCI: true}
	if err = s.Repository().SetRepoProofConfig(ctx, "repo", want); err != nil {
		t.Fatal(err)
	}
	cfg, err = s.Repository().RepoProofConfig(ctx, "repo")
	if err != nil || !cfg.RequireCI {
		t.Fatal(cfg, err)
	}
	if err = s.Repository().SetRepoProofConfig(ctx, "missing", want); err == nil {
		t.Fatal("missing repo config update succeeded")
	}
}
