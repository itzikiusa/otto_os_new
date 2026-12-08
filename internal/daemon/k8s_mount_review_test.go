package daemon

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/events"
)

func TestKubernetesServerConstructorRetainsIndependentAdapters(t *testing.T) {
	cfg := testConfig(t)
	opts := privateFixtureBootOptions(t)
	opts.Kubernetes.Locator.SystemBins = []string{"private-bin"}
	expectedEnv := opts.Kubernetes.Environment[0]
	expectedPath, expectedHome := *opts.Kubernetes.Locator.Path, *opts.Kubernetes.Locator.Home
	server, e := NewWithOptions(cfg, opts)
	if e != nil {
		t.Fatal(e)
	}
	opts.Kubernetes.Environment[0] = "mutated"
	*opts.Kubernetes.Locator.Path = "mutated"
	*opts.Kubernetes.Locator.Home = "mutated"
	opts.Kubernetes.Locator.SystemBins[0] = "mutated"
	opts.Kubernetes.Executor = nil
	retained := server.options.Kubernetes
	if retained.Environment[0] != expectedEnv || *retained.Locator.Path != expectedPath || *retained.Locator.Home != expectedHome || retained.Locator.SystemBins[0] != "private-bin" || retained.Executor == nil {
		t.Fatal("Server retained caller's mutable adapters")
	}
	if _, e = os.Stat(cfg.DBPath()); !os.IsNotExist(e) {
		t.Fatal("constructor opened state", e)
	}
	var typedNil *refusedK8sExecutor
	opts.Kubernetes.Executor = typedNil
	if server, e = NewWithOptions(cfg, opts); e == nil || server != nil || !strings.Contains(e.Error(), "typed nil") {
		t.Fatal("typed nil retained", e)
	}
}

func TestIntegratedKubernetesCloseJoinsBeforeUsageBusAndStore(t *testing.T) {
	f := integrated(t, nil)
	// Production consumers intentionally stop on application cancellation. Retain
	// an independent receiver so successful Publish measures sender liveness,
	// rather than depending on a canceled consumer still being scheduled.
	probe := f.app.eventBus.Subscribe()
	defer probe.Close()
	_, token := seedAccount(t, f, "mounted-k8s-close-root", true)
	if f.app.kubernetes.engine != f.app.usage.engine {
		t.Fatal("mounted Kubernetes does not borrow exact Usage engine")
	}
	// Finish the private initial locator attempt before observing close order.
	readyCtx, readyCancel := context.WithTimeout(context.Background(), time.Second)
	_ = f.app.usage.engine.WaitReady(readyCtx)
	readyCancel()
	flag := &atomic.Bool{}
	body := &usageJoinCloseBody{usageStalledBody: newUsageStalledBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: flag}
	var once sync.Once
	release := func() { once.Do(func() { close(body.mayReturn) }) }
	defer release()
	defer body.usageStalledBody.Close()
	req := usageBodyRequest(body, token)
	req.URL.Path = "/api/v1/k8s/clusters"
	req.Method = "POST"
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:1234"
	writer := &usageDeadlineWriter{ResponseRecorder: httptest.NewRecorder(), deadline: flag, wrote: make(chan struct{})}
	handled := make(chan struct{})
	go func() { defer close(handled); f.app.handler.ServeHTTP(writer, req) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("mounted extractor not entered")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-body.started:
	case <-time.After(3 * time.Second):
		t.Fatal("mounted interruption callback not started")
	}
	if !flag.Load() || body.closedBeforeDeadline.Load() {
		t.Error("root wrappers lost transport deadline before Body.Close")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Error("borrowed Store closed before Kubernetes joined", e)
	}
	if _, e := f.app.eventBus.Publish(events.K8sClusterUpdated{ClusterID: "private-lifetime-check"}); e != nil {
		t.Error("bus closed before Kubernetes joined", e)
	}
	receiveCtx, receiveCancel := context.WithTimeout(context.Background(), time.Second)
	defer receiveCancel()
	for {
		event, e := probe.Recv(receiveCtx)
		if e != nil {
			t.Fatal("independent bus probe did not receive before Kubernetes joined", e)
		}
		if changed, ok := event.(events.K8sClusterUpdated); ok && changed.ClusterID == "private-lifetime-check" {
			break
		}
	}

	cfg := f.app.usage.engine.Config()
	cfg.RetentionDays = 732
	_ = f.app.usage.engine.Reinit(context.Background(), cfg)
	if f.app.usage.engine.Config().RetentionDays != 732 {
		t.Error("Usage closed before Kubernetes joined")
	}
	select {
	case <-closed:
		t.Fatal("application Close returned before callback joined")
	case <-time.After(20 * time.Millisecond):
	}
	release()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("application failed to finish after callback joined")
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("application did not join accepted handler")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("application closed borrowed Store", e)
	}
	// With the receiver still retained, the actual owner must close its sender
	// after the held callback is joined. NoSubscribers cannot satisfy this proof.
	if _, e := f.app.eventBus.Publish(events.K8sClusterUpdated{ClusterID: "after-application-close"}); !errors.Is(e, events.ErrClosed) {
		t.Fatal("owned bus not closed after application joined", e)
	}
}
