package gitservice

// MakeProvider selects the shipped forge implementation. Only GitLab supports a
// custom API origin; the other forges deliberately retain their public endpoints.
func MakeProvider(account Account, token string) (GitProvider, error) {
	switch account.Provider {
	case "github":
		return NewGithub(token, ProviderHTTPOptions{}), nil
	case "gitlab":
		return NewGitlab(token, account.APIBaseURL, ProviderHTTPOptions{}), nil
	case "bitbucket":
		return NewBitbucket(account.Username, token, ProviderHTTPOptions{}), nil
	default:
		return nil, invalid("unsupported git provider: " + account.Provider)
	}
}
