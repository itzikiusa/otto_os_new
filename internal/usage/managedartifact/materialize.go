package managedartifact

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/unix"
)

type materializationRunner func(context.Context, string, string) error

// The per-namespace lock serializes reuse/publication and cancellation rollback
// within this daemon. References are removed after the last waiter, including
// canceled waiters; temporary profiles do not grow a permanent lock registry.
type materializationLock struct {
	token chan struct{}
	refs  int
}

var materializationLocks = struct {
	sync.Mutex
	entries map[string]*materializationLock
}{entries: map[string]*materializationLock{}}

func lockMaterialization(ctx context.Context, key string) (func(), error) {
	materializationLocks.Lock()
	entry := materializationLocks.entries[key]
	if entry == nil {
		entry = &materializationLock{token: make(chan struct{}, 1)}
		entry.token <- struct{}{}
		materializationLocks.entries[key] = entry
	}
	entry.refs++
	materializationLocks.Unlock()
	releaseRef := func() {
		materializationLocks.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(materializationLocks.entries, key)
		}
		materializationLocks.Unlock()
	}
	select {
	case <-ctx.Done():
		releaseRef()
		return nil, ctx.Err()
	case <-entry.token:
		return func() { entry.token <- struct{}{}; releaseRef() }, nil
	}
}

type materializationDir struct {
	file       *os.File
	info       os.FileInfo
	parent     int
	name, path string
}

func openMaterializationDir(parent int, parentPath, name string, exclusive bool) (*materializationDir, error) {
	err := unix.Mkdirat(parent, name, 0700)
	if err != nil && (exclusive || !errors.Is(err, unix.EEXIST)) {
		return nil, err
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	info, err := file.Stat()
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		_ = file.Close()
		return nil, errors.Join(err, errors.New("materialization directory must be private and nonsymlink"))
	}
	return &materializationDir{file: file, info: info, parent: parent, name: name, path: filepath.Join(parentPath, name)}, nil
}
func sameMaterializationEntry(parent int, name string, want os.FileInfo) error {
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	present, err := file.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(want, present) {
		return errors.New("materialization entry incarnation changed")
	}
	return nil
}
func (d *materializationDir) current() error {
	return sameMaterializationEntry(d.parent, d.name, d.info)
}
func newMaterializationDir(namespace *heldNamespace, platformPath string) (*materializationDir, error) {
	for attempt := 0; attempt < 8; attempt++ {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return nil, err
		}
		dir, err := openMaterializationDir(namespace.fd(), platformPath, ".materialize-"+hex.EncodeToString(nonce[:]), true)
		if errors.Is(err, unix.EEXIST) {
			continue
		}
		return dir, err
	}
	return nil, errors.New("materialization directory allocation collided")
}

// verifyMaterializedFile holds the opened nofollow identity across bounded hash,
// optional Mach-O validation and an independent final pathname-incarnation check.
func verifyMaterializedFile(ctx context.Context, parent int, name string, pin RuntimeIdentity, mode os.FileMode, machO bool) (file *os.File, info os.FileInfo, err error) {
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	file = os.NewFile(uintptr(fd), name)
	defer func() {
		if err != nil {
			_ = file.Close()
			file = nil
		}
	}()
	info, err = file.Stat()
	if err != nil {
		return file, info, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != mode || info.Size() != pin.Bytes {
		return file, info, errors.New("materialized file has unexpected regular-file type, mode or size")
	}
	hash := sha256.New()
	reader := io.LimitReader(file, pin.Bytes+1)
	buffer := make([]byte, 32<<10)
	var count int64
	for {
		if err = ctx.Err(); err != nil {
			return file, info, err
		}
		var n int
		n, err = reader.Read(buffer)
		if n > 0 {
			count += int64(n)
			_, _ = hash.Write(buffer[:n])
		}
		if errors.Is(err, io.EOF) {
			err = nil
			break
		}
		if err != nil {
			return file, info, err
		}
	}
	if count != pin.Bytes || hex.EncodeToString(hash.Sum(nil)) != pin.SHA256 {
		return file, info, errors.New("materialized file failed exact size/SHA256 verification")
	}
	if machO {
		if err = VerifyRuntimeHeader(file); err != nil {
			return file, info, err
		}
	}
	var after os.FileInfo
	after, err = file.Stat()
	if err != nil {
		return file, info, err
	}
	if !os.SameFile(info, after) || after.Size() != info.Size() || after.Mode() != info.Mode() || !after.ModTime().Equal(info.ModTime()) {
		return file, info, errors.New("materialized file changed during verification")
	}
	if err = ctx.Err(); err != nil {
		return file, info, err
	}
	err = sameMaterializationEntry(parent, name, info)
	return file, info, err
}

type materializationCopyReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r materializationCopyReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

// cleanupMaterializationJob touches only tracked original entries, after runner
// return has positively joined its child/group. Unknown extraction residue or a
// replacement entry is retained and reported, never recursively swept away.
func cleanupMaterializationJob(job, home, tmp *materializationDir, programInfo os.FileInfo) error {
	var result error
	if err := job.current(); err != nil {
		return err
	}
	if programInfo != nil {
		err := sameMaterializationEntry(int(job.file.Fd()), "clickhouse", programInfo)
		if err == nil {
			err = unix.Unlinkat(int(job.file.Fd()), "clickhouse", 0)
		}
		if !errors.Is(err, unix.ENOENT) {
			result = errors.Join(result, err)
		}
	}
	for _, dir := range []*materializationDir{home, tmp} {
		if dir == nil {
			continue
		}
		err := dir.current()
		if err == nil {
			err = unix.Unlinkat(dir.parent, dir.name, unix.AT_REMOVEDIR)
		}
		if !errors.Is(err, unix.ENOENT) {
			result = errors.Join(result, err)
		}
	}
	if result != nil {
		return result
	}
	return unix.Unlinkat(job.parent, job.name, unix.AT_REMOVEDIR)
}

func materializeArtifact(ctx context.Context, root string, download Candidate, pin RuntimeIdentity, run materializationRunner) (result RuntimeCandidate, err error) {
	if ctx == nil || run == nil {
		return result, errors.New("materialization requires a lifetime and original-child runner")
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	artifact := download.Artifact
	if !filepath.IsAbs(root) || artifact.Version != LatestStableVersion || artifact.OS != "darwin" || artifact.Arch != "arm64" ||
		pin.Version != artifact.Version || pin.OS != artifact.OS || pin.Arch != artifact.Arch || pin.Bytes <= 0 || pin.Bytes > 2<<30 || len(pin.SHA256) != 64 || artifact.Bytes <= 0 || artifact.Bytes > 1<<30 || len(artifact.SHA256) != 64 {
		return result, errors.New("invalid or unqualified materialization identity")
	}
	if _, err = hex.DecodeString(pin.SHA256); err != nil {
		return result, err
	}
	if _, err = hex.DecodeString(artifact.SHA256); err != nil {
		return result, err
	}
	platformPath := filepath.Join(root, "clickhouse", artifact.Version, artifact.OS+"-"+artifact.Arch)
	if download.Path != filepath.Join(platformPath, "download") {
		return result, errors.New("materialization cannot execute a master outside its owned acquisition namespace")
	}
	unlock, err := lockMaterialization(ctx, platformPath)
	if err != nil {
		return result, err
	}
	defer unlock()
	namespace, err := openNamespace(root, artifact)
	if err != nil {
		return result, err
	}
	defer namespace.close()
	if err = namespace.verifyExisting(ctx, artifact); err != nil {
		return result, err
	}
	masterPin := RuntimeIdentity{Version: artifact.Version, OS: artifact.OS, Arch: artifact.Arch, SHA256: artifact.SHA256, Bytes: artifact.Bytes}
	master, masterInfo, err := verifyMaterializedFile(ctx, namespace.fd(), "download", masterPin, 0400, false)
	if err != nil {
		return result, err
	}
	defer master.Close()
	runtimeDir, err := openMaterializationDir(namespace.fd(), platformPath, "runtime", false)
	if err != nil {
		return result, err
	}
	defer runtimeDir.file.Close()
	runtimePath := filepath.Join(runtimeDir.path, "clickhouse")
	// A retained runtime is reusable only under its expanded pin, never the
	// download's official packed pin. An invalid entry is not overwritten.
	existing, existingInfo, existingErr := verifyMaterializedFile(ctx, int(runtimeDir.file.Fd()), "clickhouse", pin, 0755, true)
	if existingErr == nil {
		defer existing.Close()
		// Reuse still certifies both stages: a master changed while the runtime
		// was hashed cannot inherit the earlier packed identity verification.
		if err = namespace.verifyExisting(ctx, artifact); err != nil {
			return result, err
		}
		if err = namespace.sameEntry("download", masterInfo); err != nil {
			return result, err
		}
		if err = namespace.current(); err != nil {
			return result, err
		}
		if err = runtimeDir.current(); err != nil {
			return result, err
		}
		// Hold the verified runtime descriptor across the master recheck, then
		// reject replacement or writes during that interval before returning.
		after, statErr := existing.Stat()
		if statErr != nil {
			return result, statErr
		}
		if !os.SameFile(existingInfo, after) || after.Size() != existingInfo.Size() || after.Mode() != existingInfo.Mode() || !after.ModTime().Equal(existingInfo.ModTime()) {
			return result, errors.New("retained runtime changed during master revalidation")
		}
		if err = sameMaterializationEntry(int(runtimeDir.file.Fd()), "clickhouse", existingInfo); err != nil {
			return result, err
		}
		if err = ctx.Err(); err != nil {
			return result, err
		}
		return RuntimeCandidate{Identity: pin, Download: download, Path: runtimePath}, nil
	}
	if !errors.Is(existingErr, unix.ENOENT) {
		return result, existingErr
	}
	job, err := newMaterializationDir(namespace, platformPath)
	if err != nil {
		return result, err
	}
	defer job.file.Close()
	var home, tmp *materializationDir
	var programInfo os.FileInfo
	jobCleaned := false
	defer func() {
		var cleanupErr error
		if !jobCleaned {
			cleanupErr = cleanupMaterializationJob(job, home, tmp, programInfo)
		}
		if home != nil {
			_ = home.file.Close()
		}
		if tmp != nil {
			_ = tmp.file.Close()
		}
		if cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
			result = RuntimeCandidate{}
		}
	}()
	home, err = openMaterializationDir(int(job.file.Fd()), job.path, "home", true)
	if err != nil {
		return result, err
	}
	tmp, err = openMaterializationDir(int(job.file.Fd()), job.path, "tmp", true)
	if err != nil {
		return result, err
	}
	programPath := filepath.Join(job.path, "clickhouse")
	fd, err := unix.Openat(int(job.file.Fd()), "clickhouse", unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return result, err
	}
	copyFile := os.NewFile(uintptr(fd), "clickhouse")
	programInfo, err = copyFile.Stat()
	if err != nil {
		_ = copyFile.Close()
		return result, err
	}
	copyHash := sha256.New()
	if _, err = master.Seek(0, io.SeekStart); err != nil {
		_ = copyFile.Close()
		return result, err
	}
	count, copyErr := io.CopyBuffer(io.MultiWriter(copyFile, copyHash), io.LimitReader(materializationCopyReader{ctx, master}, artifact.Bytes+1), make([]byte, 32<<10))
	if copyErr == nil && (count != artifact.Bytes || hex.EncodeToString(copyHash.Sum(nil)) != artifact.SHA256) {
		copyErr = errors.New("independent materialization copy failed exact master verification")
	}
	if copyErr == nil {
		copyErr = copyFile.Sync()
	}
	if copyErr == nil {
		copyErr = copyFile.Chmod(0700)
	}
	copyErr = errors.Join(copyErr, copyFile.Close())
	if copyErr != nil {
		return result, copyErr
	}
	// Copy is a fresh exclusive inode; the verified master remains nonexecuted.
	if err = namespace.current(); err != nil {
		return result, err
	}
	if err = job.current(); err != nil {
		return result, err
	}
	if err = home.current(); err != nil {
		return result, err
	}
	if err = tmp.current(); err != nil {
		return result, err
	}
	if err = sameMaterializationEntry(int(job.file.Fd()), "clickhouse", programInfo); err != nil {
		return result, err
	}
	if err = namespace.sameEntry("download", masterInfo); err != nil {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	if err = run(ctx, job.path, programPath); err != nil {
		return result, err
	}
	// Runner's return is a mandatory positive join barrier. The extractor
	// intentionally replaced the working inode; pin its FINAL identity now.
	if err = ctx.Err(); err != nil {
		return result, err
	}
	if err = namespace.current(); err != nil {
		return result, err
	}
	if err = job.current(); err != nil {
		return result, err
	}
	if err = home.current(); err != nil {
		return result, err
	}
	if err = tmp.current(); err != nil {
		return result, err
	}
	expanded, expandedInfo, err := verifyMaterializedFile(ctx, int(job.file.Fd()), "clickhouse", pin, 0755, true)
	if err != nil {
		return result, err
	}
	defer expanded.Close()
	programInfo = expandedInfo
	var expandedStat unix.Stat_t
	if err = unix.Fstat(int(expanded.Fd()), &expandedStat); err != nil {
		return result, err
	}
	if expandedStat.Nlink != 1 || os.SameFile(masterInfo, expandedInfo) {
		return result, errors.New("expanded runtime must be a separately owned independent inode")
	}
	if err = namespace.verifyExisting(ctx, artifact); err != nil {
		return result, err
	}
	if err = namespace.sameEntry("download", masterInfo); err != nil {
		return result, err
	}
	if err = expanded.Sync(); err != nil {
		return result, err
	}
	if err = namespace.current(); err != nil {
		return result, err
	}
	if err = runtimeDir.current(); err != nil {
		return result, err
	}
	if err = job.current(); err != nil {
		return result, err
	}
	if err = sameMaterializationEntry(int(job.file.Fd()), "clickhouse", expandedInfo); err != nil {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	published := false
	if err = unix.Linkat(int(job.file.Fd()), "clickhouse", int(runtimeDir.file.Fd()), "clickhouse", 0); err != nil {
		if !errors.Is(err, unix.EEXIST) {
			return result, err
		}
	} else {
		published = true
	}
	// Until successful return, rollback may remove only THIS operation's newly
	// linked inode. The namespace lock prevents another local caller reusing it.
	committed := false
	defer func() {
		if published && !committed {
			if e := sameMaterializationEntry(int(runtimeDir.file.Fd()), "clickhouse", expandedInfo); e != nil {
				err = errors.Join(err, e)
				return
			}
			err = errors.Join(err, unix.Unlinkat(int(runtimeDir.file.Fd()), "clickhouse", 0))
		}
	}()
	check, publishedInfo, err := verifyMaterializedFile(ctx, int(runtimeDir.file.Fd()), "clickhouse", pin, 0755, true)
	if err != nil {
		return result, err
	}
	_ = check.Close()
	if err = runtimeDir.file.Sync(); err != nil {
		return result, err
	}
	if err = namespace.current(); err != nil {
		return result, err
	}
	if err = runtimeDir.current(); err != nil {
		return result, err
	}
	if err = sameMaterializationEntry(int(runtimeDir.file.Fd()), "clickhouse", publishedInfo); err != nil {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	cleanupErr := cleanupMaterializationJob(job, home, tmp, programInfo)
	jobCleaned = true
	if cleanupErr != nil {
		return result, cleanupErr
	}
	committed = true
	return RuntimeCandidate{Identity: pin, Download: download, Path: runtimePath}, nil
}
