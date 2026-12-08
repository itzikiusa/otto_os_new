package history

import (
	"bytes"
	"container/heap"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	graphCommitCap = 20_000
	graphByteCap   = 8 << 20
	graphFormat    = "--format=%H%x00%ct%x00%at%x00%an%x00%P%x00%D%x00%B"
)

var errGraphLayout = errors.New("repository graph requires native history")

type graphCommit struct {
	info     CommitInfo
	time     int64
	children int
}

type graphRef struct {
	name   string
	label  string
	commit *graphCommit
	loose  bool
}

func (g *LocalGit) graphLog(ctx context.Context, options LogOptions, target string) ([]CommitInfo, error) {
	root, err := os.OpenRoot(g.repoPath)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	meta, err := root.Lstat(".git")
	if err != nil || !meta.IsDir() {
		return nil, errGraphLayout
	}
	dir, err := root.OpenRoot(".git")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	repo, err := dir.Stat(".")
	if err != nil || !os.SameFile(meta, repo) {
		return nil, errGraphLayout
	}
	if !graphLayoutEligible(dir) {
		return nil, errGraphLayout
	}
	packed, err := packedGraphRefs(dir)
	if err != nil {
		return nil, err
	}
	cacheState, cacheable := g.graphSnapshot(ctx, dir)
	if cacheable {
		if cached, ok := graphCache.load(g.repoPath, repo, cacheState); ok {
			return copyGraphPage(graphPage(cached, options, target)), nil
		}
	}
	out, err := g.capture(ctx, []string{
		"--no-lazy-fetch", "--no-replace-objects", "log", "--all", "--single-worktree", "--no-patch",
		"--no-show-signature", "--no-notes", "--no-mailmap", "--no-color", "--encoding=none",
		"--decorate=full", "--clear-decorations", "--decorate-refs=HEAD", "--decorate-refs=refs/*", "-z", graphFormat,
	}, graphByteCap, false, nil, 0)
	if err != nil {
		return nil, err
	}
	if out.code != 0 {
		return nil, classifyError(lossyUTF8(out.stderr), "", out.code)
	}
	commits, refs, err := parseGraph(dir, out.stdout, packed != nil)
	if err != nil {
		return nil, err
	}
	after, err := packedGraphRefs(dir)
	if err != nil {
		return nil, err
	}
	if (packed == nil) != (after == nil) || packed != nil &&
		(!os.SameFile(packed, after) || packed.Size() != after.Size() || packed.ModTime() != after.ModTime()) {
		return nil, errGraphLayout
	}
	rows, err := walkGraph(ctx, commits, refs)
	if err != nil {
		return nil, err
	}
	page := graphPage(rows, options, target)
	if cacheable {
		current, err := os.Lstat(filepath.Join(g.repoPath, ".git"))
		if final, ok := g.graphSnapshot(ctx, dir); ok && err == nil && os.SameFile(repo, current) && cacheState.stable(final) {
			if graphCache.store(g.repoPath, repo, final, rows, len(out.stdout)) {
				return copyGraphPage(page), nil
			}
		}
	}
	return page, nil
}

func graphLayoutEligible(dir *os.Root) bool {
	for _, name := range []string{"commondir", "shallow", "info/grafts", "refs/replace", "reftable"} {
		if _, err := dir.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
	return true
}

func packedGraphRefs(dir *os.Root) (os.FileInfo, error) {
	info, err := dir.Lstat("packed-refs")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, errGraphLayout
	}
	return info, nil
}

func parseGraph(dir *os.Root, raw []byte, hasPacked bool) (map[string]*graphCommit, []graphRef, error) {
	const fields = 7
	count := bytes.Count(raw, []byte{0})
	if len(raw) > 0 && raw[len(raw)-1] != 0 || count%fields != 0 || count/fields > graphCommitCap {
		return nil, nil, errGraphLayout
	}
	commits := make(map[string]*graphCommit, count/fields)
	refs := []graphRef{}
	parts := bytes.Split(raw, []byte{0})[:count]
	for i := 0; i < len(parts); i += fields {
		sha := string(parts[i])
		committer, ctErr := strconv.ParseInt(string(parts[i+1]), 10, 64)
		author, atErr := strconv.ParseInt(string(parts[i+2]), 10, 64)
		date := time.Unix(author, 0).UTC()
		if len(sha) != 40 || strings.Trim(sha, "0123456789abcdef") != "" || commits[sha] != nil ||
			ctErr != nil || atErr != nil || committer < 0 || committer >= 1<<34 || date.Year() < 1 || date.Year() > 9999 {
			return nil, nil, errGraphLayout
		}
		commit := &graphCommit{
			info: CommitInfo{SHA: sha, ShortSHA: sha[:7], Author: lossyUTF8(parts[i+3]), Date: date,
				Parents: append([]string{}, strings.Fields(string(parts[i+4]))...), Refs: []string{},
				Subject: graphSubject(lossyUTF8(parts[i+6]))},
			time: committer,
		}
		commits[sha] = commit
		for name := range strings.SplitSeq(string(parts[i+5]), ", ") {
			if name == "" {
				continue
			}
			ref, err := newGraphRef(dir, name, commit, hasPacked)
			if err != nil {
				return nil, nil, err
			}
			refs = append(refs, ref)
		}
	}
	if err := orderGraphRefs(refs); err != nil {
		return nil, nil, err
	}
	for _, ref := range refs {
		ref.commit.info.Refs = append(ref.commit.info.Refs, ref.label)
	}
	return commits, refs, nil
}

func graphSubject(message string) string {
	const horizontalSpace = " \t\r\v\f"
	lines := strings.Split(strings.TrimLeft(message, "\n"), "\n")
	parts := []string{strings.TrimRight(lines[0], horizontalSpace)}
	for _, line := range lines[1:] {
		line = strings.Trim(line, horizontalSpace)
		if line == "" {
			break
		}
		parts = append(parts, line)
	}
	return strings.Join(parts, " ")
}

func newGraphRef(dir *os.Root, decoration string, commit *graphCommit, hasPacked bool) (graphRef, error) {
	if decoration == "HEAD" {
		return graphRef{name: "HEAD", label: "HEAD", commit: commit}, nil
	}
	if branch, ok := strings.CutPrefix(decoration, "HEAD -> refs/heads/"); ok && branch != "" {
		if !eligibleGraphRef("refs/heads/" + branch) {
			return graphRef{}, errGraphLayout
		}
		return graphRef{name: "HEAD", label: "HEAD -> " + branch, commit: commit}, nil
	}
	name := strings.TrimPrefix(decoration, "tag: ")
	if !eligibleGraphRef(name) {
		return graphRef{}, errGraphLayout
	}
	info, err := dir.Lstat(name)
	loose := err == nil && info.Mode().IsRegular()
	if !loose && (!hasPacked || !errors.Is(err, fs.ErrNotExist)) {
		return graphRef{}, errGraphLayout
	}
	label := name
	switch {
	case strings.HasPrefix(name, "refs/heads/"):
		label = strings.TrimPrefix(name, "refs/heads/")
	case strings.HasPrefix(name, "refs/remotes/"):
		label = strings.TrimPrefix(name, "refs/remotes/")
	case strings.HasPrefix(name, "refs/tags/"):
		label = "tag: " + strings.TrimPrefix(name, "refs/tags/")
	}
	return graphRef{name: name, label: label, commit: commit, loose: loose}, nil
}

func eligibleGraphRef(name string) bool {
	if !strings.HasPrefix(name, "refs/") || strings.HasPrefix(name, "refs/replace/") ||
		!fs.ValidPath(name) || strings.Count(name, "/") >= 100 {
		return false
	}
	for _, char := range name {
		if char < '!' || char > '~' {
			return false
		}
	}
	return true
}

func orderGraphRefs(refs []graphRef) error {
	// libgit2 enumerates loose refs first and sorted, unshadowed packed refs
	// second. HEAD was added before either set. Reject names whose loose order
	// would depend on the repository's filesystem case preference or directory
	// separator ordering (e.g. loose a-b vs a/b).
	slices.SortFunc(refs, func(a, b graphRef) int {
		switch {
		case a.name == b.name:
			return 0
		case a.name == "HEAD" || a.loose && b.name != "HEAD" && !b.loose:
			return -1
		case b.name == "HEAD" || b.loose && !a.loose:
			return 1
		default:
			return strings.Compare(a.name, b.name)
		}
	})
	previousLoose, previousSegment := "", ""
	for i, ref := range refs {
		if i > 0 && refs[i-1].name == ref.name {
			return errGraphLayout
		}
		if ref.loose {
			name := strings.ToLower(ref.name)
			segment := strings.ReplaceAll(name, "/", "\x00")
			if name <= previousLoose || segment <= previousSegment {
				return errGraphLayout
			}
			previousLoose, previousSegment = name, segment
		}
	}
	return nil
}

type graphQueue []*graphCommit

func (q graphQueue) Len() int           { return len(q) }
func (q graphQueue) Less(i, j int) bool { return q[i].time > q[j].time }
func (q graphQueue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *graphQueue) Push(value any)    { *q = append(*q, value.(*graphCommit)) }
func (q *graphQueue) Pop() any {
	last := len(*q) - 1
	commit := (*q)[last]
	(*q)[last] = nil
	*q = (*q)[:last]
	return commit
}

func walkGraph(ctx context.Context, commits map[string]*graphCommit, refs []graphRef) ([]CommitInfo, error) {
	for _, commit := range commits {
		for _, sha := range commit.info.Parents {
			parent := commits[sha]
			if parent == nil {
				return nil, errGraphLayout
			}
			parent.children++
		}
	}
	// A tip without children must originate from a pushed ref. Its relative
	// position before time sorting is therefore exactly the reversed push order.
	// Deduplicate before reversing so the first ref (usually HEAD) owns its tip.
	seeded := make(map[*graphCommit]bool, len(refs))
	tips := []*graphCommit{}
	for _, ref := range refs {
		if !seeded[ref.commit] {
			seeded[ref.commit] = true
			if ref.commit.children == 0 {
				tips = append(tips, ref.commit)
			}
		}
	}
	queue := graphQueue{}
	for i := len(tips) - 1; i >= 0; i-- {
		heap.Push(&queue, tips[i])
	}
	rows := make([]CommitInfo, 0, len(commits))
	for queue.Len() != 0 {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		commit := heap.Pop(&queue).(*graphCommit)
		// Topological time order is uniquely determined iff no other ready
		// commit shares the popped committer timestamp. Reject concurrent ties
		// so skip/until pages never drift from libgit2's internal queue order.
		if queue.Len() > 0 && queue[0].time == commit.time {
			return nil, errGraphLayout
		}
		rows = append(rows, commit.info)
		for _, sha := range commit.info.Parents {
			parent := commits[sha]
			parent.children--
			if parent.children == 0 {
				heap.Push(&queue, parent)
			}
		}
	}
	if len(rows) != len(commits) {
		return nil, errGraphLayout
	}
	return rows, nil
}

func graphPage(rows []CommitInfo, options LogOptions, target string) []CommitInfo {
	rows = rows[min(uint64(options.Skip), uint64(len(rows))):]
	limit := int(min(uint64(options.Limit), uint64(len(rows))))
	if target == "" {
		if options.Limit == 0 {
			return rows
		}
		return rows[:limit]
	}
	for i, row := range rows {
		if strings.HasPrefix(row.SHA, target) {
			return rows[:max(i+1, limit)]
		}
	}
	return rows
}
