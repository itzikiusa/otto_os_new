package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/rooms/session/recap"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
	"otto/internal/workspaces"
)

func TestMountedRestoredRoomsExportUsesExactRC19AfterRestart(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("pinned Rooms RC.19 worker is Darwin arm64")
	}
	const installed = "/private/tmp/otto-git-rc6-lazy-wip-repack.405e2982/generated/active"
	const packageSHA = "3818e423435a61470bab1cdc3553577ff8cefcf8f6bd8c8fe7b5d90162c207c2"
	const archiveID = "613420fa-c844-4b11-898f-719754485279"
	const savedAt = "2025-05-01T10:00:00Z"
	const privateNote = "rooms-fixture-private-transcript-content"
	const privateTitle = "rooms-fixture-private-session-title"
	const privateQuery = "rooms-fixture-private-query"
	const fullRows = 161

	if version, ok := verifiedActiveFirstPartyVersion(installed, "rooms"); !ok || version != roomsArchiveVersion {
		t.Fatal("pinned Rooms package is unavailable")
	}
	pkg := filepath.Join(installed, "rooms", "versions", roomsArchiveVersion)
	for file, digest := range map[string]string{
		"otto-plugin.json": packageSHA, "otto-plugin-rooms-darwin-arm64": roomsArchiveWorkerSHA,
	} {
		if err := verifyCanonicalRegularDigest(filepath.Join(pkg, file), digest, firstPartyMaxBinaryBytes); err != nil {
			t.Fatal("installed Rooms artifact changed", file, err)
		}
	}

	var full bytes.Buffer
	chunk := strings.Repeat("QUJD", 4000)
	for seq := 1; seq <= fullRows; seq++ {
		body := fmt.Sprintf(`{"type":"terminal","data_base64":"%s"}`, chunk)
		if seq == 131 {
			body = fmt.Sprintf(`{"type":"gap","kind":"fixture","reason":%q}`, privateNote)
		}
		fmt.Fprintf(&full, "{\"seq\":%d,\"created_at\":%q,\"capture_epoch\":3,\"payload\":%s}\n", seq, savedAt, body)
	}
	const torn = `{"seq":162,"created_at":`
	source := append(bytes.Clone(full.Bytes()), torn...)
	var native []byte
	for _, arm := range []struct {
		name, root, enabled string
		wantWorker          int
	}{
		{"native", installed, "0", 0},
		{"installed", installed, "1", 1},
		{"unavailable", filepath.Join(t.TempDir(), "no-selection"), "1", 0},
	} {
		t.Run(arm.name, func(t *testing.T) {
			ctx := context.Background()
			f := integrated(t, func(_ *state.Store, o *BootOptions) {
				o.Secrets = secrets.NewFileStore(t.TempDir())
				o.Environment = append(o.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+arm.root,
					envRoomsArchiveIndex+"="+arm.enabled)
			})
			owner, ownerToken := seedAccount(t, f, "recap-reopen-owner", true)
			other, otherToken := seedAccount(t, f, "recap-reopen-root-nonowner", true)
			viewer, viewerToken := seedAccount(t, f, "recap-reopen-workspace-viewer", false)
			workspacesRepo := workspaces.New(f.store)
			ws, err := workspacesRepo.Create(ctx, "Saved Room qualification", t.TempDir(), owner.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := workspacesRepo.SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
				t.Fatal(err)
			}
			if err := f.app.grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); err != nil {
				t.Fatal(err)
			}
			prior, err := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{
				WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "fixture", Title: privateTitle,
				CWD: ws.RootPath, CreatedBy: owner.ID,
			})
			if err != nil {
				t.Fatal(err)
			}
			tokens := auth.New(f.store)
			share, _, err := tokens.IssueShareToken(ctx, owner.ID, prior.ID, auth.Viewer, 300, nil)
			if err != nil {
				t.Fatal(err)
			}
			orphanedManaged, _, err := tokens.IssueSessionAPIToken(ctx, owner.ID, prior.ID)
			if err != nil {
				t.Fatal(err)
			}
			mcp, err := tokens.IssueMCPToken(ctx, owner.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			impersonated, err := tokens.IssueImpersonationToken(ctx, other.ID, owner.ID, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			dir, err := ownedStateDirectory(ctx, f.store)
			if err != nil {
				t.Fatal(err)
			}
			archiveDir := filepath.Join(dir, "room-recaps", archiveID)
			if err := os.MkdirAll(filepath.Join(archiveDir, "images"), 0700); err != nil {
				t.Fatal(err)
			}
			metadata := recap.Metadata{ID: archiveID, OwnerID: owner.ID, RoomID: "closed-room", SessionID: prior.ID,
				SessionTitle: privateTitle, CreatedAt: savedAt, UpdatedAt: savedAt, Status: recap.Capturing,
				CaptureEpoch: 3, QuotaBytes: recap.Quota, SummaryStatus: recap.SummaryQueued}
			meta, err := json.Marshal(metadata)
			if err != nil {
				t.Fatal(err)
			}
			sourcePath := filepath.Join(archiveDir, "events.jsonl")
			metaPath := filepath.Join(archiveDir, "metadata.json")
			for path, data := range map[string][]byte{sourcePath: source, metaPath: meta} {
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}

			firstBoot := &savedRoomSpans{}
			checkMeta := func(m recap.Metadata) {
				t.Helper()
				if m.ID != archiveID || m.OwnerID != owner.ID || m.SessionID != prior.ID || m.SessionTitle != privateTitle ||
					m.Status != recap.Stopped ||
					m.CaptureEpoch != 4 || m.SummaryStatus != recap.SummaryError || m.SummaryError == nil ||
					*m.SummaryError != "Daemon restarted; generate the draft again" || m.UpdatedAt != savedAt {
					t.Fatalf("saved interrupted capture/summary restored incorrectly: %+v", m)
				}
			}
			list := call(t, telemetryrequest.Wrap(f.app.handler, func() telemetry.SpanSink { return firstBoot }),
				http.MethodGet, "/api/v1/room-recaps", "", ownerToken, nil)
			status(t, list, http.StatusOK)
			var summaries []recap.Metadata
			if err := json.Unmarshal(list.Body.Bytes(), &summaries); err != nil || len(summaries) != 1 {
				t.Fatal("ordinary recap list lost the fixture", err)
			}
			checkMeta(summaries[0])
			for _, span := range firstBoot.spans {
				if span.Name == "plugin.rooms.archive_index" {
					t.Fatal("listing unexpectedly built the recap journal index")
				}
			}
			f.app.Close()

			// Start a new mounted application on the same saved profile. Its
			// Room registry and archive index are both fresh. No PTY is started.
			restarted, err := newApplication(ctx, f.store, f.options)
			if err != nil {
				t.Fatal(err)
			}
			defer restarted.Close()
			// No live holder survived this test restart. Boot retires its
			// orphaned API token. A separate newly issued managed token must
			// authenticate and hit Rooms' owner-only boundary.
			managed, _, err := tokens.IssueSessionAPIToken(ctx, owner.ID, prior.ID)
			if err != nil {
				t.Fatal(err)
			}
			recognized, err := tokens.Authenticate(ctx, managed)
			if err != nil || recognized.ManagedSessionID == nil || *recognized.ManagedSessionID != prior.ID {
				t.Fatal("fresh managed fixture credential is invalid", err)
			}
			sink := &savedRoomSpans{}
			handler := telemetryrequest.Wrap(restarted.handler, func() telemetry.SpanSink { return sink })
			attempts := func() (all, accepted int) {
				for _, span := range sink.spans {
					if span.Name == "plugin.rooms.archive_index" {
						all++
						if span.Status == "ok" {
							accepted++
						}
					}
				}
				return all, accepted
			}
			base := "/api/v1/room-recaps/" + archiveID
			export := base + "/export"
			for _, route := range []string{base, export} {
				for _, credential := range []struct {
					name, token string
					want        int
				}{
					{"unauthenticated", "", http.StatusUnauthorized},
					{"orphaned-managed-at-restart", orphanedManaged, http.StatusUnauthorized},
					{"unrelated-root", otherToken, http.StatusForbidden},
					{"workspace-viewer", viewerToken, http.StatusForbidden},
					{"session-share", share, http.StatusForbidden},
					{"fresh-managed", managed, http.StatusForbidden},
					{"mcp", mcp, http.StatusForbidden},
					{"impersonated-owner", impersonated, http.StatusForbidden},
				} {
					w := call(t, handler, http.MethodGet, route, "", credential.token, nil)
					if w.Code != credential.want {
						t.Fatalf("%s %s: status %d, want %d", credential.name, route, w.Code, credential.want)
					}
					if bytes.Contains(w.Body.Bytes(), []byte(privateNote)) || bytes.Contains(w.Body.Bytes(), []byte(privateTitle)) {
						t.Fatalf("%s returned saved room data", credential.name)
					}
				}
			}
			if all, _ := attempts(); all != 0 {
				t.Fatal("nonowner attempted saved journal worker")
			}
			revision := call(t, handler, http.MethodGet, base+"/revision", "", ownerToken, nil)
			status(t, revision, http.StatusOK)
			var before recap.Revision
			if err := json.Unmarshal(revision.Body.Bytes(), &before); err != nil || before.EventsRevision == "" {
				t.Fatal("ordinary revision poll lacked the current saved stamp", err)
			}
			checkMeta(before.Metadata)
			if all, _ := attempts(); all != 0 {
				t.Fatal("metadata poll unexpectedly built the journal index")
			}

			exportSpanStart := len(sink.spans)
			w := call(t, handler, http.MethodGet, export+"?probe="+privateQuery, "", ownerToken, nil)
			exportSpanEnd := len(sink.spans)
			status(t, w, http.StatusOK)
			if w.Header().Get("Content-Type") != "application/x-ndjson" ||
				w.Header().Get("Content-Disposition") != "attachment; filename=room-recap.jsonl" ||
				w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("ordinary export headers changed", w.Header())
			}
			body := w.Body.Bytes()
			if !bytes.HasPrefix(body, full.Bytes()) {
				t.Fatal("export lost or rewrote complete retained rows")
			}
			var gap recap.Event
			tail := body[full.Len():]
			if bytes.Count(tail, []byte{'\n'}) != 1 || json.Unmarshal(tail, &gap) != nil ||
				gap.Seq != 162 || gap.CaptureEpoch != 4 || gap.CreatedAt != savedAt || gap.Payload.Kind() != "gap" ||
				!bytes.Contains(tail, []byte("archive_recovery")) {
				t.Fatal("export lost the single recovery event", string(tail))
			}
			if arm.name == "native" {
				native = bytes.Clone(body)
			} else if !bytes.Equal(native, body) {
				t.Fatal("mounted restored export bytes differ")
			}

			page := call(t, handler, http.MethodGet, base+"?after=160&limit=3", "", ownerToken, nil)
			status(t, page, http.StatusOK)
			var detail recap.Detail
			if err := json.Unmarshal(page.Body.Bytes(), &detail); err != nil ||
				len(detail.Events) != 2 || detail.Events[0].Seq != 161 ||
				!reflect.DeepEqual(detail.Events[1], gap) || detail.Metadata.LastSeq != 162 ||
				detail.NextCursor != nil {
				t.Fatal("warm detail disagreed with recovered export", err)
			}
			checkMeta(detail.Metadata)
			revAfter := call(t, handler, http.MethodGet, base+"/revision", "", ownerToken, nil)
			status(t, revAfter, http.StatusOK)
			var after recap.Revision
			if err := json.Unmarshal(revAfter.Body.Bytes(), &after); err != nil ||
				after.EventsRevision == before.EventsRevision || after.Metadata.LastSeq != detail.Metadata.LastSeq {
				t.Fatal("revision did not acknowledge recovered physical journal", err)
			}
			head := call(t, handler, http.MethodHead, export, "", ownerToken, nil)
			status(t, head, http.StatusOK)
			if head.Body.Len() != 0 {
				t.Fatal("HEAD unexpectedly exported private data")
			}
			for _, name := range []string{"Content-Type", "Content-Disposition", "Cache-Control"} {
				if head.Header().Get(name) != w.Header().Get(name) {
					t.Fatal("HEAD changed the ordinary export header", name)
				}
			}
			if total, got := attempts(); got != arm.wantWorker {
				var exportScope bool
				for _, span := range sink.spans[exportSpanStart:exportSpanEnd] {
					if span.Attributes["http.route"] == "/api/v1/room-recaps/{id}/export" {
						exportScope = true
						break
					}
				}
				t.Fatalf("successful installed cold worker spans = %d, want %d (total worker spans = %d, export request span present = %t)",
					got, arm.wantWorker, total, exportScope)
			}
			for _, span := range sink.spans {
				if span.Name != "plugin.rooms.archive_index" || span.Status != "ok" {
					continue
				}
				var parent bool
				for _, request := range sink.spans {
					if span.TraceID == request.TraceID && span.ParentSpanID != nil && *span.ParentSpanID == request.SpanID &&
						request.Attributes["http.route"] == "/api/v1/room-recaps/{id}/export" {
						parent = true
					}
				}
				if !parent || span.DurationMS <= 0 || len(span.Attributes) != 0 {
					t.Fatal("accepted worker must be scoped to the owner export request without data")
				}
			}

			wire, err := json.Marshal(sink.spans)
			if err != nil {
				t.Fatal(err)
			}
			for _, private := range []string{privateNote, privateTitle, privateQuery, archiveID, owner.ID, prior.ID,
				dir, ownerToken, otherToken, viewerToken, share, orphanedManaged, managed, mcp, impersonated} {
				if private == "" || bytes.Contains(wire, []byte(private)) {
					t.Fatal("serialized request or plugin spans included a private fixture value")
				}
			}

			saved, err := os.ReadFile(metaPath)
			if err != nil || json.Unmarshal(saved, &metadata) != nil || metadata.LastSeq != 162 {
				t.Fatal("reopened recovery did not persist its resulting metadata", err)
			}
			checkMeta(metadata)
			unchanged, err := os.ReadFile(sourcePath)
			if err != nil || !bytes.Equal(unchanged, source) {
				t.Fatal("export rewrote the interrupted source journal", err)
			}
		})
	}
}
