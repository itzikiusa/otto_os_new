package httpjson

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

type limitedFixtureBody struct {
	reader io.Reader
	read   int
	closed bool
}

func (b *limitedFixtureBody) Read(p []byte) (int, error) {
	n, e := b.reader.Read(p)
	b.read += n
	return n, e
}
func (b *limitedFixtureBody) Close() error { b.closed = true; return nil }
func TestDecodeLimitExactBoundaryAndOneByteOverflow(t *testing.T) {
	schema := Schema{Name: "Fixture", Fields: []Field{{Name: "x", Kind: Bool, Required: true}}}
	raw := `{"x":true}`
	for _, extra := range []string{"", " "} {
		body := &limitedFixtureBody{reader: strings.NewReader(raw + extra + strings.Repeat(" ", 50))}
		r := httptest.NewRequest("POST", "/", body)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		_, ok := DecodeLimit(w, r, schema, int64(len(raw)+len(extra)))
		if ok || w.Code != 413 || body.read != len(raw)+len(extra)+1 || body.closed {
			t.Fatal(ok, w.Code, body.read, body.closed)
		}
	}
	r := httptest.NewRequest("POST", "/", strings.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	if _, ok := DecodeLimit(w, r, schema, int64(len(raw))); !ok {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestDecodeLimitMediaRejectDoesNotReadOrCloseBody(t *testing.T) {
	body := &limitedFixtureBody{reader: strings.NewReader(`{"x":true}`)}
	r := httptest.NewRequest("POST", "/", body)
	w := httptest.NewRecorder()
	if _, ok := DecodeLimit(w, r, Schema{}, 257*1024*1024); ok || w.Code != 415 || body.read != 0 || body.closed {
		t.Fatal(ok, w.Code, body.read, body.closed)
	}
}
func TestDecodeDefaultRemainsTwoMiB(t *testing.T) {
	raw := `{"x":true}` + strings.Repeat(" ", DefaultBodyLimit)
	r := httptest.NewRequest("POST", "/", strings.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	if _, ok := Decode(w, r, Schema{Name: "Fixture", Fields: []Field{{Name: "x", Kind: Bool, Required: true}}}); ok || w.Code != 413 {
		t.Fatal(ok, w.Code)
	}
}
