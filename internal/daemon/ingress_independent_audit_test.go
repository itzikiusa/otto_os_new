package daemon

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type ingressAuditBody struct {
	entered, release, closed             chan struct{}
	enteredOnce, releaseOnce, closedOnce sync.Once
	reader                               *strings.Reader
}

func newIngressAuditBody(payload string) *ingressAuditBody {
	return &ingressAuditBody{entered: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{}), reader: strings.NewReader(payload)}
}
func (b *ingressAuditBody) Read(p []byte) (int, error) {
	b.enteredOnce.Do(func() { close(b.entered) })
	<-b.release
	select {
	case <-b.closed:
		return 0, io.ErrClosedPipe
	default:
		return b.reader.Read(p)
	}
}
func (b *ingressAuditBody) Close() error {
	b.closedOnce.Do(func() { close(b.closed) })
	b.releaseOnce.Do(func() { close(b.release) })
	return nil
}
func (b *ingressAuditBody) releasePayload() { b.releaseOnce.Do(func() { close(b.release) }) }
func TestIndependentCoreIngressCannotMutateAfterApplicationClose(t *testing.T) {
	t.Parallel()
	for _, family := range []string{"workspace", "settings", "connection"} {
		t.Run(family, func(t *testing.T) {
			f, token, ws := workbenchActualFixture(t)
			method, path, latePath, payload, query := "POST", "/api/v1/workspaces", "/api/v1/workspaces", "", `SELECT COUNT(*) FROM workspaces WHERE name='ingress-owned-probe'`
			switch family {
			case "workspace":
				b, _ := json.Marshal(map[string]any{"name": "ingress-owned-probe", "root_path": t.TempDir()})
				payload = string(b)
			case "settings":
				method = "PUT"
				path = "/api/v1/settings"
				latePath = path
				payload = `{"ingress_owned_probe":true}`
				query = `SELECT COUNT(*) FROM settings WHERE key='ingress_owned_probe'`
			case "connection":
				path = "/api/v1/workspaces/" + ws + "/connections"
				latePath = path
				payload = `{"name":"ingress-owned-probe","kind":"ssh","params":{"host":"fixture.invalid","user":"fixture"}}`
				query = `SELECT COUNT(*) FROM connections WHERE name='ingress-owned-probe'`
			}
			body := newIngressAuditBody(payload)
			defer body.Close()
			req := httptest.NewRequest(method, path, nil)
			req.Host = "localhost"
			req.RemoteAddr = "127.0.0.1:1234"
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			req.Body = body
			req.ContentLength = int64(len(payload))
			w := httptest.NewRecorder()
			handled := make(chan struct{})
			go func() { defer close(handled); f.app.handler.ServeHTTP(w, req) }()
			select {
			case <-body.entered:
			case <-time.After(3 * time.Second):
				body.Close()
				<-handled
				t.Fatal("request did not reach owned stalled body", w.Code, w.Body.String())
			}
			var before int
			if e := f.store.Reader.QueryRow(query).Scan(&before); e != nil || before != 0 {
				body.Close()
				<-handled
				t.Fatal(before, e)
			}
			closed := make(chan struct{})
			go func() { defer close(closed); f.app.Close() }()
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				body.Close()
				<-handled
				<-closed
				t.Fatal("app close did not cancel/join owned HTTP")
			}
			bodyClosed := false
			select {
			case <-body.closed:
				bodyClosed = true
			default:
			}
			body.releasePayload()
			select {
			case <-handled:
			case <-time.After(3 * time.Second):
				body.Close()
				<-handled
				t.Fatal("accepted request did not finish after owned release")
			}
			var after int
			if e := f.store.Reader.QueryRow(query).Scan(&after); e != nil {
				t.Fatal(e)
			}
			t.Logf("family=%s bodyClosedBeforeCloseReturned=%v response=%d postCloseMutationRows=%d", family, bodyClosed, w.Code, after)
			if !bodyClosed {
				t.Error("application.Close returned while accepted core HTTP body remained open")
			}
			if after != 0 {
				t.Error("accepted core request committed a mutation after application.Close returned", after)
			}
			if e := f.store.Reader.Ping(); e != nil {
				t.Fatal("application closed borrowed Store", e)
			}
			late := call(t, f.app.handler, "GET", latePath, "", token, nil)
			if late.Code != 503 {
				t.Errorf("core ingress admitted after application.Close: status %d want503", late.Code)
			}
		})
	}
}
