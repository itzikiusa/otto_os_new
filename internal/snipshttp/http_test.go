package snipshttp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/snips"
	"path/filepath"
	"testing"
	"time"
)

func TestSourceUploadAnnotationCachingAndDeleteRoutes(t *testing.T) {
	s, err := snips.New(t.TempDir(), snips.Options{LookupEnv: func(k string) (string, bool) { return "1", k == "OTTO_E2E" }})
	if err != nil {
		t.Fatal(err)
	}
	h := New(s)
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAADwAAAAoCAYAAACiu5n/AAAAS0lEQVR4nO3PQQ0AIBDAMIThXwVeQAbJro/913X2vpNavweAgYGBgYGB5wRcD7gecD3gesD1gOsB1wOuB1wPuB5wPeB6wPWA6wHXe+cRy1yXJ5HmAAAAAElFTkSuQmCC")
	request := func(method, path, ct string, body []byte, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		r.Header.Set("Content-Type", ct)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := request("POST", "/api/v1/snips", "image/png", png, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var item snips.Snip
	if json.Unmarshal(w.Body.Bytes(), &item) != nil || item.Width != 60 {
		t.Fatal(w.Body.String())
	}
	original := request("GET", "/api/v1/snips/"+item.ID+"/image", "", nil, "")
	if original.Code != 200 || !bytes.Equal(original.Body.Bytes(), png) || original.Header().Get("Cache-Control") != "private, max-age=31536000, immutable" {
		t.Fatal(original.Code, original.Header())
	}
	cached := request("GET", "/api/v1/snips/"+item.ID+"/image", "", nil, `"other", `+original.Header().Get("ETag"))
	if cached.Code != 304 || cached.Body.Len() != 0 {
		t.Fatal(cached.Code)
	}
	annotated := request("POST", "/api/v1/snips/"+item.ID+"/annotated", "application/octet-stream", png, "")
	if annotated.Code != 200 || annotated.Body.String() != "{\"copied\":true}\n" {
		t.Fatal(annotated.Code, annotated.Body.String())
	}
	image := request("GET", "/api/v1/snips/"+item.ID+"/annotated", "", nil, "")
	if image.Header().Get("Cache-Control") != "private, no-cache" || image.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(image.Header())
	}
	if w = request(http.MethodDelete, "/api/v1/snips/"+item.ID, "", nil, ""); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if w = request("GET", "/api/v1/snips/"+item.ID+"/image", "", nil, ""); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/v1/snips/short/image", "/api/v1/snips/..%2fetc/image"} {
		if w = request("GET", path, "", nil, ""); w.Code != 404 {
			t.Fatal(path, w.Code)
		}
	}
	if w = request("POST", "/api/v1/snips", "image/png", []byte("JPEG"), ""); w.Code != 400 {
		t.Fatal(w.Code)
	}
}

// Bytes extraction precedes the annotated handler's sidecar lookup in Axum.
// A declared oversized body must therefore be 413 even for an unknown id.
func TestSourceOversizedAnnotatedBodyPrecedesMissingSidecar(t *testing.T) {
	s, _ := snips.New(t.TempDir(), snips.Options{LookupEnv: func(string) (string, bool) { return "1", true }})
	h := New(s)
	r := httptest.NewRequest("POST", "/api/v1/snips/0123456789ABCDEF/annotated", bytes.NewReader(make([]byte, snips.MaxBodyBytes+1)))
	r.Header.Set("Content-Type", "image/png")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 413 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestSourceRaw15MBUploadAndAnnotationBudget(t *testing.T) {
	s, _ := snips.New(t.TempDir(), snips.Options{LookupEnv: func(string) (string, bool) { return "1", true }})
	h := New(s)
	big := make([]byte, 15*1024*1024)
	copy(big, []byte{137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 13, 'I', 'H', 'D', 'R', 0, 0, 0, 60, 0, 0, 0, 40})
	start := time.Now()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/v1/snips", bytes.NewReader(big))
	r.Header.Set("Content-Type", "image/png")
	h.ServeHTTP(w, r)
	upload := time.Since(start)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var item snips.Snip
	_ = json.Unmarshal(w.Body.Bytes(), &item)
	start = time.Now()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/api/v1/snips/"+item.ID+"/annotated", bytes.NewReader(big))
	r.Header.Set("Content-Type", "image/png")
	h.ServeHTTP(w, r)
	annotated := time.Since(start)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	t.Logf("15 MB raw upload=%s annotated=%s", upload, annotated)
	if upload >= 300*time.Millisecond || annotated >= 300*time.Millisecond {
		t.Fatal("source 300ms header-only budget exceeded")
	}
	sink, err := os.ReadFile(filepath.Join(filepath.Dir(item.Path), "clipboard-last.png"))
	if err != nil || !bytes.Equal(sink, big) {
		t.Fatal("clipboard sink mismatch", err)
	}
}
