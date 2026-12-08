package sharemanagement

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestShareHTTPActualAuthDTOOwnershipMethodsAndPosture(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	tokens := auth.New(f.store)
	raw, _, e := tokens.IssueAPIToken(ctx, f.owner.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(f.store).SetGrants(ctx, f.owner.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}, {Feature: access.Settings, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	h, e := NewHTTP(HTTPOptions{Lifecycle: ctx, Service: f.s, Resolve: func(r *http.Request) (auth.Context, error) {
		v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(r.Context(), v)
	}, Guard: func(*http.Request, auth.Context, string) error { return nil }})
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	call := func(method, path, body, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	path := "/api/v1/sessions/" + f.session.ID
	if w := call("GET", path+"/shares", "", ""); w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("PUT", path+"/share", "", raw); w.Code != 405 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("POST", path+"/share", `{"role":5}`, raw); w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	w := call("POST", path+"/share", `["viewer",60," label "]`, raw)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var minted CreateShareResponse
	if e = json.Unmarshal(w.Body.Bytes(), &minted); e != nil {
		t.Fatal(e)
	}
	if w = call("GET", path+"/shares", "", raw); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call("HEAD", path+"/shares", "", raw); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call("GET", "/api/v1/auth/shares", "", raw); w.Code != 200 || !strings.Contains(w.Body.String(), `"session_title":"private title"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call("DELETE", "/api/v1/auth/shares/"+minted.Info.ID, "", raw); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call("GET", "/api/v1/security-posture", "", raw); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e = f.store.Writer.Exec(`UPDATE users SET is_root=1 WHERE id='owner'`); e != nil {
		t.Fatal(e)
	}
	if w = call("GET", "/api/v1/security-posture", "", raw); w.Code != 200 || !strings.Contains(w.Body.String(), `"network_listener":false`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call("GET", "/api/v1/audit-log?action=share.revoke&limit=1", "", raw); w.Code != 200 || !strings.Contains(w.Body.String(), `"total":1`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call("HEAD", "/api/v1/sessions/%ff/shares", "", raw); w.Code != 400 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	h.Close()
	if w = call("GET", path+"/shares", "", raw); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = f.store.Reader.PingContext(ctx); e != nil {
		t.Fatal("borrowed store closed", e)
	}
}

type shareBlockedBody struct {
	entered, closing, release chan struct{}
	read, close               sync.Once
}

func (b *shareBlockedBody) Read([]byte) (int, error) {
	b.read.Do(func() { close(b.entered) })
	<-b.closing
	return 0, io.ErrClosedPipe
}
func (b *shareBlockedBody) Close() error {
	b.close.Do(func() { close(b.closing); <-b.release })
	return nil
}
func TestShareHTTPCallerAndOwnerCancellationJoinOriginalBodyCallback(t *testing.T) {
	for _, mode := range []string{"caller", "owner"} {
		t.Run(mode, func(t *testing.T) {
			f := newShareFixture(t)
			ctx := context.Background()
			if e := access.NewGrantsRepo(f.store).SetGrants(ctx, f.owner.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
				t.Fatal(e)
			}
			h, e := NewHTTP(HTTPOptions{Lifecycle: ctx, Service: f.s, Resolve: func(*http.Request) (auth.Context, error) {
				return auth.Context{RealUser: f.owner, EffectiveUser: f.owner}, nil
			}, Guard: func(*http.Request, auth.Context, string) error { return nil }})
			if e != nil {
				t.Fatal(e)
			}
			body := &shareBlockedBody{entered: make(chan struct{}), closing: make(chan struct{}), release: make(chan struct{})}
			var release sync.Once
			unblock := func() { release.Do(func() { close(body.release) }) }
			defer func() { unblock(); h.Close() }()
			request, cancel := context.WithCancel(ctx)
			defer cancel()
			r := httptest.NewRequest("POST", "/api/v1/sessions/"+f.session.ID+"/share", nil).WithContext(request)
			r.Header.Set("Content-Type", "application/json")
			r.Body = body
			served := make(chan struct{})
			go func() { defer close(served); h.ServeHTTP(httptest.NewRecorder(), r) }()
			select {
			case <-body.entered:
			case <-time.After(time.Second):
				t.Fatal("actual extractor did not read")
			}
			var closed chan struct{}
			if mode == "owner" {
				closed = make(chan struct{})
				go func() { defer close(closed); h.Close() }()
			} else {
				cancel()
			}
			select {
			case <-body.closing:
			case <-time.After(time.Second):
				t.Fatal("original Body not interrupted")
			}
			select {
			case <-served:
				t.Fatal("handler did not join Body.Close callback")
			case <-time.After(20 * time.Millisecond):
			}
			unblock()
			select {
			case <-served:
			case <-time.After(time.Second):
				t.Fatal("callback not joined")
			}
			if closed != nil {
				select {
				case <-closed:
				case <-time.After(time.Second):
					t.Fatal("owner Close not joined")
				}
			}
		})
	}
}
