package workflows

import (
	"context"
	"golang.org/x/sys/unix"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const OrphanSweepInterval = 60 * time.Second
const orphanRunError = "The run lost its engine driver and can't finish — re-run the workflow."

// OrphanedRunsSwept counts only successful runtime orphan settlements by this
// application's shared service. Startup Recover never contributes to it.
func (s *Service) OrphanedRunsSwept() uint64 { return s.orphanSwept.Load() }

// StartOrphanSweep is the explicit post-recovery/post-listen activation. It
// creates no listener and admits no copied row for execution. The existing
// service registry owns its timer, every pass and recovery delivery until Close.
func (s *Service) StartOrphanSweep() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ctx.Err() != nil {
		return conflict("workflow service is shutting down")
	}
	if s.orphanStarted {
		return nil
	}
	s.orphanStarted = true
	s.workers.Go(func() {
		suspects := map[string]struct{}{}
		for sleep(s.ctx, s.o.Clock, OrphanSweepInterval) == nil {
			suspects = s.SweepOrphanedRuns(s.ctx, suspects)
		}
	})
	return nil
}
func cloneOrphanSuspects(previous map[string]struct{}) map[string]struct{} {
	next := make(map[string]struct{}, len(previous))
	for id := range previous {
		next[id] = struct{}{}
	}
	return next
}
func (s *Service) driverAlive(id string) bool { s.mu.Lock(); defer s.mu.Unlock(); return s.owned[id] }

// SweepOrphanedRuns is one source two-pass scan. The previous set is never
// mutated. List failures preserve its grace; driven or terminal rows reset it.
func (s *Service) SweepOrphanedRuns(parent context.Context, previous map[string]struct{}) map[string]struct{} {
	ctx, done, e := s.beginAdmission(parent)
	if e != nil {
		return cloneOrphanSuspects(previous)
	}
	defer done()
	s.recoveryMu.Lock()
	defer s.recoveryMu.Unlock()
	ids, e := s.o.Store.ListActiveRunIDsGlobal(ctx)
	if e != nil {
		return cloneOrphanSuspects(previous)
	}
	suspects := map[string]struct{}{}
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		if s.driverAlive(id) {
			continue
		}
		if _, seen := previous[id]; !seen {
			suspects[id] = struct{}{}
			continue
		}
		run, e := s.o.Store.GetRun(ctx, id)
		if e != nil {
			continue
		}
		// Include queued drivers, and honor a driver registered after the list read.
		if s.driverAlive(id) {
			continue
		}
		nodes := SettleInterruptedNodes(run.Nodes)
		message := orphanRunError
		revision, e := s.o.Store.UpdateRunIf(ctx, id, []RunStatus{RunPending, RunRunning}, RunError, nodes, &message, true)
		if e != nil || revision == nil {
			continue
		}
		total := s.orphanSwept.Add(1)
		slog.WarnContext(ctx, "workflow orphan sweep: errored a driverless run", "run", id, "orphaned_total", total)
		run.Status = RunError
		run.Nodes = nodes
		run.Rev = *revision
		run.WaitingApproval = false
		run.Error = &message
		s.emit(run, nil)
		if s.o.Agents != nil {
			for _, node := range nodes {
				for _, session := range node.Sessions {
					if e := s.o.Agents.Manager.KillSession(ctx, session); e != nil {
						slog.WarnContext(ctx, "workflow: failed to kill run session", "session", session, "error", e)
					}
				}
			}
		}
		if workflow, e := s.o.Store.Get(ctx, run.WorkflowID); e == nil {
			// Keep source asynchronous recovery delivery, but retain actual ownership.
			s.workers.Go(func() { s.deliverWorkflowResult(s.ctx, workflow, nodes, RunError, nil, run.Input, nil) })
		}
		s.mu.Lock()
		delete(s.skips, id)
		s.mu.Unlock()
		s.reapOrphanRun(ctx, run)
	}
	return suspects
}
func (s *Service) reapOrphanRun(ctx context.Context, run WorkflowRun) {
	if ctx.Err() != nil || run.ID == "" || run.ID == "." || run.ID == ".." || strings.ContainsAny(run.ID, "/\\") {
		return
	}
	// Validate the selected profile descriptor before any real Git cleanup.
	root, e := os.OpenRoot(s.o.DataDir)
	if e != nil {
		return
	}
	defer root.Close()
	relative := filepath.Join("workflow-runs", run.ID)
	before, e := root.Lstat(relative)
	if e != nil || !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return
	}
	directory, e := root.OpenRoot(relative)
	if e != nil {
		return
	}
	defer directory.Close()
	// Use existing Git preservation/reopen policy; retained directories block cleanup.
	s.reapGitRun(ctx, run.ID)
	s.gitCleanupMu.Lock()
	defer s.gitCleanupMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	info, e := root.Lstat(relative)
	if e != nil || !os.SameFile(before, info) {
		return
	}
	if s.o.Agents != nil {
		if current, e := s.o.Store.GetRun(ctx, run.ID); e != nil || s.gitWorktreesInUse(ctx, current, filepath.Join(s.o.DataDir, relative)) {
			return
		}
	}
	file, e := directory.Open(".")
	if e != nil {
		return
	}
	defer file.Close()
	opened, e := file.Stat()
	if e != nil || !os.SameFile(before, opened) {
		return
	}
	parent, e := root.Open("workflow-runs")
	if e != nil {
		return
	}
	defer parent.Close()
	entries, e := file.ReadDir(-1)
	if e != nil {
		return
	}
	files := make(map[string]os.FileInfo, len(entries))
	for _, entry := range entries {
		info, e := directory.Lstat(entry.Name())
		if e != nil || !info.Mode().IsRegular() {
			return
		}
		files[entry.Name()] = info
	}
	removeOrphanContextFiles(ctx, directory, file, parent, run.ID, files)
}

// The held descriptors bind cleanup to the original profile directory even if
// a named path is replaced between enumeration and removal.
func removeOrphanContextFiles(ctx context.Context, directory *os.Root, file, parent *os.File, runID string, files map[string]os.FileInfo) {
	// Operate only on enumerated unchanged regular files under the held run
	// descriptor. A late unknown directory/replacement is never traversed.
	if ctx.Err() == nil {
		for name, expected := range files {
			if ctx.Err() != nil {
				return
			}
			current, e := directory.Lstat(name)
			if e != nil || !current.Mode().IsRegular() || !os.SameFile(expected, current) || expected.Size() != current.Size() || expected.Mode() != current.Mode() || !expected.ModTime().Equal(current.ModTime()) {
				continue
			}
			// flags0 refuses directories even if a file was replaced after lstat.
			_ = unix.Unlinkat(int(file.Fd()), name, 0)
		}
		// Directory-only, nonrecursive removal refuses a replacement regular file
		// and cannot remove unknown content added after the enumeration above.
		_ = unix.Unlinkat(int(parent.Fd()), runID, unix.AT_REMOVEDIR)
	}
}
