// Package reportdelivery is the shared concrete report destination service for
// recurring-agent engines. It borrows the selected Store, the existing secret
// authority and source channel transports; constructors activate no work.
package reportdelivery

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/redact"
	"otto/internal/secrets"
	"otto/internal/state"
	"reflect"
	"strings"
	"sync"
)

type Options struct {
	Store      *state.Store
	Secrets    secrets.SecretStore
	Transports *channels.Transports
}
type Result struct {
	Delivered bool
	Error     *string
}
type Service struct {
	o      Options
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
	once   sync.Once
	done   chan struct{}
}

func nilSecrets(s secrets.SecretStore) bool {
	if s == nil {
		return true
	}
	v := reflect.ValueOf(s)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	}
	return false
}
func New(ctx context.Context, o Options) (*Service, error) {
	if ctx == nil || o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || nilSecrets(o.Secrets) || !o.Transports.Ready() {
		return nil, core.Error{Kind: core.Internal, Detail: "report delivery requires actual state, secret authority, channel transports and lifetime"}
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	life, cancel := context.WithCancel(ctx)
	return &Service{o: o, ctx: life, cancel: cancel, done: make(chan struct{})}, nil
}
func (s *Service) Close() {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.cancel()
		s.mu.Unlock()
		s.wg.Wait()
		close(s.done)
	})
	<-s.done
}
func (s *Service) UsesStore(store *state.Store) bool { return s != nil && s.o.Store == store }
func (s *Service) admit(ctx context.Context) (context.Context, func(), error) {
	if e := ctx.Err(); e != nil {
		return nil, nil, e
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Internal, Detail: "report delivery service is closed"}
	}
	s.wg.Add(1)
	s.mu.Unlock()
	own, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	return own, func() { stop(); cancel(); s.wg.Done() }, nil
}
func failure(message string) Result { return Result{Error: &message} }
func textField(obj *orderedjson.Object, key, fallback string) string {
	if obj == nil {
		return fallback
	}
	v, ok := obj.Get(key)
	if !ok {
		return fallback
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fallback
}
func destination(raw json.RawMessage) (*orderedjson.Object, error) {
	if raw == nil {
		raw = json.RawMessage("null")
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return nil, e
	}
	obj, _ := v.(*orderedjson.Object)
	return obj, nil
}
func (s *Service) Deliver(ctx context.Context, workspace string, owner *string, name string, dest json.RawMessage, summary, report string) Result {
	ctx, release, e := s.admit(ctx)
	if e != nil {
		return failure(e.Error())
	}
	defer release()
	obj, e := destination(dest)
	if e != nil {
		return failure("invalid destination: " + e.Error())
	}
	kind := textField(obj, "type", "none")
	if kind == "none" {
		return Result{}
	}
	message := redact.RedactText("*" + name + "*\n\n" + summary).Value
	bytes := []byte(redact.RedactText(report).Value)
	switch kind {
	case "slack", "telegram":
		return s.channel(ctx, workspace, obj, kind, message, bytes)
	case "email":
		return s.email(ctx, owner, obj, message, bytes)
	case "webhook":
		complete, partial, e := s.webhook(ctx, textField(obj, "url", ""), message, "report.md", bytes)
		if e != nil {
			return failure(e.Error())
		}
		if partial != nil {
			return Result{Delivered: true, Error: partial}
		}
		return Result{Delivered: complete}
	default:
		return failure("unknown destination type '" + kind + "'")
	}
}
func (s *Service) channel(ctx context.Context, workspace string, dest *orderedjson.Object, kind, message string, content []byte) Result {
	channel, ok := channelmodel.ParseChannel(kind)
	if !ok || channel == channelmodel.Webhook {
		return failure("bad channel '" + kind + "'")
	}
	integ, e := channelsrepo.NewIntegrationsRepo(s.o.Store).Get(ctx, workspace, channel)
	if e != nil {
		return failure(e.Error())
	}
	if integ == nil {
		return failure("no " + kind + " integration configured for the workspace")
	}
	chat := textField(dest, "chat_id", "")
	if chat == "" {
		chat = integ.ChannelID
	}
	if strings.TrimSpace(chat) == "" {
		return failure("no destination chat configured")
	}
	adapter := s.o.Transports.BuildAdapter(ctx, s.o.Secrets, *integ)
	if adapter == nil {
		return failure("channel send failed (bot token missing or API error)")
	}
	if _, e = adapter.SendFormatted(ctx, chat, nil, message); e != nil {
		return failure("channel send failed (bot token missing or API error)")
	}
	if e = adapter.Upload(ctx, chat, nil, "report.md", content); e != nil {
		message := "message sent but attachment upload failed: " + e.Error()
		return Result{Delivered: true, Error: &message}
	}
	return Result{Delivered: true}
}
func (s *Service) email(ctx context.Context, owner *string, dest *orderedjson.Object, message string, content []byte) Result {
	to := textField(dest, "to", "")
	if to == "" {
		return failure("email destination is missing 'to'")
	}
	if owner == nil || *owner == "" {
		return failure("no owner to resolve a verified email sender")
	}
	sender, e := channelsrepo.NewEmailSendersRepo(s.o.Store).Get(ctx, *owner)
	if e != nil {
		return failure(e.Error())
	}
	if sender == nil || sender.VerifiedAt == nil {
		return failure("no verified email sender for the owner")
	}
	password, found, e := s.o.Secrets.Get(sender.SecretRef)
	if e != nil || !found {
		return failure("email app password unavailable in keychain")
	}
	if e = ctx.Err(); e != nil {
		return failure(e.Error())
	}
	subject := textField(dest, "subject", "")
	if subject == "" {
		subject = "Scheduled task report"
	}
	mailer := s.o.Transports.Gmail(sender.GmailAddress, password)
	if e = mailer.SendWithAttachment(ctx, to, subject, message, "report.md", content); e != nil {
		return failure(e.Error())
	}
	return Result{Delivered: true}
}
func (s *Service) webhook(ctx context.Context, target, text, filename string, content []byte) (bool, *string, error) {
	if strings.TrimSpace(target) == "" {
		return false, nil, core.Error{Kind: core.Invalid, Detail: "webhook destination is missing 'url'"}
	}
	adapter := s.o.Transports.Webhook(&target)
	if _, e := adapter.SendFormatted(ctx, "scheduled-task", nil, text); e != nil {
		return false, nil, core.Error{Kind: core.Upstream, Detail: "webhook delivery: " + e.Error()}
	}
	if e := adapter.Upload(ctx, "scheduled-task", nil, filename, content); e != nil {
		message := "message sent but attachment upload failed: " + e.Error()
		return true, &message, nil
	}
	return true, nil, nil
}

// DeliverWebhook preserves the source standalone helper's partial-upload error.
// Unlike Deliver it does not perform redaction; the source caller owns that.
func (s *Service) DeliverWebhook(ctx context.Context, target, text, filename string, content []byte) error {
	ctx, release, e := s.admit(ctx)
	if e != nil {
		return e
	}
	defer release()
	_, partial, e := s.webhook(ctx, target, text, filename, content)
	if e != nil {
		return e
	}
	if partial != nil {
		return core.Error{Kind: core.Upstream, Detail: "webhook attachment: " + *partial}
	}
	return nil
}

// WriteReport follows the source ordinary mkdir/write behavior, including
// symlink and lexical-parent behavior; this is not Vault's durable-write API.
func (s *Service) WriteReport(ctx context.Context, path, report string) error {
	_, release, e := s.admit(ctx)
	if e != nil {
		return e
	}
	defer release()
	trimmed := strings.TrimRight(path, "/")
	if i := strings.LastIndexByte(trimmed, '/'); i >= 0 {
		parent := trimmed[:i]
		if parent == "" {
			parent = "/"
		}
		if e = os.MkdirAll(parent, 0755); e != nil {
			return core.Error{Kind: core.Internal, Detail: fmt.Sprintf("create report dir: %s", e)}
		}
	}
	if e = os.WriteFile(path, []byte(report), 0666); e != nil {
		return core.Error{Kind: core.Internal, Detail: fmt.Sprintf("write report: %s", e)}
	}
	return nil
}
