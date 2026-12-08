package proof

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"path/filepath"
	"strings"
	"time"
)

type Blob struct {
	ID, ArtifactID, WorkspaceID, SHA256, MIME string
	SizeBytes                                 int64
	Data                                      []byte
	CreatedAt                                 string
}

func BytesSHA256(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }

// WithMediaDir is trusted host configuration, not a script/API job field. No
// default directory/profile discovery and no maintenance goroutine is started.
func (r *Repository) WithMediaDir(dir string) *Repository {
	return &Repository{store: r.store, mediaDir: dir}
}
func (r *Repository) MediaDir() string { return r.mediaDir }
func validMediaSHA(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	for _, c := range []byte(sha) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
func mediaPath(dir, sha string) string { return filepath.Join(dir, sha[:min(2, len(sha))], sha) }
func putMedia(dir, sha string, data []byte) error {
	if !validMediaSHA(sha) {
		return core.Error{Kind: core.Invalid, Detail: "bad media sha '" + sha + "'"}
	}
	path := mediaPath(dir, sha)
	if info, e := os.Stat(path); e == nil && info.Size() == int64(len(data)) {
		return nil
	}
	parent := filepath.Dir(path)
	if e := os.MkdirAll(parent, 0700); e != nil {
		return storageError("proof media write", e)
	}
	temporary := filepath.Join(parent, "."+sha+"."+core.NewID()+".tmp")
	success := false
	defer func() {
		if !success {
			os.Remove(temporary)
		}
	}()
	file, e := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return storageError("proof media write", e)
	}
	_, writeErr := file.Write(data)
	e = errors.Join(writeErr, file.Sync(), file.Close())
	if e != nil {
		return storageError("proof media write", e)
	}
	if e = os.Rename(temporary, path); e != nil {
		return storageError("proof media write", e)
	}
	directory, e := os.Open(parent)
	if e != nil {
		return storageError("proof media write", e)
	}
	e = errors.Join(directory.Sync(), directory.Close())
	if e != nil {
		return storageError("proof media write", e)
	}
	success = true
	return nil
}
func (r *Repository) AddBlob(ctx context.Context, artifact, workspace, sha, mime string, data []byte) (string, error) {
	stored := r.mediaDir != ""
	if stored {
		if e := ctx.Err(); e != nil {
			return "", e
		}
		if e := putMedia(r.mediaDir, sha, data); e != nil {
			return "", e
		}
	}
	inline := data
	if stored || inline == nil {
		inline = []byte{}
	}
	id := core.NewID()
	e := r.write(ctx, "add proof blob", "INSERT INTO proof_blobs(id,artifact_id,workspace_id,sha256,mime,size_bytes,data,created_at,stored) VALUES(?,?,?,?,?,?,?,?,?)", id, artifact, workspace, sha, mime, len(data), inline, chronotime.Now().RFC3339(), stored)
	return id, e
}
func (r *Repository) BlobForArtifact(ctx context.Context, artifact string) (*Blob, error) {
	var b Blob
	var stored int64
	e := r.store.Reader.QueryRowContext(ctx, "SELECT id,artifact_id,workspace_id,sha256,mime,size_bytes,data,created_at,stored FROM proof_blobs WHERE artifact_id=? ORDER BY created_at DESC LIMIT 1", artifact).Scan(&b.ID, &b.ArtifactID, &b.WorkspaceID, &b.SHA256, &b.MIME, &b.SizeBytes, &b.Data, &b.CreatedAt, &stored)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, storageError("get proof blob", e)
	}
	if stored != 0 {
		if r.mediaDir == "" {
			return nil, core.Error{Kind: core.Internal, Detail: "proof media is file-stored but no media dir is set"}
		}
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		b.Data, e = os.ReadFile(mediaPath(r.mediaDir, b.SHA256))
		if e != nil {
			return nil, core.Error{Kind: core.NotFound, Detail: "proof media file: " + e.Error()}
		}
	}
	return &b, nil
}
func (r *Repository) MigrateMediaBatch(ctx context.Context, after *string, limit uint32) (int, *string, error) {
	if r.mediaDir == "" {
		return 0, nil, nil
	}
	cursor := ""
	if after != nil {
		cursor = *after
	}
	limit = max(limit, 1)
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT id,sha256,data FROM proof_blobs WHERE stored=0 AND length(data)>0 AND id>? ORDER BY id LIMIT ?", cursor, limit)
	if e != nil {
		return 0, nil, storageError("list inline proof media", e)
	}
	type candidate struct {
		id, sha string
		data    []byte
	}
	candidates := []candidate{}
	for rows.Next() {
		var c candidate
		if e = rows.Scan(&c.id, &c.sha, &c.data); e != nil {
			rows.Close()
			return 0, nil, e
		}
		candidates = append(candidates, c)
	}
	e = errors.Join(rows.Err(), rows.Close())
	if e != nil {
		return 0, nil, e
	}
	moved := 0
	var last *string
	for _, c := range candidates {
		if e = ctx.Err(); e != nil {
			return moved, nil, e
		}
		id := c.id
		last = &id
		if BytesSHA256(c.data) != c.sha {
			continue
		}
		if e = putMedia(r.mediaDir, c.sha, c.data); e != nil {
			return moved, nil, e
		}
		back, e := os.ReadFile(mediaPath(r.mediaDir, c.sha))
		if e != nil {
			return moved, nil, storageError("media read-back", e)
		}
		if BytesSHA256(back) != c.sha {
			continue
		}
		if e = r.write(ctx, "mark proof media stored", "UPDATE proof_blobs SET stored=1,data=X'' WHERE id=? AND stored=0", c.id); e != nil {
			return moved, nil, e
		}
		moved++
	}
	if len(candidates) < int(limit) {
		last = nil
	}
	return moved, last, nil
}
func mediaCandidates(dir string, minAge time.Duration) []string {
	out := []string{}
	subs, _ := os.ReadDir(dir)
	now := time.Now()
	for _, sub := range subs {
		files, _ := os.ReadDir(filepath.Join(dir, sub.Name()))
		for _, f := range files {
			path := filepath.Join(dir, sub.Name(), f.Name())
			info, e := os.Stat(path)
			if e != nil || info.ModTime().After(now) || now.Sub(info.ModTime()) < minAge {
				continue
			}
			name := f.Name()
			if validMediaSHA(name) {
				out = append(out, name)
			} else if strings.HasSuffix(name, ".tmp") {
				os.Remove(path)
			}
		}
	}
	return out
}
func (r *Repository) GCMediaFiles(ctx context.Context, minAge time.Duration) (int, error) {
	if r.mediaDir == "" {
		return 0, nil
	}
	removed := 0
	for _, sha := range mediaCandidates(r.mediaDir, minAge) {
		var used int
		e := r.store.Reader.QueryRowContext(ctx, "SELECT 1 FROM proof_blobs WHERE sha256=? AND stored=1 LIMIT 1", sha).Scan(&used)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return removed, storageError("proof media ref check", e)
		}
		if errors.Is(e, sql.ErrNoRows) {
			if os.Remove(mediaPath(r.mediaDir, sha)) == nil {
				removed++
			}
		}
	}
	return removed, nil
}
func (r *Repository) MediaStoreSize() (uint64, uint64) {
	if r.mediaDir == "" {
		return 0, 0
	}
	var count, size uint64
	subs, _ := os.ReadDir(r.mediaDir)
	for _, sub := range subs {
		files, _ := os.ReadDir(filepath.Join(r.mediaDir, sub.Name()))
		for _, f := range files {
			info, e := os.Stat(filepath.Join(r.mediaDir, sub.Name(), f.Name()))
			if e == nil && info.Mode().IsRegular() {
				count++
				size += uint64(info.Size())
			}
		}
	}
	return count, size
}
func (s *Service) AttachMedia(ctx context.Context, pack Pack, kind ArtifactKind, title, mime string, data []byte, extra any, by string) (Artifact, error) {
	sha := BytesSHA256(data)
	patch := orderedMediaMetadata(mime, len(data), sha)
	metadata := mergeMetadata(extra, patch)
	art, e := s.repo.AddArtifact(ctx, pack.ID, pack.WorkspaceID, kind, title, nil, ArtifactInfo, metadata, by)
	if e != nil {
		return Artifact{}, e
	}
	if _, e = s.repo.AddBlob(ctx, art.ID, pack.WorkspaceID, sha, mime, data); e != nil {
		return Artifact{}, e
	}
	if e = s.repo.SetArtifactRef(ctx, art.ID, "blob:"+art.ID); e != nil {
		return Artifact{}, e
	}
	if _, e = s.RecomputeAndEmit(ctx, pack.ID); e != nil {
		return Artifact{}, e
	}
	return s.repo.GetArtifact(ctx, art.ID)
}

func orderedMediaMetadata(mime string, size int, sha string) *orderedjson.Object {
	v := orderedjson.New()
	v.Set("ref_kind", "blob")
	v.Set("mime", mime)
	v.Set("size_bytes", size)
	v.Set("sha256", sha)
	return v
}
