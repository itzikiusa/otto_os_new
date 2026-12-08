// Package productswarm implements the Product→Swarm bridge without making
// Product depend on the Swarm runtime that already borrows Product.
package productswarm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/product"
	"otto/internal/productrepo"
	swruntime "otto/internal/swarm/runtime"
	"otto/internal/swarmrepo"
	"strings"
)

type Service struct {
	host       *swruntime.Host
	product    *product.Service
	repo       *productrepo.Repository
	swarms     *swarmrepo.Repository
	roles      *access.RoleChecker
	bus        *events.Bus
	home, data string
	seeder     *product.TaskSeeder
}

func New(host *swruntime.Host, service *product.Service) (*Service, error) {
	b := host.Bindings()
	if host == nil || b.Store == nil || b.Events == nil || !b.Products.UsesStore(b.Store) || !b.Repository.UsesStore(b.Store) || service == nil || !service.UsesRepository(b.Products) || host.ProductTaskSeeder() == nil {
		return nil, errors.New("Product Swarm requires the actual same Product/Swarm host, store, planner and events")
	}
	return &Service{host: host, product: service, repo: b.Products, swarms: b.Repository, roles: access.NewRoleChecker(b.Store), bus: b.Events, home: b.Home, data: b.DataDir, seeder: host.ProductTaskSeeder()}, nil
}
func (s *Service) UsesRepository(repo *productrepo.Repository) bool {
	return s != nil && s.repo == repo
}
func (s *Service) UsesService(service *product.Service) bool { return s != nil && s.product == service }

type Request struct{ SwarmID, Name *string }
type ToSwarmResponse struct {
	Swarm   swarmrepo.Swarm        `json:"swarm"`
	Project swarmrepo.SwarmProject `json:"project"`
	Tasks   []swarmrepo.SwarmTask  `json:"tasks"`
	Created bool                   `json:"created"`
}
type DiscoverResponse struct {
	Run     productrepo.DiscoveryRun `json:"run"`
	Swarm   swarmrepo.Swarm          `json:"swarm"`
	Project swarmrepo.SwarmProject   `json:"project"`
	Tasks   []swarmrepo.SwarmTask    `json:"tasks"`
}
type DiscoverySummary struct {
	Run           productrepo.DiscoveryRun `json:"run"`
	DerivedStatus string                   `json:"derived_status"`
	TaskCount     int64                    `json:"task_count"`
	DoneCount     int64                    `json:"done_count"`
}
type DiscoveryDetail struct {
	Run           productrepo.DiscoveryRun `json:"run"`
	DerivedStatus string                   `json:"derived_status"`
	Tasks         []swarmrepo.SwarmTask    `json:"tasks"`
	TaskSummaries [][2]any                 `json:"task_summaries"`
	Messages      []swarmrepo.SwarmMessage `json:"messages"`
}

func (s *Service) story(ctx context.Context, user identity.User, id string, role auth.Role) (productrepo.ProductStory, error) {
	v, e := s.repo.GetStory(ctx, id)
	if e != nil {
		return v, e
	}
	return v, s.roles.Check(ctx, user, v.WorkspaceID, role)
}
func (s *Service) resolveSwarm(ctx context.Context, ws, user string, requested *string) (swarmrepo.Swarm, error) {
	if requested != nil {
		v, e := s.swarms.GetSwarm(ctx, *requested)
		if e != nil {
			return v, e
		}
		if v.WorkspaceID != ws {
			return swarmrepo.Swarm{}, core.Error{Kind: core.NotFound, Detail: "swarm not found in workspace"}
		}
		return v, nil
	}
	rows, e := s.swarms.ListSwarms(ctx, ws)
	if e != nil {
		return swarmrepo.Swarm{}, e
	}
	if len(rows) > 0 {
		return rows[0], nil
	}
	return s.swarms.CreateSwarm(ctx, swarmrepo.NewSwarm{WorkspaceID: ws, Name: "Default Swarm", Description: "Auto-created for Product → Swarm", Config: json.RawMessage(`{}`), CreatedBy: user})
}
func (s *Service) goal(ctx context.Context, story productrepo.ProductStory) string {
	v, e := s.product.BestContentVersion(ctx, story.ID)
	if e == nil && v != nil && strings.TrimSpace(v.BodyMD) != "" {
		return v.BodyMD
	}
	return story.Title
}
func (s *Service) expand(path *string) *string {
	if path == nil {
		return nil
	}
	value := s.seeder.ExpandPath(*path)
	return &value
}
func (s *Service) existing(ctx context.Context, p swarmrepo.SwarmProject) (ToSwarmResponse, error) {
	sw, e := s.swarms.GetSwarm(ctx, p.SwarmID)
	if e != nil {
		return ToSwarmResponse{}, e
	}
	tasks, e := s.swarms.ListTasks(ctx, p.ID)
	return ToSwarmResponse{sw, p, tasks, false}, e
}
func (s *Service) ToSwarm(ctx context.Context, user identity.User, id string, req Request) (ToSwarmResponse, error) {
	zero := ToSwarmResponse{}
	story, e := s.story(ctx, user, id, auth.Editor)
	if e != nil {
		return zero, e
	}
	if p, e := s.swarms.ProjectForStory(ctx, story.ID); e == nil && p != nil {
		return s.existing(ctx, *p)
	}
	sw, e := s.resolveSwarm(ctx, story.WorkspaceID, user.ID, req.SwarmID)
	if e != nil {
		return zero, e
	}
	goal := s.goal(ctx, story)
	name := story.Title
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		name = *req.Name
	}
	projects, _ := s.swarms.ListProjects(ctx, sw.ID)
	p, e := s.swarms.CreateProject(ctx, swarmrepo.NewProject{SwarmID: sw.ID, WorkspaceID: story.WorkspaceID, Name: name, Description: "From Product story " + story.SourceKey, RepoPath: s.expand(story.CWD), GoalMD: &goal, StoryID: &story.ID, OrderIdx: int64(len(projects)), CreatedBy: user.ID})
	if e != nil {
		var ce core.Error
		if errors.As(e, &ce) && ce.Kind == core.Conflict {
			if old, err := s.swarms.ProjectForStory(ctx, story.ID); err == nil && old != nil {
				return s.existing(ctx, *old)
			}
			return zero, core.Error{Kind: core.Conflict, Detail: "a swarm project is already linked to this story"}
		}
		return zero, e
	}
	tasks := s.seeder.SeedTasks(ctx, p, user.ID, goal)
	metaValue := orderedjson.New()
	metaValue.Set("swarm_id", sw.ID)
	metaValue.Set("project_id", p.ID)
	meta, _ := orderedjson.Marshal(metaValue)
	m := string(meta)
	_, _ = s.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "plan", Kind: "sent_to_swarm", Summary: fmt.Sprintf("Sent to swarm “%s” as project “%s” (%d task(s))", sw.Name, p.Name, len(tasks)), ActorID: &user.ID, MetaJSON: &m})
	return ToSwarmResponse{sw, p, tasks, true}, nil
}
func (s *Service) Discover(ctx context.Context, user identity.User, id string, req Request) (DiscoverResponse, error) {
	zero := DiscoverResponse{}
	story, e := s.story(ctx, user, id, auth.Editor)
	if e != nil {
		return zero, e
	}
	sw, e := s.resolveSwarm(ctx, story.WorkspaceID, user.ID, req.SwarmID)
	if e != nil {
		return zero, e
	}
	atts, _ := s.repo.ListAttachmentsForStory(ctx, story.ID)
	brief := s.brief(ctx, story, atts)
	runs, _ := s.repo.ListDiscoveryRunsForStory(ctx, story.ID)
	name := fmt.Sprintf("Discovery: %s (run %d)", story.Title, len(runs)+1)
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		name = *req.Name
	}
	projects, _ := s.swarms.ListProjects(ctx, sw.ID)
	p, e := s.swarms.CreateProject(ctx, swarmrepo.NewProject{SwarmID: sw.ID, WorkspaceID: story.WorkspaceID, Name: name, Description: "Discovery for Product story " + story.SourceKey, RepoPath: s.expand(story.CWD), GoalMD: &brief, OrderIdx: int64(len(projects)), CreatedBy: user.ID})
	if e != nil {
		return zero, e
	}
	tasks := s.seeder.SeedDiscoveryTasks(ctx, p, user.ID, brief)
	run, e := s.repo.CreateDiscoveryRun(ctx, productrepo.NewDiscoveryRun{StoryID: story.ID, WorkspaceID: story.WorkspaceID, SwarmID: sw.ID, ProjectID: p.ID, BriefMD: brief, CreatedBy: user.ID})
	if e != nil {
		return zero, e
	}
	metaValue := orderedjson.New()
	metaValue.Set("swarm_id", sw.ID)
	metaValue.Set("project_id", p.ID)
	metaValue.Set("run_id", run.ID)
	meta, _ := orderedjson.Marshal(metaValue)
	m := string(meta)
	_, _ = s.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "discovery", Kind: "discovery_started", Summary: fmt.Sprintf("Started discovery on swarm “%s” as project “%s” (%d task(s))", sw.Name, p.Name, len(tasks)), ActorID: &user.ID, MetaJSON: &m})
	if _, e = s.host.Activate(ctx, story.WorkspaceID, sw.ID, swruntime.ActivateUserStart); e != nil {
		return zero, e
	}
	sw, e = s.swarms.GetSwarm(ctx, sw.ID)
	if e != nil {
		return zero, e
	}
	return DiscoverResponse{run, sw, p, tasks}, nil
}
func (s *Service) List(ctx context.Context, user identity.User, id string) ([]DiscoverySummary, error) {
	story, e := s.story(ctx, user, id, auth.Viewer)
	if e != nil {
		return nil, e
	}
	runs, e := s.repo.ListDiscoveryRunsForStory(ctx, story.ID)
	if e != nil {
		return nil, e
	}
	out := []DiscoverySummary{}
	for _, r := range runs {
		tasks, _ := s.swarms.ListTasks(ctx, r.ProjectID)
		var done int64
		for _, t := range tasks {
			if t.Status == "done" {
				done++
			}
		}
		out = append(out, DiscoverySummary{r, product.DerivedDiscoveryStatus(tasks, r.Status), int64(len(tasks)), done})
	}
	return out, nil
}
func (s *Service) Get(ctx context.Context, user identity.User, id string) (DiscoveryDetail, error) {
	zero := DiscoveryDetail{}
	run, e := s.repo.GetDiscoveryRun(ctx, id)
	if e != nil {
		return zero, e
	}
	if run == nil {
		return zero, core.Error{Kind: core.NotFound, Detail: "discovery run " + id}
	}
	if e = s.roles.Check(ctx, user, run.WorkspaceID, auth.Viewer); e != nil {
		return zero, e
	}
	tasks, _ := s.swarms.ListTasks(ctx, run.ProjectID)
	if tasks == nil {
		tasks = []swarmrepo.SwarmTask{}
	}
	runs, _ := s.swarms.ListRunsLite(ctx, swarmrepo.RunFilter{SwarmID: &run.SwarmID, ProjectID: &run.ProjectID})
	summaries := [][2]any{}
	for _, task := range tasks {
		var summary *string
		for _, r := range runs {
			if r.TaskID != nil && *r.TaskID == task.ID {
				summary = r.Summary
				break
			}
		}
		summaries = append(summaries, [2]any{task.ID, summary})
	}
	board, _ := s.swarms.ListBoard(ctx, run.SwarmID, &run.ProjectID, nil, 200)
	messages := []swarmrepo.SwarmMessage{}
	for _, m := range board {
		if m.Kind == "discovery" {
			messages = append(messages, m)
		}
	}
	return DiscoveryDetail{*run, product.DerivedDiscoveryStatus(tasks, run.Status), tasks, summaries, messages}, nil
}
