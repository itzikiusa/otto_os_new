package product

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBlenderOwnedWaitNeverSignalsReapedPID(t *testing.T) {
	var mu sync.Mutex
	events := []string{}
	observe := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	record := func(s string) { mu.Lock(); events = append(events, s); mu.Unlock() }
	go func() {
		done <- blenderWaitOwned(ctx, func() (bool, error) {
			select {
			case <-observe:
				record("observed")
				return true, nil
			default:
				return false, nil
			}
		}, func() error { record("kill"); close(observe); return nil }, func() error { record("wait"); return nil })
	}()
	cancel()
	if e := <-done; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(events, ",") != "kill,observed,wait" {
		t.Fatal(events)
	}
}
func TestBlenderOwnedWaitObservationFailureStillJoins(t *testing.T) {
	failure := errors.New("observer failed")
	events := []string{}
	e := blenderWaitOwned(context.Background(), func() (bool, error) { return false, failure }, func() error { events = append(events, "kill"); return nil }, func() error { events = append(events, "wait"); return nil })
	if !errors.Is(e, failure) || strings.Join(events, ",") != "kill,wait" {
		t.Fatal(e, events)
	}
}
func TestBlenderNativeOutputTailAndLiteralProgram(t *testing.T) {
	f, e := os.CreateTemp(t.TempDir(), "tail-")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	_, e = f.WriteString("a\r\nb\n\nlast\r")
	if e != nil {
		t.Fatal(e)
	}
	b, e := blenderFileTail(f, 3)
	if e != nil || string(b) != "b\n\nlast\r" {
		t.Fatal(string(b), e)
	}
	if blenderLiteralProgram("blender") != "./blender" || blenderLiteralProgram("/opt/blender") != "/opt/blender" || blenderLiteralProgram("tools/blender") != "tools/blender" {
		t.Fatal("PATH search introduced")
	}
	if _, e = NewBlenderOSExecutor(BlenderOSOptions{TempDir: t.TempDir()}); e == nil {
		t.Fatal("ambient env accepted")
	}
	if _, e = NewBlenderOSExecutor(BlenderOSOptions{TempDir: t.TempDir(), Environment: []string{}}); e != nil {
		t.Fatal(e)
	}
	_ = time.Second
}

func TestBlenderNativeTailRetainsSourceBlankLineBeforeStdout(t *testing.T) {
	f, e := os.CreateTemp(t.TempDir(), "tail-")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	f.WriteString("a\n\n")
	b, e := blenderFileTail(f, 12)
	if e != nil {
		t.Fatal(e)
	}
	err := blenderRenderError(BlenderOutput{ExitCode: 1, Stderr: b, Stdout: []byte("x\n")})
	if err.Error() != "upstream: blender exited with exit status: 1: a\n\nx" {
		t.Fatal(err)
	}
}
func TestBlenderSourceLossyUTF8CommandAndError(t *testing.T) {
	cmd := BlenderRenderCommand("/tool/"+string([]byte{255, 255}), "/job/scene.py", "/job", false)
	if cmd.Program != "/tool/��" {
		t.Fatal(cmd.Program)
	}
	err := blenderRenderError(BlenderOutput{ExitCode: 1, Stderr: []byte{255, 255}})
	if err.Error() != "upstream: blender exited with exit status: 1: ��" {
		t.Fatal(err)
	}
}

func TestBlenderCapturedPATHLookupAndRawComponents(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "first")
	b := filepath.Join(dir, "second")
	os.MkdirAll(a, 0700)
	os.MkdirAll(b, 0700)
	os.WriteFile(filepath.Join(a, "blender"), []byte("blocked"), 0600)
	os.WriteFile(filepath.Join(b, "blender"), []byte("executable"), 0700)
	got, e := blenderResolveProgram("blender", dir, []string{"PATH=first:second"})
	if e != nil || got != b+"/blender" {
		t.Fatal("captured PATH ignored", got, e)
	}
	os.WriteFile(filepath.Join(dir, "blender"), []byte("cwd"), 0700)
	got, e = blenderResolveProgram("blender", dir, []string{"PATH="})
	if e != nil || got != dir+"/./blender" {
		t.Fatal("empty PATH must scan child cwd", got, e)
	}
	got, e = blenderResolveProgram("tools/../blender", dir, []string{"PATH="})
	if e != nil || got != "tools/../blender" {
		t.Fatal("literal relative components changed", got, e)
	}
	if _, e = blenderResolveProgram("otto-private-no-such-program", dir, []string{}); e == nil {
		t.Fatal("absent PATH inherited ambient search")
	}
}
