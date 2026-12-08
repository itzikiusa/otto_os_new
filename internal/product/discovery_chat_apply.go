package product

import (
	"context"
	"strings"

	"otto/internal/auth"
	"otto/internal/canvas"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/productrepo"
)

// ApplyAction is invoked only by the explicit human apply endpoint. Sending a
// message and parsing proposed actions never calls it. Sequential writes retain
// source partial completion when a later question/note fails.
func (d *DiscoveryChat) ApplyAction(ctx context.Context, user identity.User, id string, raw []byte) (DiscoveryApplyResult, error) {
	out := DiscoveryApplyResult{CreatedQuestionIDs: []string{}, CreatedNoteIDs: []string{}}
	chat, e := d.chat(ctx, user, id, auth.Editor)
	if e != nil {
		return out, e
	}
	action, e := orderedjson.Decode(raw)
	if e != nil {
		return out, e
	}
	kind := discoveryStringOr(discoveryValueGet(action, "type"), "")
	switch kind {
	case "apply_draft":
		body := discoveryStringOr(discoveryValueGet(action, "body_md"), "")
		title := discoveryStringOr(discoveryValueGet(action, "title"), "")
		if strings.TrimSpace(title) == "" {
			story, e := d.repo().GetStory(ctx, chat.StoryID)
			if e != nil {
				return out, e
			}
			title = story.Title
		}
		if _, e = d.options.Runtime.options.Service.UpdateDraftBody(ctx, chat.StoryID, title, body, user.ID); e != nil {
			return out, e
		}
		out.StoryUpdated = true
	case "add_questions":
		if questions, ok := discoveryValueGet(action, "questions").([]any); ok {
			for _, q := range questions {
				text := discoveryStringOr(discoveryValueGet(q, "text"), "")
				if strings.TrimSpace(text) == "" {
					continue
				}
				created, e := d.repo().CreateQuestion(ctx, productrepo.NewQuestion{StoryID: chat.StoryID, Text: text, Rationale: discoveryStringOr(discoveryValueGet(q, "rationale"), ""), Category: discoveryStringOr(discoveryValueGet(q, "category"), "other"), CreatedBy: user.ID})
				if e != nil {
					return out, e
				}
				out.CreatedQuestionIDs = append(out.CreatedQuestionIDs, created.ID)
			}
		}
	case "add_notes":
		if notes, ok := discoveryValueGet(action, "notes").([]any); ok {
			for _, n := range notes {
				body := discoveryStringOr(discoveryValueGet(n, "body"), "")
				if strings.TrimSpace(body) == "" {
					continue
				}
				section := "discovery"
				created, e := d.repo().CreateNote(ctx, productrepo.NewNote{StoryID: chat.StoryID, Section: &section, Body: body, AuthorID: user.ID})
				if e != nil {
					return out, e
				}
				out.CreatedNoteIDs = append(out.CreatedNoteIDs, created.ID)
			}
		}
	case "create_canvas":
		title := discoveryStringOr(discoveryValueGet(action, "title"), "Discovery diagram")
		doc, e := orderedjson.Marshal(discoveryCanvasDoc(action, title))
		if e != nil {
			return out, e
		}
		created, e := d.options.Canvas.Create(ctx, canvas.NewScene{WorkspaceID: chat.WorkspaceID, StoryID: &chat.StoryID, Title: title, DocJSON: string(doc), Provider: "claude", CreatedBy: user.ID})
		if e != nil {
			return out, e
		}
		out.CanvasID = &created.ID
	default:
		return out, core.Error{Kind: core.Invalid, Detail: "unknown discovery action type: " + kind}
	}
	return out, nil
}
