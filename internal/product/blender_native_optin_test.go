package product

import (
	"context"
	"errors"
	"os"
	"otto/internal/identity"
	"path/filepath"
	"testing"
	"time"
)

// ROOT-ONLY: controlled private protocol executable, never installed Blender.
// The ordinary/private worker gate skips this without the explicit root switch.
func TestBlenderRootPrivateOSProtocol(t *testing.T) {
	if os.Getenv("OTTO_TEST_PRODUCT_BLENDER_OS") != "1" {
		t.Skip("root-only private process control")
	}
	s, story, att, _ := blenderFixture(t, &blenderMock{})
	dir := t.TempDir()
	bin := filepath.Join(dir, "private blender")
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then printf 'Blender 4.2.1 LTS\n'; exit 9; fi
[ "$#" = 6 ] || exit 31
[ "$1" = '-b' ] && [ "$2" = '--python' ] && [ "$4" = '--' ] && [ "$5" = '--out' ] || exit 32
[ -s "$3" ] && [ "$PWD" = "$6" ] || exit 33
printf '\211PNG\r\n\032\n' > "$6/render.png"
printf 'glTF\002\000\000\000\014\000\000\000' > "$6/scene.glb"
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	executor, e := NewBlenderOSExecutor(BlenderOSOptions{Environment: []string{"HOME=" + dir, "PATH=", "TMPDIR=" + dir}, TempDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	s.options.Executor = executor
	s.options.Paths = BlenderPaths{Override: &bin}
	status := s.Status(context.Background())
	if !status.Installed || status.Version == nil || *status.Version != "4.2.1" {
		t.Fatal("source version ignores nonzero status", status)
	}
	id, e := s.Render(context.Background(), identity.User{ID: "owner", IsRoot: true}, story.ID, att.ID)
	if e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		job, e := s.Job(context.Background(), identity.User{ID: "owner", IsRoot: true}, id)
		if e != nil {
			t.Fatal(e)
		}
		if job.FinishedAt != nil {
			if job.Status != "done" || len(job.Outputs) != 2 {
				t.Fatal(job)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("protocol did not join")
		}
		time.Sleep(time.Millisecond)
	}
	if e = s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
}

func TestBlenderRootPrivateOSCancellationJoins(t *testing.T) {
	if os.Getenv("OTTO_TEST_PRODUCT_BLENDER_OS") != "1" {
		t.Skip("root-only private process control")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "private-hold")
	ready := filepath.Join(dir, "ready")
	if e := os.WriteFile(bin, []byte("#!/bin/sh\nprintf ready > \"$TMPDIR/ready\"\nexec /bin/sleep 30\n"), 0700); e != nil {
		t.Fatal(e)
	}
	executor, e := NewBlenderOSExecutor(BlenderOSOptions{Environment: []string{"PATH=", "HOME=" + dir, "TMPDIR=" + dir}, TempDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, e := executor.Run(ctx, BlenderCommand{Program: bin, Dir: dir, Timeout: 5 * time.Second})
		done <- e
	}()
	deadline := time.Now().Add(time.Second)
	for {
		if _, e := os.Stat(ready); e == nil {
			break
		}
		select {
		case e := <-done:
			t.Fatal("process exited before readiness", e)
		default:
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("private child never ready")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("owned child not joined")
	}
}
