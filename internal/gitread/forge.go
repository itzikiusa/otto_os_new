package gitread

import "strings"

type RemoteRef struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
}

func SplitHostPath(value string) (string, string, bool) {
	for _, scheme := range []string{"https://", "http://", "ssh://", "git://"} {
		if rest, ok := strings.CutPrefix(value, scheme); ok {
			if _, tail, ok := strings.Cut(rest, "@"); ok {
				rest = tail
			}
			host, path, ok := strings.Cut(rest, "/")
			if !ok {
				return "", "", false
			}
			host = strings.SplitN(host, ":", 2)[0]
			return host, path, true
		}
	}
	if host, path, ok := strings.Cut(value, ":"); ok && !strings.Contains(host, "/") && !strings.HasPrefix(path, "//") {
		if _, tail, ok := strings.Cut(host, "@"); ok {
			host = tail
		}
		return host, path, true
	}
	return "", "", false
}
func DetectRemote(value string) (string, RemoteRef, bool) {
	host, path, ok := SplitHostPath(strings.TrimSpace(value))
	if !ok {
		return "", RemoteRef{}, false
	}
	host = strings.ToLower(host)
	kind := ""
	switch {
	case host == "github.com" || host == "www.github.com":
		kind = "github"
	case host == "bitbucket.org" || host == "www.bitbucket.org" || host == "altssh.bitbucket.org":
		kind = "bitbucket"
	case host == "gitlab.com" || host == "www.gitlab.com" || strings.Contains(host, "gitlab"):
		kind = "gitlab"
	case strings.Contains(host, "github"):
		kind = "github"
	default:
		return "", RemoteRef{}, false
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	parts := []string{}
	for _, part := range strings.Split(path, "/") {
		if part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) < 2 {
		return "", RemoteRef{}, false
	}
	if kind == "gitlab" {
		return kind, RemoteRef{Owner: strings.Join(parts[:len(parts)-1], "/"), Repo: parts[len(parts)-1]}, true
	}
	return kind, RemoteRef{Owner: parts[0], Repo: parts[1]}, true
}
func Forge(value string) string {
	provider, _, ok := DetectRemote(value)
	if !ok {
		return "unrecognized"
	}
	return provider
}
