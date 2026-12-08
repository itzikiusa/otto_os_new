package proofhttp

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestActualProofHTTPRawAndBase64MediaETagBeforeBlobRead(t *testing.T) {
	f := actualHTTPFixture(t)
	id := newHTTPPack(t, f, "manual", "media")
	base := "/api/v1/proof-packs/" + id
	data := []byte{0, 1, 2, 255}
	req := httptest.NewRequest("POST", base+"/media?title=private.png", bytes.NewReader(data))
	req.Header.Set("Content-Type", "IMAGE/PNG; charset=binary")
	req.Header.Set("Authorization", "Bearer "+f.tokens["editor"])
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request(t, "viewer", "GET", base, "")
	var detail DetailResponse
	if json.Unmarshal(w.Body.Bytes(), &detail) != nil || len(detail.Artifacts) != 1 {
		t.Fatal(w.Body.String())
	}
	artifact := detail.Artifacts[0].ID
	w = f.request(t, "viewer", "GET", "/api/v1/proof-artifacts/"+artifact+"/blob", "")
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) || w.Header().Get("ETag") == "" || w.Header().Get("Content-Type") != "image/png" {
		t.Fatal(w.Code, w.Body.Bytes(), w.Header())
	}
	etag := w.Header().Get("ETag")
	// Strong validator resolves before blob I/O, exactly as source.
	if _, err := f.store.Writer.Exec(`DELETE FROM proof_blobs WHERE artifact_id=?`, artifact); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest("GET", "/api/v1/proof-artifacts/"+artifact+"/blob", nil)
	req.Header.Set("Authorization", "Bearer "+f.tokens["viewer"])
	req.Header.Set("If-None-Match", `"other", `+etag)
	w = httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	if w.Code != 304 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		body   string
		status int
	}{{`{"kind":"screenshot","title":"x","mime":"image/png","data_base64":"Zg=="}`, 200}, {`{"kind":"screenshot","title":"x","mime":"image/png","data_base64":"Zg==\n"}`, 400}, {`{"kind":"screenshot","title":"x","mime":"text/html","data_base64":"Zg=="}`, 415}, {`{"kind":"diff","title":"x","mime":"image/png","data_base64":"Zg=="}`, 400}, {`{"kind":"screenshot","title":"x","mime":"image/png","data_base64":""}`, 400}} {
		w = f.request(t, "editor", "POST", base+"/media", tc.body)
		if w.Code != tc.status {
			t.Fatal(tc.status, w.Code, w.Body.String())
		}
	}
	w = f.request(t, "viewer", "GET", base, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"kind":"screenshot"`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
