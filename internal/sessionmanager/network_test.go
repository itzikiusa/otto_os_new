package sessionmanager

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/sessionnetwork"
	"otto/internal/sessionsrepo"
	"otto/internal/sshplan"
)

type fixtureTunnel struct{ closed atomic.Bool }

func (t *fixtureTunnel) LocalPort() uint16   { return 15432 }
func (t *fixtureTunnel) IsAlive() bool       { return !t.closed.Load() }
func (t *fixtureTunnel) LastStderr() *string { return nil }
func (t *fixtureTunnel) Close() error        { t.closed.Store(true); return nil }

type fixtureOpener struct{ latest *fixtureTunnel }

func (o *fixtureOpener) Open(context.Context, sshplan.TunnelConfig, sessionnetwork.Endpoint) (sessionnetwork.Tunnel, error) {
	t := &fixtureTunnel{}
	o.latest = t
	return t, nil
}
func TestActualSessionNetworkPreparationInjectsChildEnvAndRetiresTransport(t *testing.T) {
	m, repo, _, ws := fixture(t)
	ctx := context.Background()
	store := repo.Pool()
	if e := store.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, e := tx.Exec("UPDATE users SET is_root=1 WHERE id='owner'"); e != nil {
			return e
		}
		_, e := tx.Exec("INSERT INTO connections(id,workspace_id,name,kind,params_json,created_by,created_at) VALUES('fixture-ssh',?,'Fixture','ssh','{\"host\":\"fixture.invalid\",\"user\":\"fixture\"}','owner','2026-01-01T00:00:00Z')", ws.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	profiles := sessionnetwork.NewRepo(store)
	profile, e := profiles.Create(ctx, ws.ID, "owner", sessionnetwork.ProfileInput{Name: "Fixture", SSHConnectionID: "fixture-ssh", Endpoints: []sessionnetwork.Endpoint{{Name: "db", RemoteHost: "private.invalid", RemotePort: 5432, HostEnv: strPtr("PGHOST"), PortEnv: strPtr("PGPORT")}}})
	if e != nil {
		t.Fatal(e)
	}
	m.repo = sessionsrepo.New(store, sessionsrepo.Validators{NetworkProfile: func(ctx context.Context, workspace string, raw json.RawMessage) error {
		_, e := profiles.Selected(ctx, workspace, raw)
		return e
	}})
	opener := &fixtureOpener{}
	networks := sessionnetwork.New(store, sessionnetwork.Options{Opener: opener})
	defer networks.Close()
	m.options.Networks = networks
	provider := "fixture-network"
	raw, _ := json.Marshal(map[string]string{"network_profile_id": profile.ID})
	s, e := m.Create(ctx, ws, "owner", CreateRequest{Kind: sessionmodel.Connection, Provider: &provider, Meta: raw}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `printf '%s:%s' "$PGHOST" "$PGPORT" > "$HOME/network-child"; while IFS= read -r line; do :; done`}, CWD: &ws.RootPath, Env: [][2]string{{"HOME", ws.RootPath}, {"PGHOST", "stale"}, {"PGPORT", "1"}}})
	if e != nil {
		t.Fatal(e)
	}
	eventually(t, "actual child did not receive profile env", func() bool {
		b, _ := os.ReadFile(filepath.Join(ws.RootPath, "network-child"))
		return string(b) == "127.0.0.1:15432"
	})
	if status := m.NetworkStatus(s.ID); status.Status != "connected" || len(status.Endpoints) != 1 {
		t.Fatalf("active status=%+v", status)
	}
	transport := opener.latest
	if e = m.KillSession(ctx, s.ID); e != nil {
		t.Fatal(e)
	}
	if !transport.closed.Load() {
		t.Fatal("retired process leaked its network transport")
	}
	// A successful preparation followed by exec failure also owns cleanup.
	_, e = m.Create(ctx, ws, "owner", CreateRequest{Kind: sessionmodel.Connection, Provider: &provider, Meta: raw}, &pty.CommandSpec{Program: filepath.Join(ws.RootPath, "missing"), Args: []string{}, CWD: &ws.RootPath, Env: [][2]string{}})
	if e == nil || opener.latest == transport || !opener.latest.closed.Load() {
		t.Fatalf("failed spawn leaked prepared transport: %v", e)
	}
}
