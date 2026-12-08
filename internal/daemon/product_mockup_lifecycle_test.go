package daemon

import (
	"context"
	"errors"
	"net/http/httptest"
	"otto/internal/canvas"
	"sync"
	"testing"
	"time"
)

func TestProductMockupBindingPreservesDiscoveryAndHTTPPhaseJoin(t *testing.T) {
	f, o := privateProductHost(t)
	o.DataDir = t.TempDir()
	o.Canvas = canvas.NewRepo(f.store)
	r, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	if r.mockupAssist == nil || !r.mockupAssist.UsesLauncher(r.launcher) || !r.mockupAssist.UsesService(r.service) || r.discoveryChat == nil {
		t.Fatal("replaced or omitted actual Product borrowers")
	}
	defer r.Close(context.Background())
	body := &productHeldBody{entered: make(chan struct{}), closing: make(chan struct{}), released: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(body.released) }) }
	defer release()
	request := httptest.NewRequest("POST", "/api/v1/product/stories/held-mockup/mockups/assist", nil)
	request.Body = body
	request.Header.Set("Authorization", "Bearer "+f.token)
	request.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() { defer close(done); r.ServeHTTP(httptest.NewRecorder(), request) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("real bound route did not enter body extractor")
	}
	cap, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if e = r.CloseHTTP(cap); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("HTTP phase must retain unjoined body callback", e)
	}
	select {
	case <-body.closing:
	case <-time.After(time.Second):
		t.Fatal("original body was not interrupted")
	}
	select {
	case <-done:
		t.Fatal("HTTP owner released before original callback joined")
	default:
	}
	release()
	if e = r.CloseHTTP(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("HTTP owner did not join")
	}
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
	if e = r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
}
