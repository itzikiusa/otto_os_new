// Package spa ports the source's binary-owned UI loader and history fallback.
// It never proxies another daemon or treats an unknown API route as a document.
package spa

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"otto/internal/mimeguess"

	"otto/internal/core"
)

type AssetLoader func(string) ([]byte, bool)

// CSP is copied from otto-server/src/spa.rs. unsafe-eval is required by the D2
// worker; broad frame sources support the Browser panel and local plugin panes.
// The historical explicit 7700 sources are retained, while 'self' covers the
// actual isolated rewrite origin (including same-host ws/wss under CSP3).
const CSP = "default-src 'self'; " +
	"script-src 'self' 'wasm-unsafe-eval' 'unsafe-eval'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob: https: http://127.0.0.1:7700; " +
	"font-src 'self' data:; " +
	"connect-src 'self' http://127.0.0.1:7700 ws://127.0.0.1:7700 https://127.0.0.1:7700 " +
	"wss://127.0.0.1:7700 http://localhost:7700 ws://localhost:7700 blob: data:; " +
	"worker-src 'self' blob:; " +
	"frame-src 'self' blob: data: https: http:; " +
	"media-src 'self' blob: data: https://github.com https://objects.githubusercontent.com " +
	"https://release-assets.githubusercontent.com; " +
	"object-src 'none'; " +
	"base-uri 'self'; " +
	"frame-ancestors 'self'"

const immutable = "public, max-age=31536000, immutable"
const revalidate = "no-cache"

type handler struct {
	assets     AssetLoader
	csp        string
	firstParty *FirstPartyPluginUI
}

func New(assets AssetLoader) http.Handler { return &handler{assets: assets, csp: CSP} }

// NewWithFirstPartyPlugins serves the SPA plus verified installed first-party
// plugin UI descriptors/assets under /first-party-plugins and injects the
// validated import map with its matching CSP script-src hash into index.html.
func NewWithFirstPartyPlugins(assets AssetLoader, pluginDir string) http.Handler {
	return NewWithFirstPartyVerifier(assets, NewFirstPartyPluginUI(pluginDir))
}

// NewWithFirstPartyVerifier reuses the same package verifier as installed
// worker admission, so normal asset discovery can warm its attestation.
func NewWithFirstPartyVerifier(assets AssetLoader, verifier *FirstPartyPluginUI) http.Handler {
	return &handler{assets: assets, csp: CSP, firstParty: verifier}
}

func (h *handler) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	// axum Uri::path retains percent encodings and omits the query. Do not use
	// URL.Path (decoded), a filesystem-cleaned path or a FileServer redirect.
	path := request.URL.EscapedPath()
	if strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/ws/") || path == "/api" || path == "/ws" {
		body, _ := json.Marshal(core.Problem{Code: "not_found", Message: "no such route: " + path})
		write(writer, request, http.StatusNotFound, "application/json", body)
		return
	}
	if path == firstPartyUIPrefix || strings.HasPrefix(path, firstPartyUIPrefix+"/") {
		h.firstParty.serve(writer, request, h.csp)
		return
	}
	if h.assets == nil {
		write(writer, request, http.StatusOK, "text/html; charset=utf-8", []byte(placeholder))
		return
	}
	writer.Header().Set("Content-Security-Policy", h.csp)
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	writer.Header().Set("X-Frame-Options", "SAMEORIGIN")
	writer.Header().Set("Referrer-Policy", "same-origin")
	candidate := strings.TrimLeft(path, "/")
	if candidate == "" {
		candidate = "index.html"
	}
	if data, found := h.assets(candidate); found {
		if candidate == "index.html" {
			h.serveIndex(writer, request, data)
			return
		} else if isHashedAsset(candidate) {
			writer.Header().Set("Cache-Control", immutable)
		}
		write(writer, request, http.StatusOK, mimeFor(candidate), data)
		return
	}
	if strings.HasPrefix(candidate, "assets/") {
		write(writer, request, http.StatusNotFound, "text/plain; charset=utf-8", []byte("asset not found"))
		return
	}
	if index, found := h.assets("index.html"); found {
		h.serveIndex(writer, request, index)
		return
	}
	write(writer, request, http.StatusNotFound, "text/plain; charset=utf-8", []byte("UI not built"))
}

func (h *handler) serveIndex(writer http.ResponseWriter, request *http.Request, index []byte) {
	body := index
	if h.firstParty != nil {
		if mapBytes, policy := prepareInstalledPluginImportMap(h.assets, h.csp); len(mapBytes) > 0 {
			writer.Header().Set("Content-Security-Policy", policy)
			body = injectImportMapHTML(index, mapBytes)
		}
	}
	writer.Header().Set("Cache-Control", revalidate)
	write(writer, request, http.StatusOK, "text/html; charset=utf-8", body)
}

func write(writer http.ResponseWriter, request *http.Request, status int, mime string, body []byte) {
	writer.Header().Set("Content-Type", mime)
	writer.Header().Set("Content-Length", strconv.Itoa(len(body)))
	writer.WriteHeader(status)
	if request.Method != http.MethodHead {
		_, _ = writer.Write(body)
	}
}

func isHashedAsset(path string) bool {
	if font, ok := strings.CutPrefix(path, "assets/excalidraw/fonts/"); ok {
		return isExcalidrawFont(font)
	}
	file, ok := strings.CutPrefix(path, "assets/")
	if !ok || strings.Contains(file, "/") {
		return false
	}
	dot := strings.LastIndexByte(file, '.')
	if dot < 0 {
		return false
	}
	stem := file[:dot]
	if len(stem) < 10 {
		return false
	}
	head, hash := stem[:len(stem)-8], stem[len(stem)-8:]
	if !strings.HasSuffix(head, "-") {
		return false
	}
	for _, value := range []byte(hash) {
		if !asciiAlphaNumeric(value) && value != '_' && value != '-' {
			return false
		}
	}
	return true
}

func isExcalidrawFont(relative string) bool {
	family, file, ok := strings.Cut(relative, "/")
	if !ok || family == "" || strings.Contains(file, "/") {
		return false
	}
	for _, value := range []byte(family) {
		if !asciiAlphaNumeric(value) {
			return false
		}
	}
	stem, ok := strings.CutSuffix(file, ".woff2")
	if !ok {
		return false
	}
	dash := strings.LastIndexByte(stem, '-')
	if dash <= 0 {
		return false
	}
	hash := stem[dash+1:]
	if len(hash) != 32 {
		return false
	}
	for _, value := range []byte(hash) {
		if !(value >= '0' && value <= '9' || value >= 'a' && value <= 'f' || value >= 'A' && value <= 'F') {
			return false
		}
	}
	return true
}

func asciiAlphaNumeric(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9'
}

func mimeFor(path string) string { return mimeguess.ForPath(path) }

const placeholder = `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Otto</title>
<style>
  body { font-family: -apple-system, system-ui, sans-serif; display: grid;
         place-items: center; min-height: 100vh; margin: 0; background: #111;
         color: #eee; }
  main { text-align: center; }
  code { background: #222; padding: 2px 6px; border-radius: 4px; }
</style></head>
<body><main>
  <h1>Otto daemon running</h1>
  <p>UI not embedded — build with the <code>embed-ui</code> feature, or use the API at <code>/api/v1</code>.</p>
</main></body>
</html>
`
