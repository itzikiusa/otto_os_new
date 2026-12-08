package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/adoption"
	"otto/internal/desktop/ownedchild"
	"otto/internal/secrets"
	"path/filepath"
	"time"
)

// prepareNativeContinuity is a Go-only copied-input preparation seam. It never
// reopens/replaces an existing Prepared generation or starts a daemon. The
// normal selected runner consumes its resulting exact receipt after this owner
// proved all decoder children and its temporary public UUID retired.
func prepareNativeContinuity(ctx context.Context, input adoption.Inputs, options nativeExportCaptureOptions) (prepared *adoption.Prepared, retained *nativeExportOwner, resultErr error) {
	if ctx == nil {
		return nil, nil, errors.New("native continuity preparation lifetime required")
	}
	if e := ctx.Err(); e != nil {
		return nil, nil, e
	}
	if !nativeExportSHA.MatchString(input.Generation) || input.SourceOrigin != "tauri://localhost" || input.TargetOrigin != "wails://wails" {
		return nil, nil, errors.New("native continuity requires explicit copied generation/origins")
	}
	if !filepath.IsAbs(input.Destination) {
		return nil, nil, errors.New("native continuity requires explicit new destination")
	}
	if _, e := os.Lstat(input.Destination); !os.IsNotExist(e) {
		return nil, nil, errors.New("native continuity refuses existing prepared destination")
	}
	for _, source := range []string{input.SourceProfile, input.NativeDirectory} {
		if e := nativeExportOwnedDirectory(source); e != nil {
			return nil, nil, e
		}
		if nativeExportInside(options.Workspace, source) || nativeExportInside(source, options.Workspace) {
			return nil, nil, errors.New("native continuity workspace overlaps copied source")
		}
	}
	if nativeExportInside(options.Workspace, input.Destination) || nativeExportInside(input.Destination, options.Workspace) {
		return nil, nil, errors.New("native continuity workspace overlaps selected destination")
	}
	// Raw WebKit inputs legitimately contain a durable WAL. Keep that marked
	// copied browser tree separate from generic inert desktop snapshots, which
	// intentionally reject WAL/SHM. Never delete/checkpoint source browser files.
	browserCopy := filepath.Dir(options.Origins)
	if !filepath.IsAbs(options.Origins) || filepath.Clean(options.Origins) != options.Origins {
		return nil, nil, errors.New("native continuity explicit inactive browser copy required")
	}
	if e := nativeExportOwnedDirectory(browserCopy); e != nil {
		return nil, nil, errors.New("native continuity explicit inactive browser copy required")
	}
	marker, e := nativeExportReadPrivate(ctx, filepath.Join(browserCopy, secrets.ValidationMarker), 65536)
	if e != nil || len(marker) == 0 {
		return nil, nil, errors.New("native continuity inactive browser copy marker required")
	}
	if nativeExportInside(options.Workspace, browserCopy) || nativeExportInside(browserCopy, options.Workspace) {
		return nil, nil, errors.New("native continuity workspace overlaps inactive browser copy")
	}
	scalar, e := nativeExportReadPrivate(ctx, input.Envelope.Path, 64*1024*1024)
	if e != nil {
		return nil, nil, e
	}
	if nativeExportDigest(scalar) != input.Envelope.SHA256 {
		return nil, nil, errors.New("native continuity scalar selection changed")
	}
	var envelope struct {
		Generation string          `json:"generation"`
		Version    int             `json:"version"`
		IndexedDB  json.RawMessage `json:"indexed_db"`
	}
	if json.Unmarshal(scalar, &envelope) != nil || envelope.Generation != input.Generation || envelope.IndexedDB != nil || (envelope.Version != 0 && envelope.Version != 1) {
		return nil, nil, errors.New("native continuity refuses replacement/downgrade of selected IDB archive")
	}
	// The normal copied-input caller derives its own finished executable. A
	// caller-supplied artifact is not native authority in the production flow.
	self, e := os.Executable()
	if e != nil {
		return nil, nil, e
	}
	self, e = filepath.EvalSymlinks(self)
	if e != nil {
		return nil, nil, e
	}
	options.Desktop, e = ownedchild.CaptureArtifact(ctx, self)
	if e != nil {
		return nil, nil, e
	}
	owner, snapshot, e := captureNativeIndexedDB(ctx, input.Generation, options)
	retained = owner
	// Return the concrete owner on every post-allocation error. Cleanup may fail;
	// callers must keep it (and its original executors), not return an error alone.
	defer func() {
		if resultErr != nil && retained != nil {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
			cleanupErr := retained.Close(cleanupCtx)
			cancel()
			resultErr = errors.Join(resultErr, cleanupErr)
		}
	}()
	if e != nil {
		return nil, retained, e
	}
	artifact, e := snapshot.envelope(scalar, input.Generation, input.SourceAPIOrigin, input.TargetAPIOrigin)
	if e != nil {
		return nil, retained, e
	}
	path := filepath.Join(owner.root, "canonical-envelope.json")
	if e = nativeExportWriteExclusive(path, artifact.EnvelopeJSON, 0600); e != nil {
		return nil, retained, e
	}
	input.Envelope = adoption.PinnedFile{Path: path, SHA256: artifact.EnvelopeSHA256}
	input.TypedPlanSHA256 = artifact.TypedPlanSHA256
	prepared, e = adoption.Prepare(ctx, input)
	if e != nil {
		return nil, retained, e
	}
	selected, e := prepared.ContinuitySelection()
	if e != nil {
		return nil, retained, e
	}
	if selected.ContinuityVersion != 2 || selected.IndexedDBSHA256 != artifact.IndexedDBSHA256 || selected.TypedPlanSHA256 != artifact.TypedPlanSHA256 || selected.EnvelopeJSON != string(artifact.EnvelopeJSON) {
		return nil, retained, errors.New("native continuity prepared selection differs from actual exported snapshot")
	}
	return prepared, retained, nil
}
