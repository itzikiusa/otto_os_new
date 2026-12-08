package personalagents

import (
	"context"
	"otto/internal/assistantdocs"
	"otto/internal/personalagentsrepo"
	"otto/internal/workspacehttp"
	"strings"
)

func (e *Engine) ensureWorkspace(ctx context.Context, a personalagentsrepo.PersonalAgent) (string, error) {
	dir, err := e.AgentDirectory(a)
	if err != nil {
		return "", err
	}
	if err = assistantdocs.SeedMemory(dir, SeedNotes(a.Name)); err != nil {
		return "", err
	}
	identity := RenderIdentity(a) + RenderRooms(e.roomBriefs(ctx, a))
	autonomy, err := e.repo.Autonomy(ctx, a.ID)
	if err != nil {
		autonomy = personalagentsrepo.AgentAutonomy{}
	}
	var specialists []Specialist
	if autonomy.Primary {
		specialists = e.specialists(ctx, a)
	}
	identity += RenderAutonomy(autonomy, specialists)
	_, _, _ = e.o.Contexts.Provision(ctx, workspacehttp.ContextConfig{ExtraContextMD: identity, IncludeMemory: false}, dir, a.Provider, nil)
	return dir, nil
}
func (e *Engine) specialists(ctx context.Context, a personalagentsrepo.PersonalAgent) []Specialist {
	agents, err := e.repo.ListByWorkspace(ctx, a.WorkspaceID)
	if err != nil {
		return nil
	}
	out := []Specialist{}
	for _, other := range agents {
		if other.ID == a.ID || !other.Enabled {
			continue
		}
		about := "specialist agent"
		for _, line := range strings.Split(other.SoulMD, "\n") {
			s := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#"))
			if s != "" {
				about = string([]rune(s)[:min(160, len([]rune(s)))])
				break
			}
		}
		out = append(out, Specialist{other.Name, about})
	}
	return out
}
func (e *Engine) roomBriefs(ctx context.Context, a personalagentsrepo.PersonalAgent) []RoomBrief {
	rooms, err := e.rooms.ListForAgent(ctx, a.ID)
	if err != nil || len(rooms) == 0 {
		return nil
	}
	members, _ := e.rooms.MembersByWorkspace(ctx, a.WorkspaceID)
	agents, _ := e.repo.ListByWorkspace(ctx, a.WorkspaceID)
	names := map[string]string{}
	for _, a := range agents {
		names[a.ID] = a.Name
	}
	out := make([]RoomBrief, 0, len(rooms))
	for _, r := range rooms {
		others := []string{}
		for _, id := range members[r.ID] {
			if name, ok := names[id]; ok && id != a.ID {
				others = append(others, name)
			}
		}
		out = append(out, RoomBrief{ID: r.ID, Name: r.Name, Others: others})
	}
	return out
}
