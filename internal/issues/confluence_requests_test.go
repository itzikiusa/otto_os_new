package issues

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestConfluenceRequestTypedSchemas(t *testing.T) {
	for _, c := range []struct {
		object, seq string
		new         func() any
	}{{`{"space_key":"S","title":"T"}`, `["S","T"]`, func() any { return &CreateConfluencePageReq{} }}, {`{"body_md":"body","base_version":-1}`, `[null,"body",null,-1]`, func() any { return &UpdateConfluencePageReq{} }}, {`{"body_html":"<p>b</p>"}`, `[null,"<p>b</p>"]`, func() any { return &AddConfluenceCommentReq{} }}} {
		a, b := c.new(), c.new()
		if e := json.Unmarshal([]byte(c.object), a); e != nil {
			t.Fatal(e)
		}
		if e := json.Unmarshal([]byte(c.seq), b); e != nil || !reflect.DeepEqual(a, b) {
			t.Fatal(a, b, e)
		}
		if e := json.Unmarshal([]byte(`null`), c.new()); e == nil {
			t.Fatal("null struct accepted")
		}
	}
	for _, bad := range []string{`{"space_key":"S","title":"T","title":"U"}`, `{"space_key":"S","title":1}`, `["S"]`} {
		if e := json.Unmarshal([]byte(bad), &CreateConfluencePageReq{}); e == nil {
			t.Fatal(bad)
		}
	}
}
