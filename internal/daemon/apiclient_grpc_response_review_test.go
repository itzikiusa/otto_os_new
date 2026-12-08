//go:build !otto_apiclient_disabled

package daemon

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"
)

// Keep the actual cancellation deadline callback admitted after it has released
// the real response Write. Close must join this owned callback; the caller's
// separate post-ServeHTTP continuation is deliberately outside that boundary.
type grpcResponseDeadlineJoinWriter struct {
	*reviewProofBlockedWriter
	deadlineEntered, deadlineRelease, deadlineDone chan struct{}
	deadlineEnter, deadlineAllow                   sync.Once
}

func (w *grpcResponseDeadlineJoinWriter) SetWriteDeadline(deadline time.Time) error {
	err := w.reviewProofBlockedWriter.SetWriteDeadline(deadline)
	w.deadlineEnter.Do(func() {
		close(w.deadlineEntered)
		<-w.deadlineRelease
		close(w.deadlineDone)
	})
	return err
}
func (w *grpcResponseDeadlineJoinWriter) releaseDeadline() {
	w.deadlineAllow.Do(func() { close(w.deadlineRelease) })
}

// This uses the actual composed engine's protobuf Describe response. The
// private deadline-aware writer is the same transport ownership probe used by
// Proof review; no engine/provider callback or external endpoint is substituted.
func TestReviewAPIClientGRPCHostCloseInterruptsAdmittedResponseWrite(t *testing.T) {
	f, _, r := newGRPCRuntimeFixture(t)
	raw, err := json.Marshal(map[string]string{"proto": hostGRPCProto})
	if err != nil {
		t.Fatal(err)
	}
	w := &grpcResponseDeadlineJoinWriter{
		reviewProofBlockedWriter: &reviewProofBlockedWriter{header: make(http.Header), entered: make(chan struct{}), release: make(chan struct{})},
		deadlineEntered:          make(chan struct{}), deadlineRelease: make(chan struct{}), deadlineDone: make(chan struct{}),
	}
	handled := make(chan struct{})
	callerReturned, releaseCaller := make(chan struct{}), make(chan struct{})
	var closeWorkerDone chan struct{}
	var callerRelease sync.Once
	go func() {
		defer close(handled)
		r.ServeHTTP(w, f.request("POST", f.path("grpc/describe"), string(raw)))
		close(callerReturned)
		<-releaseCaller
	}()
	defer func() {
		w.releaseDeadline()
		callerRelease.Do(func() { close(releaseCaller) })
		_ = w.reviewProofBlockedWriter.SetWriteDeadline(time.Now())
		<-handled
		if closeWorkerDone != nil {
			<-closeWorkerDone
		}
	}()
	select {
	case <-w.entered:
	case <-time.After(time.Second):
		t.Fatal("actual protobuf Describe did not reach response")
	}
	closed := make(chan error, 1)
	closeWorkerDone = make(chan struct{})
	go func() { defer close(closeWorkerDone); closed <- r.Close() }()
	select {
	case <-w.deadlineEntered:
	case <-time.After(time.Second):
		t.Fatal("gRPC.Close did not interrupt actual admitted response")
	}
	select {
	case err := <-closed:
		t.Fatalf("Close escaped the actual response cancellation callback: %v", err)
	default:
	}
	w.releaseDeadline()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(250 * time.Millisecond):
		_ = w.SetWriteDeadline(time.Now())
		<-closed
		t.Fatal("gRPC.Close did not interrupt and join admitted Describe response write")
	}
	select {
	case <-w.deadlineDone:
	default:
		t.Fatal("Close returned before its admitted deadline callback joined")
	}
	select {
	case <-callerReturned:
	case <-time.After(time.Second):
		t.Fatal("Describe ServeHTTP did not return after owned work joined")
	}
	select {
	case <-handled:
		t.Fatal("external caller continuation escaped its explicit test gate")
	default:
	}
	callerRelease.Do(func() { close(releaseCaller) })
	// Join the caller explicitly: requests.Done runs inside ServeHTTP, before
	// its caller's defer can close handled. Scheduling that defer is not work
	// owned by the runtime. Retain the original final assertion after this join.
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("Describe caller did not join after Close")
	}
	select {
	case <-handled:
	default:
		t.Fatal("Close returned before actual Describe handler finished")
	}
}
