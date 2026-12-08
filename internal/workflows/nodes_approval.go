package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/orderedjson"
	"time"
)

type approvalWake struct {
	node string
	wake chan struct{}
}

const approvalSafetyRecheck = 30 * time.Second

func (s *Service) startDecisionWatcher() {
	sub := s.o.Events.Subscribe()
	s.workers.Go(func() {
		defer sub.Close()
		for {
			event, e := sub.Recv(s.ctx)
			if e != nil {
				if s.ctx.Err() != nil || errors.Is(e, events.ErrClosed) {
					return
				}
				var lag *events.LaggedError
				if errors.As(e, &lag) {
					s.mu.Lock()
					for _, w := range s.approvalWaiters {
						select {
						case w.wake <- struct{}{}:
						default:
						}
					}
					s.mu.Unlock()
				}
				continue
			}
			v, ok := event.(events.WorkflowRunUpdated)
			if !ok {
				if p, yes := event.(*events.WorkflowRunUpdated); yes {
					v = *p
					ok = true
				}
			}
			if !ok || v.NodeID == nil || v.WaitingApproval {
				continue
			}
			s.mu.Lock()
			w, exists := s.approvalWaiters[v.RunID]
			if exists && w.node == *v.NodeID {
				select {
				case w.wake <- struct{}{}:
				default:
				}
			}
			s.mu.Unlock()
		}
	})
}
func (s *Store) openApproval(ctx context.Context, id, node string) (rev int64, e error) {
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `UPDATE workflow_runs SET waiting_approval=1,approval_node_id=?,approved_by=NULL,approval_note=NULL,approved_at=NULL,rev=rev+1 WHERE id=? AND status='running' RETURNING rev`, node, id).Scan(&rev)
	})
	if errors.Is(e, sql.ErrNoRows) {
		return 0, conflict("human_approval: run is no longer running")
	}
	return rev, dbError("human_approval mark", e)
}
func (s *Service) executeApproval(ctx context.Context, id string, node Node, input json.RawMessage) (out json.RawMessage, logs []string, err error) {
	if attempt, _ := ctx.Value(skipStepKey{}).(*skipStep); attempt != nil {
		s.mu.Lock()
		cause := context.Cause(ctx)
		if cause == nil {
			attempt.inApproval = true
		}
		s.mu.Unlock()
		if cause != nil {
			return nil, nil, cause
		}
		defer func() {
			s.mu.Lock()
			attempt.inApproval = false
			s.mu.Unlock()
		}()
	}
	var preview json.RawMessage
	if obj := objectValue(input); obj != nil {
		if value, present := obj.Get("publication_preview"); present {
			if s.o.Product == nil {
				return nil, nil, invalid("workflow Product publication preview host unavailable")
			}
			preview = encodeRaw(value)
			if e := s.exposePublicationPreview(ctx, id, node, preview); e != nil {
				return nil, nil, e
			}
		}
	}

	run, e := s.o.Store.GetRun(ctx, id)
	if e != nil {
		return nil, nil, e
	}
	prompt := "Please review and approve to continue"
	p := bindingFields(node.Params)
	if v, ok := stringSpec(p, "prompt"); ok {
		prompt = v
	}
	wake := make(chan struct{}, 1)
	s.mu.Lock()
	s.approvalWaiters[id] = approvalWake{node.ID, wake}
	activeBudget := s.budgets[id]
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.approvalWaiters, id); s.mu.Unlock() }()
	rev, e := s.o.Store.openApproval(ctx, id, node.ID)
	if e != nil {
		return nil, nil, e
	}
	_, _ = s.o.Events.Publish(events.WorkflowRunUpdated{WorkspaceID: run.WorkspaceID, RunID: id, Status: "running", NodeID: &node.ID, Rev: rev, WaitingApproval: true})
	timeout := max(uint64(60), unsignedParam(node.Params, "timeout_s", 86400))
	started := s.o.Clock.Now()
	released := s.releasePermit(id)
	resumeBudget := func() {}
	if activeBudget != nil {
		resumeBudget = activeBudget.pause()
	}
	defer func() {
		reacquireErr := s.reacquirePermit(ctx, id, released)
		resumeBudget()
		if err == nil && reacquireErr != nil {
			err = reacquireErr
		}
	}()
	for {
		elapsed := s.o.Clock.Now().Sub(started)
		if elapsed < 0 {
			elapsed = 0
		}
		seconds := uint64(elapsed / time.Second)
		remaining := timeout - seconds
		expired := seconds >= timeout
		if expired {
			remaining = 0
		}
		wait := approvalSafetyRecheck
		if remaining <= 30 {
			wait = time.Duration(remaining)*time.Second - elapsed%time.Second
			if wait < 0 {
				wait = 0
			}
		}
		timer := s.o.Clock.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, nil, ctx.Err()
		case <-wake:
			timer.Stop()
		case <-timer.C():
		}
		elapsed = s.o.Clock.Now().Sub(started)
		if elapsed >= 0 && uint64(elapsed/time.Second) >= timeout {
			_ = s.o.Store.db.WithWrite(ctx, func(tx *sql.Tx) error {
				_, e := tx.ExecContext(ctx, "UPDATE workflow_runs SET waiting_approval=0 WHERE id=?", id)
				return e
			})
			return nil, nil, core.Error{Kind: core.Upstream, Detail: "human_approval: timed out waiting for operator decision"}
		}
		var status string
		var waiting bool
		var by, note *string
		e := s.o.Store.db.Reader.QueryRowContext(ctx, "SELECT status,waiting_approval,approved_by,approval_note FROM workflow_runs WHERE id=?", id).Scan(&status, &waiting, &by, &note)
		if errors.Is(e, sql.ErrNoRows) {
			return nil, nil, core.Error{Kind: core.Internal, Detail: "human_approval: run row disappeared"}
		}
		if e != nil {
			return nil, nil, core.Error{Kind: core.Internal, Detail: "human_approval poll: " + e.Error()}
		}
		if status == "canceled" {
			return nil, nil, context.Canceled
		}
		if waiting {
			continue
		}
		if by == nil {
			message := "no note"
			if note != nil {
				message = *note
			}
			return nil, nil, core.Error{Kind: core.Upstream, Detail: "human_approval: rejected — " + message}
		}
		out := struct {
			Approved   bool    `json:"approved"`
			ApprovedBy string  `json:"approved_by"`
			Note       *string `json:"note"`
			Prompt     string  `json:"prompt"`
		}{true, *by, note, prompt}
		raw := encodeRaw(out)
		if preview != nil {
			full := objectValue(raw)
			value, _ := orderedjson.Decode(preview)
			full.Set("publication_preview", value)
			full.Set("approval_node_id", node.ID)
			full.Set("approval_run_id", id)
			raw = encodeRaw(full)
		}
		return raw, []string{fmt.Sprintf("human_approval: approved by %s", *by)}, nil
	}
}

func (s *Service) exposePublicationPreview(ctx context.Context, id string, node Node, preview json.RawMessage) error {
	if _, e := ParseWorkflowPublicationPreview(preview); e != nil {
		return e
	}
	run, e := s.o.Store.GetRun(ctx, id)
	if e != nil {
		return e
	}
	found := false
	for i := range run.Nodes {
		if run.Nodes[i].NodeID == node.ID {
			run.Nodes[i].Output = encodeRaw(map[string]any{"publication_preview": preview})
			found = true
			break
		}
	}
	if !found {
		return publicationConflict("approval node is not in this run")
	}
	_, e = s.o.Store.UpdateRunProgress(ctx, id, run.Nodes)
	return e
}
