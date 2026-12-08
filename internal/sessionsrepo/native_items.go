package sessionsrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"otto/internal/transcript"
)

const nativeMaxItemBytes = 128 * 1024
const nativeMaxItems = 512
const nativeMaxTranscriptBytes = 16 * 1024 * 1024

type NativeItem struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Text    string `json:"text,omitempty"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content,omitempty"`
}

// Supported displayed item data only. Unknown native item types are not raw
// persisted payloads; command/file/usage projection is a later reviewed slice.
func (r *Repo) ApplyNativeItem(ctx context.Context, id string, epoch uint64, thread, turn string, item NativeItem, complete bool, delta *string) error {
	if item.ID == "" || len(item.ID) > 256 || turn == "" {
		return nativeConflict("invalid native item identity")
	}
	if item.Type != "agentMessage" && item.Type != "userMessage" {
		return nil
	}
	return dbOrNative("project native item", r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		n, e := nativeStateTx(ctx, tx, id, epoch)
		if e != nil {
			return e
		}
		if n.ThreadID != thread {
			return nativeConflict("native item belongs to another thread")
		}
		var status string
		if e = tx.QueryRowContext(ctx, "SELECT status FROM session_native_turns WHERE session_id=? AND thread_id=? AND turn_id=?", id, thread, turn).Scan(&status); e != nil {
			return e
		}
		var old string
		var finalized bool
		e = tx.QueryRowContext(ctx, "SELECT body_json,complete FROM session_native_items WHERE session_id=? AND thread_id=? AND turn_id=? AND item_id=?", id, thread, turn, item.ID).Scan(&old, &finalized)
		exists := e == nil
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if finalized {
			return nil
		}
		if nativeTerminal(status) && !complete {
			return nil
		}
		if delta != nil {
			if len(*delta) > nativeMaxItemBytes {
				return nativeConflict("native item text exceeds limit")
			}
			if exists {
				var previous NativeItem
				if e = json.Unmarshal([]byte(old), &previous); e != nil {
					return e
				}
				if previous.Type != item.Type {
					return nativeConflict("native item type changed")
				}
				item.Text = previous.Text + *delta
			} else {
				item.Text = *delta
			}
		}
		raw, e := json.Marshal(item)
		if e != nil {
			return e
		}
		if len(raw) > nativeMaxItemBytes {
			return nativeConflict("native item exceeds limit")
		}
		var count, total int
		if e = tx.QueryRowContext(ctx, "SELECT count(*),coalesce(sum(length(body_json)),0) FROM session_native_items WHERE session_id=?", id).Scan(&count, &total); e != nil {
			return e
		}
		if (!exists && count >= nativeMaxItems) || total-len(old)+len(raw) > nativeMaxTranscriptBytes {
			return nativeConflict("native transcript retention limit reached")
		}
		if exists && old == string(raw) && !complete {
			return nil
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO session_native_items(session_id,thread_id,turn_id,item_id,kind,body_json,complete) VALUES(?,?,?,?,?,?,?) ON CONFLICT(session_id,thread_id,turn_id,item_id) DO UPDATE SET body_json=excluded.body_json,complete=excluded.complete", id, thread, turn, item.ID, item.Type, string(raw), complete); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, "UPDATE session_agent_state SET revision=revision+1,transcript_revision=transcript_revision+1 WHERE session_id=?", id)
		return e
	}))
}

func (r *Repo) NativeTranscript(ctx context.Context, id string) (transcript.Transcript, error) {
	row, e := r.Get(ctx, id)
	if e != nil {
		return transcript.Transcript{}, e
	}
	view := transcript.Transcript{Provider: transcript.ProviderCodex, SessionID: row.ProviderSessionID, Title: &row.Title, CWD: &row.CWD, Cursor: "0", Turns: []transcript.Turn{}, Subagents: []transcript.SubagentMeta{}}
	n, e := r.NativeState(ctx, id)
	if e != nil {
		return view, e
	}
	// State-archive restore intentionally clears the Session provider ID.
	// The actual acknowledged native thread remains historical identity here;
	// reading it does not authorize or activate a provider/account/home.
	if view.SessionID == nil && n.ThreadID != "" {
		v := n.ThreadID
		view.SessionID = &v
	}
	if n.DeliveryUnknown {
		return view, nativeConflict("native transcript requires reconciliation; a previous delivery or projection may be incomplete")
	}
	var transcriptRevision uint64
	if e = r.store.Reader.QueryRowContext(ctx, "SELECT transcript_revision FROM session_agent_state WHERE session_id=?", id).Scan(&transcriptRevision); e != nil {
		return view, dbError("native transcript revision", e)
	}
	view.Cursor = strconv.FormatUint(transcriptRevision, 10)
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT turn_id,item_id,kind,body_json FROM session_native_items WHERE session_id=? AND thread_id=? ORDER BY rowid LIMIT ?", id, n.ThreadID, nativeMaxItems)
	if e != nil {
		return view, dbError("read native transcript", e)
	}
	defer rows.Close()
	for rows.Next() {
		var turn, item, kind, body string
		if e = rows.Scan(&turn, &item, &kind, &body); e != nil {
			return view, dbError("read native item", e)
		}
		var value NativeItem
		if e = json.Unmarshal([]byte(body), &value); e != nil {
			return view, dbError("decode native item", e)
		}
		role, text := transcript.RoleAssistant, value.Text
		if kind == "userMessage" {
			role = transcript.RoleUser
			text = ""
			for _, part := range value.Content {
				if part.Type == "text" {
					text += part.Text
				}
			}
		}
		view.Turns = append(view.Turns, transcript.Turn{ID: turn + "/" + item, Role: role, Blocks: []transcript.Block{{Kind: "text", MD: text}}, System: []transcript.SystemNote{}})
	}
	view.Stats.Turns = uint64(len(view.Turns))
	if e = rows.Err(); e != nil {
		return view, dbError("read native transcript", e)
	}
	return view, nil
}
