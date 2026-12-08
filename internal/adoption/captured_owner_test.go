package adoption

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCapturedOwnerRetainsGenerationWithoutStoppingIndependentSource(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	owner, err := p.AcquireCapturedOwner(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	release, err := owner.Retain(context.Background(), f.input.Generation)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := owner.AssertCaptured(context.Background(), f.input.Generation); err != nil {
		t.Fatal(err)
	}
	// Original source continues independently AFTER the immutable captured point.
	// This is not an old-app shutdown, relaunch gate or source-profile lock.
	mustWrite(t, filepath.Join(f.input.SourceProfile, "independent-source-new-state.txt"), []byte("source still works independently"))
	mustWrite(t, filepath.Join(f.input.NativeDirectory, "independent-native-new-state.txt"), []byte("source UI can keep changing"))
	if err := owner.AssertCaptured(context.Background(), f.input.Generation); err != nil {
		t.Fatal("capture authority incorrectly depended on current source runtime", err)
	}
	if err := owner.Close(); err == nil {
		t.Fatal("live target borrower released captured authority")
	}
	if err := owner.AssertCaptured(context.Background(), f.input.Generation); err != nil {
		t.Fatal("failed early Close discarded retained owner", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	if err := owner.AssertCaptured(context.Background(), f.input.Generation); err == nil {
		t.Fatal("closed capture owner remained authoritative")
	}
}
func TestCapturedOwnerLocksActualCaptureAndRejectsOtherGeneration(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	owner, err := p.AcquireCapturedOwner(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	second, err := LoadPrepared(context.Background(), f.input.Destination, p.ReceiptSHA256())
	if err != nil {
		t.Fatal(err)
	}
	if other, e := second.AcquireCapturedOwner(context.Background()); e == nil {
		_ = other.Close()
		t.Fatal("another owner acquired same captured receipt")
	}
	if err := owner.AssertCaptured(context.Background(), "wrong-generation"); err == nil {
		t.Fatal("capture owner accepted unrelated generation")
	}
	if release, err := owner.Retain(context.Background(), "wrong-generation"); err == nil {
		_ = release()
		t.Fatal("unrelated target borrowed capture")
	}
}
func TestCapturedOwnerRejectsArchivedCaptureTamperAndReceiptReplacement(t *testing.T) {
	for _, mutation := range []string{"archive", "receipt"} {
		t.Run(mutation, func(t *testing.T) {
			f := fixture(t)
			p := prepare(t, f)
			owner, err := p.AcquireCapturedOwner(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer owner.Close()
			if mutation == "archive" {
				mustWrite(t, filepath.Join(f.input.Destination, "selection", "envelope.json"), []byte("changed captured values"))
			} else {
				path := filepath.Join(f.input.Destination, "prepared.json")
				raw, e := os.ReadFile(path)
				if e != nil {
					t.Fatal(e)
				}
				if e = os.Rename(path, path+".original-retained"); e != nil {
					t.Fatal(e)
				}
				mustWrite(t, path, raw)
			}
			if err := owner.AssertCaptured(context.Background(), f.input.Generation); err == nil {
				t.Fatal("changed/replaced captured generation remained authoritative")
			}
		})
	}
}
func TestCapturedOwnerProductionCapabilityActivatesPreparedGeneration(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	owner, err := p.AcquireCapturedOwner(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	release, err := owner.Retain(context.Background(), f.input.Generation)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	active, err := p.ActivateNormal(context.Background(), owner)
	if err != nil {
		t.Fatal("real captured authority could not activate independent target", err)
	}
	if err := active.MarkReady(context.Background(), readyProbe{}); err != nil {
		t.Fatal(err)
	}
	if err := active.Validate(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestCapturedOwnerBindsActualPreparedTargetAndReleasesReceiptLock(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	owner, err := p.AcquireCapturedOwner(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if err := owner.AssertPrepared(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	otherFixture := fixture(t)
	other := prepare(t, otherFixture)
	if f.input.Generation != otherFixture.input.Generation {
		t.Fatal("fixture requires same generation in distinct prepared targets")
	}
	if err := owner.AssertPrepared(context.Background(), other); err == nil {
		t.Fatal("same generation authorized unrelated prepared target")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := owner.AssertCaptured(canceled, f.input.Generation); err == nil {
		t.Fatal("canceled proof succeeded")
	}
	if release, err := owner.Retain(canceled, f.input.Generation); err == nil {
		_ = release()
		t.Fatal("canceled borrower retained capture")
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := p.AcquireCapturedOwner(context.Background())
	if err != nil {
		t.Fatal("original descriptor Close did not release actual receipt lock", err)
	}
	defer next.Close()
}
