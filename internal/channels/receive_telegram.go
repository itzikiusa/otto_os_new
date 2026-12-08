package channels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"otto/internal/channelmodel"
	"otto/internal/serdejson"
)

const telegramPollTimeout = 25
const telegramPollRequestTimeout = 40 * time.Second
const telegramAttachmentNote = "[The user also attached a file, which Otto cannot receive over Telegram — ask them to paste its content as text if you need it.]"
const telegramAttachmentOnlyReply = "I can only read text over Telegram — files aren't supported. Please send your question (or the file's content) as a text message."

// InboundSink accepts ownership of an admitted work permit. Submit reserves
// arrival order synchronously, starts work off the receive loop and returns
// promptly. A false result retains the provider event for retry. The concrete
// bridge owns/join its admitted work independently of listener generations.
type InboundSink interface {
	Submit(channelmodel.Integration, Adapter, Inbound, *WorkPermit) bool
}
type TelegramReceiveOptions struct {
	Base      string // trusted host fixture override only
	HTTP      *http.Client
	Adapter   *TelegramAdapter
	Admission *InboundAdmission
	Registry  *telegramPollRegistry
	Health    Health
}
type telegramUser struct {
	ID                  int64
	Username, FirstName *string
}

func (u telegramUser) display() *string {
	if u.Username != nil && *u.Username != "" {
		v := "@" + *u.Username
		return &v
	}
	if u.FirstName != nil && *u.FirstName != "" {
		v := *u.FirstName
		return &v
	}
	return nil
}

type telegramMessage struct {
	ID, Chat      int64
	From          *telegramUser
	Text, Caption *string
	Thread        *int64
	attachments   bool
}

func (m telegramMessage) hasAttachment() bool { return m.attachments }
func (m telegramMessage) inboundText() *string {
	if m.Text != nil && strings.TrimSpace(*m.Text) != "" {
		return healthClone(m.Text)
	}
	if m.Caption == nil || strings.TrimSpace(*m.Caption) == "" {
		return nil
	}
	v := *m.Caption
	if m.attachments {
		v += "\n\n" + telegramAttachmentNote
	}
	return &v
}

type telegramUpdate struct {
	ID      int64
	Message *telegramMessage
}

func presentTelegram(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }
func decodeTelegramMessage(raw []byte) (telegramMessage, error) {
	fields, e := serdejson.Parse(raw, telegramMessageSchema())
	if e != nil {
		return telegramMessage{}, e
	}
	var m telegramMessage
	_ = json.Unmarshal(fields["message_id"], &m.ID)
	_ = json.Unmarshal(fields["text"], &m.Text)
	_ = json.Unmarshal(fields["caption"], &m.Caption)
	_ = json.Unmarshal(fields["message_thread_id"], &m.Thread)
	chatSchema := serdejson.Schema{Name: "TgChat", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.Int64, Required: true}}}
	chat, _ := serdejson.Parse(fields["chat"], chatSchema)
	_ = json.Unmarshal(chat["id"], &m.Chat)
	if presentTelegram(fields["from"]) {
		schema := serdejson.Schema{Name: "TgUser", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.Int64, Required: true}, {Name: "username", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "first_name", Kind: serdejson.String, Nullable: true, Default: true}}}
		user, _ := serdejson.Parse(fields["from"], schema)
		m.From = &telegramUser{}
		_ = json.Unmarshal(user["id"], &m.From.ID)
		_ = json.Unmarshal(user["username"], &m.From.Username)
		_ = json.Unmarshal(user["first_name"], &m.From.FirstName)
	}
	for _, name := range []string{"photo", "document", "video", "voice", "audio"} {
		if presentTelegram(fields[name]) {
			m.attachments = true
		}
	}
	return m, nil
}
func telegramUpdateSchema() serdejson.Schema {
	message := telegramMessageSchema()
	return serdejson.Schema{Name: "TgUpdate", Fields: []serdejson.Field{{Name: "update_id", Kind: serdejson.Int64, Required: true}, {Name: "message", Kind: serdejson.Struct, Schema: &message, Nullable: true}}}
}
func decodeTelegramUpdates(raw []byte) ([]telegramUpdate, bool, string, error) {
	update := telegramUpdateSchema()
	parameters := serdejson.Schema{Name: "TgParameters", Fields: []serdejson.Field{{Name: "retry_after", Kind: serdejson.Uint64, Nullable: true}}}
	schema := serdejson.Schema{Name: "TgResponse", Fields: []serdejson.Field{{Name: "ok", Kind: serdejson.Bool, Required: true}, {Name: "result", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &update}, Nullable: true}, {Name: "description", Kind: serdejson.String, Nullable: true}, {Name: "parameters", Kind: serdejson.Struct, Schema: &parameters, Nullable: true, Default: true}}}
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return nil, false, "", e
	}
	var ok bool
	var desc string
	_ = json.Unmarshal(fields["ok"], &ok)
	_ = json.Unmarshal(fields["description"], &desc)
	out := []telegramUpdate{}
	if presentTelegram(fields["result"]) {
		var entries []json.RawMessage
		_ = json.Unmarshal(fields["result"], &entries)
		for _, entry := range entries {
			values, e := serdejson.Parse(entry, update)
			if e != nil {
				return nil, false, "", e
			}
			var u telegramUpdate
			_ = json.Unmarshal(values["update_id"], &u.ID)
			if presentTelegram(values["message"]) {
				m, e := decodeTelegramMessage(values["message"])
				if e != nil {
					return nil, false, "", e
				}
				u.Message = &m
			}
			out = append(out, u)
		}
	}
	return out, ok, desc, nil
}
func dispatchTelegramPrefix(updates []telegramUpdate, offset int64, handle func(telegramUpdate) bool) int64 {
	for _, u := range updates {
		if u.ID < offset {
			continue
		}
		if !handle(u) {
			break
		}
		offset = u.ID + 1
	}
	return offset
}

type feedSend uint8

const (
	feedOK feedSend = iota
	feedPermanent
	feedRateLimited
	feedTransient
)

func classifySendError(err error) feedSend {
	if err == nil {
		return feedOK
	}
	s := err.Error()
	if strings.Contains(s, "message is not modified") {
		return feedOK
	}
	for _, p := range []string{"chat not found", "bot was blocked by the user", "bot was kicked", "user is deactivated", "message to be replied not found", "message to edit not found", "not enough rights to send", "have no rights to send", "Unauthorized", "cannot_reply_to_message", "thread_not_found", "message_not_found", "channel_not_found", "is_archived", "not_in_channel", "account_inactive", "token_revoked", "invalid_auth"} {
		if strings.Contains(s, p) {
			return feedPermanent
		}
	}
	if strings.Contains(s, "Too Many Requests") || strings.Contains(s, "ratelimited") {
		return feedRateLimited
	}
	return feedTransient
}
func retryAfterHint(err error) *time.Duration {
	if err == nil {
		return nil
	}
	s := err.Error()
	at := strings.Index(s, "retry after ")
	if at < 0 {
		return nil
	}
	s = s[at+len("retry after "):]
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	seconds, e := strconv.ParseUint(s[:end], 10, 64)
	if e != nil {
		return nil
	}
	duration := time.Duration(seconds) * time.Second
	if seconds > uint64((1<<63-1)/int64(time.Second)) {
		duration = time.Duration(1<<63 - 1)
	}
	return &duration
}
func noticeDisposition(err error) (bool, *time.Duration) {
	if err == nil {
		return true, nil
	}
	switch classifySendError(err) {
	case feedPermanent:
		return true, nil
	case feedRateLimited:
		wait := retryAfterHint(err)
		if wait == nil {
			v := 5 * time.Second
			wait = &v
		}
		return false, wait
	}
	return false, nil
}
func sleepReceive(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
func settleTelegramNotice(ctx context.Context, err error) bool {
	settled, wait := noticeDisposition(err)
	if wait != nil {
		sleepReceive(ctx, *wait)
	}
	return settled
}

type telegramTokenLock struct {
	gate  chan struct{}
	users int
}
type telegramPollRegistry struct {
	mu      sync.Mutex
	offsets map[string]int64
	locks   map[string]*telegramTokenLock
}

func newTelegramPollRegistry() *telegramPollRegistry {
	return &telegramPollRegistry{offsets: map[string]int64{}, locks: map[string]*telegramTokenLock{}}
}

var sharedTelegramPollRegistry = newTelegramPollRegistry()

func (r *telegramPollRegistry) load(token string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.offsets[token]
}
func (r *telegramPollRegistry) store(token string, offset int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if offset > r.offsets[token] {
		r.offsets[token] = offset
	}
}
func (r *telegramPollRegistry) acquire(ctx context.Context, token string) (func(), error) {
	r.mu.Lock()
	entry := r.locks[token]
	if entry == nil {
		entry = &telegramTokenLock{gate: make(chan struct{}, 1)}
		entry.gate <- struct{}{}
		r.locks[token] = entry
	}
	entry.users++
	r.mu.Unlock()
	drop := func() {
		r.mu.Lock()
		entry.users--
		if entry.users == 0 {
			delete(r.locks, token)
		}
		r.mu.Unlock()
	}
	select {
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	case <-entry.gate:
	}
	var once sync.Once
	return func() { once.Do(func() { entry.gate <- struct{}{}; drop() }) }, nil
}
func nilReceiveDependency(v any) bool {
	if v == nil {
		return true
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return r.IsNil()
	}
	return false
}

func telegramPollOnce(ctx context.Context, httpClient *http.Client, base, token string, offset int64, health Health) ([]telegramUpdate, error) {
	url := fmt.Sprintf("%s/bot%s/getUpdates?timeout=%d&offset=%d", strings.TrimSuffix(base, "/"), token, telegramPollTimeout, offset)
	req, e := http.NewRequestWithContext(ctx, "GET", url, nil)
	if e != nil {
		return nil, e
	}
	resp, e := httpClient.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		why := scrubToken(e.Error(), token)
		health.Failed("Couldn't reach Telegram: "+why, false)
		return nil, errors.New(why)
	}
	raw, e := responseBytes(resp)
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		why := scrubToken(e.Error(), token)
		health.Failed("Unreadable reply from Telegram: "+why, false)
		return nil, errors.New(why)
	}
	updates, ok, desc, e := decodeTelegramUpdates(raw)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if e != nil {
		why := scrubToken(e.Error(), token)
		health.Failed("Unreadable reply from Telegram: "+why, false)
		return nil, errors.New(why)
	}
	if !ok {
		health.Failed("Telegram rejected getUpdates: "+desc, strings.Contains(desc, "Unauthorized") || strings.Contains(desc, "Conflict"))
		return nil, errors.New(desc)
	}
	return updates, nil
}
func handleTelegramUpdate(ctx context.Context, u telegramUpdate, i channelmodel.Integration, a *TelegramAdapter, sink InboundSink, admission *InboundAdmission, health Health) bool {
	if ctx.Err() != nil {
		return false
	}
	if u.Message == nil {
		return true
	}
	m := u.Message
	user := ""
	var name *string
	if m.From != nil {
		user = strconv.FormatInt(m.From.ID, 10)
		name = m.From.display()
	}
	chat := strconv.FormatInt(m.Chat, 10)
	text := m.inboundText()
	if text == nil && m.hasAttachment() && IntegrationAdmits(i, user) {
		reply := strconv.FormatInt(m.ID, 10)
		_, err := a.Send(ctx, chat, &reply, telegramAttachmentOnlyReply)
		if !settleTelegramNotice(ctx, err) {
			return false
		}
	}
	if text == nil {
		return true
	}
	var thread *string
	if m.Thread != nil {
		value := strconv.FormatInt(*m.Thread, 10)
		thread = &value
	}
	health.Event()
	msg := Inbound{WorkspaceID: i.WorkspaceID, Chat: chat, Thread: thread, User: user, UserName: name, Text: *text}
	result := admission.AdmitChat("telegram:"+i.WorkspaceID, chat, thread, msg.Text, false)
	switch result.Kind {
	case AdmissionWork:
		if !sink.Submit(i, a, msg, result.Work) {
			result.Close()
			return false
		}
		return true
	case AdmissionBusy:
		defer result.Close()
		if IntegrationAdmits(i, user) {
			_, err := a.SendNotice(ctx, chat, thread, BusyReply)
			return settleTelegramNotice(ctx, err)
		}
		return true
	default:
		return false
	}
}

// RunTelegram owns only receive requests; the sink owns admitted bridge work.
// Cancellation aborts the held HTTP request and never advances that response.
// A per-token lock excludes overlapping generations; offsets remain monotone
// across restarts, exactly as the source's process-local registry does.
func RunTelegram(ctx context.Context, i channelmodel.Integration, token string, sink InboundSink, o TelegramReceiveOptions) error {
	if ctx == nil || nilReceiveDependency(sink) || o.Admission == nil {
		return errors.New("Telegram receiver requires lifetime, inbound bridge and shared admission")
	}
	registry := o.Registry
	if registry == nil {
		registry = sharedTelegramPollRegistry
	}
	release, err := registry.acquire(ctx, token)
	if err != nil {
		return nil
	}
	defer release()
	if ctx.Err() != nil {
		return nil
	}
	base := o.Base
	if base == "" {
		base = "https://api.telegram.org"
	}
	client := o.HTTP
	if client == nil {
		client = buildHTTPClient(telegramPollRequestTimeout)
	} else {
		copy := *client
		copy.Timeout = telegramPollRequestTimeout
		client = &copy
	}
	adapter := o.Adapter
	if adapter == nil {
		normal, upload := sharedOutboundClients()
		adapter = telegramAt(token, base, normal, upload)
	}
	health := o.Health
	if health.registry == nil {
		health = DefaultListenerHealth().Begin(i.WorkspaceID, channelmodel.Telegram)
	}
	offset := registry.load(token)
	backoff := 3 * time.Second
	for ctx.Err() == nil {
		updates, e := telegramPollOnce(ctx, client, base, token, offset, health)
		if ctx.Err() != nil {
			return nil
		}
		if e != nil {
			if !sleepReceive(ctx, backoff) {
				return nil
			}
			backoff = min(backoff*2, 60*time.Second)
			continue
		}
		backoff = 3 * time.Second
		health.Connected()
		next := dispatchTelegramPrefix(updates, offset, func(u telegramUpdate) bool {
			return handleTelegramUpdate(ctx, u, i, adapter, sink, o.Admission, health)
		})
		deferred := next == offset && len(updates) > 0
		offset = next
		registry.store(token, offset)
		if deferred && !sleepReceive(ctx, time.Second) {
			return nil
		}
		if len(updates) == 0 {
			runtime.Gosched()
		}
	}
	return nil
}
