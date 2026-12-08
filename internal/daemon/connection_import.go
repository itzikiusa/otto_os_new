package daemon

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"sync"
	"time"

	"otto/internal/connectionshttp"
	"otto/internal/core"
	"otto/internal/state"
)

// connectionImportRuntime borrows the SAME saved-profile handler used by CRUD,
// credential export and session operations. It owns HTTP admission only.
type connectionImportRuntime struct {
	profiles  connectionshttp.ProfileExporter
	importer  connectionshttp.ImportProvider
	handler   http.Handler
	ctx       context.Context
	cancel    context.CancelFunc
	admission sync.Mutex
	closed    bool
	requests  sync.WaitGroup
	once      sync.Once
}

func composeConnectionImport(parent context.Context, store *state.Store, profiles connectionshttp.ProfileExporter, home string) (*connectionImportRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || profiles == nil || home == "" {
		return nil, errors.New("connection import requires actual lifetime/state/original profile handler and captured HOME")
	}
	value := reflect.ValueOf(profiles)
	if value.Kind() == reflect.Pointer && value.IsNil() {
		return nil, errors.New("connection import requires original profile handler")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	importer, ok := profiles.(connectionshttp.ImportProvider)
	if !ok || importer.ImportState() != store {
		return nil, errors.New("connection import must borrow original handler on the same Store")
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	handler, e := importer.ImportHTTP(home)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	return &connectionImportRuntime{profiles: profiles, importer: importer, handler: handler, ctx: ctx, cancel: cancel}, nil
}
func (r *connectionImportRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.admission.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.admission.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: connection import service shutting down"})
		return
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	originalBody := request.Body
	originalWriter := w
	ctx, cancel := context.WithCancel(request.Context())
	lifetimeDone := make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(lifetimeDone); cancel() })
	interrupted := make(chan struct{})
	stopBody := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		_ = http.NewResponseController(originalWriter).SetReadDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopLifetime() {
			<-lifetimeDone
		}
		if !stopBody() {
			<-interrupted
		}
		cancel()
	}()
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}
func (r *connectionImportRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() { r.admission.Lock(); r.closed = true; r.cancel(); r.admission.Unlock(); r.requests.Wait() })
	return nil
}
func dispatchConnectionImport(next http.Handler, runtime *connectionImportRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if connectionshttp.HandlesImportHTTP(r.URL.EscapedPath()) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
