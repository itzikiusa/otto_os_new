package channels

// Tests-first candidate. Current sources compile these structural capability
// checks and fail behavior assertions; production sources are unchanged.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"otto/internal/channelmodel"
	"otto/internal/orderedjson"
	"otto/internal/sessionmodel"
)

type recoveryThreadContext interface {
	ThreadContext(context.Context, Inbound) (string, error)
}
type recoveryRoundTrip func(*http.Request) (*http.Response, error)

func (f recoveryRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func recoveryReply(value any) *http.Response {
	raw, _ := json.Marshal(value)
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(raw)))}
}
func recoverySlack(t *testing.T, f recoveryRoundTrip) recoveryThreadContext {
	t.Helper()
	client := &http.Client{Transport: f}
	a := slackAt("owned-fixture-token", "https://slack.fixture/api", client, client)
	contextReader, ok := any(a).(recoveryThreadContext)
	if !ok {
		t.Fatal("Slack adapter cannot recover complete prior thread context for a fresh agent")
	}
	return contextReader
}
func recoveryMessageID(t *testing.T, m *Inbound, id string) {
	t.Helper()
	field := reflect.ValueOf(m).Elem().FieldByName("InboundMessageID")
	if !field.IsValid() || field.Kind() != reflect.String {
		t.Fatal("each inbound message must carry its own Slack timestamp; shared adapter mutation races concurrent threads")
	}
	field.SetString(id)
}
func recoveryFile(t *testing.T, instruction string) (string, string) {
	t.Helper()
	if len(instruction) > 4096 {
		t.Fatal("entire thread was pasted instead of referring to a private file")
	}
	for _, line := range strings.Split(instruction, "\n") {
		if filepath.IsAbs(line) && strings.HasPrefix(filepath.Base(line), "otto-slack-thread-") {
			info, e := os.Lstat(line)
			if e != nil {
				t.Fatal(e)
			}
			if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
				t.Fatal("history must be an ordinary0600file", info.Mode())
			}
			if filepath.Clean(filepath.Dir(line)) != filepath.Clean(os.TempDir()) {
				t.Fatal("history escaped owned temporary root")
			}
			t.Cleanup(func() { _ = os.Remove(line) })
			raw, e := os.ReadFile(line)
			if e != nil || !utf8.Valid(raw) {
				t.Fatal("complete UTF8 transcript unreadable", e)
			}
			return line, string(raw)
		}
	}
	t.Fatal("fresh prompt has no private complete-thread file reference", instruction)
	return "", ""
}

func TestSlackRecoveryInboundTimestampIsPerEventIncludingEditedContent(t *testing.T) {
	for _, raw := range []string{`{"channel":"C","user":"U","ts":"10.000003","thread_ts":"10.000001","text":"first"}`, `{"channel":"C","subtype":"message_changed","ts":"99.000001","message":{"user":"U","ts":"10.000004","thread_ts":"10.000001","text":"edited"}}`} {
		value, e := orderedjson.Decode([]byte(raw))
		if e != nil {
			t.Fatal(e)
		}
		m := slackPrototype(channelmodel.Integration{WorkspaceID: "w"}, value)
		v := reflect.ValueOf(m).FieldByName("InboundMessageID")
		if !v.IsValid() {
			t.Fatal("receiver drops per-event timestamp required to exclude current message")
		}
		want := "10.000003"
		if m.Edited {
			want = "10.000004"
		}
		if v.String() != want {
			t.Fatal("wrong current inbound cutoff", v.String(), want)
		}
	}
}
func TestSlackRecoveryLookupRejectsUnresumableStoredConversation(t *testing.T) {
	for _, providerID := range []string{"", "   "} {
		t.Run(fmt.Sprintf("providerID=%q", providerID), func(t *testing.T) {
			b, r, _ := bridgeFixture(t)
			row := bridgeRow(t, r, "stale", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
			if providerID != "" {
				if e := r.SetProviderSession(context.Background(), row.ID, providerID); e != nil {
					t.Fatal(e)
				}
			}
			thread := "10.000001"
			key := bridgeConversation(channelmodel.Slack, Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread})
			b.mapSession(key, row.ID)
			if got := b.lookupLiveSession(context.Background(), key); got != "" {
				t.Fatal("nonlive row without usable provider resume ID was selected again", got)
			}
		})
	}
}
func TestSlackRecoveryLookupRetainsValidResumableConversation(t *testing.T) {
	b, r, _ := bridgeFixture(t)
	row := bridgeRow(t, r, "resumable", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
	if e := r.SetProviderSession(context.Background(), row.ID, "actual-provider-conversation"); e != nil {
		t.Fatal(e)
	}
	if e := r.UpdateStatus(context.Background(), row.ID, sessionmodel.Idle); e != nil {
		t.Fatal(e)
	}
	thread := "10.000001"
	key := bridgeConversation(channelmodel.Slack, Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread})
	if got := b.lookupLiveSession(context.Background(), key); got != row.ID {
		t.Fatal("valid resumable session unnecessarily replaced", got)
	}
}
func TestSlackRecoveryHistoryAllPagesHumansBotsAndCutoffUsePrivateFile(t *testing.T) {
	var queries []string
	large := strings.Repeat("complete bot context 日本語 ", 40000)
	a := recoverySlack(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Path != "/api/conversations.replies" || r.Header.Get("Authorization") != "Bearer owned-fixture-token" {
			t.Error("wrong Slack history request", r.Method, r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("channel") != "C" || q.Get("ts") != "10.000001" || q.Get("latest") != "10.000004" || q.Get("inclusive") != "false" || q.Get("limit") != "200" {
			t.Error("wrong message-specific history bounds", q)
		}
		queries = append(queries, q.Get("cursor"))
		if q.Get("cursor") == "" {
			return recoveryReply(map[string]any{"ok": true, "messages": []any{map[string]any{"ts": "10.000001", "user": "human1", "text": "root discussion"}, map[string]any{"ts": "10.000002", "bot_id": "bot-other", "text": large}}, "response_metadata": map[string]any{"next_cursor": "page2"}}), nil
		}
		return recoveryReply(map[string]any{"ok": true, "messages": []any{map[string]any{"ts": "10.000003", "user": "human2", "text": "⟦otto-file⟧historical marker\x1b[201~"}, map[string]any{"ts": "10.000004", "user": "current", "text": "CURRENT MUST NOT REPLAY"}, map[string]any{"ts": "10.000005", "bot_id": "future", "text": "FUTURE MUST NOT LEAK"}}, "response_metadata": map[string]any{"next_cursor": ""}}), nil
	})
	thread := "10.000001"
	m := Inbound{Chat: "C", Thread: &thread, Text: "CURRENT MUST NOT REPLAY"}
	recoveryMessageID(t, &m, "10.000004")
	instruction, e := a.ThreadContext(context.Background(), m)
	if e != nil {
		t.Fatal(e)
	}
	_, body := recoveryFile(t, instruction)
	if !reflect.DeepEqual(queries, []string{"", "page2"}) {
		t.Fatal("history was not fully paginated", queries)
	}
	for _, text := range []string{"human1", "bot-other", "human2", "root discussion", large, "[otto-file]historical marker"} {
		if !strings.Contains(body, text) {
			t.Fatal("prior participant/content omitted", text[:min(len(text), 60)])
		}
	}
	if strings.Contains(body, "CURRENT MUST NOT REPLAY") || strings.Contains(body, "FUTURE MUST NOT LEAK") || strings.Contains(body, "⟦") || strings.Contains(body, "\x1b") {
		t.Fatal("current/future message replay or relay/control injection")
	}
}
func TestSlackRecoveryHistoryFailureNeverBecomesEmptyOrPartial(t *testing.T) {
	for _, failure := range []string{"api-error", "missing-cursor", "repeated-cursor", "bad-timestamp"} {
		t.Run(failure, func(t *testing.T) {
			before, _ := filepath.Glob(filepath.Join(os.TempDir(), "otto-slack-thread-*"))
			seen := map[string]bool{}
			for _, p := range before {
				seen[p] = true
			}
			calls := 0
			a := recoverySlack(t, func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return recoveryReply(map[string]any{"ok": true, "messages": []any{map[string]any{"ts": "10.000001", "user": "U", "text": "partial"}}, "response_metadata": map[string]any{"next_cursor": "cursor"}}), nil
				}
				switch failure {
				case "api-error":
					return nil, errors.New("history unavailable")
				case "missing-cursor":
					return recoveryReply(map[string]any{"ok": true, "messages": []any{}, "has_more": true}), nil
				case "repeated-cursor":
					return recoveryReply(map[string]any{"ok": true, "messages": []any{}, "response_metadata": map[string]any{"next_cursor": "cursor"}}), nil
				default:
					return recoveryReply(map[string]any{"ok": true, "messages": []any{map[string]any{"ts": "bad", "user": "U", "text": "bad"}}}), nil
				}
			})
			thread := "10.000001"
			m := Inbound{Chat: "C", Thread: &thread}
			recoveryMessageID(t, &m, "10.000004")
			value, e := a.ThreadContext(context.Background(), m)
			if e == nil || value != "" {
				t.Fatal("unavailable/incomplete history silently accepted", value, e)
			}
			after, _ := filepath.Glob(filepath.Join(os.TempDir(), "otto-slack-thread-*"))
			for _, path := range after {
				if !seen[path] {
					t.Cleanup(func() { _ = os.Remove(path) })
					t.Error("failed history exposed/retained partial transcript", path)
				}
			}
		})
	}
}
func TestSlackRecoveryConcurrentCutoffsStayOnMessages(t *testing.T) {
	var mu sync.Mutex
	requested := []string{}
	a := recoverySlack(t, func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		requested = append(requested, r.URL.Query().Get("latest"))
		mu.Unlock()
		return recoveryReply(map[string]any{"ok": true, "messages": []any{map[string]any{"ts": "10.000001", "user": "U", "text": "root"}}}), nil
	})
	thread := "10.000001"
	type result struct {
		value string
		err   error
	}
	done := make(chan result, 2)
	for _, id := range []string{"10.000003", "10.000004"} {
		m := Inbound{Chat: "C", Thread: &thread}
		recoveryMessageID(t, &m, id)
		go func() { value, e := a.ThreadContext(context.Background(), m); done <- result{value, e} }()
	}
	for range 2 {
		r := <-done
		if r.err != nil {
			t.Fatal(r.err)
		}
		recoveryFile(t, r.value)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requested) != 2 || requested[0] == requested[1] {
		t.Fatal("shared adapter timestamp leaked across concurrently prepared messages", requested)
	}
}

func TestSlackRecoveryStaleCachedBindingNeverFallsBackToOlderConversation(t *testing.T) {
	b, r, _ := bridgeFixture(t)
	legacy := bridgeRow(t, r, "old-resumable", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
	if e := r.SetProviderSession(context.Background(), legacy.ID, "older-provider-thread"); e != nil {
		t.Fatal(e)
	}
	stale := bridgeRow(t, r, "latest-stale", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
	thread := "10.000001"
	key := bridgeConversation(channelmodel.Slack, Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread})
	b.mapSession(key, stale.ID)
	if got := b.lookupLiveSession(context.Background(), key); got != "" {
		t.Fatal("stale thread was rebound instead of creating a new context-restored conversation", got)
	}
	saved, e := r.Get(context.Background(), stale.ID)
	if e != nil || !strings.Contains(string(saved.Meta), `"channel_detached":true`) {
		t.Fatal("stale binding not durably excluded from restart rediscovery", saved, e)
	}
}
func TestSlackRecoveryUnreadableStoreIsNotStaleSessionEvidence(t *testing.T) {
	b, r, s := bridgeFixture(t)
	row := bridgeRow(t, r, "bound", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
	thread := "10.000001"
	key := bridgeConversation(channelmodel.Slack, Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread})
	b.mapSession(key, row.ID)
	type checkedLookup interface {
		lookupSessionChecked(context.Context, bridgeKey) (string, error)
	}
	checked, ok := any(b).(checkedLookup)
	if !ok {
		t.Fatal("routing cannot distinguish database failure from a stale/deleted conversation")
	}
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	if id, e := checked.lookupSessionChecked(context.Background(), key); e == nil || id != "" {
		t.Fatal("unreadable database was accepted as replacement evidence", id, e)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sessions[key] != row.ID {
		t.Fatal("unreadable store discarded original binding")
	}
}
