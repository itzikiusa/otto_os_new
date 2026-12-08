package transcript

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

type Provider string

const (
	ProviderClaude Provider = "claude"
	ProviderCodex  Provider = "codex"
	ProviderAgy    Provider = "agy"
)

func ParseProvider(value string) *Provider {
	switch Provider(value) {
	case ProviderClaude, ProviderCodex, ProviderAgy:
		p := Provider(value)
		return &p
	}
	return nil
}

type UnavailableReason string

const (
	NoProviderSessionID    UnavailableReason = "no_provider_session_id"
	TranscriptMissing      UnavailableReason = "transcript_missing"
	ProviderUnsupported    UnavailableReason = "provider_unsupported"
	CodexRolloutUnresolved UnavailableReason = "codex_rollout_unresolved"
)

type Stats struct {
	Turns          uint64   `json:"turns"`
	ToolCalls      uint64   `json:"tool_calls"`
	CostUSD        *float64 `json:"cost_usd"`
	InputTokens    *uint64  `json:"input_tokens"`
	OutputTokens   *uint64  `json:"output_tokens"`
	DurationMS     *uint64  `json:"duration_ms"`
	ReasoningSteps uint64   `json:"reasoning_steps"`
	ThinkingSteps  uint64   `json:"thinking_steps"`
	UnknownRecords uint64   `json:"unknown_records"`
}
type SubagentMeta struct {
	AgentID       string  `json:"agent_id"`
	ParentAgentID *string `json:"parent_agent_id"`
	Depth         uint32  `json:"depth"`
	AgentType     string  `json:"agent_type"`
	Description   string  `json:"description"`
	Model         *string `json:"model"`
	ToolUseID     *string `json:"tool_use_id"`
}
type Transcript struct {
	SessionID         *string            `json:"session_id"`
	Provider          Provider           `json:"provider"`
	Title             *string            `json:"title"`
	CWD               *string            `json:"cwd"`
	Model             *string            `json:"model"`
	Cursor            string             `json:"cursor"`
	HasEarlier        bool               `json:"has_earlier"`
	Turns             []Turn             `json:"turns"`
	Stats             Stats              `json:"stats"`
	Subagents         []SubagentMeta     `json:"subagents"`
	UnavailableReason *UnavailableReason `json:"unavailable_reason"`
}

func Unavailable(provider Provider, sessionID *string, reason UnavailableReason) Transcript {
	return Transcript{SessionID: sessionID, Provider: provider, Cursor: "0", Turns: []Turn{}, Subagents: []SubagentMeta{}, UnavailableReason: &reason}
}

type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

type Turn struct {
	ID             string       `json:"id"`
	Role           Role         `json:"role"`
	TS             *string      `json:"ts"`
	Blocks         []Block      `json:"blocks"`
	DurationMS     *uint64      `json:"duration_ms"`
	Model          *string      `json:"model"`
	System         []SystemNote `json:"system"`
	ReasoningSteps uint64       `json:"reasoning_steps"`
	Usage          *TurnUsage   `json:"usage"`
}
type TurnUsage struct {
	InputTokens         uint64 `json:"input_tokens"`
	OutputTokens        uint64 `json:"output_tokens"`
	ThinkingTokens      uint64 `json:"thinking_tokens"`
	CacheReadTokens     uint64 `json:"cache_read_tokens"`
	CacheCreationTokens uint64 `json:"cache_creation_tokens"`
}

func (u *TurnUsage) Add(v TurnUsage) {
	u.InputTokens = satAdd(u.InputTokens, v.InputTokens)
	u.OutputTokens = satAdd(u.OutputTokens, v.OutputTokens)
	u.ThinkingTokens = satAdd(u.ThinkingTokens, v.ThinkingTokens)
	u.CacheReadTokens = satAdd(u.CacheReadTokens, v.CacheReadTokens)
	u.CacheCreationTokens = satAdd(u.CacheCreationTokens, v.CacheCreationTokens)
}
func satAdd(a, b uint64) uint64 {
	if ^uint64(0)-a < b {
		return ^uint64(0)
	}
	return a + b
}

// Block is a tagged sum. Its serializer emits only the fields of its kind;
// optional fields remain explicit JSON null just as the source enum does.
type Block struct {
	Kind        string          `json:"kind"`
	MD          string          `json:"md"`
	Count       uint64          `json:"count"`
	ID          string          `json:"id"`
	MediaType   string          `json:"media_type"`
	Alt         *string         `json:"alt"`
	Name        string          `json:"name"`
	Tool        ToolKind        `json:"tool"`
	Title       string          `json:"title"`
	Input       any             `json:"input"`
	Result      *ToolResult     `json:"result"`
	AgentID     string          `json:"agent_id"`
	Description string          `json:"description"`
	AgentType   string          `json:"agent_type"`
	Status      *SubagentStatus `json:"status"`
	Tasks       []TaskItem      `json:"tasks"`
	Op          QueueOp         `json:"op"`
	Text        string          `json:"text"`
	Injected    bool            `json:"injected"`
	Artifact    Artifact        `json:"artifact"`
	Note        SystemNote      `json:"note"`
}

func (b Block) MarshalJSON() ([]byte, error) {
	m := map[string]any{"kind": b.Kind}
	switch b.Kind {
	case "text":
		m["md"] = b.MD
	case "thinking":
		m["count"] = b.Count
	case "image":
		m["id"] = b.ID
		m["media_type"] = b.MediaType
		m["alt"] = b.Alt
	case "tool_call":
		m["id"] = b.ID
		m["name"] = b.Name
		m["tool"] = b.Tool
		m["title"] = b.Title
		m["input"] = b.Input
		m["result"] = b.Result
	case "subagent":
		m["agent_id"] = b.AgentID
		m["description"] = b.Description
		m["agent_type"] = b.AgentType
		m["status"] = b.Status
	case "tasks":
		m["tasks"] = b.Tasks
	case "queued":
		m["op"] = b.Op
		m["text"] = b.Text
		m["injected"] = b.Injected
	case "artifact":
		m["artifact"] = b.Artifact
	case "notice":
		m["note"] = b.Note
	default:
		return nil, fmt.Errorf("unknown transcript block kind %q", b.Kind)
	}
	return json.Marshal(m)
}

type SubagentStatus string

const (
	SubagentRunning SubagentStatus = "running"
	SubagentDone    SubagentStatus = "done"
	SubagentError   SubagentStatus = "error"
)

type QueueOp string

const (
	QueueEnqueue QueueOp = "enqueue"
	QueueDequeue QueueOp = "dequeue"
	QueueRemove  QueueOp = "remove"
)

func ParseQueueOp(s string) *QueueOp {
	switch QueueOp(s) {
	case QueueEnqueue, QueueDequeue, QueueRemove:
		v := QueueOp(s)
		return &v
	}
	return nil
}

type ToolKind string

const (
	ToolShell  ToolKind = "shell"
	ToolRead   ToolKind = "read"
	ToolEdit   ToolKind = "edit"
	ToolWrite  ToolKind = "write"
	ToolSearch ToolKind = "search"
	ToolAgent  ToolKind = "agent"
	ToolMCP    ToolKind = "mcp"
	ToolSkill  ToolKind = "skill"
	ToolWeb    ToolKind = "web"
	ToolAsk    ToolKind = "ask"
	ToolTask   ToolKind = "task"
	ToolOther  ToolKind = "other"
)

func ToolKindForClaude(name string) ToolKind {
	switch name {
	case "Bash":
		return ToolShell
	case "Read", "NotebookRead":
		return ToolRead
	case "Edit", "MultiEdit", "NotebookEdit":
		return ToolEdit
	case "Write":
		return ToolWrite
	case "Grep", "Glob", "ToolSearch", "LS":
		return ToolSearch
	case "Agent", "Task":
		return ToolAgent
	case "Skill":
		return ToolSkill
	case "WebFetch", "WebSearch":
		return ToolWeb
	case "AskUserQuestion":
		return ToolAsk
	case "TodoWrite", "TaskCreate", "TaskUpdate":
		return ToolTask
	}
	if strings.HasPrefix(name, "mcp__") {
		return ToolMCP
	}
	return ToolOther
}
func ToolKindForCodexFunction(name string) ToolKind {
	switch name {
	case "shell", "exec_command", "exec", "container.exec", "shell_command", "write_stdin":
		return ToolShell
	case "apply_patch":
		return ToolEdit
	case "update_plan":
		return ToolTask
	case "view_image", "read_file":
		return ToolRead
	case "web_search":
		return ToolWeb
	case "request_user_input":
		return ToolAsk
	}
	if strings.Contains(name, "__") {
		return ToolMCP
	}
	return ToolOther
}

type ToolResult struct {
	OK        bool     `json:"ok"`
	Text      *string  `json:"text"`
	Truncated bool     `json:"truncated"`
	Bytes     uint64   `json:"bytes"`
	ImageIDs  []string `json:"image_ids"`
	Patch     *string  `json:"patch"`
	FilePath  *string  `json:"file_path"`
}
type TaskItemStatus string

const (
	TaskPending    TaskItemStatus = "pending"
	TaskInProgress TaskItemStatus = "in_progress"
	TaskCompleted  TaskItemStatus = "completed"
)

func ParseTaskItemStatus(s string) *TaskItemStatus {
	var v TaskItemStatus
	switch s {
	case "pending":
		v = TaskPending
	case "in_progress":
		v = TaskInProgress
	case "completed", "done":
		v = TaskCompleted
	default:
		return nil
	}
	return &v
}

type TaskItem struct {
	ExtID      *string        `json:"ext_id"`
	Title      string         `json:"title"`
	Status     TaskItemStatus `json:"status"`
	ActiveForm *string        `json:"active_form"`
}
type SystemNoteKind string

const (
	NoteSystemReminder   SystemNoteKind = "system_reminder"
	NoteTaskNotification SystemNoteKind = "task_notification"
	NoteCommand          SystemNoteKind = "command"
	NoteHook             SystemNoteKind = "hook"
	NoteAttachment       SystemNoteKind = "attachment"
	NoteCompaction       SystemNoteKind = "compaction"
	NoteOther            SystemNoteKind = "other"
)

type SystemNote struct {
	Kind  SystemNoteKind `json:"kind"`
	Title string         `json:"title"`
	Body  *string        `json:"body"`
}
type ArtifactKind string

const (
	ArtifactFile   ArtifactKind = "file"
	ArtifactPR     ArtifactKind = "pr"
	ArtifactImage  ArtifactKind = "image"
	ArtifactReport ArtifactKind = "report"
	ArtifactURL    ArtifactKind = "url"
)

type Artifact struct {
	ID         string       `json:"id"`
	Kind       ArtifactKind `json:"kind"`
	Label      string       `json:"label"`
	Path       *string      `json:"path"`
	URL        *string      `json:"url"`
	MIME       *string      `json:"mime"`
	ProducedAt *string      `json:"produced_at"`
	TurnID     string       `json:"turn_id"`
}

func ArtifactID(kind ArtifactKind, pathOrURL string) string {
	sum := sha1.Sum([]byte(string(kind) + ":" + pathOrURL))
	return hex.EncodeToString(sum[:])
}

type HistoryEntry struct {
	SessionID      *string  `json:"session_id"`
	Provider       Provider `json:"provider"`
	Title          *string  `json:"title"`
	FirstPrompt    *string  `json:"first_prompt"`
	CWD            string   `json:"cwd"`
	RepoName       *string  `json:"repo_name"`
	StartedAt      string   `json:"started_at"`
	LastActiveAt   string   `json:"last_active_at"`
	Turns          *uint64  `json:"turns"`
	Status         string   `json:"status"`
	TranscriptPath string   `json:"transcript_path"`
	Resumable      bool     `json:"resumable"`
	Archived       bool     `json:"archived"`
}
