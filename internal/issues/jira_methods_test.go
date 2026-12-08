package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"strings"
	"sync/atomic"
	"testing"
)

func TestJiraRemainingMethodsUseActualPrivateHTTP(t *testing.T) {
	var reads, posts, puts atomic.Int32
	description := any(nil)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Basic ZTp0" {
			t.Error("missing credential")
		}
		if strings.Contains(r.URL.EscapedPath(), "/K/../x") {
			t.Error("unescaped path")
		}
		switch r.Method {
		case "GET":
			reads.Add(1)
			switch {
			case strings.Contains(r.URL.Path, "/attachment/content/"):
				w.Header().Set("Content-Type", "image/x-fixture")
				w.Write([]byte{0, 0xff, 1})
			case strings.HasSuffix(r.URL.Path, "/editmeta"):
				fmt.Fprint(w, `{"fields":{"labels":{"schema":{"type":"array","items":"string"}}}}`)
			case strings.Contains(r.URL.Path, "/project/"):
				fmt.Fprint(w, `{"issueTypes":[{"name":"Story"},{"name":"Sub-task","subtask":true},{"name":""}]}`)
			case strings.Contains(r.URL.Path, "/user/assignable/"):
				fmt.Fprint(w, `[{"accountId":"id","displayName":"Name"}]`)
			default:
				json.NewEncoder(w).Encode(map[string]any{"id": "10001", "key": "K-1", "fields": map[string]any{"summary": "s", "status": map[string]any{"name": "Open"}, "issuetype": map[string]any{"name": "Task"}, "description": description, "assignee": map[string]any{"displayName": "Alice"}}})
			}
		case "POST", "PUT":
			if r.Method == "POST" {
				posts.Add(1)
			} else {
				puts.Add(1)
			}
			var payload map[string]any
			if e := json.NewDecoder(r.Body).Decode(&payload); e != nil {
				t.Error(e)
			}
			switch {
			case strings.HasSuffix(r.URL.Path, "/comment"):
				if issueStringAt(payload, "body", "type") != "doc" {
					t.Error(payload)
				}
				fmt.Fprint(w, `{"id":"comment","self":"comment-url"}`)
			case strings.HasSuffix(r.URL.Path, "/transitions"):
				if issueStringAt(payload, "transition", "id") != "31" {
					t.Error(payload)
				}
				w.WriteHeader(204)
			case strings.HasSuffix(r.URL.Path, "/assignee"):
				if issueStringAt(payload, "accountId") != "-1" {
					t.Error(payload)
				}
				w.WriteHeader(204)
			case strings.HasSuffix(r.URL.Path, "/issue"):
				if issueStringAt(payload, "fields", "project", "key") != "P" {
					t.Error(payload)
				}
				fmt.Fprint(w, `{"key":"P-2"}`)
			default:
				w.WriteHeader(204)
			}
		}
	}))
	defer s.Close()
	c := NewJiraClient(s.URL, "e", "t")
	ctx := context.Background()
	key := "K/../x"
	detail, e := c.GetIssue(ctx, key)
	if e != nil || detail.Key != key || detail.Summary != "s" || detail.Assignee != "Alice" {
		t.Fatal(detail, e)
	}
	full, e := c.GetIssueFull(ctx, key)
	if e != nil || full.ID != "10001" {
		t.Fatal(full, e)
	}
	id, e := c.GetIssueID(ctx, key)
	if e != nil || id != "10001" {
		t.Fatal(id, e)
	}
	comment, e := c.AddComment(ctx, key, "**hi**")
	if e != nil || comment.ID != "comment" || comment.URL == nil || *comment.URL != "comment-url" {
		t.Fatal(comment, e)
	}
	if e = c.TransitionIssue(ctx, key, "31"); e != nil {
		t.Fatal(e)
	}
	users, e := c.ListAssignable(ctx, key)
	if e != nil || len(users) != 1 || users[0].AccountID != "id" {
		t.Fatal(users, e)
	}
	if e = c.AssignIssue(ctx, key, "-1"); e != nil {
		t.Fatal(e)
	}
	mime, raw, e := c.AttachmentBytes(ctx, "a/../b")
	if e != nil || mime != "image/x-fixture" || string(raw) != string([]byte{0, 0xff, 1}) {
		t.Fatal(mime, raw, e)
	}
	if e = c.UpdateDescription(ctx, key, "replacement"); e != nil {
		t.Fatal(e)
	}
	meta, e := c.Editmeta(ctx, key)
	if e != nil || len(meta) != 1 || meta[0].Key != "labels" {
		t.Fatal(meta, e)
	}
	if e = c.UpdateFields(ctx, key, map[string]any{"custom": json.Number("9007199254740993")}); e != nil {
		t.Fatal(e)
	}
	created, e := c.CreateIssue(ctx, "P", "Story", "title", "description")
	if e != nil || created.Key != "P-2" || created.URL != s.URL+"/browse/P-2" {
		t.Fatal(created, e)
	}
	types, e := c.ListIssueTypes(ctx, "P")
	if e != nil || strings.Join(types, ",") != "Story" {
		t.Fatal(types, e)
	}
	before := puts.Load()
	description = map[string]any{"type": "doc", "content": []any{map[string]any{"type": "mention"}}}
	e = c.UpdateDescription(ctx, key, "lossy")
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict || puts.Load() != before || !strings.Contains(ce.Detail, "edit the description in Jira") {
		t.Fatal(e, puts.Load(), before)
	}
	if reads.Load() < 8 || posts.Load() != 3 || puts.Load() != 3 {
		t.Fatal(reads.Load(), posts.Load(), puts.Load())
	}
}
func TestJiraDevStatusTwelveRequestsNotRetried(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("issueId") != "42" {
			t.Error(r.URL.Query())
		}
		if r.URL.Query().Get("applicationType") == "github" && r.URL.Query().Get("dataType") == "pullrequest" {
			fmt.Fprint(w, `{"detail":[{"pullRequests":[{"id":"1","name":"first"}]}]}`)
			return
		}
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(429)
	}))
	defer s.Close()
	out, e := NewJiraClient(s.URL, "e", "t").DevStatus(context.Background(), "42")
	if e != nil || calls.Load() != 12 || len(out.PullRequests) != 1 || out.PullRequests[0].Name != "first" {
		t.Fatal(out, e, calls.Load())
	}
}
