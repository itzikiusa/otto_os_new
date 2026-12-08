package channels

import (
	"context"
	"errors"
	"otto/internal/channelmodel"
	"strings"
	"testing"
)

// These are the original source's explicit fault-adapter unit vectors, separate
// from the real Slack/Telegram private HTTP integration tests. They certify no
// host delivery, manager idle or actual channel success.
type mirrorSourceFaultAdapter struct {
	uploads, calls           int
	uploadErrors, sendErrors []string
	messages                 []string
}

func (a *mirrorSourceFaultAdapter) Send(_ context.Context, _ string, _ *string, text string) (string, error) {
	a.calls++
	if len(a.sendErrors) > 0 {
		e := a.sendErrors[0]
		a.sendErrors = a.sendErrors[1:]
		return "", errors.New(e)
	}
	a.messages = append(a.messages, text)
	return "head", nil
}
func (a *mirrorSourceFaultAdapter) SendFormatted(ctx context.Context, c string, th *string, s string) (string, error) {
	return a.Send(ctx, c, th, s)
}
func (a *mirrorSourceFaultAdapter) SendNotice(ctx context.Context, c string, th *string, s string) (string, error) {
	return a.Send(ctx, c, th, s)
}
func (a *mirrorSourceFaultAdapter) Edit(context.Context, string, string, string) error { return nil }
func (a *mirrorSourceFaultAdapter) Channel() channelmodel.Channel                      { return channelmodel.Slack }
func (a *mirrorSourceFaultAdapter) Upload(context.Context, string, *string, string, []byte) error {
	a.uploads++
	if len(a.uploadErrors) > 0 {
		e := a.uploadErrors[0]
		a.uploadErrors = a.uploadErrors[1:]
		return errors.New(e)
	}
	return nil
}
func (a *mirrorSourceFaultAdapter) Typing(context.Context, string) error { return nil }
func (a *mirrorSourceFaultAdapter) SupportsTyping() bool                 { return false }
func TestSourceMirrorOriginalReplyPartsRetainedVectors(t *testing.T) {
	ctx := context.Background()
	a := &mirrorSourceFaultAdapter{uploadErrors: []string{"ratelimited (retry after 120s)"}}
	d := mirrorDelivery{text: strings.Repeat("x", 1801)}
	if d.attempt(ctx, a, "C1", nil) == nil || d.uploaded || len(a.messages) != 0 {
		t.Fatal("false attachment claim", d, a)
	}
	if e := d.attempt(ctx, a, "C1", nil); e != nil {
		t.Fatal(e)
	}
	if !d.uploaded || a.uploads != 2 || len(a.messages) != 1 {
		t.Fatal(d, a)
	}
	if e := d.attempt(ctx, a, "C1", nil); e != nil {
		t.Fatal(e)
	}
	if a.uploads != 2 || len(a.messages) != 1 {
		t.Fatal("settled parts repeated", a)
	}
	a = &mirrorSourceFaultAdapter{uploads: 1, sendErrors: []string{"ratelimited (retry after 120s)"}}
	d = mirrorDelivery{text: strings.Repeat("x", 1801)}
	if d.attempt(ctx, a, "C1", nil) == nil || !d.uploaded {
		t.Fatal(d, a)
	}
	if e := d.attempt(ctx, a, "C1", nil); e != nil {
		t.Fatal(e)
	}
	if a.uploads != 2 || len(a.messages) != 1 {
		t.Fatal("accepted upload repeated", a)
	}
	a = &mirrorSourceFaultAdapter{uploadErrors: []string{"slack files.uploadV2: missing_scope"}}
	d = mirrorDelivery{text: "HEAD-" + strings.Repeat("x", 1801)}
	for i := 0; i < 2; i++ {
		if e := d.attempt(ctx, a, "C1", nil); e != nil {
			t.Fatal(e)
		}
	}
	if a.uploads != 1 || len(a.messages) != 1 || !strings.HasPrefix(a.messages[0], "HEAD-") || !strings.Contains(a.messages[0], "the full reply could not be attached (slack files.uploadV2: missing_scope); open the session in Otto for the rest.") || strings.Contains(a.messages[0], "📎") {
		t.Fatal(a)
	}
}
func TestSourceMirrorOriginalAttachmentRetryNoteVectors(t *testing.T) {
	ctx := context.Background()
	thread := "1.2"
	a := &mirrorSourceFaultAdapter{uploadErrors: []string{"slack upload PUT: ratelimited (retry after 0s)"}}
	if !mirrorUploadOrNote(ctx, a, "C1", &thread, "r.pdf", []byte("x")) || a.uploads != 2 || len(a.messages) != 0 {
		t.Fatal(a)
	}
	a = &mirrorSourceFaultAdapter{uploadErrors: []string{"ratelimited (retry after 0s)", "ratelimited (retry after 0s)"}}
	if mirrorUploadOrNote(ctx, a, "C1", nil, "r.pdf", []byte("x")) || a.uploads != 2 || len(a.messages) != 1 || !strings.Contains(a.messages[0], "could not attach `r.pdf`") || !strings.Contains(a.messages[0], "ratelimited") {
		t.Fatal(a)
	}
	a = &mirrorSourceFaultAdapter{uploadErrors: []string{"slack upload PUT: operation timed out"}}
	if mirrorUploadOrNote(ctx, a, "C1", nil, "big.zip", []byte("x")) || a.uploads != 1 || len(a.messages) != 1 {
		t.Fatal(a)
	}
}

func TestSourceMirrorOriginalReplyRetryVectors(t *testing.T) {
	ctx := context.Background()
	a := &mirrorSourceFaultAdapter{sendErrors: []string{"slack chat.postMessage (formatted): ratelimited (retry after 0s)", "slack chat.postMessage (formatted): ratelimited (retry after 0s)"}}
	thread := "1.2"
	if e := mirrorPostReply(ctx, a, "C1", &thread, "the answer"); e != nil || a.calls != 3 {
		t.Fatal(e, a.calls)
	}
	a = &mirrorSourceFaultAdapter{sendErrors: []string{"ratelimited (retry after 0s)", "ratelimited (retry after 0s)", "ratelimited (retry after 0s)"}}
	if mirrorPostReply(ctx, a, "C1", nil, "x") == nil || a.calls != 3 {
		t.Fatal(a.calls)
	}
	for _, message := range []string{"slack chat.postMessage: channel_not_found", "error sending request: operation timed out"} {
		a = &mirrorSourceFaultAdapter{sendErrors: []string{message}}
		if mirrorPostReply(ctx, a, "C1", nil, "x") == nil || a.calls != 1 {
			t.Fatal(message, a.calls)
		}
	}
}
