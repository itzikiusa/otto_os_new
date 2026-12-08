package sessiontranscripthttp

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

func TestHistoryDiskReadConfinedAndOwnerScoped(t *testing.T) {
	f := setup(t)
	root := filepath.Join(f.dir, "e2e-transcripts", "claude", "project")
	os.MkdirAll(root, 0700)
	p := filepath.Join(root, "provider-session.jsonl")
	os.WriteFile(p, []byte("{\"type\":\"user\",\"message\":{\"content\":\"history fixture\"}}\n"), 0600)
	f.repo.SetTranscriptPath(context.Background(), f.row.ID, p)
	base := "/api/v1/workspaces/" + f.row.WorkspaceID + "/history"
	for _, suffix := range []string{"/transcript", "/artifacts"} {
		w := f.get(t, "owner", base+suffix+"?path="+url.QueryEscape(p))
		if w.Code != 200 {
			t.Fatalf("owned %d %s", w.Code, w.Body.String())
		}
		w = f.get(t, "viewer", base+suffix+"?path="+url.QueryEscape(p))
		if w.Code != 403 || !strings.Contains(w.Body.String(), "not one of your sessions") {
			t.Fatalf("unowned %d %s", w.Code, w.Body.String())
		}
	}
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	os.WriteFile(outside, []byte("{}\n"), 0600)
	for _, p := range []string{outside, filepath.Join(root, "escape.jsonl")} {
		if strings.Contains(p, "escape") {
			os.Symlink(outside, p)
		}
		w := f.get(t, "root", base+"/transcript?path="+url.QueryEscape(p))
		if w.Code != 403 {
			t.Fatalf("outside %d %s", w.Code, w.Body.String())
		}
	}
	w := f.get(t, "root", base+"/transcript?path=relative.jsonl")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.get(t, "root", base+"/transcript?path="+url.QueryEscape(p)+"&before=bad")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "bad `before` cursor") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestHistoryPathGateUsesProviderIDBeforePathCapture(t *testing.T) {
	f := setup(t)
	workspaces.New(f.store).SetMember(context.Background(), f.row.WorkspaceID, f.users["owner"].ID, workspaces.Editor)
	id := "synthetic-native-id"
	f.repo.SetProviderSession(context.Background(), f.row.ID, id)
	p := filepath.Join(f.dir, "e2e-transcripts", "claude", "unrelated-project", id+".jsonl")
	os.MkdirAll(filepath.Dir(p), 0700)
	os.WriteFile(p, []byte("{\"type\":\"user\",\"message\":{\"content\":\"indexed own session\"}}\n"), 0600)
	w := f.get(t, "owner", "/api/v1/workspaces/"+f.row.WorkspaceID+"/history/transcript?path="+url.QueryEscape(p))
	var page transcript.Transcript
	json.Unmarshal(w.Body.Bytes(), &page)
	if w.Code != 200 || len(page.Turns) != 1 {
		t.Fatalf("provider id gate %d %s", w.Code, w.Body.String())
	}
}
