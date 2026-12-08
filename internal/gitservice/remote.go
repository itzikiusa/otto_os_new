package gitservice

import (
	"context"
	"net/url"
	"strings"
	"unicode"

	"otto/internal/gitread"
)

type RemoteRef = gitread.RemoteRef

func splitHostPath(value string) (string, string, bool)   { return gitread.SplitHostPath(value) }
func DetectRemote(value string) (string, RemoteRef, bool) { return gitread.DetectRemote(value) }
func Forge(value string) string                           { return gitread.Forge(value) }

func RemoteHost(value string) *string {
	host, _, ok := splitHostPath(strings.TrimSpace(value))
	if !ok || host == "" {
		return nil
	}
	return ptr(strings.ToLower(host))
}
func ValidateRemoteURL(value string) error {
	bad := func(reason string) error { return invalid("invalid remote url: " + reason) }
	value = strings.TrimSpace(value)
	if value == "" {
		return bad("must not be empty")
	}
	if strings.HasPrefix(value, "-") {
		return bad("must not start with '-'")
	}
	for _, r := range value {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return bad("contains whitespace or a control character")
		}
	}
	if scheme, rest, ok := strings.Cut(value, "://"); ok {
		if scheme != "http" && scheme != "https" && scheme != "ssh" && scheme != "git" {
			return bad("scheme must be http, https, ssh or git")
		}
		host, path, ok := strings.Cut(rest, "/")
		if !ok {
			return bad("missing path")
		}
		if _, tail, ok := strings.Cut(host, "@"); ok {
			host = tail
		}
		if host == "" {
			return bad("missing host")
		}
		if path == "" {
			return bad("missing path")
		}
		return nil
	}
	user, rest, ok := strings.Cut(value, "@")
	if !ok {
		return bad("expected a URL with a scheme or a user@host:path remote")
	}
	host, path, ok := strings.Cut(rest, ":")
	if !ok {
		return bad("expected a URL with a scheme or a user@host:path remote")
	}
	identifier := func(text string) bool {
		if text == "" {
			return false
		}
		for _, r := range text {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-') {
				return false
			}
		}
		return true
	}
	if !identifier(user) || !identifier(host) {
		return bad("bad user or host")
	}
	if path == "" || strings.HasPrefix(path, "-") {
		return bad("missing path")
	}
	return nil
}
func StripURLUserinfo(value string) string {
	at := strings.Index(value, "://")
	if at < 0 {
		return value
	}
	after := at + 3
	rest := value[after:]
	end := strings.Index(rest, "/")
	if end < 0 {
		end = len(rest)
	}
	authority := rest[:end]
	user := strings.LastIndex(authority, "@")
	if user < 0 {
		return value
	}
	return value[:after] + authority[user+1:] + rest[end:]
}
func ForgeIdentity(value string) *string {
	if !strings.Contains(value, "://") {
		host, path, ok := strings.Cut(value, ":")
		if !ok {
			return nil
		}
		value = "ssh://" + host + "/" + path
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Hostname() == "" {
		return nil
	}
	host := strings.ToLower(parsed.Hostname())
	alias := host == "ssh.github.com" || host == "altssh.gitlab.com" || host == "altssh.bitbucket.org"
	switch host {
	case "www.github.com", "ssh.github.com":
		host = "github.com"
	case "www.gitlab.com", "altssh.gitlab.com":
		host = "gitlab.com"
	case "www.bitbucket.org", "altssh.bitbucket.org":
		host = "bitbucket.org"
	}
	port := parsed.Port()
	if (parsed.Scheme == "ssh" && (port == "22" || (port == "443" && alias))) || (parsed.Scheme == "https" && port == "443") || (parsed.Scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		host += ":" + port
	}
	return ptr(host)
}
func AccountTransportBase(account Account) string {
	switch account.Provider {
	case "github":
		return "https://github.com"
	case "bitbucket":
		return "https://bitbucket.org"
	case "gitlab":
		if account.APIBaseURL != nil && strings.TrimSpace(*account.APIBaseURL) != "" {
			return *account.APIBaseURL
		}
		return "https://gitlab.com"
	}
	return ""
}
func AccountMatchesRemote(account Account, remote string) bool {
	a, b := ForgeIdentity(AccountTransportBase(account)), ForgeIdentity(remote)
	return a != nil && b != nil && *a == *b
}
func (g *LocalGit) RemoteURL(ctx context.Context) *string {
	out, err := g.RunRead(ctx, []string{"config", "--get", "remote.origin.url"})
	if err != nil || strings.TrimSpace(out) == "" {
		return nil
	}
	return ptr(strings.TrimSpace(out))
}
func (g *LocalGit) Toplevel(ctx context.Context) (string, error) {
	out, err := g.RunRead(ctx, []string{"rev-parse", "--show-toplevel"})
	if err != nil {
		return "", err
	}
	top := strings.TrimSpace(out)
	if top == "" {
		return "", invalid("not a git repository")
	}
	return top, nil
}
