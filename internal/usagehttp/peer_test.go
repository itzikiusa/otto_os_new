package usagehttp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/usage"
	"otto/internal/usage/budget"
	"otto/internal/usage/model"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type peerProcess struct{ stopped atomic.Bool }

func (p *peerProcess) PID() int                   { return 424242 }
func (p *peerProcess) Alive() bool                { return !p.stopped.Load() }
func (p *peerProcess) Stop(context.Context) error { p.stopped.Store(true); return nil }

type peerStarter struct{ url string }

// The real starter prepares an actual data directory before reporting a server.
// This peer owns only synthetic test data; clone tests must not receive a
// nonexistent source merely because process/network boundaries are injected.
func (s peerStarter) Prepare(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	marker := filepath.Join(dir, "synthetic-peer-state")
	if _, err := os.Lstat(marker); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(marker, []byte("private synthetic peer state; never analytics user data"), 0600)
}

func (s peerStarter) Start(context.Context, string, string) (usage.Process, string, error) {
	return &peerProcess{}, s.url, nil
}
func livePeer(t *testing.T, h http.Handler, peer http.HandlerFunc) *usage.Engine {
	return livePeerOptions(t, h, peer, usage.EngineOptions{})
}
func livePeerOptions(t *testing.T, h http.Handler, peer http.HandlerFunc, opts usage.EngineOptions) *usage.Engine {
	t.Helper()
	server := httptest.NewServer(peer)
	t.Cleanup(server.Close)
	opts.Locate = func(*string) (string, error) { return "private-peer", nil }
	opts.ClickHouse = usage.ClickHouseOptions{Starter: peerStarter{server.URL}}
	engine := usage.StartEngine(context.Background(), usage.DefaultConfig(), t.TempDir(), opts)
	if e := engine.WaitReady(context.Background()); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { engine.Close() })
	hh := h.(*handler)
	hh.o.Engine = engine
	return engine
}
func TestSourceIngestRealManagerTokenWorkAndCost(t *testing.T) {
	h, _, _ := fixture(t, true, nil)
	hh := h.(*handler)
	s, e := hh.o.Sessions.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: "w", CreatedBy: "owner", Kind: sessionmodel.Agent, Provider: "claude", CWD: t.TempDir(), Meta: json.RawMessage(`{"work":{"repo_id":"repo","pr_number":-42,"origin":"review"}}`)})
	if e != nil {
		t.Fatal(e)
	}
	token, e := hh.o.Manager.MintIngestToken(s.ID)
	if e != nil {
		t.Fatal(e)
	}
	var mu sync.Mutex
	var got []model.Event
	engine := livePeer(t, h, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.URL.Query().Get("query"), "INSERT INTO usage_events FORMAT") {
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				var row model.Event
				if e := json.Unmarshal([]byte(line), &row); e != nil {
					t.Error(e)
				}
				mu.Lock()
				got = append(got, row)
				mu.Unlock()
			}
		}
	})
	for i, body := range []string{`{"model":"private-unknown","input_tokens":10,"cost_usd":-1}`, `{"kind":"tool","cost_usd":2.5}`} {
		r := httptest.NewRequest("POST", "/api/v1/ingest/usage", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Otto-Session", s.ID)
		r.Header.Set("X-Otto-Token", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 204 {
			t.Fatal(i, w.Code, w.Body.String())
		}
	}
	if !engine.FlushLegacy(context.Background(), true) {
		t.Fatal("flush failed")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatal(got)
	}
	for _, r := range got {
		if r.WorkspaceID != "w" || r.SessionID != s.ID || r.Provider != "claude" || r.RepoID != "repo" || r.PRNumber != "-42" || r.Origin != "review" {
			t.Fatal(r)
		}
	}
	if got[0].Kind != "completion" || got[0].InputTokens != 10 || got[0].CostUSD <= 0 || got[1].Kind != "tool" || got[1].CostUSD != 2.5 {
		t.Fatal(got)
	}
}
func TestSourceHTTPLabelAndWorkspaceCachesAndVisibility(t *testing.T) {
	h, s, _ := fixture(t, true, nil)
	hh := h.(*handler)
	row, e := hh.o.Sessions.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: "w", CreatedBy: "owner", Kind: sessionmodel.Agent, Provider: "claude", Title: "  visible title  ", CWD: t.TempDir(), Meta: json.RawMessage(`{"source":"product-plan"}`)})
	if e != nil {
		t.Fatal(e)
	}
	var scans atomic.Int32
	engine := livePeer(t, h, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "GROUP BY session_id") {
			scans.Add(1)
			v := usage.SessionTotals{SessionID: row.ID, WorkspaceID: "w", Provider: "claude", Events: 1, InputTokens: 10, TotalTokens: 10, CostUSD: .5}
			b, _ := json.Marshal(v)
			_, _ = w.Write(append(b, '\n'))
			_, _ = io.WriteString(w, `{"session_id":"not-visible","workspace_id":"other","provider":"x","events":1,"input_tokens":99,"output_tokens":0,"total_tokens":99,"cost_usd":1}`+"\n")
		}
	})
	gate, e := budget.New(s, engine)
	if e != nil {
		t.Fatal(e)
	}
	hh.o.Budgets = gate
	for i := 0; i < 2; i++ {
		w := request(h, "GET", "/workspaces/w/sessions/usage?days=30", "", "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var out workspaceUsage
		if e = json.Unmarshal(w.Body.Bytes(), &out); e != nil || !out.Available || len(out.Sessions) != 1 || out.Sessions[0].SessionID != row.ID || out.Sessions[0].TotalTokens != 10 {
			t.Fatal(out, e, w.Body.String())
		}
	}
	if scans.Load() != 1 {
		t.Fatal(scans.Load())
	}
	labels := hh.allSessions(context.Background())
	if len(labels) != 1 {
		t.Fatal(labels)
	}
	if _, e = s.Writer.Exec(`UPDATE sessions SET title='changed' WHERE id=?`, row.ID); e != nil {
		t.Fatal(e)
	}
	again := hh.allSessions(context.Background())
	if again[0].Title != "  visible title  " {
		t.Fatal(again)
	}
	rows := []usage.SessionUsage{{SessionID: row.ID, Model: "private-unpriced"}}
	hh.enrich(context.Background(), rows, labels)
	if rows[0].Title == nil || *rows[0].Title != "visible title" || rows[0].Kind == nil || *rows[0].Kind != "product" || rows[0].WorkspaceName == nil || *rows[0].WorkspaceName != "Workspace" || !rows[0].FallbackPriced {
		t.Fatal(rows)
	}
}

type installerFunc func(context.Context, string) (usage.InstallOutput, error)

func (f installerFunc) Install(ctx context.Context, dir string) (usage.InstallOutput, error) {
	return f(ctx, dir)
}
func TestSourceExplicitInstallAndCrosscheckInjectedOnly(t *testing.T) {
	h, s, _ := fixture(t, true, nil)
	hh := h.(*handler)
	var installs, crosschecks atomic.Int32
	var installed string
	engine := livePeerOptions(t, h, func(w http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) }, usage.EngineOptions{Installer: &usage.InstallOptions{Home: func() (string, error) { return t.TempDir(), nil }, Runner: installerFunc(func(ctx context.Context, dir string) (usage.InstallOutput, error) {
		installs.Add(1)
		installed = filepath.Join(dir, "clickhouse")
		if e := os.WriteFile(installed, []byte("private fixture; never executed"), 0700); e != nil {
			return usage.InstallOutput{}, e
		}
		return usage.InstallOutput{Success: true}, nil
	})}, CCUsage: &usage.CCUsageOptions{FindNPX: func() string { return "private-fixture-npx" }, Run: func(context.Context, string, []string) (json.RawMessage, error) {
		crosschecks.Add(1)
		return json.RawMessage(`{"daily":[]}`), nil
	}}})
	gate, e := budget.New(s, engine)
	if e != nil {
		t.Fatal(e)
	}
	hh.o.Budgets = gate
	w := request(h, "POST", "/usage/install", "", "")
	if w.Code != 200 || installs.Load() != 1 {
		t.Fatal(w.Code, w.Body.String(), installs.Load())
	}
	raw, e := settings.New(s).Get(context.Background(), "usage")
	if e != nil {
		t.Fatal(e)
	}
	cfg := usage.ConfigFromJSON(raw)
	if !cfg.Enabled || cfg.ClickHousePath == nil || *cfg.ClickHousePath != installed {
		t.Fatal(cfg)
	}
	w = request(h, "POST", "/usage/ccusage-check", `{"days":1}`, "application/json")
	if w.Code != 200 || crosschecks.Load() != 1 || !strings.Contains(w.Body.String(), `"ran":true`) {
		t.Fatal(w.Code, w.Body.String(), crosschecks.Load())
	}
}
func TestSourceIngestOpaqueNonASCIIHeaderIsNotText(t *testing.T) {
	h, s, _ := fixture(t, true, nil)
	hh := h.(*handler)
	row, e := hh.o.Sessions.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: "w", CreatedBy: "owner", Kind: sessionmodel.Agent, Provider: "claude", CWD: t.TempDir(), Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	opaque := "private-\u00e9"
	if _, e = s.Writer.Exec("UPDATE sessions SET id=? WHERE id=?", opaque, row.ID); e != nil {
		t.Fatal(e)
	}
	token, e := hh.o.Manager.MintIngestToken(opaque)
	if e != nil {
		t.Fatal(e)
	}
	var inserts atomic.Int32
	engine := livePeer(t, h, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if strings.HasPrefix(r.URL.Query().Get("query"), "INSERT INTO usage_events FORMAT") {
			inserts.Add(1)
		}
	})
	r := httptest.NewRequest("POST", "/api/v1/ingest/usage", strings.NewReader(`{"cost_usd":1}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Otto-Session", opaque)
	r.Header.Set("X-Otto-Token", token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !engine.FlushLegacy(context.Background(), true) {
		t.Fatal("flush")
	}
	if w.Code != 204 || inserts.Load() != 0 {
		t.Fatal(w.Code, inserts.Load())
	}
}
