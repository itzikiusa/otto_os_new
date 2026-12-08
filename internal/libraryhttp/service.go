// Package libraryhttp ports the instance-global source library router using the
// actual contextengine.Library. Provider roots and host admission are explicit.
package libraryhttp

import (
	"context"
	"errors"
	"net/http"

	"otto/internal/auth"
	"otto/internal/contextengine"
)

type Policy interface {
	Authorize(*http.Request, auth.Context, string) error
}
type Options struct {
	Library        *contextengine.Library
	Resolve        func(*http.Request) (auth.Context, error)
	Policy         Policy
	Env            func(string) (string, bool)
	TempDir        string
	Warn           func(string, error)
	SkillInventory func(context.Context, string) ([]contextengine.SkillFile, bool)
}
type handler struct{ o Options }

func New(o Options) (http.Handler, error) {
	if o.Library == nil || o.Resolve == nil || o.Policy == nil || o.Env == nil || o.TempDir == "" {
		return nil, errors.New("libraryhttp: actual library, authentication, policy, environment and temp root are required")
	}
	return &handler{o}, nil
}

func (h *handler) skillInventory(ctx context.Context, name string) []contextengine.SkillFile {
	if h.o.SkillInventory != nil {
		if root, ok := h.o.Library.SkillInventoryRoot(name); ok {
			if files, served := h.o.SkillInventory(ctx, root); served {
				return files
			}
		}
	}
	return h.o.Library.ListSkillFiles(name)
}
