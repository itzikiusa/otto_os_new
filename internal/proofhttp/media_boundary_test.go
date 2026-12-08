package proofhttp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestSourceBlobInvalidHeaderIsInternalAndEmptySHARemainsValidator(t *testing.T) {
	f := actualHTTPFixture(t)
	id := newHTTPPack(t, f, "manual", "header")
	upload := func(title string) string {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/v1/proof-packs/"+id+"/media?title="+url.QueryEscape(title), bytes.NewReader([]byte("owned")))
		r.Header.Set("Content-Type", "image/png")
		r.Header.Set("Authorization", "Bearer "+f.tokens["editor"])
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		w = f.request(t, "viewer", "GET", "/api/v1/proof-packs/"+id, "")
		var d DetailResponse
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		for _, a := range d.Artifacts {
			if a.Title == title {
				return a.ID
			}
		}
		t.Fatal("persisted media missing")
		return ""
	}
	invalid := upload("owned\x00.png")
	w := f.request(t, "viewer", "GET", "/api/v1/proof-artifacts/"+invalid+"/blob", "")
	if w.Code != 500 {
		t.Fatal("source response builder rejects invalid header", w.Code, w.Header())
	}
	valid := upload("owned.png")
	if _, err := f.store.Writer.Exec(`UPDATE proof_artifacts SET metadata_json='{"sha256":""}' WHERE id=?`, valid); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/api/v1/proof-artifacts/"+valid+"/blob", nil)
	r.Header.Set("Authorization", "Bearer "+f.tokens["viewer"])
	r.Header.Set("If-None-Match", `""`)
	w = httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	if w.Code != 304 || w.Header().Get("ETag") != `""` {
		t.Fatal("source Some(empty SHA) validator lost", w.Code, w.Header())
	}
	if _, err := f.store.Writer.Exec(`UPDATE proof_artifacts SET metadata_json='{"sha256":"é"}' WHERE id=?`, valid); err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest("GET", "/api/v1/proof-artifacts/"+valid+"/blob", nil)
	r.Header.Set("Authorization", "Bearer "+f.tokens["viewer"])
	r.Header.Set("If-None-Match", `"é"`)
	w = httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal("source HeaderValue.to_str rejects non-ASCII validator", w.Code, w.Header())
	}
}

func TestSourceProofHTTPExactMediaAndEnvelopeCaps(t *testing.T) {
	f := actualHTTPFixture(t)
	id := newHTTPPack(t, f, "manual", "caps")
	for _, tc := range []struct {
		name     string
		size     int64
		status   int
		fragment string
	}{
		{"media-at", 25 * 1024 * 1024, 200, ""},
		{"media-over", 25*1024*1024 + 1, 413, "media is 26214401 bytes, exceeds the 26214400 byte cap"},
		{"envelope-at", 40 * 1024 * 1024, 413, "media is 41943040 bytes, exceeds the 26214400 byte cap"},
		{"envelope-over", 40*1024*1024 + 1, 413, "Failed to buffer the request body: length limit exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/api/v1/proof-packs/"+id+"/media", io.LimitReader(zeroReader{}, tc.size))
			r.Header.Set("Content-Type", "image/png")
			r.Header.Set("Authorization", "Bearer "+f.tokens["editor"])
			w := httptest.NewRecorder()
			f.handler.ServeHTTP(w, r)
			if w.Code != tc.status || (tc.fragment != "" && !bytes.Contains(w.Body.Bytes(), []byte(tc.fragment))) {
				t.Fatal(tc.size, w.Code, w.Body.String())
			}
		})
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }
