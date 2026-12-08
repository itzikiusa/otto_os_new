package gomemdiag

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func validateMarker(root string, body []byte, mode os.FileMode, uid, want uint32) error {
	if filepath.Clean(root) != root || filepath.Dir(root) != "/private/tmp" || !strings.HasPrefix(filepath.Base(root), "oqn-") || len(filepath.Base(root)) <= 4 {
		return errors.New("private diagnostic root required")
	}
	if !mode.IsRegular() || mode.Perm() != 0600 || uid != want || !bytes.Equal(body, []byte("otto-go-memdiag-v1\n"+root+"\n")) {
		return errors.New("private diagnostic marker required")
	}
	return nil
}

// StartIfEnabled is inert without the private root marker, including in a
// diagnostic-tag binary. A present malformed marker is an explicit failure.
func StartIfEnabled(ctx context.Context, role, dataDir string, extra func(context.Context) Extra) (*Owner, error) {
	_, e := os.Lstat(filepath.Join(filepath.Dir(dataDir), ".go-memdiag-enabled"))
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, errors.New("diagnostic marker unavailable")
	}
	return Start(ctx, role, dataDir, extra)
}
func openPrivate(dataDir, role string) (*os.File, error) {
	if !filepath.IsAbs(dataDir) || filepath.Clean(dataDir) != dataDir || filepath.Base(dataDir) != "data" {
		return nil, errors.New("owned diagnostic data profile required")
	}
	root := filepath.Dir(dataDir)
	canonical, e := filepath.EvalSymlinks(root)
	if e != nil || canonical != root {
		return nil, errors.New("canonical diagnostic root required")
	}
	info, e := os.Lstat(root)
	if e != nil {
		return nil, errors.New("private diagnostic root unavailable")
	}
	uid, ok := fileUID(info)
	want, valid := currentUID()
	if !ok || !valid || !info.IsDir() || info.Mode().Perm() != 0700 || uid != want {
		return nil, errors.New("owned diagnostic root required")
	}
	profile, e := os.Lstat(dataDir)
	if e != nil {
		return nil, errors.New("diagnostic data profile unavailable")
	}
	profileUID, ok := fileUID(profile)
	if !ok || !profile.IsDir() || profile.Mode().Perm() != 0700 || profileUID != want {
		return nil, errors.New("owned diagnostic data profile required")
	}
	marker := root + "/.go-memdiag-enabled"
	f, e := os.OpenFile(marker, os.O_RDONLY|noFollow(), 0)
	if e != nil {
		return nil, errors.New("diagnostic marker unavailable")
	}
	defer f.Close()
	mark, e := f.Stat()
	if e != nil {
		return nil, errors.New("diagnostic marker unavailable")
	}
	markUID, ok := fileUID(mark)
	if !ok || mark.Size() > 1024 {
		return nil, errors.New("invalid diagnostic marker")
	}
	body := make([]byte, mark.Size())
	n, e := f.ReadAt(body, 0)
	if e != nil || n != len(body) {
		return nil, errors.New("diagnostic marker read failed")
	}
	if e = validateMarker(root, body, mark.Mode(), markUID, want); e != nil {
		return nil, e
	}
	// Output is exclusive and root-private; no profile discovery or path supplied
	// by a page. Directory creation stays inside the already verified root.
	return os.CreateTemp(root, "go-memory-"+role+"-*.ndjson")
}
