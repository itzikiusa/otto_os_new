package filesystemhttp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"otto/internal/core"
	"otto/internal/secretpaths"
)

// This is the predecessor's on-disk Local History layout. The same project
// and blob IDs remain readable after restoring the predecessor.
type scratchHistoryRecord struct {
	Seq       uint64 `json:"seq,omitempty"`
	ID        string `json:"id"`
	Root      string `json:"root"`
	Path      string `json:"path"`
	Relative  string `json:"rel_path"`
	Event     string `json:"event_kind"`
	Label     string `json:"label"`
	Timestamp int64  `json:"timestamp_ms"`
	Size      int    `json:"size_bytes"`
	Digest    string `json:"sha256"`
}

type scratchHistoryIndex struct {
	NextSeq uint64            `json:"next_seq"`
	Entries []json.RawMessage `json:"entries"`
}

var scratchHistoryLock sync.Mutex

func scratchHistoryBucket(project string) string {
	digest := sha256.Sum256([]byte(project))
	return hex.EncodeToString(digest[:8])
}

func (s *Scratches) recordHistory(protected *secretpaths.ProtectedSet, project, path string, data []byte, event, label string, dedup bool, days int) {
	if protected.IsDeniedDir(path) || protected.IsDeniedFile(path) || !scratchSnapshotText(data) {
		return
	}
	rel, err := filepath.Rel(project, path)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return
	}
	digest := sha256.Sum256(data)
	blob := hex.EncodeToString(digest[:])
	dir := filepath.Join(s.dataDir, "ide-local-history", scratchHistoryBucket(project))
	scratchHistoryLock.Lock()
	defer scratchHistoryLock.Unlock()
	if err = os.MkdirAll(dir, 0700); err != nil {
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	var index scratchHistoryIndex
	if raw, err := root.ReadFile("index.json"); err == nil {
		if json.Unmarshal(raw, &index) != nil {
			// Leave an unreadable predecessor timeline and its blobs intact.
			return
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return
	}
	if dedup {
		for _, raw := range slices.Backward(index.Entries) {
			var previous scratchHistoryRecord
			if json.Unmarshal(raw, &previous) != nil {
				return
			}
			if previous.Path == path {
				if previous.Digest == blob && previous.Event != "deleted" {
					return
				}
				break
			}
		}
	}
	if err = root.MkdirAll("blobs", 0700); err != nil {
		return
	}
	blobFile := filepath.Join("blobs", blob+".blob")
	if _, err = root.Stat(blobFile); errors.Is(err, fs.ErrNotExist) {
		if err = replaceScratchHistoryFile(root, blobFile, data); err != nil {
			return
		}
	} else if err != nil {
		return
	}
	now := time.Now().UnixMilli()
	if index.NextSeq < ^uint64(0) {
		index.NextSeq++
	}
	raw, err := json.Marshal(scratchHistoryRecord{
		Seq: index.NextSeq, ID: "lh_"+core.NewID(), Root: project, Path: path,
		Relative: rel, Event: event, Label: label, Timestamp: now, Size: len(data), Digest: blob,
	})
	if err != nil {
		return
	}
	index.Entries = append(index.Entries, raw)
	removed := map[string]bool{}
	index.Entries = slices.DeleteFunc(index.Entries, func(raw json.RawMessage) bool {
		var record scratchHistoryRecord
		if json.Unmarshal(raw, &record) == nil && record.Timestamp < now-int64(days)*86_400_000 {
			removed[record.Digest] = true
			return true
		}
		return false
	})
	if len(index.Entries) > 250 {
		for _, raw := range index.Entries[:len(index.Entries)-250] {
			var record scratchHistoryRecord
			if json.Unmarshal(raw, &record) == nil {
				removed[record.Digest] = true
			}
		}
		index.Entries = index.Entries[len(index.Entries)-250:]
	}
	encoded, err := json.Marshal(index)
	if err != nil || replaceScratchHistoryFile(root, "index.json", encoded) != nil {
		return
	}
	if len(removed) == 0 {
		return
	}
	for _, raw := range index.Entries {
		var record scratchHistoryRecord
		if json.Unmarshal(raw, &record) != nil {
			return // The reference set is incomplete.
		}
		delete(removed, record.Digest)
	}
	for digest := range removed {
		if decoded, err := hex.DecodeString(digest); err == nil && len(decoded) == sha256.Size {
			_ = root.Remove(filepath.Join("blobs", digest+".blob"))
		}
	}
}

func replaceScratchHistoryFile(root *os.Root, path string, data []byte) error {
	tmp, _, err := prepareScratchBytes(root, data, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	return root.Rename(tmp, path)
}
