package product

import (
	"context"
	"errors"
	"otto/internal/identity"
	"syscall"
	"testing"
	"time"
)

func TestBlenderUnprovedRenderRetainsClaimAndPermit(t *testing.T) {
	for _, mode := range []string{"unproved-child", "unproved-group", "joined-failure"} {
		t.Run(mode, func(t *testing.T) {
			ownership := error(nil)
			if mode == "unproved-child" {
				ownership = syscall.ECHILD
			}
			if mode == "unproved-group" {
				ownership = syscall.EPERM
			}
			mock := &blenderMock{run: func(context.Context, BlenderCommand) (BlenderOutput, error) {
				if ownership != nil {
					return BlenderOutput{}, blenderOwnershipError{ownership}
				}
				return BlenderOutput{ExitCode: 2, Status: "exit status: 2"}, nil
			}}
			service, story, attachment, _ := blenderFixture(t, mock)
			user := identity.User{ID: "owner", IsRoot: true}
			id, err := service.Render(context.Background(), user, story.ID, attachment.ID)
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(time.Second)
			for {
				job, ok := service.registry.get(id)
				if ok && job.FinishedAt != nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("private render worker did not finish")
				}
				time.Sleep(time.Millisecond)
			}
			service.wg.Wait()
			service.registry.mu.Lock()
			permits, claimed := service.registry.permits, service.registry.admitted[attachment.ID]
			service.registry.mu.Unlock()
			if ownership != nil {
				if permits != 1 || !claimed {
					t.Errorf("unproved process resources released: permits=%d claimed=%v", permits, claimed)
				}
				if _, err := service.Render(context.Background(), user, story.ID, attachment.ID); err == nil {
					t.Error("second render admitted for attachment still owned by unproved process")
				}
				service.wg.Wait()
				extra, err := service.registry.permit()
				if err != nil {
					t.Fatal("remaining single source render slot unavailable", err)
				}
				overflow, err := service.registry.permit()
				if err == nil {
					overflow()
					t.Error("unproved process no longer counted against two-render budget")
				}
				extra()
				if err := service.Close(context.Background()); !errors.Is(err, ownership) {
					t.Fatal("Close claimed clean process ownership", err)
				}
				service.registry.mu.Lock()
				stillHeld := service.registry.permits == 1 && service.registry.admitted[attachment.ID]
				service.registry.mu.Unlock()
				if !stillHeld {
					t.Error("Close erased unproved claim/permit evidence")
				}
			} else {
				if permits != 0 || claimed {
					t.Fatal("joined ordinary failure retained resources", permits, claimed)
				}
				if _, err := service.Render(context.Background(), user, story.ID, attachment.ID); err != nil {
					t.Fatal("joined ordinary failure prevented source retry", err)
				}
				service.wg.Wait()
				if err := service.Close(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
