package managedartifact

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Fake HTTP is a deterministic filesystem-mutation boundary, never a network call.
func TestReviewManagedArtifactNeverAdoptsReplacementDirectory(t *testing.T) {
	for _, symlink := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary-directory", true: "symlink"}[symlink], func(t *testing.T) {
			root, artifact, data := artifactFixture(t)
			foreign := t.TempDir()
			if e := os.Chmod(foreign, 0700); e != nil {
				t.Fatal(e)
			}
			if e := os.WriteFile(filepath.Join(foreign, "foreign-sentinel"), []byte("leave foreign bytes alone"), 0600); e != nil {
				t.Fatal(e)
			}
			changed := false
			client := &http.Client{Transport: fixtureRoundTrip(func(r *http.Request) (*http.Response, error) {
				directory := filepath.Join(root, "clickhouse", artifact.Version, artifact.OS+"-"+artifact.Arch)
				if e := os.Rename(directory, filepath.Join(root, "original-arch-retained")); e != nil {
					t.Fatal(e)
				}
				if symlink {
					if e := os.Symlink(foreign, directory); e != nil {
						t.Fatal(e)
					}
				} else {
					if e := os.Rename(foreign, directory); e != nil {
						t.Fatal(e)
					}
					foreign = directory
				}
				changed = true
				return &http.Response{StatusCode: 200, ContentLength: artifact.Bytes, Body: io.NopCloser(strings.NewReader(data)), Header: make(http.Header), Request: r}, nil
			})}
			if _, e := acquireArtifact(context.Background(), root, artifact, client); e == nil {
				t.Fatal("replacement directory was adopted as the owned candidate namespace")
			}
			if !changed {
				t.Fatal("regression did not cross post-validation HTTP boundary")
			}
			entries, e := os.ReadDir(foreign)
			if e != nil {
				t.Fatal(e)
			}
			if len(entries) != 1 || entries[0].Name() != "foreign-sentinel" {
				t.Fatal("foreign replacement namespace mutated", entries)
			}
			if raw, e := os.ReadFile(filepath.Join(foreign, "foreign-sentinel")); e != nil || string(raw) != "leave foreign bytes alone" {
				t.Fatal("foreign sentinel changed", e)
			}
		})
	}
}

type reviewMutationContext struct {
	context.Context
	calls    int
	once     sync.Once
	onVerify func()
}

func (c *reviewMutationContext) Err() error {
	c.calls++
	if c.calls == 2 {
		c.once.Do(c.onVerify)
	}
	return nil
}

func TestReviewManagedArtifactReuseRejectsTargetReplacementDuringHash(t *testing.T) {
	root, artifact, data := artifactFixture(t)
	client := &http.Client{Transport: fixtureRoundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, ContentLength: artifact.Bytes, Body: io.NopCloser(strings.NewReader(data)), Header: make(http.Header), Request: r}, nil
	})}
	candidate, e := acquireArtifact(context.Background(), root, artifact, client)
	if e != nil {
		t.Fatal(e)
	}
	replacement := strings.Repeat("x", len(data))
	changed := false
	ctx := &reviewMutationContext{Context: context.Background(), onVerify: func() {
		// Acquire's first Err is admission; second Err is the existing-file hash
		// loop, after the exact original descriptor was opened/fstat-validated.
		if e := os.Rename(candidate.Path, candidate.Path+".original-retained"); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(candidate.Path, []byte(replacement), 0700); e != nil {
			t.Fatal(e)
		}
		changed = true
	}}
	if _, e := acquireArtifact(ctx, root, artifact, client); e == nil {
		t.Fatal("verified original descriptor was confused with replacement Candidate.Path")
	}
	if !changed {
		t.Fatal("regression did not reach existing descriptor hash boundary")
	}
	if raw, e := os.ReadFile(candidate.Path); e != nil || string(raw) != replacement {
		t.Fatal("replacement target was modified or removed", e)
	}
	if raw, e := os.ReadFile(candidate.Path + ".original-retained"); e != nil || string(raw) != data {
		t.Fatal("original file bytes changed", e)
	}
}

type reviewMutatingBody struct {
	reader io.Reader
	once   sync.Once
	mutate func()
}

func (b *reviewMutatingBody) Read(p []byte) (int, error) {
	b.once.Do(b.mutate)
	return b.reader.Read(p)
}
func (b *reviewMutatingBody) Close() error { return nil }
func TestReviewManagedArtifactNeverPublishesOrUnlinksReplacementTemporary(t *testing.T) {
	root, artifact, data := artifactFixture(t)
	changed := false
	var foreign string
	body := &reviewMutatingBody{reader: strings.NewReader(data), mutate: func() {
		directory := filepath.Join(root, "clickhouse", artifact.Version, artifact.OS+"-"+artifact.Arch)
		entries, e := os.ReadDir(directory)
		if e != nil {
			t.Fatal(e)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".download-") {
				foreign = filepath.Join(directory, entry.Name())
				if e := os.Rename(foreign, filepath.Join(directory, "original-temp-retained")); e != nil {
					t.Fatal(e)
				}
				if e := os.WriteFile(foreign, []byte("foreign replacement temp"), 0600); e != nil {
					t.Fatal(e)
				}
				changed = true
				break
			}
		}
		if !changed {
			t.Fatal("original temporary was not captured before body read")
		}
	}}
	client := &http.Client{Transport: fixtureRoundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, ContentLength: artifact.Bytes, Body: body, Header: make(http.Header), Request: r}, nil
	})}
	if _, e := acquireArtifact(context.Background(), root, artifact, client); e == nil {
		t.Fatal("replacement temporary published")
	}
	if !changed {
		t.Fatal("mutation boundary not reached")
	}
	if raw, e := os.ReadFile(foreign); e != nil || string(raw) != "foreign replacement temp" {
		t.Fatal("foreign temporary unlinked or modified", e)
	}
}
