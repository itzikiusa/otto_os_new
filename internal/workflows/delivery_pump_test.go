package workflows

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/secrets"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

type workflowCountedDeliverySecrets struct {
	secrets.SecretStore
	reads atomic.Int32
}

func (s *workflowCountedDeliverySecrets) Get(key string) (string, bool, error) {
	s.reads.Add(1)
	return s.SecretStore.Get(key)
}
func TestWorkflowProgressActualOrderedRedactedFilesAndOneCredentialRead(t *testing.T) {
	s, store, _, _ := workflowService(t)
	var mu sync.Mutex
	seen := []string{}
	uploaded := ""
	var base string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat.postMessage":
			var body struct {
				Channel, Text string
				Thread        string `json:"thread_ts"`
			}
			if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
				t.Error(e)
			}
			if body.Channel != "C-source" || body.Thread != "169.1" || r.Header.Get("Authorization") != "Bearer actual-private-token" {
				t.Error(body, r.Header)
			}
			mu.Lock()
			seen = append(seen, body.Text)
			mu.Unlock()
			io.WriteString(w, `{"ok":true,"ts":"1"}`)
		case "/files.getUploadURLExternal":
			io.Copy(io.Discard, r.Body)
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "file_id": "F", "upload_url": base + "/upload"})
		case "/upload":
			raw, e := io.ReadAll(r.Body)
			if e != nil {
				t.Error(e)
			}
			mu.Lock()
			uploaded = string(raw)
			seen = append(seen, "file")
			mu.Unlock()
			w.WriteHeader(200)
		case "/files.completeUploadExternal":
			io.Copy(io.Discard, r.Body)
			io.WriteString(w, `{"ok":true}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer peer.Close()
	base = peer.URL
	credentials := &workflowCountedDeliverySecrets{SecretStore: secrets.NewFileStore(t.TempDir())}
	if e := credentials.Put("chan-bot-w-slack", "actual-private-token"); e != nil {
		t.Fatal(e)
	}
	host := &WorkflowChannelHost{Integrations: channelsrepo.NewIntegrationsRepo(store.db), Secrets: credentials, Transports: channels.NewTransports(channels.TransportOptions{SlackAPIBase: base, HTTP: peer.Client(), Upload: peer.Client()})}
	if e := host.Integrations.Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Slack, Enabled: false, ChannelID: "unused-default"}); e != nil {
		t.Fatal(e)
	}
	thread := "169.1"
	pump := newWorkflowProgress(context.Background(), host, &WorkflowChatTarget{WorkspaceID: "w", Channel: channelmodel.Slack, Chat: "C-source", Thread: &thread})
	files := CreateRunContext(t.TempDir(), "run")
	original := "Bearer abcdef123456\n" + strings.Repeat("界", 400000)
	if !files.WriteNamed("step1.md", original) {
		t.Fatal("private context write")
	}
	pump.Post("first a.b@example.com")
	pump.PostStepFile(files, "step1")
	pump.Post("last")
	pump.Close()
	pump.Post("too late")
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 || seen[0] != "first [redacted]" || seen[1] != "file" || seen[2] != "last" || credentials.reads.Load() != 1 {
		t.Fatal(seen, credentials.reads.Load())
	}
	suffix := "\n… [truncated for chat — the full file is in the run's context directory]"
	if !utf8.ValidString(uploaded) || strings.Contains(uploaded, "abcdef123456") || !strings.HasPrefix(uploaded, "Bearer [redacted]\n") || !strings.HasSuffix(uploaded, suffix) || len(uploaded) > 1024*1024+len(suffix) {
		t.Fatal(len(uploaded), uploaded[:min(60, len(uploaded))])
	}
	body, e := os.ReadFile(*files.StepMDPath("step1"))
	if e != nil || string(body) != original {
		t.Fatal("source context file changed", e)
	}
	_ = s
}
func TestWorkflowProgressActualCloseJoinsCanceledSend(t *testing.T) {
	_, store, _, _ := workflowService(t)
	entered, exited := make(chan struct{}), make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(entered)
		<-r.Context().Done()
		close(exited)
	}))
	defer peer.Close()
	credentials := secrets.NewFileStore(t.TempDir())
	if e := credentials.Put("chan-bot-w-slack", "owned"); e != nil {
		t.Fatal(e)
	}
	host := &WorkflowChannelHost{Integrations: channelsrepo.NewIntegrationsRepo(store.db), Secrets: credentials, Transports: channels.NewTransports(channels.TransportOptions{SlackAPIBase: peer.URL, HTTP: peer.Client()})}
	if e := host.Integrations.Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Slack, Enabled: true}); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pump := newWorkflowProgress(ctx, host, &WorkflowChatTarget{WorkspaceID: "w", Channel: channelmodel.Slack, Chat: "C"})
	pump.Post("owned send")
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("private send not entered")
	}
	cancel()
	pump.Close()
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("actual outbound send remained after pump join")
	}
}
