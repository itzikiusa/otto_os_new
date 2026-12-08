package daemon

import (
	"context"
	"errors"
	"log/slog"
	"sync"
)

type applicationCloseStep struct {
	name  string
	close func() error
}
type applicationCloseAttempt struct {
	done   chan struct{}
	proved bool
}

// applicationCloseState serializes/coalesces concurrent callers, memoizes only
// proved completion, and retains the original failed owner cursor for retry.
// Its owner list is captured after startup admission has been fenced and joined.
type applicationCloseState struct {
	mu          sync.Mutex
	attempt     *applicationCloseAttempt
	proved      bool
	prepared    bool
	steps       []applicationCloseStep
	next        int
	terminalErr error
	lastFailure string
}

func (s *applicationCloseState) run(stop func() bool) (proved bool) {
	s.mu.Lock()
	if s.proved {
		s.mu.Unlock()
		return true
	}
	if attempt := s.attempt; attempt != nil {
		s.mu.Unlock()
		<-attempt.done
		return attempt.proved
	}
	attempt := &applicationCloseAttempt{done: make(chan struct{})}
	s.attempt = attempt
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		attempt.proved = proved
		s.proved = proved
		s.attempt = nil
		closeAttempt := attempt.done
		close(closeAttempt)
		s.mu.Unlock()
	}()
	return stop()
}

type applicationJoinedDiagnostic struct{ err error }

func (e applicationJoinedDiagnostic) Error() string { return e.err.Error() }
func (e applicationJoinedDiagnostic) Unwrap() error { return e.err }
func (s *applicationCloseState) diagnostic() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminalErr
}
func (s *applicationCloseState) closeOwners(prepare func() []applicationCloseStep) bool {
	if !s.prepared {
		s.steps = prepare()
		s.prepared = true
	}
	for s.next < len(s.steps) {
		step := s.steps[s.next]
		if err := step.close(); err != nil {
			if diagnostic, ok := err.(applicationJoinedDiagnostic); ok {
				s.mu.Lock()
				s.terminalErr = errors.Join(s.terminalErr, diagnostic.err)
				s.mu.Unlock()
				slog.Warn("application owner joined with cleanup diagnostic", "owner", step.name, "error", diagnostic.err)
			} else {
				key := step.name + "\x00" + err.Error()
				if key != s.lastFailure {
					slog.Error("application owner shutdown failed; retaining borrowers for retry", "owner", step.name, "error", err)
					s.lastFailure = key
				}
				return false
			}
		}
		s.lastFailure = ""
		s.next++
	}
	return true
}

// Every closure retains the exact original owner selected for this application.
// Successful stages run once; the first unproved stage is retried before later
// dependencies, including shared Git/session owners and final bus/cache/assets.
func (a *application) applicationCloseSteps() []applicationCloseStep {
	var steps []applicationCloseStep
	add := func(name string, close func() error) { steps = append(steps, applicationCloseStep{name, close}) }
	if owner := a.workspaceSearch; owner != nil {
		add("workspace search", func() error { owner.Close(); return nil })
	}
	if owner := a.repositoryDirectory; owner != nil {
		add("repository directory", func() error { owner.Close(); return nil })
	}
	if owner := a.missionViews; owner != nil {
		add("saved mission views", func() error { owner.Close(); return nil })
	}
	if owner := a.localDebug; owner != nil {
		add("local Debug", func() error { return owner.Close(context.Background()) })
	}
	if owner := a.lsp; owner != nil {
		add("LSP", func() error { return owner.Close(context.Background()) })
	}
	if owner := a.browser; owner != nil {
		add("Browser", owner.Close)
	}
	if owner := a.findingAgents; owner != nil {
		add("Finding agents", owner.Close)
	}
	if owner := a.handover; owner != nil {
		add("handover", func() error { owner.Close(); return nil })
	}
	if owner := a.userAdministration; owner != nil {
		add("user administration", func() error { owner.Close(); return nil })
	}
	if owner := a.vaultDocs; owner != nil {
		add("Vault docs", func() error { owner.Close(); return nil })
	}
	if owner := a.sftp; owner != nil {
		add("SFTP", owner.Close)
	}
	if owner := a.manualHTTP; owner != nil {
		add("manual HTTP", func() error { owner.Close(); return nil })
	}
	if owner := a.databaseChanges; owner != nil {
		add("database changes", owner.Close)
	}
	if owner := a.workbench; owner != nil {
		add("workbench", func() error { owner.Close(); return nil })
	}
	if owner := a.agentPackets; owner != nil {
		add("agent context packets", func() error { owner.Close(); return nil })
	}
	// Product's Swarm bridge borrows the actual Swarm host. Its ingress joins
	// first; its domain remains alive until its downstream borrowers have joined.
	if owner := a.product; owner != nil {
		add("Product HTTP", func() error { return owner.CloseHTTP(context.Background()) })
	}
	if owner, ok := a.pluginHTTP.(interface{ Close(context.Context) error }); ok {
		add("plugin HTTP", func() error {
			err := owner.Close(context.Background())
			if receipt, ok := owner.(interface{ ShutdownComplete() bool }); err != nil && ok && receipt.ShutdownComplete() {
				return applicationJoinedDiagnostic{err}
			}
			return err
		})
	}
	if owner := a.designHall; owner != nil {
		add("Design Hall", owner.Close)
	}
	if owner := a.swarm; owner != nil {
		add("Swarm", func() error { return owner.Close(context.Background()) })
	}
	if owner := a.skills; owner != nil {
		add("Skills HTTP", func() error { return owner.Close(context.Background()) })
	}
	if owner := a.skillsReview; owner != nil {
		add("Skill Review", func() error { return owner.Close(context.Background()) })
	}
	if owner := a.skillsEval; owner != nil {
		add("Skill Eval", func() error { return owner.Close(context.Background()) })
	}
	if owner := a.modelCatalog; owner != nil {
		add("model catalog", func() error { owner.Close(); return nil })
	}
	if owner := a.connectionSections; owner != nil {
		add("connection sections", func() error { owner.Close(); return nil })
	}
	if owner := a.providerUpdate; owner != nil {
		add("provider update", func() error { owner.Close(); return nil })
	}
	if owner := a.projects; owner != nil {
		add("projects", owner.Close)
	}
	if owner := a.share; owner != nil {
		add("share", func() error { owner.Close(); return nil })
	}
	if owner := a.otpMailer; owner != nil {
		add("OTP mailer", func() error { owner.Close(); return nil })
	}
	if owner := a.activity; owner != nil {
		add("activity", owner.Close)
	} else if owner := a.activitySummary; owner != nil {
		add("activity summary", func() error { owner.Close(); return nil })
	}
	if owner := a.insights; owner != nil {
		add("Insights", func() error { return owner.Close(context.Background()) })
	}
	if owner := a.bundledSkills; owner != nil {
		add("bundled skills", owner.Close)
	}
	if owner := a.desktopPeer; owner != nil {
		add("installed peer", func() error {
			err := owner.Close(context.Background())
			if err != nil && owner.ShutdownComplete() {
				return applicationJoinedDiagnostic{err}
			}
			return err
		})
	}
	if owner := a.maintenance; owner != nil {
		add("maintenance", func() error { owner.Close(); return nil })
	}
	if owner := a.sites; owner != nil {
		add("Sites", func() error { owner.Close(); return nil })
	}
	if owner := a.channels; owner != nil {
		add("channels", func() error { owner.Close(); return nil })
	}
	if owner := a.runs; owner != nil {
		add("Run with Otto", func() error { owner.Close(); return nil })
	}
	if owner := a.mission; owner != nil {
		add("Mission Control", func() error { owner.Close(); return nil })
	}
	if owner := a.personalAssistant; owner != nil {
		add("assistant", func() error { return owner.Close(context.Background()) })
	}
	if owner := a.automation; owner != nil {
		add("automation", func() error { owner.Close(); return nil })
	}
	if owner := a.workflows; owner != nil {
		add("workflows", func() error { owner.Close(); return nil })
	}
	if owner := a.productWatcher; owner != nil {
		add("Product watcher", func() error {
			err := owner.Close(context.Background())
			if err != nil && owner.ShutdownComplete() {
				return applicationJoinedDiagnostic{err}
			}
			return err
		})
	}
	if owner := a.product; owner != nil {
		add("Product", func() error {
			err := owner.Close(context.Background())
			if err != nil && owner.ShutdownComplete() {
				return applicationJoinedDiagnostic{err}
			}
			return err
		})
	}
	if owner := a.delivery; owner != nil {
		add("report delivery", func() error { owner.Close(); return nil })
	}
	if owner := a.improve; owner != nil {
		add("Improve", owner.Close)
	}
	if owner := a.review; owner != nil {
		add("code review", owner.Close)
	}
	// A live/unproved plugin child may still borrow Git and SessionManager. The
	// error-returning retained supervisor close must precede their destruction.
	if owner := a.plugins; owner != nil {
		add("plugin supervisor", func() error { return owner.CloseContext(context.Background()) })
	}
	if owner := a.git; owner != nil {
		add("Git", func() error { owner.Close(); return nil })
	}
	add("application background", func() error { a.background.Wait(); return nil })
	if stop := a.stopSessions; stop != nil {
		add("shared runtimes and sessions", func() error { stop(); return nil })
	}
	return steps
}
