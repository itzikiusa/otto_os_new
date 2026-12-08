//go:build darwin && cgo && otto_desktop_probe && otto_desktop_roles_probe && otto_desktop_bar_probe && otto_desktop_snips_probe && otto_desktop_browser_probe

package app

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks -DOTTO_DESKTOP_BROWSER_PROBE
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void otto_desktop_browser_begin(void *window,void *view);
void otto_desktop_browser_observe(const char *name,void *window,void *view);
int otto_desktop_browser_after_run(void);
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/browser"
	"otto/internal/desktop/nativebridge"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type browserObservationService struct{ bridge.BrowserService }

var browserObservation = struct {
	sync.Mutex
	backend       *browser.Backend
	server        *httptest.Server
	callers       map[string]bridge.Caller
	workspaceRoot string
}{callers: map[string]bridge.Caller{}}

func observeNativeBrowserService(backend *browser.Backend, service bridge.BrowserService) bridge.BrowserService {
	browserObservation.Lock()
	defer browserObservation.Unlock()
	browserObservation.backend = backend
	if browserObservation.server == nil {
		browserObservation.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
			fmt.Fprintf(w, "<!doctype html><title>Owned actual native app page</title><body><h1>Native browser source page</h1><p id=owned>%s</p><a id=next href=/second>Navigate second</a><button id=popup onclick=\"window.open('/popup','_blank')\">Popup</button><script>window.ownedAppBrowser=true;window.ownedAppPath=location.pathname;window.ownedAppDocument=crypto.randomUUID();</script>", r.URL.EscapedPath())
		}))
	}
	return &browserObservationService{BrowserService: service}
}
func (s *browserObservationService) BrowserOpen(ctx context.Context, caller bridge.Caller, args bridge.BrowserOpenArgs) error {
	// A real native bridge dispatch is the only producer of this caller. Do not
	// manufacture one from UI context/labels or intercept the provider's result.
	browserObservation.Lock()
	browserObservation.callers[caller.Label()] = caller
	browserObservation.Unlock()
	return s.BrowserService.BrowserOpen(ctx, caller, args)
}

//export ottoDesktopBrowserURL
func ottoDesktopBrowserURL() *C.char {
	browserObservation.Lock()
	defer browserObservation.Unlock()
	if browserObservation.server == nil {
		return C.CString("")
	}
	return C.CString(browserObservation.server.URL)
}

//export ottoDesktopBrowserWorkspaceRoot
func ottoDesktopBrowserWorkspaceRoot() *C.char {
	browserObservation.Lock()
	defer browserObservation.Unlock()
	if browserObservation.workspaceRoot == "" {
		profile := ""
		for i, arg := range os.Args[1:] {
			if strings.HasPrefix(arg, "--data-dir=") {
				profile = strings.TrimPrefix(arg, "--data-dir=")
			}
			if strings.HasPrefix(arg, "-data-dir=") {
				profile = strings.TrimPrefix(arg, "-data-dir=")
			}
			if (arg == "--data-dir" || arg == "-data-dir") && i+2 < len(os.Args) {
				profile = os.Args[i+2]
			}
		}
		if !filepath.IsAbs(profile) {
			return C.CString("")
		}
		root, err := os.MkdirTemp(profile, "browser-app-workspace-")
		if err != nil {
			fmt.Fprintln(os.Stderr, "owned browser workspace:", err)
			return C.CString("")
		}
		browserObservation.workspaceRoot = root
	}
	return C.CString(browserObservation.workspaceRoot)
}

//export ottoDesktopBrowserObserve
func ottoDesktopBrowserObserve(label, id, name *C.char) C.int {
	browserObservation.Lock()
	backend := browserObservation.backend
	caller := browserObservation.callers[C.GoString(label)]
	browserObservation.Unlock()
	if backend == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := backend.WithNativeTab(ctx, caller, C.GoString(id), func(view nativebridge.NativeView) error {
		C.otto_desktop_browser_observe(name, view.Window, view.WebView)
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "actual app browser observation:", err)
		return 0
	}
	return 1
}
func observeNativeBrowserAfterRun() {
	completed := C.otto_desktop_browser_after_run() != 0
	browserObservation.Lock()
	backend := browserObservation.backend
	server := browserObservation.server
	browserObservation.server = nil
	caller := browserObservation.callers["main"]
	browserObservation.Unlock()
	if server != nil {
		server.Close()
	}
	if !completed {
		return
	}
	called := false
	var err error
	if backend != nil {
		err = backend.WithNativeTab(context.Background(), caller, "unused", func(nativebridge.NativeView) error { called = true; return nil })
	}
	if backend != nil && errors.Is(err, bridge.ErrUnavailable) && !called {
		fmt.Println("PASS actual-app-owned-shutdown-revokes-browser-borrowed-lease")
	} else {
		fmt.Println("FAIL actual-app-owned-shutdown-revokes-browser-borrowed-lease")
		observationFailures.Add(1)
	}
}
