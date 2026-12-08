// Package sessiontranscript is the shared host locator for conversation/history
// and Assistant consumers. It borrows the real manager/session repository and
// captures roots explicitly; it owns no watchers, listeners or background work.
package sessiontranscript

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionnested"
	"otto/internal/sessionsrepo"
	"otto/internal/transcript"
	"otto/internal/transcript/history"
)

type Options struct {
	Manager  *sessionmanager.Manager
	Sessions *sessionsrepo.Repo
	Roots    transcript.RootsEnv
}
type Resolved struct {
	Provider transcript.Provider
	Path     string
}
type Resolver struct{ o Options }

func New(o Options) (*Resolver, error) {
	if o.Manager == nil || o.Sessions == nil || o.Sessions.Pool() == nil {
		return nil, errors.New("sessiontranscript: actual manager and session repository required")
	}
	return &Resolver{o}, nil
}
func reason(v transcript.UnavailableReason) *transcript.UnavailableReason { return &v }
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// ResolveSync preserves source precedence: provider support first, isolated
// metadata override, persisted path (including missing), then account/nested cwd
// locator. It never canonicalizes or confines a valid outside-workspace path.
func (r *Resolver) ResolveSync(s sessionmodel.Session, persisted *string) (Resolved, bool, *transcript.UnavailableReason) {
	name := sessionnested.EffectiveProvider(s)
	if name != "claude" && name != "codex" {
		return Resolved{}, false, reason(transcript.ProviderUnsupported)
	}
	provider := transcript.Provider(name)
	var metadata map[string]any
	_ = json.Unmarshal(s.Meta, &metadata)
	if r.o.Roots.Isolated {
		if path, ok := metadata["e2e_transcript_path"].(string); ok {
			if actual := transcript.ProviderForPath(path); actual != nil && isFile(path) {
				return Resolved{*actual, path}, false, nil
			}
			return Resolved{}, false, reason(transcript.TranscriptMissing)
		}
	}
	if persisted != nil {
		if isFile(*persisted) {
			return Resolved{provider, *persisted}, false, nil
		}
		return Resolved{}, false, reason(transcript.TranscriptMissing)
	}
	cwd := s.CWD
	if nested, ok := metadata["nested_cwd"].(string); ok {
		cwd = nested
	}
	roots := r.o.Manager.TranscriptRootsIn(r.o.Roots, s)
	path, why := sessionmanager.TranscriptPathIn(roots, name, cwd, s.ProviderSessionID)
	if why != nil {
		return Resolved{}, false, why
	}
	if !isFile(path) {
		return Resolved{}, false, reason(transcript.TranscriptMissing)
	}
	return Resolved{provider, path}, true, nil
}
func (r *Resolver) Resolve(ctx context.Context, s sessionmodel.Session) (Resolved, *transcript.UnavailableReason) {
	persisted, _ := r.o.Sessions.TranscriptPath(ctx, s.ID)
	found, fresh, why := r.ResolveSync(s, persisted)
	if fresh && why == nil {
		history.NewIndexRepo(r.o.Sessions.Pool()).RecordFound(ctx, s.ID, found.Path)
	}
	return found, why
}
