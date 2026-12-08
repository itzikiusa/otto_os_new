package swarm

import (
	"context"
	"encoding/json"
	"strings"

	"otto/internal/chronotime"
	"otto/internal/sessionmodel"
	"otto/internal/swarmrepo"
)

const MaxOriginHops = 16

// ActingUser follows the source runtime-stamped origin chain. Errors reading a
// candidate do not turn an agent ID into a person. Most recent person-edited
// task/project/swarm prompt wins; otherwise the original person's work wins.
func ActingUser(ctx context.Context, repo *swarmrepo.Repository, swarm swarmrepo.Swarm, project *swarmrepo.SwarmProject, task *swarmrepo.SwarmTask) string {
	person := func(id string) bool {
		if id == "" {
			return false
		}
		exists, e := repo.UserExists(ctx, id)
		return e == nil && exists
	}
	var walked *string
	var walkedAt *chronotime.Time
	cur := task
	for hop := 0; hop < MaxOriginHops && cur != nil; hop++ {
		t := *cur
		cur = nil
		if edit, e := repo.PromptEdit(ctx, swarmrepo.PromptTask, t.ID); e == nil && edit != nil && person(edit.UserID) {
			v := edit.UserID
			walked = &v
			at := edit.At
			walkedAt = &at
			break
		}
		if person(t.CreatedBy) {
			v := t.CreatedBy
			walked = &v
			break
		}
		next := t.ParentTaskID
		if next == nil {
			var labels []json.RawMessage
			_ = json.Unmarshal(t.Labels, &labels)
			for _, raw := range labels {
				var label string
				if json.Unmarshal(raw, &label) == nil && strings.HasPrefix(label, "source-run:") {
					run, e := repo.GetRun(ctx, strings.TrimPrefix(label, "source-run:"))
					if e == nil {
						next = run.TaskID
					}
					break
				}
			}
		}
		if next != nil && *next != t.ID {
			if parent, e := repo.GetTask(ctx, *next); e == nil {
				cur = &parent
			}
		}
	}
	latestUser := walked
	latestAt := walkedAt
	scopes := []struct {
		scope swarmrepo.PromptScope
		id    string
	}{}
	if project != nil {
		scopes = append(scopes, struct {
			scope swarmrepo.PromptScope
			id    string
		}{swarmrepo.PromptProject, project.ID})
	}
	scopes = append(scopes, struct {
		scope swarmrepo.PromptScope
		id    string
	}{swarmrepo.PromptSwarm, swarm.ID})
	for _, scope := range scopes {
		edit, e := repo.PromptEdit(ctx, scope.scope, scope.id)
		if e != nil || edit == nil || latestAt != nil && latestAt.Compare(edit.At) >= 0 {
			continue
		}
		if person(edit.UserID) {
			who, at := edit.UserID, edit.At
			latestUser = &who
			latestAt = &at
		}
	}
	if latestAt != nil && latestUser != nil {
		return *latestUser
	}
	if walked != nil {
		return *walked
	}
	if project != nil && person(project.CreatedBy) {
		return project.CreatedBy
	}
	return swarm.CreatedBy
}

type TurnSession struct{ ReuseUser, Creator string }

func TurnSessionForActingUser(user string) TurnSession { return TurnSession{user, user} }
func ResolveTurnSession(ctx context.Context, repo *swarmrepo.Repository, swarm swarmrepo.Swarm, project *swarmrepo.SwarmProject, task *swarmrepo.SwarmTask) TurnSession {
	return TurnSessionForActingUser(ActingUser(ctx, repo, swarm, project, task))
}
func ReusableFor(session sessionmodel.Session, agent, user string) bool {
	if session.Kind != sessionmodel.Agent || session.Archived || session.Status == sessionmodel.Exited || session.CreatedBy != user {
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(session.Meta, &fields) != nil {
		return false
	}
	var id string
	return json.Unmarshal(fields["agent_id"], &id) == nil && string(fields["agent_id"]) != "null" && id == agent
}
