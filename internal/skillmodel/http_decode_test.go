package skillmodel

import (
	"otto/internal/serdejson"
	"strings"
	"testing"
)

func TestDirectHTTPDTOEntryRetainsTypedFailureBeforeLateSyntax(t *testing.T) {
	_, e := DecodeJSON[StartSkillReviewReq]([]byte(`{"skill_name":"a","skill_name":"b","later":`))
	if e == nil || !strings.Contains(e.Error(), "duplicate field `skill_name`") {
		t.Fatalf("typed visitor precedence lost: %v", e)
	}
	s := SchemaFor[StartSkillReviewReq]()
	if s.Name != "StartSkillReviewReq" {
		t.Fatal(s.Name)
	}
	v, e := DecodeJSON[StartSkillReviewReq]([]byte(`{"skill_name":"fixture"}`))
	if e != nil || v.SkillName != "fixture" || v.Providers == nil {
		t.Fatal(v, e)
	}
	_, pe := serdejson.Parse([]byte(`{"skill_name":1}`), s)
	if pe == nil {
		t.Fatal("typed field accepted number")
	}
}
