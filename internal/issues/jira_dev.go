package issues

func firstNonempty(v any, keys ...string) string {
	for _, key := range keys {
		if s := issueStringAt(v, key); s != "" {
			return s
		}
	}
	return ""
}
func devBranch(v any, repo string) DevBranch {
	last := issueOptionalString(v, "lastCommit", "displayId")
	if last == nil {
		last = issueOptionalString(v, "lastCommit", "id")
	}
	return DevBranch{Name: issueStringAt(v, "name"), URL: issueStringAt(v, "url"), Repo: repo, LastCommit: last}
}
func devCommit(v any, repo string) DevCommit {
	author := issueOptionalString(v, "author", "name")
	if author == nil {
		author = issueOptionalString(v, "author")
	}
	name := ""
	if author != nil {
		name = *author
	}
	return DevCommit{ID: firstNonempty(v, "id", "displayId"), Message: issueStringAt(v, "message"), URL: issueStringAt(v, "url"), Author: name, Timestamp: firstNonempty(v, "authorTimestamp", "timestamp", "date"), Repo: repo}
}
func extractDevPR(v any, defaultRepo string) DevPr {
	repo := issueOptionalString(v, "source", "repository", "name")
	if repo == nil {
		repo = issueOptionalString(v, "destination", "repository", "name")
	}
	if repo == nil {
		repo = &defaultRepo
	}
	return DevPr{ID: issueStringAt(v, "id"), Name: issueStringAt(v, "name"), URL: issueStringAt(v, "url"), Status: issueStringAt(v, "status"), Repo: *repo, LastUpdate: firstNonempty(v, "lastUpdate", "updated", "date")}
}
func mergeDevDetail(out *DevStatus, body any) {
	for _, detail := range issueArrayAt(body, "detail") {
		for _, repo := range issueArrayAt(detail, "repositories") {
			name := issueStringAt(repo, "name")
			for _, c := range issueArrayAt(repo, "commits") {
				out.Commits = append(out.Commits, devCommit(c, name))
			}
			for _, b := range issueArrayAt(repo, "branches") {
				out.Branches = append(out.Branches, devBranch(b, name))
			}
			for _, p := range issueArrayAt(repo, "pullRequests") {
				out.PullRequests = append(out.PullRequests, extractDevPR(p, name))
			}
		}
		for _, p := range issueArrayAt(detail, "pullRequests") {
			out.PullRequests = append(out.PullRequests, extractDevPR(p, ""))
		}
		for _, b := range issueArrayAt(detail, "branches") {
			out.Branches = append(out.Branches, devBranch(b, issueStringAt(b, "repository", "name")))
		}
		for _, c := range issueArrayAt(detail, "commits") {
			out.Commits = append(out.Commits, devCommit(c, issueStringAt(c, "repository", "name")))
		}
	}
}
func dedupeDevStatus(out *DevStatus) {
	type pair struct{ repo, id string }
	seen := map[pair]bool{}
	branches := out.Branches[:0]
	for _, b := range out.Branches {
		k := pair{b.Repo, b.Name}
		if !seen[k] {
			branches = append(branches, b)
			seen[k] = true
		}
	}
	out.Branches = branches
	clear(seen)
	commits := out.Commits[:0]
	for _, c := range out.Commits {
		k := pair{c.Repo, c.ID}
		if !seen[k] {
			commits = append(commits, c)
			seen[k] = true
		}
	}
	out.Commits = commits
	clear(seen)
	prs := out.PullRequests[:0]
	for _, p := range out.PullRequests {
		k := pair{p.Repo, p.ID}
		if !seen[k] {
			prs = append(prs, p)
			seen[k] = true
		}
	}
	out.PullRequests = prs
}
