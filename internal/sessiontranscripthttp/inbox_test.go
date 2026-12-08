package sessiontranscripthttp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceCanonicalBase64Diagnostics(t *testing.T) {
	for _, tt := range []struct{ input, want string }{{"!AAA!", "Invalid symbol 33, offset 4."}, {"AAA=AAAA", "Invalid symbol 61, offset 3."}, {"AA=A", "Invalid symbol 61, offset 2."}, {"AAAAA", "Invalid input length: 5"}, {"AA", "Invalid padding"}, {"AB==", "Invalid last symbol 66, offset 1."}, {"AAB=", "Invalid last symbol 66, offset 2."}, {"A===", "Invalid symbol 61, offset 1."}, {"AAA!", "Invalid symbol 33, offset 3."}, {"AA\n=", "Invalid symbol 10, offset 2."}} {
		_, e := decodeStandardBase64(tt.input)
		if e == nil || e.Error() != tt.want {
			t.Fatalf("%q got %v want %s", tt.input, e, tt.want)
		}
	}
}
func TestInboxRealPrivateFileAndTypedMIMECaps(t *testing.T) {
	f := setup(t)
	access.NewGrantsRepo(f.store).SetGrants(context.Background(), f.users["owner"].ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}})
	target := "/api/v1/sessions/" + f.row.ID + "/inbox"
	call := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", target, strings.NewReader(body))
		r.Header.Set("X-Fixture-User", "owner")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		return w
	}
	w := call(`{"filename":"../../synthetic image.txt","mime":" IMAGE/CUSTOM ","data_b64":"aGVsbG8="}`)
	var out struct {
		Path string `json:"path"`
	}
	json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 200 || !strings.HasPrefix(out.Path, filepath.Join(f.dir, "sessions", f.row.ID, "inbox")) || !strings.HasSuffix(out.Path, "-syntheticimage.png") {
		t.Fatalf("inbox %d %s", w.Code, w.Body.String())
	}
	raw, e := os.ReadFile(out.Path)
	if e != nil || string(raw) != "hello" {
		t.Fatal(string(raw), e)
	}
	for _, tt := range []struct {
		body    string
		status  int
		message string
	}{{`{"filename":"x","mime":"text/plain","data_b64":"aA=="}`, 415, "only image/*"}, {`{"filename":"x","mime":"image/png;x=y","data_b64":"aA=="}`, 415, "only image/*"}, {`{"filename":"x","mime":"image/png","data_b64":""}`, 400, "empty image"}, {`{"filename":"x","mime":"image/png","data_b64":"AB=="}`, 400, "Invalid last symbol 66, offset 1."}, {`{"filename":"x","mime":"image/png"}`, 422, "missing field"}} {
		w = call(tt.body)
		if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.message) {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
	w = call(`{"filename":"x","mime":"image/png","data_b64":"` + strings.Repeat("A", 2*1024*1024) + `"}`)
	if w.Code != 413 {
		t.Fatalf("Axum body limit %d", w.Code)
	}
}

func TestInboxUsesRawDataDirectoryPrefix(t *testing.T) {
	f := setup(t)
	base := t.TempDir()
	actual := filepath.Join(base, "actual")
	child := filepath.Join(actual, "child")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(child, link); err != nil {
		t.Fatal(err)
	}
	f.handler.(*handler).o.DataDir = link + "/.."
	if err := access.NewGrantsRepo(f.store).SetGrants(context.Background(), f.users["owner"].ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/v1/sessions/"+f.row.ID+"/inbox", strings.NewReader(`{"filename":"image","mime":"image/png","data_b64":"aGVsbG8="}`))
	r.Header.Set("X-Fixture-User", "owner")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	var out struct {
		Path string `json:"path"`
	}
	json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	files, err := os.ReadDir(filepath.Join(actual, "sessions", f.row.ID, "inbox"))
	if err != nil || len(files) != 1 {
		t.Fatalf("physical inbox %v %v; response %s", files, err, out.Path)
	}
	if !strings.HasPrefix(out.Path, link+"/../sessions/") {
		t.Fatal("raw response path changed", out.Path)
	}
}
