package channels

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type conversationBinding struct {
	SessionID              string
	Detached, NeedsHistory bool
}

const bindingKeySQL = "workspace_id=? AND channel=? AND chat=? AND has_thread=? AND thread=?"

func bindingKeyArgs(k bridgeKey) []any {
	return []any{k.workspace, k.channel, k.chat, k.hasThread, k.thread}
}
func scanConversationBinding(row *sql.Row) (*conversationBinding, error) {
	var b conversationBinding
	if e := row.Scan(&b.SessionID, &b.Detached, &b.NeedsHistory); errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	} else if e != nil {
		return nil, e
	}
	return &b, nil
}
func (b *Bridge) conversationBinding(ctx context.Context, k bridgeKey) (*conversationBinding, error) {
	return scanConversationBinding(b.store.Reader.QueryRowContext(ctx, "SELECT session_id,detached,needs_history FROM channel_conversation_bindings WHERE "+bindingKeySQL, bindingKeyArgs(k)...))
}
func bindingValues(k bridgeKey, id string, detached, history bool) []any {
	return append(bindingKeyArgs(k), id, detached, history, time.Now().UTC().Format(time.RFC3339Nano))
}

const insertBindingSQL = "INSERT INTO channel_conversation_bindings(workspace_id,channel,chat,has_thread,thread,session_id,detached,needs_history,updated_at) VALUES(?,?,?,?,?,?,?,?,?)"

// Seed once for legacy metadata/cache authority. Re-read within the same writer
// transaction: a previously published durable binding always wins.
func (b *Bridge) seedConversationBinding(ctx context.Context, k bridgeKey, id string, detached bool) (*conversationBinding, error) {
	var binding *conversationBinding
	e := b.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, insertBindingSQL+" ON CONFLICT DO NOTHING", bindingValues(k, id, detached, false)...); e != nil {
			return e
		}
		var e error
		binding, e = scanConversationBinding(tx.QueryRowContext(ctx, "SELECT session_id,detached,needs_history FROM channel_conversation_bindings WHERE "+bindingKeySQL, bindingKeyArgs(k)...))
		return e
	})
	return binding, e
}

// Caller owns the conversation FIFO. Publication must commit before cache or
// prompt submission; failed/cancelled writes never acquire in-memory authority.
func (b *Bridge) publishConversationBinding(ctx context.Context, k bridgeKey, id string) error {
	return b.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, insertBindingSQL+" ON CONFLICT(workspace_id,channel,chat,has_thread,thread) DO UPDATE SET session_id=excluded.session_id,detached=0,needs_history=1,updated_at=excluded.updated_at", bindingValues(k, id, false, true)...)
		return e
	})
}
func (b *Bridge) markConversationDetached(ctx context.Context, k bridgeKey, id string, seed bool) error {
	return b.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if seed {
			_, e := tx.ExecContext(ctx, insertBindingSQL+" ON CONFLICT(workspace_id,channel,chat,has_thread,thread) DO UPDATE SET detached=1,updated_at=excluded.updated_at WHERE channel_conversation_bindings.session_id=excluded.session_id", bindingValues(k, id, true, false)...)
			return e
		}
		args := append([]any{time.Now().UTC().Format(time.RFC3339Nano)}, bindingKeyArgs(k)...)
		args = append(args, id)
		_, e := tx.ExecContext(ctx, "UPDATE channel_conversation_bindings SET detached=1,updated_at=? WHERE "+bindingKeySQL+" AND session_id=?", args...)
		return e
	})
}
func (b *Bridge) completeConversationHistory(ctx context.Context, k bridgeKey, id string) error {
	return b.store.WithWrite(ctx, func(tx *sql.Tx) error {
		args := append(bindingKeyArgs(k), id)
		_, e := tx.ExecContext(ctx, "UPDATE channel_conversation_bindings SET needs_history=0 WHERE "+bindingKeySQL+" AND session_id=? AND detached=0", args...)
		return e
	})
}
