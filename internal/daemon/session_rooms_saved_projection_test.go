package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/rooms/session/recap"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
)

type savedRoomSpans struct{ spans []telemetry.SpanRecord }

func (s *savedRoomSpans) Enabled() bool                 { return true }
func (s *savedRoomSpans) Record(v telemetry.SpanRecord) { s.spans = append(s.spans, v) }

func TestMountedSavedRoomRecapUsesExactRC19Index(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("pinned Rooms RC.19 worker is Darwin arm64")
	}
	const active = "/private/tmp/otto-git-rc6-lazy-wip-repack.405e2982/generated/active"
	const version = "v0.9.5-rc.19"
	const pkgSHA = "3818e423435a61470bab1cdc3553577ff8cefcf8f6bd8c8fe7b5d90162c207c2"
	const workerSHA = "9e11bfc1b529684e2c7f875a50bb491dd75316b2ade84d9524c5b10243ae0b8f"
	if verified, ok := verifiedActiveFirstPartyVersion(active, "rooms"); !ok || verified != version {
		t.Fatal("pinned selected Rooms package is unavailable")
	}
	pkg := filepath.Join(active, "rooms", "versions", version)
	for name, want := range map[string]string{
		"otto-plugin.json": pkgSHA, "otto-plugin-rooms-darwin-arm64": workerSHA,
	} {
		if err := verifyCanonicalRegularDigest(filepath.Join(pkg, name), want, firstPartyMaxBinaryBytes); err != nil {
			t.Fatal("pinned artifact changed", name, err)
		}
	}

	const id = "c82bc1f1-56c6-4db5-8ee7-fa2bde96b9ad"
	const timeText = "2025-05-01T10:00:00Z"
	const completeRows = 161
	var journal bytes.Buffer
	base64 := strings.Repeat("QUJD", 16000/4)
	for i := 1; i <= completeRows; i++ {
		payload := fmt.Sprintf(`{"type":"terminal","data_base64":"%s"}`, base64)
		if i == 131 {
			payload = `{"type":"gap","kind":"terminal","reason":"fixture row addressed by typed parser"}`
		}
		fmt.Fprintf(&journal, "{\"seq\":%d,\"created_at\":%q,\"capture_epoch\":2,\"payload\":%s}\n", i, timeText, payload)
	}
	journal.WriteString(`{"seq":162,"created_at":`)
	wantJournal := sha256.Sum256(journal.Bytes())
	var native [][]byte
	for _, arm := range []struct {
		name, selection, enable string
		want                    int
	}{
		{"baseline", active, "0", 0},
		{"selected", active, "1", 1},
		{"missing", filepath.Join(t.TempDir(), "absent"), "1", 0},
	} {
		t.Run(arm.name, func(t *testing.T) {
			f := integrated(t, func(_ *state.Store, o *BootOptions) {
				o.Secrets = secrets.NewFileStore(t.TempDir())
				o.Environment = append(o.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+arm.selection,
					"OTTO_ENABLE_INSTALLED_ROOMS_ARCHIVE_INDEX="+arm.enable)
			})
			ctx := context.Background()
			owner, ownerToken := seedAccount(t, f, "saved-room-owner", true)
			other, otherToken := seedAccount(t, f, "saved-room-outsider", false)
			if err := f.app.grants.SetGrants(ctx, other.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); err != nil {
				t.Fatal(err)
			}
			data, err := ownedStateDirectory(ctx, f.store)
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(data, "room-recaps", id)
			if err := os.MkdirAll(filepath.Join(dir, "images"), 0700); err != nil {
				t.Fatal(err)
			}
			saved := recap.Metadata{ID: id, OwnerID: owner.ID, RoomID: "saved-room", SessionID: "saved-session",
				SessionTitle: "Saved fixture", CreatedAt: timeText, UpdatedAt: timeText, Status: recap.Stopped,
				CaptureEpoch: 2, QuotaBytes: recap.Quota, SummaryStatus: recap.SummaryIdle}
			encoded, err := json.Marshal(saved)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "events.jsonl")
			for file, data := range map[string][]byte{path: journal.Bytes(), filepath.Join(dir, "metadata.json"): encoded} {
				if err := os.WriteFile(file, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			sink := &savedRoomSpans{}
			handler := telemetryrequest.Wrap(f.app.handler, func() telemetry.SpanSink { return sink })
			indexSpans := func(successOnly bool) int {
				n := 0
				for _, span := range sink.spans {
					if span.Name == "plugin.rooms.archive_index" && (!successOnly || span.Status == "ok") {
						n++
					}
				}
				return n
			}
			base := "/api/v1/room-recaps/" + id
			status(t, call(t, handler, http.MethodGet, base, "", "", nil), http.StatusUnauthorized)
			status(t, call(t, handler, http.MethodGet, base, "", otherToken, nil), http.StatusForbidden)
			if indexSpans(false) != 0 {
				t.Fatal("an unauthorized request reached the worker")
			}
			expected := [][]uint64{{1, 2, 3, 4, 5}, {129, 130, 131, 132, 133}, {160, 161, 162}}
			for index, suffix := range []string{"?after=0&limit=5", "?after=128&limit=5", "?after=159&limit=5"} {
				w := call(t, handler, http.MethodGet, base+suffix, "", ownerToken, nil)
				status(t, w, http.StatusOK)
				var detail recap.Detail
				if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil ||
					detail.Metadata.OwnerID != owner.ID || detail.Metadata.LastSeq != 162 ||
					len(detail.Events) != len(expected[index]) {
					t.Fatal("saved Rooms projection changed", err)
				}
				for i, event := range detail.Events {
					if event.Seq != expected[index][i] {
						t.Fatalf("event %d: got seq %d", i, event.Seq)
					}
				}
				if index == 0 && (detail.NextCursor == nil || *detail.NextCursor != 5) {
					t.Fatal("the initial owner page cursor changed")
				}
				if index == 1 && (detail.Events[2].Payload.Kind() != "gap" || detail.NextCursor == nil ||
					*detail.NextCursor != 133) {
					t.Fatal("typed row or sparse page cursor changed")
				}
				if index == 2 && (detail.NextCursor != nil || detail.Events[2].Payload.Kind() != "gap" ||
					!bytes.Contains(w.Body.Bytes(), []byte("archive_recovery"))) {
					t.Fatal("retained torn suffix did not yield one final recovery event")
				}
				comparable := bytes.ReplaceAll(w.Body.Bytes(), []byte(`"owner_id":"`+owner.ID+`"`),
					[]byte(`"owner_id":"synthetic-owner"`))
				if arm.name == "baseline" {
					native = append(native, comparable)
				} else if !bytes.Equal(native[index], comparable) {
					t.Fatal("installed projection changed ordinary HTTP bytes after normalizing fixture owner")
				}
			}
			if got := indexSpans(true); got != arm.want {
				t.Fatalf("successful selected worker indexes = %d, want %d", got, arm.want)
			}
			for _, span := range sink.spans {
				if span.Name != "plugin.rooms.archive_index" || span.Status != "ok" {
					continue
				}
				var parent bool
				for _, route := range sink.spans {
					if span.TraceID == route.TraceID && span.ParentSpanID != nil && *span.ParentSpanID == route.SpanID &&
						route.Attributes["http.route"] == "/api/v1/room-recaps/{id}" {
						parent = true
					}
				}
				if !parent || len(span.Attributes) != 0 || span.DurationMS <= 0 {
					t.Fatal("worker trace loses the ordinary request parent or leaks archive inputs")
				}
			}
			unchanged, err := os.ReadFile(path)
			if err != nil || sha256.Sum256(unchanged) != wantJournal {
				t.Fatal("saved recap journal was rewritten", err)
			}
		})
	}
}
