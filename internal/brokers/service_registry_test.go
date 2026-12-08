package brokers

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/brokers/proxy"
	"otto/internal/sshplan"
	"otto/internal/sshruntime"
)

type serviceSSHFixture struct {
	once sync.Once
	done chan struct{}
	stop func()
}

func (p *serviceSSHFixture) Wait() error { <-p.done; return nil }
func (p *serviceSSHFixture) Kill() error { p.once.Do(func() { p.stop(); close(p.done) }); return nil }

func serviceProxyOptions(t *testing.T, socks string, stop func()) (proxy.Options, *serviceSSHFixture) {
	t.Helper()
	u, err := url.Parse(socks)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	child := &serviceSSHFixture{done: make(chan struct{}), stop: stop}
	t.Cleanup(func() { child.Kill() })
	options := proxy.Options{SSH: sshruntime.Options{
		Reserve: func() (uint16, error) { return uint16(port), nil },
		Starter: sshruntime.StarterFunc(func(_ context.Context, spec sshplan.CommandSpec, w io.Writer) (sshruntime.Process, error) {
			if spec.Program != "ssh" || !strings.Contains(strings.Join(spec.Args, " "), "-D 127.0.0.1:"+u.Port()) {
				return nil, fmt.Errorf("source SOCKS command differs")
			}
			fmt.Fprintf(w, "debug1: Local forwarding listening on 127.0.0.1 port %s.\n", u.Port())
			return child, nil
		}),
		Dial: func(context.Context, uint16) error { return nil }, ReadyTimeout: time.Second, PollInterval: time.Millisecond,
	}}
	return options, child
}

func TestServiceRegistryUsesActualSOCKSAndKeepsEvictedActiveBundle(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "registry-user" || password != "registry-fixture" {
			t.Error("resolved registry secret differs")
		}
		switch r.URL.Path {
		case "/subjects":
			fmt.Fprint(w, `[]`)
		case "/subjects/history/versions":
			fmt.Fprint(w, `[2,1,2]`)
		case "/subjects/history/versions/latest":
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			fmt.Fprint(w, `{"subject":"history","version":2,"id":1,"schema":"\"string\""}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(server.Close)
	u, _ := url.Parse(server.URL)
	socks, _, _, stop := registrySOCKSFixtureOwned(t, map[string]string{"registry.private.fixture:8081": u.Host}, false)
	options, child := serviceProxyOptions(t, socks, stop)
	svc.options.Proxy = options
	registryURL, registryUser, registryPassword := "http://registry.private.fixture:8081", "registry-user", "registry-fixture"
	ssh := &TunnelConfig{Host: "jump.fixture", Port: 22}
	cluster, err := svc.CreateCluster(context.Background(), nil, user, UpsertClusterReq{Name: "fixture", BootstrapServers: "broker.private.fixture:9094", SecurityProtocol: SSL, SSH: &ssh, SchemaRegistryURL: &registryURL, SchemaRegistryUsername: &registryUser, SchemaRegistryPassword: &registryPassword})
	if err != nil {
		t.Fatal(err)
	}
	if subjects, err := svc.SchemaSubjects(context.Background(), cluster.ID); err != nil || len(subjects) != 0 {
		t.Fatal(subjects, err)
	}
	lease, err := svc.clientFor(context.Background(), cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	generation := lease.generation
	lease.Release()
	if generation.client.spec.SecurityProtocol != Plaintext || generation.client.spec.TLSSkipVerify || generation.tunnel == nil || generation.registry == nil {
		t.Fatal("TLS was not moved to source proxy hop")
	}
	if versions, err := svc.SchemaSubjectVersions(context.Background(), cluster.ID, "history"); err != nil || len(versions) != 2 || versions[0].Version != 1 || versions[1].Version != 2 {
		t.Fatal(versions, err)
	}
	type detailResult struct {
		detail SchemaVersionDetail
		err    error
	}
	result := make(chan detailResult, 1)
	go func() {
		detail, err := svc.SchemaSubjectVersionDetail(context.Background(), cluster.ID, "history", "latest")
		result <- detailResult{detail, err}
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("detail did not enter private registry")
	}
	if _, err = svc.UpdateCluster(context.Background(), cluster.ID, UpsertClusterReq{Name: "changed", BootstrapServers: "broker.private.fixture:9094", SecurityProtocol: SSL}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-child.done:
		t.Fatal("edit killed active registry's SSH bundle")
	default:
	}
	releaseOnce.Do(func() { close(release) })
	select {
	case got := <-result:
		if got.err != nil || got.detail.Version != 2 {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("evicted active registry lost response")
	}
	select {
	case <-generation.done:
	case <-time.After(time.Second):
		t.Fatal("last registry reference did not join bundle")
	}
	select {
	case <-child.done:
	case <-time.After(time.Second):
		t.Fatal("evicted tunnel outlived its last owner")
	}
}

func TestServiceMissingRegistryIsSourceInvalid(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	cluster := serviceCluster(t, svc, user, "127.0.0.1:1")
	if _, err := svc.SchemaSubjects(context.Background(), cluster.ID); err == nil || err.Error() != "invalid: no schema registry configured for this cluster" {
		t.Fatal(err)
	}
	if _, err := svc.SchemaSubjectVersions(context.Background(), cluster.ID, "history"); err == nil {
		t.Fatal("missing history registry")
	}
	if _, err := svc.SchemaSubjectVersionDetail(context.Background(), cluster.ID, "history", "latest"); err == nil {
		t.Fatal("missing detail registry")
	}
	if _, err := svc.SchemaCheckCompatibility(context.Background(), cluster.ID, "history", CompatCheckReq{Schema: `"string"`}); err == nil {
		t.Fatal("missing compatibility registry")
	}
}
