package product

import (
	"context"
	"os"
	"otto/internal/identity"
	"path/filepath"
	"syscall"
	"testing"
)

func TestBlenderJoinedCleanupPreservesReplacedWorkdirAndReleasesNativeClaims(t *testing.T) {
	executor := &retryBlenderExecutor{}
	executor.run = func(context.Context, BlenderCommand) (BlenderOutput, error) {
		return BlenderOutput{}, blenderOwnershipError{syscall.ECHILD}
	}
	service, story, attachment, _ := blenderFixture(t, &executor.blenderMock)
	service.options.Executor = executor
	job, err := service.Render(context.Background(), identity.User{ID: "owner", IsRoot: true}, story.ID, attachment.ID)
	if err != nil {
		t.Fatal(err)
	}
	service.wg.Wait()
	directory := blenderPathJoin(service.options.DataDir, "product/blender_jobs/"+job)
	preserved := directory + ".preserved"
	if err = os.Rename(directory, preserved); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(directory, "replacement-owned-by-someone-else")
	if err = os.WriteFile(replacement, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = service.Close(context.Background()); err == nil || !service.ShutdownComplete() {
		t.Fatal("native join and artifact cleanup diagnostics were conflated", err)
	}
	if _, err = os.Stat(filepath.Join(preserved, "scene.py")); err != nil {
		t.Fatal("original failed render artifacts lost", err)
	}
	if body, e := os.ReadFile(replacement); e != nil || string(body) != "preserve" {
		t.Fatal("replaced directory was deleted", string(body), e)
	}
	service.registry.mu.Lock()
	released := service.registry.permits == 0 && !service.registry.admitted[attachment.ID]
	service.registry.mu.Unlock()
	if !released {
		t.Fatal("proved native join left source permit/claim permanently held")
	}
	if err = service.Close(context.Background()); err != nil {
		t.Fatal("terminal cleanup error repeated", err)
	}
}
