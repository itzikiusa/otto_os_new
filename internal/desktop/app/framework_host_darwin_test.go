//go:build darwin && cgo

package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/wailsruntime"
)

func TestNativeFrameworkConfigurationUsesSameConcreteOwnerAndOuterHTTPFence(t *testing.T) {
	transport := wailsruntime.New()
	innerCalls := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(201) })
	original := application.Options{Name: "actual host", Assets: application.AssetOptions{Handler: handler, Middleware: func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { innerCalls++; next.ServeHTTP(w, r) })
	}}}
	opts, services, err := configureNativeFramework(original, bridge.Services{}, transport)
	if err != nil {
		t.Fatal(err)
	}
	if opts.Name != original.Name || opts.Transport != transport || services.FrameworkRuntime != transport || opts.Assets.Handler == nil || opts.Assets.Middleware == nil {
		t.Fatal("host must share one concrete runtime between framework, native service and asset boundary")
	}
	wrapped := opts.Assets.Middleware(opts.Assets.Handler)
	for _, path := range []string{"/wails/runtime", "/wails/stream/1", "/wails/eventpayload/1"} {
		res := httptest.NewRecorder()
		wrapped.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		if res.Code != http.StatusForbidden || innerCalls != 0 {
			t.Fatalf("raw framework endpoint %s admitted status=%d inner=%d", path, res.Code, innerCalls)
		}
	}
	res := httptest.NewRecorder()
	wrapped.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/app.js", nil))
	if res.Code != 201 || innerCalls != 1 {
		t.Fatal("ordinary assets must retain the actual existing handler and middleware")
	}
}

func TestNativeFrameworkConfigurationRequiresSingleRealOwnerAndActualAssets(t *testing.T) {
	owner := wailsruntime.New()
	assets := application.AssetOptions{Handler: http.NotFoundHandler()}
	for _, test := range []struct {
		name      string
		opts      application.Options
		services  bridge.Services
		transport *wailsruntime.Transport
	}{
		{name: "nil transport", opts: application.Options{Assets: assets}},
		{name: "missing actual assets", transport: owner},
		{name: "different framework owner", opts: application.Options{Assets: assets, Transport: wailsruntime.New()}, transport: owner},
		{name: "different native service owner", opts: application.Options{Assets: assets}, services: bridge.Services{FrameworkRuntime: wailsruntime.New()}, transport: owner},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, _, err := configureNativeFramework(test.opts, test.services, test.transport); err == nil {
				t.Fatal("ambiguous/unavailable production runtime owner admitted")
			}
		})
	}
}

func TestNativeFrameworkPrimaryAttachesBeforeBindingAndFailsClosed(t *testing.T) {
	attachFailure := errors.New("attach failed")
	bindFailure := errors.New("bind failed")
	for _, test := range []struct {
		name                          string
		attachErr, bindErr, errorWant error
		want                          []string
	}{
		{name: "success", want: []string{"native-attach", "runtime-bind"}},
		{name: "attach rejected", attachErr: attachFailure, errorWant: attachFailure, want: []string{"native-attach"}},
		{name: "runtime rejected", bindErr: bindFailure, errorWant: bindFailure, want: []string{"native-attach", "runtime-bind"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var got []string
			err := attachNativeFrameworkPrimary(func() error { got = append(got, "native-attach"); return test.attachErr }, func() error { got = append(got, "runtime-bind"); return test.bindErr })
			if !errors.Is(err, test.errorWant) || !reflect.DeepEqual(got, test.want) {
				t.Fatalf("got %v/%v want %v/%v", got, err, test.want, test.errorWant)
			}
		})
	}
	for _, test := range []struct{ attach, bind func() error }{{nil, func() error { return nil }}, {func() error { return nil }, nil}} {
		if err := attachNativeFrameworkPrimary(test.attach, test.bind); err == nil {
			t.Fatal("missing real pre-navigation callback admitted")
		}
	}
}

func TestNativeFrameworkDrainJoinsBeforeAnyNativeRetirement(t *testing.T) {
	entered, returned, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	nativeClosed := make(chan struct{})
	go func() {
		done <- drainNativeFramework(context.Background(), func(context.Context) error { close(entered); <-returned; return nil }, func() error { close(nativeClosed); return nil })
	}()
	<-entered
	select {
	case <-done:
		t.Fatal("retirement completed before runtime body returned")
	default:
	}
	select {
	case <-nativeClosed:
		t.Fatal("native owner retired while runtime body still running")
	default:
	}
	close(returned)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case <-nativeClosed:
	default:
		t.Fatal("actual native retirement missing after positive runtime drain")
	}
}

func TestNativeFrameworkDrainFailureRetainsNativeOwnerAndOriginalError(t *testing.T) {
	failure := errors.New("accepted runtime body still owns native objects")
	retired := false
	err := drainNativeFramework(context.Background(), func(context.Context) error { return failure }, func() error { retired = true; return nil })
	if !errors.Is(err, failure) || retired {
		t.Fatalf("runtime failure must retain native owner: retired=%v err=%v", retired, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := drainNativeFramework(ctx, func(context.Context) error { return nil }, func() error { retired = true; return nil }); !errors.Is(err, context.Canceled) || retired {
		t.Fatal("canceled pre-entry cleanup retired native objects")
	}
}

func TestNativeFrameworkDrainPreservesNativeFailureAfterRuntimeJoin(t *testing.T) {
	failure := errors.New("native close refused")
	var got []string
	err := drainNativeFramework(context.Background(), func(context.Context) error { got = append(got, "runtime-joined"); return nil }, func() error { got = append(got, "native-retire"); return failure })
	if !errors.Is(err, failure) || !reflect.DeepEqual(got, []string{"runtime-joined", "native-retire"}) {
		t.Fatalf("lost native failure/order: %v %v", got, err)
	}
}
