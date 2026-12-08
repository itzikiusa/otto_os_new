package channels

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net"
	"net/http"
	"otto/internal/channelmodel"
	"otto/internal/netguard"
	"otto/internal/secrets"
	"strings"
	"time"
)

// TransportOptions is trusted host composition, never a channel request DTO.
// Zero values use the source public endpoints and verified TLS. Private tests
// use real owned servers, concrete clients and a verified fixture CA.
type TransportOptions struct {
	SlackAPIBase, TelegramAPIBase string
	HTTP, Upload                  *http.Client
	SMTPAddress, SMTPHost         string
	SMTPTLS                       *tls.Config
	WebhookGuard                  *netguard.Guard
}
type Transports struct {
	o                       TransportOptions
	normal, upload, webhook *http.Client
}

func NewTransports(o TransportOptions) *Transports {
	normal, upload := sharedOutboundClients()
	if o.HTTP != nil {
		c := *o.HTTP
		c.Timeout = 30 * time.Second
		normal = &c
	}
	if o.Upload != nil {
		c := *o.Upload
		c.Timeout = 120 * time.Second
		upload = &c
	}
	if o.SlackAPIBase == "" {
		o.SlackAPIBase = "https://slack.com/api"
	}
	if o.TelegramAPIBase == "" {
		o.TelegramAPIBase = "https://api.telegram.org"
	}
	if o.SMTPTLS != nil {
		o.SMTPTLS = o.SMTPTLS.Clone()
	}
	f := &Transports{o: o, normal: normal, upload: upload}
	if o.WebhookGuard != nil {
		f.webhook = o.WebhookGuard.NewClient()
		f.webhook.Timeout = 20 * time.Second
	}
	return f
}
func (f *Transports) Slack(token string) *SlackAdapter {
	return slackAt(token, f.o.SlackAPIBase, f.normal, f.upload)
}
func (f *Transports) Telegram(token string) *TelegramAdapter {
	return telegramAt(token, f.o.TelegramAPIBase, f.normal, f.upload)
}
func (f *Transports) Webhook(callback *string) *WebhookAdapter {
	if f.o.WebhookGuard == nil {
		return NewWebhookAdapter(callback)
	}
	var own *string
	if callback != nil && strings.TrimSpace(*callback) != "" {
		s := *callback
		own = &s
	}
	return &WebhookAdapter{own, f.o.WebhookGuard, f.webhook}
}
func (f *Transports) Gmail(from, password string) *GmailSender {
	if f.o.SMTPAddress == "" {
		return NewGmailSender(from, password)
	}
	host := f.o.SMTPHost
	if host == "" {
		host, _, _ = net.SplitHostPort(f.o.SMTPAddress)
	}
	config := f.o.SMTPTLS
	if config == nil {
		config = &tls.Config{MinVersion: tls.VersionTLS12}
	} else {
		config = config.Clone()
	}
	if config.ServerName == "" {
		config.ServerName = host
	}
	if config.MinVersion < tls.VersionTLS12 {
		config.MinVersion = tls.VersionTLS12
	}
	config.InsecureSkipVerify = false
	return gmailAt(from, password, f.o.SMTPAddress, host, config)
}

// BuildAdapter follows source improve_notify::build_adapter: fixed secret key,
// no enabled/presence-flag test, read failures/missing/empty token mean None.
// Callers own the lifetime of this synchronous secret read and outbound calls.
func (f *Transports) BuildAdapter(ctx context.Context, store secrets.SecretStore, integ channelmodel.Integration) Adapter {
	if integ.Channel != channelmodel.Slack && integ.Channel != channelmodel.Telegram || ctx.Err() != nil {
		return nil
	}
	token, ok, e := store.Get("chan-bot-" + integ.WorkspaceID + "-" + string(integ.Channel))
	if e != nil || !ok || token == "" || ctx.Err() != nil {
		slog.Debug("improve notifier: bot token missing", "workspace", integ.WorkspaceID, "channel", integ.Channel)
		return nil
	}
	if integ.Channel == channelmodel.Slack {
		return f.Slack(token)
	}
	return f.Telegram(token)
}

// Ready distinguishes a real host-constructed transport factory from its Go
// zero value at required dependency boundaries.
func (f *Transports) Ready() bool {
	return f != nil && f.normal != nil && f.upload != nil && f.o.SlackAPIBase != "" && f.o.TelegramAPIBase != ""
}
