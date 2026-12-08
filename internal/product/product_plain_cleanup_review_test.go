package product

import (
	"context"
	"errors"
	"syscall"
	"testing"
)

func TestReviewProductNativeProofSurvivesOrdinaryCleanupDiagnostic(t *testing.T) {
	executor := &retryBlenderExecutor{}
	s, _, _, _ := blenderFixture(t, &executor.blenderMock)
	s.options.Executor = executor
	s.mu.Lock()
	s.retainedCleanup["review-retained-directory"] = func() error { return syscall.EIO }
	s.mu.Unlock()
	err := s.Close(context.Background())
	if !errors.Is(err, syscall.EIO) {
		t.Fatalf("lost cleanup diagnostic: %v", err)
	}
	receipt, ok := any(s).(interface{ ShutdownComplete() bool })
	if !ok || !receipt.ShutdownComplete() {
		t.Error("ordinary cleanup failure after native join retained borrower ownership")
	}
	if err = s.Close(context.Background()); err != nil {
		t.Error("proved Close reran terminal ordinary cleanup", err)
	}
	executor.mu.Lock()
	calls := executor.closes
	executor.mu.Unlock()
	if calls != 1 {
		t.Error("native owner reclosed after positive proof", calls)
	}
}
