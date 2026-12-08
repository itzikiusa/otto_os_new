package designhall

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/canvas"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"path/filepath"
	"strings"
	"syscall"
)

const SourceAttachment = "product_attachment"
const SourceScene = "canvas_scene"
const AttachRoot = "product/attachments"
const maxImportErrors = 50

// ImportReport mirrors the source startup/on-demand legacy importer. Per-row
// errors are bounded diagnostics; a table/index query failure remains fatal.
type ImportReport struct {
	AttachmentsScanned int      `json:"attachments_scanned"`
	ScenesScanned      int      `json:"scenes_scanned"`
	Created            int      `json:"created"`
	Synced             int      `json:"synced"`
	Unchanged          int      `json:"unchanged"`
	Skipped            int      `json:"skipped"`
	LinksCreated       int      `json:"links_created"`
	Errors             []string `json:"errors"`
}

// A process-wide gate matches source import_lock; cancellation must not leave
// a waiter holding a worker or lock. No source rows/files are ever modified.
var legacyImportGate = make(chan struct{}, 1)

func IsDesignAttachment(kind, mime string) bool {
	return kind == "design" || kind == "mockup" || strings.HasPrefix(mime, "image/") || mime == "model/gltf-binary" || mime == "model/gltf+json"
}
func TitleFromFilename(name string) string {
	// Rust Path::file_stem treats dotfiles as a whole name and trailing dot as
	// an empty extension; Unix separators are the inherited source semantics.
	path := strings.TrimRight(name, "/")
	for strings.HasSuffix(path, "/.") {
		path = strings.TrimRight(strings.TrimSuffix(path, "/."), "/")
	}
	base := path
	if at := strings.LastIndexByte(path, '/'); at >= 0 {
		base = path[at+1:]
	}
	stem := base
	if base == "." || base == ".." || base == "" {
		stem = name
	} else if at := strings.LastIndexByte(base, '.'); at > 0 {
		stem = base[:at]
	}
	stem = strings.TrimSpace(stem)
	if stem == "" {
		stem = name
	}
	if strings.TrimSpace(stem) == "" {
		return "Untitled"
	}
	return stem
}
func importError(r *ImportReport, msg string) {
	slog.Warn("design import: " + msg)
	if len(r.Errors) < maxImportErrors {
		r.Errors = append(r.Errors, msg)
	}
}
func importJSON(v any) json.RawMessage { b, _ := orderedjson.Marshal(v); return b }
func importObject(values ...any) *orderedjson.Object {
	o := orderedjson.New()
	for i := 0; i < len(values); i += 2 {
		o.Set(values[i].(string), values[i+1])
	}
	return o
}
func importMeta(a DesignArtifact) any { v, _ := orderedjson.Decode(a.Meta); return v }
func importStampMatches(a DesignArtifact, updated string, scene bool) bool {
	v := get(importMeta(a), "imported_from")
	stamp, ok := get(v, "source_updated_at").(string)
	return ok && stamp == updated && (!scene || get(v, "portable_images") == true)
}
func importSHAMatches(a DesignArtifact, sha string) bool {
	v, ok := get(get(importMeta(a), "imported_from"), "source_sha256").(string)
	return ok && v == sha
}
func parseImportTime(raw string) *chronotime.Time {
	t, e := chronotime.ParseRFC3339(raw)
	if e != nil {
		return nil
	}
	return &t
}

// readImportAttachment follows the original lexical data-dir boundary then
// canonical attachment-root containment. Symlinks within that root are valid.
func (s *Service) readImportAttachment(storage string) ([]byte, error) {
	if filepath.IsAbs(storage) || strings.ContainsRune(storage, 0) {
		return nil, errors.New("path escapes the data dir")
	}
	for _, part := range strings.Split(storage, "/") {
		if part == ".." {
			return nil, errors.New("path escapes the data dir")
		}
	}
	canon, e := filepath.EvalSymlinks(filepath.Join(s.dataDir, storage))
	if e != nil {
		return nil, importIOError("file unavailable", e)
	}
	root, e := filepath.EvalSymlinks(filepath.Join(s.dataDir, AttachRoot))
	if e != nil {
		return nil, importIOError("attachments root unavailable", e)
	}
	rel, e := filepath.Rel(root, canon)
	if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, errors.New("path is outside the attachments root")
	}
	md, e := os.Stat(canon)
	if e != nil {
		return nil, importIOError("stat", e)
	}
	if md.Size() > MaxContentBytes {
		return nil, fmt.Errorf("file is %d bytes (over the design cap)", md.Size())
	}
	b, e := os.ReadFile(canon)
	if e != nil {
		return nil, importIOError("read", e)
	}
	return b, nil
}
func (s *Service) stampImportSource(ctx context.Context, a DesignArtifact, updated, sha string) error {
	guard, e := s.lockPublication(ctx, a.ID)
	if e != nil {
		return e
	}
	defer guard.Release()
	// Reload inside the publication boundary, preserving acknowledged human
	// metadata, nested imported_from keys, approval and thumbnail updates.
	next, e := s.store.RequireArtifact(ctx, a.ID)
	if e != nil {
		return e
	}
	meta := obj(importMeta(next))
	if meta == nil {
		meta = orderedjson.New()
	}
	source := obj(get(meta, "imported_from"))
	if source == nil {
		source = orderedjson.New()
	}
	source.Set("source_updated_at", updated)
	source.Set("source_sha256", sha)
	if a.SourceKind != nil && *a.SourceKind == SourceScene {
		source.Set("portable_images", true)
	}
	meta.Set("imported_from", source)
	next.Meta = importJSON(meta)
	_, e = s.store.WriteArtifactMeta(ctx, next)
	return e
}
func (s *Service) syncImportVersion(ctx context.Context, a DesignArtifact, b []byte, kind, id, message string) error {
	_, e := s.CommitBytes(ctx, a, b, SaveOptions{Kind: "sync", Author: SystemAuthor("import"), Message: message, Provenance: importJSON(importObject("imported_from", importObject("kind", kind, "id", id))), Validate: false, Change: "content"})
	return e
}

// Import mirrors legacy attachments and portable Canvas scenes into the same
// actual graph/blob services. Changed sources append sync versions; unchanged
// stamps skip content IO. Missing sources never delete mirrors or old versions.
func (s *Service) Import(ctx context.Context) (ImportReport, error) {
	r := ImportReport{Errors: []string{}}
	select {
	case legacyImportGate <- struct{}{}:
		defer func() { <-legacyImportGate }()
	case <-ctx.Done():
		return r, ctx.Err()
	}
	index, e := s.store.SourceIndex(ctx)
	if e != nil {
		return r, e
	}
	if e = s.importAttachments(ctx, index, &r); e != nil {
		return r, e
	}
	if e = s.importScenes(ctx, index, &r); e != nil {
		return r, e
	}
	return r, nil
}

type importAttachmentRow struct {
	id, story, workspace, filename, mime, path, kind, source, createdBy, createdAt, updatedAt string
	meta                                                                                      sql.NullString
}

func (s *Service) importAttachments(ctx context.Context, index map[SourceKey]DesignArtifact, r *ImportReport) error {
	rows, e := s.store.pool.Reader.QueryContext(ctx, `SELECT id,story_id,workspace_id,filename,mime,storage_path,kind,source,meta_json,created_by,created_at,updated_at FROM product_attachments ORDER BY created_at`)
	if e != nil {
		return databaseError("design import: list attachments", e)
	}
	list := []importAttachmentRow{}
	for rows.Next() {
		var a importAttachmentRow
		if e = rows.Scan(&a.id, &a.story, &a.workspace, &a.filename, &a.mime, &a.path, &a.kind, &a.source, &a.meta, &a.createdBy, &a.createdAt, &a.updatedAt); e != nil {
			rows.Close()
			return databaseError("design import: list attachments", e)
		}
		list = append(list, a)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return databaseError("design import: list attachments", e)
	}
	type derivation struct{ artifact, source string }
	derived := []derivation{}
	for _, row := range list {
		if !IsDesignAttachment(row.kind, row.mime) {
			continue
		}
		r.AttachmentsScanned++
		spec := SpecFromMIME(row.mime)
		if spec == nil {
			r.Skipped++
			continue
		}
		old, exists := index[SourceKey{SourceAttachment, row.id}]
		if exists && importStampMatches(old, row.updatedAt, false) {
			r.Unchanged++
			continue
		}
		b, e := s.readImportAttachment(row.path)
		if e != nil {
			importError(r, fmt.Sprintf("attachment %s: %v", row.id, e))
			r.Skipped++
			continue
		}
		sha := SHA256Hex(b)
		if exists {
			if !importSHAMatches(old, sha) {
				if e = s.syncImportVersion(ctx, old, b, SourceAttachment, row.id, "Synced from the product attachment"); e != nil {
					importError(r, fmt.Sprintf("attachment %s: sync failed: %v", row.id, e))
					continue
				}
				r.Synced++
			} else {
				r.Unchanged++
			}
			fresh, e := s.store.RequireArtifact(ctx, old.ID)
			if e != nil {
				return e
			}
			if e = s.stampImportSource(ctx, fresh, row.updatedAt, sha); e != nil {
				return e
			}
			continue
		}
		legacy, _ := orderedjson.Decode([]byte(row.meta.String))
		carried := orderedjson.New()
		for _, k := range []string{"group", "format", "derived_from", "session_id", "run_id"} {
			v := get(legacy, k)
			switch v.(type) {
			case string, json.Number, float64:
				carried.Set(k, v)
			}
		}
		tags := []string{}
		if group, ok := get(legacy, "group").(string); ok {
			tags = append(tags, group)
		}
		metadata := importObject("imported_from", importObject("kind", SourceAttachment, "id", row.id, "story_id", row.story, "filename", row.filename, "attachment_kind", row.kind, "source", row.source, "source_sha256", sha, "source_updated_at", row.updatedAt), "legacy_meta", carried)
		saved, e := s.CreateArtifact(ctx, CreateInput{WorkspaceID: row.workspace, Format: spec.Name, Title: TitleFromFilename(row.filename), Tags: tags, Meta: importJSON(metadata), Content: b, StoryID: &row.story, CreatedBy: row.createdBy, Author: SystemAuthor("import"), Message: ptr("Imported from a product story attachment"), Source: &SourceKey{SourceAttachment, row.id}, CreatedAt: parseImportTime(row.createdAt), VersionKind: ptr("import"), Validate: false})
		if e != nil {
			var ce core.Error
			if errors.As(e, &ce) && ce.Kind == core.Conflict {
				r.Unchanged++
			} else {
				importError(r, fmt.Sprintf("attachment %s: %v", row.id, e))
			}
			continue
		}
		r.Created++
		if ids, e := s.store.StoryIDsFor(ctx, saved.Artifact.ID); e == nil {
			r.LinksCreated += len(ids)
		}
		if id, ok := get(legacy, "derived_from").(string); ok {
			derived = append(derived, derivation{saved.Artifact.ID, id})
		}
	}
	for _, d := range derived {
		src, e := s.store.FindBySource(ctx, SourceAttachment, d.source)
		if e != nil {
			return e
		}
		if src == nil {
			continue
		}
		_, e = s.store.InsertLink(ctx, NewLink{SrcArtifactID: d.artifact, DstKind: "artifact", DstID: src.ID, Rel: "derived_from", Policy: "pinned", PinnedVersionID: src.HeadVersionID, Origin: "explicit", Meta: importJSON(importObject("imported_from", importObject("derived_from", d.source))), CreatedBy: "import"})
		if e == nil {
			r.LinksCreated++
		}
	}
	return nil
}
func (s *Service) importScenes(ctx context.Context, index map[SourceKey]DesignArtifact, r *ImportReport) error {
	rows, e := s.store.pool.Reader.QueryContext(ctx, `SELECT id,updated_at FROM canvas_scenes ORDER BY created_at`)
	if e != nil {
		return databaseError("design import: list canvas scenes", e)
	}
	type head struct{ id, stamp string }
	heads := []head{}
	for rows.Next() {
		var h head
		if e = rows.Scan(&h.id, &h.stamp); e != nil {
			rows.Close()
			return databaseError("design import: list canvas scenes", e)
		}
		heads = append(heads, h)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return databaseError("design import: list canvas scenes", e)
	}
	repo := canvas.NewRepo(s.store.pool)
	for _, h := range heads {
		r.ScenesScanned++
		old, exists := index[SourceKey{SourceScene, h.id}]
		if exists && importStampMatches(old, h.stamp, true) {
			r.Unchanged++
			continue
		}
		scene, e := repo.PortableScene(ctx, h.id)
		if e != nil {
			importError(r, fmt.Sprintf("canvas scene %s: %v", h.id, e))
			continue
		}
		if scene == nil {
			continue
		}
		updated := scene.UpdatedAt.RFC3339()
		b := []byte(scene.DocJSON)
		if len(b) > MaxContentBytes {
			importError(r, fmt.Sprintf("canvas scene %s: document over the design cap", h.id))
			r.Skipped++
			continue
		}
		sha := SHA256Hex(b)
		if exists {
			if !importSHAMatches(old, sha) {
				if e = s.syncImportVersion(ctx, old, b, SourceScene, h.id, "Synced from the Canvas scene"); e != nil {
					importError(r, fmt.Sprintf("canvas scene %s: sync failed: %v", h.id, e))
					continue
				}
				r.Synced++
			} else {
				r.Unchanged++
			}
			fresh, e := s.store.RequireArtifact(ctx, old.ID)
			if e != nil {
				return e
			}
			if e = s.stampImportSource(ctx, fresh, updated, sha); e != nil {
				return e
			}
			continue
		}
		doc, _ := orderedjson.Decode(b)
		format, ok := get(doc, "format").(string)
		if !ok {
			format, ok = get(doc, "type").(string)
		}
		if !ok {
			format = "mermaid"
		}
		metadata := importObject("imported_from", importObject("kind", SourceScene, "id", h.id, "story_id", scene.StoryID, "section", scene.Section, "canvas_format", format, "portable_images", true, "source_sha256", sha, "source_updated_at", updated))
		title := scene.Title
		if strings.TrimSpace(title) == "" {
			title = "Untitled board"
		}
		tags := []string{}
		if scene.Section != nil {
			tags = append(tags, *scene.Section)
		}
		saved, e := s.CreateArtifact(ctx, CreateInput{WorkspaceID: scene.WorkspaceID, Studio: ptr("whiteboard"), Format: "otto-canvas", Title: title, Tags: tags, Meta: importJSON(metadata), Content: b, StoryID: scene.StoryID, CreatedBy: scene.CreatedBy, Author: SystemAuthor("import"), Message: ptr("Imported from Canvas"), Source: &SourceKey{SourceScene, h.id}, CreatedAt: &scene.CreatedAt, VersionKind: ptr("import"), Validate: false})
		if e != nil {
			var ce core.Error
			if errors.As(e, &ce) && ce.Kind == core.Conflict {
				r.Unchanged++
			} else {
				importError(r, fmt.Sprintf("canvas scene %s: %v", h.id, e))
			}
			continue
		}
		r.Created++
		if ids, e := s.store.StoryIDsFor(ctx, saved.Artifact.ID); e == nil {
			r.LinksCreated += len(ids)
		}
	}
	return nil
}

// StartupImport is an explicit host lifecycle hook, never a self-started worker.
// FTS creation/backfill and legacy import are best effort, matching source boot.
// The composition root chooses whether and when this runs for its owned profile.
func (s *Service) StartupImport(ctx context.Context) {
	ids, e := s.store.AllArtifactIDs(ctx)
	hadRows := e == nil && len(ids) > 0
	var before int
	_ = s.store.pool.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name='design_search_fts'`).Scan(&before)
	if !s.store.EnsureFTS(ctx) {
		slog.Warn("design: FTS5 unavailable — design search falls back to LIKE")
	} else if before == 0 && hadRows {
		if ids, e = s.store.AllArtifactIDs(ctx); e == nil {
			for _, id := range ids {
				if a, e := s.store.GetArtifact(ctx, id); e == nil && a != nil {
					s.RefreshSearch(ctx, *a)
				}
			}
		}
	}
	r, e := s.Import(ctx)
	if e != nil {
		slog.Warn("design: legacy import failed", "error", e)
		return
	}
	slog.Info("design: legacy import done", "created", r.Created, "synced", r.Synced, "unchanged", r.Unchanged, "skipped", r.Skipped, "errors", len(r.Errors))
}

// The source wraps std::io::Error's display, which contains errno but not the
// canonicalized private filename. Go PathError/LinkError add that filename.
func importIOError(prefix string, failure error) error {
	var number syscall.Errno
	if !errors.As(failure, &number) && failure.Error() == "EvalSymlinks: too many links" {
		number = syscall.ELOOP
	}
	detail := failure.Error()
	if number != 0 {
		detail = number.Error()
		if detail != "" {
			detail = strings.ToUpper(detail[:1]) + detail[1:]
		}
		detail = fmt.Sprintf("%s (os error %d)", detail, number)
	}
	return errors.New(prefix + ": " + detail)
}
