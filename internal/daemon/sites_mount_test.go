package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/design/site"
	"otto/internal/designhall"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

func TestIntegratedSitesActualLocalExportAndPreview(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	owner, token := seedAccount(t, f, "actual-site-mount-owner", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Mounted Sites", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	saved, e := f.app.designHall.service.CreateArtifact(context.Background(), designhall.CreateInput{WorkspaceID: ws.ID, Format: "otto-site", Title: "Actual mounted Site", Content: []byte(`{"type":"otto-site","version":1,"title":"Actual mounted Site","pages":[{"id":"home","sections":[{"id":"hero","block":"hero/centered","props":{"headline":"Actual mounted Site headline"}}]}]}`), CreatedBy: owner.ID, Author: designhall.UserAuthor(owner.ID), Meta: json.RawMessage(`{}`), Validate: true})
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/design/artifacts/" + saved.Artifact.ID
	status(t, call(t, f.app.handler, "GET", base+"/preview", "", "", nil), 401)
	exported := call(t, f.app.handler, "POST", base+"/export", `{"target":"local"}`, token, nil)
	status(t, exported, 200)
	var published site.SiteLocalResponse
	if e = json.Unmarshal(exported.Body.Bytes(), &published); e != nil {
		t.Fatal(e)
	}
	if published.Publish.VersionID != saved.Version.ID {
		t.Fatal(exported.Body.String())
	}
	preview := call(t, f.app.handler, "GET", published.URL, "", token, nil)
	status(t, preview, 200)
	if !strings.Contains(preview.Body.String(), "Actual mounted Site headline") || preview.Header().Get("Content-Security-Policy") != site.PreviewCSP {
		t.Fatal(preview.Header(), preview.Body.String())
	}
	status(t, call(t, f.app.handler, "GET", base+"/publishes", "", token, nil), 200)
}
