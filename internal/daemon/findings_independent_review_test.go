package daemon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/findingsrepo"
	"otto/internal/reporules"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIndependentManualFindingPositiveActionsAndSourceWire(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	ctx := context.Background()
	for _, q := range []string{`INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('independent-repo','` + ws + `','private','/private','now')`, `INSERT INTO pr_reviews(id,repo_id,pr_number,created_at) VALUES('independent-review','independent-repo',0,'now')`} {
		if _, e := f.store.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	r := findingsrepo.New(f.store)
	cases := []struct{ action, body, want string }{{"accept", "", "accepted"}, {"false-positive", `{"reason":"<source>&\u2028"}`, "false_positive"}, {"approve", `{"decision":"approved","note":"<source>&\u2028"}`, "accepted"}, {"approve", `{"decision":"anything_else"}`, "false_positive"}}
	for i, c := range cases {
		v, _, e := r.Upsert(ctx, findingsrepo.NewFinding{ReviewID: "independent-review", WorkspaceID: ws, RepoID: "independent-repo", Title: "<source>&\u2028", Body: "body", Severity: "high", Fingerprint: string(rune('a' + i)), RunID: "run", Reviewer: "review"})
		if e != nil {
			t.Fatal(e)
		}
		p := "/api/v1/findings/" + v.ID
		resp := call(t, f.app.handler, "POST", p+"/"+c.action, c.body, token, nil)
		status(t, resp, 200)
		var result struct {
			Status string `json:"status"`
		}
		if e = json.Unmarshal(resp.Body.Bytes(), &result); e != nil || result.Status != c.want {
			t.Fatal(resp.Body.String(), e)
		}
		detail := call(t, f.app.handler, "GET", p, "", token, nil)
		status(t, detail, 200)
		if !strings.Contains(detail.Body.String(), "<source>&\u2028") {
			t.Fatal("source wire escaping", detail.Body.String())
		}
	}
}

type independentHeldBody struct {
	started     chan struct{}
	release     chan struct{}
	start, stop sync.Once
	data        *strings.Reader
	closed      atomic.Bool
}

func (b *independentHeldBody) Read(p []byte) (int, error) {
	b.start.Do(func() { close(b.started) })
	<-b.release
	return b.data.Read(p)
}
func (b *independentHeldBody) Close() error {
	b.closed.Store(true)
	b.stop.Do(func() { close(b.release) })
	return nil
}
func TestIndependentManualRequestAdmissionOnClose(t *testing.T) {
	for _, kind := range []string{"repo-rules", "findings"} {
		t.Run(kind, func(t *testing.T) {
			f, token, ws := repoRulesPrivateFixture(t)
			ctx := context.Background()
			var path, body string
			if kind == "repo-rules" {
				rule, e := reporules.New(f.store).Create(ctx, ws, "actor", reporules.NewRule{Title: "private", Body: "private"})
				if e != nil {
					t.Fatal(e)
				}
				path = "/api/v1/repo-rules/" + rule.ID + "/toggle"
				body = `{"enabled":false}`
			} else {
				for _, q := range []string{`INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('held-repo','` + ws + `','private','/private','now')`, `INSERT INTO pr_reviews(id,repo_id,pr_number,created_at) VALUES('held-review','held-repo',0,'now')`} {
					if _, e := f.store.Writer.Exec(q); e != nil {
						t.Fatal(e)
					}
				}
				v, _, e := findingsrepo.New(f.store).Upsert(ctx, findingsrepo.NewFinding{ReviewID: "held-review", WorkspaceID: ws, RepoID: "held-repo", Title: "private", Body: "body", Severity: "high", Fingerprint: "held", RunID: "run", Reviewer: "review"})
				if e != nil {
					t.Fatal(e)
				}
				path = "/api/v1/findings/" + v.ID + "/waive"
				body = `{"reason":"private"}`
			}
			held := &independentHeldBody{started: make(chan struct{}), release: make(chan struct{}), data: strings.NewReader(body)}
			defer held.Close()
			req := httptest.NewRequest("POST", path, nil)
			req.Body = held
			req.Host = "localhost"
			req.RemoteAddr = "127.0.0.1:32123"
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			done := make(chan struct{})
			go func() { defer close(done); f.app.handler.ServeHTTP(w, req) }()
			select {
			case <-held.started:
			case <-time.After(time.Second):
				t.Fatal("handler did not reach private body")
			}
			closed := make(chan struct{})
			go func() { f.app.Close(); close(closed) }()
			select {
			case <-closed:
				if !held.closed.Load() {
					t.Error("application.Close returned without closing/joining admitted handler body")
				}
			case <-time.After(time.Second):
				t.Error("application.Close failed to interrupt and join admitted body")
			}
			held.Close()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("handler failed to join after controlled release")
			}
			<-closed
			if w.Code == 200 {
				t.Error("admitted mutation succeeded after application.Close", w.Body.String())
			}
		})
	}
}
