package adoption

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Cancel only after exclusive overlay output creation has actually begun. The
// production streaming code observes the ordinary context; no copy is mocked.
type sensitiveOverlayCopyCancellation struct {
	context.Context
	cancel   context.CancelFunc
	parent   string
	files    map[string]string
	observed bool
}

func (c *sensitiveOverlayCopyCancellation) Err() error {
	if c.Context.Err() != nil {
		return c.Context.Err()
	}
	stages, err := filepath.Glob(filepath.Join(c.parent, ".otto-adoption-stage-*"))
	if err == nil {
		for _, stage := range stages {
			for name := range c.files {
				if _, err := os.Lstat(filepath.Join(stage, "profile", filepath.FromSlash(name))); err == nil {
					c.observed = true
					c.cancel()
					return c.Context.Err()
				}
			}
		}
	}
	return nil
}

func TestSensitiveOverlayCopyCancellationRetainsSourcesAndPublishesNothing(t *testing.T) {
	c := sensitiveOverlayFixture(t)
	before := sensitiveOverlayObservation(t, c.directory)
	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &sensitiveOverlayCopyCancellation{Context: base, cancel: cancel, parent: filepath.Dir(c.f.input.Destination), files: c.files}
	_, err := Prepare(ctx, c.input(t))
	if !ctx.observed || !errors.Is(err, context.Canceled) {
		t.Fatal("real overlay streaming did not observe cancellation", err)
	}
	if _, err := os.Lstat(c.f.input.Destination); !os.IsNotExist(err) {
		t.Fatal("canceled composition published a generation")
	}
	stages, err := filepath.Glob(filepath.Join(ctx.parent, ".otto-adoption-stage-*"))
	if err != nil || len(stages) != 0 {
		t.Fatal("owned canceled private stage retained", err)
	}
	if !reflect.DeepEqual(before, sensitiveOverlayObservation(t, c.directory)) {
		t.Fatal("canceled composition changed overlay source")
	}
	assertSources(t, c.f)
}

func TestSensitiveOverlayComposedLoadRejectsArchivedProofOrTargetPayloadTamper(t *testing.T) {
	for _, target := range []string{"archived-proof", "target-payload"} {
		t.Run(target, func(t *testing.T) {
			c := sensitiveOverlayFixture(t)
			p, err := Prepare(context.Background(), c.input(t))
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(c.f.input.Destination, "selection", "sensitive-overlay.json")
			if target == "target-payload" {
				path = filepath.Join(p.ProfileDirectory(), "tls", "key.pem")
			}
			mustWrite(t, path, []byte("synthetic changed bytes"))
			if _, err := LoadPrepared(context.Background(), c.f.input.Destination, p.ReceiptSHA256()); err == nil {
				t.Fatal("composed prepared load accepted changed proof/payload")
			}
			assertSources(t, c.f)
		})
	}
}

func TestSensitiveOverlayPrepareRejectsDirectorySymlinkWithoutFollowingOutsideCapture(t *testing.T) {
	c := sensitiveOverlayFixture(t)
	path := filepath.Join(c.directory, ".claude", "empty")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(filepath.Dir(c.directory), "outside-authorized-workspace")
	if err := os.Mkdir(outside, 0700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(outside, "private.txt"), []byte("outside synthetic source"))
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	before := sensitiveOverlayObservation(t, c.directory)
	outsideBefore := treeSHA(t, outside)
	if _, err := Prepare(context.Background(), c.input(t)); err == nil {
		t.Fatal("directory symlink was admitted as captured bytes")
	}
	if _, err := os.Lstat(c.f.input.Destination); !os.IsNotExist(err) {
		t.Fatal("invalid directory link published a generation")
	}
	if !reflect.DeepEqual(before, sensitiveOverlayObservation(t, c.directory)) || !sameTree(outsideBefore, treeSHA(t, outside)) {
		t.Fatal("rejecting capture link modified source/external content")
	}
	assertSources(t, c.f)
}

func TestSensitiveOverlayCapturedOwnerIncludesSeventhArchivedProof(t *testing.T) {
	c := sensitiveOverlayFixture(t)
	p, err := Prepare(context.Background(), c.input(t))
	if err != nil {
		t.Fatal(err)
	}
	owner, err := p.AcquireCapturedOwner(context.Background())
	if err != nil {
		t.Fatal("composed receipt lost original private capture ownership", err)
	}
	defer owner.Close()
	if err := owner.AssertPrepared(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(c.f.input.Destination, "selection", "sensitive-overlay.json"), []byte("synthetic changed proof"))
	if err := owner.AssertExclusive(context.Background(), c.f.input.Generation); err == nil {
		t.Fatal("private capture owner did not pin overlay provenance")
	}
	assertSources(t, c.f)
}
