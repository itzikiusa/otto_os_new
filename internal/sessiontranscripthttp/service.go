// Package sessiontranscripthttp composes the shared transcript parser with
// session identity, persisted paths, account-scoped roots and authorization.
package sessiontranscripthttp

import (
	"errors"
	"net/http"
	"os"
	"otto/internal/activityrepo"
	"otto/internal/agenttasksnudge"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/sessiontranscript"
	"otto/internal/transcript"
	"otto/internal/transcript/filecache"
	"otto/internal/transcript/history"
	"otto/internal/transcript/livetail"
	"otto/internal/workgraph/artifacts"
)

type Options struct {
	Archive       transcript.ArchivePlanner
	Mirror        *artifacts.Mirror
	Activity      *activityrepo.Repo
	Nudge         *agenttasksnudge.Service
	Events        *events.Bus
	Index         *history.Indexer
	Live          *livetail.Service
	Manager       *sessionmanager.Manager
	Sessions      *sessionsrepo.Repo
	DataDir       string
	Home, TempDir string
	Roots         transcript.RootsEnv
	Cache         *filecache.Cache
	Resolve       func(*http.Request) (auth.Context, error)
	Policy        Policy
}
type handler struct {
	o        Options
	resolver *sessiontranscript.Resolver
}

func New(o Options) (http.Handler, error) {
	if o.Mirror == nil || o.Activity == nil || o.Nudge == nil || o.Index == nil || o.Events == nil || o.Live == nil || o.Manager == nil || o.Sessions == nil || o.DataDir == "" || o.Cache == nil || o.Resolve == nil || o.Policy == nil {
		return nil, errors.New("sessiontranscripthttp: actual workgraph mirror, activity, nudger, indexer, events, live tail, manager, sessions, data directory, cache, authentication and policy required")
	}
	if o.TempDir == "" {
		o.TempDir = os.TempDir()
	}
	resolver, err := sessiontranscript.New(sessiontranscript.Options{Manager: o.Manager, Sessions: o.Sessions, Roots: o.Roots})
	if err != nil {
		return nil, err
	}
	return &handler{o: o, resolver: resolver}, nil
}
