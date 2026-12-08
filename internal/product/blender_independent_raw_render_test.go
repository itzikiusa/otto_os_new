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

func TestIndependentBlenderRenderPreservesCapturedDataDirKernelComponents(t *testing.T) {
	commands := make(chan BlenderCommand, 1)
	m := &blenderMock{run: func(_ context.Context, c BlenderCommand) (BlenderOutput, error) {
		commands <- c
		return BlenderOutput{}, errors.New("private fake completion: no native executable")
	}}
	s, story, att, real := blenderFixture(t, m)
	if e := os.Mkdir(filepath.Join(real, "deep"), 0700); e != nil {
		t.Fatal(e)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if e := os.Symlink(filepath.Join(real, "deep"), alias); e != nil {
		t.Fatal(e)
	}
	raw := alias + "/.."
	s.options.DataDir = raw
	id, e := s.Render(context.Background(), identity.User{ID: "owner", IsRoot: true}, story.ID, att.ID)
	if e != nil {
		t.Fatal(e)
	}
	var c BlenderCommand
	select {
	case c = <-commands:
	case <-time.After(time.Second):
		t.Fatal("mock executor not called")
	}
	if e = s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	want := raw + "/product/blender_jobs/" + id
	if c.Dir != want {
		t.Fatalf("source DataDir PathBuf.join must retain raw symlink/dotdot: gotDir=%q want=%q", c.Dir, want)
	}
	found := false
	for _, arg := range c.Args {
		if arg == want+"/scene.py" {
			found = true
		}
	}
	if !found {
		t.Fatalf("generated script argument cleaned source-selected path: args=%q want=%q", c.Args, want+"/scene.py")
	}
}
