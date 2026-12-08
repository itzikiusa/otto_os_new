package gitservice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"otto/internal/core"
	"strconv"
	"strings"
	"time"
)

const staleHunk = "the file changed since the diff was shown — refresh and retry"

type StageHunkRequest struct {
	Path        string `json:"path"`
	HunkIndex   int    `json:"hunk_index"`
	HunkHeader  string `json:"hunk_header"`
	Fingerprint string `json:"fingerprint"`
	Lines       *[]int `json:"lines"`
	Op          string `json:"op"`
	Confirm     bool   `json:"confirm"`
}
type StageHunkResponse struct {
	Status      RepoStatus   `json:"status"`
	Diff        DiffResponse `json:"diff"`
	BackupStash *string      `json:"backup_stash"`
}

func hunkConflict() error { return core.Error{Kind: core.Conflict, Detail: staleHunk} }
func diffTargets(header []byte, path string) bool {
	rest := strings.TrimSuffix(strings.TrimSuffix(string(header), "\n"), "\r")
	rest, ok := strings.CutPrefix(rest, "diff --git ")
	if !ok {
		return false
	}
	if strings.HasSuffix(strings.TrimSpace(rest), " b/"+path) {
		return true
	}
	if at := strings.LastIndex(rest, " b/"); at >= 0 && strings.TrimSpace(rest[at+3:]) == path {
		return true
	}
	if at := strings.LastIndex(rest, " \"b/"); at >= 0 {
		quoted := strings.TrimSpace(rest[at+1:])
		return strings.TrimPrefix(unquoteGit(quoted), "b/") == path || strings.TrimSuffix(strings.TrimSpace(rest[at+4:]), "\"") == path
	}
	return false
}
func BuildHunkPatch(raw []byte, path string, index int, header string, selection *[]int, reverse bool) ([]byte, error) {
	all := bytes.SplitAfter(raw, []byte{'\n'})
	starts := []int{}
	for i, line := range all {
		if bytes.HasPrefix(line, []byte("diff --git ")) {
			starts = append(starts, i)
		}
	}
	var block [][]byte
	remaining := index
	picked := false
	for n, start := range starts {
		end := len(all)
		if n+1 < len(starts) {
			end = starts[n+1]
		}
		candidate := all[start:end]
		if !diffTargets(candidate[0], path) {
			continue
		}
		count := 0
		for _, line := range candidate {
			if bytes.HasPrefix(line, []byte("@@")) {
				count++
			}
		}
		block = candidate
		if remaining < count {
			picked = true
			break
		}
		remaining -= count
	}
	if block == nil {
		return nil, core.Error{Kind: core.NotFound, Detail: "no diff for " + path}
	}
	if !picked || index < 0 || remaining < 0 {
		return nil, hunkConflict()
	}
	headEnd := len(block)
	hunks := []int{}
	for i, line := range block {
		if bytes.HasPrefix(line, []byte("rename from")) || bytes.HasPrefix(line, []byte("Binary files")) || bytes.HasPrefix(line, []byte("GIT binary patch")) {
			return nil, invalid("stage the whole file")
		}
		if bytes.HasPrefix(line, []byte("@@")) {
			if headEnd == len(block) {
				headEnd = i
			}
			hunks = append(hunks, i)
		}
	}
	if remaining >= len(hunks) {
		return nil, hunkConflict()
	}
	start := hunks[remaining]
	end := len(block)
	if remaining+1 < len(hunks) {
		end = hunks[remaining+1]
	}
	hunk := block[start:end]
	if strings.TrimSpace(lossyUTF8(hunk[0])) != strings.TrimSpace(header) {
		return nil, hunkConflict()
	}
	type bodyLine struct{ line, marker []byte }
	body := []bodyLine{}
	for _, line := range hunk[1:] {
		if len(line) == 0 {
			continue
		}
		if line[0] == '\\' {
			if len(body) > 0 {
				body[len(body)-1].marker = line
			}
			continue
		}
		body = append(body, bodyLine{line: line})
	}
	selected := map[int]bool{}
	if selection != nil {
		if len(*selection) > len(body) {
			return nil, invalid("lines out of range")
		}
		for _, i := range *selection {
			if i < 0 || i >= len(body) {
				return nil, invalid("lines out of range")
			}
			selected[i] = true
		}
	}
	chosen := func(i int) bool { return selection == nil || selected[i] }
	if selection != nil {
		oldMarked, newMarked := false, false
		for i, pair := range body {
			tag := byte(' ')
			if len(pair.line) > 0 {
				tag = pair.line[0]
			}
			inOld, inNew := true, true
			switch {
			case tag == '+' && !reverse:
				inOld = false
				inNew = chosen(i)
			case tag == '-' && !reverse:
				inNew = !chosen(i)
			case tag == '+' && reverse:
				inOld = !chosen(i)
			case tag == '-' && reverse:
				inOld = chosen(i)
				inNew = false
			}
			if (inOld && oldMarked) || (inNew && newMarked) {
				return nil, invalid("this selection splits the file's last line — stage the whole hunk")
			}
			if inOld {
				oldMarked = pair.marker != nil
			}
			if inNew {
				newMarked = pair.marker != nil
			}
		}
	}
	oldCount, newCount := uint32(0), uint32(0)
	var bodyOut bytes.Buffer
	push := func(line, marker []byte) {
		bodyOut.Write(line)
		if marker != nil {
			if bodyOut.Len() > 0 && bodyOut.Bytes()[bodyOut.Len()-1] != '\n' {
				bodyOut.WriteByte('\n')
			}
			bodyOut.Write(marker)
		}
	}
	for i, pair := range body {
		tag := byte(' ')
		if len(pair.line) > 0 {
			tag = pair.line[0]
		}
		switch tag {
		case '+':
			if chosen(i) {
				push(pair.line, pair.marker)
				newCount++
			} else if reverse {
				push(append([]byte{' '}, pair.line[1:]...), pair.marker)
				oldCount++
				newCount++
			}
		case '-':
			if reverse && !chosen(i) {
				continue
			}
			if chosen(i) {
				push(pair.line, pair.marker)
				oldCount++
			} else {
				push(append([]byte{' '}, pair.line[1:]...), pair.marker)
				oldCount++
				newCount++
			}
		default:
			push(pair.line, pair.marker)
			oldCount++
			newCount++
		}
	}
	oldStart, newStart, trailer, err := splitHunkHeader(hunk[0])
	if err != nil {
		return nil, err
	}
	created, deleted := false, false
	for _, line := range block[:headEnd] {
		created = created || bytes.HasPrefix(line, []byte("new file mode "))
		deleted = deleted || bytes.HasPrefix(line, []byte("deleted file mode "))
	}
	modification := (created && oldCount > 0) || (deleted && newCount > 0)
	otherSide := func(prefix []byte) []byte {
		for _, line := range block[:headEnd] {
			if bytes.HasPrefix(line, prefix) {
				return line[len(prefix):]
			}
		}
		return nil
	}
	var out bytes.Buffer
	for _, line := range block[:headEnd] {
		if bytes.HasPrefix(line, []byte("old mode ")) || bytes.HasPrefix(line, []byte("new mode ")) {
			continue
		}
		if modification {
			if bytes.HasPrefix(line, []byte("new file mode ")) || bytes.HasPrefix(line, []byte("deleted file mode ")) || bytes.HasPrefix(line, []byte("index ")) {
				continue
			}
			if bytes.HasPrefix(line, []byte("--- /dev/null")) {
				rest, err := swapSide(otherSide([]byte("+++ ")), 'b', 'a')
				if err != nil {
					return nil, err
				}
				out.WriteString("--- ")
				out.Write(rest)
				continue
			}
			if bytes.HasPrefix(line, []byte("+++ /dev/null")) {
				rest, err := swapSide(otherSide([]byte("--- ")), 'a', 'b')
				if err != nil {
					return nil, err
				}
				out.WriteString("+++ ")
				out.Write(rest)
				continue
			}
		}
		out.Write(line)
	}
	if modification {
		if oldStart == 0 && oldCount > 0 {
			oldStart = 1
		}
		if newStart == 0 && newCount > 0 {
			newStart = 1
		}
	}
	fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@", oldStart, oldCount, newStart, newCount)
	out.Write(trailer)
	out.Write(bodyOut.Bytes())
	if out.Len() > 0 && out.Bytes()[out.Len()-1] != '\n' {
		out.WriteByte('\n')
	}
	return out.Bytes(), nil
}
func splitHunkHeader(line []byte) (uint32, uint32, []byte, error) {
	if !bytes.HasPrefix(line, []byte("@@")) {
		return 0, 0, nil, invalid("unparsable hunk header")
	}
	rest := line[2:]
	close := bytes.Index(rest, []byte("@@"))
	if close < 0 {
		return 0, 0, nil, invalid("unparsable hunk header")
	}
	fields := strings.Fields(string(rest[:close]))
	var old, newLine *uint32
	for _, field := range fields {
		if strings.HasPrefix(field, "-") {
			if n, err := strconv.ParseUint(strings.Split(field[1:], ",")[0], 10, 32); err == nil {
				old = numberPtr(uint32(n))
			}
		}
		if strings.HasPrefix(field, "+") {
			if n, err := strconv.ParseUint(strings.Split(field[1:], ",")[0], 10, 32); err == nil {
				newLine = numberPtr(uint32(n))
			}
		}
	}
	if old == nil || newLine == nil {
		return 0, 0, nil, invalid("unparsable hunk header")
	}
	return *old, *newLine, rest[close+2:], nil
}
func swapSide(rest []byte, from, to byte) ([]byte, error) {
	result := append([]byte(nil), rest...)
	start := 0
	if len(result) > 0 && result[0] == '"' {
		start = 1
	}
	if len(result) < start+2 || result[start] != from || result[start+1] != '/' {
		return nil, invalid("stage the whole file")
	}
	result[start] = to
	return result, nil
}
func (g *LocalGit) DiffRaw(ctx context.Context, target DiffTarget, path string) ([]byte, error) {
	if err := guardPath(path); err != nil {
		return nil, err
	}
	if target.Kind != "worktree" && target.Kind != "staged" {
		return nil, invalid("hunk operations work on the worktree or the index only")
	}
	args, err := g.diffCommand(target, DiffOptions{Path: ptr(path)}, false)
	if err != nil {
		return nil, err
	}
	result, err := g.run(ctx, args, nil, nil, localRead)
	return result.stdout, err
}
func (g *LocalGit) ApplyPatch(ctx context.Context, patch []byte, cached, reverse bool) error {
	args := []string{"apply"}
	if cached {
		args = append(args, "--cached")
	}
	if reverse {
		args = append(args, "--reverse")
	}
	args = append(args, "--recount", "--whitespace=nowarn", "-")
	for attempt := 1; attempt <= 3; attempt++ {
		out, err := g.raw(ctx, args, patch, nil, localWrite)
		if err != nil {
			return err
		}
		if out.code == 0 {
			return nil
		}
		stderr := string(out.stderr)
		if attempt < 3 && strings.Contains(stderr, "index.lock") {
			timer := time.NewTimer(time.Duration(300*attempt) * time.Millisecond)
			select {
			case <-timer.C:
			case <-g.lifecycle.Done():
				timer.Stop()
				return g.lifecycle.Err()
			}
			continue
		}
		return classifyApplyPatchError(stderr, string(out.stdout), out.code)
	}
	panic("unreachable")
}

func classifyApplyPatchError(stderr, stdout string, code int) error {
	lower := strings.ToLower(stderr)
	if strings.Contains(lower, "does not apply") || strings.Contains(lower, "patch failed") {
		line := "git apply refused the patch"
		for _, candidate := range strings.Split(stderr, "\n") {
			if strings.TrimSpace(candidate) != "" {
				line = strings.TrimSpace(candidate)
				break
			}
		}
		return core.Error{Kind: core.Conflict, Detail: line}
	}
	return classifyError(stderr, stdout, code)
}
func (g *LocalGit) StashBackup(ctx context.Context, message string) (*string, error) {
	out, err := g.Run(ctx, []string{"stash", "create"})
	if err != nil {
		return nil, err
	}
	sha := strings.TrimSpace(out)
	if sha == "" {
		return nil, nil
	}
	if _, err := g.Run(ctx, []string{"stash", "store", "-m", message, sha}); err != nil {
		return nil, err
	}
	return ptr(sha), nil
}
func (g *LocalGit) HunkOperation(ctx context.Context, request StageHunkRequest) (StageHunkResponse, error) {
	if err := guardPath(request.Path); err != nil {
		return StageHunkResponse{}, err
	}
	if request.Op == "discard" && !request.Confirm {
		return StageHunkResponse{}, invalid("discard requires confirm:true")
	}
	target := DiffTarget{Kind: "worktree"}
	switch request.Op {
	case "unstage":
		target.Kind = "staged"
	case "stage", "discard":
	default:
		return StageHunkResponse{}, invalid("bad hunk operation")
	}
	raw, err := g.DiffRaw(ctx, target, request.Path)
	if err != nil {
		return StageHunkResponse{}, err
	}
	fingerprint := sha256.Sum256(raw)
	if request.Fingerprint != hex.EncodeToString(fingerprint[:]) {
		return StageHunkResponse{}, hunkConflict()
	}
	patch, err := BuildHunkPatch(raw, request.Path, request.HunkIndex, request.HunkHeader, request.Lines, request.Op != "stage")
	if err != nil {
		return StageHunkResponse{}, err
	}
	var backup *string
	if request.Op == "discard" {
		backup, err = g.StashBackup(ctx, "otto: backup before hunk discard")
		if err != nil {
			return StageHunkResponse{}, err
		}
	}
	var applyErr error
	dispatched := false
	if g.canUseInstalledHunk() {
		op := ""
		switch request.Op {
		case "stage":
			op = "stage_hunk"
		case "unstage":
			op = "unstage_hunk"
		case "discard":
			op = "discard_hunk"
		}
		if op != "" {
			dispatched, applyErr = g.options.InstalledHunk(ctx, g, InstalledHunkReq{Operation: op, Path: request.Path, Patch: patch})
		}
	}
	if !dispatched {
		applyErr = g.ApplyPatch(ctx, patch, request.Op != "discard", request.Op != "stage")
	}
	if applyErr != nil {
		return StageHunkResponse{}, applyErr
	}
	status, err := g.Status(ctx)
	if err != nil {
		return StageHunkResponse{}, err
	}
	caps := FullFileDiffCaps
	diff, err := g.Diff(ctx, target, DiffOptions{Path: ptr(request.Path), Caps: &caps})
	if err != nil {
		return StageHunkResponse{}, err
	}
	return StageHunkResponse{Status: status, Diff: diff, BackupStash: backup}, nil
}
