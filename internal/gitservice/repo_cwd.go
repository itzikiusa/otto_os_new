package gitservice

import (
	"context"
	"strings"
)

// ResolveRepoForCWD retains the source's literal path-prefix matching and
// last-longest match in ListRepos order. It deliberately does no filesystem IO.
func (s *Store) ResolveRepoForCWD(ctx context.Context, workspace, cwd string) (*string, error) {
	repos, err := s.ListRepos(ctx, workspace)
	if err != nil {
		return nil, err
	}
	var id *string
	longest := -1
	for _, repo := range repos {
		if (cwd == repo.Path || strings.HasPrefix(cwd, repo.Path+"/")) && len(repo.Path) >= longest {
			copy := repo.ID
			id = &copy
			longest = len(repo.Path)
		}
	}
	return id, nil
}
