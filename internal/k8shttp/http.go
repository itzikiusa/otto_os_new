package k8shttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"strconv"
)

type Options struct {
	Resolve func(*http.Request) (auth.Context, error)
	Policy  Policy
}
type handler struct{ o Options }

func validOptions(o Options) error {
	if o.Resolve == nil || o.Policy == nil {
		return errors.New("Kubernetes HTTP requires authentication and source request policy")
	}
	return nil
}
func (h *handler) admit(w http.ResponseWriter, r *http.Request, pattern string) (auth.Context, bool) {
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return a, false
	}
	if a.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return a, false
	}
	if a.MCPOnly {
		problem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
		return a, false
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		problem(w, r, forbidden(detail))
		return a, false
	}
	if e = h.o.Policy.Authorize(r, a, pattern); e != nil {
		problem(w, r, e)
		return a, false
	}
	return a, true
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	write(w, r, status, p)
}
func write(w http.ResponseWriter, r *http.Request, status int, value any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(value); e != nil {
		http.Error(w, "internal: response serialization failed", 500)
		return
	}
	raw := bytes.TrimSuffix(b.Bytes(), []byte("\n"))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}

type headResponse struct{ http.ResponseWriter }

func (w headResponse) Write(raw []byte) (int, error) { return len(raw), nil }
