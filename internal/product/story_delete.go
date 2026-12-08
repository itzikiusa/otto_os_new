package product

import (
	"context"
	"errors"
	"otto/internal/productrepo"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// DeletionOptions binds the actual host authorities. WithoutSessions is the
// explicit source ProductCtx default for hosts which do not own sessions.
type DeletionOptions struct {
	Store                              *state.Store
	Repository                         *productrepo.Repository
	Runtime                            *Runtime
	Attachments                        *productrepo.Repository
	AttachmentsRoot, MockupScratchRoot string
	WithoutSessions                    bool
}
type StoryDeleter struct{ options DeletionOptions }

func NewStoryDeleter(o DeletionOptions) (*StoryDeleter, error) {
	if o.Store == nil || !o.Repository.UsesStore(o.Store) || (o.Attachments != nil && o.Attachments != o.Repository) || (o.Runtime == nil) == !o.WithoutSessions {
		return nil, errors.New("story deletion requires actual same repository/store and explicit session ownership")
	}
	if o.Runtime != nil && (o.Runtime.options.Service.repo != o.Repository || o.Runtime.options.Host.options.Store != o.Store) {
		return nil, errors.New("story deletion runtime authority mismatch")
	}
	for _, root := range []string{o.AttachmentsRoot, o.MockupScratchRoot} {
		if root != "" && !filepath.IsAbs(root) {
			return nil, errors.New("story deletion requires host-resolved absolute roots")
		}
	}
	return &StoryDeleter{options: o}, nil
}
func (d *StoryDeleter) UsesRepository(r *productrepo.Repository) bool {
	return d != nil && r != nil && d.options.Repository == r
}
func (d *StoryDeleter) Delete(ctx context.Context, id string) error {
	deleting, err := BeginStoryDelete(ctx, id)
	if err != nil {
		return err
	}
	defer deleting.Close()
	o := d.options
	if o.Runtime != nil {
		o.Runtime.stopStoryAgents(ctx, id)
	}
	var attachmentIDs []string
	if o.Attachments != nil {
		if rows, e := o.Attachments.ListAttachmentsForStory(ctx, id); e == nil {
			for _, a := range rows {
				attachmentIDs = append(attachmentIDs, a.ID)
			}
		}
	}
	if err = o.Repository.DeleteStory(ctx, id); err != nil {
		return err
	}
	if path, ok := confineDeletionJoin(o.AttachmentsRoot, id); ok {
		_ = removeDeletionDirectory(path)
	}
	for _, aid := range attachmentIDs {
		if path, ok := confineDeletionJoin(o.MockupScratchRoot, aid); ok {
			_ = removeDeletionDirectory(path)
		}
	}
	return nil
}
func (r *Runtime) stopStoryAgents(ctx context.Context, id string) {
	host := r.options.Host
	reg := host.AgentCancels()
	SignalStoryCancels(reg, id)
	if analyses, e := host.options.Repository.ListAnalyses(ctx, id); e == nil {
		for _, a := range analyses {
			if agents, e := host.options.Repository.ListAnalysisAgents(ctx, a.ID); e == nil {
				for _, agent := range agents {
					switch agent.Status {
					case "running", "waiting", "pending":
						reg.Signal(agent.ID)
						if agent.SessionID != nil {
							_ = host.options.Manager.KillSession(ctx, *agent.SessionID)
						}
					}
				}
			}
		}
	}
	if story, e := host.options.Repository.GetStory(ctx, id); e == nil {
		for _, key := range []string{"work.story_id", "story_id"} {
			if sessions, e := host.options.Manager.ListLiveByMeta(ctx, story.WorkspaceID, nil, key, id); e == nil {
				for _, s := range sessions {
					_ = host.options.Manager.KillSession(ctx, s.ID)
				}
			}
		}
	}
}

// Mirrors source confine_join: a lexical relative path, no parent traversal,
// absolute component, NUL or invalid UTF-8. Stored attachment paths are unused.
func confineDeletionJoin(root, relative string) (string, bool) {
	if root == "" || filepath.IsAbs(relative) || strings.ContainsRune(relative, 0) || !utf8.ValidString(relative) {
		return "", false
	}
	parts := []string{}
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		switch part {
		case "..":
			return "", false
		case "", ".":
			continue
		default:
			parts = append(parts, part)
		}
	}
	return joinCapturedProductPath(root, strings.Join(parts, string(filepath.Separator))), true
}
