//go:build scriptcandidate || scriptcapability || scriptprocess

package scripts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// Opt-in tag deliberately has no ambient executable discovery or skipped pass.
// Root alone runs it with an explicitly owned binary and mandatory expected hash.
func explicitCandidateBinary(t *testing.T, prefix string) string {
	t.Helper()
	path, want := os.Getenv(prefix+"_BINARY"), os.Getenv(prefix+"_SHA256")
	if path == "" || want == "" || !filepath.IsAbs(path) {
		t.Fatalf("%s_BINARY absolute owned path and %s_SHA256 required", prefix, prefix)
	}
	expected, err := hex.DecodeString(want)
	if err != nil || len(expected) != sha256.Size {
		t.Fatal("invalid mandatory expected helper SHA256")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if !bytes.Equal(expected, sum[:]) {
		t.Fatal("owned helper SHA256 mismatch")
	}
	t.Logf("owned helper sha256=%x bytes=%d", sum, len(raw))
	return path
}
