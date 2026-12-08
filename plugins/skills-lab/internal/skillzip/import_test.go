package skillzip

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type archiveEntry struct {
	name string
	body string
	mode os.FileMode
}

func archive(t *testing.T, method uint16, entries ...archiveEntry) []byte {
	t.Helper()
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	for _, entry := range entries {
		header := zip.FileHeader{Name: entry.name, Method: method}
		if entry.mode != 0 {
			header.SetMode(entry.mode)
		}
		file, err := writer.CreateHeader(&header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(file, entry.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func stage(t *testing.T, data []byte) (string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "archive.zip"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "package"), 0o755); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	return dir, hex.EncodeToString(digest[:])
}

func TestStageStoreAndDeflatePackages(t *testing.T) {
	for _, method := range []uint16{zip.Store, zip.Deflate} {
		t.Run(map[uint16]string{zip.Store: "stored", zip.Deflate: "deflated"}[method], func(t *testing.T) {
			data := archive(t, method,
				archiveEntry{name: "upload/my-skill/", mode: os.ModeDir | 0o755},
				archiveEntry{name: "upload/my-skill/SKILL.md", body: "# Imported\n"},
				archiveEntry{name: "upload/my-skill/references/SKILL.md", body: "nested"},
				archiveEntry{name: "upload/my-skill/scripts/main.sh", body: "#!/bin/sh\n"},
				archiveEntry{name: "upload/my-skill/samples/example.bin", body: "\x00\xff"},
				archiveEntry{name: "outside.txt", body: "outside the selected package"},
			)
			dir, digest := stage(t, data)
			got, err := Extract(context.Background(), dir, digest, "")
			if err != nil || got.Name != "my-skill" || got.ArchiveSHA256 != digest || got.Files != 4 || got.ExpandedBytes != 29 {
				t.Fatalf("unexpected stage result: %+v, %v", got, err)
			}
			root := filepath.Join(dir, "package")
			for file, want := range map[string]string{
				"SKILL.md": "# Imported\n", "references/SKILL.md": "nested",
				"scripts/main.sh": "#!/bin/sh\n", "samples/example.bin": "\x00\xff",
			} {
				loaded, err := os.ReadFile(filepath.Join(root, file))
				if err != nil || string(loaded) != want {
					t.Fatalf("%s contents = %q, %v", file, loaded, err)
				}
			}
			if _, err := os.Stat(filepath.Join(root, "outside.txt")); !os.IsNotExist(err) {
				t.Fatalf("out-of-package entry landed: %v", err)
			}
			info, err := os.Stat(filepath.Join(root, "scripts/main.sh"))
			if err != nil || info.Mode().Perm() != 0o755 {
				t.Fatalf("script mode changed: %v, %v", info, err)
			}
		})
	}
}

func TestWrappedAndRootPackagesHonorExplicitName(t *testing.T) {
	for _, path := range []string{"SKILL.md", "source/SKILL.md"} {
		dir, digest := stage(t, archive(t, zip.Store, archiveEntry{name: path, body: "# My skill"}))
		got, err := Extract(context.Background(), dir, digest, "target_2")
		if err != nil || got.Name != "target_2" {
			t.Fatalf("%s: got %+v, %v", path, got, err)
		}
	}
}

func TestAmbiguousAndUnsafeInputsDoNotStageAnyFiles(t *testing.T) {
	const entry = "sample/SKILL.md"
	for _, tc := range []struct {
		name  string
		other archiveEntry
	}{
		{"duplicate", archiveEntry{name: entry, body: "new"}},
		{"case collision", archiveEntry{name: "sample/skill.md", body: "new"}},
		{"file versus directory", archiveEntry{name: entry + "/resource.txt"}},
		{"second top-level skill", archiveEntry{name: "other/SKILL.md"}},
		{"symlink metadata", archiveEntry{name: "outside-link", mode: os.ModeSymlink | 0o777, body: "outside"}},
		{"unsafe filename", archiveEntry{name: "sample/with space.md"}},
		{"unsupported separator", archiveEntry{name: "sample/reference\\nested.md"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, digest := stage(t, archive(t, zip.Store, archiveEntry{name: entry, body: "# unchanged"}, tc.other))
			if _, err := Extract(context.Background(), dir, digest, ""); err == nil {
				t.Fatal("worker accepted archive reserved for the native importer")
			}
			entries, err := os.ReadDir(filepath.Join(dir, "package"))
			if err != nil || len(entries) != 0 {
				t.Fatalf("invalid metadata caused partial extraction: %v, %v", entries, err)
			}
		})
	}
}

func TestDigestAndCancellationProtectPrivateStage(t *testing.T) {
	dir, digest := stage(t, archive(t, zip.Deflate, archiveEntry{name: "test/SKILL.md", body: "# content"}))
	if _, err := Extract(context.Background(), dir, strings.Repeat("a", 64), ""); err == nil {
		t.Fatal("worker accepted mismatched upload digest")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Extract(ctx, dir, digest, ""); err == nil {
		t.Fatal("cancelled operation extracted a package")
	}
	entries, err := os.ReadDir(filepath.Join(dir, "package"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("invalid stage result %v, %v", entries, err)
	}
}

func TestStageNeverOverwritesAPartialPackage(t *testing.T) {
	dir, digest := stage(t, archive(t, zip.Store, archiveEntry{name: "test/SKILL.md", body: "replacement"}))
	file := filepath.Join(dir, "package/SKILL.md")
	if err := os.WriteFile(file, []byte("leftover"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Extract(context.Background(), dir, digest, ""); err == nil {
		t.Fatal("unexpected retry into a nonempty package")
	}
	got, err := os.ReadFile(file)
	if err != nil || string(got) != "leftover" {
		t.Fatalf("partial package overwritten: %q, %v", got, err)
	}
}

func TestActualExpansionTotalBoundary(t *testing.T) {
	for _, extra := range []int{0, 1} {
		digestBody := strings.Repeat("x", int(maxExpandedBytes)-1+extra)
		dir, digest := stage(t, archive(t, zip.Deflate,
			archiveEntry{name: "limit/SKILL.md", body: "x"}, archiveEntry{name: "limit/extra.txt", body: digestBody}))
		result, err := Extract(context.Background(), dir, digest, "")
		if extra == 0 && (err != nil || result.ExpandedBytes != maxExpandedBytes) {
			t.Fatalf("expanded at limit: %+v, %v", result, err)
		}
		if extra != 0 && err == nil {
			t.Fatal("worker accepted data beyond the expansion limit")
		}
	}
}

func TestIneligibleArchiveLayoutsLeaveTheStageEmpty(t *testing.T) {
	original := archive(t, zip.Store,
		archiveEntry{name: "sample/SKILL.md", body: "# valid"},
		archiveEntry{name: "outside.txt", body: "outside"})
	for _, tc := range []struct {
		name      string
		transform func([]byte) []byte
	}{
		{"unknown trailing bytes", func(b []byte) []byte { return append(b, 0) }},
		{"multiple disks", func(b []byte) []byte { b[len(b)-18] = 1; return b }},
		{"encrypted flag", func(b []byte) []byte {
			central := bytes.Index(b, []byte{'P', 'K', 1, 2})
			b[central+8] |= 1
			return b
		}},
		{"broken outside local header", func(b []byte) []byte {
			header := bytes.Index(b[4:], []byte{'P', 'K', 3, 4}) + 4
			b[header] = '!'
			return b
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, digest := stage(t, tc.transform(bytes.Clone(original)))
			if _, err := Extract(context.Background(), dir, digest, ""); err == nil {
				t.Fatal("worker processed an archive layout that must use native fallback")
			}
			entries, err := os.ReadDir(filepath.Join(dir, "package"))
			if err != nil || len(entries) != 0 {
				t.Fatalf("invalid structure entered package %v, %v", entries, err)
			}
		})
	}
}
