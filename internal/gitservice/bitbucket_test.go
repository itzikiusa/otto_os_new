package gitservice

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBitbucketBasicBearerFallbackAndRequestChangesOrder(t *testing.T) {
	var sequence []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/user" {
			if strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
				w.WriteHeader(401)
				return
			}
			if r.Header.Get("Authorization") != "Bearer fixture" {
				t.Error(r.Header)
			}
			w.Header().Set("X-OAuth-Scopes", "repository, pullrequest")
			io.WriteString(w, `{"username":"alice"}`)
			return
		}
		sequence = append(sequence, r.URL.Path)
		if strings.HasSuffix(r.URL.Path, "/comments") {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["content"].(map[string]any)["raw"] != "reason" {
				t.Error(body)
			}
			io.WriteString(w, `{"id":11}`)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/request-changes") {
			t.Error(r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		if len(body) != 0 {
			t.Error("request-changes must have no body")
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	client := newBitbucketWithBase("alice", "fixture", server.URL, ProviderHTTPOptions{Cache: NewProviderPageCache()})
	check, err := client.VerifyToken(context.Background())
	if err != nil || check.Login != "alice" || len(check.Scopes) != 2 {
		t.Fatalf("check=%+v err=%v", check, err)
	}
	reason := " reason \n"
	if err := client.RequestChanges(context.Background(), RemoteRef{"acme", "app"}, 7, &reason); err != nil {
		t.Fatal(err)
	}
	if len(sequence) != 2 || !strings.HasSuffix(sequence[0], "/comments") || !strings.HasSuffix(sequence[1], "/request-changes") {
		t.Fatal(sequence)
	}
}
func TestBitbucketAsyncMergePollsRealTaskAndRefusesForeignLocation(t *testing.T) {
	var polls atomic.Int32
	var mode atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("foreign task received credentials") }))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/merge") {
			location := "/tasks/1"
			if mode.Load() == 1 {
				location = other.URL
			}
			w.Header().Set("Location", location)
			w.WriteHeader(202)
			return
		}
		if r.URL.Path != "/tasks/1" {
			t.Error(r.URL.Path)
		}
		if polls.Add(1) == 1 {
			io.WriteString(w, `{"task_status":"PENDING"}`)
		} else {
			io.WriteString(w, `{"task_status":"SUCCESS"}`)
		}
	}))
	defer server.Close()
	client := newBitbucketWithBase("alice", "fixture", server.URL, ProviderHTTPOptions{Cache: NewProviderPageCache()})
	if err := client.mergePolling(context.Background(), RemoteRef{"acme", "app"}, 7, "squash", true, time.Millisecond, 100*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if polls.Load() != 2 {
		t.Fatal(polls.Load())
	}
	mode.Store(1)
	errorKind(t, client.mergePolling(context.Background(), RemoteRef{"acme", "app"}, 7, "merge", false, time.Millisecond, time.Millisecond), core.Conflict)
}
func TestBitbucketCommentFailureNeverMarksChangesRequested(t *testing.T) {
	var changes atomic.Int32
	var comments atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/comments") {
			comments.Add(1)
			w.WriteHeader(502)
			return
		}
		changes.Add(1)
		w.WriteHeader(204)
	}))
	defer server.Close()
	client := newBitbucketWithBase("alice", "fixture", server.URL, ProviderHTTPOptions{Cache: NewProviderPageCache()})
	reason := "reason"
	errorKind(t, client.RequestChanges(context.Background(), RemoteRef{"acme", "app"}, 7, &reason), core.Upstream)
	if changes.Load() != 0 || comments.Load() != 1 {
		t.Fatalf("comments=%d changes=%d", comments.Load(), changes.Load())
	}
}
func TestBitbucketAsyncMergeFailurePendingAndSynchronousContracts(t *testing.T) {
	var mode atomic.Int32
	var polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/merge") {
			if mode.Load() == 0 {
				io.WriteString(w, `{}`)
				return
			}
			w.Header().Set("Location", "/tasks/fixture")
			w.WriteHeader(202)
			return
		}
		polls.Add(1)
		switch mode.Load() {
		case 1:
			io.WriteString(w, `{"task_status":"FAILED","merge_result":{"error":{"message":"hook refused"}}}`)
		case 2:
			io.WriteString(w, `{"task_status":"PENDING"}`)
		case 3:
			io.WriteString(w, `{"task_status":"FAILED","merge_result":{"error":{"message":null},"message":"must not replace a present null"}}`)
		}
	}))
	defer server.Close()
	client := newBitbucketWithBase("fixture", "secret", server.URL, ProviderHTTPOptions{Cache: NewProviderPageCache()})
	remote := RemoteRef{"fixture", "repo"}
	if err := client.mergePolling(context.Background(), remote, 7, "merge", false, time.Millisecond, 10*time.Millisecond); err != nil || polls.Load() != 0 {
		t.Fatalf("synchronous merge %v polls%d", err, polls.Load())
	}
	for _, test := range []struct {
		mode   int32
		reason string
	}{{1, "hook refused"}, {2, "hasn't finished"}, {3, "Bitbucket reported the merge as failed"}} {
		mode.Store(test.mode)
		err := client.mergePolling(context.Background(), remote, 7, "merge", false, time.Millisecond, 3*time.Millisecond)
		errorKind(t, err, core.Conflict)
		if !strings.Contains(err.Error(), test.reason) {
			t.Errorf("mode%d: %v", test.mode, err)
		}
	}
}
