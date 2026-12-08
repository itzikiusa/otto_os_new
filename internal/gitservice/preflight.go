package gitservice

import (
	"context"
	"fmt"
	"otto/internal/core"
	"otto/internal/redact"
	"strconv"
	"strings"
)

const (
	LargeBlobThresholdBytes uint64 = 5 * 1024 * 1024
	maxPreflightCommits            = 64
	maxPreflightFindings           = 50
)

type PushPreflightReq struct {
	Remote *string `json:"remote"`
	Branch *string `json:"branch"`
	Force  bool    `json:"force"`
}

type PreflightFinding struct {
	Kind   string  `json:"kind"`
	Path   string  `json:"path"`
	Detail string  `json:"detail"`
	Commit *string `json:"commit,omitempty"`
	Line   *uint32 `json:"line,omitempty"`
	Bytes  *uint64 `json:"bytes,omitempty"`
}

type PushPreflightResp struct {
	OK           bool               `json:"ok"`
	CommitsAhead int                `json:"commits_ahead"`
	Secrets      []PreflightFinding `json:"secrets"`
	ControlPaths []PreflightFinding `json:"control_paths"`
	LargeBlobs   []PreflightFinding `json:"large_blobs"`
}

func emptyPushPreflightResp() PushPreflightResp {
	return PushPreflightResp{
		OK:           true,
		CommitsAhead: 0,
		Secrets:      []PreflightFinding{},
		ControlPaths: []PreflightFinding{},
		LargeBlobs:   []PreflightFinding{},
	}
}

func ClassifyControlPath(path string) (string, bool) {
	norm := strings.ReplaceAll(path, "\\", "/")
	for strings.HasPrefix(norm, "./") {
		norm = strings.TrimPrefix(norm, "./")
	}
	lower := strings.ToLower(norm)
	rawSegs := strings.Split(lower, "/")
	segs := make([]string, 0, len(rawSegs))
	for _, s := range rawSegs {
		if s != "" {
			segs = append(segs, s)
		}
	}
	if len(segs) == 0 {
		return "", false
	}
	for _, s := range segs {
		if s == ".git" {
			return "git metadata or submodule control path", true
		}
	}
	last := segs[len(segs)-1]
	if last == ".gitmodules" {
		return "git metadata or submodule control path", true
	}
	if strings.HasPrefix(lower, ".github/workflows/") {
		return "GitHub Actions workflow definition", true
	}
	for i := 0; i+1 < len(segs); i++ {
		if segs[i] == ".github" && segs[i+1] == "workflows" {
			return "GitHub Actions workflow definition", true
		}
	}
	for _, s := range segs {
		if s == ".claude" {
			return "Claude agent control directory (.claude/)", true
		}
		if s == ".ssh" {
			return "SSH configuration or key directory (.ssh/)", true
		}
	}
	if last == ".env" || strings.HasPrefix(last, ".env.") {
		switch last {
		case ".env.example", ".env.sample", ".env.template", ".env.dist":
		default:
			return "environment secret file (.env)", true
		}
	}
	if strings.HasSuffix(last, ".pem") || strings.HasSuffix(last, ".key") || strings.HasSuffix(last, ".p12") || strings.HasSuffix(last, ".pfx") || last == "id_rsa" || last == "id_ed25519" || last == "id_ecdsa" || last == "id_dsa" {
		return "private key or certificate material", true
	}
	return "", false
}

func containsPEMHeader(line string) bool {
	rest := line
	const prefix = "-----BEGIN "
	for {
		idx := strings.Index(rest, prefix)
		if idx < 0 {
			return false
		}
		after := rest[idx+len(prefix):]
		if end := strings.Index(after, "-----"); end > 0 {
			label := after[:end]
			valid := true
			for i := 0; i < len(label); i++ {
				b := label[i]
				if !((b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == ' ' || b == '-') {
					valid = false
					break
				}
			}
			if valid && (strings.Contains(label, "KEY") || strings.Contains(label, "CERTIFICATE") || strings.Contains(label, "PGP")) {
				return true
			}
		}
		rest = after
	}
}

func isPreflightTokenBody(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !((b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

func scanProviderTokenKinds(normalized string) []string {
	var kinds []string
	for _, word := range strings.Fields(normalized) {
		w := strings.Trim(word, "\"'()[],;:<>{}")
		if len(w) >= 20 && (strings.HasPrefix(w, "ghp_") || strings.HasPrefix(w, "gho_") || strings.HasPrefix(w, "ghu_") || strings.HasPrefix(w, "ghs_") || strings.HasPrefix(w, "ghr_")) && isPreflightTokenBody(w[4:]) {
			kinds = append(kinds, "github_token")
			continue
		}
		if rest, ok := strings.CutPrefix(w, "github_pat_"); ok && len(rest) >= 20 && isPreflightTokenBody(rest) {
			kinds = append(kinds, "github_token")
			continue
		}
		if rest, ok := strings.CutPrefix(w, "sk-ant-"); ok && len(rest) >= 16 && isPreflightTokenBody(rest) {
			kinds = append(kinds, "api_key")
			continue
		}
		if rest, ok := strings.CutPrefix(w, "sk-proj-"); ok && len(rest) >= 16 && isPreflightTokenBody(rest) {
			kinds = append(kinds, "api_key")
			continue
		}
		if rest, ok := strings.CutPrefix(w, "sk-"); ok && len(rest) >= 24 && isPreflightTokenBody(rest) && strings.ContainsAny(rest, "0123456789") {
			kinds = append(kinds, "api_key")
		}
	}
	return kinds
}

type secretDedupeKey struct {
	path string
	line uint32
	kind string
}

func ScanPatchForSecrets(patch string, commitShort *string, out *[]PreflightFinding, seen map[secretDedupeKey]bool) {
	currentPath := ""
	hasPath := false
	var newLine uint32
	for _, rawLine := range strings.Split(patch, "\n") {
		rawLine = strings.TrimSuffix(rawLine, "\r")
		if len(*out) >= maxPreflightFindings {
			break
		}
		if rest, ok := strings.CutPrefix(rawLine, "+++ "); ok {
			if rest == "/dev/null" {
				hasPath = false
				currentPath = ""
			} else {
				currentPath = strings.Trim(strings.TrimPrefix(rest, "b/"), "\"")
				hasPath = true
			}
			continue
		}
		if strings.HasPrefix(rawLine, "@@ ") {
			parts := strings.Split(rawLine, "+")
			if len(parts) > 1 {
				digits := parts[1]
				end := 0
				for end < len(digits) && digits[end] >= '0' && digits[end] <= '9' {
					end++
				}
				if n, err := strconv.ParseUint(digits[:end], 10, 32); err == nil {
					newLine = uint32(n)
				}
			}
			continue
		}
		if strings.HasPrefix(rawLine, "diff --git ") || strings.HasPrefix(rawLine, "--- ") || strings.HasPrefix(rawLine, "index ") {
			continue
		}
		if added, ok := strings.CutPrefix(rawLine, "+"); ok {
			lineNo := newLine
			newLine++
			if !hasPath {
				continue
			}
			normalized := added
			if strings.ContainsAny(added, "\"',&") {
				normalized = strings.Map(func(r rune) rune {
					if r == '"' || r == '\'' || r == ',' || r == '&' {
						return ' '
					}
					return r
				}, added)
			}
			var hitKinds []string
			for _, hit := range redact.RedactText(normalized).Hits {
				if hit.Kind != "email" {
					hitKinds = append(hitKinds, hit.Kind)
				}
			}
			hitKinds = append(hitKinds, scanProviderTokenKinds(normalized)...)
			if containsPEMHeader(added) {
				hitKinds = append(hitKinds, "private_key")
			}
			for _, kind := range hitKinds {
				if len(*out) >= maxPreflightFindings {
					break
				}
				key := secretDedupeKey{path: currentPath, line: lineNo, kind: kind}
				if !seen[key] {
					seen[key] = true
					ln := lineNo
					*out = append(*out, PreflightFinding{
						Kind:   "secret",
						Path:   currentPath,
						Detail: fmt.Sprintf("potential %s secret detected", kind),
						Commit: commitShort,
						Line:   &ln,
					})
				}
			}
		} else if strings.HasPrefix(rawLine, " ") {
			newLine++
		}
	}
}

type rawDiffTreeEntry struct {
	commit string
	code   string
	dstOID string
	path   string
}

func parseRawDiffTreeZ(raw string) []rawDiffTreeEntry {
	var out []rawDiffTreeEntry
	commit := ""
	parts := strings.Split(raw, "\x00")
	for i := 0; i < len(parts); i++ {
		meta := strings.TrimLeft(parts[i], "\n")
		if meta == "" {
			continue
		}
		if !strings.HasPrefix(meta, ":") {
			commit = meta
			continue
		}
		fields := strings.Fields(meta[1:])
		if len(fields) < 5 {
			continue
		}
		dstOID := fields[3]
		status := fields[4]
		code := "M"
		if len(status) > 0 {
			code = status[:1]
		}
		var path string
		if code == "R" || code == "C" {
			if i+2 < len(parts) {
				path = parts[i+2]
				i += 2
			}
		} else if i+1 < len(parts) {
			path = parts[i+1]
			i++
		}
		if path != "" {
			out = append(out, rawDiffTreeEntry{commit: commit, code: code, dstOID: dstOID, path: path})
		}
	}
	return out
}

func allZeroOID(oid string) bool {
	if oid == "" {
		return true
	}
	for i := 0; i < len(oid); i++ {
		if oid[i] != '0' {
			return false
		}
	}
	return true
}

func (g *LocalGit) refResolvesCommit(ctx context.Context, ref string) bool {
	out, err := g.raw(ctx, []string{"rev-parse", "--verify", "--quiet", ref + "^{commit}"}, nil, nil, localRead)
	return err == nil && out.code == 0 && strings.TrimSpace(string(out.stdout)) != ""
}

func (g *LocalGit) resolvePreflightTarget(ctx context.Context, branchOpt string) (string, string, bool, error) {
	if branchOpt != "" {
		full := "refs/heads/" + branchOpt
		if g.refResolvesCommit(ctx, full) {
			return full, branchOpt, true, nil
		}
		if g.refResolvesCommit(ctx, branchOpt) {
			return branchOpt, branchOpt, true, nil
		}
		return "", "", false, invalid("branch '" + branchOpt + "' not found")
	}
	if !g.refResolvesCommit(ctx, "HEAD") {
		return "HEAD", "", false, nil
	}
	bname := ""
	if out, err := g.raw(ctx, []string{"symbolic-ref", "--quiet", "--short", "HEAD"}, nil, nil, localRead); err == nil && out.code == 0 {
		bname = strings.TrimSpace(string(out.stdout))
	}
	return "HEAD", bname, true, nil
}

func (g *LocalGit) resolvePreflightBase(ctx context.Context, remoteOpt, branchName string) string {
	candidates := []string{}
	if remoteOpt != "" && branchName != "" {
		candidates = append(candidates, "refs/remotes/"+remoteOpt+"/"+branchName)
	}
	if branchName != "" {
		if out, err := g.raw(ctx, []string{"for-each-ref", "--format=%(upstream)", "refs/heads/" + branchName}, nil, nil, localRead); err == nil && out.code == 0 {
			if up := strings.TrimSpace(string(out.stdout)); up != "" {
				candidates = append(candidates, up)
			}
		}
	}
	fallbackRemote := remoteOpt
	if fallbackRemote == "" {
		fallbackRemote = "origin"
	}
	if branchName != "" {
		candidates = append(candidates, "refs/remotes/"+fallbackRemote+"/"+branchName)
	}
	candidates = append(candidates,
		"refs/remotes/"+fallbackRemote+"/HEAD",
		"refs/remotes/"+fallbackRemote+"/main",
		"refs/remotes/"+fallbackRemote+"/master",
	)
	for _, cand := range candidates {
		if g.refResolvesCommit(ctx, cand) {
			return cand
		}
	}
	return ""
}

func (g *LocalGit) batchBlobSizes(ctx context.Context, oids []string) map[string]uint64 {
	sizes := map[string]uint64{}
	if len(oids) == 0 {
		return sizes
	}
	var sb strings.Builder
	for _, oid := range oids {
		sb.WriteString(oid)
		sb.WriteByte('\n')
	}
	out, err := g.raw(ctx, []string{"cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)"}, []byte(sb.String()), nil, localRead)
	if err != nil || out.code != 0 {
		return sizes
	}
	for _, line := range strings.Split(string(out.stdout), "\n") {
		parts := strings.Fields(line)
		if len(parts) < 3 || parts[1] != "blob" {
			continue
		}
		if n, err := strconv.ParseUint(parts[2], 10, 64); err == nil {
			sizes[parts[0]] = n
		}
	}
	return sizes
}

func (g *LocalGit) PushPreflight(ctx context.Context, req PushPreflightReq) (PushPreflightResp, error) {
	branchOpt := ""
	if req.Branch != nil {
		branchOpt = strings.TrimSpace(*req.Branch)
	}
	if branchOpt != "" {
		if err := guardRef(branchOpt); err != nil {
			return PushPreflightResp{}, err
		}
	}
	remoteOpt := ""
	if req.Remote != nil {
		remoteOpt = strings.TrimSpace(*req.Remote)
	}
	if remoteOpt != "" {
		if err := guardRef(remoteOpt); err != nil {
			return PushPreflightResp{}, err
		}
	}
	targetRef, branchName, targetExists, err := g.resolvePreflightTarget(ctx, branchOpt)
	if err != nil {
		return PushPreflightResp{}, err
	}
	if !targetExists {
		return emptyPushPreflightResp(), nil
	}
	baseRef := g.resolvePreflightBase(ctx, remoteOpt, branchName)
	rangeArg := targetRef
	if baseRef != "" {
		rangeArg = baseRef + ".." + targetRef
	}
	countOut, err := g.raw(ctx, []string{"rev-list", "--count", rangeArg}, nil, nil, localRead)
	if err != nil {
		return PushPreflightResp{}, err
	}
	commitsAhead := 0
	if countOut.code == 0 {
		if n, parseErr := strconv.Atoi(strings.TrimSpace(string(countOut.stdout))); parseErr == nil {
			commitsAhead = n
		}
	}
	if commitsAhead == 0 {
		return emptyPushPreflightResp(), nil
	}
	listOut, err := g.raw(ctx, []string{"rev-list", fmt.Sprintf("--max-count=%d", maxPreflightCommits), rangeArg}, nil, nil, localRead)
	if err != nil {
		return PushPreflightResp{}, err
	}
	if listOut.code != 0 {
		return emptyPushPreflightResp(), nil
	}
	commits := []string{}
	for _, line := range strings.Split(string(listOut.stdout), "\n") {
		if sha := strings.TrimSpace(line); sha != "" {
			commits = append(commits, sha)
		}
	}
	if len(commits) == 0 {
		return emptyPushPreflightResp(), nil
	}

	var revs strings.Builder
	for _, sha := range commits {
		revs.WriteString(sha)
		revs.WriteByte('\n')
	}
	dtOut, err := g.raw(ctx, []string{"diff-tree", "--stdin", "--root", "-r", "--raw", "-z"}, []byte(revs.String()), nil, localRead)
	if err != nil {
		return PushPreflightResp{}, err
	}
	if dtOut.code != 0 {
		return PushPreflightResp{}, classifyError(string(dtOut.stderr), string(dtOut.stdout), dtOut.code)
	}
	showArgs := append([]string{"show", "--no-show-signature", "--format=%x1e%H", "--unified=0", "--no-color", "--no-ext-diff", "--no-textconv"}, commits...)
	showOut, err := g.RunRead(ctx, showArgs)
	if err != nil {
		return PushPreflightResp{}, err
	}

	rawByCommit := map[string][]rawDiffTreeEntry{}
	for _, entry := range parseRawDiffTreeZ(lossyUTF8(dtOut.stdout)) {
		rawByCommit[entry.commit] = append(rawByCommit[entry.commit], entry)
	}
	patches := map[string]string{}
	if trimmed, ok := strings.CutPrefix(showOut, "\x1e"); ok {
		for _, rec := range strings.Split(trimmed, "\n\x1e") {
			sha, body, _ := strings.Cut(rec, "\n")
			if sha != "" {
				patches[sha] = body
			}
		}
	}
	for _, sha := range commits {
		if _, ok := patches[sha]; !ok {
			return PushPreflightResp{}, core.Error{Kind: core.Upstream, Detail: "push preflight could not read the outgoing commits' patches"}
		}
	}

	type blobCandidate struct {
		oid   string
		path  string
		short string
	}
	secrets := []PreflightFinding{}
	secretSeen := map[secretDedupeKey]bool{}
	controlPaths := []PreflightFinding{}
	controlSeen := map[string]bool{}
	blobCandidates := []blobCandidate{}
	blobOIDsSeen := map[string]bool{}
	blobOIDs := []string{}

	for _, sha := range commits {
		short := sha
		if len(short) > 7 {
			short = short[:7]
		}
		for _, entry := range rawByCommit[sha] {
			if entry.code == "D" {
				continue
			}
			if len(controlPaths) < maxPreflightFindings {
				if reason, ok := ClassifyControlPath(entry.path); ok && !controlSeen[entry.path] {
					controlSeen[entry.path] = true
					c := short
					controlPaths = append(controlPaths, PreflightFinding{
						Kind:   "control_path",
						Path:   entry.path,
						Detail: reason,
						Commit: &c,
					})
				}
			}
			if !allZeroOID(entry.dstOID) && !blobOIDsSeen[entry.dstOID] {
				blobOIDsSeen[entry.dstOID] = true
				blobOIDs = append(blobOIDs, entry.dstOID)
				blobCandidates = append(blobCandidates, blobCandidate{oid: entry.dstOID, path: entry.path, short: short})
			}
		}
		if len(secrets) < maxPreflightFindings {
			c := short
			ScanPatchForSecrets(patches[sha], &c, &secrets, secretSeen)
		}
	}

	largeBlobs := []PreflightFinding{}
	if len(blobCandidates) > 0 {
		sizes := g.batchBlobSizes(ctx, blobOIDs)
		for _, cand := range blobCandidates {
			if len(largeBlobs) >= maxPreflightFindings {
				break
			}
			if sz, ok := sizes[cand.oid]; ok && sz > LargeBlobThresholdBytes {
				c := cand.short
				bytesVal := sz
				largeBlobs = append(largeBlobs, PreflightFinding{
					Kind:   "large_blob",
					Path:   cand.path,
					Detail: fmt.Sprintf("%.1f MiB (> 5 MiB)", float64(sz)/(1024.0*1024.0)),
					Commit: &c,
					Bytes:  &bytesVal,
				})
			}
		}
	}

	return PushPreflightResp{
		OK:           len(secrets) == 0 && len(controlPaths) == 0 && len(largeBlobs) == 0,
		CommitsAhead: commitsAhead,
		Secrets:      secrets,
		ControlPaths: controlPaths,
		LargeBlobs:   largeBlobs,
	}, nil
}
