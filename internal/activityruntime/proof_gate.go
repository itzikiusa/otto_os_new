// Package activityruntime owns source activity side effects over real shared
// services. Constructors are inert; no provider/native discovery occurs here.
package activityruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/events"
	"otto/internal/proof"
	"otto/internal/sessionmodel"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"
)

type ProofGate struct {
	ctx         context.Context
	cancel      context.CancelFunc
	proof       *proof.Service
	gitHost     ProofGateGitHost
	events      *events.Bus
	environment []string
	mu          sync.Mutex
	closed      bool
	tasks       sync.WaitGroup
	once        sync.Once
	done        chan struct{}
}

func NewProofGate(o ProofGateOptions) (*ProofGate, error) {
	if o.Lifecycle == nil || o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Proof == nil || !o.Proof.UsesEvents(o.Events) || !o.Proof.UsesStore(o.Store) || o.Environment == nil {
		return nil, errors.New("session proof gate requires actual lifetime, same state/Proof/Git/events and captured environment")
	}
	if e := o.Lifecycle.Err(); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(o.Lifecycle)
	env := append([]string{}, o.Environment...)
	gitHost := o.resolveGitHost(ctx, env)
	if nilProofGateGitHost(gitHost) || !gitHost.UsesStore(o.Store) {
		cancel()
		return nil, errors.New("session proof gate requires actual lifetime, same state/Proof/Git/events and captured environment")
	}
	return &ProofGate{ctx: ctx, cancel: cancel, proof: o.Proof, gitHost: gitHost, events: o.Events, environment: env, done: make(chan struct{})}, nil
}
func (p *ProofGate) admit() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.ctx.Err() != nil {
		return false
	}
	p.tasks.Add(1)
	return true
}

// GateSession is synchronous and best-effort, matching the source function.
// It is still owned by Close, including caller cancellation and child joins.
func (p *ProofGate) GateSession(ctx context.Context, s sessionmodel.Session) {
	if ctx == nil || !p.admit() {
		return
	}
	defer p.tasks.Done()
	call, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	stop := context.AfterFunc(p.ctx, func() { defer close(done); cancel() })
	defer func() {
		if !stop() {
			<-done
		}
		cancel()
	}()
	p.run(call, s.Clone())
}

// QueueSession captures the source cloned session before returning and runs on
// the owner's lifetime. A disconnected HTTP caller cannot abandon admitted work.
func (p *ProofGate) QueueSession(s sessionmodel.Session) error {
	if !p.admit() {
		return errors.New("session proof gate is shutting down")
	}
	captured := s.Clone()
	go func() { defer p.tasks.Done(); p.run(p.ctx, captured) }()
	return nil
}
func (p *ProofGate) Close(ctx context.Context) error {
	if p == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("session proof Close requires context")
	}
	p.once.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.cancel()
		p.mu.Unlock()
		go func() { p.tasks.Wait(); close(p.done) }()
	})
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func proofAutoTestEnabled(env []string) bool {
	value := ""
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok && k == "OTTO_PROOF_AUTO_TEST" {
			value = v
		}
	}
	return value == "1" || strings.EqualFold(value, "true")
}
func selectSessionRepoPath(repos []ProofGateRepo, cwd string) *string {
	var id *string
	size := -1
	for _, r := range repos {
		if (cwd == r.Path || strings.HasPrefix(cwd, r.Path+"/")) && len(r.Path) >= size {
			v := r.ID
			id = &v
			size = len(r.Path)
		}
	}
	return id
}
func detectSessionTestCommand(cwd string) *string {
	isFile := func(name string) bool {
		info, e := os.Stat(filepath.Join(cwd, name))
		return e == nil && info.Mode().IsRegular()
	}
	if isFile("Cargo.toml") {
		s := "cargo test"
		return &s
	}
	if isFile("go.mod") {
		s := "go test ./..."
		return &s
	}
	if isFile("package.json") {
		b, e := os.ReadFile(filepath.Join(cwd, "package.json"))
		if e == nil && utf8.Valid(b) && strings.Contains(string(b), `"test"`) {
			s := "npm test"
			return &s
		}
	}
	return nil
}
func (p *ProofGate) run(ctx context.Context, s sessionmodel.Session) {
	pack, e := p.proof.Gate(ctx, proof.WorkItemSession, s.ID, s.WorkspaceID, s.Title, s.CreatedBy)
	if e != nil {
		slog.Debug("proof gate_session ensure failed", "error", e)
		return
	}
	var meta map[string]json.RawMessage
	_ = json.Unmarshal(s.Meta, &meta)
	var source, loop string
	_ = json.Unmarshal(meta["source"], &source)
	if source == "goal_loop" && json.Unmarshal(meta["loop_id"], &loop) == nil {
		if parent, e := p.proof.Repository().FindByWorkItem(ctx, proof.WorkItemGoalLoop, loop); e == nil && parent != nil {
			_ = p.proof.Repository().SetParent(ctx, pack.ID, parent.ID)
		}
	}
	var command *string
	if repos, e := p.gitHost.ListWorkspaceRepos(ctx, s.WorkspaceID); e == nil {
		if id := selectSessionRepoPath(repos, s.CWD); id != nil {
			_ = p.proof.Repository().SetRepoLink(ctx, pack.ID, id, nil)
			if config, e := p.proof.Repository().RepoProofConfig(ctx, *id); e == nil {
				command = config.TestCmd
			}
		}
	}
	git, closeGit := p.gitHost.OpenRepoReader(ctx, s.CWD)
	if closeGit != nil {
		defer closeGit()
	}
	if git != nil {
		_, _ = p.proof.AssembleDiffFrom(ctx, pack, git, nil)
		if proofAutoTestEnabled(p.environment) {
			if command == nil {
				command = detectSessionTestCommand(s.CWD)
			}
			if command != nil {
				kind := "test"
				_, _ = p.proof.RunCommandArtifactFrom(ctx, pack, git, *command, &kind)
			}
		}
	}
	updated, e := p.proof.RecomputeAndEmit(ctx, pack.ID)
	if e != nil {
		slog.Debug("proof gate_session recompute failed", "error", e)
		return
	}
	if updated.Status == proof.StatusMissing || updated.Status == proof.StatusPartial {
		_, _ = p.events.Publish(events.Notice{Level: "warn", Title: "Tasks done — proof incomplete", Body: fmt.Sprintf("%s reported done but its proof pack is %s. Add tests / a self-review to the proof pack.", s.Title, updated.Status)})
	}
}
