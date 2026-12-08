//go:build darwin && cgo && otto_native_csp_probe

// Actual Wails custom-origin CSP/CORS assertion fixture. All HTTP servers and
// windows belong to this process; no daemon, profile or credential is used.
package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void otto_csp_probe_start(void *view);
*/
import "C"

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/hostguard"
	"otto/internal/spa"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var done = make(chan struct{})
var once sync.Once
var failures atomic.Int32
var forbidden atomic.Int32
var observed struct {
	sync.Mutex
	requests []wireRequest
}

type wireRequest struct {
	Path   string `json:"path"`
	Method string `json:"method"`
	Origin string `json:"origin"`
}

func report(name string, ok bool) {
	if ok {
		fmt.Println("PASS", name)
	} else {
		failures.Add(1)
		fmt.Println("FAIL", name)
	}
}

//export ottoCSPProbeComplete
func ottoCSPProbeComplete(raw *C.char) {
	var result struct {
		Origin            string `json:"origin"`
		Fetch             bool   `json:"fetch"`
		Image             bool   `json:"image"`
		Websocket         bool   `json:"websocket"`
		OtherFetchBlocked bool   `json:"otherFetchBlocked"`
		OtherWSBlocked    bool   `json:"otherWSBlocked"`
		Error             string `json:"error"`
	}
	err := json.Unmarshal([]byte(C.GoString(raw)), &result)
	report("native-csp-fixture-completed-script", err == nil && result.Error == "")
	if result.Error != "" {
		fmt.Fprintln(os.Stderr, result.Error)
	}
	report("actual-wails-document-origin", result.Origin == "wails://wails")
	report("native-csp-allows-owned-http-fetch", result.Fetch)
	report("native-csp-allows-owned-http-image", result.Image)
	report("native-csp-allows-owned-websocket", result.Websocket)
	report("native-csp-blocks-unconfigured-http-and-ws", result.OtherFetchBlocked && result.OtherWSBlocked && forbidden.Load() == 0)
	observed.Lock()
	requests := append([]wireRequest{}, observed.requests...)
	observed.Unlock()
	preflight, post, ws := false, false, false
	for _, request := range requests {
		fmt.Printf("WIRE method=%s path=%s origin=%q\n", request.Method, request.Path, request.Origin)
		if request.Path == "/data" && request.Method == http.MethodOptions && request.Origin == "wails://wails" {
			preflight = true
		}
		if request.Path == "/data" && request.Method == http.MethodPost && request.Origin == "wails://wails" {
			post = true
		}
		if request.Path == "/socket" && request.Origin == "wails://wails" {
			ws = true
		}
	}
	report("actual-fetch-preflight-and-post-use-exact-wails-origin", preflight && post)
	report("actual-websocket-handshake-uses-exact-wails-origin", ws)
	once.Do(func() { close(done) })
}
func main() {
	guard := hostguard.New(hostguard.Options{AllowWailsNativeOrigin: true, LookupEnv: func(string) string { return "" }, LocalHostname: func(context.Context) (string, error) { return "", nil }})
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAAC0lEQVR4nGP4DwQACfsD/fteaysAAAAASUVORK5CYII=")
	routes := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/data":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"origin": r.Header.Get("Origin")})
		case "/image.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		case "/socket":
			if !guard.IsAllowedOriginFor(r.Header.Get("Origin"), hostguard.HostOf(r.Host)) {
				http.Error(w, "origin denied", 403)
				return
			}
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", 500)
				return
			}
			connection, buffer, err := hijacker.Hijack()
			if err != nil {
				return
			}
			defer connection.Close()
			_ = connection.SetDeadline(time.Now().Add(5 * time.Second))
			digest := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
			_, _ = fmt.Fprintf(buffer, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(digest[:]))
			_ = buffer.Flush()
			_, _ = connection.Write(append([]byte{0x81, 7}, []byte("fixture")...))
		default:
			http.NotFound(w, r)
		}
	})
	cors := guard.CORS(guard.StaticMiddleware(routes))
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		observed.Lock()
		observed.requests = append(observed.requests, wireRequest{r.URL.Path, r.Method, r.Header.Get("Origin")})
		observed.Unlock()
		cors.ServeHTTP(w, r)
	}))
	defer api.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forbidden.Add(1)
		w.Header().Set("Access-Control-Allow-Origin", "wails://wails")
		_, _ = io.WriteString(w, "unconfigured fixture")
	}))
	defer other.Close()
	configuration, _ := json.Marshal(map[string]string{"api": api.URL, "other": other.URL})
	script := strings.ReplaceAll(client, "CONFIGURATION", string(configuration))
	assets := func(name string) ([]byte, bool) {
		switch name {
		case "index.html":
			return []byte("<!doctype html><html><head><script src='/probe.js'></script></head><body>Isolated native CSP fixture</body></html>"), true
		case "probe.js":
			return []byte(script), true
		}
		return nil, false
	}
	handler, err := spa.NewNative(assets, api.URL)
	if err != nil {
		panic(err)
	}

	// v3 termination callbacks run on AppKit main. A single original owner
	// drains borrowers off-main before requesting the final process quit.
	var app *application.App
	var primary *application.WebviewWindow
	var quitting, quitReady, allowPrimaryClose atomic.Bool
	var shutdownOnce, setupOnce, resultOnce sync.Once
	setupDone := make(chan struct{})
	var releasePrimary func() bool // published before setupDone; never reconstructed
	settleSetup := func() { setupOnce.Do(func() { close(setupDone) }) }
	emitResult := func() {
		resultOnce.Do(func() {
			select {
			case <-done:
			default:
				report("native-csp-fixture-finished", false)
			}
			fmt.Printf("RESULT failures=%d; scope=real-Wails-CSP-CORS; application-parity=UNPROVEN\n", failures.Load())
		})
	}
	requestQuit := func() { go app.Quit() }
	app = application.New(application.Options{
		Name:   "Otto isolated native CSP assertions",
		Assets: application.AssetOptions{Handler: handler},
		Mac:    application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: false},
		ShouldQuit: func() bool {
			if quitReady.Load() {
				return true
			}
			quitting.Store(true)
			shutdownOnce.Do(func() {
				go func() {
					<-setupDone
					if releasePrimary == nil {
						report("native-primary-close-capability-missing", false)
						return
					}
					// The C fixture retains original view pointers until its real completion.
					// An early OS quit fails, but cannot release those still-live borrowers.
					select {
					case <-done:
					default:
						report("native-quit-before-fixture-completed", false)
						select {
						case <-done:
						case <-time.After(35 * time.Second):
							return
						}
					}
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					var drainErr error
					if drainErr != nil {
						fmt.Fprintln(os.Stderr, drainErr)
						return
					} // retain unproved owners
					if releasePrimary != nil {
						allowPrimaryClose.Store(true)
						primary.Close()
						released := false
						until := time.Now().Add(3 * time.Second)
						for !released && time.Now().Before(until) && ctx.Err() == nil {
							application.InvokeSync(func() { released = releasePrimary() })
							if !released {
								time.Sleep(10 * time.Millisecond)
							}
						}
						report("native-primary-original-owner-retired", released)
						if !released {
							return
						}
					}
					api.Close()
					other.Close()
					emitResult() // NSTerminateNow need not return from app.Run.
					quitReady.Store(true)
					app.Quit()
				}()
			})
			return false
		},
		OnShutdown: func() {
			if !quitReady.Load() {
				report("native-shutdown-without-owned-drain", false)
			}
		},
		PostShutdown: func() {
			if failures.Load() != 0 {
				os.Exit(1)
			}
		},
		ErrorHandler: func(nativeErr error) {
			var initialization *application.NativeInitializationError
			report("wails-run", false)
			fmt.Fprintln(os.Stderr, nativeErr)
			if errors.As(nativeErr, &initialization) {
				settleSetup()
			}
			requestQuit()
		},
	})
	primary = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name: "main", Title: "Otto isolated native CSP assertions", URL: "wails://wails/", Width: 480, Height: 300,
		InitialPosition: application.WindowCentered,
		Mac: application.MacWindow{OnNativeReady: func(view application.MacNativeView) error {
			defer settleSetup()
			releasePrimary = view.ReleaseClosedPrimary
			if releasePrimary == nil {
				return errors.New("native probe requires original close capability")
			}
			if quitting.Load() {
				return errors.New("native probe cancelled before attachment")
			}
			C.otto_csp_probe_start(view.WebView)
			return nil
		}},
	})
	primary.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if !allowPrimaryClose.Load() {
			event.Cancel()
			requestQuit()
		}
	})
	go func() {
		select {
		case <-done:
		case <-time.After(35 * time.Second):
			report("native-csp-watchdog", false)
		}

		requestQuit()
	}()
	err = app.Run()
	if err != nil {
		report("wails-run", false)
		fmt.Fprintln(os.Stderr, err)
	}
	settleSetup()
	// A surprising return must never discard retained native borrowers or claim
	// success without the positive original-object retirement above.
	if !quitReady.Load() {
		report("native-run-returned-before-owned-drain", false)
		emitResult()
		select {}
	}
	emitResult()
	if failures.Load() != 0 {
		os.Exit(1)
	}
}

const client = `
window.addEventListener('DOMContentLoaded',async()=>{
 const config=CONFIGURATION;
 const result=window.cspFixture={origin:location.origin,fetch:false,image:false,websocket:false,otherFetchBlocked:false,otherWSBlocked:false,done:false};
 const wsURL=origin=>origin.replace(/^http/,'ws')+'/socket';
 const socket=url=>new Promise((resolve,reject)=>{const ws=new WebSocket(url);const timer=setTimeout(()=>{ws.close();reject(Error('socket timeout'))},7000);ws.onmessage=event=>{clearTimeout(timer);ws.close();resolve(event.data==='fixture')};ws.onerror=()=>{clearTimeout(timer);reject(Error('socket rejected'))};});
 try{
  const response=await fetch(config.api+'/data',{method:'POST',headers:{authorization:'Bearer fixture-only', 'content-type':'application/json'},body:'{}'});
  result.fetch=response.ok&&(await response.json()).origin==='wails://wails';
  result.image=await new Promise(resolve=>{const image=new Image();image.crossOrigin='anonymous';image.onload=()=>resolve(image.naturalWidth===1);image.onerror=()=>resolve(false);image.src=config.api+'/image.png';});
  result.websocket=await socket(wsURL(config.api));
  try{await fetch(config.other+'/blocked');}catch{result.otherFetchBlocked=true;}
  try{await socket(wsURL(config.other));}catch{result.otherWSBlocked=true;}
 }catch(error){result.error=String(error);}
 result.done=true;
});`
