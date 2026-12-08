package apiclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"otto/internal/access"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/connectionaccess"
	"otto/internal/connectionsrepo"
	"otto/internal/sshplan"
	"otto/internal/sshruntime"
)

type apiSSHFixtureChild struct {
	done chan struct{}
	once sync.Once
}

func (c *apiSSHFixtureChild) Wait() error { <-c.done; return nil }
func (c *apiSSHFixtureChild) Kill() error { c.once.Do(func() { close(c.done) }); return nil }
func (c *apiSSHFixtureChild) alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func TestAPITunnel600SecondExpiryRetainsAdmittedLeaseAndCloseJoins(t *testing.T) {
	ctx := context.Background()
	repo := testRepo(t)
	if _, err := repo.store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('ssh-owner','ssh-owner','synthetic','Synthetic',0,'2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	conn, err := connectionsrepo.New(repo.store).Create(ctx, connectionsrepo.NewConnection{Name: "Bastion", Kind: connectionsrepo.SSH, CreatedBy: "ssh-owner", Params: json.RawMessage(`{"host":"jump.invalid","user":"synthetic"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.store.Writer.Exec(`DELETE FROM resource_access_policies WHERE resource_kind='connection' AND resource_id=?`, conn.ID); err != nil {
		t.Fatal(err)
	}
	authority, err := connectionaccess.New(repo.store)
	if err != nil {
		t.Fatal(err)
	}
	var children []*apiSSHFixtureChild
	port := uint16(18000)
	opts := sshruntime.Options{Reserve: func() (uint16, error) { port++; return port, nil }, Dial: func(context.Context, uint16) error { return nil }, Starter: sshruntime.StarterFunc(func(_ context.Context, spec sshplan.CommandSpec, w io.Writer) (sshruntime.Process, error) {
		if spec.Program != "ssh" {
			t.Fatal(spec)
		}
		child := &apiSSHFixtureChild{done: make(chan struct{})}
		children = append(children, child)
		_, _ = fmt.Fprintf(w, "debug1: Local forwarding listening on 127.0.0.1 port %d.\n", port)
		return child, nil
	})}
	tunnels, err := NewTunnels(ctx, repo.store, authority, opts)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tunnels.now = func() time.Time { return now }
	first, err := tunnels.Acquire(ctx, "w1", conn.ID, "legacy-actor")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	now = now.Add(599 * time.Second)
	reused, err := tunnels.Acquire(ctx, "w2", conn.ID, "different-legacy-actor")
	if err != nil {
		t.Fatal(err)
	}
	if first.ProxyURL() != reused.ProxyURL() || len(children) != 1 {
		t.Fatal("global bastion cache not reused")
	}
	reused.Release()
	now = now.Add(600 * time.Second)
	replacement, err := tunnels.Acquire(ctx, "w1", conn.ID, "legacy-actor")
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Release()
	if replacement.ProxyURL() == first.ProxyURL() || len(children) != 2 || !children[0].alive() {
		t.Fatal("expiry killed admitted request or failed fresh admission")
	}
	first.Release()
	if children[0].alive() {
		t.Fatal("retired final lease did not kill and reap")
	}
	closed := make(chan error, 1)
	go func() { closed <- tunnels.Close() }()
	select {
	case <-replacement.Context().Done():
	case <-time.After(time.Second):
		t.Fatal("Close did not cancel owned borrower")
	}
	select {
	case <-closed:
		t.Fatal("Close returned before borrower release")
	default:
	}
	replacement.Release()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not join")
	}
	if children[1].alive() {
		t.Fatal("cached child survived joined Close")
	}
	if _, err := tunnels.Acquire(ctx, "w1", conn.ID, "legacy-actor"); err == nil {
		t.Fatal("admitted after Close")
	}
}

func TestAPITunnelCachedNativeNeverCachesActorAuthorization(t *testing.T) {
	ctx := context.Background()
	repo := testRepo(t)
	if _, err := repo.store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('ssh-owner','ssh-owner','synthetic','Synthetic',0,'2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	conn, err := connectionsrepo.New(repo.store).Create(ctx, connectionsrepo.NewConnection{Name: "Governed", Kind: connectionsrepo.SSH, CreatedBy: "ssh-owner", Params: json.RawMessage(`{"host":"jump.invalid","user":"synthetic"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := access.NewResourceAccessRepo(repo.store).InitializeOwnerPolicy(ctx, access.Connection, conn.ID, "ssh-owner", []string{"discover", "shell"}, []string{"discover", "shell"}, access.AccessActor{RealUserID: "ssh-owner"}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.store.Writer.Exec(`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('ssh-owner','connections','view')`); err != nil {
		t.Fatal(err)
	}
	authority, err := connectionaccess.New(repo.store)
	if err != nil {
		t.Fatal(err)
	}
	started := 0
	child := &apiSSHFixtureChild{done: make(chan struct{})}
	opts := sshruntime.Options{Reserve: func() (uint16, error) { return 23001, nil }, Dial: func(context.Context, uint16) error { return nil }, Starter: sshruntime.StarterFunc(func(_ context.Context, _ sshplan.CommandSpec, w io.Writer) (sshruntime.Process, error) {
		started++
		_, _ = fmt.Fprintln(w, "debug1: Local forwarding listening on 127.0.0.1 port 23001.")
		return child, nil
	})}
	tunnels, err := NewTunnels(ctx, repo.store, authority, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer tunnels.Close()
	first, err := tunnels.Acquire(ctx, "w1", conn.ID, "ssh-owner")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	if _, err := repo.store.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='ssh-owner'`); err != nil {
		t.Fatal(err)
	}
	if second, err := tunnels.Acquire(ctx, "w1", conn.ID, "ssh-owner"); err == nil || !strings.Contains(err.Error(), "disabled") {
		if second != nil {
			second.Release()
		}
		t.Fatal("cached native bypassed fresh actor denial", err)
	}
	if started != 1 || !child.alive() {
		t.Fatal("denied admission changed existing native ownership", started)
	}
	first.Release()
	if err := tunnels.Close(); err != nil {
		t.Fatal(err)
	}
	if child.alive() {
		t.Fatal("Close did not reap authorized cached native")
	}
}
