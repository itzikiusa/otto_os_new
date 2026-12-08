package review

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"otto/internal/agentrun"
	"otto/internal/events"
	"otto/internal/findingsrepo"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"otto/internal/workspaces"
	"strings"
	"time"
)

func summaryBudget(total int) time.Duration {
	if total >= 500 {
		return 1800 * time.Second
	}
	return time.Duration(300+3*total) * time.Second
}
func summaryNote(cause *string, count int) string {
	s := "s"
	if count == 1 {
		s = ""
	}
	if cause != nil {
		return fmt.Sprintf("deterministic fallback (summarizer: %s) — %d final comment%s", *cause, count, s)
	}
	return fmt.Sprintf("%d final comment%s", count, s)
}
func clipChars(text string, n int) string {
	rs := []rune(text)
	if len(rs) > n {
		return string(rs[:n])
	}
	return text
}
func (r *Runtime) summarizeAndPersist(ctx context.Context, q RunReviewRequest, ws workspaces.Workspace, user identity.User, cfg AgentConfig, batches [][]Finding) error {
	if r.cancelled(ctx, q.ReviewID) {
		return nil
	}
	row, e := r.o.Reviews.GetReview(ctx, q.ReviewID)
	if e != nil {
		return e
	}
	if len(row.Agents) == 0 {
		return fmt.Errorf("review has no summarizer row")
	}
	index := uint64(len(row.Agents) - 1)
	summary := row.Agents[index]
	summary.Status = "running"
	summary.SessionID = nil
	summary.Fallback = false
	summary.Note = "Starting summarizer"
	summary.Provider = trim(cfg.Provider)
	if summary.Provider == "" {
		summary.Provider = "claude"
	}
	summary.Model = trim(cfg.Model)
	if e = r.o.Reviews.SetAgentAt(ctx, q.ReviewID, index, summary); e != nil {
		return e
	}
	total := 0
	labelled := make([]string, len(batches))
	for i, fs := range batches {
		filtered := []Finding{}
		for _, f := range fs {
			if trim(f.Body) != "" {
				filtered = append(filtered, f)
			}
		}
		batches[i] = filtered
		total += len(filtered)
		encoded, _ := orderedjson.Marshal(LabelFindingsWithLens(filtered))
		labelled[i] = fmt.Sprintf("Batch %d:\n%s", i+1, encoded)
	}
	prompt := guidance(q.UserContext) + optionalText(q.JiraContext) + cfg.Prompt + "\n\n" + strings.Join(labelled, "\n\n")
	budget := summaryBudget(total)
	var text string
	var turnErr error
	attempt, e := NewSummarizerAttempt(r.o.TempDir, cfg.Provider, cfg.Model)
	if e != nil {
		turnErr = e
	} else {
		attempt.Meta.Set("review_id", q.ReviewID)
		raw, _ := orderedjson.Marshal(attempt.Meta)
		path := attempt.ResultPath()
		watchCtx, cancel, watchDone := r.summaryCancellation(ctx, q.ReviewID)
		text, turnErr = DriveSummarizer(watchCtx, budget, func(turnCtx context.Context, ready func(string)) (string, error) {
			result, e := r.o.Runs.RunSessionTurnWith(turnCtx, ws, user, agentrun.TurnRequest{Title: "Review summarizer", CWD: q.RepoPath, Provider: attempt.Provider, Meta: raw, Prompt: attempt.Prompt(prompt), StuckAfter: budget, OnReady: ready}, agentrun.TurnOptions{DoneFile: &path, DoneFileValidator: ValidSummaryResult})
			return result.Reply, e
		}, func(publishCtx context.Context, sid string) error {
			summary.SessionID = &sid
			if e := r.o.Reviews.SetAgentAt(publishCtx, q.ReviewID, index, summary); e != nil {
				return e
			}
			r.emit(ws.ID, q.ReviewID, &sid, "running")
			return nil
		}, func(stopCtx context.Context, sid string) { r.sessionRunner().StopSessions(stopCtx, []string{sid}) })
		cancel()
		<-watchDone
		_ = attempt.Close()
	}
	if r.cancelled(ctx, q.ReviewID) {
		return nil
	}
	parsed := ParseDraftComments(q.ReviewID, text)
	var cause *string
	if turnErr != nil {
		s := clipChars(trim(turnErr.Error()), 200)
		cause = &s
	} else if len(parsed) == 0 && total > 0 {
		s := fmt.Sprintf("returned no comments for %d findings", total)
		cause = &s
	}
	if cause != nil {
		parsed = ParseDraftComments(q.ReviewID, DeterministicSummary(batches))
	}
	summary.Status = "done"
	summary.CommentCount = uint32(len(parsed))
	summary.Fallback = cause != nil
	summary.Note = summaryNote(cause, len(parsed))
	if e = r.o.Reviews.SetAgentAt(ctx, q.ReviewID, index, summary); e != nil {
		return e
	}
	seen, e := r.persistSummary(ctx, q, ws, parsed)
	if e != nil {
		return e
	}
	if r.cancelled(ctx, q.ReviewID) {
		return nil
	}
	row, e = r.o.Reviews.GetReview(ctx, q.ReviewID)
	if e != nil {
		return e
	}
	if q.ResolveSkip == nil && RunComplete(row.Agents[:index], cause != nil) && ResolveBlocker(q.PRNumber, q.Branches, q.DiffText) == nil {
		var paths *[]string
		var branch *string
		canResolve := true
		if q.PRNumber == 0 {
			diff, e := r.o.Reviews.GetDiff(ctx, q.ReviewID)
			if e != nil || diff == nil {
				canResolve = false
			} else {
				v := DiffFilePaths(*diff)
				paths = &v
			}
			run, e := r.o.Reviews.GetRunContext(ctx, q.ReviewID)
			if e == nil && run != nil {
				branch = run.SourceBranch
			}
			if branch == nil {
				canResolve = false
			}
		}
		if canResolve {
			if _, e = r.o.Findings.ResolveAbsentScoped(ctx, ws.ID, q.RepoID, q.PRNumber, seen, q.ReviewID, paths, branch); e != nil {
				slog.Warn("review absent finding resolution failed", "review", q.ReviewID, "error", e)
			}
		}
	}
	r.assembleProof(ctx, q.ReviewID, ws.ID)
	return nil
}
func (r *Runtime) persistSummary(ctx context.Context, q RunReviewRequest, ws workspaces.Workspace, parsed []DraftComment) ([]string, error) {
	prior, e := r.o.Reviews.GetReview(ctx, q.ReviewID)
	if e != nil {
		return nil, e
	}
	kept := []Comment{}
	for _, c := range prior.Comments {
		if c.State != CommentDraft || c.Posted {
			kept = append(kept, c)
		}
	}
	anchors := NewAnchorCache()
	seen := []string{}
	for n, c := range parsed {
		if ctx.Err() != nil || n%25 == 0 && r.cancelled(ctx, q.ReviewID) {
			return seen, nil
		}
		id := ""
		for _, k := range kept {
			if SameDraftComment(k, c) {
				id = k.ID
				break
			}
		}
		if id == "" {
			stored, e := r.o.Reviews.AddComment(ctx, q.ReviewID, c.Path, c.Line, NormalizeCommentSeverity(c.Severity), c.Body)
			if e != nil {
				return nil, e
			}
			id = stored.ID
		}
		title := optionalText(c.Title)
		if trim(title) == "" {
			lines := sourceLines(c.Body)
			if len(lines) > 0 {
				title = trim(lines[0])
			} else {
				title = ""
			}
		}
		evidence := optionalText(c.Evidence)
		if trim(evidence) == "" {
			evidence = c.Body
		}
		legacy := findingsrepo.ComputeFingerprint(q.RepoID, q.PRNumber, c.Path, c.Category, c.Body)
		var lineText *string
		if c.Path != nil && c.Line != nil {
			lineText = AnchoredLineText(q.RepoPath, *c.Path, *c.Line, anchors)
		}
		anchor := findingsrepo.FindingAnchor(lineText, title, c.Body)
		fp := findingsrepo.ComputeFindingFingerprint(q.RepoID, q.PRNumber, c.Path, c.Category, anchor)
		if contains(seen, fp) {
			fp = findingsrepo.ComputeFindingFingerprint(q.RepoID, q.PRNumber, c.Path, c.Category, anchor+"|"+findingsrepo.NormalizeAnchorText(title))
		}
		var pr *uint64
		if q.PRNumber != 0 {
			v := q.PRNumber
			pr = &v
		}
		var line, end *int64
		if c.Line != nil {
			v := int64(*c.Line)
			line = &v
			if c.LineEnd != nil && *c.LineEnd > *c.Line {
				v := int64(*c.LineEnd)
				end = &v
			}
		}
		producedBy := "review"
		f, created, e := r.o.Findings.UpsertTracked(ctx, findingsrepo.NewFinding{ReviewID: q.ReviewID, WorkspaceID: ws.ID, RepoID: q.RepoID, PRNumber: pr, Path: c.Path, Line: line, LineEnd: end, Severity: c.Severity, Category: c.Category, Title: title, Body: c.Body, Evidence: evidence, AgentReasoningSummary: optionalText(c.Reasoning), SuggestedFix: c.SuggestedFix, ProducedByAgent: &producedBy, Reviewer: "review", Fingerprint: fp, RunID: q.ReviewID}, &legacy)
		if e != nil {
			slog.Warn("review finding persistence failed", "review", q.ReviewID, "error", e)
		} else if created {
			detailValue := orderedjson.New()
			detailValue.Set("comment_id", id)
			detail, _ := orderedjson.Marshal(detailValue)
			to := "open"
			_, _ = r.o.FindingEvents.Append(ctx, f.ID, ws.ID, "created", "review", nil, &to, detail)
		}
		seen = append(seen, fp)
	}
	return seen, nil
}
func (r *Runtime) assembleProof(ctx context.Context, id, workspace string) {
	total, open, blocker := r.ReviewFindingsCounts(ctx, id)
	pack, e := r.o.Proof.Gate(ctx, proof.WorkItemReview, id, workspace, "Code review", "otto")
	if e != nil {
		slog.Debug("review proof gate failed", "review", id, "error", e)
		return
	}
	status := proof.ArtifactPassed
	if open > 0 {
		status = proof.ArtifactFailed
	}
	body := fmt.Sprintf("Review findings: %d unresolved (%d blocker), %d resolved, %d total.", open, blocker, total-open, total)
	metadata := orderedjson.New()
	metadata.Set("open", open)
	metadata.Set("resolved", total-open)
	metadata.Set("total", total)
	metadata.Set("blocker_count", blocker)
	_, _ = r.o.Proof.UpsertContentArtifact(ctx, pack, proof.ArtifactReview, "Review findings", body, status, metadata, "otto")
	_, _ = r.o.Proof.RecomputeAndEmit(ctx, pack.ID)
}

// The source turn watches its cheap in-memory flag, relevant review events,
// lag, and a slow one-column durable recheck. All receivers are joined before
// the attempt owner may unlink its scratch or release the borrowed store.
func (r *Runtime) summaryCancellation(ctx context.Context, id string) (context.Context, context.CancelFunc, <-chan struct{}) {
	watchCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	subscription := r.o.Events.Subscribe()
	go func() {
		defer close(done)
		defer subscription.Close()
		incoming := make(chan struct {
			event events.Event
			err   error
		}, 1)
		readerDone := make(chan struct{})
		go func() {
			defer close(readerDone)
			for {
				event, e := subscription.Recv(watchCtx)
				select {
				case incoming <- struct {
					event events.Event
					err   error
				}{event, e}:
				case <-watchCtx.Done():
					return
				}
				if e != nil {
					var lag *events.LaggedError
					if !errors.As(e, &lag) {
						return
					}
				}
			}
		}()
		defer func() { cancel(); <-readerDone }()
		flags := time.NewTicker(100 * time.Millisecond)
		defer flags.Stop()
		recheck := time.NewTicker(5 * time.Second)
		defer recheck.Stop()
		if r.cancelled(watchCtx, id) {
			cancel()
			return
		}
		for {
			checkDB := false
			select {
			case <-watchCtx.Done():
				return
			case <-flags.C: // ctx cancellation is the in-memory attempt flag.
			case <-recheck.C:
				checkDB = true
			case item := <-incoming:
				if item.err != nil {
					var lag *events.LaggedError
					if errors.As(item.err, &lag) {
						checkDB = true
					} else {
						incoming = nil
					}
				} else {
					switch e := item.event.(type) {
					case events.ReviewChanged:
						checkDB = e.ReviewID == id
					}
				}
			}
			if watchCtx.Err() != nil || checkDB && r.cancelled(watchCtx, id) {
				cancel()
				return
			}
		}
	}()
	return watchCtx, cancel, done
}
