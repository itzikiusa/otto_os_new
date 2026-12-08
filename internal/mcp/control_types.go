package mcp

// ServerDetail mirrors the source registry response. Secret values/ref are not
// returned: only configured key names and the presence bit cross this boundary.
type ServerDetail struct {
	ID                string            `json:"id"`
	WorkspaceID       string            `json:"workspace_id"`
	Name              string            `json:"name"`
	Transport         string            `json:"transport"`
	Command           string            `json:"command"`
	Args              []string          `json:"args"`
	Env               map[string]string `json:"env"`
	URL               *string           `json:"url"`
	Description       *string           `json:"description"`
	Headers           map[string]string `json:"headers"`
	SecretEnvKeys     []string          `json:"secret_env_keys"`
	SecretHeaderKeys  []string          `json:"secret_header_keys"`
	HasSecret         bool              `json:"has_secret"`
	InjectionRisk     string            `json:"injection_risk"`
	Managed           bool              `json:"managed"`
	DefaultToolAccess string            `json:"default_tool_access"`
	Enabled           bool              `json:"enabled"`
	HealthStatus      string            `json:"health_status"`
	HealthCheckedAt   *string           `json:"health_checked_at"`
	HealthLatencyMS   *int64            `json:"health_latency_ms"`
	HealthError       *string           `json:"health_error"`
	ToolsCount        int64             `json:"tools_count"`
	ToolsDiscoveredAt *string           `json:"tools_discovered_at"`
	CreatedBy         string            `json:"created_by"`
	CreatedAt         string            `json:"created_at"`
	UpdatedAt         string            `json:"updated_at"`

	AllWorkspaces      bool     `json:"all_workspaces"`
	SharedWorkspaceIDs []string `json:"shared_workspace_ids"`

	// The current host cannot change a saved server from one run mode to the other.
	RunModeSwitchSupported bool `json:"run_mode_switch_supported"`
}
type NewServerRow struct {
	WorkspaceID, Name, Transport, Command string
	Args                                  []string
	Env                                   map[string]string
	URL, Description                      *string
	Headers                               map[string]string
	SecretRef                             *string
	SecretEnvKeys, SecretHeaderKeys       []string
	InjectionRisk, DefaultToolAccess      string
	Enabled                               bool
	CreatedBy                             string
}
type Tool struct {
	ID              string  `json:"id"`
	ServerID        string  `json:"server_id"`
	Name            string  `json:"name"`
	Title           *string `json:"title"`
	Description     *string `json:"description"`
	InputSchema     any     `json:"input_schema"`
	Annotations     any     `json:"annotations"`
	RiskLabel       string  `json:"risk_label"`
	InjectionRisk   string  `json:"injection_risk"`
	Mutating        bool    `json:"mutating"`
	SupportsDryRun  bool    `json:"supports_dry_run"`
	Enabled         bool    `json:"enabled"`
	RequireApproval bool    `json:"require_approval"`
	RiskOverridden  bool    `json:"risk_overridden"`
	CreatedAt       string  `json:"created_at"`
	UpdatedAt       string  `json:"updated_at"`
}
type DiscoveredTool struct {
	Name                     string
	Title, Description       *string
	InputSchema, Annotations any
	RiskLabel, InjectionRisk string
	Mutating, SupportsDryRun bool
}

type AllowlistEntry struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspace_id"`
	ServerID    string  `json:"server_id"`
	ToolName    *string `json:"tool_name"`
	Mode        string  `json:"mode"`
	CreatedBy   string  `json:"created_by"`
	CreatedAt   string  `json:"created_at"`
}
type NewAllowlistEntry struct {
	ServerID string
	ToolName *string
	Mode     string
}
type NewPolicy struct {
	WorkspaceID *string
	Name        string
	Enabled     bool
	Priority    int64
	Match       any
	Effect      string
	Reason      *string
	CreatedBy   string
}

type ApprovalRow struct {
	ID                   string  `json:"id"`
	WorkspaceID          *string `json:"workspace_id"`
	Kind                 string  `json:"kind"`
	ServerID             *string `json:"server_id"`
	ServerName           *string `json:"server_name"`
	Tool                 *string `json:"tool"`
	Title                string  `json:"title"`
	Detail               *string `json:"detail"`
	ArgsRedactedJSON     string  `json:"args_redacted_json"`
	RiskLabel            *string `json:"risk_label"`
	Status               string  `json:"status"`
	RequestedBy          *string `json:"requested_by"`
	RequestedByKind      *string `json:"requested_by_kind"`
	RequestedBySessionID *string `json:"requested_by_session_id"`
	DecidedBy            *string `json:"decided_by"`
	DecisionNote         *string `json:"decision_note"`
	CreatedAt            string  `json:"created_at"`
	DecidedAt            *string `json:"decided_at"`
	ConsumedAt           *string `json:"consumed_at"`
	ExpiresAt            *string `json:"expires_at"`
}

// RequesterMayDecide preserves the human approval of that user's own agent's
// request. Direct UI requests retain separation of duties; unknown is not agent.
func (a ApprovalRow) RequesterMayDecide() bool {
	if a.RequestedByKind == nil {
		return false
	}
	switch *a.RequestedByKind {
	case "mcp_server", "gateway", "agent":
		return true
	}
	return false
}

type NewApproval struct {
	WorkspaceID                                                                        *string
	Kind                                                                               string
	ServerID, ServerName, Tool                                                         *string
	Title                                                                              string
	Detail                                                                             *string
	ArgsRedactedJSON                                                                   string
	ArgsHash, RiskLabel, RequestedBy, RequestedByKind, RequestedBySessionID, ExpiresAt *string
}
type ApprovalChange struct {
	ApprovalID, WorkspaceID *string
	Status                  string
}

type ProfileRow struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	AllTools     bool     `json:"all_tools"`
	Groups       []string `json:"groups"`
	IncludeTools []string `json:"include_tools"`
	ExcludeTools []string `json:"exclude_tools"`
	Builtin      bool     `json:"builtin"`
	Locked       bool     `json:"locked"`
	IsDefault    bool     `json:"is_default"`
	CreatedBy    *string  `json:"created_by"`
	CreatedAt    string   `json:"created_at"`
	UpdatedAt    string   `json:"updated_at"`
}
type ProfileFields struct {
	Name, Description                  string
	AllTools                           bool
	Groups, IncludeTools, ExcludeTools []string
}
type NewAutoApproveRule struct {
	Name                   string
	Enabled                bool
	Scope                  string
	WorkspaceID, SessionID *string
	TargetKind, Target     string
	AllowIrreversible      bool
	Note                   *string
	CreatedBy              string
}

type NewToolCall struct {
	WorkspaceID, SessionID *string
	Tool, ArgsJSON         string
	OK                     bool
	Rows                   *int64
}

// A nil Session constraint preserves the legacy unrestricted approval lookup;
// a present constraint with nil SessionID requires SQL NULL.
type SessionConstraint struct{ SessionID *string }
type ApprovalBinding struct {
	WorkspaceID, ServerID *string
	Tool, ArgsHash        string
	RequestedBy           *string
	Session               *SessionConstraint
}
type ToolCallRow struct {
	ID                     string
	WorkspaceID, SessionID *string
	Tool, ArgsJSON         string
	OK                     bool
	Rows                   *int64
	CreatedAt              string
}

type NewCallLog struct {
	WorkspaceID, ServerID, ServerName        *string
	Tool, Direction                          string
	CallerUserID, CallerKind                 *string
	ArgsRedactedJSON, Decision               string
	DecisionReason, RiskLabel, InjectionRisk *string
	DryRun, OK                               bool
	Error                                    *string
	LatencyMS, Bytes, Rows                   *int64
	ApprovalID, CallerSessionID              *string
}
type CallLogRow struct {
	ID               string  `json:"id"`
	WorkspaceID      *string `json:"workspace_id"`
	ServerID         *string `json:"server_id"`
	ServerName       *string `json:"server_name"`
	Tool             string  `json:"tool"`
	Direction        string  `json:"direction"`
	CallerUserID     *string `json:"caller_user_id"`
	CallerKind       *string `json:"caller_kind"`
	ArgsRedactedJSON string  `json:"args_redacted_json"`
	Decision         string  `json:"decision"`
	DecisionReason   *string `json:"decision_reason"`
	RiskLabel        *string `json:"risk_label"`
	InjectionRisk    *string `json:"injection_risk"`
	DryRun           bool    `json:"dry_run"`
	OK               bool    `json:"ok"`
	Error            *string `json:"error"`
	LatencyMS        *int64  `json:"latency_ms"`
	Bytes            *int64  `json:"bytes"`
	Rows             *int64  `json:"rows"`
	ApprovalID       *string `json:"approval_id"`
	CallerSessionID  *string `json:"caller_session_id"`
	CreatedAt        string  `json:"created_at"`
}
type ToolStats struct {
	ServerID         *string `json:"server_id"`
	ServerName       *string `json:"server_name"`
	Tool             string  `json:"tool"`
	Calls            int64   `json:"calls"`
	Errors           int64   `json:"errors"`
	ErrorRate        float64 `json:"error_rate"`
	AverageLatencyMS float64 `json:"avg_latency_ms"`
	MaxLatencyMS     int64   `json:"max_latency_ms"`
	TotalBytes       int64   `json:"total_bytes"`
	AverageBytes     float64 `json:"avg_bytes"`
	LastCalledAt     *string `json:"last_called_at"`
}
