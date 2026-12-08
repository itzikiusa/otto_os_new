package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"

	"otto/internal/identity"
	"otto/internal/plugins/protocol"
)

func proxyClient() *http.Client {
	return &http.Client{Timeout: protocol.ProxyTimeout, Transport: &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: protocol.ProxyConnectTimeout}).DialContext, ForceAttemptHTTP2: false, DisableCompression: true}}
}
func (h *Handler) proxy(w http.ResponseWriter, r *http.Request, slug, rest string, user identity.User) {
	port, ok := h.o.Manager.Port(slug)
	if !ok {
		text(w, r, 502, "plugin not running")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(protocol.RequestBodyLimit)+1))
	if err != nil || len(body) > protocol.RequestBodyLimit {
		text(w, r, 413, "body too large")
		return
	}
	query := ""
	if r.URL.RawQuery != "" {
		query = "?" + r.URL.RawQuery
	}
	target := "http://127.0.0.1:" + strconv.Itoa(port) + "/" + rest + query
	upstream, err := http.NewRequestWithContext(r.Context(), r.Method, target, bytes.NewReader(body))
	if err != nil {
		text(w, r, 502, "plugin proxy: "+err.Error())
		return
	}
	if values := r.Header.Values("Content-Type"); len(values) > 0 && sourceHeaderText(values[0]) {
		upstream.Header.Set("Content-Type", values[0])
	}
	upstream.Header.Set(protocol.UserIDHeader, user.ID)
	upstream.Header.Set(protocol.UserNameHeader, user.DisplayName)
	resp, err := h.client.Do(upstream)
	if err != nil {
		proxyError(w, r, "plugin proxy: ", "plugin did not answer in time", err)
		return
	}
	defer resp.Body.Close()
	if resp.ContentLength > int64(protocol.ResponseBodyLimit) {
		text(w, r, 502, "plugin response exceeds the buffered response limit")
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(protocol.ResponseBodyLimit)+1))
	if err != nil {
		proxyError(w, r, "plugin proxy body: ", "plugin response timed out", err)
		return
	}
	if len(data) > protocol.ResponseBodyLimit {
		text(w, r, 502, "plugin response exceeds the buffered response limit")
		return
	}
	ctype := "application/octet-stream"
	if values := resp.Header.Values("Content-Type"); len(values) > 0 && sourceHeaderText(values[0]) {
		ctype = values[0]
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(resp.StatusCode)
	if r.Method != "HEAD" {
		_, _ = w.Write(data)
	}
}
func proxyError(w http.ResponseWriter, r *http.Request, prefix, timeout string, err error) {
	var network net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &network) && network.Timeout() {
		text(w, r, 504, timeout)
		return
	}
	text(w, r, 502, fmt.Sprint(prefix, err))
}

// sourceHeaderText matches Rust HeaderValue::to_str: visible ASCII and HTAB
// are textual; legal HTTP obs-text is not. Preserve accepted bytes verbatim.
func sourceHeaderText(value string) bool {
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b != '\t' && (b < 32 || b >= 127) {
			return false
		}
	}
	return true
}
