package gitservice

import (
	"fmt"
	"otto/internal/core"
	"strings"
)

var refusalMarkers = []string{
	"local changes to the following files would be overwritten", "would be overwritten by", "please commit your changes or stash them", "you have unstaged changes", "cannot pull with rebase", "need to specify how to reconcile divergent branches", "there is no tracking information for the current branch", "you have not concluded your merge", "fix conflicts and run", "refusing to merge unrelated histories", "not something we can merge", "no such ref was fetched", "you need to resolve your current index first", "you have unmerged files", "unmerged files", "cherry-pick or revert is already in progress", "a rebase is in progress", "no rebase in progress", "did not match any file", "invalid reference", "nothing to commit", "index.lock", "another git process seems to be running", "not possible to fast-forward", "you are not currently on a branch", "src refspec", "you do not have the initial commit yet", "does not have any commits yet", "is unmerged",
}

const PushRejected = "push rejected: the remote branch has commits yours doesn't"
const PushLeaseRefused = "force push refused: the remote branch moved"

func noiseLine(line string) bool {
	return line == "" || strings.Contains(line, "post-quantum key exchange") || strings.HasPrefix(line, "Warning: Permanently added")
}
func stripNoise(value string) string {
	lines := []string{}
	for _, line := range strings.Split(value, "\n") {
		if !noiseLine(strings.TrimSpace(line)) {
			lines = append(lines, line)
		}
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\r\n \t")
}
func classifyError(stderr, stdout string, code int) error {
	lines := []string{}
	for _, line := range strings.Split(stderr+"\n"+stdout, "\n") {
		line = strings.TrimSpace(line)
		if !noiseLine(line) {
			lines = append(lines, line)
		}
	}
	pick := "git failed with no output"
	if len(lines) > 0 {
		pick = lines[0]
	}
	for _, line := range lines {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "rejected") || strings.HasPrefix(lower, "error:") || strings.HasPrefix(lower, "fatal:") || strings.HasPrefix(lower, "remote:") {
			pick = line
			break
		}
	}
	full := strings.ToLower(strings.Join(lines, "\n"))
	for _, marker := range refusalMarkers {
		if strings.Contains(full, marker) {
			return core.Error{Kind: core.Conflict, Detail: pick}
		}
	}
	hint := ""
	if strings.Contains(full, "permission denied (publickey") || strings.Contains(full, "host key verification failed") {
		hint = " — SSH authentication failed — check that your SSH agent has a key this remote accepts (`ssh-add -l`) and that the host is in known_hosts"
	} else {
		for _, marker := range []string{"authentication failed", "could not read username", "could not read password", "the requested url returned error: 401", "the requested url returned error: 403"} {
			if strings.Contains(full, marker) {
				hint = " — authentication failed — check the repository's git account token (Settings → Git Accounts: Test, expiry and write scope)"
				break
			}
		}
	}
	codeText := fmt.Sprint(code)
	if code < 0 {
		codeText = "?"
	}
	return core.Error{Kind: core.Upstream, Detail: "git exited " + codeText + ": " + pick + hint}
}
