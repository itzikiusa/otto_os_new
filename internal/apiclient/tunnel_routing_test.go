package apiclient

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/connectionaccess"
	"otto/internal/connectionsrepo"
	"otto/internal/events"
	"otto/internal/sshruntime"
)

func TestAPITunnelBorrowedAuthorityAndStepResolutionBeforeExtras(t *testing.T) {
	ctx := context.Background()
	repo := testRepo(t)
	if _, err := repo.store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('ssh-owner','ssh-owner','synthetic','Synthetic',0,'2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	authority, err := connectionaccess.New(repo.store)
	if err != nil {
		t.Fatal(err)
	}
	tunnels, err := NewTunnels(ctx, repo.store, authority, sshruntime.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer tunnels.Close()
	conn, err := connectionsrepo.New(repo.store).Create(ctx, connectionsrepo.NewConnection{Name: "Not SSH", Kind: connectionsrepo.Mysql, CreatedBy: "ssh-owner", Params: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.store.Writer.Exec(`DELETE FROM resource_access_policies WHERE resource_kind='connection' AND resource_id=?`, conn.ID); err != nil {
		t.Fatal(err)
	}
	bus, err := events.NewBus(32)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	e, err := NewExecutorWithOptions(repo, &memorySecrets{values: map[string]string{}}, bus, ExecutorOptions{Tunnels: tunnels})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	saved := Request{ID: "synthetic", WorkspaceID: "w1", Name: "Step", Method: "GET", URL: "http://not-contacted.invalid", SSHConnectionID: &conn.ID, Extras: map[string]any{"transport": "grpc", "scripts": map[string]any{"pre": "throw new Error('must not run')"}}}
	result, err := e.runStep(ctx, "w1", map[string]any{"request_id": saved.ID}, map[string]any{}, &saved, "absent-legacy-actor", nil)
	if err != nil || result.Error == nil || !strings.Contains(*result.Error, "is not an SSH connection") {
		t.Fatal("SSH resolution did not precede unsupported transport/scripts", result, err)
	}
	other := testRepo(t)
	if foreign, err := NewExecutorWithOptions(other, &memorySecrets{values: map[string]string{}}, bus, ExecutorOptions{Tunnels: tunnels}); err == nil || foreign != nil {
		if foreign != nil {
			foreign.Close()
		}
		t.Fatal("foreign selectedStore tunnel authority accepted", err)
	}
}
