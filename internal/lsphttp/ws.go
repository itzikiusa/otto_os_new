package lsphttp

import (
	"context"
	"encoding/json"
	"fmt"
	ws "github.com/gorilla/websocket"
	"net"
	"net/http"
	"os"
	"otto/internal/lsp"
	"otto/internal/sourceform"
	framews "otto/internal/websocket"
	"unicode/utf8"
)

func wsProblem(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	respond(w, r, status, map[string]string{"code": code, "message": message})
}
func (h *Handler) serveWS(w http.ResponseWriter, r *http.Request, l *lease) {
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET,HEAD")
		w.WriteHeader(405)
		return
	}
	if !framews.CheckUpgrade(w, r) {
		return
	}
	q := map[string]string{}
	for _, pair := range sourceform.Pairs(r.URL.RawQuery) {
		if pair.Key != "lang" && pair.Key != "root" {
			continue
		}
		if _, present := q[pair.Key]; present {
			http.Error(w, "Failed to deserialize query string: duplicate field `"+pair.Key+"`", 400)
			return
		}
		q[pair.Key] = pair.Value
	}
	token, ok := framews.TokenFromSubprotocol(r.Header)
	if !ok {
		wsProblem(w, r, 401, "unauthorized", "missing token")
		return
	}
	a, e := h.o.Authenticate(r.Context(), token)
	if e != nil {
		wsProblem(w, r, 401, "unauthorized", "invalid token")
		return
	}
	if a.IsScoped() || a.MCPOnly || a.ManagedSessionID != nil || a.MCPSessionID != nil {
		wsProblem(w, r, 403, "forbidden", "this credential cannot open a language server")
		return
	}
	lang := q["lang"]
	if lang == "" {
		wsProblem(w, r, 400, "bad_request", "missing ?lang= parameter")
		return
	}
	root := q["root"]
	if root == "" {
		wsProblem(w, r, 400, "bad_request", "missing ?root= parameter")
		return
	}
	info, e := os.Stat(root)
	if e != nil || !info.IsDir() {
		wsProblem(w, r, 400, "bad_request", fmt.Sprintf("root does not exist or is not a directory: %s", root))
		return
	}
	root = canonical(root)
	if e = h.authorizeRoot(r.Context(), a.EffectiveUser, root); e != nil {
		problemRoot(w, r, e)
		return
	}
	resolved, ok := h.o.Registry.Resolve(lang)
	if !ok {
		wsProblem(w, r, 400, "bad_request", fmt.Sprintf("unknown language: '%s'", lang))
		return
	}
	if !resolved.Available {
		wsProblem(w, r, 503, "server_unavailable", fmt.Sprintf("no language server found for '%s' ('%s')", lang, resolved.Command))
		return
	}
	conn, e := framews.UpgradeProtocol(w, r, func(c net.Conn) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.closed || l.ctx.Err() != nil {
			return false
		}
		l.conn = c
		return true
	}, 16*1024*1024, framews.BearerSubprotocol)
	if e != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(64 * 1024 * 1024)
	attached, e := h.o.Pool.Attach(r.Context(), lsp.PoolKey{Owner: a.EffectiveUser.ID, Lang: lang, Root: root}, resolved.Command, resolved.Args)
	if e != nil {
		b, _ := json.Marshal(map[string]string{"type": "error", "code": "spawn_failed", "message": e.Error()})
		_ = conn.WriteMessage(ws.TextMessage, b)
		return
	}
	defer attached.Close()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer cancel()
		for {
			kind, b, e := conn.ReadMessage()
			if e != nil {
				return
			}
			if kind == ws.TextMessage {
				if !utf8.Valid(b) || !attached.Send(ctx, string(b)) {
					return
				}
			}
		}
	}()
	defer func() { cancel(); conn.Close(); <-readerDone }()
	for {
		select {
		case <-ctx.Done():
			return
		case text, ok := <-attached.Messages():
			if !ok {
				return
			}
			if e = conn.WriteMessage(ws.TextMessage, []byte(text)); e != nil {
				return
			}
		}
	}
}
func problemRoot(w http.ResponseWriter, r *http.Request, e error) {
	var forbiddenCode = "forbidden"
	if c, ok := e.(interface{ Status() int }); ok && c.Status() == 403 {
		message := e.Error()
		if len(message) >= 11 && message[:11] == "forbidden: " {
			message = message[11:]
		}
		wsProblem(w, r, 403, forbiddenCode, message)
		return
	}
	wsProblem(w, r, 500, "internal", "workspace lookup failed")
}
