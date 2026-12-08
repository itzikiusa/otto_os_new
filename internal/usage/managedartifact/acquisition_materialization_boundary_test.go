package managedartifact

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests use synthetic HTTP bytes only. They never execute a binary or
// access a listener, user profile, selected runtime or external network.
func materializationBoundaryDownload(t *testing.T) (string, Artifact, string, Candidate) {
	t.Helper()
	root, artifact, packed := artifactFixture(t)
	client := &http.Client{Transport: fixtureRoundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, ContentLength: artifact.Bytes,
			Body: io.NopCloser(strings.NewReader(packed)), Header: make(http.Header), Request: r}, nil
	})}
	candidate, err := acquireArtifact(context.Background(), root, artifact, client)
	if err != nil {
		t.Fatal(err)
	}
	return root, artifact, packed, candidate
}

func TestManagedArtifactMaterializationBoundaryMasterCannotExecute(t *testing.T) {
	_, _, packed, download := materializationBoundaryDownload(t)
	info, err := os.Lstat(download.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0400 {
		t.Fatalf("packed master must be readonly and nonexecutable (0400), got %s", info.Mode())
	}
	got, err := os.ReadFile(download.Path)
	if err != nil || string(got) != packed {
		t.Fatalf("master bytes changed: %v", err)
	}
}

func TestManagedArtifactMaterializationBoundaryMasterHasSeparateDownloadName(t *testing.T) {
	root, artifact, _, download := materializationBoundaryDownload(t)
	want := filepath.Join(root, "clickhouse", artifact.Version, artifact.OS+"-"+artifact.Arch, "download")
	if download.Path != want {
		t.Fatalf("packed master must have separate download path; got %q, want %q", download.Path, want)
	}
	// Acquisition must not fabricate the runtime publication. Materialization
	// will own this separate leaf only after the original child/group joins.
	runtimePath := filepath.Join(filepath.Dir(want), "runtime", "clickhouse")
	if _, err := os.Lstat(runtimePath); !os.IsNotExist(err) {
		t.Fatalf("download-only acquisition published a runtime: %v", err)
	}
}

func TestManagedArtifactMaterializationBoundaryRetainedDownloadReverified(t *testing.T) {
	root, artifact, packed, download := materializationBoundaryDownload(t)
	before, err := os.Lstat(download.Path)
	if err != nil {
		t.Fatal(err)
	}
	forbidden := &http.Client{Transport: fixtureRoundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("intact retained download must not redownload")
		return nil, nil
	})}
	again, err := acquireArtifact(context.Background(), root, artifact, forbidden)
	if err != nil || again.Path != download.Path {
		t.Fatalf("retained packed master not reused: %v", err)
	}
	after, err := os.Lstat(download.Path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("retained packed master identity changed: %v", err)
	}
	// Owner permissions can be changed, so readonly is not a trust proof. A
	// legitimate self-replacement (or corruption) cannot redefine this pin.
	if err := os.Chmod(download.Path, 0600); err != nil {
		t.Fatal(err)
	}
	sameLengthDifferentBytes := strings.Repeat("!", len(packed))
	if err := os.WriteFile(download.Path, []byte(sameLengthDifferentBytes), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(download.Path, 0400); err != nil {
		t.Fatal(err)
	}
	if _, err := acquireArtifact(context.Background(), root, artifact, forbidden); err == nil {
		t.Fatal("changed download digest silently accepted as a new runtime identity")
	}
	got, err := os.ReadFile(download.Path)
	if err != nil || string(got) != sameLengthDifferentBytes {
		t.Fatalf("invalid retained master was overwritten: %v", err)
	}
}
