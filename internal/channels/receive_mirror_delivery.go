package channels

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type mirrorDelivery struct {
	text           string
	uploaded, sent bool
	attachFailed   *string
}

func mirrorShortError(err error) string {
	line := ""
	if lines := relayLines(err.Error()); len(lines) > 0 {
		line = strings.TrimSpace(lines[0])
	}
	return relayClip(line, 120)
}
func (d *mirrorDelivery) attempt(ctx context.Context, a Adapter, chat string, thread *string) error {
	long := len([]rune(d.text)) > 1800
	if long && !d.uploaded && d.attachFailed == nil {
		e := a.Upload(ctx, chat, thread, "investigation.md", []byte(d.text))
		if e == nil {
			d.uploaded = true
		} else if classifySendError(e) == feedRateLimited {
			return e
		} else {
			why := mirrorShortError(e)
			d.attachFailed = &why
		}
	}
	if !d.sent {
		body := d.text
		if long {
			head := relayPrefix(d.text, 1500)
			if d.attachFailed == nil {
				body = head + "\n\n📎 full reply attached as investigation.md"
			} else {
				body = head + "\n\n⚠️ the full reply could not be attached (" + *d.attachFailed + "); open the session in Otto for the rest."
			}
		}
		if _, e := a.SendFormatted(ctx, chat, thread, body); e != nil {
			return e
		}
		d.sent = true
	}
	return nil
}
func mirrorPostReply(ctx context.Context, a Adapter, chat string, thread *string, text string) error {
	d := mirrorDelivery{text: text}
	for n := 1; ; n++ {
		e := d.attempt(ctx, a, chat, thread)
		if e == nil {
			return nil
		}
		if n >= 3 || classifySendError(e) != feedRateLimited {
			return e
		}
		if !mirrorSleep(ctx, mirrorReplyDelay(e)) {
			return ctx.Err()
		}
	}
}
func mirrorSleep(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
func mirrorUploadOrNote(ctx context.Context, a Adapter, chat string, thread *string, name string, body []byte) bool {
	e := a.Upload(ctx, chat, thread, name, body)
	if wait := retryAfterHint(e); wait != nil && *wait <= time.Minute {
		if !mirrorSleep(ctx, *wait) {
			return false
		}
		e = a.Upload(ctx, chat, thread, name, body)
	}
	if e == nil {
		return true
	}
	_, _ = a.Send(ctx, chat, thread, fmt.Sprintf("⚠️ Otto could not attach `%s`: %s", name, relayClip(e.Error(), 200)))
	return false
}
func (m *Mirror) uploadFile(ctx context.Context, d mirrorDestination, raw, cwd string) {
	name := filepath.Base(raw)
	if name == "." || name == "/" {
		name = "attachment"
	}
	policy := BuildAttachmentPolicy(cwd, m.o.Home, m.o.DataDir, m.o.TempRoots)
	canon, _, e := policy.Vet(raw, cwd)
	if e != nil {
		slog.Warn("mirror: refused ⟦otto-file⟧ attachment", "path", raw, "cwd", cwd, "reason", e.Error())
		_, _ = d.adapter.Send(ctx, d.chat, d.thread, fmt.Sprintf("⚠️ Otto did not attach `%s`: %s.", name, e))
		return
	}
	f, e := os.Open(canon)
	if e != nil {
		return
	}
	body, e := io.ReadAll(io.LimitReader(f, MaxAttachmentBytes+1))
	f.Close()
	if e != nil || int64(len(body)) > MaxAttachmentBytes || ctx.Err() != nil {
		return
	}
	mirrorUploadOrNote(ctx, d.adapter, d.chat, d.thread, name, body)
}
