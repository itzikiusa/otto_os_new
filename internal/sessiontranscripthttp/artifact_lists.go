// Frozen credential-only lists from otto-core/src/secret_paths.rs.
package sessiontranscripthttp

var credentialDirs = []string{".ssh", ".aws", ".gnupg", ".kube", ".docker", ".config/gcloud", ".config/gh", ".azure", ".password-store", ".terraform.d", ".config/op", ".codex", ".gemini", ".claude", ".cursor", ".config", ".otto", "Library/Keychains", "Library/Cookies", "Library/Safari", "Library/Application Support/Google/Chrome", "Library/Application Support/BraveSoftware", "Library/Application Support/Microsoft Edge", "Library/Application Support/Firefox", "Library/Application Support/Arc"}
var credentialFiles = []string{".codex/auth.json", ".claude/.credentials.json", ".claude.json", ".git-credentials", ".config/git/credentials", ".cargo/credentials", ".cargo/credentials.toml", ".gemini/oauth_creds.json"}
var credentialPrefixes = []string{"/etc", "/private/etc", "/root", "/var/root", "/private/var/root", "/proc", "/sys"}
var credentialNames = []string{"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "credentials", ".env", ".netrc", ".pgpass", ".npmrc", ".pypirc", ".dockercfg", ".git-credentials", ".bash_history", ".zsh_history", ".sh_history", ".python_history", ".node_repl_history", ".psql_history", ".mysql_history", ".rediscli_history"}
var credentialSuffixes = []string{".pem", ".key", ".pfx", ".p12", ".keystore"}
