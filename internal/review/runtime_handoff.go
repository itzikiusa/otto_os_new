package review

import (
	"context"
	"fmt"
	"log/slog"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/sessioninput"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"strings"
	"time"
)

type HandoffRequest struct {
	Provider   string    `json:"provider"`
	CommentIDs *[]string `json:"comment_ids"`
}

func HandoffPrompt(comments []Comment, ids *[]string) (string, error) {
	selected := []Comment{}
	for _, comment := range comments {
		include := comment.State != CommentDeclined
		if ids != nil {
			include = false
			for _, id := range *ids {
				if id == comment.ID {
					include = true
					break
				}
			}
		}
		if include {
			selected = append(selected, comment)
		}
	}
	if len(selected) == 0 {
		return "", core.Error{Kind: core.Invalid, Detail: "no findings to hand off (all declined or list is empty)"}
	}
	var prompt strings.Builder
	prompt.WriteString("A code review of the changes in this repository found the following issues. Please review each and fix the ones that are valid, then summarize what you changed:\n\n")
	for _, comment := range selected {
		loc := "(general)"
		if comment.Path != nil {
			loc = *comment.Path
			if comment.Line != nil {
				loc = fmt.Sprintf("%s:%d", loc, *comment.Line)
			}
		}
		fmt.Fprintf(&prompt, "- %s [%s] %s\n", loc, comment.Severity, comment.Body)
	}
	return prompt.String(), nil
}

// Handoff leaves the created session with its person owner. Only the delayed
// input is runtime-owned and joined at Close, as distinct from review workers.
func (r *Runtime) Handoff(ctx context.Context, user identity.User, id string, request HandoffRequest, bearer string) (sessionmodel.Session, error) {
	if e := r.admit(); e != nil {
		return sessionmodel.Session{}, e
	}
	launched := false
	defer func() {
		if !launched {
			r.tasks.Done()
		}
	}()
	setup, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	defer cancel()
	row, e := r.o.Reviews.GetReview(setup, id)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	repo, e := r.gitHost.GetRepo(setup, row.RepoID)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	ws, e := r.o.Workspaces.Get(setup, repo.WorkspaceID)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	prompt, e := HandoffPrompt(row.Comments, request.CommentIDs)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	title := "Fix review findings"
	session, e := r.o.Manager.Create(setup, ws, user.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &request.Provider, Title: &title, CWD: &repo.Path}, nil)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	launched = true
	owned := auth.CarryRequestCredential(ctx, r.ctx)
	go func() {
		defer r.tasks.Done()
		if e := sessioninput.DelayInput(owned, r.o.Reviews.store, r.o.Manager, user.ID, session.ID, bearer, prompt, 1500*time.Millisecond); e != nil {
			slog.Warn("delayed session input denied or failed", "session", session.ID, "error", e)
		}
	}()
	return session, nil
}
