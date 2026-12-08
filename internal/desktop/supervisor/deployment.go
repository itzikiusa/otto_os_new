package supervisor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

type artifactRecord struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Mode   uint32 `json:"mode"`
}
type artifactSet struct {
	id      string
	files   []Artifact
	records []artifactRecord
	peer    json.RawMessage
}

func digest(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }
func validDigest(v string) bool {
	raw, e := hex.DecodeString(v)
	return e == nil && len(raw) == 32 && strings.ToLower(v) == v
}
func validateArtifacts(files []Artifact) (artifactSet, error) {
	if len(files) == 0 {
		return artifactSet{}, errors.New("complete explicit artifacts required")
	}
	out := artifactSet{files: append([]Artifact(nil), files...)}
	sort.Slice(out.files, func(i, j int) bool { return out.files[i].Path < out.files[j].Path })
	seen := map[string]bool{}
	for _, file := range out.files {
		if file.Source == "" || !filepath.IsAbs(file.Source) || !fs.ValidPath(file.Path) || file.Path == "." || file.Path == "receipt.json" || seen[file.Path] || !validDigest(file.SHA256) {
			return out, errors.New("invalid/duplicate artifact identity")
		}
		if file.Path != "ottod" && file.Path != "otto-sql-ast" && file.Path != "otto-pty-holder" && file.Path != "otto-catalog" && !strings.HasPrefix(file.Path, "ui/") {
			return out, errors.New("artifact outside selected daemon/helper/UI set")
		}
		expected := fs.FileMode(0644)
		if file.Path == "ottod" || file.Path == "otto-sql-ast" || file.Path == "otto-pty-holder" || file.Path == "otto-catalog" {
			expected = 0755
		}
		if file.Mode != expected {
			return out, errors.New("unexpected artifact mode")
		}
		seen[file.Path] = true
		out.records = append(out.records, artifactRecord{file.Path, file.SHA256, uint32(file.Mode)})
		if err := verifyFile(file.Source, file.SHA256, 0); err != nil {
			return out, fmt.Errorf("verify supplied artifact %s: %w", file.Path, err)
		}
	}
	for _, required := range []string{"ottod", "otto-sql-ast", "ui/index.html"} {
		if !seen[required] {
			return out, errors.New("daemon/helper/UI index artifact missing")
		}
	}
	raw, _ := json.Marshal(out.records)
	out.id = digest(raw)
	return out, nil
}
func openRegular(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("artifact must be a regular file")
	}
	return f, nil
}
func verifyFile(path, expected string, mode fs.FileMode) error {
	f, err := openRegular(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if mode != 0 && st.Mode().Perm() != mode {
		return errors.New("artifact mode changed")
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != expected {
		return errors.New("artifact content hash changed")
	}
	return nil
}

// Do not lexically clean an explicitly supplied symlink/.. root before the OS
// resolves it. Once created/resolved, each deployment uses one canonical bin.
func ensureDir(dir string, mode fs.FileMode) error {
	if !filepath.IsAbs(dir) {
		return errors.New("absolute owned directory required")
	}
	prefix := ""
	for _, part := range strings.Split(dir, "/") {
		if part == "" {
			continue
		}
		prefix += "/" + part
		err := os.Mkdir(prefix, mode)
		if err != nil && !os.IsExist(err) {
			return err
		}
		st, err := os.Stat(prefix)
		if err != nil || !st.IsDir() {
			return errors.New("owned directory path is not a directory")
		}
	}
	return nil
}
func syncDirectory(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func atomicWrite(path string, raw []byte, mode fs.FileMode) error {
	parent := filepath.Dir(path)
	f, err := os.CreateTemp(parent, ".supervisor-write-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(raw)
	}
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	return syncDirectory(parent)
}
func atomicLink(parent, name, target string) error {
	f, err := os.CreateTemp(parent, ".supervisor-link-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Remove(tmp); err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err = os.Symlink(target, tmp); err != nil {
		return err
	}
	if err = os.Rename(tmp, filepath.Join(parent, name)); err != nil {
		return err
	}
	return syncDirectory(parent)
}
func readLinkOptional(path string) (string, error) {
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if st.Mode()&os.ModeSymlink == 0 {
		return "", errors.New("unowned legacy file requires explicit adoption")
	}
	return os.Readlink(path)
}
func generationTarget(target string) bool {
	return strings.HasPrefix(target, "versions/") && validDigest(strings.TrimPrefix(target, "versions/"))
}
func previousTarget(target string) bool {
	return strings.HasSuffix(target, "/ottod") && generationTarget(strings.TrimSuffix(target, "/ottod"))
}
func (s *Service) needsInstall() (bool, error) {
	current, err := readLinkOptional(rawJoin(s.options.DataDir, "bin/current"))
	if err != nil {
		return false, err
	}
	if current == "" {
		return true, nil
	}
	if !generationTarget(current) {
		return false, errors.New("unknown current generation")
	}
	bin, err := filepath.EvalSymlinks(rawJoin(s.options.DataDir, "bin"))
	if err != nil {
		return false, err
	}
	if err = s.verifyGeneration(filepath.Join(bin, current), strings.TrimPrefix(current, "versions/")); err != nil {
		return false, err
	}
	if current != "versions/"+s.set.id {
		return true, nil
	}
	_, hasCatalog := s.catalogArtifactSHA()
	if len(s.set.peer) != 0 || hasCatalog || s.options.DistributionSeed != nil {
		expected, err := s.plist(filepath.Join(bin, current))
		if err != nil {
			return false, err
		}
		actual, err := os.ReadFile(plistPath(s.options))
		if os.IsNotExist(err) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		return !bytes.Equal(actual, expected), nil
	}
	return false, nil
}
func (s *Service) verifyGeneration(dir, id string) error {
	raw, err := os.ReadFile(filepath.Join(dir, "receipt.json"))
	if err != nil {
		return err
	}
	var receipt struct {
		Schema int              `json:"schema"`
		ID     string           `json:"id"`
		Files  []artifactRecord `json:"files"`
		Peer   json.RawMessage  `json:"peer,omitempty"`
	}
	if json.Unmarshal(raw, &receipt) != nil || (receipt.Schema != 1 && receipt.Schema != 2) || receipt.ID != id {
		return errors.New("invalid generation receipt")
	}
	if (receipt.Schema == 1 && len(receipt.Peer) != 0) || (receipt.Schema == 2 && len(receipt.Peer) == 0) {
		return errors.New("invalid peer generation receipt")
	}
	if generationID(receipt.Files, receipt.Peer) != id {
		return errors.New("generation receipt identity changed")
	}
	expected := map[string]bool{"receipt.json": true}
	if receipt.Schema == 2 {
		if _, err := parsePeerDescriptor(receipt.Peer); err != nil {
			return err
		}
		expected[peerDescriptorName] = true
		raw, err := os.ReadFile(filepath.Join(dir, peerDescriptorName))
		if err != nil {
			return err
		}
		if !bytes.Equal(raw, receipt.Peer) {
			return errors.New("generation peer descriptor changed")
		}
		if err = verifyFile(filepath.Join(dir, peerDescriptorName), digest(raw), 0600); err != nil {
			return err
		}
	}
	for _, file := range receipt.Files {
		if !fs.ValidPath(file.Path) || file.Path == "." || expected[file.Path] || !validDigest(file.SHA256) {
			return errors.New("invalid generation file manifest")
		}
		expected[file.Path] = true
		if err = verifyFile(filepath.Join(dir, file.Path), file.SHA256, fs.FileMode(file.Mode)); err != nil {
			return err
		}
	}
	return filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			return nil
		}
		relative, _ := filepath.Rel(dir, p)
		if e.Type()&os.ModeSymlink != 0 || !expected[filepath.ToSlash(relative)] {
			return errors.New("unrecognized generation file")
		}
		return nil
	})
}
func (s *Service) stageGeneration(ctx context.Context, bin string) (string, error) {
	if s.options.Peer != nil {
		if err := verifyPeerArtifact(s.options.Peer.Desktop); err != nil {
			return "", err
		}
	}
	versions := filepath.Join(bin, "versions")
	if err := ensureDir(versions, 0700); err != nil {
		return "", err
	}
	final := filepath.Join(versions, s.set.id)
	if _, err := os.Lstat(final); err == nil {
		return final, s.verifyGeneration(final, s.set.id)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	stage, err := os.MkdirTemp(versions, ".stage-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	for _, artifact := range s.set.files {
		if err = ctx.Err(); err != nil {
			return "", err
		}
		src, e := openRegular(artifact.Source)
		if e != nil {
			return "", e
		}
		before, e := src.Stat()
		if e != nil {
			src.Close()
			return "", e
		}
		target := filepath.Join(stage, artifact.Path)
		if e = ensureDir(filepath.Dir(target), 0700); e != nil {
			src.Close()
			return "", e
		}
		dst, e := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, artifact.Mode)
		if e != nil {
			src.Close()
			return "", e
		}
		hash := sha256.New()
		_, copyErr := io.Copy(io.MultiWriter(dst, hash), src)
		after, statErr := src.Stat()
		closeErr := src.Close()
		modeErr := dst.Chmod(artifact.Mode)
		syncErr := dst.Sync()
		destinationClose := dst.Close()
		if e = errors.Join(copyErr, statErr, closeErr, modeErr, syncErr, destinationClose); e != nil {
			return "", e
		}
		if hex.EncodeToString(hash.Sum(nil)) != artifact.SHA256 || !os.SameFile(before, after) || before.Size() != after.Size() || before.ModTime() != after.ModTime() {
			return "", errors.New("artifact changed while staging")
		}
	}
	receipt := struct {
		Schema           int              `json:"schema"`
		ID               string           `json:"id"`
		Files            []artifactRecord `json:"files"`
		ReleaseCertified bool             `json:"release_certified"`
		Peer             json.RawMessage  `json:"peer,omitempty"`
	}{1, s.set.id, s.set.records, false, s.set.peer}
	if len(s.set.peer) != 0 {
		receipt.Schema = 2
		if err = atomicWrite(filepath.Join(stage, peerDescriptorName), s.set.peer, 0600); err != nil {
			return "", err
		}
	}
	raw, _ := json.Marshal(receipt)
	if err = atomicWrite(filepath.Join(stage, "receipt.json"), raw, 0600); err != nil {
		return "", err
	}
	if err = s.verifyGeneration(stage, s.set.id); err != nil {
		return "", err
	}
	if err = os.Rename(stage, final); err != nil {
		return "", err
	}
	if err = syncDirectory(versions); err != nil {
		return "", err
	}
	return final, nil
}
func (s *Service) binRoot() (string, error) {
	raw := rawJoin(s.options.DataDir, "bin")
	if err := ensureDir(raw, 0700); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(raw)
}
func (s *Service) fileLock(ctx context.Context, bin string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(bin, ".supervisor.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			f.Close()
			return nil, err
		}
		if err = s.clock.Sleep(ctx, 250*time.Millisecond); err != nil {
			f.Close()
			return nil, err
		}
	}
}

type deploymentJournal struct {
	Schema                              int    `json:"schema"`
	Phase                               string `json:"phase"`
	Label                               string `json:"label"`
	UID                                 uint32 `json:"uid"`
	Plist                               string `json:"plist"`
	OldCurrent, OldPrevious, NewCurrent string
	OldAlias                            string
	OldPlist, NewPlist                  []byte
	OldPlistPresent                     bool
}
type deployment struct {
	s       *Service
	bin     string
	j       deploymentJournal
	release func()
}

func (t *deployment) save(phase string) error {
	t.j.Phase = phase
	raw, err := json.Marshal(t.j)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(t.bin, "deployment.json"), raw, 0600)
}
func (t *deployment) unlock() {
	if t.release != nil {
		t.release()
		t.release = nil
	}
}
func (t *deployment) commit() error {
	defer t.unlock()
	if err := os.Remove(filepath.Join(t.bin, "deployment.json")); err != nil {
		return err
	}
	return syncDirectory(t.bin)
}
func (t *deployment) diskRestore() error {
	current, err := readLinkOptional(filepath.Join(t.bin, "current"))
	if err != nil {
		return err
	}
	if current != t.j.OldCurrent && current != t.j.NewCurrent {
		return errors.New("current changed outside recorded deployment")
	}
	previous, err := readLinkOptional(filepath.Join(t.bin, "ottod.prev"))
	if err != nil {
		return err
	}
	if previous != t.j.OldPrevious && !(t.j.OldCurrent != "" && previous == t.j.OldCurrent+"/ottod") {
		return errors.New("previous changed outside recorded deployment")
	}
	alias, err := readLinkOptional(filepath.Join(t.bin, "ottod"))
	if err != nil {
		return err
	}
	if alias != t.j.OldAlias && alias != "current/ottod" {
		return errors.New("daemon alias changed outside recorded deployment")
	}
	plist, err := os.ReadFile(t.j.Plist)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if !bytes.Equal(plist, t.j.OldPlist) && !bytes.Equal(plist, t.j.NewPlist) {
		return errors.New("plist changed outside recorded deployment")
	}
	// Recovery must validate the entire captured prior set before selecting it.
	// A still-valid daemon alone cannot make a damaged helper or UI safe to use.
	if t.j.OldCurrent != "" {
		if err := t.s.verifyGeneration(filepath.Join(t.bin, t.j.OldCurrent), strings.TrimPrefix(t.j.OldCurrent, "versions/")); err != nil {
			return fmt.Errorf("prior generation cannot be restored: %w", err)
		}
	}
	restoreLink := func(name, target string) error {
		if target != "" {
			return atomicLink(t.bin, name, target)
		}
		if err := os.Remove(filepath.Join(t.bin, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return syncDirectory(t.bin)
	}
	if err = restoreLink("current", t.j.OldCurrent); err != nil {
		return err
	}
	if err = restoreLink("ottod.prev", t.j.OldPrevious); err != nil {
		return err
	}
	if err = restoreLink("ottod", t.j.OldAlias); err != nil {
		return err
	}
	if t.j.OldPlistPresent {
		return atomicWrite(t.j.Plist, t.j.OldPlist, 0600)
	}
	if err = os.Remove(t.j.Plist); err != nil && !os.IsNotExist(err) {
		return err
	}
	return syncDirectory(filepath.Dir(t.j.Plist))
}
func (s *Service) loadJournal(bin string) (*deployment, error) {
	raw, err := os.ReadFile(filepath.Join(bin, "deployment.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var j deploymentJournal
	if json.Unmarshal(raw, &j) != nil || j.Schema != 1 || j.Label != s.options.Label || j.UID != s.options.UID || j.Plist != plistPath(s.options) || !generationTarget(j.NewCurrent) || (j.OldCurrent != "" && !generationTarget(j.OldCurrent)) || (j.OldPrevious != "" && !previousTarget(j.OldPrevious)) || (j.OldAlias != "" && j.OldAlias != "current/ottod") {
		return nil, errors.New("unrecognized deployment journal; explicit recovery required")
	}
	switch j.Phase {
	case "prepared", "previous-updated", "plist-updated", "current-updated", "launchd-changing", "launchd-loaded":
	default:
		return nil, errors.New("unknown deployment journal phase")
	}
	return &deployment{s: s, bin: bin, j: j}, nil
}
func (s *Service) rollbackDeployment(ctx context.Context, t *deployment) error {
	defer t.unlock()
	changed := t.j.Phase == "launchd-changing" || t.j.Phase == "launchd-loaded"
	if err := t.diskRestore(); err != nil {
		return err
	}
	if changed {
		_, _ = s.commands.Run(ctx, "bootout", s.target())
		_ = s.waitGone(ctx, 20*time.Second)
		if t.j.OldCurrent != "" && t.j.OldPlistPresent {
			if err := s.bootstrap(ctx); err != nil {
				return err
			}
		}
	}
	if err := os.Remove(filepath.Join(t.bin, "deployment.json")); err != nil {
		return err
	}
	return syncDirectory(t.bin)
}
func (s *Service) recoverPending(ctx context.Context, bin string) error {
	transaction, err := s.loadJournal(bin)
	if err != nil || transaction == nil {
		return err
	}
	return s.rollbackDeployment(ctx, transaction)
}
func (s *Service) recoverBeforeProbe(ctx context.Context) error {
	if _, err := os.Lstat(rawJoin(s.options.DataDir, "bin/deployment.json")); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	bin, err := filepath.EvalSymlinks(rawJoin(s.options.DataDir, "bin"))
	if err != nil {
		return err
	}
	release, err := s.fileLock(ctx, bin)
	if err != nil {
		return err
	}
	defer release()
	return s.recoverPending(ctx, bin)
}
func (s *Service) installSet(ctx context.Context) (string, *deployment, error) {
	bin, err := s.binRoot()
	if err != nil {
		return "", nil, err
	}
	release, err := s.fileLock(ctx, bin)
	if err != nil {
		return "", nil, err
	}
	held := true
	defer func() {
		if held {
			release()
		}
	}()
	if err = s.recoverPending(ctx, bin); err != nil {
		return "", nil, err
	}
	generation, err := s.stageGeneration(ctx, bin)
	if err != nil {
		return "", nil, err
	}
	current, err := readLinkOptional(filepath.Join(bin, "current"))
	if err != nil {
		return "", nil, err
	}
	if current != "" && !generationTarget(current) {
		return "", nil, errors.New("unowned current generation")
	}
	previous, err := readLinkOptional(filepath.Join(bin, "ottod.prev"))
	if err != nil {
		return "", nil, err
	}
	if previous != "" && !previousTarget(previous) {
		return "", nil, errors.New("unowned previous daemon")
	}
	alias, err := readLinkOptional(filepath.Join(bin, "ottod"))
	if err != nil {
		return "", nil, err
	}
	if alias != "" && alias != "current/ottod" {
		return "", nil, errors.New("unowned installed daemon alias")
	}
	ppath := plistPath(s.options)
	if err = ensureDir(filepath.Dir(ppath), 0700); err != nil {
		return "", nil, err
	}
	oldPlist, err := os.ReadFile(ppath)
	present := err == nil
	if err != nil && !os.IsNotExist(err) {
		return "", nil, err
	}
	if current == "" && present {
		return "", nil, errors.New("unowned existing launchd plist requires explicit adoption")
	}
	newPlist, err := s.plist(generation)
	if err != nil {
		return "", nil, err
	}
	transaction := &deployment{s: s, bin: bin, release: release, j: deploymentJournal{Schema: 1, Label: s.options.Label, UID: s.options.UID, Plist: ppath, OldCurrent: current, OldPrevious: previous, OldAlias: alias, NewCurrent: "versions/" + s.set.id, OldPlist: oldPlist, NewPlist: newPlist, OldPlistPresent: present}}
	if err = transaction.save("prepared"); err != nil {
		return "", nil, err
	}
	held = false
	fail := func(cause error) (string, *deployment, error) {
		recovery, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		return "", nil, errors.Join(cause, s.rollbackDeployment(recovery, transaction))
	}
	if alias == "" {
		if err = os.Symlink("current/ottod", filepath.Join(bin, "ottod")); err != nil {
			return fail(err)
		}
	}
	if current != "" && current != transaction.j.NewCurrent {
		if err = atomicLink(bin, "ottod.prev", current+"/ottod"); err != nil {
			return fail(err)
		}
	}
	if err = transaction.save("previous-updated"); err != nil {
		return fail(err)
	}
	if err = atomicWrite(ppath, newPlist, 0600); err != nil {
		return fail(err)
	}
	if err = transaction.save("plist-updated"); err != nil {
		return fail(err)
	}
	if current != transaction.j.NewCurrent {
		if err = atomicLink(bin, "current", transaction.j.NewCurrent); err != nil {
			return fail(err)
		}
	}
	if err = transaction.save("current-updated"); err != nil {
		return fail(err)
	}
	if err = transaction.save("launchd-changing"); err != nil {
		return fail(err)
	}
	_, _ = s.commands.Run(ctx, "bootout", s.target())
	_ = s.waitGone(ctx, 20*time.Second)
	if err = s.bootstrap(ctx); err != nil {
		return fail(err)
	}
	if err = transaction.save("launchd-loaded"); err != nil {
		return fail(err)
	}
	return "installed and started", transaction, nil
}
func (s *Service) waitGone(ctx context.Context, budget time.Duration) bool {
	deadline := s.clock.Now().Add(budget)
	for {
		if !s.loaded(ctx) {
			return true
		}
		if ctx.Err() != nil || !s.clock.Now().Before(deadline) {
			return false
		}
		if s.clock.Sleep(ctx, 250*time.Millisecond) != nil {
			return false
		}
	}
}
func (s *Service) bootstrap(ctx context.Context) error {
	deadline := s.clock.Now().Add(20 * time.Second)
	last := ""
	for {
		out, err := s.commands.Run(ctx, "bootstrap", s.domain(), plistPath(s.options))
		if err != nil {
			return err
		}
		last = strings.TrimSpace(out.Stderr)
		if out.Success || strings.Contains(last, "already bootstrapped") {
			break
		}
		if !s.clock.Now().Before(deadline) {
			return fmt.Errorf("launchctl bootstrap failed after 20s: %s (recover with: launchctl bootstrap %s %s)", last, s.domain(), plistPath(s.options))
		}
		if err = s.clock.Sleep(ctx, 500*time.Millisecond); err != nil {
			return err
		}
	}
	_, _ = s.commands.Run(ctx, "kickstart", s.target())
	if !s.loaded(ctx) {
		return fmt.Errorf("launchctl reported success but %s is not loaded (recover with: launchctl bootstrap %s %s)", s.options.Label, s.domain(), plistPath(s.options))
	}
	return ctx.Err()
}
func escape(v string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(v))
	return b.String()
}
func (s *Service) catalogArtifactSHA() (string, bool) {
	for i := range s.set.files {
		if s.set.files[i].Path == "otto-catalog" {
			return s.set.files[i].SHA256, true
		}
	}
	return "", false
}

func (s *Service) plist(generation string) ([]byte, error) {
	if !filepath.IsAbs(generation) {
		return nil, errors.New("canonical generation required")
	}
	environment := map[string]string{"HOME": s.options.Home, "OTTO_DATA_DIR": s.options.DataDir, "OTTO_LOG_DIR": s.options.LogDir, "OTTO_PORT": originPort(s.options.APIOrigin), "OTTO_SQL_AST_BIN": filepath.Join(generation, "otto-sql-ast"), "OTTO_UI_DIST_DIR": filepath.Join(generation, "ui"), "OTTO_SECRETS": "encrypted"}
	if _, err := os.Stat(rawJoin(s.options.DataDir, "secrets.json")); err == nil {
		environment["OTTO_SECRETS"] = "file"
		environment["OTTO_SECRETS_ALLOW_PLAINTEXT"] = "1"
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if len(s.set.peer) != 0 {
		environment[PeerDescriptorEnvironment] = filepath.Join(generation, peerDescriptorName)
	}
	catalogSHA, hasCatalog := s.catalogArtifactSHA()
	pluginDir := rawJoin(s.options.DataDir, "first-party-plugins")
	pluginDirInfo, pluginDirErr := os.Stat(pluginDir)
	if hasCatalog || (pluginDirErr == nil && pluginDirInfo.IsDir()) {
		environment[envDesktopFirstPartyPluginDir] = pluginDir
	}
	if hasCatalog {
		environment[envDesktopFirstPartyCatalogBin] = filepath.Join(generation, "otto-catalog")
		environment[envDesktopFirstPartyCatalogSHA] = catalogSHA
		lookup := s.options.LookupEnv
		if lookup == nil {
			lookup = os.LookupEnv
		}
		_, overrideDir := lookup(envFirstPartyPluginDir)
		_, overrideBin := lookup(envFirstPartyCatalogBin)
		if s.options.DistributionSeed != nil && !overrideDir && !overrideBin {
			for k, v := range s.options.DistributionSeed.Environment() {
				environment[k] = v
			}
		}
	}
	keys := make([]string, 0, len(environment))
	for key := range environment {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict>`)
	fmt.Fprintf(&b, "<key>Label</key><string>%s</string><key>ProgramArguments</key><array><string>%s</string></array><key>EnvironmentVariables</key><dict>", escape(s.options.Label), escape(filepath.Join(generation, "ottod")))
	for _, key := range keys {
		fmt.Fprintf(&b, "<key>%s</key><string>%s</string>", escape(key), escape(environment[key]))
	}
	b.WriteString("</dict><key>RunAtLoad</key><true/><key>KeepAlive</key><true/><key>ProcessType</key><string>Interactive</string><key>ExitTimeOut</key><integer>30</integer>")
	fmt.Fprintf(&b, "<key>StandardOutPath</key><string>%s</string><key>StandardErrorPath</key><string>%s</string></dict></plist>", escape(rawJoin(s.options.LogDir, "ottod.stdout.log")), escape(rawJoin(s.options.LogDir, "ottod.stderr.log")))
	return []byte(b.String()), nil
}
