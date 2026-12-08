package designhall

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

// This is source ART_SELECT's full enriched projection, with a fixed explicit
// column list for Scan. All values come from the actual artifact row and joins.
const artifactSelect = `SELECT
 a.id,a.project_id,a.workspace_id,a.studio,a.format,a.mime,a.title,a.status,
 a.head_version_id,v.seq,a.approved_version_id,a.tags_json,a.thumb_blob,a.meta_json,
 a.source_kind,a.source_id,a.created_by,a.created_by_kind,a.created_session_id,
 a.created_at,a.updated_at,
 (SELECT COALESCE(NULLIF(u.display_name,''),u.username) FROM users u WHERE u.id=a.created_by),
 v.author_id,v.author_kind,
 (SELECT COALESCE(NULLIF(u.display_name,''),u.username) FROM users u WHERE u.id=v.author_id),
 (SELECT group_concat(l.dst_id,char(10)) FROM design_links l WHERE l.src_artifact_id=a.id AND l.dst_kind='story'),
 (SELECT s.title FROM sessions s WHERE s.id=a.created_session_id)
 FROM design_artifacts a LEFT JOIN design_versions v ON v.id=a.head_version_id`

// Generic Value corruption falls back, but valid scalar/null/array values do
// not. Shared validation retains Rust's JSON acceptance and Value formatting.
func jsonOr(raw string, fallback json.RawMessage) json.RawMessage {
	value, err := orderedjson.Decode([]byte(raw))
	if err != nil {
		return append(json.RawMessage(nil), fallback...)
	}
	encoded, err := orderedjson.Marshal(value)
	if err != nil {
		return append(json.RawMessage(nil), fallback...)
	}
	return encoded
}

func tagsOrEmpty(raw string) []string {
	empty := []string{}
	if _, err := serdejson.ParseValue([]byte(raw)); err != nil {
		return empty
	}
	// Source deserializes Vec<String>: a single null or non-string element
	// invalidates the whole column rather than retaining partially read tags.
	var elements []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &elements); err != nil || elements == nil {
		return empty
	}
	tags := make([]string, 0, len(elements))
	for _, element := range elements {
		var value string
		if len(element) == 0 || element[0] != '"' || json.Unmarshal(element, &value) != nil {
			return empty
		}
		tags = append(tags, value)
	}
	return tags
}

func splitIDs(joined *string) []string {
	ids := []string{}
	if joined != nil {
		for _, id := range strings.Split(*joined, "\n") {
			if id != "" {
				ids = append(ids, id)
			}
		}
	}
	sort.Strings(ids)
	out := ids[:0]
	for _, id := range ids {
		if len(out) == 0 || out[len(out)-1] != id {
			out = append(out, id)
		}
	}
	return out
}

func scanArtifact(row rowScanner) (*DesignArtifact, error) {
	var a DesignArtifact
	var tags, meta, created, updated string
	var headSeq nullableI64Projection
	var creatorName, lastEditorID, lastEditorKind, lastEditorName, joined, sessionTitle nullableTextProjection
	err := row.Scan(
		&a.ID, &a.ProjectID, &a.WorkspaceID, &a.Studio, &a.Format, &a.Mime, &a.Title, &a.Status,
		&a.HeadVersionID, &headSeq, &a.ApprovedVersionID, &tags, &a.ThumbBlob, &meta,
		&a.SourceKind, &a.SourceID, &a.CreatedBy, &a.CreatedByKind, &a.CreatedSessionID,
		&created, &updated, &creatorName, &lastEditorID, &lastEditorKind, &lastEditorName,
		&joined, &sessionTitle,
	)
	if err != nil {
		return nil, err
	}
	a.Tags = tagsOrEmpty(tags)
	a.Meta = jsonOr(meta, json.RawMessage(`{}`))
	a.CreatedAt, err = timestamp(created)
	if err != nil {
		return nil, err
	}
	a.UpdatedAt, err = timestamp(updated)
	if err != nil {
		return nil, err
	}
	a.HeadSeq = headSeq.value
	a.CreatedByName = creatorName.value
	a.LastEditorID = lastEditorID.value
	a.LastEditorKind = lastEditorKind.value
	a.LastEditorName = lastEditorName.value
	a.CreatedSessionTitle = sessionTitle.value
	a.StoryIDs = splitIDs(joined.value)
	return &a, nil
}

func (s *Store) GetArtifact(ctx context.Context, id string) (*DesignArtifact, error) {
	a, err := scanArtifact(s.pool.Reader.QueryRowContext(ctx, artifactSelect+` WHERE a.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		var ce core.Error
		if errors.As(err, &ce) {
			return nil, err
		}
		return nil, databaseError("design.artifact.get", err)
	}
	return a, nil
}

func (s *Store) RequireArtifact(ctx context.Context, id string) (DesignArtifact, error) {
	a, err := s.GetArtifact(ctx, id)
	if err != nil {
		return DesignArtifact{}, err
	}
	if a == nil {
		return DesignArtifact{}, core.Error{Kind: core.NotFound, Detail: "design artifact " + id}
	}
	return *a, nil
}
