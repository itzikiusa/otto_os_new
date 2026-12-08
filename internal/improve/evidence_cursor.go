package improve

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"otto/internal/rustutf8"
	"syscall"
)

const evidenceMaxRead uint64 = 2 * 1024 * 1024

// A successful-analysis cursor contains hashes and safe skill names, never raw
// transcript content. Source Checkpoint fields all have serde defaults.
type evidenceCheckpoint struct {
	Path     string   `json:"path"`
	Identity string   `json:"identity"`
	Modified string   `json:"modified"`
	FileLen  uint64   `json:"file_len"`
	Offset   uint64   `json:"offset"`
	Anchor   string   `json:"anchor"`
	TrailID  *string  `json:"trail_id"`
	Skills   []string `json:"skills"`
}

func evidenceAnchor(file *os.File, offset uint64) (string, error) {
	start := uint64(0)
	if offset > 256 {
		start = offset - 256
	}
	if _, err := file.Seek(int64(start), io.SeekStart); err != nil {
		return "", err
	}
	raw := make([]byte, int(offset-start))
	if _, err := io.ReadFull(file, raw); err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func readEvidenceDelta(path string, previous evidenceCheckpoint) (string, evidenceCheckpoint, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", evidenceCheckpoint{}, err
	}
	defer file.Close()
	metadata, err := file.Stat()
	if err != nil {
		return "", evidenceCheckpoint{}, err
	}
	stat, ok := metadata.Sys().(*syscall.Stat_t)
	if !ok {
		return "", evidenceCheckpoint{}, fmt.Errorf("learning evidence file identity unavailable")
	}
	length := uint64(metadata.Size())
	identity := fmt.Sprintf("%d:%d", uint64(stat.Dev), uint64(stat.Ino))
	modified := fmt.Sprintf("%d:%d", metadata.ModTime().Unix(), metadata.ModTime().Nanosecond())
	pathText := rustutf8.Lossy([]byte(path))
	same := previous.Path == pathText && previous.Identity == identity && (previous.FileLen != length || previous.Modified == modified) && previous.Offset <= length
	if same {
		anchor, err := evidenceAnchor(file, previous.Offset)
		if err != nil {
			return "", evidenceCheckpoint{}, err
		}
		same = anchor == previous.Anchor
	}
	offset := uint64(0)
	if same {
		offset = previous.Offset
	}
	start := offset
	if length > evidenceMaxRead && length-evidenceMaxRead > start {
		start = length - evidenceMaxRead
	}
	if _, err = file.Seek(int64(start), io.SeekStart); err != nil {
		return "", evidenceCheckpoint{}, err
	}
	raw, err := io.ReadAll(io.LimitReader(file, int64(evidenceMaxRead)))
	if err != nil {
		return "", evidenceCheckpoint{}, err
	}
	skip := 0
	if start > offset {
		skip = bytes.IndexByte(raw, '\n') + 1
		if skip == 0 {
			skip = len(raw)
		}
	}
	complete := bytes.LastIndexByte(raw, '\n') + 1
	nextOffset := offset
	if complete > 0 {
		nextOffset = start + uint64(complete)
	}
	// Source reopens the path for the next anchor. Preserve its replacement-race
	// behavior instead of silently anchoring a stale descriptor.
	anchorFile, err := os.Open(path)
	if err != nil {
		return "", evidenceCheckpoint{}, err
	}
	defer anchorFile.Close()
	anchor, err := evidenceAnchor(anchorFile, nextOffset)
	if err != nil {
		return "", evidenceCheckpoint{}, err
	}
	next := evidenceCheckpoint{Path: pathText, Identity: identity, Modified: modified, FileLen: length, Offset: nextOffset, Anchor: anchor, Skills: append([]string{}, previous.Skills...)}
	if previous.TrailID != nil {
		s := *previous.TrailID
		next.TrailID = &s
	}
	body := ""
	if complete > skip {
		body = rustutf8.Lossy(raw[skip:complete])
	}
	return body, next, nil
}
