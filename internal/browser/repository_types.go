package browser

// Source browser-state timestamps are stored/serialized strings, not parsed
// chrono values. Credential deliberately contains no password field.
type Tab struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	Mode        string `json:"mode"`
	CreatedAt   string `json:"created_at"`
}
type NewTab struct{ WorkspaceID, URL string }
type Annotation struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspace_id"`
	TabID       *string `json:"tab_id"`
	URL         string  `json:"url"`
	Selector    string  `json:"selector"`
	Excerpt     string  `json:"excerpt"`
	Text        string  `json:"text"`
	Comment     string  `json:"comment"`
	Color       string  `json:"color"`
	CreatedAt   string  `json:"created_at"`
}
type NewAnnotation struct {
	WorkspaceID                                  string
	TabID                                        *string
	URL, Selector, Excerpt, Text, Comment, Color string
}
type Credential struct {
	ID            string  `json:"id"`
	WorkspaceID   string  `json:"workspace_id"`
	Domain        string  `json:"domain"`
	Username      string  `json:"username"`
	KeychainRef   string  `json:"keychain_ref"`
	AllowAgentUse bool    `json:"allow_agent_use"`
	Notes         string  `json:"notes"`
	CreatedAt     string  `json:"created_at"`
	LastUsedAt    *string `json:"last_used_at"`
}
type NewCredential struct {
	ID, WorkspaceID, Domain, Username, KeychainRef string
	AllowAgentUse                                  bool
	Notes                                          string
}
type CredentialPatch struct {
	Username      *string
	AllowAgentUse *bool
	Notes         *string
}
