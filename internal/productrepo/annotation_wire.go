package productrepo

import "otto/internal/orderedjson"

// MarshalJSON preserves the source derived struct order and f64 scalar kinds.
// This is the existing repository model, not an alternate annotation DTO/DAO.
func (a MockupAnnotation) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	for _, entry := range []orderedjson.Entry{
		{Key: "id", Value: a.ID}, {Key: "attachment_id", Value: a.AttachmentID}, {Key: "story_id", Value: a.StoryID}, {Key: "workspace_id", Value: a.WorkspaceID},
		{Key: "x_pct", Value: a.XPct}, {Key: "y_pct", Value: a.YPct}, {Key: "body", Value: a.Body}, {Key: "resolved", Value: a.Resolved},
		{Key: "author_id", Value: a.AuthorID}, {Key: "created_at", Value: a.CreatedAt}, {Key: "updated_at", Value: a.UpdatedAt},
	} {
		o.Set(entry.Key, entry.Value)
	}
	return orderedjson.Marshal(o)
}
