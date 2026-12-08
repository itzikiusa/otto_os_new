package daemon

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"strings"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/idedap"
)

const localDebugWatchBudget = 5 * time.Second

func (h localDebugHTTP) evaluate(w http.ResponseWriter, r *http.Request, actor auth.Context, id string) {
	var input struct {
		Expression string `json:"expression"`
		FrameID    *int64 `json:"frame_id"`
		Context    string `json:"context"`
	}
	if err := readLocalDebugBody(w, r, &input); err != nil {
		WriteProblem(w, err)
		return
	}
	session, err := h.controller.find(r.Context(), actor, id)
	if err != nil {
		WriteProblem(w, err)
		return
	}
	input.Expression = strings.TrimSpace(input.Expression)
	if (input.Context != "watch" && input.Context != "hover") || !localDebugReadExpression(input.Expression) {
		WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "local Delve supports read-only watch and hover expressions"})
		return
	}
	value, err := session.evaluate(r.Context(), input.Expression, input.FrameID, input.Context)
	if err != nil {
		WriteProblem(w, err)
		return
	}
	writeJSON(w, r, http.StatusOK, value)
}

// Refuse operations that can invoke debuggee code or consume input. The
// parser also rejects Delve commands and statements before an adapter call.
func localDebugReadExpression(expression string) bool {
	if expression == "" || len(expression) > 512 {
		return false
	}
	parsed, err := parser.ParseExpr(expression)
	if err != nil {
		return false
	}
	safe := true
	ast.Inspect(parsed, func(node ast.Node) bool {
		switch expr := node.(type) {
		case nil, *ast.Ident, *ast.BasicLit, *ast.ParenExpr, *ast.SelectorExpr, *ast.IndexExpr, *ast.SliceExpr, *ast.StarExpr, *ast.BinaryExpr:
		case *ast.UnaryExpr:
			safe = safe && expr.Op != token.ARROW && expr.Op != token.AND
		default:
			safe = false
		}
		return safe
	})
	return safe
}

func (s *localDebugSession) evaluate(wait context.Context, expression string, frame *int64, kind string) (idedap.Evaluation, error) {
	var empty idedap.Evaluation
	if err := wait.Err(); err != nil {
		return empty, err
	}
	expired := core.Error{Kind: core.Conflict, Detail: "local Debug watch requires the current paused frame"}
	s.mu.Lock()
	stop, stopCtx := s.snapshot.Stop, s.stopContext
	if !s.currentPausedGeneration(stop.StopSeq) || s.resumeContext != nil || s.frameSelectionInFlight != nil ||
		stop.ActiveFrame == nil || s.watchReads >= 4 || (frame != nil && *frame != *stop.ActiveFrame) {
		s.mu.Unlock()
		return empty, expired
	}
	selected := *stop.ActiveFrame
	raw, allowed := s.frameIDs[selected]
	if !allowed {
		s.mu.Unlock()
		return empty, expired
	}

	ctx, cancel := context.WithTimeout(stopCtx, localDebugWatchBudget)
	defer cancel()
	stopWaiter := context.AfterFunc(wait, cancel)
	s.watchReads++
	reading := true
	// As with frame selection, stop the owner if Send remains stuck inside
	// an adapter pipe write beyond its budget.
	fence := time.AfterFunc(localDebugWatchBudget+time.Second, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if reading && !s.exited {
			s.requestStopLocked(core.Error{Kind: core.Upstream, Detail: "DAP transport stalled during watch evaluation"})
		}
	})
	type result struct {
		value idedap.Evaluation
		err   error
	}
	done := make(chan result, 1)
	s.tasks.Go(func() {
		defer stopWaiter()
		defer fence.Stop()
		value, err := s.peer.Evaluate(ctx, expression, raw, kind)
		s.mu.Lock()
		defer s.mu.Unlock()
		reading = false
		s.watchReads--
		if waitErr := wait.Err(); waitErr != nil {
			err = waitErr
		} else if ctx.Err() != nil || s.stopContext != stopCtx || !s.currentPausedGeneration(stop.StopSeq) ||
			s.resumeContext != nil || s.frameSelectionInFlight != nil || s.snapshot.ActiveFrame == nil || *s.snapshot.ActiveFrame != selected {
			err = expired
		}
		if err == nil && value.VariablesReference > 0 {
			s.references[value.VariablesReference] = true
		}
		done <- result{value, err}
	})
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		if err := wait.Err(); err != nil {
			return empty, err
		}
		return empty, expired
	case got := <-done:
		return got.value, got.err
	}
}
