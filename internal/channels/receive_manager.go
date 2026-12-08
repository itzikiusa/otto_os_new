package channels

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"otto/internal/channelmodel"
	"otto/internal/secrets"
)

const channelRescanInterval = 15 * time.Second

type listenerTokens struct {
	Channel  channelmodel.Channel
	Bot, App string
}
type listenerSignature struct{ Workspace, Channel, Updated string }

func generationSignature(integrations []channelmodel.Integration) []listenerSignature {
	out := make([]listenerSignature, 0, len(integrations))
	for _, i := range integrations {
		out = append(out, listenerSignature{i.WorkspaceID, string(i.Channel), i.UpdatedAt.RFC3339()})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Workspace != b.Workspace {
			return a.Workspace < b.Workspace
		}
		if a.Channel != b.Channel {
			return a.Channel < b.Channel
		}
		return a.Updated < b.Updated
	})
	return out
}
func readListenerSecret(store secrets.SecretStore, key, what string) (string, error) {
	value, exists, err := store.Get(key)
	if err != nil {
		return "", fmt.Errorf("%s could not be read from the Keychain yet — retrying every %ds", what, int(channelRescanInterval/time.Second))
	}
	if !exists || value == "" {
		return "", errors.New(what + " is not saved")
	}
	return value, nil
}
func resolveListenerTokens(store secrets.SecretStore, i channelmodel.Integration) (listenerTokens, error) {
	switch i.Channel {
	case channelmodel.Telegram:
		bot, err := readListenerSecret(store, "chan-bot-"+i.WorkspaceID+"-telegram", "Telegram bot token")
		if err != nil {
			return listenerTokens{}, err
		}
		return listenerTokens{Channel: channelmodel.Telegram, Bot: bot}, nil
	case channelmodel.Slack:
		bot, err := readListenerSecret(store, "chan-bot-"+i.WorkspaceID+"-slack", "Slack bot token (xoxb-…)")
		if err != nil {
			return listenerTokens{}, err
		}
		app, err := readListenerSecret(store, "chan-app-"+i.WorkspaceID+"-slack", "Slack app token (xapp-…, needed for Socket Mode)")
		if err != nil {
			return listenerTokens{}, err
		}
		return listenerTokens{Channel: channelmodel.Slack, Bot: bot, App: app}, nil
	case channelmodel.Webhook:
		return listenerTokens{}, nil
	}
	return listenerTokens{}, errors.New("unknown channel")
}
func listenerKeys(integrations []channelmodel.Integration) []listenerKey {
	out := []listenerKey{}
	for _, i := range integrations {
		if i.Channel != channelmodel.Webhook {
			out = append(out, listenerKey{i.WorkspaceID, i.Channel})
		}
	}
	return out
}
