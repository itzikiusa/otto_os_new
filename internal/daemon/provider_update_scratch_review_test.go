package daemon

import (
	"context"
	"io"
	"net/http/httptest"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
	"strings"
	"sync/atomic"
	"testing"
)

type providerScratchBody struct{ read atomic.Int32 }

func (b *providerScratchBody) Read([]byte) (int, error) { b.read.Add(1); return 0, io.EOF }
func (b *providerScratchBody) Close() error             { return nil }
func TestProviderUpdateScratchGuardPrecedesBodyFeatureAndCreate(t *testing.T) {
	f, token, _, _, _ := providerUpdateControlledFixture(t)
	var creates atomic.Int32
	f.app.providerUpdate.create = func(context.Context, workspaces.Workspace, string, sessionmanager.CreateRequest, *pty.CommandSpec) (sessionmodel.Session, error) {
		creates.Add(1)
		return sessionmodel.Session{}, nil
	}
	for _, id := range []string{"scratch", "%73cratch", "scr%61tch"} {
		for _, method := range []string{"POST", "GET", "BREW"} {
			path := "/api/v1/workspaces/" + id + "/providers/update"
			status(t, call(t, f.app.handler, method, path, "", "", nil), 401)
			body := &providerScratchBody{}
			q := httptest.NewRequest(method, path, strings.NewReader(`{`))
			q.Body = body
			q.Host = "localhost"
			q.RemoteAddr = "127.0.0.1:1234"
			q.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			f.app.handler.ServeHTTP(w, q)
			status(t, w, 404)
			if w.Body.Len() != 0 || body.read.Load() != 0 {
				t.Fatalf("scratch rejection leaked body/read: %q reads%d", w.Body.String(), body.read.Load())
			}
		}
	}
	if creates.Load() != 0 {
		t.Fatal("scratch route reached Create")
	}
}
