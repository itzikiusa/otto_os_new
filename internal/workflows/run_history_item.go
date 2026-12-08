package workflows

import (
	"encoding/json"
	"strconv"
	"strings"

	"otto/internal/chronotime"
	"otto/internal/textutil"
)

// RunHistoryItem is the compact saved run used by the workspace Inbox.
type RunHistoryItem struct {
	ID           string              `json:"id"`
	WorkflowID   string              `json:"workflow_id"`
	WorkflowName string              `json:"workflow_name"`
	Status       RunStatus           `json:"status"`
	StartedAt    chronotime.Time     `json:"started_at"`
	FinishedAt   *chronotime.Time    `json:"finished_at,omitempty"`
	DurationMS   *uint64             `json:"duration_ms,omitempty"`
	Trigger      string              `json:"trigger"`
	Message      string              `json:"message,omitempty"`
	Repo         string              `json:"repo,omitempty"`
	Branch       string              `json:"branch,omitempty"`
	PR           string              `json:"pr,omitempty"`
	CurrentStep  string              `json:"current_step,omitempty"`
	Error        string              `json:"error,omitempty"`
	Overview     *runHistoryOverview `json:"overview,omitempty"`
	Subject      *runHistorySubject  `json:"subject,omitempty"`
	Origin       *runHistoryOrigin   `json:"origin,omitempty"`
}

type runHistoryOverview struct {
	Rev          int64              `json:"rev"`
	State        string             `json:"state"`
	Headline     string             `json:"headline"`
	StepsDone    uint32             `json:"steps_done"`
	StepsTotal   uint32             `json:"steps_total"`
	Now          *json.RawMessage   `json:"now,omitempty"`
	Attention    []json.RawMessage  `json:"attention"`
	Queue        *json.RawMessage   `json:"queue,omitempty"`
	FailedStep   *json.RawMessage   `json:"failed_step,omitempty"`
	Deliverables []json.RawMessage  `json:"deliverables"`
	Usage        json.RawMessage    `json:"usage"`
	Time         json.RawMessage    `json:"time"`
	Origin       *runHistoryOrigin  `json:"origin,omitempty"`
	Subject      *runHistorySubject `json:"subject,omitempty"`
	ElapsedMS    uint64             `json:"elapsed_ms"`
	TypicalMS    *uint64            `json:"typical_ms,omitempty"`
	Goal         *json.RawMessage   `json:"goal,omitempty"`
	Hold         *json.RawMessage   `json:"hold,omitempty"`
}

type runHistoryOrigin struct {
	Kind        string `json:"kind"`
	UserName    string `json:"user_name,omitempty"`
	UserID      string `json:"user_id,omitempty"`
	ChannelName string `json:"channel_name,omitempty"`
	ChannelID   string `json:"channel_id,omitempty"`
	ThreadURL   string `json:"thread_url,omitempty"`
	Source      string `json:"source,omitempty"`
	Name        string `json:"name,omitempty"`
}

type runHistorySubject struct {
	PR     *runHistoryPR     `json:"pr,omitempty"`
	Ticket *runHistoryTicket `json:"ticket,omitempty"`
	Repo   string            `json:"repo,omitempty"`
	Branch string            `json:"branch,omitempty"`
}

type runHistoryPR struct {
	Repo   string `json:"repo"`
	Number uint64 `json:"number"`
	URL    string `json:"url"`
	Title  string `json:"title,omitempty"`
}

type runHistoryTicket struct {
	Key   string `json:"key"`
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
}

func (item *RunHistoryItem) fillSavedFields(input, nodes, graph string, message, overview *string, rev int64, creator, displayName *string) {
	fields := bindingFields(json.RawMessage(input))
	get := func(key string) string { return historyText(fields, key) }
	item.Trigger = firstHistoryText(get("trigger"), "manual")
	item.Message = textutil.ClipChars(firstHistoryText(get("msg"), get("prompt")), 160)
	item.Branch = firstHistoryText(get("pr_branch"), get("base"))
	item.PR = historyPRText(fields["pr"])
	item.Repo = historyRepo(fields)
	if message != nil {
		item.Error = textutil.ClipChars(strings.TrimSpace(*message), 240)
	}
	if item.Status == RunRunning {
		item.CurrentStep = historyCurrentStep(nodes, graph)
	}
	item.Overview = historyOverview(overview, rev)
	if item.Overview != nil {
		item.Subject = item.Overview.Subject
	}
	if item.Subject == nil {
		item.Subject = historySubject(fields, item.PR, item.Repo)
	}
	item.Origin = historyOrigin(fields, creator, displayName)
}

func historyText(fields map[string]json.RawMessage, key string) string {
	text, _ := stringSpec(fields, key)
	return strings.TrimSpace(text)
}

func firstHistoryText(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func historyBase(value string) string {
	base := strings.TrimRight(strings.TrimSpace(value), "/")
	last := strings.LastIndexByte(base, '/')
	return base[last+1:]
}

func historyRepo(fields map[string]json.RawMessage) string {
	if work := historyText(fields, "working_directory"); work != "" {
		path, _, _ := strings.Cut(work, ",")
		return historyBase(path)
	}
	var repos []json.RawMessage
	if json.Unmarshal(fields["repos"], &repos) == nil && len(repos) > 0 {
		first := bindingFields(repos[0])
		return historyBase(firstHistoryText(historyText(first, "repo"), historyText(first, "name")))
	}
	return ""
}

func historyPRText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	var number json.Number
	if json.Unmarshal(raw, &number) == nil {
		return number.String()
	}
	return ""
}

func historySubject(fields map[string]json.RawMessage, pr, repo string) *runHistorySubject {
	subject := &runHistorySubject{Repo: repo, Branch: historyText(fields, "pr_branch")}
	var resolved []json.RawMessage
	if json.Unmarshal(fields["prs"], &resolved) == nil && len(resolved) != 0 {
		p := bindingFields(resolved[0])
		var number uint64
		if json.Unmarshal(p["number"], &number) == nil {
			subject.PR = &runHistoryPR{
				Repo: firstHistoryText(historyBase(historyText(p, "repo_path")), repo), Number: number,
				URL: historyText(p, "url"), Title: historyText(p, "title"),
			}
		}
	} else if pr != "" {
		subject.PR = historyNamedPR(pr, repo)
	}
	if text := historyText(fields, "jira_ticket"); text != "" {
		if key := scanJiraKey(strings.ToUpper(text)); key != "" {
			subject.Ticket = &runHistoryTicket{Key: key}
			if strings.HasPrefix(text, "http") {
				subject.Ticket.URL = text
			}
		}
	}
	if *subject == (runHistorySubject{}) {
		return nil
	}
	return subject
}

func historyNamedPR(text, repo string) *runHistoryPR {
	text, _, _ = strings.Cut(text, ",")
	text = strings.TrimRight(strings.TrimSpace(text), "/")
	before, number := "", text
	if split := strings.LastIndexAny(text, "#/"); split >= 0 {
		before, number = text[:split], text[split+1:]
	}
	n, err := strconv.ParseUint(strings.TrimSpace(number), 10, 64)
	if err != nil || n == 0 {
		return nil
	}
	pr := &runHistoryPR{Repo: historyBase(firstHistoryText(strings.TrimSpace(before), repo)), Number: n}
	if strings.HasPrefix(text, "http") {
		pr.URL, pr.Repo = text, repo
		if split := strings.LastIndexByte(before, '/'); split >= 0 {
			if path := historyBase(before[:split]); path != "" && path != "-" {
				pr.Repo = path
			}
		}
	}
	return pr
}

func historyOrigin(fields map[string]json.RawMessage, creator, displayName *string) *runHistoryOrigin {
	get := func(key string) string { return historyText(fields, key) }
	kind := get("trigger")
	if kind == "" {
		if creator == nil || *creator == "" {
			return nil
		}
		o := &runHistoryOrigin{Kind: "manual", UserID: *creator, UserName: get("origin_user_name")}
		if o.UserName == "" && displayName != nil && strings.TrimSpace(*displayName) != "" {
			o.UserName = *displayName
		}
		return o
	}
	o := &runHistoryOrigin{Kind: kind, UserID: get("user"), ChannelID: get("chat")}
	o.UserName = firstHistoryText(get("origin_user_name"), get("user_name"), o.UserID)
	o.ChannelName = firstHistoryText(get("origin_channel_name"), get("channel_name"), o.ChannelID)
	o.Name = firstHistoryText(get("task_name"), get("agent_name"), get("event_kind"))
	if src := get("channel"); src == "slack" || src == "telegram" {
		o.Source = src
	}
	if url := get("origin_permalink"); strings.HasPrefix(url, "https://") {
		o.ThreadURL = url
	}
	return o
}

func historyCurrentStep(nodes, rawGraph string) string {
	var projected []struct {
		NodeID string     `json:"node_id"`
		Status NodeStatus `json:"status"`
	}
	if json.Unmarshal([]byte(nodes), &projected) != nil {
		return ""
	}
	for _, n := range projected {
		if n.Status != NodeRunning {
			continue
		}
		graph, err := ParseGraph([]byte(rawGraph))
		if err != nil {
			return ""
		}
		for _, def := range graph.Nodes {
			if def.ID == n.NodeID {
				if strings.TrimSpace(def.Name) != "" {
					return def.Name
				}
				return def.Kind
			}
		}
		break
	}
	return ""
}

func historyOverview(raw *string, rev int64) *runHistoryOverview {
	if raw == nil || !strings.HasPrefix(strings.TrimSpace(*raw), "{") {
		return nil
	}
	overview := runHistoryOverview{
		State: "unknown", Attention: []json.RawMessage{}, Deliverables: []json.RawMessage{},
		Usage: json.RawMessage(`{"input_tokens":0,"output_tokens":0}`),
		Time:  json.RawMessage(`{"queued_ms":0,"waiting_ms":0,"with_you_ms":0,"working_ms":0}`),
	}
	if json.Unmarshal([]byte(*raw), &overview) != nil || overview.Rev != rev ||
		overview.Attention == nil || overview.Deliverables == nil {
		return nil
	}
	switch overview.State {
	case "queued", "running", "waiting", "needs_you", "succeeded", "failed", "canceled", "paused", "blocked", "exhausted":
	default:
		overview.State = "unknown"
	}
	return &overview
}
