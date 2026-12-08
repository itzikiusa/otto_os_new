package channels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"otto/internal/channelmodel"
)

func TestSourceTelegramConfirmedPrefixAndPermanentNotice(t *testing.T) {
	updates := []telegramUpdate{{ID: 10}, {ID: 11}, {ID: 12}}
	var handled []int64
	offset := dispatchTelegramPrefix(updates, 10, func(u telegramUpdate) bool {
		if u.ID == 11 {
			return false
		}
		handled = append(handled, u.ID)
		return true
	})
	if offset != 11 || !reflect.DeepEqual(handled, []int64{10}) {
		t.Fatal(offset, handled)
	}
	offset = dispatchTelegramPrefix(updates, offset, func(u telegramUpdate) bool { handled = append(handled, u.ID); return true })
	if offset != 13 || !reflect.DeepEqual(handled, []int64{10, 11, 12}) {
		t.Fatal(offset, handled)
	}
	handled = nil
	offset = dispatchTelegramPrefix(updates[:2], 10, func(u telegramUpdate) bool {
		if u.ID == 10 {
			settled, _ := noticeDisposition(errors.New("Forbidden: bot was blocked by the user"))
			return settled
		}
		handled = append(handled, u.ID)
		return true
	})
	if offset != 12 || !reflect.DeepEqual(handled, []int64{11}) {
		t.Fatal(offset, handled)
	}
	settled, wait := noticeDisposition(errors.New("Too Many Requests: retry after 120"))
	if settled || wait == nil || *wait != 120*time.Second {
		t.Fatal(settled, wait)
	}
	settled, _ = noticeDisposition(errors.New("connection reset"))
	if settled {
		t.Fatal("transient settled")
	}
}
func TestSourceTelegramCaptionBareFileAndTextPriority(t *testing.T) {
	for _, v := range []struct {
		raw  string
		want *string
		file bool
	}{{`{"message_id":1,"chat":{"id":9},"caption":"why does this fail?","document":{"file_id":"f"}}`, healthString("why does this fail?\n\n" + telegramAttachmentNote), true}, {`{"message_id":2,"chat":{"id":9},"photo":[{"file_id":"p"}]}`, nil, true}, {`{"message_id":3,"chat":{"id":9},"text":"hi"}`, healthString("hi"), false}} {
		message, err := decodeTelegramMessage([]byte(v.raw))
		if err != nil {
			t.Fatal(err)
		}
		got := message.inboundText()
		if got == nil && v.want != nil || got != nil && (v.want == nil || *got != *v.want) || message.hasAttachment() != v.file {
			t.Fatal(got, v)
		}
	}
}

type telegramRecordingSink struct {
	mu       sync.Mutex
	messages []Inbound
}

func (s *telegramRecordingSink) Submit(i channelmodel.Integration, a Adapter, m Inbound, p *WorkPermit) bool {
	s.mu.Lock()
	s.messages = append(s.messages, m)
	s.mu.Unlock()
	p.Close()
	return true
}
func TestSourceTelegramActualPollCancellationAndMonotoneGenerationOffset(t *testing.T) {
	token := "synthetic-cancel"
	registry := newTelegramPollRegistry()
	entered := make(chan struct{})
	released := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bot"+token+"/getUpdates" || r.URL.Query().Get("timeout") != "25" || r.URL.Query().Get("offset") != "0" {
			t.Error(r.URL)
		}
		once.Do(func() { close(entered) })
		<-r.Context().Done()
		close(released)
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	sink := &telegramRecordingSink{}
	health := NewListenerHealth().Begin("w", channelmodel.Telegram)
	done := make(chan error, 1)
	go func() {
		done <- RunTelegram(ctx, channelmodel.Integration{WorkspaceID: "w", Channel: channelmodel.Telegram, OpenToAll: true}, token, sink, TelegramReceiveOptions{Base: server.URL, HTTP: server.Client(), Admission: NewInboundAdmission(), Registry: registry, Health: health})
	}()
	<-entered
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("held-open poll ignored cancellation")
	}
	<-released
	if registry.load(token) != 0 || len(sink.messages) != 0 {
		t.Fatal("canceled request advanced or dispatched")
	}
	registry.store(token, 123)
	registry.store(token, 10)
	if registry.load(token) != 123 {
		t.Fatal("offset moved backward")
	}
}
func TestTelegramActualPollStrictDTOInboundAndNoCrossTokenLock(t *testing.T) {
	registry := newTelegramPollRegistry()
	sink := &telegramRecordingSink{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	polls := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		offset := r.URL.Query().Get("offset")
		polls <- offset
		if offset == "0" {
			fmt.Fprint(w, `{"ok":true,"result":[{"update_id":10,"message":{"message_id":20,"chat":{"id":9},"from":{"id":7,"username":"person"},"text":"question","message_thread_id":2}}]}`)
			return
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	done := make(chan error, 1)
	go func() {
		done <- RunTelegram(ctx, channelmodel.Integration{WorkspaceID: "w", Channel: channelmodel.Telegram, AllowedUsers: "7"}, "fixture", sink, TelegramReceiveOptions{Base: server.URL, HTTP: server.Client(), Admission: NewInboundAdmission(), Registry: registry, Health: NewListenerHealth().Begin("w", channelmodel.Telegram)})
	}()
	if <-polls != "0" || <-polls != "11" {
		t.Fatal("confirmed prefix incorrect")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.messages) != 1 {
		t.Fatal(sink.messages)
	}
	m := sink.messages[0]
	if m.WorkspaceID != "w" || m.Chat != "9" || m.User != "7" || m.Thread == nil || *m.Thread != "2" || m.UserName == nil || *m.UserName != "@person" || m.Text != "question" || m.Edited {
		t.Fatal(m)
	}
}
func TestSourceTelegramNewGenerationWaitsForPreviousPoller(t *testing.T) {
	r := newTelegramPollRegistry()
	unlock, err := r.acquire(context.Background(), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	done := make(chan struct{})
	go func() {
		close(entered)
		release, err := r.acquire(context.Background(), "fixture")
		if err != nil {
			t.Error(err)
			return
		}
		release()
		close(done)
	}()
	<-entered
	select {
	case <-done:
		t.Fatal("concurrent pollers on token")
	case <-time.After(20 * time.Millisecond):
	}
	other, err := r.acquire(context.Background(), "other")
	if err != nil {
		t.Fatal(err)
	}
	other()
	unlock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("generation never resumed")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.locks) != 0 {
		t.Fatal("rotated token locks retained", len(r.locks))
	}
}

func TestSourceTelegramBlockedBareFileNoticeSettlesActualUpdateHandler(t *testing.T) {
	for _, test := range []struct {
		name, description string
		status            int
		settled           bool
	}{{"permanent", "Forbidden: bot was blocked by the user", 403, true}, {"transient", "connection reset", 500, false}} {
		t.Run(test.name, func(t *testing.T) {
			var calls int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/botfixture/sendMessage" {
					t.Error(r.URL)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body["chat_id"] != "9" || body["reply_to_message_id"] != float64(2) || body["allow_sending_without_reply"] != true || body["text"] != telegramAttachmentOnlyReply {
					t.Error(body)
				}
				calls++
				w.WriteHeader(test.status)
				fmt.Fprintf(w, `{"ok":false,"description":%q}`, test.description)
			}))
			defer server.Close()
			adapter := telegramAt("fixture", server.URL, server.Client(), server.Client())
			message, err := decodeTelegramMessage([]byte(`{"message_id":2,"chat":{"id":9},"from":{"id":7},"photo":[{"file_id":"p"}]}`))
			if err != nil {
				t.Fatal(err)
			}
			sink := &telegramRecordingSink{}
			settled := handleTelegramUpdate(context.Background(), telegramUpdate{ID: 10, Message: &message}, channelmodel.Integration{WorkspaceID: "w", Channel: channelmodel.Telegram, AllowedUsers: "7"}, adapter, sink, NewInboundAdmission(), NewListenerHealth().Begin("w", channelmodel.Telegram))
			if settled != test.settled || calls != 1 || len(sink.messages) != 0 {
				t.Fatal(settled, calls, sink.messages)
			}
		})
	}
}

func TestTelegramPollStrictSourceShapeAndKnownUnknownUnicode(t *testing.T) {
	for _, raw := range []string{
		`{"ok":true,"result":[{"update_id":1,"message":{"message_id":2,"chat":{"id":9},"text":"\ud800"}}]}`,
		`{"ok":true,"result":[{"update_id":1,"update_id":2}]}`,
		`{"ok":true,"result":[{"update_id":1.0}]}`,
		`{"ok":true,"result":[{"update_id":1,"message":{"chat":{"id":9}}}]}`,
	} {
		if _, _, _, err := decodeTelegramUpdates([]byte(raw)); err == nil {
			t.Fatal("invalid known field accepted", raw)
		}
	}
	updates, ok, _, err := decodeTelegramUpdates([]byte(`[true,[[10,[20,[7,"person",null],[9],"question",null,2,null,null,null,null,null]]],null,null]`))
	if err != nil || !ok || len(updates) != 1 || updates[0].ID != 10 || updates[0].Message == nil || updates[0].Message.Chat != 9 {
		t.Fatal(updates, ok, err)
	}
	if _, ok, _, err := decodeTelegramUpdates([]byte(`{"ok":true,"ignored":"\ud800","result":[{"update_id":1,"ignored":"\ud800"}]}`)); err != nil || !ok {
		t.Fatal("source IgnoredAny changed", err)
	}
}

func TestSourceTelegramLongPollTimeoutExceedsPollInterval(t *testing.T) {
	if telegramPollRequestTimeout <= time.Duration(telegramPollTimeout)*time.Second {
		t.Fatal("long poll request truncated before server timeout")
	}
	if telegramPollRequestTimeout != 40*time.Second || telegramPollTimeout != 25 {
		t.Fatal("source timeout constants changed")
	}
}
