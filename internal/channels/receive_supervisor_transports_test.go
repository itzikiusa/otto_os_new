package channels

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"otto/internal/channelsrepo"
	"otto/internal/secrets"
	"testing"
	"time"
)

func TestSupervisorBorrowedFactoryUsesPerTokenActualClients(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer peer.Close()
	f := NewTransports(TransportOptions{HTTP: peer.Client(), Upload: peer.Client(), SlackAPIBase: peer.URL + "/slack", TelegramAPIBase: peer.URL + "/telegram"})
	a := NewInboundAdmission()
	s := &ChannelSupervisor{o: ChannelSupervisorOptions{Transports: f, Admission: a}}
	h := NewListenerHealth().Begin("w", channelmodel.Telegram)
	for _, token := range []string{"fixture-one", "fixture-two"} {
		tg := s.telegramReceiveOptions(token, h)
		if tg.Adapter.token != token || tg.Adapter.http != f.normal || tg.Adapter.upload != f.upload || tg.HTTP != f.normal || tg.Base != f.o.TelegramAPIBase || tg.Admission != a {
			t.Fatal("Telegram factory/client/token not reused")
		}
		sl := s.slackReceiveOptions(token, h)
		if sl.Adapter.token != token || sl.Adapter.http != f.normal || sl.Adapter.upload != f.upload || sl.HTTP != f.normal || sl.Download != f.upload || sl.APIBase != f.o.SlackAPIBase || sl.Admission != a {
			t.Fatal("Slack factory/client/token not reused")
		}
	}
}
func TestSupervisorBorrowedFactoryActualPollEndpointAndCancel(t *testing.T) {
	_, _, store := bridgeFixture(t)
	ss := secrets.NewFileStore(t.TempDir())
	if e := ss.Put("chan-bot-w-telegram", "fixture"); e != nil {
		t.Fatal(e)
	}
	if e := channelsrepo.NewIntegrationsRepo(store).Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Telegram, Enabled: true}); e != nil {
		t.Fatal(e)
	}
	entered, left := make(chan struct{}, 1), make(chan struct{}, 1)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/actual/botfixture/getUpdates" || r.URL.Query().Get("timeout") != "25" {
			t.Error(r.URL)
		}
		entered <- struct{}{}
		<-r.Context().Done()
		left <- struct{}{}
	}))
	defer peer.Close()
	f := NewTransports(TransportOptions{HTTP: peer.Client(), TelegramAPIBase: peer.URL + "/actual"})
	supervisor, e := NewChannelSupervisor(context.Background(), ChannelSupervisorOptions{Store: store, Secrets: ss, Sink: &slackRecordingSink{}, Admission: NewInboundAdmission(), Health: NewListenerHealth(), Transports: f, Slack: SlackReceiveOptions{TempDir: t.TempDir()}})
	if e != nil {
		t.Fatal(e)
	}
	defer supervisor.Close()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("factory endpoint not used")
	}
	supervisor.Close()
	select {
	case <-left:
	case <-time.After(time.Second):
		t.Fatal("factory poll not joined")
	}
}
