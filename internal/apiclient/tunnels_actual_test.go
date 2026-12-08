//go:build apiclientssh

package apiclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/connectionaccess"
	"otto/internal/connectionsrepo"
	"otto/internal/events"
	"otto/internal/sshruntime"
)

// This root-only gate executes the actual OSStarter and process owner against
// a pinned private SSH-protocol fixture. It is not a remote SSH/server claim.
func TestActualAPISSHCacheRetainsHTTPAndSourceEvictionNegativeControl(t *testing.T) {
	original := os.Getenv("OTTO_API_SSH_FIXTURE_BINARY")
	expected := os.Getenv("OTTO_API_SSH_FIXTURE_SHA256")
	if !filepath.IsAbs(original) || len(expected) != 64 {
		t.Fatal("explicit owned fixture binary and SHA256 required")
	}
	artifact, err := os.ReadFile(original)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(artifact)
	if hex.EncodeToString(digest[:]) != expected {
		t.Fatal("owned fixture artifact hash mismatch")
	}
	for _, sourceEviction := range []bool{false, true} {
		t.Run(map[bool]string{false: "retained_active_lease", true: "source_eviction_negative_control"}[sourceEviction], func(t *testing.T) {
			private := t.TempDir()
			bin := filepath.Join(private, "bin")
			if err := os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(bin, "ssh"), artifact, 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin)
			t.Setenv("HOME", private)
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			var mu sync.Mutex
			hosts := []string{}
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				hosts = append(hosts, r.Host)
				mu.Unlock()
				if r.URL.Path == "/active" {
					w.WriteHeader(200)
					w.(http.Flusher).Flush()
					close(entered)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				_, _ = io.WriteString(w, "private-far-end")
			}))
			defer peer.Close()
			parsed, _ := url.Parse(peer.URL)
			t.Setenv("OTTO_API_SSH_FIXTURE_TARGET", parsed.Host)
			repo := testRepo(t)
			if _, err := repo.store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('ssh-owner','ssh-owner','synthetic','Synthetic',0,'2026-01-01T00:00:00Z')`); err != nil {
				t.Fatal(err)
			}
			conn, err := connectionsrepo.New(repo.store).Create(context.Background(), connectionsrepo.NewConnection{Name: "Private bastion", Kind: connectionsrepo.SSH, CreatedBy: "ssh-owner", Params: json.RawMessage(`{"host":"jump.invalid","user":"synthetic"}`)})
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
			executor, err := NewExecutorWithOptions(repo, &memorySecrets{values: map[string]string{}}, bus, ExecutorOptions{Tunnels: tunnels})
			if err != nil {
				t.Fatal(err)
			}
			defer executor.Close()
			type outcome struct {
				response Response
				err      error
			}
			finished := make(chan outcome, 1)
			go func() {
				response, err := executor.Execute(ctx, "w1", "legacy-actor", ExecuteRequest{Method: "GET", URL: "http://only-at-bastion.invalid/active", SSHConnectionID: &conn.ID})
				finished <- outcome{response, err}
			}()
			select {
			case <-entered:
			case result := <-finished:
				t.Fatal("actual tunnel did not deliver request", result)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			tunnels.mu.Lock()
			var old *apiTunnelEntry
			for _, entry := range tunnels.cache {
				old = entry
				entry.used = time.Now().Add(-601 * time.Second)
			}
			tunnels.mu.Unlock()
			if old == nil {
				t.Fatal("actual cached child missing")
			}
			if sourceEviction {
				// Exact negative policy operation: source retains only the URL and drops
				// its last cached Arc on expiry. Closing that same native owner must abort
				// the delivered HTTP body, rather than masquerading as a successful send.
				if err := old.native.Close(); err != nil {
					t.Fatal(err)
				}
				select {
				case result := <-finished:
					if result.err == nil {
						t.Fatal("source eviction failed to interrupt old active send", result.response)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			} else {
				fresh, err := executor.Execute(ctx, "w1", "legacy-actor", ExecuteRequest{Method: "GET", URL: "http://only-at-bastion.invalid/fresh", SSHConnectionID: &conn.ID})
				if err != nil || fresh.Body != "private-far-end" || !old.native.IsAlive() {
					t.Fatal("replacement killed admitted tunnel", fresh, err)
				}
				unblock()
				select {
				case result := <-finished:
					if result.err != nil || result.response.Body != "private-far-end" {
						t.Fatal(result.response, result.err)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if old.native.IsAlive() {
					t.Fatal("released retired native child not reaped")
				}
			}
			unblock()
			if err := executor.Close(); err != nil {
				t.Fatal(err)
			}
			if err := tunnels.Close(); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			for _, host := range hosts {
				if !strings.HasPrefix(host, "only-at-bastion.invalid") {
					t.Fatal("unexpected target routing")
				}
			}
		})
	}
}
