package workflows

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/reportdelivery"
	"otto/internal/secrets"
	"strings"
	"sync"
	"testing"
)

func TestWorkflowResultActualSharedChatAndGuardedWebhookRedaction(t *testing.T) {
	for _, failChat := range []bool{false, true} {
		t.Run(map[bool]string{false: "delivered", true: "chat-failure-still-webhook"}[failChat], func(t *testing.T) {
			s, store, _, _ := workflowService(t)
			var mu sync.Mutex
			sequence := []string{}
			uploaded := ""
			webhookFile, webhookName := "", ""
			var base string
			guard, peer, _ := workflowHTTPPeer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/chat.postMessage":
					var body map[string]any
					json.NewDecoder(r.Body).Decode(&body)
					if body["channel"] != "C-final" || body["thread_ts"] != "thread-final" || r.Header.Get("Authorization") != "Bearer actual-private-token" {
						t.Error(body, r.Header)
					}
					if strings.Contains(body["text"].(string), "a.b@example.com") {
						t.Error(body)
					}
					mu.Lock()
					sequence = append(sequence, "chat")
					mu.Unlock()
					if failChat {
						w.WriteHeader(503)
					} else {
						io.WriteString(w, `{"ok":true,"ts":"1"}`)
					}
				case "/files.getUploadURLExternal":
					r.ParseForm()
					if r.Form.Get("filename") != "final-output.md" {
						t.Error(r.Form)
					}
					json.NewEncoder(w).Encode(map[string]any{"ok": true, "file_id": "F", "upload_url": base + "/upload"})
				case "/upload":
					raw, e := io.ReadAll(r.Body)
					if e != nil {
						t.Error(e)
					}
					mu.Lock()
					uploaded = string(raw)
					sequence = append(sequence, "attachment")
					mu.Unlock()
					w.WriteHeader(200)
				case "/files.completeUploadExternal":
					io.Copy(io.Discard, r.Body)
					io.WriteString(w, `{"ok":true}`)
				case "/selected-hook":
					var body map[string]any
					json.NewDecoder(r.Body).Decode(&body)
					kind, _ := body["kind"].(string)
					mu.Lock()
					sequence = append(sequence, "webhook-"+kind)
					if kind == "file" {
						raw, e := base64.StdEncoding.DecodeString(body["content_base64"].(string))
						if e != nil {
							t.Error(e)
						}
						webhookFile = string(raw)
						webhookName, _ = body["filename"].(string)
					}
					mu.Unlock()
					w.WriteHeader(204)
				default:
					t.Error("unexpected destination", r.URL.Path)
					w.WriteHeader(404)
				}
			})
			base = peer.URL
			credentials := &workflowCountedDeliverySecrets{SecretStore: secrets.NewFileStore(t.TempDir())}
			if e := credentials.Put("chan-bot-w-slack", "actual-private-token"); e != nil {
				t.Fatal(e)
			}
			transports := channels.NewTransports(channels.TransportOptions{SlackAPIBase: base, HTTP: peer.Client(), Upload: peer.Client(), WebhookGuard: guard})
			host := &WorkflowChannelHost{Integrations: channelsrepo.NewIntegrationsRepo(store.db), Secrets: credentials, Transports: transports}
			if e := host.Integrations.Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Slack, Enabled: false}); e != nil {
				t.Fatal(e)
			}
			delivery, e := reportdelivery.New(context.Background(), reportdelivery.Options{Store: store.db, Secrets: credentials, Transports: transports})
			if e != nil {
				t.Fatal(e)
			}
			defer delivery.Close()
			options := s.o
			options.Channels = host
			options.Delivery = delivery
			owned, e := NewService(options)
			if e != nil {
				t.Fatal(e)
			}
			defer owned.Close()
			input := json.RawMessage(`{"channel":"slack","chat":"old","thread":"old-thread","origin_workspace_id":"foreign-never-borrow","result_chat":"C-final","result_thread":"thread-final","result_webhook":"http://private.fixture.test/selected-hook","callback_url":"http://private.fixture.test/must-not-use"}`)
			final := append([]byte("actual answer Bearer abcdef123456\n"), 0xff)
			owned.deliverWorkflowResult(context.Background(), Workflow{WorkspaceID: "w", Name: "Result a.b@example.com details"}, []NodeRunState{{NodeID: "x", Status: NodeSuccess, Output: json.RawMessage(`{"reply":"generated summary must not replace final output"}`)}}, RunSuccess, nil, input, final)
			mu.Lock()
			defer mu.Unlock()
			expected := "actual answer Bearer [redacted]\n�"
			if webhookName != "final-output.md" || webhookFile != expected {
				t.Fatal(webhookName, webhookFile)
			}
			if !failChat {
				if strings.Join(sequence, ",") != "chat,attachment,webhook-reply,webhook-file" || uploaded != expected || credentials.reads.Load() != 2 {
					t.Fatal(sequence, uploaded, credentials.reads.Load())
				}
			} else if strings.Join(sequence, ",") != "chat,webhook-reply,webhook-file" || uploaded != "" || credentials.reads.Load() != 1 {
				t.Fatal(sequence, uploaded, credentials.reads.Load())
			}
		})
	}
}
