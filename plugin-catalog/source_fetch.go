package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/version"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

const (
	sourceRepoPrefix       = "itzikiusa/otto-plugin-"
	maxSourceDownloadBytes = 128 * 1024 * 1024
	maxSourceExpandedBytes = 512 * 1024 * 1024
	maxSourceFileBytes     = 64 * 1024 * 1024
	maxSourceEntries       = 30_000
)

var (
	gitCommitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
	stableGoVersion  = regexp.MustCompile(`^go[0-9]+\.[0-9]+(?:\.[0-9]+)?$`)
)

type releaseSource struct {
	Dir    string
	Commit string
}

type sourceReference struct {
	repo, tag, commit string
	object            gitObject
}

func resolveReleaseSource(ctx context.Context, repo, tag string) (sourceReference, error) {
	slug, ok := strings.CutPrefix(repo, sourceRepoPrefix)
	if !ok || !slices.Contains(plugins, slug) || len(tag) > 128 || !versionPattern.MatchString(tag) {
		return sourceReference{}, errors.New("source repository or release tag is outside the first-party catalog")
	}
	api := "repos/" + repo + "/"
	var commit struct{ SHA string }
	if err := sourceGitHubJSON(ctx, api+"commits/"+tag, &commit); err != nil {
		return sourceReference{}, err
	}
	tagObject, err := sourceTagObject(ctx, api, tag)
	if err != nil {
		return sourceReference{}, err
	}
	tagCommit, err := peelSourceTag(ctx, api, tagObject)
	if err != nil {
		return sourceReference{}, err
	}
	if tagCommit != commit.SHA {
		return sourceReference{}, errors.New("GitHub release tag and resolved commit disagree")
	}
	return sourceReference{repo: repo, tag: tag, commit: tagCommit, object: tagObject}, nil
}

func (ref sourceReference) checkTag(ctx context.Context) error {
	current, err := sourceTagObject(ctx, "repos/"+ref.repo+"/", ref.tag)
	if err != nil {
		return err
	}
	if current != ref.object {
		return errors.New("GitHub release tag changed while preparing its source")
	}
	return nil
}

// fetchResolvedSource materializes a previously verified published tag in a
// private scratch directory. The caller removes scratch after use.
func fetchResolvedSource(ctx context.Context, ref sourceReference, scratch string) (releaseSource, error) {
	if !filepath.IsAbs(scratch) {
		return releaseSource{}, errors.New("source scratch directory must be absolute")
	}
	if err := requireDirectory(scratch); err != nil {
		return releaseSource{}, err
	}

	stage, err := os.MkdirTemp(scratch, "source-")
	if err != nil {
		return releaseSource{}, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(stage)
		}
	}()
	archive := filepath.Join(stage, "archive.tar.gz")
	if err := downloadSource(ctx, "repos/"+ref.repo+"/tarball/"+ref.commit, archive); err != nil {
		return releaseSource{}, err
	}
	checkout := filepath.Join(stage, "checkout")
	if err := os.Mkdir(checkout, 0700); err != nil {
		return releaseSource{}, err
	}
	if err := extractSource(ctx, archive, checkout, ref.commit, maxSourceExpandedBytes); err != nil {
		return releaseSource{}, fmt.Errorf("extract %s %s source: %w", ref.repo, ref.tag, err)
	}
	if err := os.Remove(archive); err != nil {
		return releaseSource{}, err
	}
	// Validate the exact tag identity again after downloading by commit.
	if err := ref.checkTag(ctx); err != nil {
		return releaseSource{}, err
	}
	keep = true
	return releaseSource{Dir: checkout, Commit: ref.commit}, nil
}

func sourceGitHubJSON(ctx context.Context, endpoint string, out any) error {
	data, err := runGH(ctx, "api", "--hostname", "github.com", endpoint)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("read GitHub source metadata: %w", err)
	}
	return nil
}

type gitObject struct {
	Type string
	SHA  string
}

func sourceTagObject(ctx context.Context, api, tag string) (gitObject, error) {
	var reference struct {
		Ref    string
		Object gitObject
	}
	if err := sourceGitHubJSON(ctx, api+"git/ref/tags/"+tag, &reference); err != nil {
		return gitObject{}, err
	}
	if reference.Ref != "refs/tags/"+tag {
		return gitObject{}, errors.New("GitHub returned a different release tag")
	}
	return reference.Object, nil
}

func peelSourceTag(ctx context.Context, api string, object gitObject) (string, error) {
	for range 8 {
		if !gitCommitPattern.MatchString(object.SHA) {
			return "", errors.New("invalid Git object SHA in release tag")
		}
		if object.Type == "commit" {
			return object.SHA, nil
		}
		if object.Type != "tag" {
			return "", errors.New("release tag does not point to a Git commit")
		}
		var annotated struct {
			SHA    string
			Object gitObject
		}
		if err := sourceGitHubJSON(ctx, api+"git/tags/"+object.SHA, &annotated); err != nil {
			return "", err
		}
		if annotated.SHA != object.SHA {
			return "", errors.New("GitHub returned a different annotated tag object")
		}
		object = annotated.Object
	}
	return "", errors.New("too many levels in annotated release tag")
}

func downloadSource(ctx context.Context, endpoint, filename string) error {
	file, err := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	cmd := ghCommand(ctx, "api", "--hostname", "github.com", endpoint)
	cmd.Stdout = &boundedDownload{Writer: file, remaining: maxSourceDownloadBytes}
	if err := errors.Join(cmd.Run(), file.Close()); err != nil {
		return fmt.Errorf("download GitHub source archive: %w", err)
	}
	return nil
}

func extractSource(ctx context.Context, filename, checkout, commit string, maxExpanded int64) error {
	file, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer gz.Close()
	input := &io.LimitedReader{R: gz, N: maxExpanded + 1}
	archive := tar.NewReader(input)
	root, err := os.OpenRoot(checkout)
	if err != nil {
		return err
	}
	defer root.Close()

	entries := make(map[string]bool)
	spellings := make(map[string]string)
	var top string
	for i := 0; ; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if i >= maxSourceEntries {
			return errors.New("source archive exceeds entry limit")
		}
		// Git archives can start with a global PAX record identifying the
		// commit. Treat it as metadata only and verify any claimed commit.
		if header.Typeflag == tar.TypeXGlobalHeader && i == 0 {
			if header.Name != "pax_global_header" || len(header.PAXRecords) != 1 || header.PAXRecords["comment"] != commit {
				return errors.New("source archive Git commit metadata disagrees with the resolved commit")
			}
			continue
		}
		directory := header.Typeflag == tar.TypeDir
		if !directory && header.Typeflag != tar.TypeReg || header.Linkname != "" {
			return fmt.Errorf("unsupported source archive entry %q", header.Name)
		}
		if header.Size < 0 || header.Size > maxSourceFileBytes || directory && header.Size != 0 {
			return fmt.Errorf("invalid source archive entry size for %q", header.Name)
		}
		for key := range header.PAXRecords {
			if strings.HasPrefix(key, "GNU.sparse.") {
				return fmt.Errorf("unsupported sparse source archive entry %q", header.Name)
			}
		}

		name := header.Name
		if directory {
			name = strings.TrimSuffix(name, "/")
		}
		if !validSourceArchivePath(name) || entries[name] {
			return fmt.Errorf("invalid or duplicate source archive path %q", header.Name)
		}
		entries[name] = true
		prefix, rel, nested := strings.Cut(name, "/")
		if top == "" {
			top = prefix
		}
		if prefix != top || !nested && !directory {
			return errors.New("source archive must have a single enclosing directory")
		}
		if !nested {
			continue
		}
		for path, remainder := "", rel; remainder != ""; {
			part, rest, _ := strings.Cut(remainder, "/")
			path += "/" + part
			lower := strings.ToLower(path)
			previous, exists := spellings[lower]
			if exists && previous != path {
				return fmt.Errorf("source archive paths collide across platforms: %q and %q", previous, path)
			}
			if !exists {
				if len(spellings) >= maxSourceEntries {
					return errors.New("source archive exceeds entry limit including implicit directories")
				}
				spellings[lower] = path
			}
			remainder = rest
		}
		local, err := filepath.Localize(rel)
		if err != nil {
			return err
		}
		if directory {
			if err := root.MkdirAll(local, 0700); err != nil {
				return err
			}
			continue
		}
		if err := root.MkdirAll(filepath.Dir(local), 0700); err != nil {
			return err
		}
		out, err := root.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, archive)
		if err := errors.Join(copyErr, out.Close()); err != nil {
			return err
		}
	}
	if top == "" {
		return errors.New("empty source archive")
	}
	// Read through the gzip checksum and allow standard tar padding only.
	var padding [4096]byte
	for {
		n, err := input.Read(padding[:])
		if len(bytes.Trim(padding[:n], "\x00")) > 0 {
			return errors.New("unexpected payload after end of source tar archive")
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if input.N < 1 {
		return errors.New("source archive exceeds expanded size limit")
	}
	return nil
}

func validSourceArchivePath(name string) bool {
	if len(name) > 1024 || strings.Count(name, "/") > 32 || !fs.ValidPath(name) || name == "." ||
		strings.ContainsAny(name, "\\:\"<>|?*") || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

// buildReleaseWorker compiles the conventional main package for this host.
// The caller owns the destination's private staging directory.
func buildReleaseWorker(ctx context.Context, source releaseSource, slug, destination string) error {
	if !slices.Contains(plugins, slug) || !gitCommitPattern.MatchString(source.Commit) {
		return errors.New("worker build requires a first-party plugin and resolved commit")
	}
	if !filepath.IsAbs(source.Dir) || !filepath.IsAbs(destination) {
		return errors.New("source and worker staging paths must be absolute")
	}
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return fmt.Errorf("worker staging path %s: %w", destination, err)
	}
	if _, err := readRegular(filepath.Join(source.Dir, "go.mod"), 1<<20); err != nil {
		return fmt.Errorf("read release root module: %w", err)
	}
	env := []string{
		"CGO_ENABLED=0", "GOOS=" + runtime.GOOS, "GOARCH=" + runtime.GOARCH,
		"GOENV=off", "GOWORK=off", "GOTOOLCHAIN=local", "GOAUTH=off",
		"GOPROXY=https://proxy.golang.org", "GOSUMDB=sum.golang.org", "GOVCS=*:off",
	}
	for _, name := range []string{"HOME", "USERPROFILE", "LOCALAPPDATA", "SystemRoot", "WINDIR", "TMPDIR", "TEMP", "TMP"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	goBinary, err := localGoBinary(ctx, source.Dir, env)
	if err != nil {
		return err
	}
	goCommand := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, goBinary, args...)
		cmd.Dir = source.Dir
		cmd.Env = env
		return cmd
	}

	var metadata bytes.Buffer
	command := goCommand("mod", "edit", "-json")
	command.Stdout = &boundedDownload{Writer: &metadata, remaining: 1 << 20}
	if err := runSourceGo(command); err != nil {
		return fmt.Errorf("read release Go module metadata: %w", err)
	}
	var module struct {
		Module    struct{ Path string }
		Go        string
		Toolchain string
		Replace   []struct {
			New struct{ Path, Version string }
		}
	}
	if err := json.Unmarshal(metadata.Bytes(), &module); err != nil {
		return fmt.Errorf("decode release Go module metadata: %w", err)
	}
	if module.Module.Path != "github.com/"+sourceRepoPrefix+slug || module.Go != "1.27" || module.Toolchain != "" {
		return errors.New("release must declare its first-party root module and go 1.27 without a toolchain directive")
	}
	for _, replacement := range module.Replace {
		if replacement.New.Version != "" {
			continue
		}
		rel := filepath.Clean(filepath.FromSlash(replacement.New.Path))
		if !filepath.IsLocal(rel) {
			return fmt.Errorf("Go module replacement %q leaves the release source directory", replacement.New.Path)
		}
		if _, err := readRegular(filepath.Join(source.Dir, rel, "go.mod"), 1<<20); err != nil {
			return fmt.Errorf("read checked-in Go module replacement %q: %w", replacement.New.Path, err)
		}
	}
	if err := runSourceGo(goCommand("mod", "verify")); err != nil {
		return fmt.Errorf("verify release module dependencies: %w", err)
	}

	stage, err := os.MkdirTemp(filepath.Dir(destination), ".worker-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	output := filepath.Join(stage, filepath.Base(destination))
	command = goCommand("build", "-mod=readonly", "-buildvcs=false", "-trimpath", "-buildmode=exe",
		"-ldflags=-s -w", "-o", output, "./cmd/otto-plugin-"+slug)
	if err := runSourceGo(command); err != nil {
		return fmt.Errorf("build release worker for %s/%s: %w", runtime.GOOS, runtime.GOARCH, err)
	}
	info, err := os.Lstat(output)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBinaryBytes {
		return errors.New("invalid release worker build output")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Link(output, destination)
}

func localGoBinary(ctx context.Context, dir string, env []string) (string, error) {
	name := "go"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	// A login shell can expose multiple installed Go toolchains. Also try the
	// compiler that built the catalog if its local installation is still present.
	dirs := append(filepath.SplitList(os.Getenv("PATH")), filepath.Join(runtime.GOROOT(), "bin"))
	seen := make(map[string]struct{}, len(dirs))
	var selected, latest string
	probe := func(path, key string) string {
		command := exec.CommandContext(ctx, path, "env", key)
		command.Dir, command.Env = dir, env
		out, err := command.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	for _, binDir := range dirs {
		if !filepath.IsAbs(binDir) {
			continue
		}
		path := filepath.Join(binDir, name)
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			continue
		}
		got := probe(path, "GOVERSION")
		if stableGoVersion.MatchString(got) && version.Compare(got, latest) > 0 {
			selected, latest = path, got
		}
	}
	// Go's downloaded toolchains do not have to be present on PATH.
	if selected != "" {
		cache := probe(selected, "GOMODCACHE")
		if filepath.IsAbs(cache) {
			modules := filepath.Join(cache, "golang.org")
			entries, _ := os.ReadDir(modules)
			platform := "." + runtime.GOOS + "-" + runtime.GOARCH
			for _, entry := range entries {
				label, cached := strings.CutPrefix(entry.Name(), "toolchain@v0.0.1-")
				tag, sameHost := strings.CutSuffix(label, platform)
				if !entry.IsDir() || !cached || !sameHost || !stableGoVersion.MatchString(tag) ||
					version.Compare(tag, latest) <= 0 {
					continue
				}
				path := filepath.Join(modules, entry.Name(), "bin", name)
				if probe(path, "GOVERSION") == tag {
					selected, latest = path, tag
				}
			}
		}
	}
	if version.Compare(latest, "go1.27") < 0 {
		return "", errors.New("install a stable Go 1.27 or newer toolchain and add it to PATH")
	}
	return selected, nil
}

func runSourceGo(cmd *exec.Cmd) error {
	var stderr bytes.Buffer
	cmd.Stderr = &boundedDownload{Writer: &stderr, remaining: 64 * 1024}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
