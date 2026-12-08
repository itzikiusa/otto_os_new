// Package proofhttp ports the source Proof HTTP boundary with required host
// credential policy and concrete workspace-role checks.
package proofhttp

import (
	"fmt"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp/caller"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"strings"
)

type ArtifactView struct {
	proof.Artifact
	Preview   *string `json:"preview"`
	Truncated bool    `json:"truncated"`
}

func metadataString(a proof.Artifact, key string) string {
	s, _ := metadataOptionalString(a, key)
	return s
}
func metadataOptionalString(a proof.Artifact, key string) (string, bool) {
	var value any
	switch m := a.Metadata.(type) {
	case *orderedjson.Object:
		value, _ = m.Get(key)
	case map[string]any:
		value = m[key]
	}
	s, ok := value.(string)
	return s, ok
}
func artifactView(artifact proof.Artifact, fullLength int64) ArtifactView {
	view := ArtifactView{Artifact: artifact}
	ref, hasRef := metadataOptionalString(artifact, "ref_kind")
	if !hasRef {
		ref = "inline"
	}
	if ref == "inline" && artifact.ContentRef != nil {
		preview, truncated := proof.Preview(*artifact.ContentRef)
		view.ContentRef = &preview
		view.Preview = &preview
		view.Truncated = truncated || fullLength > int64(len(preview))
	}
	return view
}
func encodeCursor(c proof.PackCursor) string { return c.UpdatedAt + "|" + c.ID }
func decodeCursor(raw string) (proof.PackCursor, error) {
	updated, id, ok := strings.Cut(raw, "|")
	if !ok {
		return proof.PackCursor{}, core.Error{Kind: core.Invalid, Detail: "bad cursor"}
	}
	return proof.PackCursor{UpdatedAt: updated, ID: id}, nil
}
func parseWorkItems(raw string) ([]proof.WorkItemRef, error) {
	out := []proof.WorkItemRef{}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		kind, id, ok := strings.Cut(entry, ":")
		if !ok {
			return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("work_items entry %q is not kind:id", entry)}
		}
		if !proof.WorkItemKind(kind).Valid() {
			return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unknown work item kind '%s'", kind)}
		}
		if id == "" {
			return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("work_items entry %q has no id", entry)}
		}
		out = append(out, proof.WorkItemRef{Kind: kind, ID: id})
	}
	if len(out) > 1000 {
		return nil, core.Error{Kind: core.Invalid, Detail: "at most 1000 work_items per request"}
	}
	return out, nil
}
func requirePersonForCommands(context auth.Context, count int) error {
	if count == 0 || caller.IsHuman(context) {
		return nil
	}
	return core.Error{Kind: core.Forbidden, Detail: "a person signed in to Otto must do this — an agent session's, MCP or share credential cannot"}
}
