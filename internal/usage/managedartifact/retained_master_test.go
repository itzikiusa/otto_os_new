package managedartifact

import (
	"context"
	"os"
	"strings"
	"testing"
)

type retainedMasterBoundaryContext struct {
	context.Context
	calls         int
	atRuntimeHash func()
}

func (c *retainedMasterBoundaryContext) Err() error {
	c.calls++
	// Admission=1; packed retained verification=2..4; held master verification=5..7.
	// The eighth call is the first expanded-runtime hashing loop, after the
	// runtime descriptor is open. This boundary is asserted below, not assumed.
	if c.calls == 8 {
		c.atRuntimeHash()
	}
	return nil
}

func TestMaterializeRetainedRuntimeRechecksOriginalMasterAfterRuntimeHash(t *testing.T) {
	root, _, packed, download := materializationBoundaryDownload(t)
	pin, expanded := materializeRuntimeFixture()
	runner := func(ctx context.Context, dir, path string) error { return fakeMaterializeExpanded(path, expanded) }
	first, err := materializeArtifact(context.Background(), root, download, pin, runner)
	if err != nil {
		t.Fatal(err)
	}
	changed := false
	ctx := &retainedMasterBoundaryContext{Context: context.Background(), atRuntimeHash: func() {
		if err := os.Chmod(download.Path, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(download.Path, []byte(strings.Repeat("!", len(packed))), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(download.Path, 0400); err != nil {
			t.Fatal(err)
		}
		changed = true
	}}
	candidate, err := materializeArtifact(ctx, root, download, pin, func(context.Context, string, string) error {
		t.Fatal("retained runtime unexpectedly executed")
		return nil
	})
	if !changed {
		t.Fatal("regression did not cross retained runtime hash boundary", ctx.calls)
	}
	if err == nil || candidate.Path != "" {
		t.Fatal("retained runtime returned success after its download master changed", candidate, err)
	}
	got, e := os.ReadFile(first.Path)
	if e != nil || string(got) != string(expanded) {
		t.Fatal("previous valid runtime changed", e)
	}
}
