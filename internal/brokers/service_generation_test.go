package brokers

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
	"otto/internal/brokersrepo"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func brokerServiceFixture(t *testing.T) (*Service, string) {
	svc, user, _ := brokerServiceFixtureStore(t)
	return svc, user
}
func brokerServiceFixtureStore(t *testing.T) (*Service, string, *state.Store) {
	t.Helper()
	store, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "brokers.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	user, err := identity.New(store).Create(context.Background(), "fixture", "unused", "Fixture", true)
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := workspaces.New(store).Create(context.Background(), "fixture", t.TempDir(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Writer.ExecContext(context.Background(), "INSERT INTO connection_sections(id,workspace_id,parent_id,name,position,created_by,created_at) VALUES('fixture-section',?,NULL,'Fixture',0,?,'2026-10-24T00:00:00+00:00')", workspace.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(brokersrepo.NewClusters(store), secrets.NewFileStore(t.TempDir()), ServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	return svc, user.ID, store
}
func serviceCluster(t *testing.T, svc *Service, user, bootstrap string) BrokerCluster {
	t.Helper()
	row, err := svc.CreateCluster(context.Background(), nil, user, UpsertClusterReq{Name: "fixture", BootstrapServers: bootstrap, SecurityProtocol: Plaintext})
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func TestSourceServiceProfileMutationWaitsForOpenAndEvictsPublishedGeneration(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	cluster := serviceCluster(t, svc, user, "127.0.0.1:1")
	lease, err := svc.clientFor(context.Background(), cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	gate := svc.openLock(cluster.ID)
	if err = gate.lock(context.Background()); err != nil {
		t.Fatal(err)
	}
	updated := make(chan error, 1)
	go func() {
		_, err := svc.UpdateCluster(context.Background(), cluster.ID, UpsertClusterReq{Name: "changed", BootstrapServers: "127.0.0.1:2"})
		updated <- err
	}()
	select {
	case err := <-updated:
		t.Fatal("update escaped publication gate", err)
	case <-time.After(250 * time.Millisecond):
	}
	row, err := svc.GetRow(context.Background(), cluster.ID)
	if err != nil || row.BootstrapServers != "127.0.0.1:1" {
		t.Fatal(row, err)
	}
	gate.unlock()
	if err = <-updated; err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	_, cached := svc.pool[cluster.ID]
	svc.mu.Unlock()
	if cached {
		t.Fatal("updated generation still pooled")
	}
	row, err = svc.GetRow(context.Background(), cluster.ID)
	if err != nil || row.BootstrapServers != "127.0.0.1:2" {
		t.Fatal(row, err)
	}
	select {
	case <-lease.generation.done:
		t.Fatal("active operation lost transport on eviction")
	default:
	}
	lease.Release()
	select {
	case <-lease.generation.done:
	case <-time.After(time.Second):
		t.Fatal("last reference did not close evicted transport")
	}
	if err = gate.lock(context.Background()); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() { deleted <- svc.DeleteCluster(context.Background(), cluster.ID) }()
	select {
	case err := <-deleted:
		t.Fatal("delete escaped publication gate", err)
	case <-time.After(250 * time.Millisecond):
	}
	if _, err = svc.GetRow(context.Background(), cluster.ID); err != nil {
		t.Fatal("delete changed the row before acquiring the opener gate", err)
	}
	gate.unlock()
	if err = <-deleted; err != nil {
		t.Fatal(err)
	}
	if _, err = svc.GetRow(context.Background(), cluster.ID); err == nil {
		t.Fatal("deleted row survived")
	}
}

func TestSourceServiceOpenLockIsSharedPerCluster(t *testing.T) {
	svc, _ := brokerServiceFixture(t)
	a, b, other := svc.openLock("c1"), svc.openLock("c1"), svc.openLock("c2")
	if a != b {
		t.Fatal("same cluster has different locks")
	}
	if a == other {
		t.Fatal("different clusters share a lock")
	}
	if err := a.lock(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer a.unlock()
	if b.tryLock() {
		b.unlock()
		t.Fatal("second opener did not wait")
	}
	if !other.tryLock() {
		t.Fatal("other cluster was blocked")
	}
	other.unlock()
}

func TestServiceConcurrentOpenTTLIdleAndActiveGenerationOwnership(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	peer := newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) { return nil, fmt.Errorf("unused peer API %d", req.Key()) })
	cluster := serviceCluster(t, svc, user, peer.Address())
	const callers = 12
	var wg sync.WaitGroup
	leases := make(chan *ConnectionLease, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease, err := svc.clientFor(context.Background(), cluster.ID)
			if err != nil {
				t.Error(err)
				return
			}
			leases <- lease
		}()
	}
	wg.Wait()
	close(leases)
	var held *ConnectionLease
	for lease := range leases {
		if held == nil {
			held = lease
		} else {
			if held.generation != lease.generation {
				t.Error("concurrent miss created duplicate generation")
			}
			lease.Release()
		}
	}
	if held == nil {
		t.Fatal("no generation")
	}
	svc.mu.Lock()
	entry := svc.pool[cluster.ID]
	entry.created = time.Now().Add(-30 * time.Minute)
	svc.pool[cluster.ID] = entry
	svc.mu.Unlock()
	next, err := svc.clientFor(context.Background(), cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	if next.generation == held.generation {
		t.Fatal("source30m TTL not applied")
	}
	select {
	case <-held.generation.done:
		t.Fatal("TTL closed active old generation")
	default:
	}
	held.Release()
	select {
	case <-held.generation.done:
	case <-time.After(time.Second):
		t.Fatal("expired generation not joined")
	}
	svc.mu.Lock()
	entry = svc.pool[cluster.ID]
	entry.lastUsed = time.Now().Add(-time.Minute)
	svc.pool[cluster.ID] = entry
	svc.mu.Unlock()
	if count := svc.ReapIdle(30 * time.Second); count != 1 {
		t.Fatal(count)
	}
	select {
	case <-next.generation.done:
		t.Fatal("idle eviction closed held generation")
	default:
	}
	next.Release()
	select {
	case <-next.generation.done:
	case <-time.After(time.Second):
		t.Fatal("reaped last generation not joined")
	}
}

func TestServiceSecretReferencesNormalizationAndPatchGuards(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	var req UpsertClusterReq
	if err := json.Unmarshal([]byte(`{"name":" fixture ","bootstrap_servers":"127.0.0.1:1","security_protocol":"sasl_ssl","sasl_username":"  principal  ","sasl_password":" private fixture ","schema_registry_password":"sr-fixture","environment":"prod","read_only":true,"ssh":{"host":"jump.fixture"},"section_id":"fixture-section"}`), &req); err != nil {
		t.Fatal(err)
	}
	cluster, err := svc.CreateCluster(context.Background(), nil, user, req)
	if err != nil {
		t.Fatal(err)
	}
	row, err := svc.GetRow(context.Background(), cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.SecretRef == nil || *row.SecretRef != "broker-"+cluster.ID || row.SRSecretRef == nil || *row.SRSecretRef != "broker-sr-"+cluster.ID || row.SASLUsername == nil || *row.SASLUsername != "principal" || row.Name != " fixture " {
		t.Fatal("profile/ref normalization changed")
	}
	password, ok, err := svc.secrets.Get(*row.SecretRef)
	if err != nil || !ok || password != " private fixture " {
		t.Fatal("secret was trimmed or not stored")
	}
	if !cluster.HasSASLPassword || !cluster.HasSRPassword || !cluster.ReadOnly || cluster.Environment != "prod" || cluster.SSH == nil {
		t.Fatal("profile projection changed")
	}
	req = UpsertClusterReq{Name: "updated", BootstrapServers: "127.0.0.1:2", SecurityProtocol: Plaintext}
	cluster, err = svc.UpdateCluster(context.Background(), cluster.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if !cluster.ReadOnly || cluster.Environment != "prod" || cluster.SSH == nil || cluster.SectionID == nil || !cluster.HasSASLPassword {
		t.Fatal("absent patch lost retained values")
	}
	clear := ""
	req.SASLPassword = &clear
	var noSSH *TunnelConfig
	req.SSH = &noSSH
	cluster, err = svc.UpdateCluster(context.Background(), cluster.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if cluster.HasSASLPassword || cluster.SSH != nil {
		t.Fatal("explicit clear ignored")
	}
	if _, ok, err = svc.secrets.Get("broker-" + cluster.ID); err != nil || ok {
		t.Fatal("cleared secret survived", err)
	}
	if err = svc.DeleteCluster(context.Background(), cluster.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err = svc.secrets.Get("broker-sr-" + cluster.ID); err != nil || ok {
		t.Fatal("deleted registry secret survived", err)
	}
}

func TestServiceRejectsTypedNilSecretDependency(t *testing.T) {
	_, _, store := brokerServiceFixtureStore(t)
	var missing *secrets.FileStore
	service, err := NewService(brokersrepo.NewClusters(store), missing, ServiceOptions{})
	if service != nil {
		defer service.Close()
	}
	if err == nil {
		t.Fatal("typed-nil borrowed secret store accepted as actual credential dependency")
	}
}
