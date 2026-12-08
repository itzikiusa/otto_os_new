package telemetryhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/telemetry"
	"otto/internal/telemetrycollector"
	"otto/internal/usage"
	"path/filepath"
	"strings"
	"testing"
)

// This is the real buffer-only service for source extraction/ingestion tests,
// not a managed startup/readiness fixture. No native or collector is started.
func fixture(t *testing.T, isRoot bool) (http.Handler, *telemetrycollector.Service, *settings.SettingsRepo) {
	t.Helper()
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	cfg := usage.DefaultConfig()
	cfg.Enabled = false
	engine := usage.StartEngine(ctx, cfg, t.TempDir(), usage.EngineOptions{Locate: func(*string) (string, error) { return "", nil }})
	t.Cleanup(func() { engine.Close() })
	service, err := telemetrycollector.New(engine, t.TempDir(), telemetry.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { service.Close(context.Background()) })
	repo := settings.New(store)
	user := identity.User{ID: "owner", IsRoot: isRoot}
	h, err := New(Options{Service: service, Settings: repo, Resolve: func(*http.Request) (auth.Context, error) {
		return auth.Context{RealUser: user, EffectiveUser: user}, nil
	}, Guard: func(*http.Request, auth.Context) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	return h, service, repo
}
func request(h http.Handler, method, path, body, media string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	if media != "" {
		r.Header.Set("Content-Type", media)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestSourceRootExtractionAndDisabledIngestion(t *testing.T) {
	h, service, _ := fixture(t, false)
	if w := request(h, "GET", "/telemetry/config", "", ""); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request(h, "PUT", "/telemetry/config", "{", "application/json"); w.Code != 400 {
		t.Fatal("source extraction precedes require_root", w.Code, w.Body.String())
	}
	if w := request(h, "PUT", "/telemetry/config", "{}", "application/json"); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	h, service, _ = fixture(t, true)
	span := telemetry.NewSpanRecord("ui.navigation", "agents", 12)
	raw, _ := json.Marshal(map[string]any{"spans": []telemetry.SpanRecord{span}})
	if w := request(h, "POST", "/telemetry/ingest", string(raw), "application/json"); w.Code != 200 || w.Body.String() != `{"accepted":0}` {
		t.Fatal(w.Code, w.Body.String())
	}
	if service.Status().Queued != 0 {
		t.Fatal("disabled ingestion queued")
	}
	span.Name = "private-project"
	raw, _ = json.Marshal(map[string]any{"spans": []telemetry.SpanRecord{span}})
	if w := request(h, "POST", "/telemetry/ingest", string(raw), "application/json"); w.Code != 400 || !strings.Contains(w.Body.String(), "Unsupported UI telemetry operation") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceIngestAtomicPrivacyAndBodyContract(t *testing.T) {
	h, s, _ := fixture(t, true)
	cfg := s.Config()
	cfg.Enabled = true
	if err := s.Configure(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	good := telemetry.NewSpanRecord("ui.navigation", "git", 1)
	bad := good
	bad.Attributes = map[string]any{"http.route": "/secret"}
	raw, _ := json.Marshal(map[string]any{"spans": []telemetry.SpanRecord{good, bad}})
	if w := request(h, "POST", "/telemetry/ingest", string(raw), "application/json"); w.Code != 400 || s.Status().Queued != 0 {
		t.Fatal(w.Code, w.Body.String(), s.Status())
	}
	for _, tc := range []struct {
		body, media string
		status      int
	}{{`{"spans":[],"unknown":null}`, "application/json", 422}, {`{"spans":[],"spans":[]}`, "application/json", 422}, {`{"spans":[]}`, "text/plain", 415}, {strings.Repeat(" ", 131073), "application/json", 413}} {
		if w := request(h, "POST", "/telemetry/ingest", tc.body, tc.media); w.Code != tc.status {
			t.Fatal(tc.status, w.Code, w.Body.String())
		}
	}
	raw, _ = json.Marshal(map[string]any{"spans": []telemetry.SpanRecord{good}})
	if w := request(h, "POST", "/telemetry/ingest", string(raw), "application/json"); w.Code != 200 || w.Body.String() != `{"accepted":1}` || s.Status().Queued != 1 {
		t.Fatal(w.Code, w.Body.String(), s.Status())
	}
}
func TestSourceSettingsPersistBeforeConfigureAndSemanticValidation(t *testing.T) {
	h, s, repo := fixture(t, true)
	if w := request(h, "PUT", "/telemetry/config", `{"traces_days":0}`, "application/json"); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if raw, err := repo.Get(context.Background(), "application_telemetry"); err != nil || raw != nil {
		t.Fatal(string(raw), err)
	}
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w := request(h, "PUT", "/telemetry/config", `{"traces_days":2}`, "application/json"); w.Code != 502 {
		t.Fatal("closed configure should fail after persistence", w.Code, w.Body.String())
	}
	raw, err := repo.Get(context.Background(), "application_telemetry")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := telemetry.DecodeConfig(raw)
	if err != nil || cfg.TracesDays != 2 {
		t.Fatal("write-before-configure lost", string(raw), err)
	}
}
func TestSourceRouteShapesHEADAndQuery(t *testing.T) {
	h, _, _ := fixture(t, true)
	for _, path := range []string{"config", "status", "suggestions", "profile"} {
		w := request(h, "HEAD", "/telemetry/"+path, "", "")
		if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{{"DELETE", "/telemetry/config", "", 405}, {"GET", "/telemetry/config/", "", 404}, {"GET", "/telemetry/overview?hours=1&hours=2", "", 400}, {"GET", "/telemetry/overview?hours=-1", "", 400}, {"GET", "/telemetry/traces/%FF", "", 400}, {"POST", "/telemetry/ingest/", "{}", 404}, {"POST", "/telemetry/profile", "", 502}, {"GET", "/telemetry/traces/not-id", "", 502}} {
		if w := request(h, tc.method, tc.path, tc.body, "application/json"); w.Code != tc.code {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
}

func TestSourceUnsupportedUIErrorHasSingleCorePrefix(t *testing.T) {
	h, _, _ := fixture(t, true)
	span := telemetry.NewSpanRecord("private-project", "agents", 1)
	raw, _ := json.Marshal(map[string]any{"spans": []telemetry.SpanRecord{span}})
	w := request(h, "POST", "/telemetry/ingest", string(raw), "application/json")
	var body struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Message != "invalid: Unsupported UI telemetry operation" {
		t.Fatal(body.Message)
	}
}

func TestSourceProducerFixtureAndAtomicRouteNames(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/contracts/ui-ingest.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Requests      []struct{ Name, Component string }
		RejectedNames []string `json:"rejected_names"`
	}
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	spans := []telemetry.SpanRecord{telemetry.NewSpanRecord("ui.navigation", "git", 12), telemetry.NewSpanRecord("ui.render", "git", 2)}
	for _, request := range fixture.Requests {
		s := telemetry.NewSpanRecord(request.Name, request.Component, 1)
		s.Kind = "client"
		spans = append(spans, s)
	}
	if err = ValidateUI(spans); err != nil {
		t.Fatal(err)
	}
	for _, name := range fixture.RejectedNames {
		spans[len(spans)-1].Name = name
		if err = ValidateUI(spans); err == nil {
			t.Fatal("accepted", name)
		}
	}
	spans[len(spans)-1].Name = strings.Repeat("x", 97)
	if ValidateUI(spans) == nil {
		t.Fatal("overlong name accepted")
	}
	spans[len(spans)-1].Name = "http.client"
	spans[len(spans)-1].Component = "private-project"
	if ValidateUI(spans) == nil {
		t.Fatal("private component accepted")
	}
	span := telemetry.NewSpanRecord("ui.navigation", "agents", 12)
	if ValidateUI([]telemetry.SpanRecord{span}) != nil {
		t.Fatal("valid span refused")
	}
	span.Name = "private-project-name"
	if ValidateUI([]telemetry.SpanRecord{span}) == nil {
		t.Fatal("dynamic name accepted")
	}
	span.Name = "ui.navigation"
	span.Attributes["http.route"] = "/secrets"
	if ValidateUI([]telemetry.SpanRecord{span}) == nil {
		t.Fatal("private route accepted")
	}
	batch := make([]telemetry.SpanRecord, 101)
	for i := range batch {
		batch[i] = telemetry.NewSpanRecord("ui.navigation", "agents", 1)
	}
	if ValidateUI(batch) == nil {
		t.Fatal("101 span batch accepted")
	}
}
func TestSourceResponsePreservesSafeSymbolsAndNumberLexemes(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	write(w, r, 200, telemetry.NativeProfile{CapturedAt: 9007199254740993, DurationSeconds: 3, Format: "macos-sampled-stacks", Frames: []string{"1 hot<T>&"}})
	if strings.Contains(w.Body.String(), `\u003c`) || strings.Contains(w.Body.String(), `\u0026`) || !strings.Contains(w.Body.String(), "1 hot<T>&") {
		t.Fatal(w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"captured_at":9007199254740993`) {
		t.Fatal("integer response lexeme rounded", w.Body.String())
	}
}
