package issues

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestResponseModelsStrictSerde(t *testing.T) {
	for _, c := range []struct {
		name, object, sequence string
		new                    func() any
	}{{"space", `{"key":"S","name":"N"}`, `["S","N"]`, func() any { return &ConfluenceSpace{} }}, {"summary", `{"id":"1","title":"T","space_key":"S","url":"u"}`, `["1","T","S","u"]`, func() any { return &ConfluencePageSummary{} }}, {"comment", `{"id":"1","author":"A","body_md":"B","created":"C"}`, `["1","A","B","C"]`, func() any { return &PageComment{} }}, {"ref", `{"id":"1","url":null}`, `["1",null]`, func() any { return &CommentRef{} }}, {"page", `{"id":"1","title":"T","space_key":"S","url":"u","version":1,"body_md":"b"}`, `["1","T","S","u",1,"b"]`, func() any { return &ConfluencePageResp{} }}, {"check", `{"name":"n","ok":true,"detail":"d"}`, `["n",true,"d"]`, func() any { return &VerificationCheck{} }}, {"verification", `{"ok":true,"checks":[]}`, `[true,[]]`, func() any { return &IssueVerification{} }}, {"created", `{"key":"K-1","url":"u"}`, `["K-1","u"]`, func() any { return &CreateIssueResp{} }}} {
		t.Run(c.name, func(t *testing.T) {
			a, b := c.new(), c.new()
			if e := json.Unmarshal([]byte(c.object), a); e != nil {
				t.Fatal(e)
			}
			if e := json.Unmarshal([]byte(c.sequence), b); e != nil || !reflect.DeepEqual(a, b) {
				t.Fatal(a, b, e)
			}
			for _, bad := range []string{"null", "{}", `{"unknown":1}`} {
				if e := json.Unmarshal([]byte(bad), c.new()); e == nil {
					t.Fatal("invalid accepted", bad)
				}
			}
		})
	}
	for _, bad := range []string{`{"name":"n","Name":"x","ok":true,"detail":"d","name":"again"}`, `{"ok":true,"checks":null}`} {
		if bad[2] == 'n' {
			if e := json.Unmarshal([]byte(bad), &VerificationCheck{}); e == nil {
				t.Fatal(bad)
			}
		} else if e := json.Unmarshal([]byte(bad), &IssueVerification{}); e == nil {
			t.Fatal(bad)
		}
	}
}
func TestFlattenedWriteResponseSerde(t *testing.T) {
	for _, c := range []struct {
		raw string
		new func() any
	}{{`{"id":"1","title":"T","space_key":"S","url":"u","version":1,"body_md":"b","verification":{"ok":true,"checks":[]}}`, func() any { return &PageWriteResp{} }}, {`{"id":"1","url":null,"verification":{"ok":true,"checks":[]}}`, func() any { return &CommentWriteResp{} }}} {
		if e := json.Unmarshal([]byte(c.raw), c.new()); e != nil {
			t.Fatal(e)
		}
		for _, bad := range []string{`[]`, `null`, `{"id":"1","url":null}`, `{"id":"1","id":"2","url":null,"verification":{"ok":true,"checks":[]}}`} {
			if e := json.Unmarshal([]byte(bad), c.new()); e == nil {
				t.Fatal("flatten accepted", bad)
			}
		}
	}
}
