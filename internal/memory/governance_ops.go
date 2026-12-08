package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"strconv"
	"strings"
)

type MergeRequest struct {
	IDs   []string `json:"ids"`
	Title string   `json:"title"`
	Body  string   `json:"body"`
}
type MergeResponse struct {
	Memory Memory `json:"memory"`
}
type SplitPart struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}
type SplitRequest struct {
	Parts []SplitPart `json:"parts"`
}
type SplitResponse struct {
	Memories []Memory `json:"memories"`
}
type ImportRequest struct {
	Kind    string  `json:"kind"`
	Content string  `json:"content"`
	Label   *string `json:"label"`
}
type ImportResponse struct {
	Imported uint64 `json:"imported"`
	ImportID string `json:"import_id"`
}
type GovernedImport struct {
	ID          string   `json:"id"`
	WorkspaceID string   `json:"workspace_id"`
	Kind        string   `json:"kind"`
	Label       string   `json:"label"`
	MemoryIDs   []string `json:"memory_ids"`
	ImportedBy  string   `json:"imported_by"`
	ImportedAt  string   `json:"imported_at"`
	RevertedAt  *string  `json:"reverted_at"`
}

func (s *Service) Merge(ctx context.Context, ws, by string, req MergeRequest) (Memory, error) {
	ids := make([]string, 0, len(req.IDs))
	seen := map[string]bool{}
	for _, id := range req.IDs {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) < 2 {
		return Memory{}, core.Error{Kind: core.Invalid, Detail: "merge requires at least 2 source memories"}
	}
	first, e := s.getLocal(ctx, ws, ids[0])
	if e != nil {
		return Memory{}, e
	}
	visibility := first.Visibility
	for _, id := range ids[1:] {
		m, e := s.getLocal(ctx, ws, id)
		if e != nil {
			return Memory{}, e
		}
		if m.Visibility != "shared" {
			visibility = "private"
		}
	}
	confidence, salience := first.Confidence, first.Salience
	n := NewMemory{Collection: first.Collection, RecordType: "item", Scope: first.Scope, StoryID: first.StoryID, Kind: first.Kind, Title: req.Title, Body: req.Body, Entities: []string{}, Tags: []string{}, SourceKind: "manual", Refs: []MemoryRef{}, Confidence: &confidence, Salience: &salience, Visibility: visibility}
	created, e := s.Save(ctx, ws, by, []NewMemory{n})
	if e != nil {
		return Memory{}, e
	}
	id := created[0].ID
	prov, _ := governanceProvenance("merge", orderedjson.Entry{Key: "source_ids", Value: ids})
	now := chronotime.Now().RFC3339()
	e = s.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, `UPDATE memories SET provenance_json=?,updated_at=? WHERE id=? AND workspace_id=?`, string(prov), now, id, ws); e != nil {
			return dbError("memory.record_merge.provenance", e)
		}
		for _, source := range ids {
			if source == id {
				continue
			}
			if _, e := tx.ExecContext(ctx, `UPDATE memories SET active=0,state='contradicted',superseded_by=?,updated_at=? WHERE id=? AND workspace_id=?`, id, now, source, ws); e != nil {
				return dbError("memory.record_merge.source", e)
			}
		}
		return nil
	})
	if e != nil {
		return Memory{}, e
	}
	return s.getLocal(ctx, ws, id)
}
func (s *Service) Split(ctx context.Context, ws, by, id string, req SplitRequest) (SplitResponse, error) {
	if len(req.Parts) < 2 {
		return SplitResponse{}, core.Error{Kind: core.Invalid, Detail: "split requires at least 2 parts"}
	}
	if len(req.Parts) > 100 {
		return SplitResponse{}, core.Error{Kind: core.Invalid, Detail: "split supports at most 100 parts"}
	}
	parent, e := s.getLocal(ctx, ws, id)
	if e != nil {
		return SplitResponse{}, e
	}
	hash := ContentHash(parent.Body)
	seen := map[string]bool{}
	for i, p := range req.Parts {
		h := ContentHash(p.Body)
		if h == hash {
			return SplitResponse{}, core.Error{Kind: core.Invalid, Detail: splitIndexError(i, "equals the parent memory")}
		}
		if seen[h] {
			return SplitResponse{}, core.Error{Kind: core.Invalid, Detail: splitIndexError(i, "duplicates an earlier part")}
		}
		seen[h] = true
	}
	confidence, salience := parent.Confidence, parent.Salience
	items := make([]NewMemory, 0, len(req.Parts))
	for _, p := range req.Parts {
		items = append(items, NewMemory{Collection: parent.Collection, RecordType: "item", Scope: parent.Scope, StoryID: parent.StoryID, Kind: parent.Kind, Title: p.Title, Body: p.Body, Entities: []string{}, Tags: []string{}, SourceKind: "manual", Refs: []MemoryRef{}, Confidence: &confidence, Salience: &salience, Visibility: parent.Visibility})
	}
	children, e := s.Save(ctx, ws, by, items)
	if e != nil {
		return SplitResponse{}, e
	}
	if len(children) == 0 {
		return SplitResponse{}, core.Error{Kind: core.Invalid, Detail: "a split part may not equal the parent memory"}
	}
	prov, _ := governanceProvenance("split", orderedjson.Entry{Key: "parent_id", Value: id})
	now := chronotime.Now().RFC3339()
	e = s.store.WithWrite(ctx, func(tx *sql.Tx) error {
		for _, m := range children {
			if m.ID == id {
				return core.Error{Kind: core.Invalid, Detail: "a split part may not equal the parent memory"}
			}
		}
		for _, m := range children {
			if _, e := tx.ExecContext(ctx, `UPDATE memories SET provenance_json=?,updated_at=? WHERE id=? AND workspace_id=?`, string(prov), now, m.ID, ws); e != nil {
				return dbError("memory.record_split.child", e)
			}
		}
		_, e := tx.ExecContext(ctx, `UPDATE memories SET active=0,state='contradicted',superseded_by=?,updated_at=? WHERE id=? AND workspace_id=?`, children[0].ID, now, id, ws)
		if e != nil {
			return dbError("memory.record_split.parent", e)
		}
		return nil
	})
	if e != nil {
		return SplitResponse{}, e
	}
	out := SplitResponse{Memories: make([]Memory, 0, len(children))}
	for _, m := range children {
		v, e := s.getLocal(ctx, ws, m.ID)
		if e != nil {
			return SplitResponse{}, e
		}
		out.Memories = append(out.Memories, v)
	}
	return out, nil
}
func splitIndexError(i int, detail string) string {
	return "split part " + strconv.Itoa(i+1) + " " + detail
}
func (s *Service) ImportGoverned(ctx context.Context, ws, by string, req ImportRequest) (ImportResponse, error) {
	label := req.Kind
	if req.Label != nil {
		label = *req.Label
	}
	parsed := parseGovernanceFile(req.Kind, req.Content)
	if len(parsed) == 0 {
		return ImportResponse{ImportID: core.NewID()}, nil
	}
	saved, e := s.SaveDetailed(ctx, ws, by, parsed)
	if e != nil {
		return ImportResponse{}, e
	}
	ids := make([]string, 0, len(saved))
	for _, m := range saved {
		if m.Outcome.IsNew() {
			ids = append(ids, m.Memory.ID)
		}
	}
	prov, _ := governanceProvenance("import", orderedjson.Entry{Key: "kind", Value: req.Kind}, orderedjson.Entry{Key: "label", Value: label})
	for _, id := range ids {
		_, _ = s.SetState(ctx, ws, id, "suggested")
		_, _ = s.store.Writer.ExecContext(ctx, `UPDATE memories SET provenance_json=? WHERE id=? AND workspace_id=?`, string(prov), id, ws)
	}
	id := core.NewID()
	now := chronotime.Now().RFC3339()
	raw, _ := orderedjson.Marshal(ids)
	if _, e = s.store.Writer.ExecContext(ctx, `INSERT INTO governed_imports(id,workspace_id,kind,label,memory_ids_json,imported_by,imported_at)VALUES(?,?,?,?,?,?,?)`, id, ws, req.Kind, label, string(raw), by, now); e != nil {
		return ImportResponse{}, dbError("governed_import.create", e)
	}
	return ImportResponse{Imported: uint64(len(ids)), ImportID: id}, nil
}
func (s *Service) ListGovernedImports(ctx context.Context, ws string) ([]GovernedImport, error) {
	rows, e := s.store.Reader.QueryContext(ctx, `SELECT id,workspace_id,kind,label,memory_ids_json,imported_by,imported_at,reverted_at FROM governed_imports WHERE workspace_id=? ORDER BY imported_at DESC`, ws)
	if e != nil {
		return nil, dbError("governed_import.list", e)
	}
	defer rows.Close()
	out := []GovernedImport{}
	for rows.Next() {
		var g GovernedImport
		var raw string
		if e = rows.Scan(&g.ID, &g.WorkspaceID, &g.Kind, &g.Label, &raw, &g.ImportedBy, &g.ImportedAt, &g.RevertedAt); e != nil {
			return nil, dbError("governed_import.list", e)
		}
		g.MemoryIDs = []string{}
		if e = json.Unmarshal([]byte(raw), &g.MemoryIDs); e != nil || g.MemoryIDs == nil {
			g.MemoryIDs = []string{}
		}
		out = append(out, g)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("governed_import.list", e)
	}
	return out, nil
}
func parseGovernanceFile(kind, content string) []NewMemory {
	k := "learning"
	switch kind {
	case "agents-md", "claude-md":
		k = "fact"
	case "cursorrules":
		k = "constraint"
	}
	title := "Overview"
	lines := governanceLines(content)
	for _, line := range lines {
		if strings.HasPrefix(line, "# ") {
			title = strings.TrimSpace(strings.TrimLeft(line, "#"))
			break
		}
	}
	out := []NewMemory{}
	var body strings.Builder
	confidence, salience := float32(.9), float32(.7)
	appendSection := func(sectionTitle, sectionBody string) {
		v := strings.TrimSpace(sectionBody)
		if v != "" {
			out = append(out, NewMemory{Collection: "platform-map", RecordType: "item", Scope: Workspace, Kind: k, Title: sectionTitle, Body: v, Entities: []string{}, Tags: []string{kind}, SourceKind: "manual", Refs: []MemoryRef{}, Confidence: &confidence, Salience: &salience, Visibility: "shared"})
		}
	}
	flush := func() { appendSection(title, body.String()); body.Reset() }
	for _, line := range lines {
		if strings.HasPrefix(line, "## ") {
			flush()
			title = strings.TrimSpace(strings.TrimPrefix(line, "## "))
		} else {
			body.WriteString(line)
			body.WriteByte('\n')
		}
	}
	flush()
	if len(out) == 0 {
		appendSection("Governance rules", content)
	}
	return out
}
func governanceLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for i := range lines {
		if i < len(lines)-1 || strings.HasSuffix(s, "\n") {
			lines[i] = strings.TrimSuffix(lines[i], "\r")
		}
	}
	return lines
}

func governanceProvenance(operation string, entries ...orderedjson.Entry) ([]byte, error) {
	value := orderedjson.New()
	value.Set("op", operation)
	for _, entry := range entries {
		value.Set(entry.Key, entry.Value)
	}
	return orderedjson.Marshal(value)
}
