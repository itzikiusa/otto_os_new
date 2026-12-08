package telemetrycollector

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestSourceCopyTruncateKeepsAppenderWritingToLiveFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "collector.log")
	appender, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer appender.Close()
	appender.Write([]byte("small\n"))
	if rotated, err := copyTruncateIfOver(path, 64); err != nil || rotated {
		t.Fatal(rotated, err)
	}
	if _, err := os.Stat(path + ".1"); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	appender.Write(bytes.Repeat([]byte{'x'}, 100))
	if rotated, err := copyTruncateIfOver(path, 64); err != nil || !rotated {
		t.Fatal(rotated, err)
	}
	kept, err := os.ReadFile(path + ".1")
	if err != nil || !bytes.HasPrefix(kept, []byte("small\n")) || len(kept) != 106 {
		t.Fatal(string(kept), err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() != 0 {
		t.Fatal(info, err)
	}
	appender.Write([]byte("after\n"))
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "after\n" {
		t.Fatal(string(got), err)
	}
	if rotated, err := copyTruncateIfOver(filepath.Join(dir, "missing.log"), 64); err != nil || rotated {
		t.Fatal(rotated, err)
	}
}
func archiveFixture(t *testing.T, headers []*tar.Header, contents [][]byte) ([]byte, string) {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for i, h := range headers {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if len(contents) > i {
			if _, err := tw.Write(contents[i]); err != nil {
				t.Fatal(err)
			}
		}
	}
	tw.Close()
	gz.Close()
	raw := b.Bytes()
	digest := sha256.Sum256(raw)
	return raw, hex.EncodeToString(digest[:])
}
func TestInstallArchivePreservesPriorBinaryOnBadHashOrMember(t *testing.T) {
	for _, kind := range []string{"hash", "symlink", "duplicate", "traversal"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "otelcol-contrib")
			stamp := filepath.Join(dir, "binary.sha256")
			os.WriteFile(bin, []byte("prior working binary"), 0700)
			os.WriteFile(stamp, []byte("prior stamp"), 0600)
			headers := []*tar.Header{{Name: "otelcol-contrib", Typeflag: tar.TypeReg, Mode: 0755, Size: 3}}
			contents := [][]byte{[]byte("new")}
			switch kind {
			case "symlink":
				headers[0] = &tar.Header{Name: "otelcol-contrib", Typeflag: tar.TypeSymlink, Linkname: "outside"}
				contents = nil
			case "duplicate":
				headers = append(headers, &tar.Header{Name: "otelcol-contrib", Typeflag: tar.TypeReg, Mode: 0755, Size: 3})
				contents = append(contents, []byte("bad"))
			case "traversal":
				headers[0].Name = "../otelcol-contrib"
			}
			raw, hash := archiveFixture(t, headers, contents)
			if kind == "hash" {
				hash = "bad"
			}
			if _, err := installArchive(context.Background(), dir, bytes.NewReader(raw), hash); err == nil {
				t.Fatal("unsafe archive accepted")
			}
			got, _ := os.ReadFile(bin)
			saved, _ := os.ReadFile(stamp)
			if string(got) != "prior working binary" || string(saved) != "prior stamp" {
				t.Fatal(string(got), string(saved))
			}
		})
	}
}
func TestInstallArchivePublishesOnlyVerifiedRegularBinary(t *testing.T) {
	dir := t.TempDir()
	raw, hash := archiveFixture(t, []*tar.Header{{Name: "otelcol-contrib", Typeflag: tar.TypeReg, Mode: 0755, Size: 6}}, [][]byte{[]byte("binary")})
	bin, err := installArchive(context.Background(), dir, bytes.NewReader(raw), hash)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(bin)
	stamp, _ := os.ReadFile(filepath.Join(dir, "binary.sha256"))
	sum := sha256.Sum256(got)
	if string(got) != "binary" || string(stamp) != hex.EncodeToString(sum[:]) {
		t.Fatal(string(got), string(stamp))
	}
	info, _ := os.Stat(bin)
	if info.Mode().Perm() != 0755 {
		t.Fatal(info.Mode())
	}
}
func TestSelectedReleaseAndExplicitKnownPredecessor(t *testing.T) {
	release, err := releaseFor("darwin", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if release.version != "0.163.2" || release.archiveSHA != "ae0dff18926bc3f1e3ef4d1633c4ad4326781f302da2ba5be2ce215ba86e4b9e" {
		t.Fatal(release)
	}
	if _, err := releaseFor("unsupported", "arch"); err == nil {
		t.Fatal("unsupported release accepted")
	}
}
func TestSourceVerifiedDigestCacheIsKeyedByFileIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bin")
	os.WriteFile(path, []byte("one"), 0600)
	key := collectorFileKey(path)
	if key == nil {
		t.Fatal("missing native file identity")
	}
	rememberDigest(key, "d1")
	if got, ok := verifiedDigest(key); !ok || got != "d1" {
		t.Fatal(got, ok)
	}
	os.WriteFile(path, []byte("other"), 0600)
	changed := collectorFileKey(path)
	if changed == nil || *changed == *key {
		t.Fatal(changed, key)
	}
	if got, ok := verifiedDigest(changed); ok {
		t.Fatal(got)
	}
	if got, ok := verifiedDigest(nil); ok {
		t.Fatal(got)
	}
}
func TestManagedInstallDirectoryRejectsEscapingSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "collector-"+collectorVersion)); err != nil {
		t.Fatal(err)
	}
	if _, err := managedInstallDirectory(dir, collectorVersion); err == nil {
		t.Fatal("escaping install directory accepted")
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatal("outside install directory mutated")
	}
}
