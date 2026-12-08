package channels

import (
	"context"
	"otto/internal/channelmodel"
)

// Adapter is the source transport contract. Every implementation here performs
// its real outbound protocol; source-suppressed webhook activity remains no-op.
type Adapter interface {
	Send(context.Context, string, *string, string) (string, error)
	SendFormatted(context.Context, string, *string, string) (string, error)
	SendNotice(context.Context, string, *string, string) (string, error)
	Edit(context.Context, string, string, string) error
	Channel() channelmodel.Channel
	Upload(context.Context, string, *string, string, []byte) error
	Typing(context.Context, string) error
	SupportsTyping() bool
}
