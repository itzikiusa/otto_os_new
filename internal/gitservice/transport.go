package gitservice

import (
	_ "embed"
	"fmt"
	"net/url"
	"os"
	"strings"
)

//go:embed assets/askpass.sh
var askpassScript []byte

// TransportCredential has no exported secret fields or JSON representation.
type TransportCredential struct {
	token   string
	origins []string
}

func (c TransportCredential) String() string {
	return fmt.Sprintf("TransportCredential{origins:%q}", c.origins)
}
func (c TransportCredential) GoString() string { return c.String() }
func HTTPOrigin(value string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Hostname() == "" {
		return "", invalid("invalid Git credential destination")
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return "", invalid("Git credential destination must be HTTP(S)")
	}
	host := strings.ToLower(parsed.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := parsed.Port()
	if (parsed.Scheme == "https" && port == "443") || (parsed.Scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		host += ":" + port
	}
	return parsed.Scheme + "://" + host, nil
}
func NewTransportCredential(token string, account Account, recordedRemote *string) (TransportCredential, error) {
	origin, err := HTTPOrigin(AccountTransportBase(account))
	if err != nil {
		return TransportCredential{}, err
	}
	origins := []string{origin}
	if account.Provider == "gitlab" && account.APIBaseURL != nil && recordedRemote != nil && (strings.HasPrefix(*recordedRemote, "https://") || strings.HasPrefix(*recordedRemote, "http://")) {
		other, err := HTTPOrigin(*recordedRemote)
		if err != nil {
			return TransportCredential{}, err
		}
		if other != origin {
			origins = append(origins, other)
		}
	}
	return TransportCredential{token: token, origins: origins}, nil
}

type Askpass struct {
	path       string
	credential TransportCredential
}

func (c TransportCredential) Askpass() (*Askpass, error) {
	file, err := os.CreateTemp("", "otto-askpass-*.sh")
	if err != nil {
		return nil, err
	}
	path := file.Name()
	success := false
	defer func() {
		_ = file.Close()
		if !success {
			_ = os.Remove(path)
		}
	}()
	if _, err := file.Write(askpassScript); err != nil {
		return nil, err
	}
	if err := file.Chmod(0700); err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	success = true
	return &Askpass{path, c}, nil
}
func (a *Askpass) Path() string { return a.path }
func (a *Askpass) Close() error { return os.Remove(a.path) }
func (a *Askpass) Environment() []string {
	username := "x-token-auth"
	if strings.HasPrefix(a.credential.token, "ATATT") {
		username = "x-bitbucket-api-token-auth"
	}
	return []string{"GIT_ASKPASS=" + a.path, "OTTO_GIT_TOKEN=" + a.credential.token, "OTTO_GIT_ORIGINS=" + strings.Join(a.credential.origins, "\n"), "OTTO_GIT_USERNAME=" + username, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0="}
}
