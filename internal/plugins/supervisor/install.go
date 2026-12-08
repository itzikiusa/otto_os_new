package supervisor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"otto/internal/core"
	"otto/internal/plugins/protocol"
	"otto/internal/transcript"
)

// Install installs files and rotates the registry token, but never starts the
// plugin. Authorization and audit events belong to the HTTP service boundary.
func (m *Manager) Install(ctx context.Context, source string) (protocol.Record, error) {
	m.lifecycle.Lock()
	defer m.lifecycle.Unlock()
	if err := m.checkOpen(); err != nil {
		return protocol.Record{}, err
	}
	source = strings.TrimSpace(source)
	if err := os.MkdirAll(m.cfg.PluginsHome, 0700); err != nil {
		return protocol.Record{}, err
	}
	var dir string
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") || strings.HasSuffix(source, ".git") {
		name := sourceCloneDirectoryName(source)
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
			return protocol.Record{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unsafe repo name %q", name)}
		}
		parsed, err := url.Parse(source)
		if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return protocol.Record{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unsupported plugin source URL %q", source)}
		}
		dir = transcript.JoinPath(m.cfg.PluginsHome, name)
		if err := m.deps.Clone(ctx, parsed.String(), dir); err != nil {
			return protocol.Record{}, err
		}
	} else {
		manifest, err := loadManifest(source)
		if err != nil {
			return protocol.Record{}, err
		}
		if err := m.repo.SetEnabled(ctx, manifest.Slug, false); err != nil {
			return protocol.Record{}, err
		}
		if err := m.stop(ctx, manifest.Slug); err != nil {
			return protocol.Record{}, err
		}
		dir = transcript.JoinPath(m.cfg.PluginsHome, manifest.Slug)
		from, fromErr := filepath.EvalSymlinks(source)
		to, toErr := filepath.EvalSymlinks(dir)
		same := false
		if fromErr == nil && toErr == nil {
			a, _ := filepath.Abs(from)
			b, _ := filepath.Abs(to)
			same = a == b
		}
		if !same {
			if err := copyDir(ctx, source, dir, map[string]bool{}); err != nil {
				return protocol.Record{}, err
			}
		}
	}
	manifest, err := loadManifest(dir)
	if err != nil {
		return protocol.Record{}, err
	}
	if err := m.repo.SetEnabled(ctx, manifest.Slug, false); err != nil {
		return protocol.Record{}, err
	}
	if err := m.stop(ctx, manifest.Slug); err != nil {
		return protocol.Record{}, err
	}
	return m.repo.Upsert(ctx, protocol.Record{Slug: manifest.Slug, Name: manifest.Name, Icon: manifest.Icon, Version: manifest.Version, Description: manifest.Description, Exec: manifest.Exec, Source: dir, UIDir: manifest.UI, Health: manifest.HealthPath(), Token: m.deps.NewToken(), InstalledAt: m.deps.Now().UTC().Format(time.RFC3339Nano)})
}

// Source plugins.rs uses trim_end_matches(".git"), which removes every
// contiguous suffix occurrence after selecting the final URL component.
func sourceCloneDirectoryName(source string) string {
	name := strings.TrimRight(source, "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	for strings.HasSuffix(name, ".git") {
		name = strings.TrimSuffix(name, ".git")
	}
	return name
}

func loadManifest(dir string) (protocol.Manifest, error) {
	raw, err := os.ReadFile(transcript.JoinPath(dir, "otto-plugin.json"))
	if err != nil {
		return protocol.Manifest{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("read plugin manifest: %v", err)}
	}
	if !utf8.Valid(raw) {
		return protocol.Manifest{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("read %s: stream did not contain valid UTF-8", transcript.JoinPath(dir, "otto-plugin.json"))}
	}
	manifest, err := protocol.ParseManifest(raw)
	if err != nil {
		return protocol.Manifest{}, core.Error{Kind: core.Invalid, Detail: err.Error()}
	}
	return manifest, nil
}

// copyDir preserves executable permissions and source content while skipping
// heavy build/VCS directories. A symlink cycle is refused rather than recursing
// forever; regular symlink targets are copied, matching source fs::copy behavior.
func copyDir(ctx context.Context, source, dest string, ancestors map[string]bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	canonical, err := filepath.EvalSymlinks(source)
	if err != nil {
		return err
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil {
		return err
	}
	if ancestors[canonical] {
		return errors.New("plugin source directory has a symlink cycle")
	}
	ancestors[canonical] = true
	defer delete(ancestors, canonical)
	// Avoid recursively including the destination when installing a source that
	// happens to contain its plugins-home. Ordinary local packages are unaffected.
	absDest, err := physicalCopyDestination(dest)
	if err != nil {
		return err
	}
	if rel, err := filepath.Rel(canonical, absDest); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("plugin install destination must not be inside its source")
	}
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dest, info.Mode().Perm()); err != nil {
		return err
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if name == ".git" || name == "node_modules" || name == "target" {
			continue
		}
		from, to := transcript.JoinPath(source, name), transcript.JoinPath(dest, name)
		info, err := os.Stat(from)
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := copyDir(ctx, from, to, ancestors); err != nil {
				return err
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("plugin source contains non-regular file %s", from)
		}
		if err := copyFile(from, to, info.Mode()); err != nil {
			return err
		}
	}
	return nil
}
func copyFile(from, to string, mode os.FileMode) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dest, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode.Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(dest, src)
	chmodErr := dest.Chmod(mode.Perm())
	return errors.Join(copyErr, chmodErr, dest.Close())
}

// The destination's parent exists before every Install copy: plugins-home is
// created first, and recursive parents are created before visiting children.
// Resolve that physical parent before the containment check, retaining any
// legitimate symlink/.. spelling instead of choosing a different sibling.
func physicalCopyDestination(dest string) (string, error) {
	canonical, err := filepath.EvalSymlinks(dest)
	if err == nil {
		return filepath.Abs(canonical)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	parent := transcript.ParentPath(dest)
	if parent == nil {
		return "", err
	}
	directory := *parent
	if directory == "" {
		directory = "."
	}
	canonical, err = filepath.EvalSymlinks(directory)
	if err != nil {
		return "", err
	}
	name := dest[strings.LastIndex(dest, "/")+1:]
	return filepath.Abs(transcript.JoinPath(canonical, name))
}
