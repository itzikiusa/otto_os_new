package workflows

import (
	"context"
	"database/sql"
	"errors"

	"otto/internal/sessionmanager"
)

var errSkipStep = errors.New("skip selected workflow step")

type skipStepKey struct{}

// The driver's step context owns retries and nested nodes until they return.
// Service.mu arbitrates Skip, approval entry and retirement. The driver reads
// child associations only after the corresponding execution callbacks join.
type skipStep struct {
	node       Node
	cancel     context.CancelCauseFunc
	inApproval bool
	reviews    []string
	sessions   []*sessionmanager.SessionRetirement
}

func (s *Service) ownSkipStep(parent context.Context, runID string, node Node) (context.Context, *skipStep) {
	ctx, cancel := context.WithCancelCause(parent)
	step := &skipStep{node: node, cancel: cancel}
	s.mu.Lock()
	if s.skipSteps == nil {
		s.skipSteps = make(map[string]*skipStep)
	}
	s.skipSteps[runID] = step
	s.mu.Unlock()
	return context.WithValue(ctx, skipStepKey{}, step), step
}

func (s *Service) leaveSkipStep(ctx context.Context, runID string, step *skipStep) bool {
	s.mu.Lock()
	delete(s.skipSteps, runID)
	skipped := context.Cause(ctx) == errSkipStep
	step.cancel(nil)
	s.mu.Unlock()
	return skipped
}

// SkipStep implements the ordinary run-scoped HTTP action. Capture the driver
// step before reading SQLite so a request cannot cross a retired attempt.
func (s *Service) SkipStep(ctx context.Context, runID, nodeID string) error {
	ctx, done, err := s.beginAdmission(ctx)
	if err != nil {
		return err
	}
	defer done()
	s.mu.Lock()
	step := s.skipSteps[runID]
	s.mu.Unlock()

	run, err := s.o.Store.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	stale := "step " + nodeID + " is not running"
	running := false
	for _, node := range run.Nodes {
		if node.NodeID == nodeID && node.Status == NodeRunning {
			running = true
			break
		}
	}
	if run.Status != RunRunning || !running {
		return conflict(stale)
	}
	if run.WaitingApproval {
		if run.ApprovalNodeID != nil && *run.ApprovalNodeID == nodeID {
			return conflict("an approval step can't be skipped — approve or reject it")
		}
		// A loop is selected by its outer ID. Keep its inner gate parked.
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if step == nil || s.skipSteps[runID] != step || step.node.ID != nodeID {
		return conflict(stale)
	}
	if !step.inApproval && step.node.Kind != "human_approval" {
		step.cancel(errSkipStep)
	}
	return nil
}

func rememberSkipReview(ctx context.Context, id string) {
	if step, _ := ctx.Value(skipStepKey{}).(*skipStep); step != nil {
		for _, known := range step.reviews {
			if known == id {
				return
			}
		}
		step.reviews = append(step.reviews, id)
	}
}

func (s *Service) retireSkipChildren(ctx context.Context, step *skipStep) (logs []string) {
	ctx = context.WithoutCancel(ctx)
	for _, id := range step.reviews {
		runtime := s.o.Reviews.Runtime
		if err := errors.Join(runtime.Cancel(ctx, id), runtime.WaitForReview(ctx, id)); err != nil {
			logs = append(logs, "⚠ could not retire review "+id+": "+err.Error())
		}
	}
	for _, session := range step.sessions {
		if err := s.o.Agents.Manager.RetireOwnedSession(ctx, session, false); err != nil {
			logs = append(logs, "⚠ could not stop session "+session.SessionID()+": "+err.Error())
		}
	}
	return logs
}

// Persist the selected step before releasing its outgoing edges. Keep the
// driver's current nodes intact until this attempt wins the guarded write.
func (s *Service) commitSkippedStep(ctx context.Context, run *WorkflowRun, index int, node NodeRunState) (bool, error) {
	store := s.o.Store
	nodes := append([]NodeRunState(nil), run.Nodes...)
	nodes[index] = node
	raw, projection, err := store.progressWrite(run.ID, nodes)
	if err != nil {
		return false, err
	}
	var rev int64
	err = store.db.WithWrite(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `UPDATE workflow_runs SET nodes_json=?,progress_json=?,rev=rev+1
			WHERE id=? AND status='running' AND waiting_approval=0 AND EXISTS (
				SELECT 1 FROM json_each(nodes_json)
				WHERE json_extract(value,'$.node_id')=? AND json_extract(value,'$.status')='running'
			) RETURNING rev`, raw, projection, run.ID, node.NodeID).Scan(&rev)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, dbError("settle skipped workflow step", err)
	}
	run.Nodes[index] = node
	run.Rev = rev
	s.emit(*run, &run.Nodes[index])
	return true, nil
}
