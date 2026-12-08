package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"otto/internal/productrepo"
	"testing"
)

func TestIndependentProductSwarmEventMetadataPreservesSourceOrder(t *testing.T) {
	for _, kind := range []string{"to-swarm", "discover"} {
		t.Run(kind, func(t *testing.T) {
			f := newSwarmHostFixture(t)
			b := f.base
			p := f.options.Product
			if e := bindProductSwarm(p, f.runtime); e != nil {
				t.Fatal(e)
			}
			story, e := p.repo.CreateStory(b.ctx, productrepo.NewStory{WorkspaceID: b.session.WorkspaceID, SourceKind: "draft", SourceKey: "ORDER", Title: "Source event order", CreatedBy: b.owner.ID})
			if e != nil {
				t.Fatal(e)
			}
			if _, e = p.repo.AddVersion(b.ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "plan", BodyMD: "## Task 1: Stored source plan\nRead", CreatedBy: b.owner.ID}); e != nil {
				t.Fatal(e)
			}
			h := dispatchProduct(http.NotFoundHandler(), p)
			response := usageHostRequest(h, "POST", "/api/v1/product/stories/"+story.ID+"/"+kind, "{}", b.token)
			status(t, response, 200)
			var out struct {
				Swarm struct {
					ID string `json:"id"`
				} `json:"swarm"`
				Project struct {
					ID string `json:"id"`
				} `json:"project"`
				Run struct {
					ID string `json:"id"`
				} `json:"run"`
			}
			if e = json.Unmarshal(response.Body.Bytes(), &out); e != nil {
				t.Fatal(e)
			}
			section := "plan"
			want := fmt.Sprintf(`{"swarm_id":%q,"project_id":%q}`, out.Swarm.ID, out.Project.ID)
			if kind == "discover" {
				section = "discovery"
				want = fmt.Sprintf(`{"swarm_id":%q,"project_id":%q,"run_id":%q}`, out.Swarm.ID, out.Project.ID, out.Run.ID)
			}
			rows, e := p.repo.ListEvents(b.ctx, story.ID, &section)
			if e != nil || len(rows) != 1 {
				t.Fatal(rows, e)
			}
			if rows[0].MetaJSON == nil || *rows[0].MetaJSON != want {
				t.Fatalf("persisted source meta_json got %v want %s", rows[0].MetaJSON, want)
			}
			if b.manager.LiveCount() != 0 {
				t.Fatal("independent private source fixture started provider")
			}
		})
	}
}
