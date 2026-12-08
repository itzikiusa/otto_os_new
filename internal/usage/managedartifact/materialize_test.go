package managedartifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
)

func materializeRuntimeFixture() (RuntimeIdentity, []byte) {
	// Minimal Mach-O arm64 executable header followed by synthetic bytes; never executed.
	data := []byte{0xcf, 0xfa, 0xed, 0xfe, 0x0c, 0, 0, 1, 0, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	data = append(data, []byte("synthetic expanded runtime")...)
	sum := sha256.Sum256(data)
	return RuntimeIdentity{Version: LatestStableVersion, OS: "darwin", Arch: "arm64", SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(data))}, data
}

// fakeMaterializeExpanded models the official extractor's independent expanded
// inode and explicit embedded chmod, regardless of the coordinator's umask.
// Every pathname here belongs to this synthetic test job; no binary is executed.
func fakeMaterializeExpanded(path string, expanded []byte) (err error) {
	original, err := os.Lstat(path)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".fake-expanded-")
	if err != nil {
		return err
	}
	name := file.Name()
	defer func() { _ = file.Close(); _ = os.Remove(name) }()
	if _, err = file.Write(expanded); err != nil {
		return err
	}
	if err = file.Chmod(0755); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return err
	}
	final, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if os.SameFile(original, final) || !final.Mode().IsRegular() || final.Mode().Perm() != 0755 {
		return fmt.Errorf("synthetic expanded replacement must be a fresh regular0755 inode: %s", final.Mode())
	}
	return nil
}

func TestMaterializeIndependentCopyPublishesExpandedIdentityOnly(t *testing.T) {
	root, _, packed, download := materializationBoundaryDownload(t)
	pin, expanded := materializeRuntimeFixture()
	called := 0
	runtime, err := materializeArtifact(context.Background(), root, download, pin, func(ctx context.Context, dir, path string) error {
		called++
		master, e := os.Lstat(download.Path)
		if e != nil {
			return e
		}
		copy, e := os.Lstat(path)
		if e != nil {
			return e
		}
		if os.SameFile(master, copy) || dir != filepath.Dir(path) || path == download.Path {
			t.Fatal("materializer did not receive independent private inode")
		}
		got, e := os.ReadFile(path)
		if e != nil || string(got) != packed {
			t.Fatal("working copy not verified packed bytes", e)
		}
		// Official Darwin extractor removes its input and copies a fresh expanded inode.
		return fakeMaterializeExpanded(path, expanded)
	})
	if err != nil || called != 1 {
		t.Fatal(runtime, err, called)
	}
	want := filepath.Join(filepath.Dir(download.Path), "runtime", "clickhouse")
	if runtime.Path != want || runtime.Identity != pin || runtime.Download.Path != download.Path {
		t.Fatal("runtime/download identities conflated", runtime)
	}
	got, err := os.ReadFile(download.Path)
	if err != nil || string(got) != packed {
		t.Fatal("packed master changed", err)
	}
	got, err = os.ReadFile(runtime.Path)
	if err != nil || string(got) != string(expanded) {
		t.Fatal("expanded publication missing", err)
	}
}

func TestMaterializeRejectsUnqualifiedArchitectureBeforeRunner(t *testing.T) {
	root, _, _, download := materializationBoundaryDownload(t)
	download.Artifact.Arch = "amd64"
	_, err := Materialize(context.Background(), root, download)
	if err == nil {
		t.Fatal("unqualified amd64 runtime accepted")
	}
}

func TestMaterializeWrongRuntimeAndCancellationPreservePrevious(t *testing.T) {
	for _, failure := range []string{"packed", "wrong-hash", "runner-error", "cancel", "symlink"} {
		t.Run(failure, func(t *testing.T) {
			root, _, packed, download := materializationBoundaryDownload(t)
			pin, expanded := materializeRuntimeFixture()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sentinel := filepath.Join(root, "previous-working-runtime")
			if err := os.WriteFile(sentinel, []byte("previous"), 0700); err != nil {
				t.Fatal(err)
			}
			result, err := materializeArtifact(ctx, root, download, pin, func(ctx context.Context, dir, path string) error {
				switch failure {
				case "packed":
					return nil
				case "runner-error":
					return errors.New("original child failed")
				case "wrong-hash":
					expanded[len(expanded)-1] ^= 1
				case "cancel":
					cancel()
				case "symlink":
					if err := os.Remove(path); err != nil {
						return err
					}
					return os.Symlink(sentinel, path)
				}
				return fakeMaterializeExpanded(path, expanded)
			})
			if err == nil || result.Path != "" {
				t.Fatal("failed materialization exposed runtime", failure, result, err)
			}
			final := filepath.Join(filepath.Dir(download.Path), "runtime", "clickhouse")
			if _, e := os.Lstat(final); !os.IsNotExist(e) {
				t.Fatal("failed materialization published", e)
			}
			got, e := os.ReadFile(download.Path)
			if e != nil || string(got) != packed {
				t.Fatal("master changed", e)
			}
			got, e = os.ReadFile(sentinel)
			if e != nil || string(got) != "previous" {
				t.Fatal("previous runtime changed", e)
			}
		})
	}
}

func TestMaterializeHoldsPublicationUntilRunnerPositiveJoin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root, _, _, download := materializationBoundaryDownload(t)
		pin, expanded := materializeRuntimeFixture()
		entered, release := make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		go func() {
			_, err := materializeArtifact(context.Background(), root, download, pin, func(ctx context.Context, dir, path string) error {
				if err := fakeMaterializeExpanded(path, expanded); err != nil {
					return err
				}
				close(entered)
				<-release
				return nil
			})
			done <- err
		}()
		<-entered
		synctest.Wait()
		final := filepath.Join(filepath.Dir(download.Path), "runtime", "clickhouse")
		if _, err := os.Lstat(final); !os.IsNotExist(err) {
			t.Fatal("published while original runner unjoined", err)
		}
		select {
		case <-done:
			t.Fatal("materialization returned before join")
		default:
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}
