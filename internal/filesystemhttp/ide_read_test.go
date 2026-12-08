package filesystemhttp

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestIDEFileReadBoundedBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	prefix := bytes.Repeat([]byte{'a'}, maxIDEFileBytes-1)
	partial := append(append([]byte(nil), prefix...), []byte("λ")...)
	truncated := buildIDEFileRead(path, info, partial)
	sum := sha256.Sum256(prefix)
	if truncated.Binary || !truncated.Truncated || !truncated.ReadOnly || truncated.SHA256 != hex.EncodeToString(sum[:]) ||
		len(truncated.Content) != len(prefix) || truncated.LineCount != 1 {
		t.Fatal("large UTF-8 text did not preserve the digest of its complete prefix")
	}
	invalid := buildIDEFileRead(path, info, []byte{0xff, '\n'})
	if !invalid.Binary || !invalid.ReadOnly || invalid.Truncated || invalid.Content != "\uFFFD\n" || invalid.LineCount != 1 {
		t.Fatal("invalid UTF-8 did not keep its read-only lossy preview")
	}
	nul := buildIDEFileRead(path, info, append(bytes.Repeat([]byte{'a'}, 9000), 0))
	if !nul.Binary || !nul.ReadOnly || !nul.Truncated || nul.Content != "" || nul.LineCount != 0 {
		t.Fatal("binary input was not withheld")
	}
}
