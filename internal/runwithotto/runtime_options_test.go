package runwithotto

import (
	"context"
	"testing"
)

func TestRuntimeRefusesMissingActualFeatureDependencies(t *testing.T) {
	if _, e := NewRuntime(context.Background(), RuntimeOptions{}); e == nil {
		t.Fatal("runtime accepted absent concrete services")
	}
	s, _, _, _ := runFixture(t)
	if _, e := NewRuntime(context.Background(), RuntimeOptions{Service: s}); e == nil {
		t.Fatal("proof/Git slice falsely accepted as full run runtime")
	}
}
