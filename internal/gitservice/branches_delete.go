package gitservice

import "strings"

const BulkBranchDeleteMax = 200

type BranchDeleteItem struct {
	Name         string  `json:"name"`
	Local        *bool   `json:"local"`
	Remote       *string `json:"remote"`
	RemoteBranch *string `json:"remote_branch"`
	Force        *bool   `json:"force"`
}

type BranchDeleteResult struct {
	Name          string  `json:"name"`
	Remote        *string `json:"remote"`
	LocalDeleted  bool    `json:"local_deleted"`
	RemoteDeleted bool    `json:"remote_deleted"`
	Error         *string `json:"error"`
	NeedsForce    bool    `json:"needs_force"`
}

type BranchDeleteResp struct {
	Results []BranchDeleteResult `json:"results"`
	Status  RepoStatus           `json:"status"`
}

func ProtectedBranchNames(current string, defaultBranch *string) []string {
	out := []string{"main", "master"}
	if defaultBranch != nil && strings.TrimSpace(*defaultBranch) != "" {
		out = append(out, strings.TrimSpace(*defaultBranch))
	}
	if strings.TrimSpace(current) != "" {
		out = append(out, strings.TrimSpace(current))
	}
	return out
}

func IsQualifiedBranchRef(name string) bool {
	for _, p := range []string{"refs/", "heads/", "tags/", "remotes/"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}
