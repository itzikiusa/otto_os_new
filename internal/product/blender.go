package product

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/fsio"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/productrepo"
	"otto/internal/rustutf8"
	"otto/internal/sandbox"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const BlenderMaxConcurrentRenders = 2
const blenderMissing = "Blender is not installed (set OTTO_BLENDER, add `blender` to PATH, or install Blender.app); download the script instead"

type BlenderStatus struct {
	Installed bool    `json:"installed"`
	Path      *string `json:"path"`
	Version   *string `json:"version"`
}
type RenderJob struct {
	ID           string           `json:"id"`
	AttachmentID string           `json:"attachment_id"`
	Status       string           `json:"status"`
	Error        *string          `json:"error"`
	Outputs      []string         `json:"outputs"`
	StartedAt    chronotime.Time  `json:"started_at"`
	FinishedAt   *chronotime.Time `json:"finished_at"`
	WorkspaceID  string           `json:"-"`
}
type BlenderCommand struct {
	Program string
	Args    []string
	Dir     string
	Timeout time.Duration
	Version bool
}

// Run must return only after its original child, output readers and cleanup join.
// The service never interprets a callback success as proof of native execution.
type BlenderExecutor interface {
	Run(context.Context, BlenderCommand) (BlenderOutput, error)
}
type BlenderOutput struct {
	Stdout, Stderr []byte
	ExitCode       int
	Status         string
}

// Paths contains captured source environment values. Nil PATH/override means
// absent, empty PATH scans cwd, and empty Bundle disables that candidate.
type BlenderPaths struct {
	Override, SearchPath *string
	Bundle               string
}

func CaptureBlenderPaths(env []string) BlenderPaths {
	p := BlenderPaths{Bundle: "/Applications/Blender.app/Contents/MacOS/Blender"}
	for _, e := range env {
		k, v, ok := strings.Cut(e, "=")
		if !ok {
			continue
		}
		switch k {
		case "OTTO_BLENDER":
			p.Override = &v
		case "PATH":
			p.SearchPath = &v
		}
	}
	return p
}
func (p BlenderPaths) Locate() *string {
	file := func(s string) bool { i, e := os.Stat(s); return e == nil && i.Mode().IsRegular() }
	if p.Override != nil && file(*p.Override) {
		v := *p.Override
		return &v
	}
	if p.SearchPath != nil {
		for _, dir := range strings.Split(*p.SearchPath, string(os.PathListSeparator)) {
			s := blenderPathJoin(dir, "blender")
			if file(s) {
				return &s
			}
		}
	}
	if p.Bundle != "" && file(p.Bundle) {
		s := p.Bundle
		return &s
	}
	return nil
}
func ParseBlenderVersion(text string) *string {
	for _, line := range blenderLines(text) {
		if strings.HasPrefix(strings.TrimLeftFunc(line, blenderSpace), "Blender ") {
			fields := strings.Fields(line)
			if len(fields) < 2 || fields[1][0] < '0' || fields[1][0] > '9' {
				return nil
			}
			s := fields[1]
			return &s
		}
	}
	return nil
}
func blenderSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f' || r == 0x85 || r == 0xa0 || r == 0x1680 || r >= 0x2000 && r <= 0x200a || r == 0x2028 || r == 0x2029 || r == 0x202f || r == 0x205f || r == 0x3000
}
func blenderLines(s string) []string {
	if s == "" {
		return nil
	}
	v := strings.Split(s, "\n")
	if v[len(v)-1] == "" {
		v = v[:len(v)-1]
	}
	for i := range v {
		if i < len(v)-1 || strings.HasSuffix(s, "\n") {
			v[i] = strings.TrimSuffix(v[i], "\r")
		}
	}
	return v
}
func BlenderRenderCommand(bin, script, out string, confined bool) BlenderCommand {
	args := []string{"-b", "--python", rustutf8.Lossy([]byte(script)), "--", "--out", rustutf8.Lossy([]byte(out))}
	program := rustutf8.Lossy([]byte(bin))
	if confined {
		program, args = sandbox.ForTool(out).Wrap(program, args)
	}
	return BlenderCommand{Program: program, Args: args, Dir: out, Timeout: 120 * time.Second}
}

type blenderCache struct {
	at     time.Time
	status BlenderStatus
}
type blenderRegistry struct {
	mu       sync.Mutex
	jobs     map[string]RenderJob
	admitted map[string]bool
	permits  int
	cache    *blenderCache
}

func newBlenderRegistry() *blenderRegistry {
	return &blenderRegistry{jobs: map[string]RenderJob{}, admitted: map[string]bool{}}
}
func (r *blenderRegistry) claim(id string) (func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.admitted[id] {
		return nil, core.Error{Kind: core.Conflict, Detail: "a Blender render is already in progress"}
	}
	r.admitted[id] = true
	var once sync.Once
	return func() { once.Do(func() { r.mu.Lock(); delete(r.admitted, id); r.mu.Unlock() }) }, nil
}
func (r *blenderRegistry) permit() (func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.permits == BlenderMaxConcurrentRenders {
		return nil, core.Error{Kind: core.Conflict, Detail: "2 Blender renders are already running; try again shortly"}
	}
	r.permits++
	var once sync.Once
	return func() { once.Do(func() { r.mu.Lock(); r.permits--; r.mu.Unlock() }) }, nil
}
func cloneBlenderJob(j RenderJob) RenderJob {
	j.Outputs = append([]string{}, j.Outputs...)
	if j.Error != nil {
		e := *j.Error
		j.Error = &e
	}
	if j.FinishedAt != nil {
		v := *j.FinishedAt
		j.FinishedAt = &v
	}
	return j
}
func (r *blenderRegistry) upsert(j RenderJob) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cutoff, _ := chronotime.FromTime(time.Now().Add(-time.Hour))
	for id, j := range r.jobs {
		if j.FinishedAt != nil && !j.FinishedAt.After(cutoff) {
			delete(r.jobs, id)
		}
	}
	r.jobs[j.ID] = cloneBlenderJob(j)
}
func (r *blenderRegistry) update(id string, f func(*RenderJob)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j, ok := r.jobs[id]; ok {
		f(&j)
		r.jobs[id] = cloneBlenderJob(j)
	}
}
func (r *blenderRegistry) get(id string) (RenderJob, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, ok := r.jobs[id]
	return cloneBlenderJob(j), ok
}
func (r *blenderRegistry) inflight(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, j := range r.jobs {
		if j.AttachmentID == id && j.FinishedAt == nil {
			return true
		}
	}
	return false
}

type BlenderOptions struct {
	ToolRoots  *BlenderToolRoots
	Store      *state.Store
	Repository *productrepo.Repository
	Events     *events.Bus
	DataDir    string
	Lifecycle  context.Context
	Paths      BlenderPaths
	Executor   BlenderExecutor
}
type BlenderService struct {
	options         BlenderOptions
	registry        *blenderRegistry
	roles           *access.RoleChecker
	ctx             context.Context
	cancel          context.CancelFunc
	mu              sync.Mutex
	closed          bool
	ownershipErr    error
	closeGate       chan struct{}
	closeJoined     atomic.Bool
	retainedCleanup map[string]func() error
	wg              sync.WaitGroup
	done            chan struct{}
}

func NewBlenderService(o BlenderOptions) (*BlenderService, error) {
	if o.Store == nil || o.Repository == nil || !o.Repository.UsesStore(o.Store) || o.Events == nil || o.Lifecycle == nil || !filepath.IsAbs(o.DataDir) || blenderNilExecutor(o.Executor) {
		return nil, errors.New("Product Blender requires actual repository/store/events, captured data directory/lifecycle and trusted executor")
	}
	if o.Paths.Override != nil {
		v := *o.Paths.Override
		o.Paths.Override = &v
	}
	if o.Paths.SearchPath != nil {
		v := *o.Paths.SearchPath
		o.Paths.SearchPath = &v
	}
	if o.ToolRoots != nil {
		roots := *o.ToolRoots
		if roots.Home != nil {
			home := *roots.Home
			roots.Home = &home
		}
		o.ToolRoots = &roots
	}
	ctx, cancel := context.WithCancel(o.Lifecycle)
	s := &BlenderService{options: o, registry: newBlenderRegistry(), roles: access.NewRoleChecker(o.Store), ctx: ctx, cancel: cancel, done: make(chan struct{}), retainedCleanup: make(map[string]func() error), closeGate: make(chan struct{}, 1)}
	return s, nil
}
func (s *BlenderService) UsesRepository(r *productrepo.Repository) bool {
	return s != nil && r != nil && s.options.Repository == r
}
func (s *BlenderService) begin() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ctx.Err() != nil {
		return core.Error{Kind: core.Conflict, Detail: "Blender service is closed"}
	}
	s.wg.Add(1)
	return nil
}
func (s *BlenderService) Close(ctx context.Context) error {
	if s.closeJoined.Load() {
		return nil
	}
	select {
	case s.closeGate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-s.closeGate }()
	if s.closeJoined.Load() {
		return nil
	}
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.cancel()
		go func() { s.wg.Wait(); close(s.done) }()
	}
	s.mu.Unlock()
	select {
	case <-s.done:
		if owner, ok := s.options.Executor.(interface{ Close(context.Context) error }); ok {
			if err := owner.Close(ctx); err != nil {
				return err
			}
			// The executor has joined every original child and capture writer. Only
			// now may domain claims and render directories be released.
			s.mu.Lock()
			defer s.mu.Unlock()
			var failure error
			for id, cleanup := range s.retainedCleanup {
				if err := cleanup(); err != nil {
					failure = errors.Join(failure, fmt.Errorf("Blender render %s cleanup: %w", id, err))
				}
				delete(s.retainedCleanup, id)
			}
			s.ownershipErr = nil
			s.closeJoined.Store(true)
			return failure
		}
		s.mu.Lock()
		err := s.ownershipErr
		if err == nil {
			s.closeJoined.Store(true)
		}
		s.mu.Unlock()
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ShutdownComplete is positive proof that accepted jobs and the native owner
// joined. Artifact cleanup diagnostics do not revoke that ownership receipt.
func (s *BlenderService) ShutdownComplete() bool { return s != nil && s.closeJoined.Load() }

func (s *BlenderService) Status(ctx context.Context) BlenderStatus {
	if s.begin() != nil {
		return BlenderStatus{}
	}
	defer s.wg.Done()
	bounded, finish := s.linkContext(ctx)
	defer finish()
	s.registry.mu.Lock()
	cache := s.registry.cache
	if cache != nil && time.Since(cache.at) < 60*time.Second {
		v := cloneBlenderStatus(cache.status)
		s.registry.mu.Unlock()
		return v
	}
	s.registry.mu.Unlock()
	status := BlenderStatus{}
	if bin := s.options.Paths.Locate(); bin != nil {
		path := rustutf8.Lossy([]byte(*bin))
		status.Path = &path
		out, e := s.options.Executor.Run(bounded, BlenderCommand{Program: *bin, Args: []string{"--version"}, Timeout: 10 * time.Second, Version: true})
		s.recordOwnershipError(e)
		if e == nil {
			status.Version = ParseBlenderVersion(rustutf8.Lossy(out.Stdout))
			status.Installed = status.Version != nil
		}
	}
	s.registry.mu.Lock()
	s.registry.cache = &blenderCache{at: time.Now(), status: cloneBlenderStatus(status)}
	s.registry.mu.Unlock()
	return status
}
func cloneBlenderStatus(s BlenderStatus) BlenderStatus {
	if s.Path != nil {
		v := *s.Path
		s.Path = &v
	}
	if s.Version != nil {
		v := *s.Version
		s.Version = &v
	}
	return s
}
func (s *BlenderService) Job(ctx context.Context, user identity.User, id string) (RenderJob, error) {
	if e := s.begin(); e != nil {
		return RenderJob{}, e
	}
	defer s.wg.Done()
	ctx, finish := s.linkContext(ctx)
	defer finish()
	j, ok := s.registry.get(id)
	if !ok {
		return j, core.Error{Kind: core.NotFound, Detail: "blender job " + id}
	}
	if e := s.roles.Check(ctx, user, j.WorkspaceID, auth.Viewer); e != nil {
		return RenderJob{}, e
	}
	return j, nil
}
func (s *BlenderService) loadScene(ctx context.Context, user identity.User, sid, aid string, role auth.Role) (productrepo.ProductAttachment, designhall.Scene3D, error) {
	var a productrepo.ProductAttachment
	var scene designhall.Scene3D
	story, e := s.options.Repository.GetStory(ctx, sid)
	if e != nil {
		return a, scene, e
	}
	if e = s.roles.Check(ctx, user, story.WorkspaceID, role); e != nil {
		return a, scene, e
	}
	att, e := s.options.Repository.GetAttachment(ctx, aid)
	if e != nil {
		return a, scene, e
	}
	if att == nil || att.StoryID != story.ID {
		return a, scene, core.Error{Kind: core.NotFound, Detail: "attachment " + aid}
	}
	a = *att
	if a.Mime != DesignScene3D.MIME() {
		return a, scene, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("attachment %s is not a scene3d document (%s)", aid, a.Mime)}
	}
	full, ok := confineDeletionJoin(s.options.DataDir, a.StoragePath)
	if !ok {
		return a, scene, core.Error{Kind: core.Forbidden, Detail: "attachment path escapes the data dir"}
	}
	b, e := os.ReadFile(full)
	if e != nil {
		return a, scene, core.Error{Kind: core.NotFound, Detail: "attachment file " + aid}
	}
	scene, e = designhall.ParseScene3D(b)
	return a, scene, e
}

type BlenderScript struct{ Filename, Python string }

func (s *BlenderService) Script(ctx context.Context, user identity.User, sid, aid string) (BlenderScript, error) {
	if e := s.begin(); e != nil {
		return BlenderScript{}, e
	}
	defer s.wg.Done()
	ctx, finish := s.linkContext(ctx)
	defer finish()
	att, scene, e := s.loadScene(ctx, user, sid, aid, auth.Viewer)
	if e != nil {
		return BlenderScript{}, e
	}
	stem := blenderStem(att.Filename)
	stem = strings.NewReplacer("\"", "_", "\r", "_", "\n", "_", "/", "_", "\\", "_").Replace(stem)
	return BlenderScript{Filename: stem + ".blender.py", Python: designhall.ToBlenderScript(scene)}, nil
}
func blenderStem(s string) string {
	if i := strings.LastIndexByte(s, '.'); i >= 0 {
		return s[:i]
	}
	return s
}
func (s *BlenderService) Render(ctx context.Context, user identity.User, sid, aid string) (string, error) {
	if e := s.begin(); e != nil {
		return "", e
	}
	defer s.wg.Done()
	ctx, finish := s.linkContext(ctx)
	defer finish()
	att, scene, e := s.loadScene(ctx, user, sid, aid, auth.Editor)
	if e != nil {
		return "", e
	}
	bin := s.options.Paths.Locate()
	if bin == nil {
		return "", core.Error{Kind: core.Conflict, Detail: blenderMissing}
	}
	release, e := s.registry.claim(att.ID)
	if e != nil {
		return "", e
	}
	retained := false
	defer func() {
		if !retained {
			release()
		}
	}()
	if s.registry.inflight(att.ID) {
		return "", core.Error{Kind: core.Conflict, Detail: "a Blender render for attachment " + att.ID + " is already in progress"}
	}
	permit, e := s.registry.permit()
	if e != nil {
		return "", e
	}
	held := false
	defer func() {
		if !held {
			permit()
		}
	}()
	id := core.NewID()
	out, ok := confineDeletionJoin(blenderPathJoin(s.options.DataDir, "product/blender_jobs"), id)
	if !ok {
		return "", core.Error{Kind: core.Internal, Detail: "unsafe job id"}
	}
	if e = os.MkdirAll(out, 0777); e != nil {
		return "", mediaIOError("create render dir", e)
	}
	original, statErr := os.Lstat(out)
	if statErr != nil {
		return "", mediaIOError("inspect render dir", statErr)
	}
	script := blenderPathJoin(out, "scene.py")
	if e = os.WriteFile(script, []byte(designhall.ToBlenderScript(scene)), 0666); e != nil {
		return "", mediaIOError("write render script", e)
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil || ctx.Err() != nil {
		err := ctx.Err()
		if err == nil {
			err = s.ctx.Err()
		}
		if err == nil {
			err = context.Canceled
		}
		s.mu.Unlock()
		return "", err
	}
	s.wg.Add(1)
	s.registry.upsert(RenderJob{ID: id, AttachmentID: att.ID, WorkspaceID: att.WorkspaceID, Status: "queued", Outputs: []string{}, StartedAt: chronotime.Now()})
	s.mu.Unlock()
	held = true
	retained = true
	go func() {
		defer s.wg.Done()
		cleanupJoined := false
		defer func() {
			if cleanupJoined {
				fsio.RemoveDirAll(out)
				release()
			}
		}()
		s.registry.update(id, func(j *RenderJob) { j.Status = "running" })
		result, e := s.options.Executor.Run(s.ctx, s.renderCommand(*bin, script, out, sandbox.IsSupported()))
		var unproved blenderOwnershipError
		cleanupJoined = !errors.As(e, &unproved) && !errors.Is(e, syscall.ECHILD)
		s.recordOwnershipError(e)
		if cleanupJoined {
			permit()
		} else {
			// An unjoined original process may still write here and consumes its
			// source render slot. Keep its directory and claim for recovery.
			s.mu.Lock()
			s.retainedCleanup[id] = func() error {
				defer permit()
				defer release()
				if statErr != nil {
					return statErr
				}
				current, err := os.Lstat(out)
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				if err != nil {
					return err
				}
				if !current.IsDir() || !os.SameFile(original, current) {
					return errors.New("retained Blender directory ownership changed")
				}
				if err := fsio.RemoveDirAll(out); err != nil {
					return err
				}
				return nil
			}
			s.mu.Unlock()
			slog.Warn("retaining Blender render resources because process cleanup is unproved", "job_id", id, "directory", out, "attachment_id", att.ID)
		}
		if e == nil {
			e = blenderRenderError(result)
		}
		var ids []string
		if e == nil {
			ids, e = s.attachBlenderOutputs(s.ctx, att, out, user.ID)
		}
		s.registry.update(id, func(j *RenderJob) {
			at := chronotime.Now()
			j.FinishedAt = &at
			if e != nil {
				j.Status = "error"
				msg := e.Error()
				j.Error = &msg
			} else {
				j.Status = "done"
				j.Outputs = ids
			}
		})
	}()
	return id, nil
}
func blenderRenderError(o BlenderOutput) error {
	if o.ExitCode == 0 {
		return nil
	}
	status := o.Status
	if status == "" {
		status = fmt.Sprintf("exit status: %d", o.ExitCode)
	}
	lines := append(blenderLines(rustutf8.Lossy(o.Stderr)), blenderLines(rustutf8.Lossy(o.Stdout))...)
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	return core.Error{Kind: core.Upstream, Detail: "blender exited with " + status + ": " + strings.TrimSpace(strings.Join(lines, "\n"))}
}
func (s *BlenderService) attachBlenderOutputs(ctx context.Context, src productrepo.ProductAttachment, out, user string) ([]string, error) {
	ids := []string{}
	for _, spec := range [][4]string{{"render.png", "image/png", "render.png", "Renders"}, {"scene.glb", "model/gltf-binary", "glb", "3D"}} {
		b, e := os.ReadFile(blenderPathJoin(out, spec[0]))
		if e != nil || len(b) == 0 || !AttachmentSniffOK(spec[1], b) {
			continue
		}
		id := core.NewID()
		relative := AttachmentRoot + "/" + src.StoryID + "/" + id + AttachmentExtension(spec[1])
		full, ok := confineDeletionJoin(s.options.DataDir, relative)
		if !ok {
			return nil, core.Error{Kind: core.Invalid, Detail: "unsafe story id " + src.StoryID}
		}
		if e = os.MkdirAll(capturedProductParent(full), 0777); e != nil {
			return nil, mediaIOError("attachment dir", e)
		}
		if e = os.WriteFile(full, b, 0666); e != nil {
			return nil, mediaIOError("write attachment", e)
		}
		metaValue := orderedjson.New()
		metaValue.Set("derived_from", src.ID)
		metaValue.Set("group", spec[3])
		metaBytes, err := orderedjson.Marshal(metaValue)
		if err != nil {
			return nil, core.Error{Kind: core.Internal, Detail: "serialize Blender output metadata: " + err.Error()}
		}
		meta := string(metaBytes)
		att, e := s.options.Repository.CreateAttachment(ctx, productrepo.NewAttachment{StoryID: src.StoryID, WorkspaceID: src.WorkspaceID, Filename: blenderStem(src.Filename) + "." + spec[2], Mime: spec[1], SizeBytes: int64(len(b)), StoragePath: relative, Kind: "design", Source: "agent", MetaJSON: &meta, CreatedBy: user})
		if e != nil {
			return nil, e
		}
		_, _ = s.options.Events.Publish(events.MockupUpdated{WorkspaceID: att.WorkspaceID, StoryID: att.StoryID, AttachmentID: att.ID, Format: spec[1], Content: nil})
		ids = append(ids, att.ID)
	}
	if len(ids) == 0 {
		return nil, core.Error{Kind: core.Upstream, Detail: "blender finished but produced neither render.png nor scene.glb"}
	}
	return ids, nil
}

func blenderNilExecutor(v BlenderExecutor) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	}
	return false
}

func blenderPathJoin(root, child string) string {
	if root == "" {
		return child
	}
	return joinCapturedProductPath(root, child)
}

// linkContext joins its cancellation callback before the admitted operation
// drops its WaitGroup reference. Accepted render workers use s.ctx separately.
func (s *BlenderService) linkContext(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	stop := context.AfterFunc(s.ctx, func() { cancel(); close(done) })
	return ctx, func() {
		cancel()
		if !stop() {
			<-done
		}
	}
}

func (s *BlenderService) recordOwnershipError(err error) {
	if err == nil {
		return
	}
	var unproved blenderOwnershipError
	if errors.As(err, &unproved) || errors.Is(err, syscall.ECHILD) {
		s.mu.Lock()
		s.ownershipErr = errors.Join(s.ownershipErr, err)
		s.mu.Unlock()
	}
}
