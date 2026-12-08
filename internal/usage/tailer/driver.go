package tailer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"otto/internal/serdejson"
	"otto/internal/sessionsrepo"
	"otto/internal/transcript"
	"otto/internal/usage/model"
	"otto/internal/usage/pricing"
	"otto/internal/usage/reportmodel"
)

const (
	ScanInterval             = 20 * time.Second
	ReconcileInterval        = 600 * time.Second
	FSDebounce               = 2 * time.Second
	AttributionTTL           = 60 * time.Second
	HoldIdle                 = 15 * time.Second
	ReadWindow        uint64 = 8 * 1024 * 1024
)

type UsageSink interface {
	IngestionCheckpoint(context.Context) (json.RawMessage, error)
	CommitIngestion(context.Context, json.RawMessage, []model.Event) error
	SetTailerStatus(reportmodel.TailerStatus)
}
type SessionsReader interface {
	ListUsageAttribution(context.Context) ([]sessionsrepo.UsageAttrRow, error)
}
type Options struct {
	Clock             Clock
	WatchFactory      WatchFactory
	Sink              UsageSink
	Sessions          SessionsReader
	Home, DataDir     string
	RootsEnv          transcript.RootsEnv
	GrokHome, AGYData *string
	Generation        func() uint64
}
type TailerStats struct{ AttributionBuilds, RangeReads, FullScans uint64 }
type sessionRef struct{ session, workspace, provider string }

// UsageTailer serializes all source/checkpoint transitions. Start owns its loop;
// explicit passes are also serialized, which keeps the checkpoint atomic.
type UsageTailer struct {
	clock                                             Clock
	mu                                                sync.Mutex
	opts                                              Options
	now                                               func() time.Time
	roots                                             transcript.TranscriptRoots
	grokRoot                                          string
	agyExtra                                          *string
	cursors                                           *transcript.CursorStore
	seen                                              *transcript.SeenKeys
	counters                                          *transcript.CodexCounterStore
	folder                                            *transcript.ResponseFolder
	held                                              map[string]*transcript.HeldResponse
	heldAttr                                          map[string][2]string
	heldProviders                                     map[string]string
	heldGrew                                          map[string]time.Time
	meta                                              map[string]transcript.CodexMeta
	lastSize                                          map[string]uint64
	native                                            *nativeState
	pending                                           []model.Event
	counterDirty, commitFailed, checkpointInitialized bool
	attr                                              map[string]sessionRef
	identities                                        map[[2]string]sessionRef
	attrBuilt                                         time.Time
	attrGen                                           uint64
	attrFresh                                         bool
	stats                                             TailerStats
}

func New(opts Options) *UsageTailer {
	clock := opts.Clock
	if clock == nil {
		clock = wallClock{}
	}
	if opts.Generation == nil {
		opts.Generation = sessionsrepo.AttributionGeneration
	}
	grok := transcript.JoinPath(opts.Home, ".grok")
	if opts.GrokHome != nil {
		grok = *opts.GrokHome
	}
	var extra *string
	if opts.AGYData != nil {
		p := transcript.JoinPath(*opts.AGYData, "conversations")
		extra = &p
	}
	return &UsageTailer{opts: opts, clock: clock, now: clock.Now, grokRoot: grok, agyExtra: extra, cursors: transcript.LoadCursorStore(transcript.JoinPath(opts.DataDir, "usage_tailer.json")), seen: transcript.LoadSeenKeys(transcript.JoinPath(opts.DataDir, "usage_tailer_seen.json"), 100000), counters: transcript.LoadCodexCounterStore(transcript.JoinPath(opts.DataDir, "usage_tailer_codex_totals.json"), 20000), folder: transcript.NewResponseFolder(4096), held: map[string]*transcript.HeldResponse{}, heldAttr: map[string][2]string{}, heldProviders: map[string]string{}, heldGrew: map[string]time.Time{}, meta: map[string]transcript.CodexMeta{}, lastSize: map[string]uint64{}, native: newNativeState()}
}
func (t *UsageTailer) Stats() TailerStats { t.mu.Lock(); defer t.mu.Unlock(); return t.stats }
func (t *UsageTailer) Initialize(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.opts.Sessions == nil {
		return errors.New("usage tailer requires sessions attribution reader")
	}
	if t.opts.Sink == nil {
		return errors.New("usage tailer requires ingestion sink")
	}
	raw, err := t.opts.Sink.IngestionCheckpoint(ctx)
	if err != nil {
		return fmt.Errorf("the usage journal is unavailable: %w", err)
	}
	if len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if err = t.restore(raw); err != nil {
			return &corruptCheckpoint{err}
		}
	}
	if err = t.seed(ctx); err != nil {
		return err
	}
	if err = t.persist(ctx); err != nil {
		return fmt.Errorf("could not commit the initial checkpoint: %w", err)
	}
	return nil
}

type corruptCheckpoint struct{ error }

func (t *UsageTailer) ScanOnce(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.scanOnce(ctx)
}
func (t *UsageTailer) scanOnce(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.commitFailed {
		if err := t.persist(ctx); err != nil {
			return err
		}
	}
	t.stats.FullScans++
	claude, codex := t.listFiles()
	t.tailListed(ctx, claude, codex)
	t.evict(claude, codex)
	if err := t.scanNative(ctx, true, true); err != nil {
		return err
	}
	return t.persist(ctx)
}
func (t *UsageTailer) ScanPaths(ctx context.Context, paths []string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.scanPaths(ctx, paths)
}
func (t *UsageTailer) scanPaths(ctx context.Context, paths []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.commitFailed {
		if err := t.persist(ctx); err != nil {
			return err
		}
	}
	claude, codex := []File{}, []File{}
	grokDirty, agyDirty := false, false
	seen := map[string]bool{}
	for _, p := range paths {
		if seen[p] {
			continue
		}
		seen[p] = true
		if _, ok := relativeParts(transcript.JoinPath(t.grokRoot, "sessions"), p); ok {
			grokDirty = true
		}
		for _, r := range t.agyRoots() {
			if _, ok := relativeParts(r, p); ok {
				agyDirty = true
			}
		}
		isClaude := false
		for _, r := range t.roots.ClaudeDirs() {
			if IsClaudeTranscript(r, p) {
				isClaude = true
				break
			}
		}
		isCodex := false
		if !isClaude {
			for _, r := range t.roots.CodexDirs() {
				if IsCodexRollout(r, p) {
					isCodex = true
					break
				}
			}
		}
		if !isClaude && !isCodex {
			continue
		}
		md, err := os.Stat(p)
		if err != nil {
			continue
		}
		f := File{p, uint64(md.Size())}
		if isClaude {
			claude = append(claude, f)
		} else {
			codex = append(codex, f)
		}
	}
	t.tailListed(ctx, claude, codex)
	if err := t.scanNative(ctx, grokDirty, agyDirty); err != nil {
		return err
	}
	return t.persist(ctx)
}
func (t *UsageTailer) listFiles() ([]File, []File) {
	t.roots = t.opts.RootsEnv.Discover(t.opts.Home, t.opts.DataDir)
	seen := map[string]bool{}
	claude, codex := []File{}, []File{}
	unique := func(files []File, out *[]File) {
		for _, f := range files {
			identity := canonical(f.Path)
			if !seen[identity] {
				seen[identity] = true
				*out = append(*out, f)
			}
		}
	}
	for _, r := range t.roots.ClaudeDirs() {
		unique(ListClaudeFiles(r), &claude)
	}
	for _, r := range t.roots.CodexDirs() {
		unique(ListCodexFiles(r), &codex)
	}
	return claude, codex
}
func (t *UsageTailer) seed(ctx context.Context) error {
	claude, codex := t.listFiles()
	for _, f := range claude {
		if t.cursors.Contains(f.Path) {
			continue
		}
		offset := uint64(0)
		if root := t.roots.ClaudeRootOf(f.Path); root != nil && root.Kind == transcript.RootDefault {
			offset = f.Size
		}
		t.cursors.Set(f.Path, offset)
	}
	newBaseline := map[string]bool{}
	for _, f := range codex {
		if err := ctx.Err(); err != nil {
			return err
		}
		if t.cursors.Contains(f.Path) && t.counters.Contains(CodexThreadUUID(f.Path)) {
			continue
		}
		meta := readCodexMeta(f.Path)
		before := f.Size
		if c := t.cursors.Get(f.Path); c != nil {
			before = *c
		}
		if meta != nil {
			if m := readCodexModel(f.Path, before); m != nil {
				meta.Model = m
			}
		}
		id := CodexThreadUUID(f.Path)
		if meta != nil && meta.SessionID != nil {
			id = *meta.SessionID
		}
		needs := newBaseline[id] || !t.counters.Contains(id)
		if !t.cursors.Contains(f.Path) {
			offset := uint64(0)
			if needs {
				offset = f.Size
			}
			t.cursors.Set(f.Path, offset)
		}
		if needs {
			newBaseline[id] = true
		}
		model := "codex"
		if meta != nil {
			t.meta[f.Path] = *meta
			if meta.Model != nil && *meta.Model != "" {
				model = *meta.Model
			}
		}
		if newBaseline[id] {
			if total := readLastCodexUsage(f.Path, model); total != nil {
				t.counters.Seed(id, *total)
			}
		}
	}
	return nil
}
func (t *UsageTailer) tailListed(ctx context.Context, claude, codex []File) {
	t.attrFresh = false
	for _, f := range claude {
		if ctx.Err() != nil || t.commitFailed {
			return
		}
		if size, ok := t.lastSize[f.Path]; ok && size == f.Size {
			continue
		}
		grew, err := t.tailClaude(ctx, f)
		if err != nil {
			continue
		}
		if grew && t.held[f.Path] != nil {
			t.heldGrew[f.Path] = t.now()
		}
		t.lastSize[f.Path] = f.Size
	}
	t.releaseHeld(func(path string) bool { grew, ok := t.heldGrew[path]; return !ok || t.now().Sub(grew) >= HoldIdle })
	for p := range t.heldGrew {
		if t.held[p] == nil {
			delete(t.heldGrew, p)
		}
	}
	for _, f := range codex {
		if ctx.Err() != nil || t.commitFailed {
			return
		}
		if size, ok := t.lastSize[f.Path]; ok && size == f.Size {
			continue
		}
		if err := t.tailCodex(ctx, f); err != nil {
			continue
		}
		t.lastSize[f.Path] = f.Size
	}
}
func readNew[T any](t *UsageTailer, f File, parse func(string) *T) (*Window[T], error) {
	cursor := uint64(0)
	if c := t.cursors.Get(f.Path); c != nil {
		cursor = *c
	}
	if cursor > f.Size {
		cursor = 0
	}
	if f.Size <= cursor {
		return nil, nil
	}
	t.stats.RangeReads++
	return ReadLinesWindow(f.Path, cursor, f.Size, ReadWindow, parse)
}
func (t *UsageTailer) tailClaude(ctx context.Context, f File) (bool, error) {
	any := false
	for {
		if err := ctx.Err(); err != nil {
			return any, err
		}
		window, err := readNew(t, f, transcript.ParseClaudeLine)
		if err != nil || window == nil {
			return any, err
		}
		any = true
		stem := ClaudeSessionStem(f.Path)
		ref := t.lookup(ctx, "", stem)
		ids := [2]string{"external", stem}
		provider := t.claudeProvider(f.Path)
		if ref != nil {
			ids = [2]string{ref.workspace, ref.session}
			provider = ref.provider
		}
		held := t.held[f.Path]
		out := []transcript.ClaudeLine{}
		for _, line := range window.Lines {
			t.folder.Push(&held, line.Value, line.Offset, t.seen, &out)
		}
		if held != nil {
			t.held[f.Path] = held
			t.heldAttr[f.Path] = ids
			t.heldProviders[f.Path] = provider
		} else {
			delete(t.held, f.Path)
			delete(t.heldAttr, f.Path)
			delete(t.heldProviders, f.Path)
		}
		for _, line := range out {
			t.record(line.Usage, line.Timestamp, ids, provider, nil)
		}
		t.cursors.SetIfChanged(f.Path, window.Consumed)
		if !window.More {
			return true, nil
		}
		if err = t.persist(ctx); err != nil {
			return true, err
		}
	}
}
func (t *UsageTailer) claudeProvider(path string) string {
	if root := t.roots.ClaudeRootOf(path); root != nil {
		return root.Label
	}
	return "claude"
}
func (t *UsageTailer) releaseHeld(which func(string) bool) {
	for path, held := range t.held {
		if !which(path) {
			continue
		}
		ids, ok := t.heldAttr[path]
		if !ok {
			ids = [2]string{"external", ClaudeSessionStem(path)}
		}
		provider, ok := t.heldProviders[path]
		if !ok {
			provider = t.claudeProvider(path)
		}
		out := []transcript.ClaudeLine{}
		t.folder.Release(&held, t.seen, &out)
		delete(t.held, path)
		delete(t.heldAttr, path)
		delete(t.heldProviders, path)
		t.cursors.MarkDirty(path)
		for _, line := range out {
			t.record(line.Usage, line.Timestamp, ids, provider, nil)
		}
	}
}
func (t *UsageTailer) record(u transcript.ParsedUsage, ts *string, ids [2]string, provider string, cost *float64) {
	c := pricing.EstimateCost(u.Model, u.Input, u.Output, u.CacheRead, u.CacheWrite)
	if cost != nil {
		c = *cost
	}
	t.pending = append(t.pending, model.Event{TS: ts, WorkspaceID: ids[0], SessionID: ids[1], Provider: provider, Model: u.Model, Kind: "completion", InputTokens: u.Input, OutputTokens: u.Output, CacheReadTokens: u.CacheRead, CacheWriteTokens: u.CacheWrite, CostUSD: c})
}
func (t *UsageTailer) lookup(ctx context.Context, provider, id string) *sessionRef {
	if t.attr == nil || t.now().Sub(t.attrBuilt) >= AttributionTTL {
		t.rebuildAttribution(ctx)
	}
	find := func() *sessionRef {
		if provider != "" && provider != "codex" {
			if r, ok := t.identities[[2]string{provider, id}]; ok {
				return &r
			}
			return nil
		}
		r, ok := t.attr[id]
		if !ok || provider == "codex" && r.provider != "codex" {
			return nil
		}
		return &r
	}
	if r := find(); r != nil {
		return r
	}
	if !t.attrFresh && t.opts.Generation() != t.attrGen {
		t.rebuildAttribution(ctx)
		return find()
	}
	return nil
}
func (t *UsageTailer) rebuildAttribution(ctx context.Context) {
	generation := t.opts.Generation()
	t.stats.AttributionBuilds++
	t.attr = map[string]sessionRef{}
	t.identities = map[[2]string]sessionRef{}
	if t.opts.Sessions != nil {
		rows, err := t.opts.Sessions.ListUsageAttribution(ctx)
		if err == nil {
			for _, r := range rows {
				if r.ProviderSessionID == nil || *r.ProviderSessionID == "" {
					continue
				}
				ref := sessionRef{r.ID, r.WorkspaceID, r.Provider}
				t.attr[*r.ProviderSessionID] = ref
				t.identities[[2]string{r.Provider, *r.ProviderSessionID}] = ref
			}
		}
	}
	t.attrBuilt = t.now()
	t.attrGen = generation
	t.attrFresh = true
}
func (t *UsageTailer) checkpoint() ([]byte, error) {
	return json.Marshal(map[string]any{"version": 1, "native": t.native, "cursors": t.cursors.Checkpoint(), "seen": t.seen.Checkpoint(), "codex": t.counters.Checkpoint(), "folder": t.folder, "held": t.held, "held_attr": t.heldAttr, "codex_meta": t.meta, "held_providers": t.heldProviders})
}
func (t *UsageTailer) restore(raw []byte) error {
	if _, err := serdejson.ParseValue(raw); err != nil {
		return err
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(raw, &state); err != nil {
		return err
	}
	if !bytes.Equal(state["version"], []byte("1")) {
		return errors.New("unsupported usage checkpoint version")
	}
	value := func(key string) any { return transcript.ParseLine(string(state[key])) }
	if err := t.cursors.RestoreCheckpoint(value("cursors")); err != nil {
		return err
	}
	if err := t.seen.RestoreCheckpoint(value("seen")); err != nil {
		return err
	}
	if err := t.counters.RestoreCheckpoint(value("codex")); err != nil {
		return err
	}
	if err := json.Unmarshal(state["folder"], t.folder); err != nil {
		return err
	}
	for _, item := range []struct {
		key string
		dst any
	}{{"held", &t.held}, {"held_attr", &t.heldAttr}, {"codex_meta", &t.meta}} {
		normalized, err := normalizeCheckpointValue(item.key, state[item.key])
		if err != nil {
			return err
		}
		if err := json.Unmarshal(normalized, item.dst); err != nil {
			return err
		}
	}
	if raw, ok := state["held_providers"]; ok {
		normalized, err := normalizeCheckpointValue("held_providers", raw)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(normalized, &t.heldProviders); err != nil {
			return err
		}
	}
	if raw, ok := state["native"]; ok {
		if err := json.Unmarshal(raw, t.native); err != nil {
			return err
		}
	}
	if t.held == nil || t.heldAttr == nil || t.meta == nil || t.heldProviders == nil {
		return errors.New("invalid checkpoint map")
	}
	for p := range t.held {
		t.heldGrew[p] = t.now()
	}
	t.checkpointInitialized = true
	return nil
}
func (t *UsageTailer) persist(ctx context.Context) error {
	if t.checkpointInitialized && !t.commitFailed && !t.cursors.IsDirty() && !t.seen.HasPending() && !t.counterDirty && !t.native.dirty && len(t.pending) == 0 {
		return nil
	}
	checkpoint, err := t.checkpoint()
	if err != nil {
		return err
	}
	t.commitFailed = true
	if err = t.opts.Sink.CommitIngestion(ctx, checkpoint, t.pending); err != nil {
		return err
	}
	t.pending = nil
	t.cursors.CheckpointCommitted()
	t.seen.CheckpointCommitted()
	t.counterDirty = false
	t.native.dirty = false
	t.commitFailed = false
	t.checkpointInitialized = true
	return nil
}
func (t *UsageTailer) evict(claude, codex []File) {
	listed := map[string]bool{}
	for _, f := range append(append([]File{}, claude...), codex...) {
		listed[f.Path] = true
	}
	dead := map[string]bool{}
	for _, p := range t.cursors.Keys() {
		if !listed[p] {
			if _, err := os.Stat(p); err != nil {
				dead[p] = true
			}
		}
	}
	if len(dead) > 0 {
		t.cursors.Retain(func(p string) bool { return !dead[p] })
		gone := []string{}
		for p := range dead {
			gone = append(gone, p)
		}
		t.native.forgetGrokFiles(gone)
	}
	if len(t.meta) > len(codex) {
		live := map[string]bool{}
		for _, f := range codex {
			live[f.Path] = true
		}
		for p := range t.meta {
			if !live[p] {
				delete(t.meta, p)
			}
		}
	}
	if len(t.lastSize) > len(claude)+len(codex) {
		for p := range t.lastSize {
			if !listed[p] {
				delete(t.lastSize, p)
			}
		}
	}
}

// Path canonicalization is only deduplication, never a replacement for the
// source spelling retained in persisted cursors and attribution roots.
func canonical(path string) string {
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	return p
}
