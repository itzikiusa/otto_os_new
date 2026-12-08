//go:build darwin || linux

package proof

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"otto/internal/orderedjson"
	"path/filepath"
	"sort"
	"syscall"
)

func sortedGitChanges(changes []GitFileChange) []GitFileChange {
	copied := make([]GitFileChange, len(changes))
	copy(copied, changes)
	sort.SliceStable(copied, func(i, j int) bool { return copied[i].Path < copied[j].Path })
	return copied
}

func proofGitChangesJSON(changes []GitFileChange) ([]byte, error) {
	return orderedjson.Marshal(sortedGitChanges(changes))
}

// ProofIdentityFrom queries the real hardened Git reader before/after filesystem
// hashing. Inconclusive status, file reads, submodules or a moved HEAD return nil.
func ProofIdentityFrom(ctx context.Context, git GitRepoReader) *string {
	if nilGitRepoReader(git) {
		return nil
	}
	head, err := git.RevParse(ctx, "HEAD")
	if err != nil {
		return nil
	}
	status, err := git.Status(ctx)
	if err != nil || status.UntrackedTruncated || status.OpInProgress != nil {
		return nil
	}
	identity := hashProofGitTree(ctx, git.Path(), head, status.Changes)
	if identity == nil {
		return nil
	}
	after, err := git.RevParse(ctx, "HEAD")
	if err != nil || after != head {
		return nil
	}
	return identity
}

func hashProofGitTree(ctx context.Context, root, head string, changes []GitFileChange) *string {
	if ctx.Err() != nil {
		return nil
	}
	changes = sortedGitChanges(changes)
	raw, err := orderedjson.Marshal(changes)
	if err != nil {
		return nil
	}
	hash := sha256.New()
	hash.Write([]byte(head))
	hash.Write(raw)
	for _, change := range changes {
		if ctx.Err() != nil {
			return nil
		}
		path := filepath.Join(root, change.Path)
		metadata, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			hash.Write([]byte("missing"))
			continue
		}
		if err != nil {
			return nil
		}
		stat, ok := metadata.Sys().(*syscall.Stat_t)
		if !ok {
			return nil
		}
		content := sha256.New()
		var mode [4]byte
		binary.LittleEndian.PutUint32(mode[:], uint32(stat.Mode))
		content.Write(mode[:])
		switch {
		case metadata.Mode()&os.ModeSymlink != 0:
			content.Write([]byte("symlink"))
			target, err := os.Readlink(path)
			if err != nil {
				return nil
			}
			content.Write([]byte(target))
		case metadata.Mode().IsRegular():
			content.Write([]byte("file"))
			file, err := os.Open(path)
			if err != nil {
				return nil
			}
			buffer := make([]byte, 65536)
			for {
				if ctx.Err() != nil {
					file.Close()
					return nil
				}
				n, readErr := file.Read(buffer)
				if n > 0 {
					content.Write(buffer[:n])
				}
				if readErr != nil {
					file.Close()
					if readErr != io.EOF {
						return nil
					}
					break
				}
			}
		default:
			return nil
		}
		hash.Write(content.Sum(nil))
	}
	identity := hex.EncodeToString(hash.Sum(nil))
	return &identity
}
