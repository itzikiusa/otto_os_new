package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/idedap"
	"otto/internal/identity"
	"otto/internal/lsp"
)

func TestLocalDebugWatchExpressionAdmitsOnlyPassiveSyntax(t *testing.T) {
	for _, expression := range []string{"value", "entry.Name", "values[2]", "x + 1", "(*node).Next", "values[1:3]"} {
		if !localDebugReadExpression(expression) {
			t.Errorf("ordinary watch was refused: %q", expression)
		}
	}
	for _, expression := range []string{"call fn()", "fn()", "x = 2", "<-ch", "&x", "x++;", "T{1}", "func(){}"} {
		if localDebugReadExpression(expression) {
			t.Errorf("unsupported expression admitted: %q", expression)
		}
	}
}

func TestLocalDebugWatchRequiresSelectedFrameAndDropsStaleReply(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	host, adapter := net.Pipe()
	defer host.Close()
	defer adapter.Close()
	deadline, _ := ctx.Deadline()
	_ = host.SetDeadline(deadline)
	_ = adapter.SetDeadline(deadline)
	peer := idedap.NewPeer(host, host)
	peerDone := make(chan error, 1)
	go func() { peerDone <- peer.Serve(ctx) }()
	defer func() {
		cancel()
		host.Close()
		select {
		case <-peerDone:
		case <-time.After(time.Second):
			t.Error("DAP peer did not close")
		}
	}()

	frame, nextFrame := int64(51), int64(52)
	stop := idedap.Stop{StopSeq: 1, ActiveFrame: &frame}
	s := &localDebugSession{
		id: "session", owner: "owner", life: ctx, configured: true, peer: peer, stopContext: ctx,
		frameIDs: map[int64]int64{frame: 7, nextFrame: 8}, references: map[int64]bool{},
		snapshot: localDebugSnapshot{ID: "session", State: "paused", Stop: stop},
	}
	c := &localDebugController{life: ctx, active: s}
	owner := auth.Context{EffectiveUser: identity.User{ID: "owner", IsRoot: true}}
	foreign := auth.Context{EffectiveUser: identity.User{ID: "foreign", IsRoot: true}}
	post := func(actor auth.Context, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(context.WithValue(ctx, resolvedFeatureKey{}, actor),
			http.MethodPost, localDebugSessionsPath+"/session/evaluate", strings.NewReader(body))
		rec := httptest.NewRecorder()
		localDebugHTTP{controller: c}.ServeHTTP(rec, req)
		return rec
	}
	const watch = `{"expression":"entry.Name","frame_id":51,"context":"watch"}`
	status(t, post(foreign, watch), http.StatusNotFound)
	status(t, post(owner, `{"expression":"call f()","frame_id":51,"context":"watch"}`), http.StatusBadRequest)
	status(t, post(owner, `{"expression":"x","frame_id":51,"context":"repl"}`), http.StatusBadRequest)
	status(t, post(owner, `{"expression":"x","frame_id":52,"context":"watch"}`), http.StatusConflict)

	seen, release := make(chan struct{}), make(chan struct{})
	adapterDone := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(adapter)
		for request := 0; request < 2; request++ {
			frame, err := lsp.ReadMessage(reader)
			if err != nil {
				adapterDone <- err
				return
			}
			var req struct {
				Seq       int64
				Command   string
				Arguments struct {
					Expression string
					FrameID    int64
					Context    string
				}
			}
			if err := json.Unmarshal(frame, &req); err != nil || req.Command != "evaluate" ||
				req.Arguments.Expression != "entry.Name" || req.Arguments.FrameID != 7 || req.Arguments.Context != "watch" {
				adapterDone <- fmt.Errorf("wrong evaluate request: %+v: %w", req, err)
				return
			}
			if request == 1 {
				close(seen)
				select {
				case <-release:
				case <-ctx.Done():
					adapterDone <- ctx.Err()
					return
				}
			}
			reply, err := json.Marshal(map[string]any{
				"type": "response", "seq": request + 100, "request_seq": req.Seq,
				"command": "evaluate", "success": true,
				"body": map[string]any{"result": "fixture", "type": "string", "variablesReference": request + 10},
			})
			if err == nil {
				err = lsp.WriteMessage(adapter, reply)
			}
			if err != nil {
				adapterDone <- err
				return
			}
		}
		adapterDone <- nil
	}()
	first := post(owner, watch)
	status(t, first, http.StatusOK)
	if got := jsonBody(t, first); got["result"] != "fixture" || got["var_type"] != "string" || got["variables_reference"] != float64(10) {
		t.Fatalf("unexpected local watch: %v", got)
	}
	late := make(chan *httptest.ResponseRecorder, 1)
	go func() { late <- post(owner, watch) }()
	select {
	case <-seen:
	case err := <-adapterDone:
		t.Fatalf("adapter ended before held request: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	s.mu.Lock()
	s.snapshot.ActiveFrame = &nextFrame
	s.mu.Unlock()
	close(release)
	select {
	case result := <-late:
		status(t, result, http.StatusConflict)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := <-adapterDone; err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.references[10] || s.references[11] {
		t.Fatal("stale evaluation registered a variable reference")
	}
}
