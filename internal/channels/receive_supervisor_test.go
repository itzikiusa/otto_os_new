package channels

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"otto/internal/channelsrepo"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestChannelSupervisorActualStorePendingTokenRecoveryDisableAndJoin(t *testing.T) {
	store, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err = store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','private',?,'2026-01-01T00:00:00Z')`, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	repo := channelsrepo.NewIntegrationsRepo(store)
	input := channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Telegram, Enabled: true, AllowedUsers: "7"}
	if err = repo.Upsert(context.Background(), input); err != nil {
		t.Fatal(err)
	}
	secretStore := secrets.NewFileStore(t.TempDir())
	var requests atomic.Int64
	entered := make(chan struct{}, 4)
	closed := make(chan struct{}, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/botfixture/getUpdates") {
			t.Error(r.URL)
		}
		requests.Add(1)
		entered <- struct{}{}
		<-r.Context().Done()
		closed <- struct{}{}
	}))
	defer server.Close()
	health := NewListenerHealth()
	sink := &slackRecordingSink{}
	supervisor, err := NewChannelSupervisor(context.Background(), ChannelSupervisorOptions{Store: store, Secrets: secretStore, Sink: sink, Admission: NewInboundAdmission(), Health: health, Telegram: TelegramReceiveOptions{Base: server.URL, HTTP: server.Client(), Registry: newTelegramPollRegistry()}, Slack: SlackReceiveOptions{TempDir: t.TempDir()}, rescanEvery: 5 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer supervisor.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		snap := health.Snapshot("w")
		if len(snap) == 1 && snap[0].State == ListenerWaitingForToken {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("missing token not pending", snap)
		}
		time.Sleep(time.Millisecond)
	}
	if requests.Load() != 0 {
		t.Fatal("missing credentials started listener")
	}
	if err = secretStore.Put("chan-bot-w-telegram", "fixture"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("pending token never recovered")
	}
	// Unchanged signatures do not tear down an already running listener.
	time.Sleep(30 * time.Millisecond)
	if requests.Load() != 1 {
		t.Fatal("healthy listener restarted", requests.Load())
	}
	input.Enabled = false
	if err = repo.Upsert(context.Background(), input); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("disabled listener request not joined")
	}
	deadline = time.Now().Add(2 * time.Second)
	for len(health.Snapshot("w")) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("disabled health retained")
		}
		time.Sleep(time.Millisecond)
	}
	supervisor.Close()
	if err = store.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("borrowed store closed", err)
	}
	sink.wg.Wait()
}
func TestChannelSupervisorRequiredDependenciesAndDefaultSourceRescan(t *testing.T) {
	if _, err := NewChannelSupervisor(context.Background(), ChannelSupervisorOptions{}); err == nil {
		t.Fatal("missing real dependencies accepted")
	}
	if channelRescanInterval != 15*time.Second {
		t.Fatal(fmt.Sprint(channelRescanInterval))
	}
}
