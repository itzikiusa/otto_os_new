package reportdelivery

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/chronotime"
	"otto/internal/netguard"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func ptr[T any](v T) *T { return &v }
func fixture(t *testing.T, transports *channels.Transports) (*Service, Options, *channelsrepo.IntegrationsRepo, *channelsrepo.EmailSendersRepo) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	must(t, e)
	t.Cleanup(func() { s.Close() })
	_, e = s.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','private',?,'2026-01-01T00:00:00Z')`, t.TempDir())
	must(t, e)
	_, e = s.Writer.Exec(`INSERT INTO users(id,username,password_hash,created_at) VALUES('owner','private','none','2026-01-01T00:00:00Z')`)
	must(t, e)
	if transports == nil {
		transports = channels.NewTransports(channels.TransportOptions{})
	}
	o := Options{Store: s, Secrets: secrets.NewFileStore(t.TempDir()), Transports: transports}
	service, e := New(context.Background(), o)
	must(t, e)
	t.Cleanup(service.Close)
	return service, o, channelsrepo.NewIntegrationsRepo(s), channelsrepo.NewEmailSendersRepo(s)
}
func TestSourceDestinationNoneUnknownAndRequiredDependencies(t *testing.T) {
	s, o, _, _ := fixture(t, nil)
	for i := 0; i < 5; i++ {
		bad := o
		switch i {
		case 0:
			bad.Store = nil
		case 1:
			bad.Secrets = nil
		case 2:
			var cache *secrets.Cache
			bad.Secrets = cache
		case 3:
			bad.Transports = nil
		case 4:
			bad.Transports = &channels.Transports{}
		}
		if service, e := New(context.Background(), bad); e == nil || service != nil {
			t.Fatal("missing actual dependency", i)
		}
	}
	o.Store.Close()
	for _, dest := range []json.RawMessage{nil, []byte(`null`), []byte(`{}`), []byte(`[]`), []byte(`"webhook"`), []byte(`{"type":"none"}`)} {
		v := s.Deliver(context.Background(), "ws", nil, "name", dest, "summary", "report")
		if v.Delivered || v.Error != nil {
			t.Fatal(v)
		}
	}
	for _, kind := range []string{"", "other"} {
		v := s.Deliver(context.Background(), "ws", nil, "name", []byte(`{"type":"`+kind+`"}`), "s", "r")
		if v.Delivered || v.Error == nil || *v.Error != "unknown destination type '"+kind+"'" {
			t.Fatal(v)
		}
	}
}
func TestSourceChannelActualReportDeliveryRedactsBothMessageAndAttachment(t *testing.T) {
	var mu sync.Mutex
	seenBody, seenFile := "", ""
	var base string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat.postMessage":
			var m map[string]any
			_ = json.NewDecoder(r.Body).Decode(&m)
			if m["channel"] != "destination-chat" || r.Header.Get("Authorization") != "Bearer synthetic-bot" {
				t.Error(m, r.Header)
			}
			mu.Lock()
			seenBody, _ = m["text"].(string)
			mu.Unlock()
			io.WriteString(w, `{"ok":true,"ts":"1"}`)
		case "/files.getUploadURLExternal":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "file_id": "F", "upload_url": base + "/upload"})
		case "/upload":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			seenFile = string(b)
			mu.Unlock()
			w.WriteHeader(200)
		case "/files.completeUploadExternal":
			io.WriteString(w, `{"ok":true}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	base = server.URL
	transports := channels.NewTransports(channels.TransportOptions{SlackAPIBase: base, HTTP: server.Client(), Upload: server.Client()})
	s, o, integrations, _ := fixture(t, transports)
	must(t, integrations.Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "ws", Channel: channelmodel.Slack, Enabled: false, ChannelID: "default-chat"}))
	must(t, o.Secrets.Put("chan-bot-ws-slack", "synthetic-bot"))
	v := s.Deliver(context.Background(), "ws", ptr("owner"), "private report", []byte(`{"type":"slack","chat_id":"destination-chat"}`), "mail a.b@example.com", "Bearer abcdef123456\nDB_PASSWORD=short")
	if !v.Delivered || v.Error != nil {
		t.Fatal(v)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Contains(seenBody, "a.b@example.com") || !strings.Contains(seenBody, "[redacted]") || strings.Contains(seenFile, "abcdef123456") || !strings.Contains(seenFile, "[redacted]") || !strings.Contains(seenFile, "DB_PASSWORD=short") {
		t.Fatal("source redaction boundary", seenBody, seenFile)
	}
}

type privateResolver struct{}

func (privateResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
}
func TestSourceWebhookPartialSuccessAndMissingURL(t *testing.T) {
	var mu sync.Mutex
	payloads := []map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v map[string]any
		_ = json.NewDecoder(r.Body).Decode(&v)
		mu.Lock()
		payloads = append(payloads, v)
		n := len(payloads)
		mu.Unlock()
		if n == 2 {
			w.WriteHeader(503)
		} else {
			w.WriteHeader(204)
		}
	}))
	defer server.Close()
	guard := &netguard.Guard{Resolver: privateResolver{}, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	s, _, _, _ := fixture(t, channels.NewTransports(channels.TransportOptions{WebhookGuard: guard}))
	for _, dest := range []string{`{"type":"webhook"}`, `{"type":"webhook","url":"   "}`} {
		v := s.Deliver(context.Background(), "ws", nil, "name", []byte(dest), "s", "r")
		if v.Delivered || v.Error == nil || *v.Error != "invalid: webhook destination is missing 'url'" {
			t.Fatal(v)
		}
	}
	v := s.Deliver(context.Background(), "ws", nil, "name", []byte(`{"type":"webhook","url":"http://private-fixture.example/callback"}`), "summary", "report a.b@example.com")
	if !v.Delivered || v.Error == nil || !strings.Contains(*v.Error, "message sent but attachment upload failed:") {
		t.Fatal(v)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(payloads) != 2 || payloads[0]["kind"] != "reply" || payloads[1]["filename"] != "report.md" {
		t.Fatal(payloads)
	}
	b, e := base64.StdEncoding.DecodeString(payloads[1]["content_base64"].(string))
	must(t, e)
	if strings.Contains(string(b), "a.b@example.com") || !strings.Contains(string(b), "[redacted]") {
		t.Fatal(string(b))
	}
}
func TestSourceChannelAndEmailPreconditionsUseActualMetadataAndSecretStore(t *testing.T) {
	s, o, integrations, email := fixture(t, nil)
	ctx := context.Background()
	check := func(dest string, owner *string, want string) {
		t.Helper()
		v := s.Deliver(ctx, "ws", owner, "n", []byte(dest), "s", "r")
		if v.Delivered || v.Error == nil || *v.Error != want {
			t.Fatal(v, want)
		}
	}
	check(`{"type":"telegram"}`, nil, "no telegram integration configured for the workspace")
	must(t, integrations.Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: "ws", Channel: channelmodel.Telegram}))
	check(`{"type":"telegram"}`, nil, "no destination chat configured")
	check(`{"type":"telegram","chat_id":"chat"}`, nil, "channel send failed (bot token missing or API error)")
	check(`{"type":"email"}`, nil, "email destination is missing 'to'")
	check(`{"type":"email","to":"dest@example.invalid"}`, nil, "no owner to resolve a verified email sender")
	check(`{"type":"email","to":"dest@example.invalid"}`, ptr("owner"), "no verified email sender for the owner")
	must(t, email.Upsert(ctx, "owner", "me@gmail.com", "opaque-reference"))
	check(`{"type":"email","to":"dest@example.invalid"}`, ptr("owner"), "no verified email sender for the owner")
	must(t, email.SetVerified(ctx, "owner", chronotime.Now()))
	check(`{"type":"email","to":"dest@example.invalid"}`, ptr("owner"), "email app password unavailable in keychain")
	must(t, o.Secrets.Put("opaque-reference", "synthetic-app-password"))
	v := s.Deliver(ctx, "ws", ptr("owner"), "n", []byte(`{"type":"email","to":"not-an-email"}`), "s", "r")
	if v.Delivered || v.Error == nil || !strings.Contains(*v.Error, "invalid recipient address 'not-an-email'") {
		t.Fatal(v)
	}
}
func TestDeliveryCloseCancelsAndJoinsActualRequestBeforeBorrowedState(t *testing.T) {
	started := make(chan struct{})
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(done)
	}))
	defer server.Close()
	s, o, integrations, _ := fixture(t, channels.NewTransports(channels.TransportOptions{SlackAPIBase: server.URL, HTTP: server.Client(), Upload: server.Client()}))
	must(t, integrations.Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "ws", Channel: channelmodel.Slack, ChannelID: "private"}))
	must(t, o.Secrets.Put("chan-bot-ws-slack", "synthetic"))
	finished := make(chan Result, 1)
	go func() {
		finished <- s.Deliver(context.Background(), "ws", nil, "name", []byte(`{"type":"slack"}`), "summary", "report")
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request never started")
	}
	s.Close()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("accepted request outlived close")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("server did not see cancellation")
	}
	var one int
	must(t, o.Store.Reader.QueryRow("SELECT 1").Scan(&one))
	v := s.Deliver(context.Background(), "ws", nil, "n", []byte(`{"type":"none"}`), "s", "r")
	if v.Error == nil || !strings.Contains(*v.Error, "closed") {
		t.Fatal(v)
	}
}
func TestSourceWriteReportPreservesOrdinarySymlinkParentSemantics(t *testing.T) {
	s, _, _, _ := fixture(t, nil)
	root := t.TempDir()
	physical := filepath.Join(root, "physical", "deep")
	must(t, os.MkdirAll(physical, 0700))
	link := filepath.Join(root, "link")
	must(t, os.Symlink(physical, link))
	path := link + "/../reports/private.md"
	must(t, s.WriteReport(context.Background(), path, "# report"))
	b, e := os.ReadFile(filepath.Join(root, "physical", "reports", "private.md"))
	must(t, e)
	if string(b) != "# report" {
		t.Fatal(string(b))
	}
	if _, e := os.Stat(filepath.Join(root, "reports")); !os.IsNotExist(e) {
		t.Fatal("parent cleaned away symlink semantics", e)
	}
}
