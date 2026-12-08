//go:build !otto_git_plugin_only

package backupgit

import (
	"context"
	"fmt"
	"github.com/google/uuid"
	"os"
	"otto/internal/backup/archivefs"
	"otto/internal/gitservice"
	"otto/internal/orderedjson"
	"otto/internal/redact"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

type Repository struct {
	path    string
	options gitservice.Options
}

func (r *Repository) Path() string { return r.path }
func OpenRepository(ctx context.Context, path string, options gitservice.Options) (*Repository, error) {
	if options.Lifecycle == nil {
		return nil, invalid("Git snapshot transport requires an actual lifecycle")
	}
	real, e := filepath.EvalSymlinks(path)
	if e != nil {
		return nil, invalid("Select an existing local Git repository")
	}
	real, e = filepath.Abs(real)
	if e != nil {
		return nil, invalid("Select an existing local Git repository")
	}
	if _, e = os.Stat(real); e != nil {
		return nil, invalid("Select an existing local Git repository")
	}
	r := &Repository{path: real, options: options}
	r.options.Environment = append([]string(nil), options.Environment...)
	top, e := r.git(ctx, "rev-parse", "--show-toplevel")
	if e != nil {
		return nil, e
	}
	r.path, e = filepath.EvalSymlinks(strings.TrimSuffix(top, "\n"))
	if e != nil {
		return nil, internal(e)
	}
	r.path, e = filepath.Abs(r.path)
	if e != nil {
		return nil, internal(e)
	}
	return r, nil
}
func (r *Repository) git(ctx context.Context, args ...string) (string, error) {
	remote := len(args) > 0 && (args[0] == "fetch" || args[0] == "push" || args[0] == "clone")
	argv := append([]string{"--literal-pathspecs", "-c", "core.hooksPath=/dev/null"}, args...)
	g := gitservice.New(r.path, r.options)
	defer g.Close()
	s, e := g.RunAutomation(ctx, argv, remote)
	if e != nil {
		return "", conflict(redact.RedactText(e.Error()).Value)
	}
	return s, nil
}
func (r *Repository) Status(ctx context.Context) (GitStatus, error) {
	optional := func(args ...string) *string {
		s, e := r.git(ctx, args...)
		if e != nil {
			return nil
		}
		v := strings.TrimSpace(s)
		return &v
	}
	head := optional("rev-parse", "--verify", "HEAD")
	branch := optional("symbolic-ref", "--quiet", "--short", "HEAD")
	upstream := optional("rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
	counts := []uint64{}
	if upstream != nil {
		raw, e := r.git(ctx, "rev-list", "--left-right", "--count", "HEAD...@{upstream}")
		if e != nil {
			return GitStatus{}, e
		}
		for _, f := range strings.Fields(raw) {
			if v, e := strconv.ParseUint(f, 10, 64); e == nil {
				counts = append(counts, v)
			}
		}
	}
	var ahead, behind uint64
	if len(counts) > 0 {
		ahead = counts[0]
	}
	if len(counts) > 1 {
		behind = counts[1]
	}
	dirty, e := r.git(ctx, "status", "--porcelain")
	if e != nil {
		return GitStatus{}, e
	}
	remote, e := r.git(ctx, "remote")
	if e != nil {
		return GitStatus{}, e
	}
	remotes := []string{}
	for _, line := range strings.Split(strings.TrimSuffix(remote, "\n"), "\n") {
		if line != "" {
			remotes = append(remotes, strings.TrimSuffix(line, "\r"))
		}
	}
	return GitStatus{r.path, head, branch, upstream, ahead, behind, dirty != "", remotes}, nil
}
func sameHead(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
func (r *Repository) requireHead(ctx context.Context, expected *string) (GitStatus, error) {
	s, e := r.Status(ctx)
	if e != nil {
		return s, e
	}
	if !sameHead(s.Head, expected) {
		return s, conflict("Repository HEAD changed; refresh its status before continuing")
	}
	return s, nil
}
func (r *Repository) Preview(ctx context.Context, s *Snapshot) (*ExportPreview, error) {
	release, e := lockRepository(ctx, r.path)
	if e != nil {
		return nil, e
	}
	defer release()
	return r.preview(ctx, s)
}
func (r *Repository) preview(ctx context.Context, s *Snapshot) (*ExportPreview, error) {
	old, e := existingManifest(r.path)
	if e != nil {
		return nil, e
	}
	desired := s.AllFiles()
	paths := map[string]bool{}
	for p := range desired {
		paths[p] = true
	}
	if old != nil {
		for p := range old.entries {
			paths[p] = true
		}
	}
	current := orderedjson.New()
	changes := []FileChange{}
	total := 0
	for _, p := range sortedKeys(paths) {
		if _, e = safePath(r.path, p); e != nil {
			return nil, e
		}
		b, e := archivefs.Read(r.path, p)
		if e != nil {
			return nil, e
		}
		total += len(b)
		if total > archivefs.MaxArchiveBytes {
			return nil, invalid("Existing snapshot exceeds 256 MiB")
		}
		var hash *string
		if b != nil {
			v := digest(b)
			hash = &v
		}
		if p != ManifestPath {
			var expected string
			owned := false
			if old != nil {
				expected, owned = old.entries[p]
			}
			if owned && (hash == nil || *hash != expected) {
				return nil, conflict(fmt.Sprintf("Previously exported file changed locally: %s. Commit or restore the Git snapshot before exporting again.", p))
			}
			if !owned && b != nil {
				return nil, conflict("Unowned file would be overwritten: " + p)
			}
		}
		action := "removed"
		if want, ok := desired[p]; ok {
			if b == nil {
				action = "added"
			} else if string(want) == string(b) {
				action = "unchanged"
			} else {
				action = "modified"
			}
		}
		changes = append(changes, FileChange{p, action, uint(len(desired[p]))})
		if hash == nil {
			current.Set(p, nil)
		} else {
			current.Set(p, *hash)
		}
	}
	status, e := r.Status(ctx)
	if e != nil {
		return nil, e
	}
	snapshotDigest := digest(s.manifest)
	tokenValue := orderedjson.New()
	tokenValue.Set("repo", r.path)
	tokenValue.Set("snapshot", snapshotDigest)
	if status.Head == nil {
		tokenValue.Set("head", nil)
	} else {
		tokenValue.Set("head", *status.Head)
	}
	tokenValue.Set("current", current)
	encoded, e := pretty(tokenValue)
	if e != nil {
		return nil, e
	}
	m, e := decodeManifest(s.manifest)
	if e != nil {
		return nil, e
	}
	a, _ := object(m.archive)
	list := func(key string) []string {
		out := []string{}
		values, _ := field(a, key).([]any)
		for _, v := range values {
			if s, ok := str(v); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return &ExportPreview{digest(encoded), snapshotDigest, status, changes, list("excluded"), list("reconnect")}, nil
}
func (r *Repository) Export(ctx context.Context, s *Snapshot, token string) (*ExportPreview, error) {
	release, e := lockRepository(ctx, r.path)
	if e != nil {
		return nil, e
	}
	defer release()
	return r.export(ctx, s, token)
}
func (r *Repository) export(ctx context.Context, s *Snapshot, token string) (*ExportPreview, error) {
	p, e := r.preview(ctx, s)
	if e != nil {
		return nil, e
	}
	if p.Token != token {
		return nil, conflict("Export preview is stale; preview the snapshot again")
	}
	desired := s.AllFiles()
	expected := map[string]*string{}
	for _, c := range p.Changes {
		b, e := archivefs.Read(r.path, c.Path)
		if e != nil {
			return nil, e
		}
		if b != nil {
			v := digest(b)
			expected[c.Path] = &v
		} else {
			expected[c.Path] = nil
		}
	}
	again, e := r.preview(ctx, s)
	if e != nil {
		return nil, e
	}
	if again.Token != token {
		return nil, conflict("Export preview is stale; preview again")
	}
	for _, c := range p.Changes {
		if c.Path == ManifestPath || c.Action == "unchanged" {
			continue
		}
		if _, e = safePath(r.path, c.Path); e != nil {
			return nil, e
		}
		if c.Action == "removed" {
			if expected[c.Path] == nil {
				return nil, conflict("Snapshot file disappeared")
			}
			e = archivefs.GitRemove(r.path, c.Path, *expected[c.Path])
		} else {
			e = archivefs.GitPublish(r.path, c.Path, desired[c.Path], expected[c.Path])
		}
		if e != nil {
			return nil, e
		}
	}
	if e = archivefs.GitPublish(r.path, ManifestPath, s.manifest, expected[ManifestPath]); e != nil {
		return nil, e
	}
	return r.preview(ctx, s)
}
func (r *Repository) Commit(ctx context.Context, expected *string, message, snapshotDigest string) (GitStatus, error) {
	release, e := lockRepository(ctx, r.path)
	if e != nil {
		return GitStatus{}, e
	}
	defer release()
	return r.commit(ctx, expected, message, snapshotDigest)
}
func (r *Repository) commit(ctx context.Context, expected *string, message, snapshotDigest string) (GitStatus, error) {
	if strings.TrimSpace(message) == "" || len(message) > 8192 {
		return GitStatus{}, invalid("Enter a commit message of 1–8192 bytes")
	}
	if _, e := r.requireHead(ctx, expected); e != nil {
		return GitStatus{}, e
	}
	if _, e := ReadSnapshot(r.path); e != nil {
		return GitStatus{}, e
	}
	b, e := archivefs.Read(r.path, ManifestPath)
	if e != nil {
		return GitStatus{}, e
	}
	if b == nil {
		return GitStatus{}, invalid("Snapshot manifest is missing")
	}
	if digest(b) != snapshotDigest {
		return GitStatus{}, conflict("Snapshot changed; preview it before committing")
	}
	m, e := existingManifest(r.path)
	if e != nil {
		return GitStatus{}, e
	}
	if m == nil {
		return GitStatus{}, invalid("Export a snapshot first")
	}
	paths := map[string]bool{ManifestPath: true}
	for p := range m.entries {
		paths[p] = true
	}
	if previous, e := r.git(ctx, "show", "HEAD:"+ManifestPath); e == nil {
		if old, e := decodeManifest([]byte(previous)); e == nil {
			for p := range old.entries {
				if _, e := safePath(r.path, p); e != nil {
					return GitStatus{}, e
				}
				if !(p == AttributesPath || strings.HasPrefix(p, Directory+"/config/") || strings.HasPrefix(p, Directory+"/files/")) {
					return GitStatus{}, invalid("Invalid previous snapshot path")
				}
				paths[p] = true
			}
		}
	}
	spec, e := os.CreateTemp("", "otto-snapshot-pathspec-")
	if e != nil {
		return GitStatus{}, internal(e)
	}
	defer cleanupOwnedTemp(spec)()
	defer spec.Close()
	for _, p := range sortedKeys(paths) {
		if _, e = spec.Write(append([]byte(p), 0)); e != nil {
			return GitStatus{}, internal(e)
		}
	}
	if e = spec.Close(); e != nil {
		return GitStatus{}, internal(e)
	}
	option := "--pathspec-from-file=" + spec.Name()
	if _, e = r.git(ctx, "add", "-A", option, "--pathspec-file-nul"); e != nil {
		return GitStatus{}, e
	}
	if _, e = r.git(ctx, "commit", "--only", "-m", message, option, "--pathspec-file-nul"); e != nil {
		return GitStatus{}, e
	}
	return r.Status(ctx)
}

// Only unlink this call's successfully created tempfile if its inode still owns
// the name. Retain its initial stat because Git must open the closed file.
func cleanupOwnedTemp(f *os.File) func() {
	owned, e := f.Stat()
	return func() {
		if e != nil {
			return
		}
		current, err := os.Lstat(f.Name())
		if err == nil && os.SameFile(owned, current) {
			_ = os.Remove(f.Name())
		}
	}
}

func (r *Repository) Sync(ctx context.Context, expected *string, action, remote string) (GitStatus, error) {
	release, e := lockRepository(ctx, r.path)
	if e != nil {
		return GitStatus{}, e
	}
	defer release()
	return r.sync(ctx, expected, action, remote)
}
func (r *Repository) sync(ctx context.Context, expected *string, action, remote string) (GitStatus, error) {
	current, e := r.requireHead(ctx, expected)
	if e != nil {
		return GitStatus{}, e
	}
	found := false
	for _, name := range current.Remotes {
		found = found || name == remote
	}
	if !found || strings.HasPrefix(remote, "-") {
		return GitStatus{}, invalid("Choose a configured Git remote")
	}
	if current.Branch == nil {
		return GitStatus{}, conflict("Check out a branch before synchronizing")
	}
	switch action {
	case "fetch":
		_, e = r.git(ctx, "fetch", "--", remote)
	case "push":
		if expected == nil {
			return GitStatus{}, invalid("Commit before pushing")
		}
		_, e = r.git(ctx, "push", "--", remote, *expected+":refs/heads/"+*current.Branch)
	case "pull":
		if current.Dirty {
			return GitStatus{}, conflict("Commit or stash repository changes before pulling")
		}
		reference := "refs/otto-sync/" + uuid.NewString()
		refspec := "refs/heads/" + *current.Branch + ":" + reference
		result := func() error {
			if _, e := r.git(ctx, "fetch", "--no-write-fetch-head", "--no-tags", "--", remote, refspec); e != nil {
				return e
			}
			target, e := r.git(ctx, "rev-parse", "--verify", reference)
			if e != nil {
				return e
			}
			latest, e := r.requireHead(ctx, expected)
			if e != nil {
				return e
			}
			if latest.Dirty || !sameHead(latest.Branch, current.Branch) {
				return conflict("Repository changed during fetch; refresh before pulling")
			}
			_, e = r.git(ctx, "merge", "--ff-only", "--no-edit", strings.TrimSpace(target))
			return e
		}()
		_, cleanup := r.git(ctx, "update-ref", "-d", reference)
		if result != nil {
			return GitStatus{}, result
		}
		e = cleanup
	default:
		return GitStatus{}, invalid("Sync action must be fetch, pull, or push")
	}
	if e != nil {
		return GitStatus{}, e
	}
	return r.Status(ctx)
}

type repoLock struct {
	gate       chan struct{}
	references int
}

var locks = struct {
	sync.Mutex
	entries map[string]*repoLock
}{entries: map[string]*repoLock{}}

func lockRepository(ctx context.Context, path string) (func(), error) {
	if e := ctx.Err(); e != nil {
		return nil, context.Cause(ctx)
	}
	locks.Lock()
	slot := locks.entries[path]
	if slot == nil {
		slot = &repoLock{gate: make(chan struct{}, 1)}
		slot.gate <- struct{}{}
		locks.entries[path] = slot
	}
	slot.references++
	locks.Unlock()
	drop := func() {
		locks.Lock()
		slot.references--
		if slot.references == 0 {
			delete(locks.entries, path)
		}
		locks.Unlock()
	}
	select {
	case <-ctx.Done():
		drop()
		return nil, context.Cause(ctx)
	case <-slot.gate:
	}
	var once sync.Once
	release := func() { once.Do(func() { slot.gate <- struct{}{}; drop() }) }
	if e := ctx.Err(); e != nil {
		release()
		return nil, context.Cause(ctx)
	}
	return release, nil
}
