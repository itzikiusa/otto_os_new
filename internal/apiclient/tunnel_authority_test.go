package apiclient

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/connectionaccess"
	"otto/internal/connectionsrepo"
)

func TestAPITunnelAuthoritySourceKindWorkspaceAndLegacyOrder(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	if _, err := r.store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('ssh-owner','ssh-owner','synthetic','Synthetic',0,'2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	authority, err := connectionaccess.New(r.store)
	if err != nil {
		t.Fatal(err)
	}
	repo := connectionsrepo.New(r.store)
	for _, tc := range []struct {
		name      string
		kind      connectionsrepo.ConnectionKind
		workspace *string
		want      string
	}{
		{"wrong kind before workspace", connectionsrepo.Mysql, tunnelString("w2"), "is not an SSH connection"},
		{"foreign", connectionsrepo.SSH, tunnelString("w2"), "belongs to another workspace"},
		{"global", connectionsrepo.SSH, nil, ""}, {"same", connectionsrepo.SSH, tunnelString("w1"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := repo.Create(ctx, connectionsrepo.NewConnection{Name: tc.name, Kind: tc.kind, WorkspaceID: tc.workspace, CreatedBy: "ssh-owner", Params: json.RawMessage(`{"host":"jump.invalid","user":"synthetic"}`)})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.store.Writer.Exec(`DELETE FROM resource_access_policies WHERE resource_kind='connection' AND resource_id=?`, conn.ID); err != nil {
				t.Fatal(err)
			}
			cfg, err := resolveSSHTunnelConfig(ctx, r.store, authority, "w1", conn.ID, "absent-legacy-actor")
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatal(cfg, err)
				}
				return
			}
			if err != nil || cfg.Host != "jump.invalid" {
				t.Fatal(cfg, err)
			}
		})
	}
	foreign := testRepo(t)
	other, err := connectionaccess.New(foreign.store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolveSSHTunnelConfig(ctx, r.store, other, "w1", "any", "ssh-owner"); err == nil || !strings.Contains(err.Error(), "same Store") {
		t.Fatal("foreign authority accepted", err)
	}
	if _, err := resolveSSHTunnelConfig(ctx, r.store, authority, "w1", "missing", "ssh-owner"); err == nil {
		t.Fatal("missing connection accepted")
	}
}

func tunnelString(value string) *string { return &value }
