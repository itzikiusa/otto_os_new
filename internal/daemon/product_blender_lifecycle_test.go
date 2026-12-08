package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"otto/internal/identity"
	"sync"
	"testing"
	"time"
)

type blenderHeldWriter struct {
	header            http.Header
	entered, released chan struct{}
	once              sync.Once
}

func (w *blenderHeldWriter) Header() http.Header { return w.header }
func (w *blenderHeldWriter) WriteHeader(int)     {}
func (w *blenderHeldWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	<-w.released
	return len(p), nil
}

func TestIntegratedProductBlenderHTTPJoinPrecedesNativeOwnerClose(t *testing.T) {
	f, token, draft, attachment, _ := blenderMountedFixture(t)
	owner := f.app.product
	if owner.blender == nil || !owner.blender.UsesRepository(owner.repo) || owner.mockupAssist == nil || owner.discoveryChat == nil || owner.swarmDiscovery == nil {
		t.Fatal("actual shared Product borrowers were replaced or omitted")
	}
	body := &productHeldBody{entered: make(chan struct{}), closing: make(chan struct{}), released: make(chan struct{})}
	writer := &blenderHeldWriter{header: make(http.Header), entered: make(chan struct{}), released: make(chan struct{})}
	var bodyOnce, writerOnce sync.Once
	releaseBody := func() { bodyOnce.Do(func() { close(body.released) }) }
	releaseWriter := func() { writerOnce.Do(func() { close(writer.released) }) }
	defer releaseBody()
	defer releaseWriter()
	request := httptest.NewRequest("GET", "/api/v1/product/stories/"+draft.Story.ID+"/design/"+attachment.ID+"/blender-script", nil)
	request.Body = body
	request.Header.Set("Authorization", "Bearer "+token)
	done := make(chan struct{})
	go func() { defer close(done); owner.ServeHTTP(writer, request) }()
	select {
	case <-writer.entered:
	case <-time.After(time.Second):
		t.Fatal("actual Blender script callback was not admitted")
	}
	bounded, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := owner.Close(bounded); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("unjoined HTTP callback did not retain Product owners", err)
	}
	select {
	case <-body.closing:
	case <-time.After(time.Second):
		t.Fatal("original body callback was not interrupted")
	}
	_, err := owner.blender.Job(context.Background(), identity.User{ID: draft.Story.CreatedBy, IsRoot: true}, "missing-before-HTTP-join")
	var problem core.Error
	if !errors.As(err, &problem) || problem.Kind != core.NotFound {
		t.Fatal("native owner closed before HTTP join", err)
	}
	releaseWriter()
	select {
	case <-done:
		t.Fatal("Product released original body-close callback before join")
	default:
	}
	releaseBody()
	if err = owner.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Product callback did not join")
	}
	_, err = owner.blender.Job(context.Background(), identity.User{ID: draft.Story.CreatedBy, IsRoot: true}, "missing-after-close")
	if !errors.As(err, &problem) || problem.Kind != core.Conflict {
		t.Fatal("native owner remained admitted after full Close", err)
	}
	if err = f.store.Reader.Ping(); err != nil {
		t.Fatal("borrowed Store closed", err)
	}
}
