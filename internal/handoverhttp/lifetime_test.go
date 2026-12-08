package handoverhttp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/handover"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"sync"
	"testing"
	"time"
)

type unusedManager struct{}

func (unusedManager) Get(context.Context, string) (sessionmodel.Session, error) {
	return sessionmodel.Session{}, errors.New("unexpected manager read")
}
func (unusedManager) UpdateMeta(context.Context, string, json.RawMessage) (sessionmodel.Session, error) {
	return sessionmodel.Session{}, errors.New("unexpected metadata write")
}
func (unusedManager) Archive(context.Context, string) (sessionmodel.Session, error) {
	return sessionmodel.Session{}, errors.New("unexpected archive")
}
func (unusedManager) SubmitText(context.Context, string, string) error {
	return errors.New("unexpected submission")
}

type unusedAuthority struct{}

func (unusedAuthority) Editor(context.Context, identity.User, string) error {
	return errors.New("unexpected role read")
}
func (unusedAuthority) Owner(context.Context, identity.User, sessionmodel.Session) error {
	return errors.New("unexpected owner read")
}
func lifetimeFixture(t *testing.T) (*Handler, *handover.Service) {
	t.Helper()
	s, e := handover.New(handover.Options{Lifecycle: context.Background(), Manager: unusedManager{}, Authority: unusedAuthority{}, Create: func(context.Context, identity.User, sessionmodel.Session, string, string) (sessionmodel.Session, error) {
		return sessionmodel.Session{}, errors.New("unexpected create")
	}, Gather: func(context.Context, sessionmodel.Session) (string, error) {
		return "", errors.New("unexpected context")
	}, Git: func(context.Context, sessionmodel.Session) (string, error) { return "", errors.New("unexpected Git") }, Summarize: func(context.Context, string, string, *string, time.Duration) (string, error) {
		return "", errors.New("unexpected summary")
	}, WaitReady: func(context.Context, string) error { return errors.New("unexpected readiness") }, Notice: func(string, string, string) { t.Error("unexpected notice") }})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	h, e := New(Options{Service: s, Resolve: func(*http.Request) (auth.Context, error) {
		return auth.Context{EffectiveUser: identity.User{ID: "owner"}}, nil
	}, Guard: func(*http.Request, auth.Context, string) error { return nil }})
	if e != nil {
		t.Fatal(e)
	}
	return h, s
}

type blockedBody struct {
	entered, released chan struct{}
	enter, release    sync.Once
}

func newBlockedBody() *blockedBody {
	return &blockedBody{entered: make(chan struct{}), released: make(chan struct{})}
}
func (b *blockedBody) Read([]byte) (int, error) {
	b.enter.Do(func() { close(b.entered) })
	<-b.released
	return 0, io.EOF
}
func (b *blockedBody) Close() error { b.release.Do(func() { close(b.released) }); return nil }
func TestHTTPServiceLifetimeClosesAndJoinsOriginalAcceptedBody(t *testing.T) {
	h, s := lifetimeFixture(t)
	body := newBlockedBody()
	defer body.Close()
	r := httptest.NewRequest("POST", "/api/v1/sessions/source/handover/brief", nil)
	r.Header.Set("Content-Type", "application/json")
	r.Body = body
	done := make(chan struct{})
	go func() { defer close(done); h.ServeHTTP(httptest.NewRecorder(), r) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("original body not entered")
	}
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		body.Close()
		<-closed
		t.Fatal("service did not retire accepted original HTTP body")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("HTTP callback/request escaped joined Close")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/sessions/source/handover/brief", nil))
	if w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestHTTPMethodFallbackAndPathExtractionNeverReadBody(t *testing.T) {
	h, _ := lifetimeFixture(t)
	for _, tc := range []struct {
		method, path string
		status       int
	}{{"BREW", "/api/v1/sessions/source/handover", 405}, {"POST", "/api/v1/sessions/%ff/handover/brief", 400}} {
		b := newBlockedBody()
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Body = b
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatal(w.Code, w.Body.String())
		}
		select {
		case <-b.entered:
			t.Fatal("fallback/path extraction read body")
		default:
		}
		b.Close()
	}
}
