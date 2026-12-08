package managedartifact

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Acquire retains a hash/size-verified, nonexecuted download master under an owned
// private root. Candidate.Path is packed download provenance, never a runtime.
// Existing files, older versions, PATH links and data are never
// overwritten/deleted. It makes no child process, version probe or activation.
func Acquire(ctx context.Context, root, goos, goarch string, client *http.Client) (Candidate, error) {
	artifact, e := LatestStable(goos, goarch)
	if e != nil {
		return Candidate{}, e
	}
	return acquireArtifact(ctx, root, artifact, client)
}

// heldNamespace keeps every filesystem mutation relative to an original owned
// directory descriptor, even if its pathname is renamed during HTTP I/O.
type heldNamespace struct {
	root  string
	dirs  []*os.File
	names []string
}

func openNamespace(root string, artifact Artifact) (n *heldNamespace, err error) {
	n = &heldNamespace{root: root}
	defer func() {
		if err != nil {
			n.close()
		}
	}()
	before, e := os.Lstat(root)
	if e != nil {
		return n, e
	}
	fd, e := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if e != nil {
		return n, e
	}
	f := os.NewFile(uintptr(fd), root)
	n.dirs = append(n.dirs, f)
	info, e := f.Stat()
	if e != nil {
		return n, e
	}
	if !os.SameFile(before, info) || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return n, errors.New("managed artifact root must retain its private nonsymlink identity")
	}
	for _, name := range []string{"clickhouse", artifact.Version, artifact.OS + "-" + artifact.Arch} {
		parent := int(n.dirs[len(n.dirs)-1].Fd())
		if e := unix.Mkdirat(parent, name, 0700); e != nil && !errors.Is(e, unix.EEXIST) {
			return n, e
		}
		fd, e := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if e != nil {
			return n, e
		}
		child := os.NewFile(uintptr(fd), name)
		n.dirs = append(n.dirs, child)
		n.names = append(n.names, name)
		info, e := child.Stat()
		if e != nil {
			return n, e
		}
		if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return n, errors.New("managed artifact directory must be private and nonsymlink")
		}
	}
	return n, n.current()
}
func (n *heldNamespace) close() {
	for i := len(n.dirs) - 1; i >= 0; i-- {
		_ = n.dirs[i].Close()
	}
}
func (n *heldNamespace) fd() int { return int(n.dirs[len(n.dirs)-1].Fd()) }
func (n *heldNamespace) current() error {
	held, e := n.dirs[0].Stat()
	if e != nil {
		return e
	}
	present, e := os.Lstat(n.root)
	if e != nil {
		return e
	}
	if !os.SameFile(held, present) {
		return errors.New("managed artifact root incarnation changed")
	}
	for i, name := range n.names {
		fd, e := unix.Openat(int(n.dirs[i].Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if e != nil {
			return e
		}
		f := os.NewFile(uintptr(fd), name)
		present, e := f.Stat()
		_ = f.Close()
		if e != nil {
			return e
		}
		held, e := n.dirs[i+1].Stat()
		if e != nil {
			return e
		}
		if !os.SameFile(held, present) {
			return errors.New("managed artifact directory incarnation changed")
		}
	}
	return nil
}
func (n *heldNamespace) openExisting() (file *os.File, err error) {
	fd, e := unix.Openat(n.fd(), "download", unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(fd), "download"), nil
}
func (n *heldNamespace) verifyExisting(ctx context.Context, artifact Artifact) error {
	file, e := n.openExisting()
	if e != nil {
		return e
	}
	defer file.Close()
	joinFile := closeOnCancel(ctx, file.Close)
	defer joinFile()
	info, e := file.Stat()
	if e != nil {
		return e
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0400 || info.Size() != artifact.Bytes {
		return errors.New("existing managed download is not the expected readonly regular master")
	}
	hash := sha256.New()
	reader := io.LimitReader(file, artifact.Bytes+1)
	buffer := make([]byte, 32<<10)
	var count int64
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		amount, e := reader.Read(buffer)
		if amount > 0 {
			count += int64(amount)
			_, _ = hash.Write(buffer[:amount])
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if count != artifact.Bytes {
		return errors.New("existing managed artifact changed size during verification")
	}
	after, e := file.Stat()
	if e != nil || !os.SameFile(info, after) || after.Size() != artifact.Bytes || !after.ModTime().Equal(info.ModTime()) || hex.EncodeToString(hash.Sum(nil)) != artifact.SHA256 {
		return errors.New("existing managed artifact failed exact identity/hash verification")
	}
	// A valid retained descriptor must never certify a replaced pathname.
	present, e := n.openExisting()
	if e != nil {
		return e
	}
	current, e := present.Stat()
	_ = present.Close()
	if e != nil {
		return e
	}
	if !os.SameFile(info, current) {
		return errors.New("managed artifact target incarnation changed")
	}
	return n.current()
}
func (n *heldNamespace) sameEntry(name string, want os.FileInfo) error {
	fd, e := unix.Openat(n.fd(), name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if e != nil {
		return e
	}
	f := os.NewFile(uintptr(fd), name)
	info, e := f.Stat()
	_ = f.Close()
	if e != nil {
		return e
	}
	if !os.SameFile(want, info) {
		return errors.New("managed artifact temporary entry incarnation changed")
	}
	return nil
}
func (n *heldNamespace) temporary() (*os.File, string, error) {
	for attempts := 0; attempts < 8; attempts++ {
		var nonce [16]byte
		if _, e := rand.Read(nonce[:]); e != nil {
			return nil, "", e
		}
		name := ".download-" + hex.EncodeToString(nonce[:])
		fd, e := unix.Openat(n.fd(), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
		if errors.Is(e, unix.EEXIST) {
			continue
		}
		if e != nil {
			return nil, "", e
		}
		return os.NewFile(uintptr(fd), name), name, nil
	}
	return nil, "", errors.New("managed artifact temporary allocation collided")
}

type onceBody struct {
	io.ReadCloser
	once sync.Once
	err  error
}

func (b *onceBody) Close() error { b.once.Do(func() { b.err = b.ReadCloser.Close() }); return b.err }
func closeOnCancel(ctx context.Context, closeBody func() error) func() {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { defer close(done); _ = closeBody() })
	return func() {
		if !stop() {
			<-done
		}
	}
}
func allowedRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 || req.URL.Scheme != "https" || req.URL.User != nil {
		return errors.New("managed artifact redirect is outside the official HTTPS boundary")
	}
	switch strings.ToLower(req.URL.Hostname()) {
	case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
		return nil
	}
	return errors.New("managed artifact redirect host is not approved")
}
func acquireArtifact(caller context.Context, root string, artifact Artifact, provided *http.Client) (candidate Candidate, err error) {
	if e := caller.Err(); e != nil {
		return candidate, e
	}
	if !filepath.IsAbs(root) || artifact.Version != LatestStableVersion || artifact.OS != "darwin" || (artifact.Arch != "arm64" && artifact.Arch != "amd64") || artifact.Bytes <= 0 || len(artifact.SHA256) != 64 {
		return candidate, errors.New("invalid managed artifact selection")
	}
	if _, e := hex.DecodeString(artifact.SHA256); e != nil {
		return candidate, e
	}
	address, e := url.Parse(artifact.URL)
	if e != nil || address.Scheme != "https" || address.Host != "github.com" || address.User != nil || address.RawQuery != "" || address.Fragment != "" {
		return candidate, errors.New("managed artifact requires its exact official HTTPS URL")
	}
	namespace, e := openNamespace(root, artifact)
	if e != nil {
		return candidate, e
	}
	defer namespace.close()
	target := filepath.Join(root, "clickhouse", artifact.Version, artifact.OS+"-"+artifact.Arch, "download")
	candidate = Candidate{Artifact: artifact, Path: target}
	existing, e := namespace.openExisting()
	if e == nil {
		_ = existing.Close()
		return candidate, namespace.verifyExisting(caller, artifact)
	} else if !errors.Is(e, unix.ENOENT) {
		return candidate, e
	}
	ctx, cancel := context.WithTimeout(caller, 5*time.Minute)
	defer cancel()
	client := http.Client{}
	if provided != nil {
		client = *provided
	} else {
		transport := &http.Transport{Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 15 * time.Second, ResponseHeaderTimeout: 30 * time.Second}
		client.Transport = transport
		defer transport.CloseIdleConnections()
	}
	priorRedirect := client.CheckRedirect
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if e := allowedRedirect(request, via); e != nil {
			return e
		}
		if priorRedirect != nil {
			return priorRedirect(request, via)
		}
		return nil
	}
	request, e := http.NewRequestWithContext(ctx, http.MethodGet, artifact.URL, nil)
	if e != nil {
		return candidate, e
	}
	request.Header.Set("User-Agent", "Otto-managed-artifact/"+LatestStableVersion)
	response, e := client.Do(request)
	if e != nil {
		return candidate, e
	}
	if response.Body == nil {
		return candidate, errors.New("managed artifact response has no body")
	}
	body := &onceBody{ReadCloser: response.Body}
	joinBody := closeOnCancel(ctx, body.Close)
	defer joinBody()
	defer func() { err = errors.Join(err, body.Close()) }()
	if response.StatusCode != http.StatusOK {
		return candidate, fmt.Errorf("managed artifact download status%d", response.StatusCode)
	}
	if response.ContentLength >= 0 && response.ContentLength != artifact.Bytes {
		return candidate, errors.New("managed artifact download length disagrees with official asset")
	}
	file, temporary, e := namespace.temporary()
	if e != nil {
		return candidate, e
	}
	temporaryInfo, e := file.Stat()
	if e != nil {
		_ = file.Close()
		return candidate, e
	}
	defer func() {
		_ = file.Close()
		if e := namespace.sameEntry(temporary, temporaryInfo); e != nil {
			if !errors.Is(e, unix.ENOENT) {
				err = errors.Join(err, e)
			}
			return
		}
		if e := unix.Unlinkat(namespace.fd(), temporary, 0); e != nil && !errors.Is(e, unix.ENOENT) {
			err = errors.Join(err, e)
		}
	}()
	hash := sha256.New()
	n, e := io.Copy(io.MultiWriter(file, hash), io.LimitReader(body, artifact.Bytes+1))
	if ce := ctx.Err(); ce != nil {
		return candidate, ce
	}
	if e != nil {
		return candidate, e
	}
	if e := ctx.Err(); e != nil {
		return candidate, e
	}
	if n != artifact.Bytes || hex.EncodeToString(hash.Sum(nil)) != artifact.SHA256 {
		return candidate, errors.New("managed artifact failed exact official size/SHA256 verification")
	}
	if e := body.Close(); e != nil {
		return candidate, e
	}
	if e := file.Sync(); e != nil {
		return candidate, e
	}
	if e := file.Chmod(0400); e != nil {
		return candidate, e
	}
	if e := file.Close(); e != nil {
		return candidate, e
	}
	if e := ctx.Err(); e != nil {
		return candidate, e
	}
	// Same-directory link is an atomic no-replace publication. A concurrent
	// successful preparation can be reused only after independently verifying it.
	if e := namespace.current(); e != nil {
		return candidate, e
	}
	if e := namespace.sameEntry(temporary, temporaryInfo); e != nil {
		return candidate, e
	}
	if e := unix.Linkat(namespace.fd(), temporary, namespace.fd(), "download", 0); e != nil {
		if errors.Is(e, unix.EEXIST) {
			return candidate, namespace.verifyExisting(ctx, artifact)
		}
		return candidate, e
	}
	return candidate, namespace.verifyExisting(ctx, artifact)
}
