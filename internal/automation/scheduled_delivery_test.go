package automation

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/reportdelivery"
	"otto/internal/secrets"
	"strings"
	"sync/atomic"
	"testing"
)

// The runner result is concrete and locally persisted; only the outbound server
// is a private protocol fixture. No process or commercial agent is started.
func TestScheduledDeliveryPersistsRealEffectsAndSourceNotices(t *testing.T) {
	for _, mode := range []string{"ok", "attachment", "send"} {
		t.Run(mode, func(t *testing.T) {
			s, o := scheduledServiceFixture(t)
			var sends atomic.Int64
			var base string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/chat.postMessage":
					sends.Add(1)
					if mode == "send" {
						io.WriteString(w, `{"ok":false,"error":"private failure"}`)
					} else {
						io.WriteString(w, `{"ok":true,"ts":"1"}`)
					}
				case "/files.getUploadURLExternal":
					if mode == "attachment" {
						io.WriteString(w, `{"ok":false,"error":"private attachment"}`)
					} else {
						json.NewEncoder(w).Encode(map[string]any{"ok": true, "file_id": "F", "upload_url": base + "/upload"})
					}
				case "/upload":
					io.Copy(io.Discard, r.Body)
				case "/files.completeUploadExternal":
					io.WriteString(w, `{"ok":true}`)
				default:
					t.Error(r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			base = server.URL
			authority := secrets.NewFileStore(t.TempDir())
			must(t, authority.Put("chan-bot-ws-slack", "synthetic-bot"))
			delivery, e := reportdelivery.New(context.Background(), reportdelivery.Options{Store: o.Tasks.store, Secrets: authority, Transports: channels.NewTransports(channels.TransportOptions{SlackAPIBase: base, HTTP: server.Client(), Upload: server.Client()})})
			must(t, e)
			defer delivery.Close()
			s.o.Delivery = delivery
			must(t, channelsrepo.NewIntegrationsRepo(o.Tasks.store).Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "ws", Channel: channelmodel.Slack, ChannelID: "private-chat"}))
			task := serviceTask(t, o.Tasks)
			task.Destination = json.RawMessage(`{"type":"slack"}`)
			task.NotifyOnChange = true
			must(t, s.preflight(task))
			run, e := o.Tasks.AdmitRun(context.Background(), task, "manual")
			must(t, e)
			body := "# Summary\nPrivate result\n"
			s.finishResult(task, run.ID, "manual", servedFor(task), executionResult{Report: &body, Attempts: 1})
			row, e := o.Tasks.GetRun(context.Background(), run.ID)
			must(t, e)
			if row.Status != "ok" || row.Error != nil || row.ReportPath == nil || row.SkippedDelivery || sends.Load() != 1 {
				t.Fatal(row, sends.Load())
			}
			if row.Delivered != (mode != "send") || (row.DeliveryError != nil) != (mode != "ok") {
				t.Fatal(row)
			}
			var count int
			must(t, o.Tasks.store.Reader.QueryRow(`SELECT COUNT(*) FROM notifications`).Scan(&count))
			if mode == "send" {
				if count != 1 {
					t.Fatal("missing real failure notice", count)
				}
				var title string
				must(t, o.Tasks.store.Reader.QueryRow(`SELECT title FROM notifications`).Scan(&title))
				if !strings.Contains(title, "couldn’t deliver its report") {
					t.Fatal(title)
				}
			} else if count != 0 {
				t.Fatal("attachment already delivered, no failure notice", count)
			}
			if mode == "ok" {
				again, e := o.Tasks.AdmitRun(context.Background(), task, "manual")
				must(t, e)
				s.finishResult(task, again.ID, "manual", servedFor(task), executionResult{Report: &body, Attempts: 1})
				repeat, e := o.Tasks.GetRun(context.Background(), again.ID)
				must(t, e)
				if !repeat.SkippedDelivery || repeat.Delivered || repeat.DeliveryError != nil || sends.Load() != 1 {
					t.Fatal(repeat, sends.Load())
				}
			}
		})
	}
}
func TestScheduledDeliveryRejectsForeignStoreBeforeAdmission(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	other, _ := scheduledFixture(t)
	delivery, e := reportdelivery.New(context.Background(), reportdelivery.Options{Store: other.store, Secrets: secrets.NewFileStore(t.TempDir()), Transports: channels.NewTransports(channels.TransportOptions{})})
	must(t, e)
	defer delivery.Close()
	o.Delivery = delivery
	if service, e := NewScheduledService(context.Background(), o); e == nil {
		service.Close()
		t.Fatal("foreign state delivery accepted")
	}
	task := serviceTask(t, o.Tasks)
	task.Destination = []byte(`{"type":"slack"}`)
	if e := s.preflight(task); e == nil {
		t.Fatal("missing concrete delivery accepted")
	}
}
