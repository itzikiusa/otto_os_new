package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestAdminDBMountedSourceFlows(t *testing.T) {
	t.Parallel()
	f, token, _ := workbenchActualFixture(t)
	h := f.app.handler
	status(t, call(t, h, "GET", "/api/v1/admin/db/stats", "", "", nil), 401)
	r := call(t, h, "GET", "/api/v1/admin/db/stats", "", token, nil)
	status(t, r, 200)
	var got struct {
		Size       int64  `json:"size_bytes"`
		Free       int64  `json:"free_bytes"`
		Auto       int64  `json:"auto_vacuum"`
		Compacting bool   `json:"compacting"`
		Scheduled  bool   `json:"compaction_scheduled"`
		Estimate   uint64 `json:"estimated_offline_ms"`
	}
	if e := json.Unmarshal(r.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	stats, e := state.MaintenanceStats(context.Background(), f.store)
	if e != nil {
		t.Fatal(e)
	}
	if got.Size != stats.SizeBytes() || got.Free != stats.FreeBytes() || got.Auto != stats.AutoVacuum || got.Compacting || got.Estimate != state.EstimateOfflineCompactMS(stats) {
		t.Fatalf("stats not actual store: %+v", got)
	}
	head := call(t, h, "HEAD", "/api/v1/admin/db/stats", "", token, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != r.Header().Get("Content-Length") {
		t.Fatal("HEAD")
	}
	for _, body := range []string{`{}`, `{"confirm":false}`} {
		status(t, call(t, h, "POST", "/api/v1/admin/db/compact", body, token, nil), 400)
	}
	status(t, call(t, h, "POST", "/api/v1/admin/db/compact", `{"confirm":true,"at":"later"}`, token, nil), 422)
	db, e := adminDBPath(context.Background(), f.store)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, h, "POST", "/api/v1/admin/db/compact", `{"confirm":true,"at":"next_restart"}`, token, nil), 200)
	if !state.CompactionScheduled(db, stats) {
		t.Fatal("request not persisted")
	}
	status(t, call(t, h, "POST", "/api/v1/admin/db/compact", `{"confirm":true,"at":"cancel"}`, token, nil), 200)
	if state.CompactionScheduled(db, stats) {
		t.Fatal("cancel not persisted")
	}
	r = call(t, h, "POST", "/api/v1/admin/db/compact", `{"confirm":true}`, token, nil)
	status(t, r, 200)
	var report state.CompactReport
	if e = json.Unmarshal(r.Body.Bytes(), &report); e != nil {
		t.Fatal(e)
	}
	if report.AutoVacuum != 2 {
		t.Fatal(report)
	}
	var audits int
	if e = f.store.Reader.QueryRow("SELECT count(*) FROM audit_log WHERE action IN ('db.compact','db.compact_scheduled','db.compact_cancelled')").Scan(&audits); e != nil {
		t.Fatal(e)
	}
	if audits != 3 {
		t.Fatal(audits)
	}
	for _, p := range []string{"/api/v1/admin/db/stats", "/api/v1/admin/db/compact"} {
		r = call(t, h, "PUT", p, `bad`, token, nil)
		status(t, r, 405)
		if r.Header().Get("Allow") == "" {
			t.Fatal("Allow")
		}
	}
}
func TestAdminDBRootAndExtractionOrder(t *testing.T) {
	t.Parallel()
	f, _, _ := workbenchActualFixture(t)
	_, token := seedAccount(t, f, "db-admin-nonroot", false)
	// Without settings:admin, even a malformed body is denied by route policy.
	status(t, call(t, f.app.handler, "POST", "/api/v1/admin/db/compact", `{`, token, nil), 403)
	// Root still receives source extractor failures before handler confirmation.
	_, root := seedAccount(t, f, "db-root", true)
	status(t, call(t, f.app.handler, "POST", "/api/v1/admin/db/compact", `{`, root, nil), 400)
	r := call(t, f.app.handler, "POST", "/api/v1/admin/db/compact", `{"confirm":true}`, root, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	status(t, r, 415)
}
func TestOfflineBootValidationBarrier(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "otto.db")
	if e := os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	store, e := openDaemonStateWithCompaction(context.Background(), p, nil)
	if e == nil || store != nil {
		t.Fatal("validation profile opened")
	}
	if _, e = os.Stat(p); !os.IsNotExist(e) {
		t.Fatal("validation profile mutated")
	}
}

func TestAdminDBAuthorityMatrix(t *testing.T) {
	t.Parallel()
	f, token, _ := workbenchActualFixture(t)
	ctx := context.Background()
	root, e := auth.New(f.store).Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(f.store).Create(ctx, "Admin db tokens", t.TempDir(), root.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "No process", CWD: ws.RootPath, CreatedBy: root.EffectiveUser.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := auth.New(f.store).IssueSessionAPIToken(ctx, root.EffectiveUser.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	user, granted := seedAccount(t, f, "db-granted", false)
	if e = access.NewGrantsRepo(f.store).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Settings, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/admin/db/stats", "", granted, nil), 403)
	status(t, call(t, f.app.handler, "POST", "/api/v1/admin/db/compact", `{"confirm":null}`, granted, nil), 422)
	status(t, call(t, f.app.handler, "POST", "/api/v1/admin/db/compact", `{"confirm":true}`, granted, nil), 403)
	status(t, call(t, f.app.handler, "PURGE", "/api/v1/admin/db/stats", "", granted, nil), 405)
	status(t, call(t, f.app.handler, "GET", "/api/v1/admin/db/stats", "", managed, nil), 200)
	for _, p := range []string{"/api/v1/admin/db/stats", "/api/v1/admin/db/compact"} {
		r := call(t, f.app.handler, "PURGE", p, `{`, managed, nil)
		status(t, r, 403)
		if !strings.Contains(r.Body.String(), "cannot administer Otto") {
			t.Fatal(r.Body.String())
		}
	}
	r := call(t, f.app.handler, "POST", "/api/v1/admin/db/compact", `{`, managed, nil)
	status(t, r, 403)
	if !strings.Contains(r.Body.String(), "cannot administer Otto") {
		t.Fatal(r.Body.String())
	}
	status(t, call(t, f.app.handler, "OPTIONS", "/api/v1/admin/db/compact", "", "", nil), 200)
}
func TestAdminDBCloseJoinsOriginalBodyCallback(t *testing.T) {
	t.Parallel()
	f, token, _ := workbenchActualFixture(t)
	b := &ingressHeldCloseBody{entered: make(chan struct{}), closing: make(chan struct{}), readReleased: make(chan struct{}), closeReleased: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(b.closeReleased) }) }
	defer release()
	r := httptest.NewRequest("POST", "/api/v1/admin/db/compact", nil)
	r.Host = "localhost"
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	r.Body = b
	handled := make(chan struct{})
	go func() { defer close(handled); f.app.handler.ServeHTTP(httptest.NewRecorder(), r) }()
	ingressWait(t, b.entered, "admin compact JSON body")
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	ingressWait(t, b.closing, "admin original body close")
	select {
	case <-closed:
		t.Fatal("app returned before callback joined")
	default:
	}
	if _, e := state.MaintenanceStats(context.Background(), f.store); e != nil {
		t.Fatal("borrowed store released before request joined", e)
	}
	release()
	ingressWait(t, closed, "admin app close")
	ingressWait(t, handled, "admin request join")
	status(t, call(t, f.app.handler, "GET", "/api/v1/admin/db/stats", "", token, nil), 503)
}

func TestOfflineBootRealSwapOpenConfirmAndMigrationFailureRecovery(t *testing.T) {
	for _, failOpen := range []bool{false, true} {
		t.Run(fmt.Sprint(failOpen), func(t *testing.T) {
			ctx := context.Background()
			s, e := featureFixtureStore(ctx, t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			db, e := adminDBPath(ctx, s)
			if e != nil {
				s.Close()
				t.Fatal(e)
			}
			if _, e = s.Writer.Exec(`CREATE TABLE private_offline_preserve(id INTEGER PRIMARY KEY,data BLOB);INSERT INTO private_offline_preserve VALUES(1,zeroblob(8192));INSERT INTO private_offline_preserve VALUES(2,zeroblob(1048576));DELETE FROM private_offline_preserve WHERE id=2`); e != nil {
				s.Close()
				t.Fatal(e)
			}
			if e = s.Close(); e != nil {
				t.Fatal(e)
			}
			if e = state.RequestCompaction(db); e != nil {
				t.Fatal(e)
			}
			if failOpen {
				fail := errors.New("private migration failure")
				opened, e := openDaemonStateWithCompactionUsing(ctx, db, nil, func(context.Context, string) (*state.Store, error) {
					if _, e := os.Stat(db + ".compact-swapped"); e != nil {
						t.Fatal("opener did not follow real swap", e)
					}
					return nil, fail
				})
				if !errors.Is(e, fail) || opened != nil {
					t.Fatal(e)
				}
				if _, e = os.Stat(db + ".precompact"); e != nil {
					t.Fatal("failed open confirmed old data", e)
				}
			}
			opened, e := openDaemonStateWithCompaction(ctx, db, nil)
			if e != nil {
				t.Fatal(e)
			}
			defer opened.Close()
			var n int
			if e = opened.Reader.QueryRow(`SELECT count(*) FROM private_offline_preserve WHERE id=1 AND length(data)=8192`).Scan(&n); e != nil || n != 1 {
				t.Fatal("boot lost original data", n, e)
			}
			for _, suffix := range []string{".compact-swapped", ".precompact", ".compact-tmp", ".compact-requested"} {
				if _, e = os.Stat(db + suffix); !os.IsNotExist(e) {
					t.Fatal("boot retained artifact", suffix, e)
				}
			}
			if failOpen {
				if _, e = os.Stat(db + ".compact-failed"); e != nil {
					t.Fatal("rollback failure guard", e)
				}
			}
		})
	}
}
