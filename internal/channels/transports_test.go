package channels

import (
	"context"
	"otto/internal/channelmodel"
	"otto/internal/secrets"
	"testing"
	"time"
)

func TestSourceBuildAdapterReadsActualFixedChannelKeyAndIgnoresFlags(t *testing.T) {
	store := secrets.NewFileStore(t.TempDir())
	cache := secrets.NewCache(store, time.Minute)
	factory := NewTransports(TransportOptions{})
	row := channelmodel.Integration{WorkspaceID: "private-ws", Channel: channelmodel.Slack, Enabled: false, HasBotToken: false}
	if a := factory.BuildAdapter(context.Background(), cache, row); a != nil {
		t.Fatal("missing token built adapter")
	}
	if e := cache.Put("chan-bot-private-ws-slack", "synthetic-bot-token"); e != nil {
		t.Fatal(e)
	}
	a := factory.BuildAdapter(context.Background(), cache, row)
	slack, ok := a.(*SlackAdapter)
	if !ok || slack.token != "synthetic-bot-token" {
		t.Fatal("actual fixed key not read")
	}
	row.Channel = channelmodel.Telegram
	if e := cache.Put("chan-bot-private-ws-telegram", "synthetic-telegram-token"); e != nil {
		t.Fatal(e)
	}
	a = factory.BuildAdapter(context.Background(), cache, row)
	telegram, ok := a.(*TelegramAdapter)
	if !ok || telegram.token != "synthetic-telegram-token" {
		t.Fatal("actual Telegram fixed key not read")
	}
	row.Channel = channelmodel.Webhook
	if a := factory.BuildAdapter(context.Background(), cache, row); a != nil {
		t.Fatal("proactive webhook target must remain none")
	}
}
