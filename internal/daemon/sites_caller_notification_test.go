package daemon

import (
	"net/http"
	"sync"
	"testing"
	"time"
)

// Deliberately pause only the CALLER notification after dispatch/ServeHTTP has
// fully returned. Correct runtime Close must join owned HTTP work, without
// claiming an ordering edge to unrelated instructions in that caller.
func TestSitesCloseOwnsHandlerNotCallerNotification(t *testing.T) {
	f := newSitesHostFixture(t)
	ownedReturned := make(chan struct{})
	ownedHandler := f.runtime.handler
	f.runtime.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { defer close(ownedReturned); ownedHandler.ServeHTTP(w, r) })
	writer := &reviewProofBlockedWriter{header: make(http.Header), entered: make(chan struct{}), release: make(chan struct{})}
	request := f.base.request("GET", "/api/v1/design/artifacts/"+f.artifact.Artifact.ID+"/publishes", "")
	callerReturned := make(chan struct{})
	allowNotification := make(chan struct{})
	handled := make(chan struct{})
	closed := make(chan struct{})
	var releaseOnce sync.Once
	releaseNotification := func() { releaseOnce.Do(func() { close(allowNotification) }) }
	closeLaunched := false
	t.Cleanup(func() {
		_ = writer.SetWriteDeadline(time.Now())
		releaseNotification()
		select {
		case <-handled:
		case <-time.After(time.Second):
			t.Error("diagnostic caller cleanup did not join")
		}
		if closeLaunched {
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Error("diagnostic Close cleanup did not join")
			}
		}
	})
	go func() {
		f.handler.ServeHTTP(writer, request)
		close(callerReturned)
		<-allowNotification
		close(handled)
	}()
	budget := time.NewTimer(time.Second)
	defer budget.Stop()
	select {
	case <-writer.entered:
	case <-budget.C:
		t.Fatal("actual Site response writer was not reached")
	}
	closeLaunched = true
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case <-closed:
	case <-budget.C:
		t.Fatal("Close did not interrupt and join original writer")
	}
	select {
	case <-ownedReturned:
	default:
		t.Fatal("actual owned handler survived Close")
	}
	select {
	case <-callerReturned:
	case <-budget.C:
		t.Fatal("dispatch caller did not actually return")
	}
	select {
	case <-handled:
		t.Fatal("external caller notification escaped its explicit gate")
	default:
	}
	releaseNotification()
	select {
	case <-handled:
	case <-budget.C:
		t.Fatal("external caller notification did not join within original budget")
	}
}
