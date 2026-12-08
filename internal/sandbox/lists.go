package sandbox

// Source otto-sandbox/src/lib.rs exact policy lists; ordering is significant.
var agentMachServices = []string{"com.apple.system.opendirectoryd.libinfo", "com.apple.system.opendirectoryd.membership", "com.apple.system.DirectoryService.libinfo_v1", "com.apple.system.logger", "com.apple.system.notification_center", "com.apple.logd", "com.apple.diagnosticd", "com.apple.bsd.dirhelper", "com.apple.PowerManagement.control", "com.apple.cfprefsd.daemon", "com.apple.cfprefsd.agent", "com.apple.FSEvents", "com.apple.SystemConfiguration.configd", "com.apple.SystemConfiguration.DNSConfiguration", "com.apple.dnssd.service", "com.apple.networkd", "com.apple.trustd", "com.apple.trustd.agent", "com.apple.ocspd", "com.apple.SecurityServer", "com.apple.securityd.xpc"}
var agentDataSubdirs = []string{"workflow-runs", "workflow-context", "scheduled", "personal", "goal-loops", "otto-runs", "swarm", "insights", "db_assist", "canvas", "browser_summarize"}
var dataDirDenyReadLiteral = []string{"secrets.json"}
var dataDirDenyReadPrefix = []string{"otto.db", "state.db"}
var dataDirDenyReadSubpath = []string{"tls", "kube", "logs"}
var providerRootDenyWriteLiteral = []string{"settings.json", "settings.local.json", ".claude.json", "config.toml", "CLAUDE.md", "AGENTS.md", "AGENTS.override.md"}
var providerRootDenyWriteSubpath = []string{"plugins", "hooks", "agents", "commands", "skills", "prompts", "output-styles", "rules"}
var projectDenyWriteLiteral = []string{".claude/settings.json", ".claude/settings.local.json", ".mcp.json", "CLAUDE.md", "CLAUDE.local.md", ".claude/CLAUDE.md", "AGENTS.md", "AGENTS.override.md", "GEMINI.md"}
var projectDenyWriteSubpath = []string{".claude/hooks", ".claude/agents", ".claude/commands", ".claude/skills", ".claude/output-styles", ".agents/skills", ".codex", ".gemini"}
var homeDenyWriteLiteral = []string{".claude.json", ".claude/settings.json", ".claude/settings.local.json", ".codex/config.toml", ".gemini/settings.json", ".claude/CLAUDE.md", ".codex/AGENTS.md", ".codex/AGENTS.override.md", ".gemini/GEMINI.md"}
var homeDenyWriteSubpath = []string{".config/git", ".config/gh", ".claude/plugins", ".claude/hooks", ".claude/agents", ".claude/commands", ".claude/skills", ".claude/output-styles", ".codex/prompts", ".codex/skills", ".codex/plugins", ".codex/rules", ".codex/packages", ".gemini/extensions", ".gemini/skills", ".otto/context"}
var scriptExtensions = []string{"sh", "bash", "zsh", "fish", "command", "py", "js", "mjs", "cjs", "ts", "rb", "pl", "php", "lua"}
var readOnlyDenyReadSubpath = []string{".ssh", ".aws", ".gnupg", ".config/gh", ".kube", ".netrc", ".git-credentials", ".docker/config.json", ".config/gcloud", ".azure"}
var homeDenyAllSubpath = []string{"Library/WebKit/com.otto.app", "Library/Application Support/com.otto.app", "Library/Caches/com.otto.app", "Library/HTTPStorages/com.otto.app"}
var gitDirDenyWriteLiteral = []string{"config", "config.worktree", "commondir"}
var gitDirDenyWriteSubpath = []string{"hooks"}
var gitWorktreeAdminDenyWriteLiteral = []string{"gitdir"}
var agentDenyExec = []string{"/bin/launchctl"}
var cliStateDirs = []struct {
	root string
	dirs []string
}{
	{".claude", []string{"projects", "todos", "statsig", "shell-snapshots", "session-env", "ide", "file-history", "sessions", "logs", "debug", "plans", "paste-cache", "cache", "backups", "feedback", "jobs", "state", "telemetry", "daemon"}},
	{".codex", []string{"sessions", "archived_sessions", "shell_snapshots", "log", "sqlite", "tmp", ".tmp", "cache", "ipc", "node_repl", "process_manager", "thread-writer-locks", "rollout-migrations", "generated_images", "ambient-suggestions", "vendor_imports"}},
	{".gemini", []string{"antigravity-cli", "tmp", "history", "config/projects"}},
}
var agentCachePairs = [][2]string{{"npm_config_cache", "npm"}, {"UV_CACHE_DIR", "uv"}, {"XDG_CACHE_HOME", "xdg"}, {"PRE_COMMIT_HOME", "pre-commit"}, {"PIP_CACHE_DIR", "pip"}, {"GOCACHE", "go-build"}, {"GOMODCACHE", "go-mod"}, {"CARGO_HOME", "cargo"}, {"GRADLE_USER_HOME", "gradle"}, {"YARN_CACHE_FOLDER", "yarn"}, {"BUN_INSTALL_CACHE_DIR", "bun"}}
