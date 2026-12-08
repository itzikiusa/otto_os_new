package channels

import (
	"errors"
	"otto/internal/channelmodel"
	"otto/internal/chronotime"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

type sourceChannelFlakyStore struct{ ready atomic.Bool }

func (s *sourceChannelFlakyStore) Get(key string) (string, bool, error) {
	if !s.ready.Load() {
		return "", false, errors.New("keychain not available")
	}
	return "tok-" + key, true, nil
}
func (s *sourceChannelFlakyStore) Put(string, string) error { return nil }
func (s *sourceChannelFlakyStore) Delete(string) error      { return nil }
func TestSourceChannelGenerationSignatureChangesWithUpdatedIntegration(t *testing.T) {
	old, _ := chronotime.ParseRFC3339("2026-06-13T08:00:00Z")
	updated, _ := chronotime.ParseRFC3339("2026-06-13T08:01:00Z")
	a := []channelmodel.Integration{{WorkspaceID: "ws_1", Channel: channelmodel.Slack, UpdatedAt: old}}
	b := []channelmodel.Integration{{WorkspaceID: "ws_1", Channel: channelmodel.Slack, UpdatedAt: updated}}
	if reflect.DeepEqual(generationSignature(a), generationSignature(b)) {
		t.Fatal("updated generation unchanged")
	}
}
func TestSourceChannelUnreadableTokensRemainPendingAndResolveLater(t *testing.T) {
	store := &sourceChannelFlakyStore{}
	slack := channelmodel.Integration{WorkspaceID: "ws_1", Channel: channelmodel.Slack, Enabled: true}
	_, err := resolveListenerTokens(store, slack)
	if err == nil || !strings.Contains(err.Error(), "Keychain") {
		t.Fatal(err)
	}
	store.ready.Store(true)
	tokens, err := resolveListenerTokens(store, slack)
	if err != nil || tokens != (listenerTokens{Channel: channelmodel.Slack, Bot: "tok-chan-bot-ws_1-slack", App: "tok-chan-app-ws_1-slack"}) {
		t.Fatal(tokens, err)
	}
	hook := channelmodel.Integration{WorkspaceID: "ws_1", Channel: channelmodel.Webhook}
	tokens, err = resolveListenerTokens(store, hook)
	if err != nil || tokens != (listenerTokens{}) {
		t.Fatal(tokens, err)
	}
	if got := listenerKeys([]channelmodel.Integration{slack, hook}); !reflect.DeepEqual(got, []listenerKey{{"ws_1", channelmodel.Slack}}) {
		t.Fatal(got)
	}
}
