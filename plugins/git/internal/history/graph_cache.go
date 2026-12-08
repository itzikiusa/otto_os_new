package history

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

const (
	graphCacheBytes      = 16 << 20
	graphCacheRepos      = 8
	graphSnapshotBytes   = 4 << 20
	graphSnapshotEntries = 4096
)

type graphCacheState struct {
	digest  [32]byte
	gitPath string
	git     fs.FileInfo
	files   []fs.FileInfo
}

func (s graphCacheState) equal(other graphCacheState) bool {
	return s.digest == other.digest && s.gitPath == other.gitPath &&
		os.SameFile(s.git, other.git) && s.git.Size() == other.git.Size() && s.git.ModTime() == other.git.ModTime()
}

func (s graphCacheState) stable(other graphCacheState) bool {
	return s.equal(other) && slices.EqualFunc(s.files, other.files, func(a, b fs.FileInfo) bool {
		return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime() == b.ModTime()
	})
}

type graphCacheEntry struct {
	path  string
	repo  fs.FileInfo
	state graphCacheState
	rows  []CommitInfo
	bytes int
}

type graphCacheStore struct {
	sync.Mutex
	entries []graphCacheEntry
	bytes   int
}

var graphCache graphCacheStore

func (c *graphCacheStore) load(path string, repo fs.FileInfo, state graphCacheState) ([]CommitInfo, bool) {
	c.Lock()
	defer c.Unlock()
	for i, entry := range c.entries {
		if entry.path == path && os.SameFile(entry.repo, repo) && entry.state.equal(state) {
			copy(c.entries[i:], c.entries[i+1:])
			c.entries[len(c.entries)-1] = entry
			return entry.rows, true
		}
	}
	return nil, false
}

func (c *graphCacheStore) store(path string, repo fs.FileInfo, state graphCacheState, rows []CommitInfo, rawSize int) bool {
	// The raw stream covers the strings kept by the parsed DTOs and up to
	// three bytes per input byte for invalid UTF-8 replacement. Include slice
	// storage and deliberately overestimate the row footprint.
	size := len(path) + len(state.gitPath) + 512 + 3*rawSize + 192*len(rows)
	for _, row := range rows {
		size += 16 * (cap(row.Parents) + cap(row.Refs))
	}
	if size > graphCacheBytes {
		return false
	}
	// File identities protect the first load from concurrent replacement.
	// Future hits only need the complete content fingerprint.
	state.files = nil
	c.Lock()
	defer c.Unlock()
	for i, entry := range c.entries {
		if entry.path == path {
			c.bytes -= entry.bytes
			c.entries = slices.Delete(c.entries, i, i+1)
			break
		}
	}
	for len(c.entries) >= graphCacheRepos || c.bytes+size > graphCacheBytes {
		c.bytes -= c.entries[0].bytes
		c.entries = slices.Delete(c.entries, 0, 1)
	}
	c.entries = append(c.entries, graphCacheEntry{path, repo, state, rows, size})
	c.bytes += size
	return true
}

func copyGraphPage(rows []CommitInfo) []CommitInfo {
	page := slices.Clone(rows)
	for i := range page {
		page[i].Parents = slices.Clone(page[i].Parents)
		page[i].Refs = slices.Clone(page[i].Refs)
	}
	return page
}

type graphMetadata struct {
	hash      hash.Hash
	remaining int
	entries   int
	files     []fs.FileInfo
}

func (g *LocalGit) graphSnapshot(ctx context.Context, dir *os.Root) (graphCacheState, bool) {
	gitPath, err := exec.LookPath("git")
	if err != nil || !filepath.IsAbs(gitPath) {
		return graphCacheState{}, false
	}
	gitInfo, err := os.Stat(gitPath)
	if err != nil || !gitInfo.Mode().IsRegular() {
		return graphCacheState{}, false
	}
	configs, ok := g.graphExternalConfigs(ctx, gitPath, gitInfo)
	if !ok {
		return graphCacheState{}, false
	}
	meta := graphMetadata{hash: sha256.New(), remaining: graphSnapshotBytes, entries: graphSnapshotEntries}
	for _, name := range []string{"HEAD", "packed-refs", "config", "config.worktree"} {
		config := name == "config" || name == "config.worktree"
		if !meta.file(dir, name, name, config) {
			return graphCacheState{}, false
		}
	}
	for _, name := range configs {
		if !meta.externalConfig(name) {
			return graphCacheState{}, false
		}
	}
	if !meta.refs(ctx, dir, "refs") {
		return graphCacheState{}, false
	}
	// These inputs can redirect traversal or name objects outside this store.
	// Recheck eligibility after reading the snapshot, for cache hits and misses.
	if !graphLayoutEligible(dir) {
		return graphCacheState{}, false
	}
	for _, name := range []string{"objects/info/alternates", "objects/info/http-alternates"} {
		if _, err := dir.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			return graphCacheState{}, false
		}
	}
	return graphCacheState{[32]byte(meta.hash.Sum(nil)), gitPath, gitInfo, meta.files}, ctx.Err() == nil
}

func (m *graphMetadata) record(path string, kind byte, data []byte) bool {
	m.remaining -= len(path) + len(data) + 17
	if m.remaining < 0 {
		return false
	}
	var prefix [17]byte
	prefix[0] = kind
	binary.BigEndian.PutUint64(prefix[1:9], uint64(len(path)))
	binary.BigEndian.PutUint64(prefix[9:], uint64(len(data)))
	m.hash.Write(prefix[:])
	m.hash.Write([]byte(path))
	m.hash.Write(data)
	return true
}

func (m *graphMetadata) file(dir *os.Root, name, key string, config bool) bool {
	info, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return m.record(key, 'm', nil)
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > int64(m.remaining) {
		return false
	}
	file, err := openUntracked(dir, name)
	if err != nil {
		return false
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(m.remaining)+1))
	if err != nil || len(data) > m.remaining {
		return false
	}
	after, err := file.Stat()
	if err != nil || opened.ModTime() != after.ModTime() || opened.Size() != after.Size() {
		return false
	}
	m.files = append(m.files, opened)
	if config {
		lower := bytes.ToLower(data)
		if bytes.Contains(lower, []byte("include")) || bytes.Contains(lower, []byte("promisor")) {
			return false
		}
	}
	return m.record(key, 'f', data)
}

func (m *graphMetadata) externalConfig(path string) bool {
	if path == os.DevNull {
		return m.record(path, 'n', nil)
	}
	dir, err := os.OpenRoot(filepath.Dir(path))
	if errors.Is(err, fs.ErrNotExist) {
		return m.record(path, 'm', nil)
	}
	if err != nil {
		return false
	}
	defer dir.Close()
	return m.file(dir, filepath.Base(path), path, true)
}

func (m *graphMetadata) refs(ctx context.Context, dir *os.Root, name string) bool {
	if ctx.Err() != nil || m.entries == 0 {
		return false
	}
	m.entries--
	info, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) && name == "refs" {
		return m.record(name, 'm', nil)
	}
	if err != nil || strings.Count(name, "/") >= 100 {
		return false
	}
	if !info.IsDir() {
		return m.file(dir, name, name, false)
	}
	file, err := openUntracked(dir, name)
	if err != nil {
		return false
	}
	m.files = append(m.files, info)
	entries, err := file.ReadDir(m.entries + 1)
	file.Close()
	if err != nil && !errors.Is(err, io.EOF) || len(entries) > m.entries || !m.record(name, 'd', nil) {
		return false
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, entry := range entries {
		if !m.refs(ctx, dir, name+"/"+entry.Name()) {
			return false
		}
	}
	return true
}

func (g *LocalGit) graphExternalConfigs(ctx context.Context, executable string, info fs.FileInfo) ([]string, bool) {
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, "GIT_") {
			continue
		}
		switch name {
		case "GIT_CONFIG_NOSYSTEM", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_GLOBAL",
			"GIT_CONFIG_PARAMETERS", "GIT_OPTIONAL_LOCKS", "GIT_TERMINAL_PROMPT", "GIT_PAGER",
			"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_AUTHOR_DATE",
			"GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "GIT_COMMITTER_DATE":
		default:
			// Overrides such as GIT_DIR, a namespace, or alternate object
			// directories require Git's normal uncached context resolution.
			return nil, false
		}
	}
	paths := []string{}
	switch strings.ToLower(os.Getenv("GIT_CONFIG_NOSYSTEM")) {
	case "1", "true", "yes", "on":
	case "", "0", "false", "no", "off":
		system, ok := g.graphSystemConfig(ctx, executable, info)
		if !ok {
			return nil, false
		}
		paths = append(paths, system)
	default:
		return nil, false
	}
	if global, set := os.LookupEnv("GIT_CONFIG_GLOBAL"); set {
		if !filepath.IsAbs(global) {
			return nil, false
		}
		return append(paths, global), true
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil, false
	}
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if xdg == "" {
		xdg = filepath.Join(home, ".config")
	}
	if !filepath.IsAbs(xdg) {
		return nil, false
	}
	return append(paths, filepath.Join(xdg, "git", "config"), filepath.Join(home, ".gitconfig")), true
}

var graphGitSystem struct {
	sync.Mutex
	executable string
	info       fs.FileInfo
	path       string
}

func (g *LocalGit) graphSystemConfig(ctx context.Context, executable string, info fs.FileInfo) (string, bool) {
	if system, set := os.LookupEnv("GIT_CONFIG_SYSTEM"); set {
		return system, filepath.IsAbs(system)
	}
	graphGitSystem.Lock()
	if graphGitSystem.executable == executable && os.SameFile(info, graphGitSystem.info) &&
		info.Size() == graphGitSystem.info.Size() && info.ModTime() == graphGitSystem.info.ModTime() {
		path := graphGitSystem.path
		graphGitSystem.Unlock()
		return path, true
	}
	graphGitSystem.Unlock()
	out, err := g.capture(ctx, []string{"var", "GIT_CONFIG_SYSTEM"}, 4096, false, nil, 0)
	path := strings.TrimSuffix(string(out.stdout), "\n")
	if err != nil || out.code != 0 || !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\n\r") {
		return "", false
	}
	graphGitSystem.Lock()
	graphGitSystem.executable, graphGitSystem.info, graphGitSystem.path = executable, info, path
	graphGitSystem.Unlock()
	return path, true
}
