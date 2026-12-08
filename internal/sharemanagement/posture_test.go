package sharemanagement

import (
	"context"
	"encoding/json"
	"otto/internal/settings"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

type postureFixtureView struct {
	port uint16
	live bool
}

func (v *postureFixtureView) LivePort() (uint16, bool) { return v.port, v.live }
func TestPostureActualSettingsAreDesiredAndViewsArePerApplication(t *testing.T) {
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	put := func(raw string) {
		t.Helper()
		if e := settings.New(s).Put(ctx, "network_listener", json.RawMessage(raw)); e != nil {
			t.Fatal(e)
		}
	}
	put(`{"enabled":true,"port":7701}`)
	a, b := &postureFixtureView{7701, true}, &postureFixtureView{7701, false}
	p, e := SecurityPosture(ctx, s, a, "http://127.0.0.1:7700")
	if e != nil || !p.NetworkListener || p.NetworkListenerPort == nil || *p.NetworkListenerPort != 7701 || p.LoopbackOnly || p.NetworkListenerRestartRequired {
		t.Fatal(p, e)
	}
	p, e = SecurityPosture(ctx, s, b, "http://127.0.0.1:7700")
	if e != nil || p.NetworkListener || p.NetworkListenerPort != nil || !p.LoopbackOnly || !p.NetworkListenerRestartRequired {
		t.Fatal(p, e)
	}
	p, e = SecurityPosture(ctx, s, nil, "http://127.0.0.1:7700")
	if e != nil || p.NetworkListener || !p.NetworkListenerRestartRequired {
		t.Fatal(p, e)
	}
	for _, tc := range []struct {
		setting, base string
		port          uint16
		live, restart bool
	}{
		{`{"enabled":true}`, "http://127.0.0.1:7701", 7701, true, false},
		{`{"enabled":true,"port":7701.0}`, "http://127.0.0.1:7701", 7701, true, false},
		{`{"enabled":true,"port":65536}`, "http://127.0.0.1:+7701", 7701, true, false},
		{`{"enabled":true,"port":0}`, "http://127.0.0.1:7701", 0, true, false},
		{`{"enabled":true}`, "malformed", 7701, true, true},
		{`{"enabled":false,"port":7701}`, "http://127.0.0.1:7701", 7701, true, true},
		{`{"enabled":"true","port":7701}`, "http://127.0.0.1:7701", 0, false, false},
		{`[]`, "http://127.0.0.1:7701", 0, false, false},
	} {
		put(tc.setting)
		p, e = SecurityPosture(ctx, s, &postureFixtureView{tc.port, tc.live}, tc.base)
		if e != nil || p.NetworkListenerRestartRequired != tc.restart {
			t.Fatal(tc, p, e)
		}
	}
}
func TestPostureActualActiveAPITokenCountAndNullableJSON(t *testing.T) {
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if _, e = s.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES('u','u','fixture','u',1,'2026-01-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		id, kind, expiry string
		revoked          int
	}{{"api", "api", "2099-01-01T00:00:00Z", 0}, {"revoked-api", "api", "2099-01-01T00:00:00Z", 1}, {"expired", "api", "2000-01-01T00:00:00Z", 0}, {"share", "share", "2099-01-01T00:00:00Z", 0}} {
		if _, e = s.Writer.Exec(`INSERT INTO auth_sessions(id,user_id,token_hash,created_at,expires_at,last_seen_at,kind,revoked)VALUES(?,'u',?,'2026-01-01T00:00:00Z',?,'2026-01-01T00:00:00Z',?,?)`, tc.id, tc.id, tc.expiry, tc.kind, tc.revoked); e != nil {
			t.Fatal(e)
		}
	}
	p, e := SecurityPosture(ctx, s, nil, "http://127.0.0.1:7700")
	if e != nil || p.ActiveAPITokens != 2 {
		t.Fatal(p, e)
	}
	raw, e := json.Marshal(p)
	if e != nil || string(raw) != `{"network_listener":false,"network_listener_port":null,"loopback_only":true,"network_listener_restart_required":false,"active_api_tokens":2}` {
		t.Fatal(string(raw), e)
	}
}
