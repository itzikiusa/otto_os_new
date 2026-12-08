package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"otto/internal/adoption"
	"otto/internal/desktop/ownedchild"
	"otto/internal/ownedcommand"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

type nativeExportStoreSelection struct{ Store, DatabaseRelative string }
type nativeExportCaptureOptions struct {
	Workspace, AssetsDirectory, AssetManifestSHA256 string
	Desktop                                         ownedchild.Artifact
	Origins, TopDirectory, ClientDirectory          string
	Stores                                          []nativeExportStoreSelection
}

// nativeExportOwner is returned even after failure: callers must retain it if
// Close cannot prove the original child/group joined or public cleanup failed.
// It contains concrete executors, not injectable native-proof callbacks.
type nativeExportOwner struct {
	mu            sync.Mutex
	root, binary  string
	request       nativeExportRequest
	executors     []*ownedcommand.Executor
	phaseReceipts []nativeExportPhaseReceipt
	removed       bool
	closed        bool
}
type nativeExportPhaseReceipt struct {
	Operation, RequestSHA256, ResultSHA256 string
	OriginalPID, ExitCode                  int
	OriginalJoined                         bool
}
type nativeExportSnapshot struct {
	owner                         *nativeExportOwner
	generation, wire, proofSHA256 string
}

func nativeExportNewUUID() (string, error) {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", e
	}
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	raw := hex.EncodeToString(b[:])
	return raw[:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:], nil
}
func nativeExportWriteExclusive(path string, raw []byte, mode os.FileMode) error {
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, mode)
	if e != nil {
		return e
	}
	_, writeErr := f.Write(raw)
	syncErr := f.Sync()
	closeErr := f.Close()
	return errors.Join(writeErr, syncErr, closeErr)
}
func nativeExportNewOwner(ctx context.Context, options nativeExportCaptureOptions) (*nativeExportOwner, error) {
	if ctx == nil {
		return nil, errors.New("native export owner lifetime required")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if _, e := nativeExportPrivateInfo(options.Workspace, true); e != nil {
		return nil, e
	}
	if physical, e := filepath.EvalSymlinks(options.Workspace); e != nil || physical != options.Workspace {
		return nil, errors.New("native export workspace must be canonical")
	}
	if !nativeExportSHA.MatchString(options.AssetManifestSHA256) {
		return nil, errors.New("native export selected asset manifest required")
	}
	selected, e := ownedchild.CaptureArtifact(ctx, options.Desktop.Path)
	if e != nil || selected != options.Desktop {
		return nil, errors.New("native export finished self artifact changed")
	}
	root, e := os.MkdirTemp(options.Workspace, "native-idb-export-")
	if e != nil {
		return nil, e
	}
	owner := &nativeExportOwner{root: root, binary: filepath.Join(root, "NativeExport.app", "Contents", "MacOS", "otto-desktop")}
	// Once allocated, return this owner on every failure. Its private scratch and
	// concrete child handles must never be discarded by an error-only return.
	nonce, e := nativeExportNewUUID()
	if e != nil {
		return owner, e
	}
	store, e := nativeExportNewUUID()
	if e != nil {
		return owner, e
	}
	owner.request = nativeExportRequest{Version: 1, Root: root, Nonce: nonce, StoreUUID: store, BundleIdentifier: "com.otto.nativecontinuity." + nonce, ExecutableSHA256: selected.SHA256, AssetManifestSHA256: options.AssetManifestSHA256}
	for _, relative := range []string{"home", "tmp", "captures", "assets", "assets/assets", "NativeExport.app", "NativeExport.app/Contents", "NativeExport.app/Contents/MacOS"} {
		if e = os.Mkdir(filepath.Join(root, relative), 0700); e != nil {
			return owner, e
		}
	}
	if e = nativeExportCopyFinished(ctx, selected, owner.binary); e != nil {
		return owner, e
	}
	plist := []byte(`<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>` + owner.request.BundleIdentifier + `</string><key>CFBundleExecutable</key><string>otto-desktop</string><key>CFBundleName</key><string>Otto saved drafts</string><key>CFBundlePackageType</key><string>APPL</string><key>NSPrincipalClass</key><string>NSApplication</string></dict></plist>`)
	if e = nativeExportWriteExclusive(filepath.Join(root, "NativeExport.app", "Contents", "Info.plist"), plist, 0600); e != nil {
		return owner, e
	}
	if e = nativeExportCopySelectedAssets(ctx, options.AssetsDirectory, root, options.AssetManifestSHA256); e != nil {
		return owner, e
	}
	return owner, nil
}
func nativeExportCopyFinished(ctx context.Context, selected ownedchild.Artifact, target string) error {
	source, e := os.Open(selected.Path)
	if e != nil {
		return e
	}
	defer source.Close()
	output, e := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0755)
	if e != nil {
		return e
	}
	_, copyErr := io.Copy(output, &nativeExportContextReader{ctx: ctx, reader: source})
	syncErr := output.Sync()
	closeErr := output.Close()
	if e = errors.Join(copyErr, syncErr, closeErr); e != nil {
		return e
	}
	actual, e := ownedchild.CaptureArtifact(ctx, target)
	if e != nil || actual.SHA256 != selected.SHA256 {
		return errors.New("native export copied self digest mismatch")
	}
	after, e := ownedchild.CaptureArtifact(ctx, selected.Path)
	if e != nil || after != selected {
		return errors.New("native export original self changed while copied")
	}
	return nil
}

type nativeExportContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *nativeExportContextReader) Read(raw []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.reader.Read(raw)
}
func (o *nativeExportOwner) environment() []string {
	return []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + filepath.Join(o.root, "home"), "CFFIXED_USER_HOME=" + filepath.Join(o.root, "home"), "TMPDIR=" + filepath.Join(o.root, "tmp") + string(os.PathSeparator)}
}
func (o *nativeExportOwner) phaseLocked(ctx context.Context, operation string) (nativeExportResult, error) {
	var result nativeExportResult
	for _, executor := range o.executors {
		joinCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		e := executor.Close(joinCtx)
		cancel()
		if e != nil {
			return result, e
		}
	}
	request := o.request
	request.Operation = operation
	raw, e := json.Marshal(request)
	if e != nil {
		return result, e
	}
	requestPath := filepath.Join(o.root, "request-"+operation+".json")
	if _, e = os.Lstat(requestPath); e == nil {
		if operation != "cleanup" {
			return result, errors.New("native export phase cannot replay")
		}
		if e = o.archiveCleanupLocked(ctx, requestPath); e != nil {
			return result, e
		}
	} else if !os.IsNotExist(e) {
		return result, e
	}
	if e = nativeExportWriteExclusive(requestPath, raw, 0600); e != nil {
		return result, e
	}
	executor, e := ownedcommand.NewExecutor(context.Background(), ownedcommand.ExecutorOptions{Environment: o.environment(), TempDir: filepath.Join(o.root, "tmp")})
	if e != nil {
		return result, e
	}
	o.executors = append(o.executors, executor)
	selected, e := ownedchild.CaptureArtifact(ctx, o.binary)
	if e != nil || selected.SHA256 != o.request.ExecutableSHA256 {
		return result, errors.New("native export selected child artifact changed")
	}
	output, runErr := executor.Run(ctx, ownedcommand.Command{Program: o.binary, Args: []string{"--native-continuity-export", requestPath}, Dir: o.root, Timeout: 40 * time.Second, Consume: nativeExportConsumeDiagnostics})
	joinCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	joinErr := executor.Close(joinCtx)
	cancel()
	if output.ProcessState != nil {
		for suffix, payload := range map[string][]byte{"stdout": output.Stdout, "stderr": output.Stderr} {
			if writeErr := nativeExportWriteExclusive(filepath.Join(o.root, "phase-"+operation+"-"+suffix+".txt"), payload, 0600); writeErr != nil {
				return result, errors.Join(runErr, joinErr, writeErr)
			}
		}
	}
	if e = errors.Join(runErr, joinErr); e != nil {
		return result, e
	}
	if output.ProcessState == nil || !output.ProcessState.Exited() || output.ExitCode != 0 {
		return result, errors.New("native export original child exit unproved")
	}
	after, e := ownedchild.CaptureArtifact(ctx, o.binary)
	if e != nil || after != selected {
		return result, errors.New("native export child artifact changed during actual phase")
	}
	result, e = nativeExportReadResult(ctx, request)
	if e != nil {
		return result, e
	}
	resultRaw, e := nativeExportReadPrivate(ctx, filepath.Join(o.root, "result-"+operation+".json"), 256*1024*1024)
	if e != nil {
		return result, e
	}
	o.phaseReceipts = append(o.phaseReceipts, nativeExportPhaseReceipt{Operation: operation, RequestSHA256: nativeExportDigest(raw), ResultSHA256: nativeExportDigest(resultRaw), OriginalPID: output.ProcessState.Pid(), ExitCode: output.ExitCode, OriginalJoined: true})
	if operation == "cleanup" {
		o.removed = true
	}
	return result, nil
}
func (o *nativeExportOwner) Close(ctx context.Context) error {
	if o == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("native export cleanup lifetime required")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil
	}
	for _, executor := range o.executors {
		if e := executor.Close(ctx); e != nil {
			return e
		}
	}
	if !o.removed {
		marker := filepath.Join(o.root, "native-export-selected.json")
		if _, e := os.Lstat(marker); e == nil {
			if _, e = o.phaseLocked(ctx, "cleanup"); e != nil {
				return e
			}
		} else if !os.IsNotExist(e) {
			return e
		}
	}
	for _, executor := range o.executors {
		if e := executor.Close(ctx); e != nil {
			return e
		}
	}
	o.closed = true
	return nil
}

// Capture uses only the real Go capturer and real finished-self native child.
// Its opaque snapshot is unavailable until all three phases and public UUID
// cleanup completed. Even on error the owner is returned for retained cleanup.
func captureNativeIndexedDB(ctx context.Context, generation string, options nativeExportCaptureOptions) (*nativeExportOwner, *nativeExportSnapshot, error) {
	if !nativeExportSHA.MatchString(generation) {
		return nil, nil, errors.New("native export capture generation required")
	}
	seen := map[string]bool{}
	for _, selection := range options.Stores {
		if (selection.Store != "otto-editor-history" && selection.Store != "otto-clip-history") || seen[selection.Store] {
			return nil, nil, errors.New("native export exact known store selections required")
		}
		seen[selection.Store] = true
	}
	if len(options.Stores) > 0 {
		if e := nativeExportOwnedDirectory(options.Origins); e != nil {
			return nil, nil, e
		}
		if nativeExportInside(options.Workspace, options.Origins) || nativeExportInside(options.Origins, options.Workspace) {
			return nil, nil, errors.New("native export workspace overlaps source origins")
		}
	}
	binding, e := nativeExportVerifyInventory(ctx, options)
	if e != nil {
		return nil, nil, e
	}
	owner, e := nativeExportNewOwner(ctx, options)
	if e != nil {
		return owner, nil, e
	}
	captures := []adoption.BoundIndexedDBCaptureResult{}
	for _, selection := range options.Stores {
		captured, e := adoption.CaptureBoundIndexedDBStore(ctx, adoption.BoundIndexedDBCaptureRequest{Origins: options.Origins, TopDirectory: options.TopDirectory, ClientDirectory: options.ClientDirectory, DatabaseRelative: selection.DatabaseRelative, Workspace: filepath.Join(owner.root, "captures"), Store: selection.Store, ByteOrder: "little", MaxAttempts: 3, Deadline: 15 * time.Second})
		if e != nil {
			return owner, nil, e
		}
		if captured.SaltSHA256 != binding.SaltSHA256 || captured.OriginMetadataSHA256 != binding.OriginMetadataSHA256 {
			return owner, nil, errors.New("native export source metadata changed between store cuts")
		}
		captures = append(captures, captured)
	}
	after, e := nativeExportVerifyInventory(ctx, options)
	if e != nil {
		return owner, nil, e
	}
	if after != binding {
		return owner, nil, errors.New("native export source inventory origin changed after capture")
	}
	owner.mu.Lock()
	_, e = owner.phaseLocked(ctx, "prepare")
	owner.mu.Unlock()
	if e != nil {
		return owner, nil, e
	}
	if e = nativeExportInstallCaptures(ctx, owner, options, captures); e != nil {
		return owner, nil, e
	}
	owner.mu.Lock()
	exported, e := owner.phaseLocked(ctx, "export")
	owner.mu.Unlock()
	if e != nil {
		return owner, nil, e
	}
	// Cleanup is intentionally independent of caller cancellation; it never starts
	// another phase while an original executor still cannot prove its own join.
	closeCtx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	e = owner.Close(closeCtx)
	cancel()
	if e != nil {
		return owner, nil, e
	}
	proof := struct {
		Version             int                                    `json:"version"`
		Generation          string                                 `json:"generation"`
		DesktopSHA256       string                                 `json:"desktop_sha256"`
		AssetManifestSHA256 string                                 `json:"asset_manifest_sha256"`
		Captures            []adoption.BoundIndexedDBCaptureResult `json:"captures"`
		Phases              []nativeExportPhaseReceipt             `json:"phases"`
		SnapshotSHA256      string                                 `json:"snapshot_sha256"`
		OwnUUIDRemoved      bool                                   `json:"own_uuid_removed"`
	}{1, generation, options.Desktop.SHA256, options.AssetManifestSHA256, captures, owner.phaseReceipts, nativeExportDigest([]byte("otto-continuity-indexeddb-v1\x00" + exported.SnapshotJSON)), owner.removed}
	raw, e := json.Marshal(proof)
	if e != nil {
		return owner, nil, e
	}
	if e = nativeExportWriteExclusive(filepath.Join(owner.root, "native-indexeddb-proof.json"), raw, 0600); e != nil {
		return owner, nil, e
	}
	return owner, &nativeExportSnapshot{owner: owner, generation: generation, wire: exported.SnapshotJSON, proofSHA256: nativeExportDigest(raw)}, nil
}
func (s *nativeExportSnapshot) envelope(scalar []byte, generation, sourceAPI, targetAPI string) (adoption.IndexedDBEnvelopeArtifact, error) {
	if s == nil || s.owner == nil {
		return adoption.IndexedDBEnvelopeArtifact{}, errors.New("native export snapshot authority unavailable")
	}
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	if !s.owner.closed || !s.owner.removed || s.generation != generation || s.wire == "" || !nativeExportSHA.MatchString(s.proofSHA256) {
		return adoption.IndexedDBEnvelopeArtifact{}, errors.New("native export snapshot authority unavailable")
	}
	return adoption.NewIndexedDBEnvelope(scalar, generation, sourceAPI, targetAPI, s.wire)
}

// A failed cleanup may be retried only after phaseLocked positively closed all
// original executors. Preserve its immutable request/result instead of silently
// overwriting evidence. Prepare/export are never replayed in this owner.
func (o *nativeExportOwner) archiveCleanupLocked(ctx context.Context, path string) error {
	previous, e := loadNativeExportRequest(ctx, path)
	if e != nil {
		return e
	}
	expected := o.request
	expected.Operation = "cleanup"
	if previous != expected {
		return errors.New("native export cleanup request changed")
	}
	nonce, e := nativeExportNewUUID()
	if e != nil {
		return e
	}
	directory := filepath.Join(o.root, "cleanup-attempt-"+nonce)
	if e = os.Mkdir(directory, 0700); e != nil {
		return e
	}
	for _, name := range []string{"request-cleanup.json", "result-cleanup.json", "phase-cleanup-stdout.txt", "phase-cleanup-stderr.txt"} {
		source := filepath.Join(o.root, name)
		if _, e := nativeExportPrivateInfo(source, false); e != nil {
			if os.IsNotExist(e) && name != "request-cleanup.json" {
				continue
			}
			return e
		}
		if e = nativeExportRenameExclusive(source, filepath.Join(directory, name)); e != nil {
			return e
		}
	}
	return nil
}

func nativeExportConsumeDiagnostics(stdout, stderr *os.File) ([]byte, []byte, error) {
	read := func(file *os.File) ([]byte, error) {
		if _, e := file.Seek(0, 0); e != nil {
			return nil, e
		}
		raw, e := io.ReadAll(io.LimitReader(file, 1024*1024+1))
		if e != nil {
			return nil, e
		}
		if len(raw) > 1024*1024 {
			return nil, errors.New("native export child diagnostic budget exceeded")
		}
		return raw, nil
	}
	out, e := read(stdout)
	if e != nil {
		return nil, nil, e
	}
	errout, e := read(stderr)
	return out, errout, e
}
