package channelshttp

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"strings"
	"testing"
	"time"
)

func TestPublicChannelWebhookGuardBodyOrderAndUnavailableRoot(t *testing.T) {
	_, s, ss := channelHTTPFixture(t)
	h, e := NewPublic(PublicOptions{Lifecycle: context.Background(), Store: s, Secrets: ss, Transports: channels.NewTransports(channels.TransportOptions{})})
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	call := func(body, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/webhooks/w", strings.NewReader(body))
		r.Header.Set("X-Otto-Webhook-Key", key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := call("{", ""); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call(strings.Repeat("x", 2*1024*1024+1), ""); w.Code != 413 {
		t.Fatal("raw extraction order", w.Code, w.Body.String())
	}
	if e := channelsrepo.NewIntegrationsRepo(s).Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Webhook, Enabled: true}); e != nil {
		t.Fatal(e)
	}
	if e := ss.Put("chan-bot-w-webhook", "fixture"); e != nil {
		t.Fatal(e)
	}
	if w := call("{", "fixture"); w.Code != 400 || !strings.Contains(w.Body.String(), "invalid JSON body:") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call(`{"text":"  "}`, "fixture"); w.Code != 400 || !strings.Contains(w.Body.String(), "must not be empty") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call(`{"text":"fixture"}`, "fixture"); w.Code != 503 || !strings.Contains(w.Body.String(), "no root user yet") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestPublicWebhookActualBridgeAcknowledgementIsolationAndSharedBusyAdmission(t *testing.T) {
	_, s, ss := channelHTTPFixture(t)
	ctx := context.Background()
	m := sessionmanager.New(sessionsrepo.New(s), nil, meta.NewRegistry(nil, meta.Host{}), sessionmanager.Options{Home: t.TempDir(), DataDir: t.TempDir()})
	home, data := t.TempDir(), t.TempDir()
	mirror, e := channels.NewMirror(channels.MirrorOptions{Manager: m, Lifecycle: ctx, Home: &home, DataDir: &data, TempRoots: []string{}})
	if e != nil {
		t.Fatal(e)
	}
	health := channels.NewListenerHealth()
	bridge, e := channels.NewBridge(ctx, channels.BridgeOptions{Store: s, Manager: m, Mirror: mirror, RootUserID: "root", Health: health, Admission: channels.NewInboundAdmission()})
	if e != nil {
		t.Fatal(e)
	}
	p, e := NewPublic(PublicOptions{Lifecycle: ctx, Store: s, Secrets: ss, Bridge: bridge, Transports: channels.NewTransports(channels.TransportOptions{})})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		p.Close()
		bridge.Close()
		if e := mirror.Close(ctx); e != nil {
			t.Error(e)
		}
		if _, e := m.ShutdownAll(ctx); e != nil {
			t.Error(e)
		}
	})
	if e := channelsrepo.NewIntegrationsRepo(s).Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Webhook, Enabled: true, AllowedUsers: "allowed"}); e != nil {
		t.Fatal(e)
	}
	if e := ss.Put("chan-bot-w-webhook", "fixture"); e != nil {
		t.Fatal(e)
	}
	call := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/webhooks/w", strings.NewReader(body))
		r.Header.Set("X-Otto-Webhook-Key", "fixture")
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		return w
	}
	// Dispatch is real, but the source allow-list rejects this synthetic sender
	// before Create/PTY. No fake manager, provider process or callback is used.
	w := call(`{"text":" fixture ","conversation":" conv ","user":"stranger"}`)
	if w.Code != 202 || w.Body.String() != `{"accepted":true,"conversation":" conv "}` {
		t.Fatal(w.Code, w.Body.String())
	}
	// Observe actual work completion through the shared per-conversation
	// admission count; webhook integrations have no listener-health entry.
	waitHeld := []channels.Admission{}
	for range 7 {
		a := bridge.Admission().Admit("webhook:w", " conv ", nil)
		if a.Kind != channels.AdmissionWork {
			t.Fatal(a.Kind)
		}
		waitHeld = append(waitHeld, a)
	}
	deadline := time.Now().Add(time.Second)
	for {
		probe := bridge.Admission().Admit("webhook:w", " conv ", nil)
		ready := probe.Kind == channels.AdmissionWork
		probe.Close()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("bridge task did not release source admission")
		}
		time.Sleep(time.Millisecond)
	}
	for _, a := range waitHeld {
		a.Close()
	}
	a, b := call(`{"text":"fixture"}`), call(`{"text":"fixture"}`)
	if a.Code != 202 || b.Code != 202 {
		t.Fatal(a.Code, b.Code)
	}
	var av, bv struct {
		Conversation string `json:"conversation"`
	}
	json.Unmarshal(a.Body.Bytes(), &av)
	json.Unmarshal(b.Body.Bytes(), &bv)
	if av.Conversation == bv.Conversation || !strings.HasPrefix(av.Conversation, "wh-") {
		t.Fatal(av, bv)
	}
	if _, e := uuid.Parse(strings.TrimPrefix(av.Conversation, "wh-")); e != nil {
		t.Fatal(av, e)
	}
	held := []channels.Admission{}
	for range 8 {
		a := bridge.Admission().Admit("webhook:w", "busy", nil)
		if a.Kind != channels.AdmissionWork {
			t.Fatal(a.Kind)
		}
		held = append(held, a)
	}
	defer func() {
		for _, a := range held {
			a.Close()
		}
	}()
	w = call(`{"text":"fixture","conversation":"busy","user":"stranger"}`)
	if w.Code != 429 || !strings.Contains(w.Body.String(), "Inbound message queue is full; retry later") {
		t.Fatal(w.Code, w.Body.String())
	}
	var count int
	if e := s.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions").Scan(&count); e != nil || count != 0 {
		t.Fatal("unexpected provider session", count, e)
	}
}
