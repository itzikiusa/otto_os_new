package designhallhttp

import (
	"strconv"
	"testing"
)

func TestSourceJSONErrorBytesAndHEADLength(t *testing.T) {
	f := setup(t)
	id, _ := created(t, f, "T", "<p>x</p>")
	r := js(f, "viewer", "PATCH", "/design/artifacts/"+id, `{}`)
	code(t, r, 403)
	want := `{"code":"forbidden","message":"forbidden: requires design:edit"}`
	if r.Body.String() != want {
		t.Fatalf("JSON wire got%q want%q", r.Body.String(), want)
	}
	r = js(f, "viewer", "HEAD", "/design/artifacts/"+id, "")
	code(t, r, 403)
	if r.Body.Len() != 0 || r.Header().Get("Content-Length") != strconv.Itoa(len(want)) {
		t.Fatal(r.Body.String(), r.Header())
	}
}

func TestSourceETagHeaderRequiresVisibleASCIIAsWholeValue(t *testing.T) {
	f := setup(t)
	id, _ := created(t, f, "T", "<p>x</p>")
	path := "/design/artifacts/" + id + "/content"
	r := js(f, "editor", "GET", path, "")
	etag := r.Header().Get("ETag")
	for _, bad := range []string{"é," + etag, string([]byte{0xff}) + "," + etag, "bad\x7f," + etag} {
		code(t, tagged(f, path, bad), 200)
	}
	code(t, tagged(f, path, "\t W/"+etag+"\t"), 304)
}
