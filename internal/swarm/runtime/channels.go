package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"otto/internal/channels"
	"otto/internal/core"
	"otto/internal/swarmrepo"
	"otto/internal/textutil"
)

// Origin identifies the source channel or webhook callback for project replies.
type Origin struct {
	Channel, Chat string
	Thread        *string
}
type GoalSpec struct {
	Title, Description      string
	Metric, Comparator      *string
	TargetValue, BlockValue *float64
	VerifyCmd               *string
	MaxRetries              *int64
	Blocking                *bool
}
type LaunchOpts struct {
	Goal           string
	Name, RepoPath *string
	Goals          []GoalSpec
	Origin         *Origin
	Start          bool
	CreatedBy      string
}

// Launch persists the source project/goals before admitting the actual planner
// continuation. The continuation belongs to Host, independently of the request;
// Close cancels and joins it before borrowed repositories or runners can close.
func (h *Host) Launch(parent context.Context, row swarmrepo.Swarm, opts LaunchOpts) (string, error) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return "", e
	}
	defer release()
	name := "Channel task"
	if opts.Name != nil {
		name = *opts.Name
	} else if opts.Goal != "" {
		first, _, newline := strings.Cut(opts.Goal, "\n")
		if newline {
			first = strings.TrimSuffix(first, "\r")
		}
		name = textutil.PrefixChars(first, 80)
	}
	project, e := h.options.Repository.CreateProject(ctx, swarmrepo.NewProject{SwarmID: row.ID, WorkspaceID: row.WorkspaceID, Name: name, Description: "Launched via channel/webhook", RepoPath: opts.RepoPath, GoalMD: &opts.Goal, CreatedBy: opts.CreatedBy})
	if e != nil {
		return "", e
	}
	if origin := opts.Origin; origin != nil {
		_, _ = h.options.Repository.UpdateProject(ctx, project.ID, swarmrepo.ProjectPatch{OriginChannel: valuePointer(valuePointer(origin.Channel)), OriginChat: valuePointer(valuePointer(origin.Chat)), OriginThread: &origin.Thread})
	}
	for i, g := range opts.Goals {
		if strings.TrimSpace(g.Title) == "" {
			continue
		}
		retries := int64(3)
		if g.MaxRetries != nil {
			retries = *g.MaxRetries
		}
		blocking := true
		if g.Blocking != nil {
			blocking = *g.Blocking
		}
		_, _ = h.options.Repository.CreateGoal(ctx, swarmrepo.NewGoal{SwarmID: row.ID, WorkspaceID: row.WorkspaceID, ProjectID: &project.ID, Kind: "explicit", Title: g.Title, Description: g.Description, Metric: g.Metric, Comparator: g.Comparator, TargetValue: g.TargetValue, BlockValue: g.BlockValue, VerifyCmd: g.VerifyCmd, MaxRetries: retries, Blocking: blocking, OrderIdx: int64(i), CreatedBy: opts.CreatedBy})
	}
	work, done, e := h.admitOperation(h.ctx)
	if e != nil {
		return project.ID, nil
	}
	creator, goal, start := opts.CreatedBy, opts.Goal, opts.Start
	go func() {
		defer done()
		// Source captures the pre-origin-update project; don't reload it here and
		// introduce a new outbound refusal notification absent in the source.
		h.SeedTasks(work, project, creator, goal)
		if !start {
			return
		}
		if _, e := h.Activate(work, row.WorkspaceID, row.ID, ActivateChannel); e != nil {
			why := "it could not be started (" + e.Error() + ")"
			var problem core.Error
			if errors.As(e, &problem) && problem.Kind == core.Conflict {
				why = problem.Detail
			}
			h.NotifyOrigin(work, project, "Tasks were added, but the swarm was not started: "+why+".")
		}
	}()
	return project.ID, nil
}

// ChannelTrigger is the concrete Bridge consumer; it borrows the same Host.
type ChannelTrigger struct{ host *Host }

var _ channels.ChannelSwarmTrigger = (*ChannelTrigger)(nil)

func NewChannelTrigger(host *Host) *ChannelTrigger { return &ChannelTrigger{host: host} }
func (t *ChannelTrigger) TryLaunch(parent context.Context, in channels.ChannelTriggerInput) *channels.ChannelTriggerAck {
	if t == nil || t.host == nil {
		return nil
	}
	h := t.host
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return nil
	}
	defer release()
	triggers, e := h.options.Repository.FindTriggers(ctx, in.WorkspaceID, in.Channel)
	if e != nil {
		return nil
	}
	for _, trigger := range triggers {
		chat := strings.TrimSpace(trigger.MatchChat)
		if chat != "" && chat != in.Chat {
			continue
		}
		body := strings.TrimSpace(in.Text)
		if keyword := strings.TrimSpace(trigger.Keyword); keyword != "" {
			rest, ok := stripKeyword(in.Text, keyword)
			if !ok {
				continue
			}
			body = strings.TrimSpace(rest)
		}
		if body == "" {
			continue
		}
		row, e := h.options.Repository.GetSwarm(ctx, trigger.SwarmID)
		if e != nil {
			continue
		}
		actor := row.CreatedBy
		if trigger.CreatedBy != "" {
			if exists, e := h.options.Repository.UserExists(ctx, trigger.CreatedBy); e == nil && exists {
				actor = trigger.CreatedBy
			}
		}
		opts := LaunchOpts{Goal: body, RepoPath: trigger.RepoPath, Start: trigger.AutoStart, CreatedBy: actor}
		if trigger.Reply {
			opts.Origin = &Origin{Channel: in.Channel, Chat: in.Chat, Thread: in.Thread}
		}
		if _, e = h.Launch(ctx, row, opts); e != nil {
			slog.Warn("swarm trigger launch failed", "error", e)
			return &channels.ChannelTriggerAck{Reply: fmt.Sprintf("⚠️ Could not launch the swarm: %s", e)}
		}
		return &channels.ChannelTriggerAck{Reply: fmt.Sprintf("🐝 Launched **%s** on: _%s_ — I'll report back here.", row.Name, textutil.ClipChars(body, 160))}
	}
	return nil
}

// Source lowercases individual Unicode scalars, then cuts the original text at
// a scalar boundary. Whole-string contextual lowercasing would alter sigma.
func stripKeyword(text, keyword string) (string, bool) {
	text = strings.TrimLeftFunc(text, func(r rune) bool { return strings.TrimSpace(string(r)) == "" })
	want := []rune{}
	for _, r := range keyword {
		want = append(want, []rune(lowerText(string(r)))...)
	}
	consumed := 0
	for i, r := range text {
		if consumed == len(want) {
			return text[i:], true
		}
		for _, lower := range lowerText(string(r)) {
			if consumed >= len(want) || want[consumed] != lower {
				return "", false
			}
			consumed++
		}
	}
	return "", consumed == len(want)
}
