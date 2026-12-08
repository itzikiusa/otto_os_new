package archivefs

import (
	"encoding/base64"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
)

func DesignBlobsRoot() Root { owner := DesignBlobsDir; return Root{DesignBlobsRootID, "data", &owner} }
func saturatingAdd(a, b uint64) uint64 {
	if a > math.MaxUint64-b {
		return math.MaxUint64
	}
	return a + b
}
func DesignBlobFiles(dataDir string, refs map[string]bool, out *[]File, excluded *[]string, total *int) (int, error) {
	if len(refs) == 0 {
		return 0, nil
	}
	fd, e := unix.Open(filepath.Join(dataDir, DesignBlobsDir), dirFlags(), 0)
	if errors.Is(e, unix.ENOENT) {
		*excluded = append(*excluded, fmt.Sprintf("design blobs: %d referenced blob(s) not archived — <data>/%s is missing", len(refs), DesignBlobsDir))
		return 0, nil
	}
	if e != nil {
		return 0, asset(e)
	}
	defer unix.Close(fd)
	budget := uint64(MaxArchiveBytes - 8*1024*1024)
	keys := []string{}
	for sha := range refs {
		if IsBlobName(sha) {
			keys = append(keys, sha)
		}
	}
	sort.Strings(keys)
	archived, missing, over := 0, 0, 0
	overBytes := uint64(0)
	for _, sha := range keys {
		var st unix.Stat_t
		if unix.Fstatat(fd, sha, &st, unix.AT_SYMLINK_NOFOLLOW) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
			missing++
			continue
		}
		size := uint64(st.Size)
		if st.Size < 0 {
			size = math.MaxUint64
		}
		if size > MaxFileBytes || saturatingAdd(uint64(*total), ((size+2)/3)*4+256) > budget {
			over++
			overBytes = saturatingAdd(overBytes, size)
			continue
		}
		opened, e := unix.Openat(fd, sha, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
		if e != nil {
			missing++
			continue
		}
		f := os.NewFile(uintptr(opened), sha)
		b, e := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
		f.Close()
		if e != nil || uint64(len(b)) != size || Digest(b) != sha {
			missing++
			continue
		}
		*total += ((len(b)+2)/3)*4 + 256
		*out = append(*out, File{DesignBlobsRootID, sha, sha, base64.StdEncoding.EncodeToString(b)})
		archived++
	}
	if over > 0 {
		slog.Warn("saved-state archive: design blobs skipped to stay under the archive cap", "skipped", over, "bytes", overBytes)
		mib := overBytes / (1024 * 1024)
		if overBytes%(1024*1024) != 0 {
			mib++
		}
		*excluded = append(*excluded, fmt.Sprintf("design blobs: %d of %d skipped (~%d MiB) to stay under the 256 MiB archive cap — back up <data>/%s with the data dir", over, len(refs), mib, DesignBlobsDir))
	}
	if missing > 0 {
		*excluded = append(*excluded, fmt.Sprintf("design blobs: %d referenced blob(s) missing, unreadable or corrupt in <data>/%s", missing, DesignBlobsDir))
	}
	return archived, nil
}
