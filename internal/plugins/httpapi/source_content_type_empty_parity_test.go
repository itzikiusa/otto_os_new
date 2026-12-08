package httpapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"otto/internal/identity"
)

// Header.Get returns "" for BOTH absent and present-empty. Rust Option<HeaderValue>
// distinguishes them, and to_str accepts the zero-byte value without a fallback.
func TestPluginProxySourceRequestContentTypeEmptyVersusAbsent(t *testing.T) {
	for _, present := range []bool{false, true} {
		name := "absent"
		if present {
			name = "present-empty"
		}
		t.Run(name, func(t *testing.T) {
			type observed struct {
				present bool
				values  []string
			}
			received := make(chan observed, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				values, exists := r.Header["Content-Type"]
				received <- observed{exists, append([]string(nil), values...)}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, "{\"real\":true}")
			}))
			defer upstream.Close()
			client := proxyClient()
			defer client.CloseIdleConnections()
			h := sourceForwardFixture(t, upstream, client)
			request := httptest.NewRequest(http.MethodPost, "/", nil)
			if present {
				request.Header["Content-Type"] = []string{""}
			}
			reply := httptest.NewRecorder()
			h.proxy(reply, request, "fixture", "real-plugin-path", identity.User{})
			if reply.Code != http.StatusCreated || reply.Body.String() != "{\"real\":true}" {
				t.Fatalf("proxy changed status/body: %d %q", reply.Code, reply.Body.String())
			}
			got := <-received
			if got.present != present {
				t.Fatalf("plugin Content-Type presence=%v want=%v (values=%q)", got.present, present, got.values)
			}
			if present && !reflect.DeepEqual(got.values, []string{""}) {
				t.Fatalf("plugin empty header values=%q", got.values)
			}
		})
	}
}

func TestPluginProxySourceResponseContentTypeEmptyVersusAbsent(t *testing.T) {
	for _, present := range []bool{false, true} {
		name := "absent-fallback"
		if present {
			name = "present-empty-preserved"
		}
		t.Run(name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// nil explicitly suppresses net/http automatic body-type detection while
				// writing no header on the wire. A single empty value writes an empty field.
				w.Header()["Content-Type"] = nil
				if present {
					w.Header()["Content-Type"] = []string{""}
				}
				w.WriteHeader(http.StatusAccepted)
				_, _ = io.WriteString(w, "real-plugin-result")
			}))
			defer upstream.Close()
			client := proxyClient()
			defer client.CloseIdleConnections()
			h := sourceForwardFixture(t, upstream, client)
			outer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				h.proxy(w, r, "fixture", "real-plugin-path", identity.User{})
			}))
			defer outer.Close()
			response, err := outer.Client().Get(outer.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != http.StatusAccepted || string(body) != "real-plugin-result" {
				t.Fatalf("proxy changed status/body: %d %q", response.StatusCode, body)
			}
			values, exists := response.Header["Content-Type"]
			want := []string{"application/octet-stream"}
			if present {
				want = []string{""}
			}
			if !exists || !reflect.DeepEqual(values, want) {
				t.Fatalf("caller header presence=%v values=%q want=%q", exists, values, want)
			}
		})
	}
}
