//go:build apiclientssh

package apiclient

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"otto/internal/connectionaccess"
	"otto/internal/connectionsrepo"
	"otto/internal/events"
	"otto/internal/sshruntime"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Root-only: the pinned synthetic SSH protocol child is an actual OS process,
// not a remote login/provider or a replacement tunnel owner.
func TestActualAPIStreamSSHRetainsSSELeaseAcrossCacheExpiry(t *testing.T) {
	binary, expected := os.Getenv("OTTO_API_SSH_FIXTURE_BINARY"), os.Getenv("OTTO_API_SSH_FIXTURE_SHA256")
	if !filepath.IsAbs(binary) || len(expected) != 64 {
		t.Fatal("explicit owned SSH fixture artifact and mandatory SHA required")
	}
	artifact, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(artifact)
	if hex.EncodeToString(digest[:]) != expected {
		t.Fatal("owned fixture SHA mismatch")
	}
	private := t.TempDir()
	bin := filepath.Join(private, "bin")
	if err = os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(bin, "ssh"), artifact, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", private)
	t.Setenv("PATH", bin)
	released := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(released) }) }
	defer unblock()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "only-at-bastion.invalid" {
			t.Error("unexpected route", r.Host)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		io.WriteString(w, "data: before\n\n")
		w.(http.Flusher).Flush()
		if r.URL.Path == "/active" {
			select {
			case <-released:
			case <-r.Context().Done():
				return
			}
		}
		io.WriteString(w, "data: after\n\n")
	}))
	defer peer.Close()
	target, _ := url.Parse(peer.URL)
	t.Setenv("OTTO_API_SSH_FIXTURE_TARGET", target.Host)
	repo := testRepo(t)
	_, err = repo.store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('ssh-owner','ssh-owner','synthetic','Synthetic',0,'2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := connectionsrepo.New(repo.store).Create(context.Background(), connectionsrepo.NewConnection{Name: "Private", Kind: connectionsrepo.SSH, CreatedBy: "ssh-owner", Params: json.RawMessage(`{"host":"jump.invalid","user":"synthetic"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.store.Writer.Exec(`DELETE FROM resource_access_policies WHERE resource_kind='connection' AND resource_id=?`, conn.ID); err != nil {
		t.Fatal(err)
	}
	authority, err := connectionaccess.New(repo.store)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	tunnels, err := NewTunnels(ctx, repo.store, authority, sshruntime.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer tunnels.Close()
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
	p, err := e.PrepareStream(ctx, "w1", Actor{UserID: "legacy-actor"}, ExecuteRequest{Method: "GET", URL: "http://only-at-bastion.invalid/active", SSHConnectionID: &conn.ID})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	response, err := p.OpenSSE()
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	line, err := reader.ReadString('\n')
	if err != nil || line != "data: before\n" {
		t.Fatal(line, err)
	}
	if line, err = reader.ReadString('\n'); err != nil || line != "\n" {
		t.Fatal(line, err)
	}
	tunnels.mu.Lock()
	var old *apiTunnelEntry
	for _, v := range tunnels.cache {
		old = v
		v.used = time.Now().Add(-601 * time.Second)
	}
	tunnels.mu.Unlock()
	if old == nil {
		t.Fatal("no actual cached child")
	}
	next, err := e.PrepareStream(ctx, "w1", Actor{UserID: "legacy-actor"}, ExecuteRequest{Method: "GET", URL: "http://only-at-bastion.invalid/fresh", SSHConnectionID: &conn.ID})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	fresh, err := next.OpenSSE()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(fresh.Body)
	fresh.Body.Close()
	next.Close()
	if err != nil || string(raw) != "data: before\n\ndata: after\n\n" || !old.native.IsAlive() {
		t.Fatal("replacement interrupted retained stream", string(raw), err)
	}
	unblock()
	raw, err = io.ReadAll(reader)
	response.Body.Close()
	p.Close()
	if err != nil || string(raw) != "data: after\n\n" {
		t.Fatal(string(raw), err)
	}
	if old.native.IsAlive() {
		t.Fatal("retired released child not reaped")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	if err = tunnels.Close(); err != nil {
		t.Fatal(err)
	}
}
