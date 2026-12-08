package product

import (
	"context"
	"errors"
	"os"
	"otto/internal/identity"
	"syscall"
	"testing"
	"time"
)

func TestIndependentBlenderRetainsDirectoryOnlyWhenProcessCleanupUnproved(t *testing.T) {
	for _, mode := range []string{"unproved", "joined-failure", "joined-success"} {
		t.Run(mode, func(t *testing.T) {
			dirs := make(chan string, 1)
			m := &blenderMock{run: func(_ context.Context, c BlenderCommand) (BlenderOutput, error) {
				dirs <- c.Dir
				if mode == "unproved" {
					return BlenderOutput{}, blenderOwnershipError{syscall.ECHILD}
				}
				if mode == "joined-failure" {
					return BlenderOutput{ExitCode: 2, Status: "exit status: 2"}, nil
				}
				if e := os.WriteFile(blenderPathJoin(c.Dir, "render.png"), []byte{137, 80, 78, 71, 13, 10, 26, 10}, 0600); e != nil {
					return BlenderOutput{}, e
				}
				return BlenderOutput{ExitCode: 0}, nil
			}}
			s, story, att, _ := blenderFixture(t, m)
			id, e := s.Render(context.Background(), identity.User{ID: "owner", IsRoot: true}, story.ID, att.ID)
			if e != nil {
				t.Fatal(e)
			}
			var dir string
			select {
			case dir = <-dirs:
			case <-time.After(time.Second):
				t.Fatal("fake executor not entered")
			}
			deadline := time.After(time.Second)
			for {
				job, ok := s.registry.get(id)
				if ok && job.FinishedAt != nil {
					if mode == "joined-success" && job.Status != "done" {
						t.Fatal(job)
					}
					break
				}
				select {
				case <-deadline:
					t.Fatal("owned mock result did not finish")
				case <-time.After(time.Millisecond):
				}
			}
			e = s.Close(context.Background())
			if mode == "unproved" {
				if !errors.Is(e, syscall.ECHILD) {
					t.Fatal("Close hid unproved cleanup", e)
				}
				if _, e = os.Stat(blenderPathJoin(dir, "scene.py")); e != nil {
					t.Fatalf("unproved original child/group may still own this directory; generated scene must be retained: %v", e)
				}
			} else {
				if e != nil {
					t.Fatal(e)
				}
				if _, e = os.Stat(dir); !os.IsNotExist(e) {
					t.Fatal("joined ordinary completion failed source cleanup", e)
				}
			}
		})
	}
}
