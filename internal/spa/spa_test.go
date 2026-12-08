package spa

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"otto/internal/mimeguess"
	"path/filepath"
	"strings"
	"testing"
)

var fixtureAssets = map[string][]byte{
	"index.html":                      []byte("<main>Otto fixture</main>"),
	"assets/main.js":                  []byte("console.log('fixture')"),
	"assets/icon.png":                 {0x89, 'P', 'N', 'G'},
	"assets/App-Dx-3l_Gc.js":          []byte("export {}"),
	"assets/mermaid.core-B7Hx2kzQ.js": []byte("export {}"),
	"assets/excalidraw/fonts/Excalifont/Excalifont-Regular-349fac6ca4700ffec595a7150a0d1e1d.woff2": []byte("font"),
	"sw.js": []byte("self"),
}

func fixture(name string) ([]byte, bool) { body, ok := fixtureAssets[name]; return body, ok }
func response(t *testing.T, path string, assets AssetLoader) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	New(assets).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w
}

func TestInjectedAssetsServeRootAndDeepLinks(t *testing.T) {
	for _, path := range []string{"/", "/index.html", "/rooms/example?tab=chat", "/vault/assets/x", "/missing.png"} {
		w := response(t, path, fixture)
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || w.Body.String() != string(fixtureAssets["index.html"]) {
			t.Fatalf("%s: %d %s %v", path, w.Code, w.Body, w.Header())
		}
	}
}

func TestBinaryBytesMIMEAndNoServerSpecificContentNegotiation(t *testing.T) {
	w := response(t, "/assets/icon.png", fixture)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || w.Body.String() != string([]byte{0x89, 'P', 'N', 'G'}) {
		t.Fatal(w.Code, w.Header(), w.Body.Bytes())
	}
	w = response(t, "/assets/main.js", fixture)
	if w.Header().Get("Content-Type") != "text/javascript" || w.Body.String() != string(fixtureAssets["assets/main.js"]) {
		t.Fatal(w.Header(), w.Body)
	}
	request := httptest.NewRequest("GET", "/assets/main.js", nil)
	request.Header.Set("Range", "bytes=0-2")
	request.Header.Set("If-None-Match", "*")
	w = httptest.NewRecorder()
	New(fixture).ServeHTTP(w, request)
	if w.Code != 200 || w.Body.String() != string(fixtureAssets["assets/main.js"]) || w.Header().Get("ETag") != "" || w.Header().Get("Accept-Ranges") != "" {
		t.Fatal("source static responder does not synthesize range/etag semantics", w.Code, w.Header(), w.Body)
	}
}

func TestMissingAPIAndWebsocketRoutesNeverLoadAssets(t *testing.T) {
	loader := func(string) ([]byte, bool) { t.Fatal("reserved API/WS path touched SPA assets"); return nil, false }
	for _, path := range []string{"/api", "/api/v1/missing", "/ws", "/ws/missing"} {
		w := response(t, path, loader)
		var problem map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil {
			t.Fatal(err)
		}
		if w.Code != 404 || w.Header().Get("Content-Type") != "application/json" || problem["code"] != "not_found" || problem["message"] != "no such route: "+path || w.Header().Get("Content-Security-Policy") != "" {
			t.Fatalf("%s: %d %v %v", path, w.Code, w.Header(), problem)
		}
	}
}

func TestMissingBuildAssetsAre404RatherThanHTML(t *testing.T) {
	for _, path := range []string{"/assets/App-Zz9_x-Q1.js", "/assets/gone.css", "/assets/nested/chunk-AbCdEfGh.js"} {
		w := response(t, path, fixture)
		if w.Code != 404 || w.Body.String() != "asset not found" || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Fatal(path, w.Code, w.Header(), w.Body.String())
		}
	}
}

func TestHashedAssetsImmutableAndDocumentRevalidates(t *testing.T) {
	for _, path := range []string{"/assets/App-Dx-3l_Gc.js", "/assets/mermaid.core-B7Hx2kzQ.js", "/assets/excalidraw/fonts/Excalifont/Excalifont-Regular-349fac6ca4700ffec595a7150a0d1e1d.woff2"} {
		if w := response(t, path, fixture); w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
			t.Fatal(path, w.Code, w.Header())
		}
	}
	for _, path := range []string{"/", "/index.html", "/git/repo?x=1"} {
		if w := response(t, path, fixture); w.Header().Get("Cache-Control") != "no-cache" {
			t.Fatal(path, w.Header())
		}
	}
	for _, path := range []string{"/assets/main.js", "/sw.js"} {
		if w := response(t, path, fixture); w.Header().Get("Cache-Control") != "" {
			t.Fatal(path, w.Header())
		}
	}
}

func TestSPAResponsesCarryCSPAndAntiFraming(t *testing.T) {
	for _, path := range []string{"/", "/rooms/x", "/assets/main.js", "/assets/gone-AbCdEfGh.js"} {
		w := response(t, path, fixture)
		csp := w.Header().Get("Content-Security-Policy")
		if csp != CSP || !strings.Contains(csp, "frame-ancestors 'self'") || !strings.Contains(csp, "object-src 'none'") || strings.Contains(csp, "ipc:") || strings.Contains(csp, "  ") {
			t.Fatal(path, csp)
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("X-Frame-Options") != "SAMEORIGIN" || w.Header().Get("Referrer-Policy") != "same-origin" {
			t.Fatal(path, w.Header())
		}
	}
}

func TestCSPBroadSourcesAreOnlyTheDocumentedOnes(t *testing.T) {
	directives := map[string]string{}
	for _, part := range strings.Split(CSP, ";") {
		part = strings.TrimSpace(part)
		name, _, _ := strings.Cut(part, " ")
		directives[name] = part
	}
	if directives["script-src"] != "script-src 'self' 'wasm-unsafe-eval' 'unsafe-eval'" || directives["frame-src"] != "frame-src 'self' blob: data: https: http:" || directives["object-src"] != "object-src 'none'" || directives["frame-ancestors"] != "frame-ancestors 'self'" || strings.Contains(CSP, "*") {
		t.Fatal(CSP)
	}
}

func TestHashedAssetNamesFollowSourceViteAndExcalidrawPatterns(t *testing.T) {
	for _, path := range []string{"assets/index-B7Hx2kzQ.js", "assets/index-DT-3lsGc.css", "assets/d2-a_b-c_d-.wasm", "assets/mermaid.core-AbCdEfGh.js", "assets/excalidraw/fonts/Excalifont/Excalifont-Regular-349fac6ca4700ffec595a7150a0d1e1d.woff2"} {
		if !isHashedAsset(path) {
			t.Fatal(path)
		}
	}
	for _, path := range []string{"index.html", "sw.js", "assets/main.js", "assets/-AbCdEfGh.js", "assets/app-short.js", "assets/app-AbCdEfG!.js", "assets/sub/app-AbCdEfGh.js", "assets/app-AbCdEfGh", "assets/excalidraw/fonts/Excalifont/Excalifont-Regular.woff2", "assets/excalidraw/fonts/Excalifont/Excalifont-Regular-349fac6c.woff2", "assets/excalidraw/fonts/../x-349fac6ca4700ffec595a7150a0d1e1d.woff2", "assets/excalidraw/fonts/A/b/c-349fac6ca4700ffec595a7150a0d1e1d.woff2"} {
		if isHashedAsset(path) {
			t.Fatal(path)
		}
	}
}

func TestUnavailableUIAndMissingIndexRemainDistinct(t *testing.T) {
	w := response(t, "/", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "UI not embedded") || w.Header().Get("Content-Security-Policy") != "" {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	w = response(t, "/deep/link", func(string) ([]byte, bool) { return nil, false })
	if w.Code != 404 || w.Body.String() != "UI not built" || w.Header().Get("Content-Security-Policy") != CSP {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
}

func TestRawURIPathIsNotDecodedCleanedOrQueryAppended(t *testing.T) {
	seen := []string{}
	loader := func(name string) ([]byte, bool) { seen = append(seen, name); return fixture(name) }
	w := response(t, "/assets/icon%2epng?ignored=1", loader)
	if w.Code != 404 || len(seen) != 1 || seen[0] != "assets/icon%2epng" {
		t.Fatal("source raw path changed", seen, w.Code)
	}
	seen = nil
	w = response(t, "/api%2fmissing", loader)
	if w.Code != 200 || seen[0] != "api%2fmissing" {
		t.Fatal("reserved-prefix matching must use literal URI path", seen, w.Code)
	}
}

func TestHEADAndNonGETFallbackKeepSourceResponseSemantics(t *testing.T) {
	for _, method := range []string{"HEAD", "POST"} {
		w := httptest.NewRecorder()
		New(fixture).ServeHTTP(w, httptest.NewRequest(method, "/deep/link", nil))
		if w.Code != 200 || w.Header().Get("Content-Length") == "" {
			t.Fatal(method, w.Code, w.Header())
		}
		if method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal("HEAD body was not suppressed")
		}
		if method == "POST" && w.Body.String() != string(fixtureAssets["index.html"]) {
			t.Fatal("source fallback is not GET-only")
		}
	}
}

func TestPinnedMimeGuessTableIsIndependentOfHostMIMERegistration(t *testing.T) {
	if mimeguess.ExtensionCount() != 1408 {
		t.Fatalf("pinned mime_guess2.0.5 extension inventory=%d", mimeguess.ExtensionCount())
	}
	for name, want := range map[string]string{"index.html": "text/html", "a.js": "text/javascript", "a.mjs": "application/javascript", "a.MAP": "text/plain", "font.woff2": "font/woff2", "a.glb": "model/gltf-binary", "a.hdr": "image/vnd.radiance", "a.wasm": "application/wasm", "manifest.webmanifest": "application/manifest+json", ".json": "application/octet-stream", "no-extension": "application/octet-stream", "unknown.otto-unknown": "application/octet-stream"} {
		if got := mimeFor(name); got != want {
			t.Fatalf("%s=%q want%q", name, got, want)
		}
	}
}

func TestMimeParserNormalizesSourceTableMediaTypeCase(t *testing.T) {
	// mime_guess returns a parsed mime::Mime, whose ASCII type/subtype spelling
	// is lowercase even when the pinned extension table has mixed-case entries.
	for name, want := range map[string]string{"profile.psc1": "application/powershell", "document.docm": "application/vnd.ms-word.document.macroenabled.12"} {
		if got := mimeFor(name); got != want {
			t.Fatalf("%s=%q want %q", name, got, want)
		}
	}
}

func TestDirectoryLoaderIsRootConfinedAndReadsCurrentBuildBytes(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "private.txt")
	if err := os.WriteFile(outside, []byte("PRIVATE"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("first build"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "assets", "escape.txt")); err != nil {
		t.Fatal(err)
	}
	directory, err := NewDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	for _, name := range []string{"../private.txt", outside, "assets/../index.html", "assets/escape.txt"} {
		if raw, found := directory.Load(name); found {
			t.Fatalf("non-embedded/escaped key resolved %q %q", name, raw)
		}
	}
	w := response(t, "/", directory.Load)
	if w.Body.String() != "first build" {
		t.Fatal(w.Body)
	}
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("new build"), 0600); err != nil {
		t.Fatal(err)
	}
	w = response(t, "/deep/link", directory.Load)
	if w.Body.String() != "new build" {
		t.Fatal("development loader retained stale document")
	}
	if err := directory.Close(); err != nil {
		t.Fatal(err)
	}
	if _, found := directory.Load("index.html"); found {
		t.Fatal("closed loader served bytes")
	}
}
