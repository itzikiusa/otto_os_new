package notifications

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/telemetryrequest"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

const HTTPListLimit int64 = 200
const HTTPBulkMax = 500

type HTTPOptions struct {
	Service *Service
	Resolve func(*http.Request) (auth.Context, error)
	Policy  HTTPPolicy
}
type notificationHTTP struct{ o HTTPOptions }

func NewHTTP(o HTTPOptions) (http.Handler, error) {
	if o.Service == nil || o.Service.repo == nil || o.Service.repo.store == nil || o.Service.repo.store.Reader == nil || o.Service.repo.store.Writer == nil || o.Service.events == nil || o.Resolve == nil || nilPolicy(o.Policy) {
		return nil, fmt.Errorf("notifications HTTP requires actual service, authentication resolver and policy")
	}
	return &notificationHTTP{o}, nil
}
func nilPolicy(p HTTPPolicy) bool {
	if p == nil {
		return true
	}
	v := reflect.ValueOf(p)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Func, reflect.Map, reflect.Chan, reflect.Slice:
		return v.IsNil()
	}
	return false
}

type notificationRoute struct {
	template, allow, id, operation string
	allowed                        bool
}

func notificationTemplate(template string) bool {
	switch template {
	case "/api/v1/notifications", "/api/v1/notifications/settings", "/api/v1/notifications/read-all", "/api/v1/notifications/read", "/api/v1/notifications/dismiss", "/api/v1/notifications/{id}/read", "/api/v1/notifications/{id}":
		return true
	}
	return false
}
func notificationRouteFor(path, method string) notificationRoute {
	read := method == "GET" || method == "HEAD"
	switch path {
	case "/api/v1/notifications":
		return notificationRoute{path, "GET,HEAD,DELETE", "", "collection", read || method == "DELETE"}
	case "/api/v1/notifications/settings":
		return notificationRoute{path, "GET,HEAD,PUT", "", "settings", read || method == "PUT"}
	case "/api/v1/notifications/read-all":
		return notificationRoute{path, "POST", "", "read-all", method == "POST"}
	case "/api/v1/notifications/read":
		return notificationRoute{path, "POST", "", "read-many", method == "POST"}
	case "/api/v1/notifications/dismiss":
		return notificationRoute{path, "POST", "", "dismiss-many", method == "POST"}
	}
	tail, ok := strings.CutPrefix(path, "/api/v1/notifications/")
	if !ok || tail == "" {
		return notificationRoute{}
	}
	parts := strings.Split(tail, "/")
	if parts[0] == "" {
		return notificationRoute{}
	}
	if len(parts) == 1 {
		return notificationRoute{"/api/v1/notifications/{id}", "DELETE", parts[0], "dismiss", method == "DELETE"}
	}
	if len(parts) == 2 && parts[1] == "read" {
		return notificationRoute{"/api/v1/notifications/{id}/read", "POST", parts[0], "read", method == "POST"}
	}
	return notificationRoute{}
}

// HandlesHTTP recognizes only source route shapes, independent of the method.
// A captured arbitrary ID does not create GET/unread or other invented aliases.
func HandlesHTTP(escapedPath string) bool {
	return notificationRouteFor(escapedPath, "").template != ""
}

type notificationHead struct{ http.ResponseWriter }

func (w notificationHead) Write(b []byte) (int, error) { return len(b), nil }
func notificationJSON(w http.ResponseWriter, status int, v any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(v); e != nil {
		notificationProblem(w, core.Error{Kind: core.Internal, Detail: "response serialization failed"})
		return
	}
	raw := bytes.TrimSuffix(b.Bytes(), []byte("\n"))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
func notificationProblem(w http.ResponseWriter, e error) {
	status, v := core.AsProblem(e)
	notificationJSON(w, status, v)
}
func (h *notificationHTTP) changed(user string) {
	_, _ = h.o.Service.events.Publish(events.NotificationsChanged{UserID: user})
}
func accessForHTTP(a auth.Context) Access {
	if a.EffectiveUser.IsRoot {
		return Access{}
	}
	id := a.EffectiveUser.ID
	return Access{UserID: &id}
}

var bulkSchema = httpjson.Schema{Name: "BulkIds", Fields: []httpjson.Field{{Name: "ids", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.String}}}}

func (h *notificationHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = notificationHead{w}
	}
	route := notificationRouteFor(r.URL.EscapedPath(), r.Method)
	if route.template == "" {
		w.WriteHeader(404)
		return
	}
	telemetryrequest.SelectedRoute(r, route.template)
	if !route.allowed {
		w.Header().Set("Allow", route.allow)
		w.WriteHeader(405)
		return
	}
	credential, e := h.o.Resolve(r)
	if e != nil {
		notificationProblem(w, e)
		return
	}
	if credential.EffectiveUser.ID == "" {
		notificationProblem(w, core.Error{Kind: core.Unauthorized})
		return
	}
	if e = h.o.Policy.Authorize(r, credential, route.template); e != nil {
		notificationProblem(w, e)
		return
	}
	if route.id != "" {
		id, e := url.PathUnescape(route.id)
		if e != nil || !utf8.ValidString(id) {
			httpjson.Text(w, 400, "Invalid URL: Cannot percent-decode invalid UTF-8")
			return
		}
		route.id = id
	}
	repo := h.o.Service.repo
	scope := accessForHTTP(credential)
	switch route.operation {
	case "collection":
		if r.Method == "DELETE" {
			e = repo.Clear(r.Context(), scope)
		} else {
			var rows []Notice
			rows, e = repo.List(r.Context(), HTTPListLimit, scope)
			if e != nil {
				notificationProblem(w, e)
			} else {
				notificationJSON(w, 200, rows)
			}
			return
		}
	case "settings":
		if r.Method != "PUT" {
			v, e := repo.GetSettings(r.Context())
			if e != nil {
				notificationProblem(w, e)
			} else {
				notificationJSON(w, 200, v)
			}
			return
		}
		fields, ok := httpjson.Decode(w, r, settingsSchema)
		if !ok {
			return
		}
		// Json extraction occurs before the handler's require_root, as source.
		if !auth.RootAuthority(r.Context(), credential.EffectiveUser) {
			notificationProblem(w, auth.RootRefusal(r.Context()))
			return
		}
		settings := NotificationSettings{NativeOnWaiting: true}
		for _, f := range []struct {
			name string
			dst  any
		}{{"expiry_threshold_days", &settings.ExpiryThresholdDays}, {"native_enabled", &settings.NativeEnabled}, {"session_events", &settings.SessionEvents}, {"native_on_waiting", &settings.NativeOnWaiting}} {
			if b, ok := fields[f.name]; ok {
				if e = json.Unmarshal(b, f.dst); e != nil {
					notificationProblem(w, core.Error{Kind: core.Internal, Detail: "validated settings materialization failed"})
					return
				}
			}
		}
		settings, e = repo.PutSettings(r.Context(), settings)
		if e != nil {
			notificationProblem(w, e)
		} else {
			notificationJSON(w, 200, settings)
		}
		return
	case "read-many", "dismiss-many":
		fields, ok := httpjson.Decode(w, r, bulkSchema)
		if !ok {
			return
		}
		var ids []string
		if e = json.Unmarshal(fields["ids"], &ids); e != nil {
			notificationProblem(w, core.Error{Kind: core.Internal, Detail: "validated ids materialization failed"})
			return
		}
		if len(ids) > HTTPBulkMax {
			notificationProblem(w, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("at most %d ids per call", HTTPBulkMax)})
			return
		}
		var n uint64
		if route.operation == "read-many" {
			n, e = repo.MarkManyRead(r.Context(), ids, scope)
		} else {
			n, e = repo.DismissMany(r.Context(), ids, scope)
		}
		if e != nil {
			notificationProblem(w, e)
			return
		}
		if n > 0 {
			h.changed(credential.EffectiveUser.ID)
		}
		notificationJSON(w, 200, struct {
			Changed uint64 `json:"changed"`
		}{n})
		return
	case "read-all":
		e = repo.MarkAllRead(r.Context(), scope)
	case "read":
		e = repo.MarkRead(r.Context(), route.id, scope)
	case "dismiss":
		e = repo.Dismiss(r.Context(), route.id, scope)
	}
	if e != nil {
		notificationProblem(w, e)
		return
	}
	h.changed(credential.EffectiveUser.ID)
	w.WriteHeader(204)
}
