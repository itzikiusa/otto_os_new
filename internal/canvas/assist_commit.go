package canvas

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/orderedjson"
)

func commitAssistDoc(ctx context.Context, repo *Repo, scene Scene, current string, committed any, note *string) (any, error) {
	raw, e := orderedjson.Marshal(committed)
	if e != nil {
		return nil, e
	}
	text := string(raw)
	_, e = repo.Update(ctx, scene.ID, SceneUpdate{DocJSON: &text, ExpectUpdatedAt: &scene.UpdatedAt})
	if e == nil {
		return committed, nil
	}
	var domain core.Error
	if !errors.As(e, &domain) || domain.Kind != core.Conflict {
		return nil, e
	}
	fresh, e := repo.Get(ctx, scene.ID)
	if e != nil {
		return nil, e
	}
	if fresh == nil {
		return nil, core.Error{Kind: core.NotFound, Detail: "canvas scene"}
	}
	freshDoc, e := decodeCanvasDoc(fresh.DocJSON)
	if e != nil {
		return nil, e
	}
	format := docFormat(committed)
	freshSrc := currentSource(freshDoc, docFormat(freshDoc))
	if freshSrc == current && docFormat(freshDoc) == format {
		committed = buildDoc(freshDoc, format, currentSource(committed, format))
		raw, e = orderedjson.Marshal(committed)
		if e != nil {
			return nil, e
		}
		text = string(raw)
		if _, e = repo.Update(ctx, scene.ID, SceneUpdate{DocJSON: &text, ExpectUpdatedAt: &fresh.UpdatedAt}); e != nil {
			return nil, e
		}
	} else {
		committed = freshDoc
		kept := "Kept your manual edits saved during the turn; the agent's version was NOT applied. Re-run Ask AI to regenerate on top of your changes."
		if *note == "" {
			*note = kept
		} else {
			*note = kept + "\n\n" + *note
		}
	}
	return committed, nil
}
func rememberSession(ctx context.Context, repo *Repo, scene Scene, id string) {
	if scene.SessionID == nil || *scene.SessionID != id {
		_ = repo.SetSession(ctx, scene.ID, id)
	}
}
