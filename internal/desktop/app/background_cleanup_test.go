package app

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestBackgroundOwnerJoinsBeforeActualRoleViewRelease(t *testing.T) {
	var order []string
	if err := cleanupRoles(context.Background(), roleCleanupHooks{
		closeBackground: func(context.Context) error { order = append(order, "background-joined"); return nil },
		closeWindows:    func(context.Context) error { order = append(order, "windows-released"); return nil },
		closeBridge:     func(context.Context) error { order = append(order, "bridge-released"); return nil },
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(order, []string{"background-joined", "windows-released", "bridge-released"}) {
		t.Fatalf("unsafe actual cleanup order: %v", order)
	}
	failure := errors.New("native observer delivery still pending")
	order = nil
	err := cleanupRoles(context.Background(), roleCleanupHooks{
		closeBackground: func(context.Context) error { order = append(order, "background-pending"); return failure },
		closeWindows:    func(context.Context) error { order = append(order, "windows-released"); return nil },
		closeBridge:     func(context.Context) error { order = append(order, "bridge-released"); return nil },
	})
	if !errors.Is(err, failure) || !reflect.DeepEqual(order, []string{"background-pending"}) {
		t.Fatalf("pending join released native owner: %v %v", order, err)
	}
}
