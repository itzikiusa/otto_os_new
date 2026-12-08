package product

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"strings"
)

type versionPublication struct{ URL, Ref string }

// PublishVersion uses the same detached owner and per-story publication lock
// as the other source publications. Service.Close joins accepted remote/local
// commit work even when the HTTP caller has gone away.
func (s *Service) PublishVersion(ctx context.Context, id, by string) (string, string, error) {
	result, err := completePublication(ctx, s, "publish_version", false, func(owned context.Context) (versionPublication, error) {
		version, e := s.repo.GetVersion(owned, id)
		if e != nil {
			return versionPublication{}, e
		}
		guard, e := publicationLocks.Lock(owned, version.StoryID)
		if e != nil {
			return versionPublication{}, e
		}
		defer guard.Close()
		return s.publishVersionLocked(owned, id, by)
	})
	return result.URL, result.Ref, err
}
func (s *Service) publishVersionLocked(ctx context.Context, id, by string) (versionPublication, error) {
	fail := func(e error) (versionPublication, error) { return versionPublication{}, e }
	version, err := s.repo.GetVersion(ctx, id)
	if err != nil {
		return fail(err)
	}
	story, err := s.repo.GetStory(ctx, version.StoryID)
	if err != nil {
		return fail(err)
	}
	account, err := s.issues.GetAccount(ctx, story.AccountID)
	if err != nil {
		return fail(err)
	}
	token, err := s.accountToken(account)
	if err != nil {
		return fail(err)
	}
	var raw *string
	switch story.SourceKind {
	case "jira":
		err = issues.NewTrackerForAccount(account, token).UpdateDescription(ctx, story.SourceKey, version.BodyMD)
	case "confluence":
		client, e := issues.ConfluenceForAccount(account, token)
		if e != nil {
			return fail(e)
		}
		page, e := client.GetPage(ctx, story.SourceKey)
		if e != nil {
			return fail(e)
		}
		base, e := s.repo.SyncedPageVersion(ctx, story.ID)
		if e != nil {
			return fail(e)
		}
		if base != nil && page.Version != *base {
			return fail(core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("the Confluence page changed since Otto last synced it (version %d → %d); refresh the story, review the changes, then publish again", *base, page.Version)})
		}
		if lossy := issues.StorageLossyElements(page.BodyStorage); len(lossy) > 0 {
			return fail(core.Error{Kind: core.Conflict, Detail: "publishing would remove content Otto can't round-trip from the Confluence page (" + strings.Join(lossy, ", ") + "); edit the page in Confluence instead"})
		}
		storage, e := issues.MarkdownToStorage(version.BodyMD)
		if e != nil {
			return fail(e)
		}
		updated, e := client.UpdatePage(ctx, story.SourceKey, page.Title, storage, page.Version)
		if e != nil {
			return fail(e)
		}
		encoded, e := json.Marshal(struct {
			Version int64 `json:"version"`
		}{updated.Version})
		if e == nil {
			text := string(encoded)
			raw = &text
		}
	default:
		return fail(invalid("publish_version: unsupported source_kind: " + story.SourceKind))
	}
	if err != nil {
		return fail(err)
	}
	if _, err = s.repo.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "published", Title: version.Title, BodyMD: version.BodyMD, RawJSON: raw, ChangeNotes: version.ChangeNotes, CreatedBy: by}); err != nil {
		return fail(err)
	}
	if _, err = s.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "publish", Kind: "published", Summary: fmt.Sprintf("Published version '%s' to %s %s", version.Title, story.SourceKind, story.SourceKey), ActorID: &by}); err != nil {
		return fail(err)
	}
	return versionPublication{story.URL, story.SourceKey}, nil
}
