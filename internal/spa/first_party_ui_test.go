package spa

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func writeVerifiedWorkerFixture(t *testing.T, root, slug, version string, uiFiles map[string][]byte) (uiManifestRaw []byte, uiManifestSHA string) {
	t.Helper()
	pkgDir := filepath.Join(root, slug, "versions", version)
	uiDir := filepath.Join(pkgDir, "ui")
	if err := os.MkdirAll(uiDir, 0755); err != nil {
		t.Fatal(err)
	}
	assets := make(map[string]string, len(uiFiles))
	for rel, content := range uiFiles {
		dst := filepath.Join(uiDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, content, 0644); err != nil {
			t.Fatal(err)
		}
		assets[rel] = shaHex(content)
	}
	uiManifestObj := map[string]any{
		"schema":      1,
		"plugin":      slug,
		"routes":      map[string]any{slug: map[string]any{"file": slug + ".mjs", "export": "default", "source": "modules/" + slug + "/Page.svelte"}},
		"embeds":      map[string]any{},
		"styles":      []string{slug + "-ui.css"},
		"hostModules": []string{"svelte/internal/client"},
		"assets":      assets,
	}
	var err error
	uiManifestRaw, err = json.Marshal(uiManifestObj)
	if err != nil {
		t.Fatal(err)
	}
	uiManifestSHA = shaHex(uiManifestRaw)
	if err := os.WriteFile(filepath.Join(uiDir, "manifest.json"), uiManifestRaw, 0644); err != nil {
		t.Fatal(err)
	}

	exeName := fmt.Sprintf("otto-plugin-%s-%s-%s", slug, runtime.GOOS, runtime.GOARCH)
	exeBytes := []byte("verified-worker-" + slug + "-" + version)
	exeSHA := shaHex(exeBytes)
	if err := os.WriteFile(filepath.Join(pkgDir, exeName), exeBytes, 0755); err != nil {
		t.Fatal(err)
	}

	pkgManifestObj := map[string]any{
		"schema":          1,
		"plugin":          slug,
		"version":         version,
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"host_abi":        1,
		"worker_protocol": 1,
		"executable":      map[string]any{"file": exeName, "sha256": exeSHA},
		"ui":              map[string]any{"manifest": "ui/manifest.json", "sha256": uiManifestSHA},
	}
	pkgManifestRaw, err := json.Marshal(pkgManifestObj)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "otto-plugin.json"), pkgManifestRaw, 0644); err != nil {
		t.Fatal(err)
	}

	activeObj := map[string]any{
		"version": version,
		"asset":   exeName,
		"sha256":  exeSHA,
		"package": map[string]any{
			"manifest":       "otto-plugin.json",
			"sha256":         shaHex(pkgManifestRaw),
			"archive_sha256": shaHex([]byte("archive-" + slug + "-" + version)),
		},
	}
	activeRaw, err := json.Marshal(activeObj)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, slug, "active.json"), activeRaw, 0644); err != nil {
		t.Fatal(err)
	}
	return uiManifestRaw, uiManifestSHA
}

func writeVerifiedUIOnlyFixture(t *testing.T, root, slug, version, baseTag string, uiFiles map[string][]byte) (uiManifestRaw []byte, uiManifestSHA string) {
	t.Helper()
	pkgDir := filepath.Join(root, slug, "versions", version)
	uiDir := filepath.Join(pkgDir, "ui")
	if err := os.MkdirAll(uiDir, 0755); err != nil {
		t.Fatal(err)
	}
	assets := make(map[string]string, len(uiFiles))
	for rel, content := range uiFiles {
		dst := filepath.Join(uiDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, content, 0644); err != nil {
			t.Fatal(err)
		}
		assets[rel] = shaHex(content)
	}
	uiManifestObj := map[string]any{
		"schema":      1,
		"plugin":      slug,
		"routes":      map[string]any{slug: map[string]any{"file": slug + ".mjs", "export": "default", "source": "modules/home/HomePage.svelte"}},
		"embeds":      map[string]any{},
		"styles":      []string{slug + "-ui.css"},
		"hostModules": []string{"svelte/internal/client"},
		"assets":      assets,
	}
	var err error
	uiManifestRaw, err = json.Marshal(uiManifestObj)
	if err != nil {
		t.Fatal(err)
	}
	uiManifestSHA = shaHex(uiManifestRaw)
	if err := os.WriteFile(filepath.Join(uiDir, "manifest.json"), uiManifestRaw, 0644); err != nil {
		t.Fatal(err)
	}
	pkgManifestObj := map[string]any{
		"schema":   2,
		"kind":     "ui_only",
		"plugin":   slug,
		"version":  version,
		"host_abi": 1,
		"ui":       map[string]any{"manifest": "ui/manifest.json", "sha256": uiManifestSHA},
	}
	pkgManifestRaw, err := json.Marshal(pkgManifestObj)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "otto-plugin.json"), pkgManifestRaw, 0644); err != nil {
		t.Fatal(err)
	}
	activeObj := map[string]any{
		"kind":    "ui_only",
		"version": version,
		"package": map[string]any{
			"manifest":       "otto-plugin.json",
			"sha256":         shaHex(pkgManifestRaw),
			"archive_sha256": shaHex([]byte("archive-" + slug + "-" + version)),
		},
		"source": map[string]any{
			"tag":               baseTag,
			"commit":            strings.Repeat("a", 40),
			"ui_archive_sha256": shaHex([]byte("ui-archive-" + slug + "-" + version)),
		},
	}
	activeRaw, err := json.Marshal(activeObj)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, slug, "active.json"), activeRaw, 0644); err != nil {
		t.Fatal(err)
	}
	return uiManifestRaw, uiManifestSHA
}

func TestInstalledPluginImportMapLoadsSharedTargetOncePerValidation(t *testing.T) {
	const shared = "assets/otto-host-abi-12345678.js"
	const separate = "assets/otto-host-abi-87654321.js"
	raw := []byte(`{"scopes":{
		"/first-party-plugins/agents/":{"first":"/assets/otto-host-abi-12345678.js","second":"/assets/otto-host-abi-12345678.js"},
		"/first-party-plugins/home/":{"first":"/assets/otto-host-abi-12345678.js","other":"/assets/otto-host-abi-87654321.js"}
	}}`)
	files := map[string][]byte{
		firstPartyImportMapAsset: raw,
		shared:                   []byte("export const shared = 1;"),
		separate:                 []byte("export const separate = 1;"),
	}
	reads := make(map[string]int)
	load := func(path string) ([]byte, bool) {
		reads[path]++
		data, ok := files[path]
		return data, ok
	}

	got, policy := prepareInstalledPluginImportMap(load, CSP)
	hash := sha256.Sum256(raw)
	wantPolicy := strings.Replace(CSP, "script-src 'self'", "script-src 'self' 'sha256-"+base64.StdEncoding.EncodeToString(hash[:])+"'", 1)
	if string(got) != string(raw) || policy != wantPolicy {
		t.Fatal("valid shared targets changed the import map or CSP")
	}
	if reads[shared] != 1 || reads[separate] != 1 {
		t.Fatalf("shared target read %d times, separate target %d times, want one each", reads[shared], reads[separate])
	}

	delete(files, shared)
	got, policy = prepareInstalledPluginImportMap(load, CSP)
	if got != nil || policy != CSP || reads[shared] != 2 {
		t.Fatalf("later validation did not reject a removed target: map=%q CSP=%q target reads=%d", got, policy, reads[shared])
	}
}

func TestNativeFirstPartyPluginMountImportMapAndByteAttribution(t *testing.T) {
	pluginRoot := t.TempDir()
	agentJS := []byte("export default function AgentsPage() { return 'agents-installed'; }\n")
	agentCSS := []byte(".agents-root { color: var(--text); }\n")
	homeJS := []byte("export default function HomePage() { return 'home-installed'; }\n")
	homeCSS := []byte(".home-root { color: var(--text); }\n")

	_, agentsManifestSHA := writeVerifiedWorkerFixture(t, pluginRoot, "agents", "v0.9.6-rc.1", map[string][]byte{
		"agents.mjs":    agentJS,
		"agents-ui.css": agentCSS,
	})
	_, _ = writeVerifiedUIOnlyFixture(t, pluginRoot, "home", "v0.9.5-rc.19+source.d744fbacf444", "v0.9.5-rc.19", map[string][]byte{
		"home.mjs":    homeJS,
		"home-ui.css": homeCSS,
	})

	importMap := []byte(`{"scopes":{"/first-party-plugins/agents/":{"svelte/internal/client":"/assets/otto-host-abi-12345678.js"},"/first-party-plugins/home/":{"svelte/internal/client":"/assets/otto-host-abi-12345678.js"}}}`)
	expectedMapHash := base64.StdEncoding.EncodeToString(func() []byte { s := sha256.Sum256(importMap); return s[:] }())
	hostAssets := map[string][]byte{
		"index.html":                            []byte("<!doctype html><html><head><title>Otto</title></head><body><div id=\"app\"></div></body></html>"),
		"assets/otto-host-abi-12345678.js":      []byte("export const mount = () => {};"),
		"otto-installed-plugin-import-map.json": importMap,
	}
	loader := func(name string) ([]byte, bool) { b, ok := hostAssets[name]; return b, ok }

	h, err := NewNativeWithFirstPartyPlugins(loader, "http://127.0.0.1:17700", pluginRoot)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Root index.html gets importmap + matching CSP sha256 hash.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	wantTag := firstPartyImportMapElementOpen + string(importMap) + "</script>"
	if !strings.Contains(rec.Body.String(), "<head>"+wantTag) {
		t.Fatalf("index.html missing injected importmap: %s", rec.Body.String())
	}
	wantCSPFragment := "script-src 'self' 'sha256-" + expectedMapHash + "'"
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), wantCSPFragment) {
		t.Fatalf("CSP missing importmap hash %q: %s", wantCSPFragment, rec.Header().Get("Content-Security-Policy"))
	}

	// 2. active.json?include_manifest=1 returns verified descriptor + manifest.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/first-party-plugins/agents/active.json?include_manifest=1", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET active.json = %d cc=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	var activeResp activeDescriptorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &activeResp); err != nil {
		t.Fatal(err)
	}
	if activeResp.Plugin != "agents" || activeResp.Version != "v0.9.6-rc.1" || activeResp.Manifest != "/first-party-plugins/agents/v0.9.6-rc.1/ui/manifest.json" || len(activeResp.UIManifest) == 0 {
		t.Fatalf("unexpected active response: %+v", activeResp)
	}

	// 3. Verified asset GET + HEAD carry exact byte attribution ETag, private no-cache, and safe MIME.
	wantETag := `W/"sha256-` + shaHex(agentJS) + `"`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/first-party-plugins/agents/v0.9.6-rc.1/ui/agents.mjs", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != string(agentJS) || rec.Header().Get("ETag") != wantETag || rec.Header().Get("Content-Type") != "text/javascript" || rec.Header().Get("Cache-Control") != firstPartyPrivateNoCache {
		t.Fatalf("GET agents.mjs mismatch: code=%d etag=%q ct=%q cc=%q", rec.Code, rec.Header().Get("ETag"), rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"))
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/first-party-plugins/agents/v0.9.6-rc.1/ui/agents.mjs", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 || rec.Header().Get("ETag") != wantETag {
		t.Fatalf("HEAD agents.mjs mismatch: code=%d len=%d etag=%q", rec.Code, rec.Body.Len(), rec.Header().Get("ETag"))
	}

	// 4. manifest.json and ui_only (home schema=2) serve verified bytes.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/first-party-plugins/agents/v0.9.6-rc.1/ui/manifest.json", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `W/"sha256-`+agentsManifestSHA+`"` {
		t.Fatalf("GET manifest.json mismatch: code=%d etag=%q", rec.Code, rec.Header().Get("ETag"))
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/first-party-plugins/home/v0.9.5-rc.19+source.d744fbacf444/ui/home.mjs", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != string(homeJS) {
		t.Fatalf("GET home.mjs mismatch: code=%d", rec.Code)
	}

	// 5. Missing plugin, traversal, and tampered bytes fail closed with 404 (never index.html).
	for _, bad := range []string{
		"/first-party-plugins/git/active.json",
		"/first-party-plugins/agents/v0.9.6-rc.1/ui/undeclared.mjs",
		"/first-party-plugins/agents/v0.9.6-rc.1/ui/../otto-plugin.json",
		"/first-party-plugins/agents/v0.9.6-rc.1/ui/%2e%2e/otto-plugin.json",
		"/first-party-plugins/agents/v9.9.9/ui/agents.mjs",
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, bad, nil))
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "<html") {
			t.Fatalf("bad path %q = %d body=%q", bad, rec.Code, rec.Body.String())
		}
	}

	// Tamper agents.mjs on disk -> must fail closed 404.
	if err := os.WriteFile(filepath.Join(pluginRoot, "agents", "versions", "v0.9.6-rc.1", "ui", "agents.mjs"), []byte("tampered"), 0644); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/first-party-plugins/agents/v0.9.6-rc.1/ui/agents.mjs", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("tampered asset returned %d, want 404", rec.Code)
	}
}

func TestFirstPartyPluginExecutableStampCacheAndRevalidation(t *testing.T) {
	pluginRoot := t.TempDir()
	agentJS := []byte("export default function AgentsPage() { return 'v1'; }\n")
	agentCSS := []byte(".agents-root { display: grid; }\n")
	writeVerifiedWorkerFixture(t, pluginRoot, "agents", "v0.9.6-rc.1", map[string][]byte{
		"agents.mjs":    agentJS,
		"agents-ui.css": agentCSS,
	})

	fp := NewFirstPartyPluginUI(pluginRoot)
	var exeHashes int
	fp.hashHook = func(string) { exeHashes++ }
	h := &handler{assets: nil, csp: CSP, firstParty: fp}

	// Sequential requests reuse verified executable stamp without rehashing.
	for _, reqPath := range []string{
		"/first-party-plugins/agents/active.json?include_manifest=1",
		"/first-party-plugins/agents/v0.9.6-rc.1/ui/agents.mjs",
		"/first-party-plugins/agents/v0.9.6-rc.1/ui/agents-ui.css",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, reqPath, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", reqPath, rec.Code)
		}
	}
	if exeHashes != 1 {
		t.Fatalf("expected worker executable hashed once across 3 requests, got %d", exeHashes)
	}

	// Mutating requested UI asset STILL fails closed 404 without waiting for executable change.
	assetFile := filepath.Join(pluginRoot, "agents", "versions", "v0.9.6-rc.1", "ui", "agents.mjs")
	if err := os.WriteFile(assetFile, []byte("mutated-js"), 0644); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/first-party-plugins/agents/v0.9.6-rc.1/ui/agents.mjs", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("mutated UI asset = %d, want 404", rec.Code)
	}
	// Restore valid asset, then mutate worker executable -> stamp change forces re-verification and fails closed 404.
	if err := os.WriteFile(assetFile, agentJS, 0644); err != nil {
		t.Fatal(err)
	}
	exeName := fmt.Sprintf("otto-plugin-agents-%s-%s", runtime.GOOS, runtime.GOARCH)
	if err := os.WriteFile(filepath.Join(pluginRoot, "agents", "versions", "v0.9.6-rc.1", exeName), []byte("tampered-worker-binary-longer"), 0755); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/first-party-plugins/agents/v0.9.6-rc.1/ui/agents.mjs", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("tampered worker executable = %d, want 404", rec.Code)
	}
	if exeHashes < 2 {
		t.Fatalf("expected stamp mismatch to trigger re-hash, got %d", exeHashes)
	}
}

func TestFirstPartyPluginConditionalETagPrivateNoCacheAndSVGSandbox(t *testing.T) {
	pluginRoot := t.TempDir()
	agentJS := []byte("export default function AgentsPage() { return 'etag'; }\n")
	iconSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>`)
	writeVerifiedWorkerFixture(t, pluginRoot, "agents", "v0.9.6-rc.1", map[string][]byte{
		"agents.mjs":    agentJS,
		"agents-ui.css": []byte(".a{}"),
		"icon.svg":      iconSVG,
	})

	h, err := NewNativeWithFirstPartyPlugins(nil, "http://127.0.0.1:17700", pluginRoot)
	if err != nil {
		t.Fatal(err)
	}

	jsTag := `W/"sha256-` + shaHex(agentJS) + `"`
	svgTag := `W/"sha256-` + shaHex(iconSVG) + `"`

	// Matching If-None-Match (including comma-separated list) returns 304 Not Modified with private, no-cache.
	req := httptest.NewRequest(http.MethodGet, "/first-party-plugins/agents/v0.9.6-rc.1/ui/agents.mjs", nil)
	req.Header.Set("If-None-Match", `W/"sha256-0000", `+jsTag)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 || rec.Header().Get("ETag") != jsTag || rec.Header().Get("Cache-Control") != firstPartyPrivateNoCache || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("conditional 304 mismatch: code=%d len=%d etag=%q cc=%q", rec.Code, rec.Body.Len(), rec.Header().Get("ETag"), rec.Header().Get("Cache-Control"))
	}

	// SVG receives strict sandbox CSP on both 200 and 304.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/first-party-plugins/agents/v0.9.6-rc.1/ui/icon.svg", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/svg+xml" || rec.Header().Get("Content-Security-Policy") != firstPartySVGSandboxCSP || rec.Header().Get("Cache-Control") != firstPartyPrivateNoCache || rec.Header().Get("ETag") != svgTag {
		t.Fatalf("SVG 200 mismatch: code=%d ct=%q csp=%q cc=%q etag=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Content-Security-Policy"), rec.Header().Get("Cache-Control"), rec.Header().Get("ETag"))
	}
	reqSVG304 := httptest.NewRequest(http.MethodGet, "/first-party-plugins/agents/v0.9.6-rc.1/ui/icon.svg", nil)
	reqSVG304.Header.Set("If-None-Match", svgTag)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqSVG304)
	if rec.Code != http.StatusNotModified || rec.Header().Get("Content-Security-Policy") != firstPartySVGSandboxCSP || rec.Body.Len() != 0 {
		t.Fatalf("SVG 304 mismatch: code=%d csp=%q len=%d", rec.Code, rec.Header().Get("Content-Security-Policy"), rec.Body.Len())
	}

	// Tampered asset with matching stale If-None-Match MUST still fail closed 404 (never return stale 304).
	if err := os.WriteFile(filepath.Join(pluginRoot, "agents", "versions", "v0.9.6-rc.1", "ui", "agents.mjs"), []byte("tampered"), 0644); err != nil {
		t.Fatal(err)
	}
	reqTampered := httptest.NewRequest(http.MethodGet, "/first-party-plugins/agents/v0.9.6-rc.1/ui/agents.mjs", nil)
	reqTampered.Header.Set("If-None-Match", jsTag)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqTampered)
	if rec.Code != http.StatusNotFound || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("tampered conditional request = %d cc=%q, want 404 no-store", rec.Code, rec.Header().Get("Cache-Control"))
	}
}

func TestFirstPartyPluginConcurrentColdBurstHashesExecutableOnce(t *testing.T) {
	pluginRoot := t.TempDir()
	files := map[string][]byte{
		"connectors.mjs":    []byte("export default function ConnectorsPage() { return 'ok'; }\n"),
		"connectors-ui.css": []byte(".conn-root { display: block; }\n"),
	}
	for i := 0; i < 14; i++ {
		files[fmt.Sprintf("chunks/c%02d.mjs", i)] = []byte(fmt.Sprintf("export const id = %d;\n", i))
	}
	writeVerifiedWorkerFixture(t, pluginRoot, "connectors", "v0.9.6-rc.4", files)

	fp := NewFirstPartyPluginUI(pluginRoot)
	var exeHashes atomic.Int64
	fp.hashHook = func(string) { exeHashes.Add(1) }
	h := &handler{assets: nil, csp: CSP, firstParty: fp}

	paths := make([]string, 0, len(files))
	for rel := range files {
		paths = append(paths, "/first-party-plugins/connectors/v0.9.6-rc.4/ui/"+rel)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, len(paths))
	for _, p := range paths {
		wg.Add(1)
		go func(reqPath string) {
			defer wg.Done()
			<-start
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, reqPath, nil))
			if rec.Code != http.StatusOK {
				errs <- fmt.Errorf("GET %s = %d", reqPath, rec.Code)
			}
		}(p)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := exeHashes.Load(); got != 1 {
		t.Fatalf("expected 1 worker executable hash across %d concurrent cold requests, got %d", len(paths), got)
	}
}

func TestFirstPartyPluginNoStoreOnErrorsAndSVGSandboxCSP(t *testing.T) {
	pluginRoot := t.TempDir()
	svgBody := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`)
	writeVerifiedWorkerFixture(t, pluginRoot, "api", "v0.9.6-rc.4", map[string][]byte{
		"api.mjs":  []byte("export default function ApiPage() { return 'ok'; }\n"),
		"icon.svg": svgBody,
	})
	fp := NewFirstPartyPluginUI(pluginRoot)
	h := &handler{assets: nil, csp: CSP, firstParty: fp}

	// 1. Verified SVG must receive sandbox CSP and image/svg+xml MIME.
	svgRec := httptest.NewRecorder()
	h.ServeHTTP(svgRec, httptest.NewRequest(http.MethodGet, "/first-party-plugins/api/v0.9.6-rc.4/ui/icon.svg", nil))
	if svgRec.Code != http.StatusOK {
		t.Fatalf("svg GET = %d, want 200", svgRec.Code)
	}
	if got := svgRec.Header().Get("Content-Security-Policy"); got != firstPartySVGSandboxCSP {
		t.Fatalf("svg CSP = %q, want %q", got, firstPartySVGSandboxCSP)
	}
	if got := svgRec.Header().Get("Content-Type"); !strings.HasPrefix(got, "image/svg+xml") {
		t.Fatalf("svg Content-Type = %q, want image/svg+xml", got)
	}

	// 2. Method not allowed (405) must set Cache-Control: no-store.
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/first-party-plugins/api/active.json", nil))
	if postRec.Code != http.StatusMethodNotAllowed || postRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("POST = %d cache=%q, want 405 no-store", postRec.Code, postRec.Header().Get("Cache-Control"))
	}

	// 3. Missing asset (404) must set Cache-Control: no-store.
	missRec := httptest.NewRecorder()
	h.ServeHTTP(missRec, httptest.NewRequest(http.MethodGet, "/first-party-plugins/api/v0.9.6-rc.4/ui/missing.mjs", nil))
	if missRec.Code != http.StatusNotFound || missRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing GET = %d cache=%q, want 404 no-store", missRec.Code, missRec.Header().Get("Cache-Control"))
	}

	// 4. Tampered UI manifest must fail closed with 404 + Cache-Control: no-store.
	manifestPath := filepath.Join(pluginRoot, "api", "versions", "v0.9.6-rc.4", "ui", "manifest.json")
	if err := os.WriteFile(manifestPath, []byte(`{"tampered":true}`), 0644); err != nil {
		t.Fatal(err)
	}
	tamperRec := httptest.NewRecorder()
	h.ServeHTTP(tamperRec, httptest.NewRequest(http.MethodGet, "/first-party-plugins/api/v0.9.6-rc.4/ui/api.mjs", nil))
	if tamperRec.Code != http.StatusNotFound || tamperRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("tampered manifest GET = %d cache=%q, want 404 no-store", tamperRec.Code, tamperRec.Header().Get("Cache-Control"))
	}
}
